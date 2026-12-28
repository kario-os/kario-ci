#!/bin/sh
# Runs COMMAND (make test's go test of ./appreview) in a delegated cgroup v2
# of its own, so that the store review's tests that need one run too
# (TestReviewCgroup, the cgroup half of TestReviewApps; docs/33 §2.3): a
# systemd user scope with Delegate=yes, COMMAND in its child group main,
# KARIO_REVIEW_CGROUP the scope's directory, which then holds no process.
# Where no such scope can be made (no cgroup v2, no systemd-run, no user
# manager, memory or pids not delegated) COMMAND runs as it is, saying why,
# and those tests skip; none of it fails. A KARIO_REVIEW_CGROUP given is
# kept. The exit status is COMMAND's.
#
#   scripts/review-cgroup.sh COMMAND [ARG...]
#   KARIO_CGROUP_FS: where cgroup v2 is mounted (/sys/fs/cgroup)
set -u
[ $# -ge 1 ] || { sed -n '2,13s/^# \{0,1\}//p' "$0" >&2; exit 2; }
fs=${KARIO_CGROUP_FS:-/sys/fs/cgroup}
skip=": running without a delegated cgroup (TestReviewCgroup and the cgroup half of TestReviewApps skip)"

plain() {
	echo "review-cgroup: $1$skip" >&2
	shift
	exec "$@"
}

if [ "$1" = --in-scope ]; then
	: > "$2"
	shift 2
	cg=$fs$(sed -n 's/^0:://p' /proc/self/cgroup)
	why=
	if ! mkdir -p "$cg/main" 2> /dev/null || ! { echo $$ > "$cg/main/cgroup.procs"; } 2> /dev/null; then
		why="cannot move into $cg/main"
	else
		for c in memory pids; do
			grep -qw "$c" "$cg/cgroup.controllers" 2> /dev/null || why="${why:+$why, }no $c controller delegated to $cg"
		done
	fi
	[ -z "$why" ] || plain "$why" "$@"
	echo "review-cgroup: KARIO_REVIEW_CGROUP=$cg (delegated: $(cat "$cg/cgroup.controllers"))" >&2
	export KARIO_REVIEW_CGROUP="$cg"
	exec "$@"
fi

if [ -n "${KARIO_REVIEW_CGROUP:-}" ]; then
	echo "review-cgroup: KARIO_REVIEW_CGROUP=$KARIO_REVIEW_CGROUP as given" >&2
	exec "$@"
fi
[ -f "$fs/cgroup.controllers" ] || plain "no cgroup v2 at $fs" "$@"
command -v systemd-run > /dev/null 2>&1 || plain "no systemd-run" "$@"
uid=$(id -u)
if [ -z "${XDG_RUNTIME_DIR:-}" ] && [ -d "/run/user/$uid" ]; then
	export XDG_RUNTIME_DIR="/run/user/$uid"
fi
tmp=$(mktemp -d) || plain "no temporary directory" "$@"
systemd-run --user --scope -p Delegate=yes --quiet sh "$0" --in-scope "$tmp/ran" "$@"
rc=$?
if [ -e "$tmp/ran" ]; then
	rm -rf "$tmp"
	exit $rc
fi
rm -rf "$tmp"
plain "no systemd user scope (systemd-run exited $rc)" "$@"
