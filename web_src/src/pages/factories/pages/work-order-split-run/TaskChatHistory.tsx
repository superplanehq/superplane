import type { FilesFile } from "@/api-client";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/ui/collapsible";
import { ChevronRight, Layers } from "lucide-react";
import type { ReactNode } from "react";
import type { CreateWithAgentView } from "../createWithAgentTypes";
import { WorkOrderIntentTranscript } from "./WorkOrderIntentTranscript";
import { Button } from "@/components/ui/button";
import { splitRunPhaseRunHref } from "./splitRunPopupModel";
import { stageFromPhase } from "./redesign/automationsViewModel";
import { ArtifactsPage } from "./redesign/consoleArtifactRows";
import { ConsoleCheckRows } from "./redesign/consoleCheckRows";
import { StaticStatusGlyph } from "./redesign/redesignShared";
import { formatClock } from "./redesign/redesignFormat";
import { splitRunStatusLabel } from "./splitRunMocks";
import type { ChatHistoryEntry, ChatRun } from "./taskChatHistoryModel";

type HistoryContext = {
  organizationId: string;
  files?: FilesFile[];
  activities?: CreateWithAgentView["activities"];
  question?: ReactNode;
  factoryKey?: string;
  orderNumber?: string;
  onReply?: () => void;
};

export function TaskChatHistory({ entries, ...context }: HistoryContext & { entries: ChatHistoryEntry[] }) {
  return (
    <div className="space-y-3 py-3" aria-label="Conversation history">
      {entries.map((entry) => {
        if (entry.kind === "message")
          return (
            <div key={entry.id}>
              {entry.source ? (
                <div className="text-xs font-medium text-muted-foreground">
                  {entry.message.kind === "text" && entry.message.role === "user" ? `To ${entry.source}` : entry.source}
                </div>
              ) : null}
              <WorkOrderIntentTranscript
                messages={[entry.message]}
                organizationId={context.organizationId}
                files={context.files}
                activities={
                  entry.source
                    ? undefined
                    : context.activities?.filter(
                        (activity) => entry.message.kind === "text" && activity.id === entry.message.activityId,
                      )
                }
              />
              {entry.needsAnswer ? context.question : null}
              {entry.source && entry.message.kind === "text" && entry.message.role === "agent" && context.onReply ? (
                <Button variant="ghost" size="sm" onClick={context.onReply}>
                  Request an update
                </Button>
              ) : null}
            </div>
          );
        if (entry.runs.length === 1) return <TaskChatRun key={entry.id} run={entry.runs[0]} {...context} />;
        return (
          <Collapsible key={entry.id} className="rounded-lg border border-border">
            <CollapsibleTrigger className="group flex w-full items-center gap-2 rounded-lg px-3 py-2.5 text-left text-[13px] hover:bg-muted/50">
              <ChevronRight className="size-3.5 text-muted-foreground group-data-[state=open]:rotate-90" aria-hidden />
              <Layers className="size-4 text-muted-foreground" aria-hidden />
              <span>{entry.runs.length} finished runs</span>
              <span className="ml-auto truncate text-[12px] text-muted-foreground">
                {[...new Set(entry.runs.map((run) => run.phase.componentName))].join(" · ")}
              </span>
            </CollapsibleTrigger>
            <CollapsibleContent className="divide-y border-t">
              {entry.runs.map((run) => (
                <TaskChatRun key={run.phase.id} run={run} grouped {...context} />
              ))}
            </CollapsibleContent>
          </Collapsible>
        );
      })}
    </div>
  );
}

function TaskChatRun({
  run,
  organizationId,
  factoryKey,
  orderNumber,
  grouped,
}: HistoryContext & { run: ChatRun; grouped?: boolean }) {
  const stage = stageFromPhase(run.phase);
  const href = splitRunPhaseRunHref({ organizationId, factoryKey, orderNumber, phase: run.phase });
  const count = stage.checks.length + stage.outputs.artifacts.length + stage.outputs.pullRequests.length;
  return (
    <div className={grouped ? "min-w-0" : "min-w-0 rounded-lg border border-border"}>
      <Collapsible>
        <CollapsibleTrigger className="group flex w-full items-center gap-2 rounded-lg px-3 py-2.5 text-left text-[13px] hover:bg-muted/50">
          <ChevronRight
            className="size-3.5 shrink-0 text-muted-foreground group-data-[state=open]:rotate-90"
            aria-hidden
          />
          <StaticStatusGlyph status={run.needsAnswer ? "waiting" : stage.status} />
          <span className="min-w-0 flex-1 truncate font-medium">{stage.componentName}</span>
          {stage.startedAt ? (
            <time
              dateTime={stage.startedAt}
              title={new Date(stage.startedAt).toLocaleString()}
              className="text-[12px] tabular-nums text-muted-foreground"
            >
              {formatClock(stage.startedAt)}
            </time>
          ) : null}
          {count > 0 ? (
            <span className="text-[12px] text-muted-foreground">
              {count} {count === 1 ? "output" : "outputs"}
            </span>
          ) : null}
          <span className="text-[12px] text-muted-foreground">
            {run.needsAnswer ? "Needs your answer" : splitRunStatusLabel(stage.status)}
          </span>
        </CollapsibleTrigger>
        <CollapsibleContent className="space-y-4 border-t px-4 py-3">
          {count === 0 ? <p className="text-sm text-muted-foreground">No outputs yet.</p> : null}
          <ConsoleCheckRows checks={stage.checks} title="Checks" defaultOpen />
          <ArtifactsPage stage={stage} />
          {href ? (
            <Button asChild variant="link" size="sm">
              <a href={href} target="_blank" rel="noreferrer">
                View run
              </a>
            </Button>
          ) : null}
        </CollapsibleContent>
      </Collapsible>
    </div>
  );
}
