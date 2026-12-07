package models

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TaskChatRunRequestHash identifies one start payload. A retry with the same
// request id and the same hash returns the first result. A different payload
// with the same id is a conflict.
func TaskChatRunRequestHash(automationID, instructions, revision, intent string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		strings.TrimSpace(automationID),
		instructions,
		revision,
		strings.TrimSpace(intent),
	}, "\n")))
	return hex.EncodeToString(sum[:])
}

type TaskChatRunRequestInput struct {
	RequestID       string
	PayloadHash     string
	AutomationID    string
	CanvasID        *uuid.UUID
	Instructions    string
	Revision        datatypes.JSON
	ActingUserID    *uuid.UUID
	OriginMessageID *uuid.UUID
	Status          string
	Result          datatypes.JSON
}

// BeginRunRequest stores a request or returns the first one.
// created is false when the same payload was already stored.
func (c *TaskChat) BeginRunRequest(tx *gorm.DB, input TaskChatRunRequestInput) (*TaskChatRunRequest, bool, error) {
	requestID := strings.TrimSpace(input.RequestID)
	if requestID == "" || input.PayloadHash == "" {
		return nil, false, ErrTaskChatRequestConflict
	}
	var existing TaskChatRunRequest
	err := tx.Where("chat_id = ? AND request_id = ?", c.ID, requestID).First(&existing).Error
	if err == nil {
		if existing.PayloadHash != input.PayloadHash {
			return nil, false, ErrTaskChatRequestConflict
		}
		return &existing, false, nil
	}
	if !errorsIsNotFound(err) {
		return nil, false, err
	}
	result := input.Result
	if len(result) == 0 {
		result = datatypes.JSON([]byte("{}"))
	}
	revision := input.Revision
	request := &TaskChatRunRequest{
		ID:              uuid.New(),
		ChatID:          c.ID,
		RequestID:       requestID,
		PayloadHash:     input.PayloadHash,
		AutomationID:    strings.TrimSpace(input.AutomationID),
		CanvasID:        input.CanvasID,
		Instructions:    input.Instructions,
		Revision:        revision,
		ActingUserID:    input.ActingUserID,
		OriginMessageID: input.OriginMessageID,
		Status:          input.Status,
		Result:          result,
		CreatedAt:       time.Now(),
	}
	// A failed insert aborts the Postgres transaction, so a later select in
	// the same transaction cannot recover the first row. Do nothing on the
	// unique key, then read the stored row.
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "chat_id"}, {Name: "request_id"}},
		DoNothing: true,
	}).Create(request).Error; err != nil {
		return nil, false, err
	}
	var stored TaskChatRunRequest
	if err := tx.Where("chat_id = ? AND request_id = ?", c.ID, requestID).First(&stored).Error; err != nil {
		return nil, false, err
	}
	if stored.PayloadHash != input.PayloadHash {
		return nil, false, ErrTaskChatRequestConflict
	}
	return &stored, stored.ID == request.ID, nil
}

func errorsIsNotFound(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}

func FindTaskChatRunRequestByRun(tx *gorm.DB, runID uuid.UUID) (*TaskChatRunRequest, error) {
	var request TaskChatRunRequest
	err := tx.Where("run_id = ?", runID).First(&request).Error
	if errorsIsNotFound(err) {
		return nil, ErrTaskChatNotFound
	}
	if err != nil {
		return nil, err
	}
	return &request, nil
}

func (request *TaskChatRunRequest) BindRun(tx *gorm.DB, runID uuid.UUID, status string, result datatypes.JSON) error {
	request.RunID = &runID
	request.Status = status
	if len(result) > 0 {
		request.Result = result
	}
	return tx.Model(request).Updates(map[string]any{
		"run_id": request.RunID,
		"status": request.Status,
		"result": request.Result,
	}).Error
}
