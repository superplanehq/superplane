package polar

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

type SubscriptionPriceClient interface {
	ScheduleSubscriptionPrice(ctx context.Context, subscriptionID, productID string) (*SubscriptionData, error)
}

// ReconcileSubscriptionSeatPrice schedules the current catalog offer without
// changing the paid period, the product, or the seat count.
func ReconcileSubscriptionSeatPrice(ctx context.Context, db *gorm.DB, client SubscriptionPriceClient, orgID uuid.UUID, snapshot SubscriptionData) error {
	if snapshot.Status != billingmodels.PolarSubscriptionStatusActive && snapshot.Status != billingmodels.PolarSubscriptionStatusTrialing {
		return nil
	}
	if snapshot.CancelAtPeriodEnd || snapshot.PauseAtPeriodEnd || snapshot.CurrentPeriodEnd.Time.IsZero() {
		return nil
	}
	if pending := snapshot.PendingUpdate; pending != nil {
		if !pending.AppliesAt.Time.Equal(snapshot.CurrentPeriodEnd.Time) ||
			(pending.ProductID != nil && *pending.ProductID != snapshot.ProductID) {
			return nil
		}
		if pending.ProductID != nil {
			return nil
		}
	}

	var catalog *billingmodels.BillingPlan
	err := db.Transaction(func(tx *gorm.DB) error {
		if _, err := models.LockOrganization(tx, orgID); err != nil {
			return err
		}
		plan, err := billingmodels.FindOrganizationBillingPlan(tx, orgID)
		if err != nil || plan == nil {
			return err
		}
		if plan.PlanSource != billingmodels.BillingPlanSourcePolar || polarSubscriptionID(plan) != snapshot.ID ||
			!plan.Catalog.UsesPolarSeatPrice() || *plan.Catalog.PolarProductID != snapshot.ProductID ||
			plan.Catalog.PolarCheckoutUnavailable || plan.Catalog.PolarPriceID == nil || plan.CancelAtPeriodEnd ||
			plan.CurrentPeriodEnd == nil || !plan.CurrentPeriodEnd.Equal(snapshot.CurrentPeriodEnd.Time) {
			return nil
		}
		if plan.PolarModifiedAt != nil && (snapshot.ModifiedAt.Time.IsZero() ||
			plan.PolarModifiedAt.After(snapshot.ModifiedAt.Time.UTC().Truncate(time.Microsecond))) {
			return nil
		}
		catalog = &plan.Catalog
		return nil
	})
	if err != nil || catalog == nil {
		return err
	}
	current, err := snapshot.SeatPrice()
	if err != nil {
		return err
	}
	if current.ID == *catalog.PolarPriceID && current.Cents == catalog.PriceCents {
		return nil
	}
	updated, err := client.ScheduleSubscriptionPrice(ctx, snapshot.ID, snapshot.ProductID)
	if err != nil {
		return err
	}
	if err := verifyScheduledSubscriptionPrice(snapshot, updated); err != nil {
		return fmt.Errorf("%w: %w", ErrOutcomeUnknown, err)
	}
	return ApplyOrganizationSubscription(ctx, db, orgID, *updated)
}

func verifyScheduledSubscriptionPrice(previous SubscriptionData, updated *SubscriptionData) error {
	if updated == nil || updated.ID != previous.ID || updated.ProductID != previous.ProductID ||
		!updated.CurrentPeriodStart.Time.Equal(previous.CurrentPeriodStart.Time) ||
		!updated.CurrentPeriodEnd.Time.Equal(previous.CurrentPeriodEnd.Time) {
		return errors.New("Polar price update returned a different subscription or billing period")
	}
	if externalID := updated.organizationExternalID(); externalID != "" && externalID != previous.organizationExternalID() {
		return errors.New("Polar price update returned a different customer")
	}
	if !reflect.DeepEqual(updated.Seats, previous.Seats) {
		return errors.New("Polar price update changed the current seat count")
	}
	current, err := updated.SeatPrice()
	before, beforeErr := previous.SeatPrice()
	if err != nil || beforeErr != nil || current.ID != before.ID || current.Cents != before.Cents {
		return errors.New("Polar price update changed the current subscription rate")
	}
	pending := updated.PendingUpdate
	if pending == nil || pending.ProductID == nil || *pending.ProductID != previous.ProductID ||
		!pending.AppliesAt.Time.Equal(previous.CurrentPeriodEnd.Time) {
		return errors.New("Polar did not confirm the price change for the next billing period")
	}
	var previousSeats *int
	if previous.PendingUpdate != nil {
		previousSeats = previous.PendingUpdate.Seats
	}
	if !reflect.DeepEqual(previousSeats, pending.Seats) {
		return errors.New("Polar price update changed the scheduled seat count")
	}
	return nil
}

func (c *Client) ScheduleSubscriptionPrice(ctx context.Context, subscriptionID, productID string) (*SubscriptionData, error) {
	id, product := strings.TrimSpace(subscriptionID), strings.TrimSpace(productID)
	if id == "" || product == "" {
		return nil, errors.New("subscription and product IDs are required")
	}
	var snapshot SubscriptionData
	if err := c.patch(ctx, "/subscriptions/"+url.PathEscape(id), map[string]any{
		"product_id": product, "proration_behavior": "next_period",
	}, &snapshot); err != nil {
		return nil, err
	}
	return &snapshot, nil
}
