const INVITATION_PATH = /^(\/?(?:invite|invitations|api\/v1\/(?:invitations|invite-links))\/)[^/]+/i;
const AUTH_CALLBACK = /(?:^|\/)(?:auth\/magic-code\/verify|auth\/(?:[^/]+\/)+callback)\/?$/i;
const CALLBACK_CREDENTIAL = /^(?:token|code|state|access_token|id_token|refresh_token|oauth_token|oauth_verifier)$/i;
const URL_PARTS = /^((?:[\w+.-]+:)?\/\/[^/?#]*)?([^?#]*)(\?[^#]*)?(#.*)?$/s;

export function sanitizeAuthParams(params: URLSearchParams, path: string, redirectDepth = 0): URLSearchParams {
  const clean = new URLSearchParams();
  for (const [key, value] of params) {
    const name = key.toLowerCase();
    if (name === "magic_link_token" || name === "invite_token") continue;
    if (CALLBACK_CREDENTIAL.test(name) && (!path || AUTH_CALLBACK.test(path))) continue;

    if (name === "redirect") {
      // Bound nested redirects without passing an uninspected destination to telemetry.
      if (redirectDepth >= 3) continue;
      clean.append(key, sanitizeRedirect(value, redirectDepth + 1));
      continue;
    }

    clean.append(key, value);
  }
  return clean;
}

function sanitizeRedirect(value: string, depth: number): string {
  // A structured query field can contain a redirect that is still URL-encoded.
  if (/^(%2f|https?%3a)/i.test(value)) {
    try {
      const decoded = decodeURIComponent(value);
      const clean = sanitizeAuthUrl(decoded, depth);
      return clean === decoded ? value : encodeURIComponent(clean);
    } catch {
      return "[redacted]";
    }
  }
  return sanitizeAuthUrl(value, depth);
}

function sanitizeAuthSuffix(suffix: string, path: string, redirectDepth: number): string {
  if (!suffix) return suffix;

  const params = new URLSearchParams(suffix.slice(1));
  const clean = sanitizeAuthParams(params, path, redirectDepth).toString();
  if (clean === params.toString()) return suffix;
  return clean ? suffix[0] + clean : "";
}

export function sanitizeAuthUrl(value: string, redirectDepth = 0): string {
  // Keep relative URLs relative and retain ordinary query and fragment formatting.
  const match = value.match(URL_PARTS);
  if (!match) return value;

  const [, origin = "", path = "", query = "", fragment = ""] = match;
  if (/^\/?invitations\/sponsorship\/redeem\/?$/i.test(path)) return origin + path;
  const cleanPath = path.replace(INVITATION_PATH, "$1[redacted]");
  return (
    origin +
    cleanPath +
    sanitizeAuthSuffix(query, path, redirectDepth) +
    sanitizeAuthSuffix(fragment, path, redirectDepth)
  );
}

export function authUrlPath(url: string | undefined): string {
  return url?.match(URL_PARTS)?.[2] ?? "";
}
