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
	CodexRefinementCredentials []string `json:"codex_refinement_credentials,omitempty"`
	// Keep the stored key for existing Implement runs.
	CodexPublication *CodexPublicationCoverage `json:"codex_implement,omitempty"`
}

// Only the worker can start coverage. A later refresh cannot establish which
// credentials an older issuer already sent to a task.
type CodexPublicationCoverage struct {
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

// HasTaskPublicationScope uses the server-issued runner authorization.
func (p StoredRunnerTaskPayload) HasTaskPublicationScope() bool {
	var auth RunnerScope
	return json.Unmarshal(p.Authorization, &auth) == nil && auth.canPublishTask()
}

func (s RunnerScope) canPublishTask() bool {
	return s.HasScope(ScopeTasksCreate) && (s.Flow == RunnerFlowTask || (s.Flow == RunnerFlowSchedule && s.WorkOrderID == uuid.Nil))
}

func (p *StoredRunnerTaskPayload) AdmitCodexPublication(tx *gorm.DB, taskID, orgID, runID uuid.UUID, scope CodexSubscriptionScope) error {
	p.CodexPublication = &CodexPublicationCoverage{Version: 1, Scope: scope}
	auth, err := p.ValidateCodexPublication(tx, taskID, orgID)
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

func (p StoredRunnerTaskPayload) ValidateCodexPublication(tx *gorm.DB, taskID, orgID uuid.UUID) (*RunnerScope, error) {
	c := p.CodexPublication
	if c == nil || c.Version != 1 || c.Scope.TaskID != taskID || c.Scope.OrganizationID != orgID ||
		c.Scope.Refinement || c.Scope.Generation < 1 || c.Scope.ConnectionID == uuid.Nil || c.validateHistory() != nil {
		return nil, models.ErrCodexConnectionStale
	}
	if p.ID != taskID.String() || p.IsolateRefinementEnv || !UsesCodexSubscription(p.Environment) || api.ValidateEnvironment(p.Environment) != "" {
		return nil, models.ErrCodexConnectionStale
	}
	var auth RunnerScope
	if json.Unmarshal(p.Authorization, &auth) != nil || auth.complete() != nil ||
		auth.RunnerTaskID != taskID || auth.OrganizationID != orgID || auth.FactoryID != c.Scope.FactoryID {
		return nil, models.ErrCodexConnectionStale
	}
	if !auth.canPublishTask() && (auth.Flow != RunnerFlowTask || !auth.HasScope(ScopePullRequestsWrite)) {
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

func (c *CodexPublicationCoverage) RecordOffer(token string) error {
	if token == "" || c.Restored {
		return models.ErrCodexConnectionStale
	}
	c.Offers = appendUniqueCredentials(c.Offers, []string{token})
	return c.validateHistory()
}

// Restore authenticates with an offered token. Refresh authenticates with
// the lease secret returned by a previous restore.
func (c *CodexPublicationCoverage) RecordCredentials(issued []string, offer string) error {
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

func (c CodexPublicationCoverage) validateHistory() error {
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

func (p StoredRunnerTaskPayload) CodexCompletionRedactor(tx *gorm.DB, task *models.RunnerTask) *OutputRedactor {
	if _, err := p.ValidateCodexPublication(tx, task.ID, task.OrganizationID); err != nil {
		return nil
	}
	// Offers are recorded before delivery, even when the first restore fails.
	return p.codexOutputRedactor()
}

func (p StoredRunnerTaskPayload) CodexPublicationRedactor(tx *gorm.DB, task *models.RunnerTask, caller *RunnerScope, token string, required RunnerToolScope) *OutputRedactor {
	stored, err := p.ValidateCodexPublication(tx, task.ID, task.OrganizationID)
	if err != nil || !p.CodexPublication.Restored {
		return nil
	}
	if caller == nil || caller.Flow != stored.Flow || caller.FactoryID != stored.FactoryID || caller.WorkOrderID != stored.WorkOrderID ||
		caller.CanvasID != stored.CanvasID || caller.CanvasRunID != stored.CanvasRunID || caller.NodeExecutionID != stored.NodeExecutionID || caller.NodeID != stored.NodeID {
		return nil
	}
	switch required {
	case ScopePullRequestsWrite:
		if stored.Flow != RunnerFlowTask || !stored.HasScope(ScopePullRequestsWrite) {
			return nil
		}
		// Credential coverage for task creation does not enable pull requests.
		implement, err := IsImplementRun(tx, stored.CanvasRunID)
		if err != nil || !implement {
			return nil
		}
	case ScopeTasksCreate:
		if !stored.canPublishTask() {
			return nil
		}
	default:
		return nil
	}
	return p.codexOutputRedactor(token)
}

func (p StoredRunnerTaskPayload) codexOutputRedactor(secrets ...string) *OutputRedactor {
	secrets = append(secrets, p.CodexPublication.Offers...)
	return NewOutputRedactor(p.TaskPayload, append(secrets, p.CodexPublication.Credentials...)...)
}

const CodexRefinementCredentialsField = "codex_refinement_credentials"

func UsesCodexSubscription(environment []api.EnvironmentVariable) bool {
	return slices.ContainsFunc(environment, func(item api.EnvironmentVariable) bool {
		return item.Name == EnvCodexSubscriptionToken && item.Value != ""
	})
}

func (p StoredRunnerTaskPayload) OutputRedactor(secrets ...string) *OutputRedactor {
	if p.CodexPublication != nil {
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
