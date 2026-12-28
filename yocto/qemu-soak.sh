#!/bin/sh
# Run inside `kas-container shell` (make yocto-soak): boots with
# phone.soak=<rounds> and phone.soak-every=<seconds>; the image runs the
# soak (soak-boot.sh), prints its samples and report and powers off. The
# samples and the report are left in /work/build/soak-files/.
# PHONE_SOAK_MEM (make yocto-soak SOAK_MEM=): the machine's memory in MB
# instead of the SKU's (runqemu takes -m over QB_MEM), its tier kept.
# PHONE_ZRAM=0 (ZRAM=0): boots with phone.zram=0, without the 2 GB tiers'
# zram (zram.sh).
# PHONE_SOAK_CRYPT=1 (SOAK_CRYPT=1): boots with phone.soak-crypt=1, the
# soak's Shell on an encrypted state directory (soak-boot.sh; the image
# built with yocto/kas/crypt-qemu.yml).
# PHONE_PRESSURE_TRIGGER (PRESSURE_TRIGGER=tight, wake or tight-under-25):
# phone.pressure-trigger=<mode>, what the Shell's memory pressure trigger
# counts for.
set -u
# The helper scripts next to this one (the tree is /repo, or /kario in the internal workspace).
here=$(cd "$(dirname "$0")" && pwd)
cd /work/build
log=/work/build/qemu-soak.log
rounds=${PHONE_SOAK_ROUNDS:-20}
every=${PHONE_SOAK_EVERY:-60}
mem=${PHONE_SOAK_MEM:-}
case $mem in
*[!0-9]*)
	echo "PHONE_SOAK_MEM must be a number of MB"
	exit 2
	;;
esac
crypt=${PHONE_SOAK_CRYPT:-}
case $crypt in
"" | 0) crypt= ;;
1) ;;
*)
	echo "PHONE_SOAK_CRYPT must be 1 or 0"
	exit 2
	;;
esac
trigger=${PHONE_PRESSURE_TRIGGER:-}
case $trigger in
"" | tight | wake | tight-under-25) ;;
*)
	echo "PHONE_PRESSURE_TRIGGER must be tight, wake or tight-under-25"
	exit 2
	;;
esac
echo "booting qemuarm64 for the soak run ($rounds rounds, sampled every $every s${mem:+, $mem MB}${PHONE_ZRAM:+, phone.zram=$PHONE_ZRAM}${crypt:+, the Shell on an encrypted state directory}${trigger:+, phone.pressure-trigger=$trigger}); log: $log"
set -- bootparams="phone.soak=$rounds phone.soak-every=$every${PHONE_ZRAM:+ phone.zram=$PHONE_ZRAM}${crypt:+ phone.soak-crypt=1}${trigger:+ phone.pressure-trigger=$trigger}"
[ -z "$mem" ] || set -- "$@" qemuparams="-m $mem"
timeout $((rounds * 600 + every * 10 + 1800)) runqemu qemuarm64 nographic slirp snapshot "$@" </dev/null >"$log" 2>&1
echo "qemu exited with $?"
rm -rf /work/build/soak-files
python3 "$here"/qemu-console.py files "$log" /work/build/soak-files > /dev/null
# The report is a console file (an older image's plain lines are read as
# they are, their prefixes on them).
python3 "$here"/qemu-console.py report "$log" PHONE-SOAK
