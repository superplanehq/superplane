import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { useCreateFactoryIntake } from "@/hooks/useFactoryIntakeData";
import { useAvailableIntegrations, useConnectedIntegrations, useCreateIntegration } from "@/hooks/useIntegrations";
import { usesSlackOAuth } from "@/lib/integrations";
import { startSlackOAuth } from "@/lib/slackOAuth";
import { getApiErrorMessage } from "@/lib/errors";
import { IntegrationCreateDialog } from "@/ui/IntegrationCreateDialog";
import { useState } from "react";
import { IntakeSetupDefaultOwner } from "./IntakeDefaultOwnerField";
import { SlackIntakeBindingFields } from "./SlackIntakeBindingFields";
import { slackBindingFromResource, slackBindingMissing, slackBindingResource } from "./slackIntakeScope";
import { useIntakeOwnerDraft } from "./useIntakeOwnerDraft";

export function SlackIntakeSetupDialog({
  organizationId,
  factoryId,
  returnPath,
  initialIntegrationId = "",
  connectionError,
  onClose,
}: {
  organizationId: string;
  factoryId: string;
  returnPath?: string;
  initialIntegrationId?: string;
  connectionError?: string;
  onClose: () => void;
}) {
  const [binding, setBinding] = useState(() => slackBindingFromResource(initialIntegrationId));
  const [connectOpen, setConnectOpen] = useState(false);
  const [error, setError] = useState<string | undefined>(connectionError);
  const owner = useIntakeOwnerDraft(organizationId, factoryId);
  const create = useCreateFactoryIntake(organizationId, factoryId);
  const connections = useConnectedIntegrations(organizationId);
  const definitions = useAvailableIntegrations({ organizationId });
  const slack = definitions.data?.find((definition) => definition.name === "slack");
  const createConnection = useCreateIntegration(organizationId, "install_wizard");
  const existingNames = new Set(
    (connections.data ?? []).flatMap((connection) => {
      const name = connection.metadata?.name;
      return name ? [name] : [];
    }),
  );
  const canSubmit = !slackBindingMissing(binding) && !owner.ownerMissing && !create.isPending;

  const connectSlack = async () => {
    if (!usesSlackOAuth(slack) || !returnPath) {
      setConnectOpen(true);
      return;
    }
    setError(undefined);
    try {
      await startSlackOAuth({
        returnTo: returnPath,
        existingNames,
        create: async (payload) => (await createConnection.mutateAsync(payload)).data,
      });
    } catch (cause) {
      setError(getApiErrorMessage(cause, "SuperPlane could not connect to Slack. Try again."));
    }
  };

  const submit = async () => {
    if (!canSubmit) return;
    setError(undefined);
    try {
      await create.mutateAsync({
        source: "SOURCE_SLACK_MENTIONS",
        integrationId: binding.integrationId,
        resourceId: slackBindingResource(binding),
        settings: owner.settings(),
      });
      onClose();
    } catch (cause) {
      setError(getApiErrorMessage(cause, "SuperPlane could not add Slack intake. Try again."));
    }
  };

  return (
    <>
      <Dialog
        open={!connectOpen}
        onOpenChange={(open) => {
          if (!open && !create.isPending) onClose();
        }}
      >
        <DialogContent className="max-h-[calc(100dvh-2rem)] overflow-y-auto" showCloseButton={!create.isPending}>
          <DialogHeader>
            <DialogTitle>Slack mentions</DialogTitle>
            <DialogDescription>
              Choose which Slack channels can create Backlog tasks when someone mentions the app.
            </DialogDescription>
          </DialogHeader>
          <form
            className="space-y-5"
            onSubmit={(event) => {
              event.preventDefault();
              void submit();
            }}
          >
            <SlackIntakeBindingFields
              organizationId={organizationId}
              value={binding}
              onChange={setBinding}
              disabled={create.isPending || Boolean(createConnection.isPending)}
              onConnect={slack ? () => void connectSlack() : undefined}
            />
            <IntakeSetupDefaultOwner owner={owner} disabled={create.isPending} />
            {error ? (
              <p role="alert" className="text-sm text-destructive">
                {error}
              </p>
            ) : null}
            <DialogFooter>
              <Button type="button" variant="outline" disabled={create.isPending} onClick={onClose}>
                Cancel
              </Button>
              <Button type="submit" disabled={!canSubmit}>
                {create.isPending ? "Adding intake…" : "Add intake"}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
      <IntegrationCreateDialog
        open={connectOpen}
        onOpenChange={setConnectOpen}
        integrationDefinition={slack}
        organizationId={organizationId}
        defaultName="Slack"
        existingIntegrationNames={existingNames}
        onCreateIntegration={async (payload) => (await createConnection.mutateAsync(payload)).data}
        onReset={createConnection.reset}
        onCreated={(integrationId) => {
          setBinding({ ...binding, integrationId, channelIds: [] });
          setConnectOpen(false);
          void connections.refetch();
        }}
      />
    </>
  );
}
