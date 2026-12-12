// SPDX-License-Identifier: MIT
/*
 * Copyright The Kario Authors
 *
 * kario_fastboot: fastboot under Kario's bootloader rules on the emulator
 * (docs/43-phone-partitions.md §8.2, §8.8.4), inside kario_boot when misc's
 * bootloader message says bootonce-bootloader (AOSP's reboot bootloader).
 * U-Boot's fastboot over UDP on the network card, the address by DHCP;
 * every command goes to the rules first (kbp_fastboot, through the
 * fastboot_board_command hook of 0002-fastboot-a-board-s-own-commands.patch):
 * refused, run, or a wipe of userdata before the lock state changes. What
 * U-Boot's fastboot lacks on a block device, or answers without doing, is
 * here: flashing lock, unlock and get_unlock_ability, the factory's
 * shipped flag (KBP_SHIP_COMMAND, which only sets it), the slot and lock
 * getvars, set_active on misc's bootloader_control as AOSP's boot control
 * sets it, flash (raw images) and erase of the disk's GPT partitions.
 * fastboot boot boots the downloaded image through kario_boot's boot step,
 * orange. The host's confirmation on the device's screen (ABL's unlock
 * menu) is not here: QEMU has no keys for it.
 *
 *   kario_fastboot boot
 */

#include <android_ab.h>
#include <android_bootloader_message.h>
#include <blk.h>
#include <command.h>
#include <env.h>
#include <fastboot.h>
#include <fastboot-internal.h>
#include <malloc.h>
#include <memalign.h>
#include <net.h>
#include <part.h>
#include <sparse_format.h>
#include <vsprintf.h>
#include <asm/unaligned.h>
#include <linux/errno.h>
#include <u-boot/crc.h>

#include "kario_bootpolicy.h"
#include "kario_boot.h"

#define ABC_OFFSET offsetof(struct bootloader_message_ab, slot_suffix)
#define BCB_COMMAND sizeof(((struct bootloader_message *)0)->command)
/* QEMU refuses a write-zeroes request bigger than its limit (2 GiB). */
#define ERASE_BYTES (128 << 20)
#define ZERO_BYTES (1 << 20)
/* AOSP's boot control (libboot_control's SetActiveBootSlot). */
#define ACTIVE_PRIORITY 15
#define ACTIVE_TRIES 6

static const char bootloader_cmd[] = "bootonce-bootloader";
static struct kbp_device dev;

/* The device as the rules see it, read again for every command. */
static void device(void)
{
	struct disk_partition info;
	u8 rec[KBP_RECORD_SIZE], *last;

	memset(&dev, 0, sizeof(dev));
	dev.unlocked = kario_store()->unlocked;
	if (!kario_part("frp", &info)) {
		last = malloc(info.blksz);
		if (last && !kario_part_read(&info, (u64)(info.size - 1) * info.blksz, info.blksz, last))
			dev.unlock_allowed = kbp_frp_allows_unlock(last, info.blksz);
		free(last);
	}
	if (!kario_part("misc", &info) && !kario_part_read(&info, KBP_RECORD_OFFSET, sizeof(rec), rec))
		dev.shipped = kbp_record_shipped(rec, sizeof(rec));
}

/* 0 or 1 for a, _a, b, _b; else -1. */
static int slot_of(const char *s)
{
	if (*s == '_')
		s++;
	return (s[0] == 'a' || s[0] == 'b') && !s[1] ? s[0] - 'a' : -1;
}

static int abc_load(struct disk_partition *misc, struct bootloader_control *abc)
{
	return kario_part("misc", misc) || kario_abc_read(misc, abc) ? -1 : 0;
}

/* The slot kario_boot boots next: U-Boot's ab_select_slot's choice, no
 * try counted. */
static int current_slot(const struct bootloader_control *abc)
{
	const struct slot_metadata *s, *b;
	int i, best = -1;

	for (i = 0; i < NUM_SLOTS && i < abc->nb_slot; i++) {
		s = &abc->slot_info[i];
		if (s->verity_corrupted || !s->tries_remaining)
			continue;
		b = &abc->slot_info[best < 0 ? i : best];
		if (best < 0 || s->priority > b->priority ||
		    (s->priority == b->priority && (s->successful_boot > b->successful_boot ||
						    (s->successful_boot == b->successful_boot &&
						     s->tries_remaining > b->tries_remaining))))
			best = i;
	}
	return best;
}

static bool yes(char *response, int v)
{
	fastboot_okay(v ? "yes" : "no", response);
	return true;
}

/* The variables U-Boot does not have or gets wrong (current-slot is
 * always a there); false leaves the rest to U-Boot. */
static bool getvar(const char *var, char *response)
{
	struct disk_partition misc, info;
	struct bootloader_control abc;
	char name[PART_NAME_LEN + 3];
	const char *arg = strchr(var, ':');
	int slot;

	if (!strcmp(var, "unlocked"))
		return yes(response, dev.unlocked);
	if (!strcmp(var, "secure"))
		return yes(response, 1);
	if (!strcmp(var, "kario-shipped"))
		return yes(response, dev.shipped);
	if (!strcmp(var, "slot-count")) {
		fastboot_okay("2", response);
		return true;
	}
	if (arg && (!strncmp(var, "partition-size:", 15) || !strncmp(var, "partition-type:", 15))) {
		if (kario_part(arg + 1, &info))
			fastboot_fail("no such partition", response);
		else if (!strncmp(var, "partition-size:", 15))
			fastboot_response("OKAY", response, "0x%016llx", (u64)info.size * info.blksz);
		else
			fastboot_okay("raw", response);
		return true;
	}
	if (arg && !strncmp(var, "has-slot:", 9)) {
		snprintf(name, sizeof(name), "%s_a", arg + 1);
		if (!kario_part(name, &info))
			return yes(response, 1);
		if (!kario_part(arg + 1, &info))
			return yes(response, 0);
		fastboot_fail("no such partition", response);
		return true;
	}
	if (strcmp(var, "current-slot") && strncmp(var, "slot-successful:", 16) &&
	    strncmp(var, "slot-unbootable:", 16) && strncmp(var, "slot-retry-count:", 17))
		return false;
	if (abc_load(&misc, &abc)) {
		fastboot_fail("no valid A/B metadata in misc", response);
		return true;
	}
	if (!arg) {
		slot = current_slot(&abc);
		if (slot < 0)
			fastboot_fail("no bootable slot", response);
		else
			fastboot_response("OKAY", response, "%c", BOOT_SLOT_NAME(slot));
		return true;
	}
	slot = slot_of(arg + 1);
	if (slot < 0) {
		fastboot_fail("no such slot", response);
		return true;
	}
	/* AOSP's boot control: bootable while tries remain, successful only
	 * while bootable. */
	if (!strncmp(var, "slot-successful:", 16))
		return yes(response, abc.slot_info[slot].successful_boot && abc.slot_info[slot].tries_remaining);
	if (!strncmp(var, "slot-unbootable:", 16))
		return yes(response, !abc.slot_info[slot].tries_remaining || abc.slot_info[slot].verity_corrupted);
	fastboot_response("OKAY", response, "%u", abc.slot_info[slot].tries_remaining);
	return true;
}

static int erase_part(const struct disk_partition *info)
{
	struct blk_desc *desc = kario_disk();
	lbaint_t at, n;
	void *zero = NULL;
	int ret = 0;

	for (at = 0; at < info->size; at += n) {
		n = min_t(lbaint_t, info->size - at, ERASE_BYTES / info->blksz);
		if (blk_derase(desc, info->start + at, n) == n)
			continue;
		/* No write-zeroes: zeros written. */
		if (!zero) {
			zero = malloc_cache_aligned(ZERO_BYTES);
			if (!zero)
				return -1;
			memset(zero, 0, ZERO_BYTES);
		}
		n = min_t(lbaint_t, info->size - at, ZERO_BYTES / info->blksz);
		if (blk_dwrite(desc, info->start + at, n, zero) != n) {
			ret = -1;
			break;
		}
	}
	free(zero);
	return ret;
}

/* The user's data before every change of the lock state (AOSP's metadata
 * too where the disk has it). */
static int wipe(void)
{
	static const char *const names[] = {"userdata", "metadata"};
	struct disk_partition info;
	int i;

	for (i = 0; i < ARRAY_SIZE(names); i++) {
		if (kario_part(names[i], &info)) {
			if (i == 0)
				return -1;
			continue;
		}
		printf("kario_fastboot: wiping %s (%llu MiB)\n", names[i], ((u64)info.size * info.blksz) >> 20);
		if (erase_part(&info))
			return -1;
	}
	return 0;
}

static void lock_state(int unlock, char *response)
{
	struct kbp_store *s = kario_store();

	if (wipe()) {
		fastboot_fail("the wipe failed: the lock state is unchanged", response);
		return;
	}
	s->unlocked = unlock;
	if (kario_store_save()) {
		s->unlocked = !unlock;
		fastboot_fail("cannot write the lock state", response);
		return;
	}
	printf("kario_fastboot: %s\n", unlock ? "unlocked" : "locked");
	fastboot_okay(NULL, response);
}

static void ship(char *response)
{
	struct disk_partition misc;
	u8 rec[KBP_RECORD_SIZE];

	if (dev.shipped) {
		fastboot_okay(NULL, response);
		return;
	}
	if (kario_part("misc", &misc) || kbp_record_ship(rec, sizeof(rec)) ||
	    kario_part_write(&misc, KBP_RECORD_OFFSET, sizeof(rec), rec)) {
		fastboot_fail("cannot write the shipped flag", response);
		return;
	}
	device();
	if (!dev.shipped) {
		fastboot_fail("the shipped flag does not read back", response);
		return;
	}
	printf("kario_fastboot: shipped\n");
	fastboot_okay(NULL, response);
}

static void set_active(int slot, char *response)
{
	struct disk_partition misc;
	struct bootloader_control abc;
	int i;

	if (slot < 0) {
		fastboot_fail("no such slot", response);
		return;
	}
	if (abc_load(&misc, &abc)) {
		fastboot_fail("no valid A/B metadata in misc", response);
		return;
	}
	for (i = 0; i < NUM_SLOTS && i < abc.nb_slot; i++)
		if (i != slot && abc.slot_info[i].priority >= ACTIVE_PRIORITY)
			abc.slot_info[i].priority = ACTIVE_PRIORITY - 1;
	abc.slot_info[slot].priority = ACTIVE_PRIORITY;
	abc.slot_info[slot].tries_remaining = ACTIVE_TRIES;
	abc.slot_info[slot].verity_corrupted = 0;
	abc.crc32_le = crc32(0, (void *)&abc, offsetof(struct bootloader_control, crc32_le));
	if (kario_part_write(&misc, ABC_OFFSET, sizeof(abc), &abc)) {
		fastboot_fail("cannot write misc", response);
		return;
	}
	printf("kario_fastboot: slot %c active\n", BOOT_SLOT_NAME(slot));
	fastboot_okay(NULL, response);
}

/* The downloaded image, raw, from the partition's start. */
static void flash(const char *name, char *response)
{
	struct disk_partition info;
	u32 size = env_get_hex("filesize", 0);
	const u8 *img = fastboot_buf_addr;
	lbaint_t whole;

	if (kario_part(name, &info)) {
		fastboot_fail("no such partition", response);
		return;
	}
	if (!size) {
		fastboot_fail("nothing downloaded", response);
		return;
	}
	if (size >= 4 && get_unaligned_le32(img) == SPARSE_HEADER_MAGIC) {
		fastboot_fail("sparse images are not supported", response);
		return;
	}
	if (size > (u64)info.size * info.blksz) {
		fastboot_fail("the image is bigger than the partition", response);
		return;
	}
	whole = size / info.blksz;
	if ((whole && blk_dwrite(kario_disk(), info.start, whole, img) != whole) ||
	    (size % info.blksz &&
	     kario_part_write(&info, (u64)whole * info.blksz, size % info.blksz, img + whole * info.blksz))) {
		fastboot_fail("cannot write the partition", response);
		return;
	}
	printf("kario_fastboot: %s: %u bytes written\n", name, size);
	fastboot_okay(NULL, response);
}

static void erase(const char *name, char *response)
{
	struct disk_partition info;

	if (kario_part(name, &info))
		fastboot_fail("no such partition", response);
	else if (erase_part(&info))
		fastboot_fail("cannot erase the partition", response);
	else
		fastboot_okay(NULL, response);
}

bool fastboot_board_command(const char *cmd_string, char *response, int *cmd)
{
	const char *why;

	*cmd = -1;
	device();
	switch (kbp_fastboot(&dev, cmd_string, &why)) {
	case KBP_FB_REFUSE:
		printf("kario_fastboot: %s: refused (%s)\n", cmd_string, why);
		fastboot_fail(why, response);
		return true;
	case KBP_FB_WIPE:
		lock_state(!strcmp(cmd_string, "flashing unlock"), response);
		return true;
	case KBP_FB_RUN:
		break;
	}
	if (!strcmp(cmd_string, "flashing unlock") || !strcmp(cmd_string, "flashing lock")) {
		fastboot_okay(NULL, response);
		return true;
	}
	if (!strcmp(cmd_string, "flashing get_unlock_ability")) {
		/* In the OKAY: U-Boot's UDP transport sends no INFO. */
		fastboot_okay(dev.unlock_allowed ? "1" : "0", response);
		return true;
	}
	if (!strcmp(cmd_string, KBP_SHIP_COMMAND)) {
		ship(response);
		return true;
	}
	if (!strncmp(cmd_string, "getvar:", 7))
		return getvar(cmd_string + 7, response);
	if (!strncmp(cmd_string, "set_active:", 11)) {
		set_active(slot_of(cmd_string + 11), response);
		return true;
	}
	if (!strncmp(cmd_string, "flash:", 6)) {
		flash(cmd_string + 6, response);
		return true;
	}
	if (!strncmp(cmd_string, "erase:", 6)) {
		erase(cmd_string + 6, response);
		return true;
	}
	return false;
}

/* fastboot reboot-bootloader: the next boot's kario_boot comes back here. */
int fastboot_set_reboot_flag(enum fastboot_reboot_reason reason)
{
	struct disk_partition misc;
	char bcb[BCB_COMMAND] = {0};

	if (reason != FASTBOOT_REBOOT_REASON_BOOTLOADER)
		return -EINVAL;
	strcpy(bcb, bootloader_cmd);
	return kario_part("misc", &misc) || kario_part_write(&misc, 0, sizeof(bcb), bcb) ? -EIO : 0;
}

int kario_fastboot_asked(const struct disk_partition *misc, const u8 *bcb)
{
	char none[BCB_COMMAND] = {0};

	if (strncmp((const char *)bcb, bootloader_cmd, sizeof(bootloader_cmd)))
		return 0;
	if (kario_part_write(misc, 0, sizeof(none), none))
		printf("kario_fastboot: cannot clear the bootloader message\n");
	return 1;
}

int kario_fastboot(void)
{
	printf("kario_fastboot: fastboot, %s\n", kario_store()->unlocked ? "unlocked" : "locked");
	if (dhcp_run(0, NULL, false)) {
		printf("kario_fastboot: no address from DHCP\n");
		return -1;
	}
	env_set("fastboot_bootcmd", "kario_fastboot boot");
	printf("kario_fastboot: listening at %s, UDP port %d\n", env_get("ipaddr"), CONFIG_UDP_FUNCTION_FASTBOOT_PORT);
	return run_command("fastboot udp", 0);
}

/* fastboot boot (fastboot_bootcmd): the downloaded image, unverified, so
 * only unlocked, with the boot state's warning. */
static int do_kario_fastboot(struct cmd_tbl *cmdtp, int flag, int argc, char *const argv[])
{
	static const struct kbp_verdict none;
	struct disk_partition misc;
	struct bootloader_control abc;
	struct kbp_boot words = {0};
	struct kbp_state state;
	char line[256];
	int slot = -1;

	if (argc != 2 || strcmp(argv[1], "boot"))
		return CMD_RET_USAGE;
	device();
	if (!dev.unlocked) {
		printf("kario_fastboot: locked: a downloaded image is not booted\n");
		return CMD_RET_FAILURE;
	}
	if (!abc_load(&misc, &abc))
		slot = current_slot(&abc);
	state = kbp_boot_state(&dev, &none);
	words.slot = BOOT_SLOT_NAME(slot < 0 ? 0 : slot);
	words.color = state.color;
	words.shipped = dev.shipped;
	if (kbp_cmdline(line, sizeof(line), &words) < 0) {
		printf("kario_fastboot: no command line\n");
		return CMD_RET_FAILURE;
	}
	printf("kario_fastboot: booting the downloaded image, boot state %s\n", kbp_color_word(state.color));
	if (state.action == KBP_WARN_THEN_BOOT) {
		printf("kario_fastboot: the bootloader is unlocked, the system cannot be trusted: booting in %u s\n",
		       state.wait_s);
		kario_wait(state.wait_s);
	}
	kario_boot_image(fastboot_buf_addr, env_get_hex("filesize", 0), line);
	return CMD_RET_FAILURE;
}

U_BOOT_CMD(kario_fastboot, 2, 0, do_kario_fastboot, "boot the image fastboot downloaded (unlocked)",
	   "boot - boot it with the boot state's words, orange");
