package digitalocean

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func Test__GetApp__Setup(t *testing.T) {
	component := &GetApp{}

	t.Run("missing app returns error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Configuration: map[string]any{},
			Metadata:      &contexts.MetadataContext{},
		})

		require.ErrorContains(t, err, "app ID is required")
	})

	t.Run("empty app returns error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Configuration: map[string]any{
				"app": "",
			},
			Metadata: &contexts.MetadataContext{},
		})

		require.ErrorContains(t, err, "app ID is required")
	})

	t.Run("expression app is accepted at setup time", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Configuration: map[string]any{
				"app": "{{ $.trigger.data.appID }}",
			},
			Metadata: &contexts.MetadataContext{},
		})

		require.NoError(t, err)
	})

	t.Run("valid app -> no error", func(t *testing.T) {
		err := component.Setup(core.SetupContext{
			Configuration: map[string]any{
				"app": "6d8abe1c-7cc5-4db3-b1aa-d9cdd1c127e7",
			},
			HTTP: &contexts.HTTPContext{
				Responses: []*http.Response{
					{
						StatusCode: http.StatusOK,
						Body: io.NopCloser(strings.NewReader(`{
							"app": {
								"id": "6d8abe1c-7cc5-4db3-b1aa-d9cdd1c127e7",
								"spec": {
									"name": "test-app"
								}
							}
						}`)),
					},
				},
			},
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"apiToken": "test-token",
				},
			},
			Metadata: &contexts.MetadataContext{},
		})

		require.NoError(t, err)
	})
}

func Test__GetApp__Execute(t *testing.T) {
	component := &GetApp{}

	t.Run("successful fetch -> emits app data without environment values", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(strings.NewReader(`{
						"app": {
							"id": "6d8abe1c-7cc5-4db3-b1aa-d9cdd1c127e7",
							"spec": {
								"name": "my-app",
								"region": "nyc",
								"services": [{"name": "web", "instance_count": 9007199254740993, "envs": [{"key": "SERVICE_VAR", "scope": "RUN_TIME", "type": "GENERAL", "value": "dummy-env-value-app-service"}]}],
								"workers": [{"name": "worker", "envs": [{"key": "WORKER_VAR", "scope": "RUN_TIME", "type": "SECRET", "value": "dummy-env-value-app-worker"}]}],
								"jobs": [{"name": "job", "envs": [{"key": "JOB_VAR", "scope": "RUN_TIME", "type": "GENERAL", "value": "dummy-env-value-app-job"}]}],
								"static_sites": [{"name": "site", "envs": [{"key": "SITE_VAR", "scope": "BUILD_TIME", "type": "SECRET", "value": "dummy-env-value-app-site"}]}]
							},
							"default_ingress": "https://my-app-b6v8c.ondigitalocean.app",
							"live_url": "https://my-app-b6v8c.ondigitalocean.app",
							"created_at": "2026-03-20T10:00:00Z",
							"updated_at": "2026-03-20T10:00:00Z",
							"region": {
								"slug": "nyc",
								"label": "New York",
								"continent": "North America",
								"flag": "us",
								"data_centers": ["nyc1", "nyc3"]
							},
							"active_deployment": {
								"id": "deployment-123",
								"phase": "ACTIVE",
								"created_at": "2026-03-20T10:00:00Z",
								"spec": {
									"name": "my-app",
									"services": [{"name": "web", "envs": [{"key": "SERVICE_VAR", "scope": "RUN_TIME", "type": "GENERAL", "value": "dummy-env-value-active-service"}]}],
									"workers": [{"name": "worker", "envs": [{"key": "WORKER_VAR", "scope": "RUN_TIME", "type": "SECRET", "value": "dummy-env-value-active-worker"}]}],
									"jobs": [{"name": "job", "envs": [{"key": "JOB_VAR", "scope": "RUN_TIME", "type": "GENERAL", "value": "dummy-env-value-active-job"}]}],
									"static_sites": [{"name": "site", "envs": [{"key": "SITE_VAR", "scope": "BUILD_TIME", "type": "SECRET", "value": "dummy-env-value-active-site"}]}]
								}
							},
							"in_progress_deployment": {
								"id": "deployment-456",
								"phase": "BUILDING",
								"spec": {
									"name": "my-app",
									"services": [{"name": "web", "envs": [{"key": "SERVICE_VAR", "scope": "RUN_TIME", "type": "GENERAL", "value": "dummy-env-value-progress-service"}]}],
									"workers": [{"name": "worker", "envs": [{"key": "WORKER_VAR", "scope": "RUN_TIME", "type": "SECRET", "value": "dummy-env-value-progress-worker"}]}],
									"jobs": [{"name": "job", "envs": [{"key": "JOB_VAR", "scope": "RUN_TIME", "type": "GENERAL", "value": "dummy-env-value-progress-job"}]}],
									"static_sites": [{"name": "site", "envs": [{"key": "SITE_VAR", "scope": "BUILD_TIME", "type": "SECRET", "value": "dummy-env-value-progress-site"}]}]
								}
							},
							"pending_deployment": {
								"id": "deployment-789"
							}
						}
					}`)),
				},
			},
		}

		executionState := &contexts.ExecutionStateContext{}

		err := component.Execute(core.ExecutionContext{
			Configuration: map[string]any{
				"app": "6d8abe1c-7cc5-4db3-b1aa-d9cdd1c127e7",
			},
			HTTP: httpContext,
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"apiToken": "test-token",
				},
			},
			ExecutionState: executionState,
		})

		require.NoError(t, err)

		// Verify emission
		require.True(t, executionState.Passed)
		require.Equal(t, "default", executionState.Channel)
		require.Equal(t, "digitalocean.app.fetched", executionState.Type)
		require.Len(t, executionState.Payloads, 1)

		payload, err := json.Marshal(executionState.Payloads[0])
		require.NoError(t, err)
		require.NotContains(t, string(payload), "dummy-env-value-")

		type deploymentOutput struct {
			ID    string                     `json:"id"`
			Phase string                     `json:"phase"`
			Spec  map[string]json.RawMessage `json:"spec"`
		}
		var event struct {
			Data struct {
				ID                   string                     `json:"id"`
				Spec                 map[string]json.RawMessage `json:"spec"`
				ActiveDeployment     deploymentOutput           `json:"active_deployment"`
				InProgressDeployment deploymentOutput           `json:"in_progress_deployment"`
				PendingDeployment    deploymentOutput           `json:"pending_deployment"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(payload, &event))
		output := event.Data
		require.Equal(t, "6d8abe1c-7cc5-4db3-b1aa-d9cdd1c127e7", output.ID)
		require.Equal(t, "deployment-123", output.ActiveDeployment.ID)
		require.Equal(t, "ACTIVE", output.ActiveDeployment.Phase)
		require.Equal(t, "deployment-456", output.InProgressDeployment.ID)
		require.Equal(t, "BUILDING", output.InProgressDeployment.Phase)
		require.Equal(t, "deployment-789", output.PendingDeployment.ID)
		for path, spec := range map[string]map[string]json.RawMessage{
			"spec":                        output.Spec,
			"active_deployment.spec":      output.ActiveDeployment.Spec,
			"in_progress_deployment.spec": output.InProgressDeployment.Spec,
		} {
			require.Equal(t, `"my-app"`, string(spec["name"]), path)
			for _, variable := range []struct{ component, key, scope, kind string }{
				{"services", "SERVICE_VAR", "RUN_TIME", "GENERAL"},
				{"workers", "WORKER_VAR", "RUN_TIME", "SECRET"},
				{"jobs", "JOB_VAR", "RUN_TIME", "GENERAL"},
				{"static_sites", "SITE_VAR", "BUILD_TIME", "SECRET"},
			} {
				var components []struct {
					Envs []map[string]any `json:"envs"`
				}
				require.NoError(t, json.Unmarshal(spec[variable.component], &components), "%s.%s", path, variable.component)
				require.Len(t, components, 1, "%s.%s", path, variable.component)
				require.Equal(t, []map[string]any{{"key": variable.key, "scope": variable.scope, "type": variable.kind}}, components[0].Envs, "%s.%s", path, variable.component)
			}
		}
		var services []struct {
			InstanceCount json.Number `json:"instance_count"`
		}
		require.NoError(t, json.Unmarshal(output.Spec["services"], &services))
		require.Len(t, services, 1)
		require.Equal(t, json.Number("9007199254740993"), services[0].InstanceCount)

		// Verify request
		require.Len(t, httpContext.Requests, 1)
		req := httpContext.Requests[0]
		require.Equal(t, http.MethodGet, req.Method)
		require.Equal(t, "https://api.digitalocean.com/v2/apps/6d8abe1c-7cc5-4db3-b1aa-d9cdd1c127e7", req.URL.String())
		require.Equal(t, "Bearer test-token", req.Header.Get("Authorization"))
	})

	t.Run("non-existent app -> returns error", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusNotFound,
					Body: io.NopCloser(strings.NewReader(`{
						"id": "not_found",
						"message": "The resource you requested could not be found."
					}`)),
				},
			},
		}

		executionState := &contexts.ExecutionStateContext{}

		err := component.Execute(core.ExecutionContext{
			Configuration: map[string]any{
				"app": "non-existent-app-id",
			},
			HTTP: httpContext,
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"apiToken": "test-token",
				},
			},
			ExecutionState: executionState,
		})

		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get app")
		require.False(t, executionState.Passed)
	})

	t.Run("invalid API token -> returns error", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusUnauthorized,
					Body: io.NopCloser(strings.NewReader(`{
						"id": "unauthorized",
						"message": "Unable to authenticate you."
					}`)),
				},
			},
		}

		executionState := &contexts.ExecutionStateContext{}

		err := component.Execute(core.ExecutionContext{
			Configuration: map[string]any{
				"app": "6d8abe1c-7cc5-4db3-b1aa-d9cdd1c127e7",
			},
			HTTP: httpContext,
			Integration: &contexts.IntegrationContext{
				Configuration: map[string]any{
					"apiToken": "invalid-token",
				},
			},
			ExecutionState: executionState,
		})

		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to get app")
		require.False(t, executionState.Passed)
	})
}

func Test__GetApp__Name(t *testing.T) {
	component := &GetApp{}
	require.Equal(t, "digitalocean.getApp", component.Name())
}
