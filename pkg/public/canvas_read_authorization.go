package public

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
)

func (s *Server) canReadCanvas(ctx context.Context, user *models.User, canvasID uuid.UUID) (bool, error) {
	if user.HasAPIKeyCanvasScope() && !slices.ContainsFunc(user.APIKeyCanvasIDs, func(value string) bool {
		allowedID, err := uuid.Parse(value)
		return err == nil && allowedID == canvasID
	}) {
		return false, nil
	}

	if claims, ok := middleware.GetScopedTokenClaimsFromContext(ctx); ok {
		rule := authorization.AuthorizationRule{
			Resource:           "canvases",
			Action:             "read",
			ResourcePathParams: []string{authorization.CanvasIDPathParam},
		}
		pathParams := map[string]string{authorization.CanvasIDPathParam: canvasID.String()}
		if !authorization.HasRequiredScopedTokenPermission(claims.Scopes, pathParams, rule) {
			return false, nil
		}
	}

	return s.authService.CheckOrganizationPermission(ctx, user.ID.String(), user.OrganizationID.String(), "canvases", "read")
}

func (s *Server) canReadRunnerLogs(ctx context.Context, user *models.User, canvasID uuid.UUID) (bool, error) {
	allowed, err := s.canReadCanvas(ctx, user, canvasID)
	if err != nil || !allowed {
		return false, err
	}

	// Runner logs have no sensitivity classification and can contain organization secrets.
	if user.HasAPIKeyCanvasScope() {
		return false, nil
	}
	rule := authorization.AuthorizationRule{Resource: "secrets", Action: "read"}
	if claims, ok := middleware.GetScopedTokenClaimsFromContext(ctx); ok &&
		!authorization.HasRequiredScopedTokenPermission(claims.Scopes, nil, rule) {
		return false, nil
	}

	return s.authService.CheckOrganizationPermission(ctx, user.ID.String(), user.OrganizationID.String(), rule.Resource, rule.Action)
}
