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
)

const membershipPermissions = "Grant and accept GitHub App Members: Read access, or check the token's organization access."

// PullRequestMembershipCheck returns an actionable skip reason, or an empty string for an active member.
type PullRequestMembershipCheck func(repository, ownerType, author string) string

func NewPullRequestMembershipCheck(ctx context.Context, integration core.IntegrationContext, httpContext core.HTTPContext) PullRequestMembershipCheck {
	return func(repository, ownerType, author string) string {
		if integration == nil || httpContext == nil {
			return "GitHub credentials are unavailable. Check the GitHub connection."
		}
		client, err := common.NewClient(integration, httpContext)
		if err != nil {
			return "GitHub credentials are unavailable. Check the GitHub connection."
		}
		lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return checkPullRequestMembership(lookup, client, repository, ownerType, author)
	}
}

var githubAccountLogin = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func checkPullRequestMembership(ctx context.Context, client *common.Client, repository, ownerType, author string) string {
	organization, name, _ := strings.Cut(repository, "/")
	if !githubAccountLogin.MatchString(organization) || name == "" || strings.ContainsAny(name, "/%?#\\") {
		return "The base repository is invalid. Check the workspace repositories."
	}
	if ownerType == "" {
		repo, response, err := client.GetRepository(ctx, repository)
		if err != nil {
			return "Could not confirm the base repository owner. " + membershipLookupFailure(response, err)
		}
		owner := repo.GetOwner()
		if !strings.EqualFold(owner.GetLogin(), organization) {
			return "Could not confirm the base repository owner. Check the workspace repositories."
		}
		ownerType = owner.GetType()
	}
	switch ownerType {
	case "User":
		return "Personal GitHub repositories do not support this filter. Use a GitHub organization repository or turn off the filter."
	case "Organization":
	default:
		return "Could not confirm the base repository owner. Check the GitHub connection."
	}
	if !githubAccountLogin.MatchString(author) {
		return "The PR author has no valid GitHub login. Check the author in GitHub before redelivering the webhook."
	}
	membership, response, err := client.GetOrganizationMembership(ctx, organization, author)
	if err != nil {
		return membershipLookupFailure(response, err)
	}
	if strings.EqualFold(membership.GetUser().GetLogin(), author) && strings.EqualFold(membership.GetOrganization().GetLogin(), organization) {
		switch membership.GetState() {
		case "active":
			return ""
		case "pending":
			return "The author's GitHub organization membership is pending. Ask the author to accept the invitation."
		}
	}
	return "GitHub returned an invalid membership response. Check the GitHub connection before redelivering the webhook."
}

func membershipLookupFailure(response *github.Response, err error) string {
	var rateLimit *github.RateLimitError
	var abuseLimit *github.AbuseRateLimitError
	if errors.As(err, &rateLimit) || errors.As(err, &abuseLimit) || (response != nil && response.StatusCode == http.StatusTooManyRequests) {
		return "GitHub limited membership requests. Wait for the rate limit to reset, then redeliver the webhook."
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "The GitHub membership request timed out. Redeliver the webhook when GitHub is available."
	}
	status := common.StatusCode(err)
	if response != nil {
		status = response.StatusCode
	}
	switch status {
	case http.StatusNotFound:
		return "GitHub did not confirm active organization membership. Check the author's membership and the connection's permissions. " + membershipPermissions
	case http.StatusUnauthorized, http.StatusForbidden:
		return "GitHub denied access to organization membership. " + membershipPermissions
	}
	return "The GitHub membership request failed. Check the GitHub connection before redelivering the webhook."
}
