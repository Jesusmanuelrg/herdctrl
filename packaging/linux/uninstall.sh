#!/bin/sh
# Removes herdctrl and all that it added, also on GitHub. With --keep, your key, people and copies of tasks stay.
set -eu
data="${XDG_DATA_HOME:-$HOME/.local/share}"
herdctrl="$HOME/.local/bin/herdctrl"
watcher='(^|/)herdctrl app'
ran=false
if pkill -u "$(id -u)" -f "$watcher"; then
  ran=true
  for _ in 1 2 3 4 5 6 7 8 9 10; do pgrep -u "$(id -u)" -f "$watcher" >/dev/null && sleep 0.5; done
fi
if [ -x "$herdctrl" ] && ! "$herdctrl" uninstall "$@"; then # It asks first. After a no, all goes on as before.
  if $ran; then nohup "$herdctrl" app --open=false >/dev/null 2>&1 & fi
  exit 1
fi
rm -f "$herdctrl" "$data/applications/herdctrl.desktop" "$data/icons/hicolor/256x256/apps/herdctrl.png" \
  "${XDG_CONFIG_HOME:-$HOME/.config}/autostart/herdctrl.desktop"
rm -rf "$data/herdctrl"
echo "herdctrl is removed."
