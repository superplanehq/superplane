import { expect, it } from "bun:test";
import { defaultFactoriesFixture, PRIMARY_FACTORY_ID } from "./factoryPageResponses";
import { fetchFactoryPageFixture } from "./handlers";

it.each([
  ["AGENT_HARNESS_CODEX", "codex"],
  ["AGENT_HARNESS_CLAUDE_CODE", "claude"],
])(
  "updates the onboarding provider and clears the previous Grok Build owner for %s",
  async (agentHarness, provider) => {
    const fixture = structuredClone(defaultFactoriesFixture);
    const update = (body: object) =>
      fetchFactoryPageFixture(
        `/api/v1/factories/${PRIMARY_FACTORY_ID}/onboarding`,
        { method: "PATCH", body: JSON.stringify(body) },
        fixture,
      );
    await update({ codexSubscription: true, agentHarness: "AGENT_HARNESS_CURSOR", defaultOwnerId: "previous" });
    const response = await update({ codexSubscription: true, agentHarness, defaultOwnerId: "" });
    await expect(response.json()).resolves.toMatchObject({
      factory: { onboarding: { subscriptionProvider: provider, codexDefaultOwnerId: "" } },
    });
  },
);
