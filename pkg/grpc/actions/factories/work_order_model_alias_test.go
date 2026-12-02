package factories

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func Test__ResolveDispatchModelAliases__KeepsAStableVersionedId(t *testing.T) {
	t.Parallel()

	dispatches := resolveDispatchModelAliases([]models.FactoryWorkOrderLineDispatchRecord{{
		FactoryWorkOrderLineDispatch: models.FactoryWorkOrderLineDispatch{Model: "sonnet"},
	}})
	assert.Equal(t, "claude-sonnet-4-6", dispatches[0].Model)

	dispatches = resolveDispatchModelAliases([]models.FactoryWorkOrderLineDispatchRecord{{
		FactoryWorkOrderLineDispatch: models.FactoryWorkOrderLineDispatch{Model: "claude-opus-4-6"},
	}})
	assert.Equal(t, "claude-opus-4-6", dispatches[0].Model)

	names := resolveModelNames([]string{"opus", "claude-sonnet-4-6"})
	assert.Equal(t, []string{"claude-opus-5-5", "claude-sonnet-4-6"}, names)
}

func TestCursorWorkOrderHistoryKeepsNativeModelIDsAfterSourceChanges(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	harness := models.FactoryOnboardingAgentHarnessCursor
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AgentHarness: &harness}))
	order, err := factory.CreateWorkOrder(db, "Use a native Cursor model", "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "build", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry}})
	require.NoError(t, err)
	var execution *models.FactoryWorkOrderExecution
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		dispatch, step, err := line.Dispatch(tx, order)
		if err != nil {
			return err
		}
		execution = step.Execution
		return tx.Model(dispatch).Update("model", "sonnet").Error
	}))
	require.NotNil(t, execution.RunID)
	require.NoError(t, models.RecordUsage(db, models.WorkspaceUsageEventInput{
		OrganizationID: r.Organization.ID, CanvasRunID: *execution.RunID, NodeExecutionID: uuid.New(),
		NodeID: "prompt", Provider: models.UsageProviderCursor, Model: "sonnet",
		FundingSource: models.UsageFundingSourceBYOK, InputTokens: 1, TotalTokens: 1,
	}))
	harness = models.FactoryOnboardingAgentHarnessSuperPlane
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AgentHarness: &harness}))
	serialized, err := loadAndSerializeWorkOrder(t.Context(), factory, order)
	require.NoError(t, err)
	require.Len(t, serialized.LineDispatches, 1)
	assert.Equal(t, "sonnet", serialized.LineDispatches[0].Model)
	require.Len(t, serialized.UsageByModel, 1)
	assert.Equal(t, "sonnet", serialized.UsageByModel[0].Model)
	usage, err := ListFactoryWorkOrderRunUsage(t.Context(), r.Organization.ID.String(), &pb.ListFactoryWorkOrderRunUsageRequest{FactoryId: factory.ID.String()})
	require.NoError(t, err)
	require.Len(t, usage.Rows, 1)
	assert.Contains(t, usage.Rows[0].ByokModels, "sonnet")
}
