# Task chat

One task has one chat. The chat explains results and directs work.
It replaces the planning chat.

A task is a factory work order. The chat stays with the task for its
whole life.

## Storage

`task_chats` has one row for each work order.

`task_chat_messages` stores the transcript. A message kind is one of
`user`, `assistant`, `run_event`, `question`, `answer`, `action`,
`decision`, or `notice`.

`task_chat_run_requests` stores one start for each request id.
The same id and the same payload return the first result.
The same id and a different payload is a conflict.

An artifact with a key has versions. An update sends `base_version`.
A mismatch returns the current version and the current content.
A new key can omit `base_version`.

## Assistant

Each workspace has one hidden assistant automation. SuperPlane creates
it when the chat needs it. The canvas is not on the board.

Opening a task does not start compute. The runner starts when a person
sends a message, confirms or rejects a card, answers a question that
has no action, or when a run that the chat started finishes or fails.
The runner exits after five idle minutes.

Every turn receives a snapshot. The snapshot has the task, the stage,
the open runs, the pinned decisions, and a recent window of messages.
When the window omits older messages, the snapshot says how many, and
it tells the assistant to call `search_chat_history`.

## Action policy

The model sends `intent` as `explicit` or `inferred`, and
`origin_message_id`. The backend classifies the action. It can raise
the class. It cannot lower the class.

| Class | When it runs |
| --- | --- |
| `read` | No card. The assistant only reads. |
| `explicit` | The action runs at once. The card has Stop. |
| `inferred` | The card waits for Confirm. |
| `always_confirm` | Confirm is required. |

`explicit` stays `explicit` only when the side effects are the requested
action and its placement move. A cancellation, or an entry or leave
automation that would start now, raises the class to `inferred`.

An auto-advance that starts another automation raises the class to
`inferred`. An auto-advance into Done raises the class to
`always_confirm`.

These actions are always `always_confirm`:

- Close the task, or move it to Done.
- Stop a run that the chat did not start.
- Start a pull request writer while another writer is active.
- Reopen a task.

The manifest `confirm` value changes explicit actions:

- `inferred` is the default.
- `always` raises every explicit action to `inferred`.
- `explicit_only` behaves like `inferred`, but accepts a later
  auto-advance into a stage that starts no automation.

An inferred intent is never lowered, even when the person named the
automation.

Confirm computes the side effects again. If they changed, Confirm
refuses and the card expires.

The acting user is the author of `origin_message_id`. Start, move, and
close need `work_orders:update`. Stop needs `canvases:update`. A start or
a move that cancels work also needs `canvases:update`.

## Placement move

The task is in stage C. The person starts automation A. A belongs to
stage S, and S is not C. SuperPlane moves the task to S. Only A starts.

Other entry automations of S do not start. Leave automations of C do
not start. Open runs of the old stage are cancelled, and so is an open
Planning run when the task leaves Backlog. Those
cancellations are side effects, so the action is not `explicit`.

After A finishes, the column settings apply. The dispatch records the
step that the placement started. A placement counts the stage as
complete when A passes. Automations in that stage that did not start
do not get an execution, and they do not block the later auto-advance. A later auto-advance
that starts another automation is a side effect, so the action is not
`explicit`.

An automation with no owner stage starts without a move.

Leave Backlog opens the task. Enter Done closes the task, and that
action is `always_confirm`. The card lists every open run that the close
stops.

A move from the chat starts the custom leave and entry automations of
the columns, as a move on the board does. The card lists them.

`writes_pr` is true when the automation has an exclusive pull request
run, or a node whose access is exclusive. The check does not use a
stage key. A mention of the tool name in a prompt is not enough.

## Tools

The assistant can list and read tasks, checks, artifacts, and pull
requests. It can ask, post, list automations, list runs, get a run,
start an automation, stop a run, move the task, record a decision, and
search the chat.

The assistant cannot write artifacts, checks, or pull requests.
Automations do that work.

`ask_user` is available to task, merge confidence, planning, and
assistant runs. One option can carry an action
`{type: start_automation, automation: <manifest id>}`. That option runs
as `explicit`, and side effects can still raise the class. The answer
and the question become the instructions for that run.

A non-action answer to a Planning question starts Planning again on the
draft, with or without the task chat feature. If the run that asked is
still open, the answers wait until it finishes. Other non-action answers
wake the assistant. Without the feature, a user message on a draft also
starts Planning again, with the message and its files. The message waits
in the same way while a Planning run is open. If Planning cannot start,
the assistant reads the message. One run has one open question.
The question stays open after the run ends.

`start_automation` stores instructions on the run request. The dispatch
adds them under the heading "Instructions for this run". This sentence
is included:

"Later explicit user instructions and user-approved revisions override
earlier wording on the same point."

A revision gives the run the existing pull request, the branch, and the
previous outputs.

If the same automation is already active, the card offers stop and
restart, and the class is `always_confirm`.

One pull request has one writer. Read-only runs can proceed in
parallel. If a writer is active, the card offers queue, stop and start,
or cancel. SuperPlane does not queue a writer without a choice.

## Planning

Planning is a finite automation. It reads the task, writes the plan
artifact and the clarity, complexity, and verifiability checks, asks
with `ask_user`, and stops. It does not wait for a reply.

A new planning run does not open a planning session. It does not start
a line. The chat starts implementation.

The old planning-session message routes stay. They answer that task
chat replaced planning sessions.

The plan artifact key is `spec:` plus the task id. The check keys stay
`clarity`, `complexity`, and `verifiability`, so the existing task view
can show them.

A message that starts with "Refine KEY:" does not replace the draft.

The old planning tables stay. A data migration copies planning messages
into the task chat. The copy is idempotent.

### Recover an interrupted action index migration

If migration `20261231220011` fails or validation at `20261231220012` fails,
check `pg_index.indisvalid` for `public.idx_task_chat_messages_action_run_v2`.
If the replacement index exists and is invalid, run this SQL outside a transaction:

```sql
DROP INDEX CONCURRENTLY public.idx_task_chat_messages_action_run_v2;
```

Use the same database URL and migration source as the failed deployment.
Run `migrate force 20261231220010` to clear the dirty state.
Run `migrate up` to build and validate the replacement and remove the old index.
If only the retirement migration `20261231220013` failed, run `migrate force 20261231220012` and then `migrate up`.

For a database dirty at a version from an earlier build of this branch, use the
last successful version before you run `migrate up`:

| Dirty version | Version to force |
| --- | --- |
| `20261223005918` | `20261223005916` |
| `20261223005919` | `20261223005918` |
| `20261223005922` or `20261223005924` | `20261223005921` |

## Plan panel

The desktop task popup keeps a plan panel. The panel is not a
conversation.

The panel shows the latest plan artifact. Score chips come from the
task checks. Start uses the dispatch controls. A failure comes from
the latest Planning run in run history. That run also supplies the
header spend while it is active. A queued Planning run shows a queue
notice. The latest artifact version stores the run that wrote it.
The panel names that run.

Questions, live work, and messages are in task chat.

The task chat composer shows the hosted credit notice. A task chat
send uses the same billing checks as a planning send.

The popup does not read a planning session.

## Assistant block

The workspace manifest can set the assistant. Export writes the block
only when it is set.

```yaml
apiVersion: v2
kind: Factory
name: example
assistant:
  agent: claude
  model: claude-sonnet-4-6
  instructions: |
    Prefer short answers.
  confirm: inferred
stages: []
```

`agent` uses the same values as an automation agent step. `claude` is
an alias for `claude-code`. `model` and `instructions` are optional.
`confirm` is `inferred`, `always`, or `explicit_only`.

When the block is empty, SuperPlane uses the workspace default agent.
Invalid values produce a diagnostic. The canvas id is stored on the
factory. It is not part of the exported JSON.

## Closed tasks

A closed task can discuss. Actions are disabled. An archived task is
read-only.
