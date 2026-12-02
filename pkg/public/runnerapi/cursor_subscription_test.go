package runnerapi

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	runnerpayload "github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestCursorKeyDeliveryAfterReassignment(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.DB(t.Context())
	f, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("cursor"), "", "")
	require.NoError(t, err)
	task := &models.RunnerTask{ID: uuid.New(), OrganizationID: f.OrganizationID}
	execution, _ := createRunnerTaskPoll(t, r, task)
	require.NoError(t, db.Model(&models.Canvas{}).Where("id = ?", execution.WorkflowID).Update("factory_id", f.ID).Error)
	order, err := f.CreateWorkOrder(db, "Review a change", "", &r.User, []uuid.UUID{r.User}, &execution.RunID)
	require.NoError(t, err)
	login, _, err := models.BeginCursorLogin(db, f.OrganizationID, r.User)
	require.NoError(t, err)
	require.NoError(t, login.Complete(db, r.Encryptor, "member-key", time.Now().Add(time.Hour)))

	payload, err := json.Marshal(runnerpayload.TaskPayload{Files: []runnerpayload.TaskFile{{Path: cursor.OwnerKeyFile, Mode: "0600"}}})
	require.NoError(t, err)
	server := &Server{encryptor: r.Encryptor}
	deliveredKey := func() string {
		t.Helper()
		delivered, err := server.attachCursorOwnerKey(t.Context(), task, payload)
		require.NoError(t, err)
		var spec runnerpayload.TaskPayload
		require.NoError(t, json.Unmarshal(delivered, &spec))
		return spec.Files[0].Content
	}
	// A bash runner cannot obtain the credential by supplying a file with the same name.
	require.Empty(t, deliveredKey())
	require.NoError(t, db.Model(execution).Update("metadata", datatypes.NewJSONType(map[string]any{
		models.CanvasNodeExecutionFrozenComponentKey: cursor.ComponentName,
	})).Error)
	// A queued task cannot use an eligible owner's connection while the feature is off.
	require.Empty(t, deliveredKey())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursorAgent))
	require.Equal(t, "member-key", deliveredKey())
	require.NoError(t, order.ReplaceAssignees(db, nil))
	require.Empty(t, deliveredKey())
}
