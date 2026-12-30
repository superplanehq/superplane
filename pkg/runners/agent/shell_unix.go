//go:build unix

package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
)

// usePipeShell is true when RUNNER_SHELL_USE_PIPE is set: host directives run as a single non-PTY
// bash script bundle. Default (unset) is PTY + markers — what production EC2 runners use. The
// env var exists for broken-PTY environments and is covered by TestHostShellPipeBundleEcho.
func usePipeShell() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("RUNNER_SHELL_USE_PIPE")))
	switch v {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func runHostShellDirectives(ctx context.Context, maxOut int, workDir string, scripts []string, env []string, live io.Writer, resultHostPath string) (int, string, error) {
	return runHostShellDirectiveList(ctx, maxOut, workDir, directivesFromStrings(scripts), env, live, resultHostPath)
}

func runHostShellDirectiveList(ctx context.Context, maxOut int, workDir string, directives []shellDirective, env []string, live io.Writer, resultHostPath string) (int, string, error) {
	bash, err := resolveBash()
	if err != nil {
		return 1, "", err
	}
	if usePipeShell() {
		return runHostShellDirectivesPipe(ctx, maxOut, workDir, bash, directives, env, live, resultHostPath)
	}
	// Plain exec.Command (not CommandContext): attaching ctx to os/exec races with creack/pty on
	// some Darwin setups; cancellation is handled inside runShellPTYSession via ctx + Process.Kill().
	// Apple bash 3.2 mishandles `+m` together with `--noediting` (option parsing surfaces as
	// `/bin/bash: --: invalid option`). Keep job-control off (`+m`) for non-interactive scripts but
	// omit `--noediting`; readline editing is irrelevant on our PTY-driven line protocol anyway.
	cmd := exec.Command(bash, "--norc", "--noprofile", "+m", "-i") // #nosec G204 -- the runner intentionally executes the configured shell.
	cmd.Dir = workDir
	applyCmdEnv(cmd, env, "")
	return runShellPTYSession(ctx, maxOut, cmd, directives, live, resultHostPath)
}

func writeDirectiveBundle(tmpRoot, workDir string, directives []shellDirective) (metaPath string, err error) {
	var meta strings.Builder
	writeLiveLogNowMsHelper(&meta)
	meta.WriteString("set +u\nset -o pipefail\n")
	for i, dir := range directives {
		hostPath := filepath.Join(tmpRoot, fmt.Sprintf("d%d.sh", i))
		if err := os.WriteFile(hostPath, []byte(dir.Shell+"\n"), 0600); err != nil {
			return "", err
		}
		writeLiveLogWrappedSource(&meta, i, dir, hostPath, workDir)
	}
	metaPath = filepath.Join(tmpRoot, "_meta.sh")
	if err := os.WriteFile(metaPath, []byte(meta.String()), 0600); err != nil {
		return "", err
	}
	return metaPath, nil
}

func writeLiveLogNowMsHelper(script *strings.Builder) {
	script.WriteString("sp_now_ms() {\n")
	script.WriteString("  __sp_now=\"$(date +%s%3N 2>/dev/null || true)\"\n")
	script.WriteString("  case \"$__sp_now\" in\n")
	script.WriteString("    ''|*[!0-9]*) __sp_now=\"$(date +%s)000\" ;;\n")
	script.WriteString("  esac\n")
	script.WriteString("  printf '%s\\n' \"$__sp_now\"\n")
	script.WriteString("}\n")
}

func writeLiveLogWrappedSource(script *strings.Builder, index int, dir shellDirective, hostPath, workDir string) {
	script.WriteString("__sp_cmd_start=\"$(sp_now_ms)\"\n")
	writeDockerCmdStart(script, index, dir)
	script.WriteString("\n")
	if wd := strings.TrimSpace(workDir); wd != "" {
		script.WriteString("cd ")
		script.WriteString(bashSingleQuotedPath(wd))
		script.WriteString(" || exit 1\n")
	}
	script.WriteString("if source ")
	script.WriteString(bashSingleQuotedPath(hostPath))
	script.WriteString("; then\n")
	script.WriteString("  __sp_cmd_exit=0\n")
	script.WriteString("else\n")
	script.WriteString("  __sp_cmd_exit=$?\n")
	script.WriteString("fi\n")
	script.WriteString("__sp_cmd_end=\"$(sp_now_ms)\"\n")
	script.WriteString("__sp_cmd_duration=$((__sp_cmd_end - __sp_cmd_start))\n")
	script.WriteString("if [ \"$__sp_cmd_duration\" -lt 0 ]; then __sp_cmd_duration=0; fi\n")
	script.WriteString("if [ \"$__sp_cmd_exit\" -eq 0 ]; then __sp_cmd_status=passed; else __sp_cmd_status=failed; fi\n")
	script.WriteString("printf '\\n'\n")
	script.WriteString(`printf '{"type":"cmd_end","index":`)
	script.WriteString(strconv.Itoa(index))
	script.WriteString(`,"status":"%s","duration_ms":%s}\n' "$__sp_cmd_status" "$__sp_cmd_duration"` + "\n")
	script.WriteString("if [ \"$__sp_cmd_exit\" -ne 0 ]; then exit \"$__sp_cmd_exit\"; fi\n")
}

// runHostShellDirectivesPipe runs directives in one bash process without a PTY.
// Env persists across sources. Cwd resets to workDir before each source so
// relative paths like `git -C repo` match a fresh process (local compose).
func runHostShellDirectivesPipe(ctx context.Context, maxOut int, workDir string, bash string, directives []shellDirective, env []string, live io.Writer, resultHostPath string) (int, string, error) {
	if len(directives) == 0 {
		return 1, "", errEmptyCommands()
	}
	stagingDir := ""
	if isolatedHost(ctx) != nil {
		stagingDir = hostIsolationStagingDir
	}
	tmpRoot, err := os.MkdirTemp(stagingDir, "runner-sh-*")
	if err != nil {
		return 1, "", err
	}
	defer func() { _ = os.RemoveAll(tmpRoot) }()

	metaPath, err := writeDirectiveBundle(tmpRoot, workDir, directives)
	if err != nil {
		return 1, "", err
	}

	cmd := exec.CommandContext(ctx, bash, "--norc", "--noprofile", metaPath) // #nosec G204 -- the runner intentionally executes its generated shell metadata script.
	cmd.Dir = workDir
	prepareTaskProcessGroup(cmd)
	cmd.Cancel = nil // Handle cancellation through the end of output collection below.
	applyCmdEnv(cmd, env, resultHostPath)
	cleanup, err := hostCommand(ctx, cmd, tmpRoot)
	if err != nil {
		return 1, "", err
	}
	defer cleanup()
	max := maxOut
	if max <= 0 {
		max = 512 * 1024
	}
	var buf bytes.Buffer
	captureHostOutput(cmd, &buf, max, live)

	if err := cmd.Start(); err != nil {
		return 1, "", err
	}
	// Cmd.Cancel stops watching when Bash exits. A child can still hold the output pipe.
	stop := sync.OnceFunc(func() { killTaskProcessGroup(cmd) })
	defer stop()
	unwatch := context.AfterFunc(ctx, stop)
	defer unwatch()

	runErr := cmd.Wait()
	if err := ctx.Err(); err != nil {
		return 1, truncateString(buf.String(), max), err
	}
	if runErr != nil {
		outStr := truncateString(buf.String(), max)
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			c := ee.ExitCode()
			return c, outStr, fmt.Errorf("exit code %d", c)
		}
		return 1, outStr, runErr
	}
	return 0, truncateString(buf.String(), max), nil
}

func resolveBash() (string, error) {
	if p := strings.TrimSpace(os.Getenv("RUNNER_SHELL")); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() { // #nosec G703 -- RUNNER_SHELL is trusted runner process configuration.
			return p, nil
		}
	}
	path, err := exec.LookPath("bash")
	if err != nil {
		return "", fmt.Errorf("interactive runner needs bash (set RUNNER_SHELL or install bash): %w", err)
	}
	return path, nil
}

func bashSingleQuotedPath(s string) string {
	return `'` + strings.ReplaceAll(s, `'`, `'\''`) + `'`
}

const ptyReadSize = 4096

type ptyRead struct {
	data []byte
	err  error
}

type shellSession struct {
	reads  <-chan ptyRead
	raw    []byte
	out    bytes.Buffer
	maxOut int

	master io.Writer
	live   io.Writer
}

func (s *shellSession) appendOut(p []byte) {
	// The log spool applies its own limits. Cutting live output here could
	// leave part of a credential in the last line sent to the spool.
	if s.live != nil && len(p) > 0 {
		_, _ = s.live.Write(p)
	}
	if s.maxOut <= 0 || len(p) == 0 {
		return
	}
	room := s.maxOut - s.out.Len()
	if room <= 0 {
		return
	}
	if len(p) > room {
		s.out.Write(p[:room])
		s.out.WriteString("\n…(truncated)")
		return
	}
	s.out.Write(p)
}

func (s *shellSession) read(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case chunk, ok := <-s.reads:
		if !ok {
			return io.EOF
		}
		s.raw = append(s.raw, chunk.data...)
		return chunk.err
	}
}

func (s *shellSession) consumePrefix(n int) {
	s.raw = s.raw[:copy(s.raw, s.raw[n:])]
}

func readPTYOutput(ctx context.Context, reader io.Reader) <-chan ptyRead {
	// Queue at most 64 KiB. When the queue fills, the kernel slows the task.
	reads := make(chan ptyRead, 16)
	go func() {
		defer close(reads)
		buf := make([]byte, ptyReadSize)
		for ctx.Err() == nil {
			n, err := reader.Read(buf)
			if n > 0 {
				select {
				case reads <- ptyRead{data: bytes.Clone(buf[:n])}:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				select {
				case reads <- ptyRead{err: err}:
				case <-ctx.Done():
				}
				return
			}
		}
	}()
	return reads
}

func (s *shellSession) writeLine(line string) error {
	_, err := s.master.Write(append([]byte(line), '\n'))
	return err
}

func randomMark(prefix string) string {
	return prefix + "-" + rand.Text()
}

func killShellProcess(shellCmd *exec.Cmd) {
	killTaskProcessGroup(shellCmd)
}

func runShellPTYSession(ctx context.Context, maxOut int, shellCmd *exec.Cmd, directives []shellDirective, live io.Writer, resultHostPath string) (_ int, out string, err error) {
	if len(directives) == 0 {
		return 1, "", errEmptyCommands()
	}

	setResultEnv(shellCmd, resultHostPath)
	var bundle string
	if isolatedHost(ctx) != nil {
		var err error
		bundle, err = os.MkdirTemp(hostIsolationStagingDir, "sp-pty-")
		if err != nil {
			return 1, "", err
		}
		defer os.RemoveAll(bundle)
		for i, directive := range directives {
			if err := writePTYDirective(bundle, i, directive); err != nil {
				return 1, "", err
			}
		}
		cleanup, err := hostCommand(ctx, shellCmd, bundle)
		if err != nil {
			return 1, "", err
		}
		defer cleanup()
	}

	bootMarker := fmt.Sprintf("bootready-%d", time.Now().UnixNano())

	// github.com/creack/pty Start sets Setsid+Setctty on every non-Windows Unix. Combining that
	// with Setpgid has produced fork/exec EPERM on Linux EC2 and on macOS (Darwin).
	master, err := pty.Start(shellCmd)
	if err != nil {
		return 1, "", fmt.Errorf("pty start shell: %w", err)
	}

	ctxDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			killShellProcess(shellCmd)
		case <-ctxDone:
		}
	}()
	defer func() {
		close(ctxDone)
		if shellCmd.Process != nil {
			killShellProcess(shellCmd)
			_, _ = shellCmd.Process.Wait()
		}
		_ = master.Close()
	}()

	max := maxOut
	if max <= 0 {
		max = 512 * 1024
	}

	sess := &shellSession{master: master, maxOut: max, live: live}

	// Wait for a full line equal to bootMarker so
	// we do not treat the marker as a substring inside the echoed `echo '…'` line.
	// Alias exit→return once for the whole session (shared across all sourced commands).
	bootCmd := fmt.Sprintf(`%s; echo '%s'`, ptyExitAliasBootstrap, bootMarker)
	if err := sess.writeLine(bootCmd); err != nil {
		return 1, truncateString(sess.out.String(), max), err
	}
	readerCtx, stopReader := context.WithCancel(ctx)
	defer stopReader()
	sess.reads = readPTYOutput(readerCtx, master)

	bootCtx, stopBoot := context.WithTimeoutCause(ctx, 30*time.Second, errors.New("timeout waiting for boot marker"))
	bootErr := waitForBootMarker(bootCtx, sess, bootMarker)
	stopBoot()
	if bootErr != nil {
		return 1, truncateString(sess.out.String(), max), bootErr
	}

	if bundle == "" {
		bundle, err = os.MkdirTemp("", "runner-sh-*")
		if err != nil {
			return 1, truncateString(sess.out.String(), max), err
		}
		defer os.RemoveAll(bundle)
	}

	for i, dir := range directives {
		dPath := filepath.Join(bundle, fmt.Sprintf("d%d.sh", i))
		if isolatedHost(ctx) == nil {
			if err := writePTYDirective(bundle, i, dir); err != nil {
				return 1, truncateString(sess.out.String(), max), err
			}
		}
		commandStart := time.Now()
		writeLiveLogCommandStart(sess.live, i, dir.Text, dir.Kind, dir.Preview, commandStart)
		start := randomMark("s")
		end := randomMark("e")
		// ANSI-C $'…' emits SOH reliably on Bash 3.2 (macOS) and modern Linux; avoid echo -e (\001 via $').
		// No trailing `| sh`: under PTY+interactive bash that pipeline correlated with early slave close on Darwin.
		// set +e around source so a non-zero sourced script cannot skip the end marker
		// if a previous command left errexit enabled.
		instr := fmt.Sprintf(
			`echo $'\001 %s\n'; set +e; source %s; AGENT_CMD_RESULT=$?; set +e; echo $'\001 %s '"$AGENT_CMD_RESULT"`,
			start,
			bashSingleQuotedPath(dPath),
			end,
		)
		if err := sess.writeLine(instr); err != nil {
			return 1, truncateString(sess.out.String(), max), err
		}
		if err := discardThroughStartMarker(ctx, sess, start, 90*time.Second); err != nil {
			return 1, truncateString(sess.out.String(), max), err
		}
		code, perr := readThroughEndMarker(ctx, sess, end)
		if perr != nil {
			writeLiveLogCommandEnd(sess.live, i, code, time.Since(commandStart))
			return code, truncateString(sess.out.String(), max), perr
		}
		writeLiveLogCommandEnd(sess.live, i, code, time.Since(commandStart))
		if code != 0 {
			return code, truncateString(sess.out.String(), max), fmt.Errorf("exit code %d", code)
		}
	}

	return 0, truncateString(sess.out.String(), max), nil
}

func writePTYDirective(bundle string, index int, directive shellDirective) error {
	path := filepath.Join(bundle, fmt.Sprintf("d%d.sh", index))
	return os.WriteFile(path, []byte(wrapSourcedDirective(directive.Shell)+"\n"), 0o600)
}

func waitForBootMarker(ctx context.Context, sess *shellSession, marker string) error {
	longLine := false
	for {
		remaining := sess.raw
		for {
			line, rest, complete := bytes.Cut(remaining, []byte{'\n'})
			if !complete {
				break
			}
			if !longLine && len(line) < ptyReadSize && string(bytes.TrimRight(line, "\r")) == marker {
				sess.consumePrefix(len(sess.raw) - len(rest))
				return nil
			}
			longLine = false
			remaining = rest
		}
		// Discard long startup lines without treating their tails as complete lines.
		if len(remaining) >= ptyReadSize {
			longLine = true
			remaining = nil
		}
		sess.consumePrefix(len(sess.raw) - len(remaining))
		if err := sess.read(ctx); err != nil {
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			if errors.Is(err, io.EOF) {
				return fmt.Errorf("shell closed during boot (partial: %q)", sess.raw)
			}
			return err
		}
	}
}

// discardThroughStartMarker drops PTY noise up to and including the start-marker line.
// The echoed line is SOH, optional spaces, startMark, CRLF or LF (see instr). Consuming only
// startMark+"\n" leaves a stray \x01 prefix in raw; readThroughEndMarker then matches the wrong
// \x01 and never sees the end marker.
func discardThroughStartMarker(ctx context.Context, sess *shellSession, startMark string, timeout time.Duration) error {
	withSOH := regexp.MustCompile(`\x01\s*` + regexp.QuoteMeta(startMark) + `\r?\n`)
	plain := regexp.MustCompile(regexp.QuoteMeta(startMark) + `\r?\n`)
	markerCtx, cancel := context.WithTimeoutCause(ctx, timeout, errors.New("timeout waiting for start marker"))
	defer cancel()
	// Keep enough bytes for a split SOH, space, marker and CRLF.
	carry := len(startMark) + 3
	for {
		loc := withSOH.FindIndex(sess.raw)
		if loc == nil {
			loc = plain.FindIndex(sess.raw)
		}
		if loc != nil {
			sess.consumePrefix(loc[1])
			return nil
		}
		if len(sess.raw) > carry {
			sess.consumePrefix(len(sess.raw) - carry)
		}
		if err := sess.read(markerCtx); err != nil {
			if markerCtx.Err() != nil {
				return context.Cause(markerCtx)
			}
			if errors.Is(err, io.EOF) {
				return fmt.Errorf("shell closed before start marker")
			}
			return err
		}
	}
}

func readThroughEndMarker(ctx context.Context, sess *shellSession, endMark string) (int, error) {
	re := regexp.MustCompile(`\x01\s*` + regexp.QuoteMeta(endMark) + `\s+(\d+)\r?\n`)
	for {
		data := sess.raw
		if loc := re.FindSubmatchIndex(data); loc != nil {
			sess.appendOut(data[:loc[0]])
			code, err := strconv.Atoi(string(data[loc[2]:loc[3]]))
			sess.consumePrefix(loc[1])
			if err != nil {
				return 1, err
			}
			return code, nil
		}
		if safe := len(data) - endMarkerStreamHoldback(data, endMark); safe > 0 {
			sess.appendOut(data[:safe])
			sess.consumePrefix(safe)
		}
		if err := sess.read(ctx); err != nil {
			if errors.Is(err, io.EOF) {
				return 1, fmt.Errorf("shell closed before end marker")
			}
			return 1, err
		}
	}
}

// endMarkerStreamHoldback returns how many trailing bytes in data might be an incomplete
// end-marker line and must not be streamed yet (so protocol bytes never leak to live logs).
func endMarkerStreamHoldback(data []byte, endMark string) int {
	// Bash writes SOH, a space, the marker, a space, a status (0-255) and CRLF.
	// Keep split nonzero statuses until the next read completes the line.
	start := bytes.LastIndexByte(data, '\x01')
	if start < 0 {
		return 0
	}
	tail := data[start:]
	prefix := []byte("\x01 " + endMark + " ")
	if bytes.HasPrefix(prefix, tail) || (bytes.HasPrefix(tail, prefix) && len(tail) <= len(prefix)+5) {
		return len(tail)
	}
	return 0
}
