package workers

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/semaphore"
	"gorm.io/gorm"

	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/storedfiles"
)

type OrganizationCleanupWorker struct {
	semaphore *semaphore.Weighted
	logger    *log.Entry
}

func NewOrganizationCleanupWorker() *OrganizationCleanupWorker {
	return &OrganizationCleanupWorker{
		semaphore: semaphore.NewWeighted(10),
		logger:    log.WithFields(log.Fields{"worker": "OrganizationCleanupWorker"}),
	}
}

func (w *OrganizationCleanupWorker) Start(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case tickTime := <-ticker.C:
			organizations, err := models.ListDeletedOrganizations()
			if err != nil {
				w.logger.Errorf("Error finding deleted organizations: %v", err)
				continue
			}

			for _, organization := range organizations {
				if deletedResourceWithinGracePeriod(organization.DeletedAt.Time, tickTime) {
					continue
				}

				if err := w.semaphore.Acquire(context.Background(), 1); err != nil {
					w.logger.Errorf("Error acquiring semaphore: %v", err)
					continue
				}

				go func(organization models.Organization) {
					defer w.semaphore.Release(1)

					if err := w.LockAndProcessOrganization(organization); err != nil {
						w.logger.Errorf("Error processing organization %s: %v", organization.ID, err)
					}
				}(organization)
			}
		}
	}
}

func (w *OrganizationCleanupWorker) LockAndProcessOrganization(organization models.Organization) error {
	if deletedResourceWithinGracePeriod(organization.DeletedAt.Time, time.Now()) {
		return nil
	}

	return database.Conn().Transaction(func(tx *gorm.DB) error {
		lockedOrganization, err := models.LockDeletedOrganization(tx, organization.ID)
		if err != nil {
			w.logger.Infof("Organization %s already being processed - skipping", organization.ID)
			return nil
		}

		return w.processOrganization(tx, *lockedOrganization)
	})
}

func (w *OrganizationCleanupWorker) processOrganization(tx *gorm.DB, organization models.Organization) error {
	if !organization.DeletedAt.Valid {
		return nil
	}

	var remainingCanvases int64
	err := tx.Unscoped().Model(&models.Canvas{}).Where("organization_id = ?", organization.ID).Count(&remainingCanvases).Error
	if err != nil {
		return fmt.Errorf("count remaining canvases: %w", err)
	}

	if remainingCanvases > 0 {
		return nil
	}

	integrations, err := models.ListMaybeDeletedIntegrationsByOrganizationInTransaction(tx, organization.ID)
	if err != nil {
		return fmt.Errorf("list organization integrations: %w", err)
	}

	for _, integration := range integrations {
		if integration.DeletedAt.Valid {
			continue
		}

		webhooks, err := models.ListIntegrationWebhooks(tx, integration.ID)
		if err != nil {
			return fmt.Errorf("list integration webhooks for %s: %w", integration.ID, err)
		}

		for _, webhook := range webhooks {
			if err := tx.Delete(&webhook).Error; err != nil {
				return fmt.Errorf("soft delete webhook %s: %w", webhook.ID, err)
			}
		}

		if err := integration.SoftDeleteInTransaction(tx); err != nil {
			return fmt.Errorf("soft delete integration %s: %w", integration.ID, err)
		}
	}

	var remainingIntegrations int64
	err = tx.Unscoped().Model(&models.Integration{}).Where("organization_id = ?", organization.ID).Count(&remainingIntegrations).Error
	if err != nil {
		return fmt.Errorf("count remaining integrations: %w", err)
	}

	if remainingIntegrations > 0 {
		return nil
	}

	if err := models.SoftDeleteOrganizationFactories(tx, organization.ID); err != nil {
		return fmt.Errorf("soft delete organization factories: %w", err)
	}

	remainingFactories, err := models.CountFactoriesByOrganization(tx, organization.ID)
	if err != nil {
		return fmt.Errorf("count remaining factories: %w", err)
	}
	if remainingFactories > 0 {
		return nil
	}

	if err := deleteOrganizationFileObjects(tx, organization.ID); err != nil {
		return fmt.Errorf("delete organization files: %w", err)
	}

	var remainingFiles int64
	if err := tx.Model(&models.File{}).Where("organization_id = ?", organization.ID).Limit(1).Count(&remainingFiles).Error; err != nil {
		return fmt.Errorf("count remaining organization files: %w", err)
	}
	if remainingFiles > 0 {
		return nil
	}

	if err := models.DeleteMetadataForOrganization(tx, models.DomainTypeOrganization, organization.ID.String()); err != nil {
		return fmt.Errorf("delete organization role metadata: %w", err)
	}

	if err := tx.Where("domain_type = ?", models.DomainTypeOrganization).Where("domain_id = ?", organization.ID).Delete(&models.Secret{}).Error; err != nil {
		return fmt.Errorf("delete organization secrets: %w", err)
	}

	drained, err := models.DeleteDrainedOrganizationCodexConnections(tx, organization.ID)
	if err != nil {
		return fmt.Errorf("delete organization Codex connections: %w", err)
	}
	if !drained {
		return nil
	}
	drained, err = models.DrainOrganizationClaudeConnections(tx, organization.ID, time.Now())
	if err != nil {
		return fmt.Errorf("drain organization Claude connections: %w", err)
	}
	if !drained {
		return nil
	}
	if err := tx.Unscoped().Where("organization_id = ?", organization.ID).Delete(&models.User{}).Error; err != nil {
		return fmt.Errorf("delete organization users: %w", err)
	}

	if err := tx.Unscoped().Delete(&organization).Error; err != nil {
		return fmt.Errorf("hard delete organization: %w", err)
	}

	w.logger.Infof("Successfully cleaned up organization %s", organization.ID)
	return nil
}

func deleteOrganizationFileObjects(tx *gorm.DB, organizationID uuid.UUID) error {
	files, err := models.ListFilesForOrganization(tx, organizationID, 500)
	if err != nil {
		return err
	}
	provider := blob.Current()
	ctx := context.Background()
	for i := range files {
		if err := storedfiles.DeleteObjectAndRow(ctx, tx, provider, &files[i]); err != nil {
			return err
		}
	}
	return nil
}
