import { GitBranch } from "lucide-react";

import type { FactoriesFactory } from "@/api-client";
import { usePageTitle } from "@/hooks/usePageTitle";
import { showErrorToast } from "@/lib/toast";
import { CopyButton } from "@/ui/CopyButton";

import { FactorySettingsCard, FactorySettingsPageFrame } from "../settings/FactorySettingsCard";

const steps = [
  {
    label: (
      <>
        Edit the files in <code className="rounded bg-muted px-1 py-0.5 text-[12px]">.superplane/</code> if needed.
      </>
    ),
  },
  { label: "Preview your changes.", action: "plan" },
  { label: "Apply your changes.", action: "apply" },
];

export function WorkspaceFirstApply({ factory }: { factory: FactoriesFactory }) {
  const title = "Finish workspace setup";
  const workspace = factory.key || factory.id;
  usePageTitle([title, factory.name]);

  return (
    <FactorySettingsPageFrame
      narrow
      title={title}
      subtitle={
        <>
          Apply your local configuration to enable automations in{" "}
          <span className="wrap-anywhere font-medium text-foreground">{factory.name || "this workspace"}</span>.
        </>
      }
    >
      <FactorySettingsCard
        title={factory.onboarding?.appRepository || "Local repository"}
        titleClassName="wrap-anywhere text-sm font-semibold"
        description="Open a terminal at the root of your local repository."
        icon={<GitBranch className="size-4" strokeWidth={1.75} aria-hidden />}
        iconClassName="border-border bg-muted/60 text-foreground"
        className="shadow-sm"
        attachedList
      >
        <ol className="mt-1 divide-y divide-border border-t border-border">
          {steps.map(({ label, action }, index) => (
            <li key={action ?? "edit"} className="flex items-start gap-3 py-4">
              <span
                aria-hidden
                className="flex size-5 shrink-0 items-center justify-center rounded-full border border-border bg-background text-[11px] font-medium text-muted-foreground"
              >
                {index + 1}
              </span>
              <div className="min-w-0 flex-1 space-y-2">
                <p className="workspace-body-text font-medium">{label}</p>
                {action && workspace && <WorkspaceCommand action={action} workspace={workspace} />}
              </div>
            </li>
          ))}
        </ol>
      </FactorySettingsCard>
    </FactorySettingsPageFrame>
  );
}

function WorkspaceCommand({ action, workspace }: { action: string; workspace: string }) {
  const command = `superplane workspace ${action} --workspace ${workspace}`;
  return (
    <div className="flex items-center gap-2 rounded-md border border-border bg-background py-1.5 pr-1.5 pl-3">
      <code className="min-w-0 flex-1 text-[12px] leading-5 text-balance wrap-anywhere">{command}</code>
      <CopyButton
        className="grid size-7 place-items-center"
        text={command}
        ariaLabel={`Copy ${action} command`}
        copiedAriaLabel="Command copied"
        onCopyError={() => showErrorToast("Could not copy the command. Copy it manually.")}
      />
    </div>
  );
}
