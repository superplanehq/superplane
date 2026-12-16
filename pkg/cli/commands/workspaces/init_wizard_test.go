package workspaces

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	clitest "github.com/superplanehq/superplane/test/support/cli"
)

type repositoryRequest struct{ search, cursor, limit string }

func repositoryServer(t *testing.T, names []string) (*httptest.Server, func() []repositoryRequest) {
	t.Helper()
	var mu sync.Mutex
	var requests []repositoryRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		mu.Lock()
		requests = append(requests, repositoryRequest{query.Get("search"), query.Get("cursor"), query.Get("limit")})
		mu.Unlock()
		var matches []string
		for _, name := range names {
			if strings.Contains(strings.ToLower(name), strings.ToLower(query.Get("search"))) && strings.ToLower(name) > query.Get("cursor") {
				matches = append(matches, name)
			}
		}
		next := ""
		if len(matches) > 2 && query.Get("limit") == "50" {
			matches, next = matches[:2], strings.ToLower(matches[1])
		}
		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode(map[string]any{"repositories": matches, "nextCursor": next}))
	}))
	t.Cleanup(server.Close)
	return server, func() []repositoryRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]repositoryRequest(nil), requests...)
	}
}

func TestInitWizardLoadsRepositoryPagesAndSearchesOnTheServer(t *testing.T) {
	server, requests := repositoryServer(t, []string{"acme/a", "acme/b", "acme/current", "acme/d", "acme/e"})
	ctx, _ := clitest.NewCommandContext(t, server, "text")
	request := openapi_client.NewFactoriesWorkspaceSetupRequest()
	request.SetRepository("acme/e")
	wizard := &workspaceInitWizard{
		ctx: ctx, request: *request, remotes: []string{"acme/current"}, refreshing: true, generation: 1,
	}
	wizard.pickers[chooseRepository].remote = true
	run := func(cmd tea.Cmd) {
		t.Helper()
		require.NotNil(t, cmd)
		_, next := wizard.Update(cmd())
		require.Nil(t, next)
	}
	titles := func() []string {
		var out []string
		for _, choice := range wizard.pickers[chooseRepository].visible() {
			out = append(out, choice.value)
		}
		return out
	}

	run(wizard.Init())
	// The current remote and --repo value are looked up by name and listed first, once.
	require.Equal(t, []string{"acme/current", "acme/e", "acme/a", "acme/b"}, titles())
	require.Equal(t, "acme/e", wizard.pickers[chooseRepository].highlight)
	require.Equal(t, "acme/b", wizard.nextCursor)
	first := requests()
	require.Equal(t, repositoryRequest{"", "", "50"}, first[0])
	require.Len(t, first, 3)

	// Moving near the end loads the next page and removes duplicates.
	cmd := wizard.moveSelection(1)
	require.NotNil(t, cmd)
	require.Nil(t, wizard.moveSelection(1), "a page is already loading")
	run(cmd)
	require.Equal(t, []string{"acme/current", "acme/e", "acme/a", "acme/b", "acme/d"}, titles())
	require.Equal(t, "acme/current", wizard.pickers[chooseRepository].visible()[0].value)
	require.Equal(t, "Current repository", wizard.pickers[chooseRepository].visible()[0].details)

	// A search for a later match goes to the server and resets the cursor.
	wizard.session = &SetupSession{}
	wizard.searching = true
	wizard.pickers[chooseRepository].query = " D"
	staleSearch := wizard.syncSearch()
	require.NotNil(t, staleSearch)
	stale := staleSearch()
	wizard.pickers[chooseRepository].query = "zzz"
	run(wizard.syncSearch())
	require.Empty(t, titles())
	require.Empty(t, wizard.nextCursor)
	require.False(t, wizard.refreshing)

	// A response for an older search cannot replace the current list.
	_, next := wizard.Update(stale)
	require.Nil(t, next)
	require.Empty(t, titles())

	// Clearing a search with no matches reloads the first page.
	wizard.searching = false
	wizard.pickers[chooseRepository].query = ""
	run(wizard.syncSearch())
	require.Equal(t, "acme/current", titles()[0])
	require.Contains(t, requests(), repositoryRequest{"zzz", "", "50"})
	require.Contains(t, requests(), repositoryRequest{"D", "", "50"})
	require.Contains(t, wizard.View().Content, "Grant repository access")
	require.NotNil(t, wizard.handleKey(tea.KeyPressMsg{Code: 'g', Text: "g"}))
	require.True(t, wizard.openBrowser)
	require.Empty(t, wizard.request.GetRepository())
}
