package factories

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestListModelSourcesSeparatesConnectionsFromWorkspaceCreation(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	deps := onboardingDeps(r)
	support.AssignOpenSystemTrial(t, org)
	upsertHostedOnboardingProvider(t, db)
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureCursor))
	connectCursorForTest(t, db, org, r.User, cursor.Model{ID: "grok", Default: true})
	other := support.CreateUser(t, r, org)
	connectClaudeForTest(t, db, org, other.ID)
	connection, err := models.CreateCodexConnection(db, org, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1,
		"bundle_ciphertext": []byte("private-codex-bundle"), "account_label": "private-codex-account",
	}).Error)
	require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "subscription-model"}}, time.Now()))

	response, err := ListModelSources(ctx, deps, org.String())
	require.NoError(t, err)
	require.Equal(t, "hosted", response.GetDefaultSource())
	for _, want := range []struct{ id, connection, creation string }{
		{"hosted", "not_applicable", "eligible"},
		{"subscription", "connected", "ineligible"},
		{"cursor-subscription", "connected", "ineligible"},
		{"claude-subscription", "disconnected", "ineligible"},
	} {
		t.Run(want.id, func(t *testing.T) {
			for _, source := range response.GetSources() {
				if source.GetId() == want.id {
					require.Equal(t, want.connection, source.GetConnectionStatus())
					require.Equal(t, want.creation, source.GetWorkspaceCreation())
					if want.creation == "ineligible" {
						require.NotEmpty(t, source.GetReason())
					}
					return
				}
			}
			t.Fatalf("missing model source %s", want.id)
		})
	}
	payload, err := protojson.Marshal(response)
	require.NoError(t, err)
	require.NotContains(t, string(payload), "private-codex-account")
	require.NotContains(t, string(payload), other.ID.String())
	require.NotContains(t, string(payload), connection.ID.String())

	scoped := metadata.NewIncomingContext(ctx, metadata.Pairs("x-user-id", r.User.String(), authentication.TokenScopesMetadataKey, `["factories:read"]`))
	response, err = ListModelSources(scoped, deps, org.String())
	require.NoError(t, err)
	for _, source := range response.GetSources() {
		if source.GetId() == "subscription" || source.GetId() == "cursor-subscription" {
			require.Equal(t, "unknown", source.GetConnectionStatus())
		}
		if source.GetId() == "hosted" {
			require.Equal(t, "ineligible", source.GetWorkspaceCreation())
		}
	}
}
