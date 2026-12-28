package openrouter

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
)

const (
	// AuthorizeURL is where the user approves the connection. OpenRouter's OAuth
	// is PKCE-only: there is no app to register, so no client ID or secret.
	AuthorizeURL = "https://openrouter.ai/auth"

	// KeysURL exchanges the authorization code for an inference API key.
	KeysURL = baseURL + "/auth/keys"
)

const (
	// SecretAPIKey holds the inference key returned by the OAuth exchange.
	SecretAPIKey = "apiKey"

	// SecretCodeVerifier holds the PKCE verifier between the authorize redirect
	// and the callback. It is a secret rather than metadata because integration
	// metadata is serialized to the browser in plaintext.
	SecretCodeVerifier = "codeVerifier"
)

type Consent struct {
	AttemptID string `json:"attemptId,omitempty" mapstructure:"attemptId"`
	StartedBy string `json:"startedBy,omitempty" mapstructure:"startedBy"`
	Claimed   bool   `json:"claimed,omitempty" mapstructure:"claimed"`
}

func ReadConsent(metadata any) (Consent, error) {
	var consent Consent
	err := mapstructure.Decode(metadata, &consent)
	return consent, err
}

func (c Consent) Pending() bool {
	return c.AttemptID != "" && c.StartedBy != "" && !c.Claimed
}

type Auth struct {
	http core.HTTPContext
}

func NewAuth(httpClient core.HTTPContext) *Auth {
	return &Auth{http: httpClient}
}

// newCodeVerifier returns a PKCE code verifier. RFC 7636 requires unpadded
// base64url, so this cannot reuse crypto.Base64String, which pads.
func newCodeVerifier() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// codeChallenge derives the S256 challenge from a verifier.
func codeChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// consentState derives a separate value from the encrypted verifier so the
// state cannot be recovered from the S256 challenge or integration metadata.
func consentState(verifier string) string {
	sum := sha256.Sum256([]byte("openrouter-oauth-state:" + verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func MatchesState(state, verifier string) bool {
	return state != "" && verifier != "" && subtle.ConstantTimeCompare([]byte(state), []byte(consentState(verifier))) == 1
}

// ConsentURL uses OpenRouter's documented state parameter, which the provider
// echoes on the callback URL after approval.
func ConsentURL(callbackURL, verifier string) string {
	return AuthorizeURL + "?" + url.Values{
		"callback_url":          {callbackURL},
		"code_challenge":        {codeChallenge(verifier)},
		"code_challenge_method": {"S256"},
		"state":                 {consentState(verifier)},
	}.Encode()
}

func ConsentVerifier(integration core.IntegrationContext) (string, error) {
	return findSecret(integration, SecretCodeVerifier)
}

type exchangeRequest struct {
	Code                string `json:"code"`
	CodeVerifier        string `json:"code_verifier"`
	CodeChallengeMethod string `json:"code_challenge_method"`
}

type exchangeResponse struct {
	Key string `json:"key"`
}

// ExchangeCode trades the authorization code for an inference API key. The
// response carries a normal sk-or-v1 key; OpenRouter's OAuth cannot issue a
// provisioning key, which is why Get Credits still takes one from configuration.
func (a *Auth) ExchangeCode(ctx context.Context, code, verifier string) (string, error) {
	body, err := json.Marshal(exchangeRequest{
		Code:                code,
		CodeVerifier:        verifier,
		CodeChallengeMethod: "S256",
	})
	if err != nil {
		return "", fmt.Errorf("failed to marshal exchange request: %v", err)
	}

	ctx = core.WithCredentialRedirectPolicy(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, KeysURL, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("failed to build exchange request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")

	res, err := a.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("exchange request failed: %v", err)
	}
	defer res.Body.Close()

	responseBody, err := readAll(res)
	if err != nil {
		return "", err
	}

	if res.StatusCode < http.StatusOK || res.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("OpenRouter code exchange failed with status %d", res.StatusCode)
	}

	var parsed exchangeResponse
	if err := json.Unmarshal(responseBody, &parsed); err != nil {
		return "", fmt.Errorf("failed to unmarshal exchange response: %v", err)
	}

	if parsed.Key == "" {
		return "", fmt.Errorf("exchange returned an empty key")
	}

	return parsed.Key, nil
}

// findSecret returns a stored secret by name, or "" when it is not set.
func findSecret(integration core.IntegrationContext, name string) (string, error) {
	secrets, err := integration.GetSecrets()
	if err != nil {
		return "", err
	}

	for _, secret := range secrets {
		if secret.Name == name {
			return string(secret.Value), nil
		}
	}

	return "", nil
}
