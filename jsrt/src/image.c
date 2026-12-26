/* The pictures an app put in a file (image.put, 22-developer-api.md §4.6)
 * as the Go SDK keeps them for a new Shell (sdk/image.go): a descriptor of
 * the file of the runtime's own (the same open file, no copy of its
 * bytes), the picture's ID and page. A KarioFile cannot be written but a
 * MemFile until it is sealed, which is kept only once sealed, and a
 * cached entry's file is never written once it is the entry's (cache.c),
 * so the bytes put again are the ones put. The Shell reads a picture's
 * file from its start (pread), whatever the offset the app's KarioFile
 * has moved it to. */
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

#include "jsrt.h"

/* At most the Shell's own limits on an app's pictures: this many
 * (ui.ImagesMax), of this many bytes together (ui.ImageBytesMax). A kept
 * memfd's pages stay in the app's memory. */
#define IMAGES_MAX 64
#define IMAGE_BYTES_MAX (8 << 20)
#define CAP_IMAGE_PUT "image.put"
#define CAP_IMAGE_DROP "image.drop"

struct jsrt_image {
	char *id, *screen;
	char *args; /* {id, screen} to put it again with */
	int fd;
	int64_t size;
	/* shown: screen has been on the stack since the put; the picture goes
	 * when it has left it, as the Shell's does. */
	int shown;
	/* req: the request putting it, until its answer (0 after); again: one
	 * put again for a new Shell. */
	long req;
	int again;
	/* wait: in resync, the app's put the Shell before never answered (cap
	 * NULL: none). */
	jsrt_call wait;
};

static int holds(jsrt *r, const char *id)
{
	for (size_t i = 0; i < r->nstack; i++)
		if (!strcmp(r->stack[i].id, id))
			return 1;
	return 0;
}

static void let_go(jsrt *r, size_t i)
{
	jsrt_image *k = &r->images[i];
	close(k->fd);
	free(k->id);
	free(k->screen);
	free(k->args);
	memmove(k, k + 1, (r->nimages - i - 1) * sizeof *k);
	r->nimages--;
}

static int64_t kept_bytes(jsrt *r)
{
	int64_t n = 0;
	for (size_t i = 0; i < r->nimages; i++)
		n += r->images[i].size;
	return n;
}

/* writable: fd is a memfd still open to writes (a MemFile not sealed),
 * whose bytes may change after the put. Other files on tmpfs say
 * F_SEAL_SEAL, and those elsewhere have no seals. */
static int writable(int fd)
{
	int seals = fcntl(fd, F_GET_SEALS);
	return seals >= 0 && !(seals & (F_SEAL_SEAL | F_SEAL_WRITE));
}

/* keep keeps a descriptor of fd, put as id for screen ("": none) with args. */
static void keep(jsrt *r, const char *id, const char *screen, char *args, long req, int fd)
{
	struct stat st;
	/* Larger, the Shell refuses it too (8 MB a picture at most). */
	if (fstat(fd, &st) < 0 || !S_ISREG(st.st_mode) || st.st_size > IMAGE_BYTES_MAX || writable(fd)) {
		free(args);
		return;
	}
	int own = fcntl(fd, F_DUPFD_CLOEXEC, 0);
	char *cid = strdup(id), *cscreen = strdup(screen);
	jsrt_image *images = realloc(r->images, (r->nimages + 1) * sizeof *images);
	if (images)
		r->images = images;
	if (own < 0 || !cid || !cscreen || !args || !images) {
		fprintf(stderr, "kario-jsrt: " CAP_IMAGE_PUT " \"%s\" not kept for a new Shell: %s\n", id, own < 0 ? strerror(errno) : "out of memory");
		if (own >= 0)
			close(own);
		free(cid);
		free(cscreen);
		free(args);
		return;
	}
	while (r->nimages && (r->nimages >= IMAGES_MAX || kept_bytes(r) + st.st_size > IMAGE_BYTES_MAX)) {
		fprintf(stderr, "kario-jsrt: " CAP_IMAGE_PUT ": %d pictures of %d KB kept for a new Shell at most; \"%s\" is let go\n", IMAGES_MAX,
			IMAGE_BYTES_MAX >> 10, r->images[0].id);
		let_go(r, 0);
	}
	r->images[r->nimages++] = (jsrt_image){.id = cid, .screen = cscreen, .args = args, .fd = own, .size = st.st_size, .shown = *screen && holds(r, screen), .req = req};
}

void jsrt_image_call(jsrt *r, const char *cap, const char *args, long req, const int *fds, int nfds)
{
	int put = !strcmp(cap, CAP_IMAGE_PUT);
	if ((!put && strcmp(cap, CAP_IMAGE_DROP)) || !args)
		return;
	JSContext *ctx = r->ctx;
	JSValue v = JS_ParseJSON(ctx, args, strlen(args), "<args>");
	if (JS_IsException(v)) {
		JS_FreeValue(ctx, JS_GetException(ctx));
		return;
	}
	char *id = jsrt_get_string(ctx, v, "id"), *screen = jsrt_get_string(ctx, v, "screen");
	/* Without an ID the Shell refuses it, and keeps what it had. */
	if (id) {
		for (size_t i = 0; i < r->nimages;) {
			if (!strcmp(r->images[i].id, id))
				let_go(r, i);
			else
				i++;
		}
	}
	if (id && put && nfds == 1) {
		JSValue again = JS_NewObject(ctx);
		JS_SetPropertyStr(ctx, again, "id", JS_GetPropertyStr(ctx, v, "id"));
		if (screen && *screen)
			JS_SetPropertyStr(ctx, again, "screen", JS_GetPropertyStr(ctx, v, "screen"));
		char *json = jsrt_stringify(ctx, again);
		if (!json)
			JS_FreeValue(ctx, JS_GetException(ctx));
		JS_FreeValue(ctx, again);
		keep(r, id, screen ? screen : "", json, req, fds[0]);
	}
	free(id);
	free(screen);
	JS_FreeValue(ctx, v);
}

void jsrt_image_answered(jsrt *r, long req, JSValueConst msg)
{
	for (size_t i = 0; i < r->nimages; i++) {
		jsrt_image *k = &r->images[i];
		if (!k->req || k->req != req)
			continue;
		k->req = 0;
		JSValue okv = JS_GetPropertyStr(r->ctx, msg, "ok");
		int ok = JS_ToBool(r->ctx, okv) > 0;
		JS_FreeValue(r->ctx, okv);
		if (!ok) {
			if (k->again) {
				char *err = jsrt_get_string(r->ctx, msg, "err");
				fprintf(stderr, "kario-jsrt: " CAP_IMAGE_PUT " \"%s\" again for a new Shell: %s\n", k->id, err ? err : "failed");
				free(err);
			}
			let_go(r, i);
		}
		return;
	}
}

void jsrt_images_follow(jsrt *r)
{
	for (size_t i = 0; i < r->nimages;) {
		jsrt_image *k = &r->images[i];
		if (*k->screen && holds(r, k->screen)) {
			k->shown = 1;
		} else if (*k->screen && k->shown) {
			let_go(r, i);
			continue;
		}
		i++;
	}
}

int jsrt_image_waits(jsrt *r, jsrt_call *c)
{
	for (size_t i = 0; i < r->nimages; i++) {
		if (r->images[i].req == c->id) {
			r->images[i].wait = *c;
			return 1;
		}
	}
	return 0;
}

void jsrt_images_again(jsrt *r)
{
	for (size_t i = 0; i < r->nimages;) {
		jsrt_image *k = &r->images[i];
		jsrt_call w = k->wait;
		k->wait.cap = NULL;
		long id = ++r->next_req;
		char head[96];
		snprintf(head, sizeof head, "{\"t\":\"req\",\"req\":%ld,\"cap\":\"" CAP_IMAGE_PUT "\",\"args\":", id);
		dstr d = {0};
		dstr_puts(&d, head);
		dstr_puts(&d, k->args);
		dstr_puts(&d, ",\"fds\":1}");
		jsrt_call *calls = w.cap ? realloc(r->calls, (r->ncalls + 1) * sizeof *calls) : NULL;
		if (calls)
			r->calls = calls;
		int sent = w.cap && !calls ? ENOMEM : jsrt_send_fds(r, d.s, &k->fd, 1);
		free(d.s);
		if (sent == 0) {
			k->req = id;
			k->again = 1;
			if (w.cap) {
				w.id = id;
				r->calls[r->ncalls++] = w;
			}
			i++;
			continue;
		}
		fprintf(stderr, "kario-jsrt: " CAP_IMAGE_PUT " \"%s\" again for a new Shell: %s\n", k->id, sent < 0 ? "connection lost" : strerror(sent));
		if (w.cap)
			jsrt_call_fail(r, &w, "the shell restarted");
		let_go(r, i);
	}
}

void jsrt_images_free(jsrt *r)
{
	while (r->nimages)
		let_go(r, r->nimages - 1);
	free(r->images);
	r->images = NULL;
}
