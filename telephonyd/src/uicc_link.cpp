#include "uicc_link.hpp"

#include <sys/socket.h>
#include <sys/un.h>
#include <unistd.h>

#include <algorithm>
#include <cerrno>
#include <charconv>
#include <cstdio>
#include <cstring>
#include <filesystem>
#include <format>
#include <print>

namespace tel {

namespace {

// What the card answers at most: 256 bytes and the status word.
constexpr size_t kMaxAnswer = 258;

std::string_view word(std::string_view& rest) {
    size_t at = rest.find(' ');
    std::string_view w = rest.substr(0, at);
    rest = at == std::string_view::npos ? std::string_view{} : rest.substr(at + 1);
    return w;
}

void journal(std::string_view what) {
    std::println("phone-telephonyd: the SIM's channel program: {}", what);
    std::fflush(stdout);
}

}  // namespace

UiccLink::UiccLink(Loop& loop, std::string path, std::function<void()> lost)
    : loop_(loop), path_(std::move(path)), lost_(std::move(lost)) {}

UiccLink::~UiccLink() {
    close_fd();
}

bool UiccLink::available() const {
    std::error_code ec;
    return !path_.empty() && std::filesystem::is_socket(path_, ec);
}

std::expected<void, std::string> UiccLink::connect() {
    if (!available()) return std::unexpected(kUiccUnavailable);
    sockaddr_un a{};
    a.sun_family = AF_UNIX;
    if (path_.size() >= sizeof(a.sun_path)) return std::unexpected(kUiccUnavailable);
    std::memcpy(a.sun_path, path_.c_str(), path_.size() + 1);
    int fd = ::socket(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC | SOCK_NONBLOCK, 0);
    if (fd < 0 || ::connect(fd, reinterpret_cast<sockaddr*>(&a), sizeof(a)) < 0) {
        journal(std::format("{}: {}", path_, std::strerror(errno)));
        if (fd >= 0) ::close(fd);
        return std::unexpected(kUiccUnavailable);
    }
    fd_ = fd;
    loop_.watch(fd_, [this] { readable(); });
    return {};
}

void UiccLink::open(std::string aid, UiccReply done) {
    if (fd_ < 0)
        if (auto c = connect(); !c) return done(std::unexpected(c.error()));
    request(aid.empty() ? "openmf" : "open " + to_hex(aid), Waiting{.kind = Kind::open, .opened = std::move(done)});
}

void UiccLink::transmit(int number, std::string apdu, ApduReply done) {
    if (!channels_.contains(number)) return done(std::unexpected(kUiccClosed));
    request(std::format("transmit {} {}", number, to_hex(apdu)), Waiting{.kind = Kind::transmit, .number = number, .answered = std::move(done)});
}

void UiccLink::close(int number) {
    if (!channels_.erase(number)) return;
    request(std::format("close {}", number), Waiting{.kind = Kind::close, .number = number});
}

void UiccLink::dir(RecordsReply done) {
    if (fd_ < 0)
        if (auto c = connect(); !c) return done(std::unexpected(c.error()));
    request("dir", Waiting{.kind = Kind::dir, .records = std::move(done)});
}

void UiccLink::ecc(NumbersReply done) {
    if (fd_ < 0)
        if (auto c = connect(); !c) return done(std::unexpected(c.error()));
    request("ecc", Waiting{.kind = Kind::ecc, .numbers = std::move(done)});
}

bool UiccLink::drop() {
    bool had = !channels_.empty();
    auto waiting = std::exchange(waiting_, {});
    channels_.clear();
    close_fd();
    for (auto& w : waiting) {
        if (w.opened) w.opened(std::unexpected(kUiccClosed));
        if (w.answered) w.answered(std::unexpected(kUiccClosed));
        if (w.records) w.records(std::unexpected(kUiccClosed));
        if (w.numbers) w.numbers(std::unexpected(kUiccClosed));
    }
    return had;
}

void UiccLink::request(std::string line, Waiting w) {
    ++idle_;
    w.due = loop_.now() + kAnswer;
    out_ += line + '\n';
    waiting_.push_back(std::move(w));
    watch_answers();
    flush();
}

void UiccLink::watch_answers() {
    if (watching_ || waiting_.empty()) return;
    watching_ = true;
    loop_.after(std::chrono::ceil<std::chrono::milliseconds>(waiting_.front().due - loop_.now()), [this] {
        watching_ = false;
        if (!waiting_.empty() && waiting_.front().due <= loop_.now())
            return end(std::format("no answer in {} s", kAnswer.count() / 1000));
        watch_answers();
    });
}

void UiccLink::flush() {
    while (!out_.empty()) {
        ssize_t n = ::send(fd_, out_.data(), out_.size(), MSG_NOSIGNAL | MSG_DONTWAIT);
        if (n < 0 && errno == EINTR) continue;
        if (n < 0 && (errno == EAGAIN || errno == EWOULDBLOCK)) break;
        if (n < 0) return end(std::strerror(errno));
        out_.erase(0, static_cast<size_t>(n));
    }
    if (out_.empty()) loop_.unwatch_writable(fd_);
    else loop_.watch_writable(fd_, [this] { flush(); });
}

void UiccLink::readable() {
    char buf[4096];
    ssize_t n = ::recv(fd_, buf, sizeof(buf), MSG_DONTWAIT);
    if (n < 0 && (errno == EAGAIN || errno == EWOULDBLOCK || errno == EINTR)) return;
    if (n <= 0) return end(n == 0 ? "it closed the connection" : std::strerror(errno));
    in_.append(buf, static_cast<size_t>(n));
    for (size_t at; fd_ >= 0 && (at = in_.find('\n')) != std::string::npos;) {
        std::string line = in_.substr(0, at);
        in_.erase(0, at + 1);
        if (!line.empty() && line.back() == '\r') line.pop_back();
        answer(line);
    }
    size_t most = !waiting_.empty() && waiting_.front().kind == Kind::dir ? kMaxDirLine : kMaxLine;
    if (fd_ >= 0 && in_.size() > most) end("a line longer than it may be");
}

void UiccLink::answer(std::string_view line) {
    if (waiting_.empty()) return end(std::format("an answer to no request: '{}'", line.substr(0, 64)));
    Waiting w = std::move(waiting_.front());
    waiting_.pop_front();
    std::string_view rest = line;
    std::string_view head = word(rest);
    if (head == "err") {
        std::string_view what = word(rest);
        std::string e = what == "noapplet" ? kUiccNoApplet
                      : what == "full"     ? kUiccNoChannel
                      : what == "closed"   ? kUiccClosed
                      : what == "nocard"   ? kNoSim
                      : what == "nofile"   ? (w.kind == Kind::ecc ? kUiccNoEcc : kUiccNoDir)
                      : !rest.empty()      ? std::string(rest)
                                           : "the SIM's channel program failed";
        if (w.kind == Kind::transmit && what == "closed") channels_.erase(w.number);
        if (w.kind == Kind::close) journal(std::format("closing channel {}: {}", w.number, e));
        if (w.opened) w.opened(std::unexpected(e));
        if (w.answered) w.answered(std::unexpected(e));
        if (w.records) w.records(std::unexpected(e));
        if (w.numbers) w.numbers(std::unexpected(e));
        if (what == "nocard" && !channels_.empty()) return end("the card is gone");
        return maybe_idle();
    }
    auto bad = [&] {
        waiting_.push_front(std::move(w));
        end(std::format("a wrong answer: '{}'", line.substr(0, 64)));
    };
    if (head != "ok") return bad();
    if (w.kind == Kind::open) {
        std::string_view num = word(rest);
        int n = 0;
        auto [end_of, ec] = std::from_chars(num.data(), num.data() + num.size(), n);
        auto select = from_hex(rest, kMaxAnswer);
        if (ec != std::errc{} || end_of != num.data() + num.size() || n < 1 || n > 19 || channels_.contains(n) || !select ||
            select->size() < 2)
            return bad();
        channels_.insert(n);
        w.opened(UiccOpened{.number = n, .select = std::move(*select)});
    } else if (w.kind == Kind::transmit) {
        auto out = from_hex(rest, kMaxAnswer);
        if (!out || out->size() < 2) return bad();
        w.answered(std::move(*out));
    } else if (w.kind == Kind::dir) {
        std::vector<std::string> records;
        while (!rest.empty()) {
            auto r = from_hex(word(rest), kMaxRecord);
            if (!r || r->empty() || records.size() == kMaxRecords) return bad();
            records.push_back(std::move(*r));
        }
        w.records(std::move(records));
    } else if (w.kind == Kind::ecc) {
        std::vector<std::string> numbers;
        while (!rest.empty()) {
            std::string_view n = word(rest);
            size_t slash = n.find('/');
            std::string_view digits = n.substr(0, slash), category = slash == std::string_view::npos ? "" : n.substr(slash + 1);
            if (digits.empty() || digits.size() > 6 || !std::ranges::all_of(digits, [](char c) { return c >= '0' && c <= '9'; }) ||
                category.size() != 2 || !valid_hex(category, 1) || numbers.size() == kMaxRecords)
                return bad();
            numbers.emplace_back(digits);
        }
        w.numbers(std::move(numbers));
    }
    maybe_idle();
}

void UiccLink::end(const std::string& why) {
    size_t gone = channels_.size();
    auto waiting = std::exchange(waiting_, {});
    channels_.clear();
    close_fd();
    if (gone || !waiting.empty()) journal(std::format("{}; {} logical channel(s) gone", why, gone));
    for (auto& w : waiting) {
        if (w.opened) w.opened(std::unexpected(kUiccClosed));
        if (w.answered) w.answered(std::unexpected(kUiccClosed));
        if (w.records) w.records(std::unexpected(kUiccClosed));
        if (w.numbers) w.numbers(std::unexpected(kUiccClosed));
    }
    if (gone && lost_) lost_();
}

void UiccLink::close_fd() {
    if (fd_ < 0) return;
    loop_.unwatch(fd_);
    ::close(fd_);
    fd_ = -1;
    in_.clear();
    out_.clear();
    ++idle_;
}

void UiccLink::maybe_idle() {
    if (fd_ < 0 || !waiting_.empty() || !channels_.empty()) return;
    loop_.after(kIdle, [this, gen = ++idle_] {
        if (gen == idle_) close_fd();
    });
}

}  // namespace tel
