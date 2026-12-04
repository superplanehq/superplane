package authentication

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	jwtLib "github.com/golang-jwt/jwt/v4"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
)

const (
	defaultAccountSessionTTL    = 24 * time.Hour
	defaultAccountSessionMaxAge = 7 * 24 * time.Hour
	sessionStartClaim           = "ses"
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
func GenerateAccountToken(jwtSigner *jwt.Signer, accountID string, sessionStart time.Time, ttl time.Duration, generation int64, extra ...map[string]string) (string, error) {
	return generateAccountToken(jwtSigner, accountID, sessionStart, ttl, &generation, extra...)
}

func generateAccountToken(jwtSigner *jwt.Signer, accountID string, sessionStart time.Time, ttl time.Duration, generation *int64, extra ...map[string]string) (string, error) {
	claims := map[string]string{}
	if len(extra) > 0 {
		for key, value := range extra[0] {
			claims[key] = value
		}
	}
	claims["sub"] = accountID
	claims[sessionStartClaim] = strconv.FormatInt(sessionStart.Unix(), 10)
	if generation != nil {
		if *generation < 0 {
			return "", fmt.Errorf("invalid session generation")
		}
		claims[jwt.SessionGenerationClaim] = strconv.FormatInt(*generation, 10)
	} else {
		delete(claims, jwt.SessionGenerationClaim)
	}
	return jwtSigner.GenerateWithClaims(ttl, claims)
}

// IssueAccountSession mints a fresh account_token for a new login session.
func IssueAccountSession(w http.ResponseWriter, r *http.Request, jwtSigner *jwt.Signer, account *models.Account) error {
	accountID := account.ID.String()
	generation := account.SessionGeneration
	err := issueAccountSession(w, r, jwtSigner, accountID, time.Now(), &generation)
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

func issueAccountSession(w http.ResponseWriter, r *http.Request, jwtSigner *jwt.Signer, accountID string, sessionStart time.Time, generation *int64, extra ...map[string]string) error {
	ttl := AccountSessionTTL()
	token, err := generateAccountToken(jwtSigner, accountID, sessionStart, ttl, generation, extra...)
	if err != nil {
		return err
	}

	SetAccountCookie(w, r, token, ttl)
	return nil
}

// IssueAccountSessionWithClaims mints a session and keeps the supplied extra claims.
func IssueAccountSessionWithClaims(w http.ResponseWriter, r *http.Request, jwtSigner *jwt.Signer, accountID string, sessionStart time.Time, generation int64, extra map[string]string) error {
	return issueAccountSession(w, r, jwtSigner, accountID, sessionStart, &generation, extra)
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

	generation, err := jwt.SessionGenerationFromClaims(claims)
	if err != nil {
		return
	}
	extra := map[string]string{}
	if sso, ok := claims[SSOSessionClaim].(string); ok && sso != "" {
		extra[SSOSessionClaim] = sso
	}
	_ = issueAccountSession(w, r, jwtSigner, account.ID.String(), sessionStart, generation, extra)
}

// AccountSessionFromRequest reads the account cookie claims used by SSO.
// It does not load the account or check that the session generation is current.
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
	generation, err := jwt.SessionGenerationFromClaims(claims)
	if err != nil {
		return AccountSession{}, err
	}
	iat, _ := claims["iat"].(float64)
	sso, _ := claims[SSOSessionClaim].(string)
	sessionStart, _ := SessionStartFromClaims(claims)
	return AccountSession{
		AccountID:         accountID,
		IssuedAt:          int64(iat),
		SessionStart:      sessionStart,
		SSO:               sso,
		SessionGeneration: generation,
	}, nil
}
