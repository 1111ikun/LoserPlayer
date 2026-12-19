#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
sdk=${1:-iphoneos}
bash build-engine.sh "$sdk"
xcodegen generate
destination="generic/platform=iOS"
arch=arm64
signing=(CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO)
if [[ $sdk = iphonesimulator ]]; then
  destination="generic/platform=iOS Simulator"
  arch=$(uname -m)
  # Xcode embeds the simulated app identifier for Keychain access during linking.
  signing=(CODE_SIGNING_ALLOWED=YES CODE_SIGN_IDENTITY=-)
fi
xcodebuild -project LoserPlayer.xcodeproj -scheme LoserPlayer -configuration Release \
  -sdk "$sdk" -destination "$destination" -derivedDataPath "$PWD/build/DerivedData" \
  "${signing[@]}" ARCHS="$arch" ONLY_ACTIVE_ARCH=YES build
product="build/DerivedData/Build/Products/Release-$sdk/LoserPlayer.app"
test -x "$product/LoserPlayer"
if [[ $sdk = iphoneos ]]; then
  out="$(mktemp -d)"
  trap 'rm -rf "$out"' EXIT
  mkdir "$out/Payload"
  ditto "$product" "$out/Payload/LoserPlayer.app"
  ditto -c -k --keepParent "$out/Payload" build/LoserPlayer-iphone-unsigned.ipa
fi
