package jira

import (
	"errors"
	"net/http"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
)

func verifyWebhookAuthentication(ctx core.WebhookRequestContext) (int, error) {
	mode, reason, status := checkWebhookAuthentication(ctx)
	if reason == "" {
		return http.StatusOK, nil
	}
	if ctx.Logger != nil {
		logger := ctx.Logger.WithField("reason", reason)
		if mode != "" {
			logger = logger.WithField("connection_mode", mode)
		}
		logger.Warn("Jira webhook authentication failed")
	}
	if status == http.StatusServiceUnavailable {
		return status, errors.New("Jira webhook authentication is unavailable")
	}
	return status, errors.New("Jira webhook authentication failed")
}

func checkWebhookAuthentication(ctx core.WebhookRequestContext) (mode, reason string, status int) {
	var metadata *Metadata
	if ctx.Integration != nil {
		if err := mapstructure.Decode(ctx.Integration.GetMetadata(), &metadata); err == nil && metadata != nil {
			mode = "customer"
			if metadata.HostedOAuth {
				mode = "hosted"
			}
		}
	}

	authorization := ctx.Headers.Values("Authorization")
	if len(authorization) == 0 {
		return mode, "missing_authorization", http.StatusForbidden
	}
	if len(authorization) != 1 {
		return mode, "malformed_authorization", http.StatusForbidden
	}
	scheme, token, _ := strings.Cut(authorization[0], " ")
	token = strings.TrimLeft(token, " ")
	if !strings.EqualFold(scheme, "Bearer") || token == "" || strings.ContainsAny(token, " \t\r\n,") {
		return mode, "malformed_authorization", http.StatusForbidden
	}

	if mode == "" {
		return mode, "unavailable_credentials", http.StatusServiceUnavailable
	}
	app := connectedOAuthApp(ctx.Integration, *metadata)
	if app.ClientSecret == "" {
		return mode, "unavailable_credentials", http.StatusServiceUnavailable
	}
	if reason := webhookTokenFailure(token, []byte(app.ClientSecret)); reason != "" {
		return mode, reason, http.StatusForbidden
	}
	return mode, "", http.StatusOK
}

// Atlassian documents a bearer token signed with the OAuth app client secret.
// Assume an HS256 JWT with no mandatory claims; the guide does not specify them.
func webhookTokenFailure(raw string, secret []byte) string {
	var claims jwt.MapClaims
	token, err := jwt.ParseWithClaims(raw, &claims, func(*jwt.Token) (any, error) {
		return secret, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithIssuedAt(), jwt.WithStrictDecoding())
	switch {
	case errors.Is(err, jwt.ErrTokenMalformed):
		return "malformed_token"
	case token != nil && unsupportedWebhookSigningMethod(token):
		return "unsupported_signing_method"
	case errors.Is(err, jwt.ErrTokenSignatureInvalid):
		return "signature_mismatch"
	case errors.Is(err, jwt.ErrTokenInvalidClaims):
		return "invalid_claims"
	case err != nil || token == nil || !token.Valid || claims == nil:
		return "malformed_token"
	case claims["exp"] == float64(0):
		// MapClaims treats numeric zero as absent, but it denotes the Unix epoch.
		return "invalid_claims"
	default:
		return ""
	}
}

func unsupportedWebhookSigningMethod(token *jwt.Token) bool {
	algorithm, ok := token.Header["alg"].(string)
	return ok && algorithm != "" && algorithm != jwt.SigningMethodHS256.Alg()
}
