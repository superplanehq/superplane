package slack

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const (
	interactionKind = "interaction"
	uploadKind      = "upload"
	operationPrefix = "slack-runner-operation:"
	buttonPrefix    = "sp_runner:"
	pending         = "pending"
	completed       = "completed"
	timedOut        = "timed_out"
	failed          = "failed"
	canceled        = "canceled"
)

type operationResult struct {
	OperationID uuid.UUID `json:"operationId"`
	State       string    `json:"state"`
	Deadline    time.Time `json:"deadline"`
	Channel     string    `json:"channel,omitempty"`
	TS          string    `json:"ts,omitempty"`
	FileID      string    `json:"fileId,omitempty"`
	Value       string    `json:"value,omitempty"`
	ClickedBy   string    `json:"clickedBy,omitempty"`
	ClickedAt   string    `json:"clickedAt,omitempty"`
	Failure     string    `json:"failure,omitempty"`
}

func operationFailure(fallback string, err error) string {
	var rejected *APIError
	if !errors.As(err, &rejected) {
		return fallback
	}
	switch rejected.StatusCode {
	case http.StatusTooManyRequests:
		return "slack_rate_limited"
	case http.StatusUnauthorized, http.StatusForbidden:
		return "slack_access_denied"
	default:
		return fallback
	}
}

type operation struct {
	operationResult
	Kind                string
	ExecutionID         uuid.UUID
	RunID               uuid.UUID
	RunnerTask          uuid.UUID
	Values              []string     `json:",omitempty"`
	EarlyClick          *buttonClick `json:",omitempty"`
	InFlight            bool         `json:",omitempty"`
	CompletionStartedAt *time.Time   `json:"completionStartedAt,omitempty"`
}

func (op *operation) expire(now time.Time) bool {
	if op.State != pending {
		return false
	}
	deadlineReached := !now.Before(op.Deadline)
	if op.InFlight {
		claimExpired := deadlineReached
		if op.CompletionStartedAt != nil {
			claimExpired = !now.Before(op.CompletionStartedAt.Add(uploadCompletionClaimTimeout))
		}
		if !claimExpired {
			return false
		}
		// Slack may already have published the file. Do not allow another write.
		op.State, op.Failure = failed, uploadCompletionUnconfirmed
		op.InFlight, op.CompletionStartedAt = false, nil
		return true
	}
	if deadlineReached {
		op.State, op.EarlyClick, op.Values = timedOut, nil, nil
		return true
	}
	return false
}

func operationSchema() map[string]any {
	return core.ObjectCallSchema("SlackOperation", map[string]any{
		"operationId": stringSchema, "deadline": stringSchema,
		"state":   map[string]any{"type": "string", "enum": []string{pending, completed, timedOut, failed, canceled}},
		"channel": stringSchema, "ts": stringSchema, "fileId": stringSchema, "value": stringSchema,
		"clickedBy": stringSchema, "clickedAt": stringSchema, "failure": stringSchema,
	}, "operationId", "deadline", "state")
}

func operationActions() []core.Action {
	ref := []configuration.Field{textField("operationId", "Operation ID", true)}
	result := core.ActionCallDefinition{OutputSchema: operationSchema()}
	read := core.ActionCallDefinition{OutputSchema: operationSchema(), ReadOnly: true}
	return []core.Action{
		runnerAction{"getInteraction", "Get Interaction", "Get the state and result of a button interaction without waiting.", ref, read, inspectOperation(interactionKind, false)},
		runnerAction{"cancelInteraction", "Cancel Interaction", "Cancel a pending button interaction. The Slack message remains in the channel.", ref, result, inspectOperation(interactionKind, true)},
		runnerAction{"uploadFile", "Upload File", "Upload up to 128 KiB of decoded file content. Complete the upload to publish the file.", uploadFields(), core.ActionCallDefinition{OutputSchema: operationSchema(), RequiresExecutionDeadline: true}, uploadFile},
		runnerAction{"completeFileUpload", "Complete File Upload", "Complete an uploaded file and optionally share it in a conversation.", append(slices.Clone(ref), textField("title", "File title", false), textField("channel", "Channel ID", false), textField("threadTs", "Thread timestamp", false)), result, completeFileUpload},
		runnerAction{"getFileUpload", "Get File Upload", "Get the state and file reference of an upload without waiting.", ref, read, inspectOperation(uploadKind, false)},
		runnerAction{"cancelFileUpload", "Cancel File Upload", "Abandon a pending upload before completion. Slack discards uncompleted uploads.", ref, result, inspectOperation(uploadKind, true)},
	}
}

func publicationStore(ctx core.IntegrationContext) (core.PublicationStore, error) {
	integration, ok := ctx.(core.PublicationIntegration)
	if !ok {
		return nil, fmt.Errorf("Slack operation storage is unavailable")
	}
	return integration.Publications(), nil
}

func newOperation(ctx core.ActionCallContext, kind string, timeout time.Duration) (core.PublicationStore, operation, error) {
	if ctx.Execution == nil || ctx.Execution.ID == uuid.Nil || ctx.Execution.Deadline.IsZero() || !ctx.Execution.Deadline.After(time.Now()) {
		return nil, operation{}, &APIError{http.StatusForbidden}
	}
	deadline := time.Now().Add(timeout)
	if ctx.Execution.Deadline.Before(deadline) {
		deadline = ctx.Execution.Deadline
	}
	store, err := publicationStore(ctx.Integration)
	return store, operation{
		operationResult: operationResult{OperationID: uuid.New(), State: pending, Deadline: deadline.UTC()},
		Kind:            kind, ExecutionID: ctx.Execution.ID, RunID: ctx.Execution.RunID, RunnerTask: ctx.Execution.RunnerTaskID,
	}, err
}

func createOperation(store core.PublicationStore, op operation) error {
	return store.Update(operationPrefix+op.OperationID.String(), func(record *core.OrderedPublication) error {
		if len(record.Payload) != 0 {
			return fmt.Errorf("Slack operation already exists")
		}
		return saveOperation(record, op)
	})
}

func saveOperation(record *core.OrderedPublication, op operation) error {
	encoded, err := json.Marshal(op)
	if err != nil {
		return err
	}
	record.Payload = encoded
	return nil
}

type operationChange func(*operation) (bool, error)

func changeOperation(store core.PublicationStore, id uuid.UUID, kind string, owner *core.ActionCallExecution, change operationChange) (operationResult, error) {
	var result operationResult
	err := store.Update(operationPrefix+id.String(), func(record *core.OrderedPublication) error {
		if len(record.Payload) == 0 {
			return &APIError{http.StatusNotFound}
		}
		var op operation
		if err := json.Unmarshal(record.Payload, &op); err != nil {
			return err
		}
		if op.Kind != kind || (owner != nil && (op.ExecutionID != owner.ID || op.RunID != owner.RunID || op.RunnerTask != owner.RunnerTaskID)) {
			return &APIError{http.StatusNotFound}
		}
		if op.expire(time.Now()) {
			result = op.operationResult
			return saveOperation(record, op)
		}
		changed, err := change(&op)
		result = op.operationResult
		if err != nil {
			return err
		}
		if !changed {
			return core.ErrPublicationUnchanged
		}
		if op.State != pending {
			op.Values = nil
		}
		return saveOperation(record, op)
	})
	return result, err
}

func operationForCall(ctx core.ActionCallContext, kind string, change operationChange) (operationResult, error) {
	if ctx.Execution == nil {
		return operationResult{}, &APIError{http.StatusForbidden}
	}
	input, _ := ctx.Configuration.(map[string]any)["operationId"].(string)
	id, err := uuid.Parse(input)
	if err != nil {
		return operationResult{}, actionInputError("Enter a valid operation ID.")
	}
	store, err := publicationStore(ctx.Integration)
	if err != nil {
		return operationResult{}, err
	}
	return changeOperation(store, id, kind, ctx.Execution, change)
}

func inspectOperation(kind string, cancel bool) func(core.ActionCallContext) (any, error) {
	return func(ctx core.ActionCallContext) (any, error) {
		return operationForCall(ctx, kind, func(op *operation) (bool, error) {
			if !cancel || op.State == canceled {
				return false, nil
			}
			if op.State != pending || op.InFlight {
				return false, &APIError{http.StatusConflict}
			}
			op.State, op.EarlyClick = canceled, nil
			return true, nil
		})
	}
}
