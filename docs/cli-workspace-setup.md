# Set up a workspace from the CLI

Run these commands in the directory where you want to edit the workspace files.

```sh
superplane auth login
superplane workspace init
```

For a self-hosted installation, use `superplane auth login --url https://superplane.example.com`.
If the browser does not open, use the link in the terminal. You can open it on another computer.
Sign in with the same account.

1. Select an organization if the CLI asks. Check the slug when two names match.
   If you have no memberships, SuperPlane creates your first organization during browser setup.
   It uses the verified GitHub owner as the organization name.
2. Select a GitHub repository. Use **G** to grant access to more repositories.
   If you have no repository access, follow the instructions in the browser.
   Wait for the GitHub organization owner to approve installation if required.
3. Complete billing in the browser if required. Ask an organization admin for help if you cannot manage billing.
4. Select a template in the terminal. Review the workspace name, repository, and files.
   Press Enter to create one empty workspace and download the reviewed revision to `.superplane/`.

You can press Ctrl+C before confirmation. The browser request expires after 30 minutes.
Run `superplane workspace init` again to resume setup with the same organization.
If the download fails **after** creation, keep the workspace key from the error.
A retry can create another empty workspace.

Edit the files. Replace `KEY` with the workspace key from the terminal.

```sh
superplane workspace plan --workspace KEY
superplane workspace apply --workspace KEY
```

The first successful apply enables the configured automations.

## Unattended setup

Supply both flags to skip the browser, prompts, and confirmation.
Replace the example values with an accessible repository and a registered template.

```sh
superplane workspace init --repo acme/api --template @acme/audit
```

Complete missing steps with interactive setup first. API tokens keep their organization scope.
For environment authentication, set both `SUPERPLANE_URL` and `SUPERPLANE_TOKEN`.
