package authentication

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	jwtLib "github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
)

func TestMagicLinkVerification(t *testing.T) {
	handler, registry := setupAuthHandler(t, true)
	handler.magicCodeEnabled = true
	email := registry.Account.Email
	db := database.DB(t.Context())
	issuedAt := time.Now().Add(-time.Minute).Truncate(time.Second)
	seed := func(t *testing.T, digits string, createdAt, expiresAt time.Time) *models.AccountMagicCode {
		t.Helper()
		code := &models.AccountMagicCode{
			Email: email, CodeHash: crypto.HashToken(digits), CreatedAt: createdAt, ExpiresAt: expiresAt,
		}
		require.NoError(t, db.Create(code).Error)
		return code
	}
	sign := func(t *testing.T, digits, recordID string, issuedAt, expiresAt time.Time) string {
		t.Helper()
		claims := jwtLib.MapClaims{
			"email": email, "code": digits, "iat": issuedAt.Unix(), "exp": expiresAt.Unix(), "type": "magic_link",
		}
		if recordID != "" {
			claims["code_id"] = recordID
		}
		token, err := jwtLib.NewWithClaims(jwtLib.SigningMethodHS256, claims).SignedString([]byte(handler.jwtSigner.Secret))
		require.NoError(t, err)
		return token
	}
	verify := func(form url.Values) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/auth/magic-code/verify", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		handler.handleMagicCodeVerify(response, request)
		return response
	}
	verifyLink := func(t *testing.T, token string, status int) {
		t.Helper()
		response := verify(url.Values{"token": {token}})
		require.Equal(t, status, response.Code, response.Body.String())
		if status == http.StatusSeeOther {
			require.Equal(t, registry.Account.ID.String(), sessionAccountID(t, response, handler.jwtSigner))
			return
		}
		require.Empty(t, cookieValue(response, "account_token"))
	}
	expiresAt := issuedAt.Add(magicCodeTTL)

	t.Run("invalid tokens never fall back to digits or cost numeric attempts", func(t *testing.T) {
		const digits = "123456"
		record := seed(t, digits, issuedAt, expiresAt)
		valid := sign(t, digits, record.ID.String(), issuedAt, expiresAt)
		parts := strings.Split(valid, ".")
		replacement := "A"
		if parts[2][0] == 'A' {
			replacement = "B"
		}
		parts[2] = replacement + parts[2][1:]
		for _, token := range []string{
			"",
			strings.Join(parts, "."),
			sign(t, digits, record.ID.String(), issuedAt.Add(-magicCodeTTL), issuedAt),
			sign(t, digits, uuid.Nil.String(), issuedAt, expiresAt),
		} {
			response := verify(url.Values{"token": {token}, "email": {email}, "code": {digits}})
			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			require.Empty(t, cookieValue(response, "account_token"))
		}
		for range magicCodeMaxVerifyAttempts {
			verifyLink(t, sign(t, digits, uuid.NewString(), issuedAt, expiresAt), http.StatusUnauthorized)
		}
		response := verify(url.Values{"email": {email}, "code": {digits}})
		require.Equal(t, http.StatusSeeOther, response.Code, response.Body.String())
	})

	t.Run("an unexpired token cannot redeem an expired row", func(t *testing.T) {
		const digits = "123457"
		record := seed(t, digits, issuedAt.Add(-magicCodeTTL), issuedAt)
		verifyLink(t, sign(t, digits, record.ID.String(), issuedAt, expiresAt), http.StatusUnauthorized)
	})

	t.Run("a bound link stays on its own row when another row has the same digits", func(t *testing.T) {
		const digits = "123458"
		first := seed(t, digits, issuedAt, expiresAt)
		second := seed(t, digits, issuedAt, expiresAt)
		firstLink := sign(t, digits, first.ID.String(), issuedAt, expiresAt)
		verifyLink(t, firstLink, http.StatusSeeOther)
		verifyLink(t, firstLink, http.StatusUnauthorized)
		verifyLink(t, sign(t, digits, second.ID.String(), issuedAt, expiresAt), http.StatusSeeOther)
	})

	t.Run("a legacy link selects a unique issuance and cannot move to a later row", func(t *testing.T) {
		const digits = "123459"
		seed(t, digits, issuedAt.Add(-time.Second), expiresAt)
		seed(t, digits, issuedAt.Add(time.Second), expiresAt.Add(time.Second))
		legacy := sign(t, digits, "", issuedAt, expiresAt)
		verifyLink(t, legacy, http.StatusSeeOther)
		verifyLink(t, legacy, http.StatusUnauthorized)
	})

	t.Run("a used row still makes a legacy link ambiguous", func(t *testing.T) {
		const digits = "123460"
		first := seed(t, digits, issuedAt, expiresAt)
		second := seed(t, digits, issuedAt, expiresAt)
		verifyLink(t, sign(t, digits, first.ID.String(), issuedAt, expiresAt), http.StatusSeeOther)
		verifyLink(t, sign(t, digits, "", issuedAt, expiresAt), http.StatusUnauthorized)
		verifyLink(t, sign(t, digits, second.ID.String(), issuedAt, expiresAt), http.StatusSeeOther)
	})
}
