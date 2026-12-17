package public

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/factories/taskowner"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

type suggestOwnersRequest struct {
	Paths []string `json:"paths"`
}

type assignOwnerRequest struct {
	User             string `json:"user"`
	Reason           string `json:"reason"`
	OnlyIfUnassigned bool   `json:"only_if_unassigned"`
}

// taskOwnerTarget is the authorized task and the members who can own it.
type taskOwnerTarget struct {
	session     *models.FactoryPlanningSession
	repository  string
	factory     *models.Factory
	order       *models.FactoryWorkOrder
	candidates  []models.TaskOwnerCandidate
	canvasID    uuid.UUID
	canvasRunID uuid.UUID
}

type ownerTargetLoader func(http.ResponseWriter, *http.Request) (*taskOwnerTarget, bool)

func (s *Server) handleRunnerSuggestOwners(w http.ResponseWriter, r *http.Request, load ownerTargetLoader) {
	target, ok := load(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var req suggestOwnersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	paths := taskowner.NormalizePaths(req.Paths)
	suggestion := taskowner.Suggestion{CodeOwners: []taskowner.CodeOwner{}, Members: taskowner.Members(target.candidates)}
	if len(paths) > 0 {
		suggestion = s.suggestCodeOwners(r.Context(), target, paths)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"paths":          paths,
		"current_owners": currentTaskOwners(target),
		"code_owners":    suggestion.CodeOwners,
		"members":        suggestion.Members,
		"history_note":   suggestion.HistoryNote,
	})
}

func (s *Server) suggestCodeOwners(ctx context.Context, target *taskOwnerTarget, paths []string) taskowner.Suggestion {
	return factoryactions.SuggestCodeOwners(ctx, s.ownerDeps(), target.factory, target.order, target.repository, paths, target.candidates)
}

func (s *Server) ownerDeps() factoryactions.IntakeDependencies {
	return factoryactions.IntakeDependencies{
		Registry:    s.registry,
		Encryptor:   s.encryptor,
		AuthService: s.authService,
	}
}

func currentTaskOwners(target *taskOwnerTarget) []taskowner.Member {
	owners := []taskowner.Member{}
	for _, assigneeID := range target.order.AssigneeIDs() {
		owner, ok := models.FindTaskOwnerCandidate(target.candidates, assigneeID.String())
		if !ok {
			owner = models.TaskOwnerCandidate{UserID: assigneeID}
		}
		owners = append(owners, taskowner.MemberOf(owner))
	}
	return owners
}

func (s *Server) handleRunnerAssignOwner(w http.ResponseWriter, r *http.Request, load ownerTargetLoader) {
	target, ok := load(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	var req assignOwnerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	reason := models.NormalizeTaskOwnerReason(req.Reason)

	owner, ok := models.FindTaskOwnerCandidate(target.candidates, req.User)
	if !ok {
		http.Error(w, "The user cannot own tasks. Use a user_id or github_login from list_members.", http.StatusBadRequest)
		return
	}

	assignment := models.TaskOwnerAssignment{
		UserID:           owner.UserID,
		Source:           models.TaskOwnerSourceAgent,
		Reason:           reason,
		OnlyIfUnassigned: req.OnlyIfUnassigned,
	}
	if target.canvasRunID != uuid.Nil {
		assignment.Run = &factoryevents.RunRef{ID: target.canvasRunID}
	}
	err := assignTaskOwner(database.DB(r.Context()), target.order, assignment)
	if errors.Is(err, models.ErrTaskOwnerAlreadyAssigned) {
		owners, listErr := target.order.ListAssignees(database.DB(r.Context()))
		if listErr != nil {
			log.WithError(listErr).Error("task owner assignment failed")
			http.Error(w, "Task owner assignment failed", http.StatusInternalServerError)
			return
		}
		target.order.Assignees = owners
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "kept",
			"owners": currentTaskOwners(target),
		})
		return
	}
	if err != nil {
		log.WithError(err).Error("task owner assignment failed")
		http.Error(w, "Task owner assignment failed", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "assigned",
		"owner":  taskowner.MemberOf(owner),
	})
}

func assignTaskOwner(db *gorm.DB, order *models.FactoryWorkOrder, assignment models.TaskOwnerAssignment) error {
	changed, err := order.AssignOwner(db, assignment)
	if err != nil || !changed {
		return err
	}
	if err := messages.PublishFactoryWorkOrderUpdated(
		order.FactoryID.String(),
		order.ID.String(),
		factoryevents.EventTypeOrderAssigneesUpdated,
	); err != nil {
		log.WithError(err).Warnf("Failed to publish factory work order updated for order %s", order.ID)
	}
	return nil
}

func (s *Server) loadTaskOwnerTarget(ctx context.Context, orgID, factoryID, orderID uuid.UUID, repository string) (*taskOwnerTarget, error) {
	db := database.DB(ctx)
	target := &taskOwnerTarget{repository: repository}
	factoryModel, err := models.FindFactory(db, orgID, factoryID)
	if err != nil {
		return target, err
	}
	order, err := factoryModel.FindWorkOrder(db, orderID)
	if err != nil {
		return target, err
	}
	if strings.TrimSpace(target.repository) == "" && order.Repository != nil {
		target.repository = *order.Repository
	}
	candidates, err := models.ListTaskOwnerCandidates(db, orgID, factoryID)
	if err != nil {
		return target, err
	}
	s.addTaskOwnerRoles(ctx, orgID, candidates)
	target.factory = factoryModel
	target.order = order
	target.candidates = candidates
	return target, nil
}

func (s *Server) addTaskOwnerRoles(ctx context.Context, orgID uuid.UUID, candidates []models.TaskOwnerCandidate) {
	factoryactions.AddTaskOwnerRoles(ctx, s.authService, orgID, candidates)
}

func (s *Server) taskOwnerHistory(ctx context.Context, factoryModel *models.Factory, repository string) (taskowner.History, error) {
	return factoryactions.TaskOwnerHistory(ctx, s.ownerDeps(), factoryModel, repository)
}
