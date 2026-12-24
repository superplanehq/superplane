import { ChevronDown, Funnel, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { useIsMobile } from "@/hooks/use-mobile";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuPortal,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/ui/dropdownMenu";
import { UNASSIGNED_FILTER_VALUE } from "../../lib/workOrderListModel";
import { ScopePills } from "../../workOrders/header/ScopePills";
import { MENU_ITEM_CLASSNAME, MENU_LABEL_CLASSNAME } from "../../workOrders/header/menuStyles";
import { MetricsDateRange } from "./MetricsDateRange";
import { views, type Filter, type Navigation } from "./useMetricsNavigation";

function ViewControl({ view, update }: Required<Pick<Navigation, "view" | "update">>) {
  const changeView = (id: string) => update({ view: [id] });
  if (!useIsMobile()) {
    return <ScopePills value={view.id} onChange={changeView} options={views} testIdPrefix="metrics-view" />;
  }
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="outline" size="sm" className="rounded-full">
          {view.label}
          <ChevronDown className="size-3.5" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start">
        <DropdownMenuRadioGroup value={view.id} onValueChange={changeView}>
          {views.map((item) => (
            <DropdownMenuRadioItem key={item.id} value={item.id}>
              {item.label}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function FilterGroup({ filter, update }: { filter: Filter; update: Navigation["update"] }) {
  const { key, title, options, selected } = filter;
  const items = (
    <>
      <DropdownMenuLabel className={MENU_LABEL_CLASSNAME}>Matches any selected {key}</DropdownMenuLabel>
      {selected.length > 0 && (
        <DropdownMenuItem className={MENU_ITEM_CLASSNAME} onSelect={() => update({ [key]: [] })}>
          Clear {key} filter
        </DropdownMenuItem>
      )}
      {options.map(({ value, label }) => (
        <DropdownMenuCheckboxItem
          key={value}
          className="text-xs"
          checked={selected.includes(value)}
          onSelect={(event) => event.preventDefault()}
          onCheckedChange={(checked) =>
            update({ [key]: checked ? [...selected, value] : selected.filter((item) => item !== value) })
          }
        >
          <span className="truncate" title={label}>
            {label}
          </span>
        </DropdownMenuCheckboxItem>
      ))}
    </>
  );
  if (useIsMobile()) return items;
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger className={MENU_ITEM_CLASSNAME}>
        <span className="flex-1">{title}</span>
        {selected.length > 0 && (
          <span aria-hidden className="mr-2 text-xs text-muted-foreground">
            {selected.length}
          </span>
        )}
      </DropdownMenuSubTrigger>
      <DropdownMenuPortal>
        <DropdownMenuSubContent className="max-h-[min(21rem,var(--radix-dropdown-menu-content-available-height))] w-56 overflow-y-auto">
          {items}
        </DropdownMenuSubContent>
      </DropdownMenuPortal>
    </DropdownMenuSub>
  );
}

export function MetricsNavigation({ navigation }: { navigation: Navigation }) {
  const { filters, update, asOf, report } = navigation;
  const available = filters.filter((filter) => filter.options.length);
  const count = filters.reduce((sum, filter) => sum + filter.selected.length, 0);
  return (
    <div className="flex flex-wrap items-center gap-2">
      {navigation.view && <ViewControl view={navigation.view} update={update} />}
      {available.length > 0 && (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon"
              aria-label="Filter"
              title="Filter"
              className="relative size-8 shrink-0 text-muted-foreground"
            >
              <Funnel className="size-3.5" aria-hidden />
              {count > 0 && (
                <span className="absolute -top-0.5 -right-0.5 flex size-3.5 items-center justify-center rounded-full bg-accent text-[9px] font-medium text-foreground">
                  {count}
                </span>
              )}
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent
            align="end"
            className="max-h-[min(28rem,var(--radix-dropdown-menu-content-available-height))] w-52 overflow-y-auto"
          >
            <DropdownMenuLabel className={`hidden md:block ${MENU_LABEL_CLASSNAME}`}>Add filter</DropdownMenuLabel>
            {available.map((filter) => (
              <FilterGroup key={filter.key} filter={filter} update={update} />
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      <MetricsDateRange
        asOf={asOf}
        maxDays={navigation.maxDays}
        start={report.start}
        end={report.end}
        onChange={(from, to) => update({ from: [from], to: [to] })}
      />
    </div>
  );
}

const chipTitles = { label: "Label", automation: "Automation", owner: "Owner" };

export function MetricsChips({ navigation }: { navigation: Navigation }) {
  const { filters, update } = navigation;
  const active = filters.flatMap((group) =>
    group.options
      .filter(({ value }) => group.selected.includes(value))
      .map(({ value, label }) => ({
        group,
        value,
        label:
          group.key === "owner" && value === UNASSIGNED_FILTER_VALUE ? label : `${chipTitles[group.key]} · ${label}`,
      })),
  );
  if (!active.length) return null;
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      {active.map(({ group, value, label }) => (
        <span
          key={`${group.key}-${value}`}
          className="inline-flex h-7 max-w-full items-center gap-1 rounded-md border border-border bg-background px-2 text-[12px] text-foreground"
        >
          <span className="max-w-60 truncate" title={label}>
            {label}
          </span>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            className="size-4 rounded p-0.5 text-muted-foreground hover:text-foreground"
            aria-label={`Remove filter ${label}`}
            onClick={() => update({ [group.key]: group.selected.filter((item) => item !== value) })}
          >
            <X className="size-3" aria-hidden />
          </Button>
        </span>
      ))}
      <Button
        variant="ghost"
        size="xs"
        className="px-1.5 text-xs font-normal text-muted-foreground hover:text-foreground"
        onClick={() => update({ label: [], automation: [], owner: [] })}
      >
        Clear
      </Button>
      <span className="text-xs text-muted-foreground">
        {active.some(({ group }) => group.key !== "automation")
          ? "Only matching tasks and their linked runs and spend."
          : "Only selected runs and their linked tasks."}
      </span>
    </div>
  );
}
