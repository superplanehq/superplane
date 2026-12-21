package reviewer

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tree "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/java"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/python"
	"github.com/odvcencio/gotreesitter/grammars/ruby"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
)

var (
	searchName   = regexp.MustCompile(`^[A-Za-z_][A-Za-z_0-9]{1,79}$`)
	words        = regexp.MustCompile(`[A-Za-z_][A-Za-z_0-9]*`)
	ignoredNames = strings.Fields("if else for while var let const interface func function true false nil null none new this self return err error string int bool map type import package public private static export from async await test require default log context")
)

type declaration struct {
	start, end int
	name       string
}

type sourceIndex struct {
	repo         *gitRepo
	hits         map[string][]location
	searched     map[string]bool
	declarations map[string][]declaration
	started      time.Time
	degraded     bool
	ranking      string
	occurrences  int
	scanComplete bool
}

func newSourceIndex(repo *gitRepo) *sourceIndex {
	return &sourceIndex{repo: repo, hits: make(map[string][]location), searched: make(map[string]bool), declarations: make(map[string][]declaration), started: time.Now()}
}

func indexLanguage(file string) *tree.Language {
	switch path.Ext(file) {
	case ".ts", ".mts", ".cts":
		return typescript.Language()
	case ".tsx":
		return tsx.Language()
	case ".js", ".jsx", ".mjs", ".cjs":
		return javascript.Language()
	case ".java":
		return java.Language()
	case ".py":
		return python.Language()
	case ".rb":
		return ruby.Language()
	}
	return nil
}

func (idx *sourceIndex) scopes(file string, f *change) []declaration {
	if scopes, ok := idx.declarations[file]; ok {
		return scopes
	}
	var scopes []declaration
	defer func() { idx.declarations[file] = scopes }()
	source := strings.Join(f.source, "\n")
	if len(source) > 256<<10 {
		idx.degraded = true
		return nil
	}
	if path.Ext(file) == ".go" {
		set := token.NewFileSet()
		parsed, err := parser.ParseFile(set, file, source, parser.SkipObjectResolution)
		if err != nil {
			idx.degraded = true
			return nil
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			var name string
			switch decl := n.(type) {
			case *ast.FuncDecl:
				name = decl.Name.Name
			case *ast.TypeSpec:
				name = decl.Name.Name
			case *ast.ValueSpec:
				if len(decl.Names) != 0 {
					name = decl.Names[0].Name
				}
			}
			if name != "" {
				scopes = append(scopes, declaration{set.PositionFor(n.Pos(), false).Line, set.PositionFor(n.End(), false).Line, name})
			}
			return true
		})
		return scopes
	}
	language := indexLanguage(file)
	if language == nil {
		return nil
	}
	parser := tree.NewParser(language)
	parser.SetTimeoutMicros(100000)
	parsed, err := parser.Parse([]byte(source))
	if err != nil || parsed == nil {
		idx.degraded = true
		return nil
	}
	defer parsed.Release()
	if parsed.ParseStoppedEarly() || parsed.RootNode().HasError() {
		idx.degraded = true
	}
	var walk func(*tree.Node, int)
	walk = func(node *tree.Node, depth int) {
		if node == nil || depth > 128 {
			return
		}
		switch node.Type(language) {
		case "function_declaration", "generator_function_declaration", "function_definition", "method_declaration", "method_definition", "class_declaration", "class_definition", "interface_declaration", "type_alias_declaration", "variable_declarator", "method", "class":
			if name := node.ChildByFieldName("name", language); name != nil {
				scopes = append(scopes, declaration{int(node.StartPoint().Row) + 1, int(node.EndPoint().Row) + 1, source[name.StartByte():name.EndByte()]})
			}
		}
		for i := range node.NamedChildCount() {
			walk(node.NamedChild(i), depth+1)
		}
	}
	walk(parsed.RootNode(), 0)
	return scopes
}

func (idx *sourceIndex) enclosing(file string, f *change, line int) declaration {
	best := declaration{max(1, line-8), min(len(f.source), line+12), ""}
	for _, scope := range idx.scopes(file, f) {
		if scope.start <= line && scope.end >= line &&
			(best.name == "" || scope.end-scope.start < best.end-best.start) {
			best = scope
		}
	}
	return best
}

var (
	camelBoundary   = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	acronymBoundary = regexp.MustCompile(`([A-Z])([A-Z][a-z])`)
)

func fieldAliases(name string) []string {
	if name == "" {
		return nil
	}
	lowerFirst := strings.ToLower(name[:1]) + name[1:]
	snake := strings.ToLower(camelBoundary.ReplaceAllString(acronymBoundary.ReplaceAllString(name, "${1}_${2}"), "${1}_${2}"))
	if strings.Contains(snake, "_") {
		return []string{lowerFirst, snake}
	}
	return []string{lowerFirst}
}

var fieldSelector = regexp.MustCompile(`\.([A-Z][A-Za-z0-9_]{2,79})|\b([A-Z][A-Za-z0-9_]{2,79})\s*:`)

var serializedField = regexp.MustCompile(`(?:json|yaml|db|mapstructure):"([a-zA-Z_][a-zA-Z_0-9]*)`)

func addSearchName(names []string, name string) []string {
	if searchName.MatchString(name) && !slices.Contains(ignoredNames, strings.ToLower(name)) && !slices.Contains(names, name) {
		return append(names, name)
	}
	return names
}

func (idx *sourceIndex) seeds(file string, f *change, patch string) []string {
	var names []string
	for _, name := range f.symbols() {
		names = addSearchName(names, name)
	}
	var nearby, fields []string
	for row := range strings.SplitSeq(patch, "\n") {
		before, after, ok := strings.Cut(row, "+")
		line, err := strconv.Atoi(before)
		if ok && err == nil {
			for _, field := range serializedField.FindAllStringSubmatch(after, 4) {
				names = addSearchName(names, field[1])
			}
			names = addSearchName(names, idx.enclosing(file, f, line).name)
			for _, selector := range fieldSelector.FindAllStringSubmatch(after, 8) {
				name := cmp.Or(selector[1], selector[2])
				fields = addSearchName(fields, name)
				for _, alias := range fieldAliases(name) {
					fields = addSearchName(fields, alias)
				}
			}
		}
		if strings.HasPrefix(row, "-") || (ok && err == nil) {
			// Removed names often still have live callers in the head tree.
			for _, field := range serializedField.FindAllStringSubmatch(row, 4) {
				names = addSearchName(names, field[1])
			}
			for _, name := range words.FindAllString(row, 24) {
				nearby = addSearchName(nearby, name)
			}
		}
		if len(names) >= 18 {
			break
		}
	}
	for _, name := range append(fields, nearby...) {
		names = addSearchName(names, name)
	}
	return names[:min(24, len(names))]
}

func (idx *sourceIndex) search(names []string) error {
	if idx.scanComplete {
		return nil
	}
	var pending []string
	for _, name := range names {
		if !idx.searched[name] {
			pending = addSearchName(pending, name)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	expression := strings.Join(pending, "|")
	raw, err := idx.repo.git("grep", "-I", "-n", "-z", "-E", "-w", "-e", expression, idx.repo.head, "--",
		"*.go", "*.ts", "*.tsx", "*.js", "*.jsx", "*.mjs", "*.cjs", "*.mts", "*.cts", "*.py", "*.rb", "*.rs", "*.java", "*.sql", "*.proto", "*.yaml", "*.yml",
		":(exclude,glob)**/node_modules/**", ":(exclude,glob)**/.yarn/**", ":(exclude,glob)**/vendor/**")
	if err != nil {
		return err
	}
	indexed := make(map[string]map[location]bool, len(pending))
	for _, name := range pending {
		idx.searched[name] = true
		indexed[name] = make(map[location]bool, len(idx.hits[name]))
		for _, loc := range idx.hits[name] {
			indexed[name][loc] = true
		}
	}
	matcher := regexp.MustCompile(`\b(?:` + expression + `)\b`)
	for hit := range strings.SplitSeq(raw, "\n") {
		file, rest, ok := strings.Cut(strings.TrimPrefix(hit, idx.repo.head+":"), "\x00")
		if !ok || privatePath.MatchString(file) {
			continue
		}
		number, line, ok := strings.Cut(rest, "\x00")
		n, err := strconv.Atoi(number)
		if !ok || err != nil || n < 1 {
			continue
		}
		loc := location{file, n}
		for _, name := range matcher.FindAllString(line, 16) {
			hits := idx.hits[name]
			if !indexed[name][loc] && (len(hits) == 0 || hits[len(hits)-1] != loc) {
				idx.hits[name] = append(hits, loc)
			}
		}
	}
	return nil
}

func (idx *sourceIndex) references(names []string, seeds []string, shown sourceLines, limit int) ([]string, error) {
	var query []string
	for _, name := range names {
		query = addSearchName(query, name)
	}
	query = query[:min(32, len(query))]
	if err := idx.search(query); err != nil {
		return nil, err
	}
	type rankedLocation struct {
		location
		score int
	}
	var ranked []rankedLocation
	weights := make(map[location]int)
	seedWords := map[string]bool{}
	for _, seed := range seeds {
		for _, part := range strings.FieldsFunc(strings.ToLower(seed), func(c rune) bool { return c == '/' || c == '_' || c == '.' || c == '-' }) {
			if len(part) >= 5 && !slices.Contains([]string{"public", "contexts", "models", "components", "integrations", "actions", "factories"}, part) {
				seedWords[part] = true
			}
		}
	}
	affinity := map[string]int{}
	for _, name := range query {
		hits := idx.hits[name]
		for _, hit := range hits {
			if _, exists := shown[hit]; exists {
				continue
			}
			score := max(1, 24/(1+len(hits)/4))
			for _, seed := range seeds {
				if path.Dir(seed) == path.Dir(hit.file) {
					score += 2
				}
				if strings.HasPrefix(hit.file, strings.TrimSuffix(seed, path.Ext(seed))) {
					score += 5
				}
			}
			if _, known := affinity[hit.file]; !known {
				affinity[hit.file] = 0
				for _, word := range strings.FieldsFunc(strings.ToLower(hit.file), func(c rune) bool { return c == '/' || c == '_' || c == '.' || c == '-' }) {
					if seedWords[word] {
						affinity[hit.file] += 8
					}
				}
			}
			weights[hit] += score
		}
	}
	var graph map[string]float64
	if idx.ranking == "graph" {
		graph = idx.rankDependencies(query, seeds)
	}
	for loc, score := range weights {
		weight := 10*(score+affinity[loc.file]) + int(2000*graph[loc.file])
		if idx.repo.paths[loc.file] {
			weight -= 60
		}
		if testSource(loc.file) {
			weight -= 50
		}
		ranked = append(ranked, rankedLocation{loc, weight})
	}
	slices.SortFunc(ranked, func(a, b rankedLocation) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.file, b.file), cmp.Compare(a.line, b.line))
	})
	var references []string
	perFile := map[string]int{}
	perDir := map[string]int{}
	for _, hit := range ranked {
		if perFile[hit.file] >= 2 || perDir[path.Dir(hit.file)] >= 3 || shown[hit.location] != "" {
			continue
		}
		f, err := idx.repo.load(hit.file)
		if err != nil {
			return nil, err
		}
		if f == nil || hit.line > len(f.source) {
			continue
		}
		scope := idx.enclosing(hit.file, f, hit.line)
		start := max(scope.start, hit.line-20)
		end := min(scope.end, hit.line+28)
		excerpt := clip(strings.Join(f.source[start-1:end], "\n"), 3200)
		shown.add(hit.file, start, excerpt)
		references = append(references, fmt.Sprintf("%s:%d\n%s", hit.file, start, excerpt))
		perFile[hit.file]++
		perDir[path.Dir(hit.file)]++
		if len(references) == limit {
			break
		}
	}
	return references, nil
}

// Propagate importance from changed files through identifiers and back to
// related files. The degree of each identifier limits common-name matches.
func (idx *sourceIndex) rankDependencies(names, seeds []string) map[string]float64 {
	initial := map[string]float64{}
	for _, file := range seeds {
		initial[file] = 1 / float64(len(seeds))
	}
	filesByName := map[string][]string{}
	degree := map[string]int{}
	for _, name := range names {
		seen := map[string]bool{}
		for _, hit := range idx.hits[name] {
			if !seen[hit.file] {
				seen[hit.file] = true
				degree[hit.file]++
				filesByName[name] = append(filesByName[name], hit.file)
			}
		}
	}
	scores := initial
	for range 4 {
		next := map[string]float64{}
		for _, seed := range seeds {
			next[seed] = 0.25 * initial[seed]
		}
		for _, name := range names {
			files := filesByName[name]
			total := 0.0
			for _, file := range files {
				total += scores[file] / float64(degree[file])
			}
			for _, file := range files {
				next[file] += 0.75 * total / float64(len(files))
			}
		}
		scores = next
	}
	return scores
}

func testSource(file string) bool {
	base := path.Base(file)
	return strings.HasSuffix(base, "_test.go") || strings.HasPrefix(base, "test_") ||
		strings.Contains(base, ".spec.") || strings.Contains(base, ".test.")
}
