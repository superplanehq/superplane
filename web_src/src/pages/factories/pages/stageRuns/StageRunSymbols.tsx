import { Check, Cpu, Github, createLucideIcon } from "lucide-react";
import type { ColumnAutomation } from "../../lib/columnAutomations";
import { ColumnAutomationGlyph } from "../ColumnAutomationsPopup";

// Use the design's paths with Lucide's accessible SVG defaults.
export const AutomationSparkle = createLucideIcon("AutomationSparkle", [
  ["path", { d: "M12 3l2.1 6.3L21 12l-6.9 2.4L12 21l-2.4-6.6L3 12l6.6-2.7z", key: "sparkle" }],
]);
export const AutomationPlay = createLucideIcon("AutomationPlay", [["path", { d: "M7 4l13 8-13 8z", key: "play" }]]);
export const StageCaution = createLucideIcon("StageCaution", [["path", { d: "M12 4l9 16H3z", key: "caution" }]]);
export const AutomationSettings = createLucideIcon("AutomationSettings", [
  ["path", { d: "M3 7h7m4 0h7M3 17h12m4 0h2M10 4v6m5 4v6", key: "settings" }],
]);

export function StageAutomationGlyph({ automation }: { automation: ColumnAutomation }) {
  const icon = automation.iconName?.toLowerCase();
  if (
    icon === "sparkles" ||
    icon === "sparkle" ||
    (!icon && ["analysis", "custom", "custom-verification"].includes(automation.kind))
  )
    return <AutomationSparkle className="size-3.5" aria-hidden />;
  if (automation.kind === "intake" && automation.iconAlt === "GitHub")
    return <Github className="size-3.5" aria-hidden />;
  if (automation.kind === "agent-step") return <Cpu className="size-3.5" aria-hidden />;
  if (automation.kind === "pr-closure") return <Check className="size-3.5" aria-hidden />;
  return <ColumnAutomationGlyph automation={automation} className="size-3.5" />;
}
