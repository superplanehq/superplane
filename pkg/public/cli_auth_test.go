package public

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/bitbucketapp"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"gorm.io/gorm"
)

func TestCLIDeviceApprovalCanOnlyBeRedeemedOnce(t *testing.T) {
	resources := support.Setup(t)
	server, account, cookie := setupTestServer(resources, t)
	grant := startCLIDeviceForTest(t, server)
	decisionPath := cliauth.ApprovalAPIPath + grant.RequestID.String()
	decision := cliDecisionForTest(t, "approve", account.ID, grant.UserCode)
	require.Equal(t, http.StatusUnauthorized, cliAuthRequest(server, http.MethodPost, decisionPath, "", "", decision).Code)

	view := cliAuthRequest(server, http.MethodGet, decisionPath, cookie, "", nil)
	require.Equal(t, http.StatusOK, view.Code)
	var approval struct {
		AccountID   uuid.UUID `json:"account_id"`
		Email       string    `json:"email"`
		RequestedAt time.Time `json:"requested_at"`
	}
	require.NoError(t, json.Unmarshal(view.Body.Bytes(), &approval))
	require.Equal(t, account.ID, approval.AccountID)
	require.Equal(t, account.Email, approval.Email)
	require.WithinDuration(t, time.Now(), approval.RequestedAt, time.Minute)
	require.NotContains(t, view.Body.String(), "user_code")
	require.NotContains(t, view.Body.String(), grant.UserCode)

	// Browser approval is not blocked by an organization SSO policy.
	policy := &cliApprovalSSO{required: true}
	server.sso = policy
	approved := cliAuthRequest(server, http.MethodPost, decisionPath, cookie, "", decision)
	require.Equal(t, http.StatusOK, approved.Code)
	require.NotContains(t, approved.Body.String(), grant.DeviceCode)
	require.NotContains(t, approved.Body.String(), grant.UserCode)

	var results [2]*httptest.ResponseRecorder
	var attempts sync.WaitGroup
	proof := cliProofForTest(t, grant)
	for i := range results {
		attempts.Go(func() {
			results[i] = cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", proof)
		})
	}
	attempts.Wait()
	require.ElementsMatch(t, []int{http.StatusOK, http.StatusBadRequest}, []int{results[0].Code, results[1].Code})
	for _, result := range results {
		if result.Code != http.StatusOK {
			requireCLICode(t, result, http.StatusBadRequest, cliauth.InvalidGrant)
			continue
		}

		var grant cliauth.TokenGrant
		require.NoError(t, json.Unmarshal(result.Body.Bytes(), &grant))
		require.NotEmpty(t, grant.AccessToken)
		require.Equal(t, account.ID, grant.AccountID)
		require.Equal(t, account.Email, grant.Email)
		require.Nil(t, grant.OrganizationID)

		// SSO applies when the credential targets an organization.
		withOrganization := map[string]string{"X-Organization-Id": resources.Organization.ID.String()}
		requireCLICode(t, cliOrganizationRequest(server, cliauth.SessionPath, grant.AccessToken, withOrganization), http.StatusUnauthorized, "sso_required")
		require.Equal(t, http.StatusOK, cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", grant.AccessToken, nil).Code)
	}
}

func TestCLIDeviceApprovalRequiresTheAccountShownToTheUser(t *testing.T) {
	resources := support.Setup(t)
	server, account, cookie := setupTestServer(resources, t)
	other, err := models.CreateAccount("Other Account", support.RandomName("other")+"@test.com")
	require.NoError(t, err)
	_, err = models.CreateUser(resources.Organization.ID, other.ID, other.Email, other.Name)
	require.NoError(t, err)
	otherCookie, err := authentication.GenerateAccountToken(server.jwt, other.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)

	for _, decision := range []string{"approve", "deny"} {
		t.Run(decision, func(t *testing.T) {
			grant := startCLIDeviceForTest(t, server)
			path := cliauth.ApprovalAPIPath + grant.RequestID.String()
			view := cliAuthRequest(server, http.MethodGet, path, cookie, "", nil)
			require.Equal(t, http.StatusOK, view.Code)

			body := cliDecisionForTest(t, decision, account.ID, grant.UserCode)
			requireCLICode(t, cliAuthRequest(server, http.MethodPost, path, otherCookie, "", body), http.StatusConflict, "account_changed")
			require.Equal(t, http.StatusOK, cliAuthRequest(server, http.MethodPost, path, cookie, "", body).Code)
		})
	}
}

func TestCLIDeviceApprovalClosesAfterFiveIncorrectCodes(t *testing.T) {
	resources := support.Setup(t)
	server, account, cookie := setupTestServer(resources, t)
	secondAPI, _, _ := setupTestServer(resources, t)
	other, err := models.CreateAccount("Other Account", support.RandomName("other")+"@test.com")
	require.NoError(t, err)
	_, err = models.CreateUser(resources.Organization.ID, other.ID, other.Email, other.Name)
	require.NoError(t, err)
	otherCookie, err := authentication.GenerateAccountToken(secondAPI.jwt, other.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)
	grant := startCLIDeviceForTest(t, server)
	path := cliauth.ApprovalAPIPath + grant.RequestID.String()
	wrong := cliDecisionForTest(t, "approve", account.ID, "0000-0000")
	otherWrong := cliDecisionForTest(t, "approve", other.ID, "0000-0000")

	var results [5]*httptest.ResponseRecorder
	var attempts sync.WaitGroup
	for i := range results {
		attempts.Go(func() {
			if i%2 == 0 {
				results[i] = cliAuthRequest(server, http.MethodPost, path, cookie, "", wrong)
				return
			}
			results[i] = cliAuthRequest(secondAPI, http.MethodPost, path, otherCookie, "", otherWrong)
		})
	}
	attempts.Wait()
	closed := 0
	for _, result := range results {
		if result.Code == http.StatusConflict {
			requireCLICode(t, result, http.StatusConflict, "request_closed")
			closed++
			continue
		}
		requireCLICode(t, result, http.StatusBadRequest, "invalid_user_code")
	}
	require.Equal(t, 1, closed)
	correct := cliDecisionForTest(t, "approve", account.ID, grant.UserCode)
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, path, cookie, "", correct), http.StatusConflict, "request_closed")
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", cliProofForTest(t, grant)), http.StatusBadRequest, cliauth.AccessDenied)
}

func TestCLISessionWorksWithoutOrganizationThenAfterJoiningAndLeaving(t *testing.T) {
	resources := support.Setup(t)
	server, _, _ := setupTestServer(resources, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, resources.AuthService, resources.Registry, resources.Encryptor, support.NewOIDCProvider())
	t.Setenv(billingmodels.BillingEnabledEnv, "no")
	account, err := models.CreateAccount("No Organizations", support.RandomName("no-org")+"@test.com")
	require.NoError(t, err)
	cookie, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)

	token := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, cookie))
	organization := map[string]string{"X-Organization-Id": resources.Organization.ID.String()}
	orgPath := "/api/v1/organizations/" + resources.Organization.ID.String()
	invite := func() *httptest.ResponseRecorder {
		// Each call uses a new address so a pending invitation never conflicts.
		return execRequest(server, requestParams{
			method: http.MethodPost, path: orgPath + "/invitations", authToken: token, headers: organization,
			body: []byte(`{"email":"` + support.RandomName("cli-invitation") + `@example.com"}`), contentType: "application/json",
		})
	}

	// Sign-in works without a membership and identifies the account.
	var identity cliauth.Session
	rec := cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", token, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &identity))
	require.Equal(t, account.ID, identity.AccountID)
	require.Equal(t, account.Email, identity.Email)
	require.Nil(t, identity.OrganizationID)

	// Organization operations are denied until the account has access.
	requireCLICode(t, cliOrganizationRequest(server, cliauth.SessionPath, token, organization), http.StatusNotFound, "organization_unavailable")
	require.Equal(t, http.StatusNotFound, invite().Code)
	require.Equal(t, http.StatusNotFound, execRequest(server, requestParams{method: http.MethodGet, path: "/api/v1/me", authToken: token}).Code)

	// Joining later enables the same credential. Permissions still apply.
	member, err := models.CreateUser(resources.Organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	rec = cliOrganizationRequest(server, cliauth.SessionPath, token, organization)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &identity))
	require.Equal(t, &resources.Organization.ID, identity.OrganizationID)
	require.Equal(t, &member.ID, identity.UserID)
	require.Equal(t, http.StatusNotFound, invite().Code)
	require.NoError(t, resources.AuthService.AssignRole(member.ID.String(), models.RoleOrgAdmin, resources.Organization.ID.String(), models.DomainTypeOrganization))
	require.Equal(t, http.StatusOK, invite().Code)

	// Removing the membership denies the next request, not the account session.
	require.Equal(t, http.StatusOK, invite().Code)
	require.NoError(t, member.SoftDelete(database.DB(t.Context()), time.Now(), ""))
	require.Equal(t, http.StatusNotFound, invite().Code)
	requireCLICode(t, cliOrganizationRequest(server, cliauth.SessionPath, token, organization), http.StatusNotFound, "organization_unavailable")
	require.Equal(t, http.StatusOK, cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", token, nil).Code)
}

func TestCLISessionUsesMembershipJoinedBeforeApprovalAndNeverSwitchesOrganizations(t *testing.T) {
	resources := support.Setup(t)
	server, account, cookie := setupTestServer(resources, t)
	grant := startCLIDeviceForTest(t, server)
	other, err := models.CreateOrganization(support.RandomName("other-org"), "")
	require.NoError(t, err)
	_, err = models.CreateUser(other.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	body := cliDecisionForTest(t, "approve", account.ID, grant.UserCode)
	require.Equal(t, http.StatusOK, cliAuthRequest(server, http.MethodPost, cliauth.ApprovalAPIPath+grant.RequestID.String(), cookie, "", body).Code)
	token := redeemCLIDeviceForTest(t, server, grant)

	for _, organization := range []*models.Organization{resources.Organization, other} {
		var identity cliauth.Session
		rec := cliOrganizationRequest(server, cliauth.SessionPath, token, map[string]string{"X-Organization-Id": organization.ID.String()})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &identity))
		require.Equal(t, &organization.ID, identity.OrganizationID)
	}

	// A request without an organization, or for an organization where the
	// account is not a member, is not redirected to another one.
	third, err := models.CreateOrganization(support.RandomName("third-org"), "")
	require.NoError(t, err)
	requireCLICode(t, cliOrganizationRequest(server, cliauth.SessionPath, token, map[string]string{"X-Organization-Id": third.ID.String()}), http.StatusNotFound, "organization_unavailable")
	require.Nil(t, func() *uuid.UUID {
		var identity cliauth.Session
		rec := cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", token, nil)
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &identity))
		return identity.OrganizationID
	}())
}

func TestCLISessionEnforcesSSOOnEachOrganizationRequest(t *testing.T) {
	resources := support.Setup(t)
	server, account, cookie := setupTestServer(resources, t)
	token := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, cookie))
	organization := map[string]string{"X-Organization-Id": resources.Organization.ID.String()}
	policy := &cliApprovalSSO{}
	server.sso = policy

	require.Equal(t, http.StatusOK, cliOrganizationRequest(server, cliauth.SessionPath, token, organization).Code)
	policy.required = true
	requireCLICode(t, cliOrganizationRequest(server, cliauth.SessionPath, token, organization), http.StatusUnauthorized, "sso_required")
	policy.required = false
	require.Equal(t, http.StatusOK, cliOrganizationRequest(server, cliauth.SessionPath, token, organization).Code)
}

func TestCLISessionProtectionsAreNotReactivatedByMembership(t *testing.T) {
	resources := support.Setup(t)
	server, _, _ := setupTestServer(resources, t)
	db := database.DB(t.Context())
	account, err := models.CreateAccount("Later Member", support.RandomName("later")+"@test.com")
	require.NoError(t, err)
	cookie, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)
	organization := map[string]string{"X-Organization-Id": resources.Organization.ID.String()}

	revoked := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, cookie))
	expired := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, cookie))
	blocked := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, cookie))
	require.Equal(t, http.StatusNoContent, cliAuthRequest(server, http.MethodDelete, cliauth.SessionPath, "", revoked, nil).Code)
	require.NoError(t, db.Model(&models.CLIDeviceSession{}).Where("token_hash = ?", crypto.HashToken(expired)).
		Update("session_expires_at", time.Now().Add(-time.Minute)).Error)
	require.NoError(t, db.Model(account).Update("blocked_at", time.Now()).Error)

	_, err = models.CreateUser(resources.Organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	for _, token := range []string{revoked, expired, blocked} {
		require.Equal(t, http.StatusUnauthorized, cliOrganizationRequest(server, cliauth.SessionPath, token, organization).Code)
	}
}

func TestCLIDeviceSessionKeepsBrowserAbsoluteDeadline(t *testing.T) {
	resources := support.Setup(t)
	server, account, _ := setupTestServer(resources, t)
	db := database.DB(t.Context())
	now := time.Now().Truncate(time.Second)
	browserStart := now.Add(4 * time.Minute).Add(-authentication.AccountSessionMaxAge())
	deadline := browserStart.Add(authentication.AccountSessionMaxAge())
	cookie, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), browserStart, time.Hour)
	require.NoError(t, err)

	grant := approveCLIDeviceForTest(t, server, account.ID, cookie)
	token := redeemCLIDeviceForTest(t, server, grant)
	session, err := models.FindCLIDeviceSession(db, grant.RequestID)
	require.NoError(t, err)
	require.NotNil(t, session.SessionStartedAt)
	require.NotNil(t, session.SessionExpiresAt)
	require.True(t, session.SessionStartedAt.Equal(browserStart))
	require.True(t, session.SessionExpiresAt.Equal(deadline))

	require.NoError(t, db.Model(session).Update("session_expires_at", now.Add(time.Minute)).Error)
	require.Equal(t, http.StatusOK, cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", token, nil).Code)
	session, err = models.FindCLIDeviceSession(db, grant.RequestID)
	require.NoError(t, err)
	require.True(t, session.SessionExpiresAt.Equal(deadline))

	unredeemed := approveCLIDeviceForTest(t, server, account.ID, cookie)
	expired := now.Add(-authentication.AccountSessionMaxAge()).Add(-time.Minute)
	require.NoError(t, db.Model(&models.CLIDeviceSession{}).Where("id IN ?", []uuid.UUID{grant.RequestID, unredeemed.RequestID}).Update("session_started_at", expired).Error)
	require.Equal(t, http.StatusUnauthorized, cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", token, nil).Code)
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", cliProofForTest(t, unredeemed)), http.StatusBadRequest, cliauth.Expired)
}

func TestCLIDevicePasswordChangeInvalidatesApprovedAndRedeemedSessions(t *testing.T) {
	resources := support.Setup(t)
	server, account, cookie := setupTestServer(resources, t)
	approved := approveCLIDeviceForTest(t, server, account.ID, cookie)
	token := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, cookie))
	require.NoError(t, account.MarkPasswordChangedInTransaction(database.DB(t.Context()), time.Now()))
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", cliProofForTest(t, approved)), http.StatusBadRequest, cliauth.AccessDenied)
	require.Equal(t, http.StatusUnauthorized, cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", token, nil).Code)
}

func cliAuthRequest(server *Server, method, path, cookie, bearer string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "account_token", Value: cookie})
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	return rec
}

func startCLIDeviceForTest(t *testing.T, server *Server) cliauth.DeviceGrant {
	t.Helper()
	start := cliAuthRequest(server, http.MethodPost, cliauth.DevicePath, "", "", nil)
	require.Equal(t, http.StatusOK, start.Code, start.Body.String())
	var grant cliauth.DeviceGrant
	require.NoError(t, json.Unmarshal(start.Body.Bytes(), &grant))
	require.NotEmpty(t, grant.DeviceCode)
	require.NotEmpty(t, grant.UserCode)
	require.NotEqual(t, uuid.Nil, grant.RequestID)
	return grant
}

func approveCLIDeviceForTest(t *testing.T, server *Server, accountID uuid.UUID, cookie string) cliauth.DeviceGrant {
	t.Helper()
	grant := startCLIDeviceForTest(t, server)
	body := cliDecisionForTest(t, "approve", accountID, grant.UserCode)
	approved := cliAuthRequest(server, http.MethodPost, cliauth.ApprovalAPIPath+grant.RequestID.String(), cookie, "", body)
	require.Equal(t, http.StatusOK, approved.Code, approved.Body.String())
	return grant
}

func redeemCLIDeviceForTest(t *testing.T, server *Server, grant cliauth.DeviceGrant) string {
	t.Helper()
	redeemed := cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", cliProofForTest(t, grant))
	require.Equal(t, http.StatusOK, redeemed.Code, redeemed.Body.String())
	var session cliauth.TokenGrant
	require.NoError(t, json.Unmarshal(redeemed.Body.Bytes(), &session))
	require.NotEmpty(t, session.AccessToken)
	return session.AccessToken
}

func cliDecisionForTest(t *testing.T, decision string, accountID uuid.UUID, userCode string) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"decision": decision, "account_id": accountID, "user_code": userCode,
	})
	require.NoError(t, err)
	return body
}

func cliOrganizationRequest(server *Server, path, bearer string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	return rec
}

func cliProofForTest(t *testing.T, grant cliauth.DeviceGrant) []byte {
	t.Helper()
	body, err := json.Marshal(cliauth.DeviceProof{DeviceCode: grant.DeviceCode})
	require.NoError(t, err)
	return body
}

func requireCLICode(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	require.Equal(t, status, rec.Code, rec.Body.String())
	var failure cliauth.Error
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &failure))
	require.Equal(t, code, failure.Code)
}

type cliApprovalSSO struct {
	enterprise.SSO
	required      bool
	requiredClaim string
}

func (policy *cliApprovalSSO) CheckOrganizationAccess(_ context.Context, _ *models.User, session enterprise.SSOAccessSession) (*enterprise.SSORequired, error) {
	if policy.required || (policy.requiredClaim != "" && session.SSO != policy.requiredClaim) {
		return &enterprise.SSORequired{StartURL: "/auth/sso/example/start"}, nil
	}
	return nil, nil
}

func TestCLIDeviceThrottledPollsNeverReachTheDatabase(t *testing.T) {
	resources := support.Setup(t)
	server, _, _ := setupTestServer(resources, t)
	grant := startCLIDeviceForTest(t, server)
	proof := cliProofForTest(t, grant)

	requireCLICode(t, cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", proof), http.StatusBadRequest, cliauth.Pending)

	var before models.CLIDeviceSession
	require.NoError(t, database.DB(t.Context()).First(&before, "id = ?", grant.RequestID).Error)

	db := database.DB(t.Context())
	var queries atomic.Int32
	require.NoError(t, db.Callback().Query().Register("test:count_cli_poll_queries", func(*gorm.DB) { queries.Add(1) }))
	require.NoError(t, db.Callback().Row().Register("test:count_cli_poll_rows", func(*gorm.DB) { queries.Add(1) }))
	require.NoError(t, db.Callback().Update().Register("test:count_cli_poll_updates", func(*gorm.DB) { queries.Add(1) }))
	t.Cleanup(func() {
		_ = db.Callback().Query().Remove("test:count_cli_poll_queries")
		_ = db.Callback().Row().Remove("test:count_cli_poll_rows")
		_ = db.Callback().Update().Remove("test:count_cli_poll_updates")
	})

	for range 3 {
		requireCLICode(t, cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", proof), http.StatusTooManyRequests, cliauth.SlowDown)
	}
	require.Zero(t, queries.Load())

	var after models.CLIDeviceSession
	require.NoError(t, database.DB(t.Context()).First(&after, "id = ?", grant.RequestID).Error)
	require.Equal(t, before, after)
}

func TestBrowserOnboardingResumesOrganizationCreatedByCLI(t *testing.T) {
	r := support.Setup(t)
	support.SetHostedDefaultModel(t, "")
	t.Setenv(billingmodels.BillingEnabledEnv, "no")
	server, _, _ := setupTestServer(r, t)
	account, err := models.CreateAccount("New member", support.RandomName("cli")+"@test.com")
	require.NoError(t, err)
	cookie, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)
	token := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, cookie))
	start := cliAuthRequest(server, http.MethodPost, cliauth.OnboardingPath, "", token, []byte(`{}`))
	require.Equal(t, http.StatusOK, start.Code, start.Body.String())
	var grant cliauth.Onboarding
	require.NoError(t, json.Unmarshal(start.Body.Bytes(), &grant))
	setup := cliAuthRequest(server, http.MethodPost, cliauth.OnboardingAPIPath+grant.RequestID.String(), cookie, "", []byte(`{}`))
	require.Equal(t, http.StatusOK, setup.Code, setup.Body.String())

	db := database.DB(t.Context())
	orgs, err := models.ListOrganizationsCreatedByAccount(db, account.ID)
	require.NoError(t, err)
	require.Len(t, orgs, 1)
	org := orgs[0]
	workspaces, err := models.ListFactories(db, org.ID)
	require.NoError(t, err)
	require.Empty(t, workspaces)

	body, err := json.Marshal(initialWorkspaceRequest{Owner: account.Name, AttemptID: uuid.NewString()})
	require.NoError(t, err)

	policy := &cliApprovalSSO{required: true}
	server.sso = policy
	blocked := cliAuthRequest(server, http.MethodPost, "/account/onboarding", cookie, "", body)
	require.Equal(t, http.StatusUnauthorized, blocked.Code, blocked.Body.String())
	require.Equal(t, "/auth/sso/example/start", blocked.Header().Get("X-SuperPlane-SSO-Start"))
	workspaces, err = models.ListFactories(db, org.ID)
	require.NoError(t, err)
	require.Empty(t, workspaces)

	policy.required = false
	initialName, initialSlug := org.Name, org.Slug
	org.Name, org.Slug = "Edited CLI organization", "edited-cli-organization"
	require.NoError(t, org.UpdateSettings(db))
	resume := cliAuthRequest(server, http.MethodPost, "/account/onboarding", cookie, "", body)
	require.Equal(t, http.StatusOK, resume.Code, resume.Body.String())
	var result initialWorkspaceResponse
	require.NoError(t, json.Unmarshal(resume.Body.Bytes(), &result))
	require.Equal(t, org.Slug, result.OrganizationSlug)

	workspaces, err = models.ListFactories(db, org.ID)
	require.NoError(t, err)
	require.Len(t, workspaces, 1)
	require.Equal(t, workspaces[0].Key, result.WorkspaceKey)
	require.True(t, workspaces[0].IsPendingInitialOnboarding())
	require.Equal(t, initialName, workspaces[0].OnboardingConfigValue().InitialOrganizationName)
	require.Equal(t, initialSlug, workspaces[0].OnboardingConfigValue().InitialOrganizationSlug)
	require.True(t, workspaces[0].OnboardingConfigValue().PreserveOrganizationIdentity)
	require.NoError(t, db.Model(&workspaces[0]).Update("onboarding_completed_at", time.Now()).Error)
	retry := cliAuthRequest(server, http.MethodPost, "/account/onboarding", cookie, "", body)
	require.Equal(t, http.StatusOK, retry.Code, retry.Body.String())
	require.JSONEq(t, resume.Body.String(), retry.Body.String())
	orgs, err = models.ListOrganizationsCreatedByAccount(db, account.ID)
	require.NoError(t, err)
	require.Len(t, orgs, 1)
	require.False(t, orgs[0].IsPendingCLIWorkspaceOnboarding(account.ID))
}

func TestCLIWorkspaceOnboardingBindsSessionAndReusesFirstOrganization(t *testing.T) {
	r := support.Setup(t)
	support.SetHostedDefaultModel(t, "")
	server, _, otherCookie := setupTestServer(r, t)
	t.Setenv(billingmodels.BillingEnabledEnv, "no")
	account, err := models.CreateAccount("New member", support.RandomName("cli")+"@test.com")
	require.NoError(t, err)
	cookie, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)
	login := func() string {
		return redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, cookie))
	}
	token, other := login(), login()
	start := func(body string) (string, string) {
		rec := cliAuthRequest(server, "POST", cliauth.OnboardingPath, "", token, []byte(body))
		require.Equal(t, 200, rec.Code, rec.Body.String())
		var grant cliauth.Onboarding
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &grant))
		require.Equal(t, 1800, grant.ExpiresIn)
		return cliauth.OnboardingPath + "/" + grant.RequestID.String(), cliauth.OnboardingAPIPath + grant.RequestID.String()
	}
	poll, browser := start("{}")
	_, concurrent := start("{}")
	require.Equal(t, 404, cliAuthRequest(server, "GET", poll, "", other, nil).Code)
	require.Equal(t, 404, cliAuthRequest(server, "POST", browser, otherCookie, "", []byte("{}")).Code)
	db := database.DB(t.Context())
	orgs, err := models.ListOrganizationsCreatedByAccount(db, account.ID)
	require.NoError(t, err)
	require.Empty(t, orgs)

	results := make(chan *httptest.ResponseRecorder, 2)
	for _, path := range []string{browser, concurrent} {
		go func() { results <- cliAuthRequest(server, "POST", path, cookie, "", []byte("{}")) }()
	}
	for range 2 {
		rec := <-results
		require.Equal(t, 200, rec.Code, rec.Body.String())
	}
	orgs, err = models.ListOrganizationsCreatedByAccount(db, account.ID)
	require.NoError(t, err)
	require.Len(t, orgs, 1)
	org := orgs[0]
	require.Equal(t, account.Name, org.Name)
	factories, err := models.ListFactories(db, org.ID)
	require.NoError(t, err)
	require.Empty(t, factories)
	organizationList := cliAuthRequest(server, "GET", "/organizations", cookie, "", nil)
	require.Equal(t, 200, organizationList.Code, organizationList.Body.String())
	var listed []struct {
		ID                       uuid.UUID `json:"id"`
		InitialOnboardingPending bool      `json:"initialOnboardingPending"`
	}
	require.NoError(t, json.Unmarshal(organizationList.Body.Bytes(), &listed))
	require.Len(t, listed, 1)
	require.Equal(t, org.ID, listed[0].ID)
	require.True(t, listed[0].InitialOnboardingPending)
	org.Description = "Team projects"
	require.NoError(t, org.UpdateSettings(db))
	require.Equal(t, 204, cliAuthRequest(server, "DELETE", poll, "", token, nil).Code)
	require.Equal(t, 409, cliAuthRequest(server, "POST", browser, cookie, "", []byte("{}")).Code)
	require.Contains(t, cliAuthRequest(server, "GET", cliauth.OrganizationsPath, "", token, nil).Body.String(), org.ID.String())
	now := time.Now()
	require.NoError(t, db.Model(&models.CLIWorkspaceOnboarding{}).Where("account_id = ?", account.ID).Update("expires_at", now.Add(-time.Minute)).Error)
	_, err = models.DeleteExpiredCLIWorkspaceOnboardings(db, now, 100)
	require.NoError(t, err)
	require.Equal(t, 404, cliAuthRequest(server, "POST", browser, cookie, "", []byte("{}")).Code)
	_, retry := start("{}")
	retryResponse := cliAuthRequest(server, "POST", retry, cookie, "", []byte("{}"))
	require.Equal(t, 200, retryResponse.Code, retryResponse.Body.String())
	var retrySetup browserSetup
	require.NoError(t, json.Unmarshal(retryResponse.Body.Bytes(), &retrySetup))
	require.Equal(t, org.ID.String(), retrySetup.OrganizationID)
	body := "{\"organization_id\":\"" + org.ID.String() + "\",\"repository\":\"acme/api\"}"
	poll, browser = start(body)
	require.Equal(t, 400, cliAuthRequest(server, "POST", browser, cookie, "", []byte(`{"repository":"other/repo"}`)).Code)
	require.Equal(t, 200, cliAuthRequest(server, "POST", browser, cookie, "", []byte("{}")).Code)
	require.Contains(t, pollSetup(server, poll, token).Body.String(), "pending")
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 303, AccountLogin: "acme"}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{{RepositoryID: 404, FullName: "acme/api", DefaultBranch: "main"}}))
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(account.ID, models.ProviderGitHub, "606", "contributor", "", "")))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 404, []models.VCSProviderRepositoryCollaborator{{ProviderUserID: 606, ProviderLogin: "contributor"}}))
	rec := cliAuthRequest(server, "POST", browser, cookie, "", []byte("{}"))
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var pending browserSetup
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &pending))
	require.Equal(t, "pending", pending.Status)
	require.True(t, pending.ModelSources.GetBrowserSetupRequired())
	require.NotEmpty(t, pending.ModelSources.Connectable)
	require.Contains(t, pollSetup(server, poll, token).Body.String(), "pending")
	key := models.NewIntegration(uuid.New(), org.ID, "openai", "agent", nil)
	key.State = models.IntegrationStateReady
	require.NoError(t, db.Create(key).Error)
	server.registry.Integrations["openai"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		ListResources: func(string, core.ListResourcesContext) ([]core.IntegrationResource, error) {
			return []core.IntegrationResource{{Type: "model", ID: "gpt-5"}}, nil
		},
	})
	for range 2 {
		rec := cliAuthRequest(server, "POST", browser, cookie, "", []byte("{}"))
		require.Equal(t, 200, rec.Code, rec.Body.String())
		var ready cliauth.Onboarding
		require.NoError(t, json.Unmarshal(pollSetup(server, poll, token).Body.Bytes(), &ready))
		require.Equal(t, "ready", ready.Status)
		require.Equal(t, "acme/api", ready.Repository)
		require.Equal(t, org.ID.String(), ready.OrganizationID)
	}
	orgs, err = models.ListOrganizationsCreatedByAccount(db, account.ID)
	require.NoError(t, err)
	require.Len(t, orgs, 1)
	require.Equal(t, org.Name, orgs[0].Name)
	factories, err = models.ListFactories(db, org.ID)
	require.NoError(t, err)
	require.Empty(t, factories)
	require.NoError(t, db.Model(&models.CLIWorkspaceOnboarding{}).Where("account_id = ?", account.ID).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	require.Equal(t, 410, cliAuthRequest(server, "POST", browser, cookie, "", []byte("{}")).Code)
	require.Contains(t, pollSetup(server, poll, token).Body.String(), "expired")
	_, browser = start(body)
	require.Equal(t, 204, cliAuthRequest(server, "DELETE", cliauth.SessionPath, "", token, nil).Code)
	require.Equal(t, 401, cliAuthRequest(server, "POST", browser, cookie, "", []byte("{}")).Code)
}

// pollSetup issues a status poll with the in-memory throttle cleared, so tests
// can poll back to back.
func pollSetup(server *Server, path, token string) *httptest.ResponseRecorder {
	cliOnboardingPolls.mu.Lock()
	cliOnboardingPolls.entries = map[string]*cliPollEntry{}
	cliOnboardingPolls.mu.Unlock()
	return cliAuthRequest(server, "GET", path, "", token, nil)
}

func TestCLIWorkspaceSetupOffersBitbucketReconnectAcrossHandoff(t *testing.T) {
	r := support.Setup(t)
	server, account, cookie := setupTestServer(r, t)
	t.Setenv(config.EnvBitbucketForgeAppID, forgeTestAppID)
	t.Setenv(config.EnvBitbucketForgeInstallURL, "https://bitbucket.example/install")
	db := database.DB(t.Context())
	identity := models.NewAccountLinkedAccount(account.ID, models.ProviderBitbucket, uuid.NewString(), "writer", "Writer", "")
	require.NoError(t, models.SaveAccountLinkedAccount(db, identity))
	now := time.Now()
	require.NoError(t, db.Create(&models.BitbucketForgeInstallation{
		InstallationID: uuid.NewString(), WorkspaceUUID: uuid.NewString(), WorkspaceSlug: "my_team",
		SystemToken: []byte("expired"), TokenExpiresAt: now.Add(-time.Minute), LastDeliveryAt: now, InstalledAt: now,
	}).Error)
	bitbucketapp.SetSystemTokenSource(func(id string) (string, time.Time, error) {
		return bitbucketapp.LoadSystemToken(t.Context(), db, r.Encryptor, id, time.Now())
	})
	t.Cleanup(func() { bitbucketapp.SetSystemTokenSource(nil) })
	token := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, cookie))
	for _, repository := range []string{"my_team/app", ""} {
		input := cliauth.Onboarding{OrganizationID: r.Organization.ID.String(), RepositoryHost: "bitbucket.org", Repository: repository}
		body, err := json.Marshal(input)
		require.NoError(t, err)
		rec := cliAuthRequest(server, "POST", cliauth.OnboardingPath, "", token, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var grant cliauth.Onboarding
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &grant))

		poll := cliauth.OnboardingPath + "/"
		require.Equal(t, http.StatusOK, pollSetup(server, poll+grant.RequestID.String(), token).Code)
		requireCLICode(t, cliAuthRequest(server, "GET", poll+grant.RequestID.URN(), "", token, nil), http.StatusTooManyRequests, cliauth.SlowDown)

		path := cliauth.OnboardingAPIPath + grant.RequestID.String()
		rec = cliAuthRequest(server, "POST", path, cookie, "", []byte("{}"))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var setup browserSetup
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &setup))
		require.True(t, setup.RepositoryAccessRequired)
		require.Equal(t, "pending", setup.Status)
		require.Equal(t, input.RepositoryHost, setup.RepositoryHost)
		require.Equal(t, input.Repository, setup.Repository)
	}
}

func TestCLIWorkspaceSetupRechecksMembershipAndSSOAfterRedirect(t *testing.T) {
	r := support.Setup(t)
	server, account, cookie := setupTestServer(r, t)
	now := time.Now()
	connectionID := uuid.New()
	ssoCookie := func(claim string) string {
		token, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), now, time.Hour, map[string]string{authentication.SSOSessionClaim: claim})
		require.NoError(t, err)
		return token
	}
	policy := &cliApprovalSSO{requiredClaim: authentication.MergeSSOSession("", connectionID, now.Add(-time.Minute).Unix())}
	server.sso = policy
	token := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, ssoCookie(policy.requiredClaim)))
	input, err := json.Marshal(cliauth.Onboarding{OrganizationID: r.Organization.ID.String()})
	require.NoError(t, err)
	rec := cliAuthRequest(server, http.MethodPost, cliauth.OnboardingPath, "", token, input)
	require.Equal(t, http.StatusOK, rec.Code)
	var grant cliauth.Onboarding
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &grant))
	resume := func(browserCookie string) *httptest.ResponseRecorder {
		return cliAuthRequest(server, http.MethodPost, cliauth.OnboardingAPIPath+grant.RequestID.String(), browserCookie, "", []byte("{}"))
	}
	requireCLICode(t, resume(cookie), http.StatusUnauthorized, "sso_required")
	policy.requiredClaim = authentication.MergeSSOSession("", connectionID, now.Unix())
	freshBrowserCookie := ssoCookie(policy.requiredClaim)
	resumed := resume(freshBrowserCookie)
	require.Equal(t, http.StatusOK, resumed.Code, resumed.Body.String())
	db := database.DB(t.Context())
	member, err := models.FindActiveHumanUserByAccountAndOrganization(db, r.Organization.ID, account.ID)
	require.NoError(t, err)
	require.NoError(t, member.SoftDelete(db, time.Now(), ""))
	requireCLICode(t, resume(freshBrowserCookie), http.StatusNotFound, "organization_unavailable")
	request, err := models.FindCLIWorkspaceOnboarding(db, grant.RequestID, account.ID)
	require.NoError(t, err)
	require.Equal(t, "pending", request.Status)
}

func TestCLIWorkspaceSetupPreservesGitHubGrantMode(t *testing.T) {
	setGitHubAppEnvironment(t)
	r := support.Setup(t)
	server, account, cookie := setupTestServer(r, t)
	linked := models.NewAccountLinkedAccount(account.ID, models.ProviderGitHub, "606", "member", "", "")
	require.NoError(t, models.SaveAccountLinkedAccount(database.DB(t.Context()), linked))
	token := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, cookie))
	id := startWorkspaceSetupForTest(t, server, token, r.Organization.ID.String())

	install := cliAuthRequest(server, http.MethodPost, cliauth.OnboardingAPIPath+id.String(), cookie, "", []byte(`{"install":true,"grant_access":true}`))
	require.Equal(t, http.StatusOK, install.Code, install.Body.String())
	var setup browserSetup
	require.NoError(t, json.Unmarshal(install.Body.Bytes(), &setup))
	installURL, err := url.Parse(setup.InstallURL)
	require.NoError(t, err)
	state := installURL.Query().Get("state")
	require.NotEmpty(t, state)

	for _, action := range []string{"install", "request"} {
		t.Run(action, func(t *testing.T) {
			callback := httptest.NewRecorder()
			server.HandleGitHubAppSetup(callback, githubAppSetupRequest(action, state, ""))
			require.Equal(t, http.StatusFound, callback.Code, callback.Body.String())
			require.Equal(t, cliauth.OnboardingPage+id.String()+"?grant=1", callback.Header().Get("Location"))
		})
	}
}

func TestCLIWorkspaceSetupRejectsStaleBrowserAccount(t *testing.T) {
	for _, change := range []struct {
		name   string
		update func(*models.Account, *gorm.DB, time.Time) error
	}{
		{"blocked", (*models.Account).Block},
		{"password changed", (*models.Account).MarkPasswordChangedInTransaction},
	} {
		t.Run(change.name, func(t *testing.T) {
			r := support.Setup(t)
			server, _, _ := setupTestServer(r, t)
			account, err := models.CreateAccount("New member", support.RandomName("cli")+"@test.com")
			require.NoError(t, err)
			cookie, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), time.Now(), time.Hour)
			require.NoError(t, err)
			token := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, cookie))
			id := startWorkspaceSetupForTest(t, server, token, "")
			db := database.DB(t.Context())
			before, err := models.FindCLIWorkspaceOnboarding(db, id, account.ID)
			require.NoError(t, err)
			// Simulate a change after browser authentication loaded the account.
			current := *account
			require.NoError(t, change.update(&current, db, time.Now()))
			_, err = server.advanceWorkspaceSetup(t.Context(), account, enterprise.SSOAccessSession{AccountID: account.ID}, id, http.MethodPost, setupDecision{})
			var rejection *cliRequestError
			require.ErrorAs(t, err, &rejection)
			require.Equal(t, http.StatusUnauthorized, rejection.status)
			require.Equal(t, "sign_in_required", rejection.body.Code)
			after, err := models.FindCLIWorkspaceOnboarding(db, id, account.ID)
			require.NoError(t, err)
			require.Equal(t, before, after)
			orgs, err := models.ListOrganizationsCreatedByAccount(db, account.ID)
			require.NoError(t, err)
			require.Empty(t, orgs)
		})
	}
}

func TestCLIWorkspaceSetupRechecksStateAfterSlowProvider(t *testing.T) {
	for _, scenario := range []struct {
		name, code string
		status     int
		cancel     bool
		selection  bool
	}{
		{"cancel setup", "cancelled", http.StatusConflict, true, false},
		{"rotate password", "sign_in_required", http.StatusUnauthorized, false, false},
		{"newer repository host", "request_changed", http.StatusConflict, false, true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			r := support.Setup(t)
			server, account, cookie := setupTestServer(r, t)
			token := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, cookie))
			id := startWorkspaceSetupForTest(t, server, token, r.Organization.ID.String())
			db := database.DB(t.Context())
			before, err := models.FindCLIWorkspaceOnboarding(db, id, account.ID)
			require.NoError(t, err)

			t.Setenv(config.EnvBitbucketForgeAppID, forgeTestAppID)
			t.Setenv(config.EnvBitbucketForgeInstallURL, "https://bitbucket.example/install")
			linked := models.NewAccountLinkedAccount(account.ID, models.ProviderBitbucket, uuid.NewString(), "writer", "Writer", "")
			require.NoError(t, models.SaveAccountLinkedAccount(db, linked))
			now := time.Now()
			installation := models.BitbucketForgeInstallation{
				InstallationID: uuid.NewString(), WorkspaceUUID: uuid.NewString(), WorkspaceSlug: "acme",
				SystemToken: []byte("test"), TokenExpiresAt: now.Add(time.Hour), LastDeliveryAt: now, InstalledAt: now,
			}
			require.NoError(t, db.Create(&installation).Error)
			bitbucketapp.SetSystemTokenSource(func(string) (string, time.Time, error) {
				return "test-token", installation.TokenExpiresAt, nil
			})
			t.Cleanup(func() { bitbucketapp.SetSystemTokenSource(nil) })
			started := make(chan struct{}, 1)
			release, finish := context.WithCancel(t.Context())
			defer finish()
			repositoryID := uuid.NewString()
			directory := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/repositories/acme/api" {
					_, _ = fmt.Fprintf(w, `{"uuid":%q,"full_name":"acme/api","mainbranch":{"name":"main"}}`, repositoryID)
					return
				}
				if req.URL.Path == "/workspaces/acme/permissions/repositories" {
					started <- struct{}{}
					<-release.Done()
				}
				_, _ = w.Write([]byte(`{"values":[]}`))
			}))
			t.Cleanup(directory.Close)
			t.Cleanup(bitbucket.UseDirectory(bitbucket.Directory{BaseURL: directory.URL, HTTP: directory.Client()}))

			result := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				path := cliauth.OnboardingAPIPath + id.String()
				result <- cliAuthRequest(server, http.MethodPost, path, cookie, "", []byte(`{"repository":"acme/api","repository_host":"bitbucket.org"}`))
			}()
			select {
			case <-started:
			case rec := <-result:
				t.Fatalf("setup finished before calling Bitbucket: %d %s", rec.Code, rec.Body.String())
			case <-time.After(5 * time.Second):
				t.Fatal("setup did not call Bitbucket")
			}

			changeCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if scenario.selection {
				_, err := server.advanceWorkspaceSetup(changeCtx, account, enterprise.SSOAccessSession{AccountID: account.ID}, id, http.MethodPost, setupDecision{RepositoryHost: "github.com"})
				require.NoError(t, err)
				before.RepositoryHost = "github.com"
			} else if scenario.cancel {
				_, err := server.advanceWorkspaceSetup(changeCtx, account, enterprise.SSOAccessSession{AccountID: account.ID}, id, http.MethodPost, setupDecision{Cancel: true})
				require.NoError(t, err)
				before.Status = "cancelled"
			} else {
				current := *account
				require.NoError(t, current.MarkPasswordChangedInTransaction(db.WithContext(changeCtx), time.Now()))
			}
			finish()
			select {
			case rec := <-result:
				requireCLICode(t, rec, scenario.status, scenario.code)
			case <-time.After(5 * time.Second):
				t.Fatal("setup did not finish after Bitbucket returned")
			}
			after, err := models.FindCLIWorkspaceOnboarding(db, id, account.ID)
			require.NoError(t, err)
			require.Equal(t, before, after)
		})
	}
}

func startWorkspaceSetupForTest(t *testing.T, server *Server, token, org string) uuid.UUID {
	t.Helper()
	body, err := json.Marshal(cliauth.Onboarding{OrganizationID: org})
	require.NoError(t, err)
	rec := cliAuthRequest(server, http.MethodPost, cliauth.OnboardingPath, "", token, body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var grant cliauth.Onboarding
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &grant))
	return grant.RequestID
}
