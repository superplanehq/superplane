package tasks

import (
	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

func NewCommand(options core.BindOptions) *cobra.Command {
	root := &cobra.Command{
		Use:   "tasks",
		Short: "Create, inspect, and manage tasks",
		Long: `Create, inspect, and manage tasks.

Commands that take --task use $` + TaskIDEnv + ` when --task is empty.
SuperPlane sets ` + TaskIDEnv + ` in each task run.`,
		Example: `Plan and start a draft in a workspace with Planning configured:
  superplane tasks message --task SP-42 --message "Write and publish the plan" --wait -o json
  superplane tasks questions --task SP-42 -o json
  superplane tasks answer --task SP-42 --survey SURVEY_ID --answer "Option A" -o json
  superplane tasks history --task SP-42 -o json
  superplane tasks artifacts list --task SP-42 -o json
  superplane tasks artifacts get --task SP-42 --id PLAN_ARTIFACT_ID
  superplane tasks models --task SP-42 -o json
  superplane tasks dispatch --task SP-42 --model MODEL_ID -o json

Answer questions only when survey is not null. Check for open questions again and read
the published plan before dispatch. A reply alone does not confirm publication.`,
		Aliases: []string{"task"},
	}

	var (
		taskListWorkspace  string
		taskListUser       string
		taskListAssignee   string
		taskListStates     []string
		taskListResults    []string
		taskListUnassigned bool
		taskListAll        bool
	)

	taskListCmd := &cobra.Command{
		Use:   "list",
		Short: "List tasks in a workspace",
		Long: `List tasks in a workspace.

--workspace is a workspace key or UUID. When omitted, the active workspace
from "superplane workspace active" is used.

--user accepts a user UUID or email. It returns tasks that user created
or is assigned to.
--assignee accepts a user UUID, email, or me. It returns assigned tasks only.
Do not combine --assignee with --user or --unassigned.
--state and --result accept the proto enum tokens (e.g. STATE_OPEN,
RESULT_COMPLETED) or short case-insensitive names (open, draft, closed /
completed, rejected, failed).

By default, only open tasks are shown. Pass --state all to see
draft, open, and closed tasks.

The list shows the first 100 matching tasks.
Use --user, --assignee, --state, --result, or --unassigned to narrow the list.
Pass --all to show every matching task.

Examples:
  superplane tasks list --workspace super --state open
  superplane tasks list --user alice@example.com --result failed
  superplane tasks list --assignee me
  superplane tasks list --unassigned
  superplane tasks list --state all
  superplane tasks list --all`,
		Args: cobra.NoArgs,
	}
	taskListCmd.Flags().StringVar(&taskListWorkspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	taskListCmd.Flags().StringVar(&taskListUser, "user", "", "filter by user UUID or email (creator or assignee)")
	taskListCmd.Flags().StringVar(&taskListAssignee, "assignee", "", "filter by assignee UUID, email, or me")
	taskListCmd.Flags().StringSliceVar(&taskListStates, "state", nil, "filter by task state (repeatable, e.g. open or STATE_OPEN); defaults to open when omitted; pass 'all' to include every state")
	taskListCmd.Flags().StringSliceVar(&taskListResults, "result", nil, "filter by task result (repeatable, e.g. completed or RESULT_COMPLETED)")
	taskListCmd.Flags().BoolVar(&taskListUnassigned, "unassigned", false, "only show tasks with no assignees")
	taskListCmd.Flags().BoolVar(&taskListAll, "all", false, "show every matching task")
	taskListCmd.MarkFlagsMutuallyExclusive("assignee", "user")
	taskListCmd.MarkFlagsMutuallyExclusive("assignee", "unassigned")
	list := &taskListCommand{
		workspace:  &taskListWorkspace,
		user:       &taskListUser,
		assignee:   &taskListAssignee,
		states:     &taskListStates,
		results:    &taskListResults,
		unassigned: &taskListUnassigned,
		all:        &taskListAll,
	}
	taskListCmd.Flags().StringArrayVar(&list.labels, "label", nil, "match any of these task label names (repeatable)")
	taskListCmd.Flags().BoolVar(&list.full, "full", false, "show state, result, and other details in text output")
	core.Bind(taskListCmd, list, options)

	var (
		taskDescribeWorkspace string
		taskDescribeTaskID    string
	)

	taskDescribeCmd := &cobra.Command{
		Use:   "describe",
		Short: "Show task details and links",
		Long: `Show task details and links. Pass --full to show assignees, comments, and events in text output.

--workspace is a workspace key or UUID. When omitted, the active workspace
from "superplane workspace active" is used. --task is the task number, key, or UUID
(for example 1823 or SUPER-1823).

Example:
  superplane tasks describe --workspace super --task 1823`,
		Args: cobra.NoArgs,
	}
	taskDescribeCmd.Flags().StringVar(&taskDescribeWorkspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(taskDescribeCmd, &taskDescribeTaskID)
	describe := &taskDescribeCommand{
		workspace: &taskDescribeWorkspace,
		taskID:    &taskDescribeTaskID,
	}
	taskDescribeCmd.Flags().BoolVar(&describe.full, "full", false, "show assignees, comments, and events in text output")
	core.Bind(taskDescribeCmd, describe, options)

	var (
		taskCreateWorkspace   string
		taskCreateTitle       string
		taskCreateDescription string
		taskCreateFile        string
		taskCreateAssignees   []string
	)

	taskCreateCmd := &cobra.Command{
		Use:   "create",
		Short: "Create a task",
		Long: `Create a task in draft state.

--workspace is a workspace key or UUID. When omitted, the active workspace
from "superplane workspace active" is used. --title is required.
--description sets the description inline; -f/--file reads it from a
file (or - for stdin) instead; the two are mutually exclusive.

--assignee accepts a user UUID or email and is repeatable. When omitted,
the task is assigned to the user running the command.

Examples:
  superplane tasks create --title "Ship the feature" --description "..."

  superplane tasks create \
    --title "Ship the feature" \
    -f ./description.md \
    --assignee alice@example.com \
    --assignee bob@example.com`,
		Args: cobra.NoArgs,
	}
	taskCreateCmd.Flags().StringVar(&taskCreateWorkspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	taskCreateCmd.Flags().StringVar(&taskCreateTitle, "title", "", "task title (required)")
	taskCreateCmd.Flags().StringVar(&taskCreateDescription, "description", "", "task description (inline)")
	taskCreateCmd.Flags().StringVarP(&taskCreateFile, "file", "f", "", "read description from file (or - for stdin)")
	taskCreateCmd.Flags().StringArrayVar(&taskCreateAssignees, "assignee", nil, "assignee user UUID or email (repeatable); defaults to the current user when omitted")
	create := &taskCreateCommand{
		workspace:   &taskCreateWorkspace,
		title:       &taskCreateTitle,
		description: &taskCreateDescription,
		file:        &taskCreateFile,
		assignees:   &taskCreateAssignees,
	}
	taskCreateCmd.Flags().StringArrayVar(&create.labels, "label", nil, "apply a task label by name (repeatable)")
	core.Bind(taskCreateCmd, create, options)

	var (
		taskDispatchWorkspace string
		taskDispatchTaskID    string
		taskDispatchLine      string
		taskDispatchModel     string
	)

	taskDispatchCmd := &cobra.Command{
		Use:   "dispatch",
		Short: "Start a task or resume its pending handoff",
		Long: `Start a task or resume its pending handoff.

--workspace is a workspace key or UUID. When omitted, the active workspace
from "superplane workspace active" is used. --task is the task number, key, or UUID
(for example 1823 or SUPER-1823).

A draft task moves to the open state on its first dispatch.
Use --line to select a line in a workspace with more than one line.
Omit --line to use the workspace's only line or the saved handoff line.
Use tasks models with the same task and line to find selectable AI model IDs.
Omit --model for Auto.
For planned tasks, check tasks questions for open questions and read the plan
with tasks artifacts list/get before dispatching.

Examples:
  superplane tasks dispatch --task 1934
  superplane tasks dispatch --task 1934 --model MODEL_ID`,
		Args: cobra.NoArgs,
	}
	taskDispatchCmd.Flags().StringVar(&taskDispatchWorkspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(taskDispatchCmd, &taskDispatchTaskID)
	taskDispatchCmd.Flags().StringVar(&taskDispatchLine, "line", "", taskLineFlagHelp)
	taskDispatchCmd.Flags().StringVar(&taskDispatchModel, "model", "", "model ID from tasks models (default: Auto)")
	core.Bind(taskDispatchCmd, &taskDispatchCommand{
		workspace: &taskDispatchWorkspace,
		taskID:    &taskDispatchTaskID,
		line:      &taskDispatchLine,
		model:     &taskDispatchModel,
	}, options)

	var (
		taskAssignWorkspace string
		taskAssignTaskID    string
		taskAssignAssignees []string
	)

	taskAssignCmd := &cobra.Command{
		Use:   "assign",
		Short: "Set a task's assignees",
		Long: `Set a task's assignees.

--workspace is a workspace key or UUID. When omitted, the active workspace
from "superplane workspace active" is used. --task is the task number, key, or UUID
(for example 1823 or SUPER-1823).

--assignee accepts a user UUID or email and is repeatable; at least one is
required. This command replaces the entire assignee list with the ones
given — it does not add to the existing list.

Example:
  superplane tasks assign --workspace super --task 1823 --assignee alice@example.com --assignee bob@example.com`,
		Args: cobra.NoArgs,
	}
	taskAssignCmd.Flags().StringVar(&taskAssignWorkspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(taskAssignCmd, &taskAssignTaskID)
	taskAssignCmd.Flags().StringArrayVar(&taskAssignAssignees, "assignee", nil, "assignee user UUID or email (repeatable, required); replaces the full assignee list")
	core.Bind(taskAssignCmd, &taskAssignCommand{
		workspace: &taskAssignWorkspace,
		taskID:    &taskAssignTaskID,
		assignees: &taskAssignAssignees,
	}, options)

	var (
		taskSuggestWorkspace string
		taskSuggestTaskID    string
		taskSuggestPaths     []string
	)

	taskSuggestCmd := &cobra.Command{
		Use:   "suggest-owners",
		Short: "List people who can own a task",
		Long: `List the people who can own a task.

--workspace is a workspace key or UUID. When omitted, the active workspace
from "superplane workspace active" is used. --task is the task number, key, or UUID
(for example 1823 or SUPER-1823).

--path is a repository path. Repeat it for each path the change touches.
SuperPlane uses the first 10 paths and ranks members who changed them.
Without --path, the command lists members only.

Example:
  superplane tasks suggest-owners --workspace super --task 1823 --path pkg/payments`,
		Args: cobra.NoArgs,
	}
	taskSuggestCmd.Flags().StringVar(&taskSuggestWorkspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(taskSuggestCmd, &taskSuggestTaskID)
	taskSuggestCmd.Flags().StringArrayVar(&taskSuggestPaths, "path", nil, "repository path (repeatable, at most 10)")
	core.Bind(taskSuggestCmd, &taskSuggestOwnersCommand{
		workspace: &taskSuggestWorkspace,
		taskID:    &taskSuggestTaskID,
		paths:     &taskSuggestPaths,
	}, options)

	var (
		taskCloseWorkspace string
		taskCloseTaskID    string
		taskCloseResult    string
	)

	taskCloseCmd := &cobra.Command{
		Use:   "close",
		Short: "Close a task",
		Long: `Close a task.

--workspace is a workspace key or UUID. When omitted, the active workspace
from "superplane workspace active" is used. --task is the task number, key, or UUID
(for example 1823 or SUPER-1823).

--result is completed, rejected, or failed. The default is completed.
A draft task can be rejected. An open task can be completed, rejected, or failed.

Example:
  superplane tasks close --workspace super --task 1823 --result rejected`,
		Args: cobra.NoArgs,
	}
	taskCloseCmd.Flags().StringVar(&taskCloseWorkspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(taskCloseCmd, &taskCloseTaskID)
	taskCloseCmd.Flags().StringVar(&taskCloseResult, "result", "completed", "completed, rejected, or failed")
	core.Bind(taskCloseCmd, &taskCloseCommand{
		workspace: &taskCloseWorkspace,
		taskID:    &taskCloseTaskID,
		result:    &taskCloseResult,
	}, options)

	artifactCmd := &cobra.Command{
		Use:     "artifacts",
		Short:   "Manage task artifacts",
		Aliases: []string{"artifact"},
	}

	var (
		artifactAddWorkspace string
		artifactAddTaskID    string
		artifactAddTypeName  string
		artifactAddTitle     string
		artifactAddBody      string
		artifactAddFile      string
		artifactAddURL       string
		artifactAddName      string
		artifactAddFileID    string
	)

	artifactAddCmd := &cobra.Command{
		Use:   "add",
		Short: "Attach an artifact to a task",
		Long: `Attach a typed artifact to a task.

--workspace is a workspace key or UUID. When omitted, the active workspace
from "superplane workspace active" is used. --task is the task number, key, or UUID.
--type is one of: markdown, branch, link, file.

For type file, -f is the file to upload (PNG, JPEG, WebP, WebM, or MP4).
If the upload succeeds but the attach fails, pass --file-id to attach that
file without a new upload.

Examples:
  superplane tasks artifacts list --workspace super --task 1823

  # Uses the active workspace
  superplane tasks artifacts add \
    --task 1823 \
    --type markdown \
    --title "PLAN.md" \
    -f ./PLAN.md

  superplane tasks artifacts add \
    --workspace super \
    --task 1823 \
    --type markdown \
    --title "PLAN.md" \
    -f ./PLAN.md

  superplane tasks artifacts add \
    --task 1823 \
    --type branch \
    --name feature/login

  superplane tasks artifacts add \
    --task 1823 \
    --type link \
    --url https://preview.example.com/pr-42 \
    --title Preview

  superplane tasks artifacts add \
    --task 1823 \
    --type file \
    --title "Login screen" \
    -f ./login.png`,
		Args: cobra.NoArgs,
	}
	artifactAddCmd.Flags().StringVar(&artifactAddWorkspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(artifactAddCmd, &artifactAddTaskID)
	artifactAddCmd.Flags().StringVar(&artifactAddTypeName, "type", "", "artifact type: markdown, branch, link, or file")
	artifactAddCmd.Flags().StringVar(&artifactAddTitle, "title", "", "artifact title")
	artifactAddCmd.Flags().StringVar(&artifactAddBody, "body", "", "markdown body (inline)")
	artifactAddCmd.Flags().StringVarP(&artifactAddFile, "file", "f", "", "markdown body file (or - for stdin), or the file to upload for type file")
	artifactAddCmd.Flags().StringVar(&artifactAddURL, "url", "", "artifact URL (required for link)")
	artifactAddCmd.Flags().StringVar(&artifactAddName, "name", "", "branch name (required for branch)")
	artifactAddCmd.Flags().StringVar(&artifactAddFileID, "file-id", "", "id of an uploaded file to attach (type file)")
	_ = artifactAddCmd.MarkFlagRequired("type")
	core.Bind(artifactAddCmd, &artifactAddCommand{
		workspace: &artifactAddWorkspace,
		taskID:    &artifactAddTaskID,
		typ:       &artifactAddTypeName,
		title:     &artifactAddTitle,
		body:      &artifactAddBody,
		file:      &artifactAddFile,
		url:       &artifactAddURL,
		name:      &artifactAddName,
		fileID:    &artifactAddFileID,
	}, options)

	var (
		artifactListWorkspace string
		artifactListTaskID    string
	)
	artifactListCmd := &cobra.Command{
		Use:   "list",
		Short: "List artifacts on a task",
		Long: `List artifacts on a task.

--workspace is a workspace key or UUID. When omitted, the active workspace
from "superplane workspace active" is used.

Example:
  superplane tasks artifacts list --workspace super --task 1823`,
		Args: cobra.NoArgs,
	}
	artifactListCmd.Flags().StringVar(&artifactListWorkspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(artifactListCmd, &artifactListTaskID)
	core.Bind(artifactListCmd, &artifactListCommand{
		workspace: &artifactListWorkspace,
		taskID:    &artifactListTaskID,
	}, options)

	var (
		artifactRemoveWorkspace string
		artifactRemoveTaskID    string
		artifactRemoveKey       string
		artifactRemoveTitle     string
	)
	artifactRemoveCmd := &cobra.Command{
		Use:   "remove",
		Short: "Remove one artifact from a task",
		Long: `Remove one artifact from a task.

--workspace is a workspace key or UUID. When omitted, the active workspace
from "superplane workspace active" is used. --task is the task number, key, or UUID
(for example 1823 or SUPER-1823).

Pass --key or --title. --key selects that artifact. --title selects the newest
artifact with that title and no key.

Example:
  superplane tasks artifacts remove --workspace super --task 1823 --title PLAN.md`,
		Args: cobra.NoArgs,
	}
	artifactRemoveCmd.Flags().StringVar(&artifactRemoveWorkspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(artifactRemoveCmd, &artifactRemoveTaskID)
	artifactRemoveCmd.Flags().StringVar(&artifactRemoveKey, "key", "", "artifact key")
	artifactRemoveCmd.Flags().StringVar(&artifactRemoveTitle, "title", "", "artifact title, when the artifact has no key")
	core.Bind(artifactRemoveCmd, &artifactRemoveCommand{
		workspace: &artifactRemoveWorkspace,
		taskID:    &artifactRemoveTaskID,
		key:       &artifactRemoveKey,
		title:     &artifactRemoveTitle,
	}, options)

	var (
		artifactGetWorkspace string
		artifactGetTaskID    string
		artifactGetID        string
		artifactGetKey       string
	)
	artifactGetCmd := &cobra.Command{
		Use:   "get",
		Short: "Show one artifact on a task",
		Long: `Show one artifact on a task. Markdown artifacts print their body.
Link and file artifacts print their URL.

Pass --id or --key.

Example:
  superplane tasks artifacts get --task 1823 --key plan`,
		Args: cobra.NoArgs,
	}
	artifactGetCmd.Flags().StringVar(&artifactGetWorkspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(artifactGetCmd, &artifactGetTaskID)
	artifactGetCmd.Flags().StringVar(&artifactGetID, "id", "", "artifact id")
	artifactGetCmd.Flags().StringVar(&artifactGetKey, "key", "", "artifact key")
	core.Bind(artifactGetCmd, &artifactGetCommand{
		workspace: &artifactGetWorkspace,
		taskID:    &artifactGetTaskID,
		id:        &artifactGetID,
		key:       &artifactGetKey,
	}, options)

	artifactCmd.AddCommand(artifactAddCmd)
	artifactCmd.AddCommand(artifactGetCmd)
	artifactCmd.AddCommand(artifactListCmd)
	artifactCmd.AddCommand(artifactRemoveCmd)

	root.AddCommand(newChecksCommand(options))

	root.AddCommand(taskListCmd)
	root.AddCommand(taskDescribeCmd)
	root.AddCommand(taskCreateCmd)
	root.AddCommand(taskDispatchCmd)
	root.AddCommand(newTaskModelsCommand(options))
	root.AddCommand(newPlanningCommands(options)...)
	root.AddCommand(taskAssignCmd)
	root.AddCommand(newTaskLabelsCommand(options))
	root.AddCommand(taskSuggestCmd)
	root.AddCommand(taskCloseCmd)
	root.AddCommand(artifactCmd)

	return root
}

func bindTaskIDFlag(cmd *cobra.Command, dest *string) {
	cmd.Flags().StringVar(dest, "task", "", "task number, key, or UUID (for example 1823 or SUPER-1823; default: $"+TaskIDEnv+")")
}
