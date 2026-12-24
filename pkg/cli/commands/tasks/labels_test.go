package tasks

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

func TestTaskLabelsCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			assert.Equal(t, "/api/v1/factories/factory-1/labels", r.URL.Path)
			assert.Equal(t, "sec", r.URL.Query().Get("search"))
			if r.URL.Query().Get("offset") == "0" {
				_, _ = fmt.Fprint(w, `{"totalCount":2,"labels":[{"id":"1","name":"Security"}]}`)
				return
			}
			assert.Equal(t, "1", r.URL.Query().Get("offset"))
			_, _ = fmt.Fprint(w, `{"totalCount":2,"labels":[{"id":"2","name":"Security review"}]}`)
		case http.MethodPatch:
			assert.Equal(t, "/api/v1/factories/factory-1/orders/SP-42/labels", r.URL.Path)
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, `{"add":["Security review"],"remove":["Security"]}`, string(body))
			_, _ = fmt.Fprint(w, `{"order":{"key":"SP-42","labels":[{"id":"2","name":"Security review"}]}}`)
		default:
			t.Errorf("unexpected %s", r.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	ctx, out, _ := newTaskListCommandContext(t, &taskListServer{Server: server}, "text")
	list := taskLabelsCommand{workspace: "factory-1", search: "sec"}
	require.NoError(t, list.Execute(ctx))
	require.Equal(t, "Security\nSecurity review\n", out.String())
	out.Reset()
	change := taskLabelsCommand{workspace: "factory-1", taskID: "SP-42", add: []string{"Security review"}, remove: []string{"Security"}}
	require.NoError(t, change.Execute(ctx))
	require.Contains(t, out.String(), "Security review")
}

func TestTaskListShowsLabelsOnlyWhenPresent(t *testing.T) {
	var out bytes.Buffer
	result := taskListResult{tasks: make([]openapi_client.FactoriesWorkOrderSummary, 2)}
	require.NoError(t, renderTaskListText(&out, result, true))
	assert.NotContains(t, out.String(), "LABELS")
	out.Reset()
	label := openapi_client.FactoriesTaskLabel{}
	label.SetName("Security")
	result.tasks[1].SetLabels([]openapi_client.FactoriesTaskLabel{label})
	require.NoError(t, renderTaskListText(&out, result, true))
	assert.Contains(t, out.String(), "LABELS")
	assert.Contains(t, out.String(), "Security")
}
