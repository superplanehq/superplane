package pulls

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	contexts "github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
)

func Test__OnPRComment__HandleWebhook(t *testing.T) {
	trigger := &OnPRComment{}
	eventType := "issue_comment"

	t.Run("no X-Hub-Signature-256 -> 403", func(t *testing.T) {
		headers := http.Header{}
		headers.Set("X-GitHub-Event", eventType)
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{Headers: headers, Logger: logrus.NewEntry(logrus.New())})

		assert.Equal(t, http.StatusForbidden, code)
		assert.ErrorContains(t, err, "invalid signature")
	})

	t.Run("no X-GitHub-Event -> 400", func(t *testing.T) {
		headers := http.Header{}
		headers.Set("X-Hub-Signature-256", "sha256=asdasd")

		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Events:  &contexts.EventContext{},
			Webhook: &contexts.NodeWebhookContext{},
		})

		assert.Equal(t, http.StatusBadRequest, code)
		assert.ErrorContains(t, err, "missing X-GitHub-Event header")
	})

	t.Run("invalid signature -> 403", func(t *testing.T) {
		headers := signedHeaders([]byte(`{"action":"created"}`), "wrong", eventType)
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    []byte(`{"action":"created"}`),
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{
				"repository": "test",
			},
			Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:  &contexts.EventContext{},
		})

		assert.Equal(t, http.StatusForbidden, code)
		assert.ErrorContains(t, err, "invalid signature")
	})

	t.Run("issue_comment for PR with created action -> event is emitted", func(t *testing.T) {
		body := []byte(`{"action":"created","issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"},"number":1},"comment":{"body":"comment on PR conversation","user":{"login":"octocat","type":"User"}}}`)
		headers := signedHeaders(body, "test-secret", eventType)

		events := &contexts.EventContext{}
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    body,
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{
				"repository": "test",
			},
			Webhook:     &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:      events,
			Integration: mocks.IntegrationContextForNewSetupFlow(),
			HTTP:        collaboratorHTTPContext(),
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 1, events.Count())
	})

	t.Run("issue_comment without pull_request -> event is NOT emitted", func(t *testing.T) {
		body := []byte(`{"action":"created","issue":{"id":123},"comment":{"body":"comment on issue"}}`)
		headers := signedHeaders(body, "test-secret", eventType)

		events := &contexts.EventContext{}
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    body,
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{
				"repository": "test",
			},
			Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:  events,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})

	t.Run("deleted action -> event is not emitted", func(t *testing.T) {
		body := []byte(`{"action":"deleted","issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"}},"comment":{"body":"deleted"}}`)
		headers := signedHeaders(body, "test-secret", eventType)

		events := &contexts.EventContext{}
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    body,
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{
				"repository": "test",
			},
			Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:  events,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})

	t.Run("content filter matches -> event is emitted", func(t *testing.T) {
		body := []byte(`{"action":"created","issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"}},"comment":{"body":"/solve this PR","user":{"login":"octocat","type":"User"}}}`)
		headers := signedHeaders(body, "test-secret", eventType)

		events := &contexts.EventContext{}
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    body,
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{
				"repository":    "test",
				"contentFilter": "/solve",
			},
			Webhook:     &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:      events,
			Integration: mocks.IntegrationContextForNewSetupFlow(),
			HTTP:        collaboratorHTTPContext(),
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 1, events.Count())
	})

	t.Run("content filter does not match -> event is not emitted", func(t *testing.T) {
		body := []byte(`{"action":"created","issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"}},"comment":{"body":"regular comment"}}`)
		headers := signedHeaders(body, "test-secret", eventType)

		events := &contexts.EventContext{}
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    body,
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{
				"repository":    "test",
				"contentFilter": "/solve",
			},
			Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:  events,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})

	t.Run("ignoreBots skips bot comments", func(t *testing.T) {
		body := []byte(`{"action":"created","issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"},"number":1},"comment":{"body":"@superplaneagent","user":{"type":"Bot"}}}`)
		headers := signedHeaders(body, "test-secret", eventType)

		events := &contexts.EventContext{}
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    body,
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{
				"repository":    "test",
				"contentFilter": "@superplaneagent",
				"ignoreBots":    true,
			},
			Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:  events,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})

	t.Run("allowed bot comment with no mention -> event is emitted", func(t *testing.T) {
		body := []byte(`{"action":"created","issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"},"number":1},"comment":{"body":"Consider extracting this into a helper.","user":{"login":"coderabbitai[bot]","type":"Bot"}}}`)
		headers := signedHeaders(body, "test-secret", eventType)

		events := &contexts.EventContext{}
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    body,
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{
				"repository":    "test",
				"contentFilter": "@superplaneagent",
				"allowedBots":   []string{"coderabbitai"},
			},
			Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:  events,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 1, events.Count())
	})

	t.Run("bot not on allowlist with no mention -> ignored", func(t *testing.T) {
		body := []byte(`{"action":"created","issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"},"number":1},"comment":{"body":"Consider extracting this into a helper.","user":{"login":"codecov","type":"Bot"}}}`)
		headers := signedHeaders(body, "test-secret", eventType)

		events := &contexts.EventContext{}
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    body,
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{
				"repository":    "test",
				"contentFilter": "@superplaneagent",
				"allowedBots":   []string{"coderabbitai"},
			},
			Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:  events,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})

	for _, action := range []string{"created", "edited"} {
		t.Run(action+" allowed bot comment while ignoreBots is true -> still emitted", func(t *testing.T) {
			body := []byte(fmt.Sprintf(`{"action":%q,"issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"},"number":1},"comment":{"body":"Consider extracting this into a helper.","user":{"login":"coderabbitai[bot]","type":"Bot"}}}`, action))
			headers := signedHeaders(body, "test-secret", eventType)

			events := &contexts.EventContext{}
			code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
				Body:    body,
				Headers: headers,
				Logger:  logrus.NewEntry(logrus.New()),
				Configuration: map[string]any{
					"repository":    "test",
					"contentFilter": "@superplaneagent",
					"ignoreBots":    true,
					"allowedBots":   []string{"@CodeRabbitAI"},
				},
				Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
				Events:  events,
			})

			assert.Equal(t, http.StatusOK, code)
			assert.NoError(t, err)
			assert.Equal(t, 1, events.Count())
		})
	}

	t.Run("non-bot author matching allowlist name -> normal content filter behavior", func(t *testing.T) {
		body := []byte(`{"action":"created","issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"},"number":1},"comment":{"body":"Consider extracting this into a helper.","user":{"login":"coderabbitai","type":"User"}}}`)
		headers := signedHeaders(body, "test-secret", eventType)

		events := &contexts.EventContext{}
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    body,
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{
				"repository":    "test",
				"contentFilter": "@superplaneagent",
				"allowedBots":   []string{"coderabbitai"},
			},
			Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:  events,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})

	t.Run("near mention does not match", func(t *testing.T) {
		body := []byte(`{"action":"created","issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"},"number":1},"comment":{"body":"@superplaneagent-old"}}`)
		headers := signedHeaders(body, "test-secret", eventType)

		events := &contexts.EventContext{}
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    body,
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{
				"repository":    "test",
				"contentFilter": "@superplaneagent",
			},
			Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:  events,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})

	t.Run("pull_request_review_comment event type -> ignored", func(t *testing.T) {
		body := []byte(`{"action":"created","comment":{"body":"some comment"}}`)
		headers := signedHeaders(body, "test-secret", "pull_request_review_comment")

		events := &contexts.EventContext{}
		code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body:    body,
			Headers: headers,
			Logger:  logrus.NewEntry(logrus.New()),
			Configuration: map[string]any{
				"repository": "test",
			},
			Webhook: &contexts.NodeWebhookContext{Secret: "test-secret"},
			Events:  events,
		})

		assert.Equal(t, http.StatusOK, code)
		assert.NoError(t, err)
		assert.Equal(t, 0, events.Count())
	})
}

func TestOnPRCommentEdits(t *testing.T) {
	trigger := &OnPRComment{}
	cases := []struct {
		name   string
		filter string
		bodies []string
		counts []int
	}{
		{
			name:   "mention added, retained, and removed",
			filter: "@superplaneagent",
			bodies: []string{"please fix this", "@superplaneagent please fix this", "@superplaneagent fix the race", "fix the race"},
			counts: []int{0, 1, 2, 2},
		},
		{name: "nonmatching edit", filter: "@superplaneagent", bodies: []string{"please fix this", "please fix the race"}, counts: []int{0, 0}},
		{name: "regex matches edited body", filter: "^/solve", bodies: []string{"please fix this", "/solve the race"}, counts: []int{0, 1}},
		{name: "empty filter accepts edits", bodies: []string{"please fix this", "please fix the race"}, counts: []int{1, 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events := &contexts.EventContext{}
			previous := ""
			for i, text := range tc.bodies {
				action := "edited"
				if i == 0 {
					action = "created"
				}
				body := []byte(fmt.Sprintf(
					`{"action":%q,"issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"},"number":1},"comment":{"id":42,"body":%q,"user":{"login":"octocat","type":"User"}},"changes":{"body":{"from":%q}}}`,
					action, text, previous,
				))
				before := events.Count()
				code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
					Body:          body,
					Headers:       signedHeaders(body, "test-secret", "issue_comment"),
					Logger:        logrus.NewEntry(logrus.New()),
					Configuration: map[string]any{"repository": "test", "contentFilter": tc.filter},
					Webhook:       &contexts.NodeWebhookContext{Secret: "test-secret"},
					Events:        events,
					Integration:   mocks.IntegrationContextForNewSetupFlow(),
					HTTP:          collaboratorHTTPContext(),
				})
				require.NoError(t, err)
				assert.Equal(t, http.StatusOK, code)
				require.Equal(t, tc.counts[i], events.Count())
				if events.Count() > before {
					payload := map[string]any{}
					require.NoError(t, json.Unmarshal(body, &payload))
					assert.Equal(t, "github.prComment", events.Payloads[before].Type)
					assert.Equal(t, payload, events.Payloads[before].Data)
				}
				previous = text
			}
		})
	}
}

func TestOnPRCommentAddressAllBots(t *testing.T) {
	trigger := &OnPRComment{}
	configuration := map[string]any{
		"repository":     "test",
		"contentFilter":  "@superplaneagent",
		"ignoreBots":     true,
		"addressAllBots": true,
	}
	cases := []struct {
		name     string
		action   string
		userType string
		login    string
		body     string
		want     int
	}{
		{name: "other bot without mention starts a run", userType: "Bot", login: "coderabbitai[bot]", body: "please fix the race", want: 1},
		{name: "superplane comment does not start a run", userType: "Bot", login: "superplaneagent[bot]", body: "@superplaneagent please", want: 0},
		{name: "human without mention does not start a run", userType: "User", login: "octocat", body: "please fix the race", want: 0},
		{name: "human mention starts a run", userType: "User", login: "octocat", body: "@superplaneagent please", want: 1},
		{name: "edited bot comment bypasses the mention filter", action: "edited", userType: "Bot", login: "coderabbitai[bot]", body: "please fix the race", want: 1},
		{name: "edited superplane comment does not start a run", action: "edited", userType: "Bot", login: "superplaneagent[bot]", body: "@superplaneagent please", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			action := tc.action
			if action == "" {
				action = "created"
			}
			body := []byte(fmt.Sprintf(
				`{"action":%q,"issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"},"number":1},"comment":{"body":%q,"user":{"login":%q,"type":%q}}}`,
				action, tc.body, tc.login, tc.userType,
			))
			events := &contexts.EventContext{}
			code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
				Body:          body,
				Headers:       signedHeaders(body, "test-secret", "issue_comment"),
				Logger:        logrus.NewEntry(logrus.New()),
				Configuration: configuration,
				Webhook:       &contexts.NodeWebhookContext{Secret: "test-secret"},
				Events:        events,
				Integration:   mocks.IntegrationContextForNewSetupFlow(),
				HTTP:          collaboratorHTTPContext(),
			})
			assert.Equal(t, http.StatusOK, code)
			assert.NoError(t, err)
			assert.Equal(t, tc.want, events.Count())
		})
	}
}

func TestOnPRCommentCustomAppDoesNotTriggerItself(t *testing.T) {
	t.Setenv("SUPERPLANE_GITHUB_APP_ID", "99")
	t.Setenv("SUPERPLANE_GITHUB_APP_SLUG", "superplane-cloud")
	t.Setenv("SUPERPLANE_GITHUB_APP_PRIVATE_KEY", "test-pem")
	t.Setenv("SUPERPLANE_GITHUB_APP_WEBHOOK_SECRET", "test-secret")

	trigger := &OnPRComment{}
	configuration := map[string]any{
		"repository":     "test",
		"contentFilter":  "@superplaneagent",
		"ignoreBots":     true,
		"addressAllBots": true,
	}
	propertyIntegration := &contexts.IntegrationContext{
		NewSetupFlow: true,
		CurrentProperties: map[string]any{
			common.PropertyAppSlug: "acme-superplane",
		},
	}
	metadataIntegration := &contexts.IntegrationContext{
		Metadata: common.Metadata{GitHubApp: common.GitHubAppMetadata{Slug: "hosted-superplane"}},
	}
	hostedIntegration := &contexts.IntegrationContext{
		Metadata: common.Metadata{HostedApp: true},
	}

	cases := []struct {
		name         string
		integration  core.IntegrationContext
		userType     string
		login        string
		installation string
		want         int
	}{
		{name: "custom app property does not start a run", integration: propertyIntegration, userType: "Bot", login: "acme-superplane[bot]", want: 0},
		{name: "hosted app metadata does not start a run", integration: metadataIntegration, userType: "Bot", login: "hosted-superplane[bot]", want: 0},
		{name: "hosted app configuration does not start a run", integration: hostedIntegration, userType: "Bot", login: "superplane-cloud[bot]", want: 0},
		{name: "other bot still starts a run", integration: propertyIntegration, userType: "Bot", login: "coderabbitai[bot]", want: 1},
		{name: "human with the app slug still needs a mention", integration: propertyIntegration, userType: "User", login: "acme-superplane", want: 0},
		{name: "webhook app slug does not start a run", userType: "Bot", login: "workspace-app[bot]", installation: "workspace-app", want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := fmt.Sprintf(
				`{"action":"created","issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"},"number":1},"comment":{"body":"please fix the race","user":{"login":%q,"type":%q}}}`,
				tc.login, tc.userType,
			)
			if tc.installation != "" {
				payload = fmt.Sprintf(
					`{"action":"created","installation":{"app_slug":%q},"issue":{"pull_request":{"url":"https://api.github.com/repos/test/test/pulls/1"},"number":1},"comment":{"body":"please fix the race","user":{"login":%q,"type":%q}}}`,
					tc.installation, tc.login, tc.userType,
				)
			}
			body := []byte(payload)
			events := &contexts.EventContext{}
			code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
				Body:          body,
				Headers:       signedHeaders(body, "test-secret", "issue_comment"),
				Logger:        logrus.NewEntry(logrus.New()),
				Configuration: configuration,
				Webhook:       &contexts.NodeWebhookContext{Secret: "test-secret"},
				Events:        events,
				Integration:   tc.integration,
			})
			assert.Equal(t, http.StatusOK, code)
			assert.NoError(t, err)
			assert.Equal(t, tc.want, events.Count())
		})
	}
}

func Test__OnPRComment__Setup(t *testing.T) {
	trigger := OnPRComment{}

	t.Run("webhook is requested for issue_comment", func(t *testing.T) {
		integrationCtx := mocks.IntegrationContextForNewSetupFlow()
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusOK, `{
					"id": 123456,
					"name": "hello",
					"html_url": "https://github.com/testhq/hello"
				}`),
			},
		}

		nodeMetadataCtx := contexts.MetadataContext{}
		require.NoError(t, trigger.Setup(core.TriggerContext{
			Integration:   integrationCtx,
			Metadata:      &nodeMetadataCtx,
			HTTP:          httpCtx,
			Configuration: map[string]any{"repository": "hello"},
		}))

		require.Len(t, integrationCtx.WebhookRequests, 1)
		webhookRequest := integrationCtx.WebhookRequests[0].(common.WebhookConfiguration)
		assert.Equal(t, "hello", webhookRequest.Repository)
		assert.Equal(t, "issue_comment", webhookRequest.EventType)
		assert.Empty(t, webhookRequest.EventTypes)
	})
}

func signedHeaders(body []byte, secret, eventType string) http.Header {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write(body)
	signature := fmt.Sprintf("%x", h.Sum(nil))

	headers := http.Header{}
	headers.Set("X-Hub-Signature-256", "sha256="+signature)
	headers.Set("X-GitHub-Event", eventType)
	return headers
}
