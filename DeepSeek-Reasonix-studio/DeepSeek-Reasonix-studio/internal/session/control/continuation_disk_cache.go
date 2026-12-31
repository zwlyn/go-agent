package control

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/base/fileutil"
	"reasonix/internal/contract/config"
	"reasonix/internal/contract/provider"
	"reasonix/internal/state/sessionstore"
)

const (
	// The cache is a compact custom binary format rather than encoding/gob:
	// gob was the only importer of that stdlib package in the app and added
	// roughly half a megabyte to a stripped binary, while the fixed field
	// layout here uses encoding/binary which the app already links and is
	// faster for multi-megabyte chains.
	continuationDiskCacheMagic   = "RXLC"
	continuationDiskCacheVersion = 3
	// Chain cache files are disposable accelerators. Keep the directory bounded
	// so old rollover tips never accumulate without limit.
	continuationDiskCacheMaxBytes   = 16 * 1024 * 1024
	continuationDiskCacheMaxFiles   = 32
	continuationDiskCacheTotalBytes = 96 * 1024 * 1024
)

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

type continuationCacheEncoder struct {
	buf      []byte
	limit    int
	overflow bool
}

func (e *continuationCacheEncoder) addByte(b byte) {
	if e.overflow {
		return
	}
	if len(e.buf)+1 > e.limit {
		e.overflow = true
		return
	}
	e.buf = append(e.buf, b)
}

func (e *continuationCacheEncoder) uvarint(v uint64) {
	if e.overflow {
		return
	}
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	if len(e.buf)+n > e.limit {
		e.overflow = true
		return
	}
	e.buf = append(e.buf, tmp[:n]...)
}

func (e *continuationCacheEncoder) str(s string) {
	if e.overflow {
		return
	}
	e.uvarint(uint64(len(s)))
	if e.overflow {
		return
	}
	if len(s) > e.limit-len(e.buf) {
		e.overflow = true
		return
	}
	e.buf = append(e.buf, s...)
}

func (e *continuationCacheEncoder) bool(b bool) {
	if b {
		e.uvarint(1)
		return
	}
	e.uvarint(0)
}

func (e *continuationCacheEncoder) sig(sig continuationFileSig) {
	e.uvarint(uint64(sig.Size))
	e.uvarint(uint64(sig.ModNano))
}

func continuationChecksum(data []byte) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for _, b := range data {
		h ^= uint64(b)
		h *= prime64
	}
	return h
}

func encodeContinuationDiskLineage(cache *continuationLineageCache, limit int) ([]byte, bool) {
	if cache == nil || cache.Key == "" || limit <= len(continuationDiskCacheMagic)+1+8 {
		return nil, false
	}
	capacity := min(limit, 256+len(cache.Key))
	// Reserve the trailing 8-byte checksum; every field is bounded against
	// this reduced limit so oversized chains never allocate unbounded output.
	e := continuationCacheEncoder{buf: make([]byte, 0, capacity), limit: limit - 8}
	for i := 0; i < len(continuationDiskCacheMagic); i++ {
		e.addByte(continuationDiskCacheMagic[i])
	}
	e.addByte(continuationDiskCacheVersion)
	e.str(cache.Key)
	e.str(cache.Root)
	e.bool(cache.Complete)
	e.bool(cache.BudgetLimited)
	e.str(cache.IncompleteReason)
	e.uvarint(uint64(len(cache.Segments)))
	for _, seg := range cache.Segments {
		e.str(seg.ID)
		e.str(seg.Path)
		e.uvarint(uint64(seg.Segment))
		e.sig(seg.TranscriptSig)
		e.sig(seg.MetaSig)
		e.uvarint(uint64(len(seg.Messages)))
		for _, msg := range seg.Messages {
			e.str(string(msg.Role))
			e.str(msg.Name)
			e.uvarint(uint64(msg.Index))
			e.str(msg.Body)
		}
	}
	if e.overflow {
		return nil, false
	}
	e.buf = binary.LittleEndian.AppendUint64(e.buf, continuationChecksum(e.buf))
	return e.buf, true
}

type continuationCacheDecoder struct {
	buf []byte
	pos int
}

func (d *continuationCacheDecoder) addByte() (byte, bool) {
	if d.pos >= len(d.buf) {
		return 0, false
	}
	b := d.buf[d.pos]
	d.pos++
	return b, true
}

func (d *continuationCacheDecoder) uvarint() (uint64, bool) {
	if d.pos >= len(d.buf) {
		return 0, false
	}
	v, n := binary.Uvarint(d.buf[d.pos:])
	if n <= 0 {
		return 0, false
	}
	d.pos += n
	return v, true
}

func (d *continuationCacheDecoder) str() (string, bool) {
	n, ok := d.uvarint()
	if !ok || n > uint64(len(d.buf)-d.pos) {
		return "", false
	}
	start := d.pos
	d.pos += int(n)
	return string(d.buf[start:d.pos]), true
}

func (d *continuationCacheDecoder) bool() (bool, bool) {
	v, ok := d.uvarint()
	if !ok || v > 1 {
		return false, false
	}
	return v == 1, true
}

func (d *continuationCacheDecoder) sig() (continuationFileSig, bool) {
	size, ok := d.uvarint()
	if !ok {
		return continuationFileSig{}, false
	}
	modNano, ok := d.uvarint()
	if !ok {
		return continuationFileSig{}, false
	}
	return continuationFileSig{Size: int64(size), ModNano: int64(modNano)}, true
}

func decodeContinuationDiskLineage(data []byte, key string) (*continuationLineageCache, bool) {
	headerLen := len(continuationDiskCacheMagic) + 1
	if len(data) < headerLen+8 || string(data[:len(continuationDiskCacheMagic)]) != continuationDiskCacheMagic ||
		data[len(continuationDiskCacheMagic)] != continuationDiskCacheVersion {
		return nil, false
	}
	payloadEnd := len(data) - 8
	if continuationChecksum(data[:payloadEnd]) != binary.LittleEndian.Uint64(data[payloadEnd:]) {
		return nil, false
	}
	d := continuationCacheDecoder{buf: data[:payloadEnd], pos: headerLen}
	cache := &continuationLineageCache{}
	var ok bool
	if cache.Key, ok = d.str(); !ok || cache.Key != key {
		return nil, false
	}
	if cache.Root, ok = d.str(); !ok {
		return nil, false
	}
	if cache.Complete, ok = d.bool(); !ok {
		return nil, false
	}
	if cache.BudgetLimited, ok = d.bool(); !ok {
		return nil, false
	}
	if cache.IncompleteReason, ok = d.str(); !ok {
		return nil, false
	}
	segCount, ok := d.uvarint()
	if !ok || segCount > uint64(len(d.buf)-d.pos) {
		return nil, false
	}
	segCap := 8
	if segCount < 64 {
		segCap = int(segCount)
	}
	cache.Segments = make([]continuationCachedSegment, 0, segCap)
	for i := uint64(0); i < segCount; i++ {
		var seg continuationCachedSegment
		if seg.ID, ok = d.str(); !ok {
			return nil, false
		}
		if seg.Path, ok = d.str(); !ok {
			return nil, false
		}
		segment, ok := d.uvarint()
		if !ok {
			return nil, false
		}
		seg.Segment = int(segment)
		if seg.TranscriptSig, ok = d.sig(); !ok {
			return nil, false
		}
		if seg.MetaSig, ok = d.sig(); !ok {
			return nil, false
		}
		msgCount, ok := d.uvarint()
		if !ok || msgCount > uint64(len(d.buf)-d.pos) {
			return nil, false
		}
		msgCap := 8
		if msgCount < 64 {
			msgCap = int(msgCount)
		}
		seg.Messages = make([]continuationCachedMessage, 0, msgCap)
		for j := uint64(0); j < msgCount; j++ {
			var msg continuationCachedMessage
			role, ok := d.str()
			if !ok {
				return nil, false
			}
			msg.Role = provider.Role(role)
			if msg.Name, ok = d.str(); !ok {
				return nil, false
			}
			index, ok := d.uvarint()
			if !ok {
				return nil, false
			}
			msg.Index = int(index)
			if msg.Body, ok = d.str(); !ok {
				return nil, false
			}
			seg.Messages = append(seg.Messages, msg)
		}
		cache.Segments = append(cache.Segments, seg)
	}
	if d.pos != len(d.buf) {
		return nil, false
	}
	return cache, true
}

func loadContinuationDiskLineage(key string) *continuationLineageCache {
	path := continuationDiskCachePath(key)
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > continuationDiskCacheMaxBytes {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > continuationDiskCacheMaxBytes {
		return nil
	}
	cache, ok := decodeContinuationDiskLineage(data, key)
	if !ok || !continuationLineageValid(cache) {
		return nil
	}
	return cache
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
	// Bound the encoded payload before creating a file so oversized chains
	// simply stay in-process instead of filling the cache directory.
	data, ok := encodeContinuationDiskLineage(cache, continuationDiskCacheMaxBytes)
	if !ok {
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
	_, writeErr := tmp.Write(data)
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
