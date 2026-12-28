package authentication

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/markbates/goth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

func TestSignInLinkRejectsInvalidSessionStart(t *testing.T) {
	for _, sessionStart := range []struct {
		name  string
		value string
	}{
		{"expired", strconv.FormatInt(time.Now().Add(-AccountSessionMaxAge()-time.Hour).Unix(), 10)},
		{"missing", ""},
		{"invalid", "not-a-timestamp"},
	} {
		t.Run(sessionStart.name, func(t *testing.T) {
			for _, decision := range []string{"initiation", "authenticated provider", "completion"} {
				t.Run(decision, func(t *testing.T) {
					handler, registry := setupAuthHandler(t, false)
					claims := map[string]string{"sub": registry.Account.ID.String(), passwordVersionClaim: registry.Account.PasswordVersion()}
					if sessionStart.value != "" {
						claims[sessionStartClaim] = sessionStart.value
					}
					token, err := handler.jwtSigner.GenerateWithClaims(time.Hour, claims)
					require.NoError(t, err)
					validated, err := handler.jwtSigner.ValidateAndGetClaims(token)
					require.NoError(t, err)
					require.True(t, registry.Account.IsSessionFresh(int64(validated["iat"].(float64))))
					require.False(t, registry.Account.IsBlocked())
					providerUser := goth.User{Provider: models.ProviderGoogle, UserID: "unused-google-identity", Email: "other@example.com"}
					var before []models.AccountProvider
					require.NoError(t, database.Conn().Order("id").Find(&before).Error)

					recorder := httptest.NewRecorder()
					switch decision {
					case "initiation":
						request := linkSessionRequest(token, "/auth/google?intent=link&redirect=/")
						state, err := handler.authStateForRequest(recorder, request)
						assert.Error(t, err)
						assert.Empty(t, state)
						assert.Equal(t, http.StatusUnauthorized, recorder.Code)

					case "authenticated provider":
						request := linkSessionRequest(token, "/auth/google?intent=link&redirect=/")
						handler.finishProviderAuth(recorder, request, providerUser)
						assert.Equal(t, http.StatusUnauthorized, recorder.Code)
					case "completion":
						signedState, err := handler.signLinkState(registry.Account.ID.String(), models.ProviderGoogle, "/")
						require.NoError(t, err)
						handler.completeProviderAuth(recorder, linkSessionRequest(token, "/auth/google/callback?state="+url.QueryEscape(signedState)), providerUser)
						assert.Equal(t, http.StatusSeeOther, recorder.Code)
						assert.Equal(t, "/login?redirect=%2F", recorder.Header().Get("Location"))
					}
					assert.Empty(t, recorder.Result().Cookies())
					var after []models.AccountProvider
					require.NoError(t, database.Conn().Order("id").Find(&after).Error)
					assert.Equal(t, before, after)
				})
			}
		})
	}
}

func TestSignInLinkRechecksSessionLifetimeAtCompletion(t *testing.T) {
	t.Cleanup(ResetAccountSessionTTLForTests)
	t.Setenv("ACCOUNT_SESSION_MAX_AGE", "2h")
	ResetAccountSessionTTLForTests()
	handler, registry := setupAuthHandler(t, false)
	token, err := GenerateAccountToken(handler.jwtSigner, registry.Account, time.Now().Add(-90*time.Minute), time.Hour)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	state, err := handler.authStateForRequest(recorder, linkSessionRequest(token, "/auth/google?intent=link&redirect=/"))
	require.NoError(t, err)
	require.NotEmpty(t, state)

	// Cross the absolute deadline without expiring the JWT or OAuth state.
	t.Setenv("ACCOUNT_SESSION_MAX_AGE", "1h")
	ResetAccountSessionTTLForTests()
	_, err = handler.jwtSigner.ValidateAndGetClaims(token)
	require.NoError(t, err)
	_, err = handler.parseLinkState(state)
	require.NoError(t, err)
	recorder = httptest.NewRecorder()
	handler.completeProviderAuth(recorder, linkSessionRequest(token, "/auth/google/callback?state="+url.QueryEscape(state)), goth.User{
		Provider: models.ProviderGoogle, UserID: "unused-google-identity", Email: "other@example.com",
	})
	assert.Equal(t, http.StatusSeeOther, recorder.Code)
	assert.Equal(t, "/login?redirect=%2F", recorder.Header().Get("Location"))
	assert.Empty(t, recorder.Result().Cookies())
	_, err = registry.Account.FindAccountProviderByID(models.ProviderGoogle, "unused-google-identity")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestValidSignInLinkPermitsLaterLogin(t *testing.T) {
	handler, registry := setupAuthHandler(t, false)
	token, err := GenerateAccountToken(handler.jwtSigner, registry.Account, time.Now(), time.Hour)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	state, err := handler.authStateForRequest(recorder, linkSessionRequest(token, "/auth/google?intent=link&redirect=/"))
	require.NoError(t, err)
	providerUser := goth.User{Provider: models.ProviderGoogle, UserID: "unused-google-identity", Email: "other@example.com"}
	recorder = httptest.NewRecorder()
	handler.completeProviderAuth(recorder, linkSessionRequest(token, "/auth/google/callback?state="+url.QueryEscape(state)), providerUser)
	require.Equal(t, http.StatusSeeOther, recorder.Code)
	assert.Equal(t, "/?auth_link_result=connected&provider=google", recorder.Header().Get("Location"))
	linked, err := models.FindAccountByProvider(database.Conn(), providerUser.Provider, providerUser.UserID)
	require.NoError(t, err)
	assert.Equal(t, registry.Account.ID, linked.ID)

	recorder = httptest.NewRecorder()
	handler.completeProviderAuth(recorder, httptest.NewRequest(http.MethodGet, "/auth/google/callback", nil), providerUser)
	require.Equal(t, http.StatusTemporaryRedirect, recorder.Code)
	cookies := recorder.Result().Cookies()
	require.Len(t, cookies, 1)
	require.Equal(t, "account_token", cookies[0].Name)
	claims, err := handler.jwtSigner.ValidateAndGetClaims(cookies[0].Value)
	require.NoError(t, err)
	assert.Equal(t, registry.Account.ID.String(), claims["sub"])
	start, ok := SessionStartFromClaims(claims)
	require.True(t, ok)
	assert.WithinDuration(t, time.Now(), start, 5*time.Second)
	assert.True(t, IsAccountSessionWithinMaxAge(claims))
}

func TestProviderLinkCannotCompleteAfterPasswordRotation(t *testing.T) {
	for _, intent := range []string{authLinkIntent, authConnectIntent} {
		t.Run(intent, func(t *testing.T) {
			handler, account, provider := setupOAuthLinking(t, intent)
			token, err := GenerateAccountToken(handler.jwtSigner, account, time.Now(), time.Hour)
			require.NoError(t, err)
			state, err := handler.authStateForRequest(httptest.NewRecorder(), oauthLinkingRequest(provider.Provider, intent, token))
			require.NoError(t, err)
			require.NotEmpty(t, state)
			issued := int64(mustClaims(t, handler.jwtSigner, token)["iat"].(float64))
			db := database.DB(t.Context())
			require.NoError(t, account.MarkPasswordChangedInTransaction(db, time.Unix(issued, 0).Add(time.Microsecond)))

			request := oauthLinkingRequest(provider.Provider, intent, token)
			request.URL.Path += "/callback"
			request.URL.RawQuery = url.Values{"state": {state}}.Encode()
			res := httptest.NewRecorder()
			handler.completeProviderAuth(res, request, provider)
			require.Equal(t, http.StatusSeeOther, res.Code)
			require.Contains(t, res.Header().Get("Location"), "/login?")
			require.Empty(t, res.Result().Cookies())
			assertOAuthLinkingPersistence(t, account, provider, intent, false)
		})
	}
}

func TestAccountConnectionRejectsExpiredSession(t *testing.T) {
	handler, registry := setupAuthHandler(t, false)
	token, err := GenerateAccountToken(handler.jwtSigner, registry.Account, time.Now().Add(-AccountSessionMaxAge()-time.Hour), time.Hour)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	state, err := handler.authStateForRequest(recorder, linkSessionRequest(token, "/auth/github?intent=connect&redirect=/"))
	assert.Error(t, err)
	assert.Empty(t, state)
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)

	state, err = handler.signConnectState(registry.Account.ID.String(), models.ProviderGitHub, "/")
	require.NoError(t, err)
	recorder = httptest.NewRecorder()
	handler.completeProviderAuth(recorder, linkSessionRequest(token, "/auth/github/callback?state="+url.QueryEscape(state)), goth.User{
		Provider: models.ProviderGitHub, UserID: "12345", NickName: "unused-identity",
	})
	assert.Equal(t, http.StatusSeeOther, recorder.Code)
	assert.Equal(t, "/login?redirect=%2F", recorder.Header().Get("Location"))
	assert.Empty(t, recorder.Result().Cookies())
	_, err = models.FindAccountLinkedAccount(database.Conn(), registry.Account.ID, models.ProviderGitHub)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func linkSessionRequest(token, path string) *http.Request {
	request := httptest.NewRequest(http.MethodGet, path, nil)
	provider := models.ProviderGoogle
	if request.URL.Path == "/auth/github" || request.URL.Path == "/auth/github/callback" {
		provider = models.ProviderGitHub
	}
	request = mux.SetURLVars(request, map[string]string{"provider": provider})
	request.AddCookie(&http.Cookie{Name: "account_token", Value: token})
	return request
}
