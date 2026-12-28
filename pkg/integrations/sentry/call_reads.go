package sentry

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

var (
	projectSlug = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)
	sentryID    = regexp.MustCompile(`^[0-9]{1,20}$`)
	eventID     = regexp.MustCompile(`^[a-fA-F0-9]{32}$`)
)

type runnerReadAction struct {
	name, description string
	fields            []configuration.Field
	output            map[string]any
	call              func(core.ActionCallContext) (any, error)
}

func (a runnerReadAction) Name() string                         { return "sentry." + a.name }
func (a runnerReadAction) Description() string                  { return a.description }
func (a runnerReadAction) Configuration() []configuration.Field { return a.fields }
func (a runnerReadAction) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: a.output, ReadOnly: true}
}
func (a runnerReadAction) Call(ctx core.ActionCallContext) (any, error) { return a.call(ctx) }

func (*Sentry) RunnerActions() []core.CallableIntegrationAction {
	return []core.CallableIntegrationAction{
		runnerReadAction{"listIssues", "Search issues visible to the selected Sentry connection.",
			append([]configuration.Field{callTextField("project", "Limit results to this project slug.", false), callTextField("query", "Sentry issue search expression.", false)}, pageFields()...),
			pageSchema("SentryIssuePage", issueSchema), callListIssues},
		runnerReadAction{"listIssueEvents", "List event summaries for a Sentry issue.", append(issueRefFields(), pageFields()...),
			pageSchema("SentryIssueEventPage", issueEventSchema), callListIssueEvents},
		runnerReadAction{"getIssueEvent", "Read an issue event with exception entries, stack frames, and release context.",
			append(issueRefFields(), callTextField("eventId", "Event ID, latest, recommended, or oldest. Defaults to latest.", false)),
			eventDetailSchema, callGetIssueEvent},
		runnerReadAction{"listProjects", "List projects visible to the selected Sentry connection.", pageFields(), pageSchema("SentryProjectPage", projectSchema), callListProjects},
		runnerReadAction{"listReleases", "List releases visible to the selected Sentry connection.",
			append([]configuration.Field{callTextField("project", "Limit results to this project slug.", false)}, pageFields()...),
			pageSchema("SentryReleasePage", releaseSchema), callListReleases},
	}
}

func inputError(message string) error {
	return &core.ActionInputError{Err: fmt.Errorf("%s", message)}
}

func callText(ctx core.ActionCallContext, name string) string {
	value, _ := ctx.Configuration.(map[string]any)[name].(string)
	return strings.TrimSpace(value)
}

func newCallClient(ctx core.ActionCallContext) (*Client, error) {
	return NewClient(ctx.HTTP, ctx.Integration)
}

func issueRefFields() []configuration.Field {
	return []configuration.Field{callTextField("issueId", "Numeric Sentry issue ID.", true), issueProjectField()}
}

func pageFields() []configuration.Field {
	min, max := 1, 100
	return []configuration.Field{
		callTextField("cursor", "Pass nextCursor from the preceding page with the same filters.", false),
		{Name: "limit", Description: "Number of items per page. Defaults to 25.", Type: configuration.FieldTypeNumber,
			TypeOptions: &configuration.TypeOptions{Number: &configuration.NumberTypeOptions{Min: &min, Max: &max}}},
	}
}

func pageQuery(ctx core.ActionCallContext) (url.Values, error) {
	query := url.Values{"per_page": {"25"}}
	if limit, exists := ctx.Configuration.(map[string]any)["limit"]; exists {
		size, err := strconv.Atoi(fmt.Sprint(limit))
		if err != nil || size < 1 || size > 100 {
			return nil, inputError("Enter a whole page size from 1 to 100.")
		}
		query.Set("per_page", strconv.Itoa(size))
	}
	if cursor := callText(ctx, "cursor"); cursor != "" {
		if !sentryCursor.MatchString(cursor) {
			return nil, inputError("Use a cursor from a previous Sentry result.")
		}
		query.Set("cursor", cursor)
	}
	return query, nil
}

func callPage[T any](client *Client, path string, query url.Values, keep func(T) bool) (any, error) {
	items, cursor, err := readPage[T](client, path, query)
	if err != nil {
		return nil, err
	}
	if keep != nil {
		items = slices.DeleteFunc(items, func(item T) bool { return !keep(item) })
	}
	if cursor == query.Get("cursor") {
		cursor = ""
	}
	return map[string]any{"items": items, "nextCursor": cursor}, nil
}

func withPage(ctx core.ActionCallContext, read func(*Client, url.Values) (any, error)) (any, error) {
	query, err := pageQuery(ctx)
	if err != nil {
		return nil, err
	}
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	return read(client, query)
}

func callListProjects(ctx core.ActionCallContext) (any, error) {
	return withPage(ctx, func(client *Client, query url.Values) (any, error) {
		return callPage[Project](client, client.organizationPath()+"/projects/", query, nil)
	})
}

func callListIssues(ctx core.ActionCallContext) (any, error) {
	return withPage(ctx, func(client *Client, query url.Values) (any, error) {
		project := callText(ctx, "project")
		if err := filterCallProject(client, project, query); err != nil {
			return nil, err
		}
		query.Set("query", callText(ctx, "query"))
		return callPage(client, client.organizationPath()+"/issues/", query, func(issue Issue) bool {
			return project == "" || (issue.Project != nil && issue.Project.Slug == project)
		})
	})
}

func callListReleases(ctx core.ActionCallContext) (any, error) {
	return withPage(ctx, func(client *Client, query url.Values) (any, error) {
		project := callText(ctx, "project")
		if err := filterCallProject(client, project, query); err != nil {
			return nil, err
		}
		result, err := callPage(client, client.organizationPath()+"/releases/", query, func(release Release) bool {
			return project == "" || releaseIncludesProject(&release, project)
		})
		return result, wrapReleaseScopeError(err)
	})
}

func filterCallProject(client *Client, slug string, query url.Values) error {
	if slug == "" {
		return nil
	}
	project, err := checkedProject(client, slug)
	if err != nil {
		return err
	}
	query.Set("project", project.ID)
	return nil
}

func checkedProject(client *Client, slug string) (*Project, error) {
	if !projectSlug.MatchString(slug) {
		return nil, inputError("Enter a valid Sentry project slug.")
	}
	project, err := client.getProject(slug)
	if err != nil {
		return nil, err
	}
	if project.Slug != slug || !sentryID.MatchString(project.ID) {
		return nil, inputError("The project is unavailable in the selected Sentry organization.")
	}
	return project, nil
}

func checkedIssue(client *Client, id, project string) (*Issue, error) {
	if !sentryID.MatchString(id) {
		return nil, inputError("Enter a numeric Sentry issue ID.")
	}
	issue, err := client.GetIssue(id)
	if err != nil {
		return nil, err
	}
	if issue.ID != id || (project != "" && (issue.Project == nil || issue.Project.Slug != project)) {
		return nil, inputError("The issue does not match the requested issue or project.")
	}
	return issue, nil
}

func callListIssueEvents(ctx core.ActionCallContext) (any, error) {
	return withPage(ctx, func(client *Client, query url.Values) (any, error) {
		issue, err := checkedIssue(client, callText(ctx, "issueId"), callText(ctx, "project"))
		if err != nil {
			return nil, err
		}
		return callPage[IssueEvent](client, client.organizationPath()+"/issues/"+issue.ID+"/events/", query, nil)
	})
}

func callGetIssueEvent(ctx core.ActionCallContext) (any, error) {
	id := callText(ctx, "eventId")
	if !slices.Contains([]string{"", IssueEventLatest, IssueEventRecommended, "oldest"}, id) && !eventID.MatchString(id) {
		return nil, inputError("Enter a Sentry event ID, latest, recommended, or oldest.")
	}
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	issue, err := checkedIssue(client, callText(ctx, "issueId"), callText(ctx, "project"))
	if err != nil {
		return nil, err
	}
	event, err := client.GetIssueEvent(issue.ID, id)
	if err != nil {
		return nil, err
	}
	return diagnosticEvent(issue, event), nil
}

type issueDiagnosticEvent struct {
	*IssueEventDetail
	IssueID     string           `json:"issueId"`
	Project     *IssueProject    `json:"project"`
	StackFrames []map[string]any `json:"stackFrames"`
}

func diagnosticEvent(issue *Issue, event *IssueEventDetail) *issueDiagnosticEvent {
	if event == nil {
		return nil
	}
	for _, entry := range event.Entries {
		redactEventHeaders(entry.Data)
	}
	redactEventHeaders(event.Contexts)
	redactEventHeaders(event.Context)
	redactEventHeaders(event.Extra)
	return &issueDiagnosticEvent{
		IssueEventDetail: event, IssueID: issue.ID, Project: issue.Project,
		StackFrames: append([]map[string]any{}, stackFrames(event)...),
	}
}

func redactEventHeaders(value any) {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			switch strings.ToLower(key) {
			case "headers", "requestheaders", "request_headers":
				headers := []any{}
				for _, header := range safeRequestHeaders(child) {
					headers = append(headers, []any{header.name, header.value})
				}
				value[key] = headers
			case "cookies":
				delete(value, key)
			default:
				redactEventHeaders(child)
			}
		}
	case []any:
		for _, child := range value {
			redactEventHeaders(child)
		}
	}
}

func releaseIncludesProject(release *Release, project string) bool {
	return slices.ContainsFunc(release.Projects, func(p ReleaseProject) bool { return p.Slug == project })
}
