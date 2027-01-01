package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/state/sessionstore"
)

const (
	workspaceRecallMaxSessions = 24
	workspaceRecallMaxFileSize = 4 << 20
	workspaceRecallMaxHits     = 6
	workspaceRecallBytes       = 3600
	workspaceRecallExcerpt     = 260
)

type workspaceRecallHit struct {
	score   int
	session string
	when    string
	role    string
	excerpt string
}

// workspaceRecordRecall searches other sessions of the same workspace for raw
// message records matching query, returning bounded, clearly-labelled excerpts.
// It is a bounded linear scan (recent sessions, size cap) rather than an index:
// records are historical facts, and the caller is told to re-read current files
// and rerun checks before relying on them.
func (a *Agent) workspaceRecordRecall(req tool.RecallRequest) (tool.RecallResult, error) {
	if a == nil || strings.TrimSpace(a.sess.path) == "" {
		return tool.RecallResult{}, fmt.Errorf("recall: workspace scope needs a persisted session")
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return tool.RecallResult{}, fmt.Errorf("recall: workspace scope needs a query")
	}
	terms := workspaceQueryTerms(query)
	if len(terms) == 0 {
		return tool.RecallResult{}, fmt.Errorf("recall: query has no searchable terms")
	}
	limit := req.Limit
	if limit <= 0 {
		limit = workspaceRecallMaxHits
	}
	if limit > 20 {
		limit = 20
	}
	dir := filepath.Dir(a.sess.path)
	infos, err := sessionstore.ListSessions(dir)
	if err != nil {
		return tool.RecallResult{}, fmt.Errorf("recall: list workspace sessions: %w", err)
	}
	root := filepath.Clean(strings.TrimSpace(a.writeWorkspaceRoot))
	current := filepath.Clean(a.sess.path)
	candidates := make([]sessionstore.SessionInfo, 0, len(infos))
	for _, info := range infos {
		if filepath.Clean(info.Path) == current {
			continue
		}
		if root != "" && strings.TrimSpace(info.WorkspaceRoot) != "" && filepath.Clean(info.WorkspaceRoot) != root {
			continue
		}
		candidates = append(candidates, info)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].LastActivityAt.After(candidates[j].LastActivityAt)
	})
	if len(candidates) > workspaceRecallMaxSessions {
		candidates = candidates[:workspaceRecallMaxSessions]
	}
	var hits []workspaceRecallHit
	scanned := 0
	for _, info := range candidates {
		if st, err := os.Stat(info.Path); err != nil || st.Size() > workspaceRecallMaxFileSize {
			continue
		}
		sess, err := sessionstore.LoadSession(info.Path)
		if err != nil {
			continue
		}
		scanned++
		label := strings.TrimSpace(info.CustomTitle)
		if label == "" {
			label = filepath.Base(info.Path)
		}
		when := info.LastActivityAt.Format("2006-01-02")
		for _, m := range sess.Snapshot() {
			if m.Role != provider.RoleUser && m.Role != provider.RoleAssistant {
				continue
			}
			if m.LocalOnly || m.Derived || m.HostAuthored || len(m.ToolCalls) > 0 {
				continue
			}
			content := strings.TrimSpace(m.Content)
			if m.Role == provider.RoleUser {
				// Record only what the person actually said: strip controller
				// blocks (repo map, continuation recall, language prefs, policy)
				// so searching a host tag neither hits nor leaks markup.
				if !sessionstore.IsUserAuthoredTurn(m.Content) {
					continue
				}
				content = strings.TrimSpace(sessionstore.UserSaidText(m.Content))
			}
			if content == "" {
				continue
			}
			score, firstTerm := workspaceMatchScore(content, terms)
			if score == 0 {
				continue
			}
			hits = append(hits, workspaceRecallHit{
				score: score, session: label, when: when, role: string(m.Role),
				excerpt: excerptAround(content, firstTerm, workspaceRecallExcerpt),
			})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	if len(hits) > limit {
		hits = hits[:limit]
	}
	var b strings.Builder
	b.WriteString("<workspace-records>\n")
	b.WriteString("Historical records from other sessions in this workspace. They are facts as recorded at that time, not guaranteed current: re-read files and rerun checks before relying on them.\n")
	if len(hits) == 0 {
		b.WriteString("No matching records found.\n")
	}
	for _, h := range hits {
		line := fmt.Sprintf("- [%s · %s · %s] %s\n", h.session, h.when, h.role, h.excerpt)
		if b.Len()+len(line) > workspaceRecallBytes {
			break
		}
		b.WriteString(line)
	}
	b.WriteString("</workspace-records>")
	return tool.RecallResult{Text: b.String(), Searched: scanned, Tokens: b.Len() / 4}, nil
}

func workspaceQueryTerms(query string) []string {
	lower := strings.ToLower(query)
	var terms []string
	seen := map[string]bool{}
	add := func(t string) {
		if t == "" || seen[t] || len([]rune(t)) < 2 {
			return
		}
		seen[t] = true
		terms = append(terms, t)
	}
	var word, cjk []rune
	flushWord := func() {
		if len(word) >= 2 {
			add(string(word))
		}
		word = word[:0]
	}
	flushCJK := func() {
		if len(cjk) == 1 {
			// Single Han char is too ambiguous to search on its own.
		} else {
			for i := 0; i+1 < len(cjk); i++ {
				add(string(cjk[i : i+2]))
			}
		}
		cjk = cjk[:0]
	}
	for _, r := range lower {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return terms
}

func workspaceMatchScore(content string, terms []string) (int, string) {
	lower := strings.ToLower(content)
	score := 0
	first := ""
	for _, t := range terms {
		if strings.Contains(lower, t) {
			score++
			if first == "" {
				first = t
			}
		}
	}
	return score, first
}

func excerptAround(content, term string, maxRunes int) string {
	content = strings.Join(strings.Fields(content), " ")
	runes := []rune(content)
	if len(runes) <= maxRunes {
		return content
	}
	idx := strings.Index(strings.ToLower(content), strings.ToLower(term))
	if idx < 0 {
		return string(runes[:maxRunes]) + "…"
	}
	// Byte index -> rune index (ToLower of ASCII/CJK preserves byte offsets).
	prefixRunes := utf8.RuneCountInString(content[:idx])
	start := prefixRunes - maxRunes/3
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		start = max(0, end-maxRunes)
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}
