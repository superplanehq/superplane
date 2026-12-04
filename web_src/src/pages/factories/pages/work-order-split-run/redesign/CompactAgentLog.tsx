import { stageRunTime } from "../../../lib/stageRunPresentation";
import type { AgentStep, AutomationStage } from "./automationsViewModel";

const COMPACT_LOG_LINES = 4;

type CompactLogLine = { id: string; text: string; at?: string };

/**
 * The step that tells what happens: the running step, else the failed step,
 * else the last agent prompt, else the last step.
 */
function compactLogStep(steps: AgentStep[]): AgentStep | undefined {
  const latestFirst = [...steps].reverse();
  return (
    latestFirst.find((step) => step.status === "running") ??
    latestFirst.find((step) => step.status === "failed") ??
    latestFirst.find((step) => step.type === "prompt") ??
    latestFirst[0]
  );
}

function compactLogLines(step: AgentStep): CompactLogLine[] {
  return step.events
    .flatMap((event) => (event.kind === "note" && event.text.trim() ? [event] : []))
    .slice(-COMPACT_LOG_LINES);
}

const CLOCK_TIME = /^\d{1,2}:\d{2}(:\d{2})?$/;

/** Live notes carry no time. Recorded notes carry an ISO time or a clock time. */
function lineTime(at?: string): string {
  const value = at?.trim() ?? "";
  if (CLOCK_TIME.test(value)) return value;
  const time = stageRunTime(value, true);
  return time === "—" ? "" : time;
}

/** A short agent log: the current step and its latest agent notes. */
export function CompactAgentLog({ stage }: { stage: AutomationStage }) {
  const step = compactLogStep(stage.agentSteps);
  if (!step) return null;
  const lines = compactLogLines(step);
  return (
    <div className="min-w-0 space-y-1" data-testid={`redesign-compact-agent-log-${stage.id}`}>
      <p className="truncate text-[13px] font-medium text-foreground">{step.title}</p>
      {lines.length > 0 ? (
        <ol className="space-y-1">
          {lines.map((line) => {
            const time = lineTime(line.at);
            return (
              <li key={line.id} className="line-clamp-2 text-[12.5px] leading-5 text-muted-foreground">
                {time ? <span className="mr-1.5 tabular-nums">{time}</span> : null}
                {line.text}
              </li>
            );
          })}
        </ol>
      ) : null}
    </div>
  );
}
