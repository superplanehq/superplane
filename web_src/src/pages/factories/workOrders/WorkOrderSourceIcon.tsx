import { getLucideIcon } from "@/lib/iconRegistry";
import { logoDarkInvertClass } from "@/lib/logoDarkMode";
import { safeExternalUrl } from "@/lib/safeExternalUrl";
import { cn } from "@/lib/utils";

import { DEFAULT_CUSTOM_AUTOMATION_ICON } from "../lib/customAutomation";
import { workOrderCardSourceLabel, type WorkOrderCardSource } from "../lib/workOrderCardSource";

/** Same footprint as `WorkOrderStatusIcon` (size-3.5) so the footer lines up with the title row. */
const SOURCE_MARK_CLASS =
  "inline-flex size-3.5 shrink-0 items-center justify-center rounded-md transition-colors hover:bg-muted/60";

export function WorkOrderSourceIcon({
  entryId,
  source,
  customAutomationIcon,
}: {
  entryId: string;
  source: WorkOrderCardSource;
  customAutomationIcon?: string;
}) {
  const href = source.ticket ? safeExternalUrl(source.ticket.href) : null;
  const label = workOrderCardSourceLabel(source);
  const iconName = customAutomationIcon?.trim().toLowerCase();
  const CustomIcon = iconName === DEFAULT_CUSTOM_AUTOMATION_ICON ? undefined : getLucideIcon(iconName);
  const icon = CustomIcon ? (
    <CustomIcon className="size-3 shrink-0 text-muted-foreground" aria-hidden />
  ) : (
    <img
      src={source.iconSrc}
      alt=""
      className={cn(
        "size-3 shrink-0 object-contain",
        (source.iconAlt === "GitHub" || source.iconAlt === "SuperPlane") && "dark:brightness-0 dark:invert",
        logoDarkInvertClass(source.iconSrc),
      )}
    />
  );
  const testId = `work-order-card-source-${entryId}`;

  return (
    <span
      className="pointer-events-auto relative z-10 inline-flex shrink-0 items-center justify-center self-center"
      onClick={(event) => event.stopPropagation()}
    >
      {href ? (
        <a
          href={href}
          target="_blank"
          rel="noopener noreferrer"
          title={label}
          aria-label={label}
          data-testid={testId}
          className={SOURCE_MARK_CLASS}
        >
          {icon}
        </a>
      ) : (
        <span title={label} aria-label={label} data-testid={testId} className={SOURCE_MARK_CLASS}>
          {icon}
        </span>
      )}
    </span>
  );
}
