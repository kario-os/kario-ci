/* kario.db (22-developer-api.md §9.2): the app's SQLite database, one file
 * in its data directory that a thread of its own opens and works on, so
 * the app's loop never waits for the disk. The API apps see is db.js
 * (sdk/ts/node, which Node.js runs too), compiled the first time an app
 * uses kario.db, over the core here: core(op, a, b) queues an operation
 * for the thread and returns a promise, which the engine's thread settles
 * once the thread has done it and woken the loop (an eventfd). Operations
 * run one at a time in the order they came. The file is in WAL mode with
 * synchronous=FULL and the lock held (locking_mode=EXCLUSIVE, so no shared
 * memory file): a commit is on disk before its promise resolves, and a
 * process killed or a power cut leaves the last commit. The file is at
 * most the app's limit (KARIO_JSRT_DB_LIMIT_KB, else DB_LIMIT), which no
 * SQL can raise: the authorizer refuses ATTACH and the PRAGMAs that would
 * change the limit, the journal or the locking. The state handed over on
 * "background", the exit and SIGTERM wait for the operations queued
 * before them (store.c). Other storage of the app's (kario.cache, cache.c)
 * runs on the same thread as jobs among the operations (jsrt_db_job), and
 * is waited for as they are. */
#define _GNU_SOURCE
#include <errno.h>
#include <pthread.h>
#include <signal.h>
#include <sqlite3.h>
#include <stdatomic.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>
#include <sys/eventfd.h>
#include <sys/statvfs.h>
#include <unistd.h>

#include "db_js.h"
#include "jsrt.h"

#define DB_LIMIT (256LL << 20)
/* SQLite's parser and code generator recurse with the SQL's nesting. */
#define DB_STACK (1 << 20)
/* At most this much of a result (8 bytes a value besides text and bytes)
 * goes to the engine: a larger one is read in pages (LIMIT). */
#define DB_MAX_RESULT (16 << 20)
/* A disk with less free space than this is full; else SQLITE_FULL is the
 * app's limit. */
#define DB_DISK_SPARE (1 << 20)
/* Another process of the app (one still ending) holds the lock this long at most. */
#define DB_BUSY_MS 5000
/* SQLite's default SQLITE_MAX_VARIABLE_NUMBER. */
#define DB_MAX_PARAMS 32766

enum { OP_EXEC, OP_PREPARE, OP_RUN, OP_ALL, OP_GET, OP_FINALIZE, OP_BEGIN, OP_COMMIT, OP_ROLLBACK, OP_SIZE, OP_COUNT, OP_JOB = OP_COUNT };
static const char *const op_names[OP_COUNT] = {"exec", "prepare", "run", "all", "get", "finalize", "begin", "commit", "rollback", "size"};

typedef struct {
	int type; /* SQLITE_NULL, _INTEGER, _FLOAT, _TEXT, _BLOB */
	int64_t i;
	double f;
	char *p; /* text (with a NUL after it) or bytes, malloc'd */
	size_t n;
} db_val;

typedef struct db_op {
	struct db_op *next;
	long seq;
	int kind;
	char *sql; /* NULL: the prepared statement stmt */
	long stmt;
	db_val *params;
	int nparams;
	/* The thread's until the operation is done. */
	int failed, errcode, full;
	char *msg;
	int ncols;
	char **names;
	db_val *cells;
	size_t ncells, cap;
	int64_t changes, value; /* run's; value: prepare's id, size's bytes, run's last rowid */
	/* OP_JOB's (jsrt_db_job). */
	jsrt_job *job, *job_done;
	void *job_arg;
	/* The engine's thread only. */
	JSValue resolve, reject;
} db_op;

typedef struct {
	long id;
	sqlite3_stmt *st;
} db_stmt;

struct jsrt_db {
	pthread_mutex_t mu;
	pthread_cond_t idle; /* broadcast after each operation */
	char *path, *dir;
	int64_t limit;
	int thread;
	int work_fd;
	pthread_t tid;
	/* Under mu. */
	db_op *head, *tail; /* queued, not yet taken */
	db_op *done;        /* done, not yet settled (newest first) */
	long finished;      /* the last operation done */
	int quit;
	atomic_long queued; /* the newest operation (SIGTERM's handler reads it) */
	atomic_int busy;    /* an operation is queued or under way */
	atomic_int term;
	atomic_long term_seq;
	/* The thread's. */
	sqlite3 *conn;
	db_stmt *stmts;
	size_t nstmts;
	long next_stmt;
	/* The engine's thread. */
	JSValue api; /* db.js's object, JS_UNDEFINED until the first use */
};

static _Atomic(jsrt_db *) term_db;

/* ---- the thread ---- */

static void val_free(db_val *v)
{
	free(v->p);
	v->p = NULL;
}

static void op_free(db_op *op)
{
	free(op->sql);
	for (int i = 0; i < op->nparams; i++)
		val_free(&op->params[i]);
	free(op->params);
	free(op->msg);
	for (int i = 0; i < op->ncols; i++)
		free(op->names[i]);
	free(op->names);
	for (size_t i = 0; i < op->ncells; i++)
		val_free(&op->cells[i]);
	free(op->cells);
	free(op);
}

static void fail_with(db_op *op, const char *msg)
{
	op->failed = 1;
	free(op->msg);
	op->msg = strdup(msg);
}

/* at_limit: SQLITE_FULL with room on the disk is the app's limit. */
static int at_limit(jsrt_db *d)
{
	struct statvfs st;
	return statvfs(d->dir, &st) == 0 && (unsigned long long)st.f_bavail * st.f_frsize >= DB_DISK_SPARE;
}

static void fail(jsrt_db *d, db_op *op)
{
	op->errcode = sqlite3_extended_errcode(d->conn);
	fail_with(op, sqlite3_errmsg(d->conn));
	if ((op->errcode & 0xff) == SQLITE_FULL && at_limit(d))
		op->full = 1;
}

/* What no SQL of the app may do: another file, or the limit, the journal,
 * the locking and the temporary store changed. */
static int authorize(void *opaque, int action, const char *a1, const char *a2, const char *db, const char *trigger)
{
	static const char *const kept[] = {"max_page_count", "journal_mode", "locking_mode", "synchronous", "writable_schema",
					   "temp_store", "temp_store_directory", "data_store_directory", "journal_size_limit", "mmap_size"};
	if (action == SQLITE_ATTACH || action == SQLITE_DETACH)
		return SQLITE_DENY;
	if (action == SQLITE_PRAGMA && a2) {
		for (size_t i = 0; i < sizeof kept / sizeof kept[0]; i++)
			if (a1 && !strcasecmp(a1, kept[i]))
				return SQLITE_DENY;
	}
	return SQLITE_OK;
}

static int open_db(jsrt_db *d, db_op *op)
{
	int rc = sqlite3_open_v2(d->path, &d->conn, SQLITE_OPEN_READWRITE | SQLITE_OPEN_CREATE | SQLITE_OPEN_NOMUTEX, NULL);
	if (rc == SQLITE_OK) {
		sqlite3_extended_result_codes(d->conn, 1);
		sqlite3_busy_timeout(d->conn, DB_BUSY_MS);
		sqlite3_db_config(d->conn, SQLITE_DBCONFIG_DEFENSIVE, 1, NULL);
		sqlite3_db_config(d->conn, SQLITE_DBCONFIG_DQS_DML, 0, NULL);
		sqlite3_db_config(d->conn, SQLITE_DBCONFIG_DQS_DDL, 0, NULL);
		rc = sqlite3_exec(d->conn,
				  "PRAGMA locking_mode=EXCLUSIVE; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; "
				  "PRAGMA foreign_keys=ON; PRAGMA temp_store=MEMORY; PRAGMA journal_size_limit=4194304",
				  NULL, NULL, NULL);
	}
	sqlite3_stmt *st = NULL;
	if (rc == SQLITE_OK)
		rc = sqlite3_prepare_v2(d->conn, "PRAGMA page_size", -1, &st, NULL);
	if (rc == SQLITE_OK && sqlite3_step(st) == SQLITE_ROW) {
		int64_t page = sqlite3_column_int64(st, 0);
		char sql[64];
		snprintf(sql, sizeof sql, "PRAGMA max_page_count=%lld", (long long)(d->limit / (page > 0 ? page : 4096)));
		rc = sqlite3_exec(d->conn, sql, NULL, NULL, NULL);
	}
	sqlite3_finalize(st);
	if (rc == SQLITE_OK)
		rc = sqlite3_set_authorizer(d->conn, authorize, NULL);
	if (rc != SQLITE_OK) {
		op->errcode = d->conn ? sqlite3_extended_errcode(d->conn) : rc;
		fail_with(op, d->conn ? sqlite3_errmsg(d->conn) : sqlite3_errstr(rc));
		sqlite3_close(d->conn);
		d->conn = NULL;
		return -1;
	}
	return 0;
}

static sqlite3_stmt *find(jsrt_db *d, long id, size_t *at)
{
	for (size_t i = 0; i < d->nstmts; i++) {
		if (d->stmts[i].id == id) {
			if (at)
				*at = i;
			return d->stmts[i].st;
		}
	}
	return NULL;
}

/* compile prepares op's SQL, one statement: a second after it fails. */
static sqlite3_stmt *compile(jsrt_db *d, db_op *op)
{
	sqlite3_stmt *st = NULL;
	const char *tail = NULL;
	unsigned flags = op->kind == OP_PREPARE ? SQLITE_PREPARE_PERSISTENT : 0;
	if (sqlite3_prepare_v3(d->conn, op->sql, -1, flags, &st, &tail) != SQLITE_OK) {
		fail(d, op);
		return NULL;
	}
	if (!st) {
		fail_with(op, "the SQL holds no statement");
		return NULL;
	}
	sqlite3_stmt *more = NULL;
	int rc = tail && *tail ? sqlite3_prepare_v2(d->conn, tail, -1, &more, NULL) : SQLITE_OK;
	if (rc != SQLITE_OK || more) {
		if (rc != SQLITE_OK)
			fail(d, op);
		else
			fail_with(op, "one statement at a time (exec runs several)");
		sqlite3_finalize(more);
		sqlite3_finalize(st);
		return NULL;
	}
	return st;
}

static int bind(jsrt_db *d, db_op *op, sqlite3_stmt *st)
{
	for (int i = 0; i < op->nparams; i++) {
		db_val *v = &op->params[i];
		int rc;
		switch (v->type) {
		case SQLITE_INTEGER:
			rc = sqlite3_bind_int64(st, i + 1, v->i);
			break;
		case SQLITE_FLOAT:
			rc = sqlite3_bind_double(st, i + 1, v->f);
			break;
		case SQLITE_TEXT:
			rc = sqlite3_bind_text64(st, i + 1, v->p, v->n, SQLITE_STATIC, SQLITE_UTF8);
			break;
		case SQLITE_BLOB:
			rc = sqlite3_bind_blob64(st, i + 1, v->p ? v->p : "", v->n, SQLITE_STATIC);
			break;
		default:
			rc = sqlite3_bind_null(st, i + 1);
		}
		if (rc != SQLITE_OK) {
			fail(d, op);
			return -1;
		}
	}
	return 0;
}

static int add_row(db_op *op, sqlite3_stmt *st, size_t *bytes)
{
	if (op->ncells + (size_t)op->ncols > op->cap) {
		size_t cap = op->cap ? op->cap * 2 : 64;
		while (cap < op->ncells + (size_t)op->ncols)
			cap *= 2;
		db_val *c = realloc(op->cells, cap * sizeof *c);
		if (!c) {
			fail_with(op, "out of memory");
			return -1;
		}
		op->cells = c;
		op->cap = cap;
	}
	for (int i = 0; i < op->ncols; i++) {
		db_val v = {.type = sqlite3_column_type(st, i)};
		switch (v.type) {
		case SQLITE_INTEGER:
			v.i = sqlite3_column_int64(st, i);
			break;
		case SQLITE_FLOAT:
			v.f = sqlite3_column_double(st, i);
			break;
		case SQLITE_TEXT:
		case SQLITE_BLOB: {
			const void *p = v.type == SQLITE_TEXT ? (const void *)sqlite3_column_text(st, i) : sqlite3_column_blob(st, i);
			v.n = (size_t)sqlite3_column_bytes(st, i);
			v.p = malloc(v.n + 1);
			if (!v.p) {
				fail_with(op, "out of memory");
				return -1;
			}
			if (v.n)
				memcpy(v.p, p, v.n);
			v.p[v.n] = 0;
			break;
		}
		}
		*bytes += 8 + v.n;
		op->cells[op->ncells++] = v;
	}
	if (*bytes > DB_MAX_RESULT) {
		char msg[96];
		snprintf(msg, sizeof msg, "the result is over %d MB (read it in pages, with LIMIT)", DB_MAX_RESULT >> 20);
		fail_with(op, msg);
		return -1;
	}
	return 0;
}

static void query(jsrt_db *d, db_op *op)
{
	sqlite3_stmt *st = op->sql ? compile(d, op) : find(d, op->stmt, NULL);
	if (!st) {
		if (!op->failed)
			fail_with(op, "no such statement (finalized)");
		return;
	}
	if (bind(d, op, st) == 0) {
		if (op->kind != OP_RUN) {
			int n = sqlite3_column_count(st);
			op->names = calloc((size_t)n + 1, sizeof *op->names);
			for (int i = 0; op->names && i < n; i++) {
				const char *name = sqlite3_column_name(st, i);
				op->names[op->ncols] = strdup(name ? name : "");
				if (op->names[op->ncols])
					op->ncols++;
			}
			if (op->ncols < n)
				fail_with(op, "out of memory");
		}
		size_t bytes = 0;
		int rc = SQLITE_DONE;
		while (!op->failed && (rc = sqlite3_step(st)) == SQLITE_ROW) {
			if (op->kind == OP_RUN)
				continue;
			if (add_row(op, st, &bytes) < 0)
				break;
			if (op->kind == OP_GET) {
				rc = SQLITE_DONE;
				break;
			}
		}
		if (!op->failed && rc != SQLITE_DONE)
			fail(d, op);
		op->changes = sqlite3_changes64(d->conn);
		op->value = sqlite3_last_insert_rowid(d->conn);
	}
	if (op->sql) {
		sqlite3_finalize(st);
	} else {
		sqlite3_reset(st);
		sqlite3_clear_bindings(st);
	}
}

static void exec(jsrt_db *d, db_op *op, const char *sql)
{
	if (sqlite3_exec(d->conn, sql, NULL, NULL, NULL) != SQLITE_OK)
		fail(d, op);
}

static void run_op(jsrt *r, jsrt_db *d, db_op *op)
{
	if (op->kind == OP_JOB) {
		op->job(r, op->job_arg);
		return;
	}
	if (!d->conn && open_db(d, op) < 0)
		return;
	switch (op->kind) {
	case OP_EXEC:
		exec(d, op, op->sql);
		break;
	case OP_BEGIN:
		exec(d, op, "BEGIN IMMEDIATE");
		break;
	case OP_COMMIT:
		exec(d, op, "COMMIT");
		if (op->failed && !sqlite3_get_autocommit(d->conn))
			sqlite3_exec(d->conn, "ROLLBACK", NULL, NULL, NULL);
		break;
	case OP_ROLLBACK:
		if (!sqlite3_get_autocommit(d->conn))
			exec(d, op, "ROLLBACK");
		break;
	case OP_PREPARE: {
		sqlite3_stmt *st = compile(d, op);
		if (!st)
			break;
		db_stmt *s = realloc(d->stmts, (d->nstmts + 1) * sizeof *s);
		if (!s) {
			sqlite3_finalize(st);
			fail_with(op, "out of memory");
			break;
		}
		d->stmts = s;
		d->stmts[d->nstmts++] = (db_stmt){++d->next_stmt, st};
		op->value = d->next_stmt;
		break;
	}
	case OP_FINALIZE: {
		size_t at;
		sqlite3_stmt *st = find(d, op->stmt, &at);
		if (st) {
			sqlite3_finalize(st);
			d->stmts[at] = d->stmts[--d->nstmts];
		}
		break;
	}
	case OP_SIZE: {
		sqlite3_stmt *st = NULL;
		if (sqlite3_prepare_v2(d->conn, "SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()", -1, &st, NULL) == SQLITE_OK &&
		    sqlite3_step(st) == SQLITE_ROW)
			op->value = sqlite3_column_int64(st, 0);
		else
			fail(d, op);
		sqlite3_finalize(st);
		break;
	}
	default:
		query(d, op);
	}
}

static void *db_main(void *opaque)
{
	jsrt *r = opaque;
	jsrt_db *d = r->db;
	sigset_t term;
	sigemptyset(&term);
	sigaddset(&term, SIGTERM);
	pthread_sigmask(SIG_BLOCK, &term, NULL);
	for (;;) {
		pthread_mutex_lock(&d->mu);
		db_op *op = d->head;
		if (op) {
			d->head = op->next;
			if (!d->head)
				d->tail = NULL;
		} else {
			atomic_store(&d->busy, 0);
		}
		int quit = d->quit;
		pthread_mutex_unlock(&d->mu);
		if (!op) {
			if (atomic_exchange(&d->term, 0))
				jsrt_term_arrive();
			if (quit)
				break;
			uint64_t n;
			while (read(d->work_fd, &n, sizeof n) < 0 && errno == EINTR)
				;
			continue;
		}
		run_op(r, d, op);
		pthread_mutex_lock(&d->mu);
		op->next = d->done;
		d->done = op;
		d->finished = op->seq;
		pthread_cond_broadcast(&d->idle);
		pthread_mutex_unlock(&d->mu);
		if (atomic_load(&d->term) && op->seq >= atomic_load(&d->term_seq) && atomic_exchange(&d->term, 0))
			jsrt_term_arrive();
		uint64_t one = 1;
		ssize_t k = write(r->db_fd, &one, sizeof one);
		(void)k;
	}
	for (size_t i = 0; i < d->nstmts; i++)
		sqlite3_finalize(d->stmts[i].st);
	sqlite3_close(d->conn);
	return NULL;
}

int jsrt_db_term(void)
{
	jsrt_db *d = atomic_load(&term_db);
	if (!d || !atomic_load(&d->busy))
		return 0;
	jsrt_term_hold();
	atomic_store(&d->term_seq, atomic_load(&d->queued));
	atomic_store(&d->term, 1);
	uint64_t one = 1;
	ssize_t n = write(d->work_fd, &one, sizeof one);
	(void)n;
	return 1;
}

/* ---- the engine's thread ---- */

static int64_t limit_of(void)
{
	const char *kb = getenv("KARIO_JSRT_DB_LIMIT_KB");
	long long v = kb ? atoll(kb) : 0;
	return v > 0 ? (int64_t)v << 10 : DB_LIMIT;
}

static jsrt_db *db_of(jsrt *r)
{
	if (r->db)
		return r->db;
	if (!r->data_dir || !*r->data_dir)
		return NULL;
	jsrt_db *d = calloc(1, sizeof *d);
	if (!d)
		return NULL;
	dstr path = {0};
	dstr_puts(&path, r->data_dir);
	dstr_puts(&path, "/" JSRT_DB_FILE);
	d->path = path.s;
	d->dir = strdup(r->data_dir);
	d->limit = limit_of();
	d->api = JS_UNDEFINED;
	pthread_mutex_init(&d->mu, NULL);
	pthread_cond_init(&d->idle, NULL);
	r->db = d;
	d->work_fd = eventfd(0, EFD_CLOEXEC);
	r->db_fd = eventfd(0, EFD_CLOEXEC | EFD_NONBLOCK);
	pthread_attr_t attr;
	pthread_attr_init(&attr);
	pthread_attr_setstacksize(&attr, DB_STACK);
	int err = d->work_fd < 0 || r->db_fd < 0 ? errno : pthread_create(&d->tid, &attr, db_main, r);
	pthread_attr_destroy(&attr);
	if (err) {
		if (d->work_fd >= 0)
			close(d->work_fd);
		if (r->db_fd >= 0)
			close(r->db_fd);
		d->work_fd = r->db_fd = -1;
		fprintf(stderr, "kario-jsrt: db: no thread (%s)\n", strerror(err));
		fflush(stderr);
		return d;
	}
	d->thread = 1;
	atomic_store(&term_db, d);
	return d;
}

static int to_val(JSContext *ctx, JSValueConst v, db_val *out)
{
	*out = (db_val){.type = SQLITE_NULL};
	if (JS_IsNull(v) || JS_IsUndefined(v))
		return 0;
	if (JS_IsBool(v)) {
		*out = (db_val){.type = SQLITE_INTEGER, .i = JS_ToBool(ctx, v)};
		return 0;
	}
	if (JS_IsNumber(v)) {
		double f;
		if (JS_ToFloat64(ctx, &f, v))
			return -1;
		if (f == (double)(int64_t)f && f >= -9007199254740991.0 && f <= 9007199254740991.0)
			*out = (db_val){.type = SQLITE_INTEGER, .i = (int64_t)f};
		else
			*out = (db_val){.type = SQLITE_FLOAT, .f = f};
		return 0;
	}
	if (JS_IsBigInt(v)) {
		out->type = SQLITE_INTEGER;
		return JS_ToBigInt64(ctx, &out->i, v);
	}
	if (JS_IsString(v)) {
		out->type = SQLITE_TEXT;
		out->p = jsrt_utf8(ctx, v, &out->n);
		return out->p ? 0 : -1;
	}
	size_t n = 0;
	const uint8_t *b = jsrt_bytes_of(ctx, v, &n);
	if (!b && JS_GetTypedArrayType(v) < 0) {
		JS_ThrowTypeError(ctx, "db: a value SQLite does not take");
		return -1;
	}
	out->type = SQLITE_BLOB;
	out->n = b ? n : 0;
	out->p = malloc(out->n ? out->n : 1);
	if (!out->p) {
		JS_ThrowOutOfMemory(ctx);
		return -1;
	}
	if (out->n)
		memcpy(out->p, b, out->n);
	return 0;
}

static JSValue from_val(JSContext *ctx, const db_val *v)
{
	switch (v->type) {
	case SQLITE_INTEGER:
		if (v->i >= -9007199254740991LL && v->i <= 9007199254740991LL)
			return JS_NewInt64(ctx, v->i);
		return JS_NewBigInt64(ctx, v->i);
	case SQLITE_FLOAT:
		return JS_NewFloat64(ctx, v->f);
	case SQLITE_TEXT:
		return JS_NewStringLen(ctx, v->p, v->n);
	case SQLITE_BLOB:
		return JS_NewUint8ArrayCopy(ctx, (const uint8_t *)v->p, v->n);
	}
	return JS_NULL;
}

/* A row is an object without a prototype (as Node.js's are), its columns
 * its own properties, a later one of the same name the one kept. */
static JSValue row(JSContext *ctx, db_op *op, size_t at)
{
	JSValue o = JS_NewObjectProto(ctx, JS_NULL);
	for (int i = 0; i < op->ncols; i++)
		JS_DefinePropertyValueStr(ctx, o, op->names[i], from_val(ctx, &op->cells[at + (size_t)i]), JS_PROP_C_W_E);
	return o;
}

static JSValue outcome(JSContext *ctx, db_op *op)
{
	switch (op->kind) {
	case OP_RUN: {
		JSValue o = JS_NewObject(ctx);
		JS_SetPropertyStr(ctx, o, "changes", JS_NewInt64(ctx, op->changes));
		db_val id = {.type = SQLITE_INTEGER, .i = op->value};
		JS_SetPropertyStr(ctx, o, "lastInsertRowid", from_val(ctx, &id));
		return o;
	}
	case OP_ALL: {
		JSValue a = JS_NewArray(ctx);
		uint32_t n = 0;
		for (size_t at = 0; op->ncols && at < op->ncells; at += (size_t)op->ncols)
			JS_SetPropertyUint32(ctx, a, n++, row(ctx, op, at));
		return a;
	}
	case OP_GET:
		return op->ncells ? row(ctx, op, 0) : JS_UNDEFINED;
	case OP_PREPARE:
	case OP_SIZE:
		return JS_NewInt64(ctx, op->value);
	}
	return JS_UNDEFINED;
}

/* failure is what db.js turns into the app's error: the message, SQLite's
 * extended result code, and whether the limit was reached. */
static JSValue failure(JSContext *ctx, db_op *op)
{
	JSValue e = JS_NewObject(ctx);
	JS_SetPropertyStr(ctx, e, "message", JS_NewString(ctx, op->msg ? op->msg : "failed"));
	if (op->errcode)
		JS_SetPropertyStr(ctx, e, "errcode", JS_NewInt32(ctx, op->errcode));
	if (op->full)
		JS_SetPropertyStr(ctx, e, "full", JS_TRUE);
	return e;
}

static void settle(jsrt *r, db_op *op)
{
	if (op->kind == OP_JOB) {
		op->job_done(r, op->job_arg);
		return;
	}
	JSContext *ctx = r->ctx;
	JSValue v = op->failed ? failure(ctx, op) : outcome(ctx, op);
	JS_FreeValue(ctx, JS_Call(ctx, op->failed ? op->reject : op->resolve, JS_UNDEFINED, 1, (JSValueConst *)&v));
	JS_FreeValue(ctx, v);
	JS_FreeValue(ctx, op->resolve);
	JS_FreeValue(ctx, op->reject);
}

static void queue(jsrt_db *d, db_op *op)
{
	pthread_mutex_lock(&d->mu);
	op->seq = atomic_fetch_add(&d->queued, 1) + 1;
	if (d->tail)
		d->tail->next = op;
	else
		d->head = op;
	d->tail = op;
	atomic_store(&d->busy, 1);
	pthread_mutex_unlock(&d->mu);
	uint64_t one = 1;
	ssize_t k = write(d->work_fd, &one, sizeof one);
	(void)k;
}

/* core(op, a, b): exec(sql), prepare(sql), run|all|get(sql or id, params),
 * finalize(id), begin(), commit(), rollback(), size(); a promise of the
 * outcome. db.js checked the arguments. */
static JSValue js_core(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv)
{
	jsrt *r = jsrt_of(ctx);
	const char *name = argc ? JS_ToCString(ctx, argv[0]) : NULL;
	if (!name)
		return JS_EXCEPTION;
	int kind = 0;
	while (kind < OP_COUNT && strcmp(op_names[kind], name))
		kind++;
	JS_FreeCString(ctx, name);
	if (kind == OP_COUNT)
		return JS_ThrowTypeError(ctx, "db: no such operation");
	jsrt_db *d = r->db;
	if (!d || !d->thread)
		return JS_ThrowPlainError(ctx, "db: no thread to work on the database");
	db_op *op = calloc(1, sizeof *op);
	if (!op)
		return JS_ThrowOutOfMemory(ctx);
	op->kind = kind;
	JSValueConst a = argc > 1 ? argv[1] : JS_UNDEFINED;
	int bad = 0;
	if (JS_IsString(a)) {
		size_t n;
		op->sql = jsrt_utf8(ctx, a, &n);
		bad = !op->sql;
	} else if (JS_IsNumber(a)) {
		int64_t id;
		bad = JS_ToInt64(ctx, &id, a) < 0;
		op->stmt = (long)id;
	}
	JSValueConst b = argc > 2 ? argv[2] : JS_UNDEFINED;
	if (!bad && JS_IsArray(b)) {
		int64_t n;
		bad = JS_GetLength(ctx, b, &n) < 0;
		if (!bad && n > DB_MAX_PARAMS) {
			JS_ThrowRangeError(ctx, "db: more than %d parameters", DB_MAX_PARAMS);
			bad = 1;
		}
		if (!bad && n > 0) {
			op->params = calloc((size_t)n, sizeof *op->params);
			bad = !op->params;
		}
		for (int64_t i = 0; !bad && i < n; i++) {
			JSValue v = JS_GetPropertyInt64(ctx, b, i);
			bad = to_val(ctx, v, &op->params[i]) < 0;
			JS_FreeValue(ctx, v);
			op->nparams = (int)i + 1;
		}
	}
	if (bad) {
		op_free(op);
		return JS_EXCEPTION;
	}
	JSValue funcs[2];
	JSValue promise = JS_NewPromiseCapability(ctx, funcs);
	if (JS_IsException(promise)) {
		op_free(op);
		return promise;
	}
	op->resolve = funcs[0];
	op->reject = funcs[1];
	queue(d, op);
	return promise;
}

int jsrt_db_job(jsrt *r, jsrt_job *run, jsrt_job *done, void *arg)
{
	jsrt_db *d = db_of(r);
	if (!d || !d->thread)
		return -1;
	db_op *op = calloc(1, sizeof *op);
	if (!op)
		return -1;
	*op = (db_op){.kind = OP_JOB, .job = run, .job_done = done, .job_arg = arg, .resolve = JS_UNDEFINED, .reject = JS_UNDEFINED};
	queue(d, op);
	return 0;
}

/* api is db.js's object, compiled over the core at the first use. */
static JSValue api(JSContext *ctx)
{
	jsrt *r = jsrt_of(ctx);
	jsrt_db *d = db_of(r);
	if (!d)
		return JS_ThrowPlainError(ctx, "db: the app has no data directory");
	if (!JS_IsUndefined(d->api))
		return JS_DupValue(ctx, d->api);
	JSValue factory = JS_Eval(ctx, jsrt_db_js, sizeof jsrt_db_js - 1, "<kario:db>", JS_EVAL_TYPE_GLOBAL);
	if (JS_IsException(factory))
		return factory;
	JSValue args[2] = {JS_NewCFunction(ctx, js_core, "core", 3), JS_NewInt64(ctx, d->limit)};
	JSValue v = JS_Call(ctx, factory, JS_UNDEFINED, 2, (JSValueConst *)args);
	JS_FreeValue(ctx, args[0]);
	JS_FreeValue(ctx, factory);
	if (JS_IsException(v))
		return v;
	d->api = JS_DupValue(ctx, v);
	return v;
}

static const char *const db_methods[] = {"exec", "run", "all", "get", "prepare", "transaction", "size"};

/* The module's db stands in for db.js's object, which an app that never
 * uses kario.db does not compile: each method goes to the real one. */
static JSValue db_method(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv, int magic)
{
	JSValue o = api(ctx);
	if (JS_IsException(o))
		return o;
	JSValue fn = JS_GetPropertyStr(ctx, o, db_methods[magic]);
	JSValue ret = JS_Call(ctx, fn, o, argc, argv);
	JS_FreeValue(ctx, fn);
	JS_FreeValue(ctx, o);
	return ret;
}

void jsrt_db_export(JSContext *ctx, JSModuleDef *m)
{
	JSValue o = JS_NewObject(ctx);
	for (int i = 0; i < (int)(sizeof db_methods / sizeof db_methods[0]); i++)
		JS_SetPropertyStr(ctx, o, db_methods[i], JS_NewCFunctionMagic(ctx, db_method, db_methods[i], 1, JS_CFUNC_generic_magic, i));
	JS_DefinePropertyValueStr(ctx, o, "limit", JS_NewInt64(ctx, limit_of()), JS_PROP_ENUMERABLE);
	JS_SetModuleExport(ctx, m, "db", o);
}

void jsrt_db_drain(jsrt *r)
{
	jsrt_db *d = r->db;
	if (!d)
		return;
	uint64_t count;
	ssize_t got = read(r->db_fd, &count, sizeof count);
	(void)got;
	pthread_mutex_lock(&d->mu);
	db_op *done = d->done;
	d->done = NULL;
	pthread_mutex_unlock(&d->mu);
	db_op *order = NULL;
	while (done) {
		db_op *next = done->next;
		done->next = order;
		order = done;
		done = next;
	}
	while (order) {
		db_op *next = order->next;
		settle(r, order);
		op_free(order);
		order = next;
	}
	jsrt_release_held(r);
	jsrt_run_jobs(r);
}

long jsrt_db_queued(jsrt *r) { return r->db ? atomic_load(&r->db->queued) : 0; }

int jsrt_db_done(jsrt *r, long seq)
{
	jsrt_db *d = r->db;
	if (!d)
		return 1;
	pthread_mutex_lock(&d->mu);
	int done = d->finished >= seq;
	pthread_mutex_unlock(&d->mu);
	return done;
}

void jsrt_db_wait(jsrt *r)
{
	jsrt_db *d = r->db;
	if (!d || !d->thread)
		return;
	pthread_mutex_lock(&d->mu);
	while (d->finished < atomic_load(&d->queued))
		pthread_cond_wait(&d->idle, &d->mu);
	pthread_mutex_unlock(&d->mu);
}

void jsrt_db_free(jsrt *r)
{
	jsrt_db *d = r->db;
	if (!d)
		return;
	atomic_store(&term_db, NULL);
	if (d->thread) {
		pthread_mutex_lock(&d->mu);
		d->quit = 1;
		pthread_mutex_unlock(&d->mu);
		uint64_t one = 1;
		ssize_t n = write(d->work_fd, &one, sizeof one);
		(void)n;
		pthread_join(d->tid, NULL);
		close(d->work_fd);
		close(r->db_fd);
	}
	for (db_op *op = d->done; op;) {
		db_op *next = op->next;
		if (op->kind == OP_JOB)
			op->job_done(r, op->job_arg);
		JS_FreeValue(r->ctx, op->resolve);
		JS_FreeValue(r->ctx, op->reject);
		op_free(op);
		op = next;
	}
	JS_FreeValue(r->ctx, d->api);
	free(d->stmts);
	free(d->path);
	free(d->dir);
	pthread_cond_destroy(&d->idle);
	pthread_mutex_destroy(&d->mu);
	free(d);
	r->db = NULL;
	r->db_fd = -1;
}
