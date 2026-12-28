#!/bin/sh
# The last restart on the emulator (phone-lastboot-test.service, run by
# yocto/qemu-lastboot.sh): five boots in one QEMU, told apart by what
# phone-lastboot keeps, so nothing of the test's own is kept on the disk.
# Checks, each reported as "PHONE-LASTBOOT-TEST: <case>: PASS|FAIL".
#   1. A normal restart and no panic kept: ramoops is there; the kernel
#      panics (sysrq c) and restarts itself (CONFIG_PANIC_TIMEOUT), QEMU
#      keeping the RAM as a phone's warm reset does.
#   2. The panic: phone-lastboot names it, its log and the crashed boot's
#      console are kept, pstore is empty; then a reboot as it should be.
#   3. A normal restart, shut down to restart (phone-lastboot's stop read
#      systemd's job), and the panic kept once, not again; then a reset
#      at once (sysrq b: no shutdown, no panic, the RAM kept).
#   4. A reset, not a watchdog's: its console kept, the watchdog's driver
#      says its timer did not reset the machine; then PID 1 lets go of the
#      watchdog and nothing pings it, so it resets the machine.
#   5. The watchdog's reset, named by its driver; power off.
crashes=/var/lib/phone/crashes
wd=/sys/class/watchdog/watchdog0
failed=0
# tell <line>: the line for the host, straight to the console as the next
# line of this boot's console file (console-file: the host takes out a
# kernel line printed inside one). say <text>: "PHONE-LASTBOOT-TEST: <text>".
said=/run/lastboot-test.txt
name=lastboot-$(cut -c1-8 /proc/sys/kernel/random/uuid).txt
: > $said
tell() {
	from=$(($(wc -l < $said) + 1))
	echo "$1" >> $said
	/usr/libexec/phone/console-file "$name" $said $from > /dev/console
}
say() { tell "PHONE-LASTBOOT-TEST: $*"; }
# check <case> <detail> <command>...: PASS when the command succeeds.
check() {
	c=$1 detail=$2
	shift 2
	if "$@"; then
		say "$c: PASS ($detail)"
	else
		say "$c: FAIL ($detail)"
		failed=1
	fi
}
result() {
	if [ $failed = 0 ]; then
		tell "PHONE-LASTBOOT-TEST-RESULT: PASS"
	else
		tell "PHONE-LASTBOOT-TEST-RESULT: FAIL"
	fi
	systemctl poweroff
}

shown=$(phone-lastboot show 2>&1)
last=$(echo "$shown" | sed -n 's/^last restart: \([a-z-]*\).*/\1/p')
panics=$(grep -l 'sysrq triggered crash' "$crashes"/*/dmesg-* 2> /dev/null | grep -c .)
pstore=$(find /sys/fs/pstore -mindepth 1 -maxdepth 1 2> /dev/null | tr '\n' ' ')
echo "$shown" | while read -r l; do say "show: $l"; done
say "pstore after phone-lastboot: ${pstore:-empty}"
case "$last:$panics" in
normal:0)
	ramoops=$(dmesg | grep -m 1 -o 'ramoops: using 0x.*')
	say "boot 1: $ramoops"
	if [ -z "$ramoops" ]; then
		check ramoops "no ramoops region: reserve_mem= and ramoops.mem_name= on the command line?" false
		result
		exit 0
	fi
	say "crash: sysrq c"
	sync
	echo c > /proc/sysrq-trigger
	;;
panic:*)
	say "boot 2"
	check panic-shown "$(echo "$shown" | grep '^last restart:')" sh -c "echo \"\$1\" | grep -q '^last restart: panic (Kernel panic - not syncing: sysrq triggered crash)'" - "$shown"
	check panic-kept "$panics dmesg file(s) with the panic under $crashes" test "$panics" = 1
	dir=$(dirname "$(grep -l 'sysrq triggered crash' "$crashes"/*/dmesg-* 2> /dev/null | head -n 1)")
	check console-kept "the crashed boot's console in $dir" grep -q 'sysrq: Trigger a crash' "$dir/console-ramoops-0"
	check pstore-emptied "pstore holds: ${pstore:-nothing}" test -z "$pstore"
	if [ $failed = 0 ]; then
		say "reboot"
		systemctl reboot
	else
		result
	fi
	;;
normal:*)
	say "boot 3"
	check normal-shown "$(echo "$shown" | grep '^last restart:')" sh -c "echo \"\$1\" | grep -q '^last restart: normal '" - "$shown"
	check restart-asked "$(echo "$shown" | grep '^last restart:')" sh -c "echo \"\$1\" | grep -q '^last restart: normal (shut down to restart) '" - "$shown"
	check panic-once "$panics dmesg file(s) with the panic" test "$panics" = 1
	check pstore-emptied "pstore holds: ${pstore:-nothing}" test -z "$pstore"
	if [ $failed = 0 ]; then
		say "reset: sysrq b"
		sync
		echo b > /proc/sysrq-trigger
		check reset "still running after sysrq b" false
	fi
	result
	;;
reset:*)
	say "boot 4"
	check reset-shown "$(echo "$shown" | grep '^last restart:')" sh -c "echo \"\$1\" | grep -q '^last restart: reset (boot '" - "$shown"
	resets=$(grep -l 'sysrq: Resetting' "$crashes"/*/console-ramoops-0 2> /dev/null | grep -c .)
	check reset-kept "$resets console(s) of the reset boot under $crashes" test "$resets" = 1
	check pstore-emptied "pstore holds: ${pstore:-nothing}" test -z "$pstore"
	check no-watchdog-record "$wd: $(cat $wd/identity 2>&1), bootstatus $(cat $wd/bootstatus 2>&1)" test "$(cat $wd/bootstatus 2> /dev/null)" = 0
	if [ $failed = 0 ]; then
		# PID 1 sets the watchdog to 10 s and lets go of it, as
		# RuntimeWatchdogSec= would; the subshell holds it open and
		# never pings. A failed open ends only the subshell.
		say "watchdog: 10 s, no ping"
		runtime() { busctl set-property org.freedesktop.systemd1 /org/freedesktop/systemd1 org.freedesktop.systemd1.Manager RuntimeWatchdogUSec t "$1"; }
		runtime 10000000 && runtime 0
		sync
		(exec 3> /dev/watchdog0 && sleep 60 && printf V >&3)
		check watchdog-reset "still running 60 s after the watchdog's last ping" false
	fi
	result
	;;
watchdog:*)
	say "boot 5"
	check watchdog-shown "$(echo "$shown" | grep '^last restart:')" sh -c "echo \"\$1\" | grep -q '^last restart: watchdog (reset by i6300ESB timer) '" - "$shown"
	check watchdog-record "$wd: bootstatus $(cat $wd/bootstatus 2>&1)" test "$(cat $wd/bootstatus 2> /dev/null)" = 32
	check pstore-emptied "pstore holds: ${pstore:-nothing}" test -z "$pstore"
	result
	;;
*)
	check reason "last restart: ${last:-none}, $panics panic(s) kept" false
	result
	;;
esac
