package contexts

import (
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

type PublicationContext struct {
	tx             *gorm.DB
	organizationID uuid.UUID
	integrationID  uuid.UUID
	execution      *models.CanvasNodeExecution
}

func NewPublicationContext(tx *gorm.DB, organizationID uuid.UUID, node *models.CanvasNode, execution *models.CanvasNodeExecution) *PublicationContext {
	c := &PublicationContext{tx: tx, organizationID: organizationID, execution: execution}
	if node != nil && node.AppInstallationID != nil {
		c.integrationID = *node.AppInstallationID
	}
	return c
}

func (c *IntegrationContext) Publications() core.PublicationStore {
	return &PublicationContext{tx: c.tx, organizationID: c.integration.OrganizationID, integrationID: c.integration.ID}
}

// Independent keeps authorization scope while committing each publication update
// independently of node execution. Provider effects must survive worker rollback.
func (c *PublicationContext) Independent() core.PublicationContext {
	independent := *c
	independent.tx = database.DB(c.tx.Statement.Context)
	return &independent
}

func (c *PublicationContext) ResolveOrder(source, attempt uuid.UUID) (core.PublicationOrder, error) {
	return models.ResolvePublicationOrder(c.tx, c.organizationID, c.integrationID, c.execution, source, attempt)
}
func (c *PublicationContext) ExecutionOutput(id uuid.UUID) (core.PublicationExecution, error) {
	return models.FindPublicationExecutionOutput(c.tx, c.integrationID, c.execution, id)
}
func (c *PublicationContext) Get(key string) (*core.OrderedPublication, error) {
	return models.FindOrderedPublication(c.tx, c.integrationID, key)
}
func (c *PublicationContext) List(prefix string) ([]core.OrderedPublication, error) {
	return models.ListOrderedPublications(c.tx, c.integrationID, prefix)
}
func (c *PublicationContext) Update(key string, apply func(*core.OrderedPublication) error) error {
	return models.UpdateOrderedPublication(c.tx, c.integrationID, key, apply)
}

func (c *PublicationContext) SyncPullRequestActivity(key string, revision int64, verification core.PullRequestVerification) error {
	pr, err := models.SyncPublicationPullRequestActivity(c.tx, c.organizationID, c.integrationID, key, revision, verification)
	if err != nil || pr == nil {
		return err
	}
	if err := messages.PublishFactoryWorkOrderUpdated(pr.FactoryID.String(), pr.WorkOrderID.String(), "pullRequest.activityUpdated"); err != nil {
		log.WithError(err).Warn("Failed to publish pull request activity update")
	}
	return nil
}
func (c *PublicationContext) AttemptFinished(id uuid.UUID) (bool, error) {
	return models.PublicationAttemptFinished(c.tx, c.organizationID, id)
}
func (c *PublicationContext) AttemptEnded(id uuid.UUID) (bool, error) {
	return models.PublicationAttemptEnded(c.tx, c.organizationID, id)
}

func (c *PublicationContext) AttemptStepResult(id uuid.UUID, nodeID string) (core.PublicationStepResult, error) {
	return models.PublicationAttemptStepResult(c.tx, c.organizationID, id, nodeID)
}

func (c *PublicationContext) OwnerStatus(canvasID uuid.UUID, nodeID string) (core.PublicationOwnerStatus, error) {
	return models.PublicationOwnerStatus(c.tx, c.organizationID, c.integrationID, canvasID, nodeID)
}

func (c *PublicationContext) NodeSnapshot(canvasID uuid.UUID, nodeID string, attempt uuid.UUID) (*core.PublicationNode, error) {
	return models.FindPublicationNode(c.tx, c.organizationID, c.integrationID, canvasID, nodeID, attempt)
}

func (c *PublicationContext) IndependentStore() core.PublicationStore {
	return &PublicationContext{tx: database.DB(c.tx.Statement.Context), organizationID: c.organizationID, integrationID: c.integrationID, execution: c.execution}
}
