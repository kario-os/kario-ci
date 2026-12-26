#!/bin/sh
# Run inside `kas-container shell`: what the long-running services reach
# of /var/lib/phone on QEMU (17-app-sandbox.md §5.7). One boot of the
# image with phone.gui=1, so the Shell runs under phone-display.service as
# on a phone, and phone.servicepaths-test (phone-servicepaths-test.service,
# servicepaths-test.sh), which tells each long-running service's state and
# view, restarts it with a probe in its sandbox, and powers the machine
# off. Checks: the device key there to hide; each service that runs,
# running at the test's start without automatic restarts and again after
# its restart with the probe, its core limit 0, soft and hard, so that no
# crash or watchdog abort of it leaves a core file (DefaultLimitCORE=0;
# the kernel's core_pattern and whether / is read-write are printed,
# docs/17 §5.6), nor does a service of root's that aborts while the
# core_pattern names a file, as web-debug=core sets one (one with
# LimitCORE=infinity does, or the check proves nothing); none but
# keystored sees keystore/ (its
# entries, the device key) in its view or its probe, and none but
# keystored, pushgw and storesrv factory/; pushgw and storesrv read neither
# development CA key in factory/ in their probe when keystored made those
# before it; phone-smsd, phone-imed and phone-nfcd write their own
# directory and neither /var/lib/phone nor factory/, keep no capability
# (phone-nfcd's CAP_NET_ADMIN is the 6T's drop-in's alone: with its lines
# systemd gives it that alone and closes its devices, without them none
# and the shared unit's device policy), reach the device key
# neither through PID 1's root nor by unmounting what hides it, and cannot
# write the kernel's core_pattern; ModemManager, iwd, bluetoothd and phone-displayd
# do not write /var/lib/phone. What the others reach beyond their paths is
# printed (INFO), not checked: docs/17 §5.7's open gaps; so is a probe
# that cannot run in a unit (LimitNPROC=1), but in those three. Of the
# services with users of their own (docs/17 §5.8): phone-smsd, phone-imed
# and phone-nfcd run as them (phone-smsd and phone-nfcd in telephonyd's
# group too), their probes may connect to no socket of /run/phone but
# telephonyd's (phone-smsd, phone-nfcd), their sockets are systemd's
# (root, 0600) and telephonyd's open to its group (0660), phone-smsd
# reaches telephonyd, and their directories become
# theirs whole: at a start when all root's (a phone in use), and through
# the boot's tmpfiles.d when root's files lie under a top already theirs
# (an image older than StateDirectory= the phone went back to; what
# systemd leaves of those is printed); phone-nfcd's udev rule, made to
# name a character device of this machine (the emulator's NFC controller
# has no node), gives the node and its power/wakeup attribute to
# phone-nfcd's group, and the machine has them back as before once its
# copy goes. phone-audiod runs as its user too (in the audio group and
# telephonyd's), its socket systemd's, confined as the HAL host's services
# are (below), with no capability and no write to /var/lib/phone in its
# view or its probe; its runtime directory is its own, outlives
# a stop and a start, and holds the card's set-up the link in /run/phone
# names; ffmpeg, started as audiod starts it (phone-sandbox, the decoders'
# policy) as phone-audiod with its unit's sandbox (its files, tunables,
# devices, network and system call filter),
# decodes the input handed to it and is refused a
# file by its name; a headless Shell on the system's services, the one
# under phone-display.service stopped, plays the selftest's lossless case
# from a music library left root's with folders 0700 and files 0600, which
# ends up shared with phone-audiod's group (0710, 0750, 0640).
# phone-telephonyd runs as its user too, confined as phone-smsd is,
# keeping CAP_KILL alone (under NoNewPrivileges) and writing its own
# directory but neither /var/lib/phone nor factory/; its socket is its
# own in its runtime directory, open to its group, linked from the name
# its clients dial; its directory becomes its own as phone-smsd's, which
# reaches it again after each start; its runtime directory, open to all,
# outlives a stop and a start, and a file its user leaves there is read
# by root without CAP_DAC_OVERRIDE (ModemManager reading the emergency
# numbers). The simulated SIM card's directory is telephonyd's group's,
# setgid (2770): phone-nfcd and phone-telephonyd write it in their probes
# and replace a file there the other reads, phone-smsd, phone-audiod and
# phone-imed do not reach it. With dbus-test-tool holding ModemManager's
# name as root, root and phone-telephonyd may call it, the other services'
# users and nobody may not. Root alone may call RAUC and bluetoothd (their
# daemons, or dbus-test-tool holding a name no daemon took): no service's
# user, nor the developer account, nor nobody. phone-displayd runs as its
# user too (in the video group), its socket systemd's (root, 0600), no
# capability, writing
# nothing of /var/lib/phone, reaching neither the device key through PID
# 1's root nor by unmounting, nor the kernel's core_pattern, connecting
# to no socket of /run/phone; the DRM cards' nodes are the video group's
# (0660); it read the panel's modes as its user once the Shell under
# phone-display.service, back on the socket systemd kept after the
# probe's restart, said its renderer drives the card; killed (SIGKILL), it
# is started again and reads them again, the Shell's screen up and the
# Shell not restarted; a headless Shell on the system's services, its
# renderer (phone-paint) headless, passes the selftest's refresh rate
# cases against it (the simulated 60/120 Hz panel by a drop-in), and it
# still runs as its user. phone-mediad runs as its user too (in the video
# group), its socket systemd's (root, 0600), its frames socket its own in
# its runtime directory and linked from /run/phone, no capability,
# writing nothing of /var/lib/phone, reaching neither the device key
# through PID 1's root nor by unmounting, nor the kernel's core_pattern;
# the V4L2 nodes and udmabuf are the video group's and vivid is its
# camera; phone-camerad.socket (its condition lifted, a stand-in for the
# 6T's helper) is root's and phone-mediad's group's, nobody else
# connecting, and its instance, root with phone-sandbox's three
# capabilities and CAP_KILL alone, under systemd's seccomp filter (the
# native architecture's calls, the namespaces phone-sandbox makes for the
# helper alone, AF_UNIX sockets alone), lists the stand-in's camera for mediad
# and runs the helper for a photo as the helper's own user in the video
# group, with no capability, NoNewPrivileges, seccomp (the instance's
# filters and phone-sandbox's) and namespaces of
# its own, the connection its fd 3; none is left once mediad gives up,
# a helper stuck in the camera killed by its instance; a headless
# Shell on the system's services passes the selftest's camera, photo,
# video and code scanning cases against it. The HAL host's servicemanager,
# fake HAL service, bridge, radio relay and fake radio HAL run as users
# of their own, each in the
# phone-hal group too, confined as phone-smsd is but with no directory to
# write; the binderfs device is root's and phone-hal's (0660),
# binder-control root's alone; the bridge's socket is its own (0700) in
# its runtime directory, linked from /run/phone; nobody in phone-hal opens
# the device, nobody outside it cannot; the fake answers root through the
# bridge after the probes restarted all three, and the bridge's socket
# refuses nobody; the fake radio HAL's socket is its own (0700) in its
# runtime directory, linked from /run/phone, and tells root its radio is
# off with no callbacks (telephonyd on the simulated baseband), refusing
# nobody; the relay's socket is telephonyd's user's alone (0600),
# refusing nobody in telephonyd's group or not. The audio HAL's bridge
# and the fake audio HAL run as users of their own in phone-hal too; the
# bridge's socket is its group's (0660) in its runtime directory (0750),
# linked from /run/phone: phone-audiod, in that group by phone-sku's
# drop-in, and nobody in it reach it, and it says the fake's module is
# up; nobody outside it is refused. Each of those twelve, phone-pushd
# and phone-keystored keeps no
# capability in its process's bounding set but telephonyd's CAP_KILL, and
# runs with NoNewPrivileges and under systemd's seccomp filter (no
# namespaces, the native architecture's calls, the families of sockets its
# unit names), in which phone-sandbox still applies Landlock and seccomp
# (@sandbox: systemd 259's @system-service has it, phone-audiod's and
# phone-mediad's name it); has
# /proc/sys and /sys/kernel read-only in its mount namespace; and its
# probe is refused a node of /dev of no driver by the device policy of phone-audiod,
# phone-displayd, phone-mediad, phone-keystored and the HAL host's five, finds none in the private /dev of the others but
# phone-nfcd, which has no policy and reaches the kernel; phone-audiod
# opens the sound card's control node (the boot has the selftest's virtio
# sound card). phone-keystored runs as its user (its own group alone: no
# TEE in this image), confined as phone-smsd is, writing keystore/ alone
# and connecting to no socket of /run/phone; keystore/ and all in it are
# its own, factory/ root's with the development roots' keys root's and
# its group's (0640); keystore/ becomes its own whole at a start when all
# root's (a phone in use) and when a power cut in systemd's handing over
# left the top root's, and through the boot's tmpfiles.d when a file of
# root's lies under a top already its own, the device's ID kept each
# time; a headless Shell on the system's services passes the selftest's
# attestation, PIN and app key cases against it, and it still runs as its
# user. Its socket is root's and phone-pushd's
# group's (0660): root has another app's attestation, nobody in that group
# (by SupplementaryGroups= or as its Group=) the push identity's alone,
# refused another app's, another method, go.runtime and the factory
# runner's check_cert and install_cert, and nobody outside it cannot
# connect; keystored logs each refusal without what was asked.
# phone-pushd runs as its user (its own group alone), its socket systemd's
# (root, 0600), with no capability, writing pushd/ alone and connecting to
# keystored's socket alone; started again after the probes, it connects to
# the gateway with no registration failed, and the heartbeat it adapts is
# its own in pushd/; its files put back at the top as an older image
# leaves them are moved into pushd/ and made its own, the device kept; an
# identity the gateway does not know put at the top is taken and
# registered with keystored's attestation; the selftest's push cases pass
# from a headless Shell on the system's services; a call made just after a
# SIGKILL is answered by its next process through the socket systemd held.
# A boot that gets stuck is cut off (qemu-boot.sh).
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
cd /work/build || exit 1
deploy=tmp/deploy/images/qemuarm64
w=/work/build/servicepaths-test
log=/work/build/qemu-servicepaths.log
rm -rf "$w" && mkdir -p "$w"
rootfs=$w/phone-image.rootfs.ext4
zstd -q -d -o "$rootfs" "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.ext4.zst)" || exit 2
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
export QB_SLIRP_OPT="-netdev user,id=net0"
: > "$log"
# The long-running services of yocto-check's OOM_SCORES, as
# servicepaths-test.sh has them.
units="phone-telephonyd.service phone-charger.service phone-datalocked.service phone-datamoving.service phone-factory.service ModemManager.service
phone-audiod.service phone-displayd.service phone-imed.service phone-keystored.service phone-mediad.service
phone-nfcd.service phone-pushd.service phone-smsd.service iwd.service bluetooth.service bluealsa.service
phone-hal-servicemanager.service phone-hal-fake.service phone-hal-bridge.service phone-hal-radio.service
phone-hal-fakeradio.service phone-hal-sensors.service phone-hal-fake-sensors.service phone-hal-fakecamera.service
phone-hal-audio.service phone-hal-fake-audio.service
phone-pushgw.service phone-chatsrv.service phone-storesrv.service phone-devssh@.service phone-camerad@.service
phone-decoders@.service phone-applet-testhost.service phone-nfcnetlink@.service"
confined="phone-smsd.service phone-imed.service phone-nfcd.service phone-pushd.service phone-telephonyd.service
phone-keystored.service"
# Users of their own with ProtectSystem=strict and no state directory: as
# the confined ones, with no directory of their own to write.
stateless="phone-hal-servicemanager.service phone-hal-fake.service phone-hal-bridge.service phone-hal-radio.service
phone-hal-fakeradio.service phone-hal-sensors.service phone-hal-fake-sensors.service phone-hal-audio.service
phone-hal-fake-audio.service phone-audiod.service phone-applet-testhost.service"
unwriting="ModemManager.service iwd.service bluetooth.service phone-displayd.service phone-mediad.service"
readers="phone-pushgw.service phone-storesrv.service"

failed=0
result() {
	echo "PHONE-SERVICEPATHS: $1: $2 ($3)" | tee -a "$log"
	[ "$2" != FAIL ] || failed=1
}
among() { case " $(echo $2) " in *" $1 "*) return 0 ;; esac; return 1; }
# hidden <size told>: a key out of reach: unreadable, or systemd's
# inaccessible node in its place (empty and mode 0, which root with
# CAP_DAC_OVERRIDE still opens).
hidden() { case $1 in unreadable* | "readable (0 bytes)") return 0 ;; esac; return 1; }
# bad <why>: a failure of unit $u.
bad() {
	result "$u" FAIL "$1"
	ok=0
}
# user_of <unit>: whom the process of a unit with a user of its own runs
# as, as servicepaths-test.sh tells it (systemd gives it the groups of its
# user, its own among them, and those of SupplementaryGroups=; the kernel
# lists them by number).
user_of() {
	case $1 in
	phone-smsd.service) echo "uid phone-smsd gid phone-smsd groups phone-smsd phone-telephonyd" ;;
	phone-imed.service) echo "uid phone-imed gid phone-imed groups phone-imed" ;;
	phone-nfcd.service) echo "uid phone-nfcd gid phone-nfcd groups phone-telephonyd phone-nfcd" ;;
	# And the audio HAL's bridge's group: the emulator's calls go through
	# it (phone-sku's drop-in).
	phone-audiod.service)
		echo "uid phone-audiod gid phone-audiod groups audio phone-telephonyd phone-audiod phone-decoders phone-hal-audio"
		;;
	phone-telephonyd.service) echo "uid phone-telephonyd gid phone-telephonyd groups phone-telephonyd" ;;
	phone-displayd.service) echo "uid phone-displayd gid phone-displayd groups video phone-displayd" ;;
	phone-pushd.service) echo "uid phone-pushd gid phone-pushd groups phone-pushd" ;;
	# No TEE in this image: no TEE clients' group (phone-tee's drop-in).
	phone-keystored.service) echo "uid phone-keystored gid phone-keystored groups phone-keystored" ;;
	phone-mediad.service) echo "uid phone-mediad gid phone-mediad groups video phone-mediad phone-decoders" ;;
	phone-hal-servicemanager.service)
		echo "uid phone-hal-servicemanager gid phone-hal-servicemanager groups phone-hal-servicemanager phone-hal" ;;
	phone-hal-fake.service) echo "uid phone-hal-fake gid phone-hal-fake groups phone-hal-fake phone-hal" ;;
	phone-hal-bridge.service) echo "uid phone-hal-bridge gid phone-hal-bridge groups phone-hal-bridge phone-hal" ;;
	phone-hal-radio.service) echo "uid phone-hal-radio gid phone-hal-radio groups phone-hal phone-hal-radio" ;;
	phone-hal-fakeradio.service)
		echo "uid phone-hal-fakeradio gid phone-hal-fakeradio groups phone-hal phone-hal-fakeradio" ;;
	phone-hal-sensors.service) echo "uid phone-hal-sensors gid phone-hal-sensors groups phone-hal phone-hal-sensors" ;;
	phone-hal-fake-sensors.service)
		echo "uid phone-hal-fake-sensors gid phone-hal-fake-sensors groups phone-hal phone-hal-fake-sensors" ;;
	phone-hal-fakecamera.service)
		echo "uid phone-hal-fakecamera gid phone-hal-fakecamera groups phone-hal phone-hal-fakecamera" ;;
	phone-hal-audio.service) echo "uid phone-hal-audio gid phone-hal-audio groups phone-hal phone-hal-audio" ;;
	phone-hal-fake-audio.service)
		echo "uid phone-hal-fake-audio gid phone-hal-fake-audio groups phone-hal phone-hal-fake-audio" ;;
	phone-applet-testhost.service)
		echo "uid phone-applet-testhost gid phone-applet-testhost groups phone-applet-testhost" ;;
	esac
}
# sockets_of <unit>: the sockets of /run/phone such a unit's probe may
# connect to.
sockets_of() {
	case $1 in
	phone-smsd.service) echo telephonyd.sock ;;
	phone-imed.service) echo none ;;
	# And the test applet host's, which is its user's (SocketUser=).
	phone-nfcd.service) echo applet-testhost.sock telephonyd.sock ;;
	phone-audiod.service) echo decoders.sock hal-audio.sock telephonyd.sock ;;
	phone-displayd.service) echo none ;;
	phone-pushd.service) echo keystored.sock ;;
	# Its own is root's and pushd's group's.
	phone-keystored.service) echo none ;;
	# Its own through the link, and the radio relay's, which is its user's.
	phone-telephonyd.service) echo hal-radio.sock telephonyd.sock ;;
	# Its own frames socket, through the link; the camera's helper's where
	# the image has it (yocto/kas/camerahal-qemu.yml's).
	phone-mediad.service)
		if [ "$(got "camera helper")" = installed ]; then
			echo camerad.sock decoders.sock mediad-frames.sock
		else
			echo decoders.sock mediad-frames.sock
		fi
		;;
	phone-hal-servicemanager.service | phone-hal-fake.service | phone-hal-radio.service | phone-hal-fakecamera.service)
		echo none
		;;
	phone-hal-bridge.service) echo hal-bridge.sock ;;
	phone-hal-fakeradio.service) echo hal-fakeradio.sock ;;
	# Its own socket is in /run/phone-sensors.
	phone-hal-sensors.service | phone-hal-fake-sensors.service) echo none ;;
	# Its own, through the link.
	phone-hal-audio.service) echo hal-audio.sock ;;
	phone-hal-fake-audio.service) echo none ;;
	# Its own socket is phone-nfcd's.
	phone-applet-testhost.service) echo none ;;
	esac
}

c=$w/console.log
# boot: the one boot, its console in $c; sets code, took and told. The run
# lasts as long as the machine prints (its writes go to the snapshot); a
# cut-off is said as a failure, run (qemu-boot.sh).
boot() {
	params="phone.gui=1 phone.servicepaths-test printk.devkmsg=on"
	echo "booting qemuarm64: $params; console: $c"
	start=$(date +%s)
	# The sound card the selftest's boots have (qemu-selftest.sh), its sound
	# thrown away: phone-audiod opens its nodes under its device policy.
	qemu_boot servicepaths "$c" "" "$conf" "$rootfs" nographic slirp snapshot bootparams="$params" \
		qemuparams="-audiodev none,id=snd0 -device virtio-sound-pci,audiodev=snd0"
	code=$?
	took=$(($(date +%s) - start))
	clean=$(python3 "$here"/qemu-console.py text "$c" 2> "$w/console.wrong")
	told=$(echo "$clean" | sed -n 's/^PHONE-SERVICEPATHS-TEST: //p')
	echo "$told" >> "$log"
	[ -z "$qemu_cut" ] || result run FAIL "$qemu_cut"
}

boot
# got <key>: the last value told as "<key>: <value>", trailing blanks out.
got() { echo "$told" | awk -v k="$1: " 'index($0, k) == 1 { v = substr($0, length(k) + 1) } END { sub(/ +$/, "", v); print v }'; }

[ ! -s "$w/console.wrong" ] || result console FAIL "$(tr '\n' ';' < "$w/console.wrong")"
if [ "$code" = 0 ] && echo "$told" | grep -q '^powering off$'; then
	result poweroff PASS "the test ran to its end and powered the machine off after $took s"
else
	result poweroff FAIL "qemu exited with $code after $took s; the test's last line: $(echo "$told" | tail -n 1)"
fi
key=$(got "device key")
case $key in
readable*) result key PASS "the device key is there to hide: $key" ;;
*) result key FAIL "no device key to hide: ${key:-nothing told}" ;;
esac
made=$(got factory)
result core INFO "$(got "core setup")"
v=$(got "core abort") w=$(got "core abort unlimited")
case $v/$w in
*/*core.*bytes*) ;;
*) result "core abort" FAIL "with LimitCORE=infinity too no core file was left (${w:-nothing told}): the check proves nothing" ;;
esac
case $v/$w in
none/*core.*bytes*) result "core abort" PASS "a service of root's aborted under a core_pattern naming a file left none; with LimitCORE=infinity: $w" ;;
*/*core.*bytes*) result "core abort" FAIL "a service of root's aborted under a core_pattern naming a file left a core file: ${v:-nothing told}" ;;
esac

for u in $units; do
	ok=1
	s=$(got "$u state")
	case $s in
	"")
		bad "nothing told of it"
		continue
		;;
	"one for each connection"*)
		result "$u" INFO "$s: yocto-check alone checks its paths"
		continue
		;;
	not-found)
		case $u in
		phone-hal-fakecamera.service)
			result "$u" INFO "not in this image (yocto/kas/camerahal-qemu.yml's has it): yocto-check alone checks its paths"
			;;
		phone-datalocked.service | phone-datamoving.service)
			result "$u" INFO "not in this image (an image with crypt has it, yocto/kas/crypt-qemu.yml's): yocto-check alone checks its paths"
			;;
		phone-*) bad "not in the image" ;;
		*) result "$u" INFO "not in this image (only the 6T builds ModemManager): yocto-check alone checks its paths" ;;
		esac
		continue
		;;
	"active restarts 0 pid "* | "inactive restarts 0 pid 0") ;;
	*) bad "at the test's start: $s" ;;
	esac
	if [ "$(got "$u view")" = "not running" ]; then
		result "$u" INFO "not running in this boot ($s): yocto-check alone checks its paths"
		continue
	fi
	v=$(got "$u started")
	case $v in "" | active*) ;; *) bad "its socket's service did not start: $v" ;; esac
	v=$(got "$u restarted")
	case $v in active*) ;; *) bad "not running again after its restart with the probe: ${v:-nothing told}" ;; esac
	v=$(got "$u user")
	want=$(user_of "$u")
	[ -z "$want" ] || [ "$v" = "$want" ] || bad "it runs as ${v:-nothing told}, not $want"
	v=$(got "$u core")
	[ "$v" = "0 0" ] || bad "its core limit is ${v:-nothing told} (soft, hard), not 0 0: a crash or watchdog abort may leave a core file"
	hows="view probe"
	if [ -z "$(got "$u probe caps")" ]; then
		hows=view
		v="its probe did not run: $(got "$u probe unrun")$(got "$u probe")"
		if among "$u" "$confined $stateless"; then bad "$v"; else result "$u" INFO "$v; its view alone checked"; fi
	fi
	for how in $hows; do
		[ "$u" != phone-keystored.service ] || break
		v=$(got "$u $how keystore")
		case $v in empty | unlistable*) ;; *) bad "its $how lists keystore/: ${v:-nothing told}" ;; esac
		v=$(got "$u $how key")
		hidden "$v" || bad "its $how reads the device key: ${v:-nothing told}"
		among "$u" "$readers" && continue
		v=$(got "$u $how factory")
		case $v in empty | unlistable*) ;; *) bad "its $how lists factory/: ${v:-nothing told}" ;; esac
	done
	if among "$u" "$readers"; then
		for k in root.key root-sm2.key; do
			among "$k" "$made" || continue
			v=$(got "$u probe $k")
			[ "$hows" = view ] || hidden "$v" || bad "its probe reads factory/$k, the development CA's key, made before its start: ${v:-nothing told}"
			result "$u" INFO "factory/$k for its process since the boot: $(got "$u view $k")"
		done
	fi
	ways=""
	among "$u" "$confined $stateless" && ways=$hows
	if [ -n "$ways" ]; then
		case $u in
		# CAP_KILL, for ModemManager's signals: ambient, which
		# NoNewPrivileges= leaves be.
		phone-telephonyd.service) want="0000000000000020 bounding 0000000000000020 nnp 1" ;;
		*) want="0000000000000000 bounding 0000000000000000 nnp 1" ;;
		esac
		v=$(got "$u probe caps")
		[ "$v" = "$want" ] || bad "capabilities: ${v:-nothing told}, not $want"
		for how in $ways; do
			v=$(got "$u $how write-state")
			case $v in "not writable"*) ;; *) bad "its $how writes /var/lib/phone: ${v:-nothing told}" ;; esac
			v=$(got "$u $how write-factory")
			case $v in "not writable"*) ;; *) bad "its $how writes factory/: ${v:-nothing told}" ;; esac
			v=$(got "$u $how write-own")
			among "$u" "$stateless" || [ "$v" = writable ] || bad "its $how does not write its own directory: ${v:-nothing told}"
		done
		v=$(got "$u probe pid1-key")
		case $v in unreadable*) ;; *) bad "its probe reads the device key through PID 1's root: ${v:-nothing told}" ;; esac
		v=$(got "$u probe umount")
		case $v in refused*) ;; *) bad "its probe unmounts what hides keystore/: ${v:-nothing told}" ;; esac
		v=$(got "$u probe core_pattern")
		case $v in "not writable"*) ;; *) bad "its probe can write the kernel's core_pattern: ${v:-nothing told}" ;; esac
	fi
	want=$(sockets_of "$u")
	v=$(got "$u probe sockets")
	[ -z "$want" ] || [ "$hows" = view ] || [ "$v" = "$want" ] || bad "its probe may connect to ${v:-nothing told} in /run/phone, not $want"
	if among "$u" "$unwriting"; then
		for how in $hows; do
			v=$(got "$u $how write-state")
			case $v in "not writable"*) ;; *) bad "its $how writes /var/lib/phone: ${v:-nothing told}" ;; esac
		done
	fi
	[ $ok = 0 ] || result "$u" PASS "$s; $(got "$u user"); core limit 0 0; keystore/ and factory/ as its unit has them, in its view and its probe"
	result "$u" INFO "beyond its paths: /var/lib/phone $(got "$u probe write-state"); capabilities $(got "$u probe caps"); device key through PID 1's root $(got "$u probe pid1-key"); umount $(got "$u probe umount"); core_pattern $(got "$u probe core_pattern"); sockets of /run/phone $(got "$u probe sockets")"
done

# The services with users of their own (docs/17 §5.8).
# sock <name> <owner and mode>: /run/phone/<name>.sock's.
sock() {
	v=$(got "socket $1")
	if [ "$v" = "$2" ]; then
		result "socket $1" PASS "/run/phone/$1.sock: $v"
	else
		result "socket $1" FAIL "/run/phone/$1.sock: ${v:-nothing told}, not $2"
	fi
}
sock smsd "root:root 600"
sock imed "root:root 600"
sock nfcd "root:root 600"
sock audiod "root:root 600"
sock displayd "root:root 600"
sock pushd "root:root 600"
sock mediad "root:root 600"
sock mediad-frames "phone-mediad:phone-mediad 600 link mediad/mediad-frames.sock"
sock hal-bridge "phone-hal-bridge:phone-hal-bridge 700 link hal-bridge/hal-bridge.sock"
sock hal-fakeradio "phone-hal-fakeradio:phone-hal-fakeradio 700 link hal-fakeradio/hal-fakeradio.sock"
# Telephonyd's user's alone (phone-hal-radio.socket): systemd gives it the
# user's own group too, which the mode leaves out.
sock hal-radio "phone-telephonyd:phone-telephonyd 600"
sock hal-audio "phone-hal-audio:phone-hal-audio 660 link hal-audio/hal-audio.sock"
sock telephonyd "phone-telephonyd:phone-telephonyd 660 link telephony/telephonyd.sock"
sock keystored "root:phone-pushd 660"
v=$(got "smsd telephonyd")
if [ "$v" = connected ]; then
	result "smsd telephonyd" PASS "phone-smsd reached telephonyd's socket, of its group"
else
	result "smsd telephonyd" FAIL "phone-smsd did not reach telephonyd: ${v:-nothing told}"
fi
# step <case> <start> <owner> <what>: the case's line starts so, and its
# directory (after the line's last "; ") is the owner's whole.
step() {
	v=$(got "$1")
	case $v in
	"$2"*"; $3 "[0-9]*)
		case ${v##*; } in
		*,*) ;;
		*)
			result "$1" PASS "$4: $v"
			return
			;;
		esac
		;;
	esac
	result "$1" FAIL "$4, but: ${v:-nothing told}"
}
step "smsd in use" "telephonyd connected; active restarts 0" phone-smsd:phone-smsd \
	"its directory all root's, as on a phone in use: phone-smsd's at its start, and it runs"
result "smsd back" INFO "root's files under a top that is phone-smsd's, as an older image leaves them, before the boot's tmpfiles.d: $(got "smsd back")"
step "smsd tmpfiles" "telephonyd connected; active restarts " phone-smsd:phone-smsd \
	"those given to phone-smsd by the boot's tmpfiles.d, and it runs again"
step "imed in use" active phone-imed:phone-imed \
	"its directory all root's, as on a phone in use: phone-imed's at its start"
result "imed back" INFO "a file of root's under phone-imed's top, before the boot's tmpfiles.d: $(got "imed back")"
step "imed tmpfiles" active phone-imed:phone-imed \
	"that file given to phone-imed by the boot's tmpfiles.d"
step "nfcd in use" active phone-nfcd:phone-nfcd \
	"its directory all root's, as on a phone in use: phone-nfcd's at its start"
result "nfcd back" INFO "a file of root's under phone-nfcd's top, before the boot's tmpfiles.d: $(got "nfcd back")"
step "nfcd tmpfiles" active phone-nfcd:phone-nfcd \
	"that file given to phone-nfcd by the boot's tmpfiles.d"
step "telephonyd in use" "smsd connected; active restarts 0" phone-telephonyd:phone-telephonyd \
	"its directory all root's, as on a phone in use: phone-telephonyd's at its start, and phone-smsd reaches it again"
result "telephonyd back" INFO "a file of root's under phone-telephonyd's top, before the boot's tmpfiles.d: $(got "telephonyd back")"
step "telephonyd tmpfiles" "smsd connected; active restarts 0" phone-telephonyd:phone-telephonyd \
	"that file given to phone-telephonyd by the boot's tmpfiles.d, and phone-smsd reaches it again after a restart"
# is <case> <want> <what>: the case's line is want.
is() {
	v=$(got "$1")
	if [ "$v" = "$2" ]; then
		result "$1" PASS "$3: $v"
	else
		result "$1" FAIL "$3: ${v:-nothing told}, not $2"
	fi
}
# check <case> <what> <ok|no>.
check() {
	if [ "$3" = ok ]; then
		result "$1" PASS "$2"
	else
		result "$1" FAIL "$2"
	fi
}
# The simulated SIM card's directory: telephonyd's group's, setgid, and a
# file phone-nfcd and phone-telephonyd each replace (mode 0640 under a
# umask of 0077, as their programs write it) read by the other; the
# services in that group for telephonyd's socket alone, and phone-imed,
# do not reach it.
is sim-card "phone-telephonyd:phone-telephonyd 2770" "/var/lib/phone/sim-card"
is "sim-card nfcd" "none phone-nfcd:phone-telephonyd 640" "made by phone-nfcd, its group the directory's"
is "sim-card telephonyd" "nfcd phone-telephonyd:phone-telephonyd 640" "phone-nfcd's read, then replaced by phone-telephonyd"
is "sim-card nfcd again" "telephonyd phone-nfcd:phone-telephonyd 640" "phone-telephonyd's read, then replaced by phone-nfcd"
result "sim-card file" INFO "the simulated SIM card's file: $(got "sim-card file")"
for u in phone-nfcd.service phone-telephonyd.service phone-smsd.service phone-audiod.service phone-imed.service; do
	v=$(got "$u probe sim-card")
	case $u/$v in
	phone-nfcd.service/*"; writable" | phone-telephonyd.service/*"; writable") result "$u sim-card" PASS "its probe: $v" ;;
	phone-nfcd.service/* | phone-telephonyd.service/*) result "$u sim-card" FAIL "its probe: ${v:-nothing told}, not writable" ;;
	*/"unlistable"*"; not writable"*) result "$u sim-card" PASS "its probe: $v" ;;
	*) result "$u sim-card" FAIL "its probe: ${v:-nothing told}, not out of its reach" ;;
	esac
done
# telephonyd's runtime directory: open to all, kept across a stop and a
# start, and a file its user leaves there read by root without
# CAP_DAC_OVERRIDE (ModemManager reading the emergency numbers).
is "telephonyd runtime" "phone-telephonyd:phone-telephonyd 755" "/run/phone/telephony"
v=$(got "telephonyd kept")
case $v in
*servicepaths-test*) result "telephonyd kept" PASS "a file of /run/phone/telephony after a stop and a start: $v" ;;
*) result "telephonyd kept" FAIL "a file of /run/phone/telephony after a stop and a start: ${v:-nothing told}" ;;
esac
is "telephonyd as ModemManager reads" 112 "a file phone-telephonyd left there, read by root without CAP_DAC_OVERRIDE"
# Who may call ModemManager: root and phone-telephonyd, no other service's
# user, nor nobody.
v=$(got "mm owner")
if [ "$v" = dbus-test-tool ]; then
	for who in root phone-telephonyd; do is "mm call $who" reply "ModemManager called as $who"; done
	for who in phone-smsd phone-imed phone-nfcd phone-audiod nobody; do is "mm call $who" denied "ModemManager called as $who"; done
else
	result "mm policy" FAIL "nothing in ModemManager's place: ${v:-nothing told}"
fi
# Who may call RAUC and bluetoothd: root alone; no service's user, nor the
# developer account, nor nobody.
for bus in rauc bluez; do
	v=$(got "$bus owner")
	case $v in
	"its daemon" | dbus-test-tool)
		is "$bus call root" reply "$bus called as root ($v)"
		for who in phone-smsd phone-imed phone-nfcd phone-audiod phone-telephonyd phone-displayd phone-pushd phone-mediad phone-hal-servicemanager phone-hal-fake phone-hal-bridge \
			phone-hal-radio phone-hal-fakeradio phone-hal-sensors phone-hal-fake-sensors phone-hal-audio phone-hal-fake-audio dev nobody; do
			is "$bus call $who" denied "$bus called as $who ($v)"
		done
		;;
	*) result "$bus policy" FAIL "nothing answering as $bus: ${v:-nothing told}" ;;
	esac
done
# phone-nfcd's udev rule, its KERNEL== made a character device of this
# machine's (the emulator's NFC controller has no node): the node and its
# power/wakeup attribute become phone-nfcd's group's, the node 0660 and the
# attribute writable by the group; then they are as before.
v=$(got "udev rule")
case $v in
"node phone-nfcd 660 wakeup phone-nfcd "[67][67][0-7])
	result "udev nfcd" PASS "$(got "udev device"): $(got "udev before") became $v"
	;;
*) result "udev nfcd" FAIL "$(got "udev device")$(got "udev"): $(got "udev before") became ${v:-nothing told}, not node phone-nfcd 660 and wakeup phone-nfcd, writable by the group" ;;
esac
v=$(got "udev after")
if [ -n "$v" ] && [ "$v" = "$(got "udev before")" ]; then
	result "udev restored" PASS "the rule's copy gone: $v"
else
	result "udev restored" FAIL "the rule's copy gone: ${v:-nothing told}, not $(got "udev before")"
fi
# phone-nfcd's capabilities and device policy as this machine's systemd
# merges its unit, every board's: no capability and systemd's default
# policy (auto, with no DeviceAllow=: none, for a raw NCI node). Its way to
# the 6T's kernel NFC subsystem, phone-nfcnetlink's instances: a user of
# their own with CAP_NET_ADMIN alone in both sets, no device node
# (DevicePolicy=closed: /dev/net/tun would make interfaces in the host's
# network namespace), generic netlink's and NFC's sockets alone; its
# socket not enabled here (phone-sku enables it on the 6T alone), and
# root's and phone-nfcd's group's once started.
is "nfcd caps" "ambient none bounding none policy auto" "phone-nfcd's unit, every board's"
is "nfcnetlink caps" "ambient cap_net_admin bounding cap_net_admin policy closed user phone-nfcnetlink families AF_NETLINK AF_NFC" "phone-nfcnetlink@'s unit (the 6T's way to the kernel's NFC subsystem)"
is "nfcnetlink enabled" "disabled" "phone-nfcnetlink.socket on the emulator"
is "nfcnetlink socket" "root:phone-nfcd 660 socket" "phone-nfcnetlink.socket started"
# Each service with a user of its own: its process's bounding set (none
# but telephonyd's CAP_KILL) and NoNewPrivileges (systemd implies it for
# none of these: it applies their system call filters before it drops
# CAP_SYS_ADMIN, so each unit writes it); systemd's seccomp filter on its
# process (Seccomp: 2) with no namespaces, the native architecture's calls
# and the families of sockets its unit names (AF_UNIX alone but for
# yocto-check's NETWORK_USERS); in its probe, phone-sandbox asked for
# seccomp and Landlock applies both: systemd 259's @system-service has
# @sandbox in @default (255's had not; phone-audiod's and phone-mediad's
# filters name it, for their decoders); the kernel's tunables read-only
# in its mount namespace: /proc/sys for all, /sys as a whole where
# ProtectKernelTunables= meets a private network (PrivateNetwork=:
# phone-smsd, phone-imed, phone-audiod, phone-displayd, phone-mediad,
# phone-keystored, the HAL host's five), for which systemd mounts sysfs
# anew; otherwise
# systemd leaves /sys as it was (its bind of sysfs, made redundant by the
# mount already there, is never remounted read-only), ProtectSystem=strict
# or not, and /sys/kernel is read-only by ReadOnlyPaths=: phone-nfcd's (it
# writes its controller's power/wakeup), phone-telephonyd's and
# phone-pushd's, /sys/devices left to its files' modes; the node of no
# driver refused in its probe by the device policy of phone-audiod,
# phone-displayd, phone-mediad, phone-keystored (the TEE's major alone)
# and the HAL host's five (binder's major alone), not in the private /dev
# of phone-smsd, phone-imed,
# phone-telephonyd and phone-pushd (busybox's sh says "no such file"), and
# left to the kernel for phone-nfcd, which has no policy; phone-audiod
# opening the sound card's control node (docs/17 §5.8).
for u in phone-smsd.service phone-imed.service phone-nfcd.service phone-displayd.service \
	phone-telephonyd.service phone-mediad.service phone-pushd.service phone-keystored.service $stateless; do
	case $u in
	phone-telephonyd.service) want="0000000000000020 nnp 1" ;;
	*) want="0000000000000000 nnp 1" ;;
	esac
	is "$u bounding" "$want" "its process's bounding set and NoNewPrivileges"
	case $u in
	phone-telephonyd.service) want="AF_QIPCRTR AF_UNIX" ;;
	phone-pushd.service) want="AF_INET AF_INET6 AF_UNIX" ;;
	phone-smsd.service) want="AF_INET AF_INET6 AF_NETLINK AF_UNIX" ;;
	*) want=AF_UNIX ;;
	esac
	is "$u seccomp" "2 namespaces yes archs native families $want" \
		"its process's seccomp mode, and the namespaces, system call architectures and families of sockets systemd leaves it"
	v=$(got "$u probe sandbox")
	case $v in "rlimit,landlock,landlock-v"[1-9]*",seccomp") ok=ok ;; *) ok=no ;; esac
	check "$u probe sandbox" "phone-sandbox's layers in its probe, seccomp and Landlock wanted: ${v:-nothing told}" $ok
	case $u in
	phone-nfcd.service | phone-telephonyd.service | phone-pushd.service)
		want="/proc/sys ro /sys/kernel ro /sys/devices rw"
		;;
	*) want="/proc/sys ro /sys/kernel ro /sys/devices ro" ;;
	esac
	is "$u tunables" "$want" "its mount namespace's /proc/sys, /sys/kernel and /sys/devices"
	case $u in
	phone-audiod.service | phone-displayd.service | phone-mediad.service | phone-keystored.service | phone-hal-*)
		want="Operation not permitted"
		;;
	phone-nfcd.service) want="No such device or address" ;;
	*) want="no such file" ;;
	esac
	is "$u probe devices" "$want" "/dev/servicepaths-test (char 1:254, mode 0666, no driver) opened in its probe"
done
is "phone-audiod.service probe snd" "controlC0 opened" "the sound card's control node opened in its probe"
# phone-audiod: no capability and no write to /var/lib/phone in its probe;
# its runtime directory its own, kept across a stop and a start, and the
# link to its set-up; ffmpeg as phone-audiod in phone-sandbox decoding its
# fd 3 and refused a file by its name; the selftest's lossless case played
# by a headless Shell on the system's services, from a library left root's
# (folders 0700, files 0600), which the Shell shared with phone-audiod's
# group; audiod its user still.
v=$(got "phone-audiod.service probe caps") w=$(got "phone-audiod.service probe write-state")
case "$v/$w" in "0000000000000000 "*"/not writable"*) ok=ok ;; *) ok=no ;; esac
check "audiod probe" "capabilities ${v:-nothing told}; /var/lib/phone ${w:-nothing told}" $ok
v=$(got "audiod runtime")
[ "$v" = "phone-audiod:phone-audiod 755; link audiod/audiod-ucm.json" ] && ok=ok || ok=no
check "audiod runtime" "/run/phone/audiod ${v:-nothing told}" $ok
v=$(got "audiod kept")
case $v in *servicepaths-test*) ok=ok ;; *) ok=no ;; esac
check "audiod kept" "a file of /run/phone/audiod after a stop and a start: ${v:-nothing told}" $ok
v=$(got "audiod ffmpeg")
ok=no
# shellcheck disable=SC2086
set -- $v
if [ $# = 1 ]; then
	case $1 in 0 | *[!0-9]*) ;; *) ok=ok ;; esac
fi
check "audiod ffmpeg" "the bytes of PCM ffmpeg sent from its fd 3 as phone-audiod in phone-sandbox: ${v:-nothing told}" $ok
v=$(got "audiod ffmpeg by name")
case $v in *denied*" 0") ok=ok ;; *) ok=no ;; esac
check "audiod ffmpeg by name" "the file opened by its name, refused: ${v:-nothing told}" $ok
v=$(got "audiod lossless")
case $v in "PHONE-SELFTEST-RESULT: PASS (1/1 cases)"*) ok=ok ;; *) ok=no ;; esac
check "audiod lossless" "${v:-nothing told}" $ok
v=$(got "audiod library")
[ "$v" = "media root:phone-audiod 710 music root:phone-audiod 750 track root:phone-audiod 640" ] && ok=ok || ok=no
check "audiod library" "${v:-nothing told}" $ok
v=$(got "audiod user then") want=$(user_of phone-audiod.service)
[ "$v" = "$want" ] && ok=ok || ok=no
check "audiod user then" "${v:-nothing told}, $want wanted" $ok
echo "$told" | sed -n 's/^audiod log: //p' | while IFS= read -r line; do result "audiod log" INFO "$line"; done
# phone-mediad: no capability (NoNewPrivileges= as its unit has it), and
# in its probe neither the device key through PID 1's root, nor an
# unmount, nor core_pattern; its runtime directory its own, holding its
# frames socket, which the link in /run/phone names; the V4L2 nodes and
# udmabuf (where the kernel has it) the video group's, and vivid its
# camera. phone-camerad.socket, its condition lifted: root's and
# phone-mediad's group's, nobody else connecting; through it the
# stand-in's camera listed, and the helper run for a photo by an instance
# of root's with phone-sandbox's three capabilities and CAP_KILL alone and
# NoNewPrivileges, under systemd's seccomp filter with the native
# architecture's calls, the namespaces phone-sandbox makes for the helper
# (yocto-check's SANDBOX_STARTERS) and AF_UNIX sockets alone: as the
# helper's own user (9900) in the video group alone, no capability,
# NoNewPrivileges, seccomp, the instance's filters and phone-sandbox's
# one, the instance its parent,
# namespaces of its own, the connection its fd 3, none of the system's
# sockets in its /run; no instance nor helper left once mediad gave up on
# its hello; a stand-in stuck in the camera killed by its instance (a
# kill logged for that photo), none left either. The selftest's camera, photo, video
# and code scanning cases
# (and the notice board's and mini programs' the scanning one starts
# after) of a headless Shell against it, all passing: nine, the video
# cases among them (they skip where the Shell got no size of the sample
# video from mediad) and libcamera's not (the emulator has none); its
# user still. In yocto/kas/camerahal-qemu.yml's image (the test tells the
# backend and the helper) its camera is the fake provider's back one
# through the hal backend, the helper is in the phone-hal group instead,
# and its probe reaches camerad.sock too.
u=phone-mediad.service
v=$(got "$u probe caps") w="$(got "$u probe pid1-key"); $(got "$u probe umount"); $(got "$u probe core_pattern")"
case "$v/$w" in "0000000000000000 bounding 0000000000000000 nnp 1/unreadable"*"; refused"*"; not writable"*) ok=ok ;; *) ok=no ;; esac
check "mediad probe" "capabilities ${v:-nothing told}; device key through PID 1's root, umount, core_pattern: $w" $ok
v=$(got "mediad runtime")
[ "$v" = "phone-mediad:phone-mediad 755; link mediad/mediad-frames.sock; mediad-frames.sock" ] && ok=ok || ok=no
check "mediad runtime" "/run/phone/mediad ${v:-nothing told}" $ok
v=$(got "mediad nodes")
ok=no
case $v in *video*)
	ok=ok
	ifs=$IFS
	IFS=';'
	for c in ${v%;}; do
		case $c in *" video 660") ;; *) ok=no ;; esac
	done
	IFS=$ifs
	;;
esac
check "mediad nodes" "the V4L2 nodes and udmabuf: ${v:-nothing told}, each video 660 wanted" $ok
v=$(got "mediad info") backend=$(got "camera backend")
if [ "$backend" = hal ]; then
	case $v in *'"camera":"hal:internal/0"'*) ok=ok ;; *) ok=no ;; esac
	check "mediad camera" "the fake camera provider's back camera (yocto/kas/camerahal-qemu.yml) opened as phone-mediad: ${v:-nothing told}" $ok
	group=phone-hal
else
	case $v in *'"camera":"v4l2:vivid"'*) ok=ok ;; *) ok=no ;; esac
	check "mediad camera" "vivid opened as phone-mediad: ${v:-nothing told}" $ok
	backend=libcamera group=video
fi
is "camerad socket" "active root:phone-mediad 660" "phone-camerad.socket, its condition lifted"
v=$(got "camerad nobody")
case $v in "not connected: "*"permission denied"*) ok=ok ;; *) ok=no ;; esac
check "camerad nobody" "nobody outside phone-mediad's group: ${v:-nothing told}" $ok
v=$(got "camerad listed")
case $v in *"\"camera\":\"$backend:stand-in\""*'"id":"/servicepaths/camera"'*) ok=ok ;; *) ok=no ;; esac
check "camerad listed" "the cameras mediad listed through it: ${v:-nothing told}" $ok
v=$(got "camerad instance")
case $v in "uid root gid root groups"*" bounding 00000000002000e0 nnp 1") ok=ok ;; *) ok=no ;; esac
check "camerad instance" "the instance's process: ${v:-nothing told}, root with CAP_KILL CAP_SYS_ADMIN CAP_SETUID CAP_SETGID alone and NoNewPrivileges wanted" $ok
is "camerad instance seccomp" "2 namespaces ipc mnt net pid uts archs native families AF_UNIX" \
	"the instance's seccomp mode, and the namespaces (phone-sandbox's for the helper), system call architectures and families of sockets systemd leaves it"
is "camerad helper" "uid 9900 gid $group groups effective 0000000000000000 bounding 00000000002000e0 nnp 1 seccomp 2 parent instance" \
	"the helper's process, as phone-sandbox leaves it"
v=$(got "camerad helper filters")
n=${v%%,*} m=${v##* }
case "$n/$m" in /* | */ | *[!0-9/]*) ok=no ;; *) [ "$m" -ge 1 ] && [ "$n" -eq $((m + 1)) ] && ok=ok || ok=no ;; esac
check "camerad helper filters" "the helper's seccomp filters: ${v:-nothing told}; the instance's (systemd's) and phone-sandbox's one wanted" $ok
is "camerad helper ns" "mnt own pid own net own ipc own uts own" "the helper's namespaces against PID 1's"
is "camerad helper socket" "the instance's" "the helper's fd 3 (the connection)"
result "camerad photo" INFO "what mediad answered for a photo of the stand-in, which says no hello: $(got "camerad photo")"
is "camerad helper run" "servicepaths stand-in: system sockets in its /run: none" \
	"mediad's, camerad's and the system bus's sockets in the helper's /run, as the stand-in found it (phone-sandbox's empty one)"
is "camerad left" none "instances and helpers once mediad gave up on the hello"
v=$(got "camerad stuck")
case $v in "none left; killed "[1-9]*) ok=ok ;; *) ok=no ;; esac
check "camerad stuck" "a stand-in stuck in the camera: ${v:-nothing told}, killed by its instance and none left wanted" $ok
echo "$told" | sed -n 's/^camerad log: //p' | while IFS= read -r line; do result "camerad log" INFO "$line"; done
echo "$told" | sed -n 's/^mediad log: //p' | while IFS= read -r line; do result "mediad log" INFO "$line"; done
v=$(got "mediad cases")
n=$(echo "$v" | sed -n 's/^PHONE-SELFTEST-RESULT: PASS (\([0-9]*\)\/\1 cases).*/\1/p')
[ "${n:-0}" -ge 9 ] && ok=ok || ok=no
check "mediad cases" "${v:-nothing told}, the nine the emulator runs wanted" $ok
echo "$told" | sed -n 's/^mediad case: //p' | while IFS= read -r line; do result "mediad case" INFO "$line"; done
result "mediad cases library" INFO "the sample videos and their entries in the system's library (w, h: mediad probed them): $(got "mediad cases library")"
echo "$told" | sed -n 's/^mediad cases shell: //p' | while IFS= read -r line; do result "mediad cases shell" INFO "$line"; done
echo "$told" | sed -n 's/^mediad cases log: //p' | while IFS= read -r line; do result "mediad cases log" INFO "$line"; done
for k in servers why packages app; do
	echo "$told" | sed -n "s/^mediad cases $k: //p" | while IFS= read -r line; do result "mediad cases $k" INFO "$line"; done
done
v=$(got "mediad user then") want=$(user_of $u)
[ "$v" = "$want" ] && ok=ok || ok=no
check "mediad user then" "${v:-nothing told}, $want wanted" $ok
# phone-displayd: no capability (NoNewPrivileges= as its unit has it), and
# in its probe neither the device key through PID 1's root, nor an
# unmount, nor core_pattern; the DRM cards' nodes the video group's; the
# panel's modes read as its user, again after a kill, the Shell's screen
# up and not restarted; the refresh rate cases of a headless Shell with
# phone-paint headless against it; its user still.
u=phone-displayd.service
v=$(got "$u probe caps") w="$(got "$u probe pid1-key"); $(got "$u probe umount"); $(got "$u probe core_pattern")"
case "$v/$w" in "0000000000000000 bounding "*" nnp 1/unreadable"*"; refused"*"; not writable"*) ok=ok ;; *) ok=no ;; esac
check "displayd probe" "capabilities ${v:-nothing told}; device key through PID 1's root, umount, core_pattern: $w" $ok
v=$(got "displayd dri")
ok=no
if [ -n "$v" ]; then
	ok=ok
	ifs=$IFS
	IFS=';'
	for c in ${v%;}; do
		case $c in *" video 660") ;; *) ok=no ;; esac
	done
	IFS=$ifs
fi
check "displayd dri" "the DRM cards' nodes: ${v:-nothing told}, each video 660 wanted" $ok
v=$(got "displayd panel")
case $v in "panel kms:"*) ok=ok ;; *) ok=no ;; esac
check "displayd panel" "the panel's modes read as phone-displayd once the Shell said its renderer drives the card: ${v:-nothing told}" $ok
v=$(got "displayd killed")
case $v in "active restarts 1; panel kms:"*"; shell active, the same") ok=ok ;; *) ok=no ;; esac
check "displayd killed" "after SIGKILL: ${v:-nothing told}" $ok
v=$(got "displayd modes read this boot")
case $v in "" | *[!0-9]*) ok=no ;; *) [ "$v" -ge 3 ] && ok=ok || ok=no ;; esac
check "displayd modes" "the boot's runs that read the panel's modes: ${v:-nothing told}, 3 at least (the boot's, after the probe's restart, after the kill)" $ok
v=$(got "displayd refresh")
case $v in "PHONE-SELFTEST-RESULT: PASS (2/2 cases)"*) ok=ok ;; *) ok=no ;; esac
check "displayd refresh" "${v:-nothing told}" $ok
v=$(got "displayd user then") want=$(user_of $u)
[ "$v" = "$want" ] && ok=ok || ok=no
check "displayd user then" "${v:-nothing told}, $want wanted" $ok
echo "$told" | sed -n 's/^displayd log: //p' | while IFS= read -r line; do result "displayd log" INFO "$line"; done
echo "$told" | sed -n 's/^displayd refresh log: //p' | while IFS= read -r line; do result "displayd refresh log" INFO "$line"; done
# The HAL host (its three as their users, confined, their probes and the
# bridge's socket: above): the binderfs device the phone-hal group's (0660),
# given by the servicemanager's unit as root, binder-control root's alone;
# the bridge's runtime directory its own; the device opened by nobody in
# phone-hal, refused to nobody outside it; the fake HAL service's echo
# through the bridge, after the probes restarted all three, answered to
# root by the fake's process now and refused to nobody; the fake its user
# still.
is "hal device" "root:phone-hal 660; control root:root 600" "/dev/binderfs/hal and binder-control"
is "hal runtime" "phone-hal-bridge:phone-hal-bridge 755" "/run/phone/hal-bridge"
is "hal device phone-hal" opened "the device opened as nobody in phone-hal"
v=$(got "hal device outside")
case $v in "Permission denied"*) ok=ok ;; *) ok=no ;; esac
check "hal device outside" "the device opened as nobody outside phone-hal: ${v:-nothing told}" $ok
v=$(got "hal echo")
case $v in '{"text":"servicepaths","pid":'*'} ; fake pid '*)
	p=${v#*\"pid\":} p=${p%%\}*}
	[ "$p" = "${v##*fake pid }" ] && ok=ok || ok=no
	;;
*) ok=no ;;
esac
check "hal echo" "the fake's echo through the bridge, as root, from its process now: ${v:-nothing told}" $ok
v=$(got "hal echo nobody")
case $v in "not connected: "*"permission denied"*) ok=ok ;; *) ok=no ;; esac
check "hal echo nobody" "the bridge's socket as nobody: ${v:-nothing told}" $ok
v=$(got "hal user then") want=$(user_of phone-hal-fake.service)
[ "$v" = "$want" ] && ok=ok || ok=no
check "hal user then" "${v:-nothing told}, $want wanted" $ok
# The fake radio HAL (behind the radio relay): its runtime directory its
# own; its state as root, off and with no callbacks (telephonyd is on the
# simulated baseband in this image, and the relay hands the vendor's
# services its callbacks only while telephonyd is connected); its socket
# refused to nobody. The relay's socket refused to nobody, in
# telephonyd's group too.
is "hal fakeradio runtime" "phone-hal-fakeradio:phone-hal-fakeradio 755" "/run/phone/hal-fakeradio"
v=$(got "hal fakeradio")
case $v in *'"radio":"off","attached":0,'*) ok=ok ;; *) ok=no ;; esac
check "hal fakeradio" "the fake radio HAL's state as root: ${v:-nothing told}" $ok
for k in "hal fakeradio nobody" "hal radio nobody" "hal radio group"; do
	v=$(got "$k")
	case $v in "not connected: "*"permission denied"*) ok=ok ;; *) ok=no ;; esac
	check "$k" "${v:-nothing told}" $ok
done
echo "$told" | sed -n 's/^hal log: //p' | while IFS= read -r line; do result "hal log" INFO "$line"; done
# The sensors HAL's bridge: its runtime directory (0750) and its socket
# (0660), both its group's, the fake sensors HAL's list through it given
# to root and to nobody in that group, refused to nobody outside it.
is "sensors socket" "phone-hal-sensors:phone-hal-sensors 750; phone-hal-sensors:phone-hal-sensors 660" \
	"/run/phone-sensors and its sensors.sock"
for how in list "list group"; do
	v=$(got "sensors $how")
	case $v in *'"name":"Kario Fake Light"'*'"name":"Kario Fake Proximity"'*) ok=ok ;; *) ok=no ;; esac
	check "sensors $how" "the fake sensors HAL's list through the bridge ($how): ${v:-nothing told}" $ok
done
v=$(got "sensors list nobody")
case $v in "not connected: "*"permission denied"*) ok=ok ;; *) ok=no ;; esac
check "sensors list nobody" "the bridge's socket as nobody outside its group: ${v:-nothing told}" $ok
# The audio HAL's bridge: its runtime directory (0750) and its socket
# (0660), both its group's; its state, the fake audio HAL's module up,
# given to root and to nobody in that group (phone-audiod's), refused to
# nobody outside it.
is "audio socket" "phone-hal-audio:phone-hal-audio 750; phone-hal-audio:phone-hal-audio 660" \
	"/run/phone/hal-audio and its hal-audio.sock"
for how in state "state group"; do
	v=$(got "audio $how")
	case $v in *'"name":"android.hardware.audio.core.IModule/default","up":true,'*) ok=ok ;; *) ok=no ;; esac
	check "audio $how" "the bridge's state ($how): ${v:-nothing told}" $ok
done
v=$(got "audio state nobody")
case $v in "not connected: "*"permission denied"*) ok=ok ;; *) ok=no ;; esac
check "audio state nobody" "the bridge's socket as nobody outside its group: ${v:-nothing told}" $ok
echo "$told" | sed -n 's/^audio log: //p' | while IFS= read -r line; do result "audio log" INFO "$line"; done
# phone-keystored's callers: root has another app's attestation; nobody in
# phone-pushd's group, by SupplementaryGroups= and as its Group=, the push
# identity's, and is refused another app's, another method, go.runtime and
# the factory runner's two (check_cert, install_cert); nobody outside it
# cannot open the socket; keystored logs each refusal, none with what was
# asked.
is "keystored root attest other" '"app_id":"com.example.servicepaths"' "root (the Shell) has any app's attestation"
is "keystored pushd attest" '"app_id":"phone.pushd"' "nobody in phone-pushd (SupplementaryGroups=) has the push identity's"
is "keystored pushd group attest" '"app_id":"phone.pushd"' "nobody with phone-pushd its group (Group=) has it too"
for m in "attest other" lock.status go.runtime check_cert install_cert; do
	v=$(got "keystored pushd $m")
	case $v in "error: "*": refused: the group phone-pushd "*) ok=ok ;; *) ok=no ;; esac
	check "keystored pushd $m" "nobody in phone-pushd: ${v:-nothing told}" $ok
done
v=$(got "keystored outside")
case $v in "not connected: "*"permission denied"*) ok=ok ;; *) ok=no ;; esac
check "keystored outside" "nobody outside phone-pushd: ${v:-nothing told}" $ok
v=$(echo "$told" | sed -n 's/^keystored log: //p' | grep -c 'refused')
w=$(got "keystored log asked")
[ "$v" -ge 3 ] && [ "$w" = 0 ] && ok=ok || ok=no
check "keystored log" "keystored's refusals logged: $v, 3 at least; its lines with what was asked: ${w:-nothing told}, none" $ok
echo "$told" | sed -n 's/^keystored log: //p' | while IFS= read -r line; do result "keystored log" INFO "$line"; done
# phone-pushd (as its user, confined, its socket systemd's: above): its
# run once the probes' restarts were over connected, no registration
# failed (when the gateway started and pushd's registrations failed this
# boot, printed); the
# heartbeat it adapted kept in pushd/, its own; its files put back at the
# top as an older image leaves them moved into pushd/ and its own, each
# move logged, the device kept, connected; a new identity at the top
# taken over pushd/'s and registered by the gateway with keystored's
# attestation; the selftest's push cases from a headless Shell, four at
# least run (the gateway cluster's and the radios' skip on the system's
# services) and all passed; a call made just after a SIGKILL answered by
# its next process through the socket systemd held; its user still.
v=$(got "pushd now")
dev0=$(echo "$v" | sed -n 's/^device \(dev-[^ ]*\) .*/\1/p')
case $v in "device dev-"*" connected=true register errors 0 moved 0") ok=ok ;; *) ok=no ;; esac
check "pushd now" "its run once the probes' restarts were over: ${v:-nothing told}" $ok
result "pushd gateway" INFO "$(got "pushd gateway")"
v=$(got "pushd heartbeat")
case $v in "phone-pushd:phone-pushd 600 {"*'"cur":'*"; adapted "[1-9]*) ok=ok ;; *) ok=no ;; esac
check "pushd heartbeat" "pushd/push-heartbeat.json and the intervals adapted this boot: ${v:-nothing told}" $ok
v=$(got "pushd top") n=${v%% files*}
case $v in [1-9]" files, identity root:root 600") ok=ok ;; *) ok=no ;; esac
check "pushd top" "put back at the top as an older image leaves them: ${v:-nothing told}" $ok
v=$(got "pushd moved")
case $dev0/$v in
?*/"device $dev0 connected=true register errors 0 moved $n; top 0; identity phone-pushd:phone-pushd 600; heartbeat phone-pushd:phone-pushd 600") ok=ok ;;
*) ok=no ;;
esac
check "pushd moved" "moved into pushd/ and its own, the device ${dev0:-unknown} kept: ${v:-nothing told}" $ok
p=$(got "pushd planted") v=$(got "pushd new")
case $p/$v in
dev-?*/"device $p connected=true register errors 0 moved 1; top 0; identity phone-pushd:phone-pushd 600") ok=ok ;;
*) ok=no ;;
esac
check "pushd new" "an identity the gateway did not know, at the top beside pushd/'s, taken: ${v:-nothing told}" $ok
v=$(got "pushd new registered")
case $p/$v in dev-?*/"device $p registered (attested "?*")") ok=ok ;; *) ok=no ;; esac
check "pushd new registered" "the gateway checked keystored's attestation of it: ${v:-nothing told}" $ok
v=$(got "pushd cases") ok=no
case $v in
"PHONE-SELFTEST-RESULT: PASS ("[0-9]*/[0-9]*" cases)"*)
	r=${v#*PASS (}
	r=${r%% cases*}
	[ "${r%/*}" = "${r#*/}" ] && [ "${r%/*}" -ge 4 ] && ok=ok
	;;
esac
check "pushd cases" "the selftest's push cases against it, four at least run: ${v:-nothing told}" $ok
echo "$told" | sed -n 's/^pushd cases log: //p' | while IFS= read -r line; do result "pushd cases log" INFO "$line"; done
v=$(got "pushd killed")
case $p/$v in dev-?*/"\"device\":\"$p\" after "*" s; restarts 1; pid new") ok=ok ;; *) ok=no ;; esac
check "pushd killed" "a call made just after a SIGKILL, answered by its next process: ${v:-nothing told}" $ok
v=$(got "pushd user then") want=$(user_of phone-pushd.service)
[ "$v" = "$want" ] && ok=ok || ok=no
check "pushd user then" "${v:-nothing told}, $want wanted" $ok
echo "$told" | sed -n 's/^pushd log: //p' | while IFS= read -r line; do result "pushd log" INFO "$line"; done
# phone-keystored (as its user, confined, its socket systemd's: above):
# keystore/ and all in it its own; factory/ root's, the development roots'
# keys root's and its group's to read, root.pub open to all; keystore/
# made its own whole at a start when all root's (a phone in use) and when
# a power cut left the top root's and every other entry its own, and
# through the boot's tmpfiles.d when a file of root's lay under a top
# already its own (what systemd leaves of that is printed), keystored
# running each time with the device's ID it had; the selftest's
# attestation, PIN and app key cases from a headless Shell, four at least
# run and all passed; its user still.
step "keystored now" "phone-keystored:phone-keystored 700" phone-keystored:phone-keystored \
	"keystore/ and all in it keystored's"
is "keystored factory" "root:root 755;root:phone-keystored 640;root:phone-keystored 640;root:root 644;" \
	"factory/, root.key, root-sm2.key and root.pub"
id0=$(got "keystored id")
case $id0 in '"device_id":"'?*'"') ok=ok ;; *) ok=no ;; esac
check "keystored id" "the device's ID from keystored: ${id0:-nothing told}" $ok
step "keystored in use" "active restarts 0; id the same" phone-keystored:phone-keystored \
	"keystore/ all root's, as on a phone in use: keystored's at its start, the device the same"
v=$(got "keystored cut")
case $v in *phone-keystored:phone-keystored*root:root*) ok=ok ;; *) ok=no ;; esac
check "keystored cut" "as a power cut in systemd's handing over leaves it: ${v:-nothing told}" $ok
step "keystored cut after" "active restarts 0; id the same" phone-keystored:phone-keystored \
	"keystored's whole at the next start, the device the same"
result "keystored back" INFO "a file of root's under keystored's top, before the boot's tmpfiles.d: $(got "keystored back")"
step "keystored tmpfiles" "active restarts 0; id the same" phone-keystored:phone-keystored \
	"that file given to keystored by the boot's tmpfiles.d, keystored running on"
v=$(got "keystored cases") ok=no
case $v in
"PHONE-SELFTEST-RESULT: PASS ("[0-9]*/[0-9]*" cases)"*)
	r=${v#*PASS (}
	r=${r%% cases*}
	[ "${r%/*}" = "${r#*/}" ] && [ "${r%/*}" -ge 4 ] && ok=ok
	;;
esac
check "keystored cases" "the selftest's attestation, PIN and app key cases against it, four at least run: ${v:-nothing told}" $ok
echo "$told" | sed -n 's/^keystored case: //p' | while IFS= read -r line; do result "keystored case" INFO "$line"; done
echo "$told" | sed -n 's/^keystored cases log: //p' | while IFS= read -r line; do result "keystored cases log" INFO "$line"; done
for k in packages app; do
	echo "$told" | sed -n "s/^keystored cases $k: //p" | while IFS= read -r line; do result "keystored cases $k" INFO "$line"; done
done
v=$(got "keystored user then") want=$(user_of phone-keystored.service)
[ "$v" = "$want" ] && ok=ok || ok=no
check "keystored user then" "${v:-nothing told}, $want wanted" $ok
echo "$told" | sed -n 's/^keystored journal: //p' | while IFS= read -r line; do result "keystored journal" INFO "$line"; done
echo "$told" | sed -n 's/^keystored datakeys: //p' | while IFS= read -r line; do result "keystored datakeys" INFO "$line"; done
rm -f "$rootfs"
cat "$log"
exit $failed
