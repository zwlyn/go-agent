# Context rollover development checkpoint

Development branch: `dev/reasonix-context-rollover`; parent:
`d1f1039dd6a474e6327e7af4a1b11e8ddc3e869e` (merged Studio search fix).
Frozen benchmark: `41138eed7f69c4325e7c8f2805afece1f6123f9b`,
product tree `c17d9b38fcae3e463fa8866fe18d535bfb44ffe8`, unchanged.

## Slice 1 (experimental)
- /rollover builds a single host-authored, byte-bounded handoff in a new
  persisted child with original parent, root ID, ordinal, title, parent digest.
- Old session remains attached and searchable. No compaction projection,
  approvals, execution checkpoints, tool messages or goal runtime are cloned.
- Desktop opens the returned path; server and controller are guarded by
  the existing rotation and branch persistence path.
- Goal-bound, composition-bound, busy, unresolved-inbox and empty sessions
  are refused. Prior task list is quoted evidence, not verified live state.
- A child with no real user turns is listed because it carries a continuation.

## Verification
Local Go compiler 1.26.11 is unavailable (the executable named go is unrelated).
Slice 1 commit 5cc6a093d30c785bba6ca98e56aaa8c247104349: local TypeScript
check passed; GitHub Actions run 52912494673 concluded success for targeted
Go control/sessionstore/serve regression and Studio build. No live model
benchmark has been executed. Slice 1 was manual only. Do not merge until final CI and a real desktop smoke pass.

## Slice 2 (experimental)
- Same-revision rollover requests reuse the existing continuation instead of
  multiplying successors. Preserve zero-turn handoff segments from empty GC.
- On actual user turns in a continuation, recall original user/assistant
  excerpts via BM25 over up to 16 ancestors, bounded to 4 MiB scanned text
  and 8 KiB injected evidence. Each step checks the saved parent digest,
  workspace and same configured model; partial ancestry is disclosed. The
  first root user message is preferred when available.
- Never search unrelated sessions or reuse host-authored summaries. Prevent
  automatic model fallback on continuation open and resume.
- Studio offers a manual rollover button when actual usage reaches the
  earlier of 60% window or configured compact threshold, while idle.
- Slice 2 commit 280aafc6444b21a5b32de600cc734a5f9061ae0a: GitHub Actions
  run 52913208534 concluded success; local TypeScript and offer interaction
  test passed. No live-model quality or Windows UI smoke yet.

## Slice 3 (experimental)
- `[agent]` accepts rollover_mode = "off" | "suggest" | "auto" (default
  suggest), rollover_ratio (default 0.60), and optional rollover_model_ratios
  keyed by exact provider/model ID. The server compares the actual projected
  token pressure against the earlier of the chosen and compact boundaries.
- Auto is opt-in for Studio only. An active pane must observe a real run close
  before trying rollover; the kernel rechecks its idle rotation gate, live
  context, model settings and pending work. Automatic rollover does not
  consume a pending prompt or send any input into the new session. A new run
  before the open leaves the successor available without stealing focus.
- Refuse automatic rollover if fixed prefix consumes almost all of the
  threshold. An applied archive/summary at threshold also makes rollover due.
- Persist and verify provider build fingerprints in new continuation metadata.
  Refuse automatic fallback to a changed provider. Intentional model changes
  inside the session remain subject to the existing explicit model switch.
- Local TypeScript and both offer interaction tests passed before final
  kernel adjustments; final CI pending.
- Suggested local configuration:

```toml
[agent]
compact_ratio = 0.75
rollover_mode = "auto"
rollover_ratio = 0.60
rollover_model_ratios = { "deepseek/deepseek-chat" = 0.70 }
```

Use the actual configured model reference for a per-model override. The
global compact ratio is still the upper bound for every model.

## Next
Test at least ten windows with the local model and compare against current
compaction. Extend retrieval to verified tool receipts, indexed long chains
and live goal continuity; the current scan is bounded and does not promise
complete retrieval. Old conversations stay readable and writable for
intentional branching; changing an ancestor invalidates automatic retrieval
from that revision. No automatic rollover on CLI, remote/headless turns,
or during a single ongoing turn. No Windows installer or model results have
been produced by these checks.


## Slice 4 test checkpoint
- Local frontend regression passed 83 tests across RolloverOffer,
  branch-pane, reply.branch and Composer interaction suites. jsdom reported
  canvas warnings but the four suites completed successfully.
- Add provider-boundary effect test `TestEffectRolloverTenWindows` via the
  real boot assembly and a recording provider; this is a deterministic
  integration test, not a live model benchmark. CI must demonstrate it passes.
- For resume into a runtime already running the continuation's model, use
  that runtime's actual provider identity, not an independently resolved
  static catalog identity.

## Configuration governance correction
- Slice 3 commit e2706c38b30794e623f8c5bc5695b93d6b76778f, run 52913836147:
  config and sessionstore tests passed; controller/serve initialization failed
  with setting.undeclared for the new rollover keys. Declare these keys as
  Guarded/Immediate, meaning only user config edits opt in; the server reads
  them on each policy check. Do not claim a pass until the corrected CI succeeds.

## Slice 5 verification and corrections
- Run 52914252306: governance correction cleared initialization and the
  targeted packages passed apart from the real boot effect test; the first
  segment's original constraint did not reach the provider after ten windows.
- Bind the active persisted source's workspace metadata if missing, under the
  metadata lock; refuse if already bound to a different workspace.
- Persist the canonical task list as a separate typed local-only record. The
  new session reconstructs step IDs and status from it; it is hidden from
  the provider and conversation history. The handoff still quotes task state.
- Include local remote-pane restrictions and a slash-command interaction test.
- These corrections are pending CI. No live model performance claim.
- Run 52914932606 failed to compile because the typed local marker accidentally
  replaced the unrelated existing Responses API continuation error file.
  Restore that provider contract byte-for-byte from the parent and move the
  new marker to continuation_todos.go. Local TypeScript and 13 focused
  frontend tests passed on the same product edits. Repeat Go CI.

## Final development checkpoint (2026-12-31)
- Tested product commit: 0f908f38410ac48df8e2ae5537c2edc27575930a.
- CI [run 52915268916](https://github.com/zwlyn/go-agent/actions/runs/52915268916),
  job 163822133481: success. Targeted Go tests in config, settings, control,
  sessionstore, serve and boot all passed, including
  TestEffectRolloverTenWindows and TestRolloverRestoresStructuredTodoState.
  The recorded provider request after ten rollovers contains the root user
  constraint; the current prompt occurs once and only a single handoff
  reaches the provider. This validates wiring, not model comprehension.
- Studio pnpm install/build (TypeScript and Vite) and two focused Vitest
  suites passed in CI. Local `tsc --noEmit` passed; local regression on
  RolloverOffer, usesubmit, branch-pane, reply.branch and Composer passed
  94/94 tests (five suites; benign jsdom canvas warnings).
- `git diff --check` passed. No full-repository regression/lint, real
  Qwen/DeepSeek comparison, packaged EXE or Windows desktop smoke test.
- PR #8 remains draft; do not merge until live-model and desktop checks.
  Next: compare identical tasks on 128K Qwen and DeepSeek before/after
  rollover, measuring exact constraints recovered, completed tasks,
  input token usage, TTFT, and execution correctness; add indexed
  long-chain retrieval/tool evidence and goal continuity only after that.

## Recall quality benchmark (next iteration)
- Baseline product 0f908f38410ac48df8e2ae5537c2edc27575930a (published preview; frozen benchmark unchanged).
- Added fixed synthetic 40-segment and >4 MiB 12-segment fixtures in TestContinuationRecallQualityMatrix; probes use exact field/value pairs and log hit, injected bytes, elapsed time. Expected baseline misses are reported as test failures, not as model scores. No model API credentials are available in the local executor; dedicated live access is pending.

- Baseline [CI run 52917583947](https://github.com/zwlyn/go-agent/actions/runs/52917583947), job 163829729016: expected 40-segment failure 2/5 (missed 1, 6, 17; 3–12 ms/query); wide-history short facts 4/4 (251–564 ms/query). This does not prove a 4 MiB failure for short separate messages. No provider inference.
- Candidate removes fixed depth limit, uses verified decreasing lineage and a 64 MiB text-work safety budget; original formatting in overlapping 640-rune passages; matching query tokens only, cheap lexical prefilter, matching-passage BM25 and segment/message ordering; retain query tail. The 8 KiB injected budget and digest/workspace/model constraints are unchanged. Expanded matrix adds embedded facts and passage formatting and chain mutation checks, with real boot 32-rollover boundary test. CI pending. This is a bounded direct scan, not yet a persistent FTS index or unlimited recall.

## Live-model comparison and root anchors (2026-12-31)

- Opt-in harness (`LIVE_OUT`, `LIVE_MODEL=192|deepseek`, `LIVE_ARM=rollover|compact`) drove the real `boot.Build` assembly against `deepseek/deepseek-flash` and the local `192/qwen4-35b-a3b-ud-iq4-xs` provider with context_window 131072, compact_ratio 0.70, rollover_ratio 0.60. Rollover was triggered through `Controller.RolloverIfDue` because the CLI/headless path has no automatic rollover frontend. Fixtures lived under the session scratch directory and were not committed.
- Scenario: root user messages = background, alpha constraint (`ALPHA-481`, `ZX-7731`), beta constraint (`BETA-207`, `K-52`); then ~7.6K-token inventory filler turns until the arm threshold. Rollover arm asked a paraphrased, keyword-free question first in segment 2, then two keyword questions, then filled to a second rollover and repeated; compact arm asked the same three after each of two compactions.
- Before the change: all answers were correct in both arms, but the paraphrased question after rollover had to hunt with tools because no query bigram matched the old wording — DeepSeek 23 tool calls / 25.5 s (prompt 21.2K), Qwen 8 tools / 9.4 s. Keyword questions were 0 tools / 0.5–1.3 s. A deterministic probe confirmed `continuationRecall` returned only the root's first user message (641 B) for that question.
- Change: `continuationRecall` now carries up to 3 earliest user-authored root messages as anchors regardless of query wording (lineage digest/model/workspace/fingerprint checks unchanged; anchors stay inside the 8 KiB budget and matched passages fill the remainder). New test `TestContinuationRecallKeepsRootOpeningAnchorsWithoutKeywordMatch`.
- After the change (same fixtures): DeepSeek paraphrase turn 0.98 s / 0 tools / 12.7K prompt; Qwen 4.9 s / 3 tools (down from 9.4 s / 8). Keyword turns unchanged; deterministic probe injects `ALPHA-481` and `BETA-207` for the keyword-free question.
- Limits: this validates wiring, recall anchors and latency, not model comprehension or long-run quality; neither arm showed answer degradation at two compactions, and multi-compaction (>2) live quality, Windows UI/EXE smoke remain unverified. No benchmark frozen files or packaging were changed.

## Reliability hardening (2026-12-31)

- **No per-turn recall accumulation.** `continuation-context` is now a
  superseded standing-state tag (`SupersededUserBlockTags`) and
  `modelVisibleHistory` keeps only the newest copy on every projection (called
  before request assembly, context accounting and fold planning). Previously
  every real turn appended up to 8 KiB (with identical root anchors repeated)
  and the copies stayed model-visible until the first fold, which typical
  rollover at 60% never reaches. Regression tests:
  `TestSupersedeDropsOlderContinuationRecallBlocks`,
  `TestEffectContinuationRecallDoesNotAccumulateWithinSegment`.
- **Structured handoff.** `rolloverHandoff` still quotes recent evidence
  verbatim (≤16 KiB) but now always emits a bounded task-state summary
  (counts by status + up to 2 KiB of item lines, active items first) instead of
  dropping the whole todo list when its JSON exceeds 4 KiB. It also quotes up
  to 8 requirement-like lines from older user messages that are no longer in
  the recent five (explicitly labelled verbatim candidates, not verified), and
  falls back to labelled mid-turn assistant text when no plain assistant reply
  is available. Tests: `TestRolloverHandoffSummarizesLargeTaskList`,
  `TestRolloverHandoffKeepsOlderRequirementsAndMidTurnAssistantText`,
  existing handoff/rollover suite.
- **Bounded, deduplicated recall.** Root anchors now have a dedicated 4 KiB
  ceiling inside the 8 KiB injection budget (oversized anchors trimmed on rune
  boundaries), matched passages always retain the remainder; overlapping
  640-rune windows are merged by rune range; at most 3 matched passages per
  message; deterministic tie-break by newer segment, message index, then start
  rune. Tests: `TestContinuationRecallAnchorBudgetLeavesMatchedRoom`,
  `TestContinuationRecallMergesOverlappingPassages`.
- **Recall audit.** `Controller.LastContinuationRecall()` returns bounded
  scalar diagnostics for the latest decision (`Injected`, `InjectedBytes`,
  `InjectedAnchors`, `InjectedPassages`, `MatchedPassages`, `QueryTerms`,
  `ScannedSessions`, `ScannedBytes`, `ScanBudgetLimited`, `Complete`, `Reason`,
  `ElapsedMS`) without prompt text, so missing evidence can be explained.

## Verified lineage reuse and long-opening anchors (2026-12-31)

- **In-process verified lineage cache.** After the first digest-verifying walk
  of a continuation chain, the Controller keeps the filtered ancestor
  transcripts (capped at 16 MiB total) keyed by root/parent digest, segment
  sequence, model, workspace and provider fingerprint. Every later recall
  revalidates each cached transcript and `.meta` file by size + mtime before
  reuse; any mutation invalidates the cache and falls back to the full
  digest-verifying walk. `ContinuationRecallAudit.CacheHit` records the path.
  On the fixed >4 MiB 12-segment matrix, repeat probes dropped from
  110–170 ms to 7–16 ms (first probe 118–134 ms); the 40-segment matrix dropped
  from 3–4 ms to 0 ms. No stale evidence is served after an ancestor edit.
  Tests: `TestContinuationRecallReusesVerifiedLineageCache` and the existing
  long-chain integrity test.
- **Long opening requirements.** Root anchors now include up to two
  requirement-like lines (`rolloverIsRequirementLine`) located after the first
  640 runes of each of the three earliest root user messages, indexed by rune
  range so matched passages do not repeat them. This covers long initial
  specifications whose hard constraints sit past the opening excerpt while
  keeping anchors inside the existing 4 KiB anchor ceiling. Test:
  `TestContinuationRecallAnchorsLongRootRequirements`.
- Verification: full `go test ./internal/session/control` (184.7 s) and the
  targeted boot rollover/continuation suite passed locally, `go vet` was
  clean, and [CI run 52973965516](https://github.com/zwlyn/go-agent/actions/runs/52973965516)
  succeeded.

## Persistent verified chain cache (2026-12-31)

- **Cross-process verified lineage cache.** The verified ancestor-chain cache
  is now persisted as one gob file per chain under the OS cache directory
  (`<CacheDir>/continuation-recall/chains/<sha256>.gob`, directory 0700, file
  0600, atomically replaced). The cache key is unchanged: it binds root/parent
  digest, segment sequence, model, workspace, provider fingerprint and the
  current segment. A fresh Controller (or a new process) validates the stored
  key and every ancestor transcript/`.meta` size + mtime before reuse; any
  mismatch or decode failure falls back to the full digest-verifying walk.
  Files over 16 MiB are not persisted, and pruning keeps at most 32 files / 96
  MiB by mtime. Cache data is filtered transcript text only (same sensitivity as
  session transcripts, never prompts/credentials) and is bounded by the same
  16 MiB chain cap as the in-process cache.
- **Why not SQLite FTS here.** A projectiondb/FTS5 index was prototyped and
  removed: `projectiondb.Open` costs ~100–150 ms per call (integrity check),
  modernc SQLite measured ~4.8 ms per query (~480 ms for 100), and building
  FTS rows for a 6 MB chain took ~4.4 s. Whole-chain gob reuse avoids all hot
  path database opens/queries: on the fixed matrix, repeat probes stayed at
  0 ms / 6–19 ms, and the first probe after cache loss was 68–183 ms (one
  ~50 ms gob write added to the walk). Cache invalidation still falls back to
  the authoritative digest walk, and `ContinuationRecallAudit.CacheHit` marks
  disk as well as in-process reuse.
- Tests: `TestContinuationRecallReusesVerifiedLineageCache` now drops the
  in-process copy and asserts the persistent cache file is written and reused,
  then edits an ancestor transcript and verifies both memory and disk caches
  are rejected before recall. The recall quality matrix, long-chain integrity,
  cross-segment and anchor/passage tests pass.

## Verified tool receipts and identifier sub-tokens (2026-12-31)

- **Tool receipts are recallable evidence.** `continuationAuthoredBody` now
  includes provider-visible `RoleTool` results (the bounded `Content`, never a
  hidden `RawContent`) and assistant text that accompanies tool calls. Tool
  passages carry `role:"tool"` and an optional bounded `tool` name in the
  injected JSON, so the model can distinguish a command/test receipt from a
  user requirement. Host-owned `LocalOnly` tool records, todo snapshots and
  action envelopes stay excluded. The persistent cache schema version is
  bumped to 2 so old gob files without tool metadata are rebuilt, and the
  cache round-trip is covered by a fresh-process-ish test.
- **Identifier sub-token matching without query fan-out.** Indexed passages
  add lowercase sub-tokens for underscore and camelCase identifiers
  (`rolloverHandoffBytes` → `rollover`, `handoff`, `bytes`; `max_retry_count` →
  `max`, `retry`, `count`), while full tokens remain. Query terms are left
  unexpanded on purpose: expanding `SCOPE_001` into `scope` made every
  `SCOPE_002` passage match and inflated the 40-segment injection from
  ~471–661 B to ~2.8 KiB; keeping the full query token preserves exact hits
  and still lets prose such as "handoff limit" find camelCase code symbols.
  Tests: `TestContinuationRecallIndexesVerifiedToolReceipts`,
  `TestContinuationRecallMatchesIdentifierSubtokens`, plus the existing
  matrix/anchor/passage suites.
- Verification: `go vet ./internal/session/control`, targeted recall matrix
  and boot rollover/continuation tests pass.

## Compact cache codec without gob bloat (2026-12-31)

- **No new packaged dependency.** `encoding/gob` was the only importer of that
  stdlib package in the app; a stripped minimal binary grew by about 0.5 MiB
  when it was linked. The disk cache now uses a fixed-layout binary codec built
  on `encoding/binary`, which the app already links: magic + schema version +
  uvarint lengths/flags + raw UTF-8 strings + trailing 8-byte FNV-1a checksum.
  No new production imports beyond packages already in the binary, and the
  cache payload is smaller than gob (no type descriptors). Cache schema version
  is 3; old gob files fail the magic/version check and are rebuilt/pruned.
- **Corruption fails closed.** The checksum rejects truncated, trailing-byte,
  bit-flipped, or wrong-version payloads; payloads over the 16 MiB limit are
  rejected before creating a file; decode caps slice preallocation and validates
  consumed length. Tests: `TestContinuationDiskCacheCodecRoundTripAndCorruption`
  plus the existing cross-process reuse and tool-metadata round-trip tests.

## Streaming passage windows without whole-message rune copies (2026-12-31)

- **Bounded allocation on long messages.** `appendContinuationParts` no longer
  converts a multi-megabyte message into `[]rune` (4x its byte size) and copies
  every 640-rune window before matching. It records byte offsets at rune
  boundaries during one `range` pass and slices each overlapping window
  directly from the original string, so excerpts remain verbatim and CJK
  boundaries stay exact. Query-term prefiltering still skips unrelated
  messages before any window work.
- Test: `TestContinuationAppendPartsStreamsExactRuneWindows` checks every
  window count, start rune and excerpt bytes on a 1400-rune multibyte body;
  existing passage/query-tail and recall matrix tests remain green.

## Persistent inverted index, constraint ledger, and goal/CLI coverage (2027-01-01)

- **Persistent message-level inverted index (cross-process).** In addition to
  the verified whole-chain cache, continuation recall now persists a compact
  compact postings index (`RXFI`, schema 1) under
  `<CacheDir>/continuation-recall/index/<sha>.idx` (0700/0600, atomic replace,
  FNV-1a checksum, 16 MiB file cap, 32-file/96 MiB pruning). The index maps
  every indexed token (including identifier sub-tokens) to `(segment, message)`
  postings built from the verified chain cache. On a cache hit, the next recall
  uses postings to select candidate messages and rebuilds verbatim 640-rune
  windows from the cache for passage BM25, instead of lexically rescanning
  every ancestor message. Corrupt, oversized, or mismatched indexes (key or
  segment/message counts) fail closed and rebuild from the verified cache; a
  changed ancestor invalidates cache and index together. First scan still
  builds the verified cache; index build is deferred to the next recall and
  reported as `ContinuationRecallAudit.IndexHit`. On the fixed matrix, after
  index build repeat probes stayed at ~0 ms; disk index reuse is covered by
  `TestContinuationRecallPersistentInvertedIndexReuse`.
- **Durable memory-ledger for constraints.** `Rollover` merges requirement-like
  user-authored lines (`rolloverIsRequirementLine`) from the source segment
  into a bounded session sidecar `<id>.constraints.json` (64 constraints /
  8 KiB max file, 2 KiB injection ceiling), copying the source ledger into the
  child. Host handoffs, tool records, and local-only records are excluded;
  duplicate lines are collapsed case-insensitively and each entry keeps its
  source segment/message pointer. Continuation recall loads the current
  session's ledger and injects it even when the new question shares no keyword
  with the old wording, under its own budget so anchors and matched passages
  still fit. Ledger files are included in `SessionSidecarFiles` cleanup and
  session rename movement; `TestContinuationRecallPersistentConstraintLedger`
  covers accumulation across two rollovers.
- **Goal, CLI, and headless coverage.** Goal sessions are no longer refused by
  `Rollover`: the current goal sidecar snapshot is written to the child
  (`TestRolloverCarriesActiveGoalToChild`); resuming the child restores the
  Goal. TUI `/rollover` now calls the session rollover route and immediately
  resumes the returned child (`TestRolloverSwitchesTerminalToChildSession`).
  Headless `reasonix run --resume` applies `rollover_mode = "auto"` before the
  new prompt, switching controller, lease, and output session id to the child
  only when rollover and rebinding succeed, otherwise keeping the original
  session active.
- **Live-model multi-segment benchmark.** `benchmarks/rollover-live` drives
  real generated turns through `Controller.Rollover` + `Resume` and then asks
  the model to recover each planted mapping; `-offline` uses a deterministic
  provider that can answer only from facts present in the request messages, so
  the harness itself is tested without credentials
  (`TestOfflineRolloverBenchmarkHarness`). Live mode needs `DEEPSEEK_API_KEY`
  and emits a JSON report (`hits/total`, per-probe expected/answer). The
  existing synthetic matrix remains the fast deterministic regression guard;
  the live harness needs a provider key, which was not available in this
  environment.

Still next: Windows desktop smoke and a live benchmark run with a configured
provider key.
