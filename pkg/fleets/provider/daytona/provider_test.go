package daytona

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/fleets/provider"
)

func TestCreateReplaysLostResponseWithSameBootstrap(t *testing.T) {
	var requests sync.Mutex
	var bodies []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Lock()
		defer requests.Unlock()
		assert.Equal(t, "POST /sandboxes", r.Method+" "+r.URL.Path)
		assert.Equal(t, "Bearer project-key", r.Header.Get("Authorization"))
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		bodies = append(bodies, string(body))
		var payload map[string]any
		if !assert.NoError(t, json.Unmarshal(body, &payload)) {
			return
		}
		assert.Equal(t, "img_runner", payload["image"])
		assert.Equal(t, "amd64", payload["cpu_arch"])
		assert.Equal(t, float64(0), payload["wait_seconds"])
		// Daytona must give up before the runner's 10-minute registration token expires.
		assert.Equal(t, float64(540), payload["create_timeout_seconds"])
		assert.Equal(t, "runner-1", payload["idempotency_key"])
		assert.Equal(t, "region-1", payload["region_id"])
		assert.Equal(t, map[string]any{
			"superplane.fleet-manager-id": "manager-1",
			"superplane.fleet-id":         "fleet-1",
			"superplane.runner-id":        "runner-1",
		}, payload["labels"])
		assert.Equal(t, map[string]any{
			"RUNNER_API_URL":            "https://superplane.example",
			"RUNNER_REGISTRATION_TOKEN": "registration-token",
			"RUNNER_TAGS":               "fleet_manager_id=manager-1",
			"TERM":                      "dumb",
		}, payload["env"])
		assert.Equal(t, map[string]any{
			"timeout_seconds":     float64(7200),
			"on_timeout":          "delete",
			"idle_expiry_seconds": float64(-1),
		}, payload["lifecycle_policy"])

		if len(bodies) == 1 {
			// The service recorded the create, but the client did not receive the response.
			conn, _, err := w.(http.Hijacker).Hijack()
			if assert.NoError(t, err) {
				_ = conn.Close()
			}
			return
		}

		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, `{"id":"sbx_1","status":"pending"}`)
	}))
	defer server.Close()

	p := testProvider(t, server)
	bootstrap, err := p.BuildBootstrap(provider.RunnerBootstrap{
		RunnerAPIURL:      "https://superplane.example",
		RegistrationToken: "registration-token",
		Tags:              map[string]string{"fleet_manager_id": "manager-1"},
	})
	require.NoError(t, err)
	resource, err := p.Create(t.Context(), provider.CreateRequest{
		FleetID: "fleet-1", RunnerID: "runner-1", Bootstrap: bootstrap,
	})
	require.NoError(t, err)
	assert.Equal(t, "sbx_1", resource.ID)
	requests.Lock()
	defer requests.Unlock()
	require.Len(t, bodies, 2)
	assert.Equal(t, bodies[0], bodies[1])
}

func TestListAfterRestartKeepsDeletingSandboxesAndFiltersOwners(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GET /sandboxes", r.Method+" "+r.URL.Path)
		switch r.URL.Query().Get("cursor") {
		case "":
			_, _ = io.WriteString(w, `{"sandboxes":[
				{"id":"sbx_other_manager","status":"running","labels":{"superplane.fleet-manager-id":"manager-2","superplane.fleet-id":"fleet-1","superplane.runner-id":"runner-2"}},
				{"id":"sbx_other_fleet","status":"running","labels":{"superplane.fleet-manager-id":"manager-1","superplane.fleet-id":"fleet-2","superplane.runner-id":"runner-3"}}
			],"next_cursor":"next+page"}`)
		case "next+page":
			_, _ = io.WriteString(w, `{"sandboxes":[
				{"id":"sbx_deleting","status":"deleting","labels":{"superplane.fleet-manager-id":"manager-1","superplane.fleet-id":"fleet-1","superplane.runner-id":"runner-1"}},
				{"id":"sbx_deleted","status":"deleted","labels":{"superplane.fleet-manager-id":"manager-1","superplane.fleet-id":"fleet-1","superplane.runner-id":"runner-4"}}
			],"next_cursor":null}`)
		default:
			t.Error("unexpected cursor", r.URL.RawQuery)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	resources, err := testProvider(t, server).List(t.Context(), "fleet-1")
	require.NoError(t, err)
	assert.Equal(t, []provider.Resource{
		{ID: "sbx_deleting", RunnerID: "runner-1", FleetID: "fleet-1", State: "deleting"},
	}, resources)
}

func TestDeleteAcceptsAsyncAndAlreadyMissingSandboxes(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		switch r.URL.Path {
		case "/sandboxes/sbx_active":
			w.WriteHeader(http.StatusAccepted)
		case "/sandboxes/sbx_missing":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Error("unexpected delete path", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	p := testProvider(t, server)
	for _, id := range []string{"sbx_active", "sbx_missing"} {
		require.NoError(t, p.Delete(t.Context(), provider.Resource{ID: id}))
	}
}

func testProvider(t *testing.T, server *httptest.Server) *Provider {
	t.Helper()
	p, err := New(Config{
		APIURL: server.URL, APIKey: "project-key", FleetManagerID: "manager-1",
		ImageID: "img_runner", Architecture: "amd64", Region: "region-1", LifetimeSeconds: 7200,
	}, server.Client())
	require.NoError(t, err)
	return p
}
