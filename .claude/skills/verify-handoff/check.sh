#!/bin/bash
# Checks handoff.tla, then puts each earlier mistake back and expects its promise to break.
# It needs Java 11 or Docker, and downloads the TLA+ checker once.
set -euo pipefail
cd "$(dirname "$0")"
sum=936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88
jar=${XDG_CACHE_HOME:-$HOME/.cache}/herdctrl/tla2tools-1.7.4.jar
if [ ! -f "$jar" ]; then
  mkdir -p "$(dirname "$jar")"
  curl -sSfL -o "$jar.new" https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar
  mv "$jar.new" "$jar"
fi
echo "$sum  $jar" | shasum -a 256 -c - >/dev/null
out=$(mktemp -d); trap 'rm -rf "$out"' EXIT
model() { # name, earlier mistakes, mates, windows, versions of a box, threads
  mkdir "$out/$1"; cp handoff.tla "$out/$1/"
  printf 'SPECIFICATION Spec\nSYMMETRY SameWindows\nCONSTANTS\n w1 = w1\n w2 = w2\n Old = {%s}\n Mates = {%s}\n Windows = {%s}\n MaxTip = %s\nINVARIANTS NoResultLost TakenStays OneAgentPerCopy OneContinue NoForgottenTask OneTeammate\nPROPERTIES SavedStays TakeOverStays\n' \
    "$2" "$3" "$4" "$5" >"$out/$1/handoff.cfg"
  args=(-Xmx2g -XX:+UseParallelGC -cp /tla.jar tlc2.TLC -deadlock -workers "$6" handoff.tla)
  if java -version >/dev/null 2>&1; then
    args[3]=$jar; (cd "$out/$1" && java "${args[@]}") >"$out/$1.txt" 2>&1 || true
  else
    docker run --rm --network none -v "$out/$1:/m" -v "$jar:/tla.jar:ro" -w /m eclipse-temurin:21-jre java "${args[@]}" >"$out/$1.txt" 2>&1 || true
  fi
}
one='"jan"'; two='"jan", "ana"'; failed=0
model one-teammate "" "$one" "w1, w2" 5 3 & model two-teammates "" "$two" "w1" 3 3 & wait
for name in one-teammate two-teammates; do
  if grep -q "No error has been found" "$out/$name.txt"; then
    echo "ok    $name: $(grep -E '^[0-9]+ states generated' "$out/$name.txt")"
  else cat "$out/$name.txt"; failed=1; fi
done
mistake() { # name, the promise it must break
  model "$1" "\"$1\"" "$one" "w1, w2" 5 2
  if grep -qE "(Invariant|Action property) $2 is violated" "$out/$1.txt"; then echo "ok    with the old mistake '$1', $2 breaks"
  else echo "FAIL  the old mistake '$1' no longer breaks $2"; touch "$out/failed"; fi
}
mistake send NoForgottenTask & mistake auto TakenStays & mistake finish NoResultLost & wait
mistake take OneAgentPerCopy & mistake continue OneContinue & mistake decline NoResultLost & mistake reply NoResultLost & wait
mistake "take over" NoResultLost & mistake "go on" TakeOverStays & mistake forget SavedStays & wait
[ $failed = 0 ] && [ ! -e "$out/failed" ]
