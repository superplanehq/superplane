package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/openapi_client"
)

const organizationHeader = "x-organization-id"

type ClientConfig struct {
	BaseURL  string
	APIToken string

	// OrganizationID is the organization that a browser sign-in credential
	// targets. The server checks membership on each request.
	OrganizationID string

	HTTPClient *http.Client
	credential *ConfigContext
}

// methodSafeRedirectPolicy returns a CheckRedirect function that rejects
// redirects which would change the HTTP method (e.g., 301/302 on POST),
// as this silently converts mutating requests into GETs, dropping the body.
func methodSafeRedirectPolicy() func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		if len(via) > 0 && req.Method != via[0].Method {
			return fmt.Errorf(
				"refusing to follow redirect that changes method from %s to %s (original URL: %s, redirect target: %s) — if you are using an http:// URL, try https:// instead",
				via[0].Method, req.Method, via[0].URL, req.URL,
			)
		}
		return nil
	}
}

func NewClientConfig() *ClientConfig {
	config := &ClientConfig{
		BaseURL:        GetAPIURL(),
		OrganizationID: deviceOrganizationID(),
		HTTPClient: &http.Client{
			Timeout:       time.Second * 30,
			CheckRedirect: methodSafeRedirectPolicy(),
		},
	}
	if _, environment := GetEnvironmentContext(); !environment {
		if selected, ok := GetCurrentContext(); ok && selected.credentialType() == deviceCredential {
			config.credential = &selected
			return config
		}
	}
	config.APIToken = GetAPIToken()
	return config
}

func NewAPIClient(config *ClientConfig) *openapi_client.APIClient {
	apiConfig := openapi_client.NewConfiguration()

	apiConfig.Servers = openapi_client.ServerConfigurations{
		{
			URL: config.BaseURL,
		},
	}

	if config.APIToken != "" {
		apiConfig.DefaultHeader["Authorization"] = "Bearer " + config.APIToken
	}

	if config.OrganizationID != "" {
		apiConfig.DefaultHeader[organizationHeader] = config.OrganizationID
	}

	if config.HTTPClient != nil {
		apiConfig.HTTPClient = config.HTTPClient
	}
	if config.credential != nil {
		original := apiConfig.HTTPClient
		if original == nil {
			original = http.DefaultClient
		}
		httpClient := *original
		transport := httpClient.Transport
		if transport == nil {
			transport = http.DefaultTransport
		}
		httpClient.Transport = deviceAPITransport{credential: *config.credential, next: transport}
		apiConfig.HTTPClient = &httpClient
	}

	return openapi_client.NewAPIClient(apiConfig)
}

type deviceAPITransport struct {
	credential ConfigContext
	next       http.RoundTripper
}

func (t deviceAPITransport) RoundTrip(request *http.Request) (*http.Response, error) {
	installation, err := url.Parse(t.credential.URL)
	if err != nil || installation.Scheme != request.URL.Scheme || !strings.EqualFold(installation.Host, request.URL.Host) {
		return rejectDeviceAPIRequest(request, fmt.Errorf("the request does not target the signed-in SuperPlane installation"))
	}
	token, err := t.credential.resolveCredential(request.Context())
	if err != nil {
		return rejectDeviceAPIRequest(request, err)
	}
	authorized := request.Clone(request.Context())
	authorized.Header.Set("Authorization", "Bearer "+token)
	response, err := t.next.RoundTrip(authorized)
	if err != nil || response.StatusCode != http.StatusUnauthorized {
		return response, err
	}
	return explainDeviceRejection(response)
}

// explainDeviceRejection keeps the HTTP 401, so callers can tell a rejected
// sign-in from a network failure. It replaces the body with sign-in guidance.
func explainDeviceRejection(response *http.Response) (*http.Response, error) {
	response.Body.Close()
	rejection := &cliAuthError{status: response.StatusCode, code: "sign_in_required"}
	if response.Header.Get("X-SuperPlane-SSO-Start") != "" {
		rejection.code = "sso_required"
	}
	body, err := json.Marshal(map[string]string{"message": rejection.Error()})
	if err != nil {
		return nil, err
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	response.ContentLength = int64(len(body))
	response.Header.Set("Content-Type", "application/json")
	response.Header.Del("Content-Length")
	response.Header.Del("Content-Encoding")
	return response, nil
}

func rejectDeviceAPIRequest(request *http.Request, err error) (*http.Response, error) {
	if request.Body != nil {
		request.Body.Close()
	}
	return nil, err
}

func DefaultClient() *openapi_client.APIClient {
	return NewAPIClient(NewClientConfig())
}
