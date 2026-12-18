package models_test

import (
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/pricebook"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func Test__WorkspaceUsageEvent__TableName(t *testing.T) {
	assert.Equal(t, "workspace_usage_events", models.WorkspaceUsageEvent{}.TableName())
}

func Test__UsageTotalsAdd(t *testing.T) {
	combined := models.UsageTotals{TotalTokens: 10, CostMicros: 30_000}.Add(
		models.UsageTotals{DurationSeconds: 90, CostMicros: 50_040},
	)
	assert.Equal(t, int64(10), combined.TotalTokens)
	assert.Equal(t, int64(90), combined.DurationSeconds)
	assert.Equal(t, int64(80_040), combined.CostMicros)
	assert.Equal(t, int64(8), combined.CostCents())
}

func Test__WorkOrderRunUsage__ComputeCostMicrosKeepsSubCent(t *testing.T) {
	row := billingmodels.WorkOrderRunUsage{
		CostMicros:       183_150,
		HostedCostMicros: 180_000,
	}
	assert.Equal(t, int64(3_150), row.ComputeCostMicros())
	assert.Zero(t, row.CostCents()-row.HostedCostCents())
}

func Test__RecordUsage__FactoryLinkedRunPersistsAndRollsUp(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)
	nodeExecutionID := uuid.New()

	err := models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     requireExecutionRunID(t, execution),
		NodeExecutionID: nodeExecutionID,
		NodeID:          "prompt",
		Provider:        models.UsageProviderAnthropic,
		Model:           "claude-sonnet-4-6",
		InputTokens:     1_000_000,
		OutputTokens:    0,
		TotalTokens:     1_000_000,
	})
	require.NoError(t, err)

	assertInProgressExecutionUsage(t, db, execution.ID, 1_000_000, 300)

	totals, byModel, err := billingmodels.SummarizeUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &execution.FactoryID,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1_000_000), totals.TotalTokens)
	assert.Equal(t, int64(300), totals.CostCents())
	require.Len(t, byModel, 1)
	assert.Equal(t, "anthropic", byModel[0].Provider)
	assert.Equal(t, "claude-sonnet-4-6", byModel[0].Model)
}

func Test__RecordUsage__SubscriptionCostsNothingAndIsNotHosted(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)
	runID := requireExecutionRunID(t, execution)
	input := sonnetUsage(t, r, runID)
	input.Provider = models.UsageProviderOpenAI
	input.Model = "gpt-5.4"
	input.FundingSource = models.UsageFundingSourceSubscription
	require.NoError(t, models.RecordUsage(db, input))

	event := requireUsageEventForRun(t, db, runID)
	assert.Equal(t, models.UsageFundingSourceSubscription, event.FundingSource)
	assert.Zero(t, event.CostMicros)
	assert.Zero(t, event.ProviderCostMicros)

	rows, _, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &execution.FactoryID,
	}, 50, 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, []string{"gpt-5.4"}, rows[0].Models)
	assert.Empty(t, rows[0].BYOKModels)
	assert.Equal(t, input.TotalTokens, rows[0].TotalTokens)
	assert.Zero(t, rows[0].HostedCostCents())
	assert.Zero(t, rows[0].BYOKCostCents())
}

func Test__RecordUsage__SameNodeExecutionRecordsEachBilledCall(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)
	nodeExecutionID := uuid.New()

	first := models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     requireExecutionRunID(t, execution),
		NodeExecutionID: nodeExecutionID,
		NodeID:          "prompt",
		Provider:        models.UsageProviderAnthropic,
		Model:           "claude-sonnet-4-6",
		InputTokens:     1_000_000,
		TotalTokens:     1_000_000,
	}
	require.NoError(t, models.RecordUsage(db, first))
	require.NoError(t, models.RecordUsage(db, first))

	assertInProgressExecutionUsage(t, db, execution.ID, 2_000_000, 600)
}

func Test__RecordUsage__ConcurrentCallsKeepFullSpend(t *testing.T) {
	r := support.Setup(t)
	execution := dispatchWorkOrderExecution(t, r)

	const calls = 20
	var wg sync.WaitGroup
	errs := make(chan error, calls)
	for range calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- models.RecordUsage(database.Conn(), models.WorkspaceUsageEventInput{
				OrganizationID:  r.Organization.ID,
				CanvasRunID:     requireExecutionRunID(t, execution),
				NodeExecutionID: uuid.New(),
				NodeID:          "prompt",
				Provider:        models.UsageProviderAnthropic,
				Model:           "claude-sonnet-4-6",
				InputTokens:     1_000_000,
				TotalTokens:     1_000_000,
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	assertInProgressExecutionUsage(t, database.Conn(), execution.ID, int64(calls)*1_000_000, int64(calls)*300)
}

func Test__RecordUsage__ChildRunUsesParentFactoryExecution(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)
	parentRun, err := models.FindUnscopedCanvasRun(db, requireExecutionRunID(t, execution))
	require.NoError(t, err)

	now := parentRun.CreatedAt
	if now == nil {
		created := time.Now()
		now = &created
	}
	childRun := models.CanvasRun{
		ID:               uuid.New(),
		WorkflowID:       parentRun.WorkflowID,
		NodeID:           parentRun.NodeID,
		VersionID:        parentRun.VersionID,
		ParentRunID:      &parentRun.ID,
		ParentWorkflowID: &parentRun.WorkflowID,
		State:            models.CanvasRunStateStarted,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	require.NoError(t, db.Create(&childRun).Error)

	err = models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     childRun.ID,
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderOpenAI,
		Model:           "gpt-4o",
		InputTokens:     100,
		OutputTokens:    20,
		TotalTokens:     120,
	})
	require.NoError(t, err)

	assertInProgressExecutionUsage(t, db, execution.ID, 120, 0)
}

func Test__RecordUsage__SkipsRunsWithoutFactoryCanvas(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{}, nil)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "trigger", "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, event)
	require.NoError(t, err)

	err = models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     run.ID,
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderOpenAI,
		Model:           "gpt-4o",
		InputTokens:     100,
		OutputTokens:    20,
		TotalTokens:     120,
	})
	require.NoError(t, err)

	totals, byModel, err := billingmodels.SummarizeUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), totals.TotalTokens)
	assert.Empty(t, byModel)
}

func Test__RecordUsage__FactoryCanvasWithoutLineStepPersists(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	run := startFactoryCanvasRun(t, r, factory.ID, nil)

	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, run.ID)))

	event := requireUsageEventForRun(t, db, run.ID)
	assert.Equal(t, factory.ID, *event.FactoryID)
	assert.Nil(t, event.WorkOrderID)
	assert.Nil(t, event.WorkOrderExecutionID)
	assert.Equal(t, int64(1_000_000), event.TotalTokens)
}

func Test__RecordUsage__AttachesWorkOrderFromPullRequestLink(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := createFactoryOrder(t, r)
	run := startFactoryCanvasRun(t, r, factory.ID, nil)
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
		URL: "https://github.com/acme/app/pull/99",
	})
	require.NoError(t, err)
	require.NoError(t, pullRequest.LinkRun(db, run.ID, "Please add tests."))

	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, run.ID)))

	event := requireUsageEventForRun(t, db, run.ID)
	require.NotNil(t, event.WorkOrderID)
	assert.Equal(t, order.ID, *event.WorkOrderID)
	assert.Nil(t, event.WorkOrderExecutionID)
}

func Test__RecordUsage__ChildRunInheritsPullRequestWorkOrder(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := createFactoryOrder(t, r)
	parent := startFactoryCanvasRun(t, r, factory.ID, nil)
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
		URL: "https://github.com/acme/app/pull/100",
	})
	require.NoError(t, err)
	require.NoError(t, pullRequest.LinkRun(db, parent.ID, "Address review."))

	now := parent.CreatedAt
	if now == nil {
		created := time.Now()
		now = &created
	}
	child := models.CanvasRun{
		ID:               uuid.New(),
		WorkflowID:       parent.WorkflowID,
		NodeID:           parent.NodeID,
		VersionID:        parent.VersionID,
		ParentRunID:      &parent.ID,
		ParentWorkflowID: &parent.WorkflowID,
		State:            models.CanvasRunStateStarted,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	require.NoError(t, db.Create(&child).Error)

	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, child.ID)))

	event := requireUsageEventForRun(t, db, child.ID)
	require.NotNil(t, event.WorkOrderID)
	assert.Equal(t, order.ID, *event.WorkOrderID)
}

func Test__RecordUsage__AttachesWorkOrderFromOnWorkOrderEvent(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := createFactoryOrder(t, r)
	run := startFactoryCanvasRun(t, r, factory.ID, map[string]any{
		"type": "workOrder.created",
		"data": map[string]any{
			"workOrder": map[string]any{"id": order.ID.String()},
		},
	})

	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, run.ID)))

	event := requireUsageEventForRun(t, db, run.ID)
	require.NotNil(t, event.WorkOrderID)
	assert.Equal(t, order.ID, *event.WorkOrderID)
	assert.Nil(t, event.WorkOrderExecutionID)
}

func Test__SumUsageForRunTrees__IncludesDescendantSpend(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	parent := startFactoryCanvasRun(t, r, factory.ID, nil)
	now := parent.CreatedAt
	if now == nil {
		created := time.Now()
		now = &created
	}
	child := models.CanvasRun{
		ID:               uuid.New(),
		WorkflowID:       parent.WorkflowID,
		NodeID:           parent.NodeID,
		VersionID:        parent.VersionID,
		ParentRunID:      &parent.ID,
		ParentWorkflowID: &parent.WorkflowID,
		State:            models.CanvasRunStateStarted,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	require.NoError(t, db.Create(&child).Error)
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, child.ID)))

	sums, err := models.SumUsageForRunTrees(db, []uuid.UUID{parent.ID})
	require.NoError(t, err)
	assert.Equal(t, int64(1_000_000), sums[parent.ID].TotalTokens)
	assert.Equal(t, int64(300), sums[parent.ID].CostCents())
}

func Test__SumUsageForWorkOrders__SumsLedgerByWorkOrder(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := createFactoryOrder(t, r)
	run := startFactoryCanvasRun(t, r, factory.ID, map[string]any{
		"type": "workOrder.created",
		"data": map[string]any{
			"workOrder": map[string]any{"id": order.ID.String()},
		},
	})
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, run.ID)))

	sums, err := models.SumUsageForWorkOrders(db, []uuid.UUID{order.ID})
	require.NoError(t, err)
	assert.Equal(t, int64(1_000_000), sums[order.ID].TotalTokens)
	assert.Equal(t, int64(300), sums[order.ID].CostCents())
}

func Test__SumUsageForWorkOrdersByKind__ReportsModelAndComputeApart(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := createFactoryOrder(t, r)
	run := startFactoryCanvasRun(t, r, factory.ID, map[string]any{
		"type": "workOrder.created",
		"data": map[string]any{
			"workOrder": map[string]any{"id": order.ID.String()},
		},
	})
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, run.ID)))
	require.NoError(t, models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     run.ID,
		NodeExecutionID: uuid.New(),
		NodeID:          "runner",
		MachineType:     "e1-large-amd64",
		FleetID:         "e1-large-amd64",
		DurationSeconds: 900,
		IdempotencyKey:  "runner:compute:" + run.ID.String(),
	}))

	sums, err := models.SumUsageForWorkOrdersByKind(db, []uuid.UUID{order.ID})
	require.NoError(t, err)

	split := sums[order.ID]
	assert.Equal(t, int64(1_000_000), split.Model.TotalTokens)
	assert.Equal(t, int64(300), split.Model.CostCents())
	assert.Zero(t, split.Model.DurationSeconds)
	assert.Equal(t, int64(900), split.Compute.DurationSeconds)
	assert.Positive(t, split.Compute.CostMicros, "runner time is charged")
	assert.Equal(t, split.Model.CostMicros+split.Compute.CostMicros, split.Total().CostMicros)
}

func Test__SumUsageForWorkOrdersByKind__ReportsNothingForNoOrders(t *testing.T) {
	support.Setup(t)

	sums, err := models.SumUsageForWorkOrdersByKind(database.DB(t.Context()), nil)
	require.NoError(t, err)
	assert.Empty(t, sums)
}

func Test__SummarizeUsageByLocalDay__UsesExactBoundsAcrossDST(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	shortDay := secondSundayOfMarch(time.Now().In(loc).Year(), loc)
	dayBefore := shortDay.AddDate(0, 0, -1)
	dayAfter := shortDay.AddDate(0, 0, 1)
	exclusiveEnd := shortDay.AddDate(0, 0, 2)
	require.Equal(t, 23*time.Hour, dayAfter.Sub(shortDay), "US spring-forward is a 23-hour local day")
	bounds := []time.Time{dayBefore, shortDay, dayAfter, exclusiveEnd}

	insertUsageAt(t, factory, models.UsageKindModel, dayAfter.Add(-30*time.Minute), 15_000, 5)
	insertUsageAt(t, factory, models.UsageKindModel, dayAfter.Add(-time.Minute), 1_000, 2)
	insertUsageAt(t, factory, models.UsageKindCompute, dayAfter.Add(time.Second), 25_000, 0)
	insertUsageAt(t, factory, models.UsageKindModel, exclusiveEnd, 90_000, 9)
	insertUsageAt(t, factory, models.UsageKindModel, dayBefore.Add(-time.Second), 80_000, 8)

	days, err := billingmodels.SummarizeUsageByLocalDay(db, billingmodels.UsageReportFilter{
		OrganizationID: factory.OrganizationID,
		FactoryID:      &factory.ID,
	}, bounds)
	require.NoError(t, err)
	require.Len(t, days, 3)

	assert.Equal(t, int64(16_000), days[1].Model.CostMicros, "events before local midnight stay on the short day")
	assert.Equal(t, int64(7), days[1].Model.TotalTokens)
	assert.Zero(t, days[1].Compute.CostMicros)
	assert.Equal(t, int64(25_000), days[2].Compute.CostMicros, "just after local midnight lands on the next day")
	assert.Equal(t, int64(60), days[2].Compute.DurationSeconds)
	assert.Zero(t, days[0].Total().CostMicros)
	assert.Zero(t, days[2].Model.CostMicros, "an event at the exclusive end is ignored")
}

func secondSundayOfMarch(year int, loc *time.Location) time.Time {
	march1 := time.Date(year, time.March, 1, 0, 0, 0, 0, loc)
	offset := (int(time.Sunday) - int(march1.Weekday()) + 7) % 7
	return march1.AddDate(0, 0, offset+7)
}

func insertUsageAt(t *testing.T, factory *models.Factory, kind string, at time.Time, micros, tokens int64) {
	t.Helper()
	event := models.WorkspaceUsageEvent{
		ID:               uuid.New(),
		OrganizationID:   factory.OrganizationID,
		FactoryID:        &factory.ID,
		CanvasRunID:      uuid.New(),
		NodeExecutionID:  uuid.New(),
		NodeID:           "prompt",
		Provider:         models.UsageProviderAnthropic,
		Model:            "claude-sonnet-4-6",
		UsageKind:        kind,
		TotalTokens:      tokens,
		CostMicros:       micros,
		FundingSource:    models.UsageFundingSourceBYOK,
		Currency:         "usd",
		PriceBookVersion: "test",
		IdempotencyKey:   uuid.NewString(),
		OccurredAt:       at,
	}
	if kind == models.UsageKindCompute {
		event.Provider = models.UsageProviderRunner
		event.Model = "e1-large-amd64"
		event.MachineType = "e1-large-amd64"
		event.DurationSeconds = 60
		event.FundingSource = models.UsageFundingSourceHosted
	}
	require.NoError(t, database.DB(t.Context()).Create(&event).Error)
}

func Test__RecordUsage__SameIdempotencyKeyRecordsOnce(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)
	nodeExecutionID := uuid.New()
	key := models.UsageIdempotencyKeyRunner + ":" + nodeExecutionID.String()

	input := models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     requireExecutionRunID(t, execution),
		NodeExecutionID: nodeExecutionID,
		NodeID:          "prompt",
		Provider:        models.UsageProviderAnthropic,
		Model:           "claude-sonnet-4-6",
		InputTokens:     1_000_000,
		TotalTokens:     1_000_000,
		IdempotencyKey:  key,
	}
	require.NoError(t, models.RecordUsage(db, input))
	require.NoError(t, models.RecordUsage(db, input))

	var count int64
	require.NoError(t, db.Model(&models.WorkspaceUsageEvent{}).Where("idempotency_key = ?", key).Count(&count).Error)
	assert.Equal(t, int64(1), count)
	assertInProgressExecutionUsage(t, db, execution.ID, 1_000_000, 300)
}

func Test__RecordUsage__HostedUnknownModelStillRecordsTokens(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)

	err := models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     requireExecutionRunID(t, execution),
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderOpenRouter,
		Model:           "unknown-hosted-model",
		InputTokens:     100,
		TotalTokens:     100,
		FundingSource:   models.UsageFundingSourceHosted,
	})
	require.NoError(t, err)

	event := requireUsageEventForRun(t, db, requireExecutionRunID(t, execution))
	assert.Equal(t, int64(100), event.TotalTokens)
	assert.Equal(t, int64(0), event.CostMicros)
	assertInProgressExecutionUsage(t, db, execution.ID, 100, 0)
}

func Test__RecordUsage__HostedOpenRouterPrefixedModelIsPriced(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)

	err := models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     requireExecutionRunID(t, execution),
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderOpenRouter,
		Model:           "openrouter/anthropic/claude-sonnet-4-6",
		InputTokens:     1_000_000,
		TotalTokens:     1_000_000,
		FundingSource:   models.UsageFundingSourceHosted,
	})
	require.NoError(t, err)

	event := requireUsageEventForRun(t, db, requireExecutionRunID(t, execution))
	assert.Equal(t, int64(1_000_000), event.TotalTokens)
	assert.Equal(t, int64(3_000_000), event.ProviderCostMicros)
	assert.Positive(t, event.CostMicros)
}

func Test__SumUsageForWorkOrders__IncludesModelTokensAndCompute(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)
	runID := requireExecutionRunID(t, execution)

	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     runID,
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderAnthropic,
		Model:           "claude-sonnet-4-6",
		InputTokens:     1_000_000,
		TotalTokens:     1_000_000,
		FundingSource:   models.UsageFundingSourceHosted,
	}))
	require.NoError(t, models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     runID,
		NodeExecutionID: uuid.New(),
		NodeID:          "runner",
		MachineType:     "e1-large-amd64",
		FleetID:         "e1-large-amd64",
		DurationSeconds: 429,
		IdempotencyKey:  "runner:compute:" + uuid.New().String(),
	}))

	var modelEvent, computeEvent models.WorkspaceUsageEvent
	require.NoError(t, db.Where("canvas_run_id = ? AND usage_kind = ?", runID, models.UsageKindModel).First(&modelEvent).Error)
	require.NoError(t, db.Where("canvas_run_id = ? AND usage_kind = ?", runID, models.UsageKindCompute).First(&computeEvent).Error)

	sums, err := models.SumUsageForWorkOrders(db, []uuid.UUID{execution.WorkOrderID})
	require.NoError(t, err)
	total := sums[execution.WorkOrderID]
	assert.Equal(t, int64(1_000_000), total.TotalTokens)
	assert.Equal(t, int64(429), total.DurationSeconds)
	assert.Equal(t, modelEvent.CostMicros+computeEvent.CostMicros, total.CostMicros)
	assert.Greater(t, total.CostCents(), pricebook.MicrosToCents(computeEvent.CostMicros))
}

func Test__ListUsageByModelForWorkOrders__ReportsNothingForNoOrders(t *testing.T) {
	byModel, err := models.ListUsageByModelForWorkOrders(nil, nil)
	require.NoError(t, err)
	assert.Empty(t, byModel)
}

func Test__ListUsageByMachineTypeForWorkOrders__ReportsNothingForNoOrders(t *testing.T) {
	byMachine, err := models.ListUsageByMachineTypeForWorkOrders(nil, nil)
	require.NoError(t, err)
	assert.Empty(t, byMachine)
}

func Test__ListUsageByModelForWorkOrders__GroupsLedgerByOrder(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, first := createFactoryOrder(t, r)
	second, err := factory.CreateWorkOrder(db, "Two", "", &r.User, nil, nil)
	require.NoError(t, err)
	firstRun := startFactoryCanvasRun(t, r, factory.ID, map[string]any{
		"type": "workOrder.created",
		"data": map[string]any{
			"workOrder": map[string]any{"id": first.ID.String()},
		},
	})
	secondRun := startFactoryCanvasRun(t, r, factory.ID, map[string]any{
		"type": "workOrder.created",
		"data": map[string]any{
			"workOrder": map[string]any{"id": second.ID.String()},
		},
	})
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, firstRun.ID)))
	gpt := sonnetUsage(t, r, secondRun.ID)
	gpt.Provider = models.UsageProviderOpenAI
	gpt.Model = "gpt-4.1"
	require.NoError(t, models.RecordUsage(db, gpt))

	byModel, err := models.ListUsageByModelForWorkOrders(db, []uuid.UUID{first.ID, second.ID})
	require.NoError(t, err)
	require.Len(t, byModel[first.ID], 1)
	assert.Equal(t, "claude-sonnet-4-6", byModel[first.ID][0].Model)
	require.Len(t, byModel[second.ID], 1)
	assert.Equal(t, "gpt-4.1", byModel[second.ID][0].Model)
}

func Test__ListUsageByMachineTypeForWorkOrders__GroupsLedgerByOrder(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := createFactoryOrder(t, r)
	run := startFactoryCanvasRun(t, r, factory.ID, map[string]any{
		"type": "workOrder.created",
		"data": map[string]any{
			"workOrder": map[string]any{"id": order.ID.String()},
		},
	})
	require.NoError(t, models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     run.ID,
		NodeExecutionID: uuid.New(),
		NodeID:          "runner",
		MachineType:     "e1-large-amd64",
		FleetID:         "e1-large-amd64",
		DurationSeconds: 90,
		IdempotencyKey:  "runner:compute:" + uuid.New().String(),
	}))

	byMachine, err := models.ListUsageByMachineTypeForWorkOrders(db, []uuid.UUID{order.ID})
	require.NoError(t, err)
	require.Len(t, byMachine[order.ID], 1)
	assert.Equal(t, "e1-large-amd64", byMachine[order.ID][0].MachineType)
	assert.Equal(t, int64(90), byMachine[order.ID][0].DurationSeconds)
}

func Test__ListModelsForWorkOrderExecutions__GroupsLedgerModels(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)
	runID := requireExecutionRunID(t, execution)

	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     runID,
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderAnthropic,
		Model:           "claude-sonnet-4-6",
		InputTokens:     1_000,
		TotalTokens:     1_000,
		FundingSource:   models.UsageFundingSourceHosted,
	}))
	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     runID,
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderOpenAI,
		Model:           "gpt-4.1",
		InputTokens:     500,
		TotalTokens:     500,
		FundingSource:   models.UsageFundingSourceHosted,
	}))

	names, err := models.ListModelsForWorkOrderExecutions(db, []uuid.UUID{execution.ID})
	require.NoError(t, err)
	assert.Equal(t, []string{"anthropic/claude-sonnet-4-6", "openai/gpt-4.1"}, names[execution.ID])
}

func Test__ListModelsForRunTrees__IncludesDescendantModels(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	parent := startFactoryCanvasRun(t, r, factory.ID, nil)
	now := parent.CreatedAt
	if now == nil {
		created := time.Now()
		now = &created
	}
	child := models.CanvasRun{
		ID:               uuid.New(),
		WorkflowID:       parent.WorkflowID,
		NodeID:           parent.NodeID,
		VersionID:        parent.VersionID,
		ParentRunID:      &parent.ID,
		ParentWorkflowID: &parent.WorkflowID,
		State:            models.CanvasRunStateStarted,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	require.NoError(t, db.Create(&child).Error)
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, child.ID)))

	names, err := models.ListModelsForRunTrees(db, []uuid.UUID{parent.ID})
	require.NoError(t, err)
	assert.Equal(t, []string{"anthropic/claude-sonnet-4-6"}, names[parent.ID])
}

func assertInProgressExecutionUsage(t *testing.T, db *gorm.DB, executionID uuid.UUID, tokens, cents int64) {
	t.Helper()

	var updated models.FactoryWorkOrderExecution
	require.NoError(t, db.First(&updated, "id = ?", executionID).Error)
	assert.NotEqual(t, models.FactoryWorkOrderExecutionStatusFinished, updated.Status)
	assert.Equal(t, tokens, updated.TotalTokens)
	assert.Equal(t, cents, updated.CostCents)
}

func requireExecutionRunID(t *testing.T, execution *models.FactoryWorkOrderExecution) uuid.UUID {
	t.Helper()
	require.NotNil(t, execution.RunID)
	return *execution.RunID
}

func dispatchWorkOrderExecution(t *testing.T, r *support.ResourceRegistry) *models.FactoryWorkOrderExecution {
	t.Helper()
	db := database.DB(t.Context())

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(db, "Order", "", &r.User, nil, nil)
	require.NoError(t, err)

	line, err := factory.CreateLine(db, "ship", nil)
	require.NoError(t, err)

	app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "build", "start")
	require.NoError(t, line.Update(db, nil, []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry},
	}, nil))

	var execution *models.FactoryWorkOrderExecution
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, result, dispatchErr := line.Dispatch(tx, order)
		if dispatchErr != nil {
			return dispatchErr
		}
		execution = result.Execution
		return nil
	}))
	require.NotNil(t, execution)
	return execution
}

func createFactoryOrder(t *testing.T, r *support.ResourceRegistry) (*models.Factory, *models.FactoryWorkOrder) {
	t.Helper()
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Order", "", &r.User, nil, nil)
	require.NoError(t, err)
	return factory, order
}

func startFactoryCanvasRun(t *testing.T, r *support.ResourceRegistry, factoryID uuid.UUID, data map[string]any) *models.CanvasRun {
	t.Helper()
	db := database.DB(t.Context())
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryID, "score", "start")
	if data == nil {
		data = map[string]any{"key": "value"}
	}
	event := support.EmitCanvasEventForNodeWithData(t, canvas.ID, entry, "default", nil, data)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, event)
	require.NoError(t, err)
	return run
}

func sonnetUsage(t *testing.T, r *support.ResourceRegistry, runID uuid.UUID) models.WorkspaceUsageEventInput {
	t.Helper()
	return models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     runID,
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderAnthropic,
		Model:           "claude-sonnet-4-6",
		InputTokens:     1_000_000,
		TotalTokens:     1_000_000,
	}
}

func requireUsageEventForRun(t *testing.T, db *gorm.DB, runID uuid.UUID) models.WorkspaceUsageEvent {
	t.Helper()
	var event models.WorkspaceUsageEvent
	require.NoError(t, db.Where("canvas_run_id = ?", runID).First(&event).Error)
	return event
}

func Test__RecordComputeUsage__FactoryLinkedRunPersistsAndRollsUp(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)

	err := models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     requireExecutionRunID(t, execution),
		NodeExecutionID: uuid.New(),
		NodeID:          "runner",
		MachineType:     "e1-large-amd64",
		FleetID:         "e1-large-amd64",
		DurationSeconds: 12,
		IdempotencyKey:  "runner:compute:task-1",
	})
	require.NoError(t, err)

	var updated models.FactoryWorkOrderExecution
	require.NoError(t, db.First(&updated, "id = ?", execution.ID).Error)
	assert.Equal(t, int64(0), updated.TotalTokens)
	assert.Equal(t, int64(0), updated.CostCents)
	assert.Equal(t, int64(12), updated.DurationSeconds)

	modelTotals, byModel, err := billingmodels.SummarizeUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &execution.FactoryID,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), modelTotals.TotalTokens)
	assert.Empty(t, byModel)

	computeTotals, byMachine, err := billingmodels.SummarizeComputeUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &execution.FactoryID,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(12), computeTotals.DurationSeconds)
	require.Len(t, byMachine, 1)
	assert.Equal(t, "e1-large-amd64", byMachine[0].MachineType)
	assert.Equal(t, int64(12), byMachine[0].DurationSeconds)
}

func Test__RecordComputeUsage__SameIdempotencyKeyRecordsOnce(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)
	input := models.ComputeUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     requireExecutionRunID(t, execution),
		NodeExecutionID: uuid.New(),
		NodeID:          "runner",
		MachineType:     "e1-tiny-arm64",
		FleetID:         "local",
		DurationSeconds: 3,
		IdempotencyKey:  "runner:compute:same-task",
	}
	require.NoError(t, models.RecordComputeUsage(db, input))
	require.NoError(t, models.RecordComputeUsage(db, input))

	var count int64
	require.NoError(t, db.Model(&models.WorkspaceUsageEvent{}).Where("idempotency_key = ?", input.IdempotencyKey).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func Test__RecordComputeUsage__SkipsRunsWithoutFactoryCanvas(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{}, nil)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "trigger", "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, event)
	require.NoError(t, err)

	err = models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     run.ID,
		NodeExecutionID: uuid.New(),
		NodeID:          "runner",
		MachineType:     "e1-large-amd64",
		DurationSeconds: 9,
		IdempotencyKey:  "runner:compute:org-canvas",
	})
	require.NoError(t, err)

	var count int64
	require.NoError(t, db.Model(&models.WorkspaceUsageEvent{}).Where("canvas_run_id = ?", run.ID).Count(&count).Error)
	assert.Equal(t, int64(0), count)
}

func Test__RecordComputeUsage__LocalFleetCostIsZero(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)
	t.Cleanup(pricebook.Reset)
	pricebook.SetComputeRates(map[string]int64{"e1-large-amd64": 100})

	err := models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     requireExecutionRunID(t, execution),
		NodeExecutionID: uuid.New(),
		NodeID:          "runner",
		MachineType:     "e1-large-amd64",
		FleetID:         "local",
		DurationSeconds: 10,
	})
	require.NoError(t, err)

	event := requireUsageEventForRun(t, db, requireExecutionRunID(t, execution))
	assert.Equal(t, models.UsageKindCompute, event.UsageKind)
	assert.Equal(t, "local", event.FleetID)
	assert.Equal(t, int64(0), event.CostMicros)
}

func Test__RecordComputeUsage__WritesCatalogCost(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)
	t.Cleanup(pricebook.Reset)

	err := models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     requireExecutionRunID(t, execution),
		NodeExecutionID: uuid.New(),
		NodeID:          "runner",
		MachineType:     "e1-large-amd64",
		FleetID:         "e1-large-amd64",
		DurationSeconds: 3600,
		IdempotencyKey:  "runner:compute:priced-task",
	})
	require.NoError(t, err)

	event := requireUsageEventForRun(t, db, requireExecutionRunID(t, execution))
	assert.Equal(t, int64(3600)*pricebook.MicrosPerSecondE1Large, event.CostMicros)

	var updated models.FactoryWorkOrderExecution
	require.NoError(t, db.First(&updated, "id = ?", execution.ID).Error)
	assert.Equal(t, pricebook.MicrosToCents(int64(3600)*pricebook.MicrosPerSecondE1Large), updated.CostCents)
	assert.Equal(t, int64(3600), updated.DurationSeconds)
}

func Test__ListWorkOrderRunUsage__GroupsModelAndComputeForOneRun(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)
	execution := dispatchNamedOrder(t, r, factory, line, "Publish draft")
	runID := requireExecutionRunID(t, execution)

	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     runID,
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderAnthropic,
		Model:           "claude-sonnet-4-6",
		FundingSource:   models.UsageFundingSourceBYOK,
		InputTokens:     1_000_000,
		TotalTokens:     1_000_000,
	}))
	require.NoError(t, models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     runID,
		NodeExecutionID: uuid.New(),
		NodeID:          "runner",
		MachineType:     "e1-large-amd64",
		FleetID:         "e1-large-amd64",
		DurationSeconds: 90,
		IdempotencyKey:  "runner:compute:run-usage:" + uuid.New().String(),
	}))

	rows, total, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
	}, 50, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	assert.Equal(t, execution.ID, rows[0].WorkOrderExecutionID)
	assert.Equal(t, "Publish draft", rows[0].Title)
	assert.Equal(t, r.UserModel.GetEmail(), rows[0].UserEmail)
	assert.Equal(t, int64(1_000_000), rows[0].TotalTokens)
	assert.Equal(t, int64(90), rows[0].DurationSeconds)
	assert.Contains(t, rows[0].BYOKModels, "claude-sonnet-4-6")
	assert.Empty(t, rows[0].Models)
	assert.Contains(t, rows[0].MachineTypes, "e1-large-amd64")
	assert.Positive(t, rows[0].CostCents())
	assert.Positive(t, rows[0].BYOKCostCents())
}

func Test__ListWorkOrderRunUsage__HostedModelDoesNotMarkYourKeys(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)
	execution := dispatchNamedOrder(t, r, factory, line, "Hosted run")

	input := sonnetUsage(t, r, requireExecutionRunID(t, execution))
	input.FundingSource = models.UsageFundingSourceHosted
	require.NoError(t, models.RecordUsage(db, input))

	rows, total, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
	}, 50, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	assert.Contains(t, rows[0].Models, "claude-sonnet-4-6")
	assert.Empty(t, rows[0].BYOKModels)
	assert.Zero(t, rows[0].BYOKCostCents())
	assert.Positive(t, rows[0].HostedCostCents())
}

func Test__ListWorkOrderRunUsage__SplitsMixedFundingModels(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)
	execution := dispatchNamedOrder(t, r, factory, line, "Mixed run")
	runID := requireExecutionRunID(t, execution)

	hosted := sonnetUsage(t, r, runID)
	hosted.FundingSource = models.UsageFundingSourceHosted
	require.NoError(t, models.RecordUsage(db, hosted))

	byok := sonnetUsage(t, r, runID)
	byok.Model = "claude-opus-4-1"
	byok.FundingSource = models.UsageFundingSourceBYOK
	require.NoError(t, models.RecordUsage(db, byok))

	rows, _, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
	}, 50, 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, []string{"claude-sonnet-4-6"}, rows[0].Models)
	assert.Equal(t, []string{"claude-opus-4-1"}, rows[0].BYOKModels)
}

func Test__ListWorkOrderRunUsage__OmitsOtherFactoriesAndRowsWithoutExecution(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)
	kept := dispatchNamedOrder(t, r, factory, line, "Kept")
	other := dispatchWorkOrderExecution(t, r)

	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, requireExecutionRunID(t, kept))))
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, requireExecutionRunID(t, other))))

	run := startFactoryCanvasRun(t, r, factory.ID, nil)
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, run.ID)))

	rows, total, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
	}, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	assert.Equal(t, kept.ID, rows[0].WorkOrderExecutionID)
}

func Test__ListWorkOrderRunUsage__IncludesAnalysisWithoutExecution(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := createFactoryOrder(t, r)
	run := startFactoryCanvasRun(t, r, factory.ID, map[string]any{
		"type": "workOrder.created",
		"data": map[string]any{
			"workOrder": map[string]any{"id": order.ID.String()},
		},
	})
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, run.ID)))

	rows, total, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
	}, 50, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	assert.Equal(t, uuid.Nil, rows[0].WorkOrderExecutionID)
	assert.Equal(t, order.ID, rows[0].WorkOrderID)
	assert.Equal(t, int64(1_000_000), rows[0].TotalTokens)
	assert.Contains(t, rows[0].BYOKModels, "claude-sonnet-4-6")
	assert.Empty(t, rows[0].MachineTypes)
	assert.Empty(t, rows[0].UserName)
	assert.Empty(t, rows[0].UserEmail)
	assert.Nil(t, rows[0].UserID)
}

func TestCursorUsageKeepsFundingOwnerAfterReassignmentAndCleanup(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)
	owner := support.CreateUser(t, r, r.Organization.ID)
	order, err := factory.CreateWorkOrder(db, "Cursor run", "", &r.User, []uuid.UUID{owner.ID}, nil)
	require.NoError(t, err)
	execution := dispatchExistingOrder(t, db, line, order)
	runID := requireExecutionRunID(t, execution)
	node := models.CanvasNodeExecution{
		WorkflowID: line.Steps[0].AppID, NodeID: line.Steps[0].Entrypoint, RunID: runID, State: models.CanvasNodeExecutionStateFinished,
		Metadata: datatypes.NewJSONType(map[string]any{models.CursorFundingOwnerKey: owner.ID.String(), models.CursorResultKey: models.CursorExecutionResult{Model: "native/id", TotalTokens: 42, UsageMeasured: true, UsagePartial: true}}),
	}
	require.NoError(t, db.Omit("RootEventID", "EventID").Create(&node).Error)
	usage := models.WorkspaceUsageEventInput{
		OrganizationID: r.Organization.ID, CanvasRunID: runID, NodeExecutionID: node.ID, NodeID: node.NodeID,
		Provider: models.UsageProviderCursor, FundingSource: models.UsageFundingSourceSubscription, Model: "native/id", InputTokens: 42, IdempotencyKey: models.UsageIdempotencyKeyRunner,
	}
	require.NoError(t, models.RecordUsage(db, usage))
	require.NoError(t, models.RecordUsage(db, usage))
	require.NoError(t, models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID: r.Organization.ID, CanvasRunID: runID, NodeExecutionID: node.ID, NodeID: node.NodeID,
		MachineType: "e1-large-amd64", FleetID: "e1-large-amd64", DurationSeconds: 90,
	}))
	checkID := uuid.New()
	require.NoError(t, models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID: r.Organization.ID, CanvasRunID: runID, NodeExecutionID: checkID, NodeID: "check",
		MachineType: "e1-large-amd64", FleetID: "e1-large-amd64", DurationSeconds: 30,
	}))
	history, err := models.ListFactoryWorkOrderExecutionsByLineDispatchIDs(db, []uuid.UUID{execution.LineDispatchID})
	require.NoError(t, err)
	record := history[execution.LineDispatchID][0]
	require.True(t, record.UsageMeasured)
	require.True(t, record.UsagePartial)
	require.Equal(t, []string{"native/id"}, record.ExecutedModels)

	require.NoError(t, db.Delete(&node).Error)
	require.NoError(t, order.ReplaceAssignees(db, []uuid.UUID{r.User}))
	rows, total, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{OrganizationID: r.Organization.ID, FactoryID: &factory.ID}, 50, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	require.Equal(t, &owner.ID, rows[0].UserID)
	require.Equal(t, int64(42), rows[0].TotalTokens)
	require.Equal(t, int64(120), rows[0].DurationSeconds)
	require.Positive(t, rows[0].CostMicros)
	require.Equal(t, rows[0].CostMicros, rows[0].ComputeCostMicros())
	require.Contains(t, rows[0].Models, "native/id")
	filter := billingmodels.UsageReportFilter{OrganizationID: r.Organization.ID, FactoryID: &factory.ID, TaskOwnerID: &owner.ID}
	filtered, total, err := billingmodels.ListWorkOrderRunUsage(db, filter, 1, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Equal(t, rows, filtered)
	window := filter
	window.Since = time.Now().Add(time.Hour).Truncate(time.Second)
	require.NoError(t, db.Model(&models.WorkspaceUsageEvent{}).Where("node_execution_id = ?", checkID).
		UpdateColumn("occurred_at", window.Since).Error)
	filtered, total, err = billingmodels.ListWorkOrderRunUsage(db, window, 1, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, filtered, 1)
	require.Equal(t, &owner.ID, filtered[0].UserID)
	require.Equal(t, int64(30), filtered[0].DurationSeconds)
	require.Zero(t, filtered[0].TotalTokens)
	window.TaskOwnerID = &r.User
	filtered, total, err = billingmodels.ListWorkOrderRunUsage(db, window, 1, 0)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, filtered)

	report, err := billingmodels.SummarizeSpendingExplorer(db, filter, billingmodels.SpendingGroupByUser, "day")
	require.NoError(t, err)
	require.Len(t, report.Breakdown, 1)
	require.Equal(t, owner.ID.String(), report.Breakdown[0].ID)
	require.Equal(t, int64(42), report.Totals.TotalTokens)
	// The spending explorer attributes each event separately. The check
	// belongs to the task creator, while the Cursor runner used this owner.
	require.Equal(t, int64(90), report.Totals.DurationSeconds)
	conflict := models.CanvasNodeExecution{
		WorkflowID: node.WorkflowID, NodeID: node.NodeID, RunID: runID, State: models.CanvasNodeExecutionStateFinished,
		Metadata: datatypes.NewJSONType(map[string]any{models.CursorFundingOwnerKey: r.User.String()}),
	}
	require.NoError(t, db.Omit("RootEventID", "EventID").Create(&conflict).Error)
	// An old worker can write a compute-only event after the backfill without
	// sending the funding member. The database must still preserve attribution.
	require.NoError(t, db.Omit("FundingMemberID").Create(&models.WorkspaceUsageEvent{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: &factory.ID, WorkOrderID: &order.ID, WorkOrderExecutionID: &execution.ID,
		CanvasRunID: runID, NodeExecutionID: conflict.ID, NodeID: conflict.NodeID,
		Provider: models.UsageProviderRunner, UsageKind: models.UsageKindCompute, FundingSource: models.UsageFundingSourceHosted,
		Model: "e1-large-amd64", MachineType: "e1-large-amd64", FleetID: "e1-large-amd64", DurationSeconds: 15,
		IdempotencyKey: uuid.NewString(), OccurredAt: time.Now(),
	}).Error)
	require.NoError(t, db.Delete(&conflict).Error)
	filtered, total, err = billingmodels.ListWorkOrderRunUsage(db, filter, 1, 0)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, filtered)
}

func TestLegacyCursorUsageRecoversFundingFromTheMatchingLease(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	factory, line := setupFactoryLine(t, r)
	owner := support.CreateUser(t, r, r.Organization.ID)
	order, err := factory.CreateWorkOrder(db, "Legacy Cursor run", "", &r.User, []uuid.UUID{owner.ID}, nil)
	require.NoError(t, err)
	dispatched := dispatchExistingOrder(t, db, line, order)
	runID := requireExecutionRunID(t, dispatched)
	connection, _, err := models.BeginCursorLogin(db, r.Organization.ID, owner.ID, time.Now())
	require.NoError(t, err)
	fleet := &models.RunnerFleet{ID: uuid.New(), ScopeType: models.RunnerFleetScopeInstallation, Slug: support.RandomName("lease"), RunnerVersion: "dev"}
	require.NoError(t, db.Create(fleet).Error)
	task := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: r.Organization.ID, Backend: models.RunnerTaskBackendIntegrated,
		FleetID: fleet.ID, State: models.RunnerTaskStateSucceeded, QueuedAt: time.Now(),
	}
	require.NoError(t, db.Create(task).Error)
	makeNode := func() models.CanvasNodeExecution {
		t.Helper()
		node := models.CanvasNodeExecution{
			WorkflowID: line.Steps[0].AppID, NodeID: line.Steps[0].Entrypoint, RunID: runID, State: models.CanvasNodeExecutionStateFinished,
			Metadata: datatypes.NewJSONType(map[string]any{runner.ExecutionMetadataBrokerTaskID: task.ID.String()}),
		}
		require.NoError(t, db.Omit("RootEventID", "EventID").Create(&node).Error)
		return node
	}
	node, wrongNode := makeNode(), makeNode()
	require.NoError(t, models.ReserveCursorRunLease(db, models.FactoryCursorRunLease{
		ExecutionID: node.ID, FactoryID: factory.ID, WorkOrderID: order.ID, OwnerUserID: owner.ID, AssignedAt: time.Now(),
		ConnectionID: connection.ID, CredentialVersion: make([]byte, 32), Model: "native",
	}, task.ID, fleet.RunnerVersion))
	insertUsage := func(node models.CanvasNodeExecution) uuid.UUID {
		t.Helper()
		event := &models.WorkspaceUsageEvent{
			ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: &factory.ID, WorkOrderID: &order.ID, WorkOrderExecutionID: &dispatched.ID,
			CanvasRunID: runID, NodeExecutionID: node.ID, NodeID: node.NodeID, Provider: models.UsageProviderCursor,
			UsageKind: models.UsageKindModel, FundingSource: models.UsageFundingSourceSubscription, Model: "native",
			IdempotencyKey: uuid.NewString(), OccurredAt: time.Now(),
		}
		require.NoError(t, db.Omit("FundingMemberID").Create(event).Error)
		return event.ID
	}
	member := func(id uuid.UUID) *uuid.UUID {
		t.Helper()
		var event models.WorkspaceUsageEvent
		require.NoError(t, db.First(&event, "id = ?", id).Error)
		return event.FundingMemberID
	}
	known, unknown := insertUsage(node), insertUsage(wrongNode)
	require.Equal(t, &owner.ID, member(known))
	require.Nil(t, member(unknown))
	// Simulate a row written before the usage trigger was installed.
	require.NoError(t, db.Model(&models.WorkspaceUsageEvent{}).Where("id = ?", known).UpdateColumn("funding_member_id", nil).Error)
	backfill, err := os.ReadFile("../../../db/data_migrations/20261218053625_backfill-cursor-funding.up.sql")
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, db.Exec(string(backfill)).Error)
	}
	require.Equal(t, &owner.ID, member(known))
	require.Nil(t, member(unknown))
	require.NoError(t, models.ReleaseFinishedCursorRunLeases(db, 100))
	lease, err := models.FindCursorRunLease(db, task.ID)
	require.NoError(t, err)
	require.Nil(t, lease)
	// An older worker can save its stale metadata after lease cleanup.
	require.NoError(t, db.Model(&node).UpdateColumn("metadata", node.Metadata).Error)
	require.Equal(t, &owner.ID, member(insertUsage(node)))
}

func TestHistoricalCursorComputeWithoutFundingEvidenceStaysUnattributed(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)
	appID := line.Steps[0].AppID
	owner := support.CreateUser(t, r, r.Organization.ID)
	order, err := factory.CreateWorkOrder(db, "Historical compute", "", &r.User, []uuid.UUID{owner.ID}, nil)
	require.NoError(t, err)
	execution := dispatchExistingOrder(t, db, line, order)
	runID := requireExecutionRunID(t, execution)
	live, err := models.FindLiveCanvasVersionInTransaction(db, appID)
	require.NoError(t, err)
	const nodeID = "agent"
	live.Nodes = append(live.Nodes, models.Node{
		ID: nodeID, Type: models.NodeTypeComponent,
		Ref: models.NodeRef{Component: &models.ComponentRef{Name: models.CursorRunnerComponent}},
	})
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		version, err := models.CreateCommitVersionWithSpecInTransaction(tx, appID, r.User, "Add Grok Build", live.Nodes, live.Edges)
		if err != nil {
			return err
		}
		return tx.Model(&models.CanvasRun{}).Where("id = ?", runID).UpdateColumn("version_id", version.ID).Error
	}))
	nodeExecutionID := uuid.New()
	require.NoError(t, models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID: r.Organization.ID, CanvasRunID: runID, NodeExecutionID: nodeExecutionID, NodeID: nodeID,
		MachineType: "e1-large-amd64", FleetID: "e1-large-amd64", DurationSeconds: 90,
	}))
	require.NoError(t, order.ReplaceAssignees(db, []uuid.UUID{r.User}))
	filter := billingmodels.UsageReportFilter{OrganizationID: r.Organization.ID, FactoryID: &factory.ID}
	assertUnattributed := func() {
		t.Helper()
		rows, total, err := billingmodels.ListWorkOrderRunUsage(db, filter, 1, 0)
		require.NoError(t, err)
		require.Equal(t, int64(1), total)
		require.Len(t, rows, 1)
		require.Nil(t, rows[0].UserID)
		require.Equal(t, int64(90), rows[0].DurationSeconds)
	}
	assertUnattributed()

	// Simulate compute recorded before the database captured the component.
	require.NoError(t, db.Model(&models.WorkspaceUsageEvent{}).Where("node_execution_id = ?", nodeExecutionID).
		UpdateColumn("unattributed_cursor_compute", false).Error)
	backfill, err := os.ReadFile("../../../db/data_migrations/20261218080951_backfill-cursor-compute-attribution.up.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(backfill)).Error)
	run, err := models.FindUnscopedCanvasRun(db, runID)
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := run.DeleteChain(tx)
		return err
	}))
	assertUnattributed()
	filter.TaskOwnerID = &r.User
	rows, total, err := billingmodels.ListWorkOrderRunUsage(db, filter, 1, 0)
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, rows)
}

func TestHistoricalCursorUsageKeepsModelAndComputeTogetherWithoutAnOwner(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)
	owner := support.CreateUser(t, r, r.Organization.ID)
	order, err := factory.CreateWorkOrder(db, "Historical run", "", &r.User, []uuid.UUID{owner.ID}, nil)
	require.NoError(t, err)
	execution := dispatchExistingOrder(t, db, line, order)
	runID := requireExecutionRunID(t, execution)
	nodeID := uuid.New()
	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID: r.Organization.ID, CanvasRunID: runID, NodeExecutionID: nodeID, NodeID: "prompt",
		Provider: models.UsageProviderCursor, FundingSource: models.UsageFundingSourceSubscription,
		Model: "composer-2", InputTokens: 42,
	}))
	require.NoError(t, models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID: r.Organization.ID, CanvasRunID: runID, NodeExecutionID: nodeID, NodeID: "prompt",
		MachineType: "e1-large-amd64", FleetID: "e1-large-amd64", DurationSeconds: 90,
	}))
	require.NoError(t, order.ReplaceAssignees(db, []uuid.UUID{r.User}))

	filter := billingmodels.UsageReportFilter{OrganizationID: r.Organization.ID, FactoryID: &factory.ID}
	rows, total, err := billingmodels.ListWorkOrderRunUsage(db, filter, 1, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	assert.Nil(t, rows[0].UserID)
	assert.Equal(t, int64(42), rows[0].TotalTokens)
	assert.Equal(t, int64(90), rows[0].DurationSeconds)
	all, err := billingmodels.ListAllWorkOrderRunUsage(db, filter)
	require.NoError(t, err)
	assert.Equal(t, rows, all)

	filter.TaskOwnerID = &r.User
	compute, _, err := billingmodels.SummarizeComputeUsage(db, filter)
	require.NoError(t, err)
	assert.Zero(t, compute.DurationSeconds)
}

func TestCursorReportsPreserveNativeModelIDs(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	execution := dispatchWorkOrderExecution(t, r)
	runID := requireExecutionRunID(t, execution)
	for _, model := range []string{"custom/composer", "composer"} {
		require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
			OrganizationID: r.Organization.ID, CanvasRunID: runID, NodeExecutionID: uuid.New(), NodeID: "prompt",
			Provider: models.UsageProviderCursor, FundingSource: models.UsageFundingSourceSubscription,
			Model: model, InputTokens: 10,
		}))
	}
	filter := billingmodels.UsageReportFilter{OrganizationID: r.Organization.ID, FactoryID: &execution.FactoryID}
	rows, err := billingmodels.ListAllWorkOrderRunUsage(db, filter)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.ElementsMatch(t, []string{"custom/composer", "composer"}, rows[0].Models)
	catalogs, err := billingmodels.ListSpendingFilterCatalogs(db, filter)
	require.NoError(t, err)
	assert.Contains(t, catalogs.Models, billingmodels.SpendingCatalogItem{ID: "cursor/custom/composer", Label: "custom/composer"})
	assert.Equal(t, "custom/composer", billingmodels.SpendingBreakdownLabel("cursor/custom/composer", billingmodels.SpendingCatalogs{}, billingmodels.SpendingGroupByModel))
}

func Test__ListWorkOrderRunUsage__NamesTheFirstAssigneeNotTheCreator(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)
	assignee := support.CreateUser(t, r, r.Organization.ID)

	order, err := factory.CreateWorkOrder(db, "Assigned run", "", &r.User, []uuid.UUID{assignee.ID}, nil)
	require.NoError(t, err)
	execution := dispatchExistingOrder(t, db, line, order)
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, requireExecutionRunID(t, execution))))

	rows, total, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
	}, 50, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].UserID)
	assert.Equal(t, assignee.ID, *rows[0].UserID)
	assert.Equal(t, assignee.Name, rows[0].UserName)
	assert.Equal(t, assignee.GetEmail(), rows[0].UserEmail)
	assert.NotEqual(t, r.UserModel.GetEmail(), rows[0].UserEmail)
}

func Test__ListWorkOrderRunUsage__NamesTheEarliestAssignee(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)
	first := support.CreateUser(t, r, r.Organization.ID)
	second := support.CreateUser(t, r, r.Organization.ID)

	order, err := factory.CreateWorkOrder(db, "Two owners", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, order.ReplaceAssignees(db, []uuid.UUID{second.ID, first.ID}))
	earlier := time.Now().Add(-time.Hour)
	require.NoError(t, db.Model(&models.FactoryWorkOrderAssignee{}).
		Where("work_order_id = ? AND user_id = ?", order.ID, first.ID).
		Update("created_at", earlier).Error)

	execution := dispatchExistingOrder(t, db, line, order)
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, requireExecutionRunID(t, execution))))

	rows, total, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
	}, 50, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].UserID)
	assert.Equal(t, first.ID, *rows[0].UserID)
	assert.Equal(t, first.Name, rows[0].UserName)
}

func Test__ListWorkOrderRunUsage__KeepsAnalysisApartFromLineExecution(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)
	execution := dispatchNamedOrder(t, r, factory, line, "Ship it")
	order, err := factory.FindWorkOrder(db, execution.WorkOrderID)
	require.NoError(t, err)

	analysis := startFactoryCanvasRun(t, r, factory.ID, map[string]any{
		"type": "workOrder.created",
		"data": map[string]any{
			"workOrder": map[string]any{"id": order.ID.String()},
		},
	})
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, analysis.ID)))
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, requireExecutionRunID(t, execution))))

	rows, total, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
	}, 50, 0)
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, rows, 2)

	var analysisRow, executionRow *billingmodels.WorkOrderRunUsage
	for i := range rows {
		if rows[i].WorkOrderExecutionID == uuid.Nil {
			analysisRow = &rows[i]
			continue
		}
		executionRow = &rows[i]
	}
	require.NotNil(t, analysisRow)
	require.NotNil(t, executionRow)
	assert.Equal(t, order.ID, analysisRow.WorkOrderID)
	assert.Equal(t, execution.ID, executionRow.WorkOrderExecutionID)
	assert.Equal(t, order.ID, executionRow.WorkOrderID)
}

func Test__ListWorkOrderRunUsage__KeepsAnalysisRunsApart(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, order := createFactoryOrder(t, r)
	event := map[string]any{
		"type": "workOrder.created",
		"data": map[string]any{
			"workOrder": map[string]any{"id": order.ID.String()},
		},
	}
	firstRun := startFactoryCanvasRun(t, r, factory.ID, event)
	secondRun := startFactoryCanvasRun(t, r, factory.ID, event)

	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, firstRun.ID)))
	second := sonnetUsage(t, r, secondRun.ID)
	second.InputTokens = 500_000
	second.TotalTokens = 500_000
	require.NoError(t, models.RecordUsage(db, second))

	rows, total, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
	}, 50, 0)
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, rows, 2)
	assert.Equal(t, uuid.Nil, rows[0].WorkOrderExecutionID)
	assert.Equal(t, uuid.Nil, rows[1].WorkOrderExecutionID)
	assert.Equal(t, order.ID, rows[0].WorkOrderID)
	assert.Equal(t, order.ID, rows[1].WorkOrderID)

	tokens := []int64{rows[0].TotalTokens, rows[1].TotalTokens}
	assert.ElementsMatch(t, []int64{1_000_000, 500_000}, tokens)
}

func Test__CreateWorkOrder__AttachesPriorCanvasUsage(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	run := startFactoryCanvasRun(t, r, factory.ID, nil)
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, run.ID)))

	event := requireUsageEventForRun(t, db, run.ID)
	assert.Nil(t, event.WorkOrderID)

	order, err := factory.CreateWorkOrder(db, "From intake", "", &r.User, nil, &run.ID)
	require.NoError(t, err)

	event = requireUsageEventForRun(t, db, run.ID)
	require.NotNil(t, event.WorkOrderID)
	assert.Equal(t, order.ID, *event.WorkOrderID)
	assert.Nil(t, event.WorkOrderExecutionID)

	rows, total, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
	}, 50, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	assert.Equal(t, order.ID, rows[0].WorkOrderID)
	assert.Equal(t, uuid.Nil, rows[0].WorkOrderExecutionID)
	assert.Equal(t, int64(1_000_000), rows[0].TotalTokens)
}

func Test__ListWorkOrderRunUsage__PaginatesAndRespectsWindow(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)
	now := time.Now()

	first := dispatchNamedOrder(t, r, factory, line, "First")
	second := dispatchNamedOrder(t, r, factory, line, "Second")
	outside := dispatchNamedOrder(t, r, factory, line, "Outside")

	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, requireExecutionRunID(t, first))))
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, requireExecutionRunID(t, second))))
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, requireExecutionRunID(t, outside))))

	require.NoError(t, db.Model(&models.WorkspaceUsageEvent{}).
		Where("work_order_execution_id = ?", first.ID).
		Update("occurred_at", now.Add(-2*time.Hour)).Error)
	require.NoError(t, db.Model(&models.WorkspaceUsageEvent{}).
		Where("work_order_execution_id = ?", second.ID).
		Update("occurred_at", now.Add(-time.Hour)).Error)
	require.NoError(t, db.Model(&models.WorkspaceUsageEvent{}).
		Where("work_order_execution_id = ?", outside.ID).
		Update("occurred_at", now.Add(-48*time.Hour)).Error)

	filter := billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
		Since:          now.Add(-24 * time.Hour),
		Until:          now,
	}
	page, total, err := billingmodels.ListWorkOrderRunUsage(db, filter, 1, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	require.Len(t, page, 1)
	assert.Equal(t, second.ID, page[0].WorkOrderExecutionID)

	rest, _, err := billingmodels.ListWorkOrderRunUsage(db, filter, 1, 1)
	require.NoError(t, err)
	require.Len(t, rest, 1)
	assert.Equal(t, first.ID, rest[0].WorkOrderExecutionID)
}

func Test__ListAllWorkOrderRunUsage__IncludesRowsOutsideThirtyDayWindow(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)

	recent := dispatchNamedOrder(t, r, factory, line, "Recent")
	old := dispatchNamedOrder(t, r, factory, line, "Old")

	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, requireExecutionRunID(t, recent))))
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, requireExecutionRunID(t, old))))

	now := time.Now()
	// A row from well outside any table window (default 30 days, max 366).
	require.NoError(t, db.Model(&models.WorkspaceUsageEvent{}).
		Where("work_order_execution_id = ?", old.ID).
		Update("occurred_at", now.AddDate(-1, 0, -1)).Error)

	// The paginated, windowed list omits the old row.
	windowed, total, err := billingmodels.ListWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
		Since:          now.AddDate(0, 0, -30),
		Until:          now.Add(time.Minute),
	}, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, windowed, 1)
	assert.Equal(t, recent.ID, windowed[0].WorkOrderExecutionID)

	// The unbounded export list returns both, ledger-order, with no limit.
	all, err := billingmodels.ListAllWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
		Since:          now.AddDate(0, 0, -30),
		Until:          now.Add(time.Minute),
	})
	require.NoError(t, err)
	require.Len(t, all, 2)
	ids := []uuid.UUID{all[0].WorkOrderExecutionID, all[1].WorkOrderExecutionID}
	assert.ElementsMatch(t, []uuid.UUID{recent.ID, old.ID}, ids)
}

func Test__ListAllWorkOrderRunUsage__OmitsOtherFactories(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, line := setupFactoryLine(t, r)
	kept := dispatchNamedOrder(t, r, factory, line, "Kept")
	other := dispatchWorkOrderExecution(t, r)

	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, requireExecutionRunID(t, kept))))
	require.NoError(t, models.RecordUsage(db, sonnetUsage(t, r, requireExecutionRunID(t, other))))

	rows, err := billingmodels.ListAllWorkOrderRunUsage(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		FactoryID:      &factory.ID,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, kept.ID, rows[0].WorkOrderExecutionID)
}

func setupFactoryLine(t *testing.T, r *support.ResourceRegistry) (*models.Factory, *models.FactoryLine) {
	t.Helper()
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	line, err := factory.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "build", "start")
	require.NoError(t, line.Update(db, nil, []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry},
	}, nil))
	return factory, line
}

func dispatchNamedOrder(
	t *testing.T,
	r *support.ResourceRegistry,
	factory *models.Factory,
	line *models.FactoryLine,
	title string,
) *models.FactoryWorkOrderExecution {
	t.Helper()
	db := database.DB(t.Context())
	order, err := factory.CreateWorkOrder(db, title, "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	return dispatchExistingOrder(t, db, line, order)
}

func dispatchExistingOrder(
	t *testing.T,
	db *gorm.DB,
	line *models.FactoryLine,
	order *models.FactoryWorkOrder,
) *models.FactoryWorkOrderExecution {
	t.Helper()
	var execution *models.FactoryWorkOrderExecution
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, result, dispatchErr := line.Dispatch(tx, order)
		if dispatchErr != nil {
			return dispatchErr
		}
		execution = result.Execution
		return nil
	}))
	require.NotNil(t, execution)
	return execution
}
