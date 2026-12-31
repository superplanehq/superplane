package workers

import (
	"context"
	"time"

	log "github.com/sirupsen/logrus"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/database"
)

// RunSponsorshipGrants catches up on startup and refreshes due grants without a Polar subscription.
func RunSponsorshipGrants(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := billingmodels.SyncSponsorshipGrants(database.DB(ctx), time.Now()); err != nil {
			log.WithError(err).Error("Failed to refresh sponsorship credits")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
