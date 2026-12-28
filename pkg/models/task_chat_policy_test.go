package models

import "testing"

func TestClassifyTaskChatAction(t *testing.T) {
	move := TaskChatSideEffects{FromStage: "backlog", ToStage: "phase-0"}
	tests := []struct {
		name     string
		proposal TaskChatActionProposal
		want     string
	}{
		{
			name:     "read",
			proposal: TaskChatActionProposal{Type: TaskChatActionRead},
			want:     TaskChatActionClassRead,
		},
		{
			name: "explicit start and its move",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
				SideEffects: move,
			},
			want: TaskChatActionClassExplicit,
		},
		{
			name: "inferred from a decision",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentInferred,
				SideEffects: move,
			},
			want: TaskChatActionClassInferred,
		},
		{
			name: "cancellation raises explicit",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
				SideEffects: TaskChatSideEffects{FromStage: "backlog", ToStage: "phase-0", CancelsRunIDs: []string{"run-1"}},
			},
			want: TaskChatActionClassInferred,
		},
		{
			name: "entry automation raises explicit",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
				SideEffects: TaskChatSideEffects{FromStage: "backlog", ToStage: "phase-0", EntryAutomationIDs: []string{"lint"}},
			},
			want: TaskChatActionClassInferred,
		},
		{
			name: "leave automation raises explicit",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
				SideEffects: TaskChatSideEffects{FromStage: "backlog", ToStage: "phase-0", LeaveAutomationIDs: []string{"plan"}},
			},
			want: TaskChatActionClassInferred,
		},
		{
			name: "auto-advance that starts an automation raises explicit",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
				SideEffects: TaskChatSideEffects{FromStage: "backlog", ToStage: "phase-0", AutoAdvanceStage: "verify", AutoAdvanceAutomationIDs: []string{"review"}},
			},
			want: TaskChatActionClassInferred,
		},
		{
			name: "auto-advance into done confirms",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
				SideEffects: TaskChatSideEffects{FromStage: "verify", ToStage: "verify", AutoAdvanceCloses: true},
			},
			want: TaskChatActionClassAlwaysConfirm,
		},
		{
			name: "close confirms",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionMoveTask, Intent: TaskChatActionIntentExplicit, NamedByUser: true, ClosesOrDone: true,
			},
			want: TaskChatActionClassAlwaysConfirm,
		},
		{
			name: "stop a trigger run confirms",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStopRun, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
			},
			want: TaskChatActionClassAlwaysConfirm,
		},
		{
			name: "stop a chat run stays explicit",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStopRun, Intent: TaskChatActionIntentExplicit, NamedByUser: true, StopsRunStartedByChat: true,
			},
			want: TaskChatActionClassExplicit,
		},
		{
			name: "writer conflict confirms",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true, WriterConflict: true,
			},
			want: TaskChatActionClassAlwaysConfirm,
		},
		{
			name: "reopen confirms",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionMoveTask, Intent: TaskChatActionIntentExplicit, NamedByUser: true, Reopen: true,
			},
			want: TaskChatActionClassAlwaysConfirm,
		},
		{
			name: "same automation confirms",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true, SameAutomationActive: true,
			},
			want: TaskChatActionClassAlwaysConfirm,
		},
		{
			name: "always confirm knob raises explicit",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
				Confirm: TaskChatConfirmAlways, SideEffects: move,
			},
			want: TaskChatActionClassInferred,
		},
		{
			name: "explicit_only keeps an explicit action",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
				Confirm: TaskChatConfirmExplicitOnly, SideEffects: move,
			},
			want: TaskChatActionClassExplicit,
		},
		{
			name: "explicit_only confirms a cancellation",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
				Confirm: TaskChatConfirmExplicitOnly, SideEffects: TaskChatSideEffects{CancelsRunIDs: []string{"run-1"}},
			},
			want: TaskChatActionClassInferred,
		},
		{
			name: "explicit_only confirms an auto-advance that starts an automation",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
				Confirm: TaskChatConfirmExplicitOnly, SideEffects: TaskChatSideEffects{AutoAdvanceStage: "verify", AutoAdvanceAutomationIDs: []string{"review"}},
			},
			want: TaskChatActionClassInferred,
		},
		{
			name: "explicit_only accepts an auto-advance into an empty stage",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
				Confirm: TaskChatConfirmExplicitOnly, SideEffects: TaskChatSideEffects{AutoAdvanceStage: "verify"},
			},
			want: TaskChatActionClassExplicit,
		},
		{
			name: "explicit_only still confirms an inferred action",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentInferred,
				Confirm: TaskChatConfirmExplicitOnly, SideEffects: move,
			},
			want: TaskChatActionClassInferred,
		},
		{
			name: "knob does not lower always confirm",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionMoveTask, Intent: TaskChatActionIntentExplicit, NamedByUser: true,
				Confirm: TaskChatConfirmInferred, ClosesOrDone: true,
			},
			want: TaskChatActionClassAlwaysConfirm,
		},
		{
			name: "backend does not lower an inferred intent",
			proposal: TaskChatActionProposal{
				Type: TaskChatActionStartAutomation, Intent: TaskChatActionIntentInferred, NamedByUser: true,
				SideEffects: move,
			},
			want: TaskChatActionClassInferred,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := ClassifyTaskChatAction(test.proposal)
			if got != test.want {
				t.Fatalf("class = %s, want %s", got, test.want)
			}
			if test.want == TaskChatActionClassExplicit && !TaskChatActionRunsImmediately(got) {
				t.Fatal("explicit action must run immediately")
			}
			if test.want != TaskChatActionClassExplicit && test.want != TaskChatActionClassRead && TaskChatActionRunsImmediately(got) {
				t.Fatal("proposal must wait for confirmation")
			}
		})
	}
}

func TestTaskChatSideEffectFingerprintChangesWhenTheStageChanges(t *testing.T) {
	first := TaskChatSideEffectFingerprint(TaskChatSideEffects{FromStage: "backlog", ToStage: "phase-0"})
	second := TaskChatSideEffectFingerprint(TaskChatSideEffects{FromStage: "phase-0", ToStage: "verify"})
	if first == second {
		t.Fatal("fingerprint must change when the side effects change")
	}
	if TaskChatSideEffectFingerprint(TaskChatSideEffects{FromStage: "backlog", ToStage: "phase-0"}) != first {
		t.Fatal("fingerprint must stay stable for the same side effects")
	}
}

func TestValidTaskChatConfirm(t *testing.T) {
	for _, value := range []string{"", "inferred", "always", "explicit_only"} {
		if !ValidTaskChatConfirm(value) {
			t.Fatalf("%q must be valid", value)
		}
	}
	if ValidTaskChatConfirm("sometimes") {
		t.Fatal("unknown confirm value must be rejected")
	}
}
