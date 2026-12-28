package public

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/supportsession"
	"gorm.io/gorm"
)

const minPasswordLength = 8

type changePasswordRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

// changePassword lets the currently authenticated account rotate its
// password. On success, the password hash is updated, the account's
// password_changed_at is bumped (which invalidates every other cookie /
// scoped JWT for the account via middleware checks), every API token for
// the account is wiped, and the current device is reissued a fresh
// account_token cookie so the user stays signed in here.
//
// The endpoint is intentionally account-scoped (not org-scoped): password
// material lives on Account, and an account in many organizations should
// not need org context to manage its credentials.
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	if !s.authHandler.PasswordLoginEnabled() {
		http.Error(w, "Password login is not enabled", http.StatusForbidden)
		return
	}

	// Always operate on the real account, never the support session target.
	// An installation admin must not be able to silently rewrite the
	// password of a user in their support session.
	logging.AddRequestLogFields(r.Context(), log.Fields{
		"action": "change_password",
		"object": "account",
	})
	account, ok := middleware.GetAccountFromContext(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	if hasActiveSupportSession(r) {
		http.Error(w, "Password change is not allowed in a read-only support session", http.StatusForbidden)
		return
	}

	body, err := readAccountJSONBody(w, r)
	if err != nil {
		return
	}

	var req changePasswordRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	if req.CurrentPassword == "" || req.NewPassword == "" {
		http.Error(w, "Current password and new password are required", http.StatusBadRequest)
		return
	}

	if len(req.NewPassword) < minPasswordLength {
		http.Error(w, "New password must be at least 8 characters long", http.StatusBadRequest)
		return
	}

	if req.NewPassword == req.CurrentPassword {
		http.Error(w, "New password must be different from the current password", http.StatusBadRequest)
		return
	}

	passwordAuth, err := models.FindAccountPasswordAuthByAccountID(account.ID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			http.Error(w, "Password change is not available for this account", http.StatusForbidden)
			return
		}

		log.Errorf("Failed to load password auth for account %s: %v", account.ID, err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	if !crypto.VerifyPassword(passwordAuth.PasswordHash, req.CurrentPassword) {
		http.Error(w, "Current password is incorrect", http.StatusBadRequest)
		return
	}

	newHash, err := crypto.HashPassword(req.NewPassword)
	if err != nil {
		log.Errorf("Failed to hash new password for account %s: %v", account.ID, err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	wrongPassword := errors.New("current password is incorrect")
	staleSession := errors.New("session invalidated by password change")
	var updatedAccount *models.Account
	err = database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		locked, err := models.LockAccount(tx, account.ID)
		if err != nil {
			return err
		}
		if locked.PasswordVersion() != account.PasswordVersion() {
			return staleSession
		}
		passwordAuth, err := models.FindAccountPasswordAuthByAccountIDInTransaction(tx, account.ID)
		if err != nil {
			return err
		}
		if !crypto.VerifyPassword(passwordAuth.PasswordHash, req.CurrentPassword) {
			return wrongPassword
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		if locked.PasswordChangedAt != nil && !now.After(*locked.PasswordChangedAt) {
			now = locked.PasswordChangedAt.Add(time.Microsecond)
		}
		if err := passwordAuth.UpdatePasswordHashInTransaction(tx, newHash); err != nil {
			return err
		}

		if err := locked.MarkPasswordChangedInTransaction(tx, now); err != nil {
			return err
		}

		if err := models.ClearTokenHashesForAccountInTransaction(tx, account.ID); err != nil {
			return err
		}

		if err := models.DeleteUserAPITokensForAccount(tx, account.ID); err != nil {
			return err
		}
		if err := models.DeleteMCPOAuthCredentialsForAccount(tx, account.ID); err != nil {
			return err
		}
		updatedAccount = locked
		return nil
	})

	if err != nil {
		if errors.Is(err, staleSession) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		if errors.Is(err, wrongPassword) {
			http.Error(w, "Current password is incorrect", http.StatusBadRequest)
			return
		}
		log.Errorf("Failed to rotate password for account %s: %v", account.ID, err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	logging.AddRequestLogFields(r.Context(), log.Fields{
		"object_id":        account.ID.String(),
		"settings_updated": []string{"password"},
	})

	// Drop any support session cookie defensively (we already refused above
	// when one was present, but a stale cookie might still be on the wire).
	supportsession.ClearCookie(w, r)

	if err := authentication.IssueAccountSession(w, r, s.jwt, updatedAccount); err != nil {
		log.Errorf("Failed to issue refreshed account_token after password change for %s: %v", account.ID, err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// accountHasPassword reports whether the account has an
// account_password_auth row, i.e. whether email/password is one of its
// sign-in methods. Used by the SPA to decide whether to render the
// change-password form on the Profile page.
func accountHasPassword(accountID uuid.UUID) (bool, error) {
	_, err := models.FindAccountPasswordAuthByAccountID(accountID)
	if err == nil {
		return true, nil
	}

	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}

	return false, err
}
