<p align="center">
  <a href="https://superplane.com/">
    <img src="./docs/images/background_image.png" alt="SuperPlane: Build your software factory" width="100%">
  </a>
</p>

<p align="center">
  <a href="https://superplanehq.semaphoreci.com/projects/superplane"><img src="https://superplanehq.semaphoreci.com/badges/superplane/branches/main.svg?style=shields" alt="Build"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache%202.0-F4D35E?style=flat-square&amp;labelColor=171714" alt="Apache 2.0"></a>
  <a href="https://discord.superplane.com/"><img src="https://img.shields.io/discord/1409914582239023200?label=Discord&amp;style=flat-square&amp;labelColor=171714&amp;color=F4D35E" alt="Discord"></a>
  <a href="https://mcpservers.org/servers/superplanehq/superplane"><img src="https://mcpservers.org/badge.svg" alt="Listed on mcpservers.org"></a>
</p>

<p align="center">
  <a href="https://app.superplane.com/">Try SuperPlane</a> ·
  <a href="https://superplane.com/">Website</a> ·
  <a href="https://docs.superplane.com/get-started/overview/">Docs</a> ·
  <a href="https://docs.superplane.com/self-hosting/overview/">Self-host</a> ·
  <a href="https://discord.superplane.com/">Discord</a>
</p>

## Build your software factory

SuperPlane is an open source automation engine with built-in runners for coding agents. Define how agents plan, build and verify changes and build your own software factory.

Connect your coding agents, source control, CI and review tools into a repeatable workflow. Your team chooses the work, defines the checks and decides what ships.

Start with the default GitHub workflow or customize the stages and automations around your process. Keep your factory definition in YAML alongside your code and review workflow changes in pull requests.

[See the factory we use to build SuperPlane.](./.superplane/super.yml)

## Your process around your agents

- **Define your workflow.** Choose the stages, instructions, checks and approval points for each kind of task.
- **Build verification loops.** Run CI, inspect a preview and return failures to an agent with the evidence needed for another attempt.
- **Connect your tools.** Coordinate coding agents, source control, CI and review systems without replacing your engineering stack.
- **Keep execution visible.** Follow each task’s automation runs, artifacts, pull requests and costs.
- **Choose your environment.** Bring your own models and run SuperPlane in your cloud or ours.

## How it works

### Start with a task your team can verify

<p align="center">
  <img src="./docs/images/backlog-refinement-framed.png" alt="Task refinement showing a plan and readiness assessment" width="100%">
</p>

Give your factory a focused engineering task with a clear expected result. SuperPlane assesses the issue and repository context to help your team decide whether it is ready for an agent.

Your workflow defines what happens next: start implementation, gather more context or pause for a person’s decision.

### Run agents through your stages and checks

Automations define how agents plan and implement changes. Connect the tools they need and specify the checks that evaluate their work.

When a check fails, route its output back to an agent for correction and another run. Add approval points wherever the work needs human judgment.

### Bring the result to human review

<p align="center">
  <img src="./docs/images/pull-request-verification-framed.png" alt="Pull request verification showing check fixes and merge confidence" width="100%">
</p>

Inspect the pull request alongside its checks, execution history and merge confidence assessment. Your team reviews the evidence and makes the final call on what ships.

The workflow stays yours as your tools change. Switch models, runners or CI providers while keeping the stages and approval rules your team defined.

## Getting started

### SuperPlane Cloud

1. [Sign up](https://app.superplane.com/) and create a workspace.
2. Connect a GitHub repository and configure issue intake.
3. Choose a focused bug fix, test fix or documentation update.
4. Start the task and follow it through implementation and verification.
5. Review the resulting pull request before merging.

To use the terminal, [set up a workspace from the CLI](docs/cli-workspace-setup.md).

Follow the [quickstart](https://docs.superplane.com/get-started/quickstart/) for setup or learn how to [build your own software factory](https://docs.superplane.com/concepts/building-your-factory/).

### Self-host

Choose the deployment that fits your infrastructure:

- Run the open source engine with Docker Compose on one Linux VM.
- Deploy SuperPlane Enterprise on Kubernetes in AWS, Azure or Google Cloud. This option requires an Enterprise license.

See the [self-hosting guide](https://docs.superplane.com/self-hosting/overview/) for requirements and installation steps.

## Contributing

We welcome focused pull requests, bug reports and product ideas.

1. Read the [contributing guide](./CONTRIBUTING.md).
2. Review the [issue tracking process](./docs/contributing/issue-tracking.md).
3. Find an [open issue](https://github.com/superplanehq/superplane/issues).
4. Join [Discord](https://discord.superplane.com/) to discuss an approach with maintainers.

Contributor setup is Docker-based. Start with [AGENTS.md](./AGENTS.md) and the development section of [CONTRIBUTING.md](./CONTRIBUTING.md).

## Community and license

- Join [Discord](https://discord.superplane.com/) for discussions and support.
- Read engineering notes on the [blog](https://superplane.com/blog/).
- Meet maintainers at [community events](https://luma.com/superplane).
- Follow [@superplanehq](https://x.com/superplanehq) for updates.

The SuperPlane core engine is available under the [Apache License 2.0](./LICENSE).

<p align="center">
  <strong>Your practices. Your tools. Your factory.</strong>
</p>
