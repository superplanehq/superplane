import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "bun:test";

import { factoriesDescribeFactory, type MeClaudeConnection } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import { STORYBOOK_ME_USER_ID } from "../../__fixtures__/factoryPageIds";
import { PRIMARY_FACTORY_ID, PRIMARY_FACTORY_KEY } from "../../__fixtures__/factoryPageResponses";
import {
  CONNECTED_SETUP_INTEGRATIONS,
  factoriesFixtureWithSetupAnswers,
  SETUP_ANSWERS,
} from "../../__fixtures__/setupStoryFixtures";
import { HOSTED_DEFAULT_USAGE_REPORT, NO_GRANT_USAGE_REPORT } from "../../__fixtures__/usageReportFixtures";
import { OnboardingPage } from "./OnboardingPage";

const installFactory = vi.hoisted(() => vi.fn().mockResolvedValue({ canvasId: "agent-app", canvasName: "agent-app" }));
vi.mock("@/pages/home/useInstallFactory", () => ({
  useInstallFactory: () => ({ installFactory, isInstalling: false }),
}));

let claudeConnection: MeClaudeConnection | undefined;
const cursorSignInUrl = "https://cursor.com/login?attempt=example";

beforeEach(() => {
  claudeConnection = undefined;
  installFactory.mockClear();
  client.setConfig({
    baseUrl: "http://localhost",
    fetch: async (request) => {
      if (request instanceof Request && request.method === "GET" && request.url.endsWith("/me/claude-connection")) {
        return Response.json({ connection: claudeConnection ?? { status: "disconnected" } });
      }
      return globalThis.fetch(request);
    },
  });
  Element.prototype.scrollIntoView ??= vi.fn();
  localStorage.clear();
});

function mountAgentStep(hosted = false, cursor?: "ready" | "pending") {
  const fixture = factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.issues, {
    organizationWorkspaceUsage: hosted ? HOSTED_DEFAULT_USAGE_REPORT : NO_GRANT_USAGE_REPORT,
  });
  fixture.organizationBilling = { billingEnabled: false, productFeatures: { byo_key: hosted } };
  if (cursor)
    fixture.cursorConnection = {
      status: cursor,
      available: true,
      loginUrl: cursor === "pending" ? cursorSignInUrl : undefined,
    };
  fixture.factories = fixture.factories.map((factory) =>
    factory.id === PRIMARY_FACTORY_ID ? { ...factory, lines: [] } : factory,
  );
  fixture.appsByFactoryId = { [PRIMARY_FACTORY_ID]: [] };
  fixture.intakesByFactoryId = { [PRIMARY_FACTORY_ID]: [] };
  return render(
    <FactoriesHarness
      mode="app"
      experimentalFeatures={hosted ? ["organization_byok", "claude_code_byos", "cursor"] : []}
      billingEnabled={false}
      pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/setup?step=agent`}
      factoriesFixture={fixture}
      orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
      pageOverrides={{ onboarding: OnboardingPage }}
    />,
  );
}

it("confirms the first Grok Build owner after signing in from onboarding", async () => {
  const user = userEvent.setup();
  // The fixture represents the workspace after the first member signs in.
  let signedIn = false;
  client.setConfig({
    fetch: async (request) => {
      if (request instanceof Request && !signedIn) {
        const { pathname } = new URL(request.url);
        if (pathname.endsWith("/owner-eligibility")) return Response.json({ members: [] });
        if (pathname.endsWith("/me/cursor-connection")) {
          signedIn = request.method === "POST";
          return Response.json({ connection: { available: true, status: signedIn ? "ready" : "disconnected" } });
        }
      }
      return globalThis.fetch(request);
    },
  });
  mountAgentStep(false, "ready");
  await user.click(await screen.findByRole("button", { name: /Grok Build subscription/ }, { timeout: 8000 }));
  await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }));
  const signIn = await screen.findByRole("button", { name: "Sign in to Grok Build" });
  expect(screen.getAllByRole("dialog")).toHaveLength(1);
  expect(screen.getByTestId("first-run-finish-setup")).toBeDisabled();
  await user.click(signIn);
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  await waitFor(() => expect(screen.getByTestId("first-run-finish-setup")).toBeEnabled());
  expect(installFactory).not.toHaveBeenCalled();
}, 20000);

it("resumes a pending Grok Build sign-in without activating the workspace after cancellation", async () => {
  localStorage.setItem(`superplane:onboarding-model-source:${PRIMARY_FACTORY_ID}`, "cursor-subscription");
  const user = userEvent.setup();
  mountAgentStep(false, "pending");
  await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }, { timeout: 8000 }));
  const cancel = await screen.findByRole("button", { name: "Cancel sign-in" });
  expect(screen.getByRole("dialog").outerHTML).not.toContain(cursorSignInUrl);
  const open = vi.spyOn(window, "open").mockReturnValue(null);
  try {
    await user.click(screen.getByRole("button", { name: "Open Grok Build" }));
    expect(open).toHaveBeenCalledWith(cursorSignInUrl, "_blank", "noopener,noreferrer");
  } finally {
    open.mockRestore();
  }
  await user.click(cancel);
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(screen.getByTestId("first-run-finish-setup")).toBeDisabled();
  expect(installFactory).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Connect Grok Build" }));
  expect(await screen.findByRole("button", { name: "Sign in to Grok Build" })).toBeEnabled();
}, 20000);

it("confirms a connected Grok Build owner during setup without opt-in", async () => {
  const user = userEvent.setup();
  mountAgentStep(false, "ready");
  await user.click(await screen.findByRole("button", { name: /Grok Build subscription/ }, { timeout: 8000 }));
  const finish = screen.getByTestId("first-run-finish-setup");
  await waitFor(() => expect(finish).toBeEnabled());
  expect(installFactory).not.toHaveBeenCalled();
  await user.click(finish);
  await waitFor(async () => {
    const saved = await factoriesDescribeFactory({ path: { id: PRIMARY_FACTORY_ID } });
    expect(saved.data?.factory?.onboarding).toMatchObject({
      agentHarness: "AGENT_HARNESS_CURSOR",
      codexSubscription: true,
      codexDefaultOwnerId: STORYBOOK_ME_USER_ID,
    });
  });
  await waitFor(() =>
    expect(installFactory).toHaveBeenCalledWith(
      expect.objectContaining({
        agentRewrite: expect.objectContaining({ component: "runnerCursor", credentials: { source: "subscription" } }),
      }),
    ),
  );
}, 20000);

it.each(["disconnected", "ready"] as const)(
  "requires an eligible connection when Claude is %s",
  async (status) => {
    const user = userEvent.setup();
    claudeConnection = { status, eligible: false };
    mountAgentStep();

    const claude = await screen.findByRole("button", { name: /Claude Code subscription/ }, { timeout: 8000 });
    expect(screen.getByRole("button", { name: /Codex subscription/ })).toBeInTheDocument();
    // Selecting an unconnected subscription opens its connection dialog.
    await user.click(claude);
    expect(claude).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("first-run-finish-setup")).toBeDisabled();
    expect(await screen.findByRole("dialog", { name: "Connect Claude Code" })).toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: /Secrets/ })).not.toBeInTheDocument();
  },
  20000,
);

it("finishes setup on Claude Code with the member's Claude subscription", async () => {
  const user = userEvent.setup();
  claudeConnection = { status: "ready" };
  mountAgentStep();

  const claude = await screen.findByRole("button", { name: /Claude Code subscription/ }, { timeout: 8000 });
  await user.click(claude);
  await waitFor(() => expect(screen.getByTestId("first-run-finish-setup")).toBeEnabled());
  await user.click(screen.getByTestId("first-run-finish-setup"));

  await waitFor(async () => {
    const saved = await factoriesDescribeFactory({ path: { id: PRIMARY_FACTORY_ID } });
    expect(saved.data?.factory?.onboarding?.completedAt).toBeTruthy();
    expect(saved.data?.factory?.onboarding?.codexSubscription).toBe(true);
    expect(saved.data?.factory?.onboarding?.agentHarness).toBe("AGENT_HARNESS_CLAUDE_CODE");
  });
  expect(installFactory).toHaveBeenCalledWith(
    expect.objectContaining({
      agentRewrite: {
        component: "runnerClaudeCode",
        model: "",
        planningModel: "",
        credentials: { source: "subscription" },
      },
    }),
  );
}, 20000);

it("hides subscriptions with a hosted default even when Grok Build is enabled and saved", async () => {
  localStorage.setItem(`superplane:onboarding-model-source:${PRIMARY_FACTORY_ID}`, "cursor-subscription");
  mountAgentStep(true, "ready");
  expect(await screen.findByRole("button", { name: /Use your own key/ })).toBeInTheDocument();
  expect(screen.getByRole("button", { name: /SuperPlane-hosted models/ })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /Codex subscription/ })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /Claude Code subscription/ })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /Grok Build subscription/ })).not.toBeInTheDocument();
  expect(screen.queryByRole("dialog", { name: "Connect Claude Code" })).not.toBeInTheDocument();
});
