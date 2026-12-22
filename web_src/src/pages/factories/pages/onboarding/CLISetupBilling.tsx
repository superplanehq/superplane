import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { CreditCard } from "lucide-react";
import { organizationSettingsSectionPath } from "../../lib/factoryPagePaths";
import { FirstRunCardScreenHost } from "./FirstRunCardScreenHost";
import { FirstRunStartingCreditHost } from "./FirstRunStartingCreditHost";
import {
  FirstRunBillingLayout,
  FirstRunBillingPreview,
  creditPrimaryButton,
  creditQuietButton,
} from "./first-run/FirstRunStartingCredits";
import { repositorySphereFor } from "./first-run/firstRunSphereFor";
import { useOnboardingCardStep } from "./useOnboardingCardStep";
import { useStartingCreditDecision } from "./useStartingCreditDecision";

export function CLISetupBilling({
  requestId,
  organizationId,
  repository,
  onBusyChange,
  busy,
  finish,
}: {
  requestId: string;
  organizationId: string;
  repository?: string;
  onBusyChange: (busy: boolean) => void;
  busy: boolean;
  finish: () => Promise<void>;
}) {
  const cardStep = useOnboardingCardStep(organizationId);
  const creditDecision = useStartingCreditDecision(requestId);
  const chrome = { stepIndex: 1, stepCount: 2, busy };

  if (cardStep.ready && (!cardStep.available || cardStep.subscriptionNeedsRecovery)) {
    const settingsPath = cardStep.available ? organizationSettingsSectionPath(organizationId, "billing") : undefined;
    const message = !cardStep.billingConfigured
      ? {
          headline: "Billing setup is unavailable",
          description: "Ask your installation admin to configure billing. Then select Check billing.",
          status: "Unavailable",
        }
      : settingsPath
        ? {
            headline: "Fix your subscription",
            description: "Update your subscription in billing settings. Then return here and select Check billing.",
            status: "Action required",
          }
        : {
            headline: "Billing setup required",
            description:
              "Ask an organization admin to complete billing for this organization. Then select Check billing.",
            status: "Setup required",
          };
    return (
      <FirstRunBillingLayout
        headline={message.headline}
        description={message.description}
        chrome={chrome}
        icon={CreditCard}
        preview={
          <FirstRunBillingPreview
            label="Workspace setup"
            heading="Workspace setup"
            footer={
              <>
                <span>Billing</span>
                <strong className="font-medium">{message.status}</strong>
              </>
            }
          >
            {repository && (
              <p className="mt-5 text-3xl leading-tight font-medium tracking-[-0.04em] [overflow-wrap:anywhere] sm:mt-9">
                {repository}
              </p>
            )}
          </FirstRunBillingPreview>
        }
      >
        {settingsPath && (
          <Button asChild className={creditPrimaryButton + " mt-5"}>
            <a href={settingsPath} target="_blank" rel="noopener">
              Open billing settings
            </a>
          </Button>
        )}
        <LoadingButton
          variant={settingsPath ? "ghost" : "default"}
          className={settingsPath ? creditQuietButton + " mt-3" : creditPrimaryButton + " mt-5"}
          loading={busy}
          loadingText="Checking billing…"
          onClick={async () => {
            await finish();
            void cardStep.refetch();
          }}
        >
          Check billing
        </LoadingButton>
      </FirstRunBillingLayout>
    );
  }

  if (creditDecision.show("card", true, cardStep)) {
    return (
      <FirstRunStartingCreditHost
        organizationId={organizationId}
        flow={{ screen: "card", busy, cardStep: { ...cardStep, required: true }, finishSetup: finish }}
        onChoose={creditDecision.accept}
        onBusyChange={onBusyChange}
        resumeCard={creditDecision.resumeCard}
        chrome={chrome}
      />
    );
  }

  return (
    <FirstRunCardScreenHost
      sphere={repositorySphereFor(repository)}
      onBusyChange={onBusyChange}
      organizationId={organizationId}
      flow={{ busy, cardStep, finishSetup: finish }}
      chrome={chrome}
    />
  );
}
