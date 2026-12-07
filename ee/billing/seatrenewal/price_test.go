package seatrenewal

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/ee/billing/testsupport/polarfake"
	"github.com/superplanehq/superplane/pkg/database"
)

func (f *reconcileFixture) changeCatalogPrice() string {
	f.t.Helper()
	priceID := "price_next_" + f.sub.ProductID
	plan := f.plan()
	require.NoError(f.t, database.Conn().Model(&plan.Catalog).Updates(map[string]any{
		"polar_price_id": priceID, "price_cents": 2000,
	}).Error)
	f.polar.Update(f.sub.ID, func(sub *polarfake.Subscription) { sub.SeatPriceCents = 5000 })
	return priceID
}

func Test__ReconcileSchedulesTheNewRateForTheNextPeriod(t *testing.T) {
	f := newReconcileFixture(t, 5, 1)
	priceID := f.changeCatalogPrice()

	f.reconcile()

	patches := f.polar.Patches()
	require.Len(t, patches, 1)
	assert.Equal(t, map[string]any{"product_id": f.sub.ProductID, "proration_behavior": "next_period"}, patches[0].Body)
	assert.EqualValues(t, 5000, *f.plan().PolarSeatPriceCents, "the paid period keeps its current rate")
	sub := f.polar.Subscription(f.sub.ID)
	assert.Equal(t, new(f.sub.ProductID), sub.PendingProductID)
	assert.Equal(t, 5, sub.Seats)
	assert.EqualValues(t, 5000, sub.SeatPriceCents)
	f.reconcile()
	require.Len(t, f.polar.Patches(), 1, "a confirmed pending update must not be sent again")

	f.renew(5)
	f.polar.Update(f.sub.ID, func(sub *polarfake.Subscription) {
		sub.PendingProductID = nil
		sub.SeatPriceID, sub.SeatPriceCents = priceID, 2000
	})
	f.reconcile()

	assert.EqualValues(t, 2000, *f.plan().PolarSeatPriceCents)
	assert.Equal(t, new(priceID), f.plan().PolarPriceID)
	require.Len(t, f.polar.Patches(), 1)
}

func Test__ReconcilePreservesOtherScheduledChanges(t *testing.T) {
	for _, tc := range []struct {
		name        string
		change      func(*polarfake.Subscription)
		wantPatches int
	}{
		{"seat reduction", func(sub *polarfake.Subscription) { sub.PendingSeats = new(3) }, 1},
		{"another product", func(sub *polarfake.Subscription) { sub.PendingProductID = new("other_product") }, 0},
		{"already scheduled", func(sub *polarfake.Subscription) { sub.PendingProductID = &sub.ProductID }, 0},
		{"canceling", func(sub *polarfake.Subscription) { sub.CancelAtPeriodEnd = true }, 0},
		{"pausing", func(sub *polarfake.Subscription) { sub.PauseAtPeriodEnd = true }, 0},
		{"trialing", func(sub *polarfake.Subscription) { sub.Status = billingmodels.PolarSubscriptionStatusTrialing }, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReconcileFixture(t, 5, 1)
			f.changeCatalogPrice()
			f.polar.Update(f.sub.ID, tc.change)
			before := f.polar.Subscription(f.sub.ID)

			f.reconcile()

			assert.Len(t, f.polar.Patches(), tc.wantPatches)
			after := f.polar.Subscription(f.sub.ID)
			assert.Equal(t, before.PendingSeats, after.PendingSeats)
			if tc.wantPatches == 0 {
				assert.Equal(t, before.PendingProductID, after.PendingProductID)
			}
			assert.Equal(t, before.Seats, after.Seats)
			assert.Equal(t, before.SeatPriceCents, after.SeatPriceCents)
		})
	}
}

type failingPriceClient struct {
	Client
	provider *polarfake.Server
}

func (c failingPriceClient) ScheduleSubscriptionPrice(ctx context.Context, subscriptionID, productID string) (*polar.SubscriptionData, error) {
	c.provider.FailNext(1, http.StatusServiceUnavailable, "")
	return c.Client.ScheduleSubscriptionPrice(ctx, subscriptionID, productID)
}

func Test__ReconcileRetriesTheRateAfterAProviderFailure(t *testing.T) {
	f := newReconcileFixture(t, 5, 1)
	f.changeCatalogPrice()
	failing := NewReconciler(database.Conn(), failingPriceClient{Client: f.reconciler.client, provider: f.polar})

	_, err := failing.Reconcile(t.Context(), f.r.Organization.ID)

	require.Error(t, err)
	assert.Nil(t, f.polar.Subscription(f.sub.ID).PendingProductID)
	assert.EqualValues(t, 5000, *f.plan().PolarSeatPriceCents)
	f.reconcile()
	assert.Equal(t, new(f.sub.ProductID), f.polar.Subscription(f.sub.ID).PendingProductID)
	assert.Len(t, f.polar.Patches(), 2)
}

func Test__ReconcileSchedulesTheRateWhileASeatPurchaseIsUnconfirmed(t *testing.T) {
	f := newReconcileFixture(t, 5, 1)
	f.changeCatalogPrice()
	purchase := billingmodels.NewSeatPurchase(f.r.Organization.ID, nil, f.sub.ID, 5, 6, nil)
	require.NoError(t, purchase.Create(database.Conn()))

	f.reconcile()

	require.Len(t, f.polar.Patches(), 1)
	assert.Equal(t, new(f.sub.ProductID), f.polar.Subscription(f.sub.ID).PendingProductID)
	assert.Equal(t, 5, f.polar.Subscription(f.sub.ID).Seats)
	assert.EqualValues(t, 5000, f.polar.Subscription(f.sub.ID).SeatPriceCents)
	inFlight, err := billingmodels.FindInFlightSeatPurchase(database.Conn(), f.r.Organization.ID)
	require.NoError(t, err)
	require.NotNil(t, inFlight, "scheduling a renewal price must not settle an unconfirmed purchase")
	assert.Equal(t, purchase.ID, inFlight.ID)
}
