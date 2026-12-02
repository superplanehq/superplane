package runnerapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/superplanehq/superplane/pkg/components/runner/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	runnerpayload "github.com/superplanehq/superplane/pkg/runners/api"
	runnermodels "github.com/superplanehq/superplane/pkg/runners/models"
	"gorm.io/gorm"
)

// Fill the private file only at delivery. The owner can change while a task is queued.
func (s *Server) attachCursorOwnerKey(ctx context.Context, task *models.RunnerTask, payload []byte) ([]byte, error) {
	// Most tasks do not request this file. Only the persisted execution can authorize it.
	if !bytes.Contains(payload, []byte(cursor.OwnerKeyFile)) {
		return payload, nil
	}
	db := database.DB(ctx)
	execution, err := task.FindExecution(db)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return payload, nil
	}
	if err != nil {
		return nil, err
	}
	component, err := execution.ComponentName(db)
	if err != nil || component != cursor.ComponentName {
		return payload, err
	}
	var spec runnerpayload.TaskPayload
	if err := json.Unmarshal(payload, &spec); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(spec.Files, func(f runnerpayload.TaskFile) bool { return f.Path == cursor.OwnerKeyFile })
	if i < 0 {
		return payload, nil
	}
	canvas, err := models.FindCanvasInTransaction(db, task.OrganizationID, execution.WorkflowID)
	if err != nil {
		return nil, err
	}
	key, err := models.CursorAPIKeyForRun(db, s.encryptor, task.OrganizationID, canvas.FactoryID, execution.RunID)
	switch {
	case errors.Is(err, models.ErrCursorFeatureDisabled):
		// Finish the reserved task through the normal runner protocol, before any user command.
		spec.Commands = runnermodels.CommandList{{Name: err.Error(), Command: "exit 1"}}
	case err != nil && !errors.Is(err, models.ErrCursorOwnerRequired) && !errors.Is(err, models.ErrCursorOwnerDisconnected):
		return nil, err
	}
	// An empty key stops the runner before checkout or model use and reports the assignment error.
	spec.Files[i].Content = key
	spec.Files[i].Mode = "0600"
	return json.Marshal(spec)
}
