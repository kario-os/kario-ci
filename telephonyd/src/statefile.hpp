// State files written whole, as the Go package statefile writes the Shell's
// (11-platform-architecture.md §17): a temporary file beside the real one,
// synced, renamed over it, then the directory synced, so a power cut, a
// kill or a full disk in mid-write leaves the old file or the new one. Each
// is written twice, the second time to path.bak, read when path is damaged.
#pragma once

#include <sys/types.h>

#include <expected>
#include <functional>
#include <string>
#include <string_view>

#include "json.hpp"

namespace tel::statefile {

inline constexpr std::string_view kBak = ".bak";

// Replaces path, then path.bak, with data, both of mode exactly, not
// reduced by the umask (0600: APN passwords; a file a group shares,
// group-readable); the errno that kept path from being written (the
// storage full: ENOSPC, EDQUOT; or failing), the old one left. Either not
// written is said on stderr with why; path written without its copy is
// written: it is what the next start reads.
std::expected<void, int> write(const std::string& path, std::string_view data, mode_t mode = 0600);

enum class Found { kWhole, kCopy, kNone, kDamaged, kLocked };

struct Read {
    Found found = Found::kNone;
    json::Value value;  // kWhole, kCopy: a JSON object
    std::string why;    // kCopy, kDamaged, kLocked: what is wrong with path, and its copy
};

// path's JSON object. When path does not read whole as one, or is missing
// beside its copy, the copy's, and path is written again from it, of the
// copy's mode (kCopy).
// Neither file there: kNone. Neither whole: kDamaged, both left as they are.
// In a locked directory (dir_locked; the kernel opens no file there and
// finds no name by its plain text, 43-phone-partitions.md §11.3): kLocked,
// nothing read or written, as the Go package statefile's ErrLocked.
Read read(const std::string& path);

// Whether dir, or the nearest directory above it that is there, is
// encrypted (fscrypt) with its key not in the kernel, or with a policy
// this does not know.
bool dir_locked(const std::string& dir);

// Has dir_locked answer with f from now on, for tests of locked
// directories on a disk that has none; an empty f puts the kernel back.
void fake_locked(std::function<bool(const std::string& dir)> f);

// Has every file written fail with the errno f gives for its path (0:
// written) from now on, for tests of a full or failing disk on one that is
// neither; an empty f puts the disk back.
void fake_write_error(std::function<int(const std::string& path)> f);

// Says on stderr what read found when it was not path whole or missing;
// damaged: what the service does instead.
void say(const std::string& path, const Read& r, std::string_view damaged);

}  // namespace tel::statefile
