package dockerhub

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const (
	copyWebhookURLHook     = "copyWebhookUrl"
	webhookTokenQueryParam = "token"
	maxWebhookURLLength    = 255
)

type OnImagePush struct{}

type OnImagePushConfiguration struct {
	Repository string                    `json:"repository" mapstructure:"repository"`
	Tags       []configuration.Predicate `json:"tags" mapstructure:"tags"`
}

type OnImagePushMetadata struct {
	Repository *RepositoryMetadata `json:"repository" mapstructure:"repository"`
	WebhookURL string              `json:"webhookUrl" mapstructure:"webhookUrl"`
}

type RepositoryMetadata struct {
	Namespace string `json:"namespace" mapstructure:"namespace"`
	Name      string `json:"name" mapstructure:"name"`
}

type ImagePushPayload struct {
	PushData   ImagePushData       `json:"push_data"`
	Repository ImagePushRepository `json:"repository"`
}

type ImagePushData struct {
	Tag      string `json:"tag"`
	PushedAt int64  `json:"pushed_at"`
	Pusher   string `json:"pusher"`
}

type ImagePushRepository struct {
	RepoName   string `json:"repo_name"`
	Name       string `json:"name"`
	Namespace  string `json:"namespace"`
	RepoURL    string `json:"repo_url"`
	IsPrivate  bool   `json:"is_private"`
	Status     string `json:"status"`
	StarCount  int    `json:"star_count"`
	PullCount  int    `json:"pull_count"`
	Owner      string `json:"owner"`
	Repository string `json:"repository"`
}

func (p *OnImagePush) Name() string {
	return "dockerhub.onImagePush"
}

func (p *OnImagePush) Label() string {
	return "On Image Push"
}

func (p *OnImagePush) Description() string {
	return "Listen to DockerHub image push events"
}

func (p *OnImagePush) Documentation() string {
	return `The On Image Push trigger starts a workflow execution when an image tag is pushed to DockerHub.

## Use Cases

- **Build pipelines**: Trigger builds and deployments on container pushes
- **Release workflows**: Promote artifacts when a new tag is published
- **Security automation**: Kick off scans or alerts for newly pushed images

## Configuration

- **Repository**: DockerHub repository name, in the format of ` + "`namespace/name`" + `
- **Tags**: Optional filters for image tags (for example: ` + "`latest`" + ` or ` + "`^v[0-9]+`" + `)

## Set up the webhook

1. Publish the canvas. Open **Docker Hub webhook setup** on the trigger.
2. As a canvas maintainer, select **Copy authenticated webhook URL**.
3. As a Docker Hub repository administrator, open **Webhooks** in the selected repository.
4. Create a webhook with the full copied URL, including the query. Docker Hub limits the destination to 255 characters.

Keep the URL private. It contains the delivery credential.

## Update an existing webhook

After the upgrade, delivery stops until you update the destination in Docker Hub. Copy the authenticated URL from the same trigger. If Docker Hub does not let you edit the destination, replace the subscription. You do not need to recreate the SuperPlane trigger.

## Verify ingress before upgrading

Deployment owners must omit URL queries from all logs for the ` + "`/api/v1/webhooks/`" + ` route. Check every ingress, proxy, and load balancer. If an ingress cannot omit queries, disable access logging for the callback route. For GCE ingress, configure a separate backend with logging disabled, or disable request logging on the API backend.

Before the production upgrade, use a test deployment with the intended ingress settings and an authorized disposable Docker Hub repository. Push a test tag. Confirm that SuperPlane receives the event and that the credential does not appear in ingress logs. Then coordinate the subscription update with repository administrators.`
}

func (p *OnImagePush) Icon() string {
	return "docker"
}

func (p *OnImagePush) Color() string {
	return "gray"
}

func (p *OnImagePush) ExampleData() map[string]any {
	return onImagePushExampleData()
}

func (p *OnImagePush) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:     "repository",
			Label:    "Repository",
			Type:     configuration.FieldTypeIntegrationResource,
			Required: true,
			TypeOptions: &configuration.TypeOptions{
				Resource: &configuration.ResourceTypeOptions{
					Type:           "dockerhub.repository",
					UseNameAsValue: true,
					Parameters: []configuration.ParameterRef{
						{
							Name: "namespace",
							ValueFrom: &configuration.ParameterValueFrom{
								Field: "namespace",
							},
						},
					},
				},
			},
		},
		{
			Name:     "tags",
			Label:    "Tags",
			Type:     configuration.FieldTypeAnyPredicateList,
			Required: false,
			TypeOptions: &configuration.TypeOptions{
				AnyPredicateList: &configuration.AnyPredicateListTypeOptions{
					Operators: configuration.AllPredicateOperators,
				},
			},
		},
	}
}

func (p *OnImagePush) Setup(ctx core.TriggerContext) error {
	metadata := OnImagePushMetadata{}
	if err := mapstructure.Decode(ctx.Metadata.Get(), &metadata); err != nil {
		return fmt.Errorf("failed to decode metadata: %w", err)
	}

	config := OnImagePushConfiguration{}
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	repository := strings.TrimSpace(config.Repository)
	if repository == "" {
		return fmt.Errorf("repository is required")
	}

	parts := strings.Split(repository, "/")
	if len(parts) != 2 {
		return fmt.Errorf("repository must be in the format of namespace/name")
	}

	namespace := parts[0]
	repositoryName := parts[1]

	if metadata.Repository != nil &&
		metadata.Repository.Name == repositoryName &&
		metadata.Repository.Namespace == namespace &&
		metadata.WebhookURL != "" {
		return nil
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return fmt.Errorf("failed to create client: %w", err)
	}

	repoInfo, err := client.GetRepository(namespace, repositoryName)
	if err != nil {
		return fmt.Errorf("failed to validate repository %s in namespace %s: %w", repositoryName, namespace, err)
	}

	webhookURL := metadata.WebhookURL
	if webhookURL == "" {
		webhookURL, err = ctx.Webhook.Setup()
		if err != nil {
			return fmt.Errorf("failed to setup webhook: %w", err)
		}
	}

	return ctx.Metadata.Set(OnImagePushMetadata{
		WebhookURL: webhookURL,
		Repository: &RepositoryMetadata{
			Namespace: repoInfo.Namespace,
			Name:      repoInfo.Name,
		},
	})
}

func (p *OnImagePush) Hooks() []core.Hook {
	return []core.Hook{{Name: copyWebhookURLHook, Type: core.HookTypeUser}}
}

func (p *OnImagePush) HandleHook(ctx core.TriggerHookContext) (map[string]any, error) {
	if ctx.Name != copyWebhookURLHook {
		return nil, fmt.Errorf("unsupported Docker Hub trigger action")
	}

	// Read the secret first so copying can only reuse an existing webhook.
	secret, err := ctx.Webhook.GetSecret()
	if err != nil || len(secret) == 0 {
		return nil, fmt.Errorf("Docker Hub webhook credential is unavailable")
	}
	callback, err := ctx.Webhook.Setup()
	if err != nil {
		return nil, fmt.Errorf("Docker Hub webhook URL is unavailable")
	}
	destination, err := url.Parse(callback)
	if err != nil || destination.Scheme != "https" || destination.Hostname() == "" ||
		destination.User != nil || destination.Fragment != "" || destination.RawQuery != "" {
		return nil, fmt.Errorf("Docker Hub requires a valid HTTPS webhook URL")
	}
	destination.RawQuery = url.Values{webhookTokenQueryParam: {string(secret)}}.Encode()
	webhookURL := destination.String()
	if len(webhookURL) > maxWebhookURLLength {
		return nil, fmt.Errorf("Docker Hub webhook URL exceeds 255 characters")
	}
	return map[string]any{"webhookUrl": webhookURL}, nil
}

func (p *OnImagePush) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	tokens := ctx.Query[webhookTokenQueryParam]
	if ctx.MalformedQuery || len(tokens) != 1 || tokens[0] == "" {
		return http.StatusUnauthorized, nil, fmt.Errorf("invalid webhook credential")
	}
	secret, err := ctx.Webhook.GetSecret()
	if err != nil || len(secret) == 0 {
		return http.StatusInternalServerError, nil, fmt.Errorf("webhook credential is unavailable")
	}
	if subtle.ConstantTimeCompare([]byte(tokens[0]), secret) != 1 {
		return http.StatusUnauthorized, nil, fmt.Errorf("invalid webhook credential")
	}

	config := OnImagePushConfiguration{}
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return http.StatusInternalServerError, nil, fmt.Errorf("failed to decode configuration: %w", err)
	}

	metadata := OnImagePushMetadata{}
	if err := mapstructure.Decode(ctx.Metadata.Get(), &metadata); err != nil {
		return http.StatusInternalServerError, nil, fmt.Errorf("failed to decode metadata: %w", err)
	}

	payload := ImagePushPayload{}
	if err := json.Unmarshal(ctx.Body, &payload); err != nil {
		return http.StatusBadRequest, nil, fmt.Errorf("error parsing request body")
	}

	if metadata.Repository == nil {
		return http.StatusOK, nil, nil
	}

	if metadata.Repository.Namespace != payload.Repository.Namespace {
		ctx.Logger.Info("Ignoring event for non-matching namespace")
		return http.StatusOK, nil, nil
	}

	if metadata.Repository.Name != payload.Repository.Name {
		ctx.Logger.Info("Ignoring event for non-matching repository")
		return http.StatusOK, nil, nil
	}

	if len(config.Tags) > 0 {
		tag := strings.TrimSpace(payload.PushData.Tag)
		if tag == "" {
			return http.StatusOK, nil, nil
		}

		if !configuration.MatchesAnyPredicate(config.Tags, tag) {
			ctx.Logger.Info("Ignoring event with non-matching tag")
			return http.StatusOK, nil, nil
		}
	}

	if err := ctx.Events.Emit("dockerhub.image.push", payload); err != nil {
		return http.StatusInternalServerError, nil, fmt.Errorf("error emitting event: %w", err)
	}

	return http.StatusOK, nil, nil
}

func (p *OnImagePush) Cleanup(ctx core.TriggerContext) error {
	return nil
}
