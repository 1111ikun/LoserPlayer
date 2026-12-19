#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
D="$PWD"
NDK=${ANDROID_NDK_HOME:-"$ANDROID_HOME/ndk/28.2.13676358"}
bin="$NDK/toolchains/llvm/prebuilt/linux-x86_64/bin"
temp=$(mktemp -d)
trap 'unlink "$temp/ndk"; rmdir "$temp"' EXIT
ln -s "$bin" "$temp/ndk"
export CGO_ENABLED=1 GOMAXPROCS=3
for abi in "$@"; do
  case "$abi" in
    x86_64) cpu=amd64; arch=x86_64;;
    arm64-v8a) cpu=arm64; arch=aarch64;;
    armeabi-v7a) cpu=arm; arch=armv7a; export GOARM=7;;
    *) exit 2;;
  esac
  dest="$D/app/src/main/jniLibs/$abi"
  work="$D/native-cache/$abi"
  mkdir -p "$dest" "$work"
  export CC="$temp/ndk/$arch-linux-android24-clang"
  if [[ "$cpu" == arm ]]; then export CC="$temp/ndk/armv7a-linux-androideabi24-clang"; fi
  if [[ "${BRIDGE_ONLY:-0}" != "1" ]]; then
    echo "Building Go engine for $abi"
    GOOS=android GOARCH=$cpu go -C ../engine build -buildvcs=false -tags=no_tailscale,no_easytier,no_zerotier -trimpath -buildmode=c-shared -ldflags="-s -w -extldflags=-Wl,-soname,liblosernet.so" -o "$work/liblosernet.so" .
    cp "$work/liblosernet.so" "$dest/"
  fi
  if [[ "${GO_ONLY:-0}" == "1" ]]; then continue; fi
  extra=()
  if [[ "$abi" != x86_64 ]]; then
    pkg="libmpv-android-$abi.tar.gz"
    if [[ "$cpu" == arm64 ]]; then
      sha=2114bed01ec202c101cc441aa9349fe7af10d7934bae710729c60564c1b92f82
    else
      sha=eaf8c9e55888fab79f82fef002d4513dc3d0132b3e3c7a478ce55bcde049037b
    fi
    test -f "$work/$pkg" || curl -fLsS --retry 3 "https://github.com/zzzwannasleep/LinPlayer/releases/download/libmpv-android-4/$pkg" -o "$work/$pkg"
    echo "$sha  $work/$pkg" | sha256sum -c -
    tar --no-same-owner --no-same-permissions -xzf "$work/$pkg" -C "$work"
    for lib in "$work"/lib*.so; do
      if [[ "$lib" != */liblosernet.so ]];then "$bin/llvm-strip" --strip-unneeded "$lib" -o "$dest/${lib##*/}"; fi
    done
    extra=(-DHAVE_MPV=1 -lmpv -lavcodec -lEGL -landroid -ldl)
  fi
  "$CC" -std=c11 -Werror -Wall -shared -fPIC -Os -fvisibility=hidden -I"$work" -Wl,-z,max-page-size=16384 -Wl,--no-undefined -Wl,-soname,liblpbridge.so app/src/main/cpp/bridge.c -L"$dest" -llosernet "${extra[@]}" -llog -o "$dest/liblpbridge.so"
  echo "Built $abi"
done
