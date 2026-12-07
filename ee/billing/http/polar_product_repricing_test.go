package billinghttp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/testsupport/polarfake"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/test/support"
)

func TestProductUpdateSchedulesExistingSubscriptionsBeforeAcknowledging(t *testing.T) {
	r := support.Setup(t)
	t.Cleanup(r.Close)
	t.Setenv(billingmodels.BillingEnabledEnv, "yes")
	t.Setenv("POLAR_WEBHOOK_SECRET", "whsec_reprice")
	db := database.DB(t.Context())
	provider := polarfake.NewServer(t)
	sub := provider.AddSeatPlan(db, r.Organization.ID, 5, time.Now().Add(time.Minute))
	provider.Update(sub.ID, func(sub *polarfake.Subscription) { sub.SeatPriceCents = 5000 })
	otherOrg := support.CreateOrganization(t, r, r.User)
	other := provider.AddSeatPlan(db, otherOrg.ID, 2, time.Now().Add(time.Hour))
	require.NoError(t, db.Model(&billingmodels.BillingPlan{}).
		Where("polar_product_id = ?", other.ProductID).
		Updates(map[string]any{"price_cents": 1000, "polar_price_id": "price_other_new"}).Error)

	providerURL, err := url.Parse(provider.URL())
	require.NoError(t, err)
	proxy := httputil.NewSingleHostReverseProxy(providerURL)
	product := strings.ReplaceAll(strings.ReplaceAll(monthlySeatProduct, "2900", "2000"), "prod_team", sub.ProductID)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/products/"+sub.ProductID {
			w.Header().Set("Polar-Version", request.Header.Get("Polar-Version"))
			_, _ = w.Write([]byte(product))
			return
		}
		proxy.ServeHTTP(w, request)
	}))
	t.Cleanup(api.Close)
	t.Setenv("POLAR_API_BASE_URL", api.URL)
	deliver := func() int {
		body := []byte(fmt.Sprintf(`{"type":"product.updated","data":{"id":%q}}`, sub.ProductID))
		webhook := signedPolarWebhook(t, "whsec_reprice", body)
		(&Server{}).handlePolarWebhook(webhook.recorder, webhook.request)
		return webhook.recorder.Code
	}

	provider.FailNext(1, http.StatusServiceUnavailable, "unavailable")
	require.Equal(t, http.StatusServiceUnavailable, deliver(), "a subscription failure must request a webhook retry")
	require.Equal(t, http.StatusAccepted, deliver())
	require.Equal(t, http.StatusAccepted, deliver())
	patches := provider.Patches()
	require.Len(t, patches, 1, "successful subscriptions must not be scheduled twice")
	require.Equal(t, sub.ID, patches[0].SubscriptionID)
	require.Equal(t, "next_period", patches[0].Body["proration_behavior"])
	require.Equal(t, sub.ProductID, patches[0].Body["product_id"])
	require.Equal(t, new(sub.ProductID), provider.Subscription(sub.ID).PendingProductID)
	require.EqualValues(t, 5000, provider.Subscription(sub.ID).SeatPriceCents)
	require.Nil(t, provider.Subscription(other.ID).PendingProductID, "other plans must keep their subscriptions")
	stored, err := billingmodels.FindOrganizationBillingPlan(db, r.Organization.ID)
	require.NoError(t, err)
	require.Equal(t, new(int64(5000)), stored.PolarSeatPriceCents)
	require.EqualValues(t, 2000, stored.Catalog.PriceCents)
}
