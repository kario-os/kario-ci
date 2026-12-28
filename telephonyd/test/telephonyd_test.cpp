// Unit tests for the JSON codec and the telephony state machine, driven by the
// loop's fake clock. Run by `make test` (ctest).

#include <algorithm>
#include <atomic>
#include <cctype>
#include <cerrno>
#include <chrono>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <format>
#include <fstream>
#include <functional>
#include <print>
#include <ranges>
#include <sstream>
#include <string>
#include <string_view>
#include <thread>
#include <utility>
#include <vector>

#include <fcntl.h>
#include <signal.h>
#include <sys/file.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/un.h>
#include <sys/wait.h>
#include <unistd.h>

#include "backend.hpp"
#include "emergency.hpp"
#include "emergency_table.hpp"
#include "ims.hpp"
#include "json.hpp"
#include "loop.hpp"
#ifdef TEL_MODEMMANAGER
#include "mm.hpp"
#endif
#include "mm_state.hpp"
#include "modem.hpp"
#include "radio.hpp"
#include "run.hpp"
#include "server.hpp"
#include "service.hpp"
#include "statefile.hpp"
#ifdef TEL_SYSTEMD
#include "systemd.hpp"
#endif
#include "uicc_link.hpp"

using namespace std::chrono_literals;
using namespace std::string_view_literals;

static int failures = 0;

#define CHECK(cond)                                                          \
    do {                                                                     \
        if (!(cond)) {                                                       \
            std::println(stderr, "{}:{}: CHECK failed: {}", __FILE__, __LINE__, #cond); \
            ++failures;                                                      \
        }                                                                    \
    } while (0)

// The network the boot selftest sees: sim-network.json in the source tree.
static const tel::SimNetwork& network() {
    static const tel::SimNetwork net = [] {
        auto n = tel::SimNetwork::load(TEL_SIM_NETWORK);
        if (!n) {
            std::println(stderr, "{}", n.error());
            std::exit(EXIT_FAILURE);
        }
        return *n;
    }();
    return net;
}

static void test_json() {
    auto v = json::parse(R"({"a":[1,2.5,"x\u4e2d\n"],"b":true,"c":null,"d":{"e":"f"}})");
    CHECK(v.has_value());
    CHECK(v->find("a")->is_array());
    CHECK(std::get<json::Array>(*v->find("a"))[2] == json::Value("x\u4e2d\n"));
    CHECK(v->flag("b"));
    CHECK(v->find("d")->str("e") == "f");
    CHECK(json::dump(*json::parse(json::dump(*v))) == json::dump(*v));
    CHECK(json::dump(json::Object{{"n", 42}, {"s", "\u5f15\u53f7\""}}) == "{\"n\":42,\"s\":\"\u5f15\u53f7\\\"\"}");
    CHECK(!json::parse("{\"a\":").has_value());
    CHECK(!json::parse("[1,2] x").has_value());
}

static void test_calls_and_sms() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto state = [&] {
        auto calls = svc.handle("calls", json::Object{});
        auto& a = std::get<json::Array>(*calls);
        return a.empty() ? std::string("none") : a[0].str("state");
    };

    auto r = svc.handle("dial", json::Object{{"number", "13800000001"}});
    CHECK(r.has_value());
    std::string id = r->str("call_id");
    CHECK(state() == "dialing");
    loop.advance(400ms);
    CHECK(state() == "alerting");
    loop.advance(1000ms);
    CHECK(state() == "active");
    CHECK(svc.handle("hangup", json::Object{{"call_id", id}}).has_value());
    CHECK(state() == "none");

    CHECK(!svc.handle("dial", json::Object{{"number", "12a"}}).has_value());
    svc.handle("dial", json::Object{{"number", "13900000000"}});  // ...000 is busy
    loop.advance(2000ms);
    auto log = std::get<json::Array>(*svc.handle("log", json::Object{}));
    CHECK(log.size() == 2 && log[0].str("result") == "busy" && log[1].str("result") == "outgoing");

    auto ring = svc.handle("sim.ring", json::Object{{"number", "13700000000"}});
    CHECK(ring.has_value() && state() == "incoming");
    CHECK(svc.handle("answer", json::Object{{"call_id", ring->str("call_id")}}).has_value());
    CHECK(state() == "active");
    svc.handle("hangup", json::Object{{"call_id", ring->str("call_id")}});
    log = std::get<json::Array>(*svc.handle("log", json::Object{}));
    CHECK(log[0].str("result") == "answered");

    ring = svc.handle("sim.ring", json::Object{{"number", "13700000000"}});
    loop.advance(31000ms);
    log = std::get<json::Array>(*svc.handle("log", json::Object{}));
    CHECK(log[0].str("result") == "missed");

    CHECK(svc.handle("sms.send", json::Object{{"to", "13800000001"}, {"text", "hello"}, {"id", "o1"}})->str("id") == "o1");
    loop.advance(1000ms);
    auto pending = std::get<json::Array>(*svc.handle("sms.pending", json::Object{}));
    CHECK(pending.size() == 3 && pending[0].str("key") == "o1@sent" && pending[1].str("key") == "o1@delivered");
    CHECK(pending[2].find("sms")->str("dir") == "in" && pending[2].find("sms")->str("text") == network().sms_echo + "hello");

    CHECK(svc.handle("sms.send", json::Object{{"to", "10086999"}, {"text", "this fails"}}).has_value());
    CHECK(svc.handle("sms.send", json::Object{{"to", "10086998"}, {"text", "never delivered"}}).has_value());
    loop.advance(1000ms);
    pending = std::get<json::Array>(*svc.handle("sms.pending", json::Object{}));
    CHECK(pending.size() == 6 && pending[3].find("sms")->str("state") == "failed" && pending[4].find("sms")->str("state") == "sent");
    CHECK(pending[5].find("sms")->str("dir") == "in");
    CHECK(!svc.handle("sms.list", json::Object{}).has_value());

    int call_events = 0, sms_events = 0;
    for (const auto& e : events) {
        call_events += e.str("event") == "call";
        sms_events += e.str("event") == "sms";
    }
    CHECK(call_events >= 10 && sms_events == 6);
}

// Two calls at most: dialing or answering beside a connected call holds it,
// resuming the held one swaps them; a call still being set up, a ringing
// one, two calls already and an emergency call refuse another.
static void test_second_calls() {
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto state_of = [&](const std::string& id) {
        auto calls = svc.handle("calls", json::Object{});
        for (const auto& c : std::get<json::Array>(*calls))
            if (c.str("id") == id) return c.str("state");
        return std::string("none");
    };
    auto dial = [&](const std::string& number) { return svc.handle("dial", json::Object{{"number", number}}); };

    std::string first = dial("13800000001")->str("call_id");
    auto refused = dial("10086");
    CHECK(!refused && refused.error() == "another call is being set up");
    loop.advance(1400ms);
    CHECK(state_of(first) == "active");

    auto second = dial("10086");
    CHECK(second.has_value());
    CHECK(state_of(first) == "held" && state_of(second->str("call_id")) == "dialing");
    loop.advance(1400ms);
    CHECK(state_of(second->str("call_id")) == "active");
    auto third = dial("13800000003");
    CHECK(!third && third.error() == "two calls already");

    CHECK(svc.handle("hold", json::Object{{"call_id", first}, {"on", false}}).has_value());  // swap
    CHECK(state_of(first) == "active" && state_of(second->str("call_id")) == "held");
    CHECK(svc.handle("hangup", json::Object{{"call_id", first}}).has_value());
    CHECK(state_of(second->str("call_id")) == "held");  // stays held until resumed
    CHECK(svc.handle("hold", json::Object{{"call_id", second->str("call_id")}, {"on", false}}).has_value());
    CHECK(state_of(second->str("call_id")) == "active");

    // Call waiting: answering holds the connected call; the caller giving up
    // while it rings is a missed call.
    std::string waiting = svc.handle("sim.ring", json::Object{{"number", "13700000000"}})->str("call_id");
    auto busy = dial("13800000003");
    CHECK(!busy && busy.error() == "a call is ringing");
    CHECK(svc.handle("answer", json::Object{{"call_id", waiting}}).has_value());
    CHECK(state_of(waiting) == "active" && state_of(second->str("call_id")) == "held");
    CHECK(svc.handle("sim.hangup", json::Object{{"number", "13700000000"}}).has_value());  // the other party hangs up
    CHECK(state_of(waiting) == "none");
    auto log = std::get<json::Array>(*svc.handle("log", json::Object{}));
    CHECK(log[0].str("number") == "13700000000" && log[0].str("result") == "answered");
    CHECK(!svc.handle("sim.hangup", json::Object{{"number", "13700000000"}}).has_value());
    svc.handle("sim.ring", json::Object{{"number", "13700000001"}});
    CHECK(svc.handle("sim.hangup", json::Object{{"number", "13700000001"}}).has_value());
    log = std::get<json::Array>(*svc.handle("log", json::Object{}));
    CHECK(log[0].str("number") == "13700000001" && log[0].str("result") == "missed");
    svc.handle("hangup", json::Object{{"call_id", second->str("call_id")}});

    std::string sos = dial("112")->str("call_id");
    loop.advance(1400ms);
    CHECK(state_of(sos) == "active");
    auto during = dial("10086");
    CHECK(!during && during.error() == "an emergency call is in progress");
    svc.handle("hangup", json::Object{{"call_id", sos}});
}

// An emergency number goes out whatever calls are up (make_room): a call
// ringing in is rejected (logged so, not missed), one still being set up
// hung up, and of two connected the held one, the other held for it. No
// emergency call is ended for another.
static void test_emergency_makes_room() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto state_of = [&](const std::string& id) {
        auto calls = svc.handle("calls", json::Object{});
        for (const auto& c : std::get<json::Array>(*calls))
            if (c.str("id") == id) return c.str("state");
        return std::string("none");
    };
    auto ended = [&](const std::string& id) {
        for (const auto& e : events)
            if (const json::Value* c = e.find("call"); c && c->str("id") == id && c->str("state") == "ended") return c->str("reason");
        return std::string("not ended");
    };
    // The new call's id, or why the dial was refused.
    auto dial = [&](const std::string& number) {
        auto r = svc.handle("dial", json::Object{{"number", number}});
        return r ? r->str("call_id") : r.error();
    };
    auto last_log = [&] {
        auto entries = std::get<json::Array>(*svc.handle("log", json::Object{}));
        return entries.empty() ? json::Value{} : entries[0];
    };
    const std::string in_progress = "an emergency call is in progress";

    std::string ringing = svc.handle("sim.ring", json::Object{{"number", "13700000000"}})->str("call_id");
    std::string sos = dial("112");
    CHECK(state_of(sos) == "dialing" && ended(ringing) == "rejected");
    CHECK(last_log().str("number") == "13700000000" && last_log().str("result") == "rejected");
    CHECK(dial("911") == in_progress);
    loop.advance(1400ms);
    CHECK(state_of(sos) == "active");
    CHECK(dial("911") == in_progress && state_of(sos) == "active");
    CHECK(svc.handle("hold", json::Object{{"call_id", sos}, {"on", true}}).has_value());
    CHECK(dial("911") == in_progress && state_of(sos) == "held");
    svc.handle("hangup", json::Object{{"call_id", sos}});

    std::string dialling = dial("13800000001");
    sos = dial("112");
    CHECK(state_of(sos) == "dialing" && ended(dialling) == "hangup");
    svc.handle("hangup", json::Object{{"call_id", sos}});

    std::string first = dial("13800000001");
    loop.advance(1400ms);
    std::string second = dial("10086");
    loop.advance(1400ms);
    CHECK(state_of(first) == "held" && state_of(second) == "active");
    sos = dial("112");
    CHECK(ended(first) == "hangup" && state_of(second) == "held" && state_of(sos) == "dialing");
    loop.advance(1400ms);
    CHECK(state_of(sos) == "active" && state_of(second) == "held");
    svc.handle("hangup", json::Object{{"call_id", sos}});
    CHECK(state_of(second) == "held");
    svc.handle("hangup", json::Object{{"call_id", second}});

    // Two connected with neither held: the active one stays.
    using Ids = std::vector<std::string>;
    auto call = [](std::string id, std::string state, bool emergency = false) {
        return tel::Call{.id = id, .state = state, .emergency = emergency};
    };
    auto room = tel::make_room({call("c1", "active"), call("c2", "active")});
    CHECK(room == Ids{"c1"});
    room = tel::make_room({call("c1", "held"), call("c2", "held"), call("c3", "incoming")});
    CHECK((room == Ids{"c2", "c3"}));
    CHECK(tel::make_room({call("c1", "held")}) == Ids{});
    room = tel::make_room({call("c1", "held"), call("c2", "alerting", true)});
    CHECK(!room && room.error() == "an emergency call is in progress");
}

// sim.slow: dial is answered late, as a modem acknowledging ATD late, and
// the called party answers late; the loop goes on meanwhile.
static void test_slow_network() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    events.clear();  // the status with the APN chosen
    CHECK(svc.handle("sim.slow", json::Object{{"dial_ms", 3000}, {"answer_ms", 5000}}).has_value());
    std::optional<std::expected<json::Value, std::string>> answer;
    svc.handle("dial", json::Object{{"number", "152"}}, [&](std::expected<json::Value, std::string> r) { answer = std::move(r); });
    CHECK(!answer && events.empty());
    CHECK(svc.handle("status", json::Object{}).has_value());
    loop.advance(2900ms);
    CHECK(!answer);
    loop.advance(200ms);
    CHECK(answer && answer->has_value() && !(*answer)->str("call_id").empty());
    loop.advance(300ms);
    auto calls = std::get<json::Array>(*svc.handle("calls", json::Object{}));
    CHECK(calls.size() == 1 && calls[0].str("state") == "alerting");
    loop.advance(4000ms);
    CHECK(std::get<json::Array>(*svc.handle("calls", json::Object{}))[0].str("state") == "alerting");
    loop.advance(1100ms);
    CHECK(std::get<json::Array>(*svc.handle("calls", json::Object{}))[0].str("state") == "active");
    CHECK(svc.handle("sim.slow", json::Object{{"dial_ms", 0}}).has_value());
    CHECK(svc.handle("dial", json::Object{{"number", "10086"}}).has_value());  // at once again, the first held
}

// sim.slow's setup_ms: a call placed stays dialing that long before it
// rings. Hung up while dialing, ringing out, connected or held, it ends as
// hung up on the phone, not by the other party (report 017 §9.1).
static void test_hangup_in_every_state() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    CHECK(!svc.handle("sim.slow", json::Object{{"dial_ms", 0}, {"setup_ms", 60001}}).has_value());
    CHECK(svc.handle("sim.slow", json::Object{{"dial_ms", 0}, {"answer_ms", 2000}, {"setup_ms", 2000}}).has_value());
    auto state = [&] {
        auto calls = std::get<json::Array>(*svc.handle("calls", json::Object{}));
        return calls.empty() ? std::string("none") : calls[0].str("state");
    };
    auto ended = [&](const std::string& id) {
        for (const auto& ev : events)
            if (ev.str("event") == "call" && ev.find("call")->str("id") == id && ev.find("call")->str("state") == "ended")
                return ev.find("call")->str("reason");
        return std::string();
    };
    for (std::string_view at : {"dialing", "alerting", "active", "held"}) {
        events.clear();
        std::string id = svc.handle("dial", json::Object{{"number", "152"}})->str("call_id");
        loop.advance(1900ms);
        if (at != "dialing") loop.advance(200ms);
        if (at == "active" || at == "held") loop.advance(2000ms);
        if (at == "held") CHECK(svc.handle("hold", json::Object{{"call_id", id}, {"on", true}}).has_value());
        CHECK(state() == at);
        CHECK(svc.handle("hangup", json::Object{{"call_id", id}}).has_value());
        CHECK(state() == "none" && ended(id) == "hangup");
        loop.advance(5000ms);
        CHECK(state() == "none");
    }
}

// sim.slow's hangup_ms: a call hung up on the phone ends that long after, as
// a real modem confirms a hang-up. Meanwhile it is listed and goes on
// (ringing out, it connects: a word on the call before its end), a dial
// neither counts nor holds it, and hung up twice it ends once; declined
// while it rings in, it ends as rejected. An emergency number still ends
// the calls in its way at once, and without hangup_ms a hang-up is at once.
static void test_slow_hangup() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    for (const json::Object& bad : {json::Object{{"dial_ms", 0}, {"hangup_ms", 60001}}, json::Object{{"dial_ms", 0}, {"hangup_ms", -1}}})
        CHECK(!svc.handle("sim.slow", bad).has_value());
    CHECK(svc.handle("sim.slow", json::Object{{"dial_ms", 0}, {"answer_ms", 2000}, {"hangup_ms", 3000}}).has_value());
    auto said = [&](const std::string& id) {
        std::vector<std::string> out;
        for (const auto& e : events)
            if (const json::Value* c = e.find("call"); c && c->str("id") == id)
                out.push_back(c->str("state") == "ended" ? "ended " + c->str("reason") : c->str("state"));
        return out;
    };
    auto state_of = [&](const std::string& id) {
        auto calls = svc.handle("calls", json::Object{});
        for (const auto& c : std::get<json::Array>(*calls))
            if (c.str("id") == id) return c.str("state");
        return std::string("none");
    };
    auto dial = [&](const std::string& number) {
        auto r = svc.handle("dial", json::Object{{"number", number}});
        return r ? r->str("call_id") : r.error();
    };
    auto hangup = [&](const std::string& id) { return svc.handle("hangup", json::Object{{"call_id", id}}).has_value(); };

    std::string sos = dial("112");
    loop.advance(400ms);
    CHECK(state_of(sos) == "alerting");
    events.clear();
    CHECK(hangup(sos) && hangup(sos));
    CHECK(said(sos).empty() && state_of(sos) == "alerting");
    loop.advance(2000ms);
    CHECK((said(sos) == std::vector<std::string>{"active"}));
    std::string next = dial("152");
    CHECK(state_of(next) == "dialing" && state_of(sos) == "active");
    loop.advance(500ms);
    CHECK(state_of(sos) == "active" && state_of(next) == "alerting");
    loop.advance(700ms);
    CHECK((said(sos) == std::vector<std::string>{"active", "ended hangup"}) && state_of(sos) == "none");
    CHECK(hangup(next) && state_of(next) == "alerting");
    loop.advance(3100ms);
    CHECK(said(next).back() == "ended hangup");

    std::string ringing = svc.handle("sim.ring", json::Object{{"number", "13700000000"}})->str("call_id");
    CHECK(hangup(ringing) && state_of(ringing) == "incoming");
    loop.advance(3100ms);
    CHECK((said(ringing) == std::vector<std::string>{"incoming", "ended rejected"}));
    auto log = std::get<json::Array>(*svc.handle("log", json::Object{}));
    CHECK(log[0].str("number") == "13700000000" && log[0].str("result") == "rejected");

    std::string placed = dial("152");
    std::string other = dial("911");
    CHECK(state_of(placed) == "none" && said(placed).back() == "ended hangup" && state_of(other) == "dialing");
    CHECK(hangup(other));
    loop.advance(3100ms);
    CHECK(state_of(other) == "none");

    CHECK(svc.handle("sim.slow", json::Object{{"dial_ms", 0}}).has_value());
    std::string now = dial("10086");
    CHECK(hangup(now) && state_of(now) == "none" && said(now).back() == "ended hangup");
}

// A call rings while a message is still being sent (sim.slow's sms_ms) and
// is answered; the message is sent, delivered and replied to meanwhile, a
// long Chinese one whole.
static void test_call_during_sms() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto states = [&](const std::string& id) {
        std::vector<std::string> out;
        for (const auto& e : events)
            if (e.str("event") == "sms" && e.find("sms")->str("id") == id) out.push_back(e.find("sms")->str("state"));
        return out;
    };
    CHECK(!svc.handle("sim.slow", json::Object{{"dial_ms", 0}, {"sms_ms", -1}}).has_value());
    CHECK(svc.handle("sim.slow", json::Object{{"dial_ms", 0}, {"sms_ms", 2000}}).has_value());
    std::string text;
    for (int i = 0; i < 15; ++i) text += "\u4eca\u665a\u4e03\u70b9\u5728\u5c0f\u533a\u95e8\u53e3\u89c1\uff0c\u522b\u5fd8\u4e86\u5e26\u4f1e\u3002";
    CHECK(svc.handle("sms.send", json::Object{{"to", "13800000001"}, {"text", text}, {"id", "o1"}}).has_value());
    loop.advance(300ms);
    CHECK(states("o1").empty());
    auto ring = svc.handle("sim.ring", json::Object{{"number", "13700000000"}});
    CHECK(ring.has_value() && svc.handle("answer", json::Object{{"call_id", ring->str("call_id")}}).has_value());
    loop.advance(2000ms);
    CHECK((states("o1") == std::vector<std::string>{"sent"}));
    loop.advance(1000ms);
    CHECK((states("o1") == std::vector<std::string>{"sent", "delivered"}));
    auto calls = std::get<json::Array>(*svc.handle("calls", json::Object{}));
    CHECK(calls.size() == 1 && calls[0].str("state") == "active");
    auto pending = std::get<json::Array>(*svc.handle("sms.pending", json::Object{}));
    CHECK(pending.size() == 3 && pending[0].find("sms")->str("text") == text);
    CHECK(pending.size() == 3 && pending[2].find("sms")->str("text") == network().sms_echo + text);
    svc.handle("hangup", json::Object{{"call_id", ring->str("call_id")}});
    CHECK(svc.handle("sim.slow", json::Object{{"dial_ms", 0}}).has_value());
    CHECK(svc.handle("sms.send", json::Object{{"to", "13800000001"}, {"text", "hi"}, {"id", "o2"}}).has_value());
    CHECK((states("o2") == std::vector<std::string>{"sent"}));
}

// A number in a request that no integer of its field holds is refused, not
// converted (tools/cfuzz FuzzTelephonydRPC): JSON numbers are doubles, and
// 1e300 or a minute count past a day are no latency or zone.
static void test_numbers_out_of_range() {
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    for (const json::Object& bad : {json::Object{{"dial_ms", 1e300}}, json::Object{{"dial_ms", -1}},
                                    json::Object{{"dial_ms", 0}, {"answer_ms", 1e15}}, json::Object{{"dial_ms", 60001}}})
        CHECK(!svc.handle("sim.slow", bad).has_value());
    CHECK(svc.handle("sim.slow", json::Object{{"dial_ms", 60000}, {"answer_ms", 60000}}).has_value());
    auto network_at = [](json::Value offset, json::Value dst) {
        return json::Object{{"sim_mcc", "460"}, {"net_mcc", "460"}, {"nitz_offset", std::move(offset)}, {"nitz_dst", std::move(dst)}};
    };
    for (const json::Object& bad : {network_at(1e300, 0), network_at(0, -1e300), network_at(1441, 0)})
        CHECK(!svc.handle("sim.network", bad).has_value());
    CHECK(svc.handle("sim.network", network_at(-720, 60)).has_value());
    auto cb = svc.handle("sim.cb", json::Object{{"channel", 4e71}, {"serial", 1}, {"text", "x"}});
    CHECK(!cb && cb.error() == "channel and serial are 16-bit");
    auto sms = svc.handle("sim.sms", json::Object{{"from", "10086"}, {"text", "x"}, {"class", 1e300}});
    CHECK(!sms && sms.error() == "class: 0-3, or -1 for none");
    auto ids = svc.handle("log.import", json::Object{{"entries", json::Array{json::Object{
                                                         {"number", "13800000001"}, {"dir", "in"}, {"result", "missed"}, {"at", 1e300}, {"duration", 0}}}}});
    CHECK(ids && std::get<json::Array>(*ids->find("ids"))[0].is_string() && std::get<std::string>(std::get<json::Array>(*ids->find("ids"))[0]).empty());
}

// DTMF goes only into a connected call, only as the sixteen keys, and the
// tones sent are part of the call's state.
static void test_dtmf() {
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto send = [&](const std::string& id, const std::string& tones) {
        return svc.handle("dtmf", json::Object{{"call_id", id}, {"tones", tones}}).has_value();
    };
    auto sent = [&] {
        auto calls = svc.handle("calls", json::Object{});
        auto& a = std::get<json::Array>(*calls);
        return a.empty() ? std::string("none") : a[0].str("dtmf");
    };
    std::string id = svc.handle("dial", json::Object{{"number", "10086"}})->str("call_id");
    CHECK(!send(id, "1"));  // not connected yet
    loop.advance(1400ms);
    CHECK(send(id, "1") && send(id, "0#*AD") && sent() == "10#*AD");
    for (const std::string& bad : std::vector<std::string>{"", "12x", "e", " 1", std::string(33, '1')}) CHECK(!send(id, bad));
    CHECK(!send("nosuchcall", "1"));
    CHECK(svc.handle("hold", json::Object{{"call_id", id}, {"on", true}}).has_value());
    CHECK(!send(id, "2"));  // held
    CHECK(sent() == "10#*AD");
    CHECK(tel::valid_dtmf("0123456789*#ABCD") && !tel::valid_dtmf("a"));
    // However long the call, it keeps the last tel::kMaxDtmf tones sent.
    CHECK(svc.handle("hold", json::Object{{"call_id", id}, {"on", false}}).has_value());
    std::string all = "10#*AD";
    for (int i = 0; i < 100; i++) {
        std::string tones = std::to_string(i) + "0123456789*#ABCD";
        CHECK(send(id, tones));
        all += tones;
    }
    CHECK(sent() == all.substr(all.size() - tel::kMaxDtmf));
}

// A status's list of numbers (emergency_numbers ...), none when it has none.
static std::vector<std::string> numbers_in(const json::Value& st, std::string_view key) {
    std::vector<std::string> out;
    if (const json::Value* a = st.find(key); a && a->is_array())
        for (const auto& n : std::get<json::Array>(*a)) out.push_back(std::get<std::string>(n));
    return out;
}

// The SIM's emergency numbers count as emergency calls too, those of two
// digits as well (EF_ECC holds them, and ModemManager reads them so: BCD to
// the first F), and the status tells the shell which they are. A SIM's 08
// used to be refused, by the simulated SIM too.
static void test_sim_emergency_numbers() {
    using V = std::vector<std::string>;
    CHECK(!tel::SimNetwork::parse(R"({"emergency_numbers":["000","8"]})") && !tel::SimNetwork::parse(R"({"emergency_numbers":["0a"]})"));
    auto net = tel::SimNetwork::parse(R"({"emergency_numbers":["000","08"]})");
    CHECK(net && net->emergency == (V{"000", "08"}));
    CHECK(!tel::SimNetwork::parse(R"({"emergency_numbers":"000"})"));
    if (!net) return;
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events(), *net);
    svc.attach(&sim, &sim);
    auto st = svc.handle("status", json::Object{});
    CHECK(numbers_in(*st, "sim_emergency_numbers") == (V{"000", "08"}));
    CHECK(numbers_in(*st, "emergency_numbers") == (V{"112", "911", "000", "08"}));
    CHECK(svc.handle("sim.lock", json::Object{{"pin", "1234"}}).has_value());
    for (std::string n : {"000", "08"}) {
        auto call = svc.handle("dial", json::Object{{"number", n}});
        CHECK(call.has_value());
        auto calls = std::get<json::Array>(*svc.handle("calls", json::Object{}));
        CHECK(calls.size() == 1 && calls[0].str("number") == n && calls[0].flag("emergency"));
        if (call) svc.handle("hangup", json::Object{{"call_id", call->str("call_id")}});
    }
    auto typo = svc.handle("dial", json::Object{{"number", "09"}});
    CHECK(!typo && typo.error() == "invalid number '09'");
    CHECK(tel::emergency_number("112") && !tel::emergency_number("000") && tel::emergency_number("000", {"000"}));
}

// The SIM's phone book: the simulated SIM's from sim_contacts, none while
// it is locked; and how a modem's AT answers read.
static void test_sim_contacts() {
    CHECK(!tel::SimNetwork::parse(R"({"sim_contacts":[{"name":"A","number":"12a"}]})"));
    CHECK(!tel::SimNetwork::parse(R"({"sim_contacts":[{"number":"10086"}]})"));
    auto net = tel::SimNetwork::parse(R"({"sim_contacts":[{"name":"\u5988\u5988","number":"13800138000"},{"name":"Office","number":"+861088886666"}]})");
    CHECK(net && net->contacts.size() == 2 && net->contacts[1].index == 2);
    CHECK(!network().contacts.empty());
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events(), *net);
    svc.attach(&sim, &sim);
    auto book = svc.handle("phonebook.read", json::Object{});
    CHECK(book.has_value());
    if (book) {
        const json::Value* c = book->find("contacts");
        CHECK(c && c->is_array() && std::get<json::Array>(*c).size() == 2);
        if (c && c->is_array() && std::get<json::Array>(*c).size() == 2) {
            const auto& first = std::get<json::Array>(*c)[0];
            CHECK(first.str("name") == "\u5988\u5988" && first.str("number") == "13800138000" && first.find("index"));
        }
    }
    CHECK(svc.handle("sim.lock", json::Object{{"pin", "1234"}}).has_value());
    CHECK(!svc.handle("phonebook.read", json::Object{}).has_value());

    CHECK(tel::cpbr_range("\r\n+CPBR: (1-250),40,14\r\n\r\nOK") == std::pair(1, 250));
    CHECK(!tel::cpbr_range("+CPBR: (0-0),40,14") && !tel::cpbr_range("ERROR"));
    CHECK(tel::cscs_charset("+CSCS: \"GSM\"\r\n") == "GSM" && tel::cscs_charset("OK").empty());
    CHECK(tel::ucs2_decode("59885988") == "\u5988\u5988");
    CHECK(tel::ucs2_decode("D83DDE00") == "\U0001F600");
    CHECK(!tel::ucs2_decode("5988598") && !tel::ucs2_decode("Bob!") && !tel::ucs2_decode("D83D0041"));
    std::string ucs2 =
        "+CPBR: 1,\"13800138000\",129,\"59885988\"\r\n"
        "+CPBR: 2,\"00310030003000380036\",129,\"004F00660066006900630065\"\r\n"
        "+CPBR: 3,\"861088886666\",145,\"0042006F0062\"\r\n"
        "+CPBR: 4,\"\",129,\"\"\r\n"
        "OK\r\n";
    auto e = tel::parse_cpbr(ucs2, true);
    CHECK(e.size() == 3);
    if (e.size() == 3) {
        CHECK(e[0].index == 1 && e[0].name == "\u5988\u5988" && e[0].number == "13800138000");
        CHECK(e[1].name == "Office" && e[1].number == "10086");
        CHECK(e[2].name == "Bob" && e[2].number == "+861088886666");
    }
    auto gsm = tel::parse_cpbr("+CPBR: 7,\"10086\",129,\"Say \"\"hi\"\", Bob\"\r\nOK", false);
    CHECK(gsm.size() == 1 && gsm[0].index == 7 && gsm[0].name == "Say \"hi\", Bob");

    // EF_ADN records as the board's program prints them, encoded apart from
    // this decoder: GSM, the three UCS2 codings, an escape, a pause, a
    // record without a name; empty, nameless-and-numberless and broken ones.
    auto adn = [](int i, std::string_view hex) { return tel::parse_adn(i, hex); };
    auto mum = adn(1, "4d756dffffffffffffffffffffff0891683108108300f0ffffffffff");
    CHECK(mum && mum->index == 1 && mum->name == "Mum" && mum->number == "+8613800138000");
    auto mama = adn(2, "8059885988FFFFFFFFFFFFFFFFFF07813108108300F0FFFFFFFFFFFF");
    CHECK(mama && mama->name == "\u5988\u5988" && mama->number == "13800138000");
    auto ivan = adn(3, "81040898b2b0bdffffffffffffff04811a00fbffffffffffffffffff");
    CHECK(ivan && ivan->name == "\u0418\u0432\u0430\u043d" && ivan->number == "*100#");
    auto mixed = adn(4, "8203598088d041ffffffffffffff05815985c8f1ffffffffffffffff");
    CHECK(mixed && mixed->name == "\u5988\u59d0A" && mixed->number == "95588");
    auto euro = adn(5, "611b65ffffffffffffffffffffff03914402ffffffffffffffffffff");
    CHECK(euro && euro->name == "a\u20ac" && euro->number == "+4420");
    auto bare = adn(6, "04810180f6ffffffffffffffffff");
    CHECK(bare && bare->name.empty() && bare->number == "10086");
    CHECK(!adn(7, std::string(56, 'f')) && !adn(8, "426f62ffffffffffffffffffffffffffffffffffffffffffffffffff"));
    CHECK(!adn(9, "04810180f6ffffffffffffffff") && !adn(9, "04810180f6ffffffffffffffffff0") && !adn(9, "zz810180f6ffffffffffffffffff"));
    CHECK(!adn(0, "04810180f6ffffffffffffffffff"));
    // In every UCS2 coding a NUL or a lone surrogate is no character of the name.
    auto nul81 = adn(10, "8102008041ffffffffffffffffffff04810180f6ffffffffffffffffff");
    CHECK(nul81 && nul81->name == "A");
    auto surrogate82 = adn(11, "8202d8008041ffffffffffffffffff04810180f6ffffffffffffffffff");
    CHECK(surrogate82 && surrogate82->name == "A");
    auto nul82 = adn(12, "820200008041ffffffffffffffffff04810180f6ffffffffffffffffff");
    CHECK(nul82 && nul82->name == "A");

    auto records = tel::sim_book_reading(true,
                                      "1 4d756dffffffffffffffffffffff0891683108108300f0ffffffffff\n"
                                      "2 ffffffffffffffffffffffffffffffffffffffffffffffffffffffff\n"
                                      "12 04810180f6ffffffffffffffffff\r\n"
                                      "sim-phonebook: a note\n"
                                      "x1 04810180f6ffffffffffffffffff\n"
                                      "0 04810180f6ffffffffffffffffff\n");
    CHECK(records && records->size() == 2);
    if (records && records->size() == 2)
        CHECK((*records)[0].name == "Mum" && (*records)[1].index == 12 && (*records)[1].number == "10086");
    auto none = tel::sim_book_reading(true, "");
    CHECK(none && none->empty());
    auto failed = tel::sim_book_reading(false, "sim-phonebook: no phone book on the card\nerror: more\n");
    CHECK(!failed && failed.error() == "sim-phonebook: no phone book on the card");
    CHECK(tel::sim_book_reading(false, "").error() == "it failed");
}

static std::string temp_dir() {
    std::string dir = (std::filesystem::temp_directory_path() / "telephonyd-test-XXXXXX").string();
    CHECK(mkdtemp(dir.data()) != nullptr);
    return dir;
}

// What phone-smsd has not acknowledged stays queued, across restarts; a
// message the modem reports twice is queued once; "sending" is not queued.
static void test_sms_pending() {
    std::string dir = temp_dir();
    {
        tel::Service svc(dir, [](const json::Value&) {});
        auto ev = svc.events();
        ev.sms(tel::Sms{.id = "m1", .peer = "10010", .dir = "out", .text = "balance?", .at = 5, .read = true, .state = "sending"});
        ev.sms(tel::Sms{.id = "m2", .peer = "10010", .dir = "in", .text = "88.88", .at = 6});
        ev.sms(tel::Sms{.id = "m2", .peer = "10010", .dir = "in", .text = "88.88", .at = 6});
        ev.sms(tel::Sms{.id = "m1", .peer = "10010", .dir = "out", .text = "balance?", .at = 5, .read = true, .state = "failed"});
        ev.cb(tel::Cb{.id = "b1", .channel = 4370, .serial = 0x3000, .text = "Alert", .at = 7});
        auto pending = std::get<json::Array>(*svc.handle("sms.pending", json::Object{}));
        CHECK(pending.size() == 3 && pending[0].str("key") == "m2" && pending[1].str("key") == "m1@failed" && pending[2].str("key") == "b1");
        CHECK(pending[2].str("event") == "cb" && pending[2].find("cb")->num("channel") == 4370);
        CHECK(svc.handle("sms.ack", json::Object{{"keys", json::Array{"m1@failed", "nothing"}}})->num("acked") == 1);
    }
    auto perms = std::filesystem::status(std::filesystem::path(dir) / "telephony.json").permissions();
    CHECK((perms & (std::filesystem::perms::group_all | std::filesystem::perms::others_all)) == std::filesystem::perms::none);
    tel::Service again(dir, [](const json::Value&) {});
    auto pending = std::get<json::Array>(*again.handle("sms.pending", json::Object{}));
    CHECK(pending.size() == 2 && pending[0].str("key") == "m2" && pending[1].str("key") == "b1");
    CHECK(again.handle("sms.ack", json::Object{{"keys", json::Array{"m2", "b1"}}})->num("acked") == 2);
    CHECK(std::get<json::Array>(*again.handle("sms.pending", json::Object{})).empty());

    // A held message (selftest): queued and on disk, never announced; the
    // next process offers it.
    {
        tel::Loop loop;
        int events = 0;
        tel::Service svc(dir, [&](const json::Value& ev) { events += ev.str("event") == "sms"; });
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        CHECK(svc.handle("sim.sms", json::Object{{"from", "10086"}, {"text", "held"}, {"held", true}}).has_value());
        CHECK(events == 0 && std::get<json::Array>(*svc.handle("sms.pending", json::Object{})).size() == 1);
    }
    tel::Service restarted(dir, [](const json::Value&) {});
    pending = std::get<json::Array>(*restarted.handle("sms.pending", json::Object{}));
    CHECK(pending.size() == 1 && pending[0].find("sms")->str("text") == "held");
    std::filesystem::remove_all(dir);
}

// phone-smsd restarted before sms.send's answer hands the message over
// again under its id: it goes out once (the peer replies once). One that
// failed goes again when the user sends it again, and so does one smsd
// sends again for the user (again); one refused at once (no network) may
// be tried again.
static void test_sms_sent_once() {
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto replies = [&] {
        int n = 0;
        auto pending = std::get<json::Array>(*svc.handle("sms.pending", json::Object{}));
        for (const auto& e : pending) n += e.find("sms") && e.find("sms")->str("dir") == "in";
        return n;
    };
    json::Object send{{"to", "13800000021"}, {"text", "sent as smsd restarts"}, {"id", "o1"}};
    CHECK(svc.handle("sms.send", send)->str("id") == "o1");
    CHECK(svc.handle("sms.send", send)->str("id") == "o1");
    loop.advance(1000ms);
    CHECK(replies() == 1);

    json::Object fails{{"to", "10086999"}, {"text", "this fails"}, {"id", "o2"}};
    auto failed = [&] {
        int n = 0;
        auto pending = std::get<json::Array>(*svc.handle("sms.pending", json::Object{}));
        for (const auto& e : pending) n += e.str("key") == "o2@failed";
        return n;
    };
    CHECK(svc.handle("sms.send", fails).has_value());
    CHECK(failed() == 1);
    CHECK(svc.handle("sms.ack", json::Object{{"keys", json::Array{"o2@failed"}}})->num("acked") == 1);
    CHECK(svc.handle("sms.send", fails).has_value());
    CHECK(failed() == 1);

    // smsd failed o1 itself (left sending too long) and the user sends it
    // again.
    CHECK(svc.handle("sms.send", send).has_value());
    loop.advance(1000ms);
    CHECK(replies() == 1);
    json::Object again = send;
    again["again"] = true;
    CHECK(svc.handle("sms.send", again)->str("id") == "o1");
    loop.advance(1000ms);
    CHECK(replies() == 2);

    CHECK(svc.handle("sim.coverage", json::Object{{"on", false}}).has_value());
    json::Object later{{"to", "13800000022"}, {"text", "no network yet"}, {"id", "o3"}};
    CHECK(!svc.handle("sms.send", later).has_value());
    CHECK(svc.handle("sim.coverage", json::Object{{"on", true}}).has_value());
    CHECK(svc.handle("sms.send", later).has_value());
    loop.advance(1000ms);
    CHECK(replies() == 3);
}

// The store telephonyd kept before phone-smsd is handed over once.
static void test_sms_legacy() {
    std::string dir = temp_dir();
    {
        std::ofstream out(std::filesystem::path(dir) / "telephony.json");
        out << R"({"log":[],"sms":[{"id":"s1","peer":"10086","dir":"in","text":"old","at":1,"read":false}]})";
    }
    {
        tel::Service svc(dir, [](const json::Value&) {});
        auto legacy = std::get<json::Array>(*svc.handle("sms.legacy", json::Object{}));
        CHECK(legacy.size() == 1 && legacy[0].str("text") == "old");
        tel::Service reread(dir, [](const json::Value&) {});
        CHECK(std::get<json::Array>(*reread.handle("sms.legacy", json::Object{})).size() == 1);
        CHECK(svc.handle("sms.legacy_drop", json::Object{}).has_value());
    }
    tel::Service after(dir, [](const json::Value&) {});
    CHECK(std::get<json::Array>(*after.handle("sms.legacy", json::Object{})).empty());
    std::filesystem::remove_all(dir);
}

// Calls another phone kept go into the log by their time (newest first
// stays), marked imported; the same call again and malformed ones are left
// out, the cap holds, and log.delete takes out only imported entries.
static void test_log_import() {
    std::string dir = temp_dir();
    std::vector<std::string> ids;
    {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        svc.handle("dial", json::Object{{"number", "13900000000"}});  // busy, now
        loop.advance(2000ms);
        auto entry = [](const char* number, const char* dir, const char* result, long long at, long long dur) {
            return json::Value(json::Object{{"number", number}, {"dir", dir}, {"result", result}, {"at", at}, {"duration", dur}});
        };
        json::Array in{entry("13655550101", "in", "answered", 1000, 61), entry("13655550102", "out", "outgoing", 3000, 5),
                       entry("13655550199", "in", "missed", 2000, 0), entry("13655550101", "in", "answered", 1000, 61),
                       entry("x", "in", "missed", 5, 0), entry("13655550103", "out", "missed", 5, 0), entry("13655550104", "in", "missed", 0, 0)};
        auto r = svc.handle("log.import", json::Object{{"entries", in}});
        CHECK(r.has_value());
        for (const auto& id : std::get<json::Array>(*r->find("ids"))) ids.push_back(std::get<std::string>(id));
        CHECK(ids.size() == 7 && !ids[0].empty() && !ids[1].empty() && !ids[2].empty() && ids[0] != ids[1]);
        CHECK(ids[3].empty() && ids[4].empty() && ids[5].empty() && ids[6].empty());
        auto log = std::get<json::Array>(*svc.handle("log", json::Object{}));
        CHECK(log.size() == 4 && log[0].str("result") == "busy" && !log[0].find("imported"));
        CHECK(log[1].num("at") == 3000 && log[2].num("at") == 2000 && log[3].num("at") == 1000);
        CHECK(log[3].flag("imported") && log[3].str("id") == ids[0] && log[3].num("duration") == 61);
        auto again = svc.handle("log.import", json::Object{{"entries", json::Array{in[0]}}});
        CHECK(std::get<std::string>(std::get<json::Array>(*again->find("ids"))[0]).empty());
        CHECK(!svc.handle("log.import", json::Object{{"entries", "no"}}).has_value());
    }
    {
        tel::Service svc(dir, [](const json::Value&) {});
        auto log = std::get<json::Array>(*svc.handle("log", json::Object{}));
        CHECK(log.size() == 4 && log[1].str("id") == ids[1]);
        // The numbering goes on after a restart.
        auto r = svc.handle("log.import", json::Object{{"entries", json::Array{json::Object{{"number", "13655550105"}, {"dir", "in"}, {"result", "rejected"}, {"at", 4000}, {"duration", 0}}}}});
        std::string fresh = std::get<std::string>(std::get<json::Array>(*r->find("ids"))[0]);
        CHECK(!fresh.empty() && fresh != ids[0] && fresh != ids[1] && fresh != ids[2]);
        auto del = svc.handle("log.delete", json::Object{{"ids", json::Array{ids[0], ids[1], ids[2], fresh, "nope"}}});
        CHECK(del.has_value() && del->num("deleted") == 4);
        log = std::get<json::Array>(*svc.handle("log", json::Object{}));
        CHECK(log.size() == 1 && log[0].str("result") == "busy");
    }
    {
        // The cap: 200 entries, the oldest go.
        tel::Service svc(dir, [](const json::Value&) {});
        json::Array many(300);
        for (int i = 0; i < 300; ++i) {
            json::Object e{{"number", "1365555" + std::to_string(1000 + i)}, {"dir", "in"}, {"result", "missed"}, {"at", 10 + i}, {"duration", 0}};
            many[i] = std::move(e);
        }
        auto r = svc.handle("log.import", json::Object{{"entries", many}});
        auto got = std::get<json::Array>(*r->find("ids"));
        CHECK(std::get<std::string>(got[0]).empty() && !std::get<std::string>(got[299]).empty());
        auto log = std::get<json::Array>(*svc.handle("log", json::Object{}));
        CHECK(log.size() == 200 && log[0].str("result") == "busy" && log[1].num("at") == 309 && log[199].num("at") == 111);
        many.resize(501, many[0]);
        CHECK(!svc.handle("log.import", json::Object{{"entries", many}}).has_value());
    }
    std::filesystem::remove_all(dir);
}

// A call log keeps two-digit numbers: only an emergency call has one
// (France's 15, 17, 18), and an entry is a record, not a dial. log.import
// takes them with their time and direction in China too, where they are no
// emergency numbers (nor become dialable or a message's number), and the
// phone's own call to 15 in France comes back from a backup on another
// phone (its log, then log.import there) and stays across a restart. One
// digit, 21 characters and two that are not digits (+1, 1#) are still left
// out. log.import used to leave out every two-digit number.
static void test_log_import_two_digits() {
    auto entry = [](const char* number, const char* dir, const char* result, long long at, long long dur) {
        return json::Value(json::Object{{"number", number}, {"dir", dir}, {"result", result}, {"at", at}, {"duration", dur}});
    };
    auto ids_of = [](const std::expected<json::Value, std::string>& r) {
        std::vector<std::string> out;
        if (r)
            for (const auto& id : std::get<json::Array>(*r->find("ids"))) out.push_back(std::get<std::string>(id));
        return out;
    };
    std::string dir = temp_dir(), other = temp_dir();
    json::Array backup;
    long long called = 0;
    {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events());
        svc.attach(&sim, &sim);
        CHECK(svc.handle("region.set", json::Object{{"region", "CN"}}).has_value());
        CHECK(!std::ranges::contains(numbers_in(*svc.handle("status", json::Object{}), "emergency_numbers"), "15"));
        json::Array in{entry("15", "out", "outgoing", 1000, 42), entry("17", "in", "missed", 2000, 0), entry("1", "out", "outgoing", 3000, 1),
                       entry("123456789012345678901", "out", "outgoing", 3000, 1), entry("+1", "out", "outgoing", 3000, 1), entry("1#", "in", "missed", 3000, 0)};
        auto ids = ids_of(svc.handle("log.import", json::Object{{"entries", in}}));
        CHECK(ids.size() == 6 && !ids[0].empty() && !ids[1].empty() && ids[0] != ids[1]);
        CHECK(ids.size() == 6 && ids[2].empty() && ids[3].empty() && ids[4].empty() && ids[5].empty());
        auto log = std::get<json::Array>(*svc.handle("log", json::Object{}));
        CHECK(log.size() == 2 && log[0].str("number") == "17" && log[0].str("dir") == "in" && log[0].str("result") == "missed" && log[0].num("at") == 2000);
        CHECK(log.size() == 2 && log[1].str("number") == "15" && log[1].str("dir") == "out" && log[1].str("result") == "outgoing" && log[1].num("at") == 1000 &&
              log[1].num("duration") == 42 && log[1].flag("imported"));
        CHECK(ids_of(svc.handle("log.import", json::Object{{"entries", json::Array{in[0]}}})) == std::vector<std::string>{""});
        auto dial = svc.handle("dial", json::Object{{"number", "15"}});
        CHECK(!dial && dial.error() == "invalid number '15'");
        auto sms = svc.handle("sms.send", json::Object{{"to", "15"}, {"text", "help"}});
        CHECK(!sms && sms.error() == "invalid number '15'");
        CHECK(svc.handle("region.set", json::Object{{"region", "FR"}}).has_value());
        auto call = svc.handle("dial", json::Object{{"number", "15"}});
        CHECK(call.has_value());
        if (call) svc.handle("hangup", json::Object{{"call_id", call->str("call_id")}});
        sms = svc.handle("sms.send", json::Object{{"to", "15"}, {"text", "help"}});
        CHECK(!sms && sms.error() == "invalid number '15'");
        backup = std::get<json::Array>(*svc.handle("log", json::Object{}));
        CHECK(backup.size() == 3 && backup[0].str("number") == "15" && backup[0].str("dir") == "out" && !backup[0].find("imported"));
        if (!backup.empty()) called = static_cast<long long>(backup[0].num("at"));
        CHECK(called > 2000);
    }
    {
        tel::Service svc(other, [](const json::Value&) {});
        auto ids = ids_of(svc.handle("log.import", json::Object{{"entries", backup}}));
        CHECK(ids.size() == 3 && std::ranges::none_of(ids, [](const std::string& id) { return id.empty(); }));
    }
    {
        tel::Service svc(other, [](const json::Value&) {});
        auto log = std::get<json::Array>(*svc.handle("log", json::Object{}));
        CHECK(log.size() == 3 && log[0].str("number") == "15" && log[0].str("dir") == "out" && log[0].str("result") == "outgoing" && log[0].num("at") == called);
        CHECK(log.size() == 3 && log[1].str("number") == "17" && log[1].num("at") == 2000 && log[2].str("number") == "15" && log[2].num("duration") == 42);
    }
    std::filesystem::remove_all(dir);
    std::filesystem::remove_all(other);
}

static void test_cell_broadcast() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    events.clear();  // the status with the APN chosen
    CHECK(svc.handle("sim.cb", json::Object{{"channel", 4371}, {"serial", 12288}, {"text", "Flood warning"}}).has_value());
    CHECK(!svc.handle("sim.cb", json::Object{{"channel", 70000}, {"text", "x"}}).has_value());
    CHECK(!svc.handle("sim.cb", json::Object{{"channel", 4370}, {"text", ""}}).has_value());
    CHECK(events.size() == 1 && events[0].str("event") == "cb" && events[0].find("cb")->str("text") == "Flood warning");
    CHECK(events[0].find("cb")->num("serial") == 12288 && events[0].str("key") == events[0].find("cb")->str("id"));
    CHECK(!events[0].find("cb")->find("wac"));
    // An alert for an area: its warning area coordinates go to phone-smsd as they came.
    CHECK(svc.handle("sim.cb", json::Object{{"channel", 4371}, {"serial", 1}, {"text", "Here"}, {"wac", "0a003028AB"}}).has_value());
    CHECK(events.size() == 2 && events[1].find("cb")->str("wac") == "0a003028AB");
    CHECK(!svc.handle("sim.cb", json::Object{{"channel", 4371}, {"serial", 2}, {"text", "x"}, {"wac", "0g"}}).has_value());
}

// An 8-bit message (a WAP push) carries its user data in hex; a class 0
// one says so. Both are queued for phone-smsd like any message.
static void test_sms_data_and_class() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    events.clear();  // the status with the APN chosen
    CHECK(svc.handle("sim.sms", json::Object{{"from", "1065800"}, {"data", "0006be8c82"}}).has_value());
    CHECK(svc.handle("sim.sms", json::Object{{"from", "10086"}, {"text", "Balance 3.20"}, {"class", 0}}).has_value());
    CHECK(svc.handle("sim.sms", json::Object{{"from", "10086"}, {"text", "plain"}}).has_value());
    CHECK(!svc.handle("sim.sms", json::Object{{"from", "1065800"}, {"data", "abc"}}).has_value());
    CHECK(!svc.handle("sim.sms", json::Object{{"from", "10086"}, {"text", "x"}, {"class", 7}}).has_value());
    CHECK(events.size() == 3);
    const json::Value* data = events[0].find("sms");
    CHECK(data->str("data") == "0006be8c82" && data->str("text").empty() && !data->find("class"));
    CHECK(events[1].find("sms")->num("class") == 0 && !events[1].find("sms")->find("data"));
    CHECK(!events[2].find("sms")->find("class") && !events[2].find("sms")->find("data"));
    CHECK(std::get<json::Array>(*svc.handle("sms.pending", json::Object{})).size() == 3);
    CHECK(tel::to_hex(std::string("\x00\xbe\x0f", 3)) == "00be0f");
    CHECK(tel::valid_hex("00AbFf", 3) && !tel::valid_hex("00AbFf", 2) && !tel::valid_hex("0", 8) && tel::valid_hex("", 0));
}

// A call the shell declines for the block list is logged as blocked.
static void test_blocked_call() {
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto r = svc.handle("sim.ring", json::Object{{"number", "13700000001"}});
    CHECK(r.has_value());
    CHECK(svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}, {"blocked", true}}).has_value());
    r = svc.handle("sim.ring", json::Object{{"number", "13700000002"}});
    CHECK(svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}}).has_value());
    auto log = std::get<json::Array>(*svc.handle("log", json::Object{}));
    CHECK(log.size() == 2 && log[0].str("result") == "rejected" && log[1].str("result") == "blocked" && log[1].str("number") == "13700000001");
}

static void test_sim_lock() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events());
    svc.attach(&sim, &sim);
    auto status = [&] { return *svc.handle("status", json::Object{}); };
    auto unlocked = [&] {
        for (auto it = events.rbegin(); it != events.rend(); ++it)
            if (it->str("event") == "unlock") return it->flag("ok");
        return false;
    };
    CHECK(status().str("sim") == "ready");
    CHECK(svc.handle("sim.lock", json::Object{{"pin", "1234"}}).has_value());
    CHECK(status().str("sim") == "pin" && status().num("sim_tries") == 3 && !status().flag("registered"));
    CHECK(!svc.handle("dial", json::Object{{"number", "10086"}}).has_value());
    // An emergency call goes out with the SIM locked (3GPP TS 22.101).
    auto sos = svc.handle("dial", json::Object{{"number", "112"}});
    CHECK(sos.has_value());
    if (sos) svc.handle("hangup", json::Object{{"call_id", sos->str("call_id")}});
    CHECK(!svc.handle("sim.unlock", json::Object{{"pin", "12"}}).has_value());
    CHECK(svc.handle("sim.unlock", json::Object{{"pin", "0000"}}).has_value());
    loop.advance(300ms);
    CHECK(!unlocked() && status().num("sim_tries") == 2);
    svc.handle("sim.unlock", json::Object{{"pin", "0000"}});
    svc.handle("sim.unlock", json::Object{{"pin", "0000"}});
    loop.advance(300ms);
    CHECK(status().str("sim") == "puk" && status().num("sim_tries") == 10);
    CHECK(svc.handle("sim.unlock", json::Object{{"puk", "12345678"}, {"pin", "4321"}}).has_value());
    loop.advance(300ms);
    CHECK(unlocked() && status().str("sim") == "ready" && status().flag("registered"));
}

// Settings › SIM lock: the PIN lock off and on, the PIN changed; wrong PINs
// use up the tries and end in the PUK.
static void test_sim_pin_settings() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events());
    svc.attach(&sim, &sim);
    auto status = [&] { return *svc.handle("status", json::Object{}); };
    auto pin_ok = [&] {
        for (auto it = events.rbegin(); it != events.rend(); ++it)
            if (it->str("event") == "pin") return it->flag("ok");
        return false;
    };
    CHECK(!status().flag("pin_lock"));
    CHECK(!svc.handle("sim.change_pin", json::Object{{"pin", "1234"}, {"new_pin", "2468"}}).has_value());
    CHECK(svc.handle("sim.pin_lock", json::Object{{"pin", "1234"}, {"on", true}}).has_value());
    loop.advance(300ms);
    CHECK(pin_ok() && status().flag("pin_lock"));
    CHECK(svc.handle("sim.change_pin", json::Object{{"pin", "1234"}, {"new_pin", "2468"}}).has_value());
    loop.advance(300ms);
    CHECK(pin_ok());
    svc.handle("sim.pin_lock", json::Object{{"pin", "1234"}, {"on", false}});
    loop.advance(300ms);
    CHECK(!pin_ok() && status().flag("pin_lock"));
    CHECK(svc.handle("sim.pin_lock", json::Object{{"pin", "2468"}, {"on", false}}).has_value());
    loop.advance(300ms);
    CHECK(pin_ok() && !status().flag("pin_lock"));
    for (int i = 0; i < 3; i++) svc.handle("sim.pin_lock", json::Object{{"pin", "0000"}, {"on", true}});
    loop.advance(300ms);
    CHECK(status().str("sim") == "puk" && !status().flag("registered"));
}

static bool luhn(std::string_view digits) {
    int sum = 0;
    for (size_t i = 0; i < digits.size(); ++i) {
        int d = digits[digits.size() - 1 - i] - '0';
        if (i % 2) d = d * 2 > 9 ? d * 2 - 9 : d * 2;
        sum += d;
    }
    return sum % 10 == 0;
}

static void test_imei() {
    CHECK(luhn("490154203237518") && !luhn("490154203237519"));
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events());
    svc.attach(&sim, &sim);
    std::string imei = svc.handle("status", json::Object{})->str("imei");
    CHECK(imei.size() == 15 && imei.starts_with("86") && luhn(imei));
    CHECK(std::ranges::all_of(imei, [](char c) { return c >= '0' && c <= '9'; }));
    svc.handle("sim.lock", json::Object{{"pin", "1234"}});
    CHECK(svc.handle("status", json::Object{})->str("imei") == imei);
}

// Airplane mode and mobile data: with the radio off the phone is on no
// network (calls, SMS, USSD and incoming calls refused) but an emergency
// number powers it up and rings; both switches survive a restart.
static void test_radio() {
    std::string dir = temp_dir();
    auto refused = [](const std::expected<json::Value, std::string>& r, std::string_view why) { return !r && r.error() == why; };
    {
        tel::Loop loop;
        std::vector<json::Value> events;
        tel::Service svc(dir, [&](const json::Value& ev) { events.push_back(ev); });
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        auto st = [&] { return *svc.handle("status", json::Object{}); };
        CHECK(st().flag("radio") && st().flag("data") && st().str("data_state") == "connected");
        auto status = st();
        const json::Value* ifaces = status.find("data_ifaces");
        CHECK(ifaces && ifaces->is_array() && std::get<json::Array>(*ifaces) == json::Array{json::Value(tel::kSimDataIface)});
        CHECK(svc.handle("data.set", json::Object{{"on", false}}).has_value());
        CHECK(st().str("data_state") == "off" && st().flag("registered"));

        std::string id = svc.handle("dial", json::Object{{"number", "13800000001"}})->str("call_id");
        loop.advance(1500ms);
        CHECK(svc.handle("radio.set", json::Object{{"on", false}}).has_value());
        CHECK(!st().flag("radio") && !st().flag("registered") && st().num("signal") == 0 && st().str("operator").empty());
        CHECK(std::get<json::Array>(*svc.handle("calls", json::Object{})).empty());
        CHECK(refused(svc.handle("dial", json::Object{{"number", "10086"}}), "the radio is off"));
        CHECK(refused(svc.handle("sms.send", json::Object{{"to", "10086"}, {"text", "hi"}}), "the radio is off"));
        CHECK(refused(svc.handle("sim.ring", json::Object{{"number", "13800000002"}}), "the radio is off"));
        CHECK(refused(svc.handle("ussd.initiate", json::Object{{"code", "*100#"}}), "the radio is off"));

        events.clear();
        auto sos = svc.handle("dial", json::Object{{"number", "112"}});
        CHECK(sos.has_value());
        CHECK(!events.empty() && events.front().str("event") == "call" && events.front().find("call")->flag("emergency"));
        loop.advance(600ms);
        CHECK(st().flag("radio") && st().flag("registered"));
        loop.advance(1200ms);
        auto calls = std::get<json::Array>(*svc.handle("calls", json::Object{}));
        CHECK(calls.size() == 1 && calls[0].str("state") == "active" && calls[0].flag("emergency"));
        CHECK(refused(svc.handle("radio.set", json::Object{{"on", false}}), "an emergency call is in progress"));
        CHECK(svc.handle("hangup", json::Object{{"call_id", sos->str("call_id")}}).has_value());
        CHECK(svc.handle("radio.set", json::Object{{"on", false}}).has_value());
    }
    {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        auto st = *svc.handle("status", json::Object{});
        CHECK(!st.flag("radio", true) && !st.flag("data", true) && !st.flag("registered"));
        CHECK(svc.handle("radio.set", json::Object{{"on", true}}).has_value());
        st = *svc.handle("status", json::Object{});
        CHECK(st.flag("registered") && st.str("data_state") == "off");
    }
    std::filesystem::remove_all(dir);
}

// An emergency call dialled in airplane mode waits for the radio (its
// waiting: radio, which the call screen says) from its first event until
// the radio is on, which another event, still dialing, says; so does
// `calls` meanwhile. radio.set turning it on sooner ends the wait at once.
// With the radio on, nothing is waited for; hung up while it waits, the
// call ends without it. The call screen used to say
// "Calling 112..." throughout.
static void test_emergency_call_waits_for_the_radio() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto calls = [&] { return std::get<json::Array>(*svc.handle("calls", json::Object{})); };
    using Said = std::vector<std::pair<std::string, std::string>>;
    // The call events since `events` was cleared: state and waiting.
    auto said = [&] {
        Said out;
        for (const auto& e : events)
            if (e.str("event") == "call") out.emplace_back(e.find("call")->str("state"), e.find("call")->str("waiting"));
        return out;
    };
    auto sos = [&] { return svc.handle("dial", json::Object{{"number", "112"}})->str("call_id"); };
    auto radio = [&](bool on) { return svc.handle("radio.set", json::Object{{"on", on}}).has_value(); };

    CHECK(radio(false));
    events.clear();
    std::string id = sos();
    loop.advance(400ms);
    CHECK(said() == (Said{{"dialing", "radio"}}));
    CHECK(calls().size() == 1 && calls()[0].str("state") == "dialing" && calls()[0].str("waiting") == "radio");
    loop.advance(200ms);
    CHECK(said() == (Said{{"dialing", "radio"}, {"dialing", ""}}));
    CHECK(calls().size() == 1 && calls()[0].str("state") == "dialing" && !calls()[0].find("waiting"));
    loop.advance(1200ms);
    CHECK(said() == (Said{{"dialing", "radio"}, {"dialing", ""}, {"alerting", ""}, {"active", ""}}));
    CHECK(svc.handle("hangup", json::Object{{"call_id", id}}).has_value());

    CHECK(radio(false));
    events.clear();
    id = sos();
    loop.advance(100ms);
    CHECK(radio(true));
    CHECK(said() == (Said{{"dialing", "radio"}, {"dialing", ""}}));
    loop.advance(1700ms);
    CHECK(said() == (Said{{"dialing", "radio"}, {"dialing", ""}, {"alerting", ""}, {"active", ""}}));
    CHECK(svc.handle("hangup", json::Object{{"call_id", id}}).has_value());

    events.clear();
    id = sos();
    loop.advance(1300ms);
    CHECK(said() == (Said{{"dialing", ""}, {"alerting", ""}, {"active", ""}}));
    CHECK(svc.handle("hangup", json::Object{{"call_id", id}}).has_value());

    CHECK(radio(false));
    events.clear();
    id = sos();
    loop.advance(100ms);
    CHECK(svc.handle("hangup", json::Object{{"call_id", id}}).has_value());
    loop.advance(1700ms);
    CHECK(said() == (Said{{"dialing", "radio"}, {"ended", ""}}));
}

// The SIM taken out: nothing registers, the calls up end but an emergency
// call, only the phone's own emergency numbers go out (the SIM's went with
// it, the radio powering up for them in airplane mode too), and messages,
// USSD, the phone book and the PIN say why; put back, it registers again,
// or asks for its PIN when its lock is on.
static void test_sim_card() {
    auto net = tel::SimNetwork::parse(R"({"emergency_numbers":["000"]})");
    CHECK(net.has_value());
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), *net);
    svc.attach(&sim, &sim);
    auto st = [&] { return *svc.handle("status", json::Object{}); };
    auto refused = [](const std::expected<json::Value, std::string>& r, std::string_view why) { return !r && r.error() == why; };
    auto calls = [&] { return std::get<json::Array>(*svc.handle("calls", json::Object{})); };
    auto card = [&](bool in) { return svc.handle("sim.tray", json::Object{{"in", in}}).has_value(); };
    auto dial = [&](const std::string& number) { return svc.handle("dial", json::Object{{"number", number}}); };
    auto ended = [&](const std::string& id) {
        for (auto it = events.rbegin(); it != events.rend(); ++it)
            if (it->str("event") == "call" && it->find("call")->str("id") == id && it->find("call")->str("state") == "ended")
                return it->find("call")->str("reason");
        return std::string("not ended");
    };
    CHECK(!svc.handle("sim.tray", json::Object{}).has_value() && !svc.handle("sim.tray", json::Object{{"in", "no"}}).has_value());

    std::string call = dial("13800000001")->str("call_id");
    loop.advance(1400ms);
    std::string sos = dial("112")->str("call_id");
    loop.advance(1400ms);
    CHECK(calls().size() == 2);
    CHECK(card(false));
    CHECK(ended(call) == "dropped" && calls().size() == 1 && calls()[0].str("id") == sos && calls()[0].str("state") == "active");
    auto s = st();
    CHECK(s.str("sim") == "absent" && !s.flag("registered") && s.num("signal") == 0 && s.str("operator").empty() && s.str("own").empty());
    CHECK(!s.find("sim_emergency_numbers") && s.str("data_state") == "idle" && !s.find("data_ip") && s.flag("radio"));
    CHECK(numbers_in(s, "emergency_numbers") == (std::vector<std::string>{"112", "911"}));
    CHECK(tel::contract_problems(sim.status()).empty());
    CHECK(svc.handle("hangup", json::Object{{"call_id", sos}}).has_value());

    CHECK(refused(dial("10086"), "no SIM card"));
    CHECK(refused(dial("000"), "no SIM card"));
    CHECK(refused(svc.handle("sms.send", json::Object{{"to", "10086"}, {"text", "hi"}}), "no SIM card"));
    CHECK(refused(svc.handle("ussd.initiate", json::Object{{"code", "*100#"}}), "no SIM card"));
    CHECK(refused(svc.handle("phonebook.read", json::Object{}), "no SIM card"));
    CHECK(refused(svc.handle("sim.unlock", json::Object{{"pin", "1234"}}), "no SIM card"));
    CHECK(refused(svc.handle("sim.ring", json::Object{{"number", "13800000002"}}), "not registered on the network"));
    for (bool airplane : {false, true}) {
        CHECK(svc.handle("radio.set", json::Object{{"on", !airplane}}).has_value());
        auto r = dial("112");
        CHECK(r.has_value());
        loop.advance(1900ms);
        CHECK(calls().size() == 1 && calls()[0].str("state") == "active" && calls()[0].flag("emergency"));
        CHECK(svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}}).has_value());
        CHECK(st().flag("radio") && st().str("sim") == "absent");
    }

    CHECK(card(true));
    s = st();
    CHECK(s.str("sim") == "ready" && s.flag("registered") && s.str("data_state") == "connected" && s.find("sim_emergency_numbers"));
    auto sim_sos = dial("000");
    CHECK(sim_sos.has_value() && calls().size() == 1 && calls()[0].flag("emergency"));
    if (sim_sos) svc.handle("hangup", json::Object{{"call_id", sim_sos->str("call_id")}});

    CHECK(svc.handle("sim.pin_lock", json::Object{{"pin", "1234"}, {"on", true}}).has_value());
    loop.advance(300ms);
    CHECK(card(false) && card(true));
    CHECK(st().str("sim") == "pin" && st().num("sim_tries") == 3 && !st().flag("registered"));
    CHECK(svc.handle("sim.unlock", json::Object{{"pin", "1234"}}).has_value());
    loop.advance(300ms);
    CHECK(st().str("sim") == "ready" && st().flag("registered"));
}

// The SIM as a secure element (uicc.hpp): channels by handles never given
// twice, their numbers in the class byte, three on the card, the commands
// a channel does not carry, the ARA-M's rules as SEAC lays them out,
// written as the issuer writes them (one given twice stored once, two for
// one applet and app that differ refused and nothing changed, the refresh
// tag moving only with a change), and a card taken out closing every
// channel (one event naming them).
static void test_uicc() {
    for (int n = 0; n <= 19; ++n) CHECK(tel::channel_of(tel::with_channel(0x80, n)) == n && tel::channel_of(tel::with_channel(0x00, n)) == n);
    CHECK(tel::with_channel(0x80, 2) == 0x82 && tel::with_channel(0x80, 4) == 0xC0 && tel::with_channel(0x90, 19) == 0xDF);

    tel::SimCard card;
    std::string hash(32, '\x11'), aid(tel::kSimPurseAid);
    auto refresh = [&] {
        auto ch = card.open(tel::kAramAid);
        if (!ch) return "refused: " + ch.error();
        auto r = card.transmit(ch->number, std::string{static_cast<char>(tel::with_channel(0x80, ch->number)), '\xCA', '\xDF', '\x20', '\x00'});
        card.close(ch->number);
        return r ? tel::to_hex(*r) : "refused: " + r.error();
    };
    CHECK(tel::to_hex(card.all_rules()) == "ff4000" && refresh() == "df2008" "0000000000000000" "9000");
    CHECK(card.issue_rules({{aid, hash, "\x01"}, {"", "", std::string(1, '\0')}}).has_value());
    std::string purse = "4f0b" + tel::to_hex(tel::kSimPurseAid), app = "c120" + tel::to_hex(hash);
    CHECK(tel::to_hex(card.all_rules()) == "ff4045" "e236" "e12f" + purse + app + "e303d00101" "e20b" "e104" "4f00c100" "e303d00100");
    CHECK(refresh() == "df2008" "0000000000000001" "9000");
    CHECK(card.issue_rules({{aid, hash, "\x01", std::string(1, '\0')}}).has_value());
    std::string one = "ff403b" "e239" "e12f" + purse + app + "e306d00101d10100";
    CHECK(tel::to_hex(card.all_rules()) == one && refresh() == "df2008" "0000000000000002" "9000");
    CHECK(card.issue_rules({{aid, hash, "\x01", std::string(1, '\0')}, {aid, hash, "\x01", std::string(1, '\0')}}).has_value());
    CHECK(tel::to_hex(card.all_rules()) == one && refresh() == "df2008" "0000000000000002" "9000");
    auto conflict = card.issue_rules({{"", "", "\x01"}, {aid, hash, "\x01"}, {aid, hash, std::string(1, '\0')}});
    CHECK(!conflict && conflict.error() == "rules: two for one applet and app that differ");
    CHECK(tel::to_hex(card.all_rules()) == one && refresh() == "df2008" "0000000000000002" "9000");

    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events());
    svc.attach(&sim, &sim);
    auto refused = [](const std::expected<json::Value, std::string>& r, std::string_view why) { return !r && r.error() == why; };
    auto open = [&](std::string_view aid) { return svc.handle("uicc.open", json::Object{{"aid", tel::to_hex(aid)}}); };
    auto send = [&](const std::string& ch, const std::string& apdu) { return svc.handle("uicc.transmit", json::Object{{"channel", ch}, {"apdu", apdu}}); };
    auto uicc = [&](json::Object o) { return *svc.handle("sim.uicc", std::move(o)); };
    CHECK(svc.handle("uicc.state", json::Object{})->flag("card"));
    CHECK(uicc({{"balance", 500}}).num("balance") == 500);

    auto ch = open(tel::kSimPurseAid);
    CHECK(ch && ch->str("channel") == "u1" && ch->str("select") == "9000");
    CHECK(send("u1", "805c000204")->str("apdu") == "000001f49000");
    CHECK(send("u1", "80520000040000006404")->str("apdu") == "000002589000" && uicc({}).num("balance") == 600);
    CHECK(send("u1", "8054000004000000010400000001")->str("apdu") == "6982");
    CHECK(refused(send("u1", "00700080"), tel::kUiccNotOnChannel) && refused(send("u1", "00a4040009" + tel::to_hex(tel::kAramAid)), tel::kUiccNotOnChannel));
    CHECK(refused(send("u1", "80"), "apdu: 4 to 261 bytes in hex") && refused(send("u9", "805c000204"), tel::kUiccClosed));
    CHECK(refused(open("\xA0\x00\x00\x00\x03"sv), tel::kUiccNoApplet) && refused(svc.handle("uicc.open", json::Object{{"aid", "a000"}}), "aid: 5 to 16 bytes in hex"));

    std::string many = "[", twice = "[";
    for (int i = 0; i < 16; ++i) {
        many += std::format(R"({}{{"aid":"{}","app":"{}{:02x}","apdu":"always"}})", i ? "," : "", tel::to_hex(tel::kSimPurseAid), std::string(62, 'a'), i);
        twice += std::format(R"({}{{"aid":"{}","app":"{}","apdu":"always"}})", i ? "," : "", tel::to_hex(tel::kSimPurseAid), std::string(64, 'a' + i % 6));
    }
    constexpr char bad_rules[] = "rules: at most 16 of {aid (5 to 16 bytes or none), app (a SHA-1 or SHA-256 or none), apdu (always, never or "
                                 "8-byte filters) in hex, nfc (always, never or none)}";
    CHECK(refused(svc.handle("sim.uicc", *json::parse(R"({"rules":[{"app":"1234"}]})")), bad_rules));
    CHECK(refused(svc.handle("sim.uicc", *json::parse(R"({"rules":[{"apdu":"always","nfc":"sometimes"}]})")), bad_rules));
    CHECK(refused(svc.handle("sim.uicc", *json::parse(R"({"rules":[{"apdu":"always"},{"apdu":"never"}]})")),
                  "rules: two for one applet and app that differ"));
    CHECK(svc.handle("sim.uicc", *json::parse(R"({"rules":)" + twice + "]}")).has_value());
    CHECK(tel::to_hex(sim.uicc_card().all_rules()).starts_with("ff40820150"));
    CHECK(svc.handle("sim.uicc", *json::parse(R"({"rules":)" + many + "]}")).has_value());
    auto ara = open(tel::kAramAid);
    CHECK(ara && ara->str("channel") == "u2");
    std::string first = send("u2", "80caff4000")->str("apdu"), all = first.substr(0, first.size() - 4);
    CHECK(first.size() == 2 * 258 && first.starts_with("ff40820380") && first.ends_with("9000"));
    for (int i = 0; i < 4; ++i) {
        std::string next = send("u2", "80caff6000")->str("apdu");
        if (next == "6a88") break;
        CHECK(next.ends_with("9000"));
        all += next.substr(0, next.size() - 4);
    }
    tel::SimCard many_card;
    std::vector<tel::SimCard::Rule> rs;
    for (int i = 0; i < 16; ++i) rs.push_back({std::string(tel::kSimPurseAid), *tel::from_hex(std::string(62, 'a') + std::format("{:02x}", i), 32), "\x01"});
    CHECK(many_card.issue_rules(rs).has_value());
    CHECK(all == tel::to_hex(many_card.all_rules()) && all.size() == 2 * 901);
    CHECK(send("u2", "80cadf2000")->str("apdu") == "df2008" "0000000000000002" "9000");

    CHECK(open(tel::kSimPurseAid)->str("channel") == "u3");
    CHECK(refused(open(tel::kSimPurseAid), tel::kUiccNoChannel));
    CHECK(svc.handle("uicc.close", json::Object{{"channel", "u3"}}).has_value() && refused(send("u3", "805c000204"), tel::kUiccClosed));
    auto again = open(tel::kSimPurseAid);
    CHECK(again && again->str("channel") == "u4" && uicc({}).num("channels") == 3);
    CHECK(send("u4", "805c000204")->str("apdu") == "000002589000");

    events.clear();
    CHECK(svc.handle("sim.tray", json::Object{{"in", false}}).has_value());
    auto gone = std::ranges::find_if(events, [](const json::Value& e) { return e.str("event") == "uicc"; });
    CHECK(gone != events.end() && json::dump(*gone->find("closed")) == R"(["u1","u2","u4"])");
    CHECK(uicc({}).num("channels") == 0 && refused(send("u1", "805c000204"), tel::kUiccClosed) && refused(send("u4", "805c000204"), tel::kUiccClosed));
    CHECK(!svc.handle("uicc.state", json::Object{})->flag("card") && refused(open(tel::kSimPurseAid), "no SIM card"));
    CHECK(svc.handle("sim.tray", json::Object{{"in", true}}).has_value());
    auto back = open(tel::kSimPurseAid);
    CHECK(back && back->str("channel") == "u5" && send("u5", "805c000204")->str("apdu") == "000002589000");
    CHECK(svc.handle("sim.uicc", json::Object{{"aram", false}}).has_value() && refused(open(tel::kAramAid), tel::kUiccNoApplet));

    CHECK(svc.handle("sim.uicc", *json::parse(R"({"aram":true,"rules":[{"aid":")" + tel::to_hex(tel::kSimPurseAid) +
                                              R"(","apdu":"never","nfc":"always"}]})"))
              .has_value());
    auto nfc = open(tel::kAramAid);
    CHECK(nfc && send(nfc->str("channel"), "80caff4000")->str("apdu") == "ff401b" "e219" "e10f" + purse + "c100" "e306d00100d10101" "9000");
}

// A card with access rule files instead of an ARA-M (SimCard::set_arf):
// its PKCS#15 application an applet once there, its files read by SELECT
// by file ID and READ BINARY, byte for byte SEAC v1.1 Annex C's first
// example but for the refresh tag (which moves with a change of the rules
// only), padded with 'FF'; through uicc.* as nfcd reads them, set by
// sim.uicc's arf and arf_rules, which are refused when they do not read.
static void test_uicc_arf() {
    tel::SimCard card;
    CHECK(!card.open(tel::kPkcs15Aid).has_value());
    card.set_arf(true);
    auto aid = [](char n) { return std::string("\xA0\x00\x00\x01\x51"sv) + n; };
    std::string hash1(20, '\x11'), never(1, '\0');
    std::vector<tel::SimCard::Rule> example = {{aid(1), "", never}, {aid(2), hash1}, {aid(3), hash1}, {"", ""}};
    card.set_arf_rules(example);
    auto ch = card.open(tel::kPkcs15Aid);
    CHECK(ch && ch->select == "\x90\x00"sv);
    int n = ch ? ch->number : 1;
    std::string cla(1, static_cast<char>(tel::with_channel(0x00, n)));
    auto send = [&](std::string_view apdu) {
        auto r = card.transmit(n, cla + std::string(apdu));
        return r ? tel::to_hex(*r) : "refused: " + r.error();
    };
    auto read = [&](std::string_view fid) {
        std::string fcp = send(std::string("\xA4\x00\x04\x02"sv) + std::string(fid) + '\0');
        if (fcp.size() != 2 * 16 || !fcp.starts_with("620c82024121" "8302" + tel::to_hex(fid) + "8002") || !fcp.ends_with("9000")) return "select: " + fcp;
        size_t size = std::stoul(fcp.substr(24, 4), nullptr, 16);
        std::string out;
        while (out.size() < 2 * size) {
            size_t off = out.size() / 2, len = std::min<size_t>(253, size - off);
            std::string r = send(std::string{'\xB0', static_cast<char>(off >> 8), static_cast<char>(off & 0xFF), static_cast<char>(len)});
            if (!r.ends_with("9000")) return "read: " + r;
            out += r.substr(0, r.size() - 4);
        }
        return out;
    };
    CHECK(read("\x50\x31"sv) == "a706300404025207" + std::string(16, 'f'));
    CHECK(read("\x52\x07"sv) == "a129" "3000" "300f0c0d" "4750205345204163632043746c" "a114" "3012" "060a2a864886fc6b81480101" "300404024200" +
                                     std::string(10, 'f'));
    CHECK(read("\x42\x00"sv) == "30100408" "0000000000000002" "300404024300" + std::string(28, 'f'));
    CHECK(read("\x43\x00"sv) == "3010a0080406a00000015101300404024310" "3010a0080406a00000015102300404024311"
                                "3010a0080406a00000015103300404024311" "30088200300404024312");
    CHECK(read("\x43\x10"sv) == std::string(32, 'f'));
    CHECK(read("\x43\x11"sv) == "30160414" + std::string(40, '1') + std::string(16, 'f'));
    CHECK(read("\x43\x12"sv) == "3000" + std::string(28, 'f'));
    CHECK(send("\xA4\x00\x04\x02\x43\x13\x00"sv) == "6a82");
    CHECK(send("\xB0\x00\x0E\x04"sv) == "ffff" "6282" && send("\xB0\x00\x10\x01"sv) == "6b00");
    CHECK(send("\xA4\x00\x0C\x02\x43\x10"sv) == "9000" && send("\xA4\x04\x00\x02\x43\x10"sv) == "6a86" && send("\xCA\x00\x00\x00"sv) == "6d00");
    CHECK(tel::to_hex(card.transmit(n, std::string{static_cast<char>(tel::with_channel(0x80, n)), '\xB0', '\x00', '\x00', '\x01'}).value_or("")) == "6e00");
    auto fresh = card.open(tel::kPkcs15Aid);
    CHECK(fresh && tel::to_hex(card.transmit(fresh->number, std::string{static_cast<char>(tel::with_channel(0x00, fresh->number)), '\xB0', '\x00',
                                                                         '\x00', '\x01'})
                                   .value_or("")) == "6986");
    if (fresh) card.close(fresh->number);

    card.set_arf_rules(example);
    CHECK(read("\x42\x00"sv).substr(8, 16) == "0000000000000002");
    card.set_arf_rules({{aid(1), hash1, std::string("\x80\xCA\x00\x00\xFF\xFF\x00\x00"sv), never}});
    CHECK(read("\x42\x00"sv).substr(8, 16) == "0000000000000003");
    CHECK(read("\x43\x00"sv) == "3010a0080406a00000015101300404024310" + std::string(28, 'f'));
    CHECK(read("\x43\x10"sv) == "302b0414" + std::string(40, '1') + "a013" "a00c" "a10a" "040880ca0000ffff0000" "a103800100" + std::string(6, 'f'));
    card.set_arf(false);
    CHECK(!card.open(tel::kPkcs15Aid).has_value());

    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events());
    svc.attach(&sim, &sim);
    auto refused = [](const std::expected<json::Value, std::string>& r, std::string_view why) { return !r && r.error() == why; };
    auto open = [&](std::string_view a) { return svc.handle("uicc.open", json::Object{{"aid", tel::to_hex(a)}}); };
    auto transmit = [&](const std::string& c, const std::string& apdu) { return svc.handle("uicc.transmit", json::Object{{"channel", c}, {"apdu", apdu}}); };
    CHECK(refused(open(tel::kPkcs15Aid), tel::kUiccNoApplet));
    std::string purse = tel::to_hex(tel::kSimPurseAid), wallet(64, 'a');
    CHECK(svc.handle("sim.uicc", *json::parse(R"({"aram":false,"arf":true,"arf_rules":[{"aid":")" + purse + R"(","app":")" + wallet +
                                              R"("},{"apdu":"never"}]})"))
              .has_value());
    CHECK(refused(open(tel::kAramAid), tel::kUiccNoApplet));
    auto p = open(tel::kPkcs15Aid);
    CHECK(p && p->str("select") == "9000");
    std::string c = p ? p->str("channel") : "";
    CHECK(transmit(c, "00a4000402431000")->str("apdu") == "620c820241218302431080020030" "9000");
    CHECK(transmit(c, "00b0000030")->str("apdu") == "3022" "0420" + wallet + std::string(24, 'f') + "9000");
    CHECK(transmit(c, "00a4000402430000")->str("apdu") == "620c820241218302430080020030" "9000");
    CHECK(transmit(c, "00b0000030")->str("apdu") == "3015a00d040b" + purse + "300404024310" "30088200300404024311" + std::string(30, 'f') + "9000");
    CHECK(transmit(c, "00a4000402431100")->str("apdu") == "620c820241218302431180020010" "9000");
    CHECK(transmit(c, "00b0000010")->str("apdu") == std::string(32, 'f') + "9000");
    constexpr char bad_arf[] = "arf_rules: at most 16 of {aid (5 to 16 bytes or none), app (a SHA-1 or SHA-256 or none), apdu (always, never or "
                               "8-byte filters) in hex, nfc (always, never or none)}";
    CHECK(refused(svc.handle("sim.uicc", *json::parse(R"({"arf_rules":[{"app":"1234"}]})")), bad_arf));
    CHECK(refused(svc.handle("sim.uicc", *json::parse(R"({"arf":"yes"})")), "arf: true or false"));
    CHECK(svc.handle("sim.uicc", *json::parse(R"({"arf":false})")).has_value() && refused(open(tel::kPkcs15Aid), tel::kUiccNoApplet));
}

// EF_DIR as the modem reads it (SimCard::dir, uicc.dir): the USIM's
// application template and, with the ARF, the PKCS#15 application's under
// the AID it has (one only EF_DIR names opening where kPkcs15Aid no longer
// does), each a record of 32 bytes padded with 'FF', then one not used;
// none without EF_DIR or without the card; sim.uicc's arf_aid and ef_dir,
// refused when they do not read.
static void test_uicc_dir() {
    auto joined = [](const std::expected<std::vector<std::string>, std::string>& r) {
        if (!r) return "refused: " + r.error();
        std::string out;
        for (const auto& b : *r) out += (out.empty() ? "" : " ") + tel::to_hex(b);
        return out;
    };
    const std::string usim = "6118" "4f10" "a0000000871002ff86ffff89ffffffff" "5004" "5553494d" + std::string(12, 'f'),
                      pkcs15 = "6117" "4f0c" "a000000063504b43532d3135" "5007" "504b4353233135" + std::string(14, 'f'),
                      cia = "6115" "4f0a" "e828bd080f4b4152494f" "5007" "504b4353233135" + std::string(18, 'f'), unused(64, 'f');
    const std::string cia_aid("\xE8\x28\xBD\x08\x0F" "KARIO");
    tel::SimCard card;
    CHECK(joined(card.dir()) == usim + " " + unused);
    card.set_arf(true);
    CHECK(joined(card.dir()) == usim + " " + pkcs15 + " " + unused);
    card.set_arf_aid(cia_aid);
    CHECK(joined(card.dir()) == usim + " " + cia + " " + unused);
    CHECK(!card.open(tel::kPkcs15Aid).has_value());
    auto ch = card.open(cia_aid);
    int n = ch ? ch->number : 1;
    auto odf = card.transmit(n, std::string{static_cast<char>(tel::with_channel(0x00, n)), '\xA4', '\x00', '\x04', '\x02', '\x50', '\x31', '\x00'});
    CHECK(ch && odf && tel::to_hex(*odf).ends_with("9000"));
    card.close(n);
    card.set_ef_dir(false);
    CHECK(joined(card.dir()) == std::string("refused: ") + tel::kUiccNoDir);

    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events());
    svc.attach(&sim, &sim);
    auto refused = [](const std::expected<json::Value, std::string>& r, std::string_view why) { return !r && r.error() == why; };
    auto dir = [&]() -> std::string {
        auto r = svc.handle("uicc.dir", json::Object{});
        if (!r) return "refused: " + r.error();
        const json::Value* records = r->find("records");
        if (!records || !records->is_array()) return "no records";
        std::string out;
        for (const auto& b : std::get<json::Array>(*records)) out += (out.empty() ? "" : " ") + (b.is_string() ? std::get<std::string>(b) : "?");
        return out;
    };
    CHECK(dir() == usim + " " + unused);
    CHECK(svc.handle("sim.uicc", *json::parse(R"({"aram":false,"arf":true,"arf_aid":"E828BD080F4B4152494F"})")).has_value());
    CHECK(dir() == usim + " " + cia + " " + unused);
    CHECK(refused(svc.handle("uicc.open", json::Object{{"aid", tel::to_hex(tel::kPkcs15Aid)}}), tel::kUiccNoApplet));
    auto p = svc.handle("uicc.open", json::Object{{"aid", tel::to_hex(cia_aid)}});
    CHECK(p && svc.handle("uicc.transmit", json::Object{{"channel", p->str("channel")}, {"apdu", "00a4000402503100"}})->str("apdu").ends_with("9000"));
    CHECK(refused(svc.handle("sim.uicc", *json::parse(R"({"arf_aid":"a0000000"})")), "arf_aid: 5 to 16 bytes in hex"));
    CHECK(refused(svc.handle("sim.uicc", *json::parse(R"({"arf_aid":7})")), "arf_aid: 5 to 16 bytes in hex"));
    CHECK(refused(svc.handle("sim.uicc", *json::parse(R"({"ef_dir":"no"})")), "ef_dir: true or false"));
    CHECK(svc.handle("sim.uicc", *json::parse(R"({"ef_dir":false})")).has_value() && dir() == std::string("refused: ") + tel::kUiccNoDir);
    CHECK(svc.handle("sim.uicc", *json::parse(R"({"ef_dir":true,"arf_aid":"A000000063504B43532D3135"})")).has_value());
    CHECK(dir() == usim + " " + pkcs15 + " " + unused);
    CHECK(svc.handle("sim.tray", json::Object{{"in", false}}).has_value() && dir() == "refused: no SIM card");
}

// EF_ECC on the simulated card (SimCard::ecc, sim.uicc's ecc): none at
// first, its numbers in their order as given, none again. Its numbers of 2
// to 6 digits, each once (ecc_numbers), are the SIM's emergency numbers
// while the simulated network names none, as MmModem takes the board's
// program's while ModemManager names none: in the status and the
// emergency list, dialled as emergency calls, none with the card out and
// back with it; the network's when it names some. ecc refused when it does
// not read. The card's EF_ECC used to count for nothing.
static void test_uicc_ecc() {
    using V = std::vector<std::string>;
    tel::SimCard card;
    CHECK(!card.ecc() && card.ecc().error() == tel::kUiccNoEcc);
    card.set_ecc(V{"123", "08", "1", "123"});
    CHECK(card.ecc() && *card.ecc() == (V{"123", "08", "1", "123"}));
    card.set_ecc(std::nullopt);
    CHECK(!card.ecc() && card.ecc().error() == tel::kUiccNoEcc);
    CHECK(tel::ecc_numbers({"123", "08", "1", "123", "999999", "1234567", "12a", ""}) == (V{"123", "08", "999999"}));

    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events());
    svc.attach(&sim, &sim);
    auto st = [&] { return *svc.handle("status", json::Object{}); };
    auto refused = [](const std::expected<json::Value, std::string>& r, std::string_view why) { return !r && r.error() == why; };
    auto emergency_call = [&](const std::string& number) {
        auto r = svc.handle("dial", json::Object{{"number", number}});
        if (!r) return std::string("refused: " + r.error());
        auto calls = std::get<json::Array>(*svc.handle("calls", json::Object{}));
        bool sos = !calls.empty() && calls.back().flag("emergency");
        svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}});
        return std::string(sos ? "emergency" : "ordinary");
    };
    CHECK(numbers_in(st(), "sim_emergency_numbers").empty() && emergency_call("123") == "ordinary");
    CHECK(svc.handle("sim.uicc", *json::parse(R"({"ecc":["123","08","1","123"]})")).has_value());
    CHECK(numbers_in(st(), "sim_emergency_numbers") == (V{"123", "08"}));
    CHECK(numbers_in(st(), "emergency_numbers") == (V{"112", "911", "123", "08"}));
    CHECK(emergency_call("123") == "emergency" && emergency_call("08") == "emergency" && emergency_call("1") == "refused: invalid number '1'");
    CHECK(svc.handle("sim.tray", json::Object{{"in", false}}).has_value());
    CHECK(numbers_in(st(), "sim_emergency_numbers").empty() && emergency_call("123") == "refused: no SIM card");
    CHECK(svc.handle("sim.tray", json::Object{{"in", true}}).has_value());
    CHECK(numbers_in(st(), "sim_emergency_numbers") == (V{"123", "08"}) && emergency_call("123") == "emergency");
    constexpr char bad[] = "ecc: at most 16 numbers of 1 to 6 digits, or false for no EF_ECC";
    for (const char* wrong : {R"({"ecc":true})", R"({"ecc":"112"})", R"({"ecc":[112]})", R"({"ecc":["1234567"]})", R"({"ecc":[""]})", R"({"ecc":["11a"]})",
                              R"({"ecc":["10","11","12","13","14","15","16","17","18","19","20","21","22","23","24","25","26"]})"})
        CHECK(refused(svc.handle("sim.uicc", *json::parse(wrong)), bad));
    CHECK(numbers_in(st(), "sim_emergency_numbers") == (V{"123", "08"}));
    CHECK(svc.handle("sim.uicc", *json::parse(R"({"ecc":false})")).has_value() && numbers_in(st(), "sim_emergency_numbers").empty());
    CHECK(emergency_call("123") == "ordinary");

    auto net = tel::SimNetwork::parse(R"({"emergency_numbers":["000"]})");
    CHECK(net.has_value());
    if (!net) return;
    tel::SimModem listed(loop, {}, *net);
    listed.set_ecc(V{"123"});
    CHECK(listed.status().sim_emergency == (V{"000"}));
}

// A channel to no applet (uicc.open with no aid), the MF its current DF:
// with the PKCS#15 application a DF under the MF (sim.uicc's arf_df) its
// AID selects it no more, EF_DIR's template gives its path, and SELECT by
// file ID goes from the MF down to its files, read as on a channel to it;
// what else is asked there is not found; arf_df refused when it does not
// read, and none puts the application back under its AID.
static void test_uicc_mf() {
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events());
    svc.attach(&sim, &sim);
    auto refused = [](const std::expected<json::Value, std::string>& r, std::string_view why) { return !r && r.error() == why; };
    auto transmit = [&](const std::string& c, const std::string& apdu) {
        auto r = svc.handle("uicc.transmit", json::Object{{"channel", c}, {"apdu", apdu}});
        return r ? r->str("apdu") : "refused: " + r.error();
    };
    auto record = [&](size_t i) {
        auto r = svc.handle("uicc.dir", json::Object{});
        const json::Value* records = r ? r->find("records") : nullptr;
        if (!records || !records->is_array() || std::get<json::Array>(*records).size() <= i) return std::string("none");
        return std::get<json::Array>(*records)[i].is_string() ? std::get<std::string>(std::get<json::Array>(*records)[i]) : "?";
    };
    auto p = svc.handle("uicc.open", json::Object{});
    std::string c = p ? p->str("channel") : "";
    CHECK(p && p->str("select") == "9000" && transmit(c, "00a40004025015") == "6a82" && transmit(c, "00b0000010") == "6986");
    CHECK(svc.handle("uicc.close", json::Object{{"channel", c}}).has_value());

    CHECK(svc.handle("sim.uicc", *json::parse(R"({"aram":false,"arf":true,"arf_df":"5015"})")).has_value());
    CHECK(record(1) == "611d" "4f0c" "a000000063504b43532d3135" "5007" "504b4353233135" "5104" "3f005015" "ff");
    CHECK(refused(svc.handle("uicc.open", json::Object{{"aid", tel::to_hex(tel::kPkcs15Aid)}}), tel::kUiccNoApplet));
    p = svc.handle("uicc.open", json::Object{{"aid", ""}});
    c = p ? p->str("channel") : "";
    CHECK(p && p->str("select") == "9000");
    CHECK(transmit(c, "00a4000402503100") == "6a82" && transmit(c, "00a40004022f0000") == "6a82");
    CHECK(transmit(c, "00a40004023f0000") == "62088202782183023f00" "9000");
    CHECK(transmit(c, "00a4000402501500") == "620882027821830250159000");
    CHECK(transmit(c, "00a4000402503100") == "620c82024121830250318002" "0010" "9000");
    CHECK(transmit(c, "00b0000010") == "a706300404025207" + std::string(16, 'f') + "9000");
    CHECK(transmit(c, "00a40004023f0000").ends_with("9000") && transmit(c, "00a4000402503100") == "6a82" && transmit(c, "00b0000010") == "6986");
    CHECK(transmit(c, "00a4000c025015") == "9000" && transmit(c, "00a4000c02420000") == "9000" && transmit(c, "00b0000004").starts_with("3010"));
    CHECK(transmit(c, "00a40000025015") == "6a86" && transmit(c, "00ca000000") == "6d00");

    CHECK(refused(svc.handle("sim.uicc", *json::parse(R"({"arf_df":"50"})")), "arf_df: a file ID under the MF (2 bytes in hex) or none"));
    CHECK(refused(svc.handle("sim.uicc", *json::parse(R"({"arf_df":"3F00"})")), "arf_df: a file ID under the MF (2 bytes in hex) or none"));
    CHECK(refused(svc.handle("sim.uicc", *json::parse(R"({"arf_df":"501500"})")), "arf_df: a file ID under the MF (2 bytes in hex) or none"));
    CHECK(svc.handle("sim.uicc", *json::parse(R"({"arf_df":""})")).has_value() && record(1).starts_with("6117"));
    CHECK(svc.handle("uicc.open", json::Object{{"aid", tel::to_hex(tel::kPkcs15Aid)}}).has_value());
}

// The simulated card in a file (uicc.hpp), the card phone-nfcd reaches
// over SWP too: with no file it has the purse it comes with, and nothing
// is written until something changes; what nfcd wrote (another purse, a
// reader's debit) is read before each command, another holder of the
// file sees the same, and a top-up is written back with what the file
// held besides (an applet of another kind, nfcd's rules); a purse taken
// out while its channel is open is not found; a file that does not read
// leaves the purses as they were; a command waits while nfcd holds the
// lock of the file's directory. On the emulator nfcd is another user of
// telephonyd's group: the card's file and its copy are group-readable
// (kSimCardMode) whatever the umask, and stay so when the file is read
// back from its copy.
static void test_uicc_file() {
    std::string dir = temp_dir(), file = (std::filesystem::path(dir) / "sim-card" / "sim-card.json").string();
    auto mode = [](const std::string& path) {
        struct stat st{};
        return ::stat(path.c_str(), &st) == 0 ? st.st_mode & 0777 : 0u;
    };
    auto send = [](tel::SimCard& c, int n, std::string_view hex) {
        auto r = c.transmit(n, *tel::from_hex(hex, 261));
        return r ? tel::to_hex(*r) : "refused: " + r.error();
    };
    tel::SimCard card(file);
    CHECK(card.balance() == 0 && !std::filesystem::exists(file));
    auto own = card.open(tel::kSimPurseAid);
    CHECK(own && own->number == 1 && send(card, 1, "815c000204") == "000000009000" && !std::filesystem::exists(file));

    CHECK(tel::statefile::write(file, R"({"applets":[{"aid":"F05550415901","kind":"purse","state":{"balance":900}},)"
                                      R"({"aid":"F0AABBCCDD","kind":"ticket","state":{"rides":2}}],"rules":[{"aid":"8FVQQVkB","app":"C0FFEE","allow":true}]})"));
    CHECK(card.balance() == -1 && send(card, 1, "815c000204") == "6a82" && !card.open(tel::kSimPurseAid));
    std::string aid = *tel::from_hex("F05550415901", 16);
    auto ch = card.open(aid);
    CHECK(ch && ch->number == 2 && send(card, 2, "825c000204") == "000003849000");
    mode_t was = ::umask(0077);
    CHECK(send(card, 2, "82520000040000006404") == "000003e89000");
    ::umask(was);
    CHECK(mode(file) == tel::kSimCardMode && mode(file + ".bak") == tel::kSimCardMode);
    auto saved = tel::statefile::read(file);
    CHECK(saved.found == tel::statefile::Found::kWhole &&
          json::dump(saved.value) == R"({"applets":[{"aid":"F05550415901","kind":"purse","state":{"balance":1000}},)"
                                     R"({"aid":"F0AABBCCDD","kind":"ticket","state":{"rides":2}}],"rules":[{"aid":"8FVQQVkB","allow":true,"app":"C0FFEE"}]})");
    tel::SimCard other(file);
    auto theirs = other.open(aid);
    CHECK(theirs && send(other, theirs->number, "815c000204") == "000003e89000");
    std::ofstream(file, std::ios::trunc) << "{";
    ::chmod(file.c_str(), 0600);
    CHECK(other.balance() == -1 && send(other, theirs->number, "815c000204") == "000003e89000");
    CHECK(mode(file) == tel::kSimCardMode && tel::statefile::read(file).found == tel::statefile::Found::kWhole);

    CHECK(tel::statefile::write(file, R"({"applets":[{"aid":"F05550415901","kind":"purse","state":{"balance":700}}],"rules":[]})"));
    CHECK(send(card, 2, "825c000204") == "000002bc9000" && card.set_balance(300) && other.balance() == 300);
    saved = tel::statefile::read(file);
    CHECK(json::dump(saved.value) == R"({"applets":[{"aid":"F05550415901","kind":"purse","state":{"balance":700}},)"
                                     R"({"aid":"F04B4152494F5055525345","kind":"purse","state":{"balance":300}}],"rules":[]})");

    CHECK(tel::statefile::write(file, "{"));
    CHECK(send(card, 2, "825c000204") == "000002bc9000" && card.balance() == 300);

    CHECK(tel::statefile::write(file, R"({"applets":[{"aid":"F05550415901","kind":"purse","state":{"balance":500}}]})"));
    int fd = ::open((std::filesystem::path(dir) / "sim-card").c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC);
    CHECK(fd >= 0 && ::flock(fd, LOCK_EX) == 0);
    std::atomic<bool> done = false;
    std::string got;
    std::thread topup([&] {
        got = send(card, 2, "82520000040000000104");
        done = true;
    });
    std::this_thread::sleep_for(100ms);
    CHECK(!done);
    ::close(fd);
    topup.join();
    CHECK(got == "000001f59000");
    std::filesystem::remove_all(dir);
}

// The simulated card's ARA-M in its file (uicc.hpp), the one nfcd's side
// of the card reads and writes as the card's issuer (hal/se's ARAMImage
// under "aram": a REF-AR-DO each in upper-case hex, and the refresh tag):
// GET DATA [All] and [Refresh] answer what the file holds now, read under
// the lock of the file's directory; with no file, or a file without an
// ARA-M, there are no rules and the tag is 0; rules that do not read leave
// them as they were; issue_rules writes them into the file as hal/se
// writes them, the tag one past the file's and the rest of what the file
// held as it was, which another holder of the file reads the same; the
// same rules again write nothing, and a file not written leaves the
// rules as the file has them. Before, the rules were this process's own,
// and the file's never answered.
static void test_uicc_aram_file() {
    std::string dir = temp_dir(), file = (std::filesystem::path(dir) / "sim-card" / "sim-card.json").string();
    auto upper = [](std::string s) {
        std::ranges::transform(s, s.begin(), [](unsigned char c) { return static_cast<char>(std::toupper(c)); });
        return s;
    };
    auto get = [](tel::SimCard& c, std::string_view p1p2) {
        auto ch = c.open(tel::kAramAid);
        if (!ch) return "refused: " + ch.error();
        auto r = c.transmit(ch->number, *tel::from_hex(std::format("{:02x}ca{}00", static_cast<int>(tel::with_channel(0x80, ch->number)), p1p2), 5));
        c.close(ch->number);
        return r ? tel::to_hex(*r) : "refused: " + r.error();
    };
    std::string purse = tel::to_hex(tel::kSimPurseAid), hash(32, '\x11');
    // hal/se's encodeRule of {AID: the purse, Hash: hash, APDU: always}, and
    // of {AID: the purse, every app, APDU: never, NFC: always}.
    std::string rule = "e236" "e12f" "4f0b" + purse + "c120" + tel::to_hex(hash) + "e303d00101";
    std::string events = "e219" "e10f" "4f0b" + purse + "c100" "e306d00100d10101";
    std::string applets = R"({"applets":[{"aid":"F05550415901","kind":"purse","state":{"balance":900}}])";
    auto aram = [&](std::string_view rules, std::string_view refresh) { return std::format(R"(,"aram":{{"refresh":{},"rules":[{}]}})", refresh, rules); };

    tel::SimCard card(file);
    CHECK(get(card, "ff40") == "ff4000" "9000" && get(card, "df20") == "df2008" "0000000000000000" "9000" && !std::filesystem::exists(file));
    CHECK(tel::statefile::write(file, applets + aram("\"" + upper(rule) + "\"", "7") + "}"));
    CHECK(get(card, "ff40") == "ff4038" + rule + "9000" && get(card, "df20") == "df2008" "0000000000000007" "9000");

    int fd = ::open((std::filesystem::path(dir) / "sim-card").c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC);
    CHECK(fd >= 0 && ::flock(fd, LOCK_EX) == 0);
    std::atomic<bool> done = false;
    std::string got;
    std::thread all([&] {
        got = get(card, "ff40");
        done = true;
    });
    std::this_thread::sleep_for(100ms);
    CHECK(!done);
    CHECK(tel::statefile::write(file, applets + aram("\"" + upper(events) + "\"", "8") + "}"));
    ::close(fd);
    all.join();
    CHECK(got == "ff401b" + events + "9000" && get(card, "df20") == "df2008" "0000000000000008" "9000");

    for (std::string bad : {aram(R"("zz")", "9"), aram(R"("E2FF00")", "9"), aram(R"(7)", "9"), aram("", R"("9")"), aram("", "-1"), std::string(R"(,"aram":7)")}) {
        CHECK(tel::statefile::write(file, applets + bad + "}"));
        CHECK(get(card, "ff40") == "ff401b" + events + "9000" && get(card, "df20") == "df2008" "0000000000000008" "9000");
    }
    for (std::string none : {std::string(), std::string(R"(,"aram":null)"), std::string(R"(,"aram":{})")}) {
        CHECK(tel::statefile::write(file, applets + none + "}"));
        CHECK(get(card, "ff40") == "ff4000" "9000" && get(card, "df20") == "df2008" "0000000000000000" "9000");
    }

    std::string gp = R"(,"gp":{"domains":[],"isd":{"seq":3}})";
    CHECK(tel::statefile::write(file, applets + aram("\"" + upper(events) + "\"", "41") + gp + R"(,"rules":[]})"));
    mode_t was = ::umask(0077);
    CHECK(card.issue_rules({{std::string(tel::kSimPurseAid), hash, "\x01"}}).has_value());
    ::umask(was);
    auto saved = tel::statefile::read(file);
    CHECK(saved.found == tel::statefile::Found::kWhole &&
          json::dump(saved.value) == applets + aram("\"" + upper(rule) + "\"", "42") + gp + R"(,"rules":[]})");
    struct stat st{};
    CHECK(::stat(file.c_str(), &st) == 0 && (st.st_mode & 0777) == tel::kSimCardMode);
    tel::SimCard other(file);
    CHECK(get(other, "ff40") == "ff4038" + rule + "9000" && get(other, "df20") == "df2008" "000000000000002a" "9000");

    std::filesystem::remove(file + ".bak");
    CHECK(card.issue_rules({{std::string(tel::kSimPurseAid), hash, "\x01"}, {std::string(tel::kSimPurseAid), hash, "\x01"}}).has_value());
    CHECK(!std::filesystem::exists(file + ".bak") && get(other, "df20") == "df2008" "000000000000002a" "9000");
    tel::statefile::fake_write_error([](const std::string&) { return ENOSPC; });
    auto full = card.issue_rules({{"", "", "\x01"}});
    tel::statefile::fake_write_error({});
    CHECK(!full && full.error() == "rules: the card's file not written");
    CHECK(get(card, "ff40") == "ff4038" + rule + "9000" && get(card, "df20") == "df2008" "000000000000002a" "9000");
    std::filesystem::remove_all(dir);
}

// The simulated card's file in a locked directory (sim-card/ encrypted
// and its key not in the kernel; it is not encrypted today,
// 43-phone-partitions.md §11.3: no name there is found by its plain text,
// so the fake leaves none) is not missing: the purses stay as they were, a
// top-up is a memory failure and setting the balance fails, and nothing is
// written over what nfcd keeps in the file. Before, it read as no file,
// and the card as it comes was written over nfcd's.
static void test_uicc_locked() {
    std::string dir = temp_dir(), sim = (std::filesystem::path(dir) / "sim-card").string(), file = sim + "/sim-card.json";
    tel::statefile::fake_locked([&](const std::string& d) { return d == sim || d.starts_with(sim + "/"); });
    tel::SimCard card(file);
    CHECK(card.balance() == 0);
    auto own = card.open(tel::kSimPurseAid);
    CHECK(own && card.transmit(own->number, *tel::from_hex("81520000040000006404", 261)) == std::string("\x65\x81"));
    CHECK(!card.set_balance(500) && card.balance() == 0);
    auto rules = card.issue_rules({{"", "", "\x01"}});
    CHECK(!rules && rules.error() == "rules: the card's file not written" && tel::to_hex(card.all_rules()) == "ff4000");
    CHECK(tel::statefile::read(file).found == tel::statefile::Found::kLocked);
    std::error_code ec;
    CHECK(std::filesystem::is_empty(sim, ec) || !std::filesystem::exists(sim));
    tel::statefile::fake_locked({});
    CHECK(card.set_balance(500) && tel::statefile::read(file).found == tel::statefile::Found::kWhole);
    std::filesystem::remove_all(dir);
}

// The board's SIM channel program (uicc_link.hpp) faked on the test's
// loop: one connection at a time, each request line answered with what
// reply says ("" nothing, "-" the connection closed).
struct FakeUiccProgram {
    tel::Loop& loop;
    std::string path;
    std::function<std::string(const std::string&)> reply;
    std::vector<std::string> got;
    int listener = -1, fd = -1, accepted = 0;
    std::string in;

    FakeUiccProgram(tel::Loop& l, std::string p) : loop(l), path(std::move(p)) {
        listener = ::socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC | SOCK_NONBLOCK, 0);
        sockaddr_un a{};
        a.sun_family = AF_UNIX;
        std::strcpy(a.sun_path, path.c_str());
        CHECK(::bind(listener, reinterpret_cast<sockaddr*>(&a), sizeof(a)) == 0 && ::listen(listener, 4) == 0);
        loop.watch(listener, [this] {
            int c = ::accept4(listener, nullptr, nullptr, SOCK_CLOEXEC | SOCK_NONBLOCK);
            if (c < 0) return;
            hang_up();
            fd = c;
            ++accepted;
            loop.watch(fd, [this] { readable(); });
        });
    }
    ~FakeUiccProgram() {
        hang_up();
        loop.unwatch(listener);
        ::close(listener);
        ::unlink(path.c_str());
    }
    void readable() {
        char buf[4096];
        ssize_t n = ::recv(fd, buf, sizeof(buf), MSG_DONTWAIT);
        if (n < 0 && errno == EAGAIN) return;
        if (n <= 0) return hang_up();
        in.append(buf, static_cast<size_t>(n));
        for (size_t at; fd >= 0 && (at = in.find('\n')) != std::string::npos;) {
            std::string line = in.substr(0, at);
            in.erase(0, at + 1);
            got.push_back(line);
            std::string r = reply ? reply(line) : "";
            if (r == "-") return hang_up();
            if (!r.empty()) say(r);
        }
    }
    void say(std::string line) {
        line += '\n';
        CHECK(::send(fd, line.data(), line.size(), MSG_NOSIGNAL) == static_cast<ssize_t>(line.size()));
    }
    void hang_up() {
        if (fd < 0) return;
        loop.unwatch(fd);
        ::close(fd);
        fd = -1;
        in.clear();
    }
};

// The loop runs until done() or for `limit`.
static bool spin(tel::Loop& loop, const std::function<bool()>& done, std::chrono::milliseconds limit = 5s) {
    auto end = std::chrono::steady_clock::now() + limit;
    std::function<void()> check = [&] {
        if (done() || std::chrono::steady_clock::now() > end) return loop.stop();
        loop.after(1ms, check);
    };
    check();
    loop.run();
    return done();
}

// ModemManager's backend reaches the SIM's channels through the board's
// program: the APDU round trip, its refusals in telephonyd's words, a
// channel closed on the card when it is closed, the connection let go once
// idle, and the program going, falling silent, answering wrongly or saying
// the card is out with a channel open: the channel gone, said once; and
// EF_DIR and EF_ECC read through it (dir, ecc).
static void test_uicc_link() {
    using Opened = std::optional<std::expected<tel::UiccOpened, std::string>>;
    using Answer = std::optional<std::expected<std::string, std::string>>;
    std::string sock = (std::filesystem::path(temp_dir()) / "uicc.sock").string();
    tel::Loop loop;
    int lost = 0;
    tel::UiccLink link(loop, sock, [&] { ++lost; });
    const std::string purse(tel::kSimPurseAid), aram(tel::kAramAid), balance("\x80\x5c\x00\x02\x04", 5);
    Opened opened;
    Answer answer;
    auto open = [&](const std::string& aid) {
        opened.reset();
        link.open(aid, [&](auto r) { opened = std::move(r); });
        spin(loop, [&] { return opened.has_value(); });
        return *opened;
    };
    auto send = [&](int n, const std::string& apdu) {
        answer.reset();
        link.transmit(n, apdu, [&](auto r) { answer = std::move(r); });
        spin(loop, [&] { return answer.has_value(); });
        return *answer;
    };
    auto refused = [](const auto& r, std::string_view why) { return !r && r.error() == why; };

    CHECK(!link.available() && refused(open(purse), tel::kUiccUnavailable) && !link.connected());

    FakeUiccProgram prog(loop, sock);
    int next = 1;
    prog.reply = [&](const std::string& l) -> std::string {
        if (l == "open " + tel::to_hex(purse)) return std::format("ok {} 6F008A019000", next++);
        if (l == "open " + tel::to_hex(aram)) return "err noapplet";
        if (l == "open a000000063") return "err full";
        if (l.starts_with("transmit ")) return "ok 000003E89000";
        if (l.starts_with("close ")) return "ok";
        return "err failed QMI protocol error (3): 'Internal'";
    };
    CHECK(link.available());
    auto ch = open(purse);
    CHECK(ch && ch->number == 1 && ch->select == "\x6F\x00\x8A\x01\x90\x00"sv && link.channels() == 1 && prog.accepted == 1);
    auto got = send(1, balance);
    CHECK(got && *got == "\x00\x00\x03\xE8\x90\x00"sv);
    CHECK((prog.got == std::vector<std::string>{"open f04b4152494f5055525345", "transmit 1 805c000204"}));
    CHECK(refused(send(2, balance), tel::kUiccClosed) && prog.got.size() == 2);
    CHECK(refused(open(aram), tel::kUiccNoApplet) && refused(open(std::string("\xA0\x00\x00\x00\x63", 5)), tel::kUiccNoChannel));
    CHECK(refused(open(std::string("\xA0\x00\x00\x00\x64", 5)), "QMI protocol error (3): 'Internal'") && link.channels() == 1);

    // Closed: the program is told; once idle for kIdle, the connection goes.
    link.close(1);
    spin(loop, [&] { return prog.got.back() == "close 1"; });
    spin(loop, [] { return false; }, 50ms);
    CHECK(link.channels() == 0 && link.connected() && refused(send(1, balance), tel::kUiccClosed));
    loop.advance(tel::UiccLink::kIdle - 1s);
    CHECK(link.connected());
    loop.advance(2s);
    CHECK(!link.connected() && spin(loop, [&] { return prog.fd < 0; }) && lost == 0);

    // The program goes with a channel open: the channel is gone, said once;
    // the next open connects again.
    CHECK(open(purse) && prog.accepted == 2 && link.channels() == 1);
    prog.hang_up();
    CHECK(spin(loop, [&] { return lost == 1; }) && link.channels() == 0 && !link.connected());
    CHECK(refused(send(2, balance), tel::kUiccClosed));
    CHECK(open(purse) && prog.accepted == 3);

    // Silent: the request is refused after kAnswer, the channel gone; one
    // answered before it is not, at its own due time.
    CHECK(send(3, balance));
    loop.advance(5s);
    prog.reply = [](const std::string&) { return std::string(); };
    answer.reset();
    link.transmit(3, balance, [&](auto r) { answer = std::move(r); });
    spin(loop, [&] { return prog.got.back() == "transmit 3 805c000204"; });
    loop.advance(tel::UiccLink::kAnswer - 1s);
    CHECK(!answer && link.connected());
    loop.advance(2s);
    CHECK(answer && refused(*answer, tel::kUiccClosed) && lost == 2 && !link.connected());

    // An answer to nothing, a line too long, a wrong answer: the same.
    auto broken = [&](const std::string& says) {
        prog.reply = [&next](const std::string& l) {
            return l.starts_with("open ") ? std::format("ok {} 9000", next++) : std::string();
        };
        int before = lost;
        if (!open(purse)) return false;
        ::send(prog.fd, says.data(), says.size(), MSG_NOSIGNAL);
        return spin(loop, [&] { return lost == before + 1; }) && !link.connected() && link.channels() == 0;
    };
    CHECK(broken("ok 1 9000\n"));
    CHECK(broken(std::string(tel::UiccLink::kMaxLine + 1, 'f')));
    prog.reply = [&](const std::string& l) {
        if (l.starts_with("open ")) return std::format("ok {} 9000", next++);
        return std::string(l.starts_with("transmit ") ? "ok 90" : "");
    };
    int before = lost;
    ch = open(purse);
    CHECK(ch && refused(send(ch->number, balance), tel::kUiccClosed) && lost == before + 1);

    // The card out, as the program says it: the request refused as with no
    // SIM, the channels gone.
    prog.reply = [&](const std::string& l) {
        if (l.starts_with("open ")) return std::format("ok {} 9000", next++);
        return std::string("err nocard");
    };
    before = lost;
    ch = open(purse);
    CHECK(ch && refused(send(ch->number, balance), tel::kNoSim) && lost == before + 1 && !link.connected());

    // Dropped (the card or the modem went, as ModemManager says): what waits
    // is refused, and drop says whether a channel was open; lost is not
    // called, the backend says it.
    before = lost;
    ch = open(purse);
    prog.reply = [](const std::string&) { return std::string(); };
    answer.reset();
    link.transmit(ch->number, balance, [&](auto r) { answer = std::move(r); });
    CHECK(link.drop() && answer && refused(*answer, tel::kUiccClosed) && !link.connected() && lost == before);
    CHECK(!link.drop());

    // A channel to no applet (open with no AID): openmf, answered as open
    // is; a program from before it refuses that line, and the connection
    // and the channel open on it stay.
    prog.reply = [&](const std::string& l) -> std::string {
        if (l == "openmf" || l.starts_with("open ")) return std::format("ok {} 9000", next++);
        if (l.starts_with("transmit ")) return "ok 6208820278218302" "3F00" "9000";
        return l.starts_with("close ") ? "ok" : "err failed unknown request";
    };
    auto app = open(purse);
    auto mf = open("");
    CHECK(app && mf && prog.got.back() == "openmf" && link.channels() == 2);
    CHECK(mf && send(mf->number, std::string("\x00\xA4\x00\x04\x02\x3F\x00\x00", 8)) && prog.got.back().ends_with(" 00a40004023f0000"));
    if (mf) link.close(mf->number);
    prog.reply = [&](const std::string& l) -> std::string {
        if (l.starts_with("transmit ")) return "ok 000003E89000";
        return l.starts_with("close ") ? "ok" : "err failed unknown request";
    };
    CHECK(refused(open(""), "unknown request") && prog.got.back() == "openmf" && link.connected() && link.channels() == 1);
    CHECK(app && send(app->number, balance) && lost == before);
    if (app) link.close(app->number);
    spin(loop, [&] { return app && prog.got.back() == std::format("close {}", app->number); });

    // EF_DIR: its records in their order (none, kMaxRecords of kMaxRecord
    // bytes on a line longer than kMaxLine), nofile as no EF_DIR, a refusal
    // in the program's words; not hex, an empty record or a record too
    // many is a wrong answer; dropped, what waits is refused.
    using Records = std::optional<std::expected<std::vector<std::string>, std::string>>;
    Records records;
    auto dir = [&] {
        records.reset();
        link.dir([&](auto r) { records = std::move(r); });
        spin(loop, [&] { return records.has_value(); });
        return *records;
    };
    std::string says, full = "ok";
    for (size_t i = 0; i < tel::UiccLink::kMaxRecords; ++i) full += " " + std::string(2 * tel::UiccLink::kMaxRecord, 'F');
    prog.reply = [&](const std::string& l) { return l == "dir" ? says : std::string("err failed"); };
    says = "ok 61034F0141FF FFFF";
    auto two = dir();
    CHECK(two && *two == (std::vector<std::string>{"\x61\x03\x4F\x01\x41\xFF", "\xFF\xFF"}) && prog.got.back() == "dir");
    says = "ok";
    CHECK(dir() && records->value().empty());
    says = full;
    CHECK(full.size() > tel::UiccLink::kMaxLine && dir() && records->value().size() == tel::UiccLink::kMaxRecords &&
          records->value().back() == std::string(tel::UiccLink::kMaxRecord, '\xFF'));
    says = "err nofile";
    CHECK(refused(dir(), tel::kUiccNoDir) && link.connected());
    says = "err failed QMI protocol error (16): 'NotSupported'";
    CHECK(refused(dir(), "QMI protocol error (16): 'NotSupported'") && link.connected());
    before = lost;
    for (const std::string& wrong : {std::string("ok 6G"), std::string("ok 61  62"), full + " FF", std::string("ok 9000 ") + std::string(2 * 256, 'F')}) {
        says = wrong;
        CHECK(refused(dir(), tel::kUiccClosed) && !link.connected());
    }
    says.clear();
    records.reset();
    size_t asked = prog.got.size();
    link.dir([&](auto r) { records = std::move(r); });
    CHECK(spin(loop, [&] { return prog.got.size() > asked; }) && !records);
    CHECK(!link.drop() && records && refused(*records, tel::kUiccClosed) && lost == before);

    // EF_ECC: its numbers in their order without their categories (none,
    // kMaxRecords of them, the same twice, hex in either case), nofile as
    // no EF_ECC, nocard as no SIM, a program from before it in its words,
    // the connection kept; a number of none or 7 digits or not digits, a
    // category not of 2 hex digits, a number too many is a wrong answer;
    // dropped, what waits is refused; no program, refused at once.
    Records numbers;
    auto ecc = [&] {
        numbers.reset();
        link.ecc([&](auto r) { numbers = std::move(r); });
        spin(loop, [&] { return numbers.has_value(); });
        return *numbers;
    };
    std::string most = "ok";
    for (size_t i = 0; i < tel::UiccLink::kMaxRecords; ++i) most += std::format(" {}/0{:x}", 100000 + i, i);
    prog.reply = [&](const std::string& l) { return l == "ecc" ? says : std::string("err failed"); };
    says = "ok 112/00 999/1f 08/A0 1/00 112/00";
    auto five = ecc();
    CHECK(five && *five == (std::vector<std::string>{"112", "999", "08", "1", "112"}) && prog.got.back() == "ecc");
    says = "ok";
    CHECK(ecc() && numbers->value().empty());
    says = most;
    CHECK(ecc() && numbers->value().size() == tel::UiccLink::kMaxRecords && numbers->value().back() == "100015");
    says = "err nofile";
    CHECK(refused(ecc(), tel::kUiccNoEcc) && link.connected());
    says = "err nocard";
    CHECK(refused(ecc(), tel::kNoSim) && link.connected());
    says = "err failed unknown request";
    CHECK(refused(ecc(), "unknown request") && link.connected() && lost == before);
    for (const std::string& wrong : std::vector<std::string>{"ok 112", "ok 112/0", "ok 112/0g", "ok 112/000", "ok 112/00/00", "ok /00", "ok 1234567/00",
                                                             "ok 11a/00", "ok  112/00", most + " 112/00", "ok 61034F0141FF"}) {
        says = wrong;
        CHECK(refused(ecc(), tel::kUiccClosed) && !link.connected());
    }
    says.clear();
    numbers.reset();
    asked = prog.got.size();
    link.ecc([&](auto r) { numbers = std::move(r); });
    CHECK(spin(loop, [&] { return prog.got.size() > asked; }) && !numbers);
    CHECK(!link.drop() && numbers && refused(*numbers, tel::kUiccClosed) && lost == before);
    tel::UiccLink nowhere(loop, sock + ".none", {});
    numbers.reset();
    nowhere.ecc([&](auto r) { numbers = std::move(r); });
    CHECK(numbers && refused(*numbers, tel::kUiccUnavailable));
    std::filesystem::remove_all(std::filesystem::path(sock).parent_path());
}

// The SIM's channels are their client's (service.hpp), over the real
// Server: another connection can neither use nor close them, and a client
// whose connection ends (phone-nfcd dying) takes its channels off the card
// while another client's stay open.
static void test_uicc_clients() {
    tel::Loop loop;
    tel::Server* server = nullptr;
    tel::Service svc("", [&](const json::Value& ev) {
        if (server) server->broadcast(ev);
    });
    tel::SimModem sim(loop, svc.events());
    svc.attach(&sim, &sim);
    tel::Server srv(
        loop, [&](const std::string& m, const json::Value& p, tel::Server::Reply r, std::uint64_t client) { svc.handle(m, p, std::move(r), client); },
        [&](std::uint64_t client) { svc.client_gone(client); });
    server = &srv;
    std::string sock = (std::filesystem::path(temp_dir()) / "telephonyd.sock").string();
    CHECK(srv.listen(sock).has_value());

    struct Client {
        int fd = -1;
        std::string in;
        long long next = 1;
    };
    auto dial = [&] {
        Client c{.fd = ::socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC | SOCK_NONBLOCK, 0)};
        sockaddr_un a{};
        a.sun_family = AF_UNIX;
        std::strcpy(a.sun_path, sock.c_str());
        CHECK(::connect(c.fd, reinterpret_cast<sockaddr*>(&a), sizeof(a)) == 0);
        return c;
    };
    auto ask = [&](Client& c, const std::string& method, json::Object params) -> std::expected<json::Value, std::string> {
        long long id = c.next++;
        std::string line = json::dump(json::Object{{"id", id}, {"method", method}, {"params", std::move(params)}}) + "\n";
        CHECK(::send(c.fd, line.data(), line.size(), MSG_NOSIGNAL) == static_cast<ssize_t>(line.size()));
        std::optional<json::Value> got;
        spin(loop, [&] {
            char buf[4096];
            for (ssize_t n; (n = ::recv(c.fd, buf, sizeof(buf), MSG_DONTWAIT)) > 0;) c.in.append(buf, static_cast<size_t>(n));
            for (size_t at; !got && (at = c.in.find('\n')) != std::string::npos;) {
                auto v = json::parse(c.in.substr(0, at));
                c.in.erase(0, at + 1);
                if (v && v->num("id") == static_cast<double>(id)) got = std::move(*v);
            }
            return got.has_value();
        });
        if (!got) return std::unexpected("no answer");
        if (!got->flag("ok")) return std::unexpected(got->str("err"));
        return got->find("result") ? *got->find("result") : json::Value(json::Object{});
    };
    auto open = [&](Client& c) { return ask(c, "uicc.open", {{"aid", tel::to_hex(tel::kSimPurseAid)}}); };
    auto balance = [&](Client& c, const std::string& ch) { return ask(c, "uicc.transmit", {{"channel", ch}, {"apdu", "805c000204"}}); };
    auto on_card = [&] { return sim.uicc_card().open_channels(); };

    Client a = dial(), b = dial();
    auto a1 = open(a), a2 = open(a), b1 = open(b);
    CHECK(a1 && a2 && b1 && on_card() == 3);
    std::string ka = a1->str("channel"), kb = b1->str("channel");
    CHECK(balance(a, ka) && balance(b, kb));
    auto foreign = balance(b, ka);
    CHECK(!foreign && foreign.error() == tel::kUiccClosed);
    CHECK(ask(b, "uicc.close", {{"channel", ka}}) && on_card() == 3 && balance(a, ka));

    ::close(a.fd);
    CHECK(spin(loop, [&] { return on_card() == 1; }));
    CHECK(balance(b, kb) && ask(b, "uicc.state", {})->num("channels") == 1);
    CHECK(ask(b, "uicc.close", {{"channel", kb}}) && on_card() == 0);
    auto b2 = open(b);
    CHECK(b2 && on_card() == 1);
    ::close(b.fd);
    CHECK(spin(loop, [&] { return on_card() == 0; }));
    std::filesystem::remove_all(std::filesystem::path(sock).parent_path());
}

// Each service in telephonyd's group calls and hears what it uses
// (server.hpp): phone-audiod the calls, never the SMS waiting nor an SMS
// event; phone-smsd the SMS, never a dial nor the SIM's channels;
// phone-nfcd the channels alone. Any other uid is answered nothing, root
// and telephonyd's own user everything. Over the real Server the refused
// method never reaches the handler and the refused event never the client.
static void test_callers() {
    const uid_t me = ::geteuid();
    tel::Callers sys;
    sys.smsd = 9800, sys.nfcd = 9803, sys.audiod = 9804;
    CHECK(sys.may_call(0, "dial") && sys.may_call(sys.self, "sim.change_pin") && sys.may_hear(0, "sms") && sys.may_hear(sys.self, "ussd"));
    CHECK(sys.may_call(9800, "sms.ack") && sys.may_call(9800, "mms.connect") && sys.may_call(9800, "subscribe") && sys.may_hear(9800, "sms"));
    CHECK(!sys.may_call(9800, "dial") && !sys.may_call(9800, "uicc.open") && !sys.may_call(9800, "ussd.initiate") && !sys.may_hear(9800, "call"));
    CHECK(sys.may_call(9803, "uicc.transmit") && sys.may_hear(9803, "uicc") && !sys.may_call(9803, "sms.pending") && !sys.may_hear(9803, "sms"));
    CHECK(sys.may_call(9803, "uicc.dir") && !sys.may_call(9800, "uicc.dir") && !sys.may_call(9804, "uicc.dir"));
    CHECK(sys.may_call(9804, "calls") && sys.may_hear(9804, "call") && !sys.may_call(9804, "sms.pending") && !sys.may_hear(9804, "sms"));
    const uid_t other = me == 4242 ? 4243 : 4242;
    CHECK(!sys.may_call(9804, "log.delete") && !sys.may_hear(9804, "ussd") && !sys.may_call(other, "status") && !sys.may_hear(other, "status"));
    CHECK(!sys.may_call(tel::Callers::nobody, "status"));

    auto run = [&](tel::Callers who, auto&& body) {
        tel::Loop loop;
        std::vector<std::string> handled;
        tel::Server srv(
            loop, [&](const std::string& m, const json::Value&, tel::Server::Reply r, std::uint64_t) {
                handled.push_back(m);
                r(json::Value(json::Object{}));
            },
            {}, who);
        std::string dir = temp_dir();
        std::string sock = (std::filesystem::path(dir) / "telephonyd.sock").string();
        CHECK(srv.listen(sock).has_value());
        int fd = ::socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC | SOCK_NONBLOCK, 0);
        sockaddr_un a{};
        a.sun_family = AF_UNIX;
        std::strcpy(a.sun_path, sock.c_str());
        CHECK(::connect(fd, reinterpret_cast<sockaddr*>(&a), sizeof(a)) == 0);
        std::string in;
        std::vector<json::Value> lines;
        // The lines the client is sent once it has sent these requests and
        // n lines have come.
        auto exchange = [&](const std::vector<std::string>& methods, size_t n) {
            long long id = 0;
            for (const auto& m : methods) {
                std::string line = json::dump(json::Object{{"id", ++id}, {"method", m}, {"params", json::Object{}}}) + "\n";
                CHECK(::send(fd, line.data(), line.size(), MSG_NOSIGNAL) == static_cast<ssize_t>(line.size()));
            }
            lines.clear();
            spin(loop, [&] {
                char buf[4096];
                for (ssize_t r; (r = ::recv(fd, buf, sizeof(buf), MSG_DONTWAIT)) > 0;) in.append(buf, static_cast<size_t>(r));
                for (size_t at; (at = in.find('\n')) != std::string::npos;) {
                    if (auto v = json::parse(in.substr(0, at))) lines.push_back(std::move(*v));
                    in.erase(0, at + 1);
                }
                return lines.size() >= n;
            });
            return lines;
        };
        body(srv, exchange, handled);
        ::close(fd);
        std::filesystem::remove_all(dir);
    };

    tel::Callers audiod;
    audiod.root = tel::Callers::nobody, audiod.self = tel::Callers::nobody, audiod.audiod = me;
    run(audiod, [](tel::Server& srv, auto& exchange, std::vector<std::string>& handled) {
        auto got = exchange({"calls", "sms.pending", "subscribe"}, 3);
        CHECK(got.size() == 3 && got[0].flag("ok") && !got[1].flag("ok") && got[1].str("err") == "sms.pending is not for this caller" &&
              got[2].flag("ok"));
        CHECK(handled == std::vector<std::string>{"calls"});
        // Sent in one turn of the loop: an SMS event the client were told
        // of would come before the call's.
        srv.broadcast(json::Object{{"event", "sms"}, {"sms", json::Object{{"text", "Your code is 123456"}}}});
        srv.broadcast(json::Object{{"event", "call"}, {"call", json::Object{{"id", 1.0}}}});
        auto events = exchange({}, 1);
        CHECK(events.size() == 1 && events[0].str("event") == "call");
    });
    tel::Callers stranger;
    stranger.root = tel::Callers::nobody, stranger.self = tel::Callers::nobody;
    run(stranger, [](tel::Server&, auto& exchange, std::vector<std::string>& handled) {
        auto got = exchange({"status", "subscribe"}, 2);
        CHECK(got.size() == 2 && !got[0].flag("ok") && !got[1].flag("ok") && handled.empty());
    });
}

// Emergency numbers go by the country (owner, 2026-12-05): 112 and 911
// everywhere, the SIM's and the network's, and a country's own where the
// phone is, which the network it is on says first, then a network within
// reach, then the last network seen, then the Shell's region. Elsewhere
// they are ordinary calls: 120 used to be an emergency call everywhere.
static void test_country_emergency_numbers() {
    using V = std::vector<std::string>;
    CHECK(tel::emergency_country("460") == "CN" && tel::emergency_country("461") == "CN" && tel::emergency_country("454") == "HK");
    CHECK(tel::emergency_country("310").empty() && tel::emergency_country("46").empty() && tel::emergency_country("").empty());
    CHECK(tel::country_emergency_numbers("CN") == (V{"110", "120", "119", "122"}));
    CHECK(tel::country_emergency_numbers("GB") == V{"999"} && tel::country_emergency_numbers("US").empty() && tel::country_emergency_numbers("").empty());
    CHECK(tel::emergency_country("208") == "FR" && tel::country_emergency_numbers("FR") == (V{"15", "17", "18"}));
    CHECK(tel::country_emergency_numbers("PK") == (V{"15", "115", "16"}) && tel::country_emergency_numbers("SN") == (V{"17", "15", "18"}));
    for (const auto& c : tel::kEmergencyCountries) {
        CHECK(tel::valid_region(c.iso) && !c.iso.empty() && !c.numbers.empty());
        for (const auto& mcc : std::views::split(c.mccs, ' '))
            CHECK(tel::emergency_country(std::string_view(mcc)) == c.iso);
        for (const auto& n : tel::country_emergency_numbers(c.iso))
            CHECK(n.size() >= 2 && n.size() <= 6 && std::ranges::all_of(n, [](char d) { return d >= '0' && d <= '9'; }) && n != "112" &&
                  n != "911");
    }

    auto list = [](tel::EmergencyClues c) { return tel::emergency_list(c); };
    auto cn = list({.region = "CN"});
    CHECK(cn.numbers == (V{"112", "911", "110", "120", "119", "122"}) && cn.country == "CN" && cn.from == "region");
    auto us = list({.net_mcc = "310", .region = "CN"});
    CHECK(us.numbers == (V{"112", "911"}) && us.country.empty() && us.from == "network");
    auto cell = list({.cell_mcc = "460", .last_mcc = "234", .region = "US"});
    CHECK(cell.country == "CN" && cell.from == "cell");
    auto last = list({.last_mcc = "234", .region = "CN"});
    CHECK(last.numbers == (V{"112", "911", "999"}) && last.country == "GB" && last.from == "last-network");
    auto all = list({.sim = {"110", "000"}, .network = {"999", "112"}, .net_mcc = "460"});
    CHECK(all.numbers == (V{"112", "911", "110", "000", "999", "120", "119", "122"}));
    CHECK(list({.region = "DE"}) == (tel::EmergencyList{.numbers = {"112", "911"}, .from = "region"}));
    CHECK(list({.net_mcc = "46x", .cell_mcc = "454"}).country == "HK" && list({.region = "cn"}).from.empty());
    CHECK(list({}) == (tel::EmergencyList{.numbers = {"112", "911"}}));

    // A Chinese SIM at home, roaming in the United States, taken out
    // there and at home, in airplane mode; the state kept for a restart.
    std::string dir = temp_dir();
    auto net = tel::SimNetwork::parse(R"({"sim_mcc":"460","sim_mnc":"00","network_emergency_numbers":["118"]})");
    CHECK(net.has_value());
    {
        tel::Loop loop;
        std::vector<json::Value> events;
        tel::Service svc(dir, [&](const json::Value& ev) { events.push_back(ev); });
        tel::SimModem sim(loop, svc.events(), *net);
        svc.attach(&sim, &sim);
        auto st = [&] { return *svc.handle("status", json::Object{}); };
        auto dial = [&](const std::string& number) { return svc.handle("dial", json::Object{{"number", number}}); };
        auto emergency_call = [&](const std::string& number) {
            auto r = dial(number);
            if (!r) return std::string("refused: " + r.error());
            auto calls = std::get<json::Array>(*svc.handle("calls", json::Object{}));
            bool sos = !calls.empty() && calls.back().flag("emergency");
            svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}});
            return std::string(sos ? "emergency" : "ordinary");
        };
        CHECK(st().str("emergency_country") == "CN" && st().str("emergency_from") == "network");
        CHECK(st().str("net_mcc") == "460" && st().str("last_mcc") == "460");
        CHECK(numbers_in(st(), "emergency_numbers") == (V{"112", "911", "118", "110", "120", "119", "122"}));
        CHECK(emergency_call("120") == "emergency" && emergency_call("118") == "emergency");

        CHECK(svc.handle("sim.roam", json::Object{{"net_mcc", "310"}, {"net_mnc", "260"}, {"operator", "T-Mobile"}}).has_value());
        CHECK(st().str("emergency_country").empty() && st().str("emergency_from") == "network");
        CHECK(numbers_in(st(), "emergency_numbers") == (V{"112", "911", "118"}));
        CHECK(!events.empty() && numbers_in(*events.back().find("status"), "emergency_numbers") == (V{"112", "911", "118"}));
        CHECK(events.back().find("status")->str("last_mcc") == "310" && st().str("last_mcc") == "310");
        CHECK(emergency_call("120") == "ordinary" && emergency_call("911") == "emergency");
        CHECK(svc.handle("sim.tray", json::Object{{"in", false}}).has_value());
        CHECK(st().str("cell_mcc") == "310" && st().str("emergency_from") == "cell");
        CHECK(emergency_call("120") == "refused: no SIM card" && emergency_call("911") == "emergency");

        CHECK(svc.handle("sim.roam", json::Object{}).has_value());
        CHECK(st().str("cell_mcc") == "460" && st().str("emergency_country") == "CN" && st().str("last_mcc") == "460");
        CHECK(emergency_call("120") == "emergency" && emergency_call("118") == "refused: no SIM card");
        CHECK(svc.handle("radio.set", json::Object{{"on", false}}).has_value());
        CHECK(!st().find("cell_mcc") && st().str("emergency_from") == "last-network" && st().str("emergency_country") == "CN");
        CHECK(st().str("last_mcc") == "460");
        CHECK(emergency_call("122") == "emergency");
        loop.advance(600ms);
        CHECK(st().flag("radio") && st().str("emergency_from") == "cell");
        CHECK(!svc.handle("region.set", json::Object{{"region", "china"}}).has_value());
        CHECK(svc.handle("region.set", json::Object{{"region", "GB"}}).has_value());
        CHECK(st().str("emergency_country") == "CN");
    }
    {
        // Restarted where nothing says where the phone is (a network with
        // no codes, no SIM): the last network seen, then the region.
        tel::Loop loop;
        std::vector<json::Value> events;
        tel::Service svc(dir, [&](const json::Value& ev) { events.push_back(ev); });
        tel::SimModem sim(loop, svc.events());
        sim.set_card(false);
        svc.attach(&sim, &sim);
        auto st = *svc.handle("status", json::Object{});
        CHECK(st.str("emergency_from") == "last-network" && st.str("emergency_country") == "CN" && st.str("last_mcc") == "460");
        std::filesystem::remove(dir + "/place.json");
        std::filesystem::remove(dir + "/place.json.bak");
    }
    {
        tel::Loop loop;
        std::vector<json::Value> events;
        tel::Service svc(dir, [&](const json::Value& ev) { events.push_back(ev); });
        tel::SimModem sim(loop, svc.events());
        sim.set_card(false);
        svc.attach(&sim, &sim);
        CHECK(svc.handle("status", json::Object{})->str("emergency_from").empty() && !svc.handle("status", json::Object{})->find("last_mcc"));
        CHECK(!svc.handle("dial", json::Object{{"number", "999"}}).has_value());
        events.clear();
        CHECK(svc.handle("region.set", json::Object{{"region", "GB"}}).has_value());
        CHECK(events.size() == 1 && numbers_in(*events[0].find("status"), "emergency_numbers") == (V{"112", "911", "999"}));
        CHECK(svc.handle("region.set", json::Object{{"region", "GB"}}).has_value() && events.size() == 1);
        auto r = svc.handle("dial", json::Object{{"number", "999"}});
        CHECK(r.has_value());
        if (r) svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}});
    }
    std::filesystem::remove_all(dir);
}

// Two-digit emergency numbers (France's 15, 17 and 18) go out as emergency
// calls where they are emergency numbers, without a SIM and in airplane
// mode too; elsewhere (15 in China), and any other two digits (99), they
// are refused as typos, and no message goes to two digits. telephonyd used
// to dial nothing under three digits: 15 in France was an invalid number.
static void test_two_digit_emergency_numbers() {
    using V = std::vector<std::string>;
    CHECK(tel::dialable("15", {"112", "911", "15"}) && !tel::dialable("15", {"112", "911", "110"}) && !tel::dialable("99", {"15"}));
    CHECK(tel::dialable("10086", {}) && !tel::dialable("1", {"1"}) && !tel::dialable("1#", {"1#"}) && !tel::dialable("", {""}));
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events());
    svc.attach(&sim, &sim);
    auto st = [&] { return *svc.handle("status", json::Object{}); };
    auto emergency_call = [&](const std::string& number) {
        auto r = svc.handle("dial", json::Object{{"number", number}});
        if (!r) return std::string("refused: " + r.error());
        auto calls = std::get<json::Array>(*svc.handle("calls", json::Object{}));
        bool sos = !calls.empty() && calls.back().flag("emergency");
        svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}});
        return std::string(sos ? "emergency" : "ordinary");
    };
    CHECK(svc.handle("region.set", json::Object{{"region", "FR"}}).has_value());
    CHECK(st().str("emergency_country") == "FR" && st().str("emergency_from") == "region");
    CHECK(numbers_in(st(), "emergency_numbers") == (V{"112", "911", "15", "17", "18"}));
    CHECK(emergency_call("15") == "emergency" && emergency_call("17") == "emergency" && emergency_call("18") == "emergency");
    CHECK(emergency_call("99") == "refused: invalid number '99'" && emergency_call("112") == "emergency");
    auto sms = svc.handle("sms.send", json::Object{{"to", "15"}, {"text", "help"}});
    CHECK(!sms && sms.error() == "invalid number '15'");
    CHECK(svc.handle("sim.tray", json::Object{{"in", false}}).has_value());
    CHECK(emergency_call("15") == "emergency");
    CHECK(svc.handle("radio.set", json::Object{{"on", false}}).has_value());
    CHECK(emergency_call("18") == "emergency");
    CHECK(svc.handle("sim.tray", json::Object{{"in", true}}).has_value());
    CHECK(svc.handle("region.set", json::Object{{"region", "CN"}}).has_value());
    CHECK(st().str("emergency_country") == "CN" && !std::ranges::contains(numbers_in(st(), "emergency_numbers"), "15"));
    CHECK(emergency_call("15") == "refused: invalid number '15'" && emergency_call("110") == "emergency");
}

// status names the last network seen (last_mcc) beside net_mcc and
// cell_mcc: out of every network's reach or in airplane mode after
// roaming in the United States, whose numbers the table has none of its
// own, nothing else says where the phone is, and the Shell's SOS offered
// 112 rather than 911 there. Kept across a restart (place.json); a
// place.json whose last_mcc is no mobile country code names none.
static void test_last_network_said() {
    std::string dir = temp_dir();
    {
        tel::Loop loop;
        std::vector<json::Value> events;
        tel::Service svc(dir, [&](const json::Value& ev) { events.push_back(ev); });
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        auto st = [&] { return *svc.handle("status", json::Object{}); };
        auto said = [&] {
            for (auto it = events.rbegin(); it != events.rend(); ++it)
                if (it->str("event") == "status") return *it->find("status");
            return json::Value{};
        };
        CHECK(svc.handle("sim.roam", json::Object{{"net_mcc", "310"}, {"net_mnc", "260"}, {"operator", "T-Mobile"}}).has_value());
        CHECK(st().str("net_mcc") == "310" && st().str("last_mcc") == "310" && said().str("last_mcc") == "310");
        CHECK(svc.handle("sim.coverage", json::Object{{"on", false}}).has_value());
        auto out = st();
        CHECK(!out.flag("registered", true) && out.str("net_mcc").empty() && !out.find("cell_mcc"));
        CHECK(out.str("emergency_from") == "last-network" && out.str("emergency_country").empty() && out.str("last_mcc") == "310");
        CHECK(said().str("emergency_from") == "last-network" && said().str("last_mcc") == "310");
        CHECK(svc.handle("sim.coverage", json::Object{{"on", true}}).has_value());
        CHECK(svc.handle("radio.set", json::Object{{"on", false}}).has_value());
        CHECK(st().str("emergency_from") == "last-network" && st().str("last_mcc") == "310");
    }
    {
        // Restarted in airplane mode (radio.json).
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        auto st = *svc.handle("status", json::Object{});
        CHECK(!st.flag("radio", true) && st.str("emergency_from") == "last-network" && st.str("last_mcc") == "310");
    }
    for (std::string_view last : {"31x", "3100", ""}) {
        std::filesystem::remove(dir + "/place.json.bak");
        std::ofstream(dir + "/place.json") << json::dump(json::Object{{"last_mcc", std::string(last)}, {"region", ""}});
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        auto st = *svc.handle("status", json::Object{});
        CHECK(!st.find("last_mcc") && st.str("emergency_from").empty());
    }
    std::filesystem::remove_all(dir);
}

// With no network seen, the country of the Shell's last fix (region.set's
// located, with its age) says where the phone is before the region: a fix
// in France on a phone set to China gets France's 15, 17 and 18, from
// "located". A fix a day old is no clue, and the last network seen is one
// when seen after the fix; the fix is kept across a restart (place.json).
// telephonyd used to go by the region there: 15 was no emergency call.
static void test_located_emergency_numbers() {
    using V = std::vector<std::string>;
    std::string dir = temp_dir();
    auto tell = [](tel::Service& svc, std::string located, double age) {
        return svc.handle("region.set", json::Object{{"region", "CN"}, {"located", std::move(located)}, {"located_age", age}}).has_value();
    };
    {
        tel::Loop loop;
        std::vector<json::Value> events;
        tel::Service svc(dir, [&](const json::Value& ev) { events.push_back(ev); });
        tel::SimModem sim(loop, svc.events());
        sim.set_card(false);
        svc.attach(&sim, &sim);
        auto st = [&] { return *svc.handle("status", json::Object{}); };
        auto emergency_call = [&](const std::string& number) {
            auto r = svc.handle("dial", json::Object{{"number", number}});
            if (!r) return std::string("refused: " + r.error());
            svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}});
            return std::string("called");
        };
        CHECK(svc.handle("region.set", json::Object{{"region", "CN"}}).has_value());
        CHECK(st().str("emergency_country") == "CN" && st().str("emergency_from") == "region" && !st().find("located"));
        events.clear();
        CHECK(tell(svc, "FR", 600));
        CHECK(st().str("emergency_country") == "FR" && st().str("emergency_from") == "located" && st().str("located") == "FR");
        CHECK(numbers_in(st(), "emergency_numbers") == (V{"112", "911", "15", "17", "18"}));
        CHECK(events.size() == 1 && events[0].find("status")->str("emergency_from") == "located");
        CHECK(emergency_call("15") == "called" && emergency_call("110") == "refused: no SIM card");

        CHECK(tell(svc, "FR", 24 * 3600));
        CHECK(st().str("emergency_country") == "CN" && st().str("emergency_from") == "region" && st().str("located") == "FR");
        CHECK(emergency_call("15") == "refused: invalid number '15'");
        CHECK(tell(svc, "FR", 24 * 3600 - 60) && st().str("emergency_from") == "located");
        CHECK(tell(svc, "US", 60));
        CHECK(st().str("emergency_from") == "located" && st().str("emergency_country").empty());
        CHECK(numbers_in(st(), "emergency_numbers") == (V{"112", "911"}));
        for (auto bad : {json::Object{{"region", "CN"}, {"located", "fr"}, {"located_age", 60.0}}, json::Object{{"region", "CN"}, {"located", "FR"}},
                         json::Object{{"region", "CN"}, {"located", "FR"}, {"located_age", -1.0}}})
            CHECK(!svc.handle("region.set", std::move(bad)).has_value());
        CHECK(tell(svc, "FR", 600));
    }
    {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events());
        sim.set_card(false);
        svc.attach(&sim, &sim);
        auto st = *svc.handle("status", json::Object{});
        CHECK(st.str("emergency_country") == "FR" && st.str("emergency_from") == "located" && st.str("located") == "FR");
    }
    {
        // On a network, then out of reach: whichever was later, the
        // network or the fix, says where.
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        auto st = [&] { return *svc.handle("status", json::Object{}); };
        CHECK(st().str("emergency_country") == "CN" && st().str("emergency_from") == "network");
        CHECK(svc.handle("sim.roam", json::Object{{"net_mcc", "234"}, {"net_mnc", "15"}, {"operator", "Vodafone UK"}}).has_value());
        CHECK(svc.handle("sim.coverage", json::Object{{"on", false}}).has_value());
        CHECK(st().str("emergency_country") == "GB" && st().str("emergency_from") == "last-network");
        CHECK(tell(svc, "FR", 0));
        CHECK(st().str("emergency_country") == "FR" && st().str("emergency_from") == "located");
        CHECK(tell(svc, "FR", 30));
        CHECK(st().str("emergency_country") == "GB" && st().str("emergency_from") == "last-network");
        CHECK(tell(svc, "FR", 0) && svc.handle("sim.coverage", json::Object{{"on", true}}).has_value());
        CHECK(st().str("emergency_country") == "GB" && st().str("emergency_from") == "network");
    }
    std::filesystem::remove_all(dir);
}

// The clue order, and a fix's day ending by a timer when nothing else
// changes: the region's numbers go out in a status event, none asked for.
static void test_located_fix_ends() {
    using V = std::vector<std::string>;
    auto list = [](tel::EmergencyClues c) { return tel::emergency_list(c); };
    long long t = 1'800'000'000;
    auto fr = list({.located = "FR", .located_at = t - 3600, .now = t, .region = "CN"});
    CHECK(fr.numbers == (V{"112", "911", "15", "17", "18"}) && fr.country == "FR" && fr.from == "located");
    CHECK(list({.located = "FR", .located_at = t - tel::kLocatedFor, .now = t, .region = "CN"}).from == "region");
    CHECK(list({.located = "FR", .located_at = t - tel::kLocatedFor + 1, .now = t, .region = "CN"}).from == "located");
    CHECK(list({.located = "FR", .located_at = t + 60, .now = t, .region = "CN"}).from == "region");
    CHECK(list({.located = "fr", .located_at = t, .now = t, .region = "CN"}).from == "region");
    CHECK(list({.located = "US", .located_at = t, .now = t, .region = "CN"}) == (tel::EmergencyList{.numbers = {"112", "911"}, .from = "located"}));
    CHECK(list({.last_mcc = "234", .last_seen = t - 60, .located = "FR", .located_at = t - 3600, .now = t}).country == "GB");
    CHECK(list({.last_mcc = "234", .last_seen = t - 3600, .located = "FR", .located_at = t - 60, .now = t}).country == "FR");
    CHECK(list({.last_mcc = "234", .last_seen = t, .located = "FR", .located_at = t, .now = t}).country == "FR");
    CHECK(list({.last_mcc = "234", .located = "FR", .located_at = t - 60, .now = t}).country == "FR");
    CHECK(list({.last_mcc = "234", .last_seen = t - 7200, .located = "FR", .located_at = t - tel::kLocatedFor, .now = t}).from == "last-network");
    CHECK(list({.cell_mcc = "460", .located = "FR", .located_at = t, .now = t}).from == "cell");
    CHECK(list({.net_mcc = "310", .located = "FR", .located_at = t, .now = t}).from == "network");

    long long now = t;
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    svc.set_clock([&] { return now; });
    svc.set_loop(loop);
    tel::SimModem sim(loop, svc.events());
    sim.set_card(false);
    svc.attach(&sim, &sim);
    auto said = [&] {
        for (auto it = events.rbegin(); it != events.rend(); ++it)
            if (it->str("event") == "status") return *it->find("status");
        return json::Value{};
    };
    CHECK(svc.handle("region.set", json::Object{{"region", "GB"}, {"located", "FR"}, {"located_age", 3600.0}}).has_value());
    CHECK(said().str("emergency_from") == "located" && said().str("emergency_country") == "FR");
    auto pass = [&](long long s) {
        now += s;
        loop.advance(std::chrono::seconds(s));
    };
    pass(tel::kLocatedFor - 3600 - 1);
    CHECK(said().str("emergency_from") == "located");
    events.clear();
    pass(1);
    CHECK(said().str("emergency_from") == "region" && said().str("emergency_country") == "GB");
    CHECK(numbers_in(said(), "emergency_numbers") == (V{"112", "911", "999"}));

    // A later fix's own day; the earlier's timer does nothing to it.
    CHECK(svc.handle("region.set", json::Object{{"region", "GB"}, {"located", "FR"}, {"located_age", 0.0}}).has_value());
    pass(3600);
    CHECK(svc.handle("region.set", json::Object{{"region", "GB"}, {"located", "DE"}, {"located_age", 0.0}}).has_value());
    pass(tel::kLocatedFor - 3600);
    CHECK(said().str("emergency_from") == "located" && svc.handle("status", json::Object{})->str("emergency_from") == "located");
    pass(3599);
    CHECK(said().str("emergency_from") == "located");
    pass(1);
    CHECK(said().str("emergency_from") == "region");
}

// The Shell's border table is drawn as China sees it, so a fix in Taiwan
// (Taipei, Kaohsiung, Kinmen: location/borders_test.go) is CN-TW, Taiwan's
// ISO 3166-2 code, no country's: it gets the numbers of Taiwan's networks
// (466), 110 and 119, not China's 120 and 122. CN-HK and CN-MO, should
// the table put Hong Kong and Macau in China too, get 999 as their
// networks (454, 455) do. Central Hong Kong (HK), Macau (MO) and Shenzhen,
// South Tibet and Aksai Chin (CN) keep theirs. Another subdivision's code
// is refused. telephonyd used to refuse CN-TW and go by the region.
static void test_located_in_parts_of_china() {
    using V = std::vector<std::string>;
    long long t = 1'800'000'000;
    auto at = [&](std::string located) { return tel::emergency_list({.located = std::move(located), .located_at = t - 60, .now = t, .region = "GB"}); };
    V tw{"112", "911", "110", "119"}, hk{"112", "911", "999"};
    CHECK(at("CN-TW") == (tel::EmergencyList{.numbers = tw, .country = "TW", .from = "located"}));
    CHECK(at("HK") == (tel::EmergencyList{.numbers = hk, .country = "HK", .from = "located"}));
    CHECK(at("MO") == (tel::EmergencyList{.numbers = hk, .country = "MO", .from = "located"}));
    CHECK(at("CN-HK") == (tel::EmergencyList{.numbers = hk, .country = "HK", .from = "located"}));
    CHECK(at("CN-MO") == (tel::EmergencyList{.numbers = hk, .country = "MO", .from = "located"}));
    CHECK(at("CN") == (tel::EmergencyList{.numbers = {"112", "911", "110", "120", "119", "122"}, .country = "CN", .from = "located"}));
    for (auto bad : {"CN-XX", "CN-", "CN-tw", "TW-CN", "CN-TW-1", "FR-75"}) CHECK(at(bad).from == "region");

    std::string dir = temp_dir();
    {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events());
        sim.set_card(false);
        svc.attach(&sim, &sim);
        auto st = [&] { return *svc.handle("status", json::Object{}); };
        auto emergency_call = [&](const std::string& number) {
            auto r = svc.handle("dial", json::Object{{"number", number}});
            if (!r) return std::string("refused: " + r.error());
            svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}});
            return std::string("called");
        };
        CHECK(svc.handle("region.set", json::Object{{"region", "CN"}, {"located", "CN-TW"}, {"located_age", 60.0}}).has_value());
        CHECK(st().str("emergency_country") == "TW" && st().str("emergency_from") == "located" && st().str("located") == "CN-TW");
        CHECK(numbers_in(st(), "emergency_numbers") == tw);
        CHECK(emergency_call("119") == "called" && emergency_call("120") == "refused: no SIM card");
        for (auto bad : {"CN-XX", "CN-", "CN-tw", "FR-75"})
            CHECK(!svc.handle("region.set", json::Object{{"region", "CN"}, {"located", bad}, {"located_age", 60.0}}).has_value());
        CHECK(st().str("located") == "CN-TW");
    }
    {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events());
        sim.set_card(false);
        svc.attach(&sim, &sim);
        auto st = *svc.handle("status", json::Object{});
        CHECK(st.str("emergency_country") == "TW" && st.str("located") == "CN-TW" && numbers_in(st, "emergency_numbers") == tw);
    }
    std::filesystem::remove_all(dir);
}

// Out of every network's reach (a lift, a tunnel): nothing registers, the
// data link goes, the calls up end as dropped, a dial, a message, USSD and
// a call in are refused, and an emergency number is tried and fails for
// want of a network; back in reach, registered with the data link again.
// Airplane mode with the data link up takes it down and brings it back.
static void test_coverage() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto st = [&] { return *svc.handle("status", json::Object{}); };
    auto refused = [](const std::expected<json::Value, std::string>& r, std::string_view why) { return !r && r.error() == why; };
    auto calls = [&] { return std::get<json::Array>(*svc.handle("calls", json::Object{})); };
    auto coverage = [&](bool on) { return svc.handle("sim.coverage", json::Object{{"on", on}}).has_value(); };
    auto last_call = [&] {
        for (auto it = events.rbegin(); it != events.rend(); ++it)
            if (it->str("event") == "call") return *it->find("call");
        return json::Value{};
    };
    CHECK(!svc.handle("sim.coverage", json::Object{{"on", 1}}).has_value());

    CHECK(st().str("data_state") == "connected" && st().find("data_ip"));
    CHECK(svc.handle("radio.set", json::Object{{"on", false}}).has_value());
    CHECK(st().str("data_state") == "off" && !st().find("data_ip"));
    CHECK(svc.handle("radio.set", json::Object{{"on", true}}).has_value());
    CHECK(st().str("data_state") == "connected" && st().find("data_ip"));

    std::string id = svc.handle("dial", json::Object{{"number", "13800000001"}})->str("call_id");
    loop.advance(1400ms);
    CHECK(coverage(false));
    CHECK(calls().empty() && last_call().str("id") == id && last_call().str("reason") == "dropped");
    auto s = st();
    CHECK(!s.flag("registered") && s.num("signal") == 0 && s.str("sim") == "ready" && s.str("data_state") == "idle" && !s.find("data_ip"));
    CHECK(tel::contract_problems(sim.status()).empty());
    CHECK(refused(svc.handle("dial", json::Object{{"number", "10086"}}), "not registered on the network"));
    CHECK(refused(svc.handle("sms.send", json::Object{{"to", "10086"}, {"text", "hi"}}), "not registered on the network"));
    CHECK(refused(svc.handle("ussd.initiate", json::Object{{"code", "*100#"}}), "not registered on the network"));
    CHECK(refused(svc.handle("sim.ring", json::Object{{"number", "13800000002"}}), "not registered on the network"));
    auto sos = svc.handle("dial", json::Object{{"number", "112"}});
    CHECK(sos.has_value());
    loop.advance(400ms);
    CHECK(calls().empty() && last_call().str("reason") == "failed" && last_call().str("cause") == "no-network");

    CHECK(coverage(true));
    s = st();
    CHECK(s.flag("registered") && s.num("signal") == 3 && s.str("data_state") == "connected" && s.find("data_ip"));
    CHECK(svc.handle("sms.send", json::Object{{"to", "10086"}, {"text", "hi"}}).has_value());
    id = svc.handle("dial", json::Object{{"number", "13800000001"}})->str("call_id");
    loop.advance(1400ms);
    CHECK(calls().size() == 1 && calls()[0].str("state") == "active");
    svc.handle("hangup", json::Object{{"call_id", id}});
}

// The modem is quiet while the screen is off and no call is up; the Shell
// says the screen, the calls come and go.
static void test_quiet() {
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto screen = [&](json::Value on) { return svc.handle("screen.set", json::Object{{"on", std::move(on)}}); };
    CHECK(!svc.handle("screen.set", json::Object{}).has_value());
    CHECK(!screen("off").has_value() && !sim.quiet());
    CHECK(screen(false).has_value() && sim.quiet());
    auto r = svc.handle("sim.ring", json::Object{{"number", "13700000001"}});
    CHECK(r.has_value() && !sim.quiet());
    CHECK(svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}}).has_value() && sim.quiet());
    // A call before the screen goes off keeps the modem talking until it ends.
    CHECK(screen(true).has_value() && !sim.quiet());
    r = svc.handle("dial", json::Object{{"number", "10010"}});
    CHECK(r.has_value() && screen(false).has_value() && !sim.quiet());
    CHECK(svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}}).has_value() && sim.quiet());
    CHECK(screen(true).has_value() && !sim.quiet());
    // Calls without a word of the screen leave the modem as it is.
    tel::Service fresh("", [](const json::Value&) {});
    tel::SimModem other(loop, fresh.events(), network());
    fresh.attach(&other, &other);
    other.set_quiet(true);
    r = fresh.handle("sim.ring", json::Object{{"number", "13700000001"}});
    CHECK(fresh.handle("hangup", json::Object{{"call_id", r->str("call_id")}}).has_value() && other.quiet());
}

static void test_ussd() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    const tel::SimNetwork& net = network();
    tel::SimModem sim(loop, svc.events(), net);
    svc.attach(&sim, &sim);
    events.clear();  // the status with the APN chosen
    auto send = [&](const char* method, const char* key, std::string value) {
        return svc.handle(method, json::Object{{key, std::move(value)}});
    };
    auto is = [](const std::expected<json::Value, std::string>& r, std::string_view state, std::string_view text) {
        return r && r->str("state") == state && r->str("text") == text;
    };
    auto fails = [](const std::expected<json::Value, std::string>& r, std::string_view err) { return !r && r.error() == err; };
    const std::string& menu = net.ussd_menu;

    CHECK(is(send("ussd.initiate", "code", "*100#"), "done", net.ussd_answers.at("*100#")));
    CHECK(is(send("ussd.initiate", "code", "*123#"), "done", net.ussd_unknown));
    CHECK(is(send("ussd.initiate", "code", "#" + std::string(30, '1') + "#"), "done", net.ussd_unknown));
    for (const auto& bad : std::vector<std::string>{"", "100#", "*100", "*#", "*10a#", "**", "1*100#", "*" + std::string(31, '1') + "#"})
        CHECK(fails(send("ussd.initiate", "code", bad), "invalid code"));
    CHECK(fails(send("ussd.respond", "text", "1"), "no ussd session"));
    CHECK(svc.handle("ussd.cancel", json::Object{}).has_value());

    CHECK(is(send("ussd.initiate", "code", "*101#"), "input", menu));
    CHECK(fails(send("ussd.initiate", "code", "*100#"), "ussd session open"));
    CHECK(is(send("ussd.respond", "text", "9"), "input", net.ussd_menu_retry + "\n" + menu));
    CHECK(is(send("ussd.respond", "text", "1"), "done", net.ussd_menu_answers.at("1")));
    CHECK(fails(send("ussd.respond", "text", "1"), "no ussd session"));
    send("ussd.initiate", "code", "*101#");
    CHECK(is(send("ussd.respond", "text", "2"), "done", net.ussd_menu_answers.at("2")));
    send("ussd.initiate", "code", "*101#");
    CHECK(is(send("ussd.respond", "text", "3"), "done", net.ussd_menu_answers.at("3")));

    send("ussd.initiate", "code", "*101#");
    CHECK(svc.handle("ussd.cancel", json::Object{}).has_value());
    CHECK(fails(send("ussd.respond", "text", "1"), "no ussd session"));
    CHECK(events.empty());

    CHECK(svc.handle("sim.ussd", json::Object{{"text", "Your plan renews tomorrow."}, {"request", false}}).has_value());
    CHECK(events.size() == 1 && events[0].str("event") == "ussd" && events[0].str("state") == "notify" &&
          events[0].str("text") == "Your plan renews tomorrow.");
    CHECK(fails(send("ussd.respond", "text", "1"), "no ussd session"));
    CHECK(svc.handle("sim.ussd", json::Object{{"text", "Reply 1 to renew"}, {"request", true}}).has_value());
    CHECK(events.size() == 2 && events[1].str("state") == "input" && events[1].str("text") == "Reply 1 to renew");
    CHECK(fails(send("ussd.initiate", "code", "*100#"), "ussd session open"));
    CHECK(is(send("ussd.respond", "text", "anything"), "done", net.ussd_received));

    // Locking the SIM ends a waiting session from the network's side.
    send("ussd.initiate", "code", "*101#");
    svc.handle("sim.lock", json::Object{{"pin", "1234"}});
    CHECK(events.size() >= 3 && events[2].str("event") == "ussd" && events[2].str("state") == "done" && events[2].str("text") == "");
    CHECK(fails(send("ussd.respond", "text", "1"), "no ussd session"));
    CHECK(fails(send("ussd.initiate", "code", "*100#"), "the SIM is locked"));
    CHECK(fails(svc.handle("sim.ussd", json::Object{{"text", "x"}, {"request", true}}), "the SIM is locked"));
}

// The network's call waiting service: on until turned off; off, a caller
// during a connected or held call hears busy and the phone hears nothing
// of it. Asked and set only on the network, as USSD; the network keeps it.
static void test_call_waiting() {
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto get = [&] { return svc.handle("callwaiting.get", json::Object{}); };
    auto set = [&](json::Value on) { return svc.handle("callwaiting.set", json::Object{{"on", std::move(on)}}); };
    auto is = [](const std::expected<json::Value, std::string>& r, bool on) { return r && r->find("on") && r->flag("on") == on; };
    auto fails = [](const std::expected<json::Value, std::string>& r, std::string_view why) { return !r && r.error() == why; };
    auto calls = [&] { return std::get<json::Array>(*svc.handle("calls", json::Object{})); };
    auto ring = [&](const char* number) { return svc.handle("sim.ring", json::Object{{"number", number}}); };
    auto dial = [&] {
        std::string id = svc.handle("dial", json::Object{{"number", "13800000001"}})->str("call_id");
        loop.advance(1400ms);
        return id;
    };

    CHECK(is(get(), true));
    CHECK(fails(svc.handle("callwaiting.set", json::Object{}), "on: true or false"));
    CHECK(fails(set("off"), "on: true or false") && is(get(), true));
    CHECK(is(set(false), false) && is(get(), false));

    std::string first = dial();
    CHECK(calls().size() == 1 && calls()[0].str("state") == "active");
    size_t seen = events.size();
    CHECK(fails(ring("13700000002"), tel::kCallerBusy) && calls().size() == 1 && events.size() == seen);
    CHECK(svc.handle("hold", json::Object{{"call_id", first}, {"on", true}}).has_value());
    CHECK(fails(ring("13700000002"), tel::kCallerBusy) && calls().size() == 1);
    CHECK(svc.handle("hangup", json::Object{{"call_id", first}}).has_value() && calls().empty());
    auto alone = ring("13700000002");
    CHECK(alone && calls().size() == 1 && calls()[0].str("state") == "incoming");
    CHECK(svc.handle("answer", json::Object{{"call_id", alone->str("call_id")}}).has_value());
    CHECK(fails(ring("13700000003"), tel::kCallerBusy) && calls().size() == 1);
    CHECK(svc.handle("hangup", json::Object{{"call_id", alone->str("call_id")}}).has_value());

    CHECK(is(set(true), true) && is(get(), true));
    first = dial();
    auto second = ring("13700000002");
    CHECK(second && calls().size() == 2);
    CHECK(svc.handle("hangup", json::Object{{"call_id", second->str("call_id")}}).has_value());
    CHECK(svc.handle("hangup", json::Object{{"call_id", first}}).has_value() && calls().empty());

    CHECK(svc.handle("sim.coverage", json::Object{{"on", false}}).has_value());
    CHECK(fails(get(), tel::kNoNetwork) && fails(set(false), tel::kNoNetwork));
    CHECK(svc.handle("sim.coverage", json::Object{{"on", true}}).has_value());
    CHECK(svc.handle("radio.set", json::Object{{"on", false}}).has_value());
    CHECK(fails(get(), tel::kRadioOff) && fails(set(false), tel::kRadioOff));
    CHECK(svc.handle("radio.set", json::Object{{"on", true}}).has_value());
    CHECK(svc.handle("sim.tray", json::Object{{"in", false}}).has_value());
    CHECK(fails(get(), tel::kNoSim) && fails(set(false), tel::kNoSim));
    CHECK(svc.handle("sim.tray", json::Object{{"in", true}}).has_value());
    svc.handle("sim.lock", json::Object{{"pin", "1234"}});
    CHECK(fails(get(), tel::kSimLocked) && fails(set(false), tel::kSimLocked));
    CHECK(svc.handle("sim.unlock", json::Object{{"pin", "1234"}}).has_value());
    CHECK(is(get(), true));
#ifdef TEL_MODEMMANAGER
    tel::MmModem mm(loop, svc.events());
    std::optional<std::expected<bool, std::string>> asked, turned;
    mm.call_waiting([&](const std::expected<bool, std::string>& r) { asked = r; });
    mm.set_call_waiting(false, [&](const std::expected<bool, std::string>& r) { turned = r; });
    CHECK(asked && !*asked && asked->error() == "ModemManager is not running");
    CHECK(turned && !*turned && turned->error() == "ModemManager is not running");
#endif
}

static void test_sim_network() {
    const tel::SimNetwork def;
    auto empty = tel::SimNetwork::parse("{}");
    CHECK(empty && empty->op == def.op && empty->ussd_menu == def.ussd_menu && empty->sms_replies == def.sms_replies);
    auto some = tel::SimNetwork::parse(R"({"operator":"X","ussd_menu_answers":{"1":"one"}})");
    const tel::SimNetwork::Texts one{{"1", "one"}};
    CHECK(some && some->op == "X" && some->ussd_menu_answers == one);
    CHECK(some && some->ussd_unknown == def.ussd_unknown && some->ussd_answers == def.ussd_answers);
    for (const char* bad : {"[]", "{", R"({"operator":1})", R"({"opertor":"X"})", R"({"sms_replies":"x"})", R"({"sms_replies":{"1":2}})"})
        CHECK(!tel::SimNetwork::parse(bad).has_value());
    CHECK(!tel::SimNetwork::load("/nonexistent/sim-network.json").has_value());

    // The data file sets every text, so none of the English shows through.
    const tel::SimNetwork& net = network();
    CHECK(net.op != def.op && net.sms_echo != def.sms_echo && net.sms_replies != def.sms_replies);
    CHECK(net.ussd_answers != def.ussd_answers && net.ussd_menu != def.ussd_menu && net.ussd_menu_answers != def.ussd_menu_answers);
    CHECK(net.ussd_menu_retry != def.ussd_menu_retry && net.ussd_unknown != def.ussd_unknown && net.ussd_received != def.ussd_received);

    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events(), net);
    svc.attach(&sim, &sim);
    CHECK(svc.handle("status", json::Object{})->str("operator") == net.op);
    CHECK(svc.handle("sms.send", json::Object{{"to", "10086"}, {"text", "balance?"}}).has_value());
    loop.advance(1000ms);
    auto pending = std::get<json::Array>(*svc.handle("sms.pending", json::Object{}));
    CHECK(pending.size() == 3 && pending[2].find("sms")->str("text") == net.sms_replies.at("10086"));

    tel::SimModem english(loop, svc.events());
    CHECK(english.status().op == def.op);
}

// The SIM's country, the network's and the zone the network sends: from
// sim-network.json, then as a test sets them (a SIM from Mexico).
static void test_country_and_nitz() {
    const tel::SimNetwork& net = network();
    CHECK(net.sim_mcc == "460" && net.nitz && net.nitz->offset == 480);
    for (const char* bad : {R"({"sim_mcc":"46"})", R"({"net_mcc":"4600"})", R"({"nitz_offset":"x"})"})
        CHECK(!tel::SimNetwork::parse(bad).has_value());
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); });
    tel::SimModem sim(loop, svc.events(), net);
    svc.attach(&sim, &sim);
    auto st = *svc.handle("status", json::Object{});
    CHECK(st.str("sim_mcc") == "460" && st.str("net_mcc") == "460");
    CHECK(st.find("nitz") && st.find("nitz")->num("offset") == 480 && st.find("nitz")->num("time") > 0);
    CHECK(svc.handle("sim.network", json::Object{{"sim_mcc", "334"}, {"net_mcc", "334"}, {"nitz_offset", -360}}).has_value());
    st = *svc.handle("status", json::Object{});
    CHECK(st.str("sim_mcc") == "334" && st.find("nitz")->num("offset") == -360 && st.find("nitz")->num("dst") == 0);
    CHECK(!events.empty() && events.back().str("event") == "status" && events.back().find("status")->str("sim_mcc") == "334");
    CHECK(svc.handle("sim.network", json::Object{{"sim_mcc", "460"}, {"net_mcc", "214"}}).has_value());
    st = *svc.handle("status", json::Object{});
    CHECK(st.str("net_mcc") == "214" && !st.find("nitz"));
    CHECK(!svc.handle("sim.network", json::Object{{"sim_mcc", "33"}}).has_value());
    sim.lock("1234");
    CHECK(svc.handle("status", json::Object{})->str("sim_mcc") == "");
    CHECK(tel::SimModem(loop, svc.events()).status().sim_mcc == "");
}

// The carriers' APNs (apns.json): chosen by MCC and MNC, a virtual
// operator's entry by the SIM's SPN or a GID1 prefix; the database refuses
// malformed entries.
static const tel::ApnDb& apn_db() {
    static const tel::ApnDb db = [] {
        auto d = tel::ApnDb::load(TEL_APNS);
        if (!d) {
            std::println(stderr, "{}", d.error());
            std::exit(EXIT_FAILURE);
        }
        return *d;
    }();
    return db;
}

static void test_apn_db() {
    const auto& db = apn_db();
    tel::ApnStore store;
    auto internet = [&](tel::SimId id) {
        auto l = store.list(db, id);
        return l.internet() ? l.internet()->apn : std::string("-");
    };
    for (const char* mnc : {"00", "02", "04", "07", "08", "13"}) CHECK(internet({"460", mnc}) == "cmnet");
    for (const char* mnc : {"01", "06", "09"}) CHECK(internet({"460", mnc}) == "3gnet");
    for (const char* mnc : {"03", "05", "11"}) CHECK(internet({"460", mnc}) == "ctnet");
    CHECK(internet({"460", "15"}) == "cbnet");
    CHECK(internet({"460", "20"}) == "-" && internet({"262", "02"}) == "-" && internet({"460", ""}) == "-");

    auto cm = store.list(db, {"460", "00"});
    CHECK(cm.carrier == "\u4e2d\u56fd\u79fb\u52a8" && cm.apns.size() == 3 && cm.selected == "cmnet" && !cm.edited);
    CHECK(cm.internet()->ip_type == "ipv4v6" && cm.internet()->has("ia") && cm.internet()->auth == "none");
    const tel::Apn& mms = cm.apns[1];
    CHECK(mms.apn == "cmwap" && mms.has("mms") && !mms.has("default") && mms.mmsc == "http://mmsc.monternet.com" && mms.mms_port == 80);
    CHECK(cm.apns[2].apn == "ims" && cm.apns[2].types == std::vector<std::string>{"ims"});

    // China Telecom's SIMs on 460-01 name themselves in their SPN.
    for (const char* spn : {"China Telecom", "CHINA TELECOM"}) {
        auto ct = store.list(db, {"460", "01", spn});
        CHECK(ct.internet() && ct.internet()->apn == "ctnet" && ct.internet()->auth == "pap-chap" && ct.internet()->user == "ctnet@mycdma.cn");
    }
    CHECK(internet({"460", "01", "\u4e2d\u56fd\u8054\u901a"}) == "3gnet");

    auto mvno = tel::ApnDb::parse(R"({"carriers":[
        {"name":"Host","mcc":"001","mnc":["01"],"apns":[{"id":"net","name":"Host","apn":"host","types":["default"]}]},
        {"name":"Virtual","mcc":"001","mnc":["01"],"gid1":"4C","apns":[{"id":"net","name":"V","apn":"virtual","types":["default","mms"],"ip_type":"ipv4"}]}]})");
    CHECK(mvno.has_value());
    if (mvno) {
        auto l = store.list(*mvno, {"001", "01", "", "4c01ff"});
        CHECK(l.carrier == "Virtual" && l.internet()->apn == "virtual" && l.internet()->ip_type == "ipv4");
        CHECK(store.list(*mvno, {"001", "01", "", "4d"}).internet()->apn == "host");
        CHECK(store.list(*mvno, {"001", "01"}).internet()->apn == "host");
    }
    for (const char* bad : {
             R"({"carriers":[{"name":"X","mcc":"001","mnc":["01"],"apns":[{"id":"a","name":"A","apn":"cm net","types":["default"]}]}]})",
             R"({"carriers":[{"name":"X","mcc":"001","mnc":["01"],"apns":[{"id":"a","name":"A","apn":"a","types":[]}]}]})",
             R"({"carriers":[{"name":"X","mcc":"001","mnc":["01"],"apns":[{"id":"a","name":"A","apn":"a","types":["web"]}]}]})",
             R"({"carriers":[{"name":"X","mcc":"001","mnc":["01"],"apns":[{"id":"a","name":"A","apn":"a","types":["default"]},{"id":"a","name":"B","apn":"b","types":["mms"]}]}]})",
             R"({"carriers":[{"name":"X","mcc":"001","mnc":["01"],"apns":[{"id":"a","name":"A","apn":"a","types":["default"],"auth":"pap"}]}]})",
             R"({"carriers":[{"name":"X","mcc":"001","mnc":["1"],"apns":[{"id":"a","name":"A","apn":"a","types":["default"]}]}]})",
             R"({"carriers":[{"name":"X","mcc":"001","mnc":["01"],"apns":[{"id":"a","name":"A","apn":"a","types":["default"],"proxy":"x"}]}]})",
             R"({"carriers":[{"name":"X","mcc":"001","mnc":["01"],"apns":[{"id":"a","name":"A","apn":"a.","types":["default"]}]}]})",
             R"({"carriers":[{"name":"X","mcc":"001","mnc":["01"],"apns":[{"id":"a","name":"A","apn":"a","types":["default"],"ip_type":"ip"}]}]})",
             R"({"carriers":[],"extra":1})", R"([])"})
        CHECK(!tel::ApnDb::parse(bad).has_value());
    CHECK(!tel::ApnDb::load("/nonexistent/apns.json").has_value());

    tel::Apn with_password = *cm.internet();
    with_password.password = "secret";
    auto j = with_password.to_json();
    CHECK(!j.find("password") && j.flag("password_set") && with_password.to_json(true).str("password") == "secret");
}

// The user's APNs: a change copies the carrier's list, kept per carrier
// (0600: passwords) across restarts; reset drops the copy.
static void test_apn_store() {
    const auto& db = apn_db();
    std::string dir = temp_dir(), path = dir + "/apns.json";
    const tel::SimId cm{"460", "00"};
    auto apn = [](std::string_view json) { return *tel::Apn::from_json(*json::parse(json)); };
    {
        tel::ApnStore store(path);
        CHECK(!store.select(db, cm, "cmwap"));  // not an internet APN
        CHECK(!store.select(db, cm, "nope"));
        auto id = store.save(db, cm, apn(R"({"name":"Office","apn":"corp.example","types":["default"],"auth":"chap","user":"me","password":"pw"})"), true);
        CHECK(id && *id == "u1");
        auto l = store.list(db, cm);
        CHECK(l.edited && l.apns.size() == 4 && l.apns[3].edited && !l.apns[0].edited && l.selected == "cmnet");
        CHECK(store.select(db, cm, "u1").has_value());
        CHECK(store.list(db, cm).internet()->apn == "corp.example");
        // Changed without a password: the old one stays.
        CHECK(store.save(db, cm, apn(R"({"id":"u1","name":"Office","apn":"corp2.example","types":["default"],"auth":"chap","user":"me"})"), false));
        CHECK(store.list(db, cm).internet()->password == "pw");
        CHECK(store.save(db, cm, apn(R"({"id":"cmnet","name":"CMNET","apn":"cmnet","types":["default"],"ip_type":"ipv4"})"), false));
        CHECK(!store.save(db, cm, apn(R"({"id":"zz","name":"Z","apn":"z","types":["default"]})"), false));
        CHECK(store.remove(db, cm, "cmwap").has_value() && !store.remove(db, cm, "cmwap"));
        CHECK(!store.save(db, {"460", ""}, apn(R"({"name":"Z","apn":"z","types":["default"]})"), false));
        CHECK(!store.reset({}));
    }
    auto perms = std::filesystem::status(path).permissions();
    CHECK((perms & (std::filesystem::perms::group_all | std::filesystem::perms::others_all)) == std::filesystem::perms::none);
    {
        tel::ApnStore store(path);
        auto l = store.list(db, cm);
        CHECK(l.apns.size() == 3 && l.selected == "u1" && l.internet()->password == "pw" && l.internet()->apn == "corp2.example");
        CHECK(l.apns[0].ip_type == "ipv4" && l.apns[0].edited);
        CHECK(store.list(db, {"460", "01"}).internet()->apn == "3gnet");  // another carrier's untouched
        CHECK(store.remove(db, cm, "u1").has_value() && store.list(db, cm).selected == "cmnet");
        CHECK(store.save(db, cm, apn(R"({"name":"New","apn":"new","types":["mms"]})"), false) == "u2");
        CHECK(store.reset(cm).has_value());
        l = store.list(db, cm);
        CHECK(!l.edited && l.apns.size() == 3 && l.selected == "cmnet" && l.internet()->ip_type == "ipv4v6");
        // New APNs up to tel::kMaxApns a SIM, the carrier's counted; then
        // none, but a change still goes, and a delete makes room.
        size_t added = 0;
        while (store.save(db, cm, apn(R"({"name":"N","apn":"n","types":["default"]})"), false) && added <= tel::kMaxApns) added++;
        CHECK(added == tel::kMaxApns - 3 && store.list(db, cm).apns.size() == tel::kMaxApns);
        auto full = store.save(db, cm, apn(R"({"name":"N","apn":"n","types":["default"]})"), false);
        CHECK(!full && full.error() == tel::refused::kFull);
        CHECK(store.save(db, cm, apn(R"({"id":"cmnet","name":"CMNET","apn":"cmnet2","types":["default"]})"), false));
        CHECK(store.remove(db, cm, "cmwap").has_value());
        CHECK(store.save(db, cm, apn(R"({"name":"N","apn":"n","types":["default"]})"), false));
        CHECK(store.reset(cm).has_value());
    }
    for (const char* bad : {R"({"name":"","apn":"a","types":["default"]})", R"({"name":"A","apn":"","types":["default"]})",
                            R"({"name":"A","apn":"a","types":["default"],"mms_port":70000})", R"({"name":"A","apn":"a","types":["default"],"user":"a\nb"})",
                            R"({"name":"A","apn":"a","types":["default","default"]})", R"("cmnet")"})
        CHECK(!tel::Apn::from_json(*json::parse(bad)));
    std::filesystem::remove_all(dir);
}

// apn.set's refusals end in the words Settings translates (tel::refused,
// ui.ErrAPN*): each member's limit, the SIM's network unknown, an APN gone,
// one not for the internet, a full list. A refused change leaves the
// carrier's list as it was.
static void test_apn_refusals() {
    namespace r = tel::refused;
    auto why = [](const auto& e) { return e ? std::string("done") : e.error(); };
    auto with = [&](const std::string& member, std::string value) {
        json::Object o{{"name", "A"}, {"apn", "a"}, {"types", json::Array{"default"}}};
        o[member] = std::move(value);
        return why(tel::Apn::from_json(o));
    };
    // Labels of nine letters, dots between: a valid APN up to its limit.
    auto text = [](size_t n) {
        std::string s(n, 'a');
        for (size_t i = 9; i + 1 < n; i += 10) s[i] = '.';
        return s;
    };
    for (auto [member, most, longer] : {std::tuple{"name", 64, r::kNameLong}, {"apn", 100, r::kBadApn}, {"user", 64, r::kUserLong},
                                        {"password", 64, r::kPasswordLong}, {"mmsc", 256, r::kMmscLong}, {"mms_proxy", 255, r::kMmsProxyLong}}) {
        CHECK(with(member, text(most)) == "done");
        CHECK(with(member, text(most + 1)) == longer);
        CHECK(with(member, "a\tb") == std::format("{}: {}", member, r::kControl));
    }
    CHECK(with("name", "") == r::kNoName && with("apn", "cm net") == r::kBadApn && with("apn", "a..b") == r::kBadApn);
    CHECK(with("auth", "chap") == r::kNeedsUser);

    const auto& db = apn_db();
    const tel::SimId cm{"460", "00"};
    tel::ApnStore store;
    tel::Apn net{.name = "N", .apn = "n", .types = {"default"}};
    CHECK(why(store.save(db, {"460", ""}, net, false)) == r::kSimUnknown && why(store.remove(db, {}, "cmnet")) == r::kSimUnknown);
    CHECK(why(store.select(db, {}, "cmnet")) == r::kSimUnknown && why(store.reset({})) == r::kSimUnknown);
    tel::Apn gone = net;
    gone.id = "zz";
    CHECK(why(store.save(db, cm, gone, false)) == r::kGone && why(store.remove(db, cm, "zz")) == r::kGone && why(store.select(db, cm, "zz")) == r::kGone);
    CHECK(!store.list(db, cm).edited);
    CHECK(why(store.select(db, cm, "cmwap")) == r::kNotInternet);
    CHECK(std::string_view(r::kFull).contains(std::format(" {} ", tel::kMaxApns)));

    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {}, db);
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto set = [&](json::Object p) { return why(svc.handle("apn.set", p)); };
    CHECK(set({{"op", "save"}, {"apn", json::Object{{"name", std::string(65, 'n')}, {"apn", "n"}, {"types", json::Array{"default"}}}}}) == r::kNameLong);
    CHECK(set({{"op", "save"}, {"apn", json::Object{{"name", "N"}, {"apn", "n"}, {"types", json::Array{"default"}}, {"user", "a\nb"}}}}) ==
          std::format("user: {}", r::kControl));
    CHECK(set({{"op", "select"}, {"id", "ims"}}) == r::kNotInternet && set({{"op", "delete"}, {"id", "zz"}}) == r::kGone);
    sim.lock("1234");
    CHECK(set({{"op", "reset"}}) == r::kSimUnknown);
}

// A state file cut short (a power cut, a full disk) is read from its copy;
// with neither whole the service still starts, from the defaults, but with
// the radio off: airplane mode must not give way to a transmitting radio
// before the Shell sets the switches again. Neither file there is a first
// start, the radio on.
static void test_damaged_state() {
    std::string dir = temp_dir();
    auto path = [&](const char* name) { return (std::filesystem::path(dir) / name).string(); };
    auto halve = [&](const char* name) { std::filesystem::resize_file(path(name), std::filesystem::file_size(path(name)) / 2); };
    auto spoil = [&](const char* name) {
        std::ofstream(path(name)) << "{\"radio\":";
        std::ofstream(path(name) + ".bak") << "{\"log\":[";
    };
    struct Seen {
        bool radio, data;
        size_t pending;
    };
    auto start = [&](auto&& act) {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        act(svc);
        auto st = *svc.handle("status", json::Object{});
        return Seen{st.flag("radio", true), st.flag("data", true), std::get<json::Array>(*svc.handle("sms.pending", json::Object{})).size()};
    };
    auto seen = start([](tel::Service& svc) {
        CHECK(svc.handle("data.set", json::Object{{"on", false}}).has_value());
        CHECK(svc.handle("radio.set", json::Object{{"on", false}}).has_value());
        svc.events().sms(tel::Sms{.id = "m1", .peer = "10086", .dir = "in", .text = "kept", .at = 6});
    });
    CHECK(!seen.radio && !seen.data && seen.pending == 1);

    halve("radio.json");
    halve("telephony.json");
    seen = start([](tel::Service&) {});
    CHECK(!seen.radio && !seen.data && seen.pending == 1);
    std::stringstream radio;
    radio << std::ifstream(path("radio.json")).rdbuf();
    CHECK(json::parse(radio.str()).has_value());

    spoil("radio.json");
    spoil("telephony.json");
    seen = start([](tel::Service&) {});
    CHECK(!seen.radio && seen.pending == 0);
    seen = start([](tel::Service& svc) { CHECK(svc.handle("radio.set", json::Object{{"on", true}}).has_value()); });
    CHECK(seen.radio);

    for (const char* f : {"radio.json", "radio.json.bak", "telephony.json", "telephony.json.bak"}) std::filesystem::remove(path(f));
    CHECK(start([](tel::Service&) {}).radio);

    const auto& db = apn_db();
    const tel::SimId cm{"460", "00"};
    {
        tel::ApnStore store(path("apns.json"));
        CHECK(store.save(db, cm, tel::Apn{.name = "Office", .apn = "corp.example", .types = {"default"}, .password = "pw"}, true) == "u1");
        CHECK(store.select(db, cm, "u1").has_value());
    }
    auto perms = std::filesystem::status(path("apns.json.bak")).permissions();
    CHECK((perms & (std::filesystem::perms::group_all | std::filesystem::perms::others_all)) == std::filesystem::perms::none);
    halve("apns.json");
    {
        auto l = tel::ApnStore(path("apns.json")).list(db, cm);
        CHECK(l.edited && l.selected == "u1" && l.internet() && l.internet()->password == "pw");
    }
    spoil("apns.json");
    {
        auto l = tel::ApnStore(path("apns.json")).list(db, cm);
        CHECK(!l.edited && l.selected == "cmnet");
    }
    std::filesystem::remove_all(dir);
}

// State files that cannot be written (the storage full or failing; here
// the state directory is a file): an APN change is refused and not made,
// as it would be gone after a restart, and Settings would have shown it
// saved. The rest goes on, kept in memory.
static void test_state_not_written() {
    std::string dir = temp_dir(), state = dir + "/state";
    std::ofstream(state) << "a file, not a directory";
    const auto& db = apn_db();
    const tel::SimId cm{"460", "00"};
    tel::ApnStore store(state + "/apns.json");
    auto saved = store.save(db, cm, tel::Apn{.name = "Office", .apn = "corp.example", .types = {"default"}}, false);
    CHECK(!saved && saved.error() == "the change could not be written");
    CHECK(!store.select(db, cm, "cmnet") && !store.remove(db, cm, "cmwap") && !store.reset(cm));
    auto l = store.list(db, cm);
    CHECK(!l.edited && l.apns.size() == 3 && l.selected == "cmnet");

    tel::Loop loop;
    tel::Service svc(state, [](const json::Value&) {}, db);
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto set = svc.handle("apn.set", json::Object{{"op", "save"}, {"apn", json::Object{{"name", "Office"}, {"apn", "corp.example"}, {"types", json::Array{"default"}}}}});
    CHECK(!set && set.error() == "the change could not be written");
    CHECK(!svc.handle("apn.list", json::Object{})->flag("edited"));
    svc.events().sms(tel::Sms{.id = "m1", .peer = "10086", .dir = "in", .text = "kept", .at = 6});
    CHECK(std::get<json::Array>(*svc.handle("sms.pending", json::Object{})).size() == 1);
    auto written = tel::statefile::write(state + "/radio.json", "{}");
    CHECK(!written && written.error() == ENOTDIR);
    std::filesystem::remove_all(dir);
}

// The storage full (ENOSPC, EDQUOT) is told apart from the rest (EIO
// here) in apn.set's refusal, for Settings to say which and what to do;
// before, both were "the change could not be written".
static void test_storage_full() {
    std::string dir = temp_dir();
    const auto& db = apn_db();
    const tel::SimId cm{"460", "00"};
    tel::Loop loop;
    tel::Service svc(dir, [](const json::Value&) {}, db);
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    tel::ApnStore store(dir + "/apns.json");
    const tel::Apn office{.name = "Office", .apn = "corp.example", .types = {"default"}};
    struct Case {
        int err;
        std::string why;
    };
    const std::string full = "the change could not be written: the storage is full";
    for (const Case& c : std::vector<Case>{{ENOSPC, full}, {EDQUOT, full}, {EIO, "the change could not be written"}}) {
        tel::statefile::fake_write_error([&c](const std::string& p) { return p.ends_with("apns.json") ? c.err : 0; });
        auto written = tel::statefile::write(dir + "/apns.json", "{}");
        CHECK(!written && written.error() == c.err);
        auto saved = store.save(db, cm, office, false);
        CHECK(!saved && saved.error() == c.why);
        auto selected = store.select(db, cm, "cmnet");
        auto removed = store.remove(db, cm, "cmwap");
        auto reset = store.reset(cm);
        CHECK(!selected && selected.error() == c.why && !removed && removed.error() == c.why && !reset && reset.error() == c.why);
        auto set = svc.handle("apn.set", json::Object{{"op", "delete"}, {"id", "cmwap"}});
        CHECK(!set && set.error() == c.why);
        auto l = store.list(db, cm);
        CHECK(!l.edited && l.apns.size() == 3 && l.selected == "cmnet");
    }
    tel::statefile::fake_write_error({});
    CHECK(store.save(db, cm, office, false) == "u1");
    CHECK(svc.handle("apn.set", json::Object{{"op", "delete"}, {"id", "cmwap"}}).has_value());
    std::filesystem::remove_all(dir);
}

// A directory as the kernel shows one encrypted with its key not in it
// (43-phone-partitions.md §11.3): no name found by its plain text (the
// files moved aside) and dir_locked true; open() puts them back, as the
// key reaching the kernel does.
struct LockedDir {
    std::string dir, aside;
    explicit LockedDir(std::string d) : dir(std::move(d)), aside(dir + ".aside") {
        std::filesystem::rename(dir, aside);
        std::filesystem::create_directory(dir);
        tel::statefile::fake_locked([d = dir](const std::string& p) { return p == d || p.starts_with(d + "/"); });
    }
    ~LockedDir() { tel::statefile::fake_locked({}); }
    void open() {
        std::filesystem::remove_all(dir);
        std::filesystem::rename(aside, dir);
        tel::statefile::fake_locked({});
    }
};

static std::vector<std::string> pending_keys(tel::Service& svc) {
    auto pending = std::get<json::Array>(*svc.handle("sms.pending", json::Object{}));
    std::vector<std::string> out;
    for (const auto& e : pending) out.push_back(e.str("key"));
    return out;
}

// telephony.json in a locked directory (telephony/ encrypted and its key
// not in the kernel; it is not encrypted today) is not an empty call log:
// the calls made and the messages come in meanwhile are kept in memory,
// nothing is written there, and log.import and log.delete are refused, as
// the entries they change are in the file. Once it opens, the next write
// reads it again: the calls made meanwhile go above the file's, the
// messages pending after the file's, those phone-smsd acknowledged
// meanwhile out, and imported entries number on from the file's. Before,
// the service started with an empty log and wrote it over the file at
// the first call.
static void test_call_log_locked() {
    std::string dir = temp_dir();
    auto entry = [](const char* number, const char* dir, const char* result, long long at) {
        return json::Object{{"number", number}, {"dir", dir}, {"result", result}, {"at", at}, {"duration", 0}};
    };
    auto import = [&](tel::Service& svc, json::Object e) { return svc.handle("log.import", json::Object{{"entries", json::Array{std::move(e)}}}); };
    auto log_of = [](tel::Service& svc) { return std::get<json::Array>(*svc.handle("log", json::Object{})); };
    {
        tel::Service svc(dir, [](const json::Value&) {});
        CHECK(import(svc, entry("10086", "in", "missed", 1000)).has_value() && import(svc, entry("10010", "out", "outgoing", 900)).has_value());
        svc.events().sms(tel::Sms{.id = "m1", .peer = "10086", .dir = "in", .text = "one", .at = 5});
        svc.events().sms(tel::Sms{.id = "m2", .peer = "10086", .dir = "in", .text = "two", .at = 6});
    }
    LockedDir locked(dir);
    {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        CHECK(svc.handle("radio.set", json::Object{{"on", true}}).has_value());
        svc.handle("dial", json::Object{{"number", "13900000000"}});  // busy
        loop.advance(2000ms);
        auto log = log_of(svc);
        CHECK(log.size() == 1 && log[0].str("result") == "busy");
        svc.events().sms(tel::Sms{.id = "m3", .peer = "10086", .dir = "in", .text = "three", .at = 7});
        CHECK(svc.handle("sms.ack", json::Object{{"keys", json::Array{"m1"}}})->num("acked") == 0);
        CHECK(pending_keys(svc) == std::vector<std::string>{"m3"});
        auto refused = import(svc, entry("10000", "in", "answered", 800));
        CHECK(!refused && refused.error() == "the call log is locked: its directory's key is not in the kernel");
        CHECK(!svc.handle("log.delete", json::Object{{"ids", json::Array{"i1"}}}).has_value());
        CHECK(std::filesystem::is_empty(dir));

        locked.open();
        std::string id = svc.handle("dial", json::Object{{"number", "13800000001"}})->str("call_id");
        loop.advance(1500ms);
        CHECK(svc.handle("hangup", json::Object{{"call_id", id}}).has_value());
        log = log_of(svc);
        CHECK(log.size() == 4 && log[0].str("result") == "outgoing" && log[1].str("result") == "busy" && log[2].str("id") == "i1" &&
              log[3].str("id") == "i2");
        CHECK(pending_keys(svc) == (std::vector<std::string>{"m2", "m3"}));
        auto ids = import(svc, entry("10000", "in", "answered", 800));
        CHECK(ids && json::dump(*ids) == R"({"ids":["i3"]})");
    }
    tel::Service again(dir, [](const json::Value&) {});
    auto log = log_of(again);
    CHECK(log.size() == 5 && log[0].str("result") == "outgoing" && log[4].str("id") == "i3");
    CHECK(pending_keys(again) == (std::vector<std::string>{"m2", "m3"}));
    std::filesystem::remove_all(dir);
}

// radio.json, place.json and the user's APNs (apns.json) in a locked
// directory: the radio stays off until the Shell sets it, as with a
// damaged radio.json; the emergency numbers come from what the modem and
// the Shell say; the database's APNs are in use and changes to them are
// refused as locked (not as the storage failing); nothing is written
// there. Once open, the switches are written as the Shell set them,
// place.json keeps the network seen before where this run has seen none,
// and the user's APNs are read before the next change. Before, the radio
// came on (a phone in airplane mode
// transmitting), and the first write put an empty last network and an APN
// list without the user's over theirs.
static void test_radio_place_apns_locked() {
    std::string dir = temp_dir();
    const auto& db = apn_db();
    const tel::SimId cm{"460", "00"};
    {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        CHECK(svc.handle("data.set", json::Object{{"on", false}}).has_value());
        CHECK(svc.handle("region.set", json::Object{{"region", "GB"}}).has_value());
        tel::ApnStore store(dir + "/apns.json");
        CHECK(store.save(db, cm, tel::Apn{.name = "Office", .apn = "corp.example", .types = {"default"}, .password = "pw"}, true) == "u1");
        CHECK(store.select(db, cm, "u1").has_value());
    }
    LockedDir locked(dir);
    {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events());
        sim.set_card(false);
        svc.attach(&sim, &sim);
        auto st = [&] { return *svc.handle("status", json::Object{}); };
        CHECK(!st().flag("radio", true) && st().str("emergency_from").empty());
        CHECK(svc.handle("region.set", json::Object{{"region", "FR"}}).has_value());
        CHECK(svc.handle("radio.set", json::Object{{"on", true}}).has_value() && svc.handle("data.set", json::Object{{"on", false}}).has_value());
        CHECK(st().flag("radio") && st().str("emergency_from") == "region");

        tel::ApnStore store(dir + "/apns.json");
        auto l = store.list(db, cm);
        CHECK(!l.edited && l.selected == "cmnet");
        auto saved = store.save(db, cm, tel::Apn{.name = "Home", .apn = "home.example", .types = {"default"}}, false);
        CHECK(!saved && saved.error() == "the APNs are locked: their directory's key is not in the kernel");
        CHECK(!store.select(db, cm, "cmnet") && !store.remove(db, cm, "cmwap") && !store.reset(cm));
        CHECK(std::filesystem::is_empty(dir));

        locked.open();
        CHECK(svc.handle("region.set", json::Object{{"region", "DE"}}).has_value());
        CHECK(st().str("emergency_from") == "last-network" && st().str("emergency_country") == "CN");
        CHECK(svc.handle("radio.set", json::Object{{"on", false}}).has_value());
        CHECK(store.remove(db, cm, "cmwap").has_value());
        l = store.list(db, cm);
        CHECK(l.edited && l.selected == "u1" && l.internet() && l.internet()->password == "pw");
        CHECK(std::ranges::none_of(l.apns, [](const tel::Apn& a) { return a.id == "cmwap"; }));
    }
    {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events());
        sim.set_card(false);
        svc.attach(&sim, &sim);
        auto st = *svc.handle("status", json::Object{});
        CHECK(!st.flag("radio", true) && !st.flag("data", true) && st.str("emergency_from") == "last-network" && st.str("emergency_country") == "CN");
        CHECK(tel::ApnStore(dir + "/apns.json").list(db, cm).selected == "u1");
    }
    std::filesystem::remove_all(dir);
}

// An emergency call goes out whatever is locked: with telephony/ and the
// SIM card's directory locked the radio is off (the switches kept are not
// known), 112 powers it up and connects, and the country's numbers count
// once the network says where the phone is; the calls are in the log in
// memory and nothing is written.
static void test_emergency_call_locked() {
    std::string dir = temp_dir(), state = dir + "/telephony", card = dir + "/sim-card";
    std::filesystem::create_directory(state);
    tel::statefile::fake_locked([&](const std::string& d) { return d == state || d == card; });
    tel::Loop loop;
    tel::Service svc(state, [](const json::Value&) {});
    tel::SimModem sim(loop, svc.events(), network(), card + "/sim-card.json");
    svc.attach(&sim, &sim);
    auto st = [&] { return *svc.handle("status", json::Object{}); };
    auto emergency_call = [&](const std::string& number) {
        auto r = svc.handle("dial", json::Object{{"number", number}});
        if (!r) return std::string("refused: " + r.error());
        loop.advance(2000ms);
        auto calls = std::get<json::Array>(*svc.handle("calls", json::Object{}));
        bool up = calls.size() == 1 && calls[0].str("state") == "active" && calls[0].flag("emergency");
        svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}});
        return std::string(up ? "connected" : "not connected");
    };
    CHECK(!st().flag("radio", true) && numbers_in(st(), "emergency_numbers") == (std::vector<std::string>{"112", "911"}));
    CHECK(emergency_call("112") == "connected");
    CHECK(st().str("emergency_country") == "CN" && emergency_call("120") == "connected");
    auto log = std::get<json::Array>(*svc.handle("log", json::Object{}));
    CHECK(log.size() == 2 && log[0].str("number") == "120" && log[1].str("number") == "112");
    CHECK(std::filesystem::is_empty(state) && (!std::filesystem::exists(card) || std::filesystem::is_empty(card)));
    tel::statefile::fake_locked({});
    std::filesystem::remove_all(dir);
}

// telephony/ not as datacrypt's list has it: encrypted with a key other
// than the device class's, one not in the kernel this boot (a stranger's,
// or the credential class's before the first unlock), its files there
// under names no plain text finds and any file made refused (ENOKEY).
// phone-datakeys says so and starts the service anyway (-phone-telephonyd
// in the list, 43-phone-partitions.md §11.3): emergency calls go out, the
// Shell's radio switch counts, the calls are kept in memory, nothing in
// the directory is touched, and so again after a restart.
static void test_emergency_call_directory_not_as_listed() {
    std::string dir = temp_dir(), state = dir + "/telephony", card = dir + "/sim-card";
    std::filesystem::create_directory(state);
    std::filesystem::create_directory(card);
    std::string sealed = state + "/AOkGlT7bH2Pz1Qx9vT3c4Q";
    std::ofstream(sealed) << "ciphertext";
    auto in_state = [state](const std::string& p) { return p == state || p.starts_with(state + "/"); };
    tel::statefile::fake_locked(in_state);
    tel::statefile::fake_write_error([in_state](const std::string& p) { return in_state(p) ? ENOKEY : 0; });
    for (int run = 0; run < 2; run++) {
        tel::Loop loop;
        tel::Service svc(state, [](const json::Value&) {});
        tel::SimModem sim(loop, svc.events(), network(), card + "/sim-card.json");
        svc.attach(&sim, &sim);
        auto st = [&] { return *svc.handle("status", json::Object{}); };
        CHECK(!st().flag("radio", true) && std::ranges::contains(numbers_in(st(), "emergency_numbers"), "112"));
        auto r = svc.handle("dial", json::Object{{"number", "112"}});
        CHECK(r.has_value());
        if (!r) break;
        loop.advance(2000ms);
        auto calls = std::get<json::Array>(*svc.handle("calls", json::Object{}));
        CHECK(calls.size() == 1 && calls[0].str("state") == "active" && calls[0].flag("emergency"));
        CHECK(svc.handle("hangup", json::Object{{"call_id", r->str("call_id")}}).has_value());
        CHECK(svc.handle("radio.set", json::Object{{"on", true}}).has_value() && st().flag("radio"));
        auto log = std::get<json::Array>(*svc.handle("log", json::Object{}));
        CHECK(log.size() == 1 && log[0].str("number") == "112");
    }
    std::vector<std::string> left;
    for (const auto& e : std::filesystem::directory_iterator(state)) left.push_back(e.path().string());
    std::stringstream kept;
    kept << std::ifstream(sealed).rdbuf();
    CHECK(left == std::vector<std::string>{sealed} && kept.str() == "ciphertext");
    tel::statefile::fake_write_error({});
    tel::statefile::fake_locked({});
    std::filesystem::remove_all(dir);
}

// Numbers in the state files that no integer of theirs holds are damage,
// not converted (tools/cfuzz FuzzTelephonydState): a call log entry at
// 1e300 or NaN is left out, an imported entry's number past 2^53 counts
// for nothing, the user's APN ids start again at u1 before their count
// overflows, a NITZ offset past a day refuses the network's file. No file
// makes the service keep more than it would itself.
static void test_state_numbers_out_of_range() {
    std::string dir = temp_dir();
    auto entry = [](std::string_view at, std::string_view extra = "") {
        return std::format(R"({{"number":"10086","dir":"in","result":"missed","at":{},"duration":0{}}})", at, extra);
    };
    std::string log = entry("1e300") + "," + entry("nan") + "," + entry("1600000000", R"(,"id":"i9007199254740993","imported":true)") + "," +
                      entry("1600000001", R"(,"id":"i7","imported":true)");
    for (int i = 0; i < 250; i++) log += "," + entry(std::to_string(1700000000 - i));
    std::string pending;
    for (int i = 0; i < 1100; i++) pending += std::format(R"({}{{"key":"m{}"}})", i ? "," : "", i);
    std::ofstream(dir + "/telephony.json") << R"({"log":[)" << log << R"(],"pending":[)" << pending << "]}";
    {
        tel::Service svc(dir, [](const json::Value&) {});
        auto l = std::get<json::Array>(*svc.handle("log", json::Object{}));
        CHECK(l.size() == 200 && l[0].num("at") == 1600000000 && l[1].str("id") == "i7");
        auto p = std::get<json::Array>(*svc.handle("sms.pending", json::Object{}));
        CHECK(p.size() == 1000 && p[0].str("key") == "m100");
        auto ids = svc.handle("log.import", json::Object{{"entries", json::Array{json::Object{
                                                {"number", "10086"}, {"dir", "in"}, {"result", "missed"}, {"at", 1800000000}, {"duration", 0}}}}});
        CHECK(ids && json::dump(*ids) == R"({"ids":["i8"]})");
    }

    const auto& db = apn_db();
    const tel::SimId cm{"460", "00"};
    const tel::Apn office{.name = "Office", .apn = "corp.example", .types = {"default"}};
    std::ofstream(dir + "/apns.json") << R"({"carriers":{"46000":{"selected":"","next":2147483647}}})";
    CHECK(tel::ApnStore(dir + "/apns.json").save(db, cm, office, false) == "u1");
    std::ofstream(dir + "/apns.json") << R"({"carriers":{"46000":{"selected":"","next":1073741823}}})";
    {
        tel::ApnStore store(dir + "/apns.json");
        CHECK(store.save(db, cm, office, false) == "u1073741823");
        CHECK(store.save(db, cm, office, false) == "u1");
    }
    auto port = tel::Apn::from_json(*json::parse(R"({"name":"MMS","apn":"cmwap","types":["mms"],"mms_port":nan})"));
    CHECK(!port && port.error() == "mms_port: 0 to 65535");

    for (const char* bad : {R"({"nitz_offset":1e300})", R"({"nitz_offset":1441})", R"({"nitz_offset":0,"nitz_dst":-inf})"})
        CHECK(!tel::SimNetwork::parse(bad).has_value());
    auto zone = tel::SimNetwork::parse(R"({"nitz_offset":-720,"nitz_dst":60})");
    CHECK(zone && zone->nitz && zone->nitz->offset == -720 && zone->nitz->dst == 60);
    std::filesystem::remove_all(dir);
}

// An apns.json with more than kMaxApns APNs for a SIM (an older
// telephonyd's, one written by hand) is read back whole: the internet APN
// in use, the 40th, stays in use. Adding is refused until deletes bring
// the list under the limit; changes go all along.
static void test_apn_overfull() {
    const auto& db = apn_db();
    const tel::SimId cm{"460", "00"};
    std::string dir = temp_dir(), path = dir + "/apns.json";
    json::Array apns;
    for (int i = 1; i <= 40; i++)
        apns.push_back(json::Object{{"id", std::format("u{}", i)}, {"name", std::format("N{}", i)}, {"apn", std::format("n{}", i)}, {"types", json::Array{"default"}}, {"edited", true}});
    std::ofstream(path) << json::dump(json::Object{{"carriers", json::Object{{"46000", json::Object{{"selected", "u40"}, {"next", 41}, {"apns", std::move(apns)}}}}}});
    tel::ApnStore store(path);
    auto l = store.list(db, cm);
    CHECK(l.apns.size() == 40 && l.edited && l.selected == "u40" && l.internet() && l.internet()->apn == "n40" && l.plan().internet.apn == "n40");
    auto add = [&] {
        auto id = store.save(db, cm, tel::Apn{.name = "New", .apn = "new", .types = {"default"}}, false);
        return id ? *id : id.error();
    };
    CHECK(add() == tel::refused::kFull);
    CHECK(store.save(db, cm, tel::Apn{.id = "u40", .name = "N40", .apn = "n40.new", .types = {"default"}}, false).has_value());
    for (int i = 1; i <= 8; i++) CHECK(store.remove(db, cm, std::format("u{}", i)).has_value());
    CHECK(store.list(db, cm).apns.size() == tel::kMaxApns && add() == tel::refused::kFull);
    CHECK(store.remove(db, cm, "u9").has_value() && add() == "u41");
    l = tel::ApnStore(path).list(db, cm);
    CHECK(l.apns.size() == tel::kMaxApns && l.selected == "u40" && l.internet()->apn == "n40.new");
    std::filesystem::remove_all(dir);
}

// The service gives the modem the SIM's APN; the status shows it with the
// link's addressing for its IP type; Settings' apn.* change it.
static void test_apn_service() {
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {}, apn_db());
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto st = [&] { return *svc.handle("status", json::Object{}); };
    auto s = st();
    CHECK(s.str("data_state") == "connected" && s.str("data_apn") == "cmnet" && s.str("sim_mnc") == "00" && s.str("roaming").empty());
    const json::Value* ip = s.find("data_ip");
    CHECK(ip && ip->str("iface") == tel::kSimDataIface && ip->num("mtu") == 1400);
    if (ip) {
        CHECK(ip->find("ipv4") && ip->find("ipv4")->str("address") == "100.80.12.34" && ip->find("ipv4")->num("prefix") == 30);
        CHECK(ip->find("ipv4")->str("gateway") == "100.80.12.33" && ip->find("ipv4")->str("method") == "static");
        CHECK(ip->find("ipv6") && ip->find("ipv6")->num("prefix") == 64);
    }

    auto list = svc.handle("apn.list", json::Object{});
    CHECK(list && list->str("carrier") == "\u4e2d\u56fd\u79fb\u52a8" && list->str("selected") == "cmnet" && list->str("mcc") == "460" && list->str("mnc") == "00");
    CHECK(list && std::get<json::Array>(*list->find("apns")).size() == 3 && !std::get<json::Array>(*list->find("apns"))[0].find("password"));
    auto mms = svc.handle("apn.mms", json::Object{});
    CHECK(mms && mms->str("apn") == "cmwap" && mms->str("mmsc") == "http://mmsc.monternet.com" && mms->num("mms_port") == 80 && !mms->find("password"));

    json::Object cmnet{{"id", "cmnet"}, {"name", "CMNET"}, {"apn", "cmnet.test"}, {"types", json::Array{"default"}}, {"ip_type", "ipv4"}};
    auto saved = svc.handle("apn.set", json::Object{{"op", "save"}, {"apn", cmnet}});
    CHECK(saved && saved->flag("edited") && saved->str("selected") == "cmnet");
    s = st();
    CHECK(s.str("data_apn") == "cmnet.test" && s.find("data_ip") && !s.find("data_ip")->find("ipv6"));
    CHECK(svc.handle("apn.set", json::Object{{"op", "reset"}}).has_value() && st().str("data_apn") == "cmnet");
    CHECK(!svc.handle("apn.set", json::Object{{"op", "save"}}) && !svc.handle("apn.set", json::Object{{"op", "rename"}}));
    CHECK(!svc.handle("apn.set", json::Object{{"op", "select"}, {"id", "ims"}}));

    // Another SIM: a virtual operator's.
    CHECK(svc.handle("sim.network", json::Object{{"sim_mcc", "460"}, {"net_mcc", "460"}, {"sim_mnc", "01"}, {"spn", "China Telecom"}}).has_value());
    CHECK(st().str("data_apn") == "ctnet" && svc.handle("apn.list", json::Object{})->str("spn") == "China Telecom");
    CHECK(svc.handle("sim.network", json::Object{{"sim_mcc", "460"}, {"net_mcc", "460"}, {"sim_mnc", "00"}, {"spn", ""}}).has_value());
    CHECK(st().str("data_apn") == "cmnet");
    // A SIM the database lacks: the network's default APN.
    CHECK(svc.handle("sim.network", json::Object{{"sim_mcc", "334"}, {"net_mcc", "334"}}).has_value());
    s = st();
    CHECK(s.str("data_apn").empty() && s.str("data_state") == "connected" && svc.handle("apn.list", json::Object{})->str("carrier").empty());
    CHECK(!svc.handle("apn.mms", json::Object{}));
    CHECK(!svc.handle("sim.network", json::Object{{"sim_mcc", "460"}, {"sim_mnc", "1"}}));
    // Locked, the SIM's APNs are unknown.
    sim.lock("1234");
    CHECK(std::get<json::Array>(*svc.handle("apn.list", json::Object{})->find("apns")).empty());
    CHECK(!svc.handle("apn.set", json::Object{{"op", "reset"}}));
}

// What the modem gets of the SIM's APNs: the internet APN, the attach APN
// (ia), the MMS APN when it is an access point of its own, the IMS ones.
static void test_apn_plan() {
    tel::ApnStore store;
    auto cmcc = store.list(apn_db(), tel::SimId{"460", "00", "", ""}).plan();
    CHECK(cmcc.internet.id == "cmnet" && cmcc.attach && cmcc.attach->id == "cmnet");
    CHECK(cmcc.mms && cmcc.mms->apn == "cmwap" && cmcc.ims == std::vector<std::string>{"ims"});
    tel::Apn internet{.id = "net", .name = "Net", .apn = "Internet", .types = {"default", "supl"}};
    tel::Apn attach{.id = "lte", .name = "LTE", .apn = "lte.attach", .types = {"ia"}, .ip_type = "ipv6"};
    tel::Apn mms{.id = "mms", .name = "MMS", .apn = "internet", .types = {"mms"}, .mmsc = "http://mmsc.example"};
    tel::Apn ims{.id = "ims", .name = "IMS", .apn = "IMS.Example", .types = {"ims"}};
    tel::Apn sos{.id = "sos", .name = "SOS", .apn = "sos", .types = {"emergency"}};
    tel::ApnList l{.apns = {internet, attach, mms, ims, sos}, .selected = "net"};
    auto p = l.plan();
    // The MMS APN by another case is the same access point: MMS goes over
    // the data link.
    CHECK(p.internet.id == "net" && p.attach && p.attach->id == "lte" && !p.mms);
    CHECK(p.ims == (std::vector<std::string>{"ims.example", "sos"}));
    l.apns[2].apn = "mms.example";
    CHECK(l.plan().mms && l.plan().mms->id == "mms");
    // An MMS APN without an MMSC is none phone-smsd can use.
    l.apns[2].mmsc.clear();
    CHECK(!l.plan().mms);
    // The selected internet APN is the attach one when it is of type ia;
    // no ia APN leaves the modem's own.
    l.apns[0].types.push_back("ia");
    CHECK(l.plan().attach && l.plan().attach->id == "net");
    l.apns[0].types.pop_back();
    l.apns.erase(l.apns.begin() + 1);
    CHECK(!l.plan().attach);
    // The network's default APN (no carrier): nothing more.
    auto none = tel::ApnList{}.plan();
    CHECK(none.internet.apn.empty() && !none.attach && !none.mms && none.ims.empty());
}

// An APN may name another IP type for roaming (roaming_ip_type, Android's
// roaming_protocol): read from the database, checked as ip_type is, kept
// in the user's file (an older file without it reads as before), and the
// simulated modem's link follows it on either kind of roaming, also back
// in reach after a loss while roaming. The database's carriers have none
// (AOSP's list gives each of their APNs the same protocol roaming): a
// table of its own here.
static void test_apn_roaming_ip_type() {
    const tel::SimId carriers[] = {{"460", "00"}, {"460", "01"}, {"460", "01", "China Telecom"}, {"460", "03"}, {"460", "15"}};
    for (const auto& id : carriers)
        for (const auto& a : tel::ApnStore().list(apn_db(), id).apns) CHECK(!a.to_json().find("roaming_ip_type"));
    auto db = tel::ApnDb::parse(R"({"carriers":[{"name":"Roamer","mcc":"460","mnc":["00"],"apns":[
        {"id":"net","name":"Net","apn":"net.example","types":["default","ia"],"ip_type":"ipv4v6","roaming_ip_type":"ipv4"},
        {"id":"mms","name":"MMS","apn":"mms.example","types":["mms"],"roaming_ip_type":"ipv6","mmsc":"http://mmsc.example"},
        {"id":"same","name":"Same","apn":"same.example","types":["default"],"roaming_ip_type":""}]}]})");
    CHECK(db.has_value());
    if (!db) return;
    const tel::SimId sim{"460", "00"};
    auto l = tel::ApnStore().list(*db, sim);
    CHECK(l.apns.size() == 3 && l.apns[0].to_json().str("roaming_ip_type") == "ipv4" && l.apns[1].to_json().str("roaming_ip_type") == "ipv6");
    CHECK(l.apns[1].ip_type == "ipv4v6" && !l.apns[2].to_json().find("roaming_ip_type") && l.to_json().find("apns"));

    auto why = [](std::string_view text) {
        auto a = tel::Apn::from_json(*json::parse(text));
        return a ? std::string("done") : a.error();
    };
    CHECK(why(R"({"name":"A","apn":"a","types":["default"],"roaming_ip_type":"ipv4v6"})") == "done");
    for (const char* bad : {"\"ip\"", "\"IPV4\"", "\"ipv4v6v4\"", "\"ipv4v6v4v6\""})
        CHECK(why(std::format(R"({{"name":"A","apn":"a","types":["default"],"roaming_ip_type":{}}})", bad)) == "roaming_ip_type: ipv4, ipv6 or ipv4v6");
    CHECK(why(R"({"name":"A","apn":"a","types":["default"],"roaming_ip_type":4})") == "roaming_ip_type: not a string");
    CHECK(!tel::ApnDb::parse(R"({"carriers":[{"name":"X","mcc":"001","mnc":["01"],"apns":[{"id":"a","name":"A","apn":"a","types":["default"],"roaming_ip_type":"ip"}]}]})"));

    // The user's file: kept across a restart, gone again once it is the same
    // as at home; an older telephonyd's file reads as it did.
    std::string dir = temp_dir(), path = dir + "/apns.json";
    auto file = [&] {
        std::ifstream in(path);
        std::stringstream ss;
        ss << in.rdbuf();
        return ss.str();
    };
    auto apn = [](std::string_view text) { return *tel::Apn::from_json(*json::parse(text)); };
    CHECK(tel::ApnStore(path).save(apn_db(), sim, apn(R"({"id":"cmnet","name":"CMNET","apn":"cmnet","types":["default","ia"],"roaming_ip_type":"ipv4"})"), false));
    CHECK(file().contains("\"roaming_ip_type\""));
    {
        tel::ApnStore store(path);
        auto own = store.list(apn_db(), sim);
        CHECK(own.edited && own.internet() && own.internet()->to_json().str("roaming_ip_type") == "ipv4" && own.internet()->ip_type == "ipv4v6");
        CHECK(store.save(apn_db(), sim, apn(R"({"id":"cmnet","name":"CMNET","apn":"cmnet","types":["default","ia"]})"), false));
    }
    CHECK(!file().contains("roaming_ip_type") && !tel::ApnStore(path).list(apn_db(), sim).internet()->to_json().find("roaming_ip_type"));
    std::ofstream(path) << R"({"carriers":{"46000":{"selected":"cmnet","next":1,"apns":[)"
                           R"({"id":"cmnet","name":"CMNET","apn":"cmnet","types":["default"],"ip_type":"ipv4","auth":"none","user":"","password":"","edited":true}]}}})";
    auto old = tel::ApnStore(path).list(apn_db(), sim);
    CHECK(old.edited && old.apns.size() == 1 && old.internet() && old.internet()->ip_type == "ipv4" && !old.internet()->to_json().find("roaming_ip_type"));
    std::filesystem::remove_all(dir);

    // The simulated modem: IPv4 alone roaming, national or international,
    // both again at home; apn.list says it.
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); }, *db);
    tel::SimModem modem(loop, svc.events(), network());
    svc.attach(&modem, &modem);
    auto st = [&] { return *svc.handle("status", json::Object{}); };
    auto families = [](const json::Value& s) {
        const json::Value* ip = s.find("data_ip");
        return ip ? std::string(ip->find("ipv4") ? "4" : "") + (ip->find("ipv6") ? "6" : "") : std::string("-");
    };
    auto listed = svc.handle("apn.list", json::Object{});
    CHECK(listed && std::get<json::Array>(*listed->find("apns"))[0].str("roaming_ip_type") == "ipv4");
    CHECK(svc.handle("roaming.set", json::Object{{"on", true}}).has_value());
    CHECK(st().str("data_apn") == "net.example" && families(st()) == "46");
    CHECK(svc.handle("sim.roam", json::Object{{"net_mcc", "310"}, {"net_mnc", "260"}}).has_value());
    CHECK(st().str("roaming") == "international" && families(st()) == "4");
    CHECK(svc.handle("sim.roam", json::Object{{"net_mcc", "460"}, {"net_mnc", "01"}}).has_value());
    CHECK(st().str("roaming") == "national" && families(st()) == "4");
    CHECK(svc.handle("sim.roam", json::Object{}).has_value());
    CHECK(st().str("roaming").empty() && families(st()) == "46");
    // Out of reach while roaming, the link keeps the roaming IP type: no
    // status on the way back says IPv6.
    CHECK(svc.handle("sim.roam", json::Object{{"net_mcc", "310"}, {"net_mnc", "260"}}).has_value() && families(st()) == "4");
    size_t mark = events.size();
    CHECK(svc.handle("sim.coverage", json::Object{{"on", false}}).has_value() && !st().flag("registered"));
    CHECK(svc.handle("sim.coverage", json::Object{{"on", true}}).has_value() && st().str("roaming") == "international" && families(st()) == "4");
    for (size_t i = mark; i < events.size(); i++)
        if (const json::Value* s = events[i].find("status")) CHECK(families(*s) != "46");
    // Settings' change: the same type both ways, the link as at home.
    json::Object same{{"id", "net"}, {"name", "Net"}, {"apn", "net.example"}, {"types", json::Array{"default", "ia"}}, {"roaming_ip_type", "ipv4v6"}};
    CHECK(svc.handle("apn.set", json::Object{{"op", "save"}, {"apn", same}}).has_value() && families(st()) == "46");
    CHECK(svc.handle("sim.roam", json::Object{}).has_value() && families(st()) == "46");
}

// The plan asks for the IP type where the phone registered: the roaming
// one on either kind of roaming (as Android), for the internet and MMS
// APNs; the attach APN as listed. Another roaming IP type is another
// link, "" being ip_type's; a bearer up with it is the plan's link.
static void test_apn_plan_roaming() {
    tel::Apn net{.id = "net", .name = "Net", .apn = "net.example", .types = {"default", "ia"}, .roaming_ip_type = "ipv4"};
    tel::Apn mms{.id = "mms", .name = "MMS", .apn = "mms.example", .types = {"mms"}, .ip_type = "ipv4", .roaming_ip_type = "ipv6", .mmsc = "http://mmsc.example"};
    tel::ApnList l{.apns = {net, mms}, .selected = "net"};
    auto at = [&](std::string_view roaming) {
        auto p = l.plan(roaming);
        return p.internet.ip_type + " " + (p.mms ? p.mms->ip_type : "-");
    };
    CHECK(at("") == "ipv4v6 ipv4" && at("national") == "ipv4 ipv6" && at("international") == "ipv4 ipv6");
    auto home = l.plan(), abroad = l.plan("international");
    CHECK(home.internet.roaming_ip_type.empty() && abroad.internet.roaming_ip_type.empty() && abroad.mms->roaming_ip_type.empty());
    CHECK(!(home == abroad) && !home.internet.same_link(abroad.internet) && home.internet.apn == abroad.internet.apn);
    CHECK(abroad.attach && *abroad.attach == net && abroad.attach->ip_type == "ipv4v6" && home.attach == abroad.attach);
    CHECK(net.ip_type_on("") == "ipv4v6" && net.ip_type_on("national") == "ipv4" && net.ip_type_on("international") == "ipv4" && mms.ip_type_on("") == "ipv4");
    using tel::mm::Dict;
    Dict v4{{"apn", std::string("net.example")}, {"ip-type", 1LL}, {"apn-type", 2LL}};
    CHECK(tel::mm::bearer_matches(v4, abroad.internet) && !tel::mm::bearer_matches(v4, home.internet));
    // Without another type roaming, the plan is the same wherever the phone is.
    l.apns[0].roaming_ip_type.clear();
    l.apns[1].roaming_ip_type = "ipv4";
    CHECK(l.plan() == l.plan("international") && l.plan("national") == l.plan());
    tel::Apn same = net, none = net;
    same.roaming_ip_type = "ipv4v6";
    none.roaming_ip_type.clear();
    CHECK(!net.same_link(same) && !(net == same) && same.same_link(none) && !(same == none));
    CHECK(net.to_json().str("roaming_ip_type") == "ipv4" && !none.to_json().find("roaming_ip_type"));
}

// The bearers others bring up: 81voltd's IMS bearer has an APN and an IP
// type but no apn-type; the LTE attach's is BearerType default-attach.
static void test_bearer_roles() {
    using tel::mm::BearerRole;
    using tel::mm::Dict;
    auto plan = tel::ApnStore().list(apn_db(), tel::SimId{"460", "00", "", ""}).plan();
    auto role = [&](Dict props, long long type = 1) { return tel::mm::bearer_role(props, type, plan); };
    CHECK(role(Dict{{"apn", std::string("ims")}, {"ip-type", 1LL}, {"profile-id", 2LL}}) == BearerRole::Ims);
    CHECK(role(Dict{{"apn", std::string("IMS")}}) == BearerRole::Ims && role(Dict{{"apn", std::string("sos")}}) == BearerRole::Ims);
    CHECK(role(Dict{{"apn", std::string("cmnet")}, {"apn-type", 4LL}}) == BearerRole::Ims);
    CHECK(role(Dict{{"apn", std::string("cmnet")}, {"apn-type", 64LL}}) == BearerRole::Ims);
    CHECK(role(Dict{{"apn", std::string("ims")}, {"apn-type", 6LL}}) == BearerRole::Ims);
    CHECK(role(Dict{{"apn", std::string("cmnet")}, {"apn-type", 2LL}}) == BearerRole::Data);
    CHECK(role(Dict{{"apn", std::string("cmnet")}}) == BearerRole::Data && role(Dict{}) == BearerRole::Data);
    CHECK(role(Dict{{"apn", std::string("cmnet.mnc000.mcc460.gprs")}}) == BearerRole::Data);
    // A bearer with another APN and no type is the data link going (another
    // APN chosen), as before.
    CHECK(role(Dict{{"apn", std::string("cmnet.test")}}) == BearerRole::Data);
    CHECK(role(Dict{{"apn", std::string("cmwap")}}) == BearerRole::Mms && role(Dict{{"apn", std::string("x")}, {"apn-type", 8LL}}) == BearerRole::Mms);
    CHECK(role(Dict{{"apn", std::string("cmnet")}, {"apn-type", 1LL}}) == BearerRole::Other);
    CHECK(role(Dict{{"apn", std::string("cmnet")}}, tel::mm::BearerDefaultAttach) == BearerRole::Attach);
    // A profile the modem chose, with no APN or an unknown one: left alone;
    // with the internet APN it is the data link.
    CHECK(role(Dict{{"apn", std::string("")}, {"ip-type", 2LL}, {"profile-id", 3LL}}) == BearerRole::Other);
    CHECK(role(Dict{{"apn", std::string("ims.carrier")}, {"profile-id", 3LL}}) == BearerRole::Other);
    CHECK(role(Dict{{"apn", std::string("cmnet")}, {"profile-id", 1LL}}) == BearerRole::Data);
    // Without the carrier's APNs the well-known names still tell.
    CHECK(tel::mm::bearer_role(Dict{{"apn", std::string("ims")}}, 0, tel::ApnPlan{}) == BearerRole::Ims);
    CHECK(tel::mm::bearer_role(Dict{{"apn", std::string("cmwap")}}, 0, tel::ApnPlan{}) == BearerRole::Data);
    // An internet APN named like an IMS one stays the data link.
    tel::ApnPlan odd{.internet = tel::Apn{.apn = "ims"}};
    CHECK(tel::mm::bearer_role(Dict{{"apn", std::string("ims")}}, 0, odd) == BearerRole::Data);

    CHECK(tel::mm::apn_named("cmnet", "CMNET") && tel::mm::apn_named("cmnet", "cmnet.MNC000.MCC460.GPRS"));
    CHECK(!tel::mm::apn_named("cmnet", "cmnet2") && !tel::mm::apn_named("cmnet", "") && tel::mm::apn_named("", ""));
    const tel::Apn& ia = *plan.attach;
    CHECK(!tel::mm::eps_matches(Dict{}, ia) && !tel::mm::eps_matches(Dict{{"apn", std::string("")}, {"ip-type", 4LL}}, ia));
    CHECK(tel::mm::eps_matches(Dict{{"apn", std::string("cmnet")}, {"ip-type", 4LL}}, ia) && tel::mm::eps_matches(Dict{{"apn", std::string("CMNET")}}, ia));
    CHECK(!tel::mm::eps_matches(Dict{{"apn", std::string("cmnet")}, {"ip-type", 1LL}}, ia));
    CHECK(!tel::mm::eps_matches(Dict{{"apn", std::string("cmnet")}, {"allowed-auth", 4LL}, {"user", std::string("u")}}, ia));
    tel::Apn chap = ia;
    chap.auth = "chap", chap.user = "u", chap.password = "p";
    CHECK(tel::mm::eps_matches(Dict{{"apn", std::string("cmnet")}, {"allowed-auth", 4LL}, {"user", std::string("u")}}, chap));
    CHECK(!tel::mm::eps_matches(Dict{{"apn", std::string("cmnet")}}, chap));
}

// mms.connect on the simulated baseband: MMS goes over its data link.
static void test_mms_connect() {
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {}, apn_db());
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto r = svc.handle("mms.connect", json::Object{});
    CHECK(r && r->flag("shared") && !r->find("iface"));
    CHECK(svc.handle("mms.disconnect", json::Object{}).has_value());
    CHECK(!svc.handle("status", json::Object{})->find("mms_link"));
}

// Data roaming (off by default, kept across restarts): no data link on
// another country's network until it is on; national roaming has a switch
// of its own, on by default. roaming_kind's and roaming_allowed's rules.
static void test_data_roaming() {
    CHECK(tel::roaming_kind(false, "460", "262").empty() && tel::roaming_kind(true, "460", "262") == "international");
    CHECK(tel::roaming_kind(true, "460", "460") == "national" && tel::roaming_kind(true, "460", "") == "international");
    CHECK(tel::roaming_kind(true, "460", "454") == "international" && tel::roaming_kind(true, "310", "311") == "national");
    CHECK(tel::same_country("404", "405") && tel::same_country("234", "235") && !tel::same_country("440", "450") && !tel::same_country("", ""));
    CHECK(tel::roaming_allowed("", false, false) && tel::roaming_allowed("national", false, true) && !tel::roaming_allowed("national", true, false));
    CHECK(!tel::roaming_allowed("international", false, true) && tel::roaming_allowed("international", true, false));
    std::string dir = temp_dir();
    {
        tel::Loop loop;
        std::vector<json::Value> events;
        tel::Service svc(dir, [&](const json::Value& ev) { events.push_back(ev); }, apn_db());
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        auto st = [&] { return *svc.handle("status", json::Object{}); };
        CHECK(!st().flag("data_roaming", true) && st().str("data_state") == "connected");
        CHECK(svc.handle("sim.roam", json::Object{{"net_mcc", "262"}, {"net_mnc", "02"}, {"operator", "Vodafone.de"}}).has_value());
        auto s = st();
        CHECK(s.str("roaming") == "international" && s.str("operator") == "Vodafone.de" && s.str("net_mcc") == "262" && s.str("net_mnc") == "02");
        CHECK(s.str("data_state") == "roaming" && !s.find("data_ip") && s.flag("registered"));
        CHECK(!events.empty() && events.back().find("status")->str("data_state") == "roaming");
        CHECK(svc.handle("roaming.set", json::Object{{"on", true}}).has_value());
        CHECK(st().str("data_state") == "connected" && st().flag("data_roaming") && st().find("data_ip"));
        CHECK(svc.handle("roaming.set", json::Object{{"on", false}}).has_value() && st().str("data_state") == "roaming");
        CHECK(svc.handle("sim.roam", json::Object{{"net_mcc", "460"}, {"net_mnc", "01"}}).has_value());
        s = st();
        CHECK(s.str("roaming") == "national" && s.str("data_state") == "connected" && s.str("operator") == "46001" && s.flag("national_roaming"));
        // National roaming off: no link on another network of the SIM's
        // country, whatever data roaming says; roaming.set without it
        // keeps it.
        CHECK(svc.handle("roaming.set", json::Object{{"on", true}, {"national", false}}).has_value());
        s = st();
        CHECK(s.str("data_state") == "roaming" && !s.find("data_ip") && !s.flag("national_roaming", true) && s.flag("data_roaming"));
        CHECK(svc.handle("roaming.set", json::Object{{"on", false}}).has_value() && st().str("data_state") == "roaming");
        CHECK(svc.handle("sim.roam", json::Object{{"net_mcc", "262"}, {"net_mnc", "02"}}).has_value() && st().str("data_state") == "roaming");
        CHECK(svc.handle("roaming.set", json::Object{{"on", true}}).has_value() && st().str("data_state") == "connected");
        CHECK(svc.handle("sim.roam", json::Object{}).has_value());
        s = st();
        CHECK(s.str("roaming").empty() && s.str("operator") == network().op && s.str("net_mnc") == "00" && s.str("data_state") == "connected");
        CHECK(!svc.handle("sim.roam", json::Object{{"net_mcc", "262"}}) && !svc.handle("sim.roam", json::Object{{"net_mcc", "26"}, {"net_mnc", "02"}}));
    }
    {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {}, apn_db());
        tel::SimModem sim(loop, svc.events(), network());
        svc.attach(&sim, &sim);
        auto s = *svc.handle("status", json::Object{});
        CHECK(s.flag("data_roaming") && !s.flag("national_roaming", true));
        CHECK(svc.handle("sim.roam", json::Object{{"net_mcc", "460"}, {"net_mnc", "01"}}).has_value());
        CHECK(svc.handle("status", json::Object{})->str("data_state") == "roaming");
        CHECK(svc.handle("roaming.set", json::Object{{"on", false}, {"national", true}}).has_value());
        CHECK(svc.handle("status", json::Object{})->str("data_state") == "connected");
    }
    std::filesystem::remove_all(dir);
}

// The built-in backends by the names boards give (tools/sku.py MODEMS):
// each reports its own name as Status.backend; an unknown name is none.
// What ModemManager's modem state and registration refuse but emergency
// calls, in the simulated modem's words; a failed call's cause. The status
// says registered (on_network) exactly where nothing is refused: registered
// in Modem3gpp with the modem's state not there yet is neither, nor is a
// modem leaving the network (an Enable(false) not answered yet).
static void test_modemmanager_refusals() {
    using tel::mm::off_network, tel::mm::on_network;
    constexpr std::int64_t enabled = 6, searching = 7, registered = 8, connected = 11;
    CHECK(off_network(registered, 1).empty() && off_network(connected, 5).empty() && off_network(registered, 6).empty());
    CHECK(off_network(searching, 2) == tel::kNoNetwork && off_network(enabled, 0) == tel::kNoNetwork);
    CHECK(off_network(enabled, 4) == tel::kNoNetwork && off_network(tel::mm::ModemDisabled, 0) == tel::kNoNetwork);
    CHECK(off_network(enabled, 1) == tel::kNoNetwork);
    CHECK(off_network(enabled, 3) == tel::kEmergencyOnly && off_network(enabled, 8) == tel::kEmergencyOnly);
    CHECK(on_network(registered, 1) && on_network(connected, 5) && on_network(registered, 10));
    CHECK(!on_network(tel::mm::ModemEnabling, 1) && !on_network(enabled, 1) && !on_network(searching, 5) && !on_network(registered, 2));
    CHECK(!on_network(registered, 1, true) && !on_network(connected, 5, true));
    CHECK(off_network(connected, 1, true) == tel::kNoNetwork && off_network(enabled, 3, true) == tel::kEmergencyOnly);
    for (bool leaving : {false, true})
        for (std::int64_t state = -1; state <= 11; ++state)
            for (std::int64_t reg = 0; reg <= 11; ++reg)
                CHECK(on_network(state, reg, leaving) == off_network(state, reg, leaving).empty());
    tel::Call failed{.id = "c1", .state = "ended", .reason = "failed", .error = "no network within reach", .cause = tel::kCauseNoNetwork};
    CHECK(failed.to_json().str("cause") == "no-network");
    failed.cause.clear();
    CHECK(!failed.to_json().find("cause"));
}

// The radio access technologies a board's sku.json lets the modem use
// (tools/sku.py's modem_modes) as ModemManager's MMModemMode bits: none
// without them or without a description, each wrong one refused with why;
// and the journal's words for them.
static void test_board_modes() {
    using tel::mm::Modes, tel::mm::board_modes, tel::mm::modes_text, tel::mm::Mode2g, tel::mm::Mode3g, tel::mm::Mode4g,
        tel::mm::Mode5g;
    auto modes = [](std::string_view text) { return board_modes(*json::parse(text)); };
    auto lte = modes(R"({"modem": "modemmanager", "modem_modes": {"allowed": ["3g", "4g"], "preferred": "4g"}})");
    Modes lte_first{.allowed = Mode3g | Mode4g, .preferred = Mode4g};
    CHECK(lte && *lte == lte_first);
    auto all = modes(R"({"modem_modes": {"allowed": ["5g", "2g", "4g", "3g"]}})");
    CHECK(all && *all == Modes{.allowed = Mode2g | Mode3g | Mode4g | Mode5g});
    auto none = modes(R"({"modem": "modemmanager"})");
    CHECK(none && !*none);
    CHECK(board_modes(json::Value{}) && !*board_modes(json::Value{}));
    auto refused = [&](std::string_view text, std::string_view why) {
        auto m = modes(text);
        return !m && m.error() == why;
    };
    std::string_view list = "modem_modes: allowed is not a list of 2g, 3g, 4g, 5g";
    CHECK(refused(R"({"modem_modes": "4g"})", list) && refused(R"({"modem_modes": {}})", list));
    CHECK(refused(R"({"modem_modes": {"allowed": "4g"}})", list) && refused(R"({"modem_modes": {"allowed": []}})", list));
    CHECK(refused(R"({"modem_modes": {"allowed": ["lte"]}})", R"(modem_modes: allowed "lte" is not one of 2g, 3g, 4g, 5g, once)"));
    CHECK(refused(R"({"modem_modes": {"allowed": ["4g", 4]}})", "modem_modes: allowed 4 is not one of 2g, 3g, 4g, 5g, once"));
    CHECK(refused(R"({"modem_modes": {"allowed": ["4g", "4g"]}})", R"(modem_modes: allowed "4g" is not one of 2g, 3g, 4g, 5g, once)"));
    CHECK(refused(R"({"modem_modes": {"allowed": ["3g", "4g"], "preferred": "5g"}})",
                  R"(modem_modes: preferred "5g" is not one of two or more allowed)"));
    CHECK(refused(R"({"modem_modes": {"allowed": ["4g"], "preferred": "4g"}})", R"(modem_modes: preferred "4g" is not one of two or more allowed)"));
    CHECK(refused(R"({"modem_modes": {"allowed": ["3g", "4g"], "preferred": null}})", "modem_modes: preferred null is not one of two or more allowed"));
    CHECK(modes_text(*lte.value()) == "3G 4G, 4G preferred");
    CHECK(modes_text({.allowed = Mode2g | Mode3g | Mode4g}) == "2G 3G 4G");
    CHECK(modes_text({.allowed = tel::mm::ModeAny}) == "any" && modes_text({}) == "none");
    CHECK(modes_text({.allowed = tel::mm::ModeCs | Mode2g, .preferred = Mode2g}) == "CS 2G, 2G preferred");
}

// The radio HAL's Parcel (aidl_parcel.hpp) as libbinder_ndk writes it:
// known bytes, a newer version's appended fields skipped and an older
// one's missing fields left as their defaults, and what cannot be a
// parcel failing the reader for good.
static void test_aidl_parcel() {
    tel::aidl::Writer info;
    size_t at = info.begin();
    info.i32(0), info.i32(7), info.i32(0);
    info.end(at);
    CHECK(tel::to_hex(info.data()) == "0100000010000000000000000700000000000000");
    tel::aidl::Writer w;
    w.str("ab"), w.str(""), w.str("\xe4\xb8\xad"), w.str("\xf0\x9f\x98\x80"), w.str("a\xffz"), w.i64(-2), w.boolean(true);
    CHECK(tel::to_hex(w.data()) ==
          "020000006100620000000000"
          "0000000000000000"
          "010000002d4e0000"
          "020000003dd800de00000000"
          "030000006100fdff7a000000"
          "feffffffffffffff"
          "01000000");
    tel::aidl::Reader r(w.data());
    CHECK(r.str() == "ab" && r.str().empty() && r.str() == "\xe4\xb8\xad" && r.str() == "\xf0\x9f\x98\x80");
    CHECK(r.str() == "a\xef\xbf\xbdz" && r.i64() == -2 && r.boolean() && r.finished());
    auto bytes = [](std::string_view hex) { return *tel::from_hex(hex, 256); };
    std::string null_str = bytes("ffffffff"), lone = bytes("0100000000d80000");
    tel::aidl::Reader nr(null_str), lr(lone);
    CHECK(nr.str().empty() && nr.finished() && lr.str() == "\xef\xbf\xbd" && lr.finished());
    tel::aidl::Reader nc(null_str);
    CHECK(nc.count(4) == 0 && nc.finished());

    tel::aidl::Writer newer;
    at = newer.begin();
    newer.i32(1), newer.i32(2), newer.str("appended");
    newer.end(at);
    newer.i32(42);
    tel::aidl::Reader nrd(newer.data());
    size_t end = nrd.begin();
    int a = nrd.more(end) ? nrd.i32() : -1, b = nrd.more(end) ? nrd.i32() : -1;
    nrd.done(end);
    CHECK(a == 1 && b == 2 && nrd.i32() == 42 && nrd.finished());
    tel::aidl::Writer older;
    at = older.begin();
    older.i32(5);
    older.end(at);
    tel::aidl::Reader ord(older.data());
    end = ord.begin();
    a = ord.more(end) ? ord.i32() : -1, b = ord.more(end) ? ord.i32() : -1;
    ord.done(end);
    CHECK(a == 5 && b == -1 && ord.finished());
    std::string both = older.data() + newer.data();
    tel::aidl::Reader skipped(both);
    skipped.skip();
    skipped.skip();
    CHECK(skipped.i32() == 42 && skipped.finished());

    auto fails = [&](std::string_view hex, const std::function<void(tel::aidl::Reader&)>& read) {
        std::string data = bytes(hex);
        tel::aidl::Reader rd(data);
        read(rd);
        bool failed = !rd.ok() && rd.i32() == 0 && rd.str().empty() && !rd.finished();
        if (!failed) std::println(stderr, "aidl: {} read", hex);
        return failed;
    };
    CHECK(fails("0100", [](auto& rd) { rd.i32(); }));
    CHECK(fails("00000000", [](auto& rd) { rd.begin(); }));
    CHECK(fails("0200000008000000", [](auto& rd) { rd.begin(); }));
    CHECK(fails("0100000002000000", [](auto& rd) { rd.begin(); }));
    CHECK(fails("0100000020000000aaaaaaaa", [](auto& rd) { rd.begin(); }));
    CHECK(fails("0100000008000000aaaaaaaabbbbbbbb", [](auto& rd) {
        size_t e = rd.begin();
        rd.i32(), rd.i32();
        rd.done(e);
    }));
    CHECK(fails("0100000061006100", [](auto& rd) { rd.str(); }));
    CHECK(fails("0500000061000000", [](auto& rd) { rd.str(); }));
    CHECK(fails("feffffff", [](auto& rd) { rd.str(); }));
    CHECK(fails("e8030000aaaaaaaa", [](auto& rd) { rd.count(4); }));
    CHECK(fails("feffffff", [](auto& rd) { rd.count(4); }));
}

// The radio HAL's values as telephonyd says them: the relay's header,
// technologies, bars by Android's default thresholds, errors, and why a
// call ended from its fail cause.
static void test_radio_values() {
    namespace r = tel::radio;
    CHECK(tel::to_hex(r::message(r::kCall, r::kVoice, 0x01020304, "ab")) == "01020000040302016162");
    CHECK(r::rat_name(14) == "4G" && r::rat_name(19) == "4G" && r::rat_name(20) == "5G" && r::rat_name(3) == "3G");
    CHECK(r::rat_name(15) == "3G" && r::rat_name(16) == "2G" && r::rat_name(2) == "2G" && r::rat_name(18).empty() && r::rat_name(0).empty());
    r::Signal s;
    CHECK(r::bars(s, "4G") == 0 && r::bars(s, "") == 0);
    auto lte = [&](int rsrp) {
        r::Signal x;
        x.lte_rsrp = rsrp;
        return r::bars(x, "4G");
    };
    CHECK(lte(98) == 4 && lte(99) == 3 && lte(108) == 3 && lte(118) == 2 && lte(128) == 1 && lte(129) == 0 && lte(141) == 0 && lte(-1) == 0);
    s.lte_rsrp = 100, s.nr_rsrp = 70;
    CHECK(r::bars(s, "5G") == 3 && r::bars(s, "4G") == 3);
    s.nr_rsrp = 60;
    CHECK(r::bars(s, "5G") == 4);
    s.nr_rsrp = 0x7FFFFFFF, s.lte_rsrp = 120;
    CHECK(r::bars(s, "5G") == 1);
    CHECK(r::bars(s, "2G") == 1);
    s = {};
    s.gsm = 12;
    CHECK(r::bars(s, "2G") == 4);
    s.gsm = 3;
    CHECK(r::bars(s, "2G") == 1);
    s.gsm = 2;
    CHECK(r::bars(s, "2G") == 0);
    s.gsm = 99, s.cdma = 80;
    CHECK(r::bars(s, "2G") == 3);
    s = {};
    s.wcdma_rscp = 30;
    CHECK(r::bars(s, "3G") == 3);
    s.wcdma = 8;
    CHECK(r::bars(s, "3G") == 4);
    s = {};
    s.tdscdma_rscp = 50, s.evdo = 70;
    CHECK(r::bars(s, "3G") == 3);
    CHECK(r::error_name(40) == "MODEM_ERR" && r::error_name(1) == "RADIO_NOT_AVAILABLE" && r::error_name(1234) == "RadioError 1234");
    CHECK(r::end_reason("out", false, true, 0) == "hangup" && r::end_reason("in", false, true, 0) == "rejected");
    CHECK(r::end_reason("in", true, true, 0) == "hangup" && r::end_reason("out", false, false, 17) == "busy");
    CHECK(r::end_reason("out", false, false, 21) == "busy" && r::end_reason("in", false, false, 16) == "missed");
    CHECK(r::end_reason("out", true, false, 16) == "remote" && r::end_reason("in", true, false, 17) == "remote");
    CHECK(r::end_reason("out", true, false, 254) == "dropped" && r::end_reason("out", false, false, 254) == "failed");
    CHECK(r::end_reason("out", true, false, 65535) == "remote" && r::end_reason("out", false, false, 65535) == "failed");
    CHECK(r::end_cause(248) == tel::kCauseNoNetwork && r::end_cause(65535) == tel::kCauseModem);
}

// The HAL host's radio relay with a vendor's radio behind it (radio.hpp),
// faked on the test's loop: one connection at a time, greeted as the relay
// does (up, then rilConnected and radioStateChanged); a network to
// register on, and the calls the modem places, rings, connects and ends.
struct FakeRadio {
    using W = tel::aidl::Writer;
    struct Got {
        int kind = 0, service = 0;
        std::uint32_t code = 0;
        std::string parcel;
    };
    struct Line {
        int state = 0, index = 0;
        bool mt = false;
        std::string number;
    };
    static constexpr int kNone = 0x7FFFFFFF;
    tel::Loop& loop;
    std::string path;
    int listener = -1, fd = -1, accepted = 0;
    std::vector<Got> got;
    int radio = tel::radio::kStateOff, reg = tel::radio::kRegHome, rat = 14, rsrp = 95;
    std::string op_long = "Kario Mobile", op_short = "Kario", numeric = "46000";
    std::vector<Line> lines;
    int next_index = 1, cause = 16, dial_error = 0, response_type = 0;
    // setRadioPower kept unanswered (serial, on), the modem still at it,
    // until release_power.
    bool hold_power = false;
    std::vector<std::pair<int, bool>> held;
    // getLastCallFailCause kept unanswered (serials), the modem slow to say
    // why a call ended, until release_cause.
    bool hold_cause = false;
    std::vector<int> held_causes;
    // hangup answered at once, its call still listed (the indexes) until
    // release_hangups, the network slow to release it; or refused with
    // this RadioError.
    bool hold_hangup = false;
    std::vector<int> held_hangups;
    int hangup_error = 0;
    // A new call takes the lowest index free: a modem may give it the index
    // of the call it has just released.
    bool reuse = false;

    FakeRadio(tel::Loop& l, std::string p) : loop(l), path(std::move(p)) {
        listener = ::socket(AF_UNIX, SOCK_SEQPACKET | SOCK_CLOEXEC | SOCK_NONBLOCK, 0);
        sockaddr_un a{};
        a.sun_family = AF_UNIX;
        std::strcpy(a.sun_path, path.c_str());
        CHECK(::bind(listener, reinterpret_cast<sockaddr*>(&a), sizeof(a)) == 0 && ::listen(listener, 4) == 0);
        loop.watch(listener, [this] {
            int c = ::accept4(listener, nullptr, nullptr, SOCK_CLOEXEC | SOCK_NONBLOCK);
            if (c < 0) return;
            hang_up();
            fd = c;
            ++accepted;
            loop.watch(fd, [this] { readable(); });
            greet();
        });
    }
    ~FakeRadio() {
        hang_up();
        loop.unwatch(listener);
        ::close(listener);
        ::unlink(path.c_str());
    }
    void hang_up() {
        if (fd < 0) return;
        loop.unwatch(fd);
        ::close(fd);
        fd = -1;
    }
    void raw(const std::string& m) {
        if (fd < 0) return;
        ssize_t n = ::send(fd, m.data(), m.size(), MSG_NOSIGNAL);
        // telephonyd hung up (on a message it refused) with requests of its
        // own still unread here: the answer to them meets a closed socket,
        // as the relay's would.
        if (n < 0 && (errno == EPIPE || errno == ECONNRESET)) return hang_up();
        CHECK(n == static_cast<ssize_t>(m.size()));
    }
    void send(tel::radio::Kind k, tel::radio::Service s, std::uint32_t code, const W& w) { raw(tel::radio::message(k, s, code, w.data())); }
    void greet() {
        W v;
        for (int i = 0; i < 6; ++i) v.i32(1);
        send(tel::radio::kUp, tel::radio::kModem, 0, v);
        indicate(tel::radio::kModem, tel::radio::modem::rilConnected);
        indicate(tel::radio::kModem, tel::radio::modem::radioStateChanged, [this](W& w) { w.i32(radio); });
    }
    void indicate(tel::radio::Service s, std::uint32_t code, const std::function<void(W&)>& rest = {}, int type = 0) {
        W w;
        w.i32(type);
        if (rest) rest(w);
        send(tel::radio::kIndication, s, code, w);
    }
    void respond(tel::radio::Service s, std::uint32_t code, int serial, int error = 0, const std::function<void(W&)>& rest = {}) {
        W w;
        size_t at = w.begin();
        w.i32(response_type), w.i32(serial), w.i32(error);
        w.end(at);
        if (rest) rest(w);
        send(tel::radio::kResponse, s, code, w);
    }
    long count(int service, std::uint32_t code) const {
        return std::ranges::count_if(got, [&](const Got& g) { return g.kind == tel::radio::kCall && g.service == service && g.code == code; });
    }
    // Returns once nothing is on its way between telephonyd and the fake, as
    // fake_radio.py's settle: each round answers serial 0, which no request
    // of telephonyd's has, asking for IRadioSim's responseAcknowledgement.
    // telephonyd sends it only after it has read everything sent before and
    // sent what that called for, which the fake has handled by the time the
    // acknowledgement arrives; the round that brings nothing else is the last.
    bool settle() {
        namespace r = tel::radio;
        constexpr std::uint32_t kIccCardStatusResponse = 10;
        while (fd >= 0) {
            size_t seen = got.size();
            long acks = count(r::kSim, r::kResponseAcknowledgement[r::kSim]);
            W w;
            size_t at = w.begin();
            w.i32(r::kSolicitedAckExp), w.i32(0), w.i32(0);
            w.end(at);
            send(r::kResponse, r::kSim, kIccCardStatusResponse, w);
            if (!spin(loop, [&] { return count(r::kSim, r::kResponseAcknowledgement[r::kSim]) == acks + 1; })) return false;
            if (got.size() == seen + 1) return true;
        }
        return false;
    }
    void readable() {
        std::string buf(tel::radio::kMaxMessage, '\0');
        while (fd >= 0) {
            ssize_t n = ::recv(fd, buf.data(), buf.size(), MSG_DONTWAIT);
            if (n < 0 && errno == EAGAIN) return;
            if (n <= 0) return hang_up();
            CHECK(n >= 8);
            std::uint32_t code = 0;
            for (int i = 0; i < 4; ++i) code |= std::uint32_t{static_cast<unsigned char>(buf[4 + i])} << (8 * i);
            got.push_back(Got{buf[0], buf[1], code, buf.substr(8, static_cast<size_t>(n) - 8)});
            handle(got.back());
        }
    }
    void signal(W& w) const {
        size_t at = w.begin();
        auto part = [&](std::initializer_list<int> v) {
            size_t p = w.begin();
            for (int x : v) w.i32(x);
            w.end(p);
        };
        part({99, kNone, kNone});
        part({kNone, kNone});
        part({kNone, kNone, kNone});
        part({99, radio == tel::radio::kStateOn ? rsrp : kNone, kNone, kNone, kNone, kNone, kNone});
        part({kNone, kNone, kNone});
        part({99, 99, 255, 255});
        size_t nr = w.begin();
        for (int i = 0; i < 7; ++i) w.i32(kNone);
        w.i32(-1);
        w.end(nr);
        w.end(at);
    }
    void changed() { indicate(tel::radio::kVoice, tel::radio::voice::callStateChanged); }
    void power(int serial, bool on) {
        namespace r = tel::radio;
        respond(r::kModem, r::modem::setRadioPowerResponse, serial);
        int now = on ? r::kStateOn : r::kStateOff;
        if (now == radio) return;
        radio = now;
        indicate(r::kModem, r::modem::radioStateChanged, [&](W& w) { w.i32(radio); });
    }
    void release_power() {
        hold_power = false;
        for (auto [serial, on] : std::exchange(held, {})) power(serial, on);
    }
    void fail_cause(int serial) {
        respond(tel::radio::kVoice, tel::radio::voice::getLastCallFailCauseResponse, serial, 0, [&](W& w) {
            size_t at = w.begin();
            w.i32(cause), w.str("");
            w.end(at);
        });
    }
    void release_cause() {
        hold_cause = false;
        for (int serial : std::exchange(held_causes, {})) fail_cause(serial);
    }
    void release_hangups() {
        for (int index : std::exchange(held_hangups, {})) std::erase_if(lines, [&](const Line& l) { return l.index == index; });
        cause = tel::radio::kCauseNormal;
        changed();
    }
    int new_index() {
        if (!reuse) return next_index++;
        int i = 1;
        while (std::ranges::any_of(lines, [&](const Line& l) { return l.index == i; })) ++i;
        return i;
    }
    void handle(const Got& g) {
        namespace r = tel::radio;
        if (g.kind != r::kCall || g.code == r::kResponseAcknowledgement[g.service]) return;
        tel::aidl::Reader in(g.parcel);
        int serial = in.i32();
        if (g.service == r::kModem && g.code == r::modem::setRadioPower) {
            bool on = in.boolean();
            if (hold_power) held.emplace_back(serial, on);
            else power(serial, on);
            return;
        }
        if (g.service == r::kNetwork) {
            bool on = radio == r::kStateOn;
            auto regs = [&](W& w) {
                size_t at = w.begin();
                w.i32(on ? reg : 0), w.i32(rat), w.i32(0);
                w.i32(1), w.i32(0), w.i32(0);
                w.str(numeric);
                w.i32(1), w.i32(0), w.i32(0);
                w.end(at);
            };
            if (g.code == r::network::getVoiceRegistrationState)
                respond(r::kNetwork, r::network::getVoiceRegistrationStateResponse, serial, 0, regs);
            else if (g.code == r::network::getDataRegistrationState)
                respond(r::kNetwork, r::network::getDataRegistrationStateResponse, serial, 0, regs);
            else if (g.code == r::network::getOperator)
                respond(r::kNetwork, r::network::getOperatorResponse, serial, 0, [&](W& w) {
                    w.str(on ? op_long : ""), w.str(on ? op_short : ""), w.str(on ? numeric : "");
                });
            else if (g.code == r::network::getSignalStrength)
                respond(r::kNetwork, r::network::getSignalStrengthResponse, serial, 0, [&](W& w) { signal(w); });
            return;
        }
        if (g.service != r::kVoice) return;
        switch (g.code) {
        case r::voice::dial:
        case r::voice::emergencyDial: {
            size_t end = in.begin();
            std::string number = in.str();
            in.done(end);
            CHECK(in.ok());
            respond(r::kVoice, g.code == r::voice::dial ? r::voice::dialResponse : r::voice::emergencyDialResponse, serial, dial_error);
            if (dial_error) return;
            lines.push_back(Line{r::kCallDialing, new_index(), false, number});
            return changed();
        }
        case r::voice::acceptCall:
            for (auto& l : lines)
                if (l.state == r::kCallIncoming) l.state = r::kCallActive;
            respond(r::kVoice, r::voice::acceptCallResponse, serial);
            return changed();
        case r::voice::hangup: {
            int index = in.i32();
            if (hangup_error) return respond(r::kVoice, r::voice::hangupConnectionResponse, serial, hangup_error);
            if (hold_hangup) {
                held_hangups.push_back(index);
                return respond(r::kVoice, r::voice::hangupConnectionResponse, serial);
            }
            std::erase_if(lines, [&](const Line& l) { return l.index == index; });
            cause = r::kCauseNormal;
            respond(r::kVoice, r::voice::hangupConnectionResponse, serial);
            return changed();
        }
        case r::voice::rejectCall:
            std::erase_if(lines, [](const Line& l) { return l.state == r::kCallIncoming; });
            cause = 21;
            respond(r::kVoice, r::voice::rejectCallResponse, serial);
            return changed();
        case r::voice::getCurrentCalls:
            respond(r::kVoice, r::voice::getCurrentCallsResponse, serial, 0, [&](W& w) {
                w.i32(static_cast<int>(lines.size()));
                for (const auto& l : lines) {
                    size_t at = w.begin();
                    w.i32(l.state), w.i32(l.index), w.i32(129), w.boolean(false), w.boolean(l.mt), w.i32(0), w.boolean(true),
                        w.boolean(false), w.str(l.number), w.i32(0), w.str(""), w.i32(0), w.i32(-1), w.i32(1), w.str("");
                    w.end(at);
                }
            });
            return;
        case r::voice::getLastCallFailCause:
            if (hold_cause) held_causes.push_back(serial);
            else fail_cause(serial);
            return;
        default: return;
        }
    }
    void ring(std::string number) {
        lines.push_back(Line{tel::radio::kCallIncoming, new_index(), true, std::move(number)});
        indicate(tel::radio::kVoice, tel::radio::voice::callRing, [](W& w) {
            w.boolean(true);
            size_t at = w.begin();
            w.boolean(false), w.i32(0), w.i32(0), w.i32(0);
            w.end(at);
        });
        changed();
    }
    void progress(int state) {
        for (auto& l : lines)
            if (!l.mt) l.state = state;
        changed();
    }
    void remote_end(int why) {
        lines.clear();
        cause = why;
        changed();
    }
    void set_network(int r, std::string lng, std::string num) {
        reg = r, op_long = std::move(lng), numeric = std::move(num);
        indicate(tel::radio::kNetwork, tel::radio::network::networkStateChanged);
    }
    void set_rsrp(int v) {
        rsrp = v;
        indicate(tel::radio::kNetwork, tel::radio::network::currentSignalStrength, [this](W& w) { signal(w); });
    }
};

// The android-radio backend (radio.hpp) against the relay faked above: no
// relay (no modem, looked for again later); the greeting powering the
// radio up and the registration, operator and signal read; roaming, no
// network and emergency calls only; calls out and in through their states
// to each end the fail cause gives, a second call refused, also while a
// call no longer listed waits for a fail cause the modem is slow to give;
// a dial while a call hung up is still listed, held back until it is not;
// the radio off and an emergency number powering it up, also while the
// modem is still at an earlier setRadioPower; the acknowledgements the
// modem asks for; and a service, the relay or what cannot be a parcel
// ending the calls, the modem looked for again.
static void test_android_radio() {
    namespace r = tel::radio;
    std::string dir = temp_dir();
    std::string sock = (std::filesystem::path(dir) / "hal-radio.sock").string();
    tel::Loop loop;
    std::vector<tel::Status> statuses;
    std::vector<tel::Call> said;
    tel::Modem::Events ev{.call = [&](const tel::Call& c) { said.push_back(c); },
                          .status = [&](const tel::Status& s) { statuses.push_back(s); }};
    tel::RadioModem m(loop, ev, sock);
    auto fine = [&](const char* what) {
        auto p = tel::contract_problems(m.status());
        for (const auto& x : p) std::println(stderr, "android-radio, {}: {}", what, x);
        return p.empty();
    };
    auto state = [&] { return m.calls().empty() ? std::string() : m.calls()[0].state; };
    // A call the modem no longer lists leaves calls() at once; it ends once
    // the fail cause is in.
    auto ended = [&](std::string_view reason) {
        bool ok = spin(loop, [&] { return m.calls().empty() && !said.empty() && said.back().state == "ended"; }) &&
                  said.back().reason == reason;
        if (!ok) std::println(stderr, "android-radio: no call ended {}: {}", reason, said.empty() ? "none" : said.back().reason);
        return ok;
    };
    m.start();
    CHECK(!m.connected() && !m.up() && m.status().backend == "android-radio" && !m.status().registered && fine("no relay"));
    CHECK(m.dial("10086").error() == tel::kRadioDown && m.dial("112").error() == tel::kRadioDown);
    CHECK(m.dial("12ab").error() == "invalid number '12ab'");
    auto fake = std::make_unique<FakeRadio>(loop, sock);
    loop.advance(tel::RadioModem::kRetryFirst);
    CHECK(spin(loop, [&] { return m.status().registered; }));
    tel::Status s = m.status();
    CHECK(m.connected() && m.up() && fake->accepted == 1 && fake->radio == r::kStateOn);
    CHECK(s.radio && s.rat == "4G" && s.op == "Kario Mobile" && s.net_mcc == "460" && s.net_mnc == "00" && s.signal == 4 && s.roaming.empty());
    CHECK(s.sim == "ready" && s.data_state == "off" && fine("registered"));
    CHECK(!statuses.empty() && json::dump(statuses.back().to_json()) == json::dump(s.to_json()));
    size_t before = statuses.size();
    fake->indicate(r::kNetwork, r::network::networkStateChanged);
    CHECK(spin(loop, [&] { return fake->count(r::kNetwork, r::network::getSignalStrength) >= 3; }));
    spin(loop, [] { return false; }, 50ms);
    CHECK(statuses.size() == before);

    fake->set_rsrp(125);
    CHECK(spin(loop, [&] { return m.status().signal == 1; }));
    fake->set_network(r::kRegRoaming, "Vodafone.de", "26202");
    CHECK(spin(loop, [&] { return m.status().roaming == "international" && m.status().op == "Vodafone.de"; }));
    CHECK(m.status().net_mcc == "262" && m.status().net_mnc == "02" && fine("roaming"));
    fake->set_network(0, "", "");
    CHECK(spin(loop, [&] { return !m.status().registered; }) && m.status().signal == 0 && m.status().roaming.empty() && fine("searching"));
    CHECK(m.dial("10086").error() == tel::kNoNetwork);
    fake->set_network(12, "", "");
    CHECK(spin(loop, [&] { return m.dial("10086").error() == tel::kEmergencyOnly; }));
    fake->set_network(r::kRegHome, "Kario Mobile", "46000");
    CHECK(spin(loop, [&] { return m.status().registered && m.status().op == "Kario Mobile"; }));

    said.clear();
    auto id = m.dial("10086");
    CHECK(id && *id == "r1" && state() == "dialing" && !said.empty() && said.back().id == "r1");
    CHECK(spin(loop, [&] { return fake->lines.size() == 1 && fake->count(r::kVoice, r::voice::getCurrentCalls) >= 1; }));
    CHECK(m.dial("10010").error() == tel::kRadioNotYet);
    fake->progress(r::kCallAlerting);
    CHECK(spin(loop, [&] { return state() == "alerting"; }));
    fake->progress(r::kCallActive);
    CHECK(spin(loop, [&] { return state() == "active"; }) && m.calls()[0].connected > 0 && m.calls()[0].number == "10086");
    CHECK(m.mute(*id, true) && m.calls()[0].muted && !m.mute("r9", true));
    CHECK(m.hangup(*id) && ended("hangup") && fake->count(r::kVoice, r::voice::hangup) == 1);
    CHECK(!m.hangup(*id) && !m.answer(*id));

    fake->ring("13800138000");
    CHECK(spin(loop, [&] { return state() == "incoming"; }));
    tel::Call in = m.calls()[0];
    CHECK(in.dir == "in" && in.number == "13800138000" && in.id == "r2" && !in.emergency);
    CHECK(m.answer(in.id) && spin(loop, [&] { return state() == "active"; }));
    fake->remote_end(16);
    CHECK(ended("remote") && fake->count(r::kVoice, r::voice::getLastCallFailCause) == 1);
    fake->ring("13800138000");
    CHECK(spin(loop, [&] { return state() == "incoming"; }));
    fake->remote_end(16);
    CHECK(ended("missed"));
    fake->ring("13800138000");
    CHECK(spin(loop, [&] { return state() == "incoming"; }) && m.hangup(m.calls()[0].id));
    CHECK(ended("rejected") && fake->count(r::kVoice, r::voice::rejectCall) == 1);

    CHECK(m.dial("10086") && spin(loop, [&] { return fake->lines.size() == 1 && state() == "dialing"; }));
    fake->remote_end(r::kCauseBusy);
    CHECK(ended("busy"));
    CHECK(m.dial("10086") && spin(loop, [&] { return fake->lines.size() == 1; }));
    fake->progress(r::kCallActive);
    CHECK(spin(loop, [&] { return state() == "active"; }));
    fake->hold_cause = true;
    fake->remote_end(254);
    CHECK(spin(loop, [&] { return fake->held_causes.size() == 1; }) && m.calls().empty() && said.back().state == "active");
    CHECK(m.dial("10086").error() == tel::kRadioNotYet);
    fake->release_cause();
    CHECK(ended("dropped"));
    fake->dial_error = 40;
    CHECK(m.dial("10086") && ended("failed") && said.back().error == "the modem refused the call: MODEM_ERR" &&
          said.back().cause == tel::kCauseModem);
    fake->dial_error = 0;
    auto early = m.dial("10086");
    CHECK(early && m.hangup(*early) && m.calls().size() == 1);
    CHECK(ended("hangup") && fake->lines.empty());

    // A dial while the modem still lists a call hung up (the hangup
    // answered, the call not yet released): taken, and held back until the
    // modem lists that call no more, which gives the new call its index;
    // dialled all the same after kHangupWait. Beside a call whose hang-up
    // the modem refused it fails; hung up while held back it ends at once.
    {
        fake->reuse = fake->hold_hangup = true;
        auto end_of = [&](const std::string& id) {
            auto it = std::ranges::find_if(said, [&](const tel::Call& c) { return c.id == id && c.state == "ended"; });
            return it == said.end() ? tel::Call{} : *it;
        };
        auto ended_as = [&](const std::string& id, std::string_view reason) {
            return spin(loop, [&] { return end_of(id).reason == reason; });
        };
        auto dials = [&] { return fake->count(r::kVoice, r::voice::dial); };
        auto listed = [&](size_t i, std::string_view number, int index) {
            return fake->lines.size() > i && fake->lines[i].number == number && fake->lines[i].index == index;
        };
        std::string first = m.dial("10086").value_or("");
        CHECK(spin(loop, [&] { return listed(0, "10086", 1); }));
        fake->progress(r::kCallActive);
        CHECK(spin(loop, [&] { return state() == "active"; }));
        long n = dials();
        CHECK(m.hangup(first) && spin(loop, [&] { return fake->held_hangups.size() == 1; }));
        auto next = m.dial("10010");
        CHECK(next && m.calls().size() == 2 && m.dial("10011").error() == tel::kRadioNotYet);
        CHECK(fake->settle() && dials() == n && fake->lines.size() == 1);
        fake->release_hangups();
        CHECK(ended_as(first, "hangup"));
        CHECK(spin(loop, [&] { return listed(0, "10010", 1) && m.calls().size() == 1; }) && dials() == n + 1);
        CHECK(!m.calls().empty() && m.calls()[0].id == next.value_or("") && state() == "dialing");
        fake->progress(r::kCallActive);
        CHECK(spin(loop, [&] { return state() == "active"; }));

        n = dials();
        CHECK(m.hangup(next.value_or("")) && spin(loop, [&] { return fake->held_hangups.size() == 1; }));
        std::string late = m.dial("10011").value_or("");
        CHECK(!late.empty() && fake->settle() && dials() == n);
        loop.advance(tel::RadioModem::kHangupWait);
        CHECK(spin(loop, [&] { return listed(1, "10011", 2) && m.calls().size() == 2; }) && dials() == n + 1);
        fake->release_hangups();
        CHECK(ended_as(next.value_or(""), "hangup") && spin(loop, [&] { return m.calls().size() == 1 && state() == "dialing"; }));
        fake->progress(r::kCallActive);
        CHECK(spin(loop, [&] { return state() == "active"; }));

        n = dials();
        fake->hangup_error = 40;
        CHECK(m.hangup(late));
        std::string beside = m.dial("10012").value_or("");
        CHECK(!beside.empty() && ended_as(beside, "failed") && end_of(beside).cause == tel::kCauseModem);
        CHECK(fake->settle() && dials() == n && m.calls().size() == 1 && state() == "active");
        fake->hangup_error = 0;
        CHECK(m.hangup(late) && spin(loop, [&] { return fake->held_hangups.size() == 1; }));
        std::string dropped = m.dial("10013").value_or("");
        CHECK(!dropped.empty() && m.hangup(dropped) && ended_as(dropped, "hangup"));
        fake->release_hangups();
        CHECK(ended_as(late, "hangup") && fake->settle() && dials() == n && fake->lines.empty() && m.calls().empty());
        fake->reuse = fake->hold_hangup = false;
    }

    CHECK(m.set_radio(false));
    CHECK(spin(loop, [&] { return fake->radio == r::kStateOff && !m.status().registered; }) && !m.status().radio && fine("radio off"));
    CHECK(m.dial("10086").error() == tel::kRadioOff);
    auto sos = m.dial("112");
    CHECK(sos && state() == "dialing" && m.calls()[0].waiting == tel::kWaitRadio && m.calls()[0].emergency && m.status().radio);
    CHECK(spin(loop, [&] { return fake->lines.size() == 1 && !m.calls().empty() && m.calls()[0].waiting.empty(); }));
    CHECK(fake->count(r::kVoice, r::voice::emergencyDial) == 1 && fake->radio == r::kStateOn);
    CHECK(m.set_radio(false).error() == "an emergency call is in progress" && m.status().radio);
    fake->progress(r::kCallActive);
    CHECK(spin(loop, [&] { return state() == "active"; }) && m.hangup(*sos) && ended("hangup"));
    CHECK(spin(loop, [&] { return m.status().registered; }));
    // Switched while the modem is still at a setRadioPower that leaves its
    // radio where it is (so no radioStateChanged): airplane mode turns it
    // off all the same, and an emergency number on again for the call.
    fake->hold_power = true;
    fake->indicate(r::kModem, r::modem::rilConnected);
    CHECK(spin(loop, [&] { return fake->held.size() == 1; }));
    CHECK(m.set_radio(false));
    fake->release_power();
    CHECK(spin(loop, [&] { return fake->radio == r::kStateOff; }) && !m.status().radio && fine("radio off, the modem was at it"));
    fake->hold_power = true;
    fake->indicate(r::kModem, r::modem::rilConnected);
    CHECK(spin(loop, [&] { return fake->held.size() == 1; }));
    long emergency = fake->count(r::kVoice, r::voice::emergencyDial);
    auto again = m.dial("112");
    CHECK(again && m.calls()[0].waiting == tel::kWaitRadio);
    fake->release_power();
    CHECK(spin(loop, [&] { return fake->lines.size() == 1 && fake->count(r::kVoice, r::voice::emergencyDial) == emergency + 1; }));
    CHECK(fake->radio == r::kStateOn && m.calls()[0].waiting.empty());
    fake->progress(r::kCallActive);
    CHECK(spin(loop, [&] { return state() == "active"; }) && m.hangup(*again) && ended("hangup"));
    CHECK(spin(loop, [&] { return m.status().registered; }));
    CHECK(m.set_data(false) && !m.status().data && m.set_data_roaming(true, false) && m.status().data_roaming && fine("switches"));
    CHECK(m.hold("r1", true).error() == tel::kRadioNotYet && m.send_sms("10086", "hi", "").error() == tel::kRadioNotYet);

    // The counts below are exact only with nothing on its way: a hang-up's
    // second getCurrentCalls can still be unread when ended() returns on a
    // loaded host, and a callStateChanged unread here forces the same.
    fake->changed();
    CHECK(fake->settle());
    fake->response_type = r::kSolicitedAckExp;
    fake->indicate(r::kNetwork, r::network::networkStateChanged, {}, r::kUnsolicitedAckExp);
    fake->indicate(r::kVoice, r::voice::callStateChanged, {}, r::kUnsolicitedAckExp);
    CHECK(spin(loop, [&] {
        return fake->count(r::kNetwork, r::network::responseAcknowledgement) == 5 &&
               fake->count(r::kVoice, r::voice::responseAcknowledgement) == 2;
    }));
    fake->response_type = 0;

    fake->ring("13800138000");
    CHECK(spin(loop, [&] { return state() == "incoming"; }));
    fake->raw(r::message(r::kIndication, r::kModem, r::modem::radioStateChanged, std::string("\0\0", 2)));
    CHECK(spin(loop, [&] { return !m.connected() && fake->fd < 0; }));
    CHECK(m.calls().empty() && said.back().reason == "missed" && !m.status().registered && fine("relay lost"));
    fake->lines.clear();
    loop.advance(tel::RadioModem::kRetryFirst);
    CHECK(spin(loop, [&] { return m.status().registered; }) && fake->accepted == 2);
    for (const std::string& bad : {r::message(r::kCall, r::kVoice, r::voice::dial), r::message(r::kUp, r::kModem, 0, "\1"),
                                   std::string("\3\7\0\0\2\0\0\0\0\0\0\0", 12), std::string("\3\0\0", 3)}) {
        int was = fake->accepted;
        fake->raw(bad);
        CHECK(spin(loop, [&] { return !m.connected(); }));
        loop.advance(tel::RadioModem::kRetryFirst);
        CHECK(spin(loop, [&] { return m.status().registered && fake->accepted == was + 1; }));
    }
    // The relay reads telephonyd's dial only after telephonyd has hung up on
    // a message it refused.
    {
        int was = fake->accepted, before = failures, conn = fake->fd;
        long dials = fake->count(r::kVoice, r::voice::dial);
        loop.unwatch(conn);
        auto out = m.dial("10086");
        fake->raw(r::message(r::kUp, r::kModem, 0, "\1"));
        CHECK(out && spin(loop, [&] { return !m.connected(); }) && m.calls().empty() &&
              fake->count(r::kVoice, r::voice::dial) == dials);
        loop.watch(conn, [f = fake.get()] { f->readable(); });
        CHECK(spin(loop, [&] { return fake->fd < 0; }) && fake->count(r::kVoice, r::voice::dial) == dials + 1 && failures == before);
        fake->lines.clear();
        loop.advance(tel::RadioModem::kRetryFirst);
        CHECK(spin(loop, [&] { return m.status().registered && fake->accepted == was + 1; }));
    }

    fake->ring("13800138000");
    CHECK(spin(loop, [&] { return state() == "incoming"; }));
    fake->raw(r::message(r::kDown, r::kVoice, 0));
    CHECK(spin(loop, [&] { return !m.up(); }) && m.connected() && m.calls().empty() && said.back().reason == "missed");
    CHECK(!m.status().registered && fine("down") && m.dial("112").error() == tel::kRadioDown);
    fake->lines.clear();
    fake->greet();
    CHECK(spin(loop, [&] { return m.status().registered; }));
    fake.reset();
    CHECK(spin(loop, [&] { return !m.connected(); }) && !m.status().registered && fine("relay gone"));
    loop.advance(tel::RadioModem::kRetryFirst);
    fake = std::make_unique<FakeRadio>(loop, sock);
    loop.advance(2 * tel::RadioModem::kRetryFirst);
    CHECK(spin(loop, [&] { return m.status().registered; }) && fake->accepted == 1);
    fake.reset();
    std::filesystem::remove_all(dir);
}

static void test_backends() {
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {});
    tel::BackendDeps deps{.loop = loop, .events = svc.events(), .sim_network = [] { return std::expected<tel::SimNetwork, std::string>(network()); }};
    const tel::BackendKind* sim = tel::find_backend("sim");
    CHECK(sim && sim->name == "sim" && !tel::find_backend("qmi") && !tel::find_backend(""));
    auto made = sim->make(deps);
    CHECK(made && made->sim == made->modem.get() && !made->failed && made->modem->status().backend == sim->name);
    deps.sim_network = [] { return std::expected<tel::SimNetwork, std::string>(std::unexpected("sim-network.json: cannot read it")); };
    auto bad = sim->make(deps);
    CHECK(!bad && bad.error() == "sim-network.json: cannot read it");
    std::vector<std::string_view> names;
    for (const auto& b : tel::backends()) names.push_back(b.name);
#ifdef TEL_MODEMMANAGER
    CHECK(names == (std::vector<std::string_view>{"sim", "modemmanager", "android-radio"}));
    tel::MmModem mm(loop, svc.events());
    CHECK(mm.status().backend == "modemmanager" && tel::contract_problems(mm.status()).empty());
#else
    CHECK(names == (std::vector<std::string_view>{"sim", "android-radio"}));
#endif
    // Without its relay android-radio is made all the same: no modem
    // until the relay is there.
    std::string dir = temp_dir();
    deps.radio_socket = (std::filesystem::path(dir) / "hal-radio.sock").string();
    const tel::BackendKind* radio = tel::find_backend("android-radio");
    CHECK(radio && radio->name == "android-radio");
    auto r = radio->make(deps);
    CHECK(r && !r->sim && !r->failed && r->modem->status().backend == radio->name && !r->modem->status().registered);
    CHECK(r && tel::contract_problems(r->modem->status()).empty() && r->modem->calls().empty());
    CHECK(r && r->modem->dial("10086").error() == tel::kRadioDown);
    std::filesystem::remove_all(dir);
}

// What the Shell relies on in every backend's status: the simulated
// baseband keeps it through its states, and each rule catches a status
// that breaks it.
static void test_contract() {
    tel::Loop loop;
    tel::Service svc("", [](const json::Value&) {}, apn_db());
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto fine = [&](const char* what) {
        auto p = tel::contract_problems(sim.status());
        for (const auto& x : p) std::println(stderr, "{}: {}", what, x);
        return p.empty();
    };
    const tel::Status good = sim.status();
    CHECK(good.data_state == "connected" && good.data_link && good.data_link->ipv4 && good.data_link->ipv6 && fine("connected"));
    CHECK(sim.set_ims("registered").has_value() && fine("IMS registered"));
    CHECK(svc.handle("data.set", json::Object{{"on", false}}).has_value() && fine("data off"));
    CHECK(svc.handle("data.set", json::Object{{"on", true}}).has_value());
    CHECK(sim.roam("262", "02", "Vodafone.de").has_value() && sim.status().data_state == "roaming" && fine("roaming"));
    CHECK(svc.handle("roaming.set", json::Object{{"on", true}}).has_value() && fine("roaming, data roaming on"));
    CHECK(sim.roam("", "", "").has_value());
    CHECK(svc.handle("radio.set", json::Object{{"on", false}}).has_value() && fine("radio off"));
    CHECK(svc.handle("radio.set", json::Object{{"on", true}}).has_value());
    sim.lock("1111");
    CHECK(sim.status().sim == "pin" && fine("SIM locked"));

    auto broken = [&](auto change, std::string_view want) {
        tel::Status s = good;
        change(s);
        auto p = tel::contract_problems(s);
        bool found = std::ranges::any_of(p, [&](const std::string& x) { return x.starts_with(want); });
        if (!found) std::println(stderr, "contract: no '{}' in {} problem(s)", want, p.size());
        return found;
    };
    CHECK(broken([](tel::Status& s) { s.backend.clear(); }, "backend"));
    CHECK(broken([](tel::Status& s) { s.sim = "missing"; }, "sim:"));
    CHECK(broken([](tel::Status& s) { s.sim_tries = 2; }, "sim_tries"));
    CHECK(broken([](tel::Status& s) { s.signal = 5; }, "signal: 5"));
    CHECK(broken([](tel::Status& s) { s.registered = false; }, "signal: while not registered"));
    CHECK(broken([](tel::Status& s) { s.roaming = "abroad"; }, "roaming: 'abroad'"));
    CHECK(broken([](tel::Status& s) { s.registered = false, s.signal = 0, s.roaming = "national"; }, "roaming: while not registered"));
    CHECK(broken([](tel::Status& s) { s.data_state = "up"; }, "data_state: 'up'"));
    CHECK(broken([](tel::Status& s) { s.data = false; }, "data_state: connected with the radio on and data off"));
    CHECK(broken([](tel::Status& s) { s.radio = false; }, "data_state: connected with the radio off"));
    tel::Status no_modem = good;
    no_modem.data_state = "off", no_modem.data_link.reset();
    CHECK(tel::contract_problems(no_modem).empty());
    CHECK(broken([](tel::Status& s) { s.data_state = "roaming", s.data_link.reset(); }, "data_state: roaming where"));
    CHECK(broken([](tel::Status& s) { s.data_state = "idle"; }, "data_ip: given while data_state is idle"));
    CHECK(broken([](tel::Status& s) { s.data_link.reset(); }, "data_ip: none while data_state is connected"));
    CHECK(broken([](tel::Status& s) { s.data_ifaces = {"wwan0"}; }, "data_ip: interface simwwan0 is not in data_ifaces"));
    CHECK(broken([](tel::Status& s) { s.data_ifaces.push_back("wwan0\n[Network]"); }, "data_ifaces: "));
    CHECK(broken([](tel::Status& s) { s.data_link->iface = "rmnet_data0123456"; }, "data_ip: interface 'rmnet_data0123456'"));
    CHECK(broken([](tel::Status& s) { s.data_link->ipv4->method = "slaac"; }, "data_ip: method 'slaac'"));
    CHECK(broken([](tel::Status& s) { s.data_link->ipv6->prefix = 0; }, "data_ip: static without an address and a prefix of 1-128"));
    CHECK(broken([](tel::Status& s) { s.data_link->ipv4->address.clear(); }, "data_ip: static without an address and a prefix of 1-32"));
    CHECK(broken([](tel::Status& s) { s.mms_link = tel::DataLink{.iface = "wwan2", .ipv4 = tel::IpConfig{.method = "dhcp"}}; }, "mms_link: interface wwan2"));
    CHECK(broken([](tel::Status& s) { s.ims = "volte"; }, "ims: 'volte'"));
    CHECK(broken([](tel::Status& s) { s.ims = "registered", s.rat = "3G"; }, "ims: registered while not registered on 4G or 5G"));
    CHECK(broken([](tel::Status& s) { s.ims = "not-registered", s.registered = false, s.signal = 0; }, "ims: not-registered while not"));
    for (std::string_view name : {"rmnet_ipa0", "qmapmux0.0", "wwan0", "ccmni0", "ppp0", "rmnet_data10"}) CHECK(tel::valid_iface(name));
    for (std::string_view name : {"", ".x", "a/b", "a b", "rmnet_data0123456"}) CHECK(!tel::valid_iface(name));

    // The android-radio backend keeps it through its states too.
    namespace r = tel::radio;
    std::string dir = temp_dir(), sock = (std::filesystem::path(dir) / "hal-radio.sock").string();
    {
        tel::Loop rl;
        tel::RadioModem radio(rl, {}, sock);
        auto radio_fine = [&](const char* what) {
            auto p = tel::contract_problems(radio.status());
            for (const auto& x : p) std::println(stderr, "android-radio, {}: {}", what, x);
            return p.empty() && radio.status().backend == "android-radio";
        };
        radio.start();
        CHECK(radio_fine("no relay"));
        FakeRadio fake(rl, sock);
        rl.advance(tel::RadioModem::kRetryFirst);
        CHECK(spin(rl, [&] { return radio.status().registered; }) && radio_fine("registered"));
        fake.set_network(r::kRegRoaming, "Vodafone.de", "26202");
        CHECK(spin(rl, [&] { return radio.status().roaming == "international"; }) && radio_fine("roaming"));
        CHECK(radio.set_data_roaming(true, true) && radio_fine("roaming, data roaming on"));
        fake.set_network(0, "", "");
        CHECK(spin(rl, [&] { return !radio.status().registered; }) && radio_fine("searching"));
        fake.set_network(r::kRegHome, "Kario Mobile", "46000");
        CHECK(radio.set_radio(false) && spin(rl, [&] { return fake.radio == r::kStateOff; }) && radio_fine("radio off"));
        CHECK(radio.set_radio(true) && spin(rl, [&] { return radio.status().registered; }));
        fake.raw(r::message(r::kDown, r::kModem, 0));
        CHECK(spin(rl, [&] { return !radio.up(); }) && radio_fine("down"));
    }
    std::filesystem::remove_all(dir);
}

static void test_modemmanager_values() {
    using namespace tel::mm;
    CHECK(roaming(5) && roaming(7) && roaming(10) && !roaming(1) && !roaming(6) && !roaming(0));
    CHECK(ip_family("ipv4") == 1 && ip_family("ipv6") == 2 && ip_family("ipv4v6") == 4);
    CHECK(allowed_auth("none") == 1 && allowed_auth("pap") == 2 && allowed_auth("chap") == 4 && allowed_auth("pap-chap") == 6);
    // The networks within reach: the serving cell's country, else the
    // first cell's that says one.
    Dict us{{"cell-type", 5LL}, {"operator-id", std::string("310260")}}, cn{{"operator-id", std::string("46000")}, {"serving", 1LL}};
    CHECK(cell_mcc({us, cn}) == "460" && cell_mcc({us}) == "310" && cell_mcc({}).empty());
    CHECK(cell_mcc({Dict{{"operator-id", std::string("4600")}}, Dict{{"operator-id", std::string("46a00")}}, Dict{{"serving", 1LL}}}).empty());
    // A bearer up with the APN in use but another IP type or other
    // credentials is not the link Settings asks for.
    tel::Apn cmnet{.id = "cmnet", .name = "CMNET", .apn = "cmnet", .types = {"default"}};
    Dict asked{{"apn", std::string("cmnet")}, {"ip-type", 4LL}, {"apn-type", 2LL}, {"allow-roaming", 0LL}};
    CHECK(bearer_matches(asked, cmnet) && bearer_matches(Dict{{"apn", std::string("cmnet")}}, cmnet));
    CHECK(!bearer_matches(Dict{{"apn", std::string("cmnet.test")}, {"ip-type", 4LL}}, cmnet));
    tel::Apn ipv4_only = cmnet;
    ipv4_only.ip_type = "ipv4";
    CHECK(!bearer_matches(asked, ipv4_only) && !cmnet.same_link(ipv4_only));
    tel::Apn chap = cmnet;
    chap.auth = "chap", chap.user = "me", chap.password = "secret";
    CHECK(!bearer_matches(asked, chap) && !cmnet.same_link(chap));
    Dict with_chap = asked;
    with_chap["allowed-auth"] = 4LL, with_chap["user"] = std::string("me");
    CHECK(bearer_matches(with_chap, chap) && !bearer_matches(with_chap, cmnet));
    with_chap["user"] = std::string("other");
    CHECK(!bearer_matches(with_chap, chap));
    tel::Apn renamed = cmnet;
    renamed.name = "China Mobile NET";
    CHECK(cmnet.same_link(renamed));
    tel::Apn other_pass = chap;
    other_pass.password = "new";
    CHECK(!chap.same_link(other_pass));
    tel::Apn network_default{};
    CHECK(bearer_matches(Dict{{"apn", std::string("")}, {"ip-type", 1LL}}, network_default));
    Dict v4{{"method", 2LL}, {"address", std::string("10.1.2.3")}, {"prefix", 30LL}, {"gateway", std::string("10.1.2.4")},
            {"dns1", std::string("8.8.8.8")}, {"dns3", std::string("1.1.1.1")}, {"mtu", 1400LL}};
    auto c = ip_config(v4);
    CHECK(c && c->method == "static" && c->address == "10.1.2.3" && c->prefix == 30 && c->gateway == "10.1.2.4");
    CHECK(c && c->dns == (std::vector<std::string>{"8.8.8.8", "1.1.1.1"}) && ip_mtu(v4) == 1400);
    CHECK(ip_config(Dict{{"method", 3LL}})->method == "dhcp" && ip_config(Dict{{"method", 1LL}})->method == "ppp");
    CHECK(!ip_config(Dict{}) && !ip_config(Dict{{"method", 0LL}}) && ip_mtu(Dict{}) == 0);
    CHECK(sim_state(8, LockNone, 0) == "ready" && sim_state(ModemLocked, LockSimPin, 0) == "pin");
    CHECK(sim_state(ModemLocked, LockSimPuk, 0) == "puk" && sim_state(ModemLocked, 5, 0) == "locked");
    CHECK(sim_state(ModemFailed, 0, FailedSimMissing) == "absent" && sim_state(ModemFailed, 0, FailedSimError) == "error");
    CHECK(state_name(ModemFailed) == "failed" && state_name(ModemLocked) == "locked" && state_name(ModemDisabled) == "disabled");
    CHECK(state_name(ModemEnabling) == "enabling" && state_name(ModemRegistered) == "registered" && state_name(11) == "connected");
    CHECK(state_name(0) == "unknown" && state_name(12) == "unknown" && state_name(-2) == "unknown");
    CHECK(service_stage("registered on 4G", 41'234'567'890ns) == "to service: registered on 4G at 41.23 s");
    CHECK(service_stage("Enable asked", 7'006'000'000ns) == "to service: Enable asked at 7.01 s");
    CHECK(rat(0) == "");
    CHECK(rat(1u << 1) == "2G");
    CHECK(rat(1u << 4) == "2G");
    CHECK(rat((1u << 5) | (1u << 9)) == "3G");
    CHECK(rat(1u << 14) == "4G");
    CHECK(rat((1u << 14) | (1u << 15)) == "5G");
    CHECK(bars(0) == 0 && bars(1) == 1 && bars(49) == 2 && bars(70) == 3 && bars(100) == 4);
    CHECK(registered(1) && registered(5) && !registered(2) && !registered(3) && !registered(8));
    CHECK(call_state(CallRingingOut) == "alerting" && call_state(CallWaiting) == "incoming");
    CHECK(call_state(CallTerminated) == "ended" && call_state(CallUnknown) == "");
    CHECK(end_reason("in", false, true, 0) == "rejected");
    CHECK(end_reason("in", true, true, 0) == "hangup");
    CHECK(end_reason("out", false, false, ReasonRefusedOrBusy) == "busy");
    CHECK(end_reason("out", true, false, ReasonRefusedOrBusy) == "remote");
    CHECK(end_reason("in", false, false, 4) == "missed");
    CHECK(end_reason("out", true, false, ReasonAudioSetupFailed) == "failed");
    // A call the user answered that the modem then ended with an error
    // failed: it did not go unanswered.
    CHECK(end_reason("in", false, false, ReasonError, true) == "failed");
    CHECK(end_reason("in", false, false, ReasonAudioSetupFailed, true) == "failed");
    CHECK(end_reason("in", false, false, ReasonError) == "missed");
    CHECK(end_reason("in", false, false, 4, true) == "missed");
    CHECK(end_reason("in", false, true, ReasonError, true) == "rejected");
    // Off the network since the call began: an end ModemManager gives no
    // reason for was the network's, not the other party's.
    CHECK(end_reason("out", true, false, 0, false, true) == "dropped");
    CHECK(end_reason("in", true, false, 0, false, true) == "dropped");
    CHECK(end_reason("out", false, false, 0, false, true) == "dropped");
    CHECK(end_reason("in", false, false, 0, false, true) == "missed");
    CHECK(end_reason("out", true, true, 0, false, true) == "hangup");
    CHECK(end_reason("out", true, false, ReasonError, false, true) == "failed");
    CHECK(end_error(ReasonError).contains("error") && end_error(ReasonAudioSetupFailed).contains("audio"));
    CHECK(end_error(0).empty() && end_error(4).empty() && end_error(ReasonRefusedOrBusy).empty());
    tel::Call failed{.id = "c1", .state = "ended", .reason = "failed", .error = "answering failed: modem busy"};
    CHECK(failed.to_json().str("error") == "answering failed: modem busy");
    CHECK(!tel::Call{.id = "c2"}.to_json().find("error"));
    CHECK(sms_time("2026-11-09T10:20:30+08:00", 7) == 1794190830);
    CHECK(sms_time("2026-11-09T02:20:30Z", 7) == 1794190830);
    CHECK(sms_time("2026-11-09T10:20:30+08", 7) == 1794190830);
    CHECK(sms_time("2026-11-09T02:20:30.250", 7) == 1794190830);
    CHECK(sms_time("2026-11-09T07:50:30+0530", 7) == 1794190830);
    CHECK(sms_time("", 7) == 7 && sms_time("2026-11-09 10:20:30", 7) == 7 && sms_time("2026-11-09T10:20:30+x", 7) == 7);
    // Only times there are: no sign among the digits, every field in its range.
    CHECK(sms_time("2026--1-09T10:20:30Z", 7) == 7 && sms_time("2026-11-09T10:-1:30Z", 7) == 7 && sms_time("-026-11-09T10:20:30Z", 7) == 7);
    CHECK(sms_time("2026-13-09T10:20:30Z", 7) == 7 && sms_time("2026-11-45T10:20:30Z", 7) == 7 && sms_time("2026-11-09T24:20:30Z", 7) == 7);
    CHECK(sms_time("2026-11-09T10:20:30+24:00", 7) == 7 && sms_time("2026-11-09T10:20:30+08:60", 7) == 7);
    CHECK(sms_time("2016-12-31T23:59:60Z", 7) == 1483228800 && sms_time("2026-11-09T10:20:30-23:59", 7) == 1794305970);
    CHECK(delivery(0) == "delivered" && delivery(0x02) == "delivered" && delivery(0x21) == "" && delivery(0x41) == "failed");
    CHECK(delivery(0x62) == "failed" && delivery(0x100) == "" && delivery(0x205) == "failed" && delivery(0x305) == "");
    CHECK(stable_id('m', "") == "mcbf29ce484222325" && stable_id('m', "a") == stable_id('m', "a") && stable_id('m', "a") != stable_id('m', "b"));
    CHECK(sms_storage(1) == "sm" && sms_storage(2) == "me" && sms_storage(3) == "mt" && sms_storage(6) == "ta");
    CHECK(sms_storage(0) == "none" && sms_storage(7) == "none" && sms_storage(-1) == "none");
    // SIGUSR1 is 10, SIGUSR2 12: bits 9 and 11 of SigCgt.
    std::string patched = "Name:\tModemManager\nSigIgn:\t0000000000001000\nSigCgt:\t0000000000014a02\nCapEff:\t0\n";
    CHECK(catches(patched, SIGUSR1) && catches(patched, SIGUSR2) && catches(patched, SIGTERM) && !catches(patched, SIGPIPE));
    std::string stock = "Name:\tModemManager\nSigCgt:\t0000000000014002\n";
    CHECK(!catches(stock, SIGUSR1) && !catches(stock, SIGUSR2) && catches(stock, SIGINT));
    CHECK(!catches("Name:\tx\n", SIGUSR1) && !catches("Name:\tx\nSigCgt:\tzz\n", SIGUSR1) && !catches(patched, 0));
}

static void test_ims() {
    using tel::ims_blame;
    using tel::ims_reading;
    CHECK(ims_reading(true, "registered\n").state == "registered");
    CHECK(ims_reading(true, " not-registered ").state == "not-registered");
    CHECK(ims_reading(true, "limited-registered").state == "limited-registered");
    auto bad = ims_reading(false, "ims-status: couldn't create client for the 'imsa' service\nmore");
    CHECK(bad.state.empty() && bad.error == "ims-status: couldn't create client for the 'imsa' service");
    CHECK(ims_reading(false, "registered").state.empty());
    CHECK(ims_reading(true, "Registered").state.empty() && ims_reading(true, "").error == "no answer");
    CHECK(ims_reading(false, "").error == "it failed");

    tel::Call out{.id = "c1", .dir = "out", .state = "ended", .reason = "remote"};
    CHECK(ims_blame(out, false, "4G", "not-registered") == "not-registered");
    CHECK(ims_blame(out, false, "5G", "registering") == "registering");
    CHECK(ims_blame(out, false, "4G", "limited-registered") == "limited-registered");
    CHECK(ims_blame(out, false, "4G", "registered").empty());
    CHECK(ims_blame(out, false, "4G", "").empty());
    // On 2G or 3G (the modem fell back) the call did not need IMS.
    CHECK(ims_blame(out, false, "2G", "not-registered").empty() && ims_blame(out, false, "3G", "not-registered").empty());
    CHECK(ims_blame(out, true, "4G", "not-registered").empty());
    auto with = [&](auto f) {
        tel::Call c = out;
        f(c);
        return ims_blame(c, false, "4G", "not-registered");
    };
    CHECK(with([](tel::Call& c) { c.reason = "failed"; }) == "not-registered");
    CHECK(with([](tel::Call& c) { c.reason = "hangup"; }).empty());
    CHECK(with([](tel::Call& c) { c.reason = "busy"; }).empty());
    CHECK(with([](tel::Call& c) { c.connected = 5; }).empty());
    CHECK(with([](tel::Call& c) { c.emergency = true; }).empty());
    CHECK(with([](tel::Call& c) { c.dir = "in"; c.reason = "missed"; }).empty());
    tel::Call failed{.id = "c1", .reason = "failed", .ims = "not-registered"};
    CHECK(failed.to_json().str("ims") == "not-registered" && !out.to_json().find("ims"));
}

// The IMS registration in the status: unknown where nothing reads it (the
// simulated modem until sim.ims says, ModemManager's without the program),
// the simulated modem's while it is on the network; sim.ims takes the
// program's words and unknown.
static void test_ims_status() {
    CHECK(tel::valid_ims("registered") && tel::valid_ims("limited-registered") && tel::valid_ims("unknown"));
    CHECK(!tel::valid_ims("") && !tel::valid_ims("Registered") && !tel::valid_ims("limited"));
    tel::Loop loop;
    std::vector<json::Value> events;
    tel::Service svc("", [&](const json::Value& ev) { events.push_back(ev); }, apn_db());
    tel::SimModem sim(loop, svc.events(), network());
    svc.attach(&sim, &sim);
    auto ims = [&] { return svc.handle("status", json::Object{})->str("ims"); };
    CHECK(ims() == "unknown" && tel::Status{}.ims == "unknown");
    CHECK(svc.handle("sim.ims", json::Object{{"state", "registered"}}).has_value() && ims() == "registered");
    CHECK(!events.empty() && events.back().find("status")->str("ims") == "registered");
    CHECK(svc.handle("radio.set", json::Object{{"on", false}}).has_value() && ims() == "unknown");
    CHECK(svc.handle("radio.set", json::Object{{"on", true}}).has_value() && ims() == "registered");
    CHECK(svc.handle("sim.ims", json::Object{{"state", "limited-registered"}}).has_value() && ims() == "limited-registered");
    CHECK(!svc.handle("sim.ims", json::Object{{"state", "volte"}}) && ims() == "limited-registered");
    CHECK(svc.handle("sim.ims", json::Object{{"state", "unknown"}}).has_value() && ims() == "unknown");
    CHECK(events.back().find("status")->str("ims") == "unknown");
#ifdef TEL_MODEMMANAGER
    tel::MmModem mm(loop, svc.events());
    CHECK(mm.status().ims == "unknown");
#endif
}

// stop from a timer ends run there, not after the next wait for a timer or
// a descriptor.
static void test_loop() {
    int p[2];
    CHECK(::pipe(p) == 0 && ::write(p[1], "x", 1) == 1);
    tel::Loop loop;
    bool read = false;
    loop.watch(p[0], [&] { read = true; loop.stop(); });
    loop.after(0ms, [&] { loop.stop(); });
    loop.run();
    CHECK(!read);
    ::close(p[0]);
    ::close(p[1]);

    // A timer is waited for, not polled for in its last millisecond.
    tel::Loop timed;
    timed.after(20ms, [&] { timed.stop(); });
    timed.run();
    CHECK(timed.turns() <= 2);
}

// A connection the server has no descriptor for (EMFILE) keeps the
// listening socket readable: the server leaves it alone 100 ms at a time
// instead of turning the loop at full speed, says so once until it takes
// a connection again, and takes the waiting ones once descriptors free up.
// The server runs in a child, whose descriptor limit the test lowers.
static void test_server_out_of_descriptors() {
    auto dir = std::filesystem::temp_directory_path() / std::format("telephonyd-nofile-{}", ::getpid());
    std::filesystem::create_directories(dir);
    const std::string path = (dir / "s.sock").string(), journal = (dir / "journal").string();
    pid_t pid = ::fork();
    if (pid == 0) {
        int log = ::open(journal.c_str(), O_WRONLY | O_CREAT | O_TRUNC | O_CLOEXEC, 0600);
        if (log < 0 || ::dup2(log, STDERR_FILENO) < 0) ::_exit(10);
        ::close(log);
        tel::Loop loop;
        int connected = 0, gone = 0;
        tel::Server srv(
            loop, [](const std::string&, const json::Value&, tel::Server::Reply r, std::uint64_t) { r(json::Value(json::Object{})); },
            [&](std::uint64_t) {
                if (++gone == connected) loop.stop();
            });
        if (!srv.listen(path)) ::_exit(11);
        // Room for eight more descriptors.
        int top = -1;
        std::vector<int> probes;
        for (int i = 0; i < 8; ++i) probes.push_back(top = ::open("/dev/null", O_RDONLY | O_CLOEXEC));
        for (int fd : probes) ::close(fd);
        rlimit lim{};
        if (top < 0 || ::getrlimit(RLIMIT_NOFILE, &lim) < 0) ::_exit(12);
        lim.rlim_cur = static_cast<rlim_t>(top) + 1;
        if (::setrlimit(RLIMIT_NOFILE, &lim) < 0) ::_exit(12);
        sockaddr_un a{};
        a.sun_family = AF_UNIX;
        std::strcpy(a.sun_path, path.c_str());
        // Until something stops the loop, or for `limit` at most.
        int runs = 0;
        auto run_for = [&](std::chrono::milliseconds limit) {
            int run = ++runs;
            loop.after(limit, [&, run] {
                if (runs == run) loop.stop();
            });
            loop.run();
        };
        for (int episode = 0; episode < 2; ++episode) {
            std::vector<int> fds;
            for (int fd; (fd = ::socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC | SOCK_NONBLOCK, 0)) >= 0; ++connected) {
                fds.push_back(fd);
                if (::connect(fd, reinterpret_cast<sockaddr*>(&a), sizeof(a)) < 0) ::_exit(13);
            }
            if (errno != EMFILE || fds.empty()) ::_exit(13);
            const std::string ask = "{\"id\":1,\"method\":\"x\"}\n";
            if (::send(fds[0], ask.data(), ask.size(), MSG_NOSIGNAL) != static_cast<ssize_t>(ask.size())) ::_exit(14);
            // 3: the loop spun on the connection it could not take.
            auto before = loop.turns();
            run_for(200ms);
            if (auto turns = loop.turns() - before; turns > 20) {
                std::println(stderr, "test: {} turns of the loop in 200 ms", turns);
                ::_exit(3);
            }
            // 4: the first connection was not taken and answered once the others went.
            for (size_t i = 1; i < fds.size(); ++i) ::close(fds[i]);
            std::string got;
            loop.watch(fds[0], [&] {
                char buf[256];
                for (ssize_t n; (n = ::recv(fds[0], buf, sizeof(buf), MSG_DONTWAIT)) > 0;) got.append(buf, static_cast<size_t>(n));
                if (got.contains('\n')) loop.stop();
            });
            run_for(2s);
            loop.unwatch(fds[0]);
            if (!got.contains("\"ok\":true")) ::_exit(4);
            // 5: not every connection was taken and its end seen.
            ::close(fds[0]);
            if (gone != connected) run_for(2s);
            if (gone != connected) ::_exit(5);
        }
        ::_exit(0);
    }
    int status = 0;
    pid_t r = 0;
    for (auto end = std::chrono::steady_clock::now() + 30s; (r = ::waitpid(pid, &status, WNOHANG)) == 0 && std::chrono::steady_clock::now() < end;)
        std::this_thread::sleep_for(10ms);
    if (r == 0) {
        ::kill(pid, SIGKILL);
        ::waitpid(pid, &status, 0);
    }
    std::stringstream ss;
    ss << std::ifstream(journal).rdbuf();
    const std::string said = ss.str();
    int lines = 0;
    for (size_t at = 0; (at = said.find("cannot accept connections: Too many open files", at)) != std::string::npos; ++at) ++lines;
    bool ok = r == pid && WIFEXITED(status) && WEXITSTATUS(status) == 0;
    if (!ok || lines != 2) std::println(stderr, "a server out of descriptors: child status {}, {} journal lines:\n{}", status, lines, said);
    CHECK(ok);
    CHECK(lines == 2);
    std::filesystem::remove_all(dir);
}

#ifdef TEL_SYSTEMD
// The NOTIFY_SOCKET systemd gives the process it runs: here the test's own.
class FakeSystemd {
public:
    FakeSystemd() : dir_(temp_dir()) {
        const std::string path = dir_ + "/notify";
        sock_ = ::socket(AF_UNIX, SOCK_DGRAM | SOCK_CLOEXEC | SOCK_NONBLOCK, 0);
        sockaddr_un a{};
        a.sun_family = AF_UNIX;
        std::strcpy(a.sun_path, path.c_str());
        CHECK(sock_ >= 0 && ::bind(sock_, reinterpret_cast<sockaddr*>(&a), sizeof(a)) == 0);
        ::setenv("NOTIFY_SOCKET", path.c_str(), 1);
    }
    ~FakeSystemd() {
        ::unsetenv("NOTIFY_SOCKET");
        ::close(sock_);
        std::filesystem::remove_all(dir_);
    }
    FakeSystemd(const FakeSystemd&) = delete;
    FakeSystemd& operator=(const FakeSystemd&) = delete;
    int fd() const { return sock_; }
    // What has come since the last look.
    std::vector<std::string> told() const {
        std::vector<std::string> got;
        char buf[256];
        for (ssize_t n; (n = ::recv(sock_, buf, sizeof(buf), 0)) >= 0;) got.emplace_back(buf, static_cast<size_t>(n));
        return got;
    }
    // The pets that have come since the last look; -1 when anything else came.
    long pets() const {
        auto got = told();
        return std::ranges::all_of(got, [](const std::string& m) { return m == "WATCHDOG=1"; }) ? static_cast<long>(got.size()) : -1;
    }

private:
    std::string dir_;
    int sock_ = -1;
};
#endif

// systemd counts the unit's automatic restarts over the whole boot, so its
// RestartSteps= kept each restart after a few crashes at 30 s, however far
// apart: once the loop has run a minute, telephonyd has systemd count them
// from naught again, once, through the NOTIFY_SOCKET systemd gives it.
static void test_restart_reset() {
#ifdef TEL_SYSTEMD
    FakeSystemd systemd;
    tel::Loop loop;
    tel::reset_restarts_when_steady(loop);
    loop.advance(59s);
    CHECK(systemd.told().empty());
    loop.advance(1s);
    CHECK(systemd.told() == std::vector<std::string>{"RESTART_RESET=1"});
    loop.advance(24h);
    CHECK(systemd.told().empty());
#endif
}

// A telephonyd held up (a handler that never returns) kept its process and
// its socket, so no calls, emergency calls too, until the phone restarted.
// It pets systemd's watchdog from the loop's turn: at most once a beat (a
// quarter of WATCHDOG_USEC), none while a timer or handler holds the loop
// up, and only when systemd watches this very process.
static void test_watchdog() {
#ifdef TEL_SYSTEMD
    FakeSystemd systemd;
    auto turn = [](tel::Loop& loop) {
        loop.after(0ms, [&loop] { loop.stop(); });
        loop.run();
    };
    const std::string me = std::to_string(::getpid());

    // Off: no WATCHDOG_USEC (the Shell's own telephonyd, on the developer
    // machine and in the selftest), a bad one, or a WATCHDOG_PID not this
    // process's (inherited from a Shell systemd watches).
    const std::pair<const char*, std::string> off[] = {{nullptr, me}, {"0", me}, {"sixty", me}, {"60000000", "1"}, {"60000000", "x"}};
    for (const auto& [usec, pid] : off) {
        if (usec) ::setenv("WATCHDOG_USEC", usec, 1);
        else ::unsetenv("WATCHDOG_USEC");
        ::setenv("WATCHDOG_PID", pid.c_str(), 1);
        tel::Loop loop;
        tel::pet_watchdog(loop);
        for (int i = 0; i < 8; ++i) {
            turn(loop);
            loop.advance(15s);
        }
        CHECK(systemd.told().empty());
    }

    // On, WatchdogSec=60s: beats of 15 s, on the clock's whole 15 s.
    ::setenv("WATCHDOG_USEC", "60000000", 1);
    ::setenv("WATCHDOG_PID", me.c_str(), 1);
    tel::Loop loop;
    tel::pet_watchdog(loop);
    loop.advance(std::chrono::ceil<std::chrono::milliseconds>(15s - loop.now().time_since_epoch() % 15s));
    CHECK(systemd.pets() == 0);
    turn(loop);
    CHECK(systemd.pets() == 1);
    // 20 turns in the same beat.
    for (int i = 0; i < 10; ++i) {
        loop.advance(1s);
        turn(loop);
        turn(loop);
    }
    CHECK(systemd.pets() == 0);
    // The next beat with no turn yet, then its first turn.
    loop.advance(5s);
    CHECK(systemd.pets() == 0);
    turn(loop);
    CHECK(systemd.pets() == 1);
    // Three beats with no turn: one pet at the next turn.
    loop.advance(45s);
    turn(loop);
    CHECK(systemd.pets() == 1);
    // A timer holding the loop up for a minute and a half while the timers
    // due meanwhile run (as a timer petting on its own would).
    loop.after(0ms, [&] {
        for (int i = 0; i < 6; ++i) {
            loop.advance(15s);
            CHECK(systemd.pets() == 0);
        }
        loop.stop();
    });
    loop.run();
    CHECK(systemd.pets() == 0);
    turn(loop);
    CHECK(systemd.pets() == 1);

    // In real time, beats of 50 ms: the loop with nothing else to do wakes
    // for them itself; a handler held up for 6 beats (as a thread petting
    // on its own would go on) has none; let go, they come again.
    ::setenv("WATCHDOG_USEC", "200000", 1);
    tel::Loop live;
    tel::pet_watchdog(live);
    int runs = 0;
    auto pets_within = [&](std::chrono::milliseconds limit, long want) {
        int run = ++runs;
        long got = 0;
        live.watch(systemd.fd(), [&] {
            if (long n = systemd.pets(); n < 0) got = -1000;
            else got += n;
            if (got >= want || got < 0) live.stop();
        });
        live.after(limit, [&, run] {
            if (runs == run) live.stop();
        });
        live.run();
        live.unwatch(systemd.fd());
        return got;
    };
    CHECK(pets_within(5s, 3) >= 3);
    int p[2];
    CHECK(::pipe(p) == 0 && ::write(p[1], "x", 1) == 1);
    long held = -1;
    live.watch(p[0], [&] {
        live.unwatch(p[0]);
        systemd.told();
        std::this_thread::sleep_for(300ms);
        held = systemd.pets();
        live.stop();
    });
    live.run();
    CHECK(held == 0);
    CHECK(pets_within(5s, 1) >= 1);
    ::close(p[0]);
    ::close(p[1]);
    ::unsetenv("WATCHDOG_USEC");
    ::unsetenv("WATCHDOG_PID");
#endif
}

// The socket is open to the group telephonyd runs as (phone-telephonyd on
// a phone, its unit's Group=), so phone-smsd, of that group, reaches it as
// a user of its own; to nobody else but root (docs/17 §5.8).
static void test_server_socket_mode() {
    tel::Loop loop;
    std::string dir = temp_dir();
    std::string sock = (std::filesystem::path(dir) / "telephonyd.sock").string();
    {
        tel::Server srv(loop, [](const std::string&, const json::Value&, tel::Server::Reply r, std::uint64_t) {
            r(json::Value(json::Object{}));
        });
        CHECK(srv.listen(sock).has_value());
        struct stat st {};
        CHECK(::stat(sock.c_str(), &st) == 0 && S_ISSOCK(st.st_mode));
        CHECK((st.st_mode & 07777) == 0660);
    }
    std::filesystem::remove_all(dir);
}

// Clients that read none of their answers (the weekly fuzz run 47835726635
// hung in the server's write) do not stop the loop: another client is
// still answered, a silent client's requests wait unread while its answers
// do, and a subscribed client that falls 4 MiB behind on events is
// dropped. The server runs in a child, so that a server waiting for a
// client fails the test instead of hanging it.
static void test_server_silent_client() {
    auto dir = std::filesystem::temp_directory_path() / std::format("telephonyd-silent-{}", ::getpid());
    std::filesystem::create_directories(dir);
    const std::string path = (dir / "s.sock").string();
    pid_t pid = ::fork();
    if (pid == 0) {
        tel::Loop loop;
        tel::Server* server = nullptr;
        tel::Server srv(loop, [&](const std::string& method, const json::Value&, tel::Server::Reply r, std::uint64_t) {
            if (method == "burst")
                for (int i = 0; i < 80; ++i) server->broadcast(json::Object{{"event", "x"}, {"pad", std::string(64 << 10, 'x')}});
            r(json::Value(json::Object{}));
        });
        server = &srv;
        if (!srv.listen(path)) ::_exit(10);
        auto dial = [&] {
            int fd = ::socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC | SOCK_NONBLOCK, 0);
            sockaddr_un a{};
            a.sun_family = AF_UNIX;
            std::strcpy(a.sun_path, path.c_str());
            if (fd < 0 || ::connect(fd, reinterpret_cast<sockaddr*>(&a), sizeof(a)) < 0) ::_exit(11);
            return fd;
        };
        auto ask = [](int fd, std::string_view req) {
            if (::send(fd, req.data(), req.size(), MSG_NOSIGNAL) != static_cast<ssize_t>(req.size())) ::_exit(12);
        };
        int silent = dial(), deaf = dial(), other = dial();
        ask(deaf, "{\"id\":1,\"method\":\"subscribe\"}\n");
        // Each empty line is answered with an error.
        const std::string flood(1'000'000, '\n');
        size_t sent = 0;
        int still = 0, asked = 0;
        std::string got;
        int code = 2;
        std::function<void()> pump = [&] {
            size_t before = sent;
            for (ssize_t n; sent < flood.size() &&
                            (n = ::send(silent, flood.data() + sent, flood.size() - sent, MSG_DONTWAIT | MSG_NOSIGNAL)) > 0;)
                sent += static_cast<size_t>(n);
            still = sent == before ? still + 1 : 0;
            if (still >= 20 && asked == 0) {
                ask(other, "{\"id\":1,\"method\":\"x\"}\n");
                asked = 1;
            }
            char buf[4096];
            for (ssize_t n; (n = ::recv(other, buf, sizeof(buf), MSG_DONTWAIT)) > 0;) got.append(buf, static_cast<size_t>(n));
            if (asked == 1 && got.find("\"id\":1") != std::string::npos) {
                ask(other, "{\"id\":2,\"method\":\"burst\"}\n");
                asked = 2;
            }
            if (asked == 2 && got.find("\"id\":2") != std::string::npos) {
                code = 0;
                loop.stop();
                return;
            }
            loop.after(1ms, pump);
        };
        loop.after(0ms, pump);
        loop.after(10s, [&] { loop.stop(); });
        loop.run();
        // 3: the server read every request of the silent client.
        if (code == 0 && sent == flood.size()) code = 3;
        // 4: the deaf client was not dropped: the answers it holds, then the end.
        auto ends = [](int fd) {
            for (auto end = std::chrono::steady_clock::now() + 2s; std::chrono::steady_clock::now() < end;) {
                char buf[65536];
                ssize_t n = ::recv(fd, buf, sizeof(buf), MSG_DONTWAIT);
                if (n == 0 || (n < 0 && errno != EAGAIN && errno != EWOULDBLOCK)) return true;
                if (n < 0) std::this_thread::sleep_for(1ms);
            }
            return false;
        };
        if (code == 0 && !ends(deaf)) code = 4;
        // 5: the silent client was dropped: its requests were only to wait.
        if (code == 0 && ends(silent)) code = 5;
        ::_exit(code);
    }
    int status = 0;
    pid_t r = 0;
    for (auto end = std::chrono::steady_clock::now() + 30s; (r = ::waitpid(pid, &status, WNOHANG)) == 0 && std::chrono::steady_clock::now() < end;)
        std::this_thread::sleep_for(10ms);
    if (r == 0) {
        ::kill(pid, SIGKILL);
        ::waitpid(pid, &status, 0);
        std::println(stderr, "the server stood still behind a client that reads nothing");
    } else if (!WIFEXITED(status) || WEXITSTATUS(status) != 0) {
        // 2: the other client had no answer in 10 s; 3-5 above.
        std::println(stderr, "clients that read nothing: child status {}", status);
    }
    CHECK(r == pid && WIFEXITED(status) && WEXITSTATUS(status) == 0);
    std::filesystem::remove_all(dir);
}

// The IMS registration program, run off the loop.
static void test_run_program() {
    std::filesystem::path dir = temp_dir();
    auto script = [&](const char* name, const std::string& body) {
        auto p = dir / name;
        std::ofstream(p) << "#!/bin/sh\n" << body << "\n";
        std::filesystem::permissions(p, std::filesystem::perms::owner_all);
        return p.string();
    };
    auto pidfile = [&](const char* name) { return (dir / name).string() + ".pid"; };
    // The pids a script wrote to its file, once it has (none after 5 s).
    auto pids_in = [](const std::string& file) {
        std::vector<pid_t> pids;
        for (auto end = std::chrono::steady_clock::now() + 5s; pids.empty() && std::chrono::steady_clock::now() < end;) {
            std::this_thread::sleep_for(10ms);
            std::ifstream in(file);
            for (pid_t p; in >> p;)
                if (p > 0) pids.push_back(p);
        }
        return pids;
    };
    auto alive = [](pid_t pid) {
        std::string stat;
        std::getline(std::ifstream(std::format("/proc/{}/stat", pid)), stat);
        auto paren = stat.rfind(')');
        return paren != std::string::npos && paren + 2 < stat.size() && stat[paren + 2] != 'Z';
    };
    // What is killed still needs the CPU to go.
    auto gone = [&](pid_t pid) {
        for (auto end = std::chrono::steady_clock::now() + 5s; alive(pid); std::this_thread::sleep_for(10ms))
            if (std::chrono::steady_clock::now() > end) return false;
        return true;
    };
    struct Got {
        int calls = 0;
        bool ok = false, reaped = false;
        std::string out;
    };
    auto start = [](tel::Loop& loop, Got& got, const std::vector<std::string>& argv, std::chrono::milliseconds timeout) {
        tel::run_program(loop, argv, timeout, [&got](bool ok, std::string out) {
            ++got.calls;
            got.ok = ok;
            got.out = std::move(out);
        });
    };
    // Until done has come and nothing the run started (the guard neither) is
    // left to reap, or for 5 s.
    auto settle = [](tel::Loop& loop, Got& got) {
        std::function<void()> check = [&] {
            siginfo_t si{};
            got.reaped = got.calls && ::waitid(P_ALL, 0, &si, WEXITED | WNOHANG | WNOWAIT) < 0 && errno == ECHILD;
            if (got.reaped) return loop.stop();
            loop.after(10ms, check);
        };
        check();
        loop.after(5s, [&] { loop.stop(); });
        loop.run();
    };
    auto run = [&](const std::vector<std::string>& argv, std::chrono::milliseconds timeout) {
        tel::Loop loop;
        Got got;
        start(loop, got, argv, timeout);
        settle(loop, got);
        return got;
    };
    auto g = run({script("ok", "echo registered")}, 2s);
    CHECK(g.calls == 1 && g.reaped && g.ok && g.out == "registered\n");
    g = run({script("err", "echo \"no IMSA\" >&2; exit 1")}, 2s);
    CHECK(g.calls == 1 && g.reaped && !g.ok && g.out == "no IMSA\n");
    g = run({(dir / "missing").string()}, 2s);
    CHECK(g.calls == 1 && g.reaped && !g.ok && g.out.contains("missing"));
    // The output is cut at 4 KiB unless the caller takes more (the phone book).
    auto lots = script("lots", "i=0; while [ $i -lt 100 ]; do printf '%099d\\n' $i; i=$((i + 1)); done");
    g = run({lots}, 5s);
    CHECK(g.ok && g.out.size() == 4096);
    {
        tel::Loop loop;
        Got more;
        tel::run_program(loop, {lots}, 5s, [&more](bool ok, std::string out) { ++more.calls, more.ok = ok, more.out = std::move(out); }, 64 * 1024);
        settle(loop, more);
        CHECK(more.ok && more.out.size() == 10000);
    }

    // A program still running at the timeout ends with what it started. The
    // timeout comes on the loop's clock once the script has started its
    // child, however long that took.
    auto file = pidfile("hangs");
    tel::Loop hangs;
    Got got;
    start(hangs, got, {script("hangs", std::format("sleep 30 & echo $! > {0}.new && mv {0}.new {0}; wait; echo registered", file))}, 1h);
    auto pids = pids_in(file);
    hangs.advance(1h);
    settle(hangs, got);
    CHECK(got.calls == 1 && got.reaped && !got.ok && got.out == "it did not finish in time");
    CHECK(pids.size() == 1 && gone(pids[0]));

    // done comes at the timeout, not at the output's end: a child the kill
    // does not end at once (one stuck in the kernel; here one that left the
    // program's process group) keeps the output open.
    file = pidfile("escapes");
    tel::Loop escapes;
    got = {};
    start(escapes, got, {script("escapes", std::format("setsid sh -c 'echo $$ > {0}.new && mv {0}.new {0}; exec sleep 30' & wait", file))}, 1h);
    pids = pids_in(file);
    escapes.advance(1h);
    settle(escapes, got);
    CHECK(got.calls == 1 && got.reaped && !got.ok && got.out == "it did not finish in time");
    CHECK(pids.size() == 1);
    for (pid_t p : pids) ::kill(p, SIGKILL);

    // A program still running ends with telephonyd killed, and so does what
    // it started: restarted by phone-shell --services spawn, it left them
    // running.
    file = pidfile("stays");
    auto program = script("stays", std::format("sleep 30 & echo \"$$ $!\" > {0}.new && mv {0}.new {0}; wait", file));
    pid_t daemon = ::fork();
    if (daemon == 0) {
        tel::Loop loop;
        tel::run_program(loop, {program}, 60s, [](bool, std::string) {});
        loop.run();
        std::_Exit(0);
    }
    pids = pids_in(file);
    ::kill(daemon, SIGKILL);
    ::waitpid(daemon, nullptr, 0);
    CHECK(pids.size() == 2 && gone(pids[0]) && gone(pids[1]));
    for (pid_t p : pids)
        if (alive(p)) ::kill(p, SIGKILL);
    std::filesystem::remove_all(dir);
}

int main() {
    test_json();
    test_ims();
    test_ims_status();
    test_loop();
    test_restart_reset();
    test_watchdog();
    test_server_socket_mode();
    test_server_silent_client();
    test_server_out_of_descriptors();
    test_run_program();
    test_calls_and_sms();
    test_second_calls();
    test_emergency_makes_room();
    test_slow_network();
    test_hangup_in_every_state();
    test_slow_hangup();
    test_call_during_sms();
    test_numbers_out_of_range();
    test_dtmf();
    test_sim_emergency_numbers();
    test_sim_contacts();
    test_sms_pending();
    test_sms_sent_once();
    test_sms_legacy();
    test_log_import();
    test_log_import_two_digits();
    test_cell_broadcast();
    test_sms_data_and_class();
    test_blocked_call();
    test_sim_lock();
    test_sim_pin_settings();
    test_imei();
    test_radio();
    test_emergency_call_waits_for_the_radio();
    test_sim_card();
    test_uicc();
    test_uicc_arf();
    test_uicc_dir();
    test_uicc_ecc();
    test_uicc_mf();
    test_uicc_file();
    test_uicc_aram_file();
    test_uicc_locked();
    test_uicc_link();
    test_uicc_clients();
    test_callers();
    test_country_emergency_numbers();
    test_two_digit_emergency_numbers();
    test_last_network_said();
    test_located_emergency_numbers();
    test_located_fix_ends();
    test_located_in_parts_of_china();
    test_coverage();
    test_quiet();
    test_ussd();
    test_call_waiting();
    test_sim_network();
    test_country_and_nitz();
    test_apn_db();
    test_apn_store();
    test_apn_refusals();
    test_apn_overfull();
    test_damaged_state();
    test_state_not_written();
    test_storage_full();
    test_call_log_locked();
    test_radio_place_apns_locked();
    test_emergency_call_locked();
    test_emergency_call_directory_not_as_listed();
    test_state_numbers_out_of_range();
    test_apn_service();
    test_apn_plan();
    test_apn_roaming_ip_type();
    test_apn_plan_roaming();
    test_bearer_roles();
    test_mms_connect();
    test_data_roaming();
    test_modemmanager_values();
    test_modemmanager_refusals();
    test_board_modes();
    test_aidl_parcel();
    test_radio_values();
    test_android_radio();
    test_backends();
    test_contract();
    if (failures) {
        std::println(stderr, "{} check(s) failed", failures);
        return EXIT_FAILURE;
    }
    std::println("telephonyd tests passed");
}
