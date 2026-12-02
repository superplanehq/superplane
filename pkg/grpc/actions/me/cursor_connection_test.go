package me

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

func TestCursorConnectionEndpointsOnlyAccessTheCallingMember(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursorAgent))
	c, _, err := models.BeginCursorLogin(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.NoError(t, c.SetLoginURL(db, "https://cursor.com/sign-in"))
	for _, delegated := range []metadata.MD{
		metadata.Pairs(authentication.TokenScopesMetadataKey, `["canvases:read"]`),
		metadata.Pairs(authentication.SupportSessionMetadataKey, "true"),
	} {
		member, _ := metadata.FromIncomingContext(meContext(r))
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Join(member, delegated))
		_, err := DescribeCursorConnection(ctx)
		require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	}
	other := models.User{OrganizationID: r.Organization.ID, Type: models.UserTypeHuman, Name: "Other member"}
	require.NoError(t, db.Create(&other).Error)
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("x-organization-id", r.Organization.ID.String(), "x-user-id", other.ID.String()))
	status, err := DescribeCursorConnection(ctx)
	require.NoError(t, err)
	require.Equal(t, "disconnected", status.GetStatus())
	require.Empty(t, status.GetLoginUrl())
	_, err = (&CursorLogins{}).Disconnect(ctx)
	require.NoError(t, err)
	status, err = DescribeCursorConnection(meContext(r))
	require.NoError(t, err)
	require.Equal(t, "https://cursor.com/sign-in", status.GetLoginUrl())
	require.NoError(t, c.Complete(db, r.Encryptor, "private-member-key", time.Now().Add(time.Hour)))
	status, err = DescribeCursorConnection(meContext(r))
	require.NoError(t, err)
	require.Equal(t, "connected", status.GetStatus())
	require.Empty(t, status.GetLoginUrl())
}

func TestDisabledCursorConnectionBlocksSignInAndAllowsDisconnect(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	db := database.DB(ctx)
	logins := &CursorLogins{}
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursorAgent))
	c, _, err := models.BeginCursorLogin(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.NoError(t, c.SetLoginURL(db, "https://cursor.com/sign-in"))
	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureCursorAgent))

	status, err := DescribeCursorConnection(ctx)
	require.NoError(t, err)
	require.False(t, status.GetAvailable())
	require.Equal(t, "disconnected", status.GetStatus())
	require.Empty(t, status.GetLoginUrl())
	_, err = logins.Start(ctx, r.Encryptor)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))

	status, err = logins.Disconnect(ctx)
	require.NoError(t, err)
	require.False(t, status.GetAvailable())
	c, err = models.FindCursorConnection(db, r.User)
	require.NoError(t, err)
	require.Nil(t, c)
}
