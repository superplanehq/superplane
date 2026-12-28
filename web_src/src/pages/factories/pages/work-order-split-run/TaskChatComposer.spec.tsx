import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "bun:test";

import { TaskChatComposer } from "./TaskChatComposer";

const { uploadFilesMock } = vi.hoisted(() => ({ uploadFilesMock: vi.fn() }));

vi.mock("@/hooks/useWorkOrderFileUpload", () => ({
  useWorkOrderFileUpload: () => ({ uploadFiles: uploadFilesMock, isUploading: false }),
}));

const uploadedImage = {
  id: "file-1",
  filename: "screenshot.png",
  contentType: "image/png",
  previewUrl: "blob:screenshot",
  isImage: true,
};

function renderComposer() {
  const onSend = vi.fn();
  render(
    <TaskChatComposer
      organizationId="org-1"
      factoryId="factory-1"
      workOrderId="order-1"
      busy={false}
      onSend={onSend}
    />,
  );
  return { onSend, field: screen.getByRole("textbox", { name: "Tell the agent more about this task" }) };
}

describe("TaskChatComposer", () => {
  beforeEach(() => {
    uploadFilesMock.mockReset();
    uploadFilesMock.mockResolvedValue([uploadedImage]);
  });

  it("uploads a pasted screenshot and sends its file id", async () => {
    const { onSend, field } = renderComposer();
    const image = new File(["png"], "screenshot.png", { type: "image/png" });
    fireEvent.paste(field, { clipboardData: { files: [image], getData: () => "" } });
    await waitFor(() => expect(uploadFilesMock).toHaveBeenCalledWith([image]));

    await userEvent.type(field, "See the error{Enter}");

    expect(onSend).toHaveBeenCalledWith({ text: "See the error", fileIds: ["file-1"] }, expect.anything());
  });

  it("keeps Shift+Enter as a new line", async () => {
    const { onSend, field } = renderComposer();
    await userEvent.type(field, "First line{Shift>}{Enter}{/Shift}Second line");

    expect(onSend).not.toHaveBeenCalled();
    expect(field).toHaveValue("First line\nSecond line");
  });
});
