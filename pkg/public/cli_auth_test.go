package public

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/grpc/actions/organizations"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestCLIDeviceApprovalCanOnlyBeRedeemedOnce(t *testing.T) {
	resources := support.Setup(t)
	const displayName = "Platform Engineering"
	require.NoError(t, database.DB(t.Context()).Model(resources.Organization).Update("name", displayName).Error)
	server, account, cookie := setupTestServer(resources, t)
	grant := startCLIDeviceForTest(t, server)
	decisionPath := cliauth.ApprovalAPIPath + grant.RequestID.String()
	decision := cliDecisionForTest(t, "approve", account.ID, &resources.Organization.ID, grant.UserCode)
	require.Equal(t, http.StatusUnauthorized, cliAuthRequest(server, http.MethodPost, decisionPath, "", "", decision).Code)

	view := cliAuthRequest(server, http.MethodGet, decisionPath, cookie, "", nil)
	require.Equal(t, http.StatusOK, view.Code)
	var approval struct {
		AccountID     uuid.UUID `json:"account_id"`
		Email         string    `json:"email"`
		RequestedAt   time.Time `json:"requested_at"`
		Organizations []struct {
			Name string `json:"name"`
			Slug string `json:"slug"`
		} `json:"organizations"`
	}
	require.NoError(t, json.Unmarshal(view.Body.Bytes(), &approval))
	require.Equal(t, account.ID, approval.AccountID)
	require.Equal(t, account.Email, approval.Email)
	require.WithinDuration(t, time.Now(), approval.RequestedAt, time.Minute)
	require.Len(t, approval.Organizations, 1)
	require.Equal(t, displayName, approval.Organizations[0].Name)
	require.Equal(t, resources.Organization.Slug, approval.Organizations[0].Slug)
	require.NotContains(t, view.Body.String(), "user_code")
	require.NotContains(t, view.Body.String(), grant.UserCode)

	policy := &cliApprovalSSO{required: true}
	server.sso = policy
	sso := cliAuthRequest(server, http.MethodPost, decisionPath, cookie, "", decision)
	require.Equal(t, http.StatusUnauthorized, sso.Code)
	var challenge cliauth.Error
	require.NoError(t, json.Unmarshal(sso.Body.Bytes(), &challenge))
	require.Equal(t, "sso_required", challenge.Code)
	require.Equal(t, challenge.StartURL, sso.Header().Get("X-SuperPlane-SSO-Start"))
	redirect, err := url.Parse(challenge.StartURL)
	require.NoError(t, err)
	require.Equal(t, cliauth.AuthorizePath+grant.RequestID.String(), redirect.Query().Get("redirect"))

	policy.required = false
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

		var grant struct {
			AccessToken      string    `json:"access_token"`
			UserID           uuid.UUID `json:"user_id"`
			Organization     string    `json:"organization"`
			OrganizationSlug string    `json:"organization_slug"`
		}
		require.NoError(t, json.Unmarshal(result.Body.Bytes(), &grant))
		require.NotEmpty(t, grant.AccessToken)
		require.Equal(t, resources.User, grant.UserID)
		require.Equal(t, displayName, grant.Organization)
		require.Equal(t, resources.Organization.Slug, grant.OrganizationSlug)

		policy.required = true
		rec := cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", grant.AccessToken, nil)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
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

			body := cliDecisionForTest(t, decision, account.ID, &resources.Organization.ID, grant.UserCode)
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
	wrong := cliDecisionForTest(t, "approve", account.ID, &resources.Organization.ID, "0000-0000")
	otherWrong := cliDecisionForTest(t, "approve", other.ID, &resources.Organization.ID, "0000-0000")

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
	correct := cliDecisionForTest(t, "approve", account.ID, &resources.Organization.ID, grant.UserCode)
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, path, cookie, "", correct), http.StatusConflict, "request_closed")
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", cliProofForTest(t, grant)), http.StatusBadRequest, cliauth.AccessDenied)
}

func TestCLIDeviceApprovalRequiresAMembership(t *testing.T) {
	resources := support.Setup(t)
	server, _, _ := setupTestServer(resources, t)
	account, err := models.CreateAccount("No Organizations", support.RandomName("no-org")+"@test.com")
	require.NoError(t, err)
	cookie, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)

	grant := startCLIDeviceForTest(t, server)
	path := cliauth.ApprovalAPIPath + grant.RequestID.String()
	withoutOrganization := cliDecisionForTest(t, "approve", account.ID, nil, grant.UserCode)
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, path, cookie, "", withoutOrganization), http.StatusBadRequest, "organization_required")
	otherOrganization := cliDecisionForTest(t, "approve", account.ID, &resources.Organization.ID, grant.UserCode)
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, path, cookie, "", otherOrganization), http.StatusForbidden, "organization_unavailable")
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", cliProofForTest(t, grant)), http.StatusBadRequest, cliauth.Pending)
}

func TestCLIDeviceApprovalRequiresARequestStartedAfterFirstMembership(t *testing.T) {
	resources := support.Setup(t)
	server, existing, existingCookie := setupTestServer(resources, t)
	account, err := models.CreateAccount("New Member", support.RandomName("new-member")+"@test.com")
	require.NoError(t, err)
	cookie, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)

	grant := startCLIDeviceForTest(t, server)
	path := cliauth.ApprovalAPIPath + grant.RequestID.String()
	view := cliAuthRequest(server, http.MethodGet, path, cookie, "", nil)
	require.Equal(t, http.StatusOK, view.Code, view.Body.String())
	var approval struct {
		Organizations []json.RawMessage `json:"organizations"`
	}
	require.NoError(t, json.Unmarshal(view.Body.Bytes(), &approval))
	require.Empty(t, approval.Organizations)

	_, err = models.CreateUser(resources.Organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	requireCLICode(t, cliAuthRequest(server, http.MethodGet, path, cookie, "", nil), http.StatusConflict, "new_request_required")
	body := cliDecisionForTest(t, "approve", account.ID, &resources.Organization.ID, grant.UserCode)
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, path, cookie, "", body), http.StatusConflict, "new_request_required")

	// The first account's membership changes do not close the request for
	// another eligible account that can confirm the terminal code.
	body = cliDecisionForTest(t, "approve", existing.ID, &resources.Organization.ID, grant.UserCode)
	approved := cliAuthRequest(server, http.MethodPost, path, existingCookie, "", body)
	require.Equal(t, http.StatusOK, approved.Code, approved.Body.String())

	restarted := approveCLIDeviceForTest(t, server, account.ID, resources.Organization.ID, cookie)
	redeemCLIDeviceForTest(t, server, restarted)
}

func TestCLIDeviceApprovalRequiresARequestStartedAfterRejoining(t *testing.T) {
	resources := support.Setup(t)
	server, account, cookie := setupTestServer(resources, t)
	db := database.DB(t.Context())

	grant := startCLIDeviceForTest(t, server)
	path := cliauth.ApprovalAPIPath + grant.RequestID.String()

	require.NoError(t, resources.UserModel.SoftDelete(db, time.Now(), ""))
	view := cliAuthRequest(server, http.MethodGet, path, cookie, "", nil)
	require.Equal(t, http.StatusOK, view.Code, view.Body.String())
	require.NoError(t, resources.UserModel.RestoreInTransaction(db))

	requireCLICode(t, cliAuthRequest(server, http.MethodGet, path, cookie, "", nil), http.StatusConflict, "new_request_required")
	body := cliDecisionForTest(t, "approve", account.ID, &resources.Organization.ID, grant.UserCode)
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, path, cookie, "", body), http.StatusConflict, "new_request_required")
	restarted := approveCLIDeviceForTest(t, server, account.ID, resources.Organization.ID, cookie)
	redeemCLIDeviceForTest(t, server, restarted)
}

func TestCLIDeviceApprovalKeepsExistingMembershipEligibility(t *testing.T) {
	resources := support.Setup(t)
	server, account, cookie := setupTestServer(resources, t)
	db := database.DB(t.Context())
	require.NoError(t, db.Model(resources.UserModel).UpdateColumn("membership_started_at", nil).Error)

	grant := startCLIDeviceForTest(t, server)
	path := cliauth.ApprovalAPIPath + grant.RequestID.String()
	require.NoError(t, db.Model(resources.UserModel).Update("name", "Updated Name").Error)
	require.NoError(t, resources.UserModel.RestoreInTransaction(db))
	other, err := models.CreateOrganization(support.RandomName("other-org"), "")
	require.NoError(t, err)
	_, err = models.CreateUser(other.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)

	view := cliAuthRequest(server, http.MethodGet, path, cookie, "", nil)
	require.Equal(t, http.StatusOK, view.Code, view.Body.String())
	body := cliDecisionForTest(t, "approve", account.ID, &other.ID, grant.UserCode)
	approved := cliAuthRequest(server, http.MethodPost, path, cookie, "", body)
	require.Equal(t, http.StatusOK, approved.Code, approved.Body.String())

	response := cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", cliProofForTest(t, grant))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var credential cliauth.TokenGrant
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &credential))
	require.Equal(t, &other.ID, credential.OrganizationID)
}

func TestCLIDeviceMembershipRemovalRevokesApprovedAndRedeemedSessions(t *testing.T) {
	resources := support.Setup(t)
	server, account, cookie := setupTestServer(resources, t)
	other, err := models.CreateOrganization(support.RandomName("other-org"), "")
	require.NoError(t, err)
	_, err = models.CreateUser(other.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	db := database.DB(t.Context())

	approved := approveCLIDeviceForTest(t, server, account.ID, resources.Organization.ID, cookie)
	redeemed := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, resources.Organization.ID, cookie))
	unaffected := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, other.ID, cookie))

	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, resources.UserModel.SoftDelete(tx, time.Now(), ""))
	require.NoError(t, tx.Rollback().Error)
	require.Equal(t, http.StatusOK, cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", redeemed, nil).Code)

	require.NoError(t, resources.UserModel.SoftDelete(db, time.Now(), ""))
	require.NoError(t, resources.UserModel.RestoreInTransaction(db))
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", cliProofForTest(t, approved)), http.StatusBadRequest, cliauth.AccessDenied)
	require.Equal(t, http.StatusUnauthorized, cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", redeemed, nil).Code)
	require.Equal(t, http.StatusOK, cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", unaffected, nil).Code)
	newToken := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, resources.Organization.ID, cookie))
	require.Equal(t, http.StatusOK, cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", newToken, nil).Code)
}

func TestCLIDeviceApprovalRacingWithMembershipRemoval(t *testing.T) {
	resources := support.Setup(t)
	server, _, _ := setupTestServer(resources, t)
	member := support.CreateUser(t, resources, resources.Organization.ID)
	cookie, err := authentication.GenerateAccountToken(server.jwt, member.AccountID.String(), time.Now(), time.Hour)
	require.NoError(t, err)
	grant := startCLIDeviceForTest(t, server)
	path := cliauth.ApprovalAPIPath + grant.RequestID.String()
	body := cliDecisionForTest(t, "approve", *member.AccountID, &resources.Organization.ID, grant.UserCode)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var attempts sync.WaitGroup
	start := make(chan struct{})
	var approval *httptest.ResponseRecorder
	var removalErr error
	attempts.Go(func() {
		<-start
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "account_token", Value: cookie})
		approval = httptest.NewRecorder()
		server.Router.ServeHTTP(approval, req)
	})
	attempts.Go(func() {
		<-start
		_, removalErr = organizations.RemoveUser(ctx, resources.AuthService, resources.Organization.ID.String(), member.ID.String())
	})
	close(start)
	attempts.Wait()
	require.NoError(t, removalErr)

	if approval.Code == http.StatusOK {
		requireCLICode(t, cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", cliProofForTest(t, grant)), http.StatusBadRequest, cliauth.AccessDenied)
		return
	}
	requireCLICode(t, approval, http.StatusForbidden, "organization_unavailable")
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

	grant := approveCLIDeviceForTest(t, server, account.ID, resources.Organization.ID, cookie)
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

	unredeemed := approveCLIDeviceForTest(t, server, account.ID, resources.Organization.ID, cookie)
	expired := now.Add(-authentication.AccountSessionMaxAge()).Add(-time.Minute)
	require.NoError(t, db.Model(&models.CLIDeviceSession{}).Where("id IN ?", []uuid.UUID{grant.RequestID, unredeemed.RequestID}).Update("session_started_at", expired).Error)
	require.Equal(t, http.StatusUnauthorized, cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", token, nil).Code)
	requireCLICode(t, cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", cliProofForTest(t, unredeemed)), http.StatusBadRequest, cliauth.Expired)
}

func TestCLIDevicePasswordChangeInvalidatesApprovedAndRedeemedSessions(t *testing.T) {
	resources := support.Setup(t)
	server, account, cookie := setupTestServer(resources, t)
	approved := approveCLIDeviceForTest(t, server, account.ID, resources.Organization.ID, cookie)
	token := redeemCLIDeviceForTest(t, server, approveCLIDeviceForTest(t, server, account.ID, resources.Organization.ID, cookie))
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

func approveCLIDeviceForTest(t *testing.T, server *Server, accountID, orgID uuid.UUID, cookie string) cliauth.DeviceGrant {
	t.Helper()
	grant := startCLIDeviceForTest(t, server)
	body := cliDecisionForTest(t, "approve", accountID, &orgID, grant.UserCode)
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

func cliDecisionForTest(t *testing.T, decision string, accountID uuid.UUID, orgID *uuid.UUID, userCode string) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"decision": decision, "account_id": accountID, "organization_id": orgID, "user_code": userCode,
	})
	require.NoError(t, err)
	return body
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
	required bool
}

func (policy *cliApprovalSSO) CheckOrganizationAccess(context.Context, *models.User, enterprise.SSOAccessSession) (*enterprise.SSORequired, error) {
	if policy.required {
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
