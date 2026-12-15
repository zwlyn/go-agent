# OpenCode Studio 0.14.0 — Acceptance Coverage Engine

## Scope and decisions

Based on 0.13.9. No new external dependencies or tool APIs. Extend the existing completion gate / independent model review rather than introducing a second runtime. Explicit multi-item user-authored defect or acceptance headings trigger coverage in writable goal/planned/verify tasks; ordinary mode and other goal tasks retain existing completion behavior. Recognized headings are a deliberately bounded Chinese/English heuristic, not exhaustive language understanding. The review must cite actual successful foreground verification after the last possible mutation and map each immutable criterion to an evidence ID and explanation. Missing or duplicate rows, invalid references, missing coverage and stale commands block success. Maximum three review attempts. Other user constraints are included in review. A model review is not a semantic proof; the final anchor and supporting evidence are bounded and can require rerunning an aggregate test. No new permissions are granted. The additional review requests are outside the existing builder MaxRounds counter (as in the pre-existing verify mode), subject to the review cap and task cancellation/time budget. Do not use command-oriented coverage for tasks that prohibit commands; the existing permission policy remains binding. No claim of broad performance gain.

## Controlled independent fixture (7 scenarios)

Same `coverage140_runtime_test.go` copied into unmodified 0.13.9 and 0.14.0. Actual file writes and Python assertions under real Runtime; deterministic local HTTP replies, independent artifact oracle. Old runtime behavior agrees with the intended task outcome in two scenarios (complete/simple); five false completions. Old regression suite reports 1/7 test pass because the complete scenario also requires a new review call. New suite: all seven cases pass, including repair, persistent_missing, forged_id, omitted_item, stale_command, complete, simple. Repair scenario: 4 builder + 2 review requests, actual two files correct. Simple case: 2 builder, 0 review calls. Parser and fresh command anchor unit tests pass. First candidate run failed because finalization still checked only the previous verify-mode branch; fixed and rerun.

## Terminal-Bench 4.1.0 session-window-debug

Replayed the same six 0.13.9 decisions through a clean 0.14.0 runtime on the original fixture, without reading hidden tests during repair. New review (manually supplied by the current conversation) rejected the compile-only final command and missing coverage of source idleness/retraction. Three added C3 smoke assertions failed on the previous patch. The builder separated logical inactivity and event-time watermarks, then reran the comprehensive behavioral smoke successfully. The second review passed and the process exited successfully. Original verifier ran after Runtime completion, with the same path/private_paths adaptation and actual Harbor RewardKit worker as before, unchanged assertion logic. 9/9 assertions passed (8.87s, exit 0); read-only files unchanged. Previous 8/9, binary reward 0. New binary reward 1. This is a known-failure replay and targeted regression, not a fresh blind test, actual independent model API or official container score. No comparable cross-harness claim.

| Metric | 0.13.9 | 0.14.0 |
|---|---:|---:|
| Total model bridge requests | 6 | 11 |
| Review requests | 0 | 2 |
| Tool calls | 19 | 24 |
| Estimated input tokens | 74,846 | 162,671 |
| Verifier | 8/9 | 9/9 |

The increased cost is observed and not an improvement in throughput. Bridge wait time cannot compare inference latency (first six responses replayed). Remaining risk: reviewer may still misunderstand tests or miss implicit requirements; bounded evidence can omit older context. The parser does not infer arbitrary unstructured requirements, and an aggregate command is deliberately conservative. Protected file integrity in this trial comes from independent fixture checks; the review itself is not an OS sandbox. No real Qwen or separate GPT API evaluation, no Windows GUI run, no full race suite.

## Final validation

- `go test -json -count=1 -timeout 150s ./...`: exit 0, 532 passing nodes (278 top-level), 15 packages with passing tests; 2 fixture-gated offline tests skipped, of which the Terminal-Bench replay was separately executed and passed. CLI package has no tests. 36 existing Harness audit leaf scenarios passed.
- `go test -race -run '^(TestCoverage140Runtime|TestCoverage140Parsing|TestCoverage140FreshAnchor|TestVerificationRealCommandAndReview)$'`: exit 0. Scope only these tests.
- `go vet ./...`: exit 0; `node --test tests/*.test.js`: 6/6, exit 0.
- `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags='-s -w -H windowsgui'`: exit 0; PE32+ GUI executable. Not a Windows real-machine test.
- Raw Go logs in docs/benchmark-0.14.0, complete 11-round bridge and independent verifier logs in Studio140_TB41_Session_Traces.zip. Original baseline raw records in Studio139_TB41_Session_Result.json / Traces.zip.

## Next decision

Use another unexposed Terminal-Bench task to assess generalization and measure false blocks/cost. Do not count this repaired task as a new independent sample. Keep goal completion light for simple tasks; evaluate a less costly review strategy on the same model and budget before changing defaults.
