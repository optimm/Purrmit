#!/bin/sh
set -eu

fail() {
    echo "$*" >&2
    exit 1
}

if [ "$#" -gt 1 ]; then
    echo "Usage: $0 [path-to-zip]" >&2
    exit 2
fi

if [ "$(uname -s)" != Darwin ] || [ "$(uname -m)" != arm64 ]; then
    fail "Verify the macOS alpha in a native Apple Silicon shell."
fi

repo=$(cd "$(dirname "$0")/.." && pwd -P)
version=v0.1.0-alpha.1
minimum_macos=14.0
release="Purrmit-$version-macos-arm64"
archive=${1:-"$repo/dist/$release.zip"}
archive_dir=$(cd "$(dirname "$archive")" && pwd -P)
archive_name=$(basename "$archive")
archive="$archive_dir/$archive_name"

[ -f "$archive" ] || fail "Missing archive: $archive"
[ -f "$archive.sha256" ] || fail "Missing checksum: $archive.sha256"
actual_checksum=$(cd "$archive_dir" && shasum -a 256 -- "$archive_name")
[ "$(cat "$archive.sha256")" = "$actual_checksum" ] || fail "SHA-256 mismatch for $archive"

work=$(mktemp -d "${TMPDIR:-/tmp}/purrmit-verify.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM

mkdir "$work/unpacked" "$work/home" "$work/cwd" "$work/tmp"
ditto -x -k --norsrc --noextattr --noacl "$archive" "$work/unpacked"

payload="$work/unpacked/$release"
app="$payload/Purrmit.app"
cli="$payload/purrmit"
app_binary="$app/Contents/MacOS/agent-security-desktop"
[ -d "$app" ] && [ -x "$app_binary" ] && [ -x "$cli" ] || fail "Missing app or CLI in the ZIP."
[ -s "$payload/START-HERE.md" ] || fail "Missing START-HERE.md in the ZIP."
[ -s "$app/Contents/Resources/Purrmit.icns" ] || fail "Missing the app icon."
[ "$(plutil -extract LSMinimumSystemVersion raw "$app/Contents/Info.plist")" = "$minimum_macos" ] \
    || fail "Incorrect minimum macOS version in the app plist."
expected_files=$(printf 'Purrmit.app\nSTART-HERE.md\nVERSION.txt\npurrmit')
[ "$(ls -A1 "$payload" | LC_ALL=C sort)" = "$expected_files" ] || fail "Unexpected files in the release folder."
[ "$(ls -A1 "$work/unpacked")" = "$release" ] || fail "Unexpected files at the root of the ZIP."

metadata="$payload/VERSION.txt"
grep -Fxq "Version: $version" "$metadata" || fail "Incorrect release version."
grep -Eq '^Commit: ([0-9a-f]{40}|[0-9a-f]{64})$' "$metadata" || fail "Missing source commit."
grep -Fxq 'Platform: macOS arm64' "$metadata" || fail "Incorrect release platform."
grep -Fxq "Minimum macOS: $minimum_macos" "$metadata" || fail "Incorrect release deployment target."

for binary in "$cli" "$app_binary"; do
    [ "$(lipo -archs "$binary")" = arm64 ] || fail "Expected an arm64 executable: $binary"
    build_info=$(vtool -show-build "$binary")
    [ "$(printf '%s\n' "$build_info" | awk '$1 == "minos" { print $2 }')" = "$minimum_macos" ] \
        || fail "Unexpected macOS deployment target: $binary"
done
for signed in "$cli" "$app"; do
    codesign --verify --strict --verbose=2 "$signed"
    signature=$(codesign -dv "$signed" 2>&1)
    printf '%s\n' "$signature" | grep -Fxq 'Signature=adhoc' || fail "Expected an ad-hoc signature: $signed"
done

isolated_cli() (
    cd "$work/cwd"
    env -i PATH=/usr/bin:/bin HOME="$work/home" CFFIXED_USER_HOME="$work/home" \
        XDG_CONFIG_HOME="$work/home/config" XDG_DATA_HOME="$work/home/data" \
        XDG_STATE_HOME="$work/home/state" XDG_CACHE_HOME="$work/home/cache" \
        TMPDIR="$work/tmp/" "$cli" "$@"
)

[ "$(isolated_cli --version)" = "Purrmit $version" ] || fail "Incorrect CLI version."
isolated_cli demo > "$work/demo.txt"
grep -q '^Receipt for ' "$work/demo.txt" || fail "The offline demo did not produce a receipt."
grep -Fq 'denied (root grant revoked)' "$work/demo.txt" || fail "The demo did not exercise revocation."
grep -Fxq 'Shared usage 3 of 6 upstream requests' "$work/demo.txt" || fail "Unexpected demo request usage."
isolated_cli demo --db "$work/demo.sqlite" > "$work/persistent-demo.txt"
[ -s "$work/demo.sqlite" ] || fail "The demo did not write its SQLite ledger."
cmp "$work/demo.txt" "$work/persistent-demo.txt"
[ -z "$(find "$work/home" "$work/cwd" "$work/tmp" -mindepth 1 -print)" ] \
    || fail "The offline demo wrote to its isolated profile or working directory."

echo "Verified SHA-256, app and CLI signatures, arm64 deployment targets, CLI version, and offline demos."
