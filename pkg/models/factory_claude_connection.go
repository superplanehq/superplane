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

	maxClaudeLoginErrorLength = 512

	// Window IDs of the Claude subscription usage limits.
	ClaudeUsageWindowFiveHour = "five_hour"
	ClaudeUsageWindowSevenDay = "seven_day"
)

var (
	ErrClaudeConnectionNotFound    = newSubscriptionAdmissionError("Claude subscription connection not found")
	ErrClaudeConnectionNotEligible = newSubscriptionAdmissionError("Connect a Claude subscription as an active workspace member")
	ErrClaudeConnectionNotReady    = newSubscriptionAdmissionError("connect Claude before this task can run")
	ErrClaudeConnectionStale       = newSubscriptionAdmissionError("the Claude sign-in update is out of date")
	ErrClaudeConnectionUnavailable = newSubscriptionAdmissionError("Claude subscription requires factories access for this organization")
	ErrClaudeConnectionBusy        = errors.New("Claude sign-in is already in progress")
	ErrClaudeCodeNotExpected       = errors.New("Start Claude sign-in and open the sign-in link before you submit a code")
	// ErrClaudeSubscriptionOwner also matches ErrSubscriptionOwnerInvalid.
	ErrClaudeSubscriptionOwner = newSubscriptionAdmissionErrorKind("Select an active member with a connected Claude subscription in this workspace", ErrSubscriptionOwnerInvalid)
)

// FactoryClaudeConnection is one member's Claude subscription in an organization.
// TokenCiphertext and CodeCiphertext are bound to this row ID.
type FactoryClaudeConnection struct {
	ID                uuid.UUID
	OrganizationID    uuid.UUID
	OwnerUserID       uuid.UUID
	Status            string
	ResumeStatus      string
	LoginGeneration   int64
	LoginTaskID       *uuid.UUID
	LoginStartedAt    *time.Time
	AuthorizeURL      string
	LoginError        string
	CodeCiphertext    []byte
	CodeSubmittedAt   *time.Time
	TokenCiphertext   []byte
	CredentialVersion int64
	AccountLabel      string
	ConnectedAt       *time.Time
	ExpiresAt         *time.Time
	UsageWindows      datatypes.JSONSlice[ClaudeUsageWindow]
	AvailableModels   datatypes.JSONSlice[ClaudeModel]
	UsageObservedAt   *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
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
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
}

// ClaudeUsageStaleAfter is how long a usage snapshot stays fresh enough to show
// without asking Anthropic again.
const ClaudeUsageStaleAfter = 5 * time.Minute

// UsageStale reports a connection whose usage was never observed or is old.
func (c *FactoryClaudeConnection) UsageStale(now time.Time) bool {
	return c.UsageObservedAt == nil || now.Sub(*c.UsageObservedAt) >= ClaudeUsageStaleAfter
}

// RecordUsage saves a usage snapshot for this credential version. A newer
// sign-in or a disconnect keeps its own, empty snapshot.
func (c *FactoryClaudeConnection) RecordUsage(tx *gorm.DB, windows []ClaudeUsageWindow, available []ClaudeModel, now time.Time) error {
	if windows == nil {
		windows = []ClaudeUsageWindow{}
	}
	if available == nil {
		available = []ClaudeModel{}
	}
	result := tx.Model(&FactoryClaudeConnection{}).
		Where("id = ? AND credential_version = ?", c.ID, c.CredentialVersion).
		Updates(map[string]any{
			"usage_windows":     datatypes.NewJSONSlice(windows),
			"available_models":  datatypes.NewJSONSlice(available),
			"usage_observed_at": now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		c.UsageWindows = windows
		c.AvailableModels = available
		c.UsageObservedAt = &now
	}
	return nil
}

// ListReadyClaudeConnections returns the usable connections of active human
// members of the organization.
func ListReadyClaudeConnections(tx *gorm.DB, organizationID uuid.UUID, now time.Time) ([]FactoryClaudeConnection, error) {
	var connections []FactoryClaudeConnection
	err := tx.Model(&FactoryClaudeConnection{}).Select("factory_claude_connections.*").
		Joins("JOIN users ON users.id = factory_claude_connections.owner_user_id AND users.organization_id = factory_claude_connections.organization_id").
		Where("factory_claude_connections.organization_id = ? AND users.deleted_at IS NULL AND users.type = ?", organizationID, UserTypeHuman).
		Where("factory_claude_connections.status = ? AND credential_version > 0 AND octet_length(token_ciphertext) > 0", ClaudeConnectionStatusReady).
		Where("expires_at IS NULL OR expires_at > ?", now).
		Order("factory_claude_connections.id").Find(&connections).Error
	return connections, err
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
	if c == nil || len(c.TokenCiphertext) == 0 || c.CredentialVersion < 1 {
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
	var connection FactoryClaudeConnection
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", connectionID).First(&connection).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrClaudeConnectionStale
	}
	if err != nil {
		return nil, err
	}
	if connection.OrganizationID != organizationID {
		return nil, ErrClaudeConnectionStale
	}
	return &connection, nil
}

// FindOrCreateClaudeConnection locks the member's connection and creates it when missing.
func FindOrCreateClaudeConnection(tx *gorm.DB, organizationID, ownerID uuid.UUID, now time.Time) (*FactoryClaudeConnection, error) {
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
	user, err := ActiveCodexMember(tx, organizationID, userID)
	if errors.Is(err, ErrCodexConnectionNotEligible) {
		return nil, ErrClaudeConnectionNotEligible
	}
	return user, err
}

// BeginLogin holds the connection for a new `claude setup-token` task.
// The caller cancels a previous task returned in the result.
func (c *FactoryClaudeConnection) BeginLogin(tx *gorm.DB, taskID uuid.UUID, now time.Time) (*uuid.UUID, error) {
	var previous *uuid.UUID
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
func (c *FactoryClaudeConnection) RequireLogin(taskID uuid.UUID, generation int64) error {
	if !c.LoginActive() || *c.LoginTaskID != taskID || c.LoginGeneration != generation {
		return ErrClaudeConnectionStale
	}
	return nil
}

// RecordAuthorizeURL shows a sign-in link to the member. After a rejected
// code, the CLI shows a new link and loginError tells the member why.
func (c *FactoryClaudeConnection) RecordAuthorizeURL(tx *gorm.DB, taskID uuid.UUID, generation int64, url, loginError string, now time.Time) error {
	if err := c.RequireLogin(taskID, generation); err != nil {
		return err
	}
	loginError = strings.TrimSpace(loginError)
	if loginError != "" {
		loginError = sanitizeClaudeLoginError(loginError)
	}
	updates := map[string]any{
		"authorize_url":     url,
		"login_error":       loginError,
		"code_ciphertext":   nil,
		"code_submitted_at": nil,
		"updated_at":        now,
	}
	if err := tx.Model(c).Updates(updates).Error; err != nil {
		return err
	}
	c.AuthorizeURL = url
	c.LoginError = loginError
	c.CodeCiphertext = nil
	c.CodeSubmittedAt = nil
	c.UpdatedAt = now
	return nil
}

// SubmitCode stores the encrypted authorization code for the sign-in task.
// A new code replaces one that the task has not read yet.
func (c *FactoryClaudeConnection) SubmitCode(tx *gorm.DB, ciphertext []byte, now time.Time) error {
	if !c.LoginActive() || c.AuthorizeURL == "" {
		return ErrClaudeCodeNotExpected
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

// ConsumeCode returns the submitted code ciphertext once and removes it.
// It returns nil while the member has not submitted a code.
func (c *FactoryClaudeConnection) ConsumeCode(tx *gorm.DB, taskID uuid.UUID, generation int64, now time.Time) ([]byte, error) {
	if err := c.RequireLogin(taskID, generation); err != nil {
		return nil, err
	}
	if len(c.CodeCiphertext) == 0 {
		return nil, nil
	}
	ciphertext := c.CodeCiphertext
	if err := tx.Model(c).Updates(map[string]any{"code_ciphertext": nil, "updated_at": now}).Error; err != nil {
		return nil, err
	}
	c.CodeCiphertext = nil
	c.UpdatedAt = now
	return ciphertext, nil
}

// RecordLoginError ends the sign-in and keeps the message for the member.
func (c *FactoryClaudeConnection) RecordLoginError(tx *gorm.DB, taskID uuid.UUID, generation int64, message string, now time.Time) error {
	if err := c.RequireLogin(taskID, generation); err != nil {
		return err
	}
	return c.finishLogin(tx, c.resumeStatus(), sanitizeClaudeLoginError(message), now)
}

// StoreToken saves a new token from the sign-in task and marks the connection ready.
func (c *FactoryClaudeConnection) StoreToken(tx *gorm.DB, taskID uuid.UUID, generation int64, ciphertext []byte, accountLabel string, now time.Time) error {
	if err := c.RequireLogin(taskID, generation); err != nil {
		return err
	}
	return c.storeToken(tx, ciphertext, accountLabel, now)
}

func (c *FactoryClaudeConnection) storeToken(tx *gorm.DB, ciphertext []byte, accountLabel string, now time.Time) error {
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
		"account_label":      strings.TrimSpace(accountLabel),
		"connected_at":       now,
		"expires_at":         expires,
		"usage_windows":      datatypes.NewJSONSlice([]ClaudeUsageWindow{}),
		"available_models":   datatypes.NewJSONSlice([]ClaudeModel{}),
		"usage_observed_at":  nil,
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
	c.AccountLabel = strings.TrimSpace(accountLabel)
	c.ConnectedAt = &now
	c.ExpiresAt = &expires
	c.UsageWindows = nil
	c.AvailableModels = nil
	c.UsageObservedAt = nil
	c.UpdatedAt = now
	return nil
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
	var taskID *uuid.UUID
	if c.LoginActive() {
		id := *c.LoginTaskID
		taskID = &id
	}
	updates := map[string]any{
		"status":             ClaudeConnectionStatusDisconnected,
		"resume_status":      "",
		"login_task_id":      nil,
		"login_started_at":   nil,
		"authorize_url":      "",
		"login_error":        "",
		"code_ciphertext":    nil,
		"code_submitted_at":  nil,
		"token_ciphertext":   nil,
		"credential_version": 0,
		"account_label":      "",
		"connected_at":       nil,
		"expires_at":         nil,
		"usage_windows":      datatypes.NewJSONSlice([]ClaudeUsageWindow{}),
		"available_models":   datatypes.NewJSONSlice([]ClaudeModel{}),
		"usage_observed_at":  nil,
		"updated_at":         now,
	}
	if err := tx.Model(c).Updates(updates).Error; err != nil {
		return nil, err
	}
	*c = FactoryClaudeConnection{
		ID:              c.ID,
		OrganizationID:  c.OrganizationID,
		OwnerUserID:     c.OwnerUserID,
		Status:          ClaudeConnectionStatusDisconnected,
		LoginGeneration: c.LoginGeneration,
		CreatedAt:       c.CreatedAt,
		UpdatedAt:       now,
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
	connection, err := FindClaudeConnection(tx, organizationID, ownerID)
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

// requireClaudeSubscriptionExecution checks that the run owner of a Claude Code
// execution has a usable Claude connection. Claude runs hold no lease, so this
// is the admission check that a Codex run gets from its lease.
func requireClaudeSubscriptionExecution(tx *gorm.DB, execution *CanvasNodeExecution) error {
	canvas, err := FindCanvasWithoutOrgScopeInTransaction(tx, execution.WorkflowID)
	if err != nil {
		return err
	}
	if canvas.FactoryID == nil {
		return ErrSubscriptionTaskAssociation
	}
	_, err = ClaudeSubscriptionOwnerConnection(tx, canvas.OrganizationID, *canvas.FactoryID, execution.RunID, time.Now())
	return err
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
	connection, err := FindClaudeConnection(tx, organizationID, userID)
	if errors.Is(err, ErrClaudeConnectionNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return connection.HasUsableToken(now), nil
}

// DeleteUserClaudeConnections removes a departing member's tokens.
func DeleteUserClaudeConnections(tx *gorm.DB, userID uuid.UUID) error {
	return tx.Where("owner_user_id = ?", userID).Delete(&FactoryClaudeConnection{}).Error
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
	message = strings.TrimSpace(message)
	if message == "" {
		return "Claude sign-in failed. Try again."
	}
	if len(message) > maxClaudeLoginErrorLength {
		message = message[:maxClaudeLoginErrorLength]
	}
	return message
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
