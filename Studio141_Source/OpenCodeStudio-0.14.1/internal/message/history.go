package message

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

func historyRecordText(h record) string {
	var b strings.Builder
	b.WriteString(h.content)
	for _, t := range h.calls {
		fmt.Fprintf(&b, "\n[Tool call %s %s]\n%s", t.ID, t.Function.Name, t.Function.Arguments)
	}
	if h.resultID != "" {
		fmt.Fprintf(&b, "\n[Tool result for %s]", h.resultID)
	}
	if h.images+h.pdfs > 0 {
		fmt.Fprintf(&b, "\n[Attached media: %d images, %d PDFs; binary omitted]", h.images, h.pdfs)
	}
	return b.String()
}

type HistoryQuery struct {
	Index, Offset, Limit int
	CharOffset           int `json:"char_offset"`
	Chars                int
}

func ParseHistoryQuery(args string) (HistoryQuery, error) {
	var a HistoryQuery
	if e := json.Unmarshal([]byte(args), &a); e != nil {
		return a, e
	}
	return normalize(a)
}
func normalize(a HistoryQuery) (HistoryQuery, error) {
	if a.Index < 0 || a.Offset < 0 || a.Limit < 0 || a.Limit > 12 || a.CharOffset < 0 || a.Chars < 0 || a.Chars > 1500 {
		return a, errors.New("history pagination out of range")
	}
	if a.Offset == 0 {
		a.Offset = 1
	}
	if a.Limit == 0 {
		a.Limit = 8
	}
	if a.Chars == 0 {
		a.Chars = 1500
	}
	return a, nil
}

// View retains only text projections, not the private provider reasoning or media.
type record struct {
	role, content, resultID string
	calls                   []ToolCall
	images, pdfs            int
}

func project(h ChatMessage) record {
	r := record{role: h.Role, content: h.Content, resultID: h.ToolCallID, images: len(h.Images), pdfs: len(h.PDFs)}
	for _, t := range h.ToolCalls {
		r.calls = append(r.calls, ToolCall{ID: t.ID, Function: t.Function})
	}
	return r
}

type HistoryView struct {
	query     HistoryQuery
	end, stop int
	records   []record
}

func SelectHistory(history []ChatMessage, callID string, q HistoryQuery) (HistoryView, error) {
	q, e := normalize(q)
	if e != nil {
		return HistoryView{}, e
	}
	end := len(history)
	for i := end - 1; i >= 0; i-- {
		h := history[i]
		if h.Role != "assistant" {
			continue
		}
		for _, t := range h.ToolCalls {
			if t.ID == callID && t.Function.Name == "read_session_history" {
				end = i
				break
			}
		}
		break
	}
	v := HistoryView{query: q, end: end}
	start := q.Offset - 1
	if q.Index > 0 {
		if q.Index > end {
			return v, errors.New("history index not available")
		}
		start = q.Index - 1
		v.stop = q.Index
	} else {
		if start > end {
			return v, errors.New("offset exceeds history length")
		}
		v.stop = min(end, start+q.Limit)
	}
	for _, h := range history[start:v.stop] {
		v.records = append(v.records, project(h))
	}
	return v, nil
}
func (v HistoryView) Render() (string, error) {
	a := v.query
	if a.Index > 0 {
		h := v.records[0]
		r := []rune(historyRecordText(h))
		if a.CharOffset > len(r) {
			return "", errors.New("char_offset exceeds record length")
		}
		next := min(len(r), a.CharOffset+a.Chars)
		out := map[string]any{"index": a.Index, "role": h.role, "char_offset": a.CharOffset, "total_chars": len(r), "text": string(r[a.CharOffset:next]), "eof": next == len(r)}
		if next < len(r) {
			out["next_char_offset"] = next
		}
		b, e := json.Marshal(out)
		return string(b), e
	}
	list := []map[string]any{}
	for i, h := range v.records {
		preview := historyRecordText(h)
		if utf8.RuneCountInString(preview) > 120 {
			preview = string([]rune(preview)[:120]) + "…"
		}
		list = append(list, map[string]any{"index": a.Offset + i, "role": h.role, "preview": preview})
	}
	out := map[string]any{"total_records": v.end, "records": list, "eof": v.stop == v.end}
	if v.stop < v.end {
		out["next_offset"] = v.stop + 1
	}
	b, e := json.Marshal(out)
	return string(b), e
}
