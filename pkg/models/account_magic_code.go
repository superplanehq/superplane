package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AccountMagicCode struct {
	ID             uuid.UUID  `gorm:"type:uuid;primary_key;default:gen_random_uuid()"`
	Email          string     `gorm:"type:varchar(255);not null"`
	CodeHash       string     `gorm:"type:varchar(64);not null"`
	ExpiresAt      time.Time  `gorm:"not null"`
	UsedAt         *time.Time `gorm:"default:null"`
	VerifyAttempts int        `gorm:"not null;default:0"`
	CreatedAt      time.Time
}

func (AccountMagicCode) TableName() string {
	return "account_magic_codes"
}

func CreateAccountMagicCode(tx *gorm.DB, email, codeHash string, expiresAt time.Time) (*AccountMagicCode, error) {
	code := &AccountMagicCode{
		Email:     email,
		CodeHash:  codeHash,
		ExpiresAt: expiresAt.UTC(),
	}
	if err := tx.Create(code).Error; err != nil {
		return nil, err
	}
	return code, nil
}

func FindValidNumericMagicCode(tx *gorm.DB, email, codeHash string, maxVerifyAttempts int) (*AccountMagicCode, error) {
	var code AccountMagicCode
	err := activeMagicCodes(tx).
		Where("email = ? AND code_hash = ?", email, codeHash).
		Where("verify_attempts < ?", maxVerifyAttempts).
		First(&code).Error
	if err != nil {
		return nil, err
	}
	return &code, nil
}

func FindMagicCodeForLink(tx *gorm.DB, email, codeHash string, id uuid.UUID, issuedAt time.Time) (*AccountMagicCode, error) {
	query := tx.Where("email = ? AND code_hash = ?", email, codeHash)
	if id != uuid.Nil {
		var code AccountMagicCode
		if err := activeMagicCodes(query).First(&code, "id = ?", id).Error; err != nil {
			return nil, err
		}
		return &code, nil
	}

	// Legacy links were signed after insert. Their second-precision issue time
	// only gives an upper bound. Include used and expired rows to prevent rebinding.
	var candidates []AccountMagicCode
	if err := query.Where("created_at < ?", issuedAt.Add(time.Second)).Limit(2).Find(&candidates).Error; err != nil {
		return nil, err
	}
	if len(candidates) != 1 || candidates[0].UsedAt != nil || !candidates[0].ExpiresAt.After(time.Now()) {
		return nil, gorm.ErrRecordNotFound
	}
	return &candidates[0], nil
}

func CountRecentMagicCodes(tx *gorm.DB, email string, since time.Time) (int64, error) {
	var count int64
	err := tx.Model(&AccountMagicCode{}).
		Where("email = ? AND created_at > ?", email, since).
		Count(&count).Error
	return count, err
}

func (c *AccountMagicCode) ConsumeNumeric(tx *gorm.DB, maxVerifyAttempts int) (bool, error) {
	return c.consume(tx.Where("verify_attempts < ?", maxVerifyAttempts))
}

func (c *AccountMagicCode) ConsumeLink(tx *gorm.DB, linkExpiresAt time.Time) (bool, error) {
	return c.consume(tx.Where("clock_timestamp() < ?", linkExpiresAt))
}

// RecordFailedNumericAttempt advances every active, unlocked code for the
// address. When one reaches the limit, all of them reach the limit together.
func RecordFailedNumericAttempt(db *gorm.DB, email string, maxVerifyAttempts int) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var codes []AccountMagicCode
		err := activeMagicCodes(tx).
			Select("id", "verify_attempts").
			Where("email = ? AND verify_attempts < ?", email, maxVerifyAttempts).
			Order("id").Clauses(clause.Locking{Strength: "UPDATE"}).Find(&codes).Error
		if err != nil || len(codes) == 0 {
			return err
		}

		ids := make([]uuid.UUID, 0, len(codes))
		var attempts any = gorm.Expr("verify_attempts + 1")
		for _, code := range codes {
			ids = append(ids, code.ID)
			if code.VerifyAttempts == maxVerifyAttempts-1 {
				attempts = maxVerifyAttempts
			}
		}
		return activeMagicCodes(tx).Where("id IN ?", ids).Update("verify_attempts", attempts).Error
	})
}

func activeMagicCodes(tx *gorm.DB) *gorm.DB {
	return tx.Model(&AccountMagicCode{}).Where("used_at IS NULL AND expires_at > (clock_timestamp() AT TIME ZONE 'UTC')")
}

func (c *AccountMagicCode) consume(tx *gorm.DB) (bool, error) {
	result := activeMagicCodes(tx).Where("id = ?", c.ID).Update("used_at", gorm.Expr("clock_timestamp()"))
	return result.RowsAffected == 1, result.Error
}
