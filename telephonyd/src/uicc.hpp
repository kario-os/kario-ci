// The SIM card as a secure element (30-nfc.md §6.2, 04-ui-language-telephonyd.md
// "The SIM as a secure element"): phone-nfcd's reader SIM1 reaches the
// card's applets through logical channels (ISO 7816-4 §7.1.2, MANAGE
// CHANNEL and a SELECT by name on the new channel) that the modem opens,
// carries APDUs on and closes: QMI UIM's Open Logical Channel, Send APDU
// and Logical Channel; 3GPP TS 27.007's +CCHO, +CGLA and +CCHC. Which app
// may reach which applet is the card's own word (its ARA-M, GlobalPlatform
// SEAC, or on a card without one the access rule files of its PKCS#15
// application), which phone-nfcd reads through a channel like any other
// and enforces; telephonyd carries the APDUs and keeps the channels.
#pragma once

#include <array>
#include <expected>
#include <map>
#include <optional>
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
                      kUiccUnavailable[] = "the SIM's logical channels are not available with this modem backend",
                      kUiccNoDir[] = "the SIM has no EF_DIR", kUiccNoEcc[] = "the SIM has no EF_ECC";

// The ARA-M (GlobalPlatform SEAC v1.1 §3.1), the PKCS#15 application
// (SEAC v1.1 §7.1.3), the simulated card's purse ("\xF0" a proprietary,
// unregistered RID; ISO 7816-5) and its USIM (3GPP's RID, application
// 1002, country 86).
inline constexpr std::string_view kAramAid = "\xA0\x00\x00\x01\x51\x41\x43\x4C\x00"sv,
                                  kPkcs15Aid = "\xA0\x00\x00\x00\x63\x50\x4B\x43\x53\x2D\x31\x35"sv, kSimPurseAid = "\xF0KARIOPURSE"sv,
                                  kSimUsimAid = "\xA0\x00\x00\x00\x87\x10\x02\xFF\x86\xFF\xFF\x89\xFF\xFF\xFF\xFF"sv;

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
// rules (or access rule files, set_arf), and purse applets with hal/se's
// Purse's commands (GET BALANCE
// 80 5C 00 02 04, CREDIT 80 52 00 00 04 <cents> 04; DEBIT 80 54 is a
// reader's, refused on a channel), on three logical channels besides the
// basic one, as many SIMs have. It comes with one purse, kSimPurseAid,
// empty, and no rules. With a file it is the card phone-nfcd's simulated
// NFC controller reaches over SWP (programs/nfcd/se.go), one card with
// one ARA-M: its file is hal/se's image of an element, whose applets of
// kind "purse" are read before each command to one and written back after
// a top-up, and whose ARA-M ("aram": its rules, a REF-AR-DO each in hex,
// and its refresh tag) is read before each GET DATA [All] and [Refresh]
// and written by issue_rules, all under the flock of the file's
// directory, which nfcd takes too (the file is replaced by each write, so
// it cannot hold the lock itself). On the emulator nfcd is another user,
// of telephonyd's group: the file and its copy are group-readable
// (kSimCardMode), replaced in a directory of that group (setgid) that
// both may write. Without a file they are this process's alone.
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
        friend bool operator==(const Rule&, const Rule&) = default;
    };
    static constexpr int kChannels = 3;
    // At most this many rules: what GET DATA [All] and [Next] answer
    // stays a few hundred bytes.
    static constexpr size_t kMaxRules = 16;

    // An empty aid opens a channel to no applet, the MF its current DF
    // (MANAGE CHANNEL alone): there SELECT by file ID reaches the MF and
    // the PKCS#15 application's DF under it (set_arf_df), and in that DF
    // its files as on a channel to the application.
    std::expected<UiccOpened, std::string> open(std::string_view aid);
    // apdu's class byte names the channel; one not open is refused.
    std::expected<std::string, std::string> transmit(int number, std::string_view apdu);
    void close(int number);
    // The card taken out: its channels are gone.
    void reset();
    int open_channels() const;
    // Makes rules the ARA-M's as its issuer would (hal/se's IssueRules
    // with a Command-Delete of every rule, then a Command-Store-REF-AR-DO
    // of each): one given twice is stored once, two for the same applet
    // and app that differ are a conflict and change nothing, and the
    // refresh tag moves when the rules changed. Refused: the conflict, the
    // file not written.
    std::expected<void, std::string> issue_rules(const std::vector<Rule>& rules);
    // Without the ARA-M a SELECT of it fails, as on a card without one;
    // the rules stay in the file, where nfcd's side still reads them.
    void set_aram(bool on) { aram_ = on; }
    // A card with access rule files (SEAC v1.1 §7, ARF), as older NFC
    // SIMs have instead of an ARA-M: its PKCS#15 application kPkcs15Aid
    // there or not, and its rules, Rules as the ARA-M's. Its files, by
    // file ID, laid out as SEAC's Annex C examples: the ODF 5031, the DODF
    // 5207, the main file 4200 (its refresh tag moves when the rules
    // change), the rules file 4300 (a Rule per applet in the order given,
    // every other applet's last) and conditions files from 4310 (a
    // Condition per rule, one file for applets with the same conditions,
    // an empty one for an applet whose one rule is every app never), all
    // padded with 'FF'. SELECT by file ID (P2 '04': the FCP) and READ
    // BINARY read them. Its AID, kPkcs15Aid at first, may be another, as
    // on a card whose PKCS#15 application only its EF_DIR names. This
    // process's alone, not in the file.
    void set_arf(bool on) { arf_ = on; }
    void set_arf_rules(std::vector<Rule> rules);
    void set_arf_aid(std::string aid) { arf_aid_ = std::move(aid); }
    // The PKCS#15 application a DF under the MF with the file ID df (2
    // bytes; empty: none), which its AID no longer selects, as on a card
    // whose application only the path in its EF_DIR template leads to.
    void set_arf_df(std::string df) { arf_df_ = std::move(df); }
    // EF_DIR ('2F00' under the MF, ETSI TS 102 221 §13.1) as the modem
    // reads the card's own files, through no channel: a record of
    // kDirRecord bytes for each application, an application template of
    // its AID and label (the USIM's; with the ARF the PKCS#15
    // application's, "PKCS#15", and the path of its DF when it is one),
    // then one not used, padded with 'FF'.
    // Without it (set_ef_dir(false)) kUiccNoDir.
    static constexpr size_t kDirRecord = 32;
    std::expected<std::vector<std::string>, std::string> dir() const;
    void set_ef_dir(bool on) { ef_dir_ = on; }
    // EF_ECC (3GPP TS 31.102 §4.2.21) as the modem reads it: the card's
    // emergency numbers in its order, 1 to 6 digits each, without their
    // categories. The card comes without it (kUiccNoEcc); set_ecc gives it
    // one (nullopt: none again). This process's alone, not in the file.
    static constexpr size_t kMaxEcc = 16;
    std::expected<std::vector<std::string>, std::string> ecc() const;
    void set_ecc(std::optional<std::vector<std::string>> numbers) { ecc_ = std::move(numbers); }
    // The purse kSimPurseAid's balance, -1 when the card has none; set,
    // the purse is installed if missing (false: its file not written).
    int balance();
    bool set_balance(int cents);
    // The ARA-M's Response-ALL-AR-DO ('FF40'), whole, as the file holds it
    // now.
    std::string all_rules();

private:
    std::string aram(int number, std::string_view apdu);
    std::string pkcs15(int number, std::string_view apdu);
    std::string mf(int number, std::string_view apdu);
    std::string purse(const std::string& aid, std::string_view apdu);
    std::map<std::string, std::string> arf_files() const;
    // The purses and the ARA-M as the file holds them now (the card as it
    // comes when there is none; as they were when it does not read or its
    // directory is locked), and back into it with the rest of what it held
    // (false: not written, as never while locked_).
    void load();
    bool store();
    // The applet on each channel (its AID, "" for a channel free, the
    // MF's file ID for one to no applet), and what the ARA-M still has
    // to send of a GET DATA [All] on it.
    std::array<std::string, kChannels + 1> open_{};
    std::array<std::string, kChannels + 1> rest_{};
    // The file selected on a channel to the PKCS#15 application; on one
    // to no applet, whether its DF is selected.
    std::array<std::string, kChannels + 1> ef_{};
    std::array<bool, kChannels + 1> in_df_{};
    // The ARA-M's rules (a REF-AR-DO each, bytes) and its refresh tag.
    std::vector<std::string> rules_;
    long long refresh_ = 0;
    bool aram_ = true;
    std::vector<Rule> arf_rules_;
    long long arf_refresh_ = 1;
    bool arf_ = false;
    std::string arf_aid_{kPkcs15Aid}, arf_df_;
    bool ef_dir_ = true;
    std::optional<std::vector<std::string>> ecc_;
    std::string file_;
    // The purses' balances in cents by AID (bytes); image_: what the file
    // held when last read or written, its other applets and nfcd's
    // security domains included.
    std::map<std::string, int> purses_{{std::string(kSimPurseAid), 0}};
    json::Value image_;
    // locked_: the last load found the file's directory locked
    // (statefile::Found::kLocked), where it may well be: nothing is
    // written over what nfcd keeps there once the key is in the kernel.
    bool locked_ = false;
};

}  // namespace tel
