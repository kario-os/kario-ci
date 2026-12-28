#!/bin/sh
# Power cuts in the middle of state writes on the emulator
# (phone-statecut-test.service, run by yocto/qemu-statecut.sh): a cut a
# boot. Each boot phone-statecut first checks what the last cut left, read
# as the phone's readers read it, and the lines go to the host; then it
# cuts the power at the next point (sysrq b: the machine resets at once,
# nothing synced). Once every point was cut and checked, the machine
# powers off. Lines for the host: "PHONE-STATECUT: <line>".
dir=/var/lib/phone/statecut
name=statecut-$(cut -c1-8 /proc/sys/kernel/random/uuid).txt
: > /run/statecut-test.txt
# tell <line>: the line for the host, straight to the console as the next
# line of this boot's console file (console-file: the host takes out a
# kernel line printed inside one).
tell() {
	from=$(($(wc -l < /run/statecut-test.txt) + 1))
	echo "PHONE-STATECUT: $1" >> /run/statecut-test.txt
	/usr/libexec/phone/console-file "$name" /run/statecut-test.txt $from > /dev/console
}
phone-statecut check $dir > /run/statecut-check.out 2>&1
tell "boot: check exited with $?"
while IFS= read -r l; do tell "$l"; done < /run/statecut-check.out
# What the system services' readers said of their own state files at this
# start, the services having run at the cut too (47-6t-checklist-part1.md §14.41
# step 4): told, not judged.
journalctl -b --no-pager -o cat | grep -a -e 'read the copy' -e 'damaged' -e 'cut short' | head -n 20 > /run/statecut-journal.out
while IFS= read -r l; do tell "journal: $l"; done < /run/statecut-journal.out
next=$(sed -n 's/^next: //p' /run/statecut-check.out)
if [ -n "$next" ]; then
	tell "cutting at $next"
	# The second lets the console send the lines whole before the cut.
	sleep 1
	phone-statecut cut $dir "$next" > /run/statecut-cut.out 2>&1
	while IFS= read -r l; do tell "$l"; done < /run/statecut-cut.out
	tell "cut $next: FAIL (still running after the power cut)"
fi
/usr/libexec/phone/console-file "$name" /run/statecut-test.txt end > /dev/console
systemctl poweroff
