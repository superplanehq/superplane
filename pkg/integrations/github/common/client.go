package common

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/google/go-github/v84/github"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
	"golang.org/x/oauth2"
)

/*
 * For GitHub, we are using the SDK instead of plain HTTP calls,
 * so we need a way to create the client using the HTTP context.
 */
type transport struct {
	http core.HTTPContext
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.http.Do(req)
}

// HTTPRoundTripper sends GitHub SDK requests through SuperPlane HTTP checks
// (private-address and redirect policy).
func HTTPRoundTripper(httpCtx core.HTTPContext) (http.RoundTripper, error) {
	if httpCtx == nil {
		return nil, fmt.Errorf("HTTP context is required")
	}
	return &transport{http: httpCtx}, nil
}

type Client struct {
	authMethod   string
	ownerType    string
	owner        string
	host         Host
	underlying   *github.Client
	app          *github.Client
	installation *ghinstallation.Transport
}

func (c *Client) RepositoryFullName(repository string) string {
	owner, name := c.ownerAndName(repository)
	return owner + "/" + name
}

func (c *Client) Host() Host {
	if c == nil {
		return DotCom()
	}
	if c.host.Kind == "" && c.host.Hostname == "" {
		return DotCom()
	}
	return c.host
}

func ApplyHostToGitHubClient(client *github.Client, h Host) (*github.Client, error) {
	if h.IsDotCom() {
		return client, nil
	}
	return client.WithEnterpriseURLs(h.APIURL(), h.UploadURL())
}

func ApplyHostToInstallationTransport(itr *ghinstallation.Transport, h Host) {
	if itr == nil || h.IsDotCom() {
		return
	}
	itr.BaseURL = strings.TrimSuffix(h.APIURL(), "/")
}

func ApplyHostToAppsTransport(itr *ghinstallation.AppsTransport, h Host) {
	if itr == nil || h.IsDotCom() {
		return
	}
	itr.BaseURL = strings.TrimSuffix(h.APIURL(), "/")
}

func IsNotFoundError(err error) bool {
	return StatusCode(err) == http.StatusNotFound
}

func IsForbiddenError(err error) bool {
	return StatusCode(err) == http.StatusForbidden
}

func StatusCode(err error) int {
	var githubErr *github.ErrorResponse
	if errors.As(err, &githubErr) && githubErr.Response != nil {
		return githubErr.Response.StatusCode
	}

	var installationErr *ghinstallation.HTTPError
	if errors.As(err, &installationErr) && installationErr.Response != nil {
		return installationErr.Response.StatusCode
	}
	return 0
}

func (c *Client) FindRepository(repository string) (*github.Repository, error) {
	repo, _, err := c.GetRepository(context.Background(), repository)
	if err != nil {
		return nil, fmt.Errorf("failed to get repository: %w", err)
	}

	return repo, nil
}

func (c *Client) GetRepository(ctx context.Context, repository string) (*github.Repository, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.Get(ctx, owner, name)
}

// FindRepositoryInScope reads a repository only if it belongs to the
// connection's repository catalog.
func (c *Client) FindRepositoryInScope(ctx context.Context, name string) (*github.Repository, error) {
	owner, repository := c.ownerAndName(name)
	allowed, err := c.repositoryInScope(ctx, owner, repository)
	if err != nil || !allowed {
		return nil, err
	}
	result, _, err := c.GetRepository(ctx, name)
	if IsNotFoundError(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(name, result.GetFullName()) {
		return nil, nil
	}
	if c.installation != nil {
		options := c.installation.InstallationTokenOptions
		if options != nil && !slices.Contains(options.RepositoryIDs, result.GetID()) {
			return nil, nil
		}
	}
	return result, nil
}

func (c *Client) repositoryInScope(ctx context.Context, owner, repository string) (bool, error) {
	if c.authMethod == AuthMethodApp {
		// A metadata request can return public repositories outside the installation.
		installation, _, err := c.app.Apps.FindRepositoryInstallation(ctx, owner, repository)
		if IsNotFoundError(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return installation.GetID() == c.installation.InstallationID() && installation.SuspendedAt == nil, nil
	}
	switch c.ownerType {
	case OwnerTypeOrganization:
		return strings.EqualFold(owner, c.owner), nil
	case OwnerTypeUser:
		user, _, err := c.underlying.Users.Get(ctx, "")
		if err != nil {
			return false, err
		}
		return strings.EqualFold(owner, user.GetLogin()), nil
	default:
		return false, fmt.Errorf("invalid owner type: %s", c.ownerType)
	}
}

func (c *Client) GetOrganizationMembership(ctx context.Context, organization, login string) (*github.Membership, *github.Response, error) {
	return c.underlying.Organizations.GetOrgMembership(ctx, login, organization)
}

// ownerAndName accepts either "repo" (scoped to the integration owner) or
// "owner/repo". Claude components need the latter; GitHub components historically
// stored the short name.
//
// Multi-segment values (e.g. a duplicated "owner/owner/repo") use the first and
// last segments so we never call the API as /repos/{owner}/{owner/repo}, which
// GitHub rejects.
func (c *Client) ownerAndName(repository string) (owner, name string) {
	repository = strings.TrimSpace(repository)
	if repository == "" {
		return c.owner, repository
	}

	parts := strings.Split(repository, "/")
	if len(parts) >= 2 && parts[0] != "" && parts[len(parts)-1] != "" {
		return parts[0], parts[len(parts)-1]
	}

	return c.owner, repository
}

func (c *Client) ListRepositories() ([]*github.Repository, error) {
	return c.ListRepositoriesContext(context.Background())
}

// ListRepositoriesContext uses the caller's context for every repository page.
func (c *Client) ListRepositoriesContext(ctx context.Context) ([]*github.Repository, error) {
	var allRepos []*github.Repository
	page := 0
	for {
		repos, next, err := c.ListRepositoriesPage(ctx, page)
		if err != nil {
			return nil, err
		}
		allRepos = append(allRepos, repos...)
		if next == 0 {
			return allRepos, nil
		}
		page = next
	}
}

// ListRepositoriesPage reads one page using the integration's repository scope.
func (c *Client) ListRepositoriesPage(ctx context.Context, page int) ([]*github.Repository, int, error) {
	opts := github.ListOptions{Page: page, PerPage: 100}
	var repos []*github.Repository
	var resp *github.Response
	var err error
	switch c.authMethod {
	case AuthMethodApp:
		var result *github.ListRepositories
		result, resp, err = c.underlying.Apps.ListRepos(ctx, &opts)
		if err == nil {
			repos = result.Repositories
		}
	case AuthMethodPAT:
		switch c.ownerType {
		case OwnerTypeUser:
			repos, resp, err = c.underlying.Repositories.ListByAuthenticatedUser(ctx, &github.RepositoryListByAuthenticatedUserOptions{
				Affiliation: "owner", Sort: "updated", ListOptions: opts,
			})
		case OwnerTypeOrganization:
			repos, resp, err = c.underlying.Repositories.ListByOrg(ctx, c.owner, &github.RepositoryListByOrgOptions{
				Sort: "updated", ListOptions: opts,
			})
		default:
			return nil, 0, fmt.Errorf("invalid owner type: %s", c.ownerType)
		}
	default:
		return nil, 0, fmt.Errorf("invalid auth method: %s", c.authMethod)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list repositories from GitHub API: %w", err)
	}
	return repos, resp.NextPage, nil
}

func (c *Client) ListBranches(ctx context.Context, repository string, opts *github.BranchListOptions) ([]*github.Branch, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.ListBranches(ctx, owner, name, opts)
}

func (c *Client) CreateIssueReaction(ctx context.Context, repository string, commentID int64, content string) (*github.Reaction, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Reactions.CreateIssueCommentReaction(ctx, owner, name, commentID, content)
}

func (c *Client) CreateReviewCommentReaction(ctx context.Context, repository string, commentID int64, content string) (*github.Reaction, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Reactions.CreatePullRequestCommentReaction(ctx, owner, name, commentID, content)
}

func (c *Client) CreatePullRequestReview(ctx context.Context, repository string, pullNumber int, review *github.PullRequestReviewRequest) (*github.PullRequestReview, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.PullRequests.CreateReview(ctx, owner, name, pullNumber, review)
}

func (c *Client) CreatePullRequest(ctx context.Context, repository string, pullRequest *github.NewPullRequest) (*github.PullRequest, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.PullRequests.Create(ctx, owner, name, pullRequest)
}

func (c *Client) GetPullRequest(ctx context.Context, repository string, pullNumber int) (*github.PullRequest, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.PullRequests.Get(ctx, owner, name, pullNumber)
}

func (c *Client) GetCommit(ctx context.Context, repository, sha string) (*github.RepositoryCommit, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.GetCommit(ctx, owner, name, sha, nil)
}

// ListPullRequests returns one page of a repository's pull requests.
//
// This is the plain REST endpoint, which draws on the 5000-per-hour budget.
// Prefer it over a Search query, because Search allows only 30 requests a
// minute per installation.
func (c *Client) ListPullRequests(
	ctx context.Context,
	repository string,
	opts *github.PullRequestListOptions,
) ([]*github.PullRequest, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.PullRequests.List(ctx, owner, name, opts)
}

// HeadFilter builds the "owner:branch" value GitHub's pull request list "head"
// filter requires, using repository to resolve the owner the same way every
// other call on this client does. If branch already carries an "owner:"
// prefix (for example, a cross-repository head), it is returned unchanged.
func (c *Client) HeadFilter(repository, branch string) string {
	branch = strings.TrimSpace(branch)
	if strings.Contains(branch, ":") {
		return branch
	}

	owner, _ := c.ownerAndName(repository)
	return owner + ":" + branch
}

// ListCommits returns one page of a repository's commits.
//
// The commit message carries the trailers a squashed merge collected, which name
// the co-authors of the work. A pull request listing does not include them.
func (c *Client) ListCommits(
	ctx context.Context,
	repository string,
	opts *github.CommitsListOptions,
) ([]*github.RepositoryCommit, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.ListCommits(ctx, owner, name, opts)
}

func (c *Client) ListReviews(ctx context.Context, repository string, pullNumber int) ([]*github.PullRequestReview, error) {
	owner, name := c.ownerAndName(repository)
	opts := &github.ListOptions{PerPage: 100}

	var all []*github.PullRequestReview
	for {
		reviews, resp, err := c.underlying.PullRequests.ListReviews(ctx, owner, name, pullNumber, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to list reviews: %w", err)
		}

		all = append(all, reviews...)
		if resp == nil || resp.NextPage == 0 {
			return all, nil
		}

		opts.Page = resp.NextPage
	}
}

func (c *Client) GetReview(ctx context.Context, repository string, pullNumber int, reviewID int64) (*github.PullRequestReview, error) {
	owner, name := c.ownerAndName(repository)
	review, _, err := c.underlying.PullRequests.GetReview(ctx, owner, name, pullNumber, reviewID)
	return review, err
}

func (c *Client) ListPullRequestComments(ctx context.Context, repository string, pullNumber int) ([]*github.PullRequestComment, error) {
	owner, name := c.ownerAndName(repository)
	opts := &github.PullRequestListCommentsOptions{
		ListOptions: github.ListOptions{PerPage: 100},
	}

	var all []*github.PullRequestComment
	for {
		comments, resp, err := c.underlying.PullRequests.ListComments(ctx, owner, name, pullNumber, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to list pull request comments: %w", err)
		}

		all = append(all, comments...)
		if resp == nil || resp.NextPage == 0 {
			return all, nil
		}

		opts.Page = resp.NextPage
	}
}

func (c *Client) ListPullRequestReviewComments(
	ctx context.Context,
	repository string,
	pullNumber int,
	reviewID int64,
) ([]*github.PullRequestComment, error) {
	owner, name := c.ownerAndName(repository)
	opts := &github.ListOptions{PerPage: 100}

	var all []*github.PullRequestComment
	for {
		comments, resp, err := c.underlying.PullRequests.ListReviewComments(ctx, owner, name, pullNumber, reviewID, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to list review comments: %w", err)
		}

		all = append(all, comments...)
		if resp == nil || resp.NextPage == 0 {
			return all, nil
		}

		opts.Page = resp.NextPage
	}
}

// ListIssueComments returns an issue's comments oldest first, paginating
// through every page. It uses the REST Issues.ListComments endpoint, which
// returns issue comments only, never pull request review comments.
func (c *Client) ListIssueComments(ctx context.Context, repository string, issueNumber int) ([]*github.IssueComment, error) {
	owner, name := c.ownerAndName(repository)
	opts := &github.IssueListCommentsOptions{
		Sort:        github.Ptr("created"),
		Direction:   github.Ptr("asc"),
		ListOptions: github.ListOptions{PerPage: 100},
	}

	var all []*github.IssueComment
	for {
		comments, resp, err := c.underlying.Issues.ListComments(ctx, owner, name, issueNumber, opts)
		if err != nil {
			return nil, fmt.Errorf("failed to list issue comments: %w", err)
		}

		all = append(all, comments...)
		if resp == nil || resp.NextPage == 0 {
			return all, nil
		}

		opts.Page = resp.NextPage
	}
}

func (c *Client) EditPullRequest(ctx context.Context, repository string, pullNumber int, pullRequest *github.PullRequest) (*github.PullRequest, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.PullRequests.Edit(ctx, owner, name, pullNumber, pullRequest)
}

// MarkPullRequestReadyForReview takes a pull request out of the draft state.
// GitHub exposes this only through the GraphQL API, so it is the one pull
// request operation that cannot delegate to the REST client. It takes the pull
// request node ID (github.PullRequest.NodeID), not the pull request number.
func (c *Client) MarkPullRequestReadyForReview(ctx context.Context, pullRequestID string) error {
	const mutation = `mutation($pullRequestId: ID!) {
	  markPullRequestReadyForReview(input: {pullRequestId: $pullRequestId}) {
	    pullRequest {
	      number
	      isDraft
	    }
	  }
	}`

	return c.doGraphQL(ctx, mutation, map[string]any{"pullRequestId": pullRequestID}, nil)
}

func (c *Client) MergePullRequest(ctx context.Context, repository string, pullNumber int, commitMessage string, options *github.PullRequestOptions) (*github.PullRequestMergeResult, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.PullRequests.Merge(ctx, owner, name, pullNumber, commitMessage, options)
}

func (c *Client) AddPullRequestReviewers(ctx context.Context, repository string, pullNumber int, reviewers github.ReviewersRequest) (*github.PullRequest, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.PullRequests.RequestReviewers(ctx, owner, name, pullNumber, reviewers)
}

func (c *Client) RemovePullRequestReviewers(ctx context.Context, repository string, pullNumber int, reviewers github.ReviewersRequest) (*github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.PullRequests.RemoveReviewers(ctx, owner, name, pullNumber, reviewers)
}

func (c *Client) CreateStatus(ctx context.Context, repository string, sha string, status github.RepoStatus) (*github.RepoStatus, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.CreateStatus(ctx, owner, name, sha, status)
}

func (c *Client) GetCombinedStatus(ctx context.Context, repository string, ref string, opts *github.ListOptions) (*github.CombinedStatus, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.GetCombinedStatus(ctx, owner, name, ref, opts)
}

func (c *Client) ListCheckRunsForRef(ctx context.Context, repository string, ref string, opts *github.ListCheckRunsOptions) (*github.ListCheckRunsResults, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Checks.ListCheckRunsForRef(ctx, owner, name, ref, opts)
}

func (c *Client) CreateCheckRun(ctx context.Context, repository string, opts github.CreateCheckRunOptions) (*github.CheckRun, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Checks.CreateCheckRun(ctx, owner, name, opts)
}

func (c *Client) UpdateCheckRun(ctx context.Context, repository string, id int64, opts github.UpdateCheckRunOptions) (*github.CheckRun, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Checks.UpdateCheckRun(ctx, owner, name, id, opts)
}

// GetBranchProtection returns required status checks for a branch. A missing
// or unreadable rule is not an error: GitHub answers 404 when the branch is
// open, and 403 when the installation cannot read Administration rules.
func (c *Client) GetBranchProtection(ctx context.Context, repository, branch string) (*github.Protection, error) {
	owner, name := c.ownerAndName(repository)
	protection, _, err := c.underlying.Repositories.GetBranchProtection(ctx, owner, name, branch)
	if err != nil {
		// 404: the branch is open. 403: the installation cannot read
		// Administration rules. Neither should hide observed PR checks.
		if IsNotFoundError(err) || IsForbiddenError(err) {
			return nil, nil
		}
		return nil, err
	}
	return protection, nil
}

func (c *Client) CreateDeployment(ctx context.Context, repository string, request *github.DeploymentRequest) (*github.Deployment, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.CreateDeployment(ctx, owner, name, request)
}

func (c *Client) CreateDeploymentStatus(ctx context.Context, repository string, deploymentID int64, request *github.DeploymentStatusRequest) (*github.DeploymentStatus, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.CreateDeploymentStatus(ctx, owner, name, deploymentID, request)
}

func (c *Client) CreateWorkflowDispatchEvent(ctx context.Context, repository string, workflowFile string, request github.CreateWorkflowDispatchEventRequest) (*github.WorkflowDispatchRunDetails, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Actions.CreateWorkflowDispatchEventByFileName(ctx, owner, name, workflowFile, request)
}

func (c *Client) GetRepositoryPermissionLevel(ctx context.Context, repository string, username string) (*github.RepositoryPermissionLevel, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	permission, response, err := c.underlying.Repositories.GetPermissionLevel(ctx, owner, name, username)
	var apiError *github.ErrorResponse
	if IsNotFoundError(err) && errors.As(err, &apiError) && apiError.Message == username+" is not a user" {
		// Missing authors cannot have repository access. Keep other 404s as
		// errors because they can indicate an inaccessible repository.
		return &github.RepositoryPermissionLevel{
			Permission: github.Ptr("none"),
			RoleName:   github.Ptr("none"),
		}, response, nil
	}

	return permission, response, err
}

// RepositoryPermissionAllowsTriage excludes read-only access on public repositories.
func RepositoryPermissionAllowsTriage(permission *github.RepositoryPermissionLevel) bool {
	switch permission.GetPermission() {
	case "triage", "write", "maintain", "admin":
		return true
	case "read":
		// GitHub maps the triage role to the legacy read permission.
		return permission.GetRoleName() == "triage"
	default:
		return false
	}
}

func (c *Client) CancelWorkflowRun(repository string, workflowRunID int64) (*github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Actions.CancelWorkflowRunByID(context.Background(), owner, name, workflowRunID)
}

func (c *Client) GetWorkflowRun(repository string, workflowRunID int64) (*github.WorkflowRun, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Actions.GetWorkflowRunByID(context.Background(), owner, name, workflowRunID)
}

func (c *Client) AddIssueAssignees(ctx context.Context, repository string, issueNumber int, assignees []string) (*github.Issue, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Issues.AddAssignees(ctx, owner, name, issueNumber, assignees)
}

func (c *Client) RemoveIssueAssignees(ctx context.Context, repository string, issueNumber int, assignees []string) (*github.Issue, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Issues.RemoveAssignees(ctx, owner, name, issueNumber, assignees)
}

func (c *Client) CreateIssueComment(ctx context.Context, repository string, issueNumber int, comment *github.IssueComment) (*github.IssueComment, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Issues.CreateComment(ctx, owner, name, issueNumber, comment)
}

func (c *Client) GetIssueComment(ctx context.Context, repository string, commentID int64) (*github.IssueComment, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Issues.GetComment(ctx, owner, name, commentID)
}

func (c *Client) EditIssueComment(ctx context.Context, repository string, commentID int64, comment *github.IssueComment) (*github.IssueComment, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Issues.EditComment(ctx, owner, name, commentID, comment)
}

func (c *Client) CreateIssue(ctx context.Context, repository string, issue *github.IssueRequest) (*github.Issue, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Issues.Create(ctx, owner, name, issue)
}

func (c *Client) GetIssue(ctx context.Context, repository string, issueNumber int) (*github.Issue, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Issues.Get(ctx, owner, name, issueNumber)
}

// ListOpenDependabotAlerts reads open Dependabot alerts for a repository,
// newest first. GitHub returns 403 when alerts are turned off or the app
// cannot read them.
func (c *Client) ListOpenDependabotAlerts(ctx context.Context, repository string, limit int) ([]*github.DependabotAlert, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	if limit < 1 {
		limit = 1
	}
	if limit > 100 {
		limit = 100
	}
	state := "open"
	sort := "created"
	direction := "desc"
	return c.underlying.Dependabot.ListRepoAlerts(ctx, owner, name, &github.ListAlertsOptions{
		State:     &state,
		Sort:      &sort,
		Direction: &direction,
		ListOptions: github.ListOptions{
			PerPage: limit,
		},
	})
}

func (c *Client) ListAllOpenDependabotAlerts(ctx context.Context, repository string) ([]*github.DependabotAlert, error) {
	owner, name := c.ownerAndName(repository)
	state := "open"
	sort := "created"
	direction := "desc"
	options := &github.ListAlertsOptions{
		State:     &state,
		Sort:      &sort,
		Direction: &direction,
		ListOptions: github.ListOptions{
			PerPage: 100,
		},
	}

	alerts := []*github.DependabotAlert{}
	for {
		page, response, err := c.underlying.Dependabot.ListRepoAlerts(ctx, owner, name, options)
		if err != nil {
			return nil, err
		}
		alerts = append(alerts, page...)
		if response.NextPage == 0 {
			return alerts, nil
		}
		options.ListOptions.Page = response.NextPage
	}
}

func (c *Client) GetDependabotAlert(ctx context.Context, repository string, number int) (*github.DependabotAlert, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Dependabot.GetRepoAlert(ctx, owner, name, number)
}

func (c *Client) EditIssue(ctx context.Context, repository string, issueNumber int, issue *github.IssueRequest) (*github.Issue, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Issues.Edit(ctx, owner, name, issueNumber, issue)
}

func (c *Client) AddLabelsToIssue(ctx context.Context, repository string, issueNumber int, labels []string) ([]*github.Label, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Issues.AddLabelsToIssue(ctx, owner, name, issueNumber, labels)
}

func (c *Client) RemoveLabelForIssue(ctx context.Context, repository string, issueNumber int, label string) (*github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Issues.RemoveLabelForIssue(ctx, owner, name, issueNumber, label)
}

func (c *Client) ListLabelsForIssue(ctx context.Context, repository string, issueNumber int) ([]*github.Label, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Issues.ListLabelsByIssue(ctx, owner, name, issueNumber, nil)
}

// ListLabelsForRepository lists the labels defined in a repository, not the
// labels of a single issue. Settings screens use it to offer the labels that
// exist instead of a hardcoded list.
func (c *Client) ListLabelsForRepository(ctx context.Context, repository string, opts *github.ListOptions) ([]*github.Label, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Issues.ListLabels(ctx, owner, name, opts)
}

func (c *Client) GetRef(repository string, ref string) (*github.Reference, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Git.GetRef(context.Background(), owner, name, ref)
}

func (c *Client) DeleteRef(ctx context.Context, repository string, ref string) (*github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Git.DeleteRef(ctx, owner, name, ref)
}

func (c *Client) GetRelease(ctx context.Context, repository string, id int64) (*github.RepositoryRelease, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.GetRelease(ctx, owner, name, id)
}

func (c *Client) CreateRelease(ctx context.Context, repository string, release *github.RepositoryRelease) (*github.RepositoryRelease, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.CreateRelease(ctx, owner, name, release)
}

func (c *Client) EditRelease(ctx context.Context, repository string, id int64, release *github.RepositoryRelease) (*github.RepositoryRelease, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.EditRelease(ctx, owner, name, id, release)
}

func (c *Client) GenerateReleaseNotes(ctx context.Context, repository string, options *github.GenerateNotesOptions) (*github.RepositoryReleaseNotes, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.GenerateReleaseNotes(ctx, owner, name, options)
}

func (c *Client) ListReleases(ctx context.Context, repository string, options *github.ListOptions) ([]*github.RepositoryRelease, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.ListReleases(ctx, owner, name, options)
}

func (c *Client) GetReleaseByTag(ctx context.Context, repository string, tag string) (*github.RepositoryRelease, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.GetReleaseByTag(ctx, owner, name, tag)
}

func (c *Client) GetLatestRelease(ctx context.Context, repository string) (*github.RepositoryRelease, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.GetLatestRelease(ctx, owner, name)
}

func (c *Client) DeleteRelease(ctx context.Context, repository string, id int64) (*github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.DeleteRelease(ctx, owner, name, id)
}

func (c *Client) CreateHook(ctx context.Context, repository string, hook *github.Hook) (*github.Hook, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.CreateHook(ctx, owner, name, hook)
}

func (c *Client) DeleteHook(ctx context.Context, repository string, hookID int64) (*github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.DeleteHook(ctx, owner, name, hookID)
}

func (c *Client) ListHooks(ctx context.Context, repository string, options *github.ListOptions) ([]*github.Hook, *github.Response, error) {
	owner, name := c.ownerAndName(repository)
	return c.underlying.Repositories.ListHooks(ctx, owner, name, options)
}

func (c *Client) GetOrganizationUsageReport() (*github.UsageReport, *github.Response, error) {
	return c.underlying.Billing.GetOrganizationUsageReport(context.Background(), c.owner, nil)
}

// SearchIssues wraps the /search/issues endpoint. The Velocity page uses it to
// list a repository's merged pull requests within a window; keeping the SDK
// pass-through thin means callers can build any query GitHub Search supports
// (issues, PRs, drafts, authors) without a new helper per shape.
func (c *Client) SearchIssues(ctx context.Context, query string, opts *github.SearchOptions) (*github.IssuesSearchResult, *github.Response, error) {
	return c.underlying.Search.Issues(ctx, query, opts)
}

type graphQLRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables,omitempty"`
}

// graphQLResponse reports a failure in its `errors` array on an HTTP 200, so
// err() turns that array into a regular error.
type graphQLResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// doGraphQL sends a mutation or query to GitHub's GraphQL endpoint, reusing the
// REST client so that authentication and the HTTP context transport apply.
// A query that reads data passes a target for the `data` object; a mutation
// passes nil.
func (c *Client) doGraphQL(ctx context.Context, query string, variables map[string]any, data any) error {
	request, err := c.underlying.NewRequest(http.MethodPost, c.Host().GraphQLURL(), graphQLRequest{
		Query:     query,
		Variables: variables,
	})
	if err != nil {
		return fmt.Errorf("failed to build GraphQL request: %w", err)
	}

	var response graphQLResponse
	if _, err := c.underlying.Do(ctx, request, &response); err != nil {
		return err
	}

	if err := response.err(); err != nil {
		return err
	}

	if data == nil || len(response.Data) == 0 {
		return nil
	}

	if err := json.Unmarshal(response.Data, data); err != nil {
		return fmt.Errorf("failed to read GraphQL response: %w", err)
	}

	return nil
}

func (r graphQLResponse) err() error {
	if len(r.Errors) == 0 {
		return nil
	}

	messages := []string{}
	for _, e := range r.Errors {
		if e.Message != "" {
			messages = append(messages, e.Message)
		}
	}

	if len(messages) == 0 {
		return errors.New("GraphQL request failed")
	}

	return errors.New(strings.Join(messages, ": "))
}

func (c *Client) HTTPDo(req *http.Request) (*http.Response, error) {
	if c == nil || c.underlying == nil {
		return nil, fmt.Errorf("github client is not configured")
	}
	if req == nil || req.URL == nil || req.URL.Scheme != "https" || !c.Host().Matches(req.URL.Hostname()) {
		return nil, fmt.Errorf("github request URL is not allowed")
	}
	return c.underlying.Client().Do(req) // #nosec G704 -- the scheme and configured GitHub host are allowlisted above.
}

func NewClient(ctx core.IntegrationContext, httpCtx core.HTTPContext) (*Client, error) {
	if !ctx.LegacySetup() {
		return newClientFromStorageContexts(httpCtx, ctx.Properties(), ctx.Secrets(), HostFromIntegration(ctx))
	}

	var metadata Metadata
	if err := mapstructure.Decode(ctx.GetMetadata(), &metadata); err != nil {
		return nil, fmt.Errorf("failed to decode metadata: %v", err)
	}

	installationID := metadata.InstallationID
	appID := metadata.GitHubApp.ID
	owner := metadata.Owner
	pem := ""
	var repositoryIDs []int64
	if metadata.HostedApp {
		hosted, err := resolveHostedAppBinding(SetupDB(httpCtx), ctx, models.ListVCSProviderBindingRepositories)
		if err != nil {
			return nil, err
		}
		installationID = strconv.FormatInt(hosted.ID, 10)
		appID = hosted.App.ID
		owner = hosted.Installation.AccountLogin
		pem = hosted.App.PrivateKey
		repositoryIDs = hosted.RepositoryIDs
	} else {
		var err error
		pem, err = LegacyAppPrivateKey(ctx, metadata)
		if err != nil {
			return nil, fmt.Errorf("failed to find PEM: %v", err)
		}
	}

	ID, err := strconv.ParseInt(installationID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("failed to parse installation ID: %v", err)
	}

	return newAppClient(httpCtx, HostFromIntegration(ctx), owner, determineLegacyOwnerType(ctx), appID, ID, []byte(pem), repositoryIDs)
}

func determineLegacyOwnerType(ctx core.IntegrationContext) string {
	_, err := ctx.GetConfig("organization")
	if err != nil {
		return OwnerTypeUser
	}

	return OwnerTypeOrganization
}

func newClientFromStorageContexts(httpCtx core.HTTPContext, properties core.IntegrationPropertyStorageReader, secrets core.IntegrationSecretStorageReader, host Host) (*Client, error) {
	authMethod, err := properties.GetString(PropertyAuthMethod)
	if err != nil {
		return nil, fmt.Errorf("failed to get authentication method: %v", err)
	}

	owner, err := properties.GetString(PropertyOwner)
	if err != nil {
		return nil, fmt.Errorf("failed to get owner: %v", err)
	}

	ownerType, err := properties.GetString(PropertyOwnerType)
	if err != nil {
		return nil, fmt.Errorf("failed to get owner type: %v", err)
	}

	switch authMethod {
	case AuthMethodPAT:
		return newPATClient(owner, ownerType, httpCtx, secrets, host)
	case AuthMethodApp:
		return newGitHubAppClient(owner, ownerType, httpCtx, properties, secrets, host)
	default:
		return nil, fmt.Errorf("invalid authentication method: %s", authMethod)
	}
}

// NewTokenGitHubClient builds a go-github client that sends PAT requests
// through SuperPlane HTTP checks (private-address and redirect policy).
func NewTokenGitHubClient(httpCtx core.HTTPContext, token string, host Host) (*github.Client, error) {
	if httpCtx == nil {
		return nil, fmt.Errorf("HTTP context is required")
	}

	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("PAT is required")
	}

	return ApplyHostToGitHubClient(github.NewClient(&http.Client{
		Transport: &oauth2.Transport{
			Base:   &transport{http: httpCtx},
			Source: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token}),
		},
	}), host)
}

func newPATClient(owner string, ownerType string, httpCtx core.HTTPContext, secrets core.IntegrationSecretStorageReader, host Host) (*Client, error) {
	pat, err := secrets.Get(SecretPAT)
	if err != nil {
		return nil, fmt.Errorf("failed to get PAT: %v", err)
	}

	underlying, err := NewTokenGitHubClient(httpCtx, string(pat), host)
	if err != nil {
		return nil, fmt.Errorf("failed to configure GitHub API host: %v", err)
	}

	return &Client{
		authMethod: AuthMethodPAT,
		ownerType:  ownerType,
		owner:      owner,
		host:       host,
		underlying: underlying,
	}, nil
}

func newGitHubAppClient(owner string, ownerType string, httpCtx core.HTTPContext, properties core.IntegrationPropertyStorageReader, secrets core.IntegrationSecretStorageReader, host Host) (*Client, error) {
	appID, err := properties.GetString(PropertyAppID)
	if err != nil {
		return nil, fmt.Errorf("failed to get GitHub app ID: %v", err)
	}

	appNumber, err := strconv.ParseInt(appID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("failed to parse GitHub app ID: %v", err)
	}

	installationID, err := properties.GetString(PropertyAppInstallationID)
	if err != nil {
		return nil, fmt.Errorf("failed to get installation ID: %v", err)
	}

	installationNumber, err := strconv.ParseInt(installationID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("failed to parse installation ID: %v", err)
	}

	pem, err := secrets.Get(SecretAppPEM)
	if err != nil {
		return nil, fmt.Errorf("failed to get PEM: %v", err)
	}

	return newAppClient(httpCtx, host, owner, ownerType, appNumber, installationNumber, []byte(pem), nil)
}

func newAppClient(httpCtx core.HTTPContext, host Host, owner, ownerType string, appID, installationID int64, pem []byte, repositoryIDs []int64) (*Client, error) {
	appTransport, err := ghinstallation.NewAppsTransport(&transport{http: httpCtx}, appID, pem)
	if err != nil {
		return nil, fmt.Errorf("failed to create apps transport: %v", err)
	}
	ApplyHostToAppsTransport(appTransport, host)
	app, err := ApplyHostToGitHubClient(github.NewClient(&http.Client{Transport: appTransport}), host)
	if err != nil {
		return nil, fmt.Errorf("failed to configure GitHub API host: %v", err)
	}

	itr := ghinstallation.NewFromAppsTransport(appTransport, installationID)
	if repositoryIDs != nil {
		if err := RestrictHostedAppTransport(itr, repositoryIDs); err != nil {
			return nil, err
		}
	}
	ApplyHostToInstallationTransport(itr, host)
	underlying, err := ApplyHostToGitHubClient(github.NewClient(&http.Client{Transport: itr}), host)
	if err != nil {
		return nil, fmt.Errorf("failed to configure GitHub API host: %v", err)
	}

	return &Client{
		authMethod:   AuthMethodApp,
		ownerType:    ownerType,
		owner:        owner,
		host:         host,
		underlying:   underlying,
		app:          app,
		installation: itr,
	}, nil
}

func FindSecret(ctx core.IntegrationContext, secretName string) (string, error) {
	secrets, err := ctx.GetSecrets()
	if err != nil {
		return "", err
	}

	for _, secret := range secrets {
		if secret.Name == secretName {
			return string(secret.Value), nil
		}
	}

	return "", fmt.Errorf("secret %s not found: %w", secretName, core.ErrSecretKeyNotFound)
}

// GitHubClient shares the integration's authenticated transport with the workspace configuration loader.
func (c *Client) GitHubClient() *github.Client { return c.underlying }
