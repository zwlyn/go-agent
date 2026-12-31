# Reasonix rollover Windows preview packaging

- Release source (previously tested): `0f908f38410ac48df8e2ae5537c2edc27575930a`.
- Development checkpoint: `2460c7a5ed141ee1884d7130511926c5be46cbec`, PR #8 draft. Stable main and frozen benchmark are not changed.
- Relevant CI: [52915268916](https://github.com/zwlyn/go-agent/actions/runs/52915268916) success; local frontend 94/94 tests, deterministic ten-rollover provider boundary and task state restoration.
- Build workflow: `.github/workflows/package-reasonix-rollover-windows.yml`, branch `build/reasonix-rollover-windows-x64`. It checks out the exact tested source, reconstructs the product root, archives it, builds the SPA and pinned Go host/driver, creates the unsigned NSIS x64 installer, executes the native install/run/uninstall smoke, checks SHA-256, and only then publishes a GitHub prerelease.
- Preview version 0.0.2-rollover.1. Auto rollover is opt-in; normal mode is suggest. No live Qwen/DeepSeek quality benchmark or signed installer claim.
- Release assets expected: ReasonixStudio-windows-amd64-installer.exe, ReasonixStudio-source-0f908f38.zip, BUILD-INFO.txt, SHA256SUMS.txt. Release tag includes the workflow run ID.
- Status: packaging initiated; no success claim until the build/publish workflow passes.
