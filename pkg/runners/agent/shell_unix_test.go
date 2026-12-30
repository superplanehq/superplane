//go:build unix

package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func skipPTYIntegrationOnCI(t *testing.T) {
	t.Helper()
	if os.Getenv("CI") != "" {
		t.Skip("PTY tests need a working pseudo-terminal; skipped when CI is set (often EIO on /dev/ptmx)")
	}
}

func skipUnlessBash4Plus(t *testing.T) {
	t.Helper()
	out, err := exec.Command("bash", "-c", "printf '%s' \"${BASH_VERSINFO[0]}\"").Output()
	require.NoError(t, err)
	major := 0
	for _, r := range string(out) {
		if r < '0' || r > '9' {
			break
		}
		major = major*10 + int(r-'0')
	}
	if major < 4 {
		t.Skipf("sourced ERR-trap wrap needs Bash 4+ (fleet images); got Bash %s", string(out))
	}
}

// TestHostShellDirectivesEcho exercises the default production path: Bash + PTY + marker protocol.
// It requires a working PTY (typical Linux runners and normal macOS terminals). Sandboxed IDEs
// often break PTY reads; many CI builders return EIO on /dev/ptmx — skipped when env CI is set.
// Run TestHostShellPipeBundleEcho locally or on hosts with a real PTY.
// TestPTYProbeMinimal mirrors cmd/ptyprobe (bash -i + creack/pty + substring marker check).
// TestHostShellDirectivesEcho covers the real runner protocol (exact boot line + directives).
func TestRunShellPTYSessionEcho(t *testing.T) {
	skipPTYIntegrationOnCI(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash required: %v", err)
	}
	cmd := exec.Command(bash, "--norc", "--noprofile", "+m", "-i")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	code, out, err := runShellPTYSession(ctx, 128*1024, cmd, directivesFromStrings([]string{`echo 'hello'`}), nil, "")
	t.Logf("code=%d out=%q err=%v", code, out, err)
	if err != nil || code != 0 {
		t.Fatalf("runShellPTYSession: code=%d err=%v out=%q", code, err, out)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("expected hello: %q", out)
	}
}

func TestWaitForBootMarkerHonorsDeadlineWithPartialLine(t *testing.T) {
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = reader.Close() })
	go func() { _, _ = io.WriteString(writer, "starting...") }()
	// Close the pipe if the boot wait stops checking the deadline.
	fallback := time.AfterFunc(time.Second, func() { _ = writer.Close() })
	t.Cleanup(func() {
		fallback.Stop()
		_ = writer.Close()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	sess := &shellSession{reads: readPTYOutput(t.Context(), reader)}
	require.ErrorIs(t, waitForBootMarker(ctx, sess, "bootready"), context.DeadlineExceeded)
}

func TestWaitForBootMarkerPreservesOutputAfterCompleteMarkerLine(t *testing.T) {
	reads := make(chan ptyRead, 3)
	reads <- ptyRead{data: bytes.Repeat([]byte{'x'}, ptyReadSize)}
	reads <- ptyRead{data: []byte("bootready\r\necho 'bootready'\r\nboot")}
	reads <- ptyRead{data: []byte("ready\r\nnext output")}
	close(reads)

	sess := &shellSession{reads: reads}
	require.NoError(t, waitForBootMarker(t.Context(), sess, "bootready"))
	require.Equal(t, "next output", string(sess.raw))
}

func TestPTYProbeMinimal(t *testing.T) {
	skipPTYIntegrationOnCI(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash required: %v", err)
	}
	cmd := exec.Command(bash, "--norc", "--noprofile", "+m", "-i")
	m, err := pty.Start(cmd)
	if err != nil {
		t.Fatalf("pty.Start: %v", err)
	}
	defer func() { _ = m.Close() }()
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}()

	marker := fmt.Sprintf("bootready-%d", time.Now().UnixNano())
	if _, err := m.Write([]byte(fmt.Sprintf("echo '%s'\n", marker))); err != nil {
		t.Fatalf("write: %v", err)
	}

	buf := make([]byte, 4096)
	var acc []byte
	deadline := time.After(8 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("timeout acc=%q", acc)
		default:
		}
		n, rerr := m.Read(buf)
		if n > 0 {
			acc = append(acc, buf[:n]...)
			if bytes.Contains(acc, []byte(marker)) {
				return
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				t.Fatalf("EOF acc=%q", acc)
			}
			t.Fatalf("read: %v acc=%q", rerr, acc)
		}
	}
}

func TestHostShellDirectivesEcho(t *testing.T) {
	skipPTYIntegrationOnCI(t)
	if _, err := exec.LookPath("bash"); err != nil {
		t.Fatalf("bash required: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	code, out, err := runHostShellDirectives(ctx, 128*1024, t.TempDir(), []string{`echo 'hello'`}, nil, nil, "")
	t.Logf("code=%d out=%q err=%v", code, out, err)
	if err != nil || code != 0 {
		t.Fatalf("pty path (production default) failed: code=%d err=%v out=%q", code, err, out)
	}
	if out == "" || !strings.Contains(out, "hello") {
		t.Fatalf("expected hello in output: %q", out)
	}
}

func TestHostShellDirectivesExitAliasKeepsShell(t *testing.T) {
	skipPTYIntegrationOnCI(t)
	_, err := exec.LookPath("bash")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	code, out, err := runHostShellDirectives(ctx, 128*1024, dir, []string{
		fmt.Sprintf("mkdir -p %s; cd %s; export RUNNER_EXIT_MARK=kept; echo hello; exit 1; echo there", work, work),
	}, nil, nil, "")
	t.Logf("code=%d out=%q err=%v", code, out, err)

	// Session-boot alias makes top-level exit→return: clean status, shell stays up.
	assert.Equal(t, 1, code)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exit code")
	assert.NotContains(t, err.Error(), "shell closed")
	assert.Contains(t, out, "hello")
	assert.NotContains(t, out, "there")
}

func TestHostShellDirectivesExitAliasPersistsAcrossCommands(t *testing.T) {
	skipPTYIntegrationOnCI(t)
	_, err := exec.LookPath("bash")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	// Alias is installed once at session boot; a later command must still see exit→return,
	// and cd/export from a prior successful command must persist.
	code, out, err := runHostShellDirectives(ctx, 128*1024, dir, []string{
		fmt.Sprintf("mkdir -p %s; cd %s; export RUNNER_EXIT_MARK=kept; exit 0", work, work),
		`printf 'mark=%s cwd=%s\n' "$RUNNER_EXIT_MARK" "$(pwd -P)"; echo hello; exit 1; echo there`,
	}, nil, nil, "")
	t.Logf("code=%d out=%q err=%v", code, out, err)

	assert.Equal(t, 1, code)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "shell closed")
	assert.Contains(t, out, "mark=kept")
	assert.Contains(t, out, "/work")
	assert.NotContains(t, out, "there")
}

func TestHostShellDirectivesErrexitFailFastKeepsShell(t *testing.T) {
	skipPTYIntegrationOnCI(t)
	skipUnlessBash4Plus(t)
	_, err := exec.LookPath("bash")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	code, out, err := runHostShellDirectives(ctx, 128*1024, t.TempDir(), []string{
		`echo hello; false; echo there`,
	}, nil, nil, "")
	t.Logf("code=%d out=%q err=%v", code, out, err)

	assert.Equal(t, 1, code)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exit code")
	assert.NotContains(t, err.Error(), "shell closed")
	assert.Contains(t, out, "hello")
	assert.NotContains(t, out, "there")
}

func TestHostShellDirectivesErrexitPreservesStateAcrossCommands(t *testing.T) {
	skipPTYIntegrationOnCI(t)
	skipUnlessBash4Plus(t)
	_, err := exec.LookPath("bash")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	code, out, err := runHostShellDirectives(ctx, 128*1024, dir, []string{
		fmt.Sprintf("mkdir -p %s; cd %s; export RUNNER_ERR_MARK=kept", work, work),
		`printf 'mark=%s cwd=%s\n' "$RUNNER_ERR_MARK" "$(pwd -P)"`,
	}, nil, nil, "")
	t.Logf("code=%d out=%q err=%v", code, out, err)

	require.NoError(t, err)
	assert.Equal(t, 0, code)
	assert.Contains(t, out, "mark=kept")
	assert.Contains(t, out, "/work")
}

func TestEndMarkerStreamHoldback(t *testing.T) {
	t.Parallel()
	endMark := "e-0123456789abcdef-0123456789abcdef"
	tmpl := "\x01 " + endMark + " 0\n"

	tests := []struct {
		name string
		data string
		want int
	}{
		{name: "empty", data: "", want: 0},
		{name: "no marker prefix", data: "hello world\n", want: 0},
		{name: "partial SOH", data: "out\n\x01", want: 1},
		{name: "partial marker line", data: "out\n\x01 " + endMark[:8], want: len("\x01 " + endMark[:8])},
		{name: "partial nonzero exit", data: "out\n\x01 " + endMark + " 13", want: len("\x01 " + endMark + " 13")},
		{name: "complete marker withheld", data: "out\n" + tmpl, want: len(tmpl)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := endMarkerStreamHoldback([]byte(tc.data), endMark)
			if got != tc.want {
				t.Fatalf("holdback=%d want=%d data=%q", got, tc.want, tc.data)
			}
		})
	}
}

type syncLiveWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *syncLiveWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *syncLiveWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func (w *syncLiveWriter) waitContains(substr string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(w.String(), substr) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func TestRunShellPTYSessionLiveStreamsIncrementally(t *testing.T) {
	skipPTYIntegrationOnCI(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash required: %v", err)
	}
	cmd := exec.Command(bash, "--norc", "--noprofile", "+m", "-i")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	live := &syncLiveWriter{}
	done := make(chan struct{})
	var code int
	var runErr error
	go func() {
		// The captured result can end mid-line. The live log still needs the complete line.
		code, _, runErr = runShellPTYSession(ctx, 14, cmd, directivesFromStrings([]string{
			`for i in 1 2 3; do echo line$i; sleep 0.15; done`,
		}), live, "")
		close(done)
	}()

	if !live.waitContains("line1", 2*time.Second) {
		t.Fatalf("live log did not receive line1 during command; live=%q", live.String())
	}
	if strings.Contains(live.String(), "line3") {
		t.Fatalf("expected line3 only after later streaming; live=%q", live.String())
	}
	<-done
	if runErr != nil || code != 0 {
		t.Fatalf("runShellPTYSession: code=%d err=%v live=%q", code, runErr, live.String())
	}
	if !strings.Contains(live.String(), "line3") {
		t.Fatalf("expected all lines in live log; live=%q", live.String())
	}
}

type pausedPTYLog struct {
	bytes.Buffer
	blocked chan struct{}
	resume  <-chan struct{}
}

func (w *pausedPTYLog) Write(p []byte) (int, error) {
	if w.blocked != nil && bytes.Contains(p, []byte("        ")) {
		close(w.blocked)
		w.blocked = nil
		<-w.resume
	}
	return w.Buffer.Write(p)
}

func TestRunShellPTYSessionBackpressuresTaskUntilLogResumes(t *testing.T) {
	skipPTYIntegrationOnCI(t)
	bash, err := exec.LookPath("bash")
	require.NoError(t, err)
	cmd := exec.Command(bash, "--norc", "--noprofile", "+m", "-i")
	cmd.Dir = t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	blocked, resume := make(chan struct{}), make(chan struct{})
	live := &pausedPTYLog{blocked: blocked, resume: resume}
	resumed := sync.OnceFunc(func() { close(resume) })
	defer resumed()
	const outputSize = 1024 * 1024
	done := make(chan error, 1)
	go func() {
		_, _, err := runShellPTYSession(ctx, 128, cmd, directivesFromStrings([]string{
			fmt.Sprintf(`printf 'BEGIN:'; printf '%%*s' %d ''; printf ':END\n'; : > finished`, outputSize),
		}), live, "")
		done <- err
	}()

	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal("PTY output did not reach the log writer")
	}
	assert.Never(t, func() bool {
		_, err := os.Stat(filepath.Join(cmd.Dir, "finished"))
		return err == nil
	}, time.Second, 10*time.Millisecond, "task finished while its log writer was blocked")
	resumed()
	require.NoError(t, <-done)
	_, output, found := strings.Cut(live.String(), "BEGIN: ")
	require.True(t, found, "missing start of streamed output")
	payload, _, found := strings.Cut(output, ":END\r\n")
	require.True(t, found, "missing end of streamed output")
	require.Len(t, payload, outputSize-1)
	require.Empty(t, strings.Trim(payload, " "))
}

func TestRunShellPTYSessionWritesCommandEndWhenContextCanceled(t *testing.T) {
	skipPTYIntegrationOnCI(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatalf("bash required: %v", err)
	}
	cmd := exec.Command(bash, "--norc", "--noprofile", "+m", "-i")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	live := &syncLiveWriter{}
	done := make(chan struct{})
	var code int
	var runErr error
	go func() {
		code, _, runErr = runShellPTYSession(ctx, 128*1024, cmd, directivesFromStrings([]string{
			`printf '\x72\x75\x6e\x6e\x65\x72\x2d\x62\x65\x66\x6f\x72\x65\x2d\x6f\x75\x74\x70\x75\x74\n'; sleep 30; printf '\x72\x75\x6e\x6e\x65\x72\x2d\x61\x66\x74\x65\x72\x2d\x6f\x75\x74\x70\x75\x74\n'`,
		}), live, "")
		close(done)
	}()

	if !live.waitContains("runner-before-output", 2*time.Second) {
		t.Fatalf("live log did not receive command output; live=%q", live.String())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("runShellPTYSession did not stop after context cancellation; live=%q", live.String())
	}

	if code != 1 || runErr == nil {
		t.Fatalf("runShellPTYSession: code=%d err=%v live=%q", code, runErr, live.String())
	}
	if !strings.Contains(live.String(), `"type":"cmd_end"`) || !strings.Contains(live.String(), `"status":"failed"`) {
		t.Fatalf("expected failed cmd_end in live log; live=%q", live.String())
	}
	if strings.Contains(live.String(), "runner-after-output") {
		t.Fatalf("command continued after cancellation; live=%q", live.String())
	}
}

// TestHostShellPipeBundleEcho covers RUNNER_SHELL_USE_PIPE only: non-PTY bundle execution.
// Production EC2 workers should not set that env; this is an explicit escape hatch + regression test.
func TestHostShellPipeBundleEcho(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Fatalf("bash required: %v", err)
	}
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	code, out, err := runHostShellDirectives(ctx, 128*1024, t.TempDir(), []string{`echo 'hello'`}, nil, nil, "")
	t.Logf("code=%d out=%q err=%v", code, out, err)
	if err != nil || code != 0 {
		t.Fatalf("pipe bundle path failed: code=%d err=%v out=%q", code, err, out)
	}
	if out == "" || !strings.Contains(out, "hello") {
		t.Fatalf("expected hello in output: %q", out)
	}
}

func TestHostShellPipeCancellationStopsChildHoldingOutput(t *testing.T) {
	t.Run("while Bash runs", func(t *testing.T) {
		checkPipeCancellation(t, `bash -c 'touch started; sleep 10'`)
	})
	t.Run("after Bash exits", func(t *testing.T) {
		checkPipeCancellation(t, `(while kill -0 "$$" 2>/dev/null; do sleep 0.02; done; touch started; sleep 10) &`)
	})
}

func checkPipeCancellation(t *testing.T, script string) {
	t.Helper()
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := runHostShellDirectives(ctx, 1024, dir, []string{script}, nil, nil, "")
		done <- err
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "started"))
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled runner still waits for the child output pipe")
	}
}

func TestHostShellPipeBundleEmitsCommandMarkers(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Fatalf("bash required: %v", err)
	}
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var live bytes.Buffer
	code, out, err := runHostShellDirectiveList(ctx, 128*1024, t.TempDir(), []shellDirective{{
		Text:    "Say hello",
		Shell:   `echo 'hello'`,
		Kind:    "bash",
		Preview: "echo hello",
	}}, nil, &live, "")
	if err != nil || code != 0 {
		t.Fatalf("pipe bundle path failed: code=%d err=%v out=%q", code, err, out)
	}
	log := live.String()
	if !strings.Contains(log, `"type":"cmd_start"`) || !strings.Contains(log, `"kind":"bash"`) {
		t.Fatalf("expected cmd_start in live log; live=%q", log)
	}
	if !strings.Contains(log, `"type":"cmd_end"`) || !strings.Contains(log, `"status":"passed"`) {
		t.Fatalf("expected passed cmd_end in live log; live=%q", log)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("expected hello in output: %q", out)
	}
}

func TestHostShellPipeResetsCwdBeforeEachCommand(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Fatalf("bash required: %v", err)
	}
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")

	workDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(workDir, "repo"), 0755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	code, out, err := runHostShellDirectives(ctx, 128*1024, workDir, []string{
		`cd repo`,
		`test -d repo && echo found`,
	}, nil, nil, "")
	if err != nil || code != 0 {
		t.Fatalf("pipe cwd reset: code=%d err=%v out=%q", code, err, out)
	}
	if !strings.Contains(out, "found") {
		t.Fatalf("output = %q, want repo visible from launch dir", out)
	}
}
