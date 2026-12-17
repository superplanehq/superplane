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

type OnAppMentionConfiguration struct {
	Channel string `json:"channel" mapstructure:"channel"`
}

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

- **Channel**: Optional channel filter - if specified, only mentions in this channel will trigger (leave empty to listen to all channels)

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
	return []configuration.Field{
		{
			Name:     "channel",
			Label:    "Channel",
			Type:     configuration.FieldTypeIntegrationResource,
			Required: false,
			TypeOptions: &configuration.TypeOptions{
				Resource: &configuration.ResourceTypeOptions{
					Type: "channel",
				},
			},
		},
	}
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
	var config OnAppMentionConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	channel, err := t.validateChannel(ctx, config, metadata)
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

func (t *OnAppMention) validateChannel(ctx core.TriggerContext, config OnAppMentionConfiguration, metadata AppMentionMetadata) (*ChannelMetadata, error) {
	var channelInfo *ChannelInfo
	if config.Channel == "" {
		return nil, nil
	}

	if metadata.Channel != nil && config.Channel == metadata.Channel.ID {
		return metadata.Channel, nil
	}

	client, err := NewClient(context.Background(), ctx.Integration, ctx.HTTP)
	if err != nil {
		return nil, fmt.Errorf("failed to create Slack client: %w", err)
	}

	channelInfo, err = client.GetChannelInfo(config.Channel)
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
	config := OnAppMentionConfiguration{}
	err := mapstructure.Decode(ctx.Configuration, &config)
	if err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	message, _ := ctx.Message.(map[string]any)
	channel, _ := message["channel"].(string)
	if channel == "" {
		return nil
	}

	//
	// If channel configuration is set and does not match the message channel, ignore the message.
	//
	if config.Channel != "" && config.Channel != channel {
		ctx.Logger.Infof("message channel %s does not match configuration channel %s, ignoring", channel, config.Channel)
		return nil
	}

	//
	// Othewise, emit message.
	//
	return ctx.Events.Emit("slack.app.mention", ctx.Message)
}

func (t *OnAppMention) Cleanup(ctx core.TriggerContext) error {
	return nil
}
