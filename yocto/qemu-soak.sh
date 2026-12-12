#!/bin/sh
# Run inside `kas-container shell` (make yocto-soak): boots with
# phone.soak=<rounds> and phone.soak-every=<seconds>; the image runs the
# soak (soak-boot.sh), prints its samples and report and powers off. The
# samples and the report are left in /work/build/soak-files/.
set -u
# The helper scripts next to this one (the tree is /repo, or /kario in the internal workspace).
here=$(cd "$(dirname "$0")" && pwd)
cd /work/build
log=/work/build/qemu-soak.log
rounds=${PHONE_SOAK_ROUNDS:-20}
every=${PHONE_SOAK_EVERY:-60}
echo "booting qemuarm64 for the soak run ($rounds rounds, sampled every $every s); log: $log"
timeout $((rounds * 600 + 1800)) runqemu qemuarm64 nographic slirp snapshot bootparams="phone.soak=$rounds phone.soak-every=$every" </dev/null >"$log" 2>&1
echo "qemu exited with $?"
rm -rf /work/build/soak-files
python3 "$here"/qemu-console.py files "$log" /work/build/soak-files > /dev/null
# The report is a console file (an older image's plain lines are read as
# they are, their prefixes on them).
python3 "$here"/qemu-console.py report "$log" PHONE-SOAK
