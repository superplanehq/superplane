import { useState } from "react";
import { CalendarDays, ChevronDown } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { Calendar } from "@/ui/calendar";
import { Popover, PopoverContent, PopoverTrigger } from "@/ui/popover";
import { dateLabel, offsetDay, sampleDays } from "./metricsReport";

const presets = [7, 14, 30];

function rangeLabel(start: string, end: string) {
  if (start === end) return dateLabel(start, true);
  return `${dateLabel(start, start.slice(0, 4) !== end.slice(0, 4))} – ${dateLabel(end, true)}`;
}

export function MetricsDateRange({
  asOf,
  maxDays,
  start,
  end,
  onChange,
}: {
  asOf: string;
  maxDays?: number;
  start: string;
  end: string;
  onChange: (start: string, end: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [firstDay, setFirstDay] = useState<string>();
  const earliest = maxDays ? undefined : new Date(offsetDay(asOf, 1 - sampleDays));
  const latest = new Date(asOf);
  const disabled = [
    { after: latest },
    ...(earliest ? [{ before: earliest }] : []),
    ...(firstDay && maxDays
      ? [{ before: new Date(offsetDay(firstDay, 1 - maxDays)) }, { after: new Date(offsetDay(firstDay, maxDays - 1)) }]
      : []),
  ];
  const preset = presets.find((days) => end === asOf && start === offsetDay(asOf, 1 - days));

  const changeOpen = (next: boolean) => {
    setOpen(next);
    if (!next) setFirstDay(undefined);
  };

  function apply(from: string, to: string) {
    onChange(from, to);
    changeOpen(false);
  }

  function selectDay(day: Date) {
    const date = day.toISOString().slice(0, 10);
    if (!firstDay) return setFirstDay(date);
    if (date < firstDay) return apply(date, firstDay);
    apply(firstDay, date);
  }

  return (
    <Popover open={open} onOpenChange={changeOpen}>
      <PopoverTrigger asChild>
        <Button type="button" variant="ghost" size="sm" className="gap-1.5 text-muted-foreground">
          <CalendarDays className="size-3.5" aria-hidden />
          {preset ? `Last ${preset} days` : rangeLabel(start, end)}
          <ChevronDown className="size-3.5" aria-hidden />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="end"
        aria-label="Date range"
        className="max-h-[var(--radix-popover-content-available-height)] w-auto overflow-y-auto p-0"
      >
        <div className="flex flex-col sm:flex-row">
          <div className="flex flex-col gap-0.5 border-b p-2 sm:w-36 sm:border-r sm:border-b-0">
            {presets.map((days) => (
              <Button
                key={days}
                type="button"
                variant="ghost"
                size="sm"
                aria-pressed={preset === days}
                className={cn(
                  "justify-start rounded-md px-2.5",
                  preset === days ? "bg-accent text-foreground" : "font-normal text-muted-foreground",
                )}
                onClick={() => apply(offsetDay(asOf, 1 - days), asOf)}
              >
                Last {days} days
              </Button>
            ))}
          </div>
          <div>
            <Calendar
              mode="range"
              timeZone="UTC"
              className="p-2 [--cell-size:2rem]"
              classNames={{
                root: "rdp-root w-[16.5rem]",
                week: "rdp-week mt-1 grid grid-cols-7",
                hidden: "invisible",
              }}
              defaultMonth={new Date(end)}
              startMonth={earliest}
              endMonth={latest}
              disabled={disabled}
              selected={firstDay ? { from: new Date(firstDay) } : { from: new Date(start), to: new Date(end) }}
              onSelect={(_, day) => selectDay(day)}
            />
            <p className="px-3 pb-3 text-xs text-muted-foreground" aria-live="polite">
              {firstDay
                ? `From ${dateLabel(firstDay)}. Select the end date.`
                : maxDays
                  ? `Select up to ${maxDays} days in UTC.`
                  : "Select a start and end date in UTC."}
            </p>
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
}
