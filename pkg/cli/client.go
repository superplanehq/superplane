package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/superplanehq/superplane/pkg/cliauth"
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

func clientConfigForURL(baseURL string, allowHTTPSUpgrade bool) *ClientConfig {
	installation, parseErr := url.Parse(baseURL)
	return &ClientConfig{BaseURL: baseURL, HTTPClient: &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) != 0 && !sameAPIOrigin(via[len(via)-1].URL, req.URL, allowHTTPSUpgrade) {
				return fmt.Errorf("refusing to redirect a SuperPlane API request outside the selected origin")
			}
			if parseErr != nil || !withinInstallationPath(installation, req.URL) {
				return fmt.Errorf("refusing to redirect a SuperPlane API request outside the selected installation")
			}
			if err := methodSafeRedirectPolicy()(req, via); err != nil {
				return err
			}
			if req.Method != http.MethodGet && req.Method != http.MethodHead {
				// Keep legacy HTTP sign-ins working when only the scheme changes.
				if len(via) != 1 || via[0].URL.Scheme != "http" || req.URL.Scheme != "https" ||
					via[0].URL.EscapedPath() != req.URL.EscapedPath() || via[0].URL.RawQuery != req.URL.RawQuery ||
					via[0].URL.ForceQuery != req.URL.ForceQuery || req.URL.User != nil {
					return fmt.Errorf("refusing to redirect a SuperPlane API write request; use the final installation URL")
				}
			}
			return nil
		},
	}}
}

func withinInstallationPath(installation, target *url.URL) bool {
	prefix := strings.TrimRight(installation.EscapedPath(), "/")
	if prefix == "" {
		return true
	}
	targetPath := strings.TrimRight(target.Path, "/")
	// Reject ambiguous paths before another server can interpret them.
	if strings.ContainsAny(targetPath, "\\%") || path.Clean(targetPath) != targetPath {
		return false
	}
	escaped := target.EscapedPath()
	return escaped == prefix || strings.HasPrefix(escaped, prefix+"/")
}

func sameAPIOrigin(from, to *url.URL, allowHTTPSUpgrade bool) bool {
	if from.Scheme == to.Scheme {
		return strings.EqualFold(hostWithDefaultPortOmitted(from, from.Scheme), hostWithDefaultPortOmitted(to, to.Scheme))
	}
	if !allowHTTPSUpgrade || from.Scheme != "http" || to.Scheme != "https" {
		return false
	}
	return strings.EqualFold(from.Host, to.Host) ||
		strings.EqualFold(hostWithDefaultPortOmitted(from, "http"), hostWithDefaultPortOmitted(to, "https"))
}

func NewAPIClient(config *ClientConfig) *openapi_client.APIClient {
	apiConfig := openapi_client.NewConfiguration()

	apiConfig.Servers = openapi_client.ServerConfigurations{{URL: config.BaseURL}}

	if config.APIToken != "" {
		apiConfig.DefaultHeader["Authorization"] = "Bearer " + config.APIToken
	}

	if config.OrganizationID != "" {
		apiConfig.DefaultHeader[organizationHeader] = config.OrganizationID
	}

	if config.HTTPClient != nil {
		apiConfig.HTTPClient = config.HTTPClient
	}
	if config.APIToken != "" {
		if source, err := url.Parse(config.BaseURL); err == nil && source.Scheme == "http" && !isLoopbackHost(source.Hostname()) {
			target := *source
			target.Host = hostWithDefaultPortOmitted(source, "http")
			target.Scheme = "https"
			original := apiConfig.HTTPClient
			if original == nil {
				original = http.DefaultClient
			}
			httpClient := *original
			transport := httpClient.Transport
			if transport == nil {
				transport = http.DefaultTransport
			}
			httpClient.Transport = &legacyAPITransport{source: source, target: &target, next: transport}
			apiConfig.Servers[0].URL = target.String()
			apiConfig.HTTPClient = &httpClient
		}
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

type legacyAPITransport struct {
	source, target *url.URL
	next           http.RoundTripper
	probe          sync.Once
	probeErr       error
}

func (t *legacyAPITransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Scheme != "https" || request.URL.User != nil ||
		!sameAPIOrigin(t.target, request.URL, false) || !withinInstallationPath(t.target, request.URL) {
		closeRequestBody(request)
		return nil, fmt.Errorf("the request does not target the selected HTTPS installation")
	}
	t.probe.Do(func() { t.probeErr = t.verifyUpgrade(request) })
	if t.probeErr != nil {
		closeRequestBody(request)
		return nil, t.probeErr
	}
	return t.next.RoundTrip(request)
}

func (t *legacyAPITransport) verifyUpgrade(request *http.Request) error {
	const failure = "could not verify the HTTPS upgrade for the saved SuperPlane installation; sign in using its HTTPS URL"
	source := t.source.JoinPath("api", "v1", "me")
	source.User, source.RawQuery, source.Fragment, source.ForceQuery = nil, "", "", false
	probe, err := http.NewRequestWithContext(request.Context(), http.MethodGet, source.String(), nil)
	if err != nil {
		return fmt.Errorf("%s: %w", failure, err)
	}
	response, err := t.next.RoundTrip(probe)
	if err != nil {
		return fmt.Errorf("%s: %w", failure, err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		redirect, err := source.Parse(response.Header.Get("Location"))
		if err == nil && redirect.User == nil && sameAPIOrigin(t.target, redirect, false) &&
			source.EscapedPath() == redirect.EscapedPath() && redirect.RawQuery == "" && !redirect.ForceQuery {
			return nil
		}
	}
	return errors.New(failure)
}

type deviceAPITransport struct {
	credential ConfigContext
	next       http.RoundTripper
}

func (t deviceAPITransport) RoundTrip(request *http.Request) (*http.Response, error) {
	installation, err := url.Parse(t.credential.URL)
	if err != nil || !sameAPIOrigin(installation, request.URL, false) || !withinInstallationPath(installation, request.URL) {
		closeRequestBody(request)
		return nil, fmt.Errorf("the request does not target the signed-in SuperPlane installation")
	}
	token, err := t.credential.resolveCredential(request.Context())
	if err != nil {
		closeRequestBody(request)
		var rejection *cliAuthError
		if !errors.As(err, &rejection) || rejection.status != http.StatusUnauthorized {
			return nil, err
		}
		if rejection.code != cliauth.Expired {
			rejection = &cliAuthError{status: http.StatusUnauthorized, code: "sign_in_required"}
		}
		return deviceRejectionResponse(&http.Response{
			StatusCode: http.StatusUnauthorized,
			Status:     "401 Unauthorized",
			Header:     make(http.Header),
			Request:    request,
		}, rejection)
	}
	authorized := request.Clone(request.Context())
	authorized.Header.Set("Authorization", "Bearer "+token)
	response, err := t.next.RoundTrip(authorized)
	if err != nil || response.StatusCode != http.StatusUnauthorized {
		return response, err
	}
	response.Body.Close()
	rejection := &cliAuthError{status: response.StatusCode, code: "sign_in_required"}
	if response.Header.Get("X-SuperPlane-SSO-Start") != "" {
		rejection.code = "sso_required"
	}
	return deviceRejectionResponse(response, rejection)
}

// deviceRejectionResponse preserves HTTP 401 and supplies sign-in guidance.
func deviceRejectionResponse(response *http.Response, rejection *cliAuthError) (*http.Response, error) {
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

func closeRequestBody(request *http.Request) {
	if request.Body != nil {
		request.Body.Close()
	}
}
