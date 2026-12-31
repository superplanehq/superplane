package factories

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/yaml"
)

func TestGitHubMergeConfidencePreparesPinnedSnapshot(t *testing.T) {
	const (
		reviewerPath = ".superplane/automations/review-pull-request.yaml"
		testPath     = "pkg/automationspec/review_automation_test.go"
		oldTest      = `for _, step := range document.Steps { require.NotEmpty(t, step.Bash) }`
		updatedTest  = `require.Len(t, document.Steps, 3)
require.Contains(t, document.Steps[0].Prompt, "start_review_collection")
require.Contains(t, document.Steps[1].Prompt, "start_review_verification")
require.Equal(t, "superplane task review publish", document.Steps[2].Bash)`
		reviewer = `apiVersion: v2
kind: Automation
name: Review pull request
publish_review_check: true
agent: {enable_reviewer: true}
triggers:
  - uses: pull_request_updated
  - uses: manual
    run_context: [task]
steps:
  - name: Collect findings
    prompt: Call start_review_collection.
  - name: Verify findings
    prompt: Call start_review_verification.
  - name: Publish review
    bash: superplane task review publish
`
	)
	app, err := materializeFactoryTemplate("risk-score", models.ProviderGitHub, factoryTemplateInput{
		installParams: map[string]string{"enabledChecks": "correctness"},
	})
	require.NoError(t, err)
	canvas, err := yaml.CanvasFromYAML([]byte(app.canvasYAML))
	require.NoError(t, err)
	var steps []runner.AgentStep
	decoder, err := runner.NewSpecDecoder(&steps)
	require.NoError(t, err)
	require.NoError(t, decoder.Decode(findYAMLNode(t, canvas, "assess-risk").Configuration["steps"]))
	commands, files := runner.BuildAgentTask(runner.AgentTaskInput{
		Steps: steps, PromptCommand: func(string, string) string { return "unused" },
	})
	var prepare string
	for _, command := range commands {
		if command.Kind == runner.LiveLogKindPrompt {
			break
		}
		if command.Name == "Prepare proposed merge" {
			prepare = command.Command
		}
	}
	require.NotEmpty(t, prepare, "the runner must prepare the merge before it starts any check")

	remote := bareRepository(t)
	setRemoteHead(t, remote, "main")
	work := t.TempDir()
	runGit(t, work, "clone", fileURL(remote), ".")
	commit := func(message, path, contents string) string {
		t.Helper()
		file := filepath.Join(work, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, []byte(contents), 0o600))
		runGit(t, work, "add", path)
		runGit(t, work, "commit", "-m", message)
		return strings.TrimSpace(runGit(t, work, "rev-parse", "HEAD"))
	}
	// As in #10482, the PR changes the reviewer while the target updates its test.
	commit("Bash reviewer", reviewerPath, "steps:\n  - bash: collect\n  - bash: verify\n  - bash: publish\n")
	ancestor := commit("Require Bash steps", testPath, oldTest)
	base := commit("Test the Prompt reviewer", testPath, updatedTest)
	runGit(t, work, "switch", "--detach", ancestor)
	head := commit("Activate the Prompt reviewer", reviewerPath, reviewer)
	runGit(t, work, "push", "origin", base+":refs/heads/main", head+":refs/pull/42/head")
	runGit(t, work, "switch", "--detach", base)
	conflict := commit("Change the same reviewer on the base", reviewerPath, "steps:\n  - bash: alternative\n")
	runGit(t, work, "push", "origin", conflict+":refs/heads/conflict")

	for _, tc := range []struct {
		name, target, liveHead, wantError string
		noChecks                          bool
	}{
		{name: "live target with an outdated PR", target: "main", liveHead: head},
		{name: "head moved", target: "main", liveHead: base, wantError: "head changed"},
		{name: "merge conflict", target: "conflict", liveHead: head, wantError: "conflicts"},
		{name: "missing target", target: "deleted", liveHead: head, wantError: "target tip"},
		{name: "no enabled checks", noChecks: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			repo := filepath.Join(dir, "repo")
			runGit(t, dir, "clone", "--no-tags", "--depth=1", fileURL(remote), "repo")
			runGit(t, repo, "fetch", "--depth=1", "origin", "refs/pull/42/head")
			runGit(t, repo, "checkout", "--detach", head)
			require.Equal(t, oldTest, runGit(t, repo, "show", "HEAD:"+testPath))

			// Deliberately serve the old base SHA in the PR metadata. The target ref owns its tip.
			response := fmt.Sprintf(`{"base":{"ref":%q,"sha":%q},"head":{"sha":%q}}`, tc.target, ancestor, tc.liveHead)
			gh := "#!/bin/bash\nset -eu\n[[ $# == 2 && $1 == api && ${2#/} == repos/acme/widgets/pulls/42 ]]\nprintf '%s\\n' '" + response + "'\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "gh"), []byte(gh), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "pr.diff"), []byte("Raw head diff"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "task_cwd"), []byte(dir), 0o600))
			for _, file := range files {
				name := filepath.Join(dir, file.Path)
				require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o755))
				contents := file.Content
				if strings.HasPrefix(file.Path, "steps/") {
					contents = strings.ReplaceAll(contents, "/tmp/", dir+"/")
				}
				require.NoError(t, os.WriteFile(name, []byte(contents), 0o600))
			}
			command := exec.CommandContext(t.Context(), "bash", "-c", prepare)
			command.Dir = dir
			command.Env = []string{"PATH=" + dir + ":" + filepath.Dir(gitBinary(t)) + ":/usr/bin:/bin", "HOME=" + dir,
				"GIT_CONFIG_NOSYSTEM=1", "REPO=acme/widgets", "PR_NUMBER=42", "PR_REVISION=" + head,
				"SUPERPLANE_TASK_DIR=" + dir, "SUPERPLANE_RESULT_FILE=" + filepath.Join(dir, "result.json")}
			if tc.noChecks {
				command.Env = append(command.Env, "SUPERPLANE_MERGE_CONFIDENCE_NO_CHECKS=1")
			}
			logs, err := command.CombinedOutput()
			require.Equal(t, head+"\trefs/pull/42/head\n", runGit(t, repo, "ls-remote", "origin", "refs/pull/42/head"))
			if tc.noChecks {
				require.NoError(t, err, string(logs))
				require.Equal(t, head+"\n", runGit(t, repo, "rev-parse", "HEAD"))
				require.NoFileExists(t, filepath.Join(dir, "merge-confidence.snapshot"))
				return
			}
			if tc.wantError != "" {
				require.Error(t, err)
				require.Contains(t, string(logs), tc.wantError)
				require.NoFileExists(t, filepath.Join(dir, "pr.diff"))
				return
			}

			require.NoError(t, err, string(logs))
			require.Contains(t, string(logs), base)
			require.Contains(t, string(logs), head)
			require.Equal(t, "HEAD\n", runGit(t, repo, "rev-parse", "--abbrev-ref", "HEAD"))
			require.Equal(t, base+" "+head+"\n", runGit(t, repo, "show", "-s", "--format=%P", "HEAD"))
			mergedTest, err := os.ReadFile(filepath.Join(repo, testPath))
			require.NoError(t, err)
			require.Equal(t, updatedTest, string(mergedTest))
			mergedReviewer, err := os.ReadFile(filepath.Join(repo, reviewerPath))
			require.NoError(t, err)
			document, err := automationspec.Parse(string(mergedReviewer))
			require.NoError(t, err)
			require.Len(t, document.Steps, 3)
			require.Contains(t, document.Steps[0].Prompt, "start_review_collection")
			require.Contains(t, document.Steps[1].Prompt, "start_review_verification")
			require.Equal(t, "superplane task review publish", document.Steps[2].Bash)
			diff, err := os.ReadFile(filepath.Join(dir, "pr.diff"))
			require.NoError(t, err)
			require.Contains(t, string(diff), reviewerPath)
			require.NotContains(t, string(diff), testPath, "the test was already updated on the target")
		})
	}
}
