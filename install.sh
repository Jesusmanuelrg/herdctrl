#!/bin/sh
# Builds herdctrl from this folder and installs it for you, on a Mac or on Linux. Run it again to update.
# HERDCTRL_APPS is where the Mac app goes, instead of /Applications.
set -eu
cd "$(dirname "$0")"
missing() { echo "$1 is missing. $2 Then run ./install.sh again." >&2; exit 1; }
command -v git >/dev/null || missing "git" "Install it from https://git-scm.com/downloads."
command -v go >/dev/null || missing "Go" "Install it from https://go.dev/dl/."
case "$(GOTOOLCHAIN=local go version)" in
*" go1."[0-9][!0-9]* | *" go1.1"[0-9]* | *" go1.20"*) missing "Go 1.21 or later" "Yours is older. Install it from https://go.dev/dl/." ;;
esac
export GOTOOLCHAIN=auto # An older Go then downloads the version that go.mod asks for.

case "$(uname -s)" in
Darwin)
  xcrun --find swiftc >/dev/null 2>&1 || missing "Apple's compiler" "Run: xcode-select --install"
  app="${HERDCTRL_APPS:-/Applications}/herdctrl.app"
  mkdir -p "${app%/*}" 2>/dev/null || true
  if [ ! -w "${app%/*}" ]; then
    echo "You may not write to ${app%/*}. Run: HERDCTRL_APPS=\"\$HOME/Applications\" ./install.sh" >&2
    exit 1
  fi
  echo "Building herdctrl $(cat app/VERSION). This takes about a minute."
  app/build.sh app
  if pkill -f "^$app/Contents/MacOS/herdctrl"; then sleep 6; fi # The watcher of the old version stops within five seconds.
  rm -rf "$app"
  mv dist/herdctrl.app "$app"
  open "$app"
  echo "herdctrl is in $app and in your menu bar. It opens by itself when you log in."
  if [ -w /Applications ]; then
    echo "For the command in a terminal, run once: sudo mkdir -p /usr/local/bin && sudo ln -sf \"$app/Contents/Helpers/herdctrl\" /usr/local/bin/herdctrl"
  else
    echo "For the command in a terminal, add this line to ~/.zshrc: alias herdctrl=\"$app/Contents/Helpers/herdctrl\""
  fi
  ;;
Linux)
  echo "Building herdctrl $(cat app/VERSION)."
  build=$(mktemp -d)
  trap 'rm -rf "$build"' EXIT
  CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$build/herdctrl" ./cmd/herdctrl
  cp packaging/linux/* "$build/"
  sh "$build/install.sh"
  ;;
*) echo "On Windows, run install.ps1 instead." >&2; exit 1 ;;
esac
