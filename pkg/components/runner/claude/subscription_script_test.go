package claude

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fixtures are terminal output from `claude setup-token` (Claude Code
// 2.1.332), recorded through the pty bridge and encoded as JSON strings so
// terminal escapes stay out of diffs. The sign-in handles are replaced.
// setup_token_rejected_code.json starts after an invalid code was entered and
// Enter was pressed to retry.
const (
	promptFixture   = "testdata/setup_token_prompt.json"
	rejectedFixture = "testdata/setup_token_rejected_code.json"
	fixtureURL      = "https://claude.ai/oauth/authorize?TESThandleForParsingOnly00000000000000000000"
	retryFixtureURL = "https://claude.ai/oauth/authorize?TESTretryHandleForParsing0000000000000000000"
	fakeToken       = "sk-ant-oat01-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA_bbbb-cccc"
)

func runSubscriptionHelper(t *testing.T, body string, args ...string) string {
	t.Helper()
	script, err := filepath.Abs("claude_subscription.js")
	require.NoError(t, err)
	cmd := exec.Command("node", append([]string{"-e", body, script}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func fixturePath(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(name)
	require.NoError(t, err)
	return path
}

func TestClaudeSetupTokenParsesTheRecordedSignInLink(t *testing.T) {
	out := runSubscriptionHelper(t, `
const m = require(process.argv[1]);
const fs = require("fs");
const raw = JSON.parse(fs.readFileSync(process.argv[2], "utf8"));
const withoutHyperlink = raw.replace(/\u001b\]8;[^\u0007]*\u0007/g, "");
const url = process.argv[3];
const urlStart = withoutHyperlink.indexOf(url);
const partialChunks = [url.indexOf("?"), url.length - 1, url.length]
  .map((length) => m.parseAuthorizeUrl(withoutHyperlink.slice(0, urlStart + length)));
process.stdout.write(JSON.stringify({
  url: m.parseAuthorizeUrl(raw),
  visibleUrl: m.parseAuthorizeUrl(withoutHyperlink),
  partialChunks,
  token: m.parseOAuthToken(raw),
  failure: m.parseLoginFailure(raw),
  prompt: m.stripTerminalSequences(raw).includes("Paste code here if prompted"),
}));`, fixturePath(t, promptFixture), fixtureURL)
	var result struct {
		URL           string   `json:"url"`
		VisibleURL    string   `json:"visibleUrl"`
		PartialChunks []string `json:"partialChunks"`
		Token         string   `json:"token"`
		Failure       string   `json:"failure"`
		Prompt        bool     `json:"prompt"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Equal(t, fixtureURL, result.URL)
	assert.Equal(t, fixtureURL, result.VisibleURL, "the visible URL must not merge with the next word")
	assert.Equal(t, []string{"", "", ""}, result.PartialChunks, "the visible URL must wait for a delimiter")
	assert.Empty(t, result.Token)
	assert.Empty(t, result.Failure)
	assert.True(t, result.Prompt)
}

func TestClaudeSetupTokenRecognizesARejectedCodeAndTheRetryLink(t *testing.T) {
	out := runSubscriptionHelper(t, `
const m = require(process.argv[1]);
const raw = JSON.parse(require("fs").readFileSync(process.argv[2], "utf8"));
process.stdout.write(JSON.stringify({ outcome: m.codeOutcome(raw), url: m.parseAuthorizeUrl(raw) }));`, fixturePath(t, rejectedFixture))
	var result struct {
		Outcome struct {
			Token   string `json:"token"`
			Failure string `json:"failure"`
			Retry   bool   `json:"retry"`
		} `json:"outcome"`
		URL string `json:"url"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Empty(t, result.Outcome.Token)
	assert.Contains(t, result.Outcome.Failure, "did not accept the code")
	assert.True(t, result.Outcome.Retry)
	assert.Equal(t, retryFixtureURL, result.URL)
}

func TestClaudeSetupTokenParsesAndRedactsTheToken(t *testing.T) {
	out := runSubscriptionHelper(t, `
const m = require(process.argv[1]);
const raw = "\u001b[2G✓\u001b[4GLong-lived\u001b[15Gauthentication\u001b[30Gtoken\u001b[36Gcreated\r\n\u001b[2G" + process.argv[2] + "\u001b[K\r\n\u001b[2GStore\u001b[8Gthis\u001b[13Gtoken";
process.stdout.write(JSON.stringify({ token: m.parseOAuthToken(raw), redacted: m.redactLoginOutput(raw + " code-123", ["code-123"]) }));`, fakeToken)
	var result struct {
		Token    string `json:"token"`
		Redacted string `json:"redacted"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Equal(t, fakeToken, result.Token)
	assert.NotContains(t, result.Redacted, "sk-ant-")
	assert.NotContains(t, result.Redacted, "code-123")
}

func TestClaudeSetupTokenRemovesRunnerCredentialsFromTheCLI(t *testing.T) {
	out := runSubscriptionHelper(t, `
const m = require(process.argv[1]);
const env = m.loginChildEnv({
  SUPERPLANE_TASK_DIR: "/task",
  ANTHROPIC_API_KEY: "key",
  ANTHROPIC_AUTH_TOKEN: "auth",
  CLAUDE_CODE_OAUTH_TOKEN: "oauth",
  SUPERPLANE_CLAUDE_SUBSCRIPTION_TOKEN: "jwt",
});
process.stdout.write(JSON.stringify(env));`)
	var env map[string]string
	require.NoError(t, json.Unmarshal([]byte(out), &env))
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "SUPERPLANE_CLAUDE_SUBSCRIPTION_TOKEN"} {
		assert.NotContains(t, env, name)
	}
	assert.Equal(t, "/task/claude-login-config", env["CLAUDE_CONFIG_DIR"])
	assert.Equal(t, "true", env["BROWSER"])
}

// fakeClaudeCLI replays the recorded terminal output. It rejects every code
// except "good-code", like Claude Code 2.1 does, and offers a retry.
const fakeClaudeCLI = `#!/usr/bin/env node
const fs = require("fs");
if (process.argv.includes("--input-format")) {
  if (process.env.CLAUDE_CODE_OAUTH_TOKEN !== process.env.FAKE_TOKEN || process.env.SUPERPLANE_CLAUDE_SUBSCRIPTION_TOKEN) process.exit(2);
  require("node:readline").createInterface({ input: process.stdin }).on("line", (line) => {
    const message = JSON.parse(line);
    if (message.type !== "control_request" || message.request.subtype !== "initialize") process.exit(3);
    setTimeout(() => console.log(JSON.stringify({type: "control_response", response: {subtype: "success", request_id: message.request_id,
      response: {models: [
        {value: "default", displayName: "Default", resolvedModel: "claude-sonnet-5-5", supportedEffortLevels: ["low", "high", "xhigh", "max"]},
        {value: "sonnet", displayName: "Sonnet", resolvedModel: "claude-sonnet-5-5", supportedEffortLevels: ["low", "high", "xhigh", "max", "future-level", "high"]},
        {value: "haiku", displayName: "Haiku", resolvedModel: "claude-haiku-4-5", supportsEffort: false},
        {value: "opus", displayName: "Opus", resolvedModel: "claude-opus-5-5"},
      ]}}})), 25);
  }).on("close", () => process.exit(1));
  return;
}
if (process.argv[2] !== "setup-token") process.exit(2);
const prompt = JSON.parse(fs.readFileSync(process.env.FAKE_PROMPT, "utf8"));
const rejectedRaw = JSON.parse(fs.readFileSync(process.env.FAKE_REJECTED, "utf8"));
const rejected = rejectedRaw.slice(0, rejectedRaw.indexOf("retry") + "retry".length) + "\u001b[39m\r\n";
if (!process.stdin.isTTY) { process.stderr.write("no tty\n"); process.exit(3); }
fs.appendFileSync(process.env.FAKE_LOG, "columns=" + process.stdout.columns + "\n");
process.stdin.setRawMode(true);
process.stdout.write(prompt);
let buffer = "";
let waitingForRetry = false;
process.stdin.on("data", (data) => {
  buffer += data.toString();
  let index;
  while ((index = buffer.indexOf("\r")) >= 0) {
    const input = buffer.slice(0, index);
    buffer = buffer.slice(index + 1);
    if (waitingForRetry) {
      waitingForRetry = false;
      process.stdout.write(prompt);
      continue;
    }
    fs.appendFileSync(process.env.FAKE_LOG, "code=" + input + "\n");
    if (input === "good-code") {
      const token = process.env.FAKE_TOKEN;
      process.stdout.write("\u001b[2G✓\u001b[4GLong-lived\u001b[15Gtoken\r\n\u001b[2G" + token.slice(0, -8));
      setTimeout(() => process.stdout.write(token.slice(-8), () => process.exit(0)), 150);
      return;
    }
    process.stdout.write("\u001b[2G" + "*".repeat(input.length) + "\r\n" + rejected);
    waitingForRetry = true;
  }
});
`

type fakeClaudeProgress struct {
	AuthorizeURL string `json:"authorizeUrl"`
	Error        string `json:"error"`
	Attempt      int    `json:"attempt"`
}

type fakeClaudeServer struct {
	mu                  sync.Mutex
	codes               []string
	progress            []fakeClaudeProgress
	acknowledged        []int
	droppedCodeResponse bool
	token               string
	models              json.RawMessage
}

func (f *fakeClaudeServer) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	auth := func(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer login-jwt" }
	mux.HandleFunc("/api/v1/runner/claude-subscription/progress", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body fakeClaudeProgress
		raw, _ := io.ReadAll(r.Body)
		require.NoError(t, json.Unmarshal(raw, &body))
		f.mu.Lock()
		f.progress = append(f.progress, body)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"accepted":true}`))
	})
	mux.HandleFunc("/api/v1/runner/claude-subscription/code", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method == http.MethodPost {
			var receipt struct{ Attempt int }
			if err := json.NewDecoder(r.Body).Decode(&receipt); err != nil || len(f.codes) == 0 || receipt.Attempt != len(f.progress) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.codes = f.codes[1:]
			f.acknowledged = append(f.acknowledged, receipt.Attempt)
			_, _ = w.Write([]byte(`{"accepted":true}`))
			return
		}
		// A code is available only after the CLI showed a link for it.
		if len(f.codes) == 0 || len(f.progress) < 3-len(f.codes) {
			_, _ = w.Write([]byte(`{"pending":true}`))
			return
		}
		if !f.droppedCodeResponse {
			// Simulate an interrupted response after the runner received the headers.
			f.droppedCodeResponse = true
			w.Header().Set("Content-Length", "64")
			_, _ = w.Write([]byte(`{"code":`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"code": f.codes[0]})
	})
	mux.HandleFunc("/api/v1/runner/claude-subscription/checkpoint", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Token  string
			Models json.RawMessage
		}
		raw, _ := io.ReadAll(r.Body)
		require.NoError(t, json.Unmarshal(raw, &body))
		f.mu.Lock()
		f.token = body.Token
		f.models = body.Models
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"accepted":true}`))
	})
	return mux
}

func TestClaudeSetupTokenLoginRetriesARejectedCodeThroughThePty(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is required for the pty bridge")
	}
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeClaudeCLI), 0o755))
	taskDir := t.TempDir()
	log := filepath.Join(t.TempDir(), "cli.log")

	fake := &fakeClaudeServer{codes: []string{"wrong-code", "good-code"}}
	server := httptest.NewServer(fake.handler(t))
	defer server.Close()

	script, err := filepath.Abs("claude_subscription.js")
	require.NoError(t, err)
	resultFile := filepath.Join(taskDir, "result.json")
	cmd := exec.Command("node", script, "login")
	cmd.Env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"SUPERPLANE_TASK_DIR="+taskDir,
		"SUPERPLANE_RESULT_FILE="+resultFile,
		"SUPERPLANE_BASE_URL="+server.URL,
		"SUPERPLANE_CLAUDE_SUBSCRIPTION_TOKEN=login-jwt",
		"FAKE_PROMPT="+fixturePath(t, promptFixture),
		"FAKE_REJECTED="+fixturePath(t, rejectedFixture),
		"FAKE_LOG="+log,
		"FAKE_TOKEN="+fakeToken,
	)
	done := make(chan struct{})
	var out []byte
	go func() {
		out, err = cmd.CombinedOutput()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the sign-in helper did not finish")
	}
	require.NoError(t, err, string(out))

	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Equal(t, fakeToken, fake.token)
	assert.JSONEq(t, `[
		{"id":"default","displayName":"Claude Sonnet 5.5 (default)","resolvedModel":"claude-sonnet-5-5","supportedEffortLevels":["low","high","xhigh","max"]},
		{"id":"sonnet","displayName":"Claude Sonnet 5.5","resolvedModel":"claude-sonnet-5-5","supportedEffortLevels":["low","high","xhigh","max"]},
		{"id":"haiku","displayName":"Claude Haiku 4.5","resolvedModel":"claude-haiku-4-5","supportedEffortLevels":[]},
		{"id":"opus","displayName":"Claude Opus 5.5","resolvedModel":"claude-opus-5-5"}
	]`, string(fake.models))
	require.Len(t, fake.progress, 2)
	assert.Equal(t, fixtureURL, fake.progress[0].AuthorizeURL)
	assert.Empty(t, fake.progress[0].Error)
	assert.Equal(t, fixtureURL, fake.progress[1].AuthorizeURL)
	assert.Contains(t, fake.progress[1].Error, "did not accept the code")
	assert.Equal(t, []int{1, 2}, []int{fake.progress[0].Attempt, fake.progress[1].Attempt})
	assert.Equal(t, []int{1, 2}, fake.acknowledged)

	cli, err := os.ReadFile(log)
	require.NoError(t, err)
	assert.Contains(t, string(cli), "columns=4000")
	assert.Contains(t, string(cli), "code=wrong-code\ncode=good-code\n")
	assert.NotContains(t, string(out), fakeToken, "the helper must not print the token")
	assert.NotContains(t, string(out), "good-code", "the helper must not print the code")
	assert.NoDirExists(t, filepath.Join(taskDir, "claude-login-config"))
	result, err := os.ReadFile(resultFile)
	require.NoError(t, err)
	assert.True(t, strings.Contains(string(result), `"is_error":false`))
}
