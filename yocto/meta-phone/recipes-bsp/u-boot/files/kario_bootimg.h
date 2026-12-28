/* SPDX-License-Identifier: MIT */
/*
 * Copyright The Kario Authors
 *
 * What kario_boot reads without U-Boot's help on a phone whose Qualcomm
 * ABL starts U-Boot as an Android boot image (CONFIG_CMD_KARIO_BOOT_ABL,
 * the OnePlus 6T, 39-oneplus-6t.md §5.1): a boot image's parts and the
 * device tree appended to its kernel, the attributes of a GPT entry
 * (where ABL keeps the A/B slot) with the table's CRCs checked, and the
 * words ABL put on the command line. Pure C99, no allocation, no U-Boot
 * header, like Kario's bootloader rules beside it; host-tested
 * (yocto/fajita-uboot-test.py).
 */
#ifndef KARIO_BOOTIMG_H
#define KARIO_BOOTIMG_H

#include <stddef.h>
#include <stdint.h>

#include "kario_bootpolicy.h"

/* An Android boot image header of version 0 (boot_img_hdr_v0). */
#define KBI_HEADER 1632
/* The board name in the header of this U-Boot's own boot image: a boot
 * partition holding it is not a system to boot. */
#define KBI_UBOOT_NAME "kario-u-boot"

struct kbi_image {
	uint32_t page;
	uint32_t kernel_size, ramdisk_size, second_size;
	/* Where the kernel and the ramdisk start, and the bytes the image
	 * takes, its last part's page whole. */
	uint64_t kernel_at, ramdisk_at, size;
	char name[17];
};

/* 0 when buf (len bytes) starts with a header of version 0 whose page
 * size is a power of two the header fits in; -1 otherwise. */
int kbi_image(const uint8_t *buf, size_t len, struct kbi_image *img);

/* The device tree appended to a kernel of len bytes: 0 with its offset and
 * size when an FDT header there gives a size that reaches exactly the
 * kernel's end (the first such header); -1 for none. */
int kbi_appended_dtb(const uint8_t *kernel, size_t len, size_t *at, size_t *size);

/* A GPT header: where its entries are and their CRC. */
struct kbi_gpt {
	uint64_t entries_lba;
	uint32_t count, size, crc;
};

#define KBI_GPT_ENTRIES_MAX (256 * 1024)

/* blk: the block at LBA 1, bs bytes. 0 when its signature, size and CRC
 * check out and its entries take at most KBI_GPT_ENTRIES_MAX bytes. */
int kbi_gpt_header(const uint8_t *blk, size_t bs, struct kbi_gpt *g);

/* The attributes of the entry named name (ASCII, compared with the
 * entry's UTF-16LE name) among the entries g describes (ents, len bytes
 * from its first LBA): 0 when their CRC checks out and an entry in use is
 * so named; -1 otherwise. */
int kbi_gpt_attrs(const struct kbi_gpt *g, const uint8_t *ents, size_t len, const char *name, uint64_t *attrs);

/* ABL's marks of a slot: byte 6 of its boot partition's attributes, as
 * ABL's PartitionTableUpdate.h lays them out. */
#define KBI_ACTIVE 0x04
#define KBI_RETRIES 0x38
#define KBI_SUCCESSFUL 0x40
#define KBI_UNBOOTABLE 0x80

/* The slot's marks from those attributes, successful only while not
 * unbootable; returns whether ABL marks the slot active. */
int kbi_slot_marks(uint64_t attrs, struct kbp_slot *s);

/* The value of the last word of cmdline starting with name (which ends in
 * '='), as the kernel takes the last: into out, NUL-terminated; its
 * length, or -1 for none or one longer than size - 1 (out is "" then). */
int kbi_word(const char *cmdline, const char *name, char *out, size_t size);

/* The slot ABL started, from its androidboot.slot_suffix: 'a', 'b', or 0
 * for none or another. */
char kbi_abl_slot(const char *cmdline);

/* Whether ABL says the device is unlocked: its androidboot.verifiedbootstate
 * is orange. Another state, or none, reads as locked. */
int kbi_abl_unlocked(const char *cmdline);

/* The colour to report: ours, or ABL's where it is worse (green, yellow,
 * orange, red); a word ABL did not give, or one that is no colour, leaves
 * ours. */
enum kbp_color kbi_color(const char *cmdline, enum kbp_color ours);

/* ABL's androidboot.* words for the kernel, but the ones Kario's rules
 * write (kbp_cmdline: slot_suffix, verifiedbootstate, vbmeta.digest), in
 * ABL's order, space separated into out: their length, or -1 when they do
 * not fit (out is "" then). */
int kbi_forward(const char *cmdline, char *out, size_t size);

#endif
