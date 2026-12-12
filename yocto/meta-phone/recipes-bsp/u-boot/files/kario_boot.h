/* SPDX-License-Identifier: MIT */
/*
 * Copyright The Kario Authors
 *
 * What kario_fastboot.c shares with kario_boot.c, inside whose command it
 * runs: the disk kario_boot opened and its partitions, misc's A/B
 * metadata, the store, the boot step.
 */
#ifndef KARIO_BOOT_H
#define KARIO_BOOT_H

struct blk_desc;
struct bootloader_control;
struct disk_partition;
struct kbp_store;

struct blk_desc *kario_disk(void);
int kario_part(const char *name, struct disk_partition *info);
int kario_part_read(const struct disk_partition *info, u64 off, size_t n, void *out);
int kario_part_write(const struct disk_partition *info, u64 off, size_t n, const void *in);
/* 0 for bootloader_control whose magic and CRC check out. */
int kario_abc_read(const struct disk_partition *misc, struct bootloader_control *abc);
struct kbp_store *kario_store(void);
int kario_store_save(void);
void kario_wait(unsigned int s);
/* Boots an Android boot image of header version 0 with the words added to
 * its command line; returns only when it cannot. */
int kario_boot_image(const u8 *img, size_t len, const char *words);

/* kario_fastboot.c: whether misc's bootloader message (bcb, its first
 * bytes) asks for fastboot, the request cleared; fastboot until the host
 * says continue (or a boot or reboot that does not come back). */
int kario_fastboot_asked(const struct disk_partition *misc, const u8 *bcb);
int kario_fastboot(void);

#endif
