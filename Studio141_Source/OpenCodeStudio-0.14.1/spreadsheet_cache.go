package main

import (
	"os"
	"path/filepath"
	"strings"
)

type tableLink struct {
	ID   string `json:"table_id"`
	Name string `json:"filename"`
}

func sessionTableRefs(s *Session, queued bool) []tableLink {
	out := []tableLink{}
	seen := map[string]bool{}
	if s == nil {
		return out
	}
	add := func(fs []FileSnapshot) {
		for _, f := range fs {
			p := strings.SplitN(f.Path, "/", 3)
			if len(p) == 3 && p[0] == "表格" && validTableID(p[1]) && !seen[p[1]] {
				seen[p[1]] = true
				out = append(out, tableLink{p[1], p[2]})
			}
		}
	}
	for _, m := range s.Messages {
		add(m.Attachments)
	}
	if queued {
		for _, q := range s.Queue {
			if q.Content != nil {
				add(q.Content.Attachments)
			}
		}
	}
	return out
}

// Draft attachments are not persisted by the UI. Remove unreachable table blobs on startup,
// keeping those referenced by any saved chat, archive, branch or queued message.
func (c *Core) cleanupTableCache() {
	dir := filepath.Join(c.root, "tables")
	files, e := os.ReadDir(dir)
	if e != nil {
		return
	}
	keep := map[string]bool{}
	for _, s := range c.sessions {
		for _, r := range sessionTableRefs(s, true) {
			keep[r.ID] = true
		}
	}
	for _, f := range files {
		id := strings.TrimSuffix(f.Name(), ".json")
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") || !validTableID(id) || keep[id] {
			continue
		}
		if e = os.Remove(filepath.Join(dir, f.Name())); e != nil {
			studioLog("table cache cleanup: %v", e)
		}
	}
}
