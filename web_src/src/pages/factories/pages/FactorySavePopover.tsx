import { useEffect, useState } from "react";
import { MultiFileDiff } from "@pierre/diffs/react";
import { ChevronDown, GitBranch, GitPullRequest, ExternalLink } from "lucide-react";
import {
  factoriesOpenFactoryConfigurationPullRequest,
  type FactoryLineStageConfiguration,
  type FactoriesOpenFactoryConfigurationPullRequestResponse,
} from "@/api-client";
import { useTheme } from "@/contexts/useTheme";
import { Button } from "@/components/ui/button";
import { LoadingButton } from "@/components/ui/loading-button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { getApiErrorMessage } from "@/lib/errors";
import { withOrganizationHeader } from "@/lib/withOrganizationHeader";
import { getCanvasYamlDiffOptions } from "@/pages/app/canvasYamlDiffOptions";
import { Popover, PopoverContent, PopoverTrigger } from "@/ui/popover";
import { useFactoriesLayout } from "../layout/factoriesLayoutContext";

import type { useFactoryPullRequestTarget } from "./useFactoryPullRequestTarget";

type SaveProps = {
  target: NonNullable<ReturnType<typeof useFactoryPullRequestTarget>>;
  stageConfiguration: FactoryLineStageConfiguration;
  conflict: boolean;
  onOpenChange: (open: boolean) => void;
  onApply: () => void;
  onComplete: () => void;
};

export function FactorySavePopover(props: SaveProps) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [link, setLink] = useState("");
  const changeOpen = (next: boolean) => {
    if (busy) return;
    setOpen(next);
    props.onOpenChange(next);
    if (!next && link) props.onComplete();
  };
  return (
    <Popover modal open={open} onOpenChange={changeOpen}>
      <PopoverTrigger asChild>
        <Button type="button" size="sm">
          Save changes <ChevronDown aria-hidden className="size-3.5" />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align="end"
        sideOffset={8}
        collisionPadding={12}
        aria-label="Save factory changes"
        className="max-h-[var(--radix-popover-content-available-height)] w-[min(38rem,calc(100vw-24px))] overflow-auto p-5 shadow-xl"
      >
        {link ? (
          <div className="space-y-3">
            <h2 className="font-semibold">Draft pull request opened</h2>
            <p className="text-sm text-muted-foreground">
              {props.target.synced
                ? "The factory will update after you merge and sync the changes."
                : "The live factory has not changed. Apply the merged YAML or enable repository sync to update it."}
            </p>
            <div className="flex justify-end gap-2">
              <Button variant="outline" onClick={() => changeOpen(false)}>
                Done
              </Button>
              <Button asChild>
                <a href={link} target="_blank" rel="noreferrer">
                  View pull request
                  <ExternalLink aria-hidden />
                </a>
              </Button>
            </div>
          </div>
        ) : (
          open && (
            <ReviewChanges
              {...props}
              busy={busy}
              setBusy={setBusy}
              onCreated={setLink}
              onApply={() => {
                changeOpen(false);
                props.onApply();
              }}
            />
          )
        )}
      </PopoverContent>
    </Popover>
  );
}

function ReviewChanges({
  target,
  stageConfiguration,
  onApply,
  conflict,
  busy,
  setBusy,
  onCreated,
}: SaveProps & { busy: boolean; setBusy: (busy: boolean) => void; onCreated: (url: string) => void }) {
  const { factoryId, organizationId } = useFactoriesLayout();

  const { repository, baseBranch, lineId, synced } = target;
  const [branch, setBranch] = useState(() => "factory/stages-" + crypto.randomUUID().slice(0, 8));
  const [description, setDescription] = useState("Update factory stages");
  const [draft] = useState(() => ({ lineId, repository, baseBranch, stageConfiguration }));
  const { preview, error, setError } = useConfigurationPreview(draft);

  async function submit() {
    if (!preview?.previewToken || busy || conflict) return;
    setBusy(true);
    setError("");
    try {
      const { data } = await factoriesOpenFactoryConfigurationPullRequest(
        withOrganizationHeader({
          organizationId,
          path: { factoryId },
          body: {
            ...draft,
            branch: branch.trim(),
            description,
            previewToken: preview.previewToken,
          },
        }),
      );
      if (!data?.url) throw new Error("Missing pull request link.");
      onCreated(data.url);
    } catch (reason) {
      setError(getApiErrorMessage(reason, "Could not open the pull request. Try again."));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="space-y-4">
      <div>
        <h2 className="flex items-center gap-2 font-semibold">
          <GitPullRequest className="size-4" aria-hidden />
          New draft pull request
        </h2>
        <p className="mt-1 text-sm text-muted-foreground">
          {repository} · {baseBranch}
        </p>
      </div>
      <div className="space-y-2">
        <Label htmlFor="factory-pr-branch">Branch name</Label>
        <div className="relative">
          <GitBranch className="absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden />
          <Input
            className="pl-9 font-mono"
            id="factory-pr-branch"
            value={branch}
            onChange={(e) => setBranch(e.target.value)}
            disabled={busy}
          />
        </div>
      </div>
      <YamlChanges preview={preview} error={error} />
      <div className="space-y-2">
        <Label htmlFor="factory-pr-message">Pull request message</Label>
        <Textarea
          id="factory-pr-message"
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          disabled={busy}
          rows={3}
        />
      </div>
      {(error || conflict) && (
        <p role="alert" className="text-sm text-destructive">
          {conflict ? "The stages changed. Reopen the editor to review the latest changes." : error}
        </p>
      )}
      <div className="flex justify-end gap-2 border-t pt-4">
        {!synced && (
          <Button type="button" variant="outline" disabled={busy || conflict} onClick={onApply}>
            Apply directly
          </Button>
        )}
        <LoadingButton
          type="button"
          loading={busy}
          loadingText="Opening…"
          disabled={!preview?.previewToken || !branch.trim() || branch.trim() === baseBranch || conflict}
          onClick={() => void submit()}
        >
          <GitPullRequest aria-hidden />
          Open pull request
        </LoadingButton>
      </div>
    </div>
  );
}

function YamlChanges({
  preview,
  error,
}: {
  preview?: FactoriesOpenFactoryConfigurationPullRequestResponse;
  error: string;
}) {
  const { resolvedTheme } = useTheme();
  return (
    <div className="space-y-2">
      <h3 className="text-sm font-medium">YAML changes</h3>
      {!preview && !error && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading changes…
        </p>
      )}
      {preview && (
        <div className="max-h-[36vh] overflow-auto rounded-md border">
          {preview.proposed?.map((file) => {
            const name = file.path ?? ".superplane/main.yml";
            const before = preview.previous?.find((entry) => entry.path === name);
            return (
              <MultiFileDiff
                key={name}
                disableWorkerPool
                oldFile={{ name, contents: before?.content ?? "", lang: "yaml" }}
                newFile={{ name, contents: file.content ?? "", lang: "yaml" }}
                options={{ ...getCanvasYamlDiffOptions(resolvedTheme), diffStyle: "unified" }}
              />
            );
          })}
        </div>
      )}
    </div>
  );
}

function useConfigurationPreview(
  draft: Pick<SaveProps["target"], "lineId" | "repository" | "baseBranch"> & {
    stageConfiguration: FactoryLineStageConfiguration;
  },
) {
  const { factoryId, organizationId } = useFactoriesLayout();
  const [preview, setPreview] = useState<FactoriesOpenFactoryConfigurationPullRequestResponse>();
  const [error, setError] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    factoriesOpenFactoryConfigurationPullRequest(
      withOrganizationHeader({
        organizationId,
        path: { factoryId },
        body: { ...draft, previewOnly: true },
        signal: controller.signal,
      }),
    )
      .then(({ data }) => {
        if (!controller.signal.aborted) setPreview(data);
      })
      .catch((reason) => {
        if (!controller.signal.aborted) setError(getApiErrorMessage(reason, "Could not preview the YAML changes."));
      });
    return () => controller.abort();
  }, [draft, organizationId, factoryId]);

  return { preview, error, setError };
}
