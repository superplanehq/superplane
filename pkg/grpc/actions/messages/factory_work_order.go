package messages

import (
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

const (
	// FactoryWorkOrderUpdatedRoutingKey: factory mutations / run fan-out -> EventDistributer -> websocket clients.
	FactoryWorkOrderUpdatedRoutingKey = "factory-work-order-updated"
	FactoryConfigurationSourceReason  = "configuration_source"
)

type FactoryWorkOrderUpdatedMessage struct {
	message *pb.FactoryWorkOrderUpdatedMessage
}

func NewFactoryWorkOrderUpdatedMessage(factoryID, orderID, reason string) FactoryWorkOrderUpdatedMessage {
	return FactoryWorkOrderUpdatedMessage{
		message: &pb.FactoryWorkOrderUpdatedMessage{
			FactoryId: factoryID,
			OrderId:   orderID,
			Reason:    reason,
			Timestamp: timestamppb.Now(),
		},
	}
}

func (m FactoryWorkOrderUpdatedMessage) Publish() error {
	return Publish(CanvasExchange, FactoryWorkOrderUpdatedRoutingKey, toBytes(m.message))
}

func PublishFactoryWorkOrderUpdated(factoryID, orderID, reason string) error {
	return NewFactoryWorkOrderUpdatedMessage(factoryID, orderID, reason).Publish()
}

// PublishFactoryConfigurationSourceUpdated tells workspace clients to read committed status.
func PublishFactoryConfigurationSourceUpdated(factoryID uuid.UUID) {
	if err := PublishFactoryWorkOrderUpdated(factoryID.String(), "", FactoryConfigurationSourceReason); err != nil {
		log.WithError(err).WithField("factory_id", factoryID).Warn("Failed to publish configuration source update")
	}
}

// PublishCodexConnectionChanges runs after commit. Login completion can change
// eligibility and catalogs even when it does not change a task's state.
func PublishCodexConnectionChanges(db *gorm.DB, previous []models.FactoryCodexConnection) {
	published := map[string]bool{}
	for _, before := range previous {
		current, err := models.FindFactoryCodexConnectionByID(db, before.ID)
		if err != nil {
			log.WithError(err).Warn("Failed to load completed ChatGPT sign-in")
			continue
		}
		if current.Status == before.Status && current.ReservationGeneration == before.ReservationGeneration {
			continue
		}
		organizationID := current.OrganizationID.String()
		if published[organizationID] {
			continue
		}
		if err := PublishOrganizationCodexConnectionUpdated(db, current.OrganizationID); err != nil {
			log.WithError(err).Warn("Failed to publish ChatGPT connection change")
		}
		published[organizationID] = true
	}
}

// PublishOrganizationCodexConnectionUpdated carries no personal account details.
func PublishOrganizationCodexConnectionUpdated(db *gorm.DB, organizationID uuid.UUID) error {
	return publishOrganizationSubscriptionUpdated(db, organizationID, "codex_connection")
}

// PublishOrganizationClaudeConnectionUpdated invalidates member, usage and model views.
func PublishOrganizationClaudeConnectionUpdated(db *gorm.DB, organizationID uuid.UUID) error {
	return publishOrganizationSubscriptionUpdated(db, organizationID, "claude_connection")
}

func publishOrganizationSubscriptionUpdated(db *gorm.DB, organizationID uuid.UUID, reason string) error {
	factories, err := models.ListFactories(db, organizationID)
	if err != nil {
		return err
	}
	for _, factory := range factories {
		if err := PublishFactoryWorkOrderUpdated(factory.ID.String(), "", reason); err != nil {
			return err
		}
	}
	return nil
}
