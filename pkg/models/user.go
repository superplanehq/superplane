package models

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/utils"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const apiKeyNameUniqueConstraint = "unique_api_key_in_organization"

var ErrAPIKeyNameAlreadyExists = errors.New("API key name already exists")

var ErrManagedServiceCredentials = errors.New("managed service users cannot hold credentials")

type User struct {
	ID                    uuid.UUID `gorm:"type:uuid;primary_key;default:gen_random_uuid()"`
	OrganizationID        uuid.UUID
	AccountID             *uuid.UUID
	Account               *Account `gorm:"foreignKey:AccountID"`
	Email                 *string
	Name                  string
	Type                  string
	Description           *string
	CreatedBy             *uuid.UUID
	TokenHash             string
	APIKeyExpiresAt       *time.Time                  `gorm:"column:api_key_expires_at"`
	APIKeyCanvasIDs       datatypes.JSONSlice[string] `gorm:"column:api_key_canvas_ids"`
	IsOwner               bool
	ProvisionedBy         *string
	MCPCredentialsVersion int64
	CreatedAt             time.Time
	UpdatedAt             time.Time
	DeletedAt             gorm.DeletedAt
}

func (u *User) IsAPIKey() bool {
	return u.Type == UserTypeAPIKey
}

func (u *User) IsHuman() bool {
	return u.Type == UserTypeHuman
}

func (u *User) IsManagedService() bool {
	return u.Type == UserTypeManagedService
}

func (u *User) IsExpiredAPIKey() bool {
	return u.IsAPIKey() && u.APIKeyExpiresAt != nil && !time.Now().Before(*u.APIKeyExpiresAt)
}

func (u *User) HasAPIKeyCanvasScope() bool {
	return u.IsAPIKey() && len(u.APIKeyCanvasIDs) > 0
}

func MapAPIKeyNameUniqueConstraintError(err error) error {
	if err == nil {
		return nil
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == apiKeyNameUniqueConstraint {
		return ErrAPIKeyNameAlreadyExists
	}

	return err
}

func (u *User) GetEmail() string {
	if u.Email != nil {
		return *u.Email
	}
	return ""
}

func (u *User) Delete() error {
	return u.SoftDelete(database.Conn(), time.Now(), "")
}

func (u *User) SoftDelete(tx *gorm.DB, now time.Time, tombstoneEmail string) error {
	updates := map[string]any{
		"deleted_at": now,
		"updated_at": now,
		"token_hash": nil,
	}
	if tombstoneEmail != "" {
		updates["email"] = tombstoneEmail
	}

	return tx.Transaction(func(tx *gorm.DB) error {
		if err := tx.Unscoped().Model(u).Updates(updates).Error; err != nil {
			return err
		}

		if err := u.RevokeCodexConnections(tx, now); err != nil {
			return err
		}
		if err := u.RevokeCursorConnection(tx, now); err != nil {
			return err
		}

		if err := u.RevokeClaudeConnections(tx, now); err != nil {
			return err
		}

		return tx.Where("user_id = ?", u.ID).Delete(&UserAPIToken{}).Error
	})
}

func (u *User) Restore() error {
	return u.RestoreInTransaction(database.Conn())
}

func (u *User) RestoreInTransaction(tx *gorm.DB) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		var current User
		if err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, "id = ?", u.ID).Error; err != nil {
			return err
		}
		if !current.DeletedAt.Valid {
			return nil
		}
		if current.IsHuman() {
			if err := current.RevokeMCPCredentials(tx); err != nil {
				return err
			}
		}
		return tx.Unscoped().Model(u).Update("deleted_at", nil).Error
	})
}

// RevokeMCPCredentials invalidates issued tokens and deletes grants on the caller's transaction.
func (u *User) RevokeMCPCredentials(tx *gorm.DB) error {
	result := tx.Unscoped().Model(&User{}).
		Where("id = ? AND organization_id = ?", u.ID, u.OrganizationID).
		UpdateColumn("mcp_credentials_version", gorm.Expr("mcp_credentials_version + 1"))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return deleteMCPOAuthCredentialsForMember(tx, u.OrganizationID, u.ID)
}

func (u *User) SetProvisionedBy(tx *gorm.DB, provisionedBy string) error {
	u.ProvisionedBy = &provisionedBy
	return tx.Model(u).Update("provisioned_by", provisionedBy).Error
}

func PreloadRemovedMember(db *gorm.DB) *gorm.DB {
	return db.Unscoped().Preload("Account", func(tx *gorm.DB) *gorm.DB { return tx.Unscoped() })
}

func FindCredentialAccount(tx *gorm.DB, userID uuid.UUID) (*Account, error) {
	var account Account
	err := tx.Where("id IN (?)", credentialOwnerQuery(tx, userID).Select("account_id")).First(&account).Error
	return &account, err
}

// LockCredentialAccount returns the human owner's user ID and serializes
// issuance with account suspension. Call it before taking the organization lock.
func LockCredentialAccount(tx *gorm.DB, userID uuid.UUID) (uuid.UUID, error) {
	var owner User
	if err := credentialOwnerQuery(tx, userID).Select("id", "account_id").First(&owner).Error; err != nil {
		return uuid.Nil, err
	}
	account, err := LockAccount(tx, *owner.AccountID)
	if err != nil {
		return uuid.Nil, err
	}
	if account.IsBlocked() {
		return uuid.Nil, ErrAccountBlocked
	}
	return owner.ID, nil
}

// Include removed memberships and intermediate keys. UNION stops cycles.
func credentialOwnerQuery(tx *gorm.DB, userID uuid.UUID) *gorm.DB {
	return tx.Unscoped().Model(&User{}).Where(`id IN (
		WITH RECURSIVE owners AS (
			SELECT id, organization_id, account_id, created_by, type FROM users WHERE id = ?
			UNION
			SELECT u.id, u.organization_id, u.account_id, u.created_by, u.type FROM users u
			JOIN owners o ON u.id = o.created_by AND u.organization_id = o.organization_id
			WHERE o.type = ?
		)
		SELECT id FROM owners WHERE type = ? AND account_id IS NOT NULL
	)`, userID, UserTypeAPIKey, UserTypeHuman)
}

func (u *User) UpdateTokenHash(tx *gorm.DB, tokenHash string) error {
	if u.IsManagedService() {
		return ErrManagedServiceCredentials
	}
	return tx.Transaction(func(tx *gorm.DB) error {
		if _, err := LockOrganization(tx, u.OrganizationID); err != nil {
			return err
		}
		result := tx.Model(u).Where("id = ? AND organization_id = ?", u.ID, u.OrganizationID).Update("token_hash", tokenHash)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}

// ClearTokenHashesForAccountInTransaction wipes the API token hash on every
// user that belongs to the given account. Combined with bumping the account's
// password_changed_at, this ensures that no previously issued credential
// (cookie, scoped JWT, or API token) keeps working after a password change.
func ClearTokenHashesForAccountInTransaction(tx *gorm.DB, accountID uuid.UUID) error {
	return tx.Model(&User{}).
		Where("account_id = ?", accountID).
		Updates(map[string]any{
			"token_hash": "",
			"updated_at": time.Now(),
		}).
		Error
}

// ClearAPIKeyTokenHashesCreatedByAccount also revokes keys created by other keys.
func ClearAPIKeyTokenHashesCreatedByAccount(tx *gorm.DB, accountID uuid.UUID) error {
	return tx.Unscoped().Model(&User{}).
		Where("type = ?", UserTypeAPIKey).
		Where(`id IN (
			WITH RECURSIVE owned(id) AS (
				SELECT id FROM users WHERE account_id = ?
				UNION
				SELECT u.id FROM users u JOIN owned ON u.created_by = owned.id WHERE u.type = ?
			)
			SELECT id FROM owned
		)`, accountID, UserTypeAPIKey).
		Updates(map[string]any{
			"token_hash": "",
			"updated_at": time.Now(),
		}).
		Error
}

func CreateUser(orgID, accountID uuid.UUID, email, name string) (*User, error) {
	return CreateUserInTransaction(database.Conn(), orgID, accountID, email, name)
}

func CreateUserInTransaction(tx *gorm.DB, orgID, accountID uuid.UUID, email, name string) (*User, error) {
	normalizedEmail := utils.NormalizeEmail(email)
	user := &User{
		OrganizationID: orgID,
		AccountID:      &accountID,
		Email:          &normalizedEmail,
		Name:           name,
		Type:           UserTypeHuman,
	}

	err := tx.Create(user).Error
	if err != nil {
		return nil, err
	}

	return user, nil
}

func CreateAPIKey(tx *gorm.DB, orgID uuid.UUID, name string, description *string, createdBy uuid.UUID, expiresAt *time.Time, canvasIDs []string) (*User, error) {
	user := &User{
		OrganizationID:  orgID,
		Name:            name,
		Type:            UserTypeAPIKey,
		Description:     description,
		CreatedBy:       &createdBy,
		APIKeyExpiresAt: expiresAt,
		APIKeyCanvasIDs: datatypes.NewJSONSlice(canvasIDs),
	}

	err := tx.Create(user).Error
	if err != nil {
		return nil, err
	}

	return user, nil
}

// The source row owns this actor. It has no account, credentials, or roles.
func CreateFactoryConfigurationServiceActor(tx *gorm.DB, organizationID, factoryID uuid.UUID) (*User, error) {
	actor := &User{
		ID:             uuid.New(),
		OrganizationID: organizationID,
		Name:           "Workspace configuration sync " + factoryID.String(),
		Type:           UserTypeManagedService,
	}
	if err := tx.Create(actor).Error; err != nil {
		return nil, err
	}
	return actor, nil
}

func FindAPIKeysByOrganization(db *gorm.DB, orgID string) ([]User, error) {
	var users []User

	err := db.
		Where("organization_id = ?", orgID).
		Where("type = ?", UserTypeAPIKey).
		Find(&users).
		Error

	return users, err
}

func FindUsersByIDsInOrganization(db *gorm.DB, orgID string, ids []string) ([]User, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	var users []User
	err := db.Unscoped().
		Where("organization_id = ?", orgID).
		Where("id IN ?", ids).
		Find(&users).
		Error

	return users, err
}

func FindUnscopedUsersByIDs(tx *gorm.DB, ids []uuid.UUID) ([]User, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	var users []User
	err := PreloadRemovedMember(tx).Where("id IN ?", ids).Find(&users).Error
	return users, err
}

func FindUsersByIDs(ids []string) ([]User, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	var users []User
	err := database.Conn().
		Where("id IN ?", ids).
		Find(&users).Error

	return users, err
}

func FindHumanUsersByIDs(ids []string) ([]User, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	var users []User
	err := database.Conn().
		Where("id IN ?", ids).
		Where("type = ?", UserTypeHuman).
		Find(&users).Error

	return users, err
}

// NOTE: this method returns soft deleted users too.
// Make sure you really need to use it this one,
// and not FindActiveUserByID instead.
func FindMaybeDeletedUserByID(orgID, id string) (*User, error) {
	return FindMaybeDeletedUserByIDInTransaction(database.Conn(), orgID, id)
}

func FindMaybeDeletedUserByIDInTransaction(tx *gorm.DB, orgID, id string) (*User, error) {
	var user User

	err := tx.Unscoped().
		Where("id = ?", id).
		Where("organization_id = ?", orgID).
		First(&user).
		Error

	return &user, err
}

func ListAllActiveUsersInOrganization(orgID string) ([]User, error) {
	var users []User
	err := database.Conn().
		Where("organization_id = ?", orgID).
		Where("type = ?", UserTypeHuman).
		Find(&users).
		Error

	if err != nil {
		return nil, err
	}

	return users, nil
}

func ListActiveUsersByOrganization(orgID, search string, limit, offset int) ([]User, int64, error) {
	query := database.Conn().
		Where("organization_id = ?", orgID).
		Where("type = ?", UserTypeHuman)

	if search != "" {
		query = query.Where("name ILIKE ? OR email ILIKE ?", "%"+search+"%", "%"+search+"%")
	}

	var total int64
	if err := query.Model(&User{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if limit > 0 {
		query = query.Limit(limit)
	}

	if offset > 0 {
		query = query.Offset(offset)
	}

	var users []User
	if err := query.Order("name ASC").Find(&users).Error; err != nil {
		return nil, 0, err
	}

	return users, total, nil
}

func ListActiveUsersByID(orgID string, ids []string) ([]User, error) {
	return ListActiveUsersByIDInTransaction(database.Conn(), orgID, ids)
}

func ListActiveUsersByIDInTransaction(tx *gorm.DB, orgID string, ids []string) ([]User, error) {
	var users []User

	err := tx.
		Where("id IN ?", ids).
		Where("organization_id = ?", orgID).
		Find(&users).
		Error

	return users, err
}

func FindActiveUserByID(orgID, id string) (*User, error) {
	return FindActiveUserByIDInTransaction(database.Conn(), orgID, id)
}

func FindActiveUserByIDInTransaction(tx *gorm.DB, orgID, id string) (*User, error) {
	var user User

	err := tx.
		Where("id = ?", id).
		Where("organization_id = ?", orgID).
		First(&user).
		Error

	return &user, err
}

// FindActiveUserByIDAnyOrg loads an active user by ID without scoping to an
// organization. Used by the personal API token auth path, which resolves a
// user from a token hash before the request's organization is known.
func FindActiveUserByIDAnyOrg(tx *gorm.DB, id uuid.UUID) (*User, error) {
	var user User

	err := tx.
		Where("id = ?", id).
		First(&user).
		Error
	if err != nil {
		return nil, err
	}

	return &user, nil
}

func ListActiveHumanUsersForAccount(tx *gorm.DB, accountID uuid.UUID) ([]User, error) {
	var users []User
	err := tx.
		Where("account_id = ?", accountID).
		Where("type = ?", UserTypeHuman).
		Find(&users).
		Error
	return users, err
}

// FindActiveHumanUserByAccountAndOrganization relies on GORM's soft-delete scope.
// Do not pass an unscoped transaction.
func FindActiveHumanUserByAccountAndOrganization(tx *gorm.DB, orgID, accountID uuid.UUID) (*User, error) {
	var user User

	err := tx.
		Where("organization_id = ?", orgID).
		Where("account_id = ?", accountID).
		Where("type = ?", UserTypeHuman).
		First(&user).
		Error

	return &user, err
}

func FindActiveUserByEmail(orgID, email string) (*User, error) {
	return FindActiveUserByEmailInTransaction(database.Conn(), orgID, email)
}

func FindActiveUserByEmailInTransaction(tx *gorm.DB, orgID, email string) (*User, error) {
	var user User

	err := tx.
		Where("organization_id = ?", orgID).
		Where("email = ?", utils.NormalizeEmail(email)).
		First(&user).
		Error

	return &user, err
}

func FindMaybeDeletedUserByEmail(orgID, email string) (*User, error) {
	var user User

	err := database.Conn().Unscoped().
		Where("organization_id = ?", orgID).
		Where("email = ?", utils.NormalizeEmail(email)).
		First(&user).
		Error

	return &user, err
}

func FindMaybeDeletedUserByEmailInTransaction(tx *gorm.DB, orgID, email string) (*User, error) {
	var user User

	err := tx.Unscoped().
		Where("organization_id = ?", orgID).
		Where("email = ?", utils.NormalizeEmail(email)).
		First(&user).
		Error

	return &user, err
}

func FindActiveUserByTokenHash(tokenHash string) (*User, error) {
	return FindActiveUserByTokenHashInTransaction(database.Conn(), tokenHash)
}

func FindActiveUserByTokenHashInTransaction(tx *gorm.DB, tokenHash string) (*User, error) {
	if tokenHash == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var user User

	err := tx.
		Where("token_hash = ?", tokenHash).
		Where("type <> ?", UserTypeManagedService).
		First(&user).
		Error

	return &user, err
}

func FindMaybeDeletedUsersByIDs(tx *gorm.DB, ids []uuid.UUID) ([]User, error) {
	if len(ids) == 0 {
		return []User{}, nil
	}

	var users []User
	err := tx.Unscoped().
		Where("id IN ?", ids).
		Find(&users).
		Error
	if err != nil {
		return nil, err
	}

	return users, nil
}

func FindOrganizationsForAccount(email string) ([]Organization, error) {
	var organizations []Organization

	err := database.Conn().
		Table("organizations").
		Joins("JOIN users ON organizations.id = users.organization_id").
		Where("users.email = ?", utils.NormalizeEmail(email)).
		Where("users.deleted_at IS NULL").
		Where("organizations.deleted_at IS NULL").
		Order("organizations.created_at DESC").
		Find(&organizations).
		Error

	return organizations, err
}

func CountActiveUsersByOrganizationIDs(orgIDs []string) (map[string]int64, error) {
	counts := make(map[string]int64)
	if len(orgIDs) == 0 {
		return counts, nil
	}

	type row struct {
		OrganizationID string
		Count          int64
	}

	var rows []row
	err := database.Conn().
		Table("users").
		Select("organization_id, COUNT(*) AS count").
		Where("deleted_at IS NULL").
		Where("type <> ?", UserTypeManagedService).
		Where("organization_id IN ?", orgIDs).
		Group("organization_id").
		Scan(&rows).
		Error
	if err != nil {
		return nil, err
	}

	for _, r := range rows {
		counts[r.OrganizationID] = r.Count
	}

	return counts, nil
}

func CountActiveHumanUsersByOrganization(tx *gorm.DB, orgID string) (int64, error) {
	var count int64
	err := tx.
		Model(&User{}).
		Where("organization_id = ?", orgID).
		Where("type = ?", UserTypeHuman).
		Count(&count).
		Error
	if err != nil {
		return 0, err
	}

	return count, nil
}

func CountOrganizationsByBillingAccount(tx *gorm.DB, accountID string) (int64, error) {
	subquery := tx.
		Table("users").
		Select("DISTINCT ON (organization_id) organization_id, account_id").
		Where("account_id IS NOT NULL").
		Where("type = ?", UserTypeHuman).
		Order("organization_id, created_at ASC")

	var count int64
	err := tx.
		Table("(?) AS first_human_users", subquery).
		Where("account_id = ?", accountID).
		Count(&count).
		Error
	if err != nil {
		return 0, err
	}

	return count, nil
}

func FindAnyUserByEmail(email string) (*User, error) {
	var user User

	err := database.Conn().
		Where("email = ?", utils.NormalizeEmail(email)).
		First(&user).
		Error

	return &user, err
}

func FindFirstHumanUserByOrganization(orgID string) (*User, error) {
	return FindFirstHumanUserByOrganizationInTransaction(database.Conn(), orgID)
}

func FindFirstHumanUserByOrganizationInTransaction(tx *gorm.DB, orgID string) (*User, error) {
	var user User

	err := tx.
		Where("organization_id = ?", orgID).
		Where("account_id IS NOT NULL").
		Where("type = ?", UserTypeHuman).
		Order("created_at ASC").
		First(&user).
		Error

	if err != nil {
		return nil, err
	}

	return &user, nil
}

func SetUserIsOwner(tx *gorm.DB, userID uuid.UUID, isOwner bool) error {
	return tx.Model(&User{}).Where("id = ?", userID).Update("is_owner", isOwner).Error
}

var ErrLastOrganizationOwner = errors.New("cannot remove the last organization owner")

func ListOrganizationOwners(tx *gorm.DB, orgID uuid.UUID) ([]User, error) {
	var users []User
	err := tx.
		Where("organization_id = ?", orgID).
		Where("is_owner = ?", true).
		Where("type = ?", UserTypeHuman).
		Order("id").
		Find(&users).
		Error
	if err != nil {
		return nil, err
	}
	return users, nil
}

func ListHumanUsersInOrganization(tx *gorm.DB, orgID uuid.UUID) ([]User, error) {
	var users []User
	err := tx.
		Where("organization_id = ?", orgID).
		Where("type = ?", UserTypeHuman).
		Order("id").
		Find(&users).
		Error
	if err != nil {
		return nil, err
	}
	return users, nil
}

func LockOrganizationOwners(tx *gorm.DB, orgID uuid.UUID) ([]User, error) {
	return ListOrganizationOwners(tx.Clauses(clause.Locking{Strength: "UPDATE"}), orgID)
}

func RefuseIfLastOrganizationOwner(tx *gorm.DB, orgID, userID uuid.UUID) error {
	owners, err := LockOrganizationOwners(tx, orgID)
	if err != nil {
		return err
	}

	if len(owners) > 1 {
		return nil
	}

	for i := range owners {
		if owners[i].ID == userID {
			return ErrLastOrganizationOwner
		}
	}

	return nil
}

func ListOrganizationOwnerIDs(tx *gorm.DB, orgID uuid.UUID) ([]string, error) {
	owners, err := ListOrganizationOwners(tx, orgID)
	if err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(owners))
	for i := range owners {
		ids = append(ids, owners[i].ID.String())
	}
	return ids, nil
}

type UserAccountProvider struct {
	AccountProvider
	UserID string
}

func FindUserAccountProviders(users []User) ([]UserAccountProvider, error) {
	userIDs := make([]string, len(users))
	for i, user := range users {
		userIDs[i] = user.ID.String()
	}

	var accountProviders []UserAccountProvider
	err := database.Conn().
		Table("users").
		Select("users.id as user_id, account_providers.*").
		Joins("inner join accounts on accounts.id = users.account_id").
		Joins("inner join account_providers on account_providers.account_id = accounts.id").
		Where("users.id IN (?)", userIDs).
		Find(&accountProviders).
		Error

	if err != nil {
		return nil, err
	}

	return accountProviders, nil
}

func clearTokenHashesForOrganization(tx *gorm.DB, orgID uuid.UUID) error {
	return tx.Unscoped().Model(&User{}).
		Where("organization_id = ?", orgID).
		Update("token_hash", "").
		Error
}
