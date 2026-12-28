package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An app's own picture from KarioUI, under kario test: putImage sends the
// bytes in a sealed MemFile with the call (memFile) and resolves to the
// system's answer, dropImage to whether there was one; Image carries
// imageSrc and the thumbnail. With no MemFile to be had (64 files open)
// the bytes go inline in base64 (more than one chunk of the conversion).
func TestKarioUIPictures(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": pictureApp, "test/main.test.ts": pictureTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 1\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

// putImage given a KarioFile sends the file itself with the call (call's
// { files }), the app keeping it: kario test's fake Shell sees its bytes
// on the call.
func TestKarioUIPictureFile(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": filePictureApp, "test/main.test.ts": filePictureTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 1\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const filePictureApp = `import { Text, app, call, page, putImage, state } from "@kario/ui";

const said = state("picking");

const Main = page("main", () => ({ title: "Pictures", body: [Text(said.value)] }));

app({
  root: Main,
  onStart: async () => {
    const f = (await call("media.pick", { kind: "image" })).files[0];
    const info = await putImage("pic", f);
    said.set("put " + info.w + "x" + info.h + "; open " + !f.closed);
    f.close();
  },
});
`

const filePictureTest = `import { expectEqual, launch, test, withFiles } from "@kario/test";

const png = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3]);

test("putImage sends a picked file as itself", async () => {
  const app = await launch({
    capabilities: {
      "media.pick": () => withFiles({ id: "media:p1", kind: "image", title: "Sunset", mime: "image/png" }, png),
      "image.put": (a: { id: string }) => ({ id: a.id, w: 3, h: 2, mime: "image/png" }),
    },
  });
  await app.wait("put 3x2; open true");
  expectEqual(app.calls.find((c) => c.cap === "image.put"), { cap: "image.put", args: { id: "pic" }, files: [png] }, "the call");
  expectEqual(app.openFiles, 0, "files left open");
});
`

const pictureApp = `import * as kario from "kario";
import { Image, Text, act, app, dropImage, imageSrc, page, putImage, state } from "@kario/ui";

const said = state("putting");
const bytes = new Uint8Array(70000).map((_, i) => i % 251);
const thumb = { hash: "1QcSHQRnh493V4dIh4eXh1h4kJUI", w: 3, h: 2 };

const Main = page("main", () => ({
  title: "Pictures",
  body: [Text(said.value), Image(imageSrc("pic"), { id: "pic", thumb })],
  actions: [
    act("full", "Full", async () => {
      const held: kario.MemFile[] = [];
      for (;;) {
        try {
          held.push(kario.memFile());
        } catch {
          break;
        }
      }
      const info = await putImage("inline", bytes);
      for (const f of held) f.close();
      said.set("inline " + info.w + "x" + info.h + " with " + held.length + " open");
    }),
  ],
  right: act("drop", "Drop", async () => said.set("dropped " + (await dropImage("pic")))),
}));

app({
  root: Main,
  onStart: async () => {
    const info = await putImage("pic", bytes.buffer, { screen: "main" });
    said.set("put " + info.w + "x" + info.h + " " + info.mime);
  },
});
`

const pictureTest = `import { expectEqual, launch, test } from "@kario/test";

test("putImage, dropImage, Image with a thumbnail", async () => {
  const app = await launch({
    capabilities: {
      "image.put": (a: { id: string }) => ({ id: a.id, w: 3, h: 2, mime: "image/png" }),
      "image.drop": () => ({ dropped: true }),
    },
  });
  await app.wait("put 3x2 image/png");
  const bytes = new Uint8Array(70000).map((_, i) => i % 251);
  expectEqual(app.calls.find((c) => c.cap === "image.put"), { cap: "image.put", args: { id: "pic", screen: "main" }, files: [bytes] }, "the call");
  const img = app.screen.body.find((n) => n.kind === "image");
  expectEqual([img?.src, img?.thumb], ["image:pic", { hash: "1QcSHQRnh493V4dIh4eXh1h4kJUI", w: 3, h: 2 }], "the image node");
  await app.key("f2");
  await app.wait("dropped true");
  expectEqual(app.calls.at(-1), { cap: "image.drop", args: { id: "pic" } }, "the drop");
  await app.choose("Full");
  await app.wait("inline 3x2 with 64 open");
  let bin = "";
  for (let i = 0; i < 70000; i++) bin += String.fromCharCode(i % 251);
  expectEqual(app.calls.at(-1), { cap: "image.put", args: { id: "inline", data: btoa(bin) } }, "the call with no MemFile to be had");
});
`

// A photo viewer in KarioUI, under kario test: Image passes turn, prev and
// next on as the node's, ← → (the page's actions) going round the photos
// with each node naming the two beside it, and the photo turning as the
// phone is held (the orientation event).
func TestKarioUIPhotoViewer(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": viewerApp, "test/main.test.ts": viewerTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 1\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const viewerApp = `import { Image, act, app, page, state } from "@kario/ui";

const photos = ["media:p1", "media:p2", "media:p3"];
const at = state(0);
const turn = state(0);
const turns: Record<string, number> = { "right-up": 1, "bottom-up": 2, "left-up": 3 };

const Viewer = page("viewer", () => {
  const k = photos.length;
  const i = at.value;
  return {
    title: "Photo " + (i + 1) + "/" + k,
    body: [Image(photos[i], { id: "photo", rows: 14, turn: turn.value, prev: photos[(i + k - 1) % k], next: photos[(i + 1) % k] })],
    actions: [
      act("prev", "Previous", () => at.set((i + k - 1) % k), { key: "left" }),
      act("next", "Next", () => at.set((i + 1) % k), { key: "right" }),
    ],
  };
});

app({
  root: Viewer,
  onEvent: (name, value) => {
    if (name === "orientation") turn.set(turns[JSON.parse(value).upright] ?? 0);
  },
});
`

const viewerTest = `import { expectEqual, launch, test } from "@kario/test";

test("Image's turn, prev and next", async () => {
  const app = await launch();
  const photo = () => {
    const n = app.find("photo");
    return [n?.src, n?.prev, n?.next, n?.turn];
  };
  expectEqual(photo(), ["media:p1", "media:p3", "media:p2", 0], "the first photo");
  await app.key("right");
  expectEqual(photo(), ["media:p2", "media:p1", "media:p3", 0], "the next one");
  await app.event("orientation", JSON.stringify({ watching: true, orientation: "right-up", upright: "right-up" }));
  expectEqual(photo(), ["media:p2", "media:p1", "media:p3", 1], "turned with the phone");
  await app.key("left", 2);
  expectEqual(photo(), ["media:p3", "media:p2", "media:p1", 1], "round to the last");
});
`
