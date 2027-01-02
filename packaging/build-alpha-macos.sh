#!/bin/sh
set -eu

if [ "$#" -gt 1 ]; then
    echo "Usage: $0 [output-directory]" >&2
    exit 2
fi

if [ "$(uname -s)" != Darwin ] || [ "$(uname -m)" != arm64 ]; then
    echo "Build the macOS alpha in a native Apple Silicon shell." >&2
    exit 1
fi

repo=$(cd "$(dirname "$0")/.." && pwd -P)
version=v0.1.0-alpha.1
minimum_macos=14.0
release="Purrmit-$version-macos-arm64"
archive="$release.zip"
output=${1:-"$repo/dist"}
commit=$(git -C "$repo" rev-parse --verify HEAD)

if ! git -C "$repo" cat-file -e "$commit:packaging/START-HERE.md"; then
    echo "Commit packaging/START-HERE.md before building the alpha from HEAD." >&2
    exit 1
fi

mkdir -p "$output"
output=$(cd "$output" && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/purrmit-build.XXXXXXXX")
publish=
cleanup() {
    rm -rf "$work"
    if [ -n "$publish" ]; then
        rm -rf "$publish"
    fi
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

source="$work/source"
payload="$work/$release"
mkdir "$source" "$payload"
git -C "$repo" archive --format=tar --output="$work/source.tar" "$commit" -- \
    go.mod go.sum cmd internal desktop docs/assets/purrmit.png \
    packaging/START-HERE.md packaging/verify-alpha-macos.sh
tar -xf "$work/source.tar" -C "$source"

export GOOS=darwin GOARCH=arm64 CGO_ENABLED=1 GOWORK=off
export GOMAXPROCS=2 GOFLAGS='-p=2 -buildvcs=false -mod=readonly'
export MACOSX_DEPLOYMENT_TARGET="$minimum_macos"
# Put the deployment target in the flags so cgo caches it with compiled objects.
export CGO_CFLAGS="-O2 -g -mmacosx-version-min=$minimum_macos"
export CGO_CXXFLAGS="$CGO_CFLAGS" CGO_LDFLAGS="$CGO_CFLAGS"

echo "Building $release from $commit."
(
    cd "$source"
    go build -trimpath -o "$payload/purrmit" ./cmd/agent-security
    ./desktop/build-macos.sh
)
codesign --force --sign - "$payload/purrmit"

app="$source/desktop/build/Purrmit.app"
iconset="$work/Purrmit.iconset"
icon_source="$work/Purrmit.png"
mkdir "$iconset" "$app/Contents/Resources"
sips -c 1024 1024 "$source/docs/assets/purrmit.png" --out "$icon_source" >/dev/null
for size in 16 32 128 256 512; do
    sips -Z "$size" "$icon_source" --out "$iconset/icon_${size}x${size}.png" >/dev/null
    sips -Z "$((size * 2))" "$icon_source" --out "$iconset/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$iconset" -o "$app/Contents/Resources/Purrmit.icns"
plutil -insert CFBundleIconFile -string Purrmit.icns "$app/Contents/Info.plist"
plutil -insert LSMinimumSystemVersion -string "$minimum_macos" "$app/Contents/Info.plist"
codesign --force --sign - "$app"

mv "$app" "$payload/"
cp "$source/packaging/START-HERE.md" "$payload/START-HERE.md"
cat > "$payload/VERSION.txt" <<EOF
Version: $version
Commit: $commit
Platform: macOS arm64
Minimum macOS: $minimum_macos
EOF

publish=$(mktemp -d "$output/.purrmit-release.XXXXXXXX")
ditto -c -k --norsrc --noextattr --noacl --keepParent "$payload" "$publish/$archive"
(
    cd "$publish"
    shasum -a 256 "$archive" > "$archive.sha256"
)
"$source/packaging/verify-alpha-macos.sh" "$publish/$archive"
mv -f "$publish/$archive" "$publish/$archive.sha256" "$output/"
printf 'Created %s\nCreated %s\n' "$output/$archive" "$output/$archive.sha256"
