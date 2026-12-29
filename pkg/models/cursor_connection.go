package models

import (
	"database/sql"
	"errors"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/features"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	CursorAttemptLifetime  = 2 * time.Minute
	cursorHeartbeatTimeout = 10 * time.Second
	cursorAttemptIDMaxAge  = 5 * time.Minute
	cursorAttemptIDMaxSkew = 2 * time.Minute
	cursorAttemptIDLimit   = 32
)

var (
	ErrCursorFeatureDisabled  = newSubscriptionAdmissionError("Grok Build is disabled for this organization")
	ErrCursorMemberIneligible = errors.New("Grok Build requires an active member with a usable account")
	ErrCursorAttemptStale     = errors.New("Grok Build sign-in attempt is no longer active")
	ErrCursorAttemptIDExpired = errors.New("Grok Build sign-in attempt ID expired")
	ErrCursorAttemptIDFuture  = errors.New("Grok Build sign-in attempt ID is too far in the future")
	ErrCursorAttemptIDLimit   = errors.New("Too many recent Grok Build sign-in requests")
)

// CursorConnection belongs to one organization member. Before using its
// credential, call ActiveCursorMember and RequireCursorAdmission in a transaction.
type CursorConnection struct {
	ID                     uuid.UUID
	OrganizationID         uuid.UUID
	OwnerUserID            uuid.UUID
	CredentialCiphertext   []byte `json:"-"`
	CredentialExpiresAt    *time.Time
	AttemptID              *uuid.UUID
	AttemptExpiresAt       *time.Time
	LoginURL               string
	CatalogObservedAt      *time.Time
	CatalogRefreshID       *uuid.UUID
	CatalogRefreshUntil    *time.Time
	CatalogRetryAt         *time.Time
	CursorPlanSnapshot     `json:"-"`
	UsageCredentialVersion []byte     `json:"-"`
	ModelUsageObservedAt   *time.Time `json:"-"`
	CreatedAt              time.Time
	UpdatedAt              time.Time // The last heartbeat while a login attempt is pending.
}

func (c *CursorConnection) Pending(now time.Time) bool {
	return c != nil && c.AttemptID != nil && c.AttemptExpiresAt != nil &&
		now.Before(*c.AttemptExpiresAt) && now.Before(c.UpdatedAt.Add(cursorHeartbeatTimeout))
}

func (c *CursorConnection) Status(now time.Time) string {
	if c == nil {
		return "disconnected"
	}
	if c.Pending(now) {
		return "pending"
	}
	if len(c.CredentialCiphertext) == 0 {
		return "disconnected"
	}
	if c.CredentialExpiresAt == nil || !now.Before(*c.CredentialExpiresAt) {
		return "reconnect_required"
	}
	return "ready"
}

// RequireCursorAdmission is the shared guard for new sign-ins, switches into
// Cursor, and new runs. Cleanup and historical reads must not use this guard.
// Call inside a transaction to serialize admission with feature changes.
func RequireCursorAdmission(tx *gorm.DB, organizationID uuid.UUID) error {
	return CheckCursorFeature(tx.Clauses(clause.Locking{Strength: "SHARE"}), organizationID)
}

// CheckCursorFeature also supports read-only automation previews.
func CheckCursorFeature(tx *gorm.DB, organizationID uuid.UUID) error {
	enabled, err := CursorSubscriptionAvailable(tx, organizationID)
	if err != nil {
		return err
	}
	if !enabled {
		return ErrCursorFeatureDisabled
	}
	return nil
}

// CursorSubscriptionAvailable allows access without opt-in when the installation has no hosted default.
func CursorSubscriptionAvailable(tx *gorm.DB, organizationID uuid.UUID) (bool, error) {
	return cursorSubscriptionAvailable(tx, organizationID, nil)
}

// ActiveCursorMember locks account, organization, then membership to match
// account deletion and member removal. Account blocking locks the account first.
// Call inside a transaction; the membership lock also serializes first starts.
func ActiveCursorMember(tx *gorm.DB, organizationID, userID uuid.UUID) (*User, error) {
	return activeCursorMember(tx, organizationID, userID, "UPDATE")
}

// CheckCursorMemberForRead checks member and account eligibility without row locks.
// The caller must also check the organization in the same read snapshot.
func CheckCursorMemberForRead(tx *gorm.DB, organizationID, userID uuid.UUID) error {
	_, err := activeCursorMember(tx, organizationID, userID, "")
	return err
}

// CheckCursorAccountForRead checks the account of a member loaded in this read snapshot.
func (u *User) CheckCursorAccountForRead(tx *gorm.DB) error {
	if !u.IsHuman() {
		return ErrCursorMemberIneligible
	}
	_, err := cursorMemberAccount(tx, u.AccountID, false)
	return err
}

// ReadCursorConnectionForMember reads the current member, account, organization,
// and connection in one snapshot. Connection status remains visible when the
// feature is disabled, but only to an eligible member.
func ReadCursorConnectionForMember(db *gorm.DB, organizationID, userID uuid.UUID, defaultModel *DefaultHostedLLMModel) (*CursorConnection, bool, error) {
	var connection *CursorConnection
	var enabled bool
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := CheckCursorMemberForRead(tx, organizationID, userID); err != nil {
			return err
		}
		var err error
		enabled, err = cursorSubscriptionAvailable(tx, organizationID, defaultModel)
		if err != nil {
			return err
		}
		connection, err = FindCursorConnection(tx, organizationID, userID)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return connection, enabled, err
}

func FindCursorConnection(tx *gorm.DB, organizationID, ownerID uuid.UUID) (*CursorConnection, error) {
	var connection CursorConnection
	err := tx.Where("organization_id = ? AND owner_user_id = ?", organizationID, ownerID).First(&connection).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &connection, err
}

func BeginCursorLogin(tx *gorm.DB, organizationID, ownerID uuid.UUID, now time.Time) (*CursorConnection, bool, error) {
	return BeginCursorLoginWithAttemptID(tx, organizationID, ownerID, uuid.Nil, now)
}

func BeginCursorLoginWithAttemptID(tx *gorm.DB, organizationID, ownerID, attempt uuid.UUID, now time.Time) (*CursorConnection, bool, error) {
	var connection *CursorConnection
	started := false
	err := tx.Transaction(func(tx *gorm.DB) error {
		if _, err := ActiveCursorMember(tx, organizationID, ownerID); err != nil {
			return err
		}
		if err := RequireCursorAdmission(tx, organizationID); err != nil {
			return err
		}
		var err error
		connection, err = FindCursorConnection(tx.Clauses(clause.Locking{Strength: "UPDATE"}), organizationID, ownerID)
		if err != nil {
			return err
		}
		pending := connection.Pending(now)
		if pending && *connection.AttemptID == attempt {
			return nil
		}
		if attempt == uuid.Nil {
			attempt, err = uuid.NewV7()
			if err != nil {
				return err
			}
		}
		dbNow, expires, err := cursorAttemptIDExpiry(tx, attempt)
		if err != nil || pending || connection.Status(now) == "ready" {
			return err
		}
		reserved, err := reserveCursorLoginAttemptID(tx, organizationID, ownerID, attempt, dbNow, expires)
		if err != nil || !reserved {
			return err
		}
		if connection == nil {
			connection = &CursorConnection{ID: uuid.New(), OrganizationID: organizationID, OwnerUserID: ownerID, CreatedAt: now, UpdatedAt: now}
			if err := tx.Create(connection).Error; err != nil {
				return err
			}
		}
		deadline := now.Add(CursorAttemptLifetime).Truncate(time.Microsecond)
		result := tx.Model(connection).Updates(map[string]any{"attempt_id": attempt, "attempt_expires_at": deadline, "login_url": "", "updated_at": now})
		if err := cursorWriteResult(result); err != nil {
			return err
		}
		connection.AttemptID, connection.AttemptExpiresAt, connection.LoginURL = &attempt, &deadline, ""
		connection.UpdatedAt = now
		started = true
		return nil
	})
	return connection, started, err
}

// ReserveCursorLoginAttemptID makes an ID single-use, even if Cancel arrives first.
// Call with the membership locked by ActiveCursorMember to serialize the storage limit.
func ReserveCursorLoginAttemptID(tx *gorm.DB, organizationID, ownerID, attemptID uuid.UUID) (bool, error) {
	now, expires, err := cursorAttemptIDExpiry(tx, attemptID)
	if err != nil {
		return false, err
	}
	return reserveCursorLoginAttemptID(tx, organizationID, ownerID, attemptID, now, expires)
}

func (c *CursorConnection) RecordLoginURL(tx *gorm.DB, loginURL string, now time.Time) error {
	uri, err := url.Parse(loginURL)
	if err != nil || len(loginURL) > 8192 || uri.Scheme != "https" || uri.Hostname() == "" || uri.User != nil {
		return errors.New("Grok Build returned an invalid sign-in URL")
	}
	return c.withAdmission(tx, func(tx *gorm.DB) error {
		return cursorWriteResult(c.liveAttempt(tx, now).Where("login_url = ''").Updates(map[string]any{"login_url": loginURL, "updated_at": cursorHeartbeatTime(now)}))
	})
}

func (c *CursorConnection) CompleteLogin(tx *gorm.DB, ciphertext []byte, expiresAt, now time.Time) error {
	if len(ciphertext) == 0 || !expiresAt.After(now) {
		return errors.New("Grok Build returned an unusable credential")
	}
	return c.withAdmission(tx, func(tx *gorm.DB) error {
		updates := cursorDisconnectUpdates(now)
		updates["credential_ciphertext"] = ciphertext
		updates["credential_expires_at"] = expiresAt
		return cursorWriteResult(c.liveAttempt(tx, now).Where("? > clock_timestamp()", expiresAt).Updates(updates))
	})
}

// RenewLogin extends the heartbeat only if the attempt still owns the login.
func (c *CursorConnection) RenewLogin(tx *gorm.DB, now time.Time) error {
	return c.withAdmission(tx, func(tx *gorm.DB) error {
		return cursorWriteResult(c.liveAttempt(tx, now).Update("updated_at", cursorHeartbeatTime(now)))
	})
}

func (c *CursorConnection) EndLogin(tx *gorm.DB, now time.Time) error {
	return cursorWriteResult(c.attemptQuery(tx).Updates(map[string]any{
		"attempt_id": nil, "attempt_expires_at": nil, "login_url": "", "updated_at": now,
	}))
}

func (c *CursorConnection) CancelLogin(tx *gorm.DB, now time.Time) error {
	return cursorWriteResult(tx.Model(&CursorConnection{}).Where("id = ? AND organization_id = ? AND owner_user_id = ?", c.ID, c.OrganizationID, c.OwnerUserID).
		Updates(map[string]any{"attempt_id": nil, "attempt_expires_at": nil, "login_url": "", "updated_at": now}))
}

func (c *CursorConnection) Disconnect(tx *gorm.DB, now time.Time) error {
	return cursorWriteResult(tx.Model(&CursorConnection{}).Where("id = ? AND organization_id = ? AND owner_user_id = ?", c.ID, c.OrganizationID, c.OwnerUserID).
		Updates(cursorDisconnectUpdates(now)))
}

func (u *User) RevokeCursorConnection(tx *gorm.DB, now time.Time) error {
	return tx.Model(&CursorConnection{}).Where("organization_id = ? AND owner_user_id = ?", u.OrganizationID, u.ID).Updates(cursorDisconnectUpdates(now)).Error
}

func cursorSubscriptionAvailable(tx *gorm.DB, organizationID uuid.UUID, defaultModel *DefaultHostedLLMModel) (bool, error) {
	enabled, err := OrganizationHasExperimentalFeatures(tx.Session(&gorm.Session{}), organizationID, features.FeatureCursor)
	if err != nil || enabled {
		return enabled, err
	}
	if defaultModel != nil {
		return !defaultModel.IsSet(), nil
	}
	hosted, err := GetInstallationDefaultHostedLLMModel(tx.Session(&gorm.Session{}))
	return err == nil && !hosted.IsSet(), err
}

func cursorAttemptIDExpiry(tx *gorm.DB, attemptID uuid.UUID) (time.Time, time.Time, error) {
	if attemptID.Version() != 7 || attemptID.Variant() != uuid.RFC4122 {
		return time.Time{}, time.Time{}, ErrCursorAttemptStale
	}
	var now time.Time
	if err := tx.Raw("SELECT clock_timestamp()").Row().Scan(&now); err != nil {
		return time.Time{}, time.Time{}, err
	}
	seconds, nanos := attemptID.Time().UnixTime()
	issued := time.Unix(seconds, nanos)
	expires := issued.Add(cursorAttemptIDMaxAge)
	if !expires.After(now) {
		return time.Time{}, time.Time{}, ErrCursorAttemptIDExpired
	}
	if issued.After(now.Add(cursorAttemptIDMaxSkew)) {
		return time.Time{}, time.Time{}, ErrCursorAttemptIDFuture
	}
	return now, expires, nil
}

func reserveCursorLoginAttemptID(tx *gorm.DB, organizationID, ownerID, attemptID uuid.UUID, now, expires time.Time) (bool, error) {
	// An expired UUIDv7 can no longer start a login, so its reservation is safe to remove.
	if err := tx.Exec(`DELETE FROM cursor_login_attempt_ids
		WHERE organization_id = ? AND owner_user_id = ? AND expires_at <= ?`, organizationID, ownerID, now).Error; err != nil {
		return false, err
	}
	var count int
	var matching bool
	if err := tx.Raw(`SELECT count(*), COALESCE(bool_or(attempt_id = ?), false)
		FROM cursor_login_attempt_ids WHERE organization_id = ? AND owner_user_id = ?`,
		attemptID, organizationID, ownerID).Row().Scan(&count, &matching); err != nil {
		return false, err
	}
	if matching {
		return false, nil
	}
	if count >= cursorAttemptIDLimit {
		return false, ErrCursorAttemptIDLimit
	}
	result := tx.Exec(`INSERT INTO cursor_login_attempt_ids (organization_id, owner_user_id, attempt_id, expires_at)
		VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, organizationID, ownerID, attemptID, expires)
	return result.RowsAffected == 1, result.Error
}

func activeCursorMember(tx *gorm.DB, organizationID, userID uuid.UUID, memberLock string) (*User, error) {
	var snapshot User
	err := tx.Where("organization_id = ? AND id = ? AND type = ?", organizationID, userID, UserTypeHuman).First(&snapshot).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCursorMemberIneligible
	}
	if err != nil {
		return nil, err
	}
	account, err := cursorMemberAccount(tx, snapshot.AccountID, memberLock != "")
	if err != nil {
		return nil, err
	}
	if memberLock == "" {
		return &snapshot, nil
	}
	if _, err := FindOrganizationByIDInTransaction(tx.Clauses(clause.Locking{Strength: "SHARE"}), organizationID.String()); err != nil {
		return nil, err
	}
	var member User
	err = tx.Clauses(clause.Locking{Strength: memberLock}).
		Where("organization_id = ? AND id = ? AND type = ? AND account_id = ?", organizationID, userID, UserTypeHuman, account.ID).First(&member).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCursorMemberIneligible
	}
	if err != nil {
		return nil, err
	}
	return &member, nil
}

func cursorMemberAccount(tx *gorm.DB, accountID *uuid.UUID, lock bool) (*Account, error) {
	if accountID == nil {
		return nil, ErrCursorMemberIneligible
	}
	var account Account
	query := tx.Where("id = ? AND blocked_at IS NULL AND (suspended_until IS NULL OR suspended_until <= NOW())", accountID)
	if lock {
		query = query.Clauses(clause.Locking{Strength: "SHARE"})
	}
	err := query.First(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCursorMemberIneligible
	}
	return &account, err
}

func (c *CursorConnection) withAdmission(tx *gorm.DB, apply func(*gorm.DB) error) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		if _, err := ActiveCursorMember(tx, c.OrganizationID, c.OwnerUserID); err != nil {
			return err
		}
		if err := RequireCursorAdmission(tx, c.OrganizationID); err != nil {
			return err
		}
		return apply(tx)
	})
}

func (c *CursorConnection) attemptQuery(tx *gorm.DB) *gorm.DB {
	return tx.Model(&CursorConnection{}).
		Where("id = ? AND organization_id = ? AND owner_user_id = ? AND attempt_id = ? AND attempt_expires_at = ?", c.ID, c.OrganizationID, c.OwnerUserID, c.AttemptID, c.AttemptExpiresAt)
}

func (c *CursorConnection) liveAttempt(tx *gorm.DB, now time.Time) *gorm.DB {
	return c.attemptQuery(tx).
		Where("attempt_expires_at > GREATEST(?, clock_timestamp())", now).
		Where("updated_at > GREATEST(?, clock_timestamp() - (? * interval '1 second'))",
			now.Add(-cursorHeartbeatTimeout), cursorHeartbeatTimeout.Seconds())
}

func cursorHeartbeatTime(now time.Time) clause.Expr {
	return gorm.Expr("GREATEST(?, clock_timestamp(), updated_at)", now)
}

func cursorWriteResult(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrCursorAttemptStale
	}
	return nil
}

func cursorDisconnectUpdates(now time.Time) map[string]any {
	// Fence old results immediately, but let the previous lease expire before a new request.
	return map[string]any{
		"credential_ciphertext": nil, "credential_expires_at": nil, "attempt_id": nil, "attempt_expires_at": nil, "login_url": "", "updated_at": now,
		"catalog_models": nil, "catalog_observed_at": nil, "catalog_refresh_id": nil, "catalog_retry_at": nil,
		"plan_used_percent": nil, "grok_models_used_percent": nil, "other_models_used_percent": nil, "model_usage_observed_at": nil,
		"plan_period_end": nil, "usage_observed_at": nil, "usage_credential_version": nil,
	}
}
