#ifndef KARIO_HAL_H
#define KARIO_HAL_H

/* libkariohal: a Kario service's handle on one HAL service of the HAL
   host's binder (docs/24-sku-framework.md section 8.10.4), through
   libgbinder, Android 11's protocols (the RPC header and the
   servicemanager both "aidl3").

   libgbinder runs on one thread of the library's, which iterates GLib's
   default main context: a program that runs that context itself uses
   libgbinder directly instead. Every function may be called from any
   thread; the callbacks run on the library's thread and may call
   kario_hal_call, not kario_hal_close. */

#include <gbinder.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct kario_hal kario_hal;

enum kario_hal_event {
	KARIO_HAL_UP = 1,   /* the service is registered and answers */
	KARIO_HAL_DOWN = 2, /* its process died; the next registration brings it up */
};

typedef void (*kario_hal_event_fn)(kario_hal *hal, int event, void *data);
/* A call's arguments, after the interface header. */
typedef void (*kario_hal_write_fn)(GBinderWriter *w, void *data);
/* Its result, after the AIDL status (0); nonzero fails the call. */
typedef int (*kario_hal_read_fn)(GBinderReader *r, void *data);

struct kario_hal_status {
	int up;
	unsigned arrivals; /* times it came up */
	unsigned deaths;   /* times its process died while up */
};

/* Watches name (of interface iface) on device: while the device or its
   servicemanager is not there it is looked for every second, then the
   service's registrations and deaths are followed. NULL only when out of
   memory. */
kario_hal *kario_hal_open(const char *device, const char *name, const char *iface, kario_hal_event_fn fn,
			  void *data);
void kario_hal_close(kario_hal *hal);
void kario_hal_status(kario_hal *hal, struct kario_hal_status *st);
/* 0 once up, -ETIMEDOUT after timeout_ms. */
int kario_hal_wait_up(kario_hal *hal, int timeout_ms);
/* A two-way call: 0; -ENOTCONN while down; -EIO when the transaction
   failed (the process died meanwhile); -EPROTO when the reply is not
   0 then what read takes; -EREMOTEIO when it is an AIDL exception. */
int kario_hal_call(kario_hal *hal, uint32_t code, kario_hal_write_fn write, kario_hal_read_fn read, void *data);
/* An object of this process's to hand the service in a call (a callback
   interface, iface; VINTF-stable, as a vendor HAL takes only such), whose
   transactions fn answers on the library's thread. One a handle: made by
   the first call once the servicemanager is there (NULL before, or out of
   memory), the same one after, dropped by kario_hal_close. */
GBinderLocalObject *kario_hal_local(kario_hal *hal, const char *iface, GBinderLocalTransactFunc fn, void *data);

#ifdef __cplusplus
}
#endif

#endif
