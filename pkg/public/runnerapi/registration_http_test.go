package runnerapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestRegisterRunnerConsumesGrantAndReturnsCredential(t *testing.T) {
	support.Setup(t)
	db := database.DB(t.Context())
	signer := jwt.NewSigner("registration-secret")
	runner, registration, fleet := createRegistrationFixture(t)
	otherRunner := &models.Runner{
		ID:            uuid.New(),
		FleetID:       fleet.ID,
		State:         models.RunnerStatePending,
		RunnerVersion: fleet.RunnerVersion,
		CreatedAt:     time.Now(),
		UpdatedAt:     time.Now(),
	}
	require.NoError(t, database.DB(t.Context()).Create(otherRunner).Error)
	otherRegistration := &models.RunnerRegistration{
		JTI:       uuid.New(),
		RunnerID:  otherRunner.ID,
		ExpiresAt: time.Now().Add(10 * time.Minute),
		CreatedAt: time.Now(),
	}
	require.NoError(t, database.DB(t.Context()).Create(otherRegistration).Error)

	token, err := MintRegistrationToken(signer, runner, registration, fleet.Slug, nil)
	require.NoError(t, err)
	server, err := NewServer(signer, &crypto.NoOpEncryptor{}, runnerlogs.StoreFS, nil)
	require.NoError(t, err)

	response := executeRegistrationRequest(t, server, token, runner.RunnerVersion,
		map[string]string{"ec2_instance_id": "i-123", "fleet_manager_id": "manager-a", "runner_provider": "aws"})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	var body registerRunnerResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	assert.Equal(t, runner.ID.String(), body.RunnerID)
	assert.Equal(t, fleet.Slug, body.FleetID)
	assert.NotEmpty(t, body.AccessToken)
	assert.True(t, body.Ephemeral)

	reloaded, err := models.FindRunner(database.DB(t.Context()), runner.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerStateIdle, reloaded.State)
	assert.Equal(t, "i-123", reloaded.Tags.Data()["ec2_instance_id"])
	assert.NotContains(t, reloaded.Tags.Data(), "fleet_manager_id")
	assert.NotContains(t, reloaded.Tags.Data(), "runner_provider")
	assert.Equal(t, "linux", reloaded.OS)
	assert.Equal(t, "amd64", reloaded.Arch)
	assert.Equal(t, "worker-a", reloaded.Hostname)
	assert.Equal(t, "198.51.100.4", reloaded.IP)
	assert.NotContains(t, reloaded.Tags.Data(), "ip")
	assert.NotContains(t, reloaded.Tags.Data(), "hostname")
	require.NotNil(t, reloaded.RegisteredAt)

	authenticated, err := models.FindRunnerByAccessTokenHash(
		database.DB(t.Context()),
		crypto.HashToken(body.AccessToken),
	)
	require.NoError(t, err)
	assert.Equal(t, runner.ID, authenticated.ID)

	reloadedOther, err := models.FindRunnerRegistration(database.DB(t.Context()), otherRunner.ID)
	require.NoError(t, err)
	assert.Nil(t, reloadedOther.ConsumedAt)

	consumedGrant, err := models.FindRunnerRegistration(db, runner.ID)
	require.NoError(t, err)
	require.NotNil(t, consumedGrant.ConsumedAt)
	assert.Nil(t, consumedGrant.RevokedAt)
	connectionID := uuid.New()
	require.NoError(t, reloaded.OpenConnection(db, connectionID, time.Now()))

	for _, version := range []string{runner.RunnerVersion, "different-version"} {
		t.Run("replay with version "+version, func(t *testing.T) {
			retry := executeRegistrationRequest(t, server, token, version)
			assert.Equal(t, http.StatusUnauthorized, retry.Code, retry.Body.String())
			unchanged, err := models.FindRunnerByAccessTokenHash(db, crypto.HashToken(body.AccessToken))
			require.NoError(t, err)
			assert.Equal(t, runner.ID, unchanged.ID)
			assert.Equal(t, models.RunnerStateIdle, unchanged.State)
			assert.Equal(t, &connectionID, unchanged.CurrentConnectionID)
			assert.Nil(t, unchanged.TerminationReason)
			assert.Nil(t, unchanged.TerminatedAt)
			grantAfterRetry, err := models.FindRunnerRegistration(db, runner.ID)
			require.NoError(t, err)
			assert.Equal(t, consumedGrant, grantAfterRetry)
		})
	}
}

func TestRegisterRunnerRejectsVersionMismatchAndTerminatesRunner(t *testing.T) {
	resource := support.Setup(t)
	db := database.DB(t.Context())
	signer := jwt.NewSigner("registration-secret")
	runner, registration, fleet := createRegistrationFixture(t)
	task := &models.RunnerTask{
		ID:                uuid.New(),
		OrganizationID:    resource.Organization.ID,
		FleetID:           fleet.ID,
		Backend:           models.RunnerTaskBackendIntegrated,
		State:             models.RunnerTaskStateQueued,
		PayloadCiphertext: []byte("{}"),
		QueuedAt:          time.Now(),
	}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, task.Reserve(db, runner.ID))
	token, err := MintRegistrationToken(signer, runner, registration, fleet.Slug, &task.ID)
	require.NoError(t, err)
	server, err := NewServer(signer, &crypto.NoOpEncryptor{}, runnerlogs.StoreFS, nil)
	require.NoError(t, err)

	response := executeRegistrationRequest(t, server, token, "different-version")
	assert.Equal(t, http.StatusConflict, response.Code)

	reloaded, err := models.FindRunnerRegistration(db, runner.ID)
	require.NoError(t, err)
	assert.Nil(t, reloaded.ConsumedAt)
	assert.NotNil(t, reloaded.RevokedAt)
	reloadedRunner, err := models.FindRunner(db, runner.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerStateTerminated, reloadedRunner.State)
	reason := models.RunnerTerminationVersionMismatch
	assert.Equal(t, &reason, reloadedRunner.TerminationReason)
	assert.NotNil(t, reloadedRunner.TerminatedAt)

	var credentialCount int64
	require.NoError(t, db.Model(&models.RunnerCredential{}).Where("runner_id = ?", runner.ID).Count(&credentialCount).Error)
	assert.Zero(t, credentialCount)
	released, err := models.FindRunnerTask(db, task.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerTaskStateQueued, released.State)
	assert.Nil(t, released.RunnerID)
}

func TestRegisterRunnerRejectsRevokedGrantDespiteVersionMismatch(t *testing.T) {
	support.Setup(t)
	db := database.DB(t.Context())
	signer := jwt.NewSigner("registration-secret")
	runner, registration, fleet := createRegistrationFixture(t)
	token, err := MintRegistrationToken(signer, runner, registration, fleet.Slug, nil)
	require.NoError(t, err)
	revokedAt := time.Now().Truncate(time.Second)
	require.NoError(t, db.Model(registration).Update("revoked_at", revokedAt).Error)
	server, err := NewServer(signer, &crypto.NoOpEncryptor{}, runnerlogs.StoreFS, nil)
	require.NoError(t, err)

	response := executeRegistrationRequest(t, server, token, "different-version")
	assert.Equal(t, http.StatusUnauthorized, response.Code, response.Body.String())

	reloadedRunner, err := models.FindRunner(db, runner.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerStatePending, reloadedRunner.State)
	assert.Nil(t, reloadedRunner.TerminationReason)
	assert.Nil(t, reloadedRunner.TerminatedAt)
	reloadedGrant, err := models.FindRunnerRegistration(db, runner.ID)
	require.NoError(t, err)
	assert.Nil(t, reloadedGrant.ConsumedAt)
	require.NotNil(t, reloadedGrant.RevokedAt)
	assert.True(t, reloadedGrant.RevokedAt.Equal(revokedAt))
}

func TestRegisterRunnerRejectsInvalidTagsBeforeConsumingGrant(t *testing.T) {
	support.Setup(t)
	signer := jwt.NewSigner("registration-secret")
	runner, registration, fleet := createRegistrationFixture(t)
	token, err := MintRegistrationToken(signer, runner, registration, fleet.Slug, nil)
	require.NoError(t, err)
	server, err := NewServer(signer, &crypto.NoOpEncryptor{}, runnerlogs.StoreFS, nil)
	require.NoError(t, err)

	rejected := executeRegistrationRequest(t, server, token, runner.RunnerVersion,
		map[string]string{"": "invalid"})
	assert.Equal(t, http.StatusBadRequest, rejected.Code)
	rejected = executeRegistrationRequest(t, server, token, runner.RunnerVersion,
		map[string]string{"hostname": "from-label"})
	assert.Equal(t, http.StatusBadRequest, rejected.Code)
	rejected = executeRegistrationRequest(t, server, token, runner.RunnerVersion,
		map[string]string{"ip": "203.0.113.9"})
	assert.Equal(t, http.StatusBadRequest, rejected.Code)

	accepted := executeRegistrationRequest(t, server, token, runner.RunnerVersion,
		map[string]string{"ec2_instance_id": "i-123"})
	assert.Equal(t, http.StatusOK, accepted.Code)
}

func TestRegisterRunnerAcceptsLegacyRequestWithoutHostFields(t *testing.T) {
	support.Setup(t)
	signer := jwt.NewSigner("registration-secret")
	runner, registration, fleet := createRegistrationFixture(t)
	token, err := MintRegistrationToken(signer, runner, registration, fleet.Slug, nil)
	require.NoError(t, err)
	server, err := NewServer(signer, &crypto.NoOpEncryptor{}, runnerlogs.StoreFS, nil)
	require.NoError(t, err)

	response := executeRegistrationPayload(t, server, token, registerRunnerRequest{
		Version: runner.RunnerVersion,
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	reloaded, err := models.FindRunner(database.DB(t.Context()), runner.ID)
	require.NoError(t, err)
	assert.Empty(t, reloaded.OS)
	assert.Empty(t, reloaded.Arch)
	assert.Empty(t, reloaded.Hostname)
	assert.Equal(t, "192.0.2.1", reloaded.IP)
}

func executeRegistrationRequest(
	t *testing.T,
	server *Server,
	registrationToken string,
	version string,
	tags ...map[string]string,
) *httptest.ResponseRecorder {
	t.Helper()
	requestBody := registerRunnerRequest{Version: version, OS: "linux", Arch: "amd64", Hostname: "worker-a"}
	if len(tags) > 0 {
		requestBody.Tags = tags[0]
	}
	return executeRegistrationPayload(t, server, registrationToken, requestBody,
		"203.0.113.8, 198.51.100.4")
}

func executeRegistrationPayload(
	t *testing.T,
	server *Server,
	registrationToken string,
	requestBody registerRunnerRequest,
	forwardedFor ...string,
) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(requestBody)
	require.NoError(t, err)
	request := httptest.NewRequest(http.MethodPost, "/runner/v1/register", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+registrationToken)
	if len(forwardedFor) > 0 {
		request.Header.Set("X-Forwarded-For", forwardedFor[0])
	}
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}

func createRegistrationFixture(
	t *testing.T,
) (*models.Runner, *models.RunnerRegistration, *models.RunnerFleet) {
	t.Helper()
	db := database.DB(t.Context())
	now := time.Now().Truncate(time.Second)
	fleet := &models.RunnerFleet{
		ID:        uuid.New(),
		Slug:      "linux-amd64",
		ScopeType: models.RunnerFleetScopeInstallation,
		Enabled:   true,
		Spec: datatypes.NewJSONType(models.RunnerFleetSpec{
			OperatingSystem: "linux",
			Architecture:    "amd64",
		}),
		RunnerVersion: "0.1.0",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	require.NoError(t, fleet.Create(db))

	runner := &models.Runner{
		ID:            uuid.New(),
		FleetID:       fleet.ID,
		State:         models.RunnerStatePending,
		RunnerVersion: fleet.RunnerVersion,
		Ephemeral:     true,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	require.NoError(t, db.Create(runner).Error)

	registration := &models.RunnerRegistration{
		JTI:       uuid.New(),
		RunnerID:  runner.ID,
		ExpiresAt: now.Add(10 * time.Minute),
		CreatedAt: now,
	}
	require.NoError(t, db.Create(registration).Error)
	return runner, registration, fleet
}
