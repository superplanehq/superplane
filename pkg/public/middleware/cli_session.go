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

type CLIIdentity struct {
	Account      *models.Account
	User         *models.User
	Organization *models.Organization
	Session      *models.CLIDeviceSession
}

func BearerCLISessionHash(r *http.Request) (string, error) {
	token, err := getBearerToken(r)
	if err != nil || !cliauth.IsCredential(token) {
		return "", ErrCLISessionUnauthorized
	}
	return crypto.HashToken(token), nil
}

// AuthenticateCLISession authenticates an account scoped to its approved membership.
func AuthenticateCLISession(r *http.Request, checker OrganizationSSOChecker) (*CLIIdentity, error) {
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
	if session.SessionStartedAt == nil || session.SessionExpiresAt == nil || !now.Before(*session.SessionExpiresAt) {
		return nil, ErrCLISessionUnauthorized
	}
	expiresAt := session.SessionStartedAt.Add(authentication.AccountSessionMaxAge())
	if !now.Before(expiresAt) {
		return nil, ErrCLISessionUnauthorized
	}

	identity, err := ResolveCLIIdentity(ctx, db, session, checker)
	if err != nil {
		return nil, err
	}

	renewedUntil := now.Add(authentication.AccountSessionTTL())
	if expiresAt.Before(renewedUntil) {
		renewedUntil = expiresAt
	}
	if session.SessionExpiresAt.Before(renewedUntil.Add(-time.Minute)) {
		if err := session.Renew(db, now, renewedUntil); err != nil {
			return nil, err
		}
	}
	return identity, nil
}

// ResolveCLIIdentity checks live account, membership and SSO policy on
// redemption and on each later authenticated request.
func ResolveCLIIdentity(ctx context.Context, tx *gorm.DB, session *models.CLIDeviceSession, checker OrganizationSSOChecker) (*CLIIdentity, error) {
	if session.AccountID == nil || session.OrganizationID == nil || session.UserID == nil {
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

	user, err := models.FindActiveHumanUserByAccountAndOrganization(tx, *session.OrganizationID, account.ID)
	if err != nil {
		return nil, err
	}
	if *session.UserID != user.ID {
		return nil, ErrCLISessionUnauthorized
	}
	organization, err := models.FindOrganizationByIDInTransaction(tx, session.OrganizationID.String())
	if err != nil {
		return nil, err
	}
	if checker != nil {
		required, err := checker.CheckOrganizationAccess(ctx, user, enterprise.SSOAccessSession{
			AccountID: account.ID,
			SSO:       session.SSO,
		})
		if err != nil {
			return nil, err
		}
		if required != nil {
			return nil, &ssoRequiredError{StartURL: required.StartURL}
		}
	}
	return &CLIIdentity{Account: account, User: user, Organization: organization, Session: session}, nil
}

func IsCLISessionRejection(err error) bool {
	var required *ssoRequiredError
	return errors.Is(err, ErrCLISessionUnauthorized) || errors.Is(err, models.ErrAccountBlocked) ||
		errors.Is(err, gorm.ErrRecordNotFound) || errors.As(err, &required)
}
