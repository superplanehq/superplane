import { useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import type { OnboardingCardSession } from "../onboardingCardPlan";
import { SignupCreditBanner } from "./FirstRunCardScreen";
import { FIRST_RUN_COPY } from "./firstRunCopy";
import { FirstRunCardLayout, type CardPresentation } from "./FirstRunCardLayout";
import { FirstRunHeading } from "./FirstRunShell";
import type { FirstRunChrome } from "./firstRunTypes";
import type { FirstRunSphereProps } from "./FirstRunSpherePane";
import { creditPrimaryButton } from "./FirstRunStartingCredits";

export function FirstRunCardForm({
  session,
  chrome,
  sphere,
  onSaved,
  onBack,
  onRetry,
  payAsYouGo,
  memberLimit,
  welcomeCreditCents,
  busy = false,
  ...presentation
}: CardPresentation & {
  session: OnboardingCardSession;
  chrome: FirstRunChrome;
  sphere?: FirstRunSphereProps;
  onSaved: () => void;
  onBack?: () => void;
  onRetry: () => void;
  payAsYouGo: boolean;
  memberLimit?: number;
  welcomeCreditCents?: number;
  busy?: boolean;
}) {
  const frame = useRef<HTMLIFrameElement>(null);
  const saved = useRef(false);
  const [height, setHeight] = useState(0);
  const [loaded, setLoaded] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const iframeUrl = buildCardIframeUrl(session, window.location.origin);

  useEffect(() => {
    // Polar's SDK currently fixes this URL to production. Use the same
    // iframe protocol here so sandbox sessions stay on the sandbox host.
    const timeout = window.setTimeout(() => {
      setError("Could not load the secure card form. Try again, or contact your organization admin.");
    }, 15000);
    const receive = (event: MessageEvent) => {
      if (event.origin !== session.origin || event.source !== frame.current?.contentWindow) return;
      const data = event.data;
      if (!isPaymentMethodMessage(data)) return;
      switch (data.event) {
        case "loaded":
          window.clearTimeout(timeout);
          setLoaded(true);
          setError("");
          break;
        case "resize":
          if (typeof data.height === "number" && Number.isFinite(data.height))
            setHeight(Math.min(2000, Math.max(0, Math.ceil(data.height))));
          break;
        case "confirmed":
          setSubmitting(true);
          setError("");
          break;
        case "success":
          if (saved.current || typeof data.paymentMethodId !== "string" || !data.paymentMethodId) return;
          saved.current = true;
          window.clearTimeout(timeout);
          onSaved();
          break;
        case "error":
          window.clearTimeout(timeout);
          setSubmitting(false);
          setError("Could not save your card. Check the card details or try again.");
          break;
      }
    };
    window.addEventListener("message", receive);
    return () => {
      window.clearTimeout(timeout);
      window.removeEventListener("message", receive);
    };
  }, [session.origin, onSaved]);

  return (
    <FirstRunCardLayout
      {...presentation}
      testId="first-run-card-form"
      chrome={{ ...chrome, onBack }}
      busy={busy || submitting}
      sphere={sphere}
      intro={
        <>
          <FirstRunHeading headline={FIRST_RUN_COPY.card.heading}>
            {payAsYouGo && <p>{FIRST_RUN_COPY.card.payAsYouGo(memberLimit)}</p>}
          </FirstRunHeading>
          <SignupCreditBanner remainingCents={welcomeCreditCents} />
        </>
      }
    >
      {!loaded && !error && (
        <p role="status" className="mt-6 text-sm text-muted-foreground">
          Loading secure card form…
        </p>
      )}
      <iframe
        ref={frame}
        title="Secure card setup"
        src={iframeUrl}
        className="mt-6 block w-full border-0"
        style={{ height, colorScheme: "dark" }}
        scrolling="no"
        allow={`payment 'self' ${session.origin}; publickey-credentials-get 'self' ${session.origin};`}
      />
      {error && (
        <div className="mt-4 space-y-3">
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
          <Button
            variant={presentation.inline ? "default" : "outline"}
            className={presentation.inline ? creditPrimaryButton : undefined}
            onClick={onRetry}
          >
            Try again
          </Button>
        </div>
      )}
    </FirstRunCardLayout>
  );
}

function buildCardIframeUrl(session: OnboardingCardSession, pageOrigin: string): string {
  const url = new URL("/embed/payment-method", session.origin);
  url.searchParams.set("session_token", session.token);
  url.searchParams.set("embed", "true");
  url.searchParams.set("embed_origin", pageOrigin);
  url.searchParams.set("theme", "dark");
  url.searchParams.set("set_default", "true");
  return url.toString();
}

function isPaymentMethodMessage(data: unknown): data is {
  type: "POLAR_PAYMENT_METHOD";
  event: string;
  height?: unknown;
  paymentMethodId?: unknown;
} {
  return (
    typeof data === "object" &&
    data !== null &&
    "type" in data &&
    data.type === "POLAR_PAYMENT_METHOD" &&
    "event" in data &&
    typeof data.event === "string"
  );
}
