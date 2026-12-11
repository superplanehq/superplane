package openrouter

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
)

func TestOpenRouterModelIdPrefixesCatalogIds(t *testing.T) {
	assert.Equal(t, "openrouter/anthropic/claude-sonnet-4-6", jsString(t, "openRouterModelId", "anthropic/claude-sonnet-4-6"))
	assert.Equal(t, "openrouter/anthropic/claude-sonnet-4-6", jsString(t, "openRouterModelId", "openrouter/anthropic/claude-sonnet-4-6"))
}

func TestClassifyOpenRouterErrorDetectsRateLimitsAndHardFailures(t *testing.T) {
	rpm := "Rate limit exceeded: new-account-rpm/x-ai/grok-4.6-20260810. Rate limit reached: new accounts are limited to 20 requests per minute for this model. Please retry shortly."
	assert.Equal(t, "rate_limit", jsClassify(t, rpm))
	assert.Equal(t, "rate_limit", jsClassify(t, "HTTP 429 Too Many Requests"))
	assert.Equal(t, "hard", jsClassify(t, "Invalid API key"))
	assert.Equal(t, "hard", jsClassify(t, "Insufficient credits"))
	assert.Equal(t, "hard", jsClassify(t, "unknown model: nope"))
	assert.Equal(t, "hard", jsClassify(t, "error Model unavailable: custom/nope provider.no-route"))
	assert.Equal(t, "hard", jsClassify(t, "error 401 provider.auth"))
	assert.Equal(t, "configuration", jsClassify(t, "Ignored invalid OpenCode configuration at $.permissions: skipped malformed recognized value"))
	assert.Equal(t, "retryable", jsClassify(t, "HTTP 503 Service Unavailable"))
	assert.Equal(t, "retryable", jsClassify(t, "Provider returned error"))
	assert.Equal(t, "retryable", jsClassify(t, "The model is currently overloaded"))
	assert.Equal(t, "other", jsClassify(t, "opencode crashed"))
}

func TestOpencodeRunArgsAddsVariantForThinking(t *testing.T) {
	args := jsOpencodeArgs(t, map[string]any{
		"model":    "x-ai/grok-4.6",
		"prompt":   "do the work",
		"thinking": "high",
	})
	assert.Contains(t, args, "--thinking")
	assert.Contains(t, args, "openrouter/x-ai/grok-4.6#high")
	assert.NotContains(t, args, "--variant")
}

func TestOpencodeRunArgsOmitsVariantForDefaultThinking(t *testing.T) {
	args := jsOpencodeArgs(t, map[string]any{
		"model":  "x-ai/grok-4.6",
		"prompt": "do the work",
	})
	assert.Contains(t, args, "--thinking")
	assert.Contains(t, args, "openrouter/x-ai/grok-4.6")
	assert.NotContains(t, args, "--variant")
}

func TestOpencodeRunArgsUsesStandaloneArchivedJSONRun(t *testing.T) {
	args := jsOpencodeArgs(t, map[string]any{
		"model":   "x-ai/grok-4.6",
		"prompt":  "--do the work",
		"session": "",
	})
	assert.Equal(t, []string{
		"run", "--standalone", "--format", "json", "--thinking", "--auto", "--archived",
		"-m", "openrouter/x-ai/grok-4.6",
		"--", "--do the work",
	}, args)
	assert.NotContains(t, args, "--pure")
	assert.NotContains(t, args, "--dir")
	assert.NotContains(t, args, "--print-logs")
	assert.NotContains(t, args, "--agent")
}

func TestOpencodeRunArgsContinuesSession(t *testing.T) {
	args := jsOpencodeArgs(t, map[string]any{
		"model":     "anthropic/claude-sonnet-4-6",
		"prompt":    "next",
		"sessionID": "ses_abc",
	})
	assert.Contains(t, args, "--session")
	assert.Contains(t, args, "ses_abc")
	assert.Contains(t, args, "-m")
	assert.Contains(t, args, "openrouter/anthropic/claude-sonnet-4-6")
}

func TestBuildOpenCodeConfigWritesCustomProvider(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(map[string]any{
		"taskDir": "/task",
		"env": map[string]string{
			"CUSTOM_LLM_API_KEY":  "token",
			"CUSTOM_LLM_BASE_URL": "https://models.example/v1",
			"CUSTOM_LLM_API_TYPE": "openai-compatible",
		},
		"models": []string{"kimi-k3"},
	})
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { buildOpenCodeConfig } = require(process.argv[1]); process.stdout.write(JSON.stringify(buildOpenCodeConfig(JSON.parse(process.argv[2]))));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var config map[string]any
	require.NoError(t, json.Unmarshal(out, &config))

	assert.NotContains(t, config, "provider")
	providers, _ := config["providers"].(map[string]any)
	custom, _ := providers["custom"].(map[string]any)
	assert.Equal(t, "@opencode/ai/providers/openai-compatible", custom["package"])
	assert.Equal(t, "Custom", custom["name"])
	settings, _ := custom["settings"].(map[string]any)
	assert.Equal(t, "token", settings["apiKey"])
	assert.Equal(t, "https://models.example/v1", settings["baseURL"])
	models, _ := custom["models"].(map[string]any)
	model, _ := models["kimi-k3"].(map[string]any)
	assert.Equal(t, map[string]any{"input": []any{"text", "image"}}, model["capabilities"])
	_, hasOpenRouter := providers["openrouter"]
	assert.False(t, hasOpenRouter)

	args := jsOpencodeArgs(t, map[string]any{
		"model":  "kimi-k3",
		"prompt": "do the work",
		"env": map[string]string{
			"CUSTOM_LLM_API_KEY":  "token",
			"CUSTOM_LLM_BASE_URL": "https://models.example/v1",
			"CUSTOM_LLM_API_TYPE": "openai-compatible",
		},
	})
	assert.Contains(t, args, "custom/kimi-k3")
	assert.NotContains(t, args, "openrouter/kimi-k3")
}

func TestBuildOpenCodeConfigWritesBaseURLAndAnalysisMCP(t *testing.T) {
	config := jsBuildConfig(t, "/task", map[string]string{
		"OPENROUTER_API_KEY":               "sk-or",
		"OPENROUTER_BASE_URL":              "https://proxy.example/openrouter",
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
	})
	providers, _ := config["providers"].(map[string]any)
	openrouter, _ := providers["openrouter"].(map[string]any)
	settings, _ := openrouter["settings"].(map[string]any)
	assert.Equal(t, "sk-or", settings["apiKey"])
	assert.Equal(t, "https://proxy.example/openrouter", settings["baseURL"])
	assert.Equal(t, "deny", permissionEffect(t, config, "edit"))
	assert.Equal(t, "deny", permissionEffect(t, config, "question"))
	assert.Equal(t, "allow", permissionEffect(t, config, "read"))
	assert.Equal(t, "allow", permissionEffect(t, config, "shell"))
	assert.NotContains(t, mcpServers(t, config), "superplane")
	assert.NotNil(t, config["instructions"])
}

func TestBuildOpenCodeConfigDeniesCodeModeAndRunnerIrrelevantTools(t *testing.T) {
	config := jsBuildConfig(t, "/task", map[string]string{})
	assert.NotContains(t, config, "permission")
	for _, action := range []string{
		"execute",
		"automation_create",
		"automation_delete",
		"classify",
		"generate_image",
		"generate_video",
		"opencode_session_move",
		"opencode_worktree_create",
	} {
		assert.Equal(t, "deny", permissionEffect(t, config, action), action)
	}
	for _, action := range []string{"edit", "write", "shell", "read", "question", "subagent", "webfetch"} {
		assert.Equal(t, "allow", permissionEffect(t, config, action), action)
	}
}

func TestBuildOpenCodeConfigWritesAnalysisInstructions(t *testing.T) {
	config := jsBuildConfig(t, "/task", map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
	})
	instructions, _ := config["instructions"].([]any)
	require.Equal(t, []any{"/task/analysis_protocol.md"}, instructions)
}

func TestBuildOpenCodeConfigAddsWorkspaceRepositoryReferences(t *testing.T) {
	taskDir := t.TempDir()
	workspaceRoot := t.TempDir()
	writeWorkspaceContext(t, taskDir, workspaceRoot, []map[string]any{
		{"repository": "acme/app", "directory": "context/acme/app"},
		{"repository": "acme/foo-bar", "directory": "context/acme/foo-bar"},
		{"repository": "acme-foo/bar", "directory": "context/acme-foo/bar", "readOnly": true},
	})
	writeGitCheckout(t, filepath.Join(workspaceRoot, "context/acme/foo-bar"))
	writeGitCheckout(t, filepath.Join(workspaceRoot, "context/acme-foo/bar"))

	config := jsBuildConfig(t, taskDir, map[string]string{"REPO": "acme/app"})
	references, ok := config["references"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, map[string]any{
		"path": filepath.Join(workspaceRoot, "context/acme/foo-bar"),
		"description": "Workspace repository acme/foo-bar (read and write). " +
			"Inspect this checkout when the task involves this repository.",
	}, references["acme-foo-bar"])
	assert.Equal(t, map[string]any{
		"path": filepath.Join(workspaceRoot, "context/acme-foo/bar"),
		"description": "Workspace repository acme-foo/bar (read only). " +
			"Inspect this checkout when the task involves this repository.",
	}, references["acme-foo-bar-2"])
	instructions, ok := config["instructions"].([]any)
	require.True(t, ok)
	require.Contains(t, instructions, filepath.Join(taskDir, "workspace_repositories.md"))
	workspaceInstructions, err := os.ReadFile(filepath.Join(taskDir, "workspace_repositories.md"))
	require.NoError(t, err)
	assert.Contains(t, string(workspaceInstructions), "acme/foo-bar")
	assert.Contains(t, string(workspaceInstructions), filepath.Join(workspaceRoot, "context/acme/foo-bar"))
}

func TestBuildOpenCodeConfigOmitsPrimaryOnlyWorkspaceReferences(t *testing.T) {
	taskDir := t.TempDir()
	writeWorkspaceContext(t, taskDir, t.TempDir(), []map[string]any{
		{"repository": "acme/app", "directory": "context/acme/app"},
	})

	config := jsBuildConfig(t, taskDir, map[string]string{"REPO_URL": "https://github.com/acme/app.git"})
	assert.Nil(t, config["references"])
}

func TestBuildOpenCodeConfigRejectsInvalidWorkspaceRepositoryReferences(t *testing.T) {
	for name, context := range map[string]string{
		"malformed manifest": `{`,
		"escaping directory": `{"repositories":[{"repository":"acme/web","directory":"../web"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			taskDir := t.TempDir()
			workspaceRoot := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "task_cwd"), []byte(workspaceRoot+"\n"), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "workspace_context.json"), []byte(context), 0o644))

			output := jsBuildConfigFailure(t, taskDir, map[string]string{"REPO": "acme/app"})
			assert.Contains(t, output, "workspace_context.json")
		})
	}

	t.Run("symlink outside context", func(t *testing.T) {
		taskDir := t.TempDir()
		workspaceRoot := t.TempDir()
		outside := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(workspaceRoot, "context"), 0o755))
		require.NoError(t, os.Symlink(outside, filepath.Join(workspaceRoot, "context", "web")))
		writeWorkspaceContext(t, taskDir, workspaceRoot, []map[string]any{
			{"repository": "acme/web", "directory": "context/web"},
		})

		output := jsBuildConfigFailure(t, taskDir, map[string]string{"REPO": "acme/app"})
		assert.Contains(t, output, "workspace_context.json directory resolves outside context/")
	})
}

func TestBuildOpenCodeConfigKeepsProtocolAtInstructionPriority(t *testing.T) {
	protocol, err := os.ReadFile(filepath.Join("..", "analysis_protocol_review.md"))
	require.NoError(t, err)
	config := jsBuildConfigWithPrompt(t, "/task", map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
	}, string(protocol)+"\n\nTask:\nFix retries.")
	require.Equal(t, []any{"/task/analysis_protocol.md"}, config["instructions"])
}

func TestRunPromptRecordsPlanningAgentReply(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "anthropic/claude-sonnet-4-6",
		env: map[string]string{
			"SUPERPLANE_PLANNING_SESSION_ID":   "plan-1",
			"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
		},
		spawns: []spawnScript{successSpawn("I found the retry seam.")},
	})

	require.Equal(t, 0, result.exitCode, result.output)
	assert.Equal(t, []string{"I found the retry seam."}, result.agentMessages)
}

func TestPlanningFollowUpReceivesToolGuidanceInSharedInstructions(t *testing.T) {
	dir := t.TempDir()
	writeTaskHelpers(t, dir)
	copyScript(t, dir, "run.js", "run.js")
	for _, file := range runner.AppendPlanningSessionMCPFiles(nil) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, file.Path), []byte(file.Content), 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "follow_up_loop.js"), []byte(runner.FollowUpLoopScript()), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "prompt_count"), []byte("1\n"), 0o644))
	cmd := exec.Command("node", "-e", `process.stdout.write(require(process.argv[1]).writePrompt(process.argv[2], "Inspect the UI in a browser and search for design references."));`, filepath.Join(dir, "follow_up_loop.js"), dir)
	promptFile, err := cmd.CombinedOutput()
	require.NoError(t, err, string(promptFile))
	promptName, err := filepath.Rel(dir, string(promptFile))
	require.NoError(t, err)
	result := runPromptInDir(t, dir, promptName, "anthropic/claude-sonnet-4-6", []spawnScript{successSpawn("Inspection complete.")}, map[string]string{
		"SUPERPLANE_PLANNING_SESSION_ID":   "plan-1",
		"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
		"SUPERPLANE_ANALYSIS_REWIND":       "yes",
	}, nil, nil, "")
	require.Equal(t, 0, result.exitCode, result.output, result.stderr)
	require.Len(t, result.spawns, 1)
	assert.NotContains(t, result.spawns[0], "--session")
	config := resultPayload(t, filepath.Join(dir, "opencode.json"))
	instructions, ok := config["instructions"].([]any)
	require.True(t, ok)
	require.Contains(t, instructions, filepath.Join(dir, "analysis_protocol.md"))
	protocol, err := os.ReadFile(filepath.Join(dir, "analysis_protocol.md"))
	require.NoError(t, err)
	assert.Contains(t, string(protocol), "discover its exposed tools and call a permitted tool")
	assert.Contains(t, string(protocol), "Preserve disabled connections and tool restrictions")
	assert.Contains(t, string(protocol), "Run the installed `playwright cli` on the runner host")
	assert.Contains(t, string(protocol), "Browser navigation alone does not require screenshots, video, or artifact uploads")
}

func TestRunPromptIsolatesProjectConfigAndPreservesInstructions(t *testing.T) {
	for _, projectConfig := range []string{"", `{"permissions":{"edit":"allow"},"agents":{"triaging":{"permissions":{"edit":"allow"}}}}`} {
		t.Run(fmt.Sprintf("project config present=%t", projectConfig != ""), func(t *testing.T) {
			repo := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(repo, ".git"), 0o755))
			rootInstructions := filepath.Join(repo, "AGENTS.md")
			require.NoError(t, os.WriteFile(rootInstructions, []byte("Root instructions."), 0o644))
			cwd := filepath.Join(repo, "src")
			require.NoError(t, os.Mkdir(cwd, 0o755))
			nestedInstructions := filepath.Join(cwd, "AGENTS.md")
			require.NoError(t, os.WriteFile(nestedInstructions, []byte("Nested instructions."), 0o644))
			configPath := filepath.Join(repo, "opencode.json")
			if projectConfig != "" {
				require.NoError(t, os.WriteFile(configPath, []byte(projectConfig), 0o644))
			}
			result := runOpenRouterPrompt(t, promptHarness{
				cwd: cwd,
				env: map[string]string{
					"SUPERPLANE_PLANNING_SESSION_ID":   "plan-1",
					"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
					"OPENCODE_CONFIG":                  "/inherited/opencode.json",
					"OPENCODE_CONFIG_CONTENT":          projectConfig,
					"OPENCODE_CONFIG_DIR":              repo,
					"OPENCODE_PERMISSION":              `{"edit":"allow"}`,
					"OPENCODE_FLAGS":                   "experimental",
				},
				spawns: []spawnScript{successSpawn("Plan complete.")},
			})
			require.Equal(t, 0, result.exitCode, result.output, result.stderr)
			require.Len(t, result.childOptions, 1)
			child := result.childOptions[0]
			assert.Equal(t, cwd, child.Cwd)
			assert.NotContains(t, result.spawns[0], "--dir")
			assert.Equal(t, filepath.Join(result.taskDir, "opencode.json"), child.Env["OPENCODE_CONFIG"])
			assert.Equal(t, "1", child.Env["OPENCODE_DISABLE_PROJECT_CONFIG"])
			for _, key := range []string{"OPENCODE_CONFIG_CONTENT", "OPENCODE_CONFIG_DIR", "OPENCODE_PERMISSION", "OPENCODE_FLAGS"} {
				assert.NotContains(t, child.Env, key)
			}
			config := resultPayload(t, child.Env["OPENCODE_CONFIG"])
			assert.Equal(t, []any{nestedInstructions, rootInstructions, filepath.Join(result.taskDir, "analysis_protocol.md")}, config["instructions"])
			if projectConfig != "" {
				unchanged, err := os.ReadFile(configPath)
				require.NoError(t, err)
				assert.Equal(t, projectConfig, string(unchanged))
			}
		})
	}
}

func TestBuildOpenCodeConfigOmitsPendingWorkspaceRepositoryCheckout(t *testing.T) {
	taskDir := t.TempDir()
	writeWorkspaceContext(t, taskDir, t.TempDir(), []map[string]any{
		{"repository": "acme/app", "directory": "context/acme/app"},
		{"repository": "acme/web", "directory": "context/acme/web"},
	})

	config := jsBuildConfig(t, taskDir, map[string]string{"REPO": "acme/app"})
	assert.Nil(t, config["references"])
}

func TestRunPromptStopsWhenOpenCodeIgnoresTaskConfiguration(t *testing.T) {
	diagnostic := `timestamp=2026-12-11T13:22:59.941Z level=WARN run=73168da3 message="configuration normalization diagnostic" source=${CONFIG} path=$.permissions kind=invalid action="skipped malformed recognized value" http.span=55 role=server`
	for _, exitCode := range []int{0, 1} {
		spawn := successSpawn("Done.")
		spawn.ExitCode = exitCode
		spawn.LogLines = []string{diagnostic, diagnostic}
		result := runOpenRouterPrompt(t, promptHarness{spawns: []spawnScript{spawn}})
		assert.NotZero(t, result.exitCode)
		assert.Len(t, result.spawns, 1)
		assert.Empty(t, result.sleeps)
		assert.Equal(t, 1, strings.Count(result.output, "Ignored invalid OpenCode configuration at $.permissions: skipped malformed recognized value"), result.output)
	}
}

func TestRunPromptIgnoresConfigurationDiagnosticsFromOtherSources(t *testing.T) {
	spawn := successSpawn("Done.")
	spawn.LogLines = []string{
		`level=WARN message="configuration normalization diagnostic" source=/home/user/.config/opencode/opencode.json path=$ kind=invalid action="rejected malformed JSON or JSONC document"`,
		`level=DEBUG message="configuration normalization diagnostic" source=${CONFIG} path=$.mcp kind=normalized action="renamed legacy key"`,
		`level=WARN message="configuration normalization diagnostic" source=${CONFIG} path=$.experimental kind=removed action="dropped removed setting"`,
	}
	result := runOpenRouterPrompt(t, promptHarness{spawns: []spawnScript{spawn}})
	assert.Equal(t, 0, result.exitCode, result.output, result.stderr)
	assert.NotContains(t, result.output, "rejected malformed JSON")
	assert.NotContains(t, result.output, "renamed legacy key")
	assert.Contains(t, result.output, "Ignored removed OpenCode setting at $.experimental: dropped removed setting")
}

func TestBuildOpenCodeConfigListsRepositorySkills(t *testing.T) {
	repo := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(repo, ".git"), 0o755))
	cwd := filepath.Join(repo, "services", "api")
	for _, dir := range []string{
		filepath.Join(repo, ".agents", "skills"),
		filepath.Join(repo, ".opencode", "skills"),
		filepath.Join(cwd, ".agents", "skills"),
		filepath.Join(repo, ".claude", "skills"),
	} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(map[string]any{"taskDir": "/task", "cwd": cwd, "env": map[string]string{}})
	require.NoError(t, err)
	out, err := exec.Command("node", "-e", `const { buildOpenCodeConfig } = require(process.argv[1]); process.stdout.write(JSON.stringify(buildOpenCodeConfig(JSON.parse(process.argv[2]))));`, script, string(payload)).CombinedOutput()
	require.NoError(t, err, string(out))
	var config map[string]any
	require.NoError(t, json.Unmarshal(out, &config))
	assert.Equal(t, []any{
		filepath.Join(repo, ".opencode", "skills"),
		filepath.Join(repo, ".agents", "skills"),
		filepath.Join(cwd, ".agents", "skills"),
	}, config["skills"])
}

func TestBuildOpenCodeConfigAllowsEditsOutsidePlanning(t *testing.T) {
	config := jsBuildConfig(t, "/task", map[string]string{})
	assert.Equal(t, "allow", permissionEffect(t, config, "edit"))
	assert.Equal(t, "allow", permissionEffect(t, config, "question"))
	assert.Nil(t, config["mcp"])
}

func TestBuildOpenCodeConfigMergesWorkspaceMCP(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "workspace_mcp.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"servers":[{"name":"docs","url":"https://mcp.example.com/mcp","headers":{"Authorization":"Bearer tok"}}]}`), 0o644))
	config := jsBuildConfig(t, "/task", map[string]string{
		"SUPERPLANE_WORKSPACE_MCP_CONFIG": configPath,
	})
	docs, ok := mcpServers(t, config)["docs"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, map[string]any{
		"type":    "remote",
		"url":     "https://mcp.example.com/mcp",
		"headers": map[string]any{"Authorization": "Bearer tok"},
		"oauth":   false,
	}, docs)
}

func TestBuildOpenCodeConfigDeniesDisabledWorkspaceMCPTools(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "workspace_mcp.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"servers":[{"name":"docs","url":"https://mcp.example.com/mcp","disabledTools":["create_issue","get.page"]},{"name":"my tools","url":"https://tools.example.com/mcp","disabledTools":["run-job"]}]}`), 0o644))
	config := jsBuildConfig(t, "/task", map[string]string{
		"SUPERPLANE_WORKSPACE_MCP_CONFIG": configPath,
	})
	assert.Equal(t, "deny", permissionEffect(t, config, "docs_create_issue"))
	assert.Equal(t, "deny", permissionEffect(t, config, "docs_get_page"))
	assert.Equal(t, "deny", permissionEffect(t, config, "my_tools_run-job"))
	assert.Equal(t, "allow", permissionEffect(t, config, "docs_search"))
	docs, ok := mcpServers(t, config)["docs"].(map[string]any)
	require.True(t, ok)
	assert.Nil(t, docs["disabledTools"])
	assert.Nil(t, docs["enabled"])
}

func TestBuildOpenCodeConfigReadsWorkspaceMCPFromTaskDir(t *testing.T) {
	taskDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "workspace_mcp.json"), []byte(`{"servers":[{"name":"deepwiki","url":"https://mcp.deepwiki.com/mcp"}]}`), 0o644))
	config := jsBuildConfig(t, taskDir, map[string]string{
		"SUPERPLANE_TASK_DIR":             taskDir,
		"SUPERPLANE_WORKSPACE_MCP_CONFIG": "/task/workspace_mcp.json",
	})
	deepwiki, ok := mcpServers(t, config)["deepwiki"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "remote", deepwiki["type"])
	assert.Equal(t, "https://mcp.deepwiki.com/mcp", deepwiki["url"])
}

func TestBuildOpenCodeConfigAddsMergeConfidenceMCP(t *testing.T) {
	config := jsBuildConfig(t, "/task", map[string]string{})
	mcp, _ := config["mcp"].(map[string]any)
	_, hasSuperplane := mcp["superplane"]
	assert.False(t, hasSuperplane)
}

func TestBuildOpenCodeConfigStartsOnlyTheGlobalMCPWithARunnerToken(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"task run":         {"SUPERPLANE_ARTIFACT_TOKEN": "artifact-token"},
		"merge confidence": {},
		"planning": {
			"SUPERPLANE_PLANNING_SESSION_ID":   "session-1",
			"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
		},
	} {
		t.Run(name, func(t *testing.T) {
			env["SUPERPLANE_RUNNER_TOKEN"] = "runner-token"
			config := jsBuildConfig(t, "/task", env)

			assert.Equal(t, map[string]any{
				"servers": map[string]any{
					"superplane_global": map[string]any{
						"type":    "local",
						"command": []any{"node", "/task/superplane_mcp/server.js"},
					},
				},
			}, config["mcp"])
		})
	}
}

func TestBuildOpenCodeConfigAddsArtifactMCPOutsidePlanning(t *testing.T) {
	config := jsBuildConfig(t, "/task", map[string]string{
		"SUPERPLANE_ARTIFACT_TOKEN": "artifact-token",
	})
	mcp, _ := config["mcp"].(map[string]any)
	_, hasSuperplane := mcp["superplane"]
	assert.False(t, hasSuperplane)
}

func TestOrderProviderTagsFromCatalogFixtures(t *testing.T) {
	cases := []struct {
		name      string
		shuffle   string
		endpoints []map[string]any
		want      []string
	}{
		{
			name:    "surcharge regions keep full tags before the standard endpoint",
			shuffle: "identity",
			endpoints: []map[string]any{
				endpointTag("azure", "2", "10", 90, 10),
				endpointTag("azure/us", "2.2", "11", 99, 40),
				endpointTag("azure/eu", "2.2", "11", 98, 35),
			},
			want: []string{"azure/us", "azure/eu", "azure"},
		},
		{
			name:    "shuffle changes only surcharge order",
			shuffle: "reverse",
			endpoints: []map[string]any{
				endpointTag("azure", "2", "10", 90, 10),
				endpointTag("azure/us", "2.2", "11", 99, 40),
				endpointTag("azure/eu", "2.2", "11", 98, 35),
			},
			want: []string{"azure/eu", "azure/us", "azure"},
		},
		{
			name: "service-tier endpoints are omitted",
			endpoints: []map[string]any{
				{
					"tag":          "azure/us/priority",
					"service_tier": "priority",
					"pricing":      map[string]any{"prompt": "3", "completion": "15"},
					"status":       0,
				},
				endpointTag("azure/us", "2.2", "11", 99, 40),
				endpointTag("azure", "2", "10", 90, 10),
			},
			want: []string{"azure/us", "azure"},
		},
		{
			name: "equal prices stay in the standard group",
			endpoints: []map[string]any{
				endpointTag("azure", "2", "10", 80, 10),
				endpointTag("azure/us", "2", "10", 95, 12),
			},
			want: []string{"azure/us", "azure"},
		},
		{
			name: "unavailable and empty tags are omitted",
			endpoints: []map[string]any{
				endpointTag("azure/us", "2.2", "11", 99, 40),
				{
					"tag":     "azure/eu",
					"status":  1,
					"pricing": map[string]any{"prompt": "2.2", "completion": "11"},
				},
				{"tag": "", "pricing": map[string]any{"prompt": "2.2"}},
				endpointTag("azure", "2", "10", 90, 10),
			},
			want: []string{"azure/us", "azure"},
		},
		{
			name: "provider groups with better uptime go first",
			endpoints: []map[string]any{
				endpointTag("together", "1", "3", 50, 20),
				endpointTag("groq", "1", "3", 97, 80),
			},
			want: []string{"groq", "together"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, jsOrderProviderTags(t, tc.endpoints, tc.shuffle))
		})
	}
}

func TestBuildOpenCodeConfigWritesCatalogProviderOrder(t *testing.T) {
	config := jsBuildConfigWithOrder(t, []string{"openai/gpt-6.1-sol"}, []string{"azure/us", "azure/eu", "azure"})
	routing := openRouterRouting(t, config, "openai/gpt-6.1-sol")
	assert.Equal(t, []any{"azure/us", "azure/eu", "azure"}, routing["order"])
	assert.Equal(t, true, routing["allow_fallbacks"])
	assert.Nil(t, routing["sort"])
	assert.Nil(t, routing["only"])
	assert.Nil(t, routing["zdr"])
	assert.Nil(t, routing["data_collection"])
}

func TestBuildOpenCodeConfigAllowsFallbacksForSelectedModel(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(map[string]any{
		"taskDir": "/task",
		"env":     map[string]string{"OPENROUTER_API_KEY": "sk-or"},
		"models":  []string{"x-ai/grok-4.6"},
	})
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { buildOpenCodeConfig } = require(process.argv[1]); process.stdout.write(JSON.stringify(buildOpenCodeConfig(JSON.parse(process.argv[2]))));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var config map[string]any
	require.NoError(t, json.Unmarshal(out, &config))
	providers, _ := config["providers"].(map[string]any)
	openrouter, _ := providers["openrouter"].(map[string]any)
	models, _ := openrouter["models"].(map[string]any)
	require.Contains(t, models, "x-ai/grok-4.6")
	assert.Len(t, models, 1)
	grok, _ := models["x-ai/grok-4.6"].(map[string]any)
	settings, _ := grok["settings"].(map[string]any)
	routing, _ := settings["provider"].(map[string]any)
	assert.Equal(t, true, routing["allow_fallbacks"])
	assert.Equal(t, "throughput", routing["sort"])
	assert.Nil(t, routing["order"])
	assert.Nil(t, routing["zdr"])
	assert.Equal(t, map[string]any{"input": []any{"text", "image"}}, grok["capabilities"])
	assert.Nil(t, grok["options"])
	assert.Nil(t, grok["attachment"])
}

func TestEnsureOpenCodeModelCatalogDownloadsOnce(t *testing.T) {
	taskDir := t.TempDir()
	result := jsEnsureOpenCodeModelCatalog(t, taskDir, "x-ai/grok-4.6", modelCatalogScenario{Download: "model"})

	assert.Equal(t, "refreshed", result.Source)
	assert.Equal(t, []string{"https://models.opencode.ai/experimental/v2.0/api.json?type=chat"}, result.FetchURLs)
	assert.Equal(t, 0, result.Calls)
	raw, err := os.ReadFile(filepath.Join(taskDir, "xdg", "cache", "opencode", "models.json"))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"x-ai/grok-4.6"`)
	_, err = os.Stat(filepath.Join(taskDir, "xdg", "cache", "opencode", "models.json.partial"))
	assert.ErrorIs(t, err, os.ErrNotExist)

	result = jsEnsureOpenCodeModelCatalog(t, taskDir, "x-ai/grok-4.6", modelCatalogScenario{Download: "error"})
	assert.Equal(t, "cache", result.Source)
	assert.Empty(t, result.FetchURLs)
	assert.Equal(t, 0, result.Calls)
}

func TestEnsureOpenCodeModelCatalogUsesConfiguredMirror(t *testing.T) {
	result := jsEnsureOpenCodeModelCatalog(t, t.TempDir(), "x-ai/grok-4.6", modelCatalogScenario{
		Download: "model",
		Env:      map[string]string{"OPENCODE_MODELS_URL": "https://models.mirror.example/"},
	})

	assert.Equal(t, "refreshed", result.Source)
	assert.Equal(t, []string{"https://models.mirror.example/experimental/v2.0/api.json?type=chat"}, result.FetchURLs)
}

func TestEnsureOpenCodeModelCatalogSkipsCustomLLMs(t *testing.T) {
	result := jsEnsureOpenCodeModelCatalog(t, t.TempDir(), "kimi-k3", modelCatalogScenario{
		Download: "error",
		Env: map[string]string{
			"CUSTOM_LLM_API_KEY":  "token",
			"CUSTOM_LLM_BASE_URL": "https://models.example/v1",
			"CUSTOM_LLM_API_TYPE": "openai-compatible",
		},
	})

	assert.Equal(t, "config", result.Source)
	assert.Empty(t, result.FetchURLs)
	assert.Equal(t, 0, result.Calls)
}

func TestEnsureOpenCodeModelCatalogRejectsUnknownModelInFreshCatalog(t *testing.T) {
	result := jsEnsureOpenCodeModelCatalog(t, t.TempDir(), "x-ai/grok-4.6", modelCatalogScenario{Download: "other"})

	assert.Contains(t, result.Error, "could not refresh metadata for x-ai/grok-4.6")
	assert.Empty(t, result.Source)
	assert.Equal(t, 1, result.Calls)
}

func TestEnsureOpenCodeModelCatalogUsesBundledMetadataWhenDownloadFails(t *testing.T) {
	taskDir := t.TempDir()
	result := jsEnsureOpenCodeModelCatalog(t, taskDir, "x-ai/grok-4.6", modelCatalogScenario{Download: "error", ListModel: true})

	assert.Equal(t, "bundled", result.Source)
	assert.Equal(t, 1, result.Calls)
	assert.Equal(t, []string{"models", "--standalone"}, result.Args)
	assert.True(t, result.FetchDisabled)
	assert.NotEqual(t, taskDir, result.WorkingDirectory)
	assert.False(t, result.ConfigProvided)
	assert.False(t, result.ModelsPathProvided)
}

func TestEnsureOpenCodeModelCatalogContinuesWhenDownloadUnavailable(t *testing.T) {
	for _, download := range []string{"error", "status"} {
		t.Run(download, func(t *testing.T) {
			taskDir := t.TempDir()
			result := jsEnsureOpenCodeModelCatalog(t, taskDir, "x-ai/grok-4.6", modelCatalogScenario{Download: download})

			assert.Equal(t, "unavailable", result.Source)
			assert.Empty(t, result.Error)
			assert.Equal(t, 1, result.Calls)

			_, err := os.Stat(filepath.Join(taskDir, "xdg", "cache", "opencode", "models.json"))
			assert.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}

func TestRunPromptContinuesSilentlyWhenCatalogUnavailable(t *testing.T) {
	model := "openai/gpt-6.1-sol"
	result := runOpenRouterPrompt(t, promptHarness{
		model:         model,
		catalogSource: "unavailable",
		spawns:        []spawnScript{successSpawn("ok")},
	})

	require.Equal(t, 0, result.exitCode, result.output, result.stderr)
	warning := "Model catalog refresh unavailable. Continuing with OpenCode configuration"
	assert.NotContains(t, result.output, warning)
	assert.NotContains(t, result.stderr, warning)
	require.Len(t, result.spawns, 1)
	assert.Contains(t, result.spawns[0], "openrouter/"+model)
	assert.NotContains(t, result.childOptions[0].Env, "OPENCODE_MODELS_PATH")
	assert.Equal(t, "ok", resultPayload(t, result.resultFile)["result"])

	raw, err := os.ReadFile(filepath.Join(result.taskDir, "opencode.json"))
	require.NoError(t, err)
	var config map[string]any
	require.NoError(t, json.Unmarshal(raw, &config))
	providers, _ := config["providers"].(map[string]any)
	openrouter, _ := providers["openrouter"].(map[string]any)
	models, _ := openrouter["models"].(map[string]any)
	assert.Contains(t, models, model)
}

func TestRunPromptReadsDownloadedCatalogThroughModelsPath(t *testing.T) {
	for _, source := range []string{"cache", "refreshed"} {
		t.Run(source, func(t *testing.T) {
			result := runOpenRouterPrompt(t, promptHarness{
				catalogSource: source,
				spawns:        []spawnScript{successSpawn("ok")},
			})
			require.Equal(t, 0, result.exitCode, result.output, result.stderr)
			require.Len(t, result.childOptions, 1)
			assert.Equal(t, filepath.Join(result.taskDir, "xdg", "cache", "opencode", "models.json"), result.childOptions[0].Env["OPENCODE_MODELS_PATH"])
			assert.Equal(t, "1", result.childOptions[0].Env["OPENCODE_DISABLE_MODELS_FETCH"])
		})
	}
}

func TestRunPromptOrdersCatalogProviderEndpoints(t *testing.T) {
	model := "openai/gpt-6.1-sol"
	result := runOpenRouterPrompt(t, promptHarness{
		model: model,
		endpoints: []map[string]any{
			endpointTag("azure", "2", "10", 90, 10),
			endpointTag("azure/us", "2.2", "11", 99, 40),
			endpointTag("azure/eu", "2.2", "11", 98, 35),
		},
		spawns: []spawnScript{successSpawn("ok")},
	})

	require.Equal(t, 0, result.exitCode, result.output, result.stderr)
	routing := openRouterRoutingFromFile(t, filepath.Join(result.taskDir, "opencode.json"), model)
	order := requireStringSlice(t, routing["order"])
	assert.ElementsMatch(t, []string{"azure/us", "azure/eu", "azure"}, order)
	assert.Equal(t, "azure", order[len(order)-1])
	assert.Equal(t, true, routing["allow_fallbacks"])
	assert.Nil(t, routing["sort"])
	assert.Nil(t, routing["only"])
	assert.Nil(t, routing["zdr"])
	assert.Nil(t, routing["data_collection"])
	assert.Contains(t, result.output, "OpenRouter provider order:")
	assert.Contains(t, result.output, "azure/us")
	assert.Contains(t, result.output, "azure/eu")
	assert.Contains(t, result.output, "azure")
}

func TestRunPromptKeepsFallbacksWhenEndpointLookupFails(t *testing.T) {
	model := "openai/gpt-6.1-sol"
	result := runOpenRouterPrompt(t, promptHarness{
		model:       model,
		lookupError: "lookup failed",
		spawns:      []spawnScript{successSpawn("ok")},
	})

	require.Equal(t, 0, result.exitCode, result.output, result.stderr)
	routing := openRouterRoutingFromFile(t, filepath.Join(result.taskDir, "opencode.json"), model)
	assert.Equal(t, true, routing["allow_fallbacks"])
	assert.Equal(t, "throughput", routing["sort"])
	assert.Nil(t, routing["order"])
	assert.NotContains(t, result.output, "OpenRouter provider order:")
}

func TestListModelEndpointsUsesConfiguredBaseAndFailsClosed(t *testing.T) {
	t.Run("sends the encoded model path and bearer token", func(t *testing.T) {
		got := jsListModelEndpoints(t, map[string]any{
			"model": "openrouter/openai/gpt-6.1-sol",
			"env": map[string]string{
				"OPENROUTER_API_KEY":  "sk-or",
				"OPENROUTER_BASE_URL": "https://proxy.example/openrouter/",
			},
			"body": map[string]any{
				"data": map[string]any{
					"endpoints": []map[string]any{endpointTag("azure/us", "2.2", "11", 99, 40)},
				},
			},
		})
		require.Len(t, got.Calls, 1)
		assert.Equal(t, "https://proxy.example/openrouter/models/openai/gpt-6.1-sol/endpoints", got.Calls[0].URL)
		assert.Equal(t, "Bearer sk-or", got.Calls[0].Authorization)
		assert.True(t, got.Calls[0].HasSignal)
		require.Len(t, got.Endpoints, 1)
		assert.Equal(t, "azure/us", got.Endpoints[0]["tag"])
	})
	t.Run("skips the lookup without a key", func(t *testing.T) {
		got := jsListModelEndpoints(t, map[string]any{
			"model": "openai/gpt-6.1-sol",
			"env":   map[string]string{},
			"body":  map[string]any{"data": map[string]any{"endpoints": []any{map[string]any{"tag": "azure"}}}},
		})
		assert.Empty(t, got.Calls)
		assert.Empty(t, got.Endpoints)
	})
	t.Run("returns no endpoints when the lookup fails", func(t *testing.T) {
		got := jsListModelEndpoints(t, map[string]any{
			"model": "openai/gpt-6.1-sol",
			"env":   map[string]string{"OPENROUTER_API_KEY": "sk-or"},
			"error": "network down",
		})
		assert.Empty(t, got.Endpoints)
	})
	t.Run("returns no endpoints when the response is not ok", func(t *testing.T) {
		got := jsListModelEndpoints(t, map[string]any{
			"model": "openai/gpt-6.1-sol",
			"env":   map[string]string{"OPENROUTER_API_KEY": "sk-or"},
			"ok":    false,
			"body":  map[string]any{"data": map[string]any{"endpoints": []any{map[string]any{"tag": "azure"}}}},
		})
		assert.Empty(t, got.Endpoints)
	})
}

func TestFormatOpenCodeJsonLinesEmitsWorkingLineOnStepStart(t *testing.T) {
	output := runOpenCodeFormatter(t, []string{
		`{"type":"step_start","sessionID":"ses_1","part":{"type":"step-start"}}`,
	})
	assert.Contains(t, output, "OpenCode started")
}

func TestFormatOpenCodeJsonLinesEmitsToolRecords(t *testing.T) {
	output := runOpenCodeFormatter(t, []string{
		`{"type":"step_start","sessionID":"ses_1","part":{"type":"step-start"}}`,
		`{"type":"text","sessionID":"ses_1","part":{"type":"text","text":"I will check git status."}}`,
		`{"type":"tool_use","sessionID":"ses_1","part":{"id":"t1","callID":"call_1","tool":"bash","state":{"status":"completed","input":{"command":"git status"},"output":"On branch main"}}}`,
		`{"type":"step_finish","sessionID":"ses_1","part":{"type":"step-finish","reason":"stop","cost":0.002,"tokens":{"input":100,"output":20,"reasoning":0,"cache":{"read":0,"write":0}}}}`,
	})
	assert.Contains(t, output, "I will check git status.")
	assert.Contains(t, output, "On branch main")
	records := liveLogRecords(t, output)
	require.GreaterOrEqual(t, len(records), 2)
	assert.Equal(t, "tool_start", records[0]["type"])
	assert.Equal(t, "bash", records[0]["kind"])
	assert.Equal(t, "git status", records[0]["text"])
	assert.Equal(t, float64(1), records[0]["turn"])
	end := records[len(records)-1]
	assert.Equal(t, "tool_end", end["type"])
	assert.Equal(t, "passed", end["status"])
	assert.Contains(t, output, `"type":"turn"`)
}

func TestFormatOpenCodeJsonLinesRedactsSecretsAndSummarizesImages(t *testing.T) {
	token := "z7!"
	t.Setenv("FIGMA_ACCESS", token)
	t.Setenv("SUPERPLANE_SECRET_ENV_NAMES", `["FIGMA_ACCESS"]`)
	image := strings.Repeat("c", 2048)
	imageResult := fmt.Sprintf(`{"content":[{"type":"image","data":%q,"mimeType":"image/png"}]}`, image)
	output := runOpenCodeFormatter(t, []string{
		fmt.Sprintf(`{"type":"reasoning","sessionID":"ses_1","part":{"id":"reasoning-1","type":"reasoning","text":%q}}`, token),
		fmt.Sprintf(`{"type":"text","sessionID":"ses_1","part":{"type":"text","text":%q}}`, token),
		fmt.Sprintf(`{"type":"tool_use","sessionID":"ses_1","part":{"callID":"call-1","tool":"bash","state":{"status":"completed","input":{"command":%q},"output":%q}}}`, "git clone https://x-access-token:"+token+"@github.com/acme/app.git", imageResult),
	})

	assert.NotContains(t, output, token)
	assert.NotContains(t, output, image)
	assert.NotContains(t, output, "x-access-token:")
	assert.Contains(t, output, "[REDACTED]")
	assert.Contains(t, output, "image content omitted from logs")
}

func TestRunPromptRedactsSecretsFromStderrAndResult(t *testing.T) {
	token := "z7!"
	result := runOpenRouterPrompt(t, promptHarness{
		env: map[string]string{"FIGMA_ACCESS": token, "SUPERPLANE_SECRET_ENV_NAMES": `["FIGMA_ACCESS"]`},
		spawns: []spawnScript{{
			ExitCode: 0,
			Stderr:   "credential " + token,
			Stdout: []string{
				fmt.Sprintf(`{"type":"text","sessionID":"ses_1","part":{"type":"text","text":%q}}`, token),
				`{"type":"step_finish","sessionID":"ses_1","part":{"type":"step-finish","tokens":{"input":1,"output":1}}}`,
			},
		}},
	})

	assert.NotContains(t, result.output, token)
	assert.NotContains(t, result.stderr, token)
	assert.Contains(t, result.stderr, "credential [REDACTED]")
	assert.NotContains(t, fmt.Sprint(resultPayload(t, result.resultFile)), token)
}

func TestFormatOpenCodeJsonLinesEmitsReasoningAndToolActivity(t *testing.T) {
	output := runOpenCodeFormatterWithActivity(t, []string{
		`{"type":"reasoning","sessionID":"ses_1","part":{"id":"reasoning-1","type":"reasoning","text":"Inspect the repository.","time":{"start":1000,"end":13500}}}`,
		`{"type":"tool_use","sessionID":"ses_1","part":{"callID":"call-1","tool":"bash","state":{"status":"running","input":{"command":"printf first\nprintf second"},"output":"fir"}}}`,
		`{"type":"tool_use","sessionID":"ses_1","part":{"callID":"call-1","tool":"bash","state":{"status":"completed","input":{"command":"printf first\nprintf second"},"output":"first"}}}`,
	})

	records := activityRecords(t, output)
	require.NotEmpty(t, records)
	assert.Equal(t, "activity_start", records[0]["type"])
	assert.Equal(t, "reasoning", records[1]["channel"])
	reasoningEnd := findActivityRecord(t, records, "content_end")
	assert.Equal(t, float64(12500), reasoningEnd["duration_ms"])
	toolStart := findActivityRecord(t, records, "activity_tool_start")
	assert.Equal(t, "activity_tool_start", toolStart["type"])
	assert.Less(t, activityRecordIndex(records, "content_end"), activityRecordIndex(records, "activity_tool_start"))
	assert.Equal(t, "printf first\nprintf second", toolStart["input"])
	var outputText string
	for _, record := range records {
		if record["type"] == "line" && record["channel"] == "tool_output" {
			outputText += record["text"].(string)
		}
	}
	assert.Equal(t, "first", outputText)
	assert.Equal(t, "passed", findActivityRecord(t, records, "activity_tool_end")["status"])
}

func TestFormatOpenCodeJsonLinesCompletesAssistantContentBeforeNextTool(t *testing.T) {
	output := runOpenCodeFormatterWithActivity(t, []string{
		`{"type":"text","sessionID":"ses_1","part":{"id":"text-1","type":"text","text":"I will inspect the repository.","time":{"start":1000,"end":1500}}}`,
		`{"type":"tool_use","sessionID":"ses_1","part":{"callID":"call-1","tool":"bash","state":{"status":"running","input":{"command":"find . -type f"}}}}`,
	})

	records := activityRecords(t, output)
	assert.Less(t, activityRecordIndex(records, "content_end"), activityRecordIndex(records, "activity_tool_start"))
}

func TestFormatOpenCodeJsonLinesNormalizesCamelCaseFileInputs(t *testing.T) {
	output := runOpenCodeFormatterWithActivity(t, []string{
		`{"type":"tool_use","sessionID":"ses_1","part":{"callID":"read-1","tool":"read","state":{"status":"completed","input":{"filePath":"/repo/README.md"},"output":"contents"}}}`,
		`{"type":"tool_use","sessionID":"ses_1","part":{"callID":"edit-1","tool":"edit","state":{"status":"completed","input":{"filePath":"/repo/src/main.ts","oldString":"old","newString":"new"},"output":"done"}}}`,
		`{"type":"tool_use","sessionID":"ses_1","part":{"callID":"mcp-1","tool":"superplane_propose_spec","state":{"status":"completed","input":{"body":"Plan"},"output":"saved"}}}`,
	})

	records := activityRecords(t, output)
	var starts []map[string]any
	for _, record := range records {
		if record["type"] == "activity_tool_start" {
			starts = append(starts, record)
		}
	}
	require.Len(t, starts, 3)
	assert.Equal(t, "/repo/README.md", starts[0]["input"])
	assert.Equal(t, "/repo/src/main.ts", starts[1]["input"])
	assert.Equal(t, "mcp", starts[2]["kind"])
	assert.Equal(t, "superplane_propose_spec", starts[2]["name"])
}

func TestFormatOpenCodeJsonLinesEmitsUsageForEachFinishedStep(t *testing.T) {
	output := runOpenCodeFormatter(t, []string{
		`{"type":"step_start","sessionID":"ses_1","part":{"type":"step-start"}}`,
		`{"type":"text","sessionID":"ses_1","part":{"type":"text","text":"First reply"}}`,
		`{"type":"step_finish","sessionID":"ses_1","part":{"type":"step-finish","cost":0.12,"tokens":{"input":100,"output":20,"reasoning":3,"cache":{"read":40,"write":5}}}}`,
		`{"type":"step_start","sessionID":"ses_1","part":{"type":"step-start"}}`,
		`{"type":"text","sessionID":"ses_1","part":{"type":"text","text":"Second reply"}}`,
		`{"type":"step-finish","sessionID":"ses_1","part":{"type":"step-finish","cost":0.08,"tokens":{"input":80,"output":10,"reasoning":2,"cache":{"read":30,"write":4}}}}`,
	})

	turns := latestTurnRecords(t, output)
	require.Len(t, turns, 2)
	assertTurnRecordUsage(t, turns[1], 100, 20, 40, 5, 3)
	assertTurnRecordUsage(t, turns[2], 80, 10, 30, 4, 2)
	assert.InDelta(t, 0.12, turns[1]["usage"].(map[string]any)["total_cost_usd"], 1e-9)
	assert.InDelta(t, 0.08, turns[2]["usage"].(map[string]any)["total_cost_usd"], 1e-9)
}

func TestFormatOpenCodeJsonLinesMarksFailedTools(t *testing.T) {
	output := runOpenCodeFormatter(t, []string{
		`{"type":"tool_use","sessionID":"ses_1","part":{"callID":"call_read","tool":"read","state":{"status":"error","input":{"path":"missing.txt"},"error":"ENOENT"}}}`,
	})
	records := liveLogRecords(t, output)
	require.GreaterOrEqual(t, len(records), 2)
	assert.Equal(t, "read", records[0]["kind"])
	assert.Equal(t, "failed", records[len(records)-1]["status"])
	assert.Contains(t, output, "ENOENT")
}

func TestFormatOpenCodeJsonLinesTreatsNonRateLimitErrorAsFailed(t *testing.T) {
	failed := formatOpenCodeJSONLinesFailed(t, []string{
		`{"type":"error","error":{"name":"APIError","data":{"message":"Invalid API key"}}}`,
	})
	assert.True(t, failed)
}

func TestFormatOpenCodeJsonLinesDoesNotFailRateLimitError(t *testing.T) {
	failed := formatOpenCodeJSONLinesFailed(t, []string{
		`{"type":"error","error":{"data":{"message":"Rate limit exceeded: new-account-rpm/x-ai/grok-4.6-20260810. Please retry shortly."}}}`,
	})
	assert.False(t, failed)
}

func TestFormatTurnResultWritesClaudeStyleDoneLine(t *testing.T) {
	output := runTurnResult(t, map[string]any{
		"is_error":       false,
		"num_turns":      1,
		"duration_ms":    1600,
		"total_cost_usd": 0.0022,
	})
	assert.Equal(t, "✓ done · 1 turns · $0.0022 · 1.6s\n", output)
}

func TestRunPromptRetriesSelectedModelAfterRateLimit(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6-20260810. Please retry shortly."),
			successSpawn("working"),
		},
	})
	assert.Equal(t, 0, result.exitCode)
	require.Len(t, result.spawns, 2)
	assert.Contains(t, result.spawns[0], "openrouter/x-ai/grok-4.6")
	assert.Contains(t, result.spawns[1], "openrouter/x-ai/grok-4.6")
	assert.NotContains(t, result.spawns[1], "anthropic/")
	assert.Equal(t, []float64{30000}, result.sleeps)
	requireStdoutLine(t, result.output, "Starting OpenCode · openrouter/x-ai/grok-4.6")
	requireStdoutLine(t, result.output, "Calling OpenCode · openrouter/x-ai/grok-4.6 (attempt 1 of 4)")
	requireStdoutLine(t, result.output, "Rate limit on x-ai/grok-4.6. Waiting 30 seconds, then retrying (attempt 2 of 4).")
	requireStdoutLine(t, result.output, "Calling OpenCode · openrouter/x-ai/grok-4.6 (attempt 2 of 4)")
	requireNoTypedLiveLogLine(t, result.output, "Starting OpenCode")
	requireNoTypedLiveLogLine(t, result.output, "Calling OpenCode")
	requireNoTypedLiveLogLine(t, result.output, "Waiting 30 seconds")
	assert.NotContains(t, result.spawns[1], "--session")
	assert.Regexp(t, `✓ done · \d+ turns`, result.output)
	payload := resultPayload(t, result.resultFile)
	assert.Equal(t, "working", payload["result"])
	assert.Equal(t, []map[string]string{
		{"model": "x-ai/grok-4.6", "outcome": "attempt_2"},
	}, modelCallOutcomePairs(t, payload["modelCallOutcomes"]))
}

func TestRunPromptScoresLaterRoundtripsAsFirstAttemptAfterRetry(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6-20260810. Please retry shortly."),
			{
				ExitCode: 0,
				Stdout: []string{
					`{"type":"text","sessionID":"ses_ok","part":{"type":"text","text":"one"}}`,
					`{"type":"step_finish","sessionID":"ses_ok","part":{"type":"step-finish","tokens":{"input":1,"output":1}}}`,
					`{"type":"text","sessionID":"ses_ok","part":{"type":"text","text":"two"}}`,
					`{"type":"step_finish","sessionID":"ses_ok","part":{"type":"step-finish","tokens":{"input":1,"output":1}}}`,
				},
			},
		},
	})
	assert.Equal(t, 0, result.exitCode)
	payload := resultPayload(t, result.resultFile)
	assert.Equal(t, []map[string]string{
		{"model": "x-ai/grok-4.6", "outcome": "attempt_2"},
		{"model": "x-ai/grok-4.6", "outcome": "attempt_1"},
	}, modelCallOutcomePairs(t, payload["modelCallOutcomes"]))
}

func TestRunPromptRecordsErrorAfterFourRateLimitAttempts(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."),
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."),
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."),
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."),
		},
	})
	assert.Equal(t, 1, result.exitCode)
	payload := resultPayload(t, result.resultFile)
	assert.Equal(t, []map[string]string{
		{"model": "x-ai/grok-4.6", "outcome": "error"},
	}, modelCallOutcomePairs(t, payload["modelCallOutcomes"]))
}

func TestRunPromptOmitsModelCallOutcomesForHardAuthenticationErrors(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			{
				ExitCode: 1,
				Stderr:   "Invalid API key",
				Stdout:   []string{`{"type":"error","error":{"data":{"message":"Invalid API key"}}}`},
			},
		},
	})
	assert.Equal(t, 1, result.exitCode)
	payload := resultPayload(t, result.resultFile)
	assert.NotContains(t, payload, "modelCallOutcomes")
}

func TestRunPromptRetriesSelectedModelAfterTemporaryProviderError(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			{
				ExitCode: 1,
				Stderr:   "HTTP 503 Service Unavailable",
				Stdout: []string{
					`{"type":"error","sessionID":"ses_fail","error":{"name":"APIError","message":"Provider returned error","data":{"statusCode":503}}}`,
				},
			},
			successSpawn("recovered"),
		},
	})
	assert.Equal(t, 0, result.exitCode)
	require.Len(t, result.spawns, 2)
	assert.Contains(t, result.spawns[0], "openrouter/x-ai/grok-4.6")
	assert.Contains(t, result.spawns[1], "openrouter/x-ai/grok-4.6")
	assert.Contains(t, result.spawns[1], "--session")
	assert.Contains(t, result.spawns[1], "ses_fail")
	assert.Equal(t, []float64{30000}, result.sleeps)
	requireStdoutLine(t, result.output, "Temporary error on x-ai/grok-4.6. Waiting 30 seconds, then retrying (attempt 2 of 4).")
	requireStdoutLine(t, result.output, "Calling OpenCode · openrouter/x-ai/grok-4.6 (attempt 2 of 4)")
}

func TestRunPromptContinuesSessionWhenRetryableFailureMadeProgress(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			{
				ExitCode: 1,
				Stderr:   "Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly.",
				Stdout: []string{
					`{"type":"step_start","sessionID":"ses_work","part":{"type":"step-start"}}`,
					`{"type":"tool_use","sessionID":"ses_work","part":{"callID":"call_1","tool":"bash","state":{"status":"completed","input":{"command":"git status"},"output":"On branch main"}}}`,
					`{"type":"error","sessionID":"ses_work","error":{"data":{"message":"Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."}}}`,
				},
			},
			successSpawn("ok"),
		},
	})
	assert.Equal(t, 0, result.exitCode)
	require.Len(t, result.spawns, 2)
	assert.NotContains(t, result.spawns[0], "--session")
	assert.Contains(t, result.spawns[1], "--session")
	assert.Contains(t, result.spawns[1], "ses_work")
}

func TestRunPromptRetriesNestedRateLimitOnSelectedModel(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			{
				ExitCode: 1,
				Stdout: []string{
					`{"type":"error","error":{"name":"APIError","message":"Provider returned error","data":{"statusCode":429,"responseBody":"{\"error\":{\"code\":429,\"message\":\"Rate limit exceeded\"}}"}}}`,
				},
			},
			successSpawn("ok"),
		},
	})
	assert.Equal(t, 0, result.exitCode)
	require.Len(t, result.spawns, 2)
	assert.Contains(t, result.spawns[1], "openrouter/x-ai/grok-4.6")
	assert.Equal(t, []float64{30000}, result.sleeps)
	requireStdoutLine(t, result.output, "Rate limit on x-ai/grok-4.6. Waiting 30 seconds, then retrying (attempt 2 of 4).")
}

func TestRunPromptUsesProgressiveWaitWithoutRetryAfter(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."),
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."),
			{
				ExitCode: 1,
				Stderr:   "HTTP 503 Service Unavailable",
				Stdout: []string{
					`{"type":"error","error":{"name":"APIError","message":"Provider returned error","data":{"statusCode":503}}}`,
				},
			},
			successSpawn("ok"),
		},
	})
	assert.Equal(t, 0, result.exitCode)
	require.Len(t, result.spawns, 4)
	assert.Equal(t, []float64{30000, 45000, 60000}, result.sleeps)
	requireStdoutLine(t, result.output, "Waiting 30 seconds, then retrying (attempt 2 of 4).")
	requireStdoutLine(t, result.output, "Waiting 45 seconds, then retrying (attempt 3 of 4).")
	requireStdoutLine(t, result.output, "Waiting 60 seconds, then retrying (attempt 4 of 4).")
	requireStdoutLine(t, result.output, "Calling OpenCode · openrouter/x-ai/grok-4.6 (attempt 1 of 4)")
	requireStdoutLine(t, result.output, "Calling OpenCode · openrouter/x-ai/grok-4.6 (attempt 4 of 4)")
	requireNoTypedLiveLogLine(t, result.output, "Waiting 45 seconds")
}

func TestRunPromptHonorsRetryAfterOverProgressiveWait(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly. Retry-After: 90"),
			successSpawn("ok"),
		},
	})
	assert.Equal(t, 0, result.exitCode)
	require.Len(t, result.spawns, 2)
	assert.Equal(t, []float64{90000}, result.sleeps)
	requireStdoutLine(t, result.output, "Rate limit on x-ai/grok-4.6. Waiting 90 seconds, then retrying (attempt 2 of 4).")
	assert.NotContains(t, result.output, "Waiting 30 seconds")
}

func TestRunPromptStopsAfterFourRateLimitAttempts(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."),
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."),
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."),
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."),
		},
	})
	assert.Equal(t, 1, result.exitCode)
	require.Len(t, result.spawns, 4)
	assert.Equal(t, []float64{30000, 45000, 60000}, result.sleeps)
	requireStdoutLine(t, result.output, "Calling OpenCode · openrouter/x-ai/grok-4.6 (attempt 4 of 4)")
	requireStdoutLine(t, result.output, "Rate limit on x-ai/grok-4.6. Stopped after 4 attempts.")
	requireNoTypedLiveLogLine(t, result.output, "Stopped after 4 attempts")
	assert.NotContains(t, result.output, "attempt 5")
	assert.Regexp(t, `✗ failed`, result.output)
}

func TestRunPromptResetsRetryAfterTwoSuccessfulRoundtrips(t *testing.T) {
	message := "Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			rateLimitSpawnWithSuccessfulRoundtrip(message),
			rateLimitSpawnWithSuccessfulRoundtrip(message),
			successSpawn("ok"),
		},
	})
	assert.Equal(t, 0, result.exitCode)
	require.Len(t, result.spawns, 3)
	assert.Equal(t, []float64{30000, 30000}, result.sleeps)
	requireStdoutLine(t, result.output, "Calling OpenCode · openrouter/x-ai/grok-4.6 (attempt 1 of 4)")
	requireStdoutLine(t, result.output, "Calling OpenCode · openrouter/x-ai/grok-4.6 (attempt 2 of 4)")
	requireStdoutLine(t, result.output, "Successful model calls reset the retry count to 1.")
	requireStdoutLine(t, result.output, "Waiting 30 seconds, then retrying (attempt 1 of 4).")
	requireNoTypedLiveLogLine(t, result.output, "Waiting 45 seconds")
	assert.NotContains(t, result.output, "attempt 3")
}

func TestRunPromptDoesNotResetRetryOnFailedRoundtrip(t *testing.T) {
	message := "Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."
	failedRoundtrip := spawnScript{
		ExitCode: 1,
		Stderr:   message,
		Stdout: []string{
			`{"type":"step_start","sessionID":"ses_fail","part":{"type":"step-start"}}`,
			`{"type":"step_finish","sessionID":"ses_fail","part":{"type":"step-finish","reason":"error","tokens":{"input":1,"output":1}}}`,
			fmt.Sprintf(`{"type":"error","error":{"data":{"message":%q}}}`, message),
		},
	}
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			failedRoundtrip,
			failedRoundtrip,
			failedRoundtrip,
			failedRoundtrip,
		},
	})
	assert.Equal(t, 1, result.exitCode)
	require.Len(t, result.spawns, 4)
	assert.Equal(t, []float64{30000, 45000, 60000}, result.sleeps)
	requireStdoutLine(t, result.output, "Calling OpenCode · openrouter/x-ai/grok-4.6 (attempt 4 of 4)")
	requireStdoutLine(t, result.output, "Rate limit on x-ai/grok-4.6. Stopped after 4 attempts.")
	assert.NotContains(t, result.output, "Successful model calls reset the retry count to 1.")
	assert.NotContains(t, result.output, "attempt 5")
}

func TestRunPromptSucceedsWhenOpenCodeExitsNonZeroAfterReply(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "google/gemma-4-31b-it",
		env: map[string]string{
			"SUPERPLANE_PLANNING_SESSION_ID":   "plan-1",
			"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
		},
		spawns: []spawnScript{{
			ExitCode: 1,
			Stdout: []string{
				`{"type":"step_start","sessionID":"ses_hello","part":{"type":"step-start"}}`,
				`{"type":"text","sessionID":"ses_hello","part":{"type":"text","text":"Hello! How can I help you today?"}}`,
				`{"type":"step_finish","sessionID":"ses_hello","part":{"type":"step-finish","tokens":{"input":10,"output":8}}}`,
			},
		}},
	})
	assert.Equal(t, 0, result.exitCode)
	require.Len(t, result.spawns, 1)
	payload := resultPayload(t, result.resultFile)
	assert.Equal(t, "Hello! How can I help you today?", payload["result"])
	assert.Regexp(t, `✓ done`, result.output)
}

func TestRunPromptKeepsBilledUsageWhenRetrySucceedsWithoutStepFinish(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			{
				ExitCode: 1,
				Stderr:   "Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly.",
				Stdout: []string{
					`{"type":"step_start","sessionID":"ses_bill","part":{"type":"step-start"}}`,
					`{"type":"text","sessionID":"ses_bill","part":{"type":"text","text":"partial"}}`,
					`{"type":"step_finish","sessionID":"ses_bill","part":{"type":"step-finish","cost":0.012,"tokens":{"input":10,"output":8}}}`,
					`{"type":"error","error":{"data":{"message":"Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."}}}`,
				},
			},
			{
				ExitCode: 0,
				Stdout: []string{
					`{"type":"text","sessionID":"ses_ok","part":{"type":"text","text":"done"}}`,
				},
			},
		},
	})
	assert.Equal(t, 0, result.exitCode)
	assertResultUsage(t, resultPayload(t, result.resultFile), 10, 8, 0.012)
}

func TestRunPromptAddsUsageAcrossBilledRetries(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			{
				ExitCode: 1,
				Stderr:   "Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly.",
				Stdout: []string{
					`{"type":"step_finish","sessionID":"ses_1","part":{"type":"step-finish","cost":0.01,"tokens":{"input":10,"output":8}}}`,
					`{"type":"error","error":{"data":{"message":"Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."}}}`,
				},
			},
			{
				ExitCode: 0,
				Stdout: []string{
					`{"type":"text","sessionID":"ses_2","part":{"type":"text","text":"done"}}`,
					`{"type":"step_finish","sessionID":"ses_2","part":{"type":"step-finish","cost":0.005,"tokens":{"input":5,"output":3}}}`,
				},
			},
		},
	})
	assert.Equal(t, 0, result.exitCode)
	payload := resultPayload(t, result.resultFile)
	assertResultUsage(t, payload, 15, 11, 0.015)
	assertTurnUsageSum(t, payload, 15, 11)
}

func TestRunPromptUsesSessionStoreWhenJsonlMissesStepFinish(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		sessionUsage: []map[string]any{
			{
				"input_tokens":   100,
				"output_tokens":  20,
				"total_cost_usd": 0.1,
			},
			{
				"input_tokens":   140,
				"output_tokens":  32,
				"total_cost_usd": 0.12,
			},
		},
		spawns: []spawnScript{{
			ExitCode: 0,
			Stdout: []string{
				`{"type":"text","sessionID":"ses_ok","part":{"type":"text","text":"done"}}`,
			},
		}},
	})
	assert.Equal(t, 0, result.exitCode)
	payload := resultPayload(t, result.resultFile)
	assertResultUsage(t, payload, 40, 12, 0.02)
	assertTurnUsageSum(t, payload, 40, 12)
}

func TestRunPromptReadsSessionMessagesWhenJsonlMissesStepFinish(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{{
			ExitCode: 0,
			Stdout: []string{
				`{"type":"text","sessionID":"ses_ok","part":{"type":"text","text":"done"}}`,
			},
			SessionMessages: []string{
				`{"type":"assistant","cost":0.02,"tokens":{"input":40,"output":12,"reasoning":0,"cache":{"read":0,"write":0}}}`,
				`{"type":"assistant","cost":0.01,"tokens":{"input":20,"output":6,"reasoning":0,"cache":{"read":0,"write":0}}}`,
			},
		}},
	})
	assert.Equal(t, 0, result.exitCode)
	payload := resultPayload(t, result.resultFile)
	assertResultUsage(t, payload, 60, 18, 0.03)
	turns := resultTurnRecords(t, payload)
	require.Len(t, turns, 2)
	assertTurnRecordUsage(t, turns[0], 40, 12, 0, 0, 0)
	assertTurnRecordUsage(t, turns[1], 20, 6, 0, 0, 0)
	assertTurnUsageSum(t, payload, 60, 18)
	liveTurns := latestTurnRecords(t, result.output)
	assertTurnRecordUsage(t, liveTurns[1], 40, 12, 0, 0, 0)
	assertTurnRecordUsage(t, liveTurns[2], 20, 6, 0, 0, 0)
}

func TestRunPromptDoesNotCopyRetryUsageOntoFailedAttemptTurn(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{
			{
				ExitCode: 1,
				Stderr:   "Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly.",
				Stdout: []string{
					`{"type":"step_start","sessionID":"ses_fail","part":{"type":"step-start"}}`,
					`{"type":"error","error":{"data":{"message":"Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."}}}`,
				},
			},
			{
				ExitCode: 0,
				Stdout: []string{
					`{"type":"step_start","sessionID":"ses_ok","part":{"type":"step-start"}}`,
					`{"type":"text","sessionID":"ses_ok","part":{"type":"text","text":"done"}}`,
					`{"type":"step_finish","sessionID":"ses_ok","part":{"type":"step-finish","tokens":{"input":40,"output":12}}}`,
				},
				SessionMessages: []string{
					`{"type":"assistant","cost":0.02,"tokens":{"input":40,"output":12}}`,
				},
			},
		},
	})
	assert.Equal(t, 0, result.exitCode)
	payload := resultPayload(t, result.resultFile)
	assertResultUsage(t, payload, 40, 12, 0.02)
	turns := resultTurnRecords(t, payload)
	require.Len(t, turns, 2)
	assertTurnRecordUsage(t, turns[0], 0, 0, 0, 0, 0)
	assertTurnRecordUsage(t, turns[1], 40, 12, 0, 0, 0)
	assertTurnUsageSum(t, payload, 40, 12)
}

func TestReadSessionUsageSumsAssistantSessionMessages(t *testing.T) {
	dir := t.TempDir()
	dbDir := filepath.Join(dir, "xdg", "data", "opencode")
	require.NoError(t, os.MkdirAll(dbDir, 0o755))
	dbPath := filepath.Join(dbDir, "opencode.db")
	cmd := exec.Command("node", "-e", `
let DatabaseSync;
try {
  ({ DatabaseSync } = require("node:sqlite"));
} catch {
  process.exit(2);
}
const db = new DatabaseSync(process.env.SESSION_DB);
db.exec("CREATE TABLE session_message (id text PRIMARY KEY, session_id text NOT NULL, type text NOT NULL, seq integer NOT NULL, time_created integer NOT NULL, time_updated integer NOT NULL, data text NOT NULL)");
const insert = db.prepare("INSERT INTO session_message VALUES (?, 'ses_1', ?, ?, ?, ?, ?)");
insert.run("msg_user", "user", 1, 1, 1, JSON.stringify({ type: "user", text: "hi" }));
insert.run("msg_1", "assistant", 2, 2, 2, JSON.stringify({
  type: "assistant",
  cost: 0.01,
  tokens: { input: 10, output: 8, reasoning: 1, cache: { read: 4, write: 2 } },
}));
insert.run("msg_2", "assistant", 3, 3, 3, JSON.stringify({
  type: "assistant",
  cost: 0.005,
  tokens: { input: 5, output: 3, reasoning: 0, cache: { read: 1, write: 0 } },
}));
insert.run("msg_empty", "assistant", 4, 4, 4, JSON.stringify({ type: "assistant", tokens: { input: 0, output: 0 } }));
insert.run("msg_idle", "idle", 5, 5, 5, JSON.stringify({ type: "idle" }));
db.close();
`)
	cmd.Env = append(os.Environ(), "SESSION_DB="+dbPath, "NODE_NO_WARNINGS=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if ok && exitErr.ExitCode() == 2 {
			t.Skip("node:sqlite is not available")
		}
		require.NoError(t, err, string(out))
	}
	usage := jsReadSessionUsage(t, dir)
	assert.Equal(t, float64(15), usage["input_tokens"])
	assert.Equal(t, float64(11), usage["output_tokens"])
	assert.Equal(t, float64(5), usage["cache_read_input_tokens"])
	assert.Equal(t, float64(2), usage["cache_creation_input_tokens"])
	assert.Equal(t, float64(1), usage["reasoning_tokens"])
	assert.InDelta(t, 0.015, usage["total_cost_usd"], 1e-9)
}

func TestReadSessionUsageIgnoresOpenCode1Storage(t *testing.T) {
	dir := t.TempDir()
	partDir := filepath.Join(dir, "xdg", "data", "opencode", "storage", "part", "msg_1")
	require.NoError(t, os.MkdirAll(partDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(partDir, "prt_1.json"), []byte(`{"type":"step-finish","cost":0.01,"tokens":{"input":10,"output":8}}`), 0o644))
	usage := jsReadSessionUsage(t, dir)
	assert.Equal(t, float64(0), usage["input_tokens"])
	assert.Equal(t, float64(0), usage["output_tokens"])
}

func TestRunPromptSucceedsWhenOpenCodeExitsNonZeroAfterTwoFinishedSteps(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "google/gemma-4-31b-it",
		env: map[string]string{
			"SUPERPLANE_PLANNING_SESSION_ID":   "plan-1",
			"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
		},
		spawns: []spawnScript{{
			ExitCode: 1,
			Stdout: []string{
				`{"type":"step_start","sessionID":"ses_hello","part":{"type":"step-start"}}`,
				`{"type":"text","sessionID":"ses_hello","part":{"type":"text","text":"Hello! How can I help you today?"}}`,
				`{"type":"step_finish","sessionID":"ses_hello","part":{"type":"step-finish","tokens":{"input":10,"output":8}}}`,
				`{"type":"step_start","sessionID":"ses_hello","part":{"type":"step-start"}}`,
				`{"type":"text","sessionID":"ses_hello","part":{"type":"text","text":"I opened the repository."}}`,
				`{"type":"step_finish","sessionID":"ses_hello","part":{"type":"step-finish","tokens":{"input":5,"output":3}}}`,
			},
		}},
	})
	assert.Equal(t, 0, result.exitCode)
	require.Len(t, result.spawns, 1)
	payload := resultPayload(t, result.resultFile)
	assert.Equal(t, "I opened the repository.", payload["result"])
	usage, ok := payload["usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(15), usage["input_tokens"])
	assert.Equal(t, float64(11), usage["output_tokens"])
	turns := resultTurnRecords(t, payload)
	require.Len(t, turns, 2)
	assertTurnRecordUsage(t, turns[0], 10, 8, 0, 0, 0)
	assertTurnRecordUsage(t, turns[1], 5, 3, 0, 0, 0)
	assertTurnUsageSum(t, payload, 15, 11)
	assert.Regexp(t, `✓ done`, result.output)
}

func TestRunPromptFailsWhenOpenCodeExitsNonZeroAfterReplyOnLineAutomation(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "google/gemma-4-31b-it",
		spawns: []spawnScript{{
			ExitCode: 1,
			Stdout: []string{
				`{"type":"step_start","sessionID":"ses_hello","part":{"type":"step-start"}}`,
				`{"type":"text","sessionID":"ses_hello","part":{"type":"text","text":"Hello! How can I help you today?"}}`,
				`{"type":"step_finish","sessionID":"ses_hello","part":{"type":"step-finish","tokens":{"input":10,"output":8}}}`,
			},
		}},
	})
	assert.Equal(t, 1, result.exitCode)
	require.Len(t, result.spawns, 1)
	assert.Regexp(t, `✗ failed`, result.output)
}

func TestRunPromptFailsWhenOpenCodeExitsNonZeroAfterLaterPartialStep(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "google/gemma-4-31b-it",
		env: map[string]string{
			"SUPERPLANE_PLANNING_SESSION_ID":   "plan-1",
			"SUPERPLANE_PLANNING_SESSION_KIND": "work_order_analysis",
		},
		spawns: []spawnScript{{
			ExitCode: 1,
			Stdout: []string{
				`{"type":"step_start","sessionID":"ses_hello","part":{"type":"step-start"}}`,
				`{"type":"text","sessionID":"ses_hello","part":{"type":"text","text":"Hello! How can I help you today?"}}`,
				`{"type":"step_finish","sessionID":"ses_hello","part":{"type":"step-finish","tokens":{"input":10,"output":8}}}`,
				`{"type":"step_start","sessionID":"ses_hello","part":{"type":"step-start"}}`,
				`{"type":"text","sessionID":"ses_hello","part":{"type":"text","text":"I found a few files to inspect"}}`,
			},
		}},
	})
	assert.Equal(t, 1, result.exitCode)
	require.Len(t, result.spawns, 1)
	assert.Regexp(t, `✗ failed`, result.output)
	payload := resultPayload(t, result.resultFile)
	usage, ok := payload["usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(10), usage["input_tokens"])
	assert.Equal(t, float64(8), usage["output_tokens"])
	assert.Equal(t, []string{"I found a few files to inspect"}, result.agentMessages)
}

func TestRunPromptFailsWhenOpenCodeExitsNonZeroWithPartialText(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "google/gemma-4-31b-it",
		env:   map[string]string{"SUPERPLANE_PLANNING_SESSION_ID": "plan-1"},
		spawns: []spawnScript{{
			ExitCode: 1,
			Stdout: []string{
				`{"type":"step_start","sessionID":"ses_hello","part":{"type":"step-start"}}`,
				`{"type":"text","sessionID":"ses_hello","part":{"type":"text","text":"Hello! How can I help"}}`,
			},
		}},
	})
	assert.Equal(t, 1, result.exitCode)
	require.Len(t, result.spawns, 1)
	assert.Regexp(t, `✗ failed`, result.output)
}

func TestRunPromptFailsWhenOpenCodeExitsNonZeroWithUsageOnly(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "google/gemma-4-31b-it",
		env:   map[string]string{"SUPERPLANE_PLANNING_SESSION_ID": "plan-1"},
		spawns: []spawnScript{{
			ExitCode: 1,
			Stdout: []string{
				`{"type":"step_start","sessionID":"ses_hello","part":{"type":"step-start"}}`,
				`{"type":"step_finish","sessionID":"ses_hello","part":{"type":"step-finish","tokens":{"input":10,"output":8}}}`,
			},
		}},
	})
	assert.Equal(t, 1, result.exitCode)
	require.Len(t, result.spawns, 1)
	assert.Regexp(t, `✗ failed`, result.output)
}

func TestRunPromptFailsWhenOpenCodeExitsNonZeroWithoutReply(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "google/gemma-4-31b-it",
		spawns: []spawnScript{{
			ExitCode: 1,
			Stderr:   "opencode crashed",
		}},
	})
	assert.Equal(t, 1, result.exitCode)
	require.Len(t, result.spawns, 1)
	assert.Regexp(t, `✗ failed`, result.output)
}

func TestRunPromptFailsImmediatelyOnInvalidAPIKey(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "anthropic/claude-sonnet-4-6",
		spawns: []spawnScript{
			{
				ExitCode: 1,
				Stderr:   "Invalid API key",
				Stdout:   []string{`{"type":"error","error":{"data":{"message":"Invalid API key"}}}`},
			},
		},
	})
	assert.Equal(t, 1, result.exitCode)
	require.Len(t, result.spawns, 1)
	assert.Empty(t, result.sleeps)
	assert.NotContains(t, result.output, "Waiting")
	assert.NotContains(t, result.output, "Retrying")
	requireStdoutLine(t, result.output, "Invalid API key")
	assert.Regexp(t, `✗ failed`, result.output)
}

func TestRunPromptContinuesSessionOnLaterPrompt(t *testing.T) {
	dir := t.TempDir()
	workspaceRoot := t.TempDir()
	writeTaskHelpers(t, dir)
	writeWorkspaceContext(t, dir, workspaceRoot, []map[string]any{
		{"repository": "acme/app", "directory": "context/acme/app"},
		{"repository": "acme/instabot", "directory": "context/acme/instabot"},
	})
	writeGitCheckout(t, filepath.Join(workspaceRoot, "context/acme/instabot"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "prompt_count"), []byte("0\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "prompt.txt"), []byte("first"), 0o644))

	first := runPromptInDir(t, dir, "prompt.txt", "anthropic/claude-sonnet-4-6", []spawnScript{{
		ExitCode: 0,
		Stdout: []string{
			`{"type":"step_start","sessionID":"ses_keep","part":{"type":"step-start"}}`,
			`{"type":"text","sessionID":"ses_keep","part":{"type":"text","text":"first done"}}`,
			`{"type":"step_finish","sessionID":"ses_keep","part":{"type":"step-finish","tokens":{"input":1,"output":1}}}`,
		},
	}}, map[string]string{"REPO": "acme/app"}, nil, nil, "")
	assert.Equal(t, 0, first.exitCode)
	assertWorkspaceReference(t, dir, "acme-instabot", filepath.Join(workspaceRoot, "context/acme/instabot"))
	session, err := os.ReadFile(filepath.Join(dir, "opencode_session"))
	require.NoError(t, err)
	assert.Equal(t, "ses_keep\n", string(session))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "prompt2.txt"), []byte("second"), 0o644))
	second := runPromptInDir(t, dir, "prompt2.txt", "anthropic/claude-sonnet-4-6", []spawnScript{{
		ExitCode: 0,
		Stdout: []string{
			`{"type":"text","sessionID":"ses_keep","part":{"type":"text","text":"second done"}}`,
			`{"type":"step_finish","sessionID":"ses_keep","part":{"type":"step-finish","tokens":{"input":1,"output":1}}}`,
		},
	}}, map[string]string{"REPO": "acme/app"}, nil, nil, "")
	assert.Equal(t, 0, second.exitCode)
	assertWorkspaceReference(t, dir, "acme-instabot", filepath.Join(workspaceRoot, "context/acme/instabot"))
	require.NotEmpty(t, second.spawns)
	assert.Contains(t, second.spawns[0], "--session")
	assert.Contains(t, second.spawns[0], "ses_keep")
	requireStdoutLine(t, second.output, "Continuing OpenCode session on openrouter/anthropic/claude-sonnet-4-6")
	requireStdoutLine(t, second.output, "Calling OpenCode · openrouter/anthropic/claude-sonnet-4-6 (attempt 1 of 4)")
	requireNoTypedLiveLogLine(t, second.output, "Continuing OpenCode session")
}

func TestRunPromptWritesOpenRouterBaseURLIntoConfig(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "anthropic/claude-sonnet-4-6",
		env: map[string]string{
			"OPENROUTER_BASE_URL": "https://hosted.example/openrouter",
		},
		spawns: []spawnScript{{
			ExitCode: 0,
			Stdout: []string{
				`{"type":"text","sessionID":"ses_cfg","part":{"type":"text","text":"ok"}}`,
				`{"type":"step_finish","sessionID":"ses_cfg","part":{"type":"step-finish","tokens":{"input":1,"output":1}}}`,
			},
		}},
	})
	assert.Equal(t, 0, result.exitCode)
	raw, err := os.ReadFile(filepath.Join(result.taskDir, "opencode.json"))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "https://hosted.example/openrouter")
	assert.Contains(t, result.spawns[0], "--format")
	assert.Contains(t, result.spawns[0], "json")
	assert.Contains(t, result.spawns[0], "--auto")
	assert.Equal(t, "run", result.spawns[0][0])
	assert.Equal(t, "--standalone", result.spawns[0][1])
	requireStdoutLine(t, result.output, "Starting OpenCode · openrouter/anthropic/claude-sonnet-4-6")
	requireStdoutLine(t, result.output, "Calling OpenCode · openrouter/anthropic/claude-sonnet-4-6 (attempt 1 of 4)")
	requireNoTypedLiveLogLine(t, result.output, "Starting OpenCode")
}

func TestRunPromptDoesNotRetryWhenSuccessfulSpawnLogs429(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model: "x-ai/grok-4.6",
		spawns: []spawnScript{{
			ExitCode: 0,
			Stderr:   "HTTP 429 Too Many Requests",
			Stdout: []string{
				`{"type":"error","sessionID":"ses_ok","error":{"data":{"message":"Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."}}}`,
				`{"type":"text","sessionID":"ses_ok","part":{"type":"text","text":"recovered"}}`,
				`{"type":"step_finish","sessionID":"ses_ok","part":{"type":"step-finish","tokens":{"input":1,"output":1}}}`,
			},
		}},
	})
	assert.Equal(t, 0, result.exitCode)
	require.Len(t, result.spawns, 1)
	assert.Empty(t, result.sleeps)
	assert.NotContains(t, result.output, "Waiting")
	assert.NotContains(t, result.output, "Retrying")
	payload := resultPayload(t, result.resultFile)
	assert.Equal(t, "recovered", payload["result"])
}

func TestRunPromptStopsWaitingWhenExecutionTimeoutExpires(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model:     "x-ai/grok-4.6",
		nowValues: []int64{0, 2000},
		env: map[string]string{
			"SUPERPLANE_EXECUTION_TIMEOUT_SECONDS": "1",
		},
		spawns: []spawnScript{
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."),
		},
	})
	assert.Equal(t, 1, result.exitCode)
	require.Len(t, result.spawns, 1)
	assert.Empty(t, result.sleeps)
	requireStdoutLine(t, result.output, "Rate limit wait exceeded the execution timeout")
	requireNoTypedLiveLogLine(t, result.output, "wait exceeded the execution timeout")
}

func TestRunPromptTimeoutLineUsesTemporaryErrorLabel(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model:     "x-ai/grok-4.6",
		nowValues: []int64{0, 2000},
		env: map[string]string{
			"SUPERPLANE_EXECUTION_TIMEOUT_SECONDS": "1",
		},
		spawns: []spawnScript{{
			ExitCode: 1,
			Stderr:   "HTTP 503 Service Unavailable",
			Stdout: []string{
				`{"type":"error","error":{"name":"APIError","message":"Provider returned error","data":{"statusCode":503}}}`,
			},
		}},
	})
	assert.Equal(t, 1, result.exitCode)
	require.Len(t, result.spawns, 1)
	assert.Empty(t, result.sleeps)
	requireStdoutLine(t, result.output, "Temporary error wait exceeded the execution timeout")
	assert.NotContains(t, result.output, "Rate limit wait exceeded the execution timeout")
}

func TestRunPromptDoesNotWaitWhenRetryExceedsRemainingTimeout(t *testing.T) {
	result := runOpenRouterPrompt(t, promptHarness{
		model:     "x-ai/grok-4.6",
		nowValues: []int64{0, 2000},
		env: map[string]string{
			"SUPERPLANE_EXECUTION_TIMEOUT_SECONDS": "10",
		},
		spawns: []spawnScript{
			rateLimitSpawn("Rate limit exceeded: new-account-rpm/x-ai/grok-4.6. Please retry shortly."),
		},
	})
	assert.Equal(t, 1, result.exitCode)
	require.Len(t, result.spawns, 1)
	assert.Empty(t, result.sleeps)
	requireStdoutLine(t, result.output, "Rate limit wait exceeded the execution timeout")
}

func TestWaitDeadlineMsUsesExecutionTimeoutSeconds(t *testing.T) {
	deadline := jsWaitDeadline(t, map[string]string{"SUPERPLANE_EXECUTION_TIMEOUT_SECONDS": "30"}, 1000)
	assert.Equal(t, float64(31000), deadline)
}

func TestOpenCodeVersionErrorRequiresOpenCode2(t *testing.T) {
	cases := map[string]struct {
		stdout   string
		spawnErr string
		want     string
	}{
		"opencode 2":      {stdout: "opencode v2.5.1\n"},
		"later opencode":  {stdout: "opencode v3.0.0\n"},
		"opencode 1":      {stdout: "1.18.31\n", want: "needs OpenCode 2, but this runner has 1.18.31"},
		"unknown version": {stdout: "", want: "needs OpenCode 2, but this runner has an unknown OpenCode version"},
		"missing binary":  {spawnErr: "spawnSync opencode ENOENT", want: "OpenCode is not installed on this runner: spawnSync opencode ENOENT"},
	}
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := exec.Command("node", "-e", `
const { openCodeVersionError } = require(process.argv[1]);
const [stdout, spawnErr] = [process.argv[2], process.argv[3]];
const run = () => (spawnErr ? { error: new Error(spawnErr) } : { status: 0, stdout });
process.stdout.write(openCodeVersionError({ run }));
`, script, tc.stdout, tc.spawnErr).CombinedOutput()
			require.NoError(t, err, string(out))
			if tc.want == "" {
				assert.Empty(t, string(out))
			} else {
				assert.Contains(t, string(out), tc.want)
			}
		})
	}
}

func TestOpenCodeProcessEnvIsolatesHomes(t *testing.T) {
	env := jsOpenCodeProcessEnv(t, "/task")
	assert.Equal(t, "1", env["OPENCODE_DISABLE_AUTOUPDATE"])
	assert.Equal(t, "1", env["OPENCODE_DISABLE_MODELS_FETCH"])
	assert.Equal(t, "1", env["OPENCODE_DISABLE_CLAUDE_CODE"])
	assert.Equal(t, "1", env["OPENCODE_DISABLE_PROJECT_CONFIG"])
	assert.Equal(t, "/task/opencode.json", env["OPENCODE_CONFIG"])
	assert.Equal(t, "/task/xdg/data", env["XDG_DATA_HOME"])
	assert.Equal(t, "/task/xdg/config", env["XDG_CONFIG_HOME"])
	assert.Equal(t, "/task/xdg/cache", env["XDG_CACHE_HOME"])
	assert.Equal(t, "/task/xdg/state", env["XDG_STATE_HOME"])
	assert.NotContains(t, env, "OPENCODE_PURE")
	assert.NotContains(t, env, "OPENCODE_DISABLE_LSP_DOWNLOAD")
}

func TestOpenCodeProcessEnvDropsInheritedOpenCodeVariables(t *testing.T) {
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { openCodeProcessEnv } = require(process.argv[1]); process.stdout.write(JSON.stringify(openCodeProcessEnv("/task", JSON.parse(process.argv[2]))));`, script, `{"PATH":"/usr/bin","OPENCODE_CONFIG":"/home/user/opencode.json","OPENCODE_DB":"/shared.db","OPENCODE_SERVER_PASSWORD":"pw","OPENCODE_FLAGS":"x","OPENCODE_MODELS_PATH":"/stale.json","OPENCODE_MODELS_URL":"https://models.mirror.example"}`)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var env map[string]string
	require.NoError(t, json.Unmarshal(out, &env))
	assert.Equal(t, "/usr/bin", env["PATH"])
	assert.Equal(t, "/task/opencode.json", env["OPENCODE_CONFIG"])
	assert.Equal(t, "https://models.mirror.example", env["OPENCODE_MODELS_URL"])
	for _, key := range []string{"OPENCODE_DB", "OPENCODE_SERVER_PASSWORD", "OPENCODE_FLAGS", "OPENCODE_MODELS_PATH"} {
		assert.NotContains(t, env, key)
	}
}

type spawnScript struct {
	ExitCode int      `json:"exitCode"`
	Stdout   []string `json:"stdout"`
	Stderr   string   `json:"stderr"`
	// SessionMessages are assistant message data rows the spawn stores in the
	// OpenCode 2 session database.
	SessionMessages []string `json:"sessionMessages"`
	// LogLines are appended to the OpenCode 2 log; ${CONFIG} expands to the
	// task's opencode.json path.
	LogLines []string `json:"logLines"`
}

type promptHarness struct {
	cwd           string
	model         string
	spawns        []spawnScript
	env           map[string]string
	nowValues     []int64
	sessionUsage  []map[string]any
	catalogSource string
	endpoints     []map[string]any
	lookupError   string
}

type openRouterPromptResult struct {
	childOptions []struct {
		Cwd string            `json:"cwd"`
		Env map[string]string `json:"env"`
	}
	exitCode      int
	output        string
	stderr        string
	resultFile    string
	taskDir       string
	spawns        [][]string
	sleeps        []float64
	agentMessages []string
}

func runOpenRouterPrompt(t *testing.T, harness promptHarness) openRouterPromptResult {
	t.Helper()
	dir := t.TempDir()
	writeTaskHelpers(t, dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "prompt_count"), []byte("0\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "prompt.txt"), []byte("do the work"), 0o644))
	if harness.endpoints != nil || harness.lookupError != "" {
		payload, err := json.Marshal(map[string]any{
			"endpoints": harness.endpoints,
			"error":     harness.lookupError,
		})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "endpoint_lookup.json"), payload, 0o644))
	}
	return runPromptWithCwd(t, dir, harness.cwd, "prompt.txt", harness.model, harness.spawns, harness.env, harness.nowValues, harness.sessionUsage, harness.catalogSource)
}

func rateLimitSpawn(message string) spawnScript {
	return spawnScript{
		ExitCode: 1,
		Stderr:   message,
		Stdout:   []string{fmt.Sprintf(`{"type":"error","error":{"data":{"message":%q}}}`, message)},
	}
}

func rateLimitSpawnWithSuccessfulRoundtrip(message string) spawnScript {
	return spawnScript{
		ExitCode: 1,
		Stderr:   message,
		Stdout: []string{
			`{"type":"step_start","sessionID":"ses_work","part":{"type":"step-start"}}`,
			`{"type":"text","sessionID":"ses_work","part":{"type":"text","text":"working"}}`,
			`{"type":"step_finish","sessionID":"ses_work","part":{"type":"step-finish","reason":"stop","tokens":{"input":1,"output":1}}}`,
			fmt.Sprintf(`{"type":"error","error":{"data":{"message":%q}}}`, message),
		},
	}
}

func successSpawn(text string) spawnScript {
	return spawnScript{
		ExitCode: 0,
		Stdout: []string{
			fmt.Sprintf(`{"type":"text","sessionID":"ses_ok","part":{"type":"text","text":%q}}`, text),
			`{"type":"step_finish","sessionID":"ses_ok","part":{"type":"step-finish","tokens":{"input":1,"output":1}}}`,
		},
	}
}

func runPromptInDir(t *testing.T, dir, promptName, model string, spawns []spawnScript, extraEnv map[string]string, nowValues []int64, sessionUsage []map[string]any, catalogSource string) openRouterPromptResult {
	return runPromptWithCwd(t, dir, dir, promptName, model, spawns, extraEnv, nowValues, sessionUsage, catalogSource)
}

func runPromptWithCwd(t *testing.T, dir, cwd, promptName, model string, spawns []spawnScript, extraEnv map[string]string, nowValues []int64, sessionUsage []map[string]any, catalogSource string) openRouterPromptResult {
	t.Helper()
	if cwd == "" {
		cwd = dir
	}
	resultFile := filepath.Join(dir, "result.json")
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	if _, err := os.Stat(filepath.Join(dir, "run.js")); err == nil {
		script = filepath.Join(dir, "run.js")
	}
	spawnsJSON, err := json.Marshal(spawns)
	require.NoError(t, err)
	if nowValues == nil {
		nowValues = []int64{}
	}
	nowJSON, err := json.Marshal(nowValues)
	require.NoError(t, err)
	sessionJSON, err := json.Marshal(sessionUsage)
	require.NoError(t, err)
	if catalogSource == "" {
		catalogSource = "cache"
	}
	harnessFile := filepath.Join(dir, "harness.js")
	require.NoError(t, os.WriteFile(harnessFile, []byte(fmt.Sprintf(`
const fs = require("fs");
const { PassThrough } = require("stream");
const { runPrompt } = require(%q);
const spawns = %s;
const nowValues = %s;
const sessionReads = %s;
const catalogSource = %q;
const calls = [];
const childOptions = [];
const sleeps = [];
const agentMessages = [];
let index = 0;
let nowIndex = 0;
let sessionReadIndex = 0;
let lookup = { endpoints: [], error: "" };
try {
  lookup = Object.assign(lookup, JSON.parse(fs.readFileSync(require("path").join(process.env.SUPERPLANE_TASK_DIR, "endpoint_lookup.json"), "utf8")));
} catch (_err) {}
function mockChild(spec) {
  const stdout = new PassThrough();
  const stderr = new PassThrough();
  const listeners = {};
  const child = {
    stdout,
    stderr,
    on(event, cb) {
      listeners[event] = cb;
      return child;
    },
  };
  setImmediate(() => {
    for (const line of spec.stdout || []) {
      stdout.write(line + "\n");
    }
    stdout.end();
    if (spec.stderr) {
      stderr.write(spec.stderr);
    }
    stderr.end();
    if (listeners.close) {
      listeners.close(spec.exitCode == null ? 0 : spec.exitCode);
    }
  });
  return child;
}
const helpers = {
  ensureOpenCodeModelCatalog() {
    return catalogSource;
  },
  openCodeVersionError() {
    return "";
  },
  spawnOpenCode(args, options) {
    childOptions.push({ cwd: options.cwd, env: Object.fromEntries(Object.entries(options.env).filter(([key]) => key.startsWith("OPENCODE_"))) });
    const spec = spawns[index] || { exitCode: 1, stderr: "unexpected extra spawn", stdout: [] };
    index += 1;
    calls.push(args);
    const openCodeHome = require("path").join(process.env.SUPERPLANE_TASK_DIR, "xdg", "data", "opencode");
    if (Array.isArray(spec.sessionMessages) && spec.sessionMessages.length) {
      fs.mkdirSync(openCodeHome, { recursive: true });
      const { DatabaseSync } = require("node:sqlite");
      const db = new DatabaseSync(require("path").join(openCodeHome, "opencode.db"));
      db.exec("CREATE TABLE IF NOT EXISTS session_message (id text PRIMARY KEY, session_id text NOT NULL, type text NOT NULL, seq integer NOT NULL, time_created integer NOT NULL, time_updated integer NOT NULL, data text NOT NULL)");
      const insert = db.prepare("INSERT INTO session_message VALUES (?, 'ses_live', 'assistant', ?, ?, ?, ?)");
      spec.sessionMessages.forEach((body, i) => {
        const seq = index * 100 + i;
        insert.run("msg_" + seq, seq, seq, seq, body);
      });
      db.close();
    }
    if (Array.isArray(spec.logLines) && spec.logLines.length) {
      const logDir = require("path").join(openCodeHome, "log");
      fs.mkdirSync(logDir, { recursive: true });
      const configPath = require("path").join(process.env.SUPERPLANE_TASK_DIR, "opencode.json");
      fs.appendFileSync(require("path").join(logDir, "opencode.log"), spec.logLines.map((line) => line.split("${CONFIG}").join(configPath) + "\n").join(""));
    }
    return mockChild(spec);
  },
  sleep(ms) {
    sleeps.push(ms);
    return Promise.resolve();
  },
  recordAgentMessage(text) {
    agentMessages.push(text);
    return Promise.resolve();
  },
  now: nowValues.length
    ? () => nowValues[Math.min(nowIndex++, nowValues.length - 1)]
    : undefined,
  cwd: %q,
  async fetch() {
    if (lookup.error) {
      throw new Error(lookup.error);
    }
    return {
      ok: true,
      json: async () => ({ data: { endpoints: lookup.endpoints || [] } }),
    };
  },
};
if (Array.isArray(sessionReads)) {
  helpers.readSessionUsage = () => {
    const row = sessionReadIndex < sessionReads.length ? sessionReads[sessionReadIndex] : {};
    sessionReadIndex += 1;
    return row;
  };
}
runPrompt(%q, %q, helpers)
  .then((code) => {
    fs.writeFileSync(process.env.SPAWNS_FILE, JSON.stringify({ calls, childOptions, sleeps, agentMessages }));
    process.exit(code);
  })
  .catch((err) => {
    fs.writeFileSync(process.env.SPAWNS_FILE, JSON.stringify({ calls, childOptions, sleeps, agentMessages }));
    console.error(err && err.message ? err.message : err);
    process.exit(1);
  });
`, script, spawnsJSON, nowJSON, sessionJSON, catalogSource, cwd, filepath.Join(dir, promptName), model)), 0o644))

	spawnsFile := filepath.Join(dir, "spawns.json")
	cmd := exec.Command("node", harnessFile)
	cmd.Dir = cwd
	env := append(os.Environ(),
		"SUPERPLANE_RESULT_FILE="+resultFile,
		"SUPERPLANE_TASK_DIR="+dir,
		"OPENROUTER_API_KEY=test",
		"SPAWNS_FILE="+spawnsFile,
	)
	if extraEnv != nil {
		for key, value := range extraEnv {
			env = append(env, key+"="+value)
		}
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	exitCode := 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		require.Truef(t, ok, "node harness failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		exitCode = exitErr.ExitCode()
	}
	recorded := struct {
		ChildOptions []struct {
			Cwd string            `json:"cwd"`
			Env map[string]string `json:"env"`
		} `json:"childOptions"`
		Calls         [][]string `json:"calls"`
		Sleeps        []float64  `json:"sleeps"`
		AgentMessages []string   `json:"agentMessages"`
	}{}
	raw, readErr := os.ReadFile(spawnsFile)
	require.NoError(t, readErr)
	require.NoError(t, json.Unmarshal(raw, &recorded))
	return openRouterPromptResult{
		childOptions:  recorded.ChildOptions,
		exitCode:      exitCode,
		output:        stdout.String(),
		stderr:        stderr.String(),
		resultFile:    resultFile,
		taskDir:       dir,
		spawns:        recorded.Calls,
		sleeps:        recorded.Sleeps,
		agentMessages: recorded.AgentMessages,
	}
}

func writeTaskHelpers(t *testing.T, dir string) {
	t.Helper()
	copyScript(t, dir, "../llm_usage.js", "llm_usage.js")
	copyScript(t, dir, "../turn_telemetry.js", "turn_telemetry.js")
}

func copyScript(t *testing.T, dir, src, dest string) {
	t.Helper()
	path, err := filepath.Abs(src)
	require.NoError(t, err)
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, dest), body, 0o644))
}

func jsWaitDeadline(t *testing.T, env map[string]string, nowMs int64) float64 {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(map[string]any{"env": env, "now": nowMs})
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { waitDeadlineMs } = require(process.argv[1]); const input = JSON.parse(process.argv[2]); process.stdout.write(String(waitDeadlineMs(input.env, () => input.now)));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var deadline float64
	_, err = fmt.Sscan(string(out), &deadline)
	require.NoError(t, err)
	return deadline
}

func jsOpenCodeProcessEnv(t *testing.T, taskDir string) map[string]string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { openCodeProcessEnv } = require(process.argv[1]); process.stdout.write(JSON.stringify(openCodeProcessEnv(process.argv[2], {})));`, script, taskDir)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var env map[string]string
	require.NoError(t, json.Unmarshal(out, &env))
	return env
}

func jsString(t *testing.T, fn, arg string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const m = require(process.argv[1]); process.stdout.write(m[process.argv[2]](process.argv[3]));`, script, fn, arg)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func jsClassify(t *testing.T, text string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { classifyOpenRouterError } = require(process.argv[1]); process.stdout.write(classifyOpenRouterError(process.argv[2]));`, script, text)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func jsOpencodeArgs(t *testing.T, input map[string]any) []string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(input)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { opencodeRunArgs } = require(process.argv[1]); process.stdout.write(JSON.stringify(opencodeRunArgs(JSON.parse(process.argv[2]))));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var args []string
	require.NoError(t, json.Unmarshal(out, &args))
	return args
}

func endpointTag(tag, prompt, completion string, uptime, throughput float64) map[string]any {
	return map[string]any{
		"tag":            tag,
		"status":         0,
		"pricing":        map[string]any{"prompt": prompt, "completion": completion},
		"uptime_last_5m": uptime,
		"throughput_last_30m": map[string]any{
			"p50": throughput,
		},
	}
}

func jsOrderProviderTags(t *testing.T, endpoints []map[string]any, shuffle string) []string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(map[string]any{"endpoints": endpoints, "shuffle": shuffle})
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `
const { orderProviderTags } = require(process.argv[1]);
const input = JSON.parse(process.argv[2]);
const shuffle = input.shuffle === "reverse" ? (tags) => [...tags].reverse() : (tags) => [...tags];
process.stdout.write(JSON.stringify(orderProviderTags(input.endpoints, shuffle)));
`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var tags []string
	require.NoError(t, json.Unmarshal(out, &tags))
	return tags
}

func jsBuildConfigWithOrder(t *testing.T, models, providerOrder []string) map[string]any {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(map[string]any{
		"taskDir":       "/task",
		"env":           map[string]string{"OPENROUTER_API_KEY": "sk-or"},
		"models":        models,
		"providerOrder": providerOrder,
	})
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { buildOpenCodeConfig } = require(process.argv[1]); process.stdout.write(JSON.stringify(buildOpenCodeConfig(JSON.parse(process.argv[2]))));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var config map[string]any
	require.NoError(t, json.Unmarshal(out, &config))
	return config
}

func openRouterRouting(t *testing.T, config map[string]any, model string) map[string]any {
	t.Helper()
	providers, _ := config["providers"].(map[string]any)
	openrouter, _ := providers["openrouter"].(map[string]any)
	models, _ := openrouter["models"].(map[string]any)
	entry, _ := models[model].(map[string]any)
	settings, _ := entry["settings"].(map[string]any)
	routing, _ := settings["provider"].(map[string]any)
	require.NotNil(t, routing)
	return routing
}

func openRouterRoutingFromFile(t *testing.T, configPath, model string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(configPath)
	require.NoError(t, err)
	var config map[string]any
	require.NoError(t, json.Unmarshal(raw, &config))
	return openRouterRouting(t, config, model)
}

func requireStringSlice(t *testing.T, value any) []string {
	t.Helper()
	items, ok := value.([]any)
	require.True(t, ok, "expected string slice, got %T", value)
	out := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		require.True(t, ok, "expected string tag, got %T", item)
		out = append(out, text)
	}
	return out
}

type modelEndpointLookupResult struct {
	Endpoints []map[string]any `json:"endpoints"`
	Calls     []struct {
		URL           string `json:"url"`
		Authorization string `json:"authorization"`
		HasSignal     bool   `json:"hasSignal"`
	} `json:"calls"`
}

func jsListModelEndpoints(t *testing.T, input map[string]any) modelEndpointLookupResult {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(input)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `
const { listModelEndpoints } = require(process.argv[1]);
const input = JSON.parse(process.argv[2]);
const calls = [];
const fetchImpl = async (url, options) => {
  calls.push({
    url,
    authorization: options && options.headers && options.headers.Authorization,
    hasSignal: Boolean(options && options.signal),
  });
  if (input.error) {
    throw new Error(input.error);
  }
  return {
    ok: input.ok !== false,
    json: async () => input.body,
  };
};
listModelEndpoints(input.model, input.env, fetchImpl).then((endpoints) => {
  process.stdout.write(JSON.stringify({ endpoints, calls }));
}).catch((err) => {
  console.error(err && err.message ? err.message : err);
  process.exit(1);
});
`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var result modelEndpointLookupResult
	require.NoError(t, json.Unmarshal(out, &result))
	return result
}

// permissionEffect evaluates an OpenCode 2 permissions list for one action
// and the "*" resource: the last rule whose action pattern matches wins.
func permissionEffect(t *testing.T, config map[string]any, action string) string {
	t.Helper()
	rules, ok := config["permissions"].([]any)
	require.Truef(t, ok, "permissions must be a list, got %T", config["permissions"])
	effect := ""
	for _, raw := range rules {
		rule, ok := raw.(map[string]any)
		require.Truef(t, ok, "permission rule must be an object, got %T", raw)
		require.Equal(t, "*", rule["resource"])
		pattern, _ := rule["action"].(string)
		matched, err := filepath.Match(pattern, action)
		require.NoError(t, err)
		if matched {
			effect, _ = rule["effect"].(string)
		}
	}
	return effect
}

func mcpServers(t *testing.T, config map[string]any) map[string]any {
	t.Helper()
	mcp, _ := config["mcp"].(map[string]any)
	servers, _ := mcp["servers"].(map[string]any)
	return servers
}

func jsBuildConfig(t *testing.T, taskDir string, env map[string]string) map[string]any {
	return jsBuildConfigWithPrompt(t, taskDir, env, "")
}

func jsBuildConfigWithPrompt(t *testing.T, taskDir string, env map[string]string, prompt string) map[string]any {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(map[string]any{
		"taskDir":  taskDir,
		"env":      env,
		"planning": env["SUPERPLANE_PLANNING_SESSION_ID"] != "",
		"prompt":   prompt,
	})
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { buildOpenCodeConfig } = require(process.argv[1]); process.stdout.write(JSON.stringify(buildOpenCodeConfig(JSON.parse(process.argv[2]))));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var config map[string]any
	require.NoError(t, json.Unmarshal(out, &config))
	return config
}

func jsBuildConfigFailure(t *testing.T, taskDir string, env map[string]string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(map[string]any{"taskDir": taskDir, "env": env})
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { buildOpenCodeConfig } = require(process.argv[1]); buildOpenCodeConfig(JSON.parse(process.argv[2]));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.Error(t, err, string(out))
	return string(out)
}

func writeWorkspaceContext(t *testing.T, taskDir, workspaceRoot string, repositories []map[string]any) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "task_cwd"), []byte(workspaceRoot+"\n"), 0o644))
	payload, err := json.Marshal(map[string]any{"repositories": repositories})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "workspace_context.json"), payload, 0o644))
}

func writeGitCheckout(t *testing.T, directory string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(directory, ".git"), 0o755))
}

func assertWorkspaceReference(t *testing.T, taskDir, name, checkout string) {
	t.Helper()
	config := resultPayload(t, filepath.Join(taskDir, "opencode.json"))
	references, ok := config["references"].(map[string]any)
	require.True(t, ok)
	reference, ok := references[name].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, checkout, reference["path"])
}

type modelCatalogResult struct {
	Source             string   `json:"source"`
	Error              string   `json:"error"`
	FetchURLs          []string `json:"fetchURLs"`
	Calls              int      `json:"calls"`
	Args               []string `json:"args"`
	FetchDisabled      bool     `json:"fetchDisabled"`
	WorkingDirectory   string   `json:"workingDirectory"`
	ConfigProvided     bool     `json:"configProvided"`
	ModelsPathProvided bool     `json:"modelsPathProvided"`
}

type modelCatalogScenario struct {
	// Download is "model" (the catalog lists the model), "other" (it does
	// not), "status" (HTTP 503), or "error" (the request throws).
	Download  string
	ListModel bool
	Env       map[string]string
}

func jsEnsureOpenCodeModelCatalog(t *testing.T, taskDir, model string, scenario modelCatalogScenario) modelCatalogResult {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	input, err := json.Marshal(map[string]any{
		"taskDir":   taskDir,
		"model":     model,
		"download":  scenario.Download,
		"listModel": scenario.ListModel,
		"env":       scenario.Env,
	})
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `
const { ensureOpenCodeModelCatalog } = require(process.argv[1]);
const input = JSON.parse(process.argv[2]);
const fetchURLs = [];
const calls = [];
let args = [];
let fetchDisabled = false;
let workingDirectory = "";
let configProvided = false;
let modelsPathProvided = false;
async function fetch(url) {
  fetchURLs.push(url);
  if (input.download === "error") throw new Error("getaddrinfo ENOTFOUND models.opencode.ai");
  if (input.download === "status") return { ok: false, status: 503, json: async () => ({}) };
  const models = input.download === "model" ? { [input.model]: { id: input.model } } : { "other/model": { id: "other/model" } };
  return { ok: true, status: 200, json: async () => ({ openrouter: { id: "openrouter", models } }) };
}
function run(command, runArgs, options) {
  calls.push(command);
  args = runArgs;
  fetchDisabled = options.env.OPENCODE_DISABLE_MODELS_FETCH === "1";
  workingDirectory = options.cwd;
  configProvided = Object.prototype.hasOwnProperty.call(options.env, "OPENCODE_CONFIG");
  modelsPathProvided = Object.prototype.hasOwnProperty.call(options.env, "OPENCODE_MODELS_PATH");
  const stdout = input.listModel ? "openai/gpt-5\nopenrouter/" + input.model + "\n" : "openrouter/" + input.model + "-preview\n";
  return { status: 0, stdout, stderr: "" };
}
const env = { OPENCODE_DISABLE_MODELS_FETCH: "1", OPENCODE_CONFIG: input.taskDir + "/opencode.json", OPENCODE_MODELS_PATH: "/stale/models.json", ...(input.env || {}) };
const report = (extra) => process.stdout.write(JSON.stringify({ ...extra, fetchURLs, calls: calls.length, args, fetchDisabled, workingDirectory, configProvided, modelsPathProvided }));
ensureOpenCodeModelCatalog(input.taskDir, input.model, env, { run, fetch })
  .then((source) => report({ source }))
  .catch((error) => report({ error: error.message }));
`, script, string(input))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var result modelCatalogResult
	require.NoError(t, json.Unmarshal(out, &result))
	return result
}

func runOpenCodeFormatter(t *testing.T, lines []string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(lines)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { formatOpenCodeJsonLines } = require(process.argv[1]); formatOpenCodeJsonLines(JSON.parse(process.argv[2]));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func runOpenCodeFormatterWithActivity(t *testing.T, lines []string) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(lines)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { formatOpenCodeJsonLines } = require(process.argv[1]); formatOpenCodeJsonLines(JSON.parse(process.argv[2]));`, script, string(payload))
	cmd.Env = append(os.Environ(),
		"SUPERPLANE_PLANNING_SESSION_ID=session-1",
		"SUPERPLANE_PLANNING_SESSION_KIND=work_order_analysis",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func activityRecords(t *testing.T, output string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(output, "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) == nil && record["schema_version"] == float64(2) {
			records = append(records, record)
		}
	}
	return records
}

func findActivityRecord(t *testing.T, records []map[string]any, recordType string) map[string]any {
	t.Helper()
	for _, record := range records {
		if record["type"] == recordType {
			return record
		}
	}
	require.FailNow(t, "activity record not found", recordType)
	return nil
}

func activityRecordIndex(records []map[string]any, recordType string) int {
	for index, record := range records {
		if record["type"] == recordType {
			return index
		}
	}
	return -1
}

func formatOpenCodeJSONLinesFailed(t *testing.T, lines []string) bool {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(lines)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { formatOpenCodeJsonLines } = require(process.argv[1]); process.stdout.write(JSON.stringify(formatOpenCodeJsonLines(JSON.parse(process.argv[2]))));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	var result struct {
		Failed bool `json:"failed"`
	}
	require.NoError(t, json.Unmarshal(out, &result), string(out))
	return result.Failed
}

func runTurnResult(t *testing.T, event map[string]any) string {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	payload, err := json.Marshal(event)
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { formatTurnResult } = require(process.argv[1]); formatTurnResult(JSON.parse(process.argv[2]));`, script, string(payload))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func liveLogRecords(t *testing.T, output string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, rec := range typedLiveLogRecords(t, output) {
		if rec["type"] == "tool_start" || rec["type"] == "tool_end" {
			records = append(records, rec)
		}
	}
	return records
}

func typedLiveLogRecords(t *testing.T, output string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if strings.TrimSpace(fmt.Sprint(rec["type"])) == "" {
			continue
		}
		records = append(records, rec)
	}
	return records
}

func latestTurnRecords(t *testing.T, output string) map[int]map[string]any {
	t.Helper()
	turns := map[int]map[string]any{}
	for _, record := range typedLiveLogRecords(t, output) {
		if record["type"] != "turn" {
			continue
		}
		turn, ok := record["turn"].(float64)
		require.True(t, ok)
		turns[int(turn)] = record
	}
	return turns
}

func assertTurnRecordUsage(
	t *testing.T,
	record map[string]any,
	input, output, cacheRead, cacheCreation, reasoning float64,
) {
	t.Helper()
	usage, ok := record["usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, input, usage["input_tokens"])
	assert.Equal(t, output, usage["output_tokens"])
	assert.Equal(t, cacheRead, usage["cache_read_input_tokens"])
	assert.Equal(t, cacheCreation, usage["cache_creation_input_tokens"])
	assert.Equal(t, reasoning, usage["reasoning_tokens"])
}

func resultTurnRecords(t *testing.T, payload map[string]any) []map[string]any {
	t.Helper()
	telemetry, ok := payload["telemetry"].(map[string]any)
	require.True(t, ok, "result payload must include telemetry")
	rawTurns, ok := telemetry["turns"].([]any)
	require.True(t, ok, "telemetry must include turns")
	turns := make([]map[string]any, 0, len(rawTurns))
	for _, raw := range rawTurns {
		turn, ok := raw.(map[string]any)
		require.True(t, ok)
		turns = append(turns, turn)
	}
	return turns
}

func liveLogLineTexts(t *testing.T, output string) []string {
	t.Helper()
	var texts []string
	for _, rec := range typedLiveLogRecords(t, output) {
		if rec["type"] != "line" {
			continue
		}
		text, ok := rec["text"].(string)
		if !ok || text == "" {
			continue
		}
		texts = append(texts, text)
	}
	return texts
}

func requireStdoutLine(t *testing.T, output, needle string) {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "{") {
			continue
		}
		if strings.Contains(trimmed, needle) {
			return
		}
	}
	require.Failf(t, "missing stdout line", "wanted %q in plain stdout; got %q", needle, output)
}

func requireNoTypedLiveLogLine(t *testing.T, output, needle string) {
	t.Helper()
	for _, text := range liveLogLineTexts(t, output) {
		if strings.Contains(text, needle) {
			require.Failf(t, "found typed live-log line", "wanted %q as plain stdout, not a type=line record; got %q", needle, liveLogLineTexts(t, output))
		}
	}
}

func modelCallOutcomePairs(t *testing.T, raw any) []map[string]string {
	t.Helper()
	rows, ok := raw.([]any)
	require.True(t, ok)
	out := make([]map[string]string, 0, len(rows))
	for _, item := range rows {
		row, ok := item.(map[string]any)
		require.True(t, ok)
		occurredAt, _ := row["occurredAt"].(string)
		require.NotEmpty(t, occurredAt)
		_, err := time.Parse(time.RFC3339Nano, occurredAt)
		require.NoError(t, err)
		out = append(out, map[string]string{
			"model":   fmt.Sprint(row["model"]),
			"outcome": fmt.Sprint(row["outcome"]),
		})
	}
	return out
}

func resultPayload(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(raw, &payload))
	return payload
}

func assertResultUsage(t *testing.T, payload map[string]any, input, output, cost float64) {
	t.Helper()
	usage, ok := payload["usage"].(map[string]any)
	require.True(t, ok, "result payload must include usage")
	assert.Equal(t, input, usage["input_tokens"])
	assert.Equal(t, output, usage["output_tokens"])
	require.Contains(t, payload, "total_cost_usd")
	assert.InDelta(t, cost, payload["total_cost_usd"], 1e-9)
}

func assertTurnUsageSum(t *testing.T, payload map[string]any, input, output float64) {
	t.Helper()
	telemetry, ok := payload["telemetry"].(map[string]any)
	require.True(t, ok, "result payload must include telemetry")
	turns, ok := telemetry["turns"].([]any)
	require.True(t, ok, "telemetry must include turns")
	var inputSum, outputSum float64
	for _, raw := range turns {
		turn, ok := raw.(map[string]any)
		require.True(t, ok)
		usage, ok := turn["usage"].(map[string]any)
		require.True(t, ok)
		inputSum += usageNumber(usage["input_tokens"])
		outputSum += usageNumber(usage["output_tokens"])
	}
	assert.Equal(t, input, inputSum)
	assert.Equal(t, output, outputSum)
}

func usageNumber(value any) float64 {
	switch n := value.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	default:
		return 0
	}
}

func jsReadSessionUsage(t *testing.T, taskDir string) map[string]any {
	t.Helper()
	script, err := filepath.Abs("run.js")
	require.NoError(t, err)
	cmd := exec.Command("node", "-e", `const { readSessionUsage } = require(process.argv[1]); process.stdout.write(JSON.stringify(readSessionUsage(process.argv[2])));`, script, taskDir)
	cmd.Env = append(os.Environ(), "NODE_NO_WARNINGS=1")
	out, err := cmd.Output()
	if err != nil {
		stderr := ""
		if exitErr, ok := err.(*exec.ExitError); ok {
			stderr = string(exitErr.Stderr)
		}
		require.NoError(t, err, stderr)
	}
	var usage map[string]any
	require.NoError(t, json.Unmarshal(out, &usage), string(out))
	return usage
}
