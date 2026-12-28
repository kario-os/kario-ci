#!/bin/sh
# A power-off's stop on the emulator (phone-stoptimeout-test.service, run
# by yocto/qemu-stoptimeout.sh): one phone.gui=1 boot, the services as on
# a phone. Once the Shell is up and the boot's jobs are done, it tells the
# host the manager's DefaultTimeoutStopUSec and each running service with
# its TimeoutStopUSec, writes "PHONE-STOPTIMEOUT-TEST: poweroff" to the
# kernel's log, whose time stamp is where the power-off starts, and runs
# systemctl poweroff as the Shell's power menu does. With
# phone.stoptimeout-test=stubborn a transient service that ignores SIGTERM
# (it and its children) runs too. The host times the rest from the
# kernel's lines: systemd.log_target=kmsg puts PID 1's Stopping and
# Stopped there.
mode=$(sed -n 's/.*phone\.stoptimeout-test=\([a-z]*\).*/\1/p' /proc/cmdline)
stubborn=phone-stoptimeout-stubborn.service
# tell <line>: the line for the host, straight to the console as the next
# line of this boot's console file (console-file: the host takes out a
# kernel line printed inside one). say <text>: "PHONE-STOPTIMEOUT-TEST: <text>".
said=/run/stoptimeout-test.txt
name=stoptimeout-$(cut -c1-8 /proc/sys/kernel/random/uuid).txt
: > $said
tell() {
	from=$(($(wc -l < $said) + 1))
	echo "$1" >> $said
	/usr/libexec/phone/console-file "$name" $said $from > /dev/console
}
say() { tell "PHONE-STOPTIMEOUT-TEST: $*"; }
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
ready() { journalctl -b -u phone-display.service -o cat --no-pager 2> /dev/null | grep -a -q PHONE-GUI-READY; }
# The boot's jobs still running but the targets' and this unit's own (the
# units after multi-user.target wait for this one).
queued() { systemctl list-jobs --no-legend 2> /dev/null | awk '$4 == "running" && $2 !~ /\.target$/ && $2 != "phone-stoptimeout-test.service"'; }
settled() { [ -z "$(queued)" ]; }

say "boot $(cat /proc/sys/kernel/random/boot_id), mode ${mode:-plain}"
wait_for 600 ready || say "no PHONE-GUI-READY from phone-display.service in 600 s: $(systemctl is-active phone-display.service)"
wait_for 300 settled || say "jobs still queued after 300 s: $(queued | tr '\n' ';')"
if [ "$mode" = stubborn ]; then
	systemd-run --quiet --unit=$stubborn --description=phone-stoptimeout-stubborn /bin/sh -c 'trap "" TERM; while :; do sleep 1; done'
	pid=$(systemctl show -p MainPID --value $stubborn)
	say "stubborn: $(systemctl is-active $stubborn), pid $pid, $(grep '^SigIgn:' /proc/"$pid"/status 2>&1)"
fi
say "default stop timeout: $(systemctl show -p DefaultTimeoutStopUSec --value)"
systemctl list-units --type=service --state=running --no-legend --plain 2> /dev/null | while read -r unit _; do
	say "running: $unit, stop timeout $(systemctl show -p TimeoutStopUSec --value "$unit")"
done
say "powering off"
echo "PHONE-STOPTIMEOUT-TEST: poweroff" > /dev/kmsg
systemctl poweroff
