import type { FactoriesFactory } from "@/api-client";

export function WorkspaceFirstApply({ factory }: { factory: FactoriesFactory }) {
  return (
    <main className="mx-auto w-full max-w-2xl space-y-6 px-6 py-12">
      <header className="space-y-2">
        <p className="text-sm font-medium text-muted-foreground">{factory.name}</p>
        <h1 className="workspace-page-title font-semibold">Awaiting first apply</h1>
        <p className="text-sm text-muted-foreground">
          Apply the local workspace files to configure this workspace and enable its automations.
        </p>
      </header>
      <dl className="space-y-2 text-sm">
        <div className="flex flex-wrap gap-x-3">
          <dt className="font-medium">Repository</dt>
          <dd>{factory.onboarding?.appRepository}</dd>
        </div>
      </dl>
      <ol className="list-decimal space-y-4 pl-5 text-sm">
        <li>
          Edit the files in <code>.superplane/</code> if needed.
        </li>
        <li>
          Preview your changes.
          <pre className="mt-2 overflow-x-auto rounded-md border bg-muted px-3 py-2">
            <code>superplane workspace plan --workspace {factory.key}</code>
          </pre>
        </li>
        <li>
          Apply your changes.
          <pre className="mt-2 overflow-x-auto rounded-md border bg-muted px-3 py-2">
            <code>superplane workspace apply --workspace {factory.key}</code>
          </pre>
        </li>
      </ol>
    </main>
  );
}
