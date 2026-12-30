package authentication

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	jwtLib "github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/markbates/goth"
	"github.com/markbates/goth/gothic"
	"github.com/markbates/goth/providers/github"
	"github.com/markbates/goth/providers/google"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/supportsession"
	"github.com/superplanehq/superplane/pkg/utils"
	"gorm.io/gorm"
)

const SignupDisabledError = "signup is currently disabled"

var errGitHubSignInNotConfigured = errors.New("GitHub login is not configured: set GITHUB_CLIENT_ID and GITHUB_CLIENT_SECRET, then restart SuperPlane")

const (
	magicCodeLength                    = 6
	magicCodeTTL                       = 10 * time.Minute
	magicCodeRateLimit                 = 5
	magicCodeRateWindow                = 10 * time.Minute
	magicCodeMaxVerifyAttempts         = 3
	authSignupStatePrefix              = "signup:"
	authSignupResultParam              = "auth_signup_result"
	authErrorParam                     = "auth_error"
	authErrorSignupDisabled            = "signup_disabled"
	authErrorEmailVerificationRequired = "email_verification_required"
	authProviderParam                  = "provider"
	jsonContentType                    = "application/json"
)

type Handler struct {
	jwtSigner            *jwt.Signer
	authService          authorization.Authorization
	isDev                bool
	templateDir          string
	blockSignup          bool
	passwordLoginEnabled bool
	magicCodeEnabled     bool
	sso                  SSOHooks
}

// SSOHooks reports installation SSO state and an optional identity-provider sign-out URL.
type SSOHooks interface {
	ActiveConnectionExists(ctx context.Context) (bool, error)
	EndSession(ctx context.Context, accountID string, ssoClaim string) (url string, ok bool)
}

type ProviderConfig struct {
	Key         string
	Secret      string
	CallbackURL string
}

func NewHandler(jwtSigner *jwt.Signer, authService authorization.Authorization, appEnv string, templateDir string, blockSignup bool, passwordLoginEnabled bool, magicCodeEnabled bool) *Handler {
	return &Handler{
		jwtSigner:            jwtSigner,
		authService:          authService,
		isDev:                appEnv == "development",
		templateDir:          templateDir,
		blockSignup:          blockSignup,
		passwordLoginEnabled: passwordLoginEnabled,
		magicCodeEnabled:     magicCodeEnabled,
	}
}

// PasswordLoginEnabled reports whether email/password authentication is
// currently enabled for this installation. Used by handlers outside this
// package (e.g. the change-password endpoint) that should refuse work
// when the feature is disabled.
// SetSSO connects organization SSO to the login and logout handlers.
func (a *Handler) SetSSO(hooks SSOHooks) {
	a.sso = hooks
}

func (a *Handler) PasswordLoginEnabled() bool {
	return a.passwordLoginEnabled
}

func (a *Handler) InitializeProviders(providers map[string]ProviderConfig) {
	var gothProviders []goth.Provider

	for providerName, config := range providers {
		if config.Key == "" || config.Secret == "" {
			log.Warnf("%s OAuth not configured - missing key/secret", providerName)
			continue
		}

		switch providerName {
		case models.ProviderGitHub:
			gothProviders = append(gothProviders, github.New(config.Key, config.Secret, config.CallbackURL, "user:email"))
			log.Infof("GitHub OAuth provider initialized")
		case models.ProviderBitbucket:
			gothProviders = append(gothProviders, newBitbucketProvider(config.Key, config.Secret, config.CallbackURL))
			log.Infof("Bitbucket OAuth provider initialized")
		case models.ProviderGoogle:
			gothProviders = append(gothProviders, google.New(config.Key, config.Secret, config.CallbackURL, "email", "profile"))
			log.Infof("Google OAuth provider initialized")
		default:
			log.Warnf("Unknown provider: %s", providerName)
		}
	}

	if len(gothProviders) > 0 {
		goth.UseProviders(gothProviders...)
	} else {
		log.Warn("No OAuth providers configured")
	}
}

func (a *Handler) RegisterRoutes(router *mux.Router) {
	protectOrigin := http.NewCrossOriginProtection().Handler
	router.Handle("/logout", protectOrigin(http.HandlerFunc(a.handleLogout)))
	router.HandleFunc("/auth/config", a.handleAuthConfig).Methods("GET")
	if a.passwordLoginEnabled {
		router.Handle("/login", protectOrigin(http.HandlerFunc(a.handlePasswordLogin))).Methods("POST")
		router.Handle("/signup", protectOrigin(http.HandlerFunc(a.handlePasswordSignup))).Methods("POST")
	}
	if a.magicCodeEnabled {
		router.Handle("/auth/magic-code/request", protectOrigin(http.HandlerFunc(a.handleMagicCodeRequest))).Methods("POST")
		router.Handle("/auth/magic-code/verify", protectOrigin(http.HandlerFunc(a.handleMagicCodeVerify))).Methods("POST")
		router.HandleFunc("/auth/magic-code/verify", a.handleMagicLinkRedirect).Methods("GET")
	}

	//
	// If we are running the application locally,
	// we provide handlers that auto-autenticate to
	// avoid having to authenticate with GitHub every time.
	//
	if a.isDev {
		log.Info("Registering development authentication routes")
		router.HandleFunc("/auth/{provider}/callback", a.handleAuthCallback).Methods("GET")
		router.HandleFunc("/auth/{provider}", a.handleDevelopmentAuth).Methods("GET")
		return
	}

	router.HandleFunc("/auth/{provider}/callback", a.handleAuthCallback).Methods("GET")
	router.HandleFunc("/auth/{provider}", a.handleAuth).Methods("GET")
}

func rejectReservedSSOProvider(w http.ResponseWriter, r *http.Request) bool {
	if mux.Vars(r)["provider"] == "sso" {
		http.NotFound(w, r)
		return true
	}
	return false
}

func (a *Handler) handleAuth(w http.ResponseWriter, r *http.Request) {
	if rejectReservedSSOProvider(w, r) || rejectBitbucketSignIn(w, r) {
		return
	}
	if !isConnectIntent(r) {
		gothUser, err := gothic.CompleteUserAuth(w, r)
		if err == nil {
			a.finishProviderAuth(w, r, gothUser)
			return
		}
	}

	authState, err := a.authStateForRequest(w, r)
	if err != nil {
		return
	}
	if authState != "" {
		r2 := new(http.Request)
		*r2 = *r
		r2.URL = new(url.URL)
		*r2.URL = *r.URL
		q := r2.URL.Query()
		q.Set("state", authState)
		r2.URL.RawQuery = q.Encode()
		r = r2
	}

	a.beginProviderAuth(w, r)
}

func (a *Handler) beginProviderAuth(w http.ResponseWriter, r *http.Request) {
	if mux.Vars(r)["provider"] == models.ProviderGitHub {
		if err := requireGitHubOAuth(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if !requestsAccountPicker(r) {
		gothic.BeginAuthHandler(w, r)
		return
	}

	authURL, err := gothic.GetAuthURL(w, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	http.Redirect(w, r, withAccountPicker(authURL), http.StatusTemporaryRedirect) // #nosec G710 -- authURL comes from the configured Goth provider.
}

// Startup registers GitHub only from GITHUB_CLIENT_ID and
// GITHUB_CLIENT_SECRET. The GitHub App stored on a self-hosted
// installation has no login client, so it cannot start this flow.
func requireGitHubOAuth() error {
	if _, err := goth.GetProvider(models.ProviderGitHub); err != nil {
		return errGitHubSignInNotConfigured
	}
	return nil
}

// GitHub and Bitbucket otherwise authorize the active browser account, so a
// user with several signed-in accounts cannot choose which one to connect.
func requestsAccountPicker(r *http.Request) bool {
	provider := mux.Vars(r)["provider"]
	if provider != models.ProviderGitHub && provider != models.ProviderBitbucket {
		return false
	}
	return isConnectIntent(r)
}

func withAccountPicker(authURL string) string {
	parsed, err := url.Parse(authURL)
	if err != nil {
		return authURL
	}

	query := parsed.Query()
	query.Set("prompt", "select_account")
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func useRealProviderAuthInDevelopment(r *http.Request) bool {
	if !isConnectIntent(r) {
		return false
	}
	provider := mux.Vars(r)["provider"]
	return provider == models.ProviderGitHub || provider == models.ProviderBitbucket
}

func (a *Handler) handleDevelopmentAuth(w http.ResponseWriter, r *http.Request) {
	if rejectReservedSSOProvider(w, r) {
		return
	}
	if useRealProviderAuthInDevelopment(r) {
		a.handleAuth(w, r)
		return
	}

	a.handleDevAuth(w, r)
}

func (a *Handler) handleDevAuth(w http.ResponseWriter, r *http.Request) {
	if !a.isDev {
		http.Error(w, "Not available in production", http.StatusForbidden)
		return
	}

	vars := mux.Vars(r)
	provider := vars["provider"]
	providerUserID := "dev-user-123"
	if provider == models.ProviderGitHub {
		providerUserID = "123456789"
	}
	mockUser := goth.User{
		UserID:      providerUserID,
		Email:       "dev@superplane.local",
		Name:        "Dev User",
		NickName:    "devuser",
		Provider:    provider,
		AvatarURL:   "https://github.com/github.png",
		AccessToken: "dev-token-" + provider,
	}

	if isConnectIntent(r) {
		a.finishAccountConnection(w, r, mockUser)
		return
	}

	if isLinkIntent(r) {
		state, err := a.parseLinkState(linkStateFromRequest(r))
		if err != nil {
			account, sessionErr := a.sessionAccountFromCookie(r)
			if sessionErr != nil {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			signed, signErr := a.signLinkState(account.ID.String(), provider, getRedirectURL(r))
			if signErr != nil {
				http.Error(w, "Internal server error", http.StatusInternalServerError)
				return
			}
			state, err = a.parseLinkState(signed)
			if err != nil {
				http.Error(w, "Internal server error", http.StatusInternalServerError)
				return
			}
		}
		a.completeProviderLink(w, r, mockUser, state)
		return
	}

	a.completeProviderAuth(w, r, mockUser)
}

func rejectBitbucketSignIn(w http.ResponseWriter, r *http.Request) bool {
	if mux.Vars(r)["provider"] != models.ProviderBitbucket || isConnectIntent(r) {
		return false
	}
	http.Error(w, "Bitbucket does not support sign-in", http.StatusBadRequest)
	return true
}

func (a *Handler) finishProviderAuth(w http.ResponseWriter, r *http.Request, gothUser goth.User) {
	if isConnectIntent(r) {
		a.finishAccountConnection(w, r, gothUser)
		return
	}

	if !isLinkIntent(r) {
		a.completeProviderAuth(w, r, gothUser)
		return
	}

	account, err := a.sessionAccountFromCookie(r)
	if err != nil {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	signed, err := a.signLinkState(account.ID.String(), mux.Vars(r)["provider"], getRedirectURL(r))
	if err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	state, err := a.parseLinkState(signed)
	if err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	a.completeProviderLink(w, r, gothUser, state)
}

func (a *Handler) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	if rejectReservedSSOProvider(w, r) {
		return
	}
	logging.AddRequestLogFields(r.Context(), log.Fields{
		"action":  "login",
		"object":  "account",
		"outcome": "failure",
	})
	gothUser, err := gothic.CompleteUserAuth(w, r)
	if err != nil {
		log.WithError(err).Warn("provider authentication failed")
		if a.isDev {
			http.Error(w, "Authentication failed: "+err.Error(), http.StatusUnauthorized)
			return
		}
		http.Error(w, "Authentication failed", http.StatusUnauthorized)
		return
	}

	a.completeProviderAuth(w, r, gothUser)
}

func (a *Handler) completeProviderAuth(w http.ResponseWriter, r *http.Request, gothUser goth.User) {
	rawState := linkStateFromRequest(r)
	if strings.HasPrefix(rawState, authConnectStatePrefix) {
		state, err := a.parseConnectState(rawState)
		if err != nil {
			http.Error(w, "Failed to link account", http.StatusBadRequest)
			return
		}
		a.completeAccountConnection(w, r, gothUser, state)
		return
	}

	if strings.HasPrefix(rawState, authLinkStatePrefix) {
		state, err := a.parseLinkState(rawState)
		if err != nil {
			http.Error(w, "Could not connect the login method.", http.StatusBadRequest)
			return
		}
		a.completeProviderLink(w, r, gothUser, state)
		return
	}

	logging.AddRequestLogFields(r.Context(), log.Fields{
		"action":  "login",
		"object":  "account",
		"outcome": "failure",
	})
	if strings.EqualFold(gothUser.Provider, models.ProviderBitbucket) {
		http.Error(w, "Bitbucket does not support sign-in", http.StatusBadRequest)
		return
	}

	account, wasCreated, err := a.findOrCreateAccountForProvider(r.Context(), gothUser, a.canCreateAccountFromRequest(r, gothUser.Email))
	if err != nil {
		a.handleProviderAuthError(w, r, gothUser, err)
		return
	}

	err = updateAccountProviders(account, gothUser)
	if err != nil {
		log.Errorf("Error updating account providers for %s: %v", gothUser.Email, err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	if err := saveConnectedProviderIdentity(database.DB(r.Context()), account, gothUser); err != nil {
		log.Errorf("Error saving connected identity for %s: %v", gothUser.Email, err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	if !wasCreated && strings.EqualFold(gothUser.Provider, models.ProviderGitHub) {
		name, err := githubAccountName(gothUser)
		if err != nil {
			a.handleProviderAuthError(w, r, gothUser, err)
			return
		}
		err = database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
			return account.FillMissingNames(tx, name)
		})
		if err != nil {
			a.handleProviderAuthError(w, r, gothUser, err)
			return
		}
	}

	a.handleSuccessfulAuth(w, r, account, wasCreated)
}

func (a *Handler) handleProviderAuthError(w http.ResponseWriter, r *http.Request, gothUser goth.User, err error) {
	if errors.Is(err, models.ErrAccountBlocked) {
		redirectAccountBlocked(w, r)
		return
	}

	if errors.Is(err, errSignupDisabled) {
		http.Redirect(w, r, getSignupDisabledRedirectURL(r), http.StatusSeeOther)
		return
	}

	if errorStatusForAccountError(err) == http.StatusForbidden {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}

	log.Errorf("Error finding/creating account for %s: %v", gothUser.Email, err)
	http.Error(w, "Internal server error", http.StatusInternalServerError)
}

func (a *Handler) handleSuccessfulAuth(w http.ResponseWriter, r *http.Request, account *models.Account, wasCreated bool) {
	action := "login"
	if wasCreated {
		action = "signup"
	}
	logging.AddRequestLogFields(r.Context(), log.Fields{
		"action":               action,
		"outcome":              "failure",
		"attempted_account_id": account.ID.String(),
		"object_id":            account.ID.String(),
	})
	if account.IsBlocked() {
		redirectAccountBlocked(w, r)
		return
	}

	if err := IssueAccountSession(w, r, a.jwtSigner, account); err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	redirectURL := a.getPostAuthRedirectURL(r, wasCreated)
	http.Redirect(w, r, redirectURL, http.StatusTemporaryRedirect) // #nosec G710 -- getPostAuthRedirectURL returns a validated internal path.
}

func (a *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	logging.AddRequestLogFields(r.Context(), log.Fields{
		"action": "logout",
		"object": "account",
	})
	if cookie, err := r.Cookie("account_token"); err == nil {
		if claims, err := a.jwtSigner.ValidateAndGetClaims(cookie.Value); err == nil {
			if accountID, ok := claims["sub"].(string); ok {
				logging.AddRequestLogFields(r.Context(), log.Fields{
					"account_id": accountID,
					"object_id":  accountID,
				})
			}
		}
	}
	var endSessionURL string
	if a.sso != nil {
		if session, err := AccountSessionFromRequest(r, a.jwtSigner); err == nil {
			if _, err := accountForBrowserSession(r, session); err == nil {
				if target, ok := a.sso.EndSession(r.Context(), session.AccountID, session.SSO); ok {
					endSessionURL = target
				}
			}
		}
	}
	gothic.Logout(w, r)

	ClearAccountCookie(w, r)
	supportsession.ClearCookie(w, r)

	if endSessionURL != "" {
		http.Redirect(w, r, endSessionURL, http.StatusSeeOther) // #nosec G710 -- the URL comes from the identity provider discovery document.
		return
	}
	http.Redirect(w, r, getPostLogoutRedirectURL(r), http.StatusSeeOther) // #nosec G710 -- getPostLogoutRedirectURL returns a validated internal path.
}

func getPostLogoutRedirectURL(r *http.Request) string {
	redirectURL := getRedirectURL(r)
	if redirectURL == "/" {
		return "/login"
	}

	return "/login?redirect=" + url.QueryEscape(redirectURL)
}

func (a *Handler) handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	providers := goth.GetProviders()
	providerNames := make([]string, 0, len(providers))
	for name := range providers {
		providerNames = append(providerNames, name)
	}
	sort.Strings(providerNames)

	ssoEnabled := false
	if a.sso != nil {
		enabled, err := a.sso.ActiveConnectionExists(r.Context())
		if err == nil {
			ssoEnabled = enabled
		}
	}
	response := struct {
		Providers                   []string `json:"providers"`
		PasswordLoginEnabled        bool     `json:"passwordLoginEnabled"`
		SignupEnabled               bool     `json:"signupEnabled"`
		SignupsBlockedByEnvironment bool     `json:"signupsBlockedByEnvironment"`
		MagicCodeEnabled            bool     `json:"magicCodeEnabled"`
		SSOEnabled                  bool     `json:"ssoEnabled"`
	}{
		Providers:                   providerNames,
		PasswordLoginEnabled:        a.passwordLoginEnabled,
		SignupEnabled:               a.SignupsEnabled(),
		SignupsBlockedByEnvironment: a.SignupsBlockedByEnvironment(),
		MagicCodeEnabled:            a.magicCodeEnabled,
		SSOEnabled:                  ssoEnabled,
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		log.Errorf("Error encoding auth config: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

func (a *Handler) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	logging.AddRequestLogFields(r.Context(), log.Fields{
		"action":  "login",
		"object":  "account",
		"outcome": "failure",
	})
	if !a.passwordLoginEnabled {
		http.Error(w, "Password login is not enabled", http.StatusForbidden)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}

	email := utils.NormalizeEmail(r.FormValue("email"))
	password := r.FormValue("password")

	if email == "" || password == "" {
		http.Error(w, "Email and password are required", http.StatusBadRequest)
		return
	}

	const unavailable = "Password login is temporarily unavailable. Try again later."
	db := database.DB(r.Context())
	attempt, retryAfter, err := models.ReservePasswordLoginAttempt(db, passwordLoginAttemptID(email))
	if err != nil {
		log.Errorf("Failed to reserve password login attempt: %v", err)
		http.Error(w, unavailable, http.StatusServiceUnavailable)
		return
	}
	if err := models.DeleteExpiredPasswordLoginAttempts(db); err != nil {
		log.Warnf("Failed to delete expired password login attempts: %v", err)
	}
	if attempt == nil {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		http.Error(w, "Too many login attempts. Try again later.", http.StatusTooManyRequests)
		return
	}

	account, verifyErr := verifyPasswordLogin(db, email, password)
	if account == nil && verifyErr == nil {
		http.Error(w, "Invalid email or password", http.StatusUnauthorized)
		return
	}
	if err := attempt.Release(db); err != nil {
		log.Warnf("Failed to release password login attempt: %v", err)
	}
	if verifyErr != nil {
		log.Errorf("Failed to verify password login: %v", verifyErr)
		http.Error(w, unavailable, http.StatusServiceUnavailable)
		return
	}

	if account.IsBlocked() {
		http.Error(w, models.AccountBlockedMessage, http.StatusForbidden)
		return
	}

	if err := IssueAccountSession(w, r, a.jwtSigner, account); err != nil {
		log.Errorf("Failed to generate token for password login: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	// Redirect
	redirectURL := getRedirectURL(r)
	// Use StatusSeeOther (303) instead of StatusTemporaryRedirect (307) for POST requests
	// This ensures the browser uses GET for the redirect, not POST
	http.Redirect(w, r, redirectURL, http.StatusSeeOther) // #nosec G710 -- getRedirectURL returns a validated internal path.
}

func passwordLoginAttemptID(email string) string {
	return crypto.HashToken("password-login\x00" + email)
}

// Invalid credentials return no account and no error so all such attempts count.
func verifyPasswordLogin(db *gorm.DB, email, password string) (*models.Account, error) {
	account, err := models.FindAccountByEmail(db, email)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	logging.AddRequestLogFields(db.Statement.Context, log.Fields{
		"attempted_account_id": account.ID.String(),
		"object_id":            account.ID.String(),
	})

	passwordAuth, err := models.FindAccountPasswordAuthByAccountIDInTransaction(db, account.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !crypto.VerifyPassword(passwordAuth.PasswordHash, password) {
		return nil, nil
	}
	return account, nil
}

func (a *Handler) handlePasswordSignup(w http.ResponseWriter, r *http.Request) {
	logging.AddRequestLogFields(r.Context(), log.Fields{
		"action":  "signup",
		"object":  "account",
		"outcome": "failure",
	})
	if !a.passwordLoginEnabled {
		http.Error(w, "Password login is not enabled", http.StatusForbidden)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}

	name := r.FormValue("name")
	email := r.FormValue("email")
	password := r.FormValue("password")
	inviteToken := r.FormValue("invite_token")

	if name == "" || email == "" || password == "" {
		http.Error(w, "Name, email, and password are required", http.StatusBadRequest)
		return
	}

	invitedSignup := allowSignupFromInvite(r, email)
	if inviteToken != "" && !invitedSignup {
		http.Error(w, "The invitation is invalid or belongs to another email address.", http.StatusForbidden)
		return
	}
	if !invitedSignup && !a.SignupsEnabled() {
		http.Error(w, SignupDisabledError, http.StatusForbidden)
		return
	}

	if _, err := models.FindAccountByEmail(database.DB(r.Context()), email); err == nil {
		http.Error(w, "Account already exists", http.StatusConflict)
		return
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	if invitedSignup {
		withoutSMTP, err := invitationSignupWithoutSMTP(r.Context())
		if err != nil {
			log.Errorf("Failed to load email settings for invitation signup: %v", err)
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
		// Copied invitations authorize new accounts only when self-hosted email is unconfigured.
		if !withoutSMTP && !a.confirmInvitationEmailProof(w, r, utils.NormalizeEmail(email)) {
			return
		}
	}

	tx := database.Conn().Begin()
	if tx.Error != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	account, err := models.CreateAccountInTransaction(tx, name, email)
	if err != nil {
		tx.Rollback()
		http.Error(w, "Failed to create account", http.StatusInternalServerError)
		return
	}

	passwordHash, err := crypto.HashPassword(password)
	if err != nil {
		tx.Rollback()
		http.Error(w, "Failed to create account", http.StatusInternalServerError)
		return
	}

	_, err = models.CreateAccountPasswordAuthInTransaction(tx, account.ID, passwordHash)
	if err != nil {
		tx.Rollback()
		http.Error(w, "Failed to create account", http.StatusInternalServerError)
		return
	}

	if err := tx.Commit().Error; err != nil {
		http.Error(w, "Failed to create account", http.StatusInternalServerError)
		return
	}

	if err := IssueAccountSession(w, r, a.jwtSigner, account); err != nil {
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	redirectURL := a.getPostAuthRedirectURL(r, true)
	http.Redirect(w, r, redirectURL, http.StatusSeeOther) // #nosec G710 -- getPostAuthRedirectURL returns a validated internal path.
}

func (a *Handler) handleMagicCodeRequest(w http.ResponseWriter, r *http.Request) {
	if !a.magicCodeEnabled {
		http.Error(w, "Magic code login is not enabled", http.StatusForbidden)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}

	email := strings.TrimSpace(r.FormValue("email"))
	if email == "" {
		http.Error(w, "Email is required", http.StatusBadRequest)
		return
	}

	email = utils.NormalizeEmail(email)

	successResponse := func() {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"message": "If an account exists with this email address, SuperPlane sent a verification code.",
		})
	}

	account, err := models.FindAccountByEmail(database.DB(r.Context()), email)
	if err == nil && account.IsBlocked() {
		successResponse()
		return
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		log.Errorf("Failed to look up account before issuing magic code for %s: %v", email, err)
		successResponse()
		return
	}

	if err := a.checkSignupPolicy(email, r); err != nil {
		if errors.Is(err, models.ErrAccountBlocked) {
			successResponse()
			return
		}
		if errors.Is(err, errSignupDisabled) {
			writeAuthErrorJSON(w, authErrorSignupDisabled)
			return
		}
		successResponse()
		return
	}

	count, err := models.CountRecentMagicCodes(email, time.Now().Add(-magicCodeRateWindow))
	if err != nil {
		log.Errorf("Failed to count recent magic codes for %s: %v", email, err)
		successResponse()
		return
	}

	if count >= magicCodeRateLimit {
		log.Warnf("Magic code rate limit reached for %s", email)
		successResponse()
		return
	}

	code, err := generateMagicCode()
	if err != nil {
		log.Errorf("Failed to generate magic code: %v", err)
		successResponse()
		return
	}

	codeHash := crypto.HashToken(code)
	expiresAt := time.Now().Add(magicCodeTTL)

	_, err = models.CreateAccountMagicCode(email, codeHash, expiresAt)
	if err != nil {
		log.Errorf("Failed to store magic code for %s: %v", email, err)
		successResponse()
		return
	}

	magicLinkToken, err := a.generateMagicLinkToken(email, code)
	if err != nil {
		log.Errorf("Failed to generate magic link token for %s: %v", email, err)
		successResponse()
		return
	}

	redirectURL := strings.TrimSpace(r.FormValue("redirect"))
	msg := messages.NewMagicCodeRequestedMessage(email, code, magicLinkToken, redirectURL, isSignupIntentFromRequest(r))
	if err := msg.Publish(); err != nil {
		log.Errorf("Failed to publish magic code email request for %s: %v", email, err)
	}

	successResponse()
}

func (a *Handler) handleMagicCodeVerify(w http.ResponseWriter, r *http.Request) {
	logging.AddRequestLogFields(r.Context(), log.Fields{
		"action":  "login",
		"object":  "account",
		"outcome": "failure",
	})
	if !a.magicCodeEnabled {
		http.Error(w, "Magic code login is not enabled", http.StatusForbidden)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}

	email, code, err := a.parseMagicCodeInput(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// 1. Validate the code exists without consuming it. This ensures that
	//    invalid-code requests always return 401 regardless of account
	//    existence, preventing email enumeration via differing status codes.
	magicCode, err := a.findValidCode(email, code)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			http.Error(w, "Invalid or expired code", http.StatusUnauthorized)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// 2. Check signup policy without creating any records. Only reachable
	//    with a valid code, so a 403 does not leak account existence.
	if err := a.checkSignupPolicy(email, r); err != nil {
		if errors.Is(err, errSignupDisabled) {
			writeAuthErrorJSON(w, authErrorSignupDisabled)
			return
		}
		http.Error(w, err.Error(), errorStatusForAccountError(err))
		return
	}

	// 3. Atomically consume the code.
	if err := a.consumeCode(magicCode, email); err != nil {
		http.Error(w, err.Error(), errorStatusForCodeError(err))
		return
	}

	// 4. Find or create the account (policy already verified above).
	account, wasCreated, err := a.findOrCreateAccountForMagicCode(email, r)
	if err != nil {
		http.Error(w, err.Error(), errorStatusForAccountError(err))
		return
	}

	a.issueSessionAndRedirect(w, r, account, wasCreated)
}

func (a *Handler) parseMagicCodeInput(r *http.Request) (string, string, error) {
	var email, code string

	if magicLinkToken := strings.TrimSpace(r.FormValue("token")); magicLinkToken != "" {
		var parseErr error
		email, code, parseErr = a.parseMagicLinkToken(magicLinkToken)
		if parseErr != nil {
			log.Warnf("Invalid magic link token: %v", parseErr)
			return "", "", fmt.Errorf("Invalid or expired link")
		}
	} else {
		email = strings.TrimSpace(r.FormValue("email"))
		code = strings.TrimSpace(r.FormValue("code"))
	}

	email = utils.NormalizeEmail(email)
	code = stripNonDigits(code)

	if email == "" || code == "" {
		return "", "", fmt.Errorf("Email and code are required")
	}

	return email, code, nil
}

var errCodeUsed = fmt.Errorf("Invalid or expired code")
var errDBError = fmt.Errorf("Internal server error")

// findValidCode looks up a valid, unconsumed magic code without marking it
// as used. On failure it increments the per-code attempt counter.
func (a *Handler) findValidCode(email, code string) (*models.AccountMagicCode, error) {
	codeHash := crypto.HashToken(code)

	magicCode, err := models.FindValidAccountMagicCode(email, codeHash, magicCodeMaxVerifyAttempts)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			log.Errorf("Database error during magic code lookup for %s: %v", email, err)
			return nil, errDBError
		}

		log.Warnf("Invalid magic code attempt for %s", email)
		_, incrErr := models.IncrementAndMaybeInvalidateCodes(email, magicCodeMaxVerifyAttempts)
		if incrErr != nil {
			log.Errorf("Failed to process verify attempt for %s: %v", email, incrErr)
		}

		return nil, gorm.ErrRecordNotFound
	}

	return magicCode, nil
}

// consumeCode atomically marks a previously-found code as used.
func (a *Handler) consumeCode(magicCode *models.AccountMagicCode, email string) error {
	marked, err := magicCode.MarkUsed()
	if err != nil {
		log.Errorf("Failed to mark magic code as used for %s: %v", email, err)
		return errDBError
	}
	if !marked {
		log.Warnf("Magic code already used (concurrent request) for %s", email)
		return errCodeUsed
	}

	return nil
}

func errorStatusForCodeError(err error) int {
	if err == errDBError {
		return http.StatusInternalServerError
	}
	return http.StatusUnauthorized
}

var errSignupDisabled = fmt.Errorf(SignupDisabledError)
var errAccountError = fmt.Errorf("Internal server error")

// checkSignupPolicy verifies account access and whether a new-user signup
// would be allowed without creating records or consuming a magic code.
func (a *Handler) checkSignupPolicy(email string, r *http.Request) error {
	account, err := models.FindAccountByEmail(database.DB(r.Context()), email)
	if err == nil {
		logging.AddRequestLogFields(r.Context(), log.Fields{
			"attempted_account_id": account.ID.String(),
			"object_id":            account.ID.String(),
		})
		if account.IsBlocked() {
			return models.ErrAccountBlocked
		}
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		log.Errorf("Error finding account for %s: %v", email, err)
		return errAccountError
	}

	if allowSignupFromInvite(r, email) {
		return nil
	}

	if !a.SignupsEnabled() {
		return errSignupDisabled
	}

	return nil
}

// findOrCreateAccountForMagicCode returns the existing account or creates a
// new one. Signup policy must already be verified by checkSignupPolicy.
func (a *Handler) findOrCreateAccountForMagicCode(email string, r *http.Request) (*models.Account, bool, error) {
	db := database.DB(r.Context())
	account, err := models.FindAccountByEmail(db, email)
	if err == nil {
		return account, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		log.Errorf("Error finding account for %s: %v", email, err)
		return nil, false, errAccountError
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = strings.Split(email, "@")[0]
	}

	account, err = models.CreateAccount(name, email)
	if err != nil {
		account, err = models.FindAccountByEmail(db, email)
		if err != nil {
			log.Errorf("Failed to create or find account for %s: %v", email, err)
			return nil, false, errAccountError
		}
		return account, false, nil
	}

	return account, true, nil
}

func errorStatusForAccountError(err error) int {
	switch err {
	case errSignupDisabled, models.ErrAccountBlocked:
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}

func (a *Handler) issueSessionAndRedirect(w http.ResponseWriter, r *http.Request, account *models.Account, wasCreated bool) {
	action := "login"
	if wasCreated {
		action = "signup"
	}
	logging.AddRequestLogFields(r.Context(), log.Fields{
		"action":               action,
		"outcome":              "failure",
		"attempted_account_id": account.ID.String(),
		"object_id":            account.ID.String(),
	})
	if account.IsBlocked() {
		if strings.Contains(r.Header.Get("Accept"), jsonContentType) {
			http.Error(w, models.AccountBlockedMessage, http.StatusForbidden)
			return
		}
		redirectAccountBlocked(w, r)
		return
	}

	if err := IssueAccountSession(w, r, a.jwtSigner, account); err != nil {
		log.Errorf("Failed to generate token for magic code login: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	redirectURL := a.getPostAuthRedirectURL(r, wasCreated)
	writePostAuthRedirect(w, r, redirectURL)
}

func redirectAccountBlocked(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/login?auth_error=account_blocked", http.StatusSeeOther)
}

func writePostAuthRedirect(w http.ResponseWriter, r *http.Request, redirectURL string) {
	if strings.Contains(r.Header.Get("Accept"), jsonContentType) {
		w.Header().Set("Content-Type", jsonContentType)
		if err := json.NewEncoder(w).Encode(map[string]string{"redirectUrl": redirectURL}); err != nil {
			log.Errorf("Error encoding auth redirect response: %v", err)
			http.Error(w, "Internal server error", http.StatusInternalServerError)
		}

		return
	}

	http.Redirect(w, r, redirectURL, http.StatusSeeOther) // #nosec G710 -- getPostAuthRedirectURL returns a validated internal path.
}

func (a *Handler) getPostAuthRedirectURL(r *http.Request, wasCreated bool) string {
	redirectURL := getRedirectURL(r)
	if !wasCreated {
		if isSignupIntentFromRequest(r) {
			return addAuthSignupResult(redirectURL, "existing")
		}

		return redirectURL
	}

	if !a.magicCodeEnabled || isCLIAuthorizationRedirect(redirectURL) {
		return addAuthSignupResult(redirectURL, "created")
	}

	if redirectURL == "/" {
		return addAuthSignupResult("/welcome", "created")
	}

	welcomeURL := fmt.Sprintf("/welcome?redirect=%s", url.QueryEscape(redirectURL))
	return addAuthSignupResult(welcomeURL, "created")
}

func isCLIAuthorizationRedirect(redirect string) bool {
	path, err := url.Parse(redirect)
	if err != nil {
		return false
	}
	id, ok := strings.CutPrefix(path.Path, cliauth.AuthorizePath)
	if !ok {
		return false
	}
	_, err = uuid.Parse(id)
	return err == nil
}

func addAuthSignupResult(redirectURL string, result string) string {
	parsedURL, err := url.Parse(redirectURL)
	if err != nil {
		return redirectURL
	}

	params := parsedURL.Query()
	params.Set(authSignupResultParam, result)
	parsedURL.RawQuery = params.Encode()
	return parsedURL.String()
}

func getSignupDisabledRedirectURL(r *http.Request) string {
	params := url.Values{}
	params.Set(authErrorParam, authErrorSignupDisabled)

	provider := mux.Vars(r)["provider"]
	if provider != "" {
		params.Set(authProviderParam, provider)
	}

	redirectURL := getRedirectURL(r)
	if redirectURL != "/" {
		params.Set("redirect", redirectURL)
	}

	return fmt.Sprintf("/login?%s", params.Encode())
}

func generateMagicCode() (string, error) {
	max := new(big.Int).Exp(big.NewInt(10), big.NewInt(magicCodeLength), nil)
	n, err := rand.Int(rand.Reader, max)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("%0*d", magicCodeLength, n), nil
}

func (a *Handler) handleMagicLinkRedirect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	token := r.URL.Query().Get("token")
	if token == "" {
		http.Error(w, "Missing token", http.StatusBadRequest)
		return
	}

	destination := url.URL{Path: "/login"}
	query := url.Values{}
	if isSignupIntentFromRequest(r) {
		destination.Path = "/signup"
		query.Set("signup", "true")
	}

	if redirect := r.URL.Query().Get("redirect"); redirect != "" {
		query.Set("redirect", redirect)
	}
	destination.RawQuery = query.Encode()
	fragment := url.Values{"magic_link_token": {token}}

	http.Redirect(w, r, destination.String()+"#"+fragment.Encode(), http.StatusTemporaryRedirect)
}

func stripNonDigits(s string) string {
	var result strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			result.WriteRune(r)
		}
	}
	return result.String()
}

func (a *Handler) generateMagicLinkToken(email, code string) (string, error) {
	now := time.Now()
	token := jwtLib.NewWithClaims(jwtLib.SigningMethodHS256, jwtLib.MapClaims{
		"email": email,
		"code":  code,
		"iat":   now.Unix(),
		"exp":   now.Add(magicCodeTTL).Unix(),
		"type":  "magic_link",
	})

	return token.SignedString([]byte(a.jwtSigner.Secret))
}

func (a *Handler) parseMagicLinkToken(tokenString string) (email string, code string, err error) {
	claims, err := a.jwtSigner.ValidateAndGetClaims(tokenString)
	if err != nil {
		return "", "", err
	}

	tokenType, _ := claims["type"].(string)
	if tokenType != "magic_link" {
		return "", "", fmt.Errorf("invalid token type")
	}

	email, _ = claims["email"].(string)
	code, _ = claims["code"].(string)
	if email == "" || code == "" {
		return "", "", fmt.Errorf("missing claims")
	}

	return email, code, nil
}

func (a *Handler) FindOrCreateAccountForProvider(gothUser goth.User) (*models.Account, error) {
	account, _, err := a.findOrCreateAccountForProvider(context.Background(), gothUser, a.SignupsEnabled())
	return account, err
}

func (a *Handler) findOrCreateAccountForProvider(ctx context.Context, gothUser goth.User, allowSignup bool) (*models.Account, bool, error) {
	account, err := models.FindAccountByProvider(database.Conn(), gothUser.Provider, gothUser.UserID)

	if err == nil {
		logging.AddRequestLogFields(ctx, log.Fields{
			"attempted_account_id": account.ID.String(),
			"object_id":            account.ID.String(),
		})
		if account.IsBlocked() {
			return nil, false, models.ErrAccountBlocked
		}

		if account.Email != utils.NormalizeEmail(gothUser.Email) {
			log.Infof("Updating email for account %s from %s to %s", account.ID, account.Email, gothUser.Email)
			err = account.UpdateEmailForProvider(gothUser.Email, gothUser.Provider, gothUser.UserID)
			if err != nil {
				log.Errorf("Failed to update account email: %v", err)
				return nil, false, fmt.Errorf("failed to update account email: %w", err)
			}
		}
		return account, false, nil
	}

	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}

	account, err = models.FindAccountByEmail(database.DB(ctx), gothUser.Email)
	if err == nil {
		logging.AddRequestLogFields(ctx, log.Fields{
			"attempted_account_id": account.ID.String(),
			"object_id":            account.ID.String(),
		})
		if account.IsBlocked() {
			return nil, false, models.ErrAccountBlocked
		}
		return account, false, nil
	}

	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}

	if !allowSignup {
		log.Warnf("Signup blocked for email: %s", gothUser.Email)
		return nil, false, errSignupDisabled
	}

	name := gothUser.Name
	if strings.EqualFold(gothUser.Provider, models.ProviderGitHub) {
		name, err = githubAccountName(gothUser)
		if err != nil {
			return nil, false, err
		}
	}
	account, err = models.CreateAccount(name, gothUser.Email)
	if err != nil {
		return nil, false, err
	}

	return account, true, nil
}

func githubAccountName(user goth.User) (string, error) {
	for _, candidate := range []string{user.Name, user.NickName} {
		name := strings.TrimSpace(candidate)
		if name != "" && utf8.RuneCountInString(name) <= models.MaxAccountNameLength {
			return name, nil
		}
	}
	return "", errors.New("GitHub returned no usable account name")
}

func (a *Handler) canCreateAccountFromRequest(r *http.Request, email string) bool {
	if allowSignupFromInvite(r, email) {
		return true
	}

	return a.SignupsEnabled()
}

func (a *Handler) SignupsEnabled() bool {
	if a.blockSignup {
		return false
	}

	metadata, err := models.GetInstallationMetadata(database.Conn())
	return signupsEnabledFromMetadata(metadata, err)
}

func signupsEnabledFromMetadata(metadata *models.InstallationMetadata, err error) bool {
	if err != nil {
		log.Errorf("Error loading installation metadata for signup policy: %v", err)
		return true
	}

	return metadata.SignupsEnabled
}

func (a *Handler) SignupsBlockedByEnvironment() bool {
	return a.blockSignup
}

func writeAuthErrorJSON(w http.ResponseWriter, authError string) {
	writeAuthStatusJSON(w, http.StatusForbidden, authError)
}

func writeAuthStatusJSON(w http.ResponseWriter, status int, authError string) {
	w.Header().Set("Content-Type", jsonContentType)
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]string{"error": authError}); err != nil {
		log.Errorf("Error encoding authentication error response: %v", err)
	}
}

func invitationSignupWithoutSMTP(ctx context.Context) (bool, error) {
	if os.Getenv("OWNER_SETUP_ENABLED") != "yes" {
		return false, nil
	}
	_, err := models.FindEmailSettingsInTransaction(database.DB(ctx), models.EmailProviderSMTP)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, nil
	}
	return false, err
}

func (a *Handler) confirmInvitationEmailProof(w http.ResponseWriter, r *http.Request, email string) bool {
	code := stripNonDigits(r.FormValue("email_code"))
	if code == "" {
		if err := a.issueInvitationEmailProof(r, email); err != nil {
			log.Errorf("Failed to send invitation email proof for %s: %v", email, err)
			http.Error(w, "Could not send the verification code. Try again.", http.StatusInternalServerError)
			return false
		}
		writeAuthStatusJSON(w, http.StatusUnauthorized, authErrorEmailVerificationRequired)
		return false
	}

	magicCode, err := a.findValidCode(email, code)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			http.Error(w, "Invalid or expired code", http.StatusUnauthorized)
			return false
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return false
	}
	if err := a.consumeCode(magicCode, email); err != nil {
		http.Error(w, err.Error(), errorStatusForCodeError(err))
		return false
	}
	return true
}

func (a *Handler) issueInvitationEmailProof(r *http.Request, email string) error {
	count, err := models.CountRecentMagicCodes(email, time.Now().Add(-magicCodeRateWindow))
	if err != nil {
		return err
	}
	if count >= magicCodeRateLimit {
		return nil
	}

	code, err := generateMagicCode()
	if err != nil {
		return err
	}
	if _, err := models.CreateAccountMagicCode(email, crypto.HashToken(code), time.Now().Add(magicCodeTTL)); err != nil {
		return err
	}
	magicLinkToken, err := a.generateMagicLinkToken(email, code)
	if err != nil {
		return err
	}

	return messages.NewMagicCodeRequestedMessage(email, code, magicLinkToken, inviteRedirectPath(r), true).Publish()
}

func inviteRedirectPath(r *http.Request) string {
	formRedirect := strings.TrimSpace(r.FormValue("redirect"))
	if isValidRedirectURL(formRedirect) {
		return formRedirect
	}

	return getRedirectURL(r)
}

func allowSignupFromInvite(r *http.Request, email string) bool {
	token := invitationTokenFromRequest(r)
	if token == "" {
		return false
	}
	invitation, err := models.FindOrganizationInvitationByToken(database.DB(r.Context()), token)
	if err != nil || invitation.EffectiveState(time.Now()) != models.InvitationStatePending {
		return false
	}
	return utils.NormalizeEmail(invitation.Email) == utils.NormalizeEmail(email)
}

func invitationTokenFromRequest(r *http.Request) string {
	if token := strings.TrimSpace(r.FormValue("invite_token")); token != "" {
		return token
	}
	parsedURL, err := url.Parse(inviteRedirectPath(r))
	if err != nil {
		return ""
	}
	const prefix = "/invitations/"
	if !strings.HasPrefix(parsedURL.Path, prefix) {
		return ""
	}
	token := strings.TrimPrefix(parsedURL.Path, prefix)
	if token == "" || strings.Contains(token, "/") {
		return ""
	}
	return token
}

func isSignupIntentFromRequest(r *http.Request) bool {
	signupValue := strings.ToLower(strings.TrimSpace(r.FormValue("signup")))
	if signupValue == "true" || signupValue == "1" || signupValue == "yes" {
		return true
	}

	return strings.HasPrefix(r.URL.Query().Get("state"), authSignupStatePrefix)
}

func (a *Handler) authStateForRequest(w http.ResponseWriter, r *http.Request) (string, error) {
	if isConnectIntent(r) {
		provider := mux.Vars(r)["provider"]
		if !isConnectableProvider(provider) {
			http.Error(w, "Provider does not support linked accounts", http.StatusBadRequest)
			return "", errors.New("provider does not support linked accounts")
		}

		account, err := a.sessionAccountFromCookie(r)
		if err != nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return "", err
		}

		state, err := a.signConnectState(account.ID.String(), provider, getRedirectURL(r))
		if err != nil {
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return "", err
		}
		return state, nil
	}

	if isLinkIntent(r) {
		account, err := a.sessionAccountFromCookie(r)
		if err != nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return "", err
		}

		provider := mux.Vars(r)["provider"]
		state, err := a.signLinkState(account.ID.String(), provider, getRedirectURL(r))
		if err != nil {
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return "", err
		}
		return state, nil
	}

	return getAuthState(r), nil
}

func getAuthState(r *http.Request) string {
	redirectURL := getRedirectURL(r)
	if isSignupIntentFromRequest(r) {
		return authSignupStatePrefix + url.QueryEscape(redirectURL)
	}

	if redirectURL == "/" {
		return ""
	}

	return redirectURL
}

func updateAccountProviders(account *models.Account, gothUser goth.User) error {
	accountProvider, err := account.FindAccountProviderByID(gothUser.Provider, gothUser.UserID)

	//
	// If we already have an account provider for this provider and provider ID, we just update it.
	//
	if err == nil {
		accountProvider.Username = gothUser.NickName
		accountProvider.Email = utils.NormalizeEmail(gothUser.Email)
		accountProvider.Name = gothUser.Name
		accountProvider.AvatarURL = gothUser.AvatarURL
		return database.Conn().Save(accountProvider).Error
	}

	//
	// Otherwise, we create a new account provider.
	//
	accountProvider = &models.AccountProvider{
		AccountID:  account.ID,
		Provider:   gothUser.Provider,
		ProviderID: gothUser.UserID,
		Username:   gothUser.NickName,
		Email:      utils.NormalizeEmail(gothUser.Email),
		Name:       gothUser.Name,
		AvatarURL:  gothUser.AvatarURL,
	}

	return database.Conn().Create(accountProvider).Error
}

func saveConnectedProviderIdentity(tx *gorm.DB, account *models.Account, gothUser goth.User) error {
	if !strings.EqualFold(gothUser.Provider, models.ProviderGitHub) {
		return nil
	}

	username := strings.TrimSpace(gothUser.NickName)
	if username == "" {
		return errors.New("GitHub returned no username")
	}
	providerID := strings.TrimSpace(gothUser.UserID)
	numericID, err := strconv.ParseInt(providerID, 10, 64)
	if err != nil || numericID <= 0 {
		return errors.New("GitHub returned an invalid numeric user id")
	}

	linked := models.NewAccountLinkedAccount(
		account.ID,
		models.ProviderGitHub,
		providerID,
		username,
		gothUser.Name,
		gothUser.AvatarURL,
	)
	return models.RefreshAccountLinkedAccount(tx, linked)
}

func getRedirectURL(r *http.Request) string {
	redirectParam := r.URL.Query().Get("redirect")

	if redirectParam == "" {
		redirectParam = r.URL.Query().Get("state")
	}

	if redirectParam == "" {
		return "/"
	}

	if strings.HasPrefix(redirectParam, authSignupStatePrefix) {
		redirectParam = strings.TrimPrefix(redirectParam, authSignupStatePrefix)
		if redirectParam == "" {
			return "/"
		}
	}

	if strings.HasPrefix(redirectParam, authLinkStatePrefix) {
		return "/"
	}

	if strings.HasPrefix(redirectParam, authConnectStatePrefix) {
		return "/"
	}

	decodedURL, err := url.QueryUnescape(redirectParam)
	if err == nil && isValidRedirectURL(decodedURL) {
		return decodedURL
	}

	return "/"
}

// Validates that the redirect URL is a valid internal URL.
// It rejects external URLs and URLs with multiple slashes.
func isValidRedirectURL(redirectURL string) bool {
	if redirectURL == "" || redirectURL[0] != '/' || strings.Contains(redirectURL, `\`) {
		return false
	}

	target, err := url.Parse(redirectURL)
	if err != nil || target.IsAbs() || target.Host != "" || target.User != nil {
		return false
	}

	return !strings.HasPrefix(target.Path, "//")
}

func ClearAccountCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- local HTTP development must accept the cookie; forwarded HTTPS is detected.
		Name:     "account_token",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   requestUsesHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// SetAccountCookie writes the account_token cookie with the same flags
// used by every login path. Centralized so callers (login, signup, magic
// code, change-password reissue) cannot drift on cookie attributes.
func SetAccountCookie(w http.ResponseWriter, r *http.Request, token string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{ // #nosec G124 -- local HTTP development must accept the cookie; forwarded HTTPS is detected.
		Name:     "account_token",
		Value:    token,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		Secure:   requestUsesHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func requestUsesHTTPS(r *http.Request) bool {
	return RequestUsesHTTPS(r)
}

// RequestUsesHTTPS reports whether the browser connection is HTTPS.
// A reverse proxy sets X-Forwarded-Proto.
func RequestUsesHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// IsValidRedirectURL reports whether a post-login path stays inside this installation.
func IsValidRedirectURL(redirectURL string) bool {
	return isValidRedirectURL(redirectURL)
}
