import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useEffectEvent, useState } from "react";
import { ArrowLeft } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { usePermissions } from "@/contexts/usePermissions";
import { useFactoryOwnerEligibility } from "@/hooks/useFactoryOwnerEligibility";
import { confirmedEligibleOwner, usesSubscriptionRoundRobin } from "@/lib/subscriptionAssignment";
import { cn } from "@/lib/utils";
import { useCursorConnectionSetup } from "@/hooks/useCursorConnectionSetup";
import { CursorConnectionSetupContent } from "../../subscriptions/CursorConnectionSetup";
import { SubscriptionPreview } from "../../subscriptions/SubscriptionPreview";
import { ClaudeSignIn } from "../../claude/ClaudeSignIn";
import { useClaudeConnectionSetup } from "../../claude/useClaudeConnectionSetup";
import { useClaudeConnection } from "../../claude/useClaudeConnection";
import { CodexConnectionSetupContent } from "../../codex/CodexConnectionSetupDialog";
import { useCodexConnectionSetup } from "../../codex/useCodexConnectionSetup";
import { ClaudeSubscriptionAccessNotice } from "../../subscriptions/ClaudeSubscriptionAccessNotice";
import { IntakeDefaultOwnerField } from "../IntakeDefaultOwnerField";
import {
  type LLMModelsSwitchDialog,
  type LLMModelsSwitchProvider,
  SwitchDialogContent,
} from "./FactorySettingsLLMModelsSwitchPreview";
import { renderModelSourceSwitchHeader } from "./modelSourceSwitchHeader";
import { byokProviderProductName } from "./organizationLLMModelsCopy";
import { isSubscriptionTarget, type SubscriptionSwitchTarget } from "./useModelSourceSwitch";
import type { useWorkspaceModelSettings } from "./useWorkspaceModelSettings";
import { WorkspaceModelSourceSelector } from "./WorkspaceModelSourceSelector";

type Settings = ReturnType<typeof useWorkspaceModelSettings>;

function isCursorSetup(dialog: Settings["switcher"]["dialog"]) {
  return dialog?.step === "connect" && dialog.source === "cursor-subscription";
}

export function WorkspaceModelSourceDialog({ settings }: { settings: Settings }) {
  const { switcher } = settings;
  const dialog = switcher.dialog;
  const choosing = dialog?.step === "choose";
  const revoked = switcher.revokedCursorSetup;
  const cursorStep = isCursorSetup(dialog);
  const cursor = useCursorConnectionSetup(settings.organizationId, revoked || cursorStep, false, undefined, cursorStep);
  const setup = useWorkspaceSubscriptionSetup(settings, cursor);
  const retryCleanup = useRevokedCursorCleanup(cursor, revoked, switcher.clearRevokedCursorSetup);
  const closeDialog = async () => {
    if (switcher.saving || setup.busy) return;
    if (dialog?.step === "connect") {
      if (await setup.cancelSetup()) switcher.setDialog((current) => (current === dialog ? null : current));
      return;
    }
    switcher.closeDialog();
  };
  return (
    <>
      {retryCleanup && (
        <div role="alert" className="text-sm text-muted-foreground">
          SuperPlane could not cancel the Grok Build sign-in.
          <Button variant="link" disabled={cursor.change.isPending} onClick={() => void retryCleanup()}>
            Retry cancellation
          </Button>
        </div>
      )}
      <Dialog
        open={dialog !== null}
        onOpenChange={(open) => {
          if (!open) void closeDialog();
        }}
      >
        <DialogContent
          onCloseAutoFocus={(event) => {
            event.preventDefault();
            settings.changeSourceButtonRef.current?.focus();
          }}
          size="large"
          className={cn("max-h-[90vh] w-[calc(100%-2rem)] overflow-y-auto", choosing ? "max-w-3xl" : "max-w-lg")}
        >
          {renderSourceDialogHeader(settings, setup)}
          {!isSubscriptionTarget(dialog?.step ?? "") && dialog?.step !== "connect" && (
            <SourceDialogBackButton settings={settings} setup={setup} />
          )}
          {((choosing && settings.subscription.offered) || switcher.requiresClaude) &&
            settings.claudeAccess.message && (
              <ClaudeSubscriptionAccessNotice
                message={settings.claudeAccess.message}
                retry={settings.claudeAccess.retry}
              />
            )}
          {renderSourceDialogBody(settings, setup)}
        </DialogContent>
      </Dialog>
    </>
  );
}

function useRevokedCursorCleanup(
  cursor: ReturnType<typeof useCursorConnectionSetup>,
  revoked: boolean,
  clear: () => void,
) {
  const [cleanupFailed, setCleanupFailed] = useState(false);
  const busy = cursor.change.isPending;
  const cancel = async () => {
    if (!(await cursor.cancelSetup())) {
      setCleanupFailed(true);
      return;
    }
    clear();
    setCleanupFailed(false);
  };
  const autoCancel = useEffectEvent(cancel);
  useEffect(() => {
    // Wait for Start to settle so cleanup does not overlap the mutation.
    if (revoked && !busy && !cleanupFailed) void autoCancel();
  }, [revoked, busy, cleanupFailed]);
  return revoked && cleanupFailed ? cancel : undefined;
}

type ConnectionSetup = ReturnType<typeof useWorkspaceSubscriptionSetup>;

function SourceDialogBackButton({ settings, setup }: { settings: Settings; setup: ConnectionSetup }) {
  const { switcher } = settings;
  const dialog = switcher.dialog;
  if (!dialog || dialog.step === "choose") return null;
  const compact = isSubscriptionTarget(dialog.step) || dialog.step === "connect";
  const label = dialog.step === "connect" ? "Back to owner selection" : "Back to sources";
  return (
    <Button
      type="button"
      variant="ghost"
      size={compact ? "icon" : "sm"}
      className={compact ? "-ml-2 size-8 shrink-0" : "w-fit px-0"}
      title={compact ? label : undefined}
      disabled={switcher.saving || setup.busy}
      onClick={() => {
        if (dialog.step === "connect") {
          void setup.closeSetup();
          return;
        }
        switcher.setDialog({ step: "choose" });
      }}
    >
      <ArrowLeft className="size-4" aria-hidden />
      <span className={compact ? "sr-only" : undefined}>{label}</span>
    </Button>
  );
}

function renderSourceDialogBody(settings: Settings, setup: ConnectionSetup) {
  const { dialog } = settings.switcher;
  if (!dialog) return null;
  switch (dialog.step) {
    case "choose":
      return <WorkspaceModelSourceSelector settings={settings} />;
    case "subscription":
    case "claude-subscription":
    case "cursor-subscription":
      return <SubscriptionOwnerStep settings={settings} target={dialog.step} />;
    case "connect":
      return setup.content;
    case "warn":
    case "key":
      return <ProviderSwitchStep settings={settings} dialog={dialog} />;
  }
}

function ProviderSwitchStep({ settings, dialog }: { settings: Settings; dialog: NonNullable<LLMModelsSwitchDialog> }) {
  const { switcher } = settings;
  return (
    <SwitchDialogContent
      source={settings.switchFrom}
      dialog={dialog}
      saving={switcher.saving}
      providerSelector={dialog.target !== "hosted" ? <ProviderSelector settings={settings} /> : undefined}
      onCancel={switcher.closeDialog}
      onContinueToKey={() => {
        if (dialog.target === "hosted") return;
        if (settings.connected.includes(dialog.target)) {
          void switcher.saveSwitch(dialog.target);
          return;
        }
        switcher.setDialog({ target: dialog.target, step: "key" });
      }}
      onBackToWarning={() => switcher.setDialog({ target: dialog.target, step: "warn" })}
      onSaveKey={(apiKey) => {
        if (dialog.target !== "hosted") void switcher.saveSwitch(dialog.target, { apiKey });
      }}
      onSaveCustom={(connection) => void switcher.saveSwitch("custom", connection)}
      onSwitchToHosted={() => void switcher.saveSwitch("hosted")}
    />
  );
}

function renderSourceDialogHeader(settings: Settings, setup: ConnectionSetup) {
  const { dialog } = settings.switcher;
  if (!dialog) return null;
  if (dialog.step === "warn" || dialog.step === "key") {
    return renderModelSourceSwitchHeader(settings.switchFrom, dialog);
  }
  if (dialog.step === "choose") {
    return (
      <DialogHeader>
        <DialogTitle>Change model source</DialogTitle>
        <DialogDescription>Choose how agents in this workspace access models.</DialogDescription>
      </DialogHeader>
    );
  }
  if (dialog.step === "connect") {
    return (
      <DialogHeader className="text-left">
        <div className="flex items-center gap-2 pr-4">
          <SourceDialogBackButton settings={settings} setup={setup} />
          <DialogTitle>Connect {setup.name}</DialogTitle>
        </div>
        <DialogDescription>Connect once to use {setup.name} across this organization’s workspaces.</DialogDescription>
      </DialogHeader>
    );
  }
  const changingOwner = settings.source === dialog.step;
  const switchTitle = SUBSCRIPTION_STEP_COPY[dialog.step].switchAction;
  return (
    <DialogHeader className="text-left">
      <div className="flex items-center gap-2 pr-4">
        <SourceDialogBackButton settings={settings} setup={setup} />
        <DialogTitle>{changingOwner ? "Change default task owner" : switchTitle}</DialogTitle>
      </div>
    </DialogHeader>
  );
}

function useWorkspaceSubscriptionSetup(settings: Settings, cursor: ReturnType<typeof useCursorConnectionSetup>) {
  const { currentUserId } = usePermissions();
  const queryClient = useQueryClient();
  const { switcher } = settings;
  const { dialog } = switcher;
  const target = dialog?.step === "connect" ? dialog.source : undefined;
  const backToOwner = () => {
    if (target) settings.switcher.setDialog({ step: target });
  };
  const onConnected = () => {
    if (currentUserId) settings.switcher.setDefaultOwnerId(currentUserId);
    backToOwner();
  };
  const codex = useCodexConnectionSetup({
    organizationId: settings.organizationId,
    factoryId: settings.factoryId,
    open: target === "subscription",
    onClose: backToOwner,
    onConnected,
  });
  const claude = useClaudeConnection(settings.organizationId, target === "claude-subscription");
  const claudeSetup = useClaudeConnectionSetup(claude, target === "claude-subscription", () => {
    void queryClient.invalidateQueries({
      queryKey: ["factories", settings.organizationId, settings.factoryId, "owner-eligibility"],
      refetchType: "all",
    });
    onConnected();
  });
  if (target === "cursor-subscription") {
    const closeSetup = async () => {
      if (await cursor.cancelSetup())
        switcher.setDialog((current) => (current === dialog ? { step: target } : current));
    };
    return {
      name: "Grok Build",
      busy: cursor.change.isPending,
      cancelSetup: cursor.cancelSetup,
      closeSetup,
      content: (
        <CursorConnectionSetupContent
          setup={cursor}
          factoryId={settings.factoryId}
          organizationId={settings.organizationId}
          onConnected={() => {
            cursor.change.reset();
            onConnected();
          }}
          onCancel={closeSetup}
          onDismiss={switcher.closeDialog}
        />
      ),
    };
  }
  if (target === "claude-subscription") {
    return {
      name: "Claude Code",
      busy: claudeSetup.busy,
      cancelSetup: claudeSetup.cancelSetup,
      closeSetup: async () => {
        if (await claudeSetup.cancelSetup()) backToOwner();
      },
      content: <ClaudeSignIn claude={claude} />,
    };
  }
  return {
    name: "Codex",
    busy: codex.busy,
    cancelSetup: codex.cancelSetup,
    closeSetup: codex.closeSetup,
    content: <CodexConnectionSetupContent setup={codex} />,
  };
}

const SUBSCRIPTION_STEP_COPY = {
  subscription: {
    provider: "codex",
    noMembers: "No members have ChatGPT connected.",
    connect: "Connect Codex",
    description: "Select a member with ChatGPT connected.",
    switchAction: "Switch to Codex",
  },
  "cursor-subscription": {
    provider: "cursor",
    noMembers: "No members have Grok Build connected.",
    connect: "Connect Grok Build",
    description: "Select a member with Grok Build connected.",
    switchAction: "Switch to Grok Build",
  },
  "claude-subscription": {
    provider: "claude",
    noMembers: "No members have Claude connected.",
    connect: "Connect Claude",
    description: "Select a member with Claude connected.",
    switchAction: "Switch to Claude Code",
  },
} as const;

function subscriptionEnabled(settings: Settings, target: SubscriptionSwitchTarget) {
  if (target === "claude-subscription") return settings.subscription.claudeEnabled;
  if (target === "cursor-subscription") return settings.subscription.cursorEnabled;
  return true;
}

function SubscriptionOwnerStep({ settings, target }: { settings: Settings; target: SubscriptionSwitchTarget }) {
  const { organizationId, factoryId, switcher } = settings;
  const copy = SUBSCRIPTION_STEP_COPY[target];
  const eligibility = useFactoryOwnerEligibility(organizationId, factoryId, undefined, true, {
    subscriptionProvider: copy.provider,
  });
  const connect = () => switcher.setDialog({ step: "connect", source: target });
  const changingOwner = settings.source === target;
  const canSave =
    subscriptionEnabled(settings, target) &&
    !switcher.saving &&
    !eligibility.isFetching &&
    Boolean(confirmedEligibleOwner(eligibility, switcher.defaultOwnerId));
  const noConnectedMembers =
    eligibility.isSuccess && !eligibility.data.members?.some((member) => member.userId && member.eligible);
  return (
    <>
      {noConnectedMembers ? (
        <section className="flex flex-col gap-3" aria-label="Default task owner">
          <p className="text-sm font-medium">Default task owner (required)</p>
          <div className="flex flex-col items-start gap-3 rounded-md border border-border p-4">
            <p className="text-sm text-muted-foreground">{copy.noMembers}</p>
            <Button type="button" variant="outline" size="sm" disabled={switcher.saving} onClick={connect}>
              {copy.connect}
            </Button>
          </div>
        </section>
      ) : (
        <IntakeDefaultOwnerField
          organizationId={organizationId}
          factoryId={factoryId}
          required
          prospectiveSubscription
          subscriptionProvider={copy.provider}
          description={copy.description}
          value={switcher.defaultOwnerId}
          onChange={switcher.setDefaultOwnerId}
          disabled={switcher.saving}
          onConnectSubscription={connect}
        />
      )}
      {target === "cursor-subscription" && !changingOwner && (
        <SubscriptionPreview automations={eligibility.data?.affectedAutomations} />
      )}
      <div className="space-y-1 border-t border-border pt-4 text-sm">
        <p className="font-medium">Applies to all intakes</p>
        <p className="text-muted-foreground">
          Replaces every default owner, including scheduled intakes and intakes with another owner.
        </p>
      </div>
      {!changingOwner && usesSubscriptionRoundRobin(settings.factory.onboarding) && (
        <p className="text-sm text-muted-foreground">
          Changing the model source turns off round robin and clears the rotation. Select members again in Models.
        </p>
      )}
      {switcher.subscriptionError ? <p role="alert">{switcher.subscriptionError}</p> : null}
      <DialogFooter>
        <Button type="button" variant="outline" disabled={switcher.saving} onClick={switcher.closeDialog}>
          Cancel
        </Button>
        <Button type="button" disabled={!canSave} onClick={() => void switcher.saveSwitch(target)}>
          {changingOwner ? "Save default owner" : copy.switchAction}
        </Button>
      </DialogFooter>
    </>
  );
}

function ProviderSelector({ settings }: { settings: Settings }) {
  const { switcher } = settings;
  const dialog = switcher.dialog;
  const target = dialog && "target" in dialog ? dialog.target : "";
  return (
    <Select
      value={target}
      onValueChange={(provider) => switcher.setDialog({ target: provider as LLMModelsSwitchProvider, step: "warn" })}
      disabled={switcher.saving}
    >
      <SelectTrigger aria-label="New API key provider">
        <SelectValue placeholder="Select a provider" />
      </SelectTrigger>
      <SelectContent>
        {settings.providers
          .filter((provider) => settings.canCreateIntegration || settings.connected.includes(provider))
          .map((provider) => (
            <SelectItem key={provider} value={provider}>
              {byokProviderProductName(provider)}
            </SelectItem>
          ))}
      </SelectContent>
    </Select>
  );
}
