# Planning with subtasks

Any task can have subtasks. A subtask is an ordinary task and can have subtasks of its own. The parent holds the shared goal and Planning conversation. Each child has its own scope, stage, runs, checks, and results.

A parent link answers “What work is this part of?” A dependency answers “What must finish before this can start?” Record the dependency explicitly when one child needs another child's result.

## 1. Agree on the breakdown

Build the relationships first. Give a task one optional parent and allow multiple explicit blockers in the same workspace. Prevent a task from becoming its own ancestor or depending on itself through a chain of blockers.

In task detail, place an expandable Subtasks list below the description. In Planning chat, show Subtasks and Relationships after the latest reply, alongside the plan and checks. Users can create a child or link an existing task. Show Parent task, Blocked by, and Blocking in Relationships. On the board, show completed children out of total children and indicate open blockers. Adding a child keeps the parent in its current column.

**First checkpoint.** Link two tasks manually. Open the child from the parent, follow the link back, and confirm the blocker appears in both directions.

Then let the user ask the parent's Planning agent for a breakdown. Each proposed task has a title, an expected result, and any prerequisites. The proposal stays in the conversation while the user revises it. Approval creates the children and dependencies once, even if the user retries. Task detail shows the resulting tasks in the same Subtasks list.

**Try it.** Open the task “Show deployment status.” Ask for an API task and a frontend task that depends on it. Add empty-state handling to the frontend task through chat. Reopen the conversation and approve the proposal. Check that the original task now has exactly two children and that the frontend task includes the revised scope and dependency.

**Demo setup.** Use one test workspace where starting implementation requires an explicit action. Creating children can trigger ordinary Backlog entry automations.

### Test milestone 1 locally

- Open a task on the board. Under **Subtasks**, use **Add** to create a child or attach an existing task. Open the frontend child, choose **Relationships → Add → Mark as blocked by**, and select the API task. Reopen the API task and check that the frontend appears under **Blocking**.
- In a parent task with Planning enabled, ask “Propose an API task and a frontend task for this feature. The frontend needs the API.” Revise the proposal, then ask Planning to create the subtasks and record the dependency. The tasks and links appear in the same UI used for manual edits.
- For a UI walkthrough with sample data, run `make storybook` and open [Task Detail / With Subtasks](http://localhost:6006/?path=/story/factories-pages-task-detail--with-subtasks). The example opens on “Show deployment status.”

## 2. Start work and read progress

The parent conversation stays available as children move across stages. Give the agent MCP access to the related tasks, their blockers, runs, pull requests, checks, and artifacts. Let the user ask it to start a specific child through the factory's configured workflow.

**Try it.** Ask the agent to start the API task. After its pull request opens, ask what the frontend task is waiting for. The answer should identify the API task, its current stage, and the pull request.

## 3. Run the approved plan in order

The user can authorize execution of the full plan. Each downstream agent can read the parent's goal, the prerequisite tasks, and their published results.

**Proposed defaults.** A dependency holds the start of implementation. Planning can run earlier. All prerequisites must close as completed before implementation can start. A failed prerequisite keeps its dependents waiting. Column settings still control the next move.

**Try it.** Merge the API change with a field name that differs from the original plan. Complete the API task. Verify that frontend implementation starts when eligible and uses the shipped field without a user copying the result into chat.
