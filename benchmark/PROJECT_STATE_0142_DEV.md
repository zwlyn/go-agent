# OpenCode Studio 0.14.2-dev — development checkpoint

## Identity and rules
Frozen baseline: `f1387f06d5e43a9fe1ea9aa643e5375b26122976` (0.14.1). Candidate: `ba72e8e5e5fdf22d83026b0ed60ab81f6e2c2656`, branch `dev/0142-assumption-coverage`; repository source folder retains historical name `Studio141_Source/OpenCodeStudio-0.14.1`. Main and prior benchmark branch are not modified. All actual evaluation takes place locally in ChatGPT execution environment, not GitHub Actions. Preserve first attempts and use new holdouts for real model assessment.

## Changes
- Existing Runtime selects assumption review only for goal-mode writable repair tasks outside immutable task-contract, original prose reviewer and explicit coverage routes. Conservative multilingual prose scope or two actual distinct non-test file edits. Early prompt separates requirements/inputs from implementation assumptions; no synthetic immutable requirements.
- Reuses actual evidence and existing reviewer, preserves bounded early reads and final command, rejects stale command and unchanged rejected evidence. No new tool schema or dependency; prior reviewer routes unchanged.

## Local validation
Same deterministic HTTP fixture against baseline and candidate: repair, persistent_missing, complete, simple, dynamic, stale. Baseline 4 false completions. Candidate 3 repairs, 1 safe failure, 2 unchanged successes, 0 false completions. Simple 3 builder calls and 0 reviews on both. Persistent missing candidate 4 builder + 1 review, rather than 5 + 3 in the intermediate candidate.
Final Go regression: 549 passed test nodes, 285 passed top-level tests, 15 passing packages, 3 explicit offline test entries skipped; one package without tests. Go vet pass, 6 JS tests pass, Windows GUI x64 cross-build pass. First full regression caught two compatibility regressions; corrected routing and reran old and new tests, then full suite.

## Limitations / next
Development candidate only. No new real-model blind Terminal-Bench trial, no Windows/WebView2 real-machine test, no claimed improvement to actual first-pass success rate or billed tokens. Heuristic may misroute, miss shell-created changes, and add reviewer expense on complex repairs. Keep 0.14.1 holdout scores unchanged; WAL remains pending. Next: same candidate and frozen baseline, run new unseen tasks with actual Runtime bridge in local container. Compare binary success and request/token estimates, separately measure new reviewer overhead. Do not tune on holdout hidden checks before freeze.

## Artifact checksums
- `Studio142-dev_Source.zip` SHA-256 `01de9f7eeafff7d074e4251815e591ce0062452d541e240c87adbe7c52c810ee`
- `OpenCode-Studio-Go-0.14.2-dev.exe` SHA-256 `273c10b1865d991fe86129d3ec3e39f98bb6ae95b84bf0588351e94faa56e035`
