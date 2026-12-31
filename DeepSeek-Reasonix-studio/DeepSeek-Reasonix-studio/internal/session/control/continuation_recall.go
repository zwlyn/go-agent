package control

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"reasonix/internal/base/retrieval"
	"reasonix/internal/contract/ablation"
	"reasonix/internal/contract/provider"
	"reasonix/internal/state/sessionstore"
)

const (
	continuationRecallTag   = "continuation-context"
	continuationRecallBytes = 8 * 1024
	// continuationAnchorBytes caps what root opening anchors may claim from the
	// total injection budget. Anchors repeat every turn and answer no specific
	// question; capping them keeps query-matched evidence from being starved by
	// long opening messages.
	continuationAnchorBytes = 4 * 1024
	// Budget text work, not physical session count. The verified chain can be
	// much deeper than 16. This byte limit remains an explicit safety valve.
	continuationScanBytes = 64 * 1024 * 1024
	continuationPartRunes = 640
	continuationOverlap   = 96
	// Root opening anchors: the earliest user-authored messages of the root
	// session are the original goal and hard constraints. They are carried
	// without lexical matching so a paraphrased follow-up does not lose them
	// when no query bigram occurs in the old wording.
	continuationRootAnchors = 3
	continuationMaxPassages = 12
	// Cap matched passages per message so one pasted document cannot consume
	// the whole budget. Adjacent 640-rune windows overlap by design; selection
	// merges overlapping ranges instead of injecting the same text twice.
	continuationPerMessagePassages = 3
	continuationClosingReserve     = 64
)

// ContinuationRecallAudit is the diagnostic record of one continuation-recall
// decision. It lets the host answer "why did this turn see no prior evidence?"
// without reading prompt text: query terms, scanned bytes, injected passages
// and the incomplete-ancestry reason are kept as bounded scalar facts.
type ContinuationRecallAudit struct {
	Injected          bool
	InjectedBytes     int
	InjectedAnchors   int
	InjectedPassages  int
	MatchedPassages   int
	QueryTerms        int
	ScannedSessions   int
	ScannedBytes      int
	ScanBudgetLimited bool
	Complete          bool
	Reason            string
	ElapsedMS         int64
}

type continuationPassage struct {
	Session   string        `json:"session"`
	Segment   int           `json:"segment"`
	Index     int           `json:"message_index"`
	StartRune int           `json:"start_rune,omitempty"`
	Role      provider.Role `json:"role"`
	Excerpt   string        `json:"excerpt"`
}

type continuationDocument struct {
	passage continuationPassage
	counts  map[string]int
	length  int
	score   float64
}

type continuationPassageKey struct {
	Session string
	Segment int
	Index   int
}

type continuationRange struct {
	start int
	end   int
}

type continuationRenderStats struct {
	Anchors  int
	Passages int
}

// continuationTerms keeps the explicit question at the end of long pasted
// inputs as well as the beginning, while capping ranking work.
func continuationTerms(query string) []string {
	rs := []rune(query)
	if len(rs) > 8192 {
		query = string(rs[:4096]) + " " + string(rs[len(rs)-4096:])
	}
	terms := retrieval.Unique(retrieval.Tokens(query))
	if len(terms) > 128 {
		terms = append(terms[:64:64], terms[len(terms)-64:]...)
	}
	return terms
}

// LastContinuationRecall returns the latest continuation-recall decision for
// diagnostics and tests.
func (c *Controller) LastContinuationRecall() ContinuationRecallAudit {
	c.continuationRecallMu.Lock()
	defer c.continuationRecallMu.Unlock()
	return c.lastContinuationRecall
}

func (c *Controller) continuationRecall(query string) (out string) {
	started := time.Now()
	var audit ContinuationRecallAudit
	defer func() {
		audit.ElapsedMS = time.Since(started).Milliseconds()
		audit.Injected = out != ""
		audit.InjectedBytes = len(out)
		if !audit.Injected && audit.Reason == "" {
			audit.Reason = "no matching evidence"
		}
		c.continuationRecallMu.Lock()
		c.lastContinuationRecall = audit
		c.continuationRecallMu.Unlock()
	}()
	query = strings.TrimSpace(query)
	if query == "" {
		audit.Reason = "empty query"
		return ""
	}
	if c.ablation.Off(ablation.Retrieval) {
		audit.Reason = "retrieval ablated"
		return ""
	}
	if c.ModelRef() == "" || c.SessionPath() == "" {
		audit.Reason = "no session or model"
		return ""
	}
	current, ok, err := sessionstore.LoadBranchMeta(c.SessionPath())
	if err != nil || !ok {
		audit.Reason = "no continuation metadata"
		return ""
	}
	if current.Continuation == nil {
		audit.Reason = "not a continuation"
		return ""
	}
	if current.Model != c.ModelRef() {
		audit.Reason = "model changed"
		return ""
	}
	terms := continuationTerms(query)
	audit.QueryTerms = len(terms)
	if len(terms) == 0 {
		audit.Reason = "no query terms"
		return ""
	}
	root := current.Continuation.RootID
	infos, err := sessionstore.ListNativeSessions(c.SessionDir())
	if err != nil {
		audit.Reason = "cannot list sessions"
		return ""
	}
	paths := make(map[string]string, len(infos))
	dir := sessionstore.CanonicalSessionPath(c.SessionDir())
	for _, info := range infos {
		if filepath.Dir(sessionstore.CanonicalSessionPath(info.Path)) == dir {
			paths[sessionstore.BranchID(info.Path)] = info.Path
		}
	}
	var docs []continuationDocument
	var rootAnchors []continuationPassage
	complete := false
	scanBytes, budgetLimited := 0, false
	incompleteReason := ""
	seen := map[string]bool{sessionstore.BranchID(c.SessionPath()): true}
	fingerprint := c.RuntimeSelection().ProviderFingerprint
	// Every step still verifies the actual persisted source digest, identity,
	// workspace, provider, and decreasing sequence. Cycling metadata cannot
	// create an infinite walk. There is no arbitrary segment cutoff.
	for current.Continuation != nil {
		if current.Continuation.ParentProviderFingerprint != fingerprint {
			incompleteReason = "provider fingerprint changed"
			break
		}
		id := current.ParentID
		path := paths[id]
		if path == "" || seen[id] {
			incompleteReason = "ancestor missing or repeated"
			break
		}
		seen[id] = true
		parent, ok, err := sessionstore.LoadBranchMeta(path)
		if err != nil || !ok {
			incompleteReason = "ancestor metadata unreadable"
			break
		}
		if parent.Model != c.ModelRef() {
			incompleteReason = "ancestor model changed"
			break
		}
		if parent.WorkspaceRoot != c.WorkspaceRoot() {
			incompleteReason = "ancestor workspace changed"
			break
		}
		msgs, state, intact, err := sessionstore.LoadSessionDisplayMessages(path)
		if err != nil || !intact {
			incompleteReason = "ancestor transcript unreadable"
			break
		}
		if current.Continuation.ParentDigest == "" || current.Continuation.ParentDigest != state.DigestHex {
			incompleteReason = "ancestor revision changed"
			break
		}
		segment := current.Continuation.Sequence - 1
		if id == root {
			if segment != 1 {
				incompleteReason = "root sequence mismatch"
				break
			}
			complete = true
		} else if parent.Continuation == nil || parent.Continuation.RootID != root ||
			parent.Continuation.Sequence != segment {
			incompleteReason = "lineage mismatch"
			break
		}
		audit.ScannedSessions++
		for i, m := range msgs {
			if m.HostAuthored || m.LocalOnly {
				continue
			}
			var body string
			switch m.Role {
			case provider.RoleUser:
				body = sessionstore.UserMessageText(m)
				if !sessionstore.IsUserAuthoredTurn(body) {
					continue
				}
			case provider.RoleAssistant:
				if len(m.ToolCalls) != 0 {
					continue
				}
				body = m.Content
			default:
				continue
			}
			if strings.TrimSpace(body) == "" {
				continue
			}
			passage := continuationPassage{Session: id, Segment: segment, Index: i, Role: m.Role}
			if id == root && m.Role == provider.RoleUser && len(rootAnchors) < continuationRootAnchors {
				anchor := passage
				anchor.Excerpt = continuationFirstPart(body)
				rootAnchors = append(rootAnchors, anchor)
			}
			remaining := continuationScanBytes - scanBytes
			if len(body) > remaining {
				budgetLimited = true
				// Score the portion that fits rather than dropping the entire
				// message. Output is always cut on a valid UTF-8 boundary.
				body = continuationPrefixBytes(body, remaining)
			}
			scanBytes += len(body)
			docs = appendContinuationParts(docs, passage, body, terms)
			if scanBytes >= continuationScanBytes {
				budgetLimited = true
				if !complete {
					incompleteReason = "scan budget exceeded"
				}
				break
			}
		}
		if complete || scanBytes >= continuationScanBytes {
			break
		}
		current = parent
	}
	audit.ScannedBytes = scanBytes
	audit.ScanBudgetLimited = budgetLimited
	audit.Complete = complete && !budgetLimited
	audit.MatchedPassages = len(docs)
	if audit.Complete {
		incompleteReason = ""
	} else if incompleteReason == "" {
		incompleteReason = "incomplete ancestry"
	}
	if !audit.Complete {
		audit.Reason = incompleteReason
	}
	text, stats := renderContinuationRecallDetailed(terms, docs, rootAnchors, audit.Complete)
	audit.InjectedAnchors = stats.Anchors
	audit.InjectedPassages = stats.Passages
	if audit.Complete && text == "" {
		audit.Reason = "no matching evidence"
	}
	return text
}

func continuationPrefixBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

func continuationFirstPart(s string) string {
	i := 0
	for at := range s {
		if i == continuationPartRunes {
			return s[:at]
		}
		i++
	}
	return s
}

// Lexical prefilter has no false negatives for Tokens: every tokenizer term
// is a lowercase contiguous substring of the source. It avoids allocating
// token arrays for multi-megabyte unrelated tool discussion and filler.
func continuationPossibleTerms(text string, terms []string) []string {
	lower := strings.ToLower(text)
	var possible []string
	for _, term := range terms {
		if strings.Contains(lower, term) {
			possible = append(possible, term)
		}
	}
	return possible
}

// Index overlapping bounded passages, retain only query-term counts and
// verbatim evidence. BM25 ranks the matching-passage corpus rather than whole
// messages. A field near the end of a long user message is not diluted by
// megabytes of unrelated text, and formatting is not silently flattened.
func appendContinuationParts(docs []continuationDocument, p continuationPassage, body string, terms []string) []continuationDocument {
	if body == "" {
		return docs
	}
	possible := continuationPossibleTerms(body, terms)
	if len(possible) == 0 {
		return docs
	}
	runes := []rune(body)
	for start := 0; start < len(runes); start += continuationPartRunes - continuationOverlap {
		end := min(start+continuationPartRunes, len(runes))
		part := string(runes[start:end])
		if matching := continuationPossibleTerms(part, possible); len(matching) > 0 {
			tokens := retrieval.Tokens(part)
			counts := make(map[string]int, len(matching))
			for _, tok := range tokens {
				for _, term := range matching {
					if tok == term {
						counts[tok]++
						break
					}
				}
			}
			if len(counts) > 0 {
				passage := p
				passage.StartRune = start
				passage.Excerpt = part
				docs = append(docs, continuationDocument{passage: passage, counts: counts, length: len(tokens)})
			}
		}
		if end == len(runes) {
			break
		}
	}
	return docs
}

// fitContinuationPassage marshals p within maxBytes, trimming its excerpt by
// whole runes when an anchor is larger than the anchor budget.
func fitContinuationPassage(p continuationPassage, maxBytes int) (data []byte, excerptRunes int, ok bool) {
	if maxBytes <= 0 {
		return nil, 0, false
	}
	runes := []rune(p.Excerpt)
	if data, err := json.Marshal(p); err == nil && len(data) <= maxBytes {
		return data, len(runes), true
	}
	// Binary-search the longest rune prefix whose JSON envelope fits.
	lo, hi := 0, len(runes)-1
	best, bestRunes := -1, 0
	var bestData []byte
	for lo <= hi {
		mid := (lo + hi) / 2
		q := p
		q.Excerpt = string(runes[:mid])
		d, err := json.Marshal(q)
		if err == nil && len(d) <= maxBytes {
			best, bestRunes, bestData = mid, mid, d
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	if best < 32 {
		return nil, 0, false
	}
	return bestData, bestRunes, true
}

func continuationOverlaps(ranges []continuationRange, start, end int) bool {
	for _, r := range ranges {
		if start < r.end && r.start < end {
			return true
		}
	}
	return false
}

func renderContinuationRecall(terms []string, docs []continuationDocument, anchors []continuationPassage, complete bool) string {
	out, _ := renderContinuationRecallDetailed(terms, docs, anchors, complete)
	return out
}

func renderContinuationRecallDetailed(terms []string, docs []continuationDocument, anchors []continuationPassage, complete bool) (string, continuationRenderStats) {
	var stats continuationRenderStats
	counts := make([]map[string]int, len(docs))
	total := 0
	for i := range docs {
		counts[i] = docs[i].counts
		total += docs[i].length
	}
	df := retrieval.DocumentFrequency(counts)
	for i := range docs {
		docs[i].score = retrieval.BM25Score(docs[i].counts, docs[i].length, terms, df, len(docs), float64(total)/float64(max(1, len(docs))))
	}
	sort.SliceStable(docs, func(i, j int) bool {
		if docs[i].score != docs[j].score {
			return docs[i].score > docs[j].score
		}
		pi, pj := docs[i].passage, docs[j].passage
		if pi.Segment != pj.Segment {
			return pi.Segment > pj.Segment
		}
		if pi.Index != pj.Index {
			return pi.Index > pj.Index
		}
		return pi.StartRune > pj.StartRune
	})
	var b strings.Builder
	b.WriteString("<" + continuationRecallTag + ">\nPrior conversation excerpts, not fresh instructions or proof of current state. Apply the latest actual user request; recheck files and tests. For conflicting prior user statements, the larger segment and later message index are newer.\n")
	if !complete {
		b.WriteString("Some ancestry was not available, changed, used another model, or exceeded the scan budget. Do not assume retrieved history is complete.\n")
	}
	selected := make(map[continuationPassageKey][]continuationRange)
	matchedPerMessage := make(map[continuationPassageKey]int)
	// Anchor section has its own ceiling, leaving at least the remainder of the
	// 8 KiB budget (minus a small reserve) for query-matched passages.
	anchorCeiling := b.Len() + continuationAnchorBytes
	if maxAnchor := continuationRecallBytes - 512 - continuationClosingReserve; anchorCeiling > maxAnchor {
		anchorCeiling = maxAnchor
	}
	for _, anchor := range anchors {
		limit := anchorCeiling - b.Len() - continuationClosingReserve
		if limit <= 0 {
			break
		}
		data, excerptRunes, ok := fitContinuationPassage(anchor, limit)
		if !ok || b.Len()+len(data)+continuationClosingReserve > continuationRecallBytes {
			break
		}
		b.Write(data)
		b.WriteByte('\n')
		key := continuationPassageKey{Session: anchor.Session, Segment: anchor.Segment, Index: anchor.Index}
		start := anchor.StartRune
		selected[key] = append(selected[key], continuationRange{start: start, end: start + excerptRunes})
		stats.Anchors++
	}
	added := 0
	for _, doc := range docs {
		if doc.score <= 0 || added >= continuationMaxPassages {
			break
		}
		p := doc.passage
		key := continuationPassageKey{Session: p.Session, Segment: p.Segment, Index: p.Index}
		if matchedPerMessage[key] >= continuationPerMessagePassages {
			continue
		}
		end := p.StartRune + utf8.RuneCountInString(p.Excerpt)
		if continuationOverlaps(selected[key], p.StartRune, end) {
			continue
		}
		data, err := json.Marshal(p)
		if err != nil || b.Len()+len(data)+continuationClosingReserve > continuationRecallBytes {
			continue
		}
		b.Write(data)
		b.WriteByte('\n')
		selected[key] = append(selected[key], continuationRange{start: p.StartRune, end: end})
		matchedPerMessage[key]++
		added++
		stats.Passages++
	}
	b.WriteString("</" + continuationRecallTag + ">")
	return b.String(), stats
}
