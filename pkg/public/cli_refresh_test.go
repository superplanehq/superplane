package public

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestCLIRenewalSurvivesExpiredAccessAndDetectsReuse(t *testing.T) {
	resources := support.Setup(t)
	server, account, cookie := setupTestServer(resources, t)
	id, initial := renewableCLISignIn(t, server, account.ID, cookie)
	db := database.DB(t.Context())
	access := func(token string) int {
		return cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", token, nil).Code
	}
	before, err := models.FindCLIDeviceSession(db, id)
	require.NoError(t, err)
	now := time.Now()
	require.NoError(t, db.Model(before).Updates(map[string]any{"session_started_at": now.AddDate(0, 0, -30), "session_expires_at": now.Add(time.Minute), "refresh_token_expires_at": now.AddDate(0, 0, 150)}).Error)
	require.Equal(t, http.StatusOK, access(initial.AccessToken))
	after, err := models.FindCLIDeviceSession(db, id)
	require.NoError(t, err)
	require.WithinDuration(t, now.Add(time.Minute), *after.SessionExpiresAt, time.Second)
	require.NoError(t, db.Model(before).Update("session_expires_at", now.Add(-time.Minute)).Error)
	require.Equal(t, http.StatusUnauthorized, access(initial.AccessToken))
	_, err = models.DeleteExpiredCLIDeviceSessions(db, now, 1000)
	require.NoError(t, err)

	exchange := cliExchange(initial.RefreshToken)
	rotated := cliTokenGrant(t, postCLIRefresh(t, server, cliauth.RefreshPath, exchange))
	require.Equal(t, exchange.NextAccessToken, rotated.AccessToken)
	require.Equal(t, exchange.NextRefreshToken, rotated.RefreshToken)
	require.Equal(t, 15552000, rotated.RefreshExpiresIn)
	require.Equal(t, http.StatusOK, access(rotated.AccessToken))
	organization := map[string]string{"X-Organization-Id": resources.Organization.ID.String()}
	require.Equal(t, http.StatusOK, cliOrganizationRequest(server, cliauth.SessionPath, rotated.AccessToken, organization).Code)
	policy := &cliApprovalSSO{required: true}
	server.sso = policy
	requireCLICode(t, cliOrganizationRequest(server, cliauth.SessionPath, rotated.AccessToken, organization), http.StatusUnauthorized, "sso_required")
	policy.required = false
	require.NoError(t, resources.UserModel.SoftDelete(db, now, ""))
	requireCLICode(t, cliOrganizationRequest(server, cliauth.SessionPath, rotated.AccessToken, organization), http.StatusNotFound, "organization_unavailable")
	before, err = models.FindCLIDeviceSession(db, id)
	require.NoError(t, err)

	retry := cliTokenGrant(t, postCLIRefresh(t, server, cliauth.RefreshPath, exchange))
	require.Equal(t, rotated.AccessToken, retry.AccessToken)
	require.Equal(t, rotated.RefreshToken, retry.RefreshToken)
	after, err = models.FindCLIDeviceSession(db, id)
	require.NoError(t, err)
	require.Equal(t, before.SessionExpiresAt, after.SessionExpiresAt)
	require.Equal(t, before.RefreshTokenExpiresAt, after.RefreshTokenExpiresAt)

	require.NoError(t, db.Model(&models.CLIRefreshToken{}).Where("hash = ?", crypto.HashToken(initial.RefreshToken)).Update("retry_until", now.Add(-time.Minute)).Error)
	requireCLICode(t, postCLIRefresh(t, server, cliauth.RefreshPath, exchange), http.StatusUnauthorized, cliauth.InvalidGrant)
	require.Equal(t, http.StatusOK, access(rotated.AccessToken))

	// A client with only the consumed refresh secret cannot recover the pair.
	requireCLICode(t, postCLIRefresh(t, server, cliauth.RefreshPath, cliExchange(initial.RefreshToken)), http.StatusUnauthorized, cliauth.InvalidGrant)
	require.Equal(t, http.StatusUnauthorized, access(rotated.AccessToken))
	requireCLICode(t, postCLIRefresh(t, server, cliauth.RefreshPath, cliExchange(rotated.RefreshToken)), http.StatusUnauthorized, cliauth.InvalidGrant)
	_, err = models.DeleteExpiredCLIDeviceSessions(db, *after.RefreshTokenExpiresAt, 1000)
	require.NoError(t, err)
	_, err = models.FindCLIDeviceSession(db, id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestCLIRenewalKeepsOriginalSSOProof(t *testing.T) {
	resources := support.Setup(t)
	server, account, _ := setupTestServer(resources, t)
	now := time.Now()
	connectionID := uuid.New()
	claim := func(at time.Time) string {
		return authentication.MergeSSOSession("", authentication.SSOSession{ConnectionID: connectionID, AuthUnix: at.Unix()})
	}
	original := claim(now.Add(-time.Minute))
	cookie, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), now, time.Hour, map[string]string{authentication.SSOSessionClaim: original})
	require.NoError(t, err)
	policy := &cliApprovalSSO{requiredClaim: original}
	server.sso = policy
	id, initial := renewableCLISignIn(t, server, account.ID, cookie)
	db := database.DB(t.Context())
	before, err := models.FindCLIDeviceSession(db, id)
	require.NoError(t, err)
	require.Equal(t, original, before.SSO)
	require.NoError(t, db.Model(before).Update("session_expires_at", now.Add(-time.Minute)).Error)

	rotated := cliTokenGrant(t, postCLIRefresh(t, server, cliauth.RefreshPath, cliExchange(initial.RefreshToken)))
	after, err := models.FindCLIDeviceSession(db, id)
	require.NoError(t, err)
	require.Equal(t, original, after.SSO)
	require.Equal(t, before.SessionStartedAt, after.SessionStartedAt)
	organization := map[string]string{"X-Organization-Id": resources.Organization.ID.String()}
	session := func() *httptest.ResponseRecorder {
		return cliOrganizationRequest(server, cliauth.SessionPath, rotated.AccessToken, organization)
	}
	require.Equal(t, http.StatusOK, session().Code)

	// Renewal must not count as a newer SSO sign-in.
	policy.requiredClaim = claim(now)
	requireCLICode(t, session(), http.StatusUnauthorized, "sso_required")
}

func TestCLIRenewalLimitsNewRotations(t *testing.T) {
	server, account, cookie := setupTestServer(support.Setup(t), t)
	id, initial := renewableCLISignIn(t, server, account.ID, cookie)
	db := database.DB(t.Context())
	exchange := cliExchange(initial.RefreshToken)
	requireCLICode(t, postCLIRefresh(t, server, cliauth.RefreshPath, exchange), http.StatusTooManyRequests, "rate_limited")

	require.NoError(t, db.Model(&models.CLIDeviceSession{ID: id}).Update("session_expires_at", time.Now().Add(6*time.Hour)).Error)
	repeatedPair := cliauth.RefreshExchange{RefreshToken: initial.RefreshToken, NextAccessToken: initial.AccessToken, NextRefreshToken: initial.RefreshToken}
	requireCLICode(t, postCLIRefresh(t, server, cliauth.RefreshPath, repeatedPair), http.StatusBadRequest, "invalid_successor")
	rotated := cliTokenGrant(t, postCLIRefresh(t, server, cliauth.RefreshPath, exchange))
	// Simulate a lost response followed by a retry late in the cooldown.
	age := 55 * time.Minute
	session, err := models.FindCLIDeviceSession(db, id)
	require.NoError(t, err)
	accessDeadline := session.SessionExpiresAt.Add(-age)
	refreshDeadline := session.RefreshTokenExpiresAt.Add(-age)
	require.NoError(t, db.Model(session).Updates(map[string]any{
		"session_expires_at": accessDeadline, "refresh_token_expires_at": refreshDeadline,
	}).Error)
	reservation, err := models.FindCLIRefreshToken(db, crypto.HashToken(initial.RefreshToken))
	require.NoError(t, err)
	require.NoError(t, db.Model(reservation).Update("retry_until", reservation.RetryUntil.Add(-age)).Error)

	requireCLICode(t, postCLIRefresh(t, server, cliauth.RefreshPath, cliExchange(rotated.RefreshToken)), http.StatusTooManyRequests, "rate_limited")
	retry := cliTokenGrant(t, postCLIRefresh(t, server, cliauth.RefreshPath, exchange))
	require.Equal(t, rotated.AccessToken, retry.AccessToken)
	require.Equal(t, rotated.RefreshToken, retry.RefreshToken)
	session, err = models.FindCLIDeviceSession(db, id)
	require.NoError(t, err)
	require.True(t, session.SessionExpiresAt.Equal(accessDeadline))
	require.True(t, session.RefreshTokenExpiresAt.Equal(refreshDeadline))
	require.Equal(t, http.StatusNoContent, postCLIRefresh(t, server, cliauth.RevokePath, exchange).Code)
}

func TestCLIRenewalRejectsInvalidatedSessions(t *testing.T) {
	for _, reason := range []string{"expired", "remote logout", "pending logout before commit", "pending logout", "pending logout after cleanup", "password change", "blocked"} {
		t.Run(reason, func(t *testing.T) {
			server, account, cookie := setupTestServer(support.Setup(t), t)
			id, grant := renewableCLISignIn(t, server, account.ID, cookie)
			db := database.DB(t.Context())
			session, err := models.FindCLIDeviceSession(db, id)
			require.NoError(t, err)
			now := time.Now()
			switch reason {
			case "expired":
				require.NoError(t, db.Model(session).Updates(map[string]any{"session_expires_at": now, "refresh_token_expires_at": now}).Error)
			case "remote logout":
				require.NoError(t, db.Model(session).Update("session_expires_at", now).Error)
				require.Equal(t, http.StatusNoContent, cliAuthRequest(server, http.MethodDelete, cliauth.SessionPath, "", grant.AccessToken, nil).Code)
			case "pending logout before commit":
				require.Equal(t, http.StatusNoContent, postCLIRefresh(t, server, cliauth.RevokePath, cliExchange(grant.RefreshToken)).Code)
			case "pending logout", "pending logout after cleanup":
				exchange := cliExchange(grant.RefreshToken)
				require.NoError(t, db.Model(session).Update("session_expires_at", now).Error)
				grant = cliTokenGrant(t, postCLIRefresh(t, server, cliauth.RefreshPath, exchange))
				if reason == "pending logout after cleanup" {
					require.NoError(t, db.Model(&models.CLIRefreshToken{}).Where("hash = ?", crypto.HashToken(exchange.RefreshToken)).
						Updates(map[string]any{"retain_until": now, "retry_until": now}).Error)
					require.NoError(t, models.DeleteExpiredCLIRefreshTokens(db, now, 100))
					wrongProof := exchange
					wrongProof.NextAccessToken = cliauth.NewSecret(cliauth.CredentialPrefix)
					requireCLICode(t, postCLIRefresh(t, server, cliauth.RevokePath, wrongProof), http.StatusUnauthorized, cliauth.InvalidGrant)
				}
				revoked := postCLIRefresh(t, server, cliauth.RevokePath, exchange)
				require.Equal(t, http.StatusNoContent, revoked.Code)
				require.Empty(t, revoked.Body.String())
			case "password change":
				require.NoError(t, account.MarkPasswordChangedInTransaction(db, now))
			case "blocked":
				require.NoError(t, account.Block(db, now))
			}
			require.Equal(t, http.StatusUnauthorized, cliAuthRequest(server, http.MethodGet, cliauth.SessionPath, "", grant.AccessToken, nil).Code)
			requireCLICode(t, postCLIRefresh(t, server, cliauth.RefreshPath, cliExchange(grant.RefreshToken)), http.StatusUnauthorized, cliauth.InvalidGrant)
		})
	}
}

func renewableCLISignIn(t *testing.T, server *Server, accountID uuid.UUID, cookie string) (uuid.UUID, cliauth.TokenGrant) {
	t.Helper()
	start := cliAuthRequest(server, http.MethodPost, cliauth.DevicePath, "", "", []byte(`{"refresh":true}`))
	require.Equal(t, http.StatusOK, start.Code, start.Body.String())
	var device cliauth.DeviceGrant
	require.NoError(t, json.Unmarshal(start.Body.Bytes(), &device))
	approved := cliAuthRequest(server, http.MethodPost, cliauth.ApprovalAPIPath+device.RequestID.String(), cookie, "", cliDecisionForTest(t, "approve", accountID, device.UserCode))
	require.Equal(t, http.StatusOK, approved.Code, approved.Body.String())
	grant := cliTokenGrant(t, cliAuthRequest(server, http.MethodPost, cliauth.TokenPath, "", "", cliProofForTest(t, device)))
	require.Equal(t, accountID, grant.AccountID)
	require.Equal(t, 28800, grant.ExpiresIn)
	require.Equal(t, 15552000, grant.RefreshExpiresIn)
	return device.RequestID, grant
}

func cliExchange(refresh string) cliauth.RefreshExchange {
	return cliauth.RefreshExchange{RefreshToken: refresh, NextAccessToken: cliauth.NewSecret(cliauth.CredentialPrefix), NextRefreshToken: cliauth.NewSecret(cliauth.RefreshPrefix)}
}

func postCLIRefresh(t *testing.T, server *Server, path string, exchange cliauth.RefreshExchange) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(exchange)
	require.NoError(t, err)
	return cliAuthRequest(server, http.MethodPost, path, "", "", body)
}

func cliTokenGrant(t *testing.T, response *httptest.ResponseRecorder) cliauth.TokenGrant {
	t.Helper()
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	var grant cliauth.TokenGrant
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &grant))
	return grant
}
