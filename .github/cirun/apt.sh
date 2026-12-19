#!/bin/bash
# cirun's apt, for run.yml's toolchain step and apt-cache.yml (README.md):
#
#   APT='<packages>' apt.sh install    install them, as kario's ci.yml does
#   APT='<packages>' apt.sh download   only fetch their .deb files into $DEBS
#                                      (apt-cache.yml caches that directory)
#
# The .deb files already in $DEBS (run.yml restores them from the cache) go
# into apt's archives first, so only what changed since comes from the
# mirror. A mirror that slows to a trickle (azure.archive.ubuntu.com in runs
# 49568673947, 49888851111 and 49898173111: 20 to 41 of 134-138 packages in 20
# minutes) is cut off after APT_TRY seconds and tried again, every other try
# without the Azure mirror; the files fetched so far stay. It never fails: it
# writes ok=true, or ok=false and why=<what went wrong>, into $GITHUB_OUTPUT,
# and the workflow decides.
set -u
mode=${1:-install}
read -ra pkgs <<< "${APT:-}"
archives=${ARCHIVES:-/var/cache/apt/archives}
mirrors=${MIRRORS:-/etc/apt/apt-mirrors.txt}
debs=${DEBS:-$HOME/.cache/cirun-apt}
budget=${APT_BUDGET:-900}
tries=${APT_TRIES:-5}
try_limit=${APT_TRY:-240}
update_limit=${APT_UPDATE_TRY:-120}
install_limit=${APT_INSTALL_LIMIT:-480}
pause=${APT_PAUSE:-20}

result() {
  echo "cirun: apt: ok=$1${2:+ ($2)}"
  if [ -n "${GITHUB_OUTPUT:-}" ]; then
    printf 'ok=%s\n' "$1" >> "$GITHUB_OUTPUT"
    [ -z "${2:-}" ] || printf 'why=%s\n' "${2//$'\n'/ }" >> "$GITHUB_OUTPUT"
  fi
  exit 0
}

[ ${#pkgs[@]} -gt 0 ] || result true

opts=(-o Acquire::Retries=3 -o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30 -o DPkg::Lock::Timeout=60)
log=$(mktemp)
# apt-get <limit> <its arguments>: under a limit of its own, its output in the
# log as well.
aptget() {
  local limit=$1
  shift
  sudo timeout -k 10 "$limit" apt-get "${opts[@]}" "$@" 2>&1 | tee -a "$log"
  return "${PIPESTATUS[0]}"
}
left() {
  echo $((budget - (SECONDS - start)))
}
cut_off() {
  [ "$1" = 124 ] || [ "$1" = 137 ]
}

if [ -d "$debs" ] && [ -n "$(find "$debs" -maxdepth 1 -name '*.deb' -print -quit)" ]; then
  echo "cirun: apt: $(find "$debs" -maxdepth 1 -name '*.deb' | wc -l) .deb files from the cache"
  sudo find "$debs" -maxdepth 1 -name '*.deb' -exec cp -n -t "$archives" {} +
fi

orig= other=
if [ -f "$mirrors" ] && grep -q 'azure\.archive\.ubuntu\.com' "$mirrors"; then
  orig=$(mktemp)
  other=$(mktemp)
  cp "$mirrors" "$orig"
  grep -v 'azure\.archive\.ubuntu\.com' "$orig" > "$other"
  [ -s "$other" ] || orig=
fi

start=$SECONDS fetched= rc=0 i=0
while [ "$i" -lt "$tries" ] && [ "$(left)" -gt 0 ]; do
  i=$((i + 1))
  if [ -n "$orig" ] && [ $((i % 2)) = 0 ]; then
    echo "cirun: apt: try $i without the Azure mirror"
    sudo cp "$other" "$mirrors"
  elif [ -n "$orig" ]; then
    sudo cp "$orig" "$mirrors"
  fi
  : > "$log"
  l=$(left)
  [ "$l" -gt 0 ] || break
  aptget $((l < update_limit ? l : update_limit)) update
  urc=$?
  [ "$urc" = 0 ] || echo "cirun: apt: apt-get update ended $urc (try $i)"
  l=$(left)
  [ "$l" -gt 0 ] || break
  aptget $((l < try_limit ? l : try_limit)) install -y --download-only "${pkgs[@]}"
  rc=$?
  if [ "$rc" = 0 ]; then
    fetched=1
    break
  fi
  echo "cirun: apt: try $i did not fetch the packages (exit $rc$(cut_off "$rc" && echo ', cut off'))"
  if [ "$urc" = 0 ] && grep -qE '^E: (Unable to locate package|Package .* has no installation candidate)' "$log"; then
    echo "cirun: apt: apt-get does not know a package: no more tries"
    break
  fi
  [ "$i" -lt "$tries" ] && [ "$(left)" -gt "$pause" ] && sleep "$pause"
done
[ -z "$orig" ] || sudo cp "$orig" "$mirrors"

if [ -z "$fetched" ]; then
  why=$(grep -E '^E: ' "$log" | tail -n 1)
  if cut_off "$rc"; then
    why="apt-get did not fetch them in $((SECONDS - start)) s, $i tries (the mirror too slow)"
  fi
  result false "${why:-apt-get did not fetch them, $i tries (exit $rc)}"
fi

if [ "$mode" = download ]; then
  mkdir -p "$debs"
  find "$archives" -maxdepth 1 -name '*.deb' -exec cp -t "$debs" {} +
  echo "cirun: apt: $(find "$debs" -maxdepth 1 -name '*.deb' | wc -l) .deb files in $debs ($(du -sh "$debs" | cut -f1))"
  result true
fi

: > "$log"
aptget "$install_limit" install -y --no-download "${pkgs[@]}"
rc=$?
if [ "$rc" != 0 ]; then
  why=$(grep -E '^E: ' "$log" | tail -n 1)
  cut_off "$rc" && why="apt-get install did not end in $install_limit s"
  result false "${why:-apt-get install ended $rc}"
fi
result true
