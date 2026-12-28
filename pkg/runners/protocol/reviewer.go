package protocol

// ReviewerRoute records the agent and model for review scripts. The task
// supplies credentials through its environment or subscription files.
type ReviewerRoute struct {
	Harness       string  `json:"harness"`
	Source        string  `json:"source"`
	Provider      string  `json:"provider,omitempty"`
	Model         string  `json:"model"`
	ThinkingLevel string  `json:"thinking_level,omitempty"`
	CursorVariant *string `json:"cursor_variant,omitempty"`
}
