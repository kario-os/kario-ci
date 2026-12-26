#ifndef KARIO_HAL_AIDLBINDER_H
#define KARIO_HAL_AIDLBINDER_H

#include "aidl.h"

#include <gbinder.h>

/* obj's reply to the meta transaction code, aidl_meta_reply's as
   libgbinder sends it; NULL for any other code. */
static inline GBinderLocalReply *aidl_meta_answer(GBinderLocalObject *obj, guint code, gint32 version,
						  const char *hash)
{
	struct parcel p;
	GBinderLocalReply *reply = NULL;
	parcel_init(&p);
	if (aidl_meta_reply(&p, code, version, hash) == 0) {
		GBinderWriter w;
		reply = gbinder_local_object_new_reply(obj);
		gbinder_local_reply_init_writer(reply, &w);
		gbinder_writer_append_bytes(&w, p.data, p.size);
	}
	parcel_free(&p);
	return reply;
}

#endif
