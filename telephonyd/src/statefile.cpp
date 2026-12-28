#include "statefile.hpp"

#include <fcntl.h>
#include <linux/fscrypt.h>
#include <sys/ioctl.h>
#include <sys/stat.h>
#include <unistd.h>

#include <cerrno>
#include <cstring>
#include <expected>
#include <filesystem>
#include <format>
#include <print>

namespace tel::statefile {

namespace fs = std::filesystem;

namespace {

std::function<bool(const std::string&)> faked;
std::function<int(const std::string&)> faked_write;

// fscrypt's ioctls (linux/fscrypt.h) on dir, or the nearest directory
// above it that is there: only a v2 policy whose key's status reads back
// as present is open.
bool kernel_locked(const std::string& dir) {
    fs::path d = dir.empty() ? fs::path(".") : fs::path(dir);
    int fd = ::open(d.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC);
    while (fd < 0 && errno == ENOENT && !d.parent_path().empty() && d.parent_path() != d) {
        d = d.parent_path();
        fd = ::open(d.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC);
    }
    if (fd < 0) return false;
    fscrypt_get_policy_ex_arg p{};
    p.policy_size = sizeof p.policy;
    bool locked = false;
    if (::ioctl(fd, FS_IOC_GET_ENCRYPTION_POLICY_EX, &p) == 0) {
        locked = true;
        if (p.policy.version == FSCRYPT_POLICY_V2) {
            fscrypt_get_key_status_arg st{};
            st.key_spec.type = FSCRYPT_KEY_SPEC_TYPE_IDENTIFIER;
            std::memcpy(st.key_spec.u.identifier, p.policy.v2.master_key_identifier, FSCRYPT_KEY_IDENTIFIER_SIZE);
            locked = ::ioctl(fd, FS_IOC_GET_ENCRYPTION_KEY_STATUS, &st) != 0 || st.status != FSCRYPT_KEY_STATUS_PRESENT;
        }
    }
    ::close(fd);
    return locked;
}

// err, opening path, means path's directory is locked: the kernel refused
// the file (ENOKEY), or found no name in a directory without its key.
bool locked(const std::string& path, int err) {
    return err == ENOKEY || (err == ENOENT && dir_locked(fs::path(path).parent_path().string()));
}

// The bytes at path, or the errno that kept them.
std::expected<std::string, int> slurp(const std::string& path) {
    int fd = ::open(path.c_str(), O_RDONLY | O_CLOEXEC);
    if (fd < 0) return std::unexpected(errno);
    std::string out;
    char buf[8192];
    for (;;) {
        ssize_t n = ::read(fd, buf, sizeof buf);
        if (n < 0 && errno == EINTR) continue;
        if (n < 0) {
            int e = errno;
            ::close(fd);
            return std::unexpected(e);
        }
        if (n == 0) break;
        out.append(buf, static_cast<size_t>(n));
    }
    ::close(fd);
    return out;
}

std::expected<json::Value, std::string> object(const std::string& text) {
    auto v = json::parse(text);
    if (!v) return std::unexpected(v.error());
    if (!v->is_object()) return std::unexpected("not a JSON object");
    return v;
}

// 0, or the errno that kept path from being replaced.
int replace(const std::string& path, std::string_view data, mode_t mode) {
    if (int err = faked_write ? faked_write(path) : 0) return err;
    std::string tmp = path + ".tmp";
    int fd = ::open(tmp.c_str(), O_WRONLY | O_CREAT | O_TRUNC | O_CLOEXEC, 0600);
    if (fd < 0) return errno;
    int err = ::fchmod(fd, mode) == 0 ? 0 : errno;
    for (size_t off = 0; !err && off < data.size();) {
        ssize_t n = ::write(fd, data.data() + off, data.size() - off);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) err = n < 0 ? errno : EIO;
        else off += static_cast<size_t>(n);
    }
    if (!err && ::fsync(fd) != 0) err = errno;
    if (::close(fd) != 0 && !err) err = errno;
    std::error_code ec;
    if (!err) {
        fs::rename(tmp, path, ec);
        err = ec.value();
    }
    if (err) fs::remove(tmp, ec);
    return err;
}

// A file system that cannot sync a directory has the renames in it durable
// with its next commit.
void sync_dir(const fs::path& dir) {
    int fd = ::open(dir.empty() ? "." : dir.c_str(), O_RDONLY | O_DIRECTORY | O_CLOEXEC);
    if (fd < 0) return;
    (void)::fsync(fd);
    ::close(fd);
}

}  // namespace

std::expected<void, int> write(const std::string& path, std::string_view data, mode_t mode) {
    fs::path dir = fs::path(path).parent_path();
    std::error_code ec;
    if (!dir.empty()) fs::create_directories(dir, ec);
    std::string bak = path + std::string(kBak);
    int err = replace(path, data, mode);
    int copy = err ? 0 : replace(bak, data, mode);
    sync_dir(dir);
    if (err) std::println(stderr, "phone-telephonyd: state: {}: not written: {}", path, std::strerror(err));
    if (copy) std::println(stderr, "phone-telephonyd: state: {}: not written: {}", bak, std::strerror(copy));
    if (err) return std::unexpected(err);
    return {};
}

bool dir_locked(const std::string& dir) { return faked ? faked(dir) : kernel_locked(dir); }

void fake_locked(std::function<bool(const std::string& dir)> f) { faked = std::move(f); }

void fake_write_error(std::function<int(const std::string& path)> f) { faked_write = std::move(f); }

Read read(const std::string& path) {
    Read r;
    auto raw = slurp(path);
    if (!raw && locked(path, raw.error())) {
        r.found = Found::kLocked;
        r.why = std::strerror(raw.error());
        return r;
    }
    bool missing = !raw && raw.error() == ENOENT;
    std::string why = missing ? "missing" : raw ? "" : std::strerror(raw.error());
    if (raw) {
        auto v = object(*raw);
        if (v) {
            r.found = Found::kWhole;
            r.value = std::move(*v);
            return r;
        }
        why = v.error();
    }
    std::string bak = path + std::string(kBak);
    auto kept = slurp(bak);
    if (!kept && kept.error() == ENOKEY) {
        r.found = Found::kLocked;
        r.why = std::format("{}; its copy: {}", why, std::strerror(kept.error()));
        return r;
    }
    if (!kept && kept.error() == ENOENT) {
        r.found = missing ? Found::kNone : Found::kDamaged;
        r.why = missing ? "" : why;
        return r;
    }
    if (kept) {
        auto v = object(*kept);
        if (v) {
            r.found = Found::kCopy;
            r.value = std::move(*v);
            r.why = why;
            struct stat st{};
            mode_t mode = ::stat(bak.c_str(), &st) == 0 ? st.st_mode & 0777 : 0600;
            if (replace(path, *kept, mode) == 0) sync_dir(fs::path(path).parent_path());
            return r;
        }
        r.why = std::format("{}; its copy: {}", why, v.error());
    } else {
        r.why = std::format("{}; its copy: {}", why, std::strerror(kept.error()));
    }
    r.found = Found::kDamaged;
    return r;
}

void say(const std::string& path, const Read& r, std::string_view damaged) {
    if (r.found == Found::kCopy)
        std::println(stderr, "phone-telephonyd: state: {}: {}; read from its copy", path, r.why);
    else if (r.found == Found::kDamaged)
        std::println(stderr, "phone-telephonyd: state: {}: damaged: {}; {}", path, r.why, damaged);
    else if (r.found == Found::kLocked)
        std::println(stderr, "phone-telephonyd: state: {}: locked, its directory's key not in the kernel ({}); {}", path, r.why, damaged);
}

}  // namespace tel::statefile
