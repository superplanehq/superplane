import { useCallback, useEffect, useRef, useState, type MouseEvent, type PointerEvent, type ReactNode } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { IntegrationIcon } from "@/ui/componentSidebar/integrationIcons";
import { Popover, PopoverContent, PopoverTrigger } from "@/ui/popover";

export const workspaceStatusLinkClassName =
  "w-fit font-medium text-foreground underline! underline-offset-4 hover:text-muted-foreground";

export function WorkspaceStatusBadge({ icon, label, children }: { icon: string; label: string; children: ReactNode }) {
  const [mode, setMode] = useState<"hover" | "activated" | null>(null);
  const closeTimer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const restoreFocus = useRef(false);
  const card = useRef<HTMLDivElement>(null);
  useEffect(() => () => clearTimeout(closeTimer.current), []);

  const openOnHover = useCallback(
    (event: PointerEvent<HTMLButtonElement>) => {
      if (event.pointerType !== "mouse") return;
      clearTimeout(closeTimer.current);
      if (mode === null) {
        restoreFocus.current = false;
        setMode("hover");
      }
    },
    [mode],
  );

  const scheduleHoverClose = useCallback(() => {
    if (mode !== "hover") return;
    // Give the pointer time to cross the gap between the badge and the card.
    clearTimeout(closeTimer.current);
    closeTimer.current = setTimeout(() => {
      if (!card.current?.contains(document.activeElement)) setMode(null);
    }, 200);
  }, [mode]);

  return (
    <Popover
      open={mode !== null}
      onOpenChange={(open: boolean) => {
        clearTimeout(closeTimer.current);
        if (open) restoreFocus.current = true;
        setMode(open ? "activated" : null);
      }}
    >
      <PopoverTrigger asChild>
        <Badge asChild variant="outline" className="cursor-pointer self-start font-normal">
          <Button
            type="button"
            variant="ghost"
            size="xs"
            onPointerEnter={openOnHover}
            onPointerLeave={scheduleHoverClose}
            onClick={(event: MouseEvent<HTMLButtonElement>) => {
              if (mode !== "hover") return;
              event.preventDefault();
              clearTimeout(closeTimer.current);
              restoreFocus.current = true;
              setMode("activated");
              card.current?.focus();
            }}
          >
            <span aria-hidden="true">
              <IntegrationIcon integrationName={icon} className="block size-3.5" />
            </span>
            {label}
          </Button>
        </Badge>
      </PopoverTrigger>
      <PopoverContent
        ref={card}
        align="start"
        aria-label={label}
        className="grid w-72 max-w-[calc(100vw-1rem)] gap-3 border-border text-xs"
        onPointerEnter={() => clearTimeout(closeTimer.current)}
        onPointerLeave={scheduleHoverClose}
        onFocusCapture={() => {
          restoreFocus.current = true;
        }}
        onOpenAutoFocus={(event: Event) => {
          if (mode === "hover") event.preventDefault();
        }}
        onCloseAutoFocus={(event: Event) => {
          if (!restoreFocus.current) event.preventDefault();
        }}
      >
        <p className="font-semibold">{label}</p>
        {children}
      </PopoverContent>
    </Popover>
  );
}
