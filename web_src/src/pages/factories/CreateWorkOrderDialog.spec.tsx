import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "bun:test";
import { useState } from "react";

import {
  EMPTY_FACTORY,
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_KEY,
  REFUND_FACTORY,
  factoryWithPlanning,
} from "./__fixtures__/factoryPageResponses";
import { CreateWorkOrderDialog } from "./CreateWorkOrderDialog";
import { CREATE_WORK_ORDER_REQUEST_COPY } from "./createWorkOrderRequestCopy";
import { FactoriesLayoutContext } from "./layout/factoriesLayoutContext";

const { createMutate, dispatchMutate, meUser, showErrorToast } = vi.hoisted(() => ({
  createMutate: vi.fn(),
  dispatchMutate: vi.fn(),
  meUser: { current: null as { id: string; name: string } | null },
  showErrorToast: vi.fn(),
}));

vi.mock("@/hooks/useTaskLabelsEnabled", () => ({ useTaskLabelsEnabled: () => true }));

vi.mock("@/hooks/useFactoryData", () => ({
  useCreateWorkOrder: () => ({ mutateAsync: createMutate, isPending: false }),
  useDispatchWorkOrder: () => ({ mutateAsync: dispatchMutate, isPending: false }),
}));

vi.mock("./useWorkOrderRefinementModels", () => ({
  useWorkOrderRefinementModels: () => ({
    defaultModel: "sonnet",
    options: [
      { value: "sonnet", label: "Claude Sonnet" },
      { value: "opus", label: "Claude Opus" },
    ],
  }),
}));

vi.mock("@/hooks/useMe", () => ({
  useMe: () => ({ data: meUser.current }),
}));

vi.mock("@/lib/toast", () => ({
  showErrorToast,
}));

vi.mock("./WorkOrderDescriptionEditor", () => ({
  WorkOrderDescriptionEditor: ({
    organizationId,
    factoryId,
    value,
    onChange,
    onFocus,
  }: {
    organizationId?: string;
    factoryId?: string;
    value?: string;
    onChange?: (next: string) => void;
    onFocus?: () => void;
  }) => (
    <textarea
      data-testid="work-order-description-input"
      data-organization-id={organizationId}
      data-factory-id={factoryId}
      value={value}
      onChange={(event) => onChange?.(event.target.value)}
      onFocus={() => onFocus?.()}
    />
  ),
}));

type ResultEvent = {
  resultIndex: number;
  results: Array<{ isFinal: boolean; 0: { transcript: string } }>;
};

class FakeSpeechRecognition {
  static instances: FakeSpeechRecognition[] = [];

  continuous = false;
  interimResults = false;
  lang = "";
  onresult: ((event: ResultEvent) => void) | null = null;
  onerror: ((event: { error: string }) => void) | null = null;
  onend: (() => void) | null = null;
  start = vi.fn();
  stop = vi.fn();
  abort = vi.fn();

  constructor() {
    FakeSpeechRecognition.instances.push(this);
  }
}

function latestRecognition(): FakeSpeechRecognition {
  const recognition = FakeSpeechRecognition.instances.at(-1);
  if (!recognition) {
    throw new Error("Speech recognition was not created");
  }
  return recognition;
}

function emitTranscript(transcript: string, isFinal: boolean) {
  latestRecognition().onresult?.({
    resultIndex: 0,
    results: [Object.assign([{ transcript }], { isFinal, 0: { transcript } })],
  });
}

function emitFinalPhrases(transcripts: string[]) {
  latestRecognition().onresult?.({
    resultIndex: 0,
    results: transcripts.map((transcript) => Object.assign([{ transcript }], { isFinal: true, 0: { transcript } })),
  });
}

const factoryWithoutPlanning = factoryWithPlanning(REFUND_FACTORY, { enabled: false, clarity: true, confidence: true });
const planningModes = [
  { mode: "Planning off", factory: factoryWithoutPlanning, planning: false },
  { mode: "Planning on", factory: REFUND_FACTORY, planning: true },
];

function renderDialog(factory = factoryWithoutPlanning) {
  return render(
    <FactoriesLayoutContext.Provider
      value={{
        organizationId: "org-1",
        factoryId: PRIMARY_FACTORY_ID,
        factoryKey: PRIMARY_FACTORY_KEY,
        factory,
        factories: [factory],
        openCreateWorkOrder: vi.fn(),
      }}
    >
      <ControlledDialog />
    </FactoriesLayoutContext.Provider>,
  );
}

function ControlledDialog() {
  const [open, setOpen] = useState(true);
  return (
    <>
      <button onClick={() => setOpen(true)}>Open New task</button>
      <CreateWorkOrderDialog open={open} onClose={() => setOpen(false)} onCreated={vi.fn()} />
    </>
  );
}

describe("CreateWorkOrderDialog", () => {
  it.each([true, false])("omits the label picker during creation with Planning=%s", async (enabled) => {
    await act(async () => {
      renderDialog(factoryWithPlanning(REFUND_FACTORY, { enabled, clarity: true, confidence: true }));
    });
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add label" })).not.toBeInTheDocument();
  });

  it("sends the selected refinement model from the Planning-on composer", async () => {
    createMutate.mockResolvedValue({ id: "order-1", number: "101" });
    renderDialog(factoryWithPlanning(REFUND_FACTORY, { enabled: true, clarity: true, confidence: true }));
    const user = userEvent.setup();
    await user.type(screen.getByTestId("work-order-description-input"), "Refine the checkout flow.");
    await user.click(screen.getByRole("button", { name: "Model: Claude Sonnet" }));
    await user.click(screen.getByRole("menuitemradio", { name: "Claude Opus" }));
    await user.click(screen.getByTestId("create-work-order-request-create"));
    expect(createMutate).toHaveBeenCalledWith(
      expect.objectContaining({ model: "opus", description: "Refine the checkout flow." }),
    );
  });

  it("hides the refinement model when Planning is off", () => {
    renderDialog();
    expect(screen.queryByRole("button", { name: /^Model:/ })).not.toBeInTheDocument();
  });
  beforeEach(() => {
    createMutate.mockReset();
    dispatchMutate.mockReset();
    showErrorToast.mockReset();
    meUser.current = null;
    FakeSpeechRecognition.instances = [];
  });

  afterEach(async () => {
    // The dialog mounts a Radix focus scope that schedules a `setTimeout(0)` on
    // unmount to dispatch its "auto focus on unmount" event. Unmount here and
    // flush that timer while jsdom is still alive; otherwise it fires during
    // environment teardown and throws an unhandled "dispatchEvent" TypeError
    // that fails the whole test shard even though every test passed.
    cleanup();
    vi.unstubAllGlobals();
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
  });

  it("names the dialog New task instead of the fallback Dialog title", () => {
    renderDialog();

    expect(screen.getByRole("dialog", { name: "New task" })).toBeInTheDocument();
    expect(screen.queryByText("Dialog")).not.toBeInTheDocument();
  });

  it("passes the workspace to the description editor when Planning is off", () => {
    renderDialog();

    const input = screen.getByTestId("work-order-description-input");
    expect(screen.getByTestId("create-work-order-dialog")).toBeInTheDocument();
    expect(input).toHaveAttribute("data-organization-id", "org-1");
    expect(input).toHaveAttribute("data-factory-id", PRIMARY_FACTORY_ID);
  });

  it.each(planningModes)("protects a description-only draft with $mode", async ({ factory, planning }) => {
    const user = userEvent.setup();
    renderDialog(factory);
    const description = screen.getByTestId("work-order-description-input");
    await user.type(description, "Refunds fail.");

    await user.keyboard("{Escape}");
    const confirmation = screen.getByRole("alertdialog", { name: "Discard draft?" });
    const keepEditing = within(confirmation).getByRole("button", { name: "Keep editing" });
    expect(keepEditing).toHaveFocus();
    if (planning) {
      await user.keyboard("{Meta>}{Enter}{/Meta}{Control>}{Enter}{/Control}");
      expect(confirmation).toBeInTheDocument();
      await user.keyboard("{Escape}");
    } else {
      await user.click(keepEditing);
    }
    expect(confirmation).not.toBeInTheDocument();
    await waitFor(() => expect(description).toHaveFocus());
    await user.keyboard(" Retry.");
    expect(description).toHaveValue("Refunds fail. Retry.");

    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "Discard draft" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(createMutate).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Open New task" }));
    expect(screen.getByTestId("work-order-description-input")).toHaveValue("");
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it.each(planningModes)("asks before discarding a title-only draft with $mode", async ({ factory }) => {
    const user = userEvent.setup();
    renderDialog(factory);
    await user.type(screen.getByRole("textbox", { name: "Title" }), "Fix refunds");

    await user.keyboard("{Escape}");

    expect(screen.getByRole("alertdialog", { name: "Discard draft?" })).toBeInTheDocument();
  });

  it.each(planningModes)("stops dictation at the discard prompt with $mode", async ({ factory }) => {
    vi.stubGlobal("SpeechRecognition", FakeSpeechRecognition);
    const user = userEvent.setup();
    renderDialog(factory);
    const description = screen.getByTestId("work-order-description-input");
    await user.click(description);
    await user.click(screen.getByRole("button", { name: CREATE_WORK_ORDER_REQUEST_COPY.dictate }));
    await act(async () => emitTranscript("Fix refunds", false));

    await user.keyboard("{Escape}");
    const confirmation = screen.getByRole("alertdialog");
    expect(latestRecognition().abort).toHaveBeenCalledTimes(1);
    await act(async () => emitTranscript("Speech during the prompt", true));
    await user.click(within(confirmation).getByRole("button", { name: "Keep editing" }));

    expect(description).toHaveValue("Fix refunds");
  });

  it("closes on Escape without a prompt when only the model changed", async () => {
    const user = userEvent.setup();
    renderDialog(REFUND_FACTORY);
    await user.click(screen.getByRole("button", { name: "Model: Claude Sonnet" }));
    await user.click(screen.getByRole("menuitemradio", { name: "Claude Opus" }));

    await user.keyboard("{Escape}");

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
  });

  it("keeps only expand and close controls in the header", () => {
    renderDialog();

    const header = screen.getByTestId("work-order-create-header");
    expect(within(header).getByTestId("work-order-create-fullscreen-button")).toBeInTheDocument();
    expect(within(header).queryByTestId("work-order-create-button")).not.toBeInTheDocument();
  });

  it("renders a single Create button in the footer, with no line picker", () => {
    renderDialog();

    expect(screen.getByTestId("work-order-create-button")).toHaveTextContent("Create");
    expect(screen.queryByTestId("work-order-create-start")).not.toBeInTheDocument();
    expect(screen.queryByTestId("work-order-line-button")).not.toBeInTheDocument();
    expect(screen.queryByTestId("work-order-line-picker-panel")).not.toBeInTheDocument();
  });

  it("does not show an owner picker", () => {
    meUser.current = { id: "user-me", name: "Me" };
    renderDialog();

    expect(screen.queryByTestId("work-order-assignees-button")).not.toBeInTheDocument();
    expect(screen.queryByTestId("mock-owner-pill")).not.toBeInTheDocument();
  });

  it("creates the task without sending it to a line", async () => {
    const user = userEvent.setup();
    createMutate.mockResolvedValue({ id: "order-1", number: "101" });
    renderDialog();

    await user.type(screen.getByTestId("work-order-title-input"), "Ship the refunds line");
    await user.click(screen.getByTestId("work-order-create-button"));

    expect(createMutate).toHaveBeenCalled();
    expect(dispatchMutate).not.toHaveBeenCalled();
  });

  it("keeps Create enabled when the workspace has no lines", async () => {
    renderDialog(factoryWithPlanning(EMPTY_FACTORY, { enabled: false, clarity: true, confidence: true }));

    await userEvent.setup().type(screen.getByTestId("work-order-title-input"), "Draft only");

    expect(screen.getByTestId("work-order-create-button")).not.toBeDisabled();
  });

  it("opens the request composer when Planning is on", async () => {
    const user = userEvent.setup();
    createMutate.mockResolvedValue({ id: "order-1", number: "101" });
    renderDialog(REFUND_FACTORY);

    expect(screen.getByTestId("create-work-order-request-dialog")).toBeInTheDocument();
    expect(screen.queryByTestId("work-order-title-input")).not.toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: CREATE_WORK_ORDER_REQUEST_COPY.title })).toBeInTheDocument();
    expect(screen.getByTestId("work-order-description-input")).toHaveAttribute("data-organization-id", "org-1");
    expect(screen.getByTestId("work-order-description-input")).toHaveAttribute("data-factory-id", PRIMARY_FACTORY_ID);

    await user.type(screen.getByTestId("work-order-description-input"), "Refunds fail on retry.");
    await user.click(screen.getByTestId("create-work-order-request-create"));

    expect(createMutate).toHaveBeenCalledWith({
      title: "Refunds fail on retry.",
      description: "Refunds fail on retry.",
    });
    expect(screen.queryByTestId("create-work-order-auto-start")).not.toBeInTheDocument();
    expect(dispatchMutate).not.toHaveBeenCalled();
  });

  it("hides the dictate button when speech recognition is missing", () => {
    renderDialog();

    expect(screen.queryByTestId("dictate-button")).not.toBeInTheDocument();
  });

  it("shows the dictate button and does not listen until click", async () => {
    vi.stubGlobal("SpeechRecognition", FakeSpeechRecognition);
    const user = userEvent.setup();
    renderDialog();

    expect(screen.getByTestId("dictate-button")).toHaveAccessibleName(CREATE_WORK_ORDER_REQUEST_COPY.dictate);
    expect(screen.getByTestId("dictate-mic-icon")).toBeInTheDocument();
    expect(screen.queryByTestId("dictate-stop-icon")).not.toBeInTheDocument();
    expect(screen.getByTestId("dictate-button")).not.toHaveClass(
      "text-destructive",
      "bg-destructive/15",
      "ring-destructive",
    );
    expect(FakeSpeechRecognition.instances).toHaveLength(0);

    await user.click(screen.getByTestId("dictate-button"));

    expect(latestRecognition().start).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId("dictate-button")).toHaveAccessibleName(CREATE_WORK_ORDER_REQUEST_COPY.stopDictation);
    expect(screen.getByTestId("dictate-button")).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByTestId("dictate-stop-icon")).toBeInTheDocument();
    expect(screen.queryByTestId("dictate-mic-icon")).not.toBeInTheDocument();
    expect(screen.getByTestId("dictate-button")).toHaveClass(
      "text-destructive",
      "bg-destructive/15",
      "ring-2",
      "ring-destructive",
      "animate-pulse",
      "hover:bg-destructive/15",
      "hover:text-destructive",
      "dark:hover:bg-destructive/15",
      "dark:hover:text-destructive",
      "motion-reduce:animate-none",
    );

    await user.click(screen.getByTestId("dictate-button"));

    expect(latestRecognition().abort).toHaveBeenCalled();
    expect(screen.getByTestId("dictate-button")).toHaveAccessibleName(CREATE_WORK_ORDER_REQUEST_COPY.dictate);
    expect(screen.getByTestId("dictate-mic-icon")).toBeInTheDocument();
    expect(screen.queryByTestId("dictate-stop-icon")).not.toBeInTheDocument();
    expect(screen.getByTestId("dictate-button")).not.toHaveClass(
      "text-destructive",
      "bg-destructive/15",
      "ring-destructive",
    );
  });

  it("writes the live phrase into the description and keeps the toolbar still", async () => {
    vi.stubGlobal("SpeechRecognition", FakeSpeechRecognition);
    const user = userEvent.setup();
    renderDialog();

    await user.click(screen.getByTestId("dictate-button"));
    act(() => {
      emitTranscript("Fix refunds", false);
    });

    expect(screen.queryByTestId("dictate-interim")).not.toBeInTheDocument();
    expect(screen.getByTestId("work-order-title-input")).toHaveValue("Fix refunds");
    expect(screen.getByTestId("work-order-description-input")).toHaveValue("");
  });

  it("appends a final phrase to the title when the title was last focused", async () => {
    vi.stubGlobal("SpeechRecognition", FakeSpeechRecognition);
    const user = userEvent.setup();
    renderDialog();

    await user.click(screen.getByTestId("work-order-title-input"));
    await user.click(screen.getByTestId("dictate-button"));
    act(() => {
      emitTranscript("Fix refunds", true);
    });

    expect(screen.getByTestId("work-order-title-input")).toHaveValue("Fix refunds");
    expect(screen.getByTestId("work-order-description-input")).toHaveValue("");
  });

  it("appends a final phrase to the description when the title is not focused", async () => {
    vi.stubGlobal("SpeechRecognition", FakeSpeechRecognition);
    const user = userEvent.setup();
    renderDialog();

    await user.click(screen.getByTestId("work-order-description-input"));
    await user.click(screen.getByTestId("dictate-button"));
    act(() => {
      emitTranscript("Retry fails", true);
    });

    expect(screen.getByTestId("work-order-description-input")).toHaveValue("Retry fails");
    expect(screen.getByTestId("work-order-title-input")).toHaveValue("");
  });

  it("inserts a space before a final phrase when the field already has text", async () => {
    vi.stubGlobal("SpeechRecognition", FakeSpeechRecognition);
    const user = userEvent.setup();
    renderDialog();

    await user.type(screen.getByTestId("work-order-title-input"), "Fix");
    await user.click(screen.getByTestId("dictate-button"));
    act(() => {
      emitTranscript("refunds", true);
    });

    expect(screen.getByTestId("work-order-title-input")).toHaveValue("Fix refunds");
  });

  it("keeps every final phrase from one recognition event", async () => {
    vi.stubGlobal("SpeechRecognition", FakeSpeechRecognition);
    const user = userEvent.setup();
    renderDialog();

    await user.click(screen.getByTestId("work-order-title-input"));
    await user.click(screen.getByTestId("dictate-button"));
    act(() => {
      emitFinalPhrases(["Fix refunds", "on retry"]);
    });

    expect(screen.getByTestId("work-order-title-input")).toHaveValue("Fix refunds on retry");
  });

  it("truncates a dictated title to 256 characters", async () => {
    vi.stubGlobal("SpeechRecognition", FakeSpeechRecognition);
    const user = userEvent.setup();
    renderDialog();

    await user.click(screen.getByTestId("work-order-title-input"));
    await user.click(screen.getByTestId("dictate-button"));
    act(() => {
      emitTranscript("A".repeat(300), true);
    });

    expect(screen.getByTestId("work-order-title-input")).toHaveValue("A".repeat(256));
  });

  it("stops dictation when the dialog closes", async () => {
    vi.stubGlobal("SpeechRecognition", FakeSpeechRecognition);
    const user = userEvent.setup();
    renderDialog();

    await user.click(screen.getByTestId("dictate-button"));
    const recognition = latestRecognition();
    await user.click(screen.getByTestId("work-order-create-close-button"));

    expect(recognition.abort).toHaveBeenCalled();
  });

  it("stops dictation before create", async () => {
    vi.stubGlobal("SpeechRecognition", FakeSpeechRecognition);
    const user = userEvent.setup();
    createMutate.mockResolvedValue({ id: "order-1", number: "101" });
    renderDialog();

    await user.type(screen.getByTestId("work-order-title-input"), "Ship the refunds line");
    await user.click(screen.getByTestId("dictate-button"));
    const recognition = latestRecognition();
    await user.click(screen.getByTestId("work-order-create-button"));

    expect(recognition.abort).toHaveBeenCalled();
    expect(createMutate).toHaveBeenCalled();
  });

  it("shows a permission error toast and returns to idle", async () => {
    vi.stubGlobal("SpeechRecognition", FakeSpeechRecognition);
    const user = userEvent.setup();
    renderDialog();

    await user.click(screen.getByTestId("dictate-button"));
    act(() => {
      latestRecognition().onerror?.({ error: "not-allowed" });
    });

    expect(showErrorToast).toHaveBeenCalledWith(CREATE_WORK_ORDER_REQUEST_COPY.microphoneDenied);
    expect(screen.getByTestId("dictate-button")).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByTestId("dictate-button")).toHaveAccessibleName(CREATE_WORK_ORDER_REQUEST_COPY.dictate);
  });
});
