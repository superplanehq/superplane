import type { ReactNode } from "react";

export function WorkspaceWarning({
  title,
  description,
  children,
  "aria-label": ariaLabel,
}: {
  title: string;
  description?: string;
  children?: ReactNode;
  "aria-label"?: string;
}) {
  return (
    <div
      role="alert"
      aria-label={ariaLabel}
      className="rounded-lg border border-amber-300 bg-background p-4 dark:border-amber-700"
    >
      <h2 className="text-[15px] font-semibold tracking-[-0.02em] text-foreground">{title}</h2>
      {description ? <p className="mt-1 text-sm text-muted-foreground">{description}</p> : null}
      {children}
    </div>
  );
}
