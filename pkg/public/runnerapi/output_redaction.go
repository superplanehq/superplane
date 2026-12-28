package runnerapi

import (
	"bytes"
	"encoding/json"
	"slices"

	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// Sanitize the result before completion discards the payload. Downstream
// comment and pull request actions can use these results after the task ends.
func (s *Server) redactTaskCompletion(tx *gorm.DB, task *models.RunnerTask, complete completeMessage) (json.RawMessage, string) {
	if len(complete.Result) == 0 && complete.Error == "" {
		return nil, ""
	}
	payload, err := encryption.ForDB(tx, s.encryptor).Decrypt(tx.Statement.Context, task.PayloadCiphertext, []byte(task.ID.String()))
	var spec runner.StoredRunnerTaskPayload
	if err != nil || json.Unmarshal(payload, &spec) != nil || spec.ID != task.ID.String() {
		return withheldTaskCompletion(complete)
	}
	// A legacy Implement task has no history. Check the pinned run before
	// preserving the existing completion behavior for other subscriptions.
	if spec.CodexImplement == nil && !spec.IsolateRefinementEnv && runner.UsesCodexSubscription(spec.Environment) {
		execution, err := task.FindExecution(tx)
		if err != nil {
			return withheldTaskCompletion(complete)
		}
		implement, err := runner.IsImplementRun(tx, execution.RunID)
		if err != nil || implement {
			return withheldTaskCompletion(complete)
		}
	}
	hasSecretEnvironment := slices.ContainsFunc(spec.Environment, func(variable runner.TaskEnvironmentVariable) bool {
		return variable.Name == runner.EnvSecretNames
	})
	isolatedCodex := spec.IsolateRefinementEnv && runner.UsesCodexSubscription(spec.Environment)
	if !hasSecretEnvironment && !isolatedCodex && len(spec.Authorization) == 0 && !spec.ClaudeSubscription && spec.CodexImplement == nil {
		return complete.Result, complete.Error
	}
	redact := spec.OutputRedactor()
	if spec.CodexImplement != nil {
		redact = spec.ImplementCompletionRedactor(tx, task)
	}
	if redact == nil {
		return withheldTaskCompletion(complete)
	}
	if len(complete.Result) == 0 {
		return nil, redact(complete.Error)
	}
	var result any
	decoder := json.NewDecoder(bytes.NewReader(complete.Result))
	decoder.UseNumber()
	if decoder.Decode(&result) != nil {
		return withheldTaskCompletion(complete)
	}
	encoded, err := json.Marshal(redactResultStrings(result, redact))
	if err != nil {
		return withheldTaskCompletion(complete)
	}
	return encoded, redact(complete.Error)
}

func withheldTaskCompletion(complete completeMessage) (json.RawMessage, string) {
	if complete.Error == "" {
		return nil, ""
	}
	return nil, "Cannot verify credential protection for this runner result"
}

func redactResultStrings(value any, redact func(string) string) any {
	switch value := value.(type) {
	case string:
		return redact(value)
	case []any:
		for i, item := range value {
			value[i] = redactResultStrings(item, redact)
		}
	case map[string]any:
		clean := make(map[string]any, len(value))
		for key, item := range value {
			// Omit keys that contain credentials to avoid collisions with
			// legitimate keys when two keys redact to the same text.
			if redact(key) == key {
				clean[key] = redactResultStrings(item, redact)
			}
		}
		return clean
	}
	return value
}
