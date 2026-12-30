package models

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/utils"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const AccountBlockedMessage = "Your account has been blocked. Please contact support."
const MaxAccountNameLength = 80

var ErrAccountBlocked = errors.New(AccountBlockedMessage)

type Account struct {
	ID                     uuid.UUID `gorm:"primary_key;default:uuid_generate_v4()"`
	Email                  string
	Name                   string
	InstallationAdmin      bool `gorm:"default:false"`
	PasswordChangedAt      *time.Time
	BlockedAt              *time.Time
	SuspendedUntil         *time.Time
	BannedAt               *time.Time
	WelcomeCreditGrantedAt *time.Time
	CreatedAt              *time.Time
	UpdatedAt              *time.Time
	DeletedAt              gorm.DeletedAt `gorm:"index"`
}

func (a *Account) HasReceivedWelcomeCredit() bool {
	return a != nil && a.WelcomeCreditGrantedAt != nil
}

func (a *Account) IsInstallationAdmin() bool {
	return a.InstallationAdmin
}

func (a *Account) IsBlocked() bool {
	return a != nil && (a.BlockedAt != nil || a.BannedAt != nil || (a.SuspendedUntil != nil && time.Now().Before(*a.SuspendedUntil)))
}

// IsSessionFresh reports whether a token issued at the given Unix timestamp
// is still valid relative to the most recent password change. Tokens issued
// strictly before PasswordChangedAt are considered stale.
func (a *Account) IsSessionFresh(issuedAt int64) bool {
	if a.PasswordChangedAt == nil {
		return true
	}

	return issuedAt >= a.PasswordChangedAt.Unix()
}

// PasswordVersion is the persisted credential version, independent of JWT iat.
func (a *Account) PasswordVersion() string {
	if a.PasswordChangedAt == nil {
		return "never"
	}
	return a.PasswordChangedAt.UTC().Truncate(time.Microsecond).Format("2006-01-02T15:04:05.000000Z")
}

// MarkPasswordChangedInTransaction stamps the password rotation time on the
// account. Used together with rotating the password hash and clearing API
// tokens to invalidate every existing session for the account.
func (a *Account) MarkPasswordChangedInTransaction(tx *gorm.DB, now time.Time) error {
	err := tx.Model(a).Update("password_changed_at", now).Error
	if err != nil {
		return err
	}

	a.PasswordChangedAt = &now
	return nil
}

func PromoteToInstallationAdmin(accountID string) error {
	return database.Conn().
		Model(&Account{}).
		Where("id = ?", accountID).
		Update("installation_admin", true).
		Error
}

func DemoteFromInstallationAdmin(accountID string) error {
	return database.Conn().
		Model(&Account{}).
		Where("id = ?", accountID).
		Update("installation_admin", false).
		Error
}

// Block marks the account blocked, invalidates sessions, and clears personal
// tokens plus org API keys created by the account's users.
func (a *Account) Block(tx *gorm.DB, now time.Time) error {
	if a == nil {
		return errors.New("account is required")
	}
	if a.BlockedAt != nil {
		return nil
	}
	return a.suspend(tx, now, nil)
}

func (a *Account) suspend(tx *gorm.DB, now time.Time, until *time.Time) error {
	var blocked *time.Time
	if until == nil {
		blocked = &now
	}
	// Keep the next-second cutoff for credentials that use whole seconds.
	cutoff := now.Truncate(time.Second).Add(time.Second)
	if a.PasswordChangedAt != nil && !cutoff.After(*a.PasswordChangedAt) {
		cutoff = a.PasswordChangedAt.Add(time.Microsecond)
	}
	if err := tx.Model(a).Updates(map[string]any{"blocked_at": blocked, "suspended_until": until, "password_changed_at": cutoff}).Error; err != nil {
		return err
	}
	a.BlockedAt, a.SuspendedUntil, a.PasswordChangedAt = blocked, until, &cutoff
	if err := DeleteMCPOAuthCredentialsForAccount(tx, a.ID); err != nil {
		return err
	}
	if err := tx.Model(&CLIDeviceSession{}).Where("account_id = ? AND state IN ?", a.ID, []string{CLIDeviceApproved, CLIDeviceRedeemed}).Updates(map[string]any{"state": CLIDeviceRevoked, "token_hash": nil}).Error; err != nil {
		return err
	}
	if err := ClearTokenHashesForAccountInTransaction(tx, a.ID); err != nil {
		return err
	}
	if err := ClearAPIKeyTokenHashesCreatedByAccount(tx, a.ID); err != nil {
		return err
	}
	return DeleteUserAPITokensForAccount(tx, a.ID)
}

// Unblock clears the blocked flag. Existing sessions remain invalid; the user
// must sign in again.
func (a *Account) Unblock(tx *gorm.DB) error {
	if a == nil {
		return errors.New("account is required")
	}
	if a.BannedAt != nil {
		return ErrAccountBanned
	}
	if !a.IsBlocked() {
		return nil
	}

	if err := tx.Where("account_id = ?", a.ID).Delete(&accountAbuseState{}).Error; err != nil {
		return err
	}
	err := tx.Model(a).Where("banned_at IS NULL").Updates(map[string]any{"blocked_at": nil, "suspended_until": nil}).Error
	if err != nil {
		return err
	}
	a.BlockedAt, a.SuspendedUntil = nil, nil
	return nil
}

func CreateAccount(name, email string) (*Account, error) {
	return CreateAccountInTransaction(database.Conn(), name, email)
}

func CreateAccountInTransaction(tx *gorm.DB, name, email string) (*Account, error) {
	account := &Account{Name: name, Email: utils.NormalizeEmail(email)}
	err := tx.Create(account).Error
	if err != nil {
		return nil, err
	}

	return account, nil
}

func ListAccounts(tx *gorm.DB, search string, limit, offset int, sortBy, sortDirection string, installationAdminsOnly bool) ([]Account, int64, error) {
	query := tx.Model(&Account{})

	if installationAdminsOnly {
		query = query.Where("installation_admin = ?", true)
	}

	if id, err := uuid.Parse(search); err == nil {
		query = query.Where("id = ?", id)
	} else if search != "" {
		query = query.Where("name ILIKE ? OR email ILIKE ?", "%"+search+"%", "%"+search+"%")
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if limit > 0 {
		query = query.Limit(limit)
	}

	if offset > 0 {
		query = query.Offset(offset)
	}

	orderClause := resolveOrderClause(sortBy, sortDirection, []string{"created_at", "name", "email"}, "created_at DESC")

	var accounts []Account
	if err := query.Order(orderClause).Find(&accounts).Error; err != nil {
		return nil, 0, err
	}

	return accounts, total, nil
}

func FindAccountByID(id string) (*Account, error) {
	var account Account

	err := database.Conn().
		Where("id = ?", id).
		First(&account).
		Error

	if err != nil {
		return nil, err
	}

	return &account, nil
}

func FindActiveAccount(tx *gorm.DB, id uuid.UUID) (*Account, error) {
	var account Account
	err := tx.First(&account, "id = ?", id).Error
	return &account, err
}

// LockAccount reloads an account that is not deleted and locks its row until
// the transaction ends. Flows that change memberships of an account take this
// lock before any organization lock. NO KEY UPDATE lets a member removal
// holding the organization lock complete its foreign key checks on the account.
func LockAccount(tx *gorm.DB, id uuid.UUID) (*Account, error) {
	var account Account
	err := tx.Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).Where("id = ?", id).First(&account).Error
	if err != nil {
		return nil, err
	}
	return &account, nil
}

// LockAccountByEmail uses the same lock as LockAccount for a normalized email.
// A missing account returns gorm.ErrRecordNotFound.
func LockAccountByEmail(tx *gorm.DB, email string) (*Account, error) {
	var account Account
	err := tx.Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).
		Where("email = ?", utils.NormalizeEmail(email)).
		First(&account).Error
	if err != nil {
		return nil, err
	}
	return &account, nil
}

func FindAccountByEmail(db *gorm.DB, email string) (*Account, error) {
	var account Account

	err := db.Where("email = ?", utils.NormalizeEmail(email)).
		First(&account).
		Error

	if err != nil {
		return nil, err
	}

	return &account, nil
}

func (a *Account) GetAccountProviders(tx *gorm.DB) ([]AccountProvider, error) {
	providers := []AccountProvider{}

	err := tx.
		Where("account_id = ?", a.ID).
		Find(&providers).
		Error

	if err != nil {
		return nil, err
	}

	return providers, nil
}

func (a *Account) GetAccountProvider(provider string) (*AccountProvider, error) {
	var account AccountProvider
	err := database.Conn().
		Where("account_id = ?", a.ID).
		Where("provider = ?", provider).
		First(&account).
		Error

	if err != nil {
		return nil, err
	}

	return &account, err
}

func (a *Account) FindAccountProviderByID(provider, providerID string) (*AccountProvider, error) {
	var account AccountProvider

	err := database.Conn().
		Where("account_id = ?", a.ID).
		Where("provider = ?", provider).
		Where("provider_id = ?", providerID).
		First(&account).
		Error

	if err != nil {
		return nil, err
	}

	return &account, nil
}

func FindAccountByProvider(tx *gorm.DB, provider, providerID string) (*Account, error) {
	var account Account
	err := tx.
		Joins("JOIN account_providers ON account_providers.account_id = accounts.id").
		Where("account_providers.provider = ?", provider).
		Where("account_providers.provider_id = ?", providerID).
		First(&account).
		Error
	if err != nil {
		return nil, err
	}

	return &account, nil
}

func CountActiveInstallationAdmins(tx *gorm.DB) (int64, error) {
	var count int64
	err := tx.Model(&Account{}).
		Where("installation_admin = ?", true).
		Where("blocked_at IS NULL AND (suspended_until IS NULL OR suspended_until <= NOW())").
		Count(&count).
		Error
	return count, err
}

func (a *Account) UpdateName(tx *gorm.DB, name string) error {
	err := tx.Model(a).Update("name", name).Error
	if err != nil {
		return err
	}

	err = tx.Model(&User{}).
		Where("account_id = ?", a.ID).
		Where("type = ?", UserTypeHuman).
		Where("deleted_at IS NULL").
		Update("name", name).
		Error
	if err != nil {
		return err
	}

	a.Name = name
	return nil
}

// FillMissingNames preserves names chosen before sign-in, including names
// on individual memberships. The caller must hold a transaction.
func (a *Account) FillMissingNames(tx *gorm.DB, fallback string) error {
	current, err := LockAccount(tx, a.ID)
	if err != nil {
		return err
	}
	if current.IsBlocked() {
		return ErrAccountBlocked
	}

	name := current.Name
	if strings.TrimSpace(name) == "" {
		name = strings.TrimSpace(fallback)
		if name == "" {
			return errors.New("missing account name")
		}
		if err := tx.Model(current).Update("name", name).Error; err != nil {
			return err
		}
	}

	err = tx.Model(&User{}).
		Where("account_id = ? AND type = ?", a.ID, UserTypeHuman).
		Where("deleted_at IS NULL").
		Where("(name IS NULL OR name ~ '^[[:space:]]*$')").
		Update("name", name).Error
	if err != nil {
		return err
	}
	a.Name = name
	return nil
}

func (a *Account) SignInEmails(tx *gorm.DB) ([]string, error) {
	emails := []string{}
	if a.Email != "" {
		emails = append(emails, utils.NormalizeEmail(a.Email))
	}

	providers, err := a.GetAccountProviders(tx)
	if err != nil {
		return nil, err
	}
	for _, provider := range providers {
		email := utils.NormalizeEmail(provider.Email)
		if email != "" && !slices.Contains(emails, email) {
			emails = append(emails, email)
		}
	}
	return emails, nil
}

func (a *Account) SetEmail(tx *gorm.DB, email string) error {
	normalized := utils.NormalizeEmail(email)
	if normalized == "" {
		return ErrAccountEmailNotFromSignInMethod
	}

	if err := a.ensurePasswordSignInEmail(tx); err != nil {
		return err
	}

	allowed, err := a.SignInEmails(tx)
	if err != nil {
		return err
	}
	if !slices.Contains(allowed, normalized) {
		return ErrAccountEmailNotFromSignInMethod
	}

	var other Account
	err = tx.Where("email = ?", normalized).Where("id <> ?", a.ID).First(&other).Error
	if err == nil {
		return ErrAccountEmailInUse
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	err = tx.Model(a).Update("email", normalized).Error
	if err != nil {
		return err
	}
	err = tx.Model(&User{}).
		Where("account_id = ?", a.ID).
		Where("type = ?", UserTypeHuman).
		Where("deleted_at IS NULL").
		Update("email", normalized).
		Error
	if err != nil {
		return err
	}

	a.Email = normalized
	return nil
}

func (a *Account) UpdateEmail(newEmail string) error {
	normalizedEmail := utils.NormalizeEmail(newEmail)
	originalEmail := a.Email

	err := database.Conn().Transaction(func(tx *gorm.DB) error {
		err := tx.Model(a).Update("email", normalizedEmail).Error
		if err != nil {
			return err
		}

		err = tx.Model(&User{}).
			Where("account_id = ?", a.ID).
			Update("email", normalizedEmail).Error
		if err != nil {
			return err
		}

		return nil
	})

	if err == nil {
		a.Email = normalizedEmail
		return nil
	}

	a.Email = originalEmail
	return err
}

func (a *Account) UpdateEmailForProvider(newEmail, provider, providerID string) error {
	normalizedEmail := utils.NormalizeEmail(newEmail)

	err := database.Conn().Transaction(func(tx *gorm.DB) error {

		err := tx.Model(a).Update("email", normalizedEmail).Error
		if err != nil {
			return err
		}

		err = tx.Model(&User{}).
			Where("account_id = ?", a.ID).
			Update("email", normalizedEmail).Error
		if err != nil {
			return err
		}

		err = tx.Model(&AccountProvider{}).
			Where("account_id = ? AND provider = ? AND provider_id = ?", a.ID, provider, providerID).
			Update("email", normalizedEmail).Error
		if err != nil {
			return err
		}

		return nil
	})

	if err == nil {
		a.Email = normalizedEmail
	}

	return err
}

func (a *Account) ensurePasswordSignInEmail(tx *gorm.DB) error {
	hasPassword, err := AccountHasPassword(tx, a.ID)
	if err != nil || !hasPassword {
		return err
	}

	email := utils.NormalizeEmail(a.Email)
	if email == "" {
		return nil
	}

	var existing AccountProvider
	err = tx.Where("account_id = ?", a.ID).Where("provider = ?", ProviderPassword).First(&existing).Error
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	return tx.Create(&AccountProvider{
		AccountID:  a.ID,
		Provider:   ProviderPassword,
		ProviderID: a.ID.String(),
		Email:      email,
		Name:       a.Name,
	}).Error
}
