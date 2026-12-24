import { Background, ControlButton, Controls, ReactFlow, useReactFlow, useStore, ViewportPortal } from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import { Box, CircleCheck, GitPullRequestClosed, Inbox, Maximize, Pencil, Plus } from "lucide-react";
import { useCallback, useEffect, useRef, type ReactNode } from "react";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Button } from "@/components/ui/button";
import { useTheme } from "@/contexts/useTheme";
import { cn } from "@/lib/utils";
import { ClickToRename } from "../layout/ClickToRename";
import type { ColumnAutomation } from "../lib/columnAutomations";
import { lineStageNameError, stageAutoAdvances, type LineBoardStage } from "../lib/lineBoardStages";
import type { ColumnAutomationRowAction } from "./ColumnAutomationsPopup";
import { ColumnAutomationRows } from "./ColumnAutomationRows";

const STAGE_GAP = 96;

type CanvasProps = {
  children: ReactNode;
  stageCount: number;
  hasExternalEvents: boolean;
  closure?: { name: string; destination: string; onEdit: () => void };
};

export function FactoryEditorCanvas({
  showTransitionPaths,
  onShowTransitionPathsChange,
  showThirdPartyHooks,
  onShowThirdPartyHooksChange,
  ...flow
}: CanvasProps & {
  showTransitionPaths: boolean;
  onShowTransitionPathsChange: (show: boolean) => void;
  showThirdPartyHooks: boolean;
  onShowThirdPartyHooksChange: (show: boolean) => void;
}) {
  const { resolvedTheme } = useTheme();
  return (
    <section aria-label="Factory editor" className="relative min-h-0 flex-1 overflow-hidden rounded-xl border">
      <ReactFlow
        className="!bg-neutral-100 dark:!bg-neutral-950"
        colorMode={resolvedTheme}
        panOnScroll
        minZoom={0.1}
        maxZoom={1.5}
        zoomOnDoubleClick={false}
        proOptions={{ hideAttribution: true }}
      >
        <Background
          gap={24}
          size={1.25}
          bgColor="transparent"
          className="[--xy-background-pattern-color:var(--color-neutral-300)] dark:[--xy-background-pattern-color:var(--color-neutral-700)]"
        />
        <StageFlow {...flow} />
      </ReactFlow>
      <div className="absolute right-3 bottom-3 z-10 grid gap-2 rounded-[10px] border bg-background/95 px-3 py-2.5 shadow-sm">
        <Label className="cursor-pointer gap-2.5">
          <Switch checked={showTransitionPaths} onCheckedChange={onShowTransitionPathsChange} />
          Show transitions paths
        </Label>
        <Label className="cursor-pointer gap-2.5">
          <Switch checked={showThirdPartyHooks} onCheckedChange={onShowThirdPartyHooksChange} />
          Show incoming events
        </Label>
      </div>
    </section>
  );
}

// Keep the stages in one column so reordering changes the saved sequence, never free-form coordinates.
function StageFlow({ children, stageCount, closure, hasExternalEvents }: CanvasProps) {
  const stack = useRef<HTMLDivElement>(null);
  const { fitBounds, setViewport, viewportInitialized } = useReactFlow();
  const width = useStore((state) => state.width);
  const height = useStore((state) => state.height);
  const hasClosure = Boolean(closure);
  const previousCount = useRef(stageCount);
  const fit = useCallback(() => {
    const element = stack.current;
    if (!element) return;
    void fitBounds({ x: 0, y: 0, width: element.offsetWidth, height: element.offsetHeight }, { padding: 0.08 });
  }, [fitBounds]);

  useEffect(() => {
    const element = stack.current;
    if (!viewportInitialized || !element || !width || !height) return;
    // Fit the side routes without shrinking long factories to fit their full height.
    const zoom = Math.min(1, Math.max(0.6, (width - 48) / element.offsetWidth));
    const added = stageCount > previousCount.current;
    previousCount.current = stageCount;
    const remaining = height - element.offsetHeight * zoom;
    const y = remaining >= 64 ? remaining / 2 : added ? remaining - 32 : 32;
    void setViewport({ x: (width - element.offsetWidth * zoom) / 2, y, zoom });
  }, [setViewport, viewportInitialized, stageCount, width, height, hasClosure, hasExternalEvents]);

  return (
    <>
      <ViewportPortal>
        <div ref={stack} className={cn("flex w-max items-center", hasExternalEvents && "pl-[352px]")}>
          <div className="flex flex-col" style={{ gap: STAGE_GAP }}>
            {children}
          </div>
          {closure && (
            <div className="relative ml-24 w-64 before:absolute before:top-1/2 before:right-full before:w-10 before:border-t-2 before:border-blue-500">
              <Button
                type="button"
                variant="outline"
                onClick={closure.onEdit}
                className="nopan pointer-events-auto h-auto w-full flex-col items-start gap-1.5 rounded-[10px] border-blue-300 bg-blue-50 p-4 text-left whitespace-normal shadow-sm hover:bg-blue-100 dark:border-blue-700 dark:bg-blue-950 dark:hover:bg-blue-900"
              >
                <span className="flex w-full items-center gap-2 text-sm font-medium text-blue-700 dark:text-blue-300">
                  <GitPullRequestClosed aria-hidden />
                  {closure.name}
                  <Pencil className="ml-auto size-3.5" aria-hidden />
                </span>
                <span className="text-base font-semibold">Any stage → {closure.destination}</span>
                <span className="text-sm font-normal leading-5 text-foreground">
                  When all linked pull requests merge or close, the task skips the remaining stages.
                </span>
              </Button>
            </div>
          )}
        </div>
      </ViewportPortal>
      <Controls showInteractive={false} showFitView={false}>
        <ControlButton aria-label="Fit stages" title="Fit stages" onClick={fit}>
          <Maximize />
        </ControlButton>
      </Controls>
    </>
  );
}

export function FactoryStageCard({
  stage,
  index,
  showTransitionPaths,
  showClosurePath,
  onAutoAdvanceChange,
  stages,
  automations,
  onRowAction,
  onRename,
  onAddAutomation,
  children,
}: {
  stage: LineBoardStage;
  index: number;
  showTransitionPaths: boolean;
  showClosurePath: boolean;
  onAutoAdvanceChange: (enabled: boolean) => void;
  stages: LineBoardStage[];
  automations: ColumnAutomation[];
  onRowAction: (automation: ColumnAutomation, action: ColumnAutomationRowAction) => void;
  onRename: (name: string) => void;
  onAddAutomation?: () => void;
  children: ReactNode;
}) {
  const isBacklog = stage.kind === "STAGE_KIND_BACKLOG";
  const isDone = stage.kind === "STAGE_KIND_DONE";
  const autoAdvances = stageAutoAdvances(stage);
  const Icon = isBacklog ? Inbox : isDone ? CircleCheck : Box;
  const colors = ["text-blue-500", "text-amber-500", "text-pink-500", "text-violet-500"];
  return (
    <section
      aria-label={stage.name}
      className="group/stage relative rounded-[10px] border border-neutral-300 bg-linear-to-b from-white to-neutral-50 px-5 py-4 text-neutral-900 shadow-md shadow-neutral-950/8 hover:border-neutral-400 focus-within:border-neutral-500 dark:border-neutral-700 dark:from-neutral-800 dark:to-neutral-900 dark:text-neutral-100 dark:shadow-black/30 dark:hover:border-neutral-500 dark:focus-within:border-neutral-400"
    >
      {showClosurePath && <ClosureConnector isDone={isDone} />}
      {showTransitionPaths && !isDone && (
        <svg
          aria-hidden
          className={cn(
            "pointer-events-none absolute top-full left-1/2 -translate-x-1/2 overflow-visible",
            autoAdvances ? "text-emerald-600 dark:text-emerald-400" : "text-neutral-500 dark:text-neutral-400",
          )}
          width={12}
          height={STAGE_GAP + 2}
          fill="currentColor"
        >
          <circle cx="6" cy="1" r="2.5" />
          <line
            x1="6"
            x2="6"
            y1="1"
            y2={STAGE_GAP - 4}
            stroke="currentColor"
            strokeDasharray={autoAdvances ? undefined : "4 3"}
          />
          <path d={`M2 ${STAGE_GAP - 5}h8l-4 6z`} />
        </svg>
      )}
      {!isBacklog && !isDone && <AdvanceControl stage={stage} onChange={onAutoAdvanceChange} />}
      <header className="flex h-8 items-center gap-2.5">
        <span className="grid size-8 shrink-0 place-items-center rounded-lg bg-neutral-100 ring-1 ring-neutral-200 dark:bg-neutral-800 dark:ring-neutral-700">
          <Icon aria-hidden className={cn("size-4", !isBacklog && !isDone && colors[(index - 1) % colors.length])} />
        </span>
        <h2 className="min-w-0 flex-1 text-lg font-semibold">
          <ClickToRename
            value={stage.name}
            canEdit
            onSave={onRename}
            validate={(name) => lineStageNameError(name, stages, stage.id)}
            testId={`lines-column-title-${stage.key}`}
            ariaLabel="Stage name"
          />
        </h2>
        <div className="pointer-events-none absolute right-5 opacity-0 group-focus-within/stage:pointer-events-auto group-focus-within/stage:static group-focus-within/stage:opacity-100 group-hover/stage:pointer-events-auto group-hover/stage:static group-hover/stage:opacity-100">
          {children}
        </div>
        <span title={onAddAutomation ? "Add automation" : "Save the stage before you add an automation."}>
          <Button
            type="button"
            variant="outline"
            size="icon"
            className="size-7 rounded-md"
            aria-label={`Add automation to ${stage.name}`}
            disabled={!onAddAutomation}
            onClick={onAddAutomation}
          >
            <Plus className="size-4" aria-hidden />
          </Button>
        </span>
      </header>
      <div className="mt-2">
        <ColumnAutomationRows
          title={stage.name}
          automations={automations}
          rowCount={automations.length}
          onRowAction={onRowAction}
          testId={`editor-automations-${stage.key}`}
        />
      </div>
    </section>
  );
}

function AdvanceControl({ stage, onChange }: { stage: LineBoardStage; onChange: (enabled: boolean) => void }) {
  const enabled = stageAutoAdvances(stage);
  const id = `lines-stage-auto-advance-${stage.key}`;
  return (
    <div className="absolute top-full left-0 grid w-full grid-cols-2 items-center gap-8" style={{ height: STAGE_GAP }}>
      <div className="flex items-center justify-end gap-2">
        <Label htmlFor={id} className="cursor-pointer text-sm font-medium">
          Auto-advance
        </Label>
        <Switch
          id={id}
          checked={enabled}
          onCheckedChange={onChange}
          aria-label={`Auto-advance ${stage.name}`}
          aria-describedby={`${id}-effect`}
          className="data-[state=checked]:bg-emerald-600 data-[state=unchecked]:bg-neutral-400 dark:data-[state=unchecked]:bg-neutral-600"
        />
      </div>
      <span id={`${id}-effect`} className="text-[13px] leading-4 text-neutral-700 dark:text-neutral-300">
        {enabled ? "Move tasks when all automations pass" : "Move tasks manually"}
      </span>
    </div>
  );
}

// Each segment spans its own card and the gap, so wrapped labels and moves keep the route connected.
function ClosureConnector({ isDone }: { isDone: boolean }) {
  return (
    <div
      aria-hidden
      className="pointer-events-none absolute top-8 left-full w-[57px] text-blue-500"
      style={isDone ? undefined : { height: `calc(100% + ${STAGE_GAP + 2}px)` }}
    >
      {!isDone && <div className="absolute inset-y-0 right-0 w-0.5 bg-current" />}
      {isDone ? (
        <>
          <div className="h-0.5 bg-current" />
          <div className="absolute top-px left-0 -translate-y-1/2 border-y-[5px] border-r-8 border-y-transparent border-r-current" />
        </>
      ) : (
        <div className="relative h-0.5 bg-current">
          <span className="absolute top-1/2 left-0 size-1.5 -translate-x-1/2 -translate-y-1/2 rounded-full bg-current" />
        </div>
      )}
    </div>
  );
}
