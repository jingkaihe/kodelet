#!/usr/bin/env bash
# Offline release-download checks; never install into the caller's HOME or PATH.
set -euo pipefail

installer="$(cd "$(dirname "$0")/.." && pwd)/install.sh"
trial=$(mktemp -d)
trap 'rm -rf "$trial"' EXIT
tag=v1.2.3

asset_status() {
    case "$scenario:$1" in
        latest:kodelet-command-web-plugin-*) echo 404 ;;
        prior:kodelet-command-ui-*) echo 404 ;;
        legacy:kodelet-command-*|legacy:kodelet-extension-schedule-*|legacy:kodelet-extension-memory-*) echo 404 ;;
        unavailable:kodelet-command-ui-*) echo 503 ;;
        *) echo 200 ;;
    esac
}

gh() {
    case "$1" in
        auth) [[ "$2" = status && "$scenario" != anonymous ]] ;;
        api)
            [ "$scenario" = latest ] || return 1
            echo "$tag"
            ;;
        release)
            [ "$2" = download ] && [ "$3" = "$tag" ] || return 1
            [ "$4 $5" = '--repo github.com/jingkaihe/kodelet' ] || return 1
            [ "$6" = --pattern ] && [ "$8" = --output ] || return 1
            if [ "$scenario" = retry ] && [[ "$7" == kodelet-clipboard-* ]]; then
                echo partial > "$9"
                return 1
            fi
            [ "$(asset_status "$7")" = 200 ] || return 1
            echo "gh:$7" > "$9"
            ;;
        *) return 1 ;;
    esac
}

curl() {
    local url="${!#}"
    [ "$scenario" != latest ] || return 1 # Authenticated latest install needs no curl.
    case "$url" in
        https://api.github.com/*) return 22 ;; # Anonymous API rate limit.
        https://github.com/jingkaihe/kodelet/releases/latest)
            echo "https://github.com/jingkaihe/kodelet/releases/tag/$tag"
            ;;
        https://github.com/jingkaihe/kodelet/releases/download/"$tag"/*)
            [ "$4" = -o ] || return 1
            # Even an HTTP error can leave a body at the download path.
            echo "curl:${url##*/}" > "$5"
            asset_status "${url##*/}"
            ;;
        *) return 1 ;;
    esac
}

# Keep the installer's optional system symlinks in the temporary directory.
ln() { command ln -sf "$2" "$HOME/${3##*/}"; }

run_installer() (
    export HOME="$home" TMPDIR="$home" KODELET_INSTALL_DIR="$home/prefix" KODELET_VERSION=latest
    case "$scenario" in
        retry|prior|legacy|unavailable) KODELET_VERSION="${tag#v}" ;;
    esac
    # shellcheck source=install.sh
    source "$installer" --binary
)

for scenario in latest retry anonymous prior legacy; do
    home="$trial/$scenario"
    mkdir -p "$home/prefix/bin"
    echo keep > "$home/prefix/bin/kodelet-command-custom"
    run_installer
    [ "$(cat "$home/prefix/bin/kodelet-command-custom")" = keep ]
    case "$scenario" in
        prior) companion=kodelet-command-web-plugin ;;
        legacy) companion="" ;;
        *) companion=kodelet-command-ui ;;
    esac
    for binary in kodelet kodelet-command-ui kodelet-command-web-plugin kodelet-extension-mcp kodelet-extension-schedule kodelet-extension-memory kodelet-clipboard; do
        path="$home/prefix/bin/$binary"
        if [[ "$binary" = kodelet-command-* && "$binary" != "$companion" ]] ||
            [[ "$scenario" = legacy && ( "$binary" = kodelet-extension-schedule || "$binary" = kodelet-extension-memory ) ]]; then
            if [[ -e "$path" || -L "$path" ]]; then
                echo "$scenario: unexpectedly installed $binary" >&2
                exit 1
            fi
            continue
        fi
        transport=gh
        if [[ "$scenario" = anonymous || ( "$scenario" = retry && "$binary" = kodelet-clipboard ) ]]; then
            transport=curl
        fi
        if [[ ! -x "$path" || "$(cat "$path")" != "$transport:$binary-"* ]]; then
            echo "$scenario: expected executable $binary from $transport" >&2
            exit 1
        fi
    done
done

# A server error is not evidence that the release predates the rename.
scenario=unavailable
home="$trial/$scenario"
mkdir -p "$home"
if run_installer > "$home/log" 2>&1; then
    echo "Expected the UI download to fail" >&2
    exit 1
fi
grep -q 'Failed to download kodelet-command-ui (HTTP 503)' "$home/log"
[ ! -e "$home/prefix/bin/kodelet" ]
