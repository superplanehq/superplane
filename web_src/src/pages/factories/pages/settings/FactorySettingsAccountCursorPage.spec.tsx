import { focusManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";
import { MemoryRouter, Route, Routes } from "react-router";

import { experimentalFeaturesKeys } from "@/hooks/useExperimentalFeatures";
import { organizationKeys } from "@/hooks/useOrganizationData";
import { factorySettingsSectionRoutes } from "./factorySettingsSectionRoutes";

import type { MeCursorConnection } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { AccountContext } from "@/contexts/accountContextState";
import { PermissionsContext } from "@/contexts/permissionsContextState";
import { REFUND_FACTORY } from "../../__fixtures__/factoryPageResponses";
import { FactorySettingsAccountCursorPage } from "./FactorySettingsAccountCursorPage";
import { FactorySettingsLayoutContext } from "./factorySettingsLayoutContext";

const loginUrl = "https://cursor.com/login?attempt=example";
const disconnected: MeCursorConnection = { available: true, status: "disconnected" };
const pending: MeCursorConnection = { available: true, status: "pending", loginUrl };
const ready: MeCursorConnection = { available: true, status: "ready" };
const originalConfig = client.getConfig();
const requests = vi.fn<(request: Request) => Promise<Response>>();
let queryClient: QueryClient;

beforeEach(() => {
  queryClient = new QueryClient();
  requests.mockReset();
  client.setConfig({ baseUrl: "http://localhost", fetch: (input, init) => requests(new Request(input, init)) });
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  client.setConfig(originalConfig);
  focusManager.setFocused(undefined);
  vi.restoreAllMocks();
});

function page({ member = "ada", org = "org-1", workspace = "factory-1", support = false, throughRoute = false } = {}) {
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
                <FactorySettingsAccountCursorPage />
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

describe("Cursor account settings", () => {
  it.each([false, true])("gates the shipped route when Cursor is enabled: %s", async (enabled) => {
    queryClient.setQueryDefaults(organizationKeys.details("org-1"), { staleTime: Infinity });
    queryClient.setQueryDefaults(experimentalFeaturesKeys.registry(), { staleTime: Infinity });
    queryClient.setQueryData(organizationKeys.details("org-1"), {
      spec: { enabledExperimentalFeatures: enabled ? ["cursor"] : [] },
    });
    queryClient.setQueryData(experimentalFeaturesKeys.registry(), { features: [{ id: "cursor", released: false }] });
    requests.mockResolvedValue(connectionResponse(disconnected));
    render(page({ throughRoute: true }));
    if (enabled) {
      expect(await button("Connect Cursor")).toBeEnabled();
    } else {
      expect(screen.getByText("Organization home")).toBeInTheDocument();
      expect(requests).not.toHaveBeenCalled();
    }
  });

  it("opens the API URL once, keeps sign-in pending on Close, and cancels via the separate API", async () => {
    let connection = disconnected;
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    requests.mockImplementation(async (request) => {
      if (request.method === "POST") connection = request.url.endsWith(":cancel") ? disconnected : pending;
      return connectionResponse(connection);
    });

    const view = render(page());
    fireEvent.click(await button("Connect Cursor"));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByRole("link", { name: "Open Cursor" })).toHaveAttribute("href", loginUrl);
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
    expect(await button("Connect Cursor")).toBeEnabled();
    expect(writes()).toEqual(["POST /api/v1/me/cursor-connection", "POST /api/v1/me/cursor-connection:cancel"]);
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
    fireEvent.click(await button("Connect Cursor"));
    fireEvent.click(await button("View sign-in"));
    expect(await screen.findByRole("link", { name: "Open Cursor" })).toHaveAttribute("href", loginUrl);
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
    await button("Connect Cursor");
    await act(async () => finishStaleRead());

    expect(screen.queryByRole("button", { name: "View sign-in" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Connect Cursor" })).toBeEnabled();
  });

  it.each(["ready", "pending", "reconnect_required"])("allows cleanup while unavailable and %s", async (status) => {
    let connection = { ...pending, status, available: false };
    requests.mockImplementation(async (request) => {
      if (request.method !== "GET") connection = { status: "disconnected", available: false };
      return connectionResponse(connection);
    });

    render(page());
    if (status === "pending") fireEvent.click(await button("View sign-in"));
    if (status === "reconnect_required") expect(await button("Reconnect Cursor")).toBeDisabled();
    const action = status === "pending" ? "Cancel sign-in" : "Disconnect Cursor";
    fireEvent.click(await button(action));
    expect(await button("Connect Cursor")).toBeDisabled();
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
    expect(screen.getByRole("link", { name: "Open Cursor" })).toHaveAttribute("href", loginUrl);
    expect(requests).toHaveBeenCalledTimes(1);

    // Hold the next identity's read to catch stale cached status or dialog state.
    const finishNextRead = holdConnectionRead(ready);
    view.rerender(page({ member: "grace", workspace: "factory-2" }));
    expect(screen.queryByRole("link", { name: "Open Cursor" })).not.toBeInTheDocument();
    finishNextRead();
    expect(await button("Disconnect Cursor")).toBeEnabled();

    view.rerender(page({ org: "org-2", member: "grace" }));
    expect(screen.queryByRole("button", { name: "Disconnect Cursor" })).not.toBeInTheDocument();
    expect(await button("Connect Cursor")).toBeEnabled();
    expect(requests.mock.lastCall?.[0].headers.get("x-organization-id")).toBe("org-2");
    expect(writes()).toEqual([]);
  });

  it("hides personal sign-in data and sends no requests during a support session", async () => {
    requests.mockResolvedValueOnce(connectionResponse(pending));
    const view = render(page());
    fireEvent.click(await button("View sign-in"));
    await screen.findByRole("link", { name: "Open Cursor" });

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
    expect(await screen.findByRole("button", { name: "Disconnect Cursor" }, { timeout: 3500 })).toBeEnabled();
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
