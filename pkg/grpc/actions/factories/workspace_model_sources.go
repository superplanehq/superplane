package factories

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/organizations"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

// Only the server needs the integration and subscription owner IDs.
type workspaceModelSource struct {
	id           string
	name         string
	harness      string
	key          *models.Integration
	needsCatalog bool
}

type workspaceModelSources struct {
	view  *pb.WorkspaceModelSources
	ready map[string]workspaceModelSource
}

// ListWorkspaceModelSources serves web onboarding before a repository is selected.
func ListWorkspaceModelSources(ctx context.Context, deps IntakeDependencies, organizationID string) (*pb.WorkspaceModelSources, error) {
	db := database.DB(ctx)
	caller, err := loadWorkspaceSetupCaller(ctx, db, organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not load the workspace member.")
	}
	sources, err := caller.modelSources(ctx, db, deps)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not load model sources.")
	}
	return sources.view, nil
}

func (c *workspaceSetupCaller) modelSources(ctx context.Context, tx *gorm.DB, deps IntakeDependencies) (*workspaceModelSources, error) {
	sources := &workspaceModelSources{view: &pb.WorkspaceModelSources{}, ready: make(map[string]workspaceModelSource)}
	hosted, err := models.GetInstallationDefaultHostedLLMModel(tx)
	if err != nil {
		return nil, err
	}
	// An installation default excludes personal subscriptions even when
	// the organization's model policy excludes all hosted models.
	switch {
	case hosted.IsSet():
		err = sources.addHosted(tx, c)
	case c.user.IsHuman():
		err = sources.addSubscriptions(tx, c)
	}
	if err != nil {
		return nil, err
	}
	if err := sources.addProviderKeys(ctx, tx, deps, c); err != nil {
		return nil, err
	}
	view := sources.view
	view.BrowserSetupRequired = len(view.Ready) == 0
	if len(view.Ready) == 1 {
		view.DefaultSource = view.Ready[0].Id
	}
	view.ShowConnectAgent = view.DefaultSource != modelSourceHosted || len(view.Ready) > 1 || len(view.Connectable) > 0
	return sources, nil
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

func (s *workspaceModelSources) addHosted(tx *gorm.DB, caller *workspaceSetupCaller) error {
	_, err := models.ResolveRunnableHostedLLMModel(tx, caller.organization.ID, nil)
	if errors.Is(err, models.ErrSuperPlaneRunnerNoModel) || errors.Is(err, models.ErrSuperPlaneRunnerModelNotAllowed) {
		return nil
	}
	if err != nil {
		return err
	}
	s.offer(workspaceModelSource{id: modelSourceHosted, name: "SuperPlane-hosted models", harness: models.FactoryOnboardingAgentHarnessSuperPlane}, true)
	s.view.DefaultSource = modelSourceHosted
	return nil
}

func (s *workspaceModelSources) addSubscriptions(tx *gorm.DB, caller *workspaceSetupCaller) error {
	org, member := caller.organization.ID, caller.user.ID
	err := requireOnboardingCodexConnection(tx, org, member)
	var busy *models.CodexConnectionBusyError
	if err != nil && !errors.Is(err, errCodexConnectionRequired) && !errors.As(err, &busy) {
		return err
	}
	s.offer(workspaceModelSource{id: modelSourceSubscription, name: "Codex subscription", harness: models.FactoryOnboardingAgentHarnessCodex}, err == nil)
	ready, err := models.HasReadyClaudeConnection(tx, org, member, time.Now())
	if err != nil {
		return err
	}
	s.offer(workspaceModelSource{id: modelSourceClaudeSubscription, name: "Claude Code subscription", harness: models.FactoryOnboardingAgentHarnessClaudeCode}, ready)
	return nil
}

func (s *workspaceModelSources) addProviderKeys(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, caller *workspaceSetupCaller) error {
	org := caller.organization.ID
	allowed, err := models.OrganizationBYOKAccess(tx, org, "")
	if err != nil || !allowed {
		return err
	}
	custom, err := models.OrganizationBYOKAccess(tx, org, modelSourceCustom)
	if err != nil {
		return err
	}
	canConnect := false
	if caller.user.IsHuman() {
		canConnect, err = deps.AuthService.CheckOrganizationPermission(ctx, caller.user.ID.String(), org.String(), "integrations", "create")
		if err != nil {
			return err
		}
	}
	policies, err := models.ListOrganizationBYOKModelAllowlists(tx, org)
	if err != nil {
		return err
	}
	for _, source := range []workspaceModelSource{
		{id: modelSourceAnthropic, name: "Anthropic", harness: models.FactoryOnboardingAgentHarnessClaudeCode},
		{id: modelSourceOpenAI, name: "OpenAI", harness: models.FactoryOnboardingAgentHarnessCodex},
		{id: modelSourceOpenRouter, name: "OpenRouter", harness: models.FactoryOnboardingAgentHarnessClaudeCode},
		{id: modelSourceCustom, name: "Custom provider", harness: models.FactoryOnboardingAgentHarnessClaudeCode},
	} {
		if source.id == modelSourceCustom && !custom {
			continue
		}
		ids, saved := policies[source.id]
		if saved && len(ids) == 0 {
			continue
		}
		source.key, err = models.FindReadyBYOKIntegration(tx, org, source.id)
		if err != nil {
			return err
		}
		source.needsCatalog = !saved && source.key != nil
		if canConnect || source.key != nil {
			s.offer(source, source.key != nil)
		}
	}
	return nil
}

func (s *workspaceModelSources) selectSource(requested string) (workspaceModelSource, error) {
	id := strings.TrimSpace(requested)
	if id == "" {
		id = s.view.DefaultSource
	}
	if source, ok := s.ready[id]; ok {
		return source, nil
	}
	if s.view.BrowserSetupRequired {
		return workspaceModelSource{}, grpcerrors.FailedPrecondition(nil, "Connect an agent before you create a workspace.")
	}
	if id == "" {
		return workspaceModelSource{}, grpcerrors.InvalidArgument(nil, "Select a model source.")
	}
	return workspaceModelSource{}, grpcerrors.FailedPrecondition(nil, "The selected model source is unavailable. Review the workspace setup again.")
}

// Web onboarding initializes the organization's model list when the member
// opens the model picker. The CLI skips that picker. Fetch the same list for
// the chosen key before taking any locks.
func (s workspaceModelSource) initialCatalog(ctx context.Context, db *gorm.DB, deps IntakeDependencies) ([]string, error) {
	if !s.needsCatalog {
		return nil, nil
	}
	ids, err := organizations.ListConnectedBYOKModelIDs(ctx, db, deps.Registry, s.key)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, grpcerrors.FailedPrecondition(nil, "The selected provider returned no models. Check the API key and try again.")
	}
	return ids, nil
}

func (s workspaceModelSource) settings(member *models.User) models.FactoryOnboardingPatch {
	patch := models.FactoryOnboardingPatch{AgentHarness: &s.harness}
	if s.key != nil {
		id := s.key.ID.String()
		patch.AgentIntegrationID = &id
	}
	if provider := modelSourceSubscriptionProvider(s.id); provider != "" {
		enabled, owner := true, member.ID.String()
		patch.CodexSubscription, patch.CodexDefaultOwnerID = &enabled, &owner
		if provider == models.SubscriptionProviderClaude {
			value := string(provider)
			patch.MemberSubscriptionProvider = &value
		}
	}
	return patch
}
