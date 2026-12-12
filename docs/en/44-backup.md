> English translation of [the Chinese original](../44-backup.md). The Chinese text is authoritative; keep both in sync.

# Backing up to a computer or a memory card (kario-backup/1)

> First version, 2026-11-30. The archive format (`backup/`) is implemented: unit tests, a known-answer archive file and a fuzz target ✓. Collecting each kind of data into a backup and restoring a backup to each destination in the Shell (`shell/backup.go`, §5) are implemented: unit tests against stand-ins for phone-smsd and telephonyd ✓. The page Settings › My device › Backup and restore and the `backup.*` capabilities for system apps only (§1, §5.1) are implemented: unit tests and a selftest case ✓ (text snapshots; the pixel snapshots' baselines are not recorded yet); backups are kept in the phone's own storage for now (§4). Handing the file to a computer over USB, writing it to a memory card, reading it again once written, choosing kinds and undoing a restore are **not implemented** (§1, §4, §8). **Not tried on a phone**.

## 0. What it does

The user backs up the whole phone's data into **one encrypted file** (encrypted with a passphrase), handed to a computer over USB or written to a memory card; after the phone is lost, broken or reset to factory settings, they restore from that file onto a wiped phone. No cloud is involved, and once the file leaves the phone only someone who knows the passphrase can open it.

| Data | What the backup holds | Where it is restored to |
|------|-----------------------|-------------------------|
| Contacts | `contacts/<n>.vcf`: the contacts kept on the phone (not those in an account's address book, §3), vCard 3.0, with photos, e-mail addresses, addresses, birthdays; at most 2 MB a file (reading back takes up to 4 MB) | The Shell's contacts, those of the same person merged into the one there (the same as importing from Files, [19](19-core-apps.md) §1) |
| Messages | `messages/<n>.json`: every message in the inbox and in "Blocked" (500 a file), read or unread, failed ones, multimedia messages' subject, text and a group's members; scheduled ones not yet sent are not | phone-smsd's `import`, those it has left out; blocked ones sorted again by the new phone's list ([32](32-messaging.md)) |
| Call log | `calls/<n>.json`: telephonyd's call log (at most 200 calls) | telephonyd's `log.import`, those it has left out |
| Calendar | The calendar app's data (one app's data, next row; the calendar's manifest says `"backup": true`) | The calendar app's storage |
| Photos, videos | `photos/<name>.<extension>`, `videos/<name>.<extension>`: the album's original files, but the samples the system comes with | The album, with their names and the times they were taken |
| Files | `files/<name>`: the documents and attachments in Files | Files, with their times |
| App data | `apps/<app ID>/…`: the storage (`<state directory>/apps/<ID>/`, but for a TypeScript app's file cache, `kario-cache/`) of the apps whose manifest says `"backup": true` | The same app's storage, when the app is installed and its manifest still says so |
| Notes | Kario has no notes app now; a notes app that marks itself as backed up comes in with the app data | As above |

What is not included is in §3.

## 1. How the user uses it

Settings › My device › Backup and restore (`apps/settings/backup.go`; typing 「设置 · 备份与恢复」, Settings · Backup and restore, in the command palette goes there too). Below is the page as it is; where it differs from the first design, what is not done yet is marked **not implemented** (§8).

1. **Back up**: "Back up this phone" (`b`), and enter a passphrase twice (at least 8 characters, `ui.BackupPassMin`; two that differ or one too short Settings points out at once, without asking the system; the passphrase is not kept on the phone, and the page says that forgetting it means the backup cannot be opened). It backs up the whole phone (choosing kinds **not implemented**) into `kario-<date>-<time>.kbak` in the phone's own storage (§4; choosing where it goes, "Computer (USB)" and a card **not implemented**). Before it starts it estimates the size (every entry's bytes plus 1%), and when that and the room the system keeps for itself do not fit it does not write, and the page says how much is free and about how much is needed (the same sentence as installing an app, `storageRoom`).
2. **Progress**: the page says "Backing up this phone…" and how much of how much is written (a progress bar; which kind and which item **not implemented**); while it is open it asks the system every second, and not at all when nothing runs. It can be stopped (`x`; once confirmed the half-written file is deleted, and the page says "Backup stopped: nothing was kept"). The phone does not sleep while it backs up or restores (as while copying files to a computer, [28](28-battery.md) §5; the log says `sleep: awake (backup or restore running)`); the screen may go off.
3. **Written**: the page says "Backed up · time · size", how many of each kind and the data of which apps; "Backups on this phone" lists the backups kept (time, size): OK restores one, `d` deletes it (confirmed). Reading the file again from the start once written (the passphrase, every chunk, every entry's SHA-256, §2.4; `backup.Verify` is there) is **not implemented**.
4. **Restore**: pick a backup in the list, press OK, enter the passphrase it was made with, "Open"; the system reads the header and the manifest off the event loop (the key derivation takes a while; the page shows it is busy), and the page lists what the backup holds: when, which phone, which system, how many of each kind, the data of which apps (§2.3's manifest); when the phone it was made on had no messaging or phone service it says there are no messages or no call log, and one sentence names what no backup holds (§3). "Restore" (`r`) starts it, first asking to confirm when the backup has app data that the data of those apps is replaced by the backup's. Progress and Stop as above (stopped, what came in so far stays). What is there already is not added again; at the end the page lists how many of each kind were added, were there already and failed, and whose app data was restored and whose not (not installed, or still running, §5). Choosing the file on a computer or a card, choosing kinds and "Undo this restore" are **not implemented**.
5. **Wrong passphrase**: "Open" only says "Wrong passphrase", without reading the rest of the file, and stays on the passphrase's page; a damaged file (half copied) gets "The backup is damaged" when restored, and what was restored before stays.
6. The last backup's or restore's result is kept in the Shell's memory: Settings ended and opened again shows it; after a Shell restart it is gone (**not implemented**: keeping it on disk).

## 2. The file format

Package `backup/`, with only Go's standard library and `golang.org/x/crypto/argon2`. Extension `.kbak`. Integers are big-endian.

### 2.1 The header and the keys

```
header = "KARIOBAK"(8) || version 1(1) || key derivation 1 = Argon2id(1) || threads(1) || 0(1)
         || passes(4) || memory in KiB(4) || chunk size(4) || salt(16) || mac(16)       56 bytes
key    = Argon2id(passphrase, salt, passes, memory, threads, 32 bytes) (RFC 9106)
k      = HKDF-SHA256(key, no salt, info = "kario-backup/1", 64 bytes)
mac    = the first 16 bytes of HMAC-SHA256(k[32:64], the header's 40 bytes before mac)
```

- The default parameters are RFC 9106's second recommended set: 3 passes, 64 MiB, 4 threads; 64 KiB chunks. One derivation takes 64 ms on the development machine (Xeon E5-2670 v3), estimated at under half a second on a Snapdragon 845 (**not tried on a phone**).
- Each backup takes a new salt (`crypto/rand`), so two backups with the same passphrase have different keys, and the chunk counter starting at 0 never repeats.
- The mac tells "wrong passphrase" from "damaged file": with the wrong passphrase (or a changed header) the mac does not match, and not one chunk is read.
- On reading, the header is untrusted (the file comes from a computer or a card): 1–16 passes, 1–16 threads, at least 8 × threads and at most 256 MiB of memory, chunks of 4 KiB–4 MiB; outside these the key is not derived and the file is not a backup (a file must not take the phone's memory and battery); a version or key derivation it does not know is "a later version".

### 2.2 The chunks

```
chunk i = AES-256-GCM(k[0:32], nonce = 0(3) || i(8) || last(1), plaintext, aad = header)
```

- Every chunk but the last holds exactly the chunk size of plaintext; the last holds less (none when the content ends on a chunk's edge), and its nonce's last byte is 1. So a file cut anywhere, chunks reordered, missing, added or taken from another backup do not open ("The backup is damaged").
- The header is every chunk's additional data: change any byte of the header and the chunks do not open either.
- It is written chunk by chunk and read chunk by chunk, and the whole backup is never in memory: writing and reading a 64 MiB video allocates, besides the key derivation's 64 MiB, a few chunks.

### 2.3 The content

The chunks' plaintext, joined, is a tar (POSIX.1-2001, PAX records for long names) of regular files only, in this order:

| Entry | Content |
|-------|---------|
| `manifest.json` | The manifest, always first: `format` (`kario-backup/1`), `created` (Unix seconds), `device` (the phone's name), `system` (the Kario version), `kinds` (each kind's `kind`, `count`, `bytes`), `apps` (each app's `id`, `name`, `version`, `files`, `bytes`), `left_out` (what is not backed up, §3). With the header and this entry read, what the backup holds can be listed without reading the whole file |
| `contacts/1.vcf`, `contacts/2.vcf`… | The contacts |
| `messages/1.json`… | The messages, an array of `ui.SMS` (only the fields `import` takes) |
| `calls/1.json`… | The call log, an array of `ui.TelLogEntry` |
| `photos/…`, `videos/…`, `files/…` | The album, Files; `/` and control characters become `_`, a name taken gets " (2)" |
| `apps/<app ID>/…` | App data, the paths those in the app's storage |
| `index.json` | The index, always last: every entry's (but the manifest's and its own) `name`, `size`, `sha256`, in the tar's order |

An entry's name is "kind/name", the kinds constants of package `backup` (`KindContacts`, `KindMessages`…), which `backup.KindOf` takes out; the restoring side counts a kind it does not know as not restored. Every entry's time (the tar's mtime) is the photo's, file's or app file's own.

### 2.4 What reading checks

A backup is a file from a computer or a card; even with the passphrase it is read as untrusted input:

- The first entry is the manifest (at most 1 MiB, with the right `format`), the last the index (at most 64 MiB), with at most 2²⁰ entries between them; nothing may follow the index, and the tar ends where the last chunk ends.
- Every entry is a regular file: symbolic links, hard links, directories, devices and GNU sparse files (a few bytes could read as terabytes of zeros) are damage. A name is a relative path split by `/`, every segment non-empty and not `.` or `..`, in valid UTF-8 without control characters or `\`, at most 1024 bytes and 255 a segment (`backup.ValidName`); a name appears once.
- Every entry read is hashed with SHA-256 (`Next` reads the rest of one the caller did not read to the end), and at the index each entry's name, size and SHA-256 are compared in turn; one missing, one more or one that differs is damage. `Verify` reads a whole file; it runs after a backup is written and before a restore.
- An error reading the file itself (the card taken out) is reported as it is, not as damage.

## 3. What is not included

| Not included | Why | After a restore |
|--------------|-----|-----------------|
| Accounts' passwords and tokens (the Kario account, CardDAV / CalDAV) | Sealed in this phone's keystore; in a file elsewhere they are no longer protected by it | Sign in again in Settings › Accounts; contacts and calendar sync down from the server |
| The lock PIN, fingerprints | Fingerprint templates do not leave the phone; the PIN is set again on the new phone | Set them again |
| Payment cards, the keys of fingerprint payment, access cards | Bound to the device ([30](30-nfc.md), [31](31-lock-and-biometrics.md)) | Add them again in their apps and in Wallet |
| Wi-Fi and VPN passwords, Bluetooth pairings | Settings, not the user's data; v1 does not back up settings | Connect and pair again |
| The apps themselves | Installed again from the store (**not implemented**: a restore listing the apps the backup has data of that are not installed) | — |
| The data of apps that do not mark themselves as backed up | The app decides (the manifest's `backup`) | — |
| The music library | Copied from a computer in the first place, and often large | Copy it in over USB again ([27](27-usb-typec.md) §3.1) |
| System settings (ringtones, theme, alarms…) | Not in v1 | Set them again |
| Contacts in an account's address book | They are on the server; backed up and synced again they would be there twice | Sync down once signed in |
| Scheduled messages not yet sent, drafts | `import` would take them as sent | Write them again |

The manifest's `left_out` carries their codes (`accounts`, `account-contacts`, `lock`, `cards`, `wifi`, `bluetooth`, `settings`, `app-code`, `app-data`, `music`, `scheduled`, `drafts`), and the restore page lists them from it. When phone-smsd or telephonyd is not there at backup time (a machine without a modem), `left_out` also gets `messages` or `calls`, and the backup is written all the same.

## 4. Where it goes: a computer and a memory card

For now backups are kept in the phone's own storage: `<state directory>/backups/` (the Shell's directory, which apps cannot see), written as `<name>.kbak.part`, then fsync, a rename and an fsync of the directory; a `.part` there while no backup or restore runs is what a power cut left, and listing the backups deletes it (`shell/backuprun.go`). The copy on the phone only helps after deleting something by mistake or when an app's data went bad; a factory reset, or the phone lost or broken, takes it too, so it has to go to a computer or a card as below. This directory is what the "Backups" storage of the first item below holds. What follows is a design, **not implemented**.

- **Computer (USB, MTP)**: with the computer trusted and File transfer chosen ([27](27-usb-typec.md) §3.3), there is one more, read-only storage "Backups" holding the backups written and checked; the computer drags them out. To restore, the computer drags a `.kbak` into "Backups". Not through "Files": a file there is at most 16 MB.
- **Computer (developer channel)**: in developer mode, `kario device backup -o phone.kbak` and `kario device restore phone.kbak` go over USB's developer channel ([27](27-usb-typec.md) §4); the user still confirms on the phone's screen and enters the passphrase there; the passphrase does not go through the computer.
- **Memory cards, USB sticks**: the Shell does not mount removable storage now (only the rescue mode reads vfat and exFAT, [43](43-phone-partitions.md) §8.4). To add: only vfat and exFAT on the USB bus and on SD cards, `nosuid,nodev,noexec`, backups written into the card's `Kario/Backups/`. The OnePlus 6T has no card slot; it takes a USB stick or a card reader on USB-C (the phone as USB host, [27](27-usb-typec.md) §2.1); what to try on the 6T is in [39](39-oneplus-6t.md) §14.53 (the key derivation and the page in Settings for now).
- A backup is written as `name.kbak.part` and renamed once checked; without room (the estimated size plus 1%) it says so before starting.

## 5. Restoring

`shell/backup.go`: `backupGather` (what a backup holds), `backupWrite` (writing it) and `backupRestore` (restoring), all run off the event loop; the Shell's own data (contacts, the album, Files, the list of apps) is taken and put through `onLoop`. Implemented, unit tests ✓ (§7); choosing kinds and undoing are **not implemented**.

- Entries are read one by one, each handed to where it goes as it is read (§0's table), what is there already left out:
  - Contacts: read with `contacts.Parse`, spelled in pinyin with the input method's dictionary, and merged into the same person by `ImportMerging` (the same as moving phones, [36](36-device-switch.md) §7); new and merged ones both count as "added".
  - Messages, the call log: handed to phone-smsd's `import` and telephonyd's `log.import` 500 at a time; those they say they have count as "left out"; with the service not there, that batch counts as "not restored" and reading goes on.
  - Photos: at most 8 MB; one with the same name, size and time taken in the album is left out, any other goes through `media.add` (decoded and given a thumbnail on the event loop, as one copied in over USB). One that is not a PNG or JPEG is not restored.
  - Videos (`.webm` and `.mp4` only) and files: first copied off the event loop into the album's directory (`copyToLibrary`; the half file a power cut leaves goes at the next start), then renamed into the album or Files; a file counts as there already by name and size, a name taken gets " (2)" by Files' own rule.
- App data: with the app installed and its manifest still saying `"backup": true`, the app's entries are written into `<state directory>/apps/<ID>.gone-<n>/` beside its storage (with their times); only once the whole backup has read back and matched the index does it go in: a running app is asked to end first (waiting at most until it would be killed at the latest, and 1 s: the 3-second grace and at most 6 s of its waits for a CPU and for the disk left out, 10 s in all, [17](17-app-sandbox.md) §5.5; one still running is not swapped and counts as not restored), on a device every staged file is given to the app's uid (`appUID`, `ownDataDir`), then `renameat2(RENAME_EXCHANGE)` exchanges the two directories in one step and the old data is deleted. A file system that cannot exchange them has the old data renamed aside first and the new moved in (a power cut between leaves the app no data). After a power cut the staging directory and the one moved aside are both named `<ID>.gone-<n>`, which the Shell deletes at the next start (`recoverPackages`, as with what an uninstall leaves). An app that is not installed or not marked, or whose paths do not fit (a file named as a directory), counts as not restored, and no data is kept.
- Wrong passphrase: no entry is read. Damage found half way stops it: the contacts, messages, photos… restored before stay (every chunk was checked, so what came in is right), and no app's data is swapped in.
- The result (`backupResult`): how many of each kind were added, left out and not restored, the apps whose data was restored and those whose was not, and the backup's manifest.

### 5.1 The capabilities for Settings: `backup.*`

`shell/backuprun.go`, for apps with the `system` permission only (Settings), platform level 2 ([22](22-developer-api.md) §2.2); the compatibility probe `cts/probe` checks that any other app calling each one is refused for want of the permission.

- One backup or restore at a time, run in a goroutine off the event loop; the progress (bytes) and Stop go through atomic variables, and at the end the result is taken in on the loop (`ui.BackupLast`): how it ended (`done`, `stopped`, `failed`; a failure's `error` says why: wrong passphrase, the backup is damaged, not a Kario backup, a backup of a later version, the storage filled up, anything else as it is), how many of each kind (for a restore added, there already and failed), and the apps' names.
- `backup.state`: `{state, file?, done?, total?, files?, free, error?, last?}`; `state` is `idle`, `writing` or `restoring`, `files` the backups kept (name, size, time, newest first; listed afresh each time while nothing runs), `free` the bytes left on the data partition. Every capability below answers with it.
- `backup.start` `{passphrase}`: refused for a passphrase of fewer than 8 characters or while one runs; starts writing, the file named by the time.
- `backup.open` `{file, passphrase}`: reads the header and the manifest; the answer has an `info` too (`{file, created, device?, system?, kinds, apps?, left_out?}`); a wrong passphrase is the error "Wrong passphrase". One is opened at a time (each key derivation takes 64 MiB): another before the first's answer is refused, and Settings does not send one meanwhile.
- `backup.restore` `{file, passphrase}`: starts restoring; refused while one runs.
- `backup.stop`: stops the one that runs (at its next chunk read or written).
- `backup.delete` `{file}`: deletes a kept backup (not the one in use).
- `file` can only be the name of a `.kbak` file in the backups directory (no `/`, not starting with `.`); anything else is "No such backup".

## 6. How an app marks itself as backed up

The manifest ([22](22-developer-api.md) §1) gets `"backup": true`: the system backs up the app's storage (`storage` and the files it writes, `<state directory>/apps/<ID>/`) and restores it to the same app, installed. Caches and what can be fetched from a server again should not go into the storage, or the app should not mark itself; the directory of a TypeScript app's `cache` ([22](22-developer-api.md) §9.2), `kario-cache/`, is not backed up (`TestBackupRestore`). The manifest field (the Shell's `Manifest.Backup`) and the calendar app's mark are there; store packages and [22](22-developer-api.md) §1's description of the manifest do not have the field yet (**not implemented**). A backup takes regular files only (symbolic links and names that do not fit a backup are skipped); an app whose storage holds no file at all (the calendar right after the first boot, nothing saved yet) is not in the manifest's `apps`, so a restore neither asks about nor replaces its data (from 2026-12-10; before, the manifest listed it, Settings asked whether to replace it, and the restore replaced nothing; `TestBackupLeavesOutAppsWithoutData` fails on the code before).

## 7. Tests

`backup/backup_test.go`:

- Written and read back: the manifest, every entry's name, content and time, the index's SHA-256 the same as computed apart; long Chinese names (PAX), empty entries, an entry of exactly one chunk; `Written` is the file's size.
- Entries read in part or not at all are checked against the index too: one byte changed in an entry nobody read is still damage.
- Chunk edges: plaintexts of 0, 1, the chunk size less one, the chunk size, one more, two chunks… are all "full chunks + a shorter last one", of the right length, and read back the same; the last chunk must be marked last (a short chunk in the middle not marked last does not open; with this check taken out the test fails).
- A wrong passphrase (one character off, a space more, another case) is `ErrPassphrase`; files that are not backups (empty, text, zip, only the first 8 bytes), a later version, another key derivation.
- The header's limits: 1 GiB of memory, 1000 passes, 0 passes, 0 and 64 threads, chunks too small and too large, a reserved byte not zero, all refused within 1 s, without deriving; the writing side does not write parameters a phone cannot open either.
- Truncation: cut every 61 bytes and a byte before and after every chunk's edge, none opens; a byte more does not either. One byte changed: in the header a wrong passphrase (or refused), in a chunk damage. Chunks reordered, one missing, repeated, no last chunk, the last chunk early, another backup's chunk: all damage.
- With the key, still read as untrusted (any tar sealed with the test's key): no manifest, the manifest not first, another format, a manifest that is not JSON, no index, an index one short, not matching the content, renaming, something after the index, the same entry twice, a second manifest, `../`, an absolute path, an empty segment, `\`, control characters, symbolic links, hard links, directories, devices, junk after the tar's end, not a tar, empty, cut inside an entry: all damage; **a GNU sparse file** (one byte reading as 64 MiB of zeros, with an index that matches) is damage (with this check taken out the test fails: it reads).
- Names: `../x`, `/x`, `a//b`, `a/`, `./a`, `\`, NUL, tab, C1 control characters, segments and names too long, not UTF-8, the manifest's and the index's names and a name twice are refused.
- A source shorter than it said or failing to read fails that entry and those after it, `Close` fails, and the file left does not verify. Errors reading the file itself (the card taken out) are reported as they are.
- Streaming: a 64 MiB entry written and read once through a pipe allocates two key derivations and a few chunks, not the entry.
- `testdata/v1.kbak`: an archive written with a fixed salt; the writing side today writes the same file byte for byte, and the reading side reads it: change the format and this test fails (`go test ./backup -update` rewrites it, only when changing the format on purpose).
- Fuzz target `FuzzOpen` ([17](17-app-sandbox.md) §9): whole files (with cheap key derivations only) and any content sealed with the right key; invariants: only the package's errors, no panic, no entry read with a bad name, no more read than an entry's size, an index that verifies is what was read. Go's fuzzing engine does not run on this development machine (0 runs a second after the baseline, and the same for `smsbackup`'s `FuzzParse`), so the same function was fed randomly mutated inputs (cut, inserted, deleted, changed bytes) for 60 s instead: 750,000 inputs, no problem.

`shell/backup_test.go` (the Shell's side; the stand-ins for phone-smsd and telephonyd list, import, and leave out what they have):

- The old phone has three contacts (one with a photo, one in an account's address book), five messages (one failed, one scheduled, one multimedia group message, one in "Blocked"), two calls, a photo, a video, a file in Files whose name has a `/`, and data of the calendar (marked), a game (not) and notes (marked); the backup holds exactly the entries it should (no sample photos, no account contact, no scheduled message, no game data), with the right counts, apps, phone name and `left_out` in the manifest; progress is the total at the end.
- Restored onto another phone with the calendar and the game installed, no notes app, and other data in the calendar: the right count of each kind added; contacts' photo, pinyin and notes; messages' read state, failure, multimedia subject and members; calls' duration; the photo's name, time and size; the video's and file's content and time; the calendar's data swapped whole for the backup's (the extra file there before is gone, files keep their times); notes counted as not restored; no staging directory or half file left. Restored again: nothing added, each kind left out.
- A wrong passphrase: nothing restored; the last 100 bytes cut off: damage, the calendar's data not swapped, no staging directory left.
- Without phone-smsd and telephonyd a backup is still written, with `messages` and `calls` in `left_out`.
- Names: a name taken, `/`, NUL, `..`, blanks and a long Chinese name all become names `ValidName` takes. `backupSwap`: two directories exchanged, and moved in when there was no data.
- The uid on a device (when `Sandboxed`) is not run on the development machine (it needs root): **not verified**.

`shell/backuprun_test.go` (`backup.*`):

- A passphrase of 7 characters is refused; started, it answers `writing`, and another start or a restore is refused (one runs already); written, the result is `done` with the size, each kind's count and the two apps' names, and the backups directory holds that one file (no `.part`).
- Opened with a wrong passphrase it is "Wrong passphrase", with the right one it lists the phone's name, the time, the 6 kinds, the apps and `left_out`; copied to another phone and restored, each kind was added, the calendar's app data restored and the notes' not (not installed; the name from the manifest); restored again, everything was there already. Deleted, the directory is empty; `""`, the deleted one, `../`, `x.txt`, `.x.kbak` and the directory's name are "No such backup", and a file outside the backups directory is left alone.
- A `.part` a power cut left is not listed and is deleted; stopped before it writes: `stopped`, no file, no error; a restore stopped: `stopped`; a backup with its last 100 bytes cut off fails to restore, "The backup is damaged"; with the simulated storage down to 1 MB it does not write, the reason being not enough storage, and `free` is the simulated figure.
- While a backup runs the phone does not sleep (`backup or restore running`) and its standby phase stays awake; after it, as before.
- An app marked as backed up whose storage has no file yet is not in the manifest's `apps` (`TestBackupLeavesOutAppsWithoutData`, failing on the code before).

`apps/settings/backup_test.go` (the pages):

- No backups; a backup kept (the row's time and size, OK restores, deleting asks first); the last backup; one being written (the progress bar at 1/4, only Stop); one restoring; the last restore failed (the counts there already and failed, the apps restored and not); a backup stopped; what a backup holds (the sentence for no messaging service, the question that the app data is replaced, none without app data).
- Pressing through from My device: two passphrases that differ or a short one only get a toast, nothing asked of the system; right, the page is back and shows the backup being written, asks every second, and no more once it was written; Open shows it is busy, a wrong passphrase gets a toast and stays on the passphrase's page, the right one shows what the backup holds, Restore sends the same passphrase and Settings then forgets it; no more asking once restored; deleting.

The selftest case 「备份与恢复」 (Backup and restore; the first in `#part switch` of `shell/selftest.script`, on the state after the boot): two passphrases that differ, a short one, the backup, opening with a wrong passphrase and with the right one, restoring on the same phone (all there already), deleting it; snapshots `backup-done`, `backup-info`, `backup-restored` (the times, sizes and free space masked, `unstable.txt`).

## 8. Not done

- Undoing a restore (moving phones has it, [36](36-device-switch.md) §7: the new IDs recorded, deleted on undo), choosing kinds (to back up and to restore).
- Reading a backup again once written (`backup.Verify` is there), the page saying "Backup checked".
- The progress is in bytes only: which kind, which item; a notification when a backup or restore ends with the page closed; the last result kept on disk (still there after a Shell restart).
- Destinations: MTP's "Backups" storage, the developer channel's `kario device backup` / `restore`, mounting memory cards and USB sticks (§4).
- The manifest's `backup` in store packages and in [22](22-developer-api.md) §1 (§6), a restore listing the apps that are not installed.
- A restore decodes photos on the event loop (as USB does): thousands of photos stall the screen now and then, and decoding should move off the loop.
- Incremental backups (only what changed), scheduled automatic backups, a tool to open and check a backup on a computer (`kario backup verify`).
- **Not tried on a phone**: the key derivation's time on a Snapdragon 845, the speed over USB and onto a card, the battery a backup uses.
