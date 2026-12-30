/** Authoring types for the bundled JavaScript SDK. Inputs use runner tool field names. */
declare module "@superplane/sdk" {
  export interface ReviewStatus {
    stage: "collect" | "verify" | "publish" | "idle";
    state: "running" | "completed" | "failed" | "idle";
    operation_id?: string;
    error?: string;
    head?: string;
    candidates?: number;
    new_findings?: number;
    fixes?: number;
  }
  export type TaskState = "draft" | "open" | "closed";
  export type TaskResult = "completed" | "rejected" | "failed" | "archived";
  export type ArtifactType = "markdown" | "link" | "file";
  export type ErrorCode =
    | "invalid_input"
    | "unauthorized"
    | "forbidden"
    | "not_found"
    | "conflict"
    | "rate_limited"
    | "provider_error"
    | "unavailable"
    | "timeout";

  export class SuperPlaneError extends Error {
    constructor(
      code: ErrorCode,
      message: string,
      options?: { status?: number; cause?: unknown },
    );
    code: ErrorCode;
    /** True for rate limits, availability failures, and timeouts. Calls do not retry automatically. */
    retryable: boolean;
    status?: number;
  }

  export interface TaskLabel {
    id: string;
    name: string;
  }

  export interface Task {
    id: string;
    key: string;
    title: string;
    state: TaskState;
    /** Present when the organization enables task labels. */
    labels?: TaskLabel[];
    result?: TaskResult;
    url: string;
    origin?: { url: string; label?: string };
  }

  export interface TaskDetails extends Task {
    description: string;
    stage?: { key: string; name?: string };
    next_stage?: { key: string; name?: string };
    previous_stage?: { key: string; name?: string };
    pull_requests: (PullRequest & { head_sha?: string })[];
  }

  /** Pass exactly one selector. Repository is used only with a PR number. */
  export type TaskSelector =
    | { task: string }
    | { pull_request: string }
    | { number: number; repository?: string }
    | { commit: string }
    | { origin: string };
  export type MoveTaskInput = { task?: string } & (
    | { stage: string; next?: never; previous?: never }
    | { next: true; stage?: never; previous?: never }
    | { previous: true; stage?: never; next?: never }
  );

  export interface Member {
    user_id: string;
    name: string;
    email: string;
    github_login: string;
    roles: string[];
    open_tasks: number;
  }

  export interface CodeOwner extends Omit<Member, "email"> {
    commits: number;
    last_commit_at: string;
    paths: string[];
    score: number;
  }

  export interface Check {
    /** A stable identifier. A check with the same key is replaced. */
    key: string;
    name: string;
    score: number;
    max_score: number;
    level: "positive" | "caution" | "critical";
    reason: string;
  }

  export interface Artifact {
    id: string;
    key: string;
    type: ArtifactType;
    title: string;
    created_at: string;
    url?: string;
    body?: string;
    public_url?: string;
    content_type?: string;
    size_bytes?: number;
  }

  export type AddArtifactInput = {
    /** The label shown on the task. Files default to their filename. */
    title?: string;
    /** Optional stable identifier. Replaces an artifact with the same key. */
    key?: string;
  } & (
    | { type: "markdown"; /** Markdown content. */ body: string }
    | { type: "link"; /** An HTTP or HTTPS URL. */ url: string }
    | {
        type: "file";
        /** PNG, JPEG, WebP, WebM, or MP4 path relative to SUPERPLANE_TASK_DIR. Maximum 100 MiB. */
        path: string;
        /** Image path for a video poster. Existing model inspection requirements apply. */
        posterPath?: string;
      }
  );

  export interface AddedArtifact {
    artifact_id: string;
    type: ArtifactType;
    title: string;
    key: string;
    url?: string;
    file_id?: string;
    filename?: string;
    content_type?: string;
    size_bytes?: number;
    public_url?: string;
    markdown?: string;
    poster_file_id?: string;
  }

  export interface LocalFileMetadata {
    path: string;
    filename: string;
    mimeType: string;
    sizeBytes: number;
    sha256: string;
  }

  export type LocalArtifact =
    | LocalFileMetadata
    | {
        content: {
          type: string;
          text?: string;
          data?: string;
          mimeType?: string;
        }[];
        structuredContent: LocalFileMetadata;
      };

  export interface PullRequest {
    id: string;
    repository: string;
    number: number;
    url: string;
    title: string;
    state: string;
  }

  export interface LinkedPullRequestInput {
    /** Omit when the run identifies the PR or the task has exactly one linked GitHub PR. */
    pull_request_id?: string;
  }

  export interface Reviewer {
    id: number;
    login: string;
    reason?: string;
  }

  /** Uses the current run credentials and permissions. No token or installation is required. */
  export class SuperPlane {
    constructor();
    members: {
      /** List workspace members, roles, GitHub logins, and open task counts. */
      list(): Promise<{ members: Member[] }>;
    };
    tasks: {
      /** Find tasks in this workspace. Limit is 1–100; the default is 100. */
      list(input?: {
        state?: TaskState | TaskState[];
        /** Match any of these workspace label names. */
        labels?: string[];
        limit?: number;
      }): Promise<{ tasks: Task[] }>;
      /** Search the workspace catalog. Limit is 1–100. */
      listLabels(input?: {
        search?: string;
        limit?: number;
        offset?: number;
      }): Promise<{ labels: TaskLabel[]; total: number }>;
      /** Pass label names. Only workspace runs must specify a task that their automation created. */
      updateLabels(input: { task?: string } & (
        | { add: string[]; remove?: string[] }
        | { add?: string[]; remove: string[] }
      )): Promise<{
        id: string;
        key: string;
        labels: TaskLabel[];
        added: TaskLabel[];
        removed: TaskLabel[];
      }>;
      /** Find one task by its key, ID, origin, PR, or commit. */
      get(input: TaskSelector): Promise<TaskDetails>;
      /** Read this run's task. Returns null when the run has no task. */
      getCurrent(): Promise<TaskDetails | null>;
      /** Create a task. An existing task with the same origin returns created: false. */
      create(input: {
        title: string;
        description?: string;
        origin?: string;
        labels?: string[];
      }): Promise<Task & { created: boolean }>;
      /** Import a GitHub or Bitbucket PR into Verify. Workspace runs only. */
      importPullRequest(input: {
        pull_request_url: string;
        line_id: string;
        owner_from_pr?: boolean;
      }): Promise<Task & { created: boolean }>;
      /** Close this run's task. The default result is completed. */
      close(input?: { task?: never; result?: Exclude<TaskResult, "archived"> }): Promise<Task>;
      /** From a workspace run, archive an idle task that this automation created. */
      close(input: { task: string; result?: "archived" }): Promise<Task>;
      /** Move a task to a stage, next stage, or previous stage. Workspace runs must supply task. */
      move(
        input: MoveTaskInput,
      ): Promise<
        Task & { from_stage: string; stage: string; changed: boolean }
      >;
      /** Link this workspace run to an eligible waiting task. Attach before moving it. */
      attach(input: { task: string }): Promise<TaskDetails>;
      /** Rank code owners for up to 10 repository-relative paths. Task runs only. */
      suggestOwner(input?: { paths?: string[] }): Promise<{
        paths: string[];
        current_owners: Member[];
        code_owners: CodeOwner[];
        members: Member[];
        history_note?: string;
      }>;
      /** Assign a member by user ID or GitHub login. Task runs only. */
      assignOwner(input: {
        user: string;
        reason?: string;
        only_if_unassigned?: boolean;
      }): Promise<
        | { status: "assigned"; owner: Member }
        | { status: "kept"; owners: Member[] }
      >;
    };
    review: {
      collect(): Promise<ReviewStatus>;
      verify(): Promise<ReviewStatus>;
      status(): Promise<ReviewStatus>;
    };
    checks: {
      /** Read task checks. Defaults to SUPERPLANE_TASK_ID. */
      list(input?: { task?: string }): Promise<{ checks: Check[] }>;
      /** Add or replace up to 20 checks on this run's task. */
      add(input: { checks: Check[] }): Promise<{ checks: Check[] }>;
      /** Remove up to 20 checks created through runner tools. */
      remove(input: { keys: string[] }): Promise<{ removed: string[] }>;
    };
    artifacts: {
      /** List artifacts on this run's task, optionally filtered by type. */
      list(input?: { type?: ArtifactType }): Promise<{ artifacts: Artifact[] }>;
      /** Read a stored artifact. Pass exactly one of id or key. */
      get(input: { id: string } | { key: string }): Promise<Artifact>;
      /** Read a local task file. Reading an image here does not count as model inspection. */
      get(input: { path: string }): Promise<LocalArtifact>;
      /** Save Markdown, a link, or a file on this run's task. Requires a task run. */
      add(input: AddArtifactInput): Promise<AddedArtifact>;
      /** Remove an artifact from this run's task by key or title. */
      remove(
        input:
          | { key: string; title?: string }
          | { title: string; key?: string },
      ): Promise<{ id: string; title: string }>;
    };
    pullRequests: {
      /** List pull requests linked to this run's task. */
      list(): Promise<{ pull_requests: PullRequest[] }>;
      /** Commit remaining changes with sign-off, push, then open or update the PR. */
      open(input: {
        title: string;
        body?: string;
        base?: string;
        draft?: boolean;
        directory?: string;
      }): Promise<PullRequest>;
      /** Find eligible human reviewers. Requires an explicit github_pull_request_tools grant. */
      listReviewCandidates(
        input?: LinkedPullRequestInput,
      ): Promise<{ candidates: Reviewer[]; head_sha: string; state: string }>;
      /** Request missing reviewers. Requires an explicit GitHub grant. */
      ensureReviewers(
        input: LinkedPullRequestInput & {
          reviewers: Reviewer[];
          expected_head_sha?: string;
        },
      ): Promise<{
        status: string;
        reason: string;
        head_sha: string;
        requested: Reviewer[];
        already_covered: Reviewer[];
      }>;
      /** Add a Markdown conversation comment. Requires an explicit GitHub grant. */
      addComment(
        input: LinkedPullRequestInput & { body: string },
      ): Promise<{ id: number; url: string }>;
      /** Close without merging. Requires an explicit GitHub grant. */
      close(
        input?: LinkedPullRequestInput,
      ): Promise<{ state: string; changed: boolean }>;
      /** Merge the expected head commit. Existing Factory checks, GitHub rules, and grants apply. */
      merge(
        input: LinkedPullRequestInput & {
          method: "merge" | "squash" | "rebase";
          expected_head_sha: string;
        },
      ): Promise<{ merged: boolean; sha: string }>;
    };
  }

  /** Ready-to-use client with the current run credentials and permissions. */
  const superplane: SuperPlane;
  export default superplane;
}
