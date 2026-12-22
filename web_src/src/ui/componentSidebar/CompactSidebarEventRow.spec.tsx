import type { ComponentProps } from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { describe, expect, it, vi } from "bun:test";
import { DEFAULT_EVENT_STATE_MAP } from "@/ui/componentBase/eventState";
import type { SidebarEvent } from "./types";
import { CompactSidebarEventRow } from "./CompactSidebarEventRow";

const event = {
  id: "execution-1",
  title: "Event received at 02/06/2026, 17:28:05",
  state: "success",
  isOpen: false,
  kind: "execution",
  executionId: "execution-1",
  triggerEventId: "root-1",
  receivedAt: new Date("2026-02-06T15:28:05Z"),
} satisfies SidebarEvent;

function renderRow(props: Partial<ComponentProps<typeof CompactSidebarEventRow>> = {}) {
  return render(
    <MemoryRouter initialEntries={["/org-1/apps/app-1"]}>
      <Routes>
        <Route
          path="/:organizationId/apps/:appId"
          element={<CompactSidebarEventRow event={event} onSelectRun={vi.fn()} {...props} />}
        />
      </Routes>
    </MemoryRouter>,
  );
}

describe("CompactSidebarEventRow", () => {
  it.each([
    ["queue", "queued", "Cancel"],
    ["execution", "running", "Cancel"],
    ["execution", "waiting", "Cancel"],
    ["trigger", "triggered", "Re-emit"],
  ] as const)("shows only %s's %s action: %s", (kind, state, action) => {
    renderRow({ event: { ...event, kind, state } });

    expect(screen.queryByRole("button", { name: "Open actions" })).not.toBeInTheDocument();
    fireEvent.mouseEnter(screen.getByTestId("compact-sidebar-event-row"));
    fireEvent.keyDown(screen.getByRole("button", { name: "Open actions" }), { key: "ArrowDown" });

    expect(screen.getByRole("menuitem")).toHaveAccessibleName(action);
  });

  it.each([
    ["queue", "running"],
    ["execution", "success"],
    [undefined, "running"],
  ] as const)("shows no actions for kind %s in state %s", (kind, state) => {
    renderRow({ event: { ...event, kind, state } });

    fireEvent.mouseEnter(screen.getByTestId("compact-sidebar-event-row"));

    expect(screen.queryByRole("button", { name: "Open actions" })).not.toBeInTheDocument();
  });

  it.each([
    ["Cancelling", "cancelling", "Cancelling"],
    ["", "success", "success"],
    [undefined, "", "neutral"],
  ] as const)("uses the same status label and tooltip (%s label, %s state)", (label, state, status) => {
    renderRow({
      event: { ...event, state },
      getExecutionState: () => ({ map: { [state]: { ...DEFAULT_EVENT_STATE_MAP.neutral, label } }, state }),
    });

    expect(screen.getByLabelText(status)).toHaveAttribute("title", status);
  });

  it("renders a router link when the run id is already known", async () => {
    const user = userEvent.setup();
    const onSelectRun = vi.fn();

    renderRow({ runId: "run-1", onSelectRun });

    const link = screen.getByTestId("compact-sidebar-event-row-select");
    expect(link).toHaveAttribute("href", "/org-1/apps/app-1?run=run-1");

    await user.click(link);

    expect(onSelectRun).toHaveBeenCalledWith("run-1");
  });

  it("leaves modified link clicks to the browser", () => {
    const onSelectRun = vi.fn();

    renderRow({ runId: "run-1", onSelectRun });

    const link = screen.getByRole("link");
    const click = new MouseEvent("click", { bubbles: true, cancelable: true, metaKey: true });
    fireEvent(link, click);

    expect(click.defaultPrevented).toBe(false);
    expect(onSelectRun).not.toHaveBeenCalled();
  });

  it("selects the run when the row label is clicked through the overlay", async () => {
    const user = userEvent.setup();
    const onSelectRun = vi.fn();

    renderRow({ runId: "run-1", onSelectRun });

    await user.click(screen.getByTestId("compact-sidebar-event-row-select"));

    expect(onSelectRun).toHaveBeenCalledTimes(1);
    expect(onSelectRun).toHaveBeenCalledWith("run-1");
  });

  it("selects the run when the timestamp is clicked", async () => {
    const user = userEvent.setup();
    const onSelectRun = vi.fn();

    renderRow({ runId: "run-1", onSelectRun });

    const timestamp = document.querySelector('time[datetime="2026-02-06T15:28:05.000Z"]') as HTMLElement;
    await user.click(timestamp);

    expect(onSelectRun).toHaveBeenCalledTimes(1);
    expect(onSelectRun).toHaveBeenCalledWith("run-1");
  });

  it("opens the run in a new tab when the timestamp is modified-clicked", () => {
    const onSelectRun = vi.fn();
    const open = vi.spyOn(window, "open").mockImplementation(() => null);

    renderRow({ runId: "run-1", onSelectRun });

    const timestamp = document.querySelector('time[datetime="2026-02-06T15:28:05.000Z"]') as HTMLElement;
    fireEvent.click(timestamp, { metaKey: true });

    expect(onSelectRun).not.toHaveBeenCalled();
    expect(open).toHaveBeenCalledWith("/org-1/apps/app-1?run=run-1", "_blank", "noopener,noreferrer");

    open.mockRestore();
  });

  it("selects the run with node context when the row belongs to a selected node", async () => {
    const user = userEvent.setup();
    const onSelectRun = vi.fn();

    renderRow({ runId: "run-1", selectionNodeId: "node-1", onSelectRun });

    await user.click(screen.getByTestId("compact-sidebar-event-row-select"));

    expect(onSelectRun).toHaveBeenCalledWith("run-1", { nodeId: "node-1" });
  });

  it("fetches the run id on click when the row is not pre-resolved", async () => {
    const user = userEvent.setup();
    const onSelectRun = vi.fn();
    const fetchRunId = vi.fn(async () => "run-from-api");

    renderRow({ runId: null, fetchRunId, onSelectRun });

    const selectControl = screen.getByTestId("compact-sidebar-event-row-select");
    expect(selectControl.tagName).toBe("BUTTON");

    await user.click(selectControl);

    await waitFor(() => {
      expect(fetchRunId).toHaveBeenCalledWith(event);
      expect(onSelectRun).toHaveBeenCalledWith("run-from-api");
    });
  });

  it("ignores repeat clicks until the pending run lookup settles", async () => {
    const onSelectRun = vi.fn();
    let resolveLookup!: (runId: string) => void;
    const pendingLookup = new Promise<string>((resolve) => {
      resolveLookup = resolve;
    });
    const fetchRunId = vi.fn(async () => "run-retry").mockImplementationOnce(() => pendingLookup);

    renderRow({ fetchRunId, onSelectRun });

    const button = screen.getByRole("button", { name: event.title });
    fireEvent.click(button);
    fireEvent.click(button);

    expect(fetchRunId).toHaveBeenCalledTimes(1);
    expect(onSelectRun).not.toHaveBeenCalled();

    resolveLookup("run-from-api");
    await pendingLookup;
    expect(onSelectRun.mock.calls).toEqual([["run-from-api"]]);

    fireEvent.click(button);

    expect(fetchRunId).toHaveBeenCalledTimes(2);
    await waitFor(() => expect(onSelectRun.mock.calls).toEqual([["run-from-api"], ["run-retry"]]));
  });
});
