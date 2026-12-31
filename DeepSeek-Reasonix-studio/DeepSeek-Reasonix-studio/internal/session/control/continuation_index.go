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
)

const (
	// Persistent message-level inverted index for continuation recall. It maps
	// each indexed token (including identifier sub-tokens) to the cached
	// messages that contain it, so a new process answers candidate lookup from
	// postings instead of lexically rescanning the whole ancestor chain. The
	// matching windows are then rebuilt verbatim from the verified chain cache
	// and ranked with passage BM25 plus the existing anchors/recency ordering.
	continuationIndexMagic       = "RXFI"
	continuationIndexVersion     = 1
	continuationIndexMaxBytes    = 16 * 1024 * 1024
	continuationIndexMaxPostings = 1_500_000
	continuationIndexMaxFiles    = 32
	continuationIndexTotalBytes  = 96 * 1024 * 1024
)

type continuationIndexPosting struct {
	Segment int
	Message int
	TF      int
}

type continuationSearchIndex struct {
	Key           string
	SegmentIDs    []string
	MessageCounts []int
	Terms         map[string][]continuationIndexPosting
}

func continuationIndexDir() string {
	cache := strings.TrimSpace(config.CacheDir())
	if cache == "" {
		return ""
	}
	return filepath.Join(cache, "continuation-recall", "index")
}

func continuationIndexPath(key string) string {
	dir := continuationIndexDir()
	if dir == "" || strings.TrimSpace(key) == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, hex.EncodeToString(sum[:16])+".idx")
}

func continuationIndexMatches(idx *continuationSearchIndex, cache *continuationLineageCache) bool {
	if idx == nil || cache == nil || idx.Key != cache.Key || len(idx.SegmentIDs) != len(cache.Segments) {
		return false
	}
	for i, seg := range cache.Segments {
		if idx.SegmentIDs[i] != seg.ID || idx.MessageCounts[i] != len(seg.Messages) {
			return false
		}
	}
	return true
}

func buildContinuationSearchIndex(cache *continuationLineageCache) *continuationSearchIndex {
	if cache == nil || cache.Key == "" || len(cache.Segments) == 0 {
		return nil
	}
	idx := &continuationSearchIndex{
		Key:           cache.Key,
		SegmentIDs:    make([]string, len(cache.Segments)),
		MessageCounts: make([]int, len(cache.Segments)),
		Terms:         make(map[string][]continuationIndexPosting, 1024),
	}
	postings := 0
	for si, seg := range cache.Segments {
		idx.SegmentIDs[si] = seg.ID
		idx.MessageCounts[si] = len(seg.Messages)
		for mi, msg := range seg.Messages {
			tokens := continuationTokens(msg.Body)
			if len(tokens) == 0 {
				continue
			}
			counts := make(map[string]int, min(len(tokens), 1024))
			for _, tok := range tokens {
				counts[tok]++
			}
			for term, tf := range counts {
				idx.Terms[term] = append(idx.Terms[term], continuationIndexPosting{Segment: si, Message: mi, TF: tf})
				postings++
				if postings > continuationIndexMaxPostings {
					return nil
				}
			}
		}
	}
	return idx
}

func encodeContinuationIndex(idx *continuationSearchIndex, limit int) ([]byte, bool) {
	if idx == nil || idx.Key == "" || limit <= len(continuationIndexMagic)+1+8 {
		return nil, false
	}
	e := continuationCacheEncoder{buf: make([]byte, 0, min(limit, 4096)), limit: limit - 8}
	for i := 0; i < len(continuationIndexMagic); i++ {
		e.addByte(continuationIndexMagic[i])
	}
	e.addByte(continuationIndexVersion)
	e.str(idx.Key)
	e.uvarint(uint64(len(idx.SegmentIDs)))
	for i, id := range idx.SegmentIDs {
		e.str(id)
		count := 0
		if i < len(idx.MessageCounts) {
			count = idx.MessageCounts[i]
		}
		e.uvarint(uint64(count))
	}
	terms := make([]string, 0, len(idx.Terms))
	for term := range idx.Terms {
		terms = append(terms, term)
	}
	sort.Strings(terms)
	e.uvarint(uint64(len(terms)))
	for _, term := range terms {
		e.str(term)
		list := idx.Terms[term]
		e.uvarint(uint64(len(list)))
		for _, p := range list {
			e.uvarint(uint64(p.Segment))
			e.uvarint(uint64(p.Message))
			e.uvarint(uint64(p.TF))
		}
	}
	if e.overflow {
		return nil, false
	}
	e.buf = binary.LittleEndian.AppendUint64(e.buf, continuationChecksum(e.buf))
	return e.buf, true
}

func decodeContinuationIndex(data []byte, key string) (*continuationSearchIndex, bool) {
	headerLen := len(continuationIndexMagic) + 1
	if len(data) < headerLen+8 || string(data[:len(continuationIndexMagic)]) != continuationIndexMagic ||
		data[len(continuationIndexMagic)] != continuationIndexVersion {
		return nil, false
	}
	payloadEnd := len(data) - 8
	if continuationChecksum(data[:payloadEnd]) != binary.LittleEndian.Uint64(data[payloadEnd:]) {
		return nil, false
	}
	d := continuationCacheDecoder{buf: data[:payloadEnd], pos: headerLen}
	idx := &continuationSearchIndex{}
	var ok bool
	if idx.Key, ok = d.str(); !ok || idx.Key != key {
		return nil, false
	}
	segCount, ok := d.uvarint()
	if !ok || segCount == 0 || segCount > uint64(len(d.buf)-d.pos) {
		return nil, false
	}
	idx.SegmentIDs = make([]string, 0, min(int(segCount), 64))
	idx.MessageCounts = make([]int, 0, min(int(segCount), 64))
	for i := uint64(0); i < segCount; i++ {
		id, ok := d.str()
		if !ok {
			return nil, false
		}
		count, ok := d.uvarint()
		if !ok || count > uint64(len(d.buf)-d.pos) {
			return nil, false
		}
		idx.SegmentIDs = append(idx.SegmentIDs, id)
		idx.MessageCounts = append(idx.MessageCounts, int(count))
	}
	termCount, ok := d.uvarint()
	if !ok || termCount > uint64(len(d.buf)-d.pos) {
		return nil, false
	}
	idx.Terms = make(map[string][]continuationIndexPosting, min(int(termCount), 65536))
	totalPostings := 0
	for i := uint64(0); i < termCount; i++ {
		term, ok := d.str()
		if !ok || term == "" {
			return nil, false
		}
		postingCount, ok := d.uvarint()
		if !ok || postingCount > uint64(len(d.buf)-d.pos) {
			return nil, false
		}
		totalPostings += int(postingCount)
		if totalPostings > continuationIndexMaxPostings {
			return nil, false
		}
		list := make([]continuationIndexPosting, 0, min(int(postingCount), 64))
		for j := uint64(0); j < postingCount; j++ {
			seg, ok := d.uvarint()
			if !ok || seg >= segCount {
				return nil, false
			}
			msg, ok := d.uvarint()
			if !ok || msg >= uint64(idx.MessageCounts[seg]) {
				return nil, false
			}
			tf, ok := d.uvarint()
			if !ok || tf == 0 || tf > 1<<30 {
				return nil, false
			}
			list = append(list, continuationIndexPosting{Segment: int(seg), Message: int(msg), TF: int(tf)})
		}
		if len(list) > 0 {
			idx.Terms[term] = list
		}
	}
	if d.pos != len(d.buf) {
		return nil, false
	}
	return idx, true
}

func loadContinuationDiskIndex(key string, cache *continuationLineageCache) *continuationSearchIndex {
	path := continuationIndexPath(key)
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > continuationIndexMaxBytes {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > continuationIndexMaxBytes {
		return nil
	}
	idx, ok := decodeContinuationIndex(data, key)
	if !ok || !continuationIndexMatches(idx, cache) {
		return nil
	}
	return idx
}

func pruneContinuationIndexDir(dir, keep string) {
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
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".idx") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, fileInfo{path: filepath.Join(dir, entry.Name()), size: info.Size(), modNano: info.ModTime().UnixNano()})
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
		if kept >= continuationIndexMaxFiles || total+f.size > continuationIndexTotalBytes {
			_ = os.Remove(f.path)
			continue
		}
		kept++
		total += f.size
	}
}

func storeContinuationDiskIndex(idx *continuationSearchIndex) {
	if idx == nil || idx.Key == "" {
		return
	}
	path := continuationIndexPath(idx.Key)
	if path == "" {
		return
	}
	data, ok := encodeContinuationIndex(idx, continuationIndexMaxBytes)
	if !ok {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".continuation-index-*.tmp")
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
	pruneContinuationIndexDir(dir, path)
}

func (c *Controller) cachedContinuationIndex(key string, cache *continuationLineageCache) *continuationSearchIndex {
	c.continuationRecallMu.Lock()
	idx := c.continuationIndex
	c.continuationRecallMu.Unlock()
	if idx != nil && idx.Key == key && continuationIndexMatches(idx, cache) {
		return idx
	}
	idx = loadContinuationDiskIndex(key, cache)
	if idx != nil {
		c.storeContinuationIndex(idx)
	}
	return idx
}

func (c *Controller) storeContinuationIndex(idx *continuationSearchIndex) {
	c.continuationRecallMu.Lock()
	c.continuationIndex = idx
	c.continuationRecallMu.Unlock()
}

func (c *Controller) buildAndStoreContinuationIndex(cache *continuationLineageCache) *continuationSearchIndex {
	idx := buildContinuationSearchIndex(cache)
	if idx == nil {
		return nil
	}
	c.storeContinuationIndex(idx)
	storeContinuationDiskIndex(idx)
	return idx
}

// scanWithContinuationIndex answers a query from inverted postings. Root
// opening anchors are still installed from the verified root segment, then
// only candidate messages are windowed and scored with passage BM25. The
// result is identical to a full lexical scan whenever the index is complete.
func scanWithContinuationIndex(cache *continuationLineageCache, idx *continuationSearchIndex, terms []string) continuationScan {
	scan := continuationScan{root: cache.Root, terms: terms}
	if cache == nil || idx == nil {
		return scan
	}
	for _, seg := range cache.Segments {
		if seg.ID != cache.Root {
			continue
		}
		for _, m := range seg.Messages {
			if scan.rootMessages >= continuationRootAnchors {
				break
			}
			if m.Role != provider.RoleUser {
				continue
			}
			scan.rootMessages++
			p := continuationPassage{Session: seg.ID, Segment: seg.Segment, Index: m.Index, Role: m.Role}
			scan.addRootAnchors(p, m.Body)
		}
		break
	}
	type candidate struct{ seg, msg int }
	seen := make(map[candidate]bool)
	var candidates []candidate
	for _, term := range terms {
		for _, posting := range idx.Terms[term] {
			if posting.Segment < 0 || posting.Segment >= len(cache.Segments) ||
				posting.Message < 0 || posting.Message >= len(cache.Segments[posting.Segment].Messages) {
				continue
			}
			key := candidate{seg: posting.Segment, msg: posting.Message}
			if seen[key] {
				continue
			}
			seen[key] = true
			candidates = append(candidates, key)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].seg != candidates[j].seg {
			return candidates[i].seg < candidates[j].seg
		}
		return candidates[i].msg < candidates[j].msg
	})
	for _, key := range candidates {
		seg := cache.Segments[key.seg]
		msg := seg.Messages[key.msg]
		body := msg.Body
		remaining := continuationScanBytes - scan.scanBytes
		if len(body) > remaining {
			scan.budgetLimited = true
			body = continuationPrefixBytes(body, remaining)
		}
		scan.scanBytes += len(body)
		p := continuationPassage{
			Session: seg.ID, Segment: seg.Segment, Index: msg.Index,
			Role: msg.Role, Tool: msg.Name,
		}
		scan.docs = appendContinuationParts(scan.docs, p, body, terms)
		if scan.scanBytes >= continuationScanBytes {
			break
		}
	}
	return scan
}
