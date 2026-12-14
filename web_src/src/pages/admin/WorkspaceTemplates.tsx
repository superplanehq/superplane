import {
  workspaceTemplatesListTemplateRepositories,
  workspaceTemplatesRefreshStandardLibrary,
  workspaceTemplatesRegisterTemplateRepository,
  workspaceTemplatesWithdrawTemplateRepository,
} from "@/api-client/sdk.gen";
import type { FactoriesWorkspaceTemplate } from "@/api-client/types.gen";
import { Input } from "@/components/Input/input";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { getApiErrorMessage } from "@/lib/errors";
import { useEffect, useState, type FormEvent } from "react";

const STANDARD_LIBRARY_REPOSITORY = "superplanehq/stdlib";

function useWorkspaceTemplates() {
  const [templates, setTemplates] = useState<FactoriesWorkspaceTemplate[]>([]);
  const [repository, setRepository] = useState(STANDARD_LIBRARY_REPOSITORY);
  const [sha, setSHA] = useState("");
  const [error, setError] = useState("");
  const [pending, setPending] = useState(true);
  const [loadAttempt, setLoadAttempt] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setPending(true);
    setError("");
    workspaceTemplatesListTemplateRepositories({ signal: controller.signal })
      .then(({ data }) => setTemplates(data.templates ?? []))
      .catch((cause) => {
        if (!controller.signal.aborted) setError(getApiErrorMessage(cause, "Could not load workspace templates."));
      })
      .finally(() => {
        if (!controller.signal.aborted) setPending(false);
      });
    return () => controller.abort();
  }, [loadAttempt]);

  const register = async (event: FormEvent) => {
    event.preventDefault();
    setPending(true);
    setError("");
    try {
      const { data } = await workspaceTemplatesRegisterTemplateRepository({
        body: { repository: repository.trim(), sha: sha.trim() },
      });
      replaceRepositoryTemplates(repository.trim().toLowerCase(), data.templates ?? []);
      setSHA("");
    } catch (cause) {
      setError(getApiErrorMessage(cause, "Could not register the template repository."));
    } finally {
      setPending(false);
    }
  };

  async function refreshStandardLibrary(expectedSha: string) {
    setPending(true);
    setError("");
    try {
      const { data } = await workspaceTemplatesRefreshStandardLibrary({ body: { expectedSha } });
      replaceRepositoryTemplates(STANDARD_LIBRARY_REPOSITORY, data.templates ?? []);
    } catch (cause) {
      setError(getApiErrorMessage(cause, "Could not refresh the standard library templates."));
    } finally {
      setPending(false);
    }
  }

  function replaceRepositoryTemplates(name: string, entries: FactoriesWorkspaceTemplate[]) {
    setTemplates((current) => [...current.filter((entry) => entry.repository !== name), ...entries]);
  }

  async function withdraw(fullName: string) {
    setPending(true);
    setError("");
    try {
      const [owner, name] = fullName.split("/");
      await workspaceTemplatesWithdrawTemplateRepository({ path: { owner, repository: name } });
      replaceRepositoryTemplates(fullName, []);
    } catch (cause) {
      setError(getApiErrorMessage(cause, "Could not withdraw the template repository."));
    } finally {
      setPending(false);
    }
  }

  const repositories = [
    ...new Set(templates.map((entry) => entry.repository).filter((name): name is string => !!name)),
  ].sort();
  return {
    templates,
    repositories,
    repository,
    setRepository,
    sha,
    setSHA,
    error,
    pending,
    reload: () => setLoadAttempt((attempt) => attempt + 1),
    register,
    refreshStandardLibrary,
    withdraw,
  };
}

export function WorkspaceTemplates() {
  const {
    templates,
    repositories,
    repository,
    setRepository,
    sha,
    setSHA,
    error,
    pending,
    reload,
    register,
    refreshStandardLibrary,
    withdraw,
  } = useWorkspaceTemplates();
  return (
    <section className="space-y-6 py-6" aria-labelledby="workspace-templates-heading">
      <div>
        <h2 id="workspace-templates-heading" className="text-base font-semibold">
          Workspace templates
        </h2>
        <p className="mt-1 text-sm text-muted-foreground">
          Register a reviewed commit from the SuperPlane standard library or a public GitHub repository.
        </p>
      </div>
      <form onSubmit={register} className="max-w-xl space-y-3">
        <div className="space-y-1">
          <Label htmlFor="template-repository">GitHub repository</Label>
          <Input
            id="template-repository"
            value={repository}
            onChange={(event) => setRepository(event.target.value)}
            placeholder="owner/repository"
            required
          />
        </div>
        <div className="space-y-1">
          <Label htmlFor="template-revision">Reviewed commit SHA</Label>
          <Input
            id="template-revision"
            value={sha}
            onChange={(event) => setSHA(event.target.value)}
            pattern="[0-9a-fA-F]{40}"
            minLength={40}
            maxLength={40}
            required
          />
        </div>
        <Button type="submit" disabled={pending}>
          Register repository
        </Button>
      </form>
      {error && (
        <div role="alert" className="flex items-center gap-2 text-sm text-destructive">
          {error}
          <Button variant="outline" size="sm" onClick={reload} disabled={pending}>
            Reload list
          </Button>
        </div>
      )}
      {pending && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading workspace templates...
        </p>
      )}
      {!pending && !error && !repositories.length && (
        <p className="text-sm text-muted-foreground">No registered repositories.</p>
      )}
      {repositories.map((name) => {
        const entries = templates.filter((entry) => entry.repository === name);
        const currentSha = entries[0].sha;
        return (
          <div key={name} className="space-y-2 border-t pt-4">
            <h3 className="font-semibold">{name}</h3>
            <code className="break-all text-xs">{currentSha}</code>
            <ul className="space-y-2">
              {entries.map((entry) => (
                <li key={entry.handle} className="text-sm">
                  <code>{entry.handle}</code> · {entry.manifestPath}
                  <p className="text-muted-foreground">{entry.description}</p>
                </li>
              ))}
            </ul>
            <div className="flex flex-wrap gap-2">
              {name === STANDARD_LIBRARY_REPOSITORY && currentSha && (
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={pending}
                  onClick={() => void refreshStandardLibrary(currentSha)}
                >
                  Refresh templates
                </Button>
              )}
              <Button type="button" variant="outline" size="sm" disabled={pending} onClick={() => void withdraw(name)}>
                Withdraw repository
              </Button>
            </div>
          </div>
        );
      })}
    </section>
  );
}
