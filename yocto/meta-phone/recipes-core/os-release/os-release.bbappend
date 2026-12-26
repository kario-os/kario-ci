# A release's version (PHONE_VERSION: make product VERSION=, kario-internal's
# make release) as os-release's IMAGE_VERSION, which tools/productcheck.py
# reads from the image; os-release leaves an empty field out, so a
# development build's is as before.
PHONE_VERSION ??= ""
IMAGE_VERSION = "${PHONE_VERSION}"
OS_RELEASE_FIELDS:append = " IMAGE_VERSION"
