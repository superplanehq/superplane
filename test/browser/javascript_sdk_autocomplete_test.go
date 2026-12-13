package browser

import (
	"os"
	"regexp"
	"testing"

	pw "github.com/mxschmitt/playwright-go"
	"github.com/stretchr/testify/require"
)

func TestJavaScriptSDKAutocomplete(t *testing.T) {
	baseURL := os.Getenv("STORYBOOK_URL")
	require.NotEmpty(t, baseURL, "STORYBOOK_URL is required")
	runner, err := pw.Run()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, runner.Stop()) })
	browser, err := runner.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, browser.Close()) })
	page, err := browser.NewPage(pw.BrowserNewPageOptions{Viewport: &pw.Size{Width: 1440, Height: 1000}})
	require.NoError(t, err)
	_, err = page.Goto(baseURL + "/iframe.html?id=factories-components-run-history-custom-automation-configuration--java-script-configuration&viewMode=story")
	require.NoError(t, err)
	editor := page.GetByRole("textbox", pw.PageGetByRoleOptions{Name: "JavaScript for Report result", Exact: pw.Bool(true)})
	require.NoError(t, editor.WaitFor(pw.LocatorWaitForOptions{Timeout: pw.Float(30000)}))
	const prefix = "import sdk from \"@superplane/sdk\";\n"
	setScript := func(script string) {
		t.Helper()
		require.NoError(t, editor.Focus())
		require.NoError(t, editor.Press("ControlOrMeta+a"))
		require.NoError(t, page.Keyboard().InsertText(prefix+script))
	}
	suggest := func(label string) {
		t.Helper()
		require.NoError(t, editor.Press("Control+Space"))
		require.NoError(t, page.GetByRole("option").Filter(pw.LocatorFilterOptions{HasText: regexp.MustCompile(label)}).
			First().WaitFor(pw.LocatorWaitForOptions{Timeout: pw.Float(15000)}))
		require.NoError(t, editor.Press("Escape"))
	}
	setScript("sdk.")
	suggest("artifacts")
	setScript("sdk.github.")
	suggest("createIssueComment")
	setScript("sdk.github.")
	suggest("createDeploymentStatus")
	setScript("sdk.jira.")
	suggest("transitionIssue")
	setScript("sdk.jira.updateIssue({ ")
	suggest("notifyUsers")
	setScript("const workflow = await sdk.jira.getWorkflow({ project: \"ENG\", issueKey: \"ENG-1\" });\nworkflow.")
	suggest("availableTransitions")
	setScript("const labels = await sdk.github.addIssueLabel({ repository: \"acme/api\", issueNumber: \"42\", labels: [\"ready\"] });\nlabels[0].")
	suggest("color")
	setScript("sdk.jira.createIssue({ ")
	suggest("summary")
	setScript("sdk.tasks.")
	suggest("getCurrent")
	setScript("const { removed } = await sdk.checks.remove({ keys: [\"sdk-check\"] });\nremoved.fil")
	suggest("filter")
	setScript("sdk.artifacts.")
	suggest("add")
	setScript("await sdk.artifacts.add({ type: \"markdown\", ")
	suggest("body")
	setScript("await sdk.artifacts.add({ type: \"")
	suggest("markdown")
	setScript("await sdk.artifacts.add(")
	require.NoError(t, editor.Press("Control+Shift+Space"))
	require.NoError(t, page.GetByText("AddArtifactInput", pw.PageGetByTextOptions{Exact: pw.Bool(false)}).First().
		WaitFor(pw.LocatorWaitForOptions{Timeout: pw.Float(15000)}))
	require.NoError(t, editor.Press("Escape"))
	setScript("sdk.")
	require.NoError(t, page.GetByText("Review preview", pw.PageGetByTextOptions{Exact: pw.Bool(true)}).Click())
	require.NoError(t, page.GetByText("Report result", pw.PageGetByTextOptions{Exact: pw.Bool(true)}).Click())
	require.NoError(t, editor.Focus())
	require.NoError(t, editor.Press("ControlOrMeta+End"))
	suggest("tasks")
	// Connection choices must survive switching editors and unrelated edits.
	require.NoError(t, page.GetByRole("button", pw.PageGetByRoleOptions{Name: "Edit YAML", Exact: pw.Bool(true)}).Click())
	require.NoError(t, page.GetByRole("button", pw.PageGetByRoleOptions{Name: "Open visual editor", Exact: pw.Bool(true)}).Click())
	for _, provider := range []string{"GitHub", "Jira"} {
		require.NoError(t, page.GetByRole("combobox", pw.PageGetByRoleOptions{Name: provider + " connection", Exact: pw.Bool(true)}).Click())
		name := "engineering-" + map[string]string{"GitHub": "github", "Jira": "jira"}[provider]
		require.NoError(t, page.GetByRole("option", pw.PageGetByRoleOptions{Name: name, Exact: pw.Bool(true)}).Click())
	}
	require.NoError(t, page.GetByRole("button", pw.PageGetByRoleOptions{Name: "Edit YAML", Exact: pw.Bool(true)}).Click())
	yaml := page.GetByRole("textbox", pw.PageGetByRoleOptions{Name: "Automation YAML", Exact: pw.Bool(true)})
	value, err := yaml.InputValue()
	require.NoError(t, err)
	require.Contains(t, value, "uses: engineering-github")
	require.Contains(t, value, "uses: engineering-jira")
	require.NoError(t, yaml.Fill(value+"\n# Keep these connections.\n"))
	require.NoError(t, page.GetByRole("button", pw.PageGetByRoleOptions{Name: "Open visual editor", Exact: pw.Bool(true)}).Click())
	for _, provider := range []string{"GitHub", "Jira"} {
		text, err := page.GetByRole("combobox", pw.PageGetByRoleOptions{Name: provider + " connection", Exact: pw.Bool(true)}).TextContent()
		require.NoError(t, err)
		require.Contains(t, text, "engineering-")
	}
}
