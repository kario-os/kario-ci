package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withdrawApp reports a call as a VoIP app does for its push, and
// withdraws it when its server says the caller hung up.
const withdrawApp = `import * as kario from "kario";

kario.on("start", () => {
  kario.reset({ id: "main", title: "Calls", body: [{ kind: "text", text: "ready" }] });
  kario.notify({ id: "ring:1", kind: "call", title: "Zhang San" });
});
kario.on("event", (name, value) => {
  if (name === "push" && value === "hangup") kario.withdrawCall?.("ring:1");
});
`

const withdrawTest = `import { expectEqual, launch, test } from "@kario/test";

test("the caller hangs up before the answer", async () => {
  const app = await launch();
  await app.wait("ready");
  expectEqual(app.notifications.map((n) => n.id), ["ring:1"], "the call");
  expectEqual(app.withdrawnCalls, [], "withdrawn before the hang-up");
  await app.event("push", "hangup");
  expectEqual(app.withdrawnCalls, ["ring:1"], "withdrawn");
});
`

// kario test's fake Shell keeps the calls the app withdrew (withdrawCall,
// 22-developer-api.md §3) as it keeps its notifications, and the SDK's
// types know the export.
func TestKarioTestWithdrawCall(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": withdrawApp, "test/main.test.ts": withdrawTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 1\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}
