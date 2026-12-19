// The board's program that reaches the SIM's logical channels for the
// ModemManager backend (30-nfc.md §6.2, "The board's SIM channel
// program"): ModemManager has no interface for them and the 6T's modem no
// AT port, so a program of the board's SoC glue owns a Unix socket
// (kario-bsp's phone-qcom-uicc: QMI's UIM service through qmi-proxy) and
// telephonyd connects to it while it has channels open. A request a line,
// answered in the order they came, a line each, bytes in hex:
//
//   open <aid>                 ok <channel> <select>
//   transmit <channel> <apdu>  ok <answer>
//   close <channel>            ok
//   any of them                err <word> [<text>]
//
// select and answer end in the card's status word; the words are noapplet,
// full, closed, nocard and failed (text: the modem's words). Either end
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
    // The channels went with the card or the modem: the connection is
    // closed and what waits for an answer refused (kUiccClosed). Whether a
    // channel was open.
    bool drop();
    size_t channels() const { return channels_.size(); }
    bool connected() const { return fd_ >= 0; }

    static constexpr std::chrono::milliseconds kAnswer{10'000}, kIdle{30'000};
    // The longest line either end sends: an APDU of 261 bytes or an answer
    // of 258 in hex, with the words before it.
    static constexpr size_t kMaxLine = 1024;

private:
    enum class Kind { open, transmit, close };
    struct Waiting {
        Kind kind;
        Loop::Clock::time_point due;
        int number;  // transmit and close: the channel
        UiccReply opened;
        ApduReply answered;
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
