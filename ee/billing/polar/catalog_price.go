package polar

import (
	"context"
	"errors"

	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"gorm.io/gorm"
)

func ApplyProductUpdate(ctx context.Context, db *gorm.DB, productID string) error {
	plan, err := billingmodels.FindBillingPlanByProduct(db, productID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !plan.UsesPolarSeatPrice() {
		return nil
	}
	product, err := NewClientFromEnv().GetProduct(ctx, productID)
	if err != nil {
		return err
	}
	price, err := product.SeatPriceCents(plan.SeatLimit)
	if err != nil {
		return permanentApplyError(err.Error())
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		current, err := billingmodels.LockBillingPlanByProduct(tx, productID)
		if err != nil {
			return err
		}
		// A concurrent update requires a new Polar read, so an older response cannot win.
		if current.ID != plan.ID || !current.UpdatedAt.Equal(plan.UpdatedAt) || !current.UsesPolarSeatPrice() ||
			current.SeatLimit == nil || plan.SeatLimit == nil || *current.SeatLimit != *plan.SeatLimit {
			return errors.New("billing plan changed during Polar price validation")
		}
		return current.UpdatePolarPrice(tx, price)
	})
	if errors.Is(err, billingmodels.ErrCatalogPlan) {
		return permanentApplyError(err.Error())
	}
	return err
}
