package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/token"
	"io"
	"io/fs"
	"opencode-studio/internal/repomap"
	"opencode-studio/internal/toolengine"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// A bounded process-local tag cache. Every scan still checks paths and reads
// current bytes; no cache entry authorizes filesystem access.
var repositoryTags = repomap.NewCache(800, 16<<20)

func repoMapDefinition() map[string]any {
	return toolDef("repo_map", "Rank source definitions (graph or hybrid BM25+graph); impact lists candidate files referencing one exact symbol, not a resolved call graph. Read-only bounded scan, Go AST and approximate other languages. Inspect source before editing.", map[string]any{"query": str, "path": str, "strategy": map[string]any{"type": "string", "enum": []string{"graph", "hybrid", "impact"}}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 50}}, "query")
}
func handleRepoMap(ctx context.Context, scope toolScope, call toolengine.Call) studioResult {
	var a struct {
		Query, Path, Strategy string
		Limit                 int
	}
	if e := json.Unmarshal([]byte(call.Arguments), &a); e != nil {
		return legacyError(e)
	}
	out, e := repoMapStrategy(ctx, scope.root, a.Path, a.Query, a.Limit, repositoryTags, a.Strategy)
	if e != nil {
		return legacyError(e)
	}
	return successResult(out)
}
func repoMap(ctx context.Context, root, sub, query string, limit int) (string, error) {
	return repoMapWithCache(ctx, root, sub, query, limit, repositoryTags)
}

func repoMapWithCache(ctx context.Context, root, sub, query string, limit int, cache *repomap.Cache) (string, error) {
	return repoMapStrategy(ctx, root, sub, query, limit, cache, "graph")
}

func repoMapStrategy(ctx context.Context, root, sub, query string, limit int, cache *repomap.Cache, strategy string) (string, error) {
	if strategy == "" {
		strategy = "graph"
	}
	switch strategy {
	case "graph", "hybrid", "impact":
	default:
		return "", errors.New("invalid repo_map strategy")
	}
	if strategy == "impact" && !token.IsIdentifier(query) {
		return "", errors.New("impact query must be one exact identifier")
	}
	if len(query) == 0 || len(query) > 1024 {
		return "", errors.New("query must be 1–1024 bytes")
	}
	if limit == 0 {
		limit = 24
	}
	if limit < 1 || limit > 50 {
		return "", errors.New("invalid map limit")
	}
	if sub == "" {
		sub = "."
	}
	base, e := safeProjectPath(root, sub, false)
	if e != nil {
		return "", e
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var files []repomap.File
	var bytes int64
	visited, skipped := 0, 0
	partial := false
	stop := errors.New("scan budget")
	e = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			skipped++
			partial = true
			return nil
		}
		visited++
		if visited > 20000 || len(files) >= 800 || bytes >= 16<<20 {
			partial = true
			return stop
		}
		if d.Type()&os.ModeSymlink != 0 {
			skipped++
			partial = true
			return nil
		}
		if d.IsDir() {
			if p != base {
				switch strings.ToLower(d.Name()) {
				case "node_modules", "vendor", "dist", "target", "build", "__pycache__":
					return filepath.SkipDir
				}
				if strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".go", ".java", ".py", ".js", ".jsx", ".ts", ".tsx", ".rs":
		default:
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		safe, err := safeProjectPath(root, rel, false)
		if err != nil || safe != p {
			skipped++
			partial = true
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 128<<10 || info.Size()+bytes > 16<<20 {
			skipped++
			partial = true
			return nil
		}
		f, err := os.Open(safe)
		if err != nil {
			skipped++
			partial = true
			return nil
		}
		b, err := io.ReadAll(io.LimitReader(f, (128<<10)+1))
		f.Close()
		bytes += int64(len(b))
		if err != nil || len(b) > 128<<10 || !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
			skipped++
			partial = true
			return nil
		}
		if cache == nil {
			files = append(files, repomap.Extract(filepath.ToSlash(rel), string(b)))
		} else {
			tag, _ := cache.Extract(safe, filepath.ToSlash(rel), b)
			files = append(files, tag)
		}
		return nil
	})
	if e != nil && !errors.Is(e, stop) {
		return "", e
	}
	if strategy == "impact" {
		candidates, defs, err := repomap.Impact(ctx, files, query, limit+1)
		if err != nil {
			return "", err
		}
		var out strings.Builder
		fmt.Fprintf(&out, "Impact candidates for %s: %d source files, %d skipped; partial=%t; %d definitions. Name occurrences only, not resolved calls or a complete impact set. Inspect source and run relevant tests.\n", query, len(files), skipped, partial, defs)
		if defs > 1 {
			out.WriteString("[ambiguous symbol: multiple definitions]\n")
		}
		if defs == 0 {
			out.WriteString("[no definition found in scanned scope]\n")
		}
		for i, h := range candidates {
			if i >= limit {
				out.WriteString("[candidate limit reached]\n")
				break
			}
			line := fmt.Sprintf("%s refs=%d", h.Path, h.References)
			for _, d := range h.Definitions {
				line += fmt.Sprintf(" def:%d", d.Line)
			}
			if h.Approx {
				line += " [approx]"
			}
			if out.Len()+len(line)+1 > 8192 {
				out.WriteString("[output capped]\n")
				break
			}
			fmt.Fprintln(&out, line)
		}
		return out.String(), nil
	}
	var hits []repomap.Hit
	if strategy == "hybrid" {
		hits, e = repomap.HybridRank(ctx, files, query, limit)
	} else {
		hits, e = repomap.Rank(ctx, files, query, limit)
	}
	if e != nil {
		return "", e
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Repository map: %d source files, %d skipped; partial=%t. Ranked hints, not a complete index (graph fanout and edge budgets apply). Read exact source before editing.\n", len(files), skipped, partial)
	for _, h := range hits {
		line := fmt.Sprintf("%s:%d %s", h.Path, h.Line, h.Name)
		if h.Approx {
			line += " [approx]"
		}
		if out.Len()+len(line)+1 > 8192 {
			out.WriteString("[output capped]\n")
			break
		}
		fmt.Fprintln(&out, line)
	}
	return out.String(), nil
}
