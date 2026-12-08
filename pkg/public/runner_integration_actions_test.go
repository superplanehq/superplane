package public

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/issues"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

type recordingIntegrationAction struct {
	core.Action
	connection  uuid.UUID
	calls       int
	callContext context.Context
	failure     error
}

func (a *recordingIntegrationAction) Call(ctx core.ActionCallContext) (any, error) {
	a.connection, a.callContext = ctx.Integration.ID(), ctx.Context
	a.calls++
	return map[string]any{"number": 42}, a.failure
}

type callableTestIntegration struct {
	core.Integration
	action core.Action
}

func (i callableTestIntegration) Actions() []core.Action { return []core.Action{i.action} }

func TestRunnerIntegrationBindingAuthorization(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	execution, factory, _ := mustTaskLinkedAgentRun(t, r)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	installation := models.NewIntegration(uuid.New(), r.Organization.ID, "github", "engineering-github", nil)
	installation.State = models.IntegrationStateReady
	require.NoError(t, db.Create(installation).Error)
	version, source := publishTestIntegrationBinding(t, execution, factory.ID, installation)
	original, err := r.Registry.GetIntegration("github")
	require.NoError(t, err)
	action := &recordingIntegrationAction{Action: &issues.GetIssue{}}
	r.Registry.Integrations["github"] = callableTestIntegration{Integration: original, action: action}
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	request := func(path, body string, status int) {
		t.Helper()
		response := runnerRequest(t, server, http.MethodPost, token, path, body)
		require.Equal(t, status, response.Code, response.Body.String())
	}
	const path = "/api/v1/runner/integrations/github/actions/getIssue"
	const input = `{"repository":"acme/api","issueNumber":"42"}`
	request(path, input, http.StatusOK)
	require.Equal(t, installation.ID, action.connection)
	_, bounded := action.callContext.Deadline()
	require.True(t, bounded)
	request(path, `{}`, http.StatusBadRequest)
	request("/api/v1/runner/integrations/jira/actions/getIssue", input, http.StatusForbidden)
	request("/api/v1/runner/integrations/github/actions/runWorkflow", input, http.StatusNotFound)
	require.Equal(t, 1, action.calls)
	// Renaming or recreating a name cannot retarget the published revision.
	require.NoError(t, db.Model(installation).Update("installation_name", "renamed").Error)
	request(path, input, http.StatusOK)
	require.Equal(t, installation.ID, action.connection)
	require.NoError(t, installation.SoftDeleteInTransaction(db))
	replacement := models.NewIntegration(uuid.New(), r.Organization.ID, "github", "engineering-github", nil)
	replacement.State = models.IntegrationStateReady
	require.NoError(t, db.Create(replacement).Error)
	request(path, input, http.StatusForbidden)
	require.Equal(t, 2, action.calls)
	// A live binding replacement does not expand an already issued token.
	for i := range version.Nodes {
		version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: map[string]runner.PublishedIntegrationBinding{"github": {Uses: "engineering-github", ID: replacement.ID}}}
	}
	require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	request(path, input, http.StatusForbidden)
	// A newly issued token uses the new connection and rechecks its capability.
	token = runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	request(path, input, http.StatusOK)
	require.Equal(t, replacement.ID, action.connection)
	require.NoError(t, db.Model(replacement).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{{Name: "github.getIssue", State: core.IntegrationCapabilityStateDisabled}})).Error)
	request(path, input, http.StatusForbidden)
	require.NoError(t, db.Model(replacement).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{{Name: "github.getIssue", State: core.IntegrationCapabilityStateEnabled}})).Error)
	originalSource := source.Source
	source.Source = githubToolsTestSource
	require.NoError(t, source.Save(db))
	request(path, input, http.StatusForbidden)
	source.Source = originalSource
	require.NoError(t, source.Save(db))
	otherOrg := support.CreateOrganization(t, r, r.User)
	foreign := models.NewIntegration(uuid.New(), otherOrg.ID, "github", "engineering-github", nil)
	foreign.State = models.IntegrationStateReady
	require.NoError(t, db.Create(foreign).Error)
	for i := range version.Nodes {
		version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: map[string]runner.PublishedIntegrationBinding{"github": {Uses: "engineering-github", ID: foreign.ID}}}
	}
	require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	token = runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	request(path, input, http.StatusForbidden)
	// Restore the valid binding so this denial specifically exercises execution completion.
	for i := range version.Nodes {
		version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: map[string]runner.PublishedIntegrationBinding{"github": {Uses: "engineering-github", ID: replacement.ID}}}
	}
	require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	token = runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateFinished).Error)
	request(path, input, http.StatusForbidden)
	require.Equal(t, 3, action.calls)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	for _, failure := range []struct {
		err    error
		status int
	}{
		{&github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusTooManyRequests}, Message: "secret-provider-token"}, http.StatusTooManyRequests},
		{context.DeadlineExceeded, http.StatusGatewayTimeout},
		{&github.RateLimitError{}, http.StatusTooManyRequests},
		{&github.AbuseRateLimitError{}, http.StatusTooManyRequests},
	} {
		action.failure = failure.err
		response := runnerRequest(t, server, http.MethodPost, token, path, input)
		require.Equal(t, failure.status, response.Code)
		require.NotContains(t, response.Body.String(), "secret-provider-token")
	}
}

func publishTestIntegrationBinding(t *testing.T, execution core.ExecutionContext, factoryID uuid.UUID, installation *models.Integration) (*models.CanvasVersion, *models.AutomationSource) {
	t.Helper()
	db := database.DB(t.Context())
	canvasID := uuid.MustParse(execution.WorkflowID)
	version, err := models.FindLiveCanvasVersionInTransaction(db, canvasID)
	require.NoError(t, err)
	for i := range version.Nodes {
		version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: map[string]runner.PublishedIntegrationBinding{"github": {Uses: installation.InstallationName, ID: installation.ID}}}
	}
	require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	source := &models.AutomationSource{ID: uuid.New(), OrganizationID: installation.OrganizationID, FactoryID: factoryID, Name: "SDK integrations", Revision: 1, ArtifactID: canvasID.String(), ArtifactRevision: version.ID.String(), Source: githubToolsTestSource + fmt.Sprintf("integrations: {github: {uses: %q}}\n", installation.InstallationName)}
	require.NoError(t, source.Save(db))
	return version, source
}
