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
			canvas := testCase.build(prFeedbackBuildRequest{Repository: "acme/app"})
			runner := findSpecNode(t, canvas, prFeedbackRunnerNodeID)

			bin := filepath.Join(t.TempDir(), "bin")
			require.NoError(t, os.Mkdir(bin, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(bin, "curl"), []byte("#!/bin/sh\nprintf '{}'\n"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(bin, "jq"), []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' \"$REMOTE_HEAD_FIXTURE\"\n"), 0o755))
			env := []string{
				"PATH=" + bin + ":" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
				"REPO=acme/app", "PR_NUMBER=7", "GITHUB_TOKEN=test", "PR_REVISION=" + base,
				"REMOTE_HEAD_FIXTURE=" + base,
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
			assert.Equal(t, strings.TrimSpace(runGit(t, work, "rev-parse", "HEAD")),
				strings.TrimSpace(runGit(t, remote, "rev-parse", "refs/heads/feedback")))
		})
	}
}

func TestSuperPlaneReviewFixPush(t *testing.T) {
	for _, tc := range []struct {
		name, scenario, report string
		mutates, pushes, fails bool
	}{
		{name: "only the verified finding is resolved", scenario: "retry", mutates: true, pushes: true},
		{name: "failed push", scenario: "reject", fails: true},
		{name: "stale before push", scenario: "stale", fails: true},
		{name: "superseded after push", scenario: "superseded", pushes: true},
		{name: "missing permission", scenario: "denied", pushes: true},
		{name: "ownership changed", scenario: "other-author", pushes: true},
		{name: "mutation denied", scenario: "mutation-denied", pushes: true, mutates: true},
		{name: "already resolved", scenario: "resolved", pushes: true},
		{name: "empty patch", scenario: "empty"},
		{name: "malformed report", report: "{}", pushes: true},
		{name: "missing verification", scenario: "unverified", pushes: true},
		{name: "human thread", report: "human", pushes: true},
		{name: "other bot thread", report: "other", pushes: true},
		{name: "unknown thread", report: "unknown", pushes: true},
		{name: "top-level finding", report: "roborev-aaaaaaaaaaaaaaaaaaaaaaaa", pushes: true},
		{name: "unchanged evidence path", scenario: "wrong-path", pushes: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testSuperPlaneReviewFixPush(t, tc.scenario, tc.report, tc.mutates, tc.pushes, tc.fails)
		})
	}
}

func testSuperPlaneReviewFixPush(t *testing.T, scenario, report string, mutates, pushes, fails bool) {
	t.Helper()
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
set -eu
thread() {
  local finding=0123456789abcdef01234567
  if [[ "$1" == declined ]]; then finding=abcdef0123456789abcdef01; fi
  jq -n --arg id "$1" --arg head "$REVIEW_SHA" --arg current "$(git -C "$REMOTE" rev-parse refs/heads/feedback)" \
    --arg finding "$finding" \
    --argjson own "$2" --argjson resolved "$3" --argjson outdated "$4" --argjson permission "$5" '
    {id:$id, isResolved:$resolved, isOutdated:$outdated, viewerCanResolve:$permission,
     pullRequest:{number:7, repository:{nameWithOwner:"acme/app"}, headRepository:{nameWithOwner:"acme/app"},
       state:"OPEN", isDraft:false, headRefName:"feedback", headRefOid:$current},
     comments:{nodes:[{id:("comment-" + $id), viewerDidAuthor:$own, path:"file", line:1, url:("https://github.com/acme/app/pull/7#" + $id),
     body:("<!-- superplane-reviewer:v1 finding=roborev-" + $finding + " priority=P1 head=" + $head + " -->\nreview root " + $id),
     pullRequestReview:{id:(if $id == "other" then "PRR_2" else "PRR_1" end)}}]}}'
}
case "$1 $2" in
  "api repos/acme/app/pulls/7")
    current=$(git -C "$REMOTE" rev-parse refs/heads/feedback)
    if [[ "$SCENARIO" == stale && -f review-ready ]]; then current=stale; fi
    printf '%s %s\n' "$current" "$PR_HEAD" ;;
  "api repos/acme/app/pulls/7/reviews/100")
    jq -n --arg head "$REVIEW_SHA" --arg batch "$REVIEW_BATCH" '{node_id:"PRR_1", state:"COMMENTED", commit_id:$head,
      body:("<!-- superplane-reviewer:v1 batch=" + $batch + " head=" + $head + " -->\n<!-- superplane-reviewer:v1 finding=roborev-aaaaaaaaaaaaaaaaaaaaaaaa priority=P1 head=" + $head + " -->")}' ;;
  "api graphql")
    args="$*"
    if [[ "$args" == *resolveReviewThread* ]]; then
      printf '%s\n' "$4" >> "$SUPERPLANE_TASK_DIR/mutations"
      [[ "$4" == id=fixed && "$(git -C "$REMOTE" rev-parse refs/heads/feedback)" != "$REVIEW_SHA" ]]
      [[ "$SCENARIO" != mutation-denied ]]
      printf '{"data":{"resolveReviewThread":{"thread":{"id":"fixed","isResolved":true}}}}\n'
    elif [[ "$args" == *--paginate* ]]; then
      { thread fixed true false false true; thread declined true false false true;
        thread human false false false true; thread other true false false true; } |
        jq -s '{data:{review:{viewerDidAuthor:true}, repository:{pullRequest:{reviewThreads:{nodes:.}}}}}'
    else
      own=true resolved=false permission=true
      case "$SCENARIO" in
        denied) permission=false ;;
        other-author) own=false ;;
        resolved) resolved=true ;;
      esac
      thread fixed "$own" "$resolved" true "$permission" | jq --arg scenario "$SCENARIO" '
        (if $scenario == "superseded" then .pullRequest.headRefOid = "superseded" else . end) | {data:{node:.}}'
    fi ;;
  "pr comment") cat >> "$SUPERPLANE_TASK_DIR/published" ;;
  *) exit 1 ;;
esac
`), 0o755))
	run := func(step, scenario string) error {
		cmd := exec.Command("bash", "-c", runnerStepCommand(t, runner, step))
		cmd.Dir = work
		cmd.Env = []string{
			"PATH=" + dir + ":" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"REPO=acme/app", "PR_NUMBER=7", "PR_HEAD=feedback", "GITHUB_TOKEN=test", "SUPERPLANE_TASK_DIR=" + dir,
			"REVIEW_ID=100", "REVIEW_BATCH=" + batch, "REVIEW_SHA=" + head, "REMOTE=" + remote, "SCENARIO=" + scenario,
		}
		output, err := cmd.CombinedOutput()
		t.Log(string(output))
		return err
	}
	require.NoError(t, run("Set Up DCO Signing", scenario))
	require.NoError(t, run("Read SuperPlane review", scenario))
	input, err := os.ReadFile(filepath.Join(dir, "review-findings"))
	require.NoError(t, err)
	require.Contains(t, string(input), "review root")
	require.Contains(t, string(input), "roborev-aaaaaaaaaaaaaaaaaaaaaaaa")
	require.NotContains(t, string(input), "review root human")
	require.NotContains(t, string(input), "review root other")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "review-completion.md"), []byte("Fixed one finding. The other needs review."), 0o644))
	if report != "{}" {
		verification := "Focused test passed"
		if scenario == "unverified" {
			verification = " "
		}
		fixed := func(id string) string {
			return `{"threadId":"` + id + `","status":"fixed","path":"README","patch":"Correct the behavior","verification":"` + verification + `"}`
		}
		entries := []string{fixed("fixed"), `{"threadId":"declined","status":"declined","reason":"Existing behavior is intentional"}`}
		if report != "" {
			entries = append(entries, fixed(report))
		}
		report = "[" + strings.Join(entries, ",") + "]"
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "review-dispositions.json"), []byte(report), 0o644))
	if scenario == "reject" {
		require.NoError(t, os.WriteFile(filepath.Join(remote, "hooks", "pre-receive"), []byte("#!/bin/sh\nexit 1\n"), 0o755))
	}
	if scenario != "empty" {
		name := "README"
		if scenario == "wrong-path" {
			name = "file"
		}
		require.NoError(t, os.WriteFile(filepath.Join(work, name), []byte("fixed\n"), 0o644))
	}
	if scenario == "stale" {
		require.NoError(t, os.WriteFile(filepath.Join(work, "review-ready"), nil, 0o644))
	}
	err = run("Commit and Push", scenario)
	if scenario == "retry" {
		require.Error(t, run("Commit and Push", scenario), "a repeated run must stop at the superseded review head")
	}
	if pushes {
		require.Equal(t, "1", strings.TrimSpace(runGit(t, remote, "rev-list", "--count", head+"..refs/heads/feedback")))
		message := runGit(t, remote, "log", "-1", "--format=%B", "refs/heads/feedback")
		require.Contains(t, message, "SuperPlane-Review-Batch: "+batch)
		require.Contains(t, message, "Signed-off-by:")
	} else {
		require.Equal(t, head, strings.TrimSpace(runGit(t, remote, "rev-parse", "refs/heads/feedback")))
	}
	if mutates {
		calls, readErr := os.ReadFile(filepath.Join(dir, "mutations"))
		require.NoError(t, readErr)
		require.Equal(t, "id=fixed\n", string(calls))
	} else {
		require.NoFileExists(t, filepath.Join(dir, "mutations"))
	}
	if fails {
		require.Error(t, err)
		require.NoFileExists(t, filepath.Join(dir, "published"))
		return
	}
	require.NoError(t, err)
	published, err := os.ReadFile(filepath.Join(dir, "published"))
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(published), "The other needs review."))
	if (!mutates && scenario != "resolved") || scenario == "mutation-denied" {
		require.Contains(t, string(published), "Review threads left open")
	} else {
		require.NotContains(t, string(published), "Review threads left open")
	}
}
