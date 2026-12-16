package runnerapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	"github.com/superplanehq/superplane/test/support"
)

func TestCursorRunnerCannotReceiveCredentials(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	runner, registration, fleet := createRegistrationFixture(t)
	signer := jwt.NewSigner("cursor-runner-test")
	server, err := NewServer(signer, r.Encryptor, runnerlogs.StoreFS, nil)
	require.NoError(t, err)
	grant, err := MintRegistrationToken(signer, runner, registration, fleet.Slug, nil)
	require.NoError(t, err)
	registered := executeRegistrationRequest(t, server, grant, runner.RunnerVersion)
	require.Equal(t, http.StatusOK, registered.Code)
	var credentials registerRunnerResponse
	require.NoError(t, json.Unmarshal(registered.Body.Bytes(), &credentials))

	taskID := uuid.New()
	payload, err := json.Marshal(api.TaskPayload{ID: taskID.String(), CursorSubscription: true, Authorization: json.RawMessage(`{}`)})
	require.NoError(t, err)
	sealed, err := r.Encryptor.Encrypt(t.Context(), payload, []byte(taskID.String()))
	require.NoError(t, err)
	now := time.Now()
	require.NoError(t, db.Create(&models.RunnerTask{
		ID: taskID, OrganizationID: r.Organization.ID, RunnerID: &runner.ID, FleetID: fleet.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateRunning,
		PayloadCiphertext: sealed, QueuedAt: now, StartedAt: &now,
	}).Error)

	for suffix, want := range map[string]int{"/cursor-credential": http.StatusNotFound, "/access-token": http.StatusForbidden} {
		request := httptest.NewRequest(http.MethodPost, "/runner/v1/tasks/"+taskID.String()+suffix, nil)
		request.Header.Set("Authorization", "Bearer "+credentials.AccessToken)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		require.Equal(t, want, response.Code, "%s: %s", suffix, response.Body.String())
	}
}
