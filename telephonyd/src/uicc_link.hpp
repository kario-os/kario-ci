// The board's program that reaches the SIM's logical channels for the
// ModemManager backend (30-nfc.md §6.2, "The board's SIM channel
// program"): ModemManager has no interface for them and the 6T's modem no
// AT port, so a program of the board's SoC glue owns a Unix socket
// (kario-bsp's phone-qcom-uicc: QMI's UIM service through qmi-proxy) and
// telephonyd connects to it while it has channels open. A request a line,
// answered in the order they came, a line each, bytes in hex:
//
//   open <aid>                 ok <channel> <select>
//   openmf                     ok <channel> <select>
//   transmit <channel> <apdu>  ok <answer>
//   close <channel>            ok
//   dir                        ok [<record> ...]
//   ecc                        ok [<number>/<category> ...]
//   any of them                err <word> [<text>]
//
// openmf opens a channel to no applet, the MF its current DF (open with
// no aid; a program from before it answers err failed unknown request).
// select and answer end in the card's status word; dir is EF_DIR ('2F00'
// under the MF) read as the modem reads the card's files, through no
// channel, every record in its order as the card holds it; ecc is EF_ECC
// ('6FB7', 3GPP TS 31.102 §4.2.21) read so, its numbers (1 to 6 digits)
// with their categories (2 hex digits), at most kMaxRecords, in the
// card's order (a program from before it: err failed unknown request).
// The words are noapplet, full, closed, nocard, nofile (no EF_DIR, or no
// EF_ECC) and failed (text: the modem's words). Either end
// closing the connection closes every channel opened on it. An answer
// later than kAnswer counts the program as stuck and the connection is
// closed; telephonyd closes it itself once no channel has been open for
// kIdle, so the program can let the modem's client go.
#pragma once

#include <chrono>
#include <cstdint>
#include <deque>
#include <functional>
#include <set>
#include <string>
#include <string_view>

#include "loop.hpp"
#include "modem.hpp"

namespace tel {

class UiccLink {
public:
    // lost: the connection ended with channels open, the program's end
    // (it went, or answered wrongly or too late): they are gone. path ""
    // for a board without the program.
    UiccLink(Loop& loop, std::string path, std::function<void()> lost);
    ~UiccLink();
    UiccLink(const UiccLink&) = delete;
    UiccLink& operator=(const UiccLink&) = delete;

    // The board has the program: its socket is there.
    bool available() const;
    void open(std::string aid, UiccReply done);
    // apdu's class byte names the channel already.
    void transmit(int number, std::string apdu, ApduReply done);
    void close(int number);
    // EF_DIR's records (kUiccNoDir when the card has none).
    void dir(RecordsReply done);
    // EF_ECC's numbers without their categories (kUiccNoEcc when the card
    // has none).
    void ecc(NumbersReply done);
    // The channels went with the card or the modem: the connection is
    // closed and what waits for an answer refused (kUiccClosed). Whether a
    // channel was open.
    bool drop();
    size_t channels() const { return channels_.size(); }
    bool connected() const { return fd_ >= 0; }

    static constexpr std::chrono::milliseconds kAnswer{10'000}, kIdle{30'000};
    // The longest line either end sends: an APDU of 261 bytes or an answer
    // of 258 in hex, with the words before it; but dir's answer, at most
    // kMaxRecords records of at most kMaxRecord bytes (a linear fixed
    // file's longest) in hex.
    static constexpr size_t kMaxLine = 1024, kMaxRecords = 16, kMaxRecord = 255;
    static constexpr size_t kMaxDirLine = 3 + kMaxRecords * (2 * kMaxRecord + 1);

private:
    enum class Kind { open, transmit, close, dir, ecc };
    struct Waiting {
        Kind kind;
        Loop::Clock::time_point due;
        int number;  // transmit and close: the channel
        UiccReply opened;
        ApduReply answered;
        RecordsReply records;
        NumbersReply numbers;
    };
    std::expected<void, std::string> connect();
    void request(std::string line, Waiting w);
    // One timer, at the oldest request's due time, while any waits.
    void watch_answers();
    void flush();
    void readable();
    void answer(std::string_view line);
    // The connection ends (why: for the journal); its channels and what
    // waits go, lost_ is told when channels went.
    void end(const std::string& why);
    void close_fd();
    void maybe_idle();

    Loop& loop_;
    std::string path_;
    std::function<void()> lost_;
    int fd_ = -1;
    std::string in_, out_;
    std::deque<Waiting> waiting_;
    std::set<int> channels_;
    std::uint64_t idle_ = 0;
    bool watching_ = false;
};

}  // namespace tel
