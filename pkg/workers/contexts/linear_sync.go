package contexts

import (
	"errors"
	"fmt"
	"time"

	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"gorm.io/gorm"
)

const linearWorkspaceRetryDelay = time.Minute

type linearSyncProvider interface {
	PrepareSync(core.SyncContext) (bool, error)
	LoadWorkspaceMetadata(core.HTTPContext, core.IntegrationContext) error
	FinishSync(core.SyncContext) error
}

// PrepareLinearSync runs under the integration lock. It reports whether to
// load the workspace after committing the credential and integration writes.
func PrepareLinearSync(provider core.Integration, instance *models.Integration, ctx core.SyncContext) (bool, error) {
	linear, ok := registry.UnwrapIntegration(provider).(linearSyncProvider)
	if !ok {
		return false, errors.New("Linear provider does not support split sync")
	}

	connected, err := prepareLinearSync(linear, ctx)
	if err != nil {
		markLinearSyncError(instance, err)
		return false, nil
	}
	return connected, nil
}

// FinishLinearSync loads the workspace outside a transaction and checks the
// version under lock before saving results or scheduling a workspace retry.
func FinishLinearSync(db *gorm.DB, r *registry.Registry, encryptor crypto.Encryptor, snapshot *models.Integration, ctx core.SyncContext, retry *models.IntegrationRequest) (*models.Integration, error) {
	provider, err := r.GetIntegration(snapshot.AppName)
	if err != nil {
		return nil, err
	}
	linear, ok := registry.UnwrapIntegration(provider).(linearSyncProvider)
	if !ok {
		return nil, errors.New("Linear provider does not support split sync")
	}

	workspace := NewIntegrationContext(db, nil, snapshot, encryptor, r, nil)
	lookupErr := loadLinearSyncWorkspace(linear, r.HTTPContext().ForRequest(ctx.Context), workspace)
	current := snapshot
	err = db.Transaction(func(tx *gorm.DB) error {
		latest, err := models.LockActiveIntegration(tx, snapshot.OrganizationID, snapshot.ID)
		if retry != nil && errors.Is(err, gorm.ErrRecordNotFound) {
			return retry.Complete(tx)
		}
		if err != nil {
			return err
		}
		current = latest
		if !latest.UpdatedAt.Equal(*snapshot.UpdatedAt) {
			if retry != nil {
				return retry.Complete(tx)
			}
			return nil
		}
		if lookupErr != nil {
			ctx.Logger.WithError(lookupErr).Warn("Linear workspace lookup failed; retrying")
			runAt := time.Now().Add(linearWorkspaceRetryDelay)
			if retry != nil {
				return retry.Reschedule(tx, runAt)
			}
			return current.CreateLinearWorkspaceSyncRequest(tx, runAt)
		}

		current.Metadata = snapshot.Metadata
		ctx.DB = tx
		ctx.HTTP = r.HTTPContextInTransaction(tx)
		ctx.Configuration = current.Configuration.Data()
		ctx.Integration = NewIntegrationContext(tx, nil, current, encryptor, r, nil)
		if err := finishLinearSync(linear, ctx); err != nil {
			markLinearSyncError(current, err)
		}
		_, err = current.UpdateCallbackState(tx)
		if err != nil || retry == nil {
			return err
		}
		return retry.Complete(tx)
	})
	return current, err
}

func markLinearSyncError(instance *models.Integration, err error) {
	instance.State = models.IntegrationStateError
	instance.StateDescription = fmt.Sprintf("Sync failed: %v", err)
}

func prepareLinearSync(provider linearSyncProvider, ctx core.SyncContext) (_ bool, err error) {
	defer recoverLinearSyncPanic(&err)
	return provider.PrepareSync(ctx)
}

func loadLinearSyncWorkspace(provider linearSyncProvider, http core.HTTPContext, integration core.IntegrationContext) (err error) {
	defer recoverLinearSyncPanic(&err)
	return provider.LoadWorkspaceMetadata(http, integration)
}

func finishLinearSync(provider linearSyncProvider, ctx core.SyncContext) (err error) {
	defer recoverLinearSyncPanic(&err)
	return provider.FinishSync(ctx)
}

func recoverLinearSyncPanic(err *error) {
	if recovered := recover(); recovered != nil {
		*err = fmt.Errorf("Linear sync panicked: %v", recovered)
	}
}
