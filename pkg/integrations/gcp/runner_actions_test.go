package gcp

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestRunnerGoogleCloudPreservesPatchValues(t *testing.T) {
	r := &registry.Registry{Integrations: map[string]core.Integration{"gcp": &GCP{}}}
	action, err := r.GetCallableAction("gcp.monitoring.updateAlertingPolicy")
	require.NoError(t, err)
	calls := 0
	ctx := core.ActionCallContext{Context: t.Context(), Integration: &contexts.IntegrationContext{
		Metadata:       common.Metadata{ProjectID: "sandbox", AuthMethod: common.AuthMethodWIF},
		CurrentSecrets: map[string]core.IntegrationSecret{common.SecretNameAccessToken: {Name: common.SecretNameAccessToken, Value: []byte("sandbox-token")}},
	}, HTTP: gcpTestHTTP(func(req *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, http.MethodPatch, req.Method)
		require.Equal(t, "/v3/projects/sandbox/alertPolicies/1", req.URL.Path)
		require.Equal(t, "enabled,notificationChannels", req.URL.Query().Get("updateMask"))
		var patch map[string]any
		require.NoError(t, json.NewDecoder(req.Body).Decode(&patch))
		require.Equal(t, map[string]any{"enabled": false, "notificationChannels": []any{}}, patch)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"name":"projects/sandbox/alertPolicies/1","enabled":false}`))}, nil
	}), Configuration: map[string]any{"alertPolicy": "projects/sandbox/alertPolicies/1", "enabled": false, "notificationChannels": []any{}}}
	ctx, err = ctx.Prepare(action, action.CallDefinition())
	require.NoError(t, err)
	result, err := action.Call(ctx)
	require.NoError(t, err)
	require.Equal(t, false, result.(map[string]any)["enabled"])
	require.Equal(t, 1, calls)
}

func TestRunnerCatalogIncludesEveryGCPCanvasAction(t *testing.T) {
	integration := &GCP{}
	r := &registry.Registry{Integrations: map[string]core.Integration{"gcp": integration}}
	catalog, err := r.CallableActions()
	require.NoError(t, err)
	names := map[string]bool{}
	for _, action := range catalog {
		names[action.Name] = true
	}
	for _, canvas := range integration.Actions() {
		require.True(t, names[canvas.Name()], "%s is missing from runner discovery", canvas.Name())
		_, err := r.GetCallableAction(canvas.Name())
		require.NoError(t, err)
	}
}

func TestRunnerGCPPageUsesProviderContinuation(t *testing.T) {
	r := &registry.Registry{Integrations: map[string]core.Integration{"gcp": &GCP{}}}
	action, err := r.GetCallableAction("gcp.storage.listBuckets")
	require.NoError(t, err)
	const next = "opaque&project=another"
	calls := 0
	ctx := core.ActionCallContext{Context: t.Context(), Integration: &contexts.IntegrationContext{
		Metadata:       common.Metadata{ProjectID: "sandbox", AuthMethod: common.AuthMethodWIF},
		CurrentSecrets: map[string]core.IntegrationSecret{common.SecretNameAccessToken: {Name: common.SecretNameAccessToken, Value: []byte("sandbox-token")}},
	}, HTTP: gcpTestHTTP(func(req *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, "/storage/v1/b", req.URL.Path)
		require.Equal(t, []string{"sandbox"}, req.URL.Query()["project"])
		require.Equal(t, "10", req.URL.Query().Get("maxResults"))
		if calls == 2 {
			require.Equal(t, next, req.URL.Query().Get("pageToken"))
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
		require.Empty(t, req.URL.Query().Get("pageToken"))
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"items":[{"name":"sandbox-bucket"}],"nextPageToken":"` + next + `"}`))}, nil
	})}
	ctx.Configuration = map[string]any{"pageSize": 10}
	result, err := action.Call(ctx)
	require.NoError(t, err)
	require.Equal(t, next, result.(map[string]any)["nextPageToken"])
	require.Equal(t, []any{map[string]any{"name": "sandbox-bucket"}}, result.(map[string]any)["items"])
	ctx.Configuration = map[string]any{"pageSize": 10, "pageToken": result.(map[string]any)["nextPageToken"]}
	result, err = action.Call(ctx)
	require.NoError(t, err)
	require.Equal(t, []any{}, result.(map[string]any)["items"])
	require.Equal(t, 2, calls)
}

type gcpTestHTTP func(*http.Request) (*http.Response, error)

func (f gcpTestHTTP) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestRunnerGCPReadsNestedPackagesAndWildcardRecords(t *testing.T) {
	r := &registry.Registry{Integrations: map[string]core.Integration{"gcp": &GCP{}}}
	for _, tc := range []struct {
		action, field, valid, invalid, endpoint, response string
		input                                             map[string]any
	}{
		{"gcp.artifactregistry.listVersions", "package", "team/service/image", "team/../image",
			"https://artifactregistry.googleapis.com/v1/projects/sandbox/locations/us-central1/repositories/images/packages/team/service/image/versions", `{"versions":[]}`,
			map[string]any{"location": "us-central1", "repository": "images"}},
		{"gcp.clouddns.getRecord", "record", "*.example.com.", "*.example.com./other",
			"https://dns.googleapis.com/dns/v1/projects/sandbox/managedZones/example/rrsets/%2A.example.com./A", `{"name":"*.example.com.","type":"A"}`,
			map[string]any{"managedZone": "example", "recordType": "A"}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			action, err := r.GetCallableAction(tc.action)
			require.NoError(t, err)
			calls := 0
			ctx := core.ActionCallContext{Context: t.Context(), Integration: &contexts.IntegrationContext{
				Metadata:       common.Metadata{ProjectID: "sandbox", AuthMethod: common.AuthMethodWIF},
				CurrentSecrets: map[string]core.IntegrationSecret{common.SecretNameAccessToken: {Name: common.SecretNameAccessToken, Value: []byte("sandbox-token")}},
			}, HTTP: gcpTestHTTP(func(req *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, tc.endpoint, req.URL.String())
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})}
			call := func(value string) error {
				tc.input[tc.field] = value
				ctx.Configuration = tc.input
				prepared, err := ctx.Prepare(action, action.CallDefinition())
				require.NoError(t, err)
				_, err = action.Call(prepared)
				return err
			}
			require.NoError(t, call(tc.valid))
			require.ErrorAs(t, call(tc.invalid), new(*core.ActionInputError))
			require.Equal(t, 1, calls)
		})
	}
}

func TestRunnerCloudBuildLifecycle(t *testing.T) {
	r := &registry.Registry{Integrations: map[string]core.Integration{"gcp": &GCP{}}}
	catalog, err := r.CallableActions()
	require.NoError(t, err)
	tools := map[string]string{}
	for _, action := range catalog {
		tools[action.Name] = action.ToolName
	}
	require.Equal(t, "gcp_cloudbuild_get_build", tools["gcp.cloudbuild.getBuild"])
	require.Contains(t, tools, "gcp.getVMInstance")

	const buildID = "projects/sandbox/locations/us-central1/builds/build-1"
	requests := 0
	call := core.ActionCallContext{Context: t.Context(), Integration: &contexts.IntegrationContext{
		Metadata:       common.Metadata{ProjectID: "sandbox", AuthMethod: common.AuthMethodWIF},
		CurrentSecrets: map[string]core.IntegrationSecret{common.SecretNameAccessToken: {Name: common.SecretNameAccessToken, Value: []byte("sandbox-token")}},
	}, HTTP: gcpTestHTTP(func(req *http.Request) (*http.Response, error) {
		requests++
		require.Equal(t, "cloudbuild.googleapis.com", req.URL.Host)
		require.Equal(t, "Bearer sandbox-token", req.Header.Get("Authorization"))
		var response string
		switch requests {
		case 1:
			require.Equal(t, http.MethodPost, req.Method)
			require.Equal(t, "/v1/projects/sandbox/triggers/deploy:run", req.URL.Path)
			response = `{"name":"operations/operation-1","metadata":{"build":{"name":"` + buildID + `","id":"build-1","status":"QUEUED"}}}`
		case 2:
			require.Equal(t, http.MethodGet, req.Method)
			require.Equal(t, "/v1/"+buildID, req.URL.Path)
			response = `{"id":"build-1","status":"FAILURE"}`
		case 3:
			require.Equal(t, http.MethodPost, req.Method)
			require.Equal(t, "/v1/"+buildID+":cancel", req.URL.Path)
			response = `{"id":"build-1","status":"WORKING"}`
		default:
			t.Fatal("unexpected provider request")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(response))}, nil
	})}
	invoke := func(name string, input map[string]any) (any, error) {
		action, err := r.GetCallableAction(name)
		require.NoError(t, err)
		ctx := call
		ctx.Configuration = input
		ctx, err = ctx.Prepare(action, action.CallDefinition())
		require.NoError(t, err)
		return action.Call(ctx)
	}
	launch, err := invoke("gcp.cloudbuild.runTrigger", map[string]any{"trigger": "deploy"})
	require.NoError(t, err)
	require.Equal(t, buildID, launch.(map[string]any)["buildId"])
	result, err := invoke("gcp.cloudbuild.getBuild", map[string]any{"buildId": buildID})
	require.NoError(t, err)
	require.Equal(t, "FAILURE", result.(map[string]any)["status"])
	result, err = invoke("gcp.cloudbuild.cancelBuild", map[string]any{"buildId": buildID})
	require.NoError(t, err)
	require.Equal(t, "WORKING", result.(map[string]any)["status"])
	_, err = invoke("gcp.cloudbuild.getBuild", map[string]any{"buildId": "https://example.com/build-1"})
	require.ErrorAs(t, err, new(*core.ActionInputError))
	require.Equal(t, 3, requests)
}
