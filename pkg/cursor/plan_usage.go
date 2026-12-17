package cursor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

const maxPlanUsageBytes = 64 << 10

type PlanUsage struct {
	PercentUsed            *float64
	GrokModelsUsedPercent  *float64
	OtherModelsUsedPercent *float64
	PeriodEnd              time.Time
}

// PlanUsage reads the member's account directly. Keep this path out of the
// runner proxy because a task must not have access to account usage.
func (p *Provider) PlanUsage(ctx context.Context, version, key string) (*PlanUsage, error) {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	token, err := p.Access(ctx, version, key)
	if err != nil {
		return nil, err
	}

	const path = "/aiserver.v1.DashboardService/GetCurrentPeriodUsage"
	headers := http.Header{"Content-Type": {"application/json"}, "Connect-Protocol-Version": {"1"}}
	resp, err := p.postRPC(ctx, path, version, token, []byte("{}"), headers)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return readPlanUsage(resp.Body)
}

func readPlanUsage(body io.Reader) (*PlanUsage, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxPlanUsageBytes+1))
	if err != nil || len(raw) > maxPlanUsageBytes {
		return nil, errProvider
	}
	var report struct {
		Enabled           *bool
		BillingCycleStart json.Number
		BillingCycleEnd   json.Number
		PlanUsage         struct {
			TotalPercentUsed *float64
			AutoPercentUsed  *float64
			APIPercentUsed   *float64
		}
	}
	if json.Unmarshal(raw, &report) != nil || (report.Enabled != nil && !*report.Enabled) {
		return nil, errProvider
	}
	// Cursor calls the Grok Models and Other Models allowances Auto and API.
	plan := &PlanUsage{
		PercentUsed:            validPercent(report.PlanUsage.TotalPercentUsed),
		GrokModelsUsedPercent:  validPercent(report.PlanUsage.AutoPercentUsed),
		OtherModelsUsedPercent: validPercent(report.PlanUsage.APIPercentUsed),
	}
	if plan.PercentUsed == nil && (plan.GrokModelsUsedPercent == nil || plan.OtherModelsUsedPercent == nil) {
		return nil, errProvider
	}
	start, startErr := report.BillingCycleStart.Int64()
	end, endErr := report.BillingCycleEnd.Int64()
	now := time.Now().UnixMilli()
	if startErr != nil || endErr != nil || start <= 0 || start > now || end <= now {
		return nil, errProvider
	}
	periodEnd := time.UnixMilli(end).UTC()
	if periodEnd.Year() > 9999 {
		return nil, errProvider
	}
	plan.PeriodEnd = periodEnd
	return plan, nil
}

func validPercent(percent *float64) *float64 {
	if percent == nil || *percent < 0 || *percent > 100 {
		return nil
	}
	return percent
}
