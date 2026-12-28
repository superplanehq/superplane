package factories

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
)

func TestListWorkOrderArtifactsWithholdsUnverifiedPlan(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	key := models.PlanningSpecArtifactKey + ":" + order.ID.String()
	require.NoError(t, db.Create(&models.FactoryWorkOrderArtifact{
		ID: uuid.New(), OrganizationID: order.OrganizationID, FactoryID: order.FactoryID, WorkOrderID: order.ID,
		Type: models.FactoryWorkOrderArtifactTypeMarkdown, Key: &key, Data: []byte(`{"title":"plan.md","body":"Historical plan body"}`),
	}).Error)
	_, err = order.CreateArtifact(db, models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeMarkdown, Data: map[string]any{"title": "Notes", "body": "Ordinary notes"},
	})
	require.NoError(t, err)
	request := &pb.ListWorkOrderArtifactsRequest{FactoryId: factory.ID.String(), OrderId: order.ID.String()}
	read := func() map[string]any {
		t.Helper()
		response, err := ListWorkOrderArtifacts(t.Context(), r.Organization.ID.String(), request, true)
		require.NoError(t, err)
		bodies := map[string]any{}
		for _, artifact := range response.Artifacts {
			data := artifact.GetData().AsMap()
			bodies[data["title"].(string)] = data["body"]
		}
		return bodies
	}
	assert.Equal(t, map[string]any{"plan.md": nil, "Notes": "Ordinary notes"}, read())
	require.NoError(t, order.StorePlanningSpec(db, "# Human plan", r.User))
	assert.Equal(t, map[string]any{"plan.md": "# Human plan", "Notes": "Ordinary notes"}, read())
	_, err = order.UpdateArtifactData(db, key, map[string]any{"body": "Unverified replacement", "_superplanePlanPublicationV1": true})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"plan.md": nil, "Notes": "Ordinary notes"}, read())
}
