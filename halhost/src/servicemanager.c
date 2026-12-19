/* phone-hal-servicemanager <device>: the context manager of a binder
   device of its own (docs/24-sku-framework.md section 8.10.4). <device>
   is made on its binderfs (binder-control beside it) when missing.

   phone-hal-servicemanager --make <group> <device>: <device> made when
   missing and given to <group> (0660), by root before the servicemanager
   and the HAL services start as users of that group (docs/17 section
   5.8): binder-control and the nodes it makes are root's alone. */
#include "node.h"
#include "svcmgr.h"

#include <errno.h>
#include <fcntl.h>
#include <grp.h>
#include <linux/android/binder.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/socket.h>
#include <sys/un.h>
#include <unistd.h>

#define MAP_BYTES (128 * 1024)

struct out {
	uint8_t *data;
	size_t size, cap;
	/* Parcels the commands point at, freed once the kernel took them. */
	struct parcel *keep;
	size_t nkeep, keepcap;
	/* One-way transactions of the transaction being handled, sent after
	   its reply. */
	struct parcel *later;
	uint32_t *later_handle, *later_code;
	size_t nlater, latercap;
};

static void put(struct out *o, const void *p, size_t n)
{
	if (o->size + n > o->cap) {
		size_t cap = o->cap ? o->cap * 2 : 1024;
		while (cap < o->size + n)
			cap *= 2;
		uint8_t *d = realloc(o->data, cap);
		if (!d) {
			fprintf(stderr, "phone-hal-servicemanager: out of memory\n");
			exit(1);
		}
		o->data = d;
		o->cap = cap;
	}
	memcpy(o->data + o->size, p, n);
	o->size += n;
}

static void put_cmd(struct out *o, uint32_t cmd, const void *arg, size_t n)
{
	put(o, &cmd, sizeof cmd);
	if (n)
		put(o, arg, n);
}

static struct parcel *keep(struct out *o, struct parcel *p)
{
	if (o->nkeep == o->keepcap) {
		size_t cap = o->keepcap ? o->keepcap * 2 : 8;
		struct parcel *k = realloc(o->keep, cap * sizeof *k);
		if (!k) {
			fprintf(stderr, "phone-hal-servicemanager: out of memory\n");
			exit(1);
		}
		o->keep = k;
		o->keepcap = cap;
	}
	o->keep[o->nkeep] = *p;
	return &o->keep[o->nkeep++];
}

static void put_transaction(struct out *o, uint32_t cmd, uint32_t handle, uint32_t code, uint32_t flags,
			    struct parcel *p)
{
	struct parcel *k = keep(o, p);
	struct binder_transaction_data tr;
	memset(&tr, 0, sizeof tr);
	tr.target.handle = handle;
	tr.code = code;
	tr.flags = flags;
	tr.data_size = k->size;
	tr.offsets_size = k->noffsets * sizeof(binder_size_t);
	tr.data.ptr.buffer = (binder_uintptr_t)(uintptr_t)k->data;
	tr.data.ptr.offsets = (binder_uintptr_t)(uintptr_t)k->offsets;
	put_cmd(o, cmd, &tr, sizeof tr);
}

static void op_acquire(void *ctx, uint32_t handle)
{
	struct out *o = ctx;
	struct binder_handle_cookie hc = {.handle = handle, .cookie = handle};
	put_cmd(o, BC_ACQUIRE, &handle, sizeof handle);
	put_cmd(o, BC_REQUEST_DEATH_NOTIFICATION, &hc, sizeof hc);
}

static void op_release(void *ctx, uint32_t handle, int dead)
{
	struct out *o = ctx;
	if (!dead) {
		struct binder_handle_cookie hc = {.handle = handle, .cookie = handle};
		put_cmd(o, BC_CLEAR_DEATH_NOTIFICATION, &hc, sizeof hc);
	}
	put_cmd(o, BC_RELEASE, &handle, sizeof handle);
}

static void op_oneway(void *ctx, uint32_t handle, uint32_t code, struct parcel *p)
{
	struct out *o = ctx;
	if (p->failed) {
		parcel_free(p);
		return;
	}
	if (o->nlater == o->latercap) {
		size_t cap = o->latercap ? o->latercap * 2 : 4;
		struct parcel *l = realloc(o->later, cap * sizeof *l);
		uint32_t *h = realloc(o->later_handle, cap * sizeof *h);
		uint32_t *c = realloc(o->later_code, cap * sizeof *c);
		if (!l || !h || !c) {
			fprintf(stderr, "phone-hal-servicemanager: out of memory\n");
			exit(1);
		}
		o->later = l;
		o->later_handle = h;
		o->later_code = c;
		o->latercap = cap;
	}
	o->later[o->nlater] = *p;
	o->later_handle[o->nlater] = handle;
	o->later_code[o->nlater++] = code;
}

static const struct svcmgr_ops ops = {op_acquire, op_release, op_oneway};

static void transaction(struct svcmgr *m, struct out *o, const struct binder_transaction_data *tr)
{
	struct parcel reply;
	parcel_init(&reply);
	int status = svcmgr_transact(m, tr->code, (const void *)(uintptr_t)tr->data.ptr.buffer, tr->data_size,
				     (const uint64_t *)(uintptr_t)tr->data.ptr.offsets,
				     tr->offsets_size / sizeof(binder_size_t), &reply);
	binder_uintptr_t buffer = tr->data.ptr.buffer;
	put_cmd(o, BC_FREE_BUFFER, &buffer, sizeof buffer);
	if (!(tr->flags & TF_ONE_WAY)) {
		if (status) {
			parcel_free(&reply);
			parcel_write_i32(&reply, status);
			put_transaction(o, BC_REPLY, 0, 0, TF_STATUS_CODE, &reply);
		} else {
			put_transaction(o, BC_REPLY, 0, 0, 0, &reply);
		}
	} else {
		parcel_free(&reply);
	}
	for (size_t i = 0; i < o->nlater; i++)
		put_transaction(o, BC_TRANSACTION, o->later_handle[i], o->later_code[i], TF_ONE_WAY, &o->later[i]);
	o->nlater = 0;
}

/* The commands the kernel sent; -1 when one cannot be read. */
static int commands(struct svcmgr *m, struct out *o, const uint8_t *p, size_t n)
{
	while (n >= sizeof(uint32_t)) {
		uint32_t cmd;
		memcpy(&cmd, p, sizeof cmd);
		size_t arg = _IOC_SIZE(cmd);
		p += sizeof cmd;
		n -= sizeof cmd;
		if (arg > n)
			return -1;
		switch (cmd) {
		case BR_TRANSACTION: {
			struct binder_transaction_data tr;
			memcpy(&tr, p, sizeof tr);
			transaction(m, o, &tr);
			break;
		}
		case BR_REPLY: {
			struct binder_transaction_data tr;
			memcpy(&tr, p, sizeof tr);
			binder_uintptr_t buffer = tr.data.ptr.buffer;
			put_cmd(o, BC_FREE_BUFFER, &buffer, sizeof buffer);
			break;
		}
		case BR_INCREFS:
		case BR_ACQUIRE: {
			struct binder_ptr_cookie pc;
			memcpy(&pc, p, sizeof pc);
			put_cmd(o, cmd == BR_INCREFS ? BC_INCREFS_DONE : BC_ACQUIRE_DONE, &pc, sizeof pc);
			break;
		}
		case BR_DEAD_BINDER: {
			binder_uintptr_t cookie;
			memcpy(&cookie, p, sizeof cookie);
			put_cmd(o, BC_DEAD_BINDER_DONE, &cookie, sizeof cookie);
			svcmgr_dead(m, (uint32_t)cookie);
			break;
		}
		case BR_FAILED_REPLY:
		case BR_DEAD_REPLY:
			/* A watcher gone before its notification: its death comes. */
			break;
		case BR_ERROR: {
			int32_t err;
			memcpy(&err, p, sizeof err);
			fprintf(stderr, "phone-hal-servicemanager: binder error %d\n", err);
			break;
		}
		default:
			/* BR_NOOP, BR_TRANSACTION_COMPLETE, BR_RELEASE, BR_DECREFS,
			   BR_SPAWN_LOOPER, BR_CLEAR_DEATH_NOTIFICATION_DONE and the
			   newer ones: nothing to answer. */
			break;
		}
		p += arg;
		n -= arg;
	}
	return 0;
}

static int open_device(const char *path)
{
	int fd = open(path, O_RDWR | O_CLOEXEC);
	if (fd >= 0 || errno != ENOENT)
		return fd;
	if (node_make(path) < 0) {
		fprintf(stderr, "phone-hal-servicemanager: %s: not there, nor made through the binder-control beside it: %s\n",
			path, strerror(errno));
		return -1;
	}
	return open(path, O_RDWR | O_CLOEXEC);
}

static int make_device(const char *group, const char *path)
{
	struct group *g = getgrnam(group);
	if (!g) {
		fprintf(stderr, "phone-hal-servicemanager: no group %s\n", group);
		return 1;
	}
	if (node_make(path) < 0) {
		fprintf(stderr, "phone-hal-servicemanager: %s: not made through the binder-control beside it: %s\n", path,
			strerror(errno));
		return 1;
	}
	if (node_give(path, g->gr_gid) < 0) {
		fprintf(stderr, "phone-hal-servicemanager: %s: not given to %s: %s\n", path, group, strerror(errno));
		return 1;
	}
	return 0;
}

/* systemd's readiness (Type=notify), without libsystemd. */
static void notify_ready(void)
{
	const char *path = getenv("NOTIFY_SOCKET");
	struct sockaddr_un sa = {.sun_family = AF_UNIX};
	if (!path || (path[0] != '/' && path[0] != '@') || strlen(path) >= sizeof sa.sun_path)
		return;
	size_t n = strlen(path);
	memcpy(sa.sun_path, path, n);
	if (sa.sun_path[0] == '@')
		sa.sun_path[0] = 0;
	int fd = socket(AF_UNIX, SOCK_DGRAM | SOCK_CLOEXEC, 0);
	if (fd < 0)
		return;
	sendto(fd, "READY=1", 7, MSG_NOSIGNAL, (struct sockaddr *)&sa, offsetof(struct sockaddr_un, sun_path) + n);
	close(fd);
}

int main(int argc, char **argv)
{
	if (argc == 4 && !strcmp(argv[1], "--make"))
		return make_device(argv[2], argv[3]);
	if (argc != 2) {
		fprintf(stderr, "usage: phone-hal-servicemanager <binder device>\n"
				"       phone-hal-servicemanager --make <group> <binder device>\n");
		return 2;
	}
	const char *path = argv[1];
	int fd = open_device(path);
	if (fd < 0) {
		fprintf(stderr, "phone-hal-servicemanager: %s: %s\n", path, strerror(errno));
		return 1;
	}
	struct binder_version version;
	if (ioctl(fd, BINDER_VERSION, &version) < 0 || version.protocol_version != BINDER_CURRENT_PROTOCOL_VERSION) {
		fprintf(stderr, "phone-hal-servicemanager: %s: not a binder of protocol %d\n", path,
			BINDER_CURRENT_PROTOCOL_VERSION);
		return 1;
	}
	if (mmap(NULL, MAP_BYTES, PROT_READ, MAP_PRIVATE, fd, 0) == MAP_FAILED) {
		fprintf(stderr, "phone-hal-servicemanager: %s: mmap: %s\n", path, strerror(errno));
		return 1;
	}
	struct flat_binder_object self;
	memset(&self, 0, sizeof self);
	self.hdr.type = BINDER_TYPE_BINDER;
	if (ioctl(fd, BINDER_SET_CONTEXT_MGR_EXT, &self) < 0) {
		int zero = 0;
		if (ioctl(fd, BINDER_SET_CONTEXT_MGR, &zero) < 0) {
			fprintf(stderr, "phone-hal-servicemanager: %s: context manager: %s\n", path, strerror(errno));
			return 1;
		}
	}

	static struct svcmgr m;
	struct out o = {0};
	svcmgr_init(&m, &ops, &o);
	put_cmd(&o, BC_ENTER_LOOPER, NULL, 0);
	fprintf(stderr, "phone-hal-servicemanager: the context manager of %s\n", path);
	notify_ready();

	uint8_t in[32 * 1024];
	for (;;) {
		struct binder_write_read bwr = {
			.write_size = o.size,
			.write_buffer = (binder_uintptr_t)(uintptr_t)o.data,
			.read_size = sizeof in,
			.read_buffer = (binder_uintptr_t)(uintptr_t)in,
		};
		/* Retried with the same bwr: the kernel goes on from write_consumed. */
		int ret;
		while ((ret = ioctl(fd, BINDER_WRITE_READ, &bwr)) < 0 && errno == EINTR)
			;
		if (ret < 0) {
			fprintf(stderr, "phone-hal-servicemanager: %s: BINDER_WRITE_READ: %s\n", path, strerror(errno));
			return 1;
		}
		if (bwr.write_consumed < o.size) {
			fprintf(stderr, "phone-hal-servicemanager: the kernel took %llu of %zu bytes of commands\n",
				(unsigned long long)bwr.write_consumed, o.size);
			return 1;
		}
		o.size = 0;
		for (size_t i = 0; i < o.nkeep; i++)
			parcel_free(&o.keep[i]);
		o.nkeep = 0;
		if (commands(&m, &o, in, bwr.read_consumed) < 0) {
			fprintf(stderr, "phone-hal-servicemanager: a command past the end of what the kernel sent\n");
			return 1;
		}
	}
}
