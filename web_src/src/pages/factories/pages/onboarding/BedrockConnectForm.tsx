import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import type { OrganizationsIntegration } from "@/api-client";
import { Button } from "@/components/ui/button";
import { DialogFooter } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { useCreateIntegration, useUpdateIntegration } from "@/hooks/useIntegrations";
import { getApiErrorMessage } from "@/lib/errors";

export const BEDROCK_REVIEWER_LIMIT = "The optional reviewer is unavailable with Amazon Bedrock.";

export function BedrockConnectForm({
  organizationId,
  connection,
  onConnected,
  onCancel,
}: {
  organizationId: string;
  connection?: OrganizationsIntegration;
  onConnected: (integration: OrganizationsIntegration) => void | Promise<unknown>;
  onCancel: () => void;
}) {
  const queryClient = useQueryClient();
  const integrationId = connection?.metadata?.id ?? "";
  const create = useCreateIntegration(organizationId, "install_wizard");
  const update = useUpdateIntegration(organizationId, integrationId);
  const saved = connection?.spec?.configuration;
  const [region, setRegion] = useState(configuredText(saved?.region));
  const [models, setModels] = useState(configuredText(saved?.models));
  const [apiKey, setApiKey] = useState("");
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);
  const ready = region.trim() && apiKey.trim() && models.trim();

  async function submit() {
    if (!ready || busy) return;
    setBusy(true);
    setError(undefined);
    const configuration = { region: region.trim(), apiKey: apiKey.trim(), models: models.trim() };
    try {
      const result = integrationId
        ? await update.mutateAsync({ configuration })
        : await create.mutateAsync({ integrationName: "bedrock", name: "bedrock", configuration });
      const integration = result.data?.integration;
      if (integration?.status?.state !== "ready") throw new Error("SuperPlane could not connect to Amazon Bedrock.");
      setApiKey("");
      await queryClient.invalidateQueries({
        predicate: ({ queryKey: [scope, org, resource, workspaceResource] }) =>
          org === organizationId &&
          ((scope === "organizations" &&
            ["byok-models", "selectable-llm-models", "workspace-model-sources"].includes(String(resource))) ||
            (scope === "factories" && ["llm-models", "line-runner-models"].includes(String(workspaceResource)))),
      });
      await onConnected(integration);
    } catch (cause) {
      setError(getApiErrorMessage(cause, "SuperPlane could not connect to Amazon Bedrock."));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form
      className="space-y-4"
      onSubmit={(event) => {
        event.preventDefault();
        void submit();
      }}
    >
      <div className="grid gap-2">
        <Label htmlFor="bedrock-region">AWS Region</Label>
        <Input
          id="bedrock-region"
          required
          value={region}
          placeholder="us-east-1"
          onChange={(event) => setRegion(event.target.value)}
        />
      </div>
      <div className="grid gap-2">
        <Label htmlFor="bedrock-key">Amazon Bedrock API key</Label>
        <Input
          id="bedrock-key"
          required
          type="password"
          autoComplete="off"
          value={apiKey}
          onChange={(event) => setApiKey(event.target.value)}
        />
      </div>
      <div className="grid gap-2">
        <Label htmlFor="bedrock-models">Model or inference profile IDs</Label>
        <Textarea
          id="bedrock-models"
          required
          value={models}
          onChange={(event) => setModels(event.target.value)}
          aria-describedby="bedrock-model-help"
        />
        <p id="bedrock-model-help" className="text-xs text-muted-foreground">
          Enter one ID per line. SuperPlane sends a small inference request to the first target to verify the
          connection.
        </p>
      </div>
      <p className="text-xs text-muted-foreground">{BEDROCK_REVIEWER_LIMIT}</p>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      <DialogFooter>
        <Button type="button" variant="outline" disabled={busy} onClick={onCancel}>
          Cancel
        </Button>
        <Button type="submit" disabled={!ready || busy}>
          {busy ? "Verifying…" : integrationId ? "Replace key" : "Connect Amazon Bedrock"}
        </Button>
      </DialogFooter>
    </form>
  );
}

function configuredText(value: unknown) {
  return typeof value === "string" ? value : "";
}
