package models

import (
	"errors"
	"testing"
)

func TestNormalizeTaskChatQuestions(t *testing.T) {
	questions, err := NormalizeTaskChatQuestions([]TaskChatQuestionInput{{
		Prompt: " Which scope? ",
		Options: []TaskChatQuestionOption{
			{Label: " API only "},
			{Label: "Start implementation", Action: &TaskChatOptionAction{Type: "start_automation", Automation: " implement "}},
		},
		RecommendedOption: "API only",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if questions[0].Prompt != "Which scope?" {
		t.Fatalf("prompt = %q", questions[0].Prompt)
	}
	if questions[0].Options[1].Action == nil || questions[0].Options[1].Action.Automation != "implement" {
		t.Fatalf("action = %#v", questions[0].Options[1].Action)
	}
}

func TestNormalizeTaskChatQuestionsRejectsABadAction(t *testing.T) {
	_, err := NormalizeTaskChatQuestions([]TaskChatQuestionInput{{
		Prompt:  "Start?",
		Options: []TaskChatQuestionOption{{Label: "Go", Action: &TaskChatOptionAction{Type: "delete", Automation: "implement"}}},
	}})
	if err == nil {
		t.Fatal("expected an invalid action")
	}
}

func TestNormalizeTaskChatQuestionsRejectsARepeatedLabel(t *testing.T) {
	_, err := NormalizeTaskChatQuestions([]TaskChatQuestionInput{{
		Prompt: "Start?",
		Options: []TaskChatQuestionOption{
			{Label: "Yes"},
			{Label: " Yes ", Action: &TaskChatOptionAction{Type: TaskChatActionStartAutomation, Automation: "implement"}},
		},
	}})
	if !errors.Is(err, ErrTaskChatQuestionInvalid) {
		t.Fatalf("expected an invalid question, got %v", err)
	}
}

func TestNormalizeTaskChatQuestionsRequiresAKnownRecommendation(t *testing.T) {
	_, err := NormalizeTaskChatQuestions([]TaskChatQuestionInput{{
		Prompt:            "Start?",
		Options:           []TaskChatQuestionOption{{Label: "Wait"}},
		RecommendedOption: "Go",
	}})
	if err == nil {
		t.Fatal("expected an unknown recommendation")
	}
}

func TestTaskChatRunRequestHashChangesWithThePayload(t *testing.T) {
	first := TaskChatRunRequestHash("implement", "narrow the scope", "pr-1", "explicit")
	second := TaskChatRunRequestHash("implement", "narrow the scope more", "pr-1", "explicit")
	if first == second {
		t.Fatal("a different instruction must change the hash")
	}
	if TaskChatRunRequestHash("implement", "narrow the scope", "pr-1", "explicit") != first {
		t.Fatal("the same payload must keep the same hash")
	}
}
