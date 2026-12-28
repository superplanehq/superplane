package slack

import (
	"context"

	"github.com/superplanehq/superplane/pkg/core"
)

const JoinedChannelResource = "joined-channel"

func (s *Slack) ListResources(resourceType string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
	if resourceType != "channel" && resourceType != JoinedChannelResource {
		return []core.IntegrationResource{}, nil
	}

	client, err := NewClient(context.Background(), ctx.Integration, ctx.HTTP)
	if err != nil {
		return nil, err
	}

	list := client.ListChannels
	if resourceType == JoinedChannelResource {
		list = client.ListJoinedChannels
	}
	channels, err := list()
	if err != nil {
		return nil, err
	}

	resources := make([]core.IntegrationResource, 0, len(channels))
	for _, channel := range channels {
		resources = append(resources, core.IntegrationResource{
			Type: resourceType,
			Name: channel.Name,
			ID:   channel.ID,
		})
	}

	return resources, nil
}
