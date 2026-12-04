package public

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/telemetry"
)

func (s *Server) authorizeWebSocketSubscription(ctx context.Context, w http.ResponseWriter, user *models.User, kind string, pathParams map[string]string, rules ...authorization.AuthorizationRule) bool {
	allowed, err := s.checkWebSocketSubscriptionPermissions(ctx, user, pathParams, rules)
	if allowed && err == nil {
		return true
	}

	telemetry.RecordWebSocketConnectionOutcome(ctx, kind, telemetry.WebSocketConnectionOutcomeAuthError)
	if err != nil {
		log.WithError(err).WithField("kind", kind).Error("failed to authorize WebSocket subscription")
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return false
	}

	http.Error(w, "Forbidden", http.StatusForbidden)
	return false
}

func (s *Server) checkWebSocketSubscriptionPermissions(ctx context.Context, user *models.User, pathParams map[string]string, rules []authorization.AuthorizationRule) (bool, error) {
	for _, rule := range rules {
		allowed, err := s.authService.CheckOrganizationPermission(ctx, user.ID.String(), user.OrganizationID.String(), rule.Resource, rule.Action)
		if err != nil {
			return false, fmt.Errorf("check %s:%s permission: %w", rule.Resource, rule.Action, err)
		}
		if !allowed {
			return false, nil
		}
	}

	var credentialScopes [][]string
	if claims, ok := middleware.GetScopedTokenClaimsFromContext(ctx); ok {
		credentialScopes = append(credentialScopes, claims.Scopes)
	}
	if user.HasAPIKeyCanvasScope() {
		credentialScopes = append(credentialScopes, apiKeyCanvasScopes(user.APIKeyCanvasIDs))
	}

	// Every authenticated restriction must grant access when both apply.
	for _, scopes := range credentialScopes {
		encoded, err := json.Marshal(scopes)
		if err != nil {
			return false, fmt.Errorf("encode credential scopes: %w", err)
		}
		for _, rule := range rules {
			if !authorization.HasRequiredScopedTokenPermissionForScopes(string(encoded), pathParams, rule) {
				return false, nil
			}
		}
	}
	return true, nil
}
