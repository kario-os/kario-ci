// Gems Sample: a paid app with in-app purchases through the store
// (22-developer-api.md §4.13). It is bought in the store; inside, it sells
// gems (a consumable: delivered, then finished), a gold theme (a product
// kept, which restoring brings back) and a membership (a subscription,
// which renews by itself until cancelled on the Store's Subscriptions page,
// opened from here with store.manage). The system shows each purchase on
// its own page and takes the payment; what comes back carries the store's
// signed receipt, which an app with a server checks there (this one has
// none). A purchase whose payment page was left unpaid comes back as
// pending, and so does one that waits for a parent on a phone in minor
// mode; paid later, it arrives as a store.update event, delivered like
// any other and then finished; a renewal and the end of a subscription
// arrive the same way, and so does a parent's decline or no answer (no
// transaction: nothing to deliver, finished by its order). Its log says
// what it did, for the selftest.
import { call, cancelled, on, reset, storage, toast, tr, update, type Node, type Screen, type StoreProduct, type StorePurchase } from "kario";

/** How many gems one of each consumable gives. */
const gemsOf: Record<string, number> = { gems_100: 100 };

let gems = storage.get<number>("gems") ?? 0;
let kept = storage.get<string[]>("kept") ?? [];
// delivered: the consumables' transactions already counted, so a finish
// that failed and a restore that brings the purchase back count it once.
let delivered = storage.get<string[]>("delivered") ?? [];
// subs: the subscriptions in force by product, as the system's licence
// check (store.purchases) answered at the start, or a purchase, renewal or
// end since.
let subs: Record<string, StorePurchase> = {};
let products: StoreProduct[] = [];
let problem = "";
// waiting: why the last purchase is not paid yet ("payment", "parent"),
// "" when none waits.
let waiting = "";

function day(unix: number): string {
  const d = new Date(unix * 1000);
  const two = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}`;
}

function screen(): Screen {
  const body: Node[] = [{ kind: "text", text: tr("Gems: %d", gems), style: "title" }];
  if (kept.includes("gold_theme")) body.push({ kind: "text", text: tr("Gold theme on"), style: "accent" });
  if (waiting === "parent") body.push({ kind: "text", text: tr("A parent was asked: it comes here once approved and paid") });
  else if (waiting) body.push({ kind: "text", text: tr("Not paid yet: it comes here once paid") });
  body.push({ kind: "section", text: tr("Shop") });
  for (const p of products) {
    const owned = p.kind !== "consumable" && kept.includes(p.id);
    const sub = subs[p.id];
    let subtitle = owned ? tr("Bought") : p.price_text;
    if (sub) subtitle = sub.renews ? tr("Member, renewed by itself on %s", day(sub.expires ?? 0)) : tr("Member until %s", day(sub.expires ?? 0));
    let actions: Node["actions"] = owned ? [] : [{ id: "buy", label: tr("Buy"), primary: true }];
    if (sub) actions = [{ id: "manage", label: tr("Manage"), primary: true }];
    body.push({ kind: "item", id: "p:" + p.id, title: p.title, subtitle, actions });
  }
  if (problem) body.push({ kind: "text", text: problem, style: "warn" });
  return { id: "main", title: tr("Gems Sample"), body, actions: [{ id: "restore", label: tr("Restore purchases"), key: "r" }] };
}

function message(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/** full: err is a write that failed for want of space on the phone (storage.flush). */
function full(err: unknown): boolean {
  return /No space left on device|Disk quota exceeded/.test(message(err));
}

// notKept: what was paid for is not on the phone, for want of space. The
// system says so (its dialog leads to Settings › Storage); the app's own
// words where the system cannot. The store keeps the purchase until it is
// finished, so Restore purchases delivers it again.
async function notKept(): Promise<void> {
  try {
    const told = await call("storage.full");
    problem = told.shown ? "" : told.text;
  } catch {
    problem = tr("The phone's storage is full, so the purchase was not saved. Free some space in Settings › My device › Storage, then Restore purchases.");
  }
}

async function deliver(p: StorePurchase): Promise<void> {
  if (p.kind === "subscription") {
    subs = { ...subs, [p.product]: p };
    console.log(`gems: member ${p.product}`);
    return;
  }
  if (p.kind !== "consumable") {
    if (!kept.includes(p.product)) {
      kept = [...kept, p.product];
      storage.set("kept", kept);
      console.log(`gems: kept ${p.product}`);
    }
    return;
  }
  if (!delivered.includes(p.transaction)) {
    gems += (gemsOf[p.product] ?? 0) * p.quantity;
    delivered = [...delivered, p.transaction];
  }
  storage.set("gems", gems);
  storage.set("delivered", delivered);
  await storage.flush();
  await call("store.finish", { transaction: p.transaction });
  console.log(`gems: delivered ${p.product} x${p.quantity}, ${gems} gems`);
}

async function load(): Promise<void> {
  try {
    products = await call("store.products");
    problem = "";
    console.log(`gems: ${products.length} products`);
  } catch (err) {
    problem = tr("The shop is closed: %s", message(err));
  }
  update(screen());
  try {
    const ps = await call("store.purchases");
    subs = {};
    for (const p of ps) if (p.kind === "subscription") subs[p.product] = p;
  } catch {
    // No Kario account signed in: nothing subscribed.
  }
  update(screen());
}

async function buy(id: string): Promise<void> {
  problem = "";
  try {
    const p = await call("store.buy", { product: id });
    if (p.status === "pending") {
      waiting = p.reason || "payment";
      console.log(`gems: ${p.product} not paid yet (order ${p.order}, ${waiting})`);
    } else {
      console.log(`gems: bought ${p.product} (${p.environment})`);
      await deliver(p);
    }
  } catch (err) {
    if (full(err)) {
      await notKept();
      console.log(`gems: paid, not kept: ${message(err)}`);
    } else if (!cancelled(err)) {
      problem = tr("Not bought: %s", message(err));
      console.log(`gems: not bought: ${message(err)}`);
    }
  }
  update(screen());
}

async function manage(id: string): Promise<void> {
  try {
    await call("store.manage", { product: id });
  } catch (err) {
    problem = tr("Not opened: %s", message(err));
    update(screen());
  }
}

async function restore(): Promise<void> {
  problem = "";
  try {
    const ps = await call("store.purchases");
    for (const p of ps) await deliver(p);
    console.log(`gems: restored ${ps.length}`);
    toast(tr("Restored %d purchases", ps.length));
  } catch (err) {
    if (full(err)) await notKept();
    else problem = tr("Not restored: %s", message(err));
  }
  update(screen());
}

// storeUpdate takes a purchase paid after its payment page was left or a
// parent approved it, a subscription renewed, one that ended or one whose
// price goes up (the system notified the user, and the Store shows it with
// Cancel), or a purchase that ended unpaid, and finishes it whatever its
// kind: until then it comes at every start.
async function storeUpdate(value: string): Promise<void> {
  try {
    const p = JSON.parse(value) as StorePurchase;
    if (!p.transaction) {
      waiting = "";
      problem = p.status === "declined" ? tr("A parent declined it") : tr("Not bought: no one paid or answered in time");
      console.log(`gems: ${p.product} ${p.status} (order ${p.order}, ${p.reason})`);
      await call("store.finish", { transaction: p.order ?? "" });
      update(screen());
      return;
    }
    if (p.status === "expired") {
      subs = { ...subs };
      delete subs[p.product];
      console.log(`gems: ${p.product} ended`);
    } else if (p.status === "price") {
      console.log(`gems: ${p.product} price goes up to ${p.rise?.new} from ${p.rise?.from}`);
    } else if (p.kind === "subscription" && p.original !== p.transaction) {
      console.log(`gems: renewed ${p.product}`);
      await deliver(p);
    } else {
      console.log(`gems: paid later ${p.product}`);
      waiting = "";
      await deliver(p);
    }
    if (p.kind !== "consumable") await call("store.finish", { transaction: p.transaction });
  } catch (err) {
    if (full(err)) await notKept();
    console.log(`gems: store update not taken: ${message(err)}`);
  }
  update(screen());
}

on("start", () => {
  reset(screen());
  void load();
});

on("event", (name, value) => {
  if (name === "store.update") void storeUpdate(value);
});

on("action", (e) => {
  if (e.action === "buy") void buy(e.node.replace(/^p:/, ""));
  if (e.action === "manage") void manage(e.node.replace(/^p:/, ""));
  if (e.action === "restore") void restore();
});
