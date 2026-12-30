#!/bin/bash
# Builds the Linux and Windows downloads in dist/. Usage: scripts/package.sh <version>
# app/build.sh makes the Mac app.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:?usage: scripts/package.sh <version>}
if [ "$version" != "$(cat app/VERSION)" ]; then
  echo "app/VERSION says $(cat app/VERSION). Change it first, so that herdctrl version tells the truth." >&2
  exit 1
fi
. scripts/site.sh
tmp=dist/tmp-package
rm -rf "$tmp"
mkdir -p "$tmp"
export COPYFILE_DISABLE=1 # no ._ files from macOS in the archives

png=packaging/linux/herdctrl.png

build() { CGO_ENABLED=0 GOOS=$1 GOARCH=$2 go build -trimpath -ldflags "$flags" -o "$3" ./cmd/herdctrl; }

# tarball <folder> <file.tar.gz> <paths> packs the paths inside the folder, owned by root and without macOS metadata.
tarball() {
  local from=$1 out=$2
  shift 2
  if tar --version | grep -q bsdtar; then
    tar --uid 0 --gid 0 --uname root --gname root --no-mac-metadata --no-xattrs --format ustar -czf "$out" -C "$from" "$@"
  else
    tar --owner 0 --group 0 --numeric-owner --format ustar -czf "$out" -C "$from" "$@"
  fi
}

# A .deb is an ar archive: a header of 8 bytes, then for each member a header of 60 bytes and the data, padded to even.
member() {
  local size
  size=$(wc -c <"$2" | tr -d ' ')
  printf '%-16s%-12s%-6s%-6s%-8s%-10s`\n' "$1" "$(date +%s)" 0 0 100644 "$size"
  cat "$2"
  if [ $((size % 2)) -eq 1 ]; then printf '\n'; fi
}

for arch in amd64 arm64; do
  name=herdctrl-$version-linux-$arch
  dir=$tmp/$name
  mkdir -p "$dir"
  build linux $arch "$dir/herdctrl"
  cp packaging/linux/herdctrl.desktop packaging/linux/install.sh packaging/linux/uninstall.sh "$dir/"
  cp "$png" "$dir/herdctrl.png"
  cp LICENSE THIRD_PARTY_LICENSES "$dir/"
  chmod 755 "$dir/herdctrl" "$dir/install.sh" "$dir/uninstall.sh"
  chmod 644 "$dir/herdctrl.desktop" "$dir/herdctrl.png" "$dir/LICENSE" "$dir/THIRD_PARTY_LICENSES"
  tarball "$tmp" "dist/$name.tar.gz" "$name"

  deb=$tmp/deb-$arch
  mkdir -p "$deb/root/usr/bin" "$deb/root/usr/share/applications" "$deb/root/usr/share/icons/hicolor/256x256/apps" \
    "$deb/root/usr/share/doc/herdctrl" "$deb/root/etc/xdg/autostart" "$deb/control"
  cp "$dir/herdctrl" "$deb/root/usr/bin/herdctrl"
  cp packaging/linux/herdctrl.desktop "$deb/root/usr/share/applications/herdctrl.desktop"
  { sed 's|^Exec=herdctrl app|Exec=herdctrl app --open=false|' packaging/linux/herdctrl.desktop; echo "NoDisplay=true"; } \
    >"$deb/root/etc/xdg/autostart/herdctrl.desktop"
  cp "$png" "$deb/root/usr/share/icons/hicolor/256x256/apps/herdctrl.png"
  { cat LICENSE; echo; cat THIRD_PARTY_LICENSES; } >"$deb/root/usr/share/doc/herdctrl/copyright"
  find "$deb/root" -type d -exec chmod 755 {} +
  find "$deb/root" -type f -exec chmod 644 {} +
  chmod 755 "$deb/root/usr/bin/herdctrl"
  (cd "$deb/root" && find . -type f | sort | while read -r f; do
    printf '%s  %s\n' "$( (md5sum "$f" 2>/dev/null || md5 -r "$f") | cut -d' ' -f1)" "${f#./}"
  done) >"$deb/control/md5sums"
  echo /etc/xdg/autostart/herdctrl.desktop >"$deb/control/conffiles"
  cat >"$deb/control/control" <<CONTROL
Package: herdctrl
Version: $version
Architecture: $arch
Maintainer: herdctrl <herdctrl@localhost>
Installed-Size: $(du -sk "$deb/root" | cut -f1)
Depends: git
Recommends: xdg-utils, libnotify-bin, bubblewrap, socat
Section: devel
Priority: optional
Description: hands an unfinished agent task to a teammate
 When Claude Code or Codex runs out of usage in the middle of a task, herdctrl
 hands the task to a teammate you trust through the project's own git remote,
 and brings the result back into your files.
CONTROL
  chmod 644 "$deb/control/"*
  tarball "$deb/control" "$deb/control.tar.gz" .
  tarball "$deb/root" "$deb/data.tar.gz" .
  printf '2.0\n' >"$deb/debian-binary"
  { printf '!<arch>\n'; member debian-binary "$deb/debian-binary"; member control.tar.gz "$deb/control.tar.gz"
    member data.tar.gz "$deb/data.tar.gz"; } >"dist/herdctrl_${version}_$arch.deb"

  name=herdctrl-$version-windows-$arch
  dir=$tmp/$name
  mkdir -p "$dir"
  build windows $arch "$dir/herdctrl.exe"
  cp packaging/windows/install.ps1 packaging/windows/uninstall.ps1 packaging/windows/herdctrl.ico LICENSE THIRD_PARTY_LICENSES "$dir/"
  rm -f "dist/$name.zip"
  (cd "$tmp" && zip -qrX "../$name.zip" "$name")
done
rm -rf "$tmp"
# The sums let a person check a download: shasum -a 256 -c herdctrl-<version>-SHA256SUMS
sum=$(command -v sha256sum || echo "shasum -a 256")
(cd dist && $sum herdctrl[-_]"$version"[-_.]*[!S] >"herdctrl-$version-SHA256SUMS")
ls -1 dist/herdctrl[-_]"$version"*
