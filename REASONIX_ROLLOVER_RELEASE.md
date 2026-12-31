# Reasonix rollover Windows preview packaging

- Release source (previously tested): `0f908f38410ac48df8e2ae5537c2edc27575930a`.
- Development checkpoint: `2460c7a5ed141ee1884d7130511926c5be46cbec`, PR #8 draft. Stable main and frozen benchmark are not changed.
- Relevant CI: [52915268916](https://github.com/zwlyn/go-agent/actions/runs/52915268916) success; local frontend 94/94 tests, deterministic ten-rollover provider boundary and task state restoration.
- Build workflow: `.github/workflows/package-reasonix-rollover-windows.yml`, branch `build/reasonix-rollover-windows-x64`. It checks out the exact tested source, reconstructs the product root, archives it, builds the SPA and pinned Go host/driver, creates the unsigned NSIS x64 installer, executes the native install/run/uninstall smoke, checks SHA-256, and only then publishes a GitHub prerelease.
- Preview version 0.0.2-rollover.1. Auto rollover is opt-in; normal mode is suggest. No live Qwen/DeepSeek quality benchmark or signed installer claim.
- Release assets expected: ReasonixStudio-windows-amd64-installer.exe, ReasonixStudio-source-0f908f38.zip, BUILD-INFO.txt, SHA256SUMS.txt. Release tag includes the workflow run ID.
- Status: packaging initiated; no success claim until the build/publish workflow passes.

## Completed release (2026-12-31)

- Build/publish workflow commit: `e3562ed5d0bbb1c714043823fc6d6b4e5b255422`; [run 52915998110](https://github.com/zwlyn/go-agent/actions/runs/52915998110) concluded **success**.
- Build job 163824549663: pinned source checked out, SPA and Go host/driver built, unsigned NSIS x64 installer generated, native install/architecture/kernel launch/uninstall smoke passed (388 installed files).
- Publish job 163826838842: SHA-256 verification **OK** for installer, source and BUILD-INFO. gh release create returned:
  https://github.com/zwlyn/go-agent/releases/tag/reasonix-rollover-0f908f38-windows-52915998110
- Persistent checksum and provenance assets: SHA256SUMS.txt and BUILD-INFO.txt on the release. Actions artifact 18309288362 ZIP size 177133573 bytes, artifact SHA-256 09833facdad99bb12b3ed70a76975692850d5ab5b43ba756bebc73e3dc621f5e. The artifact digest covers the whole Actions ZIP, not just the installer.
- Release is a prerelease on source commit `0f908f38410ac48df8e2ae5537c2edc27575930a`; no main merge. Real-model quality comparison and full Windows UI interaction remain untested.
