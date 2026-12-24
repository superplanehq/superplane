import { useId, useState } from "react";
import { ChevronDown } from "lucide-react";
import { Area, AreaChart, CartesianGrid, Pie, PieChart, XAxis, YAxis } from "recharts";
import { ChartContainer, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/ui/dropdownMenu";
import { cn } from "@/lib/utils";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { spendGroups, type SpendBreakdown, type SpendGroup, type SpendTotals } from "./spendBreakdown";
import { dateLabel, formatCount, formatSpend, type MetricsReport } from "./metricsReport";

const completedColor = "var(--color-emerald-500)";
const createdColor = "var(--color-slate-400)";

function Fade({ id, color }: { id: string; color: string }) {
  return (
    <defs>
      <linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
        <stop offset="0%" stopColor={color} stopOpacity={0.24} />
        <stop offset="100%" stopColor={color} stopOpacity={0.01} />
      </linearGradient>
    </defs>
  );
}

export function Sparkline<Key extends string>({
  days,
  metric,
  color,
}: {
  days: Record<Key, number | null>[];
  metric: Key;
  color: string;
}) {
  const id = useId();
  return (
    <ChartContainer
      aria-hidden
      config={{}}
      className="pointer-events-none absolute right-4 bottom-4 hidden h-11 w-[35%] sm:flex"
    >
      <AreaChart data={days} accessibilityLayer={false} margin={{ top: 4, right: 1, left: 1, bottom: 0 }}>
        <Fade id={id} color={color} />
        <Area
          type="monotone"
          dataKey={metric}
          stroke={color}
          strokeWidth={1.6}
          fill={`url(#${id})`}
          fillOpacity={1}
          dot={false}
          isAnimationActive={false}
        />
      </AreaChart>
    </ChartContainer>
  );
}

function seriesFor(runsOnly?: boolean): {
  title: string;
  primary: string;
  secondary: string;
  config: Record<string, { label: string; color: string }>;
} {
  if (runsOnly)
    return {
      title: "Run activity",
      primary: "runs",
      secondary: "failed",
      config: {
        runs: { label: "Finished", color: completedColor },
        failed: { label: "Failed", color: "var(--color-rose-400)" },
      },
    };
  return {
    title: "Task activity",
    primary: "completed",
    secondary: "created",
    config: {
      completed: { label: "Completed", color: completedColor },
      created: { label: "Created", color: createdColor },
    },
  };
}

type RunActivity = { runsOnly: true; days: { date: string; runs: number; failed: number }[] };
type DailyChartPoint = MetricsReport["days"][number] | RunActivity["days"][number] | SpendBreakdown["days"][number];

type ActivityChartProps =
  | { report: MetricsReport | RunActivity; breakdown?: never }
  | { report?: never; breakdown: SpendBreakdown };

export function ActivityChart({ report, breakdown }: ActivityChartProps) {
  const id = useId();
  const days = breakdown ? breakdown.days : report.days;
  const { title, primary, secondary, config } = seriesFor(report?.runsOnly);
  const spendTitle = breakdown && `Daily spend by ${breakdown.group.toLowerCase()}`;
  return (
    <section className={cn(factoryCardClassName, "min-w-0 p-5 pb-3")}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-sm font-semibold">{spendTitle ?? title}</h2>
        {!breakdown && (
          <div className="flex gap-4 text-xs text-muted-foreground">
            {Object.entries(config).map(([key, series]) => (
              <span key={key} className="flex items-center gap-1.5">
                <span
                  className={cn("w-3.5 border-t-2", key === secondary && "border-dashed")}
                  style={{ borderColor: series.color }}
                />
                {series.label}
              </span>
            ))}
          </div>
        )}
      </div>
      <ChartContainer config={breakdown ? {} : config} className="mt-6 h-[205px] w-full aspect-auto">
        <AreaChart<DailyChartPoint> data={days} margin={{ top: 4, left: 0, bottom: 0, right: 12 }}>
          {!breakdown && <Fade id={id} color={config[primary].color} />}
          <CartesianGrid stroke="var(--border)" strokeDasharray="3 4" vertical={false} />
          <XAxis
            tick={{ fill: "var(--muted-foreground)" }}
            dataKey="date"
            tickFormatter={(day) => dateLabel(day)}
            tickLine={false}
            axisLine={false}
            tickMargin={10}
            minTickGap={22}
            interval="preserveStartEnd"
            height={32}
          />
          <YAxis
            tick={{ fill: "var(--muted-foreground)" }}
            axisLine={false}
            tickLine={false}
            width="auto"
            tickFormatter={breakdown ? formatSpend : formatCount}
            allowDecimals={false}
            tickMargin={9}
          />
          <ChartTooltip
            cursor={{ stroke: "var(--muted-foreground)", strokeDasharray: "3 3" }}
            content={
              <ChartTooltipContent
                formatter={
                  breakdown
                    ? (value, name, item) => (
                        <>
                          <span className="size-2 shrink-0 rounded-[2px]" style={{ backgroundColor: item.color }} />
                          <span className="flex-1">{name}</span>
                          <span className="ml-2 font-medium tabular-nums">{formatSpend(Number(value))}</span>
                        </>
                      )
                    : undefined
                }
                labelFormatter={(day, items) => {
                  const date = dateLabel(String(day), true);
                  return breakdown ? `${date} · ${formatSpend(items[0].payload.spend)}` : date;
                }}
              />
            }
          />
          {breakdown ? (
            breakdown.segments.map((series) => (
              <Area
                key={series.key}
                name={series.name}
                dataKey={series.key}
                stackId="spend"
                type="monotone"
                stroke={series.fill}
                strokeWidth={1.6}
                fill={series.fill}
                fillOpacity={0.34}
                isAnimationActive={false}
                dot={days.length === 1}
                activeDot={{ r: 3 }}
              />
            ))
          ) : (
            <>
              <Area
                dataKey={secondary}
                type="monotone"
                stroke={config[secondary].color}
                strokeDasharray="5 4"
                strokeWidth={1.8}
                fill="none"
                isAnimationActive={false}
                dot={days.length === 1}
                activeDot={{ r: 3 }}
              />
              <Area
                dataKey={primary}
                type="monotone"
                stroke={config[primary].color}
                strokeWidth={2.4}
                fill={`url(#${id})`}
                fillOpacity={1}
                isAnimationActive={false}
                dot={days.length === 1}
                activeDot={{ r: 4 }}
              />
            </>
          )}
        </AreaChart>
      </ChartContainer>
    </section>
  );
}

export function SpendChart({
  totals,
  breakdown,
  onGroupChange,
}: {
  totals: SpendTotals;
  breakdown: SpendBreakdown;
  onGroupChange: (group: SpendGroup) => void;
}) {
  const { group, segments } = breakdown;
  const [activeSpend, setActiveSpend] = useState<number>();
  return (
    <section className={cn(factoryCardClassName, "flex min-w-0 flex-col p-5")}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-sm font-semibold">Spend breakdown</h2>
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              variant="ghost"
              size="xs"
              className="-mr-2 text-muted-foreground"
              aria-label={`Group spend by ${group.toLowerCase()}`}
            >
              {group}
              <ChevronDown className="size-3.5" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuRadioGroup value={group} onValueChange={(value) => onGroupChange(value as SpendGroup)}>
              {spendGroups.map((item) => (
                <DropdownMenuRadioItem key={item} value={item}>
                  {item}
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
      {totals.spend > 0 ? (
        <div className="flex flex-1 flex-wrap items-center justify-center gap-x-5 gap-y-4 py-4">
          <div className="relative size-[142px]">
            <ChartContainer config={{}} className="h-full w-full aspect-square">
              <PieChart>
                <Pie
                  data={segments.filter((row) => row.spend > 0)}
                  dataKey="spend"
                  nameKey="name"
                  innerRadius="74%"
                  outerRadius="100%"
                  paddingAngle={1.7}
                  stroke="none"
                  cornerRadius={3}
                  isAnimationActive={false}
                  onMouseEnter={(row) => setActiveSpend(Number(row.value))}
                  onMouseLeave={() => setActiveSpend(undefined)}
                />
              </PieChart>
            </ChartContainer>
            <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center gap-0.5">
              <span className="text-xs text-muted-foreground">
                {activeSpend !== undefined ? `${Math.round((activeSpend / totals.spend) * 100)}%` : "Total"}
              </span>
              <strong className="text-base font-semibold tracking-tight tabular-nums">
                {formatSpend(activeSpend ?? totals.spend)}
              </strong>
            </div>
          </div>
          <ul aria-label={`Spend by ${group.toLowerCase()}`} className="min-w-[190px] flex-1 space-y-2.5 text-xs">
            {segments.map((row) => (
              <li
                key={row.key}
                className="flex items-center gap-2"
                onMouseEnter={() => setActiveSpend(row.spend)}
                onMouseLeave={() => setActiveSpend(undefined)}
              >
                <span className="size-2 shrink-0 rounded-[2px]" style={{ background: row.fill }} />
                <span className="min-w-0 flex-1 truncate" title={row.name}>
                  {row.name}
                </span>
                <span className="font-medium tabular-nums">{formatSpend(row.spend)}</span>
              </li>
            ))}
          </ul>
        </div>
      ) : (
        <p className="my-auto py-8 text-sm text-muted-foreground">No spend recorded.</p>
      )}
      <div className="flex flex-wrap items-center justify-between gap-1 border-t border-border pt-3 text-xs text-muted-foreground">
        <span>
          Model <strong className="ml-1 font-medium text-foreground">{formatSpend(totals.model)}</strong>
        </span>
        <span>
          Compute <strong className="ml-1 font-medium text-foreground">{formatSpend(totals.compute)}</strong>
        </span>
      </div>
    </section>
  );
}
