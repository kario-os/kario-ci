// phone-telephonyd: calls, SMS and network status for the shell.
//
//	phone-telephonyd --run-dir DIR [--state-dir DIR] [--modem sim|modemmanager|android-radio] [--sku FILE] [--network FILE]
//	                 [--apns FILE] [--ims-status PROGRAM] [--sim-phonebook PROGRAM] [--modem-grace SECONDS]
//	                 [--uicc-socket PATH] [--radio-socket PATH] [--socket PATH] [--emergency-file PATH]
//	                 [--modem-restart PATH] [--ims-down-wait SECONDS]
//
// Listens on --socket, by default DIR/telephonyd.sock; the ModemManager
// backend keeps the emergency numbers where the phone is in
// --emergency-file, by default DIR/emergency-numbers, for ModemManager
// (mm.hpp). A phone's unit puts both in telephonyd's own runtime
// directory: DIR (/run/phone) is root's, and telephonyd is not (docs/17
// §5.8). Without --modem the backend is the "modem"
// of the device description (--sku, the phone-sku package's sku.json), else
// the simulated baseband; its "modem_modes" are the radio access
// technologies the ModemManager backend asks the modem for (mm.hpp), and
// without them, or with ones it cannot read, the modem keeps those it has.
// The simulated network's texts come from --network,
// by default share/phone/sim-network.json under the prefix the program is
// installed in; without that file it speaks English. The carriers' APNs
// come from --apns, by default share/phone/apns.json there; without it
// the data link uses the network's default APN. The modem's IMS
// registration (ims.hpp) comes from --ims-status, by default
// libexec/phone-telephonyd/ims-status there, which the board's SoC glue
// installs; without it a call is not put down to IMS. The SIM's phone book
// comes from --sim-phonebook, by default libexec/phone-telephonyd/sim-phonebook
// there (modem.hpp, sim_book_reading), the same glue's; without it
// ModemManager's backend reads it with AT commands. A modem ModemManager
// takes away keeps its status for the next one for --modem-grace seconds
// at most (30; mm.hpp), and an emergency call dialled with no modem waits
// that long for one. A modem held offline is restarted by root on
// --modem-restart, the file the backend writes to ask for it (mm.hpp);
// without it the journal only says so. A modem whose IMS registration was
// lost for --ims-down-wait seconds (60; 0 for never) re-registers on the
// network (mm.hpp). ModemManager's backend reaches the
// SIM's logical channels through the board's program listening on --uicc-socket, by
// default DIR/uicc.sock (uicc_link.hpp); without it there are none. The
// android-radio backend reaches the vendor's radio HAL through the HAL
// host's relay listening on --radio-socket, by default DIR/hal-radio.sock
// (radio.hpp); without it there is no modem until it is there. The
// simulated baseband's SIM keeps its purses in sim-card/sim-card.json
// under --state-dir, the card phone-nfcd's simulated NFC controller
// reaches over SWP (uicc.hpp; a directory of telephonyd's group, which
// nfcd joins); without --state-dir in memory.

#include <unistd.h>

#include <algorithm>
#include <chrono>
#include <csignal>
#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <print>
#include <sstream>
#include <string>
#include <string_view>

#include "backend.hpp"
#include "json.hpp"
#include "loop.hpp"
#include "mm_state.hpp"
#include "modem.hpp"
#include "server.hpp"
#include "service.hpp"
#ifdef TEL_SYSTEMD
#include "systemd.hpp"
#endif

// The device description, null when there is none to read.
static json::Value sku_file(const std::string& path) {
    std::ifstream in(path);
    if (!in) return {};
    std::stringstream ss;
    ss << in.rdbuf();
    auto v = json::parse(ss.str());
    return v && v->is_object() ? *v : json::Value{};
}

// A data file of the prefix this program runs from (PREFIX/bin/phone-telephonyd),
// "" when it is not there.
static std::string shared(const char* name) {
    std::error_code ec;
    auto exe = std::filesystem::read_symlink("/proc/self/exe", ec);
    auto found = exe.parent_path().parent_path() / "share" / "phone" / name;
    if (ec || !std::filesystem::exists(found)) {
        std::println(stderr, "phone-telephonyd: no {}", found.string());
        return "";
    }
    return found.string();
}

// The simulated network: --network, else sim-network.json in the prefix's
// data, else the built-in English texts.
static std::expected<tel::SimNetwork, std::string> sim_network(std::string path) {
    if (path.empty()) path = shared("sim-network.json");
    if (path.empty()) return tel::SimNetwork{};
    return tel::SimNetwork::load(path);
}

// The board's program (the IMS registration, the SIM's phone book): the
// option's, else the prefix's, else none.
static std::string glue_program(std::string path, const char* name) {
    if (!path.empty()) return path;
    std::error_code ec;
    auto exe = std::filesystem::read_symlink("/proc/self/exe", ec);
    auto found = exe.parent_path().parent_path() / "libexec" / "phone-telephonyd" / name;
    return !ec && ::access(found.c_str(), X_OK) == 0 ? found.string() : "";
}

// The carriers' APNs: --apns, else apns.json in the prefix's data, else none.
static std::expected<tel::ApnDb, std::string> apn_db(std::string path) {
    if (path.empty()) path = shared("apns.json");
    if (path.empty()) return tel::ApnDb{};
    return tel::ApnDb::load(path);
}

int main(int argc, char** argv) {
    std::string run_dir = "/run/phone", state_dir, modem, sku, network, apns, ims, book, uicc, radio, sock, emergency, restart;
    int grace = 30, ims_down = 60;
    for (int i = 1; i + 1 < argc; i += 2) {
        std::string_view k = argv[i];
        if (k == "--run-dir") run_dir = argv[i + 1];
        else if (k == "--state-dir") state_dir = argv[i + 1];
        else if (k == "--modem") modem = argv[i + 1];
        else if (k == "--sku") sku = argv[i + 1];
        else if (k == "--network") network = argv[i + 1];
        else if (k == "--apns") apns = argv[i + 1];
        else if (k == "--ims-status") ims = argv[i + 1];
        else if (k == "--sim-phonebook") book = argv[i + 1];
        else if (k == "--modem-grace") grace = std::atoi(argv[i + 1]);
        else if (k == "--uicc-socket") uicc = argv[i + 1];
        else if (k == "--radio-socket") radio = argv[i + 1];
        else if (k == "--socket") sock = argv[i + 1];
        else if (k == "--emergency-file") emergency = argv[i + 1];
        else if (k == "--modem-restart") restart = argv[i + 1];
        else if (k == "--ims-down-wait") ims_down = std::atoi(argv[i + 1]);
    }
    if (uicc.empty()) uicc = (std::filesystem::path(run_dir) / "uicc.sock").string();
    if (radio.empty()) radio = (std::filesystem::path(run_dir) / "hal-radio.sock").string();
    if (sock.empty()) sock = (std::filesystem::path(run_dir) / "telephonyd.sock").string();
    if (emergency.empty()) emergency = (std::filesystem::path(run_dir) / "emergency-numbers").string();
    json::Value desc = sku.empty() ? json::Value{} : sku_file(sku);
    if (modem.empty()) modem = desc.str("modem");
    if (modem.empty()) modem = "sim";
    auto modes = tel::mm::board_modes(desc);
    if (!modes) std::println(stderr, "phone-telephonyd: {}: {}; the modem keeps the modes it has", sku, modes.error());
    std::signal(SIGPIPE, SIG_IGN);
    auto db = apn_db(apns);
    if (!db) {
        std::println(stderr, "phone-telephonyd: {}", db.error());
        return 1;
    }
    tel::Loop loop;
    tel::Server* server = nullptr;
    tel::Service service(state_dir.empty() ? "" : (std::filesystem::path(state_dir) / "telephony").string(),
                         [&](const json::Value& ev) {
                             if (server) server->broadcast(ev);
                         },
                         std::move(*db));
    const tel::BackendKind* kind = tel::find_backend(modem);
    if (!kind) {
        std::println(stderr, "phone-telephonyd: modem backend '{}' is not built in", modem);
        return 2;
    }
    tel::BackendDeps deps{.loop = loop, .events = service.events(), .sim_network = [&] { return sim_network(network); },
                          .ims_status = glue_program(ims, "ims-status"), .modem_grace = std::chrono::seconds(std::max(grace, 0)),
                          .sim_phonebook = glue_program(book, "sim-phonebook"),
                          .emergency_file = emergency,
                          .uicc_socket = uicc,
                          .radio_socket = radio,
                          .sim_card = state_dir.empty() ? "" : (std::filesystem::path(state_dir) / "sim-card" / "sim-card.json").string(),
                          .modes = modes.value_or(std::nullopt),
                          .modem_restart = restart,
                          .ims_down_wait = std::chrono::seconds(std::max(ims_down, 0))};
    auto backend = kind->make(deps);
    if (!backend) {
        std::println(stderr, "phone-telephonyd: {}", backend.error());
        return 1;
    }
    service.set_loop(loop);
    service.attach(backend->modem.get(), backend->sim);
    tel::Server srv(
        loop, [&](const std::string& m, const json::Value& p, tel::Server::Reply r, std::uint64_t client) { service.handle(m, p, std::move(r), client); },
        [&](std::uint64_t client) { service.client_gone(client); }, tel::Callers::of_system());
    server = &srv;
    if (auto r = srv.listen(sock); !r) {
        std::println(stderr, "phone-telephonyd: {}", r.error());
        return 1;
    }
    std::println("phone-telephonyd: modem {} on {}", modem, sock);
    if (modem == "modemmanager" && !deps.ims_status.empty()) std::println("phone-telephonyd: IMS registration from {}", deps.ims_status);
    if (modem == "modemmanager" && !deps.sim_phonebook.empty())
        std::println("phone-telephonyd: the SIM's phone book from {}", deps.sim_phonebook);
    if (modem == "modemmanager" && backend->modem->uicc())
        std::println("phone-telephonyd: the SIM's logical channels through {}", deps.uicc_socket);
    if (modem == "modemmanager" && deps.modes) std::println("phone-telephonyd: the modem's modes from the board: {}", tel::mm::modes_text(*deps.modes));
    if (modem == "modemmanager" && !restart.empty()) std::println("phone-telephonyd: a modem held offline restarted through {}", restart);
    if (modem == "android-radio") std::println("phone-telephonyd: the radio HAL through {}", deps.radio_socket);
    std::fflush(stdout);
#ifdef TEL_SYSTEMD
    tel::reset_restarts_when_steady(loop);
    tel::pet_watchdog(loop);
#endif
    loop.run();
    return backend->failed && backend->failed() ? 1 : 0;
}
