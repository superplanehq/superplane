package factories

import (
	"strings"
	"testing"

	"github.com/expr-lang/expr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/yaml"
)

func TestPrFeedbackCommentActivityDescriptionExpression(t *testing.T) {
	source := templateExpressionSource(t, prFeedbackCommentActivityDescriptionExpression())

	data := map[string]any{"comment": map[string]any{"body": "please add tests"}}
	assert.Equal(t, "please add tests", evalRootDataExpression(t, source, data))
}

func TestPrFeedbackReviewActivityDescriptionExpression(t *testing.T) {
	source := templateExpressionSource(t, prFeedbackReviewActivityDescriptionExpression())

	cases := []struct {
		name string
		data map[string]any
		want string
	}{
		{
			name: "review body without inline comments",
			data: map[string]any{"review": map[string]any{"body": "LGTM"}},
			want: "LGTM",
		},
		{
			name: "inline review comments when review body is empty",
			data: map[string]any{
				"review": map[string]any{"body": nil, "state": "commented"},
				"review_comments": []any{
					map[string]any{
						"body":     "@superplaneagent upgrade to Go 1.26",
						"path":     "go.mod",
						"html_url": "https://github.com/acme/app/pull/42#discussion_r1",
					},
				},
			},
			want: "· [go.mod](https://github.com/acme/app/pull/42#discussion_r1)\n" +
				"@superplaneagent upgrade to Go 1.26",
		},
		{
			name: "review body and inline comments",
			data: map[string]any{
				"review": map[string]any{"body": "Review summary"},
				"review_comments": []any{
					map[string]any{
						"body":     "First comment",
						"path":     "docs/API.md",
						"html_url": "https://github.com/acme/app/pull/42#discussion_r1",
					},
					map[string]any{
						"body":     "Second comment",
						"path":     "pkg/models/decks.go",
						"html_url": "https://github.com/acme/app/pull/42#discussion_r2",
					},
				},
			},
			want: "Review summary\n\n" +
				"· [docs/API.md](https://github.com/acme/app/pull/42#discussion_r1)\nFirst comment\n\n" +
				"· [pkg/models/decks.go](https://github.com/acme/app/pull/42#discussion_r2)\nSecond comment",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, evalRootDataExpression(t, source, tc.data))
		})
	}
}

func TestPrFeedbackCommentActivityTitleExpression(t *testing.T) {
	source := templateExpressionSource(t, prFeedbackCommentActivityTitleExpression())
	data := map[string]any{
		"comment": map[string]any{
			"body":     "please add tests",
			"html_url": "https://github.com/acme/app/pull/42#issuecomment-1",
			"user": map[string]any{
				"login":    "lucaspin",
				"html_url": "https://github.com/lucaspin",
			},
		},
	}

	assert.Equal(
		t,
		"[@lucaspin](https://github.com/lucaspin) left a [comment](https://github.com/acme/app/pull/42#issuecomment-1)",
		evalRootDataExpression(t, source, data),
	)
}

func TestPrFeedbackReplyActivityTitleExpression(t *testing.T) {
	source := templateExpressionSource(t, prFeedbackReplyActivityTitleExpression())
	data := map[string]any{
		"comment": map[string]any{
			"body":     "please add tests",
			"html_url": "https://github.com/acme/app/pull/42#discussion_r1",
			"path":     "pkg/core/integration.go",
			"user": map[string]any{
				"login":    "lucaspin",
				"html_url": "https://github.com/lucaspin",
			},
		},
	}

	assert.Equal(
		t,
		"[@lucaspin](https://github.com/lucaspin) left a [comment](https://github.com/acme/app/pull/42#discussion_r1) in `pkg/core/integration.go`",
		evalRootDataExpression(t, source, data),
	)
}

func TestPrFeedbackReviewActivityTitleExpression(t *testing.T) {
	source := templateExpressionSource(t, prFeedbackReviewActivityTitleExpression())
	data := map[string]any{
		"review": map[string]any{
			"body":     "review summary",
			"html_url": "https://github.com/acme/app/pull/42#pullrequestreview-1",
			"user": map[string]any{
				"login":    "lucaspin",
				"html_url": "https://github.com/lucaspin",
			},
		},
		"review_comments": []any{
			map[string]any{"body": "first"},
			map[string]any{"body": "second"},
		},
	}

	assert.Equal(
		t,
		"[@lucaspin](https://github.com/lucaspin) left a [review](https://github.com/acme/app/pull/42#pullrequestreview-1)",
		evalRootDataExpression(t, source, data),
	)
}

func TestPrFeedbackReviewAcknowledgeCommentIDExpression(t *testing.T) {
	requireValidTemplateExpressions(t, prFeedbackReviewAcknowledgeCommentIDExpression())
	source := templateExpressionSource(t, prFeedbackReviewAcknowledgeCommentIDExpression())

	t.Run("yields the first inline comment ID", func(t *testing.T) {
		got := evalRootDataExpression(t, source, map[string]any{
			"review_comments": []any{
				map[string]any{"id": 111, "body": "first"},
				map[string]any{"id": 222, "body": "second"},
			},
		})
		assert.Equal(t, 111, got)
	})

	t.Run("yields an empty string when review comments are missing", func(t *testing.T) {
		got := evalRootDataExpression(t, source, map[string]any{
			"review": map[string]any{"body": "LGTM"},
		})
		assert.Equal(t, "", got)
	})

	t.Run("yields an empty string when review comments are empty", func(t *testing.T) {
		got := evalRootDataExpression(t, source, map[string]any{
			"review_comments": []any{},
		})
		assert.Equal(t, "", got)
	})
}

func TestPrFeedbackPRNumberExpression_IssueCommentPayload(t *testing.T) {
	source := templateExpressionSource(t, prFeedbackPRNumberExpression())

	got := evalRootDataExpression(t, source, map[string]any{
		"issue": map[string]any{"number": 42},
	})
	assert.Equal(t, 42, got)
}

func templateExpressionSource(t *testing.T, wrapped string) string {
	t.Helper()

	source := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(wrapped, "{{"), "}}"))
	require.NotEmpty(t, source)
	return source
}

func evalRootDataExpression(t *testing.T, source string, data map[string]any) any {
	t.Helper()

	payload := map[string]any{"data": data}
	program, err := expr.Compile(source, expr.AsAny(), expr.Function("root", func(params ...any) (any, error) {
		return payload, nil
	}))
	require.NoError(t, err)

	got, err := expr.Run(program, map[string]any{})
	require.NoError(t, err)
	return got
}

func TestReviewFixPromptIsIsolatedFromOtherBots(t *testing.T) {
	canvas := buildDiscussionPRFeedbackCanvas(prFeedbackBuildRequest{FixSuperPlaneReviews: true, AllowedBots: []string{"greptile-apps"}})
	runner := findSpecNode(t, canvas, prFeedbackReviewRunnerNodeID)
	prompt := runnerStepPrompt(t, runner, "Address PR feedback")
	requireValidTemplateExpressions(t, prompt)
	source := templateExpressionSource(t, prompt)
	fix := evalRootDataExpression(t, source, map[string]any{"superplane_review_batch": "batch"})
	require.Contains(t, fix, "review-findings")
	require.NotContains(t, fix, "Push commits")
	other := evalRootDataExpression(t, source, map[string]any{})
	require.NotContains(t, other, "review-findings")
	require.Contains(t, other, "Read unresolved review threads.")
}

func TestMentionCanReferenceBotReviewFindings(t *testing.T) {
	for _, mode := range []struct {
		name           string
		addressAllBots bool
	}{
		{name: "allowlisted bots"},
		{name: "all bots", addressAllBots: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			canvas := buildDiscussionPRFeedbackCanvas(prFeedbackBuildRequest{
				Mention:        prFeedbackDefaultMention,
				IgnoreBots:     true,
				AddressAllBots: mode.addressAllBots,
			})
			prompt := discussionRunnerPrompt(t, canvas.Nodes())
			require.Contains(t, prompt, "referenced review bodies")
			require.Contains(t, prompt, "findings without inline comments")
			if !mode.addressAllBots {
				require.Contains(t, prompt, "only when a human explicitly requests")
			}
		})
	}
}

func TestFeedbackCheckStartsAfterExclusiveAdmission(t *testing.T) {
	canvas := buildDiscussionPRFeedbackCanvas(prFeedbackBuildRequest{PublishCheck: true, FixSuperPlaneReviews: true})
	for _, flow := range []struct{ activity, runner string }{
		{prFeedbackActivityNodeID, prFeedbackRunnerNodeID},
		{prFeedbackReviewActivityNodeID, prFeedbackReviewRunnerNodeID},
		{prFeedbackReplyActivityNodeID, prFeedbackReplyRunnerNodeID},
	} {
		check := findSpecNode(t, canvas, flow.runner+"-check")
		require.Equal(t, "github.setPullRequestCheckRun", check.Component)
		require.Equal(t, "SuperPlane / Addressing comments", check.Configuration["context"])
		require.Equal(t, flow.runner, check.Configuration["followStep"])
		require.Contains(t, canvas.Spec.Edges, yaml.Edge{SourceID: flow.activity, TargetID: check.ID, Channel: "default"})
		require.Contains(t, canvas.Spec.Edges, yaml.Edge{SourceID: check.ID, TargetID: flow.runner, Channel: "default"})
	}
}
