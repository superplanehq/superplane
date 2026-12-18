import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "bun:test";

import { factoriesDescribeFactory, type MeClaudeConnection } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import { PRIMARY_FACTORY_ID, PRIMARY_FACTORY_KEY } from "../../__fixtures__/factoryPageResponses";
import {
  CONNECTED_SETUP_INTEGRATIONS,
  CONNECT_AGENT,
  HOSTED_AND_KEYS,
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

function mountAgentStep(hosted = false) {
  const fixture = factoriesFixtureWithSetupAnswers(SETUP_ANSWERS.issues, {
    organizationWorkspaceUsage: hosted ? HOSTED_DEFAULT_USAGE_REPORT : NO_GRANT_USAGE_REPORT,
  });
  fixture.workspaceModelSources = hosted
    ? HOSTED_AND_KEYS
    : claudeConnection?.eligible === false
      ? CONNECT_AGENT
      : { showConnectAgent: true, ready: [{ id: "claude-subscription" }] };
  fixture.organizationBilling = { billingEnabled: false, productFeatures: { byo_key: hosted } };
  fixture.factories = fixture.factories.map((factory) =>
    factory.id === PRIMARY_FACTORY_ID ? { ...factory, lines: [] } : factory,
  );
  fixture.appsByFactoryId = { [PRIMARY_FACTORY_ID]: [] };
  fixture.intakesByFactoryId = { [PRIMARY_FACTORY_ID]: [] };
  return render(
    <FactoriesHarness
      mode="app"
      experimentalFeatures={hosted ? ["organization_byok", "claude_code_byos"] : []}
      billingEnabled={false}
      pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/setup?step=agent`}
      factoriesFixture={fixture}
      orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
      pageOverrides={{ onboarding: OnboardingPage }}
    />,
  );
}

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

it("offers hosted models and API keys without subscriptions when a hosted default exists", async () => {
  localStorage.setItem(`superplane:onboarding-model-source:${PRIMARY_FACTORY_ID}`, "claude-subscription");
  mountAgentStep(true);
  expect(await screen.findByRole("button", { name: /Use your own key/ })).toBeInTheDocument();
  expect(screen.getByRole("button", { name: /SuperPlane-hosted models/ })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /Codex subscription/ })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /Claude Code subscription/ })).not.toBeInTheDocument();
  expect(screen.queryByRole("dialog", { name: "Connect Claude Code" })).not.toBeInTheDocument();
});
