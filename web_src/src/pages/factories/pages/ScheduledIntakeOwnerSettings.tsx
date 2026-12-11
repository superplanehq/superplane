import { useWorkspaceSubscription } from "../subscriptions/subscriptionActionContext";
import { useState } from "react";
import { usesSubscriptionRoundRobin } from "@/lib/subscriptionAssignment";
import type { SuperplaneComponentsNode } from "@/api-client";
import { Button } from "@/components/ui/button";
import { usePermissions } from "@/contexts/usePermissions";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { getApiErrorMessage } from "@/lib/errors";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import { FactoryConfigurationReadOnlyTooltip } from "../components/FactoryConfigurationNotice";
import { IntakeDefaultOwnerField, WorkspaceRotationAssignmentNotice } from "./IntakeDefaultOwnerField";
import type { NodeConfigurationSave } from "./nodeConfigurationCanvas";

export function ScheduledIntakeOwnerSettings({
  organizationId,
  factoryId,
  node,
  onSave,
  initialOwnerId,
  onSaved,
}: {
  organizationId: string;
  factoryId: string;
  node: SuperplaneComponentsNode;
  onSave: (update: NodeConfigurationSave) => Promise<void>;
  initialOwnerId?: string;
  onSaved?: () => void;
}) {
  const configurationReadOnly = useFactoryConfigurationReadOnly();
  const onboarding = useOptionalFactoriesLayout()?.factory?.onboarding;
  const subscription = useWorkspaceSubscription(onboarding);
  const { canAct } = usePermissions();
  const [value, setValue] = useState(initialOwnerId ?? String(node.configuration?.defaultOwnerId ?? ""));
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string>();
  if (!subscription) return null;
  if (usesSubscriptionRoundRobin(onboarding)) {
    return (
      <div className="p-6">
        <WorkspaceRotationAssignmentNotice />
      </div>
    );
  }
  const canUpdate = canAct("factories", "update") && !configurationReadOnly;
  return (
    <FactoryConfigurationReadOnlyTooltip>
      <div className="space-y-4 p-6">
        <IntakeDefaultOwnerField
          organizationId={organizationId}
          factoryId={factoryId}
          required
          value={value}
          onChange={setValue}
          disabled={pending || !canUpdate}
        />
        {error ? (
          <p role="alert" className="text-sm text-destructive">
            {error}
          </p>
        ) : null}
        <Button
          disabled={!value || pending || !canUpdate}
          onClick={async () => {
            setError(undefined);
            setPending(true);
            try {
              await onSave({
                nodeId: node.id!,
                name: node.name ?? "Create task",
                configuration: { ...node.configuration, defaultOwnerId: value },
                integration: node.integration,
                concurrency: node.concurrency,
              });
              onSaved?.();
            } catch (cause) {
              setError(getApiErrorMessage(cause, "SuperPlane could not save the default owner. Try again."));
            } finally {
              setPending(false);
            }
          }}
        >
          {pending ? "Saving…" : "Save default owner"}
        </Button>
      </div>
    </FactoryConfigurationReadOnlyTooltip>
  );
}
