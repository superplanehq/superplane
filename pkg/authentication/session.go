package authentication

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	jwtLib "github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
)

const (
	defaultAccountSessionTTL    = 24 * time.Hour
	defaultAccountSessionMaxAge = 7 * 24 * time.Hour
	sessionStartClaim           = "ses"
	sessionIDClaim              = "sid"
)

var (
	accountSessionTTLOnce    sync.Once
	accountSessionTTL        time.Duration
	accountSessionMaxAgeOnce sync.Once
	accountSessionMaxAge     time.Duration
)

// AccountSessionTTL returns how long account_token cookies remain valid
// between activity refreshes. Override with ACCOUNT_SESSION_TTL.
func AccountSessionTTL() time.Duration {
	accountSessionTTLOnce.Do(func() {
		if v := os.Getenv("ACCOUNT_SESSION_TTL"); v != "" {
			if d, err := time.ParseDuration(v); err == nil && d > 0 {
				accountSessionTTL = d
				return
			}
		}
		accountSessionTTL = defaultAccountSessionTTL
	})
	return accountSessionTTL
}

// AccountSessionMaxAge returns the absolute lifetime of a login session,
// measured from the first sign-in, regardless of sliding refresh.
// Override with ACCOUNT_SESSION_MAX_AGE.
func AccountSessionMaxAge() time.Duration {
	accountSessionMaxAgeOnce.Do(func() {
		if v := os.Getenv("ACCOUNT_SESSION_MAX_AGE"); v != "" {
			if d, err := time.ParseDuration(v); err == nil && d > 0 {
				accountSessionMaxAge = d
				return
			}
		}
		accountSessionMaxAge = defaultAccountSessionMaxAge
	})
	return accountSessionMaxAge
}

// ResetAccountSessionTTLForTests clears cached session duration settings.
func ResetAccountSessionTTLForTests() {
	accountSessionTTLOnce = sync.Once{}
	accountSessionTTL = 0
	accountSessionMaxAgeOnce = sync.Once{}
	accountSessionMaxAge = 0
}

// SessionStartFromClaims returns when the login session began from the ses
// claim. Tokens without ses cannot be used for absolute max-age enforcement.
func SessionStartFromClaims(claims jwtLib.MapClaims) (time.Time, bool) {
	if ses, ok := claims[sessionStartClaim].(string); ok {
		if unix, err := strconv.ParseInt(ses, 10, 64); err == nil {
			return time.Unix(unix, 0), true
		}
	}

	return time.Time{}, false
}

// IsAccountSessionWithinMaxAge reports whether the session is still within
// its absolute lifetime cap. Tokens without ses are rejected.
func IsAccountSessionWithinMaxAge(claims jwtLib.MapClaims) bool {
	start, ok := SessionStartFromClaims(claims)
	if !ok {
		return false
	}

	return time.Since(start) <= AccountSessionMaxAge()
}

// SSOSessionClaim records organization SSO sign-ins on the account token.
// The value is connection_id:auth_unix entries joined with commas.
const SSOSessionClaim = "sso"

// GenerateAccountToken creates a signed account_token JWT with session tracking.
// extra claims are copied into the token. Reserved time claims stay owned by the signer.
func GenerateAccountToken(jwtSigner *jwt.Signer, accountID string, sessionStart time.Time, ttl time.Duration, extra ...map[string]string) (string, error) {
	claims := map[string]string{
		"sub":             accountID,
		sessionStartClaim: fmt.Sprintf("%d", sessionStart.Unix()),
	}
	if len(extra) > 0 {
		for key, value := range extra[0] {
			claims[key] = value
		}
	}
	if claims[sessionIDClaim] == "" {
		sessionID, err := uuid.NewRandom()
		if err != nil {
			return "", err
		}
		claims[sessionIDClaim] = sessionID.String()
	}
	return jwtSigner.GenerateWithClaims(ttl, claims)
}

// IssueAccountSession mints a fresh account_token for a new login session.
func IssueAccountSession(w http.ResponseWriter, r *http.Request, jwtSigner *jwt.Signer, accountID string) error {
	err := issueAccountSession(w, r, jwtSigner, accountID, time.Now())
	if err == nil {
		logging.AddRequestLogFields(r.Context(), log.Fields{
			"account_id": accountID,
			"object":     "account",
			"object_id":  accountID,
			"outcome":    "success",
		})
	}
	return err
}

func issueAccountSession(w http.ResponseWriter, r *http.Request, jwtSigner *jwt.Signer, accountID string, sessionStart time.Time, extra ...map[string]string) error {
	ttl := AccountSessionTTL()
	token, err := GenerateAccountToken(jwtSigner, accountID, sessionStart, ttl, extra...)
	if err != nil {
		return err
	}

	SetAccountCookie(w, r, token, ttl)
	return nil
}

// IssueAccountSessionWithClaims mints a session and keeps the supplied extra claims.
func IssueAccountSessionWithClaims(w http.ResponseWriter, r *http.Request, jwtSigner *jwt.Signer, accountID string, sessionStart time.Time, extra map[string]string) error {
	return issueAccountSession(w, r, jwtSigner, accountID, sessionStart, extra)
}

// MaybeRefreshAccountSession extends active sessions using a sliding window.
// Any authenticated activity reissues the token for another full TTL, except
// when the token was just minted or the absolute session max age is reached.
func MaybeRefreshAccountSession(w http.ResponseWriter, r *http.Request, jwtSigner *jwt.Signer, account *models.Account) {
	cookie, err := r.Cookie("account_token")
	if err != nil {
		return
	}

	claims, err := jwtSigner.ValidateAndGetClaims(cookie.Value)
	if err != nil {
		return
	}

	if !IsAccountSessionWithinMaxAge(claims) {
		return
	}

	iat, ok := claims["iat"].(float64)
	if !ok {
		return
	}

	if time.Since(time.Unix(int64(iat), 0)) < time.Minute {
		return
	}

	sessionStart, ok := SessionStartFromClaims(claims)
	if !ok {
		return
	}

	sessionID, _ := claims[sessionIDClaim].(string)
	extra := map[string]string{sessionIDClaim: sessionID}
	if sso, ok := claims[SSOSessionClaim].(string); ok && sso != "" {
		extra[SSOSessionClaim] = sso
	}
	_ = issueAccountSession(w, r, jwtSigner, account.ID.String(), sessionStart, extra)
}

// AccountSessionFromRequest reads signed session claims without loading the account.
func AccountSessionFromRequest(r *http.Request, jwtSigner *jwt.Signer) (AccountSession, error) {
	cookie, err := r.Cookie("account_token")
	if err != nil {
		return AccountSession{}, err
	}
	claims, err := jwtSigner.ValidateAndGetClaims(cookie.Value)
	if err != nil {
		return AccountSession{}, err
	}
	if !IsAccountSessionWithinMaxAge(claims) {
		return AccountSession{}, fmt.Errorf("session exceeded maximum age")
	}
	accountID, _ := claims["sub"].(string)
	if accountID == "" {
		return AccountSession{}, fmt.Errorf("account ID missing from token")
	}
	iat, _ := claims["iat"].(float64)
	sso, _ := claims[SSOSessionClaim].(string)
	sessionID, _ := claims[sessionIDClaim].(string)
	sessionStart, _ := SessionStartFromClaims(claims)
	return AccountSession{
		AccountID:    accountID,
		ID:           sessionID,
		IssuedAt:     int64(iat),
		SessionStart: sessionStart,
		SSO:          sso,
	}, nil
}
