package models_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestValidateSpendingReportWindow(t *testing.T) {
	start := time.Now().AddDate(0, 0, -30)
	end := time.Now()
	require.NoError(t, billingmodels.ValidateSpendingReportWindow(start, end))

	err := billingmodels.ValidateSpendingReportWindow(end, start)
	require.Error(t, err)

	err = billingmodels.ValidateSpendingReportWindow(start, start.AddDate(0, 0, 400))
	require.Error(t, err)
}

func TestSummarizeSpendingKPITotalsAndExplorer(t *testing.T) {
	r := support.Setup(t)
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

	require.NotNil(t, execution.RunID)
	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     *execution.RunID,
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderOpenAI,
		Model:           "gpt-4o",
		FundingSource:   models.UsageFundingSourceHosted,
		InputTokens:     1000,
		TotalTokens:     1000,
	}))
	require.NoError(t, models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     *execution.RunID,
		NodeExecutionID: uuid.New(),
		NodeID:          "runner",
		MachineType:     "e1-tiny-amd64",
		FleetID:         "e1-tiny-amd64",
		DurationSeconds: 30,
		IdempotencyKey:  "runner:compute:spending-report",
	}))

	since := time.Now().AddDate(0, 0, -7)
	until := time.Now().Add(time.Hour)
	filter := billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		Since:          since,
		Until:          until,
	}

	kpi, err := billingmodels.SummarizeSpendingKPITotals(db, filter)
	require.NoError(t, err)
	assert.Equal(t, int64(1000), kpi.TotalTokens)
	assert.Equal(t, int64(30), kpi.DurationSeconds)
	assert.Positive(t, kpi.CostMicros)
	assert.Positive(t, kpi.HostedCostMicros)

	modelFilter := filter
	modelFilter.UsageKind = models.UsageKindModel
	modelFilter.FactoryID = &factory.ID
	explorer, err := billingmodels.SummarizeSpendingExplorer(db, modelFilter, billingmodels.SpendingGroupByWorkspace, billingmodels.SpendingTimeGrainDay)
	require.NoError(t, err)
	assert.Equal(t, int64(1000), explorer.Totals.TotalTokens)
	require.NotEmpty(t, explorer.Breakdown)
	assert.Equal(t, factory.ID.String(), explorer.Breakdown[0].ID)
	require.NotEmpty(t, explorer.Series)

	catalogs, err := billingmodels.ListSpendingFilterCatalogs(db, filter)
	require.NoError(t, err)
	require.Len(t, catalogs.Workspaces, 1)
	assert.Equal(t, factory.Name, catalogs.Workspaces[0].Label)
	require.Len(t, catalogs.Users, 1)
	assert.Equal(t, r.UserModel.Name, catalogs.Users[0].Label)
}

func TestSummarizeSpendingKPITotals__IncludesCancelledCanvasRun(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(db, "Canceled run", "", &r.User, []uuid.UUID{r.User}, nil)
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
	require.NotNil(t, execution.RunID)

	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     *execution.RunID,
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderOpenAI,
		Model:           "gpt-4o",
		FundingSource:   models.UsageFundingSourceHosted,
		InputTokens:     2500,
		TotalTokens:     2500,
	}))
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", *execution.RunID).Updates(map[string]any{
		"state":  models.CanvasRunStateFinished,
		"result": models.CanvasRunResultCancelled,
	}).Error)

	kpi, err := billingmodels.SummarizeSpendingKPITotals(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		Since:          time.Now().AddDate(0, 0, -7),
		Until:          time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2500), kpi.TotalTokens)
	assert.Positive(t, kpi.CostMicros)
}

func TestSummarizeSpendingKPITotalsIgnoresFactoryFilter(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	recordFactoryUsage := func(factory *models.Factory, tokens int64, idempotencySuffix string) {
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

		require.NotNil(t, execution.RunID)
		require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
			OrganizationID:  r.Organization.ID,
			CanvasRunID:     *execution.RunID,
			NodeExecutionID: uuid.New(),
			NodeID:          "prompt",
			Provider:        models.UsageProviderOpenAI,
			Model:           "gpt-4o",
			InputTokens:     tokens,
			TotalTokens:     tokens,
			IdempotencyKey:  "spending-kpi-model:" + idempotencySuffix,
		}))
	}

	factoryA, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory-a"), "", "")
	require.NoError(t, err)
	factoryB, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory-b"), "", "")
	require.NoError(t, err)

	recordFactoryUsage(factoryA, 1000, factoryA.ID.String())
	recordFactoryUsage(factoryB, 4000, factoryB.ID.String())

	since := time.Now().AddDate(0, 0, -7)
	until := time.Now().Add(time.Hour)
	windowFilter := billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		Since:          since,
		Until:          until,
	}

	kpi, err := billingmodels.SummarizeSpendingKPITotals(db, windowFilter)
	require.NoError(t, err)
	assert.Equal(t, int64(5000), kpi.TotalTokens)

	filtered := windowFilter
	filtered.FactoryID = &factoryA.ID
	filtered.UsageKind = models.UsageKindModel
	explorer, err := billingmodels.SummarizeSpendingExplorer(db, filtered, billingmodels.SpendingGroupByWorkspace, billingmodels.SpendingTimeGrainDay)
	require.NoError(t, err)
	assert.Equal(t, int64(1000), explorer.Totals.TotalTokens)
}

func TestSummarizeSpendingExplorerFiltersByTaskOwner(t *testing.T) {
	r := support.Setup(t)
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

	require.NotNil(t, execution.RunID)
	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     *execution.RunID,
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderOpenAI,
		Model:           "gpt-4o",
		InputTokens:     500,
		TotalTokens:     500,
	}))

	since := time.Now().AddDate(0, 0, -1)
	until := time.Now().Add(time.Hour)
	filter := billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		Since:          since,
		Until:          until,
		UsageKind:      models.UsageKindModel,
		TaskOwnerID:    &r.User,
	}

	explorer, err := billingmodels.SummarizeSpendingExplorer(db, filter, billingmodels.SpendingGroupByUser, billingmodels.SpendingTimeGrainDay)
	require.NoError(t, err)
	require.Len(t, explorer.Breakdown, 1)
	assert.Equal(t, r.User.String(), explorer.Breakdown[0].ID)
}

func TestSpendingModelDisplayName(t *testing.T) {
	allowlist := []string{"claude-haiku-4-5", "claude-opus-4-6", "claude-sonnet-4-6"}

	assert.Equal(t, "claude-sonnet-4-6", billingmodels.SpendingModelDisplayName("sonnet", allowlist))
	assert.Equal(t, "claude-opus-4-6", billingmodels.SpendingModelDisplayName("opus", allowlist))
	assert.Equal(t, "claude-sonnet-4-6", billingmodels.SpendingModelDisplayName("claude-sonnet-4-6", allowlist))
	assert.Equal(t, "claude-sonnet-4-6", billingmodels.SpendingModelDisplayName("sonnet", []string{"anthropic/claude-sonnet-4-6"}))
	assert.Equal(t, "claude-opus-4-6", billingmodels.SpendingModelDisplayName("opus", []string{"anthropic/claude-opus-4-6", "anthropic/claude-sonnet-4-6"}))
	assert.Equal(t, "gpt-4o", billingmodels.SpendingModelDisplayName("gpt-4o", nil))
	assert.Equal(t, "claude-sonnet-4-6", billingmodels.SpendingModelDisplayName("sonnet", nil))
	assert.Equal(t, "claude-sonnet-4-6", billingmodels.SpendingModelDisplayName("sonnet", []string{"sonnet"}))
	assert.Equal(t, "x-ai/grok-4.6", billingmodels.SpendingModelDisplayName("openrouter/x-ai/grok-4.6", nil))
	assert.Equal(t, "x-ai/grok-4.6", billingmodels.SpendingModelDisplayName("x-ai/grok-4.6", nil))
	assert.Equal(t, "anthropic/claude-sonnet-4-6", billingmodels.SpendingModelDisplayName("openrouter/openrouter/anthropic/claude-sonnet-4-6", nil))
	assert.Equal(t, "openrouter/free", billingmodels.SpendingModelDisplayName("openrouter/free", nil))
}

func TestSpendingBreakdownLabelUsesFundingSourceNames(t *testing.T) {
	assert.Equal(t, "SuperPlane-hosted", billingmodels.SpendingBreakdownLabel("hosted", billingmodels.SpendingCatalogs{}, billingmodels.SpendingGroupByFundingSource))
	assert.Equal(t, "Bring your own key", billingmodels.SpendingBreakdownLabel("byok", billingmodels.SpendingCatalogs{}, billingmodels.SpendingGroupByFundingSource))
	assert.Equal(t, "ChatGPT subscription", billingmodels.SpendingBreakdownLabel("subscription", billingmodels.SpendingCatalogs{}, billingmodels.SpendingGroupByFundingSource))
	assert.Equal(t, "Grok Build subscription", billingmodels.SpendingBreakdownLabel("cursor_subscription", billingmodels.SpendingCatalogs{}, billingmodels.SpendingGroupByFundingSource))
}

func TestSpendingBreakdownLabelStripsOpenRouterPrefix(t *testing.T) {
	assert.Equal(t, "x-ai/grok-4.6", billingmodels.SpendingBreakdownLabel("openrouter/x-ai/grok-4.6", billingmodels.SpendingCatalogs{}, billingmodels.SpendingGroupByModel))
	assert.Equal(t, "x-ai/grok-4.6", billingmodels.SpendingBreakdownLabel("openrouter/openrouter/x-ai/grok-4.6", billingmodels.SpendingCatalogs{}, billingmodels.SpendingGroupByModel))
	assert.Equal(t, "openrouter/free", billingmodels.SpendingBreakdownLabel("openrouter/openrouter/free", billingmodels.SpendingCatalogs{}, billingmodels.SpendingGroupByModel))
}

func TestParseUsageFundingSource(t *testing.T) {
	hosted, err := models.ParseUsageFundingSource("Hosted")
	require.NoError(t, err)
	assert.Equal(t, models.UsageFundingSourceHosted, hosted)

	byok, err := models.ParseUsageFundingSource("byok")
	require.NoError(t, err)
	assert.Equal(t, models.UsageFundingSourceBYOK, byok)

	subscription, err := models.ParseUsageFundingSource("subscription")
	require.NoError(t, err)
	assert.Equal(t, models.UsageFundingSourceSubscription, subscription)

	_, err = models.ParseUsageFundingSource("")
	require.Error(t, err)
	_, err = models.ParseUsageFundingSource("wallet")
	require.Error(t, err)
}

func TestSummarizeSpendingExplorerSplitsHostedAndBYOK(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, runID := dispatchSpendingFactoryRun(t, r, db)
	byokMicros := int64(2_500_000)

	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     runID,
		NodeExecutionID: uuid.New(),
		NodeID:          "hosted-prompt",
		Provider:        models.UsageProviderOpenAI,
		Model:           "gpt-4o",
		FundingSource:   models.UsageFundingSourceHosted,
		InputTokens:     1000,
		TotalTokens:     1000,
		IdempotencyKey:  "spending-split-hosted:" + factory.ID.String(),
	}))
	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     runID,
		NodeExecutionID: uuid.New(),
		NodeID:          "byok-prompt",
		Provider:        models.UsageProviderOpenAI,
		Model:           "gpt-4o",
		FundingSource:   models.UsageFundingSourceBYOK,
		InputTokens:     400,
		TotalTokens:     400,
		CostMicros:      &byokMicros,
		IdempotencyKey:  "spending-split-byok:" + factory.ID.String(),
	}))
	require.NoError(t, models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     runID,
		NodeExecutionID: uuid.New(),
		NodeID:          "runner",
		MachineType:     "e1-tiny-amd64",
		FleetID:         "e1-tiny-amd64",
		DurationSeconds: 30,
		IdempotencyKey:  "spending-split-compute:" + factory.ID.String(),
	}))

	since := time.Now().AddDate(0, 0, -7)
	until := time.Now().Add(time.Hour)
	window := billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		Since:          since,
		Until:          until,
	}

	kpi, err := billingmodels.SummarizeSpendingKPITotals(db, window)
	require.NoError(t, err)
	assert.Equal(t, int64(1400), kpi.TotalTokens)
	assert.Equal(t, int64(30), kpi.DurationSeconds)
	assert.Equal(t, byokMicros, kpi.BYOKCostMicros)
	assert.Equal(t, kpi.CostMicros-kpi.BYOKCostMicros, kpi.HostedCostMicros)
	assert.Positive(t, kpi.HostedCostMicros)

	modelFilter := window
	modelFilter.UsageKind = models.UsageKindModel
	grouped, err := billingmodels.SummarizeSpendingExplorer(db, modelFilter, billingmodels.SpendingGroupByFundingSource, billingmodels.SpendingTimeGrainDay)
	require.NoError(t, err)
	assert.Equal(t, int64(1400), grouped.Totals.TotalTokens)
	assert.Equal(t, byokMicros, grouped.Totals.BYOKCostMicros)
	assert.Equal(t, grouped.Totals.CostMicros-grouped.Totals.BYOKCostMicros, grouped.Totals.HostedCostMicros)
	assert.Positive(t, grouped.Totals.HostedCostMicros)
	assert.Greater(t, kpi.HostedCostMicros, grouped.Totals.HostedCostMicros)
	require.Len(t, grouped.Breakdown, 2)
	assert.ElementsMatch(t, []string{models.UsageFundingSourceHosted, models.UsageFundingSourceBYOK}, []string{
		grouped.Breakdown[0].ID,
		grouped.Breakdown[1].ID,
	})
	assert.Equal(t, "SuperPlane-hosted", billingmodels.SpendingBreakdownLabel(models.UsageFundingSourceHosted, billingmodels.SpendingCatalogs{}, billingmodels.SpendingGroupByFundingSource))
	assert.Equal(t, "Bring your own key", billingmodels.SpendingBreakdownLabel(models.UsageFundingSourceBYOK, billingmodels.SpendingCatalogs{}, billingmodels.SpendingGroupByFundingSource))

	byokFilter := modelFilter
	byokFilter.FundingSource = models.UsageFundingSourceBYOK
	byokExplorer, err := billingmodels.SummarizeSpendingExplorer(db, byokFilter, billingmodels.SpendingGroupByFundingSource, billingmodels.SpendingTimeGrainDay)
	require.NoError(t, err)
	assert.Equal(t, int64(400), byokExplorer.Totals.TotalTokens)
	assert.Equal(t, byokMicros, byokExplorer.Totals.BYOKCostMicros)
	assert.Equal(t, int64(0), byokExplorer.Totals.HostedCostMicros)
	require.Len(t, byokExplorer.Breakdown, 1)
	assert.Equal(t, models.UsageFundingSourceBYOK, byokExplorer.Breakdown[0].ID)
}

func TestSummarizeSpendingExplorerTreatsBlankFundingSourceAsBYOK(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, runID := dispatchSpendingFactoryRun(t, r, db)
	byokMicros := int64(2_500_000)

	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     runID,
		NodeExecutionID: uuid.New(),
		NodeID:          "blank-source",
		Provider:        models.UsageProviderOpenAI,
		Model:           "gpt-4o",
		FundingSource:   models.UsageFundingSourceBYOK,
		InputTokens:     400,
		TotalTokens:     400,
		CostMicros:      &byokMicros,
		IdempotencyKey:  "spending-blank-source:" + factory.ID.String(),
	}))
	require.NoError(t, db.Model(&models.WorkspaceUsageEvent{}).
		Where("idempotency_key = ?", "spending-blank-source:"+factory.ID.String()).
		Updates(map[string]any{"funding_source": ""}).Error)

	since := time.Now().AddDate(0, 0, -7)
	until := time.Now().Add(time.Hour)
	filter := billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		Since:          since,
		Until:          until,
		UsageKind:      models.UsageKindModel,
	}

	grouped, err := billingmodels.SummarizeSpendingExplorer(db, filter, billingmodels.SpendingGroupByFundingSource, billingmodels.SpendingTimeGrainDay)
	require.NoError(t, err)
	require.Len(t, grouped.Breakdown, 1)
	assert.Equal(t, models.UsageFundingSourceBYOK, grouped.Breakdown[0].ID)
	assert.Equal(t, byokMicros, grouped.Totals.BYOKCostMicros)

	filter.FundingSource = models.UsageFundingSourceBYOK
	byokExplorer, err := billingmodels.SummarizeSpendingExplorer(db, filter, billingmodels.SpendingGroupByFundingSource, billingmodels.SpendingTimeGrainDay)
	require.NoError(t, err)
	assert.Equal(t, int64(400), byokExplorer.Totals.TotalTokens)
	require.Len(t, byokExplorer.Breakdown, 1)

	filter.FundingSource = models.UsageFundingSourceHosted
	hostedExplorer, err := billingmodels.SummarizeSpendingExplorer(db, filter, billingmodels.SpendingGroupByFundingSource, billingmodels.SpendingTimeGrainDay)
	require.NoError(t, err)
	assert.Equal(t, int64(0), hostedExplorer.Totals.TotalTokens)
	assert.Empty(t, hostedExplorer.Breakdown)
}

func TestSummarizeSpendingExplorerSeparatesCursorSubscription(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, runID := dispatchSpendingFactoryRun(t, r, db)

	record := func(provider, model, key string) {
		require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
			OrganizationID:  r.Organization.ID,
			CanvasRunID:     runID,
			NodeExecutionID: uuid.New(),
			NodeID:          key,
			Provider:        provider,
			Model:           model,
			FundingSource:   models.UsageFundingSourceSubscription,
			InputTokens:     100,
			CacheReadTokens: 40,
			OutputTokens:    20,
			ReasoningTokens: 5,
			IdempotencyKey:  key + ":" + factory.ID.String(),
		}))
	}
	record(models.UsageProviderCursor, "composer-2", "cursor-run")
	record(models.UsageProviderCursor, "composer-2", "cursor-run")
	record(models.UsageProviderOpenAI, "gpt-5.5", "codex-run")

	filter := billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		Since:          time.Now().AddDate(0, 0, -7),
		Until:          time.Now().Add(time.Hour),
		UsageKind:      models.UsageKindModel,
	}
	grouped, err := billingmodels.SummarizeSpendingExplorer(db, filter, billingmodels.SpendingGroupByFundingSource, billingmodels.SpendingTimeGrainDay)
	require.NoError(t, err)

	tokens := map[string]int64{}
	for _, row := range grouped.Breakdown {
		tokens[row.ID] = row.TotalTokens
		assert.Zero(t, row.CostMicros)
	}
	assert.Equal(t, map[string]int64{"cursor_subscription": 165, models.UsageFundingSourceSubscription: 165}, tokens)
	assert.Zero(t, grouped.Totals.CostMicros)
	assert.Zero(t, grouped.Totals.BYOKCostMicros)
	assert.Zero(t, grouped.Totals.HostedCostMicros)
}

func dispatchSpendingFactoryRun(t *testing.T, r *support.ResourceRegistry, db *gorm.DB) (*models.Factory, uuid.UUID) {
	t.Helper()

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
	require.NotNil(t, execution.RunID)
	return factory, *execution.RunID
}

func TestListSpendingFilterCatalogsUsesVersionedModelLabels(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, db.Where("provider = ?", models.UsageProviderAnthropic).Delete(&models.HostedLLMProvider{}).Error)
	t.Cleanup(func() {
		_ = database.DB(t.Context()).Where("provider = ?", models.UsageProviderAnthropic).Delete(&models.HostedLLMProvider{})
	})

	_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderAnthropic,
		Enabled:       true,
		APIKey:        []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string]{"claude-sonnet-4-6", "claude-opus-4-6"},
	})
	require.NoError(t, err)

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

	require.NotNil(t, execution.RunID)
	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     *execution.RunID,
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderAnthropic,
		Model:           "sonnet",
		FundingSource:   models.UsageFundingSourceHosted,
		InputTokens:     100,
		TotalTokens:     100,
		IdempotencyKey:  "spending-model-alias:" + factory.ID.String(),
	}))

	catalogs, err := billingmodels.ListSpendingFilterCatalogs(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		Since:          time.Now().AddDate(0, 0, -1),
		Until:          time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	require.Len(t, catalogs.Models, 1)
	assert.Equal(t, "anthropic/sonnet", catalogs.Models[0].ID)
	assert.Equal(t, "claude-sonnet-4-6", catalogs.Models[0].Label)
}

func TestListSpendingFilterCatalogsResolvesAliasFromAnyHostedAllowlist(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, db.Where("provider IN ?", []string{models.UsageProviderAnthropic, models.UsageProviderOpenRouter}).Delete(&models.HostedLLMProvider{}).Error)
	t.Cleanup(func() {
		_ = database.DB(t.Context()).Where("provider IN ?", []string{models.UsageProviderAnthropic, models.UsageProviderOpenRouter}).Delete(&models.HostedLLMProvider{})
	})

	_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderOpenRouter,
		Enabled:       true,
		APIKey:        []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string]{"anthropic/claude-sonnet-4-6", "anthropic/claude-opus-4-6"},
	})
	require.NoError(t, err)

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

	require.NotNil(t, execution.RunID)
	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     *execution.RunID,
		NodeExecutionID: uuid.New(),
		NodeID:          "prompt",
		Provider:        models.UsageProviderAnthropic,
		Model:           "sonnet",
		FundingSource:   models.UsageFundingSourceHosted,
		InputTokens:     100,
		TotalTokens:     100,
		IdempotencyKey:  "spending-model-openrouter-alias:" + factory.ID.String(),
	}))

	catalogs, err := billingmodels.ListSpendingFilterCatalogs(db, billingmodels.UsageReportFilter{
		OrganizationID: r.Organization.ID,
		Since:          time.Now().AddDate(0, 0, -1),
		Until:          time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	require.Len(t, catalogs.Models, 1)
	assert.Equal(t, "anthropic/sonnet", catalogs.Models[0].ID)
	assert.Equal(t, "claude-sonnet-4-6", catalogs.Models[0].Label)
}
