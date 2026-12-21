package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	passwordLoginAttemptLimit = 5
	passwordLoginWindow       = 10 * time.Minute
	passwordLoginCleanupBatch = 20
)

type PasswordLoginAttempt struct {
	ID         string
	Generation uuid.UUID
	ExpiresAt  time.Time
}

// ReservePasswordLoginAttempt counts failed and pending attempts. A nil
// reservation with no error means that the caller must wait retryAfter seconds.
func ReservePasswordLoginAttempt(db *gorm.DB, id string) (reservation *PasswordLoginAttempt, retryAfter int, err error) {
	err = db.Transaction(func(tx *gorm.DB) error {
		var attempt PasswordLoginAttempt
		result := tx.Raw(`
			INSERT INTO password_login_attempts AS attempts (id, generation, expires_at, attempt_count)
			VALUES (?, gen_random_uuid(), statement_timestamp() + make_interval(secs => ?), 1)
			ON CONFLICT (id) DO UPDATE SET
				generation = CASE WHEN attempts.expires_at <= statement_timestamp() THEN excluded.generation ELSE attempts.generation END,
				expires_at = CASE WHEN attempts.expires_at <= statement_timestamp() THEN excluded.expires_at ELSE attempts.expires_at END,
				attempt_count = CASE WHEN attempts.expires_at <= statement_timestamp() THEN 1 ELSE attempts.attempt_count + 1 END
			WHERE attempts.expires_at <= statement_timestamp() OR attempts.attempt_count < ?
			RETURNING id, generation, expires_at
		`, id, passwordLoginWindow.Seconds(), passwordLoginAttemptLimit).Scan(&attempt)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 1 {
			reservation = &attempt
			return nil
		}
		// The upsert holds the row lock even when it does not update the row.
		return tx.Raw(`
			SELECT GREATEST(1, CEIL(EXTRACT(EPOCH FROM (expires_at - statement_timestamp()))))::integer
			FROM password_login_attempts WHERE id = ?
		`, id).Scan(&retryAfter).Error
	})
	return reservation, retryAfter, err
}

// Release returns just this attempt's slot. A completion from an older window
// cannot decrement the current window.
func (a *PasswordLoginAttempt) Release(db *gorm.DB) error {
	return db.Exec(`
		UPDATE password_login_attempts SET attempt_count = attempt_count - 1
		WHERE id = ? AND generation = ? AND attempt_count > 0
	`, a.ID, a.Generation).Error
}

func DeleteExpiredPasswordLoginAttempts(db *gorm.DB) error {
	return db.Exec(`
		DELETE FROM password_login_attempts WHERE id IN (
			SELECT id FROM password_login_attempts
			WHERE expires_at <= statement_timestamp()
			ORDER BY expires_at LIMIT ? FOR UPDATE SKIP LOCKED
		)
	`, passwordLoginCleanupBatch).Error
}
