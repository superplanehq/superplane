package bitbucket

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestBitbucketSourceBranchesPaginateOnlyWithinTheSelectedRepository(t *testing.T) {
	for _, next := range []string{
		"https://api.bitbucket.org/2.0/repositories/acme/config/refs/branches?page=2",
		"https://elsewhere.example/2.0/repositories/acme/config/refs/branches?page=2",
		"https://api.bitbucket.org/2.0/repositories/another/private/refs/branches?page=2",
	} {
		t.Run(next, func(t *testing.T) {
			httpContext := &contexts.HTTPContext{Responses: []*http.Response{
				{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"values":[{"name":"main"}],"next":"` + next + `"}`))},
				{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"values":[{"name":"release/config"}]}`))},
			}}
			client := &Client{HTTP: httpContext, Token: "source-token"}
			branches, err := client.ListBranchNames(t.Context(), "acme/config")
			if !strings.HasPrefix(next, "https://api.bitbucket.org/2.0/repositories/acme/config/") {
				require.Error(t, err)
				require.Len(t, httpContext.Requests, 1)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []string{"main", "release/config"}, branches)
			require.Equal(t, "Bearer source-token", httpContext.Requests[1].Header.Get("Authorization"))
		})
	}
}
