package protocol

// ReviewerRoute records the model selected for this task. Credentials stay in
// the same environment and subscription files as the task's agent.
type ReviewerRoute struct {
	Harness       string  `json:"harness"`
	Source        string  `json:"source"`
	Provider      string  `json:"provider,omitempty"`
	Model         string  `json:"model"`
	ThinkingLevel string  `json:"thinking_level,omitempty"`
	CursorVariant *string `json:"cursor_variant,omitempty"`
}
