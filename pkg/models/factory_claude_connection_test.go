package models_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type claudeFixture struct {
	db           *gorm.DB
	organization uuid.UUID
	owner        uuid.UUID
	factory      uuid.UUID
}

func newClaudeFixture(t *testing.T) claudeFixture {
	t.Helper()
	require.NoError(t, database.TruncateTables())
	resource := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(resource.Organization.ID, features.FeatureClaudeCodeBYOS))
	db := database.DB(t.Context())
	f, err := models.CreateFactory(db, resource.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	return claudeFixture{db: db, organization: resource.Organization.ID, owner: resource.User, factory: f.ID}
}

func (f claudeFixture) connection(t *testing.T) *models.FactoryClaudeConnection {
	t.Helper()
	connection, err := models.FindOrCreateClaudeConnection(f.db, f.organization, f.owner, time.Now())
	require.NoError(t, err)
	return connection
}

// connect runs a full sign-in and returns the ready connection.
func (f claudeFixture) connect(t *testing.T) *models.FactoryClaudeConnection {
	t.Helper()
	connection := f.connection(t)
	taskID := uuid.New()
	now := time.Now()
	_, err := connection.BeginLogin(f.db, taskID, now)
	require.NoError(t, err)
	require.NoError(t, connection.RecordAuthorizeURL(f.db, taskID, connection.LoginGeneration, "https://claude.ai/oauth/authorize?x", "", now))
	require.NoError(t, connection.StoreToken(f.db, taskID, connection.LoginGeneration, []byte("token-ciphertext"), "", now))
	return connection
}

// ownedRun creates a factory run whose task the owner is assigned to.
func (f claudeFixture) ownedRun(t *testing.T, assignee uuid.UUID) uuid.UUID {
	t.Helper()
	canvas, _ := support.CreateCanvas(t, f.organization, f.owner, []models.CanvasNode{{NodeID: "trigger", Type: models.NodeTypeTrigger}}, nil)
	require.NoError(t, f.db.Model(canvas).Update("factory_id", f.factory).Error)
	run, err := models.CreateCanvasRunInTransaction(f.db, canvas.ID, "trigger", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	factory, err := models.FindFactory(f.db, f.organization, f.factory)
	require.NoError(t, err)
	_, err = factory.CreateWorkOrder(f.db, "Run Claude task", "", &f.owner, []uuid.UUID{assignee}, &run.ID)
	require.NoError(t, err)
	return run.ID
}

func reloadClaudeConnection(t *testing.T, db *gorm.DB, id uuid.UUID) *models.FactoryClaudeConnection {
	t.Helper()
	var connection models.FactoryClaudeConnection
	require.NoError(t, db.First(&connection, "id = ?", id).Error)
	return &connection
}

func TestClaudeSignInStoresATokenValidForOneYear(t *testing.T) {
	f := newClaudeFixture(t)
	connection := f.connection(t)
	taskID := uuid.New()
	now := time.Now()

	_, err := connection.BeginLogin(f.db, taskID, now)
	require.NoError(t, err)
	generation := connection.LoginGeneration
	require.ErrorIs(t, connection.SubmitCode(f.db, []byte("code"), now), models.ErrClaudeCodeNotExpected, "a code needs a sign-in link first")
	require.NoError(t, connection.RecordAuthorizeURL(f.db, taskID, generation, "https://claude.ai/oauth/authorize?x", "", now))

	code, err := connection.ConsumeCode(f.db, taskID, generation, now)
	require.NoError(t, err)
	assert.Nil(t, code, "no code before the member submits one")
	require.NoError(t, connection.SubmitCode(f.db, []byte("code-ciphertext"), now))
	assert.True(t, reloadClaudeConnection(t, f.db, connection.ID).CodeSubmitted())

	_, err = connection.ConsumeCode(f.db, uuid.New(), generation, now)
	require.ErrorIs(t, err, models.ErrClaudeConnectionStale, "another task cannot read the code")
	code, err = connection.ConsumeCode(f.db, taskID, generation, now)
	require.NoError(t, err)
	assert.Equal(t, []byte("code-ciphertext"), code)
	code, err = connection.ConsumeCode(f.db, taskID, generation, now)
	require.NoError(t, err)
	assert.Nil(t, code, "a code is returned once")

	require.ErrorIs(t, connection.StoreToken(f.db, taskID, generation-1, []byte("token"), "", now), models.ErrClaudeConnectionStale)
	require.NoError(t, connection.StoreToken(f.db, taskID, generation, []byte("token"), "", now))

	stored := reloadClaudeConnection(t, f.db, connection.ID)
	assert.Equal(t, models.ClaudeConnectionStatusReady, stored.Status)
	assert.Equal(t, []byte("token"), stored.TokenCiphertext)
	assert.Nil(t, stored.LoginTaskID)
	assert.Empty(t, stored.AuthorizeURL)
	require.NotNil(t, stored.ExpiresAt)
	assert.WithinDuration(t, now.Add(365*24*time.Hour), *stored.ExpiresAt, time.Second)
	assert.True(t, stored.HasUsableToken(now))
	assert.False(t, stored.HasUsableToken(now.Add(366*24*time.Hour)))
}

func TestClaudeReconnectKeepsThePreviousTokenUntilItFinishes(t *testing.T) {
	f := newClaudeFixture(t)
	connection := f.connect(t)
	_, err := connection.BeginLogin(f.db, uuid.New(), time.Now())
	require.NoError(t, err)
	assert.Equal(t, models.ClaudeConnectionStatusPending, connection.Status)
	assert.True(t, connection.HasUsableToken(time.Now()), "runs continue during a reconnect")

	taskID, err := connection.CancelLogin(f.db, time.Now())
	require.NoError(t, err)
	require.NotNil(t, taskID)
	assert.Equal(t, models.ClaudeConnectionStatusReady, reloadClaudeConnection(t, f.db, connection.ID).Status)
}

func TestClaudeSignInEndsWithAnErrorWhenItsTaskStops(t *testing.T) {
	f := newClaudeFixture(t)
	connection := f.connection(t)
	now := time.Now()
	_, err := connection.BeginLogin(f.db, uuid.New(), now)
	require.NoError(t, err)

	require.NoError(t, connection.ReconcileLogin(f.db, false, now))
	assert.Equal(t, models.ClaudeConnectionStatusPending, connection.Status, "a running task keeps the sign-in")
	require.NoError(t, connection.ReconcileLogin(f.db, true, now))

	stored := reloadClaudeConnection(t, f.db, connection.ID)
	assert.Equal(t, models.ClaudeConnectionStatusDisconnected, stored.Status)
	assert.NotEmpty(t, stored.LoginError)

	_, err = stored.BeginLogin(f.db, uuid.New(), now)
	require.NoError(t, err)
	require.NoError(t, stored.ReconcileLogin(f.db, false, now.Add(models.ClaudeLoginTimeout+time.Minute)))
	assert.Contains(t, reloadClaudeConnection(t, f.db, connection.ID).LoginError, "timed out")
}

func TestClaudeRejectedCodeKeepsTheSignInWithANewLink(t *testing.T) {
	f := newClaudeFixture(t)
	connection := f.connection(t)
	taskID := uuid.New()
	now := time.Now()
	_, err := connection.BeginLogin(f.db, taskID, now)
	require.NoError(t, err)
	generation := connection.LoginGeneration
	require.NoError(t, connection.RecordAuthorizeURL(f.db, taskID, generation, "https://claude.ai/oauth/authorize?a", "", now))
	require.NoError(t, connection.SubmitCode(f.db, []byte("wrong"), now))
	_, err = connection.BeginLogin(f.db, uuid.New(), now)
	require.ErrorIs(t, err, models.ErrClaudeConnectionBusy, "a submitted code is being verified")

	require.NoError(t, connection.RecordAuthorizeURL(f.db, taskID, generation, "https://claude.ai/oauth/authorize?b", "Claude did not accept the code.", now))
	stored := reloadClaudeConnection(t, f.db, connection.ID)
	assert.Equal(t, models.ClaudeConnectionStatusPending, stored.Status)
	assert.Equal(t, "https://claude.ai/oauth/authorize?b", stored.AuthorizeURL)
	assert.Equal(t, "Claude did not accept the code.", stored.LoginError)
	assert.False(t, stored.CodeSubmitted())

	require.NoError(t, connection.RecordLoginError(f.db, taskID, generation, "Claude sign-in failed.", now))
	stored = reloadClaudeConnection(t, f.db, connection.ID)
	assert.Equal(t, models.ClaudeConnectionStatusDisconnected, stored.Status)
	assert.Equal(t, "Claude sign-in failed.", stored.LoginError)
	require.ErrorIs(t, stored.RecordAuthorizeURL(f.db, taskID, generation, "https://claude.ai/oauth/authorize?c", "", now), models.ErrClaudeConnectionStale)
}

func TestClaudeStartReplacesASignInThatWaitsForACode(t *testing.T) {
	f := newClaudeFixture(t)
	connection := f.connection(t)
	first := uuid.New()
	_, err := connection.BeginLogin(f.db, first, time.Now())
	require.NoError(t, err)
	previous, err := connection.BeginLogin(f.db, uuid.New(), time.Now())
	require.NoError(t, err)
	require.NotNil(t, previous)
	assert.Equal(t, first, *previous)
	assert.Equal(t, int64(2), connection.LoginGeneration)
	assert.Equal(t, models.ClaudeConnectionStatusDisconnected, connection.ResumeStatus)
}

func TestClaudeDisconnectRemovesTheToken(t *testing.T) {
	f := newClaudeFixture(t)
	connection := f.connect(t)
	_, err := connection.Disconnect(f.db, time.Now())
	require.NoError(t, err)
	stored := reloadClaudeConnection(t, f.db, connection.ID)
	assert.Equal(t, models.ClaudeConnectionStatusDisconnected, stored.Status)
	assert.Nil(t, stored.TokenCiphertext)
	assert.Nil(t, stored.ExpiresAt)
	reconnected := f.connect(t)
	assert.Greater(t, reconnected.CredentialVersion, connection.CredentialVersion)
	marked, err := models.MarkClaudeConnectionReconnectRequired(f.db, connection.ID, 1, time.Now())
	require.NoError(t, err)
	assert.False(t, marked, "a stale failure cannot invalidate a new sign-in")
}

func TestClaudeRejectedTokenRequiresReconnectOnlyForItsVersion(t *testing.T) {
	f := newClaudeFixture(t)
	connection := f.connect(t)
	marked, err := models.MarkClaudeConnectionReconnectRequired(f.db, connection.ID, connection.CredentialVersion+1, time.Now())
	require.NoError(t, err)
	assert.False(t, marked, "a newer token is not changed")
	marked, err = models.MarkClaudeConnectionReconnectRequired(f.db, connection.ID, connection.CredentialVersion, time.Now())
	require.NoError(t, err)
	assert.True(t, marked)
	assert.Equal(t, models.ClaudeConnectionStatusReconnectRequired, reloadClaudeConnection(t, f.db, connection.ID).Status)
}

func TestClaudeRunUsesTheTaskOwnersConnection(t *testing.T) {
	f := newClaudeFixture(t)
	connection := f.connect(t)
	runID := f.ownedRun(t, f.owner)

	resolved, err := models.ClaudeSubscriptionOwnerConnection(f.db, f.organization, f.factory, runID, time.Now())
	require.NoError(t, err)
	assert.Equal(t, connection.ID, resolved.ID)

	_, err = models.ClaudeSubscriptionOwnerConnection(f.db, f.organization, f.factory, runID, time.Now().Add(366*24*time.Hour))
	require.ErrorIs(t, err, models.ErrClaudeConnectionNotReady, "an expired token cannot fund a run")
	assert.True(t, models.IsPermanentSubscriptionAdmissionError(err))

	require.NoError(t, f.db.Model(connection).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	_, err = models.ClaudeSubscriptionOwnerConnection(f.db, f.organization, f.factory, runID, time.Now())
	require.ErrorIs(t, err, models.ErrClaudeSubscriptionOwner)
}

func TestClaudeRunRejectsAnOwnerWithoutAClaudeConnection(t *testing.T) {
	f := newClaudeFixture(t)
	f.connect(t)
	other := &models.User{ID: uuid.New(), OrganizationID: f.organization, Type: models.UserTypeHuman, Name: "Grace"}
	require.NoError(t, f.db.Create(other).Error)
	runID := f.ownedRun(t, other.ID)

	_, err := models.ClaudeSubscriptionOwnerConnection(f.db, f.organization, f.factory, runID, time.Now())
	require.ErrorIs(t, err, models.ErrClaudeSubscriptionOwner, "another member's connection never funds the run")

	canvas, _ := support.CreateCanvas(t, f.organization, f.owner, []models.CanvasNode{{NodeID: "trigger", Type: models.NodeTypeTrigger}}, nil)
	require.NoError(t, f.db.Model(canvas).Update("factory_id", f.factory).Error)
	unrelated, err := models.CreateCanvasRunInTransaction(f.db, canvas.ID, "trigger", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	_, err = models.ClaudeSubscriptionOwnerConnection(f.db, f.organization, f.factory, unrelated.ID, time.Now())
	require.ErrorIs(t, err, models.ErrSubscriptionTaskAssociation)
}

func TestClaudeEligibilityDoesNotChangeCodexEligibility(t *testing.T) {
	f := newClaudeFixture(t)
	f.connect(t)
	claude, err := models.SubscriptionOwnerEligibleFor(f.db, models.SubscriptionProviderClaude, f.organization, f.factory, f.owner)
	require.NoError(t, err)
	assert.True(t, claude)
	codex, err := models.SubscriptionOwnerEligibleFor(f.db, models.SubscriptionProviderCodex, f.organization, f.factory, f.owner)
	require.NoError(t, err)
	assert.False(t, codex)
}

func TestClaudeAdmissionOnlyRequiresLeaseForPromptSteps(t *testing.T) {
	f := newClaudeFixture(t)
	f.connect(t)
	task := &models.RunnerTask{ID: uuid.New(), OrganizationID: f.organization}
	support.CreateSubscriptionOwnedRunInWorkspace(t, f.db, f.organization, f.owner, f.factory, task.ID)
	execution, err := task.FindExecution(f.db)
	require.NoError(t, err)
	metadata := datatypes.NewJSONType(map[string]any{models.CanvasNodeExecutionFrozenComponentKey: "runnerClaudeCode"})
	steps := []any{
		map[string]any{"name": "Bash", "type": "bash", "command": "true"},
		map[string]any{"name": "JavaScript", "type": "javascript", "command": "console.log('ready')"},
	}
	configuration := map[string]any{
		"machineType": "e1-large-amd64",
		"credentials": map[string]any{"source": "subscription"},
		"steps":       steps,
	}
	require.NoError(t, f.db.Model(execution).Updates(map[string]any{
		"configuration": datatypes.NewJSONType(configuration), "metadata": metadata,
	}).Error)
	require.NoError(t, task.RequireSubscriptionLeaseAdmission(f.db))

	// An omitted step type defaults to a prompt.
	configuration["steps"] = append(steps, map[string]any{"name": "Prompt", "prompt": "Summarize the result"})
	require.NoError(t, f.db.Model(execution).Update("configuration", datatypes.NewJSONType(configuration)).Error)
	require.ErrorIs(t, task.RequireSubscriptionLeaseAdmission(f.db), models.ErrClaudeConnectionStale)
}

func TestClaudeRollbackStopsAdmissionAndPreservesDisconnect(t *testing.T) {
	f := newClaudeFixture(t)
	connection := f.connect(t)
	now := time.Now()
	runID := f.ownedRun(t, f.owner)
	taskID := uuid.New()
	_, err := connection.BeginLogin(f.db, taskID, now)
	require.NoError(t, err)
	require.NoError(t, models.DisableExperimentalFeature(f.organization, features.FeatureClaudeCodeBYOS))

	_, err = models.FindOrCreateClaudeConnection(f.db, f.organization, f.owner, now)
	require.ErrorIs(t, err, models.ErrClaudeCodeBYOSDisabled)
	_, err = models.ReserveClaudeRunLease(f.db, f.organization, f.factory, runID, uuid.New(), "", now)
	require.ErrorIs(t, err, models.ErrClaudeCodeBYOSDisabled)
	queuedLogin := &models.RunnerTask{ID: taskID, OrganizationID: f.organization}
	require.ErrorIs(t, queuedLogin.RequireSubscriptionLeaseAdmission(f.db), models.ErrClaudeCodeBYOSDisabled)
	eligible, err := models.HasReadyClaudeConnection(f.db, f.organization, f.owner, now)
	require.NoError(t, err)
	assert.False(t, eligible)

	previous, err := connection.CancelLogin(f.db, now)
	require.NoError(t, err)
	require.Equal(t, &taskID, previous)
	_, err = connection.Disconnect(f.db, now)
	require.NoError(t, err)
	assert.Empty(t, reloadClaudeConnection(t, f.db, connection.ID).TokenCiphertext)
}

func TestClaudeCanvasCanSwitchToAnAPIKeyAfterRollback(t *testing.T) {
	f := newClaudeFixture(t)
	canvas, _ := support.CreateCanvas(t, f.organization, f.owner, nil, nil)
	node := models.Node{ID: "agent", Ref: models.NodeRef{Component: &models.ComponentRef{Name: "runnerClaudeCode"}}}
	publish := func(source string) error {
		node.Configuration = map[string]any{"credentials": map[string]any{"source": source}}
		nodes := []models.Node{node}
		return f.db.Transaction(func(tx *gorm.DB) error {
			version, err := models.CreateCommitVersionWithSpecInTransaction(tx, canvas.ID, f.owner, "Change agent", nodes, nil)
			if err != nil {
				return err
			}
			return models.PromoteToLiveInTransaction(tx, version, nodes, nil)
		})
	}
	require.NoError(t, publish("subscription"))
	require.NoError(t, models.DisableExperimentalFeature(f.organization, features.FeatureClaudeCodeBYOS))
	node.Name = "Review agent"
	require.NoError(t, publish("subscription"))
	require.NoError(t, publish("integration"))
	require.ErrorIs(t, publish("subscription"), models.ErrClaudeCodeBYOSDisabled)
	live, err := models.FindLiveCanvasVersionInTransaction(f.db, canvas.ID)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"source": "integration"}, live.Nodes[0].Configuration["credentials"])
}

func TestMemberRemovalRevokesClaudeAndCancelsItsQueuedTask(t *testing.T) {
	f := newClaudeFixture(t)
	connection := f.connect(t)
	fleet := models.DefaultInstallationRunnerFleets(models.DefaultRunnerVersion)[0]
	require.NoError(t, fleet.Create(f.db))
	now := time.Now()
	task := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: f.organization, FleetID: fleet.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateQueued,
		PayloadCiphertext: []byte("encrypted"), QueuedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, f.db.Create(task).Error)
	runID := support.CreateSubscriptionOwnedRunInWorkspace(t, f.db, f.organization, f.owner, f.factory, task.ID)
	_, err := models.ReserveClaudeRunLease(f.db, f.organization, f.factory, runID, task.ID, "sonnet", now)
	require.NoError(t, err)
	var user models.User
	require.NoError(t, f.db.First(&user, "id = ?", f.owner).Error)
	require.NoError(t, user.SoftDelete(f.db, time.Now(), ""))
	revoked := reloadClaudeConnection(t, f.db, connection.ID)
	require.Empty(t, revoked.TokenCiphertext)
	require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error { _, err := revoked.CleanupRevocation(tx, time.Now()); return err }))
	stopped, err := models.FindRunnerTask(f.db, task.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerTaskStateCanceled, stopped.State)
	var count int64
	require.NoError(t, f.db.Model(&models.FactoryClaudeConnection{}).Where("id = ?", connection.ID).Count(&count).Error)
	assert.Zero(t, count)
}

func TestClaudeCredentialsParticipateInKeyMigration(t *testing.T) {
	f := newClaudeFixture(t)
	connection := f.connect(t)
	_, err := connection.BeginLogin(f.db, uuid.New(), time.Now())
	require.NoError(t, err)
	require.NoError(t, f.db.Model(connection).Updates(map[string]any{"authorize_url": "https://claude.ai/oauth/authorize?x", "code_ciphertext": []byte("code")}).Error)
	for name, value := range map[string][]byte{
		"factory_claude_connections.token_ciphertext": []byte("token-ciphertext"),
		"factory_claude_connections.code_ciphertext":  []byte("code"),
	} {
		t.Run(name, func(t *testing.T) {
			var location *models.EncryptedStorageLocation
			for _, candidate := range models.ApplicationEncryptedStorage() {
				if candidate.Name == name {
					location = &candidate
					break
				}
			}
			require.NotNil(t, location)
			rows, err := location.ReadPage(f.db, "", 1)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, connection.ID.String(), rows[0].AssociatedData)
			assert.Equal(t, value, rows[0].Value)
			replaced, err := location.Replace(f.db, rows[0], []byte("rotated"))
			require.NoError(t, err)
			assert.True(t, replaced)
		})
	}
}
