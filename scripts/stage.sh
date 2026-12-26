#!/bin/sh
# Lay out built binaries the way the device image does.
# Usage: stage.sh <dir with go build output> <prefix>   (dev: build/bin build/usr, Yocto: ${B}/bin ${D}${prefix})
set -eu
src=$1
prefix=$2
here=$(cd "$(dirname "$0")/.." && pwd)

install -d "$prefix/bin" "$prefix/lib/phone/bin" "$prefix/share/phone/apps"
install -m 0644 "$here/brand.json" "$prefix/share/phone/brand.json"
# The composition layers (R11): products and OEMs add theirs next to it.
# System icons the pixel renderer draws (main menu folders).
install -d "$prefix/share/phone/icons"
install -m 0644 "$here"/icons/*.png "$prefix/share/phone/icons/"
install -d "$prefix/share/phone/profile.d"
install -m 0644 "$here"/profile.d/*.json "$prefix/share/phone/profile.d/"
# The fd-store crash case, run as a systemd service by the boot selftest.
install -m 0644 "$here/shell/fdstore.script" "$prefix/share/phone/fdstore.script"
# The soak round, run again and again by the device's soak (soak-boot.sh).
install -m 0644 "$here/shell/soak.script" "$prefix/share/phone/soak.script"
# The system services are one program (kario-system, R45), linked by each
# service's name; it must sit in bin/ (the services find the prefix from
# where it is). The simulated cloud servers stay programs of their own.
install -m 0755 "$src/kario-system" "$prefix/bin/kario-system"
for b in phone-shell phone-mediad phone-keystored phone-audiod phone-imed phone-pushd phone-nfcd phone-smsd phone-displayd phone-cts-verify phone-dev phone-clock phone-lastboot phone-charger phone-powerlog phone-factory-test phone-abcopy phone-oemunlock phone-btbridge phone-statecut phone-datakeys; do
	ln -sf kario-system "$prefix/bin/$b"
done
ln -sf ../../../bin/kario-system "$prefix/lib/phone/bin/phone-sandbox"
# USB file sharing's sandboxed helper: only the Shell starts it.
ln -sf ../../../bin/kario-system "$prefix/lib/phone/bin/phone-usbshared"
# The camera helper's starter: only phone-camerad.socket's instances run it.
ln -sf ../../../bin/kario-system "$prefix/lib/phone/bin/phone-camerastart"
# The decoders' starter, which only phone-decoders.socket's instances run,
# and the relay a service runs in a decoder's place to ask them.
ln -sf ../../../bin/kario-system "$prefix/lib/phone/bin/phone-decoderstart"
ln -sf ../../../bin/kario-system "$prefix/lib/phone/bin/phone-decode"
# phone-nfcd's way to the kernel's NFC subsystem: only
# phone-nfcnetlink.socket's instances run it.
ln -sf ../../../bin/kario-system "$prefix/lib/phone/bin/phone-nfcnetlink"
for b in phone-pushgw phone-chatsrv phone-storesrv; do
	install -m 0755 "$src/$b" "$prefix/bin/$b"
done
# The applier of incremental system updates, a program of its own (it
# links the update code only, so a release seldom changes it): their
# install hook prefers it to the bundle's copy when it applies the
# payload's format (25-system-update.md §5.3).
install -m 0755 "$src/phone-ota-delta" "$prefix/bin/phone-ota-delta"
# The slots' vbmeta verifier, which phone-initramfs runs before it maps a
# slot (43-phone-partitions.md §7.1), and rescue mode's screen and keys
# (§8.4): programs of their own, the ones of these the initramfs carries.
install -m 0755 "$src/phone-avb" "$prefix/bin/phone-avb"
install -m 0755 "$src/phone-rescue" "$prefix/bin/phone-rescue"
# What grows an update's root slot in super before RAUC writes it
# (43-phone-partitions.md §8.8.3): only a board with super has it
# (phone-fw-super).
install -m 0755 "$src/phone-super" "$prefix/bin/phone-super"
# A board's bring-up probe (46-qcm6490-checklist.md §1.5): a program of its
# own, in development images only (phone-fw-boardprobe), never in
# kario-system.
install -m 0755 "$src/phone-boardprobe" "$prefix/bin/phone-boardprobe"
# The data encryption's checks and measurements (43-phone-partitions.md
# §11.7, §11.8): likewise, development images only (phone-fw-cryptbench).
install -m 0755 "$src/phone-cryptbench" "$prefix/bin/phone-cryptbench"
# The test applet host (30-nfc.md §6.3.1): QEMU's images only
# (phone-fw-applettest), never a phone's.
install -m 0755 "$src/phone-applet-testhost" "$prefix/bin/phone-applet-testhost"
for a in settings miniapp dialer messages contacts clock music camera gallery weather store browser snake cards; do
	install -m 0755 "$src/$a" "$prefix/lib/phone/bin/phone-app-$a"
done
# Apps that left this tree for repositories of their own: a prefix an
# older tree staged into would show them still.
rm -rf "$prefix/share/phone/apps/chat" "$prefix/share/phone/apps/wallet" \
	"$prefix/lib/phone/bin/phone-app-chat" "$prefix/lib/phone/bin/phone-app-wallet"
# The samples in the system image that stand in for a messaging and a
# payment app (the selftest, the compatibility suite and the pixel
# baselines use them): installed as the system's apps are.
for a in chat-sample pay-sample; do
	install -m 0755 "$src/$a" "$prefix/lib/phone/bin/phone-app-$a"
	install -d "$prefix/share/phone/apps/$a"
	install -m 0644 "$here/examples/$a/manifest.json" "$here/examples/$a/icon.png" "$prefix/share/phone/apps/$a/"
done
# The input method's dictionary, compiled at build time; Yocto builds
# phone-imedict for the build host and passes the result in IME_DICT.
if [ -n "${IME_DICT:-}" ]; then
	install -m 0644 "$IME_DICT" "$prefix/share/phone/ime.dict"
else
	"$src/phone-imedict" -o "$prefix/share/phone/ime.dict" >/dev/null
fi
# The compatibility probe: only phone-shell --cts loads share/phone/cts.
install -m 0755 "$src/probe" "$prefix/lib/phone/bin/phone-app-ctsprobe"
install -d "$prefix/share/phone/cts/probe"
install -m 0644 "$here/cts/probe/manifest.json" "$prefix/share/phone/cts/probe/"
# Sample third-party apps: package sources (not installed); the selftest signs
# them with the development store and installs them through the store app.
install -d "$prefix/share/phone/examples/notes"
install -m 0755 "$src/notes" "$prefix/share/phone/examples/notes/phone-app-notes"
install -m 0644 "$here/examples/notes/manifest.json" "$here/examples/notes/icon.png" "$prefix/share/phone/examples/notes/"
install -d "$prefix/share/phone/examples/smslite"
install -m 0755 "$src/smslite" "$prefix/share/phone/examples/smslite/phone-app-smslite"
install -m 0644 "$here/examples/smslite/manifest.json" "$here/examples/smslite/icon.png" "$prefix/share/phone/examples/smslite/"
install -d "$prefix/share/phone/examples/keepalive"
install -m 0755 "$src/keepalive" "$prefix/share/phone/examples/keepalive/phone-app-keepalive"
install -m 0644 "$here/examples/keepalive/manifest.json" "$prefix/share/phone/examples/keepalive/"
install -d "$prefix/share/phone/examples/setransit"
install -m 0755 "$src/setransit" "$prefix/share/phone/examples/setransit/phone-app-setransit"
install -m 0644 "$here/examples/setransit/manifest.json" "$prefix/share/phone/examples/setransit/"
# The streaming video sample carries the sample video it "downloads".
install -d "$prefix/share/phone/examples/videofeed"
install -m 0755 "$src/videofeed" "$prefix/share/phone/examples/videofeed/phone-app-videofeed"
install -m 0644 "$here/examples/videofeed/manifest.json" "$prefix/share/phone/examples/videofeed/"
for clip in "$here"/examples/videos/*.webm; do
	install -m 0644 "$clip" "$prefix/share/phone/examples/videofeed/clip.webm"
	break
done
# The sample sites (examples/websites): one program, a manifest a site; not
# the system's apps, only the device's switching run loads them
# (phone-shell --extra-apps, stress-boot.sh).
install -m 0755 "$src/websites" "$prefix/lib/phone/bin/phone-app-websites"
for d in "$here"/examples/websites/manifests/*/; do
	install -d "$prefix/share/phone/examples/websites/$(basename "$d")"
	install -m 0644 "$d/manifest.json" "$prefix/share/phone/examples/websites/$(basename "$d")/"
done
# Tones generated for the test suite (ffmpeg's sine source): music files
# the selftest imports into the media library, which shows a file's name as
# its title when its tags have none. audio/testdata/titles.tsv names them:
# file, tab, title. A DSD file is kept as its header and one period of its
# tone (1-bit samples do not compress), a DST file as its header and one
# coded frame, repeated here 2048 times.
install -d "$prefix/share/phone/examples/music"
tab=$(printf '\t')
while IFS=$tab read -r file title; do
	dst="$prefix/share/phone/examples/music/$title.${file##*.}"
	if [ -e "$here/audio/testdata/$file" ]; then
		install -m 0644 "$here/audio/testdata/$file" "$dst"
		continue
	fi
	cp "$here/audio/testdata/$file.period" "$dst.part"
	for _ in 1 2 3 4 5 6 7 8 9 10 11; do
		cat "$dst.part" "$dst.part" > "$dst.part2" && mv "$dst.part2" "$dst.part"
	done
	cat "$here/audio/testdata/$file.head" "$dst.part" > "$dst"
	rm -f "$dst.part"
	chmod 0644 "$dst"
done < "$here/audio/testdata/titles.tsv"
# Public-domain and CC0 photos and videos the media library starts with
# (SOURCES.md).
install -d "$prefix/share/phone/examples/photos"
install -m 0644 "$here"/examples/photos/*.jpg "$here/examples/photos/SOURCES.md" "$prefix/share/phone/examples/photos/"
install -d "$prefix/share/phone/examples/videos"
install -m 0644 "$here"/examples/videos/*.webm "$here/examples/videos/SOURCES.md" "$prefix/share/phone/examples/videos/"
(cd "$here/examples/mp-counter" && find . -type f) | while read -r f; do
	install -D -m 0644 "$here/examples/mp-counter/$f" "$prefix/share/phone/examples/mp-counter/$f" || exit 1
done
# telephonyd and the C SDK's sample app are C++ (CMake); Yocto recipes
# install them on their own.
if [ -x "$here/build/telephonyd/phone-telephonyd" ] && [ -z "${PHONE_NO_TELEPHONYD:-}" ]; then
	install -m 0755 "$here/build/telephonyd/phone-telephonyd" "$prefix/bin/phone-telephonyd"
	install -m 0644 "$here/telephonyd/sim-network.json" "$here/telephonyd/apns.json" "$prefix/share/phone/"
fi
if [ -x "$here/build/capi/phone-app-hellocpp" ]; then
	install -m 0755 "$here/build/capi/phone-app-hellocpp" "$prefix/lib/phone/bin/phone-app-hellocpp"
	install -d "$prefix/share/phone/apps/hello-cpp/locale"
	install -m 0644 "$here"/sdk/c/examples/hello-cpp/locale/*.json "$prefix/share/phone/apps/hello-cpp/locale/"
fi
# TypeScript apps run on kario-jsrt (29-app-development.md), which make jsrt
# builds here: the calculator and the calendar (system apps) and the sample are compiled
# into their app directories, with bytecode the runtime precompiles. Yocto
# installs the runtime from its own recipe and gives KARIO_CLI, a kario for
# the build host, to compile them (not KARIO: kario-internal's Makefile
# names the kario checkout so, and make hands it down to this script), and
# KARIO_JSRT_HOST, the runtime built for the build host, for the bytecode.
# Without either those apps have no module and do not start.
jsrt=${KARIO_JSRT-$here/build/jsrt/kario-jsrt}
for app in calc:apps/calc calendar:apps/calendar hello-ts:examples/hello-ts; do
	dst="$prefix/share/phone/apps/${app%%:*}"
	rm -rf "$dst"
	if [ -x "$jsrt" ]; then
		"$src/kario" build -q -bytecode -jsrt "$jsrt" -o "$dst" "$here/${app#*:}"
	elif [ -n "${KARIO_CLI:-}" ] && [ -x "${KARIO_JSRT_HOST:-}" ]; then
		"$KARIO_CLI" build -q -bytecode -jsrt "$KARIO_JSRT_HOST" -o "$dst" "$here/${app#*:}"
	elif [ -n "${KARIO_CLI:-}" ]; then
		"$KARIO_CLI" build -q -o "$dst" "$here/${app#*:}"
	fi
done
if [ -x "$jsrt" ]; then
	install -m 0755 "$jsrt" "$prefix/lib/phone/bin/kario-jsrt"
fi
# The sample with a native module (examples/imgproc): a package source like
# examples/notes, which the selftest signs and installs, with its library
# built for the target (make native-example; Yocto's NATIVE_DIR). Without
# one the sample and its selftest case are left out.
native=${NATIVE_DIR-$here/build/native}
cli=${KARIO_CLI:-$src/kario}
rm -rf "$prefix/share/phone/examples/imgproc"
if ls "$native"/*/imgproc.so >/dev/null 2>&1 && [ -x "$cli" ]; then
	"$cli" build -q -native "$native" -o "$prefix/share/phone/examples/imgproc" "$here/examples/imgproc"
fi
# The tutorial's sample (examples/karioui-notes) as a store app's package
# source, JavaScript only: the selftest installs it over the developer link
# and the phone precompiles it (29-app-development.md §5.1).
rm -rf "$prefix/share/phone/examples/karioui-notes"
if [ -x "$cli" ]; then
	"$cli" build -q -o "$prefix/share/phone/examples/karioui-notes" "$here/examples/karioui-notes"
fi
# The network check (examples/netcheck), the same way: the selftest
# installs it and runs it against its server on the loopback.
rm -rf "$prefix/share/phone/examples/netcheck"
if [ -x "$cli" ]; then
	"$cli" build -q -o "$prefix/share/phone/examples/netcheck" "$here/examples/netcheck"
fi
# The keepalive WebSocket's sample (examples/keepalive-ts), the same way.
rm -rf "$prefix/share/phone/examples/keepalive-ts"
if [ -x "$cli" ]; then
	"$cli" build -q -o "$prefix/share/phone/examples/keepalive-ts" "$here/examples/keepalive-ts"
fi
# The paid sample with in-app purchases (examples/gems), the same way: the
# selftest publishes it through the store backend and buys it.
rm -rf "$prefix/share/phone/examples/gems"
if [ -x "$cli" ]; then
	"$cli" build -q -o "$prefix/share/phone/examples/gems" "$here/examples/gems"
fi
install -d "$prefix/share/phone/web/chat" "$prefix/share/phone/bench"
install -m 0644 "$here"/web/chat/* "$prefix/share/phone/web/chat/"
# The web view's content blocker rules (the browser's "block ads and
# trackers" setting).
install -m 0644 "$here/web/blocklist.json" "$prefix/share/phone/web/blocklist.json"
install -m 0755 "$here"/bench/bench.py "$prefix/share/phone/bench/"
for d in "$here"/apps/*/; do
	n=$(basename "$d")
	install -d "$prefix/share/phone/apps/$n"
	install -m 0644 "$d/manifest.json" "$prefix/share/phone/apps/$n/"
	if [ -e "$d/icon.png" ]; then install -m 0644 "$d/icon.png" "$prefix/share/phone/apps/$n/"; fi
	for s in "$d"/*.py; do
		if [ -e "$s" ]; then install -m 0755 "$s" "$prefix/share/phone/apps/$n/"; fi
	done
	# A script reads its translations beside it; compiled apps embed theirs.
	if ls "$d"/*.py >/dev/null 2>&1 && [ -d "$d/locale" ]; then
		install -d "$prefix/share/phone/apps/$n/locale"
		install -m 0644 "$d"/locale/*.json "$prefix/share/phone/apps/$n/locale/"
	fi
done
