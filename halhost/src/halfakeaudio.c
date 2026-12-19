/* phone-hal-fake-audio [device]: an audio HAL standing in for a vendor's,
   for the emulator's selftest: registers android.hardware.audio.core.IModule/default
   (audiohal.h), with an ITelephony, with the servicemanager of the HAL
   host's binder and serves a phone's ports (fakeaudio_phone) as
   fakeaudio.c's module does. Each call it takes goes to its log (stderr,
   the journal), and after each that may change what it holds a line
   "route: " with all of it (fakeaudio_route), which the selftest reads.
   Its process gone, the next one holds nothing, as a vendor's would. */
#define _GNU_SOURCE
#include "audiohal.h"
#include "echo.h"
#include "fakeaudio.h"
#include "parcel.h"

#include <errno.h>
#include <gbinder.h>
#include <glib-unix.h>
#include <signal.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

/* AIDL's EX_ILLEGAL_ARGUMENT. */
#define EX_ILLEGAL_ARGUMENT (-3)

struct served {
	struct fakeaudio *f;
	enum audio_target to;
	GBinderLocalObject *tel; /* the module's ITelephony */
};

static void refuse(GBinderLocalReply *reply, const char *why)
{
	gbinder_local_reply_append_int32(reply, EX_ILLEGAL_ARGUMENT);
	gbinder_local_reply_append_string16(reply, why);
	gbinder_local_reply_append_int32(reply, 0);
}

static int changes(enum audio_target to, guint code)
{
	if (to == AUDIO_TO_TELEPHONY)
		return 1;
	switch (code) {
	case AUDIO_SET_PORT_CONFIG:
	case AUDIO_SET_PATCH:
	case AUDIO_RESET_PATCH:
	case AUDIO_RESET_PORT_CONFIG:
	case AUDIO_SET_MIC_MUTE:
	case AUDIO_UPDATE_MODE:
		return 1;
	}
	return 0;
}

/* What the module was asked, a line each, then where a call goes. */
static void report(struct served *s, guint code, int ret)
{
	struct fakeaudio *f = s->f;
	char *line = f->log, *semi;
	while ((semi = strchr(line, ';'))) {
		*semi = 0;
		fprintf(stderr, "phone-hal-fake-audio: %s\n", line);
		line = semi + 1;
	}
	f->log[0] = 0;
	f->len = 0;
	if (ret) {
		fprintf(stderr, "phone-hal-fake-audio: %s %u %s\n",
			s->to == AUDIO_TO_MODULE ? AUDIO_MODULE_IFACE : AUDIO_TELEPHONY_IFACE, code,
			ret == -ENOSYS ? "not served" : ret == -EIO ? "refused: malformed" : "refused");
	} else if (changes(s->to, code)) {
		char route[512];
		fakeaudio_route(f, route, sizeof route);
		fprintf(stderr, "phone-hal-fake-audio: route: %s\n", route);
	}
}

static GBinderLocalReply *serve(GBinderLocalObject *obj, GBinderRemoteRequest *req, guint code, guint flags,
				int *status, void *data)
{
	struct served *s = data;
	(void)flags;
	if (g_strcmp0(gbinder_remote_request_interface(req),
		      s->to == AUDIO_TO_MODULE ? AUDIO_MODULE_IFACE : AUDIO_TELEPHONY_IFACE)) {
		*status = GBINDER_STATUS_FAILED;
		return NULL;
	}
	GBinderLocalReply *reply = gbinder_local_object_new_reply(obj);
	GBinderWriter w;
	gbinder_local_reply_init_writer(reply, &w);
	*status = GBINDER_STATUS_OK;
	if (s->to == AUDIO_TO_MODULE && code == AUDIO_GET_TELEPHONY) {
		gbinder_writer_append_int32(&w, 0);
		gbinder_writer_append_local_object(&w, s->tel);
		return reply;
	}
	GBinderReader r;
	gsize size;
	gbinder_remote_request_init_reader(req, &r);
	const guint8 *all = gbinder_reader_get_data(&r, &size);
	gsize left = gbinder_reader_bytes_remaining(&r);
	struct parcel in, out;
	parcel_init(&in);
	parcel_init(&out);
	for (gsize i = 0; i + 4 <= left; i += 4) {
		int32_t v;
		memcpy(&v, all + size - left + i, 4);
		parcel_write_i32(&in, v);
	}
	int ret = left % 4 ? -EIO : fakeaudio_call(s->f, s->to, code, &in, &out);
	if (ret == -ENOSYS) {
		gbinder_local_reply_unref(reply);
		reply = NULL;
		*status = GBINDER_STATUS_FAILED;
	} else if (ret == -EIO) {
		refuse(reply, "malformed request");
	} else if (ret) {
		refuse(reply, "refused");
	} else {
		gbinder_writer_append_int32(&w, 0);
		gbinder_writer_append_bytes(&w, out.data, out.size);
	}
	parcel_free(&in);
	parcel_free(&out);
	report(s, code, ret);
	return reply;
}

static void presence(GBinderServiceManager *sm, void *loop)
{
	if (!gbinder_servicemanager_is_present(sm)) {
		fprintf(stderr, "phone-hal-fake-audio: the servicemanager went\n");
		g_main_loop_quit(loop);
	}
}

static gboolean quit(gpointer loop)
{
	g_main_loop_quit(loop);
	return G_SOURCE_REMOVE;
}

int main(int argc, char **argv)
{
	static struct fakeaudio f;
	static struct served module = {&f, AUDIO_TO_MODULE, NULL}, tel = {&f, AUDIO_TO_TELEPHONY, NULL};
	const char *device = argc > 1 ? argv[1] : HAL_DEVICE;
	fakeaudio_init(&f, fakeaudio_phone, fakeaudio_nphone);
	GMainLoop *loop = g_main_loop_new(NULL, FALSE);
	GBinderServiceManager *sm = gbinder_servicemanager_new2(device, "aidl3", "aidl3");
	if (!sm) {
		fprintf(stderr, "phone-hal-fake-audio: %s: not a binder device\n", device);
		return 1;
	}
	if (!gbinder_servicemanager_wait(sm, 5000)) {
		fprintf(stderr, "phone-hal-fake-audio: %s: no servicemanager\n", device);
		return 1;
	}
	GBinderLocalObject *tobj = gbinder_servicemanager_new_local_object(sm, AUDIO_TELEPHONY_IFACE, serve, &tel);
	gbinder_local_object_set_stability(tobj, GBINDER_STABILITY_VINTF);
	module.tel = tobj;
	GBinderLocalObject *obj = gbinder_servicemanager_new_local_object(sm, AUDIO_MODULE_IFACE, serve, &module);
	gbinder_local_object_set_stability(obj, GBINDER_STABILITY_VINTF);
	int status = gbinder_servicemanager_add_service_sync(sm, AUDIO_MODULE_NAME, obj);
	if (status != GBINDER_STATUS_OK) {
		fprintf(stderr, "phone-hal-fake-audio: %s: adding %s: status %d\n", device, AUDIO_MODULE_NAME, status);
		return 1;
	}
	char route[512];
	fakeaudio_route(&f, route, sizeof route);
	fprintf(stderr, "phone-hal-fake-audio: %s on %s (process %d)\n", AUDIO_MODULE_NAME, device, (int)getpid());
	fprintf(stderr, "phone-hal-fake-audio: route: %s\n", route);
	gulong id = gbinder_servicemanager_add_presence_handler(sm, presence, loop);
	g_unix_signal_add(SIGTERM, quit, loop);
	g_unix_signal_add(SIGINT, quit, loop);
	g_main_loop_run(loop);
	gbinder_servicemanager_remove_handler(sm, id);
	gbinder_local_object_drop(obj);
	gbinder_local_object_drop(tobj);
	gbinder_servicemanager_unref(sm);
	g_main_loop_unref(loop);
	return 0;
}
