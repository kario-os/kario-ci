#ifndef KARIO_HAL_AIDL_H
#define KARIO_HAL_AIDL_H

#include "parcel.h"

#include <stdint.h>

/* The meta transactions the AIDL compiler gives every versioned interface
   (system/tools/aidl, transaction_ids.h: FIRST_CALL_TRANSACTION plus
   kGetInterfaceVersionId, 0xfffffe, and kGetInterfaceHashId, 0xfffffd);
   two-way. Every HAL and callback of the HAL host's asks and answers them
   by these. */
#define AIDL_FIRST_CALL_TRANSACTION 0x00000001u
#define AIDL_GET_INTERFACE_VERSION (AIDL_FIRST_CALL_TRANSACTION + 0x00fffffeu)
#define AIDL_GET_INTERFACE_HASH (AIDL_FIRST_CALL_TRANSACTION + 0x00fffffdu)

/* What an interface at version, of hash (ASCII), replies to code when it
   is one of the two: the status (0), then the int or the String16. 0, or
   -1 for any other code (nothing written). */
int aidl_meta_reply(struct parcel *p, uint32_t code, int32_t version, const char *hash);

#endif
