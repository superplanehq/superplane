package linear

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type runnerAction struct {
	method, description string
	fields              []configuration.Field
	definition          core.ActionCallDefinition
	call                func(core.ActionCallContext) (any, error)
}

func (a runnerAction) Name() string                                 { return "linear." + a.method }
func (a runnerAction) Description() string                          { return a.description }
func (a runnerAction) Configuration() []configuration.Field         { return a.fields }
func (a runnerAction) CallDefinition() core.ActionCallDefinition    { return a.definition }
func (a runnerAction) Call(ctx core.ActionCallContext) (any, error) { return a.call(ctx) }

func (*Linear) RunnerActions() []core.CallableIntegrationAction {
	team := textField("team", "Linear team ID", true)
	optionalTeam := textField("team", "Linear team ID", false)
	project := textField("project", "Linear project ID", false)
	issue := textField("issue", "Linear issue ID or identifier", true)
	completed := boolField("includeCompleted", "Include completed and canceled issues")
	scopeFields := []configuration.Field{optionalTeam, project, completed}
	searchFields := append([]configuration.Field{
		textField("query", "Search text or issue identifier", true), boolField("includeComments", "Search comment text"),
	}, scopeFields...)
	return []core.CallableIntegrationAction{
		pagedAction("listIssues", "List issues in a team or project.", scopeFields, issueSchema, readIssues(false)),
		pagedAction("searchIssues", "Search issues in a team or project.", searchFields, issueSchema, readIssues(true)),
		pagedAction("listTeams", "List teams visible to the connection.", nil, teamSchema, workspacePage[Team](teamsQuery, "teams")),
		pagedAction("listProjects", "List visible projects. Supply a team to narrow the list.", []configuration.Field{optionalTeam}, projectSchema, readProjects),
		pagedAction("listCycles", "List cycles in a team.", []configuration.Field{team}, cycleSchema, teamPage[Cycle](cyclesPageQuery, "team", "cycles")),
		pagedAction("listWorkflowStates", "List workflow states in a team. Exclude duplicate-only states.", []configuration.Field{team}, stateSchema, teamPage[WorkflowState](workflowStatesQuery, "workflowStates")),
		pagedAction("listAssignees", "List members of a team.", []configuration.Field{team}, userSchema, teamPage[User](teamMembersQuery, "team", "members")),
		pagedAction("listLabels", "List visible labels. Supply a team to select its labels and workspace labels.", []configuration.Field{optionalTeam}, labelSchema, readLabels),
		pagedAction("listIssueComments", "List comments on an issue.", []configuration.Field{issue}, commentSchema, childPage[Comment](commentsPageQuery, "comments")),
		pagedAction("listIssueAttachments", "List attachments on an issue.", []configuration.Field{issue}, attachmentSchema, childPage[Attachment](attachmentsPageQuery, "attachments")),
		dispositionAction("archiveIssue", "Archive an issue and its sub-issues.", archiveIssueMutation, "issueArchive", []configuration.Field{issue, team, project}),
		dispositionAction("deleteIssue", "Move an issue and its accessible, unarchived sub-issues to the trash.", deleteIssueMutation, "issueDelete", []configuration.Field{issue, team, project}),
	}
}

func textField(name, description string, required bool) configuration.Field {
	return configuration.Field{Name: name, Label: description, Description: description, Required: required, Type: configuration.FieldTypeString}
}

func boolField(name, description string) configuration.Field {
	return configuration.Field{Name: name, Label: description, Description: description, Type: configuration.FieldTypeBool}
}

type pageInput struct {
	first int
	after string
}

func (p pageInput) variables() map[string]any {
	vars := map[string]any{"first": p.first}
	if p.after != "" {
		vars["after"] = p.after
	}
	return vars
}

type pageReader[T any] func(*Client, map[string]any, pageInput) (*connection[T], error)

func pagedAction[T any](method, description string, fields []configuration.Field, itemSchema map[string]any, read pageReader[T]) runnerAction {
	minimum, maximum := 1, pageSize
	fields = append(slices.Clone(fields), textField("after", "Cursor from the previous page", false), configuration.Field{
		Name: "first", Label: "Page size", Description: "Whole number from 1 to 100. Default: 25.", Type: configuration.FieldTypeNumber,
		TypeOptions: &configuration.TypeOptions{Number: &configuration.NumberTypeOptions{Min: &minimum, Max: &maximum}},
	})
	schema := core.ObjectCallSchema("", map[string]any{
		"nodes": arraySchema(itemSchema),
		"pageInfo": core.ObjectCallSchema("LinearPageInfo", map[string]any{
			"hasNextPage": boolSchema, "endCursor": stringSchema,
		}, "hasNextPage", "endCursor"),
	}, "nodes", "pageInfo")
	return runnerAction{method, description, fields, core.ActionCallDefinition{ReadOnly: true, OutputSchema: schema}, func(ctx core.ActionCallContext) (any, error) {
		input := ctx.Configuration.(map[string]any)
		page := pageInput{first: 25}
		page.after, _ = input["after"].(string)
		if size, ok := input["first"]; ok {
			first, err := strconv.Atoi(fmt.Sprint(size))
			if err != nil || first < 1 || first > pageSize {
				return nil, inputError("page size must be a whole number from 1 to 100")
			}
			page.first = first
		}
		client, err := NewClient(ctx.HTTP, ctx.Integration)
		if err != nil {
			return nil, err
		}
		return read(client, input, page)
	}}
}

func inputText(input map[string]any, key string) string {
	value, _ := input[key].(string)
	return strings.TrimSpace(value)
}

func callIssueScope(input map[string]any) IssueScope {
	return IssueScope{TeamID: inputText(input, "team"), ProjectIDs: normalizeIDs([]string{inputText(input, "project")})}
}

func readIssues(search bool) pageReader[Issue] {
	return func(client *Client, input map[string]any, page pageInput) (*connection[Issue], error) {
		scope := callIssueScope(input)
		if err := scope.Validate(); err != nil {
			return nil, &core.ActionInputError{Err: err}
		}
		term := inputText(input, "query")
		if search && (term == "" || len([]rune(term)) > 1024) {
			return nil, inputError("enter 1 to 1024 characters to search")
		}
		completed, _ := input["includeCompleted"].(bool)
		comments, _ := input["includeComments"].(bool)
		return client.issuePage(scope, page, completed, term, comments)
	}
}

func workspacePage[T any](query, field string) pageReader[T] {
	return func(client *Client, _ map[string]any, page pageInput) (*connection[T], error) {
		return fetchPage[T](client, query, page.variables(), field)
	}
}

func teamPage[T any](query string, path ...string) pageReader[T] {
	return func(client *Client, input map[string]any, page pageInput) (*connection[T], error) {
		vars := page.variables()
		vars["teamId"] = inputText(input, "team")
		return fetchPage[T](client, query, vars, path...)
	}
}

func readProjects(client *Client, input map[string]any, page pageInput) (*connection[Project], error) {
	if inputText(input, "team") != "" {
		return teamPage[Project](teamProjectsQuery, "team", "projects")(client, input, page)
	}
	return fetchPage[Project](client, workspaceProjectsPageQuery, page.variables(), "projects")
}

func readLabels(client *Client, input map[string]any, page pageInput) (*connection[Label], error) {
	if inputText(input, "team") != "" {
		return teamPage[Label](labelsQuery, "issueLabels")(client, input, page)
	}
	return fetchPage[Label](client, workspaceLabelsQuery, page.variables(), "issueLabels")
}

func childPage[T any](query, field string) pageReader[T] {
	return func(client *Client, input map[string]any, page pageInput) (*connection[T], error) {
		vars := page.variables()
		vars["id"] = inputText(input, "issue")
		return fetchPage[T](client, query, vars, "issue", field)
	}
}

func dispositionAction(method, description, query, field string, fields []configuration.Field) runnerAction {
	schema := core.ObjectCallSchema("LinearIssueDisposition", map[string]any{
		"id": stringSchema, "success": boolSchema, "entity": nullableSchema(issueSchema),
	}, "id", "success", "entity")
	return runnerAction{method, description, fields, core.ActionCallDefinition{OutputSchema: schema}, func(ctx core.ActionCallContext) (any, error) {
		input := ctx.Configuration.(map[string]any)
		client, err := NewClient(ctx.HTTP, ctx.Integration)
		if err != nil {
			return nil, err
		}
		issue, err := client.scopedIssue(inputText(input, "issue"), callIssueScope(input))
		if err != nil {
			return nil, err
		}
		return client.changeIssueDisposition(issue.ID, query, field)
	}}
}
