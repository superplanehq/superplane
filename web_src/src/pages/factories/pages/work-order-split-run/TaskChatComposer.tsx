import { useState } from "react";

import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { useWorkOrderFileUpload, type UploadedWorkOrderFile } from "@/hooks/useWorkOrderFileUpload";

import { DictateButton } from "../../DictateButton";
import { useWorkOrderFieldDictation } from "../../useWorkOrderFieldDictation";

const dictateCopy = {
  dictate: "Dictate",
  stopDictation: "Stop dictation",
  microphoneDenied: "Allow the microphone to dictate.",
};

export function TaskChatComposer({
  organizationId,
  factoryId,
  workOrderId,
  busy,
  onSend,
}: {
  organizationId: string;
  factoryId: string;
  workOrderId: string;
  busy: boolean;
  onSend: (input: { text: string; fileIds: string[] }, options: { onSuccess: () => void }) => void;
}) {
  const [text, setText] = useState("");
  const [files, setFiles] = useState<UploadedWorkOrderFile[]>([]);
  const fileUpload = useWorkOrderFileUpload({ organizationId, factoryId, orderId: workOrderId });
  const dictation = useWorkOrderFieldDictation({
    title: "",
    description: text,
    maxTitleLength: 1,
    maxDescriptionLength: 16000,
    onTitleChange: () => undefined,
    onDescriptionChange: setText,
  });
  const canSend = !busy && !fileUpload.isUploading && (text.trim() !== "" || files.length > 0);
  const addFiles = async (list: FileList | null) => {
    if (!list || list.length === 0) return;
    const uploaded = await fileUpload.uploadFiles(Array.from(list));
    setFiles((current) => [...current, ...uploaded]);
  };

  return (
    <form
      className="flex flex-col gap-2 p-3"
      onSubmit={(event) => {
        event.preventDefault();
        if (!canSend) return;
        onSend(
          { text: text.trim(), fileIds: files.map((file) => file.id) },
          {
            onSuccess: () => {
              setText("");
              setFiles([]);
            },
          },
        );
      }}
    >
      <TaskChatFileList
        files={files}
        onRemove={(id) => setFiles((current) => current.filter((item) => item.id !== id))}
      />
      <div className="flex gap-2">
        <Textarea
          value={text}
          onChange={(event) => setText(event.target.value)}
          onFocus={dictation.rememberDescription}
          placeholder="Message the assistant"
          disabled={busy}
          rows={2}
          aria-label="Message the assistant"
        />
        <div className="flex flex-col gap-2">
          <DictateButton dictation={dictation} disabled={busy} copy={dictateCopy} />
          <Button type="button" size="sm" variant="outline" disabled={busy || fileUpload.isUploading} asChild>
            <label>
              {fileUpload.isUploading ? "Uploading" : "Attach"}
              <input
                type="file"
                className="sr-only"
                accept="image/*,video/*,audio/*"
                multiple
                onChange={(event) => {
                  void addFiles(event.target.files);
                  event.target.value = "";
                }}
              />
            </label>
          </Button>
          <Button type="submit" disabled={!canSend}>
            Send
          </Button>
        </div>
      </div>
    </form>
  );
}

function TaskChatFileList({ files, onRemove }: { files: UploadedWorkOrderFile[]; onRemove: (id: string) => void }) {
  if (files.length === 0) return null;
  return (
    <ul className="flex flex-wrap gap-2">
      {files.map((file) => (
        <li key={file.id}>
          <button type="button" className="rounded-full border px-2 py-1 text-xs" onClick={() => onRemove(file.id)}>
            {file.filename} · Remove
          </button>
        </li>
      ))}
    </ul>
  );
}
