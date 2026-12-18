package authentication

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/markbates/goth"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestInvitationSignupWithRegistrationDisabled(t *testing.T) {
	for _, method := range []string{"password", "password with SMTP", "magic code", "provider"} {
		for _, scenario := range []struct {
			name       string
			state      string
			expired    bool
			wrongEmail bool
			sharedLink bool
			replaced   bool
			allowed    bool
			missing    bool
			unknown    bool
		}{
			{name: "invited email", state: models.InvitationStatePending, allowed: true},
			{name: "different email", state: models.InvitationStatePending, wrongEmail: true},
			{name: "expired invitation", state: models.InvitationStatePending, expired: true},
			{name: "canceled invitation", state: models.InvitationStateCanceled},
			{name: "swept expired invitation", state: models.InvitationStateExpired},
			{name: "accepted invitation", state: models.InvitationStateAccepted},
			{name: "shared invite link", sharedLink: true},
			{name: "replaced invitation", state: models.InvitationStatePending, replaced: true},
			{name: "missing invitation", missing: true},
			{name: "unknown invitation", unknown: true},
		} {
			t.Run(method+"/"+scenario.name, func(t *testing.T) {
				handler, registry := setupAuthHandler(t, true)
				t.Setenv("OWNER_SETUP_ENABLED", "yes")
				require.NoError(t, models.DeleteEmailSettings(models.EmailProviderSMTP))
				handler.passwordLoginEnabled = true
				handler.magicCodeEnabled = method == "magic code"
				if method == "password with SMTP" {
					require.NoError(t, models.UpsertEmailSettings(&models.EmailSettings{Provider: models.EmailProviderSMTP, SMTPHost: "unreachable.example.com", SMTPPort: 587}))
					t.Cleanup(func() { require.NoError(t, models.DeleteEmailSettings(models.EmailProviderSMTP)) })
				}
				email := "invited@example.com"
				token := uuid.NewString()
				redirect := "/invitations/" + token
				if scenario.sharedLink {
					link := support.SeedHistoricalInviteLink(t, registry.Organization.ID, true)
					token = link.Token.String()
					redirect = "/invite/" + token
				} else if !scenario.missing && !scenario.unknown {
					expiresAt := time.Now().Add(time.Hour)
					if scenario.expired {
						expiresAt = time.Now().Add(-time.Hour)
					}
					hash := crypto.HashToken(token)
					invitation := models.OrganizationInvitation{
						OrganizationID: registry.Organization.ID,
						Email:          email,
						Role:           models.RoleOrgOperator,
						InvitedBy:      registry.User,
						TokenHash:      &hash,
						State:          scenario.state,
						SentAt:         time.Now(),
						ExpiresAt:      expiresAt,
					}
					require.NoError(t, invitation.Save(database.Conn()))
					if scenario.replaced {
						require.NoError(t, database.Conn().Exec("INSERT INTO organization_invitation_replaced_tokens (invitation_id, token_hash) VALUES (?, ?)", invitation.ID, hash).Error)
						currentHash := crypto.HashToken(uuid.NewString())
						invitation.TokenHash = &currentHash
						require.NoError(t, invitation.Save(database.Conn()))
					}
				}
				if scenario.missing {
					token = ""
					redirect = "/"
				}
				if scenario.wrongEmail {
					email = "someone-else@example.com"
				}

				recorder := httptest.NewRecorder()
				switch method {
				case "password", "password with SMTP":
					form := url.Values{"name": {"Invited person"}, "email": {strings.ToUpper(email)}, "password": {"password123"}, "invite_token": {token}}
					if scenario.allowed && method == "password with SMTP" {
						code := "654321"
						_, err := models.CreateAccountMagicCode(email, crypto.HashToken(code), time.Now().Add(time.Hour))
						require.NoError(t, err)
						denied := httptest.NewRecorder()
						request := httptest.NewRequest(http.MethodPost, "/signup?redirect="+url.QueryEscape(redirect), strings.NewReader(form.Encode()))
						request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
						handler.handlePasswordSignup(denied, request)
						_, err = models.FindAccountByEmail(email)
						require.ErrorIs(t, err, gorm.ErrRecordNotFound)
						require.Empty(t, cookieValue(denied, "account_token"))
						require.NotEqual(t, http.StatusSeeOther, denied.Code)
						form.Set("email_code", "000000")
						invalid := httptest.NewRecorder()
						request = httptest.NewRequest(http.MethodPost, "/signup?redirect="+url.QueryEscape(redirect), strings.NewReader(form.Encode()))
						request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
						handler.handlePasswordSignup(invalid, request)
						require.Equal(t, http.StatusUnauthorized, invalid.Code)
						require.Empty(t, cookieValue(invalid, "account_token"))
						form.Set("email_code", code)
					}
					request := httptest.NewRequest(http.MethodPost, "/signup?redirect="+url.QueryEscape(redirect), strings.NewReader(form.Encode()))
					request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					handler.handlePasswordSignup(recorder, request)
				case "magic code":
					code := "123456"
					_, err := models.CreateAccountMagicCode(email, crypto.HashToken(code), time.Now().Add(time.Hour))
					require.NoError(t, err)
					form := url.Values{"email": {strings.ToUpper(email)}, "code": {code}}
					request := httptest.NewRequest(http.MethodPost, "/auth/magic-code/verify?redirect="+url.QueryEscape(redirect), strings.NewReader(form.Encode()))
					request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					handler.handleMagicCodeVerify(recorder, request)
				case "provider":
					request := mux.SetURLVars(httptest.NewRequest(http.MethodGet, "/auth/google/callback?state="+url.QueryEscape(redirect), nil), map[string]string{"provider": models.ProviderGoogle})
					handler.completeProviderAuth(recorder, request, goth.User{UserID: "invited-person", Email: strings.ToUpper(email), Name: "Invited person", Provider: models.ProviderGoogle})
				}

				account, err := models.FindAccountByEmail(email)
				if !scenario.allowed {
					require.ErrorIs(t, err, gorm.ErrRecordNotFound)
					require.Empty(t, cookieValue(recorder, "account_token"))
					if method == "provider" {
						require.Equal(t, http.StatusSeeOther, recorder.Code)
						require.Contains(t, recorder.Header().Get("Location"), "auth_error=signup_disabled")
						return
					}
					require.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
					return
				}
				require.NoError(t, err)
				require.Equal(t, account.ID.String(), sessionAccountID(t, recorder, handler.jwtSigner))
				location, err := url.Parse(recorder.Header().Get("Location"))
				require.NoError(t, err)
				if method == "magic code" {
					require.Equal(t, redirect, location.Query().Get("redirect"))
					return
				}
				require.Equal(t, redirect, location.Path)
			})
		}
	}
}

func TestInvitationPasswordSignupEmailSettings(t *testing.T) {
	for _, scenario := range []string{"closed installation", "hosted", "lookup failure", "SMTP changes", "existing account"} {
		t.Run(scenario, func(t *testing.T) {
			handler, registry := setupAuthHandler(t, true)
			handler.passwordLoginEnabled = true
			t.Setenv("OWNER_SETUP_ENABLED", "yes")
			db := database.Conn()
			require.NoError(t, models.DeleteEmailSettings(models.EmailProviderSMTP))
			t.Cleanup(func() { require.NoError(t, models.DeleteEmailSettings(models.EmailProviderSMTP)) })
			if scenario == "closed installation" {
				handler.blockSignup = false
				require.NoError(t, models.ApplyInstallationMetadata(db, func(metadata *models.InstallationMetadata) { metadata.SignupsEnabled = false }))
			}
			if scenario == "hosted" {
				t.Setenv("OWNER_SETUP_ENABLED", "no")
			}
			if scenario == "lookup failure" {
				callback := "test:email_settings_failure"
				require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table == "email_settings" {
						tx.AddError(errors.New("email settings unavailable"))
					}
				}))
				t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })
			}
			email := "invited@example.com"
			token := uuid.NewString()
			hash := crypto.HashToken(token)
			invitation := models.OrganizationInvitation{OrganizationID: registry.Organization.ID, Email: email, Role: models.RoleOrgOperator, InvitedBy: registry.User, TokenHash: &hash, State: models.InvitationStatePending, SentAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
			require.NoError(t, invitation.Save(db))
			if scenario == "existing account" {
				_, err := models.CreateAccount("Existing person", email)
				require.NoError(t, err)
			}
			signup := func() *httptest.ResponseRecorder {
				form := url.Values{"name": {"Invited person"}, "email": {strings.ToUpper(email)}, "password": {"password123"}, "invite_token": {token}}
				request := httptest.NewRequest(http.MethodPost, "/signup?redirect="+url.QueryEscape("/invitations/"+token), strings.NewReader(form.Encode()))
				request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				recorder := httptest.NewRecorder()
				handler.handlePasswordSignup(recorder, request)
				return recorder
			}
			if scenario == "SMTP changes" {
				// Use the same handler across settings changes; no restart is required.
				require.NoError(t, models.UpsertEmailSettings(&models.EmailSettings{Provider: models.EmailProviderSMTP, SMTPHost: "unreachable.example.com", SMTPPort: 587}))
				challenge := signup()
				require.Equal(t, http.StatusUnauthorized, challenge.Code, challenge.Body.String())
				require.Contains(t, challenge.Body.String(), authErrorEmailVerificationRequired)
				require.Empty(t, cookieValue(challenge, "account_token"))
				require.NoError(t, models.DeleteEmailSettings(models.EmailProviderSMTP))
			}
			recorder := signup()
			if scenario == "hosted" || scenario == "lookup failure" || scenario == "existing account" {
				expected := map[string]int{"hosted": http.StatusUnauthorized, "lookup failure": http.StatusInternalServerError, "existing account": http.StatusConflict}[scenario]
				require.Equal(t, expected, recorder.Code, recorder.Body.String())
				require.Empty(t, cookieValue(recorder, "account_token"))
				if scenario != "existing account" {
					_, err := models.FindAccountByEmail(email)
					require.ErrorIs(t, err, gorm.ErrRecordNotFound)
				}
				return
			}
			require.Equal(t, http.StatusSeeOther, recorder.Code, recorder.Body.String())
			account, err := models.FindAccountByEmail(email)
			require.NoError(t, err)
			require.Equal(t, account.ID.String(), sessionAccountID(t, recorder, handler.jwtSigner))
			location, err := url.Parse(recorder.Header().Get("Location"))
			require.NoError(t, err)
			require.Equal(t, "/invitations/"+token, location.Path)
			if scenario == "closed installation" {
				count, err := models.CountRecentMagicCodes(email, time.Now().Add(-time.Hour))
				require.NoError(t, err)
				require.Zero(t, count)
			}
			form := url.Values{"email": {email}, "password": {"password123"}}
			request := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			login := httptest.NewRecorder()
			handler.handlePasswordLogin(login, request)
			require.Equal(t, account.ID.String(), sessionAccountID(t, login, handler.jwtSigner))
		})
	}
}

func TestInvitationPreview(t *testing.T) {
	handler, registry := setupAuthHandler(t, true)
	router := mux.NewRouter()
	handler.RegisterRoutes(router)
	token := uuid.NewString()
	hash := crypto.HashToken(token)
	now := time.Now()
	invitation := models.OrganizationInvitation{
		OrganizationID: registry.Organization.ID,
		Email:          "invited@example.com",
		Role:           models.RoleOrgOperator,
		InvitedBy:      registry.User,
		TokenHash:      &hash,
		State:          models.InvitationStatePending,
		SentAt:         now,
		ExpiresAt:      now.Add(time.Hour),
	}
	db := database.DB(t.Context())
	require.NoError(t, invitation.Save(db))

	preview := func(token string) *httptest.ResponseRecorder {
		form := url.Values{"invite_token": {token}}
		request := httptest.NewRequest(http.MethodPost, "/auth/invitation-preview", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
		return response
	}

	// The fixture uses an email address as the inviter's display name.
	response := preview(token)
	require.JSONEq(t, `{"organizationName":"`+registry.Organization.Name+`"}`, response.Body.String())

	require.NoError(t, db.Model(&models.User{}).Where("id = ?", registry.User).Update("name", "Asha").Error)
	response = preview(token)
	require.Equal(t, http.StatusOK, response.Code)
	require.JSONEq(t, `{"inviterName":"Asha","organizationName":"`+registry.Organization.Name+`"}`, response.Body.String())

	require.Equal(t, http.StatusNoContent, preview(uuid.NewString()).Code)
	for _, state := range []string{models.InvitationStateCanceled, models.InvitationStateAccepted, models.InvitationStatePending} {
		invitation.State = state
		if state == models.InvitationStatePending {
			invitation.ExpiresAt = now.Add(-time.Minute)
		}
		require.NoError(t, invitation.Save(db))
		response = preview(token)
		require.Equal(t, http.StatusNoContent, response.Code)
		require.Empty(t, response.Body.String())
	}
}
