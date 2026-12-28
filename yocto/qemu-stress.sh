#!/bin/sh
# Run inside `kas-container shell` with the web overlay and a 1 GB SKU
# (make yocto-stress): boots with phone.stress=<rounds>; the image runs the
# stress rounds (stress-boot.sh), prints its report and powers off.
# PHONE_STRESS_MEM (make yocto-stress STRESS_MEM=): the machine's memory in
# MB instead of the SKU's, its tier kept; PHONE_ZRAM=0 (ZRAM=0): boots with
# phone.zram=0, without the 2 GB tiers' zram (zram.sh); PHONE_STRESS_SCRIPT
# (STRESS_SCRIPT=, make yocto-webswitch): phone.stress-script=<name>, the
# rounds of that script of the image's instead of stress.script;
# PHONE_STRESS_SWAP (STRESS_SWAP=apps or swappiness-<n>):
# phone.stress-swap=<how>, only the apps swap, or that vm.swappiness.
# PHONE_STRESS_TIMEOUT (STRESS_TIMEOUT=): the minutes the run may take, 90
# by default. PHONE_STRESS_WEB_MIN (STRESS_WEB_MIN=): phone.web-min-mb=<MB>,
# the least MemTotal apps' pages open with instead of the SKU's (0: any).
# PHONE_PRESSURE_TRIGGER (PRESSURE_TRIGGER=tight, wake or tight-under-25):
# phone.pressure-trigger=<mode>, what the Shell's memory pressure trigger
# counts for. PHONE_STRESS_WATCH_LOOP=1 (STRESS_WATCH_LOOP=1):
# phone.watch-loop=1, the Shell's loop watchdog's lines in the report.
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
script=${PHONE_STRESS_SCRIPT:-}
case $script in
*[!a-z0-9-]*)
	echo "PHONE_STRESS_SCRIPT must be a script's name: a-z, 0-9 and -"
	exit 2
	;;
esac
swaphow=${PHONE_STRESS_SWAP:-}
case $swaphow in
"" | apps | swappiness-[0-9] | swappiness-[0-9][0-9] | swappiness-[0-9][0-9][0-9]) ;;
*)
	echo "PHONE_STRESS_SWAP must be apps or swappiness-<0 to 200>"
	exit 2
	;;
esac
limit=${PHONE_STRESS_TIMEOUT:-90}
case $limit in
"" | *[!0-9]* | 0)
	echo "PHONE_STRESS_TIMEOUT must be a number of minutes"
	exit 2
	;;
esac
webmin=${PHONE_STRESS_WEB_MIN:-}
case $webmin in
*[!0-9]*)
	echo "PHONE_STRESS_WEB_MIN must be a number of MB"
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
watchloop=${PHONE_STRESS_WATCH_LOOP:-}
case $watchloop in
"" | 0) watchloop= ;;
1) ;;
*)
	echo "PHONE_STRESS_WATCH_LOOP must be 1 or 0"
	exit 2
	;;
esac
params="phone.stress=$rounds${PHONE_ZRAM:+ phone.zram=$PHONE_ZRAM}${script:+ phone.stress-script=$script}${swaphow:+ phone.stress-swap=$swaphow}${webmin:+ phone.web-min-mb=$webmin}${trigger:+ phone.pressure-trigger=$trigger}${watchloop:+ phone.watch-loop=1}"
echo "booting qemuarm64 for the low-memory stress run ($rounds rounds${script:+ of $script.script}${mem:+, $mem MB}${PHONE_ZRAM:+, phone.zram=$PHONE_ZRAM}${swaphow:+, phone.stress-swap=$swaphow}${webmin:+, phone.web-min-mb=$webmin}${trigger:+, phone.pressure-trigger=$trigger}${watchloop:+, phone.watch-loop=1}); log: $log"
set -- bootparams="$params"
[ -z "$mem" ] || set -- "$@" qemuparams="-m $mem"
timeout $((limit * 60)) runqemu qemuarm64 nographic slirp snapshot "$@" </dev/null >"$log" 2>&1
rc=$?
echo "qemu exited with $rc"
[ "$rc" != 124 ] || echo "the run did not end within its $limit minutes"
# The report is a console file (an older image's plain lines are read as
# they are, their prefixes on them).
python3 "$here"/qemu-console.py report "$log" PHONE-STRESS
