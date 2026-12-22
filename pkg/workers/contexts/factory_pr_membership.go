package contexts

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/go-github/v84/github"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/metadata"
)

// PullRequestAccessCheck returns a skip reason unless the author or approver has triage access.
type PullRequestAccessCheck func(repository, author, approver string) string

func NewPullRequestAccessCheck(ctx context.Context, integration core.IntegrationContext, httpContext core.HTTPContext) PullRequestAccessCheck {
	return func(repository, author, approver string) string {
		if integration == nil || httpContext == nil {
			return "GitHub credentials are unavailable. Check the GitHub connection."
		}
		owner, name, _ := strings.Cut(repository, "/")
		if !githubAccountLogin.MatchString(owner) || name == "" || strings.ContainsAny(name, "/%?#\\") {
			return "The base repository is invalid. Check the workspace repositories."
		}
		if strings.TrimSpace(author) == "" {
			return "The PR author has no valid GitHub login. Check the author in GitHub before redelivering the webhook."
		}
		lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		// Use intake's permission lookup, including its approver fallback and error handling.
		result, err := (&metadata.GetRepositoryPermission{}).Call(core.ActionCallContext{
			Context: lookup, Integration: integration, HTTP: httpContext,
			Configuration: map[string]any{"repository": repository, "username": author, "fallbackUsername": approver},
		})
		if err != nil {
			return repositoryAccessLookupFailure(err)
		}
		permission, _ := result.(*github.RepositoryPermissionLevel)
		if common.RepositoryPermissionAllowsTriage(permission) {
			return ""
		}
		return "The PR author or approver must have triage or higher repository access."
	}
}

var githubAccountLogin = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func repositoryAccessLookupFailure(err error) string {
	var rateLimit *github.RateLimitError
	var abuseLimit *github.AbuseRateLimitError
	if errors.As(err, &rateLimit) || errors.As(err, &abuseLimit) || common.StatusCode(err) == http.StatusTooManyRequests {
		return "GitHub limited repository permission requests. Wait for the rate limit to reset, then redeliver the webhook."
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "The GitHub repository permission request timed out. Redeliver the webhook when GitHub is available."
	}
	switch common.StatusCode(err) {
	case http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden:
		return "GitHub denied access to repository permissions. Check the GitHub connection and its repository access."
	}
	return "The GitHub repository permission request failed. Check the GitHub connection before redelivering the webhook."
}
