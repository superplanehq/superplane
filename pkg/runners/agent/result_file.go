package agent

import (
	"bufio"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"unicode"
	"unicode/utf8"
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
// Returns (result, tooLarge): tooLarge is true when the trimmed result exceeds maxBytes.
func readTaskResultFile(path string, maxBytes int, log *slog.Logger) (json.RawMessage, bool) {
	file, err := os.Open(path) // #nosec G304 -- the path is generated for the current runner task.
	if err != nil {
		return nil, false
	}
	defer file.Close()

	b, tooLarge, err := readTrimmedResult(file, maxBytes)
	if tooLarge {
		if log != nil {
			log.Warn("task_result_file_too_large", slog.String("path", path), slog.Int("max", maxBytes))
		}
		return nil, true
	}
	if err != nil || len(b) == 0 {
		return nil, false
	}
	if !json.Valid(b) {
		if log != nil {
			log.Warn("task_result_file_invalid_json", slog.String("path", path))
		}
		return nil, false
	}
	return b, false
}

func readTrimmedResult(file io.Reader, maxBytes int) ([]byte, bool, error) {
	reader := bufio.NewReader(file)
	var result []byte
	end := 0
	maxBytes = max(0, maxBytes)
	for {
		chunk, err := reader.Peek(reader.Size())
		if err != nil && err != io.EOF {
			return nil, false, err
		}
		remaining := chunk
		for len(remaining) > 0 {
			if err == nil && !utf8.FullRune(remaining) {
				break // Leave the partial rune in the buffer for the next read.
			}
			char, width := utf8.DecodeRune(remaining)
			space := unicode.IsSpace(char)
			room := maxBytes - len(result)
			switch {
			case !space && width > room:
				return nil, true, nil
			case !space:
				result = append(result, remaining[:width]...)
				end = len(result)
			case end > 0:
				// Keep whitespace only while it can still be part of a result that fits.
				result = append(result, remaining[:min(width, room)]...)
			}
			remaining = remaining[width:]
		}
		if err == io.EOF {
			return result[:end], false, nil
		}
		_, _ = reader.Discard(len(chunk) - len(remaining))
	}
}
