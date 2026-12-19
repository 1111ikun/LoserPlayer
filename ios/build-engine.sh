#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
sdk=${1:-iphoneos}
arch=arm64
case "$sdk" in
  iphoneos) triple=arm64-apple-ios16.0 ;;
  iphonesimulator)
    arch=$(uname -m)
    triple="$arch-apple-ios16.0-simulator"
    ;;
  *) echo "Unsupported SDK" >&2; exit 1 ;;
esac
mkdir -p "build/$sdk" build/SubtitleFonts
cp ../ui/wqy-zenhei.ttc build/SubtitleFonts/
out="$PWD/build/$sdk/libloser.a"
export GOOS=ios GOARCH=arm64 CGO_ENABLED=1
if [[ $arch = x86_64 ]]; then export GOARCH=amd64; fi
export CC="$(xcrun --sdk "$sdk" -f clang)"
export CXX="$(xcrun --sdk "$sdk" -f clang++)"
export SDKROOT="$(xcrun --sdk "$sdk" --show-sdk-path)"
export CGO_CFLAGS="-target $triple -isysroot $SDKROOT -Os"
export CGO_CXXFLAGS="$CGO_CFLAGS"
export CGO_LDFLAGS="-target $triple -isysroot $SDKROOT"
go -C ../engine build -tags=no_tailscale,no_easytier,no_zerotier -buildvcs=false -trimpath -buildmode=c-archive -ldflags="-s -w" -o "$out" .
test -s "$out"
test -s "build/$sdk/libloser.h"
