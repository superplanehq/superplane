package polar

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	log "github.com/sirupsen/logrus"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"gorm.io/gorm"
)

var ErrCatalogPriceUnavailable = errors.New("Polar seat price is unavailable")

func ApplyProductUpdate(ctx context.Context, db *gorm.DB, productID string) error {
	err := RefreshCatalogSeatPrice(ctx, db, productID)
	if errors.Is(err, ErrCatalogPriceUnavailable) {
		return nil
	}
	return err
}

// RefreshCatalogSeatPrice refreshes the offer for a linked seat product.
// An unavailable offer cannot be used to schedule a new subscription rate.
func RefreshCatalogSeatPrice(ctx context.Context, db *gorm.DB, productID string) error {
	plan, err := billingmodels.FindBillingPlanByProduct(db, productID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil || !plan.UsesPolarSeatPrice() {
		return err
	}
	_, err = ReconcileCatalogSeatPrice(ctx, db, plan, nil)
	return err
}

// ReconcileCatalogSeatPrice validates the same snapshot for catalog sync and checkout.
// A stale response cannot prove the price of a new checkout.
func ReconcileCatalogSeatPrice(ctx context.Context, db *gorm.DB, plan *billingmodels.BillingPlan, seats *int) (SeatPrice, error) {
	if !plan.UsesPolarSeatPrice() {
		return SeatPrice{}, ErrCatalogPriceUnavailable
	}
	product, err := NewClientFromEnv().GetProduct(ctx, *plan.PolarProductID)
	if err != nil {
		return SeatPrice{}, err
	}
	revision := product.Revision()
	if revision.IsZero() {
		return SeatPrice{}, errors.New("Polar product has no revision")
	}
	price, invalid := product.ActiveSeatPrice(plan.SeatLimit)
	var verified bool
	err = db.Transaction(func(tx *gorm.DB) error {
		current, err := billingmodels.LockBillingPlanByProduct(tx, product.ID)
		if err != nil {
			return err
		}
		if current.ID != plan.ID || !current.UsesPolarSeatPrice() || !reflect.DeepEqual(current.SeatLimit, plan.SeatLimit) {
			return errors.New("billing plan changed during Polar price validation")
		}
		if previous := current.PolarProductRevision; previous != nil && !revision.After(*previous) {
			verified = revision.Equal(*previous) && invalid == nil && !current.PolarCheckoutUnavailable &&
				current.PolarPriceID != nil && *current.PolarPriceID == price.ID && current.PriceCents == price.Cents
			return nil
		}
		if invalid != nil {
			return current.UpdatePolarPrice(tx, revision, nil, 0)
		}
		verified = true
		return current.UpdatePolarPrice(tx, revision, &price.ID, price.Cents)
	})
	if err != nil {
		return SeatPrice{}, err
	}
	if invalid != nil {
		log.WithError(invalid).WithField("polar_product_id", product.ID).Warn("Polar checkout price is unsupported")
	}
	if !verified || (seats != nil && price.MaxSeats != nil && *seats > *price.MaxSeats) {
		return SeatPrice{}, fmt.Errorf("%w for product %s", ErrCatalogPriceUnavailable, product.ID)
	}
	return price, nil
}
