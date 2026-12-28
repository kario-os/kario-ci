#!/bin/sh
# What the long-running services reach of /var/lib/phone on the emulator
# (phone-servicepaths-test.service, run by yocto/qemu-servicepaths.sh;
# docs/17 §5.7): one phone.gui=1 boot, the services as on a phone. Once
# the Shell is up, keystored has made the device key and the boot's jobs
# are done, it tells the host the device key's size, factory/'s entries
# and, for each long-running service of yocto-check's OOM_SCORES:
#   state: its ActiveState, NRestarts and MainPID, before this script
#     touches any (a socket-activated one is then started);
#   user: the user, group and other groups its process runs with;
#   core: its process's core limit, soft and hard (docs/17 §5.6; the
#     kernel's core_pattern and whether / is read-write told once, and
#     the core files a service of root's leaves when it aborts under a
#     core_pattern naming a file, with the manager's limit and without);
#   bounding: its process's bounding set and NoNewPrivileges flag;
#   seccomp: its process's seccomp mode (2: a filter), and the namespaces,
#     system call architectures and families of sockets systemd leaves it;
#   tunables: whether /proc/sys, /sys/kernel and /sys/devices are mounted
#     read-only in its mount namespace;
#   view: what its process sees through /proc/<pid>/root, in its own mount
#     namespace: keystore/'s and factory/'s entries, the device key, the
#     development CA's keys in factory/, and whether /var/lib/phone,
#     factory/ and its own state directory take a new file;
#   restarted: its state after a restart with a drop-in in /run that runs
#     this script after its start (ExecStartPost=), inside its sandbox;
#   probe: what that run sees with the service's own capabilities: the
#     same, and the device key through PID 1's root, unmounting what hides
#     keystore/, opening the kernel's core_pattern for writing, the
#     sockets of /run/phone it may connect to, the simulated SIM card's
#     directory, opening /dev/servicepaths-test (a node this script makes,
#     open to all by its mode, of no driver: a device policy refuses it,
#     the kernel finds no device), the sound card's control node, and
#     phone-sandbox asked for seccomp and Landlock (the layers it applied,
#     or why it failed: systemd 259's @system-service has @sandbox, in
#     @default; 255's had not).
# Then, of the services with users of their own (docs/17 §5.8): the
# owners and modes of their sockets and telephonyd's (and what links to
# it); keystored's socket and what keystored answers root, nobody in
# phone-pushd's group and nobody outside it, and what it logs of the
# refusals; whether phone-smsd reached telephonyd, and their directories as a
# phone in use has them (all root's) and as one back from an image older
# than StateDirectory= leaves them (root's files under a top that is the
# user's), before and after the boot's tmpfiles.d, telephonyd's with
# whether phone-smsd reached it again; the simulated SIM card's directory
# and a file phone-nfcd and phone-telephonyd each replace there and read
# from the other; telephonyd's runtime directory across a stop and a
# start, and a file its user leaves there as read by root without
# CAP_DAC_OVERRIDE (ModemManager reading the emergency numbers); who of
# root and the services' users may call ModemManager, its name taken by
# dbus-test-tool, and who of them, the developer account too, RAUC and
# bluetoothd; what phone-nfcd's udev rule makes of a character device
# of this machine and its power/wakeup attribute; phone-nfcd's capabilities
# and device policy as systemd has them with the 6T's drop-in and without;
# and phone-audiod's runtime directory across a stop and a start, ffmpeg
# run as it through phone-sandbox, and what a headless Shell on the
# system's services plays from a music library left as an older image
# has it; phone-pushd's
# connection, registration and heartbeat as its user, its files moved
# from the state directory's top as an older image leaves them, a new
# identity registered, the selftest's push cases a headless Shell on the
# system's services runs against it, and a call to it across a SIGKILL
# while systemd holds its socket; phone-mediad's
# runtime directory and the link to its frames socket, the V4L2 nodes and
# udmabuf, phone-camerad.socket's instance and the helper it runs for
# mediad (a stand-in, and one stuck, which it kills), and the camera,
# photo, video and code scanning
# cases a headless Shell on the system's services runs against it; the DRM cards'
# nodes, the panel's modes phone-displayd read as its user once the
# Shell's renderer drove the card (after its restart with the probe, and
# again after it was killed, the Shell's screen still up), and the
# refresh rate cases a headless Shell on the system's services runs with
# its renderer headless against it; the HAL host's binderfs device and its
# bridge's runtime directory, who opens the device, and the fake HAL
# service's echo through the bridge as root and as nobody; the fake radio
# HAL's runtime directory and its state as root and as nobody, and the
# radio relay's socket as nobody, in telephonyd's group or not; the
# sensors HAL's and the audio HAL's bridges' runtime directories and
# sockets, and what each answers root and nobody in its group and
# outside it; phone-keystored's keystore/ and factory/ and the device's
# ID, keystore/ as a phone in use, a power cut in systemd's handing over
# and an older image leave it, before and after the boot's tmpfiles.d,
# and the selftest's attestation, PIN and app key cases against it; after
# a failed run of those or of mediad's cases, packages/ and the end of the
# example apps' logs. A key's bytes are never printed, only its size. Then
# it powers the machine off.
state=/var/lib/phone
key=$state/keystore/device.key

# size <file>: "readable (<n> bytes)" or "unreadable (<why>)".
size() {
	if n=$( (wc -c < "$1") 2> /dev/null); then
		echo "readable ($n bytes)"
	else
		echo "unreadable ($( (cat "$1" > /dev/null) 2>&1 | sed 's/.*: //'))"
	fi
}
# entries <dir>: its entries, "empty", or "unlistable (<why>)".
entries() {
	if out=$(ls -A "$1" 2>&1); then
		echo "${out:-empty}" | tr '\n' ' '
	else
		echo "unlistable (${out##*: })"
	fi
}
# writes <dir>: whether a new file can be made in it (it is removed).
writes() {
	if out=$(touch "$1/.servicepaths-test-$$" 2>&1); then
		rm -f "$1/.servicepaths-test-$$"
		echo writable
	else
		echo "not writable (${out##*: })"
	fi
}
# opens <node>: "opened" (for reading), or why not.
opens() {
	if out=$( (: < "$1") 2>&1); then
		echo opened
	else
		echo "${out##*: }"
	fi
}
# A node of no driver (mem's major, a minor it has not), open to all by its
# mode: a device policy (DevicePolicy=closed) refuses it, else the kernel
# finds no device behind it.
node=/dev/servicepaths-test

# probe <nonce> [<own state directory>]: run by ExecStartPost=, in the
# service's sandbox; its lines go to the service's journal.
if [ "${1:-}" = probe ]; then
	nonce=$2
	p() { echo "SERVICEPATHS-PROBE $nonce $*"; }
	st() { sed -n "s/^$1:[[:space:]]*//p" /proc/self/status; }
	# A unit's LimitNPROC=1 (upstream's bluetoothd's and iwd's) leaves a
	# service that is not root no new process: every $(...) here would come
	# back empty.
	if [ "$(echo yes)" != yes ]; then
		p "unrun: it cannot start a process (LimitNPROC=)"
		exit 0
	fi
	p "caps: $(st CapEff) bounding $(st CapBnd) nnp $(st NoNewPrivs)"
	p "keystore: $(entries $state/keystore)"
	p "factory: $(entries $state/factory)"
	p "key: $(size $key)"
	p "pid1-key: $(size /proc/1/root$key)"
	for k in root.key root-sm2.key; do p "$k: $(size $state/factory/$k)"; done
	p "write-state: $(writes $state)"
	p "write-factory: $(writes $state/factory)"
	[ -z "${3:-}" ] || p "write-own: $(writes "$3")"
	[ ! -d $state/sim-card ] || p "sim-card: $(entries $state/sim-card); $(writes $state/sim-card)"
	if out=$( (: >> /proc/sys/kernel/core_pattern) 2>&1); then
		p "core_pattern: writable"
	else
		p "core_pattern: not writable (${out##*: })"
	fi
	# A socket the service makes in its own runtime directory, linked from
	# /run/phone by tmpfiles (mediad's frames socket), comes only once it
	# is up, and ExecStartPost= of a Type=simple unit runs at once.
	own_run=${RUNTIME_DIRECTORY%%:*}
	n=0
	for f in /run/phone/*.sock; do
		[ -n "$own_run" ] && [ -L "$f" ] || continue
		t=$(readlink "$f")
		case $t in /*) ;; *) t=/run/phone/$t ;; esac
		case $t in "$own_run"/*) ;; *) continue ;; esac
		while [ ! -S "$f" ] && [ $n -lt 100 ]; do sleep 0.1; n=$((n + 1)); done
	done
	# connect() asks for write permission on the socket, as test -w does.
	s=""
	for f in /run/phone/*.sock; do [ -S "$f" ] && [ -w "$f" ] && s="$s ${f##*/}"; done
	p "sockets:${s:- none}"
	p "devices: $(opens $node)"
	c=$(ls /dev/snd/controlC* 2> /dev/null | head -n 1)
	if [ -n "$c" ]; then
		p "snd: ${c##*/} $(opens "$c")"
	else
		p "snd: none"
	fi
	p "sandbox: $(/usr/lib/phone/bin/phone-sandbox '{"code":["/usr","/lib","/bin"],"read_files":["/etc/ld.so.cache"],"helper":true}' \
		/bin/sh -c 'echo "$PHONE_SANDBOX"' 2>&1 | tr '\n' ' ')"
	# In PID 1's own mount namespace (a unit without a sandbox) an unmount
	# would take the machine's mount away.
	r=refused
	if [ "$(readlink /proc/self/ns/mnt)" = "$(readlink /proc/1/ns/mnt 2> /dev/null)" ]; then
		r="not tried: PID 1's mount namespace"
	else
		for d in $state/keystore $state; do
			if out=$(umount "$d" 2>&1); then
				r="unmounted $d, keystore: $(entries $state/keystore)"
				break
			fi
			r="$r ($d: ${out##*: })"
		done
	fi
	p "umount: $r"
	exit 0
fi

# tell <line>: the line for the host, straight to the console as the next
# line of this boot's console file (console-file: the host takes out a
# kernel line printed inside one). say <text>: "PHONE-SERVICEPATHS-TEST: <text>".
name=servicepaths-$(cut -c1-8 /proc/sys/kernel/random/uuid).txt
: > /run/servicepaths-test.txt
tell() {
	from=$(($(wc -l < /run/servicepaths-test.txt) + 1))
	echo "$1" >> /run/servicepaths-test.txt
	/usr/libexec/phone/console-file "$name" /run/servicepaths-test.txt $from > /dev/console
}
say() { tell "PHONE-SERVICEPATHS-TEST: $*"; }
sec() { cut -d. -f1 /proc/uptime; }
# wait_for <seconds> <command>...: until the command succeeds, at most
# that long.
wait_for() {
	end=$(($(sec) + $1))
	shift
	until "$@"; do
		[ "$(sec)" -lt $end ] || return 1
		sleep 2
	done
}
ready() { journalctl -b -u phone-display.service -o cat --no-pager 2> /dev/null | grep -a -q PHONE-GUI-READY; }
# named <passwd|group> <number>: its name there, else the number.
named() { awk -F: -v n="$2" '$3 == n { print $1; found = 1; exit } END { if (!found) print n }' "/etc/$1"; }
# user <pid>: "uid <user> gid <group> groups <other groups>", by name.
user() {
	_uid=$(awk '$1 == "Uid:" { print $2 }' "/proc/$1/status")
	_gid=$(awk '$1 == "Gid:" { print $2 }' "/proc/$1/status")
	printf 'uid %s gid %s groups' "$(named passwd "$_uid")" "$(named group "$_gid")"
	for _g in $(awk '$1 == "Groups:" { $1 = ""; print }' "/proc/$1/status"); do printf ' %s' "$(named group "$_g")"; done
	echo
}
# core <pid>: its core limit, "<soft> <hard>".
core() { sed -n 's/^Max core file size  *\([^ ]*\)  *\([^ ]*\).*/\1 \2/p' "/proc/$1/limits"; }
# mounted <pid> <path>: "ro" or "rw", as the mount that holds the path in
# the process's mount namespace has it (the deepest, the last of those on
# top).
mounted() {
	awk -v p="$2" '{ m = $5; if ((m == "/" || p == m || index(p, m "/") == 1) && length(m) >= n) { n = length(m); split($6, o, ","); how = o[1] } } END { print how }' "/proc/$1/mountinfo"
}
# owners <dir>: who owns it and what is in it, "<user>:<group> <count>, ...".
owners() {
	find "$1" | while IFS= read -r _f; do stat -c '%U:%G' "$_f"; done | sort | uniq -c |
		awk '{ printf "%s%s %s", sep, $2, $1; sep = ", " } END { print "" }'
}
# The boot's jobs still running but the targets' and this unit's own (the
# units after multi-user.target wait for this one).
queued() { systemctl list-jobs --no-legend 2> /dev/null | awk '$4 == "running" && $2 !~ /\.target$/ && $2 != "phone-servicepaths-test.service"'; }
settled() { [ -z "$(queued)" ]; }
show() { systemctl show -p "$1" --value "$2"; }
# execd <unit> <program>: its main process runs its program (kario-system,
# which the services' names link to), which systemd executes once it has
# handed the unit's directories over (a start of Type=simple returns at
# the fork, before that).
execd() { _p=$(show MainPID "$1") && [ "$_p" != 0 ] && [ "$(readlink /proc/"$_p"/exe)" = "$(readlink -f "$2")" ]; }
own() { d=$(show StateDirectory "$1" | cut -d' ' -f1); echo "${d:+/var/lib/$d}"; }
# The probe's lines of unit $u's run now, its last line umount's (or
# unrun's).
probed() {
	journalctl _SYSTEMD_INVOCATION_ID="$(show InvocationID "$u")" -o cat --no-pager 2> /dev/null |
		sed -n "s/^SERVICEPATHS-PROBE $nonce //p"
}
told() { probed | grep -q -e '^umount: ' -e '^unrun: '; }

# The long-running services of yocto-check's OOM_SCORES
# (scripts/yocto_check_test.py holds the two alike).
units="phone-telephonyd.service phone-charger.service phone-datalocked.service phone-datamoving.service phone-factory.service ModemManager.service
phone-audiod.service phone-displayd.service phone-imed.service phone-keystored.service phone-mediad.service
phone-nfcd.service phone-pushd.service phone-smsd.service iwd.service bluetooth.service bluealsa.service
phone-hal-servicemanager.service phone-hal-fake.service phone-hal-bridge.service phone-hal-radio.service
phone-hal-fakeradio.service phone-hal-sensors.service phone-hal-fake-sensors.service phone-hal-fakecamera.service
phone-hal-audio.service phone-hal-fake-audio.service
phone-pushgw.service phone-chatsrv.service phone-storesrv.service phone-devssh@.service phone-camerad@.service
phone-decoders@.service phone-applet-testhost.service phone-nfcnetlink@.service"

say "boot $(cat /proc/sys/kernel/random/boot_id)"
wait_for 600 ready || say "no PHONE-GUI-READY from phone-display.service in 600 s: $(systemctl is-active phone-display.service)"
wait_for 300 settled || say "jobs still queued after 300 s: $(queued | tr '\n' ';')"
systemctl start phone-keystored.service
wait_for 60 test -s $key || true
say "device key: $(size $key)"
say "factory: $(entries $state/factory)"
say "core setup: core_pattern $(cat /proc/sys/kernel/core_pattern) core_uses_pid $(cat /proc/sys/kernel/core_uses_pid);" \
	"/ $(awk '$2 == "/" { split($4, o, ","); m = o[1] } END { print m }' /proc/mounts)"
# A service of root's that aborts while core_pattern names a file, as the
# tester's web-debug=core sets one (tools/phone-chroot): the core files
# it leaves, with the manager's limit and with LimitCORE=infinity. Then
# core_pattern is put back.
cores=/run/servicepaths-cores
was=$(cat /proc/sys/kernel/core_pattern)
mkdir -p $cores
echo "$cores/core.%e.%p" > /proc/sys/kernel/core_pattern
# aborted <name> [<property>]: a sleep started as a unit of that name with
# that property, ended by SIGABRT; the core files left, "none" if none.
gone() { ! systemctl is-active -q "$1"; }
aborted() {
	_unit=servicepaths-abort-$1.service
	shift
	systemd-run --quiet --collect --unit="$_unit" -p Type=exec "$@" sleep 600
	systemctl kill --kill-whom=main --signal=SIGABRT "$_unit"
	wait_for 30 gone "$_unit"
	_left=""
	for _f in "$cores"/*; do [ -f "$_f" ] && _left="$_left ${_f##*/} $(wc -c < "$_f") bytes"; done
	rm -f "$cores"/*
	echo "${_left:- none}"
}
say "core abort:$(aborted default)"
say "core abort unlimited:$(aborted unlimited -p LimitCORE=infinity)"
echo "$was" > /proc/sys/kernel/core_pattern

# The probe's failure ("-") fails no service.
nonce=$(cut -c1-8 /proc/sys/kernel/random/uuid)
rm -f $node
mknod -m 0666 $node c 1 254
for u in $units; do
	case $u in *@.service) continue ;; esac
	[ "$(show LoadState "$u")" = loaded ] || continue
	mkdir -p /run/systemd/system/"$u".d
	printf '[Service]\nExecStartPost=-/usr/libexec/phone/servicepaths-test.sh probe %s %s\n' "$nonce" "$(own "$u")" \
		> /run/systemd/system/"$u".d/zz-servicepaths-test.conf
done
systemctl daemon-reload
# Every state before any restart: one service's restart can restart
# another (phone-hal-fake after phone-hal-servicemanager's).
for u in $units; do
	case $u in
	*@.service) say "$u state: one for each connection, none here" ;;
	*)
		load=$(show LoadState "$u")
		if [ "$load" = loaded ]; then
			say "$u state: $(show ActiveState "$u") restarts $(show NRestarts "$u") pid $(show MainPID "$u")"
		else
			say "$u state: $load"
		fi
		;;
	esac
done
for u in $units; do
	case $u in *@.service) continue ;; esac
	[ "$(show LoadState "$u")" = loaded ] || continue
	# Restarting after another's restart (phone-hal-fake after
	# phone-hal-servicemanager's): its next process.
	[ "$(show SubState "$u")" != auto-restart ] || wait_for 10 systemctl is-active -q "$u"
	pid=$(show MainPID "$u")
	if [ "$pid" = 0 ]; then
		if [ -z "$(show TriggeredBy "$u")" ]; then
			say "$u view: not running"
			continue
		fi
		systemctl start "$u"
		pid=$(show MainPID "$u")
		say "$u started: $(systemctl is-active "$u") pid $pid"
	fi
	say "$u user: $(user "$pid")"
	say "$u core: $(core "$pid")"
	say "$u bounding: $(awk '$1 == "CapBnd:" { print $2 }' "/proc/$pid/status") nnp $(awk '$1 == "NoNewPrivs:" { print $2 }' "/proc/$pid/status")"
	say "$u seccomp: $(awk '$1 == "Seccomp:" { print $2 }' "/proc/$pid/status") namespaces $(show RestrictNamespaces "$u")" \
		"archs $(show SystemCallArchitectures "$u") families $(show RestrictAddressFamilies "$u" | tr ' ' '\n' | sort | tr '\n' ' ')"
	say "$u tunables: $(for t in /proc/sys /sys/kernel /sys/devices; do printf '%s %s ' $t "$(mounted "$pid" $t)"; done)"
	r=/proc/$pid/root
	say "$u view keystore: $(entries $r$state/keystore)"
	say "$u view factory: $(entries $r$state/factory)"
	say "$u view key: $(size $r$key)"
	for k in root.key root-sm2.key; do say "$u view $k: $(size $r$state/factory/$k)"; done
	say "$u view write-state: $(writes $r$state)"
	say "$u view write-factory: $(writes $r$state/factory)"
	d=$(own "$u")
	[ -z "$d" ] || say "$u view write-own: $(writes "$r$d")"
	systemctl restart "$u"
	wait_for 30 systemctl is-active -q "$u"
	say "$u restarted: $(systemctl is-active "$u") restarts $(show NRestarts "$u")"
	wait_for 10 told || say "$u probe: no line from its run in 10 s"
	probed | while IFS= read -r line; do say "$u probe $line"; done
done
rm -f /run/systemd/system/*.d/zz-servicepaths-test.conf $node
systemctl daemon-reload

# The services with users of their own (docs/17 §5.8). Each is stopped
# with its socket, which would start it again at the Shell's next
# connection.
for s in smsd imed nfcd audiod displayd telephonyd pushd mediad mediad-frames hal-bridge hal-fakeradio hal-radio hal-audio; do
	f=/run/phone/$s.sock
	say "socket $s: $(stat -L -c '%U:%G %a' $f 2>&1)$([ ! -L $f ] || echo " link $(readlink $f)")"
done
# phone-keystored's callers: its socket lets in root and phone-pushd's
# group, and keystored, which reads who opened each connection, gives that
# group the push identity's attestation alone. One call each through
# phone-shell: as root, as nobody in the group (by SupplementaryGroups=,
# and with it as its Group=) and as nobody outside it; the app id of an
# attestation, else what it said. Then keystored's lines for the
# refusals, and how many of its lines have what was asked in them.
ks=/run/phone/keystored.sock
say "socket keystored: $(stat -L -c '%U:%G %a' $ks 2>&1)"
# ks_call <user> <groups> <group> <method> [<params>]: "" for root.
ks_call() {
	who=$1 groups=$2 group=$3
	shift 3
	set -- /usr/bin/phone-shell --service-call $ks "$@"
	[ -z "$who" ] || set -- systemd-run --quiet --wait --pipe --collect -p User="$who" \
		${groups:+-p SupplementaryGroups="$groups"} ${group:+-p Group="$group"} "$@"
	out=$("$@" 2>&1)
	app=$(printf '%s' "$out" | grep -o '"app_id":"[^"]*"')
	echo "${app:-$out}" | tr '\n' ' ' | cut -c1-300
}
asked=servicepaths-$nonce
pa='{"app":"phone.pushd","nonce":"'$asked'"}'
oa='{"app":"com.example.servicepaths","nonce":"'$asked'"}'
say "keystored root attest other: $(ks_call "" "" "" attest "$oa")"
say "keystored pushd attest: $(ks_call nobody phone-pushd "" attest "$pa")"
say "keystored pushd group attest: $(ks_call nobody "" phone-pushd attest "$pa")"
say "keystored pushd attest other: $(ks_call nobody phone-pushd "" attest "$oa")"
say "keystored pushd lock.status: $(ks_call nobody phone-pushd "" lock.status)"
say "keystored pushd go.runtime: $(ks_call nobody phone-pushd "" go.runtime)"
for m in check_cert install_cert; do
	say "keystored pushd $m: $(ks_call nobody phone-pushd "" $m '{"cert":"servicepaths","root":"servicepaths"}')"
done
say "keystored outside: $(ks_call nobody "" "" attest "$pa")"
journalctl -b -u phone-keystored.service -o cat --no-pager 2> /dev/null | grep -a 'refused' | tail -n 5 |
	while IFS= read -r line; do say "keystored log: $line"; done
say "keystored log asked: $(journalctl -b -u phone-keystored.service -o cat --no-pager 2> /dev/null | grep -a -c -e "$asked" -e com.example.servicepaths)"
# Whether phone-smsd's run now has reached telephonyd (it says so at each
# connection): at all, or past n connections.
connections() {
	journalctl _SYSTEMD_INVOCATION_ID="$(show InvocationID phone-smsd.service)" -o cat --no-pager 2> /dev/null |
		grep -c 'connected to telephonyd'
}
connected() { [ "$(connections)" -gt "${1:-0}" ]; }
reached() { if wait_for 30 connected "${1:-0}"; then echo connected; else echo "not connected"; fi; }
stop_both() {
	systemctl stop "$1.socket" 2> /dev/null
	systemctl stop "$1.service"
}
start_both() {
	systemctl start "$1.socket" 2> /dev/null
	systemctl start "$1.service"
}
smsd=$state/smsd
ime=$state/ime
say "smsd telephonyd: $(reached)"
# As a phone in use has them: all root's, as the units before left them.
stop_both phone-smsd
chown -R root:root $smsd
start_both phone-smsd
say "smsd in use: telephonyd $(reached); $(systemctl is-active phone-smsd.service) restarts $(show NRestarts phone-smsd.service); $(owners $smsd)"
# As an image older than StateDirectory= leaves them after the phone went
# back to it: root's files under a top that is phone-smsd's, which systemd
# does not hand over again (its log does not open for phone-smsd), until
# the boot's tmpfiles.d (Z), run here as at boot.
stop_both phone-smsd
chown -R root:root $smsd
chown phone-smsd:phone-smsd $smsd
start_both phone-smsd
sleep 5
say "smsd back: $(systemctl is-active phone-smsd.service) restarts $(show NRestarts phone-smsd.service); $(owners $smsd)"
systemd-tmpfiles --create --prefix=$smsd
say "smsd tmpfiles: telephonyd $(reached); $(systemctl is-active phone-smsd.service) restarts $(show NRestarts phone-smsd.service); $(owners $smsd)"
# phone-imed the same, with a file of root's in its directory (the user
# dictionary of the units before).
stop_both phone-imed
touch $ime/serviceusers-test
chown -R root:root $ime
start_both phone-imed
wait_for 30 execd phone-imed.service /usr/bin/phone-imed || true
say "imed in use: $(systemctl is-active phone-imed.service); $(owners $ime)"
stop_both phone-imed
chown root:root $ime/serviceusers-test
start_both phone-imed
say "imed back: $(owners $ime)"
systemd-tmpfiles --create --prefix=$ime
say "imed tmpfiles: $(systemctl is-active phone-imed.service); $(owners $ime)"
rm -f $ime/serviceusers-test
# phone-nfcd the same.
nfc=$state/nfc
stop_both phone-nfcd
touch $nfc/serviceusers-test
chown -R root:root $nfc
start_both phone-nfcd
wait_for 30 execd phone-nfcd.service /usr/bin/phone-nfcd || true
say "nfcd in use: $(systemctl is-active phone-nfcd.service); $(owners $nfc)"
stop_both phone-nfcd
chown root:root $nfc/serviceusers-test
start_both phone-nfcd
say "nfcd back: $(owners $nfc)"
systemd-tmpfiles --create --prefix=$nfc
say "nfcd tmpfiles: $(systemctl is-active phone-nfcd.service); $(owners $nfc)"
rm -f $nfc/serviceusers-test
# phone-telephonyd the same, phone-smsd reaching it again each time.
tel=$state/telephony
n=$(connections)
stop_both phone-telephonyd
touch $tel/serviceusers-test
chown -R root:root $tel
start_both phone-telephonyd
say "telephonyd in use: smsd $(reached "$n"); $(systemctl is-active phone-telephonyd.service) restarts $(show NRestarts phone-telephonyd.service); $(owners $tel)"
n=$(connections)
stop_both phone-telephonyd
chown root:root $tel/serviceusers-test
start_both phone-telephonyd
say "telephonyd back: smsd $(reached "$n"); $(owners $tel)"
n=$(connections)
systemd-tmpfiles --create --prefix=$tel
systemctl restart phone-telephonyd.service
say "telephonyd tmpfiles: smsd $(reached "$n"); $(systemctl is-active phone-telephonyd.service) restarts $(show NRestarts phone-telephonyd.service); $(owners $tel)"
rm -f $tel/serviceusers-test

# The simulated SIM card's directory, which phone-nfcd and telephonyd's
# simulated modem both write (phone-tmpfiles.conf): each, as its unit
# runs it, replaces a file there as their programs do (a new file renamed
# over it, the group's to read) and reads the other's.
sim=$state/sim-card
say "sim-card: $(stat -c '%U:%G %a' $sim 2>&1)"
# as_sim <user> <groups> <text>: as the user, the file there read, then
# replaced by text; who owns the new file and its mode.
as_sim() {
	systemd-run --quiet --wait --pipe --collect -p User="$1" ${2:+-p SupplementaryGroups="$2"} -p UMask=0077 /bin/sh -c '
		cat "$1/servicepaths-test" 2> /dev/null || echo none
		echo "$2" > "$1/servicepaths-test.new" && chmod 0640 "$1/servicepaths-test.new" &&
			mv "$1/servicepaths-test.new" "$1/servicepaths-test" && stat -c "%U:%G %a" "$1/servicepaths-test"' \
		sh "$sim" "$3" 2>&1 | tr '\n' ' '
}
rm -f $sim/servicepaths-test
say "sim-card nfcd: $(as_sim phone-nfcd phone-telephonyd nfcd)"
say "sim-card telephonyd: $(as_sim phone-telephonyd "" telephonyd)"
say "sim-card nfcd again: $(as_sim phone-nfcd phone-telephonyd nfcd)"
rm -f $sim/servicepaths-test
say "sim-card file: $(stat -c '%U:%G %a' $sim/sim-card.json 2>&1)"

# telephonyd's runtime directory: kept across a stop and a start (the
# emergency numbers), and a file its user leaves there read by root
# without CAP_DAC_OVERRIDE, as ModemManager's unit runs it (upstream's
# CapabilityBoundingSet=).
trt=/run/phone/telephony
say "telephonyd runtime: $(stat -c '%U:%G %a' $trt 2>&1)"
systemd-run --quiet --wait --collect -p User=phone-telephonyd /bin/sh -c "echo 112 > $trt/servicepaths-test"
stop_both phone-telephonyd
start_both phone-telephonyd
say "telephonyd kept: $(entries $trt)"
say "telephonyd as ModemManager reads: $(systemd-run --quiet --wait --pipe --collect -p 'CapabilityBoundingSet=CAP_SYS_ADMIN CAP_NET_ADMIN' \
	cat $trt/servicepaths-test 2>&1 | tr '\n' ' ')"
rm -f $trt/servicepaths-test

# Who may call ModemManager (phone-telephonyd's D-Bus policy for it): the
# emulator has none, so dbus-test-tool takes its name as root and answers
# each call; root and each service's user call it, and nobody.
mm=org.freedesktop.ModemManager1
mm_owned() {
	dbus-send --system --print-reply --dest=org.freedesktop.DBus /org/freedesktop/DBus org.freedesktop.DBus.NameHasOwner string:$mm 2> /dev/null |
		grep -q 'boolean true'
}
# mm_call <user>: "reply", "denied" or what dbus-send said.
mm_call() {
	who=$1
	set -- dbus-send --system --print-reply --reply-timeout=5000 --dest=$mm /org/freedesktop/ModemManager1 org.freedesktop.ModemManager1.ScanDevices
	[ "$who" = root ] || set -- systemd-run --quiet --wait --pipe --collect -p User="$who" "$@"
	out=$("$@" 2>&1)
	case $out in
	*org.freedesktop.DBus.Error.AccessDenied*) echo denied ;;
	"method return"*) echo reply ;;
	*) echo "$out" | tr '\n' ' ' ;;
	esac
}
if ! command -v dbus-test-tool > /dev/null; then
	say "mm owner: no dbus-test-tool"
elif mm_owned; then
	say "mm owner: already taken"
else
	dbus-test-tool echo --system --name=$mm > /dev/null 2>&1 &
	echo_pid=$!
	if wait_for 10 mm_owned; then
		say "mm owner: dbus-test-tool"
		for who in root phone-telephonyd phone-smsd phone-imed phone-nfcd phone-audiod nobody; do
			say "mm call $who: $(mm_call $who)"
		done
	else
		say "mm owner: dbus-test-tool did not take the name"
	fi
	kill $echo_pid
fi

# Who may call RAUC and bluetoothd (meta-phone's D-Bus policies for them):
# org.freedesktop.DBus.Peer.Ping, which changes nothing, to the daemon
# when it runs, else to dbus-test-tool holding its name as root (the
# emulator's bluetoothd may have no controller to start for); root, each
# service's user, the developer account and nobody call it.
bus_owned() {
	dbus-send --system --print-reply --dest=org.freedesktop.DBus /org/freedesktop/DBus org.freedesktop.DBus.NameHasOwner string:$1 2> /dev/null |
		grep -q 'boolean true'
}
# bus_ping <name> <user>: "reply", "denied" or what dbus-send said.
bus_ping() {
	who=$2
	set -- dbus-send --system --print-reply --reply-timeout=5000 --dest=$1 / org.freedesktop.DBus.Peer.Ping
	[ "$who" = root ] || set -- systemd-run --quiet --wait --pipe --collect -p User="$who" "$@"
	out=$("$@" 2>&1)
	case $out in
	*org.freedesktop.DBus.Error.AccessDenied*) echo denied ;;
	"method return"*) echo reply ;;
	*) echo "$out" | tr '\n' ' ' ;;
	esac
}
for bus in rauc:de.pengutronix.rauc bluez:org.bluez; do
	tag=${bus%%:*} dest=${bus#*:} echo_pid=""
	if bus_owned $dest; then
		say "$tag owner: its daemon"
	elif ! command -v dbus-test-tool > /dev/null; then
		say "$tag owner: no dbus-test-tool"
		continue
	else
		dbus-test-tool echo --system --name=$dest > /dev/null 2>&1 &
		echo_pid=$!
		if ! wait_for 10 bus_owned $dest; then
			say "$tag owner: dbus-test-tool did not take the name"
			kill $echo_pid
			continue
		fi
		say "$tag owner: dbus-test-tool"
	fi
	for who in root phone-smsd phone-imed phone-nfcd phone-audiod phone-telephonyd phone-displayd phone-pushd phone-mediad phone-hal-servicemanager phone-hal-fake phone-hal-bridge phone-hal-radio phone-hal-fakeradio phone-hal-sensors phone-hal-fake-sensors phone-hal-audio phone-hal-fake-audio dev nobody; do
		say "$tag call $who: $(bus_ping $dest $who)"
	done
	[ -z "$echo_pid" ] || kill $echo_pid
done

# phone-nfcd's udev rule on this machine's udev. The emulator's NFC
# controller is simulated, in nfcd itself, with no node: a copy of the rule
# in /run/udev/rules.d (which takes the image's place) names a character
# device here that has the power/wakeup attribute the rule looks for, its
# device's (the RTC's) or its own. Then the copy goes, and the node and
# the attribute are made as they were.
rules=/usr/lib/udev/rules.d/60-phone-nfcd.rules
dev="" attr=""
for d in /sys/class/rtc/* /sys/dev/char/*; do
	for a in device/power/wakeup power/wakeup; do
		if [ -f "$d/$a" ] && grep -q '^DEVNAME=' "$d/uevent" 2> /dev/null; then
			dev=$(readlink -f "$d") attr=$a
			break 2
		fi
	done
done
if [ ! -f $rules ]; then
	say "udev: no $rules"
elif [ -z "$dev" ]; then
	say "udev: no character device here with a power/wakeup attribute"
else
	k=${dev##*/}
	node=/dev/$(sed -n 's/^DEVNAME=//p' "$dev/uevent")
	wake=$(readlink -f "$dev/$attr")
	modes() { echo "node $(stat -c '%G %a' "$node") wakeup $(stat -c '%G %a' "$wake")"; }
	was_node=$(stat -c '%G %a' "$node") was_wake=$(stat -c '%G %a' "$wake")
	say "udev device: $k $node $attr"
	say "udev before: $(modes)"
	mkdir -p /run/udev/rules.d
	sed "/^#/!s/KERNEL==\"[^\"]*\"/KERNEL==\"$k\"/" $rules > /run/udev/rules.d/60-phone-nfcd.rules
	udevadm control --reload
	udevadm trigger --action=add "$dev"
	udevadm settle
	say "udev rule: $(modes)"
	rm -f /run/udev/rules.d/60-phone-nfcd.rules
	udevadm control --reload
	udevadm trigger --action=add "$dev"
	udevadm settle
	chgrp "${was_node% *}" "$node" && chmod "${was_node#* }" "$node"
	chgrp "${was_wake% *}" "$wake" && chmod "${was_wake#* }" "$wake"
	say "udev after: $(modes)"
fi
# phone-nfcnetlink, the 6T's way from phone-nfcd to the kernel's NFC
# subsystem, on this machine's systemd: an instance's user, capabilities,
# device policy and socket families as systemd merges its unit, phone-nfcd's
# unit with no capability (every board's, the 6T's too), and the socket,
# which phone-sku enables on the 6T alone, started here and stopped again.
# No instance runs: the emulator's controller is simulated.
nfc_caps() {
	_a=$(show AmbientCapabilities "$1") _b=$(show CapabilityBoundingSet "$1")
	echo "ambient ${_a:-none} bounding ${_b:-none} policy $(show DevicePolicy "$1")"
}
say "nfcd caps: $(nfc_caps phone-nfcd.service)"
say "nfcnetlink caps: $(nfc_caps phone-nfcnetlink@probe.service) user $(show User phone-nfcnetlink@probe.service) families $(show RestrictAddressFamilies phone-nfcnetlink@probe.service)"
say "nfcnetlink enabled: $(systemctl is-enabled phone-nfcnetlink.socket 2>&1)"
systemctl start phone-nfcnetlink.socket
say "nfcnetlink socket: $(stat -c '%U:%G %a %F' /run/phone/nfcnetlink.sock 2>&1)"
systemctl stop phone-nfcnetlink.socket

# The HAL host: its binderfs device, which the servicemanager's unit gives
# the phone-hal group as root before each start, and binder-control,
# root's alone; the bridge's runtime directory; the device opened as
# nobody in that group and as nobody outside it; the fake HAL service's
# echo through the bridge after the probes restarted all three (the
# servicemanager first, its user its binder's context manager again), as
# root (the Shell) and as nobody, whom the bridge's socket refuses; whom
# the fake runs as then. The fake radio HAL's runtime directory, its
# state through its socket as root and as nobody, whom that refuses too;
# the radio relay's socket as nobody, and as nobody in telephonyd's group
# (phone-smsd's, phone-nfcd's, phone-audiod's), both refused.
hal=/dev/binderfs
say "hal device: $(stat -c '%U:%G %a' $hal/hal 2>&1); control $(stat -c '%U:%G %a' $hal/binder-control 2>&1)"
say "hal runtime: $(stat -c '%U:%G %a' /run/phone/hal-bridge 2>&1)"
# as_hal [<groups>]: opening the device as nobody in those groups.
as_hal() {
	systemd-run --quiet --wait --pipe --collect -p User=nobody ${1:+-p SupplementaryGroups="$1"} \
		sh -c 'if out=$( (: < /dev/binderfs/hal) 2>&1); then echo opened; else echo "${out##*: }"; fi' 2>&1 |
		tr '\n' ' '
}
say "hal device phone-hal: $(as_hal phone-hal)"
say "hal device outside: $(as_hal)"
# hal_echo [<command>...]: the fake's echo through the bridge, phone-shell
# run by that command (as root without one).
hal_echo() {
	"$@" /usr/bin/phone-shell --service-call /run/phone/hal-bridge.sock echo '{"text":"servicepaths"}' 2>&1 |
		tr '\n' ' ' | cut -c1-300
}
hal_up() { hal_echo | grep -q '"text":"servicepaths"'; }
wait_for 30 hal_up
say "hal echo: $(hal_echo); fake pid $(show MainPID phone-hal-fake.service)"
say "hal echo nobody: $(hal_echo systemd-run --quiet --wait --pipe --collect -p User=nobody)"
say "hal user then: $(user "$(show MainPID phone-hal-fake.service)")"
say "hal fakeradio runtime: $(stat -c '%U:%G %a' /run/phone/hal-fakeradio 2>&1)"
# as_nobody <groups> <socket> <method>: phone-shell's call as nobody in those groups.
as_nobody() {
	systemd-run --quiet --wait --pipe --collect -p User=nobody ${1:+-p SupplementaryGroups="$1"} \
		/usr/bin/phone-shell --service-call "$2" "$3" 2>&1 | tr '\n' ' ' | cut -c1-300
}
say "hal fakeradio: $(/usr/bin/phone-shell --service-call /run/phone/hal-fakeradio.sock state 2>&1 | tr '\n' ' ' | cut -c1-300)"
say "hal fakeradio nobody: $(as_nobody "" /run/phone/hal-fakeradio.sock state)"
say "hal radio nobody: $(as_nobody "" /run/phone/hal-radio.sock state)"
say "hal radio group: $(as_nobody phone-telephonyd /run/phone/hal-radio.sock state)"
journalctl -b -u phone-hal-servicemanager.service -u phone-hal-fake.service -u phone-hal-bridge.service \
	-u phone-hal-radio.service -u phone-hal-fakeradio.service -o cat --no-pager 2> /dev/null |
	grep -a -i -e denied -e 'not permitted' -e 'not made' -e 'not given' -e 'no group' | tail -n 5 |
	while IFS= read -r line; do say "hal log: $line"; done
# The sensors HAL's bridge: its runtime directory and socket, its group's;
# the fake sensors HAL's list through it as root (the Shell), as nobody in
# that group and as nobody outside it, whom the directory keeps out.
sensors=/run/phone-sensors/sensors.sock
say "sensors socket: $(stat -c '%U:%G %a' ${sensors%/*} 2>&1); $(stat -c '%U:%G %a' $sensors 2>&1)"
# sensors_list [<command>...]: the bridge's list, phone-shell run by that
# command (as root without one).
sensors_list() {
	"$@" /usr/bin/phone-shell --service-call $sensors list 2>&1 | tr '\n' ' ' | cut -c1-300
}
sensors_up() { sensors_list | grep -q 'Kario Fake Light'; }
wait_for 30 sensors_up
say "sensors list: $(sensors_list)"
say "sensors list group: $(sensors_list systemd-run --quiet --wait --pipe --collect -p User=nobody -p SupplementaryGroups=phone-hal-sensors)"
say "sensors list nobody: $(sensors_list systemd-run --quiet --wait --pipe --collect -p User=nobody)"
# The audio HAL's bridge: its runtime directory and socket, its group's,
# and the link phone-audiod dials; its state as root, as nobody in that
# group (phone-audiod's, by phone-sku's drop-in) and as nobody outside it,
# whom the directory keeps out.
audio=/run/phone/hal-audio/hal-audio.sock
say "audio socket: $(stat -c '%U:%G %a' ${audio%/*} 2>&1); $(stat -c '%U:%G %a' $audio 2>&1)"
# audio_state [<command>...]: the bridge's state, phone-shell run by that
# command (as root without one).
audio_state() {
	"$@" /usr/bin/phone-shell --service-call /run/phone/hal-audio.sock state 2>&1 | tr '\n' ' ' | cut -c1-300
}
audio_up() { audio_state | grep -q '"up":true'; }
wait_for 30 audio_up
say "audio state: $(audio_state)"
say "audio state group: $(audio_state systemd-run --quiet --wait --pipe --collect -p User=nobody -p SupplementaryGroups=phone-hal-audio)"
say "audio state nobody: $(audio_state systemd-run --quiet --wait --pipe --collect -p User=nobody)"
journalctl -b -u phone-hal-audio.service -u phone-hal-fake-audio.service -o cat --no-pager 2> /dev/null |
	grep -a -i -e denied -e 'not permitted' -e refused | tail -n 5 |
	while IFS= read -r line; do say "audio log: $line"; done

# phone-displayd: the DRM cards' nodes (the video group's, which it is
# in); the panel's modes its run now (the one after its restart with the
# probe) read once the Shell, back on the socket systemd kept, told it the
# renderer drives the card; then it is killed as a crash ends it, and its
# next run reads them again while the Shell's screen stays up.
say "displayd dri: $(for c in /dev/dri/card*; do [ -e "$c" ] && printf '%s %s; ' "${c##*/}" "$(stat -c '%G %a' "$c")"; done)"
dpanel() {
	journalctl _SYSTEMD_INVOCATION_ID="$(show InvocationID phone-displayd.service)" -o cat --no-pager 2> /dev/null |
		grep -a -o -e 'panel kms:.*' -e 'panel: .*' | tail -n 1
}
dread() { [ -n "$(dpanel)" ]; }
wait_for 30 dread
say "displayd panel: $(dpanel)"
dpid=$(show MainPID phone-displayd.service) spid=$(show MainPID phone-display.service) n=$(show NRestarts phone-displayd.service)
kill -KILL "$dpid"
dback() { p=$(show MainPID phone-displayd.service) && [ "$p" != 0 ] && [ "$p" != "$dpid" ] && dread; }
wait_for 30 dback
same=restarted
[ "$(show MainPID phone-display.service)" != "$spid" ] || same="the same"
say "displayd killed: $(systemctl is-active phone-displayd.service) restarts $(($(show NRestarts phone-displayd.service) - n)); $(dpanel); shell $(systemctl is-active phone-display.service), $same"
say "displayd modes read this boot: $(journalctl -b -u phone-displayd.service -o cat --no-pager 2> /dev/null | grep -a -c 'panel kms:')"
journalctl -b -u phone-displayd.service -o cat --no-pager 2> /dev/null | grep -a -i -e denied -e 'panel: ' -e 'not permitted' | tail -n 5 |
	while IFS= read -r line; do say "displayd log: $line"; done

# phone-audiod's runtime directory, which keeps the card's set-up across a
# stop and a start, and the link phone-tmpfiles.conf makes to that set-up.
rt=/run/phone/audiod
say "audiod runtime: $(stat -c '%U:%G %a' $rt 2>&1); link $(readlink /run/phone/audiod-ucm.json 2>&1)"
touch $rt/servicepaths-test
stop_both phone-audiod
start_both phone-audiod
say "audiod kept: $(entries $rt)"
rm -f $rt/servicepaths-test
# ffmpeg as audiod would start it for the hi-fi path away from the
# decoders' socket (media/decoder's fallback; on the image the socket's
# instances start it), as phone-audiod in its groups and with its unit's
# sandbox (its files, tunables, devices, network, namespaces and system
# call filter, whose @sandbox phone-sandbox's seccomp and Landlock need):
# through
# phone-sandbox with the decoders' policy, its input as fd 3, an example
# video's sound (the image's ffmpeg makes none of the hi-fi formats); the
# bytes of PCM it sent. Then the same asked to open the file by its name,
# which its Landlock refuses.
cat > /run/servicepaths-ffmpeg.sh << 'EOF'
pol='{"code":["/usr/bin/ffmpeg","/lib","/lib64","/usr/lib","/usr/lib64"],"read_files":["/etc/ld.so.cache"],"helper":true,"no_sockets":true,"cpu":60,"memory":1073741824}'
if [ "$2" = fd ]; then
	exec 3< "$1"
	set -- -fd 3 -i fd:
else
	set -- -i "$1"
fi
/usr/lib/phone/bin/phone-sandbox "$pol" /usr/bin/ffmpeg -nostdin -v error "$@" -map 0:a:0 -f s32le -c:a pcm_s32le pipe:1 | wc -c
EOF
for video in /usr/share/phone/examples/videos/*.webm; do break; done
as_audiod() {
	systemd-run --quiet --wait --pipe --collect -p User=phone-audiod -p "SupplementaryGroups=audio phone-telephonyd" \
		-p ProtectSystem=strict -p ProtectHome=yes -p NoNewPrivileges=yes -p CapabilityBoundingSet= \
		-p ProtectKernelTunables=yes -p DevicePolicy=closed -p "DeviceAllow=char-116 rw" -p "DeviceAllow=char-13 r" \
		-p PrivateNetwork=yes -p RestrictAddressFamilies=AF_UNIX -p RestrictNamespaces=yes \
		-p SystemCallArchitectures=native -p "SystemCallFilter=@system-service @sandbox" -p SystemCallErrorNumber=EPERM \
		/bin/sh /run/servicepaths-ffmpeg.sh "$video" "$1" 2>&1 | tr '\n' ' '
}
say "audiod ffmpeg: $(as_audiod fd)"
say "audiod ffmpeg by name: $(as_audiod name)"
# The Shell under phone-display.service stopped, a headless one on the
# system's services plays from the music library as a phone back from an
# image older than phone-audiod's user has it (root's, folders 0700, files
# 0600): the selftest's lossless case (FLAC, a cue album, DSF: decoded in
# audiod). Its verdict (or how it ended), the library's modes after, and
# the user audiod runs as then.
media=$state/media
music=$media/music
systemctl stop phone-display.service
mkdir -p $music
chown root:root $media $music
chmod 0700 $media $music
t0=$(sec)
PHONE_LANG=zh phone-shell --services system --timeout-scale 4 --selftest --only 'FLAC 24/96' > /run/servicepaths-shell.txt 2>&1
rc=$?
v=$(grep -a -e '^PHONE-SELFTEST-RESULT: ' -e '^PHONE-SELFTEST-FAILED: ' /run/servicepaths-shell.txt | tr '\n' ' ')
say "audiod lossless: ${v:-exit $rc after $(($(sec) - t0)) s: $(grep -a . /run/servicepaths-shell.txt | tail -n 4 | tr '\n' ' ' | cut -c1-600)}"
f=$(find $music -name '*.flac' | head -n 1)
say "audiod library: media $(stat -c '%U:%G %a' $media) music $(stat -c '%U:%G %a' $music) track $(stat -c '%U:%G %a' "$f" 2>&1)"
say "audiod user then: $(user "$(show MainPID phone-audiod.service)")"
journalctl -b -u phone-audiod.service -o cat --no-pager 2> /dev/null | grep -a -i -e decoders -e denied -e 'not opened' | tail -n 5 |
	while IFS= read -r line; do say "audiod log: $line"; done
# phone-pushd: its run now, as its user, started again once the probes'
# restarts are over (the gateway's among them: the run before had to
# register again while the gateway was down; the gateway's starts and
# pushd's failed registrations this boot are told): its device, whether it
# connected to the simulated gateway, how many of its registrations failed
# (keystored's attestation, through the socket its group may open) and how
# many files it moved; the heartbeat it keeps in pushd/. Then its files put back at the state directory's top as
# an image whose pushd ran as root left them (root's, 0600, none in
# pushd/) and pushd started again; then a push identity the gateway does
# not know put at the top, beside pushd/'s (the top's wins), which the
# gateway logs as it registers it. Then the selftest's push cases from a
# headless Shell on the system's services (phone-display.service still
# stopped); a call to pushd made just after a SIGKILL, while systemd holds
# its socket and starts it again; and its user then.
pd=$state/pushd
pjournal() { journalctl _SYSTEMD_INVOCATION_ID="$(show InvocationID phone-pushd.service)" -o cat --no-pager 2> /dev/null; }
pconnected() { pjournal | grep -a -q 'connected=true'; }
pnow() {
	wait_for 60 pconnected
	echo "device $(pjournal | sed -n 's/.*phone-pushd: device \([^ ]*\) on .*/\1/p' | tail -n 1)" \
		"$(pjournal | grep -a -o 'connected=[a-z]*' | tail -n 1)" \
		"register errors $(pjournal | grep -a -c 'register: ')" \
		"moved $(pjournal | grep -a -c 'state: moved ')"
}
# pfile <name>: the owner and mode of pushd/'s file, "none" without it.
pfile() { stat -c '%U:%G %a' "$pd/$1" 2> /dev/null || echo none; }
ptop() {
	_n=0
	for _f in $state/push-*.json; do [ ! -e "$_f" ] || _n=$((_n + 1)); done
	echo $_n
}
# put_top <name>: pushd/'s file put back at the state directory's top as
# an image whose pushd ran as root left it (root's, 0600).
put_top() {
	[ ! -f "$pd/$1" ] || { mv "$pd/$1" "$state/$1" && chown root:root "$state/$1" && chmod 0600 "$state/$1"; }
}
# plant <device>: a push identity of that device, which the gateway does
# not know, at the state directory's top.
plant() {
	printf '{"device":"%s","secret":"%s"}' "$1" "$(tr -d '-' < /proc/sys/kernel/random/uuid)" > $state/push-identity.json
	chmod 0600 $state/push-identity.json
}
systemctl restart phone-pushd.service
say "pushd now: $(pnow)"
starts() { journalctl -b -u "$1" -o short-iso --no-pager 2> /dev/null | grep -a "$2" | awk '{ print $1 }' | tr '\n' ' '; }
say "pushd gateway: started at $(starts phone-pushgw.service 'Started '); pushd's registrations failed at $(starts phone-pushd.service 'register: ')"
hb() { [ -s $pd/push-heartbeat.json ]; }
wait_for 240 hb
say "pushd heartbeat: $(pfile push-heartbeat.json) $(cat $pd/push-heartbeat.json 2> /dev/null); adapted $(journalctl -b -u phone-pushd.service -o cat --no-pager 2> /dev/null | grep -a -c 'heartbeat now')"
stop_both phone-pushd
for f in push-identity.json push-heartbeat.json push-revoke.json; do put_top $f; done
say "pushd top: $(ptop) files, identity $(stat -c '%U:%G %a' $state/push-identity.json 2>&1)"
start_both phone-pushd
say "pushd moved: $(pnow); top $(ptop); identity $(pfile push-identity.json); heartbeat $(pfile push-heartbeat.json)"
stop_both phone-pushd
planted=dev-$(cut -c1-8 /proc/sys/kernel/random/uuid)$(cut -c1-8 /proc/sys/kernel/random/uuid)
plant "$planted"
say "pushd planted: $planted"
start_both phone-pushd
say "pushd new: $(pnow); top $(ptop); identity $(pfile push-identity.json)"
say "pushd new registered: $(journalctl -b -u phone-pushgw.service -o cat --no-pager 2> /dev/null | grep -a -o "device $planted registered (attested [^)]*)" | tail -n 1)"
# The cases' names start with U+63A8 U+9001 (no Chinese in code).
t0=$(sec)
PHONE_LANG=zh phone-shell --services system --timeout-scale 4 --selftest --only '^\x{63a8}\x{9001}' > /run/servicepaths-push.txt 2>&1
rc=$?
v=$(grep -a -e '^PHONE-SELFTEST-RESULT: ' -e '^PHONE-SELFTEST-FAILED: ' /run/servicepaths-push.txt | tr '\n' ' ')
say "pushd cases: ${v:-exit $rc after $(($(sec) - t0)) s: $(grep -a . /run/servicepaths-push.txt | tail -n 4 | tr '\n' ' ' | cut -c1-600)}"
grep -a -e 'line [0-9]*:' -e 'skip' /run/servicepaths-push.txt | tail -n 8 | while IFS= read -r line; do say "pushd cases log: $line"; done
up() { awk '{ print $1 }' /proc/uptime; }
ppid=$(show MainPID phone-pushd.service) n=$(show NRestarts phone-pushd.service)
kill -KILL "$ppid"
t0=$(up)
out=$(phone-shell --service-call /run/phone/pushd.sock state 2>&1)
t1=$(up)
same=new
[ "$(show MainPID phone-pushd.service)" != "$ppid" ] || same="the same"
say "pushd killed: $(printf '%s' "$out" | grep -o -e '"device":"[^"]*"' -e '^not connected.*' -e '^error.*' | head -n 1) after $(awk -v a="$t0" -v b="$t1" 'BEGIN { printf "%.1f", b - a }') s; restarts $(($(show NRestarts phone-pushd.service) - n)); pid $same"
say "pushd user then: $(user "$(show MainPID phone-pushd.service)")"
journalctl -b -u phone-pushd.service -o cat --no-pager 2> /dev/null | grep -a -i -e denied -e 'register: ' -e 'not moved' -e 'not given' -e 'could not be read' | tail -n 5 |
	while IFS= read -r line; do say "pushd log: $line"; done
# phone-mediad (docs/17 §5.8): its runtime directory, which holds its
# frames socket, and the link phone-tmpfiles.conf makes to it; the V4L2
# nodes (vivid's) and udmabuf, the video group's, which it is in; the
# camera its run now opened and whether it makes dmabufs (info).
mcall() { phone-shell --service-call /run/phone/mediad.sock "$@" 2>&1 | tr '\n' ' ' | cut -c1-600; }
# One grep a field: busybox's grep -o prints the matches of one of its
# patterns a line.
minfo() {
	_i=$(mcall info)
	for _p in '"camera":"[^"]*"' '"dmabuf":"[^"]*"' '"cameras":\[[^]]*\]'; do echo "$_i" | grep -o "$_p"; done | tr '\n' ' '
}
mlog() { journalctl _SYSTEMD_INVOCATION_ID="$(show InvocationID phone-mediad.service)" -o cat --no-pager 2> /dev/null; }
field() { awk -v k="$2:" '$1 == k { print $2 }' "/proc/$1/status"; }
rt=/run/phone/mediad
say "mediad runtime: $(stat -c '%U:%G %a' $rt 2>&1); link $(readlink /run/phone/mediad-frames.sock 2>&1); $(entries $rt)"
say "mediad nodes: $(for c in /dev/video* /dev/udmabuf; do [ -e "$c" ] && printf '%s %s; ' "${c##*/}" "$(stat -c '%G %a' "$c")"; done)"
say "mediad info: $(minfo)"
# The image's camera: sku.json's backend (libcamera when it names none)
# and whether the helper is installed (yocto/kas/camerahal-qemu.yml's
# image has it, with the hal backend, and its socket runs).
b=$(grep -o '"camera": *"[a-z]*"' /usr/share/phone/sku.json 2> /dev/null | sed 's/.*"\([a-z]*\)"$/\1/')
say "camera backend: ${b:-libcamera}"
say "camera helper: $([ -e /usr/lib/phone/bin/phone-camerad ] && echo installed || echo none)"
# phone-camerad.socket and its instances, which run the camera's helper
# for mediad (the 6T's, and the emulator's with
# yocto/kas/camerahal-qemu.yml; else the emulator has none, so the
# socket's condition keeps it off), with a stand-in for the helper and
# drop-ins in /run that
# lift the condition and point the instances and mediad at it. The
# stand-in is a script beside a copy of the image's sh and a link to
# phone-sandbox, in /tmp (phone-sandbox gives the helper an empty /run,
# and its Landlock runs only the helper's directory, /usr and /lib):
# --list prints one camera; otherwise it logs which of the system's
# sockets its /run has (its Landlock lets it list nothing there but does
# not cover stat), then reads its socket until mediad shuts it, saying no
# hello. The socket's owner and mode and whether nobody may connect; the
# cameras mediad listed through it; then a photo of that camera asked
# (mediad starts the helper, waiting startWait for its hello): the
# instance's process (its user, bounding set and NoNewPrivileges flag;
# its seccomp mode, and the namespaces, system call architectures and
# families of sockets systemd leaves it) and the helper's (its user and
# groups, effective and bounding sets, NoNewPrivileges, seccomp, parent,
# its seccomp filters against the instance's, its namespaces against
# PID 1's, whether its fd 3 is the instance's), all read while the
# instance's cgroup is frozen (the helper ends once mediad gives up on its
# hello, its instance with it, and on a busy emulator these reads outlast
# startWait), what the photo call answered,
# what the stand-in found in its /run, whether an instance or the helper
# is left once mediad gave up. Then another photo of a stand-in stuck in
# the camera (blocked opening a FIFO nobody writes, it neither reads its
# socket nor ends), which the instance kills 3 s after mediad gave up and
# shut its side, as the helper's own user's, whom root signals only with
# CAP_KILL: whether an instance or the helper is left then, how many
# kills the instances logged for that photo, and their logs. Then all as
# it was: the socket off, or running again where the image's helper had
# it running.
camerasock=$(systemctl is-active phone-camerad.socket)
cdir=/tmp/servicepaths-camerad
rm -rf $cdir
mkdir -p $cdir
cp /bin/sh /tmp/servicepaths-camerad/sh
ln -s /usr/lib/phone/bin/phone-sandbox $cdir/phone-sandbox
cat > /tmp/servicepaths-camerad/phone-camerad << EOF
#!$cdir/sh
case " \$* " in *" --list "*)
	echo '{"id":"/servicepaths/camera","model":"stand-in","location":"back","rotation":0}'
	exit 0
	;;
esac
seen=
for f in /run/phone/mediad.sock /run/phone/camerad.sock /run/dbus/system_bus_socket; do [ -e "\$f" ] && seen="\$seen \${f##*/}"; done
echo "servicepaths stand-in: system sockets in its /run:\${seen:- none}" >&2
[ -p $cdir/stuck ] && read -r line < $cdir/stuck
while read -r line <&3; do :; done
EOF
chmod 0755 $cdir $cdir/sh $cdir/phone-camerad
# dropin <unit> <lines>: its drop-in in /run, \n in lines a newline.
dropin() { mkdir -p /run/systemd/system/"$1".d && printf '%b' "$2" > /run/systemd/system/"$1".d/zz-servicepaths.conf; }
dropin phone-camerad.socket '[Unit]\nConditionPathExists=\n'
dropin phone-camerad@.service "[Service]\nExecStart=\nExecStart=/usr/lib/phone/bin/phone-camerastart --helper $cdir/phone-camerad\n"
dropin phone-mediad.service "[Service]\nExecStart=\nExecStart=/usr/bin/phone-mediad --run-dir /run/phone --camera-socket /run/phone/camerad.sock --camera-helper $cdir/phone-camerad\n"
systemctl daemon-reload
systemctl start phone-camerad.socket
systemctl restart phone-mediad.service
listed() { minfo | grep -q stand-in; }
wait_for 60 listed
say "camerad socket: $(systemctl is-active phone-camerad.socket) $(stat -c '%U:%G %a' /run/phone/camerad.sock 2>&1)"
say "camerad nobody: $(systemd-run --quiet --wait --pipe --collect -p User=nobody /usr/bin/phone-shell --service-call /run/phone/camerad.sock info 2>&1 | tr '\n' ' ' | cut -c1-300)"
say "camerad listed: $(minfo)"
id=$(mcall camera.open '{"app":"com.example.servicepaths","facing":"back"}' | sed -n 's/.*"cam_id":"\([^"]*\)".*/\1/p')
t0=$(sec)
mcall camera.capture "{\"cam_id\":\"$id\"}" > /run/servicepaths-capture.txt &
capture=$!
# standing <pid>: whether it runs the stand-in.
standing() { tr '\0' ' ' < "/proc/$1/cmdline" 2> /dev/null | grep -q -E "^$cdir/sh $cdir/phone-camerad (--backend [a-z]+ )?--camera "; }
standin() {
	for _p in /proc/[0-9]*; do
		standing "${_p#/proc/}" && echo "${_p#/proc/}"
	done | head -n 1
}
instances() { systemctl list-units --plain --no-legend 'phone-camerad@*.service' 2> /dev/null | awk '{ print $1 }'; }
# helping: whether a stand-in runs, found ("<pid> <its instance's
# cgroup, under /sys/fs/cgroup>") among the instances' processes, which a
# busy emulator goes through at once, not in the most of startWait all of
# /proc takes it.
helping() {
	found=$(for _c in /sys/fs/cgroup/system.slice/system-phone*camerad.slice/phone-camerad@*.service; do
		while read -r _p; do standing "$_p" && echo "$_p ${_c#/sys/fs/cgroup/}"; done < "$_c/cgroup.procs"
	done 2> /dev/null | head -n 1)
	[ -n "$found" ]
}
frozen() { grep -q '^frozen 1$' "/sys/fs/cgroup/$cg/cgroup.events" 2> /dev/null; }
if wait_for 20 helping; then
	hp=${found%% *} cg=${found#* }
	inst=${cg##*/}
	# Held while it is read, its instance's cgroup frozen (written here:
	# systemctl freeze takes seconds on a busy emulator, as these reads
	# do): the stand-in says no hello, so it ends once mediad gives up on
	# it (startWait), its instance with it. Thawed, it reads the end of its
	# socket and ends.
	{ echo 1 > "/sys/fs/cgroup/$cg/cgroup.freeze"; } 2> /dev/null
	wait_for 10 frozen
	if ! standing "$hp"; then
		say "camerad helper: ended before $inst was frozen, $(($(sec) - t0)) s after the photo was asked"
	elif ! frozen; then
		say "camerad helper: $inst not frozen in 10 s: $(tr '\n' ' ' < "/sys/fs/cgroup/$cg/cgroup.events" 2>&1)"
	else
		ip=$(show MainPID "$inst")
		say "camerad instance: $(user "$ip") bounding $(field "$ip" CapBnd) nnp $(field "$ip" NoNewPrivs)"
		say "camerad instance seccomp: $(field "$ip" Seccomp) namespaces $(show RestrictNamespaces "$inst" | tr ' ' '\n' | sort | tr '\n' ' ' | sed 's/ $//')" \
			"archs $(show SystemCallArchitectures "$inst") families $(show RestrictAddressFamilies "$inst" | tr ' ' '\n' | sort | tr '\n' ' ')"
		parent=$(field "$hp" PPid)
		[ "$parent" != "$ip" ] || parent=instance
		say "camerad helper: $(user "$hp") effective $(field "$hp" CapEff) bounding $(field "$hp" CapBnd) nnp $(field "$hp" NoNewPrivs) seccomp $(field "$hp" Seccomp) parent $parent"
		say "camerad helper filters: $(field "$hp" Seccomp_filters), the instance's $(field "$ip" Seccomp_filters)"
		ns=""
		for n in mnt pid net ipc uts; do
			link=$(readlink /proc/"$hp"/ns/$n)
			if [ -z "$link" ]; then
				ns="$ns $n unreadable"
			elif [ "$link" = "$(readlink /proc/1/ns/$n)" ]; then
				ns="$ns $n PID 1's"
			else
				ns="$ns $n own"
			fi
		done
		say "camerad helper ns:$ns"
		sock3=$(readlink /proc/"$hp"/fd/3)
		[ -n "$sock3" ] || sock3=unreadable
		[ "$sock3" != "$(readlink /proc/"$ip"/fd/3)" ] || sock3="the instance's"
		say "camerad helper socket: $sock3"
	fi
	{ echo 0 > "/sys/fs/cgroup/$cg/cgroup.freeze"; } 2> /dev/null
else
	say "camerad helper: not started in 20 s; instances $(instances | tr '\n' ' ')"
fi
wait $capture
say "camerad photo: $(cat /run/servicepaths-capture.txt)"
# The stand-in may write its line once thawed, the journal a moment later.
ran() { journalctl -b -u 'phone-camerad@*' -o cat --no-pager 2> /dev/null | grep -a -q 'servicepaths stand-in:'; }
wait_for 10 ran
say "camerad helper run: $(journalctl -b -u 'phone-camerad@*' -o cat --no-pager 2> /dev/null | grep -a 'servicepaths stand-in:' | tail -n 1)"
none_left() { [ -z "$(instances)" ] && [ -z "$(standin)" ]; }
if wait_for 30 none_left; then
	say "camerad left: none"
else
	say "camerad left: instances $(instances | tr '\n' ' ')helper $(standin)"
fi
# kills: how many the instances logged. The first photo's may have
# killed its helper too: where mediad gave up just before the freeze, the
# instance's 3 s ran on while it was frozen.
kills() { journalctl -b -u 'phone-camerad@*' -o cat --no-pager 2> /dev/null | grep -a -c 'after mediad shut the socket: killed'; }
k0=$(kills)
more() { [ "$(kills)" -gt "$k0" ]; }
mknod $cdir/stuck p
id=$(mcall camera.open '{"app":"com.example.servicepaths","facing":"back"}' | sed -n 's/.*"cam_id":"\([^"]*\)".*/\1/p')
mcall camera.capture "{\"cam_id\":\"$id\"}" > /dev/null &
capture=$!
if wait_for 20 helping; then
	wait $capture
	if wait_for 40 none_left; then
		wait_for 10 more
		say "camerad stuck: none left; killed $(($(kills) - k0))"
	else
		say "camerad stuck: instances $(instances | tr '\n' ' ')helper $(standin)"
		systemctl stop 'phone-camerad@*.service'
	fi
else
	wait $capture
	say "camerad stuck: not started in 20 s; instances $(instances | tr '\n' ' ')"
fi
journalctl -b -u 'phone-camerad@*' -o cat --no-pager 2> /dev/null | tail -n 5 | while IFS= read -r line; do say "camerad log: $line"; done
mlog | grep -a '^camera' | tail -n 5 | while IFS= read -r line; do say "mediad log: $line"; done
systemctl stop phone-camerad.socket
rm -f /run/systemd/system/phone-camerad.socket.d/zz-servicepaths.conf /run/systemd/system/phone-camerad@.service.d/zz-servicepaths.conf \
	/run/phone/camerad.sock
rm -rf $cdir
if [ "$camerasock" = active ]; then
	systemctl daemon-reload
	systemctl start phone-camerad.socket
fi
# The selftest's camera, scanning, photo and video cases from a headless
# Shell on the system's services, phone-display.service still stopped:
# the unit's mediad as phone-mediad (vivid's frames, the decoders through
# phone-sandbox as its user), with the two flags the selftest's own mediad
# has (--test-codes, --timeout-scale) by a drop-in; then as it was. The
# cases' names start with U+76F8 U+673A, U+89C6 U+9891 or U+56FE U+7247
# and U+FF1A (camera, video, photos), U+8FB9 U+4E0B U+8FB9 U+64AD (video
# while downloading), or U+5C0F U+7A0B U+5E8F U+FF1A then U+626B U+7801
# (the mini program that scans a code) or JS, and U+516C U+544A U+677F
# (the notice board), the cases the scanning one starts after, each from
# the screen the one before left (no Chinese in code). The cases that
# ran, the verdict, and the user mediad runs as then.
dropin phone-mediad.service '[Service]\nExecStart=\nExecStart=/usr/bin/phone-mediad --run-dir /run/phone --camera-socket /run/phone/camerad.sock --test-codes --timeout-scale 4\n'
systemctl daemon-reload
systemctl restart phone-mediad.service
# The Shell probes the sample videos once as it starts (three tries in
# about 3 s; the video cases skip without a size): it starts once mediad
# answers.
answers() { minfo | grep -q '"camera"'; }
wait_for 60 answers
# failed <tag>: after a headless Shell's failed run, packages/ (the
# installed apps' code, which their own users go through) and the end of
# each example app's log (where phone-sandbox says why it did not start
# one).
failed() {
	say "$1 packages: $(stat -c '%U:%G %a' $state/packages 2>&1)"
	for f in /run/phone/com.example.*.log; do
		[ -s "$f" ] || continue
		tail -n 3 "$f" | while IFS= read -r line; do say "$1 app: ${f##*/}: $line"; done
	done
}
# The servers the Shell on the screen hands its apps (phone-display.service's
# Environment=, its drop-ins' included): the mini program orders from the
# merchant server, the chat sample's.
srv=$(systemctl show -p Environment --value phone-display.service | tr ' ' '\n' | grep '^PHONE_[A-Z]*_SERVER=' | tr '\n' ' ')
say "mediad cases servers: ${srv:-none}"
t0=$(sec)
env $srv PHONE_LANG=zh phone-shell --services system --timeout-scale 4 --selftest \
	--only '^(\x{76f8}\x{673a}\x{ff1a}|\x{89c6}\x{9891}\x{ff1a}|\x{56fe}\x{7247}\x{ff1a}|\x{8fb9}\x{4e0b}\x{8fb9}\x{64ad}|\x{5c0f}\x{7a0b}\x{5e8f}\x{ff1a}(\x{626b}\x{7801}|JS)|\x{516c}\x{544a}\x{677f})' \
	> /run/servicepaths-media.txt 2>&1
rc=$?
grep -a -e '^PASS  ' -e '^FAIL  ' /run/servicepaths-media.txt | while IFS= read -r line; do say "mediad case: $line"; done
# A failed case's title can fill a line by itself: its step and why, apart.
grep -a '^PHONE-SELFTEST-FAILED: ' /run/servicepaths-media.txt | sed 's/.*: \(line [0-9][0-9]*: \)/\1/' | while IFS= read -r line; do say "mediad cases why: $line"; done
v=$(grep -a -e '^PHONE-SELFTEST-RESULT: ' -e '^PHONE-SELFTEST-FAILED: ' /run/servicepaths-media.txt | tr '\n' ' ')
say "mediad cases: ${v:-exit $rc after $(($(sec) - t0)) s: $(grep -a . /run/servicepaths-media.txt | tail -n 4 | tr '\n' ' ' | cut -c1-600)}"
[ "$rc" = 0 ] || failed "mediad cases"
say "mediad user then: $(user "$(show MainPID phone-mediad.service)")"
say "mediad cases library: examples $(ls /usr/share/phone/examples/videos 2>&1 | tr '\n' ' '); videos $(grep -o '{[^{}]*"ext":"webm"[^{}]*}' /var/lib/phone/media/index.json 2>&1 | cut -c1-150 | tr '\n' ' ')"
grep -a -e 'video [^ ]*: ' /run/phone/shell.log | tail -n 3 | while IFS= read -r line; do say "mediad cases shell: $line"; done
mlog | grep -a -i -e '^camera' -e decoders -e denied -e 'not permitted' -e probe -e player | tail -n 8 | while IFS= read -r line; do say "mediad cases log: $line"; done
rm -f /run/systemd/system/phone-mediad.service.d/zz-servicepaths.conf
systemctl daemon-reload
systemctl restart phone-mediad.service
# The selftest's refresh rate cases from a headless Shell on the system's
# services, its renderer (phone-paint) headless, phone-display.service
# still stopped: the unit's displayd as phone-displayd, through the socket
# systemd holds, with the selftest's simulated 60/120 Hz panel (a drop-in
# in /run, as the phones' checklists change its flags); then as it was.
# The cases' names start with U+5237 U+65B0 U+7387 (no Chinese in code).
mkdir -p /run/systemd/system/phone-displayd.service.d /run/servicepaths-pixel
printf '[Service]\nExecStart=\nExecStart=/usr/bin/phone-displayd --run-dir /run/phone --panel sim\n' \
	> /run/systemd/system/phone-displayd.service.d/zz-servicepaths-sim.conf
systemctl daemon-reload
systemctl restart phone-displayd.service
t0=$(sec)
PHONE_LANG=zh phone-shell --services system --gui auto --pixel-dir /run/servicepaths-pixel --timeout-scale 4 --selftest \
	--only '^\x{5237}\x{65b0}\x{7387}' > /run/servicepaths-display.txt 2>&1
rc=$?
v=$(grep -a -e '^PHONE-SELFTEST-RESULT: ' -e '^PHONE-SELFTEST-FAILED: ' /run/servicepaths-display.txt | tr '\n' ' ')
say "displayd refresh: ${v:-exit $rc after $(($(sec) - t0)) s: $(grep -a . /run/servicepaths-display.txt | tail -n 4 | tr '\n' ' ' | cut -c1-600)}"
grep -a -e 'line [0-9]*:' -e 'renderer' /run/servicepaths-display.txt | tail -n 5 | while IFS= read -r line; do say "displayd refresh log: $line"; done
say "displayd user then: $(user "$(show MainPID phone-displayd.service)")"
rm -f /run/systemd/system/phone-displayd.service.d/zz-servicepaths-sim.conf
systemctl daemon-reload
systemctl restart phone-displayd.service
# phone-keystored (docs/17 §5.8): keystore/ and what is in it; factory/,
# root's, the development roots' keys its group's to read; the device's
# ID. Then keystore/ as a phone in use has it (all root's), as a power cut
# in systemd's handing over leaves it (the top root's, every other entry
# keystored's) and as an image older than StateDirectory= leaves it (a
# file of root's under keystored's top), before and after the boot's
# tmpfiles.d: whether keystored runs, the device's ID the same, its
# owners. Then the selftest's attestation, PIN and app key cases from a
# headless Shell on the system's services (phone-display.service still
# stopped), its user then and, where the data is encrypted, the classes as
# phone-datakeys reads them.
ksd=$state/keystore
kid() { phone-shell --service-call $ks csr 2>&1 | grep -o '"device_id":"[^"]*"'; }
id0=$(kid)
say "keystored now: $(stat -c '%U:%G %a' $ksd); $(owners $ksd)"
say "keystored factory: $(stat -c '%U:%G %a' $state/factory $state/factory/root.key $state/factory/root-sm2.key $state/factory/root.pub 2>&1 | tr '\n' ';')"
say "keystored id: $id0"
# kafter: keystored's state once it answers, whether the device's ID is
# the same, and keystore/'s owners.
kafter() {
	_id=$(kid)
	[ -z "$_id" ] || [ "$_id" != "$id0" ] || _id="the same"
	echo "$(systemctl is-active phone-keystored.service) restarts $(show NRestarts phone-keystored.service); id ${_id:-none}; $(owners $ksd)"
}
stop_both phone-keystored
chown -R root:root $ksd
start_both phone-keystored
say "keystored in use: $(kafter)"
stop_both phone-keystored
chown root:root $ksd
n=0
for f in $(find $ksd -mindepth 1); do
	n=$((n + 1))
	[ $((n % 2)) = 0 ] || chown root:root "$f"
done
say "keystored cut: $(owners $ksd)"
start_both phone-keystored
say "keystored cut after: $(kafter)"
stop_both phone-keystored
: > $ksd/servicepaths-test
chown root:root $ksd/servicepaths-test
start_both phone-keystored
say "keystored back: $(kafter)"
systemd-tmpfiles --create --prefix=$ksd
say "keystored tmpfiles: $(kafter)"
rm -f $ksd/servicepaths-test
# The cases' names start with U+652F U+4ED8 U+793A U+4F8B U+FF1A then
# U+8BBE U+5907 U+8BA4 U+8BC1 (the pay example's attestation), U+9501
# U+5C4F PIN U+7801 U+FF1A (the lock screen's PIN, set and removed),
# U+9501 U+5C4F U+652F U+4ED8 U+5BC6 U+7801 U+FF1A U+8BBE U+7F6E (the pay
# password changed) or U+5378 U+8F7D U+6536 U+56DE (an app's keys taken
# back as it is uninstalled) (no Chinese in code).
t0=$(sec)
PHONE_LANG=zh phone-shell --services system --timeout-scale 4 --selftest \
	--only '^(\x{652f}\x{4ed8}\x{793a}\x{4f8b}\x{ff1a}\x{8bbe}\x{5907}\x{8ba4}\x{8bc1}|\x{9501}\x{5c4f} PIN \x{7801}\x{ff1a}|\x{9501}\x{5c4f}\x{652f}\x{4ed8}\x{5bc6}\x{7801}\x{ff1a}\x{8bbe}\x{7f6e}|\x{5378}\x{8f7d}\x{6536}\x{56de})' \
	> /run/servicepaths-keystored.txt 2>&1
rc=$?
grep -a -e '^PASS  ' -e '^FAIL  ' /run/servicepaths-keystored.txt | while IFS= read -r line; do say "keystored case: $line"; done
v=$(grep -a -e '^PHONE-SELFTEST-RESULT: ' -e '^PHONE-SELFTEST-FAILED: ' /run/servicepaths-keystored.txt | tr '\n' ' ')
say "keystored cases: ${v:-exit $rc after $(($(sec) - t0)) s: $(grep -a . /run/servicepaths-keystored.txt | tail -n 4 | tr '\n' ' ' | cut -c1-600)}"
grep -a -e 'line [0-9]*:' -e 'skip' /run/servicepaths-keystored.txt | tail -n 8 | while IFS= read -r line; do say "keystored cases log: $line"; done
[ "$rc" = 0 ] || failed "keystored cases"
say "keystored user then: $(user "$(show MainPID phone-keystored.service)")"
journalctl -b -u phone-keystored.service -o cat --no-pager 2> /dev/null | grep -a -i -e denied -e 'not permitted' -e 'read-only' |
	tail -n 5 | while IFS= read -r line; do say "keystored journal: $line"; done
# On the image of a board whose data is encrypted (yocto/kas/crypt-qemu.yml):
# the classes' keys and directories as phone-datakeys reads them back after
# keystored's cases.
crypt=$(systemctl show -p ExecStart phone-datakeys.service 2> /dev/null | sed -n 's/.* --crypt \([a-z0-9_]*\).*/\1/p')
[ -z "$crypt" ] || /usr/bin/phone-datakeys status --crypt "$crypt" 2>&1 | while IFS= read -r line; do say "keystored datakeys: $line"; done
say "powering off"
systemctl poweroff
