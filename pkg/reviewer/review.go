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
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/spf13/pflag"
)

type Finding struct {
	Priority    string `json:"priority"`
	Title       string `json:"title"`
	File        string `json:"file"`
	Start       int    `json:"start_line"`
	End         int    `json:"end_line"`
	Description string `json:"description"`
	Suggestion  string `json:"suggestion"`
}

type candidate struct {
	RelatedFile string   `json:"related_file"`
	RelatedLine int      `json:"related_line"`
	Root        string   `json:"root"`
	Category    string   `json:"category"`
	Priority    string   `json:"priority"`
	Title       string   `json:"title"`
	File        string   `json:"file"`
	Start       int      `json:"start_line"`
	End         int      `json:"end_line"`
	Description string   `json:"description"`
	Symbols     []string `json:"symbols"`
}

type verdict struct {
	SupportQuote string `json:"support_quote"`
	Index        int    `json:"index"`
	Priority     string `json:"priority"`
	Suggestion   string `json:"suggestion"`
	Decision     string `json:"decision"`
	Prior        string `json:"prior"`
	Reason       string `json:"reason"`
	Confidence   string `json:"confidence"`
	Quote        string `json:"quote"`
	FixFile      string `json:"fix_file"`
}

type issue struct {
	candidate
	Status     string `json:"status"`
	Suggestion string `json:"suggestion"`
}

type state struct {
	Version int     `json:"version"`
	Scope   string  `json:"scope"`
	Head    string  `json:"head"`
	Base    string  `json:"base"`
	Skipped int     `json:"skipped,omitempty"`
	Issues  []issue `json:"issues"`
}

type input struct {
	Intent  string                             `json:"intent"`
	Context *struct{ Base, Head, Text string } `json:"context"`
}

var changedSymbol = regexp.MustCompile(`\b(?:func(?:\s+\([^)]*\))?|function|class|interface|type|def|export const)\s+([a-zA-Z_]\w{5,79})\b`)

var validRoot = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,119}$`)

// Run keeps stdout limited to verified findings. Supply an executor to run offline.
func Run(ctx context.Context, args []string, out, log io.Writer, executor Executor) error {
	start := time.Now()
	flags := pflag.NewFlagSet("runner review", pflag.ContinueOnError)
	flags.SetOutput(log)
	repo := flags.String("repo", ".", "trusted Git repository")
	base := flags.String("base", "", "base revision (required)")
	head := flags.String("head", "HEAD", "head revision")
	file := flags.String("state", "", "private incremental state file")
	scope := flags.String("scope", "", "stable repository and PR identity")
	dismiss := flags.StringArray("dismiss", nil, "dismiss a finding by root")
	data := flags.String("input", "", "JSON intent and optional graph")
	model := flags.String("model", "", "local OpenAI model (Factory selects the model for a task)")
	effort := flags.String("effort", "medium", "local reasoning effort")
	threshold := flags.String("threshold", "P2", "lowest priority to include (P0 to P3)")
	budget := flags.Int("max-tokens", 200000, "total token budget")
	trace := flags.Bool("trace", false, "include private candidate outcomes in diagnostics")
	dryRun := flags.Bool("dry-run", false, "read state without advancing it")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return nil
		}
		return err
	}
	if *base == "" || flags.NArg() != 0 {
		return errors.New("specify --base and named flags only")
	}
	if !slices.Contains([]string{"P0", "P1", "P2", "P3"}, *threshold) || !slices.Contains([]string{"low", "medium", "high"}, *effort) || *budget <= 0 {
		return errors.New("invalid priority, effort or token budget")
	}
	if (*file != "" && *scope == "") || (*file == "" && len(*dismiss) > 0) {
		return errors.New("use --state with --scope for incremental reviews and dismissals")
	}
	var in input
	if *data != "" {
		raw, err := os.ReadFile(*data)
		if err != nil {
			return err
		}
		if json.Unmarshal(raw, &in) != nil {
			return errors.New("invalid review input")
		}
	}
	s := state{Scope: *scope, Version: 1, Issues: []issue{}}
	if *file != "" {
		lock := flock.New(*file + ".lock")
		ok, err := lock.TryLockContext(ctx, 100*time.Millisecond)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("review state is locked")
		}
		defer lock.Unlock()
		raw, err := os.ReadFile(*file)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil {
			var saved state
			if json.Unmarshal(raw, &saved) != nil || saved.Scope != s.Scope || saved.Version != s.Version || saved.Issues == nil {
				return errors.New("invalid review state or scope")
			}
			s = saved
		}
	}
	for _, root := range *dismiss {
		i := s.find(root)
		if i < 0 {
			return errors.New("unknown dismissal ID")
		}
		s.Issues[i].Status = "dismissed"
	}
	r := gitRepo{ctx: ctx, dir: *repo}
	if err := r.resolve(*base, *head, &s); err != nil {
		return err
	}
	results := []Finding{}
	if r.head != s.Head {
		if executor == nil {
			var err error
			executor, err = newExecutor(*model)
			if err != nil {
				return err
			}
		}
		c := client{executor: executor, effort: *effort, remaining: *budget, diagnostics: log, trace: *trace}
		findings, err := r.review(&s, in, &c, *threshold)
		if err != nil {
			return err
		}
		results = append(results, findings...)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := json.NewEncoder(log).Encode(map[string]float64{"elapsed": time.Since(start).Seconds()}); err != nil {
		return err
	}
	if err := json.NewEncoder(out).Encode(results); err != nil {
		return err
	}
	if *file == "" || *dryRun {
		return nil
	}
	s.Head, s.Base = r.head, r.base
	return s.save(*file)
}

func (s *state) find(root string) int {
	return slices.IndexFunc(s.Issues, func(i issue) bool { return i.Root == root })
}

func (s *state) save(file string) error {
	f, err := os.CreateTemp(filepath.Dir(file), ".review-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), file)
}

func (r *gitRepo) review(s *state, in input, c *client, threshold string) ([]Finding, error) {
	common := map[string]any{"intent": clip(in.Intent, 6000)}
	if graph := in.Context; graph != nil {
		if graph.Base != r.previous || graph.Head != r.head || graph.Text == "" || clip(graph.Text, 48000) != graph.Text {
			return nil, errors.New("invalid graph context for these revisions")
		}
		common["code_graph"] = graph.Text
	}
	paths, err := r.collect(s, c.diagnostics)
	if err != nil {
		return nil, err
	}
	if len(r.files) == 0 {
		return nil, nil
	}
	history := []map[string]string{}
	var checks []candidate
	for _, i := range s.Issues {
		history = append(history, map[string]string{"root": i.Root, "file": i.File, "status": i.Status, "description": i.Description})
		// A caller can restore a guard without changing the original finding's file.
		if i.Status == "open" {
			checks = append(checks, i.candidate)
		}
	}
	if len(paths)+len(checks) == 0 {
		return nil, nil
	}
	common["history"] = history
	common["conventions"], err = r.conventions(paths)
	if err != nil {
		return nil, err
	}
	proposed, err := r.discover(paths, common, c)
	if err != nil || len(proposed)+len(checks) == 0 {
		return nil, err
	}
	items := append(proposed, checks...)
	decisions, err := r.verify(items, len(proposed), common, c)
	if err != nil {
		return nil, err
	}
	results := r.decide(s, items, len(proposed), decisions, threshold)
	if c.trace {
		enc := json.NewEncoder(c.diagnostics)
		for i, item := range proposed {
			if err := enc.Encode(map[string]any{
				"candidate": i, "root": item.Root, "file": item.File, "line": item.Start,
				"related_file": item.RelatedFile, "related_line": item.RelatedLine,
				"outcome": decisions[i].Decision,
			}); err != nil {
				return nil, err
			}
		}
	}
	return results, nil
}

func (r *gitRepo) discover(paths []string, payload map[string]any, c *client) ([]candidate, error) {
	// Give small production changes the first share of the excerpt budget.
	slices.SortStableFunc(paths, func(a, b string) int {
		isTest := func(p string) bool { return strings.Contains(p, "test") || strings.Contains(p, "spec") }
		if isTest(a) != isTest(b) {
			if isTest(a) {
				return 1
			}
			return -1
		}
		return cmp.Compare(len(r.files[a].patch), len(r.files[b].patch))
	})
	var items []candidate
	for len(paths) > 0 {
		patches, excerpts := map[string]string{}, map[string]string{}
		shown := sourceLines{}
		size, budget := 0, 40000
		var symbols []string
		for len(paths) > 0 {
			file := paths[0]
			f := r.files[file]
			if len(f.patch) > 120000 {
				return nil, errors.New("patch exceeds the review context limit")
			}
			if size+len(f.patch) > 120000 {
				break
			}
			paths = paths[1:]
			size += len(f.patch)
			patches[file] = f.patch
			shown.addNumbered(file, f.patch)
			symbols = append(symbols, f.symbols()...)
			if budget < 1200 {
				continue
			}
			lo, hi := 0, len(f.source)
			if hi > 700 || len(f.patch) >= 4000 {
				for n := range f.edits {
					if n < hi {
						hi = n
					}
				}
				lo = max(0, hi-45)
				hi = min(len(f.source), lo+110)
			}
			snippet := clip(strings.Join(f.source[lo:hi], "\n"), budget)
			excerpts[fmt.Sprintf("%s:%d", file, lo+1)] = snippet
			shown.add(file, lo+1, snippet)
			budget -= len(snippet)
		}
		refs, err := r.references(symbols, shown)
		if err != nil {
			return nil, err
		}
		payload["patches"], payload["head"], payload["references"] = patches, excerpts, refs
		var reply struct{ Candidates []candidate }
		if err := c.ask(r.ctx, "candidates", payload, &reply); err != nil {
			return nil, err
		}
		for _, item := range reply.Candidates {
			item.Root = strings.ToLower(item.Root)
			items = append(items, item)
		}
	}
	return items, nil
}

func (r *gitRepo) verify(items []candidate, count int, payload map[string]any, c *client) ([]verdict, error) {
	var decisions []verdict
	for len(items) > 0 {
		n := min(8, len(items))
		budget := 120000
		patches := map[string]string{}
		for i, item := range items[:n] {
			f := r.files[item.File]
			if f == nil || f.patch == "" || patches[item.File] != "" {
				continue
			}
			if len(f.patch) > budget {
				n = i
				break
			}
			budget -= len(f.patch)
			patches[item.File] = f.patch
		}
		if n == 0 {
			return nil, errors.New("patch exceeds the review context limit")
		}
		batch, err := r.verifyBatch(items[:n], count, payload, patches, budget, c)
		if err != nil {
			return nil, err
		}
		decisions = append(decisions, batch...)
		items, count = items[n:], max(0, count-n)
	}
	return decisions, nil
}

func (r *gitRepo) verifyBatch(items []candidate, count int, payload map[string]any, patches map[string]string, budget int, c *client) ([]verdict, error) {
	type entry struct {
		candidate
		Kind  string `json:"kind"`
		Index int    `json:"index"`
	}
	entries := make([]entry, len(items))
	excerpts := map[string]string{}
	shown := sourceLines{}
	slots := len(items)
	for _, item := range items[:min(count, len(items))] {
		if item.RelatedFile != "" {
			slots++
		}
	}
	include := func(file string, line int) {
		if f := r.files[file]; f != nil {
			lo, snippet := f.excerpt(line, 40000/slots)
			excerpts[fmt.Sprintf("%s:%d", file, lo+1)] = snippet
			shown.addNumbered(file, snippet)
		}
	}
	crossFile := false
	for i, item := range items {
		kind := "candidate"
		if i >= count {
			kind = "check"
		}
		entries[i] = entry{item, kind, i}
		f := r.files[item.File]
		if kind == "check" || (item.Priority == "P0" && r.paths[item.File] && (f == nil || len(f.edits) == 0)) {
			if _, err := r.load(item.File); err != nil {
				return nil, err
			}
			crossFile = true
		}
		include(item.File, item.Start)
		// Only revisit files already loaded from Git. Never open a model-supplied path.
		if i < count && item.RelatedFile != "" {
			include(item.RelatedFile, item.RelatedLine)
		}
	}
	// Keep small companion changes in view. History checks can need the
	// entire remaining budget to find a fix outside the reported file.
	if !crossFile {
		budget = min(budget, 12000)
	}
	for _, name := range slices.Sorted(maps.Keys(r.files)) {
		patch := r.files[name].patch
		if patch != "" && patches[name] == "" && len(patch) <= budget {
			patches[name] = patch
			budget -= len(patch)
		}
	}
	for file, patch := range patches {
		shown.addNumbered(file, patch)
	}
	var symbols []string
	for _, item := range items {
		symbols = append(symbols, item.Symbols[:min(3, len(item.Symbols))]...)
	}
	refs, err := r.references(symbols, shown)
	if err != nil {
		return nil, err
	}
	payload["head"], payload["patches"], payload["references"], payload["items"] = excerpts, patches, refs, entries
	var response struct{ Verdicts []verdict }
	if err := c.ask(r.ctx, "verdicts", payload, &response); err != nil {
		return nil, err
	}
	vv := response.Verdicts
	if len(vv) != len(items) {
		return nil, errors.New("incomplete verification")
	}
	slices.SortFunc(vv, func(a, b verdict) int { return cmp.Compare(a.Index, b.Index) })
	for i, v := range vv {
		if i != v.Index {
			return nil, errors.New("duplicate or invalid verification index")
		}
		if i < count && (v.Decision == "report" || v.Decision == "regression") {
			if !r.supported(&items[i], v, shown) {
				vv[i].Decision = "invalid_support"
			}
		}
		if v.Decision == "fixed" && patches[v.FixFile] == "" {
			vv[i].Decision = "open"
		}
	}
	return vv, nil
}

// Only accept a unique supporting quote in the verifier's source window.
func (r *gitRepo) supported(item *candidate, v verdict, shown sourceLines) bool {
	if item.RelatedFile == "" {
		return item.RelatedLine == 0 && (v.SupportQuote == "" || v.SupportQuote == v.Quote)
	}
	f := r.files[item.RelatedFile]
	quote := strings.TrimSpace(v.SupportQuote)
	if f == nil || item.RelatedLine < 1 || item.RelatedLine > len(f.source) || quote == "" || quote == strings.TrimSpace(v.Quote) {
		return false
	}
	found := 0
	for n := max(1, item.RelatedLine-3); n <= min(len(f.source), item.RelatedLine+3); n++ {
		text := shown[location{item.RelatedFile, n}]
		if text != f.source[n-1] || strings.TrimSpace(text) != quote {
			continue
		}
		if found != 0 {
			return false
		}
		found = n
	}
	if found == 0 {
		return false
	}
	item.RelatedLine = found
	return true
}

// Keep the cited line in view when several files share the excerpt budget.
func (f *change) excerpt(start, limit int) (int, string) {
	anchor := min(max(start, 1)-1, len(f.source))
	lo, hi := 0, len(f.source)
	before := 0
	for n := anchor - 1; n >= lo; n-- {
		before += len(f.source[n]) + 10
		if before > limit/2 {
			lo = n + 1
			break
		}
	}
	var b strings.Builder
	for n := lo; n < hi && b.Len() < limit; n++ {
		fmt.Fprintf(&b, "%d %s\n", n+1, f.source[n])
	}
	return lo, clip(b.String(), limit)
}

func (f *change) evidence(item candidate, v verdict) int {
	if item.Start < 1 || item.End < item.Start || item.End > len(f.source) {
		return 0
	}
	quote := strings.TrimSpace(v.Quote)
	// Repair an off-by-one citation only for an unambiguous full source line.
	lo, hi := item.Start, item.End
	if len(quote) >= 12 {
		lo, hi = max(1, lo-1), min(len(f.source), hi+1)
	}
	found := 0
	for n := lo; n <= hi; n++ {
		if f.pr[n] && (v.Priority == "P0" || f.edits[n]) && strings.TrimSpace(f.source[n-1]) == quote {
			if found != 0 {
				return 0
			}
			found = n
		}
	}
	return found
}

func (f *change) provesFix(quote string) bool {
	quote = strings.TrimSpace(quote)
	// A deletion has no new line to cite. Reject a removed quote that still exists elsewhere.
	for line := range strings.SplitSeq(f.patch, "\n") {
		if removed, ok := strings.CutPrefix(line, "-"); ok && strings.TrimSpace(removed) == quote {
			return !slices.ContainsFunc(f.source, func(s string) bool { return strings.TrimSpace(s) == quote })
		}
	}
	for n := range f.edits {
		if strings.TrimSpace(f.source[n-1]) == quote {
			return true
		}
	}
	return false
}

func (r *gitRepo) decide(s *state, items []candidate, count int, vv []verdict, threshold string) []Finding {
	fresh := map[string]int{}
	type claim struct {
		file, description string
		line              int
	}
	seen := map[claim]string{}
	for i, item := range items {
		v := vv[i]
		f := r.files[item.File]
		verified := f != nil && v.Confidence == "high" && strings.TrimSpace(v.Quote) != "" && strings.TrimSpace(v.Reason) != ""
		if i >= count {
			if fix := r.files[v.FixFile]; verified && v.Decision == "fixed" && fix != nil && fix.provesFix(v.Quote) {
				s.Issues[s.find(item.Root)].Status = "resolved"
			}
			continue
		}
		if v.Decision != "report" && v.Decision != "regression" {
			continue
		}
		if !verified || !validRoot.MatchString(item.Root) || strings.TrimSpace(item.Title) == "" || strings.TrimSpace(item.Description) == "" {
			vv[i].Decision = "unverified"
			continue
		}
		if v.Priority > threshold {
			vv[i].Decision = "below_threshold"
			continue
		}
		line := f.evidence(item, v)
		if line == 0 {
			vv[i].Decision = "invalid_anchor"
			continue
		}
		// Some verifiers echo the candidate root even on the first review.
		root := cmp.Or(strings.ToLower(v.Prior), item.Root)
		if prior := s.find(root); prior >= 0 {
			if s.Issues[prior].Status == "open" || v.Decision != "regression" || !f.edits[line] {
				vv[i].Decision = "history"
				continue
			}
		} else if root != item.Root || v.Decision == "regression" {
			vv[i].Decision = "invalid_prior"
			continue
		}
		key := claim{item.File, strings.Join(strings.Fields(item.Description), " "), line}
		if other, ok := seen[key]; ok {
			root = other
		}
		seen[key] = root
		if earlier, ok := fresh[root]; ok {
			if vv[earlier].Priority <= v.Priority {
				vv[i].Decision = "duplicate"
				continue
			}
			vv[earlier].Decision = "duplicate"
		}
		items[i].Start, items[i].End, items[i].Root, items[i].Priority = line, line, root, v.Priority
		fresh[root] = i
	}
	results := make([]Finding, 0, len(fresh))
	for root, index := range fresh {
		item := issue{items[index], "open", vv[index].Suggestion}
		if i := s.find(root); i >= 0 {
			s.Issues[i] = item
		} else {
			s.Issues = append(s.Issues, item)
		}
		results = append(results, Finding{item.Priority, item.Title, item.File, item.Start, item.End, item.Description, item.Suggestion})
	}
	slices.SortFunc(results, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.Priority, b.Priority), cmp.Compare(a.File, b.File), cmp.Compare(a.Start, b.Start), cmp.Compare(a.Title, b.Title))
	})
	return results
}
