#!/usr/bin/env bash

# Sign and notarize the macOS audio helper. GoReleaser does this for the Go
# binaries, but it does not build the helper.

set -euo pipefail

if [[ "$#" -ne 1 ]]; then
  echo "usage: $0 <kodelet-audio binary>" >&2
  exit 2
fi

BINARY="$1"
SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"
REPO_ROOT="$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd -P)"

if [[ -z "${MACOS_SIGN_P12:-}" ]]; then
  echo "MACOS_SIGN_P12 is not set; skipping signing of $BINARY"
  exit 0
fi

: "${MACOS_SIGN_PASSWORD:?is required}"
: "${MACOS_NOTARY_KEY:?is required}"
: "${MACOS_NOTARY_KEY_ID:?is required}"
: "${MACOS_NOTARY_ISSUER_ID:?is required}"

umask 077
WORK_DIR="$(mktemp -d)"
KEYCHAIN="$WORK_DIR/signing.keychain-db"
KEYCHAIN_PASSWORD="$(openssl rand -hex 24)"

ORIGINAL_KEYCHAINS=()
while IFS= read -r keychain; do
  ORIGINAL_KEYCHAINS+=("$keychain")
done < <(security list-keychains -d user | sed -e 's/^[[:space:]]*"//' -e 's/"$//')

cleanup() {
  security list-keychains -d user -s ${ORIGINAL_KEYCHAINS[@]+"${ORIGINAL_KEYCHAINS[@]}"} || true
  security delete-keychain "$KEYCHAIN" >/dev/null 2>&1 || true
  rm -rf "$WORK_DIR"
}

trap cleanup EXIT

printf '%s' "$MACOS_SIGN_P12" | base64 --decode > "$WORK_DIR/certificate.p12"
printf '%s' "$MACOS_NOTARY_KEY" | base64 --decode > "$WORK_DIR/notary.p8"

security create-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN"
security set-keychain-settings -lut 3600 "$KEYCHAIN"
security unlock-keychain -p "$KEYCHAIN_PASSWORD" "$KEYCHAIN"
security import "$WORK_DIR/certificate.p12" -k "$KEYCHAIN" -P "$MACOS_SIGN_PASSWORD" -T /usr/bin/codesign
security set-key-partition-list -S apple-tool:,apple: -s -k "$KEYCHAIN_PASSWORD" "$KEYCHAIN" >/dev/null
# codesign only finds identities in keychains on the search list.
security list-keychains -d user -s "$KEYCHAIN" ${ORIGINAL_KEYCHAINS[@]+"${ORIGINAL_KEYCHAINS[@]}"}

IDENTITY="$(security find-identity -p codesigning "$KEYCHAIN" |
  awk '/Developer ID Application/ && !found { print $2; found = 1 }')"
if [[ -z "$IDENTITY" ]]; then
  echo "MACOS_SIGN_P12 does not contain a Developer ID Application certificate and private key" >&2
  exit 1
fi

codesign --force --timestamp --options runtime \
  --identifier com.kodelet.audio \
  --entitlements "$REPO_ROOT/packaging/macos/kodelet-audio.entitlements" \
  --keychain "$KEYCHAIN" --sign "$IDENTITY" "$BINARY"
codesign --verify --strict --verbose=2 "$BINARY"
# The hardened runtime can stop the helper loading Homebrew's libraries.
"$BINARY" --version

NOTARY_CREDENTIALS=(
  --key "$WORK_DIR/notary.p8"
  --key-id "$MACOS_NOTARY_KEY_ID"
  --issuer "$MACOS_NOTARY_ISSUER_ID"
)

ditto -c -k --keepParent "$BINARY" "$WORK_DIR/kodelet-audio.zip"
SUBMISSION_ID="$(xcrun notarytool submit "$WORK_DIR/kodelet-audio.zip" \
  "${NOTARY_CREDENTIALS[@]}" --output-format json | jq -er '.id')"
echo "Submitted $BINARY for notarization: $SUBMISSION_ID"

xcrun notarytool wait "$SUBMISSION_ID" "${NOTARY_CREDENTIALS[@]}" --timeout 10m || true
STATUS="$(xcrun notarytool info "$SUBMISSION_ID" \
  "${NOTARY_CREDENTIALS[@]}" --output-format json | jq -er '.status')"

case "$STATUS" in
  Accepted)
    echo "Notarized $BINARY"
    ;;
  "In Progress")
    # Match GoReleaser: Apple can still approve the binary after publication.
    echo "Notarization of $BINARY is still in progress; continuing" >&2
    ;;
  *)
    echo "Notarization of $BINARY failed: $STATUS" >&2
    xcrun notarytool log "$SUBMISSION_ID" "${NOTARY_CREDENTIALS[@]}" >&2 || true
    exit 1
    ;;
esac
