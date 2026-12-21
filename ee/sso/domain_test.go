package sso

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestNormalizeDomain(t *testing.T) {
	domain, err := NormalizeDomain("  Example.COM. ")
	require.NoError(t, err)
	require.Equal(t, "example.com", domain)

	_, err = NormalizeDomain("gmail.com")
	require.Error(t, err)
	require.Contains(t, err.Error(), "public")

	_, err = NormalizeDomain("not a domain")
	require.Error(t, err)
}

func TestDiscoverDestination(t *testing.T) {
	f := newFlow(t)
	f.verifyExample()
	conn := f.put(connectionInput(true))
	conn.Status = models.SSOStatusActive
	org := f.r.Organization
	other, err := models.CreateOrganization("CLI", "")
	require.NoError(t, err)
	require.Equal(t, "cli", other.Slug)
	f.setOwnerEmail("member@example.com")
	_, err = models.CreateAccount("Nonmember", "nonmember@example.com")
	require.NoError(t, err)
	sharedLink := support.SeedHistoricalInviteLink(t, org.ID, true)
	const emailToken = "test-email-invitation"
	hash := crypto.HashToken(emailToken)
	now := time.Now()
	invitation := &models.OrganizationInvitation{
		OrganizationID: org.ID, Email: "nonmember@example.com", InvitedBy: f.r.User,
		Role: models.RoleOrgOperator, TokenHash: &hash, State: models.InvitationStatePending,
		SentAt: now, ExpiresAt: now.Add(time.Hour),
	}
	require.NoError(t, invitation.Save(database.Conn()))

	for _, enforcement := range []string{models.SSOEnforcementOptional, models.SSOEnforcementRequired} {
		t.Run(enforcement, func(t *testing.T) {
			conn.Enforcement = enforcement
			require.NoError(t, conn.Save(database.Conn()))
			// Each policy has its own discovery rate limiter.
			handler := New(Config{BaseURL: "https://app.example.com"}).AuthHandler()
			for i, tc := range []struct {
				name, email, destination string
				available                bool
			}{
				{"no destination", "unknown@example.com", "", true},
				{"matching slug", "unknown@example.com", "/" + org.Slug + "/settings?tab=members#roles", true},
				{"matching ID with member", "member@example.com", "/" + org.ID.String(), true},
				{"matching ID with nonmember", "nonmember@example.com", "/" + org.ID.String(), true},
				{"matching ID with no account", "unknown@example.com", "/" + org.ID.String(), true},
				{"different organization named CLI", "member@example.com", "/cli/settings", false},
				{"different ID", "unknown@example.com", "/" + other.ID.String(), false},
				{"CLI authorization", "member@example.com", "/cli/authorize/" + uuid.NewString() + "?source=cli", true},
				{"unknown organization", "unknown@example.com", "/unknown-organization/settings", true},
				{"reserved route", "unknown@example.com", "/login/sso/" + org.Slug, true},
				{"external destination", "member@example.com", "//example.com/" + org.Slug, false},
				{"invalid email invitation", "member@example.com", "/invitations/invalid?source=email", false},
				{"invalid shared invite", "member@example.com", "/invite/invalid/#accept", false},
				{"pending email invitation", "nonmember@example.com", "/invitations/" + emailToken, false},
				{"enabled shared invite", "member@example.com", "/invite/" + sharedLink.Token.String(), false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					body, err := json.Marshal(map[string]string{"email": tc.email, "destination": tc.destination})
					require.NoError(t, err)
					request := httptest.NewRequest(http.MethodPost, "/auth/sso/discover", strings.NewReader(string(body)))
					request.RemoteAddr = "192.0.2." + strconv.Itoa(i+1) + ":12345"
					response := httptest.NewRecorder()
					handler.ServeHTTP(response, request)
					require.Equal(t, http.StatusOK, response.Code)
					expected := map[string]any{"ssoAvailable": tc.available}
					if tc.available {
						expected["startUrl"] = "/auth/sso/" + conn.ID.String() + "/start"
						expected["required"] = enforcement == models.SSOEnforcementRequired
					}
					require.JSONEq(t, mustJSON(expected), response.Body.String())
				})
			}
		})
	}
}
