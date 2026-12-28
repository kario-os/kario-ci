#include "kario_hal.h"

#include <errno.h>

/* Protocols of Android 11 to 14 (13 and 14 bring the AIDL radio HAL). */
#define SM_PROTOCOL "aidl3"
#define RPC_PROTOCOL "aidl3"
/* Looking for a device or servicemanager not there: every second, then
   less often, so a phone without a HAL host does not wake for it. */
#define RETRY_FIRST_S 1
#define RETRY_MAX_S 60

struct kario_hal {
	char *device, *name, *iface;
	kario_hal_event_fn fn;
	void *data;
	/* The library's thread only. */
	GBinderServiceManager *sm;
	gulong presence_id, reg_id;
	GBinderRemoteObject *obj;
	gulong death_id;
	GBinderClient *client;
	GBinderLocalObject *local;
	guint retry;
	guint retry_s;
	/* Under lock. */
	GMutex lock;
	GCond cond;
	struct kario_hal_status st;
};

/* The library's thread: GLib's default main context, which libgbinder
   uses for its callbacks and its sync calls. */
static GMutex loop_lock;
static GThread *loop_thread;
static GMainLoop *loop;
static unsigned loop_users;

static GMutex job_lock;
static GCond job_cond;

struct job {
	void (*fn)(void *arg);
	void *arg;
	gboolean done;
};

static gboolean job_run(gpointer p)
{
	struct job *j = p;
	if (j->fn)
		j->fn(j->arg);
	g_mutex_lock(&job_lock);
	j->done = TRUE;
	g_cond_broadcast(&job_cond);
	g_mutex_unlock(&job_lock);
	return G_SOURCE_REMOVE;
}

/* fn(arg) on the library's thread, waiting for it. */
static void on_loop(void (*fn)(void *arg), void *arg)
{
	if (g_thread_self() == loop_thread) {
		fn(arg);
		return;
	}
	struct job j = {fn, arg, FALSE};
	GSource *s = g_idle_source_new();
	g_source_set_priority(s, G_PRIORITY_DEFAULT);
	g_source_set_callback(s, job_run, &j, NULL);
	g_source_attach(s, NULL);
	g_source_unref(s);
	g_mutex_lock(&job_lock);
	while (!j.done)
		g_cond_wait(&job_cond, &job_lock);
	g_mutex_unlock(&job_lock);
}

static gpointer loop_main(gpointer p)
{
	g_main_loop_run(p);
	return NULL;
}

static void loop_ref(void)
{
	g_mutex_lock(&loop_lock);
	if (loop_users++ == 0) {
		struct job started = {NULL, NULL, FALSE};
		loop = g_main_loop_new(NULL, FALSE);
		g_idle_add(job_run, &started);
		loop_thread = g_thread_new("kario-hal", loop_main, loop);
		g_mutex_lock(&job_lock);
		while (!started.done)
			g_cond_wait(&job_cond, &job_lock);
		g_mutex_unlock(&job_lock);
	}
	g_mutex_unlock(&loop_lock);
}

static void loop_unref(void)
{
	g_mutex_lock(&loop_lock);
	if (--loop_users == 0) {
		g_main_loop_quit(loop);
		g_thread_join(loop_thread);
		loop_thread = NULL;
		g_main_loop_unref(loop);
		loop = NULL;
	}
	g_mutex_unlock(&loop_lock);
}

static void hal_try(kario_hal *h);

static void set_up(kario_hal *h, int up)
{
	g_mutex_lock(&h->lock);
	h->st.up = up;
	if (up)
		h->st.arrivals++;
	else
		h->st.deaths++;
	g_cond_broadcast(&h->cond);
	g_mutex_unlock(&h->lock);
	if (h->fn)
		h->fn(h, up ? KARIO_HAL_UP : KARIO_HAL_DOWN, h->data);
}

static void hal_drop(kario_hal *h)
{
	if (!h->obj)
		return;
	gbinder_remote_object_remove_handler(h->obj, h->death_id);
	h->death_id = 0;
	gbinder_client_unref(h->client);
	h->client = NULL;
	gbinder_remote_object_unref(h->obj);
	h->obj = NULL;
}

static void hal_died(GBinderRemoteObject *obj, void *p)
{
	kario_hal *h = p;
	(void)obj;
	hal_drop(h);
	set_up(h, 0);
}

static void hal_get(kario_hal *h)
{
	if (h->obj || !h->sm)
		return;
	int status = 0;
	GBinderRemoteObject *obj = gbinder_servicemanager_get_service_sync(h->sm, h->name, &status);
	if (!obj || gbinder_remote_object_is_dead(obj))
		return;
	h->obj = gbinder_remote_object_ref(obj);
	h->client = gbinder_client_new(obj, h->iface);
	h->death_id = gbinder_remote_object_add_death_handler(obj, hal_died, h);
	set_up(h, 1);
}

static void hal_registered(GBinderServiceManager *sm, const char *name, void *p)
{
	(void)sm;
	(void)name;
	hal_get(p);
}

static void hal_presence(GBinderServiceManager *sm, void *p)
{
	(void)sm;
	hal_try(p);
}

static gboolean hal_retry(gpointer p)
{
	kario_hal *h = p;
	h->retry = 0;
	hal_try(h);
	return G_SOURCE_REMOVE;
}

static void hal_try(kario_hal *h)
{
	if (!h->sm) {
		h->sm = gbinder_servicemanager_new2(h->device, SM_PROTOCOL, RPC_PROTOCOL);
		if (!h->sm) {
			if (!h->retry) {
				h->retry = g_timeout_add_seconds(h->retry_s, hal_retry, h);
				h->retry_s = MIN(h->retry_s * 2, RETRY_MAX_S);
			}
			return;
		}
		h->retry_s = RETRY_FIRST_S;
		h->presence_id = gbinder_servicemanager_add_presence_handler(h->sm, hal_presence, h);
	}
	if (!gbinder_servicemanager_is_present(h->sm))
		return;
	if (!h->reg_id)
		h->reg_id = gbinder_servicemanager_add_registration_handler(h->sm, h->name, hal_registered, h);
	hal_get(h);
}

static void open_run(void *p)
{
	hal_try(p);
}

kario_hal *kario_hal_open(const char *device, const char *name, const char *iface, kario_hal_event_fn fn,
			  void *data)
{
	kario_hal *h = g_try_new0(kario_hal, 1);
	if (!h)
		return NULL;
	h->device = g_strdup(device);
	h->name = g_strdup(name);
	h->iface = g_strdup(iface);
	h->fn = fn;
	h->data = data;
	h->retry_s = RETRY_FIRST_S;
	g_mutex_init(&h->lock);
	g_cond_init(&h->cond);
	loop_ref();
	on_loop(open_run, h);
	return h;
}

static void close_run(void *p)
{
	kario_hal *h = p;
	if (h->retry)
		g_source_remove(h->retry);
	h->retry = 0;
	hal_drop(h);
	if (h->local) {
		gbinder_local_object_drop(h->local);
		h->local = NULL;
	}
	if (h->sm) {
		if (h->reg_id)
			gbinder_servicemanager_remove_handler(h->sm, h->reg_id);
		gbinder_servicemanager_remove_handler(h->sm, h->presence_id);
		gbinder_servicemanager_unref(h->sm);
		h->sm = NULL;
	}
}

void kario_hal_close(kario_hal *h)
{
	if (!h)
		return;
	on_loop(close_run, h);
	loop_unref();
	g_mutex_clear(&h->lock);
	g_cond_clear(&h->cond);
	g_free(h->device);
	g_free(h->name);
	g_free(h->iface);
	g_free(h);
}

void kario_hal_status(kario_hal *h, struct kario_hal_status *st)
{
	g_mutex_lock(&h->lock);
	*st = h->st;
	g_mutex_unlock(&h->lock);
}

int kario_hal_wait_up(kario_hal *h, int timeout_ms)
{
	gint64 end = g_get_monotonic_time() + (gint64)timeout_ms * G_TIME_SPAN_MILLISECOND;
	g_mutex_lock(&h->lock);
	while (!h->st.up && g_cond_wait_until(&h->cond, &h->lock, end))
		;
	int up = h->st.up;
	g_mutex_unlock(&h->lock);
	return up ? 0 : -ETIMEDOUT;
}

struct call {
	kario_hal *h;
	uint32_t code;
	kario_hal_write_fn write;
	kario_hal_read_fn read;
	void *data;
	int ret;
};

static void call_run(void *p)
{
	struct call *c = p;
	GBinderClient *client = c->h->client;
	if (!client) {
		c->ret = -ENOTCONN;
		return;
	}
	GBinderLocalRequest *req = gbinder_client_new_request(client);
	if (c->write) {
		GBinderWriter w;
		gbinder_local_request_init_writer(req, &w);
		c->write(&w, c->data);
	}
	int status = 0;
	GBinderRemoteReply *reply = gbinder_client_transact_sync_reply(client, c->code, req, &status);
	gbinder_local_request_unref(req);
	if (!reply || status != GBINDER_STATUS_OK) {
		c->ret = -EIO;
	} else {
		GBinderReader r;
		gint32 exception;
		gbinder_remote_reply_init_reader(reply, &r);
		if (!gbinder_reader_read_int32(&r, &exception))
			c->ret = -EPROTO;
		else if (exception)
			c->ret = -EREMOTEIO;
		else if (c->read && c->read(&r, c->data))
			c->ret = -EPROTO;
		else
			c->ret = 0;
	}
	if (reply)
		gbinder_remote_reply_unref(reply);
}

int kario_hal_call(kario_hal *h, uint32_t code, kario_hal_write_fn write, kario_hal_read_fn read, void *data)
{
	struct call c = {h, code, write, read, data, 0};
	on_loop(call_run, &c);
	return c.ret;
}

struct local {
	kario_hal *h;
	const char *iface;
	GBinderLocalTransactFunc fn;
	void *data;
};

static void local_run(void *p)
{
	struct local *l = p;
	kario_hal *h = l->h;
	if (h->local || !h->sm)
		return;
	h->local = gbinder_servicemanager_new_local_object(h->sm, l->iface, l->fn, l->data);
	if (h->local)
		gbinder_local_object_set_stability(h->local, GBINDER_STABILITY_VINTF);
}

GBinderLocalObject *kario_hal_local(kario_hal *h, const char *iface, GBinderLocalTransactFunc fn, void *data)
{
	struct local l = {h, iface, fn, data};
	on_loop(local_run, &l);
	return h->local;
}
