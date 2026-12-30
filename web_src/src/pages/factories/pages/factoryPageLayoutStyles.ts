import { cn } from "@/lib/utils";

const contentColumn = "mx-auto w-full max-w-[var(--workspace-content-max-width)]";

/**
 * Shell for the workspace page header: gutter, max width, vertical rhythm.
 * `WorkspacePageHeader` builds on this. Only reach for the class directly
 * when you cannot use the component (very rare — most pages should not).
 *
 * The header paints no background of its own, so it keeps the color of the
 * page behind it. Settings pages use a gray canvas.
 */
export const factoryContentHeaderClassName = cn(
  "px-[var(--workspace-page-gutter)] pt-10 pb-6",
  contentColumn,
  "flex flex-col gap-3",
);

/** Shared left/right inset so section titles and page bodies share one edge. */
const sectionPaneGutter = "px-3";

/**
 * Compact section header (Overview, Tasks, Lines, Automations, Wiki, Metrics).
 * Title size matches the sidebar workspace name. Top inset matches the
 * workspace switcher (`pt-3`). Full pane width — not the centered column.
 */
export const factorySectionHeaderClassName = cn(
  "mx-0 max-w-none pt-3 pb-3",
  sectionPaneGutter,
  "[--workspace-page-title-size:var(--workspace-section-title-size)]",
  "[--workspace-page-title-line-height:var(--workspace-section-title-line-height)]",
  "[--workspace-page-title-tracking:var(--workspace-section-title-tracking)]",
  "[&_.workspace-page-title]:font-medium",
);

/** Section list/body: same gutter as the header, no extra left inset. */
export const factorySectionBodyClassName = cn("mx-0 max-w-none pt-0 pb-6 text-foreground", sectionPaneGutter);

/** Keep form fields narrow enough to read in a centered column. */
const settingsColumn = "mx-auto w-full max-w-3xl";
/** Shorter measure for list-first settings such as Agent MCP servers and skills. */
const settingsNarrowColumn = "mx-auto w-full max-w-2xl";
const settingsWideColumn = "mx-auto w-full max-w-6xl";
/** Phones show a slim title bar above the page, so the title sits closer to it. */
const settingsHeaderTopInset = "pt-6 md:pt-14";

export const factorySettingsSectionHeaderClassName = cn(
  factorySectionHeaderClassName,
  settingsColumn,
  settingsHeaderTopInset,
);

export const factorySettingsSectionBodyClassName = cn(factorySectionBodyClassName, settingsColumn, "pb-10");

export const factorySettingsNarrowSectionHeaderClassName = cn(
  factorySectionHeaderClassName,
  settingsNarrowColumn,
  settingsHeaderTopInset,
);

export const factorySettingsNarrowSectionBodyClassName = cn(factorySectionBodyClassName, settingsNarrowColumn, "pb-10");

/** Wider settings column for tables that cannot stay readable at the form measure. */
export const factorySettingsWideSectionHeaderClassName = cn(
  factorySectionHeaderClassName,
  settingsWideColumn,
  settingsHeaderTopInset,
);

export const factorySettingsWideSectionBodyClassName = cn(factorySectionBodyClassName, settingsWideColumn, "pb-10");

/** Tasks / Lines kanban body: same gutter, fills leftover height. */
export const factoryWorkOrdersBodyClassName = cn(
  factorySectionBodyClassName,
  "max-w-full pb-3",
  "flex min-h-0 min-w-0 w-full flex-1 flex-col overflow-hidden",
);

/** The app shell owns vertical scrolling. */
export const factoryContentBodyClassName = cn(
  "px-[var(--workspace-page-gutter)] py-[var(--workspace-page-padding-block)] text-foreground",
  contentColumn,
);

/** Full-pane shell for a GitHub-Projects-style kanban (no page scroll). */
export const factoryKanbanPageClassName = "flex h-full min-h-0 min-w-0 w-full max-w-full flex-col overflow-hidden";

export const factoryCardClassName = "rounded-lg border border-border bg-card";

export const factoryPageTitleClassName = "workspace-page-title";

export const factoryPageSubtitleClassName = "workspace-body-text text-muted-foreground";
