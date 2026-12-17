import webhookIcon from "@/assets/icons/webhook.svg";
import { isLineIntakeSourceId, type LineIntakeSourceId } from "../pages/lineIntakeModel";
import { prFeedbackVCSIcon } from "../pages/prFeedbackSettingsModel";
import type { ColumnAutomation } from "./columnAutomations";
import type { ColumnAutomationApp } from "./customColumnAutomations";

export type ExternalEvent = { source: string; event: string; icon: string };

const webhook = { source: "Webhook", event: "Request received", icon: webhookIcon };

const intakeEvents: Record<LineIntakeSourceId, string> = {
  "github-issues": "Issue",
  "dependabot-alerts": "Alert",
  "jira-issues": "Issue",
  "sentry-exceptions": "Exception",
  "pagerduty-incidents": "Incident",
  datadog: "Error Tracking alert",
  "linear-issues": "Issue created",
  "slack-mentions": "App mentioned",
  webhook: webhook.event,
};

export function automationExternalEvents(
  card: ColumnAutomation,
  app?: ColumnAutomationApp,
  vcsProvider?: string,
): ExternalEvent[] {
  const pr = (event: string) => {
    const { iconAlt, iconSrc } = prFeedbackVCSIcon(vcsProvider);
    return { source: iconAlt, event, icon: iconSrc };
  };
  switch (card.kind) {
    case "intake":
      return [
        {
          source: card.iconAlt,
          event: isLineIntakeSourceId(card.catalogId) ? intakeEvents[card.catalogId] : card.trigger,
          icon: card.iconSrc,
        },
      ];
    case "pr-discussion":
      return [pr("PR comment")];
    case "pr-checks":
      return [pr("PR check failed")];
    case "pr-closure":
      return [pr(vcsProvider === "bitbucket" ? "PR merged or declined" : "PR merged or closed")];
    case "risk-score":
    case "visual-evidence":
      return [pr("PR opened or updated")];
    case "custom-verification":
      return customEvents(card, app, pr);
    default:
      return [];
  }
}

function customEvents(
  card: ColumnAutomation,
  app: ColumnAutomationApp | undefined,
  pr: (event: string) => ExternalEvent,
) {
  const modes = app?.customAutomationTriggers?.length
    ? app.customAutomationTriggers.map((trigger) => trigger.mode)
    : [app?.customAutomationMode];
  const events: ExternalEvent[] = [];
  if (modes.includes("webhook")) events.push(webhook);
  if (modes.includes("pr_opened")) events.push(pr("PR opened"));
  if (modes.includes("pr_updated") || (card.columnKey === "verify" && modes.includes("automatic"))) {
    events.push(pr("New PR commit"));
  }
  return events;
}
