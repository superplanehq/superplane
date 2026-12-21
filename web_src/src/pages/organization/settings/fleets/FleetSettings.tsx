import { useEffect, useState, type FormEvent } from "react";
import { Pencil } from "lucide-react";
import type { SuperplaneOrganizationsFleet } from "@/api-client";
import { Button } from "@/components/ui/button";
import { useFleetConfiguration } from "@/hooks/useFleetConfiguration";
import { FleetConfigurationFields } from "./FleetConfigurationFields";

export function FleetSettings({
  organizationId,
  fleet,
  canConfigure,
  refresh,
}: {
  organizationId: string;
  fleet: SuperplaneOrganizationsFleet;
  canConfigure: boolean;
  refresh: () => void;
}) {
  const [editing, setEditing] = useState(false);
  useEffect(() => {
    if (!canConfigure) setEditing(false);
  }, [canConfigure]);
  const spec = fleet.spec ?? {};
  const values = {
    "Runner version": fleet.runnerVersion,
    "Operating system": spec.operatingSystem,
    Architecture: spec.architecture,
    "CPU millicores": spec.cpuMillicores,
    "Memory MB": spec.memoryMb,
    "Disk GB": spec.diskGb,
  };
  return (
    <section aria-label="Fleet metadata" className="rounded-lg border border-border bg-card p-4">
      {editing && canConfigure ? (
        <FleetMetadataForm
          organizationId={organizationId}
          fleet={fleet}
          refresh={refresh}
          onClose={() => setEditing(false)}
        />
      ) : (
        <div className="flex items-start gap-3">
          <dl className="grid min-w-0 flex-1 grid-cols-2 gap-4 sm:grid-cols-3">
            {Object.entries(values).map(([label, value]) => (
              <div key={label}>
                <dt className="text-[12px] text-muted-foreground">{label}</dt>
                <dd className="mt-1">{value ?? "Unavailable"}</dd>
              </div>
            ))}
          </dl>
          {canConfigure && (
            <Button size="icon-xs" variant="ghost" aria-label="Edit metadata" onClick={() => setEditing(true)}>
              <Pencil className="size-3" aria-hidden="true" />
            </Button>
          )}
        </div>
      )}
    </section>
  );
}

function FleetMetadataForm({
  organizationId,
  fleet,
  refresh,
  onClose,
}: {
  organizationId: string;
  fleet: SuperplaneOrganizationsFleet;
  refresh: () => void;
  onClose: () => void;
}) {
  const { draft, setDraft, error, saving, save } = useFleetConfiguration({
    organizationId,
    fleet,
    onSaved: onClose,
    refresh,
  });
  const submit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    void save();
  };
  return (
    <form onSubmit={submit} className="space-y-4">
      {(["version", "platform", "resources"] as const).map((section) => (
        <FleetConfigurationFields key={section} section={section} draft={draft} onChange={setDraft} disabled={saving} />
      ))}
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
      <div className="flex justify-end gap-2 border-t border-border pt-3">
        <Button type="button" size="sm" variant="outline" onClick={onClose} disabled={saving}>
          Cancel
        </Button>
        <Button type="submit" size="sm" disabled={saving}>
          {saving ? "Saving…" : "Save changes"}
        </Button>
      </div>
    </form>
  );
}
