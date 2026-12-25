import { useState, type ReactNode } from "react";
import { ChevronRight, Cpu, Tag } from "lucide-react";
import automationIcon from "@/assets/icons/automation.svg";
import claudeIcon from "@/assets/icons/integrations/claude.svg";
import openaiIcon from "@/assets/icons/integrations/openai.svg";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { ScopePills } from "../../workOrders/header/ScopePills";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { INTAKE_PRESENTATION } from "../work-order-split-run/splitRunSource";
import { Change } from "./Change";
import { MetricsOwnerAvatar } from "./MetricsOwnerAvatar";
import { formatCount, formatSpend } from "./metricsReport";
import type { SpendRankings } from "./spendRanks";

type Group = keyof SpendRankings;
type Rank = SpendRankings[Group][number];

const breakdownOptions = [
  { id: "Sources", label: "Sources", tooltip: "Group spend by task source" },
  { id: "Labels", label: "Labels", tooltip: "Group spend by task label" },
] as const;

const limit = 5;
const shareFormat = new Intl.NumberFormat("en-US", { maximumFractionDigits: 1 });

function RankIcon({ row, group }: { row: Rank; group: Group }) {
  if (group === "Labels") return <Tag className="size-4 text-muted-foreground" />;
  if (group === "People") {
    return <MetricsOwnerAvatar owner={row.id === "unassigned" ? undefined : row} />;
  }
  if (group === "Models") {
    if (/^claude/i.test(row.name)) return <img src={claudeIcon} alt="" className="size-5" />;
    if (/^gpt/i.test(row.name)) return <img src={openaiIcon} alt="" className="size-5 dark:brightness-0 dark:invert" />;
    return <Cpu className="size-4 text-muted-foreground" />;
  }
  const source = Object.values(INTAKE_PRESENTATION).find((item) => item.name === row.name);
  return <img src={source?.iconSrc ?? automationIcon} alt="" className="size-[18px] dark:brightness-0 dark:invert" />;
}

function RankList({ group, rows }: { group: Group; rows: Rank[] }) {
  if (!rows.length) {
    return (
      <p className="px-5 py-6 text-sm text-muted-foreground">
        {group === "Models" ? "No model costs in this period." : "No tasks in this period."}
      </p>
    );
  }
  const highest = rows[0].spend;
  return (
    <ul aria-label={`${group} ranked by spend`}>
      {rows.map((row) => (
        <li key={row.id} className="flex items-center gap-3 px-5 py-2.5 text-[13px]">
          <span aria-hidden className="flex size-6 shrink-0 items-center justify-center">
            <RankIcon row={row} group={group} />
          </span>
          <span className="min-w-0 flex-1 tabular-nums">
            <span className="flex items-center justify-between gap-3 font-medium">
              <span className="truncate" title={row.name}>
                {row.name}
              </span>
              <span>{formatSpend(row.spend)}</span>
            </span>
            <span className="mt-0.5 flex items-center justify-between gap-2 text-xs text-muted-foreground">
              {"share" in row ? (
                <>
                  <span>{shareFormat.format(row.share)}% of model spend</span>
                  <span className="inline-flex" title="Compared with the previous period">
                    <Change value={row.spend} previous={row.previous} />
                  </span>
                </>
              ) : (
                <>
                  <span>
                    {formatCount(row.taskCount)} {row.taskCount === 1 ? "task" : "tasks"}
                  </span>
                  <span title="Average full cost per task through the end date">
                    {row.average === null ? "—" : formatSpend(row.average)} avg. per task
                  </span>
                </>
              )}
            </span>
            <span aria-hidden className="mt-2 block h-1 overflow-hidden rounded-full bg-muted">
              <span
                className="block h-full rounded-full bg-indigo-500/60 dark:bg-indigo-400/70"
                style={{ width: `${highest ? (row.spend * 100) / highest : 0}%` }}
              />
            </span>
          </span>
        </li>
      ))}
    </ul>
  );
}

function RankCard({ group, rows, children }: { group: Group; rows: Rank[]; children?: ReactNode }) {
  const [expanded, setExpanded] = useState(false);
  const note = group === "Labels" && "If a task has multiple labels, its spend counts toward each label.";
  return (
    <section className={cn(factoryCardClassName, "min-w-0 pb-2")}>
      <div className="flex items-center justify-between gap-2 px-5 pt-4 pb-1">
        {children || <h2 className="flex h-7 items-center text-sm font-semibold">{group}</h2>}
        {rows.length > limit && (
          <Button
            variant="link"
            size="xs"
            className="h-5 px-0 text-muted-foreground"
            onClick={() => setExpanded(true)}
            aria-label={`View all ${formatCount(rows.length)} ${group.toLowerCase()}`}
          >
            View all {formatCount(rows.length)} <ChevronRight className="size-3" />
          </Button>
        )}
      </div>
      <RankList group={group} rows={rows.slice(0, limit)} />
      {note && <p className="px-5 pt-1 pb-2 text-xs text-muted-foreground">{note}</p>}
      <Dialog open={expanded} onOpenChange={setExpanded}>
        <DialogContent className="max-h-[85vh] gap-2 overflow-hidden bg-card px-0 sm:max-w-lg">
          <DialogTitle className="px-5">Spend by {group.toLowerCase()}</DialogTitle>
          <DialogDescription className="px-5">{note || "Sorted by spend in the selected period."}</DialogDescription>
          <div className="min-h-0 overflow-y-auto">
            <RankList group={group} rows={rows} />
          </div>
        </DialogContent>
      </Dialog>
    </section>
  );
}

export function SpendRanks({ rankings, labelsEnabled }: { rankings: SpendRankings; labelsEnabled: boolean }) {
  const [selection, setSelection] = useState<"Sources" | "Labels">("Sources");
  const group = labelsEnabled ? selection : "Sources";
  return (
    <div className="grid min-w-0 gap-4 lg:grid-cols-3">
      <RankCard group="Models" rows={rankings.Models} />
      <RankCard group={group} rows={rankings[group]}>
        {labelsEnabled && (
          <ScopePills options={breakdownOptions} value={group} onChange={setSelection} testIdPrefix="metrics-spend" />
        )}
      </RankCard>
      <RankCard group="People" rows={rankings.People} />
    </div>
  );
}
