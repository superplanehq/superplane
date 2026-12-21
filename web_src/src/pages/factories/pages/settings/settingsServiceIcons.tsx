import type { LucideProps } from "lucide-react";

import { IntegrationIcon } from "@/ui/componentSidebar/integrationIcons";

export function CodexSettingsIcon({ className }: LucideProps) {
  return <IntegrationIcon integrationName="openai" className={className} />;
}

export function ClaudeSettingsIcon({ className }: LucideProps) {
  return <IntegrationIcon integrationName="claude" className={className} />;
}

export function CursorSettingsIcon({ className }: LucideProps) {
  return <IntegrationIcon integrationName="cursor" className={className} />;
}
