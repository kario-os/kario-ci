#include "backend.hpp"

#include <algorithm>
#include <array>

#ifdef TEL_MODEMMANAGER
#include "mm.hpp"
#endif
#include "radio.hpp"

namespace tel {

namespace {

std::expected<Backend, std::string> make_sim(BackendDeps& d) {
    auto net = d.sim_network();
    if (!net) return std::unexpected(net.error());
    auto s = std::make_unique<SimModem>(d.loop, d.events, std::move(*net), d.sim_card);
    SimModem* sim = s.get();
    return Backend{.modem = std::move(s), .sim = sim};
}

#ifdef TEL_MODEMMANAGER
std::expected<Backend, std::string> make_modemmanager(BackendDeps& d) {
    auto m = std::make_unique<MmModem>(d.loop, d.events, d.ims_status, d.modem_grace, d.sim_phonebook, d.emergency_file,
                                       d.uicc_socket, d.modes, d.modem_restart, d.ims_down_wait);
    if (auto r = m->start(); !r) return std::unexpected(r.error());
    MmModem* mm = m.get();
    return Backend{.modem = std::move(m), .failed = [mm] { return mm->failed(); }};
}
#endif

std::expected<Backend, std::string> make_android_radio(BackendDeps& d) {
    auto m = std::make_unique<RadioModem>(d.loop, d.events, d.radio_socket);
    m->start();
    return Backend{.modem = std::move(m)};
}

constexpr std::array kBackends{
    BackendKind{"sim", make_sim},
#ifdef TEL_MODEMMANAGER
    BackendKind{"modemmanager", make_modemmanager},
#endif
    BackendKind{"android-radio", make_android_radio},
};

}  // namespace

std::span<const BackendKind> backends() {
    return kBackends;
}

const BackendKind* find_backend(std::string_view name) {
    auto it = std::ranges::find(kBackends, name, &BackendKind::name);
    return it == kBackends.end() ? nullptr : &*it;
}

}  // namespace tel
