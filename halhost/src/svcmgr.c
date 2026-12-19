#include "svcmgr.h"

#include <errno.h>
#include <linux/android/binder.h>
#include <string.h>

void svcmgr_init(struct svcmgr *m, const struct svcmgr_ops *ops, void *ctx)
{
	memset(m, 0, sizeof *m);
	m->ops = ops;
	m->ctx = ctx;
}

int svcmgr_valid_name(const char *name)
{
	size_t n = strlen(name);
	if (n == 0 || n > 127)
		return 0;
	for (size_t i = 0; i < n; i++) {
		char c = name[i];
		if (!((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' ||
		      c == '-' || c == '.' || c == '/'))
			return 0;
	}
	return 1;
}

static int hold(struct svcmgr *m, uint32_t handle)
{
	for (size_t i = 0; i < m->nrefs; i++) {
		if (m->refs[i].handle == handle) {
			m->refs[i].count++;
			return 0;
		}
	}
	if (m->nrefs == sizeof m->refs / sizeof m->refs[0])
		return -1;
	m->refs[m->nrefs++] = (struct svcmgr_ref){handle, 1};
	m->ops->acquire(m->ctx, handle);
	return 0;
}

static void drop(struct svcmgr *m, uint32_t handle)
{
	for (size_t i = 0; i < m->nrefs; i++) {
		if (m->refs[i].handle != handle)
			continue;
		if (--m->refs[i].count == 0) {
			m->refs[i] = m->refs[--m->nrefs];
			m->ops->release(m->ctx, handle, 0);
		}
		return;
	}
}

static struct svcmgr_service *find(struct svcmgr *m, const char *name)
{
	for (size_t i = 0; i < m->nservices; i++)
		if (!strcmp(m->services[i].name, name))
			return &m->services[i];
	return NULL;
}

static void write_header(struct parcel *p, const char *iface)
{
	parcel_write_i32(p, SM_STRICT_MODE_PENALTY_GATHER);
	parcel_write_i32(p, SM_UNSET_WORK_SOURCE);
	parcel_write_i32(p, SM_SYSTEM_HEADER);
	parcel_write_string16(p, iface);
}

/* IServiceCallback.onRegistration(String name, IBinder binder), one-way. */
static void notify(struct svcmgr *m, uint32_t callback, const struct svcmgr_service *s)
{
	struct parcel p;
	parcel_init(&p);
	write_header(&p, SM_CALLBACK_IFACE);
	parcel_write_string16(&p, s->name);
	parcel_write_handle(&p, s->handle, s->stability);
	m->ops->oneway(m->ctx, callback, SM_ON_REGISTRATION, &p);
}

static int add_service(struct svcmgr *m, const char *name, uint32_t handle, int32_t stability)
{
	struct svcmgr_service *s = find(m, name);
	if (!s && m->nservices == SVCMGR_MAX)
		return -ENOMEM;
	if (hold(m, handle) < 0)
		return -ENOMEM;
	if (s) {
		drop(m, s->handle);
	} else {
		s = &m->services[m->nservices++];
		strcpy(s->name, name);
	}
	s->handle = handle;
	s->stability = stability;
	for (size_t i = 0; i < m->nwatches; i++)
		if (!strcmp(m->watches[i].name, name))
			notify(m, m->watches[i].handle, s);
	return 0;
}

static int watch(struct svcmgr *m, const char *name, uint32_t handle)
{
	for (size_t i = 0; i < m->nwatches; i++)
		if (m->watches[i].handle == handle && !strcmp(m->watches[i].name, name))
			return 0;
	if (m->nwatches == SVCMGR_MAX || hold(m, handle) < 0)
		return -ENOMEM;
	struct svcmgr_watch *w = &m->watches[m->nwatches++];
	strcpy(w->name, name);
	w->handle = handle;
	const struct svcmgr_service *s = find(m, name);
	if (s)
		notify(m, handle, s);
	return 0;
}

static void unwatch(struct svcmgr *m, const char *name, uint32_t handle)
{
	for (size_t i = 0; i < m->nwatches; i++) {
		if (m->watches[i].handle == handle && !strcmp(m->watches[i].name, name)) {
			m->watches[i] = m->watches[--m->nwatches];
			drop(m, handle);
			return;
		}
	}
}

/* A name and the binder object after it, which must be another process's. */
static int read_name_object(struct parcel_reader *r, char *name, uint32_t *handle, int32_t *stability)
{
	uint32_t type;
	uint64_t value;
	if (parcel_read_string16(r, name) < 0 || !svcmgr_valid_name(name))
		return -EINVAL;
	if (parcel_read_object(r, &type, &value, stability) < 0 || type != BINDER_TYPE_HANDLE || !value)
		return -EINVAL;
	*handle = (uint32_t)value;
	return 0;
}

int svcmgr_transact(struct svcmgr *m, uint32_t code, const void *data, size_t size, const uint64_t *offsets,
		    size_t noffsets, struct parcel *reply)
{
	struct parcel_reader r;
	int32_t policy, work, header, n;
	char iface[PARCEL_STRING_MAX + 1], name[PARCEL_STRING_MAX + 1];
	uint32_t handle;
	int32_t stability;
	int err;

	if (code == SM_PING)
		return 0;
	if (code < SM_GET_SERVICE || code > SM_UNREGISTER_FOR_NOTIFICATIONS)
		return -EBADMSG;
	parcel_reader_init(&r, data, size, offsets, noffsets);
	if (parcel_read_i32(&r, &policy) < 0 || parcel_read_i32(&r, &work) < 0 || parcel_read_i32(&r, &header) < 0 ||
	    parcel_read_string16(&r, iface) < 0 || strcmp(iface, SM_IFACE))
		return -EPERM;
	switch (code) {
	case SM_GET_SERVICE:
	case SM_CHECK_SERVICE: {
		if (parcel_read_string16(&r, name) < 0)
			return -EINVAL;
		const struct svcmgr_service *s = find(m, name);
		parcel_write_i32(reply, 0);
		parcel_write_handle(reply, s ? s->handle : 0, s ? s->stability : 0);
		break;
	}
	case SM_ADD_SERVICE:
		/* allowIsolated and dumpPriority follow; nothing here uses them. */
		if ((err = read_name_object(&r, name, &handle, &stability)) < 0)
			return err;
		if (parcel_read_i32(&r, &n) < 0 || parcel_read_i32(&r, &n) < 0)
			return -EINVAL;
		if ((err = add_service(m, name, handle, stability)) < 0)
			return err;
		parcel_write_i32(reply, 0);
		break;
	case SM_LIST_SERVICES:
		if (parcel_read_i32(&r, &n) < 0)
			return -EINVAL;
		parcel_write_i32(reply, 0);
		parcel_write_i32(reply, (int32_t)m->nservices);
		for (size_t i = 0; i < m->nservices; i++)
			parcel_write_string16(reply, m->services[i].name);
		break;
	case SM_REGISTER_FOR_NOTIFICATIONS:
		if ((err = read_name_object(&r, name, &handle, &stability)) < 0)
			return err;
		if ((err = watch(m, name, handle)) < 0)
			return err;
		parcel_write_i32(reply, 0);
		break;
	case SM_UNREGISTER_FOR_NOTIFICATIONS:
		if ((err = read_name_object(&r, name, &handle, &stability)) < 0)
			return err;
		unwatch(m, name, handle);
		parcel_write_i32(reply, 0);
		break;
	}
	return reply->failed ? -ENOMEM : 0;
}

void svcmgr_dead(struct svcmgr *m, uint32_t handle)
{
	size_t i, j;
	for (i = j = 0; i < m->nservices; i++)
		if (m->services[i].handle != handle)
			m->services[j++] = m->services[i];
	m->nservices = j;
	for (i = j = 0; i < m->nwatches; i++)
		if (m->watches[i].handle != handle)
			m->watches[j++] = m->watches[i];
	m->nwatches = j;
	for (i = 0; i < m->nrefs; i++) {
		if (m->refs[i].handle == handle) {
			m->refs[i] = m->refs[--m->nrefs];
			m->ops->release(m->ctx, handle, 1);
			return;
		}
	}
}
