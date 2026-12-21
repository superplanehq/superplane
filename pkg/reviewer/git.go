package reviewer

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	privatePath = regexp.MustCompile(`(?i)(^|/)(\.env(?:\..*)?|\.npmrc|\.netrc|id_rsa|credentials.*|.*\.(?:pem|key|p12))$`)
	hunk        = regexp.MustCompile(`^@@ -[0-9]+(?:,[0-9]+)? \+([0-9]+)(?:,([0-9]+))? @@`)
	identifier  = regexp.MustCompile(`^[a-zA-Z_]\w{5,79}$`)
	call        = regexp.MustCompile(`\b([a-zA-Z_]\w{5,79})\s*\(`)
	rule        = regexp.MustCompile(`(?i)never|avoid|do not|must|migration`)
)

type gitRepo struct {
	index                *sourceIndex
	ctx                  context.Context
	dir                  string
	base, head, previous string
	paths                map[string]bool
	files                map[string]*change
}

type change struct {
	source    []string
	edits, pr map[int]bool
	patch     string
}

func (r *gitRepo) git(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(r.ctx, time.Minute)
	defer cancel()
	cmd := r.gitCommand(ctx, args...)
	b, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !(args[0] == "grep" && errors.As(err, &exit) && exit.ExitCode() == 1) {
		return "", fmt.Errorf("git %s failed. Check repository history and revision IDs", args[0])
	}
	return string(b), nil
}

func (r *gitRepo) gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	// Only grep uses globs. Its pathspecs are fixed here, never supplied by the model.
	options := []string{"-C", r.dir}
	if args[0] != "grep" {
		options = append(options, "--literal-pathspecs")
	}
	cmd := exec.CommandContext(ctx, "git", append(options, args...)...) // #nosec G204 -- fixed Git commands and verified revisions.
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		// Factory puts its Git wrapper first on PATH. It needs the task directory even for reads.
		"SUPERPLANE_TASK_DIR=" + os.Getenv("SUPERPLANE_TASK_DIR"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1", "LC_ALL=C",
	}
	return cmd
}

func (r *gitRepo) resolve(base, head string, s *state) error {
	commit := func(ref string) (string, error) {
		b, err := r.git("rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
		return strings.TrimSpace(b), err
	}
	target, err := commit(base)
	if err != nil {
		return err
	}
	r.head, err = commit(head)
	if err != nil {
		return err
	}
	ancestor, err := r.git("merge-base", target, r.head)
	if err != nil {
		return err
	}
	r.base = strings.TrimSpace(ancestor)
	r.previous = r.base
	if s.Head == "" {
		return nil
	}
	if s.Base != r.base {
		return errors.New("the merge base changed. Use a fresh review state")
	}
	r.previous, err = commit(s.Head)
	if err != nil {
		return err
	}
	if _, err = r.git("merge-base", "--is-ancestor", r.previous, r.head); err != nil {
		return errors.New("stale or divergent revision. Use fresh state after rewriting history")
	}
	if r.index != nil && s.Limited {
		// Older snapshots did not save the start of the incomplete comparison.
		pending, err := commit(cmp.Or(s.PendingFrom, r.base))
		if err != nil {
			return err
		}
		if _, err := r.git("merge-base", "--is-ancestor", pending, r.previous); err != nil {
			return errors.New("invalid starting revision for the incomplete review")
		}
		r.previous = pending
	}
	return nil
}

func (r *gitRepo) diff(base string, options ...string) (string, error) {
	return r.git(append([]string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", base, r.head}, options...)...)
}

func linesChanged(diff string, length int) map[int]bool {
	lines := map[int]bool{}
	for line := range strings.SplitSeq(diff, "\n") {
		m := hunk.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		start, _ := strconv.Atoi(m[1])
		count := 1
		if m[2] != "" {
			count, _ = strconv.Atoi(m[2])
		}
		if count == 0 && length > 0 {
			lines[min(start+1, length)] = true
		}
		for n := start; n < start+count; n++ {
			lines[n] = true
		}
	}
	return lines
}

func numbered(diff string) string {
	var b strings.Builder
	n := -1
	for line := range strings.SplitSeq(diff, "\n") {
		if m := hunk.FindStringSubmatch(line); m != nil {
			n, _ = strconv.Atoi(m[1])
			fmt.Fprintln(&b, line)
		} else if n >= 0 && len(line) > 0 {
			switch line[0] {
			case '+', ' ':
				fmt.Fprintf(&b, "%d%s\n", n, line)
				n++
			case '-':
				fmt.Fprintln(&b, line)
			}
		}
	}
	return b.String()
}

func (r *gitRepo) load(file string) (*change, error) {
	return r.loadSource(file, 0)
}

func (r *gitRepo) loadSource(file string, maxBytes int) (*change, error) {
	if f, ok := r.files[file]; ok {
		return f, nil
	}
	if privatePath.MatchString(file) {
		return nil, nil
	}
	entry, err := r.git("ls-tree", "-l", r.head, "--", file)
	if err != nil || !strings.HasPrefix(entry, "100") {
		return nil, err
	}
	if maxBytes > 0 {
		metadata, _, _ := strings.Cut(entry, "\t")
		fields := strings.Fields(metadata)
		if len(fields) != 4 {
			return nil, nil
		}
		size, err := strconv.Atoi(fields[3])
		if err != nil || size > maxBytes {
			return nil, nil
		}
	}
	text, err := r.git("cat-file", "blob", r.head+":"+file)
	if err != nil {
		return nil, err
	}
	f := &change{}
	if len(text) > 0 {
		f.source = strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	}
	if r.paths[file] {
		diff, err := r.diff(r.base, "-U0", "--", file)
		if err != nil {
			return nil, err
		}
		f.pr = linesChanged(diff, len(f.source))
	}
	r.files[file] = f
	return f, nil
}

func (r *gitRepo) collect(s *state, log io.Writer) ([]string, error) {
	all, err := r.diff(r.base, "--name-only", "-z")
	if err != nil {
		return nil, err
	}
	r.paths = map[string]bool{}
	r.files = map[string]*change{}
	for p := range strings.SplitSeq(all, "\x00") {
		if p != "" {
			r.paths[p] = true
		}
	}
	delta, err := r.diff(r.previous, "--name-only", "-z")
	if err != nil {
		return nil, err
	}
	tracked := map[string][]*issue{}
	for i := range s.Issues {
		item := &s.Issues[i]
		if item.Status == "open" {
			tracked[item.File] = append(tracked[item.File], item)
		}
	}
	var patches []string
	skipped, removed := 0, 0
	for file := range strings.SplitSeq(delta, "\x00") {
		if file == "" || (!r.paths[file] && len(tracked) == 0) {
			continue
		}
		if privatePath.MatchString(file) {
			skipped++
			continue
		}
		patch, err := r.diff(r.previous, "-U8", "--", file)
		if err != nil {
			return nil, err
		}
		if !strings.Contains(patch, "\n@@ ") {
			skipped++
			continue
		}
		f, err := r.load(file)
		if err != nil {
			return nil, err
		}
		if f == nil {
			for _, old := range tracked[file] {
				old.Status = "removed"
				removed++
			}
			skipped++
			continue
		}
		if len(f.source) == 0 {
			skipped++
			continue
		}
		edits, err := r.diff(r.previous, "-U0", "--", file)
		if err != nil {
			return nil, err
		}
		f.edits = linesChanged(edits, len(f.source))
		// Verification still needs the deletion when a file returns to its base version.
		f.patch = numbered(patch)
		for line := range f.edits {
			if f.pr[line] {
				patches = append(patches, file)
				break
			}
		}
	}
	s.Skipped = skipped
	if err := json.NewEncoder(log).Encode(map[string]any{"head": r.head, "base": r.base, "previous": r.previous, "files": len(patches), "skipped": skipped}); err != nil {
		return nil, err
	}
	if skipped > 0 && len(patches) == 0 && removed == 0 {
		return nil, errors.New("no eligible text changes to review")
	}
	return patches, nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

func (r *gitRepo) conventions(patches []string) (map[string]string, error) {
	names := map[string]bool{"AGENTS.md": true, "go.mod": true}
	for _, file := range patches {
		if r.index != nil {
			for dir := path.Dir(file); dir != "."; dir = path.Dir(dir) {
				names[path.Join(dir, "AGENTS.md")] = true
			}
		}
		if path.Ext(file) != ".ts" && path.Ext(file) != ".tsx" {
			continue
		}
		for dir := path.Dir(file); ; dir = path.Dir(dir) {
			names[path.Join(dir, "tsconfig.json")] = true
			names[path.Join(dir, "tsconfig.app.json")] = true
			if dir == "." {
				break
			}
		}
	}
	out := map[string]string{}
	for file := range names {
		f, err := r.load(file)
		if err != nil {
			return nil, err
		}
		if f == nil {
			continue
		}
		text := strings.Join(f.source, "\n")
		switch file {
		case "AGENTS.md":
			var rules []string
			for _, line := range f.source {
				if rule.MatchString(line) {
					rules = append(rules, line)
				}
			}
			out[file] = clip(strings.Join(rules, "\n"), 2500)
		case "go.mod":
			out[file] = clip(text, 100)
		default:
			out[file] = clip(text, 1200)
		}
	}
	return out, nil
}

type location struct {
	file string
	line int
}

// Track exact text so a clipped line does not hide the complete source.
type sourceLines map[location]string

func (shown sourceLines) add(file string, start int, text string) {
	for line := range strings.SplitSeq(text, "\n") {
		key := location{file, start}
		if len(line) > len(shown[key]) {
			shown[key] = line
		}
		start++
	}
}

var numberedLine = regexp.MustCompile(`^([0-9]+)[+ ](.*)$`)

func (shown sourceLines) addNumbered(file, text string) {
	for line := range strings.SplitSeq(text, "\n") {
		if m := numberedLine.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			shown[location{file, n}] = m[2]
		}
	}
}

// Use the nearest declaration above a hunk, even outside the patch.
func (f *change) symbols() []string {
	var names []string
	add := func(name string) {
		if len(names) < 4 && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, line := range slices.Sorted(maps.Keys(f.edits)) {
		if !f.edits[line-1] {
			for i := line - 1; i >= max(0, line-100); i-- {
				if match := changedSymbol.FindStringSubmatch(f.source[i]); match != nil {
					add(match[1])
					break
				}
			}
		}
		for _, match := range call.FindAllStringSubmatch(f.source[line-1], 3) {
			if match[1] != "return" && match[1] != "require" {
				add(match[1])
			}
		}
		if len(names) == 4 {
			break
		}
	}
	return names
}

// Search the reviewed tree once. Share the excerpt budget across symbols
// so a common name cannot crowd out another change's guard or caller.
func (r *gitRepo) references(symbols []string, shown sourceLines) ([]string, error) {
	var names []string
	for _, name := range symbols {
		if !identifier.MatchString(name) || slices.Contains(names, name) {
			continue
		}
		names = append(names, name)
		if len(names) == 12 {
			break
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	// One pattern avoids repeated scans of long lines. All names passed
	// the identifier check, so none contain expression operators.
	pattern := strings.Join(names, "|")
	args := []string{"grep", "-I", "-n", "-z", "-E", "-w", "-e", pattern, r.head, "--", "*.go", "*.ts", "*.tsx", "*.js", "*.jsx", "*.mjs", "*.cjs",
		"*.mts", "*.cts", "*.py", "*.rb", "*.rs", "*.java", "*.sql", "*.proto",
		":(exclude,glob)**/node_modules/**", ":(exclude,glob)**/.yarn/**", ":(exclude,glob)**/vendor/**"}
	matches, err := r.git(args...)
	if err != nil {
		return nil, err
	}

	matchName := regexp.MustCompile(`\b(?:` + pattern + `)\b`)
	definitions, uses := map[string][]location{}, map[string][]location{}
	for hit := range strings.SplitSeq(matches, "\n") {
		file, rest, ok := strings.Cut(strings.TrimPrefix(hit, r.head+":"), "\x00")
		if !ok || privatePath.MatchString(file) {
			continue
		}
		number, text, _ := strings.Cut(rest, "\x00")
		line, err := strconv.Atoi(number)
		if err != nil || line < 1 {
			continue
		}
		decl := changedSymbol.FindStringSubmatch(text)
		for _, name := range matchName.FindAllString(text, 12) {
			group := uses
			if decl != nil && decl[1] == name {
				group = definitions
			}
			group[name] = append(group[name], location{file, line})
		}
	}
	var hits []string
	for {
		before := len(hits)
		for _, group := range []map[string][]location{definitions, uses} {
			for _, name := range names {
				hit, remaining, err := r.nextReference(group[name], shown)
				if err != nil {
					return nil, err
				}
				group[name] = remaining
				if hit != "" {
					hits = append(hits, hit)
				}
				if len(hits) == 12 {
					return hits, nil
				}
			}
		}
		if len(hits) == before {
			return hits, nil
		}
	}
}

func (r *gitRepo) nextReference(matches []location, shown sourceLines) (string, []location, error) {
	for i, loc := range matches {
		f, err := r.load(loc.file)
		if err != nil {
			return "", nil, err
		}
		if f == nil || loc.line > len(f.source) || shown[loc] == f.source[loc.line-1] {
			continue
		}
		lo, hi := max(0, loc.line-4), min(len(f.source), loc.line+10)
		// Avoid returning only a long line before the actual match.
		if len(strings.Join(f.source[lo:loc.line], "\n")) > 1000 {
			lo = loc.line - 1
		}
		text := clip(strings.Join(f.source[lo:hi], "\n"), 1000)
		shown.add(loc.file, lo+1, text)
		return fmt.Sprintf("%s:%d\n%s", loc.file, lo+1, text), matches[i+1:], nil
	}
	return "", nil, nil
}
