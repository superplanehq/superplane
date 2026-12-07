import { expect, it } from "bun:test";

import { defaultFactoriesFixture, OPEN_WORK_ORDER, PRIMARY_FACTORY_ID } from "./factoryPageResponses";
import { fetchFactoryPageFixture } from "./handlers";

it("keeps subtask and blocker links navigable after edits", async () => {
  const fixture = structuredClone(defaultFactoriesFixture);
  const base = `/api/v1/factories/${PRIMARY_FACTORY_ID}/orders`;
  const request = async (path: string, method = "GET", body?: Record<string, unknown>) => {
    const response = await fetchFactoryPageFixture(`${base}/${path}`, { method, body: JSON.stringify(body) }, fixture);
    expect(response.status).toBe(200);
    return response.json();
  };
  const root = OPEN_WORK_ORDER.id;
  const { order: child } = await request(`${root}/subtasks`, "POST", { title: "Expose status in API" });
  expect(child.relationships.parent.id).toBe(root);
  expect((await request(String(root))).order.relationshipSummary.subtaskCount).toBe(1);
  await request(`${child.id}/relationships`, "PATCH", { relatedOrderId: root, relationship: "parent", remove: true });
  await request(`${root}/relationships`, "PATCH", { relatedOrderId: child.id, relationship: "child" });
  await request(`${child.id}/relationships`, "PATCH", { relatedOrderId: root, relationship: "blocking" });
  expect((await request(String(root))).order.relationshipSummary.openBlockerCount).toBe(1);
  await request(`${root}/relationships`, "PATCH", {
    relatedOrderId: child.id,
    relationship: "blocked_by",
    remove: true,
  });
  expect((await request(child.number)).order.relationships.blocking).toEqual([]);
});
