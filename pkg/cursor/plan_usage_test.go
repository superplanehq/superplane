package cursor

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const usageRPC = "/aiserver.v1.DashboardService/GetCurrentPeriodUsage"

func TestPlanUsageUsesMemberAccessTokenAndStaysPrivate(t *testing.T) {
	now := time.Now()
	end := now.Add(time.Hour).Truncate(time.Millisecond)
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, end.Unix())))
	token := "header." + payload + ".signature"
	p := Provider{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") == "Bearer revoked" {
			return &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody}, nil
		}
		if r.URL.Path == Exchange {
			assert.Equal(t, "Bearer fixture-key", r.Header.Get("Authorization"))
			body := fmt.Sprintf(`{"accessToken":%q}`, token)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "https://api2.cursor.sh"+usageRPC, r.URL.String())
		require.Equal(t, "Bearer "+token, r.Header.Get("Authorization"))
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		require.Equal(t, "1", r.Header.Get("Connect-Protocol-Version"))
		request, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.JSONEq(t, "{}", string(request))
		body := fmt.Sprintf(`{"billingCycleStart":"%d","billingCycleEnd":"%d","enabled":true,
			"planUsage":{"totalPercentUsed":27.5,"apiPercentUsed":0,"autoPercentUsed":85}}`,
			now.Add(-time.Hour).UnixMilli(), end.UnixMilli())
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	p.tokens = map[string]cachedToken{"version": {value: "revoked", until: end}}
	_, err := p.PlanUsage(t.Context(), "version", "fixture-key")
	require.ErrorIs(t, err, ErrCatalogAccessDenied)

	// The next read must exchange the key again after a rejected token.
	usage, err := p.PlanUsage(t.Context(), "version", "fixture-key")
	require.NoError(t, err)
	require.Equal(t, new(27.5), usage.PercentUsed)
	require.Equal(t, new(85.0), usage.GrokModelsUsedPercent)
	require.Equal(t, new(0.0), usage.OtherModelsUsedPercent)
	require.True(t, end.Equal(usage.PeriodEnd))

	require.Empty(t, Method(usageRPC))
	_, err = p.RPC(t.Context(), usageRPC, "version", token, nil, nil)
	require.Error(t, err)
}

func TestPlanUsageRequiresAnExplicitCurrentPercentage(t *testing.T) {
	now := time.Now()
	start, end := now.Add(-time.Hour).UnixMilli(), now.Add(time.Hour).UnixMilli()
	period := fmt.Sprintf(`"billingCycleStart":%d,"billingCycleEnd":%d`, start, end)
	zero := `"planUsage":{"totalPercentUsed":0}`
	valid := `{` + period + `,` + zero + `}`
	report := func(t *testing.T, status int, body string) (*PlanUsage, error) {
		t.Helper()
		p := Provider{
			tokens: map[string]cachedToken{"version": {value: "token", until: now.Add(time.Hour)}},
			Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			}),
		}
		return p.PlanUsage(t.Context(), "version", "fixture-key")
	}
	usage, err := report(t, 200, valid)
	require.NoError(t, err)
	require.Equal(t, new(0.0), usage.PercentUsed)
	require.Nil(t, usage.GrokModelsUsedPercent)
	require.Nil(t, usage.OtherModelsUsedPercent)

	usage, err = report(t, 200, `{`+period+`,"planUsage":{"autoPercentUsed":2,"apiPercentUsed":1}}`)
	require.NoError(t, err)
	require.Nil(t, usage.PercentUsed)
	require.Equal(t, new(2.0), usage.GrokModelsUsedPercent)
	require.Equal(t, new(1.0), usage.OtherModelsUsedPercent)

	usage, err = report(t, 200, `{`+period+`,"planUsage":{"autoPercentUsed":0}}`)
	require.NoError(t, err)
	require.Nil(t, usage.PercentUsed)
	require.Equal(t, new(0.0), usage.GrokModelsUsedPercent)
	require.Nil(t, usage.OtherModelsUsedPercent)

	usage, err = report(t, 200, `{`+period+`,"planUsage":{"totalPercentUsed":18,"autoPercentUsed":-1,"apiPercentUsed":101}}`)
	require.NoError(t, err)
	require.Equal(t, new(18.0), usage.PercentUsed)
	require.Nil(t, usage.GrokModelsUsedPercent)
	require.Nil(t, usage.OtherModelsUsedPercent)

	for name, body := range map[string]string{
		"disabled":           `{` + period + `,"enabled":false,` + zero + `}`,
		"expired":            fmt.Sprintf(`{"billingCycleStart":%d,"billingCycleEnd":%d,%s}`, start-1000, start, zero),
		"future":             fmt.Sprintf(`{"billingCycleStart":%d,"billingCycleEnd":%d,%s}`, end, end+1000, zero),
		"invalid end":        fmt.Sprintf(`{"billingCycleStart":%d,"billingCycleEnd":%d,%s}`, start, now.UnixNano(), zero),
		"missing percentage": `{` + period + `,"spendLimitUsage":{"overallUsed":5}}`,
		"invalid percentage": `{` + period + `,"planUsage":{"totalPercentUsed":101}}`,
		"too large":          valid + strings.Repeat(" ", 1<<20),
	} {
		t.Run(name, func(t *testing.T) {
			usage, err := report(t, 200, body)
			require.ErrorIs(t, err, errProvider)
			require.Nil(t, usage)
		})
	}
	usage, err = report(t, http.StatusTooManyRequests, "sensitive provider detail")
	require.ErrorIs(t, err, ErrRateLimited)
	require.Nil(t, usage)
}
