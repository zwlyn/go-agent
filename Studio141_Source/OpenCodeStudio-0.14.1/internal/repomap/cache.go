package repomap

import (
	"container/list"
	"crypto/sha256"
	"strings"
	"sync"
)

// Cache stores immutable extracted tags, never source contents. Like Aider's
// get_tags cache it avoids repeating extraction, but keys validity to the
// bytes actually read rather than mtime (which can be preserved by editors).
// Bounds are approximate retained-memory accounting, not an OS heap limit.
// The caller must still enumerate and authorize/read each current file.
type Cache struct {
	mu                         sync.Mutex
	entries                    map[string]*list.Element
	lru                        list.List
	maxEntries, maxBytes, used int
}
type cacheEntry struct {
	key    string
	digest [32]byte
	file   File
	cost   int
}

func NewCache(maxEntries, maxBytes int) *Cache {
	return &Cache{entries: make(map[string]*list.Element), maxEntries: maxEntries, maxBytes: maxBytes}
}

// Extract returns an immutable File; consumers must not mutate Defs or Refs.
// A concurrent miss may do duplicate parsing; no lock is held during parsing.
func (c *Cache) Extract(key, name string, data []byte) (File, bool) {
	digest := sha256.Sum256(data)
	c.mu.Lock()
	if e := c.entries[key]; e != nil {
		v := e.Value.(*cacheEntry)
		if v.digest == digest && v.file.Path == name {
			c.lru.MoveToFront(e)
			f := v.file
			c.mu.Unlock()
			return f, true
		}
	}
	c.mu.Unlock()
	f := Extract(name, string(data))
	for i := range f.Defs {
		f.Defs[i].Name = strings.Clone(f.Defs[i].Name)
	}
	refs := make(map[string]int, len(f.Refs))
	for k, v := range f.Refs {
		refs[strings.Clone(k)] = v
	}
	f.Refs = refs
	cost := 512 + len(key) + len(name) + len(f.Defs)*64 + len(f.Refs)*96
	for _, d := range f.Defs {
		cost += len(d.Name)
	}
	for k := range f.Refs {
		cost += len(k)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old := c.entries[key]; old != nil {
		c.remove(old)
	}
	if c.maxEntries <= 0 || cost > c.maxBytes {
		return f, false
	}
	for len(c.entries) >= c.maxEntries || c.used+cost > c.maxBytes {
		c.remove(c.lru.Back())
	}
	e := c.lru.PushFront(&cacheEntry{key: key, digest: digest, file: f, cost: cost})
	c.entries[key] = e
	c.used += cost
	return f, false
}
func (c *Cache) remove(e *list.Element) {
	v := e.Value.(*cacheEntry)
	delete(c.entries, v.key)
	c.used -= v.cost
	c.lru.Remove(e)
}
