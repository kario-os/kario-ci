#!/bin/sh
# Installs a CI job's Ubuntu packages: every apt step of .github/workflows
# runs through it (docs/38-contributing.md §2).
#
#   sh scripts/ci-apt.sh apt-get install -y PACKAGE...
#
# The words after the script are the command it stands for, so a step still
# names its packages as that command; the script runs apt-get with sudo
# itself. The runner's Azure mirror can slow to a trickle, which apt's own
# timeouts never end while bytes still come: apt-get update and the download
# run under a limit per try, every other try without the Azure mirror (what
# was fetched stays), and the packages are installed only once all of them
# are downloaded. A package apt-get does not know ends it at once.
# CI_APT_TRY (240 s, a try's update and download together), CI_APT_TRIES (3),
# CI_APT_BUDGET (720 s, all the tries), CI_APT_PAUSE (10 s between tries) and
# CI_APT_MIRRORS (/etc/apt/apt-mirrors.txt, the runner's list) change them.
set -u

if [ $# -lt 4 ] || [ "$1" != apt-get ] || [ "$2" != install ] || [ "$3" != -y ]; then
	echo "usage: sh scripts/ci-apt.sh apt-get install -y PACKAGE..." >&2
	exit 2
fi
shift 3
for p in "$@"; do
	case $p in -* | '') echo "ci-apt: '$p': only packages follow apt-get install -y" >&2; exit 2 ;; esac
done
try=${CI_APT_TRY:-240} tries=${CI_APT_TRIES:-3} budget=${CI_APT_BUDGET:-720} pause=${CI_APT_PAUSE:-10}
mirrors=${CI_APT_MIRRORS:-/etc/apt/apt-mirrors.txt}
for n in "$try" "$tries" "$budget" "$pause"; do
	case $n in '' | *[!0-9]*) echo "ci-apt: '$n': the CI_APT_ limits are whole numbers" >&2; exit 2 ;; esac
done

tmp=$(mktemp -d) || exit 1
current=all other=
# The mirror list apt reads: all (the runner's) or other (it without the
# Azure mirror).
use() {
	[ "$1" != "$current" ] || return 0
	sudo cp "$tmp/$1" "$mirrors"
	current=$1
}
trap '[ -z "$other" ] || use all; rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
if [ -f "$mirrors" ] && grep -q 'azure\.archive\.ubuntu\.com' "$mirrors"; then
	cp "$mirrors" "$tmp/all"
	grep -v 'azure\.archive\.ubuntu\.com' "$tmp/all" > "$tmp/other"
	if grep -q '[^[:space:]]' "$tmp/other"; then other=1; fi
fi

# apt-get ARG... as root under a limit of LIMIT seconds, its output in the
# try's log too; its status in rc (timeout's 124, or 137 once it had to kill).
run() {
	secs=$1
	shift
	{ sudo timeout -k 10 "$secs" apt-get "$@" 2>&1; echo $? > "$tmp/rc"; } | tee -a "$tmp/log"
	rc=$(cat "$tmp/rc")
}
now() { date +%s; }

start=$(now) i=0 rc=0 fetched=
while [ "$i" -lt "$tries" ]; do
	left=$((start + budget - $(now)))
	[ "$left" -gt 0 ] || break
	i=$((i + 1))
	limit=$((left < try ? left : try))
	if [ -n "$other" ] && [ $((i % 2)) = 0 ]; then
		use other
		echo "ci-apt: try $i of $tries, without the Azure mirror (at most $limit s)"
	else
		use all
		echo "ci-apt: try $i of $tries (at most $limit s)"
	fi
	end=$(($(now) + limit))
	: > "$tmp/log"
	run "$limit" update
	updated=$rc
	left=$((end - $(now)))
	if [ "$left" -gt 0 ]; then
		run "$left" install -y --download-only "$@"
	else
		rc=124
	fi
	if [ "$rc" = 0 ]; then
		fetched=1
		break
	fi
	if [ "$rc" = 124 ] || [ "$rc" = 137 ]; then
		echo "ci-apt: try $i cut off at its limit of $limit s"
	else
		echo "ci-apt: try $i did not download the packages (apt-get exit $rc)"
	fi
	if [ "$updated" = 0 ] && grep -qE "^E: (Unable to locate package|Package '.*' has no installation candidate|Couldn't find any package)" "$tmp/log"; then
		echo "ci-apt: apt-get does not know a package: no more tries" >&2
		exit "$rc"
	fi
	[ "$i" -ge "$tries" ] || [ $((start + budget - $(now))) -le "$pause" ] || sleep "$pause"
done
if [ -z "$fetched" ]; then
	echo "ci-apt: apt-get did not download the packages in $(($(now) - start)) s and $i tries" >&2
	exit 1
fi
echo "ci-apt: downloaded in $(($(now) - start)) s; installing"
sudo apt-get install -y --no-download "$@"
