package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// KarioUI's seal, unseal and unsealText under kario test: strings go as
// UTF-8 and bytes as they are, in base64; sealGone tells a cleared key
// from a value that is not the app's.
func TestKarioUISeal(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": sealApp, "test/main.test.ts": sealTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 2\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const sealApp = `import { Text, app, page, seal, sealGone, state, unseal, unsealText } from "@kario/ui";

const said = state("sealing");

const Main = page("main", () => ({ title: "Chat", body: [Text(said.value)] }));

app({
  root: Main,
  onStart: async () => {
    const text = await unsealText("token", await seal("token", "caf\u00e9"));
    const bytes = await unseal("bytes", await seal("bytes", new Uint8Array([0, 255, 7])));
    try {
      await unseal("token", "k1.old");
      said.set("an old one opened");
    } catch (e) {
      said.set(text + " " + Array.from(bytes).join(",") + " " + (sealGone(e) ? "gone" : "refused: " + String(e)));
    }
  },
});
`

const sealTest = `import { expectEqual, launch, test } from "@kario/test";

function keystore(old: string) {
  return {
    "keystore.seal": (a: { purpose: string; data: string }) => ({ sealed: "k1." + a.purpose + "." + a.data }),
    "keystore.unseal": (a: { purpose: string; sealed: string }) => {
      const [, purpose, data] = a.sealed.split(".");
      if (a.sealed === "k1.old") throw new Error(old);
      if (purpose !== a.purpose) throw new Error("not sealed by this app for this purpose, or changed");
      return { data };
    },
  };
}

test("seal and unseal carry strings as UTF-8 and bytes as they are", async () => {
  const app = await launch({ capabilities: keystore("the key it was sealed under is gone") });
  await app.wait("caf\u00e9 0,255,7 gone");
  expectEqual(app.calls.find((c) => c.cap === "keystore.seal"), { cap: "keystore.seal", args: { purpose: "token", data: "Y2Fmw6k=" } }, "the call");
});

test("sealGone is only a cleared key", async () => {
  const app = await launch({ capabilities: keystore("not sealed by this app for this purpose, or changed") });
  await app.wait("not sealed by this app");
});
`
