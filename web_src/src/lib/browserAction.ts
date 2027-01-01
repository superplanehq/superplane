import type { OrganizationsBrowserAction } from "@/api-client";

export function isTeamsManifestDownload(action: OrganizationsBrowserAction | undefined): boolean {
  return action?.url?.startsWith("data:application/zip;base64,") ?? false;
}

export function isRedirectBrowserAction(
  action: OrganizationsBrowserAction | undefined,
  providerName?: string,
): boolean {
  return !!action?.url && !opensInNewTab(action, providerName) && !isTeamsManifestDownload(action);
}

function opensInNewTab(action: OrganizationsBrowserAction, providerName?: string): boolean {
  if (action.openInNewTab) return true;
  if (!action.url || action.method?.toUpperCase() === "POST" || !providerName) return false;

  // Older saved actions lack the flag. Match manual setup URLs without matching OAuth redirects.
  try {
    return isManualSetupURL(new URL(action.url), providerName);
  } catch {
    return false;
  }
}

function isManualSetupURL(url: URL, providerName: string): boolean {
  if (url.protocol !== "https:" && url.protocol !== "http:") return false;

  switch (providerName) {
    case "slack":
      return url.hostname === "api.slack.com" && url.pathname === "/apps" && url.searchParams.get("new_app") === "1";
    case "gitlab":
      return url.pathname.endsWith("/-/user_settings/applications");
    case "linear":
      return url.hostname === "linear.app" && url.pathname === "/settings/api/applications/new";
    case "sentry":
      return /\/settings\/(?:[^/]+\/developer-settings\/(?:new-internal\/)?)?$/.test(url.pathname);
    case "teams":
      return (
        url.hostname === "portal.azure.com" && url.hash === "#view/Microsoft_AAD_RegisteredApps/ApplicationsListBlade"
      );
    default:
      return false;
  }
}

export function followBrowserAction(action: OrganizationsBrowserAction | undefined, providerName?: string): boolean {
  if (!action?.url) return false;

  if (isTeamsManifestDownload(action)) {
    const link = document.createElement("a");
    link.href = action.url;
    link.download = "teams-manifest.zip";
    document.body.appendChild(link);
    link.click();
    link.remove();
    return true;
  }

  if (action.method?.toUpperCase() === "POST" && action.formFields) {
    submitBrowserActionForm(action.url, action.formFields, action.openInNewTab);
    return true;
  }

  if (opensInNewTab(action, providerName)) {
    window.open(action.url, "_blank", "noopener,noreferrer");
    return true;
  }

  window.location.assign(action.url);
  return true;
}

function submitBrowserActionForm(url: string, fields: Record<string, string>, openInNewTab?: boolean) {
  const form = document.createElement("form");
  form.method = "POST";
  form.action = url;
  if (openInNewTab) {
    form.target = "_blank";
    form.rel = "noopener noreferrer";
  }
  form.style.display = "none";
  Object.entries(fields).forEach(([key, value]) => {
    const input = document.createElement("input");
    input.type = "hidden";
    input.name = key;
    input.value = String(value);
    form.appendChild(input);
  });
  document.body.appendChild(form);
  form.submit();
}
