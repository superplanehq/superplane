package me

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/superplanehq/superplane/pkg/authentication"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	pb "github.com/superplanehq/superplane/pkg/protos/me"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

func TestPersonalTokenMutationsRejectScopeMetadata(t *testing.T) {
	for _, scope := range []struct{ name, value string }{
		{"present", `["canvases:read"]`},
		{"empty", ""},
		{"malformed", "not JSON"},
	} {
		t.Run(scope.name, func(t *testing.T) {
			// Use synthetic identities and incomplete requests. Scope denial must
			// take precedence over request validation and user lookup.
			ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(
				"x-organization-id", uuid.NewString(),
				"x-user-id", uuid.NewString(),
				authentication.TokenScopesMetadataKey, scope.value,
			))

			_, err := CreateToken(ctx, &pb.CreateTokenRequest{})
			assert.Equal(t, codes.PermissionDenied, grpcerrors.Code(err), "create")

			_, err = RegenerateToken(ctx)
			assert.Equal(t, codes.PermissionDenied, grpcerrors.Code(err), "regenerate")

			_, err = RevokeToken(ctx, &pb.RevokeTokenRequest{})
			assert.Equal(t, codes.PermissionDenied, grpcerrors.Code(err), "revoke")
		})
	}
}
