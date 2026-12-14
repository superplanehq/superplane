import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { FirstRunCardLayout, type CardPresentation } from "./FirstRunCardLayout";
import { FirstRunHeading } from "./FirstRunShell";
import type { FirstRunSphereProps } from "./FirstRunSpherePane";
import type { FirstRunChrome } from "./firstRunTypes";

export function FirstRunCardReturnScreen({
  chrome,
  sphere,
  busy,
  error,
  onRetry,
  onBack,
  ...presentation
}: CardPresentation & {
  chrome: FirstRunChrome;
  sphere?: FirstRunSphereProps;
  busy: boolean;
  error?: string;
  onRetry: () => void;
  onBack: () => void;
}) {
  const status = (
    <p role={error ? "alert" : "status"}>{error || "We are checking your plan and preparing your workspace."}</p>
  );
  return (
    <FirstRunCardLayout
      {...presentation}
      testId="first-run-card-return"
      chrome={{ ...chrome, onBack: undefined }}
      busy={busy}
      sphere={sphere}
      intro={
        <FirstRunHeading headline={error ? "Could not finish setup" : "Finishing setup…"}>{status}</FirstRunHeading>
      }
    >
      {presentation.inline && status}
      <LoadingButton className="mt-6 w-full" loading={busy} loadingText="Finishing setup…" onClick={onRetry}>
        Try again
      </LoadingButton>
      {error && (
        <Button variant="ghost" className="mt-3 w-full" disabled={busy} onClick={onBack}>
          Back to card setup
        </Button>
      )}
    </FirstRunCardLayout>
  );
}
