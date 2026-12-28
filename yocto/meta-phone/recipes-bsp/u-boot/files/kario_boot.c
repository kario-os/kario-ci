// SPDX-License-Identifier: MIT
/*
 * Copyright The Kario Authors
 *
 * kario_boot: Kario's verified A/B boot. vbmeta and the boot image of a
 * slot verified with libavb against Kario's AVB key built in
 * (kario_avb_key.h), the decisions from Kario's bootloader rules
 * (kario_bootpolicy.c: colour, action, rollback indexes, command line
 * words). Who keeps the slot and the lock state is the build's choice:
 *
 * CONFIG_CMD_KARIO_BOOT_BOOTCTL, the emulator's reference chain of the
 * reference phones' ABL (docs/43-phone-partitions.md §8.8.4). The slot
 * from AOSP's bootloader_control in misc (U-Boot's ab_select_slot), the
 * lock state and rollback indexes in the store on QEMU's second pflash (a
 * stand-in for RPMB). U-Boot's CFI probe takes each of QEMU virt's 64 MiB
 * banks for 32 MiB (two interleaved x16 chips read as one), so the store
 * is in the second bank's first half: two copies of its record, in the
 * last sector and the one below, the newer whole one read and the other
 * written over, as the rules say. A slot that fails verification on a
 * locked device is marked unbootable and the device resets into the
 * other, as ABL's HandleActiveSlotUnbootable does; so is a slot whose boot
 * image does not start (its parts do not fit, booti refuses the kernel),
 * which the bootcmd's reset would start again without spending a try of a
 * slot marked successful. When misc's bootloader message says
 * bootonce-bootloader, fastboot under the rules comes first
 * (kario_fastboot.c).
 *
 * CONFIG_CMD_KARIO_BOOT_ABL, a phone whose Qualcomm ABL starts U-Boot as
 * an Android boot image (the OnePlus 6T, docs/39-oneplus-6t.md §5.1).
 * U-Boot runs on the device tree ABL handed over, whose /chosen/bootargs
 * is ABL's command line. The slot is ABL's androidboot.slot_suffix, else
 * the one its GPT attributes mark active; the slot's marks are read from
 * those attributes, the lock state from ABL's verifiedbootstate (orange
 * is unlocked). Nothing is written: ABL keeps the slots, there is no
 * store (no rollback index moves) and a refused slot powers off. The
 * kernel's appended device tree is the one booted.
 *
 *   kario_boot <interface> <dev>   (CONFIG_CMD_KARIO_BOOT_BOOTCTL)
 *   kario_boot <interface>         (CONFIG_CMD_KARIO_BOOT_ABL: the disk
 *                                   holding boot_a)
 */

#include <blk.h>
#include <command.h>
#include <env.h>
#include <lmb.h>
#include <malloc.h>
#include <mapmem.h>
#include <memalign.h>
#include <part.h>
#include <vsprintf.h>
#include <dm/ofnode.h>
#include <linux/delay.h>
#include <linux/sizes.h>
#if IS_ENABLED(CONFIG_CMD_KARIO_BOOT_BOOTCTL)
#include <android_ab.h>
#include <android_bootloader_message.h>
#include <flash.h>
#include <u-boot/crc.h>
#endif
#include <../lib/libavb/libavb.h>

#include "kario_bootpolicy.h"
#include "kario_bootimg.h"
#include "kario_avb_key.h"
#include "kario_boot.h"

#define MISC_READ 8192
#define ABC_OFFSET offsetof(struct bootloader_message_ab, slot_suffix)
/* The boot partitions of the phones ABL starts U-Boot on are 64 MiB. */
#define ABL_LOAD_SIZE SZ_64M
#define ABL_DISKS 16

struct kario {
	struct blk_desc *desc;
	struct kbp_store store;
	int store_copy; /* the copy of the store's record read, -1 for none */
	char boot_part[16];
	size_t boot_loaded;
	ulong load;
	size_t load_size;
};

static struct kario k;

#if IS_ENABLED(CONFIG_CMD_KARIO_BOOT_BOOTCTL)
static int store_save(void);
#endif

/* One try of a slot. */
struct attempt {
	struct kbp_device dev;
	struct kbp_slot marks;
	char slot;
	int rescue;
	const char *abl; /* ABL's command line (CMD_KARIO_BOOT_ABL), else NULL */
};

static int part(const char *name, struct disk_partition *info)
{
	return part_get_info_by_name(k.desc, name, info) < 0 ? -1 : 0;
}

/* Reads n bytes at byte offset off of a partition, through a block-aligned
 * bounce buffer. */
static int part_read(const struct disk_partition *info, u64 off, size_t n, void *out)
{
	ulong bs = info->blksz, first = off / bs, blocks = (off % bs + n + bs - 1) / bs;
	u8 *b;
	int ret = 0;

	if (!n)
		return 0;
	if (first + blocks > info->size)
		return -1;
	b = malloc_cache_aligned(blocks * bs);
	if (!b)
		return -1;
	if (blk_dread(k.desc, info->start + first, blocks, b) != blocks)
		ret = -1;
	else
		memcpy(out, b + off % bs, n);
	free(b);
	return ret;
}

static int part_write(const struct disk_partition *info, u64 off, size_t n, const void *in)
{
	ulong bs = info->blksz, first = off / bs, blocks = (off % bs + n + bs - 1) / bs;
	u8 *b;
	int ret = -1;

	if (first + blocks > info->size)
		return -1;
	b = malloc_cache_aligned(blocks * bs);
	if (!b)
		return -1;
	if (blk_dread(k.desc, info->start + first, blocks, b) == blocks) {
		memcpy(b + off % bs, in, n);
		if (blk_dwrite(k.desc, info->start + first, blocks, b) == blocks)
			ret = 0;
	}
	free(b);
	return ret;
}

static AvbIOResult read_from_partition(AvbOps *ops, const char *name, int64_t offset, size_t num_bytes,
				       void *buffer, size_t *out_num_read)
{
	struct disk_partition info;
	u64 size;

	if (part(name, &info))
		return AVB_IO_RESULT_ERROR_NO_SUCH_PARTITION;
	size = (u64)info.size * info.blksz;
	if (offset < 0)
		offset += size;
	if (offset < 0 || offset > size)
		return AVB_IO_RESULT_ERROR_RANGE_OUTSIDE_PARTITION;
	if (num_bytes > size - offset)
		num_bytes = size - offset;
	if (part_read(&info, offset, num_bytes, buffer))
		return AVB_IO_RESULT_ERROR_IO;
	*out_num_read = num_bytes;
	return AVB_IO_RESULT_OK;
}

/* The boot partition straight into the load buffer, so that what is booted
 * is what libavb hashed. */
static AvbIOResult get_preloaded_partition(AvbOps *ops, const char *name, size_t num_bytes, u8 **out_pointer,
					   size_t *out_num_bytes_preloaded)
{
	struct disk_partition info;
	ulong blocks;
	u8 *buf;

	*out_pointer = NULL;
	*out_num_bytes_preloaded = 0;
	if (strcmp(name, k.boot_part))
		return AVB_IO_RESULT_OK;
	if (part(name, &info))
		return AVB_IO_RESULT_ERROR_NO_SUCH_PARTITION;
	if (num_bytes > (u64)info.size * info.blksz)
		num_bytes = info.size * info.blksz;
	blocks = DIV_ROUND_UP(num_bytes, info.blksz);
	if (blocks * info.blksz > k.load_size)
		return AVB_IO_RESULT_ERROR_OOM;
	buf = map_sysmem(k.load, blocks * info.blksz);
	if (blk_dread(k.desc, info.start, blocks, buf) != blocks)
		return AVB_IO_RESULT_ERROR_IO;
	*out_pointer = buf;
	*out_num_bytes_preloaded = num_bytes;
	k.boot_loaded = num_bytes;
	return AVB_IO_RESULT_OK;
}

static AvbIOResult write_to_partition(AvbOps *ops, const char *name, int64_t offset, size_t num_bytes,
				      const void *buffer)
{
	return AVB_IO_RESULT_ERROR_IO;
}

static AvbIOResult validate_vbmeta_public_key(AvbOps *ops, const u8 *key, size_t key_len, const u8 *meta,
					      size_t meta_len, bool *out_is_trusted)
{
	*out_is_trusted = key_len == sizeof(kario_avb_key) && !memcmp(key, kario_avb_key, key_len);
	return AVB_IO_RESULT_OK;
}

static AvbIOResult read_rollback_index(AvbOps *ops, size_t location, u64 *out)
{
	if (location >= KBP_ROLLBACK_LOCATIONS)
		return AVB_IO_RESULT_ERROR_IO;
	*out = k.store.rollback[location];
	return AVB_IO_RESULT_OK;
}

static AvbIOResult write_rollback_index(AvbOps *ops, size_t location, u64 index)
{
	return AVB_IO_RESULT_ERROR_IO;
}

static AvbIOResult read_is_device_unlocked(AvbOps *ops, bool *out_is_unlocked)
{
	*out_is_unlocked = k.store.unlocked;
	return AVB_IO_RESULT_OK;
}

static AvbIOResult get_unique_guid_for_partition(AvbOps *ops, const char *name, char *guid, size_t size)
{
	struct disk_partition info;

	if (part(name, &info))
		return AVB_IO_RESULT_ERROR_NO_SUCH_PARTITION;
	if (strlcpy(guid, disk_partition_uuid(&info), size) >= size)
		return AVB_IO_RESULT_ERROR_INSUFFICIENT_SPACE;
	return AVB_IO_RESULT_OK;
}

static AvbIOResult get_size_of_partition(AvbOps *ops, const char *name, u64 *out)
{
	struct disk_partition info;

	if (part(name, &info))
		return AVB_IO_RESULT_ERROR_NO_SUCH_PARTITION;
	*out = (u64)info.size * info.blksz;
	return AVB_IO_RESULT_OK;
}

static AvbOps ops = {
	.read_from_partition = read_from_partition,
	.get_preloaded_partition = get_preloaded_partition,
	.write_to_partition = write_to_partition,
	.validate_vbmeta_public_key = validate_vbmeta_public_key,
	.read_rollback_index = read_rollback_index,
	.write_rollback_index = write_rollback_index,
	.read_is_device_unlocked = read_is_device_unlocked,
	.get_unique_guid_for_partition = get_unique_guid_for_partition,
	.get_size_of_partition = get_size_of_partition,
};

static int load_buffer(void)
{
#if IS_ENABLED(CONFIG_CMD_KARIO_BOOT_ABL)
	static phys_addr_t at;
	phys_addr_t a = 0;

	if (!at) {
		if (lmb_alloc_mem(LMB_MEM_ALLOC_ANY, SZ_2M, &a, ABL_LOAD_SIZE, LMB_NONE))
			return -1;
		at = a;
	}
	k.load = at;
	k.load_size = ABL_LOAD_SIZE;
#else
	k.load = CONFIG_CMD_KARIO_BOOT_LOAD_ADDR;
	k.load_size = CONFIG_CMD_KARIO_BOOT_LOAD_SIZE;
#endif
	return 0;
}

static void wait_s(unsigned int s)
{
	for (; s; s--) {
		printf("kario_boot: %u s\n", s);
		mdelay(1000);
	}
}

static int power_off(void)
{
	return run_command("poweroff", 0);
}

static int boot(const u8 *img, size_t len, const char *words)
{
	struct kbi_image bi;
	ulong kernel = env_get_hex("kernel_addr_r", 0), ramdisk, fdt;
	char cmdline[512 + 1024 + 1], *args, cmd[96];
	size_t kernel_size, n;

	if (kbi_image(img, len, &bi)) {
		printf("kario_boot: not an Android boot image of header version 0\n");
		return -1;
	}
	kernel_size = bi.kernel_size;
#if IS_ENABLED(CONFIG_CMD_KARIO_BOOT_ABL)
	ramdisk = env_get_hex("ramdisk_addr_r", 0);
	fdt = env_get_hex("fdt_addr_r", 0);
#else
	ramdisk = CONFIG_CMD_KARIO_BOOT_RAMDISK_ADDR;
	fdt = env_get_hex("fdtcontroladdr", 0);
#endif
	if (bi.ramdisk_at + bi.ramdisk_size > len || bi.ramdisk_size > k.load_size || !kernel || !ramdisk || !fdt) {
		printf("kario_boot: the boot image's parts do not fit\n");
		return -1;
	}
	if (IS_ENABLED(CONFIG_CMD_KARIO_BOOT_ABL)) {
		size_t at, size;

		/* The device tree the kernel was built with, appended to it
		 * as ABL takes it; booti moves it on from fdt_addr_r. */
		if (kbi_appended_dtb(img + bi.kernel_at, bi.kernel_size, &at, &size) || size > SZ_2M) {
			printf("kario_boot: no device tree appended to the kernel\n");
			return -1;
		}
		memmove(map_sysmem(fdt, size), img + bi.kernel_at + at, size);
		kernel_size = at;
	}
	/* The header's cmdline, then its extra_cmdline, which mkbootimg fills
	 * with what does not fit the first. */
	n = strnlen((const char *)img + 64, 512);
	memcpy(cmdline, img + 64, n);
	memcpy(cmdline + n, img + 608, strnlen((const char *)img + 608, 1024));
	cmdline[n + strnlen((const char *)img + 608, 1024)] = '\0';
	args = malloc(strlen(cmdline) + strlen(words) + 2);
	if (!args)
		return -1;
	sprintf(args, "%s%s%s", cmdline, *cmdline ? " " : "", words);
	env_set("bootargs", args);
	printf("kario_boot: command line: %s\n", args);
	free(args);
	memmove(map_sysmem(kernel, kernel_size), img + bi.kernel_at, kernel_size);
	memmove(map_sysmem(ramdisk, bi.ramdisk_size), img + bi.ramdisk_at, bi.ramdisk_size);
	snprintf(cmd, sizeof(cmd), "booti 0x%lx 0x%lx:0x%x 0x%lx", kernel, ramdisk, bi.ramdisk_size, fdt);
	return run_command(cmd, 0);
}

/* The slot's boot partition read by its header alone into the load
 * buffer: what an unlocked device boots when libavb returned no image. */
static const u8 *read_unverified(size_t *len)
{
	struct disk_partition info;
	struct kbi_image bi;
	ulong blocks;
	u8 *buf;

	if (part(k.boot_part, &info))
		return NULL;
	blocks = DIV_ROUND_UP(KBI_HEADER, info.blksz);
	if (blocks > info.size || blocks * info.blksz > k.load_size)
		return NULL;
	buf = map_sysmem(k.load, blocks * info.blksz);
	if (blk_dread(k.desc, info.start, blocks, buf) != blocks || kbi_image(buf, blocks * info.blksz, &bi))
		return NULL;
	blocks = DIV_ROUND_UP(bi.size, info.blksz);
	if (blocks > info.size || blocks * info.blksz > k.load_size)
		return NULL;
	buf = map_sysmem(k.load, blocks * info.blksz);
	if (blk_dread(k.desc, info.start, blocks, buf) != blocks)
		return NULL;
	*len = bi.size;
	return buf;
}

/* Verifies the slot's vbmeta and boot image and boots it as the rules say.
 * Returns 0 when the rules refuse the slot, -1 when its boot image did not
 * start; *st then the red state to show. */
static int boot_slot(const struct attempt *a, struct kbp_state *st)
{
	static const char *const requested[] = {"boot", NULL};
	static const struct kbp_device locked;
	static const struct kbp_verdict failed;
	char suffix[3] = {'_', a->slot, '\0'}, line[256], fwd[1024], all[sizeof(line) + sizeof(fwd)];
	struct kbp_verdict verdict = {0};
	struct kbp_boot words = {0};
	struct kbi_image bi;
	AvbSlotVerifyData *data = NULL;
	AvbSlotVerifyResult result;
	u8 digest[AVB_SHA256_DIGEST_SIZE];
	const u8 *img = NULL;
	size_t img_len = 0;
	int i;

	snprintf(k.boot_part, sizeof(k.boot_part), "boot%s", suffix);
	result = avb_slot_verify(&ops, requested, suffix,
				 a->dev.unlocked ? AVB_SLOT_VERIFY_FLAGS_ALLOW_VERIFICATION_ERROR :
						   AVB_SLOT_VERIFY_FLAGS_NONE,
				 AVB_HASHTREE_ERROR_MODE_RESTART_AND_INVALIDATE, &data);
	verdict.verified = result == AVB_SLOT_VERIFY_RESULT_OK;
	printf("kario_boot: slot %c: %s\n", a->slot,
	       verdict.verified ? "verified" : avb_slot_verify_result_to_string(result));
	for (i = 0; data && i < data->num_loaded_partitions; i++)
		if (!strcmp(data->loaded_partitions[i].partition_name, "boot")) {
			img = data->loaded_partitions[i].data;
			img_len = data->loaded_partitions[i].data_size;
		}
	if (img && (kbi_image(img, img_len, &bi) || bi.size > img_len)) {
		if (verdict.verified)
			printf("kario_boot: slot %c: the boot image's header reaches beyond what vbmeta hashes\n",
			       a->slot);
		verdict.verified = 0;
		img = NULL;
	}
	if (!img && a->dev.unlocked)
		img = read_unverified(&img_len);
	if (img && !kbi_image(img, img_len, &bi) && !strcmp(bi.name, KBI_UBOOT_NAME)) {
		printf("kario_boot: %s holds this U-Boot, not a system\n", k.boot_part);
		img = NULL;
	}
	*st = kbp_boot_state(&a->dev, &verdict);
	if (st->action == KBP_WARN_THEN_POWER_OFF || !img) {
		if (data)
			avb_slot_verify_data_free(data);
		*st = kbp_boot_state(&locked, &failed);
		return 0;
	}

#if IS_ENABLED(CONFIG_CMD_KARIO_BOOT_BOOTCTL)
	{
		int raised = 0;

		for (i = 0; data && i < KBP_ROLLBACK_LOCATIONS; i++) {
			u64 next = kbp_rollback_next(&a->dev, &verdict, &a->marks, k.store.rollback[i],
						     data->rollback_indexes[i]);

			if (next != k.store.rollback[i]) {
				printf("kario_boot: rollback index %d: %llu -> %llu\n", i, k.store.rollback[i], next);
				k.store.rollback[i] = next;
				raised = 1;
			}
		}
		if (raised && store_save())
			printf("kario_boot: cannot write the store\n");
		if (!raised)
			printf("kario_boot: rollback indexes kept\n");
	}
#endif

	if (data) {
		avb_slot_verify_data_calculate_vbmeta_digest(data, AVB_DIGEST_TYPE_SHA256, digest);
		avb_slot_verify_data_free(data);
		words.vbmeta_digest = digest;
		words.digest_len = sizeof(digest);
	}
	if (a->abl)
		st->color = kbi_color(a->abl, st->color);
	words.slot = a->slot;
	words.color = st->color;
	words.shipped = a->dev.shipped;
	words.rescue = a->rescue;
	if (kbp_cmdline(line, sizeof(line), &words) < 0) {
		printf("kario_boot: no command line\n");
		*st = kbp_boot_state(&locked, &failed);
		return -1;
	}
	if (a->abl && kbi_forward(a->abl, fwd, sizeof(fwd)) < 0)
		printf("kario_boot: ABL's androidboot words do not fit: not passed on\n");
	snprintf(all, sizeof(all), "%s%s%s", line, a->abl && *fwd ? " " : "", a->abl ? fwd : "");
	printf("kario_boot: boot state %s\n", kbp_color_word(st->color));
	if (st->action == KBP_WARN_THEN_BOOT && a->abl && a->dev.unlocked) {
		printf("kario_boot: the bootloader is unlocked, the system cannot be trusted: ABL has warned\n");
	} else if (st->action == KBP_WARN_THEN_BOOT) {
		printf("kario_boot: %s: booting in %u s\n",
		       a->dev.unlocked ? "the bootloader is unlocked, the system cannot be trusted" :
					 "the system is signed by the owner's key",
		       st->wait_s);
		wait_s(st->wait_s);
	}
	boot(img, img_len, all);
	*st = kbp_boot_state(&locked, &failed);
	return -1;
}

#if IS_ENABLED(CONFIG_CMD_KARIO_BOOT_BOOTCTL)
static ulong store_at(int copy)
{
	return CONFIG_CMD_KARIO_BOOT_STORE_ADDR - copy * CONFIG_CMD_KARIO_BOOT_STORE_SECT;
}

static void store_load(void)
{
	const u8 *p0 = map_sysmem(store_at(0), KBP_STORE_SIZE), *p1 = map_sysmem(store_at(1), KBP_STORE_SIZE);
	flash_info_t *bank = addr2info(store_at(0));

	k.store_copy = kbp_store_pick(p0, p1, KBP_STORE_SIZE, &k.store);
	unmap_sysmem(p1);
	unmap_sysmem(p0);
	if (bank)
		printf("kario_boot: store at 0x%lx and 0x%lx, in the flash bank at 0x%lx (%lu KiB)\n", store_at(0),
		       store_at(1), bank->start[0], bank->size >> 10);
	else
		printf("kario_boot: store at 0x%lx and 0x%lx, in no flash bank\n", store_at(0), store_at(1));
	printf("kario_boot: store: %s%s, rollback indexes %llu %llu %llu %llu",
	       k.store_copy < 0 ? "no record (a new device's state), " : "", k.store.unlocked ? "unlocked" : "locked",
	       k.store.rollback[0], k.store.rollback[1], k.store.rollback[2], k.store.rollback[3]);
	if (k.store_copy >= 0)
		printf(" (record %u at 0x%lx)", (unsigned int)k.store.seq, store_at(k.store_copy));
	printf("\n");
}

static int store_save(void)
{
	struct kbp_store next = k.store;
	int to = kbp_store_next(k.store_copy, &next);
	ulong a = store_at(to), end = a + CONFIG_CMD_KARIO_BOOT_STORE_SECT - 1;
	char buf[KBP_STORE_SIZE];
	flash_info_t *bank = addr2info(a);
	const void *p;
	int rc;

	if (!bank || bank != addr2info(end)) {
		printf("kario_boot: the store 0x%lx-0x%lx is not in one flash bank", a, end);
		if (bank)
			printf(" (0x%lx, %lu KiB)", bank->start[0], bank->size >> 10);
		printf("\n");
		return -1;
	}
	kbp_store_write((u8 *)buf, sizeof(buf), &next);
	if (flash_sect_protect(0, a, end) || flash_sect_erase(a, end))
		return -1;
	rc = flash_write(buf, a, sizeof(buf));
	flash_sect_protect(1, a, end);
	if (rc) {
		flash_perror(rc);
		return -1;
	}
	p = map_sysmem(a, sizeof(buf));
	rc = memcmp(p, buf, sizeof(buf));
	unmap_sysmem(p);
	if (rc)
		return -1;
	k.store.seq = next.seq;
	k.store_copy = to;
	printf("kario_boot: store: record %u written at 0x%lx\n", (unsigned int)next.seq, a);
	return 0;
}

static int abc_read(const struct disk_partition *misc, struct bootloader_control *abc)
{
	if (part_read(misc, ABC_OFFSET, sizeof(*abc), abc))
		return -1;
	return abc->magic == BOOT_CTRL_MAGIC &&
	       abc->crc32_le == crc32(0, (void *)abc, offsetof(struct bootloader_control, crc32_le)) ? 0 : -1;
}

/* As AOSP's boot control marks a slot unbootable (and ABL a slot that
 * fails verification). */
static int mark_unbootable(const struct disk_partition *misc, int slot)
{
	struct bootloader_control abc;

	if (abc_read(misc, &abc))
		return -1;
	abc.slot_info[slot].priority = 0;
	abc.slot_info[slot].tries_remaining = 0;
	abc.slot_info[slot].successful_boot = 0;
	abc.crc32_le = crc32(0, (void *)&abc, offsetof(struct bootloader_control, crc32_le));
	return part_write(misc, ABC_OFFSET, sizeof(abc), &abc);
}

static int other_bootable(const struct disk_partition *misc, int slot)
{
	struct bootloader_control abc;

	return !abc_read(misc, &abc) && abc.slot_info[!slot].tries_remaining && !abc.slot_info[!slot].verity_corrupted;
}

static int kario_boot_bootctl(const char *ifname, const char *devnum)
{
	ALLOC_CACHE_ALIGN_BUFFER(u8, misc_buf, MISC_READ);
	struct disk_partition misc;
	struct bootloader_control abc;
	struct attempt a = {0};
	struct kbp_state state;
	int slot, have_abc;

	k.desc = blk_get_dev(ifname, hextoul(devnum, NULL));
	if (!k.desc) {
		printf("kario_boot: no block device %s %s\n", ifname, devnum);
		return CMD_RET_FAILURE;
	}
	if (part("misc", &misc) || part_read(&misc, 0, MISC_READ, misc_buf)) {
		printf("kario_boot: no misc partition\n");
		return CMD_RET_FAILURE;
	}

	store_load();
	if (IS_ENABLED(CONFIG_CMD_KARIO_FASTBOOT) && kario_fastboot_asked(&misc, misc_buf)) {
		kario_fastboot();
		if (part_read(&misc, 0, MISC_READ, misc_buf)) {
			printf("kario_boot: no misc partition\n");
			return CMD_RET_FAILURE;
		}
	}
	a.dev.unlocked = k.store.unlocked;
	a.dev.shipped = kbp_record_shipped(misc_buf + KBP_RECORD_OFFSET, KBP_RECORD_SIZE);
	a.rescue = kbp_rescue(KBP_REASON_NONE, (const char *)misc_buf, 0);
	if (a.rescue) {
		memset(misc_buf, 0, sizeof(((struct bootloader_message *)0)->command));
		if (part_write(&misc, 0, sizeof(((struct bootloader_message *)0)->command), misc_buf))
			printf("kario_boot: cannot clear the bootloader message\n");
	}

	/* The slots as the system left them, before this boot's try is
	 * counted; metadata that does not check out is made anew by
	 * ab_select_slot, every slot on trial. */
	have_abc = !abc_read(&misc, &abc);
	slot = ab_select_slot(k.desc, &misc, true);
	if (slot < 0 || slot > 1) {
		printf("kario_boot: no bootable slot: powering off in 30 s\n");
		wait_s(30);
		return power_off();
	}
	if (have_abc) {
		/* AOSP's boot control: bootable while tries remain, marked
		 * successful only while bootable. */
		a.marks.unbootable = !abc.slot_info[slot].tries_remaining || abc.slot_info[slot].verity_corrupted;
		a.marks.successful = abc.slot_info[slot].successful_boot && !a.marks.unbootable;
	}
	a.slot = BOOT_SLOT_NAME(slot);
	printf("kario_boot: slot %c (%s)\n", a.slot, a.marks.successful ? "successful" : "on trial");

	if (boot_slot(&a, &state))
		printf("kario_boot: slot %c's boot image did not start: taken as refused\n", a.slot);
	if (mark_unbootable(&misc, slot))
		printf("kario_boot: cannot mark slot %c unbootable\n", a.slot);
	if (other_bootable(&misc, slot)) {
		printf("kario_boot: slot %c refused, marked unbootable: resetting into slot %c\n", a.slot,
		       BOOT_SLOT_NAME(!slot));
		return run_command("reset", 0);
	}
	printf("kario_boot: slot %c refused, boot state red: no slot to boot, powering off in %u s\n", a.slot,
	       state.wait_s);
	wait_s(state.wait_s);
	return power_off();
}
#endif

#if IS_ENABLED(CONFIG_CMD_KARIO_BOOT_ABL)
/* The attributes of a partition's entry in the disk's primary GPT. */
static int gpt_attrs(const char *name, u64 *attrs)
{
	ulong bs = k.desc->blksz, blocks;
	struct kbi_gpt g;
	u8 *b, *e = NULL;
	int ret = -1;

	b = malloc_cache_aligned(bs);
	if (!b)
		return -1;
	if (blk_dread(k.desc, 1, 1, b) == 1 && !kbi_gpt_header(b, bs, &g)) {
		blocks = DIV_ROUND_UP((ulong)g.count * g.size, bs);
		e = malloc_cache_aligned(blocks * bs);
		if (e && blk_dread(k.desc, g.entries_lba, blocks, e) == blocks)
			ret = kbi_gpt_attrs(&g, e, blocks * bs, name, attrs);
	}
	free(e);
	free(b);
	return ret;
}

static int kario_boot_abl(const char *ifname)
{
	struct disk_partition info;
	struct kbp_slot marks[2] = {{0}};
	struct attempt a = {0};
	struct kbp_state state;
	const char *bootargs = ofnode_read_chosen_string("bootargs");
	char name[8], abl_state[8];
	int active[2] = {0}, have[2] = {0}, i;
	u64 attrs;

	if (!bootargs)
		bootargs = "";
	for (i = 0; i < ABL_DISKS && !k.desc; i++) {
		k.desc = blk_get_dev(ifname, i);
		if (k.desc && part("boot_a", &info))
			k.desc = NULL;
	}
	if (!k.desc) {
		printf("kario_boot: no %s disk holds boot_a\n", ifname);
		return CMD_RET_FAILURE;
	}
	for (i = 0; i < 2; i++) {
		snprintf(name, sizeof(name), "boot_%c", 'a' + i);
		have[i] = !gpt_attrs(name, &attrs);
		if (have[i])
			active[i] = kbi_slot_marks(attrs, &marks[i]);
	}
	a.slot = kbi_abl_slot(bootargs);
	if (kbi_word(bootargs, "androidboot.verifiedbootstate=", abl_state, sizeof(abl_state)) < 0)
		strcpy(abl_state, "none");
	printf("kario_boot: started by ABL (boot state %s, slot %s), boot_a on %s %d\n", abl_state,
	       a.slot ? (a.slot == 'a' ? "_a" : "_b") : "none", ifname, i - 1);
	if (!a.slot)
		a.slot = active[0] ? 'a' : active[1] ? 'b' : 0;
	if (!a.slot) {
		printf("kario_boot: no slot: ABL named none and its GPT attributes mark none active: "
		       "powering off in 30 s\n");
		wait_s(30);
		return power_off();
	}
	if (!have[a.slot - 'a'])
		printf("kario_boot: no GPT attributes of boot_%c: taken as on trial\n", a.slot);
	a.marks = marks[a.slot - 'a'];
	a.dev.unlocked = kbi_abl_unlocked(bootargs);
	a.dev.shipped = 1;
	a.abl = bootargs;
	k.store.unlocked = a.dev.unlocked;
	printf("kario_boot: slot %c (%s)\n", a.slot,
	       a.marks.unbootable ? "unbootable" : a.marks.successful ? "successful" : "on trial");

	if (boot_slot(&a, &state))
		return CMD_RET_FAILURE;
	printf("kario_boot: slot %c refused, boot state red: ABL keeps the slots, nothing written: "
	       "powering off in %u s\n", a.slot, state.wait_s);
	wait_s(state.wait_s);
	return power_off();
}
#endif

static int do_kario_boot(struct cmd_tbl *cmdtp, int flag, int argc, char *const argv[])
{
	memset(&k, 0, sizeof(k));
	if (load_buffer()) {
		printf("kario_boot: no memory to load a boot image in\n");
		return CMD_RET_FAILURE;
	}
#if IS_ENABLED(CONFIG_CMD_KARIO_BOOT_ABL)
	if (argc != 2)
		return CMD_RET_USAGE;
	return kario_boot_abl(argv[1]);
#else
	if (argc != 3)
		return CMD_RET_USAGE;
	return kario_boot_bootctl(argv[1], argv[2]);
#endif
}

#if IS_ENABLED(CONFIG_CMD_KARIO_BOOT_ABL)
U_BOOT_CMD(kario_boot, 2, 0, do_kario_boot, "Kario's verified A/B boot",
	   "<interface> - boot the slot ABL chose, verified, from the disk holding boot_a");
#else
U_BOOT_CMD(kario_boot, 3, 0, do_kario_boot, "Kario's verified A/B boot",
	   "<interface> <dev> - boot the slot misc chooses, verified");
#endif

struct blk_desc *kario_disk(void)
{
	return k.desc;
}

int kario_part(const char *name, struct disk_partition *info)
{
	return part(name, info);
}

int kario_part_read(const struct disk_partition *info, u64 off, size_t n, void *out)
{
	return part_read(info, off, n, out);
}

int kario_part_write(const struct disk_partition *info, u64 off, size_t n, const void *in)
{
	return part_write(info, off, n, in);
}

#if IS_ENABLED(CONFIG_CMD_KARIO_BOOT_BOOTCTL)
int kario_abc_read(const struct disk_partition *misc, struct bootloader_control *abc)
{
	return abc_read(misc, abc);
}

struct kbp_store *kario_store(void)
{
	return &k.store;
}

int kario_store_save(void)
{
	return store_save();
}
#endif

void kario_wait(unsigned int s)
{
	wait_s(s);
}

int kario_boot_image(const u8 *img, size_t len, const char *words)
{
	return boot(img, len, words);
}
