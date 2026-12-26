// The emergency numbers where the phone is. 112 and 911 always (3GPP TS
// 22.101 §10.1.1); the SIM's (EF_ECC) and the network's (its Emergency
// Number List, 3GPP TS 24.008 §10.5.3.13) while the backend gives them; and
// a country's own (120 in China, 999 in the United Kingdom), from
// emergency_table.hpp. The country is what the strongest clue says: the
// network the phone is registered on, else a network within reach (the
// modem's cell info: no SIM, a locked one, a network refusing it), else the
// last network seen (where the phone last was) or the country of the
// Shell's last position fix, whichever is the later, the fix only for
// kLocatedFor, else the region the user's language and formats follow (the
// Shell's). A number that is one country's emergency number is an ordinary
// call in another.
#pragma once

#include <string>
#include <string_view>
#include <vector>

namespace tel {

// How long a fix says where the phone is, in seconds: a day. The Shell
// takes none for this (only an app, the SOS or the network location
// service does), so the last may be hours old; one older than a day, with
// no network seen since, may be from before a flight, and the region (the
// user's home) is the better guess.
inline constexpr long long kLocatedFor = 24 * 3600;

struct EmergencyClues {
    std::vector<std::string> sim, network;
    // Mobile country codes, "" unknown: the network registered on, one
    // within reach, the last seen.
    std::string net_mcc, cell_mcc, last_mcc;
    // Unix seconds, 0 unknown: when the last network seen was last in
    // sight (registered on or within reach).
    long long last_seen = 0;
    // The country of the Shell's last fix (valid_located, "" none) and when
    // it was taken, in unix seconds; now, in the same.
    std::string located;
    long long located_at = 0, now = 0;
    std::string region;  // ISO 3166, "" unknown
};

struct EmergencyList {
    std::vector<std::string> numbers;
    // The table's country whose numbers are in, "" for none (the place's
    // country has none of its own, or nothing says where the phone is);
    // what said where: network | cell | last-network | located | region | "".
    std::string country, from;
    bool operator==(const EmergencyList&) const = default;
};

EmergencyList emergency_list(const EmergencyClues& clues);
// The table's country of a mobile country code, "" for another.
std::string_view emergency_country(std::string_view mcc);
// A country's own emergency numbers, none for one the table lacks.
std::vector<std::string> country_emergency_numbers(std::string_view iso);
// An ISO 3166 code: two capital letters, or "" for none.
bool valid_region(std::string_view region);
// The country of a fix (location.Country): an ISO 3166 code, or the ISO
// 3166-2 code of a part of China with emergency numbers of its own
// (CN-HK, CN-MO, CN-TW: the Shell's border table, drawn as China sees
// them, puts Taiwan in China), or "" for none.
bool valid_located(std::string_view located);

}  // namespace tel
