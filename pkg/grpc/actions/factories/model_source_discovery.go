package factories

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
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
	blocker := c.checkDiscoveryCreationAccess(ctx, db, deps, supportSession)
	var blockedReason string
	switch grpcerrors.Code(blocker) {
	case codes.OK:
	case codes.FailedPrecondition, codes.PermissionDenied:
		blockedReason = grpcerrors.StatusMessage(blocker)
	default:
		return nil, blocker
	}
	setup, err := c.modelSources(ctx, db, deps, workspaceModelOptions{
		skipEligibility:                blocker != nil,
		skipSubscriptions:              personalStatusHidden,
		includeSubscriptionConnections: true,
		skipProviderKeys:               !canReadIntegrations,
	})
	if err != nil {
		return nil, err
	}
	hasHostedDefault := setup.hostedDefault.IsSet()

	connections, err := c.subscriptionStatuses(db, setup, personalStatusHidden)
	if err != nil {
		return nil, err
	}
	providers := workspaceProviderSources()
	var providerKeys providerKeySnapshot
	var changedProviders map[string]bool
	if canReadIntegrations {
		providerKeys, err = c.readProviderKeys(db, providers)
		if err != nil {
			return nil, err
		}
		changedProviders = setup.discardStaleProviderSources(providerKeys.ready)
	}
	view := &pb.ListModelSourcesResponse{}
	defaultSource := setup.view.GetDefaultSource()
	if !hasHostedDefault && (personalStatusHidden || !canReadIntegrations) {
		// A hidden connection could change the default when no hosted default is configured.
		defaultSource = ""
	}
	add := func(id, name, connection, reason string) {
		state := creationIneligible
		_, ready := setup.ready[id]
		switch {
		case blocker != nil:
			reason = blockedReason
		case ready:
			state, reason = creationEligible, ""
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
	add(modelSourceSubscription, "Codex subscription", connections.codex, subscriptionSetupReason(connections.codex, hasHostedDefault))
	add(modelSourceClaudeSubscription, "Claude Code subscription", connections.claude, subscriptionSetupReason(connections.claude, hasHostedDefault))
	cursorReason := "Select a default task owner in the browser to use Grok Build."
	if blocker == nil {
		enabled := connections.cursorAvailable
		statusHidden := personalStatusHidden || !c.user.IsHuman()
		if statusHidden {
			enabled, err = models.CursorSubscriptionAvailableWithHostedDefault(db, c.organization.ID, setup.hostedDefault)
			if err != nil {
				return nil, err
			}
		}
		switch {
		case !statusHidden && connections.cursor == sourceUnknown:
			cursorReason = "Grok Build requires an active member account."
		case !enabled:
			cursorReason = "Grok Build is not enabled for this organization."
		}
	}
	add(modelSourceCursorSubscription, "Grok Build subscription", connections.cursor, cursorReason)

	for _, source := range providers {
		allowed := setup.byokAllowed && (source.id != modelSourceCustom || setup.customBYOKAllowed)
		connection := sourceUnknown
		if canReadIntegrations {
			connection = providerKeys.statuses[source.id]
		}
		if !allowed || !canReadIntegrations {
			state, reason := creationIneligible, providerDisabledReason
			if allowed {
				state, reason = sourceUnknown, "You need permission to read integrations to check the provider connection."
				if blocker != nil {
					state, reason = creationIneligible, blockedReason
				}
			}
			view.Sources = append(view.Sources, &pb.ModelSourceStatus{
				Id: source.id, DisplayName: source.name, ConnectionStatus: connection, WorkspaceCreation: state, Reason: reason,
			})
			continue
		}
		reason := setup.providerSourceReason(source.id, connection)
		if changedProviders[source.id] && connection == sourceConnected {
			reason = "The provider connection changed. List model sources again."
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

type memberSubscriptionStatuses struct {
	codex, claude, cursor string
	cursorAvailable       bool
}

func (c *workspaceSetupCaller) subscriptionStatuses(db *gorm.DB, setup *workspaceModelSources, personalStatusHidden bool) (memberSubscriptionStatuses, error) {
	if !c.user.IsHuman() {
		return memberSubscriptionStatuses{codex: sourceNotApplicable, claude: sourceNotApplicable, cursor: sourceNotApplicable}, nil
	}
	if personalStatusHidden {
		return memberSubscriptionStatuses{codex: sourceUnknown, claude: sourceUnknown, cursor: sourceUnknown}, nil
	}
	now := time.Now()
	statuses := memberSubscriptionStatuses{codex: sourceDisconnected, claude: sourceDisconnected}
	if codex := setup.subscriptions.codex; codex != nil {
		statuses.codex = subscriptionConnectionStatus(codex.Status, codex.HasUsableCredentials())
	}
	if claude := setup.subscriptions.claude; claude != nil {
		statuses.claude = subscriptionConnectionStatus(claude.Status, claude.HasUsableToken(now))
	}
	cursor, enabled, err := models.ReadCursorConnectionForMember(db, c.organization.ID, c.user.ID, &setup.hostedDefault)
	if errors.Is(err, models.ErrCursorMemberIneligible) || errors.Is(err, gorm.ErrRecordNotFound) {
		statuses.cursor = sourceUnknown
		return statuses, nil
	}
	if err != nil {
		return statuses, err
	}
	status := cursor.Status(now)
	statuses.cursor = subscriptionConnectionStatus(status, status == "ready")
	statuses.cursorAvailable = enabled
	return statuses, nil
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

type providerKeySnapshot struct {
	statuses map[string]string
	ready    map[uuid.UUID]string
}

func (c *workspaceSetupCaller) readProviderKeys(db *gorm.DB, providers []workspaceModelSource) (providerKeySnapshot, error) {
	providerByApp := make(map[string]string, len(providers))
	apps := make([]string, 0, len(providers))
	keys := providerKeySnapshot{
		statuses: make(map[string]string, len(providers)),
		ready:    make(map[uuid.UUID]string),
	}
	for _, provider := range providers {
		app, err := models.BYOKIntegrationAppName(provider.id)
		if err != nil {
			return providerKeySnapshot{}, err
		}
		providerByApp[app] = provider.id
		apps = append(apps, app)
		keys.statuses[provider.id] = sourceDisconnected
	}
	integrations, err := models.ListIntegrations(db.Select("id", "app_name", "state").Where("app_name IN ?", apps), c.organization.ID)
	if err != nil {
		return providerKeySnapshot{}, err
	}
	for _, key := range integrations {
		provider := providerByApp[key.AppName]
		switch {
		case key.State == models.IntegrationStateReady:
			keys.statuses[provider] = sourceConnected
			keys.ready[key.ID] = provider
		case keys.statuses[provider] == sourceDisconnected:
			keys.statuses[provider] = sourceUnknown
		}
	}
	return keys, nil
}

func (s *workspaceModelSources) discardStaleProviderSources(readyKeys map[uuid.UUID]string) map[string]bool {
	changed := make(map[string]bool)
	s.view.Ready = slices.DeleteFunc(s.view.Ready, func(option *pb.WorkspaceModelSource) bool {
		source := s.ready[option.Id]
		if source.key == nil || readyKeys[source.key.ID] == source.id {
			return false
		}
		delete(s.ready, source.id)
		changed[source.id] = true
		return true
	})
	if len(changed) > 0 {
		s.finalizeView()
	}
	return changed
}

func (s *workspaceModelSources) providerSourceReason(id, connection string) string {
	switch {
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
