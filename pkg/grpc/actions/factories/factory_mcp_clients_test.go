package factories

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"

	_ "github.com/superplanehq/superplane/pkg/registryimports"
)

func Test__ListFactoryMCPClients(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	now := time.Now()
	token := insertFactoryMCPRefreshToken(t, r, factory.ID, localMCPClientID, now.Add(time.Hour), now)

	response, err := ListFactoryMCPClients(t.Context(), r.Organization.ID.String(), &pb.ListFactoryMCPClientsRequest{
		FactoryId: factory.ID.String(),
	})
	require.NoError(t, err)
	require.Len(t, response.GetClients(), 1)
	client := response.GetClients()[0]
	assert.Equal(t, token.ID.String(), client.GetId())
	assert.Equal(t, localMCPClientName, client.GetClientName())
	assert.Equal(t, r.User.String(), client.GetUserId())
	assert.Equal(t, r.UserModel.Name, client.GetUserName())
	assert.Equal(t, r.UserModel.GetEmail(), client.GetUserEmail())
}

func Test__ListFactoryMCPClientsUsesRegisteredClientName(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = models.CreateMCPOAuthClient(db, "cursor-dcr", "Cursor Desktop", []string{"cursor://callback"})
	require.NoError(t, err)
	now := time.Now()
	insertFactoryMCPRefreshToken(t, r, factory.ID, "cursor-dcr", now.Add(time.Hour), now)

	response, err := ListFactoryMCPClients(t.Context(), r.Organization.ID.String(), &pb.ListFactoryMCPClientsRequest{
		FactoryId: factory.ID.String(),
	})
	require.NoError(t, err)
	require.Len(t, response.GetClients(), 1)
	assert.Equal(t, "Cursor Desktop", response.GetClients()[0].GetClientName())
}

func Test__ListFactoryMCPClientsNamesCodexMetadataClient(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	const (
		codexID       = "https://chatgpt.com/oauth/codex/example/client.json"
		namedCodexID  = "https://chatgpt.com/oauth/codex/named/client.json"
		storedCodexID = "https://chatgpt.com/oauth/codex/stored/client.json"
		otherID       = "https://example.com/oauth/client.json"
	)
	_, err = models.CreateMCPOAuthClient(db, namedCodexID, "Cursor Desktop", []string{"cursor://callback"})
	require.NoError(t, err)
	_, err = models.CreateMCPOAuthClient(db, storedCodexID, storedCodexID, []string{"cursor://callback"})
	require.NoError(t, err)

	now := time.Now()
	codex := insertFactoryMCPRefreshToken(t, r, factory.ID, codexID, now.Add(time.Hour), now)
	named := insertFactoryMCPRefreshToken(t, r, factory.ID, namedCodexID, now.Add(time.Hour), now.Add(time.Second))
	stored := insertFactoryMCPRefreshToken(t, r, factory.ID, storedCodexID, now.Add(time.Hour), now.Add(2*time.Second))
	other := insertFactoryMCPRefreshToken(t, r, factory.ID, otherID, now.Add(time.Hour), now.Add(3*time.Second))

	response, err := ListFactoryMCPClients(t.Context(), r.Organization.ID.String(), &pb.ListFactoryMCPClientsRequest{
		FactoryId: factory.ID.String(),
	})
	require.NoError(t, err)

	names := map[string]string{}
	for _, client := range response.GetClients() {
		names[client.GetId()] = client.GetClientName()
	}
	assert.Equal(t, "Codex", names[codex.ID.String()])
	assert.Equal(t, "Cursor Desktop", names[named.ID.String()])
	assert.Equal(t, "Codex", names[stored.ID.String()])
	assert.Equal(t, otherID, names[other.ID.String()])
}

func Test__ListFactoryMCPClientsDoesNotRequireMCPServerFlag(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	response, err := ListFactoryMCPClients(t.Context(), r.Organization.ID.String(), &pb.ListFactoryMCPClientsRequest{
		FactoryId: factory.ID.String(),
	})
	require.NoError(t, err)
	assert.Empty(t, response.GetClients())
}

func Test__RevokeFactoryMCPClient(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	otherFactory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	now := time.Now()
	token := insertFactoryMCPRefreshToken(t, r, factory.ID, localMCPClientID, now.Add(time.Hour), now)

	_, err = RevokeFactoryMCPClient(t.Context(), r.Organization.ID.String(), &pb.RevokeFactoryMCPClientRequest{
		FactoryId: otherFactory.ID.String(),
		ClientId:  token.ID.String(),
	})
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, grpcerrors.Code(err))

	_, err = RevokeFactoryMCPClient(t.Context(), r.Organization.ID.String(), &pb.RevokeFactoryMCPClientRequest{
		FactoryId: factory.ID.String(),
		ClientId:  token.ID.String(),
	})
	require.NoError(t, err)

	_, err = models.FindMCPOAuthRefreshTokenForFactory(db, r.Organization.ID, factory.ID, token.ID)
	assert.ErrorIs(t, err, models.ErrMCPOAuthRefreshNotFound)

	listed, err := ListFactoryMCPClients(t.Context(), r.Organization.ID.String(), &pb.ListFactoryMCPClientsRequest{
		FactoryId: factory.ID.String(),
	})
	require.NoError(t, err)
	assert.Empty(t, listed.GetClients())
}

func Test__RevokeFactoryMCPClientDeletesRotatedTokens(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	now := time.Now()
	listed := insertFactoryMCPRefreshToken(t, r, factory.ID, localMCPClientID, now.Add(time.Hour), now)
	rotated := insertFactoryMCPRefreshToken(t, r, factory.ID, localMCPClientID, now.Add(time.Hour), now.Add(time.Second))
	other := insertFactoryMCPRefreshToken(t, r, factory.ID, "other-client", now.Add(time.Hour), now)

	_, err = RevokeFactoryMCPClient(t.Context(), r.Organization.ID.String(), &pb.RevokeFactoryMCPClientRequest{
		FactoryId: factory.ID.String(),
		ClientId:  listed.ID.String(),
	})
	require.NoError(t, err)

	_, err = models.FindMCPOAuthRefreshTokenForFactory(db, r.Organization.ID, factory.ID, listed.ID)
	assert.ErrorIs(t, err, models.ErrMCPOAuthRefreshNotFound)
	_, err = models.FindMCPOAuthRefreshTokenForFactory(db, r.Organization.ID, factory.ID, rotated.ID)
	assert.ErrorIs(t, err, models.ErrMCPOAuthRefreshNotFound)
	found, err := models.FindMCPOAuthRefreshTokenForFactory(db, r.Organization.ID, factory.ID, other.ID)
	require.NoError(t, err)
	assert.Equal(t, other.ID, found.ID)
}

func Test__RevokeFactoryMCPClientDeletesAuthorizationCodes(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	now := time.Now()
	listed := insertFactoryMCPRefreshToken(t, r, factory.ID, localMCPClientID, now.Add(time.Hour), now)
	pending := insertFactoryMCPAuthCode(t, r, factory.ID, localMCPClientID, now.Add(time.Minute))
	other := insertFactoryMCPAuthCode(t, r, factory.ID, "other-client", now.Add(time.Minute))

	_, err = RevokeFactoryMCPClient(t.Context(), r.Organization.ID.String(), &pb.RevokeFactoryMCPClientRequest{
		FactoryId: factory.ID.String(),
		ClientId:  listed.ID.String(),
	})
	require.NoError(t, err)

	_, err = models.FindMCPOAuthCode(db, pending.CodeHash, now)
	assert.ErrorIs(t, err, models.ErrMCPOAuthCodeNotFound)
	found, err := models.FindMCPOAuthCode(db, other.CodeHash, now)
	require.NoError(t, err)
	assert.Equal(t, other.ID, found.ID)
}

func Test__RevokeFactoryMCPClientRejectsInvalidID(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	_, err = RevokeFactoryMCPClient(t.Context(), r.Organization.ID.String(), &pb.RevokeFactoryMCPClientRequest{
		FactoryId: factory.ID.String(),
		ClientId:  "not-a-uuid",
	})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
}

func Test__ListAndRevokeFactoryMCPClientUsesWorkspaceSet(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	db := database.DB(t.Context())
	first, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	second, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	other, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	now := time.Now()
	shared := insertFactoryMCPRefreshTokenWithWorkspaces(t, r, []uuid.UUID{first.ID, second.ID}, localMCPClientID, now.Add(time.Hour), now)
	narrow := insertFactoryMCPRefreshToken(t, r, first.ID, localMCPClientID, now.Add(time.Hour), now.Add(time.Second))
	outside := insertFactoryMCPRefreshToken(t, r, other.ID, localMCPClientID, now.Add(time.Hour), now)

	for _, factoryID := range []string{first.ID.String(), second.ID.String()} {
		listed, err := ListFactoryMCPClients(t.Context(), r.Organization.ID.String(), &pb.ListFactoryMCPClientsRequest{FactoryId: factoryID})
		require.NoError(t, err)
		ids := map[string]int32{}
		for _, client := range listed.GetClients() {
			ids[client.GetId()] = client.GetWorkspaceCount()
		}
		assert.Equal(t, int32(2), ids[shared.ID.String()])
		if factoryID == first.ID.String() {
			assert.Equal(t, int32(1), ids[narrow.ID.String()])
		} else {
			assert.NotContains(t, ids, narrow.ID.String())
		}
		assert.NotContains(t, ids, outside.ID.String())
	}

	_, err = RevokeFactoryMCPClient(t.Context(), r.Organization.ID.String(), &pb.RevokeFactoryMCPClientRequest{
		FactoryId: second.ID.String(),
		ClientId:  shared.ID.String(),
	})
	require.NoError(t, err)

	for _, factoryID := range []string{first.ID.String(), second.ID.String()} {
		listed, err := ListFactoryMCPClients(t.Context(), r.Organization.ID.String(), &pb.ListFactoryMCPClientsRequest{FactoryId: factoryID})
		require.NoError(t, err)
		for _, client := range listed.GetClients() {
			assert.NotEqual(t, shared.ID.String(), client.GetId())
		}
	}
	remaining, err := ListFactoryMCPClients(t.Context(), r.Organization.ID.String(), &pb.ListFactoryMCPClientsRequest{FactoryId: first.ID.String()})
	require.NoError(t, err)
	require.Len(t, remaining.GetClients(), 1)
	assert.Equal(t, narrow.ID.String(), remaining.GetClients()[0].GetId())
	kept, err := ListFactoryMCPClients(t.Context(), r.Organization.ID.String(), &pb.ListFactoryMCPClientsRequest{FactoryId: other.ID.String()})
	require.NoError(t, err)
	require.Len(t, kept.GetClients(), 1)
	assert.Equal(t, outside.ID.String(), kept.GetClients()[0].GetId())
}

func Test__RevokeFixedMCPClientKeepsOngoingGrant(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, "Workspace", "", "WS")
	require.NoError(t, err)
	now := time.Now()
	fixed := insertFactoryMCPRefreshToken(t, r, factory.ID, localMCPClientID, now.Add(time.Hour), now)
	ongoing := &models.MCPOAuthRefreshToken{
		TokenHash: uuid.NewString(), ClientID: fixed.ClientID, UserID: fixed.UserID, OrganizationID: fixed.OrganizationID,
		AllWorkspaces: true, Resource: fixed.Resource, Scopes: fixed.Scopes, ExpiresAt: fixed.ExpiresAt,
	}
	require.NoError(t, models.CreateMCPOAuthRefreshToken(db, ongoing))
	request := &pb.ListFactoryMCPClientsRequest{FactoryId: factory.ID.String()}
	listed, err := ListFactoryMCPClients(t.Context(), r.Organization.ID.String(), request)
	require.NoError(t, err)
	modes := map[string]bool{}
	for _, client := range listed.GetClients() {
		modes[client.GetId()] = client.GetAllWorkspaces()
	}
	require.Equal(t, map[string]bool{fixed.ID.String(): false, ongoing.ID.String(): true}, modes)

	_, err = RevokeFactoryMCPClient(t.Context(), r.Organization.ID.String(), &pb.RevokeFactoryMCPClientRequest{
		FactoryId: request.GetFactoryId(), ClientId: fixed.ID.String(),
	})
	require.NoError(t, err)
	listed, err = ListFactoryMCPClients(t.Context(), r.Organization.ID.String(), request)
	require.NoError(t, err)
	require.Len(t, listed.GetClients(), 1)
	assert.Equal(t, ongoing.ID.String(), listed.GetClients()[0].GetId())
}

func insertFactoryMCPRefreshTokenWithWorkspaces(
	t *testing.T,
	r *support.ResourceRegistry,
	factoryIDs []uuid.UUID,
	clientID string,
	expiresAt time.Time,
	createdAt time.Time,
) *models.MCPOAuthRefreshToken {
	t.Helper()
	ids := make([]string, len(factoryIDs))
	for i, id := range factoryIDs {
		ids[i] = id.String()
	}
	token := &models.MCPOAuthRefreshToken{
		TokenHash:      uuid.NewString(),
		ClientID:       clientID,
		UserID:         r.User,
		OrganizationID: r.Organization.ID,
		FactoryIDs:     datatypes.NewJSONSlice(ids),
		Resource:       "http://localhost:8000/mcp",
		Scopes:         datatypes.NewJSONSlice([]string{"work_orders:read"}),
		ExpiresAt:      expiresAt,
		CreatedAt:      createdAt,
	}
	require.NoError(t, models.CreateMCPOAuthRefreshToken(database.DB(t.Context()), token))
	return token
}

func insertFactoryMCPRefreshToken(
	t *testing.T,
	r *support.ResourceRegistry,
	factoryID uuid.UUID,
	clientID string,
	expiresAt time.Time,
	createdAt time.Time,
) *models.MCPOAuthRefreshToken {
	t.Helper()
	token := &models.MCPOAuthRefreshToken{
		TokenHash:      uuid.NewString(),
		ClientID:       clientID,
		UserID:         r.User,
		OrganizationID: r.Organization.ID,
		FactoryID:      factoryID,
		Resource:       "http://localhost:8000/mcp",
		Scopes:         datatypes.NewJSONSlice([]string{"work_orders:read"}),
		ExpiresAt:      expiresAt,
		CreatedAt:      createdAt,
	}
	require.NoError(t, models.CreateMCPOAuthRefreshToken(database.DB(t.Context()), token))
	return token
}

func insertFactoryMCPAuthCode(
	t *testing.T,
	r *support.ResourceRegistry,
	factoryID uuid.UUID,
	clientID string,
	expiresAt time.Time,
) *models.MCPOAuthCode {
	t.Helper()
	code := &models.MCPOAuthCode{
		CodeHash:            uuid.NewString(),
		ClientID:            clientID,
		RedirectURI:         "http://localhost:8787/callback",
		Resource:            "http://localhost:8000/mcp",
		CodeChallenge:       "challenge",
		CodeChallengeMethod: "S256",
		UserID:              r.User,
		OrganizationID:      r.Organization.ID,
		FactoryID:           factoryID,
		Scopes:              datatypes.NewJSONSlice([]string{"work_orders:read"}),
		ExpiresAt:           expiresAt,
	}
	require.NoError(t, models.CreateMCPOAuthCode(database.DB(t.Context()), code))
	return code
}
