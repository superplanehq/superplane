package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v84/github"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/actions"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/admin"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/checks"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/contents"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/dependabot"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/deployments"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/issues"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/metadata"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/pulls"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/statuses"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"gorm.io/gorm"
)

const (
	GitHubAppPEM           = "pem"
	GitHubAppClientSecret  = "clientSecret"
	GitHubAppWebhookSecret = "webhookSecret"

	appBootstrapDescription = `
To complete the GitHub app setup:

1. Click **Open GitHub** to open the prefilled app manifest.
2. **Create GitHub App**: Give the new app a name, and click the "Create" button.
3. **Install GitHub App**: Install the new GitHub app in the user/organization.
`

	appInstallationDescription = `
To complete the GitHub app setup:
1. **Install GitHub App**: Install the new GitHub app in the user/organization.
`
)

func init() {
	registry.RegisterIntegrationWithOptions("github", &GitHub{}, registry.IntegrationRegistrationOptions{
		WebhookHandler: &GitHubWebhookHandler{},
		SetupProvider:  &SetupProvider{},
	})
}

type GitHub struct {
}

type Configuration struct {
	Organization    string `mapstructure:"organization" json:"organization"`
	PrivateApp      bool   `mapstructure:"privateApp" json:"privateApp"`
	SetupReturnPath string `mapstructure:"setupReturnPath" json:"setupReturnPath"`
	Host            string `mapstructure:"host" json:"host"`
}

func (g *GitHub) Name() string {
	return "github"
}

func (g *GitHub) Label() string {
	return "GitHub"
}

func (g *GitHub) Icon() string {
	return "github"
}

func (g *GitHub) Description() string {
	return "Manage and react to changes in your GitHub repositories"
}

func (g *GitHub) Instructions() string {
	return ""
}

func (g *GitHub) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "organization",
			Label:       "Organization",
			Type:        configuration.FieldTypeString,
			Description: "Organization to install the app into. If not specified, the app will be installed into the user's account.",
		},
		{
			Name:        common.ConfigHost,
			Label:       "GitHub host",
			Type:        configuration.FieldTypeString,
			Description: "GitHub hostname. Empty means public GitHub.",
			VisibilityConditions: []configuration.VisibilityCondition{
				// Sentinel field name. The generic form has no "never" value, so this stays hidden.
				{Field: "never", Values: []string{"shown"}},
			},
		},
	}
}

func (g *GitHub) Actions() []core.Action {
	return []core.Action{
		&admin.GetWorkflowUsage{},
		&checks.ListCheckRunsForRef{},
		&checks.WaitForPullRequestChecks{},
		&actions.RunWorkflow{},
		&contents.CreateRelease{},
		&contents.GetRelease{},
		&contents.UpdateRelease{},
		&contents.DeleteRelease{},
		&issues.AddIssueAssignee{},
		&issues.AddIssueLabel{},
		&issues.CreateIssue{},
		&issues.CreateIssueComment{},
		&issues.UpdateIssueComment{},
		&issues.GetIssue{},
		&issues.RemoveIssueLabel{},
		&issues.RemoveIssueAssignee{},
		&issues.UpdateIssue{},
		&metadata.GetRepositoryPermission{},
		&pulls.CreateReview{},
		&pulls.CreatePullRequest{},
		&pulls.MergePullRequest{},
		&pulls.MarkPullRequestReadyForReview{},
		&pulls.AddPullRequestReviewers{},
		&pulls.ListPullRequestReviewCandidates{},
		&pulls.EnsurePullRequestReviewers{},
		&pulls.SetPullRequestReviewCheck{},
		&pulls.SetPullRequestCheck{},
		&pulls.SetPullRequestCheckRun{},
		&pulls.UpdatePullRequest{},
		&pulls.UpdatePullRequestBodySection{},
		&pulls.PublishPullRequestComment{},
		&pulls.FindPullRequest{},
		&pulls.AddReaction{},
		&statuses.GetCombinedCommitStatus{},
		&statuses.PublishCommitStatus{},
		&deployments.CreateDeployment{},
		&deployments.CreateDeploymentStatus{},
	}
}

func (g *GitHub) Triggers() []core.Trigger {
	return []core.Trigger{
		&actions.OnWorkflowRun{},
		&contents.OnPush{},
		&contents.OnRelease{},
		&contents.OnTagCreated{},
		&contents.OnBranchCreated{},
		&issues.OnIssue{},
		&issues.OnIssueComment{},
		&dependabot.OnAlert{},
		&pulls.OnPullRequest{},
		&pulls.OnPRComment{},
		&pulls.OnPRReview{},
		&pulls.OnPRReviewComment{},
		&checks.OnCheckRun{},
		&statuses.OnCommitStatus{},
	}
}

func (g *GitHub) Cleanup(ctx core.IntegrationCleanupContext) error {
	return nil
}

func (g *GitHub) Sync(ctx core.SyncContext) error {
	config := Configuration{}
	err := mapstructure.Decode(ctx.Configuration, &config)
	if err != nil {
		return fmt.Errorf("Failed to decode configuration: %v", err)
	}

	metadata := common.Metadata{}
	err = mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata)
	if err != nil {
		return fmt.Errorf("Failed to decode metadata: %v", err)
	}

	if metadata.HostedApp {
		if !common.HostFromIntegration(ctx.Integration).IsDotCom() {
			return fmt.Errorf("GitHub Enterprise cannot use SuperPlane's public GitHub App")
		}
		if _, err := models.FindVCSProviderIntegrationBinding(database.Conn(), ctx.Integration.ID()); err != nil {
			return fmt.Errorf("failed to resolve hosted GitHub App binding: %w", err)
		}
		return nil
	}

	host, err := common.ParseHost(config.Host)
	if err != nil {
		return err
	}
	if !host.IsDotCom() {
		return fmt.Errorf("GitHub Enterprise uses the setup wizard")
	}

	//
	// Keep the existing App and its installation link when settings change.
	//
	if metadata.InstallationID != "" || metadata.GitHubApp.ID != 0 {
		return nil
	}

	if UseHostedApp(ctx.OrganizationID) && !config.PrivateApp {
		return fmt.Errorf("select a repository from the global GitHub App catalog")
	}

	state, err := crypto.Base64String(32)
	if err != nil {
		return fmt.Errorf("Failed to generate GitHub App state: %v", err)
	}

	ctx.Integration.NewBrowserAction(core.BrowserAction{
		Description: appBootstrapDescription,
		URL:         g.browserActionURL(config.Organization),
		Method:      "POST",
		FormFields: map[string]string{
			"manifest": g.appManifest(ctx),
			"state":    state,
		},
	})

	ctx.Integration.SetMetadata(common.Metadata{
		Owner:           config.Organization,
		State:           state,
		SetupReturnPath: config.SetupReturnPath,
	})

	return nil
}

func hostedGitHubApp(integration core.IntegrationContext) bool {
	metadata := common.Metadata{}
	if err := mapstructure.Decode(integration.GetMetadata(), &metadata); err != nil {
		return false
	}

	return metadata.HostedApp
}

func (g *GitHub) HandleRequest(ctx core.HTTPRequestContext) {
	if hostedGitHubApp(ctx.Integration) {
		ctx.Response.WriteHeader(http.StatusNotFound)
		return
	}

	if strings.HasSuffix(ctx.Request.URL.Path, "/redirect") {
		g.afterAppCreation(ctx)
		return
	}

	if strings.HasSuffix(ctx.Request.URL.Path, "/setup") {
		g.afterAppInstallation(ctx)
		return
	}

	if strings.HasSuffix(ctx.Request.URL.Path, "/webhook") {
		g.handleWebhook(ctx, common.MaxAppWebhookBodyBytes)
		return
	}

	ctx.Logger.Warnf("unknown path: %s", ctx.Request.URL.Path)
	ctx.Response.WriteHeader(http.StatusNotFound)
}

func (g *GitHub) findWebhookSecret(ctx core.HTTPRequestContext) (string, error) {
	if ctx.Integration.LegacySetup() {
		var metadata common.Metadata
		if err := mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata); err == nil && metadata.HostedApp {
			if !common.HostFromIntegration(ctx.Integration).IsDotCom() {
				return "", fmt.Errorf("GitHub Enterprise cannot use SuperPlane's public GitHub App")
			}
			app, ok := common.ResolveHostedApp(context.Background())
			if !ok {
				return "", fmt.Errorf("hosted GitHub App is not configured")
			}
			return app.WebhookSecret, nil
		}
		return common.FindSecret(ctx.Integration, GitHubAppWebhookSecret)
	}

	return ctx.Integration.Secrets().Get(common.SecretAppWebhookSecret)
}

func (g *GitHub) handleWebhook(ctx core.HTTPRequestContext, maxBodyBytes int64) {
	webhookSecret, err := g.findWebhookSecret(ctx)
	if errors.Is(err, core.ErrSecretKeyNotFound) || (err == nil && strings.TrimSpace(webhookSecret) == "") {
		http.NotFound(ctx.Response, ctx.Request)
		return
	}
	if err != nil {
		ctx.Logger.Errorf("Error finding webhook secret: %v", err)
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return
	}

	payload, err := common.ValidateAppWebhookPayload(ctx.Response, ctx.Request, webhookSecret, maxBodyBytes)
	if err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			http.Error(ctx.Response, "webhook body is too large", http.StatusRequestEntityTooLarge)
			return
		}
		ctx.Logger.Errorf("Error validating webhook payload: %v", err)
		http.Error(ctx.Response, "invalid webhook payload", http.StatusBadRequest)
		return
	}

	eventType := github.WebHookType(ctx.Request)
	event, err := github.ParseWebHook(eventType, payload)
	if err != nil {
		ctx.Logger.Errorf("Error parsing webhook payload: %v", err)
		http.Error(ctx.Response, "invalid webhook payload", http.StatusBadRequest)
		return
	}

	switch event := event.(type) {
	case *github.InstallationEvent:
		g.handleInstallationEvent(ctx, event)

	//
	// We don't actually use the repositories_added and repositories_removed fields in the events.
	// When we receive an installation_repositories event, we always reload the list of repositories using the API.
	//
	case *github.InstallationRepositoriesEvent:
		g.handleInstallationRepositoriesEvent(ctx, event)
	case *github.PullRequestEvent, *github.PullRequestReviewEvent:
		if err := pulls.WakeReviewChecks(ctx.Integration, eventType, payload); err != nil {
			ctx.Logger.Errorf("schedule review checks: %v", err)
			http.Error(ctx.Response, "could not schedule review checks", http.StatusInternalServerError)
		}

	default:
		ctx.Logger.Warnf("ignoring eventType %s", eventType)
	}
}

func (g *GitHub) findInstallationID(ctx core.HTTPRequestContext) (string, error) {
	metadata := common.Metadata{}
	if err := mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata); err == nil && metadata.HostedApp {
		binding, err := models.FindVCSProviderIntegrationBinding(database.DB(ctx.Request.Context()), ctx.Integration.ID())
		if err != nil {
			return "", fmt.Errorf("failed to find hosted GitHub App binding: %w", err)
		}
		if binding.Provider != models.ProviderGitHub {
			return "", fmt.Errorf("hosted GitHub integration has provider %q", binding.Provider)
		}
		return strconv.FormatInt(binding.InstallationID, 10), nil
	}

	if ctx.Integration.LegacySetup() {
		err := mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata)
		if err != nil {
			return "", fmt.Errorf("failed to decode metadata: %v", err)
		}

		return metadata.InstallationID, nil
	}

	return ctx.Integration.Properties().GetString(common.PropertyAppInstallationID)
}

func (g *GitHub) handleInstallationEvent(ctx core.HTTPRequestContext, event *github.InstallationEvent) {
	receivedInstallationID := ""
	if event.GetInstallation().GetID() > 0 {
		receivedInstallationID = strconv.FormatInt(event.GetInstallation().GetID(), 10)
	}

	action := event.GetAction()
	switch action {
	//
	// This is handled by the setup_url, so no need to do anything here.
	//
	case "created":
		ctx.Logger.Infof("installation %s created", receivedInstallationID)
		return
	}

	installationID, err := g.findInstallationID(ctx)
	if err != nil {
		ctx.Logger.Errorf("failed to find installation ID: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}
	if installationID == "" {
		ctx.Logger.Warn("ignoring installation event for an integration with no bound installation")
		return
	}
	if receivedInstallationID != "" && receivedInstallationID != installationID {
		ctx.Logger.
			WithField("bound_installation_id", installationID).
			WithField("event_installation_id", receivedInstallationID).
			Warn("ignoring installation event for another installation")
		return
	}

	switch action {
	case "suspend":
		ctx.Logger.Infof("installation %s suspended", installationID)
		ctx.Integration.Error("app installation was suspended")
		return

	case "unsuspend":
		ctx.Logger.Infof("installation %s unsuspended", installationID)
		ctx.Integration.Ready()
		return

	//
	// When the app installation is deleted,
	// we need to prompt the user to re-install it.
	//
	case "deleted":
		g.handleInstallationDeletion(ctx, installationID)
		return

	default:
		ctx.Logger.Warnf("ignoring action: %s", *event.Action)
	}
}

func (g *GitHub) handleInstallationDeletion(ctx core.HTTPRequestContext, installationID string) {
	ctx.Logger.Infof("installation %s deleted", installationID)
	ctx.Integration.Error("App was uninstalled")

	metadata := common.Metadata{}
	if err := mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata); err == nil && metadata.HostedApp {
		return
	}

	state, err := crypto.Base64String(32)
	if err != nil {
		ctx.Logger.Errorf("Failed to generate GitHub App state: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	//
	// If we are dealing with a legacy integration,
	// we need to update metadata and browser action.
	//
	if ctx.Integration.LegacySetup() {
		err := mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata)
		if err != nil {
			return
		}

		metadata.InstallationID = ""
		metadata.Repositories = []common.Repository{}
		metadata.State = state
		ctx.Integration.SetMetadata(metadata)
		ctx.Integration.NewBrowserAction(core.BrowserAction{
			Description: appInstallationDescription,
			URL:         common.HostedAppInstallURL(metadata.GitHubApp.Slug, state),
			Method:      "GET",
		})

		return
	}

	//
	// If we are dealing with an integration using the new setup,
	// we gotta cleanup the properties and update the integration setup state.
	//
	err = ctx.Integration.Properties().Delete(common.PropertyAppInstallationID, common.PropertyAppInstallationURL)
	if err != nil {
		ctx.Logger.Errorf("failed to delete properties: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	instructions, err := template.New("appInstallInstructions").Parse(string(appInstallInstructionsTemplate))
	if err != nil {
		ctx.Logger.Errorf("failed to parse template: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	appSlug, err := ctx.Integration.Properties().GetString(common.PropertyAppSlug)
	if err != nil {
		ctx.Logger.Errorf("failed to get app slug: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	owner, err := ctx.Integration.Properties().GetString(common.PropertyOwner)
	if err != nil {
		ctx.Logger.Errorf("failed to get owner: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	data := map[string]any{
		"Owner":   owner,
		"AppSlug": appSlug,
	}

	var buf bytes.Buffer
	if err := instructions.Execute(&buf, data); err != nil {
		ctx.Logger.Errorf("failed to execute template: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	err = ctx.Integration.Properties().Create(core.IntegrationPropertyDefinition{
		Name:  common.PropertyAppState,
		Label: "GitHub App State",
		Type:  core.IntegrationPropertyTypeString,
		Value: state,
	})

	if err != nil {
		ctx.Logger.Errorf("failed to create app state property: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	err = ctx.IntegrationSetup.SetStep(core.SetupStep{
		Type:         core.SetupStepTypeRedirectPrompt,
		Name:         SetupStepInstallApp,
		Label:        "Install the GitHub app",
		Instructions: buf.String(),
		RedirectPrompt: &core.RedirectPrompt{
			URL:    privateAppInstallURL(ctx, appSlug, state),
			Method: "GET",
		},
	})

	if err != nil {
		ctx.Logger.Errorf("failed to set setup step: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}
}

func (g *GitHub) handleInstallationRepositoriesEvent(ctx core.HTTPRequestContext, event *github.InstallationRepositoriesEvent) {
	metadata := common.Metadata{}
	if err := mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata); err != nil {
		ctx.Logger.Errorf("failed to decode metadata: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}
	if metadata.HostedApp {
		return
	}

	//
	// Integrations from new setup flow do not store repositories in metadata,
	// so this is a no-op for them.
	//
	if !ctx.Integration.LegacySetup() {
		return
	}

	if metadata.InstallationID == "" || metadata.InstallationID != strconv.FormatInt(event.GetInstallation().GetID(), 10) {
		ctx.Logger.Info("Ignoring repository event for an unbound installation")
		return
	}

	client, err := newClientForAppInstallation(ctx.HTTP, ctx.Integration, metadata.GitHubApp.ID, metadata.InstallationID)
	if err != nil {
		ctx.Logger.Errorf("failed to create client: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	repos, err := listInstallationRepositories(context.Background(), client)
	if err != nil {
		ctx.Logger.Errorf("failed to list repos: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	ctx.Logger.Infof("Updated repositories: %v", repos)

	if metadata.Owner == "" {
		metadata.Owner = ownerFromInstallationAccount(event.GetInstallation())
	}
	if metadata.Owner == "" {
		appClient, err := newClientForApp(ctx.HTTP, ctx.Integration, metadata.GitHubApp.ID)
		if err != nil {
			ctx.Logger.Errorf("failed to create app client: %v", err)
		}
		metadata.Owner = resolveInstallationOwner(context.Background(), appClient, metadata.InstallationID, repos)
	}

	metadata.Repositories = repos
	ctx.Integration.SetMetadata(metadata)
}

func (g *GitHub) afterAppCreation(ctx core.HTTPRequestContext) {
	if err := authorizeGitHubEnterpriseOrg(ctx.Request.Context(), setupDB(ctx.HTTP), ctx.OrganizationID, common.HostFromIntegration(ctx.Integration)); err != nil {
		writeGitHubEnterpriseAuthorizationError(ctx.Response, err)
		return
	}

	code := ctx.Request.URL.Query().Get("code")
	state := ctx.Request.URL.Query().Get("state")

	if code == "" || state == "" {
		ctx.Logger.Errorf("missing code or state")
		http.Error(ctx.Response, "missing code or state", http.StatusBadRequest)
		return
	}
	if ctx.Creation == nil {
		http.Error(ctx.Response, "invalid GitHub App creation attempt", http.StatusBadRequest)
		return
	}
	claimed, err := ctx.Creation.Claim(ctx, state)
	if err != nil {
		ctx.Logger.WithError(err).Error("failed to claim GitHub App creation attempt")
		status := http.StatusInternalServerError
		if errors.Is(err, models.ErrInvalidGitHubAppCreation) || errors.Is(err, gorm.ErrRecordNotFound) {
			status = http.StatusBadRequest
		}
		http.Error(ctx.Response, "cannot claim GitHub App creation attempt", status)
		return
	}
	ctx = claimed

	appData, err := g.createAppFromManifest(ctx.HTTP, common.HostFromIntegration(ctx.Integration), code)
	if err != nil {
		ctx.Logger.Errorf("failed to create app from manifest: %v", err)
		restartGitHubAppCreation(ctx)
		http.Error(ctx.Response, "SuperPlane could not create the GitHub App. Return to SuperPlane and try again.", http.StatusInternalServerError)
		return
	}

	err = ctx.Creation.Finalize(func(final core.HTTPRequestContext) {
		installationState, err := crypto.Base64String(32)
		if err != nil {
			http.Error(final.Response, "internal server error", http.StatusInternalServerError)
			return
		}
		if final.Integration.LegacySetup() {
			g.afterAppCreationLegacy(final, appData, installationState)
			return
		}
		if err := final.Integration.Properties().Delete(common.PropertyAppState); err != nil {
			http.Error(final.Response, "internal server error", http.StatusInternalServerError)
			return
		}
		if err := final.Integration.Properties().Create(core.IntegrationPropertyDefinition{Name: common.PropertyAppState, Label: "GitHub App State", Type: core.IntegrationPropertyTypeString, Value: installationState}); err != nil {
			http.Error(final.Response, "internal server error", http.StatusInternalServerError)
			return
		}
		g.finishAppCreation(final, appData, installationState)
	})
	if err != nil {
		ctx.Logger.WithError(err).Error("failed to finalize GitHub App creation attempt")
		status := http.StatusInternalServerError
		if errors.Is(err, models.ErrInvalidGitHubAppCreation) || errors.Is(err, gorm.ErrRecordNotFound) {
			status = http.StatusBadRequest
		} else {
			restartGitHubAppCreation(ctx)
		}
		http.Error(ctx.Response, "cannot finalize GitHub App creation attempt", status)
	}
}

func restartGitHubAppCreation(ctx core.HTTPRequestContext) {
	err := ctx.Creation.Restart()
	if err != nil && !errors.Is(err, models.ErrInvalidGitHubAppCreation) && !errors.Is(err, gorm.ErrRecordNotFound) {
		ctx.Logger.WithError(err).Error("failed to renew GitHub App creation prompt")
	}
}

func (g *GitHub) finishAppCreation(ctx core.HTTPRequestContext, appData *GitHubAppData, state string) {

	//
	// Save app properties
	//
	appURL, err := common.AppURL(ctx.Integration.Properties(), appData.Slug)
	if err != nil {
		ctx.Logger.Errorf("failed to get app URL: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	err = ctx.Integration.Properties().CreateMany([]core.IntegrationPropertyDefinition{
		{
			Type:     core.IntegrationPropertyTypeString,
			Name:     common.PropertyAppID,
			Label:    "GitHub App ID",
			Value:    fmt.Sprintf("%d", appData.ID),
			Editable: false,
		},
		{
			Type:     core.IntegrationPropertyTypeString,
			Name:     common.PropertyAppSlug,
			Label:    "GitHub App Slug",
			Value:    appData.Slug,
			Editable: false,
		},
		{
			Type:     core.IntegrationPropertyTypeString,
			Name:     common.PropertyAppURL,
			Label:    "GitHub App URL",
			Value:    appURL,
			Editable: false,
		},
		{
			Type:     core.IntegrationPropertyTypeString,
			Name:     common.PropertyAppClientID,
			Label:    "GitHub App Client ID",
			Value:    appData.ClientID,
			Editable: false,
		},
	})

	if err != nil {
		ctx.Logger.Errorf("failed to save GitHub App properties: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	//
	// Save app secrets
	//
	err = ctx.Integration.Secrets().CreateMany([]core.IntegrationSecretDefinition{
		{
			Name:     common.SecretAppClientSecret,
			Label:    "GitHub App Client Secret",
			Value:    appData.ClientSecret,
			Editable: false,
		},
		{
			Name:     common.SecretAppWebhookSecret,
			Label:    "GitHub App Webhook Secret",
			Value:    appData.WebhookSecret,
			Editable: false,
		},
		{
			Name:     common.SecretAppPEM,
			Label:    "GitHub App Private Key (PEM)",
			Value:    appData.PEM,
			Editable: false,
		},
	})

	if err != nil {
		ctx.Logger.Errorf("failed to save GitHub App secrets: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	ctx.Logger.Infof("Successfully created GitHub App %s - %d", appData.Slug, appData.ID)

	//
	// Redirect to app installation page
	//
	http.Redirect(
		ctx.Response,
		ctx.Request,
		privateAppInstallURL(ctx, appData.Slug, state),
		http.StatusSeeOther,
	)
}

func (g *GitHub) afterAppCreationLegacy(ctx core.HTTPRequestContext, appData *GitHubAppData, state string) {
	metadata := common.Metadata{}
	err := mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata)
	if err != nil {
		return
	}

	//
	// Save installation metadata
	//
	metadata.GitHubApp = common.GitHubAppMetadata{
		ID:       appData.ID,
		Slug:     appData.Slug,
		ClientID: appData.ClientID,
	}
	metadata.State = state

	ctx.Integration.SetMetadata(metadata)

	//
	// Save installation secrets
	//
	err = ctx.Integration.SetSecret(common.GitHubAppClientSecret, []byte(appData.ClientSecret))
	if err != nil {
		ctx.Logger.Errorf("failed to save client secret: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	err = ctx.Integration.SetSecret(common.GitHubAppWebhookSecret, []byte(appData.WebhookSecret))
	if err != nil {
		ctx.Logger.Errorf("failed to save webhook secret: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	err = ctx.Integration.SetSecret(common.GitHubAppPEM, []byte(appData.PEM))
	if err != nil {
		ctx.Logger.Errorf("failed to save PEM: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	ctx.Logger.Infof("Successfully created GitHub App %s - %d", metadata.GitHubApp.Slug, metadata.GitHubApp.ID)

	installURL := privateAppInstallURL(ctx, metadata.GitHubApp.Slug, state)
	ctx.Integration.NewBrowserAction(core.BrowserAction{
		Description: appInstallationDescription,
		URL:         installURL,
		Method:      "GET",
	})
	http.Redirect(ctx.Response, ctx.Request, installURL, http.StatusSeeOther)
}

func (g *GitHub) afterAppInstallation(ctx core.HTTPRequestContext) {
	if !AppCreated(ctx.Integration) {
		if err := authorizeGitHubEnterpriseOrg(ctx.Request.Context(), setupDB(ctx.HTTP), ctx.OrganizationID, common.HostFromIntegration(ctx.Integration)); err != nil {
			writeGitHubEnterpriseAuthorizationError(ctx.Response, err)
			return
		}
		http.Error(ctx.Response, "GitHub App has not been created", http.StatusBadRequest)
		return
	}

	if ctx.Integration.LegacySetup() {
		ctx.Logger.Infof("handling app installation for legacy integration")
		g.afterAppInstallationLegacy(ctx)
		return
	}

	ctx.Logger.Infof("handling app installation for non-legacy integration")

	//
	// App installation has already been set up.
	// Just redirect to the SuperPlane app installation page.
	//
	installationID, err := ctx.Integration.Properties().GetString(common.PropertyAppInstallationID)
	if err == nil && installationID != "" {
		ctx.Logger.Infof("app installation %s already set up", installationID)
		redirectToIntegrationSettings(ctx)
		return
	}

	state, err := ctx.Integration.Properties().GetString(common.PropertyAppState)
	if err != nil {
		ctx.Logger.Errorf("failed to get app state: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	installationID = ctx.Request.URL.Query().Get("installation_id")
	setupAction := ctx.Request.URL.Query().Get("setup_action")
	requestState := ctx.Request.URL.Query().Get("state")
	if isInstallationRequestSetupAction(setupAction) {
		if requestState == "" || requestState != state {
			ctx.Logger.Errorf("invalid installation ID or state")
			http.Error(ctx.Response, "invalid installation ID or state", http.StatusBadRequest)
			return
		}
		persistInstallRequested(ctx)
		redirectToIntegrationSettingsRequested(ctx)
		return
	}
	if installationID == "" || !setupCallbackAccepted(ctx, requestState, state, installationID) {
		ctx.Logger.Errorf("invalid installation ID or state")
		http.Error(ctx.Response, "invalid installation ID or state", http.StatusBadRequest)
		return
	}

	//
	// Installation updates are handled through the webhook events.
	//
	if !isPendingInstallationSetupAction(setupAction) {
		ctx.Logger.Infof("Ignoring setup action %s for GitHub App installation %s", setupAction, installationID)
		redirectToIntegrationSettings(ctx)
		return
	}

	installationURL, err := common.AppInstallationURL(ctx.Integration.Properties(), installationID)
	if err != nil {
		ctx.Logger.Errorf("failed to get app installation URL: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	appID, err := ctx.Integration.Properties().GetString(common.PropertyAppID)
	if err != nil {
		ctx.Logger.Errorf("failed to get app ID: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	appIDNumber, err := strconv.ParseInt(appID, 10, 64)
	if err != nil {
		ctx.Logger.Errorf("failed to parse app ID: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	client, err := newClientForAppInstallation(ctx.HTTP, ctx.Integration, appIDNumber, installationID)
	if err != nil {
		writeInstallationClientError(ctx, err)
		return
	}

	repos, err := listInstallationRepositories(context.Background(), client)
	if err != nil {
		ctx.Logger.Errorf("failed to list repos: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	err = ctx.Integration.Properties().CreateMany([]core.IntegrationPropertyDefinition{
		{
			Name:     common.PropertyAppInstallationID,
			Label:    "GitHub App Installation ID",
			Type:     core.IntegrationPropertyTypeString,
			Value:    installationID,
			Editable: false,
		},
		{
			Name:     common.PropertyAppInstallationURL,
			Label:    "GitHub App Installation URL",
			Type:     core.IntegrationPropertyTypeString,
			Value:    installationURL,
			Editable: false,
		},
	})

	if err != nil {
		ctx.Logger.Errorf("failed to save installation ID: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	err = ctx.Integration.Properties().Delete(common.PropertyAppState)
	if err != nil {
		ctx.Logger.Errorf("failed to delete app state: %v", err)
		http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
		return
	}

	ctx.Capabilities.Enable(ctx.Capabilities.Requested()...)
	clearInstallRequested(ctx)
	ctx.Integration.Ready()

	ctx.Logger.Infof("Successfully installed GitHub App - installation=%s", installationID)
	ctx.Logger.Infof("Repositories: %v", repos)

	redirectToIntegrationSettings(ctx)
}

func (g *GitHub) afterAppInstallationLegacy(ctx core.HTTPRequestContext) {
	metadata := common.Metadata{}
	err := mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata)
	if err != nil {
		return
	}

	installationID := ctx.Request.URL.Query().Get("installation_id")
	setupAction := ctx.Request.URL.Query().Get("setup_action")
	state := ctx.Request.URL.Query().Get("state")

	//
	// App installation has already been set up. A hosted connection with a
	// valid state accepts an install on another account (the onboarding
	// picker offers it); every other callback redirects to the SuperPlane
	// app installation page.
	//
	if metadata.InstallationID != "" {
		ctx.Logger.Infof("app installation %s already set up", metadata.InstallationID)
		redirectToIntegrationSettings(ctx)
		return
	}
	if isInstallationRequestSetupAction(setupAction) {
		if state == "" || state != metadata.State {
			ctx.Logger.Errorf("invalid installation ID or state")
			http.Error(ctx.Response, "invalid installation ID or state", http.StatusBadRequest)
			return
		}
		persistInstallRequested(ctx)
		redirectToIntegrationSettingsRequested(ctx)
		return
	}
	if installationID == "" || !setupCallbackAccepted(ctx, state, metadata.State, installationID) {
		ctx.Logger.Errorf("invalid installation ID or state")
		http.Error(ctx.Response, "invalid installation ID or state", http.StatusBadRequest)
		return
	}

	//
	// Installation updates are handled through the webhook events.
	//
	if !isPendingInstallationSetupAction(setupAction) {
		ctx.Logger.Infof("Ignoring setup action %s for GitHub App installation %s", setupAction, installationID)
		redirectToIntegrationSettings(ctx)
		return
	}

	if err := g.bindLegacyInstallation(ctx, metadata, installationID); err != nil {
		writeInstallationClientError(ctx, err)
		return
	}

	redirectToIntegrationSettings(ctx)
}

func (g *GitHub) browserActionURL(organization string) string {
	host := common.DotCom()
	if organization != "" {
		return host.CreateAppURL(common.OwnerTypeOrganization, organization)
	}

	return host.CreateAppURL(common.OwnerTypeUser, "")
}

func (g *GitHub) appManifest(ctx core.SyncContext) string {
	manifest := map[string]any{
		"name":   `SuperPlane GH integration`,
		"public": false,
		"url":    "https://superplane.com",
		"default_permissions": map[string]string{
			"issues":                      "write",
			"actions":                     "write",
			"checks":                      "write",
			"contents":                    "write",
			"pull_requests":               "write",
			"repository_hooks":            "write",
			"statuses":                    "write",
			"deployments":                 "write",
			"organization_administration": "read",
			"vulnerability_alerts":        "read",
		},
		"setup_url":    fmt.Sprintf(`%s/api/v1/integrations/%s/setup`, ctx.BaseURL, ctx.Integration.ID().String()),
		"redirect_url": fmt.Sprintf(`%s/api/v1/integrations/%s/redirect`, ctx.BaseURL, ctx.Integration.ID().String()),
		"hook_attributes": map[string]any{
			"url": fmt.Sprintf(`%s/api/v1/integrations/%s/webhook`, ctx.WebhooksBaseURL, ctx.Integration.ID().String()),
		},
	}

	data, err := json.Marshal(manifest)
	if err != nil {
		return ""
	}

	return string(data)
}

/*
 * This is the response GitHub sends back after the GitHub app is created.
 * NOTE: this contains sensitive data, so we should not save this as part
 * of the installation metadata.
 */
type GitHubAppData struct {
	ID            int64  `mapstructure:"id" json:"id"`
	Slug          string `mapstructure:"slug" json:"slug"`
	ClientID      string `mapstructure:"client_id" json:"client_id"`
	ClientSecret  string `mapstructure:"client_secret" json:"client_secret"`
	WebhookSecret string `mapstructure:"webhook_secret" json:"webhook_secret"`
	PEM           string `mapstructure:"pem" json:"pem"`
}

func (g *GitHub) createAppFromManifest(httpCtx core.HTTPContext, host common.Host, code string) (*GitHubAppData, error) {
	URL := host.ManifestConversionURL(code)
	req, err := http.NewRequest(http.MethodPost, URL, nil)
	if err != nil {
		return nil, err
	}

	response, err := httpCtx.Do(req)
	if err != nil {
		return nil, err
	}

	defer response.Body.Close()

	if response.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("manifest conversion returned status %d", response.StatusCode)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}

	var appData GitHubAppData
	err = json.Unmarshal(body, &appData)
	if err != nil {
		return nil, err
	}
	if appData.ID <= 0 || appData.Slug == "" || appData.ClientID == "" || appData.ClientSecret == "" || appData.WebhookSecret == "" || appData.PEM == "" {
		return nil, fmt.Errorf("manifest conversion returned incomplete App configuration")
	}

	return &appData, nil
}

func privateAppInstallURL(ctx core.HTTPRequestContext, slug, state string) string {
	host := common.HostFromIntegration(ctx.Integration)
	return host.InstallAppURLForOwner(propertyOrMetadataOwner(ctx), slug, state)
}

func propertyOrMetadataOwner(ctx core.HTTPRequestContext) string {
	if ctx.Integration == nil {
		return ""
	}
	if owner, err := ctx.Integration.Properties().GetString(common.PropertyOwner); err == nil {
		return strings.TrimSpace(owner)
	}
	metadata := common.Metadata{}
	_ = mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata)
	return strings.TrimSpace(metadata.Owner)
}

func AppCreated(integration core.IntegrationContext) bool {
	return integrationAppID(integration) > 0
}

// setupCallbackAccepted reports whether a GitHub App setup redirect may continue.
// A present state must match. A missing state is accepted only for a private App
// whose installation belongs to this integration's App.
func setupCallbackAccepted(ctx core.HTTPRequestContext, requestState, expectedState, installationID string) bool {
	id, err := strconv.ParseInt(installationID, 10, 64)
	if err != nil || id <= 0 {
		return false
	}
	if strings.TrimSpace(requestState) != "" {
		return requestState == expectedState
	}
	if hostedGitHubApp(ctx.Integration) {
		return false
	}
	return privateAppOwnsInstallation(ctx, installationID)
}

func setupCallbackStateAccepted(requestState, expectedState string, hosted bool, integrationAppID, installationAppID int64) bool {
	if strings.TrimSpace(requestState) != "" {
		return requestState == expectedState
	}
	if hosted {
		return false
	}
	return integrationAppID != 0 && integrationAppID == installationAppID
}

func privateAppOwnsInstallation(ctx core.HTTPRequestContext, installationID string) bool {
	appID := integrationAppID(ctx.Integration)
	if appID == 0 || strings.TrimSpace(installationID) == "" {
		return false
	}
	got, err := lookupInstallationAppID(ctx, appID, installationID)
	if err != nil {
		return false
	}
	return setupCallbackStateAccepted("", "", false, appID, got)
}

var lookupInstallationAppID = lookupInstallationAppIDFromGitHub

func integrationAppID(integration core.IntegrationContext) int64 {
	if integration == nil {
		return 0
	}
	if raw, err := integration.Properties().GetString(common.PropertyAppID); err == nil {
		if id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil {
			return id
		}
	}
	metadata := common.Metadata{}
	if err := mapstructure.Decode(integration.GetMetadata(), &metadata); err != nil {
		return 0
	}
	return metadata.GitHubApp.ID
}

func lookupInstallationAppIDFromGitHub(ctx core.HTTPRequestContext, appID int64, installationID string) (int64, error) {
	client, err := newAppJWTClient(ctx.HTTP, ctx.Integration, appID)
	if err != nil {
		return 0, err
	}
	return installationAppIDFromClient(context.Background(), client, installationID)
}

func installationAppIDFromClient(ctx context.Context, client *github.Client, installationID string) (int64, error) {
	id, err := strconv.ParseInt(installationID, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid installation ID: %w", err)
	}
	installation, _, err := client.Apps.GetInstallation(ctx, id)
	if err != nil {
		return 0, err
	}
	if installation == nil {
		return 0, fmt.Errorf("GitHub installation %s was not found", installationID)
	}
	return installation.GetAppID(), nil
}

func isPendingInstallationSetupAction(setupAction string) bool {
	return setupAction == "install" || setupAction == "update"
}

func isInstallationRequestSetupAction(setupAction string) bool {
	return setupAction == "request"
}

func persistInstallRequested(ctx core.HTTPRequestContext) {
	metadata := common.Metadata{}
	_ = mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata)
	requests := metadata.CurrentInstallRequests()
	requests = append(requests, common.InstallRequest{
		AccountLogin: requestedInstallAccount(ctx),
		CreatedAt:    time.Now().UTC().Format(time.RFC3339Nano),
	})
	metadata.SetInstallRequests(requests)
	ctx.Integration.SetMetadata(metadata)
}

func clearInstallRequested(ctx core.HTTPRequestContext) {
	metadata := common.Metadata{}
	if err := mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata); err != nil {
		return
	}
	if !metadata.HasInstallRequests() && metadata.InstallRequestedAccount == "" {
		return
	}
	metadata.SetInstallRequests(nil)
	ctx.Integration.SetMetadata(metadata)
}

func requestedInstallAccount(ctx core.HTTPRequestContext) string {
	for _, key := range []string{"account", "org", "organization", "githubOrg"} {
		if value := strings.TrimSpace(ctx.Request.URL.Query().Get(key)); value != "" {
			return value
		}
	}

	metadata := common.Metadata{}
	_ = mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata)
	if metadata.InstallRequestedAccount != "" {
		return metadata.InstallRequestedAccount
	}
	return ""
}

func redirectToIntegrationSettings(ctx core.HTTPRequestContext) {
	redirectToIntegrationSettingsURL(ctx, "")
}

func redirectToIntegrationSettingsRequested(ctx core.HTTPRequestContext) {
	query := "githubSetup=request&githubIntegrationId=" + url.QueryEscape(ctx.Integration.ID().String())
	metadata := common.Metadata{}
	_ = mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata)
	if metadata.InstallRequestedAccount != "" {
		query += "&githubOrg=" + url.QueryEscape(metadata.InstallRequestedAccount)
	}
	redirectToIntegrationSettingsURL(ctx, query)
}

const integrationSetupReturnCookie = "sp_integration_setup_return"

type persistentIntegration interface {
	Persist() error
}

func persistIntegrationBeforeRedirect(ctx core.HTTPRequestContext) {
	persister, ok := ctx.Integration.(persistentIntegration)
	if !ok {
		return
	}

	if err := persister.Persist(); err != nil {
		ctx.Logger.Errorf("failed to persist GitHub integration before redirect: %v", err)
	}
}

func redirectToIntegrationSettingsURL(ctx core.HTTPRequestContext, rawQuery string) {
	persistIntegrationBeforeRedirect(ctx)
	location := integrationCallbackLocation(ctx, rawQuery)
	if integrationCallbackReturnPath(ctx) != "" {
		clearIntegrationSetupReturnCookie(ctx.Response)
	}
	http.Redirect(ctx.Response, ctx.Request, location, http.StatusSeeOther)
}

func integrationCallbackLocation(ctx core.HTTPRequestContext, rawQuery string) string {
	settings := fmt.Sprintf(
		"%s/%s/settings/integrations/%s", ctx.BaseURL, ctx.OrganizationID, ctx.Integration.ID().String(),
	)
	returnPath := integrationCallbackReturnPath(ctx)
	if returnPath == "" {
		if rawQuery != "" {
			return settings + "?" + rawQuery
		}
		return settings
	}

	return strings.TrimRight(ctx.BaseURL, "/") + mergeSetupReturnQuery(returnPath, rawQuery)
}

func integrationCallbackReturnPath(ctx core.HTTPRequestContext) string {
	if path := setupReturnPathFromMetadata(ctx); path != "" {
		return path
	}
	if path := integrationSetupReturnPath(ctx.Request); path != "" {
		return path
	}
	if factoriesEnabled(ctx.OrganizationID) {
		return "/onboarding"
	}

	return ""
}

func setupReturnPathFromMetadata(ctx core.HTTPRequestContext) string {
	if ctx.Integration == nil {
		return ""
	}

	metadata := common.Metadata{}
	_ = mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata)
	return firstSafeSetupReturnPath(metadata.SetupReturnPath)
}

func firstSafeSetupReturnPath(paths ...string) string {
	for _, path := range paths {
		if isSafeIntegrationSetupReturnPath(path) {
			return path
		}
	}

	return ""
}

func integrationSetupReturnPath(request *http.Request) string {
	if request == nil {
		return ""
	}

	cookie, err := request.Cookie(integrationSetupReturnCookie)
	if err != nil || cookie == nil {
		return ""
	}

	path, err := url.QueryUnescape(strings.TrimSpace(cookie.Value))
	if err != nil || !isSafeIntegrationSetupReturnPath(path) {
		return ""
	}

	return path
}

func isSafeIntegrationSetupReturnPath(path string) bool {
	if path == "" || strings.Contains(path, "://") || strings.ContainsAny(path, "\\\t\r\n ") {
		return false
	}

	pathname, _, _ := strings.Cut(path, "?")
	if pathname == "/onboarding" {
		return true
	}
	if !strings.HasPrefix(pathname, "/") || strings.HasPrefix(pathname, "//") {
		return false
	}

	rest := strings.TrimPrefix(pathname, "/")
	organization, after, ok := strings.Cut(rest, "/")
	return ok && organization != "" && after != ""
}

func mergeSetupReturnQuery(path, rawQuery string) string {
	if rawQuery == "" {
		return path
	}

	pathname, existing, _ := strings.Cut(path, "?")
	params, err := url.ParseQuery(existing)
	if err != nil {
		params = url.Values{}
	}
	extra, err := url.ParseQuery(rawQuery)
	if err != nil {
		return path
	}
	for key, values := range extra {
		if len(values) == 0 {
			continue
		}
		params.Set(key, values[len(values)-1])
	}
	encoded := params.Encode()
	if encoded == "" {
		return pathname
	}
	return pathname + "?" + encoded
}

func clearIntegrationSetupReturnCookie(response http.ResponseWriter) {
	if response == nil {
		return
	}

	http.SetCookie(response, &http.Cookie{
		Name:     integrationSetupReturnCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func ownerFromRepositories(repos []common.Repository) string {
	host := common.DotCom()
	for _, repo := range repos {
		owner, _, ok := host.ParseRepoURL(repo.URL)
		if ok && owner != "" {
			return owner
		}
	}
	return ""
}

func ownerFromInstallationAccount(installation *github.Installation) string {
	if installation == nil || installation.GetAccount() == nil {
		return ""
	}

	return installation.GetAccount().GetLogin()
}

func ownerFromAppInstallation(ctx context.Context, client *github.Client, installationID string) (string, error) {
	id, err := strconv.ParseInt(installationID, 10, 64)
	if err != nil {
		return "", fmt.Errorf("invalid installation ID: %w", err)
	}

	installation, _, err := client.Apps.GetInstallation(ctx, id)
	if err != nil {
		return "", err
	}
	if installation == nil || installation.GetAccount() == nil {
		return "", nil
	}

	return installation.GetAccount().GetLogin(), nil
}

func resolveInstallationOwner(ctx context.Context, appClient *github.Client, installationID string, repos []common.Repository) string {
	if owner := ownerFromRepositories(repos); owner != "" {
		return owner
	}
	if appClient == nil {
		return ""
	}

	owner, err := ownerFromAppInstallation(ctx, appClient, installationID)
	if err != nil {
		return ""
	}

	return owner
}

func listInstallationRepositories(ctx context.Context, client *github.Client) ([]common.Repository, error) {
	var allRepos []*github.Repository
	opts := &github.ListOptions{
		PerPage: 100,
	}

	for {
		repos, resp, err := client.Apps.ListRepos(ctx, opts)
		if err != nil {
			return nil, err
		}

		allRepos = append(allRepos, repos.Repositories...)
		if resp.NextPage == 0 {
			break
		}

		opts.Page = resp.NextPage
	}

	out := make([]common.Repository, 0, len(allRepos))
	for _, r := range allRepos {
		if r == nil || r.ID == nil {
			continue
		}
		out = append(out, common.Repository{
			ID:   *r.ID,
			Name: r.GetName(),
			URL:  r.GetHTMLURL(),
		})
	}

	return out, nil
}

func (g *GitHub) Hooks() []core.Hook {
	return []core.Hook{{Name: pulls.ReviewCheckHook, Type: core.HookTypeInternal}}
}

func (g *GitHub) HandleHook(ctx core.IntegrationHookContext) error {
	if ctx.Name == pulls.ReviewCheckHook {
		return pulls.RefreshReviewCheck(ctx)
	}
	return nil
}

func newClientForApp(httpCtx core.HTTPContext, ctx core.IntegrationContext, appID int64) (*github.Client, error) {
	pem, err := findAppPrivateKey(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to find PEM: %v", err)
	}

	base, err := common.HTTPRoundTripper(httpCtx)
	if err != nil {
		return nil, err
	}
	itr, err := ghinstallation.NewAppsTransport(base, appID, []byte(pem))
	if err != nil {
		return nil, fmt.Errorf("failed to create apps transport: %v", err)
	}

	host := common.HostFromIntegration(ctx)
	common.ApplyHostToAppsTransport(itr, host)
	return common.ApplyHostToGitHubClient(github.NewClient(&http.Client{Transport: itr}), host)
}

var errInvalidAppPrivateKey = errors.New("invalid GitHub App private key")

func writeInstallationClientError(ctx core.HTTPRequestContext, err error) {
	if errors.Is(err, errInvalidAppPrivateKey) || errors.Is(err, core.ErrSecretKeyNotFound) {
		http.Error(ctx.Response, "Check the GitHub App private key and try again.", http.StatusConflict)
		return
	}
	ctx.Logger.WithError(err).Error("Failed to connect the GitHub App")
	http.Error(ctx.Response, "internal server error", http.StatusInternalServerError)
}

func newClientForAppInstallation(httpCtx core.HTTPContext, ctx core.IntegrationContext, appID int64, installationID string) (*github.Client, error) {
	installationNumber, err := strconv.ParseInt(installationID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("failed to parse installation ID: %v", err)
	}

	pem, err := findAppPrivateKey(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to find PEM: %w", err)
	}

	base, err := common.HTTPRoundTripper(httpCtx)
	if err != nil {
		return nil, err
	}
	itr, err := ghinstallation.New(base, appID, installationNumber, []byte(pem))
	if err != nil {
		return nil, errInvalidAppPrivateKey
	}

	host := common.HostFromIntegration(ctx)
	common.ApplyHostToInstallationTransport(itr, host)
	return common.ApplyHostToGitHubClient(github.NewClient(&http.Client{Transport: itr}), host)
}

func findAppPrivateKey(ctx core.IntegrationContext) (string, error) {
	if ctx.LegacySetup() {
		var metadata common.Metadata
		if err := mapstructure.Decode(ctx.GetMetadata(), &metadata); err != nil {
			return "", fmt.Errorf("failed to decode metadata: %v", err)
		}
		return common.LegacyAppPrivateKey(ctx, metadata)
	}

	return ctx.Secrets().Get(common.SecretAppPEM)
}

func (g *GitHub) ResolveSecrets(ctx core.IntegrationSecretContext) (core.IntegrationSecrets, error) {
	token, err := resolveAccessToken(ctx)
	if err != nil {
		return core.IntegrationSecrets{}, err
	}

	host := common.HostFromIntegration(ctx.Integration)
	values := map[string][]byte{
		integrationSecretGitHubToken: []byte(token),
		"GITHUB_SERVER_URL":          []byte(host.ServerURLEnv()),
		"GITHUB_API_URL":             []byte(host.APIURLEnv()),
		"GITHUB_GRAPHQL_URL":         []byte(host.GraphQLURLEnv()),
	}
	if !host.IsDotCom() {
		values["GH_HOST"] = []byte(host.GitHost())
		values["GH_ENTERPRISE_TOKEN"] = []byte(token)
	}
	usage := githubSecretUsage(host)
	if !ctx.ReadOnlyRepositoryAccess {
		contextToken, err := resolveContextAccessToken(ctx.HTTP, ctx.Integration)
		if err != nil {
			return core.IntegrationSecrets{}, err
		}
		if contextToken != "" {
			values[integrationSecretGitHubContextToken] = []byte(contextToken)
			usage += "\nRead-only workspace repositories are checked out with a read-only token. GITHUB_TOKEN writes to the other workspace repositories."
		}
	}

	return core.IntegrationSecrets{
		Values:    values,
		Usage:     usage,
		Setup:     githubSetupScript(host),
		SetupName: githubSetupName,
	}, nil
}
