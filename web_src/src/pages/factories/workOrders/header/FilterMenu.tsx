import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuPortal,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/ui/dropdownMenu";
import { Check, Funnel } from "lucide-react";
import type { TaskLabelCatalog, WorkOrderFilterDimension, WorkOrderListState } from "../../lib/useWorkOrderListState";
import {
  buildLabelFilterOptions,
  buildStatusFilterOptions,
  type WorkOrderFilterOption,
} from "../../lib/workOrderFilterOptions";
import { countWorkOrderFilters, visibleWorkOrderFilters } from "../../lib/workOrderListModel";
import { MENU_ITEM_CLASSNAME, MENU_LABEL_CLASSNAME } from "./menuStyles";

interface FilterMenuProps {
  state: WorkOrderListState;
  /** Omit on a line board: the page is already scoped to one line. */
  lineOptions?: WorkOrderFilterOption[];
  sourceOptions: WorkOrderFilterOption[];
  assigneeOptions: WorkOrderFilterOption[];
  /** When false, hide Mergeable so the menu matches the card pill. */
  showPullRequestMerge?: boolean;
  triggerLabel?: string;
  triggerClassName?: string;
}

/** Filter trigger plus one submenu per dimension. Selections are additive. */
export function FilterMenu({
  state,
  lineOptions,
  sourceOptions,
  assigneeOptions,
  showPullRequestMerge = false,
  triggerLabel,
  triggerClassName,
}: FilterMenuProps) {
  const visibleFilters = visibleWorkOrderFilters(state.filters, showPullRequestMerge);
  const filterCount = countWorkOrderFilters(visibleFilters) - (lineOptions ? 0 : visibleFilters.lineIds.length);
  return (
    <DropdownMenu open={state.filterMenuOpen} onOpenChange={state.setFilterMenuOpen}>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          variant={triggerLabel ? "outline" : "ghost"}
          size={triggerLabel ? "default" : "icon"}
          aria-label="Filter"
          className={cn(
            "relative shrink-0 text-muted-foreground",
            triggerLabel ? "h-11 gap-2 px-3" : "size-8",
            triggerClassName,
          )}
          data-testid="work-orders-filter-trigger"
        >
          <Funnel className={triggerLabel ? "size-4" : "size-3.5"} aria-hidden />
          {triggerLabel}
          {filterCount > 0 ? (
            <span className="absolute -top-0.5 -right-0.5 flex size-3.5 items-center justify-center rounded-full bg-accent text-[9px] font-medium text-foreground">
              {filterCount}
            </span>
          ) : null}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-52">
        <DropdownMenuLabel className={MENU_LABEL_CLASSNAME}>Add filter</DropdownMenuLabel>

        <FilterSubMenu
          label="Status"
          resetLabel="Any status"
          dimension="statuses"
          state={state}
          options={buildStatusFilterOptions()}
        />

        {state.taskLabels && <TaskLabelSubMenu state={state} catalog={state.taskLabels} />}

        <FilterSubMenu
          label={state.taskLabels ? "Pull request" : "Label"}
          resetLabel={state.taskLabels ? "Any pull request" : "Any label"}
          dimension="labels"
          state={state}
          options={buildLabelFilterOptions(showPullRequestMerge)}
        />

        {lineOptions ? (
          <FilterSubMenu
            label="Line"
            resetLabel="Any line"
            dimension="lineIds"
            state={state}
            options={lineOptions}
            emptyLabel="No lines yet"
          />
        ) : null}

        <FilterSubMenu
          label="Source"
          resetLabel="Any source"
          dimension="sourceIds"
          state={state}
          options={sourceOptions}
        />

        <FilterSubMenu
          label="Owner"
          resetLabel="Anyone"
          dimension="assigneeIds"
          state={state}
          options={assigneeOptions}
        />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function TaskLabelSubMenu({ state, catalog }: { state: WorkOrderListState; catalog: TaskLabelCatalog }) {
  const selected = state.filters.taskLabelIds;
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger className={MENU_ITEM_CLASSNAME} data-testid="work-orders-filter-taskLabelIds">
        <span className="flex-1">Labels</span>
      </DropdownMenuSubTrigger>
      <DropdownMenuPortal>
        <DropdownMenuSubContent className="max-h-[min(21rem,var(--radix-dropdown-menu-content-available-height))] w-56 overflow-y-auto">
          <DropdownMenuLabel className={MENU_LABEL_CLASSNAME}>Matches any selected label</DropdownMenuLabel>
          {selected.length > 0 && (
            <DropdownMenuItem
              className={MENU_ITEM_CLASSNAME}
              onSelect={() => state.clearFilterDimension("taskLabelIds")}
            >
              Clear label filter
            </DropdownMenuItem>
          )}
          {catalog.isError ? (
            <DropdownMenuItem
              className={MENU_ITEM_CLASSNAME}
              onSelect={(event) => {
                event.preventDefault();
                void catalog.refetch();
              }}
            >
              Retry loading labels
            </DropdownMenuItem>
          ) : !catalog.data?.length ? (
            <DropdownMenuItem disabled className={MENU_ITEM_CLASSNAME}>
              {catalog.isLoading ? "Loading labels…" : "No labels yet"}
            </DropdownMenuItem>
          ) : null}
          {catalog.data?.map(
            ({ id, name }) =>
              id &&
              name && (
                <DropdownMenuCheckboxItem
                  key={id}
                  className="text-xs"
                  checked={selected.includes(id)}
                  onSelect={(event) => event.preventDefault()}
                  onCheckedChange={() => state.toggleFilter("taskLabelIds", id)}
                  data-testid={`work-orders-filter-taskLabelIds-${id}`}
                >
                  <span className="truncate" title={name}>
                    {name}
                  </span>
                </DropdownMenuCheckboxItem>
              ),
          )}
        </DropdownMenuSubContent>
      </DropdownMenuPortal>
    </DropdownMenuSub>
  );
}

interface FilterSubMenuProps {
  label: string;
  resetLabel: string;
  dimension: WorkOrderFilterDimension;
  state: WorkOrderListState;
  options: WorkOrderFilterOption[];
  emptyLabel?: string;
}

function FilterSubMenu({ label, resetLabel, dimension, state, options, emptyLabel }: FilterSubMenuProps) {
  const selected: readonly string[] = state.filters[dimension];
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger className={MENU_ITEM_CLASSNAME} data-testid={`work-orders-filter-${dimension}`}>
        <span className="flex-1">{label}</span>
      </DropdownMenuSubTrigger>
      <DropdownMenuPortal>
        <DropdownMenuSubContent className="w-48">
          <DropdownMenuItem
            className={MENU_ITEM_CLASSNAME}
            onSelect={(event) => {
              event.preventDefault();
              state.clearFilterDimension(dimension);
            }}
          >
            <span className="flex-1">{resetLabel}</span>
            {selected.length === 0 ? <Check className="size-3.5" aria-hidden /> : null}
          </DropdownMenuItem>

          {options.length === 0 ? (
            <div className="px-2 py-1.5 text-[12px] text-muted-foreground">{emptyLabel ?? "Nothing to filter"}</div>
          ) : null}

          {options.map((option) => (
            <DropdownMenuItem
              key={option.value}
              className={MENU_ITEM_CLASSNAME}
              data-testid={`work-orders-filter-${dimension}-${option.value}`}
              onSelect={(event) => {
                event.preventDefault();
                state.toggleFilter(dimension, option.value);
              }}
            >
              {option.dot ? <span className={cn("size-1.5 rounded-full", option.dot)} aria-hidden /> : null}
              <span className="flex-1 truncate">{option.label}</span>
              {selected.includes(option.value) ? <Check className="size-3.5" aria-hidden /> : null}
            </DropdownMenuItem>
          ))}
        </DropdownMenuSubContent>
      </DropdownMenuPortal>
    </DropdownMenuSub>
  );
}
