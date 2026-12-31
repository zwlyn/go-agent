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
benchmark has been executed. Automatic rollover is not enabled; the user
must invoke /rollover. Do not merge until CI and a real desktop smoke pass.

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
- Slice 2: CI pending; no live-model quality or Windows UI smoke yet.

## Next
Automatic rollover remains disabled pending a safe desktop ownership
transition that cannot lose or duplicate user input and cannot move an
active goal, inbox or approval. Test at least ten windows with the local
model and compare against current compaction. Extend retrieval to verified
tool receipts and indexed long chains; the current scan is bounded and
does not promise complete retrieval.

