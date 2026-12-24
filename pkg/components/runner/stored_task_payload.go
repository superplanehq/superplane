package runner

import (
	"encoding/json"
	"slices"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"gorm.io/gorm"
)

// StoredRunnerTaskPayload includes server-only metadata in the encrypted task.
type StoredRunnerTaskPayload struct {
	api.TaskPayload
	CodexRefinementCredentials []string                `json:"codex_refinement_credentials,omitempty"`
	CodexImplement             *CodexImplementCoverage `json:"codex_implement,omitempty"`
}

// Only the worker can start coverage. A later refresh cannot establish which
// credentials an older issuer already sent to a task.
type CodexImplementCoverage struct {
	Version     int
	Scope       CodexSubscriptionScope
	Offers      []string
	Credentials []string
	Restored    bool
}

// Use the version that started the run. The live canvas can change while
// a task waits for a runner.
func IsImplementRun(tx *gorm.DB, runID uuid.UUID) (bool, error) {
	run, err := models.FindUnscopedCanvasRun(tx, runID)
	if err != nil {
		return false, err
	}
	version, err := models.FindCanvasVersionInTransaction(tx, run.WorkflowID, run.VersionID)
	if err != nil {
		return false, err
	}
	const implement = "line-implementation"
	pinned := models.FactoryAppTemplateID(version.Nodes) == implement
	if run.FactoryContext != nil {
		template := run.FactoryContext.Data().TemplateID
		if template != "" && (template == implement) != pinned {
			return false, models.ErrCodexConnectionStale
		}
	}
	return pinned, nil
}

func (p *StoredRunnerTaskPayload) AdmitCodexImplement(tx *gorm.DB, taskID, orgID, runID uuid.UUID, scope CodexSubscriptionScope) error {
	p.CodexImplement = &CodexImplementCoverage{Version: 1, Scope: scope}
	auth, err := p.ValidateCodexImplement(tx, taskID, orgID)
	if err != nil {
		return err
	}
	if auth.CanvasRunID != runID || NewOutputRedactor(p.TaskPayload) == nil {
		return models.ErrCodexConnectionStale
	}
	// The worker has bound the task ID but has not inserted the task yet.
	auth.RunnerTaskID = uuid.Nil
	return validateRunnerTokenScope(tx, auth)
}

func (p StoredRunnerTaskPayload) ValidateCodexImplement(tx *gorm.DB, taskID, orgID uuid.UUID) (*RunnerScope, error) {
	c := p.CodexImplement
	if c == nil || c.Version != 1 || c.Scope.TaskID != taskID || c.Scope.OrganizationID != orgID ||
		c.Scope.Refinement || c.Scope.Generation < 1 || c.Scope.ConnectionID == uuid.Nil || c.validateHistory() != nil {
		return nil, models.ErrCodexConnectionStale
	}
	if p.ID != taskID.String() || p.IsolateRefinementEnv || !UsesCodexSubscription(p.Environment) || api.ValidateEnvironment(p.Environment) != "" {
		return nil, models.ErrCodexConnectionStale
	}
	var auth RunnerScope
	if json.Unmarshal(p.Authorization, &auth) != nil || auth.complete() != nil || auth.Flow != RunnerFlowTask ||
		auth.RunnerTaskID != taskID || auth.OrganizationID != orgID || auth.FactoryID != c.Scope.FactoryID || !auth.HasScope(ScopePullRequestsWrite) {
		return nil, models.ErrCodexConnectionStale
	}
	lease, err := models.FindCodexLeaseForTask(tx, c.Scope.ConnectionID, taskID, c.Scope.Generation)
	if err != nil {
		return nil, err
	}
	if lease.Purpose != models.CodexLeasePurposeRun || lease.FactoryID == nil || *lease.FactoryID != auth.FactoryID {
		return nil, models.ErrCodexConnectionStale
	}
	return &auth, nil
}

func (c *CodexImplementCoverage) RecordOffer(token string) error {
	if token == "" || c.Restored {
		return models.ErrCodexConnectionStale
	}
	c.Offers = appendUniqueCredentials(c.Offers, []string{token})
	return c.validateHistory()
}

// Restore authenticates with an offered token. Refresh authenticates with
// the lease secret returned by a previous restore.
func (c *CodexImplementCoverage) RecordCredentials(issued []string, offer string) error {
	if (offer != "" && !slices.Contains(c.Offers, offer)) || (offer == "" && !c.Restored) {
		return models.ErrCodexConnectionStale
	}
	c.Credentials = appendUniqueCredentials(c.Credentials, issued)
	c.Restored = true
	return c.validateHistory()
}

func appendUniqueCredentials(history, issued []string) []string {
	for _, value := range issued {
		if value != "" && !slices.Contains(history, value) {
			history = append(history, value)
		}
	}
	return history
}

func (c CodexImplementCoverage) validateHistory() error {
	// A restore supplies an access token, identity token and lease secret.
	if (c.Restored && (len(c.Offers) == 0 || len(c.Credentials) < 3)) || (!c.Restored && len(c.Credentials) != 0) {
		return models.ErrCodexConnectionStale
	}
	encoded, err := json.Marshal(c)
	if err != nil || len(encoded) > maxCodexAuthBundleBytes+4096 || slices.Contains(c.Offers, "") || slices.Contains(c.Credentials, "") {
		return models.ErrCodexConnectionStale
	}
	return nil
}

func (p StoredRunnerTaskPayload) ImplementCompletionRedactor(tx *gorm.DB, task *models.RunnerTask) func(string) string {
	if _, err := p.ValidateCodexImplement(tx, task.ID, task.OrganizationID); err != nil {
		return nil
	}
	// Offers are recorded before delivery, even when the first restore fails.
	return p.implementOutputRedactor()
}

func (p StoredRunnerTaskPayload) ImplementPublicationRedactor(tx *gorm.DB, task *models.RunnerTask, caller *RunnerScope, token string) func(string) string {
	stored, err := p.ValidateCodexImplement(tx, task.ID, task.OrganizationID)
	if err != nil || !p.CodexImplement.Restored {
		return nil
	}
	if caller == nil || caller.Flow != stored.Flow || caller.FactoryID != stored.FactoryID || caller.WorkOrderID != stored.WorkOrderID ||
		caller.CanvasID != stored.CanvasID || caller.CanvasRunID != stored.CanvasRunID || caller.NodeExecutionID != stored.NodeExecutionID || caller.NodeID != stored.NodeID {
		return nil
	}
	return p.implementOutputRedactor(token)
}

func (p StoredRunnerTaskPayload) implementOutputRedactor(secrets ...string) func(string) string {
	secrets = append(secrets, p.CodexImplement.Offers...)
	return NewOutputRedactor(p.TaskPayload, append(secrets, p.CodexImplement.Credentials...)...)
}

const CodexRefinementCredentialsField = "codex_refinement_credentials"

func UsesCodexSubscription(environment []api.EnvironmentVariable) bool {
	return slices.ContainsFunc(environment, func(item api.EnvironmentVariable) bool {
		return item.Name == EnvCodexSubscriptionToken && item.Value != ""
	})
}

func (p StoredRunnerTaskPayload) OutputRedactor(secrets ...string) func(string) string {
	if p.CodexImplement != nil {
		return nil
	}
	if p.IsolateRefinementEnv && UsesCodexSubscription(p.Environment) {
		if len(p.CodexRefinementCredentials) == 0 {
			return nil
		}
		secrets = append(secrets, p.CodexRefinementCredentials...)
	}
	return NewOutputRedactor(p.TaskPayload, secrets...)
}
