package workers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"time"

	"golang.org/x/sync/semaphore"
	"gorm.io/gorm"

	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/oidc"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
)

type IntegrationRequestWorker struct {
	semaphore       *semaphore.Weighted
	registry        *registry.Registry
	encryptor       crypto.Encryptor
	oidcProvider    oidc.Provider
	baseURL         string
	webhooksBaseURL string
}

func NewIntegrationRequestWorker(encryptor crypto.Encryptor, registry *registry.Registry, oidcProvider oidc.Provider, baseURL string, webhooksBaseURL string) *IntegrationRequestWorker {
	return &IntegrationRequestWorker{
		encryptor:       encryptor,
		registry:        registry,
		oidcProvider:    oidcProvider,
		baseURL:         baseURL,
		webhooksBaseURL: webhooksBaseURL,
		semaphore:       semaphore.NewWeighted(25),
	}
}

// requestLeaseDuration is how far into the future a claimed request's run_at is
// pushed while it is processed. It is simultaneously (a) the worst-case recovery
// latency for a request whose worker died mid-process (it becomes due again once
// the lease expires) and (b) a lower bound that must exceed the longest expected
// Sync/HandleHook duration, so a request still legitimately in flight is never
// re-leased by another worker.
const requestLeaseDuration = 5 * time.Minute

func (w *IntegrationRequestWorker) Start(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			requests, err := models.ListIntegrationRequests(database.DB(ctx), slices.Collect(maps.Keys(w.registry.Integrations)))
			if err != nil {
				w.log("Error finding app installation requests: %v", err)
			}

			for _, request := range requests {
				if err := w.semaphore.Acquire(context.Background(), 1); err != nil {
					w.log("Error acquiring semaphore: %v", err)
					continue
				}

				go func(request models.IntegrationRequest) {
					defer w.semaphore.Release(1)

					if err := w.LockAndProcessRequest(request); err != nil {
						w.log("Error processing request %s: %v", request.ID, err)
					}
				}(request)
			}
		}
	}
}

// LockAndProcessRequest leases a request before calling the provider.
//
//   - Phase 1 (short tx): Lease the request by pushing run_at past the work window
//   - Phase 2: Run integration.Sync / HandleHook. Linear sync commits credential changes before loading the workspace.
//   - Phase 3 (short tx): Persist instance state and mark the request completed
func (w *IntegrationRequestWorker) LockAndProcessRequest(request models.IntegrationRequest) error {
	claimed, err := w.claimRequest(request)
	if err != nil {
		return err
	}
	if claimed == nil {
		// Already claimed by another worker, or no longer due.
		return nil
	}

	return w.processRequest(claimed)
}

// claimRequest leases the request in a short transaction by pushing its run_at
// past the work window, so the poll loop (which only lists due pending requests)
// will not pick it up again while the external work runs outside this transaction.
// Returns nil if the request was already picked up by another worker.
func (w *IntegrationRequestWorker) claimRequest(request models.IntegrationRequest) (*models.IntegrationRequest, error) {
	var claimed *models.IntegrationRequest

	err := database.Conn().Transaction(func(tx *gorm.DB) error {
		r, err := models.LeaseIntegrationRequest(tx, request.ID, requestLeaseDuration, slices.Collect(maps.Keys(w.registry.Integrations)))
		if err != nil {
			return err
		}

		claimed = r
		return nil
	})

	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			w.log("Request %s already being processed - skipping", request.ID)
			return nil, nil
		}
		return nil, fmt.Errorf("failed to lease request %s: %w", request.ID, err)
	}

	return claimed, nil
}

func (w *IntegrationRequestWorker) processRequest(request *models.IntegrationRequest) error {
	switch request.Type {
	case models.IntegrationRequestTypeSync, models.IntegrationRequestTypeLinearWorkspaceSync:
		return w.syncIntegration(request)
	case models.IntegrationRequestTypeInvokeAction:
		return w.invokeIntegrationAction(request)
	}

	return fmt.Errorf("unsupported integration request type %s", request.Type)
}

func (w *IntegrationRequestWorker) syncIntegration(request *models.IntegrationRequest) error {
	db := database.Conn()

	instance, err := models.FindUnscopedIntegrationInTransaction(db, request.AppInstallationID)
	if request.Type == models.IntegrationRequestTypeLinearWorkspaceSync && errors.Is(err, gorm.ErrRecordNotFound) {
		return request.Complete(db)
	}
	if err != nil {
		return fmt.Errorf("failed to find integration: %v", err)
	}
	if instance.AppName == "linear" {
		return w.syncLinearIntegration(db, instance, request)
	}
	// Other integrations do not hold the transaction during provider I/O.
	if err := w.runIntegrationSync(db, instance); err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		return saveIntegrationSync(tx, instance, request)
	})
}

func (w *IntegrationRequestWorker) syncLinearIntegration(db *gorm.DB, instance *models.Integration, request *models.IntegrationRequest) error {
	ctx := core.SyncContext{
		Context:         context.Background(),
		BaseURL:         w.baseURL,
		WebhooksBaseURL: w.webhooksBaseURL,
		OrganizationID:  instance.OrganizationID.String(),
		Logger:          logging.ForIntegration(*instance),
	}
	if request.Type == models.IntegrationRequestTypeLinearWorkspaceSync {
		version := request.Spec.Data().LinearWorkspaceVersion
		if version == nil || instance.UpdatedAt == nil || !version.Equal(*instance.UpdatedAt) {
			return request.Complete(db)
		}
		_, err := contexts.FinishLinearSync(db, w.registry, w.encryptor, instance, ctx, request)
		return err
	}
	provider, err := w.registry.GetIntegration(instance.AppName)
	if err != nil {
		return err
	}
	var snapshot *models.Integration
	err = db.Transaction(func(tx *gorm.DB) error {
		current, err := models.LockActiveIntegration(tx, instance.OrganizationID, instance.ID)
		if err != nil {
			return err
		}
		_, _, binding := current.LinearOAuthAttempt()
		if binding.SessionID != "" || current.LinearOAuthClaim() != "" {
			return request.Complete(tx)
		}
		prepare := ctx
		prepare.DB = tx
		prepare.HTTP = w.registry.HTTPContextInTransaction(tx)
		prepare.Integration = contexts.NewIntegrationContext(tx, nil, current, w.encryptor, w.registry, nil)
		prepare.Configuration = current.Configuration.Data()
		prepare.Logger.WithField("source", "sync").Info("Integration operation may write secrets")
		connected, err := contexts.PrepareLinearSync(provider, current, prepare)
		if err != nil {
			return err
		}
		if err := saveIntegrationSync(tx, current, request); err != nil || !connected {
			return err
		}
		snapshot, err = models.FindIntegrationInTransaction(tx, current.OrganizationID, current.ID)
		return err
	})
	if err != nil || snapshot == nil {
		return err
	}
	_, err = contexts.FinishLinearSync(db, w.registry, w.encryptor, snapshot, ctx, nil)
	return err
}

func (w *IntegrationRequestWorker) runIntegrationSync(db *gorm.DB, instance *models.Integration) error {
	integration, err := w.registry.GetIntegration(instance.AppName)
	if err != nil {
		return fmt.Errorf("integration %s not found", instance.AppName)
	}

	integrationCtx := contexts.NewIntegrationContext(db, nil, instance, w.encryptor, w.registry, nil)
	logging.ForIntegration(*instance).WithField("source", "sync").Info("Integration operation may write secrets")
	network := w.registry.HTTPContext()
	syncErr := integration.Sync(core.SyncContext{
		Context:         context.Background(),
		DB:              db,
		Logger:          logging.ForIntegration(*instance),
		HTTP:            network,
		DialTCP:         network.DialTCP,
		Integration:     integrationCtx,
		Configuration:   instance.Configuration.Data(),
		BaseURL:         w.baseURL,
		WebhooksBaseURL: w.webhooksBaseURL,
		OrganizationID:  instance.OrganizationID.String(),
		OIDC:            w.oidcProvider,
	})

	if syncErr != nil {
		instance.State = models.IntegrationStateError
		instance.StateDescription = fmt.Sprintf("Sync failed: %v", syncErr)
	} else {
		instance.StateDescription = ""
	}
	return nil
}

func saveIntegrationSync(tx *gorm.DB, instance *models.Integration, request *models.IntegrationRequest) error {
	if err := tx.Save(instance).Error; err != nil {
		return fmt.Errorf("failed to save integration after sync: %v", err)
	}
	return request.Complete(tx)
}

func (w *IntegrationRequestWorker) invokeIntegrationAction(request *models.IntegrationRequest) error {
	db := database.Conn()

	integration, err := models.FindUnscopedIntegrationInTransaction(db, request.AppInstallationID)
	if err != nil {
		return fmt.Errorf("failed to find app installation: %v", err)
	}

	spec := request.Spec.Data()
	hookProvider, _, err := w.registry.FindIntegrationHook(integration.AppName, spec.InvokeAction.ActionName)
	if err != nil {
		return fmt.Errorf("failed to find hook: %v", err)
	}

	//
	// Phase 2: run the action hook outside any transaction.
	//
	logger := logging.ForIntegration(*integration)
	integrationCtx := contexts.NewIntegrationContext(db, nil, integration, w.encryptor, w.registry, nil)
	logger.WithField("source", "integration_action").Info("Integration operation may write secrets")
	hookCtx := core.IntegrationHookContext{
		WebhooksBaseURL: w.webhooksBaseURL,
		Name:            spec.InvokeAction.ActionName,
		Parameters:      spec.InvokeAction.Parameters,
		Configuration:   integration.Configuration.Data(),
		Logger:          logger,
		Integration:     integrationCtx,
		HTTP:            w.registry.HTTPContext(),
	}

	hookErr := hookProvider.HandleHook(hookCtx)
	if hookErr != nil {
		logger.Errorf("error handling action: %v", hookErr)
	}

	//
	// Phase 3: persist instance state and complete the claimed request.
	//
	err = database.Conn().Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(integration).Error; err != nil {
			logger.Errorf("failed to save integration %s: %v", integration.ID, err)
			return fmt.Errorf("failed to save integration: %w", err)
		}

		if hookErr != nil {
			return request.Retry(tx, hookErr)
		}
		return request.Complete(tx)
	})
	if err != nil {
		return err
	}
	if hookErr != nil {
		return fmt.Errorf("integration hook failed: %w", hookErr)
	}
	return nil
}

func (w *IntegrationRequestWorker) log(format string, v ...any) {
	log.Printf("[IntegrationRequestWorker] "+format, v...)
}
