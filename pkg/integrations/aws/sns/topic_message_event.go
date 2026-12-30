package sns

import "maps"

const topicMessageEventType = "aws.sns.topic.message"

// SanitizeTopicMessageEvent projects a stored SNS event onto its notification fields.
// It preserves the event envelope and does not modify the stored data.
func SanitizeTopicMessageEvent(payload any) any {
	event, _ := payload.(map[string]any)
	eventType, _ := event["type"].(string)
	if eventType != topicMessageEventType {
		return payload
	}

	notification, ok := event["data"].(map[string]any)
	if !ok {
		return payload
	}

	fields := [...]string{"Type", "MessageId", "TopicArn", "Subject", "Message", "Timestamp", "MessageAttributes"}
	filtered := make(map[string]any, len(fields))
	for _, field := range fields {
		if value, ok := notification[field]; ok {
			filtered[field] = value
		}
	}
	result := maps.Clone(event)
	result["data"] = filtered
	return result
}
