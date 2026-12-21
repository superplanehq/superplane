package slack

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type MentionChannelScope struct {
	Channel     string   `mapstructure:"channel"`
	Channels    []string `mapstructure:"channels"`
	AllChannels bool     `mapstructure:"allChannels"`
}

func mentionChannelFields(legacyResource string) []configuration.Field {
	return []configuration.Field{
		{
			Name: "channels", Label: "Channels", Type: configuration.FieldTypeIntegrationResource,
			Description: "Select channels that the Slack app has joined.",
			TypeOptions: &configuration.TypeOptions{Resource: &configuration.ResourceTypeOptions{Type: JoinedChannelResource, Multi: true}},
		},
		{
			Name: "allChannels", Label: "All channels", Type: configuration.FieldTypeBool,
			Description: "Accept mentions from all channels where Slack delivers mentions to the app.",
		},
		{
			Name: "channel", Label: "Channel (legacy)", Type: configuration.FieldTypeIntegrationResource,
			Description: "Use Channels for new configurations.",
			TypeOptions: &configuration.TypeOptions{Resource: &configuration.ResourceTypeOptions{Type: legacyResource}},
		},
	}
}

func (scope MentionChannelScope) selectedChannels() []string {
	if len(scope.Channels) == 0 && scope.Channel != "" {
		return []string{scope.Channel}
	}
	return scope.Channels
}

func (scope MentionChannelScope) validate(allowUnfiltered bool) error {
	if (scope.AllChannels && len(scope.selectedChannels()) > 0) || (scope.Channel != "" && len(scope.Channels) > 0) {
		return fmt.Errorf("select only one Slack channel scope")
	}
	if !allowUnfiltered && !scope.AllChannels && len(scope.selectedChannels()) == 0 {
		return fmt.Errorf("select at least one Slack channel")
	}
	return nil
}

func (scope MentionChannelScope) matches(channel, channelType string) bool {
	if channel == "" {
		return false
	}
	if scope.AllChannels {
		return !strings.HasPrefix(channel, "D") && channelType != "im" && channelType != "mpim"
	}
	return slices.Contains(scope.selectedChannels(), channel)
}

func validateJoinedMentionChannels(integration core.IntegrationContext, http core.HTTPContext, selected []string) error {
	client, err := NewClient(context.Background(), integration, http)
	if err != nil {
		return err
	}
	channels, err := client.ListJoinedChannels()
	if err != nil {
		return fmt.Errorf("could not check which channels the Slack app has joined: %w", err)
	}
	for _, id := range selected {
		if !slices.ContainsFunc(channels, func(channel ChannelInfo) bool { return channel.ID == id }) {
			return fmt.Errorf("invite the Slack app to the selected channel %s", id)
		}
	}
	return nil
}
