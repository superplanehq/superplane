package contexts

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/factories/mergeconfidence"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// EmitPullRequestEvent is the explicit factory PR producer used by webhooks and startup.
func (c *FactoryContext) EmitPullRequestEvent(nodeID, payloadType string, payload any) error {
	node, err := models.FindCanvasNode(c.tx, c.canvas.ID, nodeID)
	if err != nil {
		return err
	}
	return EmitFactoryPullRequestEvent(c.tx, node, payloadType, payload, c.onNewEvents, c.pullRequestAccessCheck(node))
}

func (c *FactoryContext) pullRequestAccessCheck(node *models.CanvasNode) PullRequestAccessCheck {
	if c.registry == nil || c.encryptor == nil || node.AppInstallationID == nil {
		return nil
	}
	return func(repository, author, approver string) string {
		integration, err := models.FindIntegrationInTransaction(c.tx, c.canvas.OrganizationID, *node.AppInstallationID)
		if err != nil || integration.AppName != models.ProviderGitHub || integration.State != models.IntegrationStateReady {
			return "GitHub credentials are unavailable. Check the GitHub connection."
		}
		check := NewPullRequestAccessCheck(c.tx.Statement.Context,
			NewIntegrationContext(c.tx, node, integration, c.encryptor, c.registry, c.onNewEvents), c.registry.HTTPContextInTransaction(c.tx))
		return check(repository, author, approver)
	}
}

// EmitFactoryPullRequestEvent applies producer policy to an already loaded trigger.
func EmitFactoryPullRequestEvent(tx *gorm.DB, node *models.CanvasNode, payloadType string, payload any, onNewEvents func([]models.CanvasEvent), accessCheck ...PullRequestAccessCheck) error {
	event, created, err := CreateFactoryPullRequestEvent(tx, node, payloadType, payload, accessCheck...)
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
func CreateFactoryPullRequestEvent(tx *gorm.DB, node *models.CanvasNode, payloadType string, payload any, accessCheck ...PullRequestAccessCheck) (*models.CanvasEvent, bool, error) {
	var check PullRequestAccessCheck
	if len(accessCheck) > 0 {
		check = accessCheck[0]
	}
	payload, key, suppress, err := customAutomationWebhookPolicy(tx, node, payloadType, payload, check)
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

func admitPullRequestOpened(tx *gorm.DB, node *models.CanvasNode, payloadType string, raw any, template map[string]any, accessCheck PullRequestAccessCheck) (any, string, bool, error) {
	payload, _ := raw.(map[string]any)
	includeDrafts, _ := template["includeDrafts"].(bool)
	// Retain the saved key for existing automations; the filter now checks repository access.
	onlyOrgMembers, _ := template["onlyOrgMembers"].(bool)
	provider := strings.TrimSuffix(payloadType, ".pullRequest")
	action, _ := payload["action"].(string)
	approval := provider == models.ProviderGitHub && onlyOrgMembers && (action == "labeled" || action == "reopened")
	if (provider == models.ProviderGitHub && action != "opened" && !approval) || (provider == models.ProviderBitbucket && action != "created") {
		return nil, "", true, nil
	}
	repo, _ := payload["repository"].(map[string]any)
	repository, _ := repo["full_name"].(string)
	canonical := models.CanonicalContextRepo(repository)
	pr, _ := payload["pull_request"].(map[string]any)
	if approval && pr["state"] != "open" {
		return nil, "", true, nil
	}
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
	if repositories, restricted := template["repositories"]; restricted && !matchesPROpenedRepository(repositories, canonical) {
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
	if onlyOrgMembers {
		reason := pullRequestAccessSkipReason(provider, repository, payload, pr, accessCheck)
		if reason != "" {
			warning := fmt.Sprintf("Skipped %s PR #%d. %s", repository, number, reason)
			logging.WithCanvasWorkspace(logging.ForNode(*node), canvas).
				WithFields(logging.RequestLogFields(tx.Statement.Context)).Warn(warning)
			return nil, "", true, NewNodeMetadataContext(tx, node).SetPROpenedMembershipWarning(warning)
		}
	}
	if onlyOrgMembers || node.Metadata.Data()[models.PROpenedMembershipWarningKey] != nil {
		if err := NewNodeMetadataContext(tx, node).SetPROpenedMembershipWarning(""); err != nil {
			return nil, "", true, err
		}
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

func matchesPROpenedRepository(repositories any, canonical string) bool {
	switch values := repositories.(type) {
	case []string:
		return slices.ContainsFunc(values, func(name string) bool { return models.CanonicalContextRepo(name) == canonical })
	case []any:
		return slices.ContainsFunc(values, func(value any) bool {
			name, ok := value.(string)
			return ok && models.CanonicalContextRepo(name) == canonical
		})
	default:
		return false
	}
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

func pullRequestAccessSkipReason(provider, repository string, payload, pr map[string]any, check PullRequestAccessCheck) string {
	if provider != models.ProviderGitHub {
		return "Only GitHub repositories support this filter. Turn off the filter or connect GitHub."
	}
	base, _ := pr["base"].(map[string]any)
	baseRepo, _ := base["repo"].(map[string]any)
	baseName, _ := baseRepo["full_name"].(string)
	if baseName != "" && !strings.EqualFold(repository, baseName) {
		return "The webhook's repository does not match the PR base repository. Check the GitHub connection."
	}
	if check == nil {
		return "GitHub credentials are unavailable. Check the GitHub connection."
	}
	user, _ := pr["user"].(map[string]any)
	author, _ := user["login"].(string)
	approver := ""
	if payload["action"] == "labeled" || payload["action"] == "reopened" {
		sender, _ := payload["sender"].(map[string]any)
		approver, _ = sender["login"].(string)
	}
	return check(repository, author, approver)
}
