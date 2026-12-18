package factories

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReviewFixPublisherRequiresOriginalBranchHead(t *testing.T) {
	for _, command := range []string{"git", "jq", "bash"} {
		if _, err := exec.LookPath(command); err != nil {
			t.Skipf("%s is required", command)
		}
	}
	root := t.TempDir()
	remote := filepath.Join(root, "acme", "app.git")
	repo := filepath.Join(root, "work")
	require.NoError(t, os.Mkdir(filepath.Join(root, "acme"), 0o700))
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Author", "-c", "user.email=author@example.com"}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return strings.TrimSpace(string(out))
	}
	git(root, "init", "--bare", remote)
	git(root, "init", "-b", "topic", repo)
	git(repo, "commit", "--allow-empty", "-m", "Base")
	base := git(repo, "rev-parse", "HEAD")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "file"), []byte("before\n"), 0o600))
	git(repo, "add", "file")
	git(repo, "commit", "-m", "Revision")
	revision := git(repo, "rev-parse", "HEAD")
	git(repo, "push", remote, "HEAD:refs/heads/topic")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "file"), []byte("after\n"), 0o600))
	patch := git(repo, "diff") + "\n"

	// The mock keeps returning the original revision after the destination
	// changes so the Git push must enforce the lease independently.
	gh := `#!/bin/bash
if [ "$1" = api ]; then
  jq -n --arg sha "$PR_REVISION" '{state:"open",draft:false,head:{sha:$sha,ref:"topic",repo:{full_name:"acme/app"}}}'
fi
`
	require.NoError(t, os.WriteFile(filepath.Join(root, "gh"), []byte(gh), 0o700))
	payload, result := filepath.Join(root, "payload.json"), filepath.Join(root, "result.json")
	writeInput := func(node string, output any) {
		t.Helper()
		data, err := json.Marshal(map[string]any{node: map[string]any{"data": map[string]any{"result": output}}})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(payload, data, 0o600))
	}
	run := func(script string) (string, error) {
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+root+":"+os.Getenv("PATH"), "REPO=acme/app", "PR_NUMBER=42", "PR_HEAD=topic",
			"PR_REVISION="+revision, "GITHUB_SERVER_URL=file://"+root, "SUPERPLANE_PAYLOAD_FILE="+payload, "SUPERPLANE_RESULT_FILE="+result)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	writeInput("Address review findings", map[string]string{"patch": ""})
	output, err := run(pushReviewFix)
	require.Error(t, err, "missing preparation result: %s", output)
	output, err = run(prepareReviewFix)
	require.NoError(t, err, "%s", output)
	noChange, err := os.ReadFile(result)
	require.NoError(t, err)
	writeInput("Prepare review fix", json.RawMessage(noChange))
	output, err = run(pushReviewFix)
	require.NoError(t, err, "%s", output)
	require.Equal(t, revision, git(remote, "rev-parse", "refs/heads/topic"))

	writeInput("Address review findings", map[string]string{"patch": patch})
	output, err = run(prepareReviewFix)
	require.NoError(t, err, "%s", output)
	prepared, err := os.ReadFile(result)
	require.NoError(t, err)
	writeInput("Prepare review fix", json.RawMessage(prepared))

	git(remote, "update-ref", "refs/heads/topic", base)
	output, err = run(pushReviewFix)
	require.Error(t, err, "%s", output)
	require.Contains(t, output, "stale info")
	require.Equal(t, base, git(remote, "rev-parse", "refs/heads/topic"))

	git(remote, "update-ref", "-d", "refs/heads/topic")
	output, err = run(pushReviewFix)
	require.Error(t, err, "%s", output)
	require.Contains(t, output, "stale info")

	git(remote, "update-ref", "refs/heads/topic", revision)
	output, err = run(pushReviewFix)
	require.NoError(t, err, "%s", output)
	require.Equal(t, revision, git(remote, "show", "-s", "--format=%P", "refs/heads/topic"))
	require.Equal(t, "after", git(remote, "show", "refs/heads/topic:file"))
}
