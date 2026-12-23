import { Popover } from "@base-ui/react/popover";
import { useLayoutEffect, useMemo, useRef, useState } from "react";

import type { FactoriesTaskLabel } from "@/api-client";
import { Badge } from "@/components/reui/badge";
import { taskLabelNames } from "../lib/taskLabels";

export function CardTaskLabels({ labels }: { labels: FactoriesTaskLabel[] }) {
  const names = useMemo(() => taskLabelNames(labels), [labels]);
  if (!names.length) return null;
  if (names.length === 1) {
    return (
      <div role="group" aria-label="Task labels" className="mt-1 flex">
        <Badge variant="outline" className="max-w-full">
          <span className="truncate">{names[0]}</span>
        </Badge>
      </div>
    );
  }
  return <LabelRow names={names} />;
}

function LabelRow({ names }: { names: string[] }) {
  const row = useRef<HTMLDivElement>(null);
  const counters = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(names.length);

  useLayoutEffect(() => {
    const container = row.current;
    const samples = counters.current;
    if (!container || !samples) return;
    const badges = Array.from(container.querySelectorAll("[data-task-label]"));
    const measure = () => {
      const available = container.getBoundingClientRect().width;
      if (!available) return;
      const gap = parseFloat(getComputedStyle(container).columnGap) || 0;
      const widths = badges.map((badge) => badge.getBoundingClientRect().width);
      let used = widths.reduce((sum, width) => sum + width, 0) + gap * (badges.length - 1);
      let count = badges.length;
      // Try the full row first. Only reserve counter space once something overflows.
      if (used <= available) {
        setVisible(count);
        return;
      }
      while (count > 0) {
        count--;
        used -= widths[count] + gap;
        const counter = samples.children[badges.length - count >= 10 ? 1 : 0];
        if (used + gap + counter.getBoundingClientRect().width <= available) break;
      }
      setVisible(count);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(container);
    observer.observe(samples);
    badges.forEach((badge) => observer.observe(badge));
    return () => observer.disconnect();
  }, [names]);

  return (
    <div
      ref={row}
      role="group"
      aria-label="Task labels"
      className="relative mt-1 flex min-w-0 items-center gap-1 overflow-clip"
    >
      {names.map((name, index) => (
        <Badge
          key={name}
          data-task-label=""
          aria-hidden={index >= visible || undefined}
          className={index >= visible ? "invisible absolute left-0" : undefined}
          variant="outline"
        >
          {name}
        </Badge>
      ))}
      {/* Tabular numbers give each possible count the width of one of these two samples. */}
      <div ref={counters} className="invisible absolute left-0 flex w-max tabular-nums" aria-hidden="true">
        <Badge variant="outline">+0 more</Badge>
        <Badge variant="outline">+00 more</Badge>
      </div>
      {visible < names.length && <MoreLabels names={names.slice(visible)} />}
    </div>
  );
}

function MoreLabels({ names }: { names: string[] }) {
  return (
    <Popover.Root>
      <Badge
        variant="outline"
        className="pointer-events-auto cursor-pointer tabular-nums hover:bg-accent"
        render={
          <Popover.Trigger
            openOnHover
            delay={150}
            onPointerDown={(event) => event.stopPropagation()}
            onClick={(event) => event.stopPropagation()}
          />
        }
      >
        +{names.length} more
      </Badge>
      <Popover.Portal>
        <Popover.Positioner side="top" sideOffset={5} className="z-50">
          <Popover.Popup
            aria-label="More labels"
            className="max-h-[min(18rem,var(--available-height))] max-w-[min(18rem,var(--available-width))] overflow-y-auto rounded-md border bg-popover px-3 py-2 text-xs text-popover-foreground shadow-md"
          >
            <ul className="space-y-1">
              {names.map((name) => (
                <li key={name} className="wrap-anywhere">
                  {name}
                </li>
              ))}
            </ul>
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  );
}
