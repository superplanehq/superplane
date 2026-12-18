import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "bun:test";
import { AutoCompleteInput } from "./AutoCompleteInput";
import { calculateDropdownPosition } from "./dropdownPosition";

describe("calculateDropdownPosition", () => {
  it("anchors the dropdown top to the cursor y coordinate", () => {
    const position = calculateDropdownPosition({
      cursor: { x: 120, y: 240 },
      viewportWidth: 1000,
      dropdownWidth: 350,
      valuePreviewWidth: 200,
      showValuePreview: false,
    });

    expect(position.top).toBe(244);
  });

  it("keeps the dropdown inside the viewport horizontally", () => {
    const position = calculateDropdownPosition({
      cursor: { x: 980, y: 80 },
      viewportWidth: 1000,
      dropdownWidth: 350,
      valuePreviewWidth: 200,
      showValuePreview: false,
    });

    expect(position.left).toBe(630);
  });
});

describe("AutoCompleteInput preview toggle", () => {
  it("shows preview for blank inputs when value preview is enabled", () => {
    render(
      <AutoCompleteInput
        exampleObj={{ __root: { data: { name: "DCO" } } }}
        value=""
        onChange={vi.fn()}
        placeholder="{{ root().data.foo }}"
        startWord="{{"
        prefix="{{ "
        suffix=" }}"
        showValuePreview
        quickTip="Tip: type `{{` to start an expression."
      />,
    );

    const previewButton = screen.getByRole("button", { name: "Preview" });
    expect(previewButton).toBeInTheDocument();

    fireEvent.click(previewButton);

    expect(screen.getByRole("button", { name: "Preview" })).toBeInTheDocument();
    expect(screen.queryByText(/error \(/i)).not.toBeInTheDocument();
  });

  it("uses a custom preview label when provided", () => {
    render(
      <AutoCompleteInput
        exampleObj={{ __root: { data: { name: "DCO" } } }}
        value=""
        onChange={vi.fn()}
        placeholder="{{ root().data.foo }}"
        startWord="{{"
        prefix="{{ "
        suffix=" }}"
        showValuePreview
        valuePreviewLabel="Preview title"
      />,
    );

    expect(screen.getByRole("button", { name: "Preview title" })).toBeInTheDocument();
  });
});

describe("AutoCompleteInput highlighted rendering", () => {
  const renderHighlightedInput = (value: string, expressionMode: "raw" | "wrapped" = "raw") => {
    const { container } = render(
      <AutoCompleteInput
        aria-label="Expression"
        exampleObj={{ name: "DCO", items: ["DCO", "review"] }}
        value={value}
        expressionMode={expressionMode}
        showValuePreview
      />,
    );
    // The backdrop is hidden from assistive technology because the textarea owns the accessible value.
    const backdrop = container.querySelector<HTMLElement>('[data-slot="control"] [aria-hidden="true"]');
    if (!backdrop) throw new Error("Highlighted backdrop not found");
    return backdrop;
  };

  it("keeps empty raw input blank in syntax and preview modes", () => {
    const backdrop = renderHighlightedInput("");

    expect(backdrop.textContent).toBe("\u200B");
    fireEvent.click(screen.getByRole("button", { name: "Preview" }));
    expect(backdrop.textContent).toBe("\u200B");
    expect(screen.queryByText(/error \(/i)).not.toBeInTheDocument();
  });

  it("preserves raw syntax text, whitespace, and token colors in both themes", () => {
    const value = '  $.name + "!" + 2\n';
    const backdrop = renderHighlightedInput(value);

    expect(backdrop.textContent).toBe(value);
    expect(within(backdrop).getByText("$")).toHaveClass("text-violet-600", "dark:text-violet-400");
    expect(within(backdrop).getByText('"!"')).toHaveClass("text-amber-600", "dark:text-amber-400");
  });

  it("shows the formatted raw preview result with success colors in both themes", () => {
    const backdrop = renderHighlightedInput("  $.items  ");

    fireEvent.click(screen.getByRole("button", { name: "Preview" }));

    expect(backdrop.textContent).toBe(" [DCO, review] ");
    const result = within(backdrop).getByText("[DCO, review]");
    expect(result).toHaveClass("text-emerald-700", "dark:text-emerald-300");
    expect(result.parentElement).toHaveClass("bg-emerald-100", "dark:bg-emerald-900/50");
  });

  it("shows raw preview error details with error colors in both themes", () => {
    const backdrop = renderHighlightedInput("1 +");

    fireEvent.click(screen.getByRole("button", { name: "Preview" }));

    expect(backdrop.textContent).toBe(" error (Unexpected token: EOF ()) ");
    const error = within(backdrop).getByText(/error \(/);
    expect(error).toHaveClass("text-red-600", "dark:text-red-400");
    expect(error.parentElement).toHaveClass("bg-red-100", "dark:bg-red-900/50");
  });

  it("preserves surrounding text and wrapped delimiters in syntax and preview modes", () => {
    const value = "Before {{ $.name }} between {{ 1 + 2 }} after";
    const backdrop = renderHighlightedInput(value, "wrapped");

    expect(backdrop.textContent).toBe(value);
    fireEvent.click(screen.getByRole("button", { name: "Preview" }));
    expect(backdrop.textContent).toBe("Before {{ DCO }} between {{ 3 }} after");
  });
});

describe("AutoCompleteInput suggestions", () => {
  const renderRunTitleInput = () =>
    render(
      <AutoCompleteInput
        aria-label="Run title"
        exampleObj={{ __root: { data: { name: "DCO", sha: "d6f3c8a2e8b7" } } }}
        value=""
        onChange={vi.fn()}
        placeholder="{{ root().data.foo }}"
        startWord="{{"
        prefix="{{ "
        suffix=" }}"
        showValuePreview
      />,
    );

  it("suggests root data fields inside wrapped expressions", async () => {
    renderRunTitleInput();
    const input = screen.getByRole("textbox", { name: "Run title" });
    const value = "{{ root().data.";

    fireEvent.focus(input);
    fireEvent.change(input, { target: { value, selectionStart: value.length } });

    expect(await screen.findByText("name")).toBeInTheDocument();
    expect(screen.getByText("sha")).toBeInTheDocument();
  });

  it("shows canonical root() syntax in function suggestions", async () => {
    renderRunTitleInput();
    const input = screen.getByRole("textbox", { name: "Run title" });
    const value = "{{ ro";

    fireEvent.focus(input);
    fireEvent.change(input, { target: { value, selectionStart: value.length } });

    expect(await screen.findAllByText("root()")).not.toHaveLength(0);
  });

  it("keeps keyboard highlight when rerendering the same suggestions", async () => {
    const value = "{{ root().data.";
    const renderInput = (exampleObj: Record<string, unknown>) => (
      <AutoCompleteInput
        aria-label="Run title"
        exampleObj={exampleObj}
        value={value}
        onChange={vi.fn()}
        placeholder="{{ root().data.foo }}"
        startWord="{{"
        prefix="{{ "
        suffix=" }}"
        showValuePreview
      />
    );

    const { rerender } = render(renderInput({ __root: { data: { name: "DCO", sha: "d6f3c8a2e8b7" } } }));
    const input = screen.getByRole("textbox", { name: "Run title" });

    fireEvent.focus(input);
    (input as HTMLTextAreaElement).setSelectionRange(value.length, value.length);
    fireEvent.select(input);
    expect(await screen.findByText("name")).toBeInTheDocument();

    fireEvent.keyDown(input, { key: "ArrowDown" });
    rerender(renderInput({ __root: { data: { name: "DCO", sha: "d6f3c8a2e8b7" } } }));

    await waitFor(() => {
      expect(document.querySelector('[data-suggestion-index="1"]')).toHaveClass("bg-slate-100");
    });
  });

  it("keeps suggestions open after accepting an expandable suggestion inside an expression", async () => {
    renderRunTitleInput();
    const input = screen.getByRole("textbox", { name: "Run title" });
    const value = "{{ ro";

    fireEvent.focus(input);
    fireEvent.change(input, { target: { value, selectionStart: value.length } });

    expect(await screen.findAllByText("root()")).not.toHaveLength(0);

    fireEvent.keyDown(input, { key: "Enter" });

    expect(screen.getByText("data")).toBeInTheDocument();
    await waitFor(() => {
      expect(input).toHaveValue("{{ root().");
    });
  });

  it("keeps follow-up suggestions visible after the keyboard cursor sync frame", async () => {
    renderRunTitleInput();
    const input = screen.getByRole("textbox", { name: "Run title" });
    const value = "{{ ro";

    fireEvent.focus(input);
    fireEvent.change(input, { target: { value, selectionStart: value.length } });

    expect(await screen.findAllByText("root()")).not.toHaveLength(0);

    fireEvent.keyDown(input, { key: "Enter" });

    await new Promise((resolve) => requestAnimationFrame(resolve));

    expect(screen.getByText("data")).toBeInTheDocument();
    expect(screen.getByTestId("autocomplete-value-preview")).toBeInTheDocument();
  });
});

describe("AutoCompleteInput fullHeight mode", () => {
  it("lets the textarea fill its parent instead of auto-resizing", () => {
    render(
      <div style={{ height: 400 }}>
        <AutoCompleteInput
          aria-label="Full height editor"
          exampleObj={{ __root: { data: { name: "DCO" } } }}
          value={"line 1\nline 2\nline 3"}
          onChange={vi.fn()}
          placeholder="Type here"
          startWord="{{"
          prefix="{{ "
          suffix=" }}"
          fullHeight
        />
      </div>,
    );

    const input = screen.getByRole("textbox", { name: "Full height editor" }) as HTMLTextAreaElement;
    // Auto-resize must not set an explicit height style — the parent controls layout.
    expect(input.style.height).toBe("");
    expect(input.className).toContain("h-full");
    expect(input.className).toContain("overflow-y-auto");
  });

  it("keeps auto-resize enabled when fullHeight is not requested", () => {
    render(
      <AutoCompleteInput
        aria-label="Auto sized editor"
        exampleObj={null}
        value={"one\ntwo"}
        onChange={vi.fn()}
        placeholder="Type here"
        startWord="{{"
        prefix="{{ "
        suffix=" }}"
        minHeight={80}
      />,
    );

    const input = screen.getByRole("textbox", { name: "Auto sized editor" }) as HTMLTextAreaElement;
    // Auto-resize should still set an inline height.
    expect(input.style.height).not.toBe("");
    expect(input.className).not.toContain("h-full");
  });
});
