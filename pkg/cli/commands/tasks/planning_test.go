package tasks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

const (
	taskTestUUID    = "4be0aa06-9bbc-4d34-8579-e2368588ddc0"
	taskTestPath    = "/api/v1/factories/WORK"
	taskTestLookup  = taskTestPath + "/work-orders/" + taskTestUUID + "/planning-session"
	taskTestSession = taskTestPath + "/planning-sessions/session-1"
	staleAgent      = `{"id":"old","role":"agent","text":"Old reply"}`
	acceptedUser    = `{"id":"posted","role":"user","text":"Write the plan"}`
	earlierReply    = `{"id":"earlier-reply","role":"agent","text":"An earlier turn's reply","inReplyToMessageId":"earlier"}`
	oldSurvey       = `{"id":"old-survey","questions":[{"prompt":"Old question?","options":["Yes"]}]}`
	newSurvey       = `{"id":"new-survey","questions":[{"prompt":"Which option?","options":["A","B"],"recommendedOption":"B"},{"prompt":"Any extras?","options":["No"]}]}`
)

func TestTaskPlanningMessageWaitsForNewOutput(t *testing.T) {
	var lookups, posts, polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + taskTestPath + "/orders/WORK-42":
			_, _ = fmt.Fprintf(w, `{"order":{"id":%q}}`, taskTestUUID)
		case "GET " + taskTestLookup:
			if lookups.Add(1) == 1 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = fmt.Fprint(w, `{"code":5,"message":"planning session not found"}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"session":{"id":"session-1","messages":[%s],"survey":%s}}`, staleAgent, oldSurvey)
		case "POST " + taskTestSession + "/messages":
			posts.Add(1)
			var body map[string]string
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, "Write the plan", body["text"])
			_, _ = fmt.Fprintf(w, `{"messageId":"posted","session":{"id":"session-1","messages":[%s,%s]}}`, staleAgent, acceptedUser)
		case "GET " + taskTestSession:
			if polls.Add(1) == 1 {
				_, _ = fmt.Fprintf(w, `{"session":{"id":"session-1","messages":[%s,%s,%s],"survey":{"id":"earlier-survey","inReplyToMessageId":"earlier"}}}`, staleAgent, acceptedUser, earlierReply)
				return
			}
			linkedSurvey := strings.Replace(newSurvey, `"id":`, `"inReplyToMessageId":"posted","id":`, 1)
			_, _ = fmt.Fprintf(w, `{"session":{"id":"session-1","messages":[%s,%s,%s],"survey":%s}}`, staleAgent, acceptedUser, earlierReply, linkedSurvey)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv(TaskIDEnv, "WORK-42")
	output, err := runTaskJSON(t, server.URL, "message", "--message", "Write the plan", "--wait")
	require.NoError(t, err)
	assert.EqualValues(t, 1, posts.Load())
	assert.EqualValues(t, 2, polls.Load())
	var session struct {
		Messages []openapi_client.FactoriesPlanningSessionMessage
		Survey   openapi_client.FactoriesPlanningSessionSurvey
	}
	require.NoError(t, json.Unmarshal(output, &session))
	require.Len(t, session.Messages, 3)
	assert.Equal(t, []string{"old", "posted", "earlier-reply"}, []string{session.Messages[0].GetId(), session.Messages[1].GetId(), session.Messages[2].GetId()})
	assert.Equal(t, "new-survey", session.Survey.GetId())
	assert.Equal(t, "B", session.Survey.GetQuestions()[0].GetRecommendedOption())
}

func TestTaskPlanningSessionDistinguishesMissingSessionFromNoQuestions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + taskTestLookup:
			_, _ = fmt.Fprintf(w, `{"session":{"id":"session-1","state":"ended","messages":[%s]}}`, staleAgent)
		case "POST " + taskTestSession + "/messages":
			_, _ = fmt.Fprintf(w, `{"messageId":"posted","session":{"id":"session-1","state":"running","messages":[%s,%s]}}`, staleAgent, acceptedUser)
		case "GET " + taskTestPath + "/work-orders/4be0aa06-9bbc-4d34-8579-e2368588ddc1/planning-session":
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"message":"planning session not found"}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	output, err := runTaskJSON(t, server.URL, "session", "--task", taskTestUUID)
	require.NoError(t, err)
	var result map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(output, &result))
	assert.JSONEq(t, `null`, string(result["survey"]))
	assert.JSONEq(t, `"ended"`, string(result["state"]))
	output, err = runTaskJSON(t, server.URL, "message", "--task", taskTestUUID, "--message", "Write the plan")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(output, &result))
	assert.JSONEq(t, fmt.Sprintf(`[%s,%s]`, staleAgent, acceptedUser), string(result["messages"]))
	output, err = runTaskJSON(t, server.URL, "session", "--task", "4be0aa06-9bbc-4d34-8579-e2368588ddc1")
	require.ErrorContains(t, err, "no planning session is attached")
	assert.Empty(t, output)
}

func TestTaskPlanningAnswerUsesCurrentSurveyAndQuestionOrder(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + taskTestLookup:
			_, _ = fmt.Fprintf(w, `{"session":{"id":"session-1","survey":%s}}`, newSurvey)
		case "POST " + taskTestSession + "/survey-answer":
			posts.Add(1)
			var body map[string]string
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, map[string]string{"surveyId": "new-survey", "text": "Which option? Custom, with commas\nAny extras? skipped"}, body)
			_, _ = fmt.Fprint(w, `{"session":{"id":"session-1"}}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	for _, input := range [][]string{
		{"--survey", "old-survey", "--answer", "A", "--answer", ""},
		{"--survey", "new-survey", "--answer", "A"},
	} {
		output, err := runTaskJSON(t, server.URL, append([]string{"answer", "--task", taskTestUUID}, input...)...)
		require.Error(t, err)
		assert.Empty(t, output)
	}
	output, err := runTaskJSON(t, server.URL, "answer", "--task", taskTestUUID, "--survey", "new-survey", "--answer", "Custom, with commas", "--answer", "")
	require.NoError(t, err)
	var result map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(output, &result))
	assert.JSONEq(t, `null`, string(result["survey"]))
	assert.EqualValues(t, 1, posts.Load())
}

func TestTaskPlanningReportsAcceptedMessageWhenWaitFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + taskTestLookup:
			_, _ = fmt.Fprint(w, `{"session":{"id":"session-1"}}`)
		case "POST " + taskTestSession + "/messages":
			_, _ = fmt.Fprintf(w, `{"messageId":"posted","session":{"id":"session-1","canvasRunId":"run-1","runnerState":"failed","messages":[%s]}}`, acceptedUser)
		case "GET " + taskTestPath + "/stage-runs/run-1":
			_, _ = fmt.Fprint(w, `{"run":{"status":"failed","run":{"id":"run-1","canvasId":"canvas-1"}}}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	output, err := runTaskJSON(t, server.URL, "message", "--task", taskTestUUID, "--message", "Write the plan", "--wait")
	require.ErrorContains(t, err, "message accepted; inspect it with superplane tasks session")
	assert.ErrorContains(t, err, "planning stage run run-1: failed")
	assert.Empty(t, output)
}

func TestTaskPlanningWaitAcceptsPlanPublicationFromItsTurn(t *testing.T) {
	const earlierPlan = `{"id":"earlier-plan","role":"plan","inReplyToMessageId":"earlier"}`
	const postedPlan = `{"id":"posted-plan","role":"plan","inReplyToMessageId":"posted"}`
	var polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + taskTestLookup:
			_, _ = fmt.Fprint(w, `{"session":{"id":"session-1"}}`)
		case "POST " + taskTestSession + "/messages":
			_, _ = fmt.Fprintf(w, `{"messageId":"posted","session":{"id":"session-1","messages":[%s,%s]}}`, acceptedUser, earlierPlan)
		case "GET " + taskTestSession:
			polls.Add(1)
			_, _ = fmt.Fprintf(w, `{"session":{"id":"session-1","state":"ended","messages":[%s,%s,%s]}}`, acceptedUser, earlierPlan, postedPlan)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	output, err := runTaskJSON(t, server.URL, "message", "--task", taskTestUUID, "--message", "Write the plan", "--wait")
	require.NoError(t, err)
	assert.EqualValues(t, 1, polls.Load())
	assert.Contains(t, string(output), "posted-plan")
}

func TestTaskModelsAndDispatchUseTheSameTaskAndLine(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + taskTestPath + "/line-runner-models":
			assert.Equal(t, "WORK-42", r.URL.Query().Get("orderId"))
			assert.Equal(t, "Build", r.URL.Query().Get("lineName"))
			_, _ = fmt.Fprint(w, `{"models":[{"id":"catalog/model","name":"Model"}]}`)
		case "GET " + taskTestPath + "/orders/WORK-42":
			_, _ = fmt.Fprint(w, `{"order":{"state":"STATE_DRAFT"}}`)
		case "PATCH " + taskTestPath + "/orders/WORK-42/dispatch":
			var body map[string]string
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, "Build", body["lineName"])
			switch body["model"] {
			case "catalog/model":
				_, _ = fmt.Fprint(w, `{"order":{"state":"STATE_OPEN","currentStage":"Implement","lineDispatches":[{"model":"catalog/model"}]}}`)
			case "":
				assert.NotContains(t, body, "model")
				_, _ = fmt.Fprint(w, `{"order":{"state":"STATE_OPEN"}}`)
			default:
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprint(w, `{"code":3,"message":"model is not available on this line"}`)
			}
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv(TaskIDEnv, "WORK-42")
	output, err := runTaskJSON(t, server.URL, "models", "--line", "Build")
	require.NoError(t, err)
	var catalog openapi_client.FactoriesListFactoryLineRunnerModelsResponse
	require.NoError(t, json.Unmarshal(output, &catalog))
	models := catalog.GetModels()
	require.Len(t, models, 1)
	output, err = runTaskJSON(t, server.URL, "dispatch", "--line", "Build", "--model", models[0].GetId())
	require.NoError(t, err)
	assert.JSONEq(t, `{"state":"STATE_OPEN","currentStage":"Implement","lineDispatches":[{"model":"catalog/model"}]}`, string(output))
	_, err = runTaskJSON(t, server.URL, "dispatch", "--line", "Build")
	require.NoError(t, err)
	output, err = runTaskJSON(t, server.URL, "dispatch", "--line", "Build", "--model", "unavailable")
	require.ErrorContains(t, err, "model is not available on this line")
	assert.Empty(t, output)
}

func TestTaskDispatchResumesPendingHandoffWithSelectedModel(t *testing.T) {
	var resumes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + taskTestPath + "/orders/WORK-42":
			_, _ = fmt.Fprint(w, `{"order":{"state":"STATE_DRAFT","pendingHandoff":{"lineId":"saved-line","column":"implement"}}}`)
		case "GET " + taskTestPath:
			_, _ = fmt.Fprint(w, `{"factory":{"id":"workspace-id","lines":[{"id":"saved-line","name":"Ship"},{"id":"other-line","name":"Build"}]}}`)
		case "POST " + taskTestPath + "/work-orders/WORK-42:resume-handoff":
			resumes.Add(1)
			var body map[string]string
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, map[string]string{"model": "catalog/model"}, body)
			_, _ = fmt.Fprint(w, `{"order":{"state":"STATE_OPEN","lineDispatches":[{"line":{"id":"saved-line"},"model":"catalog/model"}]},"column":"implement"}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	for _, line := range []string{"Build", "Missing"} {
		output, err := runTaskJSON(t, server.URL, "dispatch", "--task", "WORK-42", "--line", line, "--model", "catalog/model")
		require.ErrorContains(t, err, `"Ship"`)
		assert.Empty(t, output)
	}
	require.Zero(t, resumes.Load())

	output, err := runTaskJSON(t, server.URL, "dispatch", "--task", "WORK-42", "--line", "Ship", "--model", "catalog/model")
	require.NoError(t, err)
	assert.JSONEq(t, `{"state":"STATE_OPEN","lineDispatches":[{"line":{"id":"saved-line"},"model":"catalog/model"}]}`, string(output))
}

func TestTaskDispatchFailsWhenHandoffReturnsToBacklog(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + taskTestPath + "/orders/WORK-42":
			_, _ = fmt.Fprint(w, `{"order":{"state":"STATE_DRAFT","pendingHandoff":{"lineId":"saved-line","column":"verify"}}}`)
		case "GET " + taskTestPath:
			_, _ = fmt.Fprint(w, `{"factory":{"id":"workspace-id","lines":[{"id":"saved-line","name":"Ship"}]}}`)
		case "POST " + taskTestPath + "/work-orders/WORK-42:resume-handoff":
			_, _ = fmt.Fprint(w, `{"order":{"key":"WORK-42","state":"STATE_DRAFT"},"column":"backlog"}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			output, err := runTaskJSON(t, server.URL, "dispatch", "--task", "WORK-42", "--line", "Ship", "-o", format)
			require.ErrorContains(t, err, "returned to Backlog")
			assert.Empty(t, output)
		})
	}
}

func runTaskJSON(t *testing.T, url string, args ...string) ([]byte, error) {
	t.Helper()
	config := openapi_client.NewConfiguration()
	config.Servers = openapi_client.ServerConfigurations{{URL: url}}
	root := NewCommand(core.BindOptions{NewAPIClient: func() *openapi_client.APIClient {
		return openapi_client.NewAPIClient(config)
	}})
	root.SilenceUsage, root.SilenceErrors = true, true
	root.PersistentFlags().StringP("output", "o", "", "output format")
	root.SetIn(strings.NewReader(""))
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetArgs(append([]string{"-o", "json"}, append(args, "--workspace", "WORK")...))
	err := root.ExecuteContext(t.Context())
	return output.Bytes(), err
}
