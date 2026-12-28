#!/bin/sh
# Run inside `kas-container shell`: the phone against cloud services (R42).
# The store backend, the push gateway and an update server start here,
# where QEMU's user network shows them as 10.0.2.2; the product layer's
# directory for phone-services is written from what they made (the store
# root the phones trust, the gateway certificate they pin, services.env)
# and the image is built with it. The A/B disk then boots with
# phone.cloud-test (phone-ota's cloud-test): the simulated services stay
# off, the store app installs an app published to the cloud's store, a
# reply to the chat sample comes through the cloud's gateway, Settings › System update
# reads the cloud's latest.json. At the end the image is built again
# without it.
set -u
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=yocto/qemu-boot.sh
. "$here"/qemu-boot.sh
bin=$here/../build/bin
cd /work/build
deploy=tmp/deploy/images/qemuarm64
cloud=/work/build/cloud
log=$cloud/qemu.log
rm -rf "$cloud" && mkdir -p "$cloud/services/trust" "$cloud/ota"
"$bin"/phone-storesrv --listen 0.0.0.0:8893 --origin http://10.0.2.2:8893 --data "$cloud/store" --admin-token-file "$cloud/staff-token" > "$cloud/storesrv.log" 2>&1 &
store=$!
"$bin"/phone-pushgw --listen 0.0.0.0:8890 --state "$cloud/pushgw.json" --tls-dir "$cloud/pushgw-tls" > "$cloud/pushgw.log" 2>&1 &
gateway=$!
printf '{"version": "cloud-1", "notes": "Cloud update server", "size": 1, "url": "phone.raucb"}\n' > "$cloud/ota/latest.json"
python3 "$here"/ota-www.py 8894 "$cloud/ota" > "$cloud/ota.log" 2>&1 &
ota=$!
stop() { kill $store $gateway $ota 2>/dev/null; }
for i in $(seq 1 100); do
	[ -s "$cloud/store/store.pub" ] && [ -s "$cloud/staff-token" ] && [ -s "$cloud/pushgw-tls/cert.pem" ] && break
	sleep 0.1
done
# Named for the store: its certificates name it "store" (phone-storesrv).
cp "$cloud/store/store.pub" "$cloud/services/trust/store.pub"
cp "$cloud/pushgw-tls/cert.pem" "$cloud/services/push-gateway.pem"
cat > "$cloud/services/services.env" <<EOF
PHONE_STORE_SERVER=http://10.0.2.2:8893
PHONE_PUSH_GATEWAY=https://10.0.2.2:8890
PHONE_PUSH_GATEWAY_CERT=/usr/share/phone/services/push-gateway.pem
PHONE_UPDATE_URL=http://10.0.2.2:8894
EOF
echo "PHONE_SERVICES = \"$cloud/services\"" > "$cloud/cloud.conf"
if ! bitbake -R "$cloud/cloud.conf" phone-image > "$cloud/bitbake.log" 2>&1; then
	tail -n 20 "$cloud/bitbake.log"
	stop
	echo "PHONE-CLOUD-RESULT: FAIL"
	exit 1
fi
conf=$(readlink -f $deploy/phone-image-qemuarm64.rootfs.qemuboot.conf)
disk=$cloud/disk.rootfs.wic
cp "$(readlink -f $deploy/phone-image-qemuarm64.rootfs.wic)" "$disk"
# boot: the A/B disk with phone.cloud-test, to its power-off; the run lasts
# as long as the machine works, a cut-off said in the log as a failure
# (qemu-boot.sh).
boot() {
	qemu_boot phone.cloud-test "$log" "$disk" "$conf" "$disk" nographic slirp \
		bootparams="phone.cloud-test phone.cloud-staff=$(cat "$cloud/staff-token")"
	[ -z "$qemu_cut" ] || printf '\nPHONE-CLOUD: FAIL: %s\n' "$qemu_cut" >> "$log"
}
boot
stop
# The test's lines are a console file (an older image's plain lines are
# read as they are); one that cannot be read fails.
out=$(python3 "$here"/qemu-console.py text "$log" 2> "$cloud/console.wrong" | grep -a -o 'PHONE-CLOUD: .*')
echo "$out"
cat "$cloud/console.wrong"
ok=1
[ -s "$cloud/console.wrong" ] && ok=0
echo "$out" | grep -q 'script: PASS' || ok=0
echo "$out" | grep -q FAIL && ok=0
[ "$(echo "$out" | grep -c ': not started')" = 2 ] || ok=0
# The cloud's side: the app was published and downloaded, the update
# server was asked.
grep -q 'published com.example.notes 1.0\|pending_review com.example.notes 1.0' "$cloud/storesrv.log" || ok=0
grep -a -q '/latest.json' "$cloud/ota.log" || ok=0
echo "store: $(grep -c . "$cloud/storesrv.log") log lines; update server: $(grep -a -c 'latest.json' "$cloud/ota.log") requests"
# The image without the cloud services again (what the other tests boot).
bitbake phone-image > "$cloud/bitbake-restore.log" 2>&1 || { echo "the image could not be rebuilt without the cloud services"; ok=0; }
[ $ok = 1 ] && echo "PHONE-CLOUD-RESULT: PASS" || echo "PHONE-CLOUD-RESULT: FAIL"
[ $ok = 1 ]
