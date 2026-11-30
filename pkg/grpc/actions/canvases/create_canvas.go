package canvases

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases/changesets"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func CreateCanvas(
	ctx context.Context,
	registry *registry.Registry,
	encryptor crypto.Encryptor,
	authService authorization.Authorization,
	webhookBaseURL string,
	organizationID uuid.UUID,
	name string,
	description string,
	factoryID *uuid.UUID,
	nodes []models.Node,
	edges []models.Edge,
) (*pb.CreateCanvasResponse, error) {
	var response *pb.CreateCanvasResponse
	err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if factoryID != nil {
			factory, err := models.LockAutomationFactory(tx, organizationID, *factoryID)
			if err != nil {
				return err
			}
			if err := workspaceconfig.RequireManualEdit(tx, factory); err != nil {
				return err
			}
		}
		var err error
		response, err = createCanvas(ctx, tx, uuid.New(), registry, encryptor, authService, webhookBaseURL, organizationID, name, description, factoryID, nodes, edges)
		return err
	})
	if err != nil {
		return nil, classifyCanvasCreateError(err)
	}
	return response, nil
}

func CreateCanvasInTransaction(
	ctx context.Context,
	tx *gorm.DB,
	registry *registry.Registry,
	encryptor crypto.Encryptor,
	authService authorization.Authorization,
	webhookBaseURL string,
	organizationID uuid.UUID,
	name string,
	description string,
	factoryID *uuid.UUID,
	nodes []models.Node,
	edges []models.Edge,
) (*pb.CreateCanvasResponse, error) {
	return createCanvas(ctx, tx, uuid.New(), registry, encryptor, authService, webhookBaseURL, organizationID, name, description, factoryID, nodes, edges)
}

func CreateCanvasWithIDInTransaction(
	ctx context.Context,
	tx *gorm.DB,
	canvasID uuid.UUID,
	registry *registry.Registry,
	encryptor crypto.Encryptor,
	authService authorization.Authorization,
	webhookBaseURL string,
	organizationID uuid.UUID,
	name string,
	description string,
	factoryID *uuid.UUID,
	nodes []models.Node,
	edges []models.Edge,
) (*pb.CreateCanvasResponse, error) {
	return createCanvas(ctx, tx, canvasID, registry, encryptor, authService, webhookBaseURL, organizationID, name, description, factoryID, nodes, edges)
}

func createCanvas(
	ctx context.Context,
	tx *gorm.DB,
	canvasID uuid.UUID,
	registry *registry.Registry,
	encryptor crypto.Encryptor,
	authService authorization.Authorization,
	webhookBaseURL string,
	organizationID uuid.UUID,
	name string,
	description string,
	factoryID *uuid.UUID,
	nodes []models.Node,
	edges []models.Edge,
) (*pb.CreateCanvasResponse, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, grpcerrors.InvalidArgument(nil, "canvas name is required")
	}

	userID, ok := authentication.GetUserIdFromMetadata(ctx)
	if !ok {
		return nil, grpcerrors.Unauthenticated(nil, "user not authenticated")
	}

	createdBy, err := uuid.Parse(userID)
	if err != nil {
		return nil, grpcerrors.Unauthenticated(err, "user not authenticated")
	}

	versionID := uuid.New()

	now := time.Now()
	canvas := models.Canvas{
		ID:             canvasID,
		OrganizationID: organizationID,
		FactoryID:      factoryID,
		LiveVersionID:  &versionID,
		Name:           name,
		Description:    description,
		CreatedBy:      &createdBy,
		CreatedAt:      &now,
		UpdatedAt:      &now,
	}

	db := tx
	if db == nil {
		db = database.Conn()
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := validateCanvasFactoryID(tx, organizationID, factoryID); err != nil {
			return err
		}

		//
		// Create the workflow record
		//
		err := tx.Clauses(clause.Returning{}).Create(&canvas).Error
		if err != nil {
			return mapCanvasNameUniqueConstraintError(err)
		}

		//
		// Create new empty canvas version record
		//
		emptyVersion := models.CanvasVersion{
			ID:         versionID,
			WorkflowID: canvasID,
			OwnerID:    &createdBy,
			Nodes:      datatypes.NewJSONSlice([]models.Node{}),
			Edges:      datatypes.NewJSONSlice([]models.Edge{}),
			CreatedAt:  &now,
			UpdatedAt:  &now,
		}

		if err := tx.Create(&emptyVersion).Error; err != nil {
			return err
		}

		//
		// If this is a canvas creation with no nodes,
		// nothing else to do here.
		//
		if len(nodes) == 0 {
			return nil
		}

		//
		// Otherwise. we generate and apply changeset to the draft version
		//
		changeset, err := changesets.NewChangesetBuilder([]models.Node{}, []models.Edge{}, nodes, edges).Build()
		if err != nil {
			return err
		}

		patcher := changesets.NewCanvasPatcher(tx, organizationID, registry, &emptyVersion)
		if err := patcher.ApplyChangeset(changeset); err != nil {
			return err
		}

		updatedVersion := patcher.GetVersion()
		if err := tx.Save(updatedVersion).Error; err != nil {
			return err
		}

		//
		// Publish the draft version as the live version
		//
		publisher, err := changesets.NewCanvasPublisher(tx, &canvas, updatedVersion, &emptyVersion, changesets.CanvasPublisherOptions{
			Registry:       registry,
			OrgID:          organizationID,
			Encryptor:      encryptor,
			AuthService:    authService,
			WebhookBaseURL: webhookBaseURL,
		})

		if err != nil {
			return err
		}

		return publisher.Publish(ctx)
	})

	if err != nil {
		return nil, classifyCanvasCreateError(err)
	}

	readDB := database.DB(ctx)
	if tx != nil {
		readDB = tx
	}

	var user *models.User
	if canvas.CreatedBy != nil {
		user, err = models.FindMaybeDeletedUserByIDInTransaction(readDB, canvas.OrganizationID.String(), canvas.CreatedBy.String())
		if err != nil {
			return nil, classifyCanvasCreateError(err)
		}
	}

	liveVersion, err := models.FindLiveCanvasVersionByCanvasInTransaction(readDB, &canvas)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to load canvas spec")
	}

	proto, err := serializePreparedCanvas(readDB, &canvas, liveVersion, user, nil)
	if err != nil {
		return nil, classifyCanvasCreateError(err)
	}

	return &pb.CreateCanvasResponse{
		Canvas: proto,
	}, nil
}

func classifyCanvasCreateError(err error) error {
	if _, _, ok := grpcerrors.HandlerStatus(err); ok {
		return err
	}
	if grpcerrors.Code(err) != codes.Unknown {
		return err
	}

	if grpcerrors.Code(err) == codes.ResourceExhausted {
		return grpcerrors.ResourceExhausted(err, grpcerrors.StatusMessage(err))
	}

	return grpcerrors.Internal(err, "failed to create canvas")
}

func validateCanvasFactoryID(tx *gorm.DB, organizationID uuid.UUID, factoryID *uuid.UUID) error {
	if factoryID == nil {
		return nil
	}

	_, err := models.FindFactory(tx, organizationID, *factoryID)
	if errors.Is(err, models.ErrFactoryNotFound) {
		return grpcerrors.NotFound(err, "factory not found")
	}

	return err
}
