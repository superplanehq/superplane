package models

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

const (
	TaskChatActionClassRead          = "read"
	TaskChatActionClassExplicit      = "explicit"
	TaskChatActionClassInferred      = "inferred"
	TaskChatActionClassAlwaysConfirm = "always_confirm"

	TaskChatActionIntentExplicit = "explicit"
	TaskChatActionIntentInferred = "inferred"

	TaskChatConfirmInferred     = "inferred"
	TaskChatConfirmAlways       = "always"
	TaskChatConfirmExplicitOnly = "explicit_only"

	TaskChatActionRead            = "read"
	TaskChatActionStartAutomation = "start_automation"
	TaskChatActionStopRun         = "stop_run"
	TaskChatActionMoveTask        = "move_task"
)

// TaskChatSideEffects is what the backend computes for one proposed action.
// The assistant does not decide this list.
type TaskChatSideEffects struct {
	FromStage                string   `json:"from_stage,omitempty"`
	FromStageName            string   `json:"from_stage_name,omitempty"`
	ToStage                  string   `json:"to_stage,omitempty"`
	ToStageName              string   `json:"to_stage_name,omitempty"`
	CancelsRunIDs            []string `json:"cancels_run_ids,omitempty"`
	CancelsQueueItemIDs      []string `json:"cancels_queue_item_ids,omitempty"`
	EntryAutomationIDs       []string `json:"entry_automation_ids,omitempty"`
	LeaveAutomationIDs       []string `json:"leave_automation_ids,omitempty"`
	AutoAdvanceStage         string   `json:"auto_advance_stage,omitempty"`
	AutoAdvanceStageName     string   `json:"auto_advance_stage_name,omitempty"`
	AutoAdvanceAutomationIDs []string `json:"auto_advance_automation_ids,omitempty"`
	AutoAdvanceCloses        bool     `json:"auto_advance_closes,omitempty"`
	PullRequest              string   `json:"pull_request,omitempty"`
	Branch                   string   `json:"branch,omitempty"`
}

func (effects TaskChatSideEffects) CancelsWork() bool {
	return len(effects.CancelsRunIDs) > 0 || len(effects.CancelsQueueItemIDs) > 0
}

// TaskChatActionProposal is the structured input to classification.
// NamedByUser is true when the user message or the chosen option names
// this action. The backend never lowers the class the intent implies.
type TaskChatActionProposal struct {
	Type                  string
	Intent                string
	Confirm               string
	NamedByUser           bool
	ClosesOrDone          bool
	Reopen                bool
	StopsRunStartedByChat bool
	WriterConflict        bool
	SameAutomationActive  bool
	SideEffects           TaskChatSideEffects
}

// ClassifyTaskChatAction returns the class for a proposal.
// A placement move is part of the requested start. Cancellations, entry or
// leave automations, and an auto-advance that would start more automations
// raise an explicit action to inferred. An auto-advance into Done confirms.
func ClassifyTaskChatAction(proposal TaskChatActionProposal) string {
	if proposal.Type == TaskChatActionRead {
		return TaskChatActionClassRead
	}

	class := TaskChatActionClassInferred
	if proposal.NamedByUser || proposal.Intent == TaskChatActionIntentExplicit {
		class = TaskChatActionClassExplicit
	}
	if proposal.Intent == TaskChatActionIntentInferred {
		class = TaskChatActionClassInferred
	}
	confirm := normalizeTaskChatConfirm(proposal.Confirm)
	if class == TaskChatActionClassExplicit && taskChatImmediateExtraEffects(proposal.SideEffects, confirm) {
		class = TaskChatActionClassInferred
	}
	if taskChatAlwaysConfirm(proposal) {
		class = TaskChatActionClassAlwaysConfirm
	}
	if confirm == TaskChatConfirmAlways && class == TaskChatActionClassExplicit {
		class = TaskChatActionClassInferred
	}
	return class
}

// TaskChatActionRunsImmediately reports whether the backend may run the
// action without a confirmation click.
func TaskChatActionRunsImmediately(class string) bool {
	return class == TaskChatActionClassExplicit || class == TaskChatActionClassRead
}

func normalizeTaskChatConfirm(value string) string {
	switch strings.TrimSpace(value) {
	case TaskChatConfirmAlways:
		return TaskChatConfirmAlways
	case TaskChatConfirmExplicitOnly:
		return TaskChatConfirmExplicitOnly
	case TaskChatConfirmInferred, "":
		return TaskChatConfirmInferred
	default:
		return TaskChatConfirmInferred
	}
}

// taskChatImmediateExtraEffects reports effects beyond the requested move.
// explicit_only accepts a later move into a stage that starts nothing.
func taskChatImmediateExtraEffects(effects TaskChatSideEffects, confirm string) bool {
	if effects.CancelsWork() || len(effects.EntryAutomationIDs) > 0 || len(effects.LeaveAutomationIDs) > 0 || len(effects.AutoAdvanceAutomationIDs) > 0 {
		return true
	}
	return effects.AutoAdvanceStage != "" && confirm != TaskChatConfirmExplicitOnly
}

func taskChatAlwaysConfirm(proposal TaskChatActionProposal) bool {
	if proposal.ClosesOrDone || proposal.Reopen || proposal.WriterConflict || proposal.SameAutomationActive {
		return true
	}
	if proposal.SideEffects.AutoAdvanceCloses {
		return true
	}
	if proposal.Type == TaskChatActionStopRun && !proposal.StopsRunStartedByChat {
		return true
	}
	if proposal.Type == TaskChatActionMoveTask && proposal.ClosesOrDone {
		return true
	}
	return false
}

// TaskChatSideEffectFingerprint identifies the side effects on a card.
// Confirm recomputes it. A different value means the card expired.
func TaskChatSideEffectFingerprint(effects TaskChatSideEffects) string {
	payload, err := json.Marshal(effects)
	if err != nil {
		payload = []byte(effects.FromStage + ">" + effects.ToStage)
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// ValidTaskChatConfirm reports whether a manifest confirm value is allowed.
func ValidTaskChatConfirm(value string) bool {
	switch strings.TrimSpace(value) {
	case "", TaskChatConfirmInferred, TaskChatConfirmAlways, TaskChatConfirmExplicitOnly:
		return true
	default:
		return false
	}
}
