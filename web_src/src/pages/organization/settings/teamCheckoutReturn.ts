const prefix = "superplane.team-checkout.";
const maxAge = 24 * 60 * 60 * 1000;

export function teamUpgradeReturnPath(path: string, action: string) {
  const url = new URL(path, window.location.origin);
  if (url.origin !== window.location.origin) throw new Error("Invalid Team checkout return path.");
  url.searchParams.delete("subscribed");
  url.searchParams.delete("checkout_id");
  url.searchParams.set("team_action", action);
  return url.pathname + url.search;
}

export function rememberTeamCheckout(
  organizationId: string,
  path: string,
  plan: string,
  checkoutId: string | undefined,
) {
  if (!checkoutId) return;
  try {
    sessionStorage.setItem(prefix + organizationId, JSON.stringify({ path, plan, checkoutId, at: Date.now() }));
  } catch {
    // Polar still has the return path when session storage is unavailable.
  }
}

export function pendingTeamCheckout(
  organizationId: string,
  checkoutId: string | null,
): { path: string; plan: string } | undefined {
  try {
    const value = JSON.parse(sessionStorage.getItem(prefix + organizationId) ?? "null");
    if (
      checkoutId &&
      value?.checkoutId === checkoutId &&
      typeof value.path === "string" &&
      typeof value.plan === "string" &&
      typeof value.at === "number" &&
      Date.now() - value.at < maxAge &&
      value.path.startsWith("/") &&
      !value.path.startsWith("//") &&
      !value.path.includes("\\")
    )
      return value;
  } catch {
    // Ignore an unavailable or outdated browser session.
  }
}

export function forgetTeamCheckout(organizationId: string) {
  try {
    sessionStorage.removeItem(prefix + organizationId);
  } catch {
    /* Storage is optional. */
  }
}
