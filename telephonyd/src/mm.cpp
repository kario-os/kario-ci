#include "mm.hpp"

#include <algorithm>
#include <cctype>
#include <cerrno>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <format>
#include <fstream>
#include <memory>
#include <print>
#include <sstream>
#include <utility>

#include <signal.h>

#include "ims.hpp"
#include "json.hpp"
#include "mm_state.hpp"
#include "run.hpp"

namespace tel {

using namespace std::chrono_literals;

namespace {

constexpr const char* kService = "org.freedesktop.ModemManager1";
constexpr const char* kRoot = "/org/freedesktop/ModemManager1";
constexpr const char* kModem = "org.freedesktop.ModemManager1.Modem";
constexpr const char* k3gpp = "org.freedesktop.ModemManager1.Modem.Modem3gpp";
constexpr const char* kUssd = "org.freedesktop.ModemManager1.Modem.Modem3gpp.Ussd";
constexpr const char* kVoice = "org.freedesktop.ModemManager1.Modem.Voice";
constexpr const char* kMessaging = "org.freedesktop.ModemManager1.Modem.Messaging";
constexpr const char* kCellBroadcast = "org.freedesktop.ModemManager1.Modem.CellBroadcast";
constexpr const char* kCall = "org.freedesktop.ModemManager1.Call";
constexpr const char* kSms = "org.freedesktop.ModemManager1.Sms";
constexpr const char* kCbm = "org.freedesktop.ModemManager1.Cbm";
constexpr const char* kSim = "org.freedesktop.ModemManager1.Sim";
constexpr const char* kTime = "org.freedesktop.ModemManager1.Modem.Time";
constexpr const char* kSimple = "org.freedesktop.ModemManager1.Modem.Simple";
constexpr const char* kBearer = "org.freedesktop.ModemManager1.Bearer";
constexpr const char* kProps = "org.freedesktop.DBus.Properties";
constexpr const char* kObjects = "org.freedesktop.DBus.ObjectManager";

// Network operations ModemManager only answers once the network has (sending
// an SMS waits for the SMSC's acknowledgement).
constexpr std::uint64_t kNetworkTimeout = 120'000'000;
// Answering is the modem's alone: one that has not answered by then has
// left the caller ringing, and the user looking at a call that never comes.
constexpr std::uint64_t kAnswerTimeout = 30'000'000;
// How long a call's end waits for the reply to its Start or Accept, which
// ModemManager sends after it ends the call that failed.
constexpr auto kReplyGrace = 2s;
// The IMS registration program (qmicli answers in well under a second),
// and how often it is asked while IMS is registering.
constexpr auto kImsTimeout = 10s;
constexpr std::chrono::milliseconds kImsRetryFirst = 5s, kImsRetryMax = 5min;
// The phone book program reads a record a request: a full card of 250 is
// that many, inside the Shell's two minutes for phonebook.read. Its
// output: two cards' worth of 250-byte records as hex, and their numbers.
constexpr auto kBookTimeout = 100s;
constexpr size_t kBookOutput = 256 * 1024;
// A received message ModemManager could not give: asked again after 1, 2,
// 4 and 8 s. It stays on the modem whatever happens, and comes again when
// ModemManager lists the modem's storage (it or telephonyd restarts, the
// modem is enabled again).
constexpr auto kSmsRetryFirst = 1s;
constexpr int kSmsTries = 5;
// A modem off the network is asked for the networks within reach at most
// this often while it stays off.
constexpr auto kCellEvery = 10min;
// A Modem.Enable, Simple.Connect or Delete that failed (the modem busy, the
// network refusing the connection for now) is asked again after
// kRetryFirst, then twice as long each time up to kRetryMax: on a phone
// lying still nothing else comes to ask again.
constexpr std::chrono::milliseconds kRetryFirst = 5s, kRetryMax = 10min;
// What ModemManager answers a Delete of a message or cell broadcast it does
// not have (deleted already, or dropped with its list).
constexpr const char* kNotFound = "org.freedesktop.ModemManager1.Error.Core.NotFound";
// What ModemManager answers a request the modem has no way to do (a power
// state its plugin cannot set) and one polkit does not let telephonyd make.
constexpr const char* kUnsupported = "org.freedesktop.ModemManager1.Error.Core.Unsupported";
constexpr const char* kUnauthorized = "org.freedesktop.ModemManager1.Error.Core.Unauthorized";
// And one the modem's state does not allow: 1.24 without Kario's patch
// 0028 does not power up a modem whose SIM is locked.
constexpr const char* kWrongState = "org.freedesktop.ModemManager1.Error.Core.WrongState";
// And an Enable the modem refuses for now: a QMI modem's power-up refused
// (Internal, InvalidTransition; mm-broadband-modem-qmi.c), which a modem
// held offline answers until its processor restarts.
constexpr const char* kRetry = "org.freedesktop.ModemManager1.Error.Core.Retry";
// That many such refusals in a row ask for the modem's restart (mm.hpp),
// again kRestartFirst after the last ask at the soonest, then twice as
// long each time up to kRestartMax, until a modem is enabled.
constexpr int kOfflineRefusals = 3;
constexpr std::chrono::milliseconds kRestartFirst = 10min, kRestartMax = 2h;
// The modem re-registers for IMS lost (mm.hpp) at most this often; one
// held back (a call up) is looked at again this often, or after the wait
// when that is shorter.
constexpr auto kReregisterEvery = 10min;
constexpr auto kReregisterAgain = 15s;
constexpr auto kReregisterHold = 1min;
// A message waiting to be sent goes within this of its coming, inside
// phone-smsd's three minutes (it fails one sending longer, main.go's
// sweep), or fails; a Send with less than kSendLeast left fails unasked.
constexpr auto kSendWithin = 150s;
constexpr auto kSendLeast = 20s;

// The wait before the next try after another failure.
std::chrono::milliseconds retry_wait(std::chrono::milliseconds& last, std::chrono::milliseconds first = kRetryFirst,
                                     std::chrono::milliseconds max = kRetryMax) {
    last = last.count() ? std::min(last * 2, max) : first;
    return last;
}

void warn(std::string_view what) {
    std::println(stderr, "phone-telephonyd: {}", what);
}

std::string err_text(const sd_bus_error* e) {
    if (!e) return "malformed reply";
    if (e->message && *e->message) return e->message;
    return e->name ? e->name : "error";
}

// The object is no longer on the bus.
bool unexported(const sd_bus_error* e) {
    return e && e->name &&
           (std::string_view(e->name) == SD_BUS_ERROR_UNKNOWN_OBJECT || std::string_view(e->name) == SD_BUS_ERROR_UNKNOWN_METHOD);
}

// Asked again, the request gets the same answer: the modem cannot do it,
// or telephonyd may not ask (polkit, the bus's policy).
bool lasting(const sd_bus_error* e) {
    if (!e || !e->name) return false;
    std::string_view n = e->name;
    return n == kUnsupported || n == kUnauthorized || n == SD_BUS_ERROR_ACCESS_DENIED;
}

// A modem ModemManager never enables, failed (for want of a SIM) or with
// its SIM locked: it places emergency calls as it is, once its radio is on.
bool never_enabled(long long state) {
    return state == mm::ModemFailed || state == mm::ModemLocked;
}

// A call's progress for the journal, without the number.
void say(const Call& c) {
    std::println("phone-telephonyd: call {} {}: {}{}", c.id, c.dir, c.state, c.reason.empty() ? "" : " (" + c.reason + ")");
    std::fflush(stdout);
}

std::vector<std::string> take_strv(char** v) {
    std::vector<std::string> out;
    for (char** p = v; p && *p; ++p) {
        out.emplace_back(*p);
        std::free(*p);
    }
    std::free(v);
    return out;
}

int read_value(sd_bus_message* m, const char* sig, MmModem::Prop& out) {
    std::string_view s = sig;
    int r;
    if (s == "s" || s == "o") {
        const char* v = nullptr;
        if ((r = sd_bus_message_read_basic(m, s[0], &v)) > 0) out = std::string(v);
        return r;
    }
    if (s == "b") {
        int v = 0;
        if ((r = sd_bus_message_read_basic(m, 'b', &v)) > 0) out = static_cast<long long>(v != 0);
        return r;
    }
    if (s == "i") {
        std::int32_t v = 0;
        if ((r = sd_bus_message_read_basic(m, 'i', &v)) > 0) out = static_cast<long long>(v);
        return r;
    }
    if (s == "u") {
        std::uint32_t v = 0;
        if ((r = sd_bus_message_read_basic(m, 'u', &v)) > 0) out = static_cast<long long>(v);
        return r;
    }
    if (s == "y") {
        std::uint8_t v = 0;
        if ((r = sd_bus_message_read_basic(m, 'y', &v)) > 0) out = static_cast<long long>(v);
        return r;
    }
    if (s == "as" || s == "ao") {
        char** v = nullptr;
        if ((r = sd_bus_message_read_strv(m, &v)) < 0) return r;
        out = take_strv(v);
        return 1;
    }
    if (s == "a{uu}") {
        MmModem::Pairs pairs;
        if ((r = sd_bus_message_enter_container(m, 'a', "{uu}")) < 0) return r;
        std::uint32_t k = 0, v = 0;
        while ((r = sd_bus_message_read(m, "{uu}", &k, &v)) > 0) pairs.emplace_back(k, v);
        if (r < 0 || (r = sd_bus_message_exit_container(m)) < 0) return r;
        out = std::move(pairs);
        return 1;
    }
    if (s == "a{sv}") {
        mm::Dict dict;
        if ((r = sd_bus_message_enter_container(m, 'a', "{sv}")) < 0) return r;
        while ((r = sd_bus_message_enter_container(m, 'e', "sv")) > 0) {
            const char* key = nullptr;
            const char* vsig = nullptr;
            MmModem::Prop v;
            if ((r = sd_bus_message_read_basic(m, 's', &key)) < 0 || (r = sd_bus_message_peek_type(m, nullptr, &vsig)) < 0 ||
                (r = sd_bus_message_enter_container(m, 'v', vsig)) < 0 || (r = read_value(m, vsig, v)) < 0 ||
                (r = sd_bus_message_exit_container(m)) < 0 || (r = sd_bus_message_exit_container(m)) < 0)
                return r;
            if (auto* n = std::get_if<long long>(&v)) dict[key] = *n;
            else if (auto* t = std::get_if<std::string>(&v)) dict[key] = *t;
        }
        if (r < 0 || (r = sd_bus_message_exit_container(m)) < 0) return r;
        out = std::move(dict);
        return 1;
    }
    if (s == "ay") {
        const void* bytes = nullptr;
        size_t n = 0;
        if ((r = sd_bus_message_read_array(m, 'y', &bytes, &n)) < 0) return r;
        std::string hex;
        for (size_t i = 0; i < n; ++i) hex += std::format("{:02x}", static_cast<const unsigned char*>(bytes)[i]);
        out = std::move(hex);
        return 1;
    }
    if (s == "(ub)") {
        std::uint32_t q = 0;
        int recent = 0;
        if ((r = sd_bus_message_read(m, "(ub)", &q, &recent)) > 0) out = static_cast<long long>(q);
        return r;
    }
    if (s == "(uu)") {
        std::uint32_t a = 0, b = 0;
        if ((r = sd_bus_message_read(m, "(uu)", &a, &b)) > 0) out = MmModem::Pairs{{a, b}};
        return r;
    }
    if (s == "a(su)") {
        MmModem::Ints ports;
        if ((r = sd_bus_message_enter_container(m, 'a', "(su)")) < 0) return r;
        const char* name = nullptr;
        std::uint32_t type = 0;
        while ((r = sd_bus_message_read(m, "(su)", &name, &type)) > 0) ports[name] = type;
        if (r < 0 || (r = sd_bus_message_exit_container(m)) < 0) return r;
        out = std::move(ports);
        return 1;
    }
    return sd_bus_message_skip(m, sig);
}

int read_props(sd_bus_message* m, MmModem::Props& out) {
    int r = sd_bus_message_enter_container(m, 'a', "{sv}");
    if (r < 0) return r;
    while ((r = sd_bus_message_enter_container(m, 'e', "sv")) > 0) {
        const char* key = nullptr;
        const char* sig = nullptr;
        MmModem::Prop v;
        if ((r = sd_bus_message_read_basic(m, 's', &key)) < 0) return r;
        if ((r = sd_bus_message_peek_type(m, nullptr, &sig)) < 0) return r;
        if ((r = sd_bus_message_enter_container(m, 'v', sig)) < 0) return r;
        if ((r = read_value(m, sig, v)) < 0) return r;
        if ((r = sd_bus_message_exit_container(m)) < 0) return r;
        if ((r = sd_bus_message_exit_container(m)) < 0) return r;
        out[key] = std::move(v);
    }
    if (r < 0) return r;
    return sd_bus_message_exit_container(m);
}

// Modem.GetCellInfo's answer (aa{sv}): a dictionary a cell.
int read_cells(sd_bus_message* m, std::vector<mm::Dict>& out) {
    int r = sd_bus_message_enter_container(m, 'a', "a{sv}");
    if (r < 0) return r;
    while ((r = sd_bus_message_at_end(m, 0)) == 0) {
        MmModem::Prop v;
        if ((r = read_value(m, "a{sv}", v)) < 0) return r;
        if (auto* d = std::get_if<mm::Dict>(&v)) out.push_back(std::move(*d));
    }
    if (r < 0) return r;
    return sd_bus_message_exit_container(m);
}

int read_ifaces(sd_bus_message* m, MmModem::Ifaces& out) {
    int r = sd_bus_message_enter_container(m, 'a', "{sa{sv}}");
    if (r < 0) return r;
    while ((r = sd_bus_message_enter_container(m, 'e', "sa{sv}")) > 0) {
        const char* iface = nullptr;
        if ((r = sd_bus_message_read_basic(m, 's', &iface)) < 0) return r;
        if ((r = read_props(m, out[iface])) < 0) return r;
        if ((r = sd_bus_message_exit_container(m)) < 0) return r;
    }
    if (r < 0) return r;
    return sd_bus_message_exit_container(m);
}

long long num(const MmModem::Props& p, const char* key, long long def = 0) {
    auto it = p.find(key);
    const long long* v = it == p.end() ? nullptr : std::get_if<long long>(&it->second);
    return v ? *v : def;
}

const std::string* text(const MmModem::Props& p, const char* key) {
    auto it = p.find(key);
    return it == p.end() ? nullptr : std::get_if<std::string>(&it->second);
}

const std::vector<std::string>* list(const MmModem::Props& p, const char* key) {
    auto it = p.find(key);
    return it == p.end() ? nullptr : std::get_if<std::vector<std::string>>(&it->second);
}

int on_reply(sd_bus_message* m, void* data, sd_bus_error*) {
    auto& done = *static_cast<MmModem::Reply*>(data);
    if (done) done(m, sd_bus_message_get_error(m));
    return 0;
}

MmModem::Args object_arg(std::string path) {
    return [path = std::move(path)](sd_bus_message* m) { return sd_bus_message_append(m, "o", path.c_str()); };
}

MmModem::Args iface_arg(const char* iface) {
    return [iface](sd_bus_message* m) { return sd_bus_message_append(m, "s", iface); };
}

}  // namespace

template <void (MmModem::*F)(sd_bus_message*)>
int MmModem::on_signal(sd_bus_message* m, void* self, sd_bus_error*) {
    (static_cast<MmModem*>(self)->*F)(m);
    return 0;
}

MmModem::MmModem(Loop& loop, Events events, std::string ims_status, std::chrono::milliseconds modem_grace,
                 std::string sim_phonebook, std::string emergency_file, std::string uicc_socket, std::optional<mm::Modes> modes,
                 std::string modem_restart, std::chrono::milliseconds ims_down_wait)
    : loop_(loop), ev_(std::move(events)), modem_grace_(modem_grace), ims_program_(std::move(ims_status)),
      book_program_(std::move(sim_phonebook)), emergency_file_(std::move(emergency_file)),
      uicc_(loop, uicc_socket, [this] {
          if (ev_.uicc) ev_.uicc();
      }), uicc_dir_(loop, uicc_socket, {}), uicc_ecc_(loop, std::move(uicc_socket), {}), modes_(modes), modem_restart_(std::move(modem_restart)),
      ims_down_wait_(ims_down_wait) {}

MmModem::~MmModem() {
    if (!bus_) return;
    loop_.unwatch(sd_bus_get_fd(bus_));
    sd_bus_flush_close_unref(bus_);
}

Result MmModem::start() {
    int r = sd_bus_open_system(&bus_);
    if (r < 0) return std::unexpected(std::format("cannot connect to the system bus: {}", std::strerror(-r)));
    struct Match {
        const char* path;
        const char* iface;
        const char* member;
        sd_bus_message_handler_t handler;
    };
    const Match matches[] = {
        {kRoot, kObjects, "InterfacesAdded", on_signal<&MmModem::on_added>},
        {kRoot, kObjects, "InterfacesRemoved", on_signal<&MmModem::on_removed>},
        {nullptr, kProps, "PropertiesChanged", on_signal<&MmModem::on_props>},
        {nullptr, kVoice, "CallAdded", on_signal<&MmModem::on_call_added>},
        {nullptr, kVoice, "CallDeleted", on_signal<&MmModem::on_call_deleted>},
        {nullptr, kCall, "StateChanged", on_signal<&MmModem::on_call_state>},
        {nullptr, kMessaging, "Added", on_signal<&MmModem::on_sms_added>},
        {nullptr, kCellBroadcast, "Added", on_signal<&MmModem::on_cbm_added>},
        {nullptr, kTime, "NetworkTimeChanged", on_signal<&MmModem::on_network_time>},
    };
    r = sd_bus_add_match(bus_, nullptr,
                         "type='signal',sender='org.freedesktop.DBus',path='/org/freedesktop/DBus',"
                         "interface='org.freedesktop.DBus',member='NameOwnerChanged',arg0='org.freedesktop.ModemManager1'",
                         on_signal<&MmModem::on_owner>, this);
    for (const auto& mt : matches)
        if (r >= 0) r = sd_bus_match_signal(bus_, nullptr, kService, mt.path, mt.iface, mt.member, mt.handler, this);
    if (r < 0) return std::unexpected(std::format("cannot subscribe to ModemManager: {}", std::strerror(-r)));
    loop_.watch(sd_bus_get_fd(bus_), [this] { pump(); });
    tick();
    discover();
    // Subscribing was synchronous; whatever arrived meanwhile is already read.
    loop_.after(0ms, [this] { pump(); });
    return {};
}

void MmModem::invoke(const std::string& path, const char* iface, const char* member, const Args& args, Reply done,
                     std::uint64_t timeout_usec, const char* dest) {
    sd_bus_message* m = nullptr;
    sd_bus_slot* slot = nullptr;
    auto* pending = new Reply(std::move(done));
    int r = sd_bus_message_new_method_call(bus_, &m, dest ? dest : kService, path.c_str(), iface, member);
    if (r >= 0 && args) r = args(m);
    if (r >= 0) r = sd_bus_call_async(bus_, &slot, m, on_reply, pending, timeout_usec);
    sd_bus_message_unref(m);
    if (r < 0) {
        warn(std::format("{}.{} on {}: {}", iface, member, path, std::strerror(-r)));
        Reply cb = std::move(*pending);
        delete pending;
        sd_bus_error e{};
        e.name = SD_BUS_ERROR_FAILED;
        e.message = "the request could not be sent";
        if (cb) cb(nullptr, &e);
        return;
    }
    sd_bus_slot_set_destroy_callback(slot, [](void* p) { delete static_cast<Reply*>(p); });
    sd_bus_slot_set_floating(slot, 1);
    sd_bus_slot_unref(slot);
}

MmModem::Reply MmModem::logged(std::string what) {
    return [what = std::move(what)](sd_bus_message*, const sd_bus_error* e) {
        if (e) warn(std::format("{}: {}", what, err_text(e)));
    };
}

void MmModem::pump() {
    if (failed_) return;
    int r;
    while ((r = sd_bus_process(bus_, nullptr)) > 0) {}
    if (r < 0) fail(std::format("system bus: {}", std::strerror(-r)));
}

// sd-bus's own timeouts (a request ModemManager never answers) need the clock
// to be looked at even when nothing arrives.
void MmModem::tick() {
    loop_.after(1s, [this] {
        pump();
        if (!failed_) tick();
    });
}

void MmModem::fail(const std::string& why) {
    failed_ = true;
    warn(why);
    loop_.stop();
}

void MmModem::discover() {
    invoke(kRoot, kObjects, "GetManagedObjects", {}, [this](sd_bus_message* m, const sd_bus_error* e) {
        if (modem_) return;
        if (e) {
            if (!warned_absent_) warn(std::format("ModemManager is not available ({}); waiting for it", err_text(e)));
            warned_absent_ = true;
            mm_running_ = false;
            publish();
            return;
        }
        mm_running_ = true;
        int r = sd_bus_message_enter_container(m, 'a', "{oa{sa{sv}}}");
        while (r >= 0 && (r = sd_bus_message_enter_container(m, 'e', "oa{sa{sv}}")) > 0) {
            const char* path = nullptr;
            Ifaces ifaces;
            if ((r = sd_bus_message_read_basic(m, 'o', &path)) < 0 || (r = read_ifaces(m, ifaces)) < 0) break;
            r = sd_bus_message_exit_container(m);
            if (!modem_ && ifaces.contains(kModem)) adopt(path, ifaces);
        }
        if (r < 0) warn(std::format("reading ModemManager's modems: {}", std::strerror(-r)));
        if (!modem_ && !lost_) std::println("phone-telephonyd: ModemManager has no modem yet");
        publish();
    });
}

void MmModem::adopt(const std::string& path, const Ifaces& ifaces) {
    modem_ = Device{.path = path};
    warned_absent_ = false;
    card_out_ = false;
    if (lost_)
        std::println("phone-telephonyd: modem {} in place of {}, which {} {} s ago", path, lost_->path, lost_->why,
                     std::chrono::duration_cast<std::chrono::seconds>(loop_.now() - lost_->at).count());
    else
        std::println("phone-telephonyd: modem {}", path);
    std::fflush(stdout);
    for (const auto& [iface, props] : ifaces) apply(iface, props, true);
    if (ifaces.contains(kTime)) fetch_network_time();
    publish();
    fetch_sim();
    if (sos_wait_) {
        sos_wait_ = 0;
        std::println("phone-telephonyd: call {}: modem {} after {:.1f} s", sos_, path,
                     std::chrono::duration<double>(loop_.now() - sos_since_).count());
        std::fflush(stdout);
        if (!modem_->voice) fail_call(sos_, "the modem cannot place calls (no Voice interface in ModemManager)", false);
    }
    follow_radio();
}

void MmModem::apply(const std::string& iface, const Props& p, bool initial) {
    Device& d = *modem_;
    if (iface == kModem) {
        d.state = num(p, "State", d.state);
        if (d.state < mm::ModemEnabled) {
            terse_ = false;
            d.modes_asked = false;
        }
        if (auto it = p.find("CurrentModes"); it != p.end())
            if (auto* m = std::get_if<Pairs>(&it->second); m && m->size() == 1)
                d.modes = mm::Modes{static_cast<std::uint32_t>(m->front().first), static_cast<std::uint32_t>(m->front().second)};
        d.quality = num(p, "SignalQuality", d.quality);
        d.access = num(p, "AccessTechnologies", d.access);
        if (auto* own = list(p, "OwnNumbers")) d.own = *own;
        d.lock = num(p, "UnlockRequired", d.lock);
        d.failed_reason = num(p, "StateFailedReason", d.failed_reason);
        if (auto it = p.find("UnlockRetries"); it != p.end())
            if (auto* r = std::get_if<Pairs>(&it->second)) d.retries = *r;
        if (auto* sim = text(p, "Sim"); sim && *sim != d.sim) {
            d.sim_left = !initial && *sim == "/" && !d.sim.empty() && d.sim != "/" && d.state != mm::ModemFailed;
            if (d.sim_left) uicc_gone();
            d.sim = *sim;
            d.sim_mcc.clear();
            d.sim_mnc.clear();
            d.spn.clear();
            d.gid1.clear();
            d.sim_asked = d.sim_read = d.ecc_asked = false;
            d.sim_ecc.clear();
            ++ecc_gen_;
            uicc_ecc_.drop();
            plan_.reset();
        }
        if (auto* imei = text(p, "EquipmentIdentifier")) d.imei = *imei;
        d.power_said = num(p, "PowerState", d.power_said);
        d.power = num(p, "PowerState", d.power);
        if (auto it = p.find("Ports"); it != p.end())
            if (auto* ports = std::get_if<Ints>(&it->second)) d.ports = *ports;
        if (auto* bearers = list(p, "Bearers")) {
            std::erase_if(d.bearers, [&](const auto& b) { return std::ranges::find(*bearers, b.first) == bearers->end(); });
            for (const auto& b : *bearers)
                if (!d.bearers.contains(b)) {
                    d.bearers[b] = {};
                    fetch_bearer(b);
                }
        }
    } else if (iface == k3gpp) {
        long long reg = d.reg;
        d.reg = num(p, "RegistrationState", d.reg);
        if (d.reg != reg) d.connect_failed = false;
        if (mm::registered(reg) && !mm::registered(d.reg)) d.off_network = loop_.now();
        d.facility_locks = num(p, "EnabledFacilityLocks", d.facility_locks);
        if (auto* op = text(p, "OperatorName")) d.op = *op;
        if (auto* code = text(p, "OperatorCode")) {
            d.net_mcc = code->size() >= 5 ? code->substr(0, 3) : "";
            d.net_mnc = code->size() >= 5 ? code->substr(3) : "";
        }
        if (auto it = p.find("InitialEpsBearerSettings"); it != p.end())
            if (auto* s = std::get_if<mm::Dict>(&it->second)) d.eps = *s;
        if (auto* b = text(p, "InitialEpsBearer"); b && *b != d.eps_bearer) {
            d.eps_bearer = *b;
            d.eps_props.reset();
            fetch_eps_bearer();
        }
    } else if (iface == kTime) {
        if (auto it = p.find("NetworkTimezone"); it != p.end()) {
            if (auto* tz = std::get_if<mm::Dict>(&it->second); tz && tz->contains("offset")) {
                Nitz n = d.nitz.value_or(Nitz{});
                n.offset = static_cast<int>(mm::dict_num(*tz, "offset"));
                n.dst = static_cast<int>(mm::dict_num(*tz, "dst-offset"));
                d.nitz = n;
            }
        }
    } else if (iface == kVoice) {
        d.voice = true;
        if (auto* calls = list(p, "Calls"); calls && initial)
            for (const auto& c : *calls) fetch_call(c);
    } else if (iface == kMessaging) {
        d.messaging = true;
        if (long long s = num(p, "DefaultStorage", 0); s > 0 && s != d.sms_storage) {
            d.sms_storage = s;
            std::println("phone-telephonyd: sms: ModemManager's default storage: {}", mm::sms_storage(s));
            std::fflush(stdout);
        }
        if (auto* messages = list(p, "Messages"); messages && initial)
            for (const auto& s : *messages) fetch_sms(s);
    } else if (iface == kCellBroadcast) {
        d.cell_broadcast = true;
        if (initial) {
            set_cb_channels();
            if (auto* cbms = list(p, "CellBroadcasts"))
                for (const auto& c : *cbms) fetch_cbm(c);
        }
    } else if (iface == kUssd) {
        d.ussd = true;
        d.ussd_state = num(p, "State", d.ussd_state);
        if (!initial) ussd_changed(p);
    }
}

void MmModem::drop_calls(const std::string& why, const std::string& keep) {
    std::vector<std::string> ids;
    for (const auto& [id, _] : calls_)
        if (id != keep) ids.push_back(id);
    for (const auto& id : ids) {
        const Call& c = calls_[id].call;
        end(id, c.dir == "in" && !c.connected ? "missed" : "dropped", false);
    }
    if (!ids.empty()) warn(std::format("{} call(s) dropped: {}", ids.size(), why));
}

void MmModem::drop_modem(const std::string& why) {
    if (!modem_) return;
    uicc_gone();
    if (modem_grace_ <= 0ms) {
        warn(std::format("modem {} {}", modem_->path, why));
        last_sim_.clear();
    } else {
        if (!lost_) {
            held_ = live_status();
            int gen = ++hold_gen_;
            loop_.after(modem_grace_, [this, gen] {
                if (gen == hold_gen_) give_up_hold();
            });
        }
        lost_ = Lost{.path = modem_->path, .why = why, .at = loop_.now()};
    }
    ussd_ended();
    mms_answer(std::unexpected(std::format("the modem {}", why)));
    card_out_ = modem_->sim_left;
    modem_.reset();
    terse_ = false;
    plan_.reset();
    drop_calls(why, sos_);
    if (!sos_.empty()) wait_for_modem();
    follow_waits();
    receiving_.clear();
    delivered_.clear();
    sms_tries_.clear();
    cbm_waits_.clear();
    unacked_sms_.clear();
    unacked_cbm_.clear();
    cbm_receiving_.clear();
    cbm_seen_.clear();
    deleting_.clear();
    reports_.clear();
    for (auto& o : std::exchange(outbox_, {})) sms_out(std::move(o.sms), std::format("the modem {}", why));
    publish();
}

bool MmModem::settled() const {
    if (!modem_) return false;
    if (modem_->sim_left) return true;
    long long st = modem_->state;
    if (st == mm::ModemFailed || st == mm::ModemLocked || st >= mm::ModemEnabled) return true;
    return st == mm::ModemDisabled && (!radio_ || modem_->gave_up);
}

bool MmModem::sim_absent() const {
    return modem_ && (modem_->sim_left || mm::sim_state(modem_->state, modem_->lock, modem_->failed_reason) == "absent");
}

std::string_view MmModem::refusal() const {
    if (!modem_) return {};
    if (modem_->state == mm::ModemFailed) return "the modem failed";
    return mm::off_network(modem_->state, modem_->reg, modem_->disabling);
}

bool MmModem::out_of_reach() const {
    if (!modem_) return false;
    if (never_enabled(modem_->state)) return modem_->no_cells;
    return refusal() == kNoNetwork;
}

bool MmModem::on_network() const {
    return modem_ && !modem_->sim_left && mm::on_network(modem_->state, modem_->reg, modem_->disabling);
}

void MmModem::end_hold() {
    lost_.reset();
    held_.reset();
    ++hold_gen_;
}

void MmModem::give_up_hold() {
    if (!lost_) return;
    if (!modem_) {
        warn(std::format("modem {} {} {} s ago and no other has come since", lost_->path, lost_->why,
                         std::chrono::duration_cast<std::chrono::seconds>(loop_.now() - lost_->at).count()));
        last_sim_.clear();
    }
    end_hold();
    publish();
}

void MmModem::wait_for_modem() {
    if (sos_wait_) return;
    sos_wait_ = ++sos_gen_;
    sos_since_ = loop_.now();
    std::println("phone-telephonyd: call {}: no modem, waiting for one ({} s at most)", sos_,
                 std::chrono::duration_cast<std::chrono::seconds>(modem_grace_).count());
    std::fflush(stdout);
    loop_.after(modem_grace_, [this, gen = sos_wait_, id = sos_] {
        if (gen != sos_wait_) return;
        sos_wait_ = 0;
        if (sos_ == id)
            fail_call(id, std::format("no modem came within {} s", std::chrono::duration_cast<std::chrono::seconds>(modem_grace_).count()),
                      false);
    });
}

void MmModem::follow_radio() {
    if (!modem_) return;
    maybe_attach();
    if (modem_->reregistering) follow_reregister();
    else if (radio_) maybe_enable();
    else power_down();
    maybe_connect();
    maybe_mms();
    maybe_place_sos();
    follow_waits();
}

// A modem failed for want of a SIM, or with its SIM locked, is never
// enabled: ModemManager places emergency calls on it as it is, once its
// radio is on (CreateCall does not look, and one in low power cannot place
// them; Kario's ModemManager powers a locked one up, patch 0028). Left in
// low power, its power-on refused, it is asked for on again unless a
// request or its retry (radio_refused) waits. One being disabled would end
// the call: it waits to be enabled again, or for the next modem when its
// card left. A call left connected beside it is held first.
void MmModem::maybe_place_sos() {
    if (sos_.empty() || !modem_ || !modem_->voice || modem_->sim_left) return;
    Device& d = *modem_;
    if (never_enabled(d.state) && (d.powering || d.power == mm::PowerLow)) {
        if (radio_ && !d.powering && !d.radio_failed) set_power(mm::PowerOn);
        return;
    }
    if (!((d.state >= mm::ModemEnabled && !d.disabling) || never_enabled(d.state))) return;
    if (!room_for_sos()) return;
    std::string id = std::exchange(sos_, {});
    follow_waits();
    if (std::ranges::any_of(standing(), [](const Call& c) { return c.state == "active"; })) hold_and_place(id);
    else place(id);
}

std::string_view MmModem::sos_waits() const {
    if (no_modem()) return kWaitModem;
    const Device& d = *modem_;
    bool off = d.state == mm::ModemDisabled || d.state == mm::ModemDisabling || d.state == mm::ModemEnabling;
    return !radio_ || off || d.disabling || d.enabling || d.powering || d.power == mm::PowerLow ? kWaitRadio : "";
}

void MmModem::follow_waits() {
    std::vector<Call> changed;
    for (auto& [id, t] : calls_) {
        std::string_view waits = id == sos_ ? sos_waits() : "";
        if (t.call.waiting == waits) continue;
        t.call.waiting = waits;
        changed.push_back(t.call);
    }
    for (const auto& c : changed) emit(c);
}

bool MmModem::room_for_sos() {
    std::vector<Call> others;
    for (const auto& [id, t] : calls_)
        if (id != sos_) others.push_back(t.call);
    bool left = false;
    for (const auto& id : make_room(others).value_or(std::vector<std::string>{})) {
        Tracked* t = find(id);
        if (t && !t->hung_up) {
            std::println("phone-telephonyd: call {}: hanging up ({}) for emergency call {}", id, t->call.state, sos_);
            std::fflush(stdout);
            hang_up(*t);
        }
        if (find(id)) left = true;
    }
    return !left;
}

// ModemManager 1.24's Disable leaves a QMI modem on the network
// (mm_iface_modem_disable): the low power after it detaches it, and the
// Enable after that (powering it up) attaches it anew.
void MmModem::follow_reregister() {
    Device& d = *modem_;
    if (d.disabling || d.powering) return;
    if (sos_.empty() && !(d.state == mm::ModemDisabled && d.power == mm::PowerLow)) return power_down();
    d.reregistering = false;
    d.reregistered = loop_.now();
    std::println("phone-telephonyd: re-registering: the radio on again{}", sos_.empty() ? "" : " for emergency call " + sos_);
    std::fflush(stdout);
    if (d.power == mm::PowerLow) set_power(mm::PowerOn);
    else maybe_enable();
}

// Airplane mode: disabled (calls and bearers end with it), then in low
// power, which takes the radio off the air. A modem failed for want of a
// SIM, or with its SIM locked, cannot be disabled but goes to low power all
// the same: ModemManager (1.24, handle_set_power_state_auth_ready) takes
// low in any state, and on in the disabled and failed ones (and the locked
// one with Kario's patch 0028).
void MmModem::power_down() {
    Device& d = *modem_;
    if (d.disabling || d.enabling || d.radio_failed || d.sim_left || d.state == mm::ModemDisabling || d.state == mm::ModemEnabling)
        return;
    if (d.state >= mm::ModemEnabled) {
        d.disabling = true;
        std::string path = d.path;
        invoke(path, kModem, "Enable", [](sd_bus_message* m) { return sd_bus_message_append(m, "b", 0); },
               [this, path](sd_bus_message*, const sd_bus_error* e) {
                   if (!modem_ || modem_->path != path) return;
                   modem_->disabling = false;
                   publish();
                   if (e) radio_refused(std::format("cannot disable the modem: {}", err_text(e)), false);
                   else modem_->radio_wait = {};
                   follow_radio();
               }, kNetworkTimeout);
        return;
    }
    if (d.power != mm::PowerLow) set_power(mm::PowerLow);
}

void MmModem::set_power(long long to) {
    modem_->power = to;
    ++modem_->powering;
    std::string path = modem_->path;
    invoke(path, kModem, "SetPowerState", [to](sd_bus_message* m) { return sd_bus_message_append(m, "u", static_cast<std::uint32_t>(to)); },
           [this, path, to](sd_bus_message*, const sd_bus_error* e) {
               if (!modem_ || modem_->path != path) return;
               --modem_->powering;
               if (e) {
                   // Another SetPowerState waiting keeps what it asked for.
                   if (!modem_->powering) modem_->power = modem_->power_said;
                   radio_refused(std::format("powering the radio {}: {}", to == mm::PowerOn ? "up" : "down", err_text(e)), to == mm::PowerOn);
                   // The emergency call waiting on a modem never enabled
                   // waits for the retry, unless that would only get this
                   // answer again: a ModemManager without Kario's patch
                   // 0028 refuses a locked one for its state. The modem
                   // failed it, though a locked one is on no network.
                   bool lasts = lasting(e) || (modem_->state == mm::ModemLocked && e->name && std::string_view(e->name) == kWrongState);
                   if (to == mm::PowerOn && lasts && never_enabled(modem_->state) && !sos_.empty())
                       fail_call(sos_, std::format("the modem did not turn on for the call: {}", err_text(e)), false, kCauseModem);
               } else {
                   modem_->radio_wait = {};
               }
               follow_radio();
           }, kNetworkTimeout);
}

// A modem left in low power with the radio on is asked for on again where
// ModemManager takes it (disabled, failed: a failed modem has no Enable
// to power it up); the rest goes as follow_radio has it, which asks for a
// locked one (on only with patch 0028) for an emergency call alone.
void MmModem::radio_refused(const std::string& what, bool on) {
    if (modem_->reregistering) {
        modem_->reregistering = false;
        return warn(what + "; the re-registration given up");
    }
    if (on != radio_) return warn(what);
    modem_->radio_failed = true;
    auto wait = retry_wait(modem_->radio_wait);
    warn(std::format("{}; trying again in {} s", what, wait / 1s));
    loop_.after(wait, [this, path = modem_->path, gen = ++modem_->radio_gen] {
        if (!modem_ || modem_->path != path || modem_->radio_gen != gen || !modem_->radio_failed) return;
        modem_->radio_failed = false;
        if (radio_ && modem_->power == mm::PowerLow && !modem_->sim_left && !modem_->enabling &&
            (modem_->state == mm::ModemDisabled || modem_->state == mm::ModemFailed))
            set_power(mm::PowerOn);
        else
            follow_radio();
    });
}

std::string MmModem::roaming() const {
    if (!on_network()) return "";
    return roaming_kind(mm::roaming(modem_->reg), modem_->sim_mcc, modem_->net_mcc);
}

namespace {

// mms.connect holds the MMS bearer this long: phone-smsd's longest
// exchange (two minutes) and some.
constexpr auto kMmsHold = 180s;

// The APN's link: its name, IP type and authentication, in an open a{sv}.
int open_link(sd_bus_message* m, const Apn& a) {
    int r = sd_bus_message_open_container(m, 'a', "{sv}");
    if (r >= 0) r = sd_bus_message_append(m, "{sv}", "apn", "s", a.apn.c_str());
    if (r >= 0 && !a.apn.empty()) r = sd_bus_message_append(m, "{sv}", "ip-type", "u", mm::ip_family(a.ip_type));
    if (r >= 0 && a.auth != "none") {
        r = sd_bus_message_append(m, "{sv}", "allowed-auth", "u", mm::allowed_auth(a.auth));
        if (r >= 0) r = sd_bus_message_append(m, "{sv}", "user", "s", a.user.c_str());
        if (r >= 0) r = sd_bus_message_append(m, "{sv}", "password", "s", a.password.c_str());
    }
    return r;
}

// Simple.Connect's properties for the internet or the MMS bearer.
// allow-roaming is what telephonyd decided: ModemManager then drops the
// bearer itself when the phone roams where it may not.
int connect_args(sd_bus_message* m, const Apn& a, mm::BearerApnType type, bool allow_roaming) {
    int r = open_link(m, a);
    if (r >= 0) r = sd_bus_message_append(m, "{sv}", "apn-type", "u", static_cast<std::uint32_t>(type));
    if (r >= 0) r = sd_bus_message_append(m, "{sv}", "allow-roaming", "b", allow_roaming ? 1 : 0);
    if (r >= 0) r = sd_bus_message_close_container(m);
    return r;
}

// SetInitialEpsBearerSettings takes the 3GPP properties alone.
int eps_args(sd_bus_message* m, const Apn& a) {
    int r = open_link(m, a);
    if (r >= 0) r = sd_bus_message_close_container(m);
    return r;
}

}  // namespace

mm::BearerRole MmModem::role(const std::string& path, const Device::Bearer& b) const {
    if (path == modem_->own_bearer) return mm::BearerRole::Data;
    if (path == modem_->mms_bearer) return mm::BearerRole::Mms;
    return mm::bearer_role(b.props, b.type, plan_ ? *plan_ : ApnPlan{});
}

bool MmModem::current(const std::string& path, const Device::Bearer& b) const {
    if (!plan_) return false;
    if (path == modem_->own_bearer) return modem_->own_apn.same_link(plan_->internet);
    return mm::bearer_matches(b.props, plan_->internet);
}

void MmModem::disconnect(const std::string& bearer, bool Device::*busy, std::string what) {
    std::string path = modem_->path;
    (*modem_).*busy = true;
    invoke(path, kSimple, "Disconnect", object_arg(bearer), [this, path, bearer, busy, what](sd_bus_message*, const sd_bus_error* e) {
        if (!modem_ || modem_->path != path) return;
        (*modem_).*busy = false;
        if (e) {
            warn(std::format("{}: cannot disconnect: {}", what, err_text(e)));
            return;
        }
        // Its own signal may come later.
        if (auto it = modem_->bearers.find(bearer); it != modem_->bearers.end()) it->second.connected = false;
        publish();
        follow_radio();
    }, kNetworkTimeout);
}

// The bearer follows the data switch, the APN and roaming: connected with
// the APN the service chose once the network takes the phone, unless it
// roams where the roaming switches keep it down; a bearer up with another
// APN, or the same APN with another IP type (also the APN's roaming one
// as the phone starts or stops roaming, ApnList::plan) or authentication,
// goes first. Nothing connects before the SIM's identity (its APN) and the
// bearers already there are known: a restarted telephonyd would otherwise
// connect a second bearer, with the network's default APN. Only data
// bearers count and go: an IMS bearer up is VoLTE, not the data link.
void MmModem::maybe_connect() {
    Device& d = *modem_;
    std::string up, stale;
    bool unknown = false;
    for (const auto& [p, b] : d.bearers) {
        unknown = unknown || !b.known;
        if (!b.known || !b.connected || role(p, b) != mm::BearerRole::Data) continue;
        // Before the SIM is read (telephonyd started beside a bearer up)
        // the APN may be the network's default for want of the SIM's: the
        // bearer stays until the SIM's shows whether it is the right one.
        // A bearer that comes up before Simple.Connect answers is the one
        // it makes.
        if (plan_ && d.sim_read && !d.connecting && !current(p, b)) stale = stale.empty() ? p : stale;
        else up = up.empty() ? p : up;
    }
    std::string path = d.path, roam = roaming();
    bool allowed = data_ && radio_ && roaming_allowed(roam, data_roaming_, national_);
    if (!allowed || !stale.empty()) {
        std::string drop = stale.empty() ? up : stale;
        if (!drop.empty() && !d.disconnecting) disconnect(drop, &Device::disconnecting, "mobile data");
        return;
    }
    if (!plan_ || !d.sim_read || unknown || !up.empty() || d.connecting || d.connect_failed || d.attaching || !on_network()) return;
    d.connecting = true;
    Apn a = plan_->internet;
    // Connected at home, a bearer may roam only when every kind of roaming
    // may keep it: otherwise ModemManager drops it as the phone starts to
    // roam, before telephonyd sees the registration change.
    bool allow = !roam.empty() || (data_roaming_ && national_);
    invoke(path, kSimple, "Connect", [a, allow](sd_bus_message* m) { return connect_args(m, a, mm::ApnTypeDefault, allow); },
           [this, path, a](sd_bus_message* m, const sd_bus_error* e) {
               if (!modem_ || modem_->path != path) return;
               modem_->connecting = false;
               const char* bearer = nullptr;
               if (!e && sd_bus_message_read_basic(m, 'o', &bearer) > 0) {
                   modem_->own_bearer = bearer, modem_->own_apn = a;
                   publish();
                   follow_radio();
               }
               if (!e) {
                   modem_->connect_wait = {};
                   return;
               }
               modem_->connect_failed = true;
               auto wait = retry_wait(modem_->connect_wait);
               warn(std::format("mobile data: cannot connect: {}; trying again in {} s", err_text(e), wait / 1s));
               loop_.after(wait, [this, path, gen = ++modem_->connect_gen] {
                   if (!modem_ || modem_->path != path || modem_->connect_gen != gen || !modem_->connect_failed) return;
                   modem_->connect_failed = false;
                   follow_radio();
               });
           }, kNetworkTimeout);
}

// The plan's LTE attach APN goes to the modem unless it asks for it
// already or the network attached with it, and never during a call:
// ModemManager takes an enabled modem's radio down and up again to apply
// it (the phone attaches anew, the bearers drop), so it goes to a
// disabled modem before it is enabled where it can (attach_pending).
// Each APN is asked for once.
void MmModem::maybe_attach() {
    Device& d = *modem_;
    if (!plan_ || !plan_->attach || !d.eps || d.eps_reading || d.attaching || !radio_ || d.enabling || d.disabling ||
        d.state < mm::ModemDisabled || d.state == mm::ModemDisabling || d.state == mm::ModemEnabling || !calls_.empty() ||
        !sos_.empty())
        return;
    const Apn& a = *plan_->attach;
    if ((d.eps_asked && d.eps_asked->same_link(a)) || mm::eps_matches(*d.eps, a) || (d.eps_props && mm::eps_matches(*d.eps_props, a))) return;
    d.attaching = true;
    d.eps_asked = a;
    std::string path = d.path;
    invoke(path, k3gpp, "SetInitialEpsBearerSettings", [a](sd_bus_message* m) { return eps_args(m, a); },
           [this, path, a](sd_bus_message*, const sd_bus_error* e) {
               if (!modem_ || modem_->path != path) return;
               modem_->attaching = false;
               if (e) warn(std::format("the LTE attach APN {}: {}", a.apn, err_text(e)));
               else std::println("phone-telephonyd: LTE attach APN {}", a.apn);
               std::fflush(stdout);
               follow_radio();
           }, kNetworkTimeout);
}

std::string MmModem::mms_blocked() const {
    if (!plan_ || !plan_->mms) return "MMS goes over the data link";
    if (loop_.now() >= mms_until_) return "the MMS access point was let go";
    if (!radio_ || !data_) return "mobile data is off";
    if (!roaming_allowed(roaming(), data_roaming_, national_)) return "roaming where mobile data may not be up";
    if (!on_network()) return "not registered on the network";
    return "";
}

void MmModem::mms_answer(const std::expected<std::optional<DataLink>, std::string>& r) {
    for (auto& done : std::exchange(mms_waiting_, {})) done(r);
}

void MmModem::mms_connect(MmsReply done) {
    if (!modem_) return done(std::unexpected("no modem"));
    if (!plan_) return done(std::unexpected("the SIM's access points are not known yet"));
    if (!plan_->mms) return done(std::optional<DataLink>{});
    mms_until_ = loop_.now() + kMmsHold;
    loop_.after(kMmsHold, [this] {
        if (modem_) follow_radio();
    });
    if (std::string why = mms_blocked(); !why.empty()) return done(std::unexpected(why));
    mms_waiting_.push_back(std::move(done));
    maybe_mms();
}

void MmModem::mms_release() {
    mms_until_ = {};
    if (modem_) follow_radio();
}

// The MMS bearer is up while mms.connect holds it and the data link may
// be, on the plan's MMS APN; what waits for it gets its link once it has
// addresses. A bearer telephonyd left up before it restarted (the MMS
// APN's, of type mms) is taken for its own.
void MmModem::maybe_mms() {
    Device& d = *modem_;
    if (d.mms_bearer.empty() && plan_ && plan_->mms)
        for (const auto& [p, b] : d.bearers)
            if (b.known && b.connected && mm::dict_num(b.props, "apn-type") == mm::ApnTypeMms && mm::bearer_matches(b.props, *plan_->mms))
                d.mms_bearer = p, d.mms_apn = *plan_->mms;
    auto it = d.bearers.find(d.mms_bearer);
    const Device::Bearer* b = it == d.bearers.end() ? nullptr : &it->second;
    std::string why = mms_blocked();
    bool stale = b && b->connected && why.empty() && !d.mms_apn.same_link(*plan_->mms);
    if (!why.empty() || stale) {
        if (!why.empty()) mms_answer(std::unexpected(why));
        if (b && b->connected && !d.mms_disconnecting) disconnect(d.mms_bearer, &Device::mms_disconnecting, "MMS");
        return;
    }
    if (b && b->connected && (b->ip4 || b->ip6)) return mms_answer(DataLink{.iface = b->iface, .mtu = b->mtu, .ipv4 = b->ip4, .ipv6 = b->ip6});
    if (mms_waiting_.empty() || (b && (b->connected || !b->known)) || d.mms_connecting || d.mms_disconnecting || d.attaching) return;
    d.mms_connecting = true;
    Apn a = *plan_->mms;
    bool allow = !roaming().empty() || (data_roaming_ && national_);
    std::string path = d.path;
    invoke(path, kSimple, "Connect", [a, allow](sd_bus_message* m) { return connect_args(m, a, mm::ApnTypeMms, allow); },
           [this, path, a](sd_bus_message* m, const sd_bus_error* e) {
               if (!modem_ || modem_->path != path) return;
               modem_->mms_connecting = false;
               const char* bearer = nullptr;
               if (e || sd_bus_message_read_basic(m, 'o', &bearer) <= 0) {
                   warn(std::format("MMS: cannot connect {}: {}", a.apn, err_text(e)));
                   mms_answer(std::unexpected(std::format("the MMS access point did not connect: {}", err_text(e))));
                   return;
               }
               modem_->mms_bearer = bearer, modem_->mms_apn = a;
               if (!modem_->bearers.contains(bearer)) fetch_bearer(bearer);
               // Connect answers once the bearer is up; its addresses may
               // still be on their way.
               modem_->bearers[bearer].connected = true;
               publish();
               follow_radio();
           }, kNetworkTimeout);
}

void MmModem::fetch_eps_bearer() {
    Device& d = *modem_;
    std::string path = d.eps_bearer;
    d.eps_reading = !path.empty() && path != "/";
    if (!d.eps_reading) return;
    invoke(path, kProps, "GetAll", iface_arg(kBearer), [this, path](sd_bus_message* m, const sd_bus_error* e) {
        if (!modem_ || modem_->eps_bearer != path) return;
        modem_->eps_reading = false;
        Props p;
        if (!e && read_props(m, p) >= 0)
            if (auto it = p.find("Properties"); it != p.end())
                if (auto* props = std::get_if<mm::Dict>(&it->second)) modem_->eps_props = *props;
        follow_radio();
    });
}

void MmModem::bearer_props(Device::Bearer& b, const Props& p) {
    if (p.contains("Connected")) b.connected = num(p, "Connected") != 0;
    if (p.contains("BearerType")) b.type = num(p, "BearerType");
    if (auto* i = text(p, "Interface")) b.iface = *i;
    auto dict = [&](const char* key) -> const mm::Dict* {
        auto it = p.find(key);
        return it == p.end() ? nullptr : std::get_if<mm::Dict>(&it->second);
    };
    if (auto* c = dict("Ip4Config")) {
        b.ip4 = mm::ip_config(*c);
        if (int mtu = mm::ip_mtu(*c)) b.mtu = mtu;
    }
    if (auto* c = dict("Ip6Config")) {
        b.ip6 = mm::ip_config(*c);
        if (int mtu = mm::ip_mtu(*c); mtu && !b.ip4) b.mtu = mtu;
    }
    if (auto* props = dict("Properties")) b.props = *props;
}

void MmModem::fetch_bearer(const std::string& path) {
    invoke(path, kProps, "GetAll", iface_arg(kBearer), [this, path](sd_bus_message* m, const sd_bus_error* e) {
        if (!modem_ || !modem_->bearers.contains(path)) return;
        auto& b = modem_->bearers[path];
        b.known = true;
        Props p;
        if (!e && read_props(m, p) >= 0) bearer_props(b, p);
        publish();
        follow_radio();
    });
}

Result MmModem::set_data_roaming(bool on, bool national) {
    if (on == data_roaming_ && national == national_) return {};
    data_roaming_ = on;
    national_ = national;
    if (modem_) {
        modem_->connect_failed = false;
        follow_radio();
    }
    publish();
    return {};
}

void MmModem::set_apn(const ApnPlan& plan) {
    if (plan_ && *plan_ == plan) return;
    plan_ = plan;
    if (modem_) {
        modem_->connect_failed = false;
        follow_radio();
    }
    publish();
}

Result MmModem::set_radio(bool on) {
    if (!on)
        for (const auto& [_, t] : calls_)
            if (t.call.emergency) return std::unexpected("an emergency call is in progress");
    if (on == radio_) return {};
    radio_ = on;
    if (modem_) {
        modem_->gave_up = modem_->radio_failed = modem_->reregistering = false;
        modem_->connect_failed = false;
        if (on && modem_->power == mm::PowerLow && !modem_->sim_left) set_power(mm::PowerOn);
        else follow_radio();
    }
    publish();
    return {};
}

Result MmModem::set_data(bool on) {
    if (on == data_) return {};
    data_ = on;
    if (modem_) {
        modem_->connect_failed = false;
        follow_radio();
    }
    publish();
    return {};
}

bool MmModem::attach_pending() const {
    const Device& d = *modem_;
    return d.eps && ((d.sim_asked && !d.sim_read) || d.eps_reading || d.attaching);
}

void MmModem::maybe_enable() {
    if (!modem_ || !radio_) return;
    Device& d = *modem_;
    if (d.state != mm::ModemDisabled || d.enabling || d.gave_up || d.sim_left || (sos_.empty() && attach_pending())) return;
    d.enabling = true;
    stage("enabling", "Enable asked");
    std::string path = d.path;
    invoke(path, kModem, "Enable", [](sd_bus_message* m) { return sd_bus_message_append(m, "b", 1); },
           [this, path](sd_bus_message*, const sd_bus_error* e) {
               if (!modem_ || modem_->path != path) return;
               modem_->enabling = false;
               if (!e) {
                   modem_->enable_wait = {};
                   modem_->offline = 0;
                   restart_wait_ = {};
                   return;
               }
               modem_->gave_up = true;
               modem_->offline = sd_bus_error_has_name(e, kRetry) ? modem_->offline + 1 : 0;
               auto wait = retry_wait(modem_->enable_wait);
               warn(std::format("cannot enable the modem: {}; trying again in {} s", err_text(e), wait / 1s));
               if (modem_->offline >= kOfflineRefusals) ask_restart(err_text(e));
               loop_.after(wait, [this, path, gen = ++modem_->enable_gen] {
                   if (!modem_ || modem_->path != path || modem_->enable_gen != gen || !modem_->gave_up) return;
                   modem_->gave_up = false;
                   follow_radio();
               });
               if (!sos_.empty()) fail_call(sos_, std::format("the modem did not turn on for the call: {}", err_text(e)), false, kCauseModem);
           }, kNetworkTimeout);
}

Status MmModem::status() const {
    Status s = live_status();
    if (!held_) return s;
    const Status& h = *held_;
    s.registered = h.registered;
    s.op = h.op;
    s.rat = h.rat;
    s.own = h.own;
    s.signal = h.signal;
    s.sim = h.sim;
    s.sim_tries = h.sim_tries;
    s.pin_lock = h.pin_lock;
    s.imei = h.imei;
    s.sim_mcc = h.sim_mcc;
    s.sim_mnc = h.sim_mnc;
    s.net_mcc = h.net_mcc;
    s.net_mnc = h.net_mnc;
    s.spn = h.spn;
    s.gid1 = h.gid1;
    s.roaming = h.roaming;
    s.nitz = h.nitz;
    s.sim_emergency = h.sim_emergency;
    s.net_emergency = h.net_emergency;
    s.cell_mcc = h.cell_mcc;
    return s;
}

Status MmModem::live_status() const {
    Status s{.backend = "modemmanager"};
    s.radio = radio_;
    s.data = data_;
    s.data_roaming = data_roaming_;
    s.national_roaming = national_;
    if (plan_) s.data_apn = plan_->internet.apn;
    if (!modem_) {
        if (card_out_) s.sim = "absent";
        return s;
    }
    // A bearer with another APN or other settings is the link going
    // (set_apn), not the link. The interfaces of IMS and emergency bearers
    // are not mobile data's: the firewall leaves them open with it off.
    const Device::Bearer* up = nullptr;
    for (const auto& [name, type] : modem_->ports)
        if (type == mm::PortNet) s.data_ifaces.push_back(name);
    for (const auto& [path, b] : modem_->bearers) {
        mm::BearerRole r = role(path, b);
        bool mms = path == modem_->mms_bearer;
        if (r != mm::BearerRole::Data && !mms) continue;
        if (b.connected && !up && !mms && current(path, b)) up = &b;
        if (b.connected && mms && (b.ip4 || b.ip6)) s.mms_link = DataLink{.iface = b.iface, .mtu = b.mtu, .ipv4 = b.ip4, .ipv6 = b.ip6};
        if (!b.iface.empty() && std::ranges::find(s.data_ifaces, b.iface) == s.data_ifaces.end()) s.data_ifaces.push_back(b.iface);
    }
    s.roaming = roaming();
    s.data_state = !radio_ || !data_                                     ? "off"
                 : up                                                    ? "connected"
                 : !roaming_allowed(s.roaming, data_roaming_, national_) ? "roaming"
                                                                         : "idle";
    if (s.data_state == "connected") s.data_link = DataLink{.iface = up->iface, .mtu = up->mtu, .ipv4 = up->ip4, .ipv6 = up->ip6};
    s.sim = modem_->sim_left ? "absent" : mm::sim_state(modem_->state, modem_->lock, modem_->failed_reason);
    for (const auto& [lock, left] : modem_->retries)
        if (lock == modem_->lock) s.sim_tries = static_cast<int>(left);
    if (s.sim != "pin" && s.sim != "puk") s.sim_tries = 0;
    s.registered = on_network();
    s.op = modem_->op;
    s.rat = mm::rat(static_cast<std::uint64_t>(modem_->access));
    s.own = modem_->own.empty() ? "" : modem_->own.front();
    s.signal = s.registered ? mm::bars(modem_->quality) : 0;
    s.pin_lock = (modem_->facility_locks & 1) != 0;
    s.imei = modem_->imei;
    if (s.sim == "ready") {
        s.sim_mcc = modem_->sim_mcc;
        s.sim_mnc = modem_->sim_mnc;
        s.spn = modem_->spn;
        s.gid1 = modem_->gid1;
    }
    s.sim_emergency = modem_->sim_emergency.empty() ? modem_->sim_ecc : modem_->sim_emergency;
    if (s.registered) {
        s.net_mcc = modem_->net_mcc;
        s.net_mnc = modem_->net_mnc;
        s.nitz = modem_->nitz;
    } else {
        s.cell_mcc = modem_->cell_mcc;
    }
    if (!ims_.empty() && !ims_key().empty()) s.ims = ims_;
    return s;
}

void MmModem::sim_props(const Props& p) {
    Device& d = *modem_;
    if (auto* id = text(p, "OperatorIdentifier")) {
        d.sim_mcc = id->size() >= 5 ? id->substr(0, 3) : "";
        d.sim_mnc = id->size() >= 5 ? id->substr(3) : "";
    }
    if (auto* spn = text(p, "OperatorName")) d.spn = *spn;
    if (auto* gid1 = text(p, "Gid1")) d.gid1 = *gid1;
    if (auto* e = list(p, "EmergencyNumbers")) d.sim_emergency = *e;
}

// The SIM's identity is readable once it is unlocked: its home network's
// code (MCC and MNC) is where the phone is from, and with its SPN and
// GID1 chooses its APNs.
void MmModem::fetch_sim() {
    if (!modem_ || modem_->sim.empty() || modem_->sim == "/" || modem_->sim_asked || modem_->state <= mm::ModemLocked) return;
    modem_->sim_asked = true;
    std::string sim = modem_->sim;
    invoke(sim, kProps, "GetAll", iface_arg(kSim), [this, sim](sd_bus_message* m, const sd_bus_error* e) {
        if (!modem_ || modem_->sim != sim) return;
        Props p;
        if (e || read_props(m, p) < 0) {
            modem_->sim_asked = false;
            follow_radio();
            return;
        }
        sim_props(p);
        modem_->sim_read = true;
        publish();
        ask_ecc();
        follow_radio();
    });
}

void MmModem::ask_ecc() {
    if (!modem_ || !modem_->sim_read || modem_->ecc_asked || !modem_->sim_emergency.empty() || modem_->sim_left || card_out_) return;
    modem_->ecc_asked = true;
    auto said = [](std::string_view what) {
        std::println("phone-telephonyd: the SIM's emergency numbers from its EF_ECC through the board's program: {}", what);
        std::fflush(stdout);
    };
    if (!uicc_ecc_.available()) return said("none (no such program on this board)");
    uicc_ecc_.ecc([this, said, gen = ++ecc_gen_](std::expected<std::vector<std::string>, std::string> r) {
        if (gen != ecc_gen_ || !modem_) return;
        if (!r) return said(std::format("none ({})", r.error()));
        modem_->sim_ecc = ecc_numbers(*r);
        std::string taken, left;
        for (const auto& n : modem_->sim_ecc) taken += (taken.empty() ? "" : " ") + n;
        for (const auto& n : *r)
            if (std::ranges::find(modem_->sim_ecc, n) == modem_->sim_ecc.end()) left += " " + n;
        said(std::format("{}{}", taken.empty() ? "none" : taken, left.empty() ? "" : " (left out:" + left + ")"));
        publish();
    });
}

void MmModem::fetch_network_time() {
    std::string path = modem_->path;
    invoke(path, kTime, "GetNetworkTime", {}, [this, path](sd_bus_message* m, const sd_bus_error* e) {
        const char* iso = nullptr;
        if (e || !modem_ || modem_->path != path || sd_bus_message_read_basic(m, 's', &iso) < 0) return;
        network_time(iso);
    });
}

void MmModem::on_network_time(sd_bus_message* m) {
    const char* p = sd_bus_message_get_path(m);
    const char* iso = nullptr;
    if (!modem_ || !p || modem_->path != p || sd_bus_message_read_basic(m, 's', &iso) < 0) return;
    network_time(iso);
}

void MmModem::network_time(std::string_view iso) {
    long long t = mm::sms_time(iso, 0);
    if (t == 0) return;
    Nitz n = modem_->nitz.value_or(Nitz{});
    n.time = t;
    n.received = unix_now();
    modem_->nitz = n;
    publish();
}

void MmModem::publish() {
    follow_ims();
    follow_reregistered();
    follow_quiet();
    follow_modes();
    follow_stages();
    follow_cells();
    if (lost_ && settled()) end_hold();
    Status s = status();
    std::string now = json::dump(s.to_json());
    if (now == last_status_) return;
    last_status_ = std::move(now);
    if (settled() && s.sim != last_sim_) {
        last_sim_ = s.sim;
        std::println("phone-telephonyd: SIM: {}", s.sim);
        std::fflush(stdout);
    }
    if (ev_.status) ev_.status(s);
}

std::string MmModem::ims_key() const {
    if (!on_network()) return "";
    std::string rat = mm::rat(static_cast<std::uint64_t>(modem_->access));
    if (rat != "4G" && rat != "5G") return "";
    std::string key = std::format("{} {}", rat, modem_->reg);
    for (const auto& [path, b] : modem_->bearers)
        if (b.known && b.connected && role(path, b) == mm::BearerRole::Ims) key += " " + path;
    return key;
}

void MmModem::follow_ims() {
    std::string key = ims_key();
    if (key == ims_key_) return;
    ims_key_ = key;
    ims_retry_ = kImsRetryFirst;
    if (!key.empty()) return ask_ims();
    ims_.clear();
    ims_down_end();
}

void MmModem::ask_ims() {
    if (ims_program_.empty()) return;
    if (ims_asking_) {
        ims_again_ = true;
        return;
    }
    ims_asking_ = true;
    run_program(loop_, {ims_program_}, kImsTimeout, [this](bool ok, std::string out) {
        ims_asking_ = false;
        bool again = std::exchange(ims_again_, false);
        // Off 4G and 5G meanwhile: what it said is not the calls' to go by.
        if (ims_key_.empty()) return;
        ImsReading r = ims_reading(ok, out);
        if (r.state != ims_ || r.error != ims_error_) {
            if (!r.state.empty()) {
                std::println("phone-telephonyd: IMS (VoLTE) registration: {}", r.state);
                std::fflush(stdout);
            } else {
                warn(std::format("IMS (VoLTE) registration unknown: {}", r.error));
            }
            ims_retry_ = kImsRetryFirst;
        }
        ims_ = r.state;
        ims_error_ = r.error;
        follow_ims_down();
        publish();
        if (again) return ask_ims();
        if (ims_ != "registering") return;
        loop_.after(ims_retry_, [this, key = ims_key_] {
            if (key == ims_key_ && !ims_asking_) ask_ims();
        });
        ims_retry_ = std::min(ims_retry_ * 2, kImsRetryMax);
    });
}

void MmModem::follow_ims_down() {
    if (!modem_ || ims_down_wait_ <= 0ms) return;
    Device& d = *modem_;
    if (ims_ == "registered") {
        d.ims_seen = true;
        return ims_down_end();
    }
    // The program failed: nothing to go by.
    if (ims_.empty()) {
        if (d.ims_down_due) ims_down_end();
        return;
    }
    if (!d.ims_seen) return;
    auto secs = [](auto t) { return std::chrono::ceil<std::chrono::seconds>(t).count(); };
    if (!d.ims_down) {
        d.ims_down = true;
        d.ims_down_due = d.ims_down_more = false;
        d.ims_down_held.clear();
        d.ims_down_since = loop_.now();
        ims_down_after(ims_down_wait_);
        std::println("phone-telephonyd: IMS (VoLTE) {} after it was registered: the modem re-registers on the network in {} s "
                     "unless IMS registers again",
                     ims_, secs(ims_down_wait_));
        std::fflush(stdout);
        return;
    }
    if (!d.ims_down_due) return;
    d.ims_down_due = false;
    bool bearer = std::ranges::any_of(d.bearers, [this](const auto& pb) {
        return pb.second.known && pb.second.connected && role(pb.first, pb.second) == mm::BearerRole::Ims;
    });
    if (bearer && !d.ims_down_more) {
        d.ims_down_more = true;
        ims_down_after(ims_down_wait_);
        std::println("phone-telephonyd: IMS (VoLTE) still {} with an IMS bearer up: {} s more for it to register", ims_,
                     secs(ims_down_wait_));
        std::fflush(stdout);
        return;
    }
    if (std::string held = reregister_held(); !held.empty()) {
        if (held != d.ims_down_held) {
            std::println("phone-telephonyd: IMS (VoLTE) still {}: re-registering once {}", ims_, held);
            std::fflush(stdout);
        }
        d.ims_down_held = held;
        ims_down_after(std::min<std::chrono::milliseconds>(kReregisterAgain, ims_down_wait_));
        return;
    }
    if (auto now = loop_.now(); now < reregister_next_) {
        auto left = std::chrono::ceil<std::chrono::milliseconds>(reregister_next_ - now);
        std::println("phone-telephonyd: IMS (VoLTE) still {}: the last re-registration was less than {} min ago, the next in {} s "
                     "at the soonest",
                     ims_, kReregisterEvery / 1min, secs(left));
        std::fflush(stdout);
        ims_down_after(left);
        return;
    }
    reregister();
}

void MmModem::ims_down_after(std::chrono::milliseconds wait) {
    loop_.after(wait, [this, path = modem_->path, gen = ++modem_->ims_down_gen] {
        if (!modem_ || modem_->path != path || modem_->ims_down_gen != gen || !modem_->ims_down) return;
        modem_->ims_down_due = true;
        ask_ims();
    });
}

void MmModem::ims_down_end() {
    if (!modem_) return;
    modem_->ims_down = modem_->ims_down_due = false;
    ++modem_->ims_down_gen;
}

std::string MmModem::reregister_held() const {
    const Device& d = *modem_;
    if (!calls_.empty() || !sos_.empty() || d.calls_reading > 0) return "the calls end";
    if (!sending_.empty() || !outbox_.empty()) return "the messages being sent have gone";
    if (d.ussd_busy || d.ussd_waiting) return "the USSD session ends";
    if (!mms_waiting_.empty() || d.mms_connecting || loop_.now() < mms_until_) return "the MMS transfer ends";
    if (!radio_ || d.state < mm::ModemEnabled || d.enabling || d.disabling || d.powering || d.attaching || d.radio_failed)
        return "the modem is enabled";
    return "";
}

void MmModem::reregister() {
    Device& d = *modem_;
    std::println("phone-telephonyd: IMS (VoLTE) {} for {} s: re-registering on the network (the radio off and on once), so "
                 "that SMS come and go without IMS",
                 ims_, std::chrono::duration_cast<std::chrono::seconds>(loop_.now() - d.ims_down_since).count());
    std::fflush(stdout);
    ims_down_end();
    d.ims_seen = false;
    d.reregistering = true;
    d.reregistered.reset();
    reregister_next_ = loop_.now() + kReregisterEvery;
    follow_radio();
    publish();
}

void MmModem::follow_reregistered() {
    if (!modem_ || !modem_->reregistered || !on_network()) return;
    std::string rat = mm::rat(static_cast<std::uint64_t>(modem_->access));
    std::println("phone-telephonyd: re-registered on the network{} {} s after the radio came on again", rat.empty() ? "" : " on " + rat,
                 std::chrono::duration_cast<std::chrono::seconds>(loop_.now() - *modem_->reregistered).count());
    std::fflush(stdout);
    modem_->reregistered.reset();
    send_next();
}

void MmModem::stage(const std::string& key, std::string_view what) {
    if (stages_.contains("signal") || !stages_.insert(key).second) return;
    std::println("phone-telephonyd: {}", mm::service_stage(what, std::chrono::steady_clock::now().time_since_epoch()));
    std::fflush(stdout);
}

void MmModem::follow_stages() {
    if (!mm_running_) return;
    stage("ModemManager", "ModemManager on the bus");
    if (!modem_) return;
    const Device& d = *modem_;
    stage("modem", std::format("ModemManager's modem {} ({})", d.path, mm::state_name(d.state)));
    if (d.state == mm::ModemFailed || d.state >= mm::ModemLocked) {
        std::string sim = "SIM " + mm::sim_state(d.state, d.lock, d.failed_reason);
        stage(sim, sim);
    }
    if (d.state >= mm::ModemEnabled) stage("enabled", "enabled");
    if (!on_network()) return;
    std::string rat = mm::rat(static_cast<std::uint64_t>(d.access)), roam = roaming();
    stage("registered", std::format("registered{}{}", rat.empty() ? "" : " on " + rat, roam.empty() ? "" : ", roaming " + roam));
    if (int bars = mm::bars(d.quality)) stage("signal", std::format("signal, {} of 4 bars", bars));
}

void MmModem::set_quiet(bool on) {
    quiet_ = on;
    follow_quiet();
    follow_cells();
}

// ModemManager answers GetCellInfo only for an enabled modem; Kario's
// patch 0018 lets a modem failed for want of a SIM or with its SIM locked
// answer too, which camps on a cell for emergency calls all the same.
void MmModem::follow_cells() {
    if (!modem_) return;
    Device& d = *modem_;
    bool camps = d.state == mm::ModemFailed ? d.failed_reason == mm::FailedSimMissing : d.state == mm::ModemLocked || d.state >= mm::ModemEnabled;
    if (on_network() || !camps || !radio_ || d.power == mm::PowerLow || d.sim_left) {
        d.cell_mcc.clear();
        d.no_cells = false;
        d.cell_at = {};
        return;
    }
    if (d.cell_asking || quiet_.value_or(false)) return;
    if (d.cell_at != Loop::Clock::time_point{} && loop_.now() - d.cell_at < kCellEvery) return;
    d.cell_asking = true;
    d.cell_at = loop_.now();
    std::string path = d.path;
    invoke(path, kModem, "GetCellInfo", {}, [this, path](sd_bus_message* m, const sd_bus_error* e) {
        if (!modem_ || modem_->path != path) return;
        Device& d = *modem_;
        d.cell_asking = false;
        std::vector<mm::Dict> cells;
        if (e || read_cells(m, cells) < 0) {
            if (!std::exchange(d.cell_warned, true))
                warn(std::format("no networks within reach from ModemManager ({}): the emergency numbers go by the last network seen "
                                 "or the region",
                                 err_text(e)));
            return;
        }
        if (on_network() || !radio_) return;
        d.no_cells = cells.empty();
        std::string mcc = mm::cell_mcc(cells);
        if (mcc != d.cell_mcc) {
            std::println("phone-telephonyd: networks within reach: {}", mcc.empty() ? "none" : "MCC " + mcc);
            std::fflush(stdout);
        }
        d.cell_mcc = mcc;
        publish();
    });
}

void MmModem::set_emergency(std::vector<std::string> numbers) {
    emergency_ = std::move(numbers);
    if (emergency_file_.empty()) return;
    std::string tmp = emergency_file_ + ".new";
    {
        std::ofstream out(tmp, std::ios::trunc);
        for (const auto& n : emergency_) out << n << '\n';
        if (out.flush() && std::rename(tmp.c_str(), emergency_file_.c_str()) == 0) return;
    }
    warn(std::format("{}: cannot write the emergency numbers for ModemManager: {}", emergency_file_, std::strerror(errno)));
}

void MmModem::ask_restart(const std::string& why) {
    if (loop_.now() < restart_next_) return;
    auto wait = retry_wait(restart_wait_, kRestartFirst, kRestartMax);
    restart_next_ = loop_.now() + wait;
    std::string held = std::format("the modem stays offline ({}, {} times in a row)", why, modem_->offline);
    if (modem_restart_.empty()) {
        warn(held + ": only its restart ends it, and nothing is there to ask for it");
        return;
    }
    std::string tmp = modem_restart_ + ".new";
    {
        std::ofstream out(tmp, std::ios::trunc);
        out << held << '\n';
        if (out.flush() && std::rename(tmp.c_str(), modem_restart_.c_str()) == 0) {
            warn(std::format("{}: asking for its restart ({}), again in {} min at the soonest", held, modem_restart_, wait / 1min));
            return;
        }
    }
    warn(std::format("{}: cannot ask for the modem's restart: {}", modem_restart_, std::strerror(errno)));
}

void MmModem::follow_quiet() {
    if (!quiet_ || quiet_ == terse_ || !modem_ || modem_->state < mm::ModemEnabled || mm_pid_ < 0) return;
    if (mm_pid_ == 0) return find_mm_pid();
    std::ifstream f(std::format("/proc/{}/status", mm_pid_));
    std::stringstream status;
    status << f.rdbuf();
    if (!mm::catches(status.str(), SIGUSR1) || !mm::catches(status.str(), SIGUSR2)) {
        warn(std::format("ModemManager (process {}) does not take SIGUSR1 and SIGUSR2 (built without patch 0009 or "
                         "suspend/resume support): the modem stays as talkative with the screen off",
                         mm_pid_));
        mm_pid_ = -1;
        return;
    }
    if (::kill(mm_pid_, *quiet_ ? SIGUSR1 : SIGUSR2) < 0) {
        warn(std::format("signalling ModemManager (process {}): {}", mm_pid_, std::strerror(errno)));
        mm_pid_ = -1;
        return;
    }
    terse_ = quiet_;
}

void MmModem::follow_modes() {
    if (!modes_ || !modem_) return;
    Device& d = *modem_;
    if (d.modes_asked || d.state < mm::ModemEnabled || d.disabling || d.sim_left || d.calls_reading > 0 || !calls_.empty() || !sos_.empty())
        return;
    d.modes_asked = true;
    mm::Modes want = *modes_;
    std::string path = d.path, was = d.modes ? mm::modes_text(*d.modes) : "unknown";
    bool same = d.modes == want;
    invoke(path, kModem, "SetCurrentModes", [want](sd_bus_message* m) { return sd_bus_message_append(m, "(uu)", want.allowed, want.preferred); },
           [this, path, want, was, same](sd_bus_message*, const sd_bus_error* e) {
               if (!modem_ || modem_->path != path) return;
               if (e) warn(std::format("cannot set the modem's modes to {}: {}; it keeps {}", mm::modes_text(want), err_text(e), was));
               else std::println("phone-telephonyd: the modem's modes: {} ({})", mm::modes_text(want), same ? "as they were" : "were " + was);
               std::fflush(stdout);
           }, kNetworkTimeout);
}

void MmModem::find_mm_pid() {
    if (pid_asking_) return;
    pid_asking_ = true;
    invoke(
        "/org/freedesktop/DBus", "org.freedesktop.DBus", "GetConnectionUnixProcessID",
        [](sd_bus_message* m) { return sd_bus_message_append(m, "s", kService); },
        [this, gen = owner_gen_](sd_bus_message* m, const sd_bus_error* e) {
            pid_asking_ = false;
            if (gen != owner_gen_) return follow_quiet();
            std::uint32_t pid = 0;
            if (e || sd_bus_message_read(m, "u", &pid) < 0 || pid == 0) {
                warn(std::format("cannot tell ModemManager's process: {}", err_text(e)));
                mm_pid_ = -1;
                return;
            }
            mm_pid_ = static_cast<int>(pid);
            follow_quiet();
        },
        0, "org.freedesktop.DBus");
}

void MmModem::on_owner(sd_bus_message* m) {
    const char *name = nullptr, *old_owner = nullptr, *new_owner = nullptr;
    if (sd_bus_message_read(m, "sss", &name, &old_owner, &new_owner) < 0) return;
    if (*old_owner) drop_modem("went away with ModemManager");
    mm_running_ = *new_owner != '\0';
    ++owner_gen_;
    mm_pid_ = 0;
    terse_ = false;
    if (*new_owner) {
        std::println("phone-telephonyd: ModemManager is up");
        std::fflush(stdout);
        discover();
    }
}

void MmModem::on_added(sd_bus_message* m) {
    const char* path = nullptr;
    Ifaces ifaces;
    if (sd_bus_message_read_basic(m, 'o', &path) < 0 || read_ifaces(m, ifaces) < 0) return;
    if (!modem_) {
        if (ifaces.contains(kModem)) adopt(path, ifaces);
        return;
    }
    if (modem_->path != path) return;
    for (const auto& [iface, props] : ifaces) apply(iface, props, true);
    publish();
    follow_radio();
}

void MmModem::on_removed(sd_bus_message* m) {
    const char* path = nullptr;
    char** names = nullptr;
    if (sd_bus_message_read_basic(m, 'o', &path) < 0 || sd_bus_message_read_strv(m, &names) < 0) return;
    std::vector<std::string> gone = take_strv(names);
    auto has = [&](const char* iface) { return std::ranges::find(gone, iface) != gone.end(); };
    if (!modem_ || modem_->path != path) return;
    if (has(kModem)) {
        drop_modem("was removed");
        discover();
        return;
    }
    if (has(kVoice)) {
        modem_->voice = false;
        drop_calls("the modem lost its voice interface");
    }
    if (has(kMessaging)) modem_->messaging = false;
    if (has(kCellBroadcast)) modem_->cell_broadcast = false;
    if (has(kUssd)) {
        ussd_ended();
        modem_->ussd = false;
    }
}

void MmModem::on_props(sd_bus_message* m) {
    const char* p = sd_bus_message_get_path(m);
    std::string path = p ? p : "";
    const char* iface = nullptr;
    Props props;
    if (sd_bus_message_read_basic(m, 's', &iface) < 0 || read_props(m, props) < 0) return;
    std::string_view in = iface;
    if (modem_ && path == modem_->path) {
        if (in == kMessaging) apply(iface, props, false);
        if (in == kModem || in == k3gpp || in == kUssd || in == kTime) {
            apply(iface, props, false);
            publish();
            fetch_sim();
            follow_radio();
        }
        return;
    }
    if (modem_ && in == kBearer && modem_->bearers.contains(path)) {
        bearer_props(modem_->bearers[path], props);
        publish();
        follow_radio();
        return;
    }
    if (modem_ && in == kBearer && path == modem_->eps_bearer) {
        if (auto it = props.find("Properties"); it != props.end())
            if (auto* p = std::get_if<mm::Dict>(&it->second)) modem_->eps_props = *p;
        follow_radio();
        return;
    }
    if (modem_ && path == modem_->sim && in == kSim) {
        sim_props(props);
        publish();
        ask_ecc();
        return;
    }
    if (in == kCall) {
        auto it = by_path_.find(path);
        const std::string* number = text(props, "Number");
        if (it == by_path_.end() || !number || number->empty()) return;
        Tracked& t = calls_[it->second];
        if (t.call.number == *number) return;
        t.call.number = *number;
        emit(t.call);
        return;
    }
    if (in == kSms && receiving_.contains(path) && num(props, "State") == mm::SmsReceived) {
        receiving_.erase(path);
        fetch_sms(path);
        return;
    }
    if (in == kSms && reports_.contains(path) && props.contains("DeliveryState")) {
        delivery_report(path, props);
        return;
    }
    if (in == kCbm && cbm_receiving_.contains(path) && num(props, "State") == mm::CbmReceived) {
        cbm_receiving_.erase(path);
        fetch_cbm(path);
    }
}

void MmModem::on_call_added(sd_bus_message* m) {
    const char* path = nullptr;
    if (sd_bus_message_read_basic(m, 'o', &path) < 0) return;
    if (!by_path_.contains(path)) fetch_call(path);
}

void MmModem::on_call_deleted(sd_bus_message* m) {
    const char* path = nullptr;
    if (sd_bus_message_read_basic(m, 'o', &path) < 0) return;
    auto it = by_path_.find(path);
    if (it == by_path_.end()) return;
    std::string id = it->second;
    Tracked& t = calls_[id];
    by_path_.erase(it);
    t.path.clear();
    call_ended(id, 0, false);
}

void MmModem::call_ended(const std::string& id, std::int64_t reason, bool delete_on_modem) {
    Tracked& t = calls_[id];
    if (t.replying) {
        if (!t.ended_by) {
            t.ended_by = reason;
            loop_.after(kReplyGrace, [this, id] {
                Tracked* t = find(id);
                if (!t || !t->replying) return;
                t->replying = false;
                call_ended(id, *t->ended_by, true);
            });
        }
        return;
    }
    // Airplane mode cuts the calls off as well, as on the simulated modem.
    bool cut_off = !radio_ || (modem_ && !mm::registered(modem_->reg) && modem_->off_network >= t.began);
    std::string why = mm::end_reason(t.call.dir, t.call.connected != 0, t.hung_up, reason, t.answering, cut_off);
    end(id, why, delete_on_modem, why == "failed" ? mm::end_error(reason) : "");
}

void MmModem::settle_call(const std::string& id, std::string_view what, const sd_bus_error* e) {
    Tracked* t = find(id);
    if (!t) {
        if (e) warn(std::format("call {}: {}: {}", id, what, err_text(e)));
        return;
    }
    t->replying = false;
    // Hung up meanwhile: the error is the hang-up's, and the call ends as one.
    if (e && !t->hung_up) fail_call(id, std::format("{}: {}", what, err_text(e)), true);
    else if (t->ended_by) call_ended(id, *t->ended_by, true);
    else if (e) warn(std::format("call {}: {}: {}", id, what, err_text(e)));
}

void MmModem::fail_call(const std::string& id, const std::string& why, bool delete_on_modem, const char* cause) {
    if (!calls_.contains(id)) return;
    warn(std::format("call {} failed: {}", id, why));
    end(id, "failed", delete_on_modem, why, cause);
}

void MmModem::on_call_state(sd_bus_message* m) {
    const char* p = sd_bus_message_get_path(m);
    std::int32_t old_state = 0, new_state = 0;
    std::uint32_t reason = 0;
    if (!p || sd_bus_message_read(m, "iiu", &old_state, &new_state, &reason) < 0) return;
    auto it = by_path_.find(p);
    if (it == by_path_.end()) return;
    std::string id = it->second;
    Tracked& t = calls_[id];
    std::string state = mm::call_state(new_state);
    if (state.empty() || state == t.call.state) return;
    if (state == "ended") {
        call_ended(id, reason, true);
        return;
    }
    t.call.state = state;
    if (state == "active" && !t.call.connected) t.call.connected = unix_now();
    if (state == "alerting") t.alerted = true;
    say(t.call);
    emit(t.call);
}

void MmModem::on_sms_added(sd_bus_message* m) {
    const char* path = nullptr;
    int received = 0;
    if (sd_bus_message_read(m, "ob", &path, &received) < 0) return;
    if (received) fetch_sms(path);
}

void MmModem::on_cbm_added(sd_bus_message* m) {
    const char* path = nullptr;
    if (sd_bus_message_read_basic(m, 'o', &path) < 0) return;
    fetch_cbm(path);
}

MmModem::Tracked* MmModem::find(std::string_view id) {
    auto it = calls_.find(std::string(id));
    return it == calls_.end() ? nullptr : &it->second;
}

void MmModem::fetch_call(const std::string& path) {
    std::string modem = modem_ ? modem_->path : "";
    if (modem_) ++modem_->calls_reading;
    invoke(path, kProps, "GetAll", iface_arg(kCall), [this, path, modem](sd_bus_message* m, const sd_bus_error* e) {
        take_call(path, m, e);
        // The next ModemManager's modem may have the path of the one that
        // asked: never counted below none.
        if (!modem_ || modem_->path != modem || modem_->calls_reading <= 0) return;
        if (--modem_->calls_reading == 0) follow_modes();
    });
}

void MmModem::take_call(const std::string& path, sd_bus_message* m, const sd_bus_error* e) {
    if (e) warn(std::format("a new call {}: cannot read it: {}", path, err_text(e)));
    if (e || !modem_ || by_path_.contains(path)) return;
    Props p;
    if (int r = read_props(m, p); r < 0) {
        warn(std::format("a new call {}: cannot read it: {}", path, std::strerror(-r)));
        return;
    }
    long long state = num(p, "State");
    if (state == mm::CallTerminated) {
        invoke(modem_->path, kVoice, "DeleteCall", object_arg(path), logged("deleting an ended call"));
        return;
    }
    std::string shown = mm::call_state(state);
    if (shown.empty()) return;
    const std::string* number = text(p, "Number");
    std::string id = std::format("c{}", ++next_call_);
    Tracked& t = calls_[id] = Tracked{
        .call = Call{.id = id, .number = number ? *number : "", .dir = num(p, "Direction") == mm::DirIncoming ? "in" : "out",
                     .state = shown, .started = unix_now()},
        .path = path,
        .began = loop_.now()};
    if (shown == "active" || shown == "held") t.call.connected = t.call.started;
    by_path_[path] = id;
    say(t.call);
    emit(t.call);
}

void MmModem::end(std::string id, const std::string& reason, bool delete_on_modem, const std::string& error, const char* cause) {
    auto it = calls_.find(id);
    if (it == calls_.end()) return;
    Tracked t = std::move(it->second);
    calls_.erase(it);
    if (!t.path.empty()) by_path_.erase(t.path);
    if (sos_ == id) {
        sos_.clear();
        sos_wait_ = 0;
    }
    t.call.state = "ended";
    t.call.reason = reason;
    t.call.error = error;
    t.call.waiting.clear();
    t.call.ended = unix_now();
    std::string rat = modem_ ? mm::rat(static_cast<std::uint64_t>(modem_->access)) : "";
    if (std::string ims = ims_blame(t.call, t.alerted, rat, ims_); !ims.empty()) {
        t.call.reason = "failed";
        t.call.ims = ims;
        if (t.call.error.empty()) t.call.error = "the network ended the call before it rang";
        warn(std::format("call {} failed on {} with IMS (VoLTE) {}: {}", id, rat, ims, t.call.error));
    }
    if (t.call.reason == "failed" && t.call.ims.empty())
        t.call.cause = cause ? cause : (out_of_reach() ? kCauseNoNetwork : kCauseModem);
    say(t.call);
    emit(t.call);
    if (delete_on_modem && modem_ && !t.path.empty())
        invoke(modem_->path, kVoice, "DeleteCall", object_arg(t.path), logged("deleting an ended call"));
    // An attach APN or the board's modes the call held back.
    if (modem_ && calls_.empty()) {
        maybe_attach();
        follow_modes();
    }
    // Not from here: room_for_sos ends calls ModemManager has not made yet.
    if (!sos_.empty()) loop_.after(0ms, [this] { maybe_place_sos(); });
}

void MmModem::emit(const Call& c) {
    if (ev_.call) ev_.call(c);
}

std::vector<Call> MmModem::calls() const {
    std::vector<Call> out;
    for (const auto& [_, t] : calls_) out.push_back(t.call);
    return out;
}

std::vector<Call> MmModem::standing() const {
    std::vector<Call> out;
    for (const auto& [_, t] : calls_)
        if (!t.hung_up || t.starting) out.push_back(t.call);
    return out;
}

std::expected<std::string, std::string> MmModem::dial(std::string_view number) {
    if (!dialable(number, emergency_)) return std::unexpected(std::format("invalid number '{}'", number));
    bool sos = emergency_number(number, emergency_);
    if (!radio_ && !sos) return std::unexpected(kRadioOff);
    bool waits = sos && no_modem() && modem_grace_ > 0ms;
    if (!modem_ && !waits) return std::unexpected(mm_running_ ? "ModemManager has no modem yet" : "ModemManager is not running");
    if (!waits) {
        if (radio_ && !modem_->voice) return std::unexpected("the modem cannot place calls (no Voice interface in ModemManager)");
        // ModemManager places emergency calls with the SIM locked or absent.
        if (modem_->state == mm::ModemLocked && !sos) return std::unexpected(kSimLocked);
        if (sim_absent() && !sos) return std::unexpected(kNoSim);
        // As the simulated modem: refused with why rather than left to the
        // modem, whose failure says nothing the user can act on.
        if (auto why = refusal(); !why.empty() && !sos) return std::unexpected(std::string(why));
    }
    auto up = standing();
    auto hold = second_call(up);
    if (!hold && !sos) return std::unexpected(hold.error());
    if (sos)
        if (auto room = make_room(up); !room) return std::unexpected(room.error());
    std::string id = std::format("c{}", ++next_call_);
    Tracked& t = calls_[id] = Tracked{
        .call = Call{.id = id, .number = std::string(number), .dir = "out", .state = "dialing", .started = unix_now(), .emergency = sos},
        .began = loop_.now()};
    // Said from the first event; follow_waits below takes it back from one
    // placed at once all the same (airplane mode on a modem still enabled,
    // its disable refused).
    if (sos) t.call.waiting = sos_waits();
    say(t.call);
    emit(t.call);
    if (!ims_key_.empty()) {
        if (!ims_.empty() && ims_ != "registered")
            warn(std::format("call {} out on {} with IMS (VoLTE) {}: it goes through only if the modem falls back to 2G or 3G",
                             id, mm::rat(static_cast<std::uint64_t>(modem_->access)), ims_));
        ask_ims();
    }
    // ModemManager disables a modem into low power, its radio off: the
    // emergency call waits for it to be enabled, asked again at once when
    // that failed before.
    bool off = !waits && (modem_->disabling || modem_->state == mm::ModemDisabled || modem_->state == mm::ModemDisabling ||
                          modem_->state == mm::ModemEnabling);
    // So does a failed or locked modem left in low power (its power-on
    // refused, the retry waiting, or a locked one never asked), asked for on
    // at once, or still powering up.
    bool low = !waits && never_enabled(modem_->state) && (modem_->powering || modem_->power == mm::PowerLow);
    if (waits) {
        sos_ = id;
        wait_for_modem();
        if (!radio_) (void)set_radio(true);
    } else if (radio_ && !hold) {
        sos_ = id;
        maybe_place_sos();
    } else if (radio_ && !hold->empty()) {
        hold_and_place(id);
    } else if (radio_ && sos && off) {
        sos_ = id;
        modem_->gave_up = false;
        follow_radio();
    } else if (radio_ && sos && low) {
        sos_ = id;
        modem_->radio_failed = false;
        maybe_place_sos();
    } else if (radio_) {
        place(id);
    } else {
        // Powered and enabled for the call, which follow_radio then places.
        sos_ = id;
        (void)set_radio(true);
    }
    follow_waits();
    return id;
}

void MmModem::place(const std::string& id) {
    Tracked* call = find(id);
    if (!call || !modem_) return;
    invoke(modem_->path, kVoice, "CreateCall",
           [n = call->call.number](sd_bus_message* m) { return sd_bus_message_append(m, "a{sv}", 1, "number", "s", n.c_str()); },
           [this, id](sd_bus_message* m, const sd_bus_error* e) {
               const char* p = nullptr;
               if (e || sd_bus_message_read_basic(m, 'o', &p) < 0) {
                   fail_call(id, std::format("ModemManager did not create the call: {}", err_text(e)), false);
                   return;
               }
               std::string path = p;
               Tracked* t = find(id);
               if (!t) {
                   // Hung up before ModemManager made the call.
                   if (modem_) invoke(modem_->path, kVoice, "DeleteCall", object_arg(path), logged("deleting a cancelled call"));
                   return;
               }
               t->path = path;
               t->replying = t->starting = true;
               by_path_[path] = id;
               invoke(path, kCall, "Start", {}, [this, id](sd_bus_message*, const sd_bus_error* e) {
                   if (Tracked* t = find(id)) {
                       t->starting = false;
                       if (t->hung_up && !t->ended_by) send_hangup(*t);
                   }
                   settle_call(id, "the modem did not place the call", e);
               }, kNetworkTimeout);
           });
}

void MmModem::hold_and_place(const std::string& id) {
    invoke(modem_->path, kVoice, "HoldAndAccept", {}, [this, id](sd_bus_message*, const sd_bus_error* e) {
        if (!e) return place(id);
        fail_call(id, std::format("holding the call in progress failed: {}", err_text(e)), false);
    }, kNetworkTimeout);
}

Result MmModem::answer(std::string_view id) {
    Tracked* t = find(id);
    if (!t || t->call.state != "incoming" || t->path.empty() || !modem_) return std::unexpected("no incoming call with that id");
    if (t->answering) return {};
    t->answering = t->replying = true;
    std::println("phone-telephonyd: call {}: answering", t->call.id);
    std::fflush(stdout);
    bool other = false;
    for (const auto& [k, o] : calls_)
        if (k != t->call.id && o.call.state == "active") other = true;
    auto done = [this, id = t->call.id, other](sd_bus_message*, const sd_bus_error* e) {
        settle_call(id, other ? "answering the waiting call failed" : "answering failed", e);
    };
    if (other) invoke(modem_->path, kVoice, "HoldAndAccept", {}, done, kAnswerTimeout);
    else invoke(t->path, kCall, "Accept", {}, done, kAnswerTimeout);
    return {};
}

Result MmModem::hangup(std::string_view id) {
    Tracked* t = find(id);
    if (!t) return std::unexpected("no such call");
    std::println("phone-telephonyd: call {}: hanging up ({})", t->call.id, t->call.state);
    std::fflush(stdout);
    hang_up(*t);
    return {};
}

void MmModem::hang_up(Tracked& t) {
    t.hung_up = true;
    if (t.path.empty()) return end(t.call.id, "hangup", false);
    // Start's answer sends it (Tracked::starting).
    if (!t.starting) send_hangup(t);
}

void MmModem::send_hangup(const Tracked& t) {
    // A call the modem will not hang up is deleted, which hangs it up in
    // ModemManager; one that stays would refuse every later dial.
    invoke(t.path, kCall, "Hangup", {}, [this, id = t.call.id, path = t.path](sd_bus_message*, const sd_bus_error* e) {
        if (!e || !modem_ || !find(id)) return;
        std::string why = err_text(e);
        warn(std::format("call {}: hanging up failed: {}; deleting it", id, why));
        invoke(modem_->path, kVoice, "DeleteCall", object_arg(path), [this, id, why](sd_bus_message*, const sd_bus_error* e) {
            if (e) fail_call(id, std::format("hanging up failed: {}", why), false);
        });
    }, kNetworkTimeout);
}

// ModemManager has no per-call hold: HoldAndAccept holds the active calls and
// resumes a held one, which for a single call is hold and resume.
Result MmModem::hold(std::string_view id, bool on) {
    Tracked* t = find(id);
    if (!t || (t->call.state != "active" && t->call.state != "held") || !modem_) return std::unexpected("call is not connected");
    if (on == (t->call.state == "held")) return {};
    invoke(modem_->path, kVoice, "HoldAndAccept", {}, logged(on ? "holding" : "resuming"), kNetworkTimeout);
    return {};
}

Result MmModem::send_dtmf(std::string_view id, std::string_view tones) {
    if (!valid_dtmf(tones)) return std::unexpected(std::format("invalid DTMF '{}'", tones));
    Tracked* t = find(id);
    if (!t || t->call.state != "active" || t->path.empty()) return std::unexpected("call is not connected");
    invoke(t->path, kCall, "SendDtmf", [s = std::string(tones)](sd_bus_message* m) { return sd_bus_message_append(m, "s", s.c_str()); },
           logged("sending DTMF"), kNetworkTimeout);
    t->call.add_dtmf(tones);
    emit(t->call);
    return {};
}

// The microphone belongs to the audio path, not to ModemManager.
Result MmModem::mute(std::string_view id, bool on) {
    Tracked* t = find(id);
    if (!t) return std::unexpected("no such call");
    t->call.muted = on;
    emit(t->call);
    return {};
}

std::string MmModem::service_refusal() const {
    if (!radio_) return kRadioOff;
    if (!modem_) return mm_running_ ? "ModemManager has no modem yet" : "ModemManager is not running";
    if (!modem_->voice) return "the modem has no call services (no Voice interface in ModemManager)";
    if (modem_->state == mm::ModemLocked) return kSimLocked;
    if (sim_absent()) return kNoSim;
    return std::string(refusal());
}

// On a QMI modem ModemManager asks the network through the modem's Voice
// service (Get Call Waiting; Set Supplementary Service), 30 s at most.
void MmModem::call_waiting(SwitchReply done) {
    if (auto why = service_refusal(); !why.empty()) return done(std::unexpected(why));
    invoke(modem_->path, kVoice, "CallWaitingQuery", {}, [done](sd_bus_message* m, const sd_bus_error* e) {
        int on = 0;
        if (e || sd_bus_message_read_basic(m, 'b', &on) < 0) return done(std::unexpected(err_text(e)));
        done(on != 0);
    }, kNetworkTimeout);
}

void MmModem::set_call_waiting(bool on, SwitchReply done) {
    if (auto why = service_refusal(); !why.empty()) return done(std::unexpected(why));
    invoke(modem_->path, kVoice, "CallWaitingSetup", [on](sd_bus_message* m) { return sd_bus_message_append(m, "b", on ? 1 : 0); },
           [done, on](sd_bus_message*, const sd_bus_error* e) {
               if (e) return done(std::unexpected(err_text(e)));
               done(on);
           }, kNetworkTimeout);
}

std::expected<std::string, std::string> MmModem::send_sms(std::string_view to, std::string_view body, std::string_view id) {
    if (!valid_number(to)) return std::unexpected(std::format("invalid number '{}'", to));
    if (body.empty()) return std::unexpected("empty message");
    if (sim_absent()) return std::unexpected(kNoSim);
    if (!modem_ || !modem_->messaging) return std::unexpected("no modem that can send SMS");
    if (modem_->state == mm::ModemLocked) return std::unexpected(kSimLocked);
    if (!radio_) return std::unexpected(kRadioOff);
    if (auto why = refusal(); !why.empty() && !reregistering()) return std::unexpected(std::string(why));
    Sms out{.id = id.empty() ? std::format("m{}-{}", boot_, ++next_sms_) : std::string(id), .peer = std::string(to), .dir = "out",
            .text = std::string(body), .at = unix_now(), .read = true, .state = "sending"};
    if (ev_.sms) ev_.sms(out);
    if (!sending_.empty() || !outbox_.empty()) {
        std::println("phone-telephonyd: sms {} out: waiting for {} to be sent", out.id, outbox_.empty() ? sending_ : outbox_.back().sms.id);
        std::fflush(stdout);
    }
    outbox_.push_back(Outgoing{.sms = out, .until = loop_.now() + kSendWithin});
    loop_.after(kSendWithin - kSendLeast, [this] { send_next(); });
    send_next();
    return out.id;
}

bool MmModem::reregistering() const {
    if (!modem_) return false;
    return modem_->reregistering || (modem_->reregistered && loop_.now() - *modem_->reregistered < kReregisterHold);
}

void MmModem::send_next() {
    while (sending_.empty() && !outbox_.empty()) {
        auto now = loop_.now();
        bool late = now + kSendLeast > outbox_.front().until;
        std::string why;
        if (!modem_ || !modem_->messaging) why = "no modem that can send SMS";
        else if (!radio_) why = kRadioOff;
        else if (!late && reregistering()) return;
        else if (auto r = refusal(); !r.empty()) why = r;
        else if (late) why = std::format("not sent within {} s", kSendWithin / 1s);
        Outgoing next = std::move(outbox_.front());
        outbox_.pop_front();
        if (!why.empty()) {
            sms_out(std::move(next.sms), why);
            continue;
        }
        sending_ = next.sms.id;
        invoke(modem_->path, kMessaging, "Create",
               [out = next.sms](sd_bus_message* m) {
                   return sd_bus_message_append(m, "a{sv}", 3, "number", "s", out.peer.c_str(), "text", "s", out.text.c_str(),
                                                "delivery-report-request", "b", 1);
               },
               [this, out = next.sms, until = next.until](sd_bus_message* m, const sd_bus_error* e) mutable {
                   const char* p = nullptr;
                   if (e || sd_bus_message_read_basic(m, 'o', &p) < 0) {
                       sending_.clear();
                       sms_out(std::move(out), e ? err_text(e) : "ModemManager did not create the message");
                       return send_next();
                   }
                   std::string path = p;
                   std::println("phone-telephonyd: sms {} out: sending ({})", out.id, path);
                   std::fflush(stdout);
                   auto left = std::chrono::ceil<std::chrono::microseconds>(until - loop_.now()).count();
                   auto timeout = std::clamp<std::uint64_t>(left > 0 ? left : 0, 5'000'000, kNetworkTimeout);
                   invoke(path, kSms, "Send", {}, [this, path, out, began = loop_.now()](sd_bus_message*, const sd_bus_error* e) mutable {
                       sending_.clear();
                       if (!e) {
                           std::println("phone-telephonyd: sms {} out: sent ({}, {} s)", out.id, path,
                                        std::chrono::duration_cast<std::chrono::seconds>(loop_.now() - began).count());
                           std::fflush(stdout);
                       }
                       sms_out(out, e ? err_text(e) : "");
                       if (e || !modem_) {
                           delete_sms(path);
                       } else {
                           // A report may never come (the recipient's phone
                           // stays off for days): the oldest wait gives way.
                           if (reports_.size() >= 64) {
                               delete_sms(reports_.begin()->first);
                               reports_.erase(reports_.begin());
                           }
                           out.state = "sent";
                           reports_[path] = out;
                       }
                       send_next();
                   }, timeout);
               });
    }
}

void MmModem::sms_out(Sms out, const std::string& why) {
    if (!why.empty()) warn(std::format("SMS {} not sent: {}", out.id, why));
    out.state = why.empty() ? "sent" : "failed";
    if (ev_.sms) ev_.sms(out);
}

void MmModem::delivery_report(const std::string& path, const Props& props) {
    std::string state = mm::delivery(num(props, "DeliveryState", 0x100));
    if (state.empty()) return;
    Sms s = reports_[path];
    reports_.erase(path);
    s.state = state;
    if (ev_.sms) ev_.sms(s);
    delete_sms(path);
}

Result MmModem::unlock(std::string_view pin, std::string_view puk) {
    if (!modem_ || modem_->state != mm::ModemLocked || modem_->sim.empty() || modem_->sim == "/")
        return std::unexpected("the SIM is not locked");
    if (!valid_pin(pin) || (!puk.empty() && (puk.size() != 8 || !valid_pin(puk)))) return std::unexpected("a PIN is 4-8 digits, a PUK 8");
    std::string p(pin), k(puk);
    invoke(modem_->sim, kSim, k.empty() ? "SendPin" : "SendPuk",
           [p, k](sd_bus_message* m) {
               return k.empty() ? sd_bus_message_append(m, "s", p.c_str()) : sd_bus_message_append(m, "ss", k.c_str(), p.c_str());
           },
           [this](sd_bus_message*, const sd_bus_error* e) {
               if (ev_.unlock) ev_.unlock(e ? err_text(e) : "");
           }, kNetworkTimeout);
    return {};
}

Result MmModem::set_pin_lock(std::string_view pin, bool on) {
    if (!modem_ || modem_->sim.empty() || modem_->sim == "/") return std::unexpected("no SIM");
    if (modem_->state == mm::ModemLocked) return std::unexpected(kSimLocked);
    if (!valid_pin(pin)) return std::unexpected("a PIN is 4-8 digits");
    std::string p(pin);
    invoke(modem_->sim, kSim, "EnablePin",
           [p, on](sd_bus_message* m) { return sd_bus_message_append(m, "sb", p.c_str(), on ? 1 : 0); },
           [this](sd_bus_message*, const sd_bus_error* e) {
               if (ev_.pin) ev_.pin(e ? err_text(e) : "");
           }, kNetworkTimeout);
    return {};
}

Result MmModem::change_pin(std::string_view pin, std::string_view new_pin) {
    if (!modem_ || modem_->sim.empty() || modem_->sim == "/") return std::unexpected("no SIM");
    if (modem_->state == mm::ModemLocked) return std::unexpected(kSimLocked);
    if (!(modem_->facility_locks & 1)) return std::unexpected("turn the PIN lock on first");
    if (!valid_pin(pin) || !valid_pin(new_pin)) return std::unexpected("a PIN is 4-8 digits");
    std::string p(pin), n(new_pin);
    invoke(modem_->sim, kSim, "ChangePin",
           [p, n](sd_bus_message* m) { return sd_bus_message_append(m, "ss", p.c_str(), n.c_str()); },
           [this](sd_bus_message*, const sd_bus_error* e) {
               if (ev_.pin) ev_.pin(e ? err_text(e) : "");
           }, kNetworkTimeout);
    return {};
}

void MmModem::fetch_sms(const std::string& path) {
    if (delivered_.contains(path)) return;
    invoke(path, kProps, "GetAll", iface_arg(kSms), [this, path](sd_bus_message* m, const sd_bus_error* e) {
        if (!modem_ || delivered_.contains(path)) return;
        Props p;
        int r = e ? 0 : read_props(m, p);
        if (e || r < 0) {
            sms_unread(path, e ? err_text(e) : std::strerror(-r), unexported(e));
            return;
        }
        sms_tries_.erase(path);
        long long state = num(p, "State");
        if (state == mm::SmsReceiving) {
            if (receiving_.insert(path).second) {
                std::println("phone-telephonyd: sms {}: receiving, its other parts to come (storage {})", path,
                             mm::sms_storage(num(p, "Storage")));
                std::fflush(stdout);
            }
            return;
        }
        if (state != mm::SmsReceived) return;
        delivered_.insert(path);
        receiving_.erase(path);
        // A delivery report ModemManager did not match to a message it sent.
        if (num(p, "PduType") == mm::PduStatusReport) {
            delete_sms(path);
            return;
        }
        std::string from = text(p, "Number") ? *text(p, "Number") : "";
        std::string body = text(p, "Text") ? *text(p, "Text") : "";
        std::string at = text(p, "Timestamp") ? *text(p, "Timestamp") : "";
        // An 8-bit message (a WAP push) has Data instead of Text; Class is
        // the message class, -1 when the network gave none.
        std::string data = text(p, "Data") ? *text(p, "Data") : "";
        int cls = static_cast<int>(num(p, "Class", -1));
        std::string id = mm::stable_id('m', from + '\x1f' + at + '\x1f' + body + (data.empty() ? "" : '\x1f' + data));
        unacked_sms_[id] = path;
        std::println("phone-telephonyd: sms {} in: received ({}, storage {}{}{})", id, path, mm::sms_storage(num(p, "Storage")),
                     cls >= 0 ? std::format(", class {}", cls) : "", data.empty() ? "" : ", 8-bit data");
        std::fflush(stdout);
        if (ev_.sms)
            ev_.sms(Sms{.id = id, .peer = from, .dir = "in", .text = body, .at = mm::sms_time(at, unix_now()), .data = data, .sms_class = cls});
    });
}

// Gone: deleted, or a disabled modem's (ModemManager drops its list then
// and leaves Messages as it was).
void MmModem::sms_unread(const std::string& path, const std::string& why, bool gone) {
    int tries = ++sms_tries_[path];
    if (gone || tries >= kSmsTries) {
        sms_tries_.erase(path);
        if (!gone) warn(std::format("sms {}: cannot read it: {}; it stays on the modem until ModemManager lists it again", path, why));
        return;
    }
    auto wait = kSmsRetryFirst * (1 << (tries - 1));
    warn(std::format("sms {}: cannot read it: {}; again in {} s", path, why, wait.count()));
    loop_.after(wait, [this, path, modem = modem_->path] {
        if (modem_ && modem_->path == modem && sms_tries_.contains(path)) fetch_sms(path);
    });
}

void MmModem::ack_sms(std::string_view id) {
    auto it = unacked_sms_.find(std::string(id));
    if (it == unacked_sms_.end()) return;
    std::string path = it->second;
    unacked_sms_.erase(it);
    delete_sms(path, std::string(id));
}

// Only once phone-smsd has a message: the modem's storage (often the SIM's
// few dozen slots) would otherwise fill up and stop taking new ones.
void MmModem::delete_sms(const std::string& path, const std::string& id) {
    if (!modem_) return;
    invoke(modem_->path, kMessaging, "Delete", object_arg(path),
           [this, path, id, modem = modem_->path](sd_bus_message*, const sd_bus_error* e) {
               if (e) return delete_failed(path, modem, e, [this, path, id] { delete_sms(path, id); });
               deleting_.erase(path);
               delivered_.erase(path);
               if (id.empty()) return;
               std::println("phone-telephonyd: sms {} in: deleted from the modem ({})", id, path);
               std::fflush(stdout);
           });
}

// A Delete ModemManager could not do (the modem busy) is asked again while
// the modem is the same. One of an object it does not have is not: deleted
// already, or dropped with its list as the modem was disabled (a message
// comes again under another path as the modem is enabled).
void MmModem::delete_failed(const std::string& path, const std::string& modem, const sd_bus_error* e,
                            std::function<void()> again) {
    if (!modem_ || modem_->path != modem) return;
    if (e->name && std::string_view(e->name) == kNotFound) {
        deleting_.erase(path);
        warn(std::format("deleting {} from the modem: {}", path, err_text(e)));
        return;
    }
    Deleting& d = deleting_[path];
    auto wait = retry_wait(d.wait);
    d.gen = ++delete_gen_;
    warn(std::format("deleting {} from the modem: {}; again in {} s", path, err_text(e), wait / 1s));
    loop_.after(wait, [this, path, modem, gen = d.gen, again = std::move(again)] {
        auto it = deleting_.find(path);
        if (modem_ && modem_->path == modem && it != deleting_.end() && it->second.gen == gen) again();
    });
}

// ETWS (4352-4359) and CMAS / EU-Alert (4370-4400); a modem may listen to
// none of them until told.
void MmModem::set_cb_channels() {
    invoke(modem_->path, kCellBroadcast, "SetChannels",
           [](sd_bus_message* m) { return sd_bus_message_append(m, "a(uu)", 2, 4352u, 4359u, 4370u, 4400u); },
           logged("choosing the cell broadcast channels"));
}

void MmModem::fetch_cbm(const std::string& path) {
    if (cbm_seen_.contains(path)) return;
    invoke(path, kProps, "GetAll", iface_arg(kCbm), [this, path](sd_bus_message* m, const sd_bus_error* e) {
        if (!modem_ || cbm_seen_.contains(path)) return;
        Props p;
        int r = e ? 0 : read_props(m, p);
        if (e || r < 0) {
            cbm_unread(path, e ? err_text(e) : std::strerror(-r), unexported(e));
            return;
        }
        cbm_waits_.erase(path);
        long long state = num(p, "State");
        if (state == mm::CbmReceiving) {
            cbm_receiving_.insert(path);
            return;
        }
        if (state != mm::CbmReceived) return;
        cbm_seen_.insert(path);
        int channel = static_cast<int>(num(p, "Channel"));
        int serial = static_cast<int>((num(p, "MessageCode") << 4) | (num(p, "Update") & 0xf));
        std::string body = text(p, "Text") ? *text(p, "Text") : "";
        std::string id = mm::stable_id('b', std::format("{}\x1f{}\x1f{}", channel, serial, body));
        unacked_cbm_[id] = path;
        if (ev_.cb) ev_.cb(Cb{.id = id, .channel = channel, .serial = serial, .text = body, .at = unix_now()});
    });
}

// A cell broadcast is in no storage that ModemManager lists again (1.24
// keeps it in memory until it is deleted or the modem is next enabled):
// one it could not give is asked for again as a message is, after 1, 2, 4
// and 8 s, and then on, twice as long each time up to kRetryMax, until it
// is read or gone.
void MmModem::cbm_unread(const std::string& path, const std::string& why, bool gone) {
    if (gone) {
        cbm_waits_.erase(path);
        warn(std::format("cell broadcast {}: cannot read it: {}; ModemManager no longer has it", path, why));
        return;
    }
    auto wait = retry_wait(cbm_waits_[path], kSmsRetryFirst);
    warn(std::format("cell broadcast {}: cannot read it: {}; again in {} s", path, why, wait / 1s));
    loop_.after(wait, [this, path, modem = modem_->path] {
        if (modem_ && modem_->path == modem && cbm_waits_.contains(path)) fetch_cbm(path);
    });
}

void MmModem::ack_cb(std::string_view id) {
    auto it = unacked_cbm_.find(std::string(id));
    if (it == unacked_cbm_.end() || !modem_) return;
    std::string path = it->second;
    unacked_cbm_.erase(it);
    delete_cbm(path);
}

void MmModem::delete_cbm(const std::string& path) {
    if (!modem_) return;
    invoke(modem_->path, kCellBroadcast, "Delete", object_arg(path),
           [this, path, modem = modem_->path](sd_bus_message*, const sd_bus_error* e) {
               if (e) return delete_failed(path, modem, e, [this, path] { delete_cbm(path); });
               deleting_.erase(path);
               cbm_seen_.erase(path);
           });
}

void MmModem::ussd_initiate(std::string_view code, UssdReply done) {
    if (!valid_ussd(code)) return done(std::unexpected("invalid code"));
    if (!modem_ || !modem_->ussd) return done(std::unexpected("no modem that can send USSD"));
    if (modem_->state == mm::ModemLocked) return done(std::unexpected(kSimLocked));
    if (!on_network()) return done(std::unexpected(kNoNetwork));
    if (modem_->ussd_busy || modem_->ussd_waiting) return done(std::unexpected("ussd session open"));
    ussd_request("Initiate", std::string(code), std::move(done));
}

void MmModem::ussd_respond(std::string_view response, UssdReply done) {
    if (!modem_ || !modem_->ussd_waiting || modem_->ussd_busy) return done(std::unexpected("no ussd session"));
    ussd_request("Respond", std::string(response), std::move(done));
}

Result MmModem::ussd_cancel() {
    if (!modem_ || !modem_->ussd) return {};
    Device& d = *modem_;
    bool open = d.ussd_waiting || d.ussd_busy || d.ussd_state == mm::UssdActive || d.ussd_state == mm::UssdUserResponse;
    d.ussd_waiting = false;
    if (open) invoke(d.path, kUssd, "Cancel", {}, logged("cancelling USSD"));
    return {};
}

// Initiate and Respond answer with the network's text. Whether the network
// then waits for a reply is the session's State, read once more because its
// PropertiesChanged may come after the answer.
void MmModem::ussd_request(const char* member, std::string arg, UssdReply done) {
    std::string path = modem_->path;
    modem_->ussd_busy = true;
    modem_->ussd_waiting = false;
    invoke(path, kUssd, member, [arg](sd_bus_message* m) { return sd_bus_message_append(m, "s", arg.c_str()); },
           [this, path, done](sd_bus_message* m, const sd_bus_error* e) {
               const char* reply = nullptr;
               if (e || sd_bus_message_read_basic(m, 's', &reply) < 0) {
                   if (modem_ && modem_->path == path) modem_->ussd_busy = false;
                   return done(std::unexpected(err_text(e)));
               }
               invoke(path, kProps, "Get", [](sd_bus_message* m) { return sd_bus_message_append(m, "ss", kUssd, "State"); },
                      [this, path, done, answer = std::string(reply)](sd_bus_message* m, const sd_bus_error* e) {
                          bool ours = modem_ && modem_->path == path;
                          std::uint32_t state = 0;
                          if (e || sd_bus_message_read(m, "v", "u", &state) < 0) state = ours ? modem_->ussd_state : 0;
                          bool waiting = ours && state == mm::UssdUserResponse;
                          if (ours) {
                              modem_->ussd_busy = false;
                              modem_->ussd_waiting = waiting;
                          }
                          done(Ussd{waiting ? "input" : "done", answer});
                      });
           }, kNetworkTimeout);
}

void MmModem::at(const std::string& path, std::string command, unsigned seconds, AtReply done) {
    invoke(path, kModem, "Command",
           [command, seconds](sd_bus_message* m) { return sd_bus_message_append(m, "su", command.c_str(), seconds); },
           [done](sd_bus_message* m, const sd_bus_error* e) {
               const char* reply = nullptr;
               if (e || sd_bus_message_read_basic(m, 's', &reply) < 0) return done(std::unexpected(err_text(e)));
               done(std::string(reply));
           },
           (seconds + 5) * 1'000'000ULL);
}

// UCS2 gets names in any script; the character set ModemManager chose goes
// back once the book is read, whatever the outcome.
void MmModem::sim_contacts(SimContactsReply done) {
    if (!modem_) return done(std::unexpected("no modem"));
    if (modem_->state == mm::ModemLocked) return done(std::unexpected(kSimLocked));
    if (!book_program_.empty()) {
        auto read = [done = std::move(done)](bool ok, std::string out) { done(sim_book_reading(ok, out)); };
        return run_program(loop_, {book_program_}, kBookTimeout, std::move(read), kBookOutput);
    }
    struct Read {
        std::string path, charset;
        bool ucs2 = false;
        SimContactsReply done;
    };
    auto r = std::make_shared<Read>(Read{modem_->path, {}, false, std::move(done)});
    auto finish = [this, r](std::expected<std::vector<SimContact>, std::string> out) {
        if (!r->ucs2 || r->charset.empty() || r->charset == "UCS2") return r->done(std::move(out));
        at(r->path, std::format("AT+CSCS=\"{}\"", r->charset), 10, [r, out = std::move(out)](auto back) mutable {
            if (!back) warn(std::format("restoring the modem's character set: {}", back.error()));
            r->done(std::move(out));
        });
    };
    at(r->path, "AT+CSCS?", 10, [this, r, finish](auto cs) {
        if (!cs) return r->done(std::unexpected(std::format("the modem takes no AT commands (ModemManager needs --debug): {}", cs.error())));
        r->charset = cscs_charset(*cs);
        at(r->path, "AT+CSCS=\"UCS2\"", 10, [this, r, finish](auto u) {
            r->ucs2 = u.has_value();
            at(r->path, "AT+CPBS=\"SM\"", 10, [this, r, finish](auto s) {
                if (!s) return finish(std::unexpected(std::format("no SIM phone book: {}", s.error())));
                at(r->path, "AT+CPBR=?", 10, [this, r, finish](auto range) {
                    if (!range) return finish(std::unexpected(std::format("reading the phone book's size: {}", range.error())));
                    auto span = cpbr_range(*range);
                    if (!span) return finish(std::unexpected(std::format("the phone book's size: '{}'", *range)));
                    at(r->path, std::format("AT+CPBR={},{}", span->first, span->second), 60, [r, finish](auto book) {
                        if (!book) {
                            // An empty book is +CME ERROR: 22 on some modems.
                            std::string e = book.error();
                            std::ranges::transform(e, e.begin(), [](unsigned char c) { return std::tolower(c); });
                            if (e.find("not found") != std::string::npos) return finish(std::vector<SimContact>{});
                            return finish(std::unexpected(std::format("reading the phone book: {}", book.error())));
                        }
                        finish(parse_cpbr(*book, r->ucs2));
                    });
                });
            });
        });
    });
}

// What the network sends by itself comes as property changes; replies to
// Initiate and Respond come back from those calls instead.
void MmModem::ussd_changed(const Props& p) {
    Device& d = *modem_;
    if (auto* t = text(p, "NetworkNotification"); t && !t->empty() && ev_.ussd) ev_.ussd(Ussd{"notify", *t});
    if (auto* t = text(p, "NetworkRequest"); t && !t->empty() && !d.ussd_busy) {
        d.ussd_waiting = true;
        if (ev_.ussd) ev_.ussd(Ussd{"input", *t});
    } else if (p.contains("State") && d.ussd_state == mm::UssdIdle && !d.ussd_busy) {
        ussd_ended();
    }
}

void MmModem::ussd_ended() {
    if (!modem_ || !modem_->ussd_waiting) return;
    modem_->ussd_waiting = false;
    if (ev_.ussd) ev_.ussd(Ussd{"done", ""});
}

void MmModem::uicc_open(std::string aid, UiccReply done) {
    if (card_out_ || sim_absent()) return done(std::unexpected(kNoSim));
    uicc_.open(std::move(aid), std::move(done));
}

void MmModem::uicc_dir(RecordsReply done) {
    if (card_out_ || sim_absent()) return done(std::unexpected(kNoSim));
    uicc_dir_.dir(std::move(done));
}

void MmModem::uicc_gone() {
    ++ecc_gen_;
    uicc_ecc_.drop();
    uicc_dir_.drop();
    if (uicc_.drop() && ev_.uicc) ev_.uicc();
}

}  // namespace tel
