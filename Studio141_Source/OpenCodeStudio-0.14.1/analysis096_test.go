package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"opencode-studio/internal/spreadsheet"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func analyticsAttach(t *testing.T, c *Core, s *Session, name, data string) FileSnapshot {
	a := uploadTable(t, c, s.ID, name, []byte(data))
	c.mu.Lock()
	s.Messages = append(s.Messages, DisplayMessage{ID: uid(), Type: "user", Attachments: []FileSnapshot{a}})
	c.mu.Unlock()
	return a
}
func TestAnalyticsGroupJoinReconcileExport(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	session := workflowSession(t, c)
	s := c.sessions[session.ID]
	a := analyticsAttach(t, c, s, "a.csv", "编码,产品,金额\n001,甲,0.1\n001,甲,0.2\n002,乙,10\n004,丁,invalid\n,甲,7\n")
	b := analyticsAttach(t, c, s, "b.csv", "编码,产品,金额\n001,甲,0.3\n002,乙,9.5\n003,丙,5\n004,丁,1\n")
	q := spreadsheet.AnalysisRequest{Operation: "reconcile", Left: spreadsheet.AnalysisSource{ID: a.Hash, Sheet: "Sheet1", Start: 2, Keys: []int{1, 2}, Values: []int{3}}, Right: spreadsheet.AnalysisSource{ID: b.Hash, Sheet: "Sheet1", Start: 2, Keys: []int{1, 2}, Values: []int{3}}, Tolerance: "0.5"}
	r, e := c.calculateAnalysis(context.Background(), s.ID, q)
	if e != nil || len(r.Rows) != 4 || r.Stats["equal"] != 1 || r.Stats["within_tolerance"] != 1 || r.Stats["right_only"] != 1 || r.Stats["invalid_values"] != 1 || r.Stats["left_blank_keys"] != 1 {
		t.Fatalf("%+v %v", r, e)
	}
	if r.Rows[0][0] != "001" || r.Rows[0][4] != "0.3" || r.Rows[0][6] != "0" {
		t.Fatal(r.Rows)
	}
	q.Operation = "group"
	g, e := c.calculateAnalysis(context.Background(), s.ID, q)
	if e != nil || len(g.Rows) != 3 || g.Rows[0][4] != "0.3" {
		t.Fatal(g, e)
	}
	q.Operation = "join"
	q.Join = "full"
	j, e := c.calculateAnalysis(context.Background(), s.ID, q)
	if e != nil || len(j.Rows) != 5 || j.Stats["right_unmatched"] != 1 {
		t.Fatal(j, e)
	}
	q.Operation = "reconcile"
	q.Output = "reconcile.xlsx"
	s.PermissionMode = modeEdit
	raw, _ := json.Marshal(q)
	out, e := c.exportSpreadsheet(context.Background(), s.ID, s.Location.Directory, string(raw))
	if e != nil || !strings.Contains(out, "export_path") {
		t.Fatal(out, e)
	}
	data, e := os.ReadFile(filepath.Join(s.Location.Directory, q.Output))
	if e != nil {
		t.Fatal(e)
	}
	book, e := spreadsheet.Parse("result.xlsx", data)
	if e != nil || book.Sheets[0].Cells[9].Value != "001" {
		t.Fatalf("%+v %v", book, e)
	}
	if _, e = c.exportSpreadsheet(context.Background(), s.ID, s.Location.Directory, string(raw)); e == nil {
		t.Fatal("overwrite")
	}
	w := httptest.NewRecorder()
	c.route(w, httptest.NewRequest("POST", "/api/session/"+s.ID+"/files/download", strings.NewReader(`{"path":"reconcile.xlsx"}`)))
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatal(w.Code)
	}
	other := workflowSession(t, c)
	if _, e = c.calculateAnalysis(context.Background(), other.ID, q); e == nil {
		t.Fatal("cross chat")
	}
	s.PermissionMode = modeRead
	res, _ := c.execute(context.Background(), s.ID, s.Location.Directory, ToolCall{Function: FunctionCall{Name: "export_spreadsheet_analysis", Arguments: string(raw)}})
	if !strings.HasPrefix(res, "ERROR:") {
		t.Fatal(res)
	}
}
func TestLosslessTableCompression(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	session := workflowSession(t, c)
	s := c.sessions[session.ID]
	a := analyticsAttach(t, c, s, "test.csv", "ID,值\n0001,0.000000000000001\n0002,原始文字\n")
	raw, e := os.ReadFile(c.tablePath(a.Hash))
	if e != nil || !bytes.HasPrefix(raw, []byte{0x1f, 0x8b}) {
		t.Fatal("not gzip", e)
	}
	b, e := c.loadTable(a.Hash)
	if e != nil || b.Sheets[0].Cells[2].Value != "0001" || b.Sheets[0].Cells[3].Value != "0.000000000000001" {
		t.Fatal(b, e)
	}
	plain, _ := json.Marshal(b)
	if e = os.WriteFile(c.tablePath(a.Hash), plain, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = c.loadTable(a.Hash); e != nil {
		t.Fatal("old json", e)
	}
}
func TestCompactionCheckpointPreservesOriginal(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var v map[string]any
		json.NewDecoder(r.Body).Decode(&v)
		if v["tools"] != nil || v["stream"] != false {
			t.Error("summary request must not have tools or stream")
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"目标：保持医院编码 001，容差 0.5；继续核对。"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	session := workflowSession(t, c)
	s := c.sessions[session.ID]
	m := Model{ID: "model", BaseURL: srv.URL + "/v1", Model: "test", Context: 8192}
	raw := []ChatMessage{{Role: "user", Content: "医院编码001，容差0.5。" + strings.Repeat("历史说明", 1800)}, {Role: "assistant", Content: "旧答"}, {Role: "user", Content: "继续核对"}}
	s.History = raw
	view, b, e := c.compactHistory(context.Background(), s.ID, m, "", "system", raw, nil, toolsForSession(modeAsk, false))
	if e != nil || b.Compacted != 2 || len(view) != 2 || !strings.Contains(view[0].Content, "容差 0.5") || len(s.History) != 3 || s.Checkpoint == nil || calls < 1 {
		t.Fatalf("%+v %v calls=%d", b, e, calls)
	}
	n := calls
	_, b, e = c.compactHistory(context.Background(), s.ID, m, "", "system", raw, s.Checkpoint, toolsForSession(modeAsk, false))
	if e != nil || calls != n || b.Compacted != 2 {
		t.Fatal("checkpoint not reused", b, e, calls)
	}
	m.Model = "changed"
	if validCheckpoint(s.Checkpoint, raw, m) {
		t.Fatal("wrong model accepted")
	}
}
func TestSpreadsheetCSVFormulaProtection(t *testing.T) {
	var b bytes.Buffer
	r := spreadsheet.AnalysisResult{Columns: []string{"code", "data"}, Rows: [][]string{{"001", "=1+1"}, {"002", "-0.5"}}}
	n, e := spreadsheet.WriteCSV(context.Background(), &b, r)
	if e != nil || n != 1 || !strings.Contains(b.String(), "001,'=1+1") || !strings.Contains(b.String(), "002,-0.5") {
		t.Fatal(n, e, b.String())
	}
}

func TestMultiRowHeaderAndDisplay(t *testing.T) {
	s := spreadsheet.Sheet{Rows: 4, Cols: 3, Merges: []string{"A1:B1"}, Cells: []spreadsheet.Cell{{Row: 1, Col: 1, Value: "销售"}, {Row: 1, Col: 3, Value: "核算"}, {Row: 2, Col: 1, Value: "医院"}, {Row: 2, Col: 2, Value: "销量"}, {Row: 2, Col: 3, Value: "金额"}, {Row: 3, Col: 1, Value: "甲"}, {Row: 3, Col: 2, Value: "5"}, {Row: 3, Col: 3, Value: "10"}}}
	r, e := spreadsheet.InferHeaders(context.Background(), &s, spreadsheet.AnalysisSource{Start: 1, End: 2})
	if e != nil || r.Rows[1][1] != "销售 / 销量" || r.Stats["suggested_data_start_row"] != 3 {
		t.Fatal(r, e)
	}
	r, e = spreadsheet.InferHeaders(context.Background(), &s, spreadsheet.AnalysisSource{})
	if e != nil || r.Stats["header_end_row"] != 2 || r.Rows[1][1] != "销售 / 销量" {
		t.Fatal(r, e)
	}
	if got := spreadsheet.Display(spreadsheet.Cell{Value: "45000", Kind: "number", Style: "m/d/yy"}, false); got != "2023-03-15" {
		t.Fatal(got)
	}
	if got := spreadsheet.Display(spreadsheet.Cell{Value: "0.125", Kind: "number", Style: "0.00%"}, false); got != "12.50%" {
		t.Fatal(got)
	}
}
