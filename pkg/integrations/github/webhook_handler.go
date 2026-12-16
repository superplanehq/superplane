package github

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v84/github"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
)

type Webhook struct {
	ID          int64  `json:"id"`
	WebhookName string `json:"name"`
	// Hooks has one entry per repository for a multi-repository webhook.
	Hooks []RepositoryWebhook `json:"hooks,omitempty" mapstructure:"hooks"`
}

type RepositoryWebhook struct {
	Repository string `json:"repository" mapstructure:"repository"`
	ID         int64  `json:"id" mapstructure:"id"`
	Name       string `json:"name" mapstructure:"name"`
}

type GitHubWebhookHandler struct{}

func (h *GitHubWebhookHandler) CompareConfig(a, b any) (bool, error) {
	configA := common.WebhookConfiguration{}
	configB := common.WebhookConfiguration{}

	err := mapstructure.Decode(a, &configA)
	if err != nil {
		return false, err
	}
	err = mapstructure.Decode(b, &configB)
	if err != nil {
		return false, err
	}
	if configA.Type != configB.Type {
		return false, nil
	}
	if configA.Type == models.WebhookTypeFactoryConfigurationSync {
		return configA.InstallationID == configB.InstallationID && configA.RepositoryID == configB.RepositoryID, nil
	}

	if len(configA.Repositories) == 0 && len(configB.Repositories) == 0 && configA.Repository != configB.Repository {
		return false, nil
	}
	if !configA.SameRepositories(configB) {
		return false, nil
	}

	// Compare event types - normalize to slices for comparison
	eventsA := configA.EventTypes
	if len(eventsA) == 0 && configA.EventType != "" {
		eventsA = []string{configA.EventType}
	}

	eventsB := configB.EventTypes
	if len(eventsB) == 0 && configB.EventType != "" {
		eventsB = []string{configB.EventType}
	}

	if len(eventsA) != len(eventsB) {
		return false, nil
	}

	// Create a map to compare events regardless of order
	eventMap := make(map[string]bool)
	for _, e := range eventsA {
		eventMap[e] = true
	}
	for _, e := range eventsB {
		if !eventMap[e] {
			return false, nil
		}
	}

	return true, nil
}

func (h *GitHubWebhookHandler) Merge(current, requested any) (any, bool, error) {
	return current, false, nil
}

func (h *GitHubWebhookHandler) Setup(ctx core.WebhookHandlerContext) (any, error) {
	config := common.WebhookConfiguration{}
	err := mapstructure.Decode(ctx.Webhook.GetConfiguration(), &config)
	if err != nil {
		return nil, err
	}
	if config.Type == models.WebhookTypeFactoryConfigurationSync {
		return setupConfigurationSyncWebhook(ctx, config)
	}

	secret, err := ctx.Webhook.GetSecret()
	if err != nil {
		return nil, fmt.Errorf("error getting webhook secret: %v", err)
	}

	// Use EventTypes if set, otherwise fall back to single EventType
	events := config.EventTypes
	if len(events) == 0 && config.EventType != "" {
		events = []string{config.EventType}
	}

	hook := &github.Hook{
		Active: github.Ptr(true),
		Events: events,
		Config: &github.HookConfig{
			URL:         github.Ptr(ctx.Webhook.GetURL()),
			Secret:      github.Ptr(string(secret)),
			ContentType: github.Ptr("json"),
		},
	}

	client, err := common.NewClient(ctx.Integration, ctx.HTTP)
	if err != nil {
		return nil, err
	}

	if len(config.Repositories) == 0 {
		newHook, _, err := client.CreateHook(context.Background(), config.Repository, hook)
		if err != nil {
			return nil, fmt.Errorf("error creating webhook: %v", err)
		}
		return &Webhook{ID: newHook.GetID(), WebhookName: *newHook.Name}, nil
	}

	return setupRepositoryWebhooks(client, config.Repositories, hook)
}

// setupRepositoryWebhooks creates the same hook in each repository. When a
// repository fails, it removes the hooks it already created.
func setupRepositoryWebhooks(client *common.Client, repositories []string, hook *github.Hook) (*Webhook, error) {
	hooks := make([]RepositoryWebhook, 0, len(repositories))
	for _, repository := range repositories {
		newHook, _, err := client.CreateHook(context.Background(), repository, hook)
		if err != nil {
			_ = deleteRepositoryWebhooks(client, hooks)
			return nil, fmt.Errorf("error creating webhook in %s: %v", repository, err)
		}
		hooks = append(hooks, RepositoryWebhook{Repository: repository, ID: newHook.GetID(), Name: newHook.GetName()})
	}

	return &Webhook{ID: hooks[0].ID, WebhookName: hooks[0].Name, Hooks: hooks}, nil
}

func deleteRepositoryWebhooks(client *common.Client, hooks []RepositoryWebhook) error {
	for _, hook := range hooks {
		_, err := client.DeleteHook(context.Background(), hook.Repository, hook.ID)
		if err != nil && !common.IsNotFoundError(err) {
			return fmt.Errorf("error deleting webhook in %s: %v", hook.Repository, err)
		}
	}
	return nil
}

func (h *GitHubWebhookHandler) Cleanup(ctx core.WebhookHandlerContext) error {
	configuration := common.WebhookConfiguration{}
	if err := mapstructure.Decode(ctx.Webhook.GetConfiguration(), &configuration); err != nil {
		return err
	}
	if configuration.Type == models.WebhookTypeFactoryConfigurationSync {
		return cleanupConfigurationSyncWebhook(ctx, configuration)
	}

	client, err := common.NewClient(ctx.Integration, ctx.HTTP)
	if err != nil {
		return err
	}

	webhook := Webhook{}
	err = mapstructure.Decode(ctx.Webhook.GetMetadata(), &webhook)
	if err != nil {
		return err
	}

	if len(webhook.Hooks) > 0 {
		return deleteRepositoryWebhooks(client, webhook.Hooks)
	}

	err = mapstructure.Decode(ctx.Webhook.GetConfiguration(), &configuration)
	if err != nil {
		return err
	}

	_, err = client.DeleteHook(context.Background(), configuration.Repository, webhook.ID)
	if err != nil {
		if common.IsNotFoundError(err) {
			return nil
		}

		return fmt.Errorf("error deleting webhook: %v", err)
	}

	return nil
}

const configurationWebhookTimeout = time.Minute

// Sync hooks retain only their identity for cleanup after the source grant is removed.
func configurationWebhookClient(ctx context.Context, httpContext core.HTTPContext, config common.WebhookConfiguration) (*github.Client, string, error) {
	if config.InstallationID <= 0 || config.RepositoryID <= 0 {
		return nil, "", fmt.Errorf("GitHub sync webhook identity is missing")
	}
	app, ok := common.ResolveHostedApp(ctx)
	if !ok {
		return nil, "", fmt.Errorf("GitHub App is not configured")
	}
	roundTripper, err := common.HTTPRoundTripper(httpContext)
	if err != nil {
		return nil, "", err
	}
	transport, err := ghinstallation.New(roundTripper, app.ID, config.InstallationID, []byte(app.PrivateKey))
	if err != nil {
		return nil, "", err
	}
	transport.InstallationTokenOptions = &github.InstallationTokenOptions{
		RepositoryIDs: []int64{config.RepositoryID},
		Permissions:   &github.InstallationPermissions{Metadata: github.Ptr("read"), RepositoryHooks: github.Ptr("write")},
	}
	client := github.NewClient(&http.Client{Transport: transport, Timeout: configurationWebhookTimeout})
	repository, _, err := client.Repositories.GetByID(ctx, config.RepositoryID)
	if err != nil {
		return nil, "", fmt.Errorf("resolve GitHub sync repository: %w", err)
	}
	if repository.GetID() != config.RepositoryID || repository.GetFullName() == "" {
		return nil, "", fmt.Errorf("GitHub returned a different sync repository")
	}
	return client, repository.GetFullName(), nil
}

func findConfigurationSyncHook(ctx context.Context, client *github.Client, owner, repository, callback string) (*github.Hook, error) {
	opts := &github.ListOptions{PerPage: 100}
	for {
		hooks, response, err := client.Repositories.ListHooks(ctx, owner, repository, opts)
		if err != nil {
			return nil, fmt.Errorf("list GitHub sync webhooks: %w", err)
		}
		for _, hook := range hooks {
			if hook.GetConfig().GetURL() == callback {
				return hook, nil
			}
		}
		if response == nil || response.NextPage == 0 {
			return nil, nil
		}
		opts.Page = response.NextPage
	}
}

func setupConfigurationSyncWebhook(handlerContext core.WebhookHandlerContext, config common.WebhookConfiguration) (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), configurationWebhookTimeout)
	defer cancel()
	client, fullName, err := configurationWebhookClient(ctx, handlerContext.HTTP, config)
	if err != nil {
		return nil, err
	}
	owner, repository, _ := strings.Cut(fullName, "/")
	existing, err := findConfigurationSyncHook(ctx, client, owner, repository, handlerContext.Webhook.GetURL())
	if err != nil {
		return nil, err
	}
	secret, err := handlerContext.Webhook.GetSecret()
	if err != nil {
		return nil, fmt.Errorf("get GitHub sync webhook secret: %w", err)
	}
	hook := &github.Hook{Active: github.Ptr(true), Events: []string{"push"}, Config: &github.HookConfig{
		URL: github.Ptr(handlerContext.Webhook.GetURL()), Secret: github.Ptr(string(secret)), ContentType: github.Ptr("json"),
	}}
	var registered *github.Hook
	if existing != nil {
		registered, _, err = client.Repositories.EditHook(ctx, owner, repository, existing.GetID(), hook)
	} else {
		registered, _, err = client.Repositories.CreateHook(ctx, owner, repository, hook)
	}
	if err != nil {
		return nil, fmt.Errorf("register GitHub sync webhook: %w", err)
	}
	return &Webhook{ID: registered.GetID(), WebhookName: registered.GetName()}, nil
}

func cleanupConfigurationSyncWebhook(handlerContext core.WebhookHandlerContext, config common.WebhookConfiguration) error {
	ctx, cancel := context.WithTimeout(context.Background(), configurationWebhookTimeout)
	defer cancel()
	client, fullName, err := configurationWebhookClient(ctx, handlerContext.HTTP, config)
	if err != nil {
		if common.IsNotFoundError(err) {
			return nil
		}
		return err
	}
	owner, repository, _ := strings.Cut(fullName, "/")
	metadata := Webhook{}
	if err := mapstructure.Decode(handlerContext.Webhook.GetMetadata(), &metadata); err != nil {
		return err
	}
	if metadata.ID == 0 {
		hook, err := findConfigurationSyncHook(ctx, client, owner, repository, handlerContext.Webhook.GetURL())
		if err != nil {
			return err
		}
		if hook == nil {
			return nil
		}
		metadata.ID = hook.GetID()
	}
	_, err = client.Repositories.DeleteHook(ctx, owner, repository, metadata.ID)
	if err != nil && !common.IsNotFoundError(err) {
		return fmt.Errorf("delete GitHub sync webhook: %w", err)
	}
	return nil
}
