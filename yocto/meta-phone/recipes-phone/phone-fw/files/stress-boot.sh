#!/bin/sh
# The low-memory stress run (phone.stress=<rounds> on the kernel command
# line; make yocto-stress boots the web image in 1 GB): stress.script's
# rounds of SMS, chat, photos, a video and an app's web pages over it (the
# chat sample's web view: a 1 GB phone has no browser), with music
# playing in the background, through the shell and the pixel renderer,
# while memory and each web process tree's peak are sampled every two
# seconds (reported, not judged). It passes when every step
# finished in its time, the shell's renderer never had to be restarted, no
# service, systemd's or the shell's own, was ended or restarted (systemd's
# journal and the shell's log say), and the kernel's OOM killer never
# had to act outside an app's own memory limit: the shell's low-memory
# killer ends background pages and apps first. Then it powers off.
export HOME=/tmp
rounds=$(sed -n 's/.*phone\.stress=\([0-9][0-9]*\).*/\1/p' /proc/cmdline)
[ -n "$rounds" ] || rounds=5
src=/usr/share/phone/stress.script
script=/tmp/stress.script
{
	sed '/^#round/,$d' "$src"
	i=1
	while [ "$i" -le "$rounds" ]; do
		sed '1,/^#round/d' "$src" | sed "s/{n}/$i/g"
		i=$((i + 1))
	done
} > "$script"

units="phone-telephonyd phone-pushd phone-pushgw phone-audiod phone-mediad phone-keystored phone-imed phone-chatsrv phone-storesrv phone-nfcd"
# NRestarts is information only: telephonyd, nfcd and the Shell have
# systemd count from naught again after a steady minute (RESTART_RESET=1),
# so a restart in the run can leave it as it was, and a restart just
# before the run can take it back to 0 in the run.
nrestarts() {
	for u in $units; do
		printf '%s=%s ' "$u" "$(systemctl show -p NRestarts --value "$u.service" 2>/dev/null)"
	done
}
# per: "<name> <times>, ..." of the names on its input, one a line.
per() {
	sort | uniq -c | awk '{ printf "%s%s %s", sep, $2, $1; sep = ", " }'
}
# restarted <since>: the units of $units systemd restarted by itself since
# then (epoch seconds), per, from its own "Scheduled restart job" lines,
# which no reset takes back.
restarted() {
	journalctl -b -q --since "@$1" _PID=1 -o cat --no-pager 2>/dev/null |
		grep -a -o -E '^[^ :]+\.service: Scheduled restart job' | sed 's/\.service:.*//' |
		awk -v units=" $units " 'index(units, " " $1 " ")' | per
}
before=$(nrestarts)
since=$(date +%s)
oom_before=$(dmesg | grep -c 'Out of memory')

# snapshot: where the memory and the pressure are, every group using more
# than 20 MB (its limit, how often it hit it, its pressure) and the biggest
# processes; the sampler keeps the latest for a failure's report.
snapshot() {
	echo "snapshot at $(cut -d' ' -f1 /proc/uptime) s"
	find /sys/fs/cgroup -name memory.current | while read -r f; do
		d=${f%/memory.current}
		cur=$(cat "$f")
		[ "$cur" -gt 20971520 ] || continue
		echo "cgroup ${d#/sys/fs/cgroup}: $((cur / 1048576)) MB of $(cat "$d/memory.max" 2>/dev/null); $(tr '\n' ' ' < "$d/memory.events" 2>/dev/null); $(sed -n 's/^full //p' "$d/memory.pressure" 2>/dev/null)"
	done
	for p in /proc/[0-9]*; do
		echo "$(awk '/^VmRSS:/ {print $2}' "$p/status" 2>/dev/null) kB $(cat "$p/comm" 2>/dev/null) $(cut -d: -f3 "$p/cgroup" 2>/dev/null)"
	done | sort -rn | head -n 12
}

# webpeaks: "<app> <memory.peak> <memory.max> <anon> <max events> <oom_kill>"
# of each web process tree's group (the Shell's app.<app>.web, or
# app-<app>.web-<pid>.scope), "-" for what the group lacks. memory.peak is
# the group's high-water mark: any sample after the peak has it; it counts
# the page cache, which the kernel takes back first at memory.max.
webpeaks() {
	find /sys/fs/cgroup -type d -name '*.web*' 2>/dev/null | while read -r d; do
		b=${d##*/}
		case $b in
		app.*.web) b=${b#app.} ;;
		app-*.web-*.scope) b=${b#app-}; b=${b%-*.scope} ;;
		*) continue ;;
		esac
		anon=$(awk '$1 == "anon" { print $2 }' "$d/memory.stat" 2>/dev/null)
		events=$(awk '$1 == "max" { m = $2 } $1 == "oom_kill" { k = $2 } END { if (NR) print m + 0, k + 0 }' "$d/memory.events" 2>/dev/null)
		echo "${b%.web} $(cat "$d/memory.peak" 2>/dev/null || cat "$d/memory.current" 2>/dev/null) $(cat "$d/memory.max" 2>/dev/null) ${anon:--} ${events:-- -}"
	done
}

sample() {
	n=0
	while [ ! -e /tmp/stress.stop ]; do
		mem=$(awk '/^MemAvailable:/ { a = $2 } /^SwapFree:/ { s = $2 } END { print a + 0, s + 0 }' /proc/meminfo)
		some=$(sed -n 's/^some avg10=\([0-9.]*\).*/\1/p' /proc/pressure/memory 2>/dev/null)
		full=$(sed -n 's/^full avg10=\([0-9.]*\).*/\1/p' /proc/pressure/memory 2>/dev/null)
		echo "$(cut -d' ' -f1 /proc/uptime) ${mem% *} ${some:--} ${full:--} ${mem#* }"
		webpeaks >> /tmp/web.peaks
		# The Shell logs into phone-shell's temporary directory, which goes
		# when it ends; a second name keeps the log.
		[ -e /tmp/stress-shell.log ] || ln /tmp/phone-selftest-*/run/shell.log /tmp/stress-shell.log 2>/dev/null
		n=$((n + 1))
		if [ $((n % 5)) = 0 ]; then
			snapshot >> /tmp/mem.snaps 2>&1
		fi
		sleep 2
	done
}
: > /tmp/web.peaks
rm -f /tmp/stress-shell.log /tmp/stress.stop
sample > /tmp/mem.log &
sampler=$!

start=$(cut -d. -f1 /proc/uptime)
/usr/bin/phone-shell --script "$script" --gui auto --pixel-dir /tmp/pixel --timeout-scale 4 > /tmp/stress.out 2>&1
rc=$?
end=$(cut -d. -f1 /proc/uptime)
# The sampler stops after its current sample, so the last snapshot is whole
# (on a loaded machine one takes seconds).
touch /tmp/stress.stop
wait "$sampler" 2>/dev/null

after=$(nrestarts)
during=$(restarted "$since")
journal=$(journalctl -b -q -n 1 _PID=1 -o cat --no-pager 2>/dev/null)
# A script's Shell runs services of its own (programs/shellcmd) beside
# systemd's, and restarts one that exits, up to a crash loop.
own=$(sed -n -E 's/.* ([^ ]+) exited \(.*\); restarting$/\1/p' /tmp/stress.out | per)
given_up=$(sed -n -E 's/.* ([^ ]+) ended [0-9]+ times within .*; not restarted again$/\1/p' /tmp/stress.out | per)
total=$(awk '/^MemTotal:/ {print $2}' /proc/meminfo)
min_avail=$(awk 'NR == 1 || $2 < m { m = $2 } END { print m + 0 }' /tmp/mem.log)
max_some=$(awk '$3 != "-" && $3 + 0 > m { m = $3 + 0 } END { print m + 0 }' /tmp/mem.log)
max_full=$(awk '$4 != "-" && $4 + 0 > m { m = $4 + 0 } END { print m + 0 }' /tmp/mem.log)
swap=$(awk '/^SwapTotal:/ {print $2}' /proc/meminfo)
min_swapfree=$(awk 'NR == 1 || $5 < m { m = $5 } END { print m + 0 }' /tmp/mem.log)
# zram's mm_stat (bytes): its pages' size, compressed, the memory it takes,
# its limit, the most it took; nothing where it held nothing (phone.zram=0).
zram=$(awk '$1 + $5 > 0 { printf "%d MB of pages in %d MB of memory (at most %d MB)", $1 / 1048576, $3 / 1048576, $5 / 1048576 }' \
	/sys/block/zram0/mm_stat 2>/dev/null)
log=/tmp/stress-shell.log
[ -e "$log" ] || log=/dev/null
pages=$(grep -c 'ending the pages of background app' "$log")
apps=$(grep -c 'ending background app' "$log")
revived=$(grep -c 'started again from its tombstone' "$log")
limits=$(grep -c 'killed for its memory limit' "$log")
renderer=$(grep -c 'renderer restarted:' "$log")
# A group's counters start again with each new web process tree: the most of
# one tree's group.
web=$(awk '{ if (!($1 in p) || $2 + 0 > p[$1]) p[$1] = $2 + 0; m[$1] = $3
		if ($4 ~ /^[0-9]+$/ && $4 + 0 >= an[$1]) an[$1] = $4 + 0
		if ($5 ~ /^[0-9]+$/) { if ($5 + 0 > ev[$1]) ev[$1] = $5 + 0; if ($6 + 0 > ok[$1]) ok[$1] = $6 + 0; seen[$1] = 1 } }
	END { for (a in p) { printf "%s%s %d MB", sep, a, p[a] / 1048576; if (m[a] ~ /^[0-9]+$/) printf " of %d MB", m[a] / 1048576
		if (a in an) printf " (anonymous sampled up to %d MB", an[a] / 1048576
		if (seen[a]) printf "%s at its limit %d times, OOM kills %d", ((a in an) ? ";" : " ("), ev[a], ok[a]
		if ((a in an) || seen[a]) printf ")"
		sep = ", " } }' /tmp/web.peaks)
web_starts=$(sed -n -E 's/.* web process for ([^ :]+): pid [0-9]+ .*/\1/p' "$log" | per)
web_ends=$(grep -c 'its web process ended' "$log")
oom=$(( $(dmesg | grep -c 'Out of memory') - oom_before ))
# The kernel's kills inside an app's cgroup are that app's own limit.
oom_system=$(dmesg | grep 'Out of memory' | tail -n "$oom" 2>/dev/null | grep -vc 'memory cgroup out of memory')
[ "$oom" -gt 0 ] || oom_system=0

ok=1
[ "$rc" = 0 ] || ok=0
[ "$renderer" = 0 ] || ok=0
[ -z "$during" ] || ok=0
[ -n "$journal" ] || ok=0
[ -z "$own$given_up" ] || ok=0
[ "$oom_system" = 0 ] || ok=0
[ "$log" != /dev/null ] || ok=0
{
	echo "PHONE-STRESS-BEGIN"
	echo "rounds: $rounds in $((end - start)) s; script exit code $rc"
	echo "memory: total $((total / 1024)) MB, lowest available $((min_avail / 1024)) MB"
	echo "pressure (avg10, %): some up to $max_some, full up to $max_full"
	if [ "${swap:-0}" -gt 0 ]; then
		echo "swap: $((swap / 1024)) MB, used up to $(((swap - min_swapfree) / 1024)) MB"
	else
		echo "swap: none"
	fi
	[ -z "$zram" ] || echo "zram at the end: $zram"
	if [ "$log" = /dev/null ]; then
		echo "the Shell's log: not found (no phone-selftest-*/run/shell.log in /tmp while it ran); its counts below are unknown"
	else
		echo "the Shell's log: $(wc -l < "$log") lines"
	fi
	echo "low-memory killer: $pages background pages and $apps background apps ended"
	echo "apps started again from their tombstones: $revived"
	echo "apps killed at their own memory limit: $limits; kernel OOM kills outside them: $oom_system"
	echo "renderer restarts: $renderer"
	echo "web process trees, their groups' memory.peak: ${web:-none seen}"
	echo "web processes started: ${web_starts:-none}; ended under a page: $web_ends"
	grep -a -E ' web process for [^ ]+: pid [0-9]+ ' "$log" | tail -n 3
	if [ -z "$journal" ]; then
		echo "service restarts: unknown (journalctl has no line of systemd's in this boot)"
	else
		echo "service restarts in the run (systemd's journal): ${during:-none}"
	fi
	echo "the Shell's own services restarted: ${own:-none}${given_up:+; not restarted again: $given_up}"
	echo "NRestarts before: $before"
	echo "NRestarts after:  $after"
	grep -E 'PASS|FAIL|line [0-9]+' /tmp/stress.out | tail -40
	if [ "$ok" = 0 ]; then
		# The failing step with its screen, then the end of the logs.
		sed -n '/^  line [0-9]*:/,/^  processes:/p' /tmp/stress.out
		tail -60 /tmp/stress.out
		# Every app and web process started and ended, and why.
		grep -a -E 'spawned|exited|ended|stopped|killed|tombstone|memory (tight|low)|memory limit' "$log" | tail -80
		dmesg | grep -A3 'Out of memory' | tail -20
		# The services behind messages and pushes log to the journal.
		journalctl -b --no-pager -o short-monotonic -u phone-chatsrv -u phone-pushgw -u phone-pushd 2>&1 | tail -40
		awk '/^snapshot at/ { last = "" } { last = last $0 "\n" } END { printf "%s", last ? last : "no memory snapshot\n" }' /tmp/mem.snaps 2>/dev/null || echo 'no memory snapshot'
	fi
	echo "PHONE-STRESS-END"
	[ "$ok" = 1 ] && echo "PHONE-STRESS-RESULT: PASS" || echo "PHONE-STRESS-RESULT: FAIL"
} > /tmp/stress-report.txt
# A console file: the kernel's lines can land inside the report's
# (yocto/qemu-stress.sh, qemu-console.py report).
/usr/libexec/phone/console-file stress-report.txt /tmp/stress-report.txt > /dev/console
systemctl poweroff --no-block
