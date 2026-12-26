#include "radio.hpp"

#include <sys/socket.h>
#include <sys/un.h>
#include <unistd.h>

#include <algorithm>
#include <cerrno>
#include <cstdio>
#include <cstring>
#include <format>
#include <print>
#include <set>
#include <utility>

namespace tel {

using namespace std::chrono_literals;

namespace radio {

std::string message(Kind kind, Service service, std::uint32_t code, std::string_view parcel) {
    std::string m(kHeader, '\0');
    m[0] = static_cast<char>(kind);
    m[1] = static_cast<char>(service);
    for (int i = 0; i < 4; ++i) m[4 + i] = static_cast<char>((code >> (8 * i)) & 0xff);
    m.append(parcel);
    return m;
}

namespace {

// How many of the four thresholds (dBm, rising) a reading reaches.
int level(int dbm, const std::array<int, 4>& thresholds) {
    return static_cast<int>(std::ranges::count_if(thresholds, [dbm](int t) { return dbm >= t; }));
}

int asu_level(int asu, const std::array<int, 4>& thresholds) {
    return asu >= 0 && asu <= 31 ? level(-113 + 2 * asu, thresholds) : -1;
}

int rscp_level(int rscp, const std::array<int, 4>& thresholds) {
    return rscp >= 0 && rscp <= 96 ? level(rscp - 120, thresholds) : -1;
}

// A reading in dBm times -1 within what the HAL allows for it.
int negated_level(int v, int least, int most, const std::array<int, 4>& thresholds) {
    return v >= least && v <= most ? level(-v, thresholds) : -1;
}

// A nested parcelable's fields, the first n int32s, the rest skipped.
template <size_t N>
std::array<int, N> ints(aidl::Reader& r, std::array<int, N> v) {
    size_t end = r.begin();
    for (auto& x : v)
        if (r.more(end)) x = r.i32();
    r.done(end);
    return v;
}

}  // namespace

Signal read_signal(aidl::Reader& r) {
    Signal s;
    size_t end = r.begin();
    if (r.more(end)) s.gsm = ints<1>(r, {s.gsm})[0];
    if (r.more(end)) s.cdma = ints<1>(r, {s.cdma})[0];
    if (r.more(end)) s.evdo = ints<1>(r, {s.evdo})[0];
    if (r.more(end)) s.lte_rsrp = ints<2>(r, {0, s.lte_rsrp})[1];
    if (r.more(end)) s.tdscdma_rscp = ints<3>(r, {0, 0, s.tdscdma_rscp})[2];
    if (r.more(end)) {
        auto w = ints<3>(r, {s.wcdma, 0, s.wcdma_rscp});
        s.wcdma = w[0], s.wcdma_rscp = w[2];
    }
    if (r.more(end)) s.nr_rsrp = ints<1>(r, {s.nr_rsrp})[0];
    r.done(end);
    return s;
}

std::string rat_name(int rat) {
    switch (rat) {
    case 1: case 2: case 4: case 5: case 6: case 16: return "2G";
    case 3: case 7: case 8: case 9: case 10: case 11: case 12: case 13: case 15: case 17: return "3G";
    case 14: case 19: return "4G";
    case 20: return "5G";
    default: return "";
    }
}

int bars(const Signal& s, std::string_view rat) {
    int lte = negated_level(s.lte_rsrp, 43, 140, {-128, -118, -108, -98});
    int nr = negated_level(s.nr_rsrp, 43, 140, {-110, -90, -80, -65});
    int wcdma = asu_level(s.wcdma, {-112, -106, -102, -97});
    if (wcdma < 0) wcdma = rscp_level(s.wcdma_rscp, {-115, -105, -95, -85});
    int tdscdma = rscp_level(s.tdscdma_rscp, {-110, -97, -73, -49});
    int cdma = negated_level(s.cdma, 1, 120, {-100, -95, -85, -75});
    int evdo = negated_level(s.evdo, 1, 120, {-105, -90, -75, -65});
    int gsm = asu_level(s.gsm, {-107, -103, -97, -89});
    int bars = -1;
    if (rat == "5G") bars = nr >= 0 ? nr : lte;
    else if (rat == "4G") bars = lte;
    else if (rat == "3G") bars = std::max({wcdma, tdscdma, evdo});
    else if (rat == "2G") bars = std::max(gsm, cdma);
    if (bars < 0) bars = std::max({lte, nr, wcdma, tdscdma, cdma, evdo, gsm});
    return std::max(bars, 0);
}

std::string error_name(int error) {
    switch (error) {
    case 0: return "NONE";
    case 1: return "RADIO_NOT_AVAILABLE";
    case 2: return "GENERIC_FAILURE";
    case 6: return "REQUEST_NOT_SUPPORTED";
    case 9: return "OP_NOT_ALLOWED_BEFORE_REG_TO_NW";
    case 11: return "SIM_ABSENT";
    case 37: return "NO_MEMORY";
    case 38: return "INTERNAL_ERR";
    case 39: return "SYSTEM_ERR";
    case 40: return "MODEM_ERR";
    case 41: return "INVALID_STATE";
    case 44: return "INVALID_ARGUMENTS";
    case 47: return "INVALID_CALL_ID";
    case 49: return "NETWORK_ERR";
    case 53: return "NETWORK_REJECT";
    case 54: return "OPERATION_NOT_ALLOWED";
    case 63: return "NO_NETWORK_FOUND";
    default: return std::format("RadioError {}", error);
    }
}

std::string end_reason(std::string_view dir, bool connected, bool hung_up, int cause) {
    if (hung_up) return dir == "in" && !connected ? "rejected" : "hangup";
    if (dir == "out" && !connected && (cause == kCauseBusy || cause == 21)) return "busy";
    if (dir == "in" && !connected) return "missed";
    switch (cause) {
    case kCauseNormal: case kCauseBusy: case 18: case 19: case 21: case 31: case 258: return "remote";
    case 247: case 248: case 254: case 255: case 256: case 259: case 261: case 1001: return connected ? "dropped" : "failed";
    default: return connected ? "remote" : "failed";
    }
}

std::string end_cause(int cause) {
    switch (cause) {
    case 248: case 253: case 254: case 255: case 261: return kCauseNoNetwork;
    default: return kCauseModem;
    }
}

}  // namespace radio

namespace {

constexpr std::array<const char*, radio::kServices> kNames{"IRadioModem",     "IRadioNetwork", "IRadioVoice",
                                                           "IRadioMessaging", "IRadioSim",     "IRadioData"};
// Messages waiting for a relay that does not read: past this many it is
// taken as gone.
constexpr size_t kMaxQueued = 256;

void journal(std::string_view what) {
    std::println("phone-telephonyd: radio HAL: {}", what);
    std::fflush(stdout);
}

// A call's progress for the journal, without the number.
void say(const Call& c) {
    std::println("phone-telephonyd: call {} {}: {}{}", c.id, c.dir, c.state, c.reason.empty() ? "" : " (" + c.reason + ")");
    std::fflush(stdout);
}

std::string call_state(int state) {
    switch (state) {
    case radio::kCallActive: return "active";
    case radio::kCallHolding: return "held";
    case radio::kCallDialing: return "dialing";
    case radio::kCallAlerting: return "alerting";
    default: return "incoming";
    }
}

bool numeric_plmn(std::string_view s) {
    return (s.size() == 5 || s.size() == 6) && std::ranges::all_of(s, [](char c) { return c >= '0' && c <= '9'; });
}

}  // namespace

RadioModem::RadioModem(Loop& loop, Events events, std::string socket)
    : loop_(loop), ev_(std::move(events)), path_(std::move(socket)) {}

RadioModem::~RadioModem() {
    if (fd_ < 0) return;
    loop_.unwatch(fd_);
    ::close(fd_);
}

void RadioModem::after(std::chrono::milliseconds delay, std::function<void()> task) {
    loop_.after(delay, [alive = std::weak_ptr<int>(alive_), task = std::move(task)] {
        if (!alive.expired()) task();
    });
}

void RadioModem::start() {
    connect();
}

void RadioModem::connect() {
    sockaddr_un a{};
    a.sun_family = AF_UNIX;
    if (path_.empty() || path_.size() >= sizeof(a.sun_path)) {
        journal(std::format("no relay socket ('{}' is not a socket path): no modem", path_));
        return;
    }
    std::memcpy(a.sun_path, path_.c_str(), path_.size() + 1);
    int fd = ::socket(AF_UNIX, SOCK_SEQPACKET | SOCK_CLOEXEC | SOCK_NONBLOCK, 0);
    if (fd < 0 || ::connect(fd, reinterpret_cast<sockaddr*>(&a), sizeof(a)) < 0) {
        int e = errno;
        if (fd >= 0) ::close(fd);
        if (!warned_)
            journal(std::format("no relay on {} ({}): no modem until it is there; looking again in {} s, then less often", path_,
                                std::strerror(e), retry_in_.count() / 1000));
        warned_ = true;
        return retry();
    }
    fd_ = fd;
    warned_ = false;
    retry_in_ = kRetryFirst;
    journal(std::format("connected to the relay on {}", path_));
    loop_.watch(fd_, [this] { readable(); });
}

void RadioModem::retry() {
    auto wait = retry_in_;
    retry_in_ = std::min(retry_in_ * 2, kRetryMost);
    after(wait, [this] {
        if (fd_ < 0) connect();
    });
}

void RadioModem::readable() {
    if (in_.size() != radio::kMaxMessage + 1) in_.resize(radio::kMaxMessage + 1);
    while (fd_ >= 0) {
        ssize_t n = ::recv(fd_, in_.data(), in_.size(), MSG_DONTWAIT | MSG_TRUNC);
        if (n < 0 && errno == EINTR) continue;
        if (n < 0 && (errno == EAGAIN || errno == EWOULDBLOCK)) return;
        if (n < 0) return lost(std::strerror(errno));
        if (n == 0) return lost("the relay closed the connection");
        if (static_cast<size_t>(n) > radio::kMaxMessage) return lost(std::format("a message of {} bytes", n));
        receive(std::string_view(in_.data(), static_cast<size_t>(n)));
        if (!bad_.empty()) return lost(std::exchange(bad_, {}));
    }
}

void RadioModem::malformed(std::string why) {
    if (!bad_.empty()) return;
    bad_ = std::move(why);
    after(0ms, [this] {
        if (!bad_.empty()) lost(std::exchange(bad_, {}));
    });
}

void RadioModem::send(radio::Kind kind, radio::Service service, std::uint32_t code, const std::string& parcel) {
    if (fd_ < 0 || !bad_.empty()) return;
    if (out_.size() >= kMaxQueued) return malformed("the relay takes no more messages");
    out_.push_back(radio::message(kind, service, code, parcel));
    flush();
}

void RadioModem::flush() {
    while (!out_.empty()) {
        ssize_t n = ::send(fd_, out_.front().data(), out_.front().size(), MSG_DONTWAIT | MSG_NOSIGNAL);
        if (n < 0 && errno == EINTR) continue;
        if (n < 0 && (errno == EAGAIN || errno == EWOULDBLOCK)) break;
        if (n < 0) {
            out_.clear();
            return malformed(std::strerror(errno));
        }
        out_.pop_front();
    }
    if (out_.empty()) loop_.unwatch_writable(fd_);
    else loop_.watch_writable(fd_, [this] { flush(); });
}

void RadioModem::lost(const std::string& why) {
    if (fd_ < 0) return;
    journal(std::format("lost the relay ({}): no modem until it is back", why));
    loop_.unwatch(fd_);
    ::close(fd_);
    fd_ = -1;
    out_.clear();
    bad_.clear();
    went_down();
    retry();
}

void RadioModem::receive(std::string_view msg) {
    if (msg.size() < radio::kHeader) return malformed("a message shorter than its header");
    auto kind = static_cast<std::uint8_t>(msg[0]);
    auto service = static_cast<std::uint8_t>(msg[1]);
    std::uint32_t code = 0;
    for (int i = 0; i < 4; ++i) code |= std::uint32_t{static_cast<std::uint8_t>(msg[4 + i])} << (8 * i);
    if (msg[2] || msg[3] || service >= radio::kServices)
        return malformed(std::format("a message for service {} that is not one", service));
    aidl::Reader r(msg.substr(radio::kHeader));
    auto s = static_cast<radio::Service>(service);
    switch (kind) {
    case radio::kUp: return went_up(r);
    case radio::kDown:
        journal(std::format("{} died", kNames[s]));
        return went_down();
    case radio::kResponse: return response(s, code, r);
    case radio::kIndication: return indication(s, code, r);
    default: return malformed(std::format("a message of kind {}", kind));
    }
}

void RadioModem::went_up(aidl::Reader& r) {
    std::array<int, radio::kServices> versions{};
    for (auto& v : versions) v = r.i32();
    if (!r.ok()) return malformed("an up message without the services' versions");
    std::string said;
    for (size_t i = 0; i < radio::kServices; ++i)
        said += std::format("{}{} {}", i ? ", " : "", kNames[i], versions[i] > 0 ? std::to_string(versions[i]) : "none");
    journal("up: " + said);
    if (up_) went_down();
    if (versions[radio::kModem] <= 0 || versions[radio::kNetwork] <= 0 || versions[radio::kVoice] <= 0) {
        journal("without IRadioModem, IRadioNetwork and IRadioVoice there is no modem");
        return;
    }
    up_ = true;
    poll_network();
    poll_calls();
    emit_status();
}

void RadioModem::went_down() {
    up_ = false;
    powering_ = polling_calls_ = poll_again_ = asking_cause_ = false;
    radio_state_ = -1;
    voice_reg_ = data_reg_ = voice_rat_ = data_rat_ = 0;
    op_long_.clear(), op_short_.clear(), op_numeric_.clear();
    signal_ = {};
    waiting_.clear();
    std::vector<std::string> ids;
    for (const auto& [id, l] : lines_) ids.push_back(id);
    for (const auto& id : ids) {
        const Line& l = lines_.at(id);
        bool missed = l.call.dir == "in" && !l.call.connected;
        end(id, l.hung_up ? radio::end_reason(l.call.dir, l.call.connected != 0, true, 0) : missed ? "missed" : "dropped");
    }
    emit_status();
}

void RadioModem::response(radio::Service service, std::uint32_t code, aidl::Reader& r) {
    if (code == radio::kAcknowledgeRequest[service]) return;
    size_t end = r.begin();
    int type = 0, serial = 0, error = 0;
    if (r.more(end)) type = r.i32();
    if (r.more(end)) serial = r.i32();
    if (r.more(end)) error = r.i32();
    r.done(end);
    if (!r.ok()) return malformed(std::format("response {} of {} without its RadioResponseInfo", code, kNames[service]));
    if (type == radio::kSolicitedAckExp) send(radio::kCall, service, radio::kResponseAcknowledgement[service], {});
    auto it = waiting_.find(serial);
    if (it == waiting_.end() || it->second.service != service || it->second.code != code) return;
    Handler done = std::move(it->second.done);
    waiting_.erase(it);
    if (done) done(error, r);
}

void RadioModem::indication(radio::Service service, std::uint32_t code, aidl::Reader& r) {
    int type = r.i32();
    if (!r.ok()) return malformed(std::format("indication {} of {} without its type", code, kNames[service]));
    if (type == radio::kUnsolicitedAckExp) send(radio::kCall, service, radio::kResponseAcknowledgement[service], {});
    if (!up_) return;
    if (service == radio::kModem) {
        if (code == radio::modem::radioStateChanged) {
            int state = r.i32();
            if (!r.ok()) return malformed("radioStateChanged without the state");
            return radio_state(state);
        }
        if (code == radio::modem::rilConnected) return power(radio_, false);
        if (code == radio::modem::modemReset) {
            std::string why = r.str();
            if (!r.ok()) return malformed("modemReset without the reason");
            journal(std::format("the modem reset: {}", why));
        }
        return;
    }
    if (service == radio::kNetwork) {
        if (code == radio::network::networkStateChanged || code == radio::network::voiceRadioTechChanged) return poll_network();
        if (code == radio::network::currentSignalStrength) {
            radio::Signal s = radio::read_signal(r);
            if (!r.ok()) return malformed("currentSignalStrength without a SignalStrength");
            signal_ = s;
            emit_status();
        }
        return;
    }
    if (service == radio::kVoice && (code == radio::voice::callStateChanged || code == radio::voice::callRing)) poll_calls();
}

void RadioModem::request(radio::Service service, std::uint32_t code, std::uint32_t response,
                         const std::function<void(aidl::Writer&)>& args, Handler done) {
    if (!up_) return;
    serial_ = serial_ == INT32_MAX ? 1 : serial_ + 1;
    aidl::Writer w;
    w.i32(serial_);
    if (args) args(w);
    waiting_[serial_] = Waiting{service, response, std::move(done)};
    send(radio::kCall, service, code, w.data());
}

void RadioModem::power(bool on, bool emergency) {
    powering_ = true;
    request(radio::kModem, radio::modem::setRadioPower, radio::modem::setRadioPowerResponse,
            [&](aidl::Writer& w) {
                w.boolean(on);
                w.boolean(emergency);  // forEmergencyCall
                w.boolean(emergency);  // preferredForEmergencyCall
            },
            [this, on](int error, aidl::Reader&) {
                powering_ = false;
                // Switched the other way while the modem was at it: a modem
                // whose radio stays where it was sends no radioStateChanged
                // to act on.
                if (on != radio_) {
                    bool sos = std::ranges::any_of(lines_, [](const auto& l) { return l.second.call.waiting == kWaitRadio; });
                    return power(radio_, sos);
                }
                if (!error && on && radio_state_ == radio::kStateOn) place_waiting();
                if (!error) return;
                std::string why = std::format("turning the radio {} failed: {}", on ? "on" : "off", radio::error_name(error));
                journal(why);
                if (!on) return;
                std::vector<std::string> ids;
                for (const auto& [id, l] : lines_)
                    if (l.call.waiting == kWaitRadio) ids.push_back(id);
                for (const auto& id : ids) end(id, "failed", why, kCauseModem);
            });
}

void RadioModem::radio_state(int state) {
    radio_state_ = state;
    journal(std::format("radio {}", state == radio::kStateOn ? "on" : state == radio::kStateOff ? "off" : "unavailable"));
    if (state != radio::kStateOn) {
        voice_reg_ = data_reg_ = voice_rat_ = data_rat_ = 0;
        signal_ = {};
    } else {
        poll_network();
    }
    bool sos = std::ranges::any_of(lines_, [](const auto& l) { return l.second.call.waiting == kWaitRadio; });
    if (state != radio::kStateUnavailable && (state == radio::kStateOn) != radio_ && !powering_) power(radio_, sos);
    if (state == radio::kStateOn && radio_) place_waiting();
    emit_status();
}

void RadioModem::place_waiting() {
    std::vector<std::string> ids;
    for (const auto& [id, l] : lines_)
        if (l.call.waiting == kWaitRadio) ids.push_back(id);
    for (const auto& id : ids) {
        Line& l = lines_.at(id);
        l.call.waiting.clear();
        emit_call(l);
        place(id);
    }
}

void RadioModem::poll_network() {
    if (!up_) return;
    auto reg = [this](bool voice) {
        return [this, voice](int error, aidl::Reader& r) {
            int state = 0, rat = 0;
            if (!error) {
                size_t end = r.begin();
                if (r.more(end)) state = r.i32();
                if (r.more(end)) rat = r.i32();
                r.done(end);
                if (!r.ok()) return malformed("a registration state that is not a RegStateResult");
            }
            (voice ? voice_reg_ : data_reg_) = state;
            (voice ? voice_rat_ : data_rat_) = rat;
            emit_status();
        };
    };
    request(radio::kNetwork, radio::network::getVoiceRegistrationState, radio::network::getVoiceRegistrationStateResponse, {},
            reg(true));
    request(radio::kNetwork, radio::network::getDataRegistrationState, radio::network::getDataRegistrationStateResponse, {},
            reg(false));
    request(radio::kNetwork, radio::network::getOperator, radio::network::getOperatorResponse, {},
            [this](int error, aidl::Reader& r) {
                std::string l, s, n;
                if (!error) {
                    l = r.str(), s = r.str(), n = r.str();
                    if (!r.ok()) return malformed("an operator that is not three strings");
                }
                op_long_ = std::move(l), op_short_ = std::move(s), op_numeric_ = std::move(n);
                emit_status();
            });
    request(radio::kNetwork, radio::network::getSignalStrength, radio::network::getSignalStrengthResponse, {},
            [this](int error, aidl::Reader& r) {
                if (error) return;
                radio::Signal s = radio::read_signal(r);
                if (!r.ok()) return malformed("a signal strength that is not a SignalStrength");
                signal_ = s;
                emit_status();
            });
}

void RadioModem::poll_calls() {
    if (!up_) return;
    if (polling_calls_) {
        poll_again_ = true;
        return;
    }
    polling_calls_ = true;
    request(radio::kVoice, radio::voice::getCurrentCalls, radio::voice::getCurrentCallsResponse, {},
            [this](int error, aidl::Reader& r) {
                polling_calls_ = false;
                if (error) journal(std::format("listing the calls failed: {}", radio::error_name(error)));
                else calls_listed(r);
                if (bad_.empty() && poll_again_) {
                    poll_again_ = false;
                    poll_calls();
                }
            });
}

void RadioModem::calls_listed(aidl::Reader& r) {
    struct Listed {
        int state = -1, index = 0;
        bool mt = false;
        std::string number;
    };
    std::vector<Listed> listed;
    std::int32_t n = r.count(8);
    for (std::int32_t i = 0; i < n && r.ok(); ++i) {
        Listed c;
        size_t end = r.begin();
        if (r.more(end)) c.state = r.i32();
        if (r.more(end)) c.index = r.i32();
        for (int skip = 0; skip < 2 && r.more(end); ++skip) r.i32();  // toa, isMpty
        if (r.more(end)) c.mt = r.boolean();
        for (int skip = 0; skip < 3 && r.more(end); ++skip) r.i32();  // als, isVoice, isVoicePrivacy
        if (r.more(end)) c.number = r.str();
        r.done(end);
        listed.push_back(std::move(c));
    }
    if (!r.ok()) return malformed("a call list that is not a Call[]");

    std::set<int> seen;
    for (const auto& c : listed) {
        if (c.index < 1 || c.state < radio::kCallActive || c.state > radio::kCallWaiting || !seen.insert(c.index).second) continue;
        Line* l = nullptr;
        for (auto& [id, x] : lines_)
            if (!x.gone && x.index == c.index) l = &x;
        if (!l && !c.mt)
            for (auto& [id, x] : lines_)
                if (!l && !x.gone && !x.index && x.sent) {
                    l = &x;
                    l->index = c.index;
                }
        if (!l) {
            std::string id = std::format("r{}", ++next_call_);
            l = &lines_[id];
            l->call = Call{.id = id, .number = c.number, .dir = c.mt ? "in" : "out", .started = unix_now()};
            l->index = c.index;
            l->sent = l->placed = true;
        }
        std::string state = call_state(c.state);
        if (state != l->call.state) {
            l->call.state = state;
            if (state == "active" && !l->call.connected) l->call.connected = unix_now();
            emit_call(*l);
        }
        if (l->hung_up && !l->asked) tell_hangup(*l);
    }

    std::vector<std::string> ended;
    bool ask = false;
    for (auto& [id, l] : lines_) {
        if (l.gone || (l.index && seen.contains(l.index)) || (!l.index && !l.placed)) continue;
        if (l.hung_up || (l.call.dir == "in" && !l.call.connected)) {
            ended.push_back(id);
            continue;
        }
        l.gone = true;
        l.index = 0;
        ask = true;
    }
    for (const auto& id : ended) {
        const Line& l = lines_.at(id);
        end(id, radio::end_reason(l.call.dir, l.call.connected != 0, l.hung_up, 0));
    }
    if (ask) ask_cause();
    follow_behind();
}

void RadioModem::ask_cause() {
    if (asking_cause_) return;
    asking_cause_ = true;
    request(radio::kVoice, radio::voice::getLastCallFailCause, radio::voice::getLastCallFailCauseResponse, {},
            [this](int error, aidl::Reader& r) {
                asking_cause_ = false;
                int cause = 0;
                if (!error) {
                    size_t end = r.begin();
                    if (r.more(end)) cause = r.i32();
                    r.done(end);
                    if (!r.ok()) return malformed("a fail cause that is not a LastCallFailCauseInfo");
                }
                std::vector<std::string> ids;
                for (const auto& [id, l] : lines_)
                    if (l.gone) ids.push_back(id);
                for (const auto& id : ids) {
                    const Line& l = lines_.at(id);
                    std::string reason = radio::end_reason(l.call.dir, l.call.connected != 0, false, cause);
                    if (reason != "failed") end(id, reason);
                    else end(id, reason, std::format("the modem ended the call (LastCallFailCause {})", cause), radio::end_cause(cause));
                }
            });
}

Status RadioModem::status() const {
    Status s{.backend = "android-radio"};
    s.radio = radio_, s.data = data_, s.data_roaming = data_roaming_, s.national_roaming = national_;
    if (!registered()) return s;
    auto in = [](int reg) { return reg == radio::kRegHome || reg == radio::kRegRoaming; };
    s.registered = true;
    s.rat = radio::rat_name(in(data_reg_) ? data_rat_ : voice_rat_);
    if (numeric_plmn(op_numeric_)) s.net_mcc = op_numeric_.substr(0, 3), s.net_mnc = op_numeric_.substr(3);
    s.op = !op_long_.empty() ? op_long_ : !op_short_.empty() ? op_short_ : op_numeric_;
    s.roaming = roaming_kind(voice_reg_ == radio::kRegRoaming || data_reg_ == radio::kRegRoaming, s.sim_mcc, s.net_mcc);
    s.signal = radio::bars(signal_, s.rat);
    return s;
}

bool RadioModem::registered() const {
    auto in = [](int reg) { return reg == radio::kRegHome || reg == radio::kRegRoaming; };
    return on() && radio_ && (in(voice_reg_) || in(data_reg_));
}

bool RadioModem::emergency_only() const {
    return voice_reg_ >= radio::kRegEmergencyLeast || data_reg_ >= radio::kRegEmergencyLeast;
}

void RadioModem::emit_status() {
    Status s = status();
    std::string now = json::dump(s.to_json());
    if (now == last_status_) return;
    last_status_ = std::move(now);
    if (ev_.status) ev_.status(s);
}

void RadioModem::emit_call(const Line& l) {
    say(l.call);
    if (ev_.call) ev_.call(l.call);
}

RadioModem::Line* RadioModem::find(std::string_view id) {
    auto it = lines_.find(std::string(id));
    return it == lines_.end() || it->second.gone ? nullptr : &it->second;
}

std::vector<Call> RadioModem::calls() const {
    std::vector<Call> out;
    for (const auto& [id, l] : lines_)
        if (!l.gone) out.push_back(l.call);
    return out;
}

std::expected<std::string, std::string> RadioModem::dial(std::string_view number) {
    if (!dialable(number, emergency_)) return std::unexpected(std::format("invalid number '{}'", number));
    bool sos = emergency_number(number, emergency_);
    if (!up_) return std::unexpected(kRadioDown);
    if (!radio_ && !sos) return std::unexpected(kRadioOff);
    if (!sos && !registered()) return std::unexpected(emergency_only() ? kEmergencyOnly : kNoNetwork);
    if (std::ranges::any_of(lines_, [](const auto& l) { return !l.second.hung_up; })) return std::unexpected(kRadioNotYet);
    std::string id = std::format("r{}", ++next_call_);
    Line& l = lines_[id];
    l.call = Call{.id = id, .number = std::string(number), .dir = "out", .state = "dialing", .started = unix_now(), .emergency = sos};
    if (!on() || !radio_) {
        l.call.waiting = kWaitRadio;
        journal(std::format("call {}: turning the radio on for it", id));
        if (!radio_) {
            radio_ = true;
            emit_status();
        }
        if (!powering_) power(true, true);
        emit_call(l);
        return id;
    }
    emit_call(l);
    place(id);
    return id;
}

void RadioModem::place(const std::string& id) {
    Line* l = find(id);
    if (!l || l->behind) return;
    if (!std::ranges::any_of(lines_, [](const auto& x) { return x.second.hung_up; })) return dial_out(*l);
    l->behind = true;
    journal(std::format("call {}: dialled once the call hung up before it is no longer listed", id));
    after(kHangupWait, [this, id] {
        if (Line* l = find(id); l && l->behind) follow_behind(true);
    });
}

void RadioModem::follow_behind(bool overdue) {
    if (!up_) return;
    std::vector<std::string> ids;
    bool ending = false, busy = false;
    for (const auto& [id, l] : lines_) {
        if (l.behind) ids.push_back(id);
        else if (l.hung_up) ending = true;
        else if (!l.gone) busy = true;
    }
    if (ids.empty() || (ending && !busy && !overdue)) return;
    for (const auto& id : ids) {
        if (busy) {
            end(id, "failed", "another call is up: the android-radio backend places one call at a time", kCauseModem);
            continue;
        }
        if (ending)
            journal(std::format("call {}: the call hung up before it is still listed after {} s; dialling all the same", id,
                                kHangupWait.count() / 1000));
        Line& l = lines_.at(id);
        l.behind = false;
        dial_out(l);
    }
}

void RadioModem::dial_out(Line& l) {
    l.sent = true;
    auto dial = [number = l.call.number](aidl::Writer& w) {
        size_t at = w.begin();
        w.str(number);
        w.i32(0);  // clir: the subscription's default
        w.i32(0);  // uusInfo: none
        w.end(at);
    };
    auto done = [this, id = l.call.id](int error, aidl::Reader&) {
        Line* l = find(id);
        if (!l) return;
        l->placed = true;
        if (error && l->hung_up) return end(id, "hangup");
        if (error) {
            bool network = error == 9 || error == 63;
            return end(id, "failed", std::format("the modem refused the call: {}", radio::error_name(error)),
                       network ? kCauseNoNetwork : kCauseModem);
        }
        poll_calls();
    };
    if (!l.call.emergency) {
        request(radio::kVoice, radio::voice::dial, radio::voice::dialResponse, dial, done);
        return;
    }
    request(radio::kVoice, radio::voice::emergencyDial, radio::voice::emergencyDialResponse,
            [&](aidl::Writer& w) {
                dial(w);
                w.i32(0);          // categories: unspecified
                w.i32(0);          // urns: none
                w.i32(0);          // routing: unknown, the modem's choice
                w.boolean(true);   // hasKnownUserIntentEmergency
                w.boolean(false);  // isTesting
            },
            done);
}

Result RadioModem::answer(std::string_view id) {
    Line* l = find(id);
    if (!l || l->call.state != "incoming") return std::unexpected("no such incoming call");
    if (lines_.size() > 1) return std::unexpected(kRadioNotYet);
    request(radio::kVoice, radio::voice::acceptCall, radio::voice::acceptCallResponse, {},
            [this, id = std::string(id)](int error, aidl::Reader&) {
                if (error) journal(std::format("call {}: answering failed: {}", id, radio::error_name(error)));
                poll_calls();
            });
    return {};
}

Result RadioModem::hangup(std::string_view id) {
    Line* l = find(id);
    if (!l) return std::unexpected("no such call");
    if (l->hung_up) return {};
    l->hung_up = true;
    if (!l->sent) end(std::string(id), "hangup");
    else if (l->index) tell_hangup(*l);
    return {};
}

void RadioModem::tell_hangup(Line& l) {
    l.asked = true;
    auto done = [this, id = l.call.id](int error, aidl::Reader&) {
        if (error) {
            journal(std::format("call {}: hanging up failed: {}", id, radio::error_name(error)));
            if (Line* l = find(id)) l->hung_up = l->asked = false;
        }
        poll_calls();
    };
    if (l.call.dir == "in" && l.call.state == "incoming") {
        request(radio::kVoice, radio::voice::rejectCall, radio::voice::rejectCallResponse, {}, done);
        return;
    }
    request(radio::kVoice, radio::voice::hangup, radio::voice::hangupConnectionResponse,
            [index = l.index](aidl::Writer& w) { w.i32(index); }, done);
}

void RadioModem::end(const std::string& id, std::string reason, std::string error, std::string cause) {
    auto it = lines_.find(id);
    if (it == lines_.end()) return;
    Call c = std::move(it->second.call);
    lines_.erase(it);
    c.state = "ended";
    c.waiting.clear();
    c.ended = unix_now();
    c.reason = std::move(reason);
    if (c.reason == "failed") c.error = std::move(error), c.cause = std::move(cause);
    say(c);
    if (ev_.call) ev_.call(c);
    follow_behind();
}

Result RadioModem::mute(std::string_view id, bool on) {
    Line* l = find(id);
    if (!l) return std::unexpected("no such call");
    if (l->call.muted == on) return {};
    l->call.muted = on;
    emit_call(*l);
    return {};
}

Result RadioModem::set_radio(bool on) {
    if (on == radio_) return {};
    if (!on && std::ranges::any_of(lines_, [](const auto& l) { return l.second.call.emergency; }))
        return std::unexpected("an emergency call is in progress");
    radio_ = on;
    journal(std::format("turning the radio {}", on ? "on" : "off"));
    if (up_ && !powering_) power(on, false);
    emit_status();
    return {};
}

Result RadioModem::set_data(bool on) {
    data_ = on;
    emit_status();
    return {};
}

Result RadioModem::set_data_roaming(bool on, bool national) {
    data_roaming_ = on, national_ = national;
    emit_status();
    return {};
}

}  // namespace tel
