import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "bun:test";
import { MemoryRouter } from "react-router";
import { TaskRelationships } from "./TaskRelationships";

const { list, update, create } = vi.hoisted(() => ({ list: vi.fn(), update: vi.fn(), create: vi.fn() }));
vi.mock("@/api-client", () => ({
  factoriesListWorkOrders: list,
  factoriesUpdateWorkOrderRelationship: update,
  factoriesCreateWorkOrderSubtask: create,
}));
vi.mock("@/contexts/usePermissions", () => ({ usePermissions: () => ({ canAct: () => true }) }));

describe("Task relationships", () => {
  it("links the selected task as a blocker while keeping the existing parent", async () => {
    const parent = { id: "parent", number: "1", key: "SP-1", title: "Deployment status" };
    const api = { id: "api", number: "2", key: "SP-2", title: "Expose status in API" };
    const order = { id: "ui", number: "3", title: "Render status", relationships: { parent } };
    list.mockResolvedValue({ data: { orders: [parent, api, order] } });
    update.mockResolvedValue({ data: { relationships: { parent, blockedBy: [api] } } });
    render(
      <MemoryRouter>
        <QueryClientProvider client={new QueryClient()}>
          <TaskRelationships organizationId="org" factoryId="workspace" factoryKey="sp" order={order} />
        </QueryClientProvider>
      </MemoryRouter>,
    );
    expect(screen.getByRole("link", { name: /Deployment status/ })).toHaveAttribute(
      "href",
      "/org/workspaces/sp/task/1",
    );
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Add relationship" }));
    await user.click(screen.getByRole("menuitem", { name: "Mark as blocked by" }));
    await user.type(screen.getByRole("combobox"), "SP-2");
    await user.click(await screen.findByRole("option", { name: /Expose status in API/ }));
    await waitFor(() =>
      expect(update).toHaveBeenCalledWith(
        expect.objectContaining({
          path: { factoryId: "workspace", orderId: "ui" },
          body: { relatedOrderId: "api", relationship: "blocked_by", remove: false },
        }),
      ),
    );
  });
});

it("creates a subtask under the task the user is viewing", async () => {
  create.mockResolvedValue({ data: { order: { id: "child", number: "4" } } });
  render(
    <MemoryRouter>
      <QueryClientProvider client={new QueryClient()}>
        <TaskRelationships organizationId="org" factoryId="workspace" factoryKey="sp" order={{ id: "parent" }} />
      </QueryClientProvider>
    </MemoryRouter>,
  );
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Add subtask" }));
  await user.click(screen.getByRole("menuitem", { name: "Create subtask" }));
  await user.type(screen.getByLabelText("Title"), "Expose status");
  await user.click(screen.getByRole("button", { name: "Create subtask" }));
  await waitFor(() =>
    expect(create).toHaveBeenCalledWith(
      expect.objectContaining({
        path: { factoryId: "workspace", parentOrderId: "parent" },
        body: expect.objectContaining({ title: "Expose status" }),
      }),
    ),
  );
});

it("keeps an archived child visible and removable without linking to its unavailable page", async () => {
  const child = { id: "archived", key: "SP-4", title: "Earlier approach", result: "RESULT_ARCHIVED" as const };
  render(
    <MemoryRouter>
      <QueryClientProvider client={new QueryClient()}>
        <TaskRelationships
          organizationId="org"
          factoryId="workspace"
          factoryKey="sp"
          order={{ id: "parent", relationships: { children: [child] } }}
        />
      </QueryClientProvider>
    </MemoryRouter>,
  );
  expect(screen.getByText("Earlier approach")).toBeVisible();
  expect(screen.getByText("Archived")).toBeVisible();
  expect(screen.queryByRole("link", { name: /Earlier approach/ })).toBeNull();
  await userEvent.setup().click(screen.getByRole("button", { name: /Remove SP-4/ }));
  await waitFor(() =>
    expect(update).toHaveBeenCalledWith(
      expect.objectContaining({
        body: { relatedOrderId: "archived", relationship: "child", remove: true },
      }),
    ),
  );
});
