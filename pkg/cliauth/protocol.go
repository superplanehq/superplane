// Package cliauth defines the HTTP contract shared by the CLI and the server.
package cliauth

import (
	"crypto/rand"
	"encoding/base64"
	"strings"

	"github.com/google/uuid"
)

const (
	DevicePath       = "/api/v1/cli/device"
	TokenPath        = DevicePath + "/token"
	CancelPath       = DevicePath + "/cancel"
	SessionPath      = "/api/v1/cli/session"
	RefreshPath      = SessionPath + "/refresh"
	RevokePath       = SessionPath + "/revoke"
	AuthorizePath    = "/cli/authorize/"
	ApprovalAPIPath  = "/account/cli/authorize/"
	CredentialPrefix = "sp_cli_"
	RefreshPrefix    = "sp_cli_refresh_"

	Pending      = "authorization_pending"
	SlowDown     = "slow_down"
	AccessDenied = "access_denied"
	Expired      = "expired_token"
	InvalidGrant = "invalid_grant"
)

func IsCredential(token string) bool {
	// A 32-byte secret is 43 characters in unpadded Base64.
	return len(token) == len(CredentialPrefix)+43 && strings.HasPrefix(token, CredentialPrefix)
}

func ValidSecret(token, prefix string) bool {
	secret, ok := strings.CutPrefix(token, prefix)
	if !ok || len(secret) != 43 {
		return false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(secret)
	return err == nil && len(decoded) == 32
}

func NewSecret(prefix string) string {
	var secret [32]byte
	rand.Read(secret[:])
	return prefix + base64.RawURLEncoding.EncodeToString(secret[:])
}

type DeviceStart struct {
	Refresh bool `json:"refresh"`
}

type DeviceGrant struct {
	RequestID  uuid.UUID `json:"request_id"`
	DeviceCode string    `json:"device_code"`
	UserCode   string    `json:"user_code"`
	ExpiresIn  int       `json:"expires_in"`
	Interval   int       `json:"interval"`
}

type DeviceProof struct {
	DeviceCode string `json:"device_code"`
}

type Session struct {
	AccountID        uuid.UUID  `json:"account_id"`
	Email            string     `json:"email"`
	UserID           *uuid.UUID `json:"user_id,omitempty"`
	OrganizationID   *uuid.UUID `json:"organization_id,omitempty"`
	Organization     string     `json:"organization,omitempty"`
	OrganizationSlug string     `json:"organization_slug,omitempty"`
}

type TokenGrant struct {
	AccessToken      string `json:"access_token"`
	ExpiresIn        int    `json:"expires_in,omitempty"`
	RefreshToken     string `json:"refresh_token,omitempty"`
	RefreshExpiresIn int    `json:"refresh_expires_in,omitempty"`
	Session
}

// RefreshExchange carries the exact successor secrets the CLI saved before
// sending the request. The server stores only hashes of these values.
type RefreshExchange struct {
	RefreshToken     string `json:"refresh_token"`
	NextAccessToken  string `json:"next_access_token"`
	NextRefreshToken string `json:"next_refresh_token"`
}

type Error struct {
	Code     string `json:"error"`
	StartURL string `json:"start_url,omitempty"`
}

const (
	OrganizationsPath = SessionPath + "/organizations"
	OnboardingPath    = "/api/v1/cli/workspace-onboarding"
	OnboardingAPIPath = "/account/cli/workspace-onboarding/"
	OnboardingPage    = "/cli/workspace-onboarding/"
)

type Organization struct {
	ID                    string `json:"id"`
	Name                  string `json:"name"`
	Slug                  string `json:"slug"`
	PendingWorkspaceSetup bool   `json:"pending_workspace_setup,omitempty"`
}

type Onboarding struct {
	RequestID      uuid.UUID `json:"request_id"`
	Status         string    `json:"status"`
	OrganizationID string    `json:"organization_id,omitempty"`
	Repository     string    `json:"repository,omitempty"`
	RepositoryHost string    `json:"repository_host,omitempty"`
	ExpiresIn      int       `json:"expires_in,omitempty"`
	Interval       int       `json:"interval,omitempty"`
}
