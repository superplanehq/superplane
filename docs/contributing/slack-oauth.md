# Configure a Slack app for SuperPlane

Configure one Slack app for your SuperPlane instance. After setup, members can
connect their Slack workspace from the integrations page. Slack workspace
policies determine who can install apps.

1. In [Slack app settings](https://api.slack.com/apps), create an app from the
   [example manifest](examples/slack-app-manifest.yaml). Set the redirect URL to
   the SuperPlane base URL plus `/api/v1/slack/oauth/callback`. Set the Events
   and Interactivity URLs to the public webhook base URL plus
   `/api/v1/slack/events` and `/api/v1/slack/interactions`. If you use one
   public URL for SuperPlane and its webhooks, use it for all three URLs.
2. In **Basic Information**, get the app ID, client ID, client secret, and signing
   secret. Create an app-level token with the `authorizations:read` scope. This
   token lets SuperPlane find authorized installations for Slack Connect events.
3. Set the following values in the SuperPlane environment. For Helm, put them
   in a Kubernetes Secret and set `slackApp.secretName` to its name.

   | Environment variable | Value |
   | --- | --- |
   | `SUPERPLANE_SLACK_APP_ID` | App ID |
   | `SUPERPLANE_SLACK_CLIENT_ID` | OAuth client ID |
   | `SUPERPLANE_SLACK_CLIENT_SECRET` | OAuth client secret |
   | `SUPERPLANE_SLACK_SIGNING_SECRET` | Signing secret |
   | `SUPERPLANE_SLACK_AUTHORIZATIONS_TOKEN` | App-level token with `authorizations:read` |

4. Restart the SuperPlane API and workers. Use public HTTPS URLs for OAuth and
   webhook delivery. In Slack, verify the Events URL and
   enable distribution if the app will serve more than its own Slack workspace.
   In SuperPlane, open **Integrations** and select **Connect Slack**.

Slack can check the Events URL before the app has credentials in SuperPlane.
If verification fails during app creation, add the Events URL after step 4.

Existing connections keep the app and credentials they already use. Instances
without an OAuth app still offer manual setup.

## Public Marketplace app

Add the `team.billing:read` bot scope to the manifest and set
`SUPERPLANE_SLACK_MARKETPLACE_APP=true`, or set `slackApp.marketplace: true` in
Helm. The public app checks the Slack plan during authorization and uninstalls
the app from Free workspaces.

Use the [Slack installation page](https://docs.superplane.com/integrations/slack/)
as the landing page for the listing. It links to the sign-in and organization
selection flow at `https://app.superplane.com/slack/install`. Before submission, verify installation and
uninstallation on external workspaces. Prepare a reviewer account with dummy
data and a demo that shows channel mentions, thread replies, and button clicks.
Explain the bot scopes for reactions, channel history, user lookup, and file
actions. Review private-channel access, data sent to model providers, and
mentions that start a Factory run with Slack before publishing.

- [Slack Marketplace review process](https://docs.slack.dev/slack-marketplace/slack-marketplace-review-guide/)
- [Slack submission guidelines](https://docs.slack.dev/slack-marketplace/slack-marketplace-app-guidelines-and-requirements/)
