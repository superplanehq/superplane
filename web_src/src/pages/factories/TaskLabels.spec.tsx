import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "bun:test";
import { TaskLabels } from "./TaskLabels";

const { listLabels, updateLabels, feature } = vi.hoisted(() => ({
  listLabels: vi.fn(),
  updateLabels: vi.fn(),
  feature: { enabled: true },
}));
vi.mock("@/hooks/useExperimentalFeature", () => ({
  useExperimentalFeature: (organizationId: string) => ({
    has: (id: string) => feature.enabled && organizationId === "org-1" && id === "factory_task_labels",
  }),
}));
vi.mock("@/api-client", () => ({
  factoriesListTaskLabels: listLabels,
  factoriesUpdateWorkOrderLabels: updateLabels,
}));

const workspace = { organizationId: "org-1", factoryId: "factory-1" };
const labels = [{ id: "a", name: "Security review" }];

function renderLabels(ui: React.ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
  return userEvent.setup();
}

describe("task labels", () => {
  beforeEach(() => {
    updateLabels.mockReset().mockResolvedValue({ data: { order: { id: "order-1", labelsRevision: "2" } } });
    listLabels.mockReset();
    feature.enabled = true;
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
    render(<TaskLabels {...workspace} orderId="order-1" canUpdate={false} labels={labels} />);
    expect(screen.getByText("Security review")).toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});
