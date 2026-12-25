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
	taskTestLookup  = taskTestPath + "/orders/" + taskTestUUID + "/conversation"
	taskTestSession = taskTestPath + "/planning-sessions/session-1"
	pendingHandoff  = `{"code":9,"message":"Use Start to resume this pending handoff.","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"PENDING_HANDOFF","domain":"superplane.com"}]}`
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
		case "GET " + taskTestPath + "/orders/WORK-42/conversation":
			if lookups.Add(1) == 1 {
				_, _ = fmt.Fprint(w, `{"awaitingPlanningSession":true}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"planningSessionId":"session-1","survey":%s}`, oldSurvey)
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

func TestTaskConversationReadsAndMessagesWithoutPlanning(t *testing.T) {
	const missing = taskTestPath + "/orders/WORK-404/conversation"
	const forbidden = taskTestPath + "/orders/WORK-403/conversation"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + taskTestLookup:
			_, _ = fmt.Fprint(w, `{}`)
		case "POST " + taskTestPath + "/orders/" + taskTestUUID + "/comments":
			var body map[string]string
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, "Keep the existing configuration.", body["body"])
			_, _ = fmt.Fprint(w, `{"comment":{"id":"comment-1","body":"Keep the existing configuration."}}`)
		case "GET " + missing:
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"message":"task not found"}`)
		case "GET " + forbidden:
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"message":"task read permission required"}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	output, err := runTaskJSON(t, server.URL, "questions", "--task", taskTestUUID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"survey":null}`, string(output))
	output, err = runTaskJSON(t, server.URL, "questions", "--task", taskTestUUID, "-o", "text")
	require.NoError(t, err)
	assert.Contains(t, string(output), "No open questions.")
	output, err = runTaskJSON(t, server.URL, "history", "--task", taskTestUUID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"history":[]}`, string(output))
	output, err = runTaskJSON(t, server.URL, "message", "--task", taskTestUUID, "--message", "Keep the existing configuration.")
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":"comment-1","body":"Keep the existing configuration."}`, string(output))
	for _, command := range []string{"questions", "history"} {
		_, err := runTaskJSON(t, server.URL, command, "--task", "WORK-404")
		require.ErrorContains(t, err, "task not found")
		_, err = runTaskJSON(t, server.URL, command, "--task", "WORK-403")
		require.ErrorContains(t, err, "task read permission required")
	}
}

func TestTaskMessageDoesNotPostCommentBeforePlanningSessionAttaches(t *testing.T) {
	const awaiting = `{"awaitingPlanningSession":true}`
	const failed = `{"planningStartFailed":true}`
	for _, test := range []struct {
		name      string
		wait      bool
		responses []string
		wantError string
	}{
		{"awaiting session without wait", false, []string{awaiting}, "retry with --wait"},
		{"start already failed", false, []string{failed}, "retry Planning in the task console"},
		{"start fails during wait", true, []string{awaiting, failed}, "retry Planning in the task console"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != taskTestLookup {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				read := int(reads.Add(1))
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, test.responses[min(read, len(test.responses))-1])
			}))
			t.Cleanup(server.Close)
			args := []string{"message", "--task", taskTestUUID, "--message", "Write the plan"}
			if test.wait {
				args = append(args, "--wait")
			}
			output, err := runTaskJSON(t, server.URL, args...)
			require.ErrorContains(t, err, test.wantError)
			assert.Empty(t, output)
			assert.EqualValues(t, len(test.responses), reads.Load())
		})
	}
}

func TestTaskPlanningAnswerUsesCurrentSurveyAndQuestionOrder(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + taskTestLookup:
			if r.URL.Query().Get("includeHistory") == "true" {
				_, _ = fmt.Fprintf(w, `{"history":[{"id":"new-survey","role":"survey","survey":%s},%s]}`, newSurvey, acceptedUser)
				return
			}
			_, _ = fmt.Fprintf(w, `{"planningSessionId":"session-1","survey":%s}`, newSurvey)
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
	questions, err := runTaskJSON(t, server.URL, "questions", "--task", taskTestUUID)
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"survey":%s}`, newSurvey), string(questions))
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
	output, err = runTaskJSON(t, server.URL, "history", "--task", taskTestUUID)
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"history":[{"id":"new-survey","role":"survey","survey":%s},%s]}`, newSurvey, acceptedUser), string(output))
}

func TestTaskPlanningReportsAcceptedMessageWhenWaitFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + taskTestLookup:
			_, _ = fmt.Fprint(w, `{"planningSessionId":"session-1"}`)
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
	require.ErrorContains(t, err, "message accepted; inspect it with superplane tasks history")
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
			_, _ = fmt.Fprint(w, `{"planningSessionId":"session-1"}`)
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

func TestTaskModelsAndDispatchUseTheSelectedWorkspace(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + taskTestPath + "/line-runner-models":
			assert.Equal(t, "1934", r.URL.Query().Get("orderId"))
			assert.False(t, r.URL.Query().Has("lineName"))
			_, _ = fmt.Fprint(w, `{"models":[{"id":"catalog/model","name":"Model"}]}`)
		case "GET " + taskTestPath + "/orders/1934":
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"code":7,"message":"task read permission required"}`)
		case "PATCH " + taskTestPath + "/orders/1934/dispatch":
			var body map[string]string
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.NotContains(t, body, "lineName")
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
	output, err := runTaskJSON(t, server.URL, "models", "--task", "1934")
	require.NoError(t, err)
	var catalog openapi_client.FactoriesListFactoryLineRunnerModelsResponse
	require.NoError(t, json.Unmarshal(output, &catalog))
	models := catalog.GetModels()
	require.Len(t, models, 1)
	output, err = runTaskJSON(t, server.URL, "dispatch", "--task", "1934", "--model", models[0].GetId())
	require.NoError(t, err)
	assert.JSONEq(t, `{"state":"STATE_OPEN","currentStage":"Implement","lineDispatches":[{"model":"catalog/model"}]}`, string(output))
	_, err = runTaskJSON(t, server.URL, "dispatch", "--task", "1934")
	require.NoError(t, err)
	output, err = runTaskJSON(t, server.URL, "dispatch", "--task", "1934", "--model", "unavailable")
	require.ErrorContains(t, err, "model is not available on this line")
	assert.Empty(t, output)
}

func TestTaskDispatchResumesPendingHandoffWithSelectedModel(t *testing.T) {
	const workspacePath = "/api/v1/factories/OTHER"
	var resumes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "PATCH " + workspacePath + "/orders/1934/dispatch":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, pendingHandoff)
		case "POST " + workspacePath + "/work-orders/1934:resume-handoff":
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
	output, err := runTaskJSON(t, server.URL, "dispatch", "--workspace", "OTHER", "--task", "1934", "--model", "catalog/model")
	require.NoError(t, err)
	require.EqualValues(t, 1, resumes.Load())
	assert.JSONEq(t, `{"state":"STATE_OPEN","lineDispatches":[{"line":{"id":"saved-line"},"model":"catalog/model"}]}`, string(output))
}

func TestTaskDispatchFailsWhenHandoffReturnsToBacklog(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "PATCH " + taskTestPath + "/orders/WORK-42/dispatch":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, pendingHandoff)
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
			output, err := runTaskJSON(t, server.URL, "dispatch", "--task", "WORK-42", "-o", format)
			require.ErrorContains(t, err, "returned to Backlog")
			assert.Empty(t, output)
		})
	}
}

type taskTestConfig struct{ core.ConfigContext }

func (taskTestConfig) GetActiveWorkspace() string { return "WORK" }

func runTaskJSON(t *testing.T, url string, args ...string) ([]byte, error) {
	t.Helper()
	config := openapi_client.NewConfiguration()
	config.Servers = openapi_client.ServerConfigurations{{URL: url}}
	root := NewCommand(core.BindOptions{
		NewAPIClient:     func() *openapi_client.APIClient { return openapi_client.NewAPIClient(config) },
		NewConfigContext: func() core.ConfigContext { return taskTestConfig{} },
	})
	root.SilenceUsage, root.SilenceErrors = true, true
	root.PersistentFlags().StringP("output", "o", "", "output format")
	root.SetIn(strings.NewReader(""))
	var output bytes.Buffer
	root.SetOut(&output)
	root.SetArgs(append([]string{"-o", "json"}, args...))
	err := root.ExecuteContext(t.Context())
	return output.Bytes(), err
}
