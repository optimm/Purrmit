#!/bin/sh
set -eu

if [ "$(uname -s)" != Darwin ]; then
    echo "Build the macOS desktop app on macOS." >&2
    exit 1
fi

cd "$(dirname "$0")"
npm --prefix frontend ci
npm --prefix frontend run build

app="$PWD/build/Agent Security.app"
mkdir -p "$app/Contents/MacOS"
cp Info.plist "$app/Contents/Info.plist"

export GOMAXPROCS=${GOMAXPROCS:-2}
export GOPROXY=${GOPROXY:-https://proxy.golang.org}
CGO_ENABLED=1 go build -trimpath -tags desktop,production -o "$app/Contents/MacOS/agent-security-desktop" .
codesign --force --sign - "$app"
codesign --verify --strict "$app"
echo "$app"
