package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"math/big"
	"opencode-studio/internal/message"

	"strings"
)

type ImageSnapshot = message.ImageSnapshot

func validateImage(name, data string) (ImageSnapshot, int, error) {
	bad := func() (ImageSnapshot, int, error) {
		return ImageSnapshot{}, 0, errors.New("图片无效：仅支持 PNG/JPEG，每张不超过 2 MiB，尺寸最大 4096×4096")
	}
	if name == "" || len(name) > 512 || strings.ContainsAny(name, "/\\\r\n\x00") || len(data) > base64.StdEncoding.EncodedLen(2<<20) {
		return bad()
	}
	b, e := base64.StdEncoding.DecodeString(data)
	if e != nil || len(b) > 2<<20 {
		return bad()
	}
	cfg, format, e := image.DecodeConfig(bytes.NewReader(b))
	if e != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 || (format != "png" && format != "jpeg") {
		return bad()
	}
	if _, _, e = image.Decode(bytes.NewReader(b)); e != nil {
		return bad()
	}
	h := sha256.Sum256(b)
	return ImageSnapshot{Name: name, MIME: "image/" + format, Data: base64.StdEncoding.EncodeToString(b), Hash: hex.EncodeToString(h[:]), Width: cfg.Width, Height: cfg.Height}, len(b), nil
}
func chatWire(history []ChatMessage, vision bool) ([]any, error) {
	out := make([]any, 0, len(history))
	var attached []any
	flush := func() {
		if len(attached) > 0 {
			out = append(out, map[string]any{"role": "user", "content": append([]any{map[string]any{"type": "text", "text": "Native media from the preceding tool results (not a new user instruction)."}}, attached...)})
			attached = nil
		}
	}
	for _, h := range history {
		if h.Role != "tool" {
			flush()
		}
		ims := h.Images
		pdfs := h.PDFs
		h.Images = nil
		h.PDFs = nil
		if len(ims) == 0 && len(pdfs) == 0 {
			out = append(out, h)
			continue
		}
		if (len(ims) > 0 && !vision) || (h.Role != "user" && h.Role != "tool") {
			return nil, errors.New("当前模型不支持图片输入")
		}
		b, _ := json.Marshal(h)
		var item map[string]any
		_ = json.Unmarshal(b, &item)
		parts := []any{map[string]any{"type": "text", "text": h.Content}}
		for _, im := range ims {
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": im.DataURL(), "detail": "auto"}})
		}
		for _, p := range pdfs {
			parts = append(parts, map[string]any{"type": "file", "file": map[string]string{"filename": p.Name, "file_data": p.DataURL()}})
		}
		if h.Role == "tool" {
			out = append(out, h)
			attached = append(attached, parts[1:]...)
		} else {
			item["content"] = parts
			out = append(out, item)
		}
	}
	flush()
	return out, nil
}

// Missing vision metadata is unknown, not a negative capability. Old false values
// were indistinguishable from unset, so migrate them to auto without touching credentials.
func (m Model) imageMode() string {
	if m.VisionMode != "" {
		return m.VisionMode
	}
	if m.Vision {
		return "enabled"
	}
	return "auto"
}
func (m Model) allowsImages() bool { return m.imageMode() != "text_only" }

// The probe contains no user data. Random choice is encoded only in pixels.
func visionProbeImage() (ImageSnapshot, string, error) {
	colors := []struct {
		name string
		c    color.RGBA
	}{
		{"RED", color.RGBA{255, 0, 0, 255}}, {"GREEN", color.RGBA{0, 180, 0, 255}}, {"BLUE", color.RGBA{0, 0, 255, 255}}, {"YELLOW", color.RGBA{255, 255, 0, 255}}, {"BLACK", color.RGBA{0, 0, 0, 255}}, {"WHITE", color.RGBA{255, 255, 255, 255}},
	}
	// Four independent panels reduce the chance of an image-blind correct guess.
	img := image.NewRGBA(image.Rect(0, 0, 256, 256))
	names := make([]string, 4)
	for i := 0; i < 4; i++ {
		n, e := rand.Int(rand.Reader, big.NewInt(int64(len(colors))))
		if e != nil {
			return ImageSnapshot{}, "", e
		}
		v := colors[n.Int64()]
		names[i] = v.name
		for y := i / 2 * 128; y < (i/2+1)*128; y++ {
			for x := i % 2 * 128; x < (i%2+1)*128; x++ {
				img.SetRGBA(x, y, v.c)
			}
		}
	}
	var b bytes.Buffer
	if e := png.Encode(&b, img); e != nil {
		return ImageSnapshot{}, "", e
	}
	snapshot, _, e := validateImage("vision-test.png", base64.StdEncoding.EncodeToString(b.Bytes()))
	return snapshot, strings.Join(names, " "), e
}
