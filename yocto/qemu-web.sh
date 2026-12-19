#!/bin/sh
# Run inside `kas-container shell` (make yocto-web-test, 40-testing.md §15):
# the web view as the image has it, on the emulator's display (phone.gui=1,
# yocto/kas/web-test.yml: the OnePlus 6T's WPE WebKit, Mesa and libraries),
# one boot a run, pages from the image's own phone-chatsrv (no network):
#   cpu    the sandboxed CPU path, the phone's: a page and a page with a
#          form and an image in the browser, the article in the chat sample's
#          web view
#   gpu    the GPU path through Mesa's softpipe (PHONE_WEBVIEW_GPU=soft;
#          QEMU's 2D virtio-gpu has no GPU, as for yocto-gui-gpu): the
#          browser's two pages
#   crash  a page that ends its web process as a crash does
#          (PHONE_WEBVIEW_DEBUG=crash, a debug run's trigger): the page's
#          message after three crashes in a minute on the screen
#   selftest  the selftest's web cases (shell/selftest.script's chat part:
#          the article in the web view, the form, the browser's three, memory
#          pressure; skipped in an image without the web view) and the
#          cases they follow, through qemu-selftest.sh, in one machine; its
#          logs (the end of the Shell's, its services', the apps',
#          webview.log) in selftest/vm1/console/log-*.log, passed or not:
#          phone-shell exits 1 on a run of some cases, whose compatibility
#          report fails
# yocto/qemu-web-drive.py presses the keys, screendumps the display and
# reads the Shell's and the web view's lines (gui-console relays
# webview.log); each run's report and screendumps in web-shots-<run>/,
# its console in qemu-web-<run>.log. PHONE_WEB_RUNS: the runs, these three
# by default; d-<words joined by +> is a debug run, the browser's first page
# with PHONE_WEBVIEW_DEBUG=<the words> (shell/webdebug.go; d-core+noseccomp,
# d-JSC_useJIT=false), only the boot and the console judged.
set -u
here=$(cd "$(dirname "$0")" && pwd)
cd /work/build || exit 1
runs=${PHONE_WEB_RUNS:-cpu gpu crash selftest}
# The screen stays on however long a page takes under TCG.
keep=PHONE_SCREEN_OFF=3600
rc=0
for run in $runs; do
	if [ "$run" = selftest ]; then
		# The chat part's cases up to its last require-webview one, each by
		# the shortest start of its name that no other case's name has (the
		# expression is matched against the selftest's, the CTS's and the
		# fd store check's cases), as one regular expression (Go's: only its
		# metacharacters escaped) in hex. The kernel keeps 2047 bytes of its
		# command line and drops the rest silently, and the guest then runs
		# other cases or all of them (12 characters a case outgrew it,
		# 2026-12-19): an expression over LIMIT hex characters stops here.
		only=$(python3 - "$here"/../shell/selftest.script "$here"/../shell/cts.script "$here"/../shell/fdstore.script <<-'EOF'
			import sys
			LIMIT = 1400
			names, others, part, last = [], [], None, 0
			for i, path in enumerate(sys.argv[1:]):
			    for line in open(path, encoding="utf-8"):
			        line = line.rstrip("\n")
			        if line.startswith("#part "):
			            part = line.split()[1]
			        elif line.startswith("== "):
			            (names if i == 0 and part == "chat" else others).append(line[3:])
			        elif i == 0 and part == "chat" and line.strip() == "require-webview":
			            last = len(names)
			others += names[last:]
			start = lambda n: next((n[:k] for k in range(1, len(n)) if not any(o.startswith(n[:k]) for o in others)), n)
			quote = lambda n: "".join("\\" + c if c in ".+*?()|[]{}^$\\" else c for c in n)
			only = "|".join(dict.fromkeys("^" + quote(start(n)) for n in names[:last])).encode().hex()
			if len(only) > LIMIT:
			    sys.exit(f"qemu-web.sh: the web cases' expression is {len(only)} hex characters, over {LIMIT}: the kernel would cut it")
			print(only)
		EOF
		) || exit 2
		echo "== selftest: the selftest's web cases; log: /work/build/qemu-web-selftest.log"
		PHONE_SELFTEST_ONLY=$only PHONE_SELFTEST_VMS=1 sh "$here"/qemu-selftest.sh > /work/build/qemu-web-selftest.log 2>&1 || rc=1
		continue
	fi
	case $run in
	cpu) env= ;;
	gpu) env=PHONE_WEBVIEW_GPU=soft ;;
	crash) env=PHONE_WEBVIEW_DEBUG=crash ;;
	d-*[!A-Za-z0-9_+=.-]* | d-) env=bad ;;
	d-*) env=PHONE_WEBVIEW_DEBUG=$(echo "${run#d-}" | tr + ,) ;;
	*) env=bad ;;
	esac
	if [ "$env" = bad ]; then
		echo "PHONE_WEB_RUNS: no run $run (cpu, gpu, crash, d-<debug words joined by +>)"
		exit 2
	fi
	setenv=
	for kv in $keep $env; do
		setenv="$setenv systemd.setenv=$kv"
	done
	log=/work/build/qemu-web-$run.log
	out=/work/build/web-shots-$run
	mon=/tmp/qemu-web-monitor.sock
	rm -rf "$out" "$mon"
	mkdir -p "$out"
	# A debug run's kernel says what each fatal signal hit, and its cores
	# come out on a disk of their own (gui-console), into $out/cores.
	params='' disk=''
	case $run in
	d-*)
		truncate -s 4G "$out/cores.img"
		params=" print-fatal-signals=1 phone.web-cores=/dev/disk/by-id/virtio-webcores"
		disk=" -drive id=cores,file=$out/cores.img,if=none,format=raw -device virtio-blk-pci,drive=cores,serial=webcores"
		;;
	esac
	echo "== $run: booting qemuarm64 with phone.gui=1${env:+ and $env}; log: $log"
	timeout 3600 runqemu qemuarm64 nographic slirp snapshot bootparams="phone.gui=1 phone.gui-console printk.devkmsg=on$params$setenv" \
		qemuparams="-monitor unix:$mon,server,nowait$disk" </dev/null >"$log" 2>&1 &
	qemu=$!
	PHONE_WEB_ENV="$env" python3 "$here"/qemu-web-drive.py "$log" "$mon" "$out" "$run" || rc=1
	wait $qemu
	if [ -n "$disk" ]; then
		mkdir -p "$out/cores" && tar xf "$out/cores.img" -C "$out/cores" 2>/dev/null && find "$out/cores" -type f -exec ls -l {} +
		rm -f "$out/cores.img"
	fi
done
for run in $runs; do
	echo "== $run"
	if [ "$run" = selftest ]; then
		sed 's/\x1b\[[0-9;]*m//g' /work/build/qemu-web-selftest.log | grep -a -E '(PASS|FAIL|SKIP)  |PHONE-SELFTEST-FAILED' | sed 's/^.*selftest-boot.sh\[[0-9]*\]: //' | sort -u
		grep -a -o 'PHONE-SELFTEST-RESULT: .*' /work/build/qemu-web-selftest.log | tail -n 1 || echo "PHONE-SELFTEST-RESULT: no result"
		for f in /work/build/selftest/vm*/console/log-*.log; do
			[ -e "$f" ] && echo "PHONE-WEB-LOG: $f ($(wc -c < "$f") bytes)"
		done
		continue
	fi
	grep -a '^PHONE-WEB' "/work/build/web-shots-$run/drive.txt" 2>/dev/null || echo "PHONE-WEB-RESULT: $run: no report"
done
exit $rc
