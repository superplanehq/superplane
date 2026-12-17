import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";

import { client } from "@/api-client/client.gen";
import { TooltipProvider } from "@/ui/tooltip";
import { FACTORIES_ORGANIZATION_ID } from "../__fixtures__/factoryPageResponses";
import { PublicFactoriesSidebar } from "./FactoriesSidebar";
import { subscriptionUsageVisible } from "@/lib/subscriptionUsage";
import { CursorUsageCard } from "../pages/settings/CursorUsageCard";
import { SidebarSubscriptionUsage } from "./SidebarSubscriptionUsage";

type Query<T> = { isSuccess: boolean; isError: boolean; isPending: boolean; data: T };

const state = vi.hoisted(() => ({
  claudeEnabled: true,
  cursorEnabled: false,
  supportSession: false,
  claude: undefined as unknown,
  codex: undefined as unknown,
  codexUsage: undefined as unknown,
}));

vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ currentUserId: "member-1" }) }));
vi.mock("@/hooks/useSupportSession", () => ({ useIsSupportSession: () => state.supportSession }));
vi.mock("@/hooks/useCursorSubscriptionAccess", () => ({
  useCursorSubscriptionAccess: () => ({ enabled: state.cursorEnabled }),
}));
vi.mock("@/hooks/useClaudeSubscriptionAccess", () => ({
  useClaudeSubscriptionAccess: () => ({ enabled: state.claudeEnabled }),
}));
vi.mock("../claude/useClaudeConnection", () => ({
  useClaudeConnection: () => ({ query: state.claude }),
  claudeConnectionReady: (connection?: { status?: string; eligible?: boolean }) =>
    connection?.status === "ready" && connection.eligible !== false,
}));
vi.mock("../pages/onboarding/useFactoryCodexConnection", () => ({
  useFactoryCodexConnection: () => ({ query: state.codex }),
  codexSubscriptionReady: (connection?: { status?: string; reservationHeld?: boolean }) =>
    connection?.status === "ready" && connection.reservationHeld !== true,
}));
vi.mock("@/hooks/useCodexUsage", () => ({ useCodexUsage: () => state.codexUsage }));

function loaded<T>(data: T): Query<T> {
  return { isSuccess: true, isError: false, isPending: false, data };
}

const HOUR = 3_600_000;
const inHours = (hours: number) => new Date(Date.now() + hours * HOUR).toISOString();

const readyClaude = (usage: unknown[] = []) => loaded({ status: "ready", eligible: true, usage });
const readyCodex = loaded({ status: "ready", eligible: true });

function codexConnection(id: string, label: string, limits: unknown[], status = "ready") {
  return { id, accountLabel: label, status, limits };
}

const originalConfig = client.getConfig();

function deferredResponse() {
  let resolve!: (value: Response) => void;
  const promise = new Promise<Response>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

function renderUsage(accountConnection?: Parameters<typeof CursorUsageCard>[0]["connection"]) {
  const queryClient = new QueryClient();
  const sidebar = () => (
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <SidebarSubscriptionUsage organizationId={FACTORIES_ORGANIZATION_ID} factoryId="factory-1" factoryKey="RF" />
        {accountConnection && (
          <CursorUsageCard
            organizationId={FACTORIES_ORGANIZATION_ID}
            memberId="member-1"
            connection={accountConnection}
          />
        )}
      </MemoryRouter>
    </QueryClientProvider>
  );
  const view = render(sidebar());
  return () => view.rerender(sidebar());
}

beforeEach(() => {
  state.claudeEnabled = true;
  state.cursorEnabled = false;
  state.supportSession = false;
  state.claude = loaded(undefined);
  state.codex = loaded(undefined);
  state.codexUsage = loaded([]);
});

afterEach(() => {
  client.setConfig(originalConfig);
  vi.clearAllMocks();
});

describe("subscriptionUsageVisible", () => {
  it("needs a loaded query and a ready connection", () => {
    expect(subscriptionUsageVisible({ isSuccess: true, isError: false }, true)).toBe(true);
    expect(subscriptionUsageVisible({ isSuccess: true, isError: false }, false)).toBe(false);
    expect(subscriptionUsageVisible({ isSuccess: false, isError: false }, true)).toBe(false);
    expect(subscriptionUsageVisible({ isSuccess: false, isError: true }, true)).toBe(false);
  });
});

describe("usage icons", () => {
  it.each([
    { name: "no connection", claude: loaded(undefined), codex: loaded(undefined), icons: [] },
    { name: "Claude only", claude: readyClaude(), codex: loaded(undefined), icons: ["Claude usage"] },
    { name: "ChatGPT only", claude: loaded(undefined), codex: readyCodex, icons: ["ChatGPT usage"] },
    { name: "both", claude: readyClaude(), codex: readyCodex, icons: ["Claude usage", "ChatGPT usage"] },
    {
      name: "pending sign-in",
      claude: loaded({ status: "pending", eligible: true }),
      codex: loaded({ status: "pending" }),
      icons: [],
    },
    {
      name: "reconnect required",
      claude: loaded({ status: "reconnect_required", eligible: true }),
      codex: loaded({ status: "reconnect_required" }),
      icons: [],
    },
    {
      name: "ineligible or held",
      claude: loaded({ status: "ready", eligible: false }),
      codex: loaded({ status: "ready", reservationHeld: true }),
      icons: [],
    },
    {
      name: "loading",
      claude: { isSuccess: false, isError: false, isPending: true, data: undefined },
      codex: { isSuccess: false, isError: false, isPending: true, data: undefined },
      icons: [],
    },
    {
      name: "failed",
      claude: { isSuccess: false, isError: true, isPending: false, data: undefined },
      codex: { isSuccess: false, isError: true, isPending: false, data: undefined },
      icons: [],
    },
  ])("shows $icons.length icons for $name", ({ claude, codex, icons }) => {
    state.claude = claude;
    state.codex = codex;
    renderUsage();
    const shown = screen.queryAllByRole("button").map((button) => button.getAttribute("aria-label"));
    expect(shown).toEqual(icons);
  });

  it("hides the Claude icon when Claude access is off", () => {
    state.claudeEnabled = false;
    state.claude = readyClaude();
    renderUsage();
    expect(screen.queryByRole("button", { name: "Claude usage" })).not.toBeInTheDocument();
  });

  it("hides the ChatGPT icon for a saved snapshot of a disconnected account", () => {
    state.codex = loaded({ status: "disconnected" });
    state.codexUsage = loaded([codexConnection("c1", "ada@example.com", [], "ready")]);
    renderUsage();
    expect(screen.queryByRole("button", { name: "ChatGPT usage" })).not.toBeInTheDocument();
  });

  it("summarizes the reported limits on each connected provider's icon", () => {
    state.claude = readyClaude([
      { id: "five_hour", usedPercent: 35 },
      { id: "seven_day", usedPercent: 60 },
    ]);
    state.codex = readyCodex;
    state.codexUsage = loaded([
      codexConnection("c1", "work", [{ limitId: "codex", primary: { usedPercent: 31, windowDurationMins: "10080" } }]),
    ]);
    renderUsage();

    expect(screen.getByRole("button", { name: "Claude usage" })).toHaveAccessibleDescription(
      expect.stringMatching(/Weekly 40% remaining.*5-hour 65% remaining/),
    );
    expect(screen.getByRole("button", { name: "ChatGPT usage" })).toHaveAccessibleDescription("Weekly 69% remaining");
  });
});

describe("Grok Build usage", () => {
  const readLivePlan = vi.fn<() => Promise<Response>>();
  let saved = true;
  beforeEach(() => {
    state.cursorEnabled = true;
    saved = true;
    readLivePlan.mockReset().mockImplementation(async () => {
      saved = true;
      return Response.json({ planUsedPercent: 20, planPeriodEnd: inHours(48) });
    });
    client.setConfig({
      baseUrl: "http://localhost",
      fetch: async (input) => {
        const { pathname } = new URL(new Request(input).url);
        if (pathname === "/api/v1/me/cursor-connection") {
          const usage = {
            planUsedPercent: 20,
            grokModelsUsedPercent: 25,
            otherModelsUsedPercent: 0,
            planPeriodEnd: inHours(48),
          };
          return Response.json({ connection: { status: "ready", usage: saved ? usage : undefined } });
        }
        if (pathname === "/api/v1/me/cursor-usage") {
          return readLivePlan();
        }
        throw new Error(`Unexpected request to ${pathname}`);
      },
    });
  });

  it("shows both model allowances on the icon and links the panel to the member's settings", async () => {
    renderUsage();
    const trigger = await screen.findByRole("button", { name: "Grok Build usage" });
    await waitFor(() =>
      expect(trigger).toHaveAccessibleDescription(/Grok Models 75% remaining.*Other Models 100% remaining/),
    );
    await userEvent.click(trigger);
    expect(readLivePlan).not.toHaveBeenCalled();
    const panel = within(screen.getByRole("dialog", { name: "Usage" }));
    expect(panel.getByRole("meter", { name: /Grok Models used/i })).toHaveAttribute("aria-valuenow", "25");
    expect(panel.getByRole("meter", { name: /Other Models used/i })).toHaveAttribute("aria-valuenow", "0");
    expect(panel.getByRole("link")).toHaveAttribute(
      "href",
      `/${FACTORIES_ORGANIZATION_ID}/workspaces/rf/settings/account/cursor`,
    );
  });

  it.each(["disabled", "support session"])("hides a cached plan when access changes to %s", async (access) => {
    state.codex = readyCodex;
    const rerender = renderUsage();
    const trigger = await screen.findByRole("button", { name: "Grok Build usage" });
    await waitFor(() => expect(trigger).toHaveAccessibleDescription(/75% remaining/));
    state.cursorEnabled = access !== "disabled";
    state.supportSession = access === "support session";
    rerender();
    expect(screen.queryByRole("button", { name: "Grok Build usage" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "ChatGPT usage" })).toBeVisible();
  });

  it("fetches live usage only after the member asks to refresh a missing snapshot", async () => {
    saved = false;
    renderUsage();
    await userEvent.click(await screen.findByRole("button", { name: "Grok Build usage" }));
    expect(readLivePlan).not.toHaveBeenCalled();
    const panel = within(screen.getByRole("dialog", { name: "Usage" }));
    await userEvent.click(panel.getByRole("button", { name: "Refresh usage" }));
    expect(await panel.findByRole("meter", { name: /Grok Models used/i })).toHaveAttribute("aria-valuenow", "25");
    expect(readLivePlan).toHaveBeenCalledTimes(1);
  });

  it("joins the account card's refresh when a previous response had no plan usage", async () => {
    saved = false;
    const accountResponse = deferredResponse();
    readLivePlan.mockResolvedValueOnce(Response.json({})).mockReturnValue(accountResponse.promise);
    renderUsage({ status: "ready" });
    await screen.findByText("Plan usage unavailable.");
    await userEvent.click(screen.getByRole("button", { name: "Refresh usage" }));
    await waitFor(() => expect(readLivePlan).toHaveBeenCalledTimes(2));

    await userEvent.click(await screen.findByRole("button", { name: "Grok Build usage" }));
    const panel = within(screen.getByRole("dialog", { name: "Usage" }));
    await userEvent.click(panel.getByRole("button", { name: "Refresh usage" }));
    expect(await panel.findByText("Refreshing usage…")).toBeVisible();
    expect(readLivePlan).toHaveBeenCalledTimes(2);

    accountResponse.resolve(Response.json({}));
    expect(await panel.findByText(/did not return plan usage/i)).toBeVisible();
  });

  it.each([
    [503, /could not refresh usage/i],
    [200, /did not return plan usage/i],
  ])("reports a refresh with status %s only after a sidebar click", async (status, message) => {
    saved = false;
    const accountResponse = deferredResponse();
    const sidebarResponse = deferredResponse();
    readLivePlan.mockReturnValueOnce(accountResponse.promise).mockReturnValueOnce(sidebarResponse.promise);
    renderUsage({ status: "ready" });
    await userEvent.click(await screen.findByRole("button", { name: "Grok Build usage" }));
    const panel = within(screen.getByRole("dialog", { name: "Usage" }));
    const refresh = panel.getByRole("button", { name: "Refresh usage" });
    expect(panel.queryByText("Refreshing usage…")).not.toBeInTheDocument();
    await act(async () => accountResponse.resolve(Response.json({}, { status })));
    await waitFor(() => expect(screen.queryByText("Loading Grok Build usage…")).not.toBeInTheDocument());
    expect(panel.queryByText(message)).not.toBeInTheDocument();
    await userEvent.click(refresh);
    expect(await panel.findByText("Refreshing usage…")).toBeVisible();
    expect(refresh).toBeDisabled();
    sidebarResponse.resolve(Response.json({}, { status }));
    expect(await panel.findByText(message)).toBeVisible();
    expect(readLivePlan).toHaveBeenCalledTimes(2);
    expect(refresh).toBeEnabled();
  });
});

describe("usage panel", () => {
  it("shows Usage unavailable for a ready connection without saved usage", async () => {
    state.claude = readyClaude([]);
    renderUsage();
    await userEvent.click(screen.getByRole("button", { name: "Claude usage" }));
    expect(within(screen.getByRole("dialog", { name: "Usage" })).getByText("Usage unavailable")).toBeVisible();
  });

  it("shows only the reported windows with their labels", async () => {
    state.claude = readyClaude([{ id: "seven_day", usedPercent: 40, resetsAt: inHours(30) }]);
    renderUsage();
    await userEvent.click(screen.getByRole("button", { name: "Claude usage" }));
    const rows = screen.getAllByTestId("subscription-usage-row");
    expect(rows).toHaveLength(1);
    expect(rows[0]).toHaveTextContent("Weekly");
    expect(rows[0]).toHaveTextContent("60% remaining");
    expect(rows[0]).toHaveTextContent("Resets in 1d 6h");
  });

  it("shows Update needed for an expired window and keeps the other provider's usage", async () => {
    state.claude = readyClaude([{ id: "five_hour", usedPercent: 10, resetsAt: inHours(-1) }]);
    state.codex = readyCodex;
    state.codexUsage = loaded([
      codexConnection("c1", "ada@example.com", [
        { limitId: "codex", primary: { usedPercent: 25, windowDurationMins: "300", resetsAt: inHours(2) } },
      ]),
    ]);
    renderUsage();

    const claude = screen.getByRole("button", { name: "Claude usage" });
    expect(claude).toHaveAccessibleDescription("5-hour Update needed");
    await userEvent.click(claude);
    expect(screen.getByTestId("subscription-usage-row")).toHaveTextContent("Update needed");
    await userEvent.keyboard("{Escape}");

    await userEvent.click(screen.getByRole("button", { name: "ChatGPT usage" }));
    const row = screen.getByTestId("subscription-usage-row");
    expect(row).toHaveTextContent("5-hour");
    expect(row).toHaveTextContent("75% remaining");
  });

  it("ignores usage from connections that are not ready", async () => {
    state.codex = readyCodex;
    state.codexUsage = loaded([
      codexConnection(
        "c1",
        "old@example.com",
        [{ limitId: "codex", primary: { usedPercent: 25, windowDurationMins: "300" } }],
        "reconnect_required",
      ),
    ]);
    renderUsage();
    await userEvent.click(screen.getByRole("button", { name: "ChatGPT usage" }));
    expect(screen.queryByTestId("subscription-usage-row")).not.toBeInTheDocument();
    expect(within(screen.getByRole("dialog", { name: "Usage" })).getByText("Usage unavailable")).toBeVisible();
  });

  it("groups rows by connection when several Codex connections are ready", async () => {
    state.codex = readyCodex;
    const limit = { limitId: "codex", primary: { usedPercent: 50, windowDurationMins: "300" } };
    state.codexUsage = loaded([
      codexConnection("c1", "ada@example.com", [limit]),
      codexConnection("c2", "work", [limit]),
    ]);
    renderUsage();
    await userEvent.click(screen.getByRole("button", { name: "ChatGPT usage" }));
    expect(screen.getByText("ada@example.com")).toBeInTheDocument();
    expect(screen.getByText("work")).toBeInTheDocument();
    expect(screen.getAllByTestId("subscription-usage-row")).toHaveLength(2);
  });

  it("links the panel to the provider settings page", async () => {
    state.claude = readyClaude();
    renderUsage();
    await userEvent.click(screen.getByRole("button", { name: "Claude usage" }));
    const link = within(screen.getByLabelText("Usage")).getByRole("link");
    expect(link.getAttribute("href")).toBe(`/${FACTORIES_ORGANIZATION_ID}/workspaces/rf/settings/account/claude-code`);
  });

  it("switches to the hovered provider even when the previous panel was opened by a click", async () => {
    state.claude = readyClaude();
    state.codex = readyCodex;
    renderUsage();
    const user = userEvent.setup();
    const claude = screen.getByRole("button", { name: "Claude usage" });
    const codex = screen.getByRole("button", { name: "ChatGPT usage" });

    await user.click(claude);
    await user.hover(codex);
    expect(within(screen.getByLabelText("Usage")).getByRole("link", { name: "ChatGPT settings" })).toBeVisible();

    await user.hover(claude);
    expect(within(screen.getByLabelText("Usage")).getByRole("link", { name: "Claude settings" })).toBeVisible();
  });
});

describe("keyboard use", () => {
  it("opens on focus, stays open on Enter, and closes on Escape with focus on the trigger", async () => {
    state.claude = readyClaude([{ id: "five_hour", usedPercent: 10, resetsAt: inHours(2) }]);
    renderUsage();
    const trigger = screen.getByRole("button", { name: "Claude usage" });

    await userEvent.tab();
    expect(trigger).toHaveFocus();
    expect(screen.getByLabelText("Usage")).toBeInTheDocument();

    await userEvent.keyboard("{Enter}");
    expect(screen.getByLabelText("Usage")).toBeInTheDocument();

    await userEvent.keyboard("{Escape}");
    expect(screen.queryByLabelText("Usage")).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("keeps the panel open when tabbing into the settings link and returns focus on Escape", async () => {
    state.claude = readyClaude([{ id: "five_hour", usedPercent: 10, resetsAt: inHours(2) }]);
    renderUsage();
    await userEvent.tab();
    await userEvent.tab();
    expect(within(screen.getByLabelText("Usage")).getByRole("link")).toHaveFocus();
    expect(screen.getByLabelText("Usage")).toBeInTheDocument();

    await userEvent.keyboard("{Escape}");
    expect(screen.queryByLabelText("Usage")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Claude usage" })).toHaveFocus();
  });

  it("opens on hover", async () => {
    state.claude = readyClaude();
    renderUsage();
    await userEvent.hover(screen.getByRole("button", { name: "Claude usage" }));
    expect(screen.getByLabelText("Usage")).toBeInTheDocument();
  });
});

describe("PublicFactoriesSidebar", () => {
  it("renders no usage controls", () => {
    state.claude = readyClaude();
    state.codex = readyCodex;
    render(
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <TooltipProvider>
            <PublicFactoriesSidebar
              organizationId={FACTORIES_ORGANIZATION_ID}
              factoryKey="RF"
              workspaceName="Refunds"
              account={null}
            />
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    expect(screen.queryByTestId("sidebar-subscription-usage")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /usage/i })).not.toBeInTheDocument();
  });
});
