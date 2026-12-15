package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type SearchHit struct {
	SessionID string `json:"sessionID,omitempty"`
	MessageID string `json:"messageID,omitempty"`
	Title     string `json:"title,omitempty"`
	Role      string `json:"role,omitempty"`
	ProjectID string `json:"projectID,omitempty"`
	File      string `json:"file,omitempty"`
	Line      int    `json:"line,omitempty"`
	Column    int    `json:"column,omitempty"`
	Text      string `json:"text"`
	Match     string `json:"match,omitempty"`
	Archived  bool   `json:"archived,omitempty"`
}
type SearchResult struct {
	Hits      []SearchHit `json:"hits"`
	Truncated bool        `json:"truncated"`
	Scanned   int         `json:"scanned"`
	Skipped   int         `json:"skipped"`
	Errors    int         `json:"errors"`
}

func searchPattern(q string, regex, cs, word bool) (*regexp.Regexp, error) {
	if q == "" || len(q) > 1024 {
		return nil, fmt.Errorf("请输入 1–1024 字节的搜索内容")
	}
	if !regex {
		q = regexp.QuoteMeta(q)
	}
	if word {
		q = `\b(?:` + q + `)\b`
	}
	if !cs {
		q = "(?i)" + q
	}
	return regexp.Compile(q)
}
func snippet(text string, start, end int) string {
	a := start - 100
	if a < 0 {
		a = 0
	}
	b := end + 160
	if b > len(text) {
		b = len(text)
	}
	for a > 0 && !utf8.RuneStart(text[a]) {
		a--
	}
	for b < len(text) && !utf8.RuneStart(text[b]) {
		b++
	}
	if b-a > 800 {
		b = a + 800
		for b < len(text) && !utf8.RuneStart(text[b]) {
			b++
		}
	}
	x := text[a:b]
	if a > 0 {
		x = "…" + x
	}
	if b < len(text) {
		x += "…"
	}
	return x
}
func boundedMatch(s string) string {
	if len(s) > 400 {
		return ""
	}
	return s
}
func addChatHit(out *SearchResult, re *regexp.Regexp, s *Session, mid, role, text string) {
	if text == "" {
		return
	}
	if len(out.Hits) >= 500 {
		out.Truncated = true
		return
	}
	if m := re.FindStringIndex(text); m != nil {
		out.Hits = append(out.Hits, SearchHit{SessionID: s.ID, MessageID: mid, Title: s.Title, Role: role, Text: snippet(text, m[0], m[1]), Match: boundedMatch(text[m[0]:m[1]]), Archived: s.Time.Archived != 0})
	}
}
func chatSearch(ctx context.Context, c *Core, re *regexp.Regexp, project string) SearchResult {
	out := SearchResult{Hits: []SearchHit{}}
	type entry struct {
		id      string
		updated int64
	}
	var ids []entry
	c.mu.Lock()
	for _, s := range c.sessions {
		if project == "" || projectKey(s.Location.Directory) == project {
			ids = append(ids, entry{s.ID, s.Time.Updated})
		}
	}
	c.mu.Unlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i].updated > ids[j].updated })
	type doc struct{ mid, role, text string }
	for _, item := range ids {
		if ctx.Err() != nil {
			out.Truncated = true
			return out
		}
		c.mu.Lock()
		s := c.sessions[item.id]
		if s == nil || (project != "" && projectKey(s.Location.Directory) != project) {
			c.mu.Unlock()
			continue
		}
		meta := Session{ID: s.ID, Title: s.Title, Time: s.Time}
		docs := []doc{{"", "标题 / 路径", s.Title + " · " + s.Location.Directory}}
		seen := map[string]bool{}
		appendDoc := func(mid, role, text string) {
			if text != "" {
				docs = append(docs, doc{mid, role, text})
				seen[text] = true
			}
		}
		for i := len(s.Messages) - 1; i >= 0; i-- {
			m := s.Messages[i]
			appendDoc(m.ID, m.Type, m.Text)
			appendDoc(m.ID, "错误", m.Error)
			for _, p := range m.PDFs {
				appendDoc(m.ID, "PDF 附件名称（未提取正文）", p.Name)
			}
			for _, im := range m.Images {
				appendDoc(m.ID, "图片附件", im.Name)
			}
			for _, a := range m.Attachments {
				appendDoc(m.ID, "附件 · "+a.Path, a.Path+"\n"+a.Text)
			}
			for _, p := range m.Content {
				appendDoc(m.ID, p.Type, p.Text)
				if p.Type == "tool" {
					b, _ := json.Marshal(p.State)
					appendDoc(m.ID, "工具 · "+p.Name, string(b))
					if obj, ok := p.State.(map[string]any); ok {
						for _, k := range []string{"input", "output"} {
							if text, ok := obj[k].(string); ok {
								seen[text] = true
							}
						}
					}
				}
			}
		}
		// Older sessions or legacy providers can have raw history without a display part.
		for _, h := range s.History {
			if h.Role != "user" && h.Role != "assistant" && h.Role != "tool" {
				continue
			}
			for _, text := range []string{h.Content, h.Reasoning} {
				if !seen[text] {
					appendDoc("", "原始历史 · "+h.Role, text)
				}
			}
		}
		c.mu.Unlock()
		out.Scanned++
		for _, d := range docs {
			if ctx.Err() != nil || len(out.Hits) >= 500 {
				out.Truncated = true
				return out
			}
			addChatHit(&out, re, &meta, d.mid, d.role, d.text)
		}
	}
	return out
}

var searchExcluded = map[string]bool{".git": true, "node_modules": true, ".venv": true, "venv": true, "dist": true, "build": true, "target": true, ".idea": true, ".next": true, "__pycache__": true, ".cache": true}

func fileSearch(ctx context.Context, p Project, re *regexp.Regexp, include bool, filters ...[]*regexp.Regexp) SearchResult {
	out := SearchResult{Hits: []SearchHit{}}
	var total int64
	_ = filepath.WalkDir(p.Directory, func(path string, d fs.DirEntry, e error) error {
		if ctx.Err() != nil || len(out.Hits) >= 1000 || out.Scanned >= 50000 || total >= 256<<20 {
			out.Truncated = true
			return fs.SkipAll
		}
		if e != nil {
			out.Errors++
			return nil
		}
		if path == p.Directory {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			out.Skipped++
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || (!include && searchExcluded[d.Name()]) {
				out.Skipped++
				return fs.SkipDir
			}
			return nil
		}
		info, e := d.Info()
		if e != nil {
			out.Errors++
			return nil
		}
		if !info.Mode().IsRegular() || info.Size() > 8<<20 {
			out.Skipped++
			return nil
		}
		rel, e := filepath.Rel(p.Directory, path)
		if e != nil {
			return nil
		}
		if len(filters) > 0 && len(filters[0]) > 0 && !matchesGlob(filters[0], rel) {
			out.Skipped++
			return nil
		}
		if len(filters) > 1 && matchesGlob(filters[1], rel) {
			out.Skipped++
			return nil
		}
		safe, e := safeProjectPath(p.Directory, rel, false)
		if e != nil {
			out.Skipped++
			return nil
		}
		f, e := os.Open(safe)
		if e != nil {
			out.Errors++
			return nil
		}
		defer f.Close()
		b, e := io.ReadAll(io.LimitReader(f, 8<<20+1))
		total += int64(len(b))
		if e != nil {
			out.Errors++
			return nil
		}
		if len(b) > 8<<20 || bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
			out.Skipped++
			return nil
		}
		out.Scanned++
		scanner := bufio.NewScanner(bytes.NewReader(b))
		scanner.Buffer(make([]byte, 4096), 8<<20+1)
		line := 0
		for scanner.Scan() {
			line++
			if ctx.Err() != nil {
				out.Truncated = true
				return fs.SkipAll
			}
			text := scanner.Text()
			for _, m := range re.FindAllStringIndex(text, 1001-len(out.Hits)) {
				out.Hits = append(out.Hits, SearchHit{ProjectID: p.ID, File: rel, Line: line, Column: utf8.RuneCountInString(text[:m[0]]) + 1, Text: snippet(text, m[0], m[1]), Match: boundedMatch(text[m[0]:m[1]])})
				if len(out.Hits) >= 1000 {
					out.Truncated = true
					return fs.SkipAll
				}
			}
		}
		if scanner.Err() != nil {
			out.Errors++
		}
		return nil
	})
	return out
}
func (c *Core) searchRoute(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if path != "/api/search/chats" && path != "/api/search/files" && path != "/api/search/preview" {
		return false
	}
	if r.Method != "POST" {
		fail(w, 405, "method")
		return true
	}
	var q struct {
		Query, ProjectID, File, IncludeGlob, ExcludeGlob string
		Regex, CaseSensitive, WholeWord, IncludeIgnored  bool
		Line                                             int
	}
	if e := decode(w, r, &q); e != nil {
		fail(w, 400, e.Error())
		return true
	}
	c.mu.Lock()
	key, p, found := c.projectByID(q.ProjectID)
	if q.ProjectID != "" && !found {
		c.mu.Unlock()
		fail(w, 404, "项目不存在")
		return true
	}
	if path == "/api/search/preview" {
		c.mu.Unlock()
		if !found {
			fail(w, 400, "请选择项目")
			return true
		}
		f, e := safeProjectPath(p.Directory, q.File, false)
		if e != nil {
			fail(w, 400, e.Error())
			return true
		}
		st, e := os.Stat(f)
		if e != nil || !st.Mode().IsRegular() || st.Size() > 8<<20 {
			fail(w, 400, "无法预览文件或文件过大")
			return true
		}
		fd, e := os.Open(f)
		if e != nil {
			fail(w, 400, e.Error())
			return true
		}
		defer fd.Close()
		b, e := io.ReadAll(io.LimitReader(fd, 8<<20+1))
		if e != nil || len(b) > 8<<20 || bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
			fail(w, 400, "仅支持 UTF-8 文本预览")
			return true
		}
		lines := strings.Split(string(b), "\n")
		start := q.Line - 15
		if start < 1 {
			start = 1
		}
		if start > len(lines) {
			start = len(lines)
		}
		end := q.Line + 15
		if end < start {
			end = start
		}
		if end > len(lines) {
			end = len(lines)
		}
		for i := start - 1; i < end; i++ {
			if len(lines[i]) > 2000 {
				lines[i] = snippet(lines[i], 0, 1000)
			}
		}
		ok(w, map[string]any{"file": q.File, "start": start, "lines": lines[start-1 : end]})
		return true
	}
	re, e := searchPattern(q.Query, q.Regex, q.CaseSensitive, q.WholeWord)
	if e != nil {
		c.mu.Unlock()
		fail(w, 400, e.Error())
		return true
	}
	if path == "/api/search/chats" {
		c.mu.Unlock()
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		result := chatSearch(ctx, c, re, key)
		ok(w, result)
		return true
	}
	c.mu.Unlock()
	if !found || p.Hidden {
		fail(w, 400, "请选择可见项目")
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	inc, e := compileGlobs(q.IncludeGlob)
	if e != nil {
		fail(w, 400, e.Error())
		return true
	}
	exc, e := compileGlobs(q.ExcludeGlob)
	if e != nil {
		fail(w, 400, e.Error())
		return true
	}
	ok(w, fileSearch(ctx, p, re, q.IncludeIgnored, inc, exc))
	return true
}

// Comma-separated, relative path glob filters; a basename-only pattern matches any level.
func compileGlobs(input string) ([]*regexp.Regexp, error) {
	if len(input) > 2048 {
		return nil, fmt.Errorf("文件筛选表达式过长")
	}
	out := []*regexp.Regexp{}
	for _, raw := range strings.Split(input, ",") {
		g := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
		if g == "" {
			continue
		}
		if strings.HasPrefix(g, "/") || strings.Contains(g, ":") {
			return nil, fmt.Errorf("文件筛选仅允许相对路径")
		}
		var b strings.Builder
		b.WriteString("^")
		if !strings.Contains(g, "/") {
			b.WriteString("(?:.*/)?")
		}
		for i := 0; i < len(g); {
			switch {
			case strings.HasPrefix(g[i:], "**/"):
				b.WriteString("(?:.*/)?")
				i += 3
			case strings.HasPrefix(g[i:], "**"):
				b.WriteString(".*")
				i += 2
			case g[i] == '*':
				b.WriteString("[^/]*")
				i++
			case g[i] == '?':
				b.WriteString("[^/]")
				i++
			default:
				_, n := utf8.DecodeRuneInString(g[i:])
				b.WriteString(regexp.QuoteMeta(g[i : i+n]))
				i += n
			}
		}
		b.WriteString("$")
		re, e := regexp.Compile(b.String())
		if e != nil {
			return nil, e
		}
		out = append(out, re)
	}
	return out, nil
}
func matchesGlob(rs []*regexp.Regexp, path string) bool {
	path = filepath.ToSlash(path)
	for _, r := range rs {
		if r.MatchString(path) {
			return true
		}
	}
	return false
}
