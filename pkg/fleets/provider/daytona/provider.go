// Package daytona provisions ephemeral runners through the Daytona v2 API.
package daytona

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/fleets/provider"
)

const (
	defaultAPIURL = "https://api.daytona.com"
	managerLabel  = "superplane.fleet-manager-id"
	fleetLabel    = "superplane.fleet-id"
	runnerLabel   = "superplane.runner-id"

	// Daytona queues a create that finds no free capacity, for up to a day by default.
	// The registration token of a runner expires after 10 minutes. A sandbox that starts
	// later runs for its full lifetime without a task. This limit is one minute shorter,
	// so that the runner has time to start and register.
	createTimeoutSeconds = 540
)

type Config struct {
	APIURL          string
	APIKey          string
	FleetManagerID  string
	ImageID         string
	Architecture    string
	Region          string
	LifetimeSeconds int
}

type Provider struct {
	config Config
	client http.Client
}

var _ provider.Provider = (*Provider)(nil)

func New(config Config, client *http.Client) (*Provider, error) {
	config.APIKey = strings.TrimSpace(config.APIKey)
	if config.APIKey == "" {
		return nil, errors.New("DAYTONA_API_KEY is required for Daytona fleets")
	}
	config.APIURL = strings.TrimRight(strings.TrimSpace(config.APIURL), "/")
	if config.APIURL == "" {
		config.APIURL = defaultAPIURL
	}
	endpoint, err := url.Parse(config.APIURL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" ||
		endpoint.User != nil || endpoint.ForceQuery || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, errors.New("DAYTONA_V2_API_URL must be an HTTPS URL without credentials, query, or fragment")
	}

	// Keep the project key and create body on the configured API endpoint.
	apiClient := *client
	apiClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Provider{config: config, client: apiClient}, nil
}

func (p *Provider) Name() string {
	return "daytona"
}

func (p *Provider) BuildBootstrap(request provider.RunnerBootstrap) ([]byte, error) {
	endpoint, err := url.Parse(request.RunnerAPIURL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil {
		return nil, errors.New("Daytona runners require an HTTPS Runner API URL")
	}
	if strings.TrimSpace(request.RegistrationToken) == "" {
		return nil, errors.New("runner registration token is required")
	}
	tags, err := provider.FormatRunnerTags(request.Tags)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{
		"RUNNER_API_URL":            request.RunnerAPIURL,
		"RUNNER_REGISTRATION_TOKEN": request.RegistrationToken,
		"RUNNER_TAGS":               tags,
		"TERM":                      "dumb", // Terminal escapes can hide the runner's PTY startup marker.
	})
}

type lifecyclePolicy struct {
	TimeoutSeconds    int    `json:"timeout_seconds"`
	OnTimeout         string `json:"on_timeout"`
	IdleExpirySeconds int    `json:"idle_expiry_seconds"`
}

type sandboxCreate struct {
	Image                string            `json:"image"`
	Architecture         string            `json:"cpu_arch"`
	Region               string            `json:"region_id"`
	Environment          map[string]string `json:"env"`
	Labels               map[string]string `json:"labels"`
	IdempotencyKey       string            `json:"idempotency_key"`
	LifecyclePolicy      lifecyclePolicy   `json:"lifecycle_policy"`
	CreateTimeoutSeconds int               `json:"create_timeout_seconds"`
	WaitSeconds          int               `json:"wait_seconds"`
}

type sandbox struct {
	ID        string            `json:"id"`
	Status    string            `json:"status"`
	Labels    map[string]string `json:"labels"`
	CreatedAt time.Time         `json:"created_at"`
}

func (p *Provider) Create(ctx context.Context, request provider.CreateRequest) (provider.Resource, error) {
	var environment map[string]string
	if err := json.Unmarshal(request.Bootstrap, &environment); err != nil {
		return provider.Resource{}, errors.New("invalid Daytona runner bootstrap")
	}
	body, err := json.Marshal(sandboxCreate{
		Image:          p.config.ImageID,
		Architecture:   p.config.Architecture,
		Region:         p.config.Region,
		Environment:    environment,
		IdempotencyKey: request.RunnerID,
		Labels: map[string]string{
			managerLabel: p.config.FleetManagerID,
			fleetLabel:   request.FleetID,
			runnerLabel:  request.RunnerID,
		},
		LifecyclePolicy: lifecyclePolicy{
			TimeoutSeconds:    p.config.LifetimeSeconds,
			OnTimeout:         "delete",
			IdleExpirySeconds: -1,
		},
		CreateTimeoutSeconds: createTimeoutSeconds,
	})
	if err != nil {
		return provider.Resource{}, fmt.Errorf("encode Daytona create request: %w", err)
	}

	var result sandbox
	status, err := p.request(ctx, http.MethodPost, "/sandboxes", body, &result)
	if err != nil && ctx.Err() == nil && (status == 0 || status >= 500 || status == http.StatusAccepted) {
		// Replay the same request if Daytona may have accepted it.
		result = sandbox{}
		_, err = p.request(ctx, http.MethodPost, "/sandboxes", body, &result)
	}
	if err != nil {
		return provider.Resource{}, fmt.Errorf("create Daytona sandbox: %w", err)
	}
	if result.ID == "" {
		return provider.Resource{}, errors.New("Daytona create response has no sandbox ID")
	}
	return provider.Resource{
		ID: result.ID, RunnerID: request.RunnerID, FleetID: request.FleetID,
		State: result.Status, CreatedAt: result.CreatedAt,
	}, nil
}

func (p *Provider) List(ctx context.Context, fleetID string) ([]provider.Resource, error) {
	var resources []provider.Resource
	path := "/sandboxes"
	query := url.Values{}
	seenCursors := map[string]bool{}
	for {
		var page struct {
			Sandboxes  []sandbox `json:"sandboxes"`
			NextCursor string    `json:"next_cursor"`
		}
		status, err := p.request(ctx, http.MethodGet, path+"?"+query.Encode(), nil, &page)
		if status == http.StatusGone && path == "/sandboxes" && len(seenCursors) == 0 {
			// Some Daytona deployments serve lists only through the search endpoint.
			path = "/sandboxes/search"
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("list Daytona sandboxes: %w", err)
		}
		if page.Sandboxes == nil {
			return nil, errors.New("Daytona list response has no sandboxes array")
		}
		for _, item := range page.Sandboxes {
			runnerID := item.Labels[runnerLabel]
			if item.Status == "deleted" || item.Labels[managerLabel] != p.config.FleetManagerID ||
				item.Labels[fleetLabel] != fleetID || runnerID == "" {
				continue
			}
			if item.ID == "" {
				return nil, errors.New("Daytona list response has an owned sandbox without an ID")
			}
			resources = append(resources, provider.Resource{
				ID: item.ID, RunnerID: runnerID, FleetID: fleetID,
				State: item.Status, CreatedAt: item.CreatedAt,
			})
		}
		if page.NextCursor == "" {
			return resources, nil
		}
		if seenCursors[page.NextCursor] {
			return nil, errors.New("Daytona list pagination cursor repeated")
		}
		seenCursors[page.NextCursor] = true
		query.Set("cursor", page.NextCursor)
	}
}

func (p *Provider) Delete(ctx context.Context, resource provider.Resource) error {
	if resource.State == "deleting" {
		return nil
	}
	if resource.ID == "" {
		return errors.New("Daytona sandbox ID is required for deletion")
	}
	status, err := p.request(ctx, http.MethodDelete, "/sandboxes/"+url.PathEscape(resource.ID), nil, nil)
	if err != nil && status != http.StatusNotFound {
		return fmt.Errorf("delete Daytona sandbox: %w", err)
	}
	return nil
}

func (p *Provider) request(ctx context.Context, method, path string, body []byte, result any) (int, error) {
	request, err := http.NewRequestWithContext(ctx, method, p.config.APIURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+p.config.APIKey)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := p.client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		// Error bodies can contain create parameters, including the registration token.
		return response.StatusCode, fmt.Errorf("Daytona API returned HTTP %d", response.StatusCode)
	}
	if result == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return response.StatusCode, nil
	}
	if err := json.NewDecoder(response.Body).Decode(result); err != nil {
		return response.StatusCode, errors.New("invalid Daytona API response")
	}
	return response.StatusCode, nil
}
