# Sourced by the QEMU harnesses here (inside kas-container): a run of
# runqemu that lasts as long as the machine works, however slow a busy host
# makes it, and is cut off only once the machine is stuck: nothing more on
# its console and nothing written to its disk for $qemu_quiet s, or still
# running after $qemu_cap s a boot. A fixed limit used to end such a run
# without a word (r154, 2026-12-23: an install cut off at 900 s, and only
# the checks of later boots said anything). The script says a cut-off as a
# failure in its own format, from $qemu_cut.
#
# The longest a harness's machine waits with neither is A's first try in
# qemu-ota.sh, its screen off 300 s after the shell started; the cap is
# ota.script's own wait for an install, 900 s at its --timeout-scale 4.
# A script whose machine waits longer quiet sets its own after sourcing
# (qemu-bench.sh).
qemu_quiet=600 qemu_cap=3600

# qemu_start [-n <boots>] [-i <input>] [-c] <name> <console log> <disk>
# <runqemu argument>...: the run started, its output appended to the log,
# <boots> boots in it (the system restarting by itself), its console's
# input read from <input> (else none); <disk> the image it writes, "" for
# none (a snapshot's writes go to a temporary file); -c: the arguments are
# QEMU's own command line, not runqemu's. $qemu_pid is the run's process,
# for kill and for what drives the machine; <name> names it in $qemu_cut.
qemu_start() {
	qemu_boots=1 qemu_in=/dev/null qemu_run=runqemu
	[ "$1" = -n ] && qemu_boots=$2 && shift 2
	[ "$1" = -i ] && qemu_in=$2 && shift 2
	[ "$1" = -c ] && qemu_run= && shift
	qemu_name=$1 qemu_log=$2 qemu_disk=$3
	shift 3
	[ -z "$qemu_run" ] || set -- "$qemu_run" "$@"
	qemu_began=$(date +%s)
	timeout $((qemu_cap * qemu_boots)) "$@" < "$qemu_in" >> "$qemu_log" 2>&1 &
	qemu_pid=$!
	qemu_watch &
	qemu_watcher=$!
}

# qemu_watch, in the background: once neither the console log nor the disk
# changed for $qemu_quiet s, the run ended and exit 3; exit 0 once the run
# is gone (qemu_end has waited for it).
qemu_watch() {
	qemu_seen='' qemu_still=$(date +%s)
	while kill -0 $qemu_pid 2> /dev/null; do
		sleep 1
		qemu_now="$(stat -c %s "$qemu_log" 2> /dev/null) $([ -z "$qemu_disk" ] || stat -c %Y "$qemu_disk" 2> /dev/null)"
		if [ "$qemu_now" != "$qemu_seen" ]; then
			qemu_seen=$qemu_now qemu_still=$(date +%s)
		elif [ $(($(date +%s) - qemu_still)) -ge "$qemu_quiet" ]; then
			kill $qemu_pid 2> /dev/null
			exit 3
		fi
	done
	exit 0
}

# qemu_end: waits for the run, and returns its exit status. $qemu_cut is
# empty when it ended by itself or by the script, else
#   the run of "<name>" cut off <n> s after it started: <why>
qemu_end() {
	wait $qemu_pid 2> /dev/null
	qemu_code=$?
	qemu_cut=
	wait $qemu_watcher
	[ $? != 3 ] || qemu_cut="nothing on its console${qemu_disk:+ and nothing written to its disk} for $qemu_quiet s"
	[ $qemu_code != 124 ] || [ -n "$qemu_cut" ] || qemu_cut="still running after its limit of $((qemu_cap * qemu_boots)) s"
	[ -z "$qemu_cut" ] || qemu_cut="the run of \"$qemu_name\" cut off $(($(date +%s) - qemu_began)) s after it started: $qemu_cut"
	return $qemu_code
}

# qemu_boot: qemu_start's arguments; the run to its end (qemu_end).
qemu_boot() {
	qemu_start "$@"
	qemu_end
}
