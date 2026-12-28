export type SsoDiscovery = {
  ssoAvailable: boolean;
  startUrl?: string;
  required?: boolean;
};

export type SsoDiscoveryResult =
  | { status: "available"; startUrl: string; required: boolean }
  | { status: "unavailable" }
  | { status: "error" };

export type EmailFirstSsoDecision = { kind: "continue" } | { kind: "prompt"; startUrl: string; required: boolean };

function isInviteDestination(path: string): boolean {
  const match = /^\/([^/]+)\/[^/]+\/*$/.exec(path);
  if (!match) return false;
  try {
    const route = decodeURIComponent(match[1]).toLowerCase();
    return route === "invite" || route === "invitations";
  } catch {
    return false;
  }
}

export async function discoverSso(email: string, destination?: string): Promise<SsoDiscoveryResult> {
  try {
    const response = await fetch("/auth/sso/discover", {
      method: "POST",
      headers: { "Content-Type": "application/json", Accept: "application/json" },
      body: JSON.stringify({ email, destination }),
    });
    if (!response.ok) {
      return { status: "error" };
    }
    const body = (await response.json()) as SsoDiscovery;
    if (body.ssoAvailable && body.startUrl) {
      return { status: "available", startUrl: body.startUrl, required: Boolean(body.required) };
    }
    return { status: "unavailable" };
  } catch {
    return { status: "error" };
  }
}

export async function resolveEmailFirstSso(input: {
  email: string;
  signup: boolean;
  ssoEnabled: boolean;
  redirect?: string;
}): Promise<EmailFirstSsoDecision> {
  if (input.signup || !input.ssoEnabled) {
    return { kind: "continue" };
  }
  const destination = input.redirect ? new URL(input.redirect, window.location.origin).pathname : undefined;
  // Neither invite route participates in automatic discovery. Keep the token out of the request.
  if (destination && isInviteDestination(destination)) {
    return { kind: "continue" };
  }
  const discovery = await discoverSso(input.email, destination);
  if (discovery.status !== "available") {
    return { kind: "continue" };
  }
  return { kind: "prompt", startUrl: discovery.startUrl, required: discovery.required };
}

export function ssoStartHref(startUrl: string, email: string, redirect: string): string {
  const url = new URL(startUrl, window.location.origin);
  if (email) {
    url.searchParams.set("login_hint", email);
  }
  if (redirect) {
    url.searchParams.set("redirect", redirect);
  }
  return `${url.pathname}${url.search}`;
}
