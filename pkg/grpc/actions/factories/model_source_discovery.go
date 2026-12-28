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
	hosted, err := models.GetInstallationDefaultHostedLLMModel(db)
	if err != nil {
		return nil, err
	}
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
	if !hosted.IsSet() && (personalStatusHidden || !canReadIntegrations) {
		// A hidden connection could change the default when no hosted default is configured.
		defaultSource = ""
	}
	add := func(id, name, connection, reason string) {
		state := creationIneligible
		if connection == sourceUnknown && !hosted.IsSet() && (id == modelSourceSubscription || id == modelSourceClaudeSubscription) {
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
	if hosted.IsSet() {
		hostedReason = "No hosted model is available under the current model policy."
	}
	add(modelSourceHosted, "SuperPlane-hosted models", sourceNotApplicable, hostedReason)
	add(modelSourceSubscription, "Codex subscription", connections.codex, subscriptionSetupReason(connections.codex, hosted.IsSet()))
	add(modelSourceClaudeSubscription, "Claude Code subscription", connections.claude, subscriptionSetupReason(connections.claude, hosted.IsSet()))
	cursorReason := "Select a default task owner in the browser to use Grok Build."
	if enabled, err := models.CursorSubscriptionAvailable(db, c.organization.ID); err != nil {
		return nil, err
	} else if !enabled {
		cursorReason = "Grok Build is not enabled for this organization."
	}
	add(modelSourceCursorSubscription, "Grok Build subscription", connections.cursor, cursorReason)

	for _, source := range workspaceProviderSources() {
		allowed, err := models.OrganizationBYOKAccess(db, c.organization.ID, source.id)
		if err != nil {
			return nil, err
		}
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
		connection, reason, err := c.providerSourceStatus(db, setup, source.id, allowed)
		if err != nil {
			return nil, err
		}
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

func (c *workspaceSetupCaller) providerSourceStatus(db *gorm.DB, setup *workspaceModelSources, id string, allowed bool) (string, string, error) {
	app, err := models.BYOKIntegrationAppName(id)
	if err != nil {
		return "", "", err
	}
	keys, err := models.ListIntegrations(db.Select("state").Where("app_name = ?", app), c.organization.ID)
	if err != nil {
		return "", "", err
	}
	connection := sourceDisconnected
	if len(keys) > 0 {
		connection = sourceUnknown
	}
	if slices.ContainsFunc(keys, func(key models.Integration) bool { return key.State == models.IntegrationStateReady }) {
		connection = sourceConnected
	}
	switch {
	case !allowed:
		return connection, providerDisabledReason, nil
	case connection == sourceDisconnected:
		return connection, "Connect a provider key.", nil
	case connection == sourceUnknown:
		return connection, "No provider key is ready. Check the connection in SuperPlane.", nil
	case slices.ContainsFunc(setup.view.Unavailable, func(option *pb.WorkspaceModelSource) bool { return option.GetId() == id }):
		return connection, "SuperPlane could not find a usable agent model. Check the connection and model access.", nil
	default:
		return connection, "No agent model is available under the current model policy.", nil
	}
}
