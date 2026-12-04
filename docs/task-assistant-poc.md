# Task assistant POC

## Objective

Give each task one persistent assistant conversation. The assistant follows the
task across columns. Later milestones let it delegate work to existing
automations and request revisions to existing deliverables.

## Decisions

- Keep `codex/custom-automation-chat` and draft PR #9525 intact.
- Build this approach on `codex/task-assistant-poc`, from main `a107864f8`.
- Stop after each completed milestone for the user to test it.
- Columns retain their existing triggers and explicit auto-advance settings.
- The conversation persists; its runner can stop while idle and resume later.
- Use a general task-assistant prompt, without required planning artifacts or checks.
- Reuse internal runner MCP access to tasks, artifacts, checks, and permitted PR tools.
- Automation discovery, task run inspection, and custom task invocation use the internal MCP catalog.
- Instructions for a delegated run must not modify the saved automation.
- Revision runs must update the existing deliverable and keep the task in its current column.

## Milestones

1. **Persistent task assistant.** One conversation is available from task creation.
   Reuse message storage, runner continuation, attachments, and internal MCP tools.
   Test discussion, reload, idle restart, and column changes without losing history.
2. **Automation awareness.** Discover automation definitions and inspect run status/history.
   Test questions about available automations and completed work without starting runs.
3. **Delegation.** Start one automation with task context and per-run instructions.
   Test correct selection, unchanged saved configuration, and unchanged task column.
4. **Run lifecycle.** Return completion/failure to the assistant and stop delegated work.
   Test unsolicited result reporting after completion and a user-requested stop.
5. **Revision.** Supply previous output, feedback, and the existing PR/branch to a new run.
   Test article revision from Review: same PR, same column, unchanged illustrations.
6. **Coordination.** Support parallel and sequential delegation with explicit dependencies.
   Test writer plus illustrator, then a correction followed by another review.

## Marketing acceptance scenario

A task starts with a feature description and screenshots. Strategy produces
marketing angles. The user requests revisions, chooses an angle, and approves a
Markdown brief. Production writes an article and creates illustrations. Review
requests text changes through the same assistant. The writer updates the same PR.

## Milestone 1 scope

- Persistent task-level chat, independent of planning and column transitions.
- General assistant instructions and existing task/artifact access.
- Reuse the planning conversation UI and execution infrastructure where safe.
- Preserve normal planning and column automation behavior.
- No automation discovery, invocation, stopping, or completion notifications yet.
- Do not automatically run costly analysis merely because a task popup opens.

## Progress and handoff

- 2026-11-26: Milestone 1 is complete and ready for user testing.
- User approved restoring the original chat migration. Dev and test databases
  now contain the restored migration and the new task-assistant session migration.
  Both had also skipped main migration `20261123191826`; its original SQL was
  applied after confirming the missing column. No databases were dropped.
- The original branch and draft PR remain unchanged. POC changes are uncommitted
  on `codex/task-assistant-poc`.
- Added a separate `task_assistant` session kind. The chat is visible immediately;
  the first message creates its session and starts its runner. Opening a task
  does not start compute. The shared assistant automation uses the workspace's
  default agent configuration when it is first created.
- Reused stored messages, idle restart, runner activity, attachments, and internal
  task/artifact MCP access. Planning-only tools remain restricted to planning.
- Added Chat/Timeline task views. The assistant has no required plan or scores.
  Task movement and existing automation decisions remain in Timeline.
- Backend regressions passed: 125 tests, including active task transition,
  restart with saved history, task expression context, and endpoint authorization.
- UI regressions passed: 18 tests. UI lint remains within the existing budget.
- Live test passed on task NEWWO-93 in Verify: first message, task/artifact tools,
  attachment inspection, reload, follow-up, Timeline separation, and idle restart.
  Session `dfec56be-5c01-45dc-9d6e-d8b7a0eda081` retained both runner histories.
- Provider suite initially had a timing-sensitive Codex credential-rotation
  failure. Isolated runs passed on unchanged main and POC (9 tests each).
  The final provider rerun passed: 297 tests, with one optional pinned-OpenCode
  dependency check skipped because the app container lacks that worker dependency.
- Backend and UI builds, Go lint, UI lint, protobuf numbering, and diff checks passed.
- Local health, tunnel health, and the tunneled UI entrypoint returned HTTP 200.
- The user tested milestone 1 and authorized automation tools on 2026-11-26.

## Milestone 1 manual test

1. Open any active task. Chat is available even before its first assistant run.
2. Send a message with a decision to remember. Ask about attached artifacts.
3. Reload, then ask a follow-up. The same conversation must remain.
4. Use Timeline for normal task movement. Return to Chat after moving columns.
5. Leave the chat idle for five minutes, then send another message. The runner
   restarts, but the conversation and prior decisions remain.

Verified example: https://dev.efodconsulting.com/demo/workspaces/newwo-wknggagj/task/93

## POC boundaries

- The assistant can discover automations, inspect task runs, and invoke supported
  custom task automations. Stopping automations remains a later milestone.
- The prototype displays Planning surveys and automation runs in chat.
  The assistant does not yet receive automatic completion notifications.
- Closed and archived tasks retain readable history, with sending disabled.
- History is stored in full. A restarted runner receives a bounded recent-message
  window with an explicit notice if older messages were omitted. Long-term
  decision summaries are a follow-up, not part of milestone 1.

## Chat run history prototype (2026-11-26)

- User approved implementing the compact Paper design in the new workspace.
  Do not change Timeline view.
- Chat now interleaves task-assistant messages, Planning replies, and automation
  runs. Consecutive finished runs collapse into a group. Messages, failures,
  active runs, and unanswered surveys break the group.
- Each run expands into the existing logs, checks, and artifact components.
  Task event snapshots supply historical checks, artifacts, and PR references;
  chat does not overlay current task outputs onto older runs.
- Planning attempts appear separately in chat. Its pending survey remains
  visible after the runner ends, and answers use the Planning session endpoint.
  The main composer remains connected to the task assistant.
- This is a UI slice, not milestone 2 orchestration. The assistant still cannot
  invoke or stop automations, or route a free-text request to another agent.
- Run history is limited to runs returned by the existing workspace queries.
  Older event pages can be loaded. Historical check reports contain scores and
  summaries, but do not include the full check analysis.
- New workspace test: `newwb-43a78r8o`, task `1` (Task assistant chat UI test).
  Verified the run card, expanded failure details, and separate Timeline view.
  Planning failed before model execution: OpenRouter returned HTTP 401,
  `API key expired`. The user renewed the provider and supplied task `2`.
  On task `2`, verified live logs, a pending survey, an independent assistant
  reply, survey submission, the Planning acknowledgement, and plan/check
  expansion. The survey test explicitly left the product decision open.
- Added Storybook states for completed groups, background work, pending answers,
  failures, and an empty conversation. History tests cover grouping boundaries,
  separate Planning attempts, duplicate/self-run exclusion, and output versions.

- Live review found and fixed double-counted spend when opening a run. Chat
  details now isolate their telemetry from the task header. The regression
  test fails with doubled usage without the fix and passes with it.
- Plan artifacts can carry provenance in `data.canvasRunId`. Chat recognizes
  that field and updates only that run from the live artifact. Older runs keep
  their recorded snapshots. Legacy in-place updates without events cannot be
  reconstructed as complete historical versions.
- Excluded `pkg/web/assets/dist` from the Go development watcher. A UI build
  had triggered dozens of concurrent Go builds and delayed the test run.
  Restarted the local API/UI stack and confirmed the public task page loaded.
- Final verification: UI build passed, ESLint stayed within 262/262, and all
  24 focused tests passed (history, spend isolation, and session lifecycle).
  Task `2` shows four Planning outputs: the plan and three checks. Expanding
  its details no longer doubles the task spend. Timeline remains unchanged.

## Finite automations and assistant tools (2026-11-26)

The user approved a simpler Planning automation and then assistant tools.
Only the task assistant should own a persistent chat. Other automations finish
normally. Surveys from ordinary automations and routing their answers through
the assistant are a later slice.

- Created custom `Planning` in workspace `newwb-43a78r8o`, canvas
  `8dd30bc9-8e52-4a37-bfee-f4bdd626b797`. It runs on Backlog entry, has one
  prompt step, and publishes `custom-planning-plan` plus three ordinary checks.
  It does not wait for replies, use planning-only tools, or move tasks.
- Corrected its prompt to use the supported check level `critical` for score 1.
- The user later disabled built-in Planning. The board showed `Planning is off`
  during the fresh test. Do not change that setting.
- Implementing `list_automations`, `list_automation_runs`, and `run_automation`.
  These tools belong to the task assistant only. Ordinary automation runs
  cannot recursively delegate.
- First invocation scope: published custom automations with task input and
  finite prompt steps. Built-ins, PR-event automations, and taskless automations are listed
  with an invocation limit. Custom-column on-run automations are supported.
- Additional instructions are stored on the run and appended after expression
  resolution. Saved automation configuration and the task column stay intact.
- Request IDs deduplicate retries within an assistant session and automation.
- Run completion notifications, cancellation, generic surveys, and revision
  runs on an existing PR branch remain future milestones.
- Verification: 90 focused tests passed across public MCP endpoints, runner MCP,
  and configuration resolution. Coverage includes retries, literal feedback,
  unchanged saved configuration, foreign-workspace rejection, non-assistant
  rejection, ended sessions, and reruns after a task leaves Backlog.
- Go formatting, backend lint/build, UI lint (262/262), and UI build passed.
- The first live check used a stale API process and old runner. Restarted the
  local server with `make dev.server.fg`; logs are in
  `/tmp/assistant-server-live.log`. Fleet Manager and tunnel remain configured.
- At the user's request, archived test task 3 and created task 4 through the UI:
  https://dev.efodconsulting.com/demo/workspaces/newwb-43a78r8o/task/4
- On task 4, the assistant called both discovery tools successfully, identified
  Planning as invokable, and started a second Planning run through
  `run_automation` with revision feedback. The revision finished successfully,
  updated `custom-planning-plan` with the requested retry acceptance criterion,
  and left the task in draft/Backlog. Both Planning runs used the same saved
  automation version. The revised artifact is open in the user tab.
- Initial Planning run: `73a02284-657b-4c6e-b20d-367e61a16ca7`.
  Delegated revision: `8445f442-1bf6-487c-ac78-0b6da1999e2c`.
- This slice is ready for user testing. No commit or push was requested.


## Custom Implement and Verify (2026-11-26)

The user replaced the built-in stages with custom Implement and Verify columns.
Created both automations through the workspace UI:

- Implementation: `6f9c80cf-6795-41c4-9069-0d23ebb3710a`, column
  `custom-09e4a1db-8112-47a8-8389-f77fe69c4a59`. One finite prompt step
  implements the task, validates changes, and opens or updates its PR. It
  publishes `custom-implementation-summary` and two ordinary checks. Explicit
  task constraints, including requests for analysis without code, take priority.
- Verify: `94ddb073-600b-438d-9832-2fd7c5dc5111`, column
  `custom-52cd5a50-ed3a-4ff0-800f-7c3c52911138`. One finite prompt step
  reviews the actual deliverable or PR head, publishes
  `custom-verification-report` and three ordinary checks, then finishes.
  It does not edit code or post external review comments.
- Both use checkout, setup commands, and the workspace Claude model. Column
  entry starts them through existing movement settings. Assistant invocation
  starts a standalone task-linked run without moving the task.
- The custom-column editor creates an `on-run` trigger. Extended assistant
  invocation to accept this trigger and resolve `task()` for standalone custom
  runs using the existing scoped artifact context.
- The regression initially failed because the tool rejected the custom-column
  trigger. It also checks task expression resolution, artifact scope, and the
  absence of a line dispatch.
- Verification: the corrected custom-column MCP regression passed; the other
  89 focused runner, public API, and expression tests passed in the broader run.
  Backend lint/build and diff whitespace checks passed. The local API rebuilt
  and the public tunnel health endpoint returned 200.
- Both saved automations are visible on the board. A real code-producing
  Implementation → Verify cycle has not been run yet.

## End-to-end GitHub test (2026-11-26, in progress)

User requested a full imported-task cycle: original plan, plan revision,
implementation with PR and automatic Verify transition, implementation revision
from Verify, and a stricter Verify run via the central assistant.

- Imported GitHub issue #9520 through the UI as task NEWWB-5:
  https://dev.efodconsulting.com/demo/workspaces/newwb-43a78r8o/task/5
- Initial Planning run `b1c2e8bd-78da-4b11-aa73-7c8f9c37ccea` completed with
  plan.md and three checks.
- Sent plan-change request through task assistant. It delegated Planning run
  `8663144f-8d5a-43cc-8d68-6afd5217f336`, which updated the existing plan and
  checks. Verified latest plan in Timeline: confirmed naming policy and added
  Review-column / Strategy-automation acceptance case. All checks passed.
- Observed UI gap: revision run card shows only its three checks; the updated
  plan is available in Timeline but absent from that run's chat outputs.
- Implement auto-advance was already on. Verify auto-advance was also on;
  disabled it through Edit stages so review stays in Verify as requested.
- Clicked Start at 14:57 local time. Custom Implementation is running.
- User redirected the test to a much simpler change after Implementation spent
  about 30 minutes on UI validation. Stopped task 5 through Timeline; no PR was
  opened. Initial Node heap OOM, full Bun suite background timeout, and repeated
  type checking dominated the run.
- Tightened Implementation through UI: 15-minute duration, five-minute target
  for small changes, two-minute per-command validation limit, no background
  full-suite polling, Markdown-only diff/content/link checks, scoped code
  validation, report limits honestly and use a draft PR when validation blocks.
- Created manual task NEWWB-6 for one tiny Markdown file:
  docs/contributing/task-assistant-smoke-test.md. Task explicitly requests a
  draft PR, no merge, brief Planning, and no app builds/tests for the prose edit.
  https://dev.efodconsulting.com/demo/workspaces/newwb-43a78r8o/task/6
- Continue the requested sequence on task 6: original plan, request plan change
  through assistant, Start, wait for PR and Verify, request Implementation change
  through assistant, then request stricter Verify. Monitor using Timeline (user
  preference); do not open run detail pages.
- Task 6 original Planning `c8f48908-d6e4-4b3f-b0ac-effa38c68b88` completed.
  Assistant delegated revision `326ad683-2aba-4944-a33d-0f02e9dd95d9` adding
  “Do not merge this test pull request.” to the proposed document; latest plan
  verified through Timeline.
- Start launched Implementation at 15:31; it finished in 47 seconds, opened
  draft PR https://github.com/superplanehq/superplane/pull/9562 and automatically
  moved the task to Verify, which started its own run.
- Found handoff problem: Implementation explicitly omitted the revised-plan
  sentence because it prioritized the original one-sentence task description.
  Its implementation.md records this deviation and incorrectly calls it no
  limitation. Need clearer precedence for user-requested plan revisions.
- Sent assistant a revision request from Verify: update same PR #9562, include
  the missing revised-plan sentence (explicitly superseding original wording),
  and add a separate paragraph “Review changes in the task chat.” Only that
  Markdown file; keep draft PR and task in Verify; do not invoke another Verify
  yet. Existing built-in “Fix pull request checks” also appeared as running.
- Delegated revision `e2ea1ee3-d602-4edb-84a3-9aa2364f3c7b` failed at startup:
  order().repository resolved nil. Configuration builds before the first node
  execution exists, but the previous lookup used artifact context, which needs
  that execution. Corrected the regression fixture to match real lifecycle;
  test failed before fix. Added durable refinement-run task lookup in models
  and used it with existing workspace checks during expression resolution.
  All 90 focused tests, backend lint/build, and diff whitespace checks passed.
- Clarified Implementation prompt precedence: later explicit user instructions
  and user-requested plan revisions override earlier wording on the same point.
- Fresh delegated run `353bcef9-436c-4e04-a9cf-f7c6a4682f4f` succeeded; updated
  the same draft PR #9562 with signed-off commit
  `8a250043e5d55c5b13d326d2532eb45045dea64f`, parent `80007aca`.
  implementation.md confirms exact requested content and single-file scope.
- Sent stricter Verify request through main chat: inspect current PR head,
  exact heading/paragraphs/newline, one-file scope, draft/unmerged state, CI
  evidence, diff whitespace; update same report/checks; no code/stage changes.
- Additional UI gap: standalone custom-column delegated runs do not appear
  as run cards in Chat or Timeline, although their task outputs update and
  list_automation_runs exposes them. Do not change Timeline without user scope.
- Strict Verify run `5cb2f473-868c-4602-81dc-161e29981798` finished/passed.
  Timeline verification.md identifies head 8a250043, byte-compares the exact
  159-byte / 5-line file, verifies one changed file, diff whitespace, draft and
  unmerged state, and successful DCO. No app builds/tests were run. Updated the
  same verification report and checks. Task remains in Verify.
- Independent final checks: both delegated retry and strict Verify are
  finished/passed in the DB; gh pr view confirms OPEN, isDraft=true, expected
  head 8a250043 and exactly one added Markdown file (5 lines).
- Full simple-task flow completed. Remaining POC gaps: delegated custom-column
  runs missing from task run cards; in-place artifact updates missing from the
  revision's chat outputs; tool exposes created_at only, which led assistant
  to incorrectly infer an artifact body was stale. Existing PR-check automation
  runs were triggered separately. No PR merged and no local branch commit/push.
