// Unix-socket server speaking newline-delimited JSON RPC (the envelope of
// fw/wire: {"id","method","params"} -> {"id","ok","err","result"}). A client
// that calls "subscribe" also receives every event as its own line. A reply
// may come after later requests' replies; clients match them by id. What a
// client's socket does not take at once waits in the client's output, and
// its next request is read once 64 KiB or less of it waits; a client that
// falls 4 MiB behind (events, late replies) is dropped. The loop never
// waits for a client. A connection it cannot take (no descriptor or memory
// left) leaves the socket alone for 100 ms at a time, said once in the
// journal until one is taken again.
#pragma once

#include <sys/types.h>
#include <unistd.h>

#include <cstdint>
#include <expected>
#include <functional>
#include <map>
#include <string>
#include <string_view>

#include "json.hpp"
#include "loop.hpp"

namespace tel {

// Who may call what (docs/17 section 5.8). The socket lets in root and the
// services in telephonyd's group (their units' SupplementaryGroups=), and
// each of those may call and hear only what it uses: phone-smsd the SMS
// and the MMS link, phone-nfcd the SIM's channels, phone-audiod the calls.
// A connection is its peer's, by the uid the kernel gives at connect
// (SO_PEERCRED); root and telephonyd's own user may call all of it, any
// other uid nothing.
struct Callers {
    static constexpr uid_t nobody = static_cast<uid_t>(-1);
    uid_t root = 0;
    uid_t self = ::geteuid();
    uid_t smsd = nobody;
    uid_t nfcd = nobody;
    uid_t audiod = nobody;

    // The services' uids by their users' names; nobody's for a user the
    // system does not have.
    static Callers of_system();
    bool may_call(uid_t uid, std::string_view method) const;
    bool may_hear(uid_t uid, std::string_view event) const;
};

class Server {
public:
    using Reply = std::function<void(std::expected<json::Value, std::string>)>;
    // Answers through `reply`, during the call or later. `client` names the
    // connection (never 0, never given twice).
    using Handler = std::function<void(const std::string& method, const json::Value& params, Reply reply, std::uint64_t client)>;
    // The client's connection ended (it closed it, or was dropped); it may
    // run inside a reply or an event to any client.
    using Gone = std::function<void(std::uint64_t client)>;

    // A method or an event that callers keeps from a client is refused it,
    // or not sent to it (Callers{} knows no service: root and this process's
    // user may call all).
    Server(Loop& loop, Handler handler, Gone gone = {}, Callers callers = {})
        : loop_(loop), handler_(std::move(handler)), gone_(std::move(gone)), callers_(callers) {}
    ~Server();

    std::expected<void, std::string> listen(const std::string& path);
    void broadcast(const json::Value& event);

private:
    struct Client {
        std::uint64_t serial = 0;  // tells a late reply's client from a later one on the same fd
        uid_t uid = Callers::nobody;  // the peer's, at connect
        std::string in;
        std::string out;  // answers and events the socket has not taken yet
        bool paused = false;  // not read while its answers wait
        bool subscribed = false;
    };
    void accept_one();
    void read_from(int fd);
    void serve_lines(int fd);
    void drop(int fd);
    bool write_line(int fd, const json::Value& v);
    bool flush(int fd);
    void on_writable(int fd);
    void respond(int fd, std::uint64_t serial, const json::Value& v);
    bool connected(int fd, std::uint64_t serial) const;

    Loop& loop_;
    Handler handler_;
    Gone gone_;
    Callers callers_;
    int listen_fd_ = -1;
    bool accept_failing_ = false;  // said in the journal; until a connection is taken
    std::string path_;
    std::map<int, Client> clients_;
    std::uint64_t next_serial_ = 0;
};

}  // namespace tel
