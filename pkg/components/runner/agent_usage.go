package runner

import (
	"encoding/json"
	"math"
	"strings"

	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/llm/modelid"
	"github.com/superplanehq/superplane/pkg/models"
)

// Store only confirmed execution facts for history. The billing ledger is
// optional and can be disabled, and analysis runs omit the raw result.
func saveCursorResult(meta core.MetadataWriter, task *core.RunnerTask, event string) error {
	if event != "runnerCursor.finished" {
		return nil
	}
	var result struct {
		Model   string `json:"model"`
		Partial bool   `json:"usage_partial"`
		Reason  string `json:"failure_reason"`
	}
	if len(task.Result) > 0 {
		_ = json.Unmarshal(task.Result, &result)
	}
	record, measured := ParseRunnerLLMUsage(models.UsageProviderCursor, nil, task.Result)
	facts := models.CursorExecutionResult{Model: result.Model, UsageMeasured: measured, UsagePartial: result.Partial, TotalTokens: record.TotalTokens}
	switch strings.ToLower(strings.TrimSpace(task.State)) {
	case "failed", "lost":
		switch result.Reason {
		case "cursor_connection", "cursor_model", "cursor_quota":
			facts.FailureReason = result.Reason
		default:
			facts.FailureReason = "cursor_retry"
		}
	}
	return mergeExecutionMetadata(meta, map[string]any{models.CursorResultKey: facts})
}

func RecordRunnerLLMUsage(usage core.UsageRecorder, logger *log.Entry, finishedEventType string, configuration any, result json.RawMessage) {
	if usage == nil {
		return
	}
	provider, ok := providerForFinishedEvent(finishedEventType, configuration)
	if !ok {
		return
	}
	record, ok := ParseRunnerLLMUsage(provider, configuration, result)
	if !ok {
		return
	}
	record.IdempotencyKey = models.UsageIdempotencyKeyRunner
	if err := usage.Record(record); err != nil && logger != nil {
		logger.WithError(err).Error("failed to record runner LLM usage")
	}
}

func ParseRunnerLLMUsage(provider string, configuration any, result json.RawMessage) (core.UsageRecord, bool) {
	parsed := parseRunnerResultUsage(result)
	if provider == models.UsageProviderBedrock {
		parsed.CostMicros = nil
	}
	total := parsed.InputTokens + parsed.OutputTokens + parsed.CacheReadTokens + parsed.CacheWriteTokens + parsed.ReasoningTokens
	measuredZero := provider == models.UsageProviderCursor && parsed.Measured
	if total == 0 && parsed.CostMicros == nil && !measuredZero {
		return core.UsageRecord{}, false
	}

	model := modelid.CatalogModelID(parsed.Model)
	if provider == models.UsageProviderCursor {
		model = parsed.Model
	} else if provider == models.UsageProviderBedrock {
		model = configurationString(configuration, "model")
	} else if model == "" {
		model = modelid.CatalogModelID(configurationString(configuration, "model"))
	}
	if model == "" && provider == models.UsageProviderAnthropic {
		model = modelFromClaudeUsage(result, parsed)
	}
	if model == "" {
		model = "unknown"
	}

	fundingSource := FundingSourceForCredentials(configurationCredentialsSource(configuration))
	if provider == models.UsageProviderBedrock {
		fundingSource = models.UsageFundingSourceBYOK
	}
	if provider == models.UsageProviderCursor {
		// Cursor always uses the confirmed funding member's subscription.
		fundingSource = models.UsageFundingSourceSubscription
	}
	return core.UsageRecord{
		Provider:         provider,
		Model:            model,
		InputTokens:      parsed.InputTokens,
		OutputTokens:     parsed.OutputTokens,
		CacheReadTokens:  parsed.CacheReadTokens,
		CacheWriteTokens: parsed.CacheWriteTokens,
		ReasoningTokens:  parsed.ReasoningTokens,
		TotalTokens:      total,
		CostMicros:       parsed.CostMicros,
		FundingSource:    fundingSource,
	}, true
}

func providerForFinishedEvent(finishedEventType string, configuration any) (string, bool) {
	switch finishedEventType {
	case "runnerClaudeCode.finished":
		return models.UsageProviderAnthropic, true
	case "runnerCodex.finished":
		return models.UsageProviderOpenAI, true
	case "runnerCursor.finished":
		return models.UsageProviderCursor, true
	case "runnerOpenRouter.finished":
		if provider := configurationString(configuration, "llmProvider"); provider == models.UsageProviderCustom || provider == models.UsageProviderBedrock {
			return provider, true
		}
		return models.UsageProviderOpenRouter, true
	case "runnerSuperPlane.finished":
		provider := configurationString(configuration, "hostedProvider")
		if provider == "" {
			return "", false
		}
		return provider, true
	default:
		return "", false
	}
}

type parsedRunnerUsage struct {
	Measured         bool
	Model            string
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
	CostMicros       *int64
}

func parseRunnerResultUsage(raw json.RawMessage) parsedRunnerUsage {
	if len(raw) == 0 {
		return parsedRunnerUsage{}
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return parsedRunnerUsage{}
	}
	usage, _ := payload["usage"].(map[string]any)
	measured := false
	for _, key := range []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens", "reasoning_tokens"} {
		if n, ok := asInt(usage[key]); ok && n >= 0 {
			measured = true
			break
		}
	}
	return parsedRunnerUsage{
		Measured:         measured,
		Model:            firstString(payload, "model", "model_id"),
		InputTokens:      firstInt(payload, "input_tokens", "prompt_tokens"),
		OutputTokens:     firstInt(payload, "output_tokens", "completion_tokens"),
		CacheReadTokens:  firstInt(payload, "cache_read_input_tokens", "cached_input_tokens", "cache_read_tokens"),
		CacheWriteTokens: firstInt(payload, "cache_creation_input_tokens", "cache_write_tokens"),
		ReasoningTokens:  firstInt(payload, "reasoning_tokens"),
		CostMicros:       costMicrosFromPayload(payload),
	}
}

func modelFromClaudeUsage(raw json.RawMessage, usage parsedRunnerUsage) string {
	type tokenCounts struct {
		InputTokens      int64 `json:"inputTokens"`
		OutputTokens     int64 `json:"outputTokens"`
		CacheReadTokens  int64 `json:"cacheReadInputTokens"`
		CacheWriteTokens int64 `json:"cacheCreationInputTokens"`
	}
	var result struct {
		ModelUsage map[string]tokenCounts `json:"modelUsage"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || len(result.ModelUsage) != 1 {
		return ""
	}

	// Claude's modelUsage may cover only the last prompt, while usage covers the whole run.
	runTokens := tokenCounts{
		InputTokens:      usage.InputTokens,
		OutputTokens:     usage.OutputTokens,
		CacheReadTokens:  usage.CacheReadTokens,
		CacheWriteTokens: usage.CacheWriteTokens,
	}
	if runTokens == (tokenCounts{}) {
		return ""
	}
	for model, tokens := range result.ModelUsage {
		if tokens == runTokens && models.IsClaudeNativeModelID(model) {
			return model
		}
	}
	return ""
}

func costMicrosFromPayload(payload map[string]any) *int64 {
	if usage, ok := payload["usage"].(map[string]any); ok {
		if micros := costMicrosFromPayload(usage); micros != nil {
			return micros
		}
	}
	if v, ok := asFloat(payload["total_cost_usd"]); ok && v > 0 {
		micros := int64(math.Round(v * 1_000_000))
		return &micros
	}
	if v, ok := asFloat(payload["cost_usd"]); ok && v > 0 {
		micros := int64(math.Round(v * 1_000_000))
		return &micros
	}
	return nil
}

func firstString(payload map[string]any, keys ...string) string {
	if usage, ok := payload["usage"].(map[string]any); ok {
		if v := firstString(usage, keys...); v != "" {
			return v
		}
	}
	for _, key := range keys {
		if v, ok := payload[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func firstInt(payload map[string]any, keys ...string) int64 {
	if usage, ok := payload["usage"].(map[string]any); ok {
		if v := firstInt(usage, keys...); v != 0 {
			return v
		}
	}
	for _, key := range keys {
		if v, ok := asInt(payload[key]); ok {
			return v
		}
	}
	return 0
}

func asInt(value any) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int32:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		return int64(v), true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}

func asFloat(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		n, err := v.Float64()
		return n, err == nil
	default:
		return 0, false
	}
}

func configurationString(configuration any, key string) string {
	cfg, ok := configuration.(map[string]any)
	if !ok {
		return ""
	}
	v, _ := cfg[key].(string)
	return strings.TrimSpace(v)
}

func configurationCredentialsSource(configuration any) string {
	cfg, ok := configuration.(map[string]any)
	if !ok {
		return ""
	}
	credentials, _ := cfg["credentials"].(map[string]any)
	if credentials == nil {
		return ""
	}
	source, _ := credentials["source"].(string)
	return strings.TrimSpace(source)
}
