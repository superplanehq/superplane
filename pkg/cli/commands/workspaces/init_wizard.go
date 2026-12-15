package workspaces

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/pkg/browser"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type workspaceInitStep int

const (
	chooseRepository workspaceInitStep = iota
	chooseTemplate
	reviewWorkspace
)

const repositoryAccessChoice = "+"

var workspaceInitBrowserOutput sync.Mutex

type workspaceInitChoice struct {
	value, title, details string
}

type workspaceInitPicker struct {
	choices   []workspaceInitChoice
	highlight string
	query     string
}

func (p *workspaceInitPicker) visible() []workspaceInitChoice {
	query := strings.ToLower(strings.TrimSpace(p.query))
	var results []workspaceInitChoice
	for _, choice := range p.choices {
		if choice.value == repositoryAccessChoice ||
			strings.Contains(strings.ToLower(choice.title+" "+choice.details+" "+choice.value), query) {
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
	ctx         core.CommandContext
	request     openapi_client.FactoriesWorkspaceSetupRequest
	remotes     []string
	recoverID   bool
	saveContext func(baseURL, organizationID, organizationName, token string) error
	notify      func(string)

	step      workspaceInitStep
	pickers   [2]workspaceInitPicker
	searching bool
	width     int
	height    int
	scroll    int

	bootstrap         bool
	browserAuthorized bool
	accessURL         string
	waitingURL        string
	watchAccess       bool
	refreshing        bool
	busy              bool
	message           string

	preview   workspaceSetupPreview
	confirmed bool
	err       error
}

type initRepositoriesMsg struct {
	repositories *openapi_client.FactoriesListWorkspaceSetupRepositoriesResponse
	unauthorized bool
	err          error
}

type initOrganizationMsg struct {
	organization *openapi_client.FactoriesSelectWorkspaceSetupRepositoryResponse
	err          error
}

type initTemplatesMsg struct {
	templates []openapi_client.FactoriesWorkspaceTemplate
	err       error
}

type initPreviewMsg struct {
	preview  workspaceSetupPreview
	notFound bool
	err      error
}

type initBrowserMsg struct{ err error }
type initAuthURLMsg string
type initAuthMsg struct {
	token string
	err   error
}
type initRefreshTick struct{}

func runWorkspaceInitWizard(ctx core.CommandContext, request *openapi_client.FactoriesWorkspaceSetupRequest, recoverID bool, saveContext func(string, string, string, string) error) (workspaceSetupPreview, error) {
	wizardCtx, cancel := context.WithCancel(ctx.Context)
	defer cancel()
	ctx.Context = wizardCtx

	model := &workspaceInitWizard{
		ctx: ctx, request: *request, remotes: localGitHubRepositories(wizardCtx), recoverID: recoverID,
		saveContext: saveContext, refreshing: true,
	}
	program := tea.NewProgram(model, tea.WithContext(wizardCtx),
		tea.WithInput(ctx.Cmd.InOrStdin()), tea.WithOutput(ctx.Cmd.ErrOrStderr()))
	model.notify = func(address string) { program.Send(initAuthURLMsg(address)) }
	if _, err := program.Run(); err != nil {
		return workspaceSetupPreview{}, err
	}
	if model.err != nil || !model.confirmed {
		return workspaceSetupPreview{}, model.err
	}
	return model.preview, nil
}

func (m *workspaceInitWizard) Init() tea.Cmd {
	return m.fetchRepositories
}

func (m *workspaceInitWizard) fetchRepositories() tea.Msg {
	repositories, response, err := m.ctx.API.FactoriesAPI.FactoriesListWorkspaceSetupRepositories(m.ctx.Context).Execute()
	return initRepositoriesMsg{repositories: repositories, unauthorized: response != nil && response.StatusCode == http.StatusUnauthorized, err: err}
}

func (m *workspaceInitWizard) prepareWorkspace() tea.Cmd {
	request := m.request
	return func() tea.Msg {
		preview, response, err := previewWorkspaceSetup(m.ctx.Context, m.ctx.API, &request)
		return initPreviewMsg{
			preview: preview, notFound: response != nil && response.StatusCode == http.StatusNotFound, err: err,
		}
	}
}

func workspaceInitRefresh() tea.Cmd {
	return tea.Tick(4*time.Second, func(time.Time) tea.Msg { return initRefreshTick{} })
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
		}
	case initRefreshTick:
		if m.step == chooseRepository && !m.refreshing && !m.busy {
			m.refreshing = true
			return m, tea.Batch(m.fetchRepositories, workspaceInitRefresh())
		}
		return m, workspaceInitRefresh()
	case initRepositoriesMsg:
		return m, m.updateRepositories(message)
	case initOrganizationMsg:
		return m, m.organizationSelected(message)
	case initTemplatesMsg:
		return m, m.updateTemplates(message)
	case initPreviewMsg:
		return m, m.updatePreview(message)
	case initBrowserMsg:
		if message.err != nil {
			m.message = "Open the link above to continue in your browser."
		}
	case initAuthURLMsg:
		m.waitingURL = string(message)
		return m, openWorkspaceInitBrowser(string(message))
	case initAuthMsg:
		m.waitingURL = ""
		if message.err != nil {
			return m, m.fail(message.err)
		}
		m.ctx.API.GetConfig().AddDefaultHeader("Authorization", "Bearer "+message.token)
		m.browserAuthorized = true
		if m.recoverID {
			return m, m.prepareWorkspace()
		}
		m.busy = false
		m.refreshing = true
		return m, m.fetchRepositories
	}
	return m, nil
}

func (m *workspaceInitWizard) updateRepositories(message initRepositoriesMsg) tea.Cmd {
	m.refreshing = false
	if message.err != nil {
		if message.unauthorized && m.ctx.API.GetConfig().DefaultHeader["Authorization"] == "" {
			baseURL, err := m.ctx.API.GetConfig().ServerURL(0, nil)
			if err != nil {
				return m.fail(err)
			}
			m.busy = true
			return func() tea.Msg {
				token, err := authorizeWorkspaceInit(m.ctx.Context, baseURL, m.notify)
				return initAuthMsg{token: token, err: err}
			}
		}
		if m.watchAccess {
			m.message = core.FormatCommandError(message.err).Error()
			return nil
		}
		return m.fail(message.err)
	}
	m.bootstrap = message.repositories.GetBootstrapOrganization()
	m.accessURL = message.repositories.GetConnectUrl()
	m.message = message.repositories.GetEmptyReason()
	var choices []workspaceInitChoice
	for _, repository := range message.repositories.GetRepositories() {
		choice := workspaceInitChoice{value: repository, title: repository}
		if slices.ContainsFunc(m.remotes, func(remote string) bool { return strings.EqualFold(remote, repository) }) {
			choice.details = "Current repository"
		}
		choices = append(choices, choice)
	}
	slices.SortFunc(choices, func(a, b workspaceInitChoice) int {
		if a.details != b.details {
			return strings.Compare(b.details, a.details)
		}
		return strings.Compare(strings.ToLower(a.value), strings.ToLower(b.value))
	})
	picker := &m.pickers[chooseRepository]
	if picker.highlight == "" || (picker.highlight == repositoryAccessChoice && len(choices) > 0) {
		picker.highlight = m.request.GetRepository()
	}
	if m.accessURL != "" {
		label := "Add or change repository access"
		if len(choices) == 0 {
			label = "Connect GitHub"
			if m.message == "" {
				m.message = "No GitHub repositories are available to your account."
			}
		}
		choices = append(choices, workspaceInitChoice{value: repositoryAccessChoice, title: label})
	}
	if len(choices) == 0 && m.message == "" {
		m.message = "No GitHub repositories are available to your account."
	}
	setWorkspaceInitChoices(picker, choices)
	return nil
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

func (m *workspaceInitWizard) organizationSelected(message initOrganizationMsg) tea.Cmd {
	m.busy = false
	if message.err != nil {
		m.message = core.FormatCommandError(message.err).Error()
		return nil
	}
	if m.browserAuthorized {
		token := message.organization.GetCliToken()
		if token == "" {
			return m.fail(fmt.Errorf("could not connect the SuperPlane CLI to the organization"))
		}
		baseURL, err := m.ctx.API.GetConfig().ServerURL(0, nil)
		if err != nil {
			return m.fail(err)
		}
		if m.saveContext != nil {
			if err := m.saveContext(baseURL, message.organization.GetOrganizationId(), message.organization.GetOrganizationName(), token); err != nil {
				return m.fail(fmt.Errorf("save the SuperPlane organization context: %w", err))
			}
		}
		m.ctx.API.GetConfig().AddDefaultHeader("Authorization", "Bearer "+token)
		m.browserAuthorized = false
	}
	m.bootstrap = false
	return m.showTemplates()
}

func (m *workspaceInitWizard) showTemplates() tea.Cmd {
	m.step, m.message = chooseTemplate, ""
	if m.pickers[chooseTemplate].choices != nil {
		return nil
	}
	m.busy = true
	return func() tea.Msg {
		result, _, err := m.ctx.API.FactoriesAPI.FactoriesListWorkspaceTemplates(m.ctx.Context).Execute()
		if err != nil {
			return initTemplatesMsg{err: err}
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
	if m.recoverID && message.notFound {
		m.recoverID = false
		m.refreshing = true
		return m.fetchRepositories
	}
	if message.err != nil {
		return m.fail(message.err)
	}
	m.preview = message.preview
	if message.preview.result.GetRecovered() || m.recoverID {
		m.confirmed = true
		return tea.Quit
	}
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
	case "c":
		if m.waitingURL != "" {
			return tea.SetClipboard(m.waitingURL)
		}
		if m.step == chooseRepository && m.watchAccess && !m.searching {
			return tea.SetClipboard(m.accessURL)
		}
	case "esc":
		if m.searching {
			m.searching = false
			m.pickers[m.step].query = ""
			return nil
		}
		if m.step == chooseRepository {
			return tea.Quit
		}
	}
	if m.busy || (m.refreshing && len(m.pickers[chooseRepository].choices) == 0) {
		return nil
	}
	switch key.String() {
	case "esc", "left", "shift+tab":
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
			if key.String() == "tab" {
				m.step = chooseRepository
			}
			return nil
		}
		return m.selectChoice(key.String() == "enter")
	case "up":
		m.moveSelection(-1)
	case "down":
		m.moveSelection(1)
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
		return nil
	}
	switch key.String() {
	case "/":
		m.searching = true
	case "r":
		if m.step == chooseRepository && !m.refreshing {
			m.refreshing = true
			return m.fetchRepositories
		}
	}
	return nil
}

func (m *workspaceInitWizard) moveSelection(change int) {
	if m.step == reviewWorkspace {
		m.scroll = max(0, min(len(m.preview.files)-m.listHeight(), m.scroll+change))
		return
	}
	picker := &m.pickers[m.step]
	visible := picker.visible()
	if len(visible) > 0 {
		index := max(0, min(len(visible)-1, picker.current(visible)+change))
		picker.highlight = visible[index].value
	}
}

func (m *workspaceInitWizard) selectChoice(enter bool) tea.Cmd {
	picker := &m.pickers[m.step]
	choices := picker.visible()
	if len(choices) == 0 {
		return nil
	}
	choice := choices[picker.current(choices)]
	picker.highlight, m.searching = choice.value, false
	if m.step == chooseRepository && m.refreshing {
		return nil
	}
	if m.step == chooseTemplate {
		m.request.SetTemplate(choice.value)
		m.busy = true
		return m.prepareWorkspace()
	}
	if choice.value == repositoryAccessChoice {
		if enter {
			return m.openRepositoryAccess()
		}
		return nil
	}
	m.request.SetRepository(choice.value)
	if !m.bootstrap && !m.browserAuthorized {
		return m.showTemplates()
	}
	m.busy = true
	request := openapi_client.NewFactoriesSelectWorkspaceSetupRepositoryRequestWithDefaults()
	request.SetRepository(choice.value)
	return func() tea.Msg {
		result, _, err := m.ctx.API.FactoriesAPI.FactoriesSelectWorkspaceSetupRepository(m.ctx.Context).Body(*request).Execute()
		return initOrganizationMsg{organization: result, err: err}
	}
}

func (m *workspaceInitWizard) openRepositoryAccess() tea.Cmd {
	open := openWorkspaceInitBrowser(m.accessURL)
	if m.watchAccess {
		return open
	}
	m.watchAccess = true
	return tea.Batch(open, workspaceInitRefresh())
}

func openWorkspaceInitBrowser(address string) tea.Cmd {
	return func() tea.Msg {
		u, err := url.Parse(address)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return initBrowserMsg{err: fmt.Errorf("invalid browser URL")}
		}
		// Keep browser output out of the wizard and structured CLI output.
		workspaceInitBrowserOutput.Lock()
		stdout, stderr := browser.Stdout, browser.Stderr
		browser.Stdout, browser.Stderr = io.Discard, io.Discard
		defer func() {
			browser.Stdout, browser.Stderr = stdout, stderr
			workspaceInitBrowserOutput.Unlock()
		}()
		return initBrowserMsg{err: browser.OpenURL(address)}
	}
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
	case m.waitingURL != "":
		out.WriteString("Authorize the SuperPlane CLI in your browser.\n\n")
		m.renderBrowserLink(&out, m.waitingURL)
		out.WriteString("\nC Copy link    Ctrl+C Cancel\n")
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
		if m.bootstrap {
			out.WriteString("Selecting a repository creates an organization named after its verified GitHub owner.\n")
		}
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
	if len(choices) == 0 && picker.query != "" {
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
		case choice.value == repositoryAccessChoice:
			fmt.Fprintf(out, "  + %s\n", line)
		default:
			fmt.Fprintf(out, "    %s\n", line)
		}
	}
	if m.watchAccess && m.step == chooseRepository {
		out.WriteString("\n")
		m.renderBrowserLink(out, m.accessURL)
		out.WriteString("Waiting for repository access. The list refreshes when GitHub grants access.\n")
	}
	if m.message != "" {
		fmt.Fprintf(out, "\n%s\n", terminalText(m.message))
	}
	if m.busy || m.refreshing && m.step == chooseRepository {
		out.WriteString("\nLoading…\n")
	}
	hints := "↑↓ Select    Enter Continue    / Search    ←→ Tab Navigate    Esc Back    Ctrl+C Cancel"
	if m.step == chooseRepository {
		hints = "↑↓ Select    Enter Continue    / Search    R Refresh    Esc Cancel"
		if len(choices) == 0 {
			hints = "R Refresh    Esc Cancel"
		} else if choices[selected].value == repositoryAccessChoice {
			hints = "↑↓ Select    Enter Open browser    / Search    R Refresh    Esc Cancel"
		}
	}
	if m.searching {
		hints = "Type to search    ↑↓ Select    Enter Continue    Esc Clear search"
	} else if m.watchAccess && m.step == chooseRepository {
		hints += "    C Copy link"
	}
	fmt.Fprintf(out, "\n%s\n", hints)
}

func (m *workspaceInitWizard) renderBrowserLink(out *strings.Builder, address string) {
	line := []rune(terminalText(address))
	width := max(10, m.width)
	if m.width == 0 {
		width = 80
	}
	for len(line) > width {
		fmt.Fprintln(out, string(line[:width]))
		line = line[width:]
	}
	fmt.Fprintln(out, string(line))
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
