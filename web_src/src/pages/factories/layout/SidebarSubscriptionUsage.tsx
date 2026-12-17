import { useEffect, useId, useRef, useState, type Dispatch, type ReactNode, type SetStateAction } from "react";
import { Link } from "react-router";

import type {
  FactoriesClaudeUsageWindow,
  FactoriesCodexUsageWindow,
  MeCodexUsageConnection,
  MeDescribeCursorUsageResponse,
} from "@/api-client";
import { Button } from "@/components/ui/button";
import { usePermissions } from "@/contexts/usePermissions";
import { useClaudeSubscriptionAccess } from "@/hooks/useClaudeSubscriptionAccess";
import { useCodexUsage } from "@/hooks/useCodexUsage";
import { useCursorStatus } from "@/hooks/useCursorConnection";
import { useCursorSubscriptionAccess } from "@/hooks/useCursorSubscriptionAccess";
import { useCursorUsage } from "@/hooks/useCursorUsage";
import { useIsSupportSession } from "@/hooks/useSupportSession";
import { useTimeHasPassed } from "@/hooks/useTimeHasPassed";
import {
  cursorUsageRows,
  formatTimeUntil,
  remainingPercent,
  standardWindowLabel,
  subscriptionUsageVisible,
  usageWindowStatus,
  windowDurationLabel,
} from "@/lib/subscriptionUsage";
import { cn } from "@/lib/utils";
import { Popover, PopoverContent, PopoverTrigger } from "@/ui/popover";
import { claudeConnectionReady, useClaudeConnection } from "../claude/useClaudeConnection";
import { factorySettingsSectionPath } from "../lib/factoryPagePaths";
import { codexSubscriptionReady, useFactoryCodexConnection } from "../pages/onboarding/useFactoryCodexConnection";
import { CursorPlan } from "../pages/settings/CursorUsageCard";
import { ClaudeSettingsIcon, CodexSettingsIcon, CursorSettingsIcon } from "../pages/settings/settingsServiceIcons";
import { factoriesRailControlClassName } from "./factoriesRail";
import { SidebarUsageRings, type UsageRingWindow } from "./SidebarUsageRings";

interface UsageRowData extends UsageRingWindow {
  key: string;
  label: string;
}

interface UsageGroup {
  key: string;
  title?: string;
  rows: UsageRowData[];
}

function claudeRows(windows: FactoriesClaudeUsageWindow[] | undefined): UsageRowData[] {
  return (windows ?? []).map((window, index) => {
    const standardLabel = standardWindowLabel({ id: window.id });
    return {
      key: `${window.id ?? "window"}-${index}`,
      label: standardLabel ?? (window.label || window.id || "Usage window"),
      standardLabel,
      usedPercent: window.usedPercent,
      resetsAt: window.resetsAt,
    };
  });
}

function codexWindowRow(key: string, window: FactoriesCodexUsageWindow, fallbackLabel: string): UsageRowData {
  const minutes = Number(window.windowDurationMins);
  const standardLabel = standardWindowLabel({ minutes });
  return {
    key,
    label: standardLabel ?? windowDurationLabel(minutes) ?? fallbackLabel,
    standardLabel,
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

function cursorGroups(usage: MeDescribeCursorUsageResponse): UsageGroup[] {
  const rows = cursorUsageRows(usage).map((row) => ({
    ...row,
    standardLabel: row.key === "plan" ? "Plan" : row.label,
  }));
  return rows.length ? [{ key: "cursor", rows }] : [];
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

type UsagePanelOpenReason = "hovered" | "focused" | "pinned";
type ActiveUsagePanel = { triggerId: string } & Partial<Record<UsagePanelOpenReason, boolean>>;

function UsageTrigger({
  name,
  icon,
  settingsPath,
  groups,
  children,
  loading = false,
  activePanel,
  setActivePanel,
}: {
  name: string;
  icon: ReactNode;
  settingsPath: string;
  groups: UsageGroup[];
  children?: ReactNode;
  loading?: boolean;
  activePanel: ActiveUsagePanel | null;
  setActivePanel: Dispatch<SetStateAction<ActiveUsagePanel | null>>;
}) {
  const triggerId = useId();
  const descriptionId = `${triggerId}-usage`;
  const interaction = activePanel?.triggerId === triggerId ? activePanel : null;
  const [container, setContainer] = useState<HTMLDivElement | null>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const closeTimer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const restoringFocus = useRef(false);

  useEffect(() => () => clearTimeout(closeTimer.current), []);

  const setOpenReason = (reason: UsagePanelOpenReason, isActive: boolean) => {
    setActivePanel((current) => {
      if (current?.triggerId === triggerId) {
        const next = { ...current, [reason]: isActive };
        return next.hovered || next.focused || next.pinned ? next : null;
      }
      return isActive ? { triggerId, [reason]: true } : current;
    });
  };

  const hoverStart = () => {
    clearTimeout(closeTimer.current);
    setOpenReason("hovered", true);
  };
  const hoverEnd = () => {
    clearTimeout(closeTimer.current);
    closeTimer.current = setTimeout(() => setOpenReason("hovered", false), CLOSE_DELAY_MS);
  };

  const closeAll = () => {
    clearTimeout(closeTimer.current);
    setActivePanel((current) => (current?.triggerId === triggerId ? null : current));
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
        setOpenReason("focused", false);
      }}
    >
      <Popover
        open={interaction !== null}
        onOpenChange={(next) => {
          if (!next) closeAll();
        }}
      >
        <PopoverTrigger asChild>
          <Button
            ref={trigger}
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={name}
            aria-describedby={descriptionId}
            className={cn(
              factoriesRailControlClassName,
              "relative size-9 hover:bg-transparent dark:hover:bg-transparent",
            )}
            onClick={(event) => {
              event.preventDefault();
              setOpenReason("pinned", !interaction?.pinned);
            }}
            onFocus={() => {
              if (!restoringFocus.current) setOpenReason("focused", true);
            }}
          >
            {icon}
            <SidebarUsageRings
              descriptionId={descriptionId}
              windows={groups.flatMap((group) => group.rows)}
              fallbackStatus={loading ? "Loading usage…" : "Usage unavailable"}
            />
          </Button>
        </PopoverTrigger>
        <PopoverContent
          side="right"
          align="end"
          sideOffset={8}
          container={container}
          aria-label="Usage"
          onOpenAutoFocus={(event) => event.preventDefault()}
          // Switching panels by hover must leave keyboard focus alone.
          onCloseAutoFocus={(event) => event.preventDefault()}
          onEscapeKeyDown={() => {
            restoringFocus.current = true;
            trigger.current?.focus();
            restoringFocus.current = false;
          }}
          className="w-64 space-y-3 p-3 data-[state=closed]:hidden"
        >
          <p className="text-[13px] font-semibold">Usage</p>
          {children ?? <UsagePanelBody groups={groups} loading={loading} />}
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
  cursorUsage?: MeDescribeCursorUsageResponse & {
    loading?: boolean;
    refresh?: () => void;
    refreshNotice?: string;
  };
}

/** The icons and panels, without data loading. */
export function SubscriptionUsageIcons({
  organizationId,
  factoryKey,
  claudeUsage,
  codexUsage,
  cursorUsage,
}: SubscriptionUsageIconsProps) {
  const [activePanel, setActivePanel] = useState<ActiveUsagePanel | null>(null);
  if (!claudeUsage && !codexUsage && !cursorUsage) return null;
  const claudeWindows = claudeRows(claudeUsage);

  return (
    <div className="mb-1 flex flex-col items-center gap-1.5" data-testid="sidebar-subscription-usage">
      {claudeUsage ? (
        <UsageTrigger
          name="Claude usage"
          icon={<ClaudeSettingsIcon className="size-4" />}
          settingsPath={factorySettingsSectionPath(organizationId, factoryKey, "account", "claude-code")}
          activePanel={activePanel}
          setActivePanel={setActivePanel}
          groups={claudeWindows.length ? [{ key: "claude", rows: claudeWindows }] : []}
        />
      ) : null}
      {codexUsage ? (
        <UsageTrigger
          name="ChatGPT usage"
          icon={<CodexSettingsIcon className="size-4" />}
          settingsPath={factorySettingsSectionPath(organizationId, factoryKey, "account", "codex-usage")}
          activePanel={activePanel}
          setActivePanel={setActivePanel}
          groups={codexGroups(codexUsage.connections)}
          loading={codexUsage.loading}
        />
      ) : null}
      {cursorUsage ? (
        <UsageTrigger
          name="Grok Build usage"
          icon={<CursorSettingsIcon className="size-4" />}
          settingsPath={factorySettingsSectionPath(organizationId, factoryKey, "account", "cursor")}
          activePanel={activePanel}
          setActivePanel={setActivePanel}
          groups={cursorGroups(cursorUsage)}
          loading={cursorUsage.loading}
        >
          <SidebarCursorPlan usage={cursorUsage} />
        </UsageTrigger>
      ) : null}
    </div>
  );
}

function SidebarCursorPlan({ usage }: { usage: NonNullable<SubscriptionUsageIconsProps["cursorUsage"]> }) {
  const expired = useTimeHasPassed(usage.planPeriodEnd);
  return (
    <>
      <CursorPlan usage={usage} />
      {(!usage.planPeriodEnd || expired || !cursorUsageRows(usage).length) && usage.refresh && (
        <>
          {usage.loading || usage.refreshNotice ? (
            <p role="status" className="text-xs text-muted-foreground">
              {usage.loading ? "Refreshing usage…" : usage.refreshNotice}
            </p>
          ) : null}
          <Button variant="outline" size="sm" disabled={usage.loading} onClick={usage.refresh}>
            Refresh usage
          </Button>
        </>
      )}
    </>
  );
}

function useSidebarCursorUsage(organizationId: string) {
  const { currentUserId = "" } = usePermissions();
  const access = useCursorSubscriptionAccess(organizationId);
  const supportSession = useIsSupportSession();
  const enabled = access.enabled === true && !supportSession && Boolean(currentUserId);
  const status = useCursorStatus(organizationId, currentUserId, enabled, "navigation");
  const visible = enabled && subscriptionUsageVisible(status, status.data?.status === "ready");
  const connection = visible ? status.data : undefined;
  const usage = useCursorUsage(organizationId, currentUserId, connection, false);
  const scope = connection
    ? JSON.stringify([organizationId, currentUserId, connection.credentialRevision, connection.credentialExpiresAt])
    : undefined;
  const [attempt, setAttempt] = useState<{ scope: string; loading: boolean; notice?: string }>();
  if (attempt && attempt.scope !== scope) setAttempt(undefined);
  const currentAttempt = attempt?.scope === scope ? attempt : undefined;
  const refresh = async () => {
    if (!scope || currentAttempt?.loading) return;
    const started = { scope, loading: true };
    setAttempt(started);
    const notice = cursorRefreshNotice(await usage.refetch({ cancelRefetch: false }));
    setAttempt((current) => (current === started ? { scope, loading: false, notice } : current));
  };
  if (!connection) return undefined;
  return {
    ...connection.usage,
    loading: currentAttempt?.loading,
    refresh,
    refreshNotice: currentAttempt?.notice,
  };
}

function cursorRefreshNotice(usage: ReturnType<typeof useCursorUsage>) {
  if (usage.isError) return "SuperPlane could not refresh usage. Try again.";
  if (usage.isSuccess && (!usage.data.planPeriodEnd || !cursorUsageRows(usage.data).length)) {
    return "Grok Build did not return plan usage. Try again later.";
  }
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
  const cursorUsage = useSidebarCursorUsage(organizationId);

  return (
    <SubscriptionUsageIcons
      organizationId={organizationId}
      factoryKey={factoryKey}
      claudeUsage={claudeVisible ? (claude.query.data?.usage ?? []) : undefined}
      codexUsage={codexVisible ? { connections: codexUsage.data ?? [], loading: codexUsage.isPending } : undefined}
      cursorUsage={cursorUsage}
    />
  );
}
