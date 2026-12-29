package factories

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"gorm.io/gorm"
)

const (
	sourceConnected                 = "connected"
	sourceDisconnected              = "disconnected"
	sourcePending                   = "pending"
	sourceCanceling                 = models.CodexConnectionStatusCanceling
	sourceReconnect                 = "reconnect_required"
	sourceNotApplicable             = "not_applicable"
	sourceUnknown                   = "unknown"
	creationEligible                = "eligible"
	creationIneligible              = "ineligible"
	providerDisabledReason          = "This provider is not enabled for the organization."
	providerCatalogUnverifiedReason = "SuperPlane could not verify the provider model catalog. Try again later."
)

func ListModelSources(ctx context.Context, deps IntakeDependencies, organizationID string) (*pb.ListModelSourcesResponse, error) {
	ctx = billing.WithoutPlanReconciliation(ctx)
	db := database.DB(ctx)
	md, _ := metadata.FromIncomingContext(ctx)
	_, scoped := md[authentication.TokenScopesMetadataKey]
	supportSession := authentication.IsSupportSessionFromMetadata(ctx)
	personalStatusHidden := scoped || supportSession
	var caller *workspaceSetupCaller
	var cursorStatus string
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		caller, err = loadWorkspaceSetupCaller(ctx, tx, organizationID)
		if err != nil {
			return err
		}
		cursorStatus, err = caller.discoveryCursorStatus(tx, personalStatusHidden)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not load the organization member.")
	}
	ctx = deps.AuthService.WithOrganizationPermissionSnapshot(ctx, caller.user.ID.String(), caller.organization.ID.String())
	view, err := caller.discoverModelSources(ctx, db, deps, cursorStatus, personalStatusHidden, supportSession)
	return view, factoryErrorToStatus(err, "Could not load model sources.")
}

func (c *workspaceSetupCaller) discoverModelSources(ctx context.Context, db *gorm.DB, deps IntakeDependencies, cursorStatus string, personalStatusHidden, supportSession bool) (*pb.ListModelSourcesResponse, error) {
	canReadIntegrations, err := c.canReadProviderKeyStatus(ctx, deps)
	if err != nil {
		return nil, err
	}
	access, err := c.discoveryCreationAccess(ctx, db, deps, supportSession)
	if err != nil {
		return nil, err
	}
	setup, err := c.modelSources(ctx, db, deps, workspaceModelOptions{
		skipEligibility:                access.state != "",
		skipSubscriptions:              personalStatusHidden,
		includeSubscriptionConnections: true,
		skipProviderKeys:               !canReadIntegrations,
		allowUnknownProviderAccess:     true,
	})
	if err != nil {
		return nil, err
	}
	hasHostedDefault := setup.hostedDefault.IsSet()

	connections, err := c.subscriptionStatuses(db, setup, cursorStatus, personalStatusHidden)
	if err != nil {
		return nil, err
	}
	providers := workspaceProviderSources()
	var providerKeys providerKeySnapshot
	var changedProviders map[string]bool
	if canReadIntegrations {
		providerKeys, err = c.readProviderKeys(db, providers, setup)
		if err != nil {
			return nil, err
		}
		changedProviders = setup.discardStaleProviderSources(providerKeys.ready)
	}
	view := &pb.ListModelSourcesResponse{}
	defaultSource := setup.view.GetDefaultSource()
	catalogUnverified := slices.ContainsFunc(providers, func(provider workspaceModelSource) bool {
		return providerKeys.statuses[provider.id] == sourceConnected &&
			(changedProviders[provider.id] || setup.unverifiedProviderCatalogs[provider.id] || providerKeys.newlyReady[provider.id])
	})
	switch {
	case access.state != "":
		view.DefaultSourceUnavailableReason = access.reason
	case !hasHostedDefault && (personalStatusHidden || !canReadIntegrations):
		// A hidden connection could change the default when no hosted default is configured.
		defaultSource = ""
		view.DefaultSourceUnavailableReason = "Your credential permissions do not cover all workspace model sources."
	case !hasHostedDefault && setup.providerAccessUnknown:
		defaultSource = ""
		view.DefaultSourceUnavailableReason = "SuperPlane could not verify provider access. Try again later."
	case defaultSource != modelSourceHosted && catalogUnverified:
		defaultSource = ""
		view.DefaultSourceUnavailableReason = providerCatalogUnverifiedReason
	}
	add := func(id, name, connection, reason string) {
		state := creationIneligible
		_, ready := setup.ready[id]
		switch {
		case access.state == creationIneligible:
			reason = access.reason
		case access.state == sourceUnknown && mayQualifyAfterBillingCheck(id, connection, hasHostedDefault):
			state, reason = sourceUnknown, access.reason
		case ready:
			state, reason = creationEligible, ""
		case connection == sourceConnected && changedProviders[id]:
			state, reason = sourceUnknown, "The provider connection changed. List model sources again."
		case connection == sourceConnected && (setup.unverifiedProviderCatalogs[id] || providerKeys.newlyReady[id]):
			state, reason = sourceUnknown, providerCatalogUnverifiedReason
		case connection == sourceUnknown && !hasHostedDefault && (id == modelSourceSubscription || id == modelSourceClaudeSubscription):
			state = sourceUnknown
		}
		if state == creationEligible && id == defaultSource {
			view.DefaultSource = id
		}
		view.Sources = append(view.Sources, &pb.ModelSourceStatus{
			Id: id, DisplayName: name, ConnectionStatus: connection, WorkspaceCreation: state, Reason: reason,
		})
	}

	hostedReason := "No hosted default is configured."
	if hasHostedDefault {
		hostedReason = "No hosted model is available under the current model policy."
	}
	add(modelSourceHosted, "SuperPlane-hosted models", sourceNotApplicable, hostedReason)
	add(modelSourceSubscription, "Codex subscription", connections.codex.status, connections.codex.setupReason(hasHostedDefault))
	add(modelSourceClaudeSubscription, "Claude Code subscription", connections.claude, subscriptionSetupReason(connections.claude, hasHostedDefault))
	cursorReason := "Select Grok Build in browser workspace setup. SuperPlane uses your connection."
	switch {
	case hasHostedDefault:
		cursorReason = subscriptionHostedReason
	case connections.cursor == sourceNotApplicable:
		cursorReason = subscriptionSetupReason(sourceNotApplicable, false)
	case !personalStatusHidden && c.user.IsHuman() && connections.cursor == sourceUnknown:
		cursorReason = "Grok Build requires an active member account."
	}
	add(modelSourceCursorSubscription, "Grok Build subscription", connections.cursor, cursorReason)

	for _, source := range providers {
		allowed := setup.byokAllowed && (source.id != modelSourceCustom || setup.customBYOKAllowed)
		connection := sourceUnknown
		if canReadIntegrations {
			connection = providerKeys.statuses[source.id]
		}
		if setup.providerAccessUnknown || !allowed || !canReadIntegrations {
			state, reason := creationIneligible, providerDisabledReason
			if setup.providerAccessUnknown && canReadIntegrations {
				state, reason = sourceUnknown, "SuperPlane could not verify provider access. Try again later."
				if access.state != "" {
					state, reason = access.state, access.reason
				}
			} else if allowed || setup.providerAccessUnknown {
				state, reason = sourceUnknown, "You need permission to read integrations to check the provider connection."
				if access.state == creationIneligible {
					state, reason = access.state, access.reason
				}
			}
			view.Sources = append(view.Sources, &pb.ModelSourceStatus{
				Id: source.id, DisplayName: source.name, ConnectionStatus: connection, WorkspaceCreation: state, Reason: reason,
			})
			continue
		}
		reason := setup.providerSourceReason(source.id, connection)
		add(source.id, source.name, connection, reason)
	}
	return view, nil
}

func (c *workspaceSetupCaller) canReadProviderKeyStatus(ctx context.Context, deps IntakeDependencies) (bool, error) {
	rule := authorization.AuthorizationRule{Resource: "integrations", Action: "read"}
	for _, scopes := range metadata.ValueFromIncomingContext(ctx, authentication.TokenScopesMetadataKey) {
		if scopes == "" || !authorization.HasRequiredScopedTokenPermissionForScopes(scopes, nil, rule) {
			return false, nil
		}
	}
	return deps.AuthService.CheckOrganizationPermission(ctx, c.user.ID.String(), c.organization.ID.String(), rule.Resource, rule.Action)
}

type discoveryCreationAccess struct {
	state  string
	reason string
}

func (c *workspaceSetupCaller) discoveryCreationAccess(ctx context.Context, db *gorm.DB, deps IntakeDependencies, supportSession bool) (discoveryCreationAccess, error) {
	err := c.requireDiscoveryCreationPermission(ctx, deps, supportSession)
	switch grpcerrors.Code(err) {
	case codes.OK:
	case codes.FailedPrecondition, codes.PermissionDenied:
		return discoveryCreationAccess{creationIneligible, grpcerrors.StatusMessage(err)}, nil
	default:
		return discoveryCreationAccess{}, err
	}
	err = checkWorkspaceSetupBilling(db, c.organization)
	switch grpcerrors.Code(err) {
	case codes.OK:
		return discoveryCreationAccess{}, nil
	case codes.FailedPrecondition:
		return discoveryCreationAccess{creationIneligible, grpcerrors.StatusMessage(err)}, nil
	}
	if ctx.Err() != nil {
		return discoveryCreationAccess{}, ctx.Err()
	}
	log.WithField("grpc_code", grpcerrors.Code(err)).Warnf("Could not verify billing for model source discovery in organization %s", c.organization.ID)
	return discoveryCreationAccess{sourceUnknown, "SuperPlane could not verify billing. Try again later."}, nil
}

func mayQualifyAfterBillingCheck(id, connection string, hasHostedDefault bool) bool {
	switch id {
	case modelSourceHosted:
		return hasHostedDefault
	case modelSourceSubscription, modelSourceClaudeSubscription:
		return !hasHostedDefault && (connection == sourceConnected || connection == sourceUnknown)
	case modelSourceCursorSubscription:
		return false
	default:
		return connection == sourceConnected
	}
}

func (c *workspaceSetupCaller) requireDiscoveryCreationPermission(ctx context.Context, deps IntakeDependencies, supportSession bool) error {
	if supportSession {
		return grpcerrors.PermissionDenied(nil, "Sign in as yourself to create a workspace.")
	}
	md, _ := metadata.FromIncomingContext(ctx)
	for _, scopes := range md.Get(authentication.TokenScopesMetadataKey) {
		for _, action := range []string{"create", "update"} {
			rule := authorization.AuthorizationRule{Resource: "factories", Action: action}
			if scopes == "" || !authorization.HasRequiredScopedTokenPermissionForScopes(scopes, nil, rule) {
				return grpcerrors.PermissionDenied(nil, "The credential does not allow workspace creation.")
			}
		}
	}
	if c.organization.IsSuspended() {
		return grpcerrors.FailedPrecondition(nil, "The organization is suspended.")
	}
	if err := requireWorkspaceUpdatePermission(ctx, deps, c.user); err != nil {
		return err
	}
	if err := requireWorkspaceCreationPermission(ctx, deps, c.user.ID, c.organization.ID); err != nil {
		return err
	}
	if !c.organization.HasExperimentalFeature(features.FeatureFactories) {
		return grpcerrors.FailedPrecondition(nil, "Factories is not enabled for this organization.")
	}
	return nil
}

const subscriptionHostedReason = "Workspace setup does not offer this subscription when a hosted default is configured."
const subscriptionCleanupReason = "Wait for cleanup to finish before you try again."

func subscriptionSetupReason(connection string, hasHostedDefault bool) string {
	if connection == sourceCanceling {
		if hasHostedDefault {
			return subscriptionCleanupReason + " " + subscriptionHostedReason
		}
		return subscriptionCleanupReason
	}
	if hasHostedDefault {
		return subscriptionHostedReason
	}
	switch connection {
	case sourceNotApplicable:
		return "A member account is required to use a subscription."
	case sourceUnknown:
		return "Use a personal sign-in to check your subscription."
	case sourceDisconnected:
		return "Connect your subscription."
	case sourcePending:
		return "Complete subscription sign-in."
	case sourceReconnect:
		return "Reconnect your subscription."
	default:
		return "No subscription model is ready. Check model access and any catalog refresh in progress."
	}
}

type memberSubscriptionStatuses struct {
	codex          codexDiscoveryStatus
	claude, cursor string
}

func (c *workspaceSetupCaller) subscriptionStatuses(db *gorm.DB, setup *workspaceModelSources, cursorStatus string, personalStatusHidden bool) (memberSubscriptionStatuses, error) {
	if !c.user.IsHuman() {
		return memberSubscriptionStatuses{codex: codexDiscoveryStatus{status: sourceNotApplicable}, claude: sourceNotApplicable, cursor: sourceNotApplicable}, nil
	}
	if personalStatusHidden {
		return memberSubscriptionStatuses{codex: codexDiscoveryStatus{status: sourceUnknown}, claude: sourceUnknown, cursor: sourceUnknown}, nil
	}
	now := time.Now()
	var statuses memberSubscriptionStatuses
	var err error
	statuses.codex, err = readCodexDiscoveryStatus(db, setup.subscriptions.codex)
	if err != nil {
		return statuses, err
	}
	statuses.claude, err = readClaudeDiscoveryStatus(db, setup.subscriptions.claude, now)
	if err != nil {
		return statuses, err
	}
	statuses.cursor = cursorStatus
	return statuses, nil
}

func (c *workspaceSetupCaller) discoveryCursorStatus(tx *gorm.DB, personalStatusHidden bool) (string, error) {
	if !c.user.IsHuman() || personalStatusHidden {
		return sourceUnknown, nil
	}
	if err := c.user.CheckCursorAccountForRead(tx); err != nil {
		if errors.Is(err, models.ErrCursorMemberIneligible) {
			return sourceUnknown, nil
		}
		return "", err
	}
	cursor, err := models.FindCursorConnection(tx, c.organization.ID, c.user.ID)
	if errors.Is(err, models.ErrCursorMemberIneligible) || errors.Is(err, gorm.ErrRecordNotFound) {
		return sourceUnknown, nil
	}
	if err != nil {
		return "", err
	}
	status := cursor.Status(time.Now())
	return subscriptionConnectionStatus(status, status == "ready"), nil
}

type codexDiscoveryStatus struct {
	status     string
	waitForRun bool
}

func (s codexDiscoveryStatus) setupReason(hasHostedDefault bool) string {
	switch {
	case s.status == models.CodexConnectionStatusFinishing:
		reason := "Codex saved your credentials. Wait for cleanup to finish."
		if hasHostedDefault {
			return reason + " " + subscriptionHostedReason
		}
		return reason
	case s.waitForRun && !hasHostedDefault:
		return "Wait for active Codex runs to finish or stop them before you reconnect."
	default:
		return subscriptionSetupReason(s.status, hasHostedDefault)
	}
}

func readCodexDiscoveryStatus(db *gorm.DB, connection *models.FactoryCodexConnection) (codexDiscoveryStatus, error) {
	if connection == nil {
		return codexDiscoveryStatus{status: sourceDisconnected}, nil
	}
	status := codexDiscoveryStatus{status: subscriptionConnectionStatus(connection.Status, connection.HasUsableCredentials())}
	switch status.status {
	case sourcePending:
		lease, err := models.FindCodexLoginLease(db, connection.ID)
		if err != nil {
			return status, err
		}
		if lease == nil {
			return codexDiscoveryStatus{status: sourceUnknown}, nil
		}
		task, err := models.FindRunnerTask(db.Select("state", "cancel_requested_at"), lease.TaskID)
		switch {
		case errors.Is(err, models.ErrRunnerTaskNotFound):
			status.status = sourceCanceling
		case err != nil:
			return status, err
		case task.IsTerminal() || task.CancelRequestedAt != nil:
			status.status = sourceCanceling
		}
	case sourceReconnect:
		lease, err := connection.FindBlockingLease(db)
		if err != nil {
			return status, err
		}
		if lease.Login() {
			status.status = sourceCanceling
		} else {
			status.waitForRun = lease != nil
		}
	}
	return status, nil
}

func readClaudeDiscoveryStatus(db *gorm.DB, connection *models.FactoryClaudeConnection, now time.Time) (string, error) {
	if connection == nil {
		return sourceDisconnected, nil
	}
	if connection.HasUsableToken(now) {
		return sourceConnected, nil
	}
	if connection.Status != models.ClaudeConnectionStatusPending {
		return subscriptionConnectionStatus(connection.Status, false), nil
	}
	if connection.LoginActive() && connection.LoginStartedAt != nil && !connection.LoginExpired(now) {
		task, err := models.FindRunnerTask(db.Select("state", "cancel_requested_at"), *connection.LoginTaskID)
		if err != nil && !errors.Is(err, models.ErrRunnerTaskNotFound) {
			return "", err
		}
		if err == nil && !task.IsTerminal() {
			if task.CancelRequestedAt == nil {
				return sourcePending, nil
			}
			// Starting a new sign-in can replace this attempt only before code submission.
			if connection.CodeSubmitted() {
				return sourceCanceling, nil
			}
		}
	}
	switch connection.ResumeStatus {
	case models.ClaudeConnectionStatusReady, models.ClaudeConnectionStatusReconnectRequired:
		return sourceReconnect, nil
	default:
		return sourceDisconnected, nil
	}
}

func subscriptionConnectionStatus(status string, usable bool) string {
	if usable {
		return sourceConnected
	}
	switch status {
	case "pending":
		return sourcePending
	case models.CodexConnectionStatusFinishing:
		return status
	case "ready", "reconnect_required":
		return sourceReconnect
	case "disconnected":
		return sourceDisconnected
	default:
		return sourceUnknown
	}
}

type providerKeySnapshot struct {
	statuses   map[string]string
	ready      map[uuid.UUID]*providerKeyVersion
	newlyReady map[string]bool
}

type providerKeyVersion struct {
	appName   string
	updatedAt *time.Time
	secrets   map[uuid.UUID]*time.Time
}

func (c *workspaceSetupCaller) readProviderKeys(db *gorm.DB, providers []workspaceModelSource, setup *workspaceModelSources) (providerKeySnapshot, error) {
	providerByApp := make(map[string]string, len(providers))
	apps := make([]string, 0, len(providers))
	var checkedKeys []uuid.UUID
	keys := providerKeySnapshot{
		statuses:   make(map[string]string, len(providers)),
		ready:      make(map[uuid.UUID]*providerKeyVersion),
		newlyReady: make(map[string]bool),
	}
	for _, provider := range providers {
		app, err := models.BYOKIntegrationAppName(provider.id)
		if err != nil {
			return providerKeySnapshot{}, err
		}
		providerByApp[app] = provider.id
		apps = append(apps, app)
		keys.statuses[provider.id] = sourceDisconnected
		for id, check := range setup.catalogChecks[provider.id] {
			if check.key != nil {
				checkedKeys = append(checkedKeys, id)
			}
		}
	}
	integrations, err := models.ListIntegrationConnectionVersions(db, c.organization.ID, apps, checkedKeys)
	if err != nil {
		return providerKeySnapshot{}, err
	}
	for _, key := range integrations {
		provider := providerByApp[key.AppName]
		switch {
		case key.State == models.IntegrationStateReady:
			keys.statuses[provider] = sourceConnected
			if checked, tracked := setup.catalogChecks[provider]; tracked {
				_, existed := checked[key.ID]
				_, hasVerifiedSource := setup.ready[provider]
				if !existed && !hasVerifiedSource {
					keys.newlyReady[provider] = true
				}
			}
			version := keys.ready[key.ID]
			if version == nil {
				version = &providerKeyVersion{appName: key.AppName, updatedAt: key.UpdatedAt}
				keys.ready[key.ID] = version
			}
			if key.SecretID != nil {
				if version.secrets == nil {
					version.secrets = make(map[uuid.UUID]*time.Time)
				}
				version.secrets[*key.SecretID] = key.SecretUpdatedAt
			}
		case keys.statuses[provider] == sourceDisconnected:
			keys.statuses[provider] = sourceUnknown
		}
	}
	return keys, nil
}

func (s *workspaceModelSources) discardStaleProviderSources(readyKeys map[uuid.UUID]*providerKeyVersion) map[string]bool {
	changed := make(map[string]bool)
	s.view.Ready = slices.DeleteFunc(s.view.Ready, func(option *pb.WorkspaceModelSource) bool {
		source := s.ready[option.Id]
		if source.key == nil || readyKeys[source.key.ID].matches(source.key, source.secrets) {
			return false
		}
		delete(s.ready, source.id)
		changed[source.id] = true
		return true
	})
	if len(changed) > 0 {
		s.finalizeView()
	}
	for provider, checks := range s.catalogChecks {
		if _, stillReady := s.ready[provider]; stillReady || changed[provider] {
			continue
		}
		for id, check := range checks {
			if version := readyKeys[id]; check.key != nil && version != nil && !version.matches(check.key, check.secrets) {
				changed[provider] = true
				break
			}
		}
	}
	return changed
}

func (v *providerKeyVersion) matches(key *models.Integration, secrets []models.IntegrationSecret) bool {
	if v == nil || v.appName != key.AppName || !reflect.DeepEqual(v.updatedAt, key.UpdatedAt) {
		return false
	}
	if len(v.secrets) != len(secrets) {
		return false
	}
	for _, secret := range secrets {
		updatedAt, exists := v.secrets[secret.ID]
		if !exists || !reflect.DeepEqual(updatedAt, secret.UpdatedAt) {
			return false
		}
	}
	return true
}

func (s *workspaceModelSources) providerSourceReason(id, connection string) string {
	switch {
	case s.policyExcludedProviders[id]:
		return "Ask an administrator to allow an agent model for this provider."
	case connection == sourceDisconnected:
		return "Connect a provider key."
	case connection == sourceUnknown:
		return "No provider key is ready. Check the connection in SuperPlane."
	case slices.ContainsFunc(s.view.Unavailable, func(option *pb.WorkspaceModelSource) bool { return option.GetId() == id }):
		return "SuperPlane could not find a usable agent model. Check the connection and model access."
	default:
		return "No agent model is available under the current model policy."
	}
}
