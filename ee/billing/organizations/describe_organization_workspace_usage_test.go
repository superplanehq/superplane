package organizations

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/pricebook"
	polartest "github.com/superplanehq/superplane/ee/billing/testsupport/polar"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func Test__DescribeOrganizationWorkspaceUsage(t *testing.T) {
	t.Setenv("SUPERPLANE_INSTALLATION_TYPE", "kubernetes")
	t.Setenv("SUPERPLANE_SELF_HOSTED", "yes")
	_, err := billingmodels.UpdateInstallationLLMSettings(database.Conn(), billingmodels.InstallationLLMSettings{
		WelcomeGrantCents:   billingmodels.DefaultWelcomeGrantCents,
		MarkupBPS:           billingmodels.DefaultMarkupBPS,
		WarningThresholdBPS: billingmodels.DefaultWarningThresholdBPS,
	})
	require.NoError(t, err)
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
		InputTokens:     1_000_000,
		TotalTokens:     1_000_000,
	}))
	const (
		computeMachineType = "e1-tiny-amd64"
		computeSeconds     = int64(45)
	)
	computeCostMicros := pricebook.EstimateComputeMicros(computeMachineType, computeMachineType, computeSeconds)
	require.Greater(t, computeCostMicros, int64(0))
	require.NoError(t, models.RecordComputeUsage(db, models.ComputeUsageEventInput{
		OrganizationID:  r.Organization.ID,
		CanvasRunID:     *execution.RunID,
		NodeExecutionID: uuid.New(),
		NodeID:          "runner",
		MachineType:     computeMachineType,
		FleetID:         computeMachineType,
		DurationSeconds: computeSeconds,
		IdempotencyKey:  "runner:compute:org-usage",
	}))

	resp, err := DescribeOrganizationWorkspaceUsage(
		context.Background(),
		r.Organization.ID.String(),
		&pb.DescribeOrganizationWorkspaceUsageRequest{},
	)
	require.NoError(t, err)
	assert.True(t, resp.SelfHosted)
	assert.Equal(t, int32(30), resp.PeriodDays)
	assert.Equal(t, int64(1_000_000), resp.TotalTokens)
	require.Len(t, resp.ByMachineType, 1)
	assert.Equal(t, int64(250)+resp.ByMachineType[0].CostCents, resp.TotalCostCents)
	require.Len(t, resp.ByModel, 1)
	assert.Equal(t, "openai", resp.ByModel[0].Provider)
	assert.Equal(t, computeSeconds, resp.TotalDurationSeconds)
	assert.Equal(t, computeMachineType, resp.ByMachineType[0].MachineType)
	assert.Equal(t, computeSeconds, resp.ByMachineType[0].DurationSeconds)
	// Hosted compute usage draws down the welcome grant at the raw provider rate.
	grantMicros := billingmodels.CentsToMicros(billingmodels.SignupCreditCents)
	assert.Equal(t, pricebook.MicrosToCents(grantMicros-computeCostMicros), resp.RemainingCreditCents)
	assert.Equal(t, billingmodels.SignupCreditCents, resp.GrantTotalCents)
	assert.Equal(t, billingmodels.SignupCreditCents, resp.SuperplaneGrantCents)
	assert.Equal(t, int64(0), resp.PurchasedCreditCents)
	assert.Equal(t, pricebook.MicrosToCents(computeCostMicros), resp.HostedBilledCents)
	assert.False(t, resp.RemainingCreditWarning)
	assert.Empty(t, resp.Invoices)
	require.NotNil(t, resp.WelcomeCreditExpiresAt)
}

func Test__DescribeOrganizationWorkspaceUsageListsPolarInvoices(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, billingmodels.SetOrganizationPolarCustomerID(db, r.Organization.ID, "cust_1"))
	_, err := billingmodels.AddPolarLLMCreditGrant(db, r.Organization.ID, billingmodels.CentsToMicros(10000), uuid.NewString())
	require.NoError(t, err)

	server := polartest.APIServer(t, func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, "/orders/", req.URL.Path)
		assert.Equal(t, r.Organization.ID.String(), req.URL.Query().Get("external_customer_id"))
		require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]any{
				{
					"id":           "ord_100",
					"created_at":   "2026-08-27T12:00:00Z",
					"status":       "paid",
					"total_amount": 10000,
					"checkout_id":  "checkout_100",
					"currency":     "usd",
					"net_amount":   9000,
					"tax_amount":   1000,
					"product":      map[string]any{"name": "$100 pack"},
				},
			},
			"pagination": map[string]any{"max_page": 1},
		}))
	})
	polartest.UseServer(t, server)

	resp, err := DescribeOrganizationWorkspaceUsage(
		context.Background(),
		r.Organization.ID.String(),
		&pb.DescribeOrganizationWorkspaceUsageRequest{},
	)
	require.NoError(t, err)
	assert.Equal(t, billingmodels.SignupCreditCents, resp.SuperplaneGrantCents)
	assert.Equal(t, int64(10000), resp.PurchasedCreditCents)
	require.Len(t, resp.Invoices, 1)
	assert.Equal(t, "ord_100", resp.Invoices[0].Id)
	assert.Equal(t, int64(10000), resp.Invoices[0].AmountCents)
	assert.Equal(t, "paid", resp.Invoices[0].Status)
	assert.Equal(t, "$100 pack", resp.Invoices[0].ProductName)
	assert.Equal(t, "checkout_100", resp.Invoices[0].CheckoutId)
	assert.Equal(t, "usd", resp.Invoices[0].Currency)
	assert.Equal(t, int64(9000), resp.Invoices[0].NetAmountCents)
	assert.Equal(t, int64(1000), resp.Invoices[0].TaxAmountCents)
}
