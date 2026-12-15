package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteJSONReplacementAndFailure(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "data.json")
	if e := WriteJSON(p, map[string]string{"value": "医院001"}); e != nil {
		t.Fatal(e)
	}
	old, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	if e = WriteJSON(p, make(chan int)); e == nil {
		t.Fatal("invalid value accepted")
	}
	same, e := os.ReadFile(p)
	if e != nil || string(same) != string(old) {
		t.Fatal("failed write corrupted existing data", e)
	}
	if e = WriteJSON(p, map[string]int{"value": 2}); e != nil {
		t.Fatal(e)
	}
	var got map[string]int
	raw, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &got); e != nil || got["value"] != 2 {
		t.Fatal(e, got)
	}
	entries, e := os.ReadDir(dir)
	if e != nil || len(entries) != 1 {
		t.Fatal("temp leak", e, entries)
	}
}
