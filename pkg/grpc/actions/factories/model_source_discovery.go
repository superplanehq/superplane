package factories

import (
	"context"
	"errors"
	"slices"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"gorm.io/gorm"
)

const (
	sourceConnected     = "connected"
	sourceDisconnected  = "disconnected"
	sourcePending       = "pending"
	sourceCanceling     = models.CodexConnectionStatusCanceling
	sourceReconnect     = "reconnect_required"
	sourceNotApplicable = "not_applicable"
	sourceUnknown       = "unknown"
	creationEligible    = "eligible"
	creationIneligible  = "ineligible"
)

func ListModelSources(ctx context.Context, deps IntakeDependencies, organizationID string) (*pb.ListModelSourcesResponse, error) {
	db := database.DB(ctx)
	caller, err := loadWorkspaceSetupCaller(ctx, db, organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not load the organization member.")
	}
	view, err := caller.discoverModelSources(ctx, db, deps)
	return view, factoryErrorToStatus(err, "Could not load model sources.")
}

func (c *workspaceSetupCaller) discoverModelSources(ctx context.Context, db *gorm.DB, deps IntakeDependencies) (*pb.ListModelSourcesResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	_, scoped := md[authentication.TokenScopesMetadataKey]
	supportSession := authentication.IsSupportSessionFromMetadata(ctx)
	personalStatusHidden := scoped || supportSession
	setup, err := c.modelSources(ctx, db, deps, workspaceModelOptions{skipSubscriptions: personalStatusHidden})
	if err != nil {
		return nil, err
	}
	blocker := c.checkDiscoveryCreationAccess(ctx, db, deps, supportSession)
	checkedBilling := blocker == nil
	if checkedBilling {
		blocker = checkWorkspaceSetupBilling(db, c.organization)
	}
	var accessState, accessReason string
	switch grpcerrors.Code(blocker) {
	case codes.OK:
	case codes.FailedPrecondition, codes.PermissionDenied:
		accessState, accessReason = creationIneligible, grpcerrors.StatusMessage(blocker)
	default:
		if !checkedBilling {
			return nil, blocker
		}
		log.WithError(blocker).Warnf("Could not verify billing for model source discovery in organization %s", c.organization.ID)
		accessState, accessReason = sourceUnknown, "SuperPlane could not verify billing. Try again later."
	}

	connections, err := c.subscriptionConnections(db, personalStatusHidden)
	if err != nil {
		return nil, err
	}
	view := &pb.ListModelSourcesResponse{}
	defaultSource := setup.view.GetDefaultSource()
	if personalStatusHidden && !setup.hostedConfigured {
		// A personal connection could change the default when hosted models are unavailable.
		defaultSource = ""
	}
	add := func(id, name, connection, reason string) {
		state := creationIneligible
		if connection == sourceUnknown && !setup.hostedConfigured && (id == modelSourceSubscription || id == modelSourceClaudeSubscription) {
			state = sourceUnknown
		}
		if _, ready := setup.ready[id]; ready {
			state, reason = creationEligible, ""
		}
		switch {
		case state == creationEligible && accessState != "",
			state == sourceUnknown && accessState == creationIneligible:
			state, reason = accessState, accessReason
		}
		if id == defaultSource && state == creationEligible {
			view.DefaultSource = id
		}
		view.Sources = append(view.Sources, &pb.ModelSourceStatus{
			Id: id, DisplayName: name, ConnectionStatus: connection, WorkspaceCreation: state, Reason: reason,
		})
	}

	hostedReason := "No hosted default is configured."
	if setup.hostedConfigured {
		hostedReason = "No hosted model is available under the current model policy."
	}
	add(modelSourceHosted, "SuperPlane-hosted models", sourceNotApplicable, hostedReason)
	codexReason := subscriptionSetupReason(connections.codex, setup.hostedConfigured)
	if connections.codexRunBlocksReconnect && !setup.hostedConfigured {
		codexReason = "Wait for active Codex runs to finish or stop them before you reconnect."
	}
	add(modelSourceSubscription, "Codex subscription", connections.codex, codexReason)
	claudeReason := subscriptionSetupReason(connections.claude, setup.hostedConfigured)
	if connections.claudeRunBlocksReconnect && !setup.hostedConfigured {
		claudeReason = "Wait for active Claude Code runs to finish or stop them before you reconnect."
	}
	add(modelSourceClaudeSubscription, "Claude Code subscription", connections.claude, claudeReason)
	cursorEnabled, err := models.CursorSubscriptionAvailable(db, c.organization.ID)
	if err != nil {
		return nil, err
	}
	cursorReason := "Select the Grok Build subscription during workspace setup in your browser. Setup uses your connection."
	switch {
	case !cursorEnabled:
		cursorReason = "Grok Build is not enabled for this organization."
	case setup.hostedConfigured:
		cursorReason = "Grok Build is unavailable during workspace setup when a hosted default is configured."
	}
	add(modelSourceCursorSubscription, "Grok Build subscription", connections.cursor, cursorReason)

	canReadIntegrations := false
	if discoveryTokenAllows(ctx, "integrations", "read") {
		canReadIntegrations, err = deps.AuthService.CheckOrganizationPermission(ctx, c.user.ID.String(), c.organization.ID.String(), "integrations", "read")
		if err != nil {
			return nil, err
		}
	}
	providers := workspaceProviderSources()
	var keyStatuses map[string]string
	if canReadIntegrations {
		keyStatuses, err = c.providerKeyStatuses(db, providers)
		if err != nil {
			return nil, err
		}
	}
	for _, source := range providers {
		allowed := setup.byokAllowed && (source.id != modelSourceCustom || setup.customBYOKAllowed)
		connection, reason := setup.providerSourceStatus(source.id, allowed, keyStatuses)
		if allowed && !canReadIntegrations && accessState == creationIneligible {
			reason = accessReason
		}
		add(source.id, source.name, connection, reason)
	}
	return view, nil
}

func (c *workspaceSetupCaller) checkDiscoveryCreationAccess(ctx context.Context, db *gorm.DB, deps IntakeDependencies, supportSession bool) error {
	if supportSession {
		return grpcerrors.PermissionDenied(nil, "Sign in as yourself to create a workspace.")
	}
	if !discoveryTokenAllows(ctx, "factories", "create") || !discoveryTokenAllows(ctx, "factories", "update") {
		return grpcerrors.PermissionDenied(nil, "The credential does not allow workspace creation.")
	}
	return c.requireCreate(ctx, db, deps)
}

func discoveryTokenAllows(ctx context.Context, resource, action string) bool {
	md, _ := metadata.FromIncomingContext(ctx)
	rule := authorization.AuthorizationRule{Resource: resource, Action: action}
	for _, scopes := range md.Get(authentication.TokenScopesMetadataKey) {
		if scopes == "" || !authorization.HasRequiredScopedTokenPermissionForScopes(scopes, nil, rule) {
			return false
		}
	}
	return true
}

func subscriptionSetupReason(connection string, hasHostedDefault bool) string {
	var cleanupReason string
	switch connection {
	case models.CodexConnectionStatusFinishing:
		cleanupReason = "Codex saved your credentials. Wait for cleanup to finish."
	case sourceCanceling:
		cleanupReason = "You cannot complete this sign-in. Wait for cleanup to finish before you try again."
	}
	if hasHostedDefault {
		const hostedReason = "Workspace creation does not offer this subscription when a hosted default is configured."
		if cleanupReason != "" {
			return cleanupReason + " " + hostedReason
		}
		return hostedReason
	}
	if cleanupReason != "" {
		return cleanupReason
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

type memberSubscriptionConnections struct {
	codex, claude, cursor    string
	codexRunBlocksReconnect  bool
	claudeRunBlocksReconnect bool
}

func (c *workspaceSetupCaller) subscriptionConnections(db *gorm.DB, personalStatusHidden bool) (memberSubscriptionConnections, error) {
	if !c.user.IsHuman() {
		return memberSubscriptionConnections{codex: sourceNotApplicable, claude: sourceNotApplicable, cursor: sourceNotApplicable}, nil
	}
	if personalStatusHidden {
		return memberSubscriptionConnections{codex: sourceUnknown, claude: sourceUnknown, cursor: sourceUnknown}, nil
	}
	org, member, now := c.organization.ID, c.user.ID, time.Now()
	connections := memberSubscriptionConnections{codex: sourceDisconnected, claude: sourceDisconnected}
	codex, err := models.FindCodexConnection(db, org, member)
	switch {
	case err == nil:
		if codex.Status == models.CodexConnectionStatusPending {
			if err := codex.AttachLoginLease(db); err != nil {
				return connections, err
			}
		}
		connections.codex = subscriptionConnectionStatus(codexConnectionViewStatus(codex), codex.HasUsableCredentials())
		switch {
		case connections.codex == sourcePending && codex.LoginTaskTerminal:
			connections.codex = sourceCanceling
		case codex.Status == models.CodexConnectionStatusReconnectRequired:
			lease, err := codex.FindBlockingLease(db)
			if err != nil {
				return connections, err
			}
			switch {
			case lease.Login():
				connections.codex = sourceCanceling
			case lease != nil:
				connections.codexRunBlocksReconnect = true
			}
		}
	case !errors.Is(err, models.ErrCodexConnectionNotFound):
		return connections, err
	}
	claude, err := models.FindClaudeConnection(db, org, member)
	switch {
	case err == nil:
		connections.claude, err = claudeDiscoveryConnectionStatus(db, claude, now)
		if err != nil {
			return connections, err
		}
		if connections.claude == sourceReconnect {
			connections.claudeRunBlocksReconnect, err = claude.HasActiveRuns(db)
			if err != nil {
				return connections, err
			}
		}
	case !errors.Is(err, models.ErrClaudeConnectionNotFound):
		return connections, err
	}
	cursor, err := models.FindCursorConnection(db, org, member)
	if err != nil {
		return connections, err
	}
	status := cursor.Status(now)
	connections.cursor = subscriptionConnectionStatus(status, status == "ready")
	return connections, nil
}

func claudeDiscoveryConnectionStatus(db *gorm.DB, connection *models.FactoryClaudeConnection, now time.Time) (string, error) {
	if connection.HasUsableToken(now) {
		return sourceConnected, nil
	}
	if connection.Status != models.ClaudeConnectionStatusPending {
		return subscriptionConnectionStatus(connection.Status, false), nil
	}
	if connection.LoginActive() && connection.LoginStartedAt != nil && !connection.LoginExpired(now) {
		task, err := models.FindRunnerTask(db.Select("state", "cancel_requested_at"), *connection.LoginTaskID)
		if err == nil && !task.IsTerminal() {
			if task.CancelRequestedAt == nil {
				return sourcePending, nil
			}
			// A new sign-in can replace this attempt only if no code was submitted.
			if connection.CodeSubmitted() {
				return sourceCanceling, nil
			}
		}
		if err != nil && !errors.Is(err, models.ErrRunnerTaskNotFound) {
			return "", err
		}
	}
	if connection.ResumeStatus == models.ClaudeConnectionStatusReady || connection.ResumeStatus == models.ClaudeConnectionStatusReconnectRequired {
		return sourceReconnect, nil
	}
	return sourceDisconnected, nil
}

func subscriptionConnectionStatus(status string, usable bool) string {
	if usable {
		return sourceConnected
	}
	switch status {
	case "pending":
		return sourcePending
	case models.CodexConnectionStatusFinishing, sourceCanceling:
		return status
	case "ready", "reconnect_required":
		return sourceReconnect
	case "disconnected":
		return sourceDisconnected
	default:
		return sourceUnknown
	}
}

func (c *workspaceSetupCaller) providerKeyStatuses(db *gorm.DB, providers []workspaceModelSource) (map[string]string, error) {
	providerByApp := make(map[string]string, len(providers))
	apps := make([]string, 0, len(providers))
	for _, provider := range providers {
		app, err := models.BYOKIntegrationAppName(provider.id)
		if err != nil {
			return nil, err
		}
		providerByApp[app] = provider.id
		apps = append(apps, app)
	}
	keys, err := models.ListIntegrations(db.Select("app_name", "state").Where("app_name IN ?", apps), c.organization.ID)
	if err != nil {
		return nil, err
	}
	statuses := make(map[string]string, len(apps))
	for _, key := range keys {
		provider := providerByApp[key.AppName]
		if key.State == models.IntegrationStateReady {
			statuses[provider] = sourceConnected
		} else if statuses[provider] == "" {
			statuses[provider] = sourceUnknown
		}
	}
	return statuses, nil
}

func (s *workspaceModelSources) providerSourceStatus(id string, allowed bool, keyStatuses map[string]string) (string, string) {
	connection := keyStatuses[id]
	if keyStatuses == nil {
		connection = sourceUnknown
	} else if connection == "" {
		connection = sourceDisconnected
	}
	switch {
	case !allowed:
		return connection, "This provider is not enabled for the organization."
	case slices.Contains(s.providersExcludedByPolicy, id):
		return connection, "Ask an administrator to allow a model for this provider."
	case keyStatuses == nil:
		return connection, "You need permission to read integrations to check the provider connection."
	case connection == sourceDisconnected:
		return connection, "Connect a provider key."
	case connection == sourceUnknown:
		return connection, "No provider key is ready. Check the connection in SuperPlane."
	case slices.ContainsFunc(s.view.Unavailable, func(option *pb.WorkspaceModelSource) bool { return option.GetId() == id }):
		return connection, "SuperPlane could not find a usable agent model. Check the connection and model access."
	default:
		return connection, "No agent model is available under the current model policy."
	}
}
