// Reads phone-telephonyd's files as it does when it starts (tools/cfuzz):
// the state directory's telephony.json, radio.json and the user's
// apns.json, each with its copy, and the simulated network's and the
// carriers' data files. What is read back is within the service's bounds;
// written out again it reads back the same; the requests that go on from
// it (a call log import, a new APN) still work. The input's first byte
// says which files there are, the rest is their bytes in that order,
// split at NULs. Built with KARIO_LIBFUZZER defined it is a libFuzzer
// target instead (make fuzz-libfuzzer).
#include <cmath>
#include <cstdint>
#include <cstdlib>
#include <filesystem>
#include <format>
#include <fstream>
#include <iostream>
#include <iterator>
#include <string>
#include <string_view>
#include <vector>

#include "apn.hpp"
#include "json.hpp"
#include "loop.hpp"
#include "modem.hpp"
#include "service.hpp"

namespace {

namespace fs = std::filesystem;

// The files, in the input's order: the state directory's first, then the
// simulated network (SimNetwork::parse) and the carriers' database
// (ApnDb::parse), read from the input itself.
constexpr const char* kFiles[] = {"telephony.json", "telephony.json.bak", "radio.json", "radio.json.bak", "apns.json", "apns.json.bak"};
constexpr size_t kNetwork = 6, kDb = 7, kParts = 8;

// Service's bounds (service.cpp): the call log, what phone-smsd has not
// taken, and the integers a double holds exactly.
constexpr size_t max_log = 200, max_pending = 1000;
constexpr double max_exact = 9007199254740992.0;

std::string answer(tel::Service& svc, const char* method, const json::Value& params = json::Object{}) {
    auto r = svc.handle(method, params);
    return r ? json::dump(*r) : "error: " + r.error();
}

// The carriers the user's apns.json (or its copy) keeps, as SIMs.
std::vector<tel::SimId> carriers(const std::vector<std::string>& texts) {
    std::vector<tel::SimId> out;
    for (const auto& t : texts) {
        auto v = json::parse(t);
        const json::Value* cs = v ? v->find("carriers") : nullptr;
        if (!cs || !cs->is_object()) continue;
        for (const auto& [key, e] : std::get<json::Object>(*cs)) {
            if (key.size() < 5 || key.size() > 6 || key.find_first_not_of("0123456789") != std::string::npos) continue;
            if (out.size() < 8) out.push_back(tel::SimId{key.substr(0, 3), key.substr(3)});
        }
    }
    return out;
}

std::string apn_lists(const tel::ApnStore& store, const tel::ApnDb& db, const std::vector<tel::SimId>& sims) {
    std::string out;
    for (const auto& s : sims) out += json::dump(store.list(db, s).to_json()) + "\n";
    return out;
}

// What is wrong with the log's answer, "" if nothing is.
std::string check_log(const std::string& log) {
    auto v = json::parse(log);
    if (!v || !v->is_array()) return "log: not an array: " + log;
    const auto& a = std::get<json::Array>(*v);
    if (a.size() > max_log) return std::format("log: {} entries, more than {}", a.size(), max_log);
    for (const auto& e : a)
        for (const char* k : {"at", "duration"}) {
            double d = e.num(k, -1);
            if (!(d >= 0 && d <= max_exact) || d != std::floor(d)) return std::format("log: {} {} is not a time", k, d);
        }
    return "";
}

// serve says what went wrong, "" if nothing did.
std::string serve(std::string_view input) {
    if (input.empty()) return "";
    unsigned mask = static_cast<unsigned char>(input[0]);
    std::vector<std::string> part(kParts);
    std::string_view rest = input.substr(1);
    for (size_t i = 0; i < kParts && !rest.empty(); ++i) {
        size_t nul = rest.find('\0');
        part[i] = std::string(rest.substr(0, nul));
        rest = nul == std::string_view::npos ? std::string_view{} : rest.substr(nul + 1);
    }
    const char* tmp = std::getenv("TMPDIR");
    std::string dir = std::string(tmp && *tmp ? tmp : "/tmp") + "/telephonyd-state-XXXXXX";
    if (!::mkdtemp(dir.data())) {
        std::perror("mkdtemp");
        std::abort();
    }
    for (size_t i = 0; i < std::size(kFiles); ++i)
        if (mask & (1u << i)) std::ofstream(fs::path(dir) / kFiles[i], std::ios::binary) << part[i];

    std::string fault;
    tel::SimNetwork net;
    if (mask & (1u << kNetwork))
        if (auto n = tel::SimNetwork::parse(part[kNetwork])) {
            net = std::move(*n);
            if (net.nitz && (std::abs(net.nitz->offset) > 24 * 60 || std::abs(net.nitz->dst) > 24 * 60))
                fault = std::format("sim-network: NITZ offset {} and DST {} minutes", net.nitz->offset, net.nitz->dst);
        }
    tel::ApnDb db;
    if (mask & (1u << kDb))
        if (auto d = tel::ApnDb::parse(part[kDb])) db = std::move(*d);

    std::string log, pending, legacy;
    {
        tel::Loop loop;
        tel::Service svc(dir, [](const json::Value&) {}, db);
        tel::SimModem sim(loop, svc.events(), net);
        svc.attach(&sim, &sim);
        if (fault.empty()) fault = check_log(answer(svc, "log"));
        if (auto p = json::parse(answer(svc, "sms.pending")); fault.empty() && (!p || !p->is_array() || std::get<json::Array>(*p).size() > max_pending))
            fault = "sms.pending: not an array of at most " + std::to_string(max_pending);
        for (const char* m : {"status", "apn.list", "sms.legacy"})
            if (std::string a = answer(svc, m); fault.empty() && a.starts_with("error: ")) fault = std::format("{}: {}", m, a);
        json::Value entry = json::Object{{"number", "13800000001"}, {"dir", "in"}, {"result", "missed"}, {"at", 1700000000}, {"duration", 0}};
        auto ids = svc.handle("log.import", json::Object{{"entries", json::Array{entry}}});
        if (fault.empty() && !ids) fault = "log.import: " + ids.error();
        log = answer(svc, "log"), pending = answer(svc, "sms.pending"), legacy = answer(svc, "sms.legacy");
        if (fault.empty()) fault = check_log(log);
    }
    if (fault.empty()) {
        tel::Service svc(dir, [](const json::Value&) {}, db);
        if (std::string again = answer(svc, "log"); again != log) fault = "the call log read back otherwise:\n" + log + "\n" + again;
        else if (again = answer(svc, "sms.pending"); again != pending) fault = "sms.pending read back otherwise:\n" + pending + "\n" + again;
        else if (again = answer(svc, "sms.legacy"); again != legacy) fault = "sms.legacy read back otherwise:\n" + legacy + "\n" + again;
    }

    const std::string apns = (fs::path(dir) / "apns.json").string();
    auto sims = carriers({part[4], part[5]});
    if (fault.empty() && !sims.empty()) {
        std::string lists;
        {
            tel::ApnStore store(apns);
            for (const auto& s : sims) {
                auto id = store.save(db, s, tel::Apn{.name = "Fuzz", .apn = "fuzz.example", .types = {"default"}}, false);
                if (id && (id->size() < 2 || (*id)[0] != 'u')) fault = "a new APN's id: " + *id;
            }
            lists = apn_lists(store, db, sims);
        }
        if (std::string again = apn_lists(tel::ApnStore(apns), db, sims); fault.empty() && again != lists)
            fault = "the APNs read back otherwise:\n" + lists + again;
    }
    std::error_code ec;
    fs::remove_all(dir, ec);
    return fault;
}

}  // namespace

#ifdef KARIO_LIBFUZZER
extern "C" int LLVMFuzzerTestOneInput(const uint8_t* data, size_t size) {
    if (auto fault = serve(std::string_view(reinterpret_cast<const char*>(data), size)); !fault.empty()) {
        std::cerr << fault << "\n";
        std::abort();
    }
    return 0;
}
#else
int main() {
    std::string input{std::istreambuf_iterator<char>(std::cin), std::istreambuf_iterator<char>()};
    if (auto fault = serve(input); !fault.empty()) {
        std::cerr << fault << "\n";
        return 3;
    }
}
#endif
