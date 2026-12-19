#!/bin/sh
# Run inside `kas-container shell` with the web overlay and a 1 GB SKU
# (make yocto-stress): boots with phone.stress=<rounds>; the image runs the
# stress rounds (stress-boot.sh), prints its report and powers off.
# PHONE_STRESS_MEM (make yocto-stress STRESS_MEM=): the machine's memory in
# MB instead of the SKU's, its tier kept; PHONE_ZRAM=0 (ZRAM=0): boots with
# phone.zram=0, without the 2 GB tiers' zram (zram.sh).
set -u
# The helper scripts next to this one (the tree is /repo, or /kario in the internal workspace).
here=$(cd "$(dirname "$0")" && pwd)
cd /work/build
log=/work/build/qemu-stress.log
rounds=${PHONE_STRESS_ROUNDS:-5}
mem=${PHONE_STRESS_MEM:-}
case $mem in
*[!0-9]*)
	echo "PHONE_STRESS_MEM must be a number of MB"
	exit 2
	;;
esac
params="phone.stress=$rounds${PHONE_ZRAM:+ phone.zram=$PHONE_ZRAM}"
echo "booting qemuarm64 for the low-memory stress run ($rounds rounds${mem:+, $mem MB}${PHONE_ZRAM:+, phone.zram=$PHONE_ZRAM}); log: $log"
set -- bootparams="$params"
[ -z "$mem" ] || set -- "$@" qemuparams="-m $mem"
timeout 5400 runqemu qemuarm64 nographic slirp snapshot "$@" </dev/null >"$log" 2>&1
echo "qemu exited with $?"
# The report is a console file (an older image's plain lines are read as
# they are, their prefixes on them).
python3 "$here"/qemu-console.py report "$log" PHONE-STRESS
