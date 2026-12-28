#!/bin/sh
# The pictures of examples/studio-tour/README.md: the example's previews as
# Kario Studio draws them (kario preview, phone-paint) on four form factors,
# and its list page again after the edit the walkthrough makes (the counts
# line moved above the list and coloured), once in Chinese and once in
# English, made small (tools/pngshrink) into examples/studio-tour/shots/.
#   scripts/studio-tour-shots.sh      (after make build paint)
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
kario=${KARIO:-$here/build/bin/kario}
out=$here/examples/studio-tour/shots
touch=bar-t9:1080x2180@4.5
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
(cd "$here" && go build -o "$tmp/pngshrink" ./tools/pngshrink)
mkdir -p "$out"
# preview DEVICES: kario preview of $app on DEVICES, its list in $tmp/preview.json.
preview() {
	"$kario" preview -json -lang "$lang" -device "$1" "$app" >"$tmp/preview.json" 2>"$tmp/preview.log" ||
		{ cat "$tmp/preview.log"; exit 1; }
}
# pic TARGET PREVIEW: the picture kario preview listed for them (it names
# the target's directory, bar-t9_1080x2180_4.5 for $touch).
pic() {
	python3 - "$tmp/preview.json" "$1" "$2" <<'EOF'
import json, sys

files = [i["file"] for i in json.load(open(sys.argv[1])) if (i["target"], i["name"]) == (sys.argv[2], sys.argv[3])]
if not files:
    sys.exit("studio-tour-shots: kario preview drew no %s on %s" % (sys.argv[3], sys.argv[2]))
print(files[0])
EOF
}
for lang in zh-Hans en; do
	app=$tmp/app-$lang
	cp -r "$here/examples/studio-tour" "$app"
	rm -rf "$app/build" "$app/.kario" "$app/shots"
	preview "bar-t9,bar-qwerty,communicator,$touch"
	small=$tmp/small-$lang
	big=$tmp/big-$lang
	mkdir -p "$small" "$big"
	for n in list-full detail form-error large-text; do
		cp "$(pic bar-t9 "$n")" "$small/$n.png"
	done
	cp "$(pic bar-qwerty list-full)" "$small/qwerty-list-full.png"
	cp "$(pic communicator list-full)" "$small/communicator-list-full.png"
	cp "$(pic "$touch" list-full)" "$big/touch-list-full.png"
	python3 - "$app/src/main.ts" <<'EOF'
import sys

path = sys.argv[1]
src = open(path, encoding="utf-8").read()
counts = '          Text(tr("Books: %d · finished: %d", all.length, done), { style: "dim" }),\n'
lst = "          List(shown(all, s), (b) =>\n"
if counts not in src or lst not in src:
    sys.exit("studio-tour-shots: src/main.ts no longer has the lines README.md edits")
src = src.replace(counts, "").replace(lst, counts.replace('"dim"', '"ok"') + lst)
open(path, "w", encoding="utf-8").write(src)
EOF
	preview bar-t9
	cp "$(pic bar-t9 list-full)" "$small/list-full-edited.png"
	suffix=
	[ "$lang" = zh-Hans ] || suffix=.$lang
	"$tmp/pngshrink" -scale 2 -colors 16 -suffix "$suffix" -o "$out" "$small"/*.png
	"$tmp/pngshrink" -scale 4 -colors 16 -suffix "$suffix" -o "$out" "$big"/*.png
done
ls -l "$out"
