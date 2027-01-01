package builtin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	codeIndexMapDefaultBudget = 1200
	codeIndexMapMaxBudget     = 4000
	codeIndexMapMaxFiles      = 400
	codeIndexMapMaxSymbols    = 12
	codeIndexMapReadBytes     = 256 << 10
)

var codeIndexMapIdentRE = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]{2,}`)

type repoMapFile struct {
	path    string
	symbols []codeSymbol
	refs    int
	score   int
	rank    float64
}

const (
	repoMapPageRankIterations = 10
	repoMapPageRankDamping    = 0.85
)

// repoMap renders a compact, reference-ranked overview of the code under root:
// symbols defined per file, scored by cross-file references refined with a
// deterministic PageRank pass. It is a heuristic for a first orientation pass,
// not a call graph.
func (c codeIndex) repoMap(ctx context.Context, root string, budget int) (string, error) {
	if budget <= 0 {
		budget = codeIndexMapDefaultBudget
	}
	if budget > codeIndexMapMaxBudget {
		budget = codeIndexMapMaxBudget
	}
	symbols, truncated, err := c.collect(ctx, root, 0, false)
	if err != nil {
		return "", err
	}
	if len(symbols) == 0 {
		return "(no code symbols found)", nil
	}
	files := map[string]*repoMapFile{}
	defNames := map[string]bool{}
	for _, s := range symbols {
		f := files[s.File]
		if f == nil {
			if len(files) >= codeIndexMapMaxFiles {
				truncated = true
				continue
			}
			f = &repoMapFile{path: s.File}
			files[s.File] = f
		}
		f.symbols = append(f.symbols, s)
		if len(s.Name) >= 3 {
			defNames[s.Name] = true
		}
	}
	// Count cross-file references: each file's identifier set intersected with
	// the repository's defined symbol names.
	absOf := func(display string) string {
		if c.workDir != "" && !filepath.IsAbs(display) {
			return filepath.Join(c.workDir, filepath.FromSlash(display))
		}
		return display
	}
	definers := map[string][]string{}
	for display, f := range files {
		seenDef := map[string]bool{}
		for _, s := range f.symbols {
			if len(s.Name) < 3 || seenDef[s.Name] {
				continue
			}
			seenDef[s.Name] = true
			definers[s.Name] = append(definers[s.Name], display)
		}
	}
	refsByFile := map[string]int{}
	// edges[owner][source] = how many distinct defined symbols of owner the
	// source file mentions. PageRank then rewards files reachable from other
	// well-referenced files, not only raw inbound counts.
	edges := map[string]map[string]float64{}
	for display := range files {
		data, err := readBounded(absOf(display), codeIndexMapReadBytes)
		if err != nil {
			continue
		}
		seen := map[string]bool{}
		for _, tok := range codeIndexMapIdentRE.FindAllString(string(data), -1) {
			if tok == "" || seen[tok] || !defNames[tok] {
				continue
			}
			seen[tok] = true
			for _, owner := range definers[tok] {
				if owner != display {
					refsByFile[owner]++
					if edges[owner] == nil {
						edges[owner] = map[string]float64{}
					}
					edges[owner][display]++
				}
			}
		}
	}
	ranks := repoMapPageRank(files, edges)
	ranked := make([]*repoMapFile, 0, len(files))
	for name, f := range files {
		f.refs = refsByFile[name]
		// Symbol richness and raw refs break rank ties so a small shared
		// utility still outranks a large unreferenced file.
		f.score = f.refs*4 + min(len(f.symbols), 20)
		f.rank = ranks[name]
		ranked = append(ranked, f)
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if diff := ranked[i].rank - ranked[j].rank; diff > 1e-12 || diff < -1e-12 {
			return diff > 0
		}
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].path < ranked[j].path
	})

	maxChars := budget * 4
	var b strings.Builder
	fmt.Fprintf(&b, "<repo_map files=\"%d\" scanned_symbols=\"%d\" truncated=\"%t\">\n", len(ranked), len(symbols), truncated)
	b.WriteString("Reference/PageRank-ranked file/symbol map for orientation. Heuristic only: inspect files before editing or claiming relationships.\n")
	written := 0
	omitted := 0
	for _, f := range ranked {
		names := make([]string, 0, min(len(f.symbols), codeIndexMapMaxSymbols))
		seen := map[string]bool{}
		for _, s := range f.symbols {
			if seen[s.Name] || s.Kind == "var" || s.Kind == "const" {
				continue
			}
			seen[s.Name] = true
			names = append(names, s.Kind+" "+s.Name)
			if len(names) >= codeIndexMapMaxSymbols {
				break
			}
		}
		line := fmt.Sprintf("%s (refs=%d, symbols=%d): %s\n", f.path, f.refs, len(f.symbols), strings.Join(names, ", "))
		if b.Len()+len(line)+32 > maxChars {
			omitted++
			continue
		}
		b.WriteString(line)
		written++
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "… %d more file(s) omitted by budget; narrow path or raise budget.\n", omitted)
	}
	b.WriteString("</repo_map>")
	return b.String(), nil
}

// WorkspaceRepoMap renders the compact repo map for an absolute workspace root
// without needing a tool invocation; used by the runtime to orient a session's
// first user turn. It returns "" when the root has no indexed symbols.
func WorkspaceRepoMap(ctx context.Context, root string, budget int) (string, error) {
	if root == "" {
		return "", nil
	}
	c := codeIndex{workDir: root}
	out, err := c.repoMap(ctx, root, budget)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(out, "(no code symbols found)") {
		return "", nil
	}
	return out, nil
}

// repoMapPageRank runs a deterministic PageRank over the file reference graph.
// edges[target][source] is the edge weight from source to target. Dangling
// nodes distribute their rank uniformly so probability mass is conserved.
func repoMapPageRank(files map[string]*repoMapFile, edges map[string]map[string]float64) map[string]float64 {
	n := len(files)
	ranks := make(map[string]float64, n)
	if n == 0 {
		return ranks
	}
	outSum := make(map[string]float64, n)
	for target, sources := range edges {
		for source, w := range sources {
			outSum[source] += w
		}
		_ = target
	}
	initial := 1.0 / float64(n)
	for name := range files {
		ranks[name] = initial
	}
	damping := repoMapPageRankDamping
	base := (1 - damping) / float64(n)
	next := make(map[string]float64, n)
	for iter := 0; iter < repoMapPageRankIterations; iter++ {
		for name := range files {
			next[name] = base
		}
		dangling := 0.0
		for source := range files {
			out := outSum[source]
			if out <= 0 {
				dangling += ranks[source]
				continue
			}
			// A source contributes once per distinct symbol it references per
			// target (see edges), so duplicate tokens cannot stuff the graph.
			share := damping * ranks[source] / out
			for target, w := range edges {
				if sw := w[source]; sw > 0 {
					next[target] += share * sw
				}
			}
		}
		if dangling > 0 {
			spread := damping * dangling / float64(n)
			for name := range files {
				next[name] += spread
			}
		}
		ranks, next = next, ranks
	}
	return ranks
}

func readBounded(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, maxBytes)
	n, err := f.Read(buf)
	if err != nil && n == 0 {
		return nil, err
	}
	return buf[:n], nil
}
