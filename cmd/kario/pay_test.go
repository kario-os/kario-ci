package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// KarioUI's requestPayment under kario test: it asks intent.invoke "pay"
// with the order and nothing else and resolves to the payment's result;
// the system's refusal rejects.
func TestKarioUIRequestPayment(t *testing.T) {
	n := node(t)
	dir := newTestProject(t)
	for name, src := range map[string]string{"src/main.ts": payApp, "test/main.test.ts": payTest} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := testOutput(t, dir, testOptions{node: n, lang: "en"}); err != nil || !strings.Contains(out, "ℹ pass 2\n") {
		t.Fatalf("%v:\n%s", err, out)
	}
}

const payApp = `import { Text, app, page, requestPayment, state } from "@kario/ui";

const said = state("paying");

const Main = page("main", () => ({ title: "Cafe", body: [Text(said.value)] }));

app({
  root: Main,
  onStart: async () => {
    try {
      const r = await requestPayment("kpay1.order.sig");
      said.set(r.status + " " + r.out_trade_no + " " + r.trust);
    } catch (e) {
      said.set("refused: " + (e instanceof Error ? e.message : String(e)));
    }
  },
});
`

const payTest = `import { expectEqual, launch, test } from "@kario/test";

test("requestPayment hands over the order and reads the result", async () => {
  const app = await launch({
    capabilities: {
      "intent.invoke": () => ({
        app: "com.example.pay",
        ok: true,
        result: JSON.stringify({ status: "paid", out_trade_no: "CAFE-0001", prepay_id: "pp_1", app: "com.example.pay", trust: "notify" }),
      }),
    },
  });
  await app.wait("paid CAFE-0001 notify");
  expectEqual(app.calls.find((c) => c.cap === "intent.invoke"), { cap: "intent.invoke", args: { action: "pay", payload: '{"order":"kpay1.order.sig"}' } }, "the call");
});

test("requestPayment rejects when the system does not hand the order over", async () => {
  const app = await launch({
    capabilities: {
      "intent.invoke": () => {
        throw new Error("the order is for com.example.cafe, not for com.example.thief");
      },
    },
  });
  await app.wait("not for com.example.thief");
});
`
