//go:build linux

package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"golang.org/x/sys/unix"
	"gorm.io/gorm"
)

func TestCLISignInRenewalLifecycle(t *testing.T) {
	steps := &cliSetupSteps{t: t, session: ctx.NewSession(t), dir: t.TempDir()}
	renewal := steps.proxyCLIRenewal()
	steps.signInWithoutMemberships(renewal.url)
	steps.ageCLICredentials(30)
	steps.runConcurrentRenewalCommands(renewal)
	for range 6 {
		steps.ageCLICredentials(30)
		steps.requireCLIIdentity()
	}
	steps.ageCLICredentials(180)
	output, err := steps.cli("whoami").CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(output), "Run superplane auth login again")
}

func (s *cliSetupSteps) ageCLICredentials(days int) {
	s.t.Helper()
	// Age both copies of the deadlines. The browser's original proof is never renewed.
	db := database.DB(s.t.Context())
	result := db.Model(&models.CLIDeviceSession{}).Where("account_id = ? AND state = ?", s.session.Account.ID, models.CLIDeviceRedeemed).Updates(map[string]any{
		"session_started_at":       gorm.Expr("session_started_at - (? * interval '24 hours')", days),
		"session_expires_at":       gorm.Expr("session_expires_at - (? * interval '24 hours')", days),
		"refresh_token_expires_at": gorm.Expr("refresh_token_expires_at - (? * interval '24 hours')", days),
	})
	require.NoError(s.t, result.Error)
	require.EqualValues(s.t, 1, result.RowsAffected)

	files, err := filepath.Glob(filepath.Join(s.dir, ".superplane.yaml.credentials", "*"))
	require.NoError(s.t, err)
	require.Len(s.t, files, 1)
	// #nosec G304 -- the CLI writes its fixture credential inside t.TempDir.
	raw, err := os.ReadFile(files[0])
	require.NoError(s.t, err)
	var record map[string]json.RawMessage
	require.NoError(s.t, json.Unmarshal(raw, &record))
	for _, field := range []string{"access_expires_at", "refresh_expires_at"} {
		var expires time.Time
		require.NoError(s.t, json.Unmarshal(record[field], &expires))
		record[field], err = json.Marshal(expires.Add(-time.Duration(days) * 24 * time.Hour))
		require.NoError(s.t, err)
	}
	raw, err = json.Marshal(record)
	require.NoError(s.t, err)
	require.NoError(s.t, os.WriteFile(files[0], raw, 0o600))
}

type cliRenewalBarrier struct {
	url       string
	arrived   chan struct{}
	release   chan struct{}
	refreshes atomic.Int32
}

func (s *cliSetupSteps) proxyCLIRenewal() *cliRenewalBarrier {
	s.t.Helper()
	target, err := url.Parse(s.session.BaseURL)
	require.NoError(s.t, err)
	proxy := httputil.NewSingleHostReverseProxy(target)
	barrier := &cliRenewalBarrier{arrived: make(chan struct{}), release: make(chan struct{})}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == cliauth.RefreshPath && barrier.refreshes.Add(1) == 1 {
			close(barrier.arrived)
			select {
			case <-barrier.release:
			case <-r.Context().Done():
				return
			case <-s.t.Context().Done():
				// The test failed before release. Return so that server.Close can finish.
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	s.t.Cleanup(server.Close)
	barrier.url = server.URL
	return barrier
}

func (s *cliSetupSteps) runConcurrentRenewalCommands(barrier *cliRenewalBarrier) {
	s.t.Helper()
	start := func() (*exec.Cmd, *bytes.Buffer) {
		command := s.cli("whoami")
		output := new(bytes.Buffer)
		command.Stdout, command.Stderr = output, output
		require.NoError(s.t, command.Start())
		s.t.Cleanup(func() {
			if command.ProcessState == nil {
				_ = command.Process.Kill()
				_ = command.Wait()
			}
		})
		return command, output
	}
	first, firstOutput := start()
	select {
	case <-barrier.arrived:
	case <-time.After(10 * time.Second):
		s.t.Fatal("the first CLI process did not send a refresh request")
	}

	// Watch after the first process has entered refresh. The next open shows
	// that the second process reached renewal before the first saved its result.
	locks, err := filepath.Glob(filepath.Join(s.dir, ".credential-*.lock"))
	require.NoError(s.t, err)
	require.Len(s.t, locks, 1)
	watch, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	require.NoError(s.t, err)
	defer unix.Close(watch)
	_, err = unix.InotifyAddWatch(watch, locks[0], unix.IN_OPEN)
	require.NoError(s.t, err)
	second, secondOutput := start()
	require.Eventually(s.t, func() bool {
		var event [unix.SizeofInotifyEvent]byte
		n, _ := unix.Read(watch, event[:])
		return n > 0 || barrier.refreshes.Load() > 1
	}, 5*time.Second, 10*time.Millisecond, "the second CLI process did not reach renewal")
	close(barrier.release)

	require.NoError(s.t, first.Wait(), firstOutput.String())
	require.NoError(s.t, second.Wait(), secondOutput.String())
	require.Contains(s.t, firstOutput.String(), s.session.Account.Email)
	require.Contains(s.t, secondOutput.String(), s.session.Account.Email)
	require.EqualValues(s.t, 1, barrier.refreshes.Load(), "the two processes must share a single refresh request")
}

func (s *cliSetupSteps) requireCLIIdentity() {
	s.t.Helper()
	output, err := s.cli("whoami").CombinedOutput()
	require.NoError(s.t, err, string(output))
	require.Contains(s.t, string(output), s.session.Account.Email)
}
