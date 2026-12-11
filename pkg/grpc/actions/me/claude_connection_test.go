package me

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

func claudeTestSetup(t *testing.T) *support.ResourceRegistry {
	t.Helper()
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	db := database.DB(t.Context())
	fleet := models.DefaultInstallationRunnerFleets(models.DefaultRunnerVersion)[0]
	require.NoError(t, fleet.Create(db))
	t.Setenv("JWT_SECRET", "claude-connection-test")
	t.Setenv("RUNNER_API_BASE_URL", "https://superplane.example")
	return r
}

func memberContext(organizationID, userID uuid.UUID) context.Context {
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs(
		"x-organization-id", organizationID.String(),
		"x-user-id", userID.String(),
	))
}

func TestSelfHostedMemberCanStartClaudeSignInWithoutOrganizationOptIn(t *testing.T) {
	r := claudeTestSetup(t)
	t.Setenv("SUPERPLANE_SELF_HOSTED", "")
	t.Setenv("SUPERPLANE_INSTALLATION_TYPE", "single-host")
	t.Cleanup(features.WithRegistryForTest(features.All()))
	features.ConfigureForInstallation()
	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	db := database.DB(t.Context())

	response, err := StartClaudeConnection(meContext(r), r.Encryptor, false)
	require.NoError(t, err)
	assert.Equal(t, models.ClaudeConnectionStatusPending, response.Connection.Status)
	require.NotEmpty(t, response.Connection.ActiveTaskId)

	task, err := models.FindRunnerTask(db, uuid.MustParse(response.Connection.ActiveTaskId))
	require.NoError(t, err)
	assert.Equal(t, r.Organization.ID, task.OrganizationID)
	assert.False(t, task.IsTerminal())

	described, err := DescribeClaudeConnection(meContext(r), r.Encryptor)
	require.NoError(t, err)
	assert.Equal(t, models.ClaudeConnectionStatusPending, described.Connection.Status)
	assert.True(t, described.Connection.Eligible)
}

func TestRefreshClaudeCatalogKeepsTheConnectionReadyAndRecoversFromFailure(t *testing.T) {
	r := claudeTestSetup(t)
	ctx, db := meContext(r), database.DB(t.Context())
	_, err := StartClaudeConnection(ctx, r.Encryptor, true)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	c, err := models.FindOrCreateClaudeConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	taskID := uuid.New()
	_, err = c.BeginLogin(db, taskID, time.Now())
	require.NoError(t, err)
	require.NoError(t, c.StoreToken(db, taskID, c.LoginGeneration, []byte("ciphertext"), "", time.Now()))
	require.NoError(t, c.FinishCatalog(db, []models.ClaudeModel{{ID: "sonnet", DisplayName: "Sonnet"}}, time.Now()))
	first, err := StartClaudeConnection(ctx, r.Encryptor, true)
	require.NoError(t, err)
	require.Equal(t, models.ClaudeConnectionStatusReady, first.Connection.Status)
	require.NotEmpty(t, first.Connection.ActiveTaskId)
	again, err := StartClaudeConnection(ctx, r.Encryptor, true)
	require.NoError(t, err)
	require.Equal(t, first.Connection.ActiveTaskId, again.Connection.ActiveTaskId)
	require.NoError(t, db.Model(&models.RunnerTask{}).Where("id = ?", first.Connection.ActiveTaskId).Update("state", models.RunnerTaskStateFailed).Error)
	after, err := DescribeClaudeConnection(ctx, r.Encryptor)
	require.NoError(t, err)
	require.Empty(t, after.Connection.ActiveTaskId)
	require.Contains(t, after.Connection.Error, "Reconnect Claude")
	require.Equal(t, []string{"sonnet"}, after.Connection.AvailableModels)

	legacyMessage := "Claude Code could not load the available models. Refresh models to try again."
	require.NoError(t, db.Model(c).Update("login_error", legacyMessage).Error)
	after, err = DescribeClaudeConnection(ctx, r.Encryptor)
	require.NoError(t, err)
	require.Contains(t, after.Connection.Error, "Reconnect Claude")
}

func TestClaudeConnectionIsPersonalToTheMember(t *testing.T) {
	r := claudeTestSetup(t)
	db := database.DB(t.Context())
	other := &models.User{ID: uuid.New(), OrganizationID: r.Organization.ID, Type: models.UserTypeHuman, Name: "Grace"}
	require.NoError(t, db.Create(other).Error)

	_, err := StartClaudeConnection(meContext(r), r.Encryptor, false)
	require.NoError(t, err)
	connection, err := models.FindClaudeConnection(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Update("authorize_url", "https://claude.ai/oauth/authorize?x").Error)

	otherCtx := memberContext(r.Organization.ID, other.ID)
	described, err := DescribeClaudeConnection(otherCtx, r.Encryptor)
	require.NoError(t, err)
	assert.Equal(t, models.ClaudeConnectionStatusDisconnected, described.Connection.Status, "a member never sees another member's sign-in")
	assert.Empty(t, described.Connection.AuthorizeUrl)

	_, err = SubmitClaudeConnectionCode(otherCtx, r.Encryptor, "code-from-claude")
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err), "a member cannot answer another member's sign-in")
	_, err = DisconnectClaudeConnection(otherCtx, r.Encryptor)
	require.NoError(t, err)
	assert.Equal(t, models.ClaudeConnectionStatusPending, reloadClaude(t, connection.ID).Status)

	outsider := memberContext(uuid.New(), r.User)
	_, err = StartClaudeConnection(outsider, r.Encryptor, false)
	require.Error(t, err)
}

func TestSubmitClaudeConnectionCodeStoresItEncrypted(t *testing.T) {
	r := claudeTestSetup(t)
	db := database.DB(t.Context())
	_, err := StartClaudeConnection(meContext(r), r.Encryptor, false)
	require.NoError(t, err)

	_, err = SubmitClaudeConnectionCode(meContext(r), r.Encryptor, "code-before-link")
	assert.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err), "the code needs a sign-in link first")

	connection, err := models.FindClaudeConnection(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Update("authorize_url", "https://claude.ai/oauth/authorize?x").Error)

	_, err = SubmitClaudeConnectionCode(meContext(r), r.Encryptor, "  ")
	assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	_, err = SubmitClaudeConnectionCode(meContext(r), r.Encryptor, "code\r\nrm -rf")
	assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err), "a code cannot inject terminal input")

	response, err := SubmitClaudeConnectionCode(meContext(r), r.Encryptor, " code-from-claude#state ")
	require.NoError(t, err)
	assert.True(t, response.Connection.CodeSubmitted)

	stored := reloadClaude(t, connection.ID)
	require.NotEmpty(t, stored.CodeCiphertext)
	plain, err := r.Encryptor.Decrypt(context.Background(), stored.CodeCiphertext, []byte(connection.ID.String()))
	require.NoError(t, err)
	assert.Equal(t, "code-from-claude#state", string(plain))
}

func TestCancelClaudeConnectionStopsTheSignInTask(t *testing.T) {
	r := claudeTestSetup(t)
	db := database.DB(t.Context())
	started, err := StartClaudeConnection(meContext(r), r.Encryptor, false)
	require.NoError(t, err)

	response, err := CancelClaudeConnection(meContext(r), r.Encryptor)
	require.NoError(t, err)
	assert.Equal(t, models.ClaudeConnectionStatusDisconnected, response.Connection.Status)
	task, err := models.FindRunnerTask(db, uuid.MustParse(started.Connection.ActiveTaskId))
	require.NoError(t, err)
	assert.True(t, task.CancelRequestedAt != nil || task.IsTerminal(), "the sign-in runner must stop")
}

func TestDescribeClaudeConnectionEndsASignInWhoseTaskStopped(t *testing.T) {
	r := claudeTestSetup(t)
	db := database.DB(t.Context())
	started, err := StartClaudeConnection(meContext(r), r.Encryptor, false)
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.RunnerTask{}).Where("id = ?", started.Connection.ActiveTaskId).
		Updates(map[string]any{"state": models.RunnerTaskStateFailed, "finished_at": time.Now()}).Error)

	described, err := DescribeClaudeConnection(meContext(r), r.Encryptor)
	require.NoError(t, err)
	assert.Equal(t, models.ClaudeConnectionStatusDisconnected, described.Connection.Status)
	assert.NotEmpty(t, described.Connection.Error)
	assert.Empty(t, described.Connection.ActiveTaskId)
}

func TestDescribeAndDisconnectAReadyClaudeConnection(t *testing.T) {
	r := claudeTestSetup(t)
	db := database.DB(t.Context())
	connection, err := models.FindOrCreateClaudeConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	taskID := uuid.New()
	_, err = connection.BeginLogin(db, taskID, time.Now())
	require.NoError(t, err)
	require.NoError(t, connection.StoreToken(db, taskID, connection.LoginGeneration, []byte("sealed-token"), "", time.Now()))

	described, err := DescribeClaudeConnection(meContext(r), r.Encryptor)
	require.NoError(t, err)
	assert.Equal(t, models.ClaudeConnectionStatusReady, described.Connection.Status)
	require.NotNil(t, described.Connection.ExpiresAt)
	assert.WithinDuration(t, time.Now().Add(365*24*time.Hour), described.Connection.ExpiresAt.AsTime(), time.Minute)
	assert.NotContains(t, described.String(), "sealed-token")

	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	response, err := DisconnectClaudeConnection(meContext(r), r.Encryptor)
	require.NoError(t, err)
	assert.Equal(t, models.ClaudeConnectionStatusDisconnected, response.Connection.Status)
	assert.False(t, response.Connection.Eligible)
	assert.Nil(t, reloadClaude(t, connection.ID).TokenCiphertext)
}

func TestClaudeDisconnectWhileRevocationDrains(t *testing.T) {
	r := claudeTestSetup(t)
	readyClaudeConnection(t, r)
	require.NoError(t, r.UserModel.RevokeClaudeConnections(database.DB(t.Context()), time.Now()))

	_, err := DisconnectClaudeConnection(meContext(r), r.Encryptor)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
}

func TestStartClaudeConnectionRequiresFactories(t *testing.T) {
	r := claudeTestSetup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	_, err := StartClaudeConnection(meContext(r), r.Encryptor, false)
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	var tasks int64
	require.NoError(t, db.Model(&models.RunnerTask{}).Where("organization_id = ?", r.Organization.ID).Count(&tasks).Error)
	assert.Zero(t, tasks)

	described, err := DescribeClaudeConnection(meContext(r), r.Encryptor)
	require.NoError(t, err)
	assert.False(t, described.Connection.Eligible)
}

func reloadClaude(t *testing.T, id uuid.UUID) *models.FactoryClaudeConnection {
	t.Helper()
	var connection models.FactoryClaudeConnection
	require.NoError(t, database.DB(t.Context()).First(&connection, "id = ?", id).Error)
	return &connection
}

func readyClaudeConnection(t *testing.T, r *support.ResourceRegistry) *models.FactoryClaudeConnection {
	t.Helper()
	db := database.DB(t.Context())
	connection, err := models.FindOrCreateClaudeConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	taskID := uuid.New()
	_, err = connection.BeginLogin(db, taskID, time.Now())
	require.NoError(t, err)
	require.NoError(t, connection.StoreToken(db, taskID, connection.LoginGeneration, []byte("sk-ant-oat01-test"), "", time.Now()))
	return connection
}

func TestDescribeClaudeConnectionShowsUsageAndModels(t *testing.T) {
	r := claudeTestSetup(t)
	connection := readyClaudeConnection(t, r)
	require.NoError(t, connection.RecordUsage(database.DB(t.Context()),
		[]models.ClaudeUsageWindow{{ID: models.ClaudeUsageWindowFiveHour, UsedPercent: 30}, {ID: models.ClaudeUsageWindowSevenDay, UsedPercent: 60}},
		[]models.ClaudeModel{{ID: "claude-haiku-4-5"}}, time.Now().Add(-time.Hour)))

	described, err := DescribeClaudeConnection(meContext(r), r.Encryptor)
	require.NoError(t, err)

	require.Len(t, described.Connection.Usage, 2)
	assert.Equal(t, "five_hour", described.Connection.Usage[0].Id)
	assert.InDelta(t, 30, described.Connection.Usage[0].UsedPercent, 0.001)
	assert.InDelta(t, 60, described.Connection.Usage[1].UsedPercent, 0.001)
	assert.NotNil(t, described.Connection.UsageObservedAt)
	assert.Equal(t, []string{"claude-haiku-4-5"}, described.Connection.AvailableModels)
	assert.NotContains(t, described.String(), "sk-ant-oat01-test")
	stored := reloadClaude(t, connection.ID)
	require.NotNil(t, stored.UsageObservedAt)
	assert.Len(t, stored.UsageWindows, 2)
}

func TestClaudeConnectionFeatureRevocationAllowsCleanup(t *testing.T) {
	r := claudeTestSetup(t)
	t.Setenv("SUPERPLANE_SELF_HOSTED", "")
	t.Setenv("SUPERPLANE_INSTALLATION_TYPE", "kubernetes")
	t.Cleanup(features.WithRegistryForTest(features.All()))
	features.ConfigureForInstallation()
	ctx := meContext(r)
	_, err := StartClaudeConnection(ctx, r.Encryptor, false)
	require.NoError(t, err)
	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))

	view, err := DescribeClaudeConnection(ctx, r.Encryptor)
	require.NoError(t, err)
	require.False(t, view.Connection.Eligible)
	require.Empty(t, view.Connection.AuthorizeUrl)
	_, err = StartClaudeConnection(ctx, r.Encryptor, false)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	_, err = SubmitClaudeConnectionCode(ctx, r.Encryptor, "sample-auth-code")
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	cancelled, err := CancelClaudeConnection(ctx, r.Encryptor)
	require.NoError(t, err)
	require.Empty(t, cancelled.Connection.ActiveTaskId)
	disconnected, err := DisconnectClaudeConnection(ctx, r.Encryptor)
	require.NoError(t, err)
	require.Equal(t, models.ClaudeConnectionStatusDisconnected, disconnected.Connection.Status)
}
