package factories

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/expr-lang/expr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	agentrunner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/yaml"
)

func TestGitHubFeedbackPushAndResult(t *testing.T) {
	request := map[string]any{"body": "@team fix this", "user": map[string]any{"login": "alex", "type": "User"}}
	issue := map[string]any{"comment": request}
	thread := map[string]any{"comment": map[string]any{
		"body": "@team can you fix it?", "user": request["user"], "in_reply_to_id": 32, "id": 42, "path": "main.go",
	}}
	inline := map[string]any{"id": 24, "body": "@TEAM fix", "user": request["user"], "html_url": "https://github.com/acme/app/pull/7#discussion_r24"}
	review := map[string]any{
		"review":         map[string]any{"body": "", "user": request["user"], "html_url": "https://github.com/acme/app/pull/7#pullrequestreview-7"},
		"review_comment": inline,
		"review_comments": []any{
			map[string]any{"id": 99, "body": "nit"},
			inline,
		},
	}
	cases := []struct {
		name                                     string
		build                                    func(prFeedbackBuildRequest) *yaml.Canvas
		mention, noChanges, reject, replyFailure bool
		misplacedReply, trackedReply             bool
		event                                    map[string]any
		reply, destination, configuredMention    string
	}{
		{name: "discussion", event: issue, reply: "Fixed the timeout.", destination: "issues/7/comments"},
		{name: "reply failed after push", event: issue, reply: "Fixed.", destination: "issues/7/comments", replyFailure: true},
		{name: "answer failed", event: issue, reply: "No change.", destination: "issues/7/comments", replyFailure: true, noChanges: true},
		{name: "thread reply", event: thread, reply: "Which timeout should apply?", destination: "pulls/7/comments/32/replies", noChanges: true},
		{name: "team mention", configuredMention: "@acme/reviewers", event: map[string]any{"comment": map[string]any{
			"body": "@Acme/Reviewers can you check?", "user": request["user"], "path": "main.go", "id": 24,
		}}, reply: "Checked.", destination: "pulls/7/comments/24/replies"},
		{name: "team is not the configured user", event: map[string]any{"comment": map[string]any{
			"body": "@team/reviewers fix", "user": request["user"],
		}}, reply: "No change."},
		{name: "different mention", event: map[string]any{"comment": map[string]any{
			"body": "@team-other", "user": request["user"],
		}}, reply: "No change."},
		{name: "bot", event: map[string]any{"comment": map[string]any{
			"body": "@team fix", "user": map[string]any{"login": "robot", "type": "Bot"},
		}}, reply: "No change."},
		{name: "review", event: map[string]any{"review": request}, reply: "Fixed.", destination: "issues/7/comments"},
		{name: "review body takes precedence", event: map[string]any{"review": request, "review_comments": review["review_comments"]}, reply: "Fixed.", destination: "issues/7/comments"},
		{name: "edit a tracked reply file", event: review, trackedReply: true, reply: "Updated the file.", destination: "pulls/7/comments/24/replies"},
		{name: "answer written in checkout", event: review, reply: "Use curl.", destination: "pulls/7/comments/24/replies", noChanges: true, misplacedReply: true},
		{name: "inline review mention", event: review, reply: "Fixed.", destination: "pulls/7/comments/24/replies"},
		{name: "summary", event: issue, reply: "### Review findings\nMore findings."},
		{name: "secret in reply", event: issue, reply: "Token: fixture-secret-key"},
		{name: "another user", event: issue, reply: "Ask @someone."},
		{name: "long reply", event: issue, reply: strings.Repeat("x", 281)},
		{name: "explicit review mention bypasses automatic budget", mention: true, event: review, reply: "Fixed.", destination: "pulls/7/comments/24/replies"},
		{name: "discussion without changes", noChanges: true},
		{name: "discussion with rejected push", reject: true, event: issue, reply: "Fixed."},
		{name: "checks", build: buildChecksPRFeedbackCanvas},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			remote := bareRepository(t)
			commitRemoteBranch(t, remote, "feedback")
			work := t.TempDir()
			runGit(t, work, "clone", "--branch", "feedback", fileURL(remote), ".")
			if testCase.trackedReply {
				require.NoError(t, os.WriteFile(filepath.Join(work, "feedback-reply.txt"), []byte("Existing file."), 0600))
				runGit(t, work, "add", "feedback-reply.txt")
				runGit(t, work, "commit", "-s", "-m", "Track an existing file")
				runGit(t, work, "push", "origin", "HEAD")
			}
			base := strings.TrimSpace(runGit(t, work, "rev-parse", "HEAD"))
			publishCheck := testCase.name != "checks"
			build := testCase.build
			if build == nil {
				build = buildDiscussionPRFeedbackCanvas
			}
			mention := testCase.configuredMention
			if mention == "" {
				mention = "@team"
			}
			canvas := build(prFeedbackBuildRequest{Repository: "acme/app", Mention: mention, PublishCheck: publishCheck, FixSuperPlaneReviews: testCase.mention})
			runnerID := prFeedbackRunnerNodeID
			if testCase.mention {
				runnerID = prFeedbackReviewRunnerNodeID
			}
			runner := findSpecNode(t, canvas, runnerID)

			taskDir := t.TempDir()
			bin := filepath.Join(taskDir, "bin")
			require.NoError(t, os.Mkdir(bin, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(bin, "curl"), []byte("#!/bin/sh\nprintf '{}'\n"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(bin, "jq"), []byte("#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' \"$REMOTE_HEAD_FIXTURE\"\n"), 0o755))
			sent := filepath.Join(taskDir, "sent")
			require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte(`#!/bin/bash
printf '%s\n' "$*" >> "$SUPERPLANE_TASK_DIR/sent"
[[ -z "${FAIL_REPLY:-}" ]]
`), 0755))
			for _, file := range []agentrunner.TaskFile{agentrunner.ActivityStreamTaskFile(), agentrunner.RunnerCredentialFile()} {
				require.NoError(t, os.WriteFile(filepath.Join(taskDir, file.Path), []byte(file.Content), 0600))
			}
			if testCase.reply != "" && !testCase.misplacedReply {
				require.NoError(t, os.WriteFile(filepath.Join(taskDir, "feedback-reply.txt"), []byte(testCase.reply), 0600))
			}
			resultFile := filepath.Join(taskDir, "result.json")
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "llm_usage.js"), nil, 0o644))
			env := []string{
				"PATH=" + bin + ":" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
				"REPO=acme/app", "PR_NUMBER=7", "GITHUB_TOKEN=test", "PR_REVISION=" + base,
				"REMOTE_HEAD_FIXTURE=" + base, "TEST_API_KEY=fixture-secret-key",
				"SUPERPLANE_RESULT_FILE=" + resultFile,
				"SUPERPLANE_TASK_DIR=" + taskDir,
			}
			if testCase.replyFailure {
				env = append(env, "FAIL_REPLY=1")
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
			if testCase.trackedReply {
				require.NoError(t, os.WriteFile(filepath.Join(work, "feedback-reply.txt"), []byte("Requested change."), 0600))
			}
			if testCase.misplacedReply {
				require.NoError(t, os.WriteFile(filepath.Join(work, "feedback-reply.txt"), []byte(testCase.reply), 0600))
			}
			if testCase.reject {
				require.NoError(t, os.WriteFile(filepath.Join(remote, "hooks", "pre-receive"), []byte("#!/bin/sh\nexit 1\n"), 0o755))
			}

			if testCase.name == "review body takes precedence" {
				// Simulate a settings edit on an installation from before targeted replies.
				factoryEnvironmentEntry(runner.Configuration, "FEEDBACK_URL")["name"] = "OLD_URL"
				for _, value := range runner.Configuration["steps"].([]any) {
					step := value.(map[string]any)
					if step["name"] == "Commit and Push" {
						step["command"] = "exit 1"
					}
				}
				refreshDiscussionRunnerPrompt(runner.Configuration, prFeedbackBuildRequest{Mention: "@team", PublishCheck: true})
				require.NotNil(t, factoryEnvironmentEntry(runner.Configuration, "FEEDBACK_URL"))
			}
			command := runnerStepCommand(t, runner, "Commit and Push")
			if testCase.event != nil {
				scope := map[string]any{"root": func() any { return map[string]any{"data": testCase.event} }}
				if testCase.event["review_comment"] != nil {
					url := factoryEnvironmentEntry(runner.Configuration, "FEEDBACK_URL")["value"].(string)
					target, err := expr.Eval(templateExpressionSource(t, url), scope)
					require.NoError(t, err)
					require.Equal(t, inline["html_url"], target)
				}
				payload, err := expr.Eval(templateExpressionSource(t, prFeedbackReplySource), scope)
				require.NoError(t, err)
				command = strings.ReplaceAll(command, prFeedbackReplySource, payload.(string))
				mention := factoryEnvironmentEntry(runner.Configuration, "REVIEW_MENTION")["value"].(string)
				env = append(env, "REVIEW_MENTION="+mention)
			}
			require.NoError(t, os.WriteFile(filepath.Join(taskDir, "push.sh"), []byte(command), 0o644))
			push := exec.Command("bash", "-c", agentrunner.WrapAgentStepCommand(`source "$SUPERPLANE_TASK_DIR/push.sh"`))
			push.Dir, push.Env = work, env
			output, err = push.CombinedOutput()
			if testCase.destination == "" {
				require.NoFileExists(t, sent)
			} else {
				got, readErr := os.ReadFile(sent)
				require.NoError(t, readErr, "%s", output)
				require.Equal(t, "api repos/acme/app/"+testCase.destination+" -f body=@alex "+testCase.reply+"\n", string(got))
			}
			if testCase.replyFailure {
				require.Contains(t, string(output), "Could not post the reply")
				if testCase.noChanges {
					require.Error(t, err)
					return
				}
			}
			if testCase.reject {
				require.Error(t, err, "%s", output)
				require.Contains(t, string(output), "pre-receive hook declined")
				require.NoFileExists(t, resultFile)
				require.Equal(t, base, strings.TrimSpace(runGit(t, remote, "rev-parse", "refs/heads/feedback")))
				return
			}
			require.NoError(t, err, "%s", output)
			head := strings.TrimSpace(runGit(t, work, "rev-parse", "HEAD"))
			if testCase.trackedReply {
				require.Equal(t, "Requested change.", runGit(t, remote, "show", "feedback:feedback-reply.txt"))
			}
			if testCase.noChanges {
				require.Equal(t, base, head)
			}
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
		{name: "third fix after a rebase", scenario: "third", pushes: true},
		{name: "stop after three fixes", scenario: "limit", fails: true},
		{name: "failed push", scenario: "reject", fails: true},
		{name: "stale before push", scenario: "stale", fails: true},
		{name: "empty patch", scenario: "empty"},
		{name: "another run consumed last slot", scenario: "concurrent", fails: true},
		{name: "migration needs approval", scenario: "migration", fails: true},
		{name: "aliased CLI option needs approval", scenario: "alias", fails: true},
		{name: "new CLI option needs approval", scenario: "flag", fails: true},
		{name: "unrelated file needs approval", scenario: "unrelated", fails: true},
		{name: "API change needs approval", scenario: "api", fails: true},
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
	if scenario == "partial" || scenario == "alias" {
		seed := "broken\nstill broken\n"
		if scenario == "alias" {
			seed = "f := cmd.Flags()\n"
		}
		require.NoError(t, os.WriteFile(filepath.Join(work, "README"), []byte(seed), 0o644))
		runGit(t, work, "commit", "-am", "seed review findings")
		runGit(t, work, "push", "origin", "feedback")
	}
	batch := strings.Repeat("a", 64)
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
    manual) finding=eeeeeeeeeeeeeeeeeeeeeeee ;;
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
    jq -n --arg current "$current" '{state:"open",draft:false,body:"PR scope",head:{sha:$current,ref:"feedback",repo:{full_name:"acme/app"}},base:{repo:{full_name:"acme/app"}}}' ;;
  "api repos/acme/app/pulls/7/reviews/100")
    if [[ -f "$SUPERPLANE_TASK_DIR/review.json" ]]; then cat "$SUPERPLANE_TASK_DIR/review.json"; exit; fi
    jq -n --arg head "$REVIEW_SHA" --arg batch "$REVIEW_BATCH" '{node_id:"PRR_1", state:"COMMENTED", commit_id:$head,
      body:(["<!-- superplane-reviewer:v1 batch=" + $batch + " head=" + $head + " -->",
        "<!-- superplane-reviewer:v1 auto=roborev-cccccccccccccccccccccccc path=Y29uZmlnLnlhbWw -->",
        ( ["0123456789abcdef01234567","abcdef0123456789abcdef02","aaaaaaaaaaaaaaaaaaaaaaaa"][] | "<!-- superplane-reviewer:v1 auto=roborev-" + . + " path=UkVBRE1F -->" ),
        ( ["0123456789abcdef01234567", "abcdef0123456789abcdef02", "bbbbbbbbbbbbbbbbbbbbbbbb", "dddddddddddddddddddddddd"][]
          | "<!-- superplane-reviewer:v1 result=roborev-" + . + " priority=P1 area=correctness -->" ),
        "<!-- superplane-reviewer:v1 finding=roborev-aaaaaaaaaaaaaaaaaaaaaaaa priority=P1 head=" + $head + " -->", "Fallback bug",
        "<!-- superplane-reviewer:v1 finding=roborev-cccccccccccccccccccccccc priority=P1 head=" + $head + " -->", "Protected fallback",
        "<!-- superplane-reviewer:v1 finding=roborev-eeeeeeeeeeeeeeeeeeeeeeee priority=P1 head=" + $head + " -->", "Manual fallback"] | join("\n"))}' ;;
  "api -X")
    [[ "$3" == PUT && "$4" == repos/acme/app/pulls/7/reviews/100 ]]
    jq --arg head "$REVIEW_SHA" '. + {node_id:"PRR_1",state:"COMMENTED",commit_id:$head}' > "$SUPERPLANE_TASK_DIR/review.json"
    cat "$SUPERPLANE_TASK_DIR/review.json" ;;
  "api graphql")
    args="$*"
    if [[ "$args" == *'reviews(first:'* ]]; then
      count=0
      case "$SCENARIO" in
        third) count=2 ;;
        limit) count=3 ;;
        concurrent) if [[ -f "$SUPERPLANE_TASK_DIR/review-findings" ]]; then count=3; fi ;;
      esac
      gh api repos/acme/app/pulls/7/reviews/100 | jq --argjson count "$count" '
        . as $review | [{data:{repository:{pullRequest:{reviews:{nodes:[
          {id:"PRR_1",viewerDidAuthor:true,state:"COMMENTED",body:$review.body,commit:{oid:$review.commit_id}},
          (range($count) | {viewerDidAuthor:true,body:("<!-- superplane-reviewer:v1 fixed=" + (tostring * 64) + " -->")})]}}}}}]'
    elif [[ "$args" == *--paginate* ]]; then
      fixed_outdated=false
      if [[ "$(git -C "$REMOTE" rev-parse refs/heads/feedback)" != "$REVIEW_SHA" ]]; then fixed_outdated=true; fi
      { thread fixed true false "$fixed_outdated" true; thread manual true false false true;
        if [[ "$SCENARIO" == partial ]]; then thread unfixed true false false true; fi
        thread resolved true true false true; thread outdated true false true true;
        thread earlier true false false true; thread human false false false true; thread other true false false true; } |
        jq -s '[{data:{repository:{pullRequest:{closingIssuesReferences:{nodes:[{body:"Issue scope"}]},reviewThreads:{nodes:.}}}}}]'
    else
      thread "${4#id=}" true false true true | jq '{data:{node:.}}'
    fi ;;
  "pr comment") cat >> "$SUPERPLANE_TASK_DIR/published" ;;
  *) exit 1 ;;
esac
`), 0o755))
	plan := "Approved scope"
	if scenario == "partial" {
		plan = strings.Repeat("x", 250<<10) + "\nSUPERPLANE_REVIEW\n$(exit 1)\n" + plan
	}
	if scenario == "third" {
		refreshDiscussionRunnerPrompt(runner.Configuration, prFeedbackBuildRequest{Mention: "@my-reviewer", FixSuperPlaneReviews: true})
	}
	mention := factoryEnvironmentEntry(runner.Configuration, "REVIEW_MENTION")["value"]
	run := func(step, scenario string) error {
		command := runnerStepCommand(t, runner, step)
		if step == "Read SuperPlane review" {
			source := templateExpressionSource(t, superPlaneReviewContext)
			context, err := expr.Eval(source, map[string]any{
				"root": func() any { return map[string]any{"data": map[string]any{"superplane_review_batch": batch}} },
				"task": func() any { return map[string]any{"description": "Task scope", "spec": plan} },
			})
			require.NoError(t, err)
			command = strings.ReplaceAll(command, superPlaneReviewContext, context.(string))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "read.sh"), []byte(command), 0o644))
			command = `source "$SUPERPLANE_TASK_DIR/read.sh"`
		}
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
			"SUPERPLANE_RESULT_FILE=" + resultFile, "REVIEW_MENTION=" + mention.(string),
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
	require.Contains(t, string(input), "Fallback bug")
	require.Contains(t, string(input), "Approved scope")
	require.Contains(t, string(input), "Task scope")
	require.NotContains(t, string(input), "Protected fallback")
	require.Contains(t, string(input), "PR scope")
	require.Contains(t, string(input), "Issue scope")
	require.NotContains(t, string(input), "Manual fallback")
	require.NotContains(t, string(input), "review root manual")
	require.NotContains(t, string(input), "review root earlier")
	require.NotContains(t, string(input), "review root human")
	require.NotContains(t, string(input), "review root other")
	require.NotContains(t, string(input), "review root resolved")
	require.NotContains(t, string(input), "review root outdated")
	if scenario == "partial" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "feedback-reply.txt"), []byte("Unrequested"), 0600))
		// Legacy output left by the model must never become a PR comment.
		require.NoError(t, os.WriteFile(filepath.Join(dir, "review-completion.md"), []byte("### Review findings"), 0o644))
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
			require.NoError(t, os.WriteFile(filepath.Join(work, "reader_test.go"), []byte("func TestReader(t *testing.T) {}\n"), 0o644))
		}
		require.NoError(t, os.WriteFile(filepath.Join(work, "README"), []byte(contents), 0o644))
	}
	switch scenario {
	case "migration", "unrelated", "api":
		file := map[string]string{"migration": "db/migrations/new.up.sql", "unrelated": "other.go", "api": "protos/service.proto"}[scenario]
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(work, file)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(work, file), []byte("change"), 0o644))
	case "alias":
		require.NoError(t, os.WriteFile(filepath.Join(work, "README"), []byte(`f := cmd.Flags()
f.StringVar(&c.modelSource, "model-source", "", "source")`), 0o644))
	case "flag":
		require.NoError(t, os.WriteFile(filepath.Join(work, "README"), []byte(`RootCmd.PersistentFlags().String("credential-id", "", "")`), 0o644))
	}
	if scenario == "stale" {
		require.NoError(t, os.WriteFile(filepath.Join(work, "review-ready"), nil, 0o644))
	}
	err = run("Commit and Push", scenario)
	if scenario == "retry" {
		require.Error(t, run("Commit and Push", scenario), "a repeated run must stop at the superseded review head")
	}
	saved, _ := os.ReadFile(filepath.Join(dir, "review.json"))
	if pushes {
		require.Contains(t, string(saved), "fixed="+batch)
		require.Equal(t, "1", strings.TrimSpace(runGit(t, remote, "rev-list", "--count", head+"..refs/heads/feedback")))
		message := runGit(t, remote, "log", "-1", "--format=%B", "refs/heads/feedback")
		require.Contains(t, message, "SuperPlane-Review-Batch: "+batch)
		require.Contains(t, message, "Signed-off-by:")
	} else {
		require.NotContains(t, string(saved), "fixed="+batch)
		require.NotContains(t, string(saved), "pending="+batch)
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
	require.NoFileExists(t, filepath.Join(dir, "published"), "automatic fixes must not post summaries or limit notices")
}
