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
	passwordVersionClaim        = "password_version"
)

// AccountSession contains signed account cookie claims.
type AccountSession struct {
	AccountID       string
	ID              string
	IssuedAt        int64
	SessionStart    time.Time
	SSO             string
	PasswordVersion string
}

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
// The value uses the format defined by FormatSSOSessions.
const SSOSessionClaim = "sso"

// GenerateAccountToken creates a signed account_token JWT with session tracking.
// Extra claims cannot change the account, session start, or password version.
func GenerateAccountToken(jwtSigner *jwt.Signer, account *models.Account, sessionStart time.Time, ttl time.Duration, extra ...map[string]string) (string, error) {
	return generateAccountToken(jwtSigner, account.ID.String(), account.PasswordVersion(), sessionStart, ttl, extra...)
}

func generateAccountToken(jwtSigner *jwt.Signer, accountID, passwordVersion string, sessionStart time.Time, ttl time.Duration, extra ...map[string]string) (string, error) {
	claims := make(map[string]string)
	for _, fields := range extra {
		for key, value := range fields {
			claims[key] = value
		}
	}
	claims["sub"] = accountID
	claims[sessionStartClaim] = strconv.FormatInt(sessionStart.Unix(), 10)
	claims[passwordVersionClaim] = passwordVersion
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
func IssueAccountSession(w http.ResponseWriter, r *http.Request, jwtSigner *jwt.Signer, account *models.Account) error {
	err := IssueAccountSessionWithClaims(w, r, jwtSigner, account, time.Now(), nil)
	if err == nil {
		accountID := account.ID.String()
		logging.AddRequestLogFields(r.Context(), log.Fields{
			"account_id": accountID,
			"object":     "account",
			"object_id":  accountID,
			"outcome":    "success",
		})
	}
	return err
}

func issueAccountSession(w http.ResponseWriter, r *http.Request, jwtSigner *jwt.Signer, accountID, passwordVersion string, sessionStart time.Time, extra map[string]string) error {
	ttl := AccountSessionTTL()
	token, err := generateAccountToken(jwtSigner, accountID, passwordVersion, sessionStart, ttl, extra)
	if err != nil {
		return err
	}

	SetAccountCookie(w, r, token, ttl)
	return nil
}

// IssueAccountSessionWithClaims mints a session and keeps the supplied extra claims.
func IssueAccountSessionWithClaims(w http.ResponseWriter, r *http.Request, jwtSigner *jwt.Signer, account *models.Account, sessionStart time.Time, extra map[string]string) error {
	return issueAccountSession(w, r, jwtSigner, account.ID.String(), account.PasswordVersion(), sessionStart, extra)
}

// MaybeRefreshAccountSession extends active sessions using a sliding window.
// Call only after authenticating the request. This reissues the same session except
// when the token was just minted or the absolute session max age is reached.
func MaybeRefreshAccountSession(w http.ResponseWriter, r *http.Request, jwtSigner *jwt.Signer) {
	session, err := AccountSessionFromRequest(r, jwtSigner)
	if err != nil || session.PasswordVersion == "" || session.IssuedAt == 0 {
		return
	}
	if time.Since(time.Unix(session.IssuedAt, 0)) < time.Minute {
		return
	}

	extra := map[string]string{sessionIDClaim: session.ID}
	if session.SSO != "" {
		extra[SSOSessionClaim] = session.SSO
	}
	_ = issueAccountSession(w, r, jwtSigner, session.AccountID, session.PasswordVersion, session.SessionStart, extra)
}

// AccountSessionFromRequest reads signed claims without authenticating the account.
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
	passwordVersion, _ := claims[passwordVersionClaim].(string)
	return AccountSession{
		AccountID:       accountID,
		ID:              sessionID,
		IssuedAt:        int64(iat),
		SessionStart:    sessionStart,
		SSO:             sso,
		PasswordVersion: passwordVersion,
	}, nil
}

// MatchesAccount compares signed browser claims to the persisted credential version.
func (s AccountSession) MatchesAccount(account *models.Account) bool {
	return s.AccountID == account.ID.String() && s.PasswordVersion == account.PasswordVersion()
}
