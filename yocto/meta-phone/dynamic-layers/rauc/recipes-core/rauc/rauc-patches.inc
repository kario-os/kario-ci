# RAUC's patches, the system's (rauc_%.bbappend) and rescue mode's
# (rauc-rescue) alike. An adaptive install mapped the bundle's block hash
# index; a streamed one whose download stayed down after RAUC's retries
# then died of SIGBUS reading it, with no error (25-system-update.md §3.1).
# The index is copied to RAUC's data directory and mapped from there
# (0001, rauc/rauc#2037, its slots' indexes read once before they are
# mapped: 0002), or read into memory where the data partition is full
# (0003), so that such an install ends with RAUC's error and stays
# adaptive.
SRC_URI += "file://0001-src-hash_index-copy-bundle-index-to-the-slot-data-di.patch \
            file://0002-src-hash_index-read-index-files-once-before-mapping-.patch \
            file://0003-src-hash_index-read-the-bundle-index-into-memory-if-.patch"
