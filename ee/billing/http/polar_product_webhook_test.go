package billinghttp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/organizations"
	"github.com/superplanehq/superplane/pkg/database"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
)

func TestProductUpdatedPublishesSeatPlanOffer(t *testing.T) {
	server, resources, _ := setupAdminTestServer(t)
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
	productBody := strings.NewReplacer("2900", "2000", "prod_team", productID).Replace(monthlySeatProduct)
	var reads atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/products/"+productID, r.URL.Path)
		w.Header().Set("Polar-Version", r.Header.Get("Polar-Version"))
		_, _ = w.Write([]byte(productBody))
	}))
	t.Cleanup(provider.Close)
	t.Setenv("POLAR_ACCESS_TOKEN", "oat_test")
	t.Setenv("POLAR_API_BASE_URL", provider.URL)
	deliver := func(id string) int {
		body := []byte(fmt.Sprintf(`{"type":"product.updated","data":{"id":%q}}`, id))
		webhook := signedPolarWebhook(t, "whsec_product", body)
		server.billing.handlePolarWebhook(webhook.recorder, webhook.request)
		return webhook.recorder.Code
	}
	assertOffer := func(cents int64) {
		t.Helper()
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

	assertOffer(5000)
	require.Equal(t, http.StatusAccepted, deliver("unlinked_product"))
	require.Zero(t, reads.Load())
	require.Equal(t, http.StatusAccepted, deliver(productID))
	assertOffer(2000)
}
