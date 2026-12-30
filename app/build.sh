#!/bin/bash
# Builds dist/herdctrl-<version>.dmg for Apple and Intel Macs. With "app", it makes dist/herdctrl.app instead.
# HERDCTRL_SIGN      a "Developer ID Application" identity. Without it the app is signed only for this Mac.
# HERDCTRL_NOTARY_KEY     an App Store Connect key file, AuthKey_<key id>.p8
# HERDCTRL_NOTARY_ISSUER  the issuer ID above the list of keys in App Store Connect
# With all three, other people can open the app without a warning.
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(cat app/VERSION)
. scripts/site.sh
rm -rf ./dist/herdctrl.app ./dist/tmp
mkdir -p dist/herdctrl.app/Contents/{MacOS,Helpers,Resources} dist/tmp/disk

jobs=()
for arch in arm64:arm64 amd64:x86_64; do
  CGO_ENABLED=0 GOOS=darwin GOARCH=${arch%:*} go build -trimpath -ldflags "$flags" -o "dist/tmp/herdctrl-${arch#*:}" ./cmd/herdctrl & jobs+=($!)
  swiftc -O -swift-version 5 -parse-as-library -target "${arch#*:}-apple-macos13" app/*.swift -o "dist/tmp/app-${arch#*:}" & jobs+=($!)
done
for job in "${jobs[@]}"; do wait "$job"; done
lipo -create dist/tmp/herdctrl-arm64 dist/tmp/herdctrl-x86_64 -output dist/herdctrl.app/Contents/Helpers/herdctrl
lipo -create dist/tmp/app-arm64 dist/tmp/app-x86_64 -output dist/herdctrl.app/Contents/MacOS/herdctrl
mkdir dist/tmp/herdctrl.iconset
for size in 16 32 128 256 512; do # The small ones have fewer lines.
  for scale in 1 2; do
    pixels=$((size * scale)); art=icon; [ $pixels -le 64 ] && art=icon-small
    name=icon_${size}x$size; [ $scale = 2 ] && name+=@2x
    sips -z $pixels $pixels "app/art/$art.png" --out "dist/tmp/herdctrl.iconset/$name.png" >/dev/null
  done
done
iconutil -c icns dist/tmp/herdctrl.iconset -o dist/herdctrl.app/Contents/Resources/herdctrl.icns

cat > dist/herdctrl.app/Contents/Info.plist <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>dev.herdctrl.app</string>
<key>CFBundleName</key><string>herdctrl</string>
<key>CFBundleExecutable</key><string>herdctrl</string>
<key>CFBundleIconFile</key><string>herdctrl</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>$version</string>
<key>CFBundleVersion</key><string>$version</string>
<key>LSMinimumSystemVersion</key><string>13.0</string>
<key>LSUIElement</key><true/>
<key>CFBundleURLTypes</key><array><dict><key>CFBundleURLName</key><string>herdctrl invitation</string><key>CFBundleURLSchemes</key><array><string>herdctrl</string></array></dict></array>
<key>NSAppTransportSecurity</key><dict><key>NSAllowsLocalNetworking</key><true/></dict>
<key>NSDocumentsFolderUsageDescription</key><string>herdctrl reads the projects you add to it.</string>
<key>NSDesktopFolderUsageDescription</key><string>herdctrl reads the projects you add to it.</string>
<key>NSDownloadsFolderUsageDescription</key><string>herdctrl reads the projects you add to it.</string>
</dict></plist>
PLIST

cp LICENSE THIRD_PARTY_LICENSES dist/herdctrl.app/Contents/Resources/

sign=(codesign --force --options runtime --sign "${HERDCTRL_SIGN:--}")
if [ -n "${HERDCTRL_SIGN:-}" ]; then sign+=(--timestamp); fi
"${sign[@]}" dist/herdctrl.app/Contents/Helpers/herdctrl
"${sign[@]}" dist/herdctrl.app
codesign --verify --deep --strict dist/herdctrl.app
if [ "${1:-}" = app ]; then rm -rf ./dist/tmp; exit; fi

dmg="dist/herdctrl-$version.dmg"
rm -f "$dmg"
cp -R dist/herdctrl.app dist/tmp/disk/
ln -s /Applications dist/tmp/disk/Applications
cp app/art/disk.tiff dist/tmp/disk/.background.tiff
cp app/art/DS_Store dist/tmp/disk/.DS_Store # where the icons and the picture go. It holds the volume name herdctrl
hdiutil create -quiet -volname herdctrl -srcfolder dist/tmp/disk -format UDZO "$dmg"
if [ -n "${HERDCTRL_SIGN:-}" ]; then codesign --sign "$HERDCTRL_SIGN" --timestamp "$dmg"; fi
if [ -n "${HERDCTRL_SIGN:-}" ] && [ -n "${HERDCTRL_NOTARY_KEY:-}" ]; then
  id=$(basename "$HERDCTRL_NOTARY_KEY" .p8)
  xcrun notarytool submit "$dmg" --key "$HERDCTRL_NOTARY_KEY" --key-id "${id#AuthKey_}" --issuer "$HERDCTRL_NOTARY_ISSUER" --wait
  xcrun stapler staple "$dmg"
fi
rm -rf ./dist/tmp ./dist/herdctrl.app # or the Finder shows two
echo "$dmg"
