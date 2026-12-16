# Reasonix Interactive Responses Bridge — R03 checkpoint, 2026-12-16

## Purpose and provenance

- Branch: `dev/reasonix-interactive-bridge`, based on `experiment/mature-go-agent` at `3783b9a5c899856a625b26090c7933446a069f8a`.
- Frozen Reasonix source commit `41138eed7f69c4325e7c8f2805afece1f6123f9b`, subtree `c17d9b38fcae3e463fa8866fe18d535bfb44ffe8`. Product source and prompts unchanged.
- Prior reference: frozen Studio `checkpoint/0141-cargo-flight-first-frozen`, `Studio141_Source/OpenCodeStudio-0.14.1/benchmark_bridge.go`, Runner V1 from benchmark/checkpoints. User-approved assumption: current ChatGPT session = GPT-6.2 High for internal comparative evaluation, not an independent official API or leaderboard measurement.
- Actual Agent evaluations must execute in ChatGPT local container. GitHub Actions here is for build, deterministic engineering validation and artifact transfer only; no model score.

## Implemented and verified

- `bridge.py`: loopback-only authenticated Responses HTTP/SSE transport, private fresh mailbox, exact raw request and SHA-256, matching atomic response, advertised tool name checks, high effort/stateless request checks, timeout and round limits, phase-based request serialization, per-round evidence. Does not execute tools, rewrite prompts, synthesize API usage or claim reasoning traces. Model ID is a local experiment label. Same-UID process access is not a security boundary: isolation is a separate prerequisite for blind tasks.
- `test_bridge.py`: 7/7 local Python 3.13.5 unittest cases passed on 2026-12-16, including terminal-event reader race with delayed receipt write. Initial two-round test exposed a lock release race; fixed, reran, then strengthened test to match Reasonix scanner stopping at terminal event. Final tested Git blobs: bridge.py `575b526184001c0cc0cb22ded1a7d456a5c6a223`, test_bridge.py `2605f1673213638419f827d75dbb3f4d7050ec7b`, verified by GitHub update response against local git hash-object.
- `runtime_smoke.py` (commit `93c9417bf228bc55e7989a339206ad9d27a99707`): real CLI deterministic integration fixture, expects actual read_file and second request containing tool output with random marker. It does not use the live model. Not yet executed against real binary.
- Workflow commit `88e990ebc099a51bfdf5d665941d5094f168d866`, [run 49702896896](https://github.com/zwlyn/go-agent/actions/runs/49702896896), job 153104318865. Pending: Go 1.26.11 frozen CLI build, artifact export, deterministic transport smoke. CI artifact names: reasonix-frozen-linux-amd64 and reasonix-transport-smoke. Record actual outcomes before merge; do not equate green build or smoke with model performance.

## Resume checklist

1. Read latest CI job results and logs. Repair real CLI protocol/config integration if needed, keeping original product source immutable. Run local bridge tests after any change.
2. Recover frozen Linux CLI artifact through GitHub connector; verify SHA256SUMS and provenance; determine whether its bytes can be made available to local container. Local Go 1.23.2 cannot build the pinned Go 1.26.11 project; network/DNS restrictions and no local bubblewrap are known constraints. Do not bypass these by claiming remote score or inventing a binary. Prior Studio export method was Actions git archive + connector artifact transfer; concrete byte transfer must be verified.
3. Add persistent interactive launcher and isolation / task manifest and frozen candidate logic, based on the existing Runner V1 approach. Keep mailbox and grader outside the Agent's reachable paths. Explicitly enforce task boundaries and avoid hidden verifier exposure. No scoring if isolation is not established.
4. Run a small genuine current-session GPT-6.2 High task via frozen CLI: read only actual serialized model requests, submit model decisions atomically, let Reasonix execute tools, freeze candidate before grading. Measure real request count, tool calls, wall time; provider-reported tokens/cost unavailable, report as such. Optional token estimates must be explicitly labeled. Bridge pause time separate from runtime; no transparent restart/replay after process death.
5. Then independent unseen Terminal-Bench tasks with same evaluation constraints as Studio. No model or benchmark scores exist yet for Reasonix. No API key needed for the interactive bridge; earlier credential-gated live API workflow is historical and not the selected method.

## Commands

Local protocol regression: `cd benchmark/reasonix-interactive && python3 -m unittest -v`.

Deterministic integration: `python3 runtime_smoke.py --binary /path/to/frozen/reasonix --evidence /new/evidence-directory`.

Do not publish connection.json, temporary .env, provider credentials, or private prompts. The bridge is an experimental adapter, not a general production server. Current source code and tests persisted in this branch.


## Update: first actual local interactive run (2026-12-16)

CI run 49702896896 completed successfully: 7 protocol tests, frozen Linux CLI build, deterministic real CLI transport smoke (2 requests, 1 read_file). Downloaded artifacts 16956396773 and 16956990047 through the GitHub connector into the local ChatGPT container; checked both ZIP digests against GitHub and executable SHA256 49eb4fbf05bdd2857ee6862619562c35d98cf20c7eb956d01ce8fc35488f3916. Local `reasonix --version` succeeded; Go build provenance matches frozen tree. Repeated 7 local protocol tests, all passed. Extended CI 49701655207 also completed successfully (Windows core/desktop/SDK, race, frontend; price freshness exception remains non-blocking). Windows installer run 49703458385 succeeded including native install smoke and release publication.

First genuine current-session interactive task executed locally with read-only permission: generated 16-row synthetic orders CSV, requested exact JSON totals excluding voids. Actual requests were read from mailbox and model decisions written back atomically; original Reasonix executed read_file. Independent Python CSV aggregation after CLI exit matched all 5 numeric fields, exit 0, 2 requests, 1 tool call, 17.048s wall incl 16.699s bridge waiting, 53756 request bytes. No official provider token/cost receipt. Tool output matches saved fixture; pre-execution fixture digest was not captured. This is a synthetic integration pass, not an independent blind benchmark or evidence of comparative task effectiveness.

Evidence and exact launcher: runs/local-001/launch.py (blob 01da384ab5e5d1549b26ef9886e029c1c704d454), orders.csv, report.json (checkpoint 97b8691880b1c59a77f309e7ada504241e8f942a). Full raw requests remain in /mnt/data/reasonix-live-001/mailbox in this execution environment; only hashes and selected synthetic output were published, not credentials. Resume by recovering artifact 16956396773 and bridge code; launcher is a recorded local-only smoke script with explicit absolute paths. No need to rerun this trial as a new score. Missing bubblewrap remains a blocker to shell-based blind task isolation; Reasonix explicitly refused unconfined bash. Next implement a reproducible isolated writable-task runner and freeze/grade candidate, then new unseen Terminal-Bench task. Do not disable shell sandbox just to obtain a score.


## Update: local coding smoke and sandbox recovery (2026-12-16)

- Frozen binary unchanged. Reran 7/7 bridge protocol tests locally. Imported bubblewrap 0.9.0-1ubuntu0.3 from signed APT export workflow 49706926700, artifact 16958201729; archive and executable hashes verified. Root namespace probe failed; the dedicated unprivileged UID 65534 passed the actual upstream base and --unshare-net probes, outside-write denial and mailbox read denial. No sandbox-off configuration.
- `local_runner.py` creates private home/workspace, uses setpriv, verifies sandbox probes, starts the real CLI, allows only exact task paths/commands via operator response validation, records snapshots and freezes the candidate. This smoke runner is not a complete arbitrary-code security boundary.
- Local-002 synthetic allocation repair: initial 1/5 public pass, 3 failures, 1 error; after one exact edit all 5 passed. Actual live run 5 requests, 5 tool calls, 43.910s wall including 41.884s bridge wait, 162848 request bytes, exit 0. Protected test unchanged. Post-freeze independent Fraction grader 1009 valid + 17 invalid cases passed. Grader authored after candidate freeze, not an independent blind benchmark.
- Code checkpoint 6d2f71643cd8b6e1d68f43044aa52b426c4cfbe3: exact Git blobs verified against local runner, grader, fixture, manifest and candidate. Evidence in runs/local-002. Original product source unmodified. No real provider token/cost receipt.
- Next: establish isolated external benchmark task materialization, select untouched Terminal-Bench tasks without reading their verifiers before candidate freeze, run actual model bridge. Test long-context compaction, cancellation/resume, tool recovery, parallel calls separately. Do not infer a comparative solve rate from two synthetic successes.


## Update: first repository Terminal-Bench task, session-window-debug 2.3.0

Original public inputs and pinned agent image prepared without solution/tests (CI 49707802634). Local runner session_window_runner.py exact Git blob 701e93fe9682580924d635dff5e57a0ee32a7650. Original frozen CLI + current GPT-6.2 High session executed actual task in adapted original rootfs, 6 requests, 19 tool calls, 130.076s, 129.525s bridge wait, 311524 request bytes, exit 0. Candidate frozen in 43ca83d6416f018cb68f754a82a55ad48817a348 before verifier retrieval. Original protected files and candidate hashes verified. Verifier image prepared in CI 49708672389, no remote grading. Local original test.sh and unchanged RewardKit ran all 9 tests on frozen candidate, 9 passed in 1.05s, reward 1. Initial verifier environment failures (PATH and missing /dev/null; host refused fresh PID proc mount) resolved through normal user-namespace, network-namespace and device/proc mounts. No candidate modifications after hidden tests. This is a local adapted internal benchmark pass, not an official Harbor result or statistical comparative score. Full report, original CTRF, reward, log, round receipts and reproduction command are in runs/session-window-001. Keep the first candidate immutable. Next choose multiple fresh tasks and measure long-context, cancellation/resume and concurrency. Do not reuse this task as a blind holdout.


## Single-pass Terminal-Bench snapshot: task 2 complete (2026-12-16)

User requests one attempt per task. Frozen Reasonix binary and current-session GPT-6.2 High bridge retained. Branch benchmark/reasonix-tb41-single-pass contains the 66-task ledger. sound-change-cascade 2.0.8: actual local CLI execution 10 requests, 22 tools, 292.297s wall, 282.903s bridge wait, 683268 request bytes. Original training matches 780/780, 33 ordered rules; generated code and candidate archived at 553d6b0b460e8442e1f337f070050b28b1d1e136 before verifier retrieval. Original verifier exported in run 49712114644/artifact 16959073427, executed locally with same unshare/chroot technique as session-window verifier; 7/7 checks passed, hidden 168/168, reward 1. Candidate SHA256 unchanged after verifier. Exact candidate archive and original CTRF/reward files preserved. No repeat task execution or hidden-result tuning. Two tasks graded pass; 64 not run. This is coverage 2/66, not a claimed 100% full benchmark score. Continue with new tasks only; use ledger to mark environment blockers and failed results without dropping them. No product source changes. Next prioritize reproducible CPU tasks, then remaining specialized environments; do not open verifier before candidate freeze.
