package models

import "strings"

const (
	// ConversationWindowRetentionPercent is the share of the budget kept when
	// the history is longer than the hard limit. The kept share is the newest
	// messages.
	ConversationWindowRetentionPercent = 80
	ConversationWindowTruncationMarker = "\n… middle omitted from this rewind …\n"
)

// ConversationTurn is one message in a rewind window. Role is the label the
// assistant sees, such as User or Agent.
type ConversationTurn struct {
	Role string
	Text string
	// ID is the chat message id. The assistant cites it as origin_message_id.
	ID string
	// Current is true for the user message this assistant turn received.
	Current bool
}

// ConversationWindow is the newest share of a conversation that fits the budget.
type ConversationWindow struct {
	Messages []ConversationTurn
	Omitted  int
}

// WindowConversation keeps the newest messages that fit the budget.
// hardLimit is a rune budget for the whole window. When the history is
// longer, the function keeps retentionPercent of that budget, newest first.
// A single newest message that is still too long is cut in the middle.
func WindowConversation(turns []ConversationTurn, hardLimit, retentionPercent int) ConversationWindow {
	if len(turns) == 0 || hardLimit <= 0 {
		return ConversationWindow{Omitted: len(turns)}
	}
	if conversationTurnsCost(turns) <= hardLimit {
		return ConversationWindow{Messages: append([]ConversationTurn(nil), turns...)}
	}
	if retentionPercent <= 0 {
		retentionPercent = ConversationWindowRetentionPercent
	}
	target := max(1, hardLimit*retentionPercent/100)
	selected := make([]ConversationTurn, 0, len(turns))
	used := 0
	for index := len(turns) - 1; index >= 0; index-- {
		turn := turns[index]
		cost := conversationTurnCost(turn)
		if used+cost <= target {
			selected = append(selected, turn)
			used += cost
			continue
		}
		if len(selected) == 0 {
			turn.Text = truncateConversationTurn(turn.Text, target-conversationTurnEnvelope(turn))
			selected = append(selected, turn)
			index--
		}
		reverseConversationTurns(selected)
		return ConversationWindow{Messages: selected, Omitted: index + 1}
	}
	reverseConversationTurns(selected)
	return ConversationWindow{Messages: selected}
}

func conversationTurnsCost(turns []ConversationTurn) int {
	total := 0
	for _, turn := range turns {
		total += conversationTurnCost(turn)
	}
	return total
}

func conversationTurnCost(turn ConversationTurn) int {
	return conversationTurnEnvelope(turn) + len([]rune(strings.TrimSpace(turn.Text)))
}

func conversationTurnEnvelope(turn ConversationTurn) int {
	return len([]rune(turn.Role)) + len(": \n")
}

func truncateConversationTurn(text string, limit int) string {
	runes := []rune(strings.TrimSpace(text))
	if limit < 0 {
		limit = 0
	}
	if len(runes) <= limit {
		return string(runes)
	}
	marker := []rune(ConversationWindowTruncationMarker)
	if limit <= len(marker) {
		return string(runes[:limit])
	}
	contentLimit := limit - len(marker)
	headLength := contentLimit / 2
	tailLength := contentLimit - headLength
	return string(runes[:headLength]) + ConversationWindowTruncationMarker + string(runes[len(runes)-tailLength:])
}

func reverseConversationTurns(turns []ConversationTurn) {
	for left, right := 0, len(turns)-1; left < right; left, right = left+1, right-1 {
		turns[left], turns[right] = turns[right], turns[left]
	}
}
