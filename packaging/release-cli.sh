#!/bin/sh
set -eu

if [ "$#" -ne 4 ]; then
    echo "Usage: $0 VERSION GOOS GOARCH OUTPUT_DIRECTORY" >&2
    exit 2
fi

version=$1
os=$2
arch=$3
mkdir -p "$4"
output=$(cd "$4" && pwd -P)
cd "$(dirname "$0")/.."

if [ "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" != "$os/$arch" ]; then
    echo "Build $os/$arch on a matching native runner." >&2
    exit 1
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/purrmit-cli.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
export GOOS="$os" GOARCH="$arch" CGO_ENABLED=1
if [ "$os" = darwin ]; then
    export MACOSX_DEPLOYMENT_TARGET=14.0
    export CGO_CFLAGS="-O2 -g -mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"
    export CGO_LDFLAGS="$CGO_CFLAGS"
fi

go build -mod=readonly -trimpath -o "$work/purrmit" ./cmd/purrmit
if [ "$os" = darwin ]; then
    codesign --force --sign - "$work/purrmit"
    codesign --verify --strict "$work/purrmit"
fi

archive="$output/purrmit_${version}_${os}_${arch}.tar.gz"
tar -czf "$archive" -C "$work" purrmit
mkdir "$work/unpacked"
tar -xzf "$archive" -C "$work/unpacked"
cli="$work/unpacked/purrmit"
test "$("$cli" --version)" = "Purrmit v$version"
"$cli" demo --db "$work/demo.db" > "$work/demo.txt"
test -s "$work/demo.db"
grep -q '^Receipt for ' "$work/demo.txt"
