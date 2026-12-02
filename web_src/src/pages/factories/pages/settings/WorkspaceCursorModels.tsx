import { Button } from "@/components/ui/button";
import { useSelectableLLMModels } from "@/hooks/useSelectableLLMModels";
import type { useCursorConnection } from "@/hooks/useCursorConnection";
import { selectableLLMModelsForProvider } from "@/lib/selectableLLMModels";

export function WorkspaceCursorModels({
  organizationId,
  factoryId,
  connection,
}: {
  organizationId: string;
  factoryId: string;
  connection: ReturnType<typeof useCursorConnection>;
}) {
  const connected = connection.available && connection.status === "connected";
  const query = useSelectableLLMModels(organizationId, {
    factoryId,
    sources: ["subscription"],
    harness: "cursor",
    enabled: connected,
  });
  const models = selectableLLMModelsForProvider(query.data ?? [], "cursor");
  return (
    <div className="space-y-3">
      <p className="text-sm">Select a model in an automation or when you start a task.</p>
      <p className="text-xs text-muted-foreground">Available models depend on the task owner’s Cursor account.</p>
      {!connected ? (
        <p role="status" className="text-sm text-muted-foreground">
          Connect your Cursor account to view your models.
        </p>
      ) : query.isLoading ? (
        <p role="status" className="text-sm text-muted-foreground">
          Loading Cursor models...
        </p>
      ) : query.isError ? (
        <div className="space-y-2">
          <p role="alert" className="text-sm text-muted-foreground">
            Unable to load your Cursor models. Try again.
          </p>
          <Button type="button" size="sm" variant="outline" onClick={() => void query.refetch()}>
            Reload models
          </Button>
        </div>
      ) : models.length === 0 ? (
        <p role="status" className="text-sm text-muted-foreground">
          No models are available from your Cursor account.
        </p>
      ) : (
        <ul aria-label="Your Cursor models" className="space-y-2 text-sm">
          {models.map((model) => (
            <li key={model.key}>{model.model.name}</li>
          ))}
        </ul>
      )}
    </div>
  );
}
