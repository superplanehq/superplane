import { useId } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { isSavedNodeValue } from "@/lib/saved-node-values";

export function SavedValueField({
  label,
  value,
  savedValue,
  placeholder,
  readOnly,
  error,
  onChange,
  replaceWithObject = false,
}: {
  label?: string;
  value: unknown;
  savedValue: unknown;
  placeholder?: string;
  readOnly: boolean;
  error?: string;
  onChange: (value: unknown) => void;
  replaceWithObject?: boolean;
}) {
  const inputId = useId();
  const keep = isSavedNodeValue(value);
  const hasSavedValue = isSavedNodeValue(savedValue);
  return (
    <div className="space-y-2">
      <Label htmlFor={readOnly ? undefined : inputId}>{label}</Label>
      {readOnly ? (
        <p className="text-sm text-muted-foreground">{keep ? "Saved value" : "No saved value"}</p>
      ) : (
        <>
          {replaceWithObject ? (
            <div className="flex items-center gap-2">
              <p className="text-sm text-muted-foreground">Saved value</p>
              <Button type="button" variant="outline" size="sm" onClick={() => onChange({})}>
                Replace saved value
              </Button>
            </div>
          ) : (
            <Input
              id={inputId}
              type="password"
              data-sensitive-field
              autoComplete="new-password"
              className="ph-no-capture"
              value={typeof value === "string" ? value : ""}
              placeholder={keep ? "Saved value" : placeholder}
              onChange={(event) => onChange(event.target.value || null)}
            />
          )}
          <div className="flex gap-2">
            {!keep && hasSavedValue && (
              <Button type="button" variant="outline" size="sm" onClick={() => onChange(savedValue)}>
                Keep saved value
              </Button>
            )}
            {value != null && (
              <Button type="button" variant="outline" size="sm" onClick={() => onChange(null)}>
                Clear value
              </Button>
            )}
          </div>
          {error && !keep && <p className="text-xs text-red-500">{error}</p>}
        </>
      )}
    </div>
  );
}
