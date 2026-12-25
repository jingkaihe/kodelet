# Scripts Directory

This directory contains automation scripts for building and releasing Kodelet.

## Scripts

### `extract-release-notes.sh`

Extracts the top release notes from `RELEASE.md` for use in GitHub releases.

**Usage:**
```bash
./scripts/extract-release-notes.sh
```

**Output:** The content between the first `##` heading and the second `##` heading in `RELEASE.md`, with leading/trailing empty lines removed.

**Used by:** The `github-release` mise task to automatically include release notes in GitHub releases.

### `run-github-release.sh`

Extracts the top `RELEASE.md` entry into a temporary file and passes it to GoReleaser via `--release-notes`.

**Usage:**
```bash
./scripts/run-github-release.sh
```

### `sign-macos-audio.sh`

Signs and notarizes `kodelet-audio` in the release workflow; GoReleaser does the same for the Go binaries.

**Usage:**
```bash
./scripts/sign-macos-audio.sh bin/kodelet-audio-darwin-arm64
```

Both use the `MACOS_SIGN_P12`, `MACOS_SIGN_PASSWORD`, `MACOS_NOTARY_KEY`, `MACOS_NOTARY_KEY_ID`, and `MACOS_NOTARY_ISSUER_ID` secrets, with the `.p12` and `.p8` files base64-encoded. Signing is skipped without `MACOS_SIGN_P12`.

## Usage in mise Tasks

- `mise run github-release` - Uses `run-github-release.sh` to publish GitHub releases with proper release notes from `RELEASE.md`
