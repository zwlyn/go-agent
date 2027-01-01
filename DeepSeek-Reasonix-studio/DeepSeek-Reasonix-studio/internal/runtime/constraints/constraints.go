// Package constraints keeps a small, host-owned ledger of explicit standing
// constraints the user stated in this conversation (must / must not / only /
// keep compatible ...). It is deterministic: no model call decides what is a
// constraint, and every entry is quoted from a real user turn so the model can
// be held to it later without relying on attention over a long transcript.
package constraints

import (
	"regexp"
	"sort"
	"strings"

	"reasonix/internal/contract/provider"
	"reasonix/internal/state/sessionstore"
)

// MaxConstraints bounds the ledger: the most recent constraints win.
const MaxConstraints = 12

// maxConstraintRunes keeps one entry quotable rather than a pasted document.
const maxConstraintRunes = 220

// BlockTag is the transient user-block tag the ledger renders under. Older
// copies are dropped from retained history through SupersededUserBlockTags.
const BlockTag = "task-constraints"

type constraint struct {
	text   string
	subj   string // dedupe key for prohibitions / "only" rules on the same object
	origin string // raw user message the constraint was quoted from
}

var cueRE = regexp.MustCompile(`(?i)(必须|务必|一定要|只能|只改|只允许|只许|不要|不能|不得|禁止|不允许|别改|别动|不用改|不需要改|保持[^。；;]{0,24}兼容|保持兼容|保留|must not|cannot|can't|do not|don't|never|only\b|keep [^.;]{0,30}compatible|preserve|should not|without changing|no changes to|以后|今后|从现在起|每次|记住|始终|一律|from now on|always\b|prefer\b|by default)`)

// FromMessages builds the ledger from real user turns, in order, plus any
// inherited handoff block. Later entries replace earlier ones with the same
// dedupe key; duplicates collapse to the newest copy.
func FromMessages(msgs []provider.Message) []string {
	var ledger []constraint
	for _, m := range msgs {
		if m.Role != provider.RoleUser || m.LocalOnly {
			continue
		}
		if m.HostAuthored {
			// Rollover handoffs carry the ledger across sessions in a rendered block.
			ledger = mergeInherited(ledger, m.Content)
			continue
		}
		prose := strings.TrimSpace(sessionstore.StripTransientUserBlocks(m.Content))
		if prose == "" || !sessionstore.IsUserAuthoredTurn(m.Content) {
			continue
		}
		for _, c := range Extract(prose) {
			ledger = add(ledger, constraint{text: c, subj: dedupeKey(c)})
		}
	}
	return texts(ledger)
}

// mergeInherited reads a previously rendered <task-constraints> block (from a
// rollover handoff or an earlier projected turn) back into entries.
func mergeInherited(ledger []constraint, content string) []constraint {
	start := strings.Index(content, "<"+BlockTag+">")
	end := strings.Index(content, "</"+BlockTag+">")
	if start < 0 || end < start {
		return ledger
	}
	body := content[start+len("<"+BlockTag+">") : end]
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "- ") {
			continue
		}
		text := strings.TrimSpace(strings.TrimPrefix(line, "- "))
		if text == "" {
			continue
		}
		ledger = add(ledger, constraint{text: text, subj: dedupeKey(text)})
	}
	return ledger
}

func add(ledger []constraint, c constraint) []constraint {
	if c.text == "" {
		return ledger
	}
	for i, old := range ledger {
		if old.text == c.text {
			// Refresh position: the newest copy is the standing one.
			ledger = append(ledger[:i], ledger[i+1:]...)
			break
		}
		if c.subj != "" && old.subj == c.subj {
			// A newer rule about the same object supersedes the older one.
			ledger = append(ledger[:i], ledger[i+1:]...)
			break
		}
	}
	ledger = append(ledger, c)
	if len(ledger) > MaxConstraints {
		ledger = ledger[len(ledger)-MaxConstraints:]
	}
	return ledger
}

func texts(ledger []constraint) []string {
	out := make([]string, len(ledger))
	for i, c := range ledger {
		out[i] = c.text
	}
	return out
}

// Extract returns the explicit constraint sentences in one user message.
func Extract(text string) []string {
	var out []string
	for _, raw := range splitClauses(text) {
		s := strings.TrimSpace(raw)
		s = strings.TrimLeft(s, "-*•· \t")
		s = strings.Join(strings.Fields(s), " ")
		if len([]rune(s)) < 4 {
			continue
		}
		// Questions ask about a rule; they do not enact one.
		if strings.ContainsAny(s, "？?") || strings.HasSuffix(s, "吗") || isQuestionLike(s) {
			continue
		}
		// Meta instructions about what to reply are not standing rules; keeping
		// them would pollute the ledger with transient acknowledgements.
		if metaReplyRE.MatchString(s) {
			continue
		}
		if !cueRE.MatchString(s) && !(permissionRE.MatchString(s) && pathTokenRE.MatchString(s)) {
			continue
		}
		if r := []rune(s); len(r) > maxConstraintRunes {
			s = string(r[:maxConstraintRunes]) + "…"
		}
		out = append(out, s)
	}
	return out
}

func isQuestionLike(s string) bool {
	for _, q := range []string{"能不能", "可不可以", "是否", "怎么", "如何", "为什么", "哪个", "是否", "要不要", "行不行", "好不好", "好吗", "行吗", "可以吗", "是不是"} {
		if strings.Contains(s, q) {
			return true
		}
	}
	lower := strings.ToLower(strings.TrimSpace(s))
	for _, q := range []string{"can ", "could ", "should ", "would ", "do ", "does ", "how ", "why ", "what ", "is ", "are "} {
		if strings.HasPrefix(lower, q) {
			return true
		}
	}
	return false
}

func splitClauses(text string) []string {
	// Keep question marks attached to their clause. Replacing them with a bare
	// newline dropped the only signal Extract/Preferences use to skip a question,
	// so "不要改这个文件吗？" became a standing prohibition.
	repl := strings.NewReplacer("\r\n", "\n", "\r", "\n", "。", "\n", "；", "\n", ";", "\n", "！", "\n", "!", "\n", "？", "？\n", "?", "?\n")
	text = repl.Replace(text)
	var out []string
	for _, line := range strings.Split(text, "\n") {
		// Also split a long Chinese/English sentence on full stops when the
		// clause is a bullet-free line; abbreviations are rare in user rules.
		for _, part := range strings.Split(line, ". ") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

var cueStripRE = regexp.MustCompile(`(?i)(必须|务必|一定要|只能|只改|只允许|只许|不要|不能|不得|禁止|不允许|别改|别动|不用改|不需要改|修改|改动|删除|移除|触碰|改掉|允许|准许|可以|现在|刚才|已经|must not|cannot|can't|do not|don't|never|only|should not|without changing|no changes to|keep|preserve|保持|兼容|compatible|请|把|将|要|改|动|了)`)
var permissionRE = regexp.MustCompile(`(?i)(允许|准许|可以|可)(修改|改动|编辑|删除|移除|触碰|处理|改|动|读|读取|访问|使用)`)
var pathTokenRE = regexp.MustCompile(`(?i)\b[a-z0-9_][a-z0-9_./-]*\.[a-z0-9]{1,8}\b`)
var metaReplyRE = regexp.MustCompile(`(?i)(直接|只需|只要|先)?回复(已|我|完成|一下|“|")|直接回复|先记住.*回复`)

// dedupeKey names the object a prohibitive / only rule constrains, so a newer
// rule about the same object replaces the older one. Non-prohibitive
// sentences get no key and only collapse on exact text.
func dedupeKey(s string) string {
	// A rule that names concrete files/directories is keyed by those paths so
	// a later permission ("现在允许修改 config.yaml了") supersedes an earlier
	// prohibition about the same file instead of leaving both in the ledger.
	if paths := pathTokens(s); len(paths) > 0 {
		return "path:" + strings.Join(paths, ",")
	}
	lower := strings.ToLower(s)
	prohibitive := false
	for _, cue := range []string{"不要", "不能", "不得", "禁止", "不允许", "别改", "别动", "不用改", "不需要改", "must not", "cannot", "can't", "do not", "don't", "never", "should not"} {
		if strings.Contains(lower, cue) {
			prohibitive = true
			break
		}
	}
	if !prohibitive {
		return ""
	}
	obj := cueStripRE.ReplaceAllString(s, " ")
	obj = strings.Join(strings.Fields(obj), "")
	obj = strings.Trim(obj, "，,。.:：、-—")
	if len([]rune(obj)) < 2 {
		return ""
	}
	return obj
}

func pathTokens(s string) []string {
	matches := pathTokenRE.FindAllString(strings.ToLower(s), -1)
	if len(matches) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		m = strings.Trim(m, ".,;:")
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

// Render returns the wrapped standing block, or "" when there is nothing to say.
func Render(entries []string) string {
	if len(entries) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<" + BlockTag + ">\n")
	b.WriteString("Standing user constraints from this conversation. Treat these as hard requirements; later user instructions supersede earlier ones. Re-check them before finishing.\n")
	for _, e := range entries {
		b.WriteString("- " + e + "\n")
	}
	b.WriteString("</" + BlockTag + ">")
	return b.String()
}

// BlockFromMessages is Render(FromMessages(msgs)).
func BlockFromMessages(msgs []provider.Message) string {
	return Render(FromMessages(msgs))
}

// BlockFromMessages plus one live user message that has not been appended yet.
// The live message goes through the same supersede logic as persisted turns, so
// a newer rule about the same object replaces the older one immediately instead
// of showing both conflicting rules in the injected block.
func BlockWithMessage(msgs []provider.Message, text string) string {
	var ledger []constraint
	for _, c := range FromMessages(msgs) {
		ledger = add(ledger, constraint{text: c, subj: dedupeKey(c)})
	}
	prose := strings.TrimSpace(sessionstore.StripTransientUserBlocks(text))
	for _, c := range Extract(prose) {
		ledger = add(ledger, constraint{text: c, subj: dedupeKey(c)})
	}
	return Render(texts(ledger))
}

var preferenceCueRE = regexp.MustCompile(`(?i)(以后|今后|从现在起|每次|记住|别忘了|始终|一律|from now on|always\b|remember to|prefer\b|by default)`)

// Preferences returns explicit durable-preference sentences from real user
// turns (the raw material for idle memory consolidation). They are not written
// to the memory store here; they are quoted into rollover handoffs so a
// successor can offer or persist them through the normal remember path.
func Preferences(msgs []provider.Message) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range msgs {
		if m.Role != provider.RoleUser || m.LocalOnly || m.HostAuthored {
			continue
		}
		prose := strings.TrimSpace(sessionstore.StripTransientUserBlocks(m.Content))
		if prose == "" {
			continue
		}
		for _, raw := range splitClauses(prose) {
			s := strings.Join(strings.Fields(strings.TrimLeft(strings.TrimSpace(raw), "-*•· \t")), " ")
			if len([]rune(s)) < 4 || strings.ContainsAny(s, "？?") || isQuestionLike(s) || !preferenceCueRE.MatchString(s) {
				continue
			}
			if r := []rune(s); len(r) > maxConstraintRunes {
				s = string(r[:maxConstraintRunes]) + "…"
			}
			if seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	if len(out) > 6 {
		out = out[len(out)-6:]
	}
	return out
}

// RenderPreferenceCandidates renders the handoff section for Preferences.
func RenderPreferenceCandidates(entries []string) string {
	if len(entries) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<memory-candidates>\nDurable user preferences observed in this conversation (candidates only; not saved as memories yet — persist them through remember if still relevant):\n")
	for _, e := range entries {
		b.WriteString("- " + e + "\n")
	}
	b.WriteString("</memory-candidates>")
	return b.String()
}
