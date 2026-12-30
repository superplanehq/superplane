package workspaces

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/pkg/browser"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cli/display"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

type workspaceInitStep int

const (
	chooseOrganization workspaceInitStep = iota
	chooseRepository
	chooseModelSource
	chooseTemplate
	reviewWorkspace
)

type workspaceInitChoice struct {
	value, title, details, description string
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
		if strings.Contains(strings.ToLower(choice.title+" "+choice.details+" "+choice.description), query) {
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
	ctx             core.CommandContext
	request         openapi_client.FactoriesWorkspaceSetupRequest
	remotes         []string
	requestedSource string
	sourceName      string

	step      workspaceInitStep
	pickers   [reviewWorkspace]workspaceInitPicker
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

	preview   workspaceSetupPreview
	session   *SetupSession
	send      func(tea.Msg)
	setup     sync.WaitGroup
	preparing bool
	browser   *initBrowserMsg
	confirmed bool
	err       error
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

type initSetupMsg struct {
	ctx             core.CommandContext
	session         *SetupSession
	repository      string
	host            string
	requestedSource string
	sources         *openapi_client.FactoriesWorkspaceModelSources
	err             error
}

type initBrowserMsg struct {
	link   string
	step   workspaceBrowserStep
	opened bool
}

type initBrowserErrorMsg struct{ link string }

func runWorkspaceInitWizard(ctx *core.CommandContext, request *openapi_client.FactoriesWorkspaceSetupRequest, session *SetupSession) (workspaceSetupPreview, error) {
	wizardCtx, cancel := context.WithCancel(ctx.Context)
	model := &workspaceInitWizard{
		ctx: *ctx, request: *request, session: session, remotes: localWorkspaceRepositories(wizardCtx, request.GetRepositoryHost()),
		step: chooseRepository, requestedSource: request.GetModelSource(),
	}
	model.ctx.Context = wizardCtx
	program := tea.NewProgram(model, tea.WithContext(wizardCtx),
		tea.WithInput(ctx.Cmd.InOrStdin()), tea.WithOutput(ctx.Cmd.ErrOrStderr()))
	model.send = program.Send
	_, err := program.Run()
	// Finish cancelling the server request before the CLI process exits.
	cancel()
	model.setup.Wait()
	if errors.Is(err, tea.ErrInterrupted) && model.browser != nil {
		ctx.Cmd.SilenceErrors, ctx.Cmd.SilenceUsage = true, true
		return workspaceSetupPreview{}, errors.New("workspace setup cancelled")
	}
	if err != nil {
		return workspaceSetupPreview{}, err
	}
	if model.err != nil || !model.confirmed {
		return workspaceSetupPreview{}, model.err
	}
	ctx.Config, ctx.API = model.ctx.Config, model.ctx.API
	*request = model.request
	return model.preview, nil
}

func (m *workspaceInitWizard) Init() tea.Cmd {
	if m.session == nil {
		return m.loadRepositories()
	}
	if len(m.session.Organizations) == 0 {
		m.startSetup("", false)
		return nil
	}
	m.step = chooseOrganization
	var choices []workspaceInitChoice
	for _, org := range m.session.Organizations {
		choices = append(choices, workspaceInitChoice{value: org.ID, title: org.Name, details: org.Slug})
	}
	setWorkspaceInitChoices(&m.pickers[chooseOrganization], choices)
	return nil
}

func (m *workspaceInitWizard) loadRepositories() tea.Cmd {
	// Browser setup can change the provider or the repositories the user can access.
	m.pickers[chooseRepository] = workspaceInitPicker{remote: true}
	m.loaded = false
	return m.reloadRepositories("")
}

// Setup can send a browser link before it completes. Keep the same program
// reading keys while the server waits for the user's selection.
func (m *workspaceInitWizard) startSetup(organization string, grantAccess bool) {
	m.step, m.preparing, m.searching = chooseRepository, true, false
	m.pickers[chooseModelSource] = workspaceInitPicker{}
	m.sourceName = ""
	m.generation++
	m.searchTicket++
	m.refreshing, m.loadingMore = false, false
	result := initSetupMsg{
		ctx: m.ctx, session: m.session, repository: m.request.GetRepository(), host: m.request.GetRepositoryHost(),
		requestedSource: m.requestedSource,
	}
	m.setup.Go(func() {
		result.err = result.prepare(organization, grantAccess, m.send)
		m.send(result)
	})
}

func (r *initSetupMsg) prepare(organization string, grantAccess bool, send func(tea.Msg)) error {
	session := r.session
	if organization != "" {
		if err := session.Select(&r.ctx, organization); err != nil {
			return err
		}
		session.OrganizationID = organization
	}
	step := grantRepositoryAccess
	if !grantAccess && (session == nil || session.OrganizationID != "") {
		check, err := checkWorkspaceSetup(r.ctx, r.repository, r.host, r.requestedSource)
		if err != nil {
			return err
		}
		if check.browser == skipBrowser {
			r.sources = check.sources
			return nil
		}
		step = check.browser
	}
	if session == nil {
		return step.requiredActionError()
	}
	selection := cliauth.Onboarding{OrganizationID: session.OrganizationID, Repository: r.repository, RepositoryHost: r.host}
	result, err := session.Open(r.ctx.Context, selection, func(link string) {
		// G explicitly asks for more access even when repositories are already available.
		if grantAccess && r.repository == "" {
			link += "?grant=1"
		}
		send(initBrowserMsg{link: link, step: step})
	})
	if err != nil {
		return err
	}
	if err := session.Select(&r.ctx, result.OrganizationID); err != nil {
		return err
	}
	session.OrganizationID = result.OrganizationID
	if result.RepositoryHost != "" {
		r.host = result.RepositoryHost
	}
	// A browser running an older UI can still send a selection.
	if r.repository == "" {
		return nil
	}
	r.repository = result.Repository
	check, err := checkWorkspaceSetup(r.ctx, r.repository, r.host, r.requestedSource)
	if err != nil {
		return err
	}
	if check.browser != skipBrowser {
		return errors.New("workspace setup is incomplete. Run superplane workspace init again")
	}
	r.sources = check.sources
	return nil
}

func (m *workspaceInitWizard) updateSetup(result initSetupMsg) tea.Cmd {
	m.preparing, m.browser, m.message = false, nil, ""
	if result.err != nil {
		return m.fail(result.err)
	}
	m.ctx = result.ctx
	if result.host != m.request.GetRepositoryHost() {
		m.request.SetRepositoryHost(result.host)
		m.remotes = localWorkspaceRepositories(m.ctx.Context, result.host)
	}
	if result.repository == "" {
		return m.loadRepositories()
	}
	m.loaded = true
	m.request.SetRepository(result.repository)
	return m.showModelSources(result.sources)
}

// fetchRepositories loads one page. The first page of an unfiltered list also looks up the
// current repository and the --repo value by exact name, so they stay first and preselected
// even when they are on a later page.
func (m *workspaceInitWizard) fetchRepositories(generation int, search, cursor string) tea.Cmd {
	api, ctx := m.ctx.API.FactoriesAPI, m.ctx.Context
	host := m.request.GetRepositoryHost()
	request := api.FactoriesListWorkspaceSetupRepositories(ctx)
	if host != "" {
		request = request.RepositoryHost(host)
	}
	var lookups []string
	if search == "" && cursor == "" {
		lookups = m.lookupNames()
	}
	return func() tea.Msg {
		page := request.Limit(workspaceInitPageSize)
		if search != "" {
			page = page.Search(search)
		}
		if cursor != "" {
			page = page.Cursor(cursor)
		}
		repositories, response, err := page.Execute()
		message := initRepositoriesMsg{generation: generation, appendPage: cursor != "", repositories: repositories, err: workspaceSetupError(response, err)}
		if message.err != nil {
			return message
		}
		for _, name := range lookups {
			if index := slices.IndexFunc(repositories.GetRepositories(), func(candidate string) bool { return strings.EqualFold(candidate, name) }); index >= 0 {
				message.pinned = append(message.pinned, repositories.GetRepositories()[index])
				continue
			}
			found, _, err := request.Search(name).Limit(workspaceInitLookupLimit).Execute()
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
	case initBrowserMsg:
		m.browser = &message
	case initBrowserErrorMsg:
		if m.browser != nil && m.browser.link == message.link {
			m.browser.opened = false
			m.message = "SuperPlane could not open the browser. Open the link above to continue."
		}
	case initSetupMsg:
		return m, m.updateSetup(message)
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
	if len(choices) == 0 && m.nextCursor != "" {
		setWorkspaceInitChoices(picker, choices)
		return m.loadMoreRepositories()
	}
	if len(choices) == 0 && m.appliedSearch == "" {
		if m.session != nil {
			m.startSetup("", true)
			return nil
		}
		return m.fail(fmt.Errorf("no repositories are available. Grant repository access in SuperPlane and try again"))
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

func (m *workspaceInitWizard) showModelSources(sources *openapi_client.FactoriesWorkspaceModelSources) tea.Cmd {
	ready := sources.GetReady()
	if len(ready) > 1 && m.requestedSource == "" {
		choices := make([]workspaceInitChoice, 0, len(ready))
		for _, source := range ready {
			choices = append(choices, workspaceInitChoice{value: source.GetId(), title: source.GetDisplayName()})
		}
		picker := &m.pickers[chooseModelSource]
		picker.highlight = sources.GetDefaultSource()
		setWorkspaceInitChoices(picker, choices)
		m.step = chooseModelSource
		return nil
	}
	source, err := readyModelSource(sources, m.requestedSource)
	if err != nil {
		return m.fail(err)
	}
	m.request.SetModelSource(source.GetId())
	if sources.GetShowConnectAgent() {
		m.sourceName = source.GetDisplayName()
	}
	return m.showTemplates()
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
		handle := template.GetHandle()
		name := strings.Join(strings.Fields(terminalText(template.GetName())), " ")
		if name == "" {
			name = handle
		}
		details := handle
		if strings.EqualFold(name, handle) {
			details = ""
		}
		description := strings.Join(strings.Fields(terminalText(template.GetDescription())), " ")
		if strings.EqualFold(description, name) || strings.EqualFold(description, handle) {
			description = ""
		}
		choices = append(choices, workspaceInitChoice{
			value: handle, title: name, details: details, description: description,
		})
	}
	picker := &m.pickers[chooseTemplate]
	picker.highlight = m.request.GetTemplate()
	setWorkspaceInitChoices(picker, choices)
	return nil
}

func (m *workspaceInitWizard) updatePreview(message initPreviewMsg) tea.Cmd {
	m.busy = false
	if message.err != nil {
		return m.fail(message.err)
	}
	originals, err := snapshotWorkspaceSetupDestinations(message.preview.files)
	if err != nil {
		m.message = err.Error()
		return nil
	}
	m.preview = message.preview
	m.preview.originals = originals
	m.step, m.scroll, m.message = reviewWorkspace, 0, ""
	return nil
}

func (m *workspaceInitWizard) fail(err error) tea.Cmd {
	m.err = err
	return tea.Quit
}

func (m *workspaceInitWizard) previousStep() workspaceInitStep {
	switch m.step {
	case reviewWorkspace:
		return chooseTemplate
	case chooseTemplate:
		if len(m.pickers[chooseModelSource].choices) > 0 {
			return chooseModelSource
		}
		fallthrough
	case chooseModelSource:
		if m.pickers[chooseRepository].choices != nil {
			return chooseRepository
		}
	}
	return m.step
}

func (m *workspaceInitWizard) handleKey(key tea.KeyPressMsg) tea.Cmd {
	// Cancel an active browser request in the same way as a terminal interrupt.
	if m.browser != nil && (key.String() == "ctrl+c" || key.String() == "esc") {
		return tea.Interrupt
	}
	switch key.String() {
	case "ctrl+c":
		return tea.Quit
	case "esc":
		if m.searching {
			m.searching = false
			m.pickers[m.step].query = ""
			return m.syncSearch()
		}
		if m.previousStep() == m.step {
			return tea.Quit
		}
	}
	if m.preparing {
		if key.String() != "enter" || m.browser == nil || m.browser.opened {
			return nil
		}
		m.browser.opened, m.message = true, ""
		link := m.browser.link
		return func() tea.Msg {
			if err := browser.OpenURL(link); err != nil {
				return initBrowserErrorMsg{link: link}
			}
			return nil
		}
	}
	if m.busy || (!m.loaded && m.step == chooseRepository) {
		return nil
	}
	if m.step == reviewWorkspace && len(m.preview.originals) > 0 {
		switch strings.ToLower(key.String()) {
		case "y":
			m.confirmed = true
			return tea.Quit
		case "n":
			m.step, m.searching = chooseTemplate, false
			return nil
		case "enter":
			return nil
		}
	}
	switch key.String() {
	case "esc", "left", "shift+tab":
		if previous := m.previousStep(); previous != m.step {
			m.step = previous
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
		if m.step != chooseTemplate || len(picker.choices) > 0 {
			m.searching = true
		}
	case "g":
		if m.step == chooseRepository && m.session != nil {
			m.request.SetRepository("")
			m.startSetup("", true)
			return nil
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
	if m.step == chooseOrganization {
		m.startSetup(choice.value, false)
		return nil
	}
	if m.step == chooseModelSource {
		m.request.SetModelSource(choice.value)
		m.sourceName = choice.title
		return m.showTemplates()
	}
	if m.step == chooseTemplate {
		m.request.SetTemplate(choice.value)
		m.busy = true
		return m.prepareWorkspace()
	}
	m.request.SetRepository(choice.value)
	m.startSetup("", false)
	return nil
}

func localWorkspaceRepositories(ctx context.Context, host string) []string {
	host, _ = workspaceconfig.WorkspaceRepositoryHost(host)
	output, err := exec.CommandContext(ctx, "git", "config", "--local", "--get-regexp", `^remote\..*\.url$`).Output()
	if err != nil {
		return nil
	}
	var repositories []string
	for _, line := range strings.Split(string(output), "\n") {
		_, remote, _ := strings.Cut(line, " ")
		if repository, remoteHost := workspaceRepositoryReference(remote, ""); repository != "" && remoteHost == host {
			repositories = append(repositories, repository)
		}
	}
	return repositories
}

func terminalText(text string) string {
	return display.TerminalText(text)
}

func (m *workspaceInitWizard) View() tea.View {
	var out strings.Builder
	labels := [...]string{"Organization", "Repository", "Model source", "Template", "Review"}
	active := m.step
	if m.browser != nil && m.browser.step != grantRepositoryAccess {
		active = chooseModelSource
		if m.browser.step == completeBilling {
			labels[active] = "Billing"
		}
	}
	first := chooseOrganization
	if m.session == nil {
		first = chooseRepository
	}
	for step := first; step <= reviewWorkspace; step++ {
		if step == chooseModelSource && step != active && len(m.pickers[chooseModelSource].choices) == 0 {
			continue
		}
		label := labels[step]
		if step == active {
			fmt.Fprintf(&out, "\x1b[1m◉ %s\x1b[0m    ", label)
			continue
		}
		fmt.Fprintf(&out, "○ %s    ", label)
	}
	out.WriteString("\n\n")
	switch {
	case m.browser != nil:
		m.renderBrowser(&out)
	case m.preparing:
		out.WriteString("Checking workspace access…\n\nEsc Cancel\n")
	case m.step == reviewWorkspace:
		m.renderReview(&out)
	default:
		m.renderPicker(&out)
	}
	content := out.String()
	if m.browser != nil && m.width > 0 {
		// The fullscreen renderer clips long lines, including the setup URL.
		content = ansi.Wrap(content, m.width, "")
	}
	view := tea.NewView(content)
	view.AltScreen = true
	return view
}

func (m *workspaceInitWizard) renderBrowser(out *strings.Builder) {
	repository := m.request.GetRepository()
	switch {
	case m.browser.step == completeBilling:
		out.WriteString("Complete billing for your organization to create a workspace.\n")
	case m.browser.step == connectAgent:
		out.WriteString("Connect an agent in the browser.\n")
	case repository != "":
		fmt.Fprintf(out, "Grant SuperPlane access to %s.\n", terminalText(repository))
	default:
		out.WriteString("Connect your Git provider in the browser. Then return here to choose a repository.\n")
	}
	if repository != "" {
		out.WriteString("Then return here to continue setup.\n")
	}
	out.WriteString("\n")
	link := m.browser.link
	if terminalStylesEnabled(m.ctx.Cmd.ErrOrStderr()) {
		link = ansi.SetHyperlink(link) + "\x1b[4;36m" + link + "\x1b[0m" + ansi.ResetHyperlink()
	}
	fmt.Fprintf(out, "%s\n\n", link)
	if m.message != "" {
		fmt.Fprintf(out, "%s\n\n", m.message)
	}
	if m.browser.opened {
		out.WriteString("Waiting for setup…    Esc Cancel\n")
		return
	}
	out.WriteString("Enter Open browser    Esc Cancel\n")
}

func (m *workspaceInitWizard) listHeight() int {
	if m.height == 0 {
		return 8
	}
	if m.step == reviewWorkspace {
		return max(1, m.height-16)
	}
	return max(1, m.height-15)
}

func (m *workspaceInitWizard) renderPicker(out *strings.Builder) {
	picker := &m.pickers[m.step]
	var noun string
	switch m.step {
	case chooseOrganization:
		noun = "organizations"
		out.WriteString("Which organization do you want to use?\n")
	case chooseRepository:
		noun = "repositories"
		out.WriteString("Which repository do you want to work on?\n")
	case chooseModelSource:
		noun = "model sources"
		out.WriteString("Which model source do you want to use?\n")
	case chooseTemplate:
		if picker.choices != nil && len(picker.choices) == 0 {
			out.WriteString("No workspace templates are available.\n")
			out.WriteString("Ask your SuperPlane administrator to add templates.\n\n")
			if m.previousStep() == m.step {
				out.WriteString("Esc Cancel\n")
			} else {
				out.WriteString("Esc Back    Ctrl+C Cancel\n")
			}
			return
		}
		noun = "templates"
		out.WriteString("Which workspace template do you want to use?\n")
	}
	search := strings.TrimSpace(picker.query)
	if m.searching {
		search += "▏"
	}
	if m.step == chooseModelSource && search == "" {
		out.WriteString("\n")
	} else if search == "" {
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
	titleWidth := 0
	if m.step == chooseTemplate {
		for _, choice := range picker.choices {
			titleWidth = max(titleWidth, ansi.StringWidth(choice.title))
		}
		if m.width > 6 {
			titleWidth = min(titleWidth, (m.width-4)/2)
		}
	}
	for index, choice := range choices[start:end] {
		line := terminalText(choice.title)
		if choice.details != "" {
			if titleWidth > 0 {
				line = ansi.Truncate(line, titleWidth, "…")
			}
			padding := strings.Repeat(" ", max(0, titleWidth-ansi.StringWidth(line))+2)
			line += padding + terminalText(choice.details)
		}
		if m.width > 6 {
			line = ansi.Truncate(line, m.width-4, "…")
		}
		switch {
		case start+index == selected:
			fmt.Fprintf(out, "  \x1b[1;36m▸ %s\x1b[0m\n", line)
		default:
			fmt.Fprintf(out, "    %s\n", line)
		}
	}
	if len(choices) > 0 && choices[selected].description != "" {
		description := choices[selected].description
		if m.width > 6 {
			description = ansi.Truncate(description, m.width-4, "…")
		}
		fmt.Fprintf(out, "\n    %s\n", description)
	}
	if m.message != "" {
		fmt.Fprintf(out, "\n%s\n", terminalText(m.message))
	}
	if m.busy || (m.refreshing || m.loadingMore) && m.step == chooseRepository {
		out.WriteString("\nLoading…\n")
	}
	hints := "↑↓ Select    Enter Continue    / Search    ←→ Tab Navigate    Esc Back    Ctrl+C Cancel"
	if m.step == chooseModelSource {
		hints = "↑↓ Select    Enter Continue"
	}
	if m.step == chooseOrganization {
		hints = "↑↓ Select    Enter Continue    / Search    Esc Cancel"
	}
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
	repository := result.GetRepository()
	if host := m.request.GetRepositoryHost(); host != "" && host != workspaceconfig.GitHubRepositoryHost {
		repository = host + "/" + repository
	}
	out.WriteString("Create workspace\n\n")
	fmt.Fprintf(out, "  Organization    %s\n  Repository      %s\n", terminalText(result.GetOrganizationName()), terminalText(repository))
	if m.sourceName != "" {
		fmt.Fprintf(out, "  Model source    %s\n", terminalText(m.sourceName))
	}
	fmt.Fprintf(out, "  Template        %s\n  Workspace       %s\n  Destination     ./.superplane/\n", terminalText(result.GetTemplate()), terminalText(result.GetWorkspaceName()))
	out.WriteString("\n  Files\n")
	files := make([]string, 0, len(m.preview.files))
	for _, file := range m.preview.files {
		if _, exists := m.preview.originals[file.GetPath()]; exists {
			files = append(files, file.GetPath())
		}
	}
	for _, file := range m.preview.files {
		if _, exists := m.preview.originals[file.GetPath()]; !exists {
			files = append(files, file.GetPath())
		}
	}
	end := min(len(files), m.scroll+m.listHeight())
	for _, file := range files[m.scroll:end] {
		label := terminalText(file)
		if _, exists := m.preview.originals[file]; exists {
			label = "Overwrite  " + label
		}
		fmt.Fprintf(out, "    %s\n", label)
	}
	if end < len(files) || m.scroll > 0 {
		fmt.Fprintf(out, "    %d–%d of %d files · ↑↓ Scroll\n", m.scroll+1, end, len(files))
	}
	if len(m.preview.originals) > 0 {
		out.WriteString("\n  Overwrite the marked files?\n\nY Overwrite and create workspace    N Choose another template    Esc Back    Ctrl+C Cancel\n")
		return
	}
	out.WriteString("\n  You can edit these files before you apply them.\n\n← Back    Enter Create workspace    Esc Back    Ctrl+C Cancel\n")
}
