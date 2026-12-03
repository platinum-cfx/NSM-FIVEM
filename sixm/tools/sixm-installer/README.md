# SIXM Windows client packaging

This directory contains a packaging-only SFX installer and safe staging tools. The client itself must be built from the SIXM source tree on a Windows runner; this process never downloads an NSM/FiveM client release or patches built executables, DLLs, UI code, or authentication behavior.

## Automated build

On this PR branch, the root `Build & Package NSM v0.7.8 Candidate Release` workflow or the root `P2 stock build` dispatch (`product=sixm-client`) invokes this reusable workflow. It builds SIXM from the `sixm/` tree, runs packaging tests, stages `caches/fivereborn`, builds this directory's Windows bootstrapper, and uploads `SIXM.exe` plus `SIXM-client-v0.8.0-candidate.zip` as a seven-day Actions artifact. A least-privilege follow-up job also appends those two files to the existing `nsm-v0.8.0-candidate` GitHub prerelease. It never creates a release or uses `--clobber`; if either filename already exists, it fails rather than replacing it. The `/download` website fallback points to the SIXM-named `SIXM.exe` asset on that same release. Other refs only produce the Actions artifact.

The `p2-build` and `validate-client-package` workflows under `sixm/.github/workflows` are retained for a standalone SIXM repository. GitHub does not execute workflow files nested below the repository root; use the root-level SIXM workflow while SIXM remains a subdirectory.

## Manual packaging

After a successful Windows client source build has produced `caches/fivereborn`:

```powershell
$artifactDir = Join-Path $env:TEMP 'sixm-client'
New-Item -ItemType Directory -Force -Path $artifactDir | Out-Null

python tools/sixm-installer/prepare_client_archive.py `
  --client-root caches/fivereborn `
  --output (Join-Path $artifactDir 'SIXM-client-staged.zip')

python tools/sixm-installer/gen_syso.py
Push-Location tools/sixm-installer
go test ./...
go vet ./...
go build -trimpath -ldflags '-s -w -H=windowsgui' `
  -o (Join-Path $artifactDir 'SIXM-Bootstrapper.exe') .
Pop-Location

python tools/sixm-installer/build_client_artifact.py `
  --base-zip (Join-Path $artifactDir 'SIXM-client-staged.zip') `
  --bootstrapper (Join-Path $artifactDir 'SIXM-Bootstrapper.exe') `
  --output-zip (Join-Path $artifactDir 'SIXM-client-v0.8.0-candidate.zip') `
  --output-exe (Join-Path $artifactDir 'SIXM.exe') `
  --build-id sixm-0.8.0
```

`prepare_client_archive.py` rejects symlinks and unsafe Windows paths, omits local logs and test helpers, and specifically excludes `citizen/ros/ros.key` (which is tracked in this checkout) along with other signing-key files. It renames only the staged `CitizenFX.exe` launcher filename to `SIXM.exe` and validates required files and nested UI ZIP CRCs. The packager independently rejects that private ROS key, NSM product executables/installers/archives, SIXM server artifacts, and the SIXM masterlist executable; it requires the SIXM launcher/runtime members, checks PE headers and the SIXM launcher product string, writes a deterministic archive, and creates a 48-byte `SIXMSFX01` trailer (`<QQ23s9s`) understood by `main_windows.go`.

The installer validates every embedded member before extraction, rejects traversal/symlink/case-collision paths, and ensures existing install paths are not symlinks. The runtime remains in the source build's normal `citizen/` directory. The prior `AxiomFX/` package name is only recognized for migration of an older installed client.

## Tests

Run portable packaging tests:

```sh
python3 -m unittest discover -s tools/sixm-installer -p 'test_*.py' -v
(cd tools/sixm-installer && go test ./... && go vet ./...)
```

The Windows installer build and actual client startup still require a Windows runner and a real SIXM client cache. Do not publish a release until both are exercised and the resulting SIXM release assets are verified.
