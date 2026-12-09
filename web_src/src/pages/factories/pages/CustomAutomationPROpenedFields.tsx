import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { useId } from "react";
import { FactoryConfigurationReadOnlyFields } from "../components/FactoryConfigurationNotice";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import type { CustomAutomationTrigger } from "../lib/customAutomation";

export function CustomAutomationPROpenedFields({
  trigger,
  onIncludeDraftsChange,
  onOnlyOrgMembersChange,
}: {
  trigger: CustomAutomationTrigger;
  onIncludeDraftsChange: (checked: boolean) => void;
  onOnlyOrgMembersChange: (checked: boolean) => void;
}) {
  const includeDraftsId = useId();
  const onlyOrgMembersId = useId();
  const descriptionId = useId();
  const provider = useOptionalFactoriesLayout()?.factory?.onboarding?.vcsProvider;
  const unsupported = Boolean(provider && provider !== "github");

  return (
    <FactoryConfigurationReadOnlyFields className="flex flex-col gap-3 border-t border-border px-4 py-4">
      <Label htmlFor={includeDraftsId} className="flex items-center gap-2">
        <Checkbox
          id={includeDraftsId}
          checked={trigger.includeDrafts ?? false}
          onChange={(event) => onIncludeDraftsChange(event.target.checked)}
        />
        Include draft pull requests
      </Label>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={onlyOrgMembersId} className="flex items-center gap-2">
          <Checkbox
            id={onlyOrgMembersId}
            aria-describedby={descriptionId}
            checked={trigger.onlyOrgMembers ?? false}
            disabled={unsupported && !trigger.onlyOrgMembers}
            onChange={(event) => onOnlyOrgMembersChange(event.target.checked)}
          />
          Only authors with repository access
        </Label>
        {unsupported ? (
          <p id={descriptionId} className="text-sm text-muted-foreground">
            This filter is unavailable for this provider. It requires a GitHub repository.
          </p>
        ) : (
          <p id={descriptionId} className="text-sm text-muted-foreground">
            Only PRs from people with triage or higher access start runs. Someone with access can approve a PR by
            labeling or reopening it.
          </p>
        )}
        {trigger.onlyOrgMembers && trigger.orgMembershipWarning ? (
          <p role="status" className="text-sm text-muted-foreground">
            {trigger.orgMembershipWarning}
          </p>
        ) : null}
      </div>
    </FactoryConfigurationReadOnlyFields>
  );
}
