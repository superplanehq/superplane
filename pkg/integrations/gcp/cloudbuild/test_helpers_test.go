package cloudbuild

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
)

func setTestClientFactory(
	t *testing.T,
	fn func(httpCtx core.HTTPContext, integration core.IntegrationContext) (Client, error),
) {
	t.Helper()

	clientFactoryMu.RLock()
	previous := clientFactory
	clientFactoryMu.RUnlock()

	SetClientFactory(fn)
	t.Cleanup(func() {
		SetClientFactory(previous)
	})
}

func buildRecordWithPrivateValues(status string) map[string]any {
	return map[string]any{
		"id":            "build-123",
		"status":        status,
		"steps":         []any{map[string]any{"env": []string{"TOKEN=dummy-step-token"}}},
		"options":       map[string]any{"env": []string{"TOKEN=dummy-options-token"}},
		"substitutions": map[string]any{"_TOKEN": "dummy-substitution-token"},
		"unknownField":  "dummy-unknown-value",
	}
}

func encodeBuildTestJSON(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return encoded
}

func assertBuildEvent(t *testing.T, execution *testcontexts.ExecutionStateContext, expectedData string) {
	t.Helper()
	require.Len(t, execution.Payloads, 1)
	payload, ok := execution.Payloads[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "gcp.cloudbuild.build", payload["type"])
	require.JSONEq(t, expectedData, string(encodeBuildTestJSON(t, payload["data"])))
}
