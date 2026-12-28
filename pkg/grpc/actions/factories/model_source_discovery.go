package factories

import (
	"context"
	"errors"
	"slices"
	"time"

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
	sourceConnected        = "connected"
	sourceDisconnected     = "disconnected"
	sourcePending          = "pending"
	sourceReconnect        = "reconnect_required"
	sourceNotApplicable    = "not_applicable"
	sourceUnknown          = "unknown"
	creationEligible       = "eligible"
	creationIneligible     = "ineligible"
	providerDisabledReason = "This provider is not enabled for the organization."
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
	canReadIntegrations, err := c.canReadProviderKeyStatus(ctx, deps)
	if err != nil {
		return nil, err
	}
	setup, err := c.modelSources(ctx, db, deps, workspaceModelOptions{
		skipSubscriptions: personalStatusHidden,
		skipProviderKeys:  !canReadIntegrations,
	})
	if err != nil {
		return nil, err
	}
	hasHostedDefault := setup.hostedDefault.IsSet()
	blocker := c.checkDiscoveryCreationAccess(ctx, db, deps, supportSession)
	var blockedReason string
	switch grpcerrors.Code(blocker) {
	case codes.OK:
	case codes.FailedPrecondition, codes.PermissionDenied:
		blockedReason = grpcerrors.StatusMessage(blocker)
	default:
		return nil, blocker
	}

	connections, err := c.subscriptionConnections(db, personalStatusHidden)
	if err != nil {
		return nil, err
	}
	view := &pb.ListModelSourcesResponse{}
	defaultSource := setup.view.GetDefaultSource()
	if !hasHostedDefault && (personalStatusHidden || !canReadIntegrations) {
		// A hidden connection could change the default when no hosted default is configured.
		defaultSource = ""
	}
	add := func(id, name, connection, reason string) {
		state := creationIneligible
		if connection == sourceUnknown && !hasHostedDefault && (id == modelSourceSubscription || id == modelSourceClaudeSubscription) {
			state = sourceUnknown
		}
		if _, ready := setup.ready[id]; ready {
			state, reason = creationEligible, ""
		}
		if blockedReason != "" && state != creationIneligible {
			state, reason = creationIneligible, blockedReason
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
	add(modelSourceSubscription, "Codex subscription", connections.codex, subscriptionSetupReason(connections.codex, hasHostedDefault))
	add(modelSourceClaudeSubscription, "Claude Code subscription", connections.claude, subscriptionSetupReason(connections.claude, hasHostedDefault))
	cursorReason := "Select a default task owner in the browser to use Grok Build."
	if enabled, err := models.CursorSubscriptionAvailableWithHostedDefault(db, c.organization.ID, setup.hostedDefault); err != nil {
		return nil, err
	} else if !enabled {
		cursorReason = "Grok Build is not enabled for this organization."
	}
	add(modelSourceCursorSubscription, "Grok Build subscription", connections.cursor, cursorReason)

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
		if !canReadIntegrations {
			state, reason := creationIneligible, providerDisabledReason
			if allowed {
				state, reason = sourceUnknown, "You need permission to read integrations to check the provider connection."
				if blockedReason != "" {
					state, reason = creationIneligible, blockedReason
				}
			}
			view.Sources = append(view.Sources, &pb.ModelSourceStatus{
				Id: source.id, DisplayName: source.name, ConnectionStatus: sourceUnknown, WorkspaceCreation: state, Reason: reason,
			})
			continue
		}
		connection := keyStatuses[source.id]
		reason := setup.providerSourceReason(source.id, connection, allowed)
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

func (c *workspaceSetupCaller) checkDiscoveryCreationAccess(ctx context.Context, db *gorm.DB, deps IntakeDependencies, supportSession bool) error {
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
	if err := c.requireCreate(ctx, db, deps); err != nil {
		return err
	}
	return checkWorkspaceSetupBilling(db, c.organization)
}

func subscriptionSetupReason(connection string, hasHostedDefault bool) string {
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
		if hasHostedDefault {
			return "Subscription sources are not offered by workspace init when hosted models are configured."
		}
		return "No subscription model is ready. Check model access and any catalog refresh in progress."
	}
}

type memberSubscriptionConnections struct{ codex, claude, cursor string }

func (c *workspaceSetupCaller) subscriptionConnections(db *gorm.DB, personalStatusHidden bool) (memberSubscriptionConnections, error) {
	if !c.user.IsHuman() {
		return memberSubscriptionConnections{sourceNotApplicable, sourceNotApplicable, sourceNotApplicable}, nil
	}
	if personalStatusHidden {
		return memberSubscriptionConnections{sourceUnknown, sourceUnknown, sourceUnknown}, nil
	}
	org, member, now := c.organization.ID, c.user.ID, time.Now()
	connections := memberSubscriptionConnections{codex: sourceDisconnected, claude: sourceDisconnected}
	codex, err := models.FindCodexConnection(db, org, member)
	switch {
	case err == nil:
		connections.codex = subscriptionConnectionStatus(codex.Status, codex.HasUsableCredentials())
	case !errors.Is(err, models.ErrCodexConnectionNotFound):
		return connections, err
	}
	claude, err := models.FindClaudeConnection(db, org, member)
	switch {
	case err == nil:
		connections.claude = subscriptionConnectionStatus(claude.Status, claude.HasUsableToken(now))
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

func subscriptionConnectionStatus(status string, usable bool) string {
	if usable {
		return sourceConnected
	}
	switch status {
	case "pending", "finishing":
		return sourcePending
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
	statuses := make(map[string]string, len(providers))
	for _, provider := range providers {
		app, err := models.BYOKIntegrationAppName(provider.id)
		if err != nil {
			return nil, err
		}
		providerByApp[app] = provider.id
		apps = append(apps, app)
		statuses[provider.id] = sourceDisconnected
	}
	keys, err := models.ListIntegrations(db.Select("app_name", "state").Where("app_name IN ?", apps), c.organization.ID)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		provider := providerByApp[key.AppName]
		switch {
		case key.State == models.IntegrationStateReady:
			statuses[provider] = sourceConnected
		case statuses[provider] == sourceDisconnected:
			statuses[provider] = sourceUnknown
		}
	}
	return statuses, nil
}

func (s *workspaceModelSources) providerSourceReason(id, connection string, allowed bool) string {
	switch {
	case !allowed:
		return providerDisabledReason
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
