import { Loader2 } from "lucide-react";
import type { ReactNode } from "react";

import { useStageRunDesign } from "@/hooks/useStageRunDesign";

import { PopupHeader } from "../work-order-popup-redesign/popupShared";
import { LiveOwnerTimeCostRow } from "./LiveOwnerTimeCostRow";
import { PlanningHeaderSpendCollector } from "./PlanningHeaderSpendCollector";
import { PopupHeaderActions } from "./PopupHeaderActions";
import { showsArchive } from "./splitRunFooter";
import type { useAnalysisPlanningSession } from "./useAnalysisPlanningSession";
import type { WorkOrderSplitRunPopupProps } from "./WorkOrderSplitRunBody";
import { popupWorkOrderUrl } from "./workOrderPopupActions";

export function LoadingWorkOrderPopup({
  title,
  titlePrefix,
  onClose,
  fullPage,
  toggleFullPage,
  chatSolo,
}: {
  title: string;
  titlePrefix?: string;
  onClose?: () => void;
  fullPage: boolean;
  toggleFullPage: () => void;
  chatSolo: boolean;
}) {
  return (
    <>
      <PopupHeader
        title={title}
        titlePrefix={titlePrefix}
        onClose={onClose}
        expanded={fullPage}
        onToggleExpanded={toggleFullPage}
      />
      <div
        data-testid="work-order-split-run-loading"
        data-refine-chat-solo={chatSolo ? "" : undefined}
        className="flex min-h-0 flex-1 items-center justify-center gap-2 text-sm text-muted-foreground"
        role="status"
      >
        <Loader2 className="size-4 animate-spin" aria-hidden />
        Loading task…
      </div>
    </>
  );
}

type AnalysisHeaderEdits = {
  title: string;
  canEdit: boolean;
  titleBusy: boolean;
  saveTitle: (next: string) => void;
  owner: WorkOrderSplitRunPopupProps["fixture"]["owner"];
  assigneeIds: string[];
  ownerBusy: boolean;
  saveOwner: (assigneeIds: string[]) => Promise<void>;
};

export function AnalysisPopupHeader({
  edits,
  fixture,
  titlePrefix,
  organizationId,
  factoryKey,
  orderNumber,
  lineId,
  onClose,
  fullPage,
  toggleFullPage,
  onArchive,
  footerBusy,
  reviewActions,
  showOwnerRow,
  planningSpend,
  views,
}: {
  edits: AnalysisHeaderEdits;
  fixture: WorkOrderSplitRunPopupProps["fixture"];
  titlePrefix?: string;
  organizationId?: string;
  factoryKey?: string;
  orderNumber?: string;
  lineId?: string;
  onClose: WorkOrderSplitRunPopupProps["onClose"];
  fullPage: boolean;
  toggleFullPage: () => void;
  onArchive?: () => void;
  footerBusy: boolean;
  reviewActions: ReactNode;
  /** The unified view moves owner and spend into the summary panel. */
  showOwnerRow: boolean;
  planningSpend?: {
    view: ReturnType<typeof useAnalysisPlanningSession>["view"];
    savedTokens: number;
    savedCostCents: number;
  };
  views: ReactNode;
}) {
  const stageBoard = useStageRunDesign(organizationId);
  return (
    <PopupHeader
      stageBoard={stageBoard}
      title={edits.title}
      titlePrefix={titlePrefix}
      onClose={onClose}
      canEditTitle={edits.canEdit}
      titleBusy={edits.titleBusy}
      onTitleSave={(next) => void edits.saveTitle(next)}
      expanded={fullPage}
      onToggleExpanded={toggleFullPage}
      actions={
        <PopupHeaderActions
          copyUrl={popupWorkOrderUrl(organizationId, factoryKey, orderNumber, lineId)}
          onArchive={showsArchive(fixture.footer) ? onArchive : undefined}
          archiveBusy={footerBusy}
          taskActions={reviewActions}
        />
      }
      accessory={views}
    >
      {planningSpend ? (
        <PlanningHeaderSpendCollector
          organizationId={organizationId}
          view={planningSpend.view}
          saved={{ tokens: planningSpend.savedTokens, cents: planningSpend.savedCostCents }}
        />
      ) : null}
      {showOwnerRow ? (
        <LiveOwnerTimeCostRow
          fixture={{ ...fixture, owner: edits.owner }}
          organizationId={organizationId}
          canEditOwner={edits.canEdit}
          assigneeIds={edits.assigneeIds}
          ownerBusy={edits.ownerBusy}
          onOwnerSave={edits.saveOwner}
          usageByModel={fixture.usageByModel}
          usageByMachineType={fixture.usageByMachineType}
          stageBoard={stageBoard}
        />
      ) : null}
    </PopupHeader>
  );
}
