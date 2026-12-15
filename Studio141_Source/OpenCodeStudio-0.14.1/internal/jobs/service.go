// Package jobs owns the background task lifecycle and its durable records.
// Callbacks execute without the manager's lock and must not mutate records.
package jobs

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"opencode-studio/internal/storage"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Record struct {
	ID          string `json:"id"`
	Owner       string `json:"owner"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Status      string `json:"status"`
	Started     int64  `json:"started"`
	Ended       int64  `json:"ended,omitempty"`
	LogID       string `json:"logID,omitempty"`
	Output      string `json:"output,omitempty"`
	ExitCode    *int   `json:"exitCode,omitempty"`
}
type entry struct {
	record Record
	cancel context.CancelFunc
	done   chan struct{}
}
type Manager struct {
	mu      sync.Mutex
	wg      sync.WaitGroup
	dir     string
	entries map[string]*entry
	closed  bool
	notify  func(Record)
}
type Handle struct {
	m         *Manager
	id, owner string
}
type Work func(context.Context, Handle) (string, *int, string)

var ErrNotFound = errors.New("job not found")

func validID(id string) bool {
	b, e := hex.DecodeString(id)
	return e == nil && len(b) == 16 && len(id) == 32 && strings.ToLower(id) == id
}
func clone(r Record) Record {
	if r.ExitCode != nil {
		v := *r.ExitCode
		r.ExitCode = &v
	}
	return r
}
func active(r Record) bool               { return r.Status == "running" || r.Status == "cancelling" }
func (m *Manager) path(id string) string { return filepath.Join(m.dir, id+".json") }
func Open(dir string, ownerExists func(string) bool, notify func(Record)) (*Manager, error) {
	m := &Manager{dir: dir, entries: map[string]*entry{}, notify: notify}
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	files, e := os.ReadDir(dir)
	if e != nil {
		return nil, e
	}
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		raw, e := os.ReadFile(filepath.Join(dir, f.Name()))
		if e != nil {
			return nil, e
		}
		var r Record
		if e = json.Unmarshal(raw, &r); e != nil {
			return nil, e
		}
		if !validID(r.ID) || r.ID+".json" != f.Name() || !ownerExists(r.Owner) {
			continue
		}
		if active(r) {
			r.Status = "interrupted"
			r.Ended = time.Now().UnixMilli()
			r.Output = "Process state unknown after restart; not replayed."
			if e = storage.WriteJSON(m.path(r.ID), &r); e != nil {
				return nil, e
			}
		}
		d := make(chan struct{})
		close(d)
		m.entries[r.ID] = &entry{record: r, done: d}
	}
	return m, nil
}
func (m *Manager) publish(r Record) {
	if m.notify != nil {
		m.notify(clone(r))
	}
}
func (m *Manager) Launch(parent context.Context, id, owner, kind, desc string, timeout time.Duration, work Work) (Record, <-chan struct{}, error) {
	m.mu.Lock()
	if e := parent.Err(); e != nil {
		m.mu.Unlock()
		return Record{}, nil, e
	}
	if m.closed || !validID(id) || owner == "" || m.entries[id] != nil || work == nil || timeout <= 0 {
		m.mu.Unlock()
		return Record{}, nil, errors.New("invalid or unavailable job")
	}
	running, count := 0, 0
	for _, j := range m.entries {
		if active(j.record) {
			running++
		}
		if j.record.Owner == owner {
			count++
		}
	}
	if running >= 4 || count >= 128 {
		m.mu.Unlock()
		return Record{}, nil, errors.New("background job limit (4 active globally, 128 per chat)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	r := Record{ID: id, Owner: owner, Kind: kind, Description: desc, Status: "running", Started: time.Now().UnixMilli()}
	j := &entry{record: r, cancel: cancel, done: make(chan struct{})}
	if e := storage.WriteJSON(m.path(id), &r); e != nil {
		cancel()
		m.mu.Unlock()
		return Record{}, nil, e
	}
	m.entries[id] = j
	m.wg.Add(1)
	m.mu.Unlock()
	m.publish(r)
	go func() {
		defer m.wg.Done()
		out, code, status := runWork(ctx, Handle{m, id, owner}, work)
		m.mu.Lock()
		if ctx.Err() != nil {
			status = "cancelled"
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				status = "timed_out"
			}
		}
		cancel()
		j.cancel = nil
		if status != "finished" && status != "failed" && status != "cancelled" && status != "timed_out" && status != "interrupted" {
			out = "Invalid job terminal status: " + status + "\n" + out
			status = "failed"
		}
		j.record.Status = status
		j.record.Output = out
		j.record.ExitCode = clone(Record{ExitCode: code}).ExitCode
		j.record.Ended = time.Now().UnixMilli()
		if e := storage.WriteJSON(m.path(id), &j.record); e != nil {
			j.record.Output += "\n[Job record save failed: " + e.Error() + "]"
		}
		r := clone(j.record)
		close(j.done)
		m.mu.Unlock()
		m.publish(r)
	}()
	return r, j.done, nil
}

// A worker panic is an unknown outcome, not proof that side effects failed.
func runWork(ctx context.Context, h Handle, work Work) (out string, code *int, status string) {
	defer func() {
		if recover() != nil {
			out, code, status = "Worker crashed; outcome unknown. Inspect actual state before retrying.", nil, "interrupted"
		}
	}()
	return work(ctx, h)
}
func (h Handle) SetLog(id string) error {
	m := h.m
	m.mu.Lock()
	j := m.entries[h.id]
	if j == nil || j.record.Owner != h.owner || !active(j.record) {
		m.mu.Unlock()
		return ErrNotFound
	}
	j.record.LogID = id
	e := storage.WriteJSON(m.path(h.id), &j.record)
	r := clone(j.record)
	m.mu.Unlock()
	m.publish(r)
	return e
}
func (m *Manager) Get(owner, id string) (Record, <-chan struct{}, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.entries[id]
	if j == nil || j.record.Owner != owner {
		return Record{}, nil, false
	}
	return clone(j.record), j.done, true
}
func (m *Manager) List(owner string) []Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := []Record{}
	for _, j := range m.entries {
		if j.record.Owner == owner {
			a = append(a, clone(j.record))
		}
	}
	sort.Slice(a, func(i, k int) bool {
		if a[i].Started == a[k].Started {
			return a[i].ID < a[k].ID
		}
		return a[i].Started > a[k].Started
	})
	return a
}
func (m *Manager) CountActive(owner string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, j := range m.entries {
		if j.record.Owner == owner && active(j.record) {
			n++
		}
	}
	return n
}
func (m *Manager) Cancel(owner, id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.entries[id]
	if j == nil || j.record.Owner != owner {
		return false
	}
	if j.cancel != nil {
		j.record.Status = "cancelling"
		j.cancel()
	}
	return true
}
func (m *Manager) CancelOwner(owner string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.entries {
		if (owner == "" || j.record.Owner == owner) && j.cancel != nil {
			j.record.Status = "cancelling"
			j.cancel()
		}
	}
}
func (m *Manager) DeleteOwner(owner string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.entries {
		if j.record.Owner == owner && active(j.record) {
			return errors.New("background job active")
		}
	}
	var err error
	for id, j := range m.entries {
		if j.record.Owner == owner {
			if e := os.Remove(m.path(id)); e != nil && !os.IsNotExist(e) {
				err = errors.Join(err, e)
			}
			delete(m.entries, id)
		}
	}
	return err
}

// Stop prevents new work before waiting. Wait must run outside application locks.
func (m *Manager) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, j := range m.entries {
		if j.cancel != nil {
			j.record.Status = "cancelling"
			j.cancel()
		}
	}
}
func (m *Manager) Wait() { m.wg.Wait() }
