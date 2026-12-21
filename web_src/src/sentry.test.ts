import { describe, expect, it, spyOn } from "bun:test";

import {
  IGNORED_CONSOLE_MESSAGES,
  Sentry,
  isIgnoredConsoleMessage,
  filterSentryEvent,
  filterSentryBreadcrumb,
  isMonacoCanceledEvent,
  isMonacoClipboardDeniedEvent,
  normalizeApiRouteTemplate,
  normalizeSentryFingerprint,
} from "./sentry";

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

describe("Sentry console noise filtering", () => {
  it("drops known warning reports and breadcrumbs while keeping unrelated console output", async () => {
    const duplicateVersions = [
      "@polkadot/util-crypto has multiple versions, ensure that there is only one installed.",
      "Either remove and explicitly install matching versions or dedupe using your package manager.",
      "The following conflicting packages were found:",
      "\tesm 13.1.1\tnode_modules/@reef-chain/util-lib/dist/module/",
      "\tesm 13.2.1\tnode_modules/@polkadot/util-crypto/",
    ].join("\n");
    const dependencyMismatch = [
      "@polkadot/util requires direct dependencies exactly matching version 13.1.1.",
      "Either remove and explicitly install matching versions or dedupe using your package manager.",
      "The following conflicting packages were found:",
      "\t13.2.1\t@polkadot/x-textdecoder",
      "\t13.2.1\t@polkadot/x-textencoder",
    ].join("\n");
    const unrelatedWarning = "@polkadot/util-crypto initialization failed";
    const applicationError = "Could not load account details";
    const captured: (string | undefined)[] = [];
    const consoleBreadcrumbs: (string | undefined)[] = [];
    const client = Sentry.init({
      dsn: "https://public@o0.ingest.sentry.io/0",
      autoSessionTracking: false,
      sendClientReports: false,
      ignoreErrors: IGNORED_CONSOLE_MESSAGES,
      beforeBreadcrumb(breadcrumb) {
        return breadcrumb.category === "console" && isIgnoredConsoleMessage(breadcrumb.message) ? null : breadcrumb;
      },
      beforeSend(event) {
        captured.push(event.message);
        return null;
      },
      integrations: [
        Sentry.captureConsoleIntegration({
          levels: ["warn", "error"],
        }),
      ],
    });

    expect(client).toBeDefined();
    const stopRecordingBreadcrumbs = client?.on("beforeAddBreadcrumb", ({ category, message }) => {
      if (category === "console") {
        consoleBreadcrumbs.push(message);
      }
    });

    try {
      const touch = unknownTouch();
      console.warn("move of an UNKNOWN touch", touch);
      console.warn("end of an UNKNOWN touch", touch);
      console.warn(duplicateVersions);
      console.warn(dependencyMismatch);
      console.warn(dependencyMismatch.replace("13.1.1", "14.0.0"));
      console.warn(unrelatedWarning);
      console.error(applicationError);

      await Sentry.flush(2000);

      expect(captured).toEqual([unrelatedWarning, applicationError]);
      expect(consoleBreadcrumbs).toEqual([unrelatedWarning, applicationError]);
    } finally {
      stopRecordingBreadcrumbs?.();
      await client?.close(0);
    }
  });
});

describe("captureConsole cross-origin stylesheet warnings", () => {
  it("drops only the reported diagnostic from events and console breadcrumbs", async () => {
    const diagnostic =
      "Cannot get CSS styles from text's parentNode. Error: SecurityError: CSSStyleSheet.cssRules getter: Not allowed to access cross-origin stylesheet";
    const retainedWarnings = [
      "SecurityError: CSSStyleSheet.cssRules getter: Not allowed to access cross-origin stylesheet",
      "Cannot get CSS styles from text's parentNode. Error: TypeError: parentNode is null",
      `Other warning: ${diagnostic}`,
      `${diagnostic} [object Element]`,
      `${diagnostic} with additional details`,
      "Something actually broke",
    ];
    const captured: Sentry.ErrorEvent[] = [];
    const client = Sentry.init({
      dsn: "https://public@o0.ingest.sentry.io/0",
      autoSessionTracking: false,
      sendClientReports: false,
      ignoreErrors: IGNORED_CONSOLE_MESSAGES,
      beforeBreadcrumb: filterSentryBreadcrumb,
      beforeSend(event) {
        const filtered = filterSentryEvent(event);
        if (filtered) {
          captured.push(filtered);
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
    Sentry.getCurrentScope().clearBreadcrumbs();
    Sentry.getIsolationScope().clearBreadcrumbs();

    try {
      console.warn(diagnostic);
      console.warn(diagnostic, document.createTextNode("onboarding"));
      for (const warning of retainedWarnings) {
        console.warn(warning);
      }
      Sentry.addBreadcrumb({ category: "navigation", message: diagnostic });
      console.error("Unrelated application error");

      await Sentry.flush(2000);

      expect(captured.map((event) => event.message)).toEqual([...retainedWarnings, "Unrelated application error"]);
      const breadcrumbs = captured.at(-1)?.breadcrumbs ?? [];
      expect(
        breadcrumbs.filter((breadcrumb) => breadcrumb.category === "console").map((breadcrumb) => breadcrumb.message),
      ).toEqual([...retainedWarnings, "Unrelated application error"]);
      expect(breadcrumbs.filter((breadcrumb) => breadcrumb.category === "navigation")).toEqual([
        expect.objectContaining({ message: diagnostic }),
      ]);
    } finally {
      await client?.close(0);
      Sentry.getCurrentScope().clearBreadcrumbs();
      Sentry.getIsolationScope().clearBreadcrumbs();
    }
  });
});

describe("captureConsole LocatorJS warnings", () => {
  it("drops only the reported warning from events and console breadcrumbs", async () => {
    const captured: Sentry.Event[] = [];
    const sentryWindow = window as Window & { SUPERPLANE_SENTRY_DSN?: string };
    const previousDsn = sentryWindow.SUPERPLANE_SENTRY_DSN;
    const originalInit = Sentry.init;
    let client: ReturnType<typeof Sentry.init>;
    const init = spyOn(Sentry, "init").mockImplementation((options: Parameters<typeof Sentry.init>[0]) => {
      client = originalInit({
        ...options,
        autoSessionTracking: false,
        sendClientReports: false,
        transport: () => ({
          send(envelope) {
            for (const [header, payload] of envelope[1]) {
              if (header.type === "event") {
                captured.push(payload as Sentry.Event);
              }
            }
            return Promise.resolve({});
          },
          flush: () => Promise.resolve(true),
        }),
      });
      return client;
    });

    try {
      sentryWindow.SUPERPLANE_SENTRY_DSN = "https://public@o0.ingest.sentry.io/0";
      // Re-run production initialization without adding a test-only export.
      const modulePath = "./sentry.ts?locatorjs-test";
      await import(modulePath);
      expect(client).toBeDefined();
      Sentry.getCurrentScope().clearBreadcrumbs();
      Sentry.getIsolationScope().clearBreadcrumbs();

      const warning = "[locatorjs]: loading: No valid renderers found.";
      const otherWarning = "[locatorjs]: loading: Renderer initialization failed.";
      const applicationError = "Workspace setup failed";
      console.warn(warning);
      console.warn(otherWarning);
      console.warn(`Application diagnostic: ${warning}`);
      console.warn(`${warning} Retry failed.`);
      console.warn(warning.slice(0, -1));
      console.error(applicationError);

      await Sentry.flush(2000);

      const expectedMessages = [
        otherWarning,
        `Application diagnostic: ${warning}`,
        `${warning} Retry failed.`,
        warning.slice(0, -1),
        applicationError,
      ];
      expect(captured.map((event) => event.message)).toEqual(expectedMessages);
      expect(
        captured
          .at(-1)
          ?.breadcrumbs?.filter((breadcrumb) => breadcrumb.category === "console")
          .map((breadcrumb) => breadcrumb.message),
      ).toEqual(expectedMessages);
    } finally {
      await client?.close(0);
      Sentry.getCurrentScope().clearBreadcrumbs();
      Sentry.getIsolationScope().clearBreadcrumbs();
      init.mockRestore();
      if (previousDsn === undefined) {
        delete sentryWindow.SUPERPLANE_SENTRY_DSN;
      } else {
        sentryWindow.SUPERPLANE_SENTRY_DSN = previousDsn;
      }
    }
  });
});

describe("LocatorJS console warning", () => {
  it("drops only the reported warning from captured console events", async () => {
    const captured: string[] = [];
    const previousUrl = window.location.href;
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
      integrations: [Sentry.captureConsoleIntegration({ levels: ["warn", "error"] })],
    });

    expect(client).toBeDefined();

    try {
      window.history.replaceState(null, "", "/onboarding");
      console.warn("[locatorjs]: No valid renderers found.");
      console.warn("[locatorjs]: Another warning.");
      console.warn("[locatorjs]: No valid renderers found. Application error");
      console.warn("No valid renderers found.");
      console.warn("Something actually broke");
      console.error("Application error");

      await Sentry.flush(2000);

      expect(captured).toEqual([
        "[locatorjs]: Another warning.",
        "[locatorjs]: No valid renderers found. Application error",
        "No valid renderers found.",
        "Something actually broke",
        "Application error",
      ]);
    } finally {
      await client?.close(0);
      window.history.replaceState(null, "", previousUrl);
    }
  });

  it("filters only matching console breadcrumbs through application initialization", async () => {
    const sentryWindow = window as Window & { SUPERPLANE_SENTRY_DSN?: string };
    const previousDsn = sentryWindow.SUPERPLANE_SENTRY_DSN;
    const init = spyOn(Sentry, "init").mockImplementation(() => undefined);

    try {
      sentryWindow.SUPERPLANE_SENTRY_DSN = "https://public@o0.ingest.sentry.io/0";
      const modulePath = "./sentry.ts?locator-breadcrumb-regression";
      await import(modulePath);
      const beforeBreadcrumb = init.mock.calls[0]?.[0]?.beforeBreadcrumb;
      expect(beforeBreadcrumb).toBeDefined();

      expect(
        beforeBreadcrumb?.({ category: "console", message: "[locatorjs]: No valid renderers found." }, {}),
      ).toBeNull();
      for (const breadcrumb of [
        { category: "navigation", message: "[locatorjs]: No valid renderers found." },
        { category: "console", message: "[locatorjs]: Another warning." },
        { category: "console", message: "[locatorjs]: No valid renderers found. Application error" },
        { category: "console", message: "No valid renderers found." },
        { category: "console", message: "Something actually broke" },
      ]) {
        expect(beforeBreadcrumb?.(breadcrumb, {})).toEqual(breadcrumb);
      }
    } finally {
      sentryWindow.SUPERPLANE_SENTRY_DSN = previousDsn;
      init.mockRestore();
    }
  });
});
