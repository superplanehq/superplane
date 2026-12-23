package runner

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/ee/billing/pricebook"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestCursorFailureReasonFollowsTaskState(t *testing.T) {
	for _, tc := range []struct{ state, reason, want string }{
		{"lost", "", "cursor_retry"},
		{"failed", "cursor_quota", "cursor_quota"},
		{"canceled", "cursor_retry", ""},
	} {
		t.Run(tc.state, func(t *testing.T) {
			meta := &contexts.MetadataContext{}
			task := &core.RunnerTask{State: tc.state, Result: json.RawMessage(`{"failure_reason":"` + tc.reason + `"}`)}
			require.NoError(t, saveCursorResult(meta, task, "runnerCursor.finished"))
			result := meta.Get().(map[string]any)[models.CursorResultKey].(models.CursorExecutionResult)
			require.Equal(t, tc.want, result.FailureReason)
		})
	}
}

func TestParseRunnerLLMUsageFromClaudeCodeResult(t *testing.T) {
	t.Parallel()

	result := json.RawMessage(`{
		"type": "result",
		"model": "claude-sonnet-4-6",
		"usage": {
			"input_tokens": 1200,
			"output_tokens": 340,
			"cache_read_input_tokens": 10,
			"cache_creation_input_tokens": 20
		},
		"total_cost_usd": 0.0123
	}`)
	configuration := map[string]any{
		"model": "sonnet",
		"credentials": map[string]any{
			"source": CredentialsSourceHosted,
		},
	}

	record, ok := ParseRunnerLLMUsage(models.UsageProviderAnthropic, configuration, result)
	require.True(t, ok)
	assert.Equal(t, models.UsageProviderAnthropic, record.Provider)
	assert.Equal(t, "claude-sonnet-4-6", record.Model)
	assert.Equal(t, int64(1200), record.InputTokens)
	assert.Equal(t, int64(340), record.OutputTokens)
	assert.Equal(t, int64(10), record.CacheReadTokens)
	assert.Equal(t, int64(20), record.CacheWriteTokens)
	assert.Equal(t, int64(1570), record.TotalTokens)
	require.NotNil(t, record.CostMicros)
	assert.Equal(t, int64(12300), *record.CostMicros)
	assert.Equal(t, "hosted", record.FundingSource)
}

func TestParseRunnerLLMUsageFromClaudeModelUsage(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name       string
		modelUsage string
		wantModel  string
	}{
		{
			name:       "one model accounts for all tokens",
			modelUsage: `{"claude-sonnet-5-5":{"inputTokens":23,"outputTokens":9,"cacheReadInputTokens":100,"cacheCreationInputTokens":4}}`,
			wantModel:  "claude-sonnet-5-5",
		},
		{
			name:       "the last prompt accounts for only part of the run",
			modelUsage: `{"claude-sonnet-5-5":{"inputTokens":17,"outputTokens":9,"cacheReadInputTokens":100,"cacheCreationInputTokens":4}}`,
			wantModel:  "unknown",
		},
		{
			name:       "more than one model used tokens",
			modelUsage: `{"claude-sonnet-5-5":{"inputTokens":23},"claude-haiku-4-5":{"outputTokens":9,"cacheReadInputTokens":100,"cacheCreationInputTokens":4}}`,
			wantModel:  "unknown",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := json.RawMessage(`{
				"usage":{"input_tokens":23,"output_tokens":9,"cache_read_input_tokens":100,"cache_creation_input_tokens":4},
				"modelUsage":` + test.modelUsage + `
			}`)
			configuration := map[string]any{
				"credentials": map[string]any{"source": CredentialsSourceSubscription},
			}

			record, ok := ParseRunnerLLMUsage(models.UsageProviderAnthropic, configuration, result)
			require.True(t, ok)
			assert.Equal(t, test.wantModel, record.Model)
			assert.Equal(t, int64(136), record.TotalTokens)
			assert.Equal(t, models.UsageFundingSourceSubscription, record.FundingSource)
		})
	}
}

func TestParseRunnerLLMUsageBYOKUsesConfigurationModel(t *testing.T) {
	t.Parallel()

	result := json.RawMessage(`{"usage":{"prompt_tokens":11,"completion_tokens":7}}`)
	configuration := map[string]any{
		"model": "gpt-5",
		"credentials": map[string]any{
			"source": CredentialsSourceSecret,
		},
	}

	record, ok := ParseRunnerLLMUsage(models.UsageProviderOpenAI, configuration, result)
	require.True(t, ok)
	assert.Equal(t, "gpt-5", record.Model)
	assert.Equal(t, int64(11), record.InputTokens)
	assert.Equal(t, int64(7), record.OutputTokens)
	assert.Equal(t, "byok", record.FundingSource)
}

func TestParseRunnerLLMUsageSkipsEmptyResult(t *testing.T) {
	t.Parallel()

	_, ok := ParseRunnerLLMUsage(models.UsageProviderOpenRouter, map[string]any{}, json.RawMessage(`{"status":"ok"}`))
	assert.False(t, ok)
}

func TestParseRunnerLLMUsageFromMergedPlanResult(t *testing.T) {
	t.Parallel()

	result := json.RawMessage(`{
		"plan": "cGxhbg==",
		"model": "google/gemini-3.7-flash",
		"usage": {
			"input_tokens": 800,
			"output_tokens": 120,
			"cache_read_input_tokens": 4,
			"reasoning_tokens": 10
		},
		"total_cost_usd": 0.0025
	}`)
	configuration := map[string]any{
		"model": "google/gemini-3.7-flash",
		"credentials": map[string]any{
			"source": CredentialsSourceHosted,
		},
	}

	record, ok := ParseRunnerLLMUsage(models.UsageProviderOpenRouter, configuration, result)
	require.True(t, ok)
	assert.Equal(t, models.UsageProviderOpenRouter, record.Provider)
	assert.Equal(t, "google/gemini-3.7-flash", record.Model)
	assert.Equal(t, int64(800), record.InputTokens)
	assert.Equal(t, int64(120), record.OutputTokens)
	assert.Equal(t, int64(4), record.CacheReadTokens)
	assert.Equal(t, int64(10), record.ReasoningTokens)
	assert.Equal(t, int64(934), record.TotalTokens)
	require.NotNil(t, record.CostMicros)
	assert.Equal(t, int64(2500), *record.CostMicros)
	assert.Equal(t, "hosted", record.FundingSource)
}

type recordingUsage struct {
	records  []core.UsageRecord
	computes []core.ComputeUsageRecord
}

func (r *recordingUsage) Record(record core.UsageRecord) error {
	r.records = append(r.records, record)
	return nil
}

func (r *recordingUsage) RecordCompute(record core.ComputeUsageRecord) error {
	r.computes = append(r.computes, record)
	return nil
}

func TestRecordRunnerLLMUsageFromFinishedEvent(t *testing.T) {
	t.Parallel()

	recorder := &recordingUsage{}
	RecordRunnerLLMUsage(
		recorder,
		nil,
		"runnerClaudeCode.finished",
		map[string]any{"credentials": map[string]any{"source": "hosted"}, "model": "sonnet"},
		json.RawMessage(`{"usage":{"input_tokens":5,"output_tokens":2}}`),
	)
	require.Len(t, recorder.records, 1)
	assert.Equal(t, models.UsageProviderAnthropic, recorder.records[0].Provider)
	assert.Equal(t, "hosted", recorder.records[0].FundingSource)
	assert.Equal(t, models.UsageIdempotencyKeyRunner, recorder.records[0].IdempotencyKey)
}

func TestRecordRunnerLLMUsageFromCursorFinishedEvent(t *testing.T) {
	t.Parallel()

	recorder := &recordingUsage{}
	RecordRunnerLLMUsage(
		recorder,
		nil,
		"runnerCursor.finished",
		map[string]any{"model": "composer-2"},
		json.RawMessage(`{"usage":{"input_tokens":100,"cached_input_tokens":40,"output_tokens":20,"reasoning_tokens":5},"model":"composer-2"}`),
	)
	require.Len(t, recorder.records, 1)
	record := recorder.records[0]
	assert.Equal(t, models.UsageProviderCursor, record.Provider)
	assert.Equal(t, "composer-2", record.Model)
	assert.Equal(t, models.UsageFundingSourceSubscription, record.FundingSource)
	assert.Equal(t, int64(100), record.InputTokens)
	assert.Equal(t, int64(40), record.CacheReadTokens)
	assert.Equal(t, int64(20), record.OutputTokens)
	assert.Equal(t, int64(5), record.ReasoningTokens)
	assert.Equal(t, int64(165), record.TotalTokens)
	assert.Equal(t, models.UsageIdempotencyKeyRunner, record.IdempotencyKey)
}

func TestCursorMeteringUsesConfirmedModelAndAvailableCounters(t *testing.T) {
	t.Parallel()
	cfg := map[string]any{"model": "requested"}
	_, ok := ParseRunnerLLMUsage(models.UsageProviderCursor, cfg, json.RawMessage(`{"is_error":true}`))
	require.False(t, ok)
	zero, ok := ParseRunnerLLMUsage(models.UsageProviderCursor, cfg, json.RawMessage(`{"usage":{"input_tokens":0}}`))
	require.True(t, ok)
	require.Equal(t, "unknown", zero.Model)
	partial, ok := ParseRunnerLLMUsage(models.UsageProviderCursor, cfg, json.RawMessage(`{"model":"cursor/native:version","usage":{"input_tokens":6,"cache_creation_input_tokens":7},"usage_partial":true}`))
	require.True(t, ok)
	require.Equal(t, "cursor/native:version", partial.Model)
	require.Equal(t, int64(13), partial.TotalTokens)
}

func TestRecordRunnerLLMUsageFromCustomProvider(t *testing.T) {
	t.Parallel()

	recorder := &recordingUsage{}
	RecordRunnerLLMUsage(
		recorder,
		nil,
		"runnerOpenRouter.finished",
		map[string]any{
			"llmProvider": models.UsageProviderCustom,
			"model":       "kimi-k3",
			"credentials": map[string]any{"source": "integration"},
		},
		json.RawMessage(`{"usage":{"input_tokens":5,"output_tokens":2},"model":"custom/kimi-k3"}`),
	)
	require.Len(t, recorder.records, 1)
	assert.Equal(t, models.UsageProviderCustom, recorder.records[0].Provider)
	assert.Equal(t, "kimi-k3", recorder.records[0].Model)
	assert.Equal(t, "byok", recorder.records[0].FundingSource)
}

func TestBedrockUsageRecordsExactTargetAsBYOK(t *testing.T) {
	t.Parallel()
	recorder := &recordingUsage{}
	target := "arn:aws:bedrock:eu-west-1::foundation-model/amazon.nova-lite-v1:0"
	RecordRunnerLLMUsage(recorder, nil, "runnerOpenRouter.finished", map[string]any{
		"llmProvider": models.UsageProviderBedrock,
		"model":       target,
		"credentials": map[string]any{"source": "integration"},
	}, json.RawMessage(`{"usage":{"input_tokens":5,"output_tokens":2},"model":"different-reported-id","total_cost_usd":1}`))
	require.Len(t, recorder.records, 1)
	record := recorder.records[0]
	assert.Equal(t, models.UsageProviderBedrock, record.Provider)
	assert.Equal(t, target, record.Model)
	assert.Equal(t, models.UsageFundingSourceBYOK, record.FundingSource)
	assert.EqualValues(t, 7, record.TotalTokens)
	assert.Nil(t, record.CostMicros)
}

func TestRecordRunnerLLMUsageFromSuperPlaneFinishedEvent(t *testing.T) {
	t.Parallel()

	recorder := &recordingUsage{}
	RecordRunnerLLMUsage(
		recorder,
		nil,
		"runnerSuperPlane.finished",
		map[string]any{
			"hostedProvider": models.UsageProviderOpenRouter,
			"model":          "anthropic/claude-sonnet-4-6",
			"credentials":    map[string]any{"source": "hosted"},
		},
		json.RawMessage(`{"usage":{"input_tokens":5,"output_tokens":2},"model":"anthropic/claude-sonnet-4-6"}`),
	)
	require.Len(t, recorder.records, 1)
	assert.Equal(t, models.UsageProviderOpenRouter, recorder.records[0].Provider)
	assert.Equal(t, "hosted", recorder.records[0].FundingSource)
	assert.Equal(t, "anthropic/claude-sonnet-4-6", recorder.records[0].Model)
}

func TestParsedSuperPlaneOpenRouterModelsArePriced(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		model string
		want  string
	}{
		{name: "anthropic prefix", model: "anthropic/claude-sonnet-4-6", want: "anthropic/claude-sonnet-4-6"},
		{name: "openrouter gateway", model: "openrouter/anthropic/claude-sonnet-4-6", want: "anthropic/claude-sonnet-4-6"},
		{name: "gemini", model: "google/gemini-3.7-flash", want: "google/gemini-3.7-flash"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := json.Marshal(map[string]any{
				"model": tc.model,
				"usage": map[string]any{"input_tokens": 5, "output_tokens": 2},
			})
			require.NoError(t, err)

			record, ok := ParseRunnerLLMUsage(
				models.UsageProviderOpenRouter,
				map[string]any{
					"model":       tc.model,
					"credentials": map[string]any{"source": CredentialsSourceHosted},
				},
				result,
			)
			require.True(t, ok)
			assert.Equal(t, tc.want, record.Model)
			assert.True(t, pricebook.IsPriced(record.Provider, record.Model))
		})
	}
}

func TestProcessTaskStatusRecordsUsageWhenExecutionAlreadyFinished(t *testing.T) {
	t.Parallel()

	recorder := &recordingUsage{}
	state := &contexts.ExecutionStateContext{Finished: true}
	exit := 0
	task := &core.RunnerTask{
		State:    "succeeded",
		ExitCode: &exit,
		Result:   json.RawMessage(`{"usage":{"input_tokens":1200,"output_tokens":80},"model":"claude-sonnet-4-6"}`),
	}

	require.NoError(t, processTaskStatus(
		state,
		task,
		"runnerClaudeCode.finished",
		"",
		nil,
		recorder,
		map[string]any{"credentials": map[string]any{"source": "hosted"}},
	))
	require.Len(t, recorder.records, 1)
	assert.Equal(t, int64(1280), recorder.records[0].TotalTokens)
	assert.Empty(t, state.Payloads)
}
