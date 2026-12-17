# Set up a workspace from the CLI

Run these commands in the directory where you want to edit the workspace files.

```sh
superplane auth login
superplane workspace init
```

For a self-hosted installation, use `superplane auth login --url https://superplane.example.com`.
Press `O` to copy the sign-in code and open your browser.
Paste the code and approve sign-in.
To sign in on another computer, open the link there and enter the code from the terminal.

1. If the CLI asks for an organization, use the arrow keys to highlight it.
   Press `/` to search by name or slug. Press Enter to select the organization.
   If you have no memberships, SuperPlane creates your first organization during browser setup.
   It uses the verified repository owner as the organization name.
2. Select a repository. Press **G** to grant access to more repositories.
   If SuperPlane needs repository access, press Enter to open the browser or use the setup link.
   Choose a Git provider in the browser before you connect your account.
   Wait for the repository owner to approve installation if required.
   Return to the terminal to search for and select the repository.
   If you supplied `--repo`, the CLI keeps that selection during browser setup.
3. Complete billing in the browser if required. Ask an organization admin for help if you cannot manage billing.
4. If SuperPlane asks you to connect an agent, press Enter to open **Connect agent** in the browser.
   Return to the terminal after you connect the agent.
   If multiple model sources are ready, select one in the terminal.
   The CLI automatically uses a single ready source.
5. Select a template in the terminal. Review the workspace name, repository, and files.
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

Plan and apply use the model source that you selected during setup.
The first successful apply enables the configured automations.

## Find templates and repositories

Select your organization with `superplane context <organization>`.
Use the template handle for `--template` and the repository name for `--repo`.

```sh
superplane workspace templates list
superplane workspace repositories list
superplane workspace repositories list --host bitbucket.org
superplane workspace repositories list --search payments --limit 10 -o json
```

Use `-o json` or `-o yaml` with either command.
Use `--host` to list repositories on Bitbucket or a GitHub Enterprise Cloud host.
The server sets the default page size. If the response includes `nextCursor`,
repeat the search with `--cursor VALUE`. Use the returned cursor for `VALUE`.
An empty repository list means that no available repository matches the search.

## Unattended setup

Supply both flags to skip prompts and confirmation.

```sh
superplane workspace init --repo acme/payments --template @superplane/cve-osv-scanner -o json
```

For Bitbucket or GitHub Enterprise Cloud, use the repository HTTPS URL with `--repo`.

The CLI uses the default model source from SuperPlane. To select another ready source, supply `--model-source ID`.
If multiple sources are ready without a default, the CLI lists the available IDs.
Run the command again with `--model-source ID`.

If you signed in with `superplane auth login` and need repository access, billing, or an agent connection,
the CLI exits with status 1. It does not open a browser, wait, create a workspace,
or write workspace files. Check the response before you retry.

```json
{
  "status": "needs_user_action",
  "repository": "acme/payments",
  "next_action": {
    "type": "open_url",
    "url": "https://app.superplane.com/cli/workspace-onboarding/<request-id>"
  }
}
```

Give the user the URL in `next_action.url`. The link expires after 30 minutes.
Complete setup in the browser with the same SuperPlane account.
Run the same command again. The CLI checks access, billing, and model sources again.
After creation, review the downloaded files and run the plan and apply commands above.

If your organization selection is missing or outdated, run `superplane context <organization>`.
For a first account without an organization, run `superplane workspace init` in a terminal.
API tokens keep their organization scope and cannot start browser setup.
For environment authentication, set both `SUPERPLANE_URL` and `SUPERPLANE_TOKEN`.
