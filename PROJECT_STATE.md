# Studio conversation search

Branch `fix/studio-palette-history` from main `22a6e2763d1c61a4a01fcce41cb0cb039857585f`.
Reasonix root `DeepSeek-Reasonix-studio/DeepSeek-Reasonix-studio`. The frozen benchmark source at
`41138eed7f69c4325e7c8f2805afece1f6123f9b` (product tree `c17d9b38fcae3e463fa8866fe18d535bfb44ffe8`),
benchmark ledgers and frozen Windows packaging job are unchanged.

## Implementation and limits

Ctrl+K and its sessions scope merge the focused pane's loaded user and reply text with local indexed history and the existing tree.
The current pane works before indexing. The shared history hook waits 300 ms and requires two characters.
One preview per host and path, up to 20 indexed sessions per search. Other remote conversations remain title-only.
Opening a passage uses the existing paged transcript finder. It anchors by live row ID or original message index and role.
The index ranks tokens while the finder uses literal text. A non-contiguous match may have no exact highlight.
No new model calls, data stores or benchmark runs. Candidate packaging is separate from the frozen build.

## Verification on Linux

From desktop/frontend-next with Node 24 and pnpm 10:
- pnpm install --frozen-lockfile and pnpm build passed (TypeScript and production bundling).
- pnpm exec vitest run src/ui/palette-landing src/ui/Palette src/ui/ContentMatches src/ui/ConversationSearch src/ui/find src/ui/railsearch src/ui/files-navigation src/ui/feedback-entry src/ui/sidebaropen src/ui/useOpenPane src/state/history_pages src/state/restore src/state/find src/ui/Sidebar src/ui/RecentSessions src/ui/history src/ui/Transcript src/state/session.test.ts src/i18n/i18n.test.ts --maxWorkers=4 --testTimeout=25000 passed 264 tests in 36 files.
- Reproduction tests live in Palette.history.interaction.test.tsx, palette-landing.interaction.test.tsx and ConversationSearch.interaction.test.tsx. Missing results, landing and delayed pane handoff were seen failing before their fixes.

From the Reasonix root with Go 1.26.11:
- gofmt -l . returned no paths. go vet ./..., make lint and make check passed.
- go test ./internal/state/history/ ./internal/state/historycatalog/ ./internal/base/retrieval/ -count=1 passed.
- go test ./internal/state/history -run TestSearchSessions -count=3 passed with an indexed Chinese Markdown table and a checked assistant message index.
- go test ./internal/state/history ./internal/frontend/serve -run 'Search|History' passed.
- go test ./internal/tools/builtin/ ./internal/assembly/boot/ did not pass. TestGrepSandboxUnavailableRootDoesNotSearchHome failed in both tmpfs and session-temp on Linux. The same failure was reproduced with go test ./internal/tools/builtin/ -run '^TestGrepSandboxUnavailableRootDoesNotSearchHome$' -count=1 against an untouched git archive of the main product tree. The external folder search returned an empty result with no error instead of rejecting an unavailable root. No test or sandbox guard was relaxed.

The local boot suite also reported nine failures, including Unix socket permission errors, write controls and egress checks. These do not establish a product regression or a pass. Recheck on an independent runner. The dedicated history packages and all selected Studio tests passed.

## Next verification

Keep the change off main until the outstanding repository checks pass. Re-run the two Go packages on a Linux runner with working bubblewrap isolation. Smoke-test Ctrl+K in a Windows candidate using a fresh reply containing a table, a previously closed session and a reused pane. Build the candidate from the PR tree separately from the frozen baseline.
