package organizations

import (
	"context"
	"errors"
	"fmt"
	"time"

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

	var integration *models.Integration
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// Workspace setup locks the integration before reading its secrets.
		var err error
		integration, err = models.FindIntegrationInTransaction(tx.Clauses(clause.Locking{Strength: "UPDATE"}), org, id)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return grpcerrors.NotFound(err, "integration not found")
		}
		if err != nil {
			return err
		}
		secret, err := findSecret(tx, integration, secretName)
		if err != nil {
			return err
		}
		if !secret.Editable {
			return grpcerrors.InvalidArgument(nil, fmt.Sprintf("secret %s is not editable", secretName))
		}
		setupProvider, err := registry.GetSetupProvider(integration.AppName)
		if err != nil {
			return err
		}
		logrus.WithField("integration_id", integration.ID).WithField("source", "user_update").Info("Integration operation may write secrets")
		setupStep, err := setupProvider.OnSecretUpdate(core.SecretUpdateContext{
			SecretName:   secretName,
			Value:        value,
			Logger:       logrus.WithField("integration_id", integration.ID),
			HTTP:         registry.HTTPContextInTransaction(tx),
			Secrets:      contexts.NewIntegrationSecretStorage(tx, registry.Encryptor, integration),
			Properties:   contexts.NewIntegrationPropertyStorage(integration),
			Capabilities: contexts.NewCapabilityContext(registry.AllCapabilities(integration.AppName), integration.Capabilities),
		})

		if err != nil {
			return err
		}

		//
		// If a new setup step is returned, we need to update the setup state.
		//
		if setupStep != nil {
			newState := datatypes.NewJSONType(models.SetupState{
				CurrentStep:   setupStep,
				PreviousSteps: []core.SetupStep{},
			})

			integration.SetupState = &newState
		}

		now := time.Now()
		integration.UpdatedAt = &now
		return tx.Save(integration).Error
	})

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
