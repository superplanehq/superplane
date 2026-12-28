package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/supportsession"
	"github.com/superplanehq/superplane/pkg/telemetry"
	"gorm.io/gorm"
)

type contextKey string

const AccountContextKey contextKey = "account"
const EffectiveAccountContextKey contextKey = "effective_account"
const UserContextKey contextKey = "user"
const SupportSessionContextKey contextKey = "support_session"
const ScopedTokenClaimsContextKey contextKey = "scopedTokenClaims"
const OrganizationNotFoundError string = "organization_not_found_error"
const AccountNotFoundError string = "account_not_found_error"

var errAdmissionDenied = errors.New("account request denied")
var errCredentialOrganizationUnavailable = errors.New("credential organization unavailable")

// SupportSessionInfo is stored in the request context when an admin
// has a read-only support session for another user.
type SupportSessionInfo struct {
	AdminAccountID string
	Active         bool
	UserName       string
}

var ownerSetupEnabled = os.Getenv("OWNER_SETUP_ENABLED") == "yes"

var (
	ownerSetupMu          sync.RWMutex
	ownerSetupNeededCache *bool
)

func OwnerSetupEnabled() bool {
	return ownerSetupEnabled
}

func IsOwnerSetupRequired() bool {
	if !ownerSetupEnabled {
		return false
	}

	ownerSetupMu.RLock()
	if ownerSetupNeededCache != nil {
		val := *ownerSetupNeededCache
		ownerSetupMu.RUnlock()
		return val
	}
	ownerSetupMu.RUnlock()

	var count int64

	err := database.Conn().
		Model(&models.User{}).
		Limit(1).
		Count(&count).
		Error

	needed := err == nil && count == 0

	ownerSetupMu.Lock()
	ownerSetupNeededCache = &needed
	ownerSetupMu.Unlock()

	return needed
}

func MarkOwnerSetupCompleted() {
	if !ownerSetupEnabled {
		return
	}

	ownerSetupMu.Lock()
	val := false
	ownerSetupNeededCache = &val
	ownerSetupMu.Unlock()
}

func AccountAuthMiddleware(jwtSigner *jwt.Signer) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if IsOwnerSetupRequired() {
				path := r.URL.Path

				if isAccountAPIPath(path) {
					w.Header().Set("X-Owner-Setup-Required", "true")
					http.Error(w, "Owner setup required", http.StatusConflict)
					return
				}

				// Allow the setup flow and static assets through without auth
				if isOwnerSetupAllowedPath(path) {
					next.ServeHTTP(w, r)
					return
				}

				http.Redirect(w, r, "/setup", http.StatusTemporaryRedirect)
				return
			}

			// Allow login-related paths without authentication
			if strings.HasPrefix(r.URL.Path, "/login") {
				next.ServeHTTP(w, r)
				return
			}

			// Allow static assets and Vite dev server paths without authentication
			// These are needed for the React app to load in development
			path := r.URL.Path
			if strings.HasPrefix(path, "/@") || strings.HasPrefix(path, "/src/") || strings.HasPrefix(path, "/node_modules/") || strings.HasPrefix(path, "/assets/") {
				next.ServeHTTP(w, r)
				return
			}

			account, err := getValidatedAccountFromCookie(r, jwtSigner)
			if err != nil {
				if isAccountAPIPath(r.URL.Path) {
					if errors.Is(err, models.ErrAccountBlocked) {
						http.Error(w, models.AccountBlockedMessage, http.StatusForbidden)
						return
					}
					http.Error(w, "Unauthorized", http.StatusUnauthorized)
					return
				}

				authentication.ClearAccountCookie(w, r)
				if errors.Is(err, models.ErrAccountBlocked) {
					http.Redirect(w, r, "/login?auth_error=account_blocked", http.StatusTemporaryRedirect)
					return
				}
				redirectToLoginWithOriginalURL(w, r)
				return
			}

			if !AdmitAccount(w, r, account.ID) {
				return
			}
			ctx := context.WithValue(r.Context(), AccountContextKey, account)

			// If there's a valid support session, resolve the
			// target user's account so that non-admin handlers
			// (getAccount, listOrganizations, etc.) see the target
			// user's data instead of the admin's.
			targetAccount, info, supportSessionErr := resolveSupportSessionAccount(jwtSigner, r, account)
			if errors.Is(supportSessionErr, models.ErrAccountBlocked) {
				supportsession.ClearCookie(w, r)
			}
			adminAccountID := ""
			if info != nil {
				adminAccountID = info.AdminAccountID
			}
			if targetAccount != nil {
				ctx = context.WithValue(ctx, EffectiveAccountContextKey, targetAccount)
				ctx = context.WithValue(ctx, SupportSessionContextKey, info)
			}
			loggedAccount, adminAccountID := requestLogAccountIdentity(account, targetAccount, adminAccountID)
			SetRequestLogAccount(ctx, loggedAccount)
			SetRequestLogSupportAdmin(ctx, adminAccountID)

			if RejectSupportSessionWrite(w, r, info) {
				return
			}

			authentication.MaybeRefreshAccountSession(w, r, jwtSigner, account)

			r = r.WithContext(ctx)
			next.ServeHTTP(w, r)
		})
	}
}

// resolveSupportSessionAccount checks for a support session cookie and,
// if valid, returns the target Account so it can be used as the
// effective account for non-admin endpoints.
func resolveSupportSessionAccount(
	jwtSigner *jwt.Signer,
	r *http.Request,
	admin *models.Account,
) (*models.Account, *SupportSessionInfo, error) {
	tokenStr, err := supportsession.ReadCookie(r)
	if err != nil {
		return nil, nil, err
	}

	claims, err := supportsession.ValidateToken(jwtSigner, tokenStr)
	if err != nil {
		return nil, nil, err
	}

	if claims.AdminAccountID != admin.ID.String() || !admin.IsInstallationAdmin() {
		return nil, nil, nil
	}

	if !admin.IsSessionFresh(claims.IssuedAt) {
		return nil, nil, nil
	}

	targetAccount, err := models.FindAccountByID(claims.TargetAccountID)
	if err != nil {
		return nil, nil, err
	}
	if targetAccount.IsBlocked() || !targetAccount.IsSessionFresh(claims.IssuedAt) {
		return nil, nil, models.ErrAccountBlocked
	}

	info := &SupportSessionInfo{
		AdminAccountID: claims.AdminAccountID,
		Active:         true,
		UserName:       targetAccount.Name,
	}

	return targetAccount, info, nil
}

// OrganizationSSOChecker enforces an active SSO connection on cookie sessions.
type OrganizationSSOChecker interface {
	CheckOrganizationAccess(ctx context.Context, user *models.User, session enterprise.SSOAccessSession) (*enterprise.SSORequired, error)
}

type ssoRequiredError struct {
	StartURL string
}

func (e *ssoRequiredError) Error() string { return "sso_required" }

func OrganizationAuthMiddleware(jwtSigner *jwt.Signer, checkers ...OrganizationSSOChecker) mux.MiddlewareFunc {
	var checker OrganizationSSOChecker
	if len(checkers) > 0 {
		checker = checkers[0]
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, span := telemetry.StartSpan(r.Context(), "auth.organization_auth")
			defer span.End()

			//
			// If the authorization header is used,
			// we expect a user API token.
			//
			if r.Header.Get("Authorization") != "" {
				user, scopedClaims, isCLI, err := authenticateOrganizationBearer(w, r.WithContext(ctx), jwtSigner, checker)
				if errors.Is(err, errAdmissionDenied) {
					return
				}

				if err != nil {
					if errors.Is(err, models.ErrAccountBlocked) {
						http.Error(w, models.AccountBlockedMessage, http.StatusForbidden)
						return
					}
					if startURL, ok := IsCLISSORequired(err); ok {
						w.Header().Set("Content-Type", "application/json")
						w.Header().Set("X-SuperPlane-SSO-Start", startURL)
						w.WriteHeader(http.StatusUnauthorized)
						_ = json.NewEncoder(w).Encode(map[string]string{"code": "sso_required", "startUrl": startURL})
						return
					}
					if IsCLIOrganizationUnavailable(err) {
						http.Error(w, "Not Found", http.StatusNotFound)
						return
					}
					http.Error(w, "Unauthorized", http.StatusUnauthorized)
					return
				}

				if !admitUser(w, r, user) {
					return
				}
				ctx = context.WithValue(ctx, UserContextKey, user)
				if isCLI {
					ctx = context.WithValue(ctx, cliSessionContextKey{}, true)
				}
				SetRequestLogUser(ctx, user)
				if scopedClaims != nil {
					ctx = context.WithValue(ctx, ScopedTokenClaimsContextKey, scopedClaims)
				}

				r = r.WithContext(ctx)
				next.ServeHTTP(w, r)
				return
			}

			//
			// Otherwise, we authenticate the account with the cookie,
			// and expect an organization ID in the header or query parameters.
			//
			user, supportSessionInfo, err := authenticateUserByCookie(ctx, w, jwtSigner, r, checker)
			if errors.Is(err, errAdmissionDenied) {
				return
			}
			if err != nil {
				if errors.Is(err, models.ErrAccountBlocked) {
					http.Error(w, models.AccountBlockedMessage, http.StatusForbidden)
					return
				}
				var required *ssoRequiredError
				if errors.As(err, &required) {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("X-SuperPlane-SSO-Start", required.StartURL)
					w.WriteHeader(http.StatusUnauthorized)
					_ = json.NewEncoder(w).Encode(map[string]string{"code": "sso_required", "startUrl": required.StartURL})
					return
				}
				if err.Error() == OrganizationNotFoundError {
					http.Error(w, "Not Found", http.StatusNotFound)
					return
				}

				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}

			ctx = context.WithValue(ctx, UserContextKey, user)
			SetRequestLogUser(ctx, user)
			if supportSessionInfo != nil {
				ctx = context.WithValue(ctx, SupportSessionContextKey, supportSessionInfo)
				SetRequestLogSupportAdmin(ctx, supportSessionInfo.AdminAccountID)
			}

			if RejectSupportSessionWrite(w, r, supportSessionInfo) {
				return
			}

			if account, err := getValidatedAccountFromCookie(r, jwtSigner); err == nil {
				authentication.MaybeRefreshAccountSession(w, r, jwtSigner, account)
			}

			r = r.WithContext(ctx)
			next.ServeHTTP(w, r)
		})
	}
}

func authenticateOrganizationBearer(w http.ResponseWriter, r *http.Request, jwtSigner *jwt.Signer, checker OrganizationSSOChecker) (*models.User, *jwt.ScopedTokenClaims, bool, error) {
	token, err := getBearerToken(r)
	if err != nil {
		return nil, nil, false, err
	}
	if !cliauth.IsCredential(token) {
		user, claims, err := authenticateUserByToken(r.Context(), r, jwtSigner)
		return user, claims, false, err
	}
	session, err := AuthenticateCLISession(r)
	if err != nil {
		return nil, nil, false, err
	}
	if !AdmitAccount(w, r, session.Account.ID) {
		return nil, nil, false, errAdmissionDenied
	}
	// The organization comes from the request. Membership is checked on every call.
	membership, err := ResolveCLIMembership(r.Context(), database.DB(r.Context()), session.Account, session.Session, findOrganizationID(r), checker)
	if err != nil {
		return nil, nil, false, err
	}
	return membership.User, nil, true, nil
}

func authenticateUserByToken(ctx context.Context, r *http.Request, jwtSigner *jwt.Signer) (*models.User, *jwt.ScopedTokenClaims, error) {
	ctx, span := telemetry.StartSpan(ctx, "auth.authenticate_by_token")
	defer span.End()

	token, err := getBearerToken(r)
	if err != nil {
		return nil, nil, err
	}

	//
	// Try to authenticate the token as if it was a scoped-token first.
	//
	user, scopedClaims, err := authenticateUserByScopedToken(ctx, token, jwtSigner)
	if err == nil {
		return user, scopedClaims, nil
	}
	if errors.Is(err, models.ErrAccountBlocked) || errors.Is(err, errCredentialOrganizationUnavailable) {
		return nil, nil, err
	}

	hashedToken := crypto.HashToken(token)

	//
	// Next, try to authenticate the token as a named personal API token.
	// A hit here still resolves to (and authenticates as) the parent
	// human user.
	//
	user, err = authenticateUserByPersonalToken(ctx, hashedToken)
	if err == nil {
		return user, nil, nil
	}
	if errors.Is(err, models.ErrAccountBlocked) || errors.Is(err, errCredentialOrganizationUnavailable) {
		return nil, nil, err
	}

	//
	// Fall back to the legacy users.token_hash column. This keeps org API
	// keys (which still store their token hash there) and any personal
	// token not yet migrated to user_api_tokens working.
	//
	db := database.DB(ctx)
	user, err = models.FindActiveUserByTokenHashInTransaction(db, hashedToken)
	if err != nil {
		return nil, nil, err
	}
	if err := requireActiveCredentialOrganization(db, user.OrganizationID); err != nil {
		return nil, nil, err
	}
	if user.IsExpiredAPIKey() {
		return nil, nil, fmt.Errorf("API key token expired")
	}
	if err := rejectIfCredentialAccountBlocked(db, user); err != nil {
		return nil, nil, err
	}

	return user, nil, nil
}

// authenticateUserByPersonalToken resolves a hashed Bearer token against the
// user_api_tokens table. On success it returns the parent human user and
// best-effort records the token's last-used time; a touch failure never
// fails the request.
func authenticateUserByPersonalToken(ctx context.Context, hashedToken string) (*models.User, error) {
	db := database.DB(ctx)

	personalToken, err := models.FindUserAPITokenByHash(db, hashedToken)
	if err != nil {
		return nil, err
	}

	user, err := models.FindActiveUserByIDAnyOrg(db, personalToken.UserID)
	if err != nil {
		return nil, err
	}

	if !user.IsHuman() {
		return nil, fmt.Errorf("personal token does not belong to a human user")
	}

	if err := requireActiveCredentialOrganization(db, user.OrganizationID); err != nil {
		return nil, err
	}

	if err := rejectIfCredentialAccountBlocked(db, user); err != nil {
		return nil, err
	}

	if err := models.TouchUserAPITokenLastUsed(db, personalToken.ID, time.Now()); err != nil {
		log.Warnf("failed to update last_used_at for personal token %s: %v", personalToken.ID, err)
	}

	return user, nil
}

func getBearerToken(r *http.Request) (string, error) {
	authHeader := r.Header.Get("Authorization")
	if authHeader == "" {
		return "", fmt.Errorf("authorization header not found")
	}

	headerParts := strings.Split(authHeader, "Bearer ")
	if len(headerParts) != 2 {
		return "", fmt.Errorf("invalid authorization header")
	}

	return strings.TrimSpace(headerParts[1]), nil
}

func authenticateUserByScopedToken(ctx context.Context, token string, jwtSigner *jwt.Signer) (*models.User, *jwt.ScopedTokenClaims, error) {
	claims, err := jwtSigner.ValidateScopedToken(token)
	if err != nil {
		return nil, nil, err
	}

	db := database.DB(ctx)
	user, err := models.FindActiveUserByIDInTransaction(db, claims.OrgID, claims.Subject)
	if err != nil {
		return nil, nil, err
	}
	if err := requireActiveCredentialOrganization(db, user.OrganizationID); err != nil {
		return nil, nil, err
	}

	// Reject scoped tokens minted before the owning account's most recent
	// password change so a password rotation also kills programmatic
	// credentials issued for that user. Check the creator of an organization key.
	if user.AccountID != nil || user.IsAPIKey() {
		account, err := accountForCredentialUser(db, user)
		if err != nil {
			return nil, nil, err
		}
		if account == nil {
			return user, claims, nil
		}
		if account.IsBlocked() {
			return nil, nil, models.ErrAccountBlocked
		}
		if claims.IssuedAt != nil && !account.IsSessionFresh(claims.IssuedAt.Unix()) {
			return nil, nil, fmt.Errorf("scoped token invalidated by password change")
		}
	}

	return user, claims, nil
}

func requireActiveCredentialOrganization(db *gorm.DB, orgID uuid.UUID) error {
	if _, err := models.FindOrganizationByIDInTransaction(db, orgID.String()); err != nil {
		return fmt.Errorf("%w: %w", errCredentialOrganizationUnavailable, err)
	}
	return nil
}

func authenticateUserByCookie(
	ctx context.Context,
	w http.ResponseWriter,
	jwtSigner *jwt.Signer,
	r *http.Request,
	checker OrganizationSSOChecker,
) (*models.User, *SupportSessionInfo, error) {
	ctx, span := telemetry.StartSpan(ctx, "auth.authenticate_by_cookie")
	defer span.End()

	// If a valid support session exists, commit to it — never fall
	// through to the admin's own identity. This prevents silently showing
	// admin data when the target user isn't in the requested org.
	user, info, err := resolveSupportSessionUser(ctx, jwtSigner, r, findOrganizationID(r))
	if err == nil {
		return user, info, nil
	}
	// Blocking a support session target invalidates that support session view.
	// Fall back to the real admin, matching AccountAuthMiddleware.
	if errors.Is(err, models.ErrAccountBlocked) {
		supportsession.ClearCookie(w, r)
	} else if isActiveSupportSession(jwtSigner, r) {
		return nil, nil, err
	}

	account, err := getValidatedAccountFromCookie(r, jwtSigner)
	if err != nil {
		if errors.Is(err, models.ErrAccountBlocked) {
			return nil, nil, err
		}
		return nil, nil, errors.New(AccountNotFoundError)
	}

	if !AdmitAccount(w, r, account.ID) {
		return nil, nil, errAdmissionDenied
	}
	organizationID, err := resolveOrganizationRef(ctx, findOrganizationID(r))
	if err != nil {
		return nil, nil, err
	}

	user, err = models.FindActiveUserByEmailInTransaction(database.DB(ctx), organizationID, account.Email)
	if err != nil {
		return nil, nil, errors.New(OrganizationNotFoundError)
	}
	if err := checkCookieOrganizationAccess(ctx, r, jwtSigner, checker, user); err != nil {
		return nil, nil, err
	}

	return user, nil, nil
}

func checkCookieOrganizationAccess(ctx context.Context, r *http.Request, signer *jwt.Signer, checker OrganizationSSOChecker, user *models.User) error {
	if checker == nil {
		return nil
	}
	session, err := authentication.AccountSessionFromRequest(r, signer)
	if err != nil {
		return err
	}
	accountID, err := uuid.Parse(session.AccountID)
	if err != nil {
		return err
	}
	required, err := checker.CheckOrganizationAccess(ctx, user, enterprise.SSOAccessSession{
		AccountID: accountID,
		SSO:       session.SSO,
	})
	if err != nil {
		return err
	}
	if required != nil {
		return &ssoRequiredError{StartURL: required.StartURL}
	}
	return nil
}

// resolveOrganizationRef resolves a client-supplied organization identifier
// (the x-organization-id header or organization_id query parameter, which
// may be a UUID or a slug) to the organization's UUID. Cookie-based auth
// looks up the user by organization_id, a UUID column, so a slug must be
// resolved before that lookup runs.
func resolveOrganizationRef(ctx context.Context, ref string) (string, error) {
	if ref == "" {
		return "", errors.New(OrganizationNotFoundError)
	}

	organization, err := models.FindOrganizationByIDOrSlug(database.DB(ctx), ref)
	if err != nil {
		return "", errors.New(OrganizationNotFoundError)
	}

	return organization.ID.String(), nil
}

// isActiveSupportSession returns true if there's a valid, non-expired
// support session token belonging to the current admin. Used to decide
// whether to commit to the support session or fall through to normal auth.
func isActiveSupportSession(jwtSigner *jwt.Signer, r *http.Request) bool {
	tokenStr, err := supportsession.ReadCookie(r)
	if err != nil {
		return false
	}

	claims, err := supportsession.ValidateToken(jwtSigner, tokenStr)
	if err != nil {
		return false
	}

	admin, err := getValidatedAccountFromCookie(r, jwtSigner)
	if err != nil {
		return false
	}

	if claims.AdminAccountID != admin.ID.String() {
		return false
	}

	if !admin.IsInstallationAdmin() {
		return false
	}

	if !admin.IsSessionFresh(claims.IssuedAt) {
		return false
	}

	return true
}

// resolveSupportSessionUser checks if there's a valid support session.
// It validates the support session token AND the admin's account token, then
// finds the target user in the specified organization.
func resolveSupportSessionUser(ctx context.Context, jwtSigner *jwt.Signer, r *http.Request, organizationRef string) (*models.User, *SupportSessionInfo, error) {
	tokenStr, err := supportsession.ReadCookie(r)
	if err != nil {
		return nil, nil, fmt.Errorf("no support session cookie")
	}

	claims, err := supportsession.ValidateToken(jwtSigner, tokenStr)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid support session token: %w", err)
	}

	// Double-validate: the admin's regular session must also be valid
	admin, err := getValidatedAccountFromCookie(r, jwtSigner)
	if err != nil {
		return nil, nil, fmt.Errorf("admin session invalid: %w", err)
	}

	if admin.ID.String() != claims.AdminAccountID {
		return nil, nil, fmt.Errorf("admin account mismatch")
	}

	// Verify the admin is still an installation admin
	if !admin.IsInstallationAdmin() {
		return nil, nil, fmt.Errorf("admin account no longer valid")
	}

	// Reject support session tokens minted before the admin's most recent
	// password change so a password rotation also kills support
	// sessions opened from the same browser.
	if !admin.IsSessionFresh(claims.IssuedAt) {
		return nil, nil, fmt.Errorf("support session token invalidated by admin password change")
	}

	// Look up the target account
	targetAccount, err := models.FindAccountByID(claims.TargetAccountID)
	if err != nil {
		return nil, nil, fmt.Errorf("target account not found: %w", err)
	}
	if targetAccount.IsBlocked() || !targetAccount.IsSessionFresh(claims.IssuedAt) {
		return nil, nil, models.ErrAccountBlocked
	}

	organizationID, err := resolveOrganizationRef(ctx, organizationRef)
	if err != nil {
		return nil, nil, err
	}

	user, err := models.FindActiveUserByEmailInTransaction(database.DB(ctx), organizationID, targetAccount.Email)
	if err != nil {
		return nil, nil, errors.New(OrganizationNotFoundError)
	}

	info := &SupportSessionInfo{
		AdminAccountID: claims.AdminAccountID,
		Active:         true,
		UserName:       targetAccount.Name,
	}

	return user, info, nil
}

func findOrganizationID(r *http.Request) string {
	organizationID := r.Header.Get("x-organization-id")
	if organizationID != "" {
		return organizationID
	}

	organizationID = r.URL.Query().Get("organization_id")
	if organizationID != "" {
		return organizationID
	}

	return ""
}

func GetAccountFromContext(ctx context.Context) (*models.Account, bool) {
	account, ok := ctx.Value(AccountContextKey).(*models.Account)
	return account, ok
}

// GetEffectiveAccountFromContext returns the target account when
// a support session is active, otherwise the real account.
// Use this in handlers that should reflect the target user's data.
func GetEffectiveAccountFromContext(ctx context.Context) (*models.Account, bool) {
	if eff, ok := ctx.Value(EffectiveAccountContextKey).(*models.Account); ok {
		return eff, true
	}
	return GetAccountFromContext(ctx)
}

func isOwnerSetupAllowedPath(path string) bool {
	if path == "/setup" || strings.HasPrefix(path, "/assets") {
		return true
	}

	// Allow Vite dev server and module paths when running the
	// owner setup flow in development/e2e so that the SPA can
	// load its JS bundles, HMR client, and dependencies.
	if strings.HasPrefix(path, "/@") || strings.HasPrefix(path, "/src/") || strings.HasPrefix(path, "/node_modules/") {
		return true
	}

	switch path {
	case "/favicon.ico", "/robots.txt", "/manifest.webmanifest", "/sw.js":
		return true
	}

	return false
}

func isAccountAPIPath(path string) bool {
	if strings.HasPrefix(path, "/account/") || strings.HasPrefix(path, "/admin/api/") {
		return true
	}

	switch path {
	case "/account", "/organizations":
		return true
	default:
		return strings.HasPrefix(path, "/api/v1/invite-links/") || strings.HasPrefix(path, "/api/v1/invitations/")
	}
}

func getAccountFromCookie(r *http.Request, jwtSigner *jwt.Signer) (string, int64, error) {
	cookie, err := r.Cookie("account_token")
	if err != nil {
		return "", 0, fmt.Errorf("account token cookie not found")
	}

	claims, err := jwtSigner.ValidateAndGetClaims(cookie.Value)
	if err != nil {
		return "", 0, fmt.Errorf("invalid account token: %v", err)
	}

	if !authentication.IsAccountSessionWithinMaxAge(claims) {
		return "", 0, fmt.Errorf("session exceeded maximum age")
	}

	accountClaim, exists := claims["sub"]
	if !exists {
		return "", 0, fmt.Errorf("account ID missing from token")
	}

	accountID, ok := accountClaim.(string)
	if !ok {
		return "", 0, fmt.Errorf("invalid account ID in token")
	}

	iat, _ := claims["iat"].(float64)

	return accountID, int64(iat), nil
}

// AccountFromRequest returns the signed-in account when the session cookie is
// valid. A missing or invalid cookie is not an error.
func AccountFromRequest(r *http.Request, jwtSigner *jwt.Signer) (*models.Account, bool) {
	if r == nil || jwtSigner == nil {
		return nil, false
	}
	account, err := getValidatedAccountFromCookie(r, jwtSigner)
	if err != nil {
		return nil, false
	}
	return account, true
}

// RealAccountSessionFromRequest requires a valid account cookie and excludes
// support sessions. Older cookies must refresh or sign in to obtain a session ID.
func RealAccountSessionFromRequest(r *http.Request, signer *jwt.Signer) (authentication.AccountSession, bool) {
	if _, ok := AccountFromRequest(r, signer); !ok || isActiveSupportSession(signer, r) {
		return authentication.AccountSession{}, false
	}
	session, err := authentication.AccountSessionFromRequest(r, signer)
	return session, err == nil && session.ID != ""
}

// getValidatedAccountFromCookie reads the account_token cookie, loads the
// matching account, and rejects the request if the token's iat is older
// than the account's PasswordChangedAt. Use this anywhere a cookie-based
// account session needs to be validated end-to-end.
func getValidatedAccountFromCookie(r *http.Request, jwtSigner *jwt.Signer) (*models.Account, error) {
	accountID, iat, err := getAccountFromCookie(r, jwtSigner)
	if err != nil {
		return nil, err
	}

	account, err := models.FindAccountByID(accountID)
	if err != nil {
		return nil, err
	}

	if account.IsBlocked() {
		return nil, models.ErrAccountBlocked
	}

	if !account.IsSessionFresh(iat) {
		return nil, fmt.Errorf("session invalidated by password change")
	}

	return account, nil
}

// rejectIfCredentialAccountBlocked refuses auth when the credential belongs to
// a blocked account (human users) or was created by a blocked account (API keys).
func rejectIfCredentialAccountBlocked(db *gorm.DB, user *models.User) error {
	account, err := accountForCredentialUser(db, user)
	if err != nil {
		return err
	}
	if account != nil && account.IsBlocked() {
		return models.ErrAccountBlocked
	}
	return nil
}

func accountForCredentialUser(db *gorm.DB, user *models.User) (*models.Account, error) {
	if user.AccountID != nil {
		return models.FindActiveAccount(db, *user.AccountID)
	}
	if !user.IsAPIKey() || user.CreatedBy == nil {
		return nil, nil
	}
	return models.FindCredentialAccount(db, *user.CreatedBy)
}

func GetUserFromContext(ctx context.Context) (*models.User, bool) {
	user, ok := ctx.Value(UserContextKey).(*models.User)
	return user, ok
}

func GetSupportSessionFromContext(ctx context.Context) (*SupportSessionInfo, bool) {
	info, ok := ctx.Value(SupportSessionContextKey).(*SupportSessionInfo)
	return info, ok
}

func GetScopedTokenClaimsFromContext(ctx context.Context) (*jwt.ScopedTokenClaims, bool) {
	claims, ok := ctx.Value(ScopedTokenClaimsContextKey).(*jwt.ScopedTokenClaims)
	return claims, ok && claims != nil
}

func redirectToLoginWithOriginalURL(w http.ResponseWriter, r *http.Request) {
	redirectURL := url.QueryEscape(r.URL.RequestURI())
	loginURL := fmt.Sprintf("/login?redirect=%s", redirectURL)
	http.Redirect(w, r, loginURL, http.StatusTemporaryRedirect)
}

func ResetOwnerSetupStateForTests() {
	ownerSetupEnabled = true

	ownerSetupMu.Lock()
	ownerSetupNeededCache = nil
	ownerSetupMu.Unlock()
}

// RevalidateWebSocketSession loads the current principal for the credential
// that opened the subscription. The subscription cannot change principals.
func RevalidateWebSocketSession(r *http.Request, signer *jwt.Signer, checker OrganizationSSOChecker) (*models.User, *jwt.ScopedTokenClaims, error) {
	ctx := r.Context()
	original, ok := GetUserFromContext(ctx)
	if !ok {
		return nil, nil, errors.New("missing WebSocket principal")
	}

	var user *models.User
	var claims *jwt.ScopedTokenClaims
	var err error
	_, support := GetSupportSessionFromContext(ctx)
	bearer := r.Header.Get("Authorization") != ""
	switch {
	case bearer:
		user, claims, err = authenticateUserByToken(ctx, r, signer)
	case support:
		user, _, err = resolveSupportSessionUser(ctx, signer, r, original.OrganizationID.String())
	default:
		account, accountErr := getValidatedAccountFromCookie(r, signer)
		if accountErr != nil {
			return nil, nil, accountErr
		}
		db := database.DB(ctx)
		if err := requireActiveCredentialOrganization(db, original.OrganizationID); err != nil {
			return nil, nil, err
		}
		user, err = models.FindActiveHumanUserByAccountAndOrganization(db, original.OrganizationID, account.ID)
	}
	if err != nil {
		return nil, nil, err
	}
	if user.ID != original.ID || user.OrganizationID != original.OrganizationID {
		return nil, nil, errors.New("WebSocket principal changed")
	}
	if !bearer && !support {
		if err := checkCookieOrganizationAccess(ctx, r, signer, checker, user); err != nil {
			return nil, nil, err
		}
	}
	return user, claims, nil
}
