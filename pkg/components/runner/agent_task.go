package runner

import (
	"embed"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"github.com/superplanehq/superplane/pkg/blob"
)

//go:embed fetch_task_attachments.sh process_video_attachments.sh
var attachmentSetupScripts embed.FS

//go:embed tool_execution_protocol.md
var toolExecutionProtocol string

type AgentPromptCommand func(promptName, model string) string

type AgentTaskInput struct {
	PrepareName      string
	PrepareScript    string
	RunScriptName    string
	RunScript        string
	WorkingDirectory string
	Steps            []AgentStep
	// DispatchedSteps, when set to the same length as Steps, supply minted
	// prompt/command text for task files. Preview text stays on Steps.
	DispatchedSteps []AgentStep
	Usage           string
	Setups          []IntegrationSetup
	Model           string
	PromptCommand   AgentPromptCommand
	// Attachments is authoritative when non-nil, including an empty slice.
	// Only nil permits the legacy fallback to URLs in step text.
	Attachments   []TaskAttachment
	InspectImages bool
}

type TaskAttachment struct {
	ID          string
	URL         string
	Filename    string
	ContentType string
	SizeBytes   int64
	Checksum    string
	Kind        string
}

func BuildAgentTask(input AgentTaskInput) (commands []TaskCommand, files []TaskFile) {
	files = []TaskFile{
		RunnerCredentialFile(),
		LLMUsageTaskFile(),
		TurnTelemetryTaskFile(),
		ActivityStreamTaskFile(),
		TaskChatFinalReplyTaskFile(),
		{Path: "prepare.sh", Content: input.PrepareScript, Mode: "0644"},
	}

	if input.RunScriptName != "" {
		files = append(files, TaskFile{Path: input.RunScriptName, Content: input.RunScript, Mode: "0644"})
	}

	setupCommands, setupFiles := BuildIntegrationSetupCommands(input.Setups)
	files = append(files, setupFiles...)

	attachments := ResolveTaskAttachments(input)
	commands = make([]TaskCommand, 0, len(input.Steps)+len(setupCommands)+1)
	commands = append(commands, TaskCommand{
		Name:    input.PrepareName,
		Command: WithTaskBinOnPath(`source "$SUPERPLANE_TASK_DIR/prepare.sh"`),
		Kind:    LiveLogKindSetup,
	})
	attachmentFiles, attachmentCommands := AttachmentSetup(attachments)
	files = append(files, attachmentFiles...)
	commands = append(commands, attachmentCommands...)
	commands = append(commands, setupCommands...)

	for i, step := range input.Steps {
		file, command := buildAgentStep(i+1, step, AgentStepForDispatch(input.Steps, input.DispatchedSteps, i), input.WorkingDirectory, input.Usage, input.Model, input.PromptCommand, attachments, input.InspectImages)
		files = append(files, file)
		commands = append(commands, command)
	}
	return commands, AppendJavaScriptSDK(input.Steps, files)
}

func AgentStepsForDispatch(original, dispatched []AgentStep) []AgentStep {
	if len(dispatched) == len(original) {
		return dispatched
	}
	return original
}

func AgentStepForDispatch(original, dispatched []AgentStep, i int) AgentStep {
	if i >= 0 && i < len(dispatched) && len(dispatched) == len(original) {
		return dispatched[i]
	}
	return original[i]
}

func ApplyIntegrationUsage(prompt, usage string) string {
	usage = strings.TrimSpace(usage)
	if usage == "" {
		return prompt
	}
	if strings.TrimSpace(prompt) == "" {
		return usage
	}
	return usage + "\n\n" + prompt
}

// Agents often run commands in "bash -lc", which resets PATH from the profile.
// Bash reads BASH_ENV after the profile, so task_path.sh puts bin back.
func WithTaskBinOnPath(command string) string {
	return `export PATH="$SUPERPLANE_TASK_DIR/bin:$PATH"
if [ -f "$SUPERPLANE_TASK_DIR/task_path.sh" ]; then export BASH_ENV="$SUPERPLANE_TASK_DIR/task_path.sh"; fi
` + command
}

func BuildIntegrationSetupCommands(setups []IntegrationSetup) (commands []TaskCommand, files []TaskFile) {
	for i, setup := range setups {
		if strings.TrimSpace(setup.Script) == "" {
			continue
		}
		name := strings.TrimSpace(setup.Name)
		if name == "" {
			name = "Set up integration"
		}
		scriptName := AgentStepSlug(i+1, name) + ".sh"
		path := "setup/" + scriptName
		files = append(files, TaskFile{
			Path:    path,
			Content: setup.Script,
			Mode:    "0644",
		})
		commands = append(commands, TaskCommand{
			Name:         name,
			Command:      WrapAgentStepCommand(fmt.Sprintf(`source "$SUPERPLANE_TASK_DIR/%s"`, path)),
			Kind:         LiveLogKindSetup,
			Preview:      LiveLogText(name),
			CheckoutOnly: setup.CheckoutOnly,
		})
	}
	return commands, files
}

func buildAgentStep(stepNumber int, original, dispatched AgentStep, nodeWorkingDirectory, usage, model string, promptCommand AgentPromptCommand, attachments []TaskAttachment, inspectImages bool) (TaskFile, TaskCommand) {
	stepSlug := AgentStepSlug(stepNumber, original.Name)
	workingDirectory := EffectiveWorkingDirectory(nodeWorkingDirectory, original.WorkingDirectory)
	switch NormalizeAgentStepType(original.Type) {
	case AgentStepJavaScript:
		return BuildJavaScriptStep(stepNumber, original, dispatched, nodeWorkingDirectory)
	case AgentStepBash:
		command := stringPtrValue(original.Command)
		scriptName := stepSlug + ".sh"
		return TaskFile{
			Path:    "steps/" + scriptName,
			Content: stringPtrValue(dispatched.Command),
			Mode:    "0644",
		}, TaskCommand{
			Name:    AgentStepLabel(original.Name, scriptName),
			Command: WrapAgentStepCommand(WrapCommandInWorkingDirectory(workingDirectory, fmt.Sprintf(`source "$SUPERPLANE_TASK_DIR/steps/%s"`, scriptName))),
			Kind:    LiveLogKindBash,
			Preview: LiveLogText(command),
		}
	default:
		prompt := stringPtrValue(original.Prompt)
		promptName := stepSlug + ".txt"
		return TaskFile{
			Path:    "prompts/" + promptName,
			Content: FormatAgentPrompt(stringPtrValue(dispatched.Prompt), usage, attachments, inspectImages),
			Mode:    "0644",
		}, TaskCommand{
			Name:    AgentStepLabel(original.Name, promptName),
			Command: WrapAgentStepCommand(WrapPromptCommandInWorkingDirectory(workingDirectory, promptCommand(promptName, model))),
			Kind:    LiveLogKindPrompt,
			Preview: LiveLogText(prompt),
		}
	}
}

func stringPtrValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// EffectiveWorkingDirectory returns the per-step directory when set,
// otherwise the node working directory. Each broker command starts a new
// shell, so steps must cd even when they do not set a per-step directory.
func EffectiveWorkingDirectory(nodeDir, stepDir string) string {
	if dir := strings.TrimSpace(stepDir); dir != "" {
		return dir
	}
	return strings.TrimSpace(nodeDir)
}

// WrapCommandInWorkingDirectory prefixes command so it runs in dir.
// Relative dirs are resolved from the task launch directory recorded in
// prepare.sh, so a later `cd` in another step cannot nest or miss the clone.
// A failed cd stops the step. The exit alias in the runner shell returns
// from this command, so later lines, including the agent, do not run.
func WrapCommandInWorkingDirectory(dir, command string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return command
	}
	if filepath.IsAbs(dir) {
		return "cd " + ShellSingleQuote(dir) + " || exit 1\n" + command
	}
	return `_sp_root=$(cat "$SUPERPLANE_TASK_DIR/task_cwd")
cd "$_sp_root"/` + ShellSingleQuote(dir) + ` || exit 1
` + command
}

// WrapPromptCommandInWorkingDirectory cds into dir, then copies workspace
// skills into that directory before it runs the prompt command. Claude, Codex,
// and OpenCode load SKILL.md from the working directory, not from the task dir.
func WrapPromptCommandInWorkingDirectory(dir, command string) string {
	return WrapCommandInWorkingDirectory(dir, InstallWorkspaceSkillFilesCommand()+command)
}

// InstallWorkspaceSkillFilesCommand copies attached SKILL.md files from the
// task dir into the current working directory. A skill directory that already
// exists in the project is left unchanged so workspace skills cannot replace
// or later commit over project-owned instructions.
func InstallWorkspaceSkillFilesCommand() string {
	return `_sp_install_workspace_skills() {
  _sp_src=$1
  _sp_dest=$2
  if [ ! -d "$_sp_src" ]; then
    return 0
  fi
  mkdir -p "$_sp_dest"
  for _sp_skill in "$_sp_src"/*; do
    [ -d "$_sp_skill" ] || continue
    _sp_name=$(basename "$_sp_skill")
    if [ -e "$_sp_dest/$_sp_name" ]; then
      continue
    fi
    cp -a "$_sp_skill" "$_sp_dest/$_sp_name"
    if [ -d .git ]; then
      mkdir -p .git/info
      _sp_pattern="$_sp_dest/$_sp_name/"
      if [ ! -f .git/info/exclude ] || ! grep -qxF "$_sp_pattern" .git/info/exclude; then
        printf '%s\n' "$_sp_pattern" >> .git/info/exclude
      fi
    fi
  done
}
_sp_install_workspace_skills "$SUPERPLANE_TASK_DIR/.claude/skills" .claude/skills
_sp_install_workspace_skills "$SUPERPLANE_TASK_DIR/.agents/skills" .agents/skills
`
}

// WrapAgentStepCommand runs command, then merges accumulated LLM usage into
// SUPERPLANE_RESULT_FILE even when command exits non-zero.
func WrapAgentStepCommand(command string) string {
	return `_sp_status=0
_sp_merge_llm_usage() {
  node "$SUPERPLANE_TASK_DIR/llm_usage.js" merge || true
}
trap '_sp_merge_llm_usage' EXIT
trap 'exit 143' TERM
trap 'exit 130' INT
{
` + WithTaskBinOnPath(command) + `
} || _sp_status=$?
_sp_merge_llm_usage
trap - EXIT TERM INT
if [ "$_sp_status" -ne 0 ]; then
  return "$_sp_status" 2>/dev/null || exit "$_sp_status"
fi`
}

func NodePrepareScript(cliName, cliMissingMessage string, workdir string) string {
	var prepare string
	prepare += "set -euo pipefail\n"
	prepare += ": \"${SUPERPLANE_TASK_DIR:?SUPERPLANE_TASK_DIR is required}\"\n"
	if cliName != "" {
		prepare += "if ! command -v " + cliName + " >/dev/null 2>&1; then\n"
		prepare += "  echo " + ShellSingleQuote(cliMissingMessage) + " >&2\n"
		prepare += "  return 127\n"
		prepare += "fi\n"
	}
	prepare += "if ! command -v node >/dev/null 2>&1; then\n"
	prepare += "  echo \"node not found on PATH; required to run prompt steps\" >&2\n"
	prepare += "  return 127\n"
	prepare += "fi\n"
	prepare += "printf '0\\n' >\"$SUPERPLANE_TASK_DIR/prompt_count\"\n"
	prepare += "pwd -P >\"$SUPERPLANE_TASK_DIR/task_cwd\"\n"
	if workdir != "" {
		prepare += "cd " + ShellSingleQuote(workdir) + "\n"
	}
	prepare += "echo \"Agent ready\"\n"
	if cliName != "" {
		prepare += "echo \"" + cliName + "=$(" + cliName + " --version 2>/dev/null | head -n1)\"\n"
	}
	prepare += "echo \"node=$(node --version 2>/dev/null)\"\n"
	prepare += "echo \"cwd=$(pwd -P)\"\n"
	return prepare
}

func CollectTaskAttachmentsFromSteps(steps []AgentStep) []TaskAttachment {
	texts := make([]string, 0, len(steps)*2)
	for _, step := range steps {
		if step.Prompt != nil {
			texts = append(texts, *step.Prompt)
		}
		if step.Command != nil {
			texts = append(texts, *step.Command)
		}
	}
	return CollectTaskAttachments(texts...)
}

func CollectTaskAttachments(texts ...string) []TaskAttachment {
	seen := map[string]struct{}{}
	var attachments []TaskAttachment
	for _, text := range texts {
		for _, raw := range blob.SignedFileURLs(text) {
			if _, exists := seen[raw]; exists {
				continue
			}
			seen[raw] = struct{}{}
			attachments = append(attachments, TaskAttachment{
				URL:      raw,
				Filename: scrapeAttachmentFilename(raw),
			})
		}
	}
	return uniqueTaskAttachments(append(attachments, HostedVideoAttachments(texts...)...))
}

func AttachmentSetup(attachments []TaskAttachment) (files []TaskFile, commands []TaskCommand) {
	if len(attachments) == 0 {
		return nil, nil
	}
	files = append(AttachmentSetupFiles(), TaskFile{
		Path:    AttachmentManifestPath,
		Content: AttachmentManifestJSON(attachments),
		Mode:    "0644",
	})
	if fetch := AttachmentFetchCommand(attachments); fetch != nil {
		commands = append(commands, *fetch)
	}
	commands = append(commands, VideoAttachmentCommand())
	return files, commands
}

func AttachmentFetchCommand(attachments []TaskAttachment) *TaskCommand {
	if len(attachments) == 0 {
		return nil
	}
	return &TaskCommand{
		Name:    "Fetch task attachments",
		Command: WithTaskBinOnPath(`bash "$SUPERPLANE_TASK_DIR/fetch_task_attachments.sh"`),
		Kind:    LiveLogKindSetup,
		Preview: LiveLogText("Download task files"),
	}
}

func AttachmentSetupFiles() []TaskFile {
	fetch, err := attachmentSetupScripts.ReadFile("fetch_task_attachments.sh")
	if err != nil {
		panic(err)
	}
	process, err := attachmentSetupScripts.ReadFile("process_video_attachments.sh")
	if err != nil {
		panic(err)
	}
	return []TaskFile{
		{Path: AttachmentFetchScriptPath, Content: string(fetch), Mode: "0755"},
		{Path: AttachmentProcessScriptPath, Content: string(process), Mode: "0755"},
	}
}

func AppendAttachmentSetupFiles(files []TaskFile) []TaskFile {
	for _, file := range files {
		if file.Path == AttachmentFetchScriptPath {
			return files
		}
	}
	return append(files, AttachmentSetupFiles()...)
}

func VideoAttachmentCommand() TaskCommand {
	return TaskCommand{
		Name:    "Process task attachments",
		Command: WithTaskBinOnPath(`bash "$SUPERPLANE_TASK_DIR/process_video_attachments.sh"`),
		Kind:    LiveLogKindSetup,
		Preview: LiveLogText("Index images and process video and audio files"),
	}
}

func VideoAttachmentCommands() []TaskCommand {
	return []TaskCommand{VideoAttachmentCommand()}
}

func scrapeAttachmentFilename(raw string) string {
	parsed, err := url.Parse(raw)
	base := "file"
	if err == nil {
		if name := path.Base(parsed.Path); name != "" && name != "." && name != "/" {
			base = name
		}
	}
	return sanitizeAttachmentName(base)
}

func attachmentFilename(raw string, index int) string {
	return fmt.Sprintf("%02d-%s", index, scrapeAttachmentFilename(raw))
}
