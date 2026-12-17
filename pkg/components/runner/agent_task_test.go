package runner

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/core"
)

func TestEffectiveWorkingDirectoryPrefersStepThenNode(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "repo", EffectiveWorkingDirectory("workspace", "repo"))
	assert.Equal(t, "workspace", EffectiveWorkingDirectory("workspace", ""))
	assert.Equal(t, "repo", EffectiveWorkingDirectory("", "repo"))
	assert.Equal(t, "", EffectiveWorkingDirectory("  ", "  "))
}

func TestWrapCommandInWorkingDirectoryEmptyIsNoOp(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "git push", WrapCommandInWorkingDirectory("", "git push"))
	assert.Equal(t, "git push", WrapCommandInWorkingDirectory("  ", "git push"))
}

func TestWrapCommandInWorkingDirectoryUsesTaskLaunchDir(t *testing.T) {
	t.Parallel()

	got := WrapCommandInWorkingDirectory("repo", `source "$SUPERPLANE_TASK_DIR/steps/05-dco.sh"`)
	assert.Contains(t, got, `cat "$SUPERPLANE_TASK_DIR/task_cwd"`)
	assert.Contains(t, got, `cd "$_sp_root"/'repo'`)
	assert.Contains(t, got, `source "$SUPERPLANE_TASK_DIR/steps/05-dco.sh"`)
}

func TestWrapCommandInWorkingDirectoryAllowsAbsolutePath(t *testing.T) {
	t.Parallel()

	got := WrapCommandInWorkingDirectory("/tmp/workspace", "node run.js")
	assert.Equal(t, "cd '/tmp/workspace' || exit 1\nnode run.js", got)
}

func TestWrapPromptCommandStopsWhenRepoIsMissing(t *testing.T) {
	task := t.TempDir()
	launch := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(task, "task_cwd"), []byte(launch+"\n"), 0o644))
	marker := filepath.Join(task, "ran")
	script := WrapPromptCommandInWorkingDirectory("repo", "echo ran > "+ShellSingleQuote(marker))
	cmd := exec.Command("bash", "--noprofile", "--norc", "-c", script)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "SUPERPLANE_TASK_DIR=" + task}
	require.Error(t, cmd.Run())
	assert.NoFileExists(t, marker)
}

func TestTaskBinStaysOnPathInLoginShells(t *testing.T) {
	task := t.TempDir()
	home := t.TempDir()
	for _, file := range TaskCommandFiles() {
		path := filepath.Join(task, file.Path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(file.Content), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(home, ".bash_profile"), []byte("PATH=/usr/bin:/bin\n"), 0o644))

	cmd := exec.Command("bash", "--noprofile", "--norc", "-c", WithTaskBinOnPath(`bash -lc 'command -v superplane'`))
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "SUPERPLANE_TASK_DIR=" + task}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, filepath.Join(task, "bin", "superplane"), strings.TrimSpace(string(out)))
}

func TestWrapPromptCommandInWorkingDirectoryCopiesSkills(t *testing.T) {
	t.Parallel()

	got := WrapPromptCommandInWorkingDirectory("repo", `node run.js`)
	assert.Contains(t, got, `cd "$_sp_root"/'repo'`)
	assert.Contains(t, got, `_sp_install_workspace_skills "$SUPERPLANE_TASK_DIR/.claude/skills" .claude/skills`)
	assert.Contains(t, got, `_sp_install_workspace_skills "$SUPERPLANE_TASK_DIR/.agents/skills" .agents/skills`)
	assert.Contains(t, got, `if [ -e "$_sp_dest/$_sp_name" ]; then`)
	assert.NotContains(t, got, `cp -a "$SUPERPLANE_TASK_DIR/.claude/skills/." .claude/skills/`)
	assert.Contains(t, got, "node run.js")
	assert.True(t, strings.Index(got, "cp -a") < strings.Index(got, "node run.js"))
}

func TestAppendVisualEvidenceProtocolAddsProtocolToFirstPromptOnly(t *testing.T) {
	t.Parallel()

	firstPrompt := "implement the change"
	secondPrompt := "review the change"
	command := "git status"
	steps := []AgentStep{
		{Name: "Prepare", Type: AgentStepBash, Command: &command},
		{Name: "Implement", Type: AgentStepPrompt, Prompt: &firstPrompt},
		{Name: "Review", Type: AgentStepPrompt, Prompt: &secondPrompt},
	}

	got := AppendVisualEvidenceProtocol(steps, true)

	require.Len(t, got, len(steps))
	assert.Equal(t, firstPrompt, *steps[1].Prompt, "the original prompt must not change")
	assert.Contains(t, *got[1].Prompt, firstPrompt)
	assert.Contains(t, *got[1].Prompt, "Visual evidence protocol")
	assert.Contains(t, *got[1].Prompt, "posterPath")
	assert.Contains(t, *got[1].Prompt, "must not replace the requested product implementation")
	assert.Contains(t, *got[1].Prompt, "Remove every story, preview route, harness, or fixture created only for evidence")
	assert.Equal(t, secondPrompt, *got[2].Prompt)
	assert.Equal(t, command, *got[0].Command)
	twice := AppendVisualEvidenceProtocol(got, true)
	assert.Equal(t, 1, strings.Count(*twice[1].Prompt, "## Visual evidence protocol"))
}

func TestAppendPublishLinkProtocolAddsCommandToFirstPromptOnly(t *testing.T) {
	t.Parallel()

	firstPrompt := "deploy this pull request"
	secondPrompt := "confirm the deploy"
	command := "git status"
	steps := []AgentStep{
		{Name: "Prepare", Type: AgentStepBash, Command: &command},
		{Name: "Deploy", Type: AgentStepPrompt, Prompt: &firstPrompt},
		{Name: "Confirm", Type: AgentStepPrompt, Prompt: &secondPrompt},
	}

	got := AppendPublishLinkProtocol(steps, true)

	require.Len(t, got, len(steps))
	assert.Equal(t, firstPrompt, *steps[1].Prompt, "the original prompt must not change")
	assert.Contains(t, *got[1].Prompt, firstPrompt)
	assert.Contains(t, *got[1].Prompt, "superplane task artifact add-link")
	assert.Contains(t, *got[1].Prompt, "superplane task artifact add-markdown")
	assert.Contains(t, *got[1].Prompt, "superplane task artifact add-file")
	assert.Contains(t, *got[1].Prompt, "add_artifact")
	assert.Equal(t, secondPrompt, *got[2].Prompt)
	assert.Equal(t, command, *got[0].Command)
	twice := AppendPublishLinkProtocol(got, true)
	assert.Equal(t, 1, strings.Count(*twice[1].Prompt, "## Task link"))
}

func TestAppendVisualEvidenceProtocolDoesNothingWhenDisabled(t *testing.T) {
	t.Parallel()

	prompt := "implement the change"
	steps := []AgentStep{{Name: "Implement", Type: AgentStepPrompt, Prompt: &prompt}}

	assert.Equal(t, steps, AppendVisualEvidenceProtocol(steps, false))
}

func TestBuildAgentTaskAppliesStepWorkingDirectory(t *testing.T) {
	t.Parallel()

	prompt := "implement the change"
	command := "git push"
	commands, files := BuildAgentTask(AgentTaskInput{
		PrepareName:   "Prepare",
		PrepareScript: NodePrepareScript("", "", ""),
		RunScriptName: "run.js",
		RunScript:     "echo run",
		Steps: []AgentStep{
			{Name: "Clone", Type: AgentStepBash, Command: strPtr("git clone dest repo")},
			{Name: "Implement", Type: AgentStepPrompt, Prompt: &prompt, WorkingDirectory: "repo"},
			{Name: "Push", Type: AgentStepBash, Command: &command, WorkingDirectory: "repo"},
		},
		Model: "google/gemini-3.7-flash",
		PromptCommand: func(promptName, model string) string {
			return "node run.js " + promptName + " " + model
		},
	})

	require.Len(t, commands, 4)
	assert.Equal(t, LiveLogKindSetup, commands[0].Kind)
	assert.Contains(t, commands[0].Command, `source "$SUPERPLANE_TASK_DIR/prepare.sh"`)
	assert.Contains(t, commands[0].Command, `export PATH="$SUPERPLANE_TASK_DIR/bin:$PATH"`)
	assert.Equal(t, LiveLogKindBash, commands[1].Kind)
	assert.Equal(t, "git clone dest repo", commands[1].Preview)
	assert.Equal(t, LiveLogKindPrompt, commands[2].Kind)
	assert.Equal(t, "implement the change", commands[2].Preview)
	assertAgentStepMergesUsage(t, commands[1].Command, `source "$SUPERPLANE_TASK_DIR/steps/01-clone.sh"`)
	assert.Contains(t, commands[2].Command, `cat "$SUPERPLANE_TASK_DIR/task_cwd"`)
	assert.Contains(t, commands[2].Command, `cd "$_sp_root"/'repo'`)
	assert.Contains(t, commands[2].Command, "node run.js 02-implement.txt")
	assert.Contains(t, commands[2].Command, `_sp_install_workspace_skills "$SUPERPLANE_TASK_DIR/.claude/skills" .claude/skills`)
	assert.Contains(t, commands[2].Command, `if [ -e "$_sp_dest/$_sp_name" ]; then`)
	assert.NotContains(t, commands[1].Command, `_sp_install_workspace_skills`)
	assertAgentStepMergesUsage(t, commands[2].Command, "node run.js 02-implement.txt")
	assert.Contains(t, commands[3].Command, `cat "$SUPERPLANE_TASK_DIR/task_cwd"`)
	assert.Contains(t, commands[3].Command, `cd "$_sp_root"/'repo'`)
	assertAgentStepMergesUsage(t, commands[3].Command, `source "$SUPERPLANE_TASK_DIR/steps/03-push.sh"`)

	prepare := requireBrokerFile(t, files, "prepare.sh").Content
	assert.Contains(t, prepare, `pwd -P >"$SUPERPLANE_TASK_DIR/task_cwd"`)
	assert.Equal(t, LLMUsageScript, requireBrokerFile(t, files, "llm_usage.js").Content)
	assert.Equal(t, TurnTelemetryScript, requireBrokerFile(t, files, "turn_telemetry.js").Content)
	assert.Equal(t, ActivityStreamScript, requireBrokerFile(t, files, "activity_stream.js").Content)
	assert.Equal(t, TaskChatFinalReplyScript, requireBrokerFile(t, files, "task_chat_final_reply.js").Content)
}

func TestBuildAgentTaskDeliversBrowserGuidanceWithoutVisualEvidence(t *testing.T) {
	t.Parallel()

	prompt := "Use the browser to open the UI and inspect its rendered content."
	commands, files := BuildAgentTask(AgentTaskInput{
		Steps: []AgentStep{{Name: "Navigate", Type: AgentStepPrompt, Prompt: &prompt}},
		PromptCommand: func(promptName, model string) string {
			return "node run.js " + promptName
		},
	})

	file := requireBrokerFile(t, files, "prompts/01-navigate.txt")
	assert.Contains(t, file.Content, "Run the installed `playwright cli` on the runner host, not in the repository container.")
	assert.Contains(t, file.Content, "snapshot")
	assert.NotContains(t, file.Content, "## Visual evidence protocol")
	assert.NotContains(t, file.Content, "upload at least one screenshot")
	assert.Equal(t, prompt, commands[1].Preview)
}

func TestBuildAgentTaskPreviewKeepsFullMultilineBody(t *testing.T) {
	t.Parallel()

	prompt := "\nFirst line.\nSecond line.\n"
	command := "set -e\necho one\necho two"
	commands, _ := BuildAgentTask(AgentTaskInput{
		PrepareName:   "Prepare",
		PrepareScript: NodePrepareScript("", "", ""),
		RunScriptName: "run.js",
		RunScript:     "echo run",
		Steps: []AgentStep{
			{Name: "Run", Type: AgentStepBash, Command: &command},
			{Name: "Implement", Type: AgentStepPrompt, Prompt: &prompt},
		},
		Model: "google/gemini-3.7-flash",
		PromptCommand: func(promptName, model string) string {
			return "node run.js " + promptName + " " + model
		},
	})

	require.Len(t, commands, 3)
	assert.Equal(t, "set -e\necho one\necho two", commands[1].Preview)
	assert.Equal(t, "First line.\nSecond line.", commands[2].Preview)
}

func TestBuildAgentTaskAppliesNodeWorkingDirectoryWhenStepEmpty(t *testing.T) {
	t.Parallel()

	prompt := "implement the change"
	command := "git push"
	commands, _ := BuildAgentTask(AgentTaskInput{
		PrepareName:      "Prepare",
		PrepareScript:    NodePrepareScript("", "", "repo"),
		RunScriptName:    "run.js",
		RunScript:        "echo run",
		WorkingDirectory: "repo",
		Steps: []AgentStep{
			{Name: "Clone", Type: AgentStepBash, Command: strPtr("git clone dest repo")},
			{Name: "Implement", Type: AgentStepPrompt, Prompt: &prompt},
			{Name: "Push", Type: AgentStepBash, Command: &command, WorkingDirectory: "/tmp/override"},
		},
		Model: "google/gemini-3.7-flash",
		PromptCommand: func(promptName, model string) string {
			return "node run.js " + promptName + " " + model
		},
	})

	require.Len(t, commands, 4)
	assert.Contains(t, commands[1].Command, `'repo'`)
	assert.Contains(t, commands[2].Command, `'repo'`)
	assert.Contains(t, commands[3].Command, `cd '/tmp/override'`)
	assert.NotContains(t, commands[3].Command, `'repo'`)
}

func TestValidateAgentStepsRejectsParentWorkingDirectory(t *testing.T) {
	t.Parallel()

	prompt := "go"
	err := ValidateAgentSteps([]AgentStep{
		{Name: "Prompt", Type: AgentStepPrompt, Prompt: &prompt, WorkingDirectory: "../outside"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "workingDirectory")
}

func TestApplyIntegrationUsagePrependsUsage(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "user prompt", ApplyIntegrationUsage("user prompt", ""))
	assert.Equal(t, "Use gh.", ApplyIntegrationUsage("", "Use gh."))
	assert.Equal(t, "Use gh.\n\nuser prompt", ApplyIntegrationUsage("user prompt", "Use gh."))
}

func TestBuildAgentTaskAppliesIntegrationUsageAndSetup(t *testing.T) {
	t.Parallel()

	prompt := "implement the change"
	commands, files := BuildAgentTask(AgentTaskInput{
		PrepareName:   "Prepare",
		PrepareScript: NodePrepareScript("", "", ""),
		RunScriptName: "run.js",
		RunScript:     "echo run",
		Steps: []AgentStep{
			{Name: "Implement", Type: AgentStepPrompt, Prompt: &prompt},
		},
		Usage: "The gh CLI is already installed. Use GITHUB_TOKEN.",
		Setups: []IntegrationSetup{
			{Name: "Set up Semaphore", Script: "echo install-sem-ai"},
		},
		Model: "google/gemini-3.7-flash",
		PromptCommand: func(promptName, model string) string {
			return "node run.js " + promptName + " " + model
		},
	})

	require.Len(t, commands, 3)
	assert.Equal(t, "Prepare", commands[0].Name)
	assert.Equal(t, LiveLogKindSetup, commands[0].Kind)
	assert.Equal(t, "Set up Semaphore", commands[1].Name)
	assert.Equal(t, LiveLogKindSetup, commands[1].Kind)
	assert.Equal(t, "Set up Semaphore", commands[1].Preview)
	assert.Contains(t, commands[1].Command, `source "$SUPERPLANE_TASK_DIR/setup/01-set-up-semaphore.sh"`)
	assert.Equal(t, "Implement", commands[2].Name)
	assert.Equal(t, "implement the change", commands[2].Preview)
	assert.Contains(t, commands[2].Command, `export PATH="$SUPERPLANE_TASK_DIR/bin:$PATH"`)

	assert.Equal(t, "echo install-sem-ai", requireBrokerFile(t, files, "setup/01-set-up-semaphore.sh").Content)
	assert.Contains(
		t,
		requireBrokerFile(t, files, "prompts/01-implement.txt").Content,
		"The gh CLI is already installed. Use GITHUB_TOKEN.\n\nimplement the change",
	)
}

func assertAgentStepMergesUsage(t *testing.T, command, inner string) {
	t.Helper()
	assert.Contains(t, command, inner)
	assert.Contains(t, command, `node "$SUPERPLANE_TASK_DIR/llm_usage.js" merge`)
}

func requireBrokerFile(t *testing.T, files []TaskFile, path string) TaskFile {
	t.Helper()
	for _, file := range files {
		if file.Path == path {
			return file
		}
	}
	t.Fatalf("missing task file %q", path)
	return TaskFile{}
}

func TestBuildAgentTaskFetchesSignedAttachments(t *testing.T) {
	t.Parallel()

	prompt := "See ![bug](https://app.example/api/v1/public/files/aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa?expires=1&sig=abc&sp_file=1)"
	commands, files := BuildAgentTask(AgentTaskInput{
		PrepareName:   "Prepare",
		PrepareScript: NodePrepareScript("", "", ""),
		RunScriptName: "run.js",
		RunScript:     "echo run",
		Steps: []AgentStep{
			{Name: "Implement", Type: AgentStepPrompt, Prompt: &prompt},
		},
		Model: "google/gemini-3.7-flash",
		PromptCommand: func(promptName, model string) string {
			return "node run.js " + promptName + " " + model
		},
	})

	require.Len(t, commands, 4)
	assert.Equal(t, "Fetch task attachments", commands[1].Name)
	assert.Contains(t, commands[1].Command, "fetch_task_attachments.sh")
	assert.Equal(t, "Process task attachments", commands[2].Name)
	assert.Contains(t, requireBrokerFile(t, files, "fetch_task_attachments.sh").Content, "attachments/manifest.json")
	assert.Contains(t, requireBrokerFile(t, files, "process_video_attachments.sh").Content, "extract bounded timestamped frames")
	assert.Contains(t, requireBrokerFile(t, files, "attachments/manifest.json").Content, "sp_file=1")
	promptFile := requireBrokerFile(t, files, "prompts/01-implement.txt").Content
	assert.Contains(t, promptFile, AttachmentAgentInstructions)
	assert.Contains(t, promptFile, "sp_file=1")
	assert.NotContains(t, promptFile, "get_artifact")
	assert.Equal(t, "Implement", commands[3].Name)
}

func TestMintDispatchForRunSuppliesEmptyAttachmentMetadata(t *testing.T) {
	t.Parallel()

	prompt := "Review the changes."
	steps := []AgentStep{{Name: "Review", Type: AgentStepPrompt, Prompt: &prompt}}
	dispatch, err := MintDispatchForRun(core.ExecutionContext{}, 60, steps)

	require.NoError(t, err)
	// Nil would let the task builder infer attachments from prompt text.
	assert.Equal(t, []TaskAttachment{}, dispatch.Attachments)
}

func TestResolveTaskAttachmentsUsesSuppliedMetadata(t *testing.T) {
	t.Setenv("BASE_URL", "https://app.example")
	key := []byte("test-signing-key")
	promptURL, err := blob.FileAccessURL(uuid.New(), time.Hour, key)
	require.NoError(t, err)
	authorizedID := uuid.New()
	authorizedURL, err := blob.FileAccessURL(authorizedID, time.Hour, key)
	require.NoError(t, err)
	authorized := TaskAttachment{
		ID:          authorizedID.String(),
		URL:         authorizedURL,
		Filename:    "notes.txt",
		ContentType: "text/plain",
		SizeBytes:   5,
		Checksum:    "test-checksum",
	}
	prompt := "Reference: " + promptURL
	steps := []AgentStep{{Name: "Review", Type: AgentStepPrompt, Prompt: &prompt}}

	assert.Empty(t, ResolveTaskAttachments(AgentTaskInput{Steps: steps, Attachments: []TaskAttachment{}}))
	assert.Empty(t, ResolveTaskAttachments(AgentTaskInput{Steps: steps, Attachments: []TaskAttachment{{}}}))

	commands, files := BuildAgentTask(AgentTaskInput{
		Steps:       steps,
		Attachments: []TaskAttachment{authorized, authorized},
		PromptCommand: func(_, _ string) string {
			return "true"
		},
	})
	var manifest AttachmentManifest
	require.NoError(t, json.Unmarshal([]byte(requireBrokerFile(t, files, "attachments/manifest.json").Content), &manifest))
	require.Len(t, manifest.Files, 1)
	assert.Equal(t, authorized.ID, manifest.Files[0].ID)
	assert.Equal(t, authorized.URL, manifest.Files[0].URL)
	assert.Equal(t, authorized.Filename, manifest.Files[0].Filename)
	assert.Equal(t, authorized.SizeBytes, manifest.Files[0].SizeBytes)
	assert.Equal(t, authorized.Checksum, manifest.Files[0].Checksum)
	assert.Contains(t, commands[1].Command, "fetch_task_attachments.sh")
}

func TestBuildAgentTaskProcessesVideoAttachments(t *testing.T) {
	t.Parallel()

	prompt := "See the clip"
	commands, files := BuildAgentTask(AgentTaskInput{
		PrepareName:   "Prepare",
		PrepareScript: NodePrepareScript("", "", ""),
		RunScriptName: "run.js",
		RunScript:     "echo run",
		Steps: []AgentStep{
			{Name: "Implement", Type: AgentStepPrompt, Prompt: &prompt},
		},
		Attachments: []TaskAttachment{{
			ID:          "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
			URL:         "https://app.example/api/v1/public/files/aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa?expires=1&sig=abc&sp_file=1",
			Filename:    "clip.mp4",
			ContentType: "video/mp4",
			SizeBytes:   1024,
			Checksum:    "abc",
		}},
		Model: "google/gemini-3.7-flash",
		PromptCommand: func(promptName, model string) string {
			return "node run.js " + promptName + " " + model
		},
	})

	require.Len(t, commands, 4)
	assert.Equal(t, "Fetch task attachments", commands[1].Name)
	assert.Equal(t, "Process task attachments", commands[2].Name)
	assert.Contains(t, commands[2].Command, "process_video_attachments.sh")
	assert.Contains(t, requireBrokerFile(t, files, "attachments/manifest.json").Content, `"kind": "video"`)
	assert.Contains(t, requireBrokerFile(t, files, "prompts/01-implement.txt").Content, AttachmentAgentInstructions)
	assert.Equal(t, "Implement", commands[3].Name)
}

func TestBuildAgentTaskMintsFileRefsInPromptFiles(t *testing.T) {
	t.Parallel()

	fileID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	original := "See ![bug](sp-file://" + fileID + ")"
	signed := "https://app.example/api/v1/public/files/" + fileID + "?expires=1&sig=abc&sp_file=1"
	dispatched, err := MintAgentStepFileRefs(
		[]AgentStep{{Name: "Implement", Type: AgentStepPrompt, Prompt: &original}},
		func(text string) (string, error) {
			return strings.ReplaceAll(text, "sp-file://"+fileID, signed), nil
		},
	)
	require.NoError(t, err)

	commands, files := BuildAgentTask(AgentTaskInput{
		PrepareName:     "Prepare",
		PrepareScript:   NodePrepareScript("", "", ""),
		RunScriptName:   "run.js",
		RunScript:       "echo run",
		Steps:           []AgentStep{{Name: "Implement", Type: AgentStepPrompt, Prompt: &original}},
		DispatchedSteps: dispatched,
		Attachments: []TaskAttachment{{
			ID:          fileID,
			URL:         signed,
			Filename:    "bug.png",
			ContentType: "image/png",
		}},
		Model: "google/gemini-3.7-flash",
		PromptCommand: func(promptName, model string) string {
			return "node run.js " + promptName + " " + model
		},
	})

	prompt := requireBrokerFile(t, files, "prompts/01-implement.txt").Content
	assert.Contains(t, prompt, signed)
	assert.Contains(t, prompt, AttachmentAgentInstructions)
	assert.NotContains(t, prompt, "$SUPERPLANE_TASK_DIR/attachments/01-bug.png")
	assert.NotContains(t, prompt, "get_artifact")
	assert.NotContains(t, prompt, "sp-file://")
	assert.Contains(t, requireBrokerFile(t, files, "attachments/manifest.json").Content, "sp_file=1")
	assert.Contains(t, requireBrokerFile(t, files, "attachments/manifest.json").Content, "01-bug.png")
	require.Len(t, commands, 4)
	assert.Equal(t, "Fetch task attachments", commands[1].Name)
	assert.Contains(t, commands[1].Command, "fetch_task_attachments.sh")
	assert.Equal(t, "Process task attachments", commands[2].Name)
	assert.Equal(t, "Implement", commands[3].Name)
	assert.Contains(t, commands[3].Preview, "sp-file://"+fileID)
	assert.NotContains(t, commands[3].Preview, "sp_file=1")
}

func TestBuildAgentTaskRewritesPlanningImagePaths(t *testing.T) {
	t.Parallel()

	fileID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	original := "See ![bug](sp-file://" + fileID + ")"
	signed := "https://app.example/api/v1/public/files/" + fileID + "?expires=1&sig=abc&sp_file=1"
	dispatched, err := MintAgentStepFileRefs(
		[]AgentStep{{Name: "Implement", Type: AgentStepPrompt, Prompt: &original}},
		func(text string) (string, error) {
			return strings.ReplaceAll(text, "sp-file://"+fileID, signed), nil
		},
	)
	require.NoError(t, err)

	_, files := BuildAgentTask(AgentTaskInput{
		PrepareName:     "Prepare",
		PrepareScript:   NodePrepareScript("", "", ""),
		RunScriptName:   "run.js",
		RunScript:       "echo run",
		Steps:           []AgentStep{{Name: "Implement", Type: AgentStepPrompt, Prompt: &original}},
		DispatchedSteps: dispatched,
		Attachments: []TaskAttachment{{
			ID:          fileID,
			URL:         signed,
			Filename:    "bug.png",
			ContentType: "image/png",
		}},
		InspectImages: true,
		Model:         "google/gemini-3.7-flash",
		PromptCommand: func(promptName, model string) string {
			return "node run.js " + promptName + " " + model
		},
	})

	prompt := requireBrokerFile(t, files, "prompts/01-implement.txt").Content
	assert.Contains(t, prompt, "$SUPERPLANE_TASK_DIR/attachments/01-bug.png")
	assert.Contains(t, prompt, "get_artifact")
	assert.Contains(t, prompt, AttachmentAgentInstructions)
	assert.NotContains(t, prompt, signed)
	assert.NotContains(t, prompt, "sp-file://")
}

func TestBuildAgentTaskPreviewOmitsDispatchOnlyImaginedLimit(t *testing.T) {
	t.Parallel()

	original := "Stop after 20 minutes. Token budget is 10000."
	steps := []AgentStep{{Name: "Implement", Type: AgentStepPrompt, Prompt: &original}}
	dispatched := appendImaginedLimitPrompt(steps)

	commands, files := BuildAgentTask(AgentTaskInput{
		PrepareName:     "Prepare",
		PrepareScript:   NodePrepareScript("", "", ""),
		RunScriptName:   "run.js",
		RunScript:       "echo run",
		Steps:           steps,
		DispatchedSteps: dispatched,
		Model:           "openai/gpt-6-astra",
		PromptCommand: func(promptName, model string) string {
			return "node run.js " + promptName + " " + model
		},
	})

	require.GreaterOrEqual(t, len(commands), 2)
	assert.Equal(t, original, commands[1].Preview)
	assert.NotContains(t, commands[1].Preview, FactoryImaginedLimitPrompt)
	promptFile := requireBrokerFile(t, files, "prompts/01-implement.txt").Content
	assert.Contains(t, promptFile, "Stop after 20 minutes.")
	assert.Contains(t, promptFile, "Token budget is 10000.")
	assert.Contains(t, promptFile, FactoryImaginedLimitPrompt)
	assert.Equal(t, original, *steps[0].Prompt)
}

func TestMintAgentStepFileRefsRewritesDescriptionAndSpec(t *testing.T) {
	t.Parallel()

	fileID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	description := "See ![shot.png](sp-file://" + fileID + ")"
	spec := "# Retry refunds\n\n![shot.png](sp-file://" + fileID + ")"
	original := description + "\n\nSpec:\n" + spec
	signed := "https://storage.googleapis.com/bucket/orgs/x/workspaces/y/tasks/z/" + fileID + "?sp_file=1"
	dispatched, err := MintAgentStepFileRefs(
		[]AgentStep{{Name: "Refine Task", Type: AgentStepPrompt, Prompt: &original}},
		func(text string) (string, error) {
			return strings.ReplaceAll(text, "sp-file://"+fileID, signed), nil
		},
	)
	require.NoError(t, err)
	require.NotNil(t, dispatched[0].Prompt)
	assert.Contains(t, original, "sp-file://"+fileID)
	assert.Contains(t, *dispatched[0].Prompt, signed)
	assert.NotContains(t, *dispatched[0].Prompt, "sp-file://")
}
