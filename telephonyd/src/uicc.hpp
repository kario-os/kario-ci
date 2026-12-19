// The SIM card as a secure element (30-nfc.md §6.2, 04-ui-language-telephonyd.md
// "The SIM as a secure element"): phone-nfcd's reader SIM1 reaches the
// card's applets through logical channels (ISO 7816-4 §7.1.2, MANAGE
// CHANNEL and a SELECT by name on the new channel) that the modem opens,
// carries APDUs on and closes: QMI UIM's Open Logical Channel, Send APDU
// and Logical Channel; 3GPP TS 27.007's +CCHO, +CGLA and +CCHC. Which app
// may reach which applet is the card's own word (its ARA-M, GlobalPlatform
// SEAC), which phone-nfcd reads through a channel like any other and
// enforces; telephonyd carries the APDUs and keeps the channels.
#pragma once

#include <array>
#include <expected>
#include <map>
#include <string>
#include <string_view>
#include <vector>

#include "json.hpp"

namespace tel {

using namespace std::string_view_literals;

// telephonyd's refusals of uicc.* (svc.TelErrUICC... in Go).
inline constexpr char kUiccNoApplet[] = "no such applet on the SIM", kUiccNoChannel[] = "the SIM has no logical channel free",
                      kUiccClosed[] = "the SIM's channel is closed",
                      kUiccNotOnChannel[] = "MANAGE CHANNEL and SELECT by name do not go through a channel",
                      kUiccUnavailable[] = "the SIM's logical channels are not available with this modem backend";

// The ARA-M (GlobalPlatform SEAC v1.1 §3.1) and the simulated card's
// purse ("\xF0" a proprietary, unregistered RID; ISO 7816-5).
inline constexpr std::string_view kAramAid = "\xA0\x00\x00\x01\x51\x41\x43\x4C\x00"sv, kSimPurseAid = "\xF0KARIOPURSE"sv;

// A channel the modem opened: its number on the card (1 to 19) and the
// applet's answer to the SELECT (bytes, ending in its status word).
struct UiccOpened {
    int number = 0;
    std::string select;
};

// cla carrying logical channel n (ISO 7816-4 §5.4.1): 0 to 3 in the first
// interindustry form's low two bits, 4 to 19 in the further form's low
// four with bit 7 set; the proprietary bit and command chaining stay.
unsigned char with_channel(unsigned char cla, int n);
// The logical channel cla names.
int channel_of(unsigned char cla);
// A command an app's channel never carries: MANAGE CHANNEL, which would
// open or close channels behind telephonyd's back, and a SELECT by name,
// which would put another applet than the one the rules were read for on
// the channel.
bool channel_command(std::string_view apdu);

// The simulated modem's card as a secure element: an ARA-M answering GET
// DATA [All], [Next] and [Refresh tag] (SEAC v1.1 §4.3, Annex D) with its
// rules, and purse applets with hal/se's Purse's commands (GET BALANCE
// 80 5C 00 02 04, CREDIT 80 52 00 00 04 <cents> 04; DEBIT 80 54 is a
// reader's, refused on a channel), on three logical channels besides the
// basic one, as many SIMs have. It comes with one purse, kSimPurseAid,
// empty. With a file the purses are those of the card phone-nfcd's
// simulated NFC controller reaches over SWP (programs/nfcd/se.go): its
// file is hal/se's image of an element, whose applets of kind "purse"
// are read before each command to one and written back after a top-up,
// both under the flock of the file's directory, which nfcd takes too (the
// file is replaced by each write, so it cannot hold the lock itself).
// On the emulator nfcd is another user, of telephonyd's group: the file
// and its copy are group-readable (kSimCardMode), replaced in a directory
// of that group (setgid) that both may write. Without a file they are
// this process's alone.
inline constexpr unsigned kSimCardMode = 0640;
class SimCard {
public:
    explicit SimCard(std::string file = {}) : file_(std::move(file)) {}
    // A REF-AR-DO: the applet (empty: every applet) and the app (its
    // hash; empty: every app) it is for, its APDU-AR-DO's value: "\x01"
    // always, "\x00" never, else 8-byte filters (header and mask), and
    // its NFC-AR-DO's: "\x01" always, "\x00" never, empty for none.
    struct Rule {
        std::string aid, app, apdu = "\x01", nfc;
    };
    static constexpr int kChannels = 3;
    // At most this many rules: what GET DATA [All] and [Next] answer
    // stays a few hundred bytes.
    static constexpr size_t kMaxRules = 16;

    std::expected<UiccOpened, std::string> open(std::string_view aid);
    // apdu's class byte names the channel; one not open is refused.
    std::expected<std::string, std::string> transmit(int number, std::string_view apdu);
    void close(int number);
    // The card taken out: its channels are gone.
    void reset();
    int open_channels() const;
    void set_rules(std::vector<Rule> rules);
    // Without the ARA-M a SELECT of it fails, as on a card without one.
    void set_aram(bool on) { aram_ = on; }
    // The purse kSimPurseAid's balance, -1 when the card has none; set,
    // the purse is installed if missing (false: its file not written).
    int balance();
    bool set_balance(int cents);
    // The ARA-M's Response-ALL-AR-DO ('FF40'), whole.
    std::string all_rules() const;

private:
    std::string aram(int number, std::string_view apdu);
    std::string purse(const std::string& aid, std::string_view apdu);
    // The purses as the file holds them now (the card as it comes when
    // there is none; as they were when it does not read or its directory
    // is locked), and back into it with the rest of what it held (false:
    // not written, as never while locked_).
    void load();
    bool store();
    // The applet on each channel (its AID, "" for a channel free), and
    // what the ARA-M still has to send of a GET DATA [All] on it.
    std::array<std::string, kChannels + 1> open_{};
    std::array<std::string, kChannels + 1> rest_{};
    std::vector<Rule> rules_;
    bool aram_ = true;
    unsigned refresh_ = 0;
    std::string file_;
    // The purses' balances in cents by AID (bytes); image_: what the file
    // held when last read or written, its other applets and nfcd's rules
    // included.
    std::map<std::string, int> purses_{{std::string(kSimPurseAid), 0}};
    json::Value image_;
    // locked_: the last load found the file's directory locked
    // (statefile::Found::kLocked), where it may well be: nothing is
    // written over what nfcd keeps there once the key is in the kernel.
    bool locked_ = false;
};

}  // namespace tel
