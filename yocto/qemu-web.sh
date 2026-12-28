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
#   gpu-dmabuf  the GPU path proper (PHONE_WEBVIEW_GPU=1): QEMU's
#          virtio-gpu with virgl as a second device beside the display's
#          2D one, whose screendumps stay the CPU run's kind; GL on the
#          host's render node, else on its Mesa's software rasterizer (as
#          make web-gpu-test's Xvfb has it). Frames go to phone-paint in
#          their buffers (renderer feature handover); virgl shows a plain
#          mapping the GPU's pixels only after GBM mapped the buffer, so
#          phone-webview copies each too (PHONE_WEBVIEW_DEBUG=handover-copy,
#          as make web-gpu-test's guest). The browser's page and three
#          smoothness pages against the cpu run's screendumps (the cpu run
#          before it keeps them), the frame lines, whether every view's
#          frames were handed over, and the DMA-BUFs and descriptors of
#          phone-webview, the web processes, the Shell and phone-paint over
#          20 views opened and closed (phone.web-fds). Skipped, saying why,
#          where QEMU has no virgl or the host no GL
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
# its console in qemu-web-<run>.log. PHONE_WEB_RUNS: the runs, cpu, gpu,
# crash and selftest by default; d-<words joined by +> is a debug run, the browser's first page
# with PHONE_WEBVIEW_DEBUG=<the words> (shell/webdebug.go; d-core+noseccomp,
# d-JSC_useJIT=false), only the boot and the console judged.
set -u
here=$(cd "$(dirname "$0")" && pwd)
cd /work/build || exit 1
runs=${PHONE_WEB_RUNS:-cpu gpu crash selftest}
# The screen stays on however long a page takes under TCG.
keep=PHONE_SCREEN_OFF=3600
# gpu-dmabuf's GPU: the GL device in $gl, the display that draws its GL in
# $dpy, QEMU's environment in $glenv and what renders in $glon, or why
# there is none in $noGL. runqemu's egl-headless wants a render node; with
# none QEMU is given /dev/null, and Mesa's GBM then starts its software
# rasterizer, whose threads are held to 4 as make web-gpu-test's (it starts
# one a core of the host). The GL device sits last on the bus, so the
# display's 2D device stays card0.
virgl() {
	gl='' dpy='' glenv='' glon='' noGL=''
	conf=$(ls -t tmp/deploy/images/qemuarm64/*.qemuboot.conf 2>/dev/null | head -n 1)
	bin=$(sed -n 's/^staging_bindir_native = //p' "$conf" 2>/dev/null)
	# A relative one is from the qemuboot.conf's directory, as runqemu takes it.
	case $bin in
	'' | /*) ;;
	*) bin=$(cd "${conf%/*}/$bin" 2>/dev/null && pwd || echo "${conf%/*}/$bin") ;;
	esac
	qemu=$bin/qemu-system-aarch64
	[ -z "$bin" ] || [ -x "$qemu" ] || bitbake qemu-helper-native -c addto_recipe_sysroot > /dev/null 2>&1
	if [ -z "$bin" ] || [ ! -x "$qemu" ]; then
		noGL="no QEMU at ${bin:-the staging_bindir_native of ${conf:-a qemuboot.conf}}"
	elif ! "$qemu" -device help 2>/dev/null | grep -q '"virtio-gpu-gl-pci"'; then
		noGL="$qemu has no virtio-gpu-gl-pci (QEMU built without virglrenderer and OpenGL)"
	elif ! "$qemu" -display help 2>/dev/null | grep -q -x 'egl-headless'; then
		noGL="$qemu has no egl-headless display (QEMU built without OpenGL and GBM)"
	else
		node=/dev/null glon="Mesa's software rasterizer on the host (it has no render node)"
		for n in /dev/dri/renderD*; do
			if [ -r "$n" ] && [ -w "$n" ]; then
				node=$n glon="the host's $n"
				break
			fi
		done
		glenv="LIBGL_DRIVERS_PATH=$bin/../lib/dri GBM_BACKENDS_PATH=$bin/../lib/gbm LP_NUM_THREADS=4"
		gl="-device virtio-gpu-gl-pci,addr=1f.0,xres=480,yres=640"
		dpy="-display egl-headless,rendernode=$node"
		# shellcheck disable=SC2086
		why=$(echo quit | env $glenv timeout 60 "$qemu" -machine virt -nodefaults -S -monitor stdio $gl $dpy 2>&1 > /dev/null) ||
			noGL="QEMU's virgl does not start on $glon: $(echo "$why" | tr '\n' ' ')"
	fi
}
# glboot DIR: a qemuboot.conf for runqemu in $boot whose QEMU is a wrapper
# in DIR that puts $gl and $dpy after all runqemu gives it. runqemu's
# nographic comes after qemuparams, and -nographic takes the display away,
# so the GL device would have none; and QEMU numbers the displays in the
# order of their devices, so the 2D one stays the first, the one screendump
# takes. The wrapper changes only a boot (-kernel); the rest of DIR is the
# build's own. The copy stays by the image (runqemu finds the image's files
# by its directory) and is dated back: runqemu with no qemuboot.conf named
# takes the newest.
glboot() {
	mkdir -p "$1"
	for f in "$bin"/*; do
		ln -sf "$f" "$1/"
	done
	rm -f "$1/qemu-system-aarch64"
	# shellcheck disable=SC2016
	printf '#!/bin/sh\ncase " $* " in\n*" -kernel "*) exec %s "$@" %s %s ;;\nesac\nexec %s "$@"\n' "$qemu" "$gl" "$dpy" "$qemu" > "$1/qemu-system-aarch64"
	chmod +x "$1/qemu-system-aarch64"
	boot=$(cd "${conf%/*}" && pwd)/gpu-dmabuf.qemuboot.conf
	sed "s#^staging_bindir_native = .*#staging_bindir_native = $1#" "$conf" > "$boot"
	touch -t 200001010000 "$boot"
}
# The cpu run keeps screendumps of gpu-dmabuf's pages for it to compare.
case " $runs " in
*" gpu-dmabuf "*) same=1 ;;
*) same= ;;
esac
cpuShots=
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
	gpu-dmabuf) env='PHONE_WEBVIEW_GPU=1 PHONE_WEBVIEW_DEBUG=handover-copy' ;;
	crash) env=PHONE_WEBVIEW_DEBUG=crash ;;
	d-*[!A-Za-z0-9_+=.-]* | d-) env=bad ;;
	d-*) env=PHONE_WEBVIEW_DEBUG=$(echo "${run#d-}" | tr + ,) ;;
	*) env=bad ;;
	esac
	if [ "$env" = bad ]; then
		echo "PHONE_WEB_RUNS: no run $run (cpu, gpu, gpu-dmabuf, crash, d-<debug words joined by +>)"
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
	# gpu-dmabuf's machine boots through glboot's qemuboot.conf, which adds
	# virgl's device, and gui-console writes the web view's descriptors; its
	# 20 views take a while longer.
	params='' disk='' gl='' dpy='' glenv='' glon='' target=qemuarm64 limit=3600
	case $run in
	d-*)
		truncate -s 4G "$out/cores.img"
		params=" print-fatal-signals=1 phone.web-cores=/dev/disk/by-id/virtio-webcores"
		disk=" -drive id=cores,file=$out/cores.img,if=none,format=raw -device virtio-blk-pci,drive=cores,serial=webcores"
		;;
	gpu-dmabuf)
		virgl
		if [ -n "$noGL" ]; then
			echo "== $run: skipped: $noGL"
			echo "PHONE-WEB-RESULT: $run: SKIP: $noGL" > "$out/drive.txt"
			continue
		fi
		echo "== $run: virtio-gpu with virgl, GL on $glon"
		glboot "$out/qemu"
		params=" phone.web-fds" target=$boot limit=5400
		;;
	esac
	echo "== $run: booting qemuarm64 with phone.gui=1${env:+ and $env}; log: $log"
	# shellcheck disable=SC2086
	env $glenv timeout $limit runqemu $target nographic slirp snapshot bootparams="phone.gui=1 phone.gui-console printk.devkmsg=on$params$setenv" \
		qemuparams="-monitor unix:$mon,server,nowait$disk" </dev/null >"$log" 2>&1 &
	qemu=$!
	PHONE_WEB_ENV="$env" PHONE_WEB_SAME=$same PHONE_WEB_CPU_SHOTS=$cpuShots PHONE_WEB_GL="$glon" \
		python3 "$here"/qemu-web-drive.py "$log" "$mon" "$out" "$run" || rc=1
	wait $qemu
	[ "$run" != cpu ] || cpuShots=$out
	[ "$target" = qemuarm64 ] || rm -rf "$target" "$out/qemu"
	if [ -n "$disk" ]; then
		mkdir -p "$out/cores" && tar xf "$out/cores.img" -C "$out/cores" 2>/dev/null && find "$out/cores" -type f -exec ls -l {} +
		rm -f "$out/cores.img"
	fi
done
for run in $runs; do
	echo "== $run"
	if [ "$run" = selftest ]; then
		sed 's/\x1b\[[0-9;]*m//g' /work/build/qemu-web-selftest.log | grep -a -E 'selftest-boot\.sh\[[0-9]+\]: ((PASS|FAIL|SKIP)  |PHONE-SELFTEST-FAILED)' | sed 's/^.*selftest-boot.sh\[[0-9]*\]: //' | sort -u
		grep -a -o 'PHONE-SELFTEST-RESULT: .*' /work/build/qemu-web-selftest.log | tail -n 1 || echo "PHONE-SELFTEST-RESULT: no result"
		for f in /work/build/selftest/vm*/console/log-*.log; do
			[ -e "$f" ] && echo "PHONE-WEB-LOG: $f ($(wc -c < "$f") bytes)"
		done
		continue
	fi
	grep -a '^PHONE-WEB' "/work/build/web-shots-$run/drive.txt" 2>/dev/null || echo "PHONE-WEB-RESULT: $run: no report"
done
exit $rc
