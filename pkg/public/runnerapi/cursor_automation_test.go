package runnerapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	eebilling "github.com/superplanehq/superplane/ee/billing"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/billing"
	factorycomponent "github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	"github.com/superplanehq/superplane/pkg/triggers/schedule"
	"github.com/superplanehq/superplane/pkg/workers"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestCursorAutomationFundsOnlyThePersistedOwner(t *testing.T) {
	billing.Bind(eebilling.New(polar.NewRuntime()))
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	support.AssignOpenSystemTrial(t, org)
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureCursor))
	other := support.CreateUser(t, r, org)
	disconnected := support.CreateUser(t, r, org)
	actorConnection := readyCursorConnection(t, db, r, r.User, "test-connected-actor")
	connection := readyCursorConnection(t, db, r, other.ID, "test-automation-owner")
	_, _, fleet := createRegistrationFixture(t)
	spec := fleet.Spec.Data()
	spec.Capabilities = []string{api.CursorSubscriptionCapability}
	require.NoError(t, db.Model(fleet).Update("spec", datatypes.NewJSONType(spec)).Error)
	integration, err := models.CreateIntegration(uuid.New(), org, models.ProviderGitHub, "GitHub", nil)
	require.NoError(t, err)
	t.Setenv("JWT_SECRET", "test-cursor-run")
	server, err := NewServer(jwt.NewSigner("test-cursor-run"), r.Encryptor, runnerlogs.StoreFS, nil)
	require.NoError(t, err)
	executor := workers.NewNodeExecutor(r.Encryptor, r.Registry, nil, "http://app.test", "", "", r.AuthService)

	queue := func(t *testing.T, factory *models.Factory, trigger, owner string, wantErr error) *models.RunnerTask {
		t.Helper()
		agent, event := emitCursorAutomation(t, db, factory, r.User, fleet.Slug, trigger, owner)
		process, err := contexts.BuildProcessQueueContext(nil, db, agent, &models.CanvasNodeQueueItem{
			WorkflowID: agent.WorkflowID, RunID: event.RunID, EventID: event.ID, RootEventID: event.ID,
		}, nil, nil)
		if wantErr != nil && wantErr != models.ErrCursorRunIneligible {
			require.ErrorIs(t, err, wantErr)
			return nil
		}
		require.NoError(t, err)
		execution, err := process.CreateExecution()
		require.NoError(t, err)
		require.NoError(t, executor.LockAndProcessNodeExecution(execution.ID))
		id, err := models.FindLatestNodeExecutionKVValueInTransaction(db, execution.ID, "task_id")
		if wantErr == models.ErrCursorRunIneligible {
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			saved, err := models.FindNodeExecutionInTransaction(db, agent.WorkflowID, execution.ID)
			require.NoError(t, err)
			require.Equal(t, models.CanvasNodeExecutionResultFailed, saved.Result)
			return nil
		}
		if err != nil {
			saved, _ := models.FindNodeExecutionInTransaction(db, agent.WorkflowID, execution.ID)
			t.Fatalf("Cursor task missing: %v, execution: %+v", err, saved)
		}
		task, err := models.FindRunnerTask(db, uuid.MustParse(id))
		require.NoError(t, err)
		require.NoError(t, db.Model(task).Update("state", models.RunnerTaskStateQueued).Error)
		return task
	}

	dispatch := func(t *testing.T, trigger, owner string) (*models.Factory, *models.RunnerTask) {
		t.Helper()
		factory, err := models.CreateFactory(db, org, support.RandomName("cursor"), "", "")
		require.NoError(t, err)
		workspaceOwner := owner
		if trigger == "schedule" || trigger == "onWorkOrder" {
			// The intake's own saved choice takes precedence, including a missing choice.
			workspaceOwner = r.User.String()
		}
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			CodexSubscription: new(true), MemberSubscriptionProvider: new("cursor"),
			CodexDefaultOwnerID: &workspaceOwner, VCSIntegrationID: new(integration.ID.String()), AppRepository: new("acme/app"),
		}))
		var wantErr error
		switch owner {
		case "":
			wantErr = models.ErrSubscriptionOwnerRequired
		case disconnected.ID.String():
			wantErr = models.ErrCursorRunConnection
		}
		return factory, queue(t, factory, trigger, owner, wantErr)
	}

	start := func(t *testing.T, task *models.RunnerTask) func() *httptest.ResponseRecorder {
		t.Helper()
		_, token := startCursorTask(t, db, fleet, task)
		return func() *httptest.ResponseRecorder { return requestCursorGrant(server, task.ID, token) }
	}

	t.Run("round robin shares one turn across a run and its first task", func(t *testing.T) {
		factory, err := models.CreateFactory(db, org, support.RandomName("cursor"), "", "")
		require.NoError(t, err)
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			CodexSubscription: new(true), MemberSubscriptionProvider: new("cursor"), CodexDefaultOwnerID: new(r.User.String()),
			CodexAssignmentMode:      new(models.FactoryCodexAssignmentModeRoundRobin),
			CodexAssignmentMemberIDs: &[]string{disconnected.ID.String(), other.ID.String(), r.User.String()},
		}))
		webhook := queue(t, factory, "onWebhook", r.User.String(), nil)
		claim := start(t, webhook)
		checkConnection := func(response *httptest.ResponseRecorder, want uuid.UUID) {
			t.Helper()
			grant := readCursorGrant(t, response)
			claims, err := server.signer.ValidateAndGetClaims(grant.CursorSubscriptionToken)
			require.NoError(t, err)
			require.Equal(t, want.String(), claims["connection_id"])
		}
		checkConnection(claim(), connection.ID)
		execution, err := webhook.FindExecution(db)
		require.NoError(t, err)
		owners, err := factory.TasklessCreationAssignees(db, execution.RunID)
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{other.ID}, owners)

		scheduled := queue(t, factory, "schedule", "", nil)
		checkConnection(start(t, scheduled)(), actorConnection.ID)
		checkConnection(claim(), connection.ID)
		execution, err = scheduled.FindExecution(db)
		require.NoError(t, err)
		order, err := factory.CreateIntakeWorkOrder(db, "From schedule", "", execution.RunID, nil)
		require.NoError(t, err)
		require.Len(t, order.Assignees, 1)
		require.Equal(t, r.User, order.Assignees[0].UserID)

		queued := queue(t, factory, "onWebhook", r.User.String(), nil)
		claimQueued := start(t, queued)
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexAssignmentMemberIDs: &[]string{r.User.String()}}))
		require.Equal(t, http.StatusForbidden, claimQueued().Code)
		checkConnection(claim(), connection.ID)
	})

	t.Run("enabling rotation excludes a queued default owner outside the pool", func(t *testing.T) {
		factory, pending := dispatch(t, "onWebhook", other.ID.String())
		claim := start(t, pending)
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			CodexAssignmentMode:      new(models.FactoryCodexAssignmentModeRoundRobin),
			CodexAssignmentMemberIDs: &[]string{r.User.String()},
		}))
		require.Equal(t, http.StatusForbidden, claim().Code)
	})

	for _, trigger := range []string{"schedule", "github.onPullRequest", "onWebhook"} {
		t.Run(trigger, func(t *testing.T) {
			dispatch(t, trigger, "")
			dispatch(t, trigger, disconnected.ID.String())
			factory, task := dispatch(t, trigger, other.ID.String())
			grant := readCursorGrant(t, start(t, task)())
			claims, err := server.signer.ValidateAndGetClaims(grant.CursorSubscriptionToken)
			require.NoError(t, err)
			require.Equal(t, connection.ID.String(), claims["connection_id"])
			require.Equal(t, factory.ID.String(), claims["factory_id"])
			execution, err := task.FindExecution(db)
			require.NoError(t, err)
			require.Equal(t, other.ID.String(), execution.Metadata.Data()[models.CursorFundingOwnerKey])
		})
	}

	t.Run("a manual script creates tasks for the original owner", func(t *testing.T) {
		factory, err := models.CreateFactory(db, org, support.RandomName("cursor"), "", "")
		require.NoError(t, err)
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			CodexSubscription: new(true), MemberSubscriptionProvider: new("cursor"), CodexDefaultOwnerID: new(other.ID.String()),
		}))
		_, event := emitCursorAutomation(t, db, factory, r.User, fleet.Slug, "start", "")
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexDefaultOwnerID: new(r.User.String())}))
		owners, err := factory.TasklessCreationAssignees(db, event.RunID)
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{other.ID}, owners)
	})

	t.Run("draft planning uses the task owner and a planning grant", func(t *testing.T) {
		factory, task := dispatch(t, "onWorkOrder", other.ID.String())
		grant := readCursorGrant(t, start(t, task)())
		claims, err := server.signer.ValidateAndGetClaims(grant.CursorSubscriptionToken)
		require.NoError(t, err)
		require.Equal(t, connection.ID.String(), claims["connection_id"])
		payload, err := r.Encryptor.Decrypt(t.Context(), task.PayloadCiphertext, []byte(task.ID.String()))
		require.NoError(t, err)
		var spec api.TaskPayload
		require.NoError(t, json.Unmarshal(payload, &spec))
		require.True(t, spec.IsolateRefinementEnv)
		var scope runner.RunnerScope
		require.NoError(t, json.Unmarshal(spec.Authorization, &scope))
		require.Equal(t, runner.RunnerFlowPlanning, scope.Flow)
		require.True(t, scope.HasScope(runner.ScopePlanWrite))
		require.False(t, scope.HasScope(runner.ScopeTasksMove))

		// A failed planning grant must never start a regular shell agent.
		t.Setenv("JWT_SECRET", "")
		queue(t, factory, "onWorkOrder", other.ID.String(), models.ErrCursorRunIneligible)
	})
	factory, stale := dispatch(t, "onWebhook", other.ID.String())
	claimStale := start(t, stale)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexDefaultOwnerID: new(r.User.String())}))
	require.Equal(t, http.StatusForbidden, claimStale().Code)

	_, changed := dispatch(t, "schedule", other.ID.String())
	claimChanged := start(t, changed)
	execution, err := changed.FindExecution(db)
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, execution.WorkflowID)
	require.NoError(t, err)
	for i := range live.Nodes {
		if live.Nodes[i].ComponentName() == "createWorkOrder" {
			live.Nodes[i].Configuration["defaultOwnerId"] = r.User.String()
		}
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		next, err := models.CreateCommitVersionWithSpecInTransaction(tx, execution.WorkflowID, r.User, "Change intake owner", live.Nodes, live.Edges)
		if err != nil {
			return err
		}
		return models.PromoteToLiveInTransaction(tx, next, next.Nodes, next.Edges)
	}))
	require.Equal(t, http.StatusForbidden, claimChanged().Code)

	restricted, pending := dispatch(t, "onWebhook", other.ID.String())
	claimPending := start(t, pending)
	_, err = models.UpsertFactoryLLMModelAllowlist(db, org, restricted.ID, models.UsageProviderCursor, models.UsageFundingSourceSubscription, nil, new(false))
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, claimPending().Code)

	_, isolated := dispatch(t, "github.onPullRequest", r.User.String())
	claimIsolated := start(t, isolated)
	activeFactory, active := dispatch(t, "schedule", other.ID.String())
	renew := start(t, active)
	require.Equal(t, http.StatusOK, renew().Code)
	_, queued := dispatch(t, "onWebhook", other.ID.String())
	claim := start(t, queued)
	support.SetHostedDefaultModel(t, "hosted-model")
	require.NoError(t, models.DisableExperimentalFeature(org, features.FeatureCursor))
	require.Equal(t, http.StatusForbidden, claim().Code)
	require.Equal(t, http.StatusOK, renew().Code)
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureCursor))
	require.NoError(t, connection.Disconnect(db, time.Now()))
	require.Equal(t, http.StatusForbidden, claim().Code)
	require.Equal(t, http.StatusForbidden, renew().Code)
	require.Equal(t, http.StatusOK, claimIsolated().Code)

	t.Run("starting rotation skips a disconnected lease", func(t *testing.T) {
		require.NoError(t, activeFactory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			CodexAssignmentMode:      new(models.FactoryCodexAssignmentModeRoundRobin),
			CodexAssignmentMemberIDs: &[]string{other.ID.String(), r.User.String()},
		}))
		execution, err := active.FindExecution(db)
		require.NoError(t, err)
		owners, err := activeFactory.TasklessCreationAssignees(db, execution.RunID)
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{r.User}, owners)
	})

	readyCursorConnection(t, db, r, other.ID, "test-reconnected-owner")
	_, queued = dispatch(t, "onWebhook", other.ID.String())
	claim = start(t, queued)
	require.NoError(t, other.SoftDelete(db, time.Now(), ""))
	require.Equal(t, http.StatusForbidden, claim().Code)
	require.Equal(t, http.StatusOK, claimIsolated().Code)
}

func emitCursorAutomation(t *testing.T, db *gorm.DB, factory *models.Factory, actor uuid.UUID, fleet, trigger, owner string) (*models.CanvasNode, *models.CanvasEvent) {
	t.Helper()
	metadata := models.FactoryAppTemplateMetadata(models.FactoryAppTemplateCustomAutomationID, 1)
	mode := "webhook"
	if trigger == "github.onPullRequest" {
		mode = models.FactoryCustomAutomationPROpenedMode
	}
	metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)["startMode"] = mode
	agentMetadata := models.FactoryAppTemplateMetadata(models.FactoryAppTemplateCustomAutomationID, 1)
	agentMetadata[models.FactoryAppTemplateMetadataKey].(map[string]any)["startMode"] = "scheduled"
	nodes := []models.CanvasNode{
		{NodeID: trigger, Type: models.NodeTypeTrigger, Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: trigger}}), Metadata: datatypes.NewJSONType(metadata)},
		{NodeID: "agent", Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: models.CursorRunnerComponent}}),
			Metadata: datatypes.NewJSONType(agentMetadata),
			Configuration: datatypes.NewJSONType(map[string]any{
				"machineType": fleet, "credentials": map[string]any{"source": "subscription"}, "model": "native-model",
				"steps": []any{map[string]any{"type": "prompt", "name": "Review", "prompt": "Review the change."}},
			})},
	}
	if trigger == "schedule" {
		nodes[0].Metadata = datatypes.NewJSONType(models.FactoryAppTemplateMetadata("scheduled-intake", 1))
		nodes[1].NodeID = "scheduled-agent"
		nodes[1].Metadata = datatypes.NewJSONType(map[string]any{})
		nodes = append(nodes, models.CanvasNode{NodeID: "create-task", Type: models.NodeTypeComponent,
			Ref:           datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "createWorkOrder"}}),
			Configuration: datatypes.NewJSONType(map[string]any{"defaultOwnerId": owner}),
		})
	}
	if trigger == "onWorkOrder" {
		nodes[0].Metadata = datatypes.NewJSONType(models.FactoryAppTemplateMetadata("backlog", 1))
		nodes[1].Metadata = datatypes.NewJSONType(map[string]any{})
	}
	if trigger == "start" {
		metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)["startMode"] = "manual"
		nodes[1].Ref = datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: models.SuperPlaneRunnerComponent}})
		nodes[1].Configuration = datatypes.NewJSONType(map[string]any{
			"machineType": fleet,
			"steps":       []any{map[string]any{"type": "bash", "name": "Review", "command": "git status"}},
		})
	}
	canvas, saved := support.CreateCanvas(t, factory.OrganizationID, actor, nodes, nil)
	require.NoError(t, db.Model(canvas).Updates(map[string]any{"factory_id": factory.ID, "column_key": models.CanvasColumnKeyBacklog}).Error)
	var events []models.CanvasEvent
	emitter := contexts.NewEventContext(db, &saved[0], nil, func(emitted []models.CanvasEvent) { events = append(events, emitted...) })
	switch trigger {
	case "start":
		require.NoError(t, emitter.Emit("manual.run", map[string]any{}))
	case "onWorkOrder":
		order, err := factory.CreateWorkOrder(db, "Plan a change", "", &actor, []uuid.UUID{uuid.MustParse(owner)}, nil)
		require.NoError(t, err)
		require.NoError(t, emitter.Emit(factorycomponent.OnWorkOrderPayloadType, map[string]any{"workOrder": map[string]any{"id": order.ID.String()}}))
		require.Len(t, events, 1)
		_, err = factory.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{Repository: "acme/app", CanvasID: canvas.ID, CanvasRunID: events[0].RunID, WorkOrderID: order.ID})
		require.NoError(t, err)
	case "schedule":
		_, err := (&schedule.Schedule{}).HandleHook(core.TriggerHookContext{
			Name: schedule.HookEmitEvent, Configuration: map[string]any{"type": "days", "daysInterval": 1, "hour": 9, "minute": 0, "timezone": "0"},
			Events: emitter, Metadata: &testcontexts.MetadataContext{}, Requests: &testcontexts.RequestContext{}, Logger: logrus.NewEntry(logrus.StandardLogger()),
		})
		require.NoError(t, err)
	case "github.onPullRequest":
		saved[0].AppInstallationID = new(uuid.MustParse(factory.OnboardingConfigValue().VCSIntegrationID))
		event, created, err := contexts.CreateFactoryPullRequestEvent(db, &saved[0], "github.pullRequest", map[string]any{
			"action": "opened", "repository": map[string]any{"full_name": "acme/app"}, "defaultOwnerId": actor.String(),
			"pull_request": map[string]any{"number": 1, "html_url": "https://github.com/acme/app/pull/1"},
		})
		require.NoError(t, err)
		require.True(t, created)
		return &saved[1], event
	case "onWebhook":
		code, _, err := (&factorycomponent.OnWebhook{}).HandleWebhook(core.WebhookRequestContext{
			Body: []byte(`{"defaultOwnerId":"` + actor.String() + `"}`), Events: emitter,
		})
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, code)
	}
	require.Len(t, events, 1)
	return &saved[1], &events[0]
}
