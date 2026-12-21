package reviewer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func reviewTask(t *testing.T, route string) (string, Executor) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SUPERPLANE_TASK_DIR", dir)
	t.Setenv("SUPERPLANE_RESULT_FILE", dir+"/result")
	t.Setenv("GITHUB_TOKEN", "private-github-token")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	require.NoError(t, os.WriteFile(dir+"/reviewer.json", []byte(route), 0600))
	e, err := newExecutor("")
	require.NoError(t, err)
	name := e.(factory).route.Harness
	path := "../components/runner/" + strings.TrimSuffix(name, "-code")
	files := []string{path + "/run.js", "../components/runner/llm_usage.js"}
	if name == "codex" {
		files = append(files, path+"/codex_subscription.js")
	}
	for _, file := range files {
		b, err := os.ReadFile(file)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, filepath.Base(file)), b, 0600))
	}
	return dir, e
}

var discovery = Task{Stage: "candidates", Instructions: discover, Evidence: json.RawMessage(`{"patches":{"code":"untrusted"}}`), Schema: candidateSchema, Limit: 2000, Effort: "medium"}

func TestHostedReview(t *testing.T) {
	dir, e := reviewTask(t, `{"harness":"openrouter","source":"hosted","model":"openrouter/vendor/model"}`)
	t.Setenv("OPENROUTER_API_KEY", "task-key")
	t.Setenv("CUSTOM_LLM_API_KEY", "wrong-key")
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/chat/completions", r.URL.Path)
		assert.Equal(t, "Bearer task-key", r.Header.Get("Authorization"))
		var body map[string]any
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "vendor/model", body["model"])
		assert.NotContains(t, body, "tools")
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			return
		}
		fmt.Fprint(w, `{"model":"vendor/model","choices":[{"finish_reason":"stop","message":{"content":"{\"candidates\":[]}"}}],"usage":{"prompt_tokens":45,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":12},"completion_tokens_details":{"reasoning_tokens":3},"cost":0.02}}`)
	}))
	defer server.Close()
	t.Setenv("OPENROUTER_BASE_URL", server.URL)
	for range 2 {
		result, err := e.Complete(t.Context(), discovery)
		require.NoError(t, err)
		require.JSONEq(t, `{"candidates":[]}`, string(result.Data))
		require.Equal(t, 45, result.Incoming)
		require.Equal(t, 20, result.Outgoing)
		require.Equal(t, 12, result.Cached)
	}
	b, err := os.ReadFile(dir + "/result")
	require.NoError(t, err)
	var receipt struct {
		Usage map[string]int
		Cost  float64 `json:"total_cost_usd"`
	}
	require.NoError(t, json.Unmarshal(b, &receipt))
	require.Equal(t, map[string]int{"input_tokens": 66, "cache_read_input_tokens": 24, "cache_creation_input_tokens": 0, "output_tokens": 34, "reasoning_tokens": 6}, receipt.Usage)
	require.Equal(t, 0.04, receipt.Cost)
}

func TestReviewCLIs(t *testing.T) {
	for _, tc := range []struct{ harness, source, key, check string }{
		{"codex", "integration", "OPENAI_API_KEY", `
 assert.equal(env.CODEX_API_KEY,"selected");
 assert(args.includes('openai_base_url="https://proxy.example/v1"'));
 assert.equal(args[args.indexOf("--sandbox")+1],"read-only");
 assert(args.includes("features.shell_tool=false"));
 assert(args.includes("--ignore-user-config"));
 fs.writeFileSync(args[args.indexOf("--output-last-message")+1],result);
 console.log(JSON.stringify({type:"turn.completed",usage:{input_tokens:15,cached_input_tokens:5,output_tokens:10}}));`},
		{"codex", "subscription", "SUPERPLANE_CODEX_SUBSCRIPTION_TOKEN", `
 assert(env.CODEX_HOME.endsWith("/codex-home"));
 assert(!env.CODEX_API_KEY && !env.OPENAI_API_KEY && !env.OPENAI_BASE_URL);
 fs.writeFileSync(args[args.indexOf("--output-last-message")+1],result);
 console.log(JSON.stringify({type:"turn.completed",usage:{input_tokens:15,cached_input_tokens:5,output_tokens:10}}));`},
		{"claude-code", "secret", "ANTHROPIC_API_KEY", `
 assert.equal(env.ANTHROPIC_API_KEY,"selected");
 assert.equal(env.ANTHROPIC_BASE_URL,"https://proxy.example");
 assert(!env.ANTHROPIC_AUTH_TOKEN && !env.CLAUDE_CODE_OAUTH_TOKEN);
 assert.equal(args[args.indexOf("--tools")+1],"");
 assert(args.includes("--bare"));
 console.log(JSON.stringify({subtype:"success",result,usage:{input_tokens:10,cache_read_input_tokens:5,output_tokens:10}}));`},
		{"claude-code", "subscription", "SUPERPLANE_CLAUDE_SUBSCRIPTION_PROXY", `
 assert.equal(env.CLAUDE_CODE_OAUTH_TOKEN,"superplane-proxy");
 assert.equal(env.ANTHROPIC_BASE_URL,"selected");
 assert(!env.ANTHROPIC_API_KEY && !env.ANTHROPIC_AUTH_TOKEN);
 assert(args.includes("--strict-mcp-config"));
 console.log(JSON.stringify({subtype:"success",result,usage:{input_tokens:10,cache_read_input_tokens:5,output_tokens:10}}));`},
	} {
		t.Run(tc.harness+"/"+tc.source, func(t *testing.T) {
			dir, e := reviewTask(t, fmt.Sprintf(`{"harness":%q,"source":%q,"model":"chosen-model"}`, tc.harness, tc.source))
			for _, name := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
				t.Setenv(name, "unrelated")
			}
			t.Setenv("OPENAI_BASE_URL", "https://proxy.example/v1")
			t.Setenv("ANTHROPIC_BASE_URL", "https://proxy.example")
			t.Setenv(tc.key, "selected")
			script := `#!/usr/bin/env node
 const fs=require("fs"),assert=require("assert"),args=process.argv.slice(2),env=process.env;
 const result='{"candidates":[]}';
 assert.equal(fs.realpathSync(env.HOME),process.cwd());
 assert(!env.GITHUB_TOKEN);
 assert(args.includes("chosen-model"));
 assert(fs.readFileSync(0,"utf8").includes("untrusted"));
 ` + tc.check
			require.NoError(t, os.WriteFile(dir+"/"+strings.TrimSuffix(tc.harness, "-code"), []byte(script), 0700))
			got, err := e.Complete(t.Context(), discovery)
			require.NoError(t, err)
			require.Equal(t, 15, got.Incoming)
			require.Equal(t, 10, got.Outgoing)
			require.Equal(t, 5, got.Cached)
		})
	}
}

func TestFactoryCannotFallBackToLocalCredentials(t *testing.T) {
	t.Setenv("SUPERPLANE_TASK_DIR", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "local")
	_, err := newExecutor("")
	require.Error(t, err)
	_, err = newExecutor("override")
	require.Error(t, err)
	_, e := reviewTask(t, `{"harness":"openrouter","provider":"custom","source":"integration","model":"custom/model"}`)
	t.Setenv("CUSTOM_LLM_API_KEY", "")
	_, err = e.Complete(context.Background(), discovery)
	require.Error(t, err)
}

func TestLocalCompletion(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "local")
	redirects := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/unexpected", http.StatusTemporaryRedirect)
		case "/unexpected":
			redirects++
		default:
			fmt.Fprint(w, `{"status":"incomplete","output":[{"type":"message","content":[{"type":"output_text","text":"{}"}]}]}`)
		}
	}))
	defer server.Close()
	for _, p := range []string{"/redirect", "/incomplete"} {
		_, err := (localOpenAI{"local-model", server.URL + p}).Complete(t.Context(), discovery)
		require.Error(t, err)
	}
	require.Zero(t, redirects)
}

func TestCustomReviewProtocols(t *testing.T) {
	for _, tc := range []struct{ api, path, answer string }{
		{"openai", "/responses", `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"{\"candidates\":[]}"}]}],"usage":{"input_tokens":30,"output_tokens":9}}`},
		{"openai-compatible", "/chat/completions", `{"choices":[{"finish_reason":"stop","message":{"content":"{\"candidates\":[]}"}}],"usage":{"prompt_tokens":30,"completion_tokens":9}}`},
		{"anthropic", "/messages", `{"stop_reason":"end_turn","content":[{"type":"text","text":"{\"candidates\":[]}"}],"usage":{"input_tokens":28,"cache_read_input_tokens":2,"output_tokens":9}}`},
	} {
		t.Run(tc.api, func(t *testing.T) {
			_, e := reviewTask(t, `{"harness":"openrouter","source":"integration","provider":"custom","model":"custom/selected"}`)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, tc.path, r.URL.Path)
				if tc.api == "anthropic" {
					assert.Equal(t, "fixture", r.Header.Get("x-api-key"))
				} else {
					assert.Equal(t, "Bearer fixture", r.Header.Get("Authorization"))
				}
				var body map[string]any
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.Equal(t, "selected", body["model"])
				assert.NotContains(t, body, "tools")
				fmt.Fprint(w, tc.answer)
			}))
			defer server.Close()
			t.Setenv("CUSTOM_LLM_BASE_URL", server.URL)
			t.Setenv("CUSTOM_LLM_API_KEY", "fixture")
			t.Setenv("CUSTOM_LLM_API_TYPE", tc.api)
			got, err := e.Complete(t.Context(), discovery)
			require.NoError(t, err)
			require.Equal(t, 30, got.Incoming)
			require.JSONEq(t, `{"candidates":[]}`, string(got.Data))
		})
	}
}

func TestFactoryRejectsRouteOutsideTask(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SUPERPLANE_TASK_DIR", dir)
	route := filepath.Join(t.TempDir(), "other.json")
	require.NoError(t, os.WriteFile(route, []byte(`{"harness":"openrouter","source":"hosted","model":"vendor/model"}`), 0600))
	require.NoError(t, os.Symlink(route, filepath.Join(dir, "reviewer.json")))
	_, err := newExecutor("")
	require.Error(t, err)
}
