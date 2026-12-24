package apikeys

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/api_keys"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

func TestCreateAPIKeyStoresExpirationAndCanvasScope(t *testing.T) {
	r := support.Setup(t)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	expiresAt := time.Now().Add(time.Hour).UTC()

	response, err := CreateAPIKey(apiKeyContext(r), &pb.CreateAPIKeyRequest{
		Name:      "ci-bot",
		Role:      models.RoleOrgOperator,
		ExpiresAt: timestamppb.New(expiresAt),
		CanvasIds: []string{canvas.ID.String()},
	}, r.AuthService)
	require.NoError(t, err)
	require.NotNil(t, response.ApiKey)
	require.Equal(t, []string{canvas.ID.String()}, response.ApiKey.CanvasIds)
	require.Equal(t, expiresAt.Unix(), response.ApiKey.ExpiresAt.AsTime().Unix())

	var user models.User
	require.NoError(t, database.Conn().First(&user, "id = ?", response.ApiKey.Id).Error)
	require.Equal(t, []string{canvas.ID.String()}, []string(user.APIKeyCanvasIDs))
	require.NotNil(t, user.APIKeyExpiresAt)
	require.Equal(t, expiresAt.Unix(), user.APIKeyExpiresAt.Unix())
}

func TestCreateAPIKeyRejectsDuplicateName(t *testing.T) {
	r := support.Setup(t)

	_, err := CreateAPIKey(apiKeyContext(r), &pb.CreateAPIKeyRequest{
		Name: "ci-bot",
		Role: models.RoleOrgOperator,
	}, r.AuthService)
	require.NoError(t, err)

	_, err = CreateAPIKey(apiKeyContext(r), &pb.CreateAPIKeyRequest{
		Name: "  ci-bot  ",
		Role: models.RoleOrgOperator,
	}, r.AuthService)
	require.Error(t, err)
	require.Equal(t, codes.AlreadyExists, grpcerrors.Code(err))
	require.Equal(t, "API key with the same name already exists", grpcerrors.StatusMessage(err))

	keys, err := models.FindAPIKeysByOrganization(database.Conn(), r.Organization.ID.String())
	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.Equal(t, "ci-bot", keys[0].Name)
}

func TestCreateAPIKeyReusesDeletedName(t *testing.T) {
	r := support.Setup(t)
	ctx := apiKeyContext(r)

	original, err := CreateAPIKey(ctx, &pb.CreateAPIKeyRequest{
		Name: "ci-bot",
		Role: models.RoleOrgOperator,
	}, r.AuthService)
	require.NoError(t, err)
	originalHash := crypto.HashToken(original.Token)
	originalUser, err := models.FindActiveUserByTokenHash(originalHash)
	require.NoError(t, err)
	require.Equal(t, original.ApiKey.Id, originalUser.ID.String())

	_, err = DeleteAPIKey(ctx, &pb.DeleteAPIKeyRequest{Id: original.ApiKey.Id}, r.AuthService)
	require.NoError(t, err)

	replacement, err := CreateAPIKey(ctx, &pb.CreateAPIKeyRequest{
		Name: "  ci-bot  ",
		Role: models.RoleOrgOperator,
	}, r.AuthService)
	require.NoError(t, err)
	require.Equal(t, "ci-bot", replacement.ApiKey.Name)
	require.NotEqual(t, original.ApiKey.Id, replacement.ApiKey.Id)
	require.NotEmpty(t, replacement.Token)
	require.NotEqual(t, originalHash, crypto.HashToken(replacement.Token))

	var deleted models.User
	require.NoError(t, database.DB(ctx).Unscoped().First(&deleted, "id = ?", original.ApiKey.Id).Error)
	require.True(t, deleted.DeletedAt.Valid)
	require.Equal(t, "ci-bot", deleted.Name)
	require.Empty(t, deleted.TokenHash)
	_, err = models.FindActiveUserByTokenHash(originalHash)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	list, err := ListAPIKeys(ctx)
	require.NoError(t, err)
	require.Len(t, list.ApiKeys, 1)
	require.Equal(t, replacement.ApiKey.Id, list.ApiKeys[0].Id)
}

func TestCreateAPIKeyRejectsInvalidCanvasScope(t *testing.T) {
	r := support.Setup(t)

	_, err := CreateAPIKey(apiKeyContext(r), &pb.CreateAPIKeyRequest{
		Name:      "ci-bot",
		Role:      models.RoleOrgOperator,
		CanvasIds: []string{"not-a-canvas-id"},
	}, r.AuthService)

	require.Error(t, err)
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
}

func apiKeyContext(r *support.ResourceRegistry) context.Context {
	return metadata.NewIncomingContext(
		context.Background(),
		metadata.Pairs(
			"x-organization-id", r.Organization.ID.String(),
			"x-user-id", r.User.String(),
		),
	)
}

func TestSuspensionRevokesDelegatedAPIKeys(t *testing.T) {
	r := support.Setup(t)
	parent, err := CreateAPIKey(apiKeyContext(r), &pb.CreateAPIKeyRequest{
		Name: "parent", Role: models.RoleOrgAdmin,
	}, r.AuthService)
	require.NoError(t, err)
	caller := metadata.NewIncomingContext(t.Context(), metadata.Pairs(
		"x-organization-id", r.Organization.ID.String(), "x-user-id", parent.ApiKey.Id,
	))
	child, err := CreateAPIKey(caller, &pb.CreateAPIKeyRequest{
		Name: "child", Role: models.RoleOrgOperator,
	}, r.AuthService)
	require.NoError(t, err)

	db := database.DB(t.Context())
	key, err := models.FindActiveUserByIDInTransaction(db, r.Organization.ID.String(), child.ApiKey.Id)
	require.NoError(t, err)
	require.NotNil(t, key.CreatedBy)
	require.Equal(t, r.User, *key.CreatedBy)

	require.NoError(t, r.Account.Block(db, time.Now()))
	// The caller may have authenticated before the suspension committed.
	_, err = CreateAPIKey(caller, &pb.CreateAPIKeyRequest{
		Name: "late", Role: models.RoleOrgOperator,
	}, r.AuthService)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	_, err = RegenerateAPIKeyToken(apiKeyContext(r), &pb.RegenerateAPIKeyTokenRequest{Id: child.ApiKey.Id})
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))

	require.NoError(t, r.Account.Unblock(db))
	key, err = models.FindActiveUserByIDInTransaction(db, r.Organization.ID.String(), child.ApiKey.Id)
	require.NoError(t, err)
	require.Empty(t, key.TokenHash)
}
