package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An app's own picture from KarioUI, under kario test: putImage sends the
// bytes inline in base64 (more than one chunk of the conversion) and
// resolves to the system's answer, dropImage to whether there was one;
// Image carries imageSrc and the thumbnail.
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

const pictureApp = `import { Image, Text, act, app, dropImage, imageSrc, page, putImage, state } from "@kario/ui";

const said = state("putting");
const bytes = new Uint8Array(70000).map((_, i) => i % 251);
const thumb = { hash: "1QcSHQRnh493V4dIh4eXh1h4kJUI", w: 3, h: 2 };

const Main = page("main", () => ({
  title: "Pictures",
  body: [Text(said.value), Image(imageSrc("pic"), { id: "pic", thumb })],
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
  let bin = "";
  for (let i = 0; i < 70000; i++) bin += String.fromCharCode(i % 251);
  expectEqual(app.calls.find((c) => c.cap === "image.put"), { cap: "image.put", args: { id: "pic", screen: "main", data: btoa(bin) } }, "the call");
  const img = app.screen.body.find((n) => n.kind === "image");
  expectEqual([img?.src, img?.thumb], ["image:pic", { hash: "1QcSHQRnh493V4dIh4eXh1h4kJUI", w: 3, h: 2 }], "the image node");
  await app.key("f2");
  await app.wait("dropped true");
  expectEqual(app.calls.at(-1), { cap: "image.drop", args: { id: "pic" } }, "the drop");
});
`
