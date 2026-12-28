package factories

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"gorm.io/datatypes"
)

func TestListModelSourcesSeparatesConnectionsFromWorkspaceCreation(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	deps := onboardingDeps(r)
	support.AssignOpenSystemTrial(t, org)
	upsertHostedOnboardingProvider(t, db)
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureCursor))
	connectCursorForTest(t, db, org, r.User, cursor.Model{ID: "grok", Default: true})
	other := support.CreateUser(t, r, org)
	connectClaudeForTest(t, db, org, other.ID)
	connection, err := models.CreateCodexConnection(db, org, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1,
		"bundle_ciphertext": []byte("private-codex-bundle"), "account_label": "private-codex-account",
	}).Error)
	require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "subscription-model"}}, time.Now()))

	response, err := ListModelSources(ctx, deps, org.String())
	require.NoError(t, err)
	require.Equal(t, "hosted", response.GetDefaultSource())
	for _, want := range []struct{ id, connection, creation, reason string }{
		{"hosted", "not_applicable", "eligible", ""},
		{"subscription", "connected", "ineligible", "hosted default"},
		{"cursor-subscription", "connected", "ineligible", "hosted default"},
		{"claude-subscription", "disconnected", "ineligible", "hosted default"},
	} {
		t.Run(want.id, func(t *testing.T) {
			source := findDiscoveredModelSource(t, response, want.id)
			require.Equal(t, want.connection, source.GetConnectionStatus())
			require.Equal(t, want.creation, source.GetWorkspaceCreation())
			if want.reason != "" {
				require.Contains(t, source.GetReason(), want.reason)
			}
		})
	}
	payload, err := protojson.Marshal(response)
	require.NoError(t, err)
	require.NotContains(t, string(payload), "private-codex-account")
	require.NotContains(t, string(payload), other.ID.String())
	require.NotContains(t, string(payload), connection.ID.String())

	scoped := metadata.NewIncomingContext(ctx, metadata.Pairs("x-user-id", r.User.String(), authentication.TokenScopesMetadataKey, `["factories:read"]`))
	response, err = ListModelSources(scoped, deps, org.String())
	require.NoError(t, err)
	require.Empty(t, response.GetDefaultSource())
	for _, source := range response.GetSources() {
		if source.GetId() == "subscription" || source.GetId() == "cursor-subscription" {
			require.Equal(t, "unknown", source.GetConnectionStatus())
		}
		if source.GetId() == "hosted" {
			require.Equal(t, "ineligible", source.GetWorkspaceCreation())
		}
	}

	support.SetHostedDefaultModel(t, "")
	response, err = ListModelSources(ctx, deps, org.String())
	require.NoError(t, err)
	grok := findDiscoveredModelSource(t, response, "cursor-subscription")
	require.Equal(t, "connected", grok.GetConnectionStatus())
	require.Equal(t, "ineligible", grok.GetWorkspaceCreation())
	require.Contains(t, grok.GetReason(), "Select the Grok Build subscription")
	require.Contains(t, grok.GetReason(), "uses your connection")
}

func TestListModelSourcesRequiresIntegrationReadForProviderStatus(t *testing.T) {
	r := support.Setup(t)
	org := r.Organization.ID
	ctx := onboardingContext(r)
	support.AssignOpenSystemTrial(t, org)
	upsertHostedOnboardingProvider(t, database.DB(ctx))
	createReadyOnboardingIntegration(t, org, "openai")
	operator := support.CreateUser(t, r, org)

	for _, tc := range []struct {
		name, memberID, scopes, connection string
		providerEnabled                    bool
	}{
		{"operator", operator.ID.String(), "", "unknown", false},
		{"admin", r.User.String(), "", "connected", false},
		{"admin with discovery scope", r.User.String(), `["factories:read"]`, "unknown", false},
		{"admin with integration scope", r.User.String(), `["factories:read","integrations:read"]`, "connected", false},
		{"enabled provider without integration scope", r.User.String(), `["factories:read"]`, "unknown", true},
		{"enabled provider with integration scope", r.User.String(), `["factories:read","integrations:read"]`, "connected", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.providerEnabled {
				support.SetHostedDefaultModel(t, "")
			}
			md := metadata.Pairs("x-user-id", tc.memberID)
			if tc.scopes != "" {
				md.Set(authentication.TokenScopesMetadataKey, tc.scopes)
			}
			response, err := ListModelSources(metadata.NewIncomingContext(t.Context(), md), onboardingDeps(r), org.String())
			require.NoError(t, err)
			provider := findDiscoveredModelSource(t, response, "openai")
			require.Equal(t, tc.connection, provider.GetConnectionStatus())
			require.Equal(t, "ineligible", provider.GetWorkspaceCreation())
			if !tc.providerEnabled {
				require.Contains(t, provider.GetReason(), "not enabled")
			}
		})
	}
}

func TestListModelSourcesReportsModelPolicyBeforeMissingProviderKey(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	org := r.Organization.ID
	support.AssignOpenSystemTrial(t, org)
	support.SetHostedDefaultModel(t, "")
	_, err := models.UpsertOrganizationBYOKModelAllowlist(database.DB(ctx), org, models.UsageProviderOpenAI, []string{})
	require.NoError(t, err)

	response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
	require.NoError(t, err)
	openAI := findDiscoveredModelSource(t, response, "openai")
	require.Equal(t, "disconnected", openAI.GetConnectionStatus())
	require.Equal(t, "ineligible", openAI.GetWorkspaceCreation())
	require.Contains(t, openAI.GetReason(), "Ask an administrator to allow a model")
	require.Equal(t, "Connect a provider key.", findDiscoveredModelSource(t, response, "anthropic").GetReason())
}

func TestListModelSourcesReportsBillingOutcomesWithoutHidingConnections(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	upsertHostedOnboardingProvider(t, db)
	connectClaudeForTest(t, db, org, r.User)
	plan := billingmodels.BillingPlan{
		Key: "discovery_" + uuid.NewString()[:8], Name: "Card required", Category: "paid",
		Visibility: "private", CreditFrequency: "none", CreditExpiration: "never",
	}
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	_, err := billingmodels.SetAdminOrganizationPlan(db, org, plan.Key, nil)
	require.NoError(t, err)
	plan.RequirePaymentMethod = true
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	t.Setenv("POLAR_ACCESS_TOKEN", "test")

	for _, tc := range []struct {
		name, creation, reason string
		status                 int
	}{
		{"payment provider unavailable", "unknown", "could not verify billing", http.StatusServiceUnavailable},
		{"payment method missing", "ineligible", "Add a payment method", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"items":[],"pagination":{"max_page":1}}`))
			}))
			t.Cleanup(server.Close)
			t.Setenv("POLAR_API_BASE_URL", server.URL)

			response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
			require.NoError(t, err)
			require.Empty(t, response.GetDefaultSource())
			hosted := findDiscoveredModelSource(t, response, "hosted")
			require.Equal(t, tc.creation, hosted.GetWorkspaceCreation())
			require.Contains(t, hosted.GetReason(), tc.reason)
			claude := findDiscoveredModelSource(t, response, "claude-subscription")
			require.Equal(t, "connected", claude.GetConnectionStatus())
			require.Equal(t, "ineligible", claude.GetWorkspaceCreation())
		})
	}
}

func TestListModelSourcesReportsStoppedCodexSignInUntilRunnerDeletion(t *testing.T) {
	t.Run("failed sign-in", func(t *testing.T) {
		testStoppedCodexSignIn(t, models.RunnerTaskStateFailed, "disconnected")
	})
	t.Run("lost runner", func(t *testing.T) {
		testStoppedCodexSignIn(t, models.RunnerTaskStateLost, "reconnect_required")
	})
}

func testStoppedCodexSignIn(t *testing.T, terminalState, statusAfterCleanup string) {
	t.Helper()
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	deps := onboardingDeps(r)
	support.AssignOpenSystemTrial(t, org)
	support.SetHostedDefaultModel(t, "")
	fleet := models.DefaultInstallationRunnerFleets("test")[0]
	fleet.Slug = support.RandomName("codex-login")
	require.NoError(t, fleet.Create(db))
	now := time.Now()
	lastSeen := now.Add(-2 * time.Minute)
	runner := &models.Runner{
		ID: uuid.New(), FleetID: fleet.ID, State: models.RunnerStateIdle,
		RunnerVersion: "test", Ephemeral: true, LastSeenAt: &lastSeen,
	}
	require.NoError(t, db.Create(runner).Error)
	task := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: org, FleetID: fleet.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateQueued,
		QueuedAt: now, PayloadCiphertext: []byte("encrypted"),
	}
	require.NoError(t, db.Create(task).Error)
	connection, err := models.CreateCodexConnection(db, org, r.User, now)
	require.NoError(t, err)
	require.NoError(t, connection.BeginLogin(db, task.ID, now))
	require.NoError(t, task.Reserve(db, runner.ID))
	require.NoError(t, task.Start(db, runner, "test", now))

	discoverCodex := func(t *testing.T) *pb.ModelSourceStatus {
		t.Helper()
		response, err := ListModelSources(ctx, deps, org.String())
		require.NoError(t, err)
		return findDiscoveredModelSource(t, response, "subscription")
	}
	assertHostedCleanup := func(t *testing.T, status, detail string) {
		t.Helper()
		upsertHostedOnboardingProvider(t, db)
		source := discoverCodex(t)
		require.Equal(t, status, source.GetConnectionStatus())
		require.Equal(t, "ineligible", source.GetWorkspaceCreation())
		require.Contains(t, source.GetReason(), detail)
		require.Contains(t, source.GetReason(), "hosted default")
	}
	require.Equal(t, "pending", discoverCodex(t).GetConnectionStatus())

	switch terminalState {
	case models.RunnerTaskStateFailed:
		completed, err := task.Complete(db, runner, "failed", datatypes.JSON([]byte(`{}`)), 1, "Sign-in stopped", false, time.Now())
		require.NoError(t, err)
		require.True(t, completed)
	case models.RunnerTaskStateLost:
		require.NoError(t, connection.StoreBundle(db, task.ID, connection.ReservationGeneration, 1, []byte("test-bundle"), "", false, now))
		t.Run("hosted default while finishing", func(t *testing.T) {
			assertHostedCleanup(t, "finishing", "Codex saved your credentials. Wait for cleanup to finish.")
		})
		lostTask, err := runner.MarkLost(db, now.Add(-time.Minute), time.Now())
		require.NoError(t, err)
		require.NotNil(t, lostTask)
		require.NoError(t, models.MarkCodexConnectionUncertain(db, lostTask.ID, time.Now()))
		t.Run("hosted default while canceling", func(t *testing.T) {
			assertHostedCleanup(t, "canceling", "Wait for cleanup to finish before you try again.")
		})
	}
	source := discoverCodex(t)
	require.Equal(t, "canceling", source.GetConnectionStatus())
	require.Equal(t, "ineligible", source.GetWorkspaceCreation())
	require.Contains(t, source.GetReason(), "Wait for cleanup to finish")
	lease, err := models.FindCodexLoginLease(db, connection.ID)
	require.NoError(t, err)
	require.NotNil(t, lease)

	require.NoError(t, runner.MarkProviderDeleted(db, time.Now()))
	source = discoverCodex(t)
	require.Equal(t, statusAfterCleanup, source.GetConnectionStatus())
	if statusAfterCleanup == "reconnect_required" {
		require.Contains(t, source.GetReason(), "Reconnect your subscription")
	}
}

func TestListModelSourcesWaitsForAllCodexRunLeasesBeforeReconnecting(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	support.AssignOpenSystemTrial(t, org)
	support.SetHostedDefaultModel(t, "")
	fleet := models.DefaultInstallationRunnerFleets("test")[0]
	fleet.Slug = support.RandomName("codex-run")
	require.NoError(t, fleet.Create(db))
	now := time.Now()
	connection, err := models.CreateCodexConnection(db, org, r.User, now)
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("test-bundle"),
	}).Error)
	workspace, err := models.CreateFactory(db, org, support.RandomName("workspace"), "", "")
	require.NoError(t, err)
	var tasks [2]models.RunnerTask
	for i := range tasks {
		task := &tasks[i]
		*task = models.RunnerTask{
			ID: uuid.New(), OrganizationID: org, FleetID: fleet.ID,
			Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateQueued,
			QueuedAt: now, PayloadCiphertext: []byte("encrypted"),
		}
		require.NoError(t, db.Create(task).Error)
		run := support.CreateCodexOwnedRunInWorkspace(t, db, connection, workspace.ID, task.ID)
		_, err := models.ReserveFactoryCodexConnection(db, org, workspace.ID, run, task.ID, now, r.Encryptor)
		require.NoError(t, err)
	}
	require.NoError(t, connection.MarkReconnectRequired(db, now))
	assertReconnectReason := func(want string) {
		t.Helper()
		response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
		require.NoError(t, err)
		source := findDiscoveredModelSource(t, response, "subscription")
		require.Equal(t, "reconnect_required", source.GetConnectionStatus())
		require.Contains(t, source.GetReason(), want)
	}
	for i := range tasks {
		assertReconnectReason("Wait for active Codex runs")
		require.NoError(t, tasks[i].RequestCancel(db, now))
		require.NoError(t, models.ReleaseCodexReservationForTask(db, tasks[i].ID, now))
	}
	assertReconnectReason("Reconnect your subscription")
}

func TestListModelSourcesReportsClaudeSignInLifecycle(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	support.AssignOpenSystemTrial(t, org)
	support.SetHostedDefaultModel(t, "")
	fleet := models.DefaultInstallationRunnerFleets("test")[0]
	fleet.Slug = support.RandomName("claude-login")
	require.NoError(t, fleet.Create(db))
	now := time.Now()
	task := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: org, FleetID: fleet.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateQueued,
		QueuedAt: now, PayloadCiphertext: []byte("encrypted"),
	}
	require.NoError(t, db.Create(task).Error)
	connection, err := models.FindOrCreateClaudeConnection(db, org, r.User, now)
	require.NoError(t, err)
	_, err = connection.BeginLogin(db, task.ID, now)
	require.NoError(t, err)

	assertStatus := func(want string) string {
		t.Helper()
		response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
		require.NoError(t, err)
		claude := findDiscoveredModelSource(t, response, "claude-subscription")
		require.Equal(t, want, claude.GetConnectionStatus())
		return claude.GetReason()
	}
	assertStatus("pending")
	require.NoError(t, db.Model(connection).Update("login_started_at", now.Add(-models.ClaudeLoginTimeout-time.Minute)).Error)
	assertStatus("disconnected")
	require.NoError(t, db.Model(connection).Update("login_started_at", now).Error)
	runner := &models.Runner{
		ID: uuid.New(), FleetID: fleet.ID, State: models.RunnerStateIdle,
		RunnerVersion: "test", Ephemeral: true,
	}
	require.NoError(t, db.Create(runner).Error)
	require.NoError(t, task.Reserve(db, runner.ID))
	require.NoError(t, task.Start(db, runner, "test", now))
	require.NoError(t, connection.RecordAuthorizeURL(db, task.ID, connection.LoginGeneration, 1, "https://example.com", "", now))
	require.NoError(t, connection.SubmitCode(db, []byte("encrypted-code"), now))
	require.NoError(t, task.RequestCancel(db, now))
	require.Contains(t, assertStatus("canceling"), "Wait for cleanup to finish")
	completed, err := task.Complete(db, runner, "canceled", datatypes.JSON([]byte(`{}`)), 1, "Sign-in stopped", true, now)
	require.NoError(t, err)
	require.True(t, completed)
	assertStatus("disconnected")

	_, err = connection.CancelLogin(db, now)
	require.NoError(t, err)
	connectClaudeForTest(t, db, org, r.User)
	connection, err = models.FindClaudeConnection(db, org, r.User)
	require.NoError(t, err)
	_, err = connection.BeginLogin(db, uuid.New(), now)
	require.NoError(t, err)
	assertStatus("connected")
}

func TestListModelSourcesWaitsForAllClaudeRunsBeforeReconnecting(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	org := r.Organization.ID
	support.AssignOpenSystemTrial(t, org)
	support.SetHostedDefaultModel(t, "")
	connectClaudeForTest(t, db, org, r.User)
	connection, err := models.FindClaudeConnection(db, org, r.User)
	require.NoError(t, err)
	fleet := models.DefaultInstallationRunnerFleets("test")[0]
	fleet.Slug = support.RandomName("claude-run")
	require.NoError(t, fleet.Create(db))
	workspace, err := models.CreateFactory(db, org, support.RandomName("workspace"), "", "")
	require.NoError(t, err)
	now := time.Now()
	var tasks [2]models.RunnerTask
	for i := range tasks {
		tasks[i] = models.RunnerTask{
			ID: uuid.New(), OrganizationID: org, FleetID: fleet.ID,
			Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateQueued,
			QueuedAt: now, PayloadCiphertext: []byte("encrypted"),
		}
		require.NoError(t, db.Create(&tasks[i]).Error)
		run := support.CreateSubscriptionOwnedRunInWorkspace(t, db, org, r.User, workspace.ID, tasks[i].ID)
		_, err := models.ReserveClaudeRunLease(db, org, workspace.ID, run, tasks[i].ID, "", now)
		require.NoError(t, err)
	}
	marked, err := models.MarkClaudeConnectionReconnectRequired(db, connection.ID, connection.CredentialVersion, now)
	require.NoError(t, err)
	require.True(t, marked)

	assertReconnectReason := func(want string) {
		t.Helper()
		response, err := ListModelSources(ctx, onboardingDeps(r), org.String())
		require.NoError(t, err)
		source := findDiscoveredModelSource(t, response, "claude-subscription")
		require.Equal(t, "reconnect_required", source.GetConnectionStatus())
		require.Contains(t, source.GetReason(), want)
	}
	for i := range tasks {
		assertReconnectReason("Wait for active Claude Code runs")
		require.NoError(t, tasks[i].RequestCancel(db, now))
	}
	// Terminal tasks no longer block sign-in, even before lease cleanup.
	assertReconnectReason("Reconnect your subscription")
}

func findDiscoveredModelSource(t *testing.T, response *pb.ListModelSourcesResponse, id string) *pb.ModelSourceStatus {
	t.Helper()
	for _, source := range response.GetSources() {
		if source.GetId() == id {
			return source
		}
	}
	t.Fatalf("missing model source %s", id)
	return nil
}
