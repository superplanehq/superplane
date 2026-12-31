package pulls

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

const (
	prCommentScopeAll     = "all"
	prCommentScopeReplies = "replies"
	superPlaneGitHubLogin = "superplaneagent"
)

type prCommentTriggerConfiguration struct {
	FixSuperPlaneReviews     bool     `json:"fixSuperPlaneReviews" mapstructure:"fixSuperPlaneReviews"`
	Repository               string   `json:"repository" mapstructure:"repository"`
	ContentFilter            string   `json:"contentFilter" mapstructure:"contentFilter"`
	IgnoreBots               bool     `json:"ignoreBots" mapstructure:"ignoreBots"`
	AddressAllBots           bool     `json:"addressAllBots" mapstructure:"addressAllBots"`
	AllowedBots              []string `json:"allowedBots" mapstructure:"allowedBots"`
	IncludeReviewSubmissions *bool    `json:"includeReviewSubmissions" mapstructure:"includeReviewSubmissions"`
	CommentScope             string   `json:"commentScope" mapstructure:"commentScope"`
}

func (c prCommentTriggerConfiguration) includeReviewSubmissions() bool {
	if c.IncludeReviewSubmissions == nil {
		return true
	}

	return *c.IncludeReviewSubmissions
}

func (c prCommentTriggerConfiguration) commentScope() string {
	if c.CommentScope == "" {
		return prCommentScopeAll
	}

	return c.CommentScope
}

func prCommentConfigurationFields() []configuration.Field {
	return append(
		prCommentBaseConfigurationFields(),
		ignoreBotsConfigurationField(),
		allowedBotsConfigurationField(),
	)
}

func prReviewCommentConfigurationFields() []configuration.Field {
	return append(prCommentBaseConfigurationFields(),
		configuration.Field{
			Name:        "includeReviewSubmissions",
			Label:       "Include Review Submissions",
			Type:        configuration.FieldTypeBool,
			Required:    false,
			Default:     true,
			Description: "Also start a run when a pull request review is submitted. Turn this off when a dedicated review trigger handles submissions.",
		},
		configuration.Field{
			Name:        "commentScope",
			Label:       "Comment Scope",
			Type:        configuration.FieldTypeSelect,
			Required:    false,
			Default:     prCommentScopeAll,
			Description: "All comments include top-level review comments. Replies include only comments that reply to an existing thread.",
			TypeOptions: &configuration.TypeOptions{
				Select: &configuration.SelectTypeOptions{
					Options: []configuration.FieldOption{
						{Label: "All comments", Value: prCommentScopeAll},
						{Label: "Replies only", Value: prCommentScopeReplies},
					},
				},
			},
		},
		ignoreBotsConfigurationField(),
		allowedBotsConfigurationField(),
	)
}

func prCommentBaseConfigurationFields() []configuration.Field {
	return []configuration.Field{
		{
			Name:     "repository",
			Label:    "Repository",
			Type:     configuration.FieldTypeIntegrationResource,
			Required: true,
			TypeOptions: &configuration.TypeOptions{
				Resource: &configuration.ResourceTypeOptions{
					Type:           "repository",
					UseNameAsValue: true,
				},
			},
		},
		{
			Name:        "contentFilter",
			Label:       "Content Filter",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Placeholder: "e.g., /solve or @superplaneagent",
			Description: "Optional filter on comment content. Mentions that start with @ match as an exact GitHub username. Other values are regular expressions.",
		},
	}
}

func ignoreBotsConfigurationField() configuration.Field {
	return configuration.Field{
		Name:        "ignoreBots",
		Label:       "Ignore Bots",
		Type:        configuration.FieldTypeBool,
		Required:    false,
		Default:     false,
		Description: "Skip comments and reviews written by GitHub Apps and bots.",
	}
}

func allowedBotsConfigurationField() configuration.Field {
	return configuration.Field{
		Name:        "allowedBots",
		Label:       "Allowed Bots",
		Type:        configuration.FieldTypeList,
		Required:    false,
		Description: "React to comments from these GitHub Apps or bots even when the comment does not match the content filter. Enter the bot login, for example coderabbitai.",
		TypeOptions: &configuration.TypeOptions{
			List: &configuration.ListTypeOptions{
				ItemLabel: "Bot username",
				ItemDefinition: &configuration.ListItemDefinition{
					Type: configuration.FieldTypeString,
				},
			},
		},
	}
}

func decodePRCommentConfiguration(configuration any) (prCommentTriggerConfiguration, error) {
	config := prCommentTriggerConfiguration{}
	if err := mapstructure.Decode(configuration, &config); err != nil {
		return prCommentTriggerConfiguration{}, fmt.Errorf("failed to decode configuration: %w", err)
	}

	return config, nil
}

func setupPRCommentTrigger(ctx core.TriggerContext, webhookConfig common.WebhookConfiguration) error {
	err := common.EnsureRepoInMetadata(
		ctx.Metadata,
		ctx.Integration,
		ctx.HTTP,
		ctx.Configuration,
	)
	if err != nil {
		return err
	}

	config, err := decodePRCommentConfiguration(ctx.Configuration)
	if err != nil {
		return err
	}

	webhookConfig.Repository = config.Repository
	return common.RequestWorkspaceWebhook(ctx, webhookConfig)
}

func extractGitHubEventType(headers http.Header) (string, error) {
	eventType := headers.Get("X-GitHub-Event")
	if eventType == "" {
		return "", fmt.Errorf("missing X-GitHub-Event header")
	}

	return eventType, nil
}

func verifyAndParseWebhookData(ctx core.WebhookRequestContext) (map[string]any, int, error) {
	code, err := common.VerifySignature(ctx)
	if err != nil {
		return nil, code, err
	}

	data := map[string]any{}
	if err := json.Unmarshal(ctx.Body, &data); err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("error parsing request body: %v", err)
	}

	return data, http.StatusOK, nil
}

func isPRIssueComment(data map[string]any) bool {
	issue, ok := data["issue"].(map[string]any)
	if !ok {
		return false
	}

	_, hasPR := issue["pull_request"]
	return hasPR
}

func isExpectedPRCommentAction(eventType string, data map[string]any) bool {
	action, ok := data["action"].(string)
	if !ok {
		return false
	}

	if eventType == "pull_request_review" {
		return action == "submitted"
	}

	return action == "created" || action == "edited"
}

func applyPRCommentContentFilter(filter, eventType string, data map[string]any) (bool, int, error) {
	if filter == "" {
		return true, http.StatusOK, nil
	}

	body, err := extractPRCommentBody(eventType, data)
	if err != nil {
		return false, http.StatusBadRequest, err
	}

	return applyContentFilter(filter, body)
}

func applyContentFilter(filter string, bodies ...string) (bool, int, error) {
	if filter == "" {
		return true, http.StatusOK, nil
	}

	for _, body := range bodies {
		matched, err := contentFilterMatches(filter, body)
		if err != nil {
			return false, http.StatusBadRequest, err
		}
		if matched {
			return true, http.StatusOK, nil
		}
	}

	return false, http.StatusOK, nil
}

func contentFilterMatches(filter, body string) (bool, error) {
	filter = strings.TrimSpace(filter)
	if strings.HasPrefix(filter, "@") {
		return mentionMatches(filter, body), nil
	}

	matched, err := regexp.MatchString(filter, body)
	if err != nil {
		return false, fmt.Errorf("invalid regex pattern: %w", err)
	}

	return matched, nil
}

func mentionMatches(mention, body string) bool {
	mention = strings.TrimPrefix(mention, "@")
	if mention == "" {
		return false
	}
	// Keep the same mention boundaries as the feedback reply publisher.
	pattern := `(?i)(^|[^a-z0-9_@-])@` + regexp.QuoteMeta(mention) + `([^a-z0-9_/-]|$)`
	return regexp.MustCompile(pattern).MatchString(body)
}

func isBotAuthor(eventType string, data map[string]any) bool {
	user := authorUser(eventType, data)
	if user == nil {
		return false
	}

	userType, _ := user["type"].(string)
	return strings.EqualFold(userType, "Bot")
}

func isSuperPlaneGitHubAuthor(eventType string, data map[string]any, appLogins []string) bool {
	if !isBotAuthor(eventType, data) {
		return false
	}
	login := normalizeBotName(authorLogin(eventType, data))
	if login == "" {
		return false
	}
	if login == superPlaneGitHubLogin {
		return true
	}
	return slices.ContainsFunc(appLogins, func(candidate string) bool {
		normalized := normalizeBotName(candidate)
		return normalized != "" && normalized == login
	})
}

// connectedGitHubAppLogins is the GitHub App that posts SuperPlane comments.
// A custom app uses its own bot login, not superplaneagent[bot].
func connectedGitHubAppLogins(integration core.IntegrationContext, data map[string]any) []string {
	logins := make([]string, 0, 3)
	if slug := installationAppSlug(data); slug != "" {
		logins = append(logins, slug)
	}
	if integration == nil {
		return logins
	}
	metadata := common.Metadata{}
	if err := mapstructure.Decode(integration.GetMetadata(), &metadata); err == nil {
		if slug := strings.TrimSpace(metadata.GitHubApp.Slug); slug != "" {
			logins = append(logins, slug)
		}
		if metadata.HostedApp {
			if app, ok := common.ResolveHostedApp(context.Background()); ok {
				logins = append(logins, app.Slug)
			}
		}
	}
	properties := integration.Properties()
	if properties == nil {
		return logins
	}
	slug, err := properties.GetString(common.PropertyAppSlug)
	if err != nil {
		return logins
	}
	if slug = strings.TrimSpace(slug); slug != "" {
		logins = append(logins, slug)
	}
	return logins
}

func installationAppSlug(data map[string]any) string {
	installation, ok := data["installation"].(map[string]any)
	if !ok {
		return ""
	}
	slug, _ := installation["app_slug"].(string)
	return strings.TrimSpace(slug)
}

// prCommentAuthorDecision reports whether the author is excluded, and whether
// a remaining author bypasses the mention filter.
func prCommentAuthorDecision(config prCommentTriggerConfiguration, eventType string, data map[string]any, appLogins []string) (ignore bool, bypassFilter bool) {
	if isSuperPlaneGitHubAuthor(eventType, data, appLogins) {
		return true, false
	}
	if config.AddressAllBots && isBotAuthor(eventType, data) {
		return false, true
	}
	allowed := isAllowedBot(eventType, data, config.AllowedBots)
	if config.IgnoreBots && isBotAuthor(eventType, data) && !allowed {
		return true, false
	}
	return false, allowed
}

var prFeedbackRepositoryName = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)?$`)

// Trusted bots need a repository and author identity but skip the permission lookup.
func prFeedbackAuthorAuthorized(ctx core.WebhookRequestContext, configuredRepository, eventType string, data map[string]any, trustedBot bool) (bool, error) {
	repository := strings.TrimSpace(common.EventRepository(data, configuredRepository))
	login := authorLogin(eventType, data)
	if !prFeedbackRepositoryName.MatchString(repository) || login == "" {
		return false, nil
	}
	if trustedBot {
		return true, nil
	}
	if ctx.Integration == nil || ctx.HTTP == nil {
		return false, nil
	}

	client, err := common.NewClient(ctx.Integration, ctx.HTTP)
	if err != nil {
		return false, fmt.Errorf("create GitHub client for PR feedback permission lookup: %w", err)
	}
	permission, _, err := client.GetRepositoryPermissionLevel(context.Background(), repository, login)
	if err != nil {
		return false, fmt.Errorf("look up PR feedback author permission: %w", err)
	}
	return common.RepositoryPermissionAllowsTriage(permission), nil
}

func authorLogin(eventType string, data map[string]any) string {
	user := authorUser(eventType, data)
	login, _ := user["login"].(string)
	return strings.TrimSpace(login)
}

func isAllowedBot(eventType string, data map[string]any, allowed []string) bool {
	if len(allowed) == 0 {
		return false
	}

	if !isBotAuthor(eventType, data) {
		return false
	}

	login := normalizeBotName(authorLogin(eventType, data))
	if login == "" {
		return false
	}

	return slices.ContainsFunc(allowed, func(candidate string) bool {
		return normalizeBotName(candidate) == login
	})
}

func normalizeBotName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	name = strings.TrimPrefix(name, "@")
	name = strings.TrimSuffix(name, "[bot]")
	return name
}

func authorUser(eventType string, data map[string]any) map[string]any {
	field := "comment"
	if eventType == "pull_request_review" {
		field = "review"
	}
	feedback, _ := data[field].(map[string]any)
	user, _ := feedback["user"].(map[string]any)
	return user
}

func int64FromJSON(value any) (int64, bool) {
	switch typed := value.(type) {
	case float64:
		return int64(typed), true
	case int:
		return int64(typed), true
	case int64:
		return typed, true
	case json.Number:
		parsed, err := typed.Int64()
		return parsed, err == nil
	case string:
		parsed, err := strconv.ParseInt(typed, 10, 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func isReviewReply(data map[string]any) bool {
	comment, ok := data["comment"].(map[string]any)
	if !ok {
		return false
	}

	replyTo, exists := comment["in_reply_to_id"]
	if !exists || replyTo == nil {
		return false
	}

	switch value := replyTo.(type) {
	case float64:
		return value != 0
	case int:
		return value != 0
	case int64:
		return value != 0
	case json.Number:
		parsed, err := value.Int64()
		return err == nil && parsed != 0
	case string:
		return value != "" && value != "0"
	default:
		return true
	}
}

func extractPRCommentBody(eventType string, data map[string]any) (string, error) {
	if eventType == "pull_request_review" {
		review, ok := data["review"].(map[string]any)
		if !ok {
			return "", fmt.Errorf("invalid review structure")
		}

		// Review body can be empty (for example, an approval without text).
		body, _ := review["body"].(string)
		return body, nil
	}

	comment, ok := data["comment"].(map[string]any)
	if !ok {
		return "", fmt.Errorf("invalid comment structure")
	}

	body, ok := comment["body"].(string)
	if !ok {
		return "", fmt.Errorf("invalid comment body")
	}

	return body, nil
}
