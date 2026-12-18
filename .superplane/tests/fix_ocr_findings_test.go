// Run with make test PKG_TEST_PACKAGES=./.superplane/tests.
package factorytest

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/expr-lang/expr"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestFixOCRFindings(t *testing.T) {
	source, err := os.ReadFile("../automations/fix-ocr-findings.yaml")
	require.NoError(t, err)
	var automation struct {
		Steps []struct {
			Name       string
			JavaScript string
		}
	}
	require.NoError(t, yaml.Unmarshal(source, &automation))

	for _, tc := range []struct {
		name     string
		stale    bool
		resolved bool
		move     string
	}{
		{name: "publishes a fix for an open finding"},
		{name: "skips a review for an older commit", stale: true},
		{name: "skips a resolved finding", resolved: true},
		{name: "preserves a concurrent push", move: "advance"},
		{name: "preserves a concurrent rewind", move: "rewind"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("SUPERPLANE_TASK_DIR", dir)
			t.Setenv("REPO", "superplanehq/superplane")
			t.Setenv("PR_NUMBER", "42")
			t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("GIT_AUTHOR_NAME", "OCR test")
			t.Setenv("GIT_AUTHOR_EMAIL", "ocr@example.test")
			t.Setenv("GIT_COMMITTER_NAME", "OCR test")
			t.Setenv("GIT_COMMITTER_EMAIL", "ocr@example.test")
			t.Setenv("LC_ALL", "C")
			gitPath, err := exec.LookPath("git")
			require.NoError(t, err)
			t.Setenv("OCR_TEST_REAL_GIT", gitPath)

			origin := filepath.Join(dir, "origin")
			runCommand(t, dir, gitPath, "init", "--initial-branch=topic", origin)
			runCommand(t, origin, gitPath, "commit", "--allow-empty", "-m", "Base")
			base := runCommand(t, origin, gitPath, "rev-parse", "HEAD")
			writeFixture(t, origin, "app.txt", "regression\n", 0o644)
			runCommand(t, origin, gitPath, "add", "app.txt")
			runCommand(t, origin, gitPath, "commit", "-m", "Reviewed commit")
			head := runCommand(t, origin, gitPath, "rev-parse", "HEAD")
			runCommand(t, origin, gitPath, "update-ref", "refs/pull/42/head", head)
			runCommand(t, origin, gitPath, "commit", "--allow-empty", "-m", "Concurrent push")
			advanced := runCommand(t, origin, gitPath, "rev-parse", "HEAD")
			runCommand(t, origin, gitPath, "checkout", "--detach", head)
			runCommand(t, origin, gitPath, "update-ref", "refs/heads/topic", head)
			runCommand(t, dir, gitPath, "clone", "--branch", "topic", origin, "repo")

			t.Setenv("OCR_TEST_ORIGIN", origin)
			t.Setenv("OCR_TEST_HEAD", head)
			t.Setenv("OCR_TEST_REVIEWED", head)
			if tc.stale {
				t.Setenv("OCR_TEST_REVIEWED", base)
			}
			t.Setenv("OCR_TEST_RESOLVED", "false")
			if tc.resolved {
				t.Setenv("OCR_TEST_RESOLVED", "true")
			}
			t.Setenv("OCR_TEST_MOVE_TO", "")
			switch tc.move {
			case "advance":
				t.Setenv("OCR_TEST_MOVE_TO", advanced)
			case "rewind":
				t.Setenv("OCR_TEST_MOVE_TO", base)
			}

			writeFixture(t, dir, "bin/gh", fakeGitHub, 0o755)
			writeFixture(t, dir, "bin/git", gitWithOptionalRace, 0o755)
			writeFixture(t, dir, "node_modules/@superplane/sdk/index.js", "module.exports = {};\n", 0o644)
			t.Setenv("PATH", filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
			for _, step := range automation.Steps {
				if step.JavaScript != "" {
					script := renderManualStep(t, step.JavaScript, head)
					writeFixture(t, dir, step.Name+".mjs", script, 0o644)
				}
			}

			runCommand(t, dir, "node", "Prepare one fix pass.mjs")
			request, err := os.ReadFile(filepath.Join(dir, "ocr-fix.json"))
			if tc.stale || tc.resolved {
				require.ErrorIs(t, err, os.ErrNotExist)
				runCommand(t, dir, "node", "Publish the fix.mjs")
				require.Equal(t, head, runCommand(t, origin, gitPath, "rev-parse", "refs/heads/topic"))
				return
			}
			require.NoError(t, err)
			var approved struct {
				Head     string
				Findings []struct {
					Path string
				}
			}
			require.NoError(t, json.Unmarshal(request, &approved))
			require.Equal(t, head, approved.Head)
			require.Len(t, approved.Findings, 1)
			require.Equal(t, "app.txt", approved.Findings[0].Path)

			writeFixture(t, dir, "repo/app.txt", "fixed\n", 0o644)
			runCommand(t, dir, "node", "Publish the fix.mjs")
			published := runCommand(t, origin, gitPath, "rev-parse", "refs/heads/topic")
			if expected := os.Getenv("OCR_TEST_MOVE_TO"); expected != "" {
				require.Equal(t, expected, published)
				return
			}
			require.Equal(t, head, runCommand(t, origin, gitPath, "rev-parse", published+"^"))
			require.Equal(t, "fixed", runCommand(t, origin, gitPath, "show", published+":app.txt"))
			require.Contains(t, runCommand(t, origin, gitPath, "log", "-1", "--format=%B", published), "Signed-off-by: OCR test <ocr@example.test>")
		})
	}
}

func renderManualStep(t *testing.T, source, head string) string {
	t.Helper()
	return regexp.MustCompile(`\{\{\s*(.*?)\s*\}\}`).ReplaceAllStringFunc(source, func(template string) string {
		code := strings.TrimSpace(template[2 : len(template)-2])
		root := map[string]any{
			"type": "factory.customAutomation",
			"data": map[string]any{"pull_request": map[string]any{"head": map[string]any{"sha": head}}},
		}
		program, err := expr.Compile(code,
			expr.Function("root", func(...any) (any, error) { return root, nil }),
			expr.Function("toJSON", func(params ...any) (any, error) {
				data, err := json.Marshal(params[0])
				return string(data), err
			}),
		)
		require.NoError(t, err)
		value, err := expr.Run(program, nil)
		require.NoError(t, err)
		result, ok := value.(string)
		require.True(t, ok)
		return result
	})
}

func runCommand(t *testing.T, dir, file string, args ...string) string {
	t.Helper()
	command := exec.Command(file, args...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s %v\n%s", file, args, output)
	return strings.TrimSpace(string(output))
}

func writeFixture(t *testing.T, dir, name, data string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(data), mode))
}

const fakeGitHub = `#!/usr/bin/env node
const args = process.argv.slice(2);
const {REPO, OCR_TEST_HEAD, OCR_TEST_REVIEWED, OCR_TEST_RESOLVED} = process.env;
const repo = {full_name: REPO, default_branch: "main"};
const graphql = pullRequest => [{data: {repository: {pullRequest}}}];
const head = {sha: OCR_TEST_HEAD, repo, ref: "topic"};
const base = {repo, ref: "main"};
let response;
if (args[1] === "repos/" + REPO + "/pulls/42") {
  response = {state: "open", draft: false, head, base};
} else if (args[1] === "repos/" + REPO + "/commits/" + OCR_TEST_HEAD + "/status") {
  response = [{statuses: [{context: "superplane/code-review", state: "success"}]}];
} else if (args[1] === "graphql" && args.some(arg => arg.includes("reviewThreads("))) {
  const finding = {
    viewerDidAuthor: true, databaseId: 99, path: "app.txt", line: 1,
    body: "Regression\n<!-- ocr-finding severity=high category=bug commit=" + OCR_TEST_REVIEWED + " -->",
  };
  response = graphql({reviewThreads: {nodes: [
    {isResolved: OCR_TEST_RESOLVED === "true", comments: {nodes: [finding]}},
  ]}});
} else if (args[1] === "graphql" && args.some(arg => arg.includes("comments("))) {
  const body = "<!-- open-code-review head=" + OCR_TEST_REVIEWED + " severity=high -->\n" +
    "- **HIGH** [app.txt:1](https://github.com/" + REPO + "/pull/42#discussion_r99) — Regression";
  response = graphql({comments: {nodes: [{viewerDidAuthor: true, isMinimized: false, body}]}});
} else {
  throw new Error("Unexpected GitHub request: " + args.join(" "));
}
console.log(JSON.stringify(response));
`

const gitWithOptionalRace = `#!/bin/sh
set -eu
if [ "$*" = "remote get-url origin" ]; then
  echo "https://github.com/$REPO.git"
  exit
fi
if [ "$*" = "remote set-url --push origin https://github.com/$REPO.git" ]; then
  exec "$OCR_TEST_REAL_GIT" remote set-url --push origin "$OCR_TEST_ORIGIN"
fi
if [ "$1" = push ] && [ -n "$OCR_TEST_MOVE_TO" ]; then
  "$OCR_TEST_REAL_GIT" -C "$OCR_TEST_ORIGIN" update-ref refs/heads/topic "$OCR_TEST_MOVE_TO"
fi
exec "$OCR_TEST_REAL_GIT" "$@"
`
