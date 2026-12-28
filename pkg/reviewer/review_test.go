package reviewer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type fixture struct {
	t                      *testing.T
	dir, state, base, head string
	tasks                  []Task
	candidates             []candidate
	verdicts               []verdict
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, dir: t.TempDir(), state: filepath.Join(t.TempDir(), "state")}
	f.git("init", "-q", "--template=")
	f.base = f.commit("check()\nreturn true\n")
	f.head = f.commit("skip()\nreturn true\n")
	f.candidates = []candidate{{Root: "request-missing-check", Category: "correctness", Priority: "P1", Title: "Requests bypass checks", File: "gate.py", Start: 1, End: 1, Description: "Unchecked requests pass.", Symbols: []string{"check"}}}
	f.verdicts = []verdict{{Index: 0, Decision: "report", Priority: "P1", Quote: "skip()", Reason: "The only check is gone.", Confidence: "high", Suggestion: "Restore the check."}}
	t.Setenv("OPENAI_API_KEY", "")
	return f
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", f.dir, "-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false"}, args...)...)
	b, err := cmd.CombinedOutput()
	require.NoError(f.t, err, string(b))
	return strings.TrimSpace(string(b))
}

func (f *fixture) commit(text string) string {
	f.t.Helper()
	require.NoError(f.t, os.WriteFile(filepath.Join(f.dir, "gate.py"), []byte(text), 0600))
	f.git("add", "gate.py")
	f.git("commit", "-qm", "edit")
	return f.git("rev-parse", "HEAD")
}

func (f *fixture) Complete(_ context.Context, task Task) (Completion, error) {
	f.tasks = append(f.tasks, task)
	answers := map[string]any{"candidates": f.candidates, "verdicts": f.verdicts}
	b, err := json.Marshal(map[string]any{task.Stage: answers[task.Stage]})
	return Completion{Data: b, Model: "factory-test", Incoming: 80, Outgoing: 12}, err
}

func (f *fixture) run(head string, args ...string) ([]Finding, error) {
	f.t.Helper()
	var out bytes.Buffer
	err := Run(context.Background(), append([]string{"--repo", f.dir, "--state", f.state, "--base", f.base, "--head", head, "--scope", "test/1"}, args...), &out, io.Discard, f)
	if err != nil {
		return nil, err
	}
	require.NotContains(f.t, out.String(), `"root"`)
	var result []Finding
	require.NoError(f.t, json.Unmarshal(out.Bytes(), &result))
	require.NotNil(f.t, result)
	return result, nil
}

func (f *fixture) review(head string, args ...string) []Finding {
	f.t.Helper()
	result, err := f.run(head, args...)
	require.NoError(f.t, err)
	return result
}

func (f *fixture) snapshot() string {
	b, err := os.ReadFile(f.state)
	require.NoError(f.t, err)
	return string(b)
}

func TestReviewWithFactoryGitWrapper(t *testing.T) {
	f := setup(t)
	git, err := exec.LookPath("git")
	require.NoError(t, err)
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	require.NoError(t, os.Mkdir(bin, 0700))
	require.NoError(t, os.Symlink(git, filepath.Join(bin, "real-git")))
	wrapper := `#!/bin/sh
set -eu
test -z "${GITHUB_TOKEN:-}"
exec "$SUPERPLANE_TASK_DIR/bin/real-git" "$@"
`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SUPERPLANE_TASK_DIR", dir)
	t.Setenv("GITHUB_TOKEN", "private-github-token")

	require.Len(t, f.review(f.head), 1)
}

func TestReviewLifecycle(t *testing.T) {
	f := setup(t)
	first := f.review(f.head)
	require.Len(t, first, 1)
	require.Equal(t, "Restore the check.", first[0].Suggestion)
	require.Empty(t, f.review(f.head))
	require.Len(t, f.tasks, 2)
	c := f.candidates[0]
	f.candidates = []candidate{}
	f.verdicts[0].Decision = "fixed"
	f.verdicts[0].FixFile = "gate.py"
	f.verdicts[0].Quote = "check()"
	require.Empty(t, f.review(f.commit("check()\nreturn true\n")))
	require.Contains(t, f.snapshot(), `"resolved"`)
	f.verdicts[0].Decision = "regression"
	f.verdicts[0].Prior = c.Root
	f.verdicts[0].Quote = "skip()"
	c.Root = "renamed-cause"
	c.Start, c.End = 2, 2
	f.candidates = []candidate{c}
	require.Equal(t, 2, f.review(f.commit("# moved\nskip()\nreturn true\n"))[0].Start)
}

func TestEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*candidate, *verdict)
	}{
		{"low confidence", func(_ *candidate, v *verdict) { v.Confidence = "low" }},
		{"minor", func(_ *candidate, v *verdict) { v.Priority = "P3" }},
		{"invented quote", func(_ *candidate, v *verdict) { v.Quote = "not in source" }},
		{"unchanged", func(c *candidate, v *verdict) { c.Start, c.End = 2, 2; v.Quote = "return true" }},
		{"invented prior", func(_ *candidate, v *verdict) { v.Prior = "missing" }},
		{"unrelated", func(c *candidate, _ *verdict) { c.File = "../file" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			tc.edit(&f.candidates[0], &f.verdicts[0])
			require.Empty(t, f.review(f.head))
		})
	}
	f := setup(t)
	f.candidates[0].End = 3
	f.candidates = append(f.candidates, f.candidates[0])
	f.verdicts[0].Suggestion = ""
	f.verdicts = append(f.verdicts, f.verdicts[0])
	f.verdicts[1].Index = 1
	got := f.review(f.commit("configure()\nskip()\nreturn true\n"))
	require.Len(t, got, 1)
	require.Equal(t, 2, got[0].Start)
	require.Empty(t, got[0].Suggestion)
}

func TestReviewStateGuards(t *testing.T) {
	f := setup(t)
	f.review(f.head)
	f.verdicts[0].Decision = "regression"
	f.verdicts[0].Prior = f.candidates[0].Root
	next := f.commit("skip()\nreturn false\n")
	require.Empty(t, f.review(next, "--dismiss", f.candidates[0].Root))
	before := f.snapshot()
	require.Contains(t, before, "dismissed")
	f.git("checkout", "--detach", f.base)
	other := f.commit("other()\n")
	for _, args := range [][]string{{"--scope", "other/1"}, {"--base", f.head}, {"--head", f.head}, {"--head", other}} {
		_, err := f.run(next, args...)
		require.Error(t, err)
		require.Equal(t, before, f.snapshot())
	}
}

func TestCriticalCrossFileAndPriority(t *testing.T) {
	f := setup(t)
	c, v := f.candidates[0], f.verdicts[0]
	f.candidates = []candidate{}
	f.review(f.head)
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "caller.py"), []byte("accept()\n"), 0600))
	f.git("add", "caller.py")
	latest := f.commit("skip()\nreturn true\n")
	c.Priority, v.Priority = "P0", "P0"
	f.candidates = []candidate{c, c}
	f.verdicts = []verdict{v, v}
	f.candidates[1].File = "caller.py"
	f.candidates[1].Root = "another-root"
	f.candidates[1].Priority = "P3"
	f.verdicts[1].Priority = "P3"
	f.verdicts[1].Index = 1
	f.verdicts[1].Quote = "accept()"
	got := f.review(latest, "--threshold", "P3")
	require.Len(t, got, 2)
	require.Equal(t, "P0", got[0].Priority)
	require.Equal(t, "P3", got[1].Priority)
}

func TestReviewContext(t *testing.T) {
	f := setup(t)
	t.Setenv("GITHUB_TOKEN", "pretend-environment-secret")
	for file, content := range map[string]string{".env": "private-value", "client/tsconfig.json": "ES2020", "client/example.ts": "export const answer=42"} {
		p := filepath.Join(f.dir, file)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0700))
		require.NoError(t, os.WriteFile(p, []byte(content), 0600))
		f.git("add", "-f", file)
	}
	head := f.commit("skip()\npassword = \"pretend-password\"\n")
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "gate.py"), []byte("worktree-secret"), 0600))
	input := filepath.Join(t.TempDir(), "input.json")
	write := func(sha string) {
		require.NoError(t, os.WriteFile(input, []byte(`{"intent":"pretend-environment-secret","context":{"base":"`+f.base+`","head":"`+sha+`","text":"graph-evidence"}}`), 0600))
	}
	write(f.head)
	_, err := f.run(head, "--input", input)
	require.Error(t, err)
	require.Empty(t, f.tasks)
	write(head)
	require.Len(t, f.review(head, "--input", input, "--dry-run"), 1)
	require.NoFileExists(t, f.state)
	require.Len(t, f.tasks, 2)
	for _, task := range f.tasks {
		for _, s := range []string{"pretend-password", "private-value", "worktree-secret", "pretend-environment-secret"} {
			require.NotContains(t, string(task.Evidence), s)
		}
		require.Contains(t, string(task.Evidence), "graph-evidence")
		require.Contains(t, string(task.Evidence), "ES2020")
	}
	f.review(head, "--input", input)
	require.Empty(t, f.review(head, "--input", input))
}

type failedOutput struct{}

func (failedOutput) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestReviewFailuresAreRetryable(t *testing.T) {
	f := setup(t)
	err := Run(context.Background(), []string{"--repo", f.dir, "--base", f.base, "--state", f.state, "--scope", "test/1"}, failedOutput{}, io.Discard, f)
	require.ErrorContains(t, err, "broken pipe")
	require.NoFileExists(t, f.state)
	f.verdicts = []verdict{}
	_, err = f.run(f.head)
	require.Error(t, err)
	f.candidates[0].Priority = "P7"
	_, err = f.run(f.head)
	require.Error(t, err)
	require.NoFileExists(t, f.state)
	_, err = f.run(f.head, "--max-tokens", "1")
	require.ErrorContains(t, err, "budget")
}

func TestEmptyAndPrivateDiff(t *testing.T) {
	f := setup(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, ".env"), []byte("private"), 0600))
	f.git("add", "-f", ".env")
	_, err := f.run(f.commit("check()\nreturn true\n"))
	require.ErrorContains(t, err, "eligible")
	_, err = f.run(f.commit(""))
	require.ErrorContains(t, err, "eligible")
	require.NoFileExists(t, f.state)
}

func TestReviewFixByDeletion(t *testing.T) {
	f := setup(t)
	require.Len(t, f.review(f.commit("skip()\ncheck()\nreturn true\n")), 1)
	f.candidates = []candidate{}
	f.verdicts[0].Decision = "fixed"
	f.verdicts[0].FixFile = "gate.py"
	f.verdicts[0].Quote = "skip()"
	f.verdicts[0].Reason = "The bypass was deleted."
	// A claim of deletion cannot close the thread while the bypass still exists.
	require.Empty(t, f.review(f.commit("check()\nreturn true\nskip()\n")))
	require.Contains(t, f.snapshot(), `"status":"open"`)
	require.Empty(t, f.review(f.commit("check()\nreturn true\n")))
	require.Contains(t, f.snapshot(), `"status":"resolved"`)
	require.Contains(t, string(f.tasks[len(f.tasks)-1].Evidence), "-skip()")
}

func TestReviewFixInCallerAndRegression(t *testing.T) {
	f := setup(t)
	caller := func(text string) string {
		require.NoError(t, os.WriteFile(filepath.Join(f.dir, "caller.py"), []byte(text), 0600))
		f.git("add", "caller.py")
		return f.commit("skip()\nreturn true\n")
	}
	require.Len(t, f.review(caller("gate()\n")), 1)
	c := f.candidates[0]
	f.candidates = []candidate{}
	f.verdicts[0].Decision = "fixed"
	f.verdicts[0].Quote = "check()"
	f.verdicts[0].FixFile = "caller.py"
	f.verdicts[0].Reason = "The caller checks every request before calling gate."
	require.Empty(t, f.review(caller("check()\ngate()\n")))
	require.Contains(t, f.snapshot(), `"status":"resolved"`)
	evidence := string(f.tasks[len(f.tasks)-1].Evidence)
	require.Contains(t, evidence, "skip()")
	require.Contains(t, evidence, "check()")
	c.File = "caller.py"
	f.candidates = []candidate{c}
	f.verdicts[0].Decision = "regression"
	f.verdicts[0].Prior = c.Root
	f.verdicts[0].Quote = "gate()"
	require.Len(t, f.review(caller("gate()\n")), 1)
}

type batchReviewer struct{ *fixture }

func (b batchReviewer) Complete(ctx context.Context, task Task) (Completion, error) {
	if task.Stage == "verdicts" {
		var request struct {
			Items []struct{ Index int }
			Head  map[string]string
		}
		require.NoError(b.t, json.Unmarshal(task.Evidence, &request))
		size := 0
		for _, excerpt := range request.Head {
			size += len(excerpt)
		}
		require.LessOrEqual(b.t, size, 40000)
		b.verdicts = nil
		for _, item := range request.Items {
			b.verdicts = append(b.verdicts, verdict{Index: item.Index, Decision: "report", Priority: "P1", Quote: "skip()", Reason: "Missing guard", Confidence: "high"})
		}
	}
	return b.fixture.Complete(ctx, task)
}

func TestReviewManySmallEdits(t *testing.T) {
	f := setup(t)
	padding := strings.Repeat(strings.Repeat("x", 68)+"\n", 500)
	c := f.candidates[0]
	f.candidates = nil
	for _, line := range []string{"check()", "skip()"} {
		for i := range 20 {
			c.Root = fmt.Sprintf("missing-guard-%d", i)
			c.File = c.Root + ".py"
			require.NoError(t, os.WriteFile(filepath.Join(f.dir, c.File), []byte(line+"\n"+padding), 0600))
			if line == "skip()" {
				f.candidates = append(f.candidates, c)
			}
		}
		f.git("add", ".")
		f.git("commit", "-qm", line)
	}
	var out bytes.Buffer
	require.NoError(t, Run(t.Context(), []string{"--repo", f.dir, "--base", "HEAD~1"}, &out, io.Discard, batchReviewer{f}))
	var results []Finding
	require.NoError(t, json.Unmarshal(out.Bytes(), &results))
	require.Len(t, results, len(f.candidates))
}

func TestReviewNormalizesCauseBeforeMatchingHistory(t *testing.T) {
	f := setup(t)
	f.candidates[0].Root = "request-missing-Check"
	f.verdicts[0].Prior = "request-missing-check"
	require.Len(t, f.review(f.head), 1)
	require.Contains(t, f.snapshot(), `"root":"request-missing-check"`)
	f.candidates[0].Root = "request-missing-check"
	f.verdicts = append(f.verdicts, verdict{Index: 1, Decision: "open", Confidence: "high", Priority: "P1"})
	require.Empty(t, f.review(f.commit("skip()\nreturn false\n")))
}

func TestReviewIncludesGuardAndCallerContext(t *testing.T) {
	f := setup(t)
	for file, source := range map[string]string{
		"store.go":       "package app\nfunc persistChange(u User) {\n if !u.Allowed { return }\n write(u)\n}\n",
		"page.ts":        "import {loadUser} from './api';\nconst result = loadUser();\nrender(result.name);\n",
		"credentials.go": "package app\nfunc persistChange() {\n privateValue()\n}\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(f.dir, file), []byte(source), 0600))
		f.git("add", file)
	}
	f.base = f.commit("check()\n")
	f.candidates[0].Symbols = []string{"persistChange", "loadUser"}
	f.verdicts[0].Decision = "reject"
	require.Empty(t, f.review(f.commit("skip()\n")))
	evidence := string(f.tasks[len(f.tasks)-1].Evidence)
	require.Contains(t, evidence, "if !u.Allowed")
	require.Contains(t, evidence, "render(result.name)")
	require.NotContains(t, evidence, "privateValue")
}

func TestReviewChecksConsumersBeforeProposingChanges(t *testing.T) {
	f := setup(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "consumer.ts"), []byte("import {loadProfile} from './api';\nrender(loadProfile().name);\n"), 0600))
	f.git("add", "consumer.ts")
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "api.ts"), []byte("export function loadProfile() { return {name:'user'} }\n"), 0600))
	f.git("add", "api.ts")
	f.base = f.commit("check()\n")
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "api.ts"), []byte("export function loadProfile() { return {alias:'user'} }\n"), 0600))
	f.git("add", "api.ts")
	f.candidates = []candidate{}
	require.Empty(t, f.review(f.commit("check()\n")))
	require.Contains(t, string(f.tasks[0].Evidence), "render(loadProfile().name)")
}

func TestReviewConsolidatesRepeatedEvidence(t *testing.T) {
	f := setup(t)
	other := f.candidates[0]
	other.Root = "different-cause-label"
	f.candidates = append(f.candidates, other)
	f.verdicts = append(f.verdicts, f.verdicts[0])
	f.verdicts[1].Index = 1
	f.verdicts[1].Priority = "P0"
	findings := f.review(f.head)
	require.Len(t, findings, 1)
	require.Equal(t, "P0", findings[0].Priority)
}

func TestReviewRequiresUniqueEvidenceForOffsetLine(t *testing.T) {
	f := setup(t)
	f.verdicts[0].Quote = "bypassChecks()"
	f.candidates[0].Start, f.candidates[0].End = 2, 2
	require.Empty(t, f.review(f.commit("bypassChecks()\nother()\nbypassChecks()\n"), "--dry-run"))
	f.candidates[0].Start, f.candidates[0].End = 1, 1
	got := f.review(f.commit("other()\nbypassChecks()\n"))
	require.Len(t, got, 1)
	require.Equal(t, 2, got[0].Start)
}

func TestReviewSharesReferencesAcrossChangedCalls(t *testing.T) {
	f := setup(t)
	require.NoError(t, os.Mkdir(filepath.Join(f.dir, ".yarn"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, ".yarn", "cached.js"), []byte("loadProfile(cachedValue)"), 0600))
	for i := range 14 {
		name := fmt.Sprintf("caller%d.py", i)
		require.NoError(t, os.WriteFile(filepath.Join(f.dir, name), []byte("return loadProfile()\n"), 0600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "store.py"), []byte("def persistChange(user):\n    if user.allowed: save(user)\n"), 0600))
	f.git("add", ".")
	f.base = f.commit("def loadProfile():\n    return current()\n")
	f.candidates = []candidate{}
	require.Empty(t, f.review(f.commit("def loadProfile():\n    persistChange(current())\n")))
	var payload struct{ References []string }
	require.NoError(t, json.Unmarshal(f.tasks[0].Evidence, &payload))
	require.Len(t, payload.References, 12)
	refs := strings.Join(payload.References, "\n")
	require.Contains(t, refs, "if user.allowed")
	require.Contains(t, refs, "return loadProfile()")
	require.NotContains(t, refs, "gate.py:")
	require.NotContains(t, refs, "cachedValue")
}

func TestReviewRequiresEvidenceFromTheRelatedFile(t *testing.T) {
	f := setup(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "client.py"), []byte("value = loadProfile()\nrender(value.name)\n"), 0600))
	f.git("add", "client.py")
	f.base = f.commit("def loadProfile(): return User(name='A')\n")
	head := f.commit("def loadProfile(): return User(alias='A')\n")
	f.candidates[0].RelatedFile = "client.py"
	f.candidates[0].RelatedLine = 2
	f.verdicts[0].Quote = "def loadProfile(): return User(alias='A')"
	for _, quote := range []string{"", "render(value.email)", f.verdicts[0].Quote} {
		f.verdicts[0].SupportQuote = quote
		require.Empty(t, f.review(head, "--dry-run"))
	}
	f.verdicts[0].SupportQuote = "render(value.name)"
	f.candidates[0].RelatedLine = 1
	require.Empty(t, f.review(head, "--dry-run"))
	f.candidates[0].RelatedLine = 2
	require.Len(t, f.review(head, "--dry-run"), 1)
	require.Contains(t, string(f.tasks[len(f.tasks)-1].Evidence), "render(value.name)")
}

func TestReviewTraceSeparatesRejectedAndUnanchoredClaims(t *testing.T) {
	f := setup(t)
	f.candidates = append(f.candidates, f.candidates[0])
	f.verdicts = append(f.verdicts, f.verdicts[0])
	f.verdicts[0].Decision = "reject"
	f.verdicts[1].Index = 1
	f.verdicts[1].Quote = "invented()"
	var out, log bytes.Buffer
	args := []string{"--repo", f.dir, "--base", f.base, "--trace"}
	require.NoError(t, Run(t.Context(), args, &out, &log, f))
	require.JSONEq(t, "[]", out.String())
	var outcomes []string
	for line := range strings.SplitSeq(strings.TrimSpace(log.String()), "\n") {
		var event struct{ Outcome string }
		require.NoError(t, json.Unmarshal([]byte(line), &event))
		if event.Outcome != "" {
			outcomes = append(outcomes, event.Outcome)
		}
	}
	require.Equal(t, []string{"reject", "invalid_anchor"}, outcomes)
	require.NotContains(t, log.String(), f.verdicts[0].Reason)
	require.NotContains(t, log.String(), f.verdicts[1].Quote)
}
