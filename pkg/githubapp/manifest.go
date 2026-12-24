package githubapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
)

const (
	publicAppHomepageURL     = "https://superplane.com"
	githubAppCreateURL       = "https://github.com/settings/apps/new"
	githubManifestConvertFmt = "https://api.github.com/app-manifests/%s/conversions"
	createdPath              = "/api/v1/github/app/created"
	setupPath                = "/api/v1/github/app/setup"
	webhookPath              = "/api/v1/github/app/webhook"
)

// CreateForm is the GitHub App Manifest POST the browser sends to GitHub.
type CreateForm struct {
	URL    string
	Method string
	Form   map[string]string
}

type convertedApp struct {
	ID            int64  `json:"id"`
	Slug          string `json:"slug"`
	WebhookSecret string `json:"webhook_secret"`
	PEM           string `json:"pem"`
}

func CreateURL() string {
	return githubAppCreateURL
}

func CreatedPath() string {
	return createdPath
}

func PublicManifestJSON(baseURL, webhooksBaseURL string) (string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	webhooksBaseURL = strings.TrimRight(strings.TrimSpace(webhooksBaseURL), "/")
	if baseURL == "" || webhooksBaseURL == "" {
		return "", fmt.Errorf("base URL and webhooks base URL are required")
	}

	manifest := map[string]any{
		"name": "SuperPlane",
		// Public lets other GitHub accounts install this app.
		// It does not list the app in GitHub Marketplace.
		// Organization integration apps stay private.
		"public": true,
		"url":    publicAppHomepageURL,
		// GitHub's app creation form rejects email_addresses. Sign-in
		// still requests the user:email scope.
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
			"members":                     "read",
		},
		// membership, organization, team, and team_add refresh cached push access.
		// repository and create keep the catalog default branch current.
		// An app created before these events were listed must subscribe to
		// them in GitHub. The manifest applies to a new app only.
		"default_events": []string{"member", "membership", "organization", "team", "team_add", "repository", "create"},
		"setup_url":      baseURL + setupPath,
		"redirect_url":   baseURL + createdPath,
		"hook_attributes": map[string]any{
			"url": webhooksBaseURL + webhookPath,
		},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return "", fmt.Errorf("encode GitHub App manifest: %w", err)
	}
	return string(data), nil
}

func ConvertManifest(httpCtx core.HTTPContext, code string) (config.GitHubHostedAppConfig, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return config.GitHubHostedAppConfig{}, fmt.Errorf("GitHub App manifest code is required")
	}
	if httpCtx == nil {
		return config.GitHubHostedAppConfig{}, fmt.Errorf("HTTP client is required")
	}

	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf(githubManifestConvertFmt, url.PathEscape(code)), nil)
	if err != nil {
		return config.GitHubHostedAppConfig{}, errors.New("build GitHub App manifest conversion request: invalid request")
	}
	response, err := httpCtx.Do(req)
	if err != nil {
		return config.GitHubHostedAppConfig{}, manifestConversionIOError("send GitHub App manifest conversion request", err)
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return config.GitHubHostedAppConfig{}, fmt.Errorf("convert GitHub App manifest: GitHub returned %d", response.StatusCode)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return config.GitHubHostedAppConfig{}, manifestConversionIOError("read GitHub App manifest conversion response", err)
	}

	var app convertedApp
	if err := json.Unmarshal(body, &app); err != nil {
		return config.GitHubHostedAppConfig{}, errors.New("decode GitHub App manifest conversion: invalid response")
	}

	cfg := config.GitHubHostedAppConfig{
		ID:            app.ID,
		Slug:          strings.TrimSpace(app.Slug),
		PrivateKey:    strings.TrimSpace(app.PEM),
		WebhookSecret: strings.TrimSpace(app.WebhookSecret),
	}
	if !cfg.Enabled() {
		return config.GitHubHostedAppConfig{}, fmt.Errorf("GitHub App manifest conversion is incomplete")
	}
	return cfg, nil
}

func manifestConversionIOError(stage string, err error) error {
	// The original error can contain the conversion URL, including the setup code.
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return errors.New(stage + ": timed out")
	}
	return errors.New(stage + ": I/O failure")
}
