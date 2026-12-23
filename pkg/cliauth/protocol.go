// Package cliauth defines the HTTP contract shared by the CLI and the server.
package cliauth

import (
	"strings"

	"github.com/google/uuid"
)

const (
	DevicePath       = "/api/v1/cli/device"
	TokenPath        = DevicePath + "/token"
	CancelPath       = DevicePath + "/cancel"
	SessionPath      = "/api/v1/cli/session"
	AuthorizePath    = "/cli/authorize/"
	ApprovalAPIPath  = "/account/cli/authorize/"
	CredentialPrefix = "sp_cli_"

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
	AccessToken string `json:"access_token"`
	Session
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
