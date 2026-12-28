import { useContext, type ReactNode } from "react";
import { AutomationRowContext } from "./AutomationRowContext";

import type { ColumnAutomationDisclosureState } from "@/hooks/useColumnAutomationCollapsePreference";
import { Collapsible, CollapsibleContent } from "@/ui/collapsible";

export function ColumnAutomationDisclosure({
  disclosure,
  children,
}: {
  disclosure: ColumnAutomationDisclosureState;
  children: ReactNode;
}) {
  if (useContext(AutomationRowContext).move) return <div className="px-3 pb-2.5">{children}</div>;
  return (
    <Collapsible
      open={disclosure.open}
      onOpenChange={disclosure.setOpen}
      className="grid transition-[grid-template-rows,visibility] duration-180 motion-reduce:transition-none"
      style={{ gridTemplateRows: disclosure.open ? "1fr" : "0fr", visibility: disclosure.open ? "visible" : "hidden" }}
    >
      <CollapsibleContent
        forceMount
        id={disclosure.contentId}
        aria-hidden={!disclosure.open}
        inert={!disclosure.open}
        className="min-h-0 overflow-hidden"
      >
        <div className="stage-automation-content px-3 pb-2.5">{children}</div>
      </CollapsibleContent>
    </Collapsible>
  );
}
