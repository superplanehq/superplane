package canvases

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"gorm.io/gorm"
)

var ErrTriggerEventNotReplayable = errors.New("trigger event cannot be replayed")

func ReemitTriggerEvent(
	ctx context.Context,
	db *gorm.DB,
	canvas *models.Canvas,
	nodeID string,
	eventID uuid.UUID,
) (*pb.ReemitTriggerEventResponse, error) {
	if err := requireReplayTrigger(db, canvas.ID, nodeID); err != nil {
		return nil, err
	}
	sourceEvent, err := models.FindCanvasEventForCanvas(db, canvas.ID, eventID)
	if err != nil {
		return nil, fmt.Errorf("canvas event not found: %w", err)
	}
	if sourceEvent.NodeID != nodeID {
		return nil, fmt.Errorf("event does not belong to trigger node")
	}
	if sourceEvent.ExecutionID != nil {
		return nil, fmt.Errorf("only root trigger events can be re-emitted")
	}
	reemittedEvent, err := reemitRootEvent(db, canvas, sourceEvent)
	if err != nil {
		return nil, err
	}
	return &pb.ReemitTriggerEventResponse{EventId: reemittedEvent.ID.String()}, nil
}

func ReplayTriggerEvent(db *gorm.DB, canvas *models.Canvas, sourceEvent *models.CanvasEvent) (*models.CanvasEvent, error) {
	if sourceEvent.WorkflowID != canvas.ID || sourceEvent.ExecutionID != nil {
		return nil, fmt.Errorf("only root events for this automation can be replayed: %w", ErrTriggerEventNotReplayable)
	}
	if err := requireReplayTrigger(db, canvas.ID, sourceEvent.NodeID); err != nil {
		return nil, err
	}
	_, edges, err := models.FindLiveCanvasSpecInTransaction(db, canvas.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("the automation has no published version: %w", ErrTriggerEventNotReplayable)
	}
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(edges, func(edge models.Edge) bool {
		return edge.SourceID == sourceEvent.NodeID && edge.Channel == sourceEvent.Channel
	}) {
		return nil, fmt.Errorf("the trigger has no connection for this event channel: %w", ErrTriggerEventNotReplayable)
	}
	return reemitRootEvent(db, canvas, sourceEvent)
}

func requireReplayTrigger(db *gorm.DB, canvasID uuid.UUID, nodeID string) error {
	node, err := models.FindCanvasNode(db, canvasID, nodeID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("trigger node not found: %w", ErrTriggerEventNotReplayable)
	}
	if err != nil {
		return err
	}
	if node.Ref.Data().Trigger == nil {
		return fmt.Errorf("the node is not a trigger: %w", ErrTriggerEventNotReplayable)
	}
	return nil
}

func reemitRootEvent(db *gorm.DB, canvas *models.Canvas, sourceEvent *models.CanvasEvent) (*models.CanvasEvent, error) {
	sourceRunID := sourceEvent.SourceRunID
	if sourceRunID == nil {
		sourceRunID = &sourceEvent.RunID
	}

	now := time.Now()
	reemittedEvent := models.CanvasEvent{
		WorkflowID:  canvas.ID,
		NodeID:      sourceEvent.NodeID,
		Channel:     sourceEvent.Channel,
		Data:        models.NewJSONValue(sourceEvent.Data.Data()),
		SourceRunID: sourceRunID,
		State:       models.CanvasEventStatePending,
		CreatedAt:   &now,
		CustomName:  sourceEvent.CustomName,
	}
	if sourceEvent.DedupKey != nil && strings.HasPrefix(*sourceEvent.DedupKey, models.FactoryPROpenedEventKeyPrefix) {
		// Keep the replay taskless without reusing the webhook's deduplication key.
		reemittedEvent.DedupKey = new(models.FactoryPROpenedEventKeyPrefix + "replay|" + uuid.NewString())
	}

	if err := db.Create(&reemittedEvent).Error; err != nil {
		log.Errorf("failed to create re-emitted workflow event: %v", err)
		return nil, fmt.Errorf("failed to create workflow event: %w", err)
	}

	if err := messages.NewCanvasEventCreatedMessage(canvas.ID.String(), canvas.OrganizationID.String(), &reemittedEvent).Publish(); err != nil {
		log.Errorf("failed to publish re-emitted workflow event RabbitMQ message: %v", err)
	}

	return &reemittedEvent, nil
}
