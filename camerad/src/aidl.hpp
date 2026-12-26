// AIDL's meta transactions, getInterfaceVersion and getInterfaceHash, for
// camerad's objects as for the HAL host's: the codes of halhost/src/aidl.h
// and the replies of its aidl_meta_reply (halhost's aidl.c and parcel.c,
// which CMakeLists.txt's halaidl links in).
#pragma once

#include <cstdint>

#include "parcel.hpp"

extern "C" {
#include "aidl.h"
}

namespace hal {

inline constexpr std::uint32_t get_interface_version = AIDL_GET_INTERFACE_VERSION;
inline constexpr std::uint32_t get_interface_hash = AIDL_GET_INTERFACE_HASH;

// aidl_meta writes the reply of an interface at version, of hash (ASCII),
// when code is one of the two: the status, then the int or the String;
// false for any other code, nothing written.
bool aidl_meta(Out& out, std::uint32_t code, std::int32_t version, const char* hash);

}  // namespace hal
