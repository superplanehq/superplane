import type { Monaco } from "@monaco-editor/react";
import sdkDeclarations from "../../../pkg/components/runner/superplane_mcp/sdk.d.ts?raw";

import integrationDeclarations from "../../../pkg/components/runner/superplane_mcp/generated/integrations.d.ts?raw";

const configured = new WeakSet<Monaco>();

const runnerGlobals = `declare const process: {
  env: {
    SUPERPLANE_TASK_ID?: string;
    SUPERPLANE_TASK_DIR?: string;
    REPO?: string;
    PR_NUMBER?: string;
    [name: string]: string | undefined;
  };
  cwd(): string;
};`;

export function configureAutomationJavaScript(monaco: Monaco): void {
  if (configured.has(monaco)) return;
  const { javascriptDefaults, ScriptTarget, ModuleKind } = monaco.typescript;
  javascriptDefaults.setCompilerOptions({
    ...javascriptDefaults.getCompilerOptions(),
    target: ScriptTarget.ESNext,
    module: ModuleKind.ESNext,
    allowJs: true,
    allowNonTsExtensions: true,
  });
  javascriptDefaults.addExtraLib(sdkDeclarations, "file:///node_modules/@superplane/sdk/index.d.ts");
  javascriptDefaults.addExtraLib(integrationDeclarations, "file:///node_modules/@superplane/sdk/integrations.d.ts");
  javascriptDefaults.addExtraLib(runnerGlobals, "file:///automation-runner/globals.d.ts");
  configured.add(monaco);
}
