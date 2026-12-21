package reviewer

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/superplanehq/superplane/pkg/runners/protocol"
)

//go:embed harness.cjs
var harness string

type factory struct {
	dir   string
	route protocol.ReviewerRoute
}

func newExecutor(model string) (Executor, error) {
	dir := os.Getenv("SUPERPLANE_TASK_DIR")
	if dir == "" {
		if os.Getenv("SUPERPLANE_TASK_ID") != "" {
			return nil, errors.New("missing Factory task directory")
		}
		if model == "" {
			model = "gpt-5.4-2026-03-05"
		}
		endpoint := "https://api.openai.com/v1/responses"
		if meter := os.Getenv("SUPERPLANE_REVIEW_EVALUATION_URL"); meter != "" {
			u, err := url.Parse(meter)
			if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" ||
				u.User != nil || u.Path != "/v1/responses" || u.RawQuery != "" || u.Fragment != "" {
				return nil, errors.New("invalid local review evaluation endpoint")
			}
			endpoint = meter
		}
		return localOpenAI{model: model, endpoint: endpoint}, nil
	}
	if model != "" {
		return nil, errors.New("select the review model in Factory agent settings")
	}
	if !filepath.IsAbs(dir) {
		return nil, errors.New("invalid Factory task directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	b, err := root.ReadFile("reviewer.json")
	f := factory{dir: dir}
	if err != nil || json.Unmarshal(b, &f.route) != nil || f.route.Model == "" || f.route.Source == "" {
		return nil, errors.New("enable the reviewer and select a model in Factory")
	}
	switch f.route.Source {
	case "hosted":
		if f.route.Harness != "openrouter" {
			return nil, errors.New("invalid hosted review route")
		}
	case "subscription":
		if f.route.Harness == "openrouter" {
			return nil, errors.New("invalid subscription review route")
		}
	case "integration", "secret":
		if f.route.Harness == "cursor" {
			return nil, errors.New("select a subscription for Grok Build")
		}
	default:
		return nil, errors.New("unsupported review credential source")
	}
	if f.route.Provider != "" && (f.route.Harness != "openrouter" || f.route.Source != "integration" || f.route.Provider != "custom") {
		return nil, errors.New("invalid review provider")
	}
	return f, nil
}

func (f factory) Complete(ctx context.Context, task Task) (Completion, error) {
	var result Completion
	scratch, err := os.MkdirTemp("", "superplane-review-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(scratch)
	payload, err := json.Marshal(struct {
		Task
		Route protocol.ReviewerRoute `json:"route"`
	}{task, f.route})
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "-e", harness) // #nosec G204 -- the runner embeds the script at build time. Task data goes to stdin.
	cmd.Dir = scratch
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + scratch, "SUPERPLANE_TASK_DIR=" + f.dir}
	names := []string{"SUPERPLANE_RESULT_FILE", "NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE"}
	switch f.route.Harness {
	case "codex":
		if f.route.Source == "subscription" {
			names = append(names, "CODEX_HOME", "SUPERPLANE_CODEX_SUBSCRIPTION_TOKEN", "CODEX_REFRESH_TOKEN_URL_OVERRIDE", "SUPERPLANE_BASE_URL")
		} else {
			names = append(names, "OPENAI_API_KEY", "OPENAI_BASE_URL")
		}
	case "claude-code":
		if f.route.Source == "subscription" {
			names = append(names, "SUPERPLANE_CLAUDE_SUBSCRIPTION_PROXY")
		} else {
			names = append(names, "ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL")
		}
	case "cursor":
		names = append(names, "SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY")
	case "openrouter":
		if f.route.Provider == "custom" {
			names = append(names, "CUSTOM_LLM_API_KEY", "CUSTOM_LLM_BASE_URL", "CUSTOM_LLM_API_TYPE")
		} else {
			names = append(names, "OPENROUTER_API_KEY", "OPENROUTER_BASE_URL")
		}
	default:
		return result, errors.New("unsupported Factory review harness")
	}
	for _, key := range names {
		if v, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	raw, err := cmd.Output()
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if err != nil || json.Unmarshal(raw, &result) != nil || result.Model != f.route.Model {
		return Completion{}, errors.New("review failed in Factory. Check model access, usage and structured output")
	}
	return result, nil
}

// Local evaluation uses the Responses API. Factory never falls back to this adapter.
type localOpenAI struct{ model, endpoint string }

func (o localOpenAI) Complete(ctx context.Context, t Task) (Completion, error) {
	key := os.Getenv("OPENAI_API_KEY")
	if key == "" {
		return Completion{}, errors.New("set OPENAI_API_KEY for local reviews")
	}
	body, err := json.Marshal(map[string]any{
		"model": o.model, "store": false, "instructions": t.Instructions, "input": string(t.Evidence),
		"max_output_tokens": t.Limit, "reasoning": map[string]string{"effort": t.Effort},
		"text": map[string]any{"format": map[string]any{"type": "json_schema", "name": t.Stage, "strict": true, "schema": t.Schema}},
	})
	if err != nil {
		return Completion{}, err
	}
	client := http.Client{Timeout: 6 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.endpoint, bytes.NewReader(body))
		if err != nil {
			return Completion{}, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		response, err := client.Do(req)
		if err != nil {
			return Completion{}, err
		}
		if response.StatusCode == http.StatusOK {
			defer response.Body.Close()
			return decodeResponse(response.Body)
		}
		response.Body.Close()
		if attempt >= 2 || (response.StatusCode != 429 && response.StatusCode < 500) {
			return Completion{}, fmt.Errorf("model request failed with HTTP %d", response.StatusCode)
		}
		select {
		case <-ctx.Done():
			return Completion{}, ctx.Err()
		case <-time.After(time.Second << attempt):
		}
	}
}

func decodeResponse(reader io.Reader) (Completion, error) {
	var response struct {
		Status, Model string
		Usage         struct {
			Input   int `json:"input_tokens"`
			Output  int `json:"output_tokens"`
			Details struct {
				Cached int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		}
		Output []struct {
			Type    string
			Content []struct{ Type, Text string }
		}
	}
	if json.NewDecoder(io.LimitReader(reader, 8<<20)).Decode(&response) != nil || response.Status != "completed" {
		return Completion{}, errors.New("incomplete model response")
	}
	usage := response.Usage
	result := Completion{Model: response.Model, Incoming: usage.Input, Outgoing: usage.Output, Cached: usage.Details.Cached}
	for _, item := range response.Output {
		if item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			if part.Type != "output_text" || result.Data != nil {
				return Completion{}, errors.New("unexpected model response")
			}
			result.Data = json.RawMessage(part.Text)
		}
	}
	if result.Data == nil {
		return Completion{}, errors.New("missing structured model response")
	}
	rates := map[string][3]float64{"gpt-5.4-2026-03-05": {2.5, .25, 15}, "gpt-5.4-mini-2026-03-17": {.75, .075, 4.5}}
	if r, ok := rates[result.Model]; ok {
		usd := (float64(result.Incoming-result.Cached)*r[0] + float64(result.Cached)*r[1] + float64(result.Outgoing)*r[2]) / 1e6
		result.USD = &usd
	}
	return result, nil
}
