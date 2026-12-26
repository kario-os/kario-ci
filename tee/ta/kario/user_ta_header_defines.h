/* The TA's properties, for OP-TEE's TA dev kit, which wants this file's
   name. TA_VERSION is gpd.ta.version; the signed header's version, which
   OP-TEE holds against rollback, is the Makefile's CFG_TA_VERSION. */
#ifndef USER_TA_HEADER_DEFINES_H
#define USER_TA_HEADER_DEFINES_H

#include "kario_ta.h"

#define TA_UUID KARIO_TA_UUID

/* One instance for every session: phone-keystored's and root's
   (phone-datakeys', a test's). */
#define TA_FLAGS (TA_FLAG_SINGLE_INSTANCE | TA_FLAG_MULTI_SESSION)

#define TA_STACK_SIZE (4 * 1024)
#define TA_DATA_SIZE (32 * 1024)

#define TA_VERSION "1.7"
#define TA_DESCRIPTION "Kario: the device key and the data keys"

#endif
