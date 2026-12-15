package main

import (
	"bytes"
	"os"
	"testing"
)

func TestSingleFileDistributionNotices(t *testing.T) {
	doc, err := assets.ReadFile("web/notices.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"README.md", "third_party/webview2/LICENSE.txt", "third_party/webview2/NOTICE.txt", "docs/OpenCode-MIT-LICENSE.txt", "third_party/pi/LICENSE.txt", "third_party/codex/LICENSE.txt", "third_party/codex/NOTICE.txt", "third_party/eino/LICENSE.txt", "third_party/aider/LICENSE.txt", "third_party/adk-go/LICENSE.txt"} {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(doc, bytes.TrimSpace(content)) {
			t.Fatalf("missing embedded document: %s", path)
		}
	}
	page, err := assets.ReadFile("web/index.html")
	if err != nil || !bytes.Contains(page, []byte(`id="aboutDialog"`)) {
		t.Fatal("missing about dialog")
	}
}
