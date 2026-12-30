package workspaces

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	clitest "github.com/superplanehq/superplane/test/support/cli"
)

type repositoryRequest struct{ search, cursor, limit string }

func TestInitExplainsBillingWhenRepositoryAccessIsReady(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"billingRequired":true,"repositoryAccessRequired":false}`))
	}))
	defer server.Close()
	ctx, _ := clitest.NewCommandContext(t, server, "text")
	request := openapi_client.NewFactoriesWorkspaceSetupRequest()
	request.SetRepository("acme/project")
	wizard := &workspaceInitWizard{ctx: ctx, request: *request, session: &SetupSession{OrganizationID: "org"}}
	showBrowserSetup(t, wizard, wizard.Init)
	require.Contains(t, wizard.View().Content, "billing")
	require.NotContains(t, wizard.View().Content, "GitHub")
}

func TestInitWizardModelSourceSelection(t *testing.T) {
	for _, test := range []struct {
		name, sources, selected, label, host, first string
		browser, picker                             bool
	}{
		{name: "hidden step", sources: singleSetupSource, selected: "only"},
		{
			name: "single ready source", selected: "first", label: "Personal subscription", host: "bitbucket.org",
			sources: `{"ready":[{"id":"first","displayName":"Personal subscription"}],"showConnectAgent":true}`,
		},
		{
			name: "choose Grok Build over the hosted default", selected: "cursor-subscription", label: "Grok Build subscription", first: "SuperPlane-hosted models", picker: true,
			sources: `{
				"ready":[{"id":"cursor-subscription","displayName":"Grok Build subscription"},{"id":"hosted","displayName":"SuperPlane-hosted models"}],
				"connectable":[{"id":"third","displayName":"Disconnected provider"}],
				"defaultSource":"hosted","showConnectAgent":true
			}`,
		},
		{
			name: "resume after connecting", selected: "new", label: "New connection", browser: true,
			sources: `{"ready":[{"id":"new","displayName":"New connection"}],"showConnectAgent":true}`,
		},
		{
			name: "choice required without a connect step", selected: "second", label: "Another provider", first: "First provider", picker: true,
			sources: `{"ready":[{"id":"first","displayName":"First provider"},{"id":"second","displayName":"Another provider"}]}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			var connected atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/workspace-setups/check":
					assert.Equal(t, "acme/widget", r.URL.Query().Get("repository"))
					if test.browser && !connected.Load() {
						writeSetupSources(w, `{"browserSetupRequired":true,"connectable":[{"id":"new"}],"showConnectAgent":true}`)
						return
					}
					writeSetupSources(w, test.sources)
				case "/api/v1/workspace-templates":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"templates":[{"name":"Audit","handle":"@acme/audit"}]}`))
				case "/api/v1/workspace-setups:preview", "/api/v1/workspace-setups":
					var body map[string]string
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					assert.Equal(t, test.selected, body["modelSource"])
					var identity map[string]string
					if test.host == "bitbucket.org" {
						identity = map[string]string{"bitbucketRepositoryId": "9813fa53-d314-4ef8-a3d0-822e84e113da"}
					}
					writeInitFixture(t, w, r.URL.Path == "/api/v1/workspace-setups", test.selected, identity)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			ctx, _ := clitest.NewCommandContext(t, server, "text")
			updates := make(chan tea.Msg, 2)
			session := &SetupSession{OrganizationID: "org"}
			session.Select = func(*core.CommandContext, string) error { return nil }
			session.Open = func(_ context.Context, selection cliauth.Onboarding, show func(string)) (cliauth.Onboarding, error) {
				show("https://example.com/setup")
				connected.Store(true)
				return selection, nil
			}
			wizard := &workspaceInitWizard{ctx: ctx, session: session, send: func(msg tea.Msg) { updates <- msg }}
			wizard.request.SetRepository("acme/widget")
			wizard.request.SetRepositoryHost(test.host)
			require.Nil(t, wizard.Init())
			wizard.setup.Wait()
			close(updates)
			run := func(message tea.Msg) {
				t.Helper()
				_, next := wizard.Update(message)
				if next != nil {
					wizard.Update(next())
				}
				require.NoError(t, wizard.err)
			}
			if test.browser {
				run(<-updates)
				require.Contains(t, wizard.View().Content, "Connect an agent")
			}
			run(<-updates)
			enter := tea.KeyPressMsg{Code: tea.KeyEnter}
			back := tea.KeyPressMsg{Code: tea.KeyEsc}
			if test.picker {
				require.Contains(t, wizard.View().Content, test.first)
				require.Contains(t, wizard.View().Content, test.label)
				require.NotContains(t, wizard.View().Content, "Disconnected provider")
				arrow := tea.KeyPressMsg{Code: tea.KeyDown}
				if test.selected == "cursor-subscription" {
					picker := &wizard.pickers[chooseModelSource]
					require.Equal(t, "hosted", picker.highlight)
					arrow = tea.KeyPressMsg{Code: tea.KeyUp}
				}
				run(arrow)
				run(enter)
				run(back)
				require.Contains(t, wizard.View().Content, test.label)
				run(enter)
			}
			require.Contains(t, wizard.View().Content, "Audit")
			run(enter)
			review := wizard.View().Content
			require.Contains(t, review, "Enter Create workspace")
			if test.host != "" {
				require.Contains(t, review, test.host+"/acme/widget")
			}
			if test.label == "" {
				require.NotContains(t, review, "Model source")
				require.NotContains(t, review, "Only source")
				return
			}
			require.Contains(t, review, test.label)
			if test.selected == "cursor-subscription" {
				run(enter)
				require.True(t, wizard.confirmed)
				require.NoError(t, finishWorkspaceSetup(ctx, &wizard.request, wizard.preview))
			}
		})
	}
}

func showBrowserSetup(t *testing.T, wizard *workspaceInitWizard, start func() tea.Cmd) {
	t.Helper()
	updates := make(chan tea.Msg, 2)
	wizard.send = func(msg tea.Msg) { updates <- msg }
	wizard.session.Open = func(ctx context.Context, _ cliauth.Onboarding, show func(string)) (cliauth.Onboarding, error) {
		show("https://example.com/setup")
		return cliauth.Onboarding{}, context.Canceled
	}
	require.Nil(t, start())
	wizard.setup.Wait()
	require.NotEmpty(t, updates)
	wizard.Update(<-updates)
	require.Contains(t, wizard.View().Content, "https://example.com/setup")
}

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
		ctx: ctx, request: *request, remotes: []string{"acme/current"}, step: chooseRepository, refreshing: true, generation: 1,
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
}

func TestInitWizardContinuesAfterAnEmptyRepositoryPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("cursor") {
		case "":
			_, _ = w.Write([]byte(`{"repositories":[],"nextCursor":"next-page"}`))
		case "next-page":
			_, _ = w.Write([]byte(`{"repositories":["acme/api"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	ctx, _ := clitest.NewCommandContext(t, server, "text")
	wizard := &workspaceInitWizard{ctx: ctx, step: chooseRepository}
	wizard.request.SetRepositoryHost("acme.ghe.com")

	first := wizard.reloadRepositories("")
	_, next := wizard.Update(first())
	require.NotNil(t, next)
	_, done := wizard.Update(next())
	require.Nil(t, done)
	require.NoError(t, wizard.err)
	require.Contains(t, wizard.View().Content, "acme/api")
}

func TestInitWizardResetsRepositorySearchAfterGrant(t *testing.T) {
	t.Chdir(t.TempDir())
	server, _ := repositoryServer(t, []string{"acme/a", "acme/b", "acme/c", "acme/widget"})
	ctx, _ := clitest.NewCommandContext(t, server, "text")
	updates := make(chan tea.Msg, 2)
	session := &SetupSession{OrganizationID: "org"}
	session.Select = func(*core.CommandContext, string) error { return nil }
	session.Open = func(_ context.Context, selection cliauth.Onboarding, show func(string)) (cliauth.Onboarding, error) {
		assert.Empty(t, selection.Repository)
		assert.Equal(t, "bitbucket.org", selection.RepositoryHost)
		show("https://example.com/setup")
		return selection, nil
	}
	// Back from template selection, the repository picker still shows the earlier search.
	wizard := &workspaceInitWizard{ctx: ctx, session: session, step: chooseRepository, send: func(msg tea.Msg) { updates <- msg }}
	wizard.request.SetRepository("acme/widget")
	wizard.request.SetRepositoryHost("bitbucket.org")
	wizard.pickers[chooseRepository] = workspaceInitPicker{remote: true, query: "widget"}
	search := wizard.syncSearch()
	require.NotNil(t, search)
	wizard.Update(search())
	require.Contains(t, wizard.View().Content, "acme/widget")

	wizard.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	wizard.setup.Wait()
	close(updates)
	wizard.Update(<-updates)
	require.Contains(t, wizard.View().Content, "https://example.com/setup?grant=1")
	_, load := wizard.Update(<-updates)
	require.NotNil(t, load)
	require.NotContains(t, wizard.View().Content, "widget")
	wizard.Update(load())
	require.Contains(t, wizard.View().Content, "acme/a")
	_, nextPage := wizard.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	require.NotNil(t, nextPage)
	wizard.Update(nextPage())
	require.Contains(t, wizard.View().Content, "acme/c")
}

func TestInitWizardShowsEmptyTemplateCatalogAfterGoingBack(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/workspace-setups/check":
			writeSetupSources(w, singleSetupSource)
		case "/api/v1/workspace-setups/repositories":
			_, _ = w.Write([]byte(`{"repositories":["acme/project"]}`))
		case "/api/v1/workspace-templates":
			_, _ = w.Write([]byte(`{"templates":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx, _ := clitest.NewCommandContext(t, server, "text")
	updates := make(chan tea.Msg, 1)
	wizard := &workspaceInitWizard{ctx: ctx, step: chooseRepository, send: func(msg tea.Msg) { updates <- msg }}
	wizard.pickers[chooseRepository].remote = true
	run := func(cmd tea.Cmd) {
		t.Helper()
		if cmd != nil {
			wizard.Update(cmd())
		}
	}
	run(wizard.Init())

	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	selectRepository := func() {
		t.Helper()
		wizard.Update(enter)
		wizard.setup.Wait()
		require.NotEmpty(t, updates)
		_, cmd := wizard.Update(<-updates)
		run(cmd)
	}
	selectRepository()
	require.Contains(t, wizard.View().Content, "No workspace templates are available.")

	wizard.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	selectRepository()
	require.Contains(t, wizard.View().Content, "No workspace templates are available.")
	require.NotContains(t, wizard.View().Content, "Enter Continue")
}

func TestInitWizardShowsTemplateDescriptionsOnlyWhenTheyAddInformation(t *testing.T) {
	wizard := &workspaceInitWizard{step: chooseTemplate, width: 80}
	wizard.Update(initTemplatesMsg{templates: []openapi_client.FactoriesWorkspaceTemplate{
		{Name: new("Code review factory"), Handle: new("@superplanehq/code-review"), Description: new("Code review factory")},
		{Name: new("Issue intake"), Handle: new("@superplanehq/issue-intake"), Description: new("Turn new issues into work orders.")},
	}})

	view := wizard.View().Content
	require.Equal(t, 1, strings.Count(view, "Code review factory"))
	require.Contains(t, view, "@superplanehq/code-review")
	require.Contains(t, view, "@superplanehq/issue-intake")
	require.NotContains(t, view, "Turn new issues into work orders.")

	wizard.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	require.Contains(t, wizard.View().Content, "Turn new issues into work orders.")
}
