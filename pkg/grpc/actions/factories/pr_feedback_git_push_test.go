package factories

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	agentrunner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/yaml"
)

func TestGitHubFeedbackPushAndResult(t *testing.T) {
	cases := []struct {
		name      string
		build     func(prFeedbackBuildRequest) *yaml.Canvas
		noChanges bool
		reject    bool
	}{
		{name: "discussion", build: buildDiscussionPRFeedbackCanvas},
		{name: "discussion without changes", build: buildDiscussionPRFeedbackCanvas, noChanges: true},
		{name: "discussion with rejected push", build: buildDiscussionPRFeedbackCanvas, reject: true},
		{name: "checks", build: buildChecksPRFeedbackCanvas},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			remote := bareRepository(t)
			commitRemoteBranch(t, remote, "feedback")
			work := t.TempDir()
			runGit(t, work, "clone", "--branch", "feedback", fileURL(remote), ".")
			base := strings.TrimSpace(runGit(t, work, "rev-parse", "HEAD"))
			publishCheck := testCase.name != "checks"
			canvas := testCase.build(prFeedbackBuildRequest{Repository: "acme/app", PublishCheck: publishCheck})
			runner := findSpecNode(t, canvas, prFeedbackRunnerNodeID)

			taskDir := t.TempDir()
			bin := filepath.Join(taskDir, "bin")
			require.NoError(t, os.Mkdir(bin, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(bin, "curl"), []byte("#!/bin/sh\nprintf '{}'\n"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(bin, "jq"), []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' \"$REMOTE_HEAD_FIXTURE\"\n"), 0o755))
			resultFile := filepath.Join(taskDir, "result.json")
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "llm_usage.js"), nil, 0o644))
			env := []string{
				"PATH=" + bin + ":" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
				"REPO=acme/app", "PR_NUMBER=7", "GITHUB_TOKEN=test", "PR_REVISION=" + base,
				"REMOTE_HEAD_FIXTURE=" + base,
				"SUPERPLANE_RESULT_FILE=" + resultFile,
				"SUPERPLANE_TASK_DIR=" + taskDir,
			}
			setup := exec.Command("bash", "-c", runnerStepCommand(t, runner, "Set Up DCO Signing"))
			setup.Dir, setup.Env = work, env
			output, err := setup.CombinedOutput()
			require.NoError(t, err, "%s", output)

			if !testCase.noChanges {
				require.NoError(t, os.WriteFile(filepath.Join(work, "README"), []byte("signed\n"), 0o644))
				commit := exec.Command(gitBinary(t), "commit", "-am", "fix: address feedback")
				commit.Dir, commit.Env = work, env
				output, err = commit.CombinedOutput()
				require.NoError(t, err, "%s", output)
			}
			assert.Empty(t, strings.TrimSpace(runGit(t, work, "status", "--porcelain")))
			if testCase.reject {
				require.NoError(t, os.WriteFile(filepath.Join(remote, "hooks", "pre-receive"), []byte("#!/bin/sh\nexit 1\n"), 0o755))
			}

			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "push.sh"), []byte(runnerStepCommand(t, runner, "Commit and Push")), 0o644))
			push := exec.Command("bash", "-c", agentrunner.WrapAgentStepCommand(`source "$SUPERPLANE_TASK_DIR/push.sh"`))
			push.Dir, push.Env = work, env
			output, err = push.CombinedOutput()
			if testCase.reject {
				require.Error(t, err, "%s", output)
				require.Contains(t, string(output), "pre-receive hook declined")
				require.NoFileExists(t, resultFile)
				require.Equal(t, base, strings.TrimSpace(runGit(t, remote, "rev-parse", "refs/heads/feedback")))
				return
			}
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
	for _, tc := range []struct {
		name, scenario string
		pushes, fails  bool
	}{
		{name: "partial fix leaves same-file findings open", scenario: "partial", pushes: true},
		{name: "retry cannot publish again", scenario: "retry", pushes: true},
		{name: "follow-up after nine fixes", scenario: "ninth", pushes: true},
		{name: "stop after ten fixes", scenario: "limit", fails: true},
		{name: "failed push", scenario: "reject", fails: true},
		{name: "stale before push", scenario: "stale", fails: true},
		{name: "empty patch", scenario: "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testSuperPlaneReviewFixPush(t, tc.scenario, tc.pushes, tc.fails)
		})
	}
}

func testSuperPlaneReviewFixPush(t *testing.T, scenario string, pushes, fails bool) {
	t.Helper()
	remote := bareRepository(t)
	commitRemoteBranch(t, remote, "feedback")
	work := t.TempDir()
	runGit(t, work, "clone", "--branch", "feedback", fileURL(remote), ".")
	if scenario == "partial" {
		require.NoError(t, os.WriteFile(filepath.Join(work, "README"), []byte("broken\nstill broken\n"), 0o644))
		runGit(t, work, "commit", "-am", "seed two findings")
		runGit(t, work, "push", "origin", "feedback")
	}
	batch := strings.Repeat("a", 64)
	if scenario == "ninth" || scenario == "limit" {
		count := 9
		if scenario == "limit" {
			count++
		}
		for range count {
			runGit(t, work, "commit", "--allow-empty", "-m", "fix: Address review", "-m", "SuperPlane-Review-Batch: "+batch)
		}
		runGit(t, work, "push", "origin", "feedback")
		work = t.TempDir()
		runGit(t, work, "clone", "--depth", "1", "--branch", "feedback", fileURL(remote), ".")
	}
	head := strings.TrimSpace(runGit(t, work, "rev-parse", "HEAD"))
	canvas := buildDiscussionPRFeedbackCanvas(prFeedbackBuildRequest{Repository: "acme/app", FixSuperPlaneReviews: true, PublishCheck: true})
	runner := findSpecNode(t, canvas, prFeedbackReviewRunnerNodeID)
	dir := t.TempDir()
	resultFile := filepath.Join(dir, "result.json")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "llm_usage.js"), nil, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gh"), []byte(`#!/bin/bash
set -eu
thread() {
  local finding=0123456789abcdef01234567 line=1 review=PRR_1 head="$REVIEW_SHA"
  case "$1" in
    unfixed) finding=abcdef0123456789abcdef02; line=2 ;;
    earlier|human|resolved) finding=bbbbbbbbbbbbbbbbbbbbbbbb; review=PRR_2; head=1234567890abcdef1234567890abcdef12345678 ;;
    other) finding=cccccccccccccccccccccccc; review=PRR_2 ;;
    outdated) finding=dddddddddddddddddddddddd ;;
  esac
  jq -n --arg id "$1" --arg head "$head" --arg review "$review" --arg current "$(git -C "$REMOTE" rev-parse refs/heads/feedback)" \
    --arg finding "$finding" --argjson line "$line" \
    --argjson own "$2" --argjson resolved "$3" --argjson outdated "$4" --argjson permission "$5" '
    {id:$id, isResolved:$resolved, isOutdated:$outdated, viewerCanResolve:$permission,
     pullRequest:{number:7, repository:{nameWithOwner:"acme/app"}, headRepository:{nameWithOwner:"acme/app"},
       state:"OPEN", isDraft:false, headRefName:"feedback", headRefOid:$current},
     comments:{nodes:[{id:("comment-" + $id), viewerDidAuthor:$own, path:"README", line:$line, url:("https://github.com/acme/app/pull/7#" + $id),
     body:("<!-- superplane-reviewer:v1 finding=roborev-" + $finding + " priority=P1 head=" + $head + " -->\nreview root " + $id),
      pullRequestReview:{id:$review}}]}}'
}
case "$1 $2" in
  "api repos/acme/app/pulls/7")
    current=$(git -C "$REMOTE" rev-parse refs/heads/feedback)
    if [[ "$SCENARIO" == stale && -f review-ready ]]; then current=stale; fi
    printf '%s %s\n' "$current" "$PR_HEAD" ;;
  "api repos/acme/app/pulls/7/reviews/100")
    jq -n --arg head "$REVIEW_SHA" --arg batch "$REVIEW_BATCH" '{node_id:"PRR_1", state:"COMMENTED", commit_id:$head,
      body:(["<!-- superplane-reviewer:v1 batch=" + $batch + " head=" + $head + " -->",
        ( ["0123456789abcdef01234567", "abcdef0123456789abcdef02", "bbbbbbbbbbbbbbbbbbbbbbbb", "dddddddddddddddddddddddd"][]
          | "<!-- superplane-reviewer:v1 result=roborev-" + . + " priority=P1 area=correctness -->" ),
        "<!-- superplane-reviewer:v1 finding=roborev-aaaaaaaaaaaaaaaaaaaaaaaa priority=P1 head=" + $head + " -->"] | join("\n"))}' ;;
  "api graphql")
    args="$*"
    if [[ "$args" == *resolveReviewThread* ]]; then
      printf '%s\n' "$4" >> "$SUPERPLANE_TASK_DIR/mutations"
      [[ "$(git -C "$REMOTE" rev-parse refs/heads/feedback)" != "$REVIEW_SHA" ]]
      jq -n --arg id "${4#id=}" '{data:{resolveReviewThread:{thread:{id:$id,isResolved:true}}}}'
    elif [[ "$args" == *--paginate* ]]; then
      fixed_outdated=false
      if [[ "$(git -C "$REMOTE" rev-parse refs/heads/feedback)" != "$REVIEW_SHA" ]]; then fixed_outdated=true; fi
      { thread fixed true false "$fixed_outdated" true;
        if [[ "$SCENARIO" == partial ]]; then thread unfixed true false false true; fi
        thread resolved true true false true; thread outdated true false true true;
        thread earlier true false false true; thread human false false false true; thread other true false false true; } |
        jq -s '{data:{review:{viewerDidAuthor:true}, repository:{pullRequest:{reviewThreads:{nodes:.}}}}}'
    else
      thread "${4#id=}" true false true true | jq '{data:{node:.}}'
    fi ;;
  "pr comment") cat >> "$SUPERPLANE_TASK_DIR/published" ;;
  *) exit 1 ;;
esac
`), 0o755))
	run := func(step, scenario string) error {
		command := runnerStepCommand(t, runner, step)
		if step == "Commit and Push" {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "push.sh"), []byte(command), 0o644))
			command = agentrunner.WrapAgentStepCommand(`source "$SUPERPLANE_TASK_DIR/push.sh"`)
		}
		cmd := exec.Command("bash", "-c", command)
		cmd.Dir = work
		cmd.Env = []string{
			"PATH=" + dir + ":" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"REPO=acme/app", "PR_NUMBER=7", "PR_HEAD=feedback", "GITHUB_TOKEN=test", "SUPERPLANE_TASK_DIR=" + dir,
			"REVIEW_ID=100", "REVIEW_BATCH=" + batch, "REVIEW_SHA=" + head, "REMOTE=" + remote, "SCENARIO=" + scenario,
			"SUPERPLANE_RESULT_FILE=" + resultFile,
		}
		output, err := cmd.CombinedOutput()
		t.Log(string(output))
		return err
	}
	require.NoError(t, run("Set Up DCO Signing", scenario))
	if scenario == "limit" {
		require.Error(t, run("Read SuperPlane review", scenario))
		require.NoFileExists(t, filepath.Join(dir, "review-findings"))
		return
	}
	require.NoError(t, run("Read SuperPlane review", scenario))
	input, err := os.ReadFile(filepath.Join(dir, "review-findings"))
	require.NoError(t, err)
	require.Contains(t, string(input), "review root fixed")
	require.Contains(t, string(input), "roborev-aaaaaaaaaaaaaaaaaaaaaaaa")
	require.NotContains(t, string(input), "review root earlier")
	require.NotContains(t, string(input), "review root human")
	require.NotContains(t, string(input), "review root other")
	require.NotContains(t, string(input), "review root resolved")
	require.NotContains(t, string(input), "review root outdated")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "review-completion.md"), []byte("Fixed one finding. The other needs review."), 0o644))
	if scenario == "partial" {
		require.Contains(t, string(input), "review root unfixed")
		// A legacy report can claim both findings are fixed even though only line 1 changes.
		report := `[
  {"threadId":"fixed","status":"fixed","path":"README","patch":"Correct line 1","verification":"Focused test passed"},
  {"threadId":"unfixed","status":"fixed","path":"README","patch":"Correct line 2","verification":"Focused test passed"}
]`
		require.NoError(t, os.WriteFile(filepath.Join(dir, "review-dispositions.json"), []byte(report), 0o644))
	}
	if scenario == "reject" {
		require.NoError(t, os.WriteFile(filepath.Join(remote, "hooks", "pre-receive"), []byte("#!/bin/sh\nexit 1\n"), 0o755))
	}
	if scenario != "empty" {
		contents := "fixed\n"
		if scenario == "partial" {
			contents += "still broken\n"
		}
		require.NoError(t, os.WriteFile(filepath.Join(work, "README"), []byte(contents), 0o644))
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
	require.NoFileExists(t, filepath.Join(dir, "mutations"))
	if fails {
		require.Error(t, err)
		require.NoFileExists(t, filepath.Join(dir, "published"))
		require.NoFileExists(t, resultFile)
		return
	}
	require.NoError(t, err)
	result, err := os.ReadFile(resultFile)
	require.NoError(t, err)
	remoteHead := strings.TrimSpace(runGit(t, remote, "rev-parse", "refs/heads/feedback"))
	require.JSONEq(t, `{"feedbackStart":"`+head+`","feedbackHead":"`+remoteHead+`"}`, string(result))
	published, err := os.ReadFile(filepath.Join(dir, "published"))
	require.NoError(t, err)
	require.Contains(t, string(published), "Fixed one finding. The other needs review.")
	if scenario == "partial" {
		require.Contains(t, string(published), "[roborev-0123456789abcdef01234567](https://github.com/acme/app/pull/7#fixed)")
		require.Contains(t, string(published), "[roborev-abcdef0123456789abcdef02](https://github.com/acme/app/pull/7#unfixed)")
		require.Contains(t, string(published), "[roborev-bbbbbbbbbbbbbbbbbbbbbbbb](https://github.com/acme/app/pull/7#earlier)")
		for _, excluded := range []string{"#resolved", "#human", "#other"} {
			require.NotContains(t, string(published), excluded)
		}
	}
}
