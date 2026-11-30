# Manage board stages with workspace YAML

Use workspace YAML to add, rename, reorder, remove, and configure custom board
stages. Start from an export to preserve the workspace settings and automation
references.

The organization must have Factory as code enabled before you use these commands.

## Export, edit, plan, and apply

Export the workspace into a local directory. Replace `delivery` with the
workspace key or UUID.

```sh
superplane workspace export --workspace delivery --output-dir workspace-config
cd workspace-config
```

Edit `.superplane/main.yml`. Keep the referenced automation files in the exported
directory structure. Then review and apply the changes:

```sh
superplane workspace plan --workspace delivery -f .superplane/main.yml
superplane workspace apply --workspace delivery -f .superplane/main.yml
```

`apply` shows a fresh plan and asks for confirmation. Use `--yes` for
noninteractive apply. If the workspace changes after the preview, apply rejects
the stale plan. Run the command again to review the current changes.

After a successful apply, repeat both commands. The plan must show `No changes.`
Repeated apply does not create automation revisions when the configuration is
unchanged.

## Add and edit custom stages

Add entries to the exported `stages` list. This example is a fragment; keep all
other exported stages and their automations:

```yaml
stages:
  # Keep the exported stages before these entries.
  - id: quality-check
    name: Quality check
    auto_advance: false
    automations: []
  - id: release-check
    name: Release check
    automations: []
  # Keep the exported stages after these entries.
```

`id` identifies the stage. Keep it unchanged when you rename or reorder the
stage. Give each new stage a unique ID. Changing an existing custom stage ID
removes the old stage and creates a new stage.

- **Rename:** Change `name`. Stage names must be unique without regard to case
  and contain 1 through 64 characters.
- **Reorder:** Move the complete stage entry within `stages`. The list defines
  the board order. Keep Backlog first and Done last.
- **Set auto-advance:** Set `auto_advance` to `true` or `false`. When it is
  `false`, successful stage completion leaves the task in that stage.

If you omit `auto_advance`, an existing stage keeps its setting. A new stage
defaults to `true`, as `release-check` does above. Export includes the effective
setting explicitly.

Keep the exported IDs for Backlog, Verify, Done, and stages with phase runners.
These stages cannot be removed through YAML. Keep each existing `run` binding;
new custom stages cannot define `run`. Stage edits preserve execution phases,
runner bindings, and concurrency settings. Set concurrency in workspace settings;
`max_parallelism` is not supported in YAML.

## Remove a custom stage

Remove the complete stage entry from `stages`. Review the plan before apply:

- Automations assigned to execute in the removed stage are deleted.
- Automations that only display in the removed stage remain. Their display
  placement is cleared, and their execution placement stays unchanged.
- To keep an automation that executes in the removed stage, move its complete
  YAML entry to a retained board stage. Keep its automation ID unchanged.

Explicit moves in the same apply preserve the automation and its history.
Protected automation bindings can prevent removal; the plan reports the affected
field. Stage changes and automation changes use one transaction. If automation
publication fails, apply rolls back the changes.

## Copy stages to another workspace

Export the destination workspace first. Keep its protected stages and runner
bindings. Add the custom stages and automation files from the source export.
Resolve integration bindings for the destination, then plan and apply with the
destination workspace key:

```sh
superplane workspace plan --workspace destination -f .superplane/main.yml
superplane workspace apply --workspace destination -f .superplane/main.yml
```

Custom stage and automation IDs can match the source YAML. The destination uses
independent internal records. Later changes in either workspace do not change the
other workspace. Repository settings in YAML must match the destination; change
them in workspace settings and export again when needed.
