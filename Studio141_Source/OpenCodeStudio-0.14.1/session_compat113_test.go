package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestActual0112SessionAndJobFixture(t *testing.T) {
	sraw, e := os.ReadFile("tests/fixtures/session-0.11.2.json")
	if e != nil {
		t.Fatal(e)
	}
	jraw, e := os.ReadFile("tests/fixtures/job-0.11.2.json")
	if e != nil {
		t.Fatal(e)
	}
	var s Session
	var j BackgroundJob
	if e = json.Unmarshal(sraw, &s); e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(jraw, &j); e != nil {
		t.Fatal(e)
	}
	for _, x := range []struct {
		raw []byte
		v   any
	}{{sraw, s}, {jraw, j}} {
		b, e := json.MarshalIndent(x.v, "", "  ")
		if e != nil || !bytes.Equal(b, x.raw) {
			t.Fatal("old version serialization differs", e)
		}
	}
	dir := t.TempDir()
	for _, x := range []string{"sessions", "jobs"} {
		if e = os.MkdirAll(filepath.Join(dir, x), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e = os.WriteFile(filepath.Join(dir, "sessions", s.ID+".json"), sraw, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "jobs", j.ID+".json"), jraw, 0600); e != nil {
		t.Fatal(e)
	}
	c, e := NewCore(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	r := c.sessions[s.ID]
	if r == nil || r.PermissionMode != modeAsk || r.LastState != "interrupted" || r.PendingDirectory != "" || r.Checkpoint == nil || len(r.Queue) != 1 || len(r.History) != 3 || r.History[1].ToolCalls[0].ExtraContent.Google.ThoughtSignature != "synthetic-signature" || r.History[0].Images[0].Data != "AA==" || r.Messages[1].Content[0].State.(map[string]any)["status"] != "interrupted" {
		t.Fatal("recovery lost data or privileges", r)
	}
	job, _, ok := c.jobs.Get(s.ID, j.ID)
	if !ok || job.Status != "interrupted" {
		t.Fatal(job)
	}
}
