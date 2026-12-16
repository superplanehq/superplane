package workspaces

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type workspaceInitStep int

const (
	chooseRepository workspaceInitStep = iota
	chooseTemplate
	reviewWorkspace
)

type workspaceInitChoice struct {
	value, title, details string
}

const (
	// workspaceInitPageSize is the repository page size requested from the server.
	workspaceInitPageSize = 50
	// workspaceInitLoadMoreMargin starts the next page when the highlight is this close to the end.
	workspaceInitLoadMoreMargin = 5
	// workspaceInitMaxLookups bounds the exact repository lookups for the first page.
	workspaceInitMaxLookups = 5
	// workspaceInitLookupLimit is the server maximum page size, used so an exact name is not crowded out.
	workspaceInitLookupLimit = 100
	workspaceInitSearchDelay = 250 * time.Millisecond
)

type workspaceInitPicker struct {
	choices   []workspaceInitChoice
	highlight string
	query     string
	// remote pickers are filtered by the server, so their choices are never filtered locally.
	remote bool
}

func (p *workspaceInitPicker) visible() []workspaceInitChoice {
	if p.remote {
		return p.choices
	}
	query := strings.ToLower(strings.TrimSpace(p.query))
	var results []workspaceInitChoice
	for _, choice := range p.choices {
		if strings.Contains(strings.ToLower(choice.title+" "+choice.details+" "+choice.value), query) {
			results = append(results, choice)
		}
	}
	return results
}

func (p *workspaceInitPicker) current(choices []workspaceInitChoice) int {
	return max(0, slices.IndexFunc(choices, func(choice workspaceInitChoice) bool {
		return choice.value == p.highlight
	}))
}

type workspaceInitWizard struct {
	ctx     core.CommandContext
	request openapi_client.FactoriesWorkspaceSetupRequest
	remotes []string

	step      workspaceInitStep
	pickers   [2]workspaceInitPicker
	searching bool
	width     int
	height    int
	scroll    int

	// refreshing is true while the first page of a repository list is loading.
	refreshing bool
	// loaded is true after the first repository page arrives.
	loaded bool
	// generation identifies the current repository list. Responses from older lists are ignored.
	generation int
	// appliedSearch is the search that produced the current repository list.
	appliedSearch string
	searchTicket  int
	nextCursor    string
	loadingMore   bool
	busy          bool
	message       string

	preview     workspaceSetupPreview
	session     *SetupSession
	openBrowser bool
	confirmed   bool
	err         error
}

type initRepositoriesMsg struct {
	generation   int
	appendPage   bool
	repositories *openapi_client.FactoriesListWorkspaceSetupRepositoriesResponse
	pinned       []string
	err          error
}

type initSearchMsg struct {
	ticket int
}

type initTemplatesMsg struct {
	templates []openapi_client.FactoriesWorkspaceTemplate
	err       error
}

type initPreviewMsg struct {
	preview workspaceSetupPreview
	err     error
}

func runWorkspaceInitWizard(ctx core.CommandContext, request *openapi_client.FactoriesWorkspaceSetupRequest, session *SetupSession) (workspaceSetupPreview, error) {
	wizardCtx, cancel := context.WithCancel(ctx.Context)
	defer cancel()
	ctx.Context = wizardCtx

	model := &workspaceInitWizard{
		ctx: ctx, request: *request, session: session, remotes: localGitHubRepositories(wizardCtx),
		refreshing: true, generation: 1,
	}
	model.pickers[chooseRepository].remote = true
	for {
		program := tea.NewProgram(model, tea.WithContext(wizardCtx),
			tea.WithInput(ctx.Cmd.InOrStdin()), tea.WithOutput(ctx.Cmd.ErrOrStderr()))
		if _, err := program.Run(); err != nil {
			return workspaceSetupPreview{}, err
		}
		if !model.openBrowser {
			break
		}
		verified, err := session.Open(model.request.GetRepository())
		if err != nil {
			return workspaceSetupPreview{}, err
		}
		model.request.SetRepository(verified)
		model.openBrowser, session.billingRequired = false, false
		model.searching = false
	}
	if model.err != nil || !model.confirmed {
		return workspaceSetupPreview{}, model.err
	}
	return model.preview, nil
}

func (m *workspaceInitWizard) Init() tea.Cmd {
	if m.session != nil && m.request.GetRepository() != "" {
		m.loaded, m.refreshing = true, false
		return m.showTemplates()
	}
	return m.fetchRepositories(m.generation, "", "")
}

// fetchRepositories loads one page. The first page of an unfiltered list also looks up the
// current repository and the --repo value by exact name, so they stay first and preselected
// even when they are on a later page.
func (m *workspaceInitWizard) fetchRepositories(generation int, search, cursor string) tea.Cmd {
	api, ctx := m.ctx.API.FactoriesAPI, m.ctx.Context
	var lookups []string
	if search == "" && cursor == "" {
		lookups = m.lookupNames()
	}
	return func() tea.Msg {
		request := api.FactoriesListWorkspaceSetupRepositories(ctx).Limit(workspaceInitPageSize)
		if search != "" {
			request = request.Search(search)
		}
		if cursor != "" {
			request = request.Cursor(cursor)
		}
		repositories, response, err := request.Execute()
		message := initRepositoriesMsg{generation: generation, appendPage: cursor != "", repositories: repositories, err: workspaceSetupError(response, err)}
		if message.err != nil {
			return message
		}
		for _, name := range lookups {
			found, _, err := api.FactoriesListWorkspaceSetupRepositories(ctx).Search(name).Limit(workspaceInitLookupLimit).Execute()
			if err != nil {
				continue
			}
			if index := slices.IndexFunc(found.GetRepositories(), func(candidate string) bool { return strings.EqualFold(candidate, name) }); index >= 0 {
				message.pinned = append(message.pinned, found.GetRepositories()[index])
			}
		}
		return message
	}
}

func (m *workspaceInitWizard) lookupNames() []string {
	var names []string
	for _, name := range append(slices.Clone(m.remotes), m.request.GetRepository()) {
		name = strings.TrimSpace(name)
		if name != "" && !slices.ContainsFunc(names, func(existing string) bool { return strings.EqualFold(existing, name) }) {
			names = append(names, name)
		}
	}
	return names[:min(len(names), workspaceInitMaxLookups)]
}

// reloadRepositories starts a new list from the first page and invalidates earlier responses.
func (m *workspaceInitWizard) reloadRepositories(search string) tea.Cmd {
	m.generation++
	m.refreshing, m.loadingMore, m.nextCursor, m.appliedSearch = true, false, "", search
	return m.fetchRepositories(m.generation, search, "")
}

// syncSearch reloads the list when the typed search differs from the list on screen.
func (m *workspaceInitWizard) syncSearch() tea.Cmd {
	if m.step != chooseRepository {
		return nil
	}
	search := strings.TrimSpace(m.pickers[chooseRepository].query)
	if search == m.appliedSearch {
		return nil
	}
	return m.reloadRepositories(search)
}

func (m *workspaceInitWizard) debounceSearch() tea.Cmd {
	if m.step != chooseRepository {
		return nil
	}
	m.searchTicket++
	ticket := m.searchTicket
	return tea.Tick(workspaceInitSearchDelay, func(time.Time) tea.Msg { return initSearchMsg{ticket: ticket} })
}

func (m *workspaceInitWizard) loadMoreRepositories() tea.Cmd {
	if m.step != chooseRepository || m.nextCursor == "" || m.loadingMore || m.refreshing {
		return nil
	}
	m.loadingMore = true
	return m.fetchRepositories(m.generation, m.appliedSearch, m.nextCursor)
}

func (m *workspaceInitWizard) prepareWorkspace() tea.Cmd {
	request := m.request
	return func() tea.Msg {
		preview, err := previewWorkspaceSetup(m.ctx.Context, m.ctx.API, &request)
		return initPreviewMsg{preview: preview, err: err}
	}
}

func (m *workspaceInitWizard) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = message.Width, message.Height
	case tea.KeyPressMsg:
		return m, m.handleKey(message)
	case tea.PasteMsg:
		if m.searching {
			m.pickers[m.step].query += terminalText(message.String())
			return m, m.debounceSearch()
		}
	case initSearchMsg:
		if message.ticket == m.searchTicket {
			return m, m.syncSearch()
		}
	case initRepositoriesMsg:
		return m, m.updateRepositories(message)
	case initTemplatesMsg:
		return m, m.updateTemplates(message)
	case initPreviewMsg:
		return m, m.updatePreview(message)
	}
	return m, nil
}

func (m *workspaceInitWizard) updateRepositories(message initRepositoriesMsg) tea.Cmd {
	if message.generation != m.generation {
		return nil
	}
	if message.err != nil {
		return m.fail(message.err)
	}
	picker := &m.pickers[chooseRepository]
	m.nextCursor = message.repositories.GetNextCursor()
	var choices []workspaceInitChoice
	if message.appendPage {
		m.loadingMore = false
		choices = picker.choices
	} else {
		m.refreshing, m.loaded = false, true
		for _, repository := range message.pinned {
			choices = m.appendRepositoryChoice(choices, repository)
		}
	}
	for _, repository := range message.repositories.GetRepositories() {
		choices = m.appendRepositoryChoice(choices, repository)
	}
	if len(choices) == 0 && m.appliedSearch == "" {
		if m.session != nil {
			m.openBrowser = true
			return tea.Quit
		}
		return m.fail(fmt.Errorf("no GitHub repositories are available. Grant repository access in SuperPlane and try again"))
	}
	if picker.highlight == "" {
		picker.highlight = m.request.GetRepository()
	}
	setWorkspaceInitChoices(picker, choices)
	return nil
}

func (m *workspaceInitWizard) appendRepositoryChoice(choices []workspaceInitChoice, repository string) []workspaceInitChoice {
	if slices.ContainsFunc(choices, func(choice workspaceInitChoice) bool { return strings.EqualFold(choice.value, repository) }) {
		return choices
	}
	choice := workspaceInitChoice{value: repository, title: repository}
	if slices.ContainsFunc(m.remotes, func(remote string) bool { return strings.EqualFold(remote, repository) }) {
		choice.details = "Current repository"
	}
	return append(choices, choice)
}

func setWorkspaceInitChoices(picker *workspaceInitPicker, choices []workspaceInitChoice) {
	picker.choices = choices
	if index := slices.IndexFunc(choices, func(choice workspaceInitChoice) bool {
		return strings.EqualFold(choice.value, picker.highlight)
	}); index >= 0 {
		picker.highlight = choices[index].value
	} else if len(choices) != 0 {
		picker.highlight = choices[0].value
	}
}

func (m *workspaceInitWizard) showTemplates() tea.Cmd {
	m.step, m.message = chooseTemplate, ""
	if m.pickers[chooseTemplate].choices != nil {
		return nil
	}
	m.busy = true
	return func() tea.Msg {
		result, response, err := m.ctx.API.FactoriesAPI.FactoriesListWorkspaceTemplates(m.ctx.Context).Execute()
		if err != nil {
			return initTemplatesMsg{err: workspaceSetupError(response, err)}
		}
		return initTemplatesMsg{templates: result.GetTemplates()}
	}
}

func (m *workspaceInitWizard) updateTemplates(message initTemplatesMsg) tea.Cmd {
	m.busy = false
	if message.err != nil {
		return m.fail(message.err)
	}
	choices := make([]workspaceInitChoice, 0, len(message.templates))
	for _, template := range message.templates {
		name, handle := template.GetName(), template.GetHandle()
		if name == "" {
			name = handle
		}
		details := strings.TrimSpace(handle + "  " + template.GetDescription())
		if name == handle {
			details = template.GetDescription()
		}
		choices = append(choices, workspaceInitChoice{value: handle, title: name, details: details})
	}
	picker := &m.pickers[chooseTemplate]
	picker.highlight = m.request.GetTemplate()
	setWorkspaceInitChoices(picker, choices)
	if len(choices) == 0 {
		m.message = "No workspace templates are available."
	}
	return nil
}

func (m *workspaceInitWizard) updatePreview(message initPreviewMsg) tea.Cmd {
	m.busy = false
	if message.err != nil {
		return m.fail(message.err)
	}
	m.preview = message.preview
	if err := checkWorkspaceSetupDestinations(message.preview.files); err != nil {
		m.message = err.Error()
		return nil
	}
	m.step, m.scroll, m.message = reviewWorkspace, 0, ""
	return nil
}

func (m *workspaceInitWizard) fail(err error) tea.Cmd {
	m.err = err
	return tea.Quit
}

func (m *workspaceInitWizard) handleKey(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "ctrl+c":
		return tea.Quit
	case "esc":
		if m.searching {
			m.searching = false
			m.pickers[m.step].query = ""
			return m.syncSearch()
		}
		if m.step == chooseRepository || (m.step == chooseTemplate && m.pickers[chooseRepository].choices == nil) {
			return tea.Quit
		}
	}
	if m.busy || (!m.loaded && m.step == chooseRepository) {
		return nil
	}
	switch key.String() {
	case "esc", "left", "shift+tab":
		if m.step == chooseTemplate && m.pickers[chooseRepository].choices == nil {
			return nil
		}
		if m.step > chooseRepository {
			m.step--
			m.searching, m.message = false, ""
		}
	case "right", "tab", "enter":
		if m.step == reviewWorkspace {
			if key.String() == "enter" {
				m.confirmed = true
				return tea.Quit
			}
			if key.String() == "tab" && m.pickers[chooseRepository].choices != nil {
				m.step = chooseRepository
			}
			return nil
		}
		return m.selectChoice()
	case "up":
		return m.moveSelection(-1)
	case "down":
		return m.moveSelection(1)
	default:
		if m.step != reviewWorkspace {
			return m.handlePickerKey(key)
		}
	}
	return nil
}

func (m *workspaceInitWizard) handlePickerKey(key tea.KeyPressMsg) tea.Cmd {
	picker := &m.pickers[m.step]
	if m.searching {
		switch key.String() {
		case "backspace":
			runes := []rune(picker.query)
			if len(runes) > 0 {
				picker.query = string(runes[:len(runes)-1])
			}
		default:
			picker.query += terminalText(key.Key().Text)
		}
		return m.debounceSearch()
	}
	switch key.String() {
	case "/":
		m.searching = true
	case "g":
		if m.step == chooseRepository && m.session != nil {
			m.request.SetRepository("")
			m.openBrowser = true
			return tea.Quit
		}
	case "r":
		if m.step == chooseRepository && !m.refreshing {
			return m.reloadRepositories(m.appliedSearch)
		}
	}
	return nil
}

func (m *workspaceInitWizard) moveSelection(change int) tea.Cmd {
	if m.step == reviewWorkspace {
		m.scroll = max(0, min(len(m.preview.files)-m.listHeight(), m.scroll+change))
		return nil
	}
	picker := &m.pickers[m.step]
	visible := picker.visible()
	if len(visible) == 0 {
		return nil
	}
	index := max(0, min(len(visible)-1, picker.current(visible)+change))
	picker.highlight = visible[index].value
	if index >= len(visible)-workspaceInitLoadMoreMargin {
		return m.loadMoreRepositories()
	}
	return nil
}

func (m *workspaceInitWizard) selectChoice() tea.Cmd {
	picker := &m.pickers[m.step]
	choices := picker.visible()
	if len(choices) == 0 {
		return nil
	}
	if m.step == chooseRepository && m.refreshing {
		return nil
	}
	if m.step == chooseRepository && strings.TrimSpace(picker.query) != m.appliedSearch {
		// The list on screen is for an older search, so load the matches before selecting.
		return m.syncSearch()
	}
	choice := choices[picker.current(choices)]
	picker.highlight, m.searching = choice.value, false
	if m.step == chooseTemplate {
		m.request.SetTemplate(choice.value)
		m.busy = true
		return m.prepareWorkspace()
	}
	m.request.SetRepository(choice.value)
	if m.session != nil && m.session.billingRequired {
		m.openBrowser = true
		return tea.Quit
	}
	return m.showTemplates()
}

func localGitHubRepositories(ctx context.Context) []string {
	output, err := exec.CommandContext(ctx, "git", "config", "--local", "--get-regexp", `^remote\..*\.url$`).Output()
	if err != nil {
		return nil
	}
	var repositories []string
	for _, line := range strings.Split(string(output), "\n") {
		_, remote, _ := strings.Cut(line, " ")
		if repository := githubRepository(remote); repository != "" {
			repositories = append(repositories, repository)
		}
	}
	return repositories
}

func terminalText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Cf) {
			return ' '
		}
		return r
	}, text)
}

func (m *workspaceInitWizard) View() tea.View {
	var out strings.Builder
	for step, label := range []string{"Repository", "Template", "Review"} {
		if workspaceInitStep(step) == m.step {
			fmt.Fprintf(&out, "\x1b[1m◉ %s\x1b[0m    ", label)
			continue
		}
		fmt.Fprintf(&out, "○ %s    ", label)
	}
	out.WriteString("\n\n")
	switch {
	case m.step == reviewWorkspace:
		m.renderReview(&out)
	default:
		m.renderPicker(&out)
	}
	view := tea.NewView(out.String())
	view.AltScreen = true
	return view
}

func (m *workspaceInitWizard) listHeight() int {
	if m.height == 0 {
		return 8
	}
	return max(1, m.height-15)
}

func (m *workspaceInitWizard) renderPicker(out *strings.Builder) {
	noun := "repositories"
	if m.step == chooseRepository {
		out.WriteString("Which repository do you want to work on?\n")
	} else {
		noun = "templates"
		out.WriteString("Which workspace template do you want to use?\n")
	}
	picker := &m.pickers[m.step]
	search := strings.TrimSpace(picker.query)
	if m.searching {
		search += "▏"
	}
	if search == "" {
		fmt.Fprintf(out, "\n  Search %s…\n\n", noun)
	} else {
		fmt.Fprintf(out, "\n  Search %s · %s\n\n", noun, search)
	}
	choices := picker.visible()
	if len(choices) == 0 && picker.query != "" && !m.refreshing {
		fmt.Fprintf(out, "  No matching %s.\n", noun)
	}
	selected := picker.current(choices)
	listHeight := m.listHeight()
	start := max(0, selected-listHeight+1)
	end := min(len(choices), start+listHeight)
	for index, choice := range choices[start:end] {
		line := terminalText(choice.title)
		if choice.details != "" {
			line += "  " + terminalText(choice.details)
		}
		if m.width > 6 {
			runes := []rune(line)
			if len(runes) > m.width-4 {
				line = string(runes[:m.width-5]) + "…"
			}
		}
		switch {
		case start+index == selected:
			fmt.Fprintf(out, "  \x1b[1;36m▸ %s\x1b[0m\n", line)
		default:
			fmt.Fprintf(out, "    %s\n", line)
		}
	}
	if m.message != "" {
		fmt.Fprintf(out, "\n%s\n", terminalText(m.message))
	}
	if m.busy || (m.refreshing || m.loadingMore) && m.step == chooseRepository {
		out.WriteString("\nLoading…\n")
	}
	hints := "↑↓ Select    Enter Continue    / Search    ←→ Tab Navigate    Esc Back    Ctrl+C Cancel"
	if m.step == chooseRepository {
		hints = "↑↓ Select    Enter Continue    / Search    R Refresh    Esc Cancel"
		if len(choices) == 0 && picker.query == "" {
			hints = "R Refresh    Esc Cancel"
		} else if len(choices) == 0 {
			hints = "/ Search    R Refresh    Esc Cancel"
		}
	}
	if m.step == chooseRepository && m.session != nil {
		hints += "\nG Grant repository access"
	}
	if m.searching {
		hints = "Type to search    ↑↓ Select    Enter Continue    Esc Clear search"
	}
	fmt.Fprintf(out, "\n%s\n", hints)
}

func (m *workspaceInitWizard) renderReview(out *strings.Builder) {
	result := m.preview.result
	out.WriteString("Create workspace\n\n")
	fmt.Fprintf(out, "  Organization    %s\n  Repository      %s\n  Template        %s\n  Workspace       %s\n  Destination     ./.superplane/\n",
		terminalText(result.GetOrganizationName()), terminalText(result.GetRepository()), terminalText(result.GetTemplate()), terminalText(result.GetWorkspaceName()))
	out.WriteString("\n  Files\n")
	files := []string{configurationManifestPath}
	for _, file := range m.preview.files {
		if file.GetPath() != configurationManifestPath {
			files = append(files, file.GetPath())
		}
	}
	end := min(len(files), m.scroll+m.listHeight())
	for _, file := range files[m.scroll:end] {
		fmt.Fprintf(out, "    %s\n", terminalText(file))
	}
	if end < len(files) || m.scroll > 0 {
		fmt.Fprintf(out, "    %d–%d of %d files · ↑↓ Scroll\n", m.scroll+1, end, len(files))
	}
	out.WriteString("\n  You can edit these files before you apply them.\n\n← Back    Enter Create workspace    Esc Back    Ctrl+C Cancel\n")
}
