#!/bin/sh
# watchdog-check.sh <selftest output>...: systemd's watchdog ended no phone-*
# unit in this boot (docs/17 §5.6) but the ones a selftest case hung on
# purpose, once a hang (the step unit-hang's PHONE-WATCHDOG-HUNG lines in
# the outputs). A unit that pets again after a restart has NRestarts and
# its Result counted afresh (RESTART_RESET=1, the next start), so only the
# journal still has the timeout. For each unit ended more often, its
# journal from the timeout (Go's stacks); the last line is
# PHONE-WATCHDOGS: PASS|FAIL (...).
if ! journalctl -b -q -n 1 _PID=1 -o cat --no-pager 2>/dev/null | grep -q .; then
	echo "PHONE-WATCHDOGS: FAIL (journalctl has no line of systemd's in this boot)"
	exit 1
fi
counts=$({
	journalctl -b -q _PID=1 -o cat --no-pager 2>/dev/null | grep -a -o -E '^phone-[^ :]+: Watchdog timeout' | sed 's/:.*/ fired/'
	cat "$@" 2>/dev/null | grep -a -o 'PHONE-WATCHDOG-HUNG: [^ ]*' | sed 's/^PHONE-WATCHDOG-HUNG: //; s/$/ hung/'
} | awk '{ n[$1 " " $2]++; u[$1] = 1 } END { for (x in u) print x, n[x " fired"] + 0, n[x " hung"] + 0 }' | sort)
bad="" units="" hung=""
while read -r unit fired held; do
	[ -n "$unit" ] || continue
	if [ "$fired" -gt "$held" ]; then
		bad="$bad $unit ($fired timeouts, $held hung on purpose)"
		units="$units $unit"
	elif [ "$fired" -gt 0 ]; then
		hung="$hung $unit"
	fi
done <<EOF
$counts
EOF
for unit in $units; do
	journalctl -b -q -u "$unit" -o short-monotonic --no-pager 2>&1 | grep -a -A 60 'Watchdog timeout' | head -n 200 | sed 's/^/phone-watchdogs: /'
done
if [ -n "$bad" ]; then
	echo "PHONE-WATCHDOGS: FAIL (systemd's watchdog ended:$bad)"
	exit 1
fi
echo "PHONE-WATCHDOGS: PASS (no watchdog timeout of a phone-* unit in this boot${hung:+ but of the ones cases hung on purpose:$hung})"
