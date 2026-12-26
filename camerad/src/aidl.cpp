#include "aidl.hpp"

namespace hal {

bool aidl_meta(Out& out, std::uint32_t code, std::int32_t version, const char* hash) {
    ::parcel p;
    parcel_init(&p);
    const bool meta = aidl_meta_reply(&p, code, version, hash) == 0;
    if (meta)
        out.raw({p.data, p.size});
    parcel_free(&p);
    return meta;
}

}  // namespace hal
