package bitbucket

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

const APIBaseURL = "https://api.bitbucket.org/2.0"

// InstallationRef identifies one Forge install whose system token can list
// repositories. The token itself stays with the caller.
type InstallationRef struct {
	ID            string
	WorkspaceUUID string
	WorkspaceSlug string
}

// VisibleRepository is a Bitbucket repository the linked account can use.
type VisibleRepository struct {
	InstallationID string
	WorkspaceSlug  string
	FullName       string
	UUID           string
	DefaultBranch  string
	Private        bool
}

// VisibleCatalog separates installed workspaces from writable repositories.
type VisibleCatalog struct {
	Workspaces   []InstallationRef
	Repositories []VisibleRepository
}

type httpDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Directory calls the Bitbucket REST API with a Forge system token.
type Directory struct {
	BaseURL string
	HTTP    httpDoer
}

var activeDirectory = Directory{
	BaseURL: APIBaseURL,
	HTTP:    &http.Client{Timeout: 20 * time.Second},
}

func CurrentDirectory() Directory {
	return activeDirectory
}

// UseDirectory points repository listing at another Bitbucket API. The
// returned function restores the previous directory.
func UseDirectory(directory Directory) func() {
	previous := activeDirectory
	activeDirectory = directory
	return func() {
		activeDirectory = previous
	}
}

type permissionPage struct {
	permissionPageInfo
	Values []permissionRecord `json:"values"`
}

type permissionRecord struct {
	Permission string         `json:"permission"`
	User       permissionUser `json:"user"`
	Repository struct {
		UUID     string `json:"uuid"`
		FullName string `json:"full_name"`
	} `json:"repository"`
}

type permissionUser struct {
	UUID string `json:"uuid"`
}

type permissionPageInfo struct {
	Next string `json:"next"`
	Size *int   `json:"size"`
}

// One account has at most one effective permission on the requested resource.
func (p permissionPageInfo) completeForAccount(count int) bool {
	return p.Next == "" && count <= 1 && (p.Size == nil || *p.Size == count)
}

// pushPermissions are the Bitbucket effective permissions that allow a push.
// GitHub keeps only push-capable collaborators; this is the same rule.
var pushPermissions = map[string]struct{}{
	"write": {},
	"admin": {},
}

func workspaceRoleGrantsPush(role string) bool {
	return strings.EqualFold(role, "owner") || strings.EqualFold(role, "admin")
}

type repositoryPage struct {
	Values []repositoryRecord `json:"values"`
	Next   string             `json:"next"`
}

type repositoryRecord struct {
	UUID       string  `json:"uuid"`
	FullName   string  `json:"full_name"`
	IsPrivate  bool    `json:"is_private"`
	Mainbranch *Branch `json:"mainbranch"`
}

// RepositoriesVisibleTo requires a complete repository listing for authorization.
// CatalogVisibleTo permits partial results for discovery screens.
func (d Directory) RepositoriesVisibleTo(ctx context.Context, accountUUID string, installations []InstallationRef, tokenFor func(string) (string, error)) ([]VisibleRepository, error) {
	var repositories []VisibleRepository
	for _, installation := range installations {
		workspace := strings.TrimSpace(installation.WorkspaceSlug)
		if workspace == "" {
			workspace = strings.TrimSpace(installation.WorkspaceUUID)
		}
		token, err := tokenFor(installation.ID)
		if err != nil {
			return nil, err
		}
		catalog, err := d.visibleWorkspace(ctx, token, workspace, accountUUID)
		if err != nil {
			return nil, err
		}
		for _, repository := range catalog.Repositories {
			repository.InstallationID = installation.ID
			repositories = append(repositories, repository)
		}
	}
	return repositories, nil
}

// CatalogVisibleTo checks workspace access independently from repository access.
// Token and API failures are returned when no installation could be checked.
// A confirmed workspace stays in the catalog when its repository list fails.
func (d Directory) CatalogVisibleTo(
	ctx context.Context,
	accountUUID string,
	installations []InstallationRef,
	tokenFor func(installationID string) (string, error),
) (VisibleCatalog, error) {
	var catalog VisibleCatalog
	seen := map[string]struct{}{}
	sawRead := false
	var readErr error
	for _, installation := range installations {
		workspaceRef := strings.TrimSpace(installation.WorkspaceSlug)
		if workspaceRef == "" {
			workspaceRef = strings.TrimSpace(installation.WorkspaceUUID)
		}
		if installation.ID == "" || workspaceRef == "" {
			continue
		}
		token, err := tokenFor(installation.ID)
		if err != nil {
			readErr = err
			continue
		}
		visible, err := d.visibleWorkspace(ctx, token, workspaceRef, accountUUID)
		if err != nil {
			readErr = err
		}
		if err == nil || len(visible.Workspaces) > 0 {
			sawRead = true
		}
		for _, workspace := range visible.Workspaces {
			workspace.ID = installation.ID
			workspace.WorkspaceUUID = installation.WorkspaceUUID
			catalog.Workspaces = append(catalog.Workspaces, workspace)
		}
		for _, repository := range visible.Repositories {
			repository.InstallationID = installation.ID
			if repository.WorkspaceSlug == "" {
				repository.WorkspaceSlug = workspaceRef
			}
			key := strings.ToLower(repository.FullName)
			if key == "" {
				continue
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			catalog.Repositories = append(catalog.Repositories, repository)
		}
	}
	if !sawRead && readErr != nil {
		return VisibleCatalog{}, readErr
	}
	return catalog, nil
}

// visibleWorkspace returns an accessible installation and its writable repositories.
// Explicit repository permissions do not include access a workspace owner
// inherits, so an owner sees every repository in the workspace. A member
// without a push permission, or a workspace Bitbucket does not know, yields
// an empty list.
func (d Directory) visibleWorkspace(ctx context.Context, token, workspaceRef, accountUUID string) (VisibleCatalog, error) {
	grants, err := d.listPushGrants(ctx, token, workspaceRef, accountUUID)
	if err != nil {
		return VisibleCatalog{}, err
	}
	role, roleSlug, err := d.workspaceRole(ctx, token, workspaceRef, accountUUID)
	if err != nil {
		return VisibleCatalog{}, err
	}
	owner := workspaceRoleGrantsPush(role)
	slug := roleSlug
	if slug == "" {
		slug = workspaceSlugFromGrants(grants, workspaceRef)
	}
	var catalog VisibleCatalog
	if role != "" || len(grants) > 0 {
		catalog.Workspaces = []InstallationRef{{WorkspaceSlug: slug}}
	}
	if len(grants) == 0 && !owner {
		return catalog, nil
	}
	records, err := d.listRepositories(ctx, token, slug)
	if err != nil {
		return catalog, err
	}
	repositories := make([]VisibleRepository, 0, len(records))
	for _, record := range records {
		fullName := strings.TrimSpace(record.FullName)
		if fullName == "" {
			continue
		}
		repositoryUUID, err := NormalizeAccountID(record.UUID)
		if err != nil {
			continue
		}
		if _, granted := grants[repositoryUUID]; !granted && !owner {
			continue
		}
		repositories = append(repositories, VisibleRepository{
			WorkspaceSlug: slug,
			FullName:      fullName,
			UUID:          repositoryUUID,
			DefaultBranch: defaultBranch(record.Mainbranch),
			Private:       record.IsPrivate,
		})
	}
	catalog.Repositories = repositories
	return catalog, nil
}

type workspaceMembership struct {
	Permission string         `json:"permission"`
	User       permissionUser `json:"user"`
	Workspace  struct {
		Slug string `json:"slug"`
	} `json:"workspace"`
}

type workspaceMembershipPage struct {
	permissionPageInfo
	Values []workspaceMembership `json:"values"`
}

// workspaceRole reads the account's workspace permission. Bitbucket does not
// copy an owner's access into each repository permission, so callers use this
// role to decide whether the account can open every repository. A missing
// membership returns an empty role.
func (d Directory) workspaceRole(ctx context.Context, token, workspaceRef, accountUUID string) (string, string, error) {
	nextURL, err := d.workspacePermissionsURL(workspaceRef, accountUUID)
	if err != nil {
		return "", "", err
	}
	var page workspaceMembershipPage
	status, err := d.getJSON(ctx, token, nextURL, &page)
	if err != nil {
		return "", "", err
	}
	if status == http.StatusNotFound || len(page.Values) == 0 {
		return "", "", nil
	}
	membership := page.Values[0]
	return strings.TrimSpace(membership.Permission), strings.TrimSpace(membership.Workspace.Slug), nil
}

// canAuthorPush checks effective grants for one author and repository.
// Workspace ownership can grant access without a repository permission record.
func (c *Client) canAuthorPush(ctx context.Context, repository Repository, authorID string) (bool, error) {
	account, err := NormalizeAccountID(authorID)
	if err != nil {
		return false, fmt.Errorf("missing or invalid comment author UUID")
	}
	repoID, err := NormalizeAccountID(repository.UUID)
	if err != nil {
		return false, fmt.Errorf("missing or invalid event repository UUID")
	}
	workspace, slug, ok := strings.Cut(strings.TrimSpace(repository.FullName), "/")
	if !ok || workspace == "" || slug == "" || strings.Contains(slug, "/") {
		return false, fmt.Errorf("missing or invalid event repository name")
	}
	directory := Directory{}
	endpoint, err := directory.accountPermissionsURL(workspace, account, "/repositories/"+url.PathEscape(slug), "10")
	if err != nil {
		return false, err
	}
	var grants permissionPage
	if err := c.getCommentJSON(ctx, endpoint, &grants); err != nil {
		return false, fmt.Errorf("read repository permission: %w", err)
	}
	if grants.Values == nil || !grants.completeForAccount(len(grants.Values)) {
		return false, fmt.Errorf("incomplete or ambiguous repository permission result")
	}
	if len(grants.Values) == 1 {
		grant := grants.Values[0]
		grantedRepo, _ := NormalizeAccountID(grant.Repository.UUID)
		grantedUser, _ := NormalizeAccountID(grant.User.UUID)
		if grantedRepo != repoID || grantedUser != account {
			return false, fmt.Errorf("repository permission does not match the event repository and author")
		}
		permission := strings.ToLower(strings.TrimSpace(grant.Permission))
		if _, ok := pushPermissions[permission]; ok {
			return true, nil
		}
		if permission != "read" {
			return false, fmt.Errorf("unknown repository permission")
		}
	}
	return c.authorHasWorkspaceRole(ctx, workspace, account)
}

func (c *Client) authorHasWorkspaceRole(ctx context.Context, workspace, account string) (bool, error) {
	endpoint, err := (Directory{}).workspacePermissionsURL(workspace, account)
	if err != nil {
		return false, err
	}
	var memberships workspaceMembershipPage
	if err := c.getCommentJSON(ctx, endpoint, &memberships); err != nil {
		return false, fmt.Errorf("read workspace role: %w", err)
	}
	if memberships.Values == nil || !memberships.completeForAccount(len(memberships.Values)) {
		return false, fmt.Errorf("incomplete or ambiguous workspace role result")
	}
	if len(memberships.Values) == 0 {
		return false, nil
	}
	membership := memberships.Values[0]
	member, _ := NormalizeAccountID(membership.User.UUID)
	if member != account || !strings.EqualFold(membership.Workspace.Slug, workspace) {
		return false, fmt.Errorf("workspace role does not match the event workspace and author")
	}
	role := strings.ToLower(strings.TrimSpace(membership.Permission))
	if workspaceRoleGrantsPush(role) {
		return true, nil
	}
	switch role {
	case "member", "collaborator", "create-project":
		return false, nil
	default:
		return false, fmt.Errorf("unknown workspace role")
	}
}

// getCommentJSON returns only safe error details for webhook delivery logs.
func (c *Client) getCommentJSON(ctx context.Context, endpoint string, dest any) error {
	if c.HTTP == nil || strings.TrimSpace(c.Token) == "" || (c.AuthType == AuthTypeAPIToken && strings.TrimSpace(c.Email) == "") {
		return fmt.Errorf("Bitbucket connection credentials are not available")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("cannot create Bitbucket request")
	}
	c.setAuthHeaders(request)
	status, err := readDirectoryJSON(c.HTTP, request, dest)
	if status != 0 && status != http.StatusOK {
		return fmt.Errorf("Bitbucket returned HTTP %d", status)
	}
	if err != nil {
		if status == http.StatusOK {
			return fmt.Errorf("cannot read Bitbucket response")
		}
		return fmt.Errorf("Bitbucket request failed")
	}
	return nil
}

// listPushGrants returns repositories, by uuid, where the account has an
// effective push permission, including access inherited from groups. A 404
// means the workspace is unknown to this token and yields no grants.
func (d Directory) listPushGrants(ctx context.Context, token, workspaceRef, accountUUID string) (map[string]permissionRecord, error) {
	nextURL, err := d.permissionsURL(workspaceRef, accountUUID)
	if err != nil {
		return nil, err
	}
	grants := map[string]permissionRecord{}
	for nextURL != "" {
		var page permissionPage
		status, err := d.getJSON(ctx, token, nextURL, &page)
		if err != nil {
			return nil, err
		}
		if status == http.StatusNotFound {
			return nil, nil
		}
		for _, record := range page.Values {
			if _, ok := pushPermissions[strings.ToLower(strings.TrimSpace(record.Permission))]; !ok {
				continue
			}
			repositoryUUID, err := NormalizeAccountID(record.Repository.UUID)
			if err != nil {
				continue
			}
			grants[repositoryUUID] = record
		}
		nextURL = d.allowedNext(page.Next)
	}
	return grants, nil
}

// workspaceSlugFromGrants reads the workspace slug from a granted repository's
// full name. The installation may only know the workspace uuid.
func workspaceSlugFromGrants(grants map[string]permissionRecord, fallback string) string {
	for _, grant := range grants {
		slug, _, ok := strings.Cut(strings.TrimSpace(grant.Repository.FullName), "/")
		if ok && slug != "" {
			return slug
		}
	}
	return fallback
}

func defaultBranch(branch *Branch) string {
	if branch == nil {
		return ""
	}
	return strings.TrimSpace(branch.Name)
}

func (d Directory) listRepositories(ctx context.Context, token, workspace string) ([]repositoryRecord, error) {
	nextURL, err := d.repositoryURL(workspace)
	if err != nil {
		return nil, err
	}
	var records []repositoryRecord
	for nextURL != "" {
		var page repositoryPage
		status, err := d.getJSON(ctx, token, nextURL, &page)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, &APIError{StatusCode: status, Message: "repository listing failed"}
		}
		records = append(records, page.Values...)
		nextURL = d.allowedNext(page.Next)
	}
	return records, nil
}

func (d Directory) getJSON(ctx context.Context, token, rawURL string, dest any) (int, error) {
	if d.HTTP == nil {
		return 0, fmt.Errorf("bitbucket http client is required")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	return readDirectoryJSON(d.HTTP, request, dest)
}

func readDirectoryJSON(client httpDoer, request *http.Request, dest any) (int, error) {
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return 0, fmt.Errorf("call bitbucket: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return response.StatusCode, err
	}
	if response.StatusCode == http.StatusNotFound {
		return response.StatusCode, nil
	}
	if response.StatusCode != http.StatusOK {
		return response.StatusCode, &APIError{StatusCode: response.StatusCode, Message: "repository directory request failed"}
	}
	if dest != nil {
		if err := json.Unmarshal(body, dest); err != nil {
			return response.StatusCode, fmt.Errorf("decode bitbucket response: %w", err)
		}
	}
	return response.StatusCode, nil
}

// workspacePermissionsURL filters workspace roles to one account.
func (d Directory) workspacePermissionsURL(workspaceRef, accountUUID string) (string, error) {
	return d.accountPermissionsURL(workspaceRef, accountUUID, "", "10")
}

func (d Directory) permissionsURL(workspaceRef, accountUUID string) (string, error) {
	return d.accountPermissionsURL(workspaceRef, accountUUID, "/repositories", "100")
}

func (d Directory) accountPermissionsURL(workspaceRef, accountUUID, suffix, pageSize string) (string, error) {
	account, err := NormalizeAccountID(accountUUID)
	if err != nil {
		return "", err
	}
	workspace, err := workspacePath(workspaceRef)
	if err != nil {
		return "", err
	}
	query := url.Values{}
	query.Set("q", fmt.Sprintf(`user.uuid="{%s}"`, account))
	query.Set("pagelen", pageSize)
	return fmt.Sprintf("%s/workspaces/%s/permissions%s?%s", strings.TrimRight(d.base(), "/"), workspace, suffix, query.Encode()), nil
}

func (d Directory) repositoryURL(workspace string) (string, error) {
	workspace, err := workspacePath(workspace)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/repositories/%s?pagelen=100", strings.TrimRight(d.base(), "/"), workspace), nil
}

func (d Directory) base() string {
	if strings.TrimSpace(d.BaseURL) == "" {
		return APIBaseURL
	}
	return d.BaseURL
}

func (d Directory) allowedNext(next string) string {
	next = strings.TrimSpace(next)
	if next == "" {
		return ""
	}
	parsed, err := url.Parse(next)
	if err != nil {
		return ""
	}
	base, err := url.Parse(d.base())
	if err != nil {
		return ""
	}
	if parsed.Host == "" {
		return base.ResolveReference(parsed).String()
	}
	if !strings.EqualFold(parsed.Host, base.Host) {
		return ""
	}
	return parsed.String()
}

// NormalizeAccountID accepts a Bitbucket UUID with or without braces.
func NormalizeAccountID(value string) (string, error) {
	parsed, err := uuid.Parse(strings.Trim(strings.TrimSpace(value), "{}"))
	if err != nil || parsed == uuid.Nil {
		return "", fmt.Errorf("invalid bitbucket account id")
	}
	return parsed.String(), nil
}

func workspacePath(value string) (string, error) {
	value = strings.TrimSpace(value)
	if normalized, err := NormalizeAccountID(value); err == nil {
		return url.PathEscape("{" + normalized + "}"), nil
	}
	if value == "" {
		return "", fmt.Errorf("bitbucket workspace is required")
	}
	return url.PathEscape(value), nil
}
