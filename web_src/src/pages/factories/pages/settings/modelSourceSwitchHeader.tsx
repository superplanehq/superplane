import { DialogHeader, DialogTitle, DialogDescription } from "@/components/ui/dialog";
import type { LLMModelsSwitchDialog, LLMModelsSwitchSource } from "./FactorySettingsLLMModelsSwitchPreview";
import { modelSourceSwitchLabel } from "./organizationLLMModelsCopy";

export function renderModelSourceSwitchHeader(source: LLMModelsSwitchSource, dialog: LLMModelsSwitchDialog) {
  if (!dialog) return null;
  const next = modelSourceSwitchLabel(dialog.target);
  const current = source === "unavailable" ? "current" : modelSourceSwitchLabel(source);
  if (dialog.target === "bedrock" && dialog.step === "key") {
    return (
      <DialogHeader>
        <DialogTitle>Connect Amazon Bedrock</DialogTitle>
        <DialogDescription>AWS bills your organization for model use.</DialogDescription>
      </DialogHeader>
    );
  }
  if (dialog.step === "key") {
    return (
      <DialogHeader>
        <DialogTitle>{dialog.target === "custom" ? "Custom provider" : `Your ${next} key`}</DialogTitle>
        <DialogDescription>
          {dialog.target === "custom"
            ? "Set the provider URL, token, and API type. SuperPlane stores the token for agents in this workspace."
            : "SuperPlane stores this key for agents in this workspace."}
        </DialogDescription>
      </DialogHeader>
    );
  }
  return (
    <DialogHeader>
      <DialogTitle>Switch automations to {next}?</DialogTitle>
      <DialogDescription>
        This replaces the {current} agent in every automation in this workspace with the {next} agent.{" "}
        {dialog.target === "hosted"
          ? "SuperPlane bills these runs."
          : dialog.target === "bedrock"
            ? "AWS bills your organization for model use. The optional reviewer is unavailable."
            : `${next} bills these runs.`}
      </DialogDescription>
    </DialogHeader>
  );
}
