package grpc

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/secrets"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestSecretServiceDeleteSecretDeniesInvalidAuthorizationContext(t *testing.T) {
	r := support.SetupWithOptions(t, support.SetupOptions{})
	secret, err := support.CreateSecret(t, r, map[string]string{"key": "value"})
	require.NoError(t, err)
	service := NewSecretService(r.Encryptor, r.AuthService)
	orgID := r.Organization.ID.String()
	for _, tc := range []struct {
		name       string
		domainType any
		domainID   any
	}{
		{name: "missing domain"},
		{name: "wrong domain type", domainType: "workspace", domainID: orgID},
		{name: "non-string domain type", domainType: 1, domainID: orgID},
		{name: "missing organization ID", domainType: models.DomainTypeOrganization},
		{name: "non-string organization ID", domainType: models.DomainTypeOrganization, domainID: r.Organization.ID},
		{name: "malformed organization ID", domainType: models.DomainTypeOrganization, domainID: "invalid"},
		{name: "zero organization ID", domainType: models.DomainTypeOrganization, domainID: uuid.Nil.String()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.domainType != nil {
				ctx = context.WithValue(ctx, authorization.DomainTypeContextKey, tc.domainType)
			}
			if tc.domainID != nil {
				ctx = context.WithValue(ctx, authorization.DomainIdContextKey, tc.domainID)
			}
			_, err := service.DeleteSecret(ctx, &pb.DeleteSecretRequest{IdOrName: secret.ID.String()})
			require.Equal(t, codes.NotFound, status.Code(err), "%v", err)
			_, err = models.FindSecretByIDInTransaction(database.DB(ctx), models.DomainTypeOrganization, r.Organization.ID, secret.ID.String())
			require.NoError(t, err)
		})
	}
}
