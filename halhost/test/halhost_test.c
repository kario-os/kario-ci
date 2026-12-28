/* The HAL host's parts that need no binder device: the parcel, the
   servicemanager's table, the bridge's JSON, what gives the device to the
   HAL host's group, the sensors bridge's (sensors_test.c). */
#include "check.h"
#include "json.h"
#include "node.h"
#include "parcel.h"
#include "svcmgr.h"

#include <errno.h>
#include <fcntl.h>
#include <linux/android/binder.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

int failures;

struct rec {
	char log[2048];
	size_t len;
	struct parcel last;
};

static void logf_(struct rec *r, const char *fmt, ...)
{
	va_list ap;
	va_start(ap, fmt);
	int n = vsnprintf(r->log + r->len, sizeof r->log - r->len, fmt, ap);
	va_end(ap);
	if (n > 0 && (size_t)n < sizeof r->log - r->len)
		r->len += (size_t)n;
}

static void rec_acquire(void *ctx, uint32_t handle)
{
	logf_(ctx, "acquire %u;", handle);
}

static void rec_release(void *ctx, uint32_t handle, int dead)
{
	logf_(ctx, "release %u%s;", handle, dead ? " dead" : "");
}

static void rec_oneway(void *ctx, uint32_t handle, uint32_t code, struct parcel *p)
{
	struct rec *r = ctx;
	logf_(r, "oneway %u %u;", handle, code);
	parcel_free(&r->last);
	r->last = *p;
}

static const struct svcmgr_ops rec_ops = {rec_acquire, rec_release, rec_oneway};

/* The log since the last call. */
static const char *took(struct rec *r)
{
	static char out[sizeof r->log];
	memcpy(out, r->log, r->len + 1);
	r->len = 0;
	r->log[0] = 0;
	return out;
}

static void header(struct parcel *p, const char *iface)
{
	parcel_write_i32(p, SM_STRICT_MODE_PENALTY_GATHER);
	parcel_write_i32(p, SM_UNSET_WORK_SOURCE);
	parcel_write_i32(p, SM_SYSTEM_HEADER);
	parcel_write_string16(p, iface);
}

static int transact(struct svcmgr *m, uint32_t code, struct parcel *req, struct parcel *reply)
{
	parcel_init(reply);
	int ret = svcmgr_transact(m, code, req->data, req->size, req->offsets, req->noffsets, reply);
	parcel_free(req);
	return ret;
}

/* name and handle after the header, as add, register and unregister take them. */
static int name_handle(struct svcmgr *m, uint32_t code, const char *name, uint32_t handle, int extra)
{
	struct parcel req, reply;
	parcel_init(&req);
	header(&req, SM_IFACE);
	parcel_write_string16(&req, name);
	parcel_write_handle(&req, handle, 0x0c);
	for (int i = 0; i < extra; i++)
		parcel_write_i32(&req, 0);
	int ret = transact(m, code, &req, &reply);
	if (ret == 0) {
		struct parcel_reader r;
		int32_t status = -1;
		parcel_reader_init(&r, reply.data, reply.size, reply.offsets, reply.noffsets);
		CHECK(parcel_read_i32(&r, &status) == 0 && status == 0);
	}
	parcel_free(&reply);
	return ret;
}

static int add(struct svcmgr *m, const char *name, uint32_t handle)
{
	return name_handle(m, SM_ADD_SERVICE, name, handle, 2);
}

/* checkService(name): the handle, 0 for a null binder, -1 when malformed. */
static long check(struct svcmgr *m, const char *name)
{
	struct parcel req, reply;
	struct parcel_reader r;
	parcel_init(&req);
	header(&req, SM_IFACE);
	parcel_write_string16(&req, name);
	if (transact(m, SM_CHECK_SERVICE, &req, &reply) != 0)
		return -1;
	long out = -1;
	int32_t status;
	uint32_t type;
	uint64_t value;
	int32_t stability;
	parcel_reader_init(&r, reply.data, reply.size, reply.offsets, reply.noffsets);
	if (parcel_read_i32(&r, &status) == 0 && status == 0) {
		if (reply.noffsets == 0) {
			struct flat_binder_object obj;
			if (reply.size == 4 + sizeof obj + 4) {
				memcpy(&obj, reply.data + 4, sizeof obj);
				if (obj.hdr.type == BINDER_TYPE_BINDER && obj.binder == 0)
					out = 0;
			}
		} else if (parcel_read_object(&r, &type, &value, &stability) == 0 && type == BINDER_TYPE_HANDLE &&
			   stability == 0x0c) {
			out = (long)value;
		}
	}
	parcel_free(&reply);
	return out;
}

static void test_parcel(void)
{
	struct parcel p;
	struct parcel_reader r;
	int32_t v, stability;
	uint32_t type;
	uint64_t value;
	char s[PARCEL_STRING_MAX + 1];

	parcel_init(&p);
	parcel_write_i32(&p, -7);
	parcel_write_string16(&p, "abc");
	parcel_write_handle(&p, 0, 0);
	parcel_write_handle(&p, 3, 0x0c);
	parcel_write_string16(&p, "");
	CHECK(!p.failed);
	CHECK(p.size == 4 + (4 + 8) + (24 + 4) * 2 + (4 + 4));
	CHECK(p.noffsets == 1 && p.offsets[0] == 4 + 12 + 28);

	parcel_reader_init(&r, p.data, p.size, p.offsets, p.noffsets);
	CHECK(parcel_read_i32(&r, &v) == 0 && v == -7);
	CHECK(parcel_read_string16(&r, s) == 0 && !strcmp(s, "abc"));
	/* A null binder is no object: it is not at a listed offset. */
	CHECK(parcel_read_object(&r, &type, &value, &stability) < 0);
	r.pos += 28;
	CHECK(parcel_read_object(&r, &type, &value, &stability) == 0);
	CHECK(type == BINDER_TYPE_HANDLE && value == 3 && stability == 0x0c);
	CHECK(parcel_read_string16(&r, s) == 0 && !strcmp(s, ""));
	CHECK(parcel_read_i32(&r, &v) < 0);

	/* Truncated, not ASCII, too long. */
	parcel_reader_init(&r, p.data, 4 + 4 + 4, NULL, 0);
	r.pos = 4;
	CHECK(parcel_read_string16(&r, s) < 0);
	parcel_free(&p);
	parcel_init(&p);
	parcel_write_i32(&p, 1);
	parcel_write_i32(&p, 0xe9);
	parcel_reader_init(&r, p.data, p.size, NULL, 0);
	CHECK(parcel_read_string16(&r, s) < 0);
	parcel_free(&p);
	parcel_init(&p);
	parcel_write_i32(&p, PARCEL_STRING_MAX + 1);
	for (int i = 0; i < PARCEL_STRING_MAX + 1; i++)
		parcel_write_i32(&p, 0x00610061);
	parcel_reader_init(&r, p.data, p.size, NULL, 0);
	CHECK(parcel_read_string16(&r, s) < 0);
	parcel_free(&p);
}

static void test_svcmgr_table(void)
{
	static struct svcmgr m;
	struct rec rec = {0};
	struct parcel req, reply;
	svcmgr_init(&m, &rec_ops, &rec);

	parcel_init(&req);
	CHECK(transact(&m, SM_PING, &req, &reply) == 0 && reply.size == 0);
	parcel_init(&req);
	header(&req, SM_IFACE);
	CHECK(transact(&m, 99, &req, &reply) == -EBADMSG);
	parcel_init(&req);
	header(&req, "android.os.IOther");
	parcel_write_string16(&req, "x");
	CHECK(transact(&m, SM_CHECK_SERVICE, &req, &reply) == -EPERM);

	CHECK(check(&m, "a.b/default") == 0);
	CHECK(add(&m, "a.b/default", 5) == 0);
	CHECK(!strcmp(took(&rec), "acquire 5;"));
	CHECK(check(&m, "a.b/default") == 5);
	CHECK(add(&m, "a b", 6) == -EINVAL);
	CHECK(add(&m, "", 6) == -EINVAL);
	/* A null binder is no service. */
	CHECK(add(&m, "c.d/default", 0) == -EINVAL);
	CHECK(add(&m, "c.d/default", 5) == 0);
	CHECK(!strcmp(took(&rec), ""));

	parcel_init(&req);
	header(&req, SM_IFACE);
	parcel_write_i32(&req, 0xf);
	CHECK(transact(&m, SM_LIST_SERVICES, &req, &reply) == 0);
	{
		struct parcel_reader r;
		int32_t status, n;
		char a[PARCEL_STRING_MAX + 1], b[PARCEL_STRING_MAX + 1];
		parcel_reader_init(&r, reply.data, reply.size, NULL, 0);
		CHECK(parcel_read_i32(&r, &status) == 0 && status == 0);
		CHECK(parcel_read_i32(&r, &n) == 0 && n == 2);
		CHECK(parcel_read_string16(&r, a) == 0 && parcel_read_string16(&r, b) == 0);
		CHECK(!strcmp(a, "a.b/default") && !strcmp(b, "c.d/default"));
	}
	parcel_free(&reply);

	/* One holder of handle 5 left: no release yet. */
	CHECK(add(&m, "c.d/default", 8) == 0);
	CHECK(!strcmp(took(&rec), "acquire 8;"));
	CHECK(check(&m, "c.d/default") == 8);

	/* A dead process's services go, others stay. */
	svcmgr_dead(&m, 5);
	CHECK(!strcmp(took(&rec), "release 5 dead;"));
	CHECK(check(&m, "a.b/default") == 0);
	CHECK(check(&m, "c.d/default") == 8);
	parcel_free(&rec.last);
}

/* The name and handle in the last onRegistration, which the callee owns. */
static long registered(struct rec *rec, const char *name)
{
	struct parcel_reader r;
	int32_t policy, work, sys, stability;
	uint32_t type;
	uint64_t value;
	char iface[PARCEL_STRING_MAX + 1], got[PARCEL_STRING_MAX + 1];
	struct parcel *p = &rec->last;
	parcel_reader_init(&r, p->data, p->size, p->offsets, p->noffsets);
	if (parcel_read_i32(&r, &policy) < 0 || parcel_read_i32(&r, &work) < 0 || parcel_read_i32(&r, &sys) < 0 ||
	    parcel_read_string16(&r, iface) < 0 || parcel_read_string16(&r, got) < 0 ||
	    parcel_read_object(&r, &type, &value, &stability) < 0)
		return -1;
	if (sys != SM_SYSTEM_HEADER || strcmp(iface, SM_CALLBACK_IFACE) || strcmp(got, name) ||
	    type != BINDER_TYPE_HANDLE)
		return -1;
	return (long)value;
}

/* A HAL client's view of a restart: registerForNotifications, the service
   dies, comes back. */
static void test_svcmgr_notifications(void)
{
	static struct svcmgr m;
	struct rec rec = {0};
	const char *name = "kario.hal.test.IEcho/default";
	svcmgr_init(&m, &rec_ops, &rec);

	CHECK(name_handle(&m, SM_REGISTER_FOR_NOTIFICATIONS, name, 9, 0) == 0);
	CHECK(!strcmp(took(&rec), "acquire 9;"));
	/* Registering twice is once. */
	CHECK(name_handle(&m, SM_REGISTER_FOR_NOTIFICATIONS, name, 9, 0) == 0);
	CHECK(!strcmp(took(&rec), ""));

	CHECK(add(&m, name, 5) == 0);
	CHECK(!strcmp(took(&rec), "acquire 5;oneway 9 1;"));
	CHECK(registered(&rec, name) == 5);

	svcmgr_dead(&m, 5);
	CHECK(!strcmp(took(&rec), "release 5 dead;"));
	CHECK(check(&m, name) == 0);

	CHECK(add(&m, name, 6) == 0);
	CHECK(!strcmp(took(&rec), "acquire 6;oneway 9 1;"));
	CHECK(registered(&rec, name) == 6);

	/* A watcher registering after the service hears of it at once. */
	CHECK(name_handle(&m, SM_REGISTER_FOR_NOTIFICATIONS, name, 10, 0) == 0);
	CHECK(!strcmp(took(&rec), "acquire 10;oneway 10 1;"));
	CHECK(registered(&rec, name) == 6);

	CHECK(name_handle(&m, SM_UNREGISTER_FOR_NOTIFICATIONS, name, 9, 0) == 0);
	CHECK(!strcmp(took(&rec), "release 9;"));
	/* A dead watcher's watches go too. */
	svcmgr_dead(&m, 10);
	CHECK(!strcmp(took(&rec), "release 10 dead;"));
	CHECK(add(&m, name, 7) == 0);
	CHECK(!strcmp(took(&rec), "acquire 7;release 6;"));
	parcel_free(&rec.last);
}

static void test_json(void)
{
	char s[64];
	long long v;
	const char *line = "{\"id\":12,\"method\":\"echo\",\"params\":{\"x\":[1,{\"a\":null}],\"text\":\"h\\u00e9\\\"\\n\"}}";
	const char *p = json_find(line, "params");
	CHECK(json_find(line, "id") && json_int(json_find(line, "id"), &v) == 0 && v == 12);
	CHECK(json_string(json_find(line, "method"), s, sizeof s) == 0 && !strcmp(s, "echo"));
	CHECK(p && json_find(p, "text") && json_string(json_find(p, "text"), s, sizeof s) == 0);
	CHECK(!strcmp(s, "h\xc3\xa9\"\n"));
	CHECK(json_find(line, "text") == NULL);
	CHECK(json_find(line, "missing") == NULL);
	CHECK(json_string("\"\\ud83d\\ude00\"", s, sizeof s) == 0 && !strcmp(s, "\xf0\x9f\x98\x80"));
	CHECK(json_string("\"\\ud83d\"", s, sizeof s) < 0);
	CHECK(json_string("\"abcd\"", s, 4) < 0);
	CHECK(json_string("\"a\tb\"", s, sizeof s) < 0);
	CHECK(json_find("{\"a\":1,}", "b") == NULL);
	CHECK(json_find("{\"a\":[1,2}", "b") == NULL);
	CHECK(json_find("[1]", "a") == NULL);
	CHECK(json_int("1.5", &v) < 0 && json_int("\"1\"", &v) < 0);

	struct jbuf b = {0};
	jbuf_put_string(&b, "q\"\\\x01\xc3\xa9");
	CHECK(!b.failed && !strcmp(b.data, "\"q\\\"\\\\\\u0001\xc3\xa9\""));
	CHECK(json_string(b.data, s, sizeof s) == 0 && !strcmp(s, "q\"\\\x01\xc3\xa9"));
	jbuf_free(&b);
	jbuf_printf(&b, "%0300d", 1);
	CHECK(!b.failed && b.len == 300);
	jbuf_free(&b);
}

/* wt-svcuserhalhost (2026-12-16): the servicemanager, the fake and the
   bridge ran as root, as the device binderfs makes is root's and 0600. */
static void test_node(void)
{
	char dir[] = "/tmp/halhost_test.XXXXXX";
	CHECK(mkdtemp(dir) != NULL);
	char path[sizeof dir + 8];
	snprintf(path, sizeof path, "%s/hal", dir);
	/* Missing, and no binder-control beside it. */
	errno = 0;
	CHECK(node_make(path) < 0 && errno == ENOENT);
	int fd = open(path, O_CREAT | O_WRONLY | O_CLOEXEC, 0600);
	CHECK(fd >= 0);
	close(fd);
	/* There: binder-control is not asked. */
	CHECK(node_make(path) == 0);
	CHECK(node_give(path, getgid()) == 0);
	struct stat st;
	CHECK(stat(path, &st) == 0 && (st.st_mode & 07777) == 0660 && st.st_gid == getgid());
	CHECK(unlink(path) == 0);
	errno = 0;
	CHECK(node_give(path, getgid()) < 0 && errno == ENOENT);
	rmdir(dir);
}

int main(void)
{
	test_parcel();
	test_svcmgr_table();
	test_svcmgr_notifications();
	test_json();
	test_node();
	sensors_tests();
	if (failures) {
		fprintf(stderr, "halhost_test: %d failed\n", failures);
		return 1;
	}
	printf("halhost_test: ok\n");
	return 0;
}
