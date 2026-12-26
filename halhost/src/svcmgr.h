#ifndef KARIO_HAL_SVCMGR_H
#define KARIO_HAL_SVCMGR_H

#include "parcel.h"

/* The servicemanager's table: Android 11's IServiceManager (libgbinder's
   "aidl3" servicemanager and RPC protocols), without the device. Handles
   are this process's binder handles; ops issue the binder commands. */

#define SM_GET_SERVICE 1
#define SM_CHECK_SERVICE 2
#define SM_ADD_SERVICE 3
#define SM_LIST_SERVICES 4
#define SM_REGISTER_FOR_NOTIFICATIONS 5
#define SM_UNREGISTER_FOR_NOTIFICATIONS 6
#define SM_FOURCC(a, b, c, d) (((uint32_t)(a) << 24) | ((uint32_t)(b) << 16) | ((uint32_t)(c) << 8) | (uint32_t)(d))
#define SM_PING SM_FOURCC('_', 'P', 'N', 'G')
#define SM_IFACE "android.os.IServiceManager"
#define SM_CALLBACK_IFACE "android.os.IServiceCallback"
#define SM_ON_REGISTRATION 1
/* The header Android 11's libbinder writes before the interface name:
   the strict mode policy, the work source, the partition's word. */
#define SM_STRICT_MODE_PENALTY_GATHER (0x40 << 16)
#define SM_UNSET_WORK_SOURCE (-1)
#define SM_SYSTEM_HEADER SM_FOURCC('S', 'Y', 'S', 'T')

#define SVCMGR_MAX 128

struct svcmgr_ops {
	/* Hold a handle (BC_ACQUIRE) and ask to hear of its death. */
	void (*acquire)(void *ctx, uint32_t handle);
	/* Let it go; dead: its death came, there is no notification to clear. */
	void (*release)(void *ctx, uint32_t handle, int dead);
	/* A one-way transaction to a handle; the parcel is the callee's. */
	void (*oneway)(void *ctx, uint32_t handle, uint32_t code, struct parcel *data);
};

struct svcmgr_service {
	char name[PARCEL_STRING_MAX + 1];
	uint32_t handle;
	int32_t stability;
};

struct svcmgr_watch {
	char name[PARCEL_STRING_MAX + 1];
	uint32_t handle;
};

struct svcmgr_ref {
	uint32_t handle;
	int count;
};

struct svcmgr {
	struct svcmgr_service services[SVCMGR_MAX];
	size_t nservices;
	struct svcmgr_watch watches[SVCMGR_MAX];
	size_t nwatches;
	struct svcmgr_ref refs[2 * SVCMGR_MAX];
	size_t nrefs;
	const struct svcmgr_ops *ops;
	void *ctx;
};

void svcmgr_init(struct svcmgr *m, const struct svcmgr_ops *ops, void *ctx);
/* A transaction to the context manager: 0 with the reply written, or a
   status (a negative errno) the reply carries instead (TF_STATUS_CODE). */
int svcmgr_transact(struct svcmgr *m, uint32_t code, const void *data, size_t size, const uint64_t *offsets,
		    size_t noffsets, struct parcel *reply);
/* A handle's death notification came: its services and watches go. */
void svcmgr_dead(struct svcmgr *m, uint32_t handle);
/* Android's rule for service names. */
int svcmgr_valid_name(const char *name);

#endif
