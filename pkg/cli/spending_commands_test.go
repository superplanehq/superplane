package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ghodss/yaml"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/commands/spending"
)

func TestSpendingListRatesSelectsPriceBook(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	currentTime := now.Format(time.RFC3339)
	historicalTime := now.AddDate(0, -1, 0).Format(time.RFC3339)
	for _, tc := range []struct {
		name, requested, version, effectiveAt, format   string
		input, output, cacheRead, cacheWrite, reasoning int
	}{
		{"default current", "", "2026-10-01.1", currentTime, "json", 29, 31, 0, 7, 0},
		{"explicit historical", "2026-09-01.1", "2026-09-01.1", historicalTime, "json", 17, 0, 3, 0, 5},
		{"provider source", "2026-09-01.1+provider", "2026-09-01.1", historicalTime, "yaml", 17, 0, 3, 0, 5},
		{"subscription source", "2026-09-01.1+subscription", "2026-09-01.1", historicalTime, "text", 17, 0, 3, 0, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := fmt.Sprintf(`{"provider":"openrouter","match_key":"openai/gpt-4o","match_mode":"exact","input_cents_per_million":%d,"output_cents_per_million":%d,"cache_read_cents_per_million":%d,"cache_write_cents_per_million":%d,"reasoning_cents_per_million":%d}`, tc.input, tc.output, tc.cacheRead, tc.cacheWrite, tc.reasoning)
			query := url.Values{"stored_only": {"true"}, "provider": {" OPENROUTER "}, "model": {"openrouter/openai/gpt-4o"}}
			args := []string{"--installation", "--provider", " OPENROUTER ", "--model", "openrouter/openai/gpt-4o", "--output", tc.format}
			if tc.requested != "" {
				args = append(args, "--version", tc.requested)
				query.Set("version", tc.version)
			}
			payload := fmt.Sprintf(`{"version":%q,"effective_at":%q,"stored_only":true,"models":[%s],"vms":[{"match_key":"e1-large-amd64"}]}`, tc.version, tc.effectiveAt, row)
			out, err := executeSpendingListRates(t, args, query, http.StatusOK, payload)
			require.NoError(t, err)
			if tc.format == "text" {
				assert.Contains(t, out, tc.version)
				assert.Contains(t, out, tc.effectiveAt)
				assert.Contains(t, out, "USD cents per million tokens")
				assert.Contains(t, out, "CACHE_READ")
				assert.Contains(t, out, "CACHE_WRITE")
				assert.Contains(t, out, "REASONING")
				lines := strings.Split(strings.TrimSpace(out), "\n")
				assert.Equal(t, strings.Fields("openrouter openai/gpt-4o exact 17 0 3 0 5"), strings.Fields(lines[len(lines)-1]))
				return
			}
			if tc.format == "yaml" {
				jsonOutput, err := yaml.YAMLToJSON([]byte(out))
				require.NoError(t, err)
				out = string(jsonOutput)
			}
			require.JSONEq(t, fmt.Sprintf(`{"version":%q,"effective_at":%q,"units":"USD cents per million tokens","models":[%s]}`, tc.version, tc.effectiveAt, row), out)
		})
	}
}

func TestSpendingListRatesReportsEmptyMatch(t *testing.T) {
	effectiveAt := time.Now().UTC().Format(time.RFC3339)
	query := url.Values{"stored_only": {"true"}, "model": {"unlisted-model"}}
	response := fmt.Sprintf(`{"version":"selected","effective_at":%q,"stored_only":true,"models":[]}`, effectiveAt)
	out, err := executeSpendingListRates(t, []string{"--installation", "--model", "unlisted-model"}, query, http.StatusOK, response)
	require.NoError(t, err)
	require.JSONEq(t, fmt.Sprintf(`{"version":"selected","effective_at":%q,"units":"USD cents per million tokens","models":[]}`, effectiveAt), out)
}

func TestSpendingListRatesErrorsWithoutReturningRates(t *testing.T) {
	for _, tc := range []struct {
		name                string
		args                []string
		version             string
		status              int
		response, errorText string
	}{
		{name: "missing scope", errorText: "--installation is required"},
		{name: "false scope", args: []string{"--installation=false"}, errorText: "--installation is required"},
		{name: "explicit empty version", args: []string{"--installation", "--version="}, errorText: "--version"},
		{name: "empty base", args: []string{"--installation", "--version", "+provider"}, errorText: "--version"},
		{name: "access denied", args: []string{"--installation"}, status: http.StatusForbidden, errorText: "403 Forbidden"},
		{name: "access redirect", args: []string{"--installation"}, status: http.StatusFound, errorText: "302 Found"},
		{name: "missing version with unknown suffix", args: []string{"--installation", "--version", "missing+custom &/?"}, version: "missing+custom &/?", status: http.StatusNotFound, errorText: `"missing+custom &/?"`},
		{name: "strip one suffix", args: []string{"--installation", "--version", "missing+provider+subscription"}, version: "missing+provider", status: http.StatusNotFound, errorText: `"missing+provider"`},
		{name: "mismatched version", args: []string{"--installation", "--version", "missing"}, version: "missing", status: http.StatusOK, response: `{"stored_only":true,"version":"current","models":[{"provider":"openai"}]}`, errorText: `"missing"`},
		{name: "stored-only lookup unsupported", args: []string{"--installation"}, status: http.StatusOK, response: `{"version":"current","models":[{"provider":"openai"}]}`, errorText: "stored price book rates"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var query url.Values
			if tc.status != 0 {
				query = url.Values{"stored_only": {"true"}}
				if tc.version != "" {
					query.Set("version", tc.version)
				}
			}
			out, err := executeSpendingListRates(t, tc.args, query, tc.status, tc.response)
			require.ErrorContains(t, err, tc.errorText)
			assert.Empty(t, out)
		})
	}
}

func executeSpendingListRates(t *testing.T, args []string, query url.Values, status int, response string) (string, error) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/admin/api/price-books", r.URL.Path)
		assert.Equal(t, "Bearer credential", r.Header.Get("Authorization"))
		assert.Equal(t, query, r.URL.Query())
		if query == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if status == http.StatusFound {
			w.Header().Set("Location", "/login")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	defer server.Close()
	t.Setenv(EnvURL, server.URL)
	t.Setenv(EnvToken, "credential")

	root := &cobra.Command{Use: "superplane", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().String("output", "json", "")
	root.AddCommand(spending.NewCommand(identityBindOptions()))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs(append([]string{"spending", "list-rates"}, args...))
	err := root.Execute()
	if query == nil {
		assert.Zero(t, requests.Load())
	} else {
		assert.EqualValues(t, 1, requests.Load())
	}
	return out.String(), err
}
