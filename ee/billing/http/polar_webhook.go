package billinghttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	log "github.com/sirupsen/logrus"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/ee/billing/seatrenewal"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"gorm.io/gorm"
)

func (s *Server) handlePolarWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, config.MaxWebhookPayloadSize))
	if err != nil {
		http.Error(w, "unable to read webhook body", http.StatusBadRequest)
		return
	}

	event, err := polar.VerifyAndParseWebhook(r.Header, body, polar.WebhookSecret())
	if errors.Is(err, polar.ErrWebhookSecretMissing) || errors.Is(err, polar.ErrInvalidWebhookSignature) {
		http.Error(w, "invalid webhook signature", http.StatusForbidden)
		return
	}
	if errors.Is(err, polar.ErrUnsupportedWebhookEvent) {
		var unsupported *polar.UnsupportedWebhookEventError
		if errors.As(err, &unsupported) {
			log.WithField("polar_event_type", unsupported.EventType).Info("ignored unsupported polar webhook event type")
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if errors.Is(err, polar.ErrUnusableWebhookPayload) {
		log.WithError(err).Error("ignored polar webhook payload that cannot be applied")
		acceptPolarWebhook(w)
		return
	}
	if err != nil {
		log.WithError(err).Warn("rejected polar webhook payload")
		http.Error(w, "invalid webhook payload", http.StatusBadRequest)
		return
	}
	if !billingmodels.BillingEnabled() {
		acceptPolarWebhook(w)
		return
	}
	if event.APIVersionMismatch() {
		log.WithFields(log.Fields{
			"polar_event_type":         event.Type,
			"polar_api_version_pinned": polar.APIVersion(),
			"polar_api_version_served": event.APIVersion,
		}).Warn("polar webhook uses a different api version than the pinned one")
	}

	if event.ProductID != "" {
		if err := applyPolarProductUpdate(r.Context(), database.DB(r.Context()), event.ProductID); err != nil {
			log.WithError(err).WithField("polar_product_id", event.ProductID).Error("failed to sync polar product price")
			http.Error(w, "unable to sync product price", http.StatusServiceUnavailable)
			return
		}
		acceptPolarWebhook(w)
		return
	}
	if event.Subscription != nil {
		if err := polar.ApplySubscriptionEvent(r.Context(), database.DB(r.Context()), event.Subscription); err != nil {
			if polar.IsPermanentApplyError(err) {
				// A webhook for a deleted organization already wrote its own
				// error log with the subscription details. The generic
				// permanent-apply log would only duplicate it.
				if !errors.Is(err, polar.ErrSubscriptionForDeletedOrganization) {
					polar.LogPermanentApply(nil, err)
				}
				acceptPolarWebhook(w)
				return
			}
			log.WithError(err).Error("failed to apply polar subscription")
			http.Error(w, "unable to apply subscription", http.StatusInternalServerError)
			return
		}
		acceptPolarWebhook(w)
		return
	}

	var lookup polar.CreditPackLookup
	if polar.Configured() {
		lookup = polar.NewClientFromEnv()
	}
	if event.Order == nil {
		log.Error("ignored polar webhook with no order payload")
		acceptPolarWebhook(w)
		return
	}
	if err := polar.ApplyOrderEvent(r.Context(), database.DB(r.Context()), event.Order, lookup); err != nil {
		if polar.IsPermanentApplyError(err) {
			polar.LogPermanentApply(event.Order, err)
			acceptPolarWebhook(w)
			return
		}
		log.WithError(err).WithField("polar_order_id", event.Order.Data.ID).Error("failed to apply polar order")
		http.Error(w, "unable to apply order", http.StatusInternalServerError)
		return
	}

	acceptPolarWebhook(w)
}

func applyPolarProductUpdate(ctx context.Context, db *gorm.DB, productID string) error {
	if err := polar.ApplyProductUpdate(ctx, db, productID); err != nil {
		return err
	}
	plans, err := billingmodels.ListSeatRenewalSyncPlansByProduct(db, productID)
	if err != nil {
		return err
	}
	reconciler := seatrenewal.NewReconciler(db, polar.NewClientFromEnv())
	for _, plan := range plans {
		if _, err := reconciler.Reconcile(ctx, plan.OrganizationID); err != nil {
			return fmt.Errorf("reconcile subscription price for organization %s: %w", plan.OrganizationID, err)
		}
	}
	return nil
}

func acceptPolarWebhook(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "accepted"})
}
