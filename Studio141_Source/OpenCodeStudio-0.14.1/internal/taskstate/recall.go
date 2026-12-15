package taskstate

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"opencode-studio/internal/message"
)

// Candidate indexes short structured observations, not conclusions. The text
// remains in the original transcript; the index cannot authorize operations.
const MaxCandidates = 64
const MaxRecallNotes = 4
const MaxRecallBytes = 512

type Candidate struct {
	Record     int    `json:"record"`
	CharOffset int    `json:"charOffset"`
	CharLength int    `json:"charLength"`
	EvidenceID string `json:"evidenceId"`
	Epoch      uint64 `json:"epoch"`
	Key        string `json:"key"`
}

// Query is lexical, not a semantic relevance or correctness claim. CJK
// bigrams allow short Chinese field labels to match task text.
func terms(text string) map[string]bool {
	out := map[string]bool{}
	if len(text) > 8192 {
		text = text[:8192]
	}
	var word []rune
	var han rune
	flush := func() {
		if len(word) >= 3 && len(word) <= 64 {
			w := strings.ToLower(string(word))
			switch w {
			case "the", "and", "for", "with", "from", "read", "file", "files", "write", "result", "data", "record", "records", "exact", "value", "values", "task", "test", "output", "input", "use", "this", "that", "please", "all":
			default:
				out[w] = true
			}
		}
		word = word[:0]
	}
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			flush()
			if han != 0 {
				out[string([]rune{han, r})] = true
			}
			han = r
			continue
		}
		han = 0
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			word = append(word, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}
func relevance(key string, q map[string]bool) int {
	n := 0
	for t := range terms(key) {
		if q[t] {
			n++
		}
	}
	return n
}

// Reject obvious credential fields and common credential prefixes. This is
// defense in depth, not a general secret detector. Only earlier local read
// data already sent to the selected model is eligible.
func structured(line string) (string, bool) {
	i := strings.IndexAny(line, "=:：")
	if i <= 0 {
		return "", false
	}
	key := strings.TrimSpace(line[:i])
	val := strings.TrimSpace(strings.TrimLeft(line[i:], "=:："))
	if key == "" || val == "" || len(key) > 96 || len(line) > MaxNoteBytes || !utf8.ValidString(line) {
		return "", false
	}
	for _, r := range key {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == ' ') {
			return "", false
		}
	}
	if !unicode.IsLetter([]rune(key)[0]) {
		return "", false
	}
	lower := strings.ToLower(key + " " + val)
	for _, bad := range []string{"password", "passwd", "secret", "credential", "api_key", "apikey", "api key", "token", "access_token", "refresh_token", "private_key", "private key", "authorization", "bearer ", "sk-", "密码", "密钥", "令牌"} {
		if strings.Contains(lower, bad) {
			return "", false
		}
	}
	return key, true
}

// ObserveRead is called once, after a successful local text read has been
// committed to the in-memory transcript. Bounded metadata only; no model call.
func (s *State) ObserveRead(index int, h message.ChatMessage, query string) {
	if s == nil || index <= s.Anchor {
		return
	}
	r := s.find(index)
	if r == nil || r.Tool != "read_file" || r.Status != "finished" || h.Role != "tool" || h.ToolCallID != r.CallID || len(h.Images) > 0 || len(h.PDFs) > 0 || len(h.ResponseItems) > 0 {
		return
	}
	q := terms(query)
	if len(q) == 0 {
		return
	}
	// read_file normally returns numbered lines, with bounded page size.
	var found []Candidate
	offset := 0
	for _, line := range strings.Split(h.Content, "\n") {
		prefix := 0
		if i := strings.Index(line, ": "); i > 0 {
			digits := true
			for _, ch := range line[:i] {
				if ch < '0' || ch > '9' {
					digits = false
					break
				}
			}
			if digits {
				prefix = i + 2
			}
		}
		body := line[prefix:]
		key, ok := structured(body)
		if ok && relevance(key, q) > 0 {
			found = append(found, Candidate{index, offset + prefix, utf8.RuneCountInString(body), r.ID, r.Epoch, key})
		}
		offset += utf8.RuneCountInString(line) + 1
	}
	sort.SliceStable(found, func(i, j int) bool { return relevance(found[i].Key, q) > relevance(found[j].Key, q) })
	if len(found) > 16 {
		found = found[:16]
	}
	// Make a repeated ObserveRead call idempotent. Keep bounded recent index.
	kept := s.Candidates[:0]
	for _, c := range s.Candidates {
		if c.Record != index {
			kept = append(kept, c)
		}
	}
	s.Candidates = append(kept, found...)
	if len(s.Candidates) > MaxCandidates {
		s.Candidates = append([]Candidate(nil), s.Candidates[len(s.Candidates)-MaxCandidates:]...)
	}
}

// QueryText derives relevance only from the original task, user steering and
// unfinished checklist. The caller may provide the checklist separately.
func (s *State) QueryText(history []message.ChatMessage, pending string) string {
	if s == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(pending)
	b.WriteByte('\n')
	for i := len(s.Steering) - 1; i >= 0; i-- {
		n := s.Steering[i]
		if n > 0 && n <= len(history) && history[n-1].Role == "user" {
			b.WriteString(history[n-1].Content)
			b.WriteByte('\n')
		}
		if b.Len() > 8192 {
			break
		}
	}
	if s.Anchor > 0 && s.Anchor <= len(history) && history[s.Anchor-1].Role == "user" {
		b.WriteString(history[s.Anchor-1].Content)
	}
	return b.String()
}

// Recall verifies provenance again, excludes already visible excerpts and
// conservatively suppresses automatic observations after any possible write.
// Manual pins retain their existing explicit historical semantics.
func (s *State) Recall(history []message.ChatMessage, query string, visible func(Note) bool) []Note {
	if s == nil {
		return nil
	}
	q := terms(query)
	if len(q) == 0 {
		return nil
	}
	type ranked struct {
		n     Note
		score int
	}
	var pool []ranked
	runes := map[int][]rune{}
	seen := map[string]bool{}
	for _, n := range s.Notes {
		seen[n.Text] = true
	}
	for i := len(s.Candidates) - 1; i >= 0; i-- {
		c := s.Candidates[i]
		score := relevance(c.Key, q)
		if score == 0 || c.Epoch != s.Epoch || c.Record <= s.Anchor || c.Record > len(history) || c.CharOffset < 0 || c.CharLength <= 0 || c.CharLength > MaxNoteBytes {
			continue
		}
		r := s.find(c.Record)
		if r == nil || r.ID != c.EvidenceID || r.Status != "finished" || r.Tool != "read_file" || r.Epoch != c.Epoch {
			continue
		}
		h := history[c.Record-1]
		if h.Role != "tool" || h.ToolCallID != r.CallID || len(h.Images) > 0 || len(h.PDFs) > 0 || len(h.ResponseItems) > 0 {
			continue
		}
		rs, cached := runes[c.Record]
		if !cached {
			rs = []rune(h.Content)
			runes[c.Record] = rs
		}
		if c.CharOffset > len(rs) || c.CharLength > len(rs)-c.CharOffset {
			continue
		}
		text := string(rs[c.CharOffset : c.CharOffset+c.CharLength])
		key, ok := structured(text)
		if !ok || key != c.Key || seen[text] {
			continue
		}
		n := Note{Text: text, Record: c.Record, CharOffset: c.CharOffset, EvidenceID: c.EvidenceID, Epoch: c.Epoch}
		seen[text] = true
		if visible != nil && visible(n) {
			continue
		}
		pool = append(pool, ranked{n, score})
	}
	sort.SliceStable(pool, func(i, j int) bool { return pool[i].score > pool[j].score })
	var out []Note
	used := 0
	for _, p := range pool {
		if len(out) >= MaxRecallNotes {
			break
		}
		if used+len(p.n.Text) > MaxRecallBytes {
			continue
		}
		out = append(out, p.n)
		used += len(p.n.Text)
	}
	return out
}
