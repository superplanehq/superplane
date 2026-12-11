package slack

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type runnerAction struct {
	method, label, description string
	fields                     []configuration.Field
	definition                 core.ActionCallDefinition
	call                       func(core.ActionCallContext) (any, error)
}

func (a runnerAction) Name() string                            { return "slack." + a.method }
func (a runnerAction) Label() string                           { return a.label }
func (a runnerAction) Description() string                     { return a.description }
func (a runnerAction) Documentation() string                   { return a.description }
func (a runnerAction) Icon() string                            { return "slack" }
func (a runnerAction) Color() string                           { return "gray" }
func (a runnerAction) ExampleOutput() map[string]any           { return nil }
func (a runnerAction) OutputChannels(any) []core.OutputChannel { return nil }
func (a runnerAction) Setup(core.SetupContext) error {
	return fmt.Errorf("use this action from a runner step")
}
func (a runnerAction) Execute(core.ExecutionContext) error {
	return fmt.Errorf("use this action from a runner step")
}
func (a runnerAction) Hooks() []core.Hook                      { return nil }
func (a runnerAction) HandleHook(core.ActionHookContext) error { return nil }
func (a runnerAction) HandleWebhook(core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusNotFound, nil, nil
}
func (a runnerAction) Cancel(core.ExecutionContext) error           { return nil }
func (a runnerAction) Cleanup(core.SetupContext) error              { return nil }
func (a runnerAction) RunnerOnly()                                  {}
func (a runnerAction) Configuration() []configuration.Field         { return a.fields }
func (a runnerAction) CallDefinition() core.ActionCallDefinition    { return a.definition }
func (a runnerAction) Call(ctx core.ActionCallContext) (any, error) { return a.call(ctx) }

var (
	stringSchema  = map[string]any{"type": "string"}
	boolSchema    = map[string]any{"type": "boolean"}
	numberSchema  = map[string]any{"type": "number"}
	messageSchema = core.ObjectCallSchema("SlackMessage", map[string]any{
		"ts": stringSchema, "text": stringSchema, "user": stringSchema, "thread_ts": stringSchema,
	})
	messageRefSchema = core.ObjectCallSchema("SlackMessageReference", map[string]any{
		"channel": stringSchema, "ts": stringSchema,
	}, "channel", "ts")
	postedSchema = core.ObjectCallSchema("SlackPostedMessage", map[string]any{
		"channel": stringSchema, "ts": stringSchema, "message": messageSchema,
	}, "channel", "ts", "message")
	updatedSchema = core.ObjectCallSchema("SlackUpdatedMessage", map[string]any{
		"channel": stringSchema, "ts": stringSchema, "text": stringSchema, "message": messageSchema,
	}, "channel", "ts")
)

func textField(name, label string, required bool) configuration.Field {
	return configuration.Field{Name: name, Label: label, Type: configuration.FieldTypeString, Required: required}
}

func numberField(name, label string, required bool, min, max int) configuration.Field {
	return configuration.Field{Name: name, Label: label, Type: configuration.FieldTypeNumber, Required: required,
		TypeOptions: &configuration.TypeOptions{Number: &configuration.NumberTypeOptions{Min: &min, Max: &max}}}
}

func arraySchema(item map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": item}
}

func companionActions() []core.Action {
	channel := textField("channel", "Channel ID", true)
	ts := textField("ts", "Message timestamp", true)
	reaction := textField("name", "Emoji name", true)
	page := []configuration.Field{textField("cursor", "Page cursor", false), numberField("limit", "Page size", false, 1, 200)}
	messagePage := append([]configuration.Field{textField("oldest", "Oldest timestamp", false), textField("latest", "Latest timestamp", false),
		{Name: "inclusive", Label: "Include boundary messages", Type: configuration.FieldTypeBool}}, page...)
	conversation := core.ObjectCallSchema("SlackConversation", map[string]any{"id": stringSchema, "name": stringSchema, "is_member": boolSchema}, "id")
	user := core.ObjectCallSchema("SlackUser", map[string]any{"id": stringSchema, "name": stringSchema, "real_name": stringSchema}, "id")
	file := core.ObjectCallSchema("SlackFile", map[string]any{"id": stringSchema, "name": stringSchema, "title": stringSchema, "mimetype": stringSchema, "size": numberSchema, "permalink": stringSchema}, "id")
	messageFields := []configuration.Field{channel, ts}
	actions := []core.Action{
		runnerAction{"updateMessage", "Update Message", "Update only the supplied message fields; pass an empty blocks list to clear blocks.", append([]configuration.Field{channel, ts, textField("text", "Message text", false), {Name: "linkNames", Label: "Link names", Type: configuration.FieldTypeBool}}, sectionBlocksField()), core.ActionCallDefinition{OutputSchema: updatedSchema, PartialUpdate: true}, updateMessage},
		runnerAction{"deleteMessage", "Delete Message", "Delete a message posted by the selected Slack app.", messageFields, core.ActionCallDefinition{OutputSchema: messageRefSchema}, writeAction("chat.delete", "ts")},
		runnerAction{"sendThreadReply", "Send Thread Reply", "Send a reply to a Slack thread.", []configuration.Field{channel, textField("threadTs", "Thread timestamp", true), textField("text", "Reply text", true)}, core.ActionCallDefinition{OutputSchema: postedSchema}, (&SendTextMessage{}).Call},
		readAction("listConversations", "List Conversations", "List visible conversations. Pass nextCursor to read the next page.", "conversations.list", append([]configuration.Field{{Name: "types", Label: "Conversation types", Type: configuration.FieldTypeList, TypeOptions: &configuration.TypeOptions{List: &configuration.ListTypeOptions{ItemDefinition: &configuration.ListItemDefinition{Type: configuration.FieldTypeString}}}}, {Name: "excludeArchived", Label: "Exclude archived", Type: configuration.FieldTypeBool}}, page...), "channels", pagedSchema("SlackConversationPage", "channels", conversation), true),
		readAction("getConversation", "Get Conversation", "Get a Slack conversation by ID.", "conversations.info", []configuration.Field{channel}, "channel", conversation, false),
		readAction("getConversationHistory", "Get Conversation History", "Read a page of messages in a conversation visible to the Slack app.", "conversations.history", append([]configuration.Field{channel}, messagePage...), "messages", pagedSchema("SlackMessagePage", "messages", messageSchema), true),
		readAction("getThreadReplies", "Get Thread Replies", "Read a page of thread replies where Slack permits bot-token access.", "conversations.replies", append([]configuration.Field{channel, ts}, messagePage...), "messages", pagedSchema("SlackMessagePage", "messages", messageSchema), true),
		readAction("getUser", "Get User", "Look up a Slack user by ID.", "users.info", []configuration.Field{textField("user", "User ID", true)}, "user", user, false),
		readAction("lookupUserByEmail", "Look Up User by Email", "Look up a Slack user by email address.", "users.lookupByEmail", []configuration.Field{textField("email", "Email address", true)}, "user", user, false),
		runnerAction{"addReaction", "Add Reaction", "Add an emoji reaction to a message.", append([]configuration.Field{channel, ts}, reaction), core.ActionCallDefinition{OutputSchema: messageRefSchema}, writeAction("reactions.add", "timestamp")},
		runnerAction{"removeReaction", "Remove Reaction", "Remove the app's emoji reaction from a message.", append([]configuration.Field{channel, ts}, reaction), core.ActionCallDefinition{OutputSchema: messageRefSchema}, writeAction("reactions.remove", "timestamp")},
		readAction("getReactions", "Get Reactions", "Read the reactions on a Slack message.", "reactions.get", messageFields, "message", core.ObjectCallSchema("SlackMessageReactions", map[string]any{
			"ts": stringSchema, "reactions": arraySchema(core.ObjectCallSchema("SlackReaction", map[string]any{"name": stringSchema, "count": numberSchema, "users": arraySchema(stringSchema)}, "name", "count")),
		}), false),
		readAction("getFile", "Get File", "Read Slack file metadata by ID.", "files.info", []configuration.Field{textField("file", "File ID", true)}, "file", file, false),
	}
	return append(actions, operationActions()...)
}

func pagedSchema(title, field string, item map[string]any) map[string]any {
	return core.ObjectCallSchema(title, map[string]any{field: arraySchema(item), "nextCursor": stringSchema, "hasMore": boolSchema}, field, "nextCursor", "hasMore")
}

func sectionBlocksField() configuration.Field {
	return configuration.Field{Name: "blocks", Label: "Text blocks", Type: configuration.FieldTypeList,
		TypeOptions: &configuration.TypeOptions{List: &configuration.ListTypeOptions{MaxItems: ptrInt(50), ItemDefinition: &configuration.ListItemDefinition{
			Type: configuration.FieldTypeObject, Schema: []configuration.Field{textField("text", "Block text", true)},
		}}}}
}

func actionInputError(message string) error {
	return &core.ActionInputError{Err: errors.New(message)}
}

func newCallClient(ctx core.ActionCallContext) (*Client, error) {
	return NewClient(ctx.Context, ctx.Integration, ctx.HTTP)
}

func (*SendTextMessage) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: postedSchema}
}

func (*SendTextMessage) Call(ctx core.ActionCallContext) (any, error) {
	var input SendTextMessageConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &input); err != nil {
		return nil, actionInputError("Enter a channel and message text.")
	}
	response, err := postTextMessage(ctx, input)
	if err != nil {
		return nil, err
	}
	return checkedMessage(response)
}

func postTextMessage(ctx core.ActionCallContext, input SendTextMessageConfiguration) (*ChatPostMessageResponse, error) {
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	return client.PostMessage(ChatPostMessageRequest{Channel: input.Channel, Text: input.Text, ThreadTimestamp: input.ThreadTS})
}

func checkedMessage(message *ChatPostMessageResponse) (*ChatPostMessageResponse, error) {
	if message.TS == "" || message.Channel == "" || message.Message == nil {
		return nil, fmt.Errorf("Slack returned no message reference")
	}
	return message, nil
}

func readAction(method, label, description, endpoint string, fields []configuration.Field, field string, schema map[string]any, paged bool) runnerAction {
	return runnerAction{method, label, description, fields, core.ActionCallDefinition{OutputSchema: schema, ReadOnly: true}, func(ctx core.ActionCallContext) (any, error) {
		query, err := actionQuery(endpoint, ctx.Configuration.(map[string]any))
		if err != nil {
			return nil, err
		}
		client, err := newCallClient(ctx)
		if err != nil {
			return nil, err
		}
		var response map[string]any
		if err := client.api(http.MethodGet, endpoint, query, nil, &response); err != nil {
			return nil, err
		}
		if !paged {
			result, ok := response[field].(map[string]any)
			if !ok {
				return nil, fmt.Errorf("Slack returned no matching resource")
			}
			return result, nil
		}
		items, ok := response[field].([]any)
		if !ok {
			return nil, fmt.Errorf("Slack returned no result list")
		}
		metadata, _ := response["response_metadata"].(map[string]any)
		cursor, _ := metadata["next_cursor"].(string)
		cursor = strings.TrimSpace(cursor)
		hasMore, _ := response["has_more"].(bool)
		return map[string]any{field: items, "nextCursor": cursor, "hasMore": hasMore || cursor != ""}, nil
	}}
}

func actionQuery(endpoint string, input map[string]any) (url.Values, error) {
	query := url.Values{}
	for key, value := range input {
		switch key {
		case "limit":
			limit, err := strconv.Atoi(fmt.Sprint(value))
			if err != nil || limit < 1 || limit > 200 {
				return nil, actionInputError("Enter a page size from 1 to 200.")
			}
		case "excludeArchived":
			key = "exclude_archived"
		case "types":
			var types []string
			if err := mapstructure.Decode(value, &types); err != nil {
				return nil, actionInputError("Enter valid Slack conversation types.")
			}
			for _, kind := range types {
				switch kind {
				case "public_channel", "private_channel", "im", "mpim":
				default:
					return nil, actionInputError("Enter valid Slack conversation types.")
				}
			}
			value = strings.Join(types, ",")
		case "ts":
			if endpoint == "reactions.get" {
				key = "timestamp"
			}
		}
		query.Set(key, fmt.Sprint(value))
	}
	return query, nil
}

func writeAction(endpoint, timestampKey string) func(core.ActionCallContext) (any, error) {
	return func(ctx core.ActionCallContext) (any, error) {
		input := ctx.Configuration.(map[string]any)
		client, err := newCallClient(ctx)
		if err != nil {
			return nil, err
		}
		body := input
		if timestampKey != "ts" {
			body = map[string]any{"channel": input["channel"], timestampKey: input["ts"], "name": input["name"]}
		}
		if err := client.api(http.MethodPost, endpoint, nil, body, nil); err != nil {
			return nil, err
		}
		return map[string]any{"channel": input["channel"], "ts": input["ts"]}, nil
	}
}

type updateMessageInput struct {
	Channel   string
	TS        string
	Text      *string
	LinkNames *bool
	Blocks    *[]struct{ Text string }
}

func updateMessage(ctx core.ActionCallContext) (any, error) {
	var input updateMessageInput
	if err := mapstructure.Decode(ctx.Configuration, &input); err != nil || (input.Text == nil && input.Blocks == nil) {
		return nil, actionInputError("Supply message text or blocks to update.")
	}
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	body := map[string]any{"channel": input.Channel, "ts": input.TS}
	if input.LinkNames != nil {
		body["link_names"] = *input.LinkNames
	}
	if input.Text != nil {
		body["text"] = *input.Text
	}
	if input.Blocks != nil {
		blocks := make([]any, 0, len(*input.Blocks))
		for _, block := range *input.Blocks {
			if strings.TrimSpace(block.Text) == "" {
				return nil, actionInputError("Enter text for each message block.")
			}
			blocks = append(blocks, map[string]any{"type": "section", "text": map[string]string{"type": "mrkdwn", "text": block.Text}})
		}
		body["blocks"] = blocks
	} else {
		// Slack strips existing blocks when chat.update includes only text.
		var state struct{ Message *struct{ Blocks []any } }
		query := url.Values{"channel": {input.Channel}, "timestamp": {input.TS}}
		if err := client.api(http.MethodGet, "reactions.get", query, nil, &state); err != nil {
			return nil, err
		}
		if state.Message == nil {
			return nil, fmt.Errorf("Slack returned no message to update")
		}
		if len(state.Message.Blocks) != 0 {
			body["blocks"] = state.Message.Blocks
		}
	}
	var result struct {
		Channel string         `json:"channel"`
		TS      string         `json:"ts"`
		Text    *string        `json:"text,omitempty"`
		Message map[string]any `json:"message,omitempty"`
	}
	if err := client.api(http.MethodPost, "chat.update", nil, body, &result); err != nil {
		return nil, err
	}
	if result.Channel == "" || result.TS == "" {
		return nil, fmt.Errorf("Slack returned no message reference")
	}
	return result, nil
}
