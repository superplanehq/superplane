package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/runners/egress"
	"github.com/superplanehq/superplane/pkg/runners/models"
)

// DockerExecutor runs a task inside a Docker container using a
// pull -> run -d --name -> exec -> stop+rm lifecycle. Cleanup runs in a
// deferred function so cancelled / panicked tasks do not leak containers.
//
// Multi-line `commands` are bundled into a single `sh -c` invocation with
// `set -e` so env / cwd persist across directives and the script fails fast
// on the first non-zero exit code (POSIX sh chosen over bash so minimal
// images like alpine work out of the box; see dockerExecTask). Argv
// (`command`) is dispatched via `docker exec <name> <argv...>`.
//
// `docker exec` is invoked without `-t`, so the task runs in a non-TTY
// context. CLI tools that probe `isatty()` (color output, progress bars,
// interactive prompts) will see stdout/stderr as a pipe rather than a
// terminal. This is intentional and matches what callers get from `docker
// run` without `-t`; it is also more predictable for batch / CI workloads.
type DockerExecutor struct {
	MaxOutputBytes int
	RunnerID       string
	Isolation      *TaskIsolation
}

const (
	dockerNamePrefix        = "superplane-task-"
	dockerStopGraceSeconds  = 5
	dockerResultMountTarget = "/mnt/superplane-result.json"
	dockerTaskWorkspace     = "/superplane-workspace"
	// dockerIdleEntrypoint keeps the container alive while we run `docker exec`
	// against it. `sleep infinity` works on every common base image (alpine,
	// debian, ubuntu, python:*, node:*). Images without `sleep` are not supported.
	dockerIdleEntrypoint = "sleep"
	dockerIdleArg        = "infinity"
)

// dockerNameUnsafe matches any byte that is NOT in Docker's allowed
// container-name alphabet ([a-zA-Z0-9_.-]); such bytes are replaced with '_'.
var dockerNameUnsafe = regexp.MustCompile(`[^a-zA-Z0-9_.-]`)

// containerName builds the per-task container name. Including the
// runner_id keeps multiple runners on the same host from stomping on
// each other's containers (own and orphan-sweep).
func containerName(runnerID, taskID string) string {
	return dockerNamePrefix + sanitizeDockerName(runnerID) + "-" + sanitizeDockerName(taskID)
}

func sanitizeDockerName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "x"
	}
	return dockerNameUnsafe.ReplaceAllString(s, "_")
}

func (d *DockerExecutor) Execute(ctx context.Context, task *api.TaskPayload, live io.Writer, resultHostPath string) (int, string, error) {
	if task.IsolateRefinementEnv {
		return 1, "", errors.New("refinement tasks require host execution")
	}
	if strings.TrimSpace(d.RunnerID) == "" {
		return 1, "", errors.New("runner_id required for docker execution")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		return 1, "", fmt.Errorf("docker not available on this runner: %w", err)
	}
	image := strings.TrimSpace(task.DockerImage)
	if image == "" {
		return 1, "", errors.New("docker_image required")
	}
	network := taskNetworkFrom(ctx)
	if d.Isolation != nil {
		if d.Isolation.policy == nil || !d.Isolation.policy.AllowsImage(image) || d.Isolation.binary == "" {
			return 1, "", errors.New("Docker task image is not approved or isolation is missing")
		}
		if d.Isolation.policy.Online() && !network.proxy {
			return 1, "", errors.New("missing Docker task egress proxy")
		}
		if err := requireDockerSeccomp(ctx); err != nil {
			return 1, "", err
		}
	}
	max := d.MaxOutputBytes
	if max <= 0 {
		max = 512 * 1024
	}
	name := containerName(d.RunnerID, task.ID)

	out := &capWriter{max: max}

	// Cleanup runs even when ctx is cancelled mid-task or when Phase 2 fails
	// after the container was created. Using context.Background gives the
	// cleanup commands time to complete after the task ctx has expired.
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		stopAndRemoveContainer(cleanupCtx, name)
	}()

	if d.Isolation == nil {
		pullOut, err := captureDocker(ctx, "pull", image)
		if err != nil {
			out.WriteString(string(pullOut))
			if live != nil {
				_, _ = live.Write(pullOut)
			}
			return 1, out.String(), fmt.Errorf("docker pull %s: %w", image, err)
		}
		if live != nil && len(pullOut) > 0 {
			_, _ = live.Write(pullOut)
		}
	}

	var scriptWorkDir string
	switch api.RunModeForTask(task) {
	case models.RunModeJavaScript:
		var prepErr error
		scriptWorkDir, prepErr = prepareDockerJavaScriptWorkDir(task)
		if prepErr != nil {
			return 1, "", prepErr
		}
		defer os.RemoveAll(scriptWorkDir)
	case models.RunModePython:
		var prepErr error
		scriptWorkDir, prepErr = prepareDockerPythonWorkDir(task)
		if prepErr != nil {
			return 1, "", prepErr
		}
		defer os.RemoveAll(scriptWorkDir)
	case models.RunModeBash:
		var prepErr error
		scriptWorkDir, prepErr = prepareDockerBashWorkDir(task)
		if prepErr != nil {
			return 1, "", prepErr
		}
		defer os.RemoveAll(scriptWorkDir)
	}

	filesHostDir := ""
	if len(api.NormalizeFiles(task.Files)) > 0 {
		dir, ferr := os.MkdirTemp("", "superplane-task-files-"+task.ID+"-*")
		if ferr != nil {
			return 1, "", ferr
		}
		defer os.RemoveAll(dir)
		if _, ferr = materializeTaskFiles(dir, task.Files); ferr != nil {
			return 1, "", ferr
		}
		filesHostDir = dir
	}

	runArgs := []string{"run", "-d", "--name", name}
	entrypoint, idle := dockerIdleEntrypoint, dockerIdleArg
	if d.Isolation != nil {
		for _, path := range []string{scriptWorkDir, filesHostDir} {
			if path != "" {
				if err := makeTaskOwned(path); err != nil {
					return 1, "", err
				}
			}
		}
		workDirArgs, err := isolatedDockerWorkDirArgs(ctx, image)
		if err != nil {
			return 1, "", err
		}
		runArgs = append(runArgs, "--pull=never", "--network=none", "--cap-drop=ALL", "--user="+taskIdentity, "--no-healthcheck",
			"--security-opt=no-new-privileges", "--security-opt=seccomp=builtin", "--env", "SUPERPLANE_EGRESS_RELAY=0",
			"--tmpfs", dockerTaskWorkspace+fmt.Sprintf(":rw,exec,nosuid,nodev,mode=0700,uid=%d,gid=%d", taskUID, taskUID),
			"--env", "HOME="+dockerTaskWorkspace,
			"--mount", "type=bind,source="+d.Isolation.binary+",target=/superplane-task-runtime,readonly")
		runArgs = append(runArgs, workDirArgs...)
		entrypoint, idle = "/superplane-task-runtime", "task-relay"
		if network.proxy {
			runArgs = append(runArgs, "--mount", "type=bind,source="+network.sockets+"/egress,target="+egress.SocketMount+"/egress,readonly", "--env", "SUPERPLANE_EGRESS_RELAY=1")
			runArgs = taskProxyEnvironment(runArgs, network)
		}
	}
	if task.CredentialDirectory != "" {
		runArgs = append(runArgs, "-v", task.CredentialDirectory+":"+dockerCredentialMount+":ro")
		for i := range task.Environment {
			if task.Environment[i].Name == tokenFileEnvironment {
				task.Environment[i].Value = dockerCredentialMount + "/token"
			}
		}
	}
	if scriptWorkDir != "" {
		runArgs = append(runArgs, "-v", scriptWorkDir+":"+dockerScriptWorkMount+":ro")
	}
	if filesHostDir != "" {
		runArgs = append(runArgs,
			"-e", envSuperplaneTaskDir+"="+dockerTaskDirMount,
			"-v", filesHostDir+":"+dockerTaskDirMount,
		)
	}
	if rp := strings.TrimSpace(resultHostPath); rp != "" {
		f, ferr := os.OpenFile(rp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- the path is generated for the current runner task.
		if ferr != nil {
			return 1, "", fmt.Errorf("result file: %w", ferr)
		}
		if d.Isolation != nil {
			if err := f.Chown(taskUID, taskUID); err != nil {
				_ = f.Close()
				return 1, "", err
			}
		}
		_ = f.Close()
		runArgs = append(runArgs,
			"-e", envSuperplaneResultFile+"="+dockerResultMountTarget,
			"-v", rp+":"+dockerResultMountTarget,
		)
	}
	runArgs = append(runArgs, "--entrypoint", entrypoint, image, idle)
	runOut, err := captureDocker(ctx, runArgs...)
	if err != nil {
		out.WriteString(string(runOut))
		if live != nil {
			_, _ = live.Write(runOut)
		}
		return 1, out.String(), fmt.Errorf("docker run -d: %w", err)
	}
	if live != nil && len(runOut) > 0 {
		_, _ = live.Write(runOut)
	}
	if d.Isolation != nil {
		if output, err := captureDocker(ctx, "exec", name, "/superplane-task-runtime", "task-relay-ready"); err != nil {
			return 1, "", fmt.Errorf("verify isolated Docker task runtime: %w: %s", err, output)
		}
	}

	switch api.RunModeForTask(task) {
	case models.RunModeJavaScript:
		exitCode, execOut, runErr := dockerExecJavaScript(ctx, name, task, live)
		out.WriteString(stripLiveLogControlLines(execOut))
		return exitCode, out.String(), runErr
	case models.RunModePython:
		exitCode, execOut, runErr := dockerExecPython(ctx, name, task, live)
		out.WriteString(stripLiveLogControlLines(execOut))
		return exitCode, out.String(), runErr
	case models.RunModeBash:
		exitCode, execOut, runErr := dockerExecBash(ctx, name, task, live)
		out.WriteString(stripLiveLogControlLines(execOut))
		return exitCode, out.String(), runErr
	}

	singleCommandText, hasSingleCommand := dockerSingleCommandText(task)
	startedAt := time.Now()
	if hasSingleCommand {
		writeLiveLogCommandStart(live, 0, singleCommandText, "", "", startedAt)
	}
	exitCode, execOut, runErr := dockerExecTask(ctx, name, task, live)
	if hasSingleCommand {
		writeLiveLogCommandEnd(live, 0, exitCode, time.Since(startedAt))
	}
	out.WriteString(stripLiveLogControlLines(execOut))
	return exitCode, out.String(), runErr
}

func isolatedDockerWorkDirArgs(ctx context.Context, image string) ([]string, error) {
	output, err := captureDocker(ctx, "image", "inspect", "--format", "{{json .Config.WorkingDir}}", image)
	if err != nil {
		return nil, fmt.Errorf("inspect Docker image working directory: %w: %s", err, output)
	}
	var workDir string
	if err := json.Unmarshal(output, &workDir); err != nil {
		return nil, fmt.Errorf("decode Docker image working directory: %w", err)
	}
	if workDir != "" {
		return nil, nil
	}
	return []string{"--workdir", dockerTaskWorkspace}, nil
}

func dockerExecJavaScript(ctx context.Context, name string, task *api.TaskPayload, live io.Writer) (int, string, error) {
	setup := normalizeDirectiveLines(task.SetupCommands)
	var combined bytes.Buffer

	if len(setup) > 0 {
		exit, setupOut, err := dockerExecShellDirectives(ctx, name, task, setup, live)
		combined.WriteString(setupOut)
		if exit != 0 {
			return exit, combined.String(), err
		}
	}

	startedAt := time.Now()
	jsIndex := len(setup)
	writeLiveLogCommandStart(live, jsIndex, "node "+javaScriptProgramName, "javascript", "", startedAt)
	exit, nodeOut, err := dockerExecNode(ctx, name, task, live)
	writeLiveLogCommandEnd(live, jsIndex, exit, time.Since(startedAt))
	combined.WriteString(nodeOut)
	return exit, combined.String(), err
}

func dockerExecShellDirectives(ctx context.Context, name string, task *api.TaskPayload, directives []string, live io.Writer) (int, string, error) {
	return dockerExecShellDirectiveList(ctx, name, task, directivesFromStrings(directives), live)
}

func dockerExecShellDirectiveList(ctx context.Context, name string, task *api.TaskPayload, directives []shellDirective, live io.Writer) (int, string, error) {
	envArgs, err := dockerExecEnvironmentArgs(task.Environment)
	if err != nil {
		return 1, "", err
	}
	script := dockerCommandsScript(directives)
	args := append([]string{"exec"}, envArgs...)
	args = append(args, name, "sh", "-c", script)
	return runDockerExec(ctx, args, live)
}

func dockerExecNode(ctx context.Context, name string, task *api.TaskPayload, live io.Writer) (int, string, error) {
	envArgs, err := dockerExecEnvironmentArgs(task.Environment)
	if err != nil {
		return 1, "", err
	}
	args := append([]string{"exec"}, envArgs...)
	args = append(args, name, "node", dockerJavaScriptProgramPath())
	return runDockerExec(ctx, args, live)
}

func dockerExecPython(ctx context.Context, name string, task *api.TaskPayload, live io.Writer) (int, string, error) {
	setup := normalizeDirectiveLines(task.SetupCommands)
	var combined bytes.Buffer

	if len(setup) > 0 {
		exit, setupOut, err := dockerExecShellDirectives(ctx, name, task, setup, live)
		combined.WriteString(setupOut)
		if exit != 0 {
			return exit, combined.String(), err
		}
	}

	startedAt := time.Now()
	pyIndex := len(setup)
	writeLiveLogCommandStart(live, pyIndex, "python3 "+pythonProgramName, "python", "", startedAt)
	exit, pyOut, err := dockerExecPython3(ctx, name, task, live)
	writeLiveLogCommandEnd(live, pyIndex, exit, time.Since(startedAt))
	combined.WriteString(pyOut)
	return exit, combined.String(), err
}

func dockerExecPython3(ctx context.Context, name string, task *api.TaskPayload, live io.Writer) (int, string, error) {
	envArgs, err := dockerExecEnvironmentArgs(task.Environment)
	if err != nil {
		return 1, "", err
	}
	args := append([]string{"exec"}, envArgs...)
	args = append(args, name, "python3", dockerPythonProgramPath())
	return runDockerExec(ctx, args, live)
}

func dockerExecBash(ctx context.Context, name string, task *api.TaskPayload, live io.Writer) (int, string, error) {
	setup := normalizeDirectiveLines(task.SetupCommands)
	var combined bytes.Buffer

	if len(setup) > 0 {
		exit, setupOut, err := dockerExecShellDirectives(ctx, name, task, setup, live)
		combined.WriteString(setupOut)
		if exit != 0 {
			return exit, combined.String(), err
		}
	}

	startedAt := time.Now()
	bashIndex := len(setup)
	writeLiveLogCommandStart(live, bashIndex, "bash "+bashProgramName, "bash", liveLogPreview(task.Script), startedAt)
	exit, bashOut, err := dockerExecBashScript(ctx, name, task, live)
	writeLiveLogCommandEnd(live, bashIndex, exit, time.Since(startedAt))
	combined.WriteString(bashOut)
	return exit, combined.String(), err
}

func dockerExecBashScript(ctx context.Context, name string, task *api.TaskPayload, live io.Writer) (int, string, error) {
	envArgs, err := dockerExecEnvironmentArgs(task.Environment)
	if err != nil {
		return 1, "", err
	}
	args := append([]string{"exec"}, envArgs...)
	args = append(args,
		"--env", envSuperplanePayloadFile+"="+dockerBashPayloadPath(),
	)
	args = append(args, name, "bash", dockerBashProgramPath())
	return runDockerExec(ctx, args, live)
}

func runDockerExec(ctx context.Context, args []string, live io.Writer) (int, string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...) // #nosec G204 -- the runner intentionally invokes Docker with structured task arguments.
	var buf bytes.Buffer
	if live != nil {
		mw := io.MultiWriter(&buf, live)
		cmd.Stdout = mw
		cmd.Stderr = mw
	} else {
		cmd.Stdout = &buf
		cmd.Stderr = &buf
	}
	err := cmd.Run()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), buf.String(), err
		}
		return 1, buf.String(), err
	}
	return 0, buf.String(), nil
}

// dockerExecTask runs the task inside an existing container via `docker exec`.
// For `commands`, every directive is bundled into one `sh -c` script with
// `set -e` so env / cwd persist between lines and the script exits at the
// first failure. POSIX `sh` is used (rather than bash) so minimal images like
// alpine work without installing extra packages; `set -o pipefail` is omitted
// because dash (Debian / Ubuntu `/bin/sh`) does not support it. For argv
// `command`, the program is invoked directly.
//
// When live is non-nil, stdout/stderr bytes are tee'd to it in addition to
// being captured for the returned `output` string (internal only; not sent on complete).
func dockerExecTask(ctx context.Context, name string, task *api.TaskPayload, live io.Writer) (int, string, error) {
	args, err := dockerExecArgs(name, task)
	if err != nil {
		return 1, "", err
	}
	return runDockerExec(ctx, args, live)
}

func dockerExecArgs(name string, task *api.TaskPayload) ([]string, error) {
	envArgs, err := dockerExecEnvironmentArgs(task.Environment)
	if err != nil {
		return nil, err
	}
	var args []string
	switch {
	case len(task.Commands) > 0:
		directives := directivesFromCommands(task.Commands)
		if len(directives) == 0 {
			return nil, errEmptyCommands()
		}
		script := dockerCommandsScript(directives)
		args = append([]string{"exec"}, envArgs...)
		args = append(args, name, "sh", "-c", script)
	case len(task.Command) > 0:
		args = append([]string{"exec"}, envArgs...)
		args = append(args, name)
		args = append(args, task.Command...)
	default:
		return nil, errors.New("empty command")
	}
	return args, nil
}

func dockerSingleCommandText(task *api.TaskPayload) (string, bool) {
	if len(task.Commands) > 0 || len(task.Command) == 0 {
		return "", false
	}
	return strings.TrimSpace(strings.Join(task.Command, " ")), true
}

func dockerCommandsScript(directives []shellDirective) string {
	var script strings.Builder
	script.WriteString("set -e\n")
	script.WriteString("sp_now_ms() {\n")
	script.WriteString("  __sp_now=\"$(date +%s%3N 2>/dev/null || true)\"\n")
	script.WriteString("  case \"$__sp_now\" in\n")
	script.WriteString("    ''|*[!0-9]*) __sp_now=\"$(date +%s)000\" ;;\n")
	script.WriteString("  esac\n")
	script.WriteString("  printf '%s\\n' \"$__sp_now\"\n")
	script.WriteString("}\n")

	for i, directive := range directives {
		script.WriteString("__sp_cmd_start=\"$(sp_now_ms)\"\n")
		writeDockerCmdStart(&script, i, directive)
		script.WriteString("\n")
		script.WriteString("if {\n")
		script.WriteString(directive.Shell)
		script.WriteString("\n}; then\n")
		script.WriteString("  __sp_cmd_exit=0\n")
		script.WriteString("else\n")
		script.WriteString("  __sp_cmd_exit=$?\n")
		script.WriteString("fi\n")
		script.WriteString("__sp_cmd_end=\"$(sp_now_ms)\"\n")
		script.WriteString("__sp_cmd_duration=$((__sp_cmd_end - __sp_cmd_start))\n")
		script.WriteString("if [ \"$__sp_cmd_duration\" -lt 0 ]; then __sp_cmd_duration=0; fi\n")
		script.WriteString("if [ \"$__sp_cmd_exit\" -eq 0 ]; then __sp_cmd_status=passed; else __sp_cmd_status=failed; fi\n")
		// Force a newline so cmd_end JSON is not glued to stdout that omitted one.
		script.WriteString("printf '\\n'\n")
		script.WriteString(`printf '{"type":"cmd_end","index":`)
		script.WriteString(strconv.Itoa(i))
		script.WriteString(`,"status":"%s","duration_ms":%s}\n' "$__sp_cmd_status" "$__sp_cmd_duration"` + "\n")
		script.WriteString("if [ \"$__sp_cmd_exit\" -ne 0 ]; then exit \"$__sp_cmd_exit\"; fi\n")
	}

	return script.String()
}

func writeDockerCmdStart(script *strings.Builder, index int, directive shellDirective) {
	rec := map[string]any{
		"type":  "cmd_start",
		"index": index,
		"text":  directive.Text,
	}
	if kind := strings.TrimSpace(directive.Kind); kind != "" {
		rec["kind"] = kind
	}
	if preview := strings.TrimSpace(directive.Preview); preview != "" {
		rec["preview"] = preview
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		raw = []byte(`{"type":"cmd_start","index":` + strconv.Itoa(index) + `,"text":""}`)
	}
	body := strings.TrimSuffix(string(raw), "}")
	script.WriteString("printf '%s' ")
	script.WriteString(bashSingleQuoted(body + `,"started_at":`))
	script.WriteString("\n")
	script.WriteString(`printf '%s}\n' "$__sp_cmd_start"`)
}

func bashSingleQuoted(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func stripLiveLogControlLines(output string) string {
	if output == "" {
		return output
	}
	parts := strings.SplitAfter(output, "\n")
	var cleaned strings.Builder
	for _, part := range parts {
		line := strings.TrimSuffix(part, "\n")
		if isLiveLogControlLine(line) {
			continue
		}
		cleaned.WriteString(part)
	}
	return cleaned.String()
}

func isLiveLogControlLine(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return false
	}
	var envelope struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal([]byte(line), &envelope); err != nil {
		return false
	}
	switch envelope.Type {
	case "cmd_start":
		var rec liveLogCommandStartRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return false
		}
		return rec.Index >= 0
	case "cmd_end":
		var rec liveLogCommandEndRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return false
		}
		return rec.Index >= 0 && rec.DurationMS >= 0 && (rec.Status == liveLogCommandPassed || rec.Status == liveLogCommandFailed)
	case "tool_start":
		var rec liveLogToolStartRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return false
		}
		return rec.Type == "tool_start"
	case "tool_end":
		var rec liveLogToolEndRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return false
		}
		return rec.DurationMS >= 0 && (rec.Status == liveLogCommandPassed || rec.Status == liveLogCommandFailed)
	default:
		return false
	}
}

func captureDocker(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "docker", args...).CombinedOutput() // #nosec G204 -- the runner intentionally invokes Docker with structured arguments.
}

// stopAndRemoveContainer is the cleanup path. Both calls are best-effort:
// if the container was never created `stop` returns non-zero and we proceed;
// `rm -f` removes it whether it is running or stopped.
func stopAndRemoveContainer(ctx context.Context, name string) {
	_ = exec.CommandContext(ctx, "docker", // #nosec G204 -- cleanup invokes Docker with a validated runner-owned container name.
		"stop", "--time", fmt.Sprintf("%d", dockerStopGraceSeconds), name).Run()
	_ = exec.CommandContext(ctx, "docker", "rm", "-f", name).Run() // #nosec G204 -- cleanup uses a validated runner-owned container name.
}

// SweepDockerOrphans removes containers left over from previous runs of this
// runner (e.g. after a crash or SIGKILL where the per-task defer cleanup did
// not get a chance to run). It is a no-op when docker is not on PATH or the
// daemon is unreachable.
func SweepDockerOrphans(ctx context.Context, runnerID string) (removed int, err error) {
	if strings.TrimSpace(runnerID) == "" {
		// Avoid sanitizeDockerName("") -> "x", which would make unrelated processes
		// share the same name prefix and orphan-sweep each other's containers.
		return 0, nil
	}
	if _, lookErr := exec.LookPath("docker"); lookErr != nil {
		return 0, nil
	}
	// name=^/… anchors to container names from the engine root; requires a
	// reasonably current Docker/Moby CLI (same era as docker compose v2).
	filter := "name=^/" + dockerNamePrefix + sanitizeDockerName(runnerID) + "-"
	listOut, lerr := exec.CommandContext(ctx, "docker", "ps", "-aq", "--filter", filter).Output() // #nosec G204 -- the filter contains only a sanitized runner identifier.
	if lerr != nil {
		return 0, lerr
	}
	for _, id := range strings.Fields(string(listOut)) {
		if rerr := exec.CommandContext(ctx, "docker", "rm", "-f", id).Run(); rerr == nil { // #nosec G204 -- IDs come from the Docker CLI response.
			removed++
		}
	}
	return removed, nil
}

// capWriter accumulates string output up to max bytes, then appends a
// truncation marker once and ignores further writes. Used to keep task
// output under MaxOutputBytes without scanning the buffer on every append.
type capWriter struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (w *capWriter) WriteString(s string) {
	if w.max <= 0 {
		w.buf.WriteString(s)
		return
	}
	if w.truncated {
		return
	}
	room := w.max - w.buf.Len()
	if room <= 0 {
		w.truncated = true
		w.buf.WriteString("\n…(truncated)")
		return
	}
	if len(s) <= room {
		w.buf.WriteString(s)
		return
	}
	w.buf.WriteString(s[:room])
	w.buf.WriteString("\n…(truncated)")
	w.truncated = true
}

func (w *capWriter) String() string { return w.buf.String() }
