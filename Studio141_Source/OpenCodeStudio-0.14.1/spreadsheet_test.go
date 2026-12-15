package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func uploadTable(t *testing.T, c *Core, sid, name string, raw []byte) FileSnapshot {
	t.Helper()
	w := httptest.NewRecorder()
	c.route(w, httptest.NewRequest("POST", "/api/session/"+sid+"/table/upload?name="+name, bytes.NewReader(raw)))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var v struct{ Data FileSnapshot }
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
		t.Fatal(e)
	}
	return v.Data
}
func TestTableToolScopePersistenceAndDecimal(t *testing.T) {
	dir := t.TempDir()
	c, e := NewCore(dir)
	if e != nil {
		t.Fatal(e)
	}
	s := workflowSession(t, c)
	other := workflowSession(t, c)
	a := uploadTable(t, c, s.ID, "book.csv", []byte("name,amount\nA,0.1\nA,0.2\nB,10\n"))
	q := fmt.Sprintf(`{"table_id":%q,"sheet":"Sheet1","operation":"sum","column":2,"start_row":2,"filter_column":1,"filter_value":"A"}`, a.Hash)
	if _, e = c.querySpreadsheet(context.Background(), s.ID, q); e == nil {
		t.Fatal("unsent draft accessible to agent")
	}
	c.mu.Lock()
	_, e = c.prepareWithTables(c.sessions[other.ID], PromptRequest{Text: "sum", Attachments: []AttachmentRequest{{Table: a.Hash}}})
	if e == nil {
		t.Fatal("other session attached draft")
	}
	content, e := c.prepareWithTables(c.sessions[s.ID], PromptRequest{Text: "sum", Attachments: []AttachmentRequest{{Table: a.Hash}}})
	if e != nil {
		t.Fatal(e)
	}
	c.sessions[s.ID].Messages = append(c.sessions[s.ID].Messages, DisplayMessage{ID: uid(), Type: "user", Attachments: content.Attachments})
	e = c.save(c.sessions[s.ID])
	c.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	c.Close()
	c, e = NewCore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	v, e := c.querySpreadsheet(context.Background(), s.ID, q)
	if e != nil || !strings.Contains(v, `"result":"0.3"`) {
		t.Fatal(v, e)
	}
	if _, e = c.querySpreadsheet(context.Background(), other.ID, q); e == nil {
		t.Fatal("cross chat leak")
	}
	v, e = c.readSpreadsheet(context.Background(), s.ID, fmt.Sprintf(`{"table_id":%q,"sheet":"Sheet1","start_row":4,"end_row":4,"start_col":2,"end_col":2}`, a.Hash))
	if e != nil || !strings.Contains(v, `"value":"10"`) {
		t.Fatal(v, e)
	}
}
func TestTableAgentActualRequests(t *testing.T) {
	for _, protocol := range []string{protocolChat, protocolResponses} {
		t.Run(protocol, func(t *testing.T) {
			var count atomic.Int32
			var tableID string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&body)
				text := string(body)
				w.Header().Set("Content-Type", "application/json")
				if count.Add(1) == 1 {
					if !strings.Contains(text, "table_id") || strings.Contains(text, "tail-value") {
						t.Errorf("bad initial manifest")
					}
					args := fmt.Sprintf(`{"table_id":%q,"sheet":"销售","start_row":50,"end_row":50,"start_col":1,"end_col":1}`, tableID)
					if protocol == protocolResponses {
						json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "function_call", "id": "fc1", "call_id": "call1", "name": "read_spreadsheet", "arguments": args}}})
					} else {
						json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": ChatMessage{Role: "assistant", ToolCalls: []ToolCall{{ID: "call1", Type: "function", Function: FunctionCall{Name: "read_spreadsheet", Arguments: args}}}}}}})
					}
					return
				}
				if !strings.Contains(text, "tail-value") {
					t.Error("actual table tool result missing")
				}
				if protocol == protocolResponses {
					fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}]}`)
				} else {
					fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"}}]}`)
				}
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := workflowSession(t, c)
			a := uploadTable(t, c, s.ID, "book.xlsx", makeXLSX(t))
			tableID = a.Hash
			base := "/api/session/" + s.ID
			var m Model
			json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"baseURL": srv.URL, "model": "test", "protocol": protocol, "context": 32768}, 200), &m)
			request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeRead}, 200)
			request(t, c, "POST", base+"/prompt", PromptRequest{Text: "read row 50", Attachments: []AttachmentRequest{{Table: tableID}}}, 200)
			waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
			if count.Load() != 2 || c.sessions[s.ID].LastState != "succeeded" {
				t.Fatal(count.Load(), c.sessions[s.ID].LastState)
			}
		})
	}
}
func TestNoAttachmentConfirmAndTableBindings(t *testing.T) {
	js, _ := assets.ReadFile("web/app.js")
	if bytes.Contains(js, []byte("attachments.length&&!confirm")) {
		t.Fatal("attachment confirmation remains")
	}
	w, _ := assets.ReadFile("web/workspace.js")
	for _, v := range []string{"/table/upload?name=", "/table/preview", "/table/project?path=", "tableAdd"} {
		if !bytes.Contains(w, []byte(v)) {
			t.Fatal("missing table binding", v)
		}
	}
}
func TestProjectSpreadsheetAndDraftCleanup(t *testing.T) {
	dir := t.TempDir()
	c, e := NewCore(dir)
	if e != nil {
		t.Fatal(e)
	}
	s := workflowSession(t, c)
	p := filepath.Join(s.Location.Directory, "data.csv")
	if e = os.WriteFile(p, []byte("id,v\n001,2\n"), 0600); e != nil {
		t.Fatal(e)
	}
	var a FileSnapshot
	json.Unmarshal(request(t, c, "POST", "/api/session/"+s.ID+"/table/project?path=data.csv", map[string]any{}, 200), &a)
	var text string
	json.Unmarshal(request(t, c, "POST", "/api/session/"+s.ID+"/table/preview", map[string]any{"table_id": a.Hash, "sheet": "Sheet1"}, 200), &text)
	if !strings.Contains(text, `"value":"001"`) {
		t.Fatal(text)
	}
	request(t, c, "POST", "/api/session/"+s.ID+"/table/project?path=../data.csv", map[string]any{}, 400)
	c.Close()
	c, e = NewCore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, e = os.Stat(c.tablePath(a.Hash)); !os.IsNotExist(e) {
		t.Fatal("unsent snapshot not cleaned", e)
	}
}
func makeXLSX(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for n, v := range map[string]string{"xl/workbook.xml": `<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><workbookPr date1904="0"/><sheets><sheet name="销售" r:id="rId1"/><sheet name="隐藏" state="hidden" r:id="rId2"/></sheets></workbook>`, "xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml" Type="x/worksheet"/><Relationship Id="rId2" Target="worksheets/sheet2.xml" Type="x/worksheet"/></Relationships>`, "xl/sharedStrings.xml": `<sst><si><t>001</t></si><si><r><t>甲</t></r><r><t>乙</t></r></si></sst>`, "xl/styles.xml": `<styleSheet><cellXfs><xf numFmtId="0"/><xf numFmtId="14"/></cellXfs></styleSheet>`, "xl/worksheets/sheet1.xml": `<worksheet><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c></row><row r="3"><c r="A3"><v>0.1</v></c><c r="B3"><f>A3*2</f><v>0.2</v></c><c r="C3" s="1"><v>45000</v></c><c r="D3"><f>A3+B3</f></c></row><row r="50"><c r="A50" t="inlineStr"><is><t>tail-value</t></is></c></row></sheetData><mergeCells><mergeCell ref="A1:B1"/></mergeCells></worksheet>`, "xl/worksheets/sheet2.xml": `<worksheet><sheetData><row><c t="inlineStr"><is><t>private-sheet</t></is></c></row></sheetData></worksheet>`} {
		f, e := z.Create(n)
		if e != nil {
			t.Fatal(e)
		}
		fmt.Fprint(f, v)
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}
