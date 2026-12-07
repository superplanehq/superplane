package runners_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"gorm.io/datatypes"
)

func TestOrganizationFleetCreationReservesInstallationPrefixes(t *testing.T) {
	s := newLifecycleSteps(t)
	const fleetID = "e99-custom"
	path := "/api/v1/organizations/" + s.resource.Organization.ID.String() + "/fleets"
	body := []byte(`{"fleetId":"e99-custom","runnerVersion":"dev","spec":{}}`)
	response := &statuspb.Status{}
	require.NoError(t, protojson.Unmarshal(s.request(http.MethodPost, path, body, http.StatusBadRequest), response))
	require.EqualValues(t, codes.InvalidArgument, response.Code)
	require.Contains(t, response.Message, "reserved for installation fleets")

	_, err := s.executeCLI("fleetId: e99-custom\nrunnerVersion: dev\nspec: {}\n", "fleets", "create", "--file", "-")
	require.ErrorContains(t, err, "invalid request: "+response.Message)
	s.request(http.MethodGet, path+"/"+fleetID, nil, http.StatusNotFound)

	installationFleet := &models.RunnerFleet{ID: uuid.New(), Slug: fleetID, ScopeType: models.RunnerFleetScopeInstallation,
		Enabled: true, RunnerVersion: "dev", Spec: datatypes.NewJSONType(models.RunnerFleetSpec{})}
	require.NoError(t, installationFleet.Create(database.DB(t.Context())))
	require.NoError(t, protojson.Unmarshal(s.request(http.MethodPost, path, body, http.StatusConflict), response))
	require.EqualValues(t, codes.AlreadyExists, response.Code)
}

func TestExistingOrganizationFleetWithReservedPrefixRemainsUsable(t *testing.T) {
	s := newLifecycleSteps(t)
	db := database.DB(t.Context())
	orgID := s.resource.Organization.ID
	fleet := &models.RunnerFleet{ID: uuid.New(), Slug: "g2-legacy", ScopeType: models.RunnerFleetScopeOrganization,
		ScopeID: &orgID, Enabled: true, RunnerVersion: "dev", Spec: datatypes.NewJSONType(models.RunnerFleetSpec{})}
	// Insert a fleet that predates the prefix reservation.
	require.NoError(t, db.Create(fleet).Error)
	path := fmt.Sprintf("/api/v1/organizations/%s/fleets/%s", orgID, fleet.Slug)
	s.request(http.MethodPatch, path, []byte(`{"runnerVersion":"v2"}`), http.StatusOK)
	described := &pb.DescribeRunnerFleetResponse{}
	require.NoError(t, protojson.Unmarshal(s.request(http.MethodGet, path, nil, http.StatusOK), described))
	require.Equal(t, fleet.Slug, described.GetFleet().GetId())
	require.Equal(t, "v2", described.GetFleet().GetRunnerVersion())

	taskID := uuid.New()
	require.NoError(t, contexts.NewRunnerTaskContext(db, s.resource.Encryptor, orgID).Create(taskID.String(), fleet.Slug, []byte(`{}`)))
	s.waitTask(taskID, models.RunnerTaskStateQueued)
	body, err := json.Marshal(map[string]any{"fleetId": fleet.Slug, "taskId": taskID, "ephemeral": true, "idempotencyKey": "legacy-fleet-task"})
	require.NoError(t, err)
	created := &pb.CreateFleetRunnerResponse{}
	require.NoError(t, protojson.Unmarshal(s.request(http.MethodPost, s.runnersPath(), body, http.StatusOK), created))
	task, err := models.FindRunnerTask(db, taskID)
	require.NoError(t, err)
	require.Equal(t, fleet.ID, task.FleetID)
	require.Equal(t, models.RunnerTaskStateReserved, task.State)
	require.NotNil(t, task.RunnerID)
	require.Equal(t, created.GetRunner().GetId(), task.RunnerID.String())
}
