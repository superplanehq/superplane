import { describe, expect, it, spyOn } from "bun:test";

import { Sentry } from "./sentry";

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
