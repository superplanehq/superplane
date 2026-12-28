package sso

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	jwtLib "github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
)

type fakeOIDC struct {
	issuer          string
	key             *rsa.PrivateKey
	nonce           string
	audience        string
	expired         bool
	subject         string
	email           string
	emailVerified   any
	omitEmail       bool
	userinfoSubject string
	extraClaims     map[string]any
	discoveryStatus int
	discoveryBody   string
	jwksRequests    atomic.Int32
}

func newFakeOIDC(t *testing.T) (*fakeOIDC, *httptest.Server) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	fake := &fakeOIDC{key: key, audience: "client-1", subject: "user-1", email: "owner@example.com", emailVerified: true}
	server := httptest.NewServer(http.HandlerFunc(fake.serve))
	fake.issuer = server.URL
	t.Cleanup(server.Close)
	return fake, server
}

func (f *fakeOIDC) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		if f.discoveryStatus != 0 {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(f.discoveryStatus)
			_, _ = w.Write([]byte(f.discoveryBody))
			return
		}
		writeJSON(w, map[string]any{
			"issuer":                                f.issuer,
			"authorization_endpoint":                f.issuer + "/authorize",
			"token_endpoint":                        f.issuer + "/token",
			"jwks_uri":                              f.issuer + "/jwks",
			"userinfo_endpoint":                     f.issuer + "/userinfo",
			"end_session_endpoint":                  f.issuer + "/logout",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	case "/jwks":
		f.jwksRequests.Add(1)
		writeJSON(w, map[string]any{"keys": []any{map[string]string{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "test",
			"n": base64.RawURLEncoding.EncodeToString(f.key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(f.key.E)).Bytes()),
		}}})
	case "/token":
		token := jwtLib.NewWithClaims(jwtLib.SigningMethodRS256, f.claims())
		token.Header["kid"] = "test"
		signed, err := token.SignedString(f.key)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"access_token": "access", "token_type": "Bearer", "id_token": signed})
	case "/userinfo":
		subject := f.userinfoSubject
		if subject == "" {
			subject = f.subject
		}
		claims := map[string]any{"sub": subject, "email": f.email, "name": "Owner"}
		if f.emailVerified != nil {
			claims["email_verified"] = f.emailVerified
		}
		writeJSON(w, claims)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeOIDC) claims() jwtLib.MapClaims {
	now := time.Now()
	exp := now.Add(time.Hour)
	if f.expired {
		now = time.Now().Add(-2 * time.Hour)
		exp = time.Now().Add(-time.Minute)
	}
	claims := jwtLib.MapClaims{
		"iss": f.issuer, "sub": f.subject, "aud": f.audience,
		"exp": exp.Unix(), "iat": now.Unix(), "nonce": f.nonce,
		"name": "Owner", "sid": "sid-1",
	}
	if !f.omitEmail {
		claims["email"] = f.email
		if f.emailVerified != nil {
			claims["email_verified"] = f.emailVerified
		}
	}
	for key, value := range f.extraClaims {
		if value == nil {
			delete(claims, key)
			continue
		}
		claims[key] = value
	}
	return claims
}

func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func TestOIDCSignIn(t *testing.T) {
	f := newFlow(t)
	f.setOwnerEmail("owner@example.com")
	f.verifyExample()
	require.NoError(t, models.ApplyInstallationMetadata(database.Conn(), func(metadata *models.InstallationMetadata) {
		metadata.AllowPrivateNetworkAccess = true
	}))
	fake, _ := newFakeOIDC(t)
	input := connectionInput(true)
	input.Issuer = fake.issuer
	conn := f.put(input)
	f.markTested(conn)
	_, err := f.service.ActivateConnection(f.ctx(), f.r.Organization.ID)
	require.NoError(t, err)
	conn, err = models.FindSSOConnectionByOrganization(database.Conn(), f.r.Organization.ID)
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		response := f.callback(t, conn, fake, callbackOptions{})
		require.Equal(t, http.StatusFound, response.Code)
		require.Contains(t, response.Header().Get("Location"), f.r.Organization.Slug)
		require.NotEmpty(t, response.Result().Cookies())
	})

	t.Run("a stale cookie cannot carry its session start or proof into a new sign-in", func(t *testing.T) {
		db := database.DB(t.Context())
		account, err := models.FindActiveAccount(db, f.r.Account.ID)
		require.NoError(t, err)
		now := time.Now().Truncate(time.Second)
		earlier := now.Add(-time.Hour)
		proof := authentication.SSOSession{ConnectionID: uuid.New(), AuthUnix: earlier.Unix()}
		token, err := authentication.GenerateAccountToken(f.service.Signer, account, earlier, time.Hour, map[string]string{
			authentication.SSOSessionClaim: authentication.FormatSSOSessions([]authentication.SSOSession{proof}),
		})
		require.NoError(t, err)
		cookie := &http.Cookie{Name: "account_token", Value: token}
		readSession := func(cookie *http.Cookie) authentication.AccountSession {
			t.Helper()
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			request.AddCookie(cookie)
			_, valid := middleware.AccountFromRequest(request, f.service.Signer)
			require.True(t, valid)
			session, err := authentication.AccountSessionFromRequest(request, f.service.Signer)
			require.NoError(t, err)
			return session
		}
		before := f.callback(t, conn, fake, callbackOptions{session: cookie})
		kept := readSession(oidcAccountCookie(t, before))
		require.Equal(t, earlier.Unix(), kept.SessionStart.Unix())
		require.Contains(t, kept.SSO, proof.ConnectionID.String())

		require.NoError(t, account.MarkPasswordChangedInTransaction(db, now.Add(time.Microsecond)))
		current := f.service.Now
		t.Cleanup(func() { f.service.Now = current })
		f.service.Now = func() time.Time { return now }
		after := f.callback(t, conn, fake, callbackOptions{session: cookie})
		fresh := readSession(oidcAccountCookie(t, after))
		require.Equal(t, now.Unix(), fresh.SessionStart.Unix())
		require.NotContains(t, fresh.SSO, proof.ConnectionID.String())
		require.Contains(t, fresh.SSO, conn.ID.String())
		require.Equal(t, account.PasswordVersion(), fresh.PasswordVersion)
	})

	t.Run("attributes blocked sign-ins only after verification", func(t *testing.T) {
		db := database.DB(t.Context())
		require.NoError(t, f.r.Account.Block(db, time.Now()))
		t.Cleanup(func() { require.NoError(t, f.r.Account.Unblock(database.DB(f.ctx()))) })

		fields := log.Fields{}
		response := f.callback(t, conn, fake, callbackOptions{fields: fields})
		require.Equal(t, "/login?auth_error=account_blocked", response.Header().Get("Location"))
		require.Equal(t, f.r.Account.ID.String(), fields["attempted_account_id"])

		fields = log.Fields{}
		fake.nonce = "wrong-nonce"
		response = f.callback(t, conn, fake, callbackOptions{keepNonce: true, fields: fields})
		require.Equal(t, "/login?auth_error=sso_failed", response.Header().Get("Location"))
		require.NotContains(t, fields, "attempted_account_id")
	})

	t.Run("keeps the return fragment", func(t *testing.T) {
		target := "/x?y=1#z"
		start := httptest.NewRequest(http.MethodGet, "/auth/sso/"+conn.ID.String()+"/start?redirect="+url.QueryEscape(target), nil)
		started := httptest.NewRecorder()
		f.service.AuthHandler().ServeHTTP(started, start)
		require.Equal(t, http.StatusFound, started.Code, started.Header().Get("Location"))
		location, err := url.Parse(started.Header().Get("Location"))
		require.NoError(t, err)
		fake.nonce = location.Query().Get("nonce")
		callback := httptest.NewRequest(http.MethodGet, "/auth/sso/"+conn.ID.String()+"/callback?code=code-1&state="+url.QueryEscape(location.Query().Get("state")), nil)
		for _, cookie := range started.Result().Cookies() {
			callback.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		f.service.AuthHandler().ServeHTTP(response, callback)
		require.Equal(t, http.StatusFound, response.Code)
		require.Equal(t, target, response.Header().Get("Location"))
	})

	t.Run("wrong state", func(t *testing.T) {
		response := f.callback(t, conn, fake, callbackOptions{state: "wrong-state"})
		require.Contains(t, response.Header().Get("Location"), "auth_error=sso_failed")
	})

	t.Run("wrong nonce", func(t *testing.T) {
		fake.nonce = "wrong-nonce"
		response := f.callback(t, conn, fake, callbackOptions{keepNonce: true})
		require.Contains(t, response.Header().Get("Location"), "auth_error=sso_failed")
	})

	t.Run("wrong audience", func(t *testing.T) {
		fake.audience = "other-client"
		response := f.callback(t, conn, fake, callbackOptions{})
		require.Contains(t, response.Header().Get("Location"), "auth_error=sso_failed")
		fake.audience = "client-1"
	})

	t.Run("expired token", func(t *testing.T) {
		fake.expired = true
		response := f.callback(t, conn, fake, callbackOptions{})
		require.Contains(t, response.Header().Get("Location"), "auth_error=sso_failed")
		fake.expired = false
	})

	t.Run("missing cookie", func(t *testing.T) {
		response := f.callback(t, conn, fake, callbackOptions{dropCookie: true})
		require.Contains(t, response.Header().Get("Location"), "auth_error=sso_failed")
	})

	t.Run("cookie of another connection", func(t *testing.T) {
		response := f.callback(t, conn, fake, callbackOptions{otherConnection: true})
		require.Contains(t, response.Header().Get("Location"), "auth_error=sso_failed")
	})

	t.Run("refuses a callback after the connection is disabled", func(t *testing.T) {
		start := httptest.NewRequest(http.MethodGet, "/auth/sso/"+conn.ID.String()+"/start", nil)
		started := httptest.NewRecorder()
		f.service.AuthHandler().ServeHTTP(started, start)
		location, err := url.Parse(started.Header().Get("Location"))
		require.NoError(t, err)
		fake.nonce = location.Query().Get("nonce")
		conn.Status = models.SSOStatusDisabled
		require.NoError(t, conn.Save(database.Conn()))
		callback := httptest.NewRequest(http.MethodGet, "/auth/sso/"+conn.ID.String()+"/callback?code=code-1&state="+url.QueryEscape(location.Query().Get("state")), nil)
		for _, cookie := range started.Result().Cookies() {
			callback.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		f.service.AuthHandler().ServeHTTP(response, callback)
		require.Contains(t, response.Header().Get("Location"), "auth_error=sso_not_available")
	})
}

func TestOIDCFirstLinkRequiresVerifiedEmail(t *testing.T) {
	for _, source := range []string{"ID token", "userinfo"} {
		for _, accountState := range []string{"existing account", "pending SCIM identity", "new account"} {
			for _, verification := range []struct {
				name  string
				claim any
			}{
				{name: "missing"},
				{name: "false", claim: false},
			} {
				t.Run(source+"/"+accountState+"/"+verification.name, func(t *testing.T) {
					f := newFlow(t)
					f.setOwnerEmail("owner@example.com")
					f.verifyExample()
					require.NoError(t, models.ApplyInstallationMetadata(database.Conn(), func(metadata *models.InstallationMetadata) {
						metadata.AllowPrivateNetworkAccess = true
					}))
					fake, _ := newFakeOIDC(t)
					fake.omitEmail = source == "userinfo"
					if fake.omitEmail {
						// Verification must come from the response that supplies the email.
						fake.extraClaims = map[string]any{"email_verified": true}
					}
					fake.emailVerified = verification.claim
					input := connectionInput(true)
					input.Issuer = fake.issuer
					conn := f.put(input)
					if accountState != "existing account" {
						fake.email = "member@example.com"
					}
					var pendingID string
					if accountState == "pending SCIM identity" {
						token, err := f.service.CreateSCIMToken(f.ctx(), f.r.Organization.ID, f.r.Account.ID, "Okta")
						require.NoError(t, err)
						response := f.scim(http.MethodPost, conn, token.Secret, "/Users", `{"userName":"member@example.com","active":true}`)
						require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
						pendingID = jsonString(t, response.Body.String(), "id")
					}
					f.markTested(conn)
					_, err := f.service.ActivateConnection(f.ctx(), f.r.Organization.ID)
					require.NoError(t, err)
					conn, err = models.FindSSOConnectionByID(database.Conn(), conn.ID)
					require.NoError(t, err)

					response := f.callback(t, conn, fake, callbackOptions{})
					require.Contains(t, response.Header().Get("Location"), "auth_error=sso_email_unverified")
					for _, cookie := range response.Result().Cookies() {
						require.NotEqual(t, "account_token", cookie.Name)
					}
					_, err = models.FindSSOIdentityBySubject(database.Conn(), conn.ID, fake.subject)
					require.Error(t, err)
					if pendingID != "" {
						pending, err := models.FindSSOIdentityByPendingEmail(database.Conn(), conn.ID, fake.email)
						require.NoError(t, err)
						require.Equal(t, pendingID, pending.ID.String())
						require.Nil(t, pending.Subject)
					}
					if accountState == "new account" {
						_, err = models.FindAccountByEmail(database.DB(t.Context()), fake.email)
						require.Error(t, err)
					}

					fake.emailVerified = true
					response = f.callback(t, conn, fake, callbackOptions{})
					require.Equal(t, "/"+f.r.Organization.Slug, response.Header().Get("Location"))
					identity, err := models.FindSSOIdentityBySubject(database.Conn(), conn.ID, fake.subject)
					require.NoError(t, err)
					account, err := models.FindAccountByEmail(database.DB(t.Context()), fake.email)
					require.NoError(t, err)
					require.Equal(t, account.ID, identity.AccountID)

					// Later sign-ins authenticate the bound subject, not a new email link.
					fake.emailVerified = false
					response = f.callback(t, conn, fake, callbackOptions{})
					require.Equal(t, "/"+f.r.Organization.Slug, response.Header().Get("Location"))
				})
			}
		}
	}
}

func TestVerifiedEmailClaimSources(t *testing.T) {
	t.Run("entra xms_edov links and a later sign-in needs no claim", func(t *testing.T) {
		f, fake, conn := activatedFakeConnection(t, models.SSOPresetEntra, func(fake *fakeOIDC) {
			fake.emailVerified = nil
			fake.extraClaims = map[string]any{"xms_edov": true}
		})
		response := f.callback(t, conn, fake, callbackOptions{})
		require.Equal(t, "/"+f.r.Organization.Slug, response.Header().Get("Location"))

		delete(fake.extraClaims, "xms_edov")
		fake.emailVerified = nil
		response = f.callback(t, conn, fake, callbackOptions{})
		require.Equal(t, "/"+f.r.Organization.Slug, response.Header().Get("Location"))
	})

	for _, tc := range []struct {
		name   string
		preset string
		source string
		setup  func(*fakeOIDC)
	}{
		{name: "entra missing", preset: models.SSOPresetEntra, source: "id_token"},
		{
			name: "entra false", preset: models.SSOPresetEntra, source: "id_token",
			setup: func(fake *fakeOIDC) { fake.extraClaims = map[string]any{"xms_edov": false} },
		},
		{
			name: "okta", preset: models.SSOPresetOkta, source: "id_token",
			setup: func(fake *fakeOIDC) { fake.extraClaims = map[string]any{"xms_edov": true} },
		},
		{
			name: "generic", preset: models.SSOPresetGeneric, source: "id_token",
			setup: func(fake *fakeOIDC) { fake.extraClaims = map[string]any{"xms_edov": true} },
		},
		{
			name: "userinfo", preset: models.SSOPresetOkta, source: "userinfo",
			setup: func(fake *fakeOIDC) {
				fake.omitEmail = true
				fake.emailVerified = false
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, fake, conn := activatedFakeConnection(t, tc.preset, func(fake *fakeOIDC) {
				fake.emailVerified = nil
				if tc.setup != nil {
					tc.setup(fake)
				}
			})
			fields := log.Fields{}
			response := f.callback(t, conn, fake, callbackOptions{fields: fields})
			require.Contains(t, response.Header().Get("Location"), "auth_error=sso_email_unverified")
			require.Equal(t, "email_unverified", fields["sso_failure_reason"])
			require.Equal(t, tc.source, fields["sso_failure_detail"])
			raw, err := json.Marshal(fields)
			require.NoError(t, err)
			require.NotContains(t, string(raw), fake.email)
		})
	}

	t.Run("userinfo string true links", func(t *testing.T) {
		f, fake, conn := activatedFakeConnection(t, models.SSOPresetOkta, func(fake *fakeOIDC) {
			fake.omitEmail = true
			fake.emailVerified = "true"
		})
		response := f.callback(t, conn, fake, callbackOptions{})
		require.Equal(t, "/"+f.r.Organization.Slug, response.Header().Get("Location"))
	})
}

func activatedFakeConnection(t *testing.T, preset string, prepare func(*fakeOIDC)) (*flow, *fakeOIDC, *models.SSOConnection) {
	t.Helper()
	f := newFlow(t)
	f.setOwnerEmail("owner@example.com")
	f.verifyExample()
	require.NoError(t, models.ApplyInstallationMetadata(database.Conn(), func(metadata *models.InstallationMetadata) {
		metadata.AllowPrivateNetworkAccess = true
	}))
	fake, _ := newFakeOIDC(t)
	fake.emailVerified = nil
	if prepare != nil {
		prepare(fake)
	}
	if preset == models.SSOPresetEntra {
		if fake.extraClaims == nil {
			fake.extraClaims = map[string]any{}
		}
		fake.extraClaims["oid"] = fake.subject
	}
	input := connectionInput(true)
	input.Preset = preset
	input.Issuer = fake.issuer
	conn := f.put(input)
	f.markTested(conn)
	_, err := f.service.ActivateConnection(f.ctx(), f.r.Organization.ID)
	require.NoError(t, err)
	conn, err = models.FindSSOConnectionByID(database.Conn(), conn.ID)
	require.NoError(t, err)
	return f, fake, conn
}

func TestConnectionTestWarnsWhenTheEmailIsUnconfirmed(t *testing.T) {
	f := newFlow(t)
	f.setOwnerEmail("owner@example.com")
	f.verifyExample()
	require.NoError(t, models.ApplyInstallationMetadata(database.Conn(), func(metadata *models.InstallationMetadata) {
		metadata.AllowPrivateNetworkAccess = true
	}))
	fake, _ := newFakeOIDC(t)
	fake.emailVerified = nil
	fake.extraClaims = map[string]any{"oid": fake.subject}
	input := connectionInput(true)
	input.Preset = models.SSOPresetEntra
	input.Issuer = fake.issuer
	conn := f.put(input)
	settings := "/" + f.r.Organization.Slug + "/workspaces/line/settings/organization/sso"
	response := f.testCallback(t, conn, fake, f.r.Account, settings)
	location, err := url.Parse(response.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "ok", location.Query().Get("sso_test"))
	saved, err := models.FindSSOConnectionByID(database.Conn(), conn.ID)
	require.NoError(t, err)
	require.Contains(t, string(saved.LastTestResult), "did not confirm your email address")
	require.Contains(t, string(saved.LastTestResult), "Add the optional claim xms_edov to the ID token.")
}

func TestUnknownRevocationKeyRefreshesJWKSOncePerMinute(t *testing.T) {
	f, fake, conn := activeOIDCConnection(t)
	current := time.Now()
	f.service.Now = func() time.Time { return current }
	f.service.adapter.Now = f.service.Now
	require.Equal(t, http.StatusFound, f.callback(t, conn, fake, callbackOptions{}).Code)
	baseline := fake.jwksRequests.Load()
	require.Greater(t, baseline, int32(0))

	rejectUnknownKey := func() {
		t.Helper()
		token := jwtLib.NewWithClaims(jwtLib.SigningMethodRS256, jwtLib.MapClaims{
			"iss": fake.issuer,
			"sub": "client-1",
			"aud": revocationAudience(f, conn),
			"exp": current.Add(5 * time.Minute).Unix(),
			"iat": current.Unix(),
			"nbf": current.Add(-5 * time.Minute).Unix(),
			"jti": "unknown-key",
		})
		token.Header["kid"] = "missing"
		token.Header["typ"] = "global-token-revocation+jwt"
		signed, err := token.SignedString(fake.key)
		require.NoError(t, err)
		recorder, _ := postGlobalRevocation(t, f, conn.ID, "Bearer "+signed, issSubBody(t, fake.issuer, fake.subject))
		require.Equal(t, http.StatusUnauthorized, recorder.Code)
	}
	rejectUnknownKey()
	rejectUnknownKey()
	require.Equal(t, baseline, fake.jwksRequests.Load())
	current = current.Add(time.Minute + time.Second)
	rejectUnknownKey()
	require.Equal(t, baseline+1, fake.jwksRequests.Load())
}

func TestAllowedStartQueryDropsUnknownKeys(t *testing.T) {
	query := url.Values{}
	query.Set("login_hint", "ada@example.com")
	query.Set("redirect", "/home")
	query.Set("iss", "https://idp.example.com")
	query.Set("test", "1")
	query.Set("next", "https://evil.example")
	encoded := allowedStartQuery(query).Encode()
	require.Contains(t, encoded, "login_hint=ada%40example.com")
	require.Contains(t, encoded, "redirect=%2Fhome")
	require.Contains(t, encoded, "iss=")
	require.NotContains(t, encoded, "test")
	require.NotContains(t, encoded, "evil")
}

func TestOIDCUserInfoSubject(t *testing.T) {
	f := newFlow(t)
	f.setOwnerEmail("owner@example.com")
	f.verifyExample()
	require.NoError(t, models.ApplyInstallationMetadata(database.Conn(), func(metadata *models.InstallationMetadata) {
		metadata.AllowPrivateNetworkAccess = true
	}))
	fake, _ := newFakeOIDC(t)
	input := connectionInput(true)
	input.Issuer = fake.issuer
	conn := f.put(input)
	f.markTested(conn)
	_, err := f.service.ActivateConnection(f.ctx(), f.r.Organization.ID)
	require.NoError(t, err)
	conn, err = models.FindSSOConnectionByOrganization(database.Conn(), f.r.Organization.ID)
	require.NoError(t, err)
	fake.omitEmail = true

	t.Run("rejects a userinfo subject that differs from the ID token", func(t *testing.T) {
		fake.userinfoSubject = "other-user"
		response := f.callback(t, conn, fake, callbackOptions{})
		require.Contains(t, response.Header().Get("Location"), "auth_error=sso_failed")
	})

	t.Run("uses the userinfo email when the ID token has no email", func(t *testing.T) {
		fake.userinfoSubject = ""
		response := f.callback(t, conn, fake, callbackOptions{})
		require.Equal(t, http.StatusFound, response.Code)
		require.Contains(t, response.Header().Get("Location"), f.r.Organization.Slug)
		saved, err := models.FindSSOIdentityBySubject(database.Conn(), conn.ID, fake.subject)
		require.NoError(t, err)
		require.Equal(t, "owner@example.com", saved.Email)
	})
}

func TestOIDCTestSignIn(t *testing.T) {
	f := newFlow(t)
	f.setOwnerEmail("owner@example.com")
	f.verifyExample()
	require.NoError(t, models.ApplyInstallationMetadata(database.Conn(), func(metadata *models.InstallationMetadata) {
		metadata.AllowPrivateNetworkAccess = true
	}))
	fake, _ := newFakeOIDC(t)
	input := connectionInput(true)
	input.Issuer = fake.issuer
	conn := f.put(input)

	settings := "/" + f.r.Organization.Slug + "/workspaces/line/settings/organization/sso"

	t.Run("refuses a test without a session", func(t *testing.T) {
		response := f.testCallback(t, conn, fake, nil, settings)
		location := response.Header().Get("Location")
		require.Contains(t, location, "auth_error=sso_failed")
		require.Contains(t, location, "redirect="+url.QueryEscape(settings))
		require.NotContains(t, location, "sso_test=")
	})

	t.Run("refuses a member without permission to update SSO", func(t *testing.T) {
		account, err := models.CreateAccount("Operator", "operator@example.com")
		require.NoError(t, err)
		user, err := models.CreateUser(f.r.Organization.ID, account.ID, account.Email, account.Name)
		require.NoError(t, err)
		require.NoError(t, f.r.AuthService.AssignRole(user.ID.String(), models.RoleOrgOperator, f.r.Organization.ID.String(), models.DomainTypeOrganization))
		response := f.testCallback(t, conn, fake, account, settings)
		location := response.Header().Get("Location")
		require.Contains(t, location, settings)
		require.Contains(t, location, "sso_test=failed")
		require.Contains(t, location, "reason=test_permission")
		require.NotContains(t, location, "auth_error")
		saved, err := models.FindSSOConnectionByID(database.Conn(), conn.ID)
		require.NoError(t, err)
		require.NotContains(t, string(saved.LastTestResult), "cannot change")
	})

	t.Run("a new session for the same account can record success", func(t *testing.T) {
		started := f.startTest(t, conn, f.testAccountCookie(t, f.r.Account), settings)
		callback := testCallbackRequest(t, conn, fake, started)
		callback.AddCookie(f.testAccountCookie(t, f.r.Account))
		response := f.completeTest(t, callback)
		location, err := url.Parse(response.Header().Get("Location"))
		require.NoError(t, err)
		require.Equal(t, settings, location.Path)
		require.Equal(t, "ok", location.Query().Get("sso_test"))
		require.Empty(t, location.Query().Get("reason"))
		saved, err := models.FindSSOConnectionByID(database.Conn(), conn.ID)
		require.NoError(t, err)
		require.NotNil(t, saved.LastTestedAt)
		require.NotContains(t, string(saved.LastTestResult), "eyJ")
		require.Contains(t, string(saved.LastTestResult), "owner@example.com")
		_, err = models.FindSSOIdentityBySubject(database.Conn(), conn.ID, fake.subject)
		require.Error(t, err)
	})

	t.Run("ignores an external redirect", func(t *testing.T) {
		response := f.testCallback(t, conn, fake, f.r.Account, "https://evil.example/phish")
		location := response.Header().Get("Location")
		require.NotContains(t, location, "evil.example")
		require.Contains(t, location, "/"+f.r.Organization.Slug+"/settings/sso")
		require.Contains(t, location, "sso_test=ok")
	})

	t.Run("an authorized test records a provider rejection", func(t *testing.T) {
		session := f.testAccountCookie(t, f.r.Account)
		started := f.startTest(t, conn, session, settings)
		callback := testCallbackRequest(t, conn, fake, started)
		callback.AddCookie(session)
		query := callback.URL.Query()
		query.Set("error", "access_denied")
		callback.URL.RawQuery = query.Encode()
		f.completeTest(t, callback)

		saved, err := models.FindSSOConnectionByID(database.Conn(), conn.ID)
		require.NoError(t, err)
		var result models.SSOTestResultDocument
		require.NoError(t, json.Unmarshal(saved.LastTestResult, &result))
		require.False(t, result.OK)
		require.Contains(t, result.Error, "access_denied")
	})

	assertUnchanged := func(t *testing.T, f *flow, conn *models.SSOConnection, callback *http.Request) {
		t.Helper()
		before, err := models.FindSSOConnectionByID(database.Conn(), conn.ID)
		require.NoError(t, err)
		require.NotNil(t, before.LastTestedAt)
		f.completeTest(t, callback)
		after, err := models.FindSSOConnectionByID(database.Conn(), conn.ID)
		require.NoError(t, err)
		require.Equal(t, before.LastTestResult, after.LastTestResult)
		require.Equal(t, before.LastTestedAt, after.LastTestedAt)
	}

	for _, change := range []string{"membership removed", "permission removed", "different account", "no session", "password changed", "legacy state"} {
		t.Run("preserves the result when "+change, func(t *testing.T) {
			account, err := models.CreateAccount("SSO Admin", strings.ReplaceAll(change, " ", "-")+"@example.com")
			require.NoError(t, err)
			orgID := f.r.Organization.ID
			user, err := models.CreateUser(orgID, account.ID, account.Email, account.Name)
			require.NoError(t, err)
			require.NoError(t, f.r.AuthService.AssignRole(user.ID.String(), models.RoleOrgAdmin, orgID.String(), models.DomainTypeOrganization))
			session := f.testAccountCookie(t, account)
			started := f.startTest(t, conn, session, settings)
			callback := testCallbackRequest(t, conn, fake, started)

			switch change {
			case "membership removed":
				require.NoError(t, user.SoftDelete(database.Conn(), time.Now(), "removed@example.com"))
			case "permission removed":
				require.NoError(t, f.r.AuthService.RemoveRole(user.ID.String(), models.RoleOrgAdmin, orgID.String(), models.DomainTypeOrganization))
				query := callback.URL.Query()
				query.Set("error", "login_required")
				callback.URL.RawQuery = query.Encode()
			case "different account":
				session = f.testAccountCookie(t, f.r.Account)
			case "no session":
				session = nil
			case "password changed":
				// JWT issue times have one-second precision.
				require.NoError(t, account.MarkPasswordChangedInTransaction(database.Conn(), time.Now().Add(time.Second)))
			case "legacy state":
				state, err := callback.Cookie(loginStateCookie)
				require.NoError(t, err)
				claims, err := f.service.Signer.ValidateAndGetClaims(state.Value)
				require.NoError(t, err)
				legacy := map[string]string{}
				for _, key := range []string{"cid", "st", "nonce", "vf", "rd", "test"} {
					legacy[key], _ = claims[key].(string)
				}
				state.Value, err = f.service.Signer.GenerateWithClaims(10*time.Minute, legacy)
				require.NoError(t, err)
				callback.Header.Del("Cookie")
				callback.AddCookie(state)
			}
			if session != nil {
				callback.AddCookie(session)
			}
			assertUnchanged(t, f, conn, callback)
		})
	}

	t.Run("stores a discovery failure", func(t *testing.T) {
		broken, _ := newFakeOIDC(t)
		broken.discoveryStatus = http.StatusInternalServerError
		broken.discoveryBody = "secret-issuer-body"
		input := connectionInput(true)
		input.Issuer = broken.issuer
		failed := f.put(input)
		response := f.testCallback(t, failed, broken, f.r.Account, settings)
		location, err := url.Parse(response.Header().Get("Location"))
		require.NoError(t, err)
		require.Equal(t, settings, location.Path)
		require.Equal(t, "failed", location.Query().Get("sso_test"))
		require.Equal(t, "begin", location.Query().Get("reason"))
		saved, err := models.FindSSOConnectionByID(database.Conn(), failed.ID)
		require.NoError(t, err)
		var result models.SSOTestResultDocument
		require.NoError(t, json.Unmarshal(saved.LastTestResult, &result))
		require.False(t, result.OK)
		require.Contains(t, result.Error, "SuperPlane could not read the identity provider configuration. Check the issuer URL.")
		require.Contains(t, result.Error, broken.issuer+"/.well-known/openid-configuration returned 500.")
		require.NotContains(t, result.Error, "secret-issuer-body")
	})

	for _, sessionType := range []string{"password-only session", "expired SSO proof"} {
		t.Run("preserves the result when SSO is required and the callback has a "+sessionType, func(t *testing.T) {
			f, fake, conn := activatedFakeConnection(t, models.SSOPresetOkta, func(fake *fakeOIDC) {
				fake.emailVerified = true
			})
			current := time.Now()
			f.service.Now = func() time.Time { return current }
			session := f.testAccountCookie(t, f.r.Account)
			if sessionType == "expired SSO proof" {
				login := f.callback(t, conn, fake, callbackOptions{})
				session = nil
				for _, cookie := range login.Result().Cookies() {
					if cookie.Name == "account_token" {
						session = cookie
						break
					}
				}
				require.NotNil(t, session)
			}
			started := f.startTest(t, conn, session, "")
			callback := testCallbackRequest(t, conn, fake, started)
			callback.AddCookie(session)

			conn.Enforcement = models.SSOEnforcementRequired
			conn.AllowOwnerBypass = false
			require.NoError(t, conn.Save(database.Conn()))
			if sessionType == "expired SSO proof" {
				current = current.Add(time.Duration(conn.MaxSessionAgeSeconds)*time.Second + time.Minute)
			}
			assertUnchanged(t, f, conn, callback)
		})
	}

	t.Run("preserves the result when SSO proof is revoked", func(t *testing.T) {
		f, fake, conn := activatedFakeConnection(t, models.SSOPresetOkta, func(fake *fakeOIDC) {
			fake.emailVerified = true
		})
		login := f.callback(t, conn, fake, callbackOptions{})
		var session *http.Cookie
		for _, cookie := range login.Result().Cookies() {
			if cookie.Name == "account_token" {
				session = cookie
			}
		}
		require.NotNil(t, session)
		started := f.startTest(t, conn, session, "")
		callback := testCallbackRequest(t, conn, fake, started)
		callback.AddCookie(session)
		identity, err := models.FindSSOIdentityByAccount(database.Conn(), conn.ID, f.r.Account.ID)
		require.NoError(t, err)
		require.NoError(t, identity.RevokeSessions(database.Conn(), time.Now()))
		assertUnchanged(t, f, conn, callback)
	})
}

func (f *flow) testCallback(t *testing.T, conn *models.SSOConnection, fake *fakeOIDC, account *models.Account, redirect string) *httptest.ResponseRecorder {
	t.Helper()
	session := f.testAccountCookie(t, account)
	started := f.startTest(t, conn, session, redirect)
	if !strings.Contains(started.Header().Get("Location"), "/authorize") {
		return started
	}
	callback := testCallbackRequest(t, conn, fake, started)
	callback.AddCookie(session)
	return f.completeTest(t, callback)
}

func (f *flow) testAccountCookie(t *testing.T, account *models.Account) *http.Cookie {
	t.Helper()
	if account == nil {
		return nil
	}
	token, err := authentication.GenerateAccountToken(f.service.Signer, account, time.Now(), time.Hour)
	require.NoError(t, err)
	return &http.Cookie{Name: "account_token", Value: token}
}

func (f *flow) startTest(t *testing.T, conn *models.SSOConnection, session *http.Cookie, redirect string) *httptest.ResponseRecorder {
	t.Helper()
	raw := "/auth/sso/" + conn.ID.String() + "/start?test=1"
	if redirect != "" {
		raw += "&redirect=" + url.QueryEscape(redirect)
	}
	start := httptest.NewRequest(http.MethodGet, raw, nil)
	if session != nil {
		start.AddCookie(session)
	}
	started := httptest.NewRecorder()
	f.service.AuthHandler().ServeHTTP(started, start)
	require.Equal(t, http.StatusFound, started.Code, started.Header().Get("Location"))
	return started
}

func testCallbackRequest(t *testing.T, conn *models.SSOConnection, fake *fakeOIDC, started *httptest.ResponseRecorder) *http.Request {
	t.Helper()
	location, err := url.Parse(started.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, fake.issuer+"/authorize", location.Scheme+"://"+location.Host+location.Path)
	fake.nonce = location.Query().Get("nonce")
	callback := httptest.NewRequest(http.MethodGet, "/auth/sso/"+conn.ID.String()+"/callback?code=code-1&state="+url.QueryEscape(location.Query().Get("state")), nil)
	for _, cookie := range started.Result().Cookies() {
		callback.AddCookie(cookie)
	}
	return callback
}

func (f *flow) completeTest(t *testing.T, callback *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	response := httptest.NewRecorder()
	f.service.AuthHandler().ServeHTTP(response, callback)
	require.Equal(t, http.StatusFound, response.Code)
	return response
}

type callbackOptions struct {
	session         *http.Cookie
	state           string
	keepNonce       bool
	dropCookie      bool
	otherConnection bool
	fields          log.Fields
}

func oidcAccountCookie(t *testing.T, response *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	require.Equal(t, http.StatusFound, response.Code)
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == "account_token" {
			return cookie
		}
	}
	t.Fatalf("no account cookie from %s", response.Header().Get("Location"))
	return nil
}

func (f *flow) callback(t *testing.T, conn *models.SSOConnection, fake *fakeOIDC, options callbackOptions) *httptest.ResponseRecorder {
	t.Helper()
	start := httptest.NewRequest(http.MethodGet, "/auth/sso/"+conn.ID.String()+"/start", nil)
	started := httptest.NewRecorder()
	f.service.AuthHandler().ServeHTTP(started, start)
	require.Equal(t, http.StatusFound, started.Code, started.Body.String())
	location, err := url.Parse(started.Header().Get("Location"))
	require.NoError(t, err)
	if !options.keepNonce {
		fake.nonce = location.Query().Get("nonce")
	}
	state := location.Query().Get("state")
	if options.state != "" {
		state = options.state
	}
	callback := httptest.NewRequest(http.MethodGet, "/auth/sso/"+conn.ID.String()+"/callback?code=code-1&state="+url.QueryEscape(state), nil)
	if options.session != nil {
		callback.AddCookie(options.session)
	}
	if !options.dropCookie {
		for _, cookie := range started.Result().Cookies() {
			if options.otherConnection && cookie.Name == loginStateCookie {
				token, err := f.service.Signer.GenerateWithClaims(10*time.Minute, map[string]string{
					"cid": "99999999-9999-4999-8999-999999999999", "st": state, "nonce": fake.nonce, "vf": "verifier", "rd": "", "test": "0",
				})
				require.NoError(t, err)
				cookie.Value = token
			}
			callback.AddCookie(cookie)
		}
	}
	if options.fields != nil {
		callback = callback.WithContext(logging.WithRequestLogFields(callback.Context(), options.fields))
	}
	response := httptest.NewRecorder()
	f.service.AuthHandler().ServeHTTP(response, callback)
	return response
}
