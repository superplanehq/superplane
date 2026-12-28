import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useId } from "react";

export function IntegrationNameField({ value, onChange }: { value: string; onChange: (name: string) => void }) {
  const id = useId();

  return (
    <div>
      <Label htmlFor={id} className="mb-2 text-foreground">
        Integration name <span aria-hidden="true">*</span>
      </Label>
      <Input
        id={id}
        type="text"
        required
        aria-describedby={`${id}-hint`}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        placeholder="e.g., my-app-integration"
      />
      <p id={`${id}-hint`} className="mt-2 text-xs text-muted-foreground">
        A unique name for this integration.
      </p>
    </div>
  );
}
