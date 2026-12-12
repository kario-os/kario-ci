// SPDX-License-Identifier: MIT
/*
 * Copyright The Kario Authors
 *
 * See kario_bootimg.h.
 */

#include "kario_bootimg.h"

#include <string.h>

static uint16_t le16(const uint8_t *p)
{
	return (uint16_t)(p[0] | p[1] << 8);
}

static uint32_t le32(const uint8_t *p)
{
	return (uint32_t)p[0] | (uint32_t)p[1] << 8 | (uint32_t)p[2] << 16 | (uint32_t)p[3] << 24;
}

static uint64_t le64(const uint8_t *p)
{
	return (uint64_t)le32(p) | (uint64_t)le32(p + 4) << 32;
}

static uint32_t be32(const uint8_t *p)
{
	return (uint32_t)p[0] << 24 | (uint32_t)p[1] << 16 | (uint32_t)p[2] << 8 | (uint32_t)p[3];
}

static uint64_t pages(uint64_t n, uint32_t page)
{
	return (n + page - 1) / page * page;
}

int kbi_image(const uint8_t *buf, size_t len, struct kbi_image *img)
{
	if (!buf || !img || len < KBI_HEADER || memcmp(buf, "ANDROID!", 8) || le32(buf + 40) != 0)
		return -1;
	memset(img, 0, sizeof(*img));
	img->kernel_size = le32(buf + 8);
	img->ramdisk_size = le32(buf + 16);
	img->second_size = le32(buf + 24);
	img->page = le32(buf + 36);
	if (img->page < 2048 || img->page > 65536 || (img->page & (img->page - 1)))
		return -1;
	img->kernel_at = img->page;
	img->ramdisk_at = img->kernel_at + pages(img->kernel_size, img->page);
	img->size = img->ramdisk_at + pages(img->ramdisk_size, img->page) + pages(img->second_size, img->page);
	memcpy(img->name, buf + 48, 16);
	img->name[16] = '\0';
	return 0;
}

int kbi_appended_dtb(const uint8_t *kernel, size_t len, size_t *at, size_t *size)
{
	size_t i;

	if (!kernel || !at || !size)
		return -1;
	for (i = 0; i + 40 <= len; i++)
		if (kernel[i] == 0xd0 && be32(kernel + i) == 0xd00dfeedu && be32(kernel + i + 4) == len - i) {
			*at = i;
			*size = len - i;
			return 0;
		}
	return -1;
}

int kbi_gpt_header(const uint8_t *blk, size_t bs, struct kbi_gpt *g)
{
	uint8_t h[512];
	uint32_t hsize;

	if (!blk || !g || bs < 512 || memcmp(blk, "EFI PART", 8))
		return -1;
	hsize = le32(blk + 12);
	if (hsize < 92 || hsize > sizeof(h))
		return -1;
	memcpy(h, blk, hsize);
	memset(h + 16, 0, 4);
	if (kbp_crc32(h, hsize) != le32(blk + 16))
		return -1;
	g->entries_lba = le64(blk + 72);
	g->count = le32(blk + 80);
	g->size = le32(blk + 84);
	g->crc = le32(blk + 88);
	if (g->size < 128 || g->size % 8 || !g->count || (uint64_t)g->count * g->size > KBI_GPT_ENTRIES_MAX)
		return -1;
	return 0;
}

int kbi_gpt_attrs(const struct kbi_gpt *g, const uint8_t *ents, size_t len, const char *name, uint64_t *attrs)
{
	static const uint8_t unused[16];
	size_t total, n, i, c;

	if (!g || !ents || !name || !attrs)
		return -1;
	total = (size_t)g->count * g->size;
	n = strlen(name);
	if (len < total || !n || n > 36 || kbp_crc32(ents, total) != g->crc)
		return -1;
	for (i = 0; i < g->count; i++) {
		const uint8_t *e = ents + i * g->size;

		if (!memcmp(e, unused, sizeof(unused)))
			continue;
		for (c = 0; c < n && le16(e + 56 + 2 * c) == (unsigned char)name[c]; c++)
			;
		if (c == n && (n == 36 || le16(e + 56 + 2 * n) == 0)) {
			*attrs = le64(e + 48);
			return 0;
		}
	}
	return -1;
}

int kbi_slot_marks(uint64_t attrs, struct kbp_slot *s)
{
	uint8_t b = (uint8_t)(attrs >> 48);

	s->unbootable = (b & KBI_UNBOOTABLE) != 0;
	s->successful = (b & KBI_SUCCESSFUL) && !s->unbootable;
	return (b & KBI_ACTIVE) != 0;
}

static int space(char c)
{
	return c == ' ' || c == '\t' || c == '\n';
}

/* The next word from *p: its start in *w, its length; *p moves past it. */
static size_t next_word(const char **p, const char **w)
{
	const char *s = *p;

	while (space(*s))
		s++;
	*w = s;
	while (*s && !space(*s))
		s++;
	*p = s;
	return (size_t)(s - *w);
}

int kbi_word(const char *cmdline, const char *name, char *out, size_t size)
{
	const char *p = cmdline, *w, *v = NULL;
	size_t n, k, vn = 0;

	if (!out || !size)
		return -1;
	out[0] = '\0';
	if (!cmdline || !name)
		return -1;
	k = strlen(name);
	while ((n = next_word(&p, &w)) > 0)
		if (n >= k && !strncmp(w, name, k)) {
			v = w + k;
			vn = n - k;
		}
	if (!v || vn >= size)
		return -1;
	memcpy(out, v, vn);
	out[vn] = '\0';
	return (int)vn;
}

char kbi_abl_slot(const char *cmdline)
{
	char v[4];

	if (kbi_word(cmdline, "androidboot.slot_suffix=", v, sizeof(v)) != 2 || v[0] != '_')
		return 0;
	return v[1] == 'a' || v[1] == 'b' ? v[1] : 0;
}

int kbi_abl_unlocked(const char *cmdline)
{
	char v[8];

	return kbi_word(cmdline, "androidboot.verifiedbootstate=", v, sizeof(v)) > 0 && !strcmp(v, "orange");
}

enum kbp_color kbi_color(const char *cmdline, enum kbp_color ours)
{
	static const enum kbp_color colors[] = {KBP_GREEN, KBP_YELLOW, KBP_ORANGE, KBP_RED};
	char v[8];
	size_t i;

	if (kbi_word(cmdline, "androidboot.verifiedbootstate=", v, sizeof(v)) <= 0)
		return ours;
	for (i = 0; i < sizeof(colors) / sizeof(colors[0]); i++)
		if (!strcmp(v, kbp_color_word(colors[i])))
			return colors[i] > ours ? colors[i] : ours;
	return ours;
}

int kbi_forward(const char *cmdline, char *out, size_t size)
{
	static const char *const ours[] = {
		"androidboot.slot_suffix=",
		"androidboot.verifiedbootstate=",
		"androidboot.vbmeta.digest=",
	};
	const char *p = cmdline, *w;
	size_t n, len = 0, i;

	if (!out || !size)
		return -1;
	out[0] = '\0';
	if (!cmdline)
		return 0;
	while ((n = next_word(&p, &w)) > 0) {
		if (n < 12 || strncmp(w, "androidboot.", 12))
			continue;
		for (i = 0; i < sizeof(ours) / sizeof(ours[0]); i++)
			if (n >= strlen(ours[i]) && !strncmp(w, ours[i], strlen(ours[i])))
				break;
		if (i < sizeof(ours) / sizeof(ours[0]))
			continue;
		if (len + (len ? 1 : 0) + n >= size) {
			out[0] = '\0';
			return -1;
		}
		if (len)
			out[len++] = ' ';
		memcpy(out + len, w, n);
		len += n;
		out[len] = '\0';
	}
	return (int)len;
}
