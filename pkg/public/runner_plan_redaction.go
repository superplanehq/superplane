package public

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

var planCredentialName = regexp.MustCompile(`(?i)api[_-]?key|token|secret|password|credential|private[_-]?key`)

var planCredentialForms = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`(?i)(\bBearer[ \t]+)[A-Za-z0-9._~+/=-]+`), `${1}[REDACTED]`},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b`), `[REDACTED]`},
	{regexp.MustCompile(`\b(?:(?:sk-|rk-|gh[pousr]_|github_pat_|xox[baprs]-|glpat-|npm_)[A-Za-z0-9_-]{8,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{35})\b`), `[REDACTED]`},
	{regexp.MustCompile(`(?i)([?&](?:access[_-]?token|api[_-]?key|token|key|secret|password|(?:x-goog-|x-amz-)?signature|sig|credential)=)[^&#\s)]+`), `${1}[REDACTED]`},
	{regexp.MustCompile(`(?i)(https?://)[^/@\s]+:[^/@\s]+@`), `${1}[REDACTED]@`},
}

func (s *Server) planningRedactor(w http.ResponseWriter, r *http.Request, scope *runner.PlanningSessionScope) (func(string) string, bool) {
	redact := s.loadPlanningRedactor(r, scope)
	if redact == nil {
		http.Error(w, "Cannot verify credential protection for this refinement run", http.StatusForbidden)
		return nil, false
	}
	return redact, true
}

func (s *Server) loadPlanningRedactor(r *http.Request, scope *runner.PlanningSessionScope) func(string) string {
	db := database.DB(r.Context())
	var task *models.RunnerTask
	var err error
	if scope.RunnerTaskID != uuid.Nil {
		task, err = models.FindRunnerTask(db, scope.RunnerTaskID)
	} else {
		task, err = models.FindActiveRefinementTask(db, scope.OrganizationID, scope.CanvasRunID, scope.NodeExecutionID)
	}
	if err != nil || task.OrganizationID != scope.OrganizationID || task.State != models.RunnerTaskStateRunning ||
		task.StartedAt == nil || task.CancelRequestedAt != nil || len(task.PayloadCiphertext) == 0 || s.encryptor == nil {
		return nil
	}
	payload, err := s.encryptor.Decrypt(r.Context(), task.PayloadCiphertext, []byte(task.ID.String()))
	var spec api.TaskPayload
	if err != nil || json.Unmarshal(payload, &spec) != nil || spec.ID != task.ID.String() || !spec.IsolateRefinementEnv || api.ValidateEnvironment(spec.Environment) != "" {
		return nil
	}
	var stored runner.RunnerScope
	if json.Unmarshal(spec.Authorization, &stored) != nil || stored.Flow != runner.RunnerFlowPlanning ||
		stored.RunnerTaskID != task.ID || stored.OrganizationID != scope.OrganizationID || stored.FactoryID != scope.FactoryID ||
		stored.PlanningSessionID != scope.SessionID || stored.CanvasRunID != scope.CanvasRunID ||
		(scope.NodeExecutionID != uuid.Nil && stored.NodeExecutionID != scope.NodeExecutionID) || runner.ValidateRunnerScope(db, &stored) != nil {
		return nil
	}
	secrets := []string{bearerToken(r.Header.Get("Authorization"))}
	// Workspace MCP authentication is delivered in the same encrypted payload.
	for _, file := range spec.Files {
		if path.Clean(file.Path) != runner.WorkspaceMCPConfigPath {
			continue
		}
		var config struct {
			Servers []struct {
				URL     string
				Headers map[string]string
			}
		}
		if json.Unmarshal([]byte(file.Content), &config) != nil {
			return nil
		}
		for _, server := range config.Servers {
			endpoint, err := url.Parse(server.URL)
			if err != nil {
				return nil
			}
			if endpoint.User != nil {
				password, _ := endpoint.User.Password()
				secrets = append(secrets, password)
			}
			// Any query value can carry a credential, even under a custom parameter name.
			query, err := url.ParseQuery(endpoint.RawQuery)
			if err != nil {
				return nil
			}
			for _, values := range query {
				secrets = append(secrets, values...)
			}
			for parameter := range strings.SplitSeq(endpoint.RawQuery, "&") {
				_, encodedValue, _ := strings.Cut(parameter, "=")
				secrets = append(secrets, encodedValue)
			}
			for _, value := range server.Headers {
				secrets = append(secrets, value)
				if scheme, credential, ok := strings.Cut(value, " "); ok && (strings.EqualFold(scheme, "Bearer") || strings.EqualFold(scheme, "Basic")) {
					secrets = append(secrets, strings.TrimSpace(credential))
				}
			}
		}
	}
	return refinementTextRedactor(spec.Environment, secrets)
}

func refinementTextRedactor(env []api.EnvironmentVariable, secrets []string) func(string) string {
	var selected []string
	for _, variable := range env {
		if variable.Name == runner.EnvSecretNames && json.Unmarshal([]byte(variable.Value), &selected) != nil {
			return nil
		}
		// Codex subscription puts rotating OAuth credentials in an agent-readable file.
		if variable.Name == runner.EnvCodexSubscriptionToken && variable.Value != "" {
			return nil
		}
	}
	for _, variable := range env {
		if variable.Name != runner.EnvSecretNames && (planCredentialName.MatchString(variable.Name) || slices.Contains(selected, variable.Name)) {
			secrets = append(secrets, variable.Value, strings.TrimSpace(variable.Value))
		}
	}
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	pairs := make([]string, 0, len(secrets)*2)
	for _, value := range secrets {
		if value != "" {
			pairs = append(pairs, value, "[REDACTED]")
		}
	}
	exact := strings.NewReplacer(pairs...)
	return func(text string) string {
		text = exact.Replace(text)
		for _, form := range planCredentialForms {
			text = form.pattern.ReplaceAllString(text, form.replacement)
		}
		return text
	}
}

func redactPlanningSurvey(questions []models.PlanningSessionSurveyQuestion, redact func(string) string) {
	for i := range questions {
		q := &questions[i]
		q.Prompt = redact(q.Prompt)
		q.RecommendedOption = redact(q.RecommendedOption)
		for j := range q.Options {
			q.Options[j] = redact(q.Options[j])
		}
	}
}
