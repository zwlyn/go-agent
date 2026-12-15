# Source attribution

Aider, supplied archive `aider-main.zip`, `aider/repomap.py`, function `get_ranked_tags`, Apache-2.0. See LICENSE.txt.

SHA-256 of original file: `a5d4befe70445114b9f62da47b0eeb2a5384f9e84a0c083c77a4b339caf61ecd`.

`internal/repomap/rank.go` is a Go-native adaptation of the definition/reference graph, sqrt reference weighting, identifier weighting, personalized PageRank and distribution of rank along weighted outgoing edges. It does not include Python/networkx/tree-sitter code or dependencies. Differences: Go AST / bounded lexical fallback; no self-edges for isolated definitions; explicit exact-symbol priority, deterministic tie-break, hard scan/edge/output budgets and no persistent index cache. The original source remains in the supplied archive, not bundled.

0.13.3: `internal/repomap/cache.go` adapts the per-file tag caching mechanism of `get_tags` in the same upstream source. Differences: validate current file bytes with SHA-256 instead of mtime alone; bounded in-memory LRU rather than SQLite/diskcache; re-enumerate and check paths every invocation. Compound identifier matching is a Studio lexical fallback, not an upstream Aider port.
