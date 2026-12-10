import { useContext, useState } from "react";

import { agentToolDisplayText, isCommandTool } from "@/lib/agentToolLabels";
import { Alert, AlertDescription, AlertTitle } from "@/components/reui/alert";
import { cn } from "@/lib/utils";
import { MarkdownContent } from "@/pages/app/Markdown";
import { ChevronRight } from "lucide-react";
import { factorySettingsSectionPath } from "../../lib/factoryPagePaths";
import { useOptionalFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { subscriptionName } from "@/lib/subscriptionAssignment";
import { SubscriptionActionContext } from "../../subscriptions/subscriptionActionContext";
import { Button } from "@/components/ui/button";
import { Link } from "@/components/Link/link";

import type {
  AgentActivity,
  AgentActivityItem,
  AgentContentItem,
  AgentNoticeItem,
  AgentToolItem,
} from "./agentActivity";
import { CommandLine } from "./AgentCommandLine";
import { AnimatedThinkingState } from "./AnimatedThinkingState";
import {
  activitySummaryLabel,
  completedActivitySummaryLabel,
  flattenCommandToolGroups,
  groupToolRuns,
  type ToolActivityGroup,
} from "./agentActivitySummary";
import { isThinkingPlaceholder } from "./streamNotesFromLiveLog";

const COMMAND_CLASSNAME =
  "whitespace-pre-wrap break-words font-mono text-[12px] leading-5 text-foreground/90 [tab-size:2]";

export function AgentActivityView({
  activity,
  live = false,
  collapseCompleted = true,
  collapseReasoning = true,
  expandableCommands = false,
  tone = "chat",
}: {
  activity: AgentActivity;
  live?: boolean;
  /** Refinement chat folds a finished turn. The run console keeps the full transcript. */
  collapseCompleted?: boolean;
  /** Analysis folds a finished thought. The run console keeps the thought text open. */
  collapseReasoning?: boolean;
  /** Finished console command rows. The run console uses this for live and settled steps. */
  expandableCommands?: boolean;
  /** `log` matches finished console type color. `chat` is the refinement thread. */
  tone?: "chat" | "log";
}) {
  const entries = visibleActivityItems(activity.items, live, !collapseCompleted);
  if (entries.length === 0 && !activity.truncated) return null;

  const tools = activity.items.filter((item): item is AgentToolItem => item.type === "tool");
  if (!live && collapseCompleted && tools.length > 0) {
    return (
      <CompletedActivity
        activity={activity}
        entries={entries}
        tools={tools}
        tone={tone}
        collapseReasoning={collapseReasoning}
        expandableCommands={expandableCommands}
      />
    );
  }

  return (
    <div className="space-y-0 px-2" data-testid={`agent-activity-${activity.id}`}>
      <ActivityEntries
        entries={entries}
        live={live}
        truncated={activity.truncated}
        tone={tone}
        collapseReasoning={collapseReasoning}
        expandableCommands={expandableCommands}
      />
    </div>
  );
}

function CompletedActivity({
  activity,
  entries,
  tools,
  tone,
  collapseReasoning,
  expandableCommands,
}: {
  activity: AgentActivity;
  entries: AgentActivityItem[];
  tools: AgentToolItem[];
  tone: "chat" | "log";
  collapseReasoning: boolean;
  expandableCommands: boolean;
}) {
  const [open, setOpen] = useState(false);
  const label = completedActivitySummaryLabel(tools);
  const errors = entries.filter(
    (item): item is AgentNoticeItem => item.type === "notice" && isSubscriptionErrorNotice(item),
  );
  const details = entries.filter((item) => !isSubscriptionErrorNotice(item));

  return (
    <div className="space-y-0 px-2" data-testid={`agent-activity-${activity.id}`}>
      <ActivitySummaryButton
        label={label}
        open={open}
        onToggle={() => setOpen((current) => !current)}
        testId={`agent-activity-summary-${activity.id}`}
      />
      {open ? (
        <div className="space-y-0.5" data-testid={`agent-activity-details-${activity.id}`}>
          <ActivityEntries
            entries={details}
            truncated={activity.truncated}
            tone={tone}
            collapseReasoning={collapseReasoning}
            expandableCommands={expandableCommands}
          />
        </div>
      ) : null}
      {errors.map((error) => (
        <SubscriptionErrorNotice key={error.id} notice={error} />
      ))}
    </div>
  );
}

function ActivityEntries({
  entries,
  truncated,
  live = false,
  groupTools = true,
  tone = "chat",
  collapseReasoning = true,
  expandableCommands = false,
}: {
  entries: AgentActivityItem[];
  truncated: boolean;
  live?: boolean;
  groupTools?: boolean;
  tone?: "chat" | "log";
  collapseReasoning?: boolean;
  expandableCommands?: boolean;
}) {
  const grouped = groupTools ? groupToolRuns(entries) : entries;
  const displayEntries = groupTools && tone === "log" ? flattenCommandToolGroups(grouped) : grouped;
  return (
    <>
      {displayEntries.map((item) => {
        if (item.type === "tool_activity_group") {
          return <ToolGroup key={item.id} group={item} tone={tone} expandableCommands={expandableCommands} />;
        }
        if (item.type === "tool") {
          return <ToolLine key={item.id} tool={item} tone={tone} expandableCommands={expandableCommands} />;
        }
        if (item.type === "content") {
          if (item.kind === "assistant") {
            return <AssistantContent key={item.id} item={item} tone={tone} />;
          }
          return <ReasoningContent key={item.id} item={item} collapseReasoning={collapseReasoning} live={live} />;
        }
        if (item.type === "notice" && isSubscriptionErrorNotice(item)) {
          return <SubscriptionErrorNotice key={item.id} notice={item} />;
        }
        return (
          <p
            key={item.id}
            role={item.code === "chatgpt_refreshing" ? "status" : undefined}
            className={cn(
              "px-2 py-1 text-[13px] leading-5",
              tone === "log" ? "text-foreground" : "text-muted-foreground",
            )}
          >
            {item.text}
          </p>
        );
      })}
      {truncated ? (
        <p className="px-2 text-[11px] leading-4 text-muted-foreground">Some activity details were omitted.</p>
      ) : null}
    </>
  );
}

function isSubscriptionErrorNotice(item: AgentActivityItem): boolean {
  return (
    item.type === "notice" &&
    (item.code === "codex_error" || item.code === "claude_reconnect_required" || item.code.startsWith("chatgpt_")) &&
    item.code !== "chatgpt_refreshing"
  );
}

function SubscriptionErrorNotice({ notice }: { notice: AgentNoticeItem }) {
  const layout = useOptionalFactoriesLayout();
  const connect = useContext(SubscriptionActionContext);
  const provider = notice.code === "claude_reconnect_required" ? "claude" : "codex";
  const reconnect = notice.code === "claude_reconnect_required" || notice.code === "chatgpt_reconnect_required";
  const accountPath = window.location.pathname.match(/^\/([^/]+)\/workspaces\/([^/]+)/);
  const connectionHref = accountPath
    ? factorySettingsSectionPath(
        accountPath[1],
        accountPath[2],
        "account",
        provider === "claude" ? "claude-code" : "codex-usage",
      )
    : undefined;
  return (
    <Alert variant="destructive" className="my-2">
      <AlertTitle>
        {notice.code === "codex_error" ? "Codex error" : `${subscriptionName[provider]} connection error`}
      </AlertTitle>
      <AlertDescription className="whitespace-pre-wrap break-words">
        {notice.text}
        {reconnect && connect && layout ? (
          <div>
            <Button
              type="button"
              variant="outline"
              size="sm"
              className="mt-2"
              onClick={() => void connect(layout.organizationId, layout.factoryId, provider, "setup")}
            >
              Reconnect {subscriptionName[provider]}
            </Button>
          </div>
        ) : reconnect && connectionHref ? (
          <Link className="ml-1 underline" href={connectionHref}>
            Reconnect {subscriptionName[provider]}
          </Link>
        ) : null}
      </AlertDescription>
    </Alert>
  );
}

function ToolGroup({
  group,
  tone,
  expandableCommands,
}: {
  group: ToolActivityGroup;
  tone: "chat" | "log";
  expandableCommands: boolean;
}) {
  const [open, setOpen] = useState(false);
  const label = activitySummaryLabel(group.tools);
  const running = group.tools.some((tool) => tool.status === "running");

  return (
    <div className="sp-tool-enter px-1" data-testid={group.id}>
      <ActivitySummaryButton
        label={label}
        open={open}
        running={running}
        onToggle={() => setOpen((current) => !current)}
      />
      {open ? (
        <div className="space-y-0.5" data-testid={`${group.id}-details`}>
          {group.tools.map((tool) => (
            <ToolLine key={tool.id} tool={tool} tone={tone} expandableCommands={expandableCommands} />
          ))}
        </div>
      ) : null}
    </div>
  );
}

function ActivitySummaryButton({
  label,
  open,
  running = false,
  onToggle,
  testId,
}: {
  label: string;
  open: boolean;
  running?: boolean;
  onToggle: () => void;
  testId?: string;
}) {
  return (
    <button
      type="button"
      aria-expanded={open}
      aria-label={label}
      onClick={onToggle}
      data-testid={testId}
      className="sp-tool-enter flex w-full items-center gap-1 rounded-md px-1 py-0.5 text-left text-[13px] leading-5 text-muted-foreground hover:text-foreground"
    >
      <span className="min-w-0 whitespace-normal break-words">
        {running ? <AnimatedThinkingState text={label} /> : label}
      </span>
      <ChevronRight className={cn("size-3.5 shrink-0 transition-transform", open && "rotate-90")} aria-hidden />
    </button>
  );
}

function ToolLine({
  tool,
  tone,
  expandableCommands,
}: {
  tool: AgentToolItem;
  tone: "chat" | "log";
  expandableCommands: boolean;
}) {
  const command = isCommandTool(tool);
  const line = command ? (
    <CommandLine tool={tool} expandable={expandableCommands} showOutput={tone === "log"} />
  ) : (
    <ToolLabel tool={tool} tone={tone} />
  );
  if (tone !== "log" || command) {
    return line;
  }
  const output = tool.output.trim();
  if (!output) {
    return line;
  }
  return (
    <div>
      {line}
      <pre className={cn(COMMAND_CLASSNAME, "mt-1 max-h-32 overflow-auto px-1 text-muted-foreground")}>{output}</pre>
    </div>
  );
}

function ToolLabel({ tool, tone }: { tool: AgentToolItem; tone: "chat" | "log" }) {
  const label = agentToolDisplayText(tool);
  return (
    <div
      className={cn(
        "sp-tool-enter flex min-w-0 items-baseline gap-2 px-1 py-0.5 text-[12px] leading-5",
        tone === "log" ? "text-foreground/90" : "text-muted-foreground",
        failedTool(tool) && "text-destructive",
      )}
      data-testid={`agent-tool-${tool.id}`}
      data-status={tool.status}
    >
      <span className="min-w-0 flex-1 truncate" title={label}>
        {label}
      </span>
    </div>
  );
}

function visibleActivityItems(items: AgentActivityItem[], live: boolean, keepAssistant: boolean): AgentActivityItem[] {
  const authenticationNotices = items.filter(isAuthenticationNotice);
  const finalNotice = [...authenticationNotices]
    .reverse()
    .find((item) => item.code !== "chatgpt_refreshing" && !isLegacyRefreshProgress(item.text));
  const candidate =
    finalNotice ||
    (authenticationNotices.at(-1)?.code !== "chatgpt_refreshing" || live ? authenticationNotices.at(-1) : undefined);
  const lastNotice = candidate && refreshFinished(candidate, items) ? undefined : candidate;
  return items
    .filter((item, index) => isVisibleActivityItem(item, index, items, live, keepAssistant))
    .filter((item) => !isAuthenticationNotice(item) || item === lastNotice)
    .map((item) => (item === lastNotice ? normalizeAuthenticationNotice(item, live) : item));
}

// Agent output after refresh progress means that the refresh succeeded.
function refreshFinished(notice: AgentNoticeItem, items: AgentActivityItem[]): boolean {
  if (notice.code !== "chatgpt_refreshing" && !isLegacyRefreshProgress(notice.text)) return false;
  return items.slice(items.indexOf(notice) + 1).some(isAgentWork);
}

function isAgentWork(item: AgentActivityItem): boolean {
  if (item.type === "tool") return true;
  return item.type === "content" && Boolean(item.text.trim()) && !isThinkingPlaceholder(item.text);
}

function isLegacyRefreshProgress(text: string): boolean {
  return /reconnecting[.…\s]*\d+\s*\/\s*\d+/i.test(text);
}

function isAuthenticationNotice(item: AgentActivityItem): item is AgentNoticeItem {
  if (item.type !== "notice") return false;
  if (item.code.startsWith("chatgpt_")) return true;
  if (item.code !== "codex_error") return false;
  return (
    isLegacyRefreshProgress(item.text) ||
    /chatgpt.*(?:session.*expired|refresh|unauthorized)|(?:401|unauthorized).*workspace.routing/i.test(item.text)
  );
}

function normalizeAuthenticationNotice(item: AgentNoticeItem, live: boolean): AgentNoticeItem {
  if (item.code.startsWith("chatgpt_")) return item;
  if (isLegacyRefreshProgress(item.text)) {
    return live
      ? { ...item, code: "chatgpt_refreshing", text: "Refreshing your ChatGPT connection…" }
      : {
          ...item,
          code: "chatgpt_refresh_failed",
          text: "SuperPlane could not refresh your ChatGPT connection. Try again.",
        };
  }
  if (/refresh.token.*(?:invalid|expired|reused)|invalid.grant/i.test(item.text)) {
    return {
      ...item,
      code: "chatgpt_reconnect_required",
      text: "SuperPlane could not refresh your ChatGPT connection. Reconnect ChatGPT to continue.",
    };
  }
  return {
    ...item,
    code: "chatgpt_unauthorized",
    text: "SuperPlane could not authorize your ChatGPT connection. Try again or reconnect ChatGPT.",
  };
}

function isVisibleActivityItem(
  item: AgentActivityItem,
  index: number,
  items: AgentActivityItem[],
  live: boolean,
  keepAssistant: boolean,
): boolean {
  if (item.type === "content" && item.kind === "assistant") {
    if (!item.text.trim() || isThinkingPlaceholder(item.text)) return false;
    return live || keepAssistant || items.slice(index + 1).some((candidate) => candidate.type === "tool");
  }
  return item.type !== "content" || item.kind !== "reasoning" || item.status === "running" || Boolean(item.text.trim());
}

function ReasoningContent({
  item,
  collapseReasoning = true,
  live,
}: {
  item: AgentContentItem;
  collapseReasoning?: boolean;
  live: boolean;
}) {
  const [manualOpen, setManualOpen] = useState<boolean | null>(null);
  const running = item.status === "running";
  const label = reasoningLabel(item);

  if (running && !item.text.trim() && !collapseReasoning) {
    return null;
  }

  if (running) {
    return (
      <div className="sp-tool-enter px-2 py-1">
        <span
          role="status"
          aria-label={label}
          className="sp-ai-thinking inline-block text-[13px] leading-5 text-muted-foreground"
          data-text={label}
        >
          {label}
        </span>
        {item.text ? (
          <div className="sp-reasoning-stream mt-1 border-l border-border/70 py-1 pl-3 whitespace-pre-wrap [overflow-wrap:anywhere]">
            <p className="sp-reasoning-stream-line">{item.text}</p>
            {item.truncated ? <p className="text-[11px] text-muted-foreground">Reasoning was truncated.</p> : null}
          </div>
        ) : null}
      </div>
    );
  }

  if (!collapseReasoning) {
    if (!item.text.trim()) return null;
    return (
      <div className="px-2 py-1 text-[13px] leading-5 whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">
        {item.text}
        {item.truncated ? <p className="mt-1 text-[11px]">Reasoning was truncated.</p> : null}
      </div>
    );
  }

  const open = manualOpen ?? live;
  return (
    <div className="px-1">
      <button
        type="button"
        aria-expanded={open}
        aria-label={label}
        onClick={() => setManualOpen(!open)}
        className="sp-tool-enter flex w-full items-center gap-1.5 rounded-md py-1 text-left text-[13px] leading-5 text-muted-foreground hover:text-foreground"
      >
        <ChevronRight className={cn("size-3.5 shrink-0 transition-transform", open && "rotate-90")} aria-hidden />
        <span>{label}</span>
      </button>
      {open ? (
        <div className="ml-1.5 border-l border-border/70 py-1 pl-1.5 text-[13px] leading-5 whitespace-pre-wrap text-muted-foreground [overflow-wrap:anywhere]">
          {item.text}
          {item.truncated ? <p className="mt-1 text-[11px]">Reasoning was truncated.</p> : null}
        </div>
      ) : null}
    </div>
  );
}

function reasoningLabel(item: AgentContentItem): string {
  if (item.status === "running") return "Thinking";
  if (item.durationMs === undefined) return "Thought";
  if (item.durationMs < 10_000) return "Thought briefly";
  return `Thought for ${Math.max(10, Math.round(item.durationMs / 1000))} seconds`;
}

function AssistantContent({ item, tone }: { item: AgentContentItem; tone: "chat" | "log" }) {
  if (!item.text || isThinkingPlaceholder(item.text)) return null;
  return (
    <div
      className={cn(
        "px-2 text-foreground",
        tone === "log"
          ? "py-0.5 text-[13px] leading-5 [&_.workspace-markdown]:text-[13px] [&_.workspace-markdown]:leading-5 [&_.workspace-markdown]:text-foreground [&_.workspace-markdown_p]:my-0"
          : "py-1 text-[14px] leading-6",
        item.status === "running" && "sp-stream-text",
      )}
      data-testid={`agent-assistant-${item.id}`}
    >
      <MarkdownContent content={item.text} variant="workspace" className="max-w-none font-sans" />
    </div>
  );
}

function failedTool(tool: AgentToolItem): boolean {
  return tool.status === "failed" || tool.status === "timed_out";
}
