/* A bootloader that lets everything through, for bootpolicy_test.c --stub:
 * every rule must have a case that fails against it. */
#include "kario_bootpolicy.h"

#include <stdio.h>
#include <string.h>

enum kbp_fastboot kbp_fastboot(const struct kbp_device *d, const char *cmd, const char **why)
{
	(void)d;
	(void)cmd;
	if (why)
		*why = NULL;
	return KBP_FB_RUN;
}

int kbp_frp_allows_unlock(const uint8_t *block, size_t len)
{
	(void)block;
	(void)len;
	return 1;
}

struct kbp_state kbp_boot_state(const struct kbp_device *d, const struct kbp_verdict *v)
{
	struct kbp_state s = {KBP_GREEN, KBP_BOOT, 0};
	(void)d;
	(void)v;
	return s;
}

const char *kbp_color_word(enum kbp_color c)
{
	(void)c;
	return "green";
}

uint64_t kbp_rollback_next(const struct kbp_device *d, const struct kbp_verdict *v, const struct kbp_slot *s,
			   uint64_t stored, uint64_t image)
{
	(void)d;
	(void)v;
	(void)s;
	(void)stored;
	return image;
}

int kbp_rescue(enum kbp_reason r, const char *bcb_command, int key_held)
{
	(void)r;
	(void)bcb_command;
	(void)key_held;
	return 0;
}

int kbp_cmdline(char *buf, size_t size, const struct kbp_boot *b)
{
	if (!buf || size == 0 || !b)
		return 0;
	return snprintf(buf, size, "androidboot.slot_suffix=_%c", b->slot);
}

uint32_t kbp_crc32(const uint8_t *p, size_t n)
{
	(void)p;
	(void)n;
	return 0;
}

int kbp_record_shipped(const uint8_t *buf, size_t len)
{
	(void)buf;
	(void)len;
	return 1;
}

int kbp_record_ship(uint8_t *buf, size_t len)
{
	if (buf && len)
		memset(buf, 0, len);
	return 0;
}

int kbp_store_read(const uint8_t *buf, size_t len, struct kbp_store *s)
{
	(void)buf;
	(void)len;
	if (s) {
		memset(s, 0, sizeof *s);
		s->unlocked = 1;
	}
	return 1;
}

int kbp_store_write(uint8_t *buf, size_t len, const struct kbp_store *s)
{
	(void)s;
	if (buf && len)
		memset(buf, 0, len);
	return 0;
}

int kbp_store_pick(const uint8_t *copy0, const uint8_t *copy1, size_t len, struct kbp_store *s)
{
	(void)copy1;
	kbp_store_read(copy0, len, s);
	return 0;
}

int kbp_store_next(int read, struct kbp_store *s)
{
	(void)read;
	(void)s;
	return 0;
}
