#!/bin/sh
# The soak run on the device (phone.soak=<rounds> on the kernel command
# line; make yocto-soak): one Shell runs that many rounds of soak.script
# (the rounds of make soak: app launches, chat over push, video calls,
# notifications, a tombstone, a cellular call, SMS, music, the calculator,
# a video, the screen off and on, airplane mode on and off, more apps
# opened and closed) with its services and the pixel renderer. Every
# phone.soak-every=<seconds> (60) it samples the resident memory, open
# descriptors and threads of the Shell and each of its child processes but
# the apps (group "shell"), the goroutines of the Shell (its dump, SIGUSR1)
# and of its Go services (their sockets), and the same of the system's own
# daemons, systemd's children (group "system"), and the system's memory
# (group "memory": /proc/meminfo, the PSS of every process and of the
# apps). The standby screen is left alone five samples long before the
# rounds and after them, and the report says what the system holds at rest
# after a day of rounds against before (memory). The rest before the
# rounds is the Shell's: it ends when the Shell says that case ended, and
# began five samples before; what was sampled before it (the Shell
# starting, on QEMU half a minute to minutes) is neither rest nor rounds.
# It fails when a round
# fails, a service is restarted, or a process of the Shell's grows past its
# limit: the median of the last third of its samples during the rounds
# above the median of the first third, and not back at rest after them
# (growth, below). The system's daemons are reported,
# not judged. A script that stopped (a step failed, or the Shell ended)
# left no rest after its rounds: its last samples are rounds, and the
# report says so and how many rounds ran. The samples go to the host as
# soak-samples.csv, the report with each process's trend per hour and its
# curve as soak-report.txt. Then it powers off.
# The Shell keeps its state in /tmp (tmpfs, which takes no encryption).
# phone.soak-crypt=1 (make yocto-soak SOAK_CRYPT=1) on the image of a board
# whose data is encrypted (phone-datakeys.service; QEMU's with
# yocto/kas/crypt-qemu.yml): the state directory is encrypted as the
# phone's, as the selftest's is on such an image (selftest-boot.sh):
# phone-shell --crypt with the board's crypt, in /var/lib/selftest on the
# data file system, where phone-datakeys makes the device and credential
# classes' keys and directories; no lock-screen PIN, so the credential
# class's key is in the kernel from the start. On an image without it the
# run stops at once and fails. The report's mode line says which ran.
# soak-boot.sh report <samples> <start> [<rest> [<rest after>]]: only the
# memory and growth lines of those samples, the rest before the rounds (the
# run, without one) begun at <start> seconds of uptime, samples before it
# left out, at rest <rest> seconds at each end (0 by default: an
# older run's samples, without rest periods), <rest after> seconds after
# the rounds (<rest> by default; 0: a run whose script stopped).

# growth: per process (group, name and pid; a restarted service is a new
# series), its samples between the rest periods (the standby before any app
# ran is no baseline for the standby after a day of rounds), leaving out
# the first of them. Limits in kB, descriptors, threads
# and goroutines, for two hours (docs/40 §11.7): a sawtooth (the garbage
# collector, a video's buffers) has the same median in both thirds; a
# steady leak of 3 MB/h in a service (6 MB/h in the Shell), a descriptor
# every 20 minutes or a goroutine every 10 is past them. A run shorter than
# that has a few samples in a third, taken wherever its rounds were, so a
# process that holds more than its limit while the rounds run can be past
# it by chance: past it but back at rest (the least it held at rest after
# the rounds within the limit of the least at rest before: what a Go
# service gives back at rest takes a few minutes to go) is held while the
# rounds ran, not kept; still up at rest, or with no samples at rest (a
# service restarted during the rounds, an older run's samples, a run
# with no rest after its rounds), it is a leak. The resident memory's own
# part (anon, not the mapped files') is reported, not judged.
# trend: the least-squares slope per hour of the resident memory; curve:
# the resident memory at eleven points evenly over the rounds, and the
# least at rest before and after them.
# growth <samples> <start> <rest> <rest after>
growth() {
	last=$(awk -F, 'NR > 1 && $1 + 0 > e { e = $1 + 0 } END { print e + 0 }' "$1")
	awk -F, -v start="$2" -v rest="$3" -v after="$4" -v from=$(($2 + $3)) -v to=$((last - $4)) '
	NR > 1 && $1 != "" && $1 + 0 < start { next }
	NR > 1 && $1 != "" && $2 != "memory" && $2 != "cgroup" && (rest > 0 && $1 <= from || after > 0 && $1 >= to) {
		key = $2 " " $3 " " $4 SUBSEP (rest > 0 && $1 <= from ? "before" : "after")
		i = ++at[key]; rss[key, i] = $5; fds[key, i] = $6; thr[key, i] = $7; gor[key, i] = $8; next }
	NR > 1 && $1 != "" && $2 != "memory" && $2 != "cgroup" { key = $2 " " $3 " " $4; n[key]++; i = n[key]; if (i == 1) next
		t[key, i] = $1; rss[key, i] = $5; fds[key, i] = $6; thr[key, i] = $7; gor[key, i] = $8; an[key, i] = $9; last[key] = i }
	# level: the median of samples from..to of a series, numbers only ("" when none is).
	function level(a, key, from, to,    j, i, n, v, s) {
		n = 0; split("", s)
		for (j = from; j <= to; j++) {
			v = a[key, j]
			if (v == "" || v == "-") continue
			v += 0
			for (i = n; i > 0 && s[i] > v; i--) s[i + 1] = s[i]
			s[i + 1] = v; n++
		}
		if (n == 0) return ""
		return n % 2 ? s[(n + 1) / 2] : (s[n / 2] + s[n / 2 + 1]) / 2
	}
	function grew(a, key, m,    third, f, l) {
		third = int(m / 3)
		f = level(a, key, 2, 1 + third); l = level(a, key, last[key] - third + 1, last[key])
		return f == "" || l == "" ? "" : l - f
	}
	# atrest: the least a series held at rest before or after the rounds ("" without
	# samples there): what it gives back at rest takes minutes to go.
	function atrest(a, key, when,    j, v, lo) {
		lo = ""
		for (j = 1; j <= at[key SUBSEP when]; j++) {
			v = a[key SUBSEP when, j]
			if (v == "" || v == "-") continue
			if (lo == "" || v + 0 < lo) lo = v + 0
		}
		return lo
	}
	# over: a judged series grew g past lim during the rounds and was not back
	# at rest; note: what its levels at rest say, for its line.
	function over(a, key, g, lim,    b, f) {
		note = ""
		if (!judged || g == "" || g <= lim) return 0
		if (rest > 0 && after == 0) { note = ", no rest after the rounds"; return 1 }
		b = atrest(a, key, "before"); f = atrest(a, key, "after")
		if (b == "" || f == "") return 1
		note = sprintf(", %s at rest: %s -> %s", f - b <= lim ? "given back" : "still up", b, f)
		return f - b > lim
	}
	END {
		bad = 0
		for (key in last) {
			m = last[key] - 1; if (m < 6) { print key ": " m " samples"; continue }
			split(key, k, " "); shell = (k[2] == "phone-shell"); judged = (k[1] == "shell")
			lim_r = shell ? 8192 : 4096; lim_f = shell ? 8 : 4; lim_t = 4; lim_g = shell ? 16 : 8
			g_r = grew(rss, key, m); g_f = grew(fds, key, m); g_t = grew(thr, key, m); g_g = grew(gor, key, m)
			sx = 0; sy = 0; sxx = 0; sxy = 0
			for (j = 2; j <= last[key]; j++) { x = t[key, j] / 3600; y = rss[key, j]; sx += x; sy += y; sxx += x * x; sxy += x * y }
			d = m * sxx - sx * sx; slope = d > 0 ? (m * sxy - sx * sy) / d : 0
			slope = slope < 0 ? -int(-slope + 0.5) : int(slope + 0.5)
			leak = over(rss, key, g_r, lim_r); n_r = note
			leak += over(fds, key, g_f, lim_f); n_f = note
			leak += over(thr, key, g_t, lim_t); n_t = note
			leak += over(gor, key, g_g, lim_g)
			verdict = !judged ? "not judged" : (leak ? "LEAK" : "ok")
			gline = ""
			if (g_g != "") gline = sprintf(", goroutines %s -> %s (growth %+d, limit %d%s)", gor[key, 2], gor[key, last[key]], g_g, lim_g, note)
			g_a = grew(an, key, m)
			if (g_a != "") gline = gline sprintf(", anon %d -> %d kB (growth %+d)", an[key, 2], an[key, last[key]], g_a)
			if (verdict == "LEAK") bad = 1
			printf "%s: rss %d -> %d kB (growth %+d, limit %d%s; trend %+d kB/h), fds %d -> %d (growth %+d, limit %d%s), threads %d -> %d (growth %+d, limit %d%s)%s %s\n", key, rss[key, 2], rss[key, last[key]], g_r, lim_r, n_r, slope, fds[key, 2], fds[key, last[key]], g_f, lim_f, n_f, thr[key, 2], thr[key, last[key]], g_t, lim_t, n_t, gline, verdict
			if (judged) {
				curve = ""
				for (p = 0; p <= 10; p++) curve = curve " " rss[key, 2 + int(p * (m - 1) / 10)]
				b = atrest(rss, key, "before"); f = atrest(rss, key, "after")
				rested = ""
				if (b != "" && f != "") rested = "; least at rest " b " before, " f " after"
				else if (b != "" && after == 0) rested = "; least at rest " b " before, no rest after the rounds"
				printf "curve %s: rss kB at minute %d..%d:%s%s\n", key, (t[key, 2] - start) / 60, (t[key, last[key]] - start) / 60, curve, rested
			}
		}
		if (bad) print "GROWTH: FAIL"
	}' "$1" | sort
}

# memory <samples> <start> <rest> <rest after>: the system's memory (group
# "memory") at rest before the rounds (the samples of the first <rest>
# seconds), at rest after them (the last <rest after> seconds' samples),
# and its least and most, in MB: what it holds after a day's use, against
# what it held at the start (rest 0: the least and most only).
memory() {
	awk -F, -v start="$2" -v rest="$3" -v after="$4" '
	$2 == "memory" { k = $3; v = $5 / 1024; if (!(k in lo)) { order[++n] = k; lo[k] = v; hi[k] = v }
		if (v < lo[k]) lo[k] = v; if (v > hi[k]) hi[k] = v; c[k]++; at[k, c[k]] = $1; val[k, c[k]] = v; if ($1 > end) end = $1 }
	function mean(k, from, to,    i, s, m) {
		for (i = 1; i <= c[k]; i++) if (at[k, i] >= from && at[k, i] <= to) { s += val[k, i]; m++ }
		return m ? sprintf("%.0f", s / m) : "-"
	}
	END { for (i = 1; i <= n; i++) { k = order[i]
		late = after > 0 ? mean(k, end - after, end) " after" : "no rest after the rounds"
		if (rest > 0) printf "memory %s: %s MB at rest before, %s; least %.0f, most %.0f\n", k, mean(k, start, start + rest), late, lo[k], hi[k]
		else printf "memory %s: least %.0f MB, most %.0f\n", k, lo[k], hi[k] } }' "$1"
}

# bygroup <samples> <start> <rest> <rest after>: the memory and the swap of
# the groups (group "cgroup": memory.current in the resident column,
# memory.swap.current in swap_kb, "-" where the kernel has none; nothing
# for an older run's samples, without swap_kb), in MB:
# the system's services, the Shell and the apps at rest before the rounds,
# after them and the most; the most each group had swapped, the apps'
# groups that swapped the most first; and the processes with the most
# swapped (VmSwap): whose pages went to the swap (zram).
bygroup() {
	awk -F, -v start="$2" -v rest="$3" -v after="$4" '
	NR == 1 { for (i = 1; i <= NF; i++) if ($i == "swap_kb") col = i; next }
	!col { next }
	$2 == "cgroup" { k = $3; if (!(k in seen)) { seen[k] = 1; names[++n] = k }
		if ($1 > end) end = $1
		if ($5 != "-") { hc[k] = 1; c[k]++; at[k, c[k]] = $1; val[k, c[k]] = $5 / 1024; if ($5 / 1024 > hi[k]) hi[k] = $5 / 1024 }
		if ($col != "-") { counted = 1; if ($col / 1024 > sw[k]) sw[k] = $col / 1024 } }
	$2 != "cgroup" && $2 != "memory" && $col ~ /^[0-9]+$/ && $col > 0 { p = $3; if ($col / 1024 > psw[p]) psw[p] = $col / 1024 }
	function mean(k, from, to,    i, s, m) {
		for (i = 1; i <= c[k]; i++) if (at[k, i] >= from && at[k, i] <= to) { s += val[k, i]; m++ }
		return m ? sprintf("%.0f", s / m) : "-"
	}
	function whole(k, label) {
		if (!(k in hc)) return label " -"
		return sprintf("%s %s -> %s, most %.0f", label, rest > 0 ? mean(k, start, start + rest) : "-",
			after > 0 ? mean(k, end - after, end) : "-", hi[k])
	}
	END {
		if (!col) exit
		if (!n) { print "memory by group: no samples"; exit }
		printf "memory by group (MB, at rest before -> after the rounds): %s; %s; %s\n", whole("system", "system services"),
			whole("shell", "the Shell"), whole("apps", "apps")
		if (!counted) { print "swap by group: not counted (the groups have no memory.swap.current)"; exit }
		apps = ""
		for (j = 1; j <= n; j++) {
			best = ""
			for (i = 1; i <= n; i++) { a = names[i]
				if (a == "system" || a == "shell" || a == "apps" || (a in done) || !(sw[a] > 0)) continue
				if (best == "" || sw[a] > sw[best]) best = a }
			if (best == "") break
			done[best] = 1
			apps = apps sprintf("%s%s %.1f", apps == "" ? "" : ", ", best, sw[best])
		}
		printf "swap by group, most sampled (MB): system services %.1f, the Shell %.1f, apps %.1f (%s)\n", sw["system"], sw["shell"], sw["apps"],
			apps == "" ? "no app group swapped" : apps
		procs = ""
		for (j = 1; j <= 8; j++) {
			best = ""
			for (p in psw) if (!(p in pdone) && (best == "" || psw[p] > psw[best] || psw[p] == psw[best] && p < best)) best = p
			if (best == "") break
			pdone[best] = 1
			procs = procs sprintf("%s%s %.1f", procs == "" ? "" : ", ", best, psw[best])
		}
		printf "swapped processes, most sampled (MB): %s\n", procs == "" ? "none" : procs
	}' "$1"
}

if [ "${1:-}" = report ]; then
	rest=${4:-0}
	memory "$2" "$3" "$rest" "${5:-$rest}"
	bygroup "$2" "$3" "$rest" "${5:-$rest}"
	growth "$2" "$3" "$rest" "${5:-$rest}"
	exit 0
fi

export HOME=/tmp
rounds=$(sed -n 's/.*phone\.soak=\([0-9][0-9]*\).*/\1/p' /proc/cmdline)
[ -n "$rounds" ] || rounds=20
every=$(sed -n 's/.*phone\.soak-every=\([0-9][0-9]*\).*/\1/p' /proc/cmdline)
[ -n "$every" ] || every=60
# phone.pressure-trigger=<mode> (make yocto-soak PRESSURE_TRIGGER=): what
# the memory pressure trigger counts for in the Shell's low-memory levels
# (17-app-sandbox.md §5.1).
trigger=$(sed -n 's/.*phone\.pressure-trigger=\([a-z0-9-]*\).*/\1/p' /proc/cmdline)
[ -z "$trigger" ] || export PHONE_PRESSURE_TRIGGER="$trigger"
src=/usr/share/phone/soak.script
script=/tmp/soak.script
# tmp: where the Shell makes its run and state directories (TMPDIR).
tmp=/tmp
crypt=
mode="plain: the Shell's state in /tmp, not encrypted"
if [ "$(sed -n 's/.*phone\.soak-crypt=\([0-9][0-9]*\).*/\1/p' /proc/cmdline)" = 1 ]; then
	crypt=$(systemctl show -p ExecStart phone-datakeys.service 2>/dev/null | sed -n 's/.* --crypt \([a-z0-9_]*\).*/\1/p')
	if [ -z "$crypt" ]; then
		{
			echo "PHONE-SOAK-BEGIN"
			echo "mode: encrypted state asked for (phone.soak-crypt=1), but the image has no phone-datakeys.service (its board encrypts no data): no rounds ran"
			echo "PHONE-SOAK-END"
			echo "PHONE-SOAK-RESULT: FAIL"
		} > /tmp/soak-report.txt
		/usr/libexec/phone/console-file soak-report.txt /tmp/soak-report.txt > /dev/console
		systemctl poweroff --no-block
		exit 1
	fi
	tmp=/var/lib/selftest
	mkdir -p "$tmp"
	export TMPDIR="$tmp"
	mode="encrypted: the Shell's state in $tmp, encrypted as the phone's (phone-shell --crypt $crypt)"
fi
echo "soak-boot: $mode"
# rest: the standby screen left alone that long before the rounds and
# after them (memory's "at rest").
rest=$((every * 5))
idle() {
	printf '\n== soak: %s\nkey f4\nat sys.idle 5000\nsleep %d\n' "$1" $((rest * 1000))
}
before="at rest before the rounds"
{
	idle "$before"
	i=0
	while [ "$i" -lt "$rounds" ]; do
		cat "$src"
		i=$((i + 1))
	done
	idle "at rest after the rounds"
} > "$script"

rundir() {
	ls -d "$tmp"/phone-selftest-*/run 2>/dev/null | head -n 1
}

# goroutines <shell's pid>: how many the Shell has, from the dump it writes
# on SIGUSR1 into its run directory (- when it wrote none in 10 s).
goroutines() {
	d=$(rundir)
	[ -n "$d" ] || { echo -; return; }
	rm -f "$d/shell-dump.json"
	kill -USR1 "$1" 2>/dev/null || { echo -; return; }
	n=
	j=0
	while [ -z "$n" ] && [ "$j" -lt 10 ]; do
		sleep 1
		n=$(sed -n 's/^ *"goroutines": \([0-9][0-9]*\).*/\1/p' "$d/shell-dump.json" 2>/dev/null | head -n 1)
		j=$((j + 1))
	done
	echo "${n:--}"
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

# sample <shell's pid> <file>: into the file, every $every seconds until
# /tmp/soak.stop is there, seconds, group, name, pid, resident kB, open
# descriptors, threads, goroutines (the Shell's, and its Go services' that
# answer on their sockets, phone-shell --service-goroutines; - for the
# others), of the resident kB the process's own (anon) and the mapped
# files' pages (file: its program, fonts), and what of it is in the swap
# (VmSwap); each round of samples to the console as it is taken (the host
# can follow a long run).
sample() {
	echo "seconds,group,name,pid,rss_kb,fds,threads,goroutines,anon_kb,file_kb,swap_kb" > "$2"
	from=1
	while :; do
		s=0
		while [ "$s" -lt "$every" ] && [ ! -e /tmp/soak.stop ]; do
			sleep 1
			restmark
			s=$((s + 1))
		done
		[ -e /tmp/soak.stop ] && return
		sample_once "$1" >> "$2"
		restmark
		/usr/libexec/phone/console-file soak-samples.csv "$2" "$from" > /dev/console
		from=$(($(wc -l < "$2") + 1))
	done
}

# restmark: once the Shell has said the rest before the rounds ended (that
# case's result line), the uptime then into /tmp/soak.rested. The rounds
# start there, not a rest after the Shell's own start: the Go runtime
# starts threads for the first round's work and keeps them (on QEMU 28 at
# rest, 40 from the first round), so a baseline with rest samples in it
# reads as a leak.
restmark() {
	[ ! -s /tmp/soak.rested ] || return 0
	grep -q -E "^(PASS|FAIL|SKIP)  soak: $before  \\(" /tmp/soak.out 2>/dev/null || return 0
	cut -d. -f1 /proc/uptime > /tmp/soak.rested
}

sample_once() {
	shell=$1
	t=$(cut -d. -f1 /proc/uptime)
	g=$(goroutines "$shell")
	d=$(rundir)
	[ -z "$d" ] || [ -e "$slog" ] || ln "$d/shell.log" "$slog" 2>/dev/null
	svcg=
	[ -n "$d" ] && svcg=$(/usr/bin/phone-shell --service-goroutines "$d" 2>/dev/null)
	for p in /proc/[0-9]*; do
		pid=${p#/proc/}
		[ "$pid" = "$$" ] && continue
		set -- $(awk '/^PPid:/ {pp = $2} /^VmRSS:/ {r = $2} /^Threads:/ {n = $2} /^RssAnon:/ {a = $2} /^RssFile:/ {f = $2} /^VmSwap:/ {s = $2}
			END {print pp, r, n, a + 0, f + 0, s + 0}' "$p/status" 2>/dev/null)
		[ $# = 6 ] || continue
		if [ "$pid" = "$shell" ] || [ "$1" = "$shell" ]; then
			group=shell
		elif [ "$1" = 1 ]; then
			group=system
		else
			continue
		fi
		name=$(cat "$p/comm" 2>/dev/null)
		case "$name" in phone-app-*|kario-jsrt|phone-sandbox|phone-webview*) continue ;; esac
		fds=$(ls "$p/fd" 2>/dev/null | wc -l)
		gor=-
		if [ "$pid" = "$shell" ]; then
			gor=$g
		elif [ "$group" = shell ] && [ -n "$svcg" ]; then
			gor=$(printf '%s\n' "$svcg" | sed -n "s/^$pid \([0-9][0-9]*\)$/\1/p" | head -n 1)
			[ -n "$gor" ] || gor=-
		fi
		echo "$t,$group,$name,$pid,$2,$fds,$3,$gor,$4,$5,$6"
	done
	# The system's memory, group "memory", kB in the resident column:
	# /proc/meminfo's fields, and the PSS of every process and of the apps
	# and their pages (left out above: they come and go).
	awk -v t="$t" '/^(MemTotal|MemAvailable|MemFree|Cached|Shmem|AnonPages|SwapTotal|SwapFree):/ {
		sub(":", "", $1); print t ",memory," $1 ",0," $2 ",-,-,-,0,0,0" }' /proc/meminfo
	# The groups' memory and swap, group "cgroup" (cgsample).
	cgsample "$base" | awk -v t="$t" '{ print t ",cgroup," $1 ",0," $2 ",-,-,-,0,0," $3 }'
	all=0
	apps=0
	for p in /proc/[0-9]*; do
		pss=$(awk '/^Pss:/ {print $2}' "$p/smaps_rollup" 2>/dev/null)
		[ -n "$pss" ] || continue
		all=$((all + pss))
		case $(cat "$p/comm" 2>/dev/null) in phone-app-*|kario-jsrt|phone-sandbox|phone-webview*|WebKit*) apps=$((apps + pss)) ;; esac
	done
	echo "$t,memory,PssAll,0,$all,-,-,-,0,0,0"
	echo "$t,memory,PssApps,0,$apps,-,-,-,0,0,0"
}

csv=/tmp/soak-samples.csv
# The Shell's own log, which goes with its run directory: linked at the
# first sample for the low-memory lines of the report (its output has
# them only around a case that failed).
slog=$tmp/soak-shell.log
rm -f /tmp/soak.stop /tmp/soak.rested "$slog"
start=$(cut -d. -f1 /proc/uptime)
/usr/bin/phone-shell --script "$script" --gui auto --timeout-scale 4 ${crypt:+--crypt "$crypt"} > /tmp/soak.out 2>&1 &
shell=$!
sample "$shell" "$csv" &
sampler=$!
wait "$shell"
rc=$?
end=$(cut -d. -f1 /proc/uptime)
touch /tmp/soak.stop
wait "$sampler"

# The Shell stopped the script at a step that failed (its "line N:") or
# ended before its result line: no rest after the rounds then. A case
# failing only at its end goes on to the next. The rounds that ran: the
# cases the Shell finished (a line each), less the rest before them and
# the case it stopped in.
after=$rest
said="$rounds in $((end - start)) s"
stop=$(grep -c '^  line [0-9]*: ' /tmp/soak.out)
cases=$(grep -c '^== ' "$src")
[ "$cases" -gt 0 ] || cases=1
if [ "$rc" != 0 ] && { [ "$stop" != 0 ] || ! grep -q '^PHONE-SELFTEST-RESULT: ' /tmp/soak.out; }; then
	after=0
	finished=$(grep -cE '^(PASS|FAIL|SKIP)  .*  \([0-9.]+s\)$' /tmp/soak.out)
	[ "$stop" = 0 ] || finished=$((finished - 1))
	ran=$(((finished - 1) / cases))
	[ "$ran" -ge 0 ] || ran=0
	[ "$ran" -le "$rounds" ] || ran=$rounds
	said="$ran of $rounds in $((end - start)) s, then the script stopped: no rest after the rounds"
fi
# The rest before the rounds, rest seconds up to its end as the Shell said
# it (restmark); a Shell that never got there, from its start.
rested=$(cat /tmp/soak.rested 2>/dev/null)
restfrom=$start
rested_said="not ended by the Shell: from its start at $start s"
if [ -n "$rested" ] && [ $((rested - rest)) -ge "$start" ]; then
	restfrom=$((rested - rest))
	rested_said="$restfrom to $rested s of uptime, the Shell started at $start s"
fi
report=$(growth "$csv" "$restfrom" "$rest" "$after")

ok=1
[ "$rc" = 0 ] || ok=0
echo "$report" | grep -q 'GROWTH: FAIL' && ok=0
restarted=$(grep -c 'exited (.*); restarting' /tmp/soak.out)
[ "$restarted" = 0 ] || ok=0
# The encrypted run: what phone-datakeys said it did for the Shell's state
# (its lines in the Shell's output), the directories it made of each
# class and each class's key. Without a directory of both classes the
# state was not encrypted as asked.
if [ -n "$crypt" ]; then
	mode="$mode; $(awk '$1 == "phone-datakeys:" && $4 == "made" && NF == 4 { c = $3; gsub(/[():]/, "", c); n[c]++ }
		$1 == "phone-datakeys:" && $2 == "the" && $4 == "key" { k = $0; sub(/^[^:]*: the [a-z]+ key [^:]*: /, "", k); key[$3] = k }
		END { printf "phone-datakeys made %d de and %d ce directories, the de key %s, the ce key %s\n", n["de"], n["ce"],
			(("de" in key) ? key["de"] : "not said"), (("ce" in key) ? key["ce"] : "not said") }' /tmp/soak.out)"
	for c in de ce; do
		grep -qE "^phone-datakeys: [^ ]+ \\($c\\): made\$" /tmp/soak.out || ok=0
	done
fi
# A round's time: the times of its cases the Shell finished, summed (the
# rest periods left out); the mean, least and most of the whole rounds.
round=$(awk -v cases="$cases" '/^(PASS|FAIL|SKIP)  .*  \([0-9.]+s\)$/ && !/^[A-Z]+  soak: at rest / {
	t = $NF; gsub(/[()s]/, "", t); sum += t
	if (++i % cases) next
	n++; all += sum; if (n == 1 || sum < lo) lo = sum; if (sum > hi) hi = sum; sum = 0 }
	END { if (n) printf "%.0f s on average, least %.0f, most %.0f (%d whole rounds, the times of their cases)\n", all / n, lo, hi, n
		else print "no whole round" }' /tmp/soak.out)
[ -s "$slog" ] || slog=/tmp/soak.out
{
	echo "PHONE-SOAK-BEGIN"
	echo "mode: $mode"
	echo "rounds: $said; script exit code $rc; service restarts $restarted; sampled every $every s"
	echo "at rest before the rounds: $rested_said"
	echo "a round: $round"
	echo "low memory: the Shell ended $(grep -c 'ending background app' "$slog") background apps and the pages of $(grep -c 'ending the pages of background app' "$slog"), $(grep -c 'started again from its tombstone' "$slog") started again from their tombstones, $(grep -c 'killed for its memory limit' "$slog") apps were killed at their limit, the kernel's OOM killer acted $(dmesg | grep -c 'Out of memory') times"
	# Each end's reason (stress-boot.sh): with 15% or more of the memory
	# available, the pressure alone.
	reasons=$(grep -a -E 'memory (tight|low) \(available [0-9]+ of [0-9]+ kB.*: ending (the pages of )?background app ' "$slog")
	echo "of them with 15% or more of the memory available (the pressure alone): $(printf '%s\n' "$reasons" |
		sed -n -E 's/.*\(available ([0-9]+) of ([0-9]+) kB.*/\1 \2/p' | awk '$1 * 100 >= $2 * 15 { n++ } END { print n + 0 }')"
	echo "of them tight for the pressure trigger alone: $(printf '%s\n' "$reasons" | grep -c 'tight for the pressure trigger alone')"
	trigger_said=$(grep -a -o -m 1 'memory pressure trigger on [^ ]*: some .*' "$slog")
	[ -n "$trigger_said" ] || trigger_said="memory pressure trigger: none (the Shell's log has no line of it)"
	echo "$trigger_said${trigger:+; phone.pressure-trigger=$trigger}"
	[ -z "$reasons" ] || printf '%s\n' "$reasons" | sed 's/^/  /' | head -n 40
	# An app the Shell ended for memory just before the round stopped it:
	# the appstop step says so and the round goes on.
	gone=$(grep -a -E '^  appstop [^ ]+: already ended for memory at ' /tmp/soak.out)
	echo "apps a round went to stop, already ended for memory: $(printf '%s' "$gone" | grep -c '^')"
	[ -z "$gone" ] || printf '%s\n' "$gone" | head -n 20
	memory "$csv" "$restfrom" "$rest" "$after"
	bygroup "$csv" "$restfrom" "$rest" "$after"
	echo "$report"
	grep -E 'FAIL|line [0-9]+' /tmp/soak.out | tail -20
	if [ "$ok" = 0 ]; then
		sed -n '/^  line [0-9]*:/,/^  processes:/p' /tmp/soak.out | tail -60
		tail -40 /tmp/soak.out
	fi
	echo "PHONE-SOAK-END"
	[ "$ok" = 1 ] && echo "PHONE-SOAK-RESULT: PASS" || echo "PHONE-SOAK-RESULT: FAIL"
} > /tmp/soak-report.txt
# Console files: the kernel's lines can land inside their lines
# (yocto/qemu-soak.sh, qemu-console.py report and files).
/usr/libexec/phone/console-file soak-samples.csv "$csv" end > /dev/console
/usr/libexec/phone/console-file soak-report.txt /tmp/soak-report.txt > /dev/console
systemctl poweroff --no-block
