import type { ReactNode } from "react";
import { StageRunSections } from "./stageRuns/StageRunSections";
import type { ColumnAutomationDisclosureState } from "@/hooks/useColumnAutomationCollapsePreference";
import { ColumnAutomationDisclosure } from "./ColumnAutomationDisclosure";

import type { ColumnAutomation } from "../lib/columnAutomations";
import { ColumnAutomationRows } from "./ColumnAutomationRows";
import type { ColumnAutomationRowAction } from "./ColumnAutomationsPopup";

/** Lane subheader. Undefined while the rows are off or the column hides automations. */
export function columnAutomationRowsSubheader(args: {
  title: string;
  stageKey?: string;
  stageRuns?: boolean;
  automations?: ColumnAutomation[];
  rowCount?: number;
  disclosure?: ColumnAutomationDisclosureState;
  onRowAction?: (automation: ColumnAutomation, action: ColumnAutomationRowAction) => void;
  onRun?: (automation: ColumnAutomation) => void;
  runPending?: boolean;
  runningAutomationId?: string;
  onAdd?: () => void;
  testId: string;
}): ReactNode {
  if (!args.rowCount || !args.automations) {
    return args.stageKey && args.stageRuns ? (
      <StageRunSections
        stageKey={args.stageKey}
        title={args.title}
        count={args.automations?.length ?? 0}
        showAutomations={false}
        disclosure={args.disclosure}
      >
        {null}
      </StageRunSections>
    ) : undefined;
  }
  const rows = (
    <ColumnAutomationRows
      title={args.title}
      automations={args.automations}
      rowCount={args.rowCount}
      onRowAction={args.onRowAction}
      onRun={args.onRun}
      runPending={args.runPending}
      runningAutomationId={args.runningAutomationId}
      onAdd={args.onAdd}
      testId={args.testId}
    />
  );
  const disclosure = args.disclosure && {
    ...args.disclosure,
    open: args.automations.length === 0 || args.disclosure.open,
  };
  const content = disclosure ? (
    <ColumnAutomationDisclosure disclosure={disclosure}>{rows}</ColumnAutomationDisclosure>
  ) : (
    rows
  );
  return args.stageKey ? (
    <StageRunSections
      stageKey={args.stageKey}
      title={args.title}
      count={args.automations.length}
      disclosure={disclosure}
    >
      {content}
    </StageRunSections>
  ) : (
    content
  );
}
