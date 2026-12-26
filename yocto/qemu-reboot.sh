#!/bin/sh
# Run inside `kas-container shell`: the Shell's Restart on QEMU
# (13-prototype.md §5; report 019 §5.7: on the 6T's user image the power
# menu's Restart left the phone off). One QEMU, the build's image (make
# product's user image, or a development image) booted with phone.gui=1,
# so the Shell runs under phone-display.service as on a phone; a restart
# resets the machine (-action reboot=reset: runqemu's -no-reboot would end
# QEMU there, as a power-off does). qemu-reboot.py, through the monitor,
# holds the power button for the power menu, presses 2 (Restart), waits
# for the Shell of the next boot and quits QEMU. Checks, on the console:
# the power menu opened; the Shell said `power: reboot`; phone-lastboot's
# stop said the boot was shutting down to restart, before the kernel's
# `reboot: Restarting system`; no `reboot: Power down`; the Shell up again
# after the restart; the next boot's phone-lastboot read the boot before
# as shut down to restart.
# Then the 6T's restart that ended as a power-off with its charger plugged
# in (39-oneplus-6t.md §16.24), three QEMU runs of one disk, written this
# time: Restart from the power menu, QEMU told to end at the restart
# (-action reboot=shutdown) as the PMIC's power-off; a charger's power-on
# in charger mode (androidboot.mode=charger, as the 6T's ABL says it)
# right after it, which must go on to the Shell (phone-charger-generator's
# line, the Shell up, no charger's screen), powered off from the menu;
# another charger's power-on after that power-off, which must be charger
# mode's (the generator's line, the charger's screen, no Shell). A run that
# gets stuck is cut off (qemu-boot.sh).
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/reboot-test
log=/work/build/qemu-reboot.log
mon=$w/monitor.sock
rm -rf "$w" && mkdir -p "$w"
rootfs=$w/phone-image.rootfs.ext4
zstd -q -d -o "$rootfs" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.zst)" || exit 2
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
export QB_SLIRP_OPT="-netdev user,id=net0"
: > "$log"

failed=0
result() {
	echo "PHONE-REBOOT: $1: $2 ($3)" | tee -a "$log"
	[ "$2" = PASS ] || failed=1
}
# after <a> <b>: a line of the console's text has <b> after the first that
# has <a>.
after() { echo "$clean" | awk -v a="$1" -v b="$2" 'index($0, a) && !seen { seen = 1; next } seen && index($0, b) { ok = 1; exit } END { exit !ok }'; }

params="phone.gui=1 printk.devkmsg=on"
echo "booting qemuarm64: $params; console: $w/console.log"
start=$(date +%s)
qemu_start -n 2 reboot "$w/console.log" "" "$conf" "$rootfs" nographic slirp snapshot bootparams="$params" \
	qemuparams="-action reboot=reset -monitor unix:$mon,server,nowait"
# shellcheck disable=SC2154 # set by qemu_start (qemu-boot.sh)
python3 "$here"/qemu-reboot.py "$w/console.log" "$mon" $qemu_pid | tee -a "$log"
kill $qemu_pid 2> /dev/null
qemu_end
code=$?
took=$(($(date +%s) - start))
clean=$(python3 "$here"/qemu-console.py text "$w/console.log" 2> "$w/console.wrong")
{
	echo "== qemu exited with $code after $took s"
	echo "$clean" | grep -a -e 'PHONE-GUI-READY' -e 'phone-shell: power' -e 'phone-lastboot' -e 'reboot: ' -e 'systemd-shutdown'
} >> "$log"
[ -z "$qemu_cut" ] || result run FAIL "$qemu_cut"
[ ! -s "$w/console.wrong" ] || result console FAIL "$(tr '\n' ';' < "$w/console.wrong")"

restart='reboot: Restarting system'
if echo "$clean" | grep -aq 'power key: long press.*: the power menu'; then
	result menu PASS "$(echo "$clean" | grep -a -o 'power key: long press.*: the power menu' | head -n 1)"
else
	result menu FAIL "the power button held 0.9 s opened no power menu"
fi
if echo "$clean" | grep -aq 'phone-shell: power: reboot$' && ! echo "$clean" | grep -aq 'power: reboot refused'; then
	result asked PASS "the Shell asked systemd to restart (power: reboot)"
else
	result asked FAIL "no 'power: reboot', or systemd refused it"
fi
if after 'this boot ended as it should: shutting down to restart' "$restart"; then
	result said PASS "phone-lastboot's stop said the boot was shutting down to restart, before the kernel restarted"
else
	result said FAIL "no 'shutting down to restart' from phone-lastboot's stop before '$restart'"
fi
if echo "$clean" | grep -aq "$restart" && ! echo "$clean" | grep -aq 'reboot: Power down'; then
	result restarted PASS "the kernel restarted the machine, and did not power it down"
else
	result restarted FAIL "$(echo "$clean" | grep -a -o 'reboot: .*' | tr '\n' ';')"
fi
if after "$restart" 'PHONE-GUI-READY'; then
	result back PASS "the Shell up again after the restart"
else
	result back FAIL "no PHONE-GUI-READY after '$restart'"
fi
if after "$restart" 'ended: normal (shut down to restart)'; then
	result record PASS "$(echo "$clean" | grep -a -o 'phone-lastboot: the boot before (.*) ended: .*' | tail -n 1)"
else
	result record FAIL "the next boot's phone-lastboot: $(echo "$clean" | grep -a -o 'phone-lastboot: the boot before .*' | tail -n 1)"
fi

# run <name> <plan> <kernel parameters>: one QEMU run of the disk, driven
# by qemu-reboot.py's plan; $clean its console's text, $drove the
# driver's exit status.
run() {
	echo "booting qemuarm64 ($1): $3; console: $w/$1.log"
	rm -f "$mon"
	qemu_start "$1" "$w/$1.log" "$rootfs" "$conf" "$rootfs" nographic slirp bootparams="$3" \
		qemuparams="-action reboot=shutdown -monitor unix:$mon,server,nowait"
	python3 "$here"/qemu-reboot.py "$w/$1.log" "$mon" $qemu_pid "$2" > "$w/$1.drive"
	drove=$?
	tee -a "$log" < "$w/$1.drive"
	kill $qemu_pid 2> /dev/null
	qemu_end
	code=$?
	clean=$(python3 "$here"/qemu-console.py text "$w/$1.log" 2> "$w/$1.wrong")
	{
		echo "== $1: qemu exited with $code"
		echo "$clean" | grep -a -e 'PHONE-GUI-READY' -e 'phone-shell: power' -e 'phone-lastboot' -e 'phone-charger' -e 'reboot: ' -e 'systemd-shutdown'
	} >> "$log"
	[ -z "$qemu_cut" ] || result "$1-run" FAIL "$qemu_cut"
	[ ! -s "$w/$1.wrong" ] || result "$1-console" FAIL "$(tr '\n' ';' < "$w/$1.wrong")"
}
has() { echo "$clean" | grep -aq -e "$1"; }
charger="$params androidboot.mode=charger"
generator='phone-charger-generator: androidboot.mode=charger'
system="$generator, but the boot before was shut down to restart: booting the system"

run off off "$params"
if has 'phone-shell: power: reboot$' && after 'this boot ended as it should: shutting down to restart' "$restart"; then
	result off-asked PASS "Restart chosen, phone-lastboot's stop said the boot was shutting down to restart"
else
	result off-asked FAIL "no 'power: reboot', or no 'shutting down to restart' before '$restart'"
fi
if [ $drove = 0 ]; then
	result off-ended PASS "QEMU ended at the restart, as the 6T's PMIC powering off"
else
	result off-ended FAIL "$(grep -a 'FAIL' "$w/off.drive" | tr '\n' ';')"
fi

run system system-off "$charger"
if has "$system" && ! has "$generator: booting phone-charger.target"; then
	result system-generator PASS "androidboot.mode=charger after the restart: the system's targets"
else
	result system-generator FAIL "$(echo "$clean" | grep -a -o 'phone-charger-generator: .*' | tr '\n' ';')"
fi
if has 'PHONE-GUI-READY' && ! has 'phone-charger: sleep: '; then
	result system-shell PASS "the Shell up, no charger's screen"
else
	result system-shell FAIL "$(grep -a 'FAIL' "$w/system.drive" | tr '\n' ';')"
fi
if has 'ended: normal (shut down to restart)'; then
	result system-record PASS "$(echo "$clean" | grep -a -o 'phone-lastboot: the boot before (.*) ended: .*' | tail -n 1)"
else
	result system-record FAIL "phone-lastboot: $(echo "$clean" | grep -a -o 'phone-lastboot: the boot before .*' | tail -n 1)"
fi
if [ $drove = 0 ] && has 'phone-shell: power: poweroff$' && has 'reboot: Power down'; then
	result system-off PASS "powered off from the power menu"
else
	result system-off FAIL "$(grep -a 'FAIL' "$w/system.drive" | tr '\n' ';')"
fi

run charger charger "$charger"
if has "$generator: booting phone-charger.target" && ! has "$system"; then
	result charger-generator PASS "androidboot.mode=charger after the power-off: phone-charger.target"
else
	result charger-generator FAIL "$(echo "$clean" | grep -a -o 'phone-charger-generator: .*' | tr '\n' ';')"
fi
if [ $drove = 0 ] && has 'phone-charger: sleep: ' && ! has 'PHONE-GUI-READY'; then
	result charger-screen PASS "the charger's screen, no Shell"
else
	result charger-screen FAIL "$(grep -a 'FAIL' "$w/charger.drive" | tr '\n' ';')"
fi
rm -f "$rootfs"
cat "$log"
exit $failed
