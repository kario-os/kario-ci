/* Kario's bootloader rules (see kario_bootpolicy.h). */
#include "kario_bootpolicy.h"

#include <string.h>

/* A pattern ending in '*' matches every command it begins; any other only
 * itself. */
static int match(const char *cmd, const char *pattern)
{
	size_t n = strlen(pattern);
	if (n > 0 && pattern[n - 1] == '*')
		return strncmp(cmd, pattern, n - 1) == 0;
	return strcmp(cmd, pattern) == 0;
}

static int any(const char *cmd, const char *const *patterns)
{
	for (; *patterns; patterns++)
		if (match(cmd, *patterns))
			return 1;
	return 0;
}

/* What a locked device answers: its state, never a partition's contents
 * or sizes (AOSP's rules for a locked device). */
static const char *const locked_getvar[] = {
	"getvar:version", "getvar:version-bootloader", "getvar:version-baseband", "getvar:product",
	"getvar:serialno", "getvar:secure", "getvar:unlocked", "getvar:current-slot", "getvar:slot-count",
	"getvar:slot-successful:*", "getvar:slot-unbootable:*", "getvar:slot-retry-count:*", "getvar:has-slot:*",
	"getvar:kario-shipped", NULL,
};

static const char *const both[] = {
	"reboot", "reboot-bootloader", "flashing get_unlock_ability", KBP_SHIP_COMMAND, NULL,
};

static const char *const unlocked_only[] = {
	"getvar:*", "download:*", "flash:*", "erase:*", "boot", "continue",
	"set_active:a", "set_active:b", "set_active:_a", "set_active:_b", NULL,
};

static enum kbp_fastboot refuse(const char **why, const char *reason)
{
	if (why)
		*why = reason;
	return KBP_FB_REFUSE;
}

enum kbp_fastboot kbp_fastboot(const struct kbp_device *d, const char *cmd, const char **why)
{
	if (why)
		*why = NULL;
	if (!d || !cmd)
		return refuse(why, "no command");
	if (strcmp(cmd, "flashing unlock") == 0) {
		if (d->unlocked)
			return KBP_FB_RUN;
		if (!d->unlock_allowed)
			return refuse(why, "unlocking is not allowed (Settings, Developer mode, Allow OEM unlocking)");
		return KBP_FB_WIPE;
	}
	if (strcmp(cmd, "flashing lock") == 0)
		return d->unlocked ? KBP_FB_WIPE : KBP_FB_RUN;
	if (any(cmd, both))
		return KBP_FB_RUN;
	if (d->unlocked)
		return any(cmd, unlocked_only) ? KBP_FB_RUN : refuse(why, "unknown command");
	if (any(cmd, locked_getvar))
		return KBP_FB_RUN;
	return refuse(why, "the device is locked");
}

int kbp_frp_allows_unlock(const uint8_t *block, size_t len)
{
	return block && len > 0 && (block[len - 1] & 1);
}

struct kbp_state kbp_boot_state(const struct kbp_device *d, const struct kbp_verdict *v)
{
	struct kbp_state s = {KBP_RED, KBP_WARN_THEN_POWER_OFF, 30};
	if (d && d->unlocked) {
		s.color = KBP_ORANGE;
		s.action = KBP_WARN_THEN_BOOT;
		s.wait_s = 10;
	} else if (d && v && v->verified) {
		s.color = v->custom_key ? KBP_YELLOW : KBP_GREEN;
		s.action = v->custom_key ? KBP_WARN_THEN_BOOT : KBP_BOOT;
		s.wait_s = v->custom_key ? 10 : 0;
	}
	return s;
}

const char *kbp_color_word(enum kbp_color c)
{
	switch (c) {
	case KBP_GREEN:
		return "green";
	case KBP_YELLOW:
		return "yellow";
	case KBP_ORANGE:
		return "orange";
	case KBP_RED:
		return "red";
	}
	return "red";
}

uint64_t kbp_rollback_next(const struct kbp_device *d, const struct kbp_verdict *v, const struct kbp_slot *s,
			   uint64_t stored, uint64_t image)
{
	if (!d || !v || !s || d->unlocked || !v->verified || !s->successful || s->unbootable)
		return stored;
	return image > stored ? image : stored;
}

int kbp_rescue(enum kbp_reason r, const char *bcb_command, int key_held)
{
	static const char recovery[] = "boot-recovery";
	if (r == KBP_REASON_RECOVERY || key_held)
		return 1;
	return bcb_command && strncmp(bcb_command, recovery, sizeof recovery) == 0;
}

struct out {
	char *buf;
	size_t size, n;
	int full;
};

static void put(struct out *o, const char *s)
{
	size_t k = strlen(s);
	if (o->full || o->n + k >= o->size) {
		o->full = 1;
		return;
	}
	memcpy(o->buf + o->n, s, k + 1);
	o->n += k;
}

int kbp_cmdline(char *buf, size_t size, const struct kbp_boot *b)
{
	static const char hex[] = "0123456789abcdef";
	struct out o = {buf, size, 0, 0};
	char slot[] = "androidboot.slot_suffix=_?";
	size_t i;
	if (!buf || size == 0 || !b || (b->slot != 'a' && b->slot != 'b') || b->color == KBP_RED)
		return -1;
	buf[0] = '\0';
	slot[sizeof slot - 2] = b->slot;
	put(&o, slot);
	put(&o, " androidboot.verifiedbootstate=");
	put(&o, kbp_color_word(b->color));
	if (b->vbmeta_digest && b->digest_len) {
		put(&o, " androidboot.vbmeta.digest=");
		for (i = 0; i < b->digest_len; i++) {
			char x[3] = {hex[b->vbmeta_digest[i] >> 4], hex[b->vbmeta_digest[i] & 15], '\0'};
			put(&o, x);
		}
	}
	if (!b->shipped)
		put(&o, " kario.factory=1");
	if (b->rescue)
		put(&o, " kario.rescue=1");
	if (o.full) {
		buf[0] = '\0';
		return -1;
	}
	return (int)o.n;
}

uint32_t kbp_crc32(const uint8_t *p, size_t n)
{
	uint32_t c = 0xffffffffu;
	int k;
	while (n--) {
		c ^= *p++;
		for (k = 0; k < 8; k++)
			c = (c >> 1) ^ (0xedb88320u & (0u - (c & 1)));
	}
	return ~c;
}

static uint32_t le32(const uint8_t *p)
{
	return (uint32_t)p[0] | (uint32_t)p[1] << 8 | (uint32_t)p[2] << 16 | (uint32_t)p[3] << 24;
}

int kbp_record_shipped(const uint8_t *buf, size_t len)
{
	if (!buf || len < KBP_RECORD_SIZE || memcmp(buf, "KRBP", 4) != 0 || buf[4] != 1)
		return 0;
	if (le32(buf + 12) != kbp_crc32(buf, 12))
		return 0;
	return buf[5] & 1;
}

static void put32(uint8_t *p, uint32_t v)
{
	p[0] = (uint8_t)v;
	p[1] = (uint8_t)(v >> 8);
	p[2] = (uint8_t)(v >> 16);
	p[3] = (uint8_t)(v >> 24);
}

int kbp_record_ship(uint8_t *buf, size_t len)
{
	if (!buf || len < KBP_RECORD_SIZE)
		return -1;
	memset(buf, 0, KBP_RECORD_SIZE);
	memcpy(buf, "KRBP", 4);
	buf[4] = 1;
	buf[5] = 1;
	put32(buf + 12, kbp_crc32(buf, 12));
	return 0;
}

#define STORE_CRC (KBP_STORE_SIZE - 4)

int kbp_store_read(const uint8_t *buf, size_t len, struct kbp_store *s)
{
	int i;
	if (!s)
		return 0;
	memset(s, 0, sizeof *s);
	if (!buf || len < KBP_STORE_SIZE || memcmp(buf, "KRBS", 4) != 0 || buf[4] != 1)
		return 0;
	if (le32(buf + STORE_CRC) != kbp_crc32(buf, STORE_CRC))
		return 0;
	s->unlocked = buf[5] & 1;
	s->seq = (uint16_t)(buf[6] | buf[7] << 8);
	for (i = 0; i < KBP_ROLLBACK_LOCATIONS; i++)
		s->rollback[i] = (uint64_t)le32(buf + 8 + 8 * i) | (uint64_t)le32(buf + 12 + 8 * i) << 32;
	return 1;
}

int kbp_store_write(uint8_t *buf, size_t len, const struct kbp_store *s)
{
	int i;
	if (!buf || !s || len < KBP_STORE_SIZE)
		return -1;
	memset(buf, 0, KBP_STORE_SIZE);
	memcpy(buf, "KRBS", 4);
	buf[4] = 1;
	buf[5] = s->unlocked ? 1 : 0;
	buf[6] = (uint8_t)s->seq;
	buf[7] = (uint8_t)(s->seq >> 8);
	for (i = 0; i < KBP_ROLLBACK_LOCATIONS; i++) {
		put32(buf + 8 + 8 * i, (uint32_t)s->rollback[i]);
		put32(buf + 12 + 8 * i, (uint32_t)(s->rollback[i] >> 32));
	}
	put32(buf + STORE_CRC, kbp_crc32(buf, STORE_CRC));
	return 0;
}

/* Whether sequence number n is ahead of m by less than half the range. */
static int ahead(uint16_t n, uint16_t m)
{
	return (uint16_t)(n - m) - 1u < 0x7fffu;
}

int kbp_store_pick(const uint8_t *copy0, const uint8_t *copy1, size_t len, struct kbp_store *s)
{
	struct kbp_store other;
	int have0, have1;
	if (!s)
		return -1;
	have1 = kbp_store_read(copy1, len, &other);
	have0 = kbp_store_read(copy0, len, s);
	if (have1 && (!have0 || ahead(other.seq, s->seq))) {
		*s = other;
		return 1;
	}
	return have0 ? 0 : -1;
}

int kbp_store_next(int read, struct kbp_store *s)
{
	if (s)
		s->seq++;
	return read == 0 ? 1 : 0;
}
