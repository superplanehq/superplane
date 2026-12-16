# Self-host setup

This runbook is for a new SuperPlane installation. Cloud already holds the
public GitHub App. Do not set `SUPERPLANE_GITHUB_APP_*` in Helm for
self-host. Workspace Connect creates one public GitHub App.
Other GitHub accounts can install that app. It is not listed in
GitHub Marketplace.

## 1. Create the owner account

Open SuperPlane and complete owner setup. Choose Community or add an
Enterprise license. You can add a license later. When the installation has
one organization, that organization receives every licensed feature. When it
has more than one organization, open Installation Admin, select each
organization, and enable Enterprise features. A new organization does not
receive them.

## 2. Configure email (optional)

SMTP sends invites and magic codes. The owner password login works
without SMTP. Skip this step if you do not need email yet. You can add
SMTP later in installation settings.

Use email invitations to add organization members. You can copy each individual
invitation link and send it to the invited person. This replaces delivery of the
invitation email only. New invited users who create password accounts still need
email delivery to receive a verification code.

## 3. Configure Fleet Manager (optional)

SuperPlane does not call Fleet Manager. Owner setup creates the
`e1-large-amd64` fleet and shows YAML. Copy the YAML into the Fleet
Manager configuration, then apply it.

Replace the placeholder values with the values from your Terraform
ConfigMap. Skip this step if you will add runners later.

## 4. Create the workspace and the GitHub App

Owner setup then opens workspace setup.

1. Create the workspace. SuperPlane does not block this step when the
   GitHub App is missing.
2. On Connect, choose **Create GitHub App** if this installation has no
   GitHub App.
3. GitHub creates a public app. SuperPlane stores the app id, private
   key, and webhook secret, then opens organization selection.
4. Choose the GitHub organization and the source repository. Install
   the app on the organization when SuperPlane asks. SuperPlane does
   not ask for a second repository on an installation wizard.

The GitHub App does not supply a GitHub sign-in client. Without
`GITHUB_CLIENT_ID` and `GITHUB_CLIENT_SECRET`, SuperPlane does not show
Continue with GitHub or Link GitHub. To turn on GitHub sign-in and
account linking, create a GitHub OAuth App with the callback URL
`{BASE_URL}/auth/github/callback`, set both values on the API process,
and restart SuperPlane. When you set them, workspace setup also asks each
member to link a GitHub account. Linear, Jira, and Sentry hosted apps are
not part of this flow.

For GitHub Enterprise Cloud (`ghe.com`), install an Enterprise license that
grants `github_enterprise` and set the hostname allowlist. See
[GitHub Enterprise](../self-hosting/github-enterprise.md).

## 5. Confirm the installation

- The workspace wizard continues to tickets and the agent key.
- GitHub webhooks reach `{WEBHOOKS_BASE_URL}/api/v1/github/app/webhook`.
- Fleet Manager polls SuperPlane with `superplaneUrl` and the token from
  the YAML.

## 6. Enable GitHub configuration sync (optional)

Open workspace agent settings, then **GitHub sync**. Select the source repository,
branch, and YAML file. SuperPlane creates a Push webhook on that repository.
The callback uses `{WEBHOOKS_BASE_URL}/api/v1/webhooks/{id}`. The GitHub App does
not need an app-level Push subscription.

Check **Automatic sync** separately from the last YAML sync result. If webhook
setup fails or is missing, select **Sync now** to retry. Manual YAML sync remains
available while webhook setup recovers. Existing sources create their hook when
saved or when **Sync now** is selected.

The API and regular workers need the same GitHub App credentials, encryption
keys, and public webhook URL. Apply database migrations, then deploy both before enabling this feature. Keep
the webhook provisioner, webhook cleanup worker, and configuration sync worker
enabled. No new runner dependency is required.

### Upgrade existing v2 manifests

Deploy the updated API and Git sync workers before you apply a cleaned
manifest or merge it into a synced branch. An older server can clear an
integration selection when a field is absent. Use the matching CLI to export
each workspace again.

If you maintain the files by hand, remove `repositories`, integration names
and IDs from automation bindings, repository-valued `binding.resource_id`,
and `with.pr_feedback.runner_integration_ids`. Remove named integration
credentials from `agent.credentials` in referenced automation files. Keep
provider resources such as Sentry projects, Jira projects, and Linear teams.

Choose repositories and integrations in settings. Set up a new intake there
if the workspace has no default connection for its provider. Export the
workspace after setup and plan the export to confirm zero changes.
