package runner

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/jwt"
)

const (
	// ClaudeSubscriptionLoginPurpose scopes a `claude setup-token` sign-in task.
	ClaudeSubscriptionLoginPurpose   = "claude_subscription_login"
	ClaudeSubscriptionCatalogPurpose = "claude_subscription_catalog"
	// ClaudeSubscriptionRunPurpose scopes a Run Claude Code task that uses a
	// member's Claude subscription. It can restore its credential and report usage or rejection.
	ClaudeSubscriptionRunPurpose = "claude_subscription_run"
	EnvClaudeSubscriptionToken   = "SUPERPLANE_CLAUDE_SUBSCRIPTION_TOKEN"
	// ClaudeOAuthTokenPrefix starts every long-lived `claude setup-token` token.
	ClaudeOAuthTokenPrefix = "sk-ant-oat01-"
	maxClaudeOAuthToken    = 4096
	maxClaudeAuthorizeURL  = 4096
	maxClaudeAuthorizeCode = 1024
)

// ClaudeSubscriptionScope is the runner access to one Claude connection.
// Generation is the login generation for sign-in tokens and the credential
// version for run tokens.
type ClaudeSubscriptionScope struct {
	Purpose        string
	OrganizationID uuid.UUID
	ConnectionID   uuid.UUID
	TaskID         uuid.UUID
	Generation     int64
}

func MintClaudeSubscriptionToken(signer *jwt.Signer, scope ClaudeSubscriptionScope, ttl time.Duration) (string, error) {
	if signer == nil {
		return "", fmt.Errorf("jwt signer is required")
	}
	if ttl <= 0 {
		ttl = time.Duration(DefaultExecutionTimeoutSeconds) * time.Second
	}
	if scope.Purpose != ClaudeSubscriptionLoginPurpose && scope.Purpose != ClaudeSubscriptionRunPurpose && scope.Purpose != ClaudeSubscriptionCatalogPurpose {
		return "", fmt.Errorf("invalid claude subscription token purpose")
	}
	if scope.OrganizationID == uuid.Nil || scope.ConnectionID == uuid.Nil || scope.TaskID == uuid.Nil || scope.Generation < 1 {
		return "", fmt.Errorf("claude subscription scope is incomplete")
	}
	return signer.GenerateWithClaims(ttl, map[string]string{
		"purpose":       scope.Purpose,
		"org_id":        scope.OrganizationID.String(),
		"connection_id": scope.ConnectionID.String(),
		"task_id":       scope.TaskID.String(),
		"generation":    fmt.Sprintf("%d", scope.Generation),
	})
}

// ParseClaudeSubscriptionToken accepts only a token minted for the purpose.
func ParseClaudeSubscriptionToken(signer *jwt.Signer, token, purpose string) (*ClaudeSubscriptionScope, error) {
	if signer == nil {
		return nil, fmt.Errorf("jwt signer is required")
	}
	claims, err := signer.ValidateAndGetClaims(token)
	if err != nil {
		return nil, err
	}
	actual, _ := claims["purpose"].(string)
	if actual != purpose {
		return nil, fmt.Errorf("invalid claude subscription token purpose")
	}
	scope := &ClaudeSubscriptionScope{Purpose: purpose}
	if scope.OrganizationID, err = parsePlanningClaimUUID(claims, "org_id"); err != nil {
		return nil, err
	}
	if scope.ConnectionID, err = parsePlanningClaimUUID(claims, "connection_id"); err != nil {
		return nil, err
	}
	if scope.TaskID, err = parsePlanningClaimUUID(claims, "task_id"); err != nil {
		return nil, err
	}
	generation, _ := claims["generation"].(string)
	if _, err = fmt.Sscan(strings.TrimSpace(generation), &scope.Generation); err != nil || scope.Generation < 1 {
		return nil, fmt.Errorf("invalid claude subscription generation")
	}
	return scope, nil
}

// ValidClaudeAuthorizeURL accepts only the Claude sign-in page.
func ValidClaudeAuthorizeURL(raw string) bool {
	if raw == "" || len(raw) > maxClaudeAuthorizeURL {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	allowed := host == "claude.ai" || host == "claude.com" ||
		strings.HasSuffix(host, ".claude.ai") || strings.HasSuffix(host, ".claude.com") ||
		strings.HasSuffix(host, ".anthropic.com")
	return allowed && parsed.Port() == "" && parsed.EscapedPath() == "/oauth/authorize"
}

// ValidClaudeOAuthToken checks the shape of a `claude setup-token` token.
func ValidClaudeOAuthToken(token string) bool {
	if !strings.HasPrefix(token, ClaudeOAuthTokenPrefix) || len(token) > maxClaudeOAuthToken {
		return false
	}
	rest := token[len(ClaudeOAuthTokenPrefix):]
	if len(rest) < 16 {
		return false
	}
	for _, r := range rest {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// NormalizeClaudeAuthorizeCode trims a pasted authorization code and rejects
// values that could inject more terminal input.
func NormalizeClaudeAuthorizeCode(code string) (string, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return "", fmt.Errorf("Paste the code from Claude")
	}
	if len(code) > maxClaudeAuthorizeCode {
		return "", fmt.Errorf("The code is too long. Paste the code from Claude again")
	}
	for _, r := range code {
		if r < 0x21 || r > 0x7e {
			return "", fmt.Errorf("The code contains characters that are not valid. Paste the code from Claude again")
		}
	}
	return code, nil
}
