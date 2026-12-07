package billinghttp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/organizations"
	"github.com/superplanehq/superplane/pkg/database"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
)

func TestProductUpdatedSyncsSeatPlanOffer(t *testing.T) {
	server, resources, token := setupAdminTestServer(t)
	t.Cleanup(resources.Close)
	t.Setenv(billingmodels.BillingEnabledEnv, "yes")
	t.Setenv("POLAR_WEBHOOK_SECRET", "whsec_product")
	db := database.DB(t.Context())
	productID := "prod_" + uuid.NewString()
	plan := billingmodels.BillingPlan{
		Key: "team_" + strings.ReplaceAll(uuid.NewString(), "-", ""), Name: "Team",
		Category: "paid", Visibility: "public", PriceCents: 5000, PerSeat: true,
		SeatLimit: new(50), PolarProductID: &productID, CreditFrequency: "none", CreditExpiration: "never",
	}
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	cleanupFeatureReferences(t, resources.Organization.ID, []uuid.UUID{plan.ID}, nil)
	var responseStatus atomic.Int64
	responseStatus.Store(http.StatusOK)
	var productBody atomic.Value
	productBody.Store(strings.ReplaceAll(strings.ReplaceAll(monthlySeatProduct, "2900", "2000"), "prod_team", productID))
	var reads atomic.Int64
	var delayNext atomic.Bool
	blocked, release := make(chan struct{}), make(chan struct{}, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/products/"+productID, r.URL.Path)
		payload := productBody.Load().(string)
		if delayNext.Swap(false) {
			close(blocked)
			<-release
		}
		w.Header().Set("Polar-Version", r.Header.Get("Polar-Version"))
		w.WriteHeader(int(responseStatus.Load()))
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(provider.Close)
	t.Cleanup(func() { release <- struct{}{} })
	t.Setenv("POLAR_ACCESS_TOKEN", "oat_test")
	t.Setenv("POLAR_API_BASE_URL", provider.URL)
	deliver := func(id string, signed bool) int {
		body := []byte(fmt.Sprintf(`{"type":"product.updated","data":{"id":%q}}`, id))
		webhook := signedPolarWebhook(t, "whsec_product", body)
		if !signed {
			webhook.request.Header.Del("Webhook-Signature")
		}
		server.billing.handlePolarWebhook(webhook.recorder, webhook.request)
		return webhook.recorder.Code
	}
	assertOffer := func(cents int64) {
		t.Helper()
		stored, err := billingmodels.FindBillingPlan(db, plan.Key)
		require.NoError(t, err)
		require.Equal(t, plan.ID, stored.ID)
		require.Equal(t, plan.PolarProductID, stored.PolarProductID)
		require.Equal(t, cents, stored.PriceCents)
		billing, err := organizations.DescribeOrganizationBilling(t.Context(), resources.Organization.ID.String(), &pb.DescribeOrganizationBillingRequest{})
		require.NoError(t, err)
		for _, offer := range billing.AvailablePlans {
			if offer.Key == plan.Key {
				require.Equal(t, cents, offer.PriceCents)
				return
			}
		}
		t.Fatal("the Team offer is missing from the billing response")
	}

	require.Equal(t, http.StatusForbidden, deliver(productID, false))
	require.Zero(t, reads.Load())
	assertOffer(5000)
	for range 2 {
		require.Equal(t, http.StatusAccepted, deliver(productID, true))
		assertOffer(2000)
	}
	// An older product read must not undo a newer delivery.
	stale := signedPolarWebhook(t, "whsec_product", []byte(fmt.Sprintf(`{"type":"product.updated","data":{"id":%q}}`, productID)))
	delayNext.Store(true)
	finished := make(chan int, 1)
	go func() {
		server.billing.handlePolarWebhook(stale.recorder, stale.request)
		finished <- stale.recorder.Code
	}()
	select {
	case <-blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("Polar did not receive the delayed product read")
	}
	productBody.Store(strings.ReplaceAll(strings.ReplaceAll(monthlySeatProduct, "2900", "1500"), "prod_team", productID))
	status := deliver(productID, true)
	release <- struct{}{}
	require.Equal(t, http.StatusAccepted, status)
	require.Equal(t, http.StatusServiceUnavailable, <-finished)
	assertOffer(1500)
	request := newAdminCatalogRequest(server, token)
	plan.Name = "Team renamed"
	body, err := json.Marshal(plan) // The admin form still contains the old price.
	require.NoError(t, err)
	response := request(http.MethodPut, "billing-plans/"+plan.ID.String(), string(body))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assertOffer(1500)

	before := reads.Load()
	require.Equal(t, http.StatusAccepted, deliver("unlinked_product", true))
	require.Equal(t, before, reads.Load())
	responseStatus.Store(http.StatusServiceUnavailable)
	require.Equal(t, http.StatusServiceUnavailable, deliver(productID, true))
	assertOffer(1500)
	responseStatus.Store(http.StatusOK)
	productBody.Store(strings.ReplaceAll(productBody.Load().(string), "usd", "eur"))
	require.Equal(t, http.StatusAccepted, deliver(productID, true))
	assertOffer(1500)

	// Until subscription repricing is supported, retain the assigned-plan guard.
	_, err = billingmodels.EnsureOrganizationBillingPlan(db, resources.Organization.ID)
	require.NoError(t, err)
	require.NoError(t, db.Model(&billingmodels.OrganizationBillingPlan{}).
		Where("organization_id = ?", resources.Organization.ID).Update("plan_id", plan.ID).Error)
	productBody.Store(strings.ReplaceAll(strings.ReplaceAll(monthlySeatProduct, "2900", "1000"), "prod_team", productID))
	require.Equal(t, http.StatusAccepted, deliver(productID, true))
	stored, err := billingmodels.FindBillingPlan(db, plan.Key)
	require.NoError(t, err)
	require.EqualValues(t, 1500, stored.PriceCents)
}
