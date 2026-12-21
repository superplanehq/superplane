package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGenerateActionReference(t *testing.T) {
	directory := t.TempDir()
	require.NoError(t, generate(directory))

	index := readReference(t, directory, "index.mdx")
	require.Contains(t, index, "[Slack](/automations/integration-actions/slack/)")

	slack := readReference(t, directory, "slack.mdx")
	require.Contains(t, slack, "`superplane.slack.sendTextMessage(input)`")
	require.Contains(t, slack, "`superplane integrations call slack.sendTextMessage --file input.json`")
	require.Contains(t, slack, "`slack_send_text_message`")
	require.Contains(t, slack, "`channel` (string, required)")
	require.Contains(t, slack, "`text` (string, required)")
	require.Contains(t, slack, "`threadTs` (string, optional)")

	github := readReference(t, directory, "github.mdx")
	require.Contains(t, github, "`tagName` (string, conditional)")
	findPullRequest := actionSchemas(t, github, "github.findPullRequest")
	require.Contains(t, findPullRequest[1], `"type": "null"`)

	gitlab := readReference(t, directory, "gitlab.mdx")
	require.Contains(t, gitlab, "`superplane.gitlab.getJobLogs(input)`")
}

func readReference(t *testing.T, directory, name string) string {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join(directory, name))
	require.NoError(t, err)
	return string(contents)
}

func actionSchemas(t *testing.T, page, action string) []string {
	t.Helper()
	_, section, found := strings.Cut(page, "## `"+action+"`\n")
	require.True(t, found, action)
	section, _, _ = strings.Cut(section, "\n## ")
	blocks := strings.Split(section, "```json\n")[1:]
	require.Len(t, blocks, 2)
	return blocks
}
