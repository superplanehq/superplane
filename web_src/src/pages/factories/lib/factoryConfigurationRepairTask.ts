import type { FactoriesFactoryConfigurationSourceSnapshot } from "@/api-client";
import {
  factoryConfigurationCommitUrl,
  factoryConfigurationFailure,
  factoryConfigurationSourceFileUrl,
  factoryConfigurationSourceProvider,
  type FactoryConfigurationSourceState,
} from "./factoryConfigurationSource";

export function factoryConfigurationRepairTask(source: FactoryConfigurationSourceState) {
  const failure = factoryConfigurationFailure(source) ?? source;
  const attempt = failure.latestAttempt;
  const failedSource = attempt?.source ?? failure.source;
  const commit = attempt?.commit || failure.attemptedCommit;
  const diagnostics = failure.diagnostics?.length ? failure.diagnostics : (attempt?.diagnostics ?? []);
  const description = [
    "Repair this factory's repository YAML so configuration sync succeeds.",
    "",
    "## Current configuration source",
    ...configurationSourceDetails(source.source),
    `- Sync status: ${source.status || "unknown"}`,
  ];

  if (!sameConfigurationSource(source.source, failedSource)) {
    description.push("", "## Source of the failed sync", ...configurationSourceDetails(failedSource, commit));
  }

  description.push(
    "",
    "## Failed sync attempt",
    `- Attempt ID: ${attempt?.id || source.latestAttemptId || "unavailable"}`,
    `- Outcome: ${attempt?.outcome || failure.status || "failed"}`,
    `- Trigger: ${attempt?.trigger || "unavailable"}`,
    `- Commit: ${commit || "unavailable"}`,
    `- Commit URL: ${factoryConfigurationCommitUrl(failedSource, commit) || "unavailable"}`,
    `- YAML at attempted revision: ${factoryConfigurationSourceFileUrl(failedSource, commit) || "unavailable"}`,
    `- Started at: ${attempt?.startedAt || failure.lastAttemptAt || "unavailable"}`,
    `- Finished at: ${attempt?.finishedAt || "unavailable"}`,
    `- Last successful commit: ${source.successfulCommit || "none"}`,
    "",
    "## Sync diagnostics",
  );

  for (const [index, diagnostic] of diagnostics.entries()) {
    const path = diagnostic.path || failedSource?.manifestPath || "unknown file";
    const coordinates = [diagnostic.line, diagnostic.column].filter(Boolean).join(":");
    const fileUrl = factoryConfigurationSourceFileUrl({ ...failedSource, manifestPath: path }, commit);
    const anchor = diagnostic.line
      ? factoryConfigurationSourceProvider(failedSource) === "bitbucket"
        ? `#lines-${diagnostic.line}`
        : `#L${diagnostic.line}`
      : "";
    description.push(
      "",
      `### Diagnostic ${index + 1}`,
      `- Location: ${path}${coordinates ? `:${coordinates}` : ""}`,
      `- YAML field: ${diagnostic.field || "unavailable"}`,
      `- File URL: ${fileUrl ? `${fileUrl}${anchor}` : "unavailable"}`,
      "",
      diagnostic.message || "No diagnostic message was recorded.",
    );
  }
  if (!diagnostics.length) description.push("No diagnostic details were recorded. Investigate the failed sync.");

  description.push(
    "",
    "## Repair instructions",
    "1. Inspect the current source branch and the factory YAML schema, documentation, and examples available in the repository.",
    "2. Read the manifest and its included YAML files. Recheck the diagnostics against the latest branch before making changes.",
    "3. Make the smallest YAML change that fixes the errors. Preserve unrelated stages, automations, bindings, prompts, and settings.",
    "4. Use automations and settings supported by this factory's Git provider. Do not switch providers to bypass validation.",
    "5. Validate the complete configuration with the repository's existing YAML validation workflow. Report any validation you cannot run.",
    "6. Open a pull request against the current configuration source branch. Explain the error, repair, and validation results.",
    "7. After merge, confirm configuration sync succeeds. If automatic sync does not run, select Sync now in Repository sync.",
    "",
    "Do not push directly to the source branch or disable sync.",
    "If the source differs from the primary repository, use its writable context checkout.",
    "If that checkout is missing, request the source as a writable context repository before implementation.",
  );

  return { title: "Fix factory YAML sync errors", description: description.join("\n") };
}

function configurationSourceDetails(source?: FactoriesFactoryConfigurationSourceSnapshot, commit?: string) {
  return [
    `- Provider: ${factoryConfigurationSourceProvider(source) === "bitbucket" ? "Bitbucket" : "GitHub"}`,
    `- Repository: ${source?.repository || "unavailable"}`,
    `- Branch: ${source?.branch || "unavailable"}`,
    `- Manifest: ${source?.manifestPath || ".superplane/main.yml"}`,
    `- Line ID: ${source?.lineId || "unavailable"}`,
    `- YAML URL: ${factoryConfigurationSourceFileUrl(source, commit) || "unavailable"}`,
  ];
}

function sameConfigurationSource(
  current?: FactoriesFactoryConfigurationSourceSnapshot,
  failed?: FactoriesFactoryConfigurationSourceSnapshot,
) {
  return (
    factoryConfigurationSourceProvider(current) === factoryConfigurationSourceProvider(failed) &&
    current?.repository === failed?.repository &&
    current?.branch === failed?.branch &&
    current?.manifestPath === failed?.manifestPath &&
    current?.lineId === failed?.lineId
  );
}
