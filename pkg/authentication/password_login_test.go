package authentication

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const fixtureLoginPassword = "fixture-password"

func TestPasswordLoginAttemptLimit(t *testing.T) {
	handler, registry := setupAuthHandler(t, false)
	createPasswordLoginFixture(t, registry.Account)
	router := passwordLoginRouter(handler)
	secondRouter := passwordLoginRouter(NewHandler(handler.jwtSigner, registry.AuthService, "test", "/templates", false, true, false))
	email := registry.Account.Email
	assertSuccess := func(response *httptest.ResponseRecorder) {
		require.Equal(t, http.StatusSeeOther, response.Code)
		require.Equal(t, "/settings", response.Header().Get("Location"))
		require.Equal(t, registry.Account.ID.String(), sessionAccountID(t, response, handler.jwtSigner))
	}

	for i := range 5 {
		remoteAddr := "198.51.100.1:1234"
		if i == 4 {
			// A successful login must not consume a slot or clear the four failures.
			assertSuccess(postPasswordLogin(secondRouter, email, fixtureLoginPassword))
			remoteAddr = "203.0.113.2:1234"
		}
		response := postPasswordLoginFrom(router, remoteAddr, email, "incorrect")
		require.Equal(t, http.StatusUnauthorized, response.Code)
		require.Equal(t, "Invalid email or password\n", response.Body.String())
	}

	db := database.DB(t.Context())
	var window models.PasswordLoginAttempt
	require.NoError(t, db.Take(&window).Error)
	var passwordQueries int
	observePasswordLoginQueries(t, func() { passwordQueries++ })
	throttled := postPasswordLogin(secondRouter, "  "+strings.ToUpper(email)+"  ", "incorrect")
	requirePasswordLoginThrottled(t, throttled)
	requirePasswordLoginThrottled(t, postPasswordLogin(router, email, fixtureLoginPassword))
	require.Zero(t, passwordQueries)
	requirePasswordLoginThrottled(t, postPasswordLoginFrom(secondRouter, "203.0.113.2:1234", email, fixtureLoginPassword))
	var afterRejections models.PasswordLoginAttempt
	require.NoError(t, db.First(&afterRejections, "id = ?", window.ID).Error)
	require.Equal(t, window.ExpiresAt, afterRejections.ExpiresAt)

	noPassword, err := models.CreateAccount("No password", "no-password@example.test")
	require.NoError(t, err)
	for _, otherEmail := range []string{"unknown@example.test", noPassword.Email} {
		for range 5 {
			response := postPasswordLogin(router, otherEmail, "incorrect")
			require.Equal(t, http.StatusUnauthorized, response.Code)
			require.Equal(t, "Invalid email or password\n", response.Body.String())
		}
		response := postPasswordLoginFrom(secondRouter, "203.0.113.2:1234", strings.ToUpper(otherEmail), "incorrect")
		requirePasswordLoginThrottled(t, response)
		require.Equal(t, throttled.Body.String(), response.Body.String())
	}
	require.NoError(t, db.Model(&window).Update("expires_at", time.Now().Add(-time.Second)).Error)
	queriesBeforeRetry := passwordQueries
	assertSuccess(postPasswordLoginFrom(secondRouter, "203.0.113.2:1234", email, fixtureLoginPassword))
	require.Equal(t, queriesBeforeRetry+1, passwordQueries)
}

func TestPasswordLoginConcurrentLimit(t *testing.T) {
	handler, registry := setupAuthHandler(t, false)
	createPasswordLoginFixture(t, registry.Account)
	routers := []*mux.Router{
		passwordLoginRouter(handler),
		passwordLoginRouter(NewHandler(handler.jwtSigner, registry.AuthService, "test", "/templates", false, true, false)),
	}
	finishVerification := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(finishVerification) })
	observePasswordLoginQueries(t, func() { <-finishVerification })
	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 10)
	var requests sync.WaitGroup
	defer func() {
		unblock()
		requests.Wait()
	}()
	for i := range 10 {
		requests.Go(func() {
			<-start
			responses <- postPasswordLogin(routers[i%2], registry.Account.Email, "incorrect")
		})
	}
	close(start)
	deadline := time.After(5 * time.Second)
	for range 5 {
		select {
		case response := <-responses:
			requirePasswordLoginThrottled(t, response)
		case <-deadline:
			t.Fatal("excess requests did not return while five attempts were pending")
		}
	}
	unblock()
	for range 5 {
		require.Equal(t, http.StatusUnauthorized, (<-responses).Code)
	}
}

func TestPasswordLoginAttemptStoreFailure(t *testing.T) {
	for _, operation := range []string{"admission", "release"} {
		t.Run(operation, func(t *testing.T) {
			handler, registry := setupAuthHandler(t, false)
			createPasswordLoginFixture(t, registry.Account)
			var passwordQueries int
			var releaseFailed bool
			db := database.DB(t.Context())
			const callback = "test:password_login_store_failure"
			if operation == "admission" {
				observePasswordLoginQueries(t, func() { passwordQueries++ })
				require.NoError(t, db.Callback().Row().Before("gorm:row").Register(callback, func(tx *gorm.DB) {
					if strings.Contains(tx.Statement.SQL.String(), "INSERT INTO password_login_attempts") {
						_ = tx.AddError(errors.New("fixture admission failure"))
					}
				}))
				t.Cleanup(func() { require.NoError(t, db.Callback().Row().Remove(callback)) })
			} else {
				require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register(callback, func(tx *gorm.DB) {
					if strings.Contains(tx.Statement.SQL.String(), "UPDATE password_login_attempts") {
						releaseFailed = true
						_ = tx.AddError(errors.New("fixture release failure"))
					}
				}))
				t.Cleanup(func() { require.NoError(t, db.Callback().Raw().Remove(callback)) })
			}

			response := postPasswordLogin(passwordLoginRouter(handler), registry.Account.Email, fixtureLoginPassword)
			if operation == "admission" {
				require.Equal(t, http.StatusServiceUnavailable, response.Code)
				require.Empty(t, cookieValue(response, "account_token"))
				require.Zero(t, passwordQueries)
				return
			}

			require.True(t, releaseFailed, "expected the counter update to fail")
			require.Equal(t, http.StatusSeeOther, response.Code)
			require.Equal(t, registry.Account.ID.String(), sessionAccountID(t, response, handler.jwtSigner))
		})
	}
}

func TestPasswordLoginCancelsAccountLookup(t *testing.T) {
	handler, _ := setupAuthHandler(t, false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	queries := database.DB(t.Context()).Callback().Query()
	const callback = "test:cancel_password_login_account_lookup"
	require.NoError(t, queries.Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "accounts" {
			cancel()
		}
	}))
	t.Cleanup(func() { require.NoError(t, queries.Remove(callback)) })

	form := url.Values{"email": {"unknown@example.test"}, "password": {fixtureLoginPassword}}
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/login", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	passwordLoginRouter(handler).ServeHTTP(response, request)

	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.Equal(t, http.StatusServiceUnavailable, response.Code)
}

func createPasswordLoginFixture(t *testing.T, account *models.Account) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(fixtureLoginPassword), bcrypt.MinCost)
	require.NoError(t, err)
	_, err = models.CreateAccountPasswordAuth(account.ID, string(hash))
	require.NoError(t, err)
}

func requirePasswordLoginThrottled(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	require.Equal(t, http.StatusTooManyRequests, response.Code)
	retry, err := strconv.Atoi(response.Header().Get("Retry-After"))
	require.NoError(t, err)
	require.Positive(t, retry)
	require.LessOrEqual(t, retry, 600)
	require.Empty(t, cookieValue(response, "account_token"))
}

func observePasswordLoginQueries(t *testing.T, observe func()) {
	t.Helper()
	const callback = "test:observe_password_login_query"
	queries := database.DB(t.Context()).Callback().Query()
	require.NoError(t, queries.Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "account_password_auth" {
			observe()
		}
	}))
	t.Cleanup(func() { require.NoError(t, queries.Remove(callback)) })
}

func passwordLoginRouter(handler *Handler) *mux.Router {
	handler.passwordLoginEnabled = true
	router := mux.NewRouter()
	handler.RegisterRoutes(router)
	return router
}

func postPasswordLogin(router http.Handler, email, password string) *httptest.ResponseRecorder {
	return postPasswordLoginFrom(router, "198.51.100.1:1234", email, password)
}

func postPasswordLoginFrom(router http.Handler, remoteAddr, email, password string) *httptest.ResponseRecorder {
	form := url.Values{"email": {email}, "password": {password}}
	request := httptest.NewRequest(http.MethodPost, "/login?redirect=/settings", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.RemoteAddr = remoteAddr
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}
