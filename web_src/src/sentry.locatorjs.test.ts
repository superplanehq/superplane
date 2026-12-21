import { describe, expect, it, spyOn } from "bun:test";

import { IGNORED_CONSOLE_MESSAGES, Sentry } from "./sentry";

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
