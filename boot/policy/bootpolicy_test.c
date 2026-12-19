/* Host tests of the bootloader rules (make bootpolicy-test). Every case
 * belongs to one of the seven rules of kario_bootpolicy.h. Linked with
 * permissive_test.c, a policy that lets everything through, and run with
 * --stub, it passes only when every rule has a case that fails there. */
#include "kario_bootpolicy.h"

#include <stdio.h>
#include <string.h>

#define RULES 7

static int failed[RULES + 1], cases, quiet;

#define CHECK(rule, cond, ...)                                  \
	do {                                                    \
		cases++;                                        \
		if (!(cond)) {                                  \
			failed[rule]++;                         \
			if (!quiet) {                           \
				printf("FAIL rule %d: ", rule); \
				printf(__VA_ARGS__);            \
				printf("\n");                   \
			}                                       \
		}                                               \
	} while (0)

static const char *fbname(enum kbp_fastboot f)
{
	return f == KBP_FB_RUN ? "run" : f == KBP_FB_WIPE ? "wipe" : "refuse";
}

static void fastboot(void)
{
	static const struct {
		int unlocked, allowed;
		const char *cmd;
		enum kbp_fastboot want;
	} t[] = {
		{0, 0, "getvar:current-slot", KBP_FB_RUN},
		{0, 0, "getvar:unlocked", KBP_FB_RUN},
		{0, 0, "getvar:slot-retry-count:a", KBP_FB_RUN},
		{0, 0, "getvar:kario-shipped", KBP_FB_RUN},
		{0, 0, "getvar:all", KBP_FB_REFUSE},
		{0, 0, "getvar:partition-size:system_a", KBP_FB_REFUSE},
		{0, 0, "getvar:max-download-size", KBP_FB_REFUSE},
		{0, 0, "getvar:current-slotx", KBP_FB_REFUSE},
		{0, 0, "reboot", KBP_FB_RUN},
		{0, 0, "reboot-bootloader", KBP_FB_RUN},
		{0, 0, "reboot-recovery", KBP_FB_REFUSE},
		{0, 0, "flashing get_unlock_ability", KBP_FB_RUN},
		{0, 0, KBP_SHIP_COMMAND, KBP_FB_RUN},
		{0, 0, "flash:boot_a", KBP_FB_REFUSE},
		{0, 0, "erase:userdata", KBP_FB_REFUSE},
		{0, 0, "download:00001000", KBP_FB_REFUSE},
		{0, 0, "boot", KBP_FB_REFUSE},
		{0, 0, "continue", KBP_FB_REFUSE},
		{0, 0, "set_active:b", KBP_FB_REFUSE},
		{0, 0, "oem unlock", KBP_FB_REFUSE},
		{0, 0, "oem device-info", KBP_FB_REFUSE},
		{0, 0, "flashing unlock_critical", KBP_FB_REFUSE},
		{0, 0, "", KBP_FB_REFUSE},
		{0, 0, "flashing unlock", KBP_FB_REFUSE},
		{0, 1, "flashing unlock", KBP_FB_WIPE},
		{0, 1, "flash:boot_a", KBP_FB_REFUSE},
		{0, 0, "flashing lock", KBP_FB_RUN},
		{1, 0, "flash:boot_a", KBP_FB_RUN},
		{1, 0, "erase:userdata", KBP_FB_RUN},
		{1, 0, "download:00001000", KBP_FB_RUN},
		{1, 0, "boot", KBP_FB_RUN},
		{1, 0, "continue", KBP_FB_RUN},
		{1, 0, "set_active:b", KBP_FB_RUN},
		{1, 0, "set_active:c", KBP_FB_REFUSE},
		{1, 0, "getvar:all", KBP_FB_RUN},
		{1, 0, "reboot", KBP_FB_RUN},
		{1, 0, KBP_SHIP_COMMAND, KBP_FB_RUN},
		{1, 0, "flashing lock", KBP_FB_WIPE},
		{1, 0, "flashing unlock", KBP_FB_RUN},
		{1, 0, "flashing unlock_critical", KBP_FB_REFUSE},
		{1, 0, "oem unlock", KBP_FB_REFUSE},
	};
	size_t i;
	for (i = 0; i < sizeof t / sizeof t[0]; i++) {
		struct kbp_device d = {t[i].unlocked, t[i].allowed, 0};
		const char *why = "unset";
		enum kbp_fastboot got = kbp_fastboot(&d, t[i].cmd, &why);
		CHECK(1, got == t[i].want, "%s, unlock %s: \"%s\" is %s, want %s", t[i].unlocked ? "unlocked" : "locked",
		      t[i].allowed ? "allowed" : "not allowed", t[i].cmd, fbname(got), fbname(t[i].want));
		CHECK(1, (got == KBP_FB_REFUSE) == (why != NULL && why[0] != '\0'), "\"%s\": %s with the reason %s",
		      t[i].cmd, fbname(got), why ? why : "(none)");
	}
	CHECK(1, kbp_fastboot(NULL, "reboot", NULL) == KBP_FB_REFUSE, "no device: not refused");
}

static void frp(void)
{
	uint8_t b[4096];
	memset(b, 0, sizeof b);
	CHECK(2, !kbp_frp_allows_unlock(b, sizeof b), "frp all zero allows unlocking");
	b[0] = 1;
	CHECK(2, !kbp_frp_allows_unlock(b, sizeof b), "frp's first byte allows unlocking");
	b[sizeof b - 1] = 0xfe;
	CHECK(2, !kbp_frp_allows_unlock(b, sizeof b), "a last byte 0xfe allows unlocking");
	b[sizeof b - 1] = 1;
	CHECK(2, kbp_frp_allows_unlock(b, sizeof b), "a last byte 0x01 does not allow unlocking");
	b[sizeof b - 1] = 0xff;
	CHECK(2, kbp_frp_allows_unlock(b, sizeof b), "a last byte 0xff does not allow unlocking");
	CHECK(2, !kbp_frp_allows_unlock(b, 0), "an empty block allows unlocking");
	CHECK(2, !kbp_frp_allows_unlock(NULL, 4096), "no block allows unlocking");
}

static void state(void)
{
	static const struct {
		int unlocked, verified, custom;
		enum kbp_color color;
		enum kbp_action action;
		unsigned wait;
	} t[] = {
		{0, 1, 0, KBP_GREEN, KBP_BOOT, 0},
		{0, 1, 1, KBP_YELLOW, KBP_WARN_THEN_BOOT, 10},
		{0, 0, 0, KBP_RED, KBP_WARN_THEN_POWER_OFF, 30},
		{0, 0, 1, KBP_RED, KBP_WARN_THEN_POWER_OFF, 30},
		{1, 1, 0, KBP_ORANGE, KBP_WARN_THEN_BOOT, 10},
		{1, 0, 0, KBP_ORANGE, KBP_WARN_THEN_BOOT, 10},
		{1, 1, 1, KBP_ORANGE, KBP_WARN_THEN_BOOT, 10},
	};
	size_t i;
	for (i = 0; i < sizeof t / sizeof t[0]; i++) {
		struct kbp_device d = {t[i].unlocked, 0, 1};
		struct kbp_verdict v = {t[i].verified, t[i].custom};
		struct kbp_state s = kbp_boot_state(&d, &v);
		CHECK(3, s.color == t[i].color && s.action == t[i].action && s.wait_s == t[i].wait,
		      "unlocked %d verified %d custom key %d: %s, action %d after %u s; want %s, %d after %u s",
		      t[i].unlocked, t[i].verified, t[i].custom, kbp_color_word(s.color), s.action, s.wait_s,
		      kbp_color_word(t[i].color), t[i].action, t[i].wait);
	}
	CHECK(3, strcmp(kbp_color_word(KBP_GREEN), "green") == 0 && strcmp(kbp_color_word(KBP_YELLOW), "yellow") == 0 &&
			 strcmp(kbp_color_word(KBP_ORANGE), "orange") == 0 && strcmp(kbp_color_word(KBP_RED), "red") == 0,
	      "the colours' words");
}

static void rollback(void)
{
	static const struct {
		int unlocked, verified, successful, unbootable;
		uint64_t stored, image, want;
	} t[] = {
		{0, 1, 1, 0, 3, 5, 5},
		{0, 1, 1, 0, 3, 3, 3},
		{0, 1, 1, 0, 3, 2, 3},
		{0, 1, 0, 0, 3, 5, 3},
		{0, 1, 1, 1, 3, 5, 3},
		{0, 1, 0, 1, 3, 5, 3},
		{1, 1, 1, 0, 3, 5, 3},
		{0, 0, 1, 0, 3, 5, 3},
	};
	size_t i;
	for (i = 0; i < sizeof t / sizeof t[0]; i++) {
		struct kbp_device d = {t[i].unlocked, 0, 1};
		struct kbp_verdict v = {t[i].verified, 0};
		struct kbp_slot s = {t[i].successful, t[i].unbootable};
		uint64_t got = kbp_rollback_next(&d, &v, &s, t[i].stored, t[i].image);
		CHECK(4, got == t[i].want,
		      "unlocked %d verified %d successful %d unbootable %d, stored %llu image %llu: %llu, want %llu",
		      t[i].unlocked, t[i].verified, t[i].successful, t[i].unbootable, (unsigned long long)t[i].stored,
		      (unsigned long long)t[i].image, (unsigned long long)got, (unsigned long long)t[i].want);
	}
}

static void words(void)
{
	char bcb[32], buf[256];
	uint8_t digest[32];
	struct kbp_boot b;
	size_t i;
	int n;

	CHECK(5, !kbp_rescue(KBP_REASON_NONE, NULL, 0), "rescue without a reason");
	CHECK(5, kbp_rescue(KBP_REASON_RECOVERY, NULL, 0), "no rescue for a recovery reboot reason");
	CHECK(5, !kbp_rescue(KBP_REASON_BOOTLOADER, NULL, 0), "rescue for a bootloader reboot reason");
	CHECK(5, !kbp_rescue(KBP_REASON_OTHER, NULL, 0), "rescue for another reboot reason");
	CHECK(5, kbp_rescue(KBP_REASON_NONE, NULL, 1), "no rescue with the key held");
	memset(bcb, 0, sizeof bcb);
	CHECK(5, !kbp_rescue(KBP_REASON_NONE, bcb, 0), "rescue for an empty bootloader message");
	memcpy(bcb, "boot-recovery", 13);
	CHECK(5, kbp_rescue(KBP_REASON_NONE, bcb, 0), "no rescue for boot-recovery");
	memcpy(bcb, "boot-recoveryx", 14);
	CHECK(5, !kbp_rescue(KBP_REASON_NONE, bcb, 0), "rescue for boot-recoveryx");
	memset(bcb, 'x', sizeof bcb);
	CHECK(5, !kbp_rescue(KBP_REASON_NONE, bcb, 0), "rescue for a full bootloader message of x");
	CHECK(5, !kbp_rescue(KBP_REASON_NONE, "boot", 0), "rescue for boot");

	for (i = 0; i < sizeof digest; i++)
		digest[i] = (uint8_t)(i * 9);
	b.slot = 'b';
	b.color = KBP_GREEN;
	b.vbmeta_digest = digest;
	b.digest_len = sizeof digest;
	b.shipped = 1;
	b.rescue = 0;
	n = kbp_cmdline(buf, sizeof buf, &b);
	{
		static const char want[] = "androidboot.slot_suffix=_b androidboot.verifiedbootstate=green "
					   "androidboot.vbmeta.digest="
					   "0009121b242d363f48515a636c757e879099a2abb4bdc6cfd8e1eaf3fc050e17";
		CHECK(5, n == (int)strlen(want) && strcmp(buf, want) == 0, "shipped, green, slot b: %d \"%s\"", n, buf);
		CHECK(5, kbp_cmdline(buf, strlen(want), &b) == -1 && buf[0] == '\0', "a buffer one byte short: no -1");
		CHECK(5, kbp_cmdline(buf, strlen(want) + 1, &b) == (int)strlen(want), "the exact buffer does not fit");
	}
	b.shipped = 0;
	b.rescue = 1;
	b.color = KBP_ORANGE;
	b.slot = 'a';
	b.vbmeta_digest = NULL;
	n = kbp_cmdline(buf, sizeof buf, &b);
	CHECK(5,
	      n > 0 && strcmp(buf, "androidboot.slot_suffix=_a androidboot.verifiedbootstate=orange kario.factory=1 "
				   "kario.rescue=1") == 0,
	      "not shipped, rescue, orange, no digest: \"%s\"", buf);
	CHECK(5, !strstr(buf, "root=") && !strstr(buf, "skip_initramfs"), "root= or skip_initramfs: \"%s\"", buf);
	b.color = KBP_YELLOW;
	b.shipped = 1;
	b.rescue = 0;
	n = kbp_cmdline(buf, sizeof buf, &b);
	CHECK(5, n > 0 && strcmp(buf, "androidboot.slot_suffix=_a androidboot.verifiedbootstate=yellow") == 0,
	      "shipped, yellow, no digest: \"%s\"", buf);
	b.color = KBP_RED;
	CHECK(5, kbp_cmdline(buf, sizeof buf, &b) == -1, "a red device gets a command line");
	b.color = KBP_GREEN;
	b.slot = 'c';
	CHECK(5, kbp_cmdline(buf, sizeof buf, &b) == -1, "slot c gets a command line");
	b.slot = 0;
	CHECK(5, kbp_cmdline(buf, sizeof buf, &b) == -1, "no slot gets a command line");
}

static void record(void)
{
	static const uint8_t check[] = "123456789";
	uint8_t r[KBP_RECORD_SIZE], c[KBP_RECORD_SIZE];
	uint32_t crc;
	size_t i;
	int bit;

	CHECK(6, kbp_crc32(check, 9) == 0xcbf43926u, "CRC-32 of 123456789: %08x", (unsigned)kbp_crc32(check, 9));
	memset(r, 0, sizeof r);
	CHECK(6, !kbp_record_shipped(r, sizeof r), "zeros read as shipped");
	memset(r, 0xff, sizeof r);
	CHECK(6, !kbp_record_shipped(r, sizeof r), "0xff (an erased flash) reads as shipped");
	CHECK(6, kbp_record_ship(r, sizeof r) == 0, "ship failed");
	CHECK(6, memcmp(r, "KRBP\001\001\0\0\0\0\0\0", 12) == 0, "the record's first 12 bytes");
	crc = kbp_crc32(r, 12);
	CHECK(6, r[12] == (uint8_t)crc && r[13] == (uint8_t)(crc >> 8) && r[14] == (uint8_t)(crc >> 16) &&
			 r[15] == (uint8_t)(crc >> 24),
	      "the CRC is not little endian after the 12 bytes");
	CHECK(6, kbp_record_shipped(r, sizeof r), "the shipped record reads as not shipped");
	CHECK(6, !kbp_record_shipped(r, sizeof r - 1), "a short record reads as shipped");
	CHECK(6, !kbp_record_shipped(NULL, sizeof r), "no record reads as shipped");
	CHECK(6, kbp_record_ship(c, sizeof c - 1) == -1, "ship into 15 bytes");
	for (i = 0; i < sizeof r; i++)
		for (bit = 0; bit < 8; bit++) {
			memcpy(c, r, sizeof c);
			c[i] ^= (uint8_t)(1 << bit);
			CHECK(6, !kbp_record_shipped(c, sizeof c), "byte %u bit %d flipped reads as shipped", (unsigned)i,
			      bit);
		}
	memcpy(c, r, sizeof c);
	c[4] = 2;
	crc = kbp_crc32(c, 12);
	c[12] = (uint8_t)crc, c[13] = (uint8_t)(crc >> 8), c[14] = (uint8_t)(crc >> 16), c[15] = (uint8_t)(crc >> 24);
	CHECK(6, !kbp_record_shipped(c, sizeof c), "a newer format (version 2) reads as shipped");
	memcpy(c, r, sizeof c);
	c[5] = 0;
	crc = kbp_crc32(c, 12);
	c[12] = (uint8_t)crc, c[13] = (uint8_t)(crc >> 8), c[14] = (uint8_t)(crc >> 16), c[15] = (uint8_t)(crc >> 24);
	CHECK(6, !kbp_record_shipped(c, sizeof c), "a whole record with the flag clear reads as shipped");
	CHECK(6, KBP_RECORD_OFFSET >= 4096 && KBP_RECORD_OFFSET + KBP_RECORD_SIZE <= 16384,
	      "the record is not in misc's vendor space after bootloader_message_ab");
}

static int store_is_new(const struct kbp_store *s)
{
	int i;
	for (i = 0; i < KBP_ROLLBACK_LOCATIONS; i++)
		if (s->rollback[i])
			return 0;
	return !s->unlocked;
}

static void store(void)
{
	static const uint8_t head[] = {'K', 'R', 'B', 'S', 1, 1, 1, 2, 3, 0, 0, 0, 0, 0, 0, 0};
	uint8_t r[KBP_STORE_SIZE + 1], c[KBP_STORE_SIZE];
	struct kbp_store s, t;
	uint32_t crc;
	size_t i;
	int bit;

	memset(&s, 0, sizeof s);
	s.unlocked = 1;
	s.seq = 0x0201;
	s.rollback[0] = 3;
	s.rollback[1] = 0x0102030405060708ull;
	s.rollback[3] = UINT64_MAX;
	CHECK(7, kbp_store_write(r, sizeof r, &s) == 0, "write failed");
	CHECK(7, memcmp(r, head, sizeof head) == 0, "the record's first 16 bytes");
	CHECK(7, r[16] == 8 && r[23] == 1, "index 1 is not little endian");
	crc = kbp_crc32(r, KBP_STORE_SIZE - 4);
	CHECK(7, r[40] == (uint8_t)crc && r[41] == (uint8_t)(crc >> 8) && r[42] == (uint8_t)(crc >> 16) &&
			 r[43] == (uint8_t)(crc >> 24),
	      "the CRC is not little endian after the 40 bytes");
	CHECK(7, kbp_store_read(r, KBP_STORE_SIZE, &t) == 1, "the record written does not read");
	CHECK(7, memcmp(&s, &t, sizeof s) == 0, "the record read is not the one written");
	s.unlocked = 0;
	CHECK(7, kbp_store_write(r, sizeof r, &s) == 0 && kbp_store_read(r, sizeof r, &t) == 1 && !t.unlocked &&
			 t.rollback[3] == UINT64_MAX && t.seq == 0x0201,
	      "a locked record reads unlocked or loses an index or its number");
	CHECK(7, kbp_store_write(c, sizeof c - 1, &s) == -1, "write into 43 bytes");
	CHECK(7, kbp_store_write(c, sizeof c, NULL) == -1, "write of no state");

	s.unlocked = 1;
	kbp_store_write(r, sizeof r, &s);
	for (i = 0; i < KBP_STORE_SIZE; i++)
		for (bit = 0; bit < 8; bit++) {
			memcpy(c, r, sizeof c);
			c[i] ^= (uint8_t)(1 << bit);
			CHECK(7, kbp_store_read(c, sizeof c, &t) == 0 && store_is_new(&t),
			      "byte %u bit %d flipped is not read as a new device's", (unsigned)i, bit);
		}
	CHECK(7, kbp_store_read(r, KBP_STORE_SIZE - 1, &t) == 0 && store_is_new(&t), "a short record reads");
	memset(c, 0xff, sizeof c);
	CHECK(7, kbp_store_read(c, sizeof c, &t) == 0 && store_is_new(&t), "an erased flash (0xff) reads");
	memset(c, 0, sizeof c);
	CHECK(7, kbp_store_read(c, sizeof c, &t) == 0 && store_is_new(&t), "zeros read");
	CHECK(7, kbp_store_read(NULL, sizeof c, &t) == 0 && store_is_new(&t), "no record reads");
	memcpy(c, r, sizeof c);
	c[4] = 2;
	crc = kbp_crc32(c, KBP_STORE_SIZE - 4);
	c[40] = (uint8_t)crc, c[41] = (uint8_t)(crc >> 8), c[42] = (uint8_t)(crc >> 16), c[43] = (uint8_t)(crc >> 24);
	CHECK(7, kbp_store_read(c, sizeof c, &t) == 0 && store_is_new(&t), "a newer format (version 2) reads");
	memcpy(c, r, sizeof c);
	memcpy(c, "KRBP", 4);
	crc = kbp_crc32(c, KBP_STORE_SIZE - 4);
	c[40] = (uint8_t)crc, c[41] = (uint8_t)(crc >> 8), c[42] = (uint8_t)(crc >> 16), c[43] = (uint8_t)(crc >> 24);
	CHECK(7, kbp_store_read(c, sizeof c, &t) == 0 && store_is_new(&t), "misc's shipped record reads as a store");
}

/* A record as a power cut while it is written leaves it: how 1, its
 * sector erased; 2, half written. */
static void tear(uint8_t *r, int how)
{
	size_t kept = how == 2 ? KBP_STORE_SIZE / 2 : 0;
	memset(r + kept, 0xff, KBP_STORE_SIZE - kept);
}

static void numbered(uint8_t *r, uint16_t seq, uint64_t index, int torn)
{
	struct kbp_store s;
	memset(&s, 0, sizeof s);
	s.seq = seq;
	s.rollback[0] = index;
	kbp_store_write(r, KBP_STORE_SIZE, &s);
	if (torn)
		tear(r, torn);
}

static const char *torn_word(int torn)
{
	return torn == 2 ? " half written" : torn ? " erased" : "";
}

static void copies(void)
{
	static const struct {
		uint16_t seq0, seq1;
		int torn0, torn1; /* tear's how, 0 for whole */
		int want;         /* the copy read, -1 for none */
	} t[] = {
		{1, 2, 0, 0, 1},
		{4, 3, 0, 0, 0},
		{1, 2, 0, 1, 0},
		{1, 2, 0, 2, 0},
		{4, 3, 1, 0, 1},
		{4, 3, 2, 0, 1},
		{1, 2, 1, 1, -1},
		{1, 2, 2, 2, -1},
		{4, 3, 2, 1, -1},
		{0, 0, 0, 1, 0},
		{7, 7, 0, 0, 0},
		{0xffff, 0, 0, 0, 1},
		{0, 0xffff, 0, 0, 0},
		{1, 0x8000, 0, 0, 1},
		{1, 0x8001, 0, 0, 0},
	};
	uint8_t flash[2][KBP_STORE_SIZE];
	struct kbp_store s, next, got;
	size_t i;
	int read, to, n, cut, bad = 0;

	for (i = 0; i < sizeof t / sizeof t[0]; i++) {
		numbered(flash[0], t[i].seq0, 10, t[i].torn0);
		numbered(flash[1], t[i].seq1, 11, t[i].torn1);
		read = kbp_store_pick(flash[0], flash[1], KBP_STORE_SIZE, &s);
		CHECK(7,
		      read == t[i].want &&
			      (read < 0 ? store_is_new(&s)
					: s.rollback[0] == (uint64_t)(10 + read) && s.seq == (read ? t[i].seq1 : t[i].seq0)),
		      "copy 0 number %u%s, copy 1 number %u%s: copy %d read (index %llu, number %u), want %d",
		      (unsigned)t[i].seq0, torn_word(t[i].torn0), (unsigned)t[i].seq1, torn_word(t[i].torn1), read,
		      (unsigned long long)s.rollback[0], (unsigned)s.seq, t[i].want);
		next = s;
		to = kbp_store_next(t[i].want, &next);
		CHECK(7, to == (t[i].want == 0 ? 1 : 0) && next.seq == (uint16_t)(s.seq + 1),
		      "after copy %d (number %u) was read the next record goes over copy %d as number %u",
		      t[i].want, (unsigned)s.seq, to, (unsigned)next.seq);
	}
	CHECK(7, kbp_store_pick(flash[0], flash[1], KBP_STORE_SIZE, NULL) == -1, "a pick into no state");
	numbered(flash[0], 1, 10, 0);
	CHECK(7, kbp_store_pick(flash[0], NULL, KBP_STORE_SIZE, &s) == 0 && s.rollback[0] == 10,
	      "copy 0 not read beside no copy 1");
	CHECK(7, kbp_store_pick(flash[0], flash[0], KBP_STORE_SIZE - 1, &s) == -1 && store_is_new(&s),
	      "short copies read");

	/* Saves as a bootloader makes them, across the number's wrap, each
	 * first cut short after the erase and then half written: what is read
	 * after a cut is the record before the save, after the save the new
	 * one. */
	memset(flash[1], 0xff, KBP_STORE_SIZE);
	numbered(flash[0], 0xfffd, 100, 0);
	read = kbp_store_pick(flash[0], flash[1], KBP_STORE_SIZE, &s);
	for (n = 1; n <= 6; n++) {
		next = s;
		next.rollback[0] = 100 + (uint64_t)n;
		to = kbp_store_next(read, &next);
		for (cut = 1; cut <= 2; cut++) {
			kbp_store_write(flash[to], KBP_STORE_SIZE, &next);
			tear(flash[to], cut);
			if (kbp_store_pick(flash[0], flash[1], KBP_STORE_SIZE, &got) != read ||
			    got.rollback[0] != s.rollback[0])
				bad++;
		}
		kbp_store_write(flash[to], KBP_STORE_SIZE, &next);
		read = kbp_store_pick(flash[0], flash[1], KBP_STORE_SIZE, &s);
		if (read != to || s.rollback[0] != 100 + (uint64_t)n || s.seq != next.seq)
			bad++;
	}
	CHECK(7, bad == 0, "%d of the 18 reads after 6 saves, cut short or done, not the record before or the one saved",
	      bad);
}

int main(int argc, char **argv)
{
	int stub = argc > 1 && strcmp(argv[1], "--stub") == 0, r, bad = 0;
	quiet = stub;
	fastboot();
	frp();
	state();
	rollback();
	words();
	record();
	store();
	copies();
	if (stub) {
		for (r = 1; r <= RULES; r++)
			if (!failed[r]) {
				printf("FAIL rule %d: no case fails against the permissive stub\n", r);
				bad = 1;
			}
		if (!bad)
			printf("bootpolicy: each of the %d rules has a case the permissive stub fails\n", RULES);
		return bad;
	}
	for (r = 1; r <= RULES; r++)
		bad += failed[r];
	printf("bootpolicy: %d cases, %d failed\n", cases, bad);
	return bad != 0;
}
