import { useId, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { isSavedNodeValue } from "@/lib/saved-node-values";
import { SecretKeyFieldRenderer, type SecretKeyRefValue } from "./SecretKeyFieldRenderer";
import type { FieldRendererProps } from "./types";

type Props = Pick<FieldRendererProps, "field" | "value" | "onChange" | "readOnly" | "allowExpressions"> & {
  organizationId?: string;
  isRequired: boolean;
  savedValue: unknown;
  error?: string;
};

export function SensitiveSecretKeyField({
  field,
  value,
  onChange,
  readOnly,
  allowExpressions,
  organizationId,
  isRequired,
  savedValue,
  error,
}: Props) {
  const inputId = useId();
  const [mode, setMode] = useState<"secret" | "expression">();
  const keep = isSavedNodeValue(value);
  const label = field.label || field.name;
  const showExpression = shouldShowExpression(allowExpressions, mode, value);

  if (readOnly) {
    return (
      <div className="space-y-2">
        <Label>{label}</Label>
        <p className="text-sm text-muted-foreground">{value == null ? "No saved value" : "Saved value"}</p>
      </div>
    );
  }

  return (
    <div className="space-y-2" data-sensitive-field>
      <Label htmlFor={showExpression ? inputId : undefined}>
        {label}
        {isRequired && " *"}
      </Label>
      {keep && <p className="text-sm text-muted-foreground">Saved value</p>}
      {showExpression ? (
        <CredentialExpressionInput id={inputId} label={`${label} expression`} value={value} onChange={onChange} />
      ) : (
        <SecretKeyFieldRenderer
          field={{ ...field, placeholder: "Select an organization secret" }}
          organizationId={organizationId ?? ""}
          isRequired={isRequired || keep}
          value={secretKeyReference(value)}
          onChange={(next = undefined) => onChange(next || null)}
        />
      )}
      <CredentialActions
        keep={keep}
        savedValue={savedValue}
        canClear={canClearCredential(value, field.togglable, isRequired)}
        onChange={onChange}
        setSecretMode={() => setMode("secret")}
      >
        {allowExpressions && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => setMode(showExpression ? "secret" : "expression")}
          >
            {showExpression ? "Select secret" : "Use expression"}
          </Button>
        )}
      </CredentialActions>
      {error && !keep && <p className="text-xs text-red-500">{error}</p>}
      {field.description && <p className="text-xs text-muted-foreground">{field.description}</p>}
    </div>
  );
}

function canClearCredential(value: unknown, togglable: boolean | undefined, isRequired: boolean): boolean {
  return value != null || (value === undefined && togglable === true && !isRequired);
}

function shouldShowExpression(
  allowExpressions: boolean | undefined,
  mode: "secret" | "expression" | undefined,
  value: unknown,
): boolean {
  return Boolean(allowExpressions) && (mode ? mode === "expression" : typeof value === "string");
}

function CredentialActions({
  keep,
  savedValue,
  canClear,
  onChange,
  setSecretMode,
  children,
}: {
  keep: boolean;
  savedValue: unknown;
  canClear: boolean;
  onChange: Props["onChange"];
  setSecretMode: () => void;
  children: ReactNode;
}) {
  const replace = (next: unknown) => {
    setSecretMode();
    onChange(next);
  };
  return (
    <div className="flex flex-wrap gap-2">
      {children}
      {!keep && isSavedNodeValue(savedValue) && (
        <Button type="button" variant="outline" size="sm" onClick={() => replace(savedValue)}>
          Keep saved value
        </Button>
      )}
      {canClear && (
        <Button type="button" variant="outline" size="sm" onClick={() => replace(null)}>
          Clear value
        </Button>
      )}
    </div>
  );
}

function secretKeyReference(value: unknown): SecretKeyRefValue {
  return value && typeof value === "object" && "secret" in value && "key" in value
    ? (value as SecretKeyRefValue)
    : undefined;
}

function CredentialExpressionInput({
  id,
  label,
  value,
  onChange,
}: {
  id: string;
  label: string;
  value: unknown;
  onChange: Props["onChange"];
}) {
  const [draft, setDraft] = useState<string>();
  const expression = draft ?? (typeof value === "string" ? value : "");
  const trimmed = expression.trim();
  const whole = trimmed.match(/^\{\{([\s\S]+?)\}\}/);
  const valid = whole?.[0] === trimmed && Boolean(whole[1].trim());
  return (
    <>
      <Input
        id={id}
        aria-label={label}
        autoComplete="off"
        className="ph-no-capture"
        value={expression}
        placeholder="{{ expression }}"
        onChange={(event) => setDraft(event.target.value)}
        onBlur={() => {
          if (draft === undefined || !valid) return;
          onChange(trimmed);
          setDraft(undefined);
        }}
      />
      {draft !== undefined && !valid && (
        <p className="text-xs text-muted-foreground">Enter one expression inside {"{{ }}"}.</p>
      )}
    </>
  );
}
