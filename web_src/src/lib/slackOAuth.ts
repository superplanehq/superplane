import type { OrganizationsBrowserAction, OrganizationsCreateIntegrationResponse } from "@/api-client";
import { followBrowserAction, isRedirectBrowserAction } from "@/lib/browserAction";
import { INTEGRATION_SETUP_RETURN_PATH_KEY } from "@/lib/integrationSetupReturn";
import { createWithGeneratedName } from "@/ui/IntegrationCreateDialog/generatedName";

export async function startSlackOAuth(args: {
  returnTo: string;
  existingNames: Set<string>;
  create: (payload: {
    integrationName: string;
    name: string;
    configuration: Record<string, unknown>;
  }) => Promise<OrganizationsCreateIntegrationResponse>;
}) {
  const { result } = await createWithGeneratedName({
    baseName: "Slack",
    takenNames: args.existingNames,
    create: (name) =>
      args.create({
        integrationName: "slack",
        name,
        configuration: { [INTEGRATION_SETUP_RETURN_PATH_KEY]: args.returnTo },
      }),
  });
  openSlackOAuth(result.integration?.status?.browserAction);
}

export function openSlackOAuth(action: OrganizationsBrowserAction | undefined) {
  if (!isRedirectBrowserAction(action, "slack")) {
    throw new Error("SuperPlane could not open Slack authorization. Try again.");
  }
  followBrowserAction(action, "slack");
}

export function slackOAuthError(search: string): string | undefined {
  switch (new URLSearchParams(search).get("slackError")) {
    case "plan":
      return "The SuperPlane app requires a paid Slack workspace.";
    case "billing":
      return "SuperPlane could not verify the Slack plan. Try again.";
    case "denied":
      return "Slack authorization was canceled.";
    case "workspace":
      return "This Slack workspace cannot be connected here. Select a different workspace or reconnect the existing integration.";
    case "authorization":
      return "SuperPlane could not connect to Slack. Try again.";
    default:
      return undefined;
  }
}
