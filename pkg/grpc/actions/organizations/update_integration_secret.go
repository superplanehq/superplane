package organizations

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func UpdateIntegrationSecret(
	ctx context.Context,
	registry *registry.Registry,
	orgID string,
	integrationID string,
	secretName string,
	value string,
) (*pb.UpdateIntegrationSecretResponse, error) {
	org, err := resolveOrganizationID(ctx, orgID)
	if err != nil {
		return nil, err
	}

	id, err := uuid.Parse(integrationID)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(nil, "invalid integration ID")
	}

	integration, err := updateIntegrationSecret(database.DB(ctx), registry, org, id, secretName, value)
	if err != nil {
		if _, _, ok := grpcerrors.HandlerStatus(err); ok {
			return nil, err
		}
		logrus.WithError(err).Error("failed to update integration parameter")
		return nil, grpcerrors.Internal(err, "failed to update integration secret")
	}

	proto, err := serializeIntegration(registry, integration, []models.CanvasNodeReference{})
	if err != nil {
		return nil, err
	}

	return &pb.UpdateIntegrationSecretResponse{
		Integration: proto,
	}, nil
}

func updateIntegrationSecret(db *gorm.DB, registry *registry.Registry, org, id uuid.UUID, secretName, value string) (*models.Integration, error) {
	snapshot, err := models.FindIntegrationInTransaction(db, org, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, grpcerrors.NotFound(err, "integration not found")
	}
	if err != nil {
		return nil, err
	}
	secret, err := findSecret(db, snapshot, secretName)
	if err != nil {
		return nil, err
	}
	if !secret.Editable {
		return nil, grpcerrors.InvalidArgument(nil, fmt.Sprintf("secret %s is not editable", secretName))
	}
	setupProvider, err := registry.GetSetupProvider(snapshot.AppName)
	if err != nil {
		return nil, err
	}

	// Provider validation can make HTTP requests. Stage the value before taking locks.
	update := &pendingSecretUpdate{name: secretName}
	setupStep, err := setupProvider.OnSecretUpdate(core.SecretUpdateContext{
		SecretName: secretName,
		Value:      value,
		Logger:     logrus.WithField("integration_id", id),
		// Use the database handle for fresh policy checks and an unpooled client.
		HTTP:         registry.HTTPContextInTransaction(db),
		Secrets:      update,
		Properties:   contexts.NewIntegrationPropertyStorage(snapshot),
		Capabilities: contexts.NewCapabilityContext(registry.AllCapabilities(snapshot.AppName), snapshot.Capabilities),
	})
	if err != nil {
		return nil, err
	}

	var integration *models.Integration
	err = db.Transaction(func(tx *gorm.DB) error {
		// Match the lock order in workspace setup and setup-step revert.
		var err error
		integration, err = models.FindIntegrationInTransaction(tx.Clauses(clause.Locking{Strength: "UPDATE"}), org, id)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !reflect.DeepEqual(snapshot, integration)) {
			return grpcerrors.Conflict(err, "The integration changed. Try again.")
		}
		if err != nil {
			return err
		}
		current, err := findSecret(tx.Clauses(clause.Locking{Strength: "UPDATE"}), integration, secretName)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !reflect.DeepEqual(secret, current)) {
			return grpcerrors.Conflict(err, "The integration secret changed. Try again.")
		}
		if err != nil {
			return err
		}

		if update.value != nil {
			logrus.WithField("integration_id", id).WithField("source", "user_update").Info("Integration operation may write secrets")
			secrets := contexts.NewIntegrationSecretStorage(tx, registry.Encryptor, integration)
			if err := secrets.Update(secretName, *update.value); err != nil {
				return err
			}
		}
		if setupStep != nil {
			newState := datatypes.NewJSONType(models.SetupState{CurrentStep: setupStep, PreviousSteps: []core.SetupStep{}})
			integration.SetupState = &newState
		}
		return tx.Save(integration).Error
	})
	return integration, err
}

type pendingSecretUpdate struct {
	name  string
	value *string
}

func (u *pendingSecretUpdate) Update(name, value string) error {
	if name != u.name {
		return fmt.Errorf("cannot update a different secret: %s", name)
	}
	u.value = &value
	return nil
}

func findSecret(tx *gorm.DB, integration *models.Integration, secretName string) (*models.IntegrationSecret, error) {
	secrets, err := models.ListIntegrationSecretsInTransaction(tx, integration.ID)
	if err != nil {
		return nil, err
	}

	for _, secret := range secrets {
		if secret.Name == secretName {
			return &secret, nil
		}
	}

	return nil, grpcerrors.NotFound(gorm.ErrRecordNotFound, fmt.Sprintf("secret %s not found", secretName))
}
