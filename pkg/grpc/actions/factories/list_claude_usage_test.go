package factories

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/claudeusage"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestListFactoryClaudeUsageShowsOnlyConnectedMembersInOrganization(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-opus-4-5","display_name":"Claude Opus 4.5"}]}`))
			return
		}
		w.Header().Set("anthropic-ratelimit-unified-5h-utilization", "0.2")
		w.Header().Set("anthropic-ratelimit-unified-7d-utilization", "0.4")
	}))
	defer server.Close()
	previous := claudeUsageClient
	claudeUsageClient = &claudeusage.Client{BaseURL: server.URL, HTTP: server.Client()}
	t.Cleanup(func() { claudeUsageClient = previous })

	now := time.Now()
	owner := support.CreateUser(t, r, r.Organization.ID)
	connection, err := models.FindOrCreateClaudeConnection(db, r.Organization.ID, owner.ID, now)
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.ClaudeConnectionStatusReady, "credential_version": 1, "token_ciphertext": []byte("sk-ant-oat01-private"),
		"account_label": "private-claude-account", "expires_at": now.Add(time.Hour),
	}).Error)
	foreignOrg, err := models.CreateOrganization(support.RandomName("other"), "")
	require.NoError(t, err)
	foreignUser := support.CreateUser(t, r, foreignOrg.ID)
	foreign, err := models.FindOrCreateClaudeConnection(db, foreignOrg.ID, foreignUser.ID, now)
	require.NoError(t, err)
	require.NoError(t, db.Model(foreign).Updates(map[string]any{
		"status": models.ClaudeConnectionStatusReady, "credential_version": 1, "token_ciphertext": []byte("foreign-secret"),
	}).Error)

	response, err := ListFactoryClaudeUsage(t.Context(), r.Encryptor, r.Organization.ID.String(), &pb.ListFactoryClaudeUsageRequest{FactoryId: factory.ID.String()})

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
}
