package gitlab

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type runnerAction struct {
	name, description string
	fields            []configuration.Field
	definition        core.ActionCallDefinition
	perform           gitLabCall
}

func (a runnerAction) Name() string                              { return "gitlab." + a.name }
func (a runnerAction) Description() string                       { return a.description }
func (a runnerAction) Configuration() []configuration.Field      { return a.fields }
func (a runnerAction) CallDefinition() core.ActionCallDefinition { return a.definition }
func (a runnerAction) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}

var (
	mergeRequestDiffSchema = core.ObjectCallSchema("GitLabMergeRequestDiff", map[string]any{
		"old_path": stringType, "new_path": stringType, "diff": stringType,
		"new_file": boolType, "renamed_file": boolType, "deleted_file": boolType, "collapsed": boolType, "too_large": boolType,
	}, "old_path", "new_path", "diff", "collapsed", "too_large")
	mergeRequestDiscussionSchema = core.ObjectCallSchema("GitLabMergeRequestDiscussion", map[string]any{
		"id": stringType, "individual_note": boolType, "notes": nullable(arrayOf(noteSchema)),
	}, "id", "individual_note", "notes")
	jobSchema = core.ObjectCallSchema("GitLabJob", map[string]any{
		"id": numberType, "status": stringType, "name": stringType, "stage": stringType, "ref": stringType,
		"web_url": stringType, "failure_reason": stringType, "allow_failure": boolType,
		"pipeline": core.ObjectCallSchema("GitLabJobPipeline", map[string]any{"id": numberType, "status": stringType, "project_id": numberType}, "id"),
	}, "id", "status", "name", "stage", "web_url")
	jobLogSchema     = core.ObjectCallSchema("GitLabJobLog", map[string]any{"content": stringType, "truncated": boolType}, "content", "truncated")
	jobArchiveSchema = core.ObjectCallSchema("GitLabJobArtifacts", map[string]any{"base64": stringType, "bytes": numberType}, "base64", "bytes")
)

func (*GitLab) RunnerActions() []core.CallableIntegrationAction {
	mergeRequest := requiredText("mergeRequestIid", "Merge request IID")
	pipeline := requiredText("pipeline", "Pipeline ID")
	job := requiredText("jobId", "Job ID")
	deployment := requiredText("deploymentId", "Deployment ID")
	return []core.CallableIntegrationAction{
		projectAction("getMergeRequest", "Read a merge request and its current merge state.", reads(mergeRequestSchema), []configuration.Field{mergeRequest},
			func(ctx core.ActionCallContext, client *Client, project string, input map[string]any) (any, error) {
				return client.GetMergeRequest(ctx.Context, project, input[mergeRequest.Name].(string))
			}),
		pagedAction[MergeRequest]("listMergeRequests", "List merge requests. Filter by state or search text.", "GitLabMergeRequestPage", mergeRequestSchema,
			[]configuration.Field{optionalText("state", "State"), optionalText("search", "Search text")}, []string{"state", "search"}, "merge_requests"),
		pagedAction[MergeRequestDiff]("getMergeRequestDiffs", "List merge request diffs. GitLab can omit collapsed or oversized diffs.", "GitLabMergeRequestDiffPage", mergeRequestDiffSchema,
			[]configuration.Field{mergeRequest}, nil, "merge_requests", "$mergeRequestIid", "diffs"),
		pagedAction[MergeRequestDiscussion]("listMergeRequestDiscussions", "List discussions on a merge request.", "GitLabMergeRequestDiscussionPage", mergeRequestDiscussionSchema,
			[]configuration.Field{mergeRequest}, nil, "merge_requests", "$mergeRequestIid", "discussions"),
		pagedAction[Issue]("listIssues", "List project issues. Filter by state, labels, or search text.", "GitLabIssuePage", issueSchema,
			[]configuration.Field{optionalText("state", "State"), optionalText("labels", "Comma-separated labels"), optionalText("search", "Search text")}, []string{"state", "labels", "search"}, "issues"),
		pagedAction[Pipeline]("listPipelines", "List pipelines. Filter by ref or status.", "GitLabPipelinePage", pipelineSchema,
			[]configuration.Field{optionalText("ref", "Ref"), optionalText("status", "Status")}, []string{"ref", "status"}, "pipelines"),
		projectAction("retryPipeline", "Retry failed or canceled pipeline jobs. Use getPipeline to read the resulting state.", writes(pipelineOperationSchema), []configuration.Field{pipeline},
			func(ctx core.ActionCallContext, client *Client, project string, input map[string]any) (any, error) {
				result, err := fetchProjectResult[Pipeline](ctx.Context, client, http.MethodPost, project, "pipelines", input[pipeline.Name].(string), "retry")
				if err != nil {
					return nil, err
				}
				return pipelineOperation(project, result)
			}),
		projectAction("cancelPipeline", "Request pipeline cancellation and read its current state. Use getPipeline to confirm cancellation.", writes(pipelineOperationSchema), []configuration.Field{pipeline},
			func(ctx core.ActionCallContext, client *Client, project string, input map[string]any) (any, error) {
				id, _ := strconv.Atoi(input[pipeline.Name].(string))
				if err := client.CancelPipeline(ctx.Context, project, id); err != nil {
					return nil, err
				}
				result, err := client.GetPipeline(project, id)
				if err != nil {
					return nil, err
				}
				return pipelineOperation(project, result)
			}),
		projectAction("getJob", "Read a job and its current state.", reads(jobSchema), []configuration.Field{job},
			func(ctx core.ActionCallContext, c *Client, p string, input map[string]any) (any, error) {
				return fetchProjectResult[Job](ctx.Context, c, http.MethodGet, p, "jobs", input[job.Name].(string))
			}),
		pagedAction[Job]("listPipelineJobs", "List jobs in a pipeline.", "GitLabJobPage", jobSchema,
			[]configuration.Field{pipeline}, nil, "pipelines", "$pipeline", "jobs"),
		projectAction("getJobLogs", "Read the first 128 KiB of a job log. Check truncated before using the result.", reads(jobLogSchema), []configuration.Field{job},
			func(ctx core.ActionCallContext, c *Client, p string, input map[string]any) (any, error) {
				return c.getJobLogs(ctx.Context, p, input[job.Name].(string))
			}),
		projectAction("getJobArtifacts", "Read the job artifact archive as base64. Archives over 512 KiB fail.", reads(jobArchiveSchema), []configuration.Field{job},
			func(ctx core.ActionCallContext, c *Client, p string, input map[string]any) (any, error) {
				return c.getJobArtifacts(ctx.Context, p, input[job.Name].(string))
			}),
		jobMutation("retryJob", "Retry a job. Use getJob with the returned job ID to read its state.", "retry", job),
		jobMutation("cancelJob", "Request job cancellation. Use getJob to confirm the result.", "cancel", job),
		projectAction("getDeployment", "Read the current state of a deployment.", reads(deploymentSchema), []configuration.Field{deployment},
			func(ctx core.ActionCallContext, c *Client, p string, input map[string]any) (any, error) {
				return fetchProjectResult[Deployment](ctx.Context, c, http.MethodGet, p, "deployments", input[deployment.Name].(string))
			}),
	}
}

func pipelineOperation(project string, pipeline *Pipeline) (any, error) {
	if pipeline.ID <= 0 || pipeline.Status == "" {
		return nil, fmt.Errorf("GitLab did not return a pipeline reference and state")
	}
	webURL := pipeline.WebURL
	if webURL == "" {
		webURL = pipeline.URL
	}
	return map[string]any{"project": project, "pipeline": strconv.Itoa(pipeline.ID), "web_url": webURL, "status": pipeline.Status}, nil
}

func jobMutation(name, description, operation string, job configuration.Field) runnerAction {
	return projectAction(name, description, writes(jobSchema), []configuration.Field{job},
		func(ctx core.ActionCallContext, client *Client, project string, input map[string]any) (any, error) {
			result, err := fetchProjectResult[Job](ctx.Context, client, http.MethodPost, project, "jobs", input[job.Name].(string), operation)
			if err != nil {
				return nil, err
			}
			if result.ID <= 0 || result.Status == "" {
				return nil, fmt.Errorf("GitLab did not return a job reference and state")
			}
			return result, nil
		})
}

func projectAction(name, description string, definition core.ActionCallDefinition, fields []configuration.Field, call func(core.ActionCallContext, *Client, string, map[string]any) (any, error)) runnerAction {
	return runnerAction{name, description, append([]configuration.Field{requiredText("project", "Project ID")}, fields...), definition,
		func(ctx core.ActionCallContext) (any, error) {
			client, err := NewClient(ctx.HTTP, ctx.Integration)
			if err != nil {
				return nil, err
			}
			input := ctx.Configuration.(map[string]any)
			return call(ctx, client, input["project"].(string), input)
		}}
}

func pagedAction[T any](name, description, title string, itemSchema map[string]any, fields []configuration.Field, filters []string, path ...string) runnerAction {
	schema := core.ObjectCallSchema(title, map[string]any{"items": arrayOf(itemSchema), "nextPage": numberType}, "items")
	fields = append(fields, pageNumberField("page", "Page number", 1, maxProjectPage), pageNumberField("perPage", "Page size", 20, 100))
	return projectAction(name, description+" Pass nextPage to read the next page.", reads(schema), fields,
		func(ctx core.ActionCallContext, client *Client, project string, input map[string]any) (any, error) {
			page, err := strconv.Atoi(fmt.Sprint(input["page"]))
			if err != nil {
				return nil, invalidGitLabInput("Enter a whole page number.")
			}
			perPage, err := strconv.Atoi(fmt.Sprint(input["perPage"]))
			if err != nil {
				return nil, invalidGitLabInput("Enter a whole page size.")
			}
			query := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)}}
			for _, key := range filters {
				if value, ok := input[key].(string); ok {
					query.Set(key, value)
				}
			}
			segments := make([]string, len(path))
			for i, segment := range path {
				segments[i] = segment
				if segment[0] == '$' {
					segments[i] = input[segment[1:]].(string)
				}
			}
			return fetchProjectPage[T](ctx.Context, client, project, query, segments...)
		})
}

func requiredText(name, label string) configuration.Field {
	return configuration.Field{Name: name, Label: label, Type: configuration.FieldTypeString, Required: true}
}

func optionalText(name, label string) configuration.Field {
	return configuration.Field{Name: name, Label: label, Type: configuration.FieldTypeString}
}

func pageNumberField(name, label string, defaultValue, max int) configuration.Field {
	min := 1
	return configuration.Field{Name: name, Label: label, Type: configuration.FieldTypeNumber, Default: defaultValue,
		TypeOptions: &configuration.TypeOptions{Number: &configuration.NumberTypeOptions{Min: &min, Max: &max}}}
}
