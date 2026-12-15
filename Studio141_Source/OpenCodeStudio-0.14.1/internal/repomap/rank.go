// Package repomap implements a bounded, read-only symbol graph. The weighted
// reference-to-definition graph and personalized PageRank follow the approach
// in Aider aider/repomap.py (Apache-2.0); adapted to Go, without networkx.
package repomap

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

type Tag struct {
	Name string
	Line int
}
type File struct {
	Path   string
	Defs   []Tag
	Refs   map[string]int
	Approx bool
}
type Hit struct {
	Path, Name string
	Line       int
	Score      float64
	Approx     bool
}

var asciiWords = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
var words = regexp.MustCompile(`[\pL_][\pL\pN_]*`)
var decl = regexp.MustCompile(`(?m)^\s*(?:(?:public|private|protected|static|final|abstract|async|export|default|override|synchronized|internal|virtual|sealed|inline|open)\s+)*(?:class|interface|enum|record|struct|trait|def|function|fn|type|const|let|var)\s+([\pL_][\pL\pN_]*)`)
var javaMethod = regexp.MustCompile(`(?m)^\s*(?:(?:public|private|protected|static|final|abstract|synchronized|default)\s+)+(?:[\pL\pN_<>?,.\[\] ]+\s+)?([\pL_][\pL\pN_]*)\s*\(`)

func Extract(name, text string) File {
	f := File{Path: name, Refs: map[string]int{}}
	add := func(n string, line int) {
		if n != "_" && len(n) <= 128 && len(f.Defs) < 512 {
			f.Defs = append(f.Defs, Tag{n, line})
		}
	}
	if strings.EqualFold(path.Ext(name), ".go") {
		fs := token.NewFileSet()
		tree, e := parser.ParseFile(fs, name, text, parser.SkipObjectResolution)
		if e == nil {
			for _, d := range tree.Decls {
				switch v := d.(type) {
				case *ast.FuncDecl:
					add(v.Name.Name, fs.Position(v.Name.Pos()).Line)
				case *ast.GenDecl:
					for _, spec := range v.Specs {
						switch x := spec.(type) {
						case *ast.TypeSpec:
							add(x.Name.Name, fs.Position(x.Name.Pos()).Line)
						case *ast.ValueSpec:
							for _, n := range x.Names {
								add(n.Name, fs.Position(n.Pos()).Line)
							}
						}
					}
				}
			}
			ast.Inspect(tree, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && len(id.Name) <= 128 && (len(f.Refs) < 4096 || f.Refs[id.Name] > 0) {
					f.Refs[id.Name]++
				}
				return true
			})
			for _, d := range f.Defs {
				if f.Refs[d.Name] > 0 {
					f.Refs[d.Name]--
				}
			}
			return f
		}
	}
	f.Approx = true
	// Deliberately approximate for languages without a native parser. No source
	// snippets or string values are emitted; callers must read exact source.
	for i, line := range strings.Split(text, "\n") {
		for _, r := range []*regexp.Regexp{decl, javaMethod} {
			if r == javaMethod && path.Ext(name) != ".java" {
				continue
			}
			if m := r.FindStringSubmatch(line); len(m) > 1 {
				add(m[1], i+1)
				break
			}
		}
	}
	for _, w := range words.FindAllString(text, -1) {
		if len(w) <= 128 && (len(f.Refs) < 4096 || f.Refs[w] > 0) {
			f.Refs[w]++
		}
	}
	for _, d := range f.Defs {
		if f.Refs[d.Name] > 0 {
			f.Refs[d.Name]--
		}
	}
	return f
}

type edge struct {
	to     int
	name   string
	weight float64
}

func Rank(ctx context.Context, files []File, query string, limit int) ([]Hit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := len(files)
	if n == 0 {
		return nil, nil
	}
	if limit < 1 || limit > 100 {
		limit = 24
	}
	// Stable ordering matters for reproducible benchmarks and floating point sums.
	files = append([]File(nil), files...)
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	terms := map[string]bool{}
	for _, w := range append(words.FindAllString(query, -1), asciiWords.FindAllString(query, -1)...) {
		terms[strings.ToLower(w)] = true
	}
	defs := map[string][]int{}
	for i, f := range files {
		seen := map[string]bool{}
		for _, d := range f.Defs {
			if !seen[d.Name] {
				defs[d.Name] = append(defs[d.Name], i)
				seen[d.Name] = true
			}
		}
	}
	// Keep exact identifier queries unchanged; use compound lexical matching
	// only when no definition matches exactly.
	exact := false
	for k := range defs {
		if terms[strings.ToLower(k)] {
			exact = true
			break
		}
	}
	compound := map[string]bool{}
	if !exact {
		for k := range defs {
			if compoundMatch(k, terms) {
				compound[k] = true
			}
		}
	}
	type ref struct{ i, count int }
	refs := map[string][]ref{}
	for i, f := range files {
		for k, c := range f.Refs {
			if c > 0 && len(defs[k]) > 0 {
				refs[k] = append(refs[k], ref{i, c})
			}
		}
	}
	keys := make([]string, 0, len(defs))
	for k := range defs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// Bound fanout on common symbols; keep an explicit partial result rather than
	// materializing a quadratic graph. The adapter reports index coverage.
	graph := make([][]edge, n)
	total := make([]float64, n)
	pers := make([]float64, n)
	sum := 0.0
	for i, f := range files {
		p := 1.0
		for _, w := range words.FindAllString(strings.TrimSuffix(f.Path, path.Ext(f.Path)), -1) {
			if terms[strings.ToLower(w)] {
				p += 15
				break
			}
		}
		for _, d := range f.Defs {
			if terms[strings.ToLower(d.Name)] {
				p += 20
				break
			}
		}
		pers[i] = p
		sum += p
	}
	for i := range pers {
		pers[i] /= sum
	}
	edgeCount := 0
	for _, k := range keys {
		if edgeCount >= 120000 {
			break
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		targets := defs[k]
		if len(targets) > 32 {
			continue
		}
		mul := 1.0
		if terms[strings.ToLower(k)] {
			mul *= 10
		}
		if len(k) >= 8 && (strings.Contains(k, "_") || strings.IndexFunc(k, unicode.IsUpper) >= 0 && strings.IndexFunc(k, unicode.IsLower) >= 0) {
			mul *= 10
		}
		if strings.HasPrefix(k, "_") {
			mul *= .1
		}
		if len(targets) > 5 {
			mul *= .1
		}
		// Unlike Aider's self-edge fallback, leave unreferenced symbols as
		// dangling nodes. Otherwise an isolated definition traps rank and can
		// outrank a genuinely referenced business function on small graphs.
		for _, r := range refs[k] {
			i := r.i
			w := mul * math.Sqrt(float64(r.count))
			for _, j := range targets {
				if len(graph[i]) >= 2048 || edgeCount >= 120000 {
					break
				}
				graph[i] = append(graph[i], edge{j, k, w})
				edgeCount++
				total[i] += w
			}
		}
	}
	rank := append([]float64(nil), pers...)
	for it := 0; it < 60; it++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		dangling := 0.0
		for i, w := range total {
			if w == 0 {
				dangling += rank[i]
			}
		}
		next := make([]float64, n)
		for i, p := range pers {
			next[i] = (.15 + .85*dangling) * p
		}
		for i, es := range graph {
			for _, e := range es {
				next[e.to] += .85 * rank[i] * e.weight / total[i]
			}
		}
		delta := 0.0
		for i := range rank {
			delta += math.Abs(next[i] - rank[i])
		}
		rank = next
		if delta < 1e-8 {
			break
		}
	}
	scores := make([]map[string]float64, n)
	for i := range scores {
		scores[i] = map[string]float64{}
	}
	for i, es := range graph {
		for _, e := range es {
			scores[e.to][e.name] += rank[i] * e.weight / total[i]
		}
	}
	var hits []Hit
	for i, f := range files {
		for _, d := range f.Defs {
			score := scores[i][d.Name] + .1*rank[i]
			if terms[strings.ToLower(d.Name)] || compound[d.Name] {
				score += 1
			}
			hits = append(hits, Hit{f.Path, d.Name, d.Line, score, f.Approx})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Name < b.Name
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}
