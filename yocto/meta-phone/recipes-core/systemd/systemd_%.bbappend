FILESEXTRAPATHS:prepend := "${THISDIR}/files:"

# journalctl checks a journal file's header as it opens it, and journald
# updates the header's fields of an entry it appends one at a time: an
# append between two of the checks' reads made the file look damaged, and
# journalctl left out the file journald was writing to, saying so on
# stderr alone ("is truncated, ignoring file") and exiting 0. This boot's
# lines were then not there for what reads them (the Shell's kernel
# warnings and unit watchdog, problem reports, the selftest;
# 40-testing.md §13.8). systemd's main branch checks the header again
# before it gives up on the file (0001, systemd issue 40053); it goes with
# OE's move to a release that has it.
SRC_URI += "file://0001-journal-file-retry-header-validation-on-torn-reads-f.patch"
