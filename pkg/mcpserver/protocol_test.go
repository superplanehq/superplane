package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToolsListSerializesAnnotations(t *testing.T) {
	t.Parallel()

	expected := map[string]struct {
		title       string
		readOnly    bool
		destructive bool
		openWorld   bool
	}{
		"list_workspaces":      {"List workspaces", true, false, false},
		"list_tasks":           {"List tasks", true, false, false},
		"get_task":             {"Get task", true, false, false},
		"get_task_report":      {"Get task report", true, false, false},
		"list_task_artifacts":  {"List task artifacts", true, false, false},
		"get_task_agent":       {"Get task agent", true, false, false},
		"list_members":         {"List members", true, false, false},
		"create_task":          {"Create task", false, true, true},
		"send_task_message":    {"Send task message", false, true, true},
		"assign_task":          {"Assign task", false, true, false},
		"run_merge_confidence": {"Run merge confidence", false, true, true},
		"hand_off_task":        {"Hand off task", false, true, true},
	}

	response := HandleJSONRPC(t.Context(), &Runtime{}, &AccessClaims{}, &JSONRPCRequest{JSONRPC: "2.0", ID: 1, Method: "tools/list"})
	raw, err := json.Marshal(response)
	require.NoError(t, err)
	var decoded struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				Title       string         `json:"title"`
				Annotations map[string]any `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Len(t, decoded.Result.Tools, len(expected))
	for _, tool := range decoded.Result.Tools {
		want, ok := expected[tool.Name]
		require.True(t, ok, "unexpected or duplicate tool %q", tool.Name)
		delete(expected, tool.Name)
		assert.Equal(t, want.title, tool.Title, tool.Name)
		// Map values distinguish explicit booleans from missing, null, or string values.
		assert.Equal(t, map[string]any{
			"title":           want.title,
			"readOnlyHint":    want.readOnly,
			"destructiveHint": want.destructive,
			"openWorldHint":   want.openWorld,
		}, tool.Annotations, tool.Name)
	}
}

func TestHandleJSONRPCEmptyDiscoveryLists(t *testing.T) {
	t.Parallel()

	cases := []struct {
		method string
		key    string
	}{
		{method: "resources/list", key: "resources"},
		{method: "prompts/list", key: "prompts"},
		{method: "resources/templates/list", key: "resourceTemplates"},
	}
	for _, tc := range cases {
		t.Run(tc.method, func(t *testing.T) {
			resp := HandleJSONRPC(t.Context(), &Runtime{}, &AccessClaims{}, &JSONRPCRequest{
				JSONRPC: "2.0",
				ID:      1,
				Method:  tc.method,
			})
			require.NotNil(t, resp)
			assert.Nil(t, resp.Error)
			result, ok := resp.Result.(map[string]any)
			require.True(t, ok)
			assert.Equal(t, []any{}, result[tc.key])
		})
	}
}

func TestParseJSONRPCRejectsInvalidVersion(t *testing.T) {
	_, err := ParseJSONRPC(strings.NewReader(`{"jsonrpc":"1.0","id":1,"method":"ping"}`))
	require.Error(t, err)
}

func TestInitializeNegotiatesProtocolVersion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		requested string
		want      string
	}{
		{requested: "2024-11-05", want: "2024-11-05"},
		{requested: "2025-03-26", want: "2025-03-26"},
		{requested: "2025-06-18", want: "2025-06-18"},
		{requested: "2025-11-25", want: "2025-06-18"},
	}
	for _, tc := range cases {
		t.Run(tc.requested, func(t *testing.T) {
			resp := HandleJSONRPC(t.Context(), &Runtime{}, &AccessClaims{}, &JSONRPCRequest{
				JSONRPC: "2.0",
				ID:      1,
				Method:  "initialize",
				Params:  json.RawMessage(`{"protocolVersion":"` + tc.requested + `"}`),
			})
			require.NotNil(t, resp)
			require.Nil(t, resp.Error)
			result, ok := resp.Result.(map[string]any)
			require.True(t, ok)
			assert.Equal(t, tc.want, result["protocolVersion"])
		})
	}
}

func TestInitializeIncludesServerIcons(t *testing.T) {
	t.Parallel()

	resp := HandleJSONRPC(t.Context(), &Runtime{}, &AccessClaims{}, &JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  "initialize",
		Params:  []byte(`{"protocolVersion":"2025-06-18"}`),
	})
	require.NotNil(t, resp)
	assert.Nil(t, resp.Error)
	result, ok := resp.Result.(map[string]any)
	require.True(t, ok)
	info, ok := result["serverInfo"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, ServerName, info["name"])
	assert.Equal(t, ServerName, info["title"])
	assert.Equal(t, ServerVersion, info["version"])
	assert.Equal(t, ServerWebsiteURL, info["websiteUrl"])
	icons, ok := info["icons"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, icons, 2)
	assert.Equal(t, "image/png", icons[0]["mimeType"])
	assert.Equal(t, []string{"96x96"}, icons[0]["sizes"])
	assert.Equal(t, "light", icons[0]["theme"])
	assert.Equal(t, "dark", icons[1]["theme"])
	src, ok := icons[0]["src"].(string)
	require.True(t, ok)
	assert.True(t, strings.HasPrefix(src, "data:image/png;base64,"))
	assert.Greater(t, len(src), 64)
}

func TestTaskLabelsToolDiscovery(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		index := map[string]Tool{}
		for _, tool := range Tools(enabled) {
			index[tool.Name] = tool
		}
		for _, name := range []string{"list_task_labels", "update_task_labels"} {
			tool, exists := index[name]
			require.Equal(t, enabled, exists, name)
			if exists {
				require.Equal(t, name == "list_task_labels", tool.Annotations.ReadOnlyHint)
				require.Equal(t, name == "update_task_labels", tool.Annotations.DestructiveHint)
			}
		}
		for _, name := range []string{"list_tasks", "create_task", "hand_off_task"} {
			_, exposed := index[name].InputSchema["properties"].(map[string]any)["labels"]
			require.Equal(t, enabled, exposed, name)
		}
	}
}
