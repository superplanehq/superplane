package billinghttp

import (
	"context"
	"errors"
	"net/http"

	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/public/middleware"
)

func validateSeatPlanProduct(ctx context.Context, plan *billingmodels.BillingPlan) (int, error) {
	if !plan.UsesPolarSeatPrice() {
		return 0, nil
	}
	if !polar.Configured() {
		return http.StatusBadRequest, errors.New("Configure Polar before linking a per-seat plan to a product")
	}
	product, err := polar.NewClientFromEnv().GetProduct(ctx, *plan.PolarProductID)
	if polar.IsNotFound(err) {
		return http.StatusBadRequest, errors.New("Polar product not found. Check the product ID and Polar environment")
	}
	if err != nil {
		middleware.SetServerError(ctx, err, nil)
		return http.StatusBadGateway, errors.New("Could not validate the Polar product. Check the Polar configuration and try again")
	}
	price, err := product.SeatPriceCents(plan.SeatLimit)
	if err != nil {
		return http.StatusBadRequest, err
	}
	plan.PriceCents = price
	return 0, nil
}
