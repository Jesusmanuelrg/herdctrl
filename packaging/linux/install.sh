#!/bin/sh
# Installs herdctrl for you alone: the command in ~/.local/bin, herdctrl in the applications menu, and the watcher at login.
# Run it from the unpacked folder. Run it again to update.
set -eu
cd "$(dirname "$0")"
bin="$HOME/.local/bin"
data="${XDG_DATA_HOME:-$HOME/.local/share}"
autostart="${XDG_CONFIG_HOME:-$HOME/.config}/autostart"
mkdir -p "$bin" "$data/applications" "$data/icons/hicolor/256x256/apps" "$data/herdctrl" "$autostart"

# A new file and a rename, because a running watcher keeps the old one busy.
cp herdctrl "$bin/.herdctrl.new"
chmod 755 "$bin/.herdctrl.new"
mv -f "$bin/.herdctrl.new" "$bin/herdctrl"
cp herdctrl.png "$data/icons/hicolor/256x256/apps/herdctrl.png"
cp uninstall.sh "$data/herdctrl/uninstall.sh"
chmod 755 "$data/herdctrl/uninstall.sh"
sed "s|^Exec=herdctrl app|Exec=\"$bin/herdctrl\" app|" herdctrl.desktop >"$data/applications/herdctrl.desktop"
{
  sed "s|^Exec=herdctrl app|Exec=\"$bin/herdctrl\" app --open=false|" herdctrl.desktop
  echo "NoDisplay=true"
} >"$autostart/herdctrl.desktop"
if command -v update-desktop-database >/dev/null; then update-desktop-database "$data/applications" || true; fi

# A watcher of the old version stops, and the new one takes over.
watcher='(^|/)herdctrl app'
if pkill -u "$(id -u)" -f "$watcher"; then
  for _ in 1 2 3 4 5 6 7 8 9 10; do pgrep -u "$(id -u)" -f "$watcher" >/dev/null && sleep 0.5; done
fi
open=false
if [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then open=true; fi
nohup "$bin/herdctrl" app --open=$open >/dev/null 2>&1 &

echo "herdctrl is installed and watching. It starts again when you log in."
echo "Open it from your applications menu, or run: herdctrl app"
case ":$PATH:" in
*":$bin:"*) ;;
*) echo "Add $bin to your PATH to run herdctrl in a terminal." ;;
esac
echo "To remove it: $data/herdctrl/uninstall.sh"
