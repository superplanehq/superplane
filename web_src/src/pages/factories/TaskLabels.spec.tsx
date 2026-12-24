import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { useDismissOnEscape } from "@/hooks/useDismissOnEscape";
import { TaskLabels } from "./TaskLabels";

const { listLabels, updateLabels, deleteLabel, feature } = vi.hoisted(() => ({
  listLabels: vi.fn(),
  updateLabels: vi.fn(),
  deleteLabel: vi.fn(),
  feature: { enabled: true, canEditWorkspace: true },
}));
vi.mock("@/contexts/usePermissions", () => ({
  usePermissions: () => ({
    canAct: (resource: string, action: string) =>
      feature.canEditWorkspace && resource === "factories" && action === "update",
  }),
}));
vi.mock("@/hooks/useExperimentalFeature", () => ({
  useExperimentalFeature: (organizationId: string) => ({
    has: (id: string) => feature.enabled && organizationId === "org-1" && id === "factory_task_labels",
  }),
}));
vi.mock("@/api-client", () => ({
  factoriesListTaskLabels: listLabels,
  factoriesUpdateWorkOrderLabels: updateLabels,
  factoriesDeleteTaskLabel: deleteLabel,
}));

const workspace = { organizationId: "org-1", factoryId: "factory-1" };
const labels = [{ id: "a", name: "Security review" }];

function renderLabels(ui: React.ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
  return userEvent.setup();
}

function TaskPopup({ onDismiss }: { onDismiss: () => void }) {
  useDismissOnEscape(onDismiss);
  return <TaskLabels {...workspace} orderId="order-1" canUpdate labels={labels} />;
}

describe("task labels", () => {
  beforeEach(() => {
    updateLabels.mockReset().mockResolvedValue({ data: { order: { id: "order-1", labelsRevision: "2" } } });
    listLabels.mockReset().mockResolvedValue({ data: { labels } });
    deleteLabel.mockReset().mockResolvedValue({ data: {} });
    feature.enabled = true;
    feature.canEditWorkspace = true;
  });

  it("hides saved names and edit controls without requesting labels when disabled", () => {
    feature.enabled = false;
    renderLabels(<TaskLabels {...workspace} orderId="order-1" canUpdate labels={labels} />);
    expect(screen.queryByText("Security review")).not.toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    expect(listLabels).not.toHaveBeenCalled();
    expect(updateLabels).not.toHaveBeenCalled();
  });

  it("offers inline creation for a partial match, reuses an exact match, and closes with Escape", async () => {
    listLabels.mockResolvedValueOnce({ data: { labels: [{ id: "b", name: "Billing" }], totalCount: 2 } });
    listLabels.mockResolvedValue({ data: { labels, totalCount: 2 } });
    const user = renderLabels(<TaskLabels {...workspace} orderId="order-1" canUpdate />);
    const trigger = screen.getByRole("button", { name: "Add label" });
    await user.click(trigger);
    await screen.findByRole("option", { name: "Security review" });
    const input = screen.getByRole("combobox");
    await user.type(input, "security");
    expect(screen.getByRole("option", { name: /Create/ })).toBeInTheDocument();
    await user.type(input, "  review ");
    expect(screen.queryByRole("option", { name: /Create/ })).not.toBeInTheDocument();
    await user.keyboard("{Enter}");
    await waitFor(() =>
      expect(updateLabels).toHaveBeenCalledWith(expect.objectContaining({ body: { add: ["Security review"] } })),
    );
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("combobox")).not.toBeInTheDocument());
    await waitFor(() => expect(trigger).toHaveFocus());
  });

  it("uses the saved spelling when equivalent Unicode input matches a workspace label", async () => {
    listLabels.mockResolvedValue({ data: { labels: [{ name: "Straße" }] } });
    const user = renderLabels(<TaskLabels {...workspace} orderId="order-1" canUpdate />);
    await user.click(screen.getByRole("button", { name: "Add label" }));
    await screen.findByRole("option", { name: "Straße" });
    await user.type(screen.getByRole("combobox"), "STRASSE");
    expect(screen.queryByRole("option", { name: /Create/ })).not.toBeInTheDocument();
    await user.keyboard("{Enter}");
    await waitFor(() =>
      expect(updateLabels).toHaveBeenCalledWith(expect.objectContaining({ body: { add: ["Straße"] } })),
    );
  });

  it("keeps confirmed labels when removal fails and retries the same delta", async () => {
    updateLabels.mockRejectedValueOnce(new Error("Network error"));
    const user = renderLabels(<TaskLabels {...workspace} orderId="order-1" canUpdate labels={labels} />);
    await user.click(screen.getByRole("button", { name: "Remove Security review" }));
    await screen.findByRole("alert");
    expect(screen.getByText("Security review")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(updateLabels).toHaveBeenCalledTimes(2));
    expect(updateLabels).toHaveBeenLastCalledWith(
      expect.objectContaining({
        path: { factoryId: "factory-1", orderId: "order-1" },
        body: { remove: ["Security review"] },
      }),
    );
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
  });

  it("still lets an editor search and remove labels when the task is at the limit", async () => {
    const existing = Array.from({ length: 20 }, (_, i) => ({ name: `Label ${i + 1}` }));
    listLabels.mockResolvedValue({ data: { labels: [{ name: "Extra" }] } });
    const user = renderLabels(<TaskLabels {...workspace} orderId="order-1" canUpdate labels={existing} />);
    await user.click(screen.getByRole("button", { name: "Edit labels" }));
    expect(await screen.findByRole("option", { name: "Extra" })).toHaveAttribute("aria-disabled", "true");
    await user.type(screen.getByRole("combobox"), "Label 20{Enter}");
    await waitFor(() =>
      expect(updateLabels).toHaveBeenCalledWith(expect.objectContaining({ body: { remove: ["Label 20"] } })),
    );
  });

  it("shows the full set without edit controls to readers", () => {
    feature.canEditWorkspace = false;
    renderLabels(<TaskLabels {...workspace} orderId="order-1" canUpdate={false} labels={labels} />);
    expect(screen.getByText("Security review")).toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("lets a workspace editor delete labels without changing task assignments", async () => {
    const user = renderLabels(<TaskLabels {...workspace} orderId="order-1" labels={labels} />);
    expect(screen.queryByRole("button", { name: "Remove Security review" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit labels" }));
    const option = await screen.findByRole("option", { name: /Security review/ });
    expect(option).toHaveAttribute("aria-disabled", "true");
    const search = screen.getByRole("combobox");
    await user.type(search, "New label{Enter}");
    expect(screen.queryByRole("option", { name: /Create/ })).not.toBeInTheDocument();
    await user.clear(search);
    await user.click(await screen.findByRole("button", { name: /Delete.*Security review/ }));
    await user.click(await screen.findByRole("button", { name: "Delete label" }));
    await waitFor(() =>
      expect(deleteLabel).toHaveBeenCalledWith(
        expect.objectContaining({ path: { factoryId: "factory-1", labelId: "a" } }),
      ),
    );
    expect(updateLabels).not.toHaveBeenCalled();
  });

  it("lets a task editor assign a saved label without workspace deletion rights", async () => {
    feature.canEditWorkspace = false;
    const user = renderLabels(<TaskLabels {...workspace} orderId="order-1" canUpdate />);
    await user.click(screen.getByRole("button", { name: "Add label" }));
    const option = await screen.findByRole("option", { name: "Security review" });
    await user.hover(option);
    expect(screen.queryByRole("button", { name: /Delete/ })).not.toBeInTheDocument();
    await user.click(option);
    await waitFor(() =>
      expect(updateLabels).toHaveBeenCalledWith(expect.objectContaining({ body: { add: ["Security review"] } })),
    );
  });

  it("opens deletion from the keyboard without changing the task and keeps the task open on Escape", async () => {
    const dismiss = vi.fn();
    const user = renderLabels(<TaskPopup onDismiss={dismiss} />);
    const trigger = screen.getByRole("button", { name: "Add label" });
    await user.click(trigger);
    const trash = await screen.findByRole("button", { name: /Delete.*Security review/ });
    await user.tab();
    expect(trash).toHaveFocus();
    await user.keyboard("{Enter}");
    const dialog = await screen.findByRole("alertdialog", { name: /Security review/ });
    expect(dialog).toHaveAccessibleDescription(/all tasks in this workspace/);
    expect(screen.getByRole("button", { name: "Keep label" })).toHaveFocus();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    await waitFor(() => expect(screen.getByRole("combobox", { name: "Labels" })).toHaveFocus());
    expect(dismiss).not.toHaveBeenCalled();
    expect(updateLabels).not.toHaveBeenCalled();
    expect(deleteLabel).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Remove Security review" })).toBeEnabled();
  });

  it("allows cancellation after tapping trash for an unassigned label", async () => {
    const user = renderLabels(<TaskLabels {...workspace} orderId="order-1" canUpdate />);
    await user.click(screen.getByRole("button", { name: "Add label" }));
    const trash = await screen.findByRole("button", { name: /Delete.*Security review/ });
    await user.pointer({ keys: "[TouchA]", target: trash });
    await user.click(await screen.findByRole("button", { name: "Keep label" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());
    expect(deleteLabel).not.toHaveBeenCalled();
    expect(updateLabels).not.toHaveBeenCalled();
  });

  it("deletes the selected workspace label by ID only after confirmation and allows retry on failure", async () => {
    deleteLabel.mockRejectedValueOnce(new Error("Connection lost"));
    const user = renderLabels(<TaskLabels {...workspace} orderId="order-1" canUpdate labels={labels} />);
    await user.click(screen.getByRole("button", { name: "Add label" }));
    const search = await screen.findByRole("combobox", { name: "Labels" });
    await user.type(search, "Security");
    await user.click(await screen.findByRole("button", { name: /Delete.*Security review/ }));
    expect(deleteLabel).not.toHaveBeenCalled();
    const confirm = await screen.findByRole("button", { name: "Delete label" });
    await user.click(confirm);
    expect(await screen.findByRole("alert")).toHaveTextContent("Connection lost");
    listLabels.mockResolvedValue({ data: { labels: [] } });
    await user.click(confirm);
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument());
    expect(search).toHaveValue("");
    expect(deleteLabel).toHaveBeenCalledTimes(2);
    expect(deleteLabel).toHaveBeenLastCalledWith(
      expect.objectContaining({ path: { factoryId: "factory-1", labelId: "a" } }),
    );
    expect(updateLabels).not.toHaveBeenCalled();
  });
});
