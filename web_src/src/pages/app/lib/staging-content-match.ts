import { hasDraftVersusLiveConsoleDiff } from "../draftConsoleDiff";
import { consoleSpecFromYaml, fetchRepositorySpecFileContent } from "./repository-spec-files";
import { CONSOLE_YAML_PATH } from "./workflow-spec-paths";

export async function matchesCommittedConsoleYaml(
  canvasId: string,
  versionId: string,
  nextConsoleYaml: string,
): Promise<boolean> {
  try {
    const committedYaml = await fetchRepositorySpecFileContent(canvasId, CONSOLE_YAML_PATH, versionId, false);
    const committed = consoleSpecFromYaml(committedYaml);
    const next = consoleSpecFromYaml(nextConsoleYaml);
    if (!committed || !next) {
      return committedYaml === nextConsoleYaml;
    }

    return !hasDraftVersusLiveConsoleDiff(committed, next);
  } catch {
    return false;
  }
}
