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
# killer ends background pages and apps first. The memory and the swap of
# the system's services, the Shell, the apps and each app's and its pages'
# group are sampled too, and the report says which groups' pages went to
# the swap (zram). phone.stress-script=<name>: the rounds of
# /usr/share/phone/<name>.script instead (webswitch.script: the sample
# sites, which the Shell loads from their directory, switched in turn).
# phone.watch-loop=1: the Shell's loop watchdog's lines in the report.
# After the rounds it checks what systemd's daemon-reload does to a frozen
# app scope's swap (reloadcheck). Then it powers off.
export HOME=/tmp
rounds=$(sed -n 's/.*phone\.stress=\([0-9][0-9]*\).*/\1/p' /proc/cmdline)
[ -n "$rounds" ] || rounds=5
name=$(sed -n 's/.*phone\.stress-script=\([a-z0-9-]*\).*/\1/p' /proc/cmdline)
src=/usr/share/phone/${name:-stress}.script
extra=
[ "$name" != webswitch ] || extra=/usr/share/phone/examples/websites
# phone.stress-swap=<how> (make yocto-stress STRESS_SWAP=), to measure
# what keeping the system's services and the Shell out of zram would do
# (17-app-sandbox.md §5.1): apps, memory.swap.max 0 on each of
# system.slice's groups but this run's and on the Shell's (noswap, kept so
# as the sampler goes), only the apps' groups swap; swappiness-<n>,
# vm.swappiness n instead of zram.sh's.
swaphow=$(sed -n 's/.*phone\.stress-swap=\([a-z0-9-]*\).*/\1/p' /proc/cmdline)
case $swaphow in
swappiness-*) echo "${swaphow#swappiness-}" > /proc/sys/vm/swappiness ;;
esac
# phone.web-min-mb=<MB> (make yocto-stress STRESS_WEB_MIN=): the least
# MemTotal apps' pages open with instead of the SKU's (17-app-sandbox.md
# §5.1); 0 lets them open with any, to see what a page does to a phone
# with too little memory.
webmin=$(sed -n 's/.*phone\.web-min-mb=\([0-9][0-9]*\).*/\1/p' /proc/cmdline)
[ -z "$webmin" ] || export PHONE_WEB_MIN_MB="$webmin"
# phone.pressure-trigger=<mode> (make yocto-stress PRESSURE_TRIGGER=): what
# the memory pressure trigger counts for in the Shell's low-memory levels
# (17-app-sandbox.md §5.1): tight (the default), wake, tight-under-25.
trigger=$(sed -n 's/.*phone\.pressure-trigger=\([a-z0-9-]*\).*/\1/p' /proc/cmdline)
[ -z "$trigger" ] || export PHONE_PRESSURE_TRIGGER="$trigger"
# phone.watch-loop=1 (make yocto-stress STRESS_WATCH_LOOP=1): the Shell's
# loop watchdog in this run too (PHONE_WATCH_LOOP=1; a phone's Shell has it
# always): where its loop stands when it has not turned for 5 s, every 5 s
# until it turns, in its log (17-app-sandbox.md §5.1).
watchloop=$(sed -n 's/.*phone\.watch-loop=\([0-9]\).*/\1/p' /proc/cmdline)
[ "$watchloop" = 1 ] || watchloop=
[ -z "$watchloop" ] || export PHONE_WATCH_LOOP=1
script=/tmp/stress.script
# script_pre: the script's lines before its #round line; script_round: those
# after it (#round may be its first line).
script_pre() { awk '/^#round/ { exit } 1' "$src"; }
script_round() { awk 'r; /^#round/ { r = 1 }' "$src"; }
{
	script_pre
	i=1
	while [ "$i" -le "$rounds" ]; do
		script_round | sed "s/{n}/$i/g"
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

# The run's service's group, which the Shell takes as its delegated group
# (moving this script into its shell group).
base=$(sed -n 's/^0:://p' /proc/self/cgroup)
base=/sys/fs/cgroup${base%/shell}

# cgsample <the run's service's group>: "<group> <memory.current>
# <memory.swap.current>" in kB (- where the kernel has no such file) of
# the system's services (system.slice less this run's service), the Shell
# (its group: it and its own services), the apps (the rest of the run's
# service: the apps' and their pages' groups), and each app's and its
# pages' group (app.<id>, app.<id>.web; an app scope's, phone-apps.slice,
# by its app).
cgsample() {
	cg_kb() {
		v=$(cat "$1" 2>/dev/null)
		case $v in "" | *[!0-9]*) echo - ;; *) echo $((v / 1024)) ;; esac
	}
	cg_less() {
		if [ "$1" = - ] || [ "$2" = - ]; then echo -; else echo $(($1 - $2)); fi
	}
	svc_c=$(cg_kb "$1/memory.current")
	svc_s=$(cg_kb "$1/memory.swap.current")
	sh_c=$(cg_kb "$1/shell/memory.current")
	sh_s=$(cg_kb "$1/shell/memory.swap.current")
	echo "system $(cg_less "$(cg_kb /sys/fs/cgroup/system.slice/memory.current)" "$svc_c") $(cg_less "$(cg_kb /sys/fs/cgroup/system.slice/memory.swap.current)" "$svc_s")"
	echo "shell $sh_c $sh_s"
	echo "apps $(cg_less "$svc_c" "$sh_c") $(cg_less "$svc_s" "$sh_s")"
	for d in "$1"/app.* /sys/fs/cgroup/phone.slice/phone-apps.slice/app-*.scope; do
		[ -d "$d" ] || continue
		b=${d##*/}
		case $b in
		app.*) b=${b#app.} ;;
		*) b=${b#app-}; b=${b%-*.scope} ;;
		esac
		echo "$b $(cg_kb "$d/memory.current") $(cg_kb "$d/memory.swap.current")"
	done
}

# noswap <the run's service's group>: phone.stress-swap=apps's limits.
noswap() {
	for d in /sys/fs/cgroup/system.slice/*/ "$1/shell/"; do
		d=${d%/}
		[ "$d" != "$1" ] && [ -e "$d/memory.swap.max" ] || continue
		[ "$(cat "$d/memory.swap.max")" = 0 ] || echo 0 > "$d/memory.swap.max"
	done
}

# live <uptime> <available kB> <some> <full> <the apps' some> <the apps'
# full>: the sample on the console, every 10 s while the run goes on (and
# the snapshot every minute): a run stuck in reclaim never gets to its
# report, and the journal is stuck with it (2026-12-19: 485 MB without
# zram). The memory of the system's services, the Shell and the apps' part,
# the three app groups holding the most, and the Shell's last low-memory
# line.
live() {
	parts=$(awk '$2 == "system" || $2 == "shell" || $2 == "apps" { printf "%s%s %s MB", sep, $2, $3 == "-" ? "-" : int($3 / 1024); sep = ", " }' /tmp/swap.now)
	top=$(awk '$2 != "system" && $2 != "shell" && $2 != "apps" && $3 != "-" { print $3, $2 }' /tmp/swap.now | sort -rn | head -n 3 |
		awk '{ printf "%s%s %d MB", sep, $2, $1 / 1024; sep = ", " }')
	last=$(grep -a -E 'memory (tight|low) \(' /tmp/stress-shell.log 2>/dev/null | tail -n 1)
	[ -z "$last" ] || last="; the Shell's last low-memory line: $last"
	echo "phone-stress: $1 s: available $(($2 / 1024)) MB; memory pressure (avg10, %) some $3 full $4, the apps' group some $5 full $6; memory: $parts${top:+ (most: $top)}$last"
}

sample() {
	n=0
	while [ ! -e /tmp/stress.stop ]; do
		mem=$(awk '/^MemAvailable:/ { a = $2 } /^SwapFree:/ { s = $2 } END { print a + 0, s + 0 }' /proc/meminfo)
		some=$(sed -n 's/^some avg10=\([0-9.]*\).*/\1/p' /proc/pressure/memory 2>/dev/null)
		full=$(sed -n 's/^full avg10=\([0-9.]*\).*/\1/p' /proc/pressure/memory 2>/dev/null)
		# The apps' group: the Shell's delegated group, whose pressure the
		# low-memory cleanup acts on (17-app-sandbox.md §5.1).
		asome=$(sed -n 's/^some avg10=\([0-9.]*\).*/\1/p' "$base/memory.pressure" 2>/dev/null)
		afull=$(sed -n 's/^full avg10=\([0-9.]*\).*/\1/p' "$base/memory.pressure" 2>/dev/null)
		t=$(cut -d' ' -f1 /proc/uptime)
		[ "$swaphow" != apps ] || noswap "$base"
		echo "$t ${mem% *} ${some:--} ${full:--} ${mem#* } ${asome:--} ${afull:--}"
		cgsample "$base" | sed "s/^/$t /" > /tmp/swap.now
		cat /tmp/swap.now >> /tmp/swap.groups
		webpeaks >> /tmp/web.peaks
		# The Shell logs into phone-shell's temporary directory, which goes
		# when it ends; a second name keeps the log.
		[ -e /tmp/stress-shell.log ] || ln /tmp/phone-selftest-*/run/shell.log /tmp/stress-shell.log 2>/dev/null
		n=$((n + 1))
		if [ $((n % 5)) = 0 ]; then
			snapshot > /tmp/mem.snap 2>&1
			cat /tmp/mem.snap >> /tmp/mem.snaps
			live "$t" "${mem% *}" "${some:--}" "${full:--}" "${asome:--}" "${afull:--}" >> /dev/console
			[ $((n % 30)) != 0 ] || sed 's/^/phone-stress: /' /tmp/mem.snap >> /dev/console
		fi
		sleep 2
	done
}

# psilive: the root's and the apps' group's memory pressure lines on the
# console every 5 s, with the shell's own commands only: in a run stuck in
# reclaim each new process waits for its pages, and the sampler's lines
# stopped (2026-12-21, 485 MB without zram: one or two in 15 minutes).
psilive() {
	rm -f /tmp/stress.tick
	mkfifo /tmp/stress.tick 2>/dev/null
	while [ ! -e /tmp/stress.stop ]; do
		read -r up _ < /proc/uptime
		r=
		if [ -r /proc/pressure/memory ]; then
			while read -r l; do r="$r, $l"; done < /proc/pressure/memory
		fi
		a=
		if [ -r "$base/memory.pressure" ]; then
			while read -r l; do a="$a, $l"; done < "$base/memory.pressure"
		fi
		echo "phone-stress: psi at $up s: root${r#,}; the apps' group${a#,}" >> /dev/console
		# busybox's read -t ends with 1 when the time is up, bash's above
		# 128; a sh without -t (dash) ends with 2.
		if [ -p /tmp/stress.tick ]; then
			read -r -t 5 _ <> /tmp/stress.tick 2>/dev/null
			[ $? != 2 ] || sleep 5
		else
			sleep 5
		fi
	done
}
: > /tmp/web.peaks
: > /tmp/swap.groups
rm -f /tmp/stress-shell.log /tmp/stress.stop
sample > /tmp/mem.log &
sampler=$!
psilive &
psi=$!

start=$(cut -d. -f1 /proc/uptime)
/usr/bin/phone-shell --script "$script" ${extra:+--extra-apps "$extra"} --gui auto --pixel-dir /tmp/pixel --timeout-scale 4 > /tmp/stress.out 2>&1
rc=$?
end=$(cut -d. -f1 /proc/uptime)
# The sampler stops after its current sample, so the last snapshot is whole
# (on a loaded machine one takes seconds).
touch /tmp/stress.stop
wait "$sampler" "$psi" 2>/dev/null

# reloadcheck: what systemd's daemon-reload leaves of a frozen app scope's
# swap (17-app-sandbox.md §5.1). Two scopes made as the Shell makes an
# app's on the phone (phone-apps.slice, MemorySwapMax=0), both frozen; the
# first opened to the swap in its group's file, as cgroups.freeze does, the
# second through systemd (set-property --runtime, D-Bus's
# SetUnitProperties); then a daemon-reload. Says what each group's
# memory.swap.max and cgroup.freeze held before it and after. Each step
# waits for what it reads, up to 120 s (a guest on a loaded host is slow):
# a scope's process in its group, the property in its group's file
# (systemd answers SetUnitProperties before it writes the group), the
# reload's answer (sent once systemd has written every unit's group
# again). How long each took goes to the console.
held() {
	echo "$(cat "$g_file/memory.swap.max") $(cat "$g_file/cgroup.freeze") $(cat "$g_property/memory.swap.max") $(cat "$g_property/cgroup.freeze")"
}
# running <pid>: the process is there and has not ended (a zombie has).
running() {
	case $(awk '$1 == "State:" { print $2 }' "/proc/$1/status" 2>/dev/null) in
	"" | Z) return 1 ;;
	esac
}
# since <uptime>: the seconds from then to now.
since() {
	awk -v t0="$1" '{ printf "%.1f", $1 - t0 }' /proc/uptime
}
reloadcheck() {
	if ! command -v systemd-run > /dev/null; then
		echo "not checked (no systemd-run)"
		return
	fi
	t0=$(cut -d' ' -f1 /proc/uptime)
	pids=
	for how in file property; do
		systemd-run --quiet --scope --unit="phone-reloadcheck-$how" --slice=phone-apps.slice -p MemorySwapMax=0 sleep 1000 > /dev/null 2>&1 &
		pids="$pids $!"
	done
	said=
	# shellcheck disable=SC2086 # a pid a scope
	set -- $pids
	for how in file property; do
		pid=$1
		shift
		i=0
		while :; do
			g=$(systemctl show -p ControlGroup --value "phone-reloadcheck-$how.scope" 2>/dev/null)
			[ -n "$g" ] && [ -n "$(cat "/sys/fs/cgroup$g/cgroup.procs" 2>/dev/null)" ] && break
			g=
			# systemd-run ends at once when systemd refuses the scope
			running "$pid" && [ "$i" -lt 120 ] || break
			sleep 1
			i=$((i + 1))
		done
		if [ -z "$g" ] || [ ! -e "/sys/fs/cgroup$g/memory.swap.max" ]; then
			said="not checked (the scope phone-reloadcheck-$how did not start, or has no memory.swap.max)"
			break
		fi
		case $how in
		file) g_file=/sys/fs/cgroup$g ;;
		*) g_property=/sys/fs/cgroup$g ;;
		esac
	done
	up=$(since "$t0")
	if [ -z "$said" ]; then
		echo 1 > "$g_file/cgroup.freeze"
		echo max > "$g_file/memory.swap.max"
		echo 1 > "$g_property/cgroup.freeze"
		t0=$(cut -d' ' -f1 /proc/uptime)
		systemctl set-property --runtime phone-reloadcheck-property.scope MemorySwapMax=infinity
		i=0
		while [ "$(cat "$g_property/memory.swap.max")" != max ] && [ "$i" -lt 120 ]; do
			sleep 1
			i=$((i + 1))
		done
		applied=$(since "$t0")
		before=$(held)
		t0=$(cut -d' ' -f1 /proc/uptime)
		systemctl daemon-reload
		answer=$?
		echo "phone-stress: daemon-reload check: the scopes up after $up s, MemorySwapMax=infinity in its group after $applied s, the reload answered after $(since "$t0") s" >> /dev/console
		if [ "$answer" = 0 ]; then
			# shellcheck disable=SC2046 # its eight words
			set -- $before $(held)
			said="written into the group, as the Shell does: memory.swap.max $1 -> $5, cgroup.freeze $2 -> $6; set through systemd (MemorySwapMax=infinity): memory.swap.max $3 -> $7, cgroup.freeze $4 -> $8"
		else
			said="not checked (the daemon-reload exited with $answer)"
		fi
		echo 0 > "$g_file/cgroup.freeze"
		echo 0 > "$g_property/cgroup.freeze"
	fi
	systemctl stop phone-reloadcheck-file.scope phone-reloadcheck-property.scope 2>/dev/null
	# shellcheck disable=SC2086 # a pid a scope
	kill $pids 2>/dev/null
	wait $pids 2>/dev/null
	echo "$said"
}
reload=$(reloadcheck)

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
apps_some=$(awk '$6 != "" && $6 != "-" && $6 + 0 > m { m = $6 + 0 } END { print m + 0 }' /tmp/mem.log)
apps_full=$(awk '$7 != "" && $7 != "-" && $7 + 0 > m { m = $7 + 0 } END { print m + 0 }' /tmp/mem.log)
# zram's mm_stat (bytes): its pages' size, compressed, the memory it takes,
# its limit, the most it took; nothing where it held nothing (phone.zram=0).
zram=$(awk '$1 + $5 > 0 { printf "%d MB of pages in %d MB of memory (at most %d MB)", $1 / 1048576, $3 / 1048576, $5 / 1048576 }' \
	/sys/block/zram0/mm_stat 2>/dev/null)
# The most each group held and had swapped at a sample, in MB (- for a
# group never read): whose pages went to the swap; the apps' groups that
# swapped, the most first.
bygroup=$(awk '{ if (!($2 in seen)) { seen[$2] = 1; names[++n] = $2 }
		if ($3 != "-") { hc[$2] = 1; if ($3 + 0 > cur[$2]) cur[$2] = $3 + 0 }
		if ($4 != "-") { counted = 1; if ($4 + 0 > sw[$2]) sw[$2] = $4 + 0 } }
	function mb(k) { return (k in hc) ? sprintf("%d", cur[k] / 1024) : "-" }
	END { if (!n) { print "memory by group: no samples"; exit }
		printf "memory by group, most sampled (MB): system services %s, the Shell %s, apps %s\n", mb("system"), mb("shell"), mb("apps")
		if (!counted) { print "swap by group: not counted (the groups have no memory.swap.current)"; exit }
		apps = ""
		for (k = 1; k <= n; k++) {
			best = ""
			for (i = 1; i <= n; i++) { a = names[i]
				if (a == "system" || a == "shell" || a == "apps" || (a in done) || !(sw[a] > 0)) continue
				if (best == "" || sw[a] > sw[best]) best = a }
			if (best == "") break
			done[best] = 1
			apps = apps sprintf("%s%s %.1f", apps == "" ? "" : ", ", best, sw[best] / 1024)
		}
		printf "swap by group, most sampled (MB): system services %.1f, the Shell %.1f, apps %.1f (%s)\n", sw["system"] / 1024, sw["shell"] / 1024, sw["apps"] / 1024, apps == "" ? "no app group swapped" : apps }' /tmp/swap.groups)
# Each whole round's time: the times of its cases the Shell finished,
# summed (those before the rounds left out).
pre=$(script_pre | grep -c '^== ')
each=$(script_round | grep -c '^== ')
round_times=$(awk -v pre="$pre" -v each="$each" '/^(PASS|FAIL|SKIP)  .*  \([0-9.]+s\)$/ { t = $NF; gsub(/[()s]/, "", t)
		if (++i <= pre || each == 0) next
		sum += t
		if ((i - pre) % each == 0) { printf "%s%.1f", sep, sum; sep = ", "; sum = 0 } }' /tmp/stress.out)
log=/tmp/stress-shell.log
[ -e "$log" ] || log=/dev/null
pages=$(grep -c 'ending the pages of background app' "$log")
apps=$(grep -c 'ending background app' "$log")
# The cleanup's last step: the foreground app's pages, every task stalled
# on memory together most of the time with nothing else left (lowmem.go).
last_step=$(grep -a 'ending the pages of foreground app' "$log")
# The loop's watchdog (phone.watch-loop=1, loopwatch.go): each time the
# loop stuck, where it stood, and when it turned again.
loop_lines=$(grep -a -E 'loop: (has not turned for|still has not turned after|turned again after) ' "$log")
loop_stops=$(printf '%s\n' "$loop_lines" | grep -c 'loop: has not turned for ')
# Pages the Shell did not open for the phone's memory (MemTotal under the
# least for pages, browsermem.go).
refused=$(grep -c 'not started: MemTotal [0-9]* MB, pages need' "$log")
# Each end's reason, its line in the Shell's log: the level, the memory
# available and the pressure then. Those with 15% or more of the memory
# still available (the tight line) came from the pressure alone, its
# trigger or 10% of the time stalled (lowmem.go): memory the kernel, or
# zram, could still have given.
reasons=$(grep -a -E 'memory (tight|low) \(available [0-9]+ of [0-9]+ kB.*: ending (the pages of )?background app ' "$log")
by_pressure=$(printf '%s\n' "$reasons" | sed -n -E 's/.*\(available ([0-9]+) of ([0-9]+) kB.*/\1 \2/p' |
	awk '$1 * 100 >= $2 * 15 { n++ } END { print n + 0 }')
# Those the trigger's firing alone made tight, and what it counts for
# (phone.pressure-trigger=, the Shell's line at its start).
by_trigger=$(printf '%s\n' "$reasons" | grep -c 'tight for the pressure trigger alone')
trigger_said=$(grep -a -o -m 1 'memory pressure trigger on [^ ]*: some .*' "$log")
[ -n "$trigger_said" ] || trigger_said="memory pressure trigger: none (the Shell's log has no line of it)"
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
	echo "script: ${name:-stress}.script${extra:+, apps from $extra}"
	echo "rounds: $rounds in $((end - start)) s; script exit code $rc"
	echo "round times (s, each whole round's cases): ${round_times:-no whole round}"
	echo "memory: total $((total / 1024)) MB, lowest available $((min_avail / 1024)) MB"
	echo "pressure (avg10, %): some up to $max_some, full up to $max_full"
	echo "pressure of the apps' group (avg10, %): some up to $apps_some, full up to $apps_full"
	if [ "${swap:-0}" -gt 0 ]; then
		echo "swap: $((swap / 1024)) MB, used up to $(((swap - min_swapfree) / 1024)) MB"
	else
		echo "swap: none"
	fi
	if [ "$swaphow" = apps ]; then
		who="the apps' groups only (phone.stress-swap=apps: the system's services and the Shell at memory.swap.max 0)"
	else
		who="the system's services, the Shell and the frozen apps' groups"
	fi
	echo "swap for: $who; vm.swappiness $(cat /proc/sys/vm/swappiness 2>/dev/null || echo -)"
	[ -z "$zram" ] || echo "zram at the end: $zram"
	echo "$bygroup"
	echo "daemon-reload over frozen app scopes: $reload"
	if [ "$log" = /dev/null ]; then
		echo "the Shell's log: not found (no phone-selftest-*/run/shell.log in /tmp while it ran); its counts below are unknown"
	else
		echo "the Shell's log: $(wc -l < "$log") lines"
	fi
	echo "$trigger_said${trigger:+; phone.pressure-trigger=$trigger}"
	echo "low-memory killer: $pages background pages and $apps background apps ended"
	echo "of them with 15% or more of the memory available (the pressure alone): $by_pressure"
	echo "of them tight for the pressure trigger alone: $by_trigger"
	[ -z "$reasons" ] || printf '%s\n' "$reasons" | sed 's/^/  /' | head -n 40
	echo "the last step: $(printf '%s' "$last_step" | grep -c .) foreground pages ended"
	[ -z "$last_step" ] || printf '%s\n' "$last_step" | sed 's/^/  /' | head -n 10
	if [ -n "$watchloop" ]; then
		echo "the loop's watchdog (phone.watch-loop=1): the loop stuck $loop_stops times"
		[ -z "$loop_lines" ] || printf '%s\n' "$loop_lines" | sed 's/^/  /' | head -n 60
	else
		echo "the loop's watchdog: off (phone.watch-loop=1 turns it on)"
	fi
	echo "web pages refused for the phone's memory: $refused${webmin:+ (phone.web-min-mb=$webmin)}"
	grep -a 'not started: MemTotal [0-9]* MB, pages need' "$log" | head -n 1 | sed 's/^/  /'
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
	grep -E 'PASS|FAIL|SKIP|line [0-9]+|^  no web pages: ' /tmp/stress.out | tail -40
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
# Console files: the kernel's lines can land inside the report's
# (yocto/qemu-stress.sh, qemu-console.py report); the samples behind it
# (uptime, available kB, PSI some and full, swap free kB, the apps' group's
# PSI some and full; and uptime, group, memory.current and
# memory.swap.current kB) for the host's own sums (qemu-console.py files).
/usr/libexec/phone/console-file stress-mem.txt /tmp/mem.log > /dev/console
/usr/libexec/phone/console-file stress-groups.txt /tmp/swap.groups > /dev/console
/usr/libexec/phone/console-file stress-report.txt /tmp/stress-report.txt > /dev/console
systemctl poweroff --no-block
