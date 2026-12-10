import { describe, expect, it } from "bun:test";
import * as Sentry from "@sentry/react";

// Set the DSN before loading the app so the test uses its Sentry configuration.
const sentryWindow = window as Window & { SUPERPLANE_SENTRY_DSN?: string };
const previousClient = Sentry.getClient();
sentryWindow.SUPERPLANE_SENTRY_DSN = "https://public@sentry.example.invalid/0";
const {
  IGNORED_CONSOLE_MESSAGES,
  isIgnoredConsoleMessage,
  filterSentryEvent,
  isMonacoCanceledEvent,
  isMonacoClipboardDeniedEvent,
  normalizeApiRouteTemplate,
  normalizeSentryFingerprint,
} = await import("./sentry").finally(() => {
  delete sentryWindow.SUPERPLANE_SENTRY_DSN;
});
const appClient = Sentry.getClient();

const USER_AGENT_PERMISSION_DENIAL =
  "The request is not allowed by the user agent or the platform in the current context, possibly because the user denied permission.";

function buildEvent(value: string | undefined, filenames: string[], type?: string): Sentry.ErrorEvent {
  return {
    exception: {
      values: [
        {
          type,
          value,
          stacktrace: {
            frames: filenames.map((filename) => ({ filename })),
          },
        },
      ],
    },
  } as Sentry.ErrorEvent;
}

describe("isIgnoredConsoleMessage", () => {
  it("ignores Dash0 telemetry export failures", () => {
    expect(isIgnoredConsoleMessage("Failed to send telemetry to https://dash0")).toBe(true);
    expect(isIgnoredConsoleMessage("Error sending telemetry to https://dash0")).toBe(true);
    expect(isIgnoredConsoleMessage("Failed to fetch")).toBe(true);
  });

  it("ignores the Vue Devtools browser-extension conflict message", () => {
    expect(
      isIgnoredConsoleMessage(
        "Another version of Vue Devtools seems to be installed. Please enable only one version at a time.",
      ),
    ).toBe(true);
  });

  it("ignores Monaco unknown-touch warnings, including the Sentry object suffix", () => {
    expect(isIgnoredConsoleMessage("move of an UNKNOWN touch")).toBe(true);
    expect(isIgnoredConsoleMessage("end of an UNKNOWN touch")).toBe(true);
    expect(isIgnoredConsoleMessage("move of an UNKNOWN touch [object Touch]")).toBe(true);
    expect(isIgnoredConsoleMessage("end of an UNKNOWN touch [object Touch]")).toBe(true);
    expect(isIgnoredConsoleMessage("move of a known touch")).toBe(false);
  });

  it("keeps genuine application console messages", () => {
    expect(isIgnoredConsoleMessage("Something actually broke")).toBe(false);
    expect(isIgnoredConsoleMessage("Unexpected token in JSON")).toBe(false);
  });

  it("returns false for non-string messages", () => {
    expect(isIgnoredConsoleMessage(undefined)).toBe(false);
    expect(isIgnoredConsoleMessage(null)).toBe(false);
    expect(isIgnoredConsoleMessage(42)).toBe(false);
  });
});

describe("isMonacoCanceledEvent", () => {
  it("ignores a Canceled rejection whose frames come from an app monaco-editor asset", () => {
    const event = buildEvent("Canceled", ["https://app.superplane.com/assets/monaco-editor-a1b2c3d4.js"]);

    expect(isMonacoCanceledEvent(event)).toBe(true);
  });

  it("ignores a Canceled rejection whose frames all come from monaco-editor", () => {
    const event = buildEvent("Canceled", [
      "https://cdn.jsdelivr.net/npm/monaco-editor@0.52.2/esm/vs/base/common/async.js",
      "https://cdn.jsdelivr.net/npm/monaco-editor@0.52.2/esm/vs/editor/browser/services/clipboardService.js",
    ]);

    expect(isMonacoCanceledEvent(event)).toBe(true);
  });

  it("ignores a Canceled rejection with a mix of monaco-editor and @sentry frames", () => {
    const event = buildEvent("Canceled", [
      "https://cdn.jsdelivr.net/npm/monaco-editor@0.52.2/esm/vs/base/common/async.js",
      "node_modules/@sentry/browser/build/npm/esm/instrument.js",
    ]);

    expect(isMonacoCanceledEvent(event)).toBe(true);
  });

  it("keeps a Canceled rejection that includes an application frame", () => {
    const event = buildEvent("Canceled", [
      "https://cdn.jsdelivr.net/npm/monaco-editor@0.52.2/esm/vs/base/common/async.js",
      "web_src/src/components/TextFieldRenderer.tsx",
    ]);

    expect(isMonacoCanceledEvent(event)).toBe(false);
  });

  it("keeps a Canceled rejection with no frames", () => {
    const event = buildEvent("Canceled", []);

    expect(isMonacoCanceledEvent(event)).toBe(false);
  });

  it("keeps events whose exception value is not exactly Canceled", () => {
    const event = buildEvent("Some other error", [
      "https://cdn.jsdelivr.net/npm/monaco-editor@0.52.2/esm/vs/base/common/async.js",
    ]);

    expect(isMonacoCanceledEvent(event)).toBe(false);
  });
});

describe("isMonacoClipboardDeniedEvent", () => {
  it("drops a Safari clipboard denial whose stack mixes the editor with telemetry frames", () => {
    const event = buildEvent(
      USER_AGENT_PERMISSION_DENIAL,
      [
        "../../../../../web_src/node_modules/monaco-editor/esm/vs/platform/clipboard/browser/clipboardService.js",
        "../../../../../web_src/node_modules/@dash0/sdk-web/dist/dash0.js",
        "../../../../../web_src/node_modules/@sentry/browser/build/npm/esm/helpers.js",
      ],
      "NotAllowedError",
    );

    expect(isMonacoClipboardDeniedEvent(event)).toBe(true);
  });

  it("drops a Safari clipboard denial from a hashed monaco-editor asset", () => {
    const event = buildEvent(
      USER_AGENT_PERMISSION_DENIAL,
      [
        "https://assets.superplane.com/releases/2980385e0d934a8f0426c201cbd547dc6961b80a/assets/monaco-editor-Cai9_Aq9.js",
      ],
      "NotAllowedError",
    );

    expect(isMonacoClipboardDeniedEvent(event)).toBe(true);
  });

  it("keeps a permission denial whose stack has no editor frame", () => {
    const event = buildEvent(
      USER_AGENT_PERMISSION_DENIAL,
      ["web_src/src/components/CopyButton.tsx"],
      "NotAllowedError",
    );

    expect(isMonacoClipboardDeniedEvent(event)).toBe(false);
  });

  it("keeps a non-permission error from the editor", () => {
    const event = buildEvent(
      "Failed to read clipboard",
      ["https://assets.superplane.com/releases/abc/assets/monaco-editor-Cai9_Aq9.js"],
      "Error",
    );

    expect(isMonacoClipboardDeniedEvent(event)).toBe(false);
  });
});

function buildMessageEvent(message: string, requestUrl?: string): Sentry.Event {
  return {
    message,
    request: requestUrl ? { url: requestUrl } : undefined,
  } as Sentry.Event;
}

describe("normalizeApiRouteTemplate", () => {
  it("replaces the organization slug with a placeholder", () => {
    expect(normalizeApiRouteTemplate("/api/v1/organizations/superplane/byok-models")).toBe(
      "/api/v1/organizations/{org}/byok-models",
    );
  });

  it("replaces a UUID organization id with the same placeholder", () => {
    expect(normalizeApiRouteTemplate("/api/v1/organizations/3ee1aa47-3a60-4c1f-b645-0b9859ab91f8/byok-models")).toBe(
      "/api/v1/organizations/{org}/byok-models",
    );
  });

  it("collapses UUID segments in other api paths", () => {
    expect(normalizeApiRouteTemplate("/api/v1/canvases/3ee1aa47-3a60-4c1f-b645-0b9859ab91f8/runs")).toBe(
      "/api/v1/canvases/{id}/runs",
    );
  });

  it("returns undefined for paths outside /api/v1/", () => {
    expect(normalizeApiRouteTemplate("/login")).toBeUndefined();
  });
});

describe("normalizeSentryFingerprint", () => {
  it("groups a slug URL and a UUID URL for the same route into one fingerprint", () => {
    const slugEvent = buildMessageEvent(
      "GET /api/v1/organizations/superplane/byok-models failed: 500",
      "https://app.superplane.com/api/v1/organizations/superplane/byok-models",
    );
    const uuidEvent = buildMessageEvent(
      "GET /api/v1/organizations/3ee1aa47-3a60-4c1f-b645-0b9859ab91f8/byok-models failed: 500",
      "https://app.superplane.com/api/v1/organizations/3ee1aa47-3a60-4c1f-b645-0b9859ab91f8/byok-models",
    );

    const normalizedSlug = normalizeSentryFingerprint(slugEvent);
    const normalizedUuid = normalizeSentryFingerprint(uuidEvent);

    expect(normalizedSlug.fingerprint).toBeDefined();
    expect(normalizedSlug.fingerprint).toEqual(normalizedUuid.fingerprint);
  });

  it("derives the api path from the message when no request url is set", () => {
    const event = buildMessageEvent("GET /api/v1/organizations/superplane/byok-models failed: 500");

    const normalized = normalizeSentryFingerprint(event);

    expect(normalized.fingerprint).toEqual(["http-error", "UNKNOWN", "/api/v1/organizations/{org}/byok-models", "500"]);
  });

  it("leaves unrelated events unchanged", () => {
    const event = buildMessageEvent("Something unrelated went wrong");

    const normalized = normalizeSentryFingerprint(event);

    expect(normalized.fingerprint).toBeUndefined();
    expect(normalized).toEqual(event);
  });

  it("does not override an existing fingerprint", () => {
    const event = {
      ...buildMessageEvent(
        "GET /api/v1/organizations/superplane/byok-models failed: 500",
        "/api/v1/organizations/superplane/byok-models",
      ),
      fingerprint: ["custom"],
    } as Sentry.Event;

    const normalized = normalizeSentryFingerprint(event);

    expect(normalized.fingerprint).toEqual(["custom"]);
  });
});

function loggedPermissionDenial(filenames: string[]): DOMException {
  const error = new DOMException(USER_AGENT_PERMISSION_DENIAL, "NotAllowedError");
  error.stack = [
    `NotAllowedError: ${USER_AGENT_PERMISSION_DENIAL}`,
    ...filenames.map((filename) => `    at writeText (${filename}:10:20)`),
  ].join("\n");
  return error;
}

function unknownTouch(): object {
  return Object.defineProperty({}, Symbol.toStringTag, { value: "Touch" });
}

it("excludes Locator compatibility warnings from Sentry events and console breadcrumbs", async () => {
  if (!appClient || appClient === previousClient) {
    throw new Error("The app did not initialize a Sentry client");
  }

  try {
    const captured: Sentry.ErrorEvent[] = [];
    const options = appClient.getOptions();
    const beforeSend = options.beforeSend;
    options.beforeSend = async (event, hint) => {
      const filtered = beforeSend ? await beforeSend(event, hint) : event;
      if (filtered) {
        captured.push(filtered);
      }
      return null;
    };

    const unrelatedWarning = "A signup request took longer than expected";
    const locatorWarning = "[locator-js] Could not find the source file";
    const appError = "Could not load the welcome page";

    console.warn(
      "[locatorjs]: loading: Unsupported React renderer, only bundle type 1 (development) is supported but 0 (production) is found",
    );
    console.warn("[locator-js] React instance (react-dom v19.2.8) is not supported");
    console.warn("[locator-js] React instance (react-dom v20.1.0) is not supported");
    console.warn(unrelatedWarning);
    console.warn(locatorWarning);
    console.error(appError);

    expect(await appClient.flush(2000)).toBe(true);

    const errorBreadcrumbs = captured
      .find((event) => event.message === appError)
      ?.breadcrumbs?.filter((breadcrumb) => breadcrumb.category === "console" && breadcrumb.level === "warning")
      .map((breadcrumb) => breadcrumb.message);
    expect({ messages: captured.map((event) => event.message), errorBreadcrumbs }).toEqual({
      messages: [unrelatedWarning, locatorWarning, appError],
      errorBreadcrumbs: [unrelatedWarning, locatorWarning],
    });
  } finally {
    await appClient.close(0);
    Sentry.getCurrentScope().setClient(previousClient);
    Sentry.getIsolationScope().clearBreadcrumbs();
  }
});

describe("captureConsole editor clipboard denials", () => {
  it("drops the denial Sentry builds from a logged editor error", async () => {
    const kept: string[][] = [];
    const client = Sentry.init({
      dsn: "https://public@o0.ingest.sentry.io/0",
      autoSessionTracking: false,
      sendClientReports: false,
      beforeSend(event) {
        const filtered = filterSentryEvent(event);
        if (!filtered) {
          return null;
        }

        const frames = filtered.exception?.values?.[0]?.stacktrace?.frames ?? [];
        kept.push(frames.map((frame) => frame.filename ?? ""));
        return null;
      },
      integrations: [
        Sentry.captureConsoleIntegration({
          levels: ["warn", "error"],
        }),
      ],
    });

    expect(client).toBeDefined();

    try {
      console.error(
        loggedPermissionDenial([
          "../../../../../web_src/node_modules/monaco-editor/esm/vs/platform/clipboard/browser/clipboardService.js",
          "../../../../../web_src/node_modules/@dash0/sdk-web/dist/dash0.js",
          "../../../../../web_src/node_modules/@sentry/browser/build/npm/esm/helpers.js",
        ]),
      );
      console.error(loggedPermissionDenial(["web_src/src/components/CopyButton.tsx"]));

      await Sentry.flush(2000);

      expect(kept).toEqual([["web_src/src/components/CopyButton.tsx"]]);
    } finally {
      await client?.close(0);
    }
  });
});

describe("captureConsole unknown-touch warnings", () => {
  it("drops the warning Sentry builds from a two-argument console call", async () => {
    const captured: string[] = [];
    const client = Sentry.init({
      dsn: "https://public@o0.ingest.sentry.io/0",
      autoSessionTracking: false,
      sendClientReports: false,
      ignoreErrors: IGNORED_CONSOLE_MESSAGES,
      beforeSend(event) {
        if (event.message) {
          captured.push(event.message);
        }
        return null;
      },
      integrations: [
        Sentry.captureConsoleIntegration({
          levels: ["warn", "error"],
        }),
      ],
    });

    expect(client).toBeDefined();

    try {
      const touch = unknownTouch();
      console.warn("move of an UNKNOWN touch", touch);
      console.warn("end of an UNKNOWN touch", touch);
      console.warn("Something actually broke");

      await Sentry.flush(2000);

      expect(captured).toEqual(["Something actually broke"]);
    } finally {
      await client?.close(0);
    }
  });
});
