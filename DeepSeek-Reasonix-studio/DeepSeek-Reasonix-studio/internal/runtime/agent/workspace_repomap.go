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
	// Keep the note inside the transient <repo_map> block: anything after the
	// closing tag survives StripTransientUserBlocks and leaks into previews.
	const note = "Note: auto-generated orientation map for the first turn only; heuristic ranking, verify by reading files before editing."
	block := body
	if strings.HasSuffix(block, "</repo_map>") {
		block = strings.TrimSuffix(block, "</repo_map>") + "\n" + note + "\n</repo_map>"
	} else {
		block = "<repo_map>\n" + block + "\n" + note + "\n</repo_map>"
	}
	repoMapCacheMu.Lock()
	if len(repoMapCache) > 64 {
		repoMapCache = map[string]repoMapCacheEntry{}
	}
	repoMapCache[root] = repoMapCacheEntry{at: now, block: block}
	repoMapCacheMu.Unlock()
	return block
}

type repoMapSuppressedKey struct{}

// WithRepoMapSuppressed marks a turn as host-generated (goal continuation,
// mid-task rollover continuation, or another synthetic prompt) so it never
// consumes the session's one-time repo map injection.
func WithRepoMapSuppressed(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, repoMapSuppressedKey{}, true)
}

func repoMapSuppressed(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(repoMapSuppressedKey{}).(bool)
	return v
}

// maybeRepoMapBlock returns the one-time repo map for this session's first real
// user turn, or "" when disabled, suppressed, already injected, or the
// conversation already has a prior user turn (resumed/continuation sessions
// keep their own history).
func (a *Agent) maybeRepoMapBlock(ctx context.Context) string {
	if a == nil || !a.repoMap || a.repoMapDone.Load() || repoMapSuppressed(ctx) {
		return ""
	}
	for _, m := range a.sess.conversation.Snapshot() {
		if m.Role == "user" && !m.HostAuthored {
			return ""
		}
	}
	a.repoMapDone.Store(true)
	return cachedWorkspaceRepoMap(ctx, a.writeWorkspaceRoot)
}
