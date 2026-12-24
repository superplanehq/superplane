import type { ReactNode } from "react";
import { ChartNoAxesColumn } from "lucide-react";
import { Badge } from "@/components/reui/badge";
import { cn } from "@/lib/utils";
import { useFactoriesLayout } from "../../layout/factoriesLayoutContext";
import { WorkspacePageHeader } from "../../layout/WorkspacePageHeader";
import { factoryCardClassName } from "../factoryPageLayoutStyles";
import { MetricsChips, MetricsNavigation } from "./MetricsNavigation";
import { dateLabel } from "./metricsReport";
import type { Navigation } from "./useMetricsNavigation";

export function MetricsLayout({
  navigation,
  sample,
  children,
}: {
  navigation: Navigation;
  sample?: boolean;
  children: ReactNode;
}) {
  const { factory } = useFactoriesLayout();
  const { start, end } = navigation.report;
  return (
    <div className="mx-auto w-full max-w-[1220px] px-4 pt-6 pb-12 text-foreground sm:px-7 lg:px-10 lg:pt-9">
      <WorkspacePageHeader
        title="Metrics"
        leading={
          sample ? (
            <Badge variant="outline" className="font-normal text-muted-foreground">
              Sample data
            </Badge>
          ) : undefined
        }
        className="mx-0 max-w-none px-0 pt-0 pb-5 [&_.workspace-page-title]:font-semibold max-lg:[&>div:first-child]:flex-col max-lg:[&>div:first-child>div]:max-w-full"
        subtitle={
          <span className="text-[13px]">
            {!navigation.view && "Spend · "}
            {factory?.name} · {dateLabel(start)} – {dateLabel(end, true)} UTC
          </span>
        }
        actions={<MetricsNavigation navigation={navigation} />}
        belowRow={<MetricsChips navigation={navigation} />}
      />
      <div className="space-y-4">{children}</div>
    </div>
  );
}

export function MetricsComparison({ start, end }: { start: string; end: string }) {
  return (
    <p className="text-xs text-muted-foreground">
      Changes compare with {dateLabel(start)} – {dateLabel(end, true)}.
    </p>
  );
}

export function EmptyMetrics() {
  return (
    <section className={cn(factoryCardClassName, "flex flex-col items-center gap-2 px-6 py-24 text-center")}>
      <ChartNoAxesColumn className="mb-2 size-6 text-muted-foreground" />
      <h2 className="text-base font-semibold">No activity in this period</h2>
      <p className="text-sm text-muted-foreground">
        No tasks or runs matched this selection. Try another date range or clear the filters.
      </p>
    </section>
  );
}
