package pubsub

import (
	"fmt"
	"net/url"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
)

func (*PublishMessage) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.StringFieldsSchema("GCPPubSubMessage", "messageId", "topic")}
}

func (*CreateTopicComponent) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.StringFieldsSchema("GCPPubSubCreatedTopic", "topic", "name")}
}

func (*CreateSubscriptionComponent) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.StringFieldsSchema("GCPPubSubCreatedSubscription", "subscription", "topic", "type", "name")}
}

func (*DeleteTopicComponent) CallDefinition() core.ActionCallDefinition {
	return deletedDefinition("GCPPubSubDeletedTopic", "topic")
}

func (*DeleteSubscriptionComponent) CallDefinition() core.ActionCallDefinition {
	return deletedDefinition("GCPPubSubDeletedSubscription", "subscription")
}

func deletedDefinition(title, resource string) core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema(title, map[string]any{
		resource: map[string]any{"type": "string"}, "deleted": map[string]any{"type": "boolean"},
	}, resource, "deleted")}
}

func pubsubCallClient(ctx core.ActionCallContext, resources ...string) (*common.Client, error) {
	if err := common.ValidateResourceSegments(resources...); err != nil {
		return nil, err
	}
	client, err := common.NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	return client, common.ValidateResourceSegments(client.ProjectID())
}

func (c *PublishMessage) Call(ctx core.ActionCallContext) (any, error) {
	var config PublishMessageConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	data, err := c.buildMessageData(config)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, err := pubsubCallClient(ctx, config.Topic)
	if err != nil {
		return nil, err
	}
	id, err := PublishMessageToTopic(ctx.Context, client, client.ProjectID(), config.Topic, data, nil)
	if err != nil {
		return nil, err
	}
	return map[string]any{"topic": config.Topic, "messageId": id}, nil
}

func (*CreateTopicComponent) Call(ctx core.ActionCallContext) (any, error) {
	topic, _ := ctx.Configuration.(map[string]any)["topic"].(string)
	client, err := pubsubCallClient(ctx, topic)
	if err != nil {
		return nil, err
	}
	if err := CreateTopic(ctx.Context, client, client.ProjectID(), topic); err != nil {
		return nil, err
	}
	return map[string]any{"topic": topic, "name": fmt.Sprintf("projects/%s/topics/%s", client.ProjectID(), topic)}, nil
}

func (*DeleteTopicComponent) Call(ctx core.ActionCallContext) (any, error) {
	topic, _ := ctx.Configuration.(map[string]any)["topic"].(string)
	client, err := pubsubCallClient(ctx, topic)
	if err != nil {
		return nil, err
	}
	if err := DeleteTopic(ctx.Context, client, client.ProjectID(), topic); err != nil {
		return nil, err
	}
	return map[string]any{"topic": topic, "deleted": true}, nil
}

func (*CreateSubscriptionComponent) Call(ctx core.ActionCallContext) (any, error) {
	var config CreateSubscriptionConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, err := pubsubCallClient(ctx, config.Topic, config.Subscription)
	if err != nil {
		return nil, err
	}
	project := client.ProjectID()
	if config.Type == "push" {
		endpoint, parseErr := url.Parse(config.PushEndpoint)
		if parseErr != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil {
			return nil, &core.ActionInputError{Err: fmt.Errorf("enter an HTTPS push endpoint")}
		}
		err = CreatePushSubscription(ctx.Context, client, project, config.Subscription, config.Topic, config.PushEndpoint)
	} else {
		err = CreatePullSubscription(ctx.Context, client, project, config.Subscription, config.Topic)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"subscription": config.Subscription, "topic": config.Topic, "type": config.Type, "name": fmt.Sprintf("projects/%s/subscriptions/%s", project, config.Subscription)}, nil
}

func (*DeleteSubscriptionComponent) Call(ctx core.ActionCallContext) (any, error) {
	subscription, _ := ctx.Configuration.(map[string]any)["subscription"].(string)
	client, err := pubsubCallClient(ctx, subscription)
	if err != nil {
		return nil, err
	}
	if err := DeleteSubscription(ctx.Context, client, client.ProjectID(), subscription); err != nil {
		return nil, err
	}
	return map[string]any{"subscription": subscription, "deleted": true}, nil
}
