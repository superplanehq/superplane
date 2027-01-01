package factories

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/organizations"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/metadata"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Only the server needs the integration and subscription owner IDs.
type workspaceModelSource struct {
	id                string
	name              string
	harness           string
	key               *models.Integration
	needsCatalog      bool
	catalog           []string
	model             string
	secrets           []models.IntegrationSecret
	catalogUnverified bool
}

type workspaceModelSources struct {
	view                       *pb.WorkspaceModelSources
	ready                      map[string]workspaceModelSource
	hostedDefault              models.DefaultHostedLLMModel
	subscriptions              workspaceSubscriptionConnections
	byokAllowed                bool
	customBYOKAllowed          bool
	providerAccessUnknown      bool
	policyExcludedProviders    map[string]bool
	unverifiedProviderCatalogs map[string]bool
	catalogChecks              map[string]map[uuid.UUID]providerCatalogCheck
}

// ListWorkspaceModelSources serves web onboarding before a repository is selected.
func ListWorkspaceModelSources(ctx context.Context, deps IntakeDependencies, organizationID string) (*pb.WorkspaceModelSources, error) {
	db := database.DB(ctx)
	caller, err := loadWorkspaceSetupCaller(ctx, db, organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not load the workspace member.")
	}
	sources, err := caller.modelSources(ctx, db, deps, workspaceModelOptions{webOnboarding: true})
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not load model sources.")
	}
	return sources.view, nil
}

func (c *workspaceSetupCaller) modelSources(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, options workspaceModelOptions) (*workspaceModelSources, error) {
	if !options.skipEligibility {
		draft, err := models.FindInitialWorkspaceDraft(tx, c.organization, c.user.AccountID)
		if err != nil {
			return nil, err
		}
		options.draft = draft
	}
	return c.modelSourcesFor(ctx, tx, deps, options)
}

type workspaceModelOptions struct {
	draft                      *models.Factory
	requested                  string
	checked                    *workspaceModelSource
	webOnboarding              bool
	skipEligibility            bool
	skipCursor                 bool
	skipProviderKeys           bool
	allowUnknownProviderAccess bool
}

func hidesPersonalModelSources(ctx context.Context) bool {
	md, _ := metadata.FromIncomingContext(ctx)
	_, scoped := md[authentication.TokenScopesMetadataKey]
	return scoped || authentication.IsSupportSessionFromMetadata(ctx)
}

func (c *workspaceSetupCaller) modelSourcesFor(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, options workspaceModelOptions) (*workspaceModelSources, error) {
	hosted, err := models.GetInstallationDefaultHostedLLMModel(tx)
	if err != nil {
		return nil, err
	}
	sources := &workspaceModelSources{
		view:          &pb.WorkspaceModelSources{},
		ready:         make(map[string]workspaceModelSource),
		hostedDefault: hosted,
	}
	allowPersonalSubscriptions := c.user.IsHuman() && !hidesPersonalModelSources(ctx)
	if options.webOnboarding {
		allowPersonalSubscriptions = c.user.IsHuman() && !hosted.IsSet()
	}
	if allowPersonalSubscriptions {
		sources.subscriptions, err = c.loadWorkspaceSubscriptionConnections(tx)
		if err != nil {
			return nil, err
		}
	}
	if err := sources.loadProviderAccess(tx, c.organization.ID); err != nil {
		if !options.allowUnknownProviderAccess {
			return nil, err
		}
		sources.providerAccessUnknown = true
	}
	if options.skipEligibility {
		return sources, nil
	}
	if hosted.IsSet() {
		if err := sources.addHosted(tx, c, options.draft); err != nil {
			return nil, err
		}
	}
	if allowPersonalSubscriptions {
		if err := sources.addSubscriptions(tx, c, options); err != nil {
			return nil, err
		}
	}
	if sources.byokAllowed && !options.skipProviderKeys && !sources.providerAccessUnknown {
		if err := sources.addProviderKeys(ctx, tx, deps, c, options); err != nil {
			return nil, err
		}
	}
	sources.finalizeView()
	return sources, nil
}

func (s *workspaceModelSources) finalizeView() {
	view := s.view
	view.BrowserSetupRequired = len(view.Ready) == 0
	view.DefaultSource = ""
	_, hostedReady := s.ready[modelSourceHosted]
	switch {
	case hostedReady:
		view.DefaultSource = modelSourceHosted
	case len(view.Ready) == 1:
		view.DefaultSource = view.Ready[0].Id
	}
	view.ShowConnectAgent = view.DefaultSource != modelSourceHosted || len(view.Ready) > 1 || len(view.Connectable) > 0
}

func (s *workspaceModelSources) offer(source workspaceModelSource, ready bool) {
	option := &pb.WorkspaceModelSource{Id: source.id, DisplayName: source.name}
	if !ready {
		s.view.Connectable = append(s.view.Connectable, option)
		return
	}
	s.view.Ready = append(s.view.Ready, option)
	s.ready[source.id] = source
}

func (s *workspaceModelSources) addHosted(tx *gorm.DB, caller *workspaceSetupCaller, draft *models.Factory) error {
	var draftID *uuid.UUID
	if draft != nil {
		draftID = &draft.ID
	}
	_, err := s.hostedDefault.ResolveRunnable(tx, caller.organization.ID, draftID)
	if errors.Is(err, models.ErrSuperPlaneRunnerNoModel) || errors.Is(err, models.ErrSuperPlaneRunnerModelNotAllowed) {
		return nil
	}
	if err != nil {
		return err
	}
	s.offer(workspaceModelSource{id: modelSourceHosted, name: "SuperPlane-hosted models", harness: models.FactoryOnboardingAgentHarnessSuperPlane}, true)
	return nil
}

type workspaceSubscriptionConnections struct {
	codex  *models.FactoryCodexConnection
	claude *models.FactoryClaudeConnection
}

func (c *workspaceSetupCaller) loadWorkspaceSubscriptionConnections(tx *gorm.DB) (workspaceSubscriptionConnections, error) {
	org, member := c.organization.ID, c.user.ID
	var connections workspaceSubscriptionConnections
	codex, err := models.FindCodexConnection(tx, org, member)
	if err != nil && !errors.Is(err, models.ErrCodexConnectionNotFound) {
		return connections, err
	}
	claude, err := models.FindClaudeConnection(tx, org, member)
	if err != nil && !errors.Is(err, models.ErrClaudeConnectionNotFound) {
		return connections, err
	}
	return workspaceSubscriptionConnections{codex: codex, claude: claude}, nil
}

func (s *workspaceModelSources) addSubscriptions(tx *gorm.DB, caller *workspaceSetupCaller, options workspaceModelOptions) error {
	var draftID uuid.UUID
	if options.draft != nil {
		draftID = options.draft.ID
	}
	codexReady, err := workspaceCodexSubscriptionReady(tx, s.subscriptions.codex, draftID)
	if err != nil {
		return err
	}
	claudeReady, err := workspaceClaudeSubscriptionReady(tx, s.subscriptions.claude, draftID)
	if err != nil {
		return err
	}
	if codexReady || !s.hostedDefault.IsSet() {
		s.offer(workspaceModelSource{id: modelSourceSubscription, name: "Codex subscription", harness: models.FactoryOnboardingAgentHarnessCodex}, codexReady)
	}
	if claudeReady || !s.hostedDefault.IsSet() {
		s.offer(workspaceModelSource{id: modelSourceClaudeSubscription, name: "Claude Code subscription", harness: models.FactoryOnboardingAgentHarnessClaudeCode}, claudeReady)
	}
	cursor := workspaceModelSource{id: modelSourceCursorSubscription, name: "Grok Build subscription", harness: models.FactoryOnboardingAgentHarnessCursor}
	if options.webOnboarding {
		// Grok Build needs the owner selected in the browser before it can run.
		s.offer(cursor, false)
		return nil
	}
	if options.skipCursor || (options.requested != "" && options.requested != cursor.id) {
		return nil
	}
	ready, err := workspaceCursorSubscriptionReady(tx, caller.organization.ID, caller.user.ID, draftID)
	if err != nil {
		return err
	}
	if ready {
		s.offer(cursor, true)
	}
	return nil
}

func workspaceCodexSubscriptionReady(tx *gorm.DB, connection *models.FactoryCodexConnection, factoryID uuid.UUID) (bool, error) {
	ids, err := onboardingCodexModels(tx, connection)
	var busy *models.CodexConnectionBusyError
	if errors.Is(err, errCodexConnectionRequired) || errors.As(err, &busy) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return hasPermittedSubscriptionModels(tx, factoryID, models.UsageProviderOpenAI, ids)
}

func workspaceClaudeSubscriptionReady(tx *gorm.DB, connection *models.FactoryClaudeConnection, factoryID uuid.UUID) (bool, error) {
	return hasPermittedSubscriptionModels(tx, factoryID, models.UsageProviderAnthropic, connection.AvailableSubscriptionModels())
}

func workspaceCursorSubscriptionReady(tx *gorm.DB, org, member, factoryID uuid.UUID) (bool, error) {
	// Use this member's catalog, regardless of the source saved on the draft.
	selection, err := models.SelectableCursorModels(tx, org, nil, member, "")
	if errors.Is(err, models.ErrCursorMemberIneligible) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	ids := make([]string, 0, len(selection.Models))
	for _, model := range selection.Models {
		ids = append(ids, model.Model.ID)
	}
	return hasPermittedSubscriptionModels(tx, factoryID, models.UsageProviderCursor, ids)
}

func hasPermittedSubscriptionModels(tx *gorm.DB, factoryID uuid.UUID, provider string, ids []string) (bool, error) {
	if len(ids) == 0 || factoryID == uuid.Nil {
		return len(ids) > 0, nil
	}
	permitted, err := models.ApplyFactoryLLMModelPolicy(tx, factoryID, provider, models.UsageFundingSourceSubscription, ids)
	return len(permitted) > 0, err
}

func (s *workspaceModelSources) loadProviderAccess(tx *gorm.DB, org uuid.UUID) error {
	var err error
	s.byokAllowed, err = models.OrganizationStandardBYOKAccess(tx, org, s.hostedDefault)
	if err != nil || !s.byokAllowed {
		return err
	}
	s.customBYOKAllowed, err = models.OrganizationBYOKAccess(tx, org, modelSourceCustom)
	return err
}

func (s *workspaceModelSources) addProviderKeys(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, caller *workspaceSetupCaller, options workspaceModelOptions) error {
	org := caller.organization.ID
	canConnect := false
	if caller.user.IsHuman() {
		var err error
		canConnect, err = deps.AuthService.CheckOrganizationPermission(ctx, caller.user.ID.String(), org.String(), "integrations", "create")
		if err != nil {
			return err
		}
	}
	policies, err := models.ListOrganizationBYOKModelAllowlists(tx, org)
	if err != nil {
		return err
	}
	var draftPolicies map[string]*models.FactoryLLMModelAllowlist
	if options.draft != nil {
		draftPolicies, err = models.ListFactoryBYOKModelAllowlists(tx, options.draft.ID)
		if err != nil {
			return err
		}
	}
	var candidates []workspaceModelCandidate
	var providers []string
	s.policyExcludedProviders = make(map[string]bool)
	s.unverifiedProviderCatalogs = make(map[string]bool)
	for _, source := range workspaceProviderSources() {
		if options.requested != "" && options.requested != source.id {
			continue
		}
		if source.id == modelSourceCustom && !s.customBYOKAllowed {
			continue
		}
		ids, saved := policies[source.id]
		if saved && len(ids) == 0 {
			s.policyExcludedProviders[source.id] = true
			continue
		}
		source.needsCatalog = !saved
		candidate := workspaceModelCandidate{source: source, permitted: ids, restricted: saved}
		candidate.applyDraftPolicy(draftPolicies[source.id])
		if candidate.restricted && len(candidate.permitted) == 0 {
			s.policyExcludedProviders[source.id] = true
			continue
		}
		if options.checked != nil {
			candidate.source.key = options.checked.key
			candidate.source.catalog = options.checked.catalog
			if candidate.source.key != nil {
				candidate.useCatalog()
				s.offerProvider(candidate.source)
			}
			continue
		}
		candidates = append(candidates, candidate)
		providers = append(providers, source.id)
	}
	if len(candidates) == 0 {
		return nil
	}
	keys, err := models.ListReadyBYOKIntegrationsByProvider(tx, org, providers)
	if err != nil {
		return err
	}
	connected := candidates[:0]
	var installationIDs []uuid.UUID
	if options.allowUnknownProviderAccess {
		s.catalogChecks = make(map[string]map[uuid.UUID]providerCatalogCheck, len(candidates))
	}
	for _, candidate := range candidates {
		candidate.keys = keys[candidate.source.id]
		if s.catalogChecks != nil {
			candidate.catalogChecks = make(map[uuid.UUID]providerCatalogCheck, len(candidate.keys))
			for _, key := range candidate.keys {
				candidate.catalogChecks[key.ID] = providerCatalogCheck{}
			}
			s.catalogChecks[candidate.source.id] = candidate.catalogChecks
		}
		if len(candidate.keys) == 0 {
			if canConnect {
				s.offer(candidate.source, false)
			}
			continue
		}
		connected = append(connected, candidate)
		for _, key := range candidate.keys {
			installationIDs = append(installationIDs, key.ID)
		}
	}
	if len(connected) == 0 {
		return nil
	}
	readDB, err := models.WithIntegrationSecretSnapshot(tx, org, installationIDs)
	if err != nil {
		return err
	}
	// Independent providers share the request budget. No provider runs under
	// the creation transaction, which receives the checked catalog instead.
	group, check := errgroup.WithContext(ctx)
	for i := range connected {
		group.Go(func() error { return connected[i].checkConnections(check, readDB, deps) })
	}
	if err := group.Wait(); err != nil {
		return err
	}
	for _, candidate := range connected {
		s.offerProvider(candidate.source)
	}

	return nil
}

func workspaceProviderSources() []workspaceModelSource {
	return []workspaceModelSource{
		{id: modelSourceAnthropic, name: "Anthropic", harness: models.FactoryOnboardingAgentHarnessClaudeCode},
		{id: modelSourceOpenAI, name: "OpenAI", harness: models.FactoryOnboardingAgentHarnessCodex},
		{id: modelSourceOpenRouter, name: "OpenRouter", harness: models.FactoryOnboardingAgentHarnessClaudeCode},
		{id: modelSourceCustom, name: "Custom provider", harness: models.FactoryOnboardingAgentHarnessClaudeCode},
	}
}

type providerCatalogCheck struct {
	key     *models.Integration
	secrets []models.IntegrationSecret
}

type workspaceModelCandidate struct {
	catalogChecks map[uuid.UUID]providerCatalogCheck
	source        workspaceModelSource
	keys          []models.Integration
	permitted     []string
	restricted    bool
}

func (c *workspaceModelCandidate) applyDraftPolicy(policy *models.FactoryLLMModelAllowlist) {
	if policy.InheritsParent() {
		return
	}
	if c.restricted {
		c.permitted = models.IntersectModelIDs(c.permitted, policy.AllowedModels)
	} else {
		c.permitted = policy.AllowedModels
		c.restricted = true
	}
}

func (c *workspaceModelCandidate) useCatalog() {
	permitted := c.source.catalog
	if c.restricted {
		permitted = models.IntersectModelIDs(c.permitted, permitted)
	}
	if len(permitted) == 0 {
		return
	}
	model, _ := agentModelsForSource(c.source.id, permitted)
	if !slices.Contains(permitted, model) {
		model = uniqueSortedModelIDs(permitted)[0]
	}
	c.source.model = model
}

func (c *workspaceModelCandidate) checkConnections(ctx context.Context, db *gorm.DB, deps IntakeDependencies) error {
	budget, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for i := range c.keys {
		if budget.Err() != nil {
			c.source.catalogUnverified = true
			return ctx.Err()
		}
		c.source.key = &c.keys[i]
		c.source.catalog = nil
		if err := c.source.loadCatalog(budget, db, deps, len(c.keys) > 1); err != nil {
			if budget.Err() != nil {
				c.source.catalogUnverified = true
				return ctx.Err()
			}
			return err
		}
		if c.catalogChecks != nil {
			c.catalogChecks[c.source.key.ID] = providerCatalogCheck{key: c.source.key, secrets: c.source.secrets}
		}
		c.useCatalog()
		if c.source.model != "" {
			return nil
		}
	}
	return nil
}

func (s *workspaceModelSources) offerProvider(source workspaceModelSource) {
	if source.model == "" {
		if source.catalogUnverified {
			s.unverifiedProviderCatalogs[source.id] = true
		}
		s.view.Unavailable = append(s.view.Unavailable, &pb.WorkspaceModelSource{Id: source.id, DisplayName: source.name})
		return
	}
	s.offer(source, true)
}

func (s *workspaceModelSources) selectSource(requested string) (workspaceModelSource, error) {
	id := strings.TrimSpace(requested)
	if id == "" {
		id = s.view.DefaultSource
	}
	if source, ok := s.ready[id]; ok {
		return source, nil
	}
	if id != "" {
		return workspaceModelSource{}, grpcerrors.FailedPrecondition(nil, fmt.Sprintf("Model source %q is not ready. Check the connection and model access.", id))
	}
	if s.view.BrowserSetupRequired {
		return workspaceModelSource{}, grpcerrors.FailedPrecondition(nil, "Connect an agent before you create a workspace.")
	}
	return workspaceModelSource{}, grpcerrors.InvalidArgument(nil, "Select a model source.")
}

// Read the credential snapshot before the provider call. Creation verifies
// the same connection and secrets under lock before saving its catalog.
func (s *workspaceModelSource) loadCatalog(ctx context.Context, db *gorm.DB, deps IntakeDependencies, hasAlternatives bool) error {
	var err error
	s.secrets, err = models.ListIntegrationSecretsInTransaction(db.Session(&gorm.Session{}).Order("id"), s.key.ID)
	if err != nil {
		return err
	}
	check := ctx
	if hasAlternatives {
		var cancel context.CancelFunc
		check, cancel = context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
	}
	ids, err := organizations.ListConnectedBYOKAgentModelIDs(check, db, deps.Registry, s.key)
	var providerErr *core.ProviderAPIError
	authRejected := errors.As(err, &providerErr) && providerErr.IsAuth()
	if errors.Is(check.Err(), context.DeadlineExceeded) || (err != nil && !authRejected) {
		s.catalogUnverified = true
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return nil
	}
	s.catalog = slices.DeleteFunc(ids, func(id string) bool { return !isWorkspaceAgentModel(s.id, id) })
	return nil
}

func isWorkspaceAgentModel(source, id string) bool {
	switch source {
	case modelSourceAnthropic:
		return models.IsClaudeNativeModelID(id)
	case modelSourceOpenAI:
		// The Models API also lists speech, image, and embedding models.
		if slices.ContainsFunc([]string{"audio", "realtime", "transcribe", "search", "image", "deep-research"}, func(kind string) bool {
			return strings.Contains(id, kind)
		}) {
			return false
		}
		return slices.ContainsFunc([]string{"gpt-", "o1", "o3", "o4"}, func(prefix string) bool {
			return strings.HasPrefix(id, prefix)
		})
	default:
		// OpenRouter filters for tool support. Custom providers define their own IDs.
		return true
	}
}

func (s workspaceModelSource) verifyCatalogCredentials(tx *gorm.DB) error {
	if s.key == nil {
		return nil
	}
	// The update lock also excludes insertion of new secret rows.
	key, err := models.FindIntegrationInTransaction(tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}), s.key.OrganizationID, s.key.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return workspaceModelConnectionChanged()
	}
	if err != nil {
		return err
	}
	if key.State != models.IntegrationStateReady || key.AppName != s.key.AppName ||
		!reflect.DeepEqual(key.UpdatedAt, s.key.UpdatedAt) ||
		!reflect.DeepEqual(key.Configuration.Data(), s.key.Configuration.Data()) ||
		!reflect.DeepEqual(key.Metadata.Data(), s.key.Metadata.Data()) ||
		!reflect.DeepEqual(key.Properties, s.key.Properties) {
		return workspaceModelConnectionChanged()
	}
	secrets, err := models.ListIntegrationSecretsInTransaction(tx.Clauses(clause.Locking{Strength: "SHARE", Options: "NOWAIT"}).Order("id"), key.ID)
	if err != nil {
		return err
	}
	if !sameWorkspaceSetupSecrets(s.secrets, secrets) {
		return workspaceModelConnectionChanged()
	}
	return nil
}

func workspaceModelConnectionChanged() error {
	return grpcerrors.FailedPrecondition(nil, "The provider connection changed. Review the workspace setup again.")
}

func (s workspaceModelSource) settings(member *models.User) models.FactoryOnboardingPatch {
	empty, disabled := "", false
	noMembers := []string{}
	patch := models.FactoryOnboardingPatch{
		AgentHarness: &s.harness, AgentIntegrationID: &empty, InitialAgentModel: &s.model,
		CodexSubscription: &disabled, CodexDefaultOwnerID: &empty,
		MemberSubscriptionProvider: &empty, CodexAssignmentMode: &empty, CodexAssignmentMemberIDs: &noMembers,
	}
	if s.key != nil {
		id := s.key.ID.String()
		patch.AgentIntegrationID = &id
	}
	if provider := modelSourceSubscriptionProvider(s.id); provider != "" {
		enabled, owner := true, member.ID.String()
		patch.CodexSubscription, patch.CodexDefaultOwnerID = &enabled, &owner
		if provider != models.SubscriptionProviderCodex {
			value := string(provider)
			patch.MemberSubscriptionProvider = &value
		}
	}
	return patch
}
