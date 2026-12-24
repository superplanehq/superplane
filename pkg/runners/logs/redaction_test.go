package logs

import (
	"bytes"
	"encoding/base64"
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
		Content: `{"servers":[{"url":"https://client%2fid:p%40ss@example.test/mcp?custom=%61%2fb;c&custom=second"},{"url":"https://opaque%2fuser@example.test/mcp"}]}`,
	}}})
	require.NoError(t, err)
	encryptor := crypto.NewNoOpEncryptor()
	taskID := uuid.New()
	ciphertext, err := SealRedaction(t.Context(), encryptor, taskID, payload)
	require.NoError(t, err)
	redactor, err := OpenRedaction(t.Context(), encryptor, taskID, ciphertext)
	require.NoError(t, err)

	var output bytes.Buffer
	_, err = redactor.WriteNDJSON(&output, strings.NewReader(`{"type":"line","text":"p@ss p%40ss a/b;c %61%2fb;c a%2Fb%3Bc second client/id opaque/user https://client%2fid:p%40ss@example.test/mcp https://opaque%2fuser@example.test/mcp"}`))
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"line","text":"[REDACTED] [REDACTED] [REDACTED] [REDACTED] [REDACTED] [REDACTED] [REDACTED] [REDACTED] https://[REDACTED]:[REDACTED]@example.test/mcp https://[REDACTED]@example.test/mcp"}`, output.String())
}

func TestLogRedactionMasksSecretsInJSONDiagnostics(t *testing.T) {
	const link = "https://files.example/download?expires=100&sig=attachment-signature"
	payload, err := json.Marshal(api.TaskPayload{Files: []api.TaskFile{
		{Path: "attachments/manifest.json", Content: `{"files":[{"url":"` + link + `"}]}`},
		{Path: api.WorkspaceMCPConfigPath, Content: `{"servers":[{"headers":{"X-Auth":"secret\"\\<&"}}]}`},
	}})
	require.NoError(t, err)
	encryptor := crypto.NewNoOpEncryptor()
	taskID := uuid.New()
	ciphertext, err := SealRedaction(t.Context(), encryptor, taskID, payload)
	require.NoError(t, err)
	redactor, err := OpenRedaction(t.Context(), encryptor, taskID, ciphertext)
	require.NoError(t, err)

	for _, diagnostic := range []string{
		`{"X-Auth":"secret\"\\<&","url":"` + link + `"}`,
		`{"X-Auth":"secret\"\\\u003c\u0026","url":"https://files.example/download?expires=100\u0026sig=attachment-signature"}`,
	} {
		record, err := json.Marshal(map[string]string{"type": "line", "text": diagnostic})
		require.NoError(t, err)
		var output bytes.Buffer
		_, err = redactor.WriteNDJSON(&output, bytes.NewReader(record))
		require.NoError(t, err)
		require.JSONEq(t, `{"type":"line","text":"{\"X-Auth\":\"[REDACTED]\",\"url\":\"[REDACTED]\"}"}`, output.String())
	}
}

func TestLogRedactionMasksPythonJSONDiagnostic(t *testing.T) {
	redactor := newRedactor([]string{`café🚀"<&`})
	input := `{"type":"line","index":4,"text":"diagnostic: {\"value\": \"caf\\u00e9\\ud83d\\ude80\\\"<&\", \"status\": \"ok\"}"}`

	var output bytes.Buffer
	_, err := redactor.WriteNDJSON(&output, strings.NewReader(input))
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"line","index":4,"text":"diagnostic: {\"value\": \"[REDACTED]\", \"status\": \"ok\"}"}`, output.String())
}

func TestLogRedactionMasksBitbucketBasicCredential(t *testing.T) {
	const email, token = "dev@example.test", "fixture-bitbucket-token"
	payload, err := json.Marshal(api.TaskPayload{Environment: []api.EnvironmentVariable{
		{Name: "BITBUCKET_EMAIL", Value: email},
		{Name: "BITBUCKET_TOKEN", Value: token},
	}})
	require.NoError(t, err)
	encryptor := crypto.NewNoOpEncryptor()
	taskID := uuid.New()
	ciphertext, err := SealRedaction(t.Context(), encryptor, taskID, payload)
	require.NoError(t, err)
	redactor, err := OpenRedaction(t.Context(), encryptor, taskID, ciphertext)
	require.NoError(t, err)

	credential := base64.StdEncoding.EncodeToString([]byte(email + ":" + token))
	input := `{"type":"line","text":"Authorization: Basic ` + credential + `; token=` + token + `; checkout"}`
	var output bytes.Buffer
	_, err = redactor.WriteNDJSON(&output, strings.NewReader(input))
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"line","text":"Authorization: Basic [REDACTED]; token=[REDACTED]; checkout"}`, output.String())
}

func TestLogRedactionKeepsCommandCompletionReadable(t *testing.T) {
	redactor := newRedactor([]string{"1", "1234", "status", "passed", "fixture-secret"})
	input := `{"type":"cmd_start","index":1,"text":"command"}
{"type":"line","index":1,"text":"version=1"}
{"type":"cmd_end","index":1,"status":"passed","duration_ms":1234,"detail":"fixture-secret","extra":1234}`

	var output bytes.Buffer
	_, err := redactor.WriteNDJSON(&output, strings.NewReader(input))
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	require.Len(t, lines, 3)
	require.JSONEq(t, `{"type":"cmd_start","index":1,"text":"command"}`, lines[0])
	require.JSONEq(t, `{"type":"line","index":1,"text":"version=[REDACTED]"}`, lines[1])
	require.JSONEq(t, `{"type":"cmd_end","index":1,"status":"passed","duration_ms":0,"detail":"[REDACTED]","extra":"[REDACTED]"}`, lines[2])
}

func TestLogRedactionMasksOverlappingMatches(t *testing.T) {
	redactor := newRedactor([]string{"abc", "cdef", "fghij", "xyx", "ACT"})
	input := `{"type":"line","text":"before abcdefghij xyxyx abcxyx [REDACTED] after"}`

	var output bytes.Buffer
	_, err := redactor.WriteNDJSON(&output, strings.NewReader(input))
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"line","text":"before [REDACTED] [REDACTED] [REDACTED][REDACTED] [REDACTED] after"}`, output.String())
}
