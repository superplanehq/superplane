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

func (s *Server) canReadLegacyRunnerLogs(ctx context.Context, user *models.User) (bool, error) {
	return s.canReadOrganizationResource(ctx, user, "secrets")
}

func (s *Server) canReadOrganizationResource(ctx context.Context, user *models.User, resource string) (bool, error) {
	if user.HasAPIKeyCanvasScope() {
		return false, nil
	}
	rule := authorization.AuthorizationRule{Resource: resource, Action: "read"}
	if claims, ok := middleware.GetScopedTokenClaimsFromContext(ctx); ok &&
		!authorization.HasRequiredScopedTokenPermission(claims.Scopes, nil, rule) {
		return false, nil
	}

	return s.authService.CheckOrganizationPermission(ctx, user.ID.String(), user.OrganizationID.String(), rule.Resource, rule.Action)
}
