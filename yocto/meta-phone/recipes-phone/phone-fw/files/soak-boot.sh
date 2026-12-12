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
# daemons, systemd's children (group "system"). It fails when a round
# fails, a service is restarted, or a process of the Shell's grows past its
# limit: the median of the last third of its samples above the median of
# the first third. The system's daemons are reported, not judged. The
# samples go to the host as soak-samples.csv, the report with each
# process's trend per hour and its curve as soak-report.txt. Then it powers
# off. soak-boot.sh report <samples> <start>: only the growth lines of
# those samples, the run started at <start> seconds of uptime.

# growth: per process (group, name and pid; a restarted service is a new
# series), leaving out the first sample. Limits in kB, descriptors, threads
# and goroutines, for two hours (docs/40 §11.7): a sawtooth (the garbage
# collector, a video's buffers) has the same median in both thirds; a
# steady leak of 3 MB/h in a service (6 MB/h in the Shell), a descriptor
# every 20 minutes or a goroutine every 10 is past them. The resident
# memory's own part (anon, not the mapped files') is reported, not judged.
# trend: the least-squares slope per hour of the resident memory; curve:
# the resident memory at eleven points evenly over the run.
growth() {
	awk -F, -v start="$2" '
	NR > 1 && $1 != "" { key = $2 " " $3 " " $4; n[key]++; i = n[key]; if (i == 1) next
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
	END {
		bad = 0
		for (key in last) {
			m = last[key] - 1; if (m < 6) { print key ": " m " samples"; continue }
			split(key, k, " "); shell = (k[2] == "phone-shell"); judged = (k[1] == "shell")
			lim_r = shell ? 8192 : 4096; lim_f = shell ? 8 : 4; lim_t = 4; lim_g = shell ? 16 : 8
			g_r = grew(rss, key, m); g_f = grew(fds, key, m); g_t = grew(thr, key, m)
			sx = 0; sy = 0; sxx = 0; sxy = 0
			for (j = 2; j <= last[key]; j++) { x = t[key, j] / 3600; y = rss[key, j]; sx += x; sy += y; sxx += x * x; sxy += x * y }
			d = m * sxx - sx * sx; slope = d > 0 ? (m * sxy - sx * sy) / d : 0
			slope = slope < 0 ? -int(-slope + 0.5) : int(slope + 0.5)
			verdict = judged ? "ok" : "not judged"
			if (judged && (g_r > lim_r || g_f > lim_f || g_t > lim_t)) verdict = "LEAK"
			gline = ""
			g_g = grew(gor, key, m)
			if (g_g != "") {
				gline = sprintf(", goroutines %s -> %s (growth %+d, limit %d)", gor[key, 2], gor[key, last[key]], g_g, lim_g)
				if (judged && g_g > lim_g) verdict = "LEAK"
			}
			g_a = grew(an, key, m)
			if (g_a != "") gline = gline sprintf(", anon %d -> %d kB (growth %+d)", an[key, 2], an[key, last[key]], g_a)
			if (verdict == "LEAK") bad = 1
			printf "%s: rss %d -> %d kB (growth %+d, limit %d; trend %+d kB/h), fds %d -> %d (growth %+d, limit %d), threads %d -> %d (growth %+d, limit %d)%s %s\n", key, rss[key, 2], rss[key, last[key]], g_r, lim_r, slope, fds[key, 2], fds[key, last[key]], g_f, lim_f, thr[key, 2], thr[key, last[key]], g_t, lim_t, gline, verdict
			if (judged) {
				curve = ""
				for (p = 0; p <= 10; p++) curve = curve " " rss[key, 2 + int(p * (m - 1) / 10)]
				printf "curve %s: rss kB at minute %d..%d:%s\n", key, (t[key, 2] - start) / 60, (t[key, last[key]] - start) / 60, curve
			}
		}
		if (bad) print "GROWTH: FAIL"
	}' "$1" | sort
}

if [ "${1:-}" = report ]; then
	growth "$2" "$3"
	exit 0
fi

export HOME=/tmp
rounds=$(sed -n 's/.*phone\.soak=\([0-9][0-9]*\).*/\1/p' /proc/cmdline)
[ -n "$rounds" ] || rounds=20
every=$(sed -n 's/.*phone\.soak-every=\([0-9][0-9]*\).*/\1/p' /proc/cmdline)
[ -n "$every" ] || every=60
src=/usr/share/phone/soak.script
script=/tmp/soak.script
: > "$script"
i=0
while [ "$i" -lt "$rounds" ]; do
	cat "$src" >> "$script"
	i=$((i + 1))
done

rundir() {
	ls -d /tmp/phone-selftest-*/run 2>/dev/null | head -n 1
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

# sample <shell's pid> <file>: into the file, every $every seconds until
# /tmp/soak.stop is there, seconds, group, name, pid, resident kB, open
# descriptors, threads, goroutines (the Shell's, and its Go services' that
# answer on their sockets, phone-shell --service-goroutines; - for the
# others), and of the resident kB the process's own (anon) and the mapped
# files' pages (file: its program, fonts); each round of samples to the
# console as it is taken (the host can follow a long run).
sample() {
	echo "seconds,group,name,pid,rss_kb,fds,threads,goroutines,anon_kb,file_kb" > "$2"
	from=1
	while :; do
		s=0
		while [ "$s" -lt "$every" ] && [ ! -e /tmp/soak.stop ]; do
			sleep 1
			s=$((s + 1))
		done
		[ -e /tmp/soak.stop ] && return
		sample_once "$1" >> "$2"
		/usr/libexec/phone/console-file soak-samples.csv "$2" "$from" > /dev/console
		from=$(($(wc -l < "$2") + 1))
	done
}

sample_once() {
	shell=$1
	t=$(cut -d. -f1 /proc/uptime)
	g=$(goroutines "$shell")
	d=$(rundir)
	svcg=
	[ -n "$d" ] && svcg=$(/usr/bin/phone-shell --service-goroutines "$d" 2>/dev/null)
	for p in /proc/[0-9]*; do
		pid=${p#/proc/}
		[ "$pid" = "$$" ] && continue
		set -- $(awk '/^PPid:/ {pp = $2} /^VmRSS:/ {r = $2} /^Threads:/ {n = $2} /^RssAnon:/ {a = $2} /^RssFile:/ {f = $2}
			END {print pp, r, n, a + 0, f + 0}' "$p/status" 2>/dev/null)
		[ $# = 5 ] || continue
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
		echo "$t,$group,$name,$pid,$2,$fds,$3,$gor,$4,$5"
	done
}

csv=/tmp/soak-samples.csv
rm -f /tmp/soak.stop
start=$(cut -d. -f1 /proc/uptime)
/usr/bin/phone-shell --script "$script" --gui auto --timeout-scale 4 > /tmp/soak.out 2>&1 &
shell=$!
sample "$shell" "$csv" &
sampler=$!
wait "$shell"
rc=$?
end=$(cut -d. -f1 /proc/uptime)
touch /tmp/soak.stop
wait "$sampler"

report=$(growth "$csv" "$start")

ok=1
[ "$rc" = 0 ] || ok=0
echo "$report" | grep -q 'GROWTH: FAIL' && ok=0
restarted=$(grep -c 'exited (.*); restarting' /tmp/soak.out)
[ "$restarted" = 0 ] || ok=0
{
	echo "PHONE-SOAK-BEGIN"
	echo "rounds: $rounds in $((end - start)) s; script exit code $rc; service restarts $restarted; sampled every $every s"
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
