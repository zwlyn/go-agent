package repomap

import (
	"context"
	"math"
	"path"
	"sort"
	"strings"
)

// HybridRank combines BM25 over identifier/path terms with the existing
// Aider-derived graph ranking using reciprocal rank fusion. These are local
// ranking hints, not semantic or type-resolved matches. Exact symbol matches
// retain priority; each list is bounded before fusion.
func HybridRank(ctx context.Context, files []File, query string, limit int) ([]Hit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit < 1 || limit > 100 {
		limit = 24
	}
	graph, err := Rank(ctx, files, query, 100)
	if err != nil {
		return nil, err
	}
	terms := map[string]bool{}
	exact := map[string]bool{}
	for _, w := range append(words.FindAllString(query, -1), asciiWords.FindAllString(query, -1)...) {
		exact[strings.ToLower(w)] = true
		for _, p := range identifierParts(w) {
			terms[p] = true
		}
		terms[strings.ToLower(w)] = true
	}
	// Sort query terms to make floating-point accumulation deterministic.
	keys := make([]string, 0, len(terms))
	for t := range terms {
		keys = append(keys, t)
	}
	sort.Strings(keys)
	type doc struct {
		hit    Hit
		tf     map[string]int
		length int
	}
	var docs []doc
	df := map[string]int{}
	sumLen, countDocs := 0, 0
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Field weights implemented as bounded term frequencies; symbol dominates path.
		pathParts := identifierParts(strings.TrimSuffix(f.Path, path.Ext(f.Path)))
		for _, d := range f.Defs {
			tf := map[string]int{}
			length := 0
			add := func(p string, weight int) {
				length += weight
				if terms[p] {
					tf[p] += weight
				}
			}
			for _, p := range pathParts {
				add(p, 1)
			}
			for _, p := range identifierParts(d.Name) {
				add(p, 3)
			}
			add(strings.ToLower(d.Name), 3)
			for k := range tf {
				df[k]++
			}
			sumLen += length
			countDocs++
			if len(tf) > 0 {
				docs = append(docs, doc{Hit{Path: f.Path, Name: d.Name, Line: d.Line, Approx: f.Approx}, tf, length})
			}
		}
	}
	if len(docs) == 0 {
		if len(graph) > limit {
			graph = graph[:limit]
		}
		return graph, nil
	}
	avg := float64(sumLen) / float64(countDocs)
	const k1 = 1.2
	const b = .75
	var lexical []Hit
	for i, d := range docs {
		if i%512 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var score float64
		for _, t := range keys {
			freq := float64(d.tf[t])
			if freq == 0 {
				continue
			}
			count := float64(df[t])
			idf := math.Log1p((float64(countDocs) - count + .5) / (count + .5))
			score += idf * (freq * (k1 + 1)) / (freq + k1*(1-b+b*float64(d.length)/avg))
		}
		if score > 0 {
			d.hit.Score = score
			lexical = append(lexical, d.hit)
		}
	}
	sortHits(lexical)
	if len(lexical) > 100 {
		lexical = lexical[:100]
	}
	type key struct {
		path, name string
		line       int
	}
	fused := map[key]Hit{}
	addRank := func(hits []Hit, weight float64) {
		for i, h := range hits {
			k := key{h.Path, h.Name, h.Line}
			prev := fused[k]
			h.Score = prev.Score + weight/float64(60+i+1)
			fused[k] = h
		}
	}
	addRank(graph, 1)
	addRank(lexical, 2)
	out := make([]Hit, 0, len(fused))
	for _, h := range fused {
		// Hard-prioritize explicit identifier queries; a generic word in a
		// multi-concept question must not suppress compound symbol matches.
		parts := identifierParts(h.Name)
		if strings.EqualFold(strings.TrimSpace(query), h.Name) || exact[strings.ToLower(h.Name)] && len(parts) > 1 {
			h.Score += 1
		} else {
			matched := map[string]bool{}
			for _, part := range parts {
				if terms[part] {
					matched[part] = true
				}
			}
			h.Score += .01 * float64(min(len(matched), 3))
		}
		out = append(out, h)
	}
	sortHits(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func sortHits(h []Hit) {
	sort.Slice(h, func(i, j int) bool {
		a, b := h[i], h[j]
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
}

// Impact reports direct, case-sensitive symbol occurrences from current tags.
// It deliberately does not claim call edges, type resolution or completeness.
type ImpactFile struct {
	Path        string
	Definitions []Tag
	References  int
	Approx      bool
}

func Impact(ctx context.Context, files []File, symbol string, limit int) ([]ImpactFile, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if limit < 1 || limit > 100 {
		limit = 24
	}
	var out []ImpactFile
	totalDefs := 0
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		h := ImpactFile{Path: f.Path, References: f.Refs[symbol], Approx: f.Approx}
		for _, d := range f.Defs {
			if d.Name == symbol {
				h.Definitions = append(h.Definitions, d)
				totalDefs++
			}
		}
		if len(h.Definitions) > 0 || h.References > 0 {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (len(a.Definitions) > 0) != (len(b.Definitions) > 0) {
			return len(a.Definitions) > 0
		}
		if a.References != b.References {
			return a.References > b.References
		}
		return a.Path < b.Path
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, totalDefs, nil
}
