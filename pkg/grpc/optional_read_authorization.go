package grpc

import (
	"context"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"google.golang.org/grpc/metadata"
)

func canReadOptionalFields(ctx context.Context, auth authorization.Authorization, organizationID, resource string) (bool, error) {
	return canAccessOptionalFields(ctx, auth, organizationID, authorization.AuthorizationRule{Resource: resource, Action: "read"})
}

func canAccessOptionalFields(ctx context.Context, auth authorization.Authorization, organizationID string, rule authorization.AuthorizationRule) (bool, error) {
	userID, err := userIDFromContext(ctx)
	if err != nil {
		return false, err
	}

	for _, scopes := range metadata.ValueFromIncomingContext(ctx, authentication.TokenScopesMetadataKey) {
		if scopes == "" || !authorization.HasRequiredScopedTokenPermissionForScopes(scopes, nil, rule) {
			return false, nil
		}
	}

	allowed, err := auth.CheckOrganizationPermission(ctx, userID, organizationID, rule.Resource, rule.Action)
	if err != nil {
		return false, grpcerrors.Internal(err, "failed to check optional field permissions")
	}
	return allowed, nil
}
