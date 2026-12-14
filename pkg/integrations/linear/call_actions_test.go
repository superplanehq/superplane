package linear

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestLinearDiscoveryCallsUseProviderCursors(t *testing.T) {
	for _, tc := range []struct {
		method, parent, field string
		input                 map[string]any
		variables             map[string]any
	}{
		{"listIssues", "", "issues", map[string]any{"team": "t1"}, map[string]any{"filter": map[string]any{
			"team": map[string]any{"id": map[string]any{"eq": "t1"}}, "state": map[string]any{"type": map[string]any{"nin": []any{"completed", "canceled"}}},
		}}},
		{"listTeams", "", "teams", nil, nil},
		{"listProjects", "team", "projects", map[string]any{"team": "t1"}, map[string]any{"teamId": "t1"}},
		{"listCycles", "team", "cycles", map[string]any{"team": "t1"}, map[string]any{"teamId": "t1"}},
		{"listWorkflowStates", "", "workflowStates", map[string]any{"team": "t1"}, map[string]any{"teamId": "t1"}},
		{"listAssignees", "team", "members", map[string]any{"team": "t1"}, map[string]any{"teamId": "t1"}},
		{"listLabels", "", "issueLabels", map[string]any{"team": "t1"}, map[string]any{"teamId": "t1"}},
		{"listIssueComments", "issue", "comments", map[string]any{"issue": "ENG-42"}, map[string]any{"id": "ENG-42"}},
		{"listIssueAttachments", "issue", "attachments", map[string]any{"issue": "ENG-42"}, map[string]any{"id": "ENG-42"}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			input := map[string]any{"after": "past-picker-limit", "first": float64(5)}
			maps.Copy(input, tc.input)
			node := map[string]any{"id": "record", "team": map[string]any{"id": "t1"}}
			var payload any = map[string]any{tc.field: map[string]any{
				"nodes": []any{node}, "pageInfo": map[string]any{"hasNextPage": true, "endCursor": "next"},
			}}
			if tc.parent != "" {
				payload = map[string]any{tc.parent: payload}
			}
			body, err := json.Marshal(map[string]any{"data": payload})
			require.NoError(t, err)
			httpContext := &contexts.HTTPContext{Responses: []*http.Response{jsonResponse(string(body))}}
			action := findRunnerAction(t, "linear."+tc.method)
			result := callAndValidateResult(t, action, core.ActionCallContext{HTTP: httpContext, Integration: newAuthorizedIntegration(), Configuration: input})
			page := jsonValue(t, result).(map[string]any)
			require.Equal(t, "record", page["nodes"].([]any)[0].(map[string]any)["id"])
			require.Equal(t, map[string]any{"hasNextPage": true, "endCursor": "next"}, page["pageInfo"])
			require.Len(t, httpContext.Requests, 1)
			var request struct {
				Query     string
				Variables map[string]any
			}
			require.NoError(t, json.NewDecoder(httpContext.Requests[0].Body).Decode(&request))
			require.Contains(t, request.Query, tc.field+"(first: $first, after: $after")
			expected := map[string]any{"after": "past-picker-limit", "first": float64(5)}
			maps.Copy(expected, tc.variables)
			require.Equal(t, expected, request.Variables)
		})
	}
}

func TestLinearIssueSearchCallPaginatesWithinScope(t *testing.T) {
	action := findRunnerAction(t, "linear.searchIssues")
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		jsonResponse(`{"data":{"searchIssues":{"nodes":[{"id":"out","identifier":"ENG-42","team":{"id":"t1"},"project":{"id":"other"}},{"id":"in","team":{"id":"t1"},"project":{"id":"p1"},"state":{"type":"completed"}}],"pageInfo":{"hasNextPage":true,"endCursor":"next"}}}}`),
		jsonResponse(`{"data":{"searchIssues":{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":null}}}}`),
	}}
	ctx := core.ActionCallContext{HTTP: httpContext, Integration: newAuthorizedIntegration()}
	input := map[string]any{"team": "t1", "project": "p1", "query": "ENG-42", "includeCompleted": true, "includeComments": false, "first": float64(2)}
	ctx.Configuration = input
	page := callAndValidateResult(t, action, ctx).(*connection[Issue])
	require.Len(t, page.Nodes, 1)
	require.Equal(t, "in", page.Nodes[0].ID)
	require.True(t, page.PageInfo.HasNextPage)
	input["after"] = page.PageInfo.EndCursor
	page = callAndValidateResult(t, action, ctx).(*connection[Issue])
	require.NotNil(t, page.Nodes)
	require.Empty(t, page.Nodes)
	require.False(t, page.PageInfo.HasNextPage)
	var request struct {
		Query     string
		Variables map[string]any
	}
	require.NoError(t, json.NewDecoder(httpContext.Requests[1].Body).Decode(&request))
	require.Contains(t, request.Query, "searchIssues(term:")
	require.Equal(t, map[string]any{
		"after": "next", "first": float64(2), "term": "ENG-42", "includeComments": false,
		"filter": map[string]any{
			"team":    map[string]any{"id": map[string]any{"eq": "t1"}},
			"project": map[string]any{"id": map[string]any{"in": []any{"p1"}}},
		},
	}, request.Variables)
}

func TestLinearIssueDispositionChecksScopeAndConfirmation(t *testing.T) {
	for _, tc := range []struct {
		action, mutation, project string
		confirmed, permitted      bool
	}{
		{"linear.archiveIssue", "issueArchive", "p1", true, true},
		{"linear.deleteIssue", "issueDelete", "p1", true, true},
		{"linear.deleteIssue", "issueDelete", "p1", false, true},
		{"linear.deleteIssue", "issueDelete", "other", true, false},
	} {
		t.Run(tc.action+"/"+tc.project+"/confirmed="+fmt.Sprint(tc.confirmed), func(t *testing.T) {
			action := findRunnerAction(t, tc.action)
			response, err := json.Marshal(map[string]any{"data": map[string]any{tc.mutation: map[string]any{"success": tc.confirmed, "entity": nil}}})
			require.NoError(t, err)
			httpContext := &contexts.HTTPContext{Responses: []*http.Response{
				jsonResponse(`{"data":{"issue":{"id":"i1","team":{"id":"t1"},"project":{"id":"p1"}}}}`),
				jsonResponse(string(response)),
			}}
			ctx := prepareAction(t, action, httpContext, map[string]any{"issue": "ENG-42", "team": "t1", "project": tc.project})
			if !tc.permitted {
				_, err := action.Call(ctx)
				require.ErrorContains(t, err, "outside the selected scope")
				require.Len(t, httpContext.Requests, 1)
				return
			}
			if tc.confirmed {
				result := callAndValidateResult(t, action, ctx).(*issueDisposition)
				require.Equal(t, "i1", result.ID)
				require.True(t, result.Success)
				require.Nil(t, result.Entity)
			} else {
				_, err := action.Call(ctx)
				require.ErrorContains(t, err, "did not confirm")
			}
			require.Len(t, httpContext.Requests, 2)
			var request struct {
				Query     string
				Variables map[string]any
			}
			require.NoError(t, json.NewDecoder(httpContext.Requests[1].Body).Decode(&request))
			require.Contains(t, request.Query, tc.mutation+"(id: $id)")
			require.Equal(t, map[string]any{"id": "i1"}, request.Variables)
		})
	}
}

func TestLinearChildMutationsRejectWrongIssue(t *testing.T) {
	for _, tc := range []struct {
		action   core.CallableIntegrationAction
		resource string
		input    map[string]any
	}{
		{&UpdateIssueComment{}, "comment", map[string]any{"issue": "ENG-42", "comment": "child", "body": "Edit"}},
		{&DeleteAttachment{}, "attachment", map[string]any{"issue": "ENG-42", "attachment": "child"}},
		{&AddReaction{}, "comment", map[string]any{"issue": "ENG-42", "target": "comment", "comment": "child"}},
	} {
		t.Run(tc.action.Name(), func(t *testing.T) {
			httpContext := &contexts.HTTPContext{Responses: []*http.Response{
				jsonResponse(`{"data":{"` + tc.resource + `":{"id":"child","issue":{"id":"i2","identifier":"ENG-43"}}}}`),
			}}
			_, err := tc.action.Call(prepareAction(t, tc.action, httpContext, tc.input))
			require.ErrorContains(t, err, "does not belong")
			require.Len(t, httpContext.Requests, 1)
		})
	}
}

func TestLinearRemoveLabelsReportsPartialFailureWithoutRetry(t *testing.T) {
	action := &RemoveIssueLabel{}
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		jsonResponse(`{"data":{"issue":{"id":"i1","team":{"id":"t1"}}}}`),
		jsonResponse(`{"errors":[{"message":"Label not on issue"}]}`),
		jsonResponse(`{"data":{"issueRemoveLabel":{"success":true,"issue":{"id":"i1"}}}}`),
		jsonResponse(`{"errors":[{"message":"Permission denied"}]}`),
	}}
	_, err := action.Call(prepareAction(t, action, httpContext, map[string]any{
		"issue": "ENG-42", "team": "t1", "labels": []any{"absent", "l1", "l2"}, "failIfNotFound": false,
	}))
	require.ErrorIs(t, err, ErrPartialLabelMutation)
	require.Len(t, httpContext.Requests, 4)
	for i, label := range []string{"absent", "l1", "l2"} {
		var request struct {
			Query     string
			Variables map[string]any
		}
		require.NoError(t, json.NewDecoder(httpContext.Requests[i+1].Body).Decode(&request))
		require.Contains(t, request.Query, "issueRemoveLabel(")
		require.Equal(t, map[string]any{"id": "i1", "labelId": label}, request.Variables)
	}
}

func findRunnerAction(t *testing.T, name string) core.CallableIntegrationAction {
	t.Helper()
	for _, action := range (&Linear{}).RunnerActions() {
		if action.Name() == name {
			return action
		}
	}
	t.Fatalf("runner action %s not found", name)
	return nil
}

func prepareAction(t *testing.T, action core.CallableIntegrationAction, httpContext *contexts.HTTPContext, input map[string]any) core.ActionCallContext {
	t.Helper()
	ctx, err := (core.ActionCallContext{HTTP: httpContext, Integration: integrationWithTeam(), Configuration: input}).Prepare(action, action.CallDefinition())
	require.NoError(t, err)
	return ctx
}

func callAndValidateResult(t *testing.T, action core.CallableIntegrationAction, ctx core.ActionCallContext) any {
	t.Helper()
	ctx, err := ctx.Prepare(action, action.CallDefinition())
	require.NoError(t, err)
	result, err := action.Call(ctx)
	require.NoError(t, err)
	compiler := jsonschema.NewCompiler()
	require.NoError(t, compiler.AddResource("urn:linear", jsonValue(t, action.CallDefinition().OutputSchema)))
	schema, err := compiler.Compile("urn:linear")
	require.NoError(t, err)
	require.NoError(t, schema.Validate(jsonValue(t, result)))
	return result
}

func jsonValue(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	var decoded any
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	return decoded
}

func TestUpdateIssueCallChecksTeamAndPreservesClears(t *testing.T) {
	action := &UpdateIssue{}
	for _, tc := range []struct{ name, team string }{{"wrong team", "t2"}, {"matching team", "t1"}} {
		t.Run(tc.name, func(t *testing.T) {
			httpContext := &contexts.HTTPContext{Responses: []*http.Response{
				jsonResponse(`{"data":{"issue":{"id":"i1","team":{"id":"` + tc.team + `"}}}}`),
				jsonResponse(`{"data":{"issueUpdate":{"success":true,"issue":{"id":"i1","identifier":"ENG-42","assignee":null,"labels":{"nodes":[]}}}}}`),
			}}
			ctx, err := (core.ActionCallContext{HTTP: httpContext, Integration: integrationWithTeam(), Configuration: map[string]any{
				"team": "t1", "issue": "ENG-42", "assignee": "", "labels": []any{}, "priority": "0", "description": "",
			}}).Prepare(action, action.CallDefinition())
			require.NoError(t, err)
			result, err := action.Call(ctx)
			if tc.team != "t1" {
				require.ErrorContains(t, err, "selected scope")
				require.Len(t, httpContext.Requests, 1)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "ENG-42", result.(*Issue).Identifier)
			require.Len(t, httpContext.Requests, 2)
			var request struct{ Variables map[string]any }
			require.NoError(t, json.NewDecoder(httpContext.Requests[1].Body).Decode(&request))
			require.Equal(t, map[string]any{"id": "i1", "input": map[string]any{
				"assigneeId": nil, "labelIds": []any{}, "priority": float64(0), "description": "",
			}}, request.Variables)
		})
	}
}
