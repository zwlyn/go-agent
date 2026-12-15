package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativePDFBothProtocols(t *testing.T) {
	raw := []byte("%PDF-1.4\n% test payload\n%%EOF\n")
	p, err := pdfFromBytes("报告.pdf", raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, protocol := range []string{protocolChat, protocolResponses} {
		for _, enabled := range []bool{true, false} {
			t.Run(protocol+map[bool]string{true: "/enabled", false: "/disabled"}[enabled], func(t *testing.T) {
				called := false
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					called = true
					var b map[string]any
					if e := json.NewDecoder(r.Body).Decode(&b); e != nil {
						t.Error(e)
						w.WriteHeader(400)
						return
					}
					key, kind := "messages", "file"
					if protocol == protocolResponses {
						key, kind = "input", "input_file"
					}
					payload, _ := json.Marshal(b[key])
					text := string(payload)
					if enabled {
						if !strings.Contains(text, `"type":"`+kind+`"`) || !strings.Contains(text, p.DataURL()) || !strings.Contains(text, p.Name) {
							t.Error("wrong native file format", text)
						}
						if strings.Contains(text, `"pdfs":`) {
							t.Error("internal fields escaped")
						}
					} else if strings.Contains(text, p.DataURL()) || !strings.Contains(text, "was not sent") {
						t.Error("unsupported document must not be sent", text)
					}
					w.Header().Set("Content-Type", "application/json")
					if protocol == protocolResponses {
						_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`))
					} else {
						_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
					}
				}))
				defer srv.Close()
				m := Model{BaseURL: srv.URL + "/v1", Model: "test", Protocol: protocol, PDF: enabled}
				h := []ChatMessage{{Role: "user", Content: "inspect", PDFs: []PDFSnapshot{p}}}
				_, _, e := completeWithTools(context.Background(), m, "", h, nil, func(string) {})
				if e != nil || !called {
					t.Fatal(e)
				}
				if h[0].PDFs[0].Data != p.Data || h[0].Content != "inspect" {
					t.Fatal("history mutated")
				}
			})
		}
	}
}
func TestNativePDFValidationAndProjectHash(t *testing.T) {
	root := t.TempDir()
	raw := []byte("%PDF-1.4\n%%EOF\n")
	p, e := pdfFromBytes("a.pdf", raw)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, "a.pdf"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	req := PromptRequest{Attachments: []AttachmentRequest{{PDFPath: "a.pdf", Hash: p.Hash}}}
	v, e := preparePromptContent(root, req)
	if e != nil || len(v.PDFs) != 1 || v.PDFs[0].Data != p.Data {
		t.Fatal("project file lost", e)
	}
	if e = os.WriteFile(filepath.Join(root, "a.pdf"), append(raw, 'x'), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = preparePromptContent(root, req); e == nil {
		t.Fatal("changed project PDF accepted")
	}
	for _, a := range []AttachmentRequest{{Name: "fake.pdf", PDF: base64.StdEncoding.EncodeToString([]byte("fake"))}, {Name: "report.docx", Text: "text"}, {PDFPath: "../a.pdf", Hash: p.Hash}, {Name: "../a.pdf", PDF: p.Data}} {
		if _, e = preparePromptContent(root, PromptRequest{Attachments: []AttachmentRequest{a}}); e == nil {
			t.Fatalf("invalid attachment accepted: %s %s", a.Name, a.PDFPath)
		}
	}
}
func TestNativePDFHistoryPersistenceAndRetry(t *testing.T) {
	p, e := pdfFromBytes("a.pdf", []byte("%PDF-1.4\n%%EOF\n"))
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	s := workflowSession(t, c)
	c.mu.Lock()
	v := c.sessions[s.ID]
	v.Messages = []DisplayMessage{{ID: "u", Type: "user", Text: "inspect", PDFs: pdfMetadata([]PDFSnapshot{p})}, {ID: "a", Type: "assistant"}}
	v.History = []ChatMessage{{Role: "user", Content: "inspect", PDFs: []PDFSnapshot{p}}, {Role: "assistant", Content: "ok"}}
	v.Queue = []QueuedPrompt{{ID: "q", Content: &PromptContent{Text: "queued", ModelText: "queued", PDFs: []PDFSnapshot{p}}}}
	e = c.save(v)
	c.mu.Unlock()
	c.Close()
	if e != nil {
		t.Fatal(e)
	}
	c, e = NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	v = c.sessions[s.ID]
	_, _, prompt, e := retryContent(v, "a")
	if e != nil || len(prompt.PDFs) != 1 || prompt.PDFs[0].Data != p.Data || v.Messages[0].PDFs[0].Data != "" || v.Queue[0].Content.PDFs[0].Data != p.Data {
		t.Fatal("PDF snapshot not retained", e)
	}
	if estimateMessage(v.History[0]) > 2000 {
		t.Fatal("base64 was counted as text")
	}
}
