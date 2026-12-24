package middleware

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

var ErrCLISessionUnauthorized = errors.New("CLI session is not authorized")

type cliSessionContextKey struct{}

// IsCLISession reports whether organization authentication accepted a device credential.
func IsCLISession(ctx context.Context) bool {
	isCLI, _ := ctx.Value(cliSessionContextKey{}).(bool)
	return isCLI
}

// CLIAccountSession is a live account session. It carries no organization.
type CLIAccountSession struct {
	Account *models.Account
	Session *models.CLIDeviceSession
}

// CLIMembership is the membership that a request targets.
type CLIMembership struct {
	User         *models.User
	Organization *models.Organization
}

func BearerCLISessionHash(r *http.Request) (string, error) {
	token, err := getBearerToken(r)
	if err != nil || !cliauth.IsCredential(token) {
		return "", ErrCLISessionUnauthorized
	}
	return crypto.HashToken(token), nil
}

// AuthenticateCLISession authenticates the account session. It does not
// check any organization membership.
func AuthenticateCLISession(r *http.Request) (*CLIAccountSession, error) {
	hash, err := BearerCLISessionHash(r)
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	db := database.DB(ctx)
	session, err := models.FindCLIDeviceSessionByToken(db, hash)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	if !LiveCLISession(session, now) {
		return nil, ErrCLISessionUnauthorized
	}
	account, err := ResolveCLIAccount(db, session)
	if err != nil {
		return nil, err
	}
	if session.Renewable {
		return &CLIAccountSession{Account: account, Session: session}, nil
	}

	renewedUntil := now.Add(authentication.AccountSessionTTL())
	expiresAt := session.SessionStartedAt.Add(authentication.AccountSessionMaxAge())
	if expiresAt.Before(renewedUntil) {
		renewedUntil = expiresAt
	}
	if session.SessionExpiresAt.Before(renewedUntil.Add(-time.Minute)) {
		if err := session.Renew(db, now, renewedUntil); err != nil {
			return nil, err
		}
	}
	return &CLIAccountSession{Account: account, Session: session}, nil
}

func LiveCLISession(session *models.CLIDeviceSession, now time.Time) bool {
	return session.State == models.CLIDeviceRedeemed && session.SessionStartedAt != nil &&
		session.SessionExpiresAt != nil && now.Before(*session.SessionExpiresAt) &&
		(session.Renewable || now.Before(session.SessionStartedAt.Add(authentication.AccountSessionMaxAge())))
}

// ResolveCLIAccount checks the live account state on redemption and on each
// later authenticated request.
func ResolveCLIAccount(tx *gorm.DB, session *models.CLIDeviceSession) (*models.Account, error) {
	if session.AccountID == nil {
		return nil, ErrCLISessionUnauthorized
	}
	account, err := models.FindActiveAccount(tx, *session.AccountID)
	if err != nil {
		return nil, err
	}
	if account.IsBlocked() {
		return nil, models.ErrAccountBlocked
	}
	if session.PasswordVersion != account.PasswordVersion() {
		return nil, ErrCLISessionUnauthorized
	}
	return account, nil
}

// ResolveCLIMembership resolves the account's current membership in the
// organization that a request targets, then enforces SSO. It never falls back
// to another organization.
func ResolveCLIMembership(ctx context.Context, tx *gorm.DB, account *models.Account, session *models.CLIDeviceSession, organizationRef string, checker OrganizationSSOChecker) (*CLIMembership, error) {
	access := enterprise.SSOAccessSession{AccountID: account.ID, SSO: session.SSO}
	if session.Renewable {
		access.BrowserDeadline = session.SessionStartedAt.Add(authentication.AccountSessionMaxAge())
	}
	return ResolveAccountMembership(ctx, tx, access, organizationRef, checker)
}

// ResolveAccountMembership checks the current membership and SSO proof for the
// account session that made the request.
func ResolveAccountMembership(ctx context.Context, tx *gorm.DB, session enterprise.SSOAccessSession, organizationRef string, checker OrganizationSSOChecker) (*CLIMembership, error) {
	if organizationRef == "" {
		return nil, errors.New(OrganizationNotFoundError)
	}
	organization, err := models.FindOrganizationByIDOrSlug(tx, organizationRef)
	if err != nil {
		return nil, errors.New(OrganizationNotFoundError)
	}
	user, err := models.FindActiveHumanUserByAccountAndOrganization(tx, organization.ID, session.AccountID)
	if err != nil {
		return nil, errors.New(OrganizationNotFoundError)
	}
	if checker != nil {
		required, err := checker.CheckOrganizationAccess(ctx, user, session)
		if err != nil {
			return nil, err
		}
		if required != nil {
			return nil, &ssoRequiredError{StartURL: required.StartURL}
		}
	}
	return &CLIMembership{User: user, Organization: organization}, nil
}

// FindCLIOrganizationRef returns the organization the request targets.
func FindCLIOrganizationRef(r *http.Request) string {
	return findOrganizationID(r)
}

func IsCLIOrganizationUnavailable(err error) bool {
	return err != nil && err.Error() == OrganizationNotFoundError
}

func IsCLISSORequired(err error) (string, bool) {
	var required *ssoRequiredError
	if errors.As(err, &required) {
		return required.StartURL, true
	}
	return "", false
}

func IsCLISessionRejection(err error) bool {
	var required *ssoRequiredError
	return errors.Is(err, ErrCLISessionUnauthorized) || errors.Is(err, models.ErrAccountBlocked) ||
		errors.Is(err, gorm.ErrRecordNotFound) || errors.As(err, &required)
}
