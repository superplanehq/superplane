import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { FactoryConfigurationReadOnlyFields } from "../components/FactoryConfigurationNotice";
import type { AutomationDefinition } from "../lib/customAutomationDefinition";

const fields = [
  ["review_instructions", "What should the reviewer find?"],
  ["verification_instructions", "How should findings be verified?"],
  ["minimum_severity", "Minimum severity"],
] as const;

export function ReviewSettings({
  definition,
  onChange,
}: {
  definition: AutomationDefinition;
  onChange: (patch: Partial<AutomationDefinition>) => void;
}) {
  const { inputs } = definition;
  if (!definition.agent?.enable_reviewer || !inputs) return null;
  const controls = fields.flatMap(([name, label]) => {
    const input = inputs[name];
    if (!input || typeof input !== "object" || !("default" in input) || typeof input.default !== "string") return [];
    const update = (value: string) => onChange({ inputs: { ...inputs, [name]: { ...input, default: value } } });
    const options =
      "enum" in input && Array.isArray(input.enum)
        ? input.enum.filter((value): value is string => typeof value === "string" && value.length > 0)
        : undefined;
    return [
      <div className="space-y-2" key={name}>
        <Label htmlFor={name}>{label}</Label>
        {options ? (
          <Select value={input.default} onValueChange={update}>
            <SelectTrigger id={name} aria-label={label}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {options.map((value) => (
                <SelectItem value={value} key={value}>
                  {value}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        ) : (
          <Textarea id={name} rows={5} value={input.default} onChange={(event) => update(event.target.value)} />
        )}
      </div>,
    ];
  });
  if (!controls.length) return null;
  return (
    <FactoryConfigurationReadOnlyFields>
      <section className="mx-auto max-w-3xl space-y-5 px-8 pb-8" aria-label="Review settings">
        <h3 className="text-lg font-semibold">Review settings</h3>
        {controls}
      </section>
    </FactoryConfigurationReadOnlyFields>
  );
}
