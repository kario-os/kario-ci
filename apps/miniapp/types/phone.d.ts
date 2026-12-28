// Types for phone mini-programs (JS logic + phone.Ui view). Mirrors
// fw/ui/proto.go; the host strips types at load time, tsc checks them here.

type Style = "" | "dim" | "accent" | "title" | "ok" | "warn" | "big";

interface UiAction {
  id: string;
  label: string;
  key?: string;
  primary?: boolean;
  group?: "item" | "page" | "danger";
  confirm?: string;
}

interface UiNodeBase {
  id?: string;
  actions?: UiAction[];
}

interface TextNode extends UiNodeBase { kind: "text"; text: string; style?: Style }
interface SectionNode extends UiNodeBase { kind: "section"; text: string }
interface DocNode extends UiNodeBase { kind: "doc"; text: string }
interface ItemNode extends UiNodeBase {
  kind: "item";
  title: string;
  subtitle?: string;
  trailing?: string;
  badge?: string;
  icon?: string;
  src?: string;
  rows?: number;
  style?: "" | "bubble-in" | "bubble-out";
}
interface InputNode extends UiNodeBase {
  kind: "input";
  placeholder?: string;
  value?: string;
  secret?: boolean;
  submit?: string;
  clear?: boolean;
}
interface ButtonNode extends UiNodeBase { kind: "button"; text: string }
interface ImageNode extends UiNodeBase { kind: "image"; src: string; rows?: number; label?: string; secure?: boolean }
/** A bar filled to fraction (0-1); text is a label on the left, trailing a note on the right. */
interface ProgressNode extends UiNodeBase { kind: "progress"; fraction: number; text?: string; trailing?: string }

type UiNode = TextNode | SectionNode | DocNode | ItemNode | InputNode | ButtonNode | ImageNode | ProgressNode;

interface ActionEvent {
  action: string;
  node: string;
  value: string;
  fields: Record<string, string>;
}

interface PageThis<D> {
  data: D;
  setData(patch: Partial<D>): void;
}

interface PageDef<D> {
  title?: string;
  data?: D;
  actions?: UiAction[];
  onLoad?(query: Record<string, any>): void;
  /**
   * The page came on top (opened, the page over it closed, the program
   * opened again) or left it (a page opened over it, the program closed:
   * the host keeps it running a while, its pages as they are).
   */
  onShow?(): void;
  onHide?(): void;
  /** The page was closed. */
  onUnload?(): void;
  /** The page's nodes: a list, or one node. */
  render(): UiNode | UiNode[];
  onAction?(e: ActionEvent): void;
}

declare function Page<D = Record<string, never>>(name: string, def: PageDef<D> & ThisType<PageThis<D>>): void;

interface Fail { errMsg: string }

declare const phone: {
  /**
   * msg in the device's language: its translation from the mini-program's
   * own locale/<lang>.json ({"English message": "translation"}; lang is
   * PHONE_LANG, default zh-Hans), or msg itself when there is none. With
   * args, %s and %d are replaced by them in order (%s: String(arg), %d:
   * Number(arg) truncated to an integer) and %% is a percent sign; without
   * args the text is returned as it is.
   */
  t(msg: string, ...args: (string | number)[]): string;
  toast(text: string): void;
  navigateTo(page: string, query?: Record<string, unknown>): void;
  navigateBack(delta?: number): void;
  getStorage<T = unknown>(key: string): T | undefined;
  setStorage(key: string, value: unknown): void;
  scanCode(opts: { success?(r: { result: string }): void; fail?(e: Fail): void }): void;
  requestPayment(opts: {
    merchant: string;
    amount: number;
    success?(r: { orderId: string; verified: boolean }): void;
    fail?(e: Fail): void;
  }): void;
  /**
   * Pays a merchant's order: orderStr is the order string the merchant's
   * server made and signed for this mini-program (app "<host>/<name>",
   * docs 22 §4.10); the default payment app shows the order as signed and
   * the user confirms there. success is for "paid" only (errMsg "pay:ok"),
   * a hint: deliver once the server has the provider's notify. fail has
   * errMsg "pay:fail cancel" for the user's no, "pay:fail <reason>"
   * otherwise. Needs the "payment" permission.
   */
  pay(opts: { orderStr: string; success?(r: PayResult): void; fail?(e: Fail & Partial<PayResult>): void }): void;
  /**
   * An HTTP request to the mini-program's own server, the one its app.json
   * declares ("server": "merchant", a server the phone names): url is a
   * path on it with its query ("/v1/orders"), never an address (docs 22
   * §9.5). data: a string goes as it is (text/plain unless header says
   * otherwise), anything else as JSON; GET and DELETE send none. The host
   * adds the program's identity (header Kario-Mini-Program: "<host>/<name>",
   * percent-encoded), keeps no cookies and follows no redirect; at most
   * 64 KB out, 256 KB back, 15 s, 4 at a time, 10 in a burst and then one
   * a second. success has the answer whatever its status, data parsed
   * when it is JSON (dataType "text": the text as it is; responseType
   * "arraybuffer": its bytes as an ArrayBuffer, under the same 256 KB).
   * fail has errMsg "request:fail <reason>", "request:fail no server" on a
   * phone that names no such server. complete follows success or fail,
   * once. Like scanCode, it fails while the program is closed. The task's
   * abort() ends a request under way with fail "request:fail abort" (the
   * host closes its connection, and it no longer counts among the 4);
   * after success or fail it does nothing.
   */
  request(opts: {
    url: string;
    method?: "GET" | "POST" | "PUT" | "DELETE";
    header?: Record<string, string>;
    data?: unknown;
    dataType?: "json" | "text";
    responseType?: "text" | "arraybuffer";
    success?(r: RequestResult): void;
    fail?(e: Fail): void;
    complete?(r: RequestResult | Fail): void;
  }): RequestTask;
  /**
   * Seals data (a string as UTF-8, or bytes; at most 4096 bytes) for this
   * mini-program and purpose (1 to 128 bytes, its own name for it, "token"
   * say) under a key of its own that never leaves the system (docs 22
   * §4.1); it resolves to text the program keeps where it likes
   * (setStorage) and hands to unseal when needed. Neither the host nor
   * another mini-program opens it, nor another phone. Needs the "keystore"
   * permission; the user is asked the first time. Like scanCode, it fails
   * while the program is closed.
   */
  seal(purpose: string, data: string | ArrayBuffer | Uint8Array): Promise<string>;
  /**
   * What seal sealed for this mini-program and the same purpose. Once its
   * keys were cleared (the host uninstalled, a factory reset, the device
   * unlocked or locked again) it rejects for good and sealGone(e) is true:
   * start that over (sign in again). Not sealed by this mini-program for
   * this purpose, or changed: e.message is "not sealed by this app for this
   * purpose, or changed".
   */
  unseal(purpose: string, sealed: string): Promise<Uint8Array>;
  /** unsealText is unseal of a string seal sealed. */
  unsealText(purpose: string, sealed: string): Promise<string>;
  /** sealGone: unseal rejected because the key it was sealed under was cleared, not because it was given something else. */
  sealGone(e: unknown): boolean;
  /**
   * The device's attestation (docs 22 §4.1) of this mini-program, identity
   * "<host>/<name>", and nonce: the one its server gave it for this
   * sign-in, passed on as it is (no "|"). Send the whole object to that
   * server, which checks it with keystore.VerifyAttestation(root,
   * attestation, "<host>/<name>", nonce) or keystore.Judge: a replay, a
   * nonce not its own or another program's attestation fails there. alg
   * "sm2" or "p256" attests on that chain, Ed25519 without it. Needs the
   * "attest" permission; the user is asked nothing. Like scanCode, it fails
   * while the program is closed.
   */
  attest(opts: { nonce: string; alg?: "sm2" | "p256" }): Promise<Attestation>;
};

/** What attest resolves to, as the system signed it (fields of ui.Attestation, risk signals among the others). */
interface Attestation {
  alg?: string;
  device_id: string;
  device_pub: string;
  device_cert: string;
  app_id: string;
  nonce: string;
  boot: string;
  sig: string;
  [field: string]: unknown;
}

interface RequestResult {
  errMsg: "request:ok";
  statusCode: number;
  /** The answer's headers but Set-Cookie, repeated ones joined with ", ". */
  header: Record<string, string>;
  data: any;
}

interface RequestTask {
  abort(): void;
}

interface PayResult {
  errMsg: string;
  status: "paid" | "cancelled" | "failed";
  out_trade_no: string;
  prepay_id: string;
  reason?: string;
  trust: "notify";
}

declare const ui: {
  text(t: string, style?: Style): TextNode;
  section(t: string): SectionNode;
  doc(md: string, id?: string): DocNode;
  item(o: Omit<ItemNode, "kind">): ItemNode;
  input(o: Omit<InputNode, "kind">): InputNode;
  image(src: string, rows?: number): ImageNode;
  progress(fraction: number, note?: string, label?: string): ProgressNode;
  button(id: string, label: string): ButtonNode;
  primary(id: string, label: string): UiAction;
  action(id: string, label: string, key?: string): UiAction;
  danger(id: string, label: string, confirm?: string): UiAction;
};

// JSX (app.tsx): elements are phone.Ui nodes, text children become the
// node's text. Compile with "jsx": "react", "jsxFactory": "h",
// "jsxFragmentFactory": "Fragment".
declare function h(type: string, props: Record<string, unknown> | null, ...children: unknown[]): UiNode;
declare function h<R extends UiNode | UiNode[]>(type: (props: any) => R, props: Record<string, unknown> | null, ...children: unknown[]): R;
declare function Fragment(props: { children?: unknown[] }): UiNode[];

declare namespace JSX {
  /** An element is a node; a fragment (<>…</>) is a list of them. */
  type Element = UiNode | UiNode[];
  interface ElementChildrenAttribute { children: {} }
  interface IntrinsicElements {
    text: { style?: Style; children?: unknown };
    section: { children?: unknown };
    doc: { id?: string; children?: unknown };
    item: Omit<ItemNode, "kind">;
    input: Omit<InputNode, "kind">;
    image: { src: string; rows?: number };
    progress: { fraction: number; trailing?: string; children?: unknown };
    button: { id: string; action?: string; children?: unknown };
  }
}
