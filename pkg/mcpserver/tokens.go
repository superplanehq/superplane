package mcpserver

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
)

const AccessTokenTTL = time.Hour
const ConsentTTL = 10 * time.Minute
const mcpCredentialsVersionClaim = "mcp_credentials_version"

type AccessClaims struct {
	MCPCredentialsVersion int64
	PasswordVersion       string
	UserID                uuid.UUID
	OrgID                 uuid.UUID
	FactoryID             uuid.UUID
	FactoryIDs            []uuid.UUID
	ClientID              string
	Resource              string
	Scopes                []string
}

func (c AccessClaims) WorkspaceIDs() []uuid.UUID {
	if len(c.FactoryIDs) > 0 {
		ids, err := models.NormalizeFactoryIDs(c.FactoryIDs)
		if err == nil {
			return ids
		}
	}
	if c.FactoryID == uuid.Nil {
		return nil
	}
	return []uuid.UUID{c.FactoryID}
}

func MintAccessToken(signer *jwt.Signer, claims AccessClaims, ttl time.Duration) (string, error) {
	if signer == nil {
		return "", fmt.Errorf("jwt signer is required")
	}
	factoryIDs, err := claims.accessFactoryIDs()
	if err != nil || claims.UserID == uuid.Nil || claims.OrgID == uuid.Nil {
		return "", fmt.Errorf("access token scope is incomplete")
	}
	clientID := strings.TrimSpace(claims.ClientID)
	if clientID == "" {
		return "", fmt.Errorf("client_id is required")
	}
	resource := strings.TrimSpace(claims.Resource)
	if resource == "" {
		return "", fmt.Errorf("resource is required")
	}
	if ttl <= 0 {
		ttl = AccessTokenTTL
	}
	values := map[string]string{
		"purpose":     AccessTokenPurpose,
		"sub":         claims.UserID.String(),
		"org_id":      claims.OrgID.String(),
		"factory_id":  factoryIDs[0].String(),
		"factory_ids": formatFactoryIDsClaim(factoryIDs),
		"client_id":   clientID,
		"aud":         resource,
		"scope":       strings.Join(normalizeScopes(claims.Scopes), " "),
	}
	if claims.PasswordVersion != "" {
		values["password_version"] = claims.PasswordVersion
	}
	if claims.MCPCredentialsVersion != 0 {
		values[mcpCredentialsVersionClaim] = strconv.FormatInt(claims.MCPCredentialsVersion, 10)
	}
	return signer.GenerateWithClaims(ttl, values)
}

func ParseAccessToken(signer *jwt.Signer, token, resource string) (*AccessClaims, error) {
	if signer == nil {
		return nil, fmt.Errorf("jwt signer is required")
	}
	claims, err := signer.ValidateAndGetClaims(token)
	if err != nil {
		return nil, err
	}
	purpose, _ := claims["purpose"].(string)
	if purpose != AccessTokenPurpose {
		return nil, fmt.Errorf("invalid access token purpose")
	}
	audience, _ := claims["aud"].(string)
	if strings.TrimSpace(audience) != strings.TrimSpace(resource) {
		return nil, fmt.Errorf("invalid access token audience")
	}
	userID, err := parseClaimUUID(claims, "sub")
	if err != nil {
		return nil, err
	}
	orgID, err := parseClaimUUID(claims, "org_id")
	if err != nil {
		return nil, err
	}
	factoryID, err := parseClaimUUID(claims, "factory_id")
	if err != nil {
		return nil, err
	}
	factoryIDs, err := parseFactoryIDsClaim(stringClaim(claims, "factory_ids"), factoryID)
	if err != nil {
		return nil, err
	}
	clientID := stringClaim(claims, "client_id")
	if clientID == "" {
		return nil, fmt.Errorf("invalid client_id")
	}
	scope, _ := claims["scope"].(string)
	version := ""
	if raw, present := claims["password_version"]; present {
		var ok bool
		version, ok = raw.(string)
		if !ok || version == "" {
			return nil, fmt.Errorf("invalid password version")
		}
		if version != "never" {
			parsed, err := time.Parse("2006-01-02T15:04:05.000000Z", version)
			if err != nil || parsed.Format("2006-01-02T15:04:05.000000Z") != version {
				return nil, fmt.Errorf("invalid password version")
			}
		}
	}
	mcpVersion, err := parseMCPCredentialsVersion(claims)
	if err != nil {
		return nil, err
	}
	return &AccessClaims{
		MCPCredentialsVersion: mcpVersion,
		PasswordVersion:       version,
		UserID:                userID,
		OrgID:                 orgID,
		FactoryID:             factoryIDs[0],
		FactoryIDs:            factoryIDs,
		ClientID:              clientID,
		Resource:              audience,
		Scopes:                strings.Fields(scope),
	}, nil
}

func (c AccessClaims) HasScope(scope string) bool {
	return slices.Contains(c.Scopes, strings.TrimSpace(scope))
}

type ConsentClaims struct {
	ReviewedMCPCredentialsVersion int64
	ClientID                      string
	RedirectURI                   string
	State                         string
	CodeChallenge                 string
	CodeChallengeMethod           string
	Resource                      string
	ResponseType                  string
	RequestedScopes               []string
	ReviewedOrgID                 string
	ReviewedMembershipID          string
	ReviewedScopes                []string
}

func MintConsentToken(signer *jwt.Signer, claims ConsentClaims) (string, error) {
	if signer == nil {
		return "", fmt.Errorf("jwt signer is required")
	}
	return signer.GenerateWithClaims(ConsentTTL, map[string]string{
		"purpose":                  ConsentPurpose,
		"client_id":                claims.ClientID,
		"redirect_uri":             claims.RedirectURI,
		"state":                    claims.State,
		"code_challenge":           claims.CodeChallenge,
		"code_challenge_method":    claims.CodeChallengeMethod,
		"resource":                 claims.Resource,
		"response_type":            claims.ResponseType,
		"requested_scope":          strings.Join(claims.RequestedScopes, " "),
		"reviewed_org_id":          claims.ReviewedOrgID,
		"reviewed_membership_id":   claims.ReviewedMembershipID,
		"reviewed_scope":           strings.Join(claims.ReviewedScopes, " "),
		mcpCredentialsVersionClaim: strconv.FormatInt(claims.ReviewedMCPCredentialsVersion, 10),
	})
}

func ParseConsentToken(signer *jwt.Signer, token string) (*ConsentClaims, error) {
	if signer == nil {
		return nil, fmt.Errorf("jwt signer is required")
	}
	claims, err := signer.ValidateAndGetClaims(token)
	if err != nil {
		return nil, err
	}
	purpose, _ := claims["purpose"].(string)
	if purpose != ConsentPurpose {
		return nil, fmt.Errorf("invalid consent token purpose")
	}
	requested, scopeErr := parseScopes([]string{stringClaim(claims, "requested_scope")})
	if scopeErr != nil {
		return nil, scopeErr
	}
	state, _ := claims["state"].(string)
	version, err := parseMCPCredentialsVersion(claims)
	if err != nil {
		return nil, err
	}
	return &ConsentClaims{
		ReviewedMCPCredentialsVersion: version,
		ClientID:                      stringClaim(claims, "client_id"),
		RedirectURI:                   stringClaim(claims, "redirect_uri"),
		State:                         state,
		CodeChallenge:                 stringClaim(claims, "code_challenge"),
		CodeChallengeMethod:           stringClaim(claims, "code_challenge_method"),
		Resource:                      stringClaim(claims, "resource"),
		ResponseType:                  stringClaim(claims, "response_type"),
		RequestedScopes:               requested,
		ReviewedOrgID:                 stringClaim(claims, "reviewed_org_id"),
		ReviewedMembershipID:          stringClaim(claims, "reviewed_membership_id"),
		ReviewedScopes:                strings.Fields(stringClaim(claims, "reviewed_scope")),
	}, nil
}

func parseMCPCredentialsVersion(claims map[string]any) (int64, error) {
	raw, present := claims[mcpCredentialsVersionClaim]
	if !present {
		return 0, nil
	}
	value, _ := raw.(string)
	version, err := strconv.ParseInt(value, 10, 64)
	if err != nil || version < 0 || strconv.FormatInt(version, 10) != value {
		return 0, fmt.Errorf("invalid MCP credentials version")
	}
	return version, nil
}

func (c AccessClaims) accessFactoryIDs() ([]uuid.UUID, error) {
	if len(c.FactoryIDs) > 0 {
		return models.NormalizeFactoryIDs(c.FactoryIDs)
	}
	if c.FactoryID == uuid.Nil {
		return nil, fmt.Errorf("workspace is required")
	}
	return []uuid.UUID{c.FactoryID}, nil
}

func formatFactoryIDsClaim(ids []uuid.UUID) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = id.String()
	}
	return strings.Join(parts, ",")
}

func parseFactoryIDsClaim(raw string, fallback uuid.UUID) ([]uuid.UUID, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if fallback == uuid.Nil {
			return nil, fmt.Errorf("invalid factory_id")
		}
		return []uuid.UUID{fallback}, nil
	}
	parts := strings.Split(raw, ",")
	ids := make([]uuid.UUID, 0, len(parts))
	for _, part := range parts {
		id, err := uuid.Parse(strings.TrimSpace(part))
		if err != nil || id == uuid.Nil {
			return nil, fmt.Errorf("invalid factory_ids")
		}
		ids = append(ids, id)
	}
	return models.NormalizeFactoryIDs(ids)
}

func parseClaimUUID(claims map[string]any, key string) (uuid.UUID, error) {
	raw, _ := claims[key].(string)
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, fmt.Errorf("invalid %s", key)
	}
	return id, nil
}

func stringClaim(claims map[string]any, key string) string {
	value, _ := claims[key].(string)
	return strings.TrimSpace(value)
}

func normalizeScopes(scopes []string) []string {
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		trimmed := strings.TrimSpace(scope)
		if trimmed == "" || slices.Contains(out, trimmed) {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}
