import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { FactoryConfigurationReadOnlyFields } from "../components/FactoryConfigurationNotice";
import type { AutomationDefinition } from "../lib/customAutomationDefinition";

export function ReviewSettings({
  definition,
  onChange,
}: {
  definition: AutomationDefinition;
  onChange: (patch: Partial<AutomationDefinition>) => void;
}) {
  const input = definition.inputs?.minimum_severity;
  if (
    !definition.agent?.enable_reviewer ||
    !input ||
    typeof input !== "object" ||
    !("default" in input) ||
    typeof input.default !== "string" ||
    !("enum" in input) ||
    !Array.isArray(input.enum)
  )
    return null;
  const options = input.enum.filter((value): value is string => typeof value === "string" && value.length > 0);
  if (!options.length) return null;
  return (
    <FactoryConfigurationReadOnlyFields>
      <section className="mx-auto max-w-3xl space-y-2 px-8 pb-8" aria-label="Review settings">
        <Label htmlFor="minimum_severity">Default minimum severity</Label>
        <Select
          value={input.default}
          onValueChange={(value) =>
            onChange({ inputs: { ...definition.inputs, minimum_severity: { ...input, default: value } } })
          }
        >
          <SelectTrigger id="minimum_severity" aria-label="Default minimum severity">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {options.map((value) => (
              <SelectItem key={value} value={value}>
                {value}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <p className="text-muted-foreground text-sm">
          If the workspace sets <code>with.minimum_severity</code>, reviews use that value instead of this default.
        </p>
      </section>
    </FactoryConfigurationReadOnlyFields>
  );
}
