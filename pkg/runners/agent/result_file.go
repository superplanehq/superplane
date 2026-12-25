package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"strings"
)

const (
	envSuperplaneResultFile  = "SUPERPLANE_RESULT_FILE"
	envSuperplanePayloadFile = "SUPERPLANE_PAYLOAD_FILE"
)

// applyCmdEnv sets task environment first, then SUPERPLANE_RESULT_FILE when hostPath is set.
func applyCmdEnv(cmd *exec.Cmd, env []string, hostPath string) {
	if cmd == nil {
		return
	}
	if env == nil {
		env = runtimeEnvironment(nil)
	}
	cmd.Env = env
	setResultEnv(cmd, hostPath)
}

func setResultEnv(cmd *exec.Cmd, hostPath string) {
	setProcessEnv(cmd, envSuperplaneResultFile, hostPath)
}

func setPayloadEnv(cmd *exec.Cmd, hostPath string) {
	setProcessEnv(cmd, envSuperplanePayloadFile, hostPath)
}

func setProcessEnv(cmd *exec.Cmd, name, hostPath string) {
	if cmd == nil || strings.TrimSpace(hostPath) == "" {
		return
	}
	if cmd.Env == nil {
		cmd.Env = runtimeEnvironment(nil)
	}
	cmd.Env = append(cmd.Env, name+"="+strings.TrimSpace(hostPath))
}

// readTaskResultFile reads and validates the result JSON file written by the task.
// Returns (result, tooLarge): tooLarge is true when the file exists but exceeds maxBytes.
func readTaskResultFile(path string, maxBytes int, log *slog.Logger) (json.RawMessage, bool) {
	file, err := os.Open(path) // #nosec G304 -- the path is generated for the current runner task.
	if err != nil {
		return nil, false
	}
	defer file.Close()

	// Read one extra byte to distinguish an exact fit from an oversized file.
	readLimit := min(int64(maxBytes), math.MaxInt64-1) + 1
	b, err := io.ReadAll(io.LimitReader(file, readLimit))
	if len(b) > maxBytes {
		if log != nil {
			log.Warn("task_result_file_too_large",
				slog.String("path", path), slog.Int("bytes_read", len(b)), slog.Int("max", maxBytes))
		}
		return nil, true
	}
	if err != nil {
		return nil, false
	}
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil, false
	}
	if !json.Valid(b) {
		if log != nil {
			log.Warn("task_result_file_invalid_json", slog.String("path", path))
		}
		return nil, false
	}
	out := make(json.RawMessage, len(b))
	copy(out, b)
	return out, false
}
