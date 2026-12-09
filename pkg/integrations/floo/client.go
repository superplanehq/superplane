package floo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/superplanehq/superplane/pkg/core"
)

// defaultBaseURL is the Floo API root. It matches the API_URL used by the
// floo-sandbox Python SDK (floo_sandbox/carrier.py, floo-sandbox 0.2.0 on
// PyPI). The sandbox REST paths below are modeled on the Daytona
// integration's REST client in this repository and still need to be
// verified against a live Floo API key.
const defaultBaseURL = "https://api.getfloo.com"

type Client struct {
	APIKey  string
	BaseURL string
	http    core.HTTPContext
}

func NewClient(httpClient core.HTTPContext, ctx core.IntegrationContext) (*Client, error) {
	if ctx == nil {
		return nil, fmt.Errorf("no app installation context")
	}

	apiKey, err := ctx.GetConfig("apiKey")
	if err != nil {
		return nil, err
	}

	baseURL := defaultBaseURL
	if customURL, err := ctx.GetConfig("baseURL"); err == nil && string(customURL) != "" {
		baseURL = string(customURL)
	}

	return &Client{
		APIKey:  string(apiKey),
		BaseURL: baseURL,
		http:    httpClient,
	}, nil
}

// Sandbox represents a Floo sandbox environment. In the floo-sandbox SDK a
// sandbox is identified by its object id and keeps its files, env and id
// between machines; State is empty when the API does not report one.
type Sandbox struct {
	ID    string `json:"id"`
	State string `json:"state,omitempty"`
}

// CreateSandboxRequest represents the request to create a sandbox. The
// fields mirror the options floo-sandbox's Sandbox.create takes: a name,
// a timeout in seconds, and environment variables.
type CreateSandboxRequest struct {
	Name    string            `json:"name,omitempty"`
	Timeout int               `json:"timeout,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

type PaginatedSandboxes struct {
	Items []Sandbox `json:"items"`
}

// ListSandboxes lists available sandboxes
func (c *Client) ListSandboxes() ([]Sandbox, error) {
	responseBody, err := c.execRequest(http.MethodGet, c.BaseURL+"/sandboxes", nil)
	if err != nil {
		return nil, err
	}

	// The API may return either a plain array or a paginated object.
	var sandboxes []Sandbox
	if err := json.Unmarshal(responseBody, &sandboxes); err == nil {
		return sandboxes, nil
	}

	var paginated PaginatedSandboxes
	if err := json.Unmarshal(responseBody, &paginated); err != nil {
		return nil, fmt.Errorf("failed to unmarshal sandboxes response: %v", err)
	}

	return paginated.Items, nil
}

// Verify checks if the API key is valid by listing sandboxes
func (c *Client) Verify() error {
	_, err := c.execRequest(http.MethodGet, c.BaseURL+"/sandboxes", nil)
	return err
}

// CreateSandbox creates a new sandbox environment
func (c *Client) CreateSandbox(req *CreateSandboxRequest) (*Sandbox, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %v", err)
	}

	responseBody, err := c.execRequest(http.MethodPost, c.BaseURL+"/sandboxes", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	var sandbox Sandbox
	if err := json.Unmarshal(responseBody, &sandbox); err != nil {
		return nil, fmt.Errorf("failed to unmarshal sandbox response: %v", err)
	}

	return &sandbox, nil
}

// GetSandbox retrieves the current state of a sandbox
func (c *Client) GetSandbox(sandboxID string) (*Sandbox, error) {
	url := fmt.Sprintf("%s/sandboxes/%s", c.BaseURL, sandboxID)
	responseBody, err := c.execRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	var sandbox Sandbox
	if err := json.Unmarshal(responseBody, &sandbox); err != nil {
		return nil, fmt.Errorf("failed to unmarshal sandbox response: %v", err)
	}

	return &sandbox, nil
}

// DeleteSandbox deletes a sandbox (Sandbox.terminate in floo-sandbox)
func (c *Client) DeleteSandbox(sandboxID string) error {
	url := fmt.Sprintf("%s/sandboxes/%s", c.BaseURL, sandboxID)
	_, err := c.execRequest(http.MethodDelete, url, nil)
	return err
}

// APIError represents an error response from the Floo API
type APIError struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func (c *Client) execRequest(method, url string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, fmt.Errorf("failed to build request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)

	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %v", err)
	}
	defer res.Body.Close()

	responseBody, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %v", err)
	}

	// 204 No Content is valid for DELETE
	if res.StatusCode == http.StatusNoContent {
		return nil, nil
	}

	if res.StatusCode < http.StatusOK || res.StatusCode >= http.StatusMultipleChoices {
		// Try to parse error response for a cleaner message
		var apiErr APIError
		if json.Unmarshal(responseBody, &apiErr) == nil && apiErr.Message != "" {
			return nil, fmt.Errorf("API error (%d): %s", res.StatusCode, apiErr.Message)
		}
		return nil, fmt.Errorf("API error (%d)", res.StatusCode)
	}

	return responseBody, nil
}
