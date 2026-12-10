import type { MeClaudeConnection } from "@/api-client";

export type ClaudeSignInPhase = "start" | "starting" | "code" | "verifying" | "ready";

/** Names the step of the runner sign-in that the member sees. */
export function claudeSignInPhase(connection: MeClaudeConnection | undefined): ClaudeSignInPhase {
  if (connection?.status === "ready") return "ready";
  if (connection?.status !== "pending") return "start";
  if (connection.codeSubmitted) return "verifying";
  if (connection.authorizeUrl) return "code";
  return "starting";
}

function formatClaudeExpiry(expiresAt?: string): string {
  if (!expiresAt) return "";
  return new Date(expiresAt).toLocaleDateString(undefined, { year: "numeric", month: "long", day: "numeric" });
}

export function claudeStatusText(loading: boolean, connection: MeClaudeConnection | undefined): string {
  if (loading) return "Loading Claude connection...";
  switch (connection?.status) {
    case "ready":
      return connection.expiresAt
        ? `Connected. Valid until ${formatClaudeExpiry(connection.expiresAt)}.`
        : "Connected.";
    case "pending":
      return "Sign-in in progress";
    case "reconnect_required":
      return "Reconnect required. Claude did not accept the saved token.";
    default:
      return "Not connected";
  }
}

export function claudeConnectLabel(connection: MeClaudeConnection | undefined): string {
  if (connection?.status === "ready" || connection?.status === "reconnect_required") return "Reconnect Claude";
  if (connection?.status === "pending") return "Continue sign-in";
  return "Connect Claude";
}
