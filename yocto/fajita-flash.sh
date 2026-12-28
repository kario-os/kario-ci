#!/bin/sh
# Puts the Kario image on a OnePlus 6T in fastboot mode, and takes it off
# again (39-oneplus-6t.md).
#
#   fajita-flash.sh [options] backup [TWRP.img] copy what cannot be made again off the phone, through the build's
#                                               boot image started once, its initramfs only reading
#                                               (phone.backup=read), or through TWRP.img; nothing written,
#                                               but dtbo where ABL refuses the build beside it (asked first)
#   fajita-flash.sh [options] backup-check      the backup against the phone: this phone's, unchanged, a whole
#                                               copy of each of its own partitions (nothing written)
#   fajita-flash.sh [options] slots             the slots as ABL keeps them: current-slot, and each one's
#                                               unbootable, retry-count and successful (nothing written)
#   fajita-flash.sh [options] test              boot Kario once, writing neither boot nor the system's partitions
#   fajita-flash.sh [options] boot-with WORD... boot the build's boot image once with the words appended to its
#                                               command line, a word written -WORD dropped from it (a changed
#                                               copy; nothing written to the phone)
#   fajita-flash.sh [options] uboot-test [IMG]  boot Kario's U-Boot once (IMG, default u-boot-oneplus-fajita.img
#                                               in -d's directory), which boots the current slot's boot
#                                               partition verified (nothing written)
#   fajita-flash.sh [options] flash             write the layout's partitions (the A/B layout: one slot's), then reboot
#   fajita-flash.sh [options] --stock DIR restore   back to OxygenOS: its boot, dtbo, vbmeta, system and vendor to both slots, userdata emptied
#   fajita-flash.sh [options] restore-efs TWRP.img   write the backup's IMEI and calibration partitions back
#
#   -n, --dry-run     print what would be written and the fastboot commands, run none (no phone needed;
#                     restore checks the images and makes userdata's anyway)
#   -L, --layout L    userdata: the root file system is all of userdata (the board's default);
#                     ab: it goes into one slot's system_a or system_b, userdata holds the data, the
#                     images are phone-fajita-ab.yml's (43-phone-partitions.md; not tried on a
#                     phone). restore writes the same whatever the layout
#   --slot S          the A/B layout: the slot test and flash use, a or b (default: the one not
#                     marked successful; with both marked, the current one); never the only one marked.
#                     With a super partition flash writes both slots and makes S active (default:
#                     the current one)
#   -d, --dir DIR     the build's images (default: $WORK/build/tmp/deploy/images/oneplus-fajita,
#                     WORK defaulting to ~/yocto/fajita-work)
#   -b, --backup DIR  the phone's backup (default: ~/kario-phone-backup/oneplus-fajita-<serial>)
#   --stock DIR       restore: OxygenOS's boot.img, dtbo.img, vbmeta.img, system.img and vendor.img,
#                     all from its full package's payload.bin
#   --chunk SIZE      the most fastboot sends in one download (fastboot -S; default 64M):
#                     a bigger image goes in pieces of this size
#   -s, --serial SN   the phone, when more than one is connected
#   -y, --yes         do not ask before writing
#   --rmtfs-without-backup
#                     flash: a build whose rmtfs writes the modem's partitions, without checking that
#                     the backup holds a whole copy of each. DANGEROUS: the modem then writes over the
#                     only copy of the phone's IMEI and radio calibration (39-oneplus-6t.md §3.5)
#
# The partitions are the board file's (sku/boards/oneplus-fajita.toml, as
# tools/sku.py partitions prints them): a flash writes those whose role
# the layout gives an image (boot, root, data), erases those it empties
# (dtbo) and changes nothing else: never a partition the table keeps
# (userdata in the A/B layout), and never one that holds a phone's own data,
# the bootloader's or the firmware (NEVER), whatever the table says. Before
# it writes anything it reads the size of each partition it writes from
# the phone and refuses an image that does not fit. Every image goes in
# downloads of at most --chunk: on a 6T, the 512 MiB download of the
# userdata image failed after 471 MB (39-oneplus-6t.md §6), in pieces of
# 64 MiB it went through.
# In the A/B layout test and flash use one slot and leave the other as it
# is, its partitions and its attributes: the slot marked successful, where
# a system started last (OxygenOS, Kario in the userdata layout, an
# earlier A/B build), is the one ABL falls back to once the new build has
# spent its tries (39-oneplus-6t.md §8.2). So they use the slot not marked
# successful, the current one when both are; with neither marked, no slot
# is known to start and they refuse unless --slot names one. userdata
# stays as the other slot's system needs it (OxygenOS's /data, or the
# userdata layout's root file system): Kario's A/B initramfs mounts the
# ext4 it finds there on /var/lib, and makes one only where there is none.
# A table whose root pair is in a super partition (dynamic partitions,
# 43-phone-partitions.md §7.2): flash writes super whole, one image
# (phone-super.bbclass: the metadata and both root slots, this build in
# each), and never a logical partition by its name. super holds both
# slots' roots and its new metadata leaves nothing of the system before,
# so there flash writes both slots (both boot partitions, both dtbo
# erased), makes the current slot (or --slot's) active and gives the
# other its tries back; test writes no super. super must be exactly as big
# as the image: its metadata names the partition's size.
# test, flash and restore print the slots' state (as slots does) before
# they write anything and once they are done, boot-with before it boots.
# test, boot-with and flash refuse images that are not Kario's for this phone (the
# boot image's command line and the device tree appended to its kernel,
# the layout its command line names, the sparse format of the rest), and a
# boot image whose ramdisk is not phone-initramfs behind the archive that
# names its layout (a kernel mounting the root itself takes the last root=,
# and the 6T's bootloader appends one naming Android's system partition,
# 39-oneplus-6t.md §1), dry runs too.
# boot-with boots the boot image test and flash use once, with words
# appended to its command line (module_blacklist=, qcom_scm.download_mode=,
# kario.factory=1): a copy in a temporary directory whose header (version 0)
# holds the image's own command line and then the words, each once, in its
# command line field (bytes 64 to 575, outside what the header's id hashes),
# every other byte as in the image, which fastboot boot starts. A word
# written -WORD drops WORD from the image's command line instead (the soak
# replaces phone.gui=1 with phone.soak=140, 47-6t-checklist-part1.md §14.38), and is
# refused where the command line lacks it; the words left keep the image's
# order. No kernel parameter starts with -, so -- is no escape: it would
# drop a word -, which no command line has. It writes
# nothing to the phone, not even the slots' attributes, so it refuses where
# ABL boots a slot marked unbootable (Load Error); like test it wants the
# backup, since the system it starts uses userdata.
# uboot-test boots Kario's U-Boot for the 6T (make yocto-fajita-uboot,
# 39-oneplus-6t.md §5.1) once from RAM: ABL starts it as a boot image, and
# it verifies the current slot's boot partition against Kario's AVB key
# and boots it. It refuses an image that is not that U-Boot (the board
# name kario-u-boot in its header, no command line, a gzip kernel, the
# 6T's device tree, at most the 64 MiB of a boot partition), dry runs too;
# like boot-with it wants the backup, writes nothing to the phone, not
# even the slots' attributes, and refuses where ABL boots a slot marked
# unbootable. U-Boot goes into no partition before it has booted so.
# test, boot-with and flash refuse a phone without a backup that checks out: the
# IMEI (modemst1, modemst2, fsg, fsc, and OnePlus's copies oem_dycnvbk and
# oem_stanvbk) and the sensors' and fingerprint's
# calibration (persist) exist on this phone only, and the MSM download tool
# that unbricks it may wipe them. backup starts the build's boot image once
# from RAM: fastboot boot of a copy with phone.backup=read added to its
# command line, as boot-with makes it, whose initramfs then mounts nothing,
# brings up a USB serial port and serves reads of the partitions a backup
# takes (backup-read): the phone's own, both slots' boot and dtbo, each
# disk's GPT, each with its SHA-256, which fajita-backup.py checks the copy
# against before it asks the phone to restart into the bootloader. The
# partitions are measured (partition-size) before, and the phone must say
# the serial number fastboot gave. A boot image whose initramfs has no such
# reader is refused: it would go on to mount userdata. Where ABL does not
# start the image and stays in fastboot mode (OxygenOS's dtbo applied to the
# mainline device tree, which is why test erases them), backup erases
# dtbo_a and dtbo_b once agreed to (or -y), and boots it again; a dtbo copy that
# is not OxygenOS's table of overlays (erased) is not kept. backup TWRP.img
# runs TWRP from RAM instead. Neither writes anything else to the phone,
# and backup never replaces a backup already there.
# boot and dtbo may be missing from a backup taken by hand after the phone
# had lost them (39-oneplus-6t.md §9.1).
# flash reads the rmtfs command lines in the images it writes for the
# root (the ExecStart= lines of rmtfs's unit and drop-ins, text in the
# image's blocks). One serving the partitions by name (-P) and not
# read-only (-r) lets the modem write modemst1, modemst2, fsg, fsc and the
# rest of RMTFS, as on Android; meta-qcom's unit runs rmtfs -r, which keeps
# those writes in rmtfs's memory, so the partitions stayed as Android had
# left them. Such a build is flashed only once the backup holds a whole
# copy of each of them the phone has, as many bytes as the phone's
# partition (its checksums only say a file is unchanged since it was
# taken): the copy that a modem writing them wrongly is restored from
# (39-oneplus-6t.md §3.5). --rmtfs-without-backup skips that, and nothing
# else. backup-check checks the same of every partition of the phone's
# own, writing nothing.
# restore writes one OxygenOS package's boot, dtbo, vbmeta, system and
# vendor to both slots, each checked against its vbmeta first
# (fajita-stock.py): a slot whose boot is of another build than its system
# and vbmeta, or whose system dm-verity cannot check, starts again and
# again, and nothing from fastboot tells which slot holds which build.
# It never runs fastboot -w or format: they make the file system with the
# computer's mke2fs and fail without an Android build of it, after the
# erase (report 011), and OxygenOS does not make one on an empty userdata
# unless its fstab says formattable, which OnePlus's SDM845 one does not. So
# restore writes the empty ext4 itself (fajita-stock.py userdata, the
# computer's mke2fs with Android's settings), or only empties the start
# of userdata where the fstab says formattable, and refuses otherwise.
# test and flash erase the dtbo of the slots they boot first (dtbo_a and
# dtbo_b in the userdata layout): the bootloader would apply Android's
# device tree overlays from it to the mainline device tree and stay in
# fastboot. The bootloader names the SoC, not the phone (product
# sdm845, as on the OnePlus 6), so anything else is refused and the rest
# asked.
set -eu

LUNS="sda sdb sdc sdd sde sdf"
BOARD=oneplus-fajita
# As tools/sku.py's NEVER (tools/sku_test.py compares).
NEVER="persist persistbak modemst1 modemst2 fsg fsc oem_dycnvbk oem_stanvbk devinfo cdt ddr \
xbl xbl_config abl tz hyp aop devcfg keymaster cmnlib cmnlib64 qupfw storsec modem dsp bluetooth \
prodnv miscdata l_fixnv1 l_fixnv2 l_runtimenv1 l_runtimenv2 l_modem l_ldsp l_gdsp pm_sys \
uboot sml trustos teecfg wcnmodem \
nvram nvdata nvcfg protect1 protect2 proinfo seccfg preloader lk md1img"
# The partitions rmtfs 1.3 serves the modem by name (its storage.c).
RMTFS="modemst1 modemst2 fsc fsg study tunning oem_stanvbk oem_dycnvbk"
here=$(dirname "$0")

dry=0 yes=0 serial='' dir='' backup='' stock='' layout='' chunk=64M pick='' SKIP='' unbacked=0
usage() {
	awk 'NR > 1 && !/^#/ { exit } NR > 1 { sub(/^# ?/, ""); print }' "$0" >&2
	exit 2
}
die() {
	echo "fajita-flash: $*" >&2
	exit 1
}
while [ $# -gt 0 ]; do
	case $1 in
	-n | --dry-run) dry=1 ;;
	-y | --yes) yes=1 ;;
	-L | --layout) [ $# -ge 2 ] || usage; layout=$2; shift ;;
	-d | --dir) [ $# -ge 2 ] || usage; dir=$2; shift ;;
	-b | --backup) [ $# -ge 2 ] || usage; backup=$2; shift ;;
	--stock) [ $# -ge 2 ] || usage; stock=$2; shift ;;
	--chunk) [ $# -ge 2 ] || usage; chunk=$2; shift ;;
	--slot) [ $# -ge 2 ] || usage; pick=$2; shift ;;
	-s | --serial) [ $# -ge 2 ] || usage; serial=$2; shift ;;
	--rmtfs-without-backup) unbacked=1 ;;
	-h | --help) usage ;;
	-*) usage ;;
	*) break ;;
	esac
	shift
done
[ $# -ge 1 ] || usage
cmd=$1
twrp='' words='' uimg=''
case $cmd in
test | flash | restore | slots | backup-check) [ $# -eq 1 ] || usage ;;
backup) [ $# -le 2 ] || usage; twrp=${2:-} ;;
restore-efs) [ $# -eq 2 ] || usage; twrp=$2 ;;
uboot-test) [ $# -le 2 ] || usage; uimg=${2:-} ;;
boot-with)
	[ $# -ge 2 ] || usage
	shift
	for w in "$@"; do
		if [ -z "$w" ] || [ "$(printf '%s' "$w" | LC_ALL=C tr -d '!#-~' | wc -c | tr -d ' ')" != 0 ]; then
			die "boot-with takes kernel command line words (printable ASCII, no space or quote), not '$w'"
		fi
		[ "$w" != - ] || die "boot-with drops a word written -WORD, and '-' names none"
		case " $words " in
		*" $w "*) die "boot-with names $w twice" ;;
		esac
		words="$words${words:+ }$w"
	done
	;;
*) usage ;;
esac
case $layout in
'' | userdata | ab) ;;
*) die "--layout is userdata or ab, not '$layout'" ;;
esac
case $pick in
'' | a | b) ;;
*) die "--slot is a or b, not '$pick'" ;;
esac
if [ -n "$pick" ] && [ "$cmd" != test ] && [ "$cmd" != flash ]; then
	die "--slot is for test and flash in the A/B layout"
fi
[ "$unbacked" = 0 ] || [ "$cmd" = flash ] || die "--rmtfs-without-backup is for flash"
case $chunk in
'' | [!1-9]* | *[!0-9KMG]* | *[KMG]?*) die "--chunk is a size such as 64M (bytes, or K, M or G), not '$chunk'" ;;
esac

dir=${dir:-${WORK:-$HOME/yocto/fajita-work}/build/tmp/deploy/images/oneplus-fajita}

# image <name>: the build's file a partition table row writes.
image() {
	case $1 in
	boot) echo "$dir/boot-oneplus-fajita.img" ;;
	rootfs) echo "$dir/phone-image-oneplus-fajita.rootfs.ext4.sparse" ;;
	abboot) echo "$dir/phone-image-oneplus-fajita.rootfs.abboot" ;;
	slot) echo "$dir/phone-image-oneplus-fajita.rootfs.ext4.verity.sparse" ;;
	super) echo "$dir/phone-image-oneplus-fajita.rootfs.super.sparse" ;;
	*) die "the partition table names an image '$1' this script does not know" ;;
	esac
}

# The board's partitions in a layout, a line each: name, role, action,
# image (tools/sku.py partitions; PHONE_PARTITIONS names a file with such
# a table instead).
load_table() {
	if [ -n "${PHONE_PARTITIONS:-}" ]; then
		TABLE=$(cat "$PHONE_PARTITIONS")
	else
		command -v python3 > /dev/null || die "no python3 (tools/sku.py reads the board's partitions)"
		python3 -c 'import tomllib' 2> /dev/null ||
			die "python3 is $(python3 -c 'import platform; print(platform.python_version())'): tools/sku.py, which reads the board's partitions, needs 3.11 or later (tomllib)"
		TABLE=$(python3 "$here/../tools/sku.py" partitions "$BOARD" ${layout:+"$layout"}) ||
			die "tools/sku.py gives no partitions of $BOARD${layout:+ for the $layout layout}"
	fi
	have=$(printf '%s\n' "$TABLE" | sed -n 's/^# .*: layout \([a-z]*\),.*/\1/p')
	[ -z "$layout" ] || [ "$have" = "$layout" ] || die "the partition table is the ${have:-unnamed} layout's, not $layout's"
	layout=$have
	case $layout in
	userdata | ab) ;;
	*) die "the partition table names no layout this script knows ('$layout')" ;;
	esac
	SUPER=$(rows write super)
	case $SUPER in
	*' '*) die "the partition table has more than one super partition to write ($SUPER)" ;;
	esac
	EFS=$(rows efs)
	WRITES=$(rows write)
	ERASES=$(rows erase)
	ALLOWED="$WRITES $ERASES"
	PARTS="$EFS $(rows write boot) $(rows erase dtbo)"
	for p in $ALLOWED; do
		if never "$p"; then
			die "refusing: the partition table lets a flash change $p, which holds what no flash may write (a phone's own data, the bootloader's or the firmware)"
		fi
	done
	[ -n "$(rows write boot)" ] || die "the partition table has no boot partition to write"
	[ -n "$EFS" ] || die "the partition table names none of the phone's own partitions (role efs): nothing to back up"
}

# rows <action> [role]: the names of the table's partitions with that
# action (and role), but those of SKIP (the other slot's, one_slot).
rows() {
	printf '%s\n' "$TABLE" | awk -v a="$1" -v r="${2:-}" -v k=" $SKIP " '!/^#/ && NF == 4 && $3 == a && (r == "" || $2 == r) && !index(k, " " $1 " ") { printf "%s%s", s, $1; s = " " }'
}

# image_of <name>: the file the table writes into a partition.
image_of() {
	image "$(printf '%s\n' "$TABLE" | awk -v n="$1" '!/^#/ && $1 == n { print $4 }')"
}

# never <name>: whether it is one of NEVER, with or without a slot suffix.
never() {
	n=$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')
	case $n in
	*_a | *_b) b=${n%_?} ;;
	*) b=$n ;;
	esac
	case " $NEVER " in
	*" $n "* | *" $b "*) return 0 ;;
	esac
	return 1
}

# guard <flash|erase> <partition>: refuses what this layout does not write.
guard() {
	if never "$2"; then
		die "refusing to $1 $2: it holds what no flash may write (a phone's own data, the bootloader's or the firmware)"
	fi
	case " $ALLOWED " in
	*" $2 "*) ;;
	*) die "refusing to $1 $2: the board's partition table does not let the $layout layout change it" ;;
	esac
}

fb() {
	case $1 in
	flash | erase) guard "$1" "$2" ;;
	-S) guard "$3" "$4" ;;
	-w | format | format:*) die "refusing fastboot $1: it makes userdata's file system with the computer's mke2fs (39-oneplus-6t.md §9)" ;;
	esac
	if [ -n "$serial" ]; then
		set -- -s "$serial" "$@"
	fi
	if [ "$dry" = 1 ]; then
		echo "fastboot $*"
	else
		fastboot "$@"
	fi
}

ad() {
	if [ -n "$serial" ]; then
		set -- -s "$serial" "$@"
	fi
	adb "$@"
}

getvar() {
	fb getvar "$1" 2>&1 | sed -n "s/^$1: *//p" | head -n 1
}

need() {
	[ -f "$1" ] || die "no $1 (built? -d names another directory)"
}

sparse() {
	[ "$(head -c 4 "$1" | od -An -tx1 | tr -d ' \n')" = 3aff26ed ]
}

# size <file>: the bytes an image writes: an Android sparse image's
# unpacked size (block size times blocks, at bytes 12 and 16).
size() {
	if sparse "$1"; then
		f=$1
		# shellcheck disable=SC2046
		set -- $(od -An -tu4 -j12 -N8 "$1")
		[ $# = 2 ] || die "$f is a truncated sparse image"
		echo $(($1 * $2))
	else
		wc -c < "$1" | tr -d ' '
	fi
}

# part_size <name>: the partition's bytes as the bootloader reports them
# (fastboot getvar partition-size:<name>, in hex), or nothing.
part_size() {
	v=$(getvar "partition-size:$1")
	case $v in
	0x* | 0X*) printf '%d\n' "$v" ;;
	esac
}

# fits <partition> <file> [exact]: the phone has the partition and the
# image fits it (exact: fills it, as a super image whose metadata names
# the partition's size); in a dry run what would be checked.
fits() {
	want=$(size "$2")
	if [ "$dry" = 1 ] && [ -n "${3:-}" ]; then
		echo "# write $1: ${2##*/}, $want bytes (partition-size:$1 must be exactly that: the image's metadata names the partition's size)"
		return 0
	elif [ "$dry" = 1 ]; then
		echo "# write $1: ${2##*/}, $want bytes (partition-size:$1 must be at least that)"
		return 0
	fi
	got=$(part_size "$1")
	[ -n "$got" ] || die "the phone reports no partition $1 (fastboot getvar partition-size:$1): nothing written"
	[ "$got" -ge "$want" ] || die "$1 is $got bytes, ${2##*/} needs $want: nothing written"
	if [ -n "${3:-}" ] && [ "$got" != "$want" ]; then
		die "$1 is $got bytes, and ${2##*/} was made for one of $want (its metadata names the size: the board file's is not this phone's): nothing written"
	fi
	echo "fajita-flash: $1: $got bytes, ${2##*/} $want"
}

# exists <partition>: the phone has it (what is erased).
exists() {
	if [ "$dry" = 1 ]; then
		echo "# erase $1"
		return 0
	fi
	[ -n "$(part_size "$1")" ] || die "the phone reports no partition $1 (fastboot getvar partition-size:$1): nothing written"
}

confirm() {
	[ "$yes" = 1 ] && return 0
	printf 'This must be a OnePlus 6T (the bootloader cannot tell it from a 6). %s. Type yes: ' "$1"
	read -r answer
	[ "$answer" = yes ] || { echo "fajita-flash: nothing done"; exit 1; }
}

# A boot image that is not OxygenOS's: Kario's (phone.gui=) or one from
# postmarketOS or Nura (pmos_ in its command line).
foreign_boot() {
	head -c 4096 "$1" | grep -a -q -e 'phone\.gui=' -e 'pmos_'
}

# u32 <file> <offset>: the little-endian 32-bit number there.
u32() {
	od -An -tu4 -j"$2" -N4 "$1" | tr -d ' '
}

# ramdisk_of <boot image>: where its ramdisk starts and how big it is
# (header version 0: its size at byte 16, the page size at 36; it starts
# on the page after the kernel's): rd_at, rd_size.
ramdisk_of() {
	page=$(u32 "$1" 36)
	[ "${page:-0}" -gt 0 ] || die "$1 has no page size in its header"
	rd_at=$((page + ($(u32 "$1" 8) + page - 1) / page * page))
	rd_size=$(u32 "$1" 16)
}

# initramfs <boot image>: whether its ramdisk has a gzip-compressed
# initramfs behind the small uncompressed archive that phone-bootimg and
# phone-abboot put first (cpio pads it to 512 bytes); rd_head is that
# archive's size.
initramfs() {
	ramdisk_of "$1"
	rd_head=512
	while [ "$rd_head" -lt "$rd_size" ] && [ "$rd_head" -le 65536 ]; do
		[ "$(od -An -tx1 -j$((rd_at + rd_head)) -N3 "$1" | tr -d ' \n')" = 1f8b08 ] && return 0
		rd_head=$((rd_head + 512))
	done
	return 1
}

# ramdisk_head <boot image>: the small archive before the initramfs.
ramdisk_head() {
	tail -c +$((rd_at + 1)) "$1" | head -c "$rd_head"
}

# The images in -d are Kario's for the 6T and the layout: the build appends
# the machine's device tree to the kernel (phone-bootimg, phone-abboot),
# whose compatible names the phone (the 6's says oneplus,enchilada), and
# puts phone.gui= in the command line (Nura's says pmos_), and the A/B
# layout's phone.layout=ab; the ramdisk is phone-initramfs behind an
# archive naming the userdata layout (/etc/phone/layout) or holding the
# A/B layout's root descriptor; what goes to the other partitions is an
# Android sparse image.
board_images() {
	head -c 4096 "$bimg" | grep -a -q 'phone\.gui=' ||
		die "$bimg is not Kario's boot image (no phone.gui= in its command line): -d names another system's images"
	if ! grep -a -q -F 'oneplus,fajita' "$bimg"; then
		found=$(grep -a -o -E 'oneplus,[a-z0-9]+' "$bimg" | head -n 1)
		die "$bimg is not the OnePlus 6T's: its device tree says ${found:-no oneplus,...}, not oneplus,fajita (-d names another board's build)"
	fi
	if head -c 4096 "$bimg" | grep -a -q 'phone\.layout=ab'; then
		[ "$layout" = ab ] || die "$bimg is the A/B layout's boot image: --layout ab"
	elif [ "$layout" = ab ]; then
		die "$bimg is not the A/B layout's boot image (no phone.layout=ab in its command line): built with phone-fajita-ab.yml?"
	fi
	initramfs "$bimg" ||
		die "$bimg has no initramfs (its ramdisk is $rd_size bytes): its kernel would mount the root= the bootloader appends, Android's system partition (39-oneplus-6t.md §1); built from a tree before 2026-11-24?"
	if [ "$layout" = ab ]; then
		ramdisk_head "$bimg" | grep -a -q -F 'etc/phone/rootfs.verity' ||
			die "$bimg's ramdisk holds no verity descriptor of the root (etc/phone/rootfs.verity): -d names another build's images"
	else
		ramdisk_head "$bimg" | grep -a -q -F 'layout=userdata' ||
			die "$bimg's ramdisk does not name the userdata layout (etc/phone/layout): -d names another build's images"
	fi
	[ "$cmd" = flash ] || return 0
	for p in $WRITES; do
		f=$(image_of "$p")
		[ "$f" = "$bimg" ] || sparse "$f" || die "$f is not an Android sparse image (phone-sparse makes it)"
	done
}

# Whether $backup is this phone's, holds its own partitions (EFS: the IMEI,
# the calibration), and is unchanged since it was taken. boot and dtbo may
# be missing: a phone may have lost them before it was backed up (Nura's
# boot in boot_a, dtbo erased, 39-oneplus-6t.md §9.1); restore takes
# OxygenOS's from its package, and a slot's boot in the backup only tells
# which build that slot ran. why: what does not check out.
backup_ok() {
	why=''
	if [ ! -f "$backup/phone.txt" ] || [ ! -f "$backup/SHA256SUMS" ]; then
		why="no phone.txt and SHA256SUMS there"
		return 1
	fi
	if ! grep -qx "serial=$serial" "$backup/phone.txt"; then
		why="its phone.txt names another phone"
		return 1
	fi
	lacks=''
	for p in $EFS; do
		in_backup "$p" || lacks="$lacks${lacks:+, }$p.img"
	done
	if [ -n "$lacks" ]; then
		why="it has no $lacks"
		return 1
	fi
	if ! (cd "$backup" && sha256sum -c --quiet SHA256SUMS) >/dev/null 2>&1; then
		why="a file is missing or differs from SHA256SUMS"
		return 1
	fi
}

in_backup() {
	grep -q "  $1\.img\$" "$backup/SHA256SUMS"
}

# rmtfs_rw <image>: an ExecStart= line in a root file system image (sparse
# or not) running rmtfs on the partitions by name (-P) and not read-only
# (-r), as rmtfs's getopt reads its options (-o and -S take an argument);
# with none, the first line running rmtfs there, after "ro ". The text of a
# unit lies whole in one of the file system's blocks.
rmtfs_rw() {
	LC_ALL=C grep -a -o -E 'ExecStart=[!-~]*rmtfs( [ -~]*)?([^ -~]|$)' "$1" | LC_ALL=C tr -c ' -~\n' '\n' | awk '
		$1 !~ /^ExecStart=([-@:+!]*|[!-~]*\/)rmtfs$/ { next }
		{
			rw = ro = 0
			for (i = 2; i <= NF; i++) {
				if ($i !~ /^-[^-]/)
					continue
				for (j = 2; j <= length($i); j++) {
					c = substr($i, j, 1)
					if (c == "o" || c == "S") {
						if (j == length($i))
							i++
						break
					}
					if (c == "P")
						rw = 1
					else if (c == "r")
						ro = 1
				}
			}
			if (rw && !ro) {
				print
				found = 1
				exit
			}
			if (first == "")
				first = $0
		}
		END { if (!found && first != "") print "ro " first }'
}

# efs_whole [rmtfs]: each partition of the phone's own (EFS) and, given
# rmtfs, each the phone has of those rmtfs serves the modem, is in the
# backup as a whole copy: as many bytes as the phone's partition. WHOLE:
# those checked.
efs_whole() {
	WHOLE=''
	for p in $EFS ${1:+$RMTFS}; do
		case " $WHOLE " in
		*" $p "*) continue ;;
		esac
		got=$(part_size "$p")
		if [ -z "$got" ]; then
			case " $EFS " in
			*" $p "*) die "the phone reports no partition $p (fastboot getvar partition-size:$p), one of its own the board file names, so its copy cannot be checked whole: nothing written" ;;
			esac
			continue
		fi
		in_backup "$p" ||
			die "the phone has $p, which rmtfs serves the modem (writable, the modem writes it), and the backup in $backup has no $p.img: take a fresh backup first (39-oneplus-6t.md §3.5); nothing written"
		have=$(wc -c < "$backup/$p.img" | tr -d ' ')
		[ "$have" = "$got" ] ||
			die "$backup/$p.img is $have bytes and the phone's $p $got: not a whole copy; take a fresh backup (39-oneplus-6t.md §3.5); nothing written"
		WHOLE="$WHOLE${WHOLE:+ }$p"
	done
}

# stock_image <boot|dtbo> <file>: OxygenOS's: an Android boot image that
# is neither Kario's nor Nura's, or Android's table of device tree overlays
# (magic d7b7ab1e). A copy of a partition the phone had already lost
# (erased, or Nura's boot) is neither.
stock_image() {
	[ -s "$2" ] || return 1
	case $1 in
	boot) [ "$(head -c 8 "$2")" = "ANDROID!" ] && ! foreign_boot "$2" ;;
	dtbo) [ "$(head -c 4 "$2" | od -An -tx1 | tr -d ' \n')" = d7b7ab1e ] ;;
	esac
}

# The phone in fastboot mode: an SDM845, unlocked; its serial number.
fastboot_phone() {
	command -v fastboot >/dev/null || die "no fastboot on PATH"
	[ -n "$(fb devices)" ] || die "no phone in fastboot mode (power and volume up held; fastboot devices)"
	product=$(getvar product)
	[ "$product" = sdm845 ] || die "the phone says product '$product', a OnePlus 6T says sdm845: refusing"
	case $(getvar unlocked) in
	yes) ;;
	no) die "the bootloader is locked (fastboot oem unlock, which wipes the phone)" ;;
	*) echo "fajita-flash: the bootloader does not say whether it is unlocked (fastboot oem device-info does)" >&2 ;;
	esac
	sn=$(getvar serialno)
	[ -n "$sn" ] || die "the phone gives no serial number (fastboot getvar serialno)"
	[ -z "$serial" ] || [ "$serial" = "$sn" ] || die "the phone says serial $sn, -s says $serial"
	serial=$sn
	slot=$(getvar current-slot)
	backup=${backup:-$HOME/kario-phone-backup/oneplus-fajita-$serial}
	echo "fajita-flash: SDM845 phone $serial, unlocked, booting slot ${slot:-?}"
}

# attr <name> <slot>: ABL's slot-<name>:<slot> (yes or no, a count), or ?.
attr() {
	v=$(getvar "slot-$1:$2")
	echo "${v:-?}"
}

# good <slot>: a system started from the slot and marked it successful,
# and ABL has not given it up since.
good() {
	[ "$(attr successful "$1")" = yes ] && [ "$(attr unbootable "$1")" != yes ]
}

# slots_state [when]: the slots as ABL keeps them in the GPT (39-oneplus-6t.md
# §8.2): the one it boots, and each one's unbootable (given up: its tries
# spent before a system marked it), retry-count (the tries left) and
# successful (marked by the system that started from it; ABL counts no
# tries then).
slots_state() {
	if [ "$dry" = 1 ]; then
		echo "# slots${1:+ $1}: fastboot getvar current-slot, then slot-unbootable, slot-retry-count and slot-successful of a and of b"
		return 0
	fi
	echo "fajita-flash: slots${1:+ $1}: current-slot $(getvar current-slot)"
	for s in a b; do
		echo "fajita-flash:   slot $s: unbootable $(attr unbootable "$s"), retry-count $(attr retry-count "$s"), successful $(attr successful "$s")"
	done
	if [ "$(attr unbootable a)" = yes ] && [ "$(attr unbootable b)" = yes ]; then
		echo "fajita-flash: both slots are unbootable: ABL starts neither, and refuses even fastboot boot (Load Error)," \
			"until fastboot --set-active=b, then --set-active=a gives both their tries back, a active (39-oneplus-6t.md §8.2)"
	fi
}

# one_slot: the slot test and flash use (target) and the other one. In the
# A/B layout the other slot's partitions are dropped from what they change
# (SKIP), and other_good says whether it is one a system marked successful,
# the one ABL falls back to.
one_slot() {
	target=${slot:-a}
	other_good=0
	if [ "$layout" != ab ]; then
		[ -z "$pick" ] || die "--slot is for the A/B layout (--layout ab): the userdata layout writes both boot slots"
		if [ "$target" = a ]; then other=b; else other=a; fi
		return 0
	fi
	if [ "$cmd" = flash ] && [ -n "$SUPER" ]; then
		target=${pick:-$target}
		if [ "$target" = a ]; then other=b; else other=a; fi
		say=fajita-flash:
		[ "$dry" = 0 ] || say='#'
		echo "$say $SUPER holds both slots' roots ($(rows logical)) and is written whole: both slots get this build" \
			"($WRITES), nothing of the system before stays to fall back to; slot $target is made active, slot $other gets its tries back"
		return 0
	fi
	if [ "$dry" = 1 ]; then
		target=${pick:-b}
		other_good=1
	else
		ga=0 gb=0
		good a && ga=1
		good b && gb=1
		if [ -n "$pick" ]; then
			target=$pick
		elif [ $ga = 1 ] && [ $gb = 1 ]; then
			target=${slot:-a}
		elif [ $ga = 1 ]; then
			target=b
		elif [ $gb = 1 ]; then
			target=a
		else
			die "refusing: neither slot is marked successful (above), so neither is known to start and ABL would have no slot to fall back to (39-oneplus-6t.md §8.2). Start a system once that marks its slot (OxygenOS, or Kario in the userdata layout), or name the slot to use with --slot a|b; nothing written"
		fi
		if [ "$target" = a ]; then other_good=$gb; else other_good=$ga; fi
	fi
	if [ "$target" = a ]; then other=b; else other=a; fi
	if [ "$dry" = 1 ]; then
		echo "# the slot used: $target, slot $other taken for one marked successful (on the phone: the slot not marked successful, the current one when both are)"
	fi
	if [ "$dry" = 0 ] && [ "$other_good" = 0 ]; then
		if good "$target"; then
			die "refusing: slot $target is the only slot marked successful, the one ABL falls back to: --slot $other, or no --slot; nothing written"
		fi
		echo "fajita-flash: slot $other is not marked successful either (--slot $target): if slot $target does not start, ABL may find no slot that does (39-oneplus-6t.md §8.2)" >&2
	fi
	SKIP=''
	for p in $(printf '%s\n' "$TABLE" | awk '!/^#/ && NF == 4 && ($3 == "write" || $3 == "erase") { print $1 }'); do
		case $p in
		*_"$other") SKIP="$SKIP${SKIP:+ }$p" ;;
		esac
	done
	WRITES=$(rows write)
	ERASES=$(rows erase)
	ALLOWED="$WRITES $ERASES"
	say=fajita-flash:
	[ "$dry" = 0 ] || say='#'
	if [ "$other_good" = 1 ]; then
		echo "$say slot $target gets this build; slot $other, marked successful, stays as it is ($SKIP), and userdata with it: ABL falls back to it once slot $target has spent its tries"
	else
		echo "$say slot $target gets this build; slot $other stays as it is ($SKIP), and userdata with it, and gets its tries back"
	fi
}

# TWRP from RAM, then its adb; the device paths of the partitions.
twrp_up() {
	[ -f "$twrp" ] || die "no $twrp (TWRP for the OnePlus 6T, fajita)"
	[ "$(head -c 8 "$twrp")" = "ANDROID!" ] || die "$twrp is not an Android boot image"
	command -v adb >/dev/null || die "no adb on PATH"
	fb boot "$twrp"
	echo "fajita-flash: waiting for TWRP's adb (2 minutes at most)"
	timeout 120 adb -s "$serial" wait-for-recovery || die "TWRP did not come up (adb devices); the phone is unchanged"
	# shellcheck disable=SC2016 # the phone's shell expands $d
	byname=$(ad shell 'for d in /dev/block/bootdevice/by-name /dev/block/by-name; do if [ -e $d/persist ]; then echo $d; break; fi; done' | tr -d '\r')
	[ -n "$byname" ] || die "TWRP shows no partition named persist"
}

remote_sum() {
	ad shell "sha256sum $1" | tr -d '\r' | awk '{ print $1 }'
}

# backup_there: the phone's backup already taken ends backup here, one
# that does not check out with a refusal.
backup_there() {
	[ -e "$backup/SHA256SUMS" ] || return 0
	if backup_ok; then
		echo "fajita-flash: $backup already holds this phone's backup; nothing done (it is never replaced)"
		exit 0
	fi
	die "$backup holds a backup that does not check out ($why): move it away first"
}

# backup_files <dir>: phone.txt (the phone, the slot ABL boots, when,
# whether boot_a was OxygenOS's) and SHA256SUMS of the copies in dir.
backup_files() {
	stock_boot=yes
	foreign_boot "$1/boot_a.img" && stock_boot=no
	{
		echo "serial=$serial"
		echo "slot=${slot:-}"
		echo "taken=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
		echo "stock-boot=$stock_boot"
	} >"$1/phone.txt"
	(cd "$1" && sha256sum ./*.img ./*.bin | sed 's,  \./,  ,' >SHA256SUMS)
}

do_backup() {
	fastboot_phone
	backup_there
	twrp_up
	mkdir -p "$backup"
	for p in $PARTS; do
		ad exec-out "dd if=$byname/$p bs=4096 2>/dev/null" >"$backup/$p.img"
		want=$(remote_sum "$byname/$p")
		got=$(sha256sum "$backup/$p.img" | awk '{ print $1 }')
		if [ -z "$want" ] || [ "$want" != "$got" ]; then
			die "$p: the copy differs from the phone ($got, the phone $want)"
		fi
		echo "fajita-flash: $p $(wc -c <"$backup/$p.img") bytes"
	done
	for l in $LUNS; do
		ad exec-out "dd if=/dev/block/$l bs=4096 count=6 2>/dev/null" >"$backup/gpt-$l.bin"
	done
	backup_files "$backup"
	ad reboot bootloader
	echo "fajita-flash: backup in $backup; copy it to another disk too: it is this phone's only copy of its IMEI and calibration"
}

# in_fastboot: the phone is in fastboot mode.
in_fastboot() {
	fb devices 2>/dev/null | grep -q "^${serial}[[:space:]]"
}

# backup_port <seconds>: the USB serial port of the phone in backup mode
# (backup-read's gadget, Kario backup, as udev names it; PHONE_SERIAL_BY_ID
# stands for /dev/serial/by-id in the tests), this serial number's first;
# port=fastboot where the phone is in fastboot mode again after 5 s: ABL
# did not start the image; nothing after the seconds.
backup_port() {
	by_id=${PHONE_SERIAL_BY_ID:-/dev/serial/by-id}
	port='' i=0
	while [ $i -lt "$1" ]; do
		for f in "$by_id/usb-Kario_Kario_backup_$serial-if00" "$by_id"/usb-Kario_Kario_backup*-if00; do
			[ -e "$f" ] && port=$f && return 0
		done
		if [ $i -ge 5 ] && in_fastboot; then
			port=fastboot
			return 0
		fi
		sleep 1
		i=$((i + 1))
	done
}

# backup without TWRP: the build's boot image once from RAM with
# phone.backup=read (backup-read in its initramfs), the copies by
# fajita-backup.py into a temporary directory, moved into the backup's
# once all are there and checked out. PHONE_BACKUP_WAIT: the seconds the
# port, and fastboot mode after, are waited for (90).
do_self_backup() {
	fastboot_phone
	backup_there
	secs=${PHONE_BACKUP_WAIT:-90}
	case $secs in
	'' | *[!0-9]*) die "PHONE_BACKUP_WAIT is seconds, not '$secs'" ;;
	esac
	bimg=$(image_of "$(rows write boot | cut -d ' ' -f 1)")
	need "$bimg"
	[ "$(head -c 8 "$bimg")" = "ANDROID!" ] || die "$bimg is not an Android boot image"
	board_images
	tail -c +$((rd_at + rd_head + 1)) "$bimg" | head -c $((rd_size - rd_head)) | gzip -dc 2>/dev/null |
		grep -a -q -F 'usr/lib/phone/backup-read' ||
		die "$bimg's initramfs has no backup reader (usr/lib/phone/backup-read: built before 2026-12-16?), so it would not take phone.backup=read and would mount userdata: build it again, or fajita-flash.sh backup TWRP.img; nothing booted"
	command -v python3 >/dev/null || die "no python3 (fajita-backup.py copies the partitions)"
	want=''
	for p in $PARTS; do
		got=$(part_size "$p")
		if [ -z "$got" ]; then
			case " $EFS " in
			*" $p "*) die "the phone reports no partition $p (fastboot getvar partition-size:$p), one of its own the board file names: not a OnePlus 6T? nothing booted" ;;
			esac
			echo "fajita-flash: the phone reports no partition $p: not copied" >&2
			continue
		fi
		want="$want $p=$got"
	done
	for l in $LUNS; do
		want="$want gpt-$l=24576"
	done
	if [ "$(attr unbootable "$slot")" = yes ]; then
		die "slot $slot, the one ABL boots, is marked unbootable, so ABL refuses fastboot boot (Load Error): fastboot --set-active=$slot gives it its tries back, changing only the slots' attributes (39-oneplus-6t.md §8.2), then backup again; nothing booted"
	fi
	words=phone.backup=read
	boot_copy
	erased=0
	while :; do
		echo "fajita-flash: booting ${bimg##*/} once with phone.backup=read: its initramfs mounts nothing and only reads (nothing written to the phone)"
		fb boot "$out"
		echo "fajita-flash: waiting for the phone's backup port (Kario backup, ${secs} s at most)"
		backup_port "$secs"
		case $port in
		fastboot)
			[ "$erased" = 0 ] ||
				die "the phone is in fastboot mode again: ABL did not start ${bimg##*/} with dtbo_a and dtbo_b erased either; nothing copied"
			echo "fajita-flash: the phone is in fastboot mode again: ABL did not start ${bimg##*/}. With OxygenOS's dtbo in dtbo_a and dtbo_b it applies those device tree overlays to Kario's mainline device tree and stays in fastboot (39-oneplus-6t.md §5)" >&2
			confirm "erase dtbo_a and dtbo_b, OxygenOS's device tree overlays (they are in its full package, and OxygenOS starts again once restore writes them back; test and flash erase them anyway), then boot ${bimg##*/} again for the backup, which then holds no dtbo"
			for p in $(rows erase dtbo); do
				exists "$p"
			done
			for p in $(rows erase dtbo); do
				fb erase "$p"
				kept=''
				for w in $want; do
					case $w in
					"$p="*) ;;
					*) kept="$kept $w" ;;
					esac
				done
				want=$kept
			done
			erased=1
			;;
		'')
			die "no backup port within $secs s, and the phone is not in fastboot mode: hold Volume up and Power until it is. If the screen stayed on the bootloader's warning, ABL did not start ${bimg##*/} (OxygenOS's dtbo, 39-oneplus-6t.md §5): fastboot erase dtbo_a, fastboot erase dtbo_b, then backup again; if it showed Kario's kernel messages, 39-oneplus-6t.md §3.5; nothing copied"
			;;
		*) break ;;
		esac
	done
	echo "fajita-flash: copying through $port"
	mkdir "$tmp/backup"
	# shellcheck disable=SC2086 # NAME=BYTES words
	python3 "$here/fajita-backup.py" "$port" "$serial" "$tmp/backup" $want ||
		die "the backup is not complete (above): nothing kept in $backup"
	for p in $(rows erase dtbo); do
		if [ -f "$tmp/backup/$p.img" ] && ! stock_image dtbo "$tmp/backup/$p.img"; then
			rm "$tmp/backup/$p.img"
			echo "fajita-flash: $p holds no table of device tree overlays (erased before?): its copy is not kept (39-oneplus-6t.md §9.1)" >&2
		fi
	done
	backup_files "$tmp/backup"
	mkdir -p "$backup"
	for f in "$tmp/backup"/*; do
		[ "${f##*/}" = SHA256SUMS ] || mv "$f" "$backup/"
	done
	mv "$tmp/backup/SHA256SUMS" "$backup/"
	i=0
	until in_fastboot; do
		if [ $i -ge "$secs" ]; then
			echo "fajita-flash: the phone is not in fastboot mode $secs s after the backup: hold Volume up and Power until it is" >&2
			break
		fi
		sleep 1
		i=$((i + 1))
	done
	echo "fajita-flash: backup in $backup; copy it to another disk too: it is this phone's only copy of its IMEI and calibration"
}

need_backup() {
	backup_ok || die "no backup of phone $serial that checks out in $backup ($why): run fajita-flash.sh backup first, or take it by hand (39-oneplus-6t.md §3.5, §9.1)"
	taken=$(sed -n 's/^taken=//p' "$backup/phone.txt" | head -n 1)
	echo "fajita-flash: backup of $serial in $backup checks out${taken:+ (taken $taken)}"
	for p in $PARTS; do
		in_backup "$p" ||
			echo "fajita-flash: the backup has no $p.img (the phone had lost it before, 39-oneplus-6t.md §9.1)" >&2
	done
}

# What restore writes to each slot, from --stock DIR's <name>.img: vbmeta
# first and system last, the slot one build only once all are written.
RESTORE="vbmeta boot dtbo vendor system"
# The size of the trial userdata image a dry run makes (no phone to ask).
TRIAL=67108864

do_restore() {
	[ -n "$stock" ] || die "restore wants --stock DIR with OxygenOS's boot.img, dtbo.img, vbmeta.img, system.img and vendor.img, all from its full package's payload.bin (39-oneplus-6t.md §15.2): the backup holds no system or vendor, and a slot booting its boot with another build's system starts again and again; nothing written"
	for p in $RESTORE; do
		[ -f "$stock/$p.img" ] || die "--stock $stock has no $p.img (payload-dumper-go -p boot,dtbo,vbmeta,system,vendor payload.bin, 39-oneplus-6t.md §15.2); nothing written"
	done
	stock_image boot "$stock/boot.img" || die "$stock/boot.img is not OxygenOS's boot image (Kario's or Nura's, or none); nothing written"
	stock_image dtbo "$stock/dtbo.img" || die "$stock/dtbo.img is not a device tree overlay image (dtbo.img from OxygenOS's payload.bin); nothing written"
	command -v python3 > /dev/null || die "no python3 (fajita-stock.py checks the images); nothing written"
	if [ "$dry" = 1 ]; then
		slot=a
		echo "# dry run of restore: the checks would read product, unlocked, serialno and current-slot (a here), the phone's backup, the slots' state and the size of each partition below"
	else
		fastboot_phone
	fi
	load_table
	ALLOWED=userdata
	for s in a b; do
		for p in $RESTORE; do
			ALLOWED="$ALLOWED ${p}_$s"
		done
	done
	for p in $ALLOWED; do
		never "$p" && die "refusing: restore would write $p, which holds what no flash may write"
		printf '%s\n' "$TABLE" | awk -v n="$p" '!/^#/ && $1 == n { f = 1 } END { exit !f }' ||
			die "the board's partition table has no $p, which restore writes"
	done
	[ "$dry" = 1 ] || need_backup
	# A slot's boot in the backup tells which build the slot ran, and so
	# which firmware it holds (no flash writes firmware).
	seen=''
	if [ -n "$backup" ] && [ -f "$backup/SHA256SUMS" ]; then
		for s in a b; do
			if in_backup "boot_$s" && stock_image boot "$backup/boot_$s.img"; then
				seen="$seen $s=$backup/boot_$s.img"
			fi
		done
	fi
	echo "fajita-flash: checking that $stock's images are one OxygenOS build (system's and vendor's hash trees are made again: a minute or so)"
	# shellcheck disable=SC2086 # seen is SLOT=FILE words
	found=$(python3 "$here/fajita-stock.py" check "$stock" $seen) ||
		die "$stock: not the images of one OxygenOS package that restore can write and boot (above); nothing written"
	wants=$(printf '%s\n' "$found" | sed -n 's/^userdata //p')
	same=$(printf '%s\n' "$found" | sed -n 's/^same-build //p' | tr '\n' ' ')
	target=${slot:-a}
	case " $same " in
	*" $target "* | "  ") ;;
	*) target=${same%% *} ;;
	esac
	if [ "$target" = a ]; then other=b; else other=a; fi
	if [ "$target" != "${slot:-a}" ]; then
		echo "fajita-flash: the backup's boot_$target is this package's, boot_${slot:-a} is not: slot $target ran this build, and its firmware came with it; slot $target is made active"
	fi
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	data=$tmp/userdata.img
	case $wants in
	erase)
		echo "fajita-flash: userdata: erased, its first MiB zeros: OxygenOS's fstab says formattable, so it makes /data at its first start"
		head -c 1048576 /dev/zero > "$data"
		;;
	ext4)
		if [ "$dry" = 1 ]; then
			usize=$TRIAL
			echo "# userdata: an empty ext4, as fastboot -w makes it (OxygenOS's fstab does not say formattable); made here for $usize bytes, on the phone for partition-size:userdata"
		else
			usize=$(part_size userdata)
			[ -n "$usize" ] || die "the phone reports no partition userdata (fastboot getvar partition-size:userdata): nothing written"
		fi
		python3 "$here/fajita-stock.py" userdata "$usize" "$data" ||
			die "cannot make the empty ext4 OxygenOS needs on userdata (above): install e2fsprogs (mke2fs; MKE2FS names one) and run restore again; nothing written"
		;;
	*) die "fajita-stock.py check says userdata needs '$wants'; nothing written" ;;
	esac
	# Every partition checked before the first is written.
	for s in $other $target; do
		for p in $RESTORE; do
			fits "${p}_$s" "$stock/$p.img"
		done
	done
	fits userdata "$data"
	slots_state "before restore"
	[ "$dry" = 1 ] || confirm "write OxygenOS's vbmeta, boot, dtbo, vendor and system to both slots, erase userdata and write it empty (everything on it is lost), make slot $target active"
	for s in $other $target; do
		for p in $RESTORE; do
			fb -S "$chunk" flash "${p}_$s" "$stock/$p.img"
		done
	done
	fb erase userdata
	fb -S "$chunk" flash userdata "$data"
	# set_active gives the slot its tries again and makes it bootable (failed
	# starts may have spent them, 39-oneplus-6t.md §8.2), the other slot
	# first: it keeps them, so ABL can fall back to the same build.
	fb --set-active="$other"
	fb --set-active="$target"
	slots_state "after restore"
	if [ "$dry" = 0 ]; then
		rm -f "$backup/kario.txt"
	fi
	fb reboot
	echo "fajita-flash: OxygenOS should start from slot $target (its first start after the wipe takes a few minutes; if it starts again and again, 39-oneplus-6t.md §15.2)"
}

do_restore_efs() {
	fastboot_phone
	need_backup
	confirm "write the backup's $EFS back (only after they were lost: no IMEI, no fingerprint)"
	twrp_up
	for p in $EFS; do
		never "$p" || die "refusing to write $p back: restore-efs writes only the phone's own partitions"
		ad push "$backup/$p.img" "/tmp/$p.img" >/dev/null
		ad shell "dd if=/tmp/$p.img of=$byname/$p bs=4096 2>/dev/null && rm /tmp/$p.img"
		want=$(sha256sum "$backup/$p.img" | awk '{ print $1 }')
		[ "$(remote_sum "$byname/$p")" = "$want" ] || die "$p: the phone does not read back the backup"
		echo "fajita-flash: $p written back"
	done
	ad reboot bootloader
}

# cmdline_of <boot image>: the command line in its header.
cmdline_of() {
	head -c 576 "$1" | tail -c 512 | tr '\000' '\n' | head -n 1
}

# boot_copy: in a temporary directory ($tmp, removed at the end), $out, a
# copy of the boot image $bimg whose command line is its own with $words
# (a word written -WORD dropped from it instead), every other byte the
# image's; new, add and drop: the command line, the words added and those
# dropped.
boot_copy() {
	v=$(u32 "$bimg" 40)
	[ "$v" = 0 ] || die "$bimg's header is version $v; $cmd changes version 0's, which phone-bootimg makes"
	[ "$(od -An -tx1 -j608 -N1 "$bimg" | tr -d ' \n')" = 00 ] ||
		die "$bimg has more command line in its header's extra field (byte 608 on), which $cmd does not change"
	old=$(cmdline_of "$bimg")
	set -f
	add='' drop=''
	for w in $words; do
		case $w in
		-*) drop="$drop${drop:+ }${w#-}" ;;
		*) add="$add${add:+ }$w" ;;
		esac
	done
	for w in $drop; do
		case " $old " in
		*" $w "*) ;;
		*) die "$bimg's command line has no $w to drop: $old" ;;
		esac
		case " $add " in
		*" $w "*) die "boot-with both drops and adds $w" ;;
		esac
	done
	for w in $add; do
		case " $old " in
		*" $w "*) die "$bimg's command line already has $w: $old" ;;
		esac
	done
	new=$old
	if [ -n "$drop" ]; then
		new=''
		for w in $old; do
			case " $drop " in
			*" $w "*) ;;
			*) new="$new${new:+ }$w" ;;
			esac
		done
	fi
	set +f
	[ -z "$add" ] || new="${new:+$new }$add"
	n=$(printf '%s' "$new" | wc -c | tr -d ' ')
	[ "$n" -le 511 ] || die "the command line would be $n bytes, and a version 0 header holds 511: $new"
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	out=$tmp/boot-with.img
	{
		head -c 64 "$bimg"
		printf '%s' "$new"
		head -c $((512 - n)) /dev/zero
		tail -c +577 "$bimg"
	} > "$out"
	if [ "$(wc -c < "$out" | tr -d ' ')" != "$(wc -c < "$bimg" | tr -d ' ')" ] || [ "$(cmdline_of "$out")" != "$new" ] ||
		[ "$(head -c 64 "$out" | sha256sum)" != "$(head -c 64 "$bimg" | sha256sum)" ] ||
		[ "$(tail -c +577 "$out" | sha256sum)" != "$(tail -c +577 "$bimg" | sha256sum)" ]; then
		die "the copy of $bimg is not the image with only its command line changed; nothing booted"
	fi
}

do_boot_with() {
	if [ "$dry" = 0 ] && [ "$(attr unbootable "$slot")" = yes ]; then
		die "slot $slot, the one ABL boots, is marked unbootable, so ABL refuses fastboot boot (Load Error): fajita-flash.sh test makes it active again (39-oneplus-6t.md §8.2); nothing booted"
	fi
	boot_copy
	if [ "$dry" = 1 ]; then
		echo "# boot-with: a copy of ${bimg##*/} (in a temporary directory, removed again) whose command line is its own${drop:+ without $drop}${add:+, then $add}: $new"
	else
		echo "fajita-flash: booting ${bimg##*/} once with the command line $new (nothing written to the phone)"
	fi
	fb boot "$out"
	if [ -n "$add" ]; then
		echo "fajita-flash: once it is up, cat /proc/cmdline holds $add${drop:+, and no longer $drop}"
	else
		echo "fajita-flash: once it is up, cat /proc/cmdline no longer holds $drop"
	fi
}

# uboot_image <file>: refuses what is not Kario's U-Boot for the 6T as
# make yocto-fajita-uboot makes it (yocto/fajita-uboot.py checks the rest).
uboot_image() {
	need "$1"
	[ "$(head -c 8 "$1")" = "ANDROID!" ] || die "$1 is not an Android boot image; nothing booted"
	v=$(u32 "$1" 40)
	[ "$v" = 0 ] || die "$1's header is version $v, not 0 as make yocto-fajita-uboot makes it; nothing booted"
	name=$(head -c 64 "$1" | tail -c 16 | tr -d '\000')
	[ "$name" = kario-u-boot ] ||
		die "$1 is not Kario's U-Boot (its header names the board '$name', not kario-u-boot; fajita-flash.sh test boots Kario's kernel); nothing booted"
	if [ -n "$(cmdline_of "$1")" ] || [ "$(od -An -tx1 -j608 -N1 "$1" | tr -d ' \n')" != 00 ]; then
		die "$1 has a command line in its header: Kario's U-Boot takes ABL's words from /chosen, and a root= there is Android's; nothing booted"
	fi
	[ "$(od -An -tx1 -j"$(u32 "$1" 36)" -N2 "$1" | tr -d ' \n')" = 1f8b ] ||
		die "$1's kernel is not gzip-compressed U-Boot; nothing booted"
	size=$(wc -c < "$1" | tr -d ' ')
	[ "$size" -le 67108864 ] || die "$1 is $size bytes, more than the 64 MiB of a boot partition; nothing booted"
	if ! grep -a -q -F 'oneplus,fajita' "$1"; then
		found=$(grep -a -o -E 'oneplus,[a-z0-9]+' "$1" | head -n 1)
		die "$1 is not the OnePlus 6T's: its device tree says ${found:-no oneplus,...}, not oneplus,fajita; nothing booted"
	fi
}

do_uboot_test() {
	uimg=${uimg:-$dir/u-boot-oneplus-fajita.img}
	[ -f "$uimg" ] || die "no $uimg (make yocto-fajita-uboot builds it; -d names another directory)"
	uboot_image "$uimg"
	load_table
	if [ "$dry" = 1 ]; then
		slot=a
		echo "# dry run of uboot-test: the checks would read product, unlocked, serialno and current-slot (a here), the phone's backup, the slots' state"
	else
		fastboot_phone
		need_backup
	fi
	slots_state "before uboot-test"
	if [ "$dry" = 0 ] && [ "$(attr unbootable "$slot")" = yes ]; then
		die "slot $slot, the one ABL boots, is marked unbootable, so ABL refuses fastboot boot (Load Error): fajita-flash.sh test makes it active again (39-oneplus-6t.md §8.2); nothing booted"
	fi
	echo "fajita-flash: booting ${uimg##*/} once, Kario's U-Boot from RAM (nothing written to the phone): it verifies boot_$slot against Kario's AVB key and boots it"
	fb boot "$uimg"
	echo "fajita-flash: on the panel: kario_boot: started by ABL (boot state orange, slot _$slot), its verdict, boot state orange, then Kario;" \
		"a refused slot powers the phone off after 30 s (39-oneplus-6t.md §5.1)"
}

case $cmd in
uboot-test)
	do_uboot_test
	exit 0
	;;
backup)
	[ "$dry" = 0 ] || die "backup has no dry run"
	load_table
	if [ -n "$twrp" ]; then
		do_backup
	else
		do_self_backup
	fi
	exit 0
	;;
restore)
	do_restore
	exit 0
	;;
restore-efs)
	[ "$dry" = 0 ] || die "restore-efs has no dry run"
	load_table
	do_restore_efs
	exit 0
	;;
backup-check)
	[ "$dry" = 0 ] || die "backup-check has no dry run (it writes nothing anyway)"
	load_table
	fastboot_phone
	need_backup
	efs_whole rmtfs
	echo "fajita-flash: the backup is this phone's, unchanged, with a whole copy of each of $WHOLE; nothing written"
	exit 0
	;;
slots)
	if [ "$dry" = 0 ]; then
		command -v fastboot > /dev/null || die "no fastboot on PATH"
		[ -n "$(fb devices)" ] || die "no phone in fastboot mode (power and volume up held; fastboot devices)"
	fi
	slots_state
	exit 0
	;;
esac

load_table
bimg=$(image_of "$(rows write boot | cut -d ' ' -f 1)")
need "$bimg"
if [ "$cmd" = flash ]; then
	for p in $WRITES; do
		need "$(image_of "$p")"
	done
fi
[ "$(head -c 8 "$bimg")" = "ANDROID!" ] || die "$bimg is not an Android boot image"
board_images
# Whether an image flash writes for the root runs rmtfs writing the
# modem's partitions (rmtfs: writable, read-only or none found).
rmtfs=none rw='' rwimg='' roline=''
if [ "$cmd" = flash ]; then
	looked=''
	for p in $WRITES; do
		f=$(image_of "$p")
		case " $looked " in
		*" $f "*) continue ;;
		esac
		looked="$looked $f"
		[ "$f" != "$bimg" ] || continue
		line=$(rmtfs_rw "$f")
		case $line in
		'') ;;
		'ro '*) rmtfs=read-only roline=${line#ro } ;;
		*)
			rmtfs=writable rw=$line rwimg=${f##*/}
			break
			;;
		esac
	done
fi

if [ "$dry" = 1 ]; then
	slot=a
	parts=' and the size of each partition below'
	[ "$cmd" != boot-with ] || parts=''
	echo "# dry run of $cmd, the $layout layout: the checks would read product, unlocked, serialno and current-slot (a here), the phone's backup, the slots' state$parts"
	if [ "$rmtfs" = writable ] && [ "$unbacked" = 1 ]; then
		echo "# $rwimg runs rmtfs writing the modem's partitions ($rw); --rmtfs-without-backup: the backup's copies of them are not checked (DANGEROUS, 39-oneplus-6t.md §3.5)"
	elif [ "$rmtfs" = writable ]; then
		echo "# $rwimg runs rmtfs writing the modem's partitions ($rw): the backup must hold a whole copy (partition-size:<name> bytes) of each of $EFS and of the phone's of $RMTFS (39-oneplus-6t.md §3.5)"
	elif [ "$rmtfs" = read-only ]; then
		echo "# rmtfs does not write the modem's partitions ($roline): the backup is checked as for every flash"
	fi
else
	fastboot_phone
	need_backup
	if [ "$rmtfs" = writable ] && [ "$unbacked" = 1 ]; then
		echo "fajita-flash: $rwimg runs rmtfs writing the modem's partitions ($rw), and --rmtfs-without-backup leaves the backup's copies of them unchecked: should the modem write them wrongly, there may be nothing to restore the IMEI and calibration from (39-oneplus-6t.md §3.5)" >&2
	elif [ "$rmtfs" = writable ]; then
		efs_whole rmtfs
		echo "fajita-flash: $rwimg runs rmtfs writing the modem's partitions ($rw): the backup holds a whole copy of each of $WHOLE"
	fi
fi
slots_state "before $cmd"
if [ "$cmd" = boot-with ]; then
	do_boot_with
	exit 0
fi
one_slot
# Where the other slot is not one that started, set_active gives it its
# tries back too (they may be spent), so that ABL has it to fall back to.
again=''
[ "$layout" != ab ] || [ "$other_good" = 1 ] || again=$other
modem=''
[ "$rmtfs" != writable ] || modem="; from its first start the modem writes its own partitions through rmtfs, as on Android"
if [ "$dry" = 0 ]; then
	if [ "$cmd" = flash ] && [ -n "$SUPER" ]; then
		confirm "erase $ERASES, write $WRITES (both slots: nothing of the system before stays), make slot $target active (slot $other too, first); userdata stays as it is$modem"
	elif [ "$cmd" = flash ] && [ "$layout" = ab ]; then
		confirm "erase $ERASES, write $WRITES, make slot $target active${again:+ (slot $other too, first)}; slot $other's partitions and userdata stay as they are$modem"
	elif [ "$cmd" = flash ]; then
		confirm "erase $ERASES, write $WRITES (everything on userdata is lost), make slot $target active$modem"
	else
		confirm "erase $(rows erase dtbo), make slot $target active${again:+ (slot $other too, first)}, then boot Kario once"
	fi
fi

# Every partition checked before the first is written.
for p in $(rows erase dtbo); do
	exists "$p"
done
if [ "$cmd" = flash ]; then
	for p in $WRITES; do
		exact=''
		[ "$p" != "$SUPER" ] || exact=exact
		fits "$p" "$(image_of "$p")" ${exact:+"$exact"}
	done
	for p in $ERASES; do
		case " $(rows erase dtbo) " in
		*" $p "*) ;;
		*) exists "$p" ;;
		esac
	done
	if [ "$dry" = 1 ]; then
		echo "# kept, never written: $(rows keep)"
		[ -z "$SUPER" ] || echo "# in $SUPER, never written by their names: $(rows logical)"
		echo "# the phone's own, never written (in the backup): $EFS"
	fi
fi

for p in $(rows erase dtbo); do
	fb erase "$p"
done
# set_active, in both layouts and before a test boot too: it clears what
# ABL counted against the slot (on a 6T, once failed boots had spent a
# slot's tries, ABL marked it unbootable and refused even fastboot boot
# with "Load Error", 39-oneplus-6t.md §8.2), and the slot counts its tries
# again until its system marks it successful (phone-qcom-abslot,
# phone-ota-good; Android its own). The userdata layout: the slot it boots
# now, so the firmware's slot stays; the A/B layout: the slot written
# (one_slot), and before it the other where that is not marked successful.
case $cmd in
test)
	[ -z "$again" ] || fb --set-active="$again"
	fb --set-active="$target"
	slots_state "after set_active, before the boot"
	fb boot "$bimg"
	;;
flash)
	for role in boot super root data state; do
		for p in $(rows write "$role"); do
			fb -S "$chunk" flash "$p" "$(image_of "$p")"
		done
		for p in $(rows erase "$role"); do
			fb erase "$p"
		done
	done
	[ -z "$again" ] || fb --set-active="$again"
	fb --set-active="$target"
	slots_state "after flash"
	if [ "$dry" = 0 ]; then
		printf 'layout=%s\nslot=%s\nflashed=%s\nrmtfs=%s\n' "$layout" "$target" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$rmtfs" > "$backup/kario.txt"
	fi
	fb reboot
	;;
esac
# test brings Kario up only where flash wrote its userdata (the A/B
# layout: its slot) before. Nothing the script reads of the images tells
# a user image (make product) from a development one: the hint is for both.
echo "fajita-flash: once Kario is up, test a development image as it is, as root over bring-up's USB network (ssh root@172.16.42.1):" \
	"tools/phone-chroot/kario-phone.sh --whole --sku oneplus-fajita-t9 push setup selftest pixel collect (39-oneplus-6t.md §13.5)"
echo "fajita-flash: a user image (make product) lets no one in as root and has no bring-up network, so test the development image" \
	"of the same commit; on the user image kario device logs in as the developer account, in developer mode over the trusted cable" \
	"(27-usb-typec.md §4.2)"
