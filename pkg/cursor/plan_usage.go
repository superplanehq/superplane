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
	PercentUsed float64
	PeriodEnd   time.Time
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
		PlanUsage         struct{ TotalPercentUsed *float64 }
	}
	if json.Unmarshal(raw, &report) != nil || (report.Enabled != nil && !*report.Enabled) {
		return nil, errProvider
	}
	// Spend limits and model-specific percentages do not describe the whole plan.
	percent := report.PlanUsage.TotalPercentUsed
	if percent == nil || *percent < 0 || *percent > 100 {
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
	return &PlanUsage{PercentUsed: *percent, PeriodEnd: periodEnd}, nil
}
