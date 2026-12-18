package public

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	ghcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/pulls"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
)

const runnerPullRequestBodyMaxBytes = 256 * 1024

type runnerOpenPullRequestRequest struct {
	Repository string `json:"repository"`
	Head       string `json:"head"`
	Base       string `json:"base"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Draft      bool   `json:"draft"`
}

type runnerPullRequestView struct {
	ID         uuid.UUID `json:"id"`
	Repository string    `json:"repository"`
	Number     int64     `json:"number"`
	URL        string    `json:"url"`
	Title      string    `json:"title"`
	State      string    `json:"state"`
}

func (s *Server) handleRunnerOpenPullRequest(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopePullRequestsWrite)
	if !ok {
		return
	}
	target, ok := s.runnerTaskTarget(w, r, scope)
	if !ok {
		return
	}
	var request runnerOpenPullRequestRequest
	if err := decodeRunnerJSON(w, r, &request, runnerPullRequestBodyMaxBytes); err != nil {
		return
	}
	redact, ok := s.pullRequestRedactor(w, r, scope)
	if !ok {
		return
	}

	pullRequest, err := factoryactions.OpenTaskPullRequest(r.Context(), s.ownerDeps(), s.BaseURL, target.factory, target.order, factoryactions.TaskPullRequestInput{
		Repository: request.Repository,
		Head:       request.Head,
		Base:       request.Base,
		Title:      redact(request.Title),
		Body:       redact(request.Body),
		Draft:      request.Draft,
		Run:        &factoryevents.RunRef{ID: target.canvasRunID},
	})
	if err != nil {
		writeRunnerPullRequestError(w, err)
		return
	}
	_ = writeJSON(w, http.StatusOK, runnerPullRequestViewFrom(pullRequest))
}

func (s *Server) handleRunnerListPullRequests(w http.ResponseWriter, r *http.Request) {
	target, ok := s.runnerOwnerTarget(runneraction.ScopePullRequestsRead)(w, r)
	if !ok {
		return
	}
	pullRequests, err := factoryactions.ListTaskPullRequests(database.DB(r.Context()), target.order)
	if err != nil {
		writeRunnerPullRequestError(w, err)
		return
	}
	views := make([]runnerPullRequestView, 0, len(pullRequests))
	for i := range pullRequests {
		views = append(views, runnerPullRequestViewFrom(&pullRequests[i]))
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{"pull_requests": views})
}

func runnerPullRequestViewFrom(pullRequest *models.FactoryPullRequest) runnerPullRequestView {
	return runnerPullRequestView{
		ID:         pullRequest.ID,
		Repository: pullRequest.Repository,
		Number:     pullRequest.Number,
		URL:        pullRequest.URL,
		Title:      pullRequest.Title,
		State:      pullRequest.State,
	}
}

type runnerLinkedPullRequest struct {
	PullRequestID uuid.UUID `json:"pull_request_id"`
}

type runnerReviewersRequest struct {
	runnerLinkedPullRequest
	Reviewers       []pulls.ReviewerIdentity `json:"reviewers"`
	ExpectedHeadSHA string                   `json:"expected_head_sha"`
}

type runnerCodeReviewRequest struct {
	runnerLinkedPullRequest
	factoryactions.CodeReviewInput
}

func reportRunnerReview(ctx context.Context, task *taskOwnerTarget, target *factoryactions.AutomationPullRequest, input runnerCodeReviewRequest) (any, error) {
	status, err := target.ReportReview(ctx, task.factory, task.order, task.canvasRunID, input.CodeReviewInput)
	return map[string]string{"status": status}, err
}

type runnerCommentRequest struct {
	runnerLinkedPullRequest
	Body string `json:"body"`
}

type runnerMergeRequest struct {
	runnerLinkedPullRequest
	Method          string `json:"method"`
	ExpectedHeadSHA string `json:"expected_head_sha"`
}

func (r runnerLinkedPullRequest) linkedID() uuid.UUID { return r.PullRequestID }

func runnerGitHubPullRequestHandler[T interface{ linkedID() uuid.UUID }](s *Server, grant runneraction.RunnerToolScope, operation func(context.Context, *taskOwnerTarget, *factoryactions.AutomationPullRequest, T) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		r = r.WithContext(ctx)
		scope, ok := s.authenticateRunner(w, r, grant)
		if !ok {
			return
		}
		var input T
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, runnerPullRequestBodyMaxBytes))
		decoder.DisallowUnknownFields()
		err := decoder.Decode(&input)
		if (err != nil && !errors.Is(err, io.EOF)) || (err == nil && !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF)) || len(r.URL.Query()) != 0 {
			http.Error(w, "Invalid pull request tool input", http.StatusBadRequest)
			return
		}
		if review, ok := any(&input).(*runnerCodeReviewRequest); ok && len(review.Findings) > 0 {
			redact, allowed := s.pullRequestRedactor(w, r, scope)
			if !allowed {
				return
			}
			for i := range review.Findings {
				if redact(review.Findings[i].Path) != review.Findings[i].Path {
					http.Error(w, "A finding path contains a credential.", http.StatusBadRequest)
					return
				}
				review.Findings[i].Body = redact(review.Findings[i].Body)
			}
		}
		if comment, ok := any(&input).(*runnerCommentRequest); ok {
			redact, allowed := s.pullRequestRedactor(w, r, scope)
			if !allowed {
				return
			}
			comment.Body = redact(comment.Body)
		}
		task, ok := s.runnerTaskTarget(w, r, scope)
		if !ok {
			return
		}
		target, err := factoryactions.ResolveAutomationPullRequest(database.DB(r.Context()), s.ownerDeps(), task.factory, task.order, task.canvasRunID, input.linkedID())
		if err != nil {
			writeRunnerGitHubPullRequestError(w, err)
			return
		}
		result, err := operation(r.Context(), task, target, input)
		if err != nil {
			writeRunnerGitHubPullRequestError(w, err)
			return
		}
		_ = writeJSON(w, http.StatusOK, result)
	}
}

func listRunnerReviewCandidates(ctx context.Context, _ *taskOwnerTarget, target *factoryactions.AutomationPullRequest, _ runnerLinkedPullRequest) (any, error) {
	pr, candidates, err := pulls.FindReviewCandidates(ctx, target.Client, target.PullRequest.Repository, int(target.PullRequest.Number))
	if err != nil {
		return nil, err
	}
	return map[string]any{"candidates": candidates, "head_sha": pr.GetHead().GetSHA(), "state": pr.GetState()}, nil
}

func ensureRunnerReviewers(ctx context.Context, _ *taskOwnerTarget, target *factoryactions.AutomationPullRequest, input runnerReviewersRequest) (any, error) {
	if err := pulls.ValidateDesiredReviewers(input.Reviewers); err != nil {
		return nil, runnerPullRequestInputError(err.Error())
	}
	outcome, err := pulls.EnsureMissingReviewers(ctx, target.Client, target.PullRequest.Repository, int(target.PullRequest.Number), input.Reviewers, strings.TrimSpace(input.ExpectedHeadSHA))
	if err != nil {
		return nil, err
	}
	return map[string]any{"status": outcome.Status, "reason": outcome.Reason, "head_sha": outcome.HeadSHA, "requested": outcome.Requested, "already_covered": outcome.AlreadyCovered}, nil
}

func addRunnerPullRequestComment(ctx context.Context, _ *taskOwnerTarget, target *factoryactions.AutomationPullRequest, input runnerCommentRequest) (any, error) {
	if strings.TrimSpace(input.Body) == "" {
		return nil, runnerPullRequestInputError("Enter a comment body.")
	}
	comment, _, err := target.Client.CreateIssueComment(ctx, target.PullRequest.Repository, int(target.PullRequest.Number), &github.IssueComment{Body: &input.Body})
	if err != nil {
		return nil, err
	}
	if comment.GetID() == 0 || comment.GetHTMLURL() == "" {
		return nil, errors.New("GitHub did not confirm comment creation")
	}
	return map[string]any{"id": comment.GetID(), "url": comment.GetHTMLURL()}, nil
}

func closeRunnerPullRequest(ctx context.Context, _ *taskOwnerTarget, target *factoryactions.AutomationPullRequest, _ runnerLinkedPullRequest) (any, error) {
	changed, err := target.Close(ctx)
	return map[string]any{"state": "closed", "changed": changed}, err
}

func mergeRunnerPullRequest(ctx context.Context, task *taskOwnerTarget, target *factoryactions.AutomationPullRequest, input runnerMergeRequest) (any, error) {
	method, err := pulls.ValidateMergeMethod(input.Method)
	if err != nil {
		return nil, runnerPullRequestInputError(err.Error())
	}
	head := strings.TrimSpace(input.ExpectedHeadSHA)
	if head == "" {
		return nil, runnerPullRequestInputError("Enter the expected head SHA.")
	}
	sha, err := target.Merge(ctx, task.factory, task.order, method, head)
	return map[string]any{"merged": true, "sha": sha}, err
}

type runnerPullRequestInputError string

func (e runnerPullRequestInputError) Error() string { return string(e) }

func writeRunnerGitHubPullRequestError(w http.ResponseWriter, err error) {
	var input *factoryactions.TaskPullRequestInputError
	var runnerInput runnerPullRequestInputError
	var conflict *factoryactions.AutomationPullRequestConflict
	switch {
	case errors.As(err, &input), errors.As(err, &runnerInput), errors.Is(err, models.ErrFactoryPullRequestRepositoryNotInWorkspace):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.As(err, &conflict), errors.Is(err, factoryactions.ErrTaskPullRequestGitHubNotConnected):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, context.DeadlineExceeded):
		http.Error(w, "GitHub did not answer in time. Check the pull request before you retry.", http.StatusGatewayTimeout)
	default:
		switch ghcommon.StatusCode(err) {
		case http.StatusTooManyRequests:
			http.Error(w, "GitHub rate limited this request.", http.StatusTooManyRequests)
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			http.Error(w, "GitHub denied access. Check the workspace connection permissions and repository rules.", http.StatusBadGateway)
		case http.StatusConflict, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
			http.Error(w, "GitHub rejected the operation. Check the pull request state and repository rules.", http.StatusConflict)
		default:
			http.Error(w, "SuperPlane could not confirm the operation. Check the pull request before you retry.", http.StatusBadGateway)
		}
	}
}

func writeRunnerPullRequestError(w http.ResponseWriter, err error) {
	var inputErr *factoryactions.TaskPullRequestInputError
	var githubErr *github.ErrorResponse
	var bitbucketErr *bitbucket.APIError
	switch {
	case errors.As(err, &inputErr):
		http.Error(w, inputErr.Error(), http.StatusBadRequest)
	case errors.Is(err, models.ErrFactoryPullRequestRepositoryNotInWorkspace):
		http.Error(w, "The pull request repository is not in this workspace.", http.StatusBadRequest)
	case errors.Is(err, factoryactions.ErrTaskPullRequestProviderUnsupported),
		errors.Is(err, factoryactions.ErrTaskPullRequestGitHubNotConnected),
		errors.Is(err, factoryactions.ErrTaskPullRequestBitbucketNotConnected),
		errors.Is(err, factoryactions.ErrTaskPullRequestOtherTask),
		errors.Is(err, models.ErrFactoryPullRequestAlreadyExists):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, factoryactions.ErrTaskPullRequestGitHubTimeout):
		http.Error(w, "GitHub did not answer in time. Try again later.", http.StatusGatewayTimeout)
	case errors.Is(err, factoryactions.ErrTaskPullRequestBitbucketTimeout):
		http.Error(w, "Bitbucket did not answer in time. Try again later.", http.StatusGatewayTimeout)
	case errors.As(err, &githubErr):
		http.Error(w, "GitHub rejected the pull request: "+githubErr.Message, http.StatusBadGateway)
	case errors.As(err, &bitbucketErr):
		http.Error(w, "Bitbucket rejected the pull request: "+bitbucketErr.Message, http.StatusBadGateway)
	default:
		log.WithError(err).Error("runner pull request request failed")
		http.Error(w, "Pull request request failed", http.StatusInternalServerError)
	}
}
