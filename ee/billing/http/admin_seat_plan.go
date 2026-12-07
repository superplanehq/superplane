package billinghttp

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"

	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/public/middleware"
)

func validateSeatPlanProduct(ctx context.Context, plan *billingmodels.BillingPlan, expected *int64) (*billingmodels.VerifiedSeatPrice, int, error) {
	if expected != nil && (plan.ID == uuid.Nil || plan.Key != "team" || !plan.UsesPolarSeatPrice()) {
		return nil, http.StatusBadRequest, errors.New("Select an existing linked Team seat plan to sync its price.")
	}
	if !plan.UsesPolarSeatPrice() {
		return nil, 0, nil
	}
	if !polar.Configured() {
		return nil, http.StatusBadRequest, errors.New("Configure Polar before linking a per-seat plan to a product")
	}
	product, err := polar.NewClientFromEnv().GetProduct(ctx, *plan.PolarProductID)
	if polar.IsNotFound(err) {
		return nil, http.StatusBadRequest, errors.New("Polar product not found. Check the product ID and Polar environment")
	}
	if err != nil {
		middleware.SetServerError(ctx, err, nil)
		return nil, http.StatusBadGateway, errors.New("Could not validate the Polar product. Check the Polar configuration and try again")
	}
	price, err := product.SeatPriceCents(plan.SeatLimit)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	plan.PriceCents = price
	if expected == nil {
		return nil, 0, nil
	}
	if *expected != price || product.ID != *plan.PolarProductID {
		return nil, http.StatusBadRequest, errors.New("Enter the current monthly seat price from the linked Polar product.")
	}
	return &billingmodels.VerifiedSeatPrice{ProductID: product.ID, PriceCents: price}, 0, nil
}
