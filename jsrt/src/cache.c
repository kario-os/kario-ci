/* kario.cache (22-developer-api.md §9.2): the app's file cache. Each entry
 * is a file of its own in the data directory's kario-cache/, named by a
 * number, and a row of the index there (index.sqlite: its key, file, size,
 * time, and when it was used last), which a put adds once the file is
 * whole: the bytes go to <n>.part, are synced, and the part is renamed, so
 * a process killed or a power cut leaves no part of an entry under its
 * key. A put past the app's limit (KARIO_JSRT_CACHE_LIMIT_KB, else
 * CACHE_LIMIT) drops the entries used longest ago in the transaction that
 * adds it. The work is done on kario.db's thread, as jobs among its
 * operations (jsrt_db_job): the app's loop never waits for the disk, and
 * the state held, the exit and SIGTERM wait for it as for those. The
 * index's commits are not synced (WAL, synchronous=NORMAL): a power cut
 * may lose the last puts and uses, never the index or an entry's bytes;
 * the first use in a process deletes what the index does not name (parts,
 * the files of entries dropped) and the rows whose file is gone. get hands
 * over the file opened for reading, a KarioFile, which stays whole when its
 * entry is dropped or replaced (a put writes a new file). The API apps see
 * is cache.js (sdk/ts/node, which Node.js runs too). */
#define _GNU_SOURCE
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <sqlite3.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#include "cache_js.h"
#include "jsrt.h"

#define CACHE_LIMIT (256LL << 20)
/* Another process of the app (one still ending) holds the index this long at most. */
#define CACHE_BUSY_MS 5000
/* Streamed puts under way at once (cache.js's begin). */
#define CACHE_PARTS_MAX 16
#define CACHE_INDEX "index.sqlite"
#define PART_SUFFIX ".part"

enum { C_PUT, C_BEGIN, C_WRITE, C_COMMIT, C_ABORT, C_GET, C_DELETE, C_LIST, C_SIZE, C_COUNT };
static const char *const op_names[C_COUNT] = {"put", "begin", "write", "commit", "abort", "get", "delete", "list", "size"};

typedef struct {
	int64_t file, size;
} cache_part;

typedef struct {
	char *key;
	int64_t size, time;
} cache_row;

struct jsrt_cache {
	char *dir, *index;
	int64_t limit;
	/* The database thread's. */
	sqlite3 *conn;
	int64_t next_file, used;
	cache_part *parts;
	size_t nparts;
	/* The engine's thread. */
	JSValue api; /* cache.js's object, JS_UNDEFINED until the first use */
};

typedef struct {
	jsrt_cache *c;
	int kind;
	char *key; /* list's prefix */
	uint8_t *bytes;
	size_t n;
	int64_t part, time;
	/* The thread's until the job is done. */
	int failed, over;
	char *msg;
	int64_t value; /* begin's part, size's bytes, an entry's size, delete's whether there was one */
	int fd;        /* get's, -1 for none */
	cache_row *rows;
	size_t nrows;
	/* The engine's thread. */
	JSValue resolve, reject;
} cache_op;

/* ---- the thread ---- */

static void fail_with(cache_op *op, const char *msg)
{
	if (op->failed)
		return;
	op->failed = 1;
	op->msg = strdup(msg);
}

static void fail_errno(cache_op *op, const char *what, int err)
{
	char msg[160];
	snprintf(msg, sizeof msg, "%s: %s", what, strerror(err));
	fail_with(op, msg);
}

static void fail_sql(jsrt_cache *c, cache_op *op) { fail_with(op, sqlite3_errmsg(c->conn)); }

static char *file_path(jsrt_cache *c, int64_t file, const char *suffix)
{
	char *p = NULL;
	if (asprintf(&p, "%s/%lld%s", c->dir, (long long)file, suffix) < 0)
		return NULL;
	return p;
}

static void unlink_file(jsrt_cache *c, int64_t file, const char *suffix)
{
	char *p = file_path(c, file, suffix);
	if (p)
		unlink(p);
	free(p);
}

static sqlite3_stmt *stmt(jsrt_cache *c, cache_op *op, const char *sql)
{
	sqlite3_stmt *st = NULL;
	if (sqlite3_prepare_v2(c->conn, sql, -1, &st, NULL) != SQLITE_OK) {
		fail_sql(c, op);
		return NULL;
	}
	return st;
}

/* one is the single integer sql's row has (0 without a row), the
 * parameters text a and integer b (when not NULL, not -1). */
static int64_t one(jsrt_cache *c, cache_op *op, const char *sql, const char *a, int64_t b, int *found)
{
	sqlite3_stmt *st = stmt(c, op, sql);
	int64_t v = 0;
	if (found)
		*found = 0;
	if (!st)
		return 0;
	if (a)
		sqlite3_bind_text(st, 1, a, -1, SQLITE_STATIC);
	if (b != -1)
		sqlite3_bind_int64(st, a ? 2 : 1, b);
	int rc = sqlite3_step(st);
	if (rc == SQLITE_ROW) {
		v = sqlite3_column_int64(st, 0);
		if (found)
			*found = 1;
	} else if (rc != SQLITE_DONE) {
		fail_sql(c, op);
	}
	sqlite3_finalize(st);
	return v;
}

static int exec(jsrt_cache *c, cache_op *op, const char *sql)
{
	if (sqlite3_exec(c->conn, sql, NULL, NULL, NULL) == SQLITE_OK)
		return 0;
	fail_sql(c, op);
	return -1;
}

static int by_number(const void *a, const void *b)
{
	int64_t x = *(const int64_t *)a, y = *(const int64_t *)b;
	return x < y ? -1 : x > y;
}

static int contains(const int64_t *v, size_t n, int64_t x) { return n && bsearch(&x, v, n, sizeof *v, by_number) != NULL; }

/* number is a directory entry's file number, with what follows it in *rest. */
static int64_t number(const char *name, const char **rest)
{
	if (name[0] < '0' || name[0] > '9')
		return -1;
	char *end;
	long long v = strtoll(name, &end, 10);
	*rest = end;
	return v;
}

static int push(int64_t **v, size_t *n, size_t *cap, int64_t x)
{
	if (*n == *cap) {
		size_t more = *cap ? *cap * 2 : 64;
		int64_t *p = realloc(*v, more * sizeof *p);
		if (!p)
			return -1;
		*v = p;
		*cap = more;
	}
	(*v)[(*n)++] = x;
	return 0;
}

/* sweep, with the index's lock held: the files the index does not name
 * go (a part a process killed left, an entry's file a crash kept from
 * being deleted), and so do the rows whose file is gone (a power cut that
 * kept the row and lost the file's rename). */
static void sweep(jsrt_cache *c, cache_op *op)
{
	int64_t *named = NULL, *present = NULL;
	size_t nnamed = 0, cnamed = 0, npresent = 0, cpresent = 0;
	sqlite3_stmt *st = stmt(c, op, "SELECT file FROM entry ORDER BY file");
	while (st && sqlite3_step(st) == SQLITE_ROW)
		if (push(&named, &nnamed, &cnamed, sqlite3_column_int64(st, 0)) < 0)
			fail_with(op, "out of memory");
	sqlite3_finalize(st);
	DIR *d = op->failed ? NULL : opendir(c->dir);
	if (!d && !op->failed)
		fail_errno(op, "the cache's directory", errno);
	int64_t top = nnamed ? named[nnamed - 1] : 0;
	for (struct dirent *e; d && (e = readdir(d));) {
		const char *rest;
		int64_t n = number(e->d_name, &rest);
		if (n < 0)
			continue;
		if (n > top)
			top = n;
		if (!*rest && contains(named, nnamed, n)) {
			if (push(&present, &npresent, &cpresent, n) < 0)
				fail_with(op, "out of memory");
		} else if (!*rest || !strcmp(rest, PART_SUFFIX)) {
			unlinkat(dirfd(d), e->d_name, 0);
		}
	}
	if (d)
		closedir(d);
	if (npresent)
		qsort(present, npresent, sizeof *present, by_number);
	st = op->failed || npresent == nnamed ? NULL : stmt(c, op, "DELETE FROM entry WHERE file = ?1");
	for (size_t i = 0; st && i < nnamed; i++) {
		if (contains(present, npresent, named[i]))
			continue;
		sqlite3_bind_int64(st, 1, named[i]);
		if (sqlite3_step(st) != SQLITE_DONE)
			fail_sql(c, op);
		sqlite3_reset(st);
	}
	sqlite3_finalize(st);
	c->next_file = top + 1;
	free(named);
	free(present);
}

static int open_cache(jsrt_cache *c, cache_op *op)
{
	if (c->conn)
		return 0;
	if (mkdir(c->dir, 0700) < 0 && errno != EEXIST) {
		fail_errno(op, "the cache's directory", errno);
		return -1;
	}
	if (sqlite3_open_v2(c->index, &c->conn, SQLITE_OPEN_READWRITE | SQLITE_OPEN_CREATE | SQLITE_OPEN_NOMUTEX, NULL) != SQLITE_OK) {
		fail_with(op, c->conn ? sqlite3_errmsg(c->conn) : "out of memory");
		sqlite3_close(c->conn);
		c->conn = NULL;
		return -1;
	}
	sqlite3_busy_timeout(c->conn, CACHE_BUSY_MS);
	if (exec(c, op,
		 "PRAGMA locking_mode=EXCLUSIVE; PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA journal_size_limit=1048576; "
		 "CREATE TABLE IF NOT EXISTS entry(key TEXT PRIMARY KEY, file INTEGER NOT NULL UNIQUE, size INTEGER NOT NULL, "
		 "time INTEGER NOT NULL, used INTEGER NOT NULL); "
		 "CREATE INDEX IF NOT EXISTS entry_used ON entry(used); BEGIN IMMEDIATE") == 0) {
		sweep(c, op);
		c->used = one(c, op, "SELECT coalesce(max(used), 0) FROM entry", NULL, -1, NULL);
		if (!op->failed)
			exec(c, op, "COMMIT");
	}
	if (op->failed) {
		sqlite3_close(c->conn);
		c->conn = NULL;
		return -1;
	}
	return 0;
}

static int write_all(int fd, const uint8_t *p, size_t n)
{
	while (n) {
		ssize_t k = write(fd, p, n);
		if (k < 0 && errno == EINTR)
			continue;
		if (k <= 0)
			return k < 0 ? errno : EIO;
		p += k;
		n -= (size_t)k;
	}
	return 0;
}

/* finish syncs part file's bytes and renames it to the entry's name: 0, or
 * the errno (the part is gone then). */
static int finish(jsrt_cache *c, int64_t file)
{
	char *part = file_path(c, file, PART_SUFFIX), *whole = file_path(c, file, "");
	int err = part && whole ? 0 : ENOMEM;
	int fd = err ? -1 : open(part, O_WRONLY | O_CLOEXEC);
	if (!err && fd < 0)
		err = errno;
	if (fd >= 0) {
		if (fsync(fd) < 0)
			err = errno;
		close(fd);
	}
	if (!err && rename(part, whole) < 0)
		err = errno;
	if (err && part)
		unlink(part);
	free(part);
	free(whole);
	return err;
}

/* add makes file the entry of op's key in one transaction, dropping the
 * entry it replaces and those used longest ago while the entries are over
 * the limit; their files go once it is committed. */
static void add(jsrt_cache *c, cache_op *op, int64_t file, int64_t size)
{
	int64_t *gone = NULL;
	size_t ngone = 0, cgone = 0;
	if (exec(c, op, "BEGIN IMMEDIATE") < 0) {
		unlink_file(c, file, "");
		return;
	}
	int found;
	int64_t old = one(c, op, "SELECT file FROM entry WHERE key = ?1", op->key, -1, &found);
	if (found && push(&gone, &ngone, &cgone, old) < 0)
		fail_with(op, "out of memory");
	sqlite3_stmt *st = op->failed ? NULL : stmt(c, op, "INSERT OR REPLACE INTO entry(key, file, size, time, used) VALUES (?1, ?2, ?3, ?4, ?5)");
	if (st) {
		sqlite3_bind_text(st, 1, op->key, -1, SQLITE_STATIC);
		sqlite3_bind_int64(st, 2, file);
		sqlite3_bind_int64(st, 3, size);
		sqlite3_bind_int64(st, 4, op->time);
		sqlite3_bind_int64(st, 5, ++c->used);
		if (sqlite3_step(st) != SQLITE_DONE)
			fail_sql(c, op);
		sqlite3_finalize(st);
	}
	int64_t total = op->failed ? 0 : one(c, op, "SELECT coalesce(sum(size), 0) FROM entry", NULL, -1, NULL);
	st = op->failed || total <= c->limit ? NULL : stmt(c, op, "SELECT file, size FROM entry WHERE key != ?1 ORDER BY used");
	if (st)
		sqlite3_bind_text(st, 1, op->key, -1, SQLITE_STATIC);
	while (st && total > c->limit && sqlite3_step(st) == SQLITE_ROW) {
		if (push(&gone, &ngone, &cgone, sqlite3_column_int64(st, 0)) < 0)
			fail_with(op, "out of memory");
		total -= sqlite3_column_int64(st, 1);
	}
	sqlite3_finalize(st);
	st = op->failed ? NULL : stmt(c, op, "DELETE FROM entry WHERE file = ?1");
	for (size_t i = found ? 1 : 0; st && i < ngone; i++) {
		sqlite3_bind_int64(st, 1, gone[i]);
		if (sqlite3_step(st) != SQLITE_DONE)
			fail_sql(c, op);
		sqlite3_reset(st);
	}
	sqlite3_finalize(st);
	if (!op->failed)
		exec(c, op, "COMMIT");
	if (op->failed) {
		if (!sqlite3_get_autocommit(c->conn))
			sqlite3_exec(c->conn, "ROLLBACK", NULL, NULL, NULL);
		unlink_file(c, file, "");
	} else {
		for (size_t i = 0; i < ngone; i++)
			unlink_file(c, gone[i], "");
		op->value = size;
	}
	free(gone);
}

static cache_part *part_of(jsrt_cache *c, int64_t file)
{
	for (size_t i = 0; i < c->nparts; i++)
		if (c->parts[i].file == file)
			return &c->parts[i];
	return NULL;
}

static void part_drop(jsrt_cache *c, cache_part *p) { *p = c->parts[--c->nparts]; }

/* part_create makes a new part file, with n bytes of p in it: its number,
 * or -1 (op failed). */
static int64_t part_create(jsrt_cache *c, cache_op *op, const uint8_t *p, size_t n)
{
	int64_t file = c->next_file++;
	char *path = file_path(c, file, PART_SUFFIX);
	int fd = path ? open(path, O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, 0600) : -1;
	int err = !path ? ENOMEM : fd < 0 ? errno : write_all(fd, p, n);
	if (fd >= 0 && close(fd) < 0 && !err)
		err = errno;
	if (err) {
		if (fd >= 0)
			unlink(path);
		fail_errno(op, "not written", err);
		file = -1;
	}
	free(path);
	return file;
}

static void put(jsrt_cache *c, cache_op *op)
{
	int64_t file = part_create(c, op, op->bytes, op->n);
	if (file < 0)
		return;
	int err = finish(c, file);
	if (err) {
		fail_errno(op, "not written", err);
		return;
	}
	add(c, op, file, (int64_t)op->n);
}

static void part_write(jsrt_cache *c, cache_op *op)
{
	cache_part *p = part_of(c, op->part);
	if (!p) {
		fail_with(op, "no such put under way");
		return;
	}
	if (p->size + (int64_t)op->n > c->limit) {
		op->failed = op->over = 1;
		return;
	}
	char *path = file_path(c, p->file, PART_SUFFIX);
	int fd = path ? open(path, O_WRONLY | O_APPEND | O_CLOEXEC) : -1;
	int err = !path ? ENOMEM : fd < 0 ? errno : write_all(fd, op->bytes, op->n);
	if (fd >= 0 && close(fd) < 0 && !err)
		err = errno;
	free(path);
	if (err)
		fail_errno(op, "not written", err);
	else
		p->size += (int64_t)op->n;
}

static void commit(jsrt_cache *c, cache_op *op)
{
	cache_part *p = part_of(c, op->part);
	if (!p) {
		fail_with(op, "no such put under way");
		return;
	}
	int64_t file = p->file, size = p->size;
	part_drop(c, p);
	int err = finish(c, file);
	if (err)
		fail_errno(op, "not written", err);
	else
		add(c, op, file, size);
}

static void get(jsrt_cache *c, cache_op *op)
{
	int found;
	int64_t file = one(c, op, "SELECT file FROM entry WHERE key = ?1", op->key, -1, &found);
	if (!found)
		return;
	char *path = file_path(c, file, "");
	op->fd = path ? open(path, O_RDONLY | O_CLOEXEC) : -1;
	int err = op->fd < 0 ? (path ? errno : ENOMEM) : 0;
	free(path);
	if (err == ENOENT)
		one(c, op, "DELETE FROM entry WHERE key = ?1", op->key, -1, NULL);
	else if (err)
		fail_errno(op, "not read", err);
	else
		one(c, op, "UPDATE entry SET used = ?2 WHERE key = ?1", op->key, ++c->used, NULL);
}

static void del(jsrt_cache *c, cache_op *op)
{
	int found;
	int64_t file = one(c, op, "SELECT file FROM entry WHERE key = ?1", op->key, -1, &found);
	if (!found)
		return;
	one(c, op, "DELETE FROM entry WHERE key = ?1", op->key, -1, NULL);
	if (!op->failed) {
		unlink_file(c, file, "");
		op->value = 1;
	}
}

static void list(jsrt_cache *c, cache_op *op)
{
	sqlite3_stmt *st = stmt(c, op, "SELECT key, size, time FROM entry WHERE substr(key, 1, length(?1)) = ?1 ORDER BY used DESC");
	if (!st)
		return;
	sqlite3_bind_text(st, 1, op->key, -1, SQLITE_STATIC);
	size_t cap = 0;
	int rc = SQLITE_DONE;
	while (!op->failed && (rc = sqlite3_step(st)) == SQLITE_ROW) {
		if (op->nrows == cap) {
			size_t more = cap ? cap * 2 : 16;
			cache_row *r = realloc(op->rows, more * sizeof *r);
			if (!r) {
				fail_with(op, "out of memory");
				break;
			}
			op->rows = r;
			cap = more;
		}
		const char *k = (const char *)sqlite3_column_text(st, 0);
		cache_row *r = &op->rows[op->nrows];
		*r = (cache_row){strdup(k ? k : ""), sqlite3_column_int64(st, 1), sqlite3_column_int64(st, 2)};
		if (!r->key)
			fail_with(op, "out of memory");
		else
			op->nrows++;
	}
	if (!op->failed && rc != SQLITE_DONE)
		fail_sql(c, op);
	sqlite3_finalize(st);
}

static void run(jsrt *r, void *arg)
{
	cache_op *op = arg;
	jsrt_cache *c = op->c;
	if (op->kind == C_ABORT) {
		cache_part *p = part_of(c, op->part);
		if (p) {
			unlink_file(c, p->file, PART_SUFFIX);
			part_drop(c, p);
		}
		return;
	}
	if (open_cache(c, op) < 0)
		return;
	switch (op->kind) {
	case C_PUT:
		put(c, op);
		break;
	case C_BEGIN: {
		if (c->nparts == CACHE_PARTS_MAX) {
			char msg[64];
			snprintf(msg, sizeof msg, "%d puts under way at once", CACHE_PARTS_MAX);
			fail_with(op, msg);
			break;
		}
		cache_part *p = realloc(c->parts, (c->nparts + 1) * sizeof *p);
		if (!p) {
			fail_with(op, "out of memory");
			break;
		}
		c->parts = p;
		op->value = part_create(c, op, NULL, 0);
		if (op->value >= 0)
			c->parts[c->nparts++] = (cache_part){op->value, 0};
		break;
	}
	case C_WRITE:
		part_write(c, op);
		break;
	case C_COMMIT:
		commit(c, op);
		break;
	case C_GET:
		get(c, op);
		break;
	case C_DELETE:
		del(c, op);
		break;
	case C_LIST:
		list(c, op);
		break;
	case C_SIZE:
		op->value = one(c, op, "SELECT coalesce(sum(size), 0) FROM entry", NULL, -1, NULL);
		break;
	}
}

/* ---- the engine's thread ---- */

static void op_free(cache_op *op)
{
	free(op->key);
	free(op->bytes);
	free(op->msg);
	for (size_t i = 0; i < op->nrows; i++)
		free(op->rows[i].key);
	free(op->rows);
	free(op);
}

static JSValue entry(JSContext *ctx, const char *key, int64_t size, int64_t time)
{
	JSValue o = JS_NewObject(ctx);
	JS_SetPropertyStr(ctx, o, "key", JS_NewString(ctx, key));
	JS_SetPropertyStr(ctx, o, "size", JS_NewInt64(ctx, size));
	JS_SetPropertyStr(ctx, o, "time", JS_NewInt64(ctx, time));
	return o;
}

static JSValue outcome(JSContext *ctx, cache_op *op)
{
	switch (op->kind) {
	case C_PUT:
	case C_COMMIT:
		return entry(ctx, op->key, op->value, op->time);
	case C_BEGIN:
	case C_SIZE:
		return JS_NewInt64(ctx, op->value);
	case C_GET:
		if (op->fd < 0)
			return JS_UNDEFINED;
		JSValue f = jsrt_file_new(ctx, op->fd);
		op->fd = -1;
		return f;
	case C_DELETE:
		return JS_NewBool(ctx, op->value != 0);
	case C_LIST: {
		JSValue a = JS_NewArray(ctx);
		for (size_t i = 0; i < op->nrows; i++)
			JS_SetPropertyUint32(ctx, a, (uint32_t)i, entry(ctx, op->rows[i].key, op->rows[i].size, op->rows[i].time));
		return a;
	}
	}
	return JS_UNDEFINED;
}

/* done settles the operation once the thread did it (in jsrt_db_free, the
 * teardown, too). */
static void done(jsrt *r, void *arg)
{
	cache_op *op = arg;
	JSContext *ctx = r->ctx;
	JSValue v;
	int failed = op->failed;
	if (failed) {
		v = JS_NewObject(ctx);
		JS_SetPropertyStr(ctx, v, "message", JS_NewString(ctx, op->msg ? op->msg : "failed"));
		if (op->over)
			JS_SetPropertyStr(ctx, v, "over", JS_TRUE);
	} else {
		v = outcome(ctx, op);
		if (JS_IsException(v)) {
			v = JS_GetException(ctx);
			failed = 1;
		}
	}
	JS_FreeValue(ctx, JS_Call(ctx, failed ? op->reject : op->resolve, JS_UNDEFINED, 1, (JSValueConst *)&v));
	JS_FreeValue(ctx, v);
	JS_FreeValue(ctx, op->resolve);
	JS_FreeValue(ctx, op->reject);
	if (op->fd >= 0)
		close(op->fd);
	op_free(op);
}

static int64_t limit_of(void)
{
	const char *kb = getenv("KARIO_JSRT_CACHE_LIMIT_KB");
	long long v = kb ? atoll(kb) : 0;
	return v > 0 ? (int64_t)v << 10 : CACHE_LIMIT;
}

static jsrt_cache *cache_of(jsrt *r)
{
	if (r->cache)
		return r->cache;
	if (!r->data_dir || !*r->data_dir)
		return NULL;
	jsrt_cache *c = calloc(1, sizeof *c);
	if (!c)
		return NULL;
	if (asprintf(&c->dir, "%s/" JSRT_CACHE_DIR, r->data_dir) < 0 || asprintf(&c->index, "%s/" CACHE_INDEX, c->dir) < 0) {
		free(c->dir);
		free(c);
		return NULL;
	}
	c->limit = limit_of();
	c->api = JS_UNDEFINED;
	r->cache = c;
	return c;
}

static char *text(JSContext *ctx, JSValueConst v)
{
	size_t n;
	return JS_IsString(v) ? jsrt_utf8(ctx, v, &n) : NULL;
}

/* core(op, a, b, c): put(key, bytes, time), begin(), write(part, bytes),
 * commit(part, key, time), abort(part), get(key), delete(key),
 * list(prefix), size(); a promise of the outcome. cache.js checked the
 * arguments. */
static JSValue js_core(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv)
{
	jsrt *r = jsrt_of(ctx);
	const char *name = argc ? JS_ToCString(ctx, argv[0]) : NULL;
	if (!name)
		return JS_EXCEPTION;
	int kind = 0;
	while (kind < C_COUNT && strcmp(op_names[kind], name))
		kind++;
	JS_FreeCString(ctx, name);
	if (kind == C_COUNT)
		return JS_ThrowTypeError(ctx, "cache: no such operation");
	cache_op *op = calloc(1, sizeof *op);
	if (!op)
		return JS_ThrowOutOfMemory(ctx);
	*op = (cache_op){.c = r->cache, .kind = kind, .fd = -1, .resolve = JS_UNDEFINED, .reject = JS_UNDEFINED};
	JSValueConst a = argc > 1 ? argv[1] : JS_UNDEFINED, b = argc > 2 ? argv[2] : JS_UNDEFINED, c = argc > 3 ? argv[3] : JS_UNDEFINED;
	int bad = 0;
	switch (kind) {
	case C_PUT:
	case C_GET:
	case C_DELETE:
	case C_LIST:
		bad = !(op->key = text(ctx, a));
		break;
	case C_WRITE:
	case C_COMMIT:
	case C_ABORT:
		bad = JS_ToInt64(ctx, &op->part, a) < 0;
		if (!bad && kind == C_COMMIT)
			bad = !(op->key = text(ctx, b));
		break;
	}
	if (!bad && (kind == C_PUT || kind == C_COMMIT))
		bad = JS_ToInt64(ctx, &op->time, c) < 0;
	if (!bad && (kind == C_PUT || kind == C_WRITE)) {
		const uint8_t *p = jsrt_bytes_of(ctx, b, &op->n);
		op->bytes = malloc(op->n ? op->n : 1);
		bad = !p || !op->bytes;
		if (!bad && op->n)
			memcpy(op->bytes, p, op->n);
	}
	if (bad) {
		op_free(op);
		return JS_HasException(ctx) ? JS_EXCEPTION : JS_ThrowTypeError(ctx, "cache: %s: arguments the core does not take", op_names[kind]);
	}
	JSValue funcs[2];
	JSValue promise = JS_NewPromiseCapability(ctx, funcs);
	if (JS_IsException(promise)) {
		op_free(op);
		return promise;
	}
	op->resolve = funcs[0];
	op->reject = funcs[1];
	if (jsrt_db_job(r, run, done, op) < 0) {
		JS_FreeValue(ctx, op->resolve);
		JS_FreeValue(ctx, op->reject);
		op_free(op);
		JS_FreeValue(ctx, promise);
		return JS_ThrowPlainError(ctx, "cache: no thread to work on the cache");
	}
	return promise;
}

/* api is cache.js's object, compiled over the core at the first use. */
static JSValue api(JSContext *ctx)
{
	jsrt *r = jsrt_of(ctx);
	jsrt_cache *c = cache_of(r);
	if (!c)
		return JS_ThrowPlainError(ctx, "cache: the app has no data directory");
	if (!JS_IsUndefined(c->api))
		return JS_DupValue(ctx, c->api);
	JSValue factory = JS_Eval(ctx, jsrt_cache_js, sizeof jsrt_cache_js - 1, "<kario:cache>", JS_EVAL_TYPE_GLOBAL);
	if (JS_IsException(factory))
		return factory;
	JSValue args[2] = {JS_NewCFunction(ctx, js_core, "core", 4), JS_NewInt64(ctx, c->limit)};
	JSValue v = JS_Call(ctx, factory, JS_UNDEFINED, 2, (JSValueConst *)args);
	JS_FreeValue(ctx, args[0]);
	JS_FreeValue(ctx, factory);
	if (JS_IsException(v))
		return v;
	c->api = JS_DupValue(ctx, v);
	return v;
}

static const char *const cache_methods[] = {"put", "get", "delete", "list", "size"};

/* The module's cache stands in for cache.js's object, which an app that
 * never uses kario.cache does not compile: each method goes to the real one. */
static JSValue cache_method(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv, int magic)
{
	JSValue o = api(ctx);
	if (JS_IsException(o))
		return o;
	JSValue fn = JS_GetPropertyStr(ctx, o, cache_methods[magic]);
	JSValue ret = JS_Call(ctx, fn, o, argc, argv);
	JS_FreeValue(ctx, fn);
	JS_FreeValue(ctx, o);
	return ret;
}

void jsrt_cache_export(JSContext *ctx, JSModuleDef *m)
{
	JSValue o = JS_NewObject(ctx);
	for (int i = 0; i < (int)(sizeof cache_methods / sizeof cache_methods[0]); i++)
		JS_SetPropertyStr(ctx, o, cache_methods[i], JS_NewCFunctionMagic(ctx, cache_method, cache_methods[i], 1, JS_CFUNC_generic_magic, i));
	JS_DefinePropertyValueStr(ctx, o, "limit", JS_NewInt64(ctx, limit_of()), JS_PROP_ENUMERABLE);
	JS_SetModuleExport(ctx, m, "cache", o);
}

void jsrt_cache_free(jsrt *r)
{
	jsrt_cache *c = r->cache;
	if (!c)
		return;
	sqlite3_close(c->conn);
	JS_FreeValue(r->ctx, c->api);
	free(c->parts);
	free(c->dir);
	free(c->index);
	free(c);
	r->cache = NULL;
}
