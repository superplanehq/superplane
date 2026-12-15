import type { OrganizationsBrowserAction } from "@/api-client";

export function isTeamsManifestDownload(action: OrganizationsBrowserAction | undefined): boolean {
  return action?.url?.startsWith("data:application/zip;base64,") ?? false;
}

export function isRedirectBrowserAction(action: OrganizationsBrowserAction | undefined): boolean {
  return !!action?.url && !action.openInNewTab && !isTeamsManifestDownload(action);
}

export function followBrowserAction(action: OrganizationsBrowserAction | undefined): boolean {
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
    const form = document.createElement("form");
    form.method = "POST";
    form.action = action.url;
    form.style.display = "none";
    Object.entries(action.formFields).forEach(([key, value]) => {
      const input = document.createElement("input");
      input.type = "hidden";
      input.name = key;
      input.value = String(value);
      form.appendChild(input);
    });
    document.body.appendChild(form);
    form.submit();
    return true;
  }

  if (action.openInNewTab) {
    window.open(action.url, "_blank", "noopener,noreferrer");
    return true;
  }

  window.location.assign(action.url);
  return true;
}
