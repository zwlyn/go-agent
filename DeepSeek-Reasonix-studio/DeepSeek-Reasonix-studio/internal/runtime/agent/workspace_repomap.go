package agent

import (
	"context"
	"strings"
	"sync"
	"time"

	"reasonix/internal/tools/builtin"
)

const (
	repoMapBudgetTokens = 600
	repoMapCacheTTL     = 2 * time.Minute
)

type repoMapCacheEntry struct {
	at    time.Time
	block string
}

var (
	repoMapCacheMu sync.Mutex
	repoMapCache   = map[string]repoMapCacheEntry{}
)

// cachedWorkspaceRepoMap builds (or reuses a short-lived cached) repo map for
// root. The map is orientation evidence only; failures stay silent so session
// start never blocks on indexing.
func cachedWorkspaceRepoMap(ctx context.Context, root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	now := time.Now()
	repoMapCacheMu.Lock()
	if entry, ok := repoMapCache[root]; ok && now.Sub(entry.at) < repoMapCacheTTL {
		repoMapCacheMu.Unlock()
		return entry.block
	}
	repoMapCacheMu.Unlock()
	body, err := builtin.WorkspaceRepoMap(ctx, root, repoMapBudgetTokens)
	if err != nil || body == "" {
		return ""
	}
	block := body + "\nNote: auto-generated orientation map for the first turn only; heuristic ranking, verify by reading files before editing.\n"
	repoMapCacheMu.Lock()
	if len(repoMapCache) > 64 {
		repoMapCache = map[string]repoMapCacheEntry{}
	}
	repoMapCache[root] = repoMapCacheEntry{at: now, block: block}
	repoMapCacheMu.Unlock()
	return block
}

// maybeRepoMapBlock returns the one-time repo map for this session's first real
// user turn, or "" when disabled, already injected, or the conversation already
// has a prior user turn (resumed/continuation sessions keep their own history).
func (a *Agent) maybeRepoMapBlock(ctx context.Context) string {
	if a == nil || !a.repoMap || a.repoMapDone.Load() {
		return ""
	}
	a.repoMapDone.Store(true)
	for _, m := range a.sess.conversation.Snapshot() {
		if m.Role == "user" && !m.HostAuthored {
			return ""
		}
	}
	return cachedWorkspaceRepoMap(ctx, a.writeWorkspaceRoot)
}
