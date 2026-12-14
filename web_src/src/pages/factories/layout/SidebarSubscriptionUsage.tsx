import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { Link } from "react-router";

import type { FactoriesClaudeUsageWindow, FactoriesCodexUsageWindow, MeCodexUsageConnection } from "@/api-client";
import { Button } from "@/components/ui/button";
import { useClaudeSubscriptionAccess } from "@/hooks/useClaudeSubscriptionAccess";
import { useCodexUsage } from "@/hooks/useCodexUsage";
import { useTimeHasPassed } from "@/hooks/useTimeHasPassed";
import {
  formatTimeUntil,
  remainingPercent,
  standardWindowLabel,
  usageWindowStatus,
  windowDurationLabel,
} from "@/lib/subscriptionUsage";
import { Popover, PopoverContent, PopoverTrigger } from "@/ui/popover";
import { claudeConnectionReady, useClaudeConnection } from "../claude/useClaudeConnection";
import { factorySettingsSectionPath } from "../lib/factoryPagePaths";
import { codexSubscriptionReady, useFactoryCodexConnection } from "../pages/onboarding/useFactoryCodexConnection";
import { ClaudeSettingsIcon, CodexSettingsIcon } from "../pages/settings/settingsServiceIcons";
import { factoriesRailControlClassName } from "./factoriesRail";

interface UsageRowData {
  key: string;
  label: string;
  usedPercent?: number;
  resetsAt?: string;
}

interface UsageGroup {
  key: string;
  title?: string;
  rows: UsageRowData[];
}

/**
 * The icon shows only for a connection that loaded without error and is ready.
 * Unknown, loading, failed, pending, reconnect, ineligible, and held connections hide it.
 */
export function subscriptionUsageVisible(
  query: { isSuccess: boolean; isError: boolean },
  connectionReady: boolean,
): boolean {
  return query.isSuccess && !query.isError && connectionReady;
}

function claudeRows(windows: FactoriesClaudeUsageWindow[] | undefined): UsageRowData[] {
  return (windows ?? []).map((window, index) => ({
    key: `${window.id ?? "window"}-${index}`,
    label: standardWindowLabel({ id: window.id }) ?? (window.label || window.id || "Usage window"),
    usedPercent: window.usedPercent,
    resetsAt: window.resetsAt,
  }));
}

function codexWindowRow(key: string, window: FactoriesCodexUsageWindow, fallbackLabel: string): UsageRowData {
  const minutes = Number(window.windowDurationMins);
  return {
    key,
    label: standardWindowLabel({ minutes }) ?? windowDurationLabel(minutes) ?? fallbackLabel,
    usedPercent: window.usedPercent,
    resetsAt: window.resetsAt,
  };
}

function codexGroups(connections: MeCodexUsageConnection[] | undefined): UsageGroup[] {
  const ready = (connections ?? []).filter((connection) => connection.status === "ready");
  const groups = ready.map((connection, index) => {
    const id = connection.id ?? String(index);
    const limits = connection.limits ?? [];
    const multipleLimits = limits.filter((limit) => limit.primary || limit.secondary).length > 1;
    const rows = limits.flatMap((limit, limitIndex) => {
      const prefix = `${id}-${limit.limitId ?? limitIndex}`;
      const limitName = limit.limitName || limit.limitId || "Codex";
      return [
        limit.primary ? codexWindowRow(`${prefix}-primary`, limit.primary, "Primary window") : undefined,
        limit.secondary ? codexWindowRow(`${prefix}-secondary`, limit.secondary, "Secondary window") : undefined,
      ]
        .filter((row): row is UsageRowData => row !== undefined)
        .map((row) => (multipleLimits ? { ...row, label: `${limitName} · ${row.label}` } : row));
    });
    return { key: id, title: connection.accountLabel || "ChatGPT subscription", rows };
  });
  const withRows = groups.filter((group) => group.rows.length > 0);
  if (withRows.length === 1) {
    return [{ ...withRows[0], title: undefined }];
  }
  return withRows;
}

function UsageRow({ row }: { row: UsageRowData }) {
  const expired = useTimeHasPassed(row.resetsAt);
  const [, setMinute] = useState(0);
  useEffect(() => {
    const timer = setInterval(() => setMinute((value) => value + 1), 60_000);
    return () => clearInterval(timer);
  }, []);
  const remaining = remainingPercent(row.usedPercent);
  const rounded = remaining === undefined ? undefined : Math.round(remaining);
  const timeUntil = expired ? undefined : formatTimeUntil(row.resetsAt);
  return (
    <li className="space-y-1" data-testid="subscription-usage-row">
      <div className="flex items-baseline justify-between gap-3 text-[13px]">
        <span>{row.label}</span>
        <span className="font-medium">{usageWindowStatus(expired, rounded)}</span>
      </div>
      <div className="h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden="true">
        <div className="h-full rounded-full bg-primary" style={{ width: `${expired ? 0 : (rounded ?? 0)}%` }} />
      </div>
      {timeUntil ? <p className="text-[12px] text-muted-foreground">Resets in {timeUntil}</p> : null}
    </li>
  );
}

function UsagePanelBody({ groups, loading }: { groups: UsageGroup[]; loading: boolean }) {
  if (groups.length === 0) {
    return <p className="text-[13px] text-muted-foreground">{loading ? "Loading usage…" : "Usage unavailable"}</p>;
  }
  return (
    <div className="space-y-3">
      {groups.map((group) => (
        <div key={group.key} className="space-y-2">
          {group.title ? <p className="text-[12px] font-medium text-muted-foreground">{group.title}</p> : null}
          <ul className="space-y-3">
            {group.rows.map((row) => (
              <UsageRow key={row.key} row={row} />
            ))}
          </ul>
        </div>
      ))}
    </div>
  );
}

const CLOSE_DELAY_MS = 120;

function UsageTrigger({
  name,
  icon,
  settingsPath,
  children,
}: {
  name: string;
  icon: ReactNode;
  settingsPath: string;
  children: ReactNode;
}) {
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  const [pinned, setPinned] = useState(false);
  const [container, setContainer] = useState<HTMLDivElement | null>(null);
  const closeTimer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const skipNextFocus = useRef(false);

  const hoverStart = useCallback(() => {
    clearTimeout(closeTimer.current);
    skipNextFocus.current = false;
    setHovered(true);
  }, []);
  const hoverEnd = useCallback(() => {
    clearTimeout(closeTimer.current);
    closeTimer.current = setTimeout(() => setHovered(false), CLOSE_DELAY_MS);
  }, []);

  const closeAll = () => {
    clearTimeout(closeTimer.current);
    setHovered(false);
    setFocused(false);
    setPinned(false);
  };

  return (
    <div
      ref={setContainer}
      className="relative flex"
      onPointerEnter={hoverStart}
      onPointerLeave={hoverEnd}
      onBlur={(event) => {
        // Keep the panel open while focus moves between the trigger and the panel.
        if (event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget)) return;
        skipNextFocus.current = false;
        setFocused(false);
      }}
    >
      <Popover
        open={hovered || focused || pinned}
        onOpenChange={(next) => {
          if (!next) closeAll();
        }}
      >
        <PopoverTrigger asChild>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={name}
            className={factoriesRailControlClassName}
            onClick={(event) => {
              event.preventDefault();
              setPinned((current) => !current);
            }}
            onFocus={() => {
              if (skipNextFocus.current) {
                skipNextFocus.current = false;
                return;
              }
              setFocused(true);
            }}
          >
            {icon}
          </Button>
        </PopoverTrigger>
        <PopoverContent
          side="right"
          align="end"
          sideOffset={8}
          container={container}
          aria-label="Usage"
          onOpenAutoFocus={(event) => event.preventDefault()}
          onEscapeKeyDown={() => {
            skipNextFocus.current = true;
          }}
          className="w-64 space-y-3 p-3"
        >
          <p className="text-[13px] font-semibold">Usage</p>
          {children}
          <Link to={settingsPath} className="block text-[12px] text-muted-foreground underline hover:text-foreground">
            {name.replace(" usage", "")} settings
          </Link>
        </PopoverContent>
      </Popover>
    </div>
  );
}

interface SubscriptionUsageIconsProps {
  organizationId: string;
  factoryKey: string;
  /** Claude usage windows. Undefined hides the Claude icon. */
  claudeUsage?: FactoriesClaudeUsageWindow[];
  /** Saved Codex usage. Undefined hides the ChatGPT icon. */
  codexUsage?: { connections: MeCodexUsageConnection[]; loading?: boolean };
}

/** The icons and panels, without data loading. */
export function SubscriptionUsageIcons({
  organizationId,
  factoryKey,
  claudeUsage,
  codexUsage,
}: SubscriptionUsageIconsProps) {
  if (!claudeUsage && !codexUsage) return null;
  const claudeGroups = [{ key: "claude", rows: claudeRows(claudeUsage) }].filter((group) => group.rows.length > 0);

  return (
    <div className="mb-1 flex flex-col items-center gap-1" data-testid="sidebar-subscription-usage">
      {claudeUsage ? (
        <UsageTrigger
          name="Claude usage"
          icon={<ClaudeSettingsIcon className="size-4" />}
          settingsPath={factorySettingsSectionPath(organizationId, factoryKey, "account", "claude-code")}
        >
          <UsagePanelBody groups={claudeGroups} loading={false} />
        </UsageTrigger>
      ) : null}
      {codexUsage ? (
        <UsageTrigger
          name="ChatGPT usage"
          icon={<CodexSettingsIcon className="size-4" />}
          settingsPath={factorySettingsSectionPath(organizationId, factoryKey, "account", "codex-usage")}
        >
          <UsagePanelBody groups={codexGroups(codexUsage.connections)} loading={codexUsage.loading === true} />
        </UsageTrigger>
      ) : null}
    </div>
  );
}

/**
 * Usage icons above the account menu. Each icon shows for a ready personal
 * subscription connection and opens a panel with the saved usage windows.
 */
export function SidebarSubscriptionUsage({
  organizationId,
  factoryId,
  factoryKey,
}: {
  organizationId: string;
  factoryId: string;
  factoryKey: string;
}) {
  const claudeAccess = useClaudeSubscriptionAccess(organizationId);
  const claude = useClaudeConnection(organizationId, claudeAccess.enabled === true);
  const claudeVisible =
    claudeAccess.enabled === true && subscriptionUsageVisible(claude.query, claudeConnectionReady(claude.query.data));

  const codex = useFactoryCodexConnection(organizationId, factoryId, true, false);
  const codexConnection = codex.query.data;
  const codexVisible = subscriptionUsageVisible(
    codex.query,
    codexSubscriptionReady(codexConnection) && codexConnection?.eligible !== false,
  );
  const codexUsage = useCodexUsage(organizationId, codexVisible);

  return (
    <SubscriptionUsageIcons
      organizationId={organizationId}
      factoryKey={factoryKey}
      claudeUsage={claudeVisible ? (claude.query.data?.usage ?? []) : undefined}
      codexUsage={codexVisible ? { connections: codexUsage.data ?? [], loading: codexUsage.isPending } : undefined}
    />
  );
}
