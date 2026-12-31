package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/runners/models"
)

// HostExecutor runs tasks directly on the host process. It is a thin
// wrapper around the existing host shell directive path (PTY+markers or
// pipe-bundle via RUNNER_SHELL_USE_PIPE) and the argv-subprocess path.
type HostExecutor struct {
	MaxOutputBytes int
	TaskWorkDir    string
	// ResetTaskHome gives each host task a fresh HOME and cwd under
	// TaskWorkDir/.superplane/homes/<task-id>, then deletes that tree.
	// Local long-lived workers set this so leftover clone dirs cannot leak.
	ResetTaskHome bool
	Isolation     *TaskIsolation
}

type taskMemoryError struct {
	peak, limit uint64
	taskLimit   bool
}

func (e *taskMemoryError) Error() string {
	message := "The kernel killed the task due to an out-of-memory condition"
	if e.taskLimit {
		message = "Task exceeded its memory limit"
	}
	if e.peak == 0 {
		return fmt.Sprintf("%s (limit %d MiB)", message, e.limit>>20)
	}
	return fmt.Sprintf("%s (peak %d MiB, limit %d MiB)", message, e.peak>>20, e.limit>>20)
}

var isolatedTaskID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)

func (h *HostExecutor) Execute(ctx context.Context, task *api.TaskPayload, live io.Writer, resultHostPath string) (exitCode int, output string, runErr error) {
	max := h.MaxOutputBytes
	if max <= 0 {
		max = 512 * 1024
	}
	var checkoutVariables []api.EnvironmentVariable
	variables := task.Environment
	commands := task.Commands
	buildEnvironment := processEnvironment
	if task.IsolateRefinementEnv {
		buildEnvironment = refinementEnvironment
		var err error
		checkoutVariables, variables, err = refinementTaskEnvironment(variables)
		if err != nil {
			return 1, "", err
		}
	}
	env, err := buildEnvironment(variables)
	if err != nil {
		return 1, "", err
	}
	workDir := h.TaskWorkDir
	if h.Isolation != nil {
		if !isolatedTaskID.MatchString(task.ID) {
			return 1, "", errors.New("invalid isolated task ID")
		}
		sandbox, cleanup, err := h.Isolation.hostSandbox()
		if err != nil {
			return 1, "", err
		}
		defer cleanup()
		defer func() {
			err := sandbox.memoryResult(task.ID)
			if _, ok := errors.AsType[*taskMemoryError](err); ok {
				exitCode, runErr = 137, err
			} else if err != nil && runErr == nil {
				exitCode, runErr = 1, err
			}
		}()
		defer sandbox.monitorMemory(task.ID)()
		workDir = sandbox.work
		env = withHomeEnv(env, workDir)
		if resultHostPath != "" {
			file, err := os.OpenFile(resultHostPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- the runner owns the result path.
			if err != nil {
				return 1, "", err
			}
			defer file.Close()
			if err := file.Chown(taskUID, taskUID); err != nil {
				return 1, "", err
			}
		}
		sandbox.credentials = task.CredentialDirectory
		sandbox.result = resultHostPath
		ctx = context.WithValue(ctx, hostIsolationKey{}, sandbox)
	} else if h.ResetTaskHome || task.IsolateRefinementEnv {
		isolated, err := createIsolatedTaskHome(h.TaskWorkDir, task.ID)
		if err != nil {
			return 1, "", err
		}
		defer os.RemoveAll(isolated)
		workDir = isolated
		env = withHomeEnv(env, isolated)
	}
	taskDir, err := materializeTaskFiles(hostTaskFilesRoot(workDir, task.ID), task.Files)
	if err != nil {
		return 1, "", err
	}
	if taskDir != "" {
		defer os.RemoveAll(taskDir)
		env = withTaskDirEnv(env, taskDir)
	}
	if h.Isolation != nil {
		if err := makeTaskOwned(workDir); err != nil {
			return 1, "", err
		}
	}
	if task.IsolateRefinementEnv {
		checkout := make(models.CommandList, 0, len(commands))
		commands = make(models.CommandList, 0, len(task.Commands))
		for _, command := range task.Commands {
			if command.CheckoutOnly {
				checkout = append(checkout, command)
				continue
			}
			commands = append(commands, command)
		}
		if len(checkout) > 0 {
			checkoutEnv, err := refinementEnvironment(checkoutVariables)
			if err != nil {
				return 1, "", err
			}
			checkoutEnv = withHomeEnv(withTaskDirEnv(checkoutEnv, taskDir), workDir)
			if taskDir != "" {
				// The checkout helper normally gets this path from agent preparation.
				if err := os.WriteFile(filepath.Join(taskDir, "task_cwd"), []byte(workDir+"\n"), 0o600); err != nil { // #nosec G703 -- taskDir is the runner's isolated task directory.
					return 1, "", err
				}
				if h.Isolation != nil {
					if err := os.Chown(filepath.Join(taskDir, "task_cwd"), taskUID, taskUID); err != nil {
						return 1, "", err
					}
				}
			}
			// Use a separate process so agent steps cannot read the checkout shell's environment.
			exit, output, err := runHostShellDirectiveList(ctx, max, workDir, directivesFromCommands(checkout), checkoutEnv, live, "")
			if err != nil || exit != 0 || len(commands) == 0 {
				return exit, output, err
			}
		}
	}
	switch api.RunModeForTask(task) {
	case models.RunModeJavaScript:
		return runJavaScriptHost(ctx, max, workDir, task, env, live, resultHostPath)
	case models.RunModePython:
		return runPythonHost(ctx, max, workDir, task, env, live, resultHostPath)
	case models.RunModeBash:
		return runBashHost(ctx, max, workDir, task, env, live, resultHostPath)
	}
	if len(commands) > 0 {
		return runHostShellDirectiveList(ctx, max, workDir, directivesFromCommands(commands), env, live, resultHostPath)
	}
	if len(task.Command) == 0 {
		return 1, "", errors.New("empty command")
	}
	cmd := exec.CommandContext(ctx, task.Command[0], task.Command[1:]...) // #nosec G204 -- executing the authorized task command is the runner's purpose.
	cmd.Dir = workDir
	prepareTaskProcessGroup(cmd)
	defer killTaskProcessGroup(cmd)
	applyCmdEnv(cmd, env, resultHostPath)
	cleanup, err := hostCommand(ctx, cmd)
	if err != nil {
		return 1, "", err
	}
	defer cleanup()
	var buf bytes.Buffer
	captureHostOutput(cmd, &buf, max, live)
	startedAt := time.Now()
	writeLiveLogCommandStart(live, 0, strings.Join(task.Command, " "), "", "", startedAt)
	err = cmd.Run()
	out := truncateString(buf.String(), max)
	exit := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exit = ee.ExitCode()
		} else {
			exit = 1
		}
		writeLiveLogCommandEnd(live, 0, exit, time.Since(startedAt))
		return exit, out, err
	}
	writeLiveLogCommandEnd(live, 0, exit, time.Since(startedAt))
	return exit, out, nil
}

// Limit the supervisor's copy while streaming the complete output to the log spool.
func captureHostOutput(cmd *exec.Cmd, buf *bytes.Buffer, max int, live io.Writer) {
	var writer io.Writer = &cappedShellWriter{buf: buf, max: max}
	if live != nil {
		writer = io.MultiWriter(writer, live)
	}
	cmd.Stdout, cmd.Stderr = writer, writer
}

type cappedShellWriter struct {
	buf *bytes.Buffer
	max int
}

func (w *cappedShellWriter) Write(p []byte) (int, error) {
	if w.max <= 0 {
		return w.buf.Write(p)
	}
	if w.buf.Len() >= w.max {
		return len(p), nil
	}
	room := w.max - w.buf.Len()
	if len(p) <= room {
		return w.buf.Write(p)
	}
	_, _ = w.buf.Write(p[:room])
	_, _ = w.buf.WriteString("\n…(truncated)\n")
	return len(p), nil
}
