package public

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"time"

	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

const (
	cliAccessTTL        = 8 * time.Hour
	cliRefreshTTL       = 180 * 24 * time.Hour
	cliRotationInterval = time.Hour
)

func issueCLITokens(tx *gorm.DB, session *models.CLIDeviceSession, grant *cliauth.TokenGrant, now time.Time) error {
	accessHash := crypto.HashToken(grant.AccessToken)
	refreshHash := crypto.HashToken(grant.RefreshToken)
	refreshDeadline := now.Add(cliRefreshTTL)
	reservation := models.CLIRefreshToken{
		Hash: refreshHash, SessionID: session.ID, AccessHash: accessHash, RetainUntil: refreshDeadline,
	}
	reserved, err := reservation.Reserve(tx)
	if err != nil {
		return err
	}
	if !reserved {
		return cliError(http.StatusBadRequest, "invalid_successor")
	}
	accessDeadline := now.Add(cliAccessTTL)
	session.TokenHash, session.SessionExpiresAt = &accessHash, &accessDeadline
	session.RefreshTokenHash, session.RefreshTokenExpiresAt = &refreshHash, &refreshDeadline
	grant.ExpiresIn = int(cliAccessTTL.Seconds())
	grant.RefreshExpiresIn = int(cliRefreshTTL.Seconds())
	return nil
}

func (s *Server) refreshCLISession(w http.ResponseWriter, r *http.Request) {
	request, ok := readCLIRefresh(w, r)
	if !ok {
		return
	}
	var grant *cliauth.TokenGrant
	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		session, token, err := lockCLIRefresh(tx, request.RefreshToken)
		if err != nil {
			return err
		}
		grant, err = rotateCLITokens(tx, session, token, request, time.Now())
		return err
	})
	if err == nil && grant == nil {
		// Commit revocation on reuse before returning the rejection.
		err = invalidCLIRefresh()
	}
	if err != nil {
		writeCLIError(w, cliRefreshLookupError(err))
		return
	}
	writeCLIJSON(w, http.StatusOK, grant)
}

func rotateCLITokens(tx *gorm.DB, session *models.CLIDeviceSession, token *models.CLIRefreshToken, request cliauth.RefreshExchange, now time.Time) (*cliauth.TokenGrant, error) {
	if !now.Before(*session.RefreshTokenExpiresAt) {
		return nil, invalidCLIRefresh()
	}
	grant := &cliauth.TokenGrant{AccessToken: request.NextAccessToken, RefreshToken: request.NextRefreshToken}
	if token.RetryUntil != nil {
		if matchesCLIExchange(token, request) {
			if !now.Before(*token.RetryUntil) || !currentCLISuccessor(session, token) || !now.Before(*session.SessionExpiresAt) {
				return nil, invalidCLIRefresh()
			}
			grant.ExpiresIn = int(session.SessionExpiresAt.Sub(now).Seconds())
			grant.RefreshExpiresIn = int(session.RefreshTokenExpiresAt.Sub(now).Seconds())
			return grant, nil
		}
		if !now.Before(token.RetainUntil) {
			return nil, invalidCLIRefresh()
		}
		session.State = models.CLIDeviceRevoked
		return nil, session.Save(tx)
	}
	if *session.RefreshTokenHash != token.Hash {
		return nil, invalidCLIRefresh()
	}
	if !cliauth.ValidSecret(request.NextAccessToken, cliauth.CredentialPrefix) ||
		!cliauth.ValidSecret(request.NextRefreshToken, cliauth.RefreshPrefix) ||
		request.NextAccessToken[len(cliauth.CredentialPrefix):] == request.NextRefreshToken[len(cliauth.RefreshPrefix):] {
		return nil, cliError(http.StatusBadRequest, "invalid_successor")
	}
	issuedAt := session.SessionExpiresAt.Add(-cliAccessTTL)
	if now.Before(issuedAt.Add(cliRotationInterval)) {
		return nil, cliError(http.StatusTooManyRequests, "rate_limited")
	}
	if err := issueCLITokens(tx, session, grant, now); err != nil {
		return nil, err
	}
	// A client that lost the reply can recover until it can rotate the successor.
	if err := token.Consume(tx, *session.TokenHash, *session.RefreshTokenHash, now.Add(cliRotationInterval)); err != nil {
		return nil, err
	}
	return grant, session.Save(tx)
}

func (s *Server) revokeCLIRefresh(w http.ResponseWriter, r *http.Request) {
	request, ok := readCLIRefresh(w, r)
	if !ok {
		return
	}
	db := database.DB(r.Context())
	err := db.Transaction(func(tx *gorm.DB) error {
		session, token, err := lockCLIRefresh(tx, request.RefreshToken)
		if err != nil {
			return err
		}
		if *session.RefreshTokenHash != token.Hash && !(matchesCLIExchange(token, request) && currentCLISuccessor(session, token)) {
			return invalidCLIRefresh()
		}
		return revokeLiveCLIRefresh(tx, session)
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// The consumed reservation may have expired. Check both successor
		// secrets under the same locks in a fresh transaction.
		err = db.Transaction(func(tx *gorm.DB) error {
			return revokePendingCLISuccessor(tx, request)
		})
	}
	if err != nil {
		writeCLIError(w, cliRefreshLookupError(err))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func revokePendingCLISuccessor(tx *gorm.DB, request cliauth.RefreshExchange) error {
	if !cliauth.ValidSecret(request.NextAccessToken, cliauth.CredentialPrefix) || !cliauth.ValidSecret(request.NextRefreshToken, cliauth.RefreshPrefix) {
		return invalidCLIRefresh()
	}
	session, token, err := lockCLIRefresh(tx, request.NextRefreshToken)
	if err != nil {
		return err
	}
	if *session.RefreshTokenHash != token.Hash ||
		subtle.ConstantTimeCompare([]byte(*session.TokenHash), []byte(crypto.HashToken(request.NextAccessToken))) != 1 {
		return invalidCLIRefresh()
	}
	return revokeLiveCLIRefresh(tx, session)
}

func revokeLiveCLIRefresh(tx *gorm.DB, session *models.CLIDeviceSession) error {
	if !time.Now().Before(*session.RefreshTokenExpiresAt) {
		return invalidCLIRefresh()
	}
	session.State = models.CLIDeviceRevoked
	return session.Save(tx)
}

func lockCLIRefresh(tx *gorm.DB, secret string) (*models.CLIDeviceSession, *models.CLIRefreshToken, error) {
	hash := crypto.HashToken(secret)
	token, err := models.FindCLIRefreshToken(tx, hash)
	if err != nil {
		return nil, nil, err
	}
	session, err := models.FindCLIDeviceSession(tx, token.SessionID)
	if err != nil {
		return nil, nil, cliRefreshLookupError(err)
	}
	if session.AccountID == nil {
		return nil, nil, invalidCLIRefresh()
	}
	account, err := models.LockAccount(tx, *session.AccountID)
	if err != nil {
		return nil, nil, cliRefreshLookupError(err)
	}
	session, err = models.LockCLIDeviceSession(tx, token.SessionID)
	if err != nil {
		return nil, nil, cliRefreshLookupError(err)
	}
	if !session.Renewable || session.State != models.CLIDeviceRedeemed || session.AccountID == nil || *session.AccountID != account.ID ||
		account.IsBlocked() || account.PasswordVersion() != session.PasswordVersion || session.RefreshTokenHash == nil ||
		session.RefreshTokenExpiresAt == nil || session.TokenHash == nil || session.SessionExpiresAt == nil {
		return nil, nil, invalidCLIRefresh()
	}
	// The token might have been consumed while we waited for the locks.
	token, err = models.FindCLIRefreshToken(tx, hash)
	if err != nil {
		return nil, nil, err
	}
	if token.SessionID != session.ID {
		return nil, nil, invalidCLIRefresh()
	}
	return session, token, nil
}

func matchesCLIExchange(token *models.CLIRefreshToken, request cliauth.RefreshExchange) bool {
	return token.NextAccessHash != nil && token.NextRefreshHash != nil &&
		(subtle.ConstantTimeCompare([]byte(*token.NextAccessHash), []byte(crypto.HashToken(request.NextAccessToken)))&
			subtle.ConstantTimeCompare([]byte(*token.NextRefreshHash), []byte(crypto.HashToken(request.NextRefreshToken)))) == 1
}

func currentCLISuccessor(session *models.CLIDeviceSession, token *models.CLIRefreshToken) bool {
	return *session.TokenHash == *token.NextAccessHash && *session.RefreshTokenHash == *token.NextRefreshHash
}

func readCLIRefresh(w http.ResponseWriter, r *http.Request) (cliauth.RefreshExchange, bool) {
	var request cliauth.RefreshExchange
	if !readCLIJSON(w, r, &request) {
		return request, false
	}
	if !cliauth.ValidSecret(request.RefreshToken, cliauth.RefreshPrefix) {
		writeCLIError(w, invalidCLIRefresh())
		return request, false
	}
	return request, true
}

func cliRefreshLookupError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return invalidCLIRefresh()
	}
	return err
}

func invalidCLIRefresh() error { return cliError(http.StatusUnauthorized, cliauth.InvalidGrant) }
