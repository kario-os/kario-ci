/* phone-hal-fake [device]: a HAL service standing in for a vendor's, for
   the tests: registers kario.hal.test.IEcho/default (echo.h) with the
   servicemanager of the HAL host's binder through libgbinder and serves
   it until the servicemanager goes or SIGTERM. */
#include "echo.h"

#include <gbinder.h>
#include <glib-unix.h>
#include <signal.h>
#include <stdio.h>
#include <unistd.h>

static GBinderLocalReply *serve(GBinderLocalObject *obj, GBinderRemoteRequest *req, guint code, guint flags,
				int *status, void *data)
{
	(void)flags;
	(void)data;
	if (g_strcmp0(gbinder_remote_request_interface(req), ECHO_IFACE)) {
		*status = GBINDER_STATUS_FAILED;
		return NULL;
	}
	GBinderReader r;
	GBinderLocalReply *reply = gbinder_local_object_new_reply(obj);
	gbinder_remote_request_init_reader(req, &r);
	switch (code) {
	case ECHO_ECHO: {
		char *text = gbinder_reader_read_string16(&r);
		if (!text) {
			gbinder_local_reply_unref(reply);
			*status = GBINDER_STATUS_FAILED;
			return NULL;
		}
		gbinder_local_reply_append_int32(reply, 0);
		gbinder_local_reply_append_string16(reply, text);
		g_free(text);
		break;
	}
	case ECHO_PID:
		gbinder_local_reply_append_int32(reply, 0);
		gbinder_local_reply_append_int32(reply, (gint32)getpid());
		break;
	default:
		gbinder_local_reply_unref(reply);
		*status = GBINDER_STATUS_FAILED;
		return NULL;
	}
	*status = GBINDER_STATUS_OK;
	return reply;
}

static void presence(GBinderServiceManager *sm, void *loop)
{
	if (!gbinder_servicemanager_is_present(sm)) {
		fprintf(stderr, "phone-hal-fake: the servicemanager went\n");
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
	const char *device = argc > 1 ? argv[1] : HAL_DEVICE;
	GMainLoop *loop = g_main_loop_new(NULL, FALSE);
	GBinderServiceManager *sm = gbinder_servicemanager_new2(device, "aidl3", "aidl3");
	if (!sm) {
		fprintf(stderr, "phone-hal-fake: %s: not a binder device\n", device);
		return 1;
	}
	if (!gbinder_servicemanager_wait(sm, 5000)) {
		fprintf(stderr, "phone-hal-fake: %s: no servicemanager\n", device);
		return 1;
	}
	GBinderLocalObject *obj = gbinder_servicemanager_new_local_object(sm, ECHO_IFACE, serve, NULL);
	int status = gbinder_servicemanager_add_service_sync(sm, ECHO_NAME, obj);
	if (status != GBINDER_STATUS_OK) {
		fprintf(stderr, "phone-hal-fake: %s: adding %s: status %d\n", device, ECHO_NAME, status);
		return 1;
	}
	fprintf(stderr, "phone-hal-fake: %s on %s (process %d)\n", ECHO_NAME, device, (int)getpid());
	gulong id = gbinder_servicemanager_add_presence_handler(sm, presence, loop);
	g_unix_signal_add(SIGTERM, quit, loop);
	g_unix_signal_add(SIGINT, quit, loop);
	g_main_loop_run(loop);
	gbinder_servicemanager_remove_handler(sm, id);
	gbinder_local_object_drop(obj);
	gbinder_servicemanager_unref(sm);
	g_main_loop_unref(loop);
	return 0;
}
