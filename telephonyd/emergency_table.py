#!/usr/bin/env python3
"""Write telephonyd/src/emergency_table.hpp: each country's own emergency
numbers (those beyond 112 and 911, which every phone places) and its mobile
country codes, for emergency.cpp.

Numbers come from Android's emergency number database (AOSP
platform/packages/services/Telephony, ecc/input/eccdata.txt, Apache-2.0
like Kario), mobile country codes from shell/regions.json (ITU-T E.212,
shell/regions.py). Of Android's numbers only those it places as emergency
calls are taken (not routing: NORMAL, which go out as ordinary calls), of 3
to 6 digits: Kario dials nothing shorter, and the SIM's list (EF_ECC) holds
nothing longer. Kario adds ADDED. Run it again after Android's database
changes:

    python3 telephonyd/emergency_table.py eccdata.txt > telephonyd/src/emergency_table.hpp
"""
import json
import os
import re
import sys

HERE = os.path.dirname(os.path.abspath(__file__))

# Numbers Android's database lacks: China's road traffic accidents line, an
# emergency number there as 110, 119 and 120 are (owner, 2026-12-05).
ADDED = {"CN": ["122"]}
ALWAYS = {"112", "911"}


def countries(text):
    """(ISO 3166 code, numbers) for each country of eccdata.txt."""
    for body in re.findall(r"^countries \{\n(.*?)^\}", text, re.S | re.M):
        iso = re.search(r'iso_code: "(\w+)"', body).group(1)
        numbers = []
        for ecc in re.findall(r"eccs \{(.*?)\}", body, re.S):
            number = re.search(r'phone_number: "(\d+)"', ecc).group(1)
            routing = re.search(r"routing: (\w+)", ecc)
            if routing and routing.group(1) == "NORMAL":
                continue
            numbers.append(number)
        numbers.append(re.search(r'ecc_fallback: "(\d+)"', body).group(1))
        yield iso, numbers


def main():
    with open(sys.argv[1], encoding="utf-8") as f:
        ecc = dict(countries(f.read()))
    with open(os.path.join(HERE, "..", "shell", "regions.json"), encoding="utf-8") as f:
        regions = json.load(f)["regions"]
    # A code several regions share is the main one's, as in the Shell.
    by_mcc = {}
    for r in regions:
        for mcc in r["mcc"]:
            by_mcc[mcc] = r["code"]
    for iso, extra in ADDED.items():
        ecc[iso] = ecc.get(iso, []) + extra
    rows = []
    for iso in sorted(ecc):
        numbers = []
        for n in ecc[iso]:
            if 3 <= len(n) <= 6 and n not in ALWAYS and n not in numbers:
                numbers.append(n)
        if not numbers:
            continue
        mccs = sorted(m for m, c in by_mcc.items() if c == iso)
        rows.append('    {"%s", "%s", "%s"},' % (iso, " ".join(mccs), " ".join(numbers)))
    print("// Written by telephonyd/emergency_table.py from Android's emergency number")
    print("// database (Apache-2.0) and shell/regions.json; do not edit.")
    print("#pragma once")
    print()
    print("#include <string_view>")
    print()
    print("namespace tel {")
    print()
    print("// A country (ISO 3166), its mobile country codes and its own emergency")
    print("// numbers, space-separated.")
    print("struct EmergencyCountry {")
    print("    std::string_view iso, mccs, numbers;")
    print("};")
    print()
    print("inline constexpr EmergencyCountry kEmergencyCountries[] = {")
    print("\n".join(rows))
    print("};")
    print()
    print("}  // namespace tel")


if __name__ == "__main__":
    main()
