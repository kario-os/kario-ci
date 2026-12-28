// The basebands phone-telephonyd is built with, by the name a board's
// "modem" gives (sku.json; docs/24-sku-framework.md §8.8). A backend is an
// implementation of Modem; what is particular to one SoC (its carrier
// configurations, IMS, voice path, SIM slot) stays outside telephonyd. A new
// backend is an entry in backend.cpp and its sources in CMakeLists.txt, and
// tools/sku.py MODEMS names it for the boards.
#pragma once

#include <chrono>
#include <expected>
#include <functional>
#include <memory>
#include <optional>
#include <span>
#include <string>
#include <string_view>

#include "loop.hpp"
#include "mm_state.hpp"
#include "modem.hpp"

namespace tel {

struct Backend {
    std::unique_ptr<Modem> modem;
    SimModem* sim = nullptr;       // the simulated baseband's test hooks (sim.*), else none
    std::function<bool()> failed;  // after the loop stops: whether the backend stopped it (exit 1)
};

// What a backend may be made with: the loop, the service's events, the
// simulated network's texts, read only by the backend that needs them, the
// program that says the modem's IMS registration (ims.hpp), "" for none,
// how long a lost modem's status is held for the next (mm.hpp), the
// program that reads the SIM's phone book (modem.hpp, sim_book_reading),
// "" for the AT commands, the file that lists the emergency numbers for
// ModemManager (mm.hpp), "" for none, the socket of the board's program
// for the SIM's logical channels (uicc_link.hpp), the HAL host's radio
// relay's (radio.hpp), the file of the simulated SIM's purses, which
// phone-nfcd reaches too (uicc.hpp), "" to keep them in memory, the
// radio access technologies the board lets a ModemManager modem use
// (sku.json's modem_modes, mm.hpp), none to leave it the ones it has, the
// file that asks root for the modem's restart (mm.hpp), "" for none, and
// how long IMS is lost before the modem re-registers (mm.hpp, 0: never).
struct BackendDeps {
    Loop& loop;
    Modem::Events events;
    std::function<std::expected<SimNetwork, std::string>()> sim_network;
    std::string ims_status;
    std::chrono::milliseconds modem_grace = std::chrono::seconds(30);
    std::string sim_phonebook;
    std::string emergency_file;
    std::string uicc_socket;
    std::string radio_socket;
    std::string sim_card;
    std::optional<mm::Modes> modes;
    std::string modem_restart;
    std::chrono::milliseconds ims_down_wait = std::chrono::minutes(1);
};

struct BackendKind {
    std::string_view name;
    std::expected<Backend, std::string> (*make)(BackendDeps& deps);
};

std::span<const BackendKind> backends();
// The built-in backend of that name, nullptr for none.
const BackendKind* find_backend(std::string_view name);

}  // namespace tel
