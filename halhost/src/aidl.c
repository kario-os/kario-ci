#include "aidl.h"

int aidl_meta_reply(struct parcel *p, uint32_t code, int32_t version, const char *hash)
{
	if (code != AIDL_GET_INTERFACE_VERSION && code != AIDL_GET_INTERFACE_HASH)
		return -1;
	parcel_write_i32(p, 0);
	if (code == AIDL_GET_INTERFACE_VERSION)
		parcel_write_i32(p, version);
	else
		parcel_write_string16(p, hash);
	return 0;
}
