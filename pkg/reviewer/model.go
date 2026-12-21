// Package reviewer reviews committed changes without executing repository code.
package reviewer

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Executor runs one isolated, tool-free model request.
type Executor interface {
	Complete(context.Context, Task) (Completion, error)
}

type Task struct {
	Stage        string          `json:"stage"`
	Instructions string          `json:"instructions"`
	Evidence     json.RawMessage `json:"evidence"`
	Schema       json.RawMessage `json:"schema"`
	Limit        int             `json:"limit"`
	Effort       string          `json:"effort"`
}

type Completion struct {
	Data     json.RawMessage `json:"data"`
	Model    string          `json:"model"`
	Incoming int             `json:"input_tokens"`
	Outgoing int             `json:"output_tokens"`
	Cached   int             `json:"cached_tokens"`
	USD      *float64        `json:"usd,omitempty"`
}

//go:embed candidates.json
var candidateSchema []byte

//go:embed verdicts.json
var verdictSchema []byte

func compileSchema(name string, raw []byte) *jsonschema.Schema {
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		panic(err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(name, value); err != nil {
		panic(err)
	}
	return compiler.MustCompile(name)
}

var (
	candidates = compileSchema("candidates.json", candidateSchema)
	verdicts   = compileSchema("verdicts.json", verdictSchema)
	secretName = regexp.MustCompile(`(?i)(token|password|secret|api_key|private_key|subscription_proxy)$`)
	privateKey = regexp.MustCompile(`(?s)-----BEGIN [^-]*PRIVATE KEY-----.*?(?:-----END [^-]*PRIVATE KEY-----|$)`)
	assignment = regexp.MustCompile(`(?i)([\w-]*(?:password|secret|api[_-]?key|token)["']?\s*[:=]\s*["'])([^"'\n]{6,})`)
	credential = regexp.MustCompile(`(?i)\b(?:sk-[\w-]{16,}|gh[pousr]_[\w-]{16,}|github_pat_[\w-]+|AKIA[A-Z0-9]{16}|Bearer\s+[\w./+=-]{12,})`)
)

func redact(text string) string {
	for _, entry := range os.Environ() {
		name, secret, _ := strings.Cut(entry, "=")
		if len(secret) >= 8 && secretName.MatchString(name) {
			text = strings.ReplaceAll(text, secret, "[REDACTED]")
		}
	}
	text = privateKey.ReplaceAllString(text, "[REDACTED]")
	text = assignment.ReplaceAllString(text, "${1}[REDACTED]")
	return credential.ReplaceAllString(text, "[REDACTED]")
}

// Sanitize decoded strings, including keys such as repository paths.
func sanitize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		clean := make(map[string]any, len(x))
		for k, item := range x {
			clean[redact(k)] = sanitize(item)
		}
		return clean
	case []any:
		for i, item := range x {
			x[i] = sanitize(item)
		}
	case string:
		return redact(x)
	}
	return v
}

func sanitizedJSON(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var decoded any
	if err = json.Unmarshal(raw, &decoded); err != nil {
		return nil, err
	}
	return json.Marshal(sanitize(decoded))
}

var errReviewBudget = errors.New("review budget exhausted before completion")

type client struct {
	outputLimit  int
	instructions string
	executor     Executor
	remaining    int
	effort       string
	diagnostics  io.Writer
	trace        bool
}

func (c *client) ask(ctx context.Context, stage string, payload map[string]any, answer any) error {
	evidence, err := sanitizedJSON(payload)
	if err != nil {
		return err
	}
	maxOutput := 20000
	if c.outputLimit > 0 {
		maxOutput = c.outputLimit
		c.outputLimit = 0
	}
	task := Task{Stage: stage, Evidence: evidence, Effort: c.effort, Limit: min(maxOutput, c.remaining-len(evidence)/3-1000)}
	if task.Limit < 1000 {
		return errReviewBudget
	}
	schema := candidates
	task.Instructions, task.Schema = discover, candidateSchema
	if stage == "verdicts" {
		schema = verdicts
		task.Instructions, task.Schema = verify, verdictSchema
	}
	if c.instructions != "" {
		task.Instructions = c.instructions
		c.instructions = ""
	}
	start := time.Now()
	result, err := c.executor.Complete(ctx, task)
	if err != nil {
		return fmt.Errorf("%s: %w", stage, err)
	}
	if result.Model == "" || result.Cached < 0 || result.Incoming <= 0 || result.Cached > result.Incoming || result.Outgoing <= 0 || result.Outgoing > task.Limit {
		return errors.New("invalid executor usage")
	}
	if err := json.NewEncoder(c.diagnostics).Encode(map[string]any{"stage": stage, "model": redact(result.Model), "input_tokens": result.Incoming, "output_tokens": result.Outgoing, "cached_tokens": result.Cached, "usd": result.USD, "seconds": time.Since(start).Seconds()}); err != nil {
		return err
	}
	if result.Incoming > c.remaining-result.Outgoing {
		return errors.New("review exceeded the token budget")
	}
	c.remaining -= result.Incoming + result.Outgoing
	parsed, err := jsonschema.UnmarshalJSON(bytes.NewReader(result.Data))
	if err != nil || schema.Validate(parsed) != nil {
		return errors.New("invalid structured model response")
	}
	clean, err := sanitizedJSON(result.Data)
	if err != nil || json.Unmarshal(clean, answer) != nil {
		return errors.New("invalid model fields")
	}
	return nil
}
