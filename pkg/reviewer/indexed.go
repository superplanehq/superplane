package reviewer

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

type diagnostic struct {
	Check   string `json:"check"`
	Code    string `json:"code"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	Message string `json:"message"`
}

type diagnosticInput struct {
	Base       string       `json:"base"`
	Head       string       `json:"head"`
	BaseChecks []string     `json:"base_checks"`
	Before     []diagnostic `json:"before"`
	After      []diagnostic `json:"after"`
}

func (r *gitRepo) diagnostics(in *diagnosticInput) ([]map[string]any, error) {
	if in == nil || in.Base != r.base || in.Head != r.head {
		return nil, nil
	}
	type key struct{ check, code, file, message string }
	fingerprint := func(d diagnostic) key {
		return key{d.Check, d.Code, d.File, strings.Join(strings.Fields(d.Message), " ")}
	}
	before := map[key]bool{}
	for _, d := range in.Before {
		before[fingerprint(d)] = true
	}
	var evidence []map[string]any
	for _, d := range in.After[:min(200, len(in.After))] {
		if before[fingerprint(d)] || d.Check == "" || d.Message == "" || !r.paths[d.File] || d.Line < 1 {
			continue
		}
		f, err := r.load(d.File)
		if err != nil {
			return nil, err
		}
		if f == nil || d.Line > len(f.source) {
			continue
		}
		evidence = append(evidence, map[string]any{
			"file": d.File, "line": d.Line, "code": clip(d.Code, 80), "check": clip(d.Check, 120), "message": clip(d.Message, 1000),
			"matched_baseline": slices.Contains(in.BaseChecks, d.Check),
		})
		before[fingerprint(d)] = true
	}
	return evidence, nil
}

const indexedDiscovery = discover + `
Start from the author's intended behavior and compare the actual base and head.
Work through the changed code in execution order. For each changed boundary,
trace what enters it, what it returns or stores, and what real consumers expect.
Look at old lines as well as added lines. A missing call, guard or operand can
be the cause. When a candidate depends on another file, name the caller,
consumer, or guard so the verifier can find it. Read trusted diagnostics as evidence. A diagnostic without a
matched baseline is only a clue. Attribute any reported failure to this PR.
Check additional source excerpts before assuming a symbol or guard is missing.
Use the supplied focus to spend more time on the most relevant defect class.
Return all distinct material bugs you can substantiate. Do not fill a quota.
`

const verifyIndexedInstructions = verify + `
Use the numbered primary and supporting evidence. Cite an exact source line.
Assign impact from affected users or operations independently of confidence.
Do not lower an evidenced serious impact solely because the scenario is rare.
Keep findings that independently meet the evidence standard.
`

type reviewPatch struct {
	file, text string
}

func splitPatch(file, patch string, limit int) ([]reviewPatch, bool) {
	var result []reviewPatch
	var text strings.Builder
	header := ""
	limited := false
	for line := range strings.SplitSeq(strings.TrimSuffix(patch, "\n"), "\n") {
		if len(line) > limit-1024 {
			if text.Len() > 0 {
				result = append(result, reviewPatch{file, text.String()})
				text.Reset()
			}
			limited = true
			continue
		}
		if text.Len()+len(line)+1 > limit {
			result = append(result, reviewPatch{file, text.String()})
			text.Reset()
			if !strings.HasPrefix(line, "@@ ") {
				text.WriteString(header + "\n")
			}
		}
		if strings.HasPrefix(line, "@@ ") {
			header = line
		}
		text.WriteString(line + "\n")
	}
	if text.Len() > 0 {
		result = append(result, reviewPatch{file, text.String()})
	}
	return result, limited
}

func reviewFocus(patches map[string]string) (string, int) {
	tests := []struct {
		terms []string
		focus string
	}{
		{[]string{"mutex", "transaction", "retry", "async ", "await ", "concurrency", "lock(", " goroutine", "go func", "idempot", "parallel", "queue"}, "State transitions, overlapping operations, retries, cleanup and ordering"},
		{[]string{"json:", "interface ", "struct ", "deserialize", "parse(", "props", "proto", "schema", "permission", "redact", "validate"}, "Contract compatibility, data handling, guards and unchanged callers"},
		{[]string{".tsx", "setstate", "onchange", "render(", "useeffect", "onclick", "usequery"}, "Frontend state, input validation, async errors and observable behavior"},
	}
	best, score := "", 0
	for _, check := range tests {
		n := 0
		for file, text := range patches {
			text = strings.ToLower(file + "\n" + text)
			for _, term := range check.terms {
				n += strings.Count(text, term)
			}
		}
		if n > score {
			best, score = check.focus, n
		}
	}
	return best, score
}

func (r *gitRepo) discoverIndexed(paths []string, common map[string]any, in *diagnosticInput, c *client, s *state) ([]candidate, error) {
	indexStart := time.Now()
	if err := r.index.build(); err == nil {
		r.index.built = true
	} else if r.ctx.Err() != nil {
		return nil, r.ctx.Err()
	} else {
		r.index.degraded = true
	}
	indexSeconds := time.Since(indexStart).Seconds()
	diagnostics, err := r.diagnostics(in)
	if err != nil {
		return nil, err
	}
	common["diagnostics"] = diagnostics
	slices.SortFunc(paths, func(a, b string) int { return cmp.Or(cmp.Compare(path.Dir(a), path.Dir(b)), cmp.Compare(a, b)) })
	var chunks []reviewPatch
	for _, file := range paths {
		parts, limited := splitPatch(file, r.files[file].patch, 24000)
		s.Limited = s.Limited || limited
		chunks = append(chunks, parts...)
	}
	var items []candidate
	var specialist map[string]any
	risk := 0
	initial := c.remaining
	for len(chunks) > 0 {
		batch := map[string]string{}
		bytes := 0
		for len(chunks) > 0 && bytes+len(chunks[0].text) <= 24000 && len(batch) < 10 {
			part := chunks[0]
			chunks = chunks[1:]
			batch[part.file] += part.text
			bytes += len(part.text)
		}
		request, err := r.indexedPayload(common, batch)
		if err != nil {
			return nil, err
		}
		request["focus"] = "General correctness, behavior changes, edge cases and failure paths"
		found, err := r.indexedCandidates(c, request)
		if errors.Is(err, errReviewBudget) {
			s.Limited = true
			break
		}
		if err != nil {
			return nil, err
		}
		items = append(items, found...)
		if focus, score := reviewFocus(batch); score > risk && bytes < 18000 {
			risk = score
			specialist = maps.Clone(request)
			specialist["focus"] = focus
		}
		if len(chunks) > 0 && c.remaining < initial/3 {
			s.Limited = true
			break
		}
	}
	if specialist != nil && c.remaining > initial/2 {
		found, err := r.indexedCandidates(c, specialist)
		if err != nil && !errors.Is(err, errReviewBudget) {
			return nil, err
		}
		items = append(items, found...)
	}
	return items, json.NewEncoder(c.diagnostics).Encode(map[string]any{
		"index_seconds":               indexSeconds,
		"index_and_discovery_seconds": time.Since(r.index.started).Seconds(), "diagnostics": len(diagnostics), "indexed_occurrences": r.index.occurrences,
		"reviewed_files": len(paths), "unreviewed_batches": len(chunks),
	})
}

func (r *gitRepo) indexedPayload(common map[string]any, patches map[string]string) (map[string]any, error) {
	payload := maps.Clone(common)
	addBatchDiagnostics(payload, patches)
	shown := sourceLines{}
	head := map[string]string{}
	var names []string
	var seeds [][]string
	files := slices.Sorted(maps.Keys(patches))
	perFile := 10000 / max(1, len(files))
	for _, name := range files {
		patch := patches[name]
		shown.addNumbered(name, patch)
		f := r.files[name]
		seeds = append(seeds, r.index.seeds(name, f, patch))
		lines := patchLines(patch)
		for _, line := range lines[:min(2, len(lines))] {
			scope := r.index.enclosing(name, f, line)
			start := max(scope.start, line-28)
			end := min(scope.end, line+37)
			excerpt := clip(strings.Join(f.source[start-1:end], "\n"), perFile/2)
			head[fmt.Sprintf("%s:%d", name, start)] = excerpt
			shown.add(name, start, excerpt)
		}
	}
	for rank := range 24 {
		for _, group := range seeds {
			if rank < len(group) {
				names = addSearchName(names, group[rank])
			}
		}
	}
	refs, err := r.index.references(names, files, shown, 10)
	payload["patches"], payload["head"], payload["references"] = patches, head, refs

	return payload, err
}

func patchLines(patch string) []int {
	var lines []int
	for row := range strings.SplitSeq(patch, "\n") {
		if n, _, ok := strings.Cut(row, "+"); ok {
			if line, err := strconv.Atoi(n); err == nil && line > 0 {
				lines = append(lines, line)
			}
		}
	}
	return lines
}

func (r *gitRepo) indexedCandidates(c *client, payload map[string]any) ([]candidate, error) {
	c.instructions = indexedDiscovery
	c.outputLimit = indexedOutputLimit(c.effort)
	var answer struct{ Candidates []candidate }
	if err := c.ask(r.ctx, "candidates", payload, &answer); err != nil {
		return nil, err
	}
	for i := range answer.Candidates {
		item := &answer.Candidates[i]
		item.Root = strings.ToLower(item.Root)
	}
	return answer.Candidates, nil
}

func consolidateProposals(items []candidate) []candidate {
	type key struct {
		file, description, root string
		line                    int
	}
	seen := map[key]bool{}
	var result []candidate
	for _, item := range items {
		k := key{item.File, strings.Join(strings.Fields(item.Description), " "), item.Root, item.Start}
		if !seen[k] {
			result = append(result, item)
			seen[k] = true
		}
	}
	return result
}

func relevantPatch(patch string, line int) string {
	var selected string
	var distance = int(^uint(0) >> 1)
	for _, hunk := range splitHunks(patch) {
		lines := patchLines(hunk)
		for _, n := range lines {
			d := max(n-line, line-n)
			if d < distance {
				distance, selected = d, hunk
			}
		}
		if len(lines) == 0 && selected == "" {
			selected = hunk
		}
	}
	if len(selected) <= 10000 {
		return selected
	}
	rows := strings.Split(selected, "\n")
	best := 0
	for i, row := range rows {
		if strings.HasPrefix(row, fmt.Sprintf("%d+", line)) {
			best = i
			break
		}
	}
	return clip(strings.Join(rows[max(0, best-40):min(len(rows), best+60)], "\n"), 10000)
}

func splitHunks(patch string) []string {
	return strings.Split(strings.ReplaceAll(patch, "\n@@ ", "\n\x00@@ "), "\x00")
}

func repairAnchor(f *change, item candidate, v verdict, patch string, shown sourceLines) int {
	if item.Start < 1 || item.End < item.Start || item.End > len(f.source) || !slices.Contains(patchLines(patch), item.Start) {
		return 0
	}
	found := 0
	for _, line := range patchLines(patch) {
		if f.edits[line] && f.pr[line] && line <= len(f.source) && shown[location{item.File, line}] == f.source[line-1] &&
			strings.TrimSpace(f.source[line-1]) == strings.TrimSpace(v.Quote) {
			if found != 0 {
				return 0
			}
			found = line
		}
	}
	return found
}

func (r *gitRepo) verifyIndexed(items []candidate, count int, common map[string]any, c *client, s *state) ([]verdict, error) {
	decisions := make([]verdict, len(items))
	for offset := 0; offset < len(items); {
		n := 0
		patches := map[string]string{}
		for _, it := range items[offset:min(offset+4, len(items))] {
			if f := r.files[it.File]; f != nil {
				patch := relevantPatch(f.patch, it.Start)
				if earlier, exists := patches[it.File]; exists && earlier != patch {
					break
				}
				patches[it.File] = patch
			}
			n++
		}
		inBatch := max(0, min(n, count-offset))
		batch := items[offset : offset+n]
		payload := maps.Clone(common)
		addBatchDiagnostics(payload, patches)
		vv, err := r.verifyEvidence(batch, inBatch, payload, patches, 12000, c, false)
		if errors.Is(err, errReviewBudget) {
			s.Limited = true
			for i := offset; i < len(items); i++ {
				decisions[i].Decision = "budget_exhausted"
			}
			break
		}
		if err != nil {
			return nil, err
		}
		for i, v := range vv[:inBatch] {
			if v.Decision != "insufficient_context" && v.Decision != "invalid_support" && v.Decision != "invalid_anchor" {
				continue
			}
			if c.remaining > 10000 {
				retryPayload := maps.Clone(payload)
				retryPayload["missing_evidence"] = v.Reason
				retry, err := r.verifyEvidence(batch[i:i+1], 1, retryPayload, map[string]string{batch[i].File: patches[batch[i].File]}, 12000, c, true)
				if err != nil && !errors.Is(err, errReviewBudget) {
					return nil, err
				}
				if err == nil {
					vv[i] = retry[0]
					vv[i].Index = i
				}
			}
			switch vv[i].Decision {
			case "insufficient_context", "invalid_support", "invalid_anchor":
				s.Limited = true
			}
		}
		copy(decisions[offset:], vv)
		offset += n
	}
	return decisions, nil
}

func addBatchDiagnostics(payload map[string]any, patches map[string]string) {
	all, _ := payload["diagnostics"].([]map[string]any)
	delete(payload, "diagnostics")
	var matched []map[string]any
	for _, item := range all {
		if patches[item["file"].(string)] != "" {
			matched = append(matched, item)
		}
	}
	payload["new_ci_diagnostics"] = matched[:min(20, len(matched))]
}

func indexedOutputLimit(effort string) int {
	switch effort {
	case "high":
		return 12000
	case "medium":
		return 8000
	default:
		return 6000
	}
}
