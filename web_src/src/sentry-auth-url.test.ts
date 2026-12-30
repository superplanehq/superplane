import { expect, it } from "bun:test";

import { filterSentryBreadcrumb, filterSentryEvent, Sentry } from "./sentry";

it("keeps auth credentials out of serialized Sentry request context and breadcrumbs", async () => {
  const captured: string[] = [];
  const previousClient = Sentry.getClient();
  const client = Sentry.init({
    dsn: "https://public@telemetry.invalid/1",
    defaultIntegrations: false,
    beforeSend: filterSentryEvent,
    beforeBreadcrumb: filterSentryBreadcrumb,
    transport: () => ({
      send(envelope) {
        captured.push(JSON.stringify(envelope));
        return Promise.resolve({});
      },
      flush: () => Promise.resolve(true),
    }),
  });
  try {
    const token = "synthetic-magic-secret";
    const invite = "synthetic-invitation-secret";
    const sponsorship = "synthetic-sponsorship-secret";
    const redirect = encodeURIComponent(`/invitations/${invite}`);
    const callback = `/auth/magic-code/verify?token=${token}&redirect=${redirect}&source=email`;

    Sentry.withScope((scope) => {
      Sentry.addBreadcrumb({ category: "navigation", data: { from: `/login?magic_link_token=${token}`, to: "/help" } });
      Sentry.addBreadcrumb({ category: "fetch", data: { url: callback } });
      Sentry.addBreadcrumb({ category: "navigation", data: { to: `/invitations/sponsorship/redeem#${sponsorship}` } });
      // Scope breadcrumbs are included in the event without going through beforeBreadcrumb.
      scope.addBreadcrumb({
        category: "navigation",
        data: { from: `https://app.example/login#magic_link_token=${token}`, to: `/invite/${invite}` },
      });
      Sentry.captureEvent({
        message: "Ordinary authentication diagnostic",
        request: {
          url: `https://app.example${callback}`,
          query_string: { token, redirect, source: "email" },
          headers: { rEfErEr: `https://app.example/signup?redirect=${redirect}#magic_link_token=${token}&step=verify` },
        },
      });
      Sentry.captureEvent({
        message: "String query diagnostic",
        request: { query_string: `token=${token}&view=auth` },
      });
      Sentry.captureEvent({
        message: "Tuple query diagnostic",
        request: {
          query_string: [
            ["magic_link_token", token],
            ["view", "auth"],
          ],
        },
      });
    });
    await Sentry.flush(2000);

    expect(captured).toHaveLength(3);
    const serialized = captured.join("\n");
    expect(serialized).not.toContain(token);
    expect(serialized).not.toContain(invite);
    expect(serialized).not.toContain(sponsorship);
    expect(serialized).toContain("Ordinary authentication diagnostic");
    expect(serialized).toContain('"to":"/help"');
    expect(serialized).toContain('"to":"/invite/[redacted]"');
    expect(serialized).toContain('"category":"fetch"');
    expect(serialized).toContain('"source":"email"');
    expect(serialized).toContain('"query_string":"view=auth"');
    expect(serialized).toContain('"query_string":[["view","auth"]]');
    expect(serialized).toContain("#step=verify");
  } finally {
    await client?.close(0);
    Sentry.getCurrentScope().setClient(previousClient);
  }
});
