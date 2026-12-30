import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";
import { ChartColumn, Cpu, Home } from "lucide-react";
import type { LucideIcon } from "lucide-react";
import { Link, useLocation } from "react-router";
import { factoryAgentPath, factoryHomePath, factoryMetricsPath } from "../lib/factoryPagePaths";
import { factoriesRailControlClassName, isAgentPath, isBoardPath, isMetricsPath } from "./factoriesRail";

interface FactoriesSidebarNavProps {
  organizationId: string;
  factoryKey: string;
  /** Public board keeps the home icon and hides Agent. */
  showAgent?: boolean;
  showMetrics?: boolean;
}

function railLinkClassName(isCurrent: boolean) {
  return cn(factoriesRailControlClassName, isCurrent && "bg-sidebar-accent text-foreground");
}

function RailNavLink({
  to,
  label,
  Icon,
  testId,
  isCurrent,
}: {
  to: string;
  label: string;
  Icon: LucideIcon;
  testId: string;
  isCurrent: boolean;
}) {
  return (
    <Tooltip delayDuration={350}>
      <TooltipTrigger asChild>
        <Link
          to={to}
          aria-label={label}
          aria-current={isCurrent ? "page" : undefined}
          data-testid={testId}
          className={railLinkClassName(isCurrent)}
        >
          <Icon className="size-3.5" aria-hidden />
        </Link>
      </TooltipTrigger>
      <TooltipContent side="right" sideOffset={6}>
        {label}
      </TooltipContent>
    </Tooltip>
  );
}

/**
 * Workspace navigation below the workspace switcher.
 * Workspace settings open from the workspace switcher.
 */
export function FactoriesSidebarNav({
  organizationId,
  factoryKey,
  showAgent = false,
  showMetrics = false,
}: FactoriesSidebarNavProps) {
  const { pathname } = useLocation();
  const boardHref = factoryHomePath(organizationId, factoryKey);
  const agentHref = factoryAgentPath(organizationId, factoryKey);

  return (
    <nav className="flex flex-col items-center gap-1 px-1.5" aria-label="Workspace" data-testid="factories-sidebar-nav">
      <RailNavLink
        to={boardHref}
        label="Board"
        Icon={Home}
        testId="factories-nav-board"
        isCurrent={isBoardPath(pathname)}
      />
      {showAgent ? (
        <RailNavLink
          to={agentHref}
          label="Agent"
          Icon={Cpu}
          testId="factories-nav-agent"
          isCurrent={isAgentPath(pathname)}
        />
      ) : null}
      {showMetrics ? (
        <RailNavLink
          to={factoryMetricsPath(organizationId, factoryKey)}
          label="Metrics"
          Icon={ChartColumn}
          testId="factories-nav-metrics"
          isCurrent={isMetricsPath(pathname)}
        />
      ) : null}
    </nav>
  );
}
