import { cn, resolveIcon } from "@/lib/utils";
import React from "react";

import { getIntegrationIconSrc } from "./integrationIconMaps";

const DEFAULT_ICON_SIZE = 16;

/** Monochrome SVG logos that need inversion on dark surfaces. */
const INTEGRATION_LOGO_INVERT_IN_DARK = new Set([
  "github",
  "mobbin",
  "notion",
  "openai",
  "open-ai",
  "openrouter",
  "prisma",
  "railway",
  "sentry",
  "vercel",
]);

export const DARK_SURFACE_MARK_INVERT_CLASS = "brightness-0 invert";

interface IntegrationIconProps {
  integrationName: string | undefined;
  /** Fallback Lucide icon slug when no custom logo exists */
  iconSlug?: string;
  className?: string;
  size?: number;
  /** Dark surface that does not use the app `dark` class, such as the first-run preview. */
  onDarkSurface?: boolean;
}

/**
 * Renders the integration's custom logo when available, otherwise a Lucide icon.
 * Use next to integration names (Settings tab) and in the component header for consistency.
 */
export function IntegrationIcon({
  integrationName,
  iconSlug,
  className = "h-4 w-4",
  size = DEFAULT_ICON_SIZE,
  onDarkSurface = false,
}: IntegrationIconProps): React.ReactElement {
  const logoSrc = getIntegrationIconSrc(integrationName);
  if (logoSrc) {
    const invertInDark = INTEGRATION_LOGO_INVERT_IN_DARK.has(integrationName?.toLowerCase() ?? "");

    return (
      <span className={cn("inline-block flex-shrink-0", className)}>
        <img
          src={logoSrc}
          alt=""
          className={cn(
            "h-full w-full object-contain",
            invertInDark && "dark:brightness-0 dark:invert",
            invertInDark && onDarkSurface && DARK_SURFACE_MARK_INVERT_CLASS,
          )}
        />
      </span>
    );
  }
  const IconComponent = resolveIcon(iconSlug);
  return <IconComponent className={className} size={size} />;
}
