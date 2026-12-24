import { useLayoutEffect, type ReactNode } from "react";
import { FirstRunShell } from "./FirstRunShell";
import type { FirstRunSphereProps } from "./FirstRunSpherePane";
import type { FirstRunChrome } from "./firstRunTypes";

export type CardPresentation = { inline?: boolean; onBusyChange?: (busy: boolean) => void };

type LayoutProps = CardPresentation & {
  testId: string;
  busy: boolean;
  chrome?: FirstRunChrome;
  sphere?: FirstRunSphereProps;
  intro: ReactNode;
  children: ReactNode;
};

export function FirstRunCardLayout({
  inline,
  onBusyChange,
  testId,
  busy,
  chrome,
  sphere,
  intro,
  children,
}: LayoutProps) {
  useLayoutEffect(() => {
    onBusyChange?.(busy);
    return () => onBusyChange?.(false);
  }, [onBusyChange, busy]);
  if (inline)
    return (
      <div data-testid={testId} aria-busy={busy || undefined}>
        {children}
      </div>
    );
  return (
    <FirstRunShell testId={testId} chrome={chrome} busy={busy} sphere={sphere} visual="preview">
      {intro}
      {children}
    </FirstRunShell>
  );
}
