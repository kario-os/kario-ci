SUMMARY = "phone-bundle-otherdevice: the same update, signed with the update key, for another machine"
DESCRIPTION = "For the update test: installing it must fail on its compatible (R37)."

require phone-bundle.bb

RAUC_BUNDLE_COMPATIBLE = "kario-other-device"
