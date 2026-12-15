package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func readDirectoryPage(p string, offset, limit int) (string, error) {
	if offset == 0 {
		offset = 1
	}
	if limit == 0 {
		limit = 2000
	}
	if offset < 1 || limit < 1 || limit > 2000 {
		return "", errors.New("invalid directory page")
	}
	files, e := os.ReadDir(p)
	if e != nil {
		return "", e
	}
	var b strings.Builder
	n := 0
	shown := 0
	for _, f := range files {
		if strings.EqualFold(f.Name(), ".git") {
			continue
		}
		n++
		if n < offset {
			continue
		}
		v := f.Name()
		if f.IsDir() {
			v += "/"
		}
		if shown >= limit || b.Len()+len(v) > 50<<10 {
			fmt.Fprintf(&b, "[next_offset=%d; more entries remain]", n)
			return b.String(), nil
		}
		fmt.Fprintln(&b, v)
		shown++
	}
	fmt.Fprintf(&b, "[EOF; returned %d entries]", shown)
	return b.String(), nil
}

// Stream through long lines without retaining their full content; reject binary
// bytes and invalid UTF-8, including across bufio chunk boundaries.
func previewLine(ctx context.Context, r *bufio.Reader) (string, bool, error) {
	var preview strings.Builder
	carry := []byte{}
	count := 0
	any := false
	for {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		raw, e := r.ReadSlice('\n')
		if len(raw) > 0 {
			any = true
		}
		if e != nil && e != bufio.ErrBufferFull && e != io.EOF {
			return "", false, e
		}
		b := raw
		if len(carry) > 0 {
			b = append(append([]byte{}, carry...), raw...)
			carry = nil
		}
		for len(b) > 0 {
			if !utf8.FullRune(b) && e == bufio.ErrBufferFull {
				carry = append([]byte{}, b...)
				break
			}
			ch, n := utf8.DecodeRune(b)
			if ch == 0 || ch == utf8.RuneError && n == 1 {
				return "", false, errors.New("非 UTF-8 文本或包含 NUL")
			}
			b = b[n:]
			if count < 2002 {
				preview.WriteRune(ch)
			}
			count++
		}
		if e == bufio.ErrBufferFull {
			continue
		}
		if !any && e == io.EOF {
			return "", true, io.EOF
		}
		text := strings.TrimSuffix(strings.TrimSuffix(preview.String(), "\n"), "\r")
		rr := []rune(text)
		if len(rr) > 2000 || count > 2002 {
			text = string(rr[:min(2000, len(rr))]) + " [line truncated at 2000 characters]"
		}
		return text, e == io.EOF, nil
	}
}

// Resolve a prospective write using the nearest existing ancestor. Every
// component is checked via the same workspace policy; never create until approved.
func plannedWritePath(root, raw string) (string, []string, error) {
	p, e := safeProjectPath(root, raw, true)
	if e == nil {
		return p, nil, nil
	}
	if !os.IsNotExist(e) {
		return "", nil, e
	}
	raw = filepath.Clean(raw)
	var suffix []string
	for current := raw; current != "."; current = filepath.Dir(current) {
		suffix = append([]string{filepath.Base(current)}, suffix...)
		parent := filepath.Dir(current)
		base, err := safeProjectPath(root, parent, false)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", nil, err
		}
		st, err := os.Stat(base)
		if err != nil || !st.IsDir() {
			return "", nil, errors.New("ancestor is not directory")
		}
		var dirs []string
		for i, part := range suffix {
			candidate := filepath.Join(base, part)
			rel, _ := filepath.Rel(root, candidate)
			_, err = safeProjectPath(root, rel, true)
			if err != nil && !os.IsNotExist(err) {
				return "", nil, err
			}
			if _, err = os.Lstat(candidate); !os.IsNotExist(err) {
				return "", nil, errors.New("unexpected existing component")
			}
			base = candidate
			if i < len(suffix)-1 {
				dirs = append(dirs, base)
			}
		}
		return base, dirs, nil
	}
	return "", nil, e
}
func createPlannedDirs(root string, dirs []string) ([]string, error) {
	var made []string
	for _, d := range dirs {
		rel, _ := filepath.Rel(root, d)
		p, e := safeProjectPath(root, rel, true)
		if e != nil || p != d {
			return made, errors.New("directory changed after approval")
		}
		if e = os.Mkdir(d, 0755); e != nil {
			return made, e
		}
		made = append(made, d)
	}
	return made, nil
}
func removeEmptyDirs(dirs []string) {
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i])
	}
}
func replaceWithOptions(original string, before, after *string, all bool) (string, error) {
	if before == nil || after == nil || *before == "" || *before == *after {
		return "", errors.New("invalid old/new text")
	}
	b, a := *before, *after
	if strings.Contains(original, "\r\n") && !strings.Contains(strings.ReplaceAll(original, "\r\n", ""), "\n") {
		normalize := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n") }
		b, a = normalize(b), normalize(a)
	}
	if b == a {
		return "", errors.New("no change")
	}
	if !all {
		return replaceExact(original, &b, &a)
	}
	if !strings.Contains(original, b) {
		return "", errors.New("old text not found")
	}
	n := strings.Count(original, b)
	if len(a) > len(b) && int64(len(original))+int64(n)*int64(len(a)-len(b)) > rangeEditLimit {
		return "", errors.New("output too large")
	}
	return strings.ReplaceAll(original, b, a), nil
}

// Native file tool result, without OCR or parsing. Only the current model's
// declared capabilities are used; original bytes retained in tool history.
func (c *Core) readNativeToolFile(id, root, raw, p string, ev *ToolEvidence) (string, bool, error) {
	ext := strings.ToLower(filepath.Ext(p))
	if ext != ".png" && ext != ".jpg" && ext != ".jpeg" && ext != ".pdf" {
		return "", false, nil
	}
	if ev == nil {
		return "", true, errors.New("native media requires a model tool context")
	}
	c.mu.Lock()
	s := c.sessions[id]
	var m Model
	used := 0
	if s != nil {
		m = c.models[s.Model.ID]
		for j := len(s.History) - 1; j >= 0; j-- {
			h := s.History[j]
			for _, im := range h.Images {
				used += len(im.Data)
			}
			for _, pdf := range h.PDFs {
				used += len(pdf.Data)
			}
			if h.Role == "user" {
				break
			}
		}
	}
	c.mu.Unlock()
	if ext == ".pdf" {
		if !m.PDF {
			return "", true, errors.New("model has no native PDF input")
		}
		pdf, e := projectPDF(root, raw)
		if e != nil {
			return "", true, e
		}
		if used+len(pdf.Data) > maxPDFWireBytes {
			return "", true, errors.New("active turn media budget exceeded")
		}
		ev.pdfs = []PDFSnapshot{pdf}
		return "Native PDF tool attachment: " + raw, true, nil
	}
	if !m.allowsImages() {
		return "", true, errors.New("model has no image input")
	}
	st, e := os.Stat(p)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 2<<20 {
		return "", true, errors.New("image exceeds 2 MiB or is not a regular file")
	}
	f, e := os.Open(p)
	if e != nil {
		return "", true, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, (2<<20)+1))
	if e != nil {
		return "", true, e
	}
	im, _, e := validateImage(filepath.Base(p), base64.StdEncoding.EncodeToString(data))
	if e != nil {
		return "", true, e
	}
	if used+len(im.Data) > 6<<20 {
		return "", true, errors.New("active turn image budget exceeded")
	}
	ev.images = []ImageSnapshot{im}
	return "Native image tool attachment: " + raw, true, nil
}
