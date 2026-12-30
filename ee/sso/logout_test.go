package sso

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	jwtLib "github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/ee/sso/core"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/licensing"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/supportsession"
)

func TestLogoutRedirectAndBackchannel(t *testing.T) {
	f := newFlow(t)
	f.setOwnerEmail("owner@example.com")
	f.verifyExample()
	require.NoError(t, models.ApplyInstallationMetadata(database.Conn(), func(metadata *models.InstallationMetadata) {
		metadata.AllowPrivateNetworkAccess = true
	}))
	fake, _ := newFakeOIDC(t)
	input := connectionInput(true)
	input.Issuer = fake.issuer
	input.IDPLogoutEnabled = true
	conn := f.put(input)
	f.markTested(conn)
	_, err := f.service.ActivateConnection(f.ctx(), f.r.Organization.ID)
	require.NoError(t, err)
	conn, err = models.FindSSOConnectionByOrganization(database.Conn(), f.r.Organization.ID)
	require.NoError(t, err)

	response := f.callback(t, conn, fake, callbackOptions{})
	browserCookie := oidcAccountCookie(t, response)

	session := enterprise.SSOAccessSession{
		AccountID: f.r.Account.ID,
		SSO: authentication.FormatSSOSessions([]authentication.SSOSession{{
			ConnectionID: conn.ID,
			AuthUnix:     time.Now().Unix(),
		}}),
	}
	cliRequest := redeemedCLISessionRequest(t, f.r.UserModel, session.SSO)
	// Require SSO without a bypass, so each later rejection proves that access changed.
	conn.Enforcement, conn.AllowOwnerBypass = models.SSOEnforcementRequired, false
	require.NoError(t, conn.Save(database.DB(t.Context())))
	requireCLIMembership(t, f, cliRequest)
	current := f.service.Now
	adapterClock := f.service.adapter.Now
	f.service.Now = func() time.Time { return time.Now().Add(time.Duration(conn.MaxSessionAgeSeconds+1) * time.Second) }
	f.service.adapter.Now = f.service.Now
	_, expired := middleware.IsCLISSORequired(resolveCLIMembership(f, cliRequest))
	require.True(t, expired, "CLI access must not outlive the original SSO proof")
	f.service.Now = current
	f.service.adapter.Now = adapterClock

	handler := authentication.NewHandler(f.service.Signer, f.service.Auth, "test", "", false, false, false)
	handler.SetSSO(logoutHooks{f.service})
	router := mux.NewRouter()
	handler.RegisterRoutes(router)
	logout := func() string {
		request := httptest.NewRequest(http.MethodPost, "/logout", nil)
		request.AddCookie(browserCookie)
		request.AddCookie(&http.Cookie{Name: supportsession.CookieName, Value: "old-support-session"})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		require.Equal(t, http.StatusSeeOther, recorder.Code)
		cleared := map[string]bool{}
		for _, cookie := range recorder.Result().Cookies() {
			cleared[cookie.Name] = cookie.MaxAge < 0 && cookie.Value == ""
		}
		require.True(t, cleared["account_token"])
		require.True(t, cleared[supportsession.CookieName])
		return recorder.Header().Get("Location")
	}
	target := logout()
	require.Contains(t, target, fake.issuer+"/logout")
	require.Contains(t, target, "id_token_hint=")
	require.Contains(t, target, url.QueryEscape(f.service.BaseURL+"/login"))

	conn.IDPLogoutEnabled = false
	require.NoError(t, conn.Save(database.Conn()))
	_, ok := f.service.LogoutRedirect(f.ctx(), f.r.Account.ID, session)
	require.False(t, ok)

	conn.IDPLogoutEnabled = true
	require.NoError(t, conn.Save(database.Conn()))
	requireCLIMembership(t, f, cliRequest)
	logoutToken := signLogoutToken(t, fake, jwtLib.MapClaims{
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	})
	recorder := postLogout(f, conn.ID, logoutToken)
	require.Equal(t, http.StatusOK, recorder.Code)
	identity, err := models.FindSSOIdentityBySubject(database.Conn(), conn.ID, fake.subject)
	require.NoError(t, err)
	require.NotNil(t, identity.SessionsRevokedAt)
	err = resolveCLIMembership(f, cliRequest)
	require.True(t, middleware.IsCLISessionRejection(err), "expected credential rejection, got %v", err)
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, logoutToken).Code)

	require.Equal(t, http.StatusBadRequest, postLogout(f, conn.ID, "not-a-token").Code)

	require.Contains(t, logout(), fake.issuer+"/logout")
	claims, err := f.service.Signer.ValidateAndGetClaims(browserCookie.Value)
	require.NoError(t, err)
	issuedAt := time.Unix(int64(claims["iat"].(float64)), 0)
	require.NoError(t, f.r.Account.MarkPasswordChangedInTransaction(database.DB(t.Context()), issuedAt.Add(time.Microsecond)))
	require.Equal(t, "/login", logout())
}

type logoutHooks struct{ *Service }

func (h logoutHooks) EndSession(ctx context.Context, accountID, sso string) (string, bool) {
	id, err := uuid.Parse(accountID)
	if err != nil {
		return "", false
	}
	return h.LogoutRedirect(ctx, id, enterprise.SSOAccessSession{AccountID: id, SSO: sso})
}

func TestDuplicateBackchannelLogoutKeepsNewerSignIn(t *testing.T) {
	f, fake, conn := activeOIDCConnection(t)
	current := time.Now().Truncate(time.Second)
	f.service.Now = func() time.Time { return current }
	f.service.adapter.Now = f.service.Now
	signIn := func() enterprise.SSOAccessSession {
		t.Helper()
		response := f.callback(t, conn, fake, callbackOptions{})
		require.Equal(t, http.StatusFound, response.Code)
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		for _, cookie := range response.Result().Cookies() {
			request.AddCookie(cookie)
		}
		session, err := authentication.AccountSessionFromRequest(request, f.service.Signer)
		require.NoError(t, err)
		require.NotEmpty(t, session.SSO)
		return enterprise.SSOAccessSession{AccountID: f.r.Account.ID, SSO: session.SSO}
	}
	checkAccess := func(session enterprise.SSOAccessSession, allowed bool) {
		t.Helper()
		required, err := f.service.CheckOrganizationAccess(f.ctx(), f.r.UserModel, session)
		require.NoError(t, err)
		require.Equal(t, allowed, required == nil)
	}
	cutoff := func() time.Time {
		t.Helper()
		identity, err := models.FindSSOIdentityByIDPSubject(database.DB(t.Context()), conn.ID, fake.subject)
		require.NoError(t, err)
		require.NotNil(t, identity.SessionsRevokedAt)
		return *identity.SessionsRevokedAt
	}
	claims := jwtLib.MapClaims{
		"sid":    nil,
		"jti":    " notification-1 ",
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	}

	original := signIn()
	checkAccess(original, true)
	current = current.Add(time.Second)
	logout := signLogoutToken(t, fake, claims)
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, logout).Code)
	require.True(t, cutoff().Equal(current))
	checkAccess(original, false)

	current = current.Add(time.Second)
	newer := signIn()
	checkAccess(newer, true)
	originalCutoff := cutoff()
	current = current.Add(time.Second)
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, logout).Code)
	require.True(t, cutoff().Equal(originalCutoff))
	checkAccess(newer, true)

	claims["jti"] = "notification-1" // Token IDs are opaque, including surrounding whitespace.
	distinct := signLogoutToken(t, fake, claims)
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, distinct).Code)
	checkAccess(newer, false)
}

// resolveCLIMembership authenticates the account session, then checks the
// membership in the fixture organization and its SSO state.
func resolveCLIMembership(f *flow, request *http.Request) error {
	session, err := middleware.AuthenticateCLISession(request)
	if err != nil {
		return err
	}
	_, err = middleware.ResolveCLIMembership(request.Context(), database.DB(request.Context()), session.Account, session.Session,
		f.r.Organization.ID.String(), f.service)
	return err
}

func requireCLIMembership(t *testing.T, f *flow, request *http.Request) {
	t.Helper()
	require.NoError(t, resolveCLIMembership(f, request))
}

func redeemedCLISessionRequest(t *testing.T, member *models.User, sso string) *http.Request {
	t.Helper()
	db := database.DB(t.Context())
	account, err := models.FindActiveAccount(db, *member.AccountID)
	require.NoError(t, err)
	token := cliauth.CredentialPrefix + strings.Repeat("A", 43)
	hash := crypto.HashToken(token)
	now := time.Now()
	expiresAt := now.Add(time.Hour)
	require.NoError(t, db.Create(&models.CLIDeviceSession{
		ID:               uuid.New(),
		DeviceHash:       crypto.HashToken("test-cli-device"),
		UserCode:         "TEST-CODE",
		State:            models.CLIDeviceRedeemed,
		StartedFrom:      "127.0.0.1",
		CreatedAt:        now,
		ExpiresAt:        expiresAt,
		AccountID:        &account.ID,
		PasswordVersion:  account.PasswordVersion(),
		SSO:              sso,
		TokenHash:        &hash,
		SessionStartedAt: &now,
		SessionExpiresAt: &expiresAt,
	}).Error)
	request := httptest.NewRequest(http.MethodGet, cliauth.SessionPath, nil)
	request.Header.Set("Authorization", "Bearer "+token)
	return request
}

func TestPendingSCIMIdentityReceivesSubject(t *testing.T) {
	f := newFlow(t)
	f.setOwnerEmail("owner@example.com")
	f.verifyExample()
	conn := f.put(connectionInput(true))
	f.markTested(conn)
	_, err := f.service.ActivateConnection(f.ctx(), f.r.Organization.ID)
	require.NoError(t, err)
	conn, err = models.FindSSOConnectionByOrganization(database.Conn(), f.r.Organization.ID)
	require.NoError(t, err)

	pending := &models.SSOIdentity{
		ID: uuid.New(), ConnectionID: conn.ID, OrganizationID: f.r.Organization.ID,
		AccountID: f.r.Account.ID, Email: "owner@example.com", Name: "Owner",
		Active: true, ProvisionedBy: models.SSOProvisionedBySCIM,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	require.NoError(t, database.Conn().Create(pending).Error)

	require.NoError(t, f.signIn(conn, "okta-subject", "owner@example.com"))
	found, err := models.FindSSOIdentityBySubject(database.Conn(), conn.ID, "okta-subject")
	require.NoError(t, err)
	require.Equal(t, pending.ID, found.ID)
	require.Equal(t, f.r.Account.ID, found.AccountID)
}

func TestExistingConnectionWorksWithoutTheGrant(t *testing.T) {
	f := newFlow(t)
	conn := f.put(connectionInput(true))
	f.service.Entitlements = licensing.Community

	view, err := f.service.GetConnection(f.ctx(), f.r.Organization.ID)
	require.NoError(t, err)
	require.Equal(t, conn.ID, view.ID)

	disabled, err := f.service.DisableConnection(f.ctx(), f.r.Organization.ID)
	require.NoError(t, err)
	require.Equal(t, models.SSOStatusDisabled, disabled.Status)

	_, err = f.service.PutConnection(f.ctx(), f.r.Organization.ID, f.r.Account.ID, connectionInput(true))
	require.Error(t, err)
	require.NoError(t, f.service.DeleteConnection(f.ctx(), f.r.Organization.ID))
}

func TestBackchannelLogoutKeepsAnInactiveIdentity(t *testing.T) {
	f, fake, conn := activeOIDCConnection(t)
	response := f.callback(t, conn, fake, callbackOptions{})
	require.Equal(t, http.StatusFound, response.Code)
	identity, err := models.FindSSOIdentityByIDPSubject(database.Conn(), conn.ID, fake.subject)
	require.NoError(t, err)
	require.NoError(t, database.Conn().Model(&models.SSOIdentity{}).Where("id = ?", identity.ID).Update("active", false).Error)

	logoutToken := signLogoutToken(t, fake, jwtLib.MapClaims{
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	})
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, logoutToken).Code)

	saved, err := models.FindSSOIdentityByID(database.Conn(), conn.ID, identity.ID)
	require.NoError(t, err)
	require.False(t, saved.Active)
	require.NotNil(t, saved.SessionsRevokedAt)
}

func TestBackchannelLogoutUsesTheIDTokenSubject(t *testing.T) {
	f := newFlow(t)
	f.setOwnerEmail("owner@example.com")
	f.verifyExample()
	require.NoError(t, models.ApplyInstallationMetadata(database.Conn(), func(metadata *models.InstallationMetadata) {
		metadata.AllowPrivateNetworkAccess = true
	}))
	fake, _ := newFakeOIDC(t)
	fake.subject = "s1"
	fake.extraClaims = map[string]any{"oid": "o1"}
	input := connectionInput(true)
	input.Issuer = fake.issuer
	input.IDPLogoutEnabled = true
	input.SubjectClaim = "oid"
	conn := f.put(input)
	f.markTested(conn)
	_, err := f.service.ActivateConnection(f.ctx(), f.r.Organization.ID)
	require.NoError(t, err)
	conn, err = models.FindSSOConnectionByOrganization(database.Conn(), f.r.Organization.ID)
	require.NoError(t, err)

	response := f.callback(t, conn, fake, callbackOptions{})
	require.Equal(t, http.StatusFound, response.Code)
	identity, err := models.FindSSOIdentityBySubject(database.Conn(), conn.ID, "o1")
	require.NoError(t, err)
	require.NotNil(t, identity.IDPSubject)
	require.Equal(t, "s1", *identity.IDPSubject)

	bySession := signLogoutToken(t, fake, jwtLib.MapClaims{
		"sub":    "other",
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	})
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, bySession).Code)
	saved, err := models.FindSSOIdentityByID(database.Conn(), conn.ID, identity.ID)
	require.NoError(t, err)
	require.NotNil(t, saved.SessionsRevokedAt)

	require.NoError(t, database.Conn().Model(&models.SSOIdentity{}).Where("id = ?", identity.ID).Update("sessions_revoked_at", nil).Error)
	logoutToken := signLogoutToken(t, fake, jwtLib.MapClaims{
		"sid":    nil,
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	})
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, logoutToken).Code)
	saved, err = models.FindSSOIdentityByID(database.Conn(), conn.ID, identity.ID)
	require.NoError(t, err)
	require.NotNil(t, saved.SessionsRevokedAt)
}

func TestBackchannelLogoutFindsAnEarlierBrowserSession(t *testing.T) {
	f, fake, conn := activeOIDCConnection(t)
	fake.extraClaims = map[string]any{"sid": "sid-first"}
	require.Equal(t, http.StatusFound, f.callback(t, conn, fake, callbackOptions{}).Code)
	fake.extraClaims = map[string]any{"sid": "sid-second"}
	require.Equal(t, http.StatusFound, f.callback(t, conn, fake, callbackOptions{}).Code)

	identity, err := models.FindSSOIdentityByIDPSubject(database.Conn(), conn.ID, fake.subject)
	require.NoError(t, err)
	require.NotNil(t, identity.IDPSessionID)
	require.Equal(t, "sid-second", *identity.IDPSessionID)

	firstBrowser := signLogoutToken(t, fake, jwtLib.MapClaims{
		"sub":    "other",
		"sid":    "sid-first",
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	})
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, firstBrowser).Code)
	saved, err := models.FindSSOIdentityByID(database.Conn(), conn.ID, identity.ID)
	require.NoError(t, err)
	require.NotNil(t, saved.SessionsRevokedAt)

	require.Equal(t, http.StatusFound, f.callback(t, conn, fake, callbackOptions{}).Code)
	replay := signLogoutToken(t, fake, jwtLib.MapClaims{
		"sub":    "other",
		"sid":    "sid-first",
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	})
	signedIn, err := models.FindSSOIdentityByID(database.Conn(), conn.ID, identity.ID)
	require.NoError(t, err)
	require.NotNil(t, signedIn.SessionsRevokedAt)
	require.NotNil(t, signedIn.LastLoginAt)
	require.True(t, signedIn.SessionsRevokedAt.Before(*signedIn.LastLoginAt))
	revokedAt := *signedIn.SessionsRevokedAt

	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, replay).Code)
	again, err := models.FindSSOIdentityByID(database.Conn(), conn.ID, identity.ID)
	require.NoError(t, err)
	require.NotNil(t, again.SessionsRevokedAt)
	require.True(t, again.SessionsRevokedAt.Equal(revokedAt))

	require.NoError(t, database.Conn().Model(&models.SSOIdentitySession{}).
		Where("identity_id = ? AND idp_session_id = ? AND revoked_at IS NULL", identity.ID, "sid-second").
		Update("created_at", time.Now().Add(-authentication.AccountSessionMaxAge()-time.Hour)).Error)
	expired := signLogoutToken(t, fake, jwtLib.MapClaims{
		"sub":    "other",
		"sid":    "sid-second",
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	})
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, expired).Code)
	final, err := models.FindSSOIdentityByID(database.Conn(), conn.ID, identity.ID)
	require.NoError(t, err)
	require.NotNil(t, final.SessionsRevokedAt)
	require.True(t, final.SessionsRevokedAt.Equal(revokedAt))
}

func TestBackchannelLogoutFindsRenewableCLIProofAfterBrowserExpiry(t *testing.T) {
	f, fake, conn := activeOIDCConnection(t)
	db := database.DB(t.Context())
	now := time.Now()
	cutoff := now.Add(-authentication.AccountSessionMaxAge())
	authAt := cutoff.Add(-2 * time.Hour)
	fake.extraClaims = map[string]any{"sid": "cli-sid"}
	require.Equal(t, http.StatusFound, f.callback(t, conn, fake, callbackOptions{}).Code)
	providerSessions := db.Model(&models.SSOIdentitySession{}).Where("connection_id = ? AND idp_session_id = ?", conn.ID, "cli-sid")
	require.NoError(t, providerSessions.Update("created_at", authAt).Error)
	// A later sign-in can reuse the same provider session ID.
	require.Equal(t, http.StatusFound, f.callback(t, conn, fake, callbackOptions{}).Code)
	require.NoError(t, providerSessions.Where("created_at >= ?", cutoff).Update("created_at", authAt.Add(time.Hour)).Error)

	cliRequest := redeemedCLISessionRequest(t, f.r.UserModel, authentication.MergeSSOSession("", authentication.SSOSession{ConnectionID: conn.ID, AuthUnix: authAt.Unix()}))
	hash, err := middleware.BearerCLISessionHash(cliRequest)
	require.NoError(t, err)
	device, err := models.FindCLIDeviceSessionByToken(db, hash)
	require.NoError(t, err)
	require.NoError(t, db.Model(device).Updates(map[string]any{
		"renewable": true, "session_started_at": authAt,
		"refresh_token_hash": crypto.HashToken(cliauth.NewSecret(cliauth.RefreshPrefix)), "refresh_token_expires_at": now.Add(24 * time.Hour),
	}).Error)
	requireCLIMembership(t, f, cliRequest)

	_, err = models.DeleteUnusedSSOIdentitySessions(db, cutoff, now, 100)
	require.NoError(t, err)
	logout := signLogoutToken(t, fake, jwtLib.MapClaims{
		"sub": nil, "sid": "cli-sid",
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	})
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, logout).Code)
	_, required := middleware.IsCLISSORequired(resolveCLIMembership(f, cliRequest))
	require.True(t, required)
}

func TestRenewableCLIProofWithoutProviderSessionExpiresWithBrowser(t *testing.T) {
	f, fake, conn := activeOIDCConnection(t)
	db := database.DB(t.Context())
	now := time.Now()
	deadline := now.Add(time.Minute).Truncate(time.Second)
	authAt := deadline.Add(-authentication.AccountSessionMaxAge())

	// Before the upgrade, a second sign-in with the same provider session ID
	// replaced the first sign-in's timestamp. Only the later mapping survives.
	fake.extraClaims = map[string]any{"sid": "reused-sid"}
	require.Equal(t, http.StatusFound, f.callback(t, conn, fake, callbackOptions{}).Code)
	require.NoError(t, db.Model(&models.SSOIdentitySession{}).
		Where("connection_id = ? AND idp_session_id = ?", conn.ID, "reused-sid").
		Update("created_at", authAt.Add(time.Second)).Error)

	request := redeemedCLISessionRequest(t, f.r.UserModel, authentication.MergeSSOSession("", authentication.SSOSession{ConnectionID: conn.ID, AuthUnix: authAt.Unix()}))
	hash, err := middleware.BearerCLISessionHash(request)
	require.NoError(t, err)
	device, err := models.FindCLIDeviceSessionByToken(db, hash)
	require.NoError(t, err)
	require.NoError(t, db.Model(device).Update("session_started_at", authAt).Error)
	requireCLIMembership(t, f, request) // An ordinary CLI sign-in still works.
	require.NoError(t, db.Model(device).Update("renewable", true).Error)
	requireCLIMembership(t, f, request)

	f.service.Now = func() time.Time { return deadline }
	_, required := middleware.IsCLISSORequired(resolveCLIMembership(f, request))
	require.True(t, required, "a later provider mapping cannot extend the original SSO proof")
}

func TestSubjectLogoutRevokesRenewableCLIProofAfterBrowserExpiry(t *testing.T) {
	f, fake, conn := activeOIDCConnection(t)
	fake.extraClaims = map[string]any{"sid": nil}
	response := f.callback(t, conn, fake, callbackOptions{})
	require.Equal(t, http.StatusFound, response.Code)
	browser := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, cookie := range response.Result().Cookies() {
		browser.AddCookie(cookie)
	}
	session, err := authentication.AccountSessionFromRequest(browser, f.service.Signer)
	require.NoError(t, err)
	require.NotEmpty(t, session.SSO)

	request := redeemedCLISessionRequest(t, f.r.UserModel, session.SSO)
	db := database.DB(t.Context())
	hash, err := middleware.BearerCLISessionHash(request)
	require.NoError(t, err)
	device, err := models.FindCLIDeviceSessionByToken(db, hash)
	require.NoError(t, err)
	deadline := session.SessionStart.Add(authentication.AccountSessionMaxAge())
	require.NoError(t, db.Model(device).Updates(map[string]any{
		"renewable":          true,
		"session_started_at": session.SessionStart,
		"session_expires_at": deadline.Add(time.Hour),
	}).Error)

	f.service.Now = func() time.Time { return deadline }
	requireCLIMembership(t, f, request)

	logout := signLogoutToken(t, fake, jwtLib.MapClaims{
		"sid":    nil,
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	})
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, logout).Code)
	_, required := middleware.IsCLISSORequired(resolveCLIMembership(f, request))
	require.True(t, required, "subject logout must revoke access after the browser deadline")
}

func TestChangingOIDCClientRequiresFreshCLISignIn(t *testing.T) {
	for _, subjectOnly := range []bool{false, true} {
		name := "provider session"
		if subjectOnly {
			name = "provider subject"
		}
		t.Run(name, func(t *testing.T) {
			f, fake, conn := activeOIDCConnection(t)
			db := database.DB(t.Context())
			if subjectOnly {
				fake.extraClaims = map[string]any{"sid": nil}
			}
			now := time.Now().Truncate(time.Second)
			signInAt := now.Add(-time.Minute)
			f.service.Now = func() time.Time { return signInAt }
			signIn := func() authentication.AccountSession {
				response := f.callback(t, conn, fake, callbackOptions{})
				require.Equal(t, http.StatusFound, response.Code)
				browser := httptest.NewRequest(http.MethodGet, "/", nil)
				for _, cookie := range response.Result().Cookies() {
					browser.AddCookie(cookie)
				}
				session, err := authentication.AccountSessionFromRequest(browser, f.service.Signer)
				require.NoError(t, err)
				return session
			}
			old := signIn()
			request := redeemedCLISessionRequest(t, f.r.UserModel, old.SSO)
			hash, err := middleware.BearerCLISessionHash(request)
			require.NoError(t, err)
			device, err := models.FindCLIDeviceSessionByToken(db, hash)
			require.NoError(t, err)
			deadline := old.SessionStart.Add(authentication.AccountSessionMaxAge())
			require.NoError(t, db.Model(device).Updates(map[string]any{
				"renewable": true, "session_started_at": old.SessionStart, "session_expires_at": deadline.Add(time.Hour),
			}).Error)
			signInAt = deadline
			requireCLIMembership(t, f, request)

			signInAt = now.Add(-30 * time.Second)
			previous := conn
			input := connectionInput(true)
			input.Issuer, input.ClientID, input.IDPLogoutEnabled = fake.issuer, "client-2", true
			conn = f.put(input)
			f.markTested(conn)
			_, err = f.service.ActivateConnection(f.ctx(), conn.OrganizationID)
			require.NoError(t, err)

			signInAt = deadline
			_, required := middleware.IsCLISSORequired(resolveCLIMembership(f, request))
			require.True(t, required, "reactivation must not restore the old CLI proof")

			signInAt = now
			err = f.signIn(previous, fake.subject, fake.email)
			require.Equal(t, core.CodeNotAvailable, core.CodeOf(err), "a callback verified before the edit must not issue a new proof")
			fake.audience = input.ClientID
			fresh := signIn()
			require.Equal(t, old.AccountID, fresh.AccountID)
			require.NoError(t, db.Model(device).Updates(map[string]any{"sso": fresh.SSO, "session_started_at": fresh.SessionStart}).Error)
			signInAt = fresh.SessionStart.Add(authentication.AccountSessionMaxAge())
			requireCLIMembership(t, f, request)
		})
	}
}

func TestBackchannelLogoutRevokesBeforeTheConnectionRulesChange(t *testing.T) {
	f, fake, conn := activeOIDCConnection(t)
	conn.Enforcement = models.SSOEnforcementRequired
	conn.AllowOwnerBypass = false
	conn.MaxSessionAgeSeconds = 3600
	require.NoError(t, conn.Save(database.Conn()))

	fake.extraClaims = map[string]any{"sid": "sid-old"}
	require.Equal(t, http.StatusFound, f.callback(t, conn, fake, callbackOptions{}).Code)
	identity, err := models.FindSSOIdentityByIDPSubject(database.Conn(), conn.ID, fake.subject)
	require.NoError(t, err)
	authAt := time.Now().Add(-2 * time.Hour)
	require.NoError(t, database.Conn().Model(&models.SSOIdentitySession{}).
		Where("identity_id = ? AND idp_session_id = ?", identity.ID, "sid-old").
		Update("created_at", authAt).Error)

	logout := signLogoutToken(t, fake, jwtLib.MapClaims{
		"sub":    nil,
		"sid":    "sid-old",
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	})
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, logout).Code)
	revoked, err := models.FindSSOIdentityByID(database.Conn(), conn.ID, identity.ID)
	require.NoError(t, err)
	require.NotNil(t, revoked.SessionsRevokedAt)

	owner, err := models.FindActiveHumanUserByAccountAndOrganization(database.Conn(), conn.OrganizationID, identity.AccountID)
	require.NoError(t, err)
	require.NoError(t, models.SetUserIsOwner(database.Conn(), owner.ID, true))
	owner.IsOwner = true
	cookie := enterprise.SSOAccessSession{
		AccountID: identity.AccountID,
		SSO:       conn.ID.String() + ":" + strconv.FormatInt(authAt.Unix(), 10),
	}

	conn.Enforcement = models.SSOEnforcementOptional
	require.NoError(t, conn.Save(database.Conn()))
	required, err := f.service.CheckOrganizationAccess(f.ctx(), owner, cookie)
	require.NoError(t, err)
	require.NotNil(t, required)

	conn.MaxSessionAgeSeconds = 86400
	require.NoError(t, conn.Save(database.Conn()))
	required, err = f.service.CheckOrganizationAccess(f.ctx(), owner, cookie)
	require.NoError(t, err)
	require.NotNil(t, required)

	conn.AllowOwnerBypass = true
	require.NoError(t, conn.Save(database.Conn()))
	required, err = f.service.CheckOrganizationAccess(f.ctx(), owner, cookie)
	require.NoError(t, err)
	require.NotNil(t, required)
}

func TestBackchannelLogoutAcceptsATokenWithoutExpiry(t *testing.T) {
	f, fake, conn := activeOIDCConnection(t)
	require.Equal(t, http.StatusFound, f.callback(t, conn, fake, callbackOptions{}).Code)
	events := map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}}

	expired := signLogoutToken(t, fake, jwtLib.MapClaims{
		"exp":    time.Now().Add(-time.Minute).Unix(),
		"events": events,
	})
	require.Equal(t, http.StatusBadRequest, postLogout(f, conn.ID, expired).Code)
	identity, err := models.FindSSOIdentityBySubject(database.Conn(), conn.ID, fake.subject)
	require.NoError(t, err)
	require.Nil(t, identity.SessionsRevokedAt)

	withoutExpiry := signLogoutToken(t, fake, jwtLib.MapClaims{
		"exp":    nil,
		"events": events,
	})
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, withoutExpiry).Code)
	identity, err = models.FindSSOIdentityBySubject(database.Conn(), conn.ID, fake.subject)
	require.NoError(t, err)
	require.NotNil(t, identity.SessionsRevokedAt)
}

func TestBackchannelLogoutRequiresTokenID(t *testing.T) {
	f, fake, conn := signedInOIDCConnection(t)
	for _, tc := range []struct {
		name string
		id   any
	}{{"missing", nil}, {"blank", " \t"}, {"non-string", 123}} {
		t.Run(tc.name, func(t *testing.T) {
			token := signLogoutToken(t, fake, jwtLib.MapClaims{
				"jti":    tc.id,
				"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
			})
			require.Equal(t, http.StatusBadRequest, postLogout(f, conn.ID, token).Code)
			requireNotRevoked(t, conn, fake.subject)
		})
	}
}

func TestBackchannelLogoutConsumesTokenForUnknownIdentity(t *testing.T) {
	f, fake, conn := activeOIDCConnection(t)
	token := signLogoutToken(t, fake, jwtLib.MapClaims{
		"sid":    nil,
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}},
	})
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, token).Code)
	require.Equal(t, http.StatusFound, f.callback(t, conn, fake, callbackOptions{}).Code)
	require.Equal(t, http.StatusOK, postLogout(f, conn.ID, token).Code)
	requireNotRevoked(t, conn, fake.subject)
}

func TestUnusedSSOIdentitySessionsAreRemoved(t *testing.T) {
	f, fake, conn := activeOIDCConnection(t)
	require.Equal(t, http.StatusFound, f.callback(t, conn, fake, callbackOptions{}).Code)
	identity, err := models.FindSSOIdentityByIDPSubject(database.Conn(), conn.ID, fake.subject)
	require.NoError(t, err)

	keep := models.SSOIdentitySession{
		ID: uuid.New(), ConnectionID: conn.ID, IdentityID: identity.ID,
		IDPSessionID: "keep", ExpiresAt: time.Now().Add(time.Hour), CreatedAt: time.Now(),
	}
	revokedAt := time.Now()
	revoked := models.SSOIdentitySession{
		ID: uuid.New(), ConnectionID: conn.ID, IdentityID: identity.ID,
		IDPSessionID: "revoked", ExpiresAt: time.Now().Add(time.Hour), CreatedAt: time.Now(), RevokedAt: &revokedAt,
	}
	ancient := models.SSOIdentitySession{
		ID: uuid.New(), ConnectionID: conn.ID, IdentityID: identity.ID,
		IDPSessionID: "ancient", ExpiresAt: time.Now(), CreatedAt: time.Now(),
	}
	require.NoError(t, database.Conn().Create(&keep).Error)
	require.NoError(t, database.Conn().Create(&revoked).Error)
	require.NoError(t, database.Conn().Create(&ancient).Error)
	require.NoError(t, database.Conn().Model(&keep).Update("created_at", time.Now().Add(-48*time.Hour)).Error)
	require.NoError(t, database.Conn().Model(&ancient).Update("created_at", time.Now().Add(-authentication.AccountSessionMaxAge()-time.Hour)).Error)

	now := time.Now()
	_, err = models.DeleteUnusedSSOIdentitySessions(database.Conn(), now.Add(-authentication.AccountSessionMaxAge()), now, 100)
	require.NoError(t, err)

	var kept models.SSOIdentitySession
	require.NoError(t, database.Conn().Where("id = ?", keep.ID).First(&kept).Error)
	require.Error(t, database.Conn().Where("id = ?", revoked.ID).First(&models.SSOIdentitySession{}).Error)
	require.Error(t, database.Conn().Where("id = ?", ancient.ID).First(&models.SSOIdentitySession{}).Error)
}

func activeOIDCConnection(t *testing.T) (*flow, *fakeOIDC, *models.SSOConnection) {
	t.Helper()
	f := newFlow(t)
	f.setOwnerEmail("owner@example.com")
	f.verifyExample()
	require.NoError(t, models.ApplyInstallationMetadata(database.Conn(), func(metadata *models.InstallationMetadata) {
		metadata.AllowPrivateNetworkAccess = true
	}))
	fake, _ := newFakeOIDC(t)
	input := connectionInput(true)
	input.Issuer = fake.issuer
	input.IDPLogoutEnabled = true
	conn := f.put(input)
	f.markTested(conn)
	_, err := f.service.ActivateConnection(f.ctx(), f.r.Organization.ID)
	require.NoError(t, err)
	conn, err = models.FindSSOConnectionByOrganization(database.Conn(), f.r.Organization.ID)
	require.NoError(t, err)
	return f, fake, conn
}

func signLogoutToken(t *testing.T, fake *fakeOIDC, extra jwtLib.MapClaims) string {
	t.Helper()
	claims := jwtLib.MapClaims{
		"iss": fake.issuer, "sub": fake.subject, "aud": "client-1", "sid": "sid-1",
		"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "jti": uuid.NewString(),
	}
	for key, value := range extra {
		if value == nil {
			delete(claims, key)
			continue
		}
		claims[key] = value
	}
	token := jwtLib.NewWithClaims(jwtLib.SigningMethodRS256, claims)
	token.Header["kid"] = "test"
	signed, err := token.SignedString(fake.key)
	require.NoError(t, err)
	return signed
}

func postLogout(f *flow, connectionID uuid.UUID, token string) *httptest.ResponseRecorder {
	body := strings.NewReader("logout_token=" + url.QueryEscape(token))
	request := httptest.NewRequest(http.MethodPost, "/auth/sso/"+connectionID.String()+"/backchannel-logout", body)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()
	f.service.AuthHandler().ServeHTTP(recorder, request)
	return recorder
}
