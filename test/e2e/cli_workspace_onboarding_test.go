package e2e

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	q "github.com/superplanehq/superplane/test/e2e/queries"
	"github.com/superplanehq/superplane/test/e2e/session"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestCLIWorkspaceOnboarding(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "yes")
	polar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/customers/external/") {
			http.NotFound(w, r) // The new organization has no payment profile yet.
			return
		}
		t.Errorf("unexpected Polar request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(polar.Close)
	t.Setenv("POLAR_API_BASE_URL", polar.URL)
	t.Setenv("POLAR_ACCESS_TOKEN", "cli-onboarding-test")
	s := &cliSetupSteps{t: t, session: ctx.NewSession(t), dir: t.TempDir()}
	s.signInWithoutMemberships(s.session.BaseURL)
	support.SetHostedDefaultModel(t, "")
	s.connectRepository()
	s.connectAgent()
	s.confirmInTerminal()
	out, err := s.cli("workspace", "init", "--repo", "acme/missing", "--template", "@acme/audit", "-o", "json").CombinedOutput()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	require.Equal(t, 1, exit.ExitCode())
	var handoff struct {
		NextAction struct {
			URL string `json:"url"`
		} `json:"next_action"`
	}
	require.NoError(t, json.Unmarshal(out, &handoff), string(out))
	// The URL must remain usable after the unattended command exits.
	path, ok := strings.CutPrefix(handoff.NextAction.URL, s.session.BaseURL)
	require.True(t, ok, handoff.NextAction.URL)
	s.session.Visit(path)
	s.session.AssertVisible(q.TestID("cli-grant-access"))
	s.applyEditedAutomation()

	// With access, billing, and an agent in place, init stays in the terminal.
	s.start("workspace", "init")
	s.wait("acme/api")
	_, err = s.terminal.WriteString("\x03")
	require.NoError(t, err)
	require.NoError(t, s.command.Wait())
}

type cliSetupSteps struct {
	t         *testing.T
	session   *session.TestSession
	dir       string
	terminal  *os.File
	unread    string
	command   *exec.Cmd
	org       uuid.UUID
	workspace models.Factory
}

func (s *cliSetupSteps) cli(args ...string) *exec.Cmd {
	cmd := exec.CommandContext(s.t.Context(), filepath.Join(s.dir, "superplane"), args...)
	cmd.Dir = s.dir
	cmd.Env = []string{"HOME=" + s.dir, "TERM=xterm-256color", "PATH=" + os.Getenv("PATH")}
	return cmd
}

func (s *cliSetupSteps) start(args ...string) {
	s.unread = ""
	s.command = s.cli(args...)
	terminal, err := pty.StartWithSize(s.command, &pty.Winsize{Rows: 36, Cols: 110})
	require.NoError(s.t, err)
	s.terminal = terminal
	s.t.Cleanup(func() { terminal.Close() })
}

func (s *cliSetupSteps) wait(pattern string) string {
	re := regexp.MustCompile(pattern)
	terminal := s.terminal
	deadline := time.AfterFunc(60*time.Second, func() { terminal.Close() })
	defer deadline.Stop()
	var output strings.Builder
	output.WriteString(s.unread)
	buf := make([]byte, 4096)
	for {
		if i := re.FindStringIndex(output.String()); i != nil {
			s.unread = output.String()[i[1]:]
			return output.String()[i[0]:i[1]]
		}
		n, err := terminal.Read(buf)
		output.Write(buf[:n])
		require.NoError(s.t, err, "waiting for %s: %s", pattern, output.String())
	}
}

func (s *cliSetupSteps) waitInWizard(pattern string) string {
	const leaveFullscreen = "\x1b[?1049l"
	match := s.wait(regexp.QuoteMeta(leaveFullscreen) + "|" + pattern)
	require.NotEqual(s.t, leaveFullscreen, match, "workspace init left fullscreen before %s", pattern)
	return match
}

func (s *cliSetupSteps) signInWithoutMemberships(cliURL string) {
	s.session.Start()
	account, err := models.CreateAccount("New user", support.RandomName("cli")+"@example.test")
	require.NoError(s.t, err)
	s.session.Account = account
	s.session.Login()
	build := exec.CommandContext(s.t.Context(), "go", "build", "-buildvcs=false", "-o", filepath.Join(s.dir, "superplane"), "../../cmd/cli")
	out, err := build.CombinedOutput()
	require.NoError(s.t, err, string(out))
	s.start("auth", "login", "--url", cliURL, "--no-browser")
	s.session.Visit(s.wait("/cli/authorize/[a-f0-9-]{36}"))
	// The URL and code can arrive in a single terminal write.
	require.NoError(s.t, s.session.Page().Locator("#cli-terminal-code").Fill(s.wait("[A-Z0-9]{4}-[A-Z0-9]{4}")))
	s.session.Click(q.Text("Approve sign-in"))
	s.wait("Signed in to SuperPlane")
	require.NoError(s.t, s.command.Wait())
}

func (s *cliSetupSteps) connectRepository() {
	t := s.t
	db := database.DB(t.Context())
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	t.Setenv(config.EnvGitHubAppID, "12345")
	t.Setenv(config.EnvGitHubAppSlug, "superplane-test")
	t.Setenv(config.EnvGitHubAppPrivateKey, string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))
	t.Setenv(config.EnvGitHubAppWebhookSecret, "test-webhook-secret")
	previous := http.DefaultTransport
	http.DefaultTransport = cliSetupGitHub{previous}
	t.Cleanup(func() { http.DefaultTransport = previous })
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 303, AccountLogin: "acme"}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{{RepositoryID: 404, FullName: "acme/api", DefaultBranch: "main"}}))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 404, []models.VCSProviderRepositoryCollaborator{{ProviderUserID: 606, ProviderLogin: "member"}}))
	require.NoError(t, models.ReplaceWorkspaceTemplateRepository(db, "acme/templates", []models.WorkspaceTemplate{{
		Handle: "@acme/audit", Repository: "acme/templates", SHA: strings.Repeat("b", 40), ManifestPath: "audit.yml", Files: map[string]string{
			"audit.yml": `apiVersion: v2
kind: Factory
name: Dependency review
stages:
  - id: backlog
    name: Backlog
    automations:
      - {id: scan, name: Scan dependencies, uses: scan.yml}
  - id: done
    name: Done
    automations: []
`,
			"scan.yml": `apiVersion: v2
kind: Automation
name: Scan dependencies
triggers:
  - uses: manual
    run_context: [workspace]
steps:
  - name: Check dependencies
    bash: echo clean
  - name: Summarize results
    prompt: Summarize the results of the dependency check.
`,
		},
	}}))
	s.start("workspace", "init")
	path := s.wait("/cli/workspace-onboarding/[a-f0-9-]{36}")
	s.session.Visit(path)
	s.session.Click(q.Locator(`[data-testid="first-run-host-github"] button`))
	s.session.AssertVisible(q.TestID("cli-connect-github"))
	orgs, err := models.ListCLIOrganizations(db, s.session.Account.ID)
	require.NoError(t, err)
	require.Len(t, orgs, 1)
	s.org = orgs[0].ID

	// Interrupt the waiting terminal after the browser creates the organization.
	require.NoError(t, s.command.Process.Signal(os.Interrupt))
	s.wait("workspace setup cancelled")
	require.Error(t, s.command.Wait())
	var cancelled models.CLIWorkspaceOnboarding
	require.NoError(t, db.First(&cancelled, "id = ?", filepath.Base(path)).Error)
	require.Equal(t, "cancelled", cancelled.Status)

	s.start("workspace", "init", "--template", "@acme/audit")
	s.wait(regexp.QuoteMeta(orgs[0].Slug))
	_, err = s.terminal.WriteString("\r")
	require.NoError(t, err)
	path = s.waitInWizard("/cli/workspace-onboarding/[a-f0-9-]{36}")
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(s.session.Account.ID, models.ProviderGitHub, "606", "member", "", "")))
	s.session.Visit(path + "?githubConnected=1")
	s.session.Click(q.Locator(`[data-testid="first-run-host-github"] button`))
	s.session.AssertVisible(q.TestID("cli-setup-ready"))
}

func (s *cliSetupSteps) connectAgent() {
	db := database.DB(s.t.Context())
	s.waitInWizard("acme/api")
	_, err := s.terminal.WriteString("\r")
	require.NoError(s.t, err)
	path := s.waitInWizard("/cli/workspace-onboarding/[a-f0-9-]{36}")
	s.session.Visit(path)
	s.session.Click(q.Locator(`button:text-is("Continue to card setup")`))
	s.session.AssertVisible(q.TestID("first-run-card"))
	support.AssignOpenSystemTrial(s.t, s.org)
	s.session.Visit(path + "?card_setup=1")
	s.session.AssertVisible(q.TestID("first-run-agent"))

	// Simulate the runner completing the external ChatGPT sign-in.
	member, err := models.FindActiveHumanUserByAccountAndOrganization(db, s.org, s.session.Account.ID)
	require.NoError(s.t, err)
	require.NoError(s.t, db.Create(&models.FactoryCodexConnection{
		ID: uuid.New(), OrganizationID: s.org, OwnerUserID: member.ID,
		Status: models.CodexConnectionStatusReady, CredentialVersion: 1, BundleCiphertext: []byte("test-bundle"),
		AvailableModels: datatypes.JSONSlice[models.CodexModel]{{Model: "gpt-5", IsDefault: true}},
	}).Error)
	s.session.Click(q.TestID("first-run-finish-setup"))
	s.session.AssertVisible(q.TestID("cli-setup-ready"))
}

func (s *cliSetupSteps) confirmInTerminal() {
	db := database.DB(s.t.Context())
	s.waitInWizard("Dependency review")
	_, err := s.terminal.WriteString("\r")
	require.NoError(s.t, err)
	s.wait("Enter Create workspace")
	factories, err := models.ListFactories(db, s.org)
	require.NoError(s.t, err)
	require.Empty(s.t, factories)
	_, err = s.terminal.WriteString("\r")
	require.NoError(s.t, err)
	s.wait("workspace plan")
	require.NoError(s.t, s.command.Wait())
	orgs, err := models.ListCLIOrganizations(db, s.session.Account.ID)
	require.NoError(s.t, err)
	require.Len(s.t, orgs, 1)
	require.Equal(s.t, "acme", orgs[0].Name)
	factories, err = models.ListFactories(db, s.org)
	require.NoError(s.t, err)
	require.Len(s.t, factories, 1)
	s.workspace = factories[0]
	require.True(s.t, s.workspace.IsAwaitingFirstApply())
	require.Equal(s.t, models.SubscriptionProviderCodex, s.workspace.SubscriptionProvider())
	lines, err := s.workspace.ListLines(db)
	require.NoError(s.t, err)
	require.Empty(s.t, lines)
}

func (s *cliSetupSteps) applyEditedAutomation() {
	db := database.DB(s.t.Context())
	fleet := models.RunnerFleet{ID: uuid.New(), Slug: "e1-large-amd64", ScopeType: models.RunnerFleetScopeInstallation, Enabled: true, RunnerVersion: "v0.0.1", Spec: datatypes.NewJSONType(models.RunnerFleetSpec{OperatingSystem: "linux", Architecture: "amd64"})}
	require.NoError(s.t, fleet.Create(db))
	file := filepath.Join(s.dir, ".superplane", "scan.yml")
	data, err := os.ReadFile(file)
	require.NoError(s.t, err)
	require.NoError(s.t, os.WriteFile(file, []byte(strings.Replace(string(data), "echo clean", "echo edited", 1)), 0600))
	for _, args := range [][]string{{"workspace", "plan", "--workspace", s.workspace.Key}, {"workspace", "apply", "--workspace", s.workspace.Key, "--yes"}} {
		out, err := s.cli(args...).CombinedOutput()
		require.NoError(s.t, err, string(out))
	}
	canvas, err := models.FindCanvasByName(db, s.org, &s.workspace.ID, "Scan dependencies")
	require.NoError(s.t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(s.t, err)
	for _, node := range live.Nodes {
		if node.ComponentName() == "runnerCodex" {
			require.Equal(s.t, map[string]any{"source": "subscription"}, node.Configuration["credentials"])
			require.Contains(s.t, fmt.Sprint(node.Configuration["steps"]), "echo edited")
			return
		}
	}
	s.t.Fatal("The published automation has no Codex runner.")
}

type cliSetupGitHub struct{ http.RoundTripper }

func (g cliSetupGitHub) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "api.github.com" {
		return g.RoundTripper.RoundTrip(r)
	}
	body := ""
	status := http.StatusOK
	switch r.URL.Path {
	case "/app/installations/303":
		body = `{"id":303,"account":{"id":101,"login":"acme"},"target_type":"Organization"}`
	case "/app/installations/303/access_tokens":
		status = http.StatusCreated
		body = fmt.Sprintf(`{"token":"setup-token","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	case "/repositories/404":
		body = `{"id":404,"full_name":"acme/api","default_branch":"main"}`
	default:
		return nil, fmt.Errorf("unexpected GitHub request %s", r.URL.Path)
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}
