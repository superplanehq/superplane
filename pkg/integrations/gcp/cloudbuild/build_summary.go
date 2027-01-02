package cloudbuild

const buildSummaryDocumentation = "The build summary contains only these fields when Cloud Build returns them as strings: " +
	"`id`, `name`, `projectId`, `status`, `buildTriggerId`, `logUrl`, `createTime`, `startTime`, and `finishTime`. " +
	"The summary omits build steps, build options, and substitutions."

// buildSummary keeps new provider fields private by default.
func buildSummary(build map[string]any) map[string]any {
	summary := map[string]any{}
	for _, field := range []string{
		"id", "name", "projectId", "status", "buildTriggerId", "logUrl", "createTime", "startTime", "finishTime",
	} {
		if value, ok := build[field].(string); ok {
			summary[field] = value
		}
	}
	return summary
}
