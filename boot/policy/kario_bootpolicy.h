/* Kario's bootloader rules (docs/43-phone-partitions.md §8.8.2, §8.8.4):
 * the decisions both bootloaders take the same way, the emulator's U-Boot
 * and Kario's patches to Qualcomm's ABL on the reference phones. Pure C99,
 * no allocation, no UEFI or U-Boot header: the caller reads the device
 * (lock state, partitions, libavb's result) and passes it in, and does
 * what the answer says. MIT, see LICENSE here (U-Boot is GPL-2.0, ABL
 * BSD-3-Clause: both can take it). */
#ifndef KARIO_BOOTPOLICY_H
#define KARIO_BOOTPOLICY_H

#include <stddef.h>
#include <stdint.h>

/* What the bootloader knows of the device when it decides. */
struct kbp_device {
	int unlocked;       /* the lock state the bootloader keeps */
	int unlock_allowed; /* frp's bit (kbp_frp_allows_unlock) */
	int shipped;        /* Kario's record in misc (kbp_record_read) */
};

/* 1. fastboot. A locked device runs only a few commands that read the
 * state, reboot, ask whether it may be unlocked, unlock when frp allows
 * it, and the factory's last command (KBP_SHIP_COMMAND, which only sets
 * the flag); an unlocked one runs the commands a developer flashes with.
 * Every change of the lock state wipes the user's data first. Which
 * partitions flash and erase may write stays the caller's (ABL keeps its
 * own list of critical ones). */
enum kbp_fastboot {
	KBP_FB_REFUSE, /* answer FAIL with the reason */
	KBP_FB_RUN,    /* run the command */
	KBP_FB_WIPE,   /* wipe userdata (and metadata), then change the lock state */
};

#define KBP_SHIP_COMMAND "oem kario-ship"

/* cmd is the command as fastboot sends it ("getvar:current-slot",
 * "flashing unlock"); why, when not NULL, gets the reason of a refusal
 * (a static string) or NULL. */
enum kbp_fastboot kbp_fastboot(const struct kbp_device *d, const char *cmd, const char **why);

/* 2. Unlock is allowed when the lowest bit of the last byte of frp's last
 * block is set (the system's "Allow OEM unlocking", ABL's
 * ReadAllowUnlockValue). block is that block, len its size. */
int kbp_frp_allows_unlock(const uint8_t *block, size_t len);

/* 3. The boot state from libavb's verdict and the lock state, and what the
 * bootloader does with it (ABL's VerifiedBootMenu.c): green boots, yellow
 * (vbmeta signed with the owner's avb_custom_key) and orange (unlocked,
 * whatever libavb said) warn for 10 s and boot, red (locked and not
 * verified) warns for 30 s and powers off. */
enum kbp_color { KBP_GREEN, KBP_YELLOW, KBP_ORANGE, KBP_RED };
enum kbp_action { KBP_BOOT, KBP_WARN_THEN_BOOT, KBP_WARN_THEN_POWER_OFF };

struct kbp_verdict {
	int verified;   /* libavb's avb_slot_verify returned AVB_SLOT_VERIFY_RESULT_OK */
	int custom_key; /* vbmeta's key is the owner's avb_custom_key, not the built-in one */
};

struct kbp_state {
	enum kbp_color color;
	enum kbp_action action;
	unsigned wait_s; /* seconds the warning stays before the action */
};

struct kbp_state kbp_boot_state(const struct kbp_device *d, const struct kbp_verdict *v);

/* The word for androidboot.verifiedbootstate ("green", ...). */
const char *kbp_color_word(enum kbp_color c);

/* 4. The stored rollback index of a location moves up to the image's only
 * for a slot marked successful and not unbootable (never while a new slot
 * is on trial: the old one must still boot, ABL's
 * avb_should_update_rollback), only on a locked device, and only for
 * images libavb verified: an unlocked phone runs images nobody verified,
 * and their index must not lock the owner out of an older system after he
 * locks again. Returns the value to store (never lower than stored). */
struct kbp_slot {
	int successful;
	int unbootable;
};

uint64_t kbp_rollback_next(const struct kbp_device *d, const struct kbp_verdict *v, const struct kbp_slot *s,
			   uint64_t stored, uint64_t image);

/* 5. Rescue mode (kario.rescue=1) for a recovery reboot reason (PMIC on
 * Qualcomm), a bootloader message whose command is "boot-recovery" (misc,
 * the emulator) or the rescue key held at power on. bcb_command is misc's
 * bootloader_message.command (32 bytes, maybe not NUL-terminated) or NULL. */
enum kbp_reason { KBP_REASON_NONE, KBP_REASON_RECOVERY, KBP_REASON_BOOTLOADER, KBP_REASON_OTHER };

int kbp_rescue(enum kbp_reason r, const char *bcb_command, int key_held);

/* The words the bootloader adds to the kernel's command line, in this
 * order: androidboot.slot_suffix=_<slot>, androidboot.verifiedbootstate,
 * androidboot.vbmeta.digest (hex, when the caller has it: libavb's
 * avb_slot_verify_data_calculate_vbmeta_digest), kario.factory=1 while the
 * device is not shipped, kario.rescue=1. Never root= or skip_initramfs. */
struct kbp_boot {
	char slot; /* 'a' or 'b' */
	enum kbp_color color;
	const uint8_t *vbmeta_digest;
	size_t digest_len;
	int shipped;
	int rescue;
};

/* Writes the words, space separated and NUL-terminated, into buf; returns
 * their length, or -1 when they do not fit, the slot is neither a nor b,
 * or the state is red (a red device does not boot). */
int kbp_cmdline(char *buf, size_t size, const struct kbp_boot *b);

/* 6. Kario's record in misc: KBP_RECORD_SIZE bytes at KBP_RECORD_OFFSET,
 * in the vendor space AOSP's bootloader_message.h leaves (2-16 KiB), after
 * the 2-4 KiB of bootloader_message_ab whose slot_suffix field holds
 * U-Boot's bootloader_control. Little endian: the magic "KRBP", the
 * format version (1), flags (bit 0: shipped), two zero bytes, a reserved
 * 32-bit word (0), the CRC-32 (IEEE, as zlib's) of those 12 bytes. */
#define KBP_RECORD_OFFSET 4096
#define KBP_RECORD_SIZE 16

/* Whether the record in buf (len bytes from KBP_RECORD_OFFSET) says
 * shipped: a short, foreign, newer or damaged record reads as not shipped,
 * never as shipped. */
int kbp_record_shipped(const uint8_t *buf, size_t len);

/* Writes a record saying shipped into buf; -1 when len is too small. There
 * is no way to write "not shipped": the factory's flag is only ever set. */
int kbp_record_ship(uint8_t *buf, size_t len);

/* 7. The lock state and the stored rollback indexes, where the system
 * cannot write them: ABL keeps them in devinfo through Qualcomm's
 * verified boot protocol, the emulator's U-Boot in a record on QEMU's
 * second pflash (a stand-in for RPMB: no replay protection). The record
 * is KBP_STORE_SIZE bytes, little endian: the magic "KRBS", the format
 * version (1), flags (bit 0: unlocked), the record's sequence number (16
 * bits; zero in records written before it had one), the index of each of
 * the KBP_ROLLBACK_LOCATIONS locations (64 bits each), the CRC-32 of the
 * bytes before it. */
#define KBP_ROLLBACK_LOCATIONS 4
#define KBP_STORE_SIZE 44

struct kbp_store {
	int unlocked;
	uint64_t rollback[KBP_ROLLBACK_LOCATIONS];
	uint16_t seq; /* the record's sequence number */
};

/* Reads the record in buf into *s: 1 for a whole record; 0 for none (an
 * erased flash, a short, foreign, newer or damaged record), and then *s
 * is a new device's state, locked with every index 0: never unlocked by
 * a record that does not check out. */
int kbp_store_read(const uint8_t *buf, size_t len, struct kbp_store *s);

/* Writes the record of *s, s->seq its sequence number, into buf; -1 when
 * len is too small. */
int kbp_store_write(uint8_t *buf, size_t len, const struct kbp_store *s);

/* Flash that is not RPMB does not write a record at once: a power cut
 * between erasing its sector and writing it leaves none, which reads as a
 * new device's state. Such a store keeps two copies of the record in two
 * sectors and never writes over the one it read. kbp_store_pick reads the
 * newer whole record of copies 0 and 1 (len bytes each) into *s and
 * returns the copy it read, or -1 for none (*s then a new device's
 * state). Newer is the sequence number ahead by less than half its range
 * (it wraps); of two with the same number, copy 0. */
int kbp_store_pick(const uint8_t *copy0, const uint8_t *copy1, size_t len, struct kbp_store *s);

/* The copy the next record goes over: the one kbp_store_pick did not read
 * (copy 0 when it read none). s->seq becomes that record's sequence
 * number, one ahead of the record read. */
int kbp_store_next(int read, struct kbp_store *s);

uint32_t kbp_crc32(const uint8_t *p, size_t n);

#endif
