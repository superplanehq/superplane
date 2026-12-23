import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "bun:test";
import { CardTaskLabels } from "./CardTaskLabels";

function mockLayout(width: number) {
  const observers = new Set<() => void>();
  vi.stubGlobal(
    "ResizeObserver",
    class {
      private update: () => void;
      constructor(update: () => void) {
        this.update = update;
      }
      observe(target: Element) {
        if (target.getAttribute("aria-label") === "Task labels") observers.add(this.update);
      }
      unobserve() {}
      disconnect() {
        observers.delete(this.update);
      }
    },
  );
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    if (this.getAttribute("aria-label") === "Task labels") return new DOMRect(0, 0, width, 20);
    return new DOMRect(0, 0, (this.textContent?.length ?? 0) * 10, 20);
  });
  return {
    resize(next: number) {
      width = next;
      act(() => observers.forEach((update) => update()));
    },
  };
}

describe("CardTaskLabels", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("reserves space for the overflow control and reveals just the hidden labels on hover", async () => {
    const user = userEvent.setup();
    const layout = mockLayout(125);
    render(<CardTaskLabels labels={[{ name: "Ops" }, { name: "Design" }, { name: "Security" }]} />);
    const more = screen.getByRole("button", { name: "+2 more" });
    await user.hover(more);
    const popup = await screen.findByRole("dialog", { name: "More labels" });
    expect(within(popup).getByText("Design")).toBeInTheDocument();
    expect(within(popup).getByText("Security")).toBeInTheDocument();
    expect(within(popup).queryByText("Ops")).toBeNull();
    layout.resize(210);
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByRole("dialog")).toBeNull();
    layout.resize(165);
    expect(screen.getByRole("button", { name: "+1 more" })).toBeInTheDocument();
  });

  it("keeps a two-digit count accurate and supports keyboard access", async () => {
    const user = userEvent.setup();
    const layout = mockLayout(105);
    render(
      <CardTaskLabels labels={[{ name: "Ops" }, ...Array.from({ length: 10 }, (_, i) => ({ name: "Group " + i }))]} />,
    );
    const more = screen.getByRole("button", { name: "+11 more" });
    more.focus();
    await user.keyboard("{Enter}");
    expect(await screen.findByRole("dialog", { name: "More labels" })).toHaveTextContent("Group 9");
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();
    layout.resize(118);
    expect(screen.getByRole("button", { name: "+10 more" })).toBeInTheDocument();
  });

  it("reveals the full name of a single label that does not fit", async () => {
    const user = userEvent.setup();
    const layout = mockLayout(120);
    const name = "Security review for production releases";
    render(<CardTaskLabels labels={[{ name }]} />);

    await user.tab();
    expect(screen.getByRole("button", { name: "+1 more" })).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(await screen.findByRole("dialog", { name: "More labels" })).toHaveTextContent(name);

    layout.resize(450);
    expect(screen.queryByRole("button", { name: "+1 more" })).not.toBeInTheDocument();
    expect(screen.getByText(name)).toBeVisible();
  });
});
