#!/bin/sh
# The Shell's watchdog on the emulator (phone-shellwatchdog-test.service,
# run by yocto/qemu-shellwatchdog.sh): one phone.gui=1 boot, the Shell
# under phone-display.service as on a phone, nothing of the test's own
# kept on the disk. Checks, each reported as
# "PHONE-SHELLWATCHDOG-TEST: <case>: PASS|FAIL (<detail>)":
#   1. The Shell stopped (SIGSTOP) is ended by systemd's watchdog
#      (WatchdogSec), not before its minute, and started again.
#   2. ExecStopPost's phone-lastboot shell-stopped kept the stop: the
#      newest in crashes/shell.json is the watchdog's, of this boot.
#   3. The new Shell read it, marked it told and showed the notice once
#      (its log, which every Shell of the boot appends to).
#   4. A clean restart after it (systemctl restart: the Shell's status
#      143, SuccessExitStatus) keeps and tells nothing.
# Then the stop and the told mark are removed; power off.
unit=phone-display.service
state=/var/lib/phone
told=$state/shell/shell-restart-told
shell_log=/run/phone/shell.log
boot=$(cat /proc/sys/kernel/random/boot_id)
failed=0
# tell <line>: the line for the host, straight to the console as the next
# line of this boot's console file (console-file: the host takes out a
# kernel line printed inside one). say <text>: "PHONE-SHELLWATCHDOG-TEST: <text>".
said=/run/shellwatchdog-test.txt
name=shellwatchdog-$(cut -c1-8 /proc/sys/kernel/random/uuid).txt
: > $said
tell() {
	from=$(($(wc -l < $said) + 1))
	echo "$1" >> $said
	/usr/libexec/phone/console-file "$name" $said $from > /dev/console
}
say() { tell "PHONE-SHELLWATCHDOG-TEST: $*"; }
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
	journalctl -b -u $unit -o short-monotonic --no-pager 2> /dev/null |
		grep -a -E 'Watchdog timeout|SIGABRT|Main process exited|Scheduled restart|phone-lastboot' | tail -n 20 |
		while read -r l; do say "journal: $l"; done
	grep -a 'restart: ' $shell_log 2> /dev/null | tail -n 6 | while read -r l; do say "shell.log: $l"; done
	if [ $failed = 0 ]; then
		tell "PHONE-SHELLWATCHDOG-TEST-RESULT: PASS"
	else
		tell "PHONE-SHELLWATCHDOG-TEST-RESULT: FAIL"
	fi
	systemctl poweroff
	exit 0
}
sec() { cut -d. -f1 /proc/uptime; }
# wait_for <seconds> <command>...: until the command succeeds, at most
# that long.
wait_for() {
	end=$(($(sec) + $1))
	shift
	until "$@"; do
		[ "$(sec)" -lt $end ] || return 1
		sleep 2
	done
}
# lines <regexp>: how many of the unit's lines in this boot match it
# (the Shell's output, ExecStopPost's, systemd's about the unit).
lines() { journalctl -b -u $unit -o cat --no-pager 2> /dev/null | grep -a -c -E -- "$1"; }
# logged <regexp>: how many of the Shell's log lines in this boot match it.
logged() { n=$(grep -a -c -E -- "$1" $shell_log 2> /dev/null); echo "${n:-0}"; }
ready() { [ "$(lines PHONE-GUI-READY)" -gt "$1" ]; }
main_pid() { systemctl show -p MainPID --value $unit; }
restarts() { systemctl show -p NRestarts --value $unit; }
# systemd restarted it (Restart=) since there were $n restarts.
restarted() { [ "$(restarts)" -gt "$n" ]; }
# The stops phone-lastboot keeps, newest first.
stops() { phone-lastboot show 2> /dev/null | grep '^shell stopped:'; }
# A Shell other than $pid runs and has printed one more PHONE-GUI-READY
# than $up.
started() { p=$(main_pid) && [ "$p" != 0 ] && [ "$p" != "$pid" ] && ready "$up"; }

say "boot $boot"
if ! wait_for 600 ready 0; then
	check up "no PHONE-GUI-READY from $unit in 600 s: $(systemctl is-active $unit)" false
	result
fi
pid=$(main_pid) up=$(lines PHONE-GUI-READY) n=$(restarts) kept=$(stops | grep -c .)
say "the Shell is up: pid $pid, $n restarts, $kept stops kept"

# 1. Stopped, it no longer pets the watchdog; systemd aborts it a minute
# after the last pet (SIGABRT with SIGCONT, SIGKILL after TimeoutAbortSec).
kill -STOP "$pid"
t0=$(sec)
wait_for 10 grep -q '^State:.*stopped' /proc/"$pid"/status
check stopped "$(grep '^State:' /proc/"$pid"/status)" grep -q '^State:.*stopped' /proc/"$pid"/status
if ! wait_for 180 restarted; then
	check restarted "not restarted within 180 s: pid $(main_pid), $(restarts) restarts, $(systemctl is-active $unit)" false
	result
fi
took=$(($(sec) - t0))
check watchdog "systemd: $(lines 'Watchdog timeout') watchdog timeout line(s)" test "$(lines 'Watchdog timeout')" -ge 1
check minute "restarted $took s after the stop: WatchdogSec=60s" test "$took" -ge 55
if ! wait_for 240 started; then
	check restarted "no PHONE-GUI-READY of a new Shell within 240 s: pid $(main_pid), $(systemctl is-active $unit)" false
	result
fi
check restarted "a new Shell up $(($(sec) - t0)) s after the stop: pid $(main_pid), $(restarts) restarts" true

# 2. ExecStopPost with $SERVICE_RESULT=watchdog.
last=$(stops | head -n 1)
check stop-post "phone-lastboot: $(lines 'phone-lastboot: the Shell stopped: watchdog') line(s) of the watchdog's stop" \
	test "$(lines 'phone-lastboot: the Shell stopped: watchdog')" = 1
check kept "$(stops | grep -c .) stop(s) kept, newest: ${last:-none}" sh -c \
	'test "$1" = "$2" && case $3 in "shell stopped: watchdog ("*", boot $4") ;; *) exit 1 ;; esac' - \
	"$(stops | grep -c .)" "$((kept + 1))" "$last" "$boot"

# 3. The new Shell read it as it started (before its PHONE-GUI-READY),
# marked it told, and shows the notice once the boot animation is over.
found=$(logged 'restart: systemd restarted the Shell after it stopped at .*: watchdog \(')
check read "the new Shell's restart line(s): $found" test "$found" = 1
check told-mark "$told: $(cat $told 2>&1)" grep -q "^$boot " $told
shown() { [ "$(logged 'restart: told: ')" -ge 1 ]; }
if [ "$found" = 1 ]; then
	wait_for 120 shown
fi
check told "notice shown $(logged 'restart: told: ') time(s): $(grep -a -o 'restart: told: .*' $shell_log 2> /dev/null | head -n 1)" \
	test "$(logged 'restart: told: ')" = 1

# 4. A clean restart: $SERVICE_RESULT=success keeps nothing, and the Shell
# after it finds the stop told.
# The image's busybox has no cksum: the file itself is compared.
was=$(cat $state/crashes/shell.json 2>&1)
pid=$(main_pid) up=$(lines PHONE-GUI-READY)
systemctl restart --no-block $unit
if wait_for 240 started; then
	check clean-restart "a new Shell: pid $(main_pid)" true
	check clean-kept-nothing "$(stops | grep -c .) stop(s) kept, $(lines 'phone-lastboot: the Shell stopped') phone-lastboot line(s)" sh -c \
		'test "$1" = "$2" && test "$3" = 1' - "$(cat $state/crashes/shell.json 2>&1)" "$was" "$(lines 'phone-lastboot: the Shell stopped')"
	check clean-told-nothing "$(logged 'restart: systemd restarted the Shell') restart line(s), $(logged 'restart: told: ') notice(s)" sh -c \
		'test "$1" = 1 && test "$2" = 1' - "$(logged 'restart: systemd restarted the Shell')" "$(logged 'restart: told: ')"
else
	check clean-restart "no new Shell within 240 s: pid $(main_pid), $(systemctl is-active $unit)" false
fi

rm -f $state/crashes/shell.json $told
say "removed: $state/crashes/shell.json, $told"
result
