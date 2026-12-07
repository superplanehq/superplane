package factories

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/yaml"
	"github.com/superplanehq/superplane/test/support"
)

func TestCustomAutomationAcceptsAClaudeSubscription(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	agent, err := customAutomationAgent(db, factory, &pb.FactoryAppTemplateAgent{
		Component: "runnerClaudeCode", Model: "opus", CredentialSource: runner.CredentialsSourceSubscription,
	})
	require.NoError(t, err)
	assert.True(t, agent.subscription())
	assert.Equal(t, "opus", agent.model(), "a Claude subscription keeps its Claude model")

	_, err = customAutomationAgent(db, factory, &pb.FactoryAppTemplateAgent{
		Component: "runnerOpenRouter", CredentialSource: runner.CredentialsSourceSubscription,
	})
	require.Error(t, err)

	for model, accepted := range map[string]bool{"opus": true, "sonnet[1m]": true, "claude-sonnet-4-5": true, "gpt-5.4": false, "": false} {
		ok, err := models.RunnerAcceptsModel(db, r.Organization.ID, &factory.ID, "runnerClaudeCode", map[string]any{"credentials": agent.credentials()}, model, uuid.New())
		require.NoError(t, err)
		assert.Equal(t, accepted, ok, model)
	}
	ok, err := models.RunnerAcceptsModel(db, r.Organization.ID, nil, "runnerClaudeCode", map[string]any{"credentials": agent.credentials()}, "opus")
	require.NoError(t, err)
	assert.False(t, ok, "a subscription needs a workspace task owner")
}

func TestClaudeSubscriptionTemplateAgentKeepsClaudeCode(t *testing.T) {
	agent := &factoryTemplateAgent{component: "runnerClaudeCode", credentialSource: runner.CredentialsSourceSubscription}
	node := &yaml.Node{Component: "runnerClaudeCode", Configuration: map[string]any{"model": "sonnet", "credentials": map[string]any{"source": "integration"}}}
	rewriteFactoryAgent(node, agent)
	assert.Equal(t, "runnerClaudeCode", node.Component)
	assert.Equal(t, "sonnet", node.Configuration["model"])
	assert.Equal(t, map[string]any{"source": runner.CredentialsSourceSubscription}, node.Configuration["credentials"])
}
