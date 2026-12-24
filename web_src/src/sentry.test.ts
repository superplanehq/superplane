import { describe, expect, it } from "bun:test";

import {
  IGNORED_CONSOLE_MESSAGES,
  Sentry,
  isIgnoredConsoleMessage,
  filterSentryEvent,
  isMonacoCanceledEvent,
  isMonacoClipboardDeniedEvent,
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

const DASH0_TRACE_EXPORT = "Error sending telemetry to https://ingress.us-west-2.aws.dash0.com/v1/traces:";

describe("filterSentryEvent", () => {
  it("drops a Dash0 export failure recorded as Load failed with bundled frames", () => {
    const event: Sentry.ErrorEvent = {
      ...buildEvent(
        "Load failed",
        [
          "https://assets.superplane.com/releases/0a44665d92442819a665933f0b18e2d18f418d48/assets/PhaseLogCard-BedK_CGu.js",
          "https://assets.superplane.com/releases/0a44665d92442819a665933f0b18e2d18f418d48/assets/index-ByzI7553.js",
          "../../../../../web_src/node_modules/@sentry/browser/build/npm/esm/helpers.js",
        ],
        "TypeError",
      ),
      extra: {
        arguments: [DASH0_TRACE_EXPORT, { message: "Load failed", name: "TypeError" }],
      },
    };

    expect(filterSentryEvent(event)).toBeNull();
  });

  it("drops a Dash0 stack that ends in a Sentry helper frame", () => {
    const event = buildEvent("Load failed", [
      "../../../../../web_src/node_modules/@dash0/sdk-web/dist/dash0.js",
      "../../../../../web_src/node_modules/@sentry/browser/build/npm/esm/helpers.js",
    ]);

    expect(filterSentryEvent(event)).toBeNull();
  });

  it("keeps a stack that includes an application file", () => {
    const event = buildEvent("Load failed", [
      "../../../../../web_src/node_modules/@dash0/sdk-web/dist/dash0.js",
      "web_src/src/pages/app/Line.tsx",
    ]);

    expect(filterSentryEvent(event)).not.toBeNull();
  });

  it("drops an application stack when a console argument is a telemetry export failure", () => {
    const event = {
      ...buildEvent("Load failed", [
        "../../../../../web_src/node_modules/@dash0/sdk-web/dist/dash0.js",
        "web_src/src/pages/app/Line.tsx",
      ]),
      extra: {
        arguments: [
          "Error sending telemetry to https://ingress.us-west-2.aws.dash0.com/v1/logs:",
          { message: "Load failed", name: "TypeError" },
        ],
      },
    } as Sentry.ErrorEvent;

    expect(filterSentryEvent(event)).toBeNull();
  });
});

describe("captureConsole telemetry export failures", () => {
  it("drops a telemetry export error and keeps Load failed without that prefix", async () => {
    const kept: string[] = [];
    const client = Sentry.init({
      dsn: "https://public@o0.ingest.sentry.io/0",
      autoSessionTracking: false,
      sendClientReports: false,
      ignoreErrors: IGNORED_CONSOLE_MESSAGES,
      beforeSend(event) {
        const filtered = filterSentryEvent(event);
        if (!filtered) {
          return null;
        }

        kept.push(filtered.exception?.values?.[0]?.value ?? filtered.message ?? "");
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
      console.error(DASH0_TRACE_EXPORT, new TypeError("Load failed"));
      console.error(
        "Error sending telemetry to https://ingress.us-west-2.aws.dash0.com/v1/logs:",
        new TypeError("Load failed"),
      );
      console.error(
        "Failed to send telemetry to https://ingress.us-west-2.aws.dash0.com/v1/traces:",
        new TypeError("Failed to fetch"),
      );
      console.error(new TypeError("Load failed"));

      await Sentry.flush(2000);

      expect(kept).toEqual(["Load failed"]);
    } finally {
      await client?.close(0);
    }
  });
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
