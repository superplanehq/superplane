package contexts

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type taskAssociationQueryCounter struct {
	logger.Interface
	count int
}

func (l *taskAssociationQueryCounter) Trace(ctx context.Context, begin time.Time, query func() (string, int64), err error) {
	sql, _ := query()
	if strings.Contains(sql, "source_ancestors AS") {
		l.count++
	}
	l.Interface.Trace(ctx, begin, query, err)
}

func Test__Build__OverlaysLineDispatchModelOnMatchingRunner(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderAnthropic,
		Enabled:       true,
		APIKey:        []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string]{"claude-sonnet-4-6", "claude-opus-4-6"},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Where("provider = ?", models.UsageProviderAnthropic).Delete(&models.HostedLLMProvider{})
	})

	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factoryModel.ID, "runnerClaudeCode")
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, order.ID, line.ID, line.Name, nil)
	require.NoError(t, db.Model(dispatch).Update("model", "claude-opus-4-6").Error)

	now := time.Now()
	require.NoError(t, db.Create(&models.FactoryWorkOrderExecution{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		FactoryID:      factoryModel.ID,
		WorkOrderID:    order.ID,
		LineID:         line.ID,
		LineDispatchID: dispatch.ID,
		StepIndex:      0,
		StepName:       "agent",
		RunID:          &run.ID,
		Status:         models.FactoryWorkOrderExecutionStatusRunning,
		CreatedAt:      now,
		UpdatedAt:      now,
	}).Error)

	builder := NewNodeConfigurationBuilder(db, canvas.ID).
		WithNodeID("agent").
		WithRootEvent(&rootEvent.ID)

	resolved, err := builder.Build(map[string]any{
		"model": "claude-sonnet-4-6",
		"credentials": map[string]any{
			"source": "hosted",
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-4-6", resolved["model"])
}

func TestBuildLineDispatchSubscriptionModel(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	connection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "gpt-5.4", SupportsFastMode: true, IsDefault: true}, {Model: "gpt-5-codex"}}, time.Now()))
	require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenAI, datatypes.JSONSlice[string]{"gpt-4.1"})
	require.NoError(t, err)

	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factoryModel.ID, "runnerCodex")
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	linkRunToWorkOrder(t, r, factoryModel, order.ID, run.ID)
	execution, err := models.FindWorkOrderExecutionByRunID(db, run.ID)
	require.NoError(t, err)
	dispatch, err := models.FindWorkOrderLineDispatch(db, execution.LineDispatchID)
	require.NoError(t, err)

	for _, tc := range []struct {
		name         string
		model        string
		source       string
		expected     string
		fastMode     bool
		wantFastMode bool
	}{
		{"subscription catalog model", "gpt-5.4", "subscription", "gpt-5.4", false, false},
		{"subscription fast mode", "gpt-5.4", "subscription", "gpt-5.4", true, true},
		{"unsupported model ignores fast mode", "gpt-5-codex", "subscription", "gpt-5-codex", true, false},
		{"API key model excluded from subscription catalog", "gpt-4.1", "subscription", "gpt-5-codex", false, false},
		{"subscription model excluded from API key allowlist", "gpt-5.4", "integration", "gpt-5-codex", true, false},
		{"automatic model", "", "subscription", "gpt-5-codex", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Model(dispatch).Update("model", tc.model).Error)
			require.NoError(t, order.SetFastMode(db, tc.fastMode))
			queries := &taskAssociationQueryCounter{Interface: db.Logger}
			measured := db.Session(&gorm.Session{Logger: queries})
			resolved, err := NewNodeConfigurationBuilder(measured, canvas.ID).
				WithNodeID("agent").WithRootEvent(&rootEvent.ID).
				Build(map[string]any{"model": "gpt-5-codex", "credentials": map[string]any{"source": tc.source}})
			if tc.source == "subscription" && tc.model == "gpt-4.1" {
				require.ErrorIs(t, err, models.ErrSubscriptionModelUnavailable)
				return
			}
			if tc.source == "integration" {
				require.ErrorIs(t, err, models.ErrSelectableLLMModelNotAllowed)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, resolved["model"])
			assert.Equal(t, tc.wantFastMode, resolved["fastMode"])
			// An explicit dispatch model also validates its owner before admission.
			expectedQueries := 1
			if tc.model != "" {
				expectedQueries++
			}
			assert.Equal(t, expectedQueries, queries.count, "Fast mode must reuse admission's task association")
		})
	}

	t.Run("fast mode follows the native default", func(t *testing.T) {
		require.NoError(t, order.SetFastMode(db, true))
		require.NoError(t, db.Model(dispatch).Update("model", "").Error)
		resolved, err := NewNodeConfigurationBuilder(db, canvas.ID).WithNodeID("agent").WithRootEvent(&rootEvent.ID).Build(map[string]any{
			"model": "", "credentials": map[string]any{"source": "subscription"},
		})
		require.NoError(t, err)
		assert.Equal(t, true, resolved["fastMode"])
	})
	t.Run("a locked task retries queue admission", func(t *testing.T) {
		require.NoError(t, db.Model(dispatch).Update("model", "gpt-5.4").Error)
		node, err := models.FindCanvasNode(db, canvas.ID, "agent")
		require.NoError(t, err)
		node.Configuration = datatypes.NewJSONType(map[string]any{"model": "gpt-5-codex", "credentials": map[string]any{"source": "subscription"}})
		locked := db.Begin()
		require.NoError(t, locked.Error)
		t.Cleanup(func() { locked.Rollback() })
		require.NoError(t, order.LockForUpdate(locked))
		_, err = BuildProcessQueueContext(nil, db, node, &models.CanvasNodeQueueItem{WorkflowID: canvas.ID, NodeID: "agent", RunID: run.ID, RootEventID: rootEvent.ID, EventID: rootEvent.ID}, nil, nil)
		var busy *models.CodexConnectionBusyError
		require.ErrorAs(t, err, &busy)
		var invalidConfiguration *ConfigurationBuildError
		assert.False(t, errors.As(err, &invalidConfiguration), "task contention must retry rather than create a failed execution")
	})

	t.Run("restricted defaults use permitted native models", func(t *testing.T) {
		require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "zeta-model", IsDefault: true}, {Model: "beta-model"}, {Model: "alpha-model"}, {Model: "opus"}}, time.Now()))
		require.NoError(t, db.Model(dispatch).Update("model", "").Error)
		for _, tc := range []struct {
			name     string
			selected []string
			inherit  bool
			want     string
			wantErr  bool
		}{
			{name: "native default", selected: []string{"zeta-model", "alpha-model"}, want: "zeta-model"},
			{name: "first sorted permitted model", selected: []string{"beta-model", "alpha-model"}, want: "alpha-model"},
			{name: "native identifier stays exact", selected: []string{"opus"}, want: "opus"},
			{name: "explicit empty", selected: []string{}, wantErr: true},
			{name: "no owner catalog overlap", selected: []string{"other-members-model"}, wantErr: true},
			{name: "inherit keeps native default unset", inherit: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factoryModel.ID, models.UsageProviderOpenAI, models.UsageFundingSourceSubscription, tc.selected, &tc.inherit)
				require.NoError(t, err)
				resolved, err := NewNodeConfigurationBuilder(db, canvas.ID).WithNodeID("agent").WithRootEvent(&rootEvent.ID).Build(map[string]any{
					"model": "", "credentials": map[string]any{"source": "subscription"},
				})
				if tc.wantErr {
					require.ErrorIs(t, err, models.ErrSubscriptionModelUnavailable)
					assert.ErrorContains(t, err, "No ChatGPT models are enabled")
					assert.ErrorContains(t, err, "Update Models in workspace settings")
					return
				}
				require.NoError(t, err)
				assert.Equal(t, tc.want, resolved["model"])
			})
		}
	})

}

func TestBuildClaudeSubscriptionWithoutConnectedOwner(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factory.ID, "runnerClaudeCode")
	order, err := factory.CreateWorkOrder(db, "Run steps", "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	linkRunToWorkOrder(t, r, factory, order.ID, run.ID)
	execution, err := models.FindWorkOrderExecutionByRunID(db, run.ID)
	require.NoError(t, err)
	dispatch, err := models.FindWorkOrderLineDispatch(db, execution.LineDispatchID)
	require.NoError(t, err)

	for _, tc := range []struct {
		name          string
		prompt        bool
		portable      bool
		dispatchModel string
	}{
		{name: "script steps"},
		{name: "script steps with an automation model", portable: true},
		{name: "script steps with a dispatch model", dispatchModel: "opus"},
		{name: "script and prompt steps", prompt: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Model(dispatch).Update("model", tc.dispatchModel).Error)
			steps := []any{
				map[string]any{"name": "Check", "type": "bash", "command": "true"},
				map[string]any{"name": "Report", "type": "javascript", "command": "console.log('ready')"},
			}
			if tc.prompt {
				steps = append(steps, map[string]any{"name": "Summarize", "type": "prompt", "prompt": "Summarize the result"})
			}
			configuration := map[string]any{
				"credentials": map[string]any{"source": "subscription"},
				"machineType": "e1-large-amd64",
				"model":       "sonnet",
				"steps":       steps,
			}
			if tc.portable {
				configuration[models.AutomationRequestedModelKey] = "sonnet"
			}
			resolved, err := NewNodeConfigurationBuilder(db, canvas.ID).
				WithNodeID("agent").WithRootEvent(&rootEvent.ID).Build(configuration)
			if tc.prompt {
				require.ErrorIs(t, err, models.ErrClaudeSubscriptionOwner)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, steps, resolved["steps"])
		})
	}
}

func TestBuildEnforcesFinalWorkspaceBYOKModel(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, []string{"claude-sonnet-4-6", "claude-opus-4-6"})
	require.NoError(t, err)
	canvas, rootEvent, _ := setupRunnerAppExecution(t, r, factory.ID, "runnerClaudeCode")
	for _, tc := range []struct {
		name     string
		selected []string
		model    string
		want     string
		wantErr  bool
	}{
		{name: "excluded concrete model", selected: []string{"claude-sonnet-4-6"}, model: "claude-opus-4-6", wantErr: true},
		{name: "excluded alias", selected: []string{"claude-sonnet-4-6"}, model: "opus", wantErr: true},
		{name: "permitted alias", selected: []string{"claude-sonnet-4-6"}, model: "sonnet", want: "claude-sonnet-4-6"},
		{name: "blank chooses permitted concrete model", selected: []string{"claude-sonnet-4-6", "claude-opus-4-6"}, want: "claude-opus-4-6"},
		{name: "explicit empty disables provider", selected: []string{}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inherit := false
			_, err := models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderAnthropic, models.UsageFundingSourceBYOK, tc.selected, &inherit)
			require.NoError(t, err)
			resolved, err := NewNodeConfigurationBuilder(db, canvas.ID).WithNodeID("agent").WithRootEvent(&rootEvent.ID).Build(map[string]any{
				"model": tc.model, "credentials": map[string]any{"source": "integration"},
			})
			if tc.wantErr {
				require.ErrorIs(t, err, models.ErrSelectableLLMModelNotAllowed)
				if len(tc.selected) == 0 {
					assert.ErrorContains(t, err, "No models are enabled")
					assert.ErrorContains(t, err, "Update Models in workspace settings")
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, resolved["model"])
		})
	}
}

func TestBuildValidatesEffortAgainstTheTaskOwnersClaudeModel(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	now := time.Now()
	connection, err := models.FindOrCreateClaudeConnection(db, r.Organization.ID, r.User, now)
	require.NoError(t, err)
	loginTaskID := uuid.New()
	_, err = connection.BeginLogin(db, loginTaskID, now)
	require.NoError(t, err)
	require.NoError(t, connection.StoreToken(db, loginTaskID, connection.LoginGeneration, []byte("token-ciphertext"), "", now))
	require.NoError(t, connection.FinishCatalog(db, []models.ClaudeModel{
		{ID: "default", ResolvedModel: "claude-sonnet-5-5", SupportedEffortLevels: &[]string{"low", "medium", "high"}},
		{ID: "opus", ResolvedModel: "claude-opus-5-5", SupportedEffortLevels: &[]string{"low", "medium", "high", "xhigh", "max"}},
		{ID: "haiku", SupportedEffortLevels: &[]string{}},
		{ID: "sonnet"},
	}, now))

	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factory.ID, "runnerClaudeCode")
	order, err := factory.CreateWorkOrder(db, "Ship it", "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	linkRunToWorkOrder(t, r, factory, order.ID, run.ID)

	for _, tc := range []struct {
		name  string
		model string
		level string
		err   string
	}{
		{name: "advanced effort on the selected model", model: "opus", level: "max"},
		{name: "seat default uses its own capabilities", level: "max", err: "does not support"},
		{name: "explicitly no effort options", model: "haiku", level: "low", err: "does not support"},
		{name: "default effort remains available", model: "haiku"},
		{name: "older catalog preserves legacy effort", model: "sonnet", level: "low"},
		{name: "older catalog cannot confirm advanced effort", model: "sonnet", level: "xhigh", err: "Select Default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolved, err := NewNodeConfigurationBuilder(db, canvas.ID).
				WithNodeID("agent").WithRootEvent(&rootEvent.ID).
				Build(map[string]any{
					"model": tc.model, "thinkingLevel": tc.level, "credentials": map[string]any{"source": "subscription"},
				})
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.model, resolved["model"])
			assert.Equal(t, tc.level, resolved["thinkingLevel"])
		})
	}
}

func Test__Build__OverlaysLineDispatchThinkingOnMatchingRunner(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factoryModel.ID, "runnerClaudeCode")
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, order.ID, line.ID, line.Name, nil)
	require.NoError(t, db.Model(dispatch).Update("thinking_level", "high").Error)

	now := time.Now()
	require.NoError(t, db.Create(&models.FactoryWorkOrderExecution{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		FactoryID:      factoryModel.ID,
		WorkOrderID:    order.ID,
		LineID:         line.ID,
		LineDispatchID: dispatch.ID,
		StepIndex:      0,
		StepName:       "agent",
		RunID:          &run.ID,
		Status:         models.FactoryWorkOrderExecutionStatusRunning,
		CreatedAt:      now,
		UpdatedAt:      now,
	}).Error)

	builder := NewNodeConfigurationBuilder(db, canvas.ID).
		WithNodeID("agent").
		WithRootEvent(&rootEvent.ID)

	resolved, err := builder.Build(map[string]any{
		"model":         "claude-sonnet-4-6",
		"thinkingLevel": "low",
		"credentials": map[string]any{
			"source": "hosted",
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "high", resolved["thinkingLevel"])
}

func Test__Build__KeepsCanvasThinkingWhenDispatchIsAuto(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factoryModel.ID, "runnerClaudeCode")
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	linkRunToWorkOrder(t, r, factoryModel, order.ID, run.ID)

	builder := NewNodeConfigurationBuilder(db, canvas.ID).
		WithNodeID("agent").
		WithRootEvent(&rootEvent.ID)

	resolved, err := builder.Build(map[string]any{
		"model":         "claude-sonnet-4-6",
		"thinkingLevel": "medium",
		"credentials": map[string]any{
			"source": "hosted",
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "medium", resolved["thinkingLevel"])
}

func Test__Build__OverlaysDispatchDefaultThinkingOntoEmpty(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factoryModel.ID, "runnerClaudeCode")
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, order.ID, line.ID, line.Name, nil)
	require.NoError(t, db.Model(dispatch).Update("thinking_level", "default").Error)

	now := time.Now()
	require.NoError(t, db.Create(&models.FactoryWorkOrderExecution{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		FactoryID:      factoryModel.ID,
		WorkOrderID:    order.ID,
		LineID:         line.ID,
		LineDispatchID: dispatch.ID,
		StepIndex:      0,
		StepName:       "agent",
		RunID:          &run.ID,
		Status:         models.FactoryWorkOrderExecutionStatusRunning,
		CreatedAt:      now,
		UpdatedAt:      now,
	}).Error)

	builder := NewNodeConfigurationBuilder(db, canvas.ID).
		WithNodeID("agent").
		WithRootEvent(&rootEvent.ID)

	resolved, err := builder.Build(map[string]any{
		"model":         "claude-sonnet-4-6",
		"thinkingLevel": "high",
		"credentials": map[string]any{
			"source": "hosted",
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "", resolved["thinkingLevel"])
}

func Test__Build__KeepsCanvasModelWhenDispatchIsAuto(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factoryModel.ID, "runnerClaudeCode")
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	linkRunToWorkOrder(t, r, factoryModel, order.ID, run.ID)

	builder := NewNodeConfigurationBuilder(db, canvas.ID).
		WithNodeID("agent").
		WithRootEvent(&rootEvent.ID)

	resolved, err := builder.Build(map[string]any{
		"model": "claude-sonnet-4-6",
		"credentials": map[string]any{
			"source": "hosted",
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-4-6", resolved["model"])
}

func Test__Build__SkipsOverrideWhenModelIsNotOnNodeProvider(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderAnthropic,
		Enabled:       true,
		APIKey:        []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string]{"claude-sonnet-4-6"},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Where("provider = ?", models.UsageProviderAnthropic).Delete(&models.HostedLLMProvider{})
	})

	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factoryModel.ID, "runnerClaudeCode")
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, order.ID, line.ID, line.Name, nil)
	require.NoError(t, db.Model(dispatch).Update("model", "gpt-5").Error)

	now := time.Now()
	require.NoError(t, db.Create(&models.FactoryWorkOrderExecution{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		FactoryID:      factoryModel.ID,
		WorkOrderID:    order.ID,
		LineID:         line.ID,
		LineDispatchID: dispatch.ID,
		StepIndex:      0,
		StepName:       "agent",
		RunID:          &run.ID,
		Status:         models.FactoryWorkOrderExecutionStatusRunning,
		CreatedAt:      now,
		UpdatedAt:      now,
	}).Error)

	builder := NewNodeConfigurationBuilder(db, canvas.ID).
		WithNodeID("agent").
		WithRootEvent(&rootEvent.ID)

	resolved, err := builder.Build(map[string]any{
		"model": "claude-sonnet-4-6",
		"credentials": map[string]any{
			"source": "hosted",
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-4-6", resolved["model"])
}

func Test__Build__RejectsExcludedDispatchModelInsteadOfUsingCanvasModel(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factoryModel.ID, "runnerClaudeCode")
	sibling := createFactoryRunnerApp(t, r, factoryModel.ID, "runnerClaudeCode", "sonnet")
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: "start"},
		{Type: models.FactoryLineStepTypeRunApp, AppID: sibling.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, order.ID, line.ID, line.Name, line.Steps)
	require.NoError(t, db.Model(dispatch).Update("model", "sonnet").Error)

	now := time.Now()
	require.NoError(t, db.Create(&models.FactoryWorkOrderExecution{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		FactoryID:      factoryModel.ID,
		WorkOrderID:    order.ID,
		LineID:         line.ID,
		LineDispatchID: dispatch.ID,
		StepIndex:      0,
		StepName:       "agent",
		RunID:          &run.ID,
		Status:         models.FactoryWorkOrderExecutionStatusRunning,
		CreatedAt:      now,
		UpdatedAt:      now,
	}).Error)

	builder := NewNodeConfigurationBuilder(db, canvas.ID).
		WithNodeID("agent").
		WithRootEvent(&rootEvent.ID)

	_, err = builder.Build(map[string]any{
		"model": "opus",
		"credentials": map[string]any{
			"source": "integration",
		},
	})
	require.ErrorIs(t, err, models.ErrSelectableLLMModelNotAllowed)
}

func Test__Build__OverlaysLineDispatchModelOnSuperPlaneWithoutCanvasModel(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderOpenRouter,
		Enabled:       true,
		APIKey:        []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string]{"x-ai/grok-4.6"},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Where("provider = ?", models.UsageProviderOpenRouter).Delete(&models.HostedLLMProvider{})
	})

	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factoryModel.ID, models.SuperPlaneRunnerComponent)
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, order.ID, line.ID, line.Name, nil)
	override := models.FormatSelectableLLMModelKey(models.UsageFundingSourceHosted, models.UsageProviderOpenRouter, "x-ai/grok-4.6")
	require.NoError(t, db.Model(dispatch).Update("model", override).Error)

	now := time.Now()
	require.NoError(t, db.Create(&models.FactoryWorkOrderExecution{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		FactoryID:      factoryModel.ID,
		WorkOrderID:    order.ID,
		LineID:         line.ID,
		LineDispatchID: dispatch.ID,
		StepIndex:      0,
		StepName:       "agent",
		RunID:          &run.ID,
		Status:         models.FactoryWorkOrderExecutionStatusRunning,
		CreatedAt:      now,
		UpdatedAt:      now,
	}).Error)

	builder := NewNodeConfigurationBuilder(db, canvas.ID).
		WithNodeID("agent").
		WithRootEvent(&rootEvent.ID)

	resolved, err := builder.Build(map[string]any{
		"machineType": "e1-large-amd64",
	})
	require.NoError(t, err)
	assert.Equal(t, override, resolved["model"])
}

func Test__Build__SkipsSuperPlaneOverrideWhenModelIsNotAllowlisted(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderOpenRouter,
		Enabled:       true,
		APIKey:        []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string]{"x-ai/grok-4.6"},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Where("provider = ?", models.UsageProviderOpenRouter).Delete(&models.HostedLLMProvider{})
	})

	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factoryModel.ID, models.SuperPlaneRunnerComponent)
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, order.ID, line.ID, line.Name, nil)
	require.NoError(t, db.Model(dispatch).Update("model", models.FormatSelectableLLMModelKey(
		models.UsageFundingSourceHosted,
		models.UsageProviderOpenRouter,
		"openai/gpt-5",
	)).Error)

	now := time.Now()
	require.NoError(t, db.Create(&models.FactoryWorkOrderExecution{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		FactoryID:      factoryModel.ID,
		WorkOrderID:    order.ID,
		LineID:         line.ID,
		LineDispatchID: dispatch.ID,
		StepIndex:      0,
		StepName:       "agent",
		RunID:          &run.ID,
		Status:         models.FactoryWorkOrderExecutionStatusRunning,
		CreatedAt:      now,
		UpdatedAt:      now,
	}).Error)

	builder := NewNodeConfigurationBuilder(db, canvas.ID).
		WithNodeID("agent").
		WithRootEvent(&rootEvent.ID)

	resolved, err := builder.Build(map[string]any{})
	require.NoError(t, err)
	assert.NotContains(t, resolved, "model")
}

func Test__Build__KeepsSuperPlaneModelUnsetWhenDispatchIsAuto(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	canvas, rootEvent, run := setupRunnerAppExecution(t, r, factoryModel.ID, models.SuperPlaneRunnerComponent)
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	linkRunToWorkOrder(t, r, factoryModel, order.ID, run.ID)

	builder := NewNodeConfigurationBuilder(db, canvas.ID).
		WithNodeID("agent").
		WithRootEvent(&rootEvent.ID)

	resolved, err := builder.Build(map[string]any{
		"machineType": "e1-large-amd64",
	})
	require.NoError(t, err)
	assert.NotContains(t, resolved, "model")
}

func setupRunnerAppExecution(
	t *testing.T,
	r *support.ResourceRegistry,
	factoryID uuid.UUID,
	component string,
) (*models.Canvas, *models.CanvasEvent, *models.CanvasRun) {
	t.Helper()
	const nodeID = "agent"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{
				NodeID: nodeID,
				Name:   "agent",
				Type:   models.NodeTypeComponent,
				Ref: datatypes.NewJSONType(models.NodeRef{
					Component: &models.ComponentRef{Name: component},
				}),
			},
		},
		nil,
	)
	require.NoError(t, database.Conn().Model(canvas).Update("factory_id", factoryID).Error)
	canvas.FactoryID = &factoryID

	triggerEvent := support.EmitCanvasEventForNodeWithData(t, canvas.ID, nodeID, "default", nil, map[string]any{"key": "value"})
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(database.Conn(), triggerEvent)
	require.NoError(t, err)
	return canvas, triggerEvent, run
}

func Test__Build__ResolvesClaudeAliasFromTheNodeSource(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      models.UsageProviderAnthropic,
		Enabled:       true,
		APIKey:        []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string]{"claude-sonnet-5"},
	})
	require.NoError(t, err)
	_, err = models.UpsertOrganizationBYOKModelAllowlist(
		db,
		r.Organization.ID,
		models.UsageProviderAnthropic,
		datatypes.JSONSlice[string]{"claude-sonnet-4-6"},
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = db.Where("provider = ?", models.UsageProviderAnthropic).Delete(&models.HostedLLMProvider{})
		_ = db.Where("organization_id = ? AND provider = ?", r.Organization.ID, models.UsageProviderAnthropic).
			Delete(&models.OrganizationBYOKModelAllowlist{})
	})

	canvas, rootEvent, _ := setupRunnerAppExecution(t, r, factoryModel.ID, "runnerClaudeCode")
	builder := NewNodeConfigurationBuilder(db, canvas.ID).
		WithNodeID("agent").
		WithRootEvent(&rootEvent.ID)

	byok, err := builder.Build(map[string]any{
		"model": "sonnet",
		"credentials": map[string]any{
			"source": "integration",
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-4-6", byok["model"])

	hosted, err := builder.Build(map[string]any{
		"model": "sonnet",
		"credentials": map[string]any{
			"source": "hosted",
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-5", hosted["model"])
}

func createFactoryRunnerApp(
	t *testing.T,
	r *support.ResourceRegistry,
	factoryID uuid.UUID,
	component string,
	model string,
) *models.Canvas {
	t.Helper()
	now := time.Now()
	liveVersionID := uuid.New()
	canvas := &models.Canvas{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		LiveVersionID:  &liveVersionID,
		FactoryID:      &factoryID,
		Name:           support.RandomName("app"),
		CreatedBy:      &r.User,
		CreatedAt:      &now,
		UpdatedAt:      &now,
	}
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(canvas).Error; err != nil {
			return err
		}
		return tx.Create(&models.CanvasVersion{
			ID:         liveVersionID,
			WorkflowID: canvas.ID,
			OwnerID:    &r.User,
			Nodes: datatypes.NewJSONSlice([]models.Node{
				{
					ID:   "agent",
					Name: "agent",
					Type: models.NodeTypeComponent,
					Ref:  models.NodeRef{Component: &models.ComponentRef{Name: component}},
					Configuration: map[string]any{
						"model": model,
						"credentials": map[string]any{
							"source": "integration",
						},
					},
				},
			}),
			Edges:     datatypes.NewJSONSlice([]models.Edge{}),
			CreatedAt: &now,
			UpdatedAt: &now,
		}).Error
	}))
	return canvas
}
