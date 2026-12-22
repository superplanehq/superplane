package runner

import "fmt"

// BuildJavaScriptStep keeps JavaScript execution identical across agent providers.
func BuildJavaScriptStep(number int, original, dispatched AgentStep, nodeDirectory string) (TaskFile, TaskCommand) {
	name := AgentStepSlug(number, original.Name) + ".mjs"
	return TaskFile{
		Path: "steps/" + name, Content: stringPtrValue(dispatched.Command), Mode: "0644",
	}, TaskCommand{
		Name: AgentStepLabel(original.Name, name),
		Command: WrapAgentStepCommand(WrapCommandInWorkingDirectory(
			EffectiveWorkingDirectory(nodeDirectory, original.WorkingDirectory),
			fmt.Sprintf(`node "$SUPERPLANE_TASK_DIR/steps/%s"`, name),
		)),
		Kind: LiveLogKindJavaScript, Preview: LiveLogText(stringPtrValue(original.Command)),
	}
}

// AppendJavaScriptSDK supplies a local package without installing dependencies.
func AppendJavaScriptSDK(steps []AgentStep, files []TaskFile) []TaskFile {
	for _, step := range steps {
		if NormalizeAgentStepType(step.Type) != AgentStepJavaScript {
			continue
		}
		files = appendUniqueTaskFiles(files, GlobalMCPFiles()...)
		return appendUniqueTaskFiles(files,
			TaskFile{Path: "node_modules/@superplane/sdk/package.json", Content: `{"name":"@superplane/sdk","type":"module","exports":"./index.mjs"}`, Mode: "0644"},
			TaskFile{Path: "node_modules/@superplane/sdk/index.mjs", Content: `export { superplane as default, SuperPlane, SuperPlaneError } from "../../../superplane_mcp/sdk.js";`, Mode: "0644"},
		)
	}
	return files
}
