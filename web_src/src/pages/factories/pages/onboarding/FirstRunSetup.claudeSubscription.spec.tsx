import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "bun:test";

import { factoriesDescribeFactory, type MeClaudeConnection } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import { PRIMARY_FACTORY_ID, PRIMARY_FACTORY_KEY } from "../../__fixtures__/factoryPageResponses";
import {
  CONNECTED_SETUP_INTEGRATIONS,
  factoriesFixtureWithSetupAnswers,
  SETUP_ANSWERS,
} from "../../__fixtures__/setupStoryFixtures";
import { NO_GRANT_USAGE_REPORT } from "../../__fixtures__/usageReportFixtures";
import { OnboardingPage } from "./OnboardingPage";

const installFactory = vi.hoisted(() => vi.fn().mockResolvedValue({ canvasId: "agent-app", canvasName: "agent-app" }));
vi.mock("@/pages/home/useInstallFactory", () => ({
  useInstallFactory: () => ({ installFactory, isInstalling: false }),
}));

let claudeConnection: MeClaudeConnection | undefined;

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

function mountAgentStep() {
  const fixture = factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.issues, {
    organizationWorkspaceUsage: NO_GRANT_USAGE_REPORT,
  });
  fixture.organizationBilling = { billingEnabled: false, productFeatures: { byo_key: false } };
  fixture.factories = fixture.factories.map((factory) =>
    factory.id === PRIMARY_FACTORY_ID ? { ...factory, lines: [] } : factory,
  );
  fixture.appsByFactoryId = { [PRIMARY_FACTORY_ID]: [] };
  fixture.intakesByFactoryId = { [PRIMARY_FACTORY_ID]: [] };
  return render(
    <FactoriesHarness
      mode="app"
      billingEnabled={false}
      pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/setup?step=agent`}
      factoriesFixture={fixture}
      orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
      pageOverrides={{ onboarding: OnboardingPage }}
    />,
  );
}

it("offers Claude Code next to Codex and waits for a Claude connection", async () => {
  const user = userEvent.setup();
  mountAgentStep();

  const claude = await screen.findByRole("button", { name: /Claude Code subscription/ }, { timeout: 8000 });
  expect(screen.getByRole("button", { name: /Codex subscription/ })).toBeInTheDocument();
  // Selecting an unconnected subscription opens its connection dialog.
  await user.click(claude);
  expect(claude).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByTestId("first-run-finish-setup")).toBeDisabled();
  expect(await screen.findByRole("dialog", { name: "Connect Claude Code" })).toBeInTheDocument();
  expect(screen.queryByRole("tab", { name: /Secrets/ })).not.toBeInTheDocument();
}, 20000);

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
        model: "claude-sonnet-4-6",
        planningModel: "claude-sonnet-4-6",
        credentials: { source: "subscription" },
      },
    }),
  );
}, 20000);
