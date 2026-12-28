import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";
import { AnnotationComponent, type AnnotationComponentProps } from "./index";

// NodeResizeControl needs a ReactFlow provider we don't set up here; stub it out.
vi.mock("@xyflow/react", () => ({
  NodeResizeControl: ({ children }: { children?: React.ReactNode }) => <div>{children}</div>,
}));

describe("AnnotationComponent duplicate action", () => {
  it("renders a duplicate button in edit mode and calls onDuplicate on click", () => {
    const onDuplicate = vi.fn();

    render(<AnnotationComponent title="Note" canvasMode="edit" onDuplicate={onDuplicate} />);

    const button = screen.getByTestId("note-action-duplicate");
    expect(button).toHaveAttribute("aria-label", "Duplicate note");

    fireEvent.click(button);
    expect(onDuplicate).toHaveBeenCalledTimes(1);
  });

  it("does not render the duplicate button in live mode", () => {
    render(<AnnotationComponent title="Note" canvasMode="live" onDuplicate={vi.fn()} />);

    expect(screen.queryByTestId("note-action-duplicate")).not.toBeInTheDocument();
  });

  it("does not render the duplicate button when onDuplicate is not provided", () => {
    render(<AnnotationComponent title="Note" canvasMode="edit" />);

    expect(screen.queryByTestId("note-action-duplicate")).not.toBeInTheDocument();
  });

  it("hides the duplicate button when actions are hidden", () => {
    render(<AnnotationComponent title="Note" canvasMode="edit" hideActionsButton onDuplicate={vi.fn()} />);

    expect(screen.queryByTestId("note-action-duplicate")).not.toBeInTheDocument();
  });
});

const editableNote = {
  title: "Canvas",
  canvasMode: "edit",
  annotationText: "Original text",
} satisfies AnnotationComponentProps;

function openNoteEditor() {
  fireEvent.doubleClick(screen.getByText(editableNote.annotationText));
  return screen.getByRole("textbox", { name: "Canvas note" });
}

describe("AnnotationComponent text saving", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("sends only the latest input one second after typing, even if props change", () => {
    const initialUpdate = vi.fn();
    const latestUpdate = vi.fn();
    const { rerender } = render(<AnnotationComponent {...editableNote} onAnnotationUpdate={initialUpdate} />);
    const editor = openNoteEditor();

    fireEvent.input(editor, { target: { value: "First edit" } });
    vi.advanceTimersByTime(500);
    fireEvent.input(editor, { target: { value: "Latest edit" } });
    rerender(<AnnotationComponent {...editableNote} onAnnotationUpdate={latestUpdate} width={400} />);
    vi.advanceTimersByTime(999);
    expect(initialUpdate).not.toHaveBeenCalled();
    expect(latestUpdate).not.toHaveBeenCalled();

    vi.advanceTimersByTime(1);
    expect(initialUpdate).not.toHaveBeenCalled();
    expect(latestUpdate.mock.calls).toEqual([[{ text: "Latest edit" }]]);
  });

  it("sends the current text before notifying the canvas of blur, with no later duplicate", () => {
    const onAnnotationUpdate = vi.fn();
    const onAnnotationBlur = vi.fn(() => {
      expect(onAnnotationUpdate.mock.calls).toEqual([[{ text: "Final edit" }]]);
    });
    render(
      <AnnotationComponent
        {...editableNote}
        onAnnotationUpdate={onAnnotationUpdate}
        onAnnotationBlur={onAnnotationBlur}
      />,
    );
    const editor = openNoteEditor();

    fireEvent.input(editor, { target: { value: "Final edit" } });
    expect(onAnnotationUpdate).not.toHaveBeenCalled();
    fireEvent.pointerDown(document.body);
    fireEvent.blur(editor);
    expect(onAnnotationBlur).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(1000);
    expect(onAnnotationUpdate).toHaveBeenCalledTimes(1);
  });

  it("does not send an update when the text returns to its original value", () => {
    const onAnnotationUpdate = vi.fn();
    render(<AnnotationComponent {...editableNote} onAnnotationUpdate={onAnnotationUpdate} />);
    const editor = openNoteEditor();

    fireEvent.input(editor, { target: { value: "First edit" } });
    fireEvent.input(editor, { target: { value: editableNote.annotationText } });
    vi.advanceTimersByTime(1000);
    expect(onAnnotationUpdate).not.toHaveBeenCalled();
  });

  it("cancels a pending update when the note unmounts", () => {
    const onAnnotationUpdate = vi.fn();
    const { unmount } = render(<AnnotationComponent {...editableNote} onAnnotationUpdate={onAnnotationUpdate} />);
    const editor = openNoteEditor();

    fireEvent.input(editor, { target: { value: "Unsaved edit" } });
    unmount();
    vi.advanceTimersByTime(1000);
    expect(onAnnotationUpdate).not.toHaveBeenCalled();
  });
});
