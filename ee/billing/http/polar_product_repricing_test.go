package billinghttp

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/testsupport/polarfake"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/test/support"
)

func TestProductUpdatePublishesPriceWithoutContactingExistingSubscriptions(t *testing.T) {
	r := support.Setup(t)
	t.Cleanup(r.Close)
	t.Setenv(billingmodels.BillingEnabledEnv, "yes")
	t.Setenv("POLAR_WEBHOOK_SECRET", "whsec_reprice")
	db := database.DB(t.Context())
	provider := polarfake.NewServer(t)
	sub := provider.AddSeatPlan(db, r.Organization.ID, 5, time.Now().Add(time.Minute))
	provider.SetProductSeatPrice(sub.ProductID, "price_new", 6000, time.Now())
	deliver := func() int {
		body := []byte(fmt.Sprintf(`{"type":"product.updated","data":{"id":%q}}`, sub.ProductID))
		webhook := signedPolarWebhook(t, "whsec_reprice", body)
		(&Server{}).handlePolarWebhook(webhook.recorder, webhook.request)
		return webhook.recorder.Code
	}

	provider.FailNext(1, http.StatusServiceUnavailable, "unavailable")
	require.Equal(t, http.StatusServiceUnavailable, deliver(), "a product read failure must request a webhook retry")
	require.Equal(t, http.StatusAccepted, deliver())
	requests := provider.Requests()
	require.Len(t, requests, 2, "only the two product reads may reach Polar")
	for _, request := range requests {
		require.Empty(t, request.SubscriptionID)
	}
	stored, err := billingmodels.FindOrganizationBillingPlan(db, r.Organization.ID)
	require.NoError(t, err)
	require.EqualValues(t, 6000, stored.Catalog.PriceCents)
	require.Equal(t, new("price_new"), stored.Catalog.PolarPriceID)
}
