#!/bin/sh
# What this tree is, for the record of what was tested (the kit's kit.txt)
# and of what an image was built from (tools/sku.py gen writes it into the
# image as share/phone/source.txt): its commit and whether it has changes
# (git status --short, the first 50; a new file .gitignore does not name
# counts, whatever status.showUntrackedFiles says), or the commit REV
# names, which has none. scripts/coverage.py and yocto/qemu-ota-delta.sh
# label what they report with its first line. -C DIR: the same of the
# checkout at DIR, another repository a build takes as it is (tools/sku.py
# gen, a kas repository's path); a directory inside a checkout is not one.
#
#   tree-note.sh [REV]
#   tree-note.sh -C DIR
set -u
fw=$(cd "$(dirname "$0")/../.." && pwd)
if [ $# -ge 2 ] && [ "$1" = -C ]; then
	fw=$2
	shift 2
	if [ -n "$(git -C "$fw" rev-parse --show-prefix 2> /dev/null)" ]; then
		echo "not a git tree ($fw)"
		exit 0
	fi
fi
if [ $# -ge 1 ]; then
	if c=$(git -C "$fw" rev-parse --verify "$1^{commit}" 2> /dev/null); then
		echo "$c, no changes"
	else
		echo "not a commit of $fw: $1"
	fi
	exit 0
fi
if ! c=$(git -C "$fw" rev-parse HEAD 2> /dev/null); then
	echo "not a git tree ($fw)"
	exit 0
fi
changes=$(git -C "$fw" status --short --untracked-files=normal 2> /dev/null)
if [ -z "$changes" ]; then
	echo "$c, no changes"
else
	echo "$c, with changes:"
	printf '%s\n' "$changes" | head -n 50 | sed 's/^/  /'
fi
