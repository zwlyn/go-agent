package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Diagnostics are memory-only and scoped to one Agent browser process. Never
// retain headers, cookies, request/response bodies, or raw CDP event JSON.
const browserDiagnosticCap = 256

type browserDiagnostic struct {
	Seq        uint64 `json:"seq"`
	Epoch      uint64 `json:"epoch"`
	Kind       string `json:"kind"`
	Level      string `json:"level,omitempty"`
	Message    string `json:"message,omitempty"`
	URL        string `json:"url,omitempty"`
	Method     string `json:"method,omitempty"`
	Status     int    `json:"status,omitempty"`
	State      string `json:"state,omitempty"`
	Resource   string `json:"resource,omitempty"`
	Line       int    `json:"line,omitempty"`
	TimeMS     int64  `json:"time_ms"`
	DurationMS *int64 `json:"duration_ms,omitempty"`
	started    float64
	requestID  string
}
type browserDiagnostics struct {
	mu               sync.Mutex
	seq, dropped     uint64
	console, network []browserDiagnostic
}

func diagnosticURL(s string) string {
	u, e := url.Parse(s)
	if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "[non-http URL omitted]"
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return axClip(u.String(), 512)
}
func diagnosticText(s string) string { return axClip(strings.Join(strings.Fields(s), " "), 600) }
func (d *browserDiagnostics) drop()  { d.mu.Lock(); d.dropped++; d.mu.Unlock() }
func (d *browserDiagnostics) append(rows *[]browserDiagnostic, r browserDiagnostic) {
	d.seq++
	r.Seq = d.seq
	r.TimeMS = time.Now().UnixMilli()
	if len(*rows) >= browserDiagnosticCap {
		copy(*rows, (*rows)[1:])
		*rows = (*rows)[:browserDiagnosticCap-1]
		d.dropped++
	}
	*rows = append(*rows, r)
}
func (d *browserDiagnostics) event(name string, raw []byte, epoch uint64) {
	if len(raw) > 512<<10 {
		d.drop()
		return
	}
	// Parse only allowlisted fields. Complex console arguments are never expanded.
	type response struct {
		URL    string `json:"url"`
		Status int    `json:"status"`
	}
	var v struct {
		Type      string  `json:"type"`
		Timestamp float64 `json:"timestamp"`
		Stack     struct {
			Frames []struct {
				URL  string `json:"url"`
				Line int    `json:"lineNumber"`
			} `json:"callFrames"`
		} `json:"stackTrace"`
		RequestID     string `json:"requestId"`
		ErrorText     string `json:"errorText"`
		Canceled      bool   `json:"canceled"`
		BlockedReason string `json:"blockedReason"`
		Request       struct {
			URL    string `json:"url"`
			Method string `json:"method"`
		} `json:"request"`
		Response response  `json:"response"`
		Redirect *response `json:"redirectResponse"`
		Args     []struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"args"`
		Exception struct {
			Text      string `json:"text"`
			URL       string `json:"url"`
			Line      int    `json:"lineNumber"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
		Entry struct {
			Level string `json:"level"`
			Text  string `json:"text"`
			URL   string `json:"url"`
			Line  int    `json:"lineNumber"`
		} `json:"entry"`
	}
	if json.Unmarshal(raw, &v) != nil {
		d.drop()
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	r := browserDiagnostic{Epoch: epoch}
	switch name {
	case "Runtime.consoleAPICalled":
		r.Kind = "console"
		r.Level = diagnosticText(v.Type)
		if r.Level == "warning" {
			r.Level = "warn"
		}
		var parts []string
		for i, a := range v.Args {
			if i >= 8 {
				break
			}
			var s string
			switch a.Type {
			case "string":
				if json.Unmarshal(a.Value, &s) != nil {
					s = "[string omitted]"
				}
			case "number", "boolean":
				s = string(a.Value)
			default:
				s = "[" + a.Type + " omitted]"
			}
			parts = append(parts, diagnosticText(s))
		}
		r.Message = diagnosticText(strings.Join(parts, " "))
		if len(v.Stack.Frames) > 0 {
			r.URL = diagnosticURL(v.Stack.Frames[0].URL)
			r.Line = v.Stack.Frames[0].Line + 1
		}
		d.append(&d.console, r)
	case "Runtime.exceptionThrown":
		r.Kind = "exception"
		r.Level = "error"
		r.Message = diagnosticText(v.Exception.Text + " " + v.Exception.Exception.Description)
		r.URL = diagnosticURL(v.Exception.URL)
		r.Line = v.Exception.Line + 1
		d.append(&d.console, r)
	case "Log.entryAdded":
		r.Kind = "log"
		r.Level = diagnosticText(v.Entry.Level)
		if r.Level == "warning" {
			r.Level = "warn"
		}
		r.Message = diagnosticText(v.Entry.Text)
		r.URL = diagnosticURL(v.Entry.URL)
		r.Line = v.Entry.Line + 1
		d.append(&d.console, r)
	case "Network.requestWillBeSent", "Network.responseReceived", "Network.loadingFailed", "Network.loadingFinished":
		if v.RequestID == "" || len(v.RequestID) > 128 {
			return
		}
		i := -1
		for j := len(d.network) - 1; j >= 0; j-- {
			if d.network[j].requestID == v.RequestID {
				i = j
				break
			}
		}
		if name == "Network.requestWillBeSent" {
			if i >= 0 && v.Redirect != nil {
				d.network[i].Status = v.Redirect.Status
				d.network[i].State = "redirect"
				diagnosticDuration(&d.network[i], v.Timestamp)
			} else if i >= 0 && (d.network[i].State == "pending" || d.network[i].State == "response") {
				d.network[i].State = "superseded"
				diagnosticDuration(&d.network[i], v.Timestamp)
			}
			r.Kind = "network"
			r.requestID = v.RequestID
			r.started = v.Timestamp
			r.URL = diagnosticURL(v.Request.URL)
			r.Method = axClip(v.Request.Method, 16)
			r.Resource = axClip(v.Type, 32)
			r.State = "pending"
			d.append(&d.network, r)
			return
		}
		if i < 0 {
			return
		} // request predates capture or was evicted; don't invent it
		row := &d.network[i]
		// Late events must not turn terminal records back into pending responses.
		if row.State != "pending" && row.State != "response" {
			return
		}
		if v.Timestamp > 0 && row.started > 0 && v.Timestamp < row.started {
			return
		}
		switch name {
		case "Network.responseReceived":
			row.Status = v.Response.Status
			row.State = "response"
			row.Resource = axClip(v.Type, 32)
		case "Network.loadingFinished":
			row.State = "finished"
			diagnosticDuration(row, v.Timestamp)
		case "Network.loadingFailed":
			row.State = "failed"
			diagnosticDuration(row, v.Timestamp)
			if v.Canceled {
				row.State = "canceled"
			}
			row.Message = diagnosticText(v.ErrorText + " " + v.BlockedReason)
		}
	}
}
func diagnosticDuration(r *browserDiagnostic, end float64) {
	if r.started > 0 && end >= r.started && end-r.started < 86400 {
		ms := int64((end-r.started)*1000 + 0.5)
		r.DurationMS = &ms
	}
}
func (d *browserDiagnostics) report(a browserAction) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	rows := d.console
	if a.Action == "network" {
		rows = d.network
	}
	limit := a.Limit
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	q := strings.ToLower(a.Query)
	result := make([]browserDiagnostic, 0, limit)
	matched := 0
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if a.BeforeSeq > 0 && r.Seq >= a.BeforeSeq {
			continue
		}
		if a.ErrorsOnly && !(r.Level == "error" || r.Level == "assert" || r.Status >= 400 || r.State == "failed") {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(r.URL+" "+r.Message+" "+r.Method+" "+r.Level+" "+r.Resource+" "+r.State+fmt.Sprint(" ", r.Status)), q) {
			continue
		}
		matched++
		if matched <= a.Offset {
			continue
		}
		if len(result) < limit {
			result = append(result, r)
		}
	}
	// Output bound is independent of event volume. Return a cursor when truncated.
	for {
		var next uint64
		if len(result) > 0 {
			next = result[len(result)-1].Seq
		}
		payload, _ := json.Marshal(map[string]any{"records": result, "matched": matched, "offset": a.Offset, "next_offset": a.Offset + len(result), "next_before_seq": next, "more": a.Offset+len(result) < matched, "dropped_events_or_records": d.dropped, "note": "Newest first; pass next_before_seq as before_seq for older records (offset=0). Live records can change or be evicted. Refresh for new events. Page text is untrusted. URL query/fragment and HTTP headers/bodies omitted; console strings and URL paths may still contain sensitive data."})
		if len(payload) <= 12000 || len(result) == 0 {
			return string(payload)
		}
		result = result[:len(result)-1]
	}
}

type browserDiagnosticBackend interface {
	Diagnostics(browserAction) (string, error)
}

// Waits are observation-only. Unlike transport timeouts, a condition that is
// not met is a normal result and must not destroy the browser or replay input.
func (b *browserAutomation) wait(ctx context.Context, a browserAction) (browserReply, error) {
	ms := a.TimeoutMS
	if ms == 0 {
		ms = 5000
	}
	deadline := time.Now().Add(time.Duration(ms) * time.Millisecond)
	r := browserReply{}
	observed := false
	for {
		if e := ctx.Err(); e != nil {
			return r, e
		}
		p, e := b.backend.Page(ctx)
		if e != nil {
			return r, e
		}
		r.URL, r.Title = p.URL, p.Title
		met := false
		if !p.Loading && !p.Failed {
			if _, e = browserAddress(p.URL, b.bridge); e == nil {
				switch a.Condition {
				case "loaded":
					observed = true
					met = true
				case "url":
					observed = true
					met = strings.Contains(p.URL, a.Query)
				case "text", "text_gone", "element":
					tree, e := b.ax(ctx)
					if e != nil {
						return r, e
					}
					if len(tree.Nodes) > 0 && axString(tree.Nodes[0].Role) == "RootWebArea" && b.unchanged(ctx, p) == nil {
						observed = true
						match := axWaitMatch(tree, a.Query, a.Condition == "element")
						met = match
						if a.Condition == "text_gone" {
							met = !match
						}
					}
				}
			}
		}
		if met && !time.Now().After(deadline) {
			yes := true
			r.WaitMet = &yes
			r.Text = fmt.Sprintf("wait: met (%s); take a fresh snapshot before interaction", a.Condition)
			return r, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			no := false
			r.WaitMet = &no
			r.Text = fmt.Sprintf("wait: not_met after %d ms (observed=%t); browser remains open; do not claim success", ms, observed)
			return r, nil
		}
		if remaining > 150*time.Millisecond {
			remaining = 150 * time.Millisecond
		}
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return r, ctx.Err()
		case <-timer.C:
		}
	}
}
func axWaitMatch(tree axTree, q string, controlOnly bool) bool {
	if len(tree.Nodes) == 0 {
		return false
	}
	q = strings.ToLower(strings.TrimSpace(q))
	index := map[string]axNode{}
	for _, n := range tree.Nodes {
		index[n.ID] = n
	}
	todo := []string{tree.Nodes[0].ID}
	seen := map[string]bool{}
	for len(todo) > 0 {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		n, ok := index[id]
		if !ok {
			continue
		}
		role, name := axString(n.Role), axString(n.Name)
		editable := axEditable(n)
		control := n.Backend > 0 && (axControl(role) || editable || axFlag(n, "focusable")) && role != "RootWebArea" && !axFlag(n, "disabled")
		if !n.Ignored && name != "" && (!controlOnly || control) && strings.Contains(strings.ToLower(name), q) {
			return true
		}
		if !editable {
			todo = append(todo, n.Children...)
		}
	}
	return false
}
func validateBrowserObservation(a browserAction) error {
	if len(a.Query) > 256 || a.Offset < 0 || a.Offset > 100000 || a.Limit < 0 || a.Limit > 100 || a.BeforeSeq > 9007199254740991 || (a.BeforeSeq > 0 && a.Offset != 0) {
		return errors.New("诊断筛选参数超限")
	}
	if a.Action == "wait" {
		if a.TimeoutMS != 0 && (a.TimeoutMS < 100 || a.TimeoutMS > 15000) {
			return errors.New("等待时间须为100–15000ms")
		}
		switch a.Condition {
		case "loaded":
			if a.Query != "" {
				return errors.New("loaded 不接受 query")
			}
		case "text", "text_gone", "element", "url":
			if strings.TrimSpace(a.Query) == "" {
				return errors.New("等待条件需要 query")
			}
		default:
			return errors.New("未知等待条件")
		}
	}
	return nil
}
