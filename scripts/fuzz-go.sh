#!/bin/sh
# Fuzzes one Go target for make fuzz: go test -fuzz on PACKAGE's TARGET with
# the FLAGs (-fuzztime and the rest), in the module's root.
#
# Go before 1.26.12 and 1.27.0 (kario's is 1.25) can end a run at its
# -fuzztime with nothing found but "context deadline exceeded"
# (golang/go#75804): its coordinator sees its own deadline before the
# workers' context does and takes it for an error. A run whose failure ends
# with that line and that wrote no input under PACKAGE/testdata/fuzz runs
# once more, saying so. Anything else fails at once, a run that wrote an
# input too: the race also hides the message of a crash it caught while
# minimizing, whose input Go still writes.
#
#   scripts/fuzz-go.sh PACKAGE TARGET [FLAG...]    GO: the go command (go)
set -u
[ $# -ge 2 ] || { sed -n '2,14s/^# \{0,1\}//p' "$0" >&2; exit 2; }
pkg=$1 target=$2
shift 2
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 130' INT TERM

run() {
	touch "$tmp/start"
	{
		"${GO:-go}" test -run='^$' -fuzz="^$target\$" "$@" "$pkg" 2>&1
		echo $? > "$tmp/rc"
	} | tee "$tmp/log"
	return "$(cat "$tmp/rc" 2> /dev/null || echo 1)"
}

# The target's error is the last line under its --- FAIL, right before the
# test binary's FAIL; a crash adds where its input went.
deadline_only() {
	! grep -q '^[[:space:]]*Failing input written to ' "$tmp/log" &&
		awk -v head="--- FAIL: $target (" '
			index($0, head) == 1 { failed = 1 }
			failed && $0 == "FAIL" && last ~ /^[ \t]*context deadline exceeded$/ { found = 1 }
			{ last = $0 }
			END { exit !found }' "$tmp/log"
}

run "$@" && exit 0
rc=$?
deadline_only || exit $rc
written=$(find "$pkg/testdata/fuzz" -type f -newer "$tmp/start" 2> /dev/null | tr '\n' ' ')
if [ -n "$written" ]; then
	echo "fuzz: $pkg:$target ended with \"context deadline exceeded\" but wrote ${written}(golang/go#75804 hid what it found)"
	exit $rc
fi
echo "fuzz: $pkg:$target ended with Go's own \"context deadline exceeded\" and wrote no input (golang/go#75804): running it once more"
run "$@"
