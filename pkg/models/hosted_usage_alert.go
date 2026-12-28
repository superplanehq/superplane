package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// HostedUsageRules notify operators. They never participate in access or billing decisions.
type HostedUsageRules struct {
	AISpendCents  int `json:"aiSpendCents"`
	RunnerMinutes int `json:"runnerMinutes"`
}

type HostedUsageAlert struct {
	OrganizationID  uuid.UUID `gorm:"primaryKey"`
	ObservedAt      time.Time
	ModelCostMicros int64
	ModelTokens     int64
	RunnerSeconds   int64
	RunningTasks    int64
	NotifyAfter     *time.Time
}

// QueueAlerts uses model charges from the ledger. Runner tasks include live
// work and canvases outside workspaces, which the billing ledger omits.
// Retain one snapshot per organization. Never replace an undelivered alert.
func (rules HostedUsageRules) QueueAlerts(tx *gorm.DB, now time.Time) error {
	start := now.Add(-time.Hour)
	return tx.Exec(`
		WITH usage AS (
			SELECT organization_id, cost_micros, total_tokens, 0 AS seconds, 0 AS running
			FROM workspace_usage_events
			WHERE usage_kind = 'model' AND funding_source = 'hosted'
			  AND occurred_at > @start AND occurred_at <= @now
			UNION ALL
			SELECT t.organization_id, 0, 0,
				EXTRACT(EPOCH FROM LEAST(t.finished_at, @now) - GREATEST(t.started_at, @start)),
				CASE WHEN t.finished_at IS NULL THEN 1 ELSE 0 END
			FROM runner_tasks t JOIN runner_fleets f ON f.id = t.fleet_id
			WHERE f.scope_type = 'installation' AND t.backend = 'integrated'
			  AND t.started_at IS NOT NULL AND t.started_at <= @now
			  AND (t.finished_at > @start OR (t.finished_at IS NULL AND t.state = 'running'))
		)
		INSERT INTO hosted_usage_alerts
			(organization_id, observed_at, model_cost_micros, model_tokens, runner_seconds, running_tasks, notify_after)
		SELECT u.organization_id, @now, SUM(cost_micros), SUM(total_tokens),
		       FLOOR(SUM(seconds)), SUM(running), @now
		FROM usage u JOIN organizations o ON o.id = u.organization_id
		WHERE o.deleted_at IS NULL
		GROUP BY u.organization_id
		HAVING SUM(cost_micros) >= @cents * 10000::bigint OR SUM(seconds) >= @minutes * 60::bigint
		ORDER BY u.organization_id
		ON CONFLICT (organization_id) DO UPDATE SET
			observed_at = EXCLUDED.observed_at, model_cost_micros = EXCLUDED.model_cost_micros,
			model_tokens = EXCLUDED.model_tokens, runner_seconds = EXCLUDED.runner_seconds,
			running_tasks = EXCLUDED.running_tasks, notify_after = EXCLUDED.notify_after
		WHERE hosted_usage_alerts.notify_after IS NULL AND hosted_usage_alerts.observed_at <= @start`,
		map[string]any{"start": start, "now": now, "cents": rules.AISpendCents, "minutes": rules.RunnerMinutes}).Error
}

// ClaimHostedUsageAlert leases a pending alert across API replicas.
func ClaimHostedUsageAlert(tx *gorm.DB, now time.Time) (*HostedUsageAlert, error) {
	var alert HostedUsageAlert
	result := tx.Raw(`
		UPDATE hosted_usage_alerts SET notify_after = ?
		WHERE organization_id = (
			SELECT organization_id FROM hosted_usage_alerts WHERE notify_after <= ?
			ORDER BY notify_after LIMIT 1 FOR UPDATE SKIP LOCKED
		) RETURNING *`, now.Add(time.Minute), now).Scan(&alert)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, result.Error
	}
	return &alert, nil
}

func (a *HostedUsageAlert) MarkDelivered(tx *gorm.DB) error {
	return tx.Model(a).Where("observed_at = ?", a.ObservedAt).Update("notify_after", nil).Error
}
