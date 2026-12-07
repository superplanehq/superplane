package organizations

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/ee/billing/entitlements"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/ee/billing/pricebook"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/grpc/organizationref"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"gorm.io/gorm"
)

func DescribeOrganizationBilling(
	ctx context.Context,
	orgID string,
	_ *pb.DescribeOrganizationBillingRequest,
) (*pb.DescribeOrganizationBillingResponse, error) {
	organizationID, err := organizationref.Resolve(ctx, orgID)
	if err != nil {
		return nil, err
	}

	db := database.DB(ctx)
	billingEnabled, hasCustomer := billingState(ctx, organizationID)
	checkoutPending := false
	if billingEnabled {
		checkoutPending, err = subscriptionCheckoutPending(ctx, organizationID)
		if err != nil {
			return nil, grpcerrors.Internal(err, "Could not load checkout status.")
		}
	}
	plan, err := billingmodels.ResolveOrganizationBillingPlan(db, organizationID)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to describe organization billing")
	}
	renewalPrice := plan.PolarSeatPriceCents
	if billingmodels.BillingEnabled() && (plan.IsPaidPerSeat() || (plan.PurchasedSeats != nil && billingmodels.PolarSubscriptionIsPaymentBlocked(plan.PolarSubscriptionStatus))) {
		plan = resolveSubscriptionSeatPrice(ctx, db, plan)
		renewalPrice = subscriptionRenewalSeatPrice(ctx, plan)
	}

	productFeatures, err := plan.ResolveProductFeatures(db)
	if err != nil {
		return nil, grpcerrors.Internal(err, "Could not load product permissions.")
	}

	credit, err := billingmodels.DescribeOrganizationLLMCredit(db, organizationID)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to describe organization billing")
	}

	hasCard := false
	if billingEnabled && hasCustomer {
		snapshot, readErr := polar.NewClientFromEnv().PaymentMethods(ctx, organizationID.String())
		if readErr != nil {
			return nil, polarBillingError(readErr, "Could not verify the payment method.")
		}
		hasCard = snapshot.HasUsableMethod()
		polar.ObservePaymentMethods(ctx, organizationID, snapshot)
	}
	available := []*pb.BillingPlanOption{}
	checkoutEnabled := false
	if billingEnabled {
		catalog, err := billingmodels.ListBillingPlans(db)
		if err != nil {
			return nil, grpcerrors.Internal(err, "Could not load billing plans.")
		}
		override, err := billingmodels.FindOrganizationSeatLimitOverride(db, organizationID)
		if err != nil {
			return nil, grpcerrors.Internal(err, "Could not load seat limits.")
		}
		for _, item := range catalog {
			if item.Visibility != "public" || item.Category != "paid" {
				continue
			}
			checkoutEnabled = checkoutEnabled || (item.PolarProductID != nil && !item.PolarCheckoutUnavailable)
			maximum := entitlements.SeatMaximum(item.SeatLimit, override)
			var seatMaximum *int32
			if maximum != nil {
				seatMaximum = new(int32(*maximum))
			}
			var parallelTaskLimit *int32
			if item.ParallelTaskLimit != nil {
				parallelTaskLimit = new(int32(*item.ParallelTaskLimit))
			}
			available = append(available, &pb.BillingPlanOption{
				Key: item.Key, Name: item.Name, PriceCents: item.PriceCents,
				PerSeat: item.PerSeat, SeatMaximum: seatMaximum, ParallelTaskLimit: parallelTaskLimit,
				RequirePaymentMethod: item.RequirePaymentMethod,
				SubscriptionRequired: item.PerSeat || item.PolarProductID != nil || item.PriceCents != 0,
				CheckoutUnavailable:  item.PolarCheckoutUnavailable,
			})
		}
	}
	response := &pb.DescribeOrganizationBillingResponse{
		Plan:                        plan.Plan,
		ProductFeatures:             productFeatures,
		RequirePaymentMethod:        billingmodels.BillingEnabled() && plan.Catalog.RequirePaymentMethod,
		HasPaymentMethod:            hasCard,
		AvailablePlans:              available,
		PlanName:                    plan.Catalog.Name,
		PlanCategory:                plan.Catalog.Category,
		PlanPriceCents:              plan.Catalog.PriceCents,
		PlanPerSeat:                 plan.Catalog.PerSeat,
		CatalogKey:                  plan.Catalog.Key,
		HostedExecutionAllowed:      !billingmodels.BillingEnabled() || plan.AllowsHostedExecution(time.Now()) && (!plan.Catalog.RequirePaymentMethod || hasCard),
		HostedCreditAvailable:       !billingmodels.BillingEnabled() || credit.RemainingMicros > 0,
		PlanSource:                  plan.PlanSource,
		PolarSubscriptionStatus:     plan.PolarSubscriptionStatus,
		TrialEndsAt:                 protoTimestamp(plan.TrialEndsAt),
		CurrentPeriodStart:          protoTimestamp(plan.CurrentPeriodStart),
		CurrentPeriodEnd:            protoTimestamp(plan.CurrentPeriodEnd),
		CreditPurchaseAllowed:       plan.AllowsCreditPurchase(),
		BillingEnabled:              billingEnabled,
		SubscriptionCheckoutEnabled: checkoutEnabled,
		SubscriptionCheckoutPending: checkoutPending,
		HasBillingCustomer:          hasCustomer,
		RemainingCreditCents:        pricebook.MicrosToCents(credit.RemainingMicros),
		IncludedRemainingCents:      pricebook.MicrosToCents(credit.IncludedRemainingMicros),
		PurchasedRemainingCents:     pricebook.MicrosToCents(credit.PurchasedRemainingMicros),
		WelcomeRemainingCents:       pricebook.MicrosToCents(credit.WelcomeRemainingMicros),
		AdminRemainingCents:         pricebook.MicrosToCents(credit.AdminRemainingMicros),
		CancelAtPeriodEnd:           plan.CancelAtPeriodEnd,
	}
	if !billingmodels.BillingEnabled() {
		return response, nil
	}
	response.ExpectedRenewalSeatPriceCents = renewalPrice
	if err := describePastDue(db, plan, response); err != nil {
		return nil, err
	}

	lastSeatPurchase, err := billingmodels.FindLatestSeatPurchase(db, organizationID)
	if err != nil {
		return nil, grpcerrors.Internal(err, "Could not load the last seat purchase.")
	}
	response.LastSeatPurchase = seatPurchaseToProto(lastSeatPurchase)

	seats, err := entitlements.ResolveSeatsForPlan(db, organizationID, plan)
	if err != nil {
		return nil, grpcerrors.Internal(err, "Could not load seat usage.")
	}
	response.OccupiedSeats = new(int32(seats.Occupied))
	response.PendingInvitationSeats = new(int32(seats.PendingInvitations))
	if seats.Invitable != nil {
		response.InvitableSeats = new(int32(*seats.Invitable))
	}
	if seats.PaymentBlocked {
		// The plan row can already be off per-seat, but the stored seats still
		// describe who can use the workspace.
		response.PurchasedSeats = new(int32(*seats.Purchased))
		response.SubscriptionPriceUnavailable = plan.PolarSeatPriceCents == nil
		if seats.RenewalQuantity != nil {
			response.ExpectedRenewalSeats = new(int32(*seats.RenewalQuantity))
			if price := renewalPrice; price != nil {
				response.ExpectedRenewalCents = new(int64(*seats.RenewalQuantity) * *price)
			}
		}
		if response.PlanPerSeat {
			response.PlanPriceCents = 0
			if plan.PolarSeatPriceCents != nil {
				response.PlanPriceCents = *plan.PolarSeatPriceCents
				response.CurrentMonthlyTotalCents = new(int64(*seats.Purchased) * *plan.PolarSeatPriceCents)
			}
		}
		return response, nil
	}
	if !seats.PerSeat {
		return response, nil
	}

	response.PurchasedSeats = new(int32(*seats.Purchased))
	response.AvailableSeats = new(int32(*seats.Available))
	price := plan.PolarSeatPriceCents
	response.SubscriptionPriceUnavailable = price == nil
	response.PlanPriceCents = 0
	if price != nil {
		response.PlanPriceCents = *price
		response.CurrentMonthlyTotalCents = new(int64(*seats.Purchased) * *price)
	}
	// A plan without paid seats has no renewal count until it is repaired.
	if seats.RenewalQuantity != nil {
		response.ExpectedRenewalSeats = new(int32(*seats.RenewalQuantity))
		if renewalPrice != nil {
			response.ExpectedRenewalCents = new(int64(*seats.RenewalQuantity) * *renewalPrice)
		}
	}
	if seats.PlanMaximum != nil {
		response.PlanMaximumSeats = new(int32(*seats.PlanMaximum))
	}
	if price == nil {
		response.PurchasableSeats = new(int32(0))
	} else if seats.Purchasable != nil {
		response.PurchasableSeats = new(int32(*seats.Purchasable))
	}
	return response, nil
}

func subscriptionRenewalSeatPrice(ctx context.Context, plan *billingmodels.OrganizationBillingPlan) *int64 {
	current := plan.PolarSeatPriceCents
	if plan.CancelAtPeriodEnd {
		return nil
	}
	if current == nil || !plan.Catalog.UsesPolarSeatPrice() || plan.Catalog.PolarPriceID == nil || *current == plan.Catalog.PriceCents {
		return current
	}
	if plan.PolarSubscriptionID == nil || !polar.Configured() {
		return nil
	}
	subscription, err := polar.NewClientFromEnv().GetSubscription(ctx, *plan.PolarSubscriptionID)
	if err != nil {
		log.WithError(err).WithField("organization_id", plan.OrganizationID).Warn("renewal seat price is unavailable")
		return nil
	}
	if subscription.ID != *plan.PolarSubscriptionID || subscription.ProductID != *plan.Catalog.PolarProductID ||
		subscription.CancelAtPeriodEnd || subscription.PauseAtPeriodEnd || plan.CurrentPeriodEnd == nil ||
		!subscription.CurrentPeriodEnd.Time.Equal(*plan.CurrentPeriodEnd) ||
		(plan.PolarModifiedAt != nil && subscription.ModifiedAt.Time.Before(*plan.PolarModifiedAt)) {
		return nil
	}
	price, err := subscription.SeatPrice()
	if err != nil || price.Cents != *current {
		return nil
	}
	pending := subscription.PendingUpdate
	if pending == nil || pending.ProductID == nil {
		return current
	}
	// Polar resolves a scheduled product's current price when the next period starts.
	if *pending.ProductID != subscription.ProductID || !pending.AppliesAt.Time.Equal(subscription.CurrentPeriodEnd.Time) ||
		plan.Catalog.PolarCheckoutUnavailable {
		return nil
	}
	return new(plan.Catalog.PriceCents)
}

func resolveSubscriptionSeatPrice(ctx context.Context, db *gorm.DB, plan *billingmodels.OrganizationBillingPlan) *billingmodels.OrganizationBillingPlan {
	if plan.PolarSeatPriceCents != nil || plan.PolarSubscriptionID == nil || !polar.Configured() {
		return plan
	}
	if err := polar.BackfillSubscriptionSeatPrice(ctx, db, plan); err != nil {
		log.WithError(err).WithField("organization_id", plan.OrganizationID).Warn("subscription seat price is unavailable")
		return plan
	}
	updated, err := billingmodels.ResolveOrganizationBillingPlan(db, plan.OrganizationID)
	if err != nil {
		log.WithError(err).WithField("organization_id", plan.OrganizationID).Warn("could not load the subscription seat price")
		return plan
	}
	return updated
}

// describePastDue reports when a failed renewal payment started and, while a
// grace period keeps Team features on, when they end.
func describePastDue(db *gorm.DB, plan *billingmodels.OrganizationBillingPlan, response *pb.DescribeOrganizationBillingResponse) error {
	if !billingmodels.PolarSubscriptionIsPastDue(plan.PolarSubscriptionStatus) || plan.PastDueSince == nil {
		return nil
	}
	response.PaymentFailedAt = protoTimestamp(plan.PastDueSince)
	if !plan.IsActiveBusiness() {
		return nil
	}
	graceDays, err := billingmodels.GetPastDueGraceDays(db)
	if err != nil {
		return grpcerrors.Internal(err, "Could not load billing settings.")
	}
	response.PaidAccessEndsAt = protoTimestamp(plan.PastDueAccessEndsAt(graceDays))
	return nil
}

func SyncOrganizationBilling(
	ctx context.Context,
	orgID string,
	req *pb.SyncOrganizationBillingRequest,
) (*pb.DescribeOrganizationBillingResponse, error) {
	organizationID, err := organizationref.Resolve(ctx, orgID)
	if err != nil {
		return nil, err
	}

	if !billingmodels.BillingEnabled() {
		return nil, grpcerrors.FailedPrecondition(nil, "hosted billing is not configured")
	}

	if err := polar.SyncOrganizationSubscription(ctx, database.DB(ctx), organizationID); err != nil {
		log.WithError(err).WithField("organization_id", organizationID.String()).Warn("failed to sync Polar subscription")
	}
	reconcileSeatPurchase(ctx, database.DB(ctx), organizationID)

	return DescribeOrganizationBilling(ctx, orgID, &pb.DescribeOrganizationBillingRequest{Id: req.GetId()})
}

func CreateBusinessCheckout(
	ctx context.Context,
	orgID string,
	_ *pb.CreateBusinessCheckoutRequest,
	_ string,
	_ string,
) (*pb.CreateBusinessCheckoutResponse, error) {
	organizationID, err := organizationref.Resolve(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if !billingmodels.BillingEnabled() || !polar.Configured() {
		return nil, grpcerrors.FailedPrecondition(nil, "Business checkout is not configured")
	}
	productID, err := polar.BusinessCheckoutProductID(database.DB(ctx))
	if err != nil {
		return nil, grpcerrors.Internal(err, "Could not load billing plans.")
	}
	if productID == "" {
		return nil, grpcerrors.FailedPrecondition(nil, "Business checkout is not configured")
	}

	current, err := billingmodels.FindOrganizationBillingPlan(database.DB(ctx), organizationID)
	if err != nil {
		return nil, grpcerrors.Internal(err, "Could not load the current plan.")
	}
	if current != nil && billingmodels.PolarSubscriptionIsPastDue(current.PolarSubscriptionStatus) {
		return nil, grpcerrors.FailedPrecondition(nil, "The last renewal payment failed. Update the payment method to recover the current subscription.")
	}
	return nil, grpcerrors.FailedPrecondition(nil, "Select a plan in Billing.")
}

func businessCheckoutSuccessURL(baseURL string, organizationID uuid.UUID) string {
	origin := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if origin == "" {
		origin = strings.TrimRight(strings.TrimSpace(os.Getenv("BASE_URL")), "/")
	}
	return origin + "/" + organizationID.String() + "/organization/billing?subscribed=1&checkout_id={CHECKOUT_ID}"
}

func CancelOrganizationSubscription(
	ctx context.Context,
	orgID string,
	req *pb.CancelOrganizationSubscriptionRequest,
) (*pb.DescribeOrganizationBillingResponse, error) {
	organizationID, err := organizationref.Resolve(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if !billingmodels.BillingEnabled() {
		return nil, grpcerrors.FailedPrecondition(nil, "Subscription checkout is not configured.")
	}
	if err := polar.CancelOrganizationSubscription(ctx, database.DB(ctx), organizationID); err != nil {
		return nil, subscriptionCancelError(err, "Could not cancel the subscription.")
	}
	return DescribeOrganizationBilling(ctx, orgID, &pb.DescribeOrganizationBillingRequest{Id: req.GetId()})
}

func ResumeOrganizationSubscription(
	ctx context.Context,
	orgID string,
	req *pb.ResumeOrganizationSubscriptionRequest,
) (*pb.DescribeOrganizationBillingResponse, error) {
	organizationID, err := organizationref.Resolve(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if !billingmodels.BillingEnabled() {
		return nil, grpcerrors.FailedPrecondition(nil, "Subscription checkout is not configured.")
	}
	if err := polar.ResumeOrganizationSubscription(ctx, database.DB(ctx), organizationID); err != nil {
		return nil, subscriptionCancelError(err, "Could not resume the subscription.")
	}
	return DescribeOrganizationBilling(ctx, orgID, &pb.DescribeOrganizationBillingRequest{Id: req.GetId()})
}

func subscriptionCancelError(err error, fallback string) error {
	switch {
	case errors.Is(err, polar.ErrSubscriptionCheckoutDisabled):
		return grpcerrors.FailedPrecondition(err, "Subscription checkout is not configured.")
	case errors.Is(err, polar.ErrAdminPlanCannotCancel):
		return grpcerrors.FailedPrecondition(err, "An admin plan cannot be canceled from Billing.")
	case errors.Is(err, polar.ErrSubscriptionNotCancelable), polar.IsNotFound(err):
		return grpcerrors.FailedPrecondition(err, "This organization has no subscription to cancel.")
	case errors.Is(err, polar.ErrSubscriptionAlreadyCanceling):
		return grpcerrors.FailedPrecondition(err, "The subscription is already set to end at the period end.")
	case errors.Is(err, polar.ErrSubscriptionNotCanceling):
		return grpcerrors.FailedPrecondition(err, "The subscription is not set to end at the period end.")
	default:
		return polarBillingError(err, fallback)
	}
}
