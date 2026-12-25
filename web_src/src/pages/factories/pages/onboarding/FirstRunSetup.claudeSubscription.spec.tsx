import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "bun:test";

import { factoriesDescribeFactory, type FactoriesWorkspaceModelSources, type MeClaudeConnection } from "@/api-client";
import { client } from "@/api-client/client.gen";
import { FactoriesHarness } from "../../__fixtures__/FactoriesHarness";
import { ARNOLD_USER, STORYBOOK_ME_USER_ID } from "../../__fixtures__/factoryPageIds";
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
const cursorSignInUrl = "https://cursor.com/login?attempt=example";
const cursorAttemptId = "c139a286-60b3-4dd8-8063-841bac16f1e0";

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

function buildWorkspaceModelSources(
  hosted: boolean,
  providerKeys: boolean,
  claudeConnection: MeClaudeConnection | undefined,
): FactoriesWorkspaceModelSources {
  const claudeSource = { id: "claude-subscription" };
  if (hosted) {
    const claudeReady = claudeConnection?.status === "ready";
    return {
      ...HOSTED_AND_KEYS,
      ready: [...HOSTED_AND_KEYS.ready, ...(claudeReady ? [claudeSource] : [])],
      connectable: [...(providerKeys ? HOSTED_AND_KEYS.connectable : []), ...(claudeReady ? [] : [claudeSource])],
    };
  }

  const sources =
    claudeConnection?.eligible === false
      ? CONNECT_AGENT
      : { showConnectAgent: true, ready: [claudeSource], connectable: [] };
  return { ...sources, connectable: [...sources.connectable, { id: "cursor-subscription" }] };
}

function mountAgentStep({
  hosted = false,
  providerKeys = hosted,
  cursor,
  savedCursorOwnerId,
}: { hosted?: boolean; providerKeys?: boolean; cursor?: "ready" | "pending"; savedCursorOwnerId?: string } = {}) {
  const answers = savedCursorOwnerId
    ? {
        ...SETUP_ANSWERS.issues,
        agentHarness: "AGENT_HARNESS_CURSOR" as const,
        codexSubscription: true,
        subscriptionProvider: "cursor",
        codexDefaultOwnerId: savedCursorOwnerId,
      }
    : SETUP_ANSWERS.issues;
  const fixture = factoriesFixtureWithSetupAnswers(answers, {
    organizationWorkspaceUsage: hosted ? HOSTED_DEFAULT_USAGE_REPORT : NO_GRANT_USAGE_REPORT,
  });
  fixture.workspaceModelSources = buildWorkspaceModelSources(hosted, providerKeys, claudeConnection);
  fixture.organizationBilling = { billingEnabled: false, productFeatures: { byo_key: providerKeys } };
  if (savedCursorOwnerId) fixture.cursorMembers = [{ userId: savedCursorOwnerId }];
  if (cursor)
    fixture.cursorConnection = {
      status: cursor,
      available: true,
      loginUrl: cursor === "pending" ? cursorSignInUrl : undefined,
      attemptId: cursor === "pending" ? cursorAttemptId : undefined,
    };
  fixture.factories = fixture.factories.map((factory) =>
    factory.id === PRIMARY_FACTORY_ID ? { ...factory, lines: [] } : factory,
  );
  fixture.appsByFactoryId = { [PRIMARY_FACTORY_ID]: [] };
  fixture.intakesByFactoryId = { [PRIMARY_FACTORY_ID]: [] };
  return render(
    <FactoriesHarness
      mode="app"
      experimentalFeatures={[...(providerKeys ? ["organization_byok"] : []), ...(hosted ? ["cursor"] : [])]}
      billingEnabled={false}
      pathSuffix={`workspaces/${PRIMARY_FACTORY_KEY}/setup?step=agent`}
      factoriesFixture={fixture}
      orgIntegrations={CONNECTED_SETUP_INTEGRATIONS}
      pageOverrides={{ onboarding: OnboardingPage }}
    />,
  );
}

it("requires the setup user's Grok Build sign-in even when another member is connected", async () => {
  const user = userEvent.setup();
  // The fixture represents the workspace after the setup user signs in.
  let signedIn = false;
  client.setConfig({
    fetch: async (request) => {
      if (request instanceof Request && !signedIn) {
        const { pathname } = new URL(request.url);
        if (pathname.endsWith("/owner-eligibility")) {
          return Response.json({ members: [{ userId: ARNOLD_USER.id, eligible: true }] });
        }
        if (pathname.endsWith("/me/cursor-connection")) {
          signedIn = request.method === "POST";
          return Response.json({ connection: { available: true, status: signedIn ? "ready" : "disconnected" } });
        }
      }
      return globalThis.fetch(request);
    },
  });
  mountAgentStep({ cursor: "ready" });
  await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }, { timeout: 8000 }));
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
  mountAgentStep({ cursor: "pending" });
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

it("resumes the pending sign-in from the opening request when the cached status is disconnected", async () => {
  localStorage.setItem(`superplane:onboarding-model-source:${PRIMARY_FACTORY_ID}`, "cursor-subscription");
  let reopened = false;
  let release = () => {};
  const openingRequest = new Promise<void>((resolve) => {
    release = resolve;
  });
  client.setConfig({
    fetch: async (request) => {
      if (request instanceof Request && request.url.endsWith("/me/cursor-connection")) {
        if (reopened) await openingRequest;
        return Response.json({
          connection: reopened
            ? { status: "pending", available: true, attemptId: cursorAttemptId }
            : { status: "disconnected", available: true },
        });
      }
      return globalThis.fetch(request);
    },
  });
  const user = userEvent.setup();
  mountAgentStep();
  const connect = await screen.findByRole("button", { name: "Connect Grok Build" }, { timeout: 8000 });
  await user.click(connect);
  await screen.findByRole("button", { name: "Sign in to Grok Build" });
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  reopened = true;
  await user.click(connect);
  release();
  expect(await screen.findByRole("button", { name: "Cancel sign-in" })).toBeEnabled();
}, 20000);

it("retries the original Grok Build cancellation after a replacement appears", async () => {
  localStorage.setItem(`superplane:onboarding-model-source:${PRIMARY_FACTORY_ID}`, "cursor-subscription");
  const replacement = "6928dc2d-70f7-48bc-90a2-61f37530b310";
  const canceled: string[] = [];
  client.setConfig({
    fetch: async (request) => {
      if (request instanceof Request && request.url.endsWith("/me/cursor-connection:cancel")) {
        const body = (await request.json()) as { attemptId: string };
        canceled.push(body.attemptId);
        if (canceled.length === 1) throw new TypeError("Response lost");
        return Response.json({ connection: { status: "pending", available: true, attemptId: replacement } });
      }
      if (canceled.length && request instanceof Request && request.url.endsWith("/me/cursor-connection")) {
        return Response.json({ connection: { status: "pending", available: true, attemptId: replacement } });
      }
      return globalThis.fetch(request);
    },
  });
  const user = userEvent.setup();
  mountAgentStep({ cursor: "pending" });
  const connect = await screen.findByRole("button", { name: "Connect Grok Build" }, { timeout: 8000 });
  await user.click(connect);
  await user.click(await screen.findByRole("button", { name: "Cancel sign-in" }));
  const retry = await screen.findByRole("button", { name: "Retry cancellation" });
  await waitFor(() => expect(retry).toBeEnabled());
  await user.click(retry);
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(canceled).toEqual([cursorAttemptId, cursorAttemptId]);
  await user.click(connect);
  await user.click(await screen.findByRole("button", { name: "Cancel sign-in" }));
  await waitFor(() => expect(canceled).toEqual([cursorAttemptId, cursorAttemptId, replacement]));
}, 20000);

it("does not cancel another tab's Grok Build sign-in discovered after opening setup", async () => {
  localStorage.setItem(`superplane:onboarding-model-source:${PRIMARY_FACTORY_ID}`, "cursor-subscription");
  let pending = false;
  const cancel = vi.fn();
  client.setConfig({
    fetch: async (request) => {
      if (request instanceof Request && request.url.endsWith("/me/cursor-connection:cancel")) cancel();
      if (request instanceof Request && request.url.endsWith("/me/cursor-connection")) {
        pending ||= request.method === "POST";
        return Response.json({
          connection: pending
            ? { available: true, status: "pending", attemptId: cursorAttemptId }
            : { available: true, status: "disconnected" },
        });
      }
      return globalThis.fetch(request);
    },
  });
  const user = userEvent.setup();
  mountAgentStep();
  await user.click(await screen.findByRole("button", { name: "Connect Grok Build" }, { timeout: 8000 }));
  await user.click(await screen.findByRole("button", { name: "Sign in to Grok Build" }));
  await user.click(await screen.findByRole("button", { name: "Back" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  expect(cancel).not.toHaveBeenCalled();
}, 20000);

it("uses the setup user as the Grok Build owner even if a draft has another owner", async () => {
  const user = userEvent.setup();
  mountAgentStep({ cursor: "ready", savedCursorOwnerId: ARNOLD_USER.id });
  await user.click(await screen.findByRole("button", { name: /Grok Build subscription/ }, { timeout: 8000 }));
  const finish = screen.getByTestId("first-run-finish-setup");
  await waitFor(() => expect(finish).toBeEnabled());
  expect(screen.queryByRole("region", { name: "Default task owner" })).not.toBeInTheDocument();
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

it("finishes setup with a Claude subscription when a hosted default is set", async () => {
  const user = userEvent.setup();
  claudeConnection = { status: "ready" };
  mountAgentStep({ hosted: true });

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

it("offers Claude alongside hosted models and still hides Codex and Grok Build", async () => {
  localStorage.setItem(`superplane:onboarding-model-source:${PRIMARY_FACTORY_ID}`, "cursor-subscription");
  mountAgentStep({ hosted: true, cursor: "ready" });
  expect(await screen.findByRole("button", { name: /Use your own key/ })).toBeInTheDocument();
  expect(screen.getByRole("button", { name: /SuperPlane-hosted models/ })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /Codex subscription/ })).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: /Claude Code subscription/ })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: /Grok Build subscription/ })).not.toBeInTheDocument();
  expect(screen.queryByRole("dialog", { name: "Connect Claude Code" })).not.toBeInTheDocument();
});

it("lets users return to hosted models from Claude without provider keys", async () => {
  const user = userEvent.setup();
  mountAgentStep({ hosted: true, providerKeys: false });

  await user.click(await screen.findByRole("button", { name: /Claude Code subscription/ }));
  const dialog = await screen.findByRole("dialog", { name: "Connect Claude Code" });
  await user.keyboard("{Escape}");
  await waitFor(() => expect(dialog).not.toBeInTheDocument());
  const finish = screen.getByTestId("first-run-finish-setup");
  expect(finish).toBeDisabled();

  const hosted = screen.getByRole("button", { name: /SuperPlane-hosted models/ });
  expect(screen.queryByRole("button", { name: /Use your own key/ })).not.toBeInTheDocument();
  await user.click(hosted);
  expect(hosted).toHaveAttribute("aria-pressed", "true");
  expect(finish).toBeEnabled();
});
