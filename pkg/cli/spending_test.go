package cli

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSpendingDoesNotFollowInstallationRedirects(t *testing.T) {
	setupViper(t)
	t.Setenv("HOME", t.TempDir())
	var requests, redirected atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/admin/api/installation/spending/usage" {
			requests.Add(1)
			http.Redirect(w, r, "/api/v1/me", http.StatusTemporaryRedirect)
			return
		}
		redirected.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	t.Setenv(EnvURL, server.URL)
	t.Setenv(EnvToken, "test-personal-token")

	cmd, _, err := RootCmd.Find([]string{"spending", "list-usage"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cmd.Flags().Set("installation", "false")) })
	_, err = executeOrganizationCLI(t, "spending", "list-usage", "--installation")
	require.Error(t, err)
	require.EqualValues(t, 1, requests.Load())
	require.Zero(t, redirected.Load())
}
