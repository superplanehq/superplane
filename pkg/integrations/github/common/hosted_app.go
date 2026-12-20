package common

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	githubauth "github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/githubapp"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

const (
	EnvGitHubAppID            = config.EnvGitHubAppID
	EnvGitHubAppSlug          = config.EnvGitHubAppSlug
	EnvGitHubAppPrivateKey    = config.EnvGitHubAppPrivateKey
	EnvGitHubAppWebhookSecret = config.EnvGitHubAppWebhookSecret
	hostedAppInstallStateTTL  = 7 * 24 * time.Hour
	hostedAppInstallIntent    = "github-app-install"
	hostedAppInstallPrefix    = "github-install:"
)

// HostedApp is SuperPlane Cloud's public GitHub App. The process holds the
// credentials. Organization integrations reference a global installation.
type HostedApp struct {
	ID            int64
	Slug          string
	PrivateKey    string
	WebhookSecret string
}

type HostedAppBinding struct {
	App           HostedApp
	Installation  *models.VCSProviderInstallation
	ID            int64
	RepositoryIDs []int64
}

type transactionalDB interface {
	DB() *gorm.DB
}

// SetupDB reads integration bindings and policy in the transaction that publishes the canvas.
func SetupDB(httpCtx core.HTTPContext) *gorm.DB {
	if holder, ok := httpCtx.(transactionalDB); ok {
		if db := holder.DB(); db != nil {
			return db
		}
	}
	return database.Conn()
}

func ResolveHostedAppBinding(ctx core.IntegrationContext) (*HostedAppBinding, error) {
	return resolveHostedAppBinding(database.Conn(), ctx, models.ListVCSProviderBindingRepositories)
}

// ResolveHostedAppTaskBinding excludes source-only repositories from runner
// credentials while retaining task and context repository access.
func ResolveHostedAppTaskBinding(ctx core.IntegrationContext) (*HostedAppBinding, error) {
	return resolveHostedAppBinding(database.Conn(), ctx, models.ListVCSProviderBindingTaskRepositories)
}

func resolveHostedAppBinding(
	tx *gorm.DB,
	ctx core.IntegrationContext,
	listRepositories func(*gorm.DB, uuid.UUID) ([]models.VCSProviderRepository, error),
) (*HostedAppBinding, error) {
	binding, err := models.FindVCSProviderIntegrationBinding(tx, ctx.ID())
	if err != nil {
		return nil, fmt.Errorf("failed to find global GitHub App binding: %w", err)
	}
	if binding.Provider != models.ProviderGitHub {
		return nil, fmt.Errorf("hosted GitHub integration has provider %q", binding.Provider)
	}
	installation, err := models.FindVCSProviderInstallation(tx, binding.Provider, binding.InstallationID)
	if err != nil {
		return nil, fmt.Errorf("failed to find global GitHub App installation: %w", err)
	}
	if installation.SuspendedAt != nil {
		return nil, fmt.Errorf("global GitHub App installation is suspended")
	}
	repositories, err := listRepositories(tx, ctx.ID())
	if err != nil {
		return nil, fmt.Errorf("failed to list repositories granted to the GitHub App binding: %w", err)
	}
	repositoryIDs := make([]int64, 0, len(repositories))
	for _, repository := range repositories {
		repositoryIDs = append(repositoryIDs, repository.RepositoryID)
	}
	contextRepositoryIDs, err := bindingContextRepositoryIDs(tx, binding)
	if err != nil {
		return nil, err
	}
	for _, repositoryID := range contextRepositoryIDs {
		if !slices.Contains(repositoryIDs, repositoryID) {
			repositoryIDs = append(repositoryIDs, repositoryID)
		}
	}
	if len(repositoryIDs) == 0 {
		return nil, fmt.Errorf("hosted GitHub integration has no granted repositories")
	}
	app, ok := ResolveHostedApp(context.Background())
	if !ok {
		return nil, fmt.Errorf("hosted GitHub App is not configured")
	}
	return &HostedAppBinding{
		App:           app,
		Installation:  installation,
		ID:            binding.InstallationID,
		RepositoryIDs: repositoryIDs,
	}, nil
}

// bindingContextRepositoryIDs adds the workspace context repositories to the
// token. Saved grants can miss them: connections from before agents changed
// context repositories, and names that the catalog learns after the last
// grant sync. A name missing from the catalog schedules an installation
// refresh, so a later run can include it.
func bindingContextRepositoryIDs(tx *gorm.DB, binding *models.VCSProviderIntegrationBinding) ([]int64, error) {
	repositoryIDs, missing, err := models.MatchBindingContextRepositoryIDs(tx, binding.IntegrationID, binding.InstallationID)
	if err != nil {
		return nil, fmt.Errorf("failed to match context repositories: %w", err)
	}
	if len(missing) == 0 {
		return repositoryIDs, nil
	}
	if err := models.EnqueueVCSProviderInstallationReconciliation(
		tx,
		models.ProviderGitHub,
		binding.InstallationID,
		binding.OrganizationID,
		time.Now(),
	); err != nil {
		log.WithError(err).Warnf("failed to refresh GitHub installation %d for context repositories", binding.InstallationID)
	}
	return repositoryIDs, nil
}

func RestrictHostedAppTransport(transport *ghinstallation.Transport, repositoryIDs []int64) error {
	if transport == nil {
		return fmt.Errorf("GitHub App transport is required")
	}
	if len(repositoryIDs) == 0 {
		return fmt.Errorf("hosted GitHub integration has no granted repositories")
	}
	transport.InstallationTokenOptions = &githubauth.InstallationTokenOptions{
		RepositoryIDs: append([]int64(nil), repositoryIDs...),
	}
	return nil
}

// HostedAppFromEnv returns the public GitHub App from process environment.
func HostedAppFromEnv() (HostedApp, bool) {
	return hostedAppFromConfig(config.LoadGitHubHostedAppConfig())
}

// ResolveHostedApp returns the public GitHub App for this request. Environment
// wins. Self-host falls back to the installation row after first-run create.
func ResolveHostedApp(ctx context.Context) (HostedApp, bool) {
	cfg, err := githubapp.ResolveProcess(ctx)
	if err != nil {
		return HostedApp{}, false
	}
	return hostedAppFromConfig(cfg)
}

func HostedAppConfigured() bool {
	_, ok := ResolveHostedApp(context.Background())
	return ok
}

func hostedAppFromConfig(cfg config.GitHubHostedAppConfig) (HostedApp, bool) {
	if !cfg.Enabled() {
		return HostedApp{}, false
	}
	return HostedApp{
		ID:            cfg.ID,
		Slug:          cfg.Slug,
		PrivateKey:    cfg.PrivateKey,
		WebhookSecret: cfg.WebhookSecret,
	}, true
}

func HostedAppInstallURL(slug, state string) string {
	return DotCom().InstallAppURL(slug, state)
}

func SignHostedAppInstallState(secret string, organizationID uuid.UUID) (string, error) {
	return SignWorkspaceInstallState(secret, WorkspaceInstallState{OrganizationID: organizationID})
}

type WorkspaceInstallState struct {
	OrganizationID uuid.UUID
	OnboardingID   uuid.UUID
	GrantAccess    bool
}

func SignWorkspaceInstallState(secret string, state WorkspaceInstallState) (string, error) {
	if strings.TrimSpace(secret) == "" {
		return "", errors.New("GitHub App setup state secret is required")
	}
	if state.OrganizationID == uuid.Nil {
		return "", errors.New("organization id is required")
	}

	claims := map[string]string{
		"sub":    state.OrganizationID.String(),
		"intent": hostedAppInstallIntent,
		"jti":    uuid.NewString(),
	}
	if state.OnboardingID != uuid.Nil {
		claims["onboarding"] = state.OnboardingID.String()
		if state.GrantAccess {
			claims["grant"] = "1"
		}
	}
	token, err := jwt.NewSigner(secret).GenerateWithClaims(hostedAppInstallStateTTL, claims)
	if err != nil {
		return "", fmt.Errorf("sign GitHub App setup state: %w", err)
	}
	return hostedAppInstallPrefix + token, nil
}

func VerifyHostedAppInstallState(secret, state string) (uuid.UUID, error) {
	verified, err := VerifyWorkspaceInstallState(secret, state)
	return verified.OrganizationID, err
}

func VerifyWorkspaceInstallState(secret, state string) (WorkspaceInstallState, error) {
	if strings.TrimSpace(secret) == "" {
		return WorkspaceInstallState{}, errors.New("GitHub App setup state secret is required")
	}
	token, ok := strings.CutPrefix(strings.TrimSpace(state), hostedAppInstallPrefix)
	if !ok {
		return WorkspaceInstallState{}, errors.New("invalid GitHub App setup state")
	}

	claims, err := jwt.NewSigner(secret).ValidateAndGetClaims(token)
	if err != nil {
		return WorkspaceInstallState{}, fmt.Errorf("verify GitHub App setup state: %w", err)
	}
	intent, _ := claims["intent"].(string)
	nonce, _ := claims["jti"].(string)
	subject, _ := claims["sub"].(string)
	if intent != hostedAppInstallIntent || nonce == "" || subject == "" {
		return WorkspaceInstallState{}, errors.New("invalid GitHub App setup state claims")
	}

	organizationID, err := uuid.Parse(subject)
	if err != nil || organizationID == uuid.Nil {
		return WorkspaceInstallState{}, errors.New("invalid organization id in GitHub App setup state")
	}
	var onboardingID uuid.UUID
	if request, ok := claims["onboarding"].(string); ok {
		onboardingID, err = uuid.Parse(request)
		if err != nil {
			return WorkspaceInstallState{}, err
		}
	}
	return WorkspaceInstallState{
		OrganizationID: organizationID,
		OnboardingID:   onboardingID,
		GrantAccess:    claims["grant"] == "1",
	}, nil
}

// LegacyAppPrivateKey returns the PEM for a legacy GitHub App connection.
// Hosted connections use the process key. Customer-created apps use the
// integration secret.
func LegacyAppPrivateKey(ctx core.IntegrationContext, metadata Metadata) (string, error) {
	if metadata.HostedApp {
		app, ok := ResolveHostedApp(context.Background())
		if !ok {
			return "", fmt.Errorf("hosted GitHub App is not configured")
		}
		return app.PrivateKey, nil
	}

	return FindSecret(ctx, GitHubAppPEM)
}
