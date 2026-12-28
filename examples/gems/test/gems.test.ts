// The sample under a fake Shell (kario test): a consumable is delivered once
// per transaction and then finished, a kept product shows as bought once
// restoring brings it back, a cancelled purchase says nothing, one left
// unpaid says so and is delivered when it comes paid as store.update, one
// waiting for a parent says so and, declined, delivers nothing, and a
// membership opens the Store to be managed, hears of its price going up
// and ends by store.update. Paid on a full disk, the purchase is not
// finished, the system says so, and Restore purchases keeps it once there
// is room.
import { expectEqual, launch, test } from "@kario/test";

const products = [
  { id: "gems_100", kind: "consumable", title: "100 gems", price: 100, price_text: "¥1.00" },
  { id: "gold_theme", kind: "nonconsumable", title: "Gold theme", price: 1200, price_text: "¥12.00" },
];

function purchase(product: string, kind: string, transaction: string) {
  return { receipt: "{}", transaction, original: transaction, product, kind, quantity: 1, purchased: 1, environment: "sandbox" };
}

test("gems are delivered once per purchase, then finished", async () => {
  const app = await launch({
    storage: {},
    capabilities: {
      "store.products": () => products,
      "store.buy": (args) => purchase(args.product, "consumable", "t1"),
      "store.finish": () => ({ finished: true }),
      "store.purchases": () => [purchase("gems_100", "consumable", "t1")],
    },
  });
  await app.wait("100 gems");
  app.expect("Gems: 0");
  await app.press("p:gems_100");
  app.expect("Gems: 100");
  expectEqual(app.calls.at(-1), { cap: "store.finish", args: { transaction: "t1" } }, "the last call");
  await app.key("r");
  app.expect("Gems: 100");
  expectEqual(app.toasts.at(-1), "Restored 1 purchases", "the toast");
});

test("paid on a full disk: the system says so, not the raw error, and nothing is finished; with room, Restore purchases keeps it once and finishes it", async () => {
  const told = "Storage full: only 30.0 MB free of 16.00 GB. Free some space in Settings › My device › Storage and try again.";
  const app = await launch({
    storage: {},
    diskFull: true,
    capabilities: {
      "store.products": () => products,
      "store.buy": (args) => purchase(args.product, "consumable", "t1"),
      "store.finish": () => ({ finished: true }),
      "store.purchases": () => [purchase("gems_100", "consumable", "t1")],
      "storage.full": () => ({ shown: false, text: told }),
    },
  });
  await app.wait("100 gems");
  await app.press("p:gems_100");
  app.expect(told);
  app.expectGone("Not bought");
  expectEqual(app.calls.filter((c) => c.cap === "store.finish").length, 0, "nothing finished");
  expectEqual(app.storage.gems, undefined, "nothing written");
  app.diskFull = false;
  await app.key("r");
  app.expect("Gems: 100");
  app.expectGone(told);
  expectEqual([app.storage.gems, app.storage.delivered], ["100", '["t1"]'], "written");
  expectEqual(app.calls.at(-1), { cap: "store.finish", args: { transaction: "t1" } }, "the last call");
});

test("paid on a full disk on a system without storage.full: the app says so itself", async () => {
  const app = await launch({
    storage: {},
    lang: "es",
    diskFull: true,
    capabilities: {
      "store.products": () => products,
      "store.buy": (args) => purchase(args.product, "consumable", "t1"),
    },
  });
  await app.wait("100 gems");
  await app.press("p:gems_100");
  app.expect("El almacenamiento del teléfono está lleno, así que la compra no se guardó.");
  app.expectGone("No comprado");
});

test("restoring brings a kept product back", async () => {
  const app = await launch({
    storage: {},
    capabilities: {
      "store.products": () => products,
      "store.purchases": () => [purchase("gold_theme", "nonconsumable", "t2")],
    },
  });
  await app.wait("Gold theme");
  app.expectGone("Gold theme on");
  await app.key("r");
  app.expect("Gold theme on");
  app.expect("Bought");
});

test("a cancelled purchase says nothing; a refused one says why", async () => {
  let refusal = "cancelled";
  const app = await launch({
    storage: {},
    capabilities: {
      "store.products": () => products,
      "store.buy": () => {
        throw new Error(refusal);
      },
    },
  });
  await app.wait("100 gems");
  await app.press("p:gems_100");
  app.expectGone("Not bought");
  refusal = "Sign in to a Kario account first";
  await app.press("p:gems_100");
  app.expect("Not bought: Sign in to a Kario account first");
  app.expect("Gems: 0");
});

test("a purchase left unpaid says so, and paid later it is delivered once and finished", async () => {
  const app = await launch({
    storage: {},
    capabilities: {
      "store.products": () => products,
      "store.buy": (args) => ({ product: args.product, kind: "consumable", quantity: 1, status: "pending", order: "o1" }),
      "store.finish": () => ({ finished: true }),
    },
  });
  await app.wait("100 gems");
  await app.press("p:gems_100");
  app.expect("Not paid yet: it comes here once paid");
  app.expect("Gems: 0");
  expectEqual(app.calls.at(-1)?.cap, "store.buy", "no finish of a pending purchase");
  const paid = JSON.stringify(purchase("gems_100", "consumable", "t3"));
  await app.event("store.update", paid);
  app.expect("Gems: 100");
  app.expectGone("Not paid yet");
  expectEqual(app.calls.at(-1), { cap: "store.finish", args: { transaction: "t3" } }, "the last call");
  await app.event("store.update", paid);
  app.expect("Gems: 100");
});

test("a purchase waiting for a parent says so; declined, nothing is delivered and it is finished by its order", async () => {
  const app = await launch({
    storage: {},
    capabilities: {
      "store.products": () => products,
      "store.buy": (args) => ({ product: args.product, kind: "consumable", quantity: 1, status: "pending", order: "ask-1", reason: "parent" }),
      "store.finish": () => ({ finished: true }),
    },
  });
  await app.wait("100 gems");
  await app.press("p:gems_100");
  app.expect("A parent was asked: it comes here once approved and paid");
  const declined = { product: "gems_100", kind: "consumable", quantity: 1, status: "declined", order: "ask-1", reason: "parent" };
  await app.event("store.update", JSON.stringify(declined));
  app.expect("A parent declined it");
  app.expectGone("A parent was asked");
  app.expect("Gems: 0");
  expectEqual(app.calls.at(-1), { cap: "store.finish", args: { transaction: "ask-1" } }, "the decline finished by its order");
});

test("a membership is managed in the Store; its renewal, its price going up and its end come as store.update", async () => {
  const vip = { ...purchase("vip", "subscription", "t5"), expires: 1_800_000_000, renews: true };
  const app = await launch({
    storage: {},
    capabilities: {
      "store.products": () => [...products, { id: "vip", kind: "subscription", title: "VIP", price: 300, price_text: "¥3.00", period_days: 30, renews: true }],
      "store.purchases": () => [vip],
      "store.manage": () => undefined,
      "store.finish": () => ({ finished: true }),
    },
  });
  await app.wait("Member, renewed by itself on");
  await app.press("p:vip");
  expectEqual(app.calls.at(-1), { cap: "store.manage", args: { product: "vip" } }, "the last call");
  await app.event("store.update", JSON.stringify({ ...vip, transaction: "t6", expires: 1_802_592_000 }));
  app.expect("Member, renewed by itself on");
  expectEqual(app.calls.at(-1), { cap: "store.finish", args: { transaction: "t6" } }, "the renewal finished");
  const rise = { old: 300, new: 600, old_period_days: 30, new_period_days: 30, from: 1_805_184_000, at: 1_800_000_000 };
  await app.event("store.update", JSON.stringify({ transaction: "t6", original: "t5", product: "vip", kind: "subscription", quantity: 1, status: "price", rise }));
  app.expect("Member, renewed by itself on");
  expectEqual(app.calls.at(-1), { cap: "store.finish", args: { transaction: "t6" } }, "the rise finished");
  const ended = { transaction: "t6", original: "t5", product: "vip", kind: "subscription", quantity: 1, expires: 1_802_592_000, status: "expired" };
  await app.event("store.update", JSON.stringify(ended));
  app.expectGone("Member");
  app.expect("¥3.00");
  expectEqual(app.calls.at(-1), { cap: "store.finish", args: { transaction: "t6" } }, "the end finished");
});

test("a kept product paid later is kept and finished", async () => {
  const app = await launch({
    storage: {},
    capabilities: {
      "store.products": () => products,
      "store.finish": () => ({ finished: true }),
    },
  });
  await app.wait("Gold theme");
  await app.event("store.update", JSON.stringify(purchase("gold_theme", "nonconsumable", "t4")));
  app.expect("Gold theme on");
  expectEqual(app.calls.at(-1), { cap: "store.finish", args: { transaction: "t4" } }, "the last call");
});
