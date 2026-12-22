package adminclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

const maxResponseBytes = 4 << 20

var organizationSlugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

type Client struct {
	organizationID string
	baseURL        *url.URL
	token          string
	httpClient     *http.Client
}

type HTTPError struct {
	StatusCode int
	Body       string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("fleet API returned %d: %s", e.StatusCode, e.Body)
}

func IsStatus(err error, status int) bool {
	var httpErr *HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode == status
}

func New(baseURL, apiToken string, httpClient *http.Client) (*Client, error) {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return nil, fmt.Errorf("parse SuperPlane URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("SuperPlane URL must use http or https")
	}
	if parsed.Host == "" {
		return nil, fmt.Errorf("SuperPlane URL must include a host")
	}
	token := strings.TrimSpace(apiToken)
	if token == "" {
		return nil, fmt.Errorf("API token is required")
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return &Client{baseURL: parsed, token: token, httpClient: httpClient}, nil
}

// NewOrganization resolves a slug or UUID before restricting all fleet operations.
func NewOrganization(ctx context.Context, baseURL, token, organization string, httpClient *http.Client) (*Client, error) {
	organization = strings.TrimSpace(organization)
	requestedID, parseErr := uuid.Parse(organization)
	if parseErr == nil {
		if requestedID == uuid.Nil {
			return nil, fmt.Errorf("organization must be a slug or nonzero UUID")
		}
		organization = requestedID.String()
	} else if !organizationSlugPattern.MatchString(organization) {
		return nil, fmt.Errorf("organization must be a slug or UUID")
	}
	client, err := New(baseURL, token, httpClient)
	if err != nil {
		return nil, err
	}
	client.organizationID = organization
	var response struct {
		Organization struct {
			Metadata struct {
				ID   string `json:"id"`
				Slug string `json:"slug"`
			} `json:"metadata"`
		} `json:"organization"`
	}
	if err := client.do(ctx, http.MethodGet, "/api/v1/organizations/"+organization, nil, nil, &response); err != nil {
		return nil, fmt.Errorf("resolve organization %q: %w", organization, err)
	}
	id, err := uuid.Parse(response.Organization.Metadata.ID)
	if err != nil || id == uuid.Nil {
		return nil, fmt.Errorf("organization response must include a nonzero UUID")
	}
	matches := organization == response.Organization.Metadata.Slug
	if parseErr == nil {
		matches = requestedID == id
	}
	if !matches {
		return nil, fmt.Errorf("configured organization %q does not match the token's organization", organization)
	}
	client.organizationID = id.String()
	return client, nil
}

// OrganizationID returns the resolved organization UUID, or empty for installation fleets.
func (c *Client) OrganizationID() string { return c.organizationID }

func (c *Client) ListFleets(ctx context.Context) ([]Fleet, error) {
	var response struct {
		Fleets []Fleet `json:"fleets"`
	}
	if err := c.do(ctx, http.MethodGet, c.fleetsPath(), nil, nil, &response); err != nil {
		return nil, err
	}
	return response.Fleets, nil
}

func (c *Client) DescribeFleet(ctx context.Context, fleetID string) (Fleet, error) {
	var response struct {
		Fleet Fleet `json:"fleet"`
	}
	err := c.do(ctx, http.MethodGet, c.fleetPath(fleetID), nil, nil, &response)
	return response.Fleet, err
}

func (c *Client) CreateFleet(ctx context.Context, request CreateFleetRequest) (Fleet, error) {
	var response struct {
		Fleet Fleet `json:"fleet"`
	}
	err := c.doWithRetry(ctx, http.MethodPost, c.fleetsPath(), request, &response)
	return response.Fleet, err
}

func (c *Client) UpdateFleet(ctx context.Context, fleetID string, request UpdateFleetRequest) (Fleet, error) {
	var response struct {
		Fleet Fleet `json:"fleet"`
	}
	err := c.doWithRetry(ctx, http.MethodPatch, c.fleetPath(fleetID), request, &response)
	return response.Fleet, err
}

func (c *Client) GetFleetCapacity(
	ctx context.Context,
	fleetID, generation string,
	waitSeconds int,
) (Capacity, error) {
	query := url.Values{}
	if generation != "" {
		query.Set("generation", generation)
	}
	if waitSeconds > 0 {
		query.Set("waitSeconds", strconv.Itoa(waitSeconds))
	}
	var response Capacity
	err := c.do(ctx, http.MethodGet, c.fleetPath(fleetID)+"/capacity", query, nil, &response)
	return response, err
}

func (c *Client) CreateRunner(
	ctx context.Context,
	fleetID string,
	request CreateRunnerRequest,
) (CreateRunnerResponse, error) {
	if c.organizationID != "" {
		request.FleetID = fleetID
	}
	var response CreateRunnerResponse
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		err = c.do(ctx, http.MethodPost, c.runnersPath(fleetID), nil, request, &response)
		if err == nil || !retryable(err) || ctx.Err() != nil {
			return response, err
		}
	}
	return response, err
}

func (c *Client) ListRunners(
	ctx context.Context,
	fleetID string,
	states []string,
	limit int,
) ([]Runner, error) {
	page, err := c.ListRunnersPage(ctx, fleetID, ListRunnersRequest{States: states, Limit: limit})
	return page.Runners, err
}

func (c *Client) ListRunnersPage(
	ctx context.Context,
	fleetID string,
	request ListRunnersRequest,
) (RunnerListPage, error) {
	query := c.runnerQuery(fleetID, listQuery(request.States, request.Limit))
	if request.AfterID != "" {
		query.Set("afterId", request.AfterID)
	}
	var response RunnerListPage
	if err := c.do(ctx, http.MethodGet, c.runnersPath(fleetID), query, nil, &response); err != nil {
		return RunnerListPage{}, err
	}
	return response, nil
}

func (c *Client) DescribeRunner(ctx context.Context, fleetID, runnerID string) (Runner, error) {
	var response struct {
		Runner Runner `json:"runner"`
	}
	path := c.runnersPath(fleetID) + "/" + url.PathEscape(strings.TrimSpace(runnerID))
	err := c.do(ctx, http.MethodGet, path, c.runnerQuery(fleetID, nil), nil, &response)
	return response.Runner, err
}

func (c *Client) MarkRunnerProviderDeleted(ctx context.Context, fleetID, runnerID string, request ProviderDeletionRequest) (Runner, error) {
	if c.organizationID != "" {
		request.FleetID = fleetID
	}
	var response struct {
		Runner Runner `json:"runner"`
	}
	path := c.runnersPath(fleetID) + "/" + url.PathEscape(strings.TrimSpace(runnerID)) + ":provider-deleted"
	err := c.do(ctx, http.MethodPost, path, nil, request, &response)
	return response.Runner, err
}

func (c *Client) DeleteRunner(ctx context.Context, fleetID, runnerID string, states []string) (Runner, error) {
	var response struct {
		Runner Runner `json:"runner"`
	}
	path := c.runnersPath(fleetID) + "/" + url.PathEscape(strings.TrimSpace(runnerID))
	query := c.runnerQuery(fleetID, listQuery(states, 0))
	err := c.do(ctx, http.MethodDelete, path, query, nil, &response)
	return response.Runner, err
}

func (c *Client) do(
	ctx context.Context,
	method, path string,
	query url.Values,
	requestBody any,
	responseBody any,
) error {
	var body io.Reader
	if requestBody != nil {
		encoded, err := json.Marshal(requestBody)
		if err != nil {
			return fmt.Errorf("encode fleet API request: %w", err)
		}
		body = bytes.NewReader(encoded)
	}

	endpoint := *c.baseURL
	endpoint.Path += path
	endpoint.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return fmt.Errorf("build fleet API request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	if c.organizationID != "" {
		request.Header.Set("X-Organization-Id", c.organizationID)
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	if requestBody != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	response, err := c.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("call fleet API: %w", err)
	}
	defer response.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read fleet API response: %w", err)
	}
	if len(raw) > maxResponseBytes {
		return fmt.Errorf("fleet API response exceeds %d bytes", maxResponseBytes)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return &HTTPError{
			StatusCode: response.StatusCode,
			Body:       strings.TrimSpace(string(raw)),
		}
	}
	if responseBody == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, responseBody); err != nil {
		return fmt.Errorf("decode fleet API response: %w", err)
	}
	return nil
}

func (c *Client) doWithRetry(
	ctx context.Context,
	method, path string,
	requestBody any,
	responseBody any,
) error {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		err = c.do(ctx, method, path, nil, requestBody, responseBody)
		if err == nil || !retryable(err) || ctx.Err() != nil {
			return err
		}
	}
	return err
}

func (c *Client) fleetsPath() string {
	if c.organizationID != "" {
		return "/api/v1/organizations/" + c.organizationID + "/fleets"
	}
	return "/admin/api/installation/fleets"
}

func (c *Client) fleetPath(fleetID string) string {
	return c.fleetsPath() + "/" + url.PathEscape(strings.TrimSpace(fleetID))
}

func (c *Client) runnersPath(fleetID string) string {
	if c.organizationID != "" {
		return "/api/v1/organizations/" + c.organizationID + "/runners"
	}
	return c.fleetPath(fleetID) + "/runners"
}

func (c *Client) runnerQuery(fleetID string, query url.Values) url.Values {
	if c.organizationID == "" {
		return query
	}
	if query == nil {
		query = url.Values{}
	}
	query.Set("fleetId", fleetID)
	return query
}

func listQuery(states []string, limit int) url.Values {
	query := url.Values{}
	for _, state := range states {
		if state = strings.TrimSpace(state); state != "" {
			query.Add("states", state)
		}
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	return query
}

func retryable(err error) bool {
	var httpErr *HTTPError
	return !errors.As(err, &httpErr) || httpErr.StatusCode >= http.StatusInternalServerError
}
