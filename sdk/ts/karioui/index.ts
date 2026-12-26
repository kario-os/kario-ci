// KarioUI (@kario/ui): the declarative way to write a Kario app
// (29-app-development.md §2). Components are functions returning the
// semantic nodes the system draws; a page is a function of the app's state;
// when the state changes the pages are drawn again, and only the pages whose
// screens changed are sent (update), the Shell and the renderer doing the
// rest. There is no layout here: focus, menus, soft keys, Back and the input
// method stay the system's. kario build bundles this file into main.js.
import * as kario from "kario";
import type { Action, ActionEvent, ActionGroup, Canvas, ErrorText, EventName, ImageInfo, KeyboardKind, Layout, Node, NodeRole, NodeStyle, NotifEvent, Screen, StorageFullRes, StoreProduct, StorePurchase, SystemKey, Thumb, ViewState } from "kario";

export { appId, Blob, call, cancelled, fetch, File, FormData, Headers, lang, notify, Request, Response, storage, toast, tr, WebSocket } from "kario";
export type { ActionEvent, AudioRing, FetchResponse, KarioFile, MemFile, Node, Screen } from "kario";

/**
 * The system's platform level (22-developer-api.md §2.2): 1 on a system
 * that does not say, and on a kario-jsrt older than kario.platform. Read
 * through the module object, never re-exported by name above: such a
 * runtime would not link this module, and the app would not start.
 */
export const platform: number = kario.platform ?? 1;

/** What an action runs; the pages are drawn again when it returns, and again when its promise settles. */
export type Handler = (e: ActionEvent) => void | Promise<void>;

/**
 * The key (Act's key) of an action OK held runs, ui.KeyLongOK
 * (22-developer-api.md §3): a long OK runs the focused node's action with
 * it, else the page's, and a short OK does what OK does; the Options menu
 * shows it as Hold OK.
 */
export const KeyLongOK: SystemKey = "long-ok";

/** An action and what it runs (act). */
export interface Act {
  readonly id: string;
  readonly label: string;
  readonly run: Handler;
  /** A shortcut key, shown in the Options menu; KeyLongOK for OK held. */
  readonly key?: string;
  readonly group?: ActionGroup;
  /** The system asks this first (with "danger", a confirmation dialog). */
  readonly confirm?: string;
  /** Only its key runs it; the menus leave it out (a calculator's digits). */
  readonly hidden?: boolean;
  /** OK runs it. */
  readonly primary?: boolean;
  /** Of a Choice's values, the one in force: its menu ticks it and opens on it. */
  readonly checked?: boolean;
}

export type ActOptions = Pick<Act, "key" | "group" | "confirm" | "hidden" | "primary" | "checked">;

/** act is an action: an id the app keeps stable, the label the menus show, what it does. */
export function act(id: string, label: string, run: Handler, o: ActOptions = {}): Act {
  return { id, label, run, ...o };
}

const BIND = Symbol("karioui");

interface Binding {
  acts?: Act[];
  submit?: (value: string, e: ActionEvent) => void | Promise<void>;
  change?: (value: string, e: ActionEvent) => void | Promise<void>;
  key?: (key: string, e: ActionEvent) => void | Promise<void>;
  bind?: State<string>;
  choice?: ChoiceSpec;
}

type Bound = Node & { [BIND]?: Binding };

/** What a page's body holds: nodes, lists of them, and false, null, undefined or "" for nothing (cond && Text(…)). */
export type Child = Node | readonly Child[] | false | null | undefined | "";

function action(a: Act): Action {
  const out: Action = { id: a.id, label: a.label };
  if (a.key) out.key = a.key;
  if (a.primary) out.primary = true;
  if (a.group) out.group = a.group;
  if (a.confirm) out.confirm = a.confirm;
  if (a.hidden) out.hidden = true;
  if (a.checked) out.checked = true;
  return out;
}

function bound(n: Node, b: Binding): Node {
  const acts = b.acts?.filter(Boolean) ?? [];
  if (acts.length) n.actions = acts.map(action);
  (n as Bound)[BIND] = { ...b, acts };
  return n;
}

function ok(onOk: Handler | Act | undefined, label: string): Act | undefined {
  if (!onOk) return undefined;
  return typeof onOk === "function" ? act("ok", label, onOk, { primary: true }) : { ...onOk, primary: true };
}

/**
 * What the screen reader says of a node where its kind does not say it
 * (22-developer-api.md §3). The screen shows none of it but an item's
 * switch, drawn at the row's end as checked says, so trailing need not say
 * it.
 */
export interface A11yOptions {
  /** What the node is: "switch" or "checkbox" (a row of two states, with checked), "radio", "button", "link", "heading", "live". */
  role?: NodeRole;
  /** A switch on, a checkbox ticked, a radio button chosen. */
  checked?: boolean;
  /** What the screen reader says instead of the node's text, which is a symbol ("÷") or an icon. Not shown. */
  a11yLabel?: string;
}

function a11y(o: A11yOptions): Pick<Node, "role" | "checked" | "a11y_label"> {
  return { role: o.role, checked: o.checked || undefined, a11y_label: o.a11yLabel };
}

/**
 * Text: a paragraph, or the calculator's result (style "display"). A live
 * text (the role "live") is said by the screen reader when it changes, the
 * focus elsewhere (a result, a status line).
 */
export function Text(text: string, o: { id?: string; style?: NodeStyle; actions?: Act[]; live?: boolean } & A11yOptions = {}): Node {
  return bound({ kind: "text", id: o.id, text, style: o.style, ...a11y({ ...o, role: o.role ?? (o.live ? "live" : undefined) }) }, { acts: o.actions });
}

/** Section: a group's heading, the role "heading"; one without text is a rule between groups. */
export function Section(text: string): Node {
  return { kind: "section", text, role: text ? "heading" : undefined };
}

export interface ItemOptions extends A11yOptions {
  id?: string;
  subtitle?: string;
  trailing?: string;
  badge?: string;
  /** A one-character icon for the text UI. */
  icon?: string;
  /** An image the system shows with it (media:<id>, imageSrc(id)). */
  src?: string;
  /** Drawn blurred in src's place while src shows nothing (its picture not put yet). */
  thumb?: Thumb;
  style?: NodeStyle;
  /** What OK does: a handler (its menu label is the title) or an action. */
  onOk?: Handler | Act;
  /** More actions: the Options menu while the item has the focus. */
  actions?: Act[];
}

/**
 * Item: one entry of a list. Give it an id: the focus and the actions go
 * by it. A row whose OK turns something on and off is a switch, as
 * Settings' are: role "switch", checked while on.
 */
export function Item(title: string, o: ItemOptions = {}): Node {
  const n: Node = { kind: "item", id: o.id, title, subtitle: o.subtitle, trailing: o.trailing, badge: o.badge, icon: o.icon, src: o.src, thumb: o.thumb, style: o.style, ...a11y(o) };
  return bound(n, { acts: [ok(o.onOk, title), ...(o.actions ?? [])].filter((a): a is Act => !!a) });
}

/** Tile: an item laid out in the page's grid (columns). */
export function Tile(title: string, o: ItemOptions = {}): Node {
  return Item(title, { ...o, style: "tile" });
}

/** The most values the system lists in the menu beside a row (ui.ChoiceMenuMax). */
const CHOICE_MENU_MAX = 8;

export interface ChoiceOptions<T extends string> {
  id: string;
  /** The value in force; a State is set to the one chosen. */
  value: T | State<T>;
  /** The values in order, each with what it says. */
  choices: readonly (readonly [T, string])[];
  /** A value was chosen; e is an action of the row's page (its fields are that page's). */
  onChoose?: (value: T, e: ActionEvent) => void | Promise<void>;
  subtitle?: string;
  /** What the row says at its end, if not the value in force ("" for nothing, the subtitle saying it). */
  trailing?: string;
}

interface ChoiceSpec {
  title: string;
  cur: string;
  choices: readonly (readonly [string, string])[];
  choose: (value: string, e: ActionEvent) => void | Promise<void>;
}

/**
 * Choice: a row to pick one of a few values by (22-developer-api.md §3), as
 * Settings picks a timeout. It says the value in force; OK or a tap opens
 * the values in a menu beside the row, that one ticked and selected, and the
 * menu key opens the Options menu with them. Of more values than that menu
 * lists, OK opens a page of them instead, the one in force ticked.
 */
export function Choice<T extends string>(title: string, o: ChoiceOptions<T>): Node {
  const state = typeof o.value === "string" ? undefined : o.value;
  const cur = state ? state.value : (o.value as T);
  const spec: ChoiceSpec = {
    title,
    cur,
    choices: o.choices,
    choose: (v, e) => {
      state?.set(v as T);
      return o.onChoose?.(v as T, e);
    },
  };
  const n: Node = { kind: "item", id: o.id, title, subtitle: o.subtitle, trailing: (o.trailing ?? o.choices.find(([v]) => v === cur)?.[1]) || undefined };
  if (o.choices.length > CHOICE_MENU_MAX) {
    const open = act("choose", title, (e) => nav.push(ChoicePage, { screen: e.screen, node: e.node, fields: e.fields }), { primary: true });
    return bound(n, { acts: [open], choice: spec });
  }
  return bound(n, { acts: o.choices.map(([v, label]) => ({ id: "=" + v, label, checked: v === cur, run: (e: ActionEvent) => spec.choose(v, e) })) });
}

export interface InputOptions {
  placeholder?: string;
  /** The text; a State is kept up to date with what the user types. */
  value?: string | State<string>;
  secret?: boolean;
  /**
   * "number", "phone", "email" or "url": the input method starts there.
   * "date" and "time" are the system's date and time fields: the value is
   * "YYYY-MM-DD" or "HH:MM" (24-hour) both ways, shown in the user's order
   * and clock (DateInput, TimeInput).
   */
  keyboard?: KeyboardKind;
  /**
   * What a "number" or "phone" input takes besides the digits (and a
   * phone number's * # +), such as "." for an amount: the on-screen
   * keypad has a key for each of the first four.
   */
  accept?: string;
  /** The Shell empties the input once it is submitted. */
  clear?: boolean;
  /** OK in the input; the action's id is submitId ("submit"). */
  onSubmit?: (value: string, e: ActionEvent) => void | Promise<void>;
  submitId?: string;
  /** Every edit (search as you type). */
  onChange?: (value: string, e: ActionEvent) => void | Promise<void>;
  /** What the screen reader calls the field where no placeholder says it (a date field under its heading). Not shown. */
  a11yLabel?: string;
}

/** Input: one line of text the system's input method types into. */
export function Input(id: string, o: InputOptions = {}): Node {
  const st = typeof o.value === "object" ? o.value : undefined;
  const n: Node = {
    kind: "input",
    id,
    placeholder: o.placeholder,
    value: st ? st.value : (o.value as string | undefined),
    secret: o.secret,
    keyboard: o.keyboard,
    accept: o.accept,
    clear: o.clear,
    submit: o.onSubmit ? (o.submitId ?? "submit") : undefined,
    live: o.onChange ? true : undefined,
    a11y_label: o.a11yLabel,
  };
  return bound(n, { submit: o.onSubmit, change: o.onChange, bind: st });
}

/**
 * DateInput: the system's date field, "YYYY-MM-DD" ("" for none); the
 * user sees it in the region's order with its weekday and edits a part at
 * a time (← → pick the day, month or year, ↑ ↓ step it, digits type it).
 */
export function DateInput(id: string, o: Omit<InputOptions, "keyboard" | "secret"> = {}): Node {
  return Input(id, { ...o, keyboard: "date" });
}

/** TimeInput: the system's time field, "HH:MM" on a 24-hour clock; shown on the user's clock. */
export function TimeInput(id: string, o: Omit<InputOptions, "keyboard" | "secret"> = {}): Node {
  return Input(id, { ...o, keyboard: "time" });
}

/** Button: a page's one obvious thing to do. */
export function Button(text: string, onOk: Handler | Act, o: { id?: string; actions?: Act[] } & A11yOptions = {}): Node {
  const a = ok(onOk, text)!;
  return bound({ kind: "button", id: o.id ?? (typeof onOk === "function" ? text : onOk.id), text, ...a11y(o) }, { acts: [a, ...(o.actions ?? [])] });
}

/** Progress: a bar from 0 to 1. */
export function Progress(fraction: number, o: { id?: string; text?: string; trailing?: string } = {}): Node {
  return { kind: "progress", id: o.id, fraction, text: o.text, trailing: o.trailing };
}

/**
 * Image: media:<id> (a photo the app may see), qr:<text>, or the app's own
 * picture, imageSrc(id); thumb is drawn blurred in its place until that
 * picture is put (putImage). turn, prev and next are the node's
 * (22-developer-api.md §3): a viewer's photo turned upright as the phone is
 * held, and the srcs its page's ← and → actions put in its place.
 */
export function Image(src: string, o: { id?: string; rows?: number; thumb?: Thumb; onOk?: Act; actions?: Act[] } & A11yOptions & Pick<Node, "turn" | "prev" | "next"> = {}): Node {
  return bound({ kind: "image", id: o.id, src, rows: o.rows, thumb: o.thumb, turn: o.turn, prev: o.prev, next: o.next, ...a11y(o) }, { acts: [ok(o.onOk, ""), ...(o.actions ?? [])].filter((a): a is Act => !!a) });
}

/** imageSrc is the src of an image showing the picture put as id. */
export function imageSrc(id: string): string {
  return "image:" + id;
}

/**
 * putImage hands the system a picture the app has (JPEG, PNG or WebP) under
 * id; it resolves to the picture's size once the system has decoded it, and
 * rejects with why not. With screen, the picture goes when that page leaves
 * the stack; dropImage lets it go sooner. Bytes (as fetched) go in a sealed
 * MemFile (memFile), up to 8 MB, which the runtime puts again for a new
 * Shell (resync), as a file does (a cached picture, cache.get: it goes as
 * itself and stays the app's to close). Where the runtime makes no MemFile
 * (an older kario-jsrt, Node.js without kario-native.node) the bytes go
 * inline (base64), at most about 3 MB in the message, and the app's resync
 * handler puts them again.
 */
export function putImage(id: string, picture: ArrayBuffer | Uint8Array | kario.KarioFile, o: { screen?: string } = {}): Promise<ImageInfo> {
  if (!(picture instanceof ArrayBuffer || picture instanceof Uint8Array)) return kario.call("image.put", { id, screen: o.screen }, { files: [picture] });
  const f = sealedFile(picture);
  if (!f) return kario.call("image.put", { id, screen: o.screen, data: base64(picture) });
  return kario.call("image.put", { id, screen: o.screen }, { files: [f] }).finally(() => f.close());
}

// sealedFile is bytes in a sealed MemFile, or undefined where the runtime
// makes none or cannot now (64 files open).
function sealedFile(bytes: ArrayBuffer | Uint8Array): kario.MemFile | undefined {
  let f: kario.MemFile | undefined;
  try {
    f = kario.memFile?.();
    f?.write(bytes);
    f?.seal();
    return f;
  } catch {
    f?.close();
    return undefined;
  }
}

function base64(bytes: ArrayBuffer | Uint8Array): string {
  const b = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  let bin = "";
  for (let i = 0; i < b.length; i += 0x8000) bin += String.fromCharCode(...b.subarray(i, i + 0x8000));
  return btoa(bin);
}

/** dropImage lets the picture put as id go; true if there was one. */
export async function dropImage(id: string): Promise<boolean> {
  return (await kario.call("image.drop", { id })).dropped;
}

/** How a payment by order ended (requestPayment), with the order's numbers. */
export interface PayResult {
  status: "paid" | "cancelled" | "failed";
  out_trade_no: string;
  prepay_id: string;
  /** The payment app. */
  app?: string;
  /** Why it failed: the payment app's words, or "timeout" / "ended" when it did not answer (it may have paid). */
  reason?: string;
  /** Always "notify": the merchant's server decides by the provider's notify or a query. */
  trust: "notify";
}

/**
 * requestPayment hands the system an order string the merchant's server
 * made and signed (22-developer-api.md §4.10); the default payment app
 * shows the order as signed and the user confirms there. It resolves to
 * how the payment ended, a cancel included, and rejects when the system
 * did not hand the order over (not this app's, not an order, no payment
 * app). "paid" is a hint: deliver once the merchant's server has the
 * provider's notify, or a query says paid.
 */
export async function requestPayment(order: string): Promise<PayResult> {
  const res = await kario.call("intent.invoke", { action: "pay", payload: JSON.stringify({ order }) });
  const r = JSON.parse(res.result || "{}") as PayResult;
  if (!r.status) throw new Error("not a payment result: " + res.result);
  return r;
}

/**
 * products are the app's in-app products at the store's prices
 * (22-developer-api.md §4.11): all of them, or those named. The manifest
 * asks for "purchase".
 */
export async function products(ids?: string[]): Promise<StoreProduct[]> {
  return kario.call("store.products", ids ? { ids } : undefined);
}

/**
 * buy buys one of the app's products. The system shows what it is, its
 * price, the developer and the Kario account on its own secure page, takes
 * the payment PIN and the payment, and resolves to the purchase with the
 * store's signed receipt, which the app's server checks with the store's
 * keys (package licence). quantity: a consumable's, 1 to 99; ref: the
 * app's own reference, written into the receipt. Deliver a consumable,
 * then finishPurchase it. A purchase whose payment page the user left
 * unpaid, or that in minor mode waits for a parent, has status "pending",
 * its reason ("payment", "parent"), its order and no receipt: paid later,
 * it comes as a purchaseUpdate, and so does a parent's decline or no
 * answer.
 */
export async function buy(product: string, o: { quantity?: number; ref?: string } = {}): Promise<StorePurchase> {
  return kario.call("store.buy", { product, quantity: o.quantity, ref: o.ref });
}

/** purchases are the app's purchases in force (restoring them): products kept, subscriptions running, consumables not finished. */
export async function purchases(): Promise<StorePurchase[]> {
  return kario.call("store.purchases");
}

/**
 * finishPurchase says a consumable was delivered, one not finished within
 * three days is refunded, or that the app took note of a purchaseUpdate of
 * any kind (one without a transaction by its order), which then stops
 * coming.
 */
export async function finishPurchase(transaction: string): Promise<void> {
  await kario.call("store.finish", { transaction });
}

/**
 * manageSubscription opens the Store's Subscriptions page at the app's
 * subscription to product (none: its first), where the user cancels or
 * resumes its renewal; only the app on the screen may. The manifest asks
 * for "purchase".
 */
export async function manageSubscription(product?: string): Promise<void> {
  await kario.call("store.manage", product ? { product } : undefined);
}

/**
 * purchaseUpdate reads the event onEvent got as a purchase paid after its
 * buy resolved "pending" ("store.update"), a subscription renewed (a new
 * transaction with the same original), one that ended (status
 * "expired", no receipt) or one whose price goes up (status "price", no
 * receipt, rise saying how), or a purchase buy resolved "pending" that
 * ended unpaid (status "declined" or "expired", its order, no
 * transaction), or is null. Only one without a status is to be delivered.
 * It comes at once while the app runs, otherwise at its next start, and
 * again at every start until the app takes it and calls finishPurchase.
 */
export function purchaseUpdate(name: EventName, value: string): StorePurchase | null {
  if (name !== "store.update") return null;
  try {
    const p = JSON.parse(value) as StorePurchase;
    return p && (p.transaction || p.order) ? p : null;
  } catch {
    return null;
  }
}

const sealGoneText: ErrorText = "the key it was sealed under is gone";

/**
 * seal has the keystore seal data (a string as UTF-8; at most 4 KB) for
 * this app and purpose under a key of the app's that never leaves it
 * (22-developer-api.md §4.1): keep what it resolves to where the app likes
 * (storage), and unseal it when needed. A token kept this way is no use
 * copied off the phone. The manifest asks for "keystore".
 */
export async function seal(purpose: string, data: string | ArrayBuffer | Uint8Array): Promise<string> {
  const bytes = typeof data === "string" ? new TextEncoder().encode(data) : data;
  return (await kario.call("keystore.seal", { purpose, data: base64(bytes) })).sealed;
}

/**
 * unseal is what seal sealed for this app and the same purpose. Once the
 * app's keys were cleared (an uninstall, a factory reset, the device
 * unlocked or locked again) it is lost for good: unseal rejects and
 * sealGone(err) says so; the app starts that over, as after a new install.
 */
export async function unseal(purpose: string, sealed: string): Promise<Uint8Array> {
  const bin = atob((await kario.call("keystore.unseal", { purpose, sealed })).data);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

/** unsealText is unseal of a string seal sealed. */
export async function unsealText(purpose: string, sealed: string): Promise<string> {
  return new TextDecoder().decode(await unseal(purpose, sealed));
}

/** sealGone: unseal rejected because the key it was sealed under was cleared, not because it was given something else. */
export function sealGone(err: unknown): boolean {
  return err !== null && typeof err === "object" && typeof (err as Error).message === "string" && (err as Error).message.endsWith(sealGoneText);
}

const storageFullText = /No space left on device|Disk quota exceeded|database or disk is full/;

/**
 * storageFull: err is a write that failed for want of space on the phone
 * (storage.flush, db, cache, a file of the app's): not the app's own limit
 * (a RangeError) nor a fault of its. Then tellStorageFull.
 */
export function storageFull(err: unknown): boolean {
  if (err === null || typeof err !== "object" || err instanceof RangeError) return false;
  const e = err as { message?: unknown; code?: unknown; errcode?: unknown };
  if (e.code === "ENOSPC" || e.code === "EDQUOT") return true;
  if (typeof e.errcode === "number" && (e.errcode & 0xff) === 13) return true;
  return typeof e.message === "string" && storageFullText.test(e.message);
}

/**
 * tellStorageFull has the system tell the user that what the app was
 * saving did not fit (storage.full, 22-developer-api.md §4.14): its own
 * dialog over the app in front, at most once a minute, with a way to
 * Settings › Storage. Show text where the app would have shown the error
 * (it is in the user's language); shown says the dialog said it already.
 * Keep what was not saved to try again.
 */
export async function tellStorageFull(): Promise<StorageFullRes> {
  return kario.call("storage.full");
}

/** Doc: Markdown the system lays out; its links become menu actions. */
export function Doc(markdown: string, o: { id?: string } = {}): Node {
  return { kind: "doc", id: o.id, text: markdown };
}

/** Media: a video stream one of the app's calls or players handed out. */
export function Media(stream: string, o: { id?: string; pip?: string } = {}): Node {
  return { kind: "media", id: o.id, stream, pip: o.pip };
}

/** Web: an http(s) page in the system's web view. */
export function Web(src: string, o: { id: string } & A11yOptions): Node {
  return { kind: "web", id: o.id, src, ...a11y(o) };
}

/** Drawing: graphics the system draws; with onKey a focused canvas gets the keys (games). */
export function Drawing(canvas: Canvas, o: { id: string; onKey?: (key: string, e: ActionEvent) => void | Promise<void>; actions?: Act[] } & A11yOptions): Node {
  return bound({ kind: "canvas", id: o.id, canvas: o.onKey ? { ...canvas, keys: true } : canvas, ...a11y(o) }, { key: o.onKey, acts: o.actions });
}

/** List: one or more nodes per element. */
export function List<T>(items: readonly T[], render: (item: T, index: number) => Child): Child[] {
  return items.map(render);
}

export interface ListWindowOptions {
  /** How many entries the part starts with and how many come in at a time (0: the whole list). */
  page: number;
  /** The screen showing one of the part's last (or first) ahead entries brings more. */
  ahead?: number;
  /** The most entries the part carries (0 or none: no limit). */
  max?: number;
  /**
   * The names of the lines before and after the part ("before", "after"):
   * a line's id is its name, a colon and how many entries it stands for,
   * and OK on it runs the action of that name.
   */
  beforeName?: string;
  afterName?: string;
}

/** What a ListWindow's lines say: how many entries come before and after the part (none: no such line), and what OK on them reads. */
export interface ListLines {
  before?: (n: number) => string;
  after?: (n: number) => string;
  label: string;
}

/**
 * ListWindow is the part of a long list a page carries, as the Go SDK's
 * sdk.ListWindow (22-developer-api.md §9.6): the system cuts a page at 1000
 * nodes, and each change sends the whole page again. The part starts as the
 * list's first page entries (or its last, end()); page more come in at its
 * end as the screen nears it, and at its start the same way, those at the
 * far end going past max. A dim line before the part and one after it say
 * how many entries are there, and OK on them moves the part there, for a
 * renderer that sends no view. Put nodes() in the page's body and view() in
 * its onView; the page is drawn again after both.
 */
export class ListWindow {
  private n = 0;
  private from = 0;
  private to = 0;
  // placed: from (and to, but in tail) are the part's, else it is the
  // list's first page entries, or in tail its last. tail: the part runs to
  // the list's end, however many entries come there.
  private placed = false;
  private tail = false;
  private ids: string[] = [];
  private shown: [boolean, boolean] = [false, false];

  constructor(private readonly o: ListWindowOptions) {}

  /** The part of the list (as nodes() last had it) the page carries: its first entry and its end. */
  part(): [from: number, to: number] {
    const n = this.n;
    const page = this.o.page;
    if (page <= 0) return [0, n];
    let from = 0;
    let to = Math.min(page, n);
    if (this.tail) {
      from = this.placed ? this.from : n - page;
      to = n;
    } else if (this.placed) {
      from = this.from;
      to = Math.min(this.to, n);
    }
    from = Math.max(0, Math.min(from, to));
    // The list shrank under the part: its last entries.
    if (from === to) from = Math.max(0, to - page);
    if (this.o.max) from = Math.max(from, to - this.o.max);
    return [from, to];
  }

  /** nodes: render's node for each entry the part carries (one with an id each), under the line before them and over the line after them. */
  nodes<T>(items: readonly T[], render: (item: T, index: number) => Node, lines: ListLines): Node[] {
    const n = items.length;
    this.n = n;
    const [from, to] = this.part();
    if (this.tail && this.o.page > 0) {
      // Entries coming at the end join the part; its start stays.
      this.from = from;
      this.placed = true;
    }
    const out: Node[] = [];
    if (from > 0 && lines.before) out.push(this.line(0, from, lines.before(from), lines.label));
    this.ids = [];
    for (let i = from; i < to; i++) {
      const node = render(items[i], i);
      this.ids.push(node.id ?? "");
      out.push(node);
    }
    if (to < n && lines.after) out.push(this.line(1, n - to, lines.after(n - to), lines.label));
    return out;
  }

  private line(side: 0 | 1, n: number, title: string, label: string): Node {
    const name = this.name(side);
    return Item(title, { id: `${name}:${n}`, style: "dim", onOk: act(name, label, () => void this.move(side ? 1 : -1)) });
  }

  private name(side: 0 | 1): string {
    return (side ? this.o.afterName : this.o.beforeName) || (side ? "after" : "before");
  }

  /**
   * view takes the page's onView: the screen nearing the part's end, with
   * entries after it, moves the part page entries on; nearing its start,
   * back. Nearing is showing one of the part's last (first) ahead entries,
   * or coming to the line after (before) it or past it; a line staying on
   * the screen (the focus on it) brings no more. True: the part moved.
   */
  view(first: string, last: string): boolean {
    const [from, to] = this.part();
    const k = this.ids.length;
    const before = `${this.name(0)}:${from}`;
    const after = `${this.name(1)}:${this.n - to}`;
    // Where a node is on the part: an entry's index, -1 the line before, k
    // the line after; undefined, not on it.
    const at = (id: string): number | undefined => {
      if (id === "") return undefined;
      if (from > 0 && id === before) return -1;
      if (to < this.n && id === after) return k;
      const i = this.ids.indexOf(id);
      return i >= 0 ? i : undefined;
    };
    const f = at(first);
    const l = at(last);
    // What shows runs from first to last in the page's order, and the
    // part's nodes are together: one end on the part and the other off it
    // is the screen going past the part's end there.
    const start = from > 0 && ((f !== undefined && f < 0) || (l !== undefined && l < 0) || (f === undefined && first !== "" && l !== undefined));
    const end = to < this.n && (f === k || l === k || (l === undefined && last !== "" && f !== undefined));
    const ahead = this.o.ahead ?? 0;
    const nearStart = (start && !this.shown[0]) || (f !== undefined && f >= 0 && f < k && f < ahead);
    const nearEnd = (end && !this.shown[1]) || (l !== undefined && l >= 0 && l < k && l >= k - ahead);
    this.shown = [start, end];
    if (nearEnd && to < this.n) return this.move(1);
    if (nearStart && from > 0) return this.move(-1);
    return false;
  }

  // move moves the part page entries on (1) or back (-1).
  private move(dir: 1 | -1): boolean {
    let [from, to] = this.part();
    const { page, max } = this.o;
    if (page <= 0) return false;
    if (dir > 0 && to < this.n) {
      to = Math.min(this.n, to + page);
      if (max) from = Math.max(from, to - max);
    } else if (dir < 0 && from > 0) {
      from = Math.max(0, from - page);
      if (max && to - from > max) {
        to = from + max;
        this.tail = false;
      }
    } else return false;
    this.from = from;
    this.to = to;
    this.placed = true;
    return true;
  }

  /** start puts the part back at the list's first page entries (a new search). */
  start(): void {
    this.placed = this.tail = false;
    this.shown = [false, false];
  }

  /** end puts the part at the list's last page entries, where it stays as entries come at the end (a chat's newest messages) until it moves back past max. */
  end(): void {
    this.placed = false;
    this.tail = true;
    this.shown = [false, false];
  }

  /**
   * inserted and removed keep the part on the entries it carries as entry
   * i comes into the list or goes, so the focus stays where it was: one
   * before the part moves it a place. A part at the list's start stays
   * there, so what comes in at the top shows.
   */
  inserted(i: number): void {
    this.n++;
    if (!this.placed) return;
    if (this.from > 0 && i <= this.from) this.from++;
    if (i < this.to) this.to++;
  }

  removed(i: number): void {
    this.n = Math.max(0, this.n - 1);
    if (!this.placed) return;
    if (i < this.from) this.from--;
    if (i < this.to) this.to--;
  }
}

/** A page as its function returns it. */
export interface View {
  title: string;
  body: readonly Child[];
  /** The page's actions: the Options menu and the command palette. */
  actions?: readonly Act[];
  /** The right soft key (one of actions, or added to them). */
  right?: Act;
  /** What OK does while nothing has the focus. */
  center?: Act;
  /** Where the focus starts. */
  focus?: string;
  /** The focus starts at the bottom (a chat). */
  bottom?: boolean;
  /** Tiles in a grid of this many columns. */
  columns?: number;
  layout?: Layout;
  /** The page answers what the user did and waits for a service to finish it: a spinner turns at the end of its title. */
  busy?: boolean;
  /** The whole page is a secure screen (a bill, a bank card): shown as usual, but every capture keeps only the status bar and the app switcher leaves out its title. */
  secure?: boolean;
  /**
   * The nodes of the page that show changed (the system's view event,
   * which the page asks for by having this): first and last are the first
   * and the last node with an id that show, "" when none does. Only while
   * the page is the app's top page on the screen; the pages are drawn
   * again when it returns, as after an action.
   */
  onView?: (first: string, last: string) => void | Promise<void>;
  /**
   * The focus moved on the page (the system's view event, which the page
   * asks for by having this: Screen.view_focus): id is the node it is on,
   * "" when none has it. As onView: only while the page is the app's top
   * page on the screen, the pages drawn again after it; a page with both
   * gets each event in both. A system before platform level 2 never calls
   * it.
   */
  onFocus?: (id: string) => void | Promise<void>;
}

export interface Page<P> {
  readonly id: string;
  readonly setup: (params: P) => View | (() => View);
  readonly options: PageOptions;
}

export interface PageOptions {
  /** Back closed the page (or the app popped it). */
  onPop?: () => void;
  /** Left out of the state kept for a tombstone, with the pages above it. */
  transient?: boolean;
}

const pages = new Map<string, Page<any>>();

/**
 * page defines a page by its screen id. setup gets the page's parameters
 * and returns its view; or, to keep state of its own, it returns the
 * function that does (it then runs once each time the page opens). The
 * parameters are JSON: they are what brings the page back after the system
 * ended the app in the background.
 */
export function page<P = void>(id: string, setup: (params: P) => View | (() => View), options: PageOptions = {}): Page<P> {
  if (pages.has(id)) throw new Error(`page "${id}" is defined twice`);
  const p: Page<P> = { id, setup, options };
  pages.set(id, p);
  return p;
}

/** A value the pages read; setting it draws them again. */
export interface State<T> {
  value: T;
  set(value: T): void;
  /** f may change the value in place: the pages are drawn again either way. */
  update(f: (value: T) => T | void): void;
}

export interface StateOptions {
  /** Kept for a tombstone under this key: the system ended the app in the background, and it comes back as it was. */
  save?: string;
  /** Kept in storage under this key: it outlives the process (written in the background, kario's storage). */
  store?: string;
}

const saved = new Map<string, Cell<any>>();

class Cell<T> implements State<T> {
  constructor(
    private v: T,
    private readonly o: StateOptions,
  ) {}
  get value(): T {
    return this.v;
  }
  set value(v: T) {
    this.set(v);
  }
  set(v: T): void {
    if (Object.is(v, this.v)) return;
    this.put(v);
  }
  update(f: (value: T) => T | void): void {
    const r = f(this.v);
    this.put(r === undefined ? this.v : r);
  }
  restore(v: T): void {
    this.v = v;
  }
  private put(v: T): void {
    this.v = v;
    if (this.o.store) kario.storage.set(this.o.store, v);
    refresh();
  }
}

/** state is a value the pages depend on: module-level for the app, or in a page's setup for that page. */
export function state<T>(initial: T, o: StateOptions = {}): State<T> {
  let v = initial;
  if (o.store) {
    const s = kario.storage.get<T>(o.store);
    if (s !== undefined) v = s;
  }
  const c = new Cell(v, o);
  if (o.save) {
    if (saved.has(o.save)) throw new Error(`state "${o.save}" is saved twice`);
    saved.set(o.save, c);
  }
  return c;
}

interface Built {
  screen: Screen;
  json: string;
  focus?: string;
  handlers: Map<string, Handler>;
  binds: Map<string, State<string>>;
  choices: Map<string, ChoiceSpec>;
  view?: View["onView"];
  viewFocus?: View["onFocus"];
}

interface Route {
  page: Page<any>;
  params: unknown;
  screen: string;
  render: () => View;
  built?: Built;
}

// The Shell keeps at most this many pages; a push beyond replaces the top.
const MAX_STACK = 32;

let routes: Route[] = [];
let popping: string[] = [];
let starting = false;
let dirty = false;
let config: AppConfig | undefined;

const slot = (node: string, action: string) => node + "\u0000" + action;

function flatten(children: readonly Child[], out: Node[]): Node[] {
  for (const c of children) {
    if (Array.isArray(c)) flatten(c, out);
    else if (c) out.push(c as Node);
  }
  return out;
}

function build(r: Route): Built {
  const v = r.render();
  const handlers = new Map<string, Handler>();
  const binds = new Map<string, State<string>>();
  const choices = new Map<string, ChoiceSpec>();
  const body = flatten(v.body, []);
  body.forEach((n, i) => {
    const b = (n as Bound)[BIND];
    if (!b) return;
    if (!n.id) n.id = `_${i}`;
    const id = n.id;
    for (const a of b.acts ?? []) handlers.set(slot(id, a.id), a.run);
    if (b.submit && n.submit) {
      const submit = b.submit;
      handlers.set(slot(id, n.submit), (e) => {
        if (b.bind && n.clear) b.bind.set("");
        return submit(e.value, e);
      });
    }
    if (b.change) {
      const change = b.change;
      handlers.set(slot(id, "changed"), (e) => change(e.value, e));
    }
    if (b.key) {
      const key = b.key;
      handlers.set(slot(id, "key"), (e) => key(e.value, e));
    }
    if (b.bind) binds.set(id, b.bind);
    if (b.choice) choices.set(id, b.choice);
  });
  const acts = [...(v.actions ?? [])];
  for (const a of [v.right, v.center]) if (a && !acts.some((x) => x.id === a.id)) acts.push(a);
  for (const a of acts) handlers.set(slot("", a.id), a.run);
  const screen: Screen = { id: r.screen, title: v.title, body };
  if (acts.length) screen.actions = acts.map(action);
  if (v.right) screen.right = v.right.id;
  if (v.center) screen.center = v.center.id;
  if (v.bottom) screen.bottom = true;
  if (v.columns) screen.columns = v.columns;
  if (v.layout) screen.layout = v.layout;
  if (v.busy) screen.busy = true;
  if (v.onView) screen.view = true;
  if (v.onFocus) screen.view_focus = true;
  if (v.secure) screen.secure = true;
  return { screen, json: JSON.stringify(screen), focus: v.focus, handlers, binds, choices, view: v.onView, viewFocus: v.onFocus };
}

function open(page: Page<any>, params: unknown, below: Route[]): Route {
  let screen = page.id;
  for (let n = 2; below.some((r) => r.screen === screen); n++) screen = `${page.id}~${n}`;
  const made = page.setup(params);
  if (typeof made === "function") return { page, params, screen, render: made };
  let ready: View | undefined = made;
  const render = () => {
    const v = ready ?? (page.setup(params) as View);
    ready = undefined;
    return v;
  };
  return { page, params, screen, render };
}

function first(r: Route): Screen {
  r.built = build(r);
  return r.built.focus ? { ...r.built.screen, focus: r.built.focus } : r.built.screen;
}

/** refresh draws the pages again: for what changed outside a State (a timer's variable). */
export function refresh(): void {
  if (dirty || starting || !config) return;
  dirty = true;
  void Promise.resolve().then(flush);
}

function flush(): void {
  dirty = false;
  for (const r of routes) {
    const b = build(r);
    const changed = b.json !== r.built?.json;
    r.built = b;
    if (changed) kario.update(b.screen);
  }
}

// settle draws the pages again after a handler, and once more when its
// promise settles; a rejection stays unhandled, so the log shows it.
function settle(out: void | Promise<void>): void | Promise<void> {
  refresh();
  if (out && typeof out.then === "function") return out.finally(refresh);
}

/** The page stack. Back is the system's: the user goes back without the app, which hears of it (onPop). */
export const nav = {
  /** Opens a page on top. */
  push<P>(page: Page<P>, params: P): void {
    const r = open(page, params, routes);
    if (routes.length >= MAX_STACK) routes[routes.length - 1] = r;
    else routes.push(r);
    if (!starting) kario.push(first(r));
    refresh();
  },
  /** Replaces the top page. */
  replace<P>(page: Page<P>, params: P): void {
    const r = open(page, params, routes.slice(0, -1));
    routes[Math.max(0, routes.length - 1)] = r;
    if (!starting) kario.replace(first(r));
    refresh();
  },
  /** Starts the stack again with one page. */
  reset<P>(page: Page<P>, params: P): void {
    const r = open(page, params, []);
    routes = [r];
    popping = [];
    if (!starting) kario.reset(first(r));
    refresh();
  },
  /** Closes the top page (not the first). */
  pop(): void {
    if (routes.length < 2) return;
    const r = routes.pop()!;
    if (!starting) {
      popping.push(r.screen);
      kario.pop();
    }
    r.page.options.onPop?.();
    refresh();
  },
  /** How many pages are open. */
  get depth(): number {
    return routes.length;
  },
  /** The top page's screen id. */
  get top(): string {
    return routes.at(-1)?.screen ?? "";
  },
};

// The page of a Choice of more values than its menu lists: the row's values
// as its page last drew them, the one in force ticked and focused. One
// chosen goes to the row as its menu's would, with the fields its page had.
const ChoicePage = page<{ screen: string; node: string; fields: Record<string, string> }>(
  "karioui.choice",
  (p) => () => {
    const spec = routes.find((r) => r.screen === p.screen)?.built?.choices.get(p.node);
    if (!spec) return { title: "", body: [] };
    const pick = (v: string) => (e: ActionEvent) => {
      const out = spec.choose(v, { ...e, screen: p.screen, node: p.node, action: "=" + v, fields: { ...p.fields, ...e.fields } });
      nav.pop();
      return out;
    };
    return {
      title: spec.title,
      focus: "c" + Math.max(0, spec.choices.findIndex(([v]) => v === spec.cur)),
      body: spec.choices.map(([v, label], i) => {
        const on = v === spec.cur;
        return bound({ kind: "item", id: "c" + i, title: label, trailing: on ? "✓" : undefined, role: "radio", checked: on }, { acts: [act("pick", label, pick(v), { primary: true })] });
      }),
    };
  },
  { transient: true },
);

export interface AppConfig {
  /** The first page. */
  root: Page<void>;
  /** The app starts; arg is the deep link, restored what save() returned before the system ended it. */
  onStart?(arg: string, restored: unknown): void;
  /** A deep link: at start (arg) and while running (the "open" event). */
  onOpen?(link: string): void;
  /**
   * A system event (22-developer-api.md §5), but view: a page's goes to its
   * View.onView and onFocus. text is the line for the user some events carry
   * (why call.ended ended the call), "" for none, also on a kario-jsrt too
   * old to give it.
   */
  onEvent?(name: EventName, value: string, text: string): void;
  onForeground?(): void;
  onBackground?(): void;
  onNotif?(n: NotifEvent): void;
  /** More than the saved states and the pages, for a tombstone (JSON). */
  save?(): unknown;
}

interface Tomb {
  karioui: 1;
  routes: { page: string; params: unknown }[];
  states: Record<string, unknown>;
  app?: unknown;
}

function tomb(): Tomb {
  const rs: Tomb["routes"] = [];
  for (const r of routes) {
    if (r.page.options.transient) break;
    rs.push({ page: r.page.id, params: r.params });
  }
  const states: Record<string, unknown> = {};
  for (const [k, c] of saved) states[k] = c.value;
  return { karioui: 1, routes: rs, states, app: config?.save?.() };
}

function isTomb(v: unknown): v is Tomb {
  return !!v && typeof v === "object" && (v as Tomb).karioui === 1 && Array.isArray((v as Tomb).routes);
}

// dispatch runs what an action on one of the pages does; an action on a page
// no longer in the stack does nothing (its handlers are gone with it).
function dispatch(e: ActionEvent): void | Promise<void> {
  const r = routes.find((x) => x.screen === e.screen);
  if (!r?.built) return;
  for (const [id, st] of r.built.binds) if (Object.hasOwn(e.fields, id)) st.set(e.fields[id]);
  const h = r.built.handlers.get(slot(e.node, e.action)) ?? r.built.handlers.get(slot("", e.action));
  return settle(h?.(e));
}

// viewed hands the view event to the page it names, as dispatch does an
// action: to its onView and onFocus as last drawn, to nothing once it left
// the stack.
function viewed(value: string): void {
  const v = JSON.parse(value) as ViewState;
  const b = routes.find((x) => x.screen === v.screen)?.built;
  if (b?.view) settle(b.view(v.first, v.last));
  if (b?.viewFocus) settle(b.viewFocus(v.focus ?? ""));
}

export interface PreviewOptions<P> {
  /** The page's parameters. */
  params?: P;
  /** Sets the sample state the preview shows: every State the page reads (previews run one after another). */
  state?: () => void;
  /** Settings › Large text on: the system draws the page a step bigger. */
  largeText?: boolean;
}

interface Preview {
  name: string;
  page: Page<any>;
  options: PreviewOptions<any>;
}

const previews: Preview[] = [];

/**
 * preview names a page drawn with sample state, for kario preview (as
 * SwiftUI's previews): the page is evaluated without the app running, and
 * the system draws it on each form factor. Write them in src/previews.ts,
 * which the app's own build leaves out.
 */
export function preview<P = void>(name: string, page: Page<P>, options: PreviewOptions<P> = {}): void {
  if (previews.some((p) => p.name === name)) throw new Error(`preview "${name}" is defined twice`);
  previews.push({ name, page, options });
}

/** A preview as kario preview gets it: the page's screen, or why it could not be drawn. */
export interface PreviewScreen {
  name: string;
  screen?: Screen;
  error?: string;
  /** The system's Large text for this one (PreviewOptions.largeText). */
  large_text?: boolean;
}

/** renderPreviews evaluates the previews (kario preview calls it; apps do not). */
export function renderPreviews(): PreviewScreen[] {
  return previews.map((p) => {
    try {
      p.options.state?.();
      const s: PreviewScreen = { name: p.name, screen: first(open(p.page, p.options.params, [])) };
      if (p.options.largeText) s.large_text = true;
      return s;
    } catch (e) {
      return { name: p.name, error: e instanceof Error ? (e.stack ?? String(e)) : String(e) };
    }
  });
}

/**
 * app runs the app: root is its first page (or the configuration's). It
 * takes the module "kario"'s handlers; with KarioUI an app hears of the
 * system through the configuration instead.
 */
export function app(root: Page<void> | AppConfig): void {
  config = "setup" in root ? { root } : root;
  const c = config;
  kario.on("start", (arg, restored) => {
    starting = true;
    try {
      routes = [];
      let appState: unknown = restored;
      if (isTomb(restored)) {
        appState = restored.app;
        for (const [k, v] of Object.entries(restored.states ?? {})) saved.get(k)?.restore(v);
        for (const s of restored.routes) {
          const p = pages.get(s.page);
          if (!p || (routes.length === 0 && p !== c.root)) break;
          routes.push(open(p, s.params, routes));
        }
      }
      if (routes.length === 0) routes.push(open(c.root, undefined, []));
      c.onStart?.(arg, appState);
      if (arg) c.onOpen?.(arg);
    } finally {
      starting = false;
    }
    routes.forEach((r, i) => (i ? kario.push : kario.reset)(first(r)));
  });
  kario.on("action", dispatch);
  kario.on("popped", (screen) => {
    if (popping[0] === screen) {
      popping.shift();
      return;
    }
    if (routes.length > 1 && routes.at(-1)!.screen === screen) {
      routes.pop()!.page.options.onPop?.();
      refresh();
    }
  });
  kario.on("save", tomb);
  kario.on("event", (name, value, text = "") => {
    if (name === "view") return viewed(value);
    if (name === "open") c.onOpen?.(value);
    settle(c.onEvent?.(name, value, text));
  });
  kario.on("foreground", () => settle(c.onForeground?.()));
  kario.on("background", () => settle(c.onBackground?.()));
  kario.on("notif", (n) => settle(c.onNotif?.(n)));
}
