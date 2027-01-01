package github

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"text/template"
	"time"

	jwt "github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	manifestAttemptTTL      = 30 * time.Minute
	manifestClaimTTL        = time.Minute
	manifestExchangeTimeout = 10 * time.Second
	manifestRejectedMessage = "GitHub App setup could not be completed."
	manifestRestartMessage  = "This GitHub App setup is no longer valid. Start again from the integration page. If you created a GitHub App during this setup, delete it in GitHub."
)

var (
	errManifestRejected = errors.New("manifest setup rejected")
	errManifestRestart  = errors.New("manifest setup must restart")
	manifestAppSlug     = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
)

type manifestCallbackKey struct{}

type manifestCallbackAccess struct {
	accountID      uuid.UUID
	integrationID  uuid.UUID
	forTransaction func(*gorm.DB, *models.Integration) core.IntegrationContext
}

// WithManifestCallbackAccess is called by the public route after browser and
// organization authorization. The transaction gets a fresh integration context.
func WithManifestCallbackAccess(ctx context.Context, accountID, integrationID uuid.UUID, forTransaction func(*gorm.DB, *models.Integration) core.IntegrationContext) context.Context {
	return context.WithValue(ctx, manifestCallbackKey{}, manifestCallbackAccess{accountID, integrationID, forTransaction})
}

func manifestSetupTransaction(httpCtx core.HTTPContext) (*gorm.DB, error) {
	bound, ok := httpCtx.(interface{ DB() *gorm.DB })
	if !ok || bound.DB() == nil {
		return nil, errors.New("GitHub App setup requires a transaction")
	}
	return bound.DB(), nil
}

func startManifestAttempt(tx *gorm.DB, integrationID, accountID uuid.UUID) (string, error) {
	state, err := crypto.Base64String(32)
	if err != nil {
		return "", err
	}
	attempt := models.GitHubAppManifestAttempt{
		IntegrationID: integrationID,
		AccountID:     accountID,
		CreationState: state,
		ExpiresAt:     time.Now().Add(manifestAttemptTTL),
	}
	return state, attempt.Replace(tx)
}

// PendingLegacyManifestConfiguration returns the configuration for an unfinished legacy GitHub App creation.
func PendingLegacyManifestConfiguration(instance *models.Integration, integration core.IntegrationContext) (Configuration, bool) {
	if instance.AppName != "github" || !instance.IsLegacy() || instance.State == models.IntegrationStateReady {
		return Configuration{}, false
	}
	var config Configuration
	var metadata common.Metadata
	if mapstructure.Decode(instance.Configuration.Data(), &config) != nil || mapstructure.Decode(integration.GetMetadata(), &metadata) != nil {
		return Configuration{}, false
	}
	host, err := common.ParseHost(config.Host)
	return config, err == nil && host.IsDotCom() && !metadata.HostedApp && metadata.InstallationID == "" &&
		!gitHubAppAlreadyCreated(core.HTTPRequestContext{Integration: integration})
}

// CheckLegacyManifestEligibility checks whether the organization can use legacy App creation for this configuration.
func CheckLegacyManifestEligibility(httpCtx core.HTTPContext, orgID string, config Configuration) error {
	if !config.PrivateApp && UseHostedApp(httpCtx, orgID) {
		return grpcerrors.FailedPrecondition(nil, "select a repository from the global GitHub App catalog")
	}
	return nil
}

// RestartLegacyManifestSetup replaces the form while the caller holds the integration lock.
func (g *GitHub) RestartLegacyManifestSetup(tx *gorm.DB, instance *models.Integration, ctx core.SyncContext) error {
	if err := requireManifestBrowser(ctx.BrowserAccountID); err != nil {
		return err
	}
	config, pending := PendingLegacyManifestConfiguration(instance, ctx.Integration)
	if !pending {
		return grpcerrors.FailedPrecondition(nil, "This integration does not have a pending GitHub App setup.")
	}
	if err := CheckLegacyManifestEligibility(ctx.HTTP, ctx.OrganizationID, config); err != nil {
		return err
	}
	attempt, err := models.FindGitHubAppManifestAttempt(tx, instance.ID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil && attempt.ClaimUntil != nil && attempt.ClaimUntil.After(time.Now()) {
		return grpcerrors.Conflict(nil, "GitHub App setup is in progress. Wait a moment and try again.")
	}
	return g.startLegacyManifestSetup(tx, ctx, config)
}

func (g *GitHub) afterAppCreation(ctx core.HTTPRequestContext) {
	requestCtx := ctx.Request.Context()
	access, ok := requestCtx.Value(manifestCallbackKey{}).(manifestCallbackAccess)
	if !ok || access.accountID == uuid.Nil || access.integrationID != ctx.Integration.ID() || access.forTransaction == nil {
		http.Error(ctx.Response, manifestRejectedMessage, http.StatusForbidden)
		return
	}

	query := ctx.Request.URL.Query()
	state, code := query.Get("state"), query.Get("code")
	orgID, err := uuid.Parse(ctx.OrganizationID)
	if err != nil {
		http.Error(ctx.Response, manifestRejectedMessage, http.StatusBadRequest)
		return
	}
	claim, err := uuid.NewRandom()
	if err != nil {
		http.Error(ctx.Response, manifestRejectedMessage, http.StatusInternalServerError)
		return
	}

	db := database.DB(requestCtx)
	var host common.Host
	var enterpriseErr error
	err = db.Transaction(func(tx *gorm.DB) error {
		instance, integration, err := access.loadIntegration(tx, orgID)
		if err != nil {
			return err
		}
		attempt, err := access.findLiveAttempt(tx, state)
		if err != nil {
			return err
		}
		if strings.TrimSpace(code) == "" || !manifestCreationPhase(instance, integration) ||
			(attempt.ClaimUntil != nil && attempt.ClaimUntil.After(time.Now())) {
			return errManifestRejected
		}
		host = common.HostFromIntegration(integration)
		if enterpriseErr = authorizeGitHubEnterpriseHost(requestCtx, tx, orgID, host); enterpriseErr != nil {
			return enterpriseErr
		}
		return attempt.Claim(tx, claim, time.Now().Add(manifestClaimTTL))
	})
	if enterpriseErr != nil {
		writeGitHubEnterpriseAuthorizationError(ctx.Response, enterpriseErr)
		return
	}
	if err != nil {
		writeManifestCallbackError(ctx, err)
		return
	}

	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(requestCtx), 5*time.Second)
		defer cancel()
		if err := models.ReleaseGitHubAppManifestClaim(database.DB(cleanupCtx), access.integrationID, claim); err != nil {
			ctx.Logger.Error("Failed to release GitHub App manifest claim")
		}
	}()

	exchangeCtx, cancel := context.WithTimeout(requestCtx, manifestExchangeTimeout)
	app, err := g.createAppFromManifest(exchangeCtx, ctx.HTTP, host, code)
	cancel()
	if err != nil {
		ctx.Logger.Warn(err.Error())
		http.Error(ctx.Response, manifestRejectedMessage, http.StatusBadGateway)
		return
	}

	var location string
	err = db.Transaction(func(tx *gorm.DB) error {
		instance, integration, err := access.loadIntegration(tx, orgID)
		if err != nil {
			return err
		}
		attempt, err := access.findLiveAttempt(tx, state)
		if err != nil {
			return err
		}
		if attempt.ClaimToken == nil || *attempt.ClaimToken != claim || attempt.ClaimUntil == nil ||
			!attempt.ClaimUntil.After(time.Now()) || !manifestCreationPhase(instance, integration) ||
			common.HostFromIntegration(integration) != host {
			return errManifestRejected
		}

		location, err = saveManifestApp(instance, integration, app)
		if err != nil {
			return err
		}
		if _, err := instance.UpdateCallbackState(tx); err != nil {
			return err
		}
		return instance.DeleteGitHubAppManifestAttempt(tx)
	})
	if err != nil {
		writeManifestCallbackError(ctx, err)
		return
	}
	ctx.Response.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(ctx.Response, ctx.Request, location, http.StatusSeeOther)
}

func (a manifestCallbackAccess) loadIntegration(tx *gorm.DB, orgID uuid.UUID) (*models.Integration, core.IntegrationContext, error) {
	instance, err := models.LockActiveIntegration(tx, orgID, a.integrationID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, errManifestRejected
	}
	if err != nil {
		return nil, nil, err
	}
	integration := a.forTransaction(tx, instance)
	if instance.AppName != "github" || hostedGitHubApp(integration) || gitHubAppAlreadyCreated(core.HTTPRequestContext{Integration: integration}) {
		return nil, nil, errManifestRejected
	}
	return instance, integration, nil
}

func (a manifestCallbackAccess) findLiveAttempt(tx *gorm.DB, state string) (*models.GitHubAppManifestAttempt, error) {
	attempt, err := models.FindGitHubAppManifestAttempt(tx, a.integrationID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errManifestRestart
	}
	if err != nil {
		return nil, err
	}
	if state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(attempt.CreationState)) != 1 || !attempt.ExpiresAt.After(time.Now()) {
		return nil, errManifestRestart
	}
	if attempt.AccountID != a.accountID {
		return nil, errManifestRejected
	}
	return attempt, nil
}

func manifestCreationPhase(instance *models.Integration, integration core.IntegrationContext) bool {
	if instance.IsLegacy() {
		var metadata common.Metadata
		return mapstructure.Decode(integration.GetMetadata(), &metadata) == nil && metadata.InstallationID == "" &&
			common.HostFromIntegration(integration).IsDotCom() && instance.State != models.IntegrationStateReady
	}
	method, _ := integration.Properties().GetString(common.PropertyAuthMethod)
	if instance.SetupState == nil || method != common.AuthMethodApp {
		return false
	}
	step := instance.SetupState.Data().CurrentStep
	return step != nil && step.Name == SetupStepCreateApp
}

func writeManifestCallbackError(ctx core.HTTPRequestContext, err error) {
	if errors.Is(err, errManifestRestart) {
		http.Error(ctx.Response, manifestRestartMessage, http.StatusBadRequest)
		return
	}
	if errors.Is(err, errManifestRejected) {
		http.Error(ctx.Response, manifestRejectedMessage, http.StatusBadRequest)
		return
	}
	ctx.Logger.Error("Failed to save GitHub App setup")
	http.Error(ctx.Response, manifestRejectedMessage, http.StatusInternalServerError)
}

func (g *GitHub) createAppFromManifest(ctx context.Context, httpCtx core.HTTPContext, host common.Host, code string) (*GitHubAppData, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host.ManifestConversionURL(code), nil)
	if err != nil {
		return nil, errors.New("Invalid GitHub App manifest conversion request")
	}
	response, err := httpCtx.Do(req)
	if err != nil {
		// Transport errors can contain the conversion URL and its code.
		return nil, errors.New("GitHub App manifest conversion request failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("GitHub App manifest conversion returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, errors.New("Could not read GitHub App manifest conversion response")
	}
	var app GitHubAppData
	if err := json.Unmarshal(body, &app); err != nil {
		return nil, errors.New("Invalid GitHub App manifest conversion response")
	}
	if app.ID <= 0 || !manifestAppSlug.MatchString(app.Slug) || strings.TrimSpace(app.ClientID) == "" ||
		strings.TrimSpace(app.ClientSecret) == "" || strings.TrimSpace(app.WebhookSecret) == "" || strings.TrimSpace(app.PEM) == "" {
		return nil, errors.New("Incomplete or invalid GitHub App manifest conversion response")
	}
	if _, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(app.PEM)); err != nil {
		return nil, errors.New("Invalid GitHub App manifest private key")
	}
	return &app, nil
}

func saveManifestApp(instance *models.Integration, integration core.IntegrationContext, app *GitHubAppData) (string, error) {
	if instance.IsLegacy() {
		var metadata common.Metadata
		if err := mapstructure.Decode(integration.GetMetadata(), &metadata); err != nil {
			return "", err
		}
		metadata.GitHubApp = common.GitHubAppMetadata{ID: app.ID, Slug: app.Slug, ClientID: app.ClientID}
		metadata.State = ""
		for name, value := range map[string]string{
			common.GitHubAppClientSecret:  app.ClientSecret,
			common.GitHubAppWebhookSecret: app.WebhookSecret,
			common.GitHubAppPEM:           app.PEM,
		} {
			if err := integration.SetSecret(name, []byte(value)); err != nil {
				return "", err
			}
		}
		return setLegacyInstallAction(integration, metadata)
	}

	properties := integration.Properties()
	appURL, err := common.AppURL(properties, app.Slug)
	if err != nil {
		return "", err
	}
	if err := properties.CreateMany([]core.IntegrationPropertyDefinition{
		{Type: core.IntegrationPropertyTypeString, Name: common.PropertyAppID, Label: "GitHub App ID", Value: strconv.FormatInt(app.ID, 10)},
		{Type: core.IntegrationPropertyTypeString, Name: common.PropertyAppSlug, Label: "GitHub App Slug", Value: app.Slug},
		{Type: core.IntegrationPropertyTypeString, Name: common.PropertyAppURL, Label: "GitHub App URL", Value: appURL},
		{Type: core.IntegrationPropertyTypeString, Name: common.PropertyAppClientID, Label: "GitHub App Client ID", Value: app.ClientID},
	}); err != nil {
		return "", err
	}
	if err := integration.Secrets().CreateMany([]core.IntegrationSecretDefinition{
		{Name: common.SecretAppClientSecret, Label: "GitHub App Client Secret", Value: app.ClientSecret},
		{Name: common.SecretAppWebhookSecret, Label: "GitHub App Webhook Secret", Value: app.WebhookSecret},
		{Name: common.SecretAppPEM, Label: "GitHub App Private Key (PEM)", Value: app.PEM},
	}); err != nil {
		return "", err
	}
	if err := properties.Delete(common.PropertyAppState); err != nil {
		return "", err
	}
	step, err := wizardInstallStep(properties)
	if err != nil {
		return "", err
	}
	setManifestInstallStep(instance, step)
	return step.RedirectPrompt.URL, nil
}

func setLegacyInstallAction(integration core.IntegrationContext, metadata common.Metadata) (string, error) {
	if metadata.State == "" {
		state, err := crypto.Base64String(32)
		if err != nil {
			return "", err
		}
		metadata.State = state
	}
	integration.SetMetadata(metadata)
	location := privateAppInstallURL(core.HTTPRequestContext{Integration: integration}, metadata.GitHubApp.Slug, metadata.State)
	integration.NewBrowserAction(core.BrowserAction{Description: appInstallationDescription, URL: location, Method: http.MethodGet})
	return location, nil
}

// ResumeManifestInstallation restores the installation prompt for an app that
// already exists, including apps created before setup stored this prompt.
func ResumeManifestInstallation(instance *models.Integration, integration core.IntegrationContext) (bool, error) {
	if instance.IsLegacy() {
		metadata, pending := pendingLegacyApp(integration)
		if !pending {
			return false, nil
		}
		_, err := setLegacyInstallAction(integration, metadata)
		return err == nil, err
	}
	properties := integration.Properties()
	if !pendingWizardApp(properties) {
		return false, nil
	}
	step, err := wizardInstallStep(properties)
	if err != nil {
		return false, err
	}
	setManifestInstallStep(instance, step)
	return true, nil
}

func NeedsManifestInstallPrompt(instance *models.Integration, integration core.IntegrationContext) bool {
	if instance.IsLegacy() {
		metadata, pending := pendingLegacyApp(integration)
		return pending && (metadata.State == "" || instance.BrowserAction == nil || instance.BrowserAction.Data().Method != http.MethodGet)
	}
	if !pendingWizardApp(integration.Properties()) {
		return false
	}
	state, _ := integration.Properties().GetString(common.PropertyAppState)
	if state == "" || instance.SetupState == nil {
		return true
	}
	step := instance.SetupState.Data().CurrentStep
	return step == nil || step.Name != SetupStepInstallApp || step.RedirectPrompt == nil
}

func pendingLegacyApp(integration core.IntegrationContext) (common.Metadata, bool) {
	var metadata common.Metadata
	if err := mapstructure.Decode(integration.GetMetadata(), &metadata); err != nil {
		return metadata, false
	}
	return metadata, !metadata.HostedApp && metadata.GitHubApp.ID != 0 && metadata.InstallationID == ""
}

func pendingWizardApp(properties core.IntegrationPropertyStorageReader) bool {
	app, _ := properties.GetString(common.PropertyAppID)
	installation, _ := properties.GetString(common.PropertyAppInstallationID)
	return app != "" && installation == ""
}

func setManifestInstallStep(instance *models.Integration, step *core.SetupStep) {
	setup := datatypes.NewJSONType(models.SetupState{CurrentStep: step, PreviousSteps: []core.SetupStep{}})
	instance.SetupState = &setup
}

func wizardInstallStep(properties core.IntegrationPropertyStorage) (*core.SetupStep, error) {
	slug, err := properties.GetString(common.PropertyAppSlug)
	if err != nil {
		return nil, err
	}
	owner, err := properties.GetString(common.PropertyOwner)
	if err != nil {
		return nil, err
	}
	state, _ := properties.GetString(common.PropertyAppState)
	if state == "" {
		state, err = crypto.Base64String(32)
		if err != nil {
			return nil, err
		}
		if err := properties.Create(core.IntegrationPropertyDefinition{
			Name: common.PropertyAppState, Label: "GitHub App State", Type: core.IntegrationPropertyTypeString, Value: state,
		}); err != nil {
			return nil, err
		}
	}
	tmpl, err := template.New("appInstallInstructions").Parse(string(appInstallInstructionsTemplate))
	if err != nil {
		return nil, err
	}
	var instructions bytes.Buffer
	if err := tmpl.Execute(&instructions, map[string]string{"Owner": owner, "AppSlug": slug}); err != nil {
		return nil, err
	}
	return &core.SetupStep{
		Type: core.SetupStepTypeRedirectPrompt, Name: SetupStepInstallApp, Label: "Install the GitHub app",
		Instructions:   instructions.String(),
		RedirectPrompt: &core.RedirectPrompt{Method: http.MethodGet, URL: common.HostFromProperties(properties).InstallAppURLForOwner(owner, slug, state)},
	}, nil
}

func requireManifestBrowser(accountID uuid.UUID) error {
	if accountID == uuid.Nil {
		return grpcerrors.FailedPrecondition(nil, "Start GitHub App setup in a signed-in browser.")
	}
	return nil
}
