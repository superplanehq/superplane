package messages

import (
	"encoding/json"

	"github.com/renderedtext/go-tackle"
	"github.com/superplanehq/superplane/pkg/models/factory"
)

// FactoryWorkOrderNotificationRoutingKey: work order activity -> FactoryNotificationConsumer -> notification emails.
const FactoryWorkOrderNotificationRoutingKey = "factory-work-order-notification"
const FactoryNotificationServiceName = "superplane." + CanvasExchange + "." + FactoryWorkOrderNotificationRoutingKey + ".worker-consumer"

// FactoryWorkOrderNotificationMessage carries the notification payload for
// one work order event. Publishers emit it after the database transaction
// commits, so the consumer never sees rolled-back activity. The payload is
// self-contained (actor, comment body, transition) to avoid re-reading the
// timeline and racing with later writes.
type FactoryWorkOrderNotificationMessage struct {
	OrganizationID string `json:"organization_id"`
	FactoryID      string `json:"factory_id"`
	OrderID        string `json:"order_id"`
	// EventType is one of the factory event type constants
	// (`order.comment.added`, `order.assignees.updated`, ...).
	EventType string `json:"event_type"`
	// ActorUserID identifies the user who caused the event. Empty for
	// automation actors; those recipients are never excluded.
	ActorUserID string `json:"actor_user_id,omitempty"`
	// ActorName is a display name for automation actors (app or node name).
	ActorName        string   `json:"actor_name,omitempty"`
	AssignedUserIDs  []string `json:"assigned_user_ids,omitempty"`
	CommentBody      string   `json:"comment_body,omitempty"`
	MentionedUserIDs []string `json:"mentioned_user_ids,omitempty"`
	FromState        string   `json:"from_state,omitempty"`
	ToState          string   `json:"to_state,omitempty"`
	Result           string   `json:"result,omitempty"`
	ArtifactType     string   `json:"artifact_type,omitempty"`
	// StatusNote* carry a task status note update into the email,
	// so the consumer never has to re-read the (latest-only, mutable)
	// note off the order row and risk describing a later update.
	StatusNoteHeadline string `json:"status_note_headline,omitempty"`
	StatusNoteBody     string `json:"status_note_body,omitempty"`
	StatusNoteCtaLabel string `json:"status_note_cta_label,omitempty"`
	StatusNoteCtaURL   string `json:"status_note_cta_url,omitempty"`
	// QuestionPrompt is the first survey prompt, or the wait text when
	// there is no survey, for an agent-question notification.
	QuestionPrompt string `json:"question_prompt,omitempty"`
	// SessionStarterUserID is the user who started the planning session,
	// when that person is not already the task creator.
	SessionStarterUserID string `json:"session_starter_user_id,omitempty"`
	RunID                string `json:"run_id,omitempty"`
	AutomationName       string `json:"automation_name,omitempty"`
}

func (m FactoryWorkOrderNotificationMessage) Publish() error {
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}

	if m.EventType == factory.EventTypeOrderRunFailed {
		// Route directly to the notification queue. Other consumers share the
		// work order routing key and could mask a missing notification queue.
		options := tackle.Options{Service: FactoryNotificationServiceName, RoutingKey: FactoryWorkOrderNotificationRoutingKey}
		return publishConfirmedToQueue(options.GetQueueName(), body)
	}
	return Publish(CanvasExchange, FactoryWorkOrderNotificationRoutingKey, body)
}
