import { afterEach, beforeEach, describe, expect, it, mock } from "bun:test";
import { ACCOUNT_BLOCKED_MESSAGE } from "@/lib/account-blocked";
import { client } from "@/api-client/client.gen";
import { FIREWALL_BLOCKED_MESSAGE } from "@/lib/errors";
import { setSupportSessionActive, SUPPORT_SESSION_READ_ONLY_MESSAGE } from "@/lib/supportSession";

describe("api-interceptor", () => {
  let originalFetch: typeof globalThis.fetch;
  let locationHref: string;
  let pathname = "/dashboard";
  let search = "?tab=overview";
  let hash = "";

  beforeEach(() => {
    originalFetch = globalThis.fetch;
    locationHref = "http://localhost/dashboard?tab=overview";
    pathname = "/dashboard";
    search = "?tab=overview";
    hash = "";

    Object.defineProperty(window, "location", {
      configurable: true,
      enumerable: true,
      value: {
        get pathname() {
          return pathname;
        },
        get search() {
          return search;
        },
        get hash() {
          return hash;
        },
        origin: "http://localhost",
        get href() {
          return locationHref;
        },
        set href(value: string) {
          locationHref = value;
        },
      },
    });
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  it("preserves the CLI approval URL when the approval requires SSO", async () => {
    pathname = "/cli/authorize/request-1";
    search = "";
    locationHref = "http://localhost/cli/authorize/request-1";
    globalThis.fetch = mock().mockResolvedValue(
      new Response(JSON.stringify({ code: "sso_required", startUrl: "/auth/sso/conn/start" }), {
        status: 401,
        headers: { "X-SuperPlane-SSO-Start": "/auth/sso/conn/start" },
      }),
    );
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    await expect(globalThis.fetch("/account/cli/authorize/request-1")).rejects.toThrow("SSO required");
    expect(locationHref).toBe("/auth/sso/conn/start?redirect=%2Fcli%2Fauthorize%2Frequest-1");
  });

  it("keeps the page fragment in the SSO return URL", async () => {
    pathname = "/x";
    search = "?y=1";
    hash = "#z";
    locationHref = "http://localhost/x?y=1#z";
    globalThis.fetch = mock().mockResolvedValue(
      new Response(JSON.stringify({ code: "sso_required", startUrl: "/auth/sso/conn/start" }), {
        status: 401,
        headers: { "X-SuperPlane-SSO-Start": "/auth/sso/conn/start" },
      }),
    );
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    await expect(globalThis.fetch("/api/me")).rejects.toThrow("SSO required");
    expect(locationHref).toBe("/auth/sso/conn/start?redirect=%2Fx%3Fy%3D1%23z");
  });

  it("does not redirect again when the browser is already on the SSO start path", async () => {
    pathname = "/auth/sso/conn/start";
    locationHref = "http://localhost/auth/sso/conn/start";
    globalThis.fetch = mock().mockResolvedValue(
      new Response("", { status: 401, headers: { "X-SuperPlane-SSO-Start": "/auth/sso/conn/start" } }),
    );
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    await expect(globalThis.fetch("/api/me")).rejects.toThrow("SSO required");
    expect(locationHref).toBe("http://localhost/auth/sso/conn/start");
  });

  it("redirects unauthorized api requests on non-auth routes", async () => {
    globalThis.fetch = mock().mockResolvedValue(new Response("", { status: 401 }));
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    await expect(globalThis.fetch("/api/me")).rejects.toThrow("Unauthorized");
    expect(locationHref).toBe("/login?redirect=%2Fdashboard%3Ftab%3Doverview");
  });

  it("redirects blocked api requests to the login message", async () => {
    globalThis.fetch = mock().mockResolvedValue(new Response(ACCOUNT_BLOCKED_MESSAGE, { status: 403 }));
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    await expect(globalThis.fetch("/api/me")).rejects.toThrow(ACCOUNT_BLOCKED_MESSAGE);
    expect(locationHref).toBe("/login?auth_error=account_blocked");
  });

  it("redirects blocked account-session requests", async () => {
    globalThis.fetch = mock().mockResolvedValue(new Response(ACCOUNT_BLOCKED_MESSAGE, { status: 403 }));
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    const paths = [
      "/account",
      "/account/limits",
      "/account/onboarding",
      "/account/password",
      "/account/experimental-features",
      "/organizations",
    ];
    for (const path of paths) {
      await expect(globalThis.fetch(path)).rejects.toThrow(ACCOUNT_BLOCKED_MESSAGE);
      expect(locationHref).toBe("/login?auth_error=account_blocked");
    }
  });

  it("leaves unrelated forbidden responses unchanged", async () => {
    globalThis.fetch = mock().mockResolvedValue(new Response("Forbidden", { status: 403 }));
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    const response = await globalThis.fetch("/api/me");
    expect(response.status).toBe(403);
    expect(locationHref).toBe("http://localhost/dashboard?tab=overview");
  });

  it("does not redirect non-api requests", async () => {
    globalThis.fetch = mock().mockResolvedValue(new Response("", { status: 401 }));
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    const response = await globalThis.fetch("/assets/logo.svg");
    expect(response.status).toBe(401);
    expect(locationHref).toBe("http://localhost/dashboard?tab=overview");
  });

  it("does not hard-redirect the account session probe on 401", async () => {
    globalThis.fetch = mock().mockResolvedValue(new Response("", { status: 401 }));
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    const response = await globalThis.fetch("/account");
    expect(response.status).toBe(401);
    expect(locationHref).toBe("http://localhost/dashboard?tab=overview");
  });

  it("redirects an expired member session on a public line URL", async () => {
    pathname = "/demo/workspaces/newwo/lines/fb0e0e21-8d19-4b3e-ac3f-cfe1cc54f4d7";
    search = "";
    locationHref = "http://localhost" + pathname;
    globalThis.fetch = mock().mockResolvedValue(new Response("", { status: 401 }));
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    await expect(globalThis.fetch("/api/v1/me")).rejects.toThrow("Unauthorized");
    expect(locationHref).toBe(
      "/login?redirect=%2Fdemo%2Fworkspaces%2Fnewwo%2Flines%2Ffb0e0e21-8d19-4b3e-ac3f-cfe1cc54f4d7",
    );
  });

  it("redirects organization list 401 outside a public line", async () => {
    globalThis.fetch = mock().mockResolvedValue(new Response("", { status: 401 }));
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    await expect(globalThis.fetch("/organizations")).rejects.toThrow("Unauthorized");
    expect(locationHref).toBe("/login?redirect=%2Fdashboard%3Ftab%3Doverview");
  });

  it("does not redirect guest probes on a public line URL", async () => {
    pathname = "/demo/workspaces/newwo/lines/fb0e0e21-8d19-4b3e-ac3f-cfe1cc54f4d7";
    search = "";
    locationHref = "http://localhost" + pathname;
    globalThis.fetch = mock().mockResolvedValue(new Response("", { status: 401 }));
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    for (const path of ["/account", "/organizations", "/account/experimental-features"]) {
      const response = await globalThis.fetch(path);
      expect(response.status).toBe(401);
      expect(locationHref).toBe("http://localhost/demo/workspaces/newwo/lines/fb0e0e21-8d19-4b3e-ac3f-cfe1cc54f4d7");
    }
  });

  it("does not redirect auth routes", async () => {
    pathname = "/login";
    search = "";
    globalThis.fetch = mock().mockResolvedValue(new Response("", { status: 401 }));
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();

    await expect(globalThis.fetch("/api/me")).rejects.toThrow("Unauthorized");
    expect(locationHref).toBe("http://localhost/dashboard?tab=overview");
  });

  it("wraps fetch only once", async () => {
    const baseFetch = mock().mockResolvedValue(new Response("", { status: 200 }));
    globalThis.fetch = baseFetch;
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");

    setupApiInterceptor();
    const wrappedFetch = globalThis.fetch;
    setupApiInterceptor();

    expect(globalThis.fetch).toBe(wrappedFetch);
  });

  it.each([
    ["Not Found", 404, "Not Found"],
    [JSON.stringify({ message: "Canvas not found", code: "NOT_FOUND" }), 404, "Canvas not found"],
    [JSON.stringify({ message: "Invalid request", code: "INVALID_ARGUMENT" }), 400, "Invalid request"],
  ])("rejects API failure %s with an Error and preserves the status", async (body, status, message) => {
    globalThis.fetch = mock().mockResolvedValue(new Response(body, { status }));
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");
    setupApiInterceptor();

    const failure = client.get({ url: "http://localhost/api/v1/canvases/missing" });
    await expect(failure).rejects.toBeInstanceOf(Error);
    await expect(failure).rejects.toMatchObject({ message, status });
    if (body.startsWith("{")) {
      await expect(failure).rejects.toMatchObject({ code: JSON.parse(body).code });
    }
    expect(locationHref).toBe("http://localhost/dashboard?tab=overview");
  });

  const gatewayMessage = "SuperPlane could not complete the request. Try again.";
  it.each([
    {
      name: "a gateway page with a doctype",
      body: '<!DOCTYPE html><html><a href="https://www.cloudflare.com/5xx-error-landing">Bad gateway</a></html>',
      status: 502,
      contentType: "text/html; charset=UTF-8",
      message: gatewayMessage,
    },
    {
      name: "an HTML-root page served as plain text",
      body: "\n<HTML><body>Bad gateway</body></HTML>",
      status: 502,
      contentType: "text/plain",
      message: gatewayMessage,
    },
    {
      name: "a firewall page",
      body: "<!doctype html><title>403 Forbidden</title>",
      status: 403,
      contentType: "text/html",
      message: FIREWALL_BLOCKED_MESSAGE,
    },
  ])("replaces $name with a concise error", async ({ body, status, contentType, message }) => {
    globalThis.fetch = mock().mockResolvedValue(
      new Response(body, { status, headers: { "Content-Type": contentType } }),
    );
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");
    setupApiInterceptor();

    const failure = client.get({ url: "http://localhost/api/v1/canvases" });
    await expect(failure).rejects.toBeInstanceOf(Error);
    await expect(failure).rejects.toMatchObject({ message, status });
  });

  it("retains JSON error metadata without copying an HTML message back onto the error", async () => {
    const details = [{ domain: "superplane.com", reason: "UPSTREAM_UNAVAILABLE" }];
    globalThis.fetch = mock().mockResolvedValue(
      Response.json({ message: "<html>Bad gateway</html>", code: 14, details }, { status: 502 }),
    );
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");
    setupApiInterceptor();

    await expect(client.get({ url: "http://localhost/api/v1/canvases" })).rejects.toMatchObject({
      message: gatewayMessage,
      status: 502,
      code: 14,
      details,
    });
  });

  describe("in a support session", () => {
    beforeEach(() => {
      setSupportSessionActive(true);
    });

    afterEach(() => {
      setSupportSessionActive(false);
    });

    it.each([
      ["POST", "/api/v1/canvases"],
      ["PUT", "/api/v1/canvases/c1"],
      ["PATCH", "/account"],
      ["DELETE", "/api/v1/secrets/s1"],
      ["POST", "/admin/api/accounts/a1/block"],
    ])("rejects %s %s before it reaches the server", async (method, path) => {
      const baseFetch = mock().mockResolvedValue(new Response("", { status: 200 }));
      globalThis.fetch = baseFetch;
      const { setupApiInterceptor } = await import("@/lib/api-interceptor");
      setupApiInterceptor();

      const response = await globalThis.fetch(path, { method });

      expect(response.status).toBe(403);
      expect(await response.text()).toBe(SUPPORT_SESSION_READ_ONLY_MESSAGE);
      expect(baseFetch).not.toHaveBeenCalled();
    });

    it("rejects a write passed as a Request object", async () => {
      const baseFetch = mock().mockResolvedValue(new Response("", { status: 200 }));
      globalThis.fetch = baseFetch;
      const { setupApiInterceptor } = await import("@/lib/api-interceptor");
      setupApiInterceptor();

      const response = await globalThis.fetch(new Request("http://localhost/api/v1/canvases", { method: "POST" }));

      expect(response.status).toBe(403);
      expect(baseFetch).not.toHaveBeenCalled();
    });

    it.each([
      ["GET", "/api/v1/canvases"],
      ["POST", "/admin/api/support-session/end"],
      ["POST", "/api/v1/factories/f1/scheduled-intake/preview"],
    ])("allows %s %s", async (method, path) => {
      const baseFetch = mock().mockResolvedValue(new Response("", { status: 200 }));
      globalThis.fetch = baseFetch;
      const { setupApiInterceptor } = await import("@/lib/api-interceptor");
      setupApiInterceptor();

      const response = await globalThis.fetch(path, { method });

      expect(response.status).toBe(200);
      expect(baseFetch).toHaveBeenCalledTimes(1);
    });

    it("does not block writes to other origins", async () => {
      const baseFetch = mock().mockResolvedValue(new Response("", { status: 200 }));
      globalThis.fetch = baseFetch;
      const { setupApiInterceptor } = await import("@/lib/api-interceptor");
      setupApiInterceptor();

      await globalThis.fetch("https://example.com/collect", { method: "POST" });

      expect(baseFetch).toHaveBeenCalledTimes(1);
    });
  });

  it("allows writes when no support session is active", async () => {
    const baseFetch = mock().mockResolvedValue(new Response("", { status: 200 }));
    globalThis.fetch = baseFetch;
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");
    setupApiInterceptor();

    const response = await globalThis.fetch("/api/v1/canvases", { method: "POST" });

    expect(response.status).toBe(200);
    expect(baseFetch).toHaveBeenCalledTimes(1);
  });

  it("preserves an existing network Error", async () => {
    const error = new Error("Network unavailable");
    globalThis.fetch = mock().mockRejectedValue(error);
    const { setupApiInterceptor } = await import("@/lib/api-interceptor");
    setupApiInterceptor();

    await expect(client.get({ url: "http://localhost/api/v1/canvases/missing" })).rejects.toBe(error);
  });
});
