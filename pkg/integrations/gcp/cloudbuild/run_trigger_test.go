package cloudbuild

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
)

func TestRunTriggerPollsRegionalBuildFromStoredSummary(t *testing.T) {
	component := &RunTrigger{}
	client := &mockClient{
		projectID: "demo-project",
		postURL: func(_ context.Context, fullURL string, body any) ([]byte, error) {
			assert.Equal(t, "https://cloudbuild.googleapis.com/v1/projects/demo-project/triggers/trigger-abc:run", fullURL)
			assert.Equal(t, map[string]any{"branchName": "main"}, body)
			build := buildRecordWithPrivateValues("WORKING")
			build["name"] = "projects/demo-project/locations/us-central1/builds/build-123"
			return encodeBuildTestJSON(t, map[string]any{"metadata": map[string]any{"build": build}}), nil
		},
		getURL: func(_ context.Context, fullURL string) ([]byte, error) {
			assert.Equal(t, "https://cloudbuild.googleapis.com/v1/projects/demo-project/locations/us-central1/builds/build-123", fullURL)
			return encodeBuildTestJSON(t, buildRecordWithPrivateValues("FAILURE")), nil
		},
	}
	setTestClientFactory(t, func(_ core.HTTPContext, _ core.IntegrationContext) (Client, error) {
		return client, nil
	})

	metadata := &testcontexts.MetadataContext{}
	execution := &testcontexts.ExecutionStateContext{}
	requests := &testcontexts.RequestContext{}
	integration := &testcontexts.IntegrationContext{}
	configuration := map[string]any{
		"trigger": "trigger-abc",
		"ref":     "refs/heads/main",
	}
	require.NoError(t, component.Execute(core.ExecutionContext{
		Configuration:  configuration,
		Integration:    integration,
		Metadata:       metadata,
		ExecutionState: execution,
		Requests:       requests,
	}))
	require.Equal(t, createBuildPollAction, requests.Action)
	assert.Empty(t, execution.Payloads)
	assert.JSONEq(t, `{"build":{
		"id":"build-123", "status":"WORKING", "projectId":"demo-project",
		"name":"projects/demo-project/locations/us-central1/builds/build-123"
	}}`, string(encodeBuildTestJSON(t, metadata.Get())))

	require.NoError(t, component.HandleHook(core.ActionHookContext{
		Name:           requests.Action,
		Configuration:  configuration,
		Integration:    integration,
		Metadata:       metadata,
		ExecutionState: execution,
		Requests:       requests,
	}))
	assert.Equal(t, createBuildFailedOutputChannel, execution.Channel)
	assertBuildEvent(t, execution, `{"id":"build-123","status":"FAILURE"}`)
	assert.JSONEq(t, `{"build":{"id":"build-123","status":"FAILURE","projectId":"demo-project"}}`,
		string(encodeBuildTestJSON(t, metadata.Get())))
}
