#!/bin/sh
# Run inside `kas-container shell`: boot the image with phone.selftest=1, let the
# image run the end-to-end scenario at boot and power off, then check the logs
# and keep what the device played. The scenario's parts ("#part" lines) run
# on several machines at once, each a QEMU of its own on the same image
# (snapshot) with its own console log, sound card, monitor and user network,
# at most as many as the processors and memory allow, and no more than end
# as soon (selftest-plan.py; PHONE_SELFTEST_VMS= sets the most, 1 runs the
# scenario whole in one boot); their results are put together.
set -u
# The helper scripts next to this one (the tree is /repo, or /kario in the internal workspace).
here=$(cd "$(dirname "$0")" && pwd)
cd /work/build
# The machine kas wrote: qemuarm64, or an overlay's emulator of it
# (yocto/kas/tee-qemu.yml's qemuarm64-secureboot).
machine=$(sed -n 's/^MACHINE ??= "\(.*\)"$/\1/p' conf/local.conf 2>/dev/null | tail -n 1)
machine=${machine:-qemuarm64}
deploy=tmp/deploy/images/$machine
# Each machine's console.log, audio.wav, cts-device.json (and .root) and the
# files its console handed over (console/) in selftest/vm<n>/;
# qemu-selftest.log is their console logs one after another.
runs=/work/build/selftest
log=/work/build/qemu-selftest.log
# Each machine is cut off as hung after the seconds selftest-plan.py gives
# it in proportion to its plan; the report names a machine cut off.
# PHONE_SELFTEST_ONLY (make yocto-selftest ONLY=, development only): the
# cases' regular expression in hex (selftest-boot.sh decodes it), run in one
# machine on the whole scenario and the fd store check's script; such a run
# is judged by its cases alone, the check's among them when some matched.
# PHONE_SELFTEST_ENV (make yocto-selftest SELFTEST_ENV=, development only):
# NAME=value words in hex, which selftest-boot.sh sets for phone-shell.
# PHONE_SELFTEST_MEM (development only): the machines' memory in MB instead
# of the SKU's (runqemu takes -m over QB_MEM), its tier kept.
# PHONE_SELFTEST_EXTRA (make yocto-selftest SELFTEST_EXTRA=): a directory of
# a product's own parts, its *.script files in name order, which
# selftest-plan.py checks (--extra: each case begins with require-app) and
# plans with the scenario's; every machine gets them on a disk of their own
# (qemu-extra.py) and phone.selftest-extra=1, and their cases are reported
# as the scenario's. The record steps' lines (records only) of every machine
# go into selftest/records.txt.
only="${PHONE_SELFTEST_ONLY:-}"
extra_env="${PHONE_SELFTEST_ENV:-}"
mem="${PHONE_SELFTEST_MEM:-}"
extra_dir="${PHONE_SELFTEST_EXTRA:-}"
extra=""
if [ -n "$extra_dir" ]; then
	for f in "$extra_dir"/*.script; do
		case $f in
		*[[:space:]]*)
			echo "PHONE_SELFTEST_EXTRA: $f: a name with a space"
			exit 2
			;;
		esac
		[ -e "$f" ] && extra="$extra $f"
	done
	if [ -z "$extra" ]; then
		echo "PHONE_SELFTEST_EXTRA=$extra_dir: no *.script in it"
		exit 2
	fi
fi
case $mem in
*[!0-9]*)
	echo "PHONE_SELFTEST_MEM must be a number of MB"
	exit 2
	;;
esac
case $only$extra_env in
*[!0-9a-f]*)
	echo "PHONE_SELFTEST_ONLY and PHONE_SELFTEST_ENV must be hex"
	exit 2
	;;
esac
plan=$(python3 "$here"/selftest-plan.py "$here"/../shell/selftest.script "$here"/../shell/cts.script "$runs" ${only:+--only} ${extra:+--extra $extra}) || exit 2
# (cts-device.json and qemu-audio.wav: where a run in one machine kept them
# before the parts.)
rm -rf "$runs" "$log" /work/build/device-pixel /work/build/cts-device.json /work/build/cts-device.json.root /work/build/qemu-audio.wav && mkdir -p "$runs"
# runqemu would unpack the compressed image into the deploy directory for
# each machine, at one path, and remove it as the first one ends.
rootfs=$runs/phone-image.rootfs.ext4
zstd -q -d -o "$rootfs" "$(readlink -f "$deploy/phone-image-$machine.rootfs.ext4.zst")" || exit 2
conf=$(readlink -f "$deploy/phone-image-$machine.rootfs.qemuboot.conf")
# No ports forwarded to the machines: nothing logs in, and the machines
# would only take turns for them.
export QB_SLIRP_OPT="-netdev user,id=net0"
echo "booting $machine (TCG, no KVM for aarch64 on x86); logs: $runs/vm*/console.log"

# boot <dir> <parts> <fd store> <limit>: one machine. A third simulated Wi-Fi radio
# for hostapd, the enterprise case's access point (iwd leaves phy2 alone on
# the emulator). The cases that need a button press it through the button
# step, which asks on the console; qemu-buttons.py answers from the monitor
# with the virt machine's power button (PHONE_SELFTEST_BUTTONS names what
# it presses); the touchscreen step asks the same way, and qemu-buttons.py
# touches the SKU's virtio multitouch device (QB_GRAPHICS) through QMP
# (PHONE_SELFTEST_TOUCH says it does); the usb-plug step's keyboard, mouse
# and stick (a small FAT image, or an empty FAT32 one for a backup, in the
# machine's directory) it plugs into the machine's xHCI through QMP's
# device_add (PHONE_SELFTEST_USB_PLUG says it does), and a stick pulled
# with a file asked for it reads back, the run failing without it. A
# flip's lid (qemu-flip: QEMU has none to move) is an input device the lid step makes in the guest
# (uinput) and moves itself (PHONE_SELFTEST_LID), which the guest's logind
# ignores as a phone's does (phone-logind.conf). A request qemu-buttons.py cannot read it names
# in buttons.log and does not act on, and the run fails. What the device
# plays goes through a virtio sound card into a WAV file, which
# yocto/audio-check.py analyses on the host. The machine has a hardware
# watchdog (i6300esb), which systemd pings at run time as on a phone
# (the board's [watchdog]); one that expires resets the machine, and the
# run fails. A second virtio disk holds a partition named frp
# (qemu-frp.py), where phone-oemunlock keeps "Allow OEM unlocking": the
# root file system is the first (/dev/vda), and snapshot keeps both
# images as they were. A product's own parts (PHONE_SELFTEST_EXTRA) are on
# a disk of the machine's own (qemu-extra.py). Another, when make testmedia
# wrote it, is the test media (media/testmedia's clips, made by the host's
# ffmpeg), a tar that selftest-boot.sh finds by its serial and unpacks;
# without it the media formats' cases skip.
media=
[ -s /work/build/testmedia.tar ] && media=" -drive id=media,file=/work/build/testmedia.tar,if=none,format=raw -device virtio-blk-pci,drive=media,serial=testmedia"
boot() {
	params="phone.selftest=1 mac80211_hwsim.radios=3 printk.devkmsg=on systemd.setenv=PHONE_SELFTEST_BUTTONS=power systemd.setenv=PHONE_SELFTEST_TOUCH=1 systemd.setenv=PHONE_SELFTEST_USB_PLUG=1 systemd.setenv=PHONE_SELFTEST_LID=1${only:+ phone.selftest-only=$only}${extra_env:+ phone.selftest-env=$extra_env}${extra:+ phone.selftest-extra=1}"
	if [ -n "$2" ]; then
		params="$params phone.selftest-parts=$2"
		[ "$3" = 1 ] && params="$params phone.selftest-fdstore=1"
	fi
	start=$(date +%s)
	timeout "$4" runqemu "$conf" "$rootfs" nographic slirp snapshot bootparams="$params" \
		qemuparams="-audiodev wav,id=snd0,path=$1/audio.wav -device virtio-sound-pci,audiodev=snd0 -device i6300esb -drive if=virtio,format=raw,file=$1/frp.img${extra:+ -drive if=virtio,format=raw,file=$1/extra.img} -monitor unix:$1/monitor.sock,server,nowait -qmp unix:$1/qmp.sock,server,nowait${mem:+ -m $mem}$media" </dev/null >"$1/console.log" 2>&1 &
	qemu=$!
	python3 "$here"/qemu-buttons.py "$1/console.log" "$1/monitor.sock" "$qemu" "$1/qmp.sock" > "$1/buttons.log" &
	buttons=$!
	wait $qemu
	rc=$?
	echo "qemu exited with $rc after $(($(date +%s) - start)) s" > "$1/qemu.exit"
	# timeout's own status: it ended the machine.
	[ $rc = 124 ] && : > "$1/cutoff"
	wait $buttons
	echo $? > "$1/buttons.exit"
}

n=0
while read -r limit planned parts fdstore; do
	n=$((n + 1))
	mkdir -p "$runs/vm$n"
	python3 "$here"/qemu-frp.py make "$runs/vm$n/frp.img" || exit 2
	if [ -n "$extra" ]; then
		python3 "$here"/qemu-extra.py make "$runs/vm$n/extra.img" $extra || exit 2
	fi
	echo "$parts" > "$runs/vm$n/parts"
	echo "$limit $planned" > "$runs/vm$n/limit"
	echo "vm$n: ${parts:-the whole scenario}$([ "$planned" -gt 0 ] && echo ", planned about $planned s"), cut off after $limit s"
	boot "$runs/vm$n" "$parts" "${fdstore:-1}" "$limit" &
done <<EOF
$plan
EOF
wait

# What the host keeps and judges by comes as console files (selftest-boot.sh,
# phone-shell --print-png) in selftest/vm<n>/console/: qemu-console.py takes
# a kernel line printed inside one of their lines out, and names the line
# and fails the run where it cannot.
ok=1 pass=0 cases=0 fdstore=0 cutoff=
mkdir -p /work/build/device-pixel
: > "$runs/records.txt"
for i in $(seq 1 $n); do
	vm=$runs/vm$i
	parts=$(cat "$vm/parts")
	clean=$(sed 's/\x1b\[[0-9;]*m//g' "$vm/console.log" | tr -d '\r')
	echo "=== vm$i: ${parts:-the whole scenario}" | tee -a "$log"
	cat "$vm/console.log" >> "$log"
	cat "$vm/qemu.exit" "$vm/buttons.log"
	if [ -e "$vm/cutoff" ]; then
		read -r limit planned < "$vm/limit"
		echo "vm$i: CUT OFF: still running after its limit of $limit s$([ "$planned" -gt 0 ] && echo " (planned about $planned s)"), $(echo "$clean" | grep -a -c -E 'selftest-boot\.sh\[[0-9]+\]: (PASS|FAIL|SKIP)  ') case results on its console; its report and files never came"
		cutoff="$cutoff vm$i"
		ok=0
	fi
	if [ "$(cat "$vm/buttons.exit")" != 0 ]; then
		echo "vm$i: qemu-buttons.py exited with $(cat "$vm/buttons.exit"): a request on its console not answered, or a stick pulled without the file asked for (PHONE-SELFTEST-ASK above)"
		ok=0
	fi
	# The run's log, its first line to its result, and its records: the
	# runner's own lines, not phone-heartbeat's quotes of them ("last:").
	echo "$clean" | sed -n '/selftest-boot\.sh\[[0-9]*\]: phone-shell selftest/,/selftest-boot\.sh\[[0-9]*\]: PHONE-SELFTEST-RESULT/p'
	echo "$clean" | grep -a -E 'selftest-boot\.sh\[[0-9]+\]: PHONE-SELFTEST-RECORD: ' | grep -a -o 'PHONE-SELFTEST-RECORD: .*' >> "$runs/records.txt"
	python3 "$here"/qemu-console.py files "$vm/console.log" "$vm/console" || ok=0
	for f in "$vm"/console/*.png; do
		[ -e "$f" ] && cp "$f" /work/build/device-pixel/ && echo "device pixel snapshot: $(basename "$f" .png)"
	done
	# A flip's outer display beside its snapshot, 1-bit as its panel holds it.
	for f in "$vm"/console/*.outer.pbm; do
		[ -e "$f" ] && cp "$f" /work/build/device-pixel/ && echo "device outer display snapshot: $(basename "$f" .outer.pbm)"
	done
	for f in cts-device.json cts-device.json.root; do
		[ -e "$vm/console/$f" ] && cp "$vm/console/$f" "$vm/$f"
	done
	results=$(cat "$vm/console/results.txt" 2>/dev/null)
	echo "${results:-no results.txt on its console}"
	cat "$vm/console/fdstore.txt" 2>/dev/null
	cat "$vm/console/watchdogs.txt" 2>/dev/null || echo "vm$i: no watchdogs.txt on its console"
	# The scenario's own result, not the fd store check's.
	result=$(echo "$results" | grep -a -o '^PHONE-SELFTEST-RESULT: [A-Z]* ([0-9]*/[0-9]* cases)' | tail -1)
	case $result in
	*PASS*) ;;
	*) ok=0 ;;
	esac
	read -r p c <<-EOF
	$(echo "$result" | sed -n 's/.*(\([0-9]*\)\/\([0-9]*\) cases)/\1 \2/p')
	EOF
	pass=$((pass + ${p:-0})) cases=$((cases + ${c:-0}))
	if [ -e "$vm/console/fdstore.txt" ]; then
		fdstore=$((fdstore + 1))
		grep -aq "^PHONE-FDSTORE: PASS" "$vm/console/fdstore.txt" || ok=0
	fi
	# systemd's watchdog ended no phone-* unit but those hung on purpose
	# (watchdog-check.sh), in ONLY= runs too.
	grep -aq "^PHONE-WATCHDOGS: PASS" "$vm/console/watchdogs.txt" 2>/dev/null || ok=0
	[ -n "$only" ] && continue
	echo "$results" | grep -aq "PHONE-CTS: PASS" && echo "$results" | grep -aq "PHONE-MODULES: PASS" && [ -s "$vm/cts-device.json" ] || ok=0
done
[ -n "$only" ] || [ $fdstore = 1 ] || ok=0
[ -s "$runs/records.txt" ] && echo "record steps' lines, not judged: $(wc -l < "$runs/records.txt") in $runs/records.txt"
verdict=FAIL
[ $ok = 1 ] && verdict=PASS
echo "PHONE-SELFTEST-RESULT: $verdict ($pass/$cases cases)$([ $n -gt 1 ] && echo ", in $n machines")${cutoff:+;$cutoff cut off by the time limit}"
[ $ok = 1 ]
