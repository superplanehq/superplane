package models

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowConversationKeepsTheNewestShare(t *testing.T) {
	turns := []ConversationTurn{
		{Role: "User", Text: "oldest context"},
		{Role: "Agent", Text: "older answer"},
		{Role: "User", Text: "recent context"},
		{Role: "Agent", Text: "latest answer"},
	}
	hardLimit := conversationTurnCost(turns[1]) + conversationTurnCost(turns[2]) + conversationTurnCost(turns[3]) + 1

	window := WindowConversation(turns, hardLimit, ConversationWindowRetentionPercent)

	require.NotEmpty(t, window.Messages)
	assert.Equal(t, turns[len(turns)-len(window.Messages):], window.Messages)
	assert.Equal(t, len(turns)-len(window.Messages), window.Omitted)
	assert.LessOrEqual(t, conversationTurnsCost(window.Messages), hardLimit*ConversationWindowRetentionPercent/100)
}

func TestWindowConversationKeepsEveryTurnThatFits(t *testing.T) {
	turns := []ConversationTurn{{Role: "User", Text: "first"}, {Role: "Agent", Text: "second"}}

	window := WindowConversation(turns, conversationTurnsCost(turns), ConversationWindowRetentionPercent)

	assert.Equal(t, turns, window.Messages)
	assert.Zero(t, window.Omitted)
}

func TestWindowConversationTruncatesOnlyTheNewestCopy(t *testing.T) {
	original := strings.Repeat("context ", 100)
	turns := []ConversationTurn{{Role: "User", Text: original}}

	window := WindowConversation(turns, 120, ConversationWindowRetentionPercent)

	require.Len(t, window.Messages, 1)
	assert.Contains(t, window.Messages[0].Text, ConversationWindowTruncationMarker)
	assert.Equal(t, original, turns[0].Text)
	assert.LessOrEqual(t, conversationTurnCost(window.Messages[0]), 120)
	assert.Equal(t, 0, window.Omitted)
}

func TestWindowConversationReportsHowManyTurnsWereOmitted(t *testing.T) {
	window := WindowConversation(nil, 100, ConversationWindowRetentionPercent)
	assert.Equal(t, 0, window.Omitted)
	assert.Empty(t, window.Messages)
}
