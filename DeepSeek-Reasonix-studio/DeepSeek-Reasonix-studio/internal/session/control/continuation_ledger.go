package control

import (
	"encoding/json"
	"os"
	"strings"
	"unicode/utf8"

	"reasonix/internal/base/fileutil"
	"reasonix/internal/contract/provider"
	"reasonix/internal/state/sessionstore"
	"reasonix/internal/state/store"
)

const (
	continuationLedgerVersion        = 1
	continuationLedgerMaxConstraints = 64
	continuationLedgerMaxFileBytes   = 8 * 1024
	continuationLedgerTextRunes      = 240
	// The ledger is a durable, query-independent section inside the same 8 KiB
	// recall injection budget. It is capped so anchors and matched passages
	// still get room.
	continuationLedgerSectionBytes = 2 * 1024
)

// continuationConstraint is one durable user requirement extracted from an
// earlier segment. It stays verbatim apart from whitespace normalization and
// length trimming, and keeps its source pointer so the model can audit it.
type continuationConstraint struct {
	Text         string `json:"text"`
	Session      string `json:"session,omitempty"`
	Segment      int    `json:"segment,omitempty"`
	MessageIndex int    `json:"message_index,omitempty"`
}

type continuationConstraintLedger struct {
	Version     int                      `json:"version"`
	Constraints []continuationConstraint `json:"constraints"`
}

func continuationLedgerPath(sessionPath string) string {
	return store.SessionContinuationLedger(sessionPath)
}

func normalizeContinuationConstraint(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func fitContinuationConstraintText(text string) string {
	text = normalizeContinuationConstraint(text)
	if utf8.RuneCountInString(text) <= continuationLedgerTextRunes {
		return text
	}
	return rolloverTruncateRunes(text, continuationLedgerTextRunes)
}

func continuationConstraintKey(text string) string {
	return strings.ToLower(normalizeContinuationConstraint(text))
}

func sanitizeContinuationConstraints(in []continuationConstraint) []continuationConstraint {
	out := make([]continuationConstraint, 0, min(len(in), continuationLedgerMaxConstraints))
	seen := make(map[string]bool, len(in))
	for _, item := range in {
		item.Text = fitContinuationConstraintText(item.Text)
		if utf8.RuneCountInString(item.Text) < 4 {
			continue
		}
		key := continuationConstraintKey(item.Text)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, item)
	}
	if len(out) > continuationLedgerMaxConstraints {
		out = out[len(out)-continuationLedgerMaxConstraints:]
	}
	for len(out) > 0 {
		data, err := json.Marshal(continuationConstraintLedger{Version: continuationLedgerVersion, Constraints: out})
		if err == nil && len(data) <= continuationLedgerMaxFileBytes {
			break
		}
		out = out[1:]
	}
	return out
}

func loadContinuationLedger(sessionPath string) []continuationConstraint {
	path := continuationLedgerPath(sessionPath)
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > continuationLedgerMaxFileBytes {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > continuationLedgerMaxFileBytes {
		return nil
	}
	var ledger continuationConstraintLedger
	if err := json.Unmarshal(raw, &ledger); err != nil || ledger.Version != continuationLedgerVersion {
		return nil
	}
	return sanitizeContinuationConstraints(ledger.Constraints)
}

func writeContinuationLedger(sessionPath string, constraints []continuationConstraint) error {
	path := continuationLedgerPath(sessionPath)
	if path == "" {
		return nil
	}
	constraints = sanitizeContinuationConstraints(constraints)
	data, err := json.MarshalIndent(continuationConstraintLedger{
		Version: continuationLedgerVersion, Constraints: constraints,
	}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fileutil.AtomicWriteFile(path, data, 0o600)
}

// mergeRolloverContinuationLedger copies the source segment's ledger and adds
// requirement lines from its user-authored messages. Host handoffs and tool
// records are excluded; the resulting ledger is written beside the child only
// after the child transcript is durable.
func mergeRolloverContinuationLedger(sourcePath string, sourceID string, sourceSegment int, msgs []provider.Message) []continuationConstraint {
	merged := append([]continuationConstraint(nil), loadContinuationLedger(sourcePath)...)
	seen := make(map[string]bool, len(merged))
	for _, item := range merged {
		seen[continuationConstraintKey(item.Text)] = true
	}
	for i, m := range msgs {
		if m.LocalOnly || m.HostAuthored || m.Role != provider.RoleUser {
			continue
		}
		text := sessionstore.UserMessageText(m)
		if !sessionstore.IsUserAuthoredTurn(text) {
			continue
		}
		for _, raw := range strings.Split(text, "\n") {
			line := fitContinuationConstraintText(raw)
			if utf8.RuneCountInString(line) < 4 || !rolloverIsRequirementLine(line) {
				continue
			}
			key := continuationConstraintKey(line)
			if seen[key] {
				continue
			}
			seen[key] = true
			merged = append(merged, continuationConstraint{
				Text: line, Session: sourceID, Segment: sourceSegment, MessageIndex: i,
			})
		}
	}
	return sanitizeContinuationConstraints(merged)
}

// renderContinuationLedgerSection renders as many durable constraints as fit in
// maxBytes. The header states provenance so constraints are not mistaken for a
// fresh user instruction.
func renderContinuationLedgerSection(constraints []continuationConstraint, maxBytes int) (string, int) {
	if len(constraints) == 0 || maxBytes <= 0 {
		return "", 0
	}
	const open = "Persistent user constraints from earlier segments (verbatim excerpts, not verified; the latest actual user request wins):\n<continuation-constraints>\n"
	const closeTag = "</continuation-constraints>\n"
	if len(open)+len(closeTag) > maxBytes {
		return "", 0
	}
	var body strings.Builder
	body.WriteString(open)
	used := len(open) + len(closeTag)
	count := 0
	for _, constraint := range constraints {
		line, err := json.Marshal(constraint)
		if err != nil {
			continue
		}
		if used+len(line)+1 > maxBytes {
			break
		}
		body.Write(line)
		body.WriteByte('\n')
		used += len(line) + 1
		count++
	}
	if count == 0 {
		return "", 0
	}
	body.WriteString(closeTag)
	return body.String(), count
}
