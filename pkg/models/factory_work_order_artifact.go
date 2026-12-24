package models

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"github.com/superplanehq/superplane/pkg/redaction"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	FactoryWorkOrderArtifactTypeMarkdown = factory.ArtifactTypeMarkdown
	FactoryWorkOrderArtifactTypeBranch   = factory.ArtifactTypeBranch
	FactoryWorkOrderArtifactTypeLink     = factory.ArtifactTypeLink
	FactoryWorkOrderArtifactTypeFile     = factory.ArtifactTypeFile

	// MaxFactoryWorkOrderArtifactDataBytes caps JSON-encoded artifact data.
	MaxFactoryWorkOrderArtifactDataBytes = 64 * 1024

	// MaxFactoryWorkOrderArtifactKeyBytes matches the `key` column width.
	MaxFactoryWorkOrderArtifactKeyBytes = 512
)

const factoryWorkOrderArtifactKeyUniqueConstraint = "idx_factory_work_order_artifacts_factory_key_unique"

var (
	ErrFactoryWorkOrderArtifactNotFound         = errors.New("factory work order artifact not found")
	ErrFactoryWorkOrderArtifactInvalid          = errors.New("invalid work order artifact")
	ErrFactoryWorkOrderArtifactKeyAlreadyExists = errors.New("factory work order artifact key already exists")
)

type FactoryWorkOrderArtifact struct {
	ID                      uuid.UUID
	OrganizationID          uuid.UUID
	FactoryID               uuid.UUID
	WorkOrderID             uuid.UUID
	Type                    string
	Data                    datatypes.JSON
	Key                     *string
	CreatedByID             *uuid.UUID
	CreatedAt               time.Time
	PlanPublicationVerified bool

	CreatedBy *User `gorm:"foreignKey:CreatedByID"`
}

func (FactoryWorkOrderArtifact) TableName() string {
	return "factory_work_order_artifacts"
}

type FactoryWorkOrderArtifactParams struct {
	Type          string
	Data          map[string]any
	Key           string
	CreatedBy     *uuid.UUID
	Automation    *factory.AutomationRef
	Run           *factory.RunRef
	publishedPlan bool
}

// ReadableData withholds historical plan bodies whose publication cannot be verified.
func (a *FactoryWorkOrderArtifact) ReadableData() datatypes.JSON {
	return a.ReadableDataForAgentContentAccess(true)
}

func (a *FactoryWorkOrderArtifact) ReadableDataForAgentContentAccess(allowed bool) datatypes.JSON {
	return a.readableStoredData(a.Data, allowed)
}

// ReadableVersionData applies the ReadableData checks to the data of one
// stored version of this artifact.
func (a *FactoryWorkOrderArtifact) ReadableVersionData(data datatypes.JSON) datatypes.JSON {
	if a.isPlanningSpec() && a.Key != nil && *a.Key != planningSpecArtifactKey(a.WorkOrderID) && !bytes.Equal(a.Data, data) {
		// Updating a scoped plan verifies the replacement, not its old versions.
		return nil
	}
	return a.readableStoredData(data, true)
}

func (a *FactoryWorkOrderArtifact) readableStoredData(stored datatypes.JSON, allowed bool) datatypes.JSON {
	if !a.isPlanningSpec() {
		if !allowed && a.CreatedByID == nil {
			return nil
		}
		return stored
	}
	var data map[string]any
	if json.Unmarshal(stored, &data) != nil || data == nil {
		return nil
	}
	filterPlanningArtifactData(data, allowed && a.PlanPublicationVerified, a.CreatedByID != nil)
	encoded, _ := encodeArtifactData(data)
	return encoded
}

func (a *FactoryWorkOrderArtifact) isPlanningSpec() bool {
	if a.Key == nil {
		return false
	}
	key := planningSpecArtifactKey(a.WorkOrderID)
	return *a.Key == key || *a.Key == a.WorkOrderID.String()+":"+key
}

func (a *FactoryWorkOrderArtifact) PublishedPlanBody() string {
	if a.Type != FactoryWorkOrderArtifactTypeMarkdown {
		return ""
	}
	var data map[string]any
	if json.Unmarshal(a.ReadableData(), &data) != nil {
		return ""
	}
	return extractArtifactString(data, "body")
}

func filterPlanningArtifactData(data map[string]any, verified, humanAuthor bool) {
	_, agentRun := data[PlanningSpecArtifactCanvasRunID]
	if !verified && (!humanAuthor || agentRun) {
		delete(data, "body")
	}
}

// MapFactoryWorkOrderArtifactKeyUniqueConstraintError maps a violation of
// the per-factory unique `key` index to a sentinel error, mirroring
// MapFactoryNameUniqueConstraintError.
func MapFactoryWorkOrderArtifactKeyUniqueConstraintError(err error) error {
	if err == nil {
		return nil
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == factoryWorkOrderArtifactKeyUniqueConstraint {
		return ErrFactoryWorkOrderArtifactKeyAlreadyExists
	}

	return err
}

// CreateArtifact writes the row and its `order.artifact.added` event
// in the same transaction so the timeline can't diverge from the list.
func (o *FactoryWorkOrder) CreateArtifact(
	db *gorm.DB,
	params FactoryWorkOrderArtifactParams,
) (*FactoryWorkOrderArtifact, error) {
	params = params.redact()
	artifactType := strings.TrimSpace(params.Type)

	if err := validateArtifactData(artifactType, params.Data); err != nil {
		return nil, err
	}

	dataJSON, err := encodeGuardedArtifactData(params.Data)
	if err != nil {
		return nil, err
	}

	// An explicitly empty key must land as NULL, not "" — the partial
	// unique index only excludes NULL, and two artifacts with key=""
	// in the same factory would otherwise collide.
	var key *string
	if trimmedKey := strings.TrimSpace(params.Key); trimmedKey != "" {
		if len(trimmedKey) > MaxFactoryWorkOrderArtifactKeyBytes {
			return nil, fmt.Errorf(
				"%w: artifact key exceeds %d bytes",
				ErrFactoryWorkOrderArtifactInvalid,
				MaxFactoryWorkOrderArtifactKeyBytes,
			)
		}
		key = &trimmedKey
	}

	now := time.Now()
	artifact := &FactoryWorkOrderArtifact{
		ID:                      uuid.New(),
		OrganizationID:          o.OrganizationID,
		FactoryID:               o.FactoryID,
		WorkOrderID:             o.ID,
		Type:                    artifactType,
		Data:                    dataJSON,
		Key:                     key,
		CreatedByID:             params.CreatedBy,
		CreatedAt:               now,
		PlanPublicationVerified: params.publishedPlan,
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		if createErr := tx.Clauses(clause.Returning{}).Create(artifact).Error; createErr != nil {
			return MapFactoryWorkOrderArtifactKeyUniqueConstraintError(createErr)
		}
		if err := recordArtifactVersion(tx, artifact, params.Run); err != nil {
			return err
		}

		ref := &factory.ArtifactRef{
			ID:   artifact.ID,
			Type: artifact.Type,
			Data: params.Data,
		}

		return o.RecordArtifactAdded(tx, ref, params.CreatedBy, params.Automation, params.Run)
	})
	if err != nil {
		return nil, err
	}

	return artifact, nil
}

// UpsertArtifact creates the artifact, or replaces its data when a key
// already points at one on this work order. The bool is true when a new
// row was inserted. An empty key always inserts.
func (o *FactoryWorkOrder) UpsertArtifact(
	db *gorm.DB,
	params FactoryWorkOrderArtifactParams,
) (*FactoryWorkOrderArtifact, bool, error) {
	params.Key = redaction.CredentialForms(params.Key)
	if strings.TrimSpace(params.Key) == "" {
		artifact, err := o.CreateArtifact(db, params)
		return artifact, true, err
	}

	var (
		artifact *FactoryWorkOrderArtifact
		created  bool
	)
	err := db.Transaction(func(tx *gorm.DB) error {
		existing, findErr := o.FindArtifactByKey(tx, params.Key)
		if findErr == nil {
			replaced, replaceErr := o.replaceArtifactData(tx, existing, params)
			if replaceErr != nil {
				return replaceErr
			}
			artifact = replaced
			created = false
			return nil
		}
		if !errors.Is(findErr, ErrFactoryWorkOrderArtifactNotFound) {
			return findErr
		}

		createdArtifact, createErr := o.CreateArtifact(tx, params)
		if createErr == nil {
			artifact = createdArtifact
			created = true
			return nil
		}
		if !errors.Is(createErr, ErrFactoryWorkOrderArtifactKeyAlreadyExists) {
			return createErr
		}

		replaced, retryErr := o.replaceKeyedArtifactAfterConflict(tx, params)
		if retryErr != nil {
			return retryErr
		}
		artifact = replaced
		created = false
		return nil
	})
	if err != nil {
		return nil, false, err
	}

	return artifact, created, nil
}

// UpsertArtifactByTypeAndTitle creates an unkeyed artifact, or replaces
// the newest unkeyed artifact on this work order with the same type and
// trimmed title. Rows that already have a key stay unchanged. The bool
// is true when a new row was inserted. A blank title fails. Replacement
// is wholesale and does not write a timeline event. The work order row
// stays locked from the lookup through the write so two first updates
// cannot both insert.
func (o *FactoryWorkOrder) UpsertArtifactByTypeAndTitle(
	db *gorm.DB,
	params FactoryWorkOrderArtifactParams,
) (*FactoryWorkOrderArtifact, bool, error) {
	params = params.redact()
	title, err := requiredArtifactMatchTitle(params.Data)
	if err != nil {
		return nil, false, err
	}

	var (
		artifact *FactoryWorkOrderArtifact
		created  bool
	)
	err = db.Transaction(func(tx *gorm.DB) error {
		if lockErr := lockFactoryWorkOrder(tx, o.ID); lockErr != nil {
			return lockErr
		}

		existing, findErr := o.findNewestUnkeyedArtifactByTypeAndTitle(tx, params.Type, title)
		if findErr == nil {
			replaced, replaceErr := o.replaceArtifactData(tx, existing, params)
			if replaceErr != nil {
				return replaceErr
			}
			artifact = replaced
			return nil
		}
		if !errors.Is(findErr, ErrFactoryWorkOrderArtifactNotFound) {
			return findErr
		}

		createParams := params
		createParams.Key = ""
		createdArtifact, createErr := o.CreateArtifact(tx, createParams)
		if createErr != nil {
			return createErr
		}
		artifact = createdArtifact
		created = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}

	return artifact, created, nil
}

// UpdateArtifactData resolves the artifact tagged with `key` under this
// work order (the same key an earlier CreateArtifact call set via
// FactoryWorkOrderArtifactParams.Key, typically the PR's URL), shallow-
// merges `updates` into its existing `data` map, and re-saves it in
// place. Unlike CreateArtifact, this does not append a new
// `order.artifact.*` timeline event — a PR flipping open → draft →
// merged should update the live chip, not spam the timeline with one
// entry per transition. Callers still notify the websocket channel
// (see FactoryContext websocket notify) so the UI refreshes.
func (o *FactoryWorkOrder) FindArtifactByKey(tx *gorm.DB, key string) (*FactoryWorkOrderArtifact, error) {
	trimmedKey := strings.TrimSpace(key)
	if trimmedKey == "" {
		return nil, fmt.Errorf("%w: artifact key is required", ErrFactoryWorkOrderArtifactInvalid)
	}

	var artifact FactoryWorkOrderArtifact
	err := tx.
		Where("organization_id = ? AND factory_id = ? AND work_order_id = ? AND key = ?", o.OrganizationID, o.FactoryID, o.ID, trimmedKey).
		First(&artifact).
		Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryWorkOrderArtifactNotFound
		}
		return nil, err
	}
	return &artifact, nil
}

// FindArtifactByDisplayKey finds an artifact by the key that lists show.
// Runs store their artifact keys as "<task id>:<key>".
func (o *FactoryWorkOrder) FindArtifactByDisplayKey(tx *gorm.DB, key string) (*FactoryWorkOrderArtifact, error) {
	key = strings.TrimSpace(key)
	if key == planningSpecArtifactKey(o.ID) {
		return o.FindPlanningSpecArtifact(tx)
	}
	scoped := o.ID.String() + ":" + key
	if key != "" && len(scoped) <= MaxFactoryWorkOrderArtifactKeyBytes {
		artifact, err := o.FindArtifactByKey(tx, scoped)
		if !errors.Is(err, ErrFactoryWorkOrderArtifactNotFound) {
			return artifact, err
		}
	}
	return o.FindArtifactByKey(tx, key)
}

func (o *FactoryWorkOrder) FindArtifactByID(tx *gorm.DB, id uuid.UUID) (*FactoryWorkOrderArtifact, error) {
	var artifact FactoryWorkOrderArtifact
	err := tx.
		Where("organization_id = ? AND factory_id = ? AND work_order_id = ? AND id = ?", o.OrganizationID, o.FactoryID, o.ID, id).
		First(&artifact).
		Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrFactoryWorkOrderArtifactNotFound
	}
	if err != nil {
		return nil, err
	}
	return &artifact, nil
}

func (o *FactoryWorkOrder) UpdateArtifactData(
	tx *gorm.DB,
	key string,
	updates map[string]any,
) (*FactoryWorkOrderArtifact, error) {
	artifact, err := o.FindArtifactByKey(tx, key)
	if err != nil {
		return nil, err
	}

	merged := map[string]any{}
	if len(artifact.Data) > 0 {
		if err := json.Unmarshal(artifact.Data, &merged); err != nil {
			return nil, err
		}
	}
	for updateKey, value := range updates {
		merged[updateKey] = value
	}
	merged = redaction.ObjectStrings(merged, redaction.CredentialForms)

	if err := validateArtifactData(artifact.Type, merged); err != nil {
		return nil, err
	}

	dataJSON, err := encodeGuardedArtifactData(merged)
	if err != nil {
		return nil, err
	}

	if err := artifact.replaceData(tx, dataJSON, FactoryWorkOrderArtifactParams{}); err != nil {
		return nil, err
	}

	return artifact, nil
}

func (o *FactoryWorkOrder) ListArtifacts(tx *gorm.DB) ([]FactoryWorkOrderArtifact, error) {
	var artifacts []FactoryWorkOrderArtifact
	err := tx.
		Preload("CreatedBy", PreloadRemovedMember).
		Where("work_order_id = ?", o.ID).
		Order("created_at DESC").
		Order("id DESC").
		Find(&artifacts).
		Error
	if err != nil {
		return nil, err
	}

	return artifacts, nil
}

// HasFileArtifact reports whether an artifact of this task stores the file.
func (o *FactoryWorkOrder) HasFileArtifact(tx *gorm.DB, fileID uuid.UUID) (bool, error) {
	var count int64
	err := tx.Model(&FactoryWorkOrderArtifact{}).
		Where("work_order_id = ? AND type = ? AND data->>'fileId' = ?", o.ID, FactoryWorkOrderArtifactTypeFile, fileID.String()).
		Count(&count).
		Error
	return count > 0, err
}

// RemoveArtifact deletes one artifact. A key selects that artifact. A title
// selects the newest unkeyed artifact with that title. It records one
// timeline event and does not delete git branches.
func (o *FactoryWorkOrder) RemoveArtifact(db *gorm.DB, key, title string, actor *uuid.UUID) (*FactoryWorkOrderArtifact, error) {
	key = strings.TrimSpace(key)
	title = strings.TrimSpace(title)
	if key == "" && title == "" {
		return nil, fmt.Errorf("%w: artifact key or title is required", ErrFactoryWorkOrderArtifactInvalid)
	}

	var removed *FactoryWorkOrderArtifact
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(o, "id = ?", o.ID).Error; err != nil {
			return err
		}
		if o.IsClosed() {
			return fmt.Errorf("%w: task is closed or archived", ErrFactoryWorkOrderInvalidState)
		}

		artifact, err := o.findArtifactToRemove(tx, key, title)
		if err != nil {
			return err
		}
		result := tx.Delete(artifact)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrFactoryWorkOrderArtifactNotFound
		}
		removed = artifact
		return o.RecordArtifactsCleared(tx, 1, actor)
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}

// DeleteArtifacts removes every artifact row for this order and records
// one timeline event. It does not delete git branches.
func (o *FactoryWorkOrder) DeleteArtifacts(tx *gorm.DB, actor *uuid.UUID) (int, error) {
	artifacts, err := o.ListArtifacts(tx)
	if err != nil {
		return 0, err
	}
	if len(artifacts) == 0 {
		return 0, nil
	}

	err = tx.Where("work_order_id = ?", o.ID).Delete(&FactoryWorkOrderArtifact{}).Error
	if err != nil {
		return 0, err
	}

	if err := o.RecordArtifactsCleared(tx, len(artifacts), actor); err != nil {
		return 0, err
	}

	return len(artifacts), nil
}

// IsValidWorkOrderArtifactType reports whether CreateArtifact accepts t.
func IsValidWorkOrderArtifactType(t string) bool {
	switch t {
	case FactoryWorkOrderArtifactTypeMarkdown, FactoryWorkOrderArtifactTypeBranch, FactoryWorkOrderArtifactTypeLink:
		return true
	}
	return false
}

func (o *FactoryWorkOrder) findNewestUnkeyedArtifactByTypeAndTitle(
	tx *gorm.DB,
	artifactType, title string,
) (*FactoryWorkOrderArtifact, error) {
	artifactType = strings.TrimSpace(artifactType)
	if artifactType == "" {
		return nil, fmt.Errorf("%w: artifact type is required", ErrFactoryWorkOrderArtifactInvalid)
	}

	return o.findNewestUnkeyedArtifact(tx, artifactType, title)
}

func (o *FactoryWorkOrder) findArtifactToRemove(tx *gorm.DB, key, title string) (*FactoryWorkOrderArtifact, error) {
	if key != "" {
		return o.FindArtifactByKey(tx, key)
	}
	return o.findNewestUnkeyedArtifactByTitle(tx, title)
}

func (o *FactoryWorkOrder) findNewestUnkeyedArtifactByTitle(tx *gorm.DB, title string) (*FactoryWorkOrderArtifact, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, fmt.Errorf("%w: artifact title is required", ErrFactoryWorkOrderArtifactInvalid)
	}

	return o.findNewestUnkeyedArtifact(tx, "", title)
}

// artifactTitleEdgeSpace matches unicode.IsSpace, which strings.TrimSpace uses.
// The SQL compare strips those same characters from the stored title.
const artifactTitleEdgeSpace = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

func artifactTitleTrimPattern() string {
	class := "[" + artifactTitleEdgeSpace + "]"
	return "^" + class + "+|" + class + "+$"
}

// findNewestUnkeyedArtifact loads one matching row. The title compare strips
// the same edge whitespace as strings.TrimSpace. LIMIT 1 keeps the scan from
// reading every artifact on the task.
func (o *FactoryWorkOrder) findNewestUnkeyedArtifact(tx *gorm.DB, artifactType, title string) (*FactoryWorkOrderArtifact, error) {
	query := tx.Model(&FactoryWorkOrderArtifact{}).Where(
		"organization_id = ? AND factory_id = ? AND work_order_id = ? AND key IS NULL AND jsonb_typeof(data->'title') = 'string' AND regexp_replace(data->>'title', ?, '', 'g') = ?",
		o.OrganizationID,
		o.FactoryID,
		o.ID,
		artifactTitleTrimPattern(),
		title,
	)
	if artifactType != "" {
		query = query.Where("type = ?", artifactType)
	}

	var artifact FactoryWorkOrderArtifact
	err := query.
		Order("created_at DESC").
		Order("id DESC").
		Limit(1).
		Take(&artifact).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryWorkOrderArtifactNotFound
		}
		return nil, err
	}
	return &artifact, nil
}

// LockFactoryWorkOrder locks the work order row until the transaction ends.
func LockFactoryWorkOrder(tx *gorm.DB, id uuid.UUID) error {
	return lockFactoryWorkOrder(tx, id)
}

func lockFactoryWorkOrder(tx *gorm.DB, id uuid.UUID) error {
	var locked FactoryWorkOrder
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id").
		Where("id = ?", id).
		Take(&locked).
		Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrFactoryWorkOrderNotFound
	}

	return err
}

func requiredArtifactMatchTitle(data map[string]any) (string, error) {
	title := extractArtifactString(data, "title")
	if title == "" {
		return "", fmt.Errorf("%w: title is required", ErrFactoryWorkOrderArtifactInvalid)
	}

	return title, nil
}

func (o *FactoryWorkOrder) replaceKeyedArtifactAfterConflict(
	tx *gorm.DB,
	params FactoryWorkOrderArtifactParams,
) (*FactoryWorkOrderArtifact, error) {
	existing, err := findFactoryWorkOrderArtifactByKey(tx, o.OrganizationID, o.FactoryID, params.Key)
	if err != nil {
		if errors.Is(err, ErrFactoryWorkOrderArtifactNotFound) {
			return nil, ErrFactoryWorkOrderArtifactKeyAlreadyExists
		}
		return nil, err
	}
	if existing.WorkOrderID != o.ID {
		return nil, ErrFactoryWorkOrderArtifactKeyAlreadyExists
	}

	return o.replaceArtifactData(tx, existing, params)
}

func (o *FactoryWorkOrder) replaceArtifactData(
	tx *gorm.DB,
	artifact *FactoryWorkOrderArtifact,
	params FactoryWorkOrderArtifactParams,
) (*FactoryWorkOrderArtifact, error) {
	params = params.redact()
	requestedType := strings.TrimSpace(params.Type)
	if artifact.Type != requestedType {
		return nil, fmt.Errorf(
			"%w: stored type is %q, requested type is %q",
			ErrFactoryWorkOrderArtifactInvalid,
			artifact.Type,
			requestedType,
		)
	}

	if err := validateArtifactData(artifact.Type, params.Data); err != nil {
		return nil, err
	}

	dataJSON, err := encodeGuardedArtifactData(params.Data)
	if err != nil {
		return nil, err
	}

	if err := artifact.replaceData(tx, dataJSON, params); err != nil {
		return nil, err
	}
	if err := recordArtifactVersion(tx, artifact, params.Run); err != nil {
		return nil, err
	}

	return artifact, nil
}

func (a *FactoryWorkOrderArtifact) replaceData(tx *gorm.DB, data datatypes.JSON, params FactoryWorkOrderArtifactParams) error {
	updates := map[string]any{"data": data}
	planningSpec := a.isPlanningSpec()
	if planningSpec || params.CreatedBy == nil {
		// A machine update can replace content on a row first created by a user.
		updates["created_by_id"] = params.CreatedBy
	}
	if planningSpec {
		updates["plan_publication_verified"] = params.publishedPlan
	}
	if err := tx.Model(a).Updates(updates).Error; err != nil {
		return err
	}
	a.Data = data
	if planningSpec || params.CreatedBy == nil {
		a.CreatedByID = params.CreatedBy
		a.CreatedBy = nil
	}
	if planningSpec {
		a.PlanPublicationVerified = params.publishedPlan
	}
	return nil
}

// AsPublishedPlan marks a plan that a runner task wrote through its
// credential redactor. Call it only after the caller redacted the key and data.
func (params FactoryWorkOrderArtifactParams) AsPublishedPlan() FactoryWorkOrderArtifactParams {
	params.publishedPlan = true
	return params
}

func (params FactoryWorkOrderArtifactParams) redact() FactoryWorkOrderArtifactParams {
	if params.publishedPlan {
		return params // Publication already redacted the body and restored authorized file references.
	}
	params.Key = redaction.CredentialForms(params.Key)
	params.Data = redaction.ObjectStrings(params.Data, redaction.CredentialForms)
	return params
}

func findFactoryWorkOrderArtifactByKey(
	tx *gorm.DB,
	organizationID, factoryID uuid.UUID,
	key string,
) (*FactoryWorkOrderArtifact, error) {
	trimmedKey := strings.TrimSpace(key)
	if trimmedKey == "" {
		return nil, fmt.Errorf("%w: artifact key is required", ErrFactoryWorkOrderArtifactInvalid)
	}

	var artifact FactoryWorkOrderArtifact
	err := tx.
		Where("organization_id = ? AND factory_id = ? AND key = ?", organizationID, factoryID, trimmedKey).
		First(&artifact).
		Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryWorkOrderArtifactNotFound
		}
		return nil, err
	}

	return &artifact, nil
}

// validateArtifactData enforces the required-field rules for each
// artifact type (shared by CreateArtifact and UpdateArtifactData so a
// later merge can't drift from what a fresh attach requires) plus the
// URL-scheme guard that applies regardless of type.
func validateArtifactData(artifactType string, data map[string]any) error {
	switch artifactType {
	case FactoryWorkOrderArtifactTypeMarkdown:
		if extractArtifactString(data, "body") == "" {
			return fmt.Errorf("%w: markdown artifacts require data.body", ErrFactoryWorkOrderArtifactInvalid)
		}
	case FactoryWorkOrderArtifactTypeBranch:
		if extractArtifactString(data, "name") == "" {
			return fmt.Errorf("%w: branch artifacts require data.name", ErrFactoryWorkOrderArtifactInvalid)
		}
	case FactoryWorkOrderArtifactTypeLink:
		if extractArtifactString(data, "url") == "" {
			return fmt.Errorf("%w: link artifacts require a url", ErrFactoryWorkOrderArtifactInvalid)
		}
	case FactoryWorkOrderArtifactTypeFile:
		if extractArtifactString(data, "fileId") == "" ||
			extractArtifactString(data, "filename") == "" ||
			extractArtifactString(data, "contentType") == "" ||
			extractArtifactString(data, "title") == "" ||
			extractArtifactString(data, "url") == "" {
			return fmt.Errorf("%w: file artifacts require fileId, filename, contentType, title, and url", ErrFactoryWorkOrderArtifactInvalid)
		}
		if _, err := uuid.Parse(extractArtifactString(data, "fileId")); err != nil {
			return fmt.Errorf("%w: file artifacts require a valid fileId", ErrFactoryWorkOrderArtifactInvalid)
		}
		if !IsAllowedArtifactContentType(extractArtifactString(data, "contentType")) {
			return fmt.Errorf("%w: file artifact content type is not supported", ErrFactoryWorkOrderArtifactInvalid)
		}
		if size, ok := extractArtifactSize(data); !ok || size <= 0 || size > int64(MaxArtifactFileBytes) {
			return fmt.Errorf("%w: file artifacts require a valid sizeBytes", ErrFactoryWorkOrderArtifactInvalid)
		}
	default:
		return fmt.Errorf("%w: unknown artifact type %q", ErrFactoryWorkOrderArtifactInvalid, artifactType)
	}

	// `data.url` lands in a clickable `href` for every artifact type the
	// UI knows about (extractArtifactUrl reads it unconditionally), so
	// reject non-http(s) schemes here rather than only inside the PR
	// branch — no caller should be able to smuggle `javascript:` past
	// the model.
	if artifactURL := extractArtifactString(data, "url"); artifactURL != "" {
		if !isSafeArtifactURL(artifactURL) {
			return fmt.Errorf("%w: artifact url must be http(s)", ErrFactoryWorkOrderArtifactInvalid)
		}
	}

	return nil
}

// isSafeArtifactURL requires an absolute http(s) URL with a host —
// rejects `javascript:`, `data:`, `file:`, `mailto:`, and protocol-
// relative URLs.
func isSafeArtifactURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}

	return parsed.Host != ""
}

func encodeGuardedArtifactData(data map[string]any) (datatypes.JSON, error) {
	dataJSON, err := encodeArtifactData(data)
	if err != nil {
		return nil, err
	}
	if len(dataJSON) > MaxFactoryWorkOrderArtifactDataBytes {
		return nil, fmt.Errorf(
			"%w: artifact data exceeds %d bytes",
			ErrFactoryWorkOrderArtifactInvalid,
			MaxFactoryWorkOrderArtifactDataBytes,
		)
	}

	return dataJSON, nil
}

func encodeArtifactData(data map[string]any) (datatypes.JSON, error) {
	if len(data) == 0 {
		return datatypes.JSON([]byte("{}")), nil
	}

	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}

	return datatypes.JSON(encoded), nil
}

func extractArtifactString(data map[string]any, key string) string {
	if len(data) == 0 {
		return ""
	}

	raw, ok := data[key]
	if !ok {
		return ""
	}

	value, ok := raw.(string)
	if !ok {
		return ""
	}

	return strings.TrimSpace(value)
}

func extractArtifactSize(data map[string]any) (int64, bool) {
	switch value := data["sizeBytes"].(type) {
	case int:
		return int64(value), true
	case int32:
		return int64(value), true
	case int64:
		return value, true
	case float64:
		if value != float64(int64(value)) {
			return 0, false
		}
		return int64(value), true
	case json.Number:
		size, err := value.Int64()
		return size, err == nil
	default:
		return 0, false
	}
}

func validateOptionalTimestamp(data map[string]any, key string) error {
	raw := extractArtifactString(data, key)
	if raw == "" {
		return nil
	}
	if _, err := time.Parse(time.RFC3339, raw); err != nil {
		return fmt.Errorf("%w: %s must be RFC3339 (got %q)", ErrFactoryWorkOrderArtifactInvalid, key, raw)
	}
	return nil
}
