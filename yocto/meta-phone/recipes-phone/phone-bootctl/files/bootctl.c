// phone-bootctl: the Android A/B boot slots where the bootloader keeps them
// in AOSP's bootloader_control in the misc partition (U-Boot's boot control,
// the emulator's kario_boot; 43-phone-partitions.md). Its commands and
// lines are kario-bsp's phone-abslot's (ABL's GPT attributes), so that
// phone-initramfs and RAUC's backend (rauc-bootctl) take both alike.
//
//	phone-bootctl [--misc FILE] [--cmdline FILE] status
//	phone-bootctl [...] booted                  the slot this system started from
//	phone-bootctl [...] slots [--booted a|b]    the slots as phone-ota's boot state
//	phone-bootctl [...] get-state a|b           good (successful) or bad
//	phone-bootctl [...] mark-good [a|b] [--dry-run]
//	phone-bootctl [...] mark-unbootable a|b [--dry-run]
//	phone-bootctl [...] set-active a|b [--dry-run]
//	phone-bootctl [--misc FILE] next-boot recovery|bootloader|normal [--dry-run]
//
// The changes are those of AOSP's boot control (libboot_control.cpp):
// mark-good is MarkBootSuccessful (successful, and one try, so that a slot
// started on its last stays bootable), mark-unbootable SetSlotAsUnbootable
// (not successful, no tries), set-active SetActiveBootSlot (priority 15
// with 6 tries, the other below 15, the successful bit kept; dm-verity's
// mark cleared on a slot other than the one started). A slot is bootable
// while it has tries and no dm-verity mark, as U-Boot's ab_select_slot
// takes it, and good when it is bootable and successful; slots names the
// one ab_select_slot would start next. The slot started is
// androidboot.slot_suffix on the kernel command line, else the suffix the
// bootloader wrote when it chose. A bootloader_control that does not check
// out (CRC, magic, version, fewer than two slots) reads as the one AOSP
// makes then (both slots priority 7 with 7 tries, the one started
// successful), and a change writes it so. Nothing is written when the
// slots are as asked already; a change writes the 32 bytes at once and
// syncs them. next-boot leaves the bootloader AOSP's bootloader message
// for the next start in the command of misc's bootloader_message (its
// first 32 bytes): boot-recovery, which kario_boot turns into
// kario.rescue=1 (boot/policy's kbp_rescue), bootonce-bootloader, its way
// into fastboot, or none; kario_boot clears the command when it takes it,
// so only that start is changed. Nothing else of misc is written: the
// recovery's arguments AOSP puts after it mean nothing to rescue mode.
// The misc partition is the one the kernel names misc
// (PHONE_SYSFS and PHONE_DEV stand for /sys and /dev in tests); --misc
// names another file, --cmdline another kernel command line.
#define _GNU_SOURCE
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <limits.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

// bootloader_message_ab's slot_suffix, where bootloader_control is
// (AOSP's bootloader_message.h).
#define CONTROL_OFFSET 2048
#define CONTROL_SIZE 32
#define CRC_AT 28
#define MAGIC 0x42414342
#define VERSION 1
#define SLOTS_AT 12
#define ACTIVE_PRIORITY 15
#define ACTIVE_TRIES 6
#define DEFAULT_PRIORITY 7
#define DEFAULT_TRIES 7
// bootloader_message's command, at the start of misc.
#define COMMAND_SIZE 32

// next-boot's targets and the commands kario_boot takes for them.
static const char *const next_boots[][2] = {
	{"recovery", "boot-recovery"}, {"bootloader", "bootonce-bootloader"}, {"normal", ""}};

static uint32_t crc32(const uint8_t *p, size_t n)
{
	uint32_t c = 0xffffffff;
	while (n--) {
		c ^= *p++;
		for (int k = 0; k < 8; k++)
			c = (c >> 1) ^ (0xedb88320 & -(c & 1));
	}
	return ~c;
}

static uint32_t le32(const uint8_t *p) { return p[0] | p[1] << 8 | p[2] << 16 | (uint32_t)p[3] << 24; }
static void put32(uint8_t *p, uint32_t v) { p[0] = v; p[1] = v >> 8; p[2] = v >> 16; p[3] = v >> 24; }

static int fail(const char *what)
{
	fprintf(stderr, "phone-bootctl: %s\n", what);
	return -1;
}

// slot_metadata: priority in bits 0-3, tries remaining 4-6, successful 7;
// dm-verity's mark in bit 0 of the second byte.
static uint8_t *meta(uint8_t *c, char slot) { return c + SLOTS_AT + 2 * (slot - 'a'); }
static int priority(const uint8_t *m) { return m[0] & 0x0f; }
static int tries(const uint8_t *m) { return m[0] >> 4 & 7; }
static int successful(const uint8_t *m) { return m[0] >> 7; }
static int corrupted(const uint8_t *m) { return m[1] & 1; }
static void set_meta(uint8_t *m, int prio, int left, int ok) { m[0] = (uint8_t)(prio | left << 4 | ok << 7); }
static int bootable(const uint8_t *m) { return tries(m) && !corrupted(m); }
static int good(const uint8_t *m) { return bootable(m) && successful(m); }

static int valid(const uint8_t *c)
{
	return le32(c + CRC_AT) == crc32(c, CRC_AT) && le32(c + 4) == MAGIC && c[8] <= VERSION && (c[9] & 7) >= 2;
}

// AOSP's InitDefaultBootloaderControl for two slots, started the one started.
static void init_default(uint8_t *c, char started)
{
	memset(c, 0, CONTROL_SIZE);
	if (started) {
		c[0] = '_';
		c[1] = started;
	}
	put32(c + 4, MAGIC);
	c[8] = VERSION;
	c[9] = 2;
	for (char s = 'a'; s <= 'b'; s++)
		set_meta(meta(c, s), DEFAULT_PRIORITY, DEFAULT_TRIES, s == started);
	put32(c + CRC_AT, crc32(c, CRC_AT));
}

// The misc partition's device: the block device the kernel names misc.
static int find_misc(char *out, size_t n)
{
	const char *sys = getenv("PHONE_SYSFS"), *dev = getenv("PHONE_DEV");
	char dir[PATH_MAX];
	snprintf(dir, sizeof(dir), "%s/class/block", sys ? sys : "/sys");
	DIR *d = opendir(dir);
	if (!d)
		return fail("no /sys/class/block");
	struct dirent *de;
	int found = -1;
	while (found < 0 && (de = readdir(d))) {
		char path[sizeof(de->d_name) + 8], line[256], name[128] = "";
		int misc = 0;
		snprintf(path, sizeof(path), "%s/uevent", de->d_name);
		int ufd = openat(dirfd(d), path, O_RDONLY);
		FILE *f = ufd < 0 ? NULL : fdopen(ufd, "r");
		if (!f) {
			if (ufd >= 0)
				close(ufd);
			continue;
		}
		while (fgets(line, sizeof(line), f)) {
			if (strcmp(line, "PARTNAME=misc\n") == 0)
				misc = 1;
			else if (strncmp(line, "DEVNAME=", 8) == 0)
				snprintf(name, sizeof(name), "%.*s", (int)strcspn(line + 8, "\n"), line + 8);
		}
		fclose(f);
		if (misc && name[0]) {
			snprintf(out, n, "%s/%s", dev ? dev : "/dev", name);
			found = 0;
		}
	}
	closedir(d);
	return found < 0 ? fail("no partition named misc") : 0;
}

// The slot the bootloader says it started (its last androidboot.slot_suffix),
// else the suffix it wrote into bootloader_control (U-Boot writes "a",
// AOSP "_a"), else none.
static char booted(const char *cmdline, const uint8_t *c, int have)
{
	static char line[16384];
	char got = 0;
	FILE *f = fopen(cmdline, "r");
	size_t n = f ? fread(line, 1, sizeof(line) - 1, f) : 0;
	if (f)
		fclose(f);
	line[n] = 0;
	for (char *w = strtok(line, " \t\n"); w; w = strtok(NULL, " \t\n"))
		if (strncmp(w, "androidboot.slot_suffix=", 24) == 0)
			got = (w[24] == '_' && (w[25] == 'a' || w[25] == 'b') && !w[26]) ? w[25] : 0;
	if (got || !have)
		return got;
	const char *s = (const char *)c + (c[0] == '_');
	return (s[0] == 'a' || s[0] == 'b') && !s[1] ? s[0] : 0;
}

// The slot U-Boot's ab_select_slot starts next: of the bootable ones the
// higher priority, then the successful, then the more tries; a tie keeps
// slot a. None (0) when neither is bootable.
static char next_slot(uint8_t *c)
{
	char best = 0;
	for (char s = 'a'; s <= 'b'; s++) {
		const uint8_t *m = meta(c, s), *b = best ? meta(c, best) : NULL;
		if (!bootable(m))
			continue;
		if (!b || priority(m) > priority(b) ||
		    (priority(m) == priority(b) && (successful(m) > successful(b) ||
						    (successful(m) == successful(b) && tries(m) > tries(b)))))
			best = s;
	}
	return best;
}

static void show(uint8_t *c, char slot)
{
	const uint8_t *m = meta(c, slot);
	printf("slot %c: priority %d, tries left %d%s%s\n", slot, priority(m), tries(m), successful(m) ? ", successful" : "",
	       corrupted(m) ? ", dm-verity corrupted" : "");
}

static int usage(void)
{
	fprintf(stderr, "usage: phone-bootctl [--misc FILE] [--cmdline FILE] status | booted | slots [--booted a|b]\n"
			"       | get-state a|b | mark-good [a|b] | mark-unbootable a|b | set-active a|b\n"
			"       | next-boot recovery|bootloader|normal  [--dry-run]\n");
	return 2;
}

static int next_boot(const char *misc, const char *target, const char *command, int dry)
{
	int fd = open(misc, dry ? O_RDONLY : O_RDWR);
	if (fd < 0) {
		fprintf(stderr, "phone-bootctl: %s: %s\n", misc, strerror(errno));
		return 1;
	}
	uint8_t now[COMMAND_SIZE], want[COMMAND_SIZE] = {0};
	memcpy(want, command, strlen(command));
	ssize_t r = pread(fd, now, sizeof(now), 0);
	if (r != (ssize_t)sizeof(now)) {
		fprintf(stderr, "phone-bootctl: %s: %s\n", misc, r < 0 ? strerror(errno) : "short read");
		return 1;
	}
	if (memcmp(now, want, sizeof(want)) == 0) {
		printf("next boot: %s already\n", target);
		return 0;
	}
	if (dry) {
		printf("would next-boot %s (dry run)\n", target);
		return 0;
	}
	r = pwrite(fd, want, sizeof(want), 0);
	if (r != (ssize_t)sizeof(want) || fsync(fd) < 0) {
		fprintf(stderr, "phone-bootctl: %s: %s\n", misc, r < 0 || r == (ssize_t)sizeof(want) ? strerror(errno) : "short write");
		return 1;
	}
	printf("next boot: %s\n", target);
	return 0;
}

int main(int argc, char **argv)
{
	const char *misc = NULL, *cmd = NULL, *cmdline = "/proc/cmdline", *target = NULL, *command = NULL;
	char slot = 0, given_booted = 0;
	int dry = 0;
	static const char *const cmds[] = {"status", "booted", "slots", "get-state", "mark-good", "mark-unbootable", "set-active",
					   "next-boot"};
	for (int i = 1; i < argc; i++) {
		const char *a = argv[i];
		if (strcmp(a, "--misc") == 0 && i + 1 < argc)
			misc = argv[++i];
		else if (strcmp(a, "--cmdline") == 0 && i + 1 < argc)
			cmdline = argv[++i];
		else if (strcmp(a, "--booted") == 0 && i + 1 < argc && (argv[i + 1][0] == 'a' || argv[i + 1][0] == 'b') && !argv[i + 1][1])
			given_booted = argv[++i][0];
		else if (strcmp(a, "--dry-run") == 0)
			dry = 1;
		else if (cmd && !strcmp(cmd, "next-boot") && !target)
			target = a;
		else if (cmd && !slot && (a[0] == 'a' || a[0] == 'b') && !a[1])
			slot = a[0];
		else if (!cmd) {
			for (size_t k = 0; k < sizeof(cmds) / sizeof(cmds[0]); k++)
				if (strcmp(a, cmds[k]) == 0)
					cmd = cmds[k];
			if (!cmd)
				return usage();
		} else
			return usage();
	}
	for (size_t k = 0; target && k < sizeof(next_boots) / sizeof(next_boots[0]); k++)
		if (!strcmp(target, next_boots[k][0]))
			command = next_boots[k][1];
	if (cmd && !strcmp(cmd, "next-boot") && !command)
		return usage();
	int needs_slot = !cmd || !strcmp(cmd, "get-state") || !strcmp(cmd, "mark-unbootable") || !strcmp(cmd, "set-active");
	int takes_slot = needs_slot || !strcmp(cmd, "mark-good");
	if (!cmd || (needs_slot && !slot) || (slot && !takes_slot) || (given_booted && strcmp(cmd, "slots")))
		return usage();
	int writes = !strcmp(cmd, "mark-good") || !strcmp(cmd, "mark-unbootable") || !strcmp(cmd, "set-active");
	char dev[PATH_MAX];
	if (!misc) {
		if (find_misc(dev, sizeof(dev)) < 0)
			return 1;
		misc = dev;
	}
	if (command)
		return next_boot(misc, target, command, dry);
	int fd = open(misc, writes && !dry ? O_RDWR : O_RDONLY);
	if (fd < 0) {
		fprintf(stderr, "phone-bootctl: %s: %s\n", misc, strerror(errno));
		return 1;
	}
	uint8_t c[CONTROL_SIZE];
	ssize_t r = pread(fd, c, sizeof(c), CONTROL_OFFSET);
	if (r != (ssize_t)sizeof(c)) {
		fprintf(stderr, "phone-bootctl: %s: %s\n", misc, r < 0 ? strerror(errno) : "short read");
		return 1;
	}
	int have = valid(c);
	char now = booted(cmdline, c, have);
	if (!have) {
		fprintf(stderr, "phone-bootctl: no valid bootloader_control in %s: taken as AOSP's default, slot %c successful\n",
			misc, now ? now : '-');
		init_default(c, now);
	}
	if (!strcmp(cmd, "status")) {
		show(c, 'a');
		show(c, 'b');
		if (!now) {
			fail("cannot tell which slot booted");
			return 1;
		}
		printf("booted: %c\n", now);
		return 0;
	}
	if (!strcmp(cmd, "get-state")) {
		puts(good(meta(c, slot)) ? "good" : "bad");
		return 0;
	}
	if (!strcmp(cmd, "booted") || !strcmp(cmd, "slots") || (!strcmp(cmd, "mark-good") && !slot)) {
		if (given_booted)
			now = given_booted;
		if (!now) {
			fail("cannot tell which slot booted");
			return 1;
		}
		if (!strcmp(cmd, "booted")) {
			printf("%c\n", now);
			return 0;
		}
		if (!strcmp(cmd, "slots")) {
			char other = now == 'a' ? 'b' : 'a', next = next_slot(c);
			char g = good(meta(c, now)) || !good(meta(c, other)) ? now : other;
			if (!next)
				next = g;
			printf("slot=%c\ngood=%c\ntries=%d\nbooted=%c\n", next, g, next == g ? 0 : tries(meta(c, next)), now);
			return 0;
		}
		slot = now;
	}
	uint8_t n[CONTROL_SIZE];
	memcpy(n, c, sizeof(n));
	uint8_t *mine = meta(n, slot), *other = meta(n, slot == 'a' ? 'b' : 'a');
	if (!strcmp(cmd, "mark-good")) {
		if (good(mine) && have) {
			printf("slot %c is marked successful already\n", slot);
			return 0;
		}
		set_meta(mine, priority(mine), 1, 1);
	} else if (!strcmp(cmd, "mark-unbootable")) {
		set_meta(mine, priority(mine), 0, 0);
	} else {
		if (priority(other) >= ACTIVE_PRIORITY)
			set_meta(other, ACTIVE_PRIORITY - 1, tries(other), successful(other));
		set_meta(mine, ACTIVE_PRIORITY, ACTIVE_TRIES, successful(mine));
		if (slot != now)
			mine[1] &= (uint8_t)~1;
	}
	put32(n + CRC_AT, crc32(n, CRC_AT));
	if (have && memcmp(n, c, sizeof(n)) == 0) {
		printf("slot a and slot b are as asked already\n");
		return 0;
	}
	if (dry) {
		printf("would %s slot %c (dry run)\n", cmd, slot);
		return 0;
	}
	r = pwrite(fd, n, sizeof(n), CONTROL_OFFSET);
	if (r != (ssize_t)sizeof(n) || fsync(fd) < 0) {
		fprintf(stderr, "phone-bootctl: %s: %s\n", misc, r < 0 || r == (ssize_t)sizeof(n) ? strerror(errno) : "short write");
		return 1;
	}
	if (!strcmp(cmd, "mark-good"))
		printf("marked slot %c successful\n", slot);
	else
		printf("%s slot %c\n", !strcmp(cmd, "set-active") ? "made active" : "marked unbootable", slot);
	return 0;
}
