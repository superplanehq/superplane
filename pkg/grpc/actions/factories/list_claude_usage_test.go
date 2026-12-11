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
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestListFactoryClaudeUsageShowsOnlyConnectedMembersInOrganization(t *testing.T) {
	r := support.Setup(t)
	support.SetHostedDefaultModel(t, "sonnet")
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	now := time.Now()
	owner := support.CreateUser(t, r, r.Organization.ID)
	connection, err := models.FindOrCreateClaudeConnection(db, r.Organization.ID, owner.ID, now)
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.ClaudeConnectionStatusReady, "credential_version": 1, "token_ciphertext": []byte("sk-ant-oat01-private"),
		"account_label": "private-claude-account", "expires_at": now.Add(time.Hour),
	}).Error)
	connection.CredentialVersion = 1
	require.NoError(t, connection.RecordUsage(db,
		[]models.ClaudeUsageWindow{{ID: models.ClaudeUsageWindowFiveHour, UsedPercent: 20}, {ID: models.ClaudeUsageWindowSevenDay, UsedPercent: 40}},
		[]models.ClaudeModel{{ID: "claude-opus-4-5"}}, now.Add(-time.Hour)))
	foreignOrg, err := models.CreateOrganization(support.RandomName("other"), "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(foreignOrg.ID, features.FeatureClaudeCodeBYOS))
	foreignUser := support.CreateUser(t, r, foreignOrg.ID)
	foreign, err := models.FindOrCreateClaudeConnection(db, foreignOrg.ID, foreignUser.ID, now)
	require.NoError(t, err)
	require.NoError(t, db.Model(foreign).Updates(map[string]any{
		"status": models.ClaudeConnectionStatusReady, "credential_version": 1, "token_ciphertext": []byte("foreign-secret"),
	}).Error)

	response, err := ListFactoryClaudeUsage(t.Context(), r.Organization.ID.String(), &pb.ListFactoryClaudeUsageRequest{FactoryId: factory.ID.String()})

	require.NoError(t, err)
	require.Len(t, response.Members, 1)
	assert.Equal(t, owner.ID.String(), response.Members[0].UserId)
	require.Len(t, response.Members[0].Windows, 2)
	assert.InDelta(t, 20, response.Members[0].Windows[0].UsedPercent, 0.001)
	assert.NotNil(t, response.Members[0].ObservedAt)
	assert.Contains(t, response.AvailableModels, "sonnet")
	assert.Contains(t, response.AvailableModels, "claude-opus-4-5")
	encoded, err := protojson.Marshal(response)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "sk-ant-oat01-private")
	assert.NotContains(t, string(encoded), "private-claude-account")
	assert.NotContains(t, string(encoded), "foreign")

	connection, err = models.FindClaudeConnection(db, r.Organization.ID, owner.ID)
	require.NoError(t, err)
	_, err = connection.BeginLogin(db, uuid.New(), now)
	require.NoError(t, err)
	reconnecting, err := ListFactoryClaudeUsage(t.Context(), r.Organization.ID.String(), &pb.ListFactoryClaudeUsageRequest{FactoryId: factory.ID.String()})
	require.NoError(t, err)
	assert.True(t, proto.Equal(response, reconnecting), "reconnect must preserve member usage and models")

	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	_, err = ListFactoryClaudeUsage(t.Context(), r.Organization.ID.String(), &pb.ListFactoryClaudeUsageRequest{FactoryId: factory.ID.String()})
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
}
