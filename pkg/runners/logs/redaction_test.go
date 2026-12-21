package logs

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

func TestLogRedactionMasksMCPURLCredentials(t *testing.T) {
	payload, err := json.Marshal(api.TaskPayload{Files: []api.TaskFile{{
		Path:    api.WorkspaceMCPConfigPath,
		Content: `{"servers":[{"url":"https://user:p%40ss@example.test/mcp?custom=%61%2fb;c&custom=second"}]}`,
	}}})
	require.NoError(t, err)
	encryptor := crypto.NewNoOpEncryptor()
	taskID := uuid.New()
	ciphertext, err := SealRedaction(t.Context(), encryptor, taskID, payload)
	require.NoError(t, err)
	redactor, err := OpenRedaction(t.Context(), encryptor, taskID, ciphertext)
	require.NoError(t, err)

	var output bytes.Buffer
	_, err = redactor.WriteNDJSON(&output, strings.NewReader(`{"type":"line","text":"p@ss p%40ss a/b;c %61%2fb;c a%2Fb%3Bc second"}`))
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"line","text":"[REDACTED] [REDACTED] [REDACTED] [REDACTED] [REDACTED] [REDACTED]"}`, output.String())
}

func TestLogRedactionKeepsCommandCompletionReadable(t *testing.T) {
	redactor := newRedactor([]string{"1234", "status", "passed", "fixture-secret"})
	input := `{"type":"cmd_end","index":2,"status":"passed","duration_ms":1234,"detail":"fixture-secret","extra":1234}`

	var output bytes.Buffer
	_, err := redactor.WriteNDJSON(&output, strings.NewReader(input))
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"cmd_end","index":2,"status":"passed","duration_ms":0,"detail":"[REDACTED]","extra":"[REDACTED]"}`, output.String())
}

func TestLogRedactionMasksOverlappingMatches(t *testing.T) {
	redactor := newRedactor([]string{"abc", "cdef", "fghij", "xyx", "ACT"})
	input := `{"type":"line","text":"before abcdefghij xyxyx abcxyx [REDACTED] after"}`

	var output bytes.Buffer
	_, err := redactor.WriteNDJSON(&output, strings.NewReader(input))
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"line","text":"before [REDACTED] [REDACTED] [REDACTED][REDACTED] [REDACTED] after"}`, output.String())
}
