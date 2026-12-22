package models

import (
	"bytes"
	"crypto/sha256"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cursor"
	"gorm.io/gorm"
)

type CursorMemberUsage struct {
	OwnerUserID uuid.UUID
	Name        string
	Email       string
	CursorPlanSnapshot
}

type CursorPlanSnapshot struct {
	PlanUsedPercent        *float64
	GrokModelsUsedPercent  *float64
	OtherModelsUsedPercent *float64
	PlanPeriodEnd          *time.Time
	UsageObservedAt        *time.Time
}

// CurrentPlanUsage omits stale readings after an older API replaces credentials
// or updates only the total.
func (c *CursorConnection) CurrentPlanUsage(now time.Time) *CursorPlanSnapshot {
	if c.Status(now) != "ready" || c.PlanPeriodEnd == nil || !c.PlanPeriodEnd.After(now) || c.UsageObservedAt == nil {
		return nil
	}
	version := sha256.Sum256(c.CredentialCiphertext)
	if !bytes.Equal(c.UsageCredentialVersion, version[:]) {
		return nil
	}
	snapshot := c.CursorPlanSnapshot
	if c.ModelUsageObservedAt == nil || !c.ModelUsageObservedAt.Equal(*snapshot.UsageObservedAt) {
		snapshot.GrokModelsUsedPercent = nil
		snapshot.OtherModelsUsedPercent = nil
	}
	return &snapshot
}

// StorePlanUsage ignores responses for a replaced account and older requests
// that completed after a more recent check.
func (c *CursorConnection) StorePlanUsage(db *gorm.DB, plan cursor.PlanUsage, observedAt time.Time) (bool, error) {
	version := sha256.Sum256(c.CredentialCiphertext)
	result := db.Model(c).
		Where("sha256(credential_ciphertext) = ? AND credential_expires_at > clock_timestamp()", version[:]).
		Where("usage_credential_version IS DISTINCT FROM ? OR usage_observed_at < ?", version[:], observedAt).
		UpdateColumns(map[string]any{
			"plan_used_percent":         plan.PercentUsed,
			"grok_models_used_percent":  plan.GrokModelsUsedPercent,
			"other_models_used_percent": plan.OtherModelsUsedPercent,
			"plan_period_end":           plan.PeriodEnd,
			"usage_observed_at":         observedAt,
			"model_usage_observed_at":   observedAt,
			"usage_credential_version":  version[:],
		})
	return result.RowsAffected > 0, result.Error
}

// ListCursorMemberUsage includes connected members even before the first
// usage check. An older API instance can replace a credential during rollout.
func ListCursorMemberUsage(tx *gorm.DB, orgID uuid.UUID) ([]CursorMemberUsage, error) {
	if _, err := FindOrganizationByIDInTransaction(tx, orgID.String()); err != nil {
		return nil, err
	}
	var members []CursorMemberUsage
	err := readyCursorConnections(tx, orgID).
		Select(`owner_user_id, users.name, users.email, snapshot.*`).
		Joins(`LEFT JOIN LATERAL (
			SELECT plan_used_percent, plan_period_end, usage_observed_at,
				CASE WHEN model_usage_observed_at = usage_observed_at THEN grok_models_used_percent END AS grok_models_used_percent,
				CASE WHEN model_usage_observed_at = usage_observed_at THEN other_models_used_percent END AS other_models_used_percent
			WHERE usage_credential_version = sha256(credential_ciphertext) AND plan_period_end > statement_timestamp()
		) AS snapshot ON true`).
		Order("owner_user_id").Scan(&members).Error
	return members, err
}

// CursorPlanConnection checks member and credential eligibility as a new run does.
// Release the locks before the caller contacts Cursor.
func CursorPlanConnection(db *gorm.DB, orgID, memberID uuid.UUID) (*CursorConnection, error) {
	var connection *CursorConnection
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		connection, err = cursorRunConnection(tx, orgID, memberID)
		return err
	})
	return connection, err
}

// Look up the original funding member even after reassignment. Include
// successful runs so a later success clears an earlier recovery message.
func LatestCursorFailureReason(tx *gorm.DB, orgID, memberID uuid.UUID, since time.Time) (string, error) {
	var reason string
	err := tx.Table("workflow_node_executions e").
		Select("COALESCE(e.metadata->?->>'failureReason', '')", CursorResultKey).
		Joins("JOIN workflows w ON w.id = e.workflow_id").
		Where("w.organization_id = ? AND w.factory_id IS NOT NULL", orgID).
		Where("e.state = ? AND e.created_at >= ?", CanvasNodeExecutionStateFinished, since).
		Where("e.metadata->>? = ? AND e.metadata->? IS NOT NULL", CursorFundingOwnerKey, memberID.String(), CursorResultKey).
		Order("e.updated_at DESC, e.id DESC").Limit(1).Scan(&reason).Error
	return reason, err
}
