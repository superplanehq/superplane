package reviewer

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIndexedReviewIncludesUnchangedSerializedFieldConsumer(t *testing.T) {
	f := setup(t)
	write := func(name, source string) {
		require.NoError(t, os.WriteFile(filepath.Join(f.dir, name), []byte(source), 0600))
		f.git("add", name)
	}
	write("api.go", "package example\ntype Profile struct { Label string `json:\"name\"` }\n")
	write("consumer.ts", "function render(profile: Profile) { return profile.name.toUpperCase(); }\n")
	f.base = f.commit("check()\n")
	write("api.go", "package example\ntype Profile struct { Label string `json:\"label\"` }\n")
	f.head = f.commit("check();\n")
	f.candidates = []candidate{}
	require.Empty(t, f.review(f.head, "--strategy", "indexed"))
	require.Contains(t, string(f.tasks[0].Evidence), "profile.name.toUpperCase")
}

func TestIndexedReferencesRecoverCallerAfterPartialScan(t *testing.T) {
	f := setup(t)
	f.head = f.commit("def check_permissions():\n    pass\n")
	caller := "def handle_request():\n    check_permissions()\n"
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "caller.py"), []byte(caller), 0600))
	f.git("add", "caller.py")
	f.head = f.commit("def check_permissions():\n    return True\n")
	r := gitRepo{ctx: t.Context(), dir: f.dir, head: f.head, files: map[string]*change{}}
	idx := newSourceIndex(&r)
	idx.addOccurrences("gate.py", []byte("def check_permissions():\n    return True\n"))
	for range 2 {
		refs, err := idx.references([]string{"check_permissions"}, []string{"gate.py"}, sourceLines{}, 2)
		require.NoError(t, err)
		require.Len(t, refs, 2)
		require.Contains(t, strings.Join(refs, "\n"), "caller.py:1\n"+strings.TrimSpace(caller))
	}
}

func TestIndexedVerificationIncludesNearbyDeletion(t *testing.T) {
	f := setup(t)
	middle := strings.Repeat("# unchanged\n", 30)
	f.base = f.commit("check()\nreturn true\n" + middle + "old_call()\n")
	f.head = f.commit("return true\n" + middle + "new_call()\n")
	f.verdicts[0].Quote = "return true"
	require.Len(t, f.review(f.head, "--strategy", "indexed"), 1)
	verification := ""
	for _, task := range f.tasks {
		if task.Stage == "verdicts" {
			verification = string(task.Evidence)
			break
		}
	}
	require.Contains(t, verification, "-check()")
	require.NotContains(t, verification, "-old_call()")
}

func TestIndexedReviewDoesNotReuseClassicOutcomeAtSameHead(t *testing.T) {
	f := setup(t)
	require.Len(t, f.review(f.head), 1)
	f.tasks = nil
	f.candidates = []candidate{}
	require.Empty(t, f.review(f.head, "--strategy", "indexed"))
	require.NotEmpty(t, f.tasks)
	var saved map[string]any
	require.NoError(t, json.Unmarshal([]byte(f.snapshot()), &saved))
	require.Equal(t, "indexed", saved["strategy"])
}

func TestIndexedReviewSplitsOversizedChanges(t *testing.T) {
	f := setup(t)
	f.head = f.commit(strings.Repeat("# a changed line with sufficient length\n", 3300) + "last_call()\n")
	f.candidates = []candidate{}
	require.Empty(t, f.review(f.head, "--strategy", "indexed", "--max-tokens", "400000"))
	require.Greater(t, len(f.tasks), 1)
	require.True(t, slices.ContainsFunc(f.tasks, func(task Task) bool {
		return strings.Contains(string(task.Evidence), "last_call()")
	}))
}

func TestIndexedReviewRevisitsUnreviewedChangesAfterPush(t *testing.T) {
	f := setup(t)
	f.candidates = []candidate{}
	require.Empty(t, f.review(f.head, "--strategy", "indexed"))
	f.head = f.commit("skip()\nreturn true\ncheck_permissions()\n")
	args := []string{"--repo", f.dir, "--base", f.base, "--state", f.state, "--scope", "test/1", "--strategy", "indexed"}
	var out, log bytes.Buffer
	require.NoError(t, Run(t.Context(), append(slices.Clone(args), "--max-tokens", "1"), &out, &log, f))
	require.JSONEq(t, `[]`, out.String())
	limitedLog := log.String()

	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "notes.md"), []byte("Small follow-up\n"), 0600))
	f.git("add", "notes.md")
	f.head = f.commit("skip()\nreturn true\ncheck_permissions()\n")
	f.tasks = nil
	out.Reset()
	log.Reset()
	require.NoError(t, Run(t.Context(), args, &out, &log, f))
	require.True(t, slices.ContainsFunc(f.tasks, func(task Task) bool {
		return strings.Contains(string(task.Evidence), "3+check_permissions()")
	}), "review must include the missed change")
	require.Contains(t, limitedLog, `"limited":true`)
	require.Contains(t, log.String(), `"limited":false`)
}

func TestIndexedReviewUsesOnlyNewRevisionMatchedDiagnostics(t *testing.T) {
	f := setup(t)
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "consumer.ts"), []byte("checkPermissions();\n\n\n\nloadDashboard();\n"), 0600))
	f.git("add", "consumer.ts")
	f.base = f.commit("checkPermissions();\nreturn true\nloadDashboard();\n")
	f.head = f.commit("checkPermissions(true);\nreturn true\nloadDashboard();\n")
	f.candidates = []candidate{}
	file := filepath.Join(t.TempDir(), "input.json")
	old := diagnostic{Check: "TypeScript", Code: "1", File: "gate.py", Line: 2, Message: "Existing failure"}
	repeated := old
	repeated.Line = 3
	moved := diagnostic{Check: "TypeScript", Code: "5", File: "gate.py", Line: 1, Message: "Moved failure"}
	movedAtHead := moved
	movedAtHead.Line = 2
	current := diagnostic{Check: "TypeScript", Code: "2", File: "gate.py", Line: 1, Message: "New failure"}
	caller := diagnostic{Check: "TypeScript", Code: "3", File: "consumer.ts", Line: 1, Message: "Expected one argument"}
	unrelated := diagnostic{Check: "TypeScript", Code: "4", File: "consumer.ts", Line: 5, Message: "Unrelated failure"}
	in := input{Diagnostics: &diagnosticInput{Base: f.base, Head: f.head, BaseChecks: []string{"TypeScript"}, Before: []diagnostic{old, moved}, After: []diagnostic{repeated, old, current, caller, unrelated, repeated, movedAtHead}}}
	write := func() {
		data, err := json.Marshal(in)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(file, data, 0600))
	}
	write()
	require.Empty(t, f.review(f.head, "--strategy", "indexed", "--input", file, "--dry-run"))
	request := string(f.tasks[0].Evidence)
	require.Contains(t, request, "New failure")
	require.Contains(t, request, "Expected one argument")
	require.Contains(t, request, `"file":"consumer.ts"`)
	require.Contains(t, request, `"matched_baseline":true`)
	var evidence struct {
		Diagnostics []diagnosticEvidence `json:"new_ci_diagnostics"`
	}
	require.NoError(t, json.Unmarshal(f.tasks[0].Evidence, &evidence))
	var repeatedLines []int
	for _, d := range evidence.Diagnostics {
		if d.Message == old.Message {
			repeatedLines = append(repeatedLines, d.Line)
		}
	}
	require.Equal(t, []int{3}, repeatedLines)
	require.NotContains(t, request, "Moved failure")
	require.NotContains(t, request, "Unrelated failure")
	in.Diagnostics.Head = f.base
	write()
	f.tasks = nil
	require.Empty(t, f.review(f.head, "--strategy", "indexed", "--input", file, "--dry-run"))
	require.NotContains(t, string(f.tasks[0].Evidence), "New failure")
}

type retryVerifier struct {
	*fixture
	verifications int
}

func (r *retryVerifier) Complete(ctx context.Context, task Task) (Completion, error) {
	if task.Stage == "verdicts" {
		r.verifications++
		if r.verifications == 1 {
			original := r.verdicts[0]
			r.verdicts[0].Decision = "insufficient_context"
			r.verdicts[0].Reason = "Check the guard in the caller."
			defer func() { r.verdicts[0] = original }()
		}
	}
	return r.fixture.Complete(ctx, task)
}

func TestIndexedReviewRechecksMissingEvidenceOnce(t *testing.T) {
	f := setup(t)
	r := &retryVerifier{fixture: f}
	var out bytes.Buffer
	err := Run(t.Context(), []string{"--repo", f.dir, "--base", f.base, "--strategy", "indexed"}, &out, io.Discard, r)
	require.NoError(t, err)
	require.Equal(t, 2, r.verifications)
	var findings []Finding
	require.NoError(t, json.Unmarshal(out.Bytes(), &findings))
	require.Len(t, findings, 1)
	require.Equal(t, "P1", findings[0].Priority)
}
