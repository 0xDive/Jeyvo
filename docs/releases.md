# GitHub Releases

Each `vMAJOR.MINOR.PATCH` tag publishes **one GitHub Release** containing both FFmpeg
editions of every supported package. The release is named **Jeyvo vX.Y.Z** and is
published only after the Go, frontend, browser E2E and native packaging checks pass.

## CI coverage

Pull requests select checks from the merge-base diff. Documentation changes
only run selection and the required **CI Passed** status. Frontend changes
run JavaScript checks and Chromium tests. Go changes run native tests on
Linux and Windows, the race detector, and macOS cross-compilation or native
tests. Changes to platform packaging exercise that platform. CI changes,
shared tooling, unknown files and unavailable diffs trigger the full suite.

Pushes to main run all native and browser tests for code changes. Packaging
runs for affected platforms. Use **Actions → CI and releases → Run workflow**
for a full check of any branch. Only a **push** of a version tag publishes
a release. The required status rejects failed, cancelled and unexpectedly
skipped jobs.

## Release page

The release description begins with a simple **Download Jeyvo** table. Each platform
has two download columns:

| Platform | With FFmpeg (`bundled`) | Without FFmpeg (`system`) |
| --- | --- | --- |
| Windows x64 | `.exe` installer + portable `.zip` | `.exe` installer + portable `.zip` |
| macOS Intel / Apple Silicon | `.pkg` installer + universal `.app` ZIP | `.pkg` installer + universal `.app` ZIP |
| Linux x64 | AppImage + systemd-user ZIP | AppImage + systemd-user ZIP |
| Linux ARM64 | AppImage + systemd-user ZIP | AppImage + systemd-user ZIP |

The two additional macOS command-line archives (Intel and Apple Silicon) are
available in a collapsible section, **also in both editions**. This makes **20 actual
platform assets** (10 `bundled` and 10 `system`) under the same Git tag, in addition
to GitHub's standard Source code links.

The `bundled` edition contains architecture-matched `ffmpeg` and `ffprobe`
executables and third-party license/source notices. `system` does not contain
these binaries: it uses existing system tools or explicit `JEYVO_FFMPEG` and
`JEYVO_FFPROBE` paths. Recording source streams works without FFmpeg; media
processing requires it.

To include a short introduction and highlights, commit a Markdown file named
`docs/releases/vX.Y.Z.md` before tagging. Only the exact tag's file is included,
immediately below the download table.

The page also displays the 40-character source commit SHA, the app version, the
current platform signing status and **What's Changed**, generated from merged PRs
or the Git history since the previous tag. A full changelog comparison link is
included.

Under **SHA-256**, the description contains a collapsible block with one digest
for **each of the 20 assets**. These hashes are recomputed from the final upload
files, and the release workflow compares them with the description just before
publication. Any missing edition, unexpected asset, damaged archive, missing
bundled tool, or changed checksum blocks the release.

**No additional metadata attachments:** no top-level `SHA256SUMS`, no
`RELEASE-MANIFEST.json`, no `SBOM.spdx.json`. Portable ZIPs still have their
*internal* `SHA256SUMS` to verify file integrity within the package. On public
GitHub repositories, GitHub build provenance attestations are stored separately
by GitHub.

## Where bundled FFmpeg comes from

The release CI automatically fetches FFmpeg and FFprobe **for each architecture**.
Linux amd64/arm64 and macOS Intel/Apple Silicon use FFmpeg 9.0.2 static releases
from [Martin Riedl](https://ffmpeg.martin-riedl.de/) at version-specific URLs.
Windows x64 uses the GPL static FFmpeg-Builds archive from
[BtbN](https://github.com/BtbN/FFmpeg-Builds). The downloader checks the HTTPS
provider's published SHA-256, validates archive entries, and validates executable
architecture before packaging. The workflow runs the downloaded tools on its
native platform and checks that the H.265/libx265 encoder is available. All 20
assets must exist for publication; there is no silent downgrade to `system` if
an FFmpeg download fails.

The Windows provider's `latest` build is mutable; the matching checksum is fetched
from the same vendor release at build time. The Linux and macOS downloads use
version-specific build IDs. See [packaging/ffmpeg/README.md](../packaging/ffmpeg/README.md)
for redistribution obligations and the bundled license texts. **FFmpeg licensing
and rights to redistribute third-party codec libraries must be reviewed before
public publication.** App licenses and third-party codec licenses are distinct.

## AppImage packaging and update mechanism

The Linux release matrix builds native x64 and ARM64 AppImages. `appimagetool`
(**1.9.1**) and its type-2 runtime (**20251108**) are fetched from **versioned**
upstream releases and both SHA-256 values are validated against the GitHub
asset digests. The runtime is passed explicitly to the packaging tool: no
unverified runtime is silently fetched while building.

Jeyvo automatically checks stable releases on startup (after a short delay) and
every eight hours, using the version tag and **the SHA-256 in this release
body**. Users can opt into background downloading. Updates are applied after
explicit confirmation to avoid interrupting captures. Windows Inno Setup,
Linux systemd user installs and AppImage support in-place update. macOS PKG
opens the native Installer and requires OS authorization. Portable ZIPs and
manually extracted `.app` bundles are downloaded for manual replacement.

See [installation.md](installation.md) for the update and rollback steps.

## Verify a downloaded release

On Linux:

```bash
sha256sum Jeyvo-X.Y.Z-linux-amd64-bundled.zip
```

On macOS:

```bash
shasum -a 256 Jeyvo-X.Y.Z-macos-universal-system.zip
```

On Windows PowerShell:

```powershell
(Get-FileHash .\Jeyvo-X.Y.Z-windows-amd64-bundled-Setup.exe -Algorithm SHA256).Hash
```

Compare the result with the **exact filename** in the GitHub Release description.
This detects unexpected file changes but cannot independently prove authorship:
always download from the official Release page. Public repositories may also
support `gh attestation verify <asset> -R 0xDive/jeyvo`.

Windows installers are currently unsigned; macOS apps are signed ad-hoc unless
Apple signing identity secrets are configured. The workflows do **not** perform
Apple notarization automatically, so system security prompts are possible.

## Publish a new version

After committing changes, create and push a new version tag:

```bash
git tag vX.Y.Z
git push origin vX.Y.Z
```

CI checks the tag, builds and tests all editions, verifies 20 packages, generates
release notes with SHA-256 and publishes **one release**. It refuses to overwrite
an existing release. Protect `v*` tags and consider GitHub Immutable Releases
if you require server-side immutability.

To test the release tooling locally (no FFmpeg downloads needed):

```bash
python -m unittest discover -s tests/release -p 'test_*.py'
```

Use `scripts/verify_release.py` and `scripts/release_notes.py` to validate and
describe a real completed build. These tools do not create extra release assets.
