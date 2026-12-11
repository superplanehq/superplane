package aws

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestAWSRunnerCatalogIncludesCanvasInventory(t *testing.T) {
	aws := &AWS{}
	r := &registry.Registry{Integrations: map[string]core.Integration{"aws": aws}}
	catalog, err := r.CallableActions()
	require.NoError(t, err)
	discovered := map[string]bool{}
	for _, action := range catalog {
		discovered[action.Name] = true
		_, err := r.GetCallableAction(action.Name)
		require.NoError(t, err)
	}
	for _, action := range aws.Actions() {
		require.True(t, discovered[action.Name()], action.Name())
	}
	for _, trigger := range aws.Triggers() {
		require.False(t, discovered[trigger.Name()], trigger.Name())
	}
}

func TestAWSRunnerRejectsExternalQueueEndpoint(t *testing.T) {
	r := &registry.Registry{Integrations: map[string]core.Integration{"aws": &AWS{}}}
	action, err := r.GetCallableAction("aws.sqs.getQueue")
	require.NoError(t, err)
	httpContext := &contexts.HTTPContext{}
	ctx := core.ActionCallContext{Context: t.Context(), Configuration: map[string]any{
		"region": "us-east-1", "queue": "https://example.com/123456789012/sandbox",
	}, HTTP: httpContext, Integration: awsTestCredentials()}
	ctx, err = ctx.Prepare(action, action.CallDefinition())
	require.NoError(t, err)
	_, err = action.Call(ctx)
	var inputError *core.ActionInputError
	require.ErrorAs(t, err, &inputError)
	require.Empty(t, httpContext.Requests)
}

func TestAWSRunnerPaginatesPipelineList(t *testing.T) {
	r := &registry.Registry{Integrations: map[string]core.Integration{"aws": &AWS{}}}
	action, err := r.GetCallableAction("aws.codepipeline.listPipelines")
	require.NoError(t, err)
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"pipelines":[{"name":"first"}],"nextToken":"second-page"}`))},
		{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"pipelines":[{"name":"second"}]}`))},
	}}
	ctx, err := (core.ActionCallContext{Context: t.Context(), Configuration: map[string]any{"region": "us-east-1"}, HTTP: httpContext, Integration: awsTestCredentials()}).Prepare(action, action.CallDefinition())
	require.NoError(t, err)
	result, err := action.Call(ctx)
	require.NoError(t, err)
	data, err := json.Marshal(result)
	require.NoError(t, err)
	require.JSONEq(t, `{"pipelines":[{"name":"first"},{"name":"second"}]}`, string(data))
	require.Len(t, httpContext.Requests, 2)
	var next map[string]any
	require.NoError(t, json.NewDecoder(httpContext.Requests[1].Body).Decode(&next))
	require.Equal(t, "second-page", next["nextToken"])
}

func TestAWSRunnerUpdateServicePreservesPatchValues(t *testing.T) {
	r := &registry.Registry{Integrations: map[string]core.Integration{"aws": &AWS{}}}
	action, err := r.GetCallableAction("aws.ecs.updateService")
	require.NoError(t, err)
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"service":{"serviceArn":"arn:example:service"}}`))},
	}}
	ctx, err := (core.ActionCallContext{Context: t.Context(), HTTP: httpContext, Integration: awsTestCredentials(), Configuration: map[string]any{
		"region": "us-east-1", "cluster": "engineering", "service": "example",
		"desiredCount": float64(0), "enableExecuteCommand": false, "loadBalancers": []any{},
	}}).Prepare(action, action.CallDefinition())
	require.NoError(t, err)
	_, err = action.Call(ctx)
	require.NoError(t, err)
	require.Len(t, httpContext.Requests, 1)
	var sent map[string]any
	require.NoError(t, json.NewDecoder(httpContext.Requests[0].Body).Decode(&sent))
	require.Equal(t, float64(0), sent["desiredCount"])
	require.Equal(t, false, sent["enableExecuteCommand"])
	require.Equal(t, []any{}, sent["loadBalancers"])
	require.NotContains(t, sent, "networkConfiguration")
}

func TestAWSRunnerCommandSessionDoesNotReturnStreamCredentials(t *testing.T) {
	r := &registry.Registry{Integrations: map[string]core.Integration{"aws": &AWS{}}}
	action, err := r.GetCallableAction("aws.ecs.executeCommand")
	require.NoError(t, err)
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"taskArn":"arn:example:task","session":{"sessionId":"ecs-execute-command-123","tokenValue":"private-stream-token","streamUrl":"wss://example.com"}}`))},
	}}
	ctx, err := (core.ActionCallContext{Context: t.Context(), HTTP: httpContext, Integration: awsTestCredentials(), Configuration: map[string]any{
		"region": "us-east-1", "cluster": "engineering", "task": "task-123", "command": "date",
	}}).Prepare(action, action.CallDefinition())
	require.NoError(t, err)
	result, err := action.Call(ctx)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"taskArn": "arn:example:task", "sessionId": "ecs-execute-command-123", "status": "Pending"}, result)
}

func awsTestCredentials() *contexts.IntegrationContext {
	return &contexts.IntegrationContext{CurrentSecrets: map[string]core.IntegrationSecret{
		"accessKeyId": {Name: "accessKeyId", Value: []byte("key")}, "secretAccessKey": {Name: "secretAccessKey", Value: []byte("secret")},
		"sessionToken": {Name: "sessionToken", Value: []byte("token")},
	}}
}

func TestAWSRunnerLogQuery(t *testing.T) {
	r := &registry.Registry{Integrations: map[string]core.Integration{"aws": &AWS{}}}
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"queryId":"query-42"}`))},
		{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"Running","results":[[{"field":"message","value":"partial"}]]}`))},
		{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"Complete","results":[[{"field":"message","value":"ready"}]]}`))},
		{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"Failed"}`))},
		{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"success":true}`))},
	}}
	integration := awsTestCredentials()
	call := func(name string, input map[string]any) any {
		t.Helper()
		action, err := r.GetCallableAction("aws.cloudwatch." + name)
		require.NoError(t, err)
		ctx, err := (core.ActionCallContext{Context: t.Context(), Configuration: input, Integration: integration, HTTP: httpContext}).Prepare(action, action.CallDefinition())
		require.NoError(t, err)
		result, err := action.Call(ctx)
		require.NoError(t, err)
		return result
	}
	started := call("queryLogs", map[string]any{"region": "us-east-1", "logGroups": []any{"/app"}, "queryString": "fields @message"})
	require.Equal(t, map[string]any{"queryId": "query-42", "status": "Scheduled"}, started)
	ref := map[string]any{"region": "us-east-1", "queryId": "query-42"}
	require.Equal(t, map[string]any{"status": "Running"}, call("getQueryResults", ref))
	completed := call("getQueryResults", ref).(map[string]any)
	require.Equal(t, "Complete", completed["status"])
	require.Equal(t, []map[string]string{{"message": "ready"}}, completed["rows"])
	require.Equal(t, map[string]any{"status": "Failed"}, call("getQueryResults", ref))
	require.Equal(t, map[string]any{"stopRequested": true}, call("stopQuery", ref))
	require.Len(t, httpContext.Requests, 5)
	require.Equal(t, "Logs_20140328.StopQuery", httpContext.Requests[4].Header.Get("X-Amz-Target"))
}
