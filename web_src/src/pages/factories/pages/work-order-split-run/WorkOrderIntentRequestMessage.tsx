import type { ReactNode } from "react";

import type { FilesFile } from "@/api-client";
import { cn } from "@/lib/utils";

import { WorkOrderDescription } from "../../WorkOrderDescription";
import { FALLBACK_COLLAPSED_MAX_HEIGHT_PX } from "../../workOrderDescriptionOverflow";
import { REQUEST_CARD_FADE_CLASSNAME } from "./chatBubbleStyle";
import { STAGE_USER_BUBBLE } from "./redesign/stageChatStyle";
import type { SplitRunSource } from "./splitRunSource";
import { TaskRunAcknowledgment } from "./taskRuns/TaskRunAcknowledgment";
import { WorkOrderSourceRun, WorkOrderSplitRunSource } from "./WorkOrderSplitRunSource";

export function RequestMessage({
  description,
  files,
  source,
  asChat = false,
}: {
  description: string;
  files?: FilesFile[];
  source?: SplitRunSource;
  asChat?: boolean;
}) {
  const body = description.trim() ? (
    <WorkOrderDescription
      description={description}
      files={files}
      previewHeight={FALLBACK_COLLAPSED_MAX_HEIGHT_PX}
      fadeClassName={asChat ? REQUEST_CARD_FADE_CLASSNAME : undefined}
    />
  ) : (
    <p className="text-[13px] text-muted-foreground">No request yet.</p>
  );

  if (!asChat) {
    return (
      <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
        <div className="max-w-[92%]">
          <div
            className="rounded-2xl border bg-card px-3.5 py-3"
            data-testid="split-run-description"
            aria-label="Request"
          >
            {body}
          </div>
        </div>
      </div>
    );
  }

  return <ChatRequestMessage body={body} source={source} />;
}

/** The task-runs layout puts the source and its acknowledgment above the request bubble. */
function ChatRequestMessage({ body, source }: { body: ReactNode; source?: SplitRunSource }) {
  const sourceLine = source ? (
    <div className="mb-2">
      <WorkOrderSplitRunSource source={source} compact />
    </div>
  ) : null;
  return (
    <div className="mb-2 flex w-full flex-col">
      {sourceLine}
      <TaskRunAcknowledgment />
      <div className="flex w-full justify-end" data-testid="split-run-description">
        <div className={cn(STAGE_USER_BUBBLE, "max-w-[85%]")}>
          {body}
          {source?.run ? <RequestSourceRun source={source} /> : null}
        </div>
      </div>
    </div>
  );
}

function RequestSourceRun({ source }: { source: SplitRunSource }) {
  return (
    <div className="mt-3 border-t pt-2.5">
      <WorkOrderSourceRun source={source} />
    </div>
  );
}
