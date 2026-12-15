package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"opencode-studio/internal/message"
	"os"
	"path/filepath"
	"strings"
)

// OpenCode v2.5.1 passes PDF as media, never as extracted text. No PDF renderer,
// OCR, Word parser, external conversion or remote upload is used here.
const maxPDFBytes = 20 << 20
const maxPDFWireBytes = ((maxPDFBytes + 2) / 3) * 4

type PDFSnapshot = message.PDFSnapshot

func validPDFName(name string) bool {
	return name != "" && len(name) <= 512 && !strings.ContainsAny(name, "/\\\r\n\x00")
}
func pdfFromBytes(name string, raw []byte) (PDFSnapshot, error) {
	if !validPDFName(name) || len(raw) > maxPDFBytes || !bytes.HasPrefix(raw, []byte("%PDF-")) {
		return PDFSnapshot{}, errors.New("无效 PDF：需要 PDF 文件头，单项最多20 MiB；不会尝试解析或转换")
	}
	h := sha256.Sum256(raw)
	return PDFSnapshot{Name: name, Data: base64.StdEncoding.EncodeToString(raw), Hash: hex.EncodeToString(h[:]), Bytes: len(raw)}, nil
}
func validatePDF(name, data string) (PDFSnapshot, error) {
	if len(data) > maxPDFWireBytes {
		return PDFSnapshot{}, errors.New("PDF 超过20 MiB")
	}
	raw, e := base64.StdEncoding.DecodeString(data)
	if e != nil {
		return PDFSnapshot{}, errors.New("PDF 编码无效")
	}
	return pdfFromBytes(name, raw)
}
func projectPDF(root, raw string) (PDFSnapshot, error) {
	p, e := workspacePath(root, raw, false)
	if e != nil {
		return PDFSnapshot{}, e
	}
	f, e := os.Open(p)
	if e != nil {
		return PDFSnapshot{}, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() > maxPDFBytes {
		return PDFSnapshot{}, errors.New("只支持20 MiB以内的普通 PDF 文件")
	}
	b, e := io.ReadAll(io.LimitReader(f, maxPDFBytes+1))
	if e != nil {
		return PDFSnapshot{}, e
	}
	return pdfFromBytes(filepath.Base(p), b)
}
func pdfOmitted(name string) string {
	return "[Attached PDF " + name + " was not sent: selected model does not declare PDF input support. Do not claim to have read its contents.]"
}

// Filter only the transient model view, as OpenCode does when a modality is unsupported.
// Keep snapshots in original history so changing models does not destroy data.
func pdfModelView(h []ChatMessage, m Model) []ChatMessage {
	if m.PDF {
		return h
	}
	out := append([]ChatMessage(nil), h...)
	for i := range out {
		for _, p := range out[i].PDFs {
			out[i].Content += "\n\n" + pdfOmitted(p.Name)
		}
		out[i].PDFs = nil
	}
	return out
}

func pdfMetadata(items []PDFSnapshot) []PDFSnapshot {
	if len(items) == 0 {
		return nil
	}
	out := append([]PDFSnapshot(nil), items...)
	for i := range out {
		out[i].Data = ""
	}
	return out
}
