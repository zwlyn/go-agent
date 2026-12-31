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
Run CI on this branch, not the frozen packaging workflow. No live model
benchmark has been executed. Automatic rollover is not enabled; the user
must invoke /rollover. Do not merge until CI and a real desktop smoke pass.

## Next
Bounded, lineage-scoped retrieval from the exact parent revision; then
advisory/auto thresholds and desktop lifecycle tests. Keep opt-in and fail
closed on active work, model/provider changes and inaccessible evidence.
