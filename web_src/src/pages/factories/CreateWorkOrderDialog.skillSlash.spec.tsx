import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "bun:test";

import {
  PRIMARY_FACTORY_ID,
  PRIMARY_FACTORY_KEY,
  REFUND_FACTORY,
  factoryWithPlanning,
} from "./__fixtures__/factoryPageResponses";
import { CreateWorkOrderDialog } from "./CreateWorkOrderDialog";
import { FactoriesLayoutContext } from "./layout/factoriesLayoutContext";

const { filesCreateFactoryFile } = vi.hoisted(() => ({ filesCreateFactoryFile: vi.fn() }));

vi.mock("@/api-client", () => ({ filesCreateFactoryFile }));

vi.mock("@/hooks/useFactoryData", () => ({
  useCreateWorkOrder: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useDispatchWorkOrder: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("@/hooks/useMe", () => ({
  useMe: () => ({ data: null }),
}));

vi.mock("@/lib/toast", () => ({
  showErrorToast: vi.fn(),
}));

vi.mock("@/hooks/useSkillSlashCandidates", () => ({
  useSkillSlashCandidates: (
    _organizationId: string | undefined,
    _factoryId: string | undefined,
    filter: string,
    enabled: boolean,
  ) => {
    if (!enabled) {
      return [];
    }
    const all = [{ id: "1", command: "oypirate", title: "Oy Pirate!", description: "Talk like a pirate." }];
    const needle = filter.trim().toLowerCase();
    return needle ? all.filter((candidate) => candidate.command.includes(needle)) : all;
  },
}));

const emptyRect = {
  x: 0,
  y: 0,
  width: 0,
  height: 0,
  top: 0,
  right: 0,
  bottom: 0,
  left: 0,
  toJSON() {
    return this;
  },
};
const emptyRects = {
  item: () => null,
  length: 0,
  [Symbol.iterator]: function* () {},
};

beforeAll(() => {
  document.elementFromPoint = () => null;
  stubClientRects(Range.prototype);
  stubClientRects(Element.prototype);
  stubClientRects(Text.prototype);
});

function stubClientRects(target: object) {
  Object.defineProperty(target, "getBoundingClientRect", {
    configurable: true,
    value: () => emptyRect,
  });
  Object.defineProperty(target, "getClientRects", {
    configurable: true,
    value: () => emptyRects,
  });
}

afterEach(async () => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 5));
  });
});

function renderComposer(onClose = vi.fn()) {
  const factory = factoryWithPlanning(REFUND_FACTORY, { enabled: false, clarity: true, confidence: true });
  render(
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
      <CreateWorkOrderDialog open onClose={onClose} onCreated={vi.fn()} />
    </FactoriesLayoutContext.Provider>,
  );
}

describe("CreateWorkOrderDialog description editor", () => {
  beforeEach(() => {
    filesCreateFactoryFile.mockReset();
  });

  it("inserts a skill command when Planning is off", async () => {
    const user = userEvent.setup();
    renderComposer();

    const input = await screen.findByTestId("work-order-description-input");
    await user.click(input);
    await user.keyboard("/oy");

    expect(await screen.findByTestId("skill-slash-menu")).toBeInTheDocument();
    await user.click(screen.getByTestId("skill-slash-option-oypirate"));

    await waitFor(() => {
      expect(input).toHaveTextContent("/oypirate");
    });
  });

  it("keeps an empty composer open on Escape until the attachment upload finishes", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    filesCreateFactoryFile.mockResolvedValue({
      data: { file: { id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", uploadUrl: "https://files.example/bug.png" } },
    });
    let finishUpload = () => {};
    const pendingUpload = new Promise<Response>((resolve) => {
      finishUpload = () => resolve(new Response(null, { status: 204 }));
    });
    const upload = vi.fn().mockReturnValue(pendingUpload);
    vi.stubGlobal("fetch", upload);
    vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:preview");
    renderComposer(onClose);

    const input = await screen.findByTestId("work-order-description-input");
    await user.click(input);
    fireEvent.paste(input, {
      clipboardData: {
        files: [new File(["png"], "bug.png", { type: "image/png" })],
        getData: () => "",
      },
    });
    await waitFor(() => expect(upload).toHaveBeenCalled());

    await user.keyboard("{Escape}");
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();

    finishUpload();
    await screen.findByRole("img", { name: "bug.png" });
    await user.keyboard("{Escape}");
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();
  });
});
