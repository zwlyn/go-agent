# Reasonix Studio Windows x64 packaging checkpoint

- User request: package the current source into a usable Windows desktop EXE before further agent changes.
- Product: original Electron Reasonix Studio, not a CLI-only executable or the unvalidated interactive bridge.
- Frozen product source: repository commit 41138eed7f69c4325e7c8f2805afece1f6123f9b; subtree c17d9b38fcae3e463fa8866fe18d535bfb44ffe8.
- Build branch: build/reasonix-windows-x64; workflow commit 81709ffda81365f88ff66d57c2b0b555db2901e2.
- Actual CI run: https://github.com/zwlyn/go-agent/actions/runs/49703458385. At checkpoint: Windows runner started; packaging and installation smoke not yet completed.
- Workflow: .github/workflows/package-reasonix-windows.yml. Go 1.26.11, Node 24, pnpm 10, original locked dependencies, native x64 Electron/NSIS packaging, original installer smoke. No product code changes.
- On verified successful build, publish an unsigned local prerelease with separate EXE, exact source zip and SHA256SUMS.txt. No official upstream signature or release claim.
- Expected tag computed by workflow: reasonix-local-41138eed-windows-49703458385. Do not claim the release or link to an asset until its existence and successful build are confirmed.
- Local isolated container has Go 1.23.2 and Node 22.16.0, cannot resolve github.com; no direct local full build. GitHub Actions does packaging, not agent benchmark scoring.
- Resume: inspect run 49703458385, fix packaging issues if any, verify actual release assets and SHA256, give user direct EXE link. Do not merge workflow before validation. Preserve source and independent research branches.
