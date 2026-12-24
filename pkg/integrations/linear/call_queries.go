package linear

import (
	"encoding/json"
	"fmt"
	"slices"
)

const cycleFields = `id number name startsAt endsAt`

type Cycle struct {
	ID       string  `json:"id"`
	Number   int     `json:"number"`
	Name     *string `json:"name"`
	StartsAt string  `json:"startsAt"`
	EndsAt   string  `json:"endsAt"`
}

const pageSelection = `pageInfo { hasNextPage endCursor }`

const listIssuesPageQuery = `query ListIssues($filter: IssueFilter!, $first: Int!, $after: String) {
  issues(first: $first, after: $after, orderBy: updatedAt, filter: $filter) {
    nodes {` + issueFields + `}
    ` + pageSelection + `
  }
}`

const searchIssuesPageQuery = `query SearchIssuesPage($term: String!, $filter: IssueFilter!, $first: Int!, $after: String, $includeComments: Boolean) {
  searchIssues(term: $term, filter: $filter, first: $first, after: $after, includeComments: $includeComments) {
    nodes {` + issueFields + `}
    ` + pageSelection + `
  }
}`

func (c *Client) issuePage(scope IssueScope, input pageInput, includeCompleted bool, term string, includeComments bool) (*connection[Issue], error) {
	filter := scope.issueFilter("")
	if includeCompleted {
		delete(filter, "state")
	}
	variables := input.variables()
	variables["filter"] = filter
	query, field := listIssuesPageQuery, "issues"
	if term != "" {
		query, field = searchIssuesPageQuery, "searchIssues"
		variables["term"] = term
		variables["includeComments"] = includeComments
	}
	page, err := fetchPage[Issue](c, query, variables, field)
	if err != nil {
		return nil, err
	}
	// Keep the provider cursor when filtering search candidates on our side.
	page.Nodes = slices.DeleteFunc(page.Nodes, func(issue Issue) bool {
		return !scope.Contains(issue) || (!includeCompleted && issueIsClosed(issue))
	})
	return page, nil
}

const cyclesPageQuery = `query TeamCycles($teamId: String!, $first: Int!, $after: String) {
  team(id: $teamId) {
    cycles(first: $first, after: $after) { nodes {` + cycleFields + `} ` + pageSelection + ` }
  }
}`

const workspaceProjectsPageQuery = `query Projects($first: Int!, $after: String) {
  projects(first: $first, after: $after) { nodes { id name } ` + pageSelection + ` }
}`

const commentsPageQuery = `query IssueCommentsPage($id: String!, $first: Int!, $after: String) {
  issue(id: $id) {
    comments(first: $first, after: $after) { nodes {` + commentFields + `} ` + pageSelection + ` }
  }
}`

const attachmentsPageQuery = `query IssueAttachmentsPage($id: String!, $first: Int!, $after: String) {
  issue(id: $id) {
    attachments(first: $first, after: $after) { nodes {` + attachmentFields + `} ` + pageSelection + ` }
  }
}`

func fetchPage[T any](client *Client, query string, variables map[string]any, path ...string) (*connection[T], error) {
	var raw json.RawMessage
	if err := client.execute(query, variables, &raw); err != nil {
		return nil, err
	}
	for _, field := range path {
		var branch map[string]json.RawMessage
		if err := json.Unmarshal(raw, &branch); err != nil {
			return nil, err
		}
		raw = branch[field]
		if len(raw) == 0 || string(raw) == "null" {
			return nil, fmt.Errorf("Linear did not return the requested %s", field)
		}
	}
	var page connection[T]
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, err
	}
	if page.PageInfo.HasNextPage && page.PageInfo.EndCursor == "" {
		return nil, fmt.Errorf("Linear did not return the next page cursor")
	}
	if page.Nodes == nil {
		page.Nodes = []T{}
	}
	return &page, nil
}

type issueDisposition struct {
	ID      string `json:"id"`
	Success bool   `json:"success"`
	Entity  *Issue `json:"entity"`
}

const archiveIssueMutation = `mutation ArchiveIssue($id: String!) {
  issueArchive(id: $id) { success entity {` + issueFields + `} }
}`

const deleteIssueMutation = `mutation DeleteIssue($id: String!) {
  issueDelete(id: $id) { success entity {` + issueFields + `} }
}`

func (c *Client) changeIssueDisposition(id, query, field string) (*issueDisposition, error) {
	var result map[string]*issueDisposition
	if err := c.execute(query, map[string]any{"id": id}, &result); err != nil {
		return nil, err
	}
	payload := result[field]
	if payload == nil || !payload.Success {
		return nil, fmt.Errorf("Linear did not confirm %s", field)
	}
	payload.ID = id
	return payload, nil
}
