// Package session owns the on-disk session repository, retaining the original
// one-JSON-per-chat format. The caller still owns the live session transaction.
package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"opencode-studio/internal/storage"
	"os"
	"path/filepath"
	"strings"
)

type Store[T any] struct {
	dir      string
	identity func(*T) string
}

func New[T any](dir string, identity func(*T) string) *Store[T] { return &Store[T]{dir, identity} }
func (s *Store[T]) path(id string) (string, error) {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\:\x00") {
		return "", errors.New("invalid session ID")
	}
	return filepath.Join(s.dir, id+".json"), nil
}
func (s *Store[T]) Load() ([]*T, error) {
	files, e := os.ReadDir(s.dir)
	if e != nil {
		return nil, e
	}
	out := []*T{}
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		raw, e := os.ReadFile(filepath.Join(s.dir, f.Name()))
		if e != nil {
			return nil, e
		}
		var v T
		if e = json.Unmarshal(raw, &v); e != nil {
			return nil, fmt.Errorf("会话文件 %s: %w", f.Name(), e)
		}
		id := s.identity(&v)
		if _, e = s.path(id); e != nil || id+".json" != f.Name() {
			return nil, errors.New("invalid session ID")
		}
		out = append(out, &v)
	}
	return out, nil
}
func (s *Store[T]) Save(v *T) error {
	p, e := s.path(s.identity(v))
	if e != nil {
		return e
	}
	return storage.WriteJSON(p, v)
}
func (s *Store[T]) Delete(id string) error {
	p, e := s.path(id)
	if e != nil {
		return e
	}
	return os.Remove(p)
}
