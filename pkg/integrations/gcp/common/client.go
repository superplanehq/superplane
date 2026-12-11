package common

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/idtoken"
	"google.golang.org/api/option"
)

const defaultComputeBaseURL = "https://compute.googleapis.com/compute/v1"

type Client struct {
	creds     *google.Credentials
	http      core.HTTPContext
	projectID string
	baseURL   string
}

func NewClient(httpClient core.HTTPContext, integration core.IntegrationContext) (*Client, error) {
	if integration == nil {
		return nil, fmt.Errorf("integration context is required")
	}

	creds, err := CredentialsFromIntegration(integration)
	if err != nil {
		return nil, fmt.Errorf("failed to get GCP credentials: %w", err)
	}

	meta := integration.GetMetadata()
	if meta == nil {
		return nil, fmt.Errorf("integration metadata missing")
	}
	var m Metadata
	if err := mapstructure.Decode(meta, &m); err != nil {
		return nil, fmt.Errorf("invalid integration metadata: %w", err)
	}
	projectID := strings.TrimSpace(m.ProjectID)
	if projectID == "" {
		return nil, fmt.Errorf("integration metadata has no project ID")
	}

	return &Client{
		creds:     creds,
		http:      httpClient,
		projectID: projectID,
		baseURL:   defaultComputeBaseURL,
	}, nil
}

func (c *Client) ProjectID() string {
	return c.projectID
}

func (c *Client) BaseURL() string {
	return c.baseURL
}

func (c *Client) ExecRequest(ctx context.Context, method, url string, body io.Reader) ([]byte, error) {
	token, err := c.creds.TokenSource.Token()
	if err != nil {
		return nil, fmt.Errorf("failed to get GCP access token: %w", err)
	}

	return c.execAuthenticated(ctx, method, url, body, "Authorization", token.AccessToken)
}

// InvokeCloudRun sends an audience-bound identity token instead of an OAuth
// access token. The target service can read the Authorization header.
func (c *Client) InvokeCloudRun(ctx context.Context, integration core.IntegrationContext, endpoint string, body any) ([]byte, error) {
	secrets, err := integration.GetSecrets()
	if err != nil {
		return nil, err
	}
	if AuthMethodFromMetadata(integration.GetMetadata()) == AuthMethodWIF {
		return nil, &core.ActionInputError{Err: fmt.Errorf("Cloud Run invocation requires a service account key connection")}
	}
	key := FindSecretValue(secrets, SecretNameServiceAccountKey)
	var credential struct {
		TokenURI string `json:"token_uri"`
	}
	if json.Unmarshal(key, &credential) != nil || credential.TokenURI != "https://oauth2.googleapis.com/token" {
		return nil, fmt.Errorf("the service account key has an unsupported token endpoint")
	}
	audience := strings.TrimSuffix(endpoint, "/")
	source, err := idtoken.NewTokenSource(ctx, audience, idtoken.WithAuthCredentialsJSON(option.ServiceAccount, key))
	if err != nil {
		return nil, err
	}
	token, err := source.Token()
	if err != nil {
		return nil, err
	}
	payload, err := marshalRequestBody(body)
	if err != nil {
		return nil, err
	}
	// Cloud Run strips the signature before forwarding this header to user code.
	return c.execAuthenticated(ctx, http.MethodPost, endpoint, payload, "X-Serverless-Authorization", token.AccessToken)
}

func (c *Client) execAuthenticated(ctx context.Context, method, url string, body io.Reader, header, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, fmt.Errorf("failed to build request: %w", err)
	}
	req.Header.Set(header, "Bearer "+token)
	if header == "X-Serverless-Authorization" {
		req = core.WithoutHTTPRedirects(req)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer res.Body.Close()

	responseBody, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	if res.StatusCode < http.StatusOK || res.StatusCode >= http.StatusMultipleChoices {
		return nil, ParseGCPError(res.StatusCode, responseBody)
	}
	return responseBody, nil
}

func (c *Client) Get(ctx context.Context, path string) ([]byte, error) {
	path = strings.TrimPrefix(path, "/")
	url := strings.TrimSuffix(c.baseURL, "/") + "/" + path
	return c.ExecRequest(ctx, http.MethodGet, url, nil)
}

func (c *Client) GetURL(ctx context.Context, fullURL string) ([]byte, error) {
	return c.ExecRequest(ctx, http.MethodGet, fullURL, nil)
}

func marshalRequestBody(body any) (io.Reader, error) {
	if body == nil {
		return nil, nil
	}

	b, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request body: %w", err)
	}

	return bytes.NewReader(b), nil
}

func (c *Client) Post(ctx context.Context, path string, body any) ([]byte, error) {
	path = strings.TrimPrefix(path, "/")
	url := strings.TrimSuffix(c.baseURL, "/") + "/" + path
	bodyReader, err := marshalRequestBody(body)
	if err != nil {
		return nil, err
	}
	return c.ExecRequest(ctx, http.MethodPost, url, bodyReader)
}

func (c *Client) PostURL(ctx context.Context, fullURL string, body any) ([]byte, error) {
	bodyReader, err := marshalRequestBody(body)
	if err != nil {
		return nil, err
	}
	return c.ExecRequest(ctx, http.MethodPost, fullURL, bodyReader)
}

func (c *Client) Patch(ctx context.Context, path string, body any) ([]byte, error) {
	path = strings.TrimPrefix(path, "/")
	url := strings.TrimSuffix(c.baseURL, "/") + "/" + path
	bodyReader, err := marshalRequestBody(body)
	if err != nil {
		return nil, err
	}
	return c.ExecRequest(ctx, http.MethodPatch, url, bodyReader)
}

func (c *Client) Delete(ctx context.Context, path string) ([]byte, error) {
	path = strings.TrimPrefix(path, "/")
	url := strings.TrimSuffix(c.baseURL, "/") + "/" + path
	return c.ExecRequest(ctx, http.MethodDelete, url, nil)
}

// PatchURL issues a PATCH to a fully-qualified URL. APIs hosted on a different
// base URL than Compute (e.g. Cloud Monitoring) use the *URL helpers.
func (c *Client) PatchURL(ctx context.Context, fullURL string, body any) ([]byte, error) {
	bodyReader, err := marshalRequestBody(body)
	if err != nil {
		return nil, err
	}
	return c.ExecRequest(ctx, http.MethodPatch, fullURL, bodyReader)
}

// DeleteURL issues a DELETE to a fully-qualified URL.
func (c *Client) DeleteURL(ctx context.Context, fullURL string) ([]byte, error) {
	return c.ExecRequest(ctx, http.MethodDelete, fullURL, nil)
}
