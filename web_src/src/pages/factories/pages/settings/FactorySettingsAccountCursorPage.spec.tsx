import { focusManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";
import type { ReactNode } from "react";
import { MemoryRouter, Route, Routes } from "react-router";
import userEvent from "@testing-library/user-event";

import { experimentalFeaturesKeys } from "@/hooks/useExperimentalFeatures";
import { organizationKeys } from "@/hooks/useOrganizationData";
import { factorySettingsSectionRoutes } from "./factorySettingsSectionRoutes";

import type { MeCursorConnection, MeDescribeCursorUsageResponse } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { AccountContext } from "@/contexts/accountContextState";
import { PermissionsContext } from "@/contexts/permissionsContextState";
import { REFUND_FACTORY } from "../../__fixtures__/factoryPageResponses";
import { HOSTED_DEFAULT_USAGE_REPORT } from "../../__fixtures__/usageReportFixtures";
import { FactorySettingsAccountCursorPage } from "./FactorySettingsAccountCursorPage";
import { FactorySettingsLayoutContext } from "./factorySettingsLayoutContext";
import { SubscriptionConnectionSetupDialog } from "../../subscriptions/SubscriptionConnectionSetupDialog";

const loginUrl = "https://cursor.com/login?attempt=example";
const disconnected: MeCursorConnection = { available: true, status: "disconnected" };
const pending: MeCursorConnection = { available: true, status: "pending", loginUrl, attemptId: "displayed-attempt" };
const ready: MeCursorConnection = { available: true, status: "ready" };
const originalConfig = client.getConfig();
const requests = vi.fn<(request: Request) => Promise<Response>>();
let queryClient: QueryClient;

beforeEach(() => {
  queryClient = new QueryClient();
  requests.mockReset();
  client.setConfig({
    baseUrl: "http://localhost",
    fetch: (input, init) => {
      const request = new Request(input, init);
      if (new URL(request.url).pathname.endsWith("/workspace-usage")) {
        return Promise.resolve(Response.json(HOSTED_DEFAULT_USAGE_REPORT));
      }
      return requests(request);
    },
  });
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  client.setConfig(originalConfig);
  focusManager.setFocused(undefined);
  vi.restoreAllMocks();
});

function page({
  member = "ada",
  org = "org-1",
  workspace = "factory-1",
  support = false,
  throughRoute = false,
  content = (<FactorySettingsAccountCursorPage />) as ReactNode,
} = {}) {
  return (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[`/${org}/workspaces/${workspace}/settings/account/cursor`]}>
        <AccountContext.Provider
          value={{
            account: {
              id: "account-1",
              name: "Ada",
              email: "ada@example.com",
              avatar_url: "",
              installation_admin: false,
              has_password: true,
              support_session: support ? { active: true } : undefined,
            },
            loading: false,
            setupRequired: false,
            refreshAccount: async () => undefined,
          }}
        >
          <PermissionsContext.Provider
            value={{
              currentUserId: member,
              permissions: [],
              isLoading: false,
              canAct: () => false,
              hasPermission: () => false,
              browserNotificationPreferences: { enabled: false, showWhileViewing: true },
            }}
          >
            <FactorySettingsLayoutContext.Provider
              value={{ organizationId: org, factoryId: workspace, factory: REFUND_FACTORY }}
            >
              {throughRoute ? (
                <Routes>
                  <Route path="/:organizationId" element={<div>Organization home</div>} />
                  <Route path="/:organizationId/workspaces/:factoryKey/settings">{factorySettingsSectionRoutes}</Route>
                </Routes>
              ) : (
                content
              )}
            </FactorySettingsLayoutContext.Provider>
          </PermissionsContext.Provider>
        </AccountContext.Provider>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

const button = (name: string) => screen.findByRole("button", { name });
const waitPastPollInterval = () => new Promise<void>((resolve) => setTimeout(resolve, 2100));
const connectionResponse = (connection: MeCursorConnection) => Response.json({ connection });
function holdConnectionRead(connection: MeCursorConnection) {
  let finish = () => {};
  const response = new Promise<Response>((resolve) => {
    finish = () => resolve(connectionResponse(connection));
  });
  requests.mockReturnValueOnce(response);
  return finish;
}

function refocus() {
  act(() => {
    focusManager.setFocused(false);
    focusManager.setFocused(true);
  });
}

const writes = () =>
  requests.mock.calls
    .map(([request]) => request)
    .filter((request) => request.method !== "GET")
    .map((request) => `${request.method} ${new URL(request.url).pathname}`);

describe("Grok Build account settings", () => {
  it("shows the device clock guidance when a Grok Build sign-in is rejected", async () => {
    const message = "Your device time is ahead of the server. Correct your device time and try again.";
    requests.mockImplementation(async (request) =>
      request.method === "POST"
        ? Response.json(
            { code: 9, message, details: [{ domain: "superplane.com", reason: "CURSOR_ATTEMPT_ID_FUTURE" }] },
            { status: 400 },
          )
        : connectionResponse(disconnected),
    );
    render(page());
    fireEvent.click(await button("Connect Grok Build"));
    expect(await screen.findByRole("alert")).toHaveTextContent(message);
  });

  it("retries a failed access check before offering sign-in", async () => {
    queryClient.setQueryData(experimentalFeaturesKeys.registry(), { features: [{ id: "cursor" }] });
    let available = false;
    requests.mockImplementation(async (request) => {
      if (request.url.endsWith("/cursor-connection")) return connectionResponse(disconnected);
      return Response.json(available ? { organization: { spec: { enabledExperimentalFeatures: ["cursor"] } } } : {});
    });
    render(page({ throughRoute: true }));
    const retry = await button("Try again");
    expect(screen.queryByText(/New Grok Build sign-ins are unavailable/)).not.toBeInTheDocument();
    available = true;
    fireEvent.click(retry);
    await waitFor(() => expect(screen.getByRole("button", { name: "Connect Grok Build" })).toBeEnabled());
  });

  it("offers cancellation without a sign-in link after Grok Build is disabled", async () => {
    queryClient.setQueryData(organizationKeys.details("org-1"), { spec: { enabledExperimentalFeatures: [] } });
    queryClient.setQueryData(experimentalFeaturesKeys.registry(), { features: [{ id: "cursor" }] });
    requests.mockImplementation(async (request) =>
      connectionResponse(request.method === "POST" ? disconnected : pending),
    );
    render(page({ throughRoute: true }));
    fireEvent.click(await button("View sign-in"));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByText(/unavailable/i)).toBeVisible();
    expect(dialog.queryByRole("link")).not.toBeInTheDocument();
    fireEvent.click(dialog.getByRole("button", { name: "Cancel sign-in" }));
    await waitFor(() => expect(writes()).toEqual(["POST /api/v1/me/cursor-connection:cancel"]));
  });

  it("drops the previous account's percentage when a different Grok Build connection becomes ready", async () => {
    const periodEnd = new Date(Date.now() + 3600_000).toISOString();
    let revision = "first";
    requests.mockImplementation(async (request) => {
      if (!request.url.endsWith("/cursor-usage"))
        return connectionResponse({ ...ready, credentialExpiresAt: periodEnd, credentialRevision: revision });
      return Response.json({ planUsedPercent: revision === "first" ? 100 : 0, planPeriodEnd: periodEnd });
    });
    render(page());
    expect(await screen.findByText("0% remaining")).toBeVisible();
    const catalog = ["factories", "org-1", "factory-1", "line-runner-models"];
    queryClient.setQueryData(catalog, { models: [{ id: "previous-account" }] });
    revision = "second";
    refocus();
    expect(await screen.findByText("100% remaining")).toBeVisible();
    expect(screen.queryByText("0% remaining")).not.toBeInTheDocument();
    await waitFor(() => expect(queryClient.getQueryState(catalog)?.isInvalidated).toBe(true));
  });

  it("shows the total with a partial model breakdown", async () => {
    const planPeriodEnd = new Date(Date.now() + 60_000).toISOString();
    requests.mockImplementation(async (request) =>
      request.url.endsWith("/cursor-usage")
        ? Response.json({ planUsedPercent: 100, grokModelsUsedPercent: 0, planPeriodEnd })
        : connectionResponse(ready),
    );
    render(page());
    expect(await screen.findByRole("meter", { name: /Grok Models used/i })).toHaveAttribute("aria-valuenow", "0");
    expect(screen.getByRole("meter", { name: /Grok Build plan remaining/i })).toHaveAttribute("aria-valuenow", "0");
  });

  it("shows both model allowances and hides expired readings on refresh", async () => {
    let planPeriodEnd = new Date(Date.now() + 60_000).toISOString();
    requests.mockImplementation(async (request) => {
      if (!request.url.endsWith("/cursor-usage")) return connectionResponse(ready);
      return Response.json({
        planUsedPercent: 27.5,
        grokModelsUsedPercent: 2,
        otherModelsUsedPercent: 0,
        planPeriodEnd,
      });
    });
    render(page());
    expect(await screen.findByRole("meter", { name: /Grok Models used/i })).toHaveAttribute("aria-valuenow", "2");
    expect(screen.getByRole("meter", { name: /Other Models used/i })).toHaveAttribute("aria-valuenow", "0");
    expect(screen.getAllByRole("meter")).toHaveLength(2);
    expect(screen.getByRole("time")).toHaveAttribute("datetime", planPeriodEnd);
    planPeriodEnd = new Date(Date.now() - 60_000).toISOString();
    fireEvent.click(await button("Refresh usage"));
    expect(await screen.findByText(/plan usage unavailable/i)).toBeVisible();
    expect(screen.queryByRole("meter")).not.toBeInTheDocument();
  });

  it("keeps recovery guidance and plan readings private to the current member", async () => {
    let usage: MeDescribeCursorUsageResponse = { lastFailureReason: "cursor_quota" };
    requests.mockImplementation(async (request) => {
      if (!request.url.endsWith("/cursor-usage")) return connectionResponse(ready);
      return Response.json(usage);
    });
    const view = render(page());
    expect(await screen.findByText(/limit.*try again/i)).toBeVisible();
    expect(screen.queryByRole("meter")).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: /usage in Grok Build/i })).toHaveAttribute(
      "href",
      "https://cursor.com/dashboard/usage",
    );

    usage = { planUsedPercent: 25, planPeriodEnd: new Date(Date.now() + 60_000).toISOString() };
    view.rerender(page({ member: "grace" }));
    expect(screen.queryByText(/limit.*try again/i)).not.toBeInTheDocument();
    expect(await screen.findByRole("meter")).toHaveAttribute("aria-valuenow", "75");
    view.rerender(page({ support: true }));
    expect(screen.queryByRole("meter")).not.toBeInTheDocument();
  });

  it("lets a member retry a failed usage read and keeps an unavailable plan distinct from zero", async () => {
    let unavailable = true;
    requests.mockImplementation(async (request) => {
      if (!request.url.endsWith("/cursor-usage")) return connectionResponse(ready);
      return unavailable ? Response.json({}, { status: 503 }) : Response.json({});
    });
    render(page());
    expect(await button("Disconnect Grok Build")).toBeEnabled();
    const retry = await button("Try again");
    unavailable = false;
    fireEvent.click(retry);
    expect(await screen.findByText(/plan usage unavailable/i)).toBeVisible();
    expect(screen.queryByRole("meter")).not.toBeInTheDocument();
  });

  it.each([false, true])(
    "keeps disconnect available through the route when Grok Build is enabled: %s",
    async (enabled) => {
      queryClient.setQueryDefaults(organizationKeys.details("org-1"), { staleTime: Infinity });
      queryClient.setQueryDefaults(experimentalFeaturesKeys.registry(), { staleTime: Infinity });
      queryClient.setQueryData(organizationKeys.details("org-1"), {
        spec: { enabledExperimentalFeatures: enabled ? ["cursor"] : [] },
      });
      queryClient.setQueryData(experimentalFeaturesKeys.registry(), { features: [{ id: "cursor", released: false }] });
      let connection = ready;
      requests.mockImplementation(async (request) => {
        if (request.method === "DELETE") connection = disconnected;
        return connectionResponse(connection);
      });
      render(page({ throughRoute: true }));
      fireEvent.click(await button("Disconnect Grok Build"));
      expect((await button("Connect Grok Build")).hasAttribute("disabled")).toBe(!enabled);
      expect(writes()).toEqual(["DELETE /api/v1/me/cursor-connection"]);
    },
  );

  it("refreshes the member's models across workspaces without another sign-in", async () => {
    const ownCatalog = ["factories", "org-1", "factory-2", "line-runner-models"];
    const otherCatalog = ["factories", "org-2", "factory-3", "line-runner-models"];
    for (const key of [ownCatalog, otherCatalog]) queryClient.setQueryData(key, {});
    requests.mockImplementation(async (request) =>
      request.method === "POST" ? Response.json({ status: "refreshed" }) : connectionResponse(ready),
    );
    render(page());
    fireEvent.click(await button("Refresh models"));
    await waitFor(() => expect(queryClient.getQueryState(ownCatalog)?.isInvalidated).toBe(true));
    expect(queryClient.getQueryState(otherCatalog)?.isInvalidated).toBe(false);
    expect(writes()).toEqual(["POST /api/v1/me/cursor-connection:refresh-models"]);
  });

  it("allows a retry after model refresh fails without disconnecting the member", async () => {
    requests.mockImplementation(async (request) =>
      request.method === "POST" ? Response.json({}, { status: 503 }) : connectionResponse(ready),
    );
    render(page());
    fireEvent.click(await button("Refresh models"));
    expect(await screen.findByRole("alert")).toHaveTextContent(/try again/i);
    expect(await button("Refresh models")).toBeEnabled();
    expect(await button("Disconnect Grok Build")).toBeEnabled();
  });

  it("opens the API URL once, keeps sign-in pending on Close, and cancels via the separate API", async () => {
    let connection = disconnected;
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    requests.mockImplementation(async (request) => {
      if (request.method === "POST") connection = request.url.endsWith(":cancel") ? disconnected : pending;
      return connectionResponse(connection);
    });

    const view = render(page());
    fireEvent.click(await button("Connect Grok Build"));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByRole("link", { name: "Open Grok Build" })).toHaveAttribute("href", loginUrl);
    expect(open).toHaveBeenCalledTimes(1);
    expect(open).toHaveBeenCalledWith(loginUrl, "_blank", "noopener,noreferrer");
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(writes()).toEqual(["POST /api/v1/me/cursor-connection"]);

    view.unmount();
    queryClient.clear();
    render(page());
    fireEvent.click(await button("View sign-in"));
    fireEvent.click(await button("Cancel sign-in"));
    expect(await button("Connect Grok Build")).toBeEnabled();
    expect(writes()).toEqual(["POST /api/v1/me/cursor-connection", "POST /api/v1/me/cursor-connection:cancel"]);
    const cancel = requests.mock.calls.find(([request]) => request.url.endsWith(":cancel"));
    expect(await cancel?.[0].json()).toEqual({ attemptId: "displayed-attempt" });
  });

  it("does not open a pending sign-in URL if availability changed during start", async () => {
    let connection = disconnected;
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    requests.mockImplementation(async (request) => {
      if (request.method === "POST") connection = { ...pending, available: false };
      return connectionResponse(connection);
    });
    render(page());
    fireEvent.click(await button("Connect Grok Build"));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.queryByRole("link", { name: "Open Grok Build" })).not.toBeInTheDocument();
    expect(open).not.toHaveBeenCalled();
  });

  it("recovers a pending attempt after a lost start response without starting again", async () => {
    let connection = disconnected;
    requests.mockImplementation(async (request) => {
      if (request.method === "POST") {
        connection = pending;
        throw new TypeError("Connection lost");
      }
      return connectionResponse(connection);
    });

    render(page());
    fireEvent.click(await button("Connect Grok Build"));
    fireEvent.click(await button("View sign-in"));
    expect(await screen.findByRole("link", { name: "Open Grok Build" })).toHaveAttribute("href", loginUrl);
    expect(writes()).toEqual(["POST /api/v1/me/cursor-connection"]);
  });

  it("does not restore a cancelled attempt when an older status response arrives", async () => {
    requests.mockResolvedValueOnce(connectionResponse(pending));
    requests.mockImplementation(async () => connectionResponse(disconnected));
    render(page());
    fireEvent.click(await button("View sign-in"));

    const finishStaleRead = holdConnectionRead(pending);
    refocus();
    await waitFor(() => expect(requests).toHaveBeenCalledTimes(2));
    fireEvent.click(await button("Cancel sign-in"));
    await button("Connect Grok Build");
    await act(async () => finishStaleRead());

    expect(screen.queryByRole("button", { name: "View sign-in" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Connect Grok Build" })).toBeEnabled();
  });

  it.each(["ready", "pending", "reconnect_required"])("allows cleanup while unavailable and %s", async (status) => {
    let connection = { ...pending, status, available: false };
    requests.mockImplementation(async (request) => {
      if (request.method !== "GET") connection = { status: "disconnected", available: false };
      return connectionResponse(connection);
    });

    render(page());
    if (status === "pending") fireEvent.click(await button("View sign-in"));
    if (status === "reconnect_required") expect(await button("Reconnect Grok Build")).toBeDisabled();
    const action = status === "pending" ? "Cancel sign-in" : "Disconnect Grok Build";
    fireEvent.click(await button(action));
    expect(await button("Connect Grok Build")).toBeDisabled();
    expect(writes()).toEqual([
      status === "pending" ? "POST /api/v1/me/cursor-connection:cancel" : "DELETE /api/v1/me/cursor-connection",
    ]);
  });

  it("shares status across workspaces but isolates other members and organizations", async () => {
    requests.mockResolvedValueOnce(connectionResponse(pending));
    requests.mockImplementation(async () => connectionResponse(disconnected));
    const view = render(page());
    fireEvent.click(await button("View sign-in"));
    view.rerender(page({ workspace: "factory-2" }));
    expect(screen.getByRole("link", { name: "Open Grok Build" })).toHaveAttribute("href", loginUrl);
    expect(requests).toHaveBeenCalledTimes(1);

    // Hold the next identity's read to catch stale cached status or dialog state.
    const finishNextRead = holdConnectionRead(ready);
    view.rerender(page({ member: "grace", workspace: "factory-2" }));
    expect(screen.queryByRole("link", { name: "Open Grok Build" })).not.toBeInTheDocument();
    finishNextRead();
    expect(await button("Disconnect Grok Build")).toBeEnabled();

    view.rerender(page({ org: "org-2", member: "grace" }));
    expect(screen.queryByRole("button", { name: "Disconnect Grok Build" })).not.toBeInTheDocument();
    expect(await button("Connect Grok Build")).toBeEnabled();
    expect(requests.mock.lastCall?.[0].headers.get("x-organization-id")).toBe("org-2");
    expect(writes()).toEqual([]);
  });

  it("hides personal sign-in data and sends no requests during a support session", async () => {
    requests.mockResolvedValueOnce(connectionResponse(pending));
    const view = render(page());
    fireEvent.click(await button("View sign-in"));
    await screen.findByRole("link", { name: "Open Grok Build" });

    view.rerender(page({ support: true }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "View sign-in" })).not.toBeInTheDocument();
    expect(requests).toHaveBeenCalledTimes(1);
  });

  it("polls only while pending and stops at completion or unmount", async () => {
    requests.mockImplementation(async () => connectionResponse(pending));
    const view = render(page());
    await button("View sign-in");

    requests.mockResolvedValueOnce(connectionResponse(ready));
    expect(await screen.findByRole("button", { name: "Disconnect Grok Build" }, { timeout: 3500 })).toBeEnabled();
    const completedReads = requests.mock.calls.length;
    await act(waitPastPollInterval);
    expect(requests).toHaveBeenCalledTimes(completedReads);

    refocus();
    await button("View sign-in");
    view.unmount();
    const unmountedReads = requests.mock.calls.length;
    await waitPastPollInterval();
    expect(requests).toHaveBeenCalledTimes(unmountedReads);
  }, 9000);
});

describe("Grok Build subscription setup dialog", () => {
  function setupDialog(onOpenChange: (open: boolean) => void, onConnected = vi.fn()) {
    return page({
      content: (
        <SubscriptionConnectionSetupDialog
          provider="cursor"
          organizationId="org-1"
          factoryId="factory-1"
          open
          onOpenChange={onOpenChange}
          onConnected={onConnected}
        />
      ),
    });
  }

  it.each(["pending", "ready"])("dismisses after Start settles and cancels only a %s attempt", async (status) => {
    let attemptId: string | undefined;
    let finishStart = (_response: Response) => {};
    let finishCancel = (_response: Response) => {};
    const start = new Promise<Response>((resolve) => {
      finishStart = resolve;
    });
    const cancelled = new Promise<Response>((resolve) => {
      finishCancel = resolve;
    });
    let connection = disconnected;
    requests.mockImplementation(async (request) => {
      if (request.url.endsWith(":cancel")) {
        expect(await request.json()).toEqual({ attemptId });
        return cancelled;
      }
      if (request.method === "POST") {
        ({ attemptId } = await request.json());
        return start;
      }
      if (request.url.includes("selectable-llm-models")) return Response.json({ catalogStatus: "retry_later" });
      return connectionResponse(connection);
    });
    const onOpenChange = vi.fn();
    const user = userEvent.setup();
    render(setupDialog(onOpenChange));
    await user.click(await button("Sign in to Grok Build"));
    await waitFor(() => expect(attemptId).toBeDefined());
    await user.keyboard("{Escape}");
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(writes()).toEqual(["POST /api/v1/me/cursor-connection"]);
    vi.spyOn(window, "open").mockReturnValue(null);
    connection = { ...pending, attemptId };
    finishStart(connectionResponse(connection));
    const cancelSignIn = await button("Cancel sign-in");
    await waitFor(() => expect(cancelSignIn).toBeEnabled());
    const close = screen.getByRole("button", { name: "Close" });
    if (status === "ready") {
      connection = ready;
      refocus();
      await button("Refresh models");
      await user.click(close);
      await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
      expect(writes()).toEqual(["POST /api/v1/me/cursor-connection"]);
      return;
    }
    act(() => {
      fireEvent.click(close);
      fireEvent.click(cancelSignIn);
    });
    await waitFor(() => expect(writes()).toContain("POST /api/v1/me/cursor-connection:cancel"));
    expect(onOpenChange).not.toHaveBeenCalled();
    finishCancel(connectionResponse(disconnected));
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
    expect(writes()).toEqual(["POST /api/v1/me/cursor-connection", "POST /api/v1/me/cursor-connection:cancel"]);
    expect(onOpenChange).toHaveBeenCalledTimes(1);
  });

  it("polls for a catalog even when an earlier setup used the polling budget", async () => {
    const catalogKey = ["organizations", "org-1", "selectable-llm-models", "factory-1", "cursor-preview", "ada"];
    for (let i = 0; i < 3; i++) queryClient.setQueryData(catalogKey, { catalogStatus: "refresh_required" });
    let catalogReads = 0;
    requests.mockImplementation(async (request) => {
      if (!request.url.includes("selectable-llm-models")) return connectionResponse(ready);
      return Response.json(
        ++catalogReads === 1
          ? { catalogStatus: "refresh_required" }
          : { catalogStatus: "ready", models: [{ model: { id: "auto" } }] },
      );
    });
    const onConnected = vi.fn();
    render(setupDialog(vi.fn(), onConnected));
    await waitFor(() => expect(onConnected).toHaveBeenCalledTimes(1), { timeout: 3500 });
  });
});
