package models

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/features"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrCursorFeatureDisabled   = errors.New("Cursor Agent is disabled for this organization")
	ErrCursorOwnerRequired     = errors.New("assign one task owner before running Cursor")
	ErrCursorOwnerDisconnected = errors.New("the task owner must connect Cursor in Workspace Settings → Models")
)

const CursorLoginTimeout = 5 * time.Minute

type CursorConnection struct {
	UserID        uuid.UUID `gorm:"primaryKey"`
	AttemptID     uuid.UUID
	LoginURL      string
	KeyCiphertext []byte
	ExpiresAt     time.Time
}

func (c *CursorConnection) Status() string {
	if c == nil || !time.Now().Before(c.ExpiresAt) {
		return "disconnected"
	}
	if len(c.KeyCiphertext) == 0 {
		return "pending"
	}
	return "connected"
}

func (c *CursorConnection) APIKey(tx *gorm.DB, encryptor crypto.Encryptor) (string, error) {
	if c.Status() != "connected" {
		return "", ErrCursorOwnerDisconnected
	}
	if encryptor == nil {
		return "", errors.New("Cursor credential encryption is unavailable")
	}
	if scoped, ok := encryptor.(interface {
		ForDB(*gorm.DB) crypto.Encryptor
	}); ok {
		encryptor = scoped.ForDB(tx)
	}
	key, err := encryptor.Decrypt(tx.Statement.Context, c.KeyCiphertext, c.associatedData())
	if err == nil && len(key) == 0 {
		return "", ErrCursorOwnerDisconnected
	}
	return string(key), err
}

func FindCursorConnection(tx *gorm.DB, userID uuid.UUID) (*CursorConnection, error) {
	var c CursorConnection
	err := tx.Where("user_id = ?", userID).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &c, err
}

func BeginCursorLogin(tx *gorm.DB, orgID, userID uuid.UUID) (*CursorConnection, bool, error) {
	var c *CursorConnection
	var started bool
	err := tx.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND organization_id = ? AND type = ?", userID, orgID, UserTypeHuman).First(&user).Error; err != nil {
			return err
		}
		var err error
		c, err = FindCursorConnection(tx, userID)
		if err != nil || c.Status() != "disconnected" {
			return err
		}
		started = true
		c = &CursorConnection{UserID: userID, AttemptID: uuid.New(), ExpiresAt: time.Now().Add(CursorLoginTimeout)}
		return tx.Save(c).Error
	})
	return c, started, err
}

func (c *CursorConnection) SetLoginURL(tx *gorm.DB, loginURL string) error {
	result := c.pending(tx).Update("login_url", loginURL)
	if result.Error == nil && result.RowsAffected == 0 {
		return errors.New("Cursor sign-in expired")
	}
	return result.Error
}

func (c *CursorConnection) Complete(tx *gorm.DB, encryptor crypto.Encryptor, key string, expiresAt time.Time) error {
	if encryptor == nil || key == "" || !expiresAt.After(time.Now()) {
		return errors.New("Cursor returned an unusable credential")
	}
	ciphertext, err := encryptor.Encrypt(tx.Statement.Context, []byte(key), c.associatedData())
	if err != nil {
		return err
	}
	return c.pending(tx).Updates(map[string]any{
		"key_ciphertext": ciphertext, "expires_at": expiresAt, "login_url": "",
	}).Error
}

func (c *CursorConnection) EndLogin(tx *gorm.DB) error {
	return tx.Where("user_id = ? AND attempt_id = ? AND key_ciphertext IS NULL", c.UserID, c.AttemptID).Delete(&CursorConnection{}).Error
}

func (c *CursorConnection) pending(tx *gorm.DB) *gorm.DB {
	return tx.Model(&CursorConnection{}).Where("user_id = ? AND attempt_id = ? AND key_ciphertext IS NULL AND expires_at > ?", c.UserID, c.AttemptID, time.Now())
}

func (c *CursorConnection) associatedData() []byte {
	return []byte("cursor:" + c.UserID.String())
}

func DisconnectCursor(tx *gorm.DB, userID uuid.UUID) error {
	return tx.Where("user_id = ?", userID).Delete(&CursorConnection{}).Error
}

func RequireCursorAgentFeature(tx *gorm.DB, orgID uuid.UUID) error {
	enabled, err := OrganizationHasExperimentalFeatures(tx, orgID, features.FeatureCursorAgent)
	if err != nil {
		return err
	}
	if !enabled {
		return ErrCursorFeatureDisabled
	}
	return nil
}

func CursorConnectionForRun(tx *gorm.DB, orgID uuid.UUID, factoryID *uuid.UUID, runID uuid.UUID) (*CursorConnection, error) {
	if err := RequireCursorAgentFeature(tx, orgID); err != nil {
		return nil, err
	}
	if factoryID == nil {
		return nil, ErrCursorOwnerRequired
	}
	order, err := FindSubscriptionWorkOrderForRun(tx, orgID, *factoryID, runID)
	if errors.Is(err, ErrSubscriptionTaskAssociation) {
		return nil, ErrCursorOwnerRequired
	}
	if err != nil {
		return nil, err
	}
	owners := tx.Model(&FactoryWorkOrderAssignee{}).Where("work_order_id = ?", order.ID)
	// Read assignment and credential in one snapshot, including during reassignment.
	soleOwner := owners.Session(&gorm.Session{}).Select("(array_agg(user_id))[1]").Having("COUNT(*) = 1")
	var c CursorConnection
	err = tx.Model(&CursorConnection{}).
		Joins("JOIN users ON users.id = cursor_connections.user_id").
		Joins("LEFT JOIN accounts ON accounts.id = users.account_id").
		Where("users.organization_id = ? AND users.type = ? AND users.deleted_at IS NULL", orgID, UserTypeHuman).
		Where("accounts.blocked_at IS NULL AND accounts.deleted_at IS NULL").
		Where("cursor_connections.key_ciphertext IS NOT NULL AND cursor_connections.expires_at > ?", time.Now()).
		Where("cursor_connections.user_id = (?)", soleOwner).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		var count int64
		if err := owners.Count(&count).Error; err != nil {
			return nil, err
		}
		if count != 1 {
			return nil, ErrCursorOwnerRequired
		}
		return nil, ErrCursorOwnerDisconnected
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func CursorAPIKeyForRun(tx *gorm.DB, encryptor crypto.Encryptor, orgID uuid.UUID, factoryID *uuid.UUID, runID uuid.UUID) (string, error) {
	c, err := CursorConnectionForRun(tx, orgID, factoryID, runID)
	if err != nil {
		return "", err
	}
	return c.APIKey(tx, encryptor)
}
