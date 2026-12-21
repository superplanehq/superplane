import { describe, expect, it, spyOn } from "bun:test";

import { Sentry } from "./sentry";

describe("captureConsole LocatorJS warnings", () => {
  it("drops both reported warnings from events and console breadcrumbs", async () => {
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
      const warningWithoutLoading = "[locatorjs]: No valid renderers found.";
      const retainedWarnings = [
        "[locatorjs]: loading: Renderer initialization failed.",
        "[locatorjs]: Another warning.",
        `Application diagnostic: ${warning}`,
        `${warning} Retry failed.`,
        warning.slice(0, -1),
        `${warningWithoutLoading} Application error`,
        "No valid renderers found.",
        "Something actually broke",
      ];
      const applicationError = "Workspace setup failed";
      console.warn(warning);
      console.warn(warningWithoutLoading);
      for (const retainedWarning of retainedWarnings) {
        console.warn(retainedWarning);
      }
      Sentry.addBreadcrumb({ category: "navigation", message: warningWithoutLoading });
      console.error(applicationError);

      await Sentry.flush(2000);

      const expectedMessages = [...retainedWarnings, applicationError];
      expect(captured.map((event) => event.message)).toEqual(expectedMessages);
      const breadcrumbs = captured.at(-1)?.breadcrumbs ?? [];
      expect(
        breadcrumbs.filter((breadcrumb) => breadcrumb.category === "console").map((breadcrumb) => breadcrumb.message),
      ).toEqual(expectedMessages);
      expect(breadcrumbs.filter((breadcrumb) => breadcrumb.category === "navigation")).toEqual([
        expect.objectContaining({ message: warningWithoutLoading }),
      ]);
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
