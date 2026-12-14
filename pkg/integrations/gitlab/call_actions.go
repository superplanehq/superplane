package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
)

type gitLabCall func(core.ActionCallContext) (any, error)

func emitGitLabResult(ctx core.ExecutionContext, payloadType string, perform gitLabCall) error {
	result, err := perform(core.ActionCallFromExecution(ctx))
	if err != nil {
		return err
	}
	return ctx.ExecutionState.Emit(core.DefaultOutputChannel.Name, payloadType, []any{result})
}

func describeGitLabResult[T any](result T, err error, operation string) (T, error) {
	if err != nil {
		return result, fmt.Errorf("failed to %s: %w", operation, err)
	}
	return result, nil
}

func invalidGitLabInput(message string) error {
	return &core.ActionInputError{Err: errors.New(message)}
}

func hasCallField(ctx core.ActionCallContext, name string, preserveFalse bool) bool {
	input, _ := ctx.Configuration.(map[string]any)
	_, present := input[name]
	return preserveFalse && present
}

// APIError exposes the provider status without retaining the body or URL.
type APIError struct{ StatusCode int }

func (e *APIError) Error() string { return fmt.Sprintf("GitLab returned HTTP %d", e.StatusCode) }

type gitLabCallHTTP struct {
	core.HTTPContext
	status int
}

func (c *gitLabCallHTTP) Do(req *http.Request) (*http.Response, error) {
	c.status = 0
	resp, err := c.HTTPContext.Do(req)
	if err == nil && resp != nil {
		c.status = resp.StatusCode
		if resp.Body != nil {
			resp.Body = http.MaxBytesReader(nil, resp.Body, maxRunnerJSONBytes)
		}
	}
	return resp, err
}

// The same project list limits the canvas resource selector. GitLab also
// enforces current permissions when the selected credential makes the request.
func callGitLab(ctx core.ActionCallContext, action core.CallableIntegrationAction, perform gitLabCall) (any, error) {
	ctx, err := ctx.Prepare(action, action.CallDefinition())
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	input := ctx.Configuration.(map[string]any)
	if err := validateGitLabCallIDs(input); err != nil {
		return nil, err
	}
	if err := validateGitLabRefs(input); err != nil {
		return nil, err
	}
	if err := checkGitLabCallProjects(ctx.Integration, input); err != nil {
		return nil, err
	}
	providerHTTP := &gitLabCallHTTP{HTTPContext: ctx.HTTP}
	ctx.HTTP = providerHTTP
	result, err := perform(ctx)
	if err == nil {
		return result, nil
	}
	var inputErr *core.ActionInputError
	switch {
	case errors.As(err, &inputErr):
		return nil, inputErr
	case errors.Is(err, context.Canceled):
		return nil, context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return nil, context.DeadlineExceeded
	case providerHTTP.status >= 400 && providerHTTP.status <= 599:
		return nil, &APIError{StatusCode: providerHTTP.status}
	default:
		return nil, errors.New("GitLab did not complete the action")
	}
}

func validateGitLabCallIDs(input map[string]any) error {
	for _, field := range []string{"issueIid", "mergeRequestIid", "commentId", "noteId", "pipeline", "pipelineId", "jobId", "deploymentId", "milestone"} {
		value, _ := input[field].(string)
		if value == "" {
			continue
		}
		// GitLab resource identifiers are positive decimal integers. Zero is
		// also accepted for clearing a milestone.
		id, err := strconv.Atoi(value)
		if err != nil || id < 0 || (id == 0 && field != "milestone") {
			return invalidGitLabID(field)
		}
		input[field] = strconv.Itoa(id)
	}
	for _, field := range []string{"assignees", "reviewers"} {
		values, _ := input[field].([]any)
		for _, value := range values {
			id, err := strconv.Atoi(value.(string))
			if err != nil || id <= 0 {
				return invalidGitLabID(field)
			}
		}
	}
	return nil
}

func invalidGitLabID(field string) error {
	return invalidGitLabInput(fmt.Sprintf("Enter a valid GitLab ID for %s.", field))
}

func validateGitLabRefs(input map[string]any) error {
	for _, field := range []string{"tagName", "ref", "sha"} {
		value, _ := input[field].(string)
		for _, segment := range strings.Split(strings.TrimSpace(value), "/") {
			if segment == "." || segment == ".." {
				return invalidGitLabInput("Enter a valid GitLab ref or tag name.")
			}
		}
	}
	return nil
}

func checkGitLabCallProjects(connection core.IntegrationContext, input map[string]any) error {
	project, hasProject := input["project"].(string)
	projects, _ := input["projects"].([]any)
	if !hasProject && len(projects) == 0 {
		return nil
	}
	var metadata Metadata
	if err := mapstructure.Decode(connection.GetMetadata(), &metadata); err != nil {
		return fmt.Errorf("GitLab project metadata is unavailable")
	}
	allowed := make(map[string]bool, len(metadata.Projects))
	for _, project := range metadata.Projects {
		allowed[strconv.Itoa(project.ID)] = true
	}
	if hasProject && !allowed[project] {
		return invalidGitLabInput("Select a project available to the GitLab connection.")
	}
	for _, project := range projects {
		if !allowed[project.(string)] {
			return invalidGitLabInput("Select projects available to the GitLab connection.")
		}
	}
	return nil
}

func (a *CreateIssue) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*CreateIssue) CallDefinition() core.ActionCallDefinition { return writes(issueSchema) }

func (a *GetIssue) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*GetIssue) CallDefinition() core.ActionCallDefinition { return reads(issueSchema) }

func (a *UpdateIssue) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*UpdateIssue) CallDefinition() core.ActionCallDefinition {
	return patchResult(issueSchema, "Update supplied fields. Labels append; assignees replace. To clear assignees, pass an empty list.")
}

func (a *CreateIssueComment) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*CreateIssueComment) CallDefinition() core.ActionCallDefinition { return writes(noteSchema) }

func (a *UpdateIssueComment) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*UpdateIssueComment) CallDefinition() core.ActionCallDefinition {
	return patchResult(noteSchema, "Replace the comment body.")
}

func (a *AddIssueLabel) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*AddIssueLabel) CallDefinition() core.ActionCallDefinition { return writes(arrayOf(stringType)) }

func (a *CreateMergeRequest) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, func(ctx core.ActionCallContext) (any, error) { return a.perform(ctx, true) })
}
func (*CreateMergeRequest) CallDefinition() core.ActionCallDefinition {
	return writes(mergeRequestSchema)
}

func (a *UpdateMergeRequest) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*UpdateMergeRequest) CallDefinition() core.ActionCallDefinition {
	return patchResult(mergeRequestSchema, "Update supplied fields. Labels append; assignees replace. To clear assignees, pass an empty list.")
}

func (a *CreateMergeComment) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*CreateMergeComment) CallDefinition() core.ActionCallDefinition { return writes(noteSchema) }

func (a *AddReaction) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*AddReaction) CallDefinition() core.ActionCallDefinition { return writes(reactionSchema) }

func (a *AddMergeRequestReviewers) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*AddMergeRequestReviewers) CallDefinition() core.ActionCallDefinition {
	return writes(mergeRequestSchema)
}

func (a *RemoveMergeRequestReviewers) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*RemoveMergeRequestReviewers) CallDefinition() core.ActionCallDefinition {
	return writes(mergeRequestSchema)
}

func (a *AcceptMergeRequest) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, func(ctx core.ActionCallContext) (any, error) { return a.perform(ctx, true) })
}
func (*AcceptMergeRequest) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: mergeRequestSchema, Description: "Request a merge under GitLab merge rules. Supply sha to require the expected head. Use getMergeRequest to check merge state."}
}

func (a *ApproveMergeRequest) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*ApproveMergeRequest) CallDefinition() core.ActionCallDefinition { return writes(approvalSchema) }

func (a *MarkMergeRequestReadyForReview) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*MarkMergeRequestReadyForReview) CallDefinition() core.ActionCallDefinition {
	return writes(mergeRequestSchema)
}

func (a *RunPipeline) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.startCall)
}
func (*RunPipeline) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: pipelineOperationSchema, Description: "Start a pipeline and return its current state. Use getPipeline to check the result or cancelPipeline to request cancellation."}
}

func (a *RunPipeline) startCall(ctx core.ActionCallContext) (any, error) {
	var spec RunPipelineSpec
	if err := mapstructure.Decode(ctx.Configuration, &spec); err != nil {
		return nil, invalidGitLabInput("Enter valid pipeline inputs.")
	}
	for _, input := range spec.Inputs {
		if strings.TrimSpace(input.Name) == "" {
			return nil, invalidGitLabInput("Enter a name for each pipeline input.")
		}
	}
	pipeline, err := a.start(ctx, spec)
	if err != nil {
		return nil, err
	}
	return pipelineOperation(spec.Project, pipeline)
}

func (a *GetPipeline) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*GetPipeline) CallDefinition() core.ActionCallDefinition { return reads(pipelineSchema) }

func (a *GetLatestPipeline) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*GetLatestPipeline) CallDefinition() core.ActionCallDefinition { return reads(pipelineSchema) }

func (a *GetTestReportSummary) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*GetTestReportSummary) CallDefinition() core.ActionCallDefinition {
	return reads(testReportSchema)
}

func (a *GetPipelineMinutesUsage) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*GetPipelineMinutesUsage) CallDefinition() core.ActionCallDefinition { return reads(usageSchema) }

func (a *CreateDeployment) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*CreateDeployment) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: deploymentSchema, Description: "Record a deployment. Use getDeployment with the same project and returned id to read its state."}
}

func (a *CreateDeploymentStatus) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*CreateDeploymentStatus) CallDefinition() core.ActionCallDefinition {
	return writes(deploymentSchema)
}

func (a *CreateRelease) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*CreateRelease) CallDefinition() core.ActionCallDefinition { return writes(releaseSchema) }

func (a *GetRelease) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*GetRelease) CallDefinition() core.ActionCallDefinition { return reads(releaseSchema) }

func (a *UpdateRelease) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*UpdateRelease) CallDefinition() core.ActionCallDefinition {
	return patchResult(releaseSchema, "Update supplied fields only. To clear milestones, pass an empty list.")
}

func (a *DeleteRelease) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*DeleteRelease) CallDefinition() core.ActionCallDefinition { return writes(deletedReleaseSchema) }

func (a *GetCommitStatus) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*GetCommitStatus) CallDefinition() core.ActionCallDefinition { return reads(commitSchema) }

func (a *PublishCommitStatus) Call(ctx core.ActionCallContext) (any, error) {
	return callGitLab(ctx, a, a.perform)
}
func (*PublishCommitStatus) CallDefinition() core.ActionCallDefinition {
	return writes(commitStatusSchema)
}
