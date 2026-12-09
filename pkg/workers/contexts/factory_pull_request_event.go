package contexts

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/superplanehq/superplane/pkg/factories/mergeconfidence"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// EmitPullRequestEvent is the explicit factory PR producer used by webhooks and startup.
func (c *FactoryContext) EmitPullRequestEvent(nodeID, payloadType string, payload any) error {
	node, err := models.FindCanvasNode(c.tx, c.canvas.ID, nodeID)
	if err != nil {
		return err
	}
	return EmitFactoryPullRequestEvent(c.tx, node, payloadType, payload, c.onNewEvents)
}

// EmitFactoryPullRequestEvent applies producer policy to an already loaded trigger.
func EmitFactoryPullRequestEvent(tx *gorm.DB, node *models.CanvasNode, payloadType string, payload any, onNewEvents func([]models.CanvasEvent)) error {
	event, created, err := CreateFactoryPullRequestEvent(tx, node, payloadType, payload)
	if err != nil {
		return err
	}
	if created && onNewEvents != nil {
		onNewEvents([]models.CanvasEvent{*event})
	}
	return nil
}

// CreateFactoryPullRequestEvent returns the new or reused event under producer policy.
// The caller publishes newly created events after its transaction commits.
func CreateFactoryPullRequestEvent(tx *gorm.DB, node *models.CanvasNode, payloadType string, payload any) (*models.CanvasEvent, bool, error) {
	payload, key, suppress, err := customAutomationWebhookPolicy(tx, node, payloadType, payload)
	if err != nil || suppress {
		return nil, false, err
	}
	events := NewEventContext(tx, node, nil, nil)
	event, err := events.buildEvent(payloadType, payload)
	if err != nil {
		return nil, false, err
	}
	handled, created, err := mergeconfidence.CreateWebhookEvent(tx, node, event, payloadType, payload)
	if !handled {
		switch {
		case key != "":
			created, err = node.CreateDeduplicatedRootEvent(tx, event, key)
		case (payloadType == "github.pullRequest" || payloadType == "bitbucket.pullRequest") && node.Type == models.NodeTypeTrigger && node.ComponentName() == strings.TrimSuffix(payloadType, ".pullRequest")+".onPullRequest":
			created, err = node.CreatePullRequestChecksEvent(tx, event)
		default:
			created, err = true, tx.Create(event).Error
		}
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return event, created, nil
}

func admitPullRequestOpened(tx *gorm.DB, node *models.CanvasNode, payloadType string, raw any, includeDrafts bool) (any, string, bool, error) {
	payload, _ := raw.(map[string]any)
	provider := strings.TrimSuffix(payloadType, ".pullRequest")
	action, _ := payload["action"].(string)
	if (provider == models.ProviderGitHub && action != "opened") || (provider == models.ProviderBitbucket && action != "created") {
		return nil, "", true, nil
	}
	repo, _ := payload["repository"].(map[string]any)
	repository, _ := repo["full_name"].(string)
	canonical := models.CanonicalContextRepo(repository)
	pr, _ := payload["pull_request"].(map[string]any)
	draft, _ := pr["draft"].(bool)
	description, _ := pr["body"].(string)
	if provider == models.ProviderBitbucket {
		native, _ := payload["pullrequest"].(map[string]any)
		draft, _ = native["draft"].(bool)
		description, _ = native["description"].(string)
	}
	if canonical == "" || (draft && !includeDrafts) {
		return nil, "", true, nil
	}
	encoded, err := json.Marshal(pr["number"])
	if err != nil {
		return nil, "", true, nil
	}
	var number int64
	url, _ := pr["html_url"].(string)
	if json.Unmarshal(encoded, &number) != nil || number <= 0 || url == "" {
		return nil, "", true, nil
	}
	canvas, err := models.FindUnscopedCanvasInTransaction(tx, node.WorkflowID)
	if err != nil || canvas.FactoryID == nil || canvas.ColumnKey == nil || !models.ValidCanvasColumnKey(*canvas.ColumnKey) {
		return nil, "", true, err
	}
	allowed, err := workspacePullRequestAllowed(tx, canvas, node, provider, repository)
	if !allowed || err != nil {
		return nil, "", true, err
	}
	title, _ := pr["title"].(string)
	context := maps.Clone(payload)
	delete(context, "workOrder")
	delete(context, "work_order")
	delete(context, "pullRequest")
	context["pr"] = map[string]any{
		"provider": provider, "repository": repository, "number": number,
		"url": url, "title": title, "description": description,
	}
	return context, fmt.Sprintf("%s%s|%s|%d", models.FactoryPROpenedEventKeyPrefix, provider, canonical, number), false, nil
}

func workspacePullRequestAllowed(tx *gorm.DB, canvas *models.Canvas, node *models.CanvasNode, provider, repository string) (bool, error) {
	factory, err := models.FindFactory(tx, canvas.OrganizationID, *canvas.FactoryID)
	if err != nil {
		return false, err
	}
	config := factory.OnboardingConfigValue()
	if config.EffectiveVCSProvider() != provider || node.ComponentName() != provider+".onPullRequest" ||
		node.AppInstallationID == nil || node.AppInstallationID.String() != strings.TrimSpace(config.VCSIntegrationID) {
		return false, nil
	}
	return factory.IsWorkspaceRepository(tx, repository)
}
