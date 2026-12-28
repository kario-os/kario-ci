#include "emergency.hpp"

#include <algorithm>
#include <ranges>
#include <utility>

#include "emergency_table.hpp"
#include "modem.hpp"

namespace tel {

namespace {

bool listed(std::string_view list, std::string_view item) {
    return std::ranges::contains(list | std::views::split(' '), item, [](auto w) { return std::string_view(w); });
}

const EmergencyCountry* by_iso(std::string_view iso) {
    auto it = std::ranges::find(kEmergencyCountries, iso, &EmergencyCountry::iso);
    return iso.empty() || it == std::end(kEmergencyCountries) ? nullptr : &*it;
}

// The parts of China whose services answer numbers of their own, by their
// ISO 3166-2 codes, and their networks' mobile country code, whose
// numbers the table has: a fix there gets those, never China's.
constexpr std::pair<std::string_view, std::string_view> kSubdivisions[] = {{"CN-HK", "454"}, {"CN-MO", "455"}, {"CN-TW", "466"}};

std::string_view subdivision_mcc(std::string_view code) {
    auto it = std::ranges::find(kSubdivisions, code, &std::pair<std::string_view, std::string_view>::first);
    return it == std::end(kSubdivisions) ? std::string_view() : it->second;
}

}  // namespace

bool valid_region(std::string_view region) {
    return region.empty() || (region.size() == 2 && std::ranges::all_of(region, [](char c) { return c >= 'A' && c <= 'Z'; }));
}

bool valid_located(std::string_view located) { return valid_region(located) || !subdivision_mcc(located).empty(); }

std::string_view emergency_country(std::string_view mcc) {
    if (mcc.size() != 3) return {};
    for (const auto& c : kEmergencyCountries)
        if (listed(c.mccs, mcc)) return c.iso;
    return {};
}

std::vector<std::string> country_emergency_numbers(std::string_view iso) {
    std::vector<std::string> out;
    if (const EmergencyCountry* c = by_iso(iso))
        for (auto w : c->numbers | std::views::split(' ')) out.emplace_back(std::string_view(w));
    return out;
}

EmergencyList emergency_list(const EmergencyClues& clues) {
    EmergencyList out;
    // A fix taken after now is from before the clock was set back: how old
    // it is nobody knows.
    bool fix = !clues.located.empty() && valid_located(clues.located) && clues.located_at <= clues.now && clues.now - clues.located_at < kLocatedFor;
    for (auto [mcc, from] : {std::pair{&clues.net_mcc, "network"}, {&clues.cell_mcc, "cell"}, {&clues.last_mcc, "last-network"}})
        if (!mcc->empty() && valid_mcc(*mcc) && (mcc != &clues.last_mcc || !fix || clues.last_seen > clues.located_at)) {
            out.from = from;
            out.country = emergency_country(*mcc);
            break;
        }
    if (out.from.empty() && fix) {
        out.from = "located";
        if (auto mcc = subdivision_mcc(clues.located); !mcc.empty())
            out.country = emergency_country(mcc);
        else if (by_iso(clues.located))
            out.country = clues.located;
    }
    if (out.from.empty() && !clues.region.empty() && valid_region(clues.region)) {
        out.from = "region";
        if (by_iso(clues.region)) out.country = clues.region;
    }
    auto add = [&](const std::vector<std::string>& numbers) {
        for (const auto& n : numbers)
            if (std::ranges::find(out.numbers, n) == out.numbers.end()) out.numbers.push_back(n);
    };
    add({"112", "911"});
    add(clues.sim);
    add(clues.network);
    add(country_emergency_numbers(out.country));
    return out;
}

}  // namespace tel
