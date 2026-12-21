import type { resolveDraftStartSelection } from "./draftStartModel";

export function DraftStartSelectionLabel({ resolved }: { resolved: ReturnType<typeof resolveDraftStartSelection> }) {
  if (resolved.hasOnlyUnresolvedDefaults) return <span className="min-w-0 truncate">{resolved.label}</span>;
  return (
    <>
      <span className="min-w-0 truncate" title={resolved.label}>
        {resolved.modelLabel}
      </span>
      {resolved.showCursorVariant && resolved.cursor?.suffix && (
        <span className="shrink-0 text-muted-foreground">{resolved.cursor.suffix}</span>
      )}
      {resolved.showCursorVariant && resolved.cursor?.variant.visible && !resolved.cursor.variant.unavailable && (
        <span className="shrink-0">· {resolved.cursor.variant.label}</span>
      )}
      {resolved.showThinking && (
        <span
          className={resolved.isThinkingUnresolved ? "min-w-0 truncate" : "shrink-0"}
          title={resolved.thinkingOption ? "Task override" : "Default"}
        >
          · {resolved.thinkingLabel}
        </span>
      )}
    </>
  );
}
