/* Files a capability's reply hands over (22-developer-api.md §7) as
 * JavaScript sees them: each one a KarioFile among the result's "files"
 * (media.pick's photo, file.pick's file), or for an audio stream
 * (audio.stream, audio.record) its shared ring mapped as the result's
 * "ring", an AudioRing, as the Go SDK's GoAudio maps it (audio/ring.go;
 * its checks and positions are audioring.c's). The runtime owns every
 * descriptor: a KarioFile closes its own on close() or when it is
 * collected, and what the app is not given is closed at once. A MemFile
 * (memFile()) is a KarioFile of a memfd of the app's own, which it writes
 * until it seals it, as the Go SDK's MemFile (sdk/image.go). */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>

#include "audioring.h"
#include "jsrt.h"

/* A read() hands over at most this much; readAll() a file of at most this
 * much (the Files area's own limit), so a reply cannot make the app hold
 * more than it asked for. */
#define FILE_DEFAULT_READ (64 << 10)
#define FILE_MAX_READ (1 << 20)
#define FILE_MAX_ALL (16 << 20)
/* Files from replies open at once: past it a reply's files are closed and
 * its call fails, before the app's descriptor table (1024) runs out. */
#define FILES_MAX_OPEN 64
#define TOO_MANY_FILES "too many files open from replies (at most 64): close() the ones done with"

static JSClassID file_class, mem_class, ring_class;
static int open_files;

typedef struct {
	int fd;
} kfile;

/* opaque is v's file, a KarioFile's or a MemFile's, or NULL. */
static kfile *opaque(JSValueConst v)
{
	kfile *f = JS_GetOpaque(v, file_class);
	return f ? f : JS_GetOpaque(v, mem_class);
}

static kfile *file_obj(JSContext *ctx, JSValueConst v)
{
	kfile *f = opaque(v);
	if (!f)
		JS_ThrowTypeError(ctx, "not a KarioFile");
	return f;
}

static void file_close(kfile *f)
{
	if (f->fd >= 0) {
		close(f->fd);
		f->fd = -1;
		open_files--;
	}
}

static void file_finalizer(JSRuntime *rt, JSValueConst val)
{
	kfile *f = opaque(val);
	if (f) {
		file_close(f);
		free(f);
	}
}

static void ring_unmap(aring *g)
{
	if (g->mem) {
		munmap(g->mem, g->size);
		g->mem = NULL;
	}
}

static void ring_finalizer(JSRuntime *rt, JSValueConst val)
{
	aring *g = JS_GetOpaque(val, ring_class);
	if (g) {
		ring_unmap(g);
		free(g);
	}
}

static void *bytes_realloc(JSRuntime *rt, void *opaque, void *ptr, size_t size)
{
	if (!size) {
		free(ptr);
		return NULL;
	}
	return realloc(ptr, size);
}

/* bytes makes buf (malloc'd, cap bytes, n of them read) a Uint8Array. */
static JSValue bytes(JSContext *ctx, uint8_t *buf, size_t n)
{
	if (n == 0) {
		free(buf);
		return JS_NewUint8ArrayCopy(ctx, (const uint8_t *)"", 0);
	}
	uint8_t *fit = realloc(buf, n);
	if (fit)
		buf = fit;
	JSValue v = JS_NewUint8Array(ctx, buf, n, bytes_realloc, NULL, false);
	if (JS_IsException(v))
		free(buf);
	return v;
}

static kfile *file_of(JSContext *ctx, JSValueConst this_val, const char *what)
{
	kfile *f = file_obj(ctx, this_val);
	if (f && f->fd < 0) {
		JS_ThrowTypeError(ctx, "KarioFile.%s: the file is closed", what);
		return NULL;
	}
	return f;
}

static JSValue file_read(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv)
{
	kfile *f = file_of(ctx, this_val, "read");
	if (!f)
		return JS_EXCEPTION;
	double max = FILE_DEFAULT_READ;
	if (argc > 0 && !JS_IsUndefined(argv[0])) {
		if (JS_ToFloat64(ctx, &max, argv[0]))
			return JS_EXCEPTION;
		if (!(max >= 1 && max <= FILE_MAX_READ))
			return JS_ThrowRangeError(ctx, "KarioFile.read: from 1 to %d bytes at a time", FILE_MAX_READ);
	}
	size_t n = (size_t)max;
	uint8_t *buf = malloc(n);
	if (!buf)
		return JS_ThrowOutOfMemory(ctx);
	ssize_t got;
	do
		got = read(f->fd, buf, n);
	while (got < 0 && errno == EINTR);
	if (got < 0) {
		int e = errno;
		free(buf);
		return JS_ThrowPlainError(ctx, "KarioFile.read: %s", strerror(e));
	}
	return bytes(ctx, buf, (size_t)got);
}

static JSValue file_read_all(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv)
{
	kfile *f = file_of(ctx, this_val, "readAll");
	if (!f)
		return JS_EXCEPTION;
	struct stat st;
	if (fstat(f->fd, &st) < 0)
		return JS_ThrowPlainError(ctx, "KarioFile.readAll: %s", strerror(errno));
	if (st.st_size > FILE_MAX_ALL)
		return JS_ThrowRangeError(ctx, "KarioFile.readAll: the file is over %d MB; read it in parts (read())", FILE_MAX_ALL >> 20);
	size_t cap = (size_t)st.st_size + 1, n = 0;
	uint8_t *buf = malloc(cap);
	if (!buf)
		return JS_ThrowOutOfMemory(ctx);
	/* The size can change while it is read (a file still being written):
	 * the limit holds for what is read, not for what fstat said. */
	for (;;) {
		if (n == cap) {
			if (cap > FILE_MAX_ALL) {
				free(buf);
				return JS_ThrowRangeError(ctx, "KarioFile.readAll: the file is over %d MB; read it in parts (read())", FILE_MAX_ALL >> 20);
			}
			size_t more = cap * 2 > (size_t)FILE_MAX_ALL + 1 ? (size_t)FILE_MAX_ALL + 1 : cap * 2;
			uint8_t *p = realloc(buf, more);
			if (!p) {
				free(buf);
				return JS_ThrowOutOfMemory(ctx);
			}
			buf = p;
			cap = more;
		}
		ssize_t got = pread(f->fd, buf + n, cap - n, (off_t)n);
		if (got < 0 && errno == EINTR)
			continue;
		if (got < 0) {
			int e = errno;
			free(buf);
			return JS_ThrowPlainError(ctx, "KarioFile.readAll: %s", strerror(e));
		}
		if (got == 0)
			break;
		n += (size_t)got;
	}
	return bytes(ctx, buf, n);
}

static JSValue file_close_js(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv)
{
	kfile *f = file_obj(ctx, this_val);
	if (!f)
		return JS_EXCEPTION;
	file_close(f);
	return JS_UNDEFINED;
}

static JSValue file_size(JSContext *ctx, JSValueConst this_val)
{
	kfile *f = file_of(ctx, this_val, "size");
	if (!f)
		return JS_EXCEPTION;
	struct stat st;
	if (fstat(f->fd, &st) < 0)
		return JS_ThrowPlainError(ctx, "KarioFile.size: %s", strerror(errno));
	return JS_NewFloat64(ctx, (double)st.st_size);
}

static JSValue file_closed(JSContext *ctx, JSValueConst this_val)
{
	kfile *f = file_obj(ctx, this_val);
	if (!f)
		return JS_EXCEPTION;
	return JS_NewBool(ctx, f->fd < 0);
}

static const JSCFunctionListEntry file_proto[] = {
	JS_CFUNC_DEF("read", 1, file_read),
	JS_CFUNC_DEF("readAll", 0, file_read_all),
	JS_CFUNC_DEF("close", 0, file_close_js),
	JS_CGETSET_DEF("size", file_size, NULL),
	JS_CGETSET_DEF("closed", file_closed, NULL),
	JS_PROP_STRING_DEF("[Symbol.toStringTag]", "KarioFile", JS_PROP_CONFIGURABLE),
};

/* ---- the app's own file (memFile) ---- */

#define MEM_SEALS (F_SEAL_SHRINK | F_SEAL_GROW | F_SEAL_WRITE)
#define MAX_SAFE_INTEGER 9007199254740991.0

/* mem_of is this_val's file when it is a MemFile still open. */
static kfile *mem_of(JSContext *ctx, JSValueConst this_val, const char *what)
{
	kfile *f = JS_GetOpaque(this_val, mem_class);
	if (!f) {
		JS_ThrowTypeError(ctx, "MemFile.%s: not a file of the app's own (memFile())", what);
		return NULL;
	}
	if (f->fd < 0) {
		JS_ThrowTypeError(ctx, "KarioFile.%s: the file is closed", what);
		return NULL;
	}
	return f;
}

static int mem_sealed(int fd)
{
	int seals = fcntl(fd, F_GET_SEALS);
	return seals >= 0 && (seals & MEM_SEALS) == MEM_SEALS;
}

/* write(bytes, at): the bytes at byte at, by default at the end; the file
 * grows to hold them, a gap before them reading as zeros. The position is
 * the file's own (pwrite): read() goes on from where it was. */
static JSValue mem_write(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv)
{
	kfile *f = mem_of(ctx, this_val, "write");
	if (!f)
		return JS_EXCEPTION;
	double at = -1;
	/* at first: its valueOf could detach the bytes' buffer. */
	if (argc > 1 && !JS_IsUndefined(argv[1])) {
		if (JS_ToFloat64(ctx, &at, argv[1]))
			return JS_EXCEPTION;
		if (!(at >= 0 && at <= MAX_SAFE_INTEGER && at == (double)(int64_t)at))
			return JS_ThrowRangeError(ctx, "KarioFile.write: at is a byte of the file, a whole number from 0");
	}
	size_t n = 0;
	const uint8_t *p = argc ? jsrt_bytes_of(ctx, argv[0], &n) : NULL;
	/* An empty one can have no memory at all (db.c's blobs). */
	if (!p && !(argc && (JS_IsArrayBuffer(argv[0]) || JS_GetTypedArrayType(argv[0]) >= 0)))
		return JS_ThrowTypeError(ctx, "KarioFile.write: the bytes are an ArrayBuffer or a view on one");
	if (!p)
		n = 0;
	if (mem_sealed(f->fd))
		return JS_ThrowTypeError(ctx, "KarioFile.write: the file is sealed");
	if (at < 0) {
		struct stat st;
		if (fstat(f->fd, &st) < 0)
			return JS_ThrowPlainError(ctx, "KarioFile.write: %s", strerror(errno));
		at = (double)st.st_size;
	}
	for (size_t done = 0; done < n;) {
		ssize_t w = pwrite(f->fd, p + done, n - done, (off_t)at + (off_t)done);
		if (w < 0 && errno == EINTR)
			continue;
		if (w <= 0)
			return JS_ThrowPlainError(ctx, "KarioFile.write: %s", strerror(w < 0 ? errno : EIO));
		done += (size_t)w;
	}
	return JS_NewFloat64(ctx, (double)n);
}

/* seal(): no more writes, its size fixed, for the app and whoever it gave
 * the file to (F_SEAL_WRITE, SHRINK, GROW, then SEAL); again, nothing. */
static JSValue mem_seal(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv)
{
	kfile *f = mem_of(ctx, this_val, "seal");
	if (!f)
		return JS_EXCEPTION;
	if (mem_sealed(f->fd))
		return JS_UNDEFINED;
	if (fcntl(f->fd, F_ADD_SEALS, MEM_SEALS | F_SEAL_SEAL) < 0)
		return JS_ThrowPlainError(ctx, "KarioFile.seal: %s", strerror(errno));
	return JS_UNDEFINED;
}

static JSValue mem_sealed_js(JSContext *ctx, JSValueConst this_val)
{
	kfile *f = mem_of(ctx, this_val, "sealed");
	if (!f)
		return JS_EXCEPTION;
	return JS_NewBool(ctx, mem_sealed(f->fd));
}

static const JSCFunctionListEntry mem_proto[] = {
	JS_CFUNC_DEF("write", 2, mem_write),
	JS_CFUNC_DEF("seal", 0, mem_seal),
	JS_CGETSET_DEF("sealed", mem_sealed_js, NULL),
};

/* ---- the audio ring ---- */

static aring *ring_of(JSContext *ctx, JSValueConst this_val, const char *what)
{
	aring *g = JS_GetOpaque2(ctx, this_val, ring_class);
	if (g && !g->mem) {
		JS_ThrowTypeError(ctx, "AudioRing.%s: the ring is closed", what);
		return NULL;
	}
	return g;
}

/* samples is the Int16Array argument's memory and length. */
static int16_t *samples(JSContext *ctx, JSValueConst v, size_t *n, const char *what)
{
	if (JS_GetTypedArrayType(v) != JS_TYPED_ARRAY_INT16) {
		JS_ThrowTypeError(ctx, "AudioRing.%s: the samples are an Int16Array", what);
		return NULL;
	}
	size_t off, len, per;
	JSValue ab = JS_GetTypedArrayBuffer(ctx, v, &off, &len, &per);
	if (JS_IsException(ab))
		return NULL;
	size_t all;
	uint8_t *base = JS_GetArrayBuffer(ctx, &all, ab);
	JS_FreeValue(ctx, ab);
	if (!base || off + len > all) {
		JS_ThrowTypeError(ctx, "AudioRing.%s: a detached array", what);
		return NULL;
	}
	*n = len / 2;
	return (int16_t *)(base + off);
}

static JSValue ring_write(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv)
{
	aring *g = ring_of(ctx, this_val, "write");
	size_t len;
	int16_t *p = g ? samples(ctx, argc ? argv[0] : JS_UNDEFINED, &len, "write") : NULL;
	if (!p)
		return JS_EXCEPTION;
	return JS_NewFloat64(ctx, (double)aring_write(g, p, len));
}

static JSValue ring_read(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv)
{
	aring *g = ring_of(ctx, this_val, "read");
	size_t len;
	int16_t *p = g ? samples(ctx, argc ? argv[0] : JS_UNDEFINED, &len, "read") : NULL;
	if (!p)
		return JS_EXCEPTION;
	return JS_NewFloat64(ctx, (double)aring_read(g, p, len));
}

static JSValue ring_finish(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv)
{
	aring *g = ring_of(ctx, this_val, "finish");
	if (!g)
		return JS_EXCEPTION;
	aring_finish(g);
	return JS_UNDEFINED;
}

static JSValue ring_close(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv)
{
	aring *g = JS_GetOpaque2(ctx, this_val, ring_class);
	if (!g)
		return JS_EXCEPTION;
	ring_unmap(g);
	return JS_UNDEFINED;
}

enum { RING_CAPACITY, RING_BUFFERED, RING_FINISHED, RING_CLOSED, RING_RATE_PROP };

static JSValue ring_get(JSContext *ctx, JSValueConst this_val, int magic)
{
	if (magic == RING_CLOSED) {
		aring *g = JS_GetOpaque2(ctx, this_val, ring_class);
		return g ? JS_NewBool(ctx, !g->mem) : JS_EXCEPTION;
	}
	if (magic == RING_RATE_PROP)
		return JS_NewInt32(ctx, ARING_RATE);
	aring *g = ring_of(ctx, this_val, magic == RING_CAPACITY ? "capacity" : magic == RING_BUFFERED ? "buffered" : "finished");
	if (!g)
		return JS_EXCEPTION;
	if (magic == RING_CAPACITY)
		return JS_NewFloat64(ctx, (double)g->cap);
	if (magic == RING_FINISHED)
		return JS_NewBool(ctx, aring_finished(g));
	return JS_NewFloat64(ctx, (double)aring_buffered(g));
}

static const JSCFunctionListEntry ring_proto[] = {
	JS_CFUNC_DEF("write", 1, ring_write),
	JS_CFUNC_DEF("read", 1, ring_read),
	JS_CFUNC_DEF("finish", 0, ring_finish),
	JS_CFUNC_DEF("close", 0, ring_close),
	JS_CGETSET_MAGIC_DEF("capacity", ring_get, NULL, RING_CAPACITY),
	JS_CGETSET_MAGIC_DEF("buffered", ring_get, NULL, RING_BUFFERED),
	JS_CGETSET_MAGIC_DEF("finished", ring_get, NULL, RING_FINISHED),
	JS_CGETSET_MAGIC_DEF("closed", ring_get, NULL, RING_CLOSED),
	JS_CGETSET_MAGIC_DEF("rate", ring_get, NULL, RING_RATE_PROP),
	JS_PROP_STRING_DEF("[Symbol.toStringTag]", "AudioRing", JS_PROP_CONFIGURABLE),
};

/* map_ring maps a ring received with a reply, refusing one that could be
 * resized under the mapping or is not laid out as a ring (audio.MapRing). */
static aring *map_ring(int fd, const char **why)
{
	size_t size = aring_size(fd, why);
	if (!size)
		return NULL;
	uint8_t *mem = mmap(NULL, size, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
	if (mem == MAP_FAILED) {
		*why = "the audio ring could not be mapped";
		return NULL;
	}
	aring r;
	if (aring_attach(&r, mem, size, why) < 0) {
		munmap(mem, size);
		return NULL;
	}
	aring *g = malloc(sizeof *g);
	if (!g) {
		munmap(mem, size);
		*why = "out of memory";
		return NULL;
	}
	*g = r;
	return g;
}

void jsrt_files_init(JSContext *ctx)
{
	JSRuntime *rt = JS_GetRuntime(ctx);
	JSClassDef fdef = {.class_name = "KarioFile", .finalizer = file_finalizer};
	JSClassDef mdef = {.class_name = "MemFile", .finalizer = file_finalizer};
	JSClassDef rdef = {.class_name = "AudioRing", .finalizer = ring_finalizer};
	JS_NewClassID(rt, &file_class);
	JS_NewClassID(rt, &mem_class);
	JS_NewClassID(rt, &ring_class);
	JS_NewClass(rt, file_class, &fdef);
	JS_NewClass(rt, mem_class, &mdef);
	JS_NewClass(rt, ring_class, &rdef);
	JSValue fp = JS_NewObject(ctx), rp = JS_NewObject(ctx);
	JS_SetPropertyFunctionList(ctx, fp, file_proto, sizeof file_proto / sizeof file_proto[0]);
	JS_SetPropertyFunctionList(ctx, rp, ring_proto, sizeof ring_proto / sizeof ring_proto[0]);
	/* A MemFile is a KarioFile that also writes. */
	JSValue mp = JS_NewObjectProto(ctx, fp);
	JS_SetPropertyFunctionList(ctx, mp, mem_proto, sizeof mem_proto / sizeof mem_proto[0]);
	JS_SetClassProto(ctx, file_class, fp);
	JS_SetClassProto(ctx, mem_class, mp);
	JS_SetClassProto(ctx, ring_class, rp);
}

void jsrt_close_fds(int *fds, int n)
{
	for (int i = 0; i < n; i++)
		if (fds[i] >= 0)
			close(fds[i]);
}

static int audio_cap(const char *cap)
{
	return cap && (!strcmp(cap, "audio.stream") || !strcmp(cap, "audio.record"));
}

const char *jsrt_reply_files(jsrt *r, const char *cap, JSValueConst data, int *fds, int n)
{
	JSContext *ctx = r->ctx;
	const char *why = NULL;
	if (!JS_IsObject(data)) {
		fprintf(stderr, "kario-jsrt: %s: %d files with a result that is not an object, closed\n", cap, n);
		jsrt_close_fds(fds, n);
		return NULL;
	}
	if (audio_cap(cap)) {
		aring *g = n == 1 ? map_ring(fds[0], &why) : NULL;
		if (n != 1)
			why = "the audio stream came without its ring";
		jsrt_close_fds(fds, n);
		if (!g)
			return why;
		JSValue v = JS_NewObjectClass(ctx, ring_class);
		if (JS_IsException(v)) {
			JS_FreeValue(ctx, JS_GetException(ctx));
			munmap(g->mem, g->size);
			free(g);
			return "out of memory";
		}
		JS_SetOpaque(v, g);
		JS_DefinePropertyValueStr(ctx, data, "ring", v, JS_PROP_CONFIGURABLE | JS_PROP_WRITABLE);
		return NULL;
	}
	if (open_files + n > FILES_MAX_OPEN) {
		jsrt_close_fds(fds, n);
		return TOO_MANY_FILES;
	}
	JSValue arr = JS_NewArray(ctx);
	uint32_t k = 0;
	for (int i = 0; i < n; i++) {
		struct stat st;
		if (fstat(fds[i], &st) < 0 || !S_ISREG(st.st_mode)) {
			fprintf(stderr, "kario-jsrt: %s: a file that is not a regular file, closed\n", cap);
			close(fds[i]);
			continue;
		}
		kfile *f = malloc(sizeof *f);
		JSValue v = f ? JS_NewObjectClass(ctx, file_class) : JS_EXCEPTION;
		if (JS_IsException(v)) {
			JS_FreeValue(ctx, JS_GetException(ctx));
			free(f);
			close(fds[i]);
			continue;
		}
		f->fd = fds[i];
		open_files++;
		JS_SetOpaque(v, f);
		JS_SetPropertyUint32(ctx, arr, k++, v);
	}
	JS_DefinePropertyValueStr(ctx, data, "files", arr, JS_PROP_CONFIGURABLE | JS_PROP_WRITABLE);
	return NULL;
}

int jsrt_call_files(JSContext *ctx, JSValueConst opts, int *fds)
{
	static const char not_files[] = "call: files are an array of KarioFile objects";
	if (JS_IsUndefined(opts))
		return 0;
	if (!JS_IsObject(opts)) {
		JS_ThrowTypeError(ctx, "call: the options are an object ({ files })");
		return -1;
	}
	JSValue files = JS_GetPropertyStr(ctx, opts, "files");
	int64_t len = 0;
	int n = -1;
	if (JS_IsException(files))
		return -1;
	if (JS_IsUndefined(files))
		n = 0;
	else if (JS_IsArray(files) <= 0 || JS_GetLength(ctx, files, &len))
		JS_ThrowTypeError(ctx, not_files);
	else if (len > PHONEUI_MAX_FDS)
		JS_ThrowTypeError(ctx, "call: at most %d files go with a call", PHONEUI_MAX_FDS);
	else
		n = (int)len;
	for (int i = 0; i < n; i++) {
		JSValue v = JS_GetPropertyUint32(ctx, files, (uint32_t)i);
		kfile *f = opaque(v);
		int threw = JS_IsException(v);
		fds[i] = f && f->fd >= 0 ? fcntl(f->fd, F_DUPFD_CLOEXEC, 0) : -1;
		if (fds[i] < 0 && !threw) {
			if (f && f->fd >= 0)
				JS_ThrowPlainError(ctx, "call: %s", strerror(errno));
			else
				JS_ThrowTypeError(ctx, f ? "call: a file to send is closed" : not_files);
		}
		JS_FreeValue(ctx, v);
		if (fds[i] < 0) {
			jsrt_close_fds(fds, i);
			n = -1;
		}
	}
	JS_FreeValue(ctx, files);
	return n;
}

static JSValue file_new(JSContext *ctx, int fd, JSClassID class)
{
	if (open_files >= FILES_MAX_OPEN) {
		close(fd);
		return JS_ThrowPlainError(ctx, TOO_MANY_FILES);
	}
	kfile *f = malloc(sizeof *f);
	JSValue v = f ? JS_NewObjectClass(ctx, class) : JS_ThrowOutOfMemory(ctx);
	if (JS_IsException(v)) {
		free(f);
		close(fd);
		return v;
	}
	f->fd = fd;
	open_files++;
	JS_SetOpaque(v, f);
	return v;
}

JSValue jsrt_file_new(JSContext *ctx, int fd)
{
	return file_new(ctx, fd, file_class);
}

JSValue jsrt_mem_file(JSContext *ctx, JSValueConst this_val, int argc, JSValueConst *argv)
{
	if (open_files >= FILES_MAX_OPEN)
		return JS_ThrowPlainError(ctx, TOO_MANY_FILES);
	int fd = memfd_create("kario-file", MFD_CLOEXEC | MFD_ALLOW_SEALING);
	if (fd < 0)
		return JS_ThrowPlainError(ctx, "memFile: %s", strerror(errno));
	return file_new(ctx, fd, mem_class);
}
