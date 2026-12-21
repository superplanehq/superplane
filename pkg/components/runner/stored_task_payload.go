package runner

import (
	"slices"

	"github.com/superplanehq/superplane/pkg/runners/api"
)

// StoredRunnerTaskPayload includes server-only metadata in the encrypted task.
type StoredRunnerTaskPayload struct {
	api.TaskPayload
	CodexRefinementCredentials []string `json:"codex_refinement_credentials,omitempty"`
}

const CodexRefinementCredentialsField = "codex_refinement_credentials"

func UsesCodexSubscription(environment []api.EnvironmentVariable) bool {
	return slices.ContainsFunc(environment, func(item api.EnvironmentVariable) bool {
		return item.Name == EnvCodexSubscriptionToken && item.Value != ""
	})
}

func (p StoredRunnerTaskPayload) OutputRedactor(secrets ...string) func(string) string {
	if p.IsolateRefinementEnv && UsesCodexSubscription(p.Environment) {
		if len(p.CodexRefinementCredentials) == 0 {
			return nil
		}
		secrets = append(secrets, p.CodexRefinementCredentials...)
	}
	return NewOutputRedactor(p.TaskPayload, secrets...)
}
