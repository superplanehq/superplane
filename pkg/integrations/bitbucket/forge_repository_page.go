package bitbucket

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// WritableRepositoryNamesPage reads one installation catalog page. Workspace
// owners inherit write access. Other users need an effective repository grant.
func (d Directory) WritableRepositoryNamesPage(ctx context.Context, token, workspace, account, cursor string) ([]string, string, error) {
	role, slug, err := d.workspaceRole(ctx, token, workspace, account)
	if err != nil {
		return nil, "", err
	}
	if workspaceCanWriteAllRepositories(role) {
		if slug == "" {
			slug = workspace
		}
		first, err := d.repositoryURL(slug)
		if err != nil {
			return nil, "", err
		}
		target, err := d.repositoryContinuation(first, cursor)
		if err != nil {
			return nil, "", err
		}
		var page repositoryPage
		status, err := d.getJSON(ctx, token, target, &page)
		if err != nil {
			return nil, "", err
		}
		if status != http.StatusOK {
			return nil, "", &APIError{StatusCode: status, Message: "repository listing failed"}
		}
		names := make([]string, 0, len(page.Values))
		for _, repo := range page.Values {
			if _, err := NormalizeAccountID(repo.UUID); err == nil {
				names = append(names, repo.FullName)
			}
		}
		next, err := d.checkedRepositoryNext(first, target, page.Next)
		return names, next, err
	}

	first, err := d.permissionsURL(workspace, account)
	if err != nil {
		return nil, "", err
	}
	grants, next, err := d.pushPermissionsPage(ctx, token, first, cursor)
	names := make([]string, 0, len(grants))
	for _, grant := range grants {
		names = append(names, grant.Repository.FullName)
	}
	slices.Sort(names)
	return names, next, err
}

// FindWritableRepository reads the repository directly, then verifies the
// account's permission for its current UUID.
func (d Directory) FindWritableRepository(ctx context.Context, token, workspace, account, name string) (*VisibleRepository, error) {
	_, slug, _ := strings.Cut(name, "/")
	path, err := workspacePath(workspace)
	if err != nil {
		return nil, err
	}
	target := fmt.Sprintf("%s/repositories/%s/%s", strings.TrimRight(d.base(), "/"), path, url.PathEscape(slug))
	var repo repositoryRecord
	status, err := d.getJSON(ctx, token, target, &repo)
	if err != nil || status == http.StatusNotFound {
		return nil, err
	}
	if !strings.EqualFold(repo.FullName, name) {
		return nil, nil
	}
	id, err := NormalizeAccountID(repo.UUID)
	if err != nil {
		return nil, err
	}
	role, _, err := d.workspaceRole(ctx, token, workspace, account)
	if err != nil {
		return nil, err
	}
	if !workspaceCanWriteAllRepositories(role) {
		first, err := d.permissionsURL(workspace, account)
		if err != nil {
			return nil, err
		}
		filter, err := url.Parse(first)
		if err != nil {
			return nil, err
		}
		query := filter.Query()
		query.Set("q", query.Get("q")+fmt.Sprintf(` AND repository.uuid="{%s}"`, id))
		filter.RawQuery = query.Encode()
		cursor := ""
		for {
			grants, next, err := d.pushPermissionsPage(ctx, token, filter.String(), cursor)
			if err != nil {
				return nil, err
			}
			if _, allowed := grants[id]; allowed {
				break
			}
			if next == "" {
				return nil, nil
			}
			cursor = next
		}
	}
	workspaceSlug, _, _ := strings.Cut(repo.FullName, "/")
	return &VisibleRepository{WorkspaceSlug: workspaceSlug, FullName: repo.FullName, UUID: id, DefaultBranch: defaultBranch(repo.Mainbranch), Private: repo.IsPrivate}, nil
}

func workspaceCanWriteAllRepositories(role string) bool {
	return strings.EqualFold(role, "owner") || strings.EqualFold(role, "admin")
}

func (d Directory) pushPermissionsPage(ctx context.Context, token, first, cursor string) (map[string]permissionRecord, string, error) {
	target, err := d.repositoryContinuation(first, cursor)
	if err != nil {
		return nil, "", err
	}
	var page permissionPage
	status, err := d.getJSON(ctx, token, target, &page)
	if err != nil {
		return nil, "", err
	}
	if status == http.StatusNotFound {
		if cursor != "" {
			return nil, "", &APIError{StatusCode: status, Message: "repository permission page is unavailable"}
		}
		return nil, "", nil
	}
	grants := make(map[string]permissionRecord, len(page.Values))
	for _, record := range page.Values {
		if _, ok := pushPermissions[strings.ToLower(strings.TrimSpace(record.Permission))]; !ok {
			continue
		}
		id, err := NormalizeAccountID(record.Repository.UUID)
		if err == nil {
			grants[id] = record
		}
	}
	next, err := d.checkedRepositoryNext(first, target, page.Next)
	return grants, next, err
}

// Continue on the same provider endpoint using its pagination parameters.
// Keep account and repository filters from the current server request.
func (d Directory) repositoryContinuation(first, cursor string) (string, error) {
	if cursor == "" {
		return first, nil
	}
	endpoint, err := url.Parse(first)
	if err != nil {
		return "", err
	}
	next, err := endpoint.Parse(cursor)
	if err != nil || next.Scheme != endpoint.Scheme || next.Host != endpoint.Host || next.Path != endpoint.Path || next.User != nil || next.Fragment != "" {
		return "", fmt.Errorf("invalid Bitbucket repository continuation")
	}
	query := endpoint.Query()
	for _, key := range []string{"page", "cursor", "after"} {
		if value := next.Query().Get(key); value != "" {
			query.Set(key, value)
		}
	}
	endpoint.RawQuery = query.Encode()
	return endpoint.String(), nil
}

func (d Directory) checkedRepositoryNext(first, current, next string) (string, error) {
	if next == "" {
		return "", nil
	}
	target, err := d.repositoryContinuation(first, next)
	if err != nil {
		return "", err
	}
	if target == current || target == first {
		return "", fmt.Errorf("Bitbucket returned a repeated repository page")
	}
	return target, nil
}
