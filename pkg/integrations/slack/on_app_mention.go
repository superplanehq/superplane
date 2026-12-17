package slack

import (
	"context"
	"fmt"
	"net/http"

	"github.com/mitchellh/mapstructure"
	"github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type OnAppMention struct{}

type AppMentionMetadata struct {
	Channel           *ChannelMetadata `json:"channel,omitempty" mapstructure:"channel,omitempty"`
	AppSubscriptionID *string          `json:"appSubscriptionID,omitempty" mapstructure:"appSubscriptionID,omitempty"`
}

func (t *OnAppMention) Name() string {
	return "slack.onAppMention"
}

func (t *OnAppMention) Label() string {
	return "On App Mention"
}

func (t *OnAppMention) Description() string {
	return "Listen to messages mentioning the Slack App"
}

func (t *OnAppMention) Documentation() string {
	return `The On App Mention trigger starts a workflow execution when the Slack app is mentioned in a message.

## Use Cases

- **Slash commands**: Process commands from Slack messages
- **Bot interactions**: Create interactive Slack bots
- **Team workflows**: Trigger workflows from Slack conversations
- **Notification processing**: Process and respond to mentions

## Configuration

- **Channels**: Select one or more channels that the Slack app has joined.
- **All channels**: Accept mentions from any channel where Slack delivers mentions to the app. Invite the app to each channel you want to use.
- **Channel (legacy)**: Existing single-channel triggers continue to use this field. An unfiltered standalone trigger continues to receive all mentions.

## Event Data

Each mention event includes:
- **event**: Event information including message text, channel, and timestamp
- **user**: User who mentioned the app
- **channel**: Channel where the mention occurred
- **text**: The message text containing the mention

## Setup

This trigger automatically sets up a Slack event subscription when configured. The subscription is managed by SuperPlane and will be cleaned up when the trigger is removed.`
}

func (t *OnAppMention) Icon() string {
	return "slack"
}

func (t *OnAppMention) Color() string {
	return "gray"
}

func (t *OnAppMention) Configuration() []configuration.Field {
	return mentionChannelFields("channel")
}

func (t *OnAppMention) Setup(ctx core.TriggerContext) error {
	//
	// If subscription ID is already set, nothing to do.
	//
	var metadata AppMentionMetadata
	err := mapstructure.Decode(ctx.Metadata.Get(), &metadata)
	if err != nil {
		return fmt.Errorf("failed to decode metadata: %w", err)
	}

	//
	// Validate channel configuration
	//
	var config MentionChannelScope
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}
	if err := config.validate(true); err != nil {
		return err
	}
	if len(config.Channels) > 0 {
		if err := validateJoinedMentionChannels(ctx.Integration, ctx.HTTP, config.Channels); err != nil {
			return err
		}
	}

	channel, err := t.validateChannel(ctx, config.Channel, metadata)
	if err != nil {
		return fmt.Errorf("failed to validate channel: %w", err)
	}

	subscriptionID, err := t.subscribe(ctx, metadata)
	if err != nil {
		return fmt.Errorf("failed to subscribe to app events: %w", err)
	}

	return ctx.Metadata.Set(AppMentionMetadata{
		AppSubscriptionID: subscriptionID,
		Channel:           channel,
	})
}

func (t *OnAppMention) subscribe(ctx core.TriggerContext, metadata AppMentionMetadata) (*string, error) {
	if metadata.AppSubscriptionID != nil {
		logrus.Infof("using existing subscription %s", *metadata.AppSubscriptionID)
		return metadata.AppSubscriptionID, nil
	}

	logrus.Infof("creating new subscription")

	subscriptionID, err := ctx.Integration.Subscribe(SubscriptionConfiguration{
		EventTypes: []string{"app_mention"},
	})

	if err != nil {
		return nil, fmt.Errorf("failed to subscribe to app events: %w", err)
	}

	s := subscriptionID.String()
	return &s, nil
}

func (t *OnAppMention) validateChannel(ctx core.TriggerContext, channel string, metadata AppMentionMetadata) (*ChannelMetadata, error) {
	if channel == "" {
		return nil, nil
	}

	if metadata.Channel != nil && channel == metadata.Channel.ID {
		return metadata.Channel, nil
	}

	client, err := NewClient(context.Background(), ctx.Integration, ctx.HTTP)
	if err != nil {
		return nil, fmt.Errorf("failed to create Slack client: %w", err)
	}

	channelInfo, err := client.GetChannelInfo(channel)
	if err != nil {
		return nil, fmt.Errorf("channel validation failed: %w", err)
	}
	if channelInfo == nil {
		return nil, fmt.Errorf("Slack did not return the selected channel")
	}

	return &ChannelMetadata{
		ID:   channelInfo.ID,
		Name: channelInfo.Name,
	}, nil
}

func (t *OnAppMention) Hooks() []core.Hook {
	return []core.Hook{}
}

func (t *OnAppMention) HandleHook(ctx core.TriggerHookContext) (map[string]any, error) {
	return nil, nil
}

func (t *OnAppMention) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return http.StatusOK, nil, nil
}

func (t *OnAppMention) OnIntegrationMessage(ctx core.IntegrationMessageContext) error {
	var config MentionChannelScope
	err := mapstructure.Decode(ctx.Configuration, &config)
	if err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}
	if err := config.validate(true); err != nil {
		return err
	}

	message, _ := ctx.Message.(map[string]any)
	channel, _ := message["channel"].(string)
	channelType, _ := message["channel_type"].(string)
	if channel == "" || ((config.AllChannels || len(config.selectedChannels()) > 0) && !config.matches(channel, channelType)) {
		return nil
	}

	return ctx.Events.Emit("slack.app.mention", ctx.Message)
}

func (t *OnAppMention) Cleanup(ctx core.TriggerContext) error {
	return nil
}
