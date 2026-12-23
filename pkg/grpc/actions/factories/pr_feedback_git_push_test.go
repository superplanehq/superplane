package factories

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/yaml"
)

func TestGitHubFeedbackPushesSignedCommitWithCleanWorkingTree(t *testing.T) {
	cases := []struct {
		name  string
		build func(prFeedbackBuildRequest) *yaml.Canvas
	}{
		{name: "discussion", build: buildDiscussionPRFeedbackCanvas},
		{name: "checks", build: buildChecksPRFeedbackCanvas},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			remote := bareRepository(t)
			commitRemoteBranch(t, remote, "feedback")
			work := t.TempDir()
			runGit(t, work, "clone", "--branch", "feedback", fileURL(remote), ".")
			base := strings.TrimSpace(runGit(t, work, "rev-parse", "HEAD"))
			publishCheck := testCase.name == "discussion"
			canvas := testCase.build(prFeedbackBuildRequest{Repository: "acme/app", PublishCheck: publishCheck})
			runner := findSpecNode(t, canvas, prFeedbackRunnerNodeID)

			bin := filepath.Join(t.TempDir(), "bin")
			require.NoError(t, os.Mkdir(bin, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(bin, "curl"), []byte("#!/bin/sh\nprintf '{}'\n"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(bin, "jq"), []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' \"$REMOTE_HEAD_FIXTURE\"\n"), 0o755))
			resultFile := filepath.Join(t.TempDir(), "result.json")
			env := []string{
				"PATH=" + bin + ":" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
				"REPO=acme/app", "PR_NUMBER=7", "GITHUB_TOKEN=test", "PR_REVISION=" + base,
				"REMOTE_HEAD_FIXTURE=" + base,
				"SUPERPLANE_RESULT_FILE=" + resultFile,
			}
			setup := exec.Command("bash", "-c", runnerStepCommand(t, runner, "Set Up DCO Signing"))
			setup.Dir, setup.Env = work, env
			output, err := setup.CombinedOutput()
			require.NoError(t, err, "%s", output)

			require.NoError(t, os.WriteFile(filepath.Join(work, "README"), []byte("signed\n"), 0o644))
			commit := exec.Command(gitBinary(t), "commit", "-am", "fix: address feedback")
			commit.Dir, commit.Env = work, env
			output, err = commit.CombinedOutput()
			require.NoError(t, err, "%s", output)
			assert.Empty(t, strings.TrimSpace(runGit(t, work, "status", "--porcelain")))

			push := exec.Command("bash", "-c", runnerStepCommand(t, runner, "Commit and Push"))
			push.Dir, push.Env = work, env
			output, err = push.CombinedOutput()
			require.NoError(t, err, "%s", output)
			head := strings.TrimSpace(runGit(t, work, "rev-parse", "HEAD"))
			assert.Equal(t, head,
				strings.TrimSpace(runGit(t, remote, "rev-parse", "refs/heads/feedback")))
			if publishCheck {
				result, err := os.ReadFile(resultFile)
				require.NoError(t, err)
				assert.JSONEq(t, `{"feedbackStart":"`+base+`","feedbackHead":"`+head+`"}`, string(result))
			}
		})
	}
}

func TestSuperPlaneReviewFixPush(t *testing.T) {
	remote := bareRepository(t)
	commitRemoteBranch(t, remote, "feedback")
	work := t.TempDir()
	runGit(t, work, "clone", "--branch", "feedback", fileURL(remote), ".")
	head := strings.TrimSpace(runGit(t, work, "rev-parse", "HEAD"))
	batch := strings.Repeat("a", 64)
	canvas := buildDiscussionPRFeedbackCanvas(prFeedbackBuildRequest{Repository: "acme/app", FixSuperPlaneReviews: true})
	runner := findSpecNode(t, canvas, prFeedbackReviewRunnerNodeID)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gh"), []byte(`#!/bin/bash
case "$1 $2" in
  "api repos/acme/app/pulls/7") printf '%s %s\n' "$REMOTE_SHA" "$PR_HEAD" ;;
  "api repos/acme/app/pulls/7/reviews/100") printf 'PRR_1\n<!-- superplane-reviewer:v1 batch=%s head=%s -->\n' "$REVIEW_BATCH" "$REVIEW_SHA" ;;
  "api graphql") printf 'file\n1\nreview root\n' ;;
  "pr comment") cat "$SUPERPLANE_TASK_DIR/review-completion.md" >> "$SUPERPLANE_TASK_DIR/published" ;;
  *) exit 1 ;;
esac
`), 0o755))
	run := func(step, remoteSHA string) error {
		cmd := exec.Command("bash", "-c", runnerStepCommand(t, runner, step))
		cmd.Dir = work
		cmd.Env = []string{
			"PATH=" + dir + ":" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"REPO=acme/app", "PR_NUMBER=7", "PR_HEAD=feedback", "GITHUB_TOKEN=test", "SUPERPLANE_TASK_DIR=" + dir,
			"REVIEW_ID=100", "REVIEW_BATCH=" + batch, "REVIEW_SHA=" + head, "REMOTE_SHA=" + remoteSHA,
		}
		output, err := cmd.CombinedOutput()
		t.Log(string(output))
		return err
	}
	require.NoError(t, run("Set Up DCO Signing", head))
	require.NoError(t, run("Read SuperPlane review", head))
	input, err := os.ReadFile(filepath.Join(dir, "review-findings"))
	require.NoError(t, err)
	require.Contains(t, string(input), "review root")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "review-completion.md"), []byte("Fixed both findings."), 0o644))
	for _, name := range []string{"README", "file"} {
		require.NoError(t, os.WriteFile(filepath.Join(work, name), []byte("fixed\n"), 0o644))
	}

	require.Error(t, run("Commit and Push", strings.Repeat("b", 40)))
	require.NoFileExists(t, filepath.Join(dir, "published"))
	require.NoError(t, run("Commit and Push", head))
	require.Equal(t, "1", strings.TrimSpace(runGit(t, remote, "rev-list", "--count", head+"..refs/heads/feedback")))
	message := runGit(t, remote, "log", "-1", "--format=%B", "refs/heads/feedback")
	require.Contains(t, message, "SuperPlane-Review-Batch: "+batch)
	require.Contains(t, message, "Signed-off-by:")
	published, err := os.ReadFile(filepath.Join(dir, "published"))
	require.NoError(t, err)
	require.Equal(t, "Fixed both findings.", string(published))
}
