import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useFactoryConfigurationReadOnly } from "@/hooks/useFactoryConfigurationReadOnly";
import { useId } from "react";
import { FactoryConfigurationReadOnlyFields } from "../components/FactoryConfigurationNotice";
import { useOptionalFactoriesLayout } from "../layout/factoriesLayoutContext";
import type { CustomAutomationTrigger } from "../lib/customAutomation";

import { canonicalRepository, prOpenedRepositoryError } from "../lib/prOpenedRepositories";

export function CustomAutomationPROpenedFields({
  trigger,
  onChange,
  repositories,
  repositoriesLoading,
}: {
  trigger: CustomAutomationTrigger;
  onChange: (patch: Partial<CustomAutomationTrigger>) => void;
  repositories: string[];
  repositoriesLoading: boolean;
}) {
  const includeDraftsId = useId();
  const onlyOrgMembersId = useId();
  const repositoryModeId = useId();
  const readOnly = useFactoryConfigurationReadOnly();
  const provider = useOptionalFactoriesLayout()?.factory?.onboarding?.vcsProvider;
  const unsupported = Boolean(provider && provider !== "github");
  const selected = trigger.repositories;
  const eligible = new Set(repositories.map(canonicalRepository));
  const choices = [...repositories, ...(selected ?? []).filter((name) => !eligible.has(canonicalRepository(name)))];
  const checked = new Set((selected ?? []).map(canonicalRepository));
  const repositoryError = prOpenedRepositoryError(selected, repositories, repositoriesLoading);

  return (
    <FactoryConfigurationReadOnlyFields className="flex flex-col gap-3 border-t border-border px-4 py-4">
      <div className="flex flex-col gap-2">
        <Label htmlFor={repositoryModeId}>Repositories</Label>
        <Select
          value={selected === undefined ? "all" : "selected"}
          disabled={readOnly}
          onValueChange={(mode: string) => onChange({ repositories: mode === "all" ? undefined : [] })}
        >
          <SelectTrigger id={repositoryModeId} className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">All workspace repositories</SelectItem>
            <SelectItem value="selected">Selected repositories</SelectItem>
          </SelectContent>
        </Select>
        {selected !== undefined && (
          <>
            <div
              role="group"
              aria-label="Selected repositories"
              className="flex max-h-48 flex-col gap-2 overflow-y-auto"
            >
              {choices.map((name) => {
                const key = canonicalRepository(name);
                const id = `${repositoryModeId}-${key}`;
                return (
                  <Label key={key} htmlFor={id} className="flex items-center gap-2 font-normal">
                    <Checkbox
                      id={id}
                      checked={checked.has(key)}
                      onChange={(event) =>
                        onChange({
                          repositories: event.target.checked
                            ? [...selected, name]
                            : selected.filter((repo) => canonicalRepository(repo) !== key),
                        })
                      }
                    />
                    {name}
                    {!repositoriesLoading && !eligible.has(key) ? " (Unavailable)" : ""}
                  </Label>
                );
              })}
            </div>
            {repositoryError && (
              <p className="text-sm text-muted-foreground" role="status">
                {repositoryError}
              </p>
            )}
          </>
        )}
      </div>
      <Label htmlFor={includeDraftsId} className="flex items-center gap-2">
        <Checkbox
          id={includeDraftsId}
          checked={trigger.includeDrafts ?? false}
          onChange={(event) => onChange({ includeDrafts: event.target.checked })}
        />
        Include draft pull requests
      </Label>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={onlyOrgMembersId} className="flex items-center gap-2">
          <Checkbox
            id={onlyOrgMembersId}
            checked={trigger.onlyOrgMembers ?? false}
            disabled={unsupported && !trigger.onlyOrgMembers}
            onChange={(event) => onChange({ onlyOrgMembers: event.target.checked })}
          />
          Only authors with repository access
        </Label>
      </div>
    </FactoryConfigurationReadOnlyFields>
  );
}
