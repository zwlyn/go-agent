package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/base/fileutil"
	"reasonix/internal/contract/config"
	"reasonix/internal/state/sessionstore"
)

const (
	continuationDiskCacheVersion = 2
	// Chain cache files are disposable accelerators. Keep the directory bounded
	// so old rollover tips never accumulate without limit.
	continuationDiskCacheMaxBytes   = 16 * 1024 * 1024
	continuationDiskCacheMaxFiles   = 32
	continuationDiskCacheTotalBytes = 96 * 1024 * 1024
)

type continuationDiskLineageEntry struct {
	Version int
	Cache   continuationLineageCache
}

func continuationDiskCacheDir() string {
	cache := strings.TrimSpace(config.CacheDir())
	if cache == "" {
		return ""
	}
	return filepath.Join(cache, "continuation-recall", "chains")
}

func continuationDiskCachePath(key string) string {
	dir := continuationDiskCacheDir()
	if dir == "" || strings.TrimSpace(key) == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, hex.EncodeToString(sum[:16])+".gob")
}

func continuationLineageValid(cache *continuationLineageCache) bool {
	if cache == nil || cache.Key == "" || len(cache.Segments) == 0 {
		return false
	}
	for _, seg := range cache.Segments {
		sig, ok := continuationFileSignature(seg.Path)
		if !ok || sig != seg.TranscriptSig {
			return false
		}
		metaPath := sessionstore.BranchMetaPath(seg.Path)
		if metaPath == "" {
			return false
		}
		sig, ok = continuationFileSignature(metaPath)
		if !ok || sig != seg.MetaSig {
			return false
		}
	}
	return true
}

func loadContinuationDiskLineage(key string) *continuationLineageCache {
	path := continuationDiskCachePath(key)
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var entry continuationDiskLineageEntry
	if err := gob.NewDecoder(f).Decode(&entry); err != nil {
		return nil
	}
	if entry.Version != continuationDiskCacheVersion || entry.Cache.Key != key {
		return nil
	}
	if !continuationLineageValid(&entry.Cache) {
		return nil
	}
	return &entry.Cache
}

func pruneContinuationDiskCache(dir string, keep string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fileInfo struct {
		path    string
		size    int64
		modNano int64
	}
	var files []fileInfo
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".gob") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, fileInfo{
			path: filepath.Join(dir, entry.Name()), size: info.Size(), modNano: info.ModTime().UnixNano(),
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modNano > files[j].modNano })
	total := int64(0)
	kept := 0
	for _, f := range files {
		if f.path == keep {
			kept++
			total += f.size
			continue
		}
		if kept >= continuationDiskCacheMaxFiles || total+f.size > continuationDiskCacheTotalBytes {
			_ = os.Remove(f.path)
			continue
		}
		kept++
		total += f.size
	}
}

func storeContinuationDiskLineage(cache *continuationLineageCache) {
	if cache == nil || cache.Key == "" {
		return
	}
	path := continuationDiskCachePath(cache.Key)
	if path == "" {
		return
	}
	// Measure the encoded payload before creating a file so oversized chains
	// simply stay in-process instead of filling the cache directory.
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(continuationDiskLineageEntry{
		Version: continuationDiskCacheVersion, Cache: *cache,
	}); err != nil || buf.Len() > continuationDiskCacheMaxBytes {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".continuation-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	_, writeErr := tmp.Write(buf.Bytes())
	closeErr := tmp.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		return
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := fileutil.ReplaceFile(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return
	}
	pruneContinuationDiskCache(dir, path)
}
