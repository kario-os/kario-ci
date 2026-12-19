// The emergency numbers where the phone is. 112 and 911 always (3GPP TS
// 22.101 §10.1.1); the SIM's (EF_ECC) and the network's (its Emergency
// Number List, 3GPP TS 24.008 §10.5.3.13) while the backend gives them; and
// a country's own (120 in China, 999 in the United Kingdom), from
// emergency_table.hpp. The country is what the strongest clue says: the
// network the phone is registered on, else a network within reach (the
// modem's cell info: no SIM, a locked one, a network refusing it), else the
// last network seen (where the phone last was), else the region the user's
// language and formats follow (the Shell's). A number that is one
// country's emergency number is an ordinary call in another.
#pragma once

#include <string>
#include <string_view>
#include <vector>

namespace tel {

struct EmergencyClues {
    std::vector<std::string> sim, network;
    // Mobile country codes, "" unknown: the network registered on, one
    // within reach, the last seen.
    std::string net_mcc, cell_mcc, last_mcc;
    std::string region;  // ISO 3166, "" unknown
};

struct EmergencyList {
    std::vector<std::string> numbers;
    // The table's country whose numbers are in, "" for none (the place's
    // country has none of its own, or nothing says where the phone is);
    // what said where: network | cell | last-network | region | "".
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

}  // namespace tel
