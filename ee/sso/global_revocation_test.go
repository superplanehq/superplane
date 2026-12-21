package sso

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	jwtLib "github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

func TestGlobalTokenRevocationIgnoresDiscoveryTraffic(t *testing.T) {
	f, fake, conn := signedInOIDCConnection(t)
	for range 11 {
		request := httptest.NewRequest(http.MethodPost, "/auth/sso/discover", strings.NewReader(`{"email":"owner@example.com"}`))
		f.service.AuthHandler().ServeHTTP(httptest.NewRecorder(), request)
	}
	token := signGlobalRevocation(t, fake.key, globalClaims(fake.issuer, revocationAudience(f, conn), "client-1"), globalRevocationType)
	recorder, _ := postGlobalRevocation(t, f, conn.ID, "Bearer "+token, issSubBody(t, fake.issuer, fake.subject))
	require.Equal(t, http.StatusNoContent, recorder.Code)
	identity, err := models.FindSSOIdentityByIDPSubject(database.Conn(), conn.ID, fake.subject)
	require.NoError(t, err)
	require.NotNil(t, identity.SessionsRevokedAt)
}

func TestGlobalTokenRevocationLimitsOnlyAuthenticatedConnectionTraffic(t *testing.T) {
	f, fake, conn := signedInOIDCConnection(t)
	body := issSubBody(t, fake.issuer, fake.subject)
	for range 11 {
		recorder, _ := postGlobalRevocation(t, f, conn.ID, "Bearer invalid", body)
		require.Equal(t, http.StatusUnauthorized, recorder.Code)
	}
	for range 10 {
		token := signGlobalRevocation(t, fake.key, globalClaims(fake.issuer, revocationAudience(f, conn), "client-1"), globalRevocationType)
		recorder, _ := postGlobalRevocation(t, f, conn.ID, "Bearer "+token, body)
		require.Equal(t, http.StatusNoContent, recorder.Code)
	}
	token := signGlobalRevocation(t, fake.key, globalClaims(fake.issuer, revocationAudience(f, conn), "client-1"), globalRevocationType)
	recorder, _ := postGlobalRevocation(t, f, conn.ID, "Bearer "+token, body)
	require.Equal(t, http.StatusTooManyRequests, recorder.Code)
	other, otherFake, otherConn := signedInOIDCConnection(t)
	// Use the same service and proxy address for the other connection.
	other.service = f.service
	token = signGlobalRevocation(t, otherFake.key, globalClaims(otherFake.issuer, revocationAudience(other, otherConn), "client-1"), globalRevocationType)
	recorder, _ = postGlobalRevocation(t, other, otherConn.ID, "Bearer "+token, issSubBody(t, otherFake.issuer, otherFake.subject))
	require.Equal(t, http.StatusNoContent, recorder.Code)
}

func TestSessionRevocationWaitsForIdentityBeforeProviderSessions(t *testing.T) {
	_, fake, conn := signedInOIDCConnection(t)
	identity, err := models.FindSSOIdentityByIDPSubject(database.Conn(), conn.ID, fake.subject)
	require.NoError(t, err)
	blocker := database.Conn().Begin()
	require.NoError(t, blocker.Error)
	defer blocker.Rollback()
	_, err = models.LockSSOIdentity(blocker, conn.ID, identity.ID)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tx := database.DB(ctx).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	var pid int
	require.NoError(t, tx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	finished := make(chan error, 1)
	go func() { finished <- identity.RevokeSessions(tx, time.Now()) }()
	require.Eventually(t, func() bool {
		var waiting bool
		err := database.Conn().Raw("SELECT wait_event_type = 'Lock' FROM pg_stat_activity WHERE pid = ?", pid).Scan(&waiting).Error
		return err == nil && waiting
	}, 5*time.Second, 10*time.Millisecond)
	// A sign-in that holds the identity can still replace its provider session.
	require.NoError(t, blocker.Exec("SELECT id FROM sso_identity_sessions WHERE identity_id = ? FOR UPDATE NOWAIT", identity.ID).Error)
	require.NoError(t, blocker.Commit().Error)
	require.NoError(t, <-finished)
	require.NoError(t, tx.Commit().Error)
}

func TestLogoutReplayConsumptionLeavesExpiredRowsForCleanup(t *testing.T) {
	_, _, conn := signedInOIDCConnection(t)
	tx := database.Conn().Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	expired := models.SSOLogoutReplay{ConnectionID: conn.ID, Namespace: models.SSOLogoutReplayUniversal, JTI: uuid.NewString(), ExpiresAt: time.Now().Add(-time.Hour)}
	require.NoError(t, tx.Create(&expired).Error)
	fresh, err := models.ConsumeSSOLogoutReplay(tx, conn.ID, models.SSOLogoutReplayUniversal, uuid.NewString(), time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.True(t, fresh)
	var count int64
	require.NoError(t, tx.Model(&models.SSOLogoutReplay{}).Where("connection_id = ? AND jti = ?", conn.ID, expired.JTI).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestLogoutReplayCleanupIsBoundedAndPreservesLiveTokens(t *testing.T) {
	_, _, conn := signedInOIDCConnection(t)
	tx := database.Conn().Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	// Isolate the cleanup batch from receipts left by other test fixtures.
	require.NoError(t, tx.Exec("DELETE FROM sso_logout_replays").Error)
	now := time.Now()
	sharedID := uuid.NewString()
	fresh, err := models.ConsumeSSOLogoutReplay(tx, conn.ID, models.SSOLogoutReplayBackchannel, sharedID, now.Add(time.Hour))
	require.NoError(t, err)
	require.True(t, fresh)
	for _, id := range []string{sharedID, uuid.NewString(), uuid.NewString(), uuid.NewString()} {
		fresh, err := models.ConsumeSSOLogoutReplay(tx, conn.ID, models.SSOLogoutReplayUniversal, id, now.Add(-time.Hour))
		require.NoError(t, err)
		require.True(t, fresh)
	}
	for _, batch := range []struct {
		limit   int
		deleted int64
	}{{0, 0}, {2, 2}, {2, 2}, {2, 0}} {
		deleted, err := models.DeleteExpiredSSOLogoutReplays(tx, now, batch.limit)
		require.NoError(t, err)
		require.Equal(t, batch.deleted, deleted)
	}
	var remaining []models.SSOLogoutReplay
	require.NoError(t, tx.Find(&remaining).Error)
	require.Len(t, remaining, 1)
	require.Equal(t, models.SSOLogoutReplayBackchannel, remaining[0].Namespace)
	require.Equal(t, sharedID, remaining[0].JTI)
}

func TestLogoutReplayConsumptionRollsBack(t *testing.T) {
	_, _, conn := signedInOIDCConnection(t)
	db := database.DB(t.Context())
	jti := uuid.NewString()
	expiresAt := time.Now().Add(time.Hour)
	revokeErr := errors.New("revocation failed")
	err := db.Transaction(func(tx *gorm.DB) error {
		fresh, err := models.ConsumeSSOLogoutReplay(tx, conn.ID, models.SSOLogoutReplayBackchannel, jti, expiresAt)
		require.NoError(t, err)
		require.True(t, fresh)
		return revokeErr
	})
	require.ErrorIs(t, err, revokeErr)
	fresh, err := models.ConsumeSSOLogoutReplay(db, conn.ID, models.SSOLogoutReplayBackchannel, jti, expiresAt)
	require.NoError(t, err)
	require.True(t, fresh)
}

func TestBackchannelReplaySurvivesCleanupAtFinalAcceptanceBoundary(t *testing.T) {
	f, fake, conn := signedInOIDCConnection(t)
	current := time.Now().Truncate(time.Second)
	f.service.Now = func() time.Time { return current }
	f.service.adapter.Now = f.service.Now
	issuedAt := current.Add(time.Minute)
	token := signLogoutToken(t, fake, jwtLib.MapClaims{
		"exp":    nil,
		"iat":    issuedAt.Unix(),
		"sid":    nil,
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	})
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, token).Code)
	db := database.DB(t.Context())
	firstCutoff := current
	current = issuedAt.Add(5 * time.Minute)
	// The cleanup worker can be ahead of the API clock at the inclusive age limit.
	_, err := models.DeleteExpiredSSOLogoutReplays(db, current.Add(2*time.Minute), 100)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, token).Code)
	identity, err := models.FindSSOIdentityByIDPSubject(db, conn.ID, fake.subject)
	require.NoError(t, err)
	require.NotNil(t, identity.SessionsRevokedAt)
	require.True(t, identity.SessionsRevokedAt.Equal(firstCutoff))

	current = current.Add(time.Second)
	require.Equal(t, http.StatusBadRequest, postLogout(f, conn.ID, token).Code)
}

func TestGlobalTokenRevocationRejectsAnInvalidToken(t *testing.T) {
	f, fake, conn := signedInOIDCConnection(t)
	audience := revocationAudience(f, conn)
	body := issSubBody(t, fake.issuer+"/", fake.subject)

	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	expired := globalClaims(fake.issuer, audience, "client-1")
	expired["exp"] = time.Now().Add(-3 * time.Minute).Unix()
	expired["iat"] = time.Now().Add(-4 * time.Minute).Unix()
	notYetValid := globalClaims(fake.issuer, audience, "client-1")
	notYetValid["iat"] = time.Now().Add(3 * time.Minute).Unix()
	notYetValid["nbf"] = time.Now().Add(3 * time.Minute).Unix()
	notYetValid["exp"] = time.Now().Add(10 * time.Minute).Unix()
	missingJTI := globalClaims(fake.issuer, audience, "client-1")
	delete(missingJTI, "jti")

	cases := []struct {
		name   string
		token  string
		raw    string
		detail string
	}{
		{name: "wrong audience", detail: "audience", token: signGlobalRevocation(t, fake.key, globalClaims(fake.issuer, "https://evil.example/logout", "client-1"), globalRevocationType)},
		{name: "wrong issuer", detail: "issuer", token: signGlobalRevocation(t, fake.key, globalClaims("https://evil.example", audience, "client-1"), globalRevocationType)},
		{name: "expired", detail: "expired", token: signGlobalRevocation(t, fake.key, expired, globalRevocationType)},
		{name: "not yet valid", detail: "not_yet_valid", token: signGlobalRevocation(t, fake.key, notYetValid, globalRevocationType)},
		{name: "bad signature", detail: "signature", token: signGlobalRevocation(t, otherKey, globalClaims(fake.issuer, audience, "client-1"), globalRevocationType)},
		{name: "refused type", detail: "type", token: signGlobalRevocation(t, fake.key, globalClaims(fake.issuer, audience, "client-1"), "logout+jwt")},
		{name: "missing jti", detail: "jti_missing", token: signGlobalRevocation(t, fake.key, missingJTI, globalRevocationType)},
		{name: "missing header", raw: ""},
		{name: "subject is not the client", detail: "subject", token: signGlobalRevocation(t, fake.key, globalClaims(fake.issuer, audience, "other-client"), globalRevocationType)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			header := tc.raw
			if tc.token != "" {
				header = "Bearer " + tc.token
			}
			recorder, fields := postGlobalRevocation(t, f, conn.ID, header, body)
			require.Equal(t, http.StatusUnauthorized, recorder.Code)
			require.Empty(t, recorder.Body.String())
			require.Equal(t, "auth", fields["sso_failure_reason"])
			if tc.detail == "" {
				_, logged := fields["sso_failure_detail"]
				require.False(t, logged)
			} else {
				require.Equal(t, tc.detail, fields["sso_failure_detail"])
			}
			requireNotRevoked(t, conn, fake.subject)
		})
	}
}

func TestGlobalTokenRevocationAcceptsCommonTokenTypes(t *testing.T) {
	f, fake, conn := signedInOIDCConnection(t)
	audience := revocationAudience(f, conn)
	body := issSubBody(t, fake.issuer+"/", fake.subject)
	for _, typ := range []string{"JWT", ""} {
		token := signGlobalRevocation(t, fake.key, globalClaims(fake.issuer, audience, "client-1"), typ)
		recorder, fields := postGlobalRevocation(t, f, conn.ID, "Bearer "+token, body)
		require.Equal(t, http.StatusNoContent, recorder.Code)
		require.Empty(t, recorder.Body.String())
		require.Equal(t, "success", fields["outcome"])
		_, logged := fields["sso_failure_detail"]
		require.False(t, logged)
	}
}

func TestGlobalTokenRevocationRejectsTheSubject(t *testing.T) {
	f, fake, conn := signedInOIDCConnection(t)
	token := signGlobalRevocation(t, fake.key, globalClaims(fake.issuer, revocationAudience(f, conn), "client-1"), globalRevocationType)

	t.Run("issuer in the body", func(t *testing.T) {
		recorder, fields := postGlobalRevocation(t, f, conn.ID, "Bearer "+token, issSubBody(t, "https://other.example", fake.subject))
		require.Equal(t, http.StatusBadRequest, recorder.Code)
		require.Empty(t, recorder.Body.String())
		require.Equal(t, "issuer", fields["sso_failure_reason"])
		requireNotRevoked(t, conn, fake.subject)
	})

	t.Run("unknown subject", func(t *testing.T) {
		recorder, fields := postGlobalRevocation(t, f, conn.ID, "Bearer "+token, issSubBody(t, fake.issuer, "missing-user"))
		require.Equal(t, http.StatusNotFound, recorder.Code)
		require.Empty(t, recorder.Body.String())
		require.Equal(t, "not_found", fields["outcome"])
		_, logged := fields["sso_failure_reason"]
		require.False(t, logged)
		require.Equal(t, false, fields["sso_logout_identity_found"])
		requireNotRevoked(t, conn, fake.subject)
	})

	t.Run("unknown format", func(t *testing.T) {
		recorder, fields := postGlobalRevocation(t, f, conn.ID, "Bearer "+token, `{"sub_id":{"format":"acct","id":"user-1"}}`)
		require.Equal(t, http.StatusBadRequest, recorder.Code)
		require.Equal(t, "subject_format", fields["sso_failure_reason"])
		requireNotRevoked(t, conn, fake.subject)
	})

	t.Run("body", func(t *testing.T) {
		recorder, fields := postGlobalRevocation(t, f, conn.ID, "Bearer "+token, "{")
		require.Equal(t, http.StatusBadRequest, recorder.Code)
		require.Equal(t, "body", fields["sso_failure_reason"])
		requireNotRevoked(t, conn, fake.subject)
	})
}

func TestGlobalTokenRevocationRevokesTheLinkedIdentity(t *testing.T) {
	f, fake, conn := signedInOIDCConnection(t)
	authAt := time.Now().Add(-2 * time.Hour)
	owner, err := models.FindActiveHumanUserByAccountAndOrganization(database.Conn(), conn.OrganizationID, f.r.Account.ID)
	require.NoError(t, err)
	cookie := enterprise.SSOAccessSession{
		AccountID: f.r.Account.ID,
		SSO:       conn.ID.String() + ":" + strconv.FormatInt(authAt.Unix(), 10),
	}
	open, err := f.service.CheckOrganizationAccess(f.ctx(), owner, cookie)
	require.NoError(t, err)
	require.Nil(t, open)

	token := signGlobalRevocation(t, fake.key, globalClaims(fake.issuer, revocationAudience(f, conn), "client-1"), globalRevocationType)
	recorder, fields := postGlobalRevocation(t, f, conn.ID, "Bearer "+token, issSubBody(t, fake.issuer+"/", fake.subject))
	require.Equal(t, http.StatusNoContent, recorder.Code)
	require.Empty(t, recorder.Body.String())
	require.Equal(t, "success", fields["outcome"])
	require.Equal(t, true, fields["sso_logout_identity_found"])
	require.NotContains(t, fieldsString(fields), token)

	identity, err := models.FindSSOIdentityByIDPSubject(database.Conn(), conn.ID, fake.subject)
	require.NoError(t, err)
	require.NotNil(t, identity.SessionsRevokedAt)
	revokedAt := *identity.SessionsRevokedAt

	required, err := f.service.CheckOrganizationAccess(f.ctx(), owner, cookie)
	require.NoError(t, err)
	require.NotNil(t, required)

	again, fields := postGlobalRevocation(t, f, conn.ID, "Bearer "+token, issSubBody(t, fake.issuer, fake.subject))
	require.Equal(t, http.StatusUnauthorized, again.Code)
	require.Equal(t, "replay", fields["sso_failure_reason"])
	saved, err := models.FindSSOIdentityByID(database.Conn(), conn.ID, identity.ID)
	require.NoError(t, err)
	require.True(t, saved.SessionsRevokedAt.Equal(revokedAt))
}

func TestGlobalTokenRevocationRevokesByEmail(t *testing.T) {
	f, fake, conn := signedInOIDCConnection(t)
	other, err := models.CreateAccount("Other", uuid.NewString()+"@example.com")
	require.NoError(t, err)
	second := &models.SSOIdentity{
		ID: uuid.New(), ConnectionID: conn.ID, OrganizationID: conn.OrganizationID, AccountID: other.ID,
		Email: "owner@example.com", Name: "Other", Active: true, ProvisionedBy: models.SSOProvisionedByJIT,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	require.NoError(t, database.Conn().Create(second).Error)

	token := signGlobalRevocation(t, fake.key, globalClaims(fake.issuer, revocationAudience(f, conn), "client-1"), globalRevocationType)
	body, err := json.Marshal(map[string]any{"sub_id": map[string]any{"format": "email", "email": "Owner@Example.com"}})
	require.NoError(t, err)
	recorder, _ := postGlobalRevocation(t, f, conn.ID, "Bearer "+token, string(body))
	require.Equal(t, http.StatusNoContent, recorder.Code)

	first, err := models.FindSSOIdentityByIDPSubject(database.Conn(), conn.ID, fake.subject)
	require.NoError(t, err)
	require.NotNil(t, first.SessionsRevokedAt)
	saved, err := models.FindSSOIdentityByID(database.Conn(), conn.ID, second.ID)
	require.NoError(t, err)
	require.NotNil(t, saved.SessionsRevokedAt)
	_, err = models.FindActiveUserByEmailInTransaction(database.Conn(), conn.OrganizationID.String(), "owner@example.com")
	require.NoError(t, err)
}

func signedInOIDCConnection(t *testing.T) (*flow, *fakeOIDC, *models.SSOConnection) {
	t.Helper()
	f, fake, conn := activeOIDCConnection(t)
	require.Equal(t, http.StatusFound, f.callback(t, conn, fake, callbackOptions{}).Code)
	return f, fake, conn
}

func revocationAudience(f *flow, conn *models.SSOConnection) string {
	return f.service.BaseURL + "/auth/sso/" + conn.ID.String() + "/global-token-revocation"
}

func globalClaims(issuer, audience, subject string) jwtLib.MapClaims {
	return jwtLib.MapClaims{
		"iss": issuer,
		"sub": subject,
		"aud": audience,
		"exp": time.Now().Add(5 * time.Minute).Unix(),
		"iat": time.Now().Unix(),
		"nbf": time.Now().Add(-5 * time.Minute).Unix(),
		"jti": uuid.NewString(),
	}
}

func signGlobalRevocation(t *testing.T, key *rsa.PrivateKey, claims jwtLib.MapClaims, typ string) string {
	t.Helper()
	token := jwtLib.NewWithClaims(jwtLib.SigningMethodRS256, claims)
	token.Header["kid"] = "test"
	if typ == "" {
		delete(token.Header, "typ")
	} else {
		token.Header["typ"] = typ
	}
	signed, err := token.SignedString(key)
	require.NoError(t, err)
	return signed
}

func issSubBody(t *testing.T, issuer, subject string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"sub_id": map[string]any{"format": "iss_sub", "iss": issuer, "sub": subject},
	})
	require.NoError(t, err)
	return string(raw)
}

func postGlobalRevocation(t *testing.T, f *flow, connectionID uuid.UUID, authorization, body string) (*httptest.ResponseRecorder, log.Fields) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/auth/sso/"+connectionID.String()+"/global-token-revocation", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	fields := log.Fields{}
	request = request.WithContext(logging.WithRequestLogFields(request.Context(), fields))
	recorder := httptest.NewRecorder()
	f.service.AuthHandler().ServeHTTP(recorder, request)
	return recorder, fields
}

func requireNotRevoked(t *testing.T, conn *models.SSOConnection, subject string) {
	t.Helper()
	identity, err := models.FindSSOIdentityByIDPSubject(database.Conn(), conn.ID, subject)
	require.NoError(t, err)
	require.Nil(t, identity.SessionsRevokedAt)
}

func fieldsString(fields log.Fields) string {
	raw, err := json.Marshal(fields)
	if err != nil {
		return ""
	}
	return string(raw)
}

const globalRevocationType = "global-token-revocation+jwt"
