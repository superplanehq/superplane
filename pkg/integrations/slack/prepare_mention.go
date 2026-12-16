package slack

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const PrepareMentionActionName = "slack.prepareMention"

const MentionTaskTitleFallback = "Slack request"

type PrepareMention struct{}

type prepareMentionConfiguration struct {
	Channel string      `mapstructure:"channel"`
	Mention mentionData `mapstructure:"mention"`
}

type mentionData struct {
	Channel  string `mapstructure:"channel"`
	TS       string `mapstructure:"ts"`
	ThreadTS string `mapstructure:"thread_ts"`
	Text     string `mapstructure:"text"`
	User     string `mapstructure:"user"`
	BotID    string `mapstructure:"bot_id"`
	Subtype  string `mapstructure:"subtype"`
}

func (*PrepareMention) Name() string  { return PrepareMentionActionName }
func (*PrepareMention) Label() string { return "Prepare Slack Mention" }
func (*PrepareMention) Description() string {
	return "Get the original message and link for a Slack mention."
}
func (a *PrepareMention) Documentation() string {
	return a.Description()
}
func (*PrepareMention) Icon() string  { return "slack" }
func (*PrepareMention) Color() string { return "gray" }

func (*PrepareMention) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name: "channel", Label: "Channel", Type: configuration.FieldTypeIntegrationResource, Required: true,
			TypeOptions: &configuration.TypeOptions{Resource: &configuration.ResourceTypeOptions{Type: JoinedChannelResource}},
		},
		{Name: "mention", Label: "Mention event", Type: configuration.FieldTypeObject, Required: true},
	}
}

func (*PrepareMention) ExampleOutput() map[string]any {
	return map[string]any{
		"type":      "slack.mention.prepared",
		"timestamp": "2026-01-19T12:00:00Z",
		"data": map[string]any{
			"title": "Build time is wrong", "description": "Build time is wrong in the dashboard.",
			"threadUrl": "https://example.slack.com/archives/C42/p1700000000000001",
		},
	}
}

func (*PrepareMention) OutputChannels(any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (*PrepareMention) Setup(ctx core.SetupContext) error {
	// The mention is an expression until a run starts.
	var config struct{ Channel string }
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return err
	}
	if config.Channel == "" {
		return fmt.Errorf("select a Slack channel")
	}
	client, err := NewClient(context.Background(), ctx.Integration, ctx.HTTP)
	if err != nil {
		return err
	}
	channels, err := client.ListJoinedChannels()
	if err != nil {
		return fmt.Errorf("could not check which channels the Slack app has joined: %w", err)
	}
	if !slices.ContainsFunc(channels, func(channel ChannelInfo) bool { return channel.ID == config.Channel }) {
		return fmt.Errorf("invite the Slack app to the selected channel")
	}
	return nil
}

func (*PrepareMention) Execute(ctx core.ExecutionContext) error {
	var config prepareMentionConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return err
	}
	mention := config.Mention
	var metadata Metadata
	if err := mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata); err != nil {
		return err
	}
	if mention.Channel == "" || mention.Channel != config.Channel || mention.TS == "" ||
		mention.User == "" || mention.BotID != "" || mention.Subtype == "bot_message" || mention.User == metadata.UserID {
		return ctx.ExecutionState.Pass()
	}

	client, err := NewClient(context.Background(), ctx.Integration, ctx.HTTP)
	if err != nil {
		return err
	}
	if err := client.acknowledgeMention(mention.Channel, mention.TS); err != nil && ctx.Logger != nil {
		ctx.Logger.WithError(err).Info("Slack intake could not acknowledge the mention")
	}
	threadTS := mention.ThreadTS
	if threadTS == "" {
		threadTS = mention.TS
	}
	link, err := client.messagePermalink(mention.Channel, threadTS)
	if err != nil {
		return fmt.Errorf("Slack did not return a link to the thread: %w", err)
	}

	var parent string
	if threadTS != mention.TS {
		parent, err = client.threadParentText(mention.Channel, threadTS)
		if err != nil && ctx.Logger != nil {
			ctx.Logger.WithError(err).Info("Slack intake could not read the original message")
		}
	}
	text := strings.TrimSpace(mention.Text)
	if metadata.UserID != "" {
		text = strings.TrimSpace(strings.ReplaceAll(text, "<@"+metadata.UserID+">", ""))
		parent = strings.TrimSpace(strings.ReplaceAll(parent, "<@"+metadata.UserID+">", ""))
	}
	return ctx.ExecutionState.Emit(core.DefaultOutputChannel.Name, "slack.mention.prepared", []any{map[string]any{
		"title":       MentionTaskTitle(parent, text),
		"description": mentionDescription(parent, text),
		"threadUrl":   link.Permalink,
	}})
}

func MentionTaskTitle(parent, mention string) string {
	for _, text := range []string{parent, mention} {
		for line := range strings.SplitSeq(text, "\n") {
			title := strings.Join(strings.Fields(line), " ")
			if title == "" {
				continue
			}
			runes := []rune(title)
			if len(runes) > 120 {
				return strings.TrimSpace(string(runes[:119])) + "…"
			}
			return title
		}
	}
	return MentionTaskTitleFallback
}

func mentionDescription(parent, mention string) string {
	if parent == "" {
		return mention
	}
	if mention == "" || mention == parent {
		return parent
	}
	return "Original message\n\n" + parent + "\n\nMention\n\n" + mention
}

func (c *Client) acknowledgeMention(channel, ts string) error {
	body := map[string]string{"channel": channel, "timestamp": ts, "name": "eyes"}
	err := c.api(http.MethodPost, "reactions.add", nil, body, nil)
	var apiError *APIError
	if errors.As(err, &apiError) && apiError.code == "already_reacted" {
		return nil
	}
	return err
}

func (c *Client) threadParentText(channel, ts string) (string, error) {
	query := url.Values{"channel": {channel}, "latest": {ts}, "inclusive": {"true"}, "limit": {"1"}}
	var page struct {
		Messages []struct{ TS, Text string }
	}
	if err := c.api(http.MethodGet, "conversations.history", query, nil, &page); err != nil {
		return "", err
	}
	if len(page.Messages) == 0 || page.Messages[0].TS != ts {
		return "", nil
	}
	return strings.TrimSpace(page.Messages[0].Text), nil
}

func (*PrepareMention) Cancel(core.ExecutionContext) error      { return nil }
func (*PrepareMention) Cleanup(core.SetupContext) error         { return nil }
func (*PrepareMention) Hooks() []core.Hook                      { return nil }
func (*PrepareMention) HandleHook(core.ActionHookContext) error { return nil }
func (*PrepareMention) HandleWebhook(core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusOK, nil, nil
}
