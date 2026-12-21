package models

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/features"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ClaudeConnectionStatusPending           = "pending"
	ClaudeConnectionStatusReady             = "ready"
	ClaudeConnectionStatusReconnectRequired = "reconnect_required"
	ClaudeConnectionStatusDisconnected      = "disconnected"

	// ClaudeLoginTimeout bounds one `claude setup-token` sign-in task.
	ClaudeLoginTimeout = 15 * time.Minute
	// ClaudeTokenLifetime is the validity of a `claude setup-token` token.
	ClaudeTokenLifetime = 365 * 24 * time.Hour

	ClaudeCatalogLoadErrorMessage = "Claude Code could not load the available models. Reconnect Claude to try again."

	maxClaudeLoginErrorLength = 512

	// Window IDs of the Claude subscription usage limits.
	ClaudeUsageWindowFiveHour = "five_hour"
	ClaudeUsageWindowSevenDay = "seven_day"
)

var (
	ErrClaudeCodeBYOSDisabled      = newSubscriptionAdmissionError("Claude Code subscriptions are disabled for this organization")
	ErrClaudeConnectionNotFound    = newSubscriptionAdmissionError("Claude subscription connection not found")
	ErrClaudeConnectionNotEligible = newSubscriptionAdmissionError("Connect a Claude subscription as an active workspace member")
	ErrClaudeConnectionNotReady    = newSubscriptionAdmissionError("connect Claude before this task can run")
	ErrClaudeConnectionStale       = newSubscriptionAdmissionError("the Claude sign-in update is out of date")
	ErrClaudeConnectionUnavailable = newSubscriptionAdmissionError("Claude subscription requires factories access for this organization")
	ErrClaudeConnectionActive      = errors.New("Stop the running tasks before changing the Claude connection")
	ErrClaudeConnectionBusy        = errors.New("Claude sign-in is already in progress")
	ErrClaudeCodeNotExpected       = errors.New("Start Claude sign-in and open the sign-in link before you submit a code")
	// ErrClaudeSubscriptionOwner also matches ErrSubscriptionOwnerInvalid.
	ErrClaudeSubscriptionOwner = newSubscriptionAdmissionErrorKind("Select an active member with a connected Claude subscription in this workspace", ErrSubscriptionOwnerInvalid)
)

// FactoryClaudeConnection is one member's Claude subscription in an organization.
// TokenCiphertext and CodeCiphertext are bound to this row ID.
type FactoryClaudeConnection struct {
	ID                  uuid.UUID
	OrganizationID      uuid.UUID
	OwnerUserID         uuid.UUID
	Status              string
	ResumeStatus        string
	LoginGeneration     int64
	LoginAttempt        int32
	LoginTaskID         *uuid.UUID
	LoginStartedAt      *time.Time
	AuthorizeURL        string
	LoginError          string
	CodeCiphertext      []byte
	CodeSubmittedAt     *time.Time
	TokenCiphertext     []byte
	CredentialVersion   int64
	RevocationPendingAt *time.Time
	AccountLabel        string
	ConnectedAt         *time.Time
	ExpiresAt           *time.Time
	UsageWindows        datatypes.JSONSlice[ClaudeUsageWindow]
	AvailableModels     datatypes.JSONSlice[ClaudeModel]
	CatalogLoadedAt     *time.Time
	CatalogTaskID       *uuid.UUID
	UsageObservedAt     *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// ClaudeUsageWindow is one rate limit window of a Claude subscription.
type ClaudeUsageWindow struct {
	ID          string     `json:"id"`
	Label       string     `json:"label"`
	UsedPercent float64    `json:"usedPercent"`
	ResetsAt    *time.Time `json:"resetsAt,omitempty"`
}

// ClaudeModel is a model that a Claude subscription can use.
type ClaudeModel struct {
	ID                    string    `json:"id"`
	DisplayName           string    `json:"displayName"`
	ResolvedModel         string    `json:"resolvedModel,omitempty"`
	SupportedEffortLevels *[]string `json:"supportedEffortLevels,omitempty"` // Nil means the CLI did not report effort support.
}

func NewClaudeConnection(organizationID, ownerUserID uuid.UUID, now time.Time) *FactoryClaudeConnection {
	return &FactoryClaudeConnection{
		ID:             uuid.New(),
		OrganizationID: organizationID,
		OwnerUserID:    ownerUserID,
		Status:         ClaudeConnectionStatusDisconnected,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func (FactoryClaudeConnection) TableName() string {
	return "factory_claude_connections"
}

// HasUsableToken reports a stored, unexpired token. A reconnect that started
// from a working connection keeps the previous token usable until it finishes.
func (c *FactoryClaudeConnection) HasUsableToken(now time.Time) bool {
	if c == nil || c.RevocationPendingAt != nil || len(c.TokenCiphertext) == 0 || c.CredentialVersion < 1 {
		return false
	}
	if c.ExpiresAt != nil && !now.Before(*c.ExpiresAt) {
		return false
	}
	if c.Status == ClaudeConnectionStatusReady {
		return true
	}
	return c.Status == ClaudeConnectionStatusPending && c.ResumeStatus == ClaudeConnectionStatusReady
}

// LoginActive reports a sign-in task that still owns the connection.
func (c *FactoryClaudeConnection) LoginActive() bool {
	return c != nil && c.Status == ClaudeConnectionStatusPending && c.LoginTaskID != nil
}

// LoginExpired reports a sign-in that ran past its timeout.
func (c *FactoryClaudeConnection) LoginExpired(now time.Time) bool {
	return c.LoginActive() && c.LoginStartedAt != nil && now.After(c.LoginStartedAt.Add(ClaudeLoginTimeout))
}

// CodeSubmitted reports a code that the sign-in task has not read yet or is verifying.
func (c *FactoryClaudeConnection) CodeSubmitted() bool {
	return c != nil && c.Status == ClaudeConnectionStatusPending && c.CodeSubmittedAt != nil
}

// Expired reports a token past its lifetime.
func (c *FactoryClaudeConnection) Expired(now time.Time) bool {
	return c != nil && c.ExpiresAt != nil && len(c.TokenCiphertext) > 0 && !now.Before(*c.ExpiresAt)
}

// FinishCatalog keeps the previous snapshot if the lookup failed. The caller holds the connection lock.
func (c *FactoryClaudeConnection) FinishCatalog(tx *gorm.DB, available []ClaudeModel, now time.Time) error {
	updates := map[string]any{"catalog_task_id": nil, "login_error": ""}
	if available == nil {
		updates["login_error"] = ClaudeCatalogLoadErrorMessage
	} else {
		updates["available_models"] = datatypes.NewJSONSlice(available)
		updates["catalog_loaded_at"] = now
	}
	return tx.Model(c).Updates(updates).Error
}

func (c *FactoryClaudeConnection) StartCatalog(tx *gorm.DB, taskID uuid.UUID) error {
	if c.Status != ClaudeConnectionStatusReady || !c.HasUsableToken(time.Now()) {
		return ErrClaudeConnectionNotReady
	}
	return tx.Model(c).Updates(map[string]any{"catalog_task_id": taskID, "login_error": ""}).Error
}

// RecordUsage saves a usage snapshot for this credential version. A newer
// sign-in or a disconnect keeps its own, empty snapshot.
func (c *FactoryClaudeConnection) RecordUsage(tx *gorm.DB, windows []ClaudeUsageWindow, available []ClaudeModel, now time.Time) error {
	if available == nil {
		available = []ClaudeModel{}
	}
	updates := map[string]any{"available_models": datatypes.NewJSONSlice(available)}
	if len(windows) > 0 {
		updates["usage_windows"] = datatypes.NewJSONSlice(windows)
		updates["usage_observed_at"] = now
	}
	result := tx.Model(&FactoryClaudeConnection{}).
		Where("id = ? AND credential_version = ?", c.ID, c.CredentialVersion).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		c.AvailableModels = available
		if len(windows) > 0 {
			c.UsageWindows = windows
			c.UsageObservedAt = &now
		}
	}
	return nil
}

// ListReadyClaudeConnections returns the usable connections of active human
// members of the organization.
func ListReadyClaudeConnections(tx *gorm.DB, organizationID uuid.UUID, now time.Time) ([]FactoryClaudeConnection, error) {
	enabled, err := ClaudeSubscriptionAvailable(tx, organizationID)
	if err != nil || !enabled {
		return nil, err
	}
	var connections []FactoryClaudeConnection
	err = tx.Model(&FactoryClaudeConnection{}).Select("factory_claude_connections.*").
		Joins("JOIN users ON users.id = factory_claude_connections.owner_user_id AND users.organization_id = factory_claude_connections.organization_id").
		Where("factory_claude_connections.organization_id = ? AND users.deleted_at IS NULL AND users.type = ?", organizationID, UserTypeHuman).
		Where("(factory_claude_connections.status = ? OR (factory_claude_connections.status = ? AND resume_status = ?))",
			ClaudeConnectionStatusReady, ClaudeConnectionStatusPending, ClaudeConnectionStatusReady).
		Where("revocation_pending_at IS NULL AND credential_version > 0 AND octet_length(token_ciphertext) > 0").
		Where("expires_at IS NULL OR expires_at > ?", now).
		Order("factory_claude_connections.id").Find(&connections).Error
	return connections, err
}

func FindClaudeConnection(tx *gorm.DB, organizationID, ownerID uuid.UUID) (*FactoryClaudeConnection, error) {
	var connection FactoryClaudeConnection
	err := tx.Where("organization_id = ? AND owner_user_id = ?", organizationID, ownerID).First(&connection).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrClaudeConnectionNotFound
	}
	if err != nil {
		return nil, err
	}
	return &connection, nil
}

func LockClaudeConnection(tx *gorm.DB, organizationID, ownerID uuid.UUID) (*FactoryClaudeConnection, error) {
	return FindClaudeConnection(tx.Clauses(clause.Locking{Strength: "UPDATE"}), organizationID, ownerID)
}

// LockScopedClaudeConnection locks the connection named in a runner token.
func LockScopedClaudeConnection(tx *gorm.DB, organizationID, connectionID uuid.UUID) (*FactoryClaudeConnection, error) {
	return FindScopedClaudeConnection(tx.Clauses(clause.Locking{Strength: "UPDATE"}), organizationID, connectionID)
}

func FindScopedClaudeConnection(tx *gorm.DB, organizationID, connectionID uuid.UUID) (*FactoryClaudeConnection, error) {
	var connection FactoryClaudeConnection
	err := tx.Where("id = ? AND organization_id = ?", connectionID, organizationID).First(&connection).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrClaudeConnectionStale
	}
	if err != nil {
		return nil, err
	}
	return &connection, nil
}

// FindOrCreateClaudeConnection locks the member's connection and creates it when missing.
func FindOrCreateClaudeConnection(tx *gorm.DB, organizationID, ownerID uuid.UUID, now time.Time) (*FactoryClaudeConnection, error) {
	if err := RequireClaudeSubscriptionAccess(tx, organizationID); err != nil {
		return nil, err
	}
	connection, err := LockClaudeConnection(tx, organizationID, ownerID)
	if err == nil || !errors.Is(err, ErrClaudeConnectionNotFound) {
		return connection, err
	}
	err = tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "organization_id"}, {Name: "owner_user_id"}},
		DoNothing: true,
	}).Create(NewClaudeConnection(organizationID, ownerID, now)).Error
	if err != nil {
		return nil, err
	}
	return LockClaudeConnection(tx, organizationID, ownerID)
}

// ActiveClaudeMember requires an active human member of an organization with factories access.
func ActiveClaudeMember(tx *gorm.DB, organizationID, userID uuid.UUID) (*User, error) {
	if err := requireClaudeFactoriesAccess(tx, organizationID); err != nil {
		return nil, err
	}
	return ActiveClaudeConnectionOwner(tx, organizationID, userID)
}

// ActiveClaudeConnectionOwner also permits cleanup after Factories is disabled.
func ActiveClaudeConnectionOwner(tx *gorm.DB, organizationID, userID uuid.UUID) (*User, error) {
	user, err := ActiveCodexMember(tx, organizationID, userID)
	if errors.Is(err, ErrCodexConnectionNotEligible) {
		return nil, ErrClaudeConnectionNotEligible
	}
	return user, err
}

// BeginLogin holds the connection for a new `claude setup-token` task.
// The caller cancels a previous task returned in the result.
func (c *FactoryClaudeConnection) BeginLogin(tx *gorm.DB, taskID uuid.UUID, now time.Time) (*uuid.UUID, error) {
	if err := RequireClaudeSubscriptionAccess(tx, c.OrganizationID); err != nil {
		return nil, err
	}
	if err := c.requireIdle(tx); err != nil {
		return nil, err
	}
	previous := c.CatalogTaskID
	if c.LoginActive() {
		if !c.LoginExpired(now) && c.CodeSubmittedAt != nil {
			return nil, ErrClaudeConnectionBusy
		}
		// Copy the ID: the update below writes into the model fields.
		id := *c.LoginTaskID
		previous = &id
	}
	resume := c.Status
	if resume == ClaudeConnectionStatusPending {
		resume = c.ResumeStatus
	}
	if resume == "" {
		resume = ClaudeConnectionStatusDisconnected
	}
	generation := c.LoginGeneration + 1
	updates := map[string]any{
		"status":            ClaudeConnectionStatusPending,
		"resume_status":     resume,
		"login_generation":  generation,
		"login_attempt":     0,
		"catalog_task_id":   nil,
		"login_task_id":     taskID,
		"login_started_at":  now,
		"authorize_url":     "",
		"login_error":       "",
		"code_ciphertext":   nil,
		"code_submitted_at": nil,
		"updated_at":        now,
	}
	if err := tx.Model(c).Updates(updates).Error; err != nil {
		return nil, err
	}
	c.Status = ClaudeConnectionStatusPending
	c.ResumeStatus = resume
	c.LoginGeneration = generation
	c.LoginAttempt = 0
	c.CatalogTaskID = nil
	c.LoginTaskID = &taskID
	c.LoginStartedAt = &now
	c.AuthorizeURL = ""
	c.LoginError = ""
	c.CodeCiphertext = nil
	c.CodeSubmittedAt = nil
	c.UpdatedAt = now
	return previous, nil
}

// RequireLogin checks that a runner token belongs to the current sign-in task.
func (c *FactoryClaudeConnection) RequireLogin(tx *gorm.DB, taskID uuid.UUID, generation int64) error {
	if c.RevocationPendingAt != nil || !c.LoginActive() || *c.LoginTaskID != taskID || c.LoginGeneration != generation {
		return ErrClaudeConnectionStale
	}
	return RequireClaudeSubscriptionAccess(tx, c.OrganizationID)
}

// RecordAuthorizeURL shows a sign-in link to the member. After a rejected
// code, the CLI shows a new link and loginError tells the member why.
func (c *FactoryClaudeConnection) RecordAuthorizeURL(tx *gorm.DB, taskID uuid.UUID, generation int64, attempt int32, url, loginError string, now time.Time) error {
	if err := c.RequireLogin(tx, taskID, generation); err != nil {
		return err
	}
	// A progress retry can arrive after the member has already submitted a code.
	if attempt <= c.LoginAttempt {
		return nil
	}
	loginError = strings.TrimSpace(loginError)
	if loginError != "" {
		loginError = sanitizeClaudeLoginError(loginError)
	}
	updates := map[string]any{
		"login_attempt":     attempt,
		"authorize_url":     url,
		"login_error":       loginError,
		"code_ciphertext":   nil,
		"code_submitted_at": nil,
		"updated_at":        now,
	}
	if err := tx.Model(c).Updates(updates).Error; err != nil {
		return err
	}
	c.LoginAttempt = attempt
	c.AuthorizeURL = url
	c.LoginError = loginError
	c.CodeCiphertext = nil
	c.CodeSubmittedAt = nil
	c.UpdatedAt = now
	return nil
}

// SubmitCode stores the encrypted authorization code for the sign-in task.
// Each attempt accepts one code so delivery retries return the same code.
func (c *FactoryClaudeConnection) SubmitCode(tx *gorm.DB, ciphertext []byte, now time.Time) error {
	if err := RequireClaudeSubscriptionAccess(tx, c.OrganizationID); err != nil {
		return err
	}
	if !c.LoginActive() || c.AuthorizeURL == "" {
		return ErrClaudeCodeNotExpected
	}
	if c.CodeSubmitted() {
		return ErrClaudeConnectionBusy
	}
	updates := map[string]any{
		"code_ciphertext":   ciphertext,
		"code_submitted_at": now,
		"login_error":       "",
		"updated_at":        now,
	}
	if err := tx.Model(c).Updates(updates).Error; err != nil {
		return err
	}
	c.CodeCiphertext = ciphertext
	c.CodeSubmittedAt = &now
	c.LoginError = ""
	c.UpdatedAt = now
	return nil
}

// ReadCode leaves the code available to the sign-in task until it acknowledges receipt.
func (c *FactoryClaudeConnection) ReadCode(tx *gorm.DB, taskID uuid.UUID, generation int64) ([]byte, error) {
	if err := c.RequireLogin(tx, taskID, generation); err != nil {
		return nil, err
	}
	return c.CodeCiphertext, nil
}

// AcknowledgeCode removes the ciphertext but keeps the sign-in in verification.
func (c *FactoryClaudeConnection) AcknowledgeCode(tx *gorm.DB, taskID uuid.UUID, generation int64, attempt int32) error {
	if err := c.RequireLogin(tx, taskID, generation); err != nil {
		return err
	}
	if attempt != c.LoginAttempt || !c.CodeSubmitted() {
		return ErrClaudeConnectionStale
	}
	if len(c.CodeCiphertext) == 0 {
		return nil
	}
	return tx.Model(c).Update("code_ciphertext", nil).Error
}

// RecordLoginError ends the sign-in and keeps the message for the member.
func (c *FactoryClaudeConnection) RecordLoginError(tx *gorm.DB, taskID uuid.UUID, generation int64, message string, now time.Time) error {
	if err := c.RequireLogin(tx, taskID, generation); err != nil {
		return err
	}
	return c.finishLogin(tx, c.resumeStatus(), sanitizeClaudeLoginError(message), now)
}

// StoreToken saves a new token from the sign-in task and marks the connection ready.
func (c *FactoryClaudeConnection) StoreToken(tx *gorm.DB, taskID uuid.UUID, generation int64, ciphertext []byte, accountLabel string, now time.Time) error {
	if err := c.RequireLogin(tx, taskID, generation); err != nil {
		return err
	}
	return c.storeToken(tx, ciphertext, accountLabel, now)
}

// CancelLogin restores the status from before the sign-in. It returns the
// sign-in task so the caller can stop its runner.
func (c *FactoryClaudeConnection) CancelLogin(tx *gorm.DB, now time.Time) (*uuid.UUID, error) {
	if !c.LoginActive() {
		return nil, nil
	}
	taskID := *c.LoginTaskID
	if err := c.finishLogin(tx, c.resumeStatus(), "", now); err != nil {
		return nil, err
	}
	return &taskID, nil
}

// ReconcileLogin ends a sign-in whose task stopped or timed out without a token.
func (c *FactoryClaudeConnection) ReconcileLogin(tx *gorm.DB, taskTerminal bool, now time.Time) error {
	if !c.LoginActive() || (!taskTerminal && !c.LoginExpired(now)) {
		return nil
	}
	message := "Claude sign-in stopped before it finished. Try again."
	if !taskTerminal {
		message = "Claude sign-in timed out. Try again."
	}
	return c.finishLogin(tx, c.resumeStatus(), message, now)
}

// Disconnect removes the token and any sign-in state. It returns a running
// sign-in task so the caller can stop its runner.
func (c *FactoryClaudeConnection) Disconnect(tx *gorm.DB, now time.Time) (*uuid.UUID, error) {
	if err := c.requireIdle(tx); err != nil {
		return nil, err
	}
	taskID := c.CatalogTaskID
	if c.LoginActive() {
		id := *c.LoginTaskID
		taskID = &id
	}
	updates := map[string]any{
		"status":            ClaudeConnectionStatusDisconnected,
		"resume_status":     "",
		"login_task_id":     nil,
		"login_started_at":  nil,
		"authorize_url":     "",
		"login_error":       "",
		"code_ciphertext":   nil,
		"code_submitted_at": nil,
		"token_ciphertext":  nil,

		"account_label":     "",
		"connected_at":      nil,
		"expires_at":        nil,
		"usage_windows":     datatypes.NewJSONSlice([]ClaudeUsageWindow{}),
		"available_models":  datatypes.NewJSONSlice([]ClaudeModel{}),
		"usage_observed_at": nil,
		"catalog_loaded_at": nil,
		"catalog_task_id":   nil,
		"updated_at":        now,
	}
	if err := tx.Model(c).Updates(updates).Error; err != nil {
		return nil, err
	}
	*c = FactoryClaudeConnection{
		ID:                c.ID,
		OrganizationID:    c.OrganizationID,
		OwnerUserID:       c.OwnerUserID,
		Status:            ClaudeConnectionStatusDisconnected,
		LoginGeneration:   c.LoginGeneration,
		CredentialVersion: c.CredentialVersion,
		CreatedAt:         c.CreatedAt,
		UpdatedAt:         now,
	}
	return taskID, nil
}

// MarkClaudeConnectionReconnectRequired records that Claude rejected the
// token with this credential version. A newer sign-in is not changed.
func MarkClaudeConnectionReconnectRequired(tx *gorm.DB, connectionID uuid.UUID, credentialVersion int64, now time.Time) (bool, error) {
	result := tx.Model(&FactoryClaudeConnection{}).
		Where("id = ? AND credential_version = ? AND credential_version > 0", connectionID, credentialVersion).
		Where("status = ? OR (status = ? AND resume_status = ?)", ClaudeConnectionStatusReady, ClaudeConnectionStatusPending, ClaudeConnectionStatusReady).
		Updates(map[string]any{
			"status": gorm.Expr("CASE WHEN status = ? THEN status ELSE ? END", ClaudeConnectionStatusPending, ClaudeConnectionStatusReconnectRequired),
			"resume_status": gorm.Expr("CASE WHEN status = ? THEN ? ELSE resume_status END",
				ClaudeConnectionStatusPending, ClaudeConnectionStatusReconnectRequired),
			"updated_at": now,
		})
	return result.RowsAffected == 1, result.Error
}

// ClaudeSubscriptionOwnerConnection returns the run owner's usable Claude
// connection. The owner is resolved like a ChatGPT subscription owner.
func ClaudeSubscriptionOwnerConnection(tx *gorm.DB, organizationID, factoryID, runID uuid.UUID, now time.Time) (*FactoryClaudeConnection, error) {
	if err := requireClaudeFactoriesAccess(tx, organizationID); err != nil {
		return nil, err
	}
	ownerID, err := RequireSubscriptionRunOwnerFor(tx, SubscriptionProviderClaude, organizationID, factoryID, runID)
	if err != nil {
		return nil, err
	}
	connection, err := LockClaudeConnection(tx, organizationID, ownerID)
	if errors.Is(err, ErrClaudeConnectionNotFound) {
		return nil, ErrClaudeConnectionNotReady
	}
	if err != nil {
		return nil, err
	}
	if !connection.HasUsableToken(now) {
		return nil, ErrClaudeConnectionNotReady
	}
	return connection, nil
}

// ClaudeSubscriptionOwnerEligible reports an active member with a usable token.
func ClaudeSubscriptionOwnerEligible(tx *gorm.DB, organizationID, userID uuid.UUID, now time.Time) (bool, error) {
	if _, err := ActiveCodexMember(tx, organizationID, userID); err != nil {
		if errors.Is(err, ErrCodexConnectionNotEligible) {
			return false, nil
		}
		return false, err
	}
	return HasReadyClaudeConnection(tx, organizationID, userID, now)
}

// HasReadyClaudeConnection checks the token without locking the member.
func HasReadyClaudeConnection(tx *gorm.DB, organizationID, userID uuid.UUID, now time.Time) (bool, error) {
	enabled, err := ClaudeSubscriptionAvailable(tx, organizationID)
	if err != nil || !enabled {
		return false, err
	}
	connection, err := FindClaudeConnection(tx, organizationID, userID)
	if errors.Is(err, ErrClaudeConnectionNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return connection.HasUsableToken(now), nil
}

// RequireClaudeCodeBYOS enforces the organization opt-in for Cloud model-source switches.
func RequireClaudeCodeBYOS(tx *gorm.DB, organizationID uuid.UUID) error {
	enabled, err := OrganizationHasExperimentalFeatures(tx.Clauses(clause.Locking{Strength: "SHARE"}), organizationID, features.FeatureClaudeCodeBYOS)
	return requireClaudeSubscriptionAvailability(enabled, err)
}

// RequireClaudeSubscriptionAccess locks the access policy for admission and credential use.
func RequireClaudeSubscriptionAccess(tx *gorm.DB, organizationID uuid.UUID) error {
	return CheckClaudeSubscriptionAccess(tx.Clauses(clause.Locking{Strength: "SHARE"}), organizationID)
}

// CheckClaudeSubscriptionAccess checks access without adding locks.
func CheckClaudeSubscriptionAccess(tx *gorm.DB, organizationID uuid.UUID) error {
	return requireClaudeSubscriptionAvailability(ClaudeSubscriptionAvailable(tx, organizationID))
}

// ClaudeSubscriptionAvailable applies the installation default without changing the organization flag.
func ClaudeSubscriptionAvailable(tx *gorm.DB, organizationID uuid.UUID) (bool, error) {
	return subscriptionAvailable(tx, organizationID, features.FeatureClaudeCodeBYOS)
}

func subscriptionAvailable(tx *gorm.DB, organizationID uuid.UUID, featureID string) (bool, error) {
	enabled, err := OrganizationHasExperimentalFeatures(tx.Session(&gorm.Session{}), organizationID, featureID)
	if err != nil || enabled {
		return enabled, err
	}
	defaultModel, err := GetInstallationDefaultHostedLLMModel(tx.Session(&gorm.Session{}))
	return err == nil && !defaultModel.IsSet(), err
}

func requireClaudeSubscriptionAvailability(enabled bool, err error) error {
	if err != nil {
		return err
	}
	if !enabled {
		return ErrClaudeCodeBYOSDisabled
	}
	return nil
}

func (c *FactoryClaudeConnection) storeToken(tx *gorm.DB, ciphertext []byte, accountLabel string, now time.Time) error {
	accountLabel = trimClaudeText(accountLabel, 256)
	expires := now.Add(ClaudeTokenLifetime)
	version := c.CredentialVersion + 1
	updates := map[string]any{
		"status":             ClaudeConnectionStatusReady,
		"resume_status":      "",
		"login_task_id":      nil,
		"login_started_at":   nil,
		"authorize_url":      "",
		"login_error":        "",
		"code_ciphertext":    nil,
		"code_submitted_at":  nil,
		"token_ciphertext":   ciphertext,
		"credential_version": version,
		"account_label":      accountLabel,
		"connected_at":       now,
		"expires_at":         expires,
		"usage_windows":      datatypes.NewJSONSlice([]ClaudeUsageWindow{}),
		"available_models":   datatypes.NewJSONSlice([]ClaudeModel{}),
		"usage_observed_at":  nil,
		"catalog_loaded_at":  nil,
		"catalog_task_id":    nil,
		"updated_at":         now,
	}
	if err := tx.Model(c).Updates(updates).Error; err != nil {
		return err
	}
	c.Status = ClaudeConnectionStatusReady
	c.ResumeStatus = ""
	c.LoginTaskID = nil
	c.LoginStartedAt = nil
	c.AuthorizeURL = ""
	c.LoginError = ""
	c.CodeCiphertext = nil
	c.CodeSubmittedAt = nil
	c.TokenCiphertext = ciphertext
	c.CredentialVersion = version
	c.AccountLabel = accountLabel
	c.ConnectedAt = &now
	c.ExpiresAt = &expires
	c.UsageWindows = nil
	c.AvailableModels = nil
	c.UsageObservedAt = nil
	c.CatalogLoadedAt = nil
	c.CatalogTaskID = nil
	c.UpdatedAt = now
	return nil
}

func (c *FactoryClaudeConnection) resumeStatus() string {
	if c.ResumeStatus == "" || c.ResumeStatus == ClaudeConnectionStatusPending {
		return ClaudeConnectionStatusDisconnected
	}
	// A token that expired during the sign-in cannot resume as ready.
	if c.ResumeStatus == ClaudeConnectionStatusReady && !c.HasUsableToken(time.Now()) {
		return ClaudeConnectionStatusReconnectRequired
	}
	return c.ResumeStatus
}

func (c *FactoryClaudeConnection) finishLogin(tx *gorm.DB, status, loginError string, now time.Time) error {
	updates := map[string]any{
		"status":            status,
		"resume_status":     "",
		"login_task_id":     nil,
		"login_started_at":  nil,
		"authorize_url":     "",
		"login_error":       loginError,
		"code_ciphertext":   nil,
		"code_submitted_at": nil,
		"updated_at":        now,
	}
	if err := tx.Model(c).Updates(updates).Error; err != nil {
		return err
	}
	c.Status = status
	c.ResumeStatus = ""
	c.LoginTaskID = nil
	c.LoginStartedAt = nil
	c.AuthorizeURL = ""
	c.LoginError = loginError
	c.CodeCiphertext = nil
	c.CodeSubmittedAt = nil
	c.UpdatedAt = now
	return nil
}

func sanitizeClaudeLoginError(message string) string {
	message = trimClaudeText(message, maxClaudeLoginErrorLength)
	if message == "" {
		return "Claude sign-in failed. Try again."
	}
	return message
}

func trimClaudeText(value string, maxBytes int) string {
	value = strings.TrimSpace(value)
	return strings.ToValidUTF8(value[:min(len(value), maxBytes)], "")
}

func requireClaudeFactoriesAccess(tx *gorm.DB, organizationID uuid.UUID) error {
	enabled, err := OrganizationHasExperimentalFeatures(tx, organizationID, features.FeatureFactories)
	if err != nil {
		return err
	}
	if !enabled {
		return ErrClaudeConnectionUnavailable
	}
	return nil
}
