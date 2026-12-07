package public

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	workersctx "github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

var errRunnerRelationshipScope = errors.New("task must be this run's task or one of its subtasks")

// The caller holds the factory lock while it checks family membership and writes the link.
func (target *taskOwnerTarget) relationshipSubject(tx *gorm.DB, ref string) (*models.FactoryWorkOrder, error) {
	if strings.TrimSpace(ref) == "" {
		return target.order, nil
	}
	subject, err := target.factory.FindWorkOrderByRef(tx, ref)
	if err != nil {
		return nil, err
	}
	if subject.ID == target.order.ID {
		return subject, nil
	}
	links, err := target.factory.WorkOrderRelationships(tx, subject.ID)
	if err != nil {
		return nil, err
	}
	if links.Parent == nil || links.Parent.ID != target.order.ID {
		return nil, errRunnerRelationshipScope
	}
	return subject, nil
}

func (s *Server) handleRunnerUpdateTaskRelationship(w http.ResponseWriter, r *http.Request) {
	target, ok := s.runnerOwnerTarget(runneraction.ScopeTaskRelationshipsWrite)(w, r)
	if !ok {
		return
	}
	var request struct {
		Task         string `json:"task"`
		RelatedTask  string `json:"related_task"`
		Relationship string `json:"relationship"`
		Remove       bool   `json:"remove"`
	}
	if err := decodeRunnerJSON(w, r, &request, runnerTaskMutationBodyMaxBytes); err != nil {
		return
	}
	db := database.DB(r.Context())
	var subject, related *models.FactoryWorkOrder
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := target.factory.LockForUpdate(tx); err != nil {
			return err
		}
		var err error
		subject, err = target.relationshipSubject(tx, request.Task)
		if err != nil {
			return err
		}
		related, err = target.factory.FindWorkOrderByRef(tx, request.RelatedTask)
		if err != nil {
			return err
		}
		return target.factory.UpdateWorkOrderRelationship(tx, subject.ID, related.ID, request.Relationship, request.Remove)
	})
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}
	publishRunnerTaskUpdate(target.factory, subject, factoryevents.EventTypeOrderUpdated)
	publishRunnerTaskUpdate(target.factory, related, factoryevents.EventTypeOrderUpdated)
	_ = writeJSON(w, http.StatusOK, map[string]any{
		"task": target.factory.WorkOrderKey(subject.Number), "related_task": target.factory.WorkOrderKey(related.Number),
		"relationship": request.Relationship, "present": !request.Remove,
	})
}

func (s *Server) handleRunnerCreateSubtask(w http.ResponseWriter, r *http.Request) {
	target, ok := s.runnerOwnerTarget(runneraction.ScopeTaskRelationshipsWrite)(w, r)
	if !ok {
		return
	}
	var request struct {
		Parent      string `json:"parent"`
		Key         string `json:"key"`
		Title       string `json:"title"`
		Description string `json:"description"`
	}
	if err := decodeRunnerJSON(w, r, &request, runnerTaskCreateBodyMaxBytes); err != nil {
		return
	}
	key := strings.TrimSpace(request.Key)
	if key == "" || utf8.RuneCountInString(key) > 128 {
		http.Error(w, "key must contain 1 to 128 characters", http.StatusBadRequest)
		return
	}
	title, description, err := runnerTaskText(request.Title, request.Description)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	db := database.DB(r.Context())
	var parent, child *models.FactoryWorkOrder
	created := false
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := target.factory.LockForUpdate(tx); err != nil {
			return err
		}
		var err error
		parent, err = target.relationshipSubject(tx, request.Parent)
		if err != nil {
			return err
		}
		child, err = target.factory.FindRequestedSubtask(tx, parent.ID, key)
		if err != nil || child != nil {
			return err
		}
		assignees, err := runnerCreatedTaskAssignees(tx, target.factory, target.canvasRunID)
		if err != nil {
			return err
		}
		child, err = target.factory.CreateWorkOrder(tx, title, description, nil, assignees, &target.canvasRunID)
		if err != nil {
			return err
		}
		if err := target.factory.UpdateWorkOrderRelationship(tx, parent.ID, child.ID, "child", false); err != nil {
			return err
		}
		created = true
		return parent.RecordSubtaskRequest(tx, key, child.ID)
	})
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		workersctx.EmitWorkOrderCreated(db, target.factory, child)
		publishRunnerTaskUpdate(target.factory, child, factoryevents.EventTypeOrderStatusUpdated)
		publishRunnerTaskUpdate(target.factory, parent, factoryevents.EventTypeOrderUpdated)
	}
	_ = writeJSON(w, status, runnerCreateTaskView{runnerTaskViewFrom(s.BaseURL, target.factory, child), created})
}
