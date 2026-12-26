// @kario/test: an app's tests under Node.js against a fake Shell (kario test,
// 29-app-development.md §4). launch() starts the app's built main.js as the
// Shell would, speaking the same protocol through the same runtime as kario
// run (sdk/ts/node), and the driver plays the user: keys, typing, the
// Options menu, Back, leaving the screen, the system ending the app. The
// focus and keys are a simple model of the Shell's (22-developer-api.md §3);
// the selftest on the real Shell stays the reference.
import type { Action, Node, Notification, Screen, ViewState } from "kario";

/** What kario test's runner (sdk/ts/node/test.mjs) provides. */
interface Host {
  test(name: string, fn: () => void | Promise<void>): unknown;
  /** Every launch's Shell in this process, whichever test file's: an id is never used twice. */
  shells: Map<string, FakeShell>;
  appURL: string;
  /** The language apps start in unless launch says (kario test -lang). */
  lang: string;
  /** The platform level apps start on unless launch says: the SDK's. */
  platform: number;
  /** The platform level a capability version came in at ("name@1" is "name"); 0 for one the SDK does not know. */
  capLevel(cap: string): number;
  /** Sets TZ, the zone Date's local time is in: one for the process, every test file's. */
  zone(name: string): void;
  /** Sets the phone's clock, the machine's plus ms, for Date.now() and new Date(): one for the process. */
  clock(ms: number): void;
  /** The machine's clock, whatever the phone's says. */
  machineNow(): number;
  manifest(): { id?: string; permissions?: string[] } | undefined;
  readFile(rel: string): string | undefined;
  immediate(fn: () => void): void;
  later(fn: () => void, ms: number): void;
  /** The app's WebSocket to the test's server (sdk/ts/node/wstest.mjs): the socket its runtime speaks on. */
  webSocket(to: SocketTarget, answer: LaunchOptions["websocket"], onPeer: (p: WebSocketPeer) => void, activity: () => void): unknown;
  /** A path for a file named name in a directory of the process's own, removed when it ends. */
  tempFile(name: string): string;
}

/** The app's database as fake.mjs gives it (sdk/ts/node/db.mjs). */
interface Database {
  /** Whether operations are queued or under way. */
  busy(): boolean;
  /** Resolves once those queued so far are done. */
  settled(): Promise<void>;
}

/** Where a WebSocket connects, as the runtime asks for its connection. */
interface SocketTarget {
  secure: boolean;
  host: string;
  port: number;
}

const host = (globalThis as unknown as { __karioTest?: Host }).__karioTest;

function need(): Host {
  if (!host) throw new Error("@kario/test runs under kario test");
  return host;
}

/** Each test file is bundled with its own copy of this module: its zone and clock, its code's from the start. */
let zone = "UTC";
host?.zone(zone);
let clock = 0;
host?.clock(clock);

/**
 * phoneZone sets the phone's time zone (an IANA name) for the code that
 * runs now and the tests that follow: Date's local time is the zone's, and
 * an app starts in it, as the Shell starts one in the phone's zone. Without
 * it the phone's zone is UTC, whatever the machine's.
 */
export function phoneZone(name: string): void {
  zone = name;
  need().zone(name);
}

/**
 * phoneTime sets the phone's clock to at (milliseconds since the epoch, as
 * Date.now() gives) for the code that runs now and the tests that follow:
 * Date.now() and new Date() then read at plus the time passed since, the
 * app's code too. A file that compares dates it computes as it loads with
 * dates the app computes later sets it, so that no midnight falls between
 * the two. Without it the phone's clock is the machine's.
 */
export function phoneTime(at: number): void {
  clock = at - need().machineNow();
  need().clock(clock);
}

/** test is node:test's test: a named case, failed by what it throws, run in the phone's zone and on its clock. */
export function test(name: string, fn: () => void | Promise<void>): void {
  const z = zone;
  const c = clock;
  need().test(name, () => {
    need().zone(z);
    need().clock(c);
    return fn();
  });
}

/** A fake capability: what call(cap, args) resolves to; throw to fail it (the error's message is the platform's text, "cancelled" for a user's no). */
export type Capability = (args: any) => unknown;

const filesMark = Symbol("withFiles");

interface WithFiles {
  [filesMark]: true;
  data: unknown;
  files: (string | Uint8Array)[];
}

/**
 * withFiles is a fake capability's answer with files, as media.pick, file.pick
 * and file.open hand them over: the app finds each file's bytes (a string is
 * UTF-8) as a KarioFile on the result's "files".
 */
export function withFiles(data: unknown, ...files: (string | Uint8Array)[]): unknown {
  return { [filesMark]: true, data, files } satisfies WithFiles;
}

function isWithFiles(v: unknown): v is WithFiles {
  return typeof v === "object" && v !== null && filesMark in v;
}

/** A file the fake Shell hands over, as the runtime reads one (sdk/ts/node/runtime.mjs). */
interface FileHandle {
  stat(): { size: number; regular: boolean };
  read(buf: Uint8Array, position: number | null): number;
  write(buf: Uint8Array, position: number): number;
  close(): void;
}

/** A capability's call as the fake Shell got it: files are the bytes of the files it sent (call's { files }, putImage's file). */
export interface Call {
  cap: string;
  args: unknown;
  files?: Uint8Array[];
}

/** The bytes of a file the app sent, read by position (the app's KarioFile reads on from where it was). */
function bytesOf(h: FileHandle): Uint8Array {
  const out = new Uint8Array(h.stat().size);
  for (let at = 0; at < out.byteLength; ) {
    const n = h.read(out.subarray(at), at);
    if (n <= 0) return out.slice(0, at);
    at += n;
  }
  return out;
}

function memoryFile(data: string | Uint8Array, open: Set<FileHandle>): FileHandle {
  const bytes = typeof data === "string" ? new TextEncoder().encode(data) : Uint8Array.from(data);
  let at = 0;
  const h: FileHandle = {
    stat: () => ({ size: bytes.byteLength, regular: true }),
    read(buf, position) {
      const from = position ?? at;
      const n = Math.max(0, Math.min(buf.byteLength, bytes.byteLength - from));
      buf.set(bytes.subarray(from, from + n));
      if (position === null) at += n;
      return n;
    },
    write() {
      throw new Error("EBADF: the file is read-only");
    },
    close() {
      open.delete(h);
    },
  };
  open.add(h);
  return h;
}

/** A request the app's fetch made, as it went out (after fetch's checks). */
export interface FetchRequest {
  url: string;
  method: string;
  headers: Record<string, string>;
  body?: Uint8Array;
  timeout: number;
}

/** What a test answers a fetch with; a throw is a network failure. */
export interface FetchAnswer {
  status?: number;
  /** A Set-Cookie header is kept in the app's jar for credentials: "include" (several: an array). */
  headers?: Record<string, string | string[]>;
  /** The body whole, or its chunks as they come (for an app reading response.body). */
  body?: string | Uint8Array | AsyncIterable<string | Uint8Array>;
  url?: string;
  redirected?: boolean;
}

/** The runtime's side of a request beside what the test sees (sdk/ts/node/net.mjs): a body from a stream is its reader. */
interface RuntimeRequest extends Omit<FetchRequest, "body"> {
  body?: Uint8Array | { read(): Promise<{ done: boolean; value?: Uint8Array }> };
  jar?: { header(url: string): string; store(url: string, lines: string[]): void };
  onCancel?: (f: () => void) => void;
}

/** A body from a stream as the bytes that went. */
async function bodyOf(b: RuntimeRequest["body"]): Promise<Uint8Array | undefined> {
  if (b === undefined || b instanceof Uint8Array) return b;
  const parts: Uint8Array[] = [];
  for (let r = await b.read(); !r.done; r = await b.read()) if (r.value) parts.push(r.value);
  const all = new Uint8Array(parts.reduce((n, p) => n + p.byteLength, 0));
  let at = 0;
  for (const p of parts) {
    all.set(p, at);
    at += p.byteLength;
  }
  return all;
}

/** A WebSocket's opening handshake as the test's server sees it. */
export interface WebSocketRequest {
  /** wss:// or ws://, the host and the path the app asked for. */
  url: string;
  /** The protocols the app offered. */
  protocols: string[];
  /** The handshake's headers (lower-case names), the app's own among them. */
  headers: Record<string, string>;
}

/** How the test's server answers a handshake; nothing at all accepts it without a protocol. */
export interface WebSocketAnswer {
  /** One of those offered, chosen. */
  protocol?: string;
  /** An HTTP status other than 101 refuses (the app gets error, then close 1006). */
  status?: number;
  /** More headers in the answer. */
  headers?: Record<string, string>;
}

/** The test's server's side of a WebSocket the app opened (app.websocket()). */
export interface WebSocketPeer extends WebSocketRequest {
  /** The protocol chosen ("" for none). */
  readonly protocol: string;
  /** The handshake was accepted and nothing has closed yet. */
  readonly open: boolean;
  /** What the app sent, in order: text as strings, binary as bytes. */
  readonly messages: readonly (string | Uint8Array)[];
  /** Why launch's websocket threw (the handshake was refused with 500), or "". */
  readonly refused: string;
  /** The next message from the app not taken yet, waiting up to ms (2000). */
  next(ms?: number): Promise<string | Uint8Array>;
  /** A text message (a string) or a binary one to the app. */
  send(data: string | Uint8Array | ArrayBuffer): void;
  /** A ping; the app's runtime answers with a pong. */
  ping(data?: string | Uint8Array): void;
  /** Bytes as they are, for a server that breaks the protocol (a masked frame, text that is not UTF-8). */
  sendRaw(data: string | Uint8Array): void;
  /** The server closes; the app answers with its close (wasClean); resolves once the connection is over. */
  close(code?: number, reason?: string): Promise<void>;
  /** The connection breaks without a close: the app sees 1006. */
  drop(): void;
  /** Once the connection is over: the close's code and reason (1006 and clean false without one). */
  readonly closed: Promise<{ code: number; reason: string; clean: boolean }>;
}

export interface LaunchOptions {
  /** PHONE_LANG (default kario test's -lang, else "en"). */
  lang?: string;
  /**
   * PHONE_PLATFORM, the system's platform level (default the SDK's,
   * PlatformLevel): on a lower one, a capability of a higher level is
   * answered "unknown capability", as such a system answers, whatever
   * capabilities says (22-developer-api.md §2.2).
   */
  platform?: number;
  /** The deep link the app starts with. */
  arg?: string;
  /** What the previous process saved (a tombstone's state). */
  restored?: unknown;
  /** The app's storage as a previous process left it. */
  storage?: Record<string, string>;
  /** The phone's disk is full from the start (the app's diskFull). */
  diskFull?: boolean;
  /** Answers to capability calls by name; without one a call fails. */
  capabilities?: Record<string, Capability>;
  /** Answers to the app's fetch; without it every fetch fails (a test does not reach the network). */
  fetch?: (req: FetchRequest) => FetchAnswer | Promise<FetchAnswer>;
  /**
   * The test's WebSocket server answering the app's handshakes (wss:// and
   * ws:// to anywhere end there; the network is not reached); without it
   * every handshake is accepted without a protocol. The test plays the
   * server through app.websocket().
   */
  websocket?: (req: WebSocketRequest) => WebSocketAnswer | void | Promise<WebSocketAnswer | void>;
}

/** The protocol's messages, as the fake Shell reads and writes them. */
interface Msg {
  t: string;
  app?: string;
  proto?: string;
  screen?: Screen;
  screen_id?: string;
  node?: string;
  action?: string;
  value?: string;
  fields?: Record<string, string>;
  text?: string;
  notif?: Notification;
  state?: string;
  req?: number;
  cap?: string;
  args?: unknown;
  ok?: boolean;
  err?: string;
  data?: unknown;
  event?: string;
}

interface Page {
  screen: Screen;
  focus: string;
  inputs: Record<string, string>;
  sent: Record<string, string | undefined>;
}

/** The most values the system lists in the menu beside a row (ui.ChoiceMenuMax). */
const CHOICE_MENU_MAX = 8;

/** A menu the Shell shows over the page, which the keys go to until it closes. */
export interface Menu {
  /** The id of the choice row whose values these are, the menu beside it; "" for the Options menu. */
  row: string;
  /** The entries' labels, in order. */
  entries: string[];
  /** The entry OK picks: the value in force as the menu opened, if there is one. */
  selected: number;
}

interface OpenMenu {
  row: string;
  actions: Action[];
  selected: number;
  page: Page;
  node: Node;
}

/** The action OK runs on n, as the Shell's ui.Node.PrimaryAction: the primary one, a button's first. */
function primaryAction(n: Node): Action | undefined {
  return n.actions?.find((a) => a.primary) ?? (n.kind === "button" ? n.actions?.[0] : undefined);
}

function focusable(n: Node): boolean {
  switch (n.kind) {
    case "input":
    case "button":
    case "web":
      return true;
    case "item":
    case "media":
    case "image":
    case "doc":
      return !!n.actions?.length;
    case "canvas":
      return !!n.canvas?.keys || !!n.actions?.length;
  }
  return false;
}

function focusables(s: Screen): Node[] {
  return s.body.filter((n) => n.id && focusable(n));
}

function nodeText(n: Node, typed?: string): string[] {
  return [n.text, n.title, n.subtitle, n.trailing, n.badge, n.kind === "input" ? typed || n.placeholder : undefined].filter(
    (s): s is string => !!s,
  );
}

/** The fake Shell: one app process's other end. */
class FakeShell {
  readonly appId: string;
  readonly lang: string;
  readonly platform: number;
  readonly store: Record<string, string>;
  readonly storage: { load(): string | undefined; save(text: string): void };
  readonly stack: Page[] = [];
  readonly toasts: string[] = [];
  readonly notifications: Notification[] = [];
  readonly withdrawnCalls: string[] = [];
  readonly calls: Call[] = [];
  readonly fetches: FetchRequest[] = [];
  readonly sockets: WebSocketPeer[] = [];
  socketsTaken = 0;
  readonly logs: string[] = [];
  readonly confirmed: string[] = [];
  /** Files handed to the app that it has not closed. */
  readonly openFiles = new Set<FileHandle>();
  saved: unknown;
  diskFull: boolean;
  hello = false;
  ended = false;
  /** The app is in front: launched, not sent to the background since. */
  front = true;
  activity = 0;
  /** The page and the focus the app was last told of (view_focus), as the Shell's viewWatch. */
  private told?: { page: Page; focus: string };
  /** The app's database: a file of its own, a relaunch's the one before it left. */
  readonly dbFile: string;
  db?: Database;
  private toApp?: (line: string, files: FileHandle[]) => void;
  private close?: () => void;

  constructor(
    readonly id: string,
    readonly o: LaunchOptions,
    dbFile?: string,
  ) {
    this.dbFile = dbFile ?? need().tempFile("kario-db.sqlite");
    this.appId = need().manifest()?.id ?? "com.example.test";
    this.lang = o.lang ?? need().lang;
    this.platform = o.platform ?? need().platform;
    if (!Number.isInteger(this.platform) || this.platform < 1) throw new RangeError(`launch: platform ${this.platform} is not a platform level (a whole number from 1)`);
    this.store = { ...(o.storage ?? {}) };
    this.diskFull = o.diskFull ?? false;
    this.storage = {
      load: () => (Object.keys(this.store).length ? JSON.stringify(this.store) : undefined),
      save: (text: string) => {
        if (this.diskFull) throw new Error("No space left on device");
        const next = JSON.parse(text) as Record<string, string>;
        for (const k of Object.keys(this.store)) delete this.store[k];
        Object.assign(this.store, next);
      },
    };
  }

  /** fake.mjs connects the app's runtime. */
  attach(toApp: (line: string, files: FileHandle[]) => void, close: () => void): void {
    this.toApp = toApp;
    this.close = close;
  }

  log(line: string): void {
    this.logs.push(line);
  }

  send(m: Msg, files: (string | Uint8Array)[] = []): void {
    if (this.ended) return;
    const line = JSON.stringify(files.length ? { ...m, fds: files.length } : m);
    this.activity++;
    need().immediate(() => {
      if (!this.ended) this.toApp?.(line, files.map((f) => memoryFile(f, this.openFiles)));
    });
  }

  /** A message from the app (its runtime's send), with the files it sent (the app's own handles). */
  fromApp(line: string, files: FileHandle[] = []): void {
    if (this.ended) return;
    this.activity++;
    const m = JSON.parse(line) as Msg;
    switch (m.t) {
      case "hello":
        this.hello = true;
        break;
      case "reset":
        this.stack.length = 0;
        this.stack.push(this.page(m.screen!));
        break;
      case "push":
        if (this.stack.length >= 32) this.stack[this.stack.length - 1] = this.page(m.screen!);
        else this.stack.push(this.page(m.screen!));
        break;
      case "replace":
        this.stack[Math.max(0, this.stack.length - 1)] = this.page(m.screen!);
        break;
      case "update":
        for (const p of this.stack) if (p.screen.id === m.screen!.id) this.replace(p, m.screen!);
        break;
      case "pop":
        if (this.stack.length > 1) this.send({ t: "popped", screen_id: this.stack.pop()!.screen.id });
        break;
      case "toast":
        this.toasts.push(m.text ?? "");
        break;
      case "notify":
        if (m.notif) this.notifications.push(m.notif);
        break;
      case "withdraw_call":
        this.withdrawnCalls.push(m.value ?? "");
        break;
      case "state":
        this.saved = m.data;
        break;
      case "req":
        this.request(m, files);
        break;
    }
    this.viewTell();
  }

  /**
   * viewTell tells the app where the focus is on its top page if that page
   * has view_focus and the app does not know it yet, as the Shell's
   * viewTell (shell/appview.go): a page come to the top, a focus that
   * moved. Nothing is laid out here, so first and last are "", whether the
   * page has view or not. True: it was told.
   */
  viewTell(): boolean {
    const p = this.stack.at(-1);
    if (!this.front || !p?.screen.view_focus || (this.told?.page === p && this.told.focus === p.focus)) return false;
    this.told = { page: p, focus: p.focus };
    const v: ViewState = { screen: p.screen.id, first: "", last: "" };
    if (p.focus) v.focus = p.focus;
    this.send({ t: "event", event: "view", value: JSON.stringify(v) });
    return true;
  }

  /** The app's WebSocket (its runtime's io.connect): to the test's server. */
  connect(to: SocketTarget): unknown {
    this.activity++;
    return need().webSocket(
      to,
      this.o.websocket,
      (p) => this.sockets.push(p),
      () => this.activity++,
    );
  }

  /** The app's fetch (its runtime's io.fetch). */
  async fetch(r: RuntimeRequest): Promise<FetchAnswer> {
    this.activity++;
    const { jar, onCancel: _, body, ...rest } = r;
    const req: FetchRequest = { ...rest, body: await bodyOf(body) };
    const cookie = jar?.header(req.url);
    if (cookie) req.headers = { ...req.headers, Cookie: cookie };
    this.fetches.push(req);
    const answer = this.o.fetch;
    if (!answer) throw new TypeError("fetch: no answer in this test (launch's fetch)");
    return Promise.resolve()
      .then(() => answer(req))
      .then((a) => {
        const set = Object.entries(a.headers ?? {}).find(([k]) => k.toLowerCase() === "set-cookie")?.[1];
        if (jar && set) jar.store(req.url, Array.isArray(set) ? set : [set]);
        const headers: Record<string, string> = {};
        for (const [k, v] of Object.entries(a.headers ?? {})) headers[k] = Array.isArray(v) ? v.join(", ") : v;
        return { ...a, headers };
      })
      .catch((e: unknown) => {
        throw new TypeError("fetch: " + (e instanceof Error ? e.message : String(e)));
      })
      .finally(() => this.activity++);
  }

  private request(m: Msg, files: FileHandle[]): void {
    const cap = m.cap ?? "";
    this.calls.push(files.length ? { cap, args: m.args, files: files.map(bytesOf) } : { cap, args: m.args });
    const fake = this.o.capabilities?.[cap];
    const answer = (r: Pick<Msg, "ok" | "err" | "data">, files?: (string | Uint8Array)[]) => this.send({ ...r, t: "res", req: m.req }, files);
    if (need().capLevel(cap) > this.platform) {
      answer({ ok: false, err: `unknown capability ${JSON.stringify(cap)}` });
      return;
    }
    if (!fake) {
      answer({ ok: false, err: `${cap}: no answer in this test (launch's capabilities)` });
      return;
    }
    Promise.resolve()
      .then(() => fake(m.args))
      .then(
        (data) => (isWithFiles(data) ? answer({ ok: true, data: data.data }, data.files) : answer({ ok: true, data })),
        (e: unknown) => answer({ ok: false, err: e instanceof Error ? e.message : String(e) }),
      );
  }

  private page(s: Screen): Page {
    const fs = focusables(s);
    let focus = "";
    if (s.focus) focus = s.focus;
    else if (s.bottom && fs.length) focus = fs[fs.length - 1].id!;
    else if (fs.length) focus = fs[0].id!;
    const p: Page = { screen: s, focus, inputs: {}, sent: {} };
    this.syncInputs(p);
    return p;
  }

  // replace keeps the focus by node id, else the next focusable, as the Shell does.
  private replace(p: Page, s: Screen): void {
    const old = p.screen.body.findIndex((n) => n.id === p.focus);
    p.screen = s;
    this.syncInputs(p);
    const fs = focusables(s);
    if (!fs.some((n) => n.id === p.focus)) {
      const after = fs.find((n) => s.body.indexOf(n) >= old);
      p.focus = (after ?? fs.at(-1))?.id ?? "";
    }
  }

  private syncInputs(p: Page): void {
    for (const n of p.screen.body) {
      if (n.kind !== "input" || !n.id) continue;
      if (!(n.id in p.inputs) || n.value !== p.sent[n.id]) p.inputs[n.id] = n.value ?? "";
      p.sent[n.id] = n.value;
    }
  }

  end(): void {
    this.ended = true;
    this.close?.();
  }
}

/** The app under test, driven as a user would. */
export class App {
  private open?: OpenMenu;

  constructor(private readonly sh: FakeShell) {}

  private get top(): Page {
    const p = this.sh.stack.at(-1);
    if (!p) throw new Error("the app has no page");
    return p;
  }

  /** The top page as the app last sent it. */
  get screen(): Screen {
    return this.top.screen;
  }
  /** Every page, the first one first. */
  get stack(): Screen[] {
    return this.sh.stack.map((p) => p.screen);
  }
  /** The focused node's id on the top page. */
  get focus(): string {
    return this.top.focus;
  }
  /** The menu open over the page (OK on a row without a primary action opened it), if one is. */
  get shownMenu(): Menu | undefined {
    const m = this.open;
    return m && { row: m.row, entries: m.actions.map((a) => a.label), selected: m.selected };
  }
  /** The app's ID, its manifest's, as the app's appId reads it. */
  get appId(): string {
    return this.sh.appId;
  }
  get toasts(): readonly string[] {
    return this.sh.toasts;
  }
  get notifications(): readonly Notification[] {
    return this.sh.notifications;
  }
  /** The IDs of the incoming calls the app withdrew (withdrawCall), in order. */
  get withdrawnCalls(): readonly string[] {
    return this.sh.withdrawnCalls;
  }
  /** The requests the app's fetch made, in order. */
  get fetches(): readonly FetchRequest[] {
    return this.sh.fetches;
  }

  /** The capabilities the app called, in order, with the bytes of the files a call sent. */
  get calls(): readonly Call[] {
    return this.sh.calls;
  }
  /** The WebSockets the app opened, in order: the test's server's side of each. */
  get websockets(): readonly WebSocketPeer[] {
    return this.sh.sockets;
  }

  /** The next WebSocket the app opened that this has not given yet, waiting up to ms for it. */
  async websocket(ms = 2000): Promise<WebSocketPeer> {
    const until = Date.now() + ms;
    while (this.sh.socketsTaken >= this.sh.sockets.length) {
      if (Date.now() > until) throw new Error(`the app opened no WebSocket within ${ms} ms:\n${this.dump()}`);
      await new Promise<void>((r) => need().later(r, 10));
    }
    return this.sh.sockets[this.sh.socketsTaken++];
  }
  /** What the app last handed over for a tombstone. */
  get saved(): unknown {
    return this.sh.saved;
  }
  /** The app's storage (key: JSON text). */
  get storage(): Readonly<Record<string, string>> {
    return this.sh.store;
  }
  /**
   * The phone's disk is full (launch's diskFull to start with): while it
   * is, the app's storage is not written and storage.flush rejects with
   * "storage: No space left on device", as on a full phone; once it is not,
   * the next change writes it all.
   */
  get diskFull(): boolean {
    return this.sh.diskFull;
  }
  set diskFull(full: boolean) {
    this.sh.diskFull = full;
  }
  /** The app's log lines (console and the runtime's reports). */
  get log(): readonly string[] {
    return this.sh.logs;
  }
  /** The confirmations the user accepted (an action's confirm text). */
  get confirmed(): readonly string[] {
    return this.sh.confirmed;
  }
  /** How many files from replies (withFiles) the app holds open: 0 once it closed each. */
  get openFiles(): number {
    return this.sh.openFiles.size;
  }

  /** What the top page shows: the title, then each node's text, an input's typed text. */
  text(): string {
    const p = this.top;
    const lines = [p.screen.title];
    for (const n of p.screen.body) lines.push(nodeText(n, n.id ? p.inputs[n.id] : undefined).join(" · "));
    const right = p.screen.actions?.find((a) => a.id === p.screen.right);
    if (right) lines.push(`[${right.label}]`);
    return lines.filter(Boolean).join("\n");
  }

  has(text: string): boolean {
    return this.sh.stack.length > 0 && this.text().includes(text);
  }

  /** expect fails unless the top page shows text. */
  expect(text: string): void {
    if (!this.has(text)) throw new Error(`the page does not show ${JSON.stringify(text)}:\n${this.dump()}`);
  }

  /** expectGone fails while the top page shows text. */
  expectGone(text: string): void {
    if (this.has(text)) throw new Error(`the page still shows ${JSON.stringify(text)}:\n${this.dump()}`);
  }

  /** at fails unless the top page is this screen id. */
  at(screen: string): void {
    if (this.screen.id !== screen) throw new Error(`at ${this.screen.id}, not ${screen}:\n${this.dump()}`);
  }

  /** wait until the top page shows text (a timer, a capability's answer). */
  async wait(text: string, ms = 2000): Promise<void> {
    const until = Date.now() + ms;
    while (!this.has(text)) {
      if (Date.now() > until) throw new Error(`no ${JSON.stringify(text)} within ${ms} ms:\n${this.dump()}`);
      await new Promise<void>((r) => need().later(r, 10));
    }
  }

  /** The node whose id is idOrText, else whose text is it, else the first (focusable first) whose text includes it. */
  find(idOrText: string): Node | undefined {
    const body = this.screen.body;
    const has = (n: Node) => nodeText(n).some((t) => t.includes(idOrText));
    return (
      body.find((n) => n.id === idOrText) ??
      body.find((n) => nodeText(n).includes(idOrText)) ??
      body.find((n) => focusable(n) && has(n)) ??
      body.find(has)
    );
  }

  private dump(): string {
    if (!this.sh.stack.length) return "(no page)";
    const m = this.open;
    const menu = m ? `\n[menu${m.row ? " beside " + m.row : ""}: ${m.actions.map((a, i) => (i === m.selected ? "> " : "") + a.label).join(", ")}]` : "";
    return `${this.screen.id} (focus ${this.focus || "none"})\n${this.text()}${menu}`;
  }

  private focused(): Node | undefined {
    return this.screen.body.find((n) => n.id === this.focus && focusable(n));
  }

  private fields(): Record<string, string> {
    return { ...this.top.inputs };
  }

  private async run(a: Action, node: Node | undefined, value = "", p = this.top): Promise<void> {
    if (a.confirm) this.sh.confirmed.push(a.confirm);
    this.sh.send({ t: "action", screen_id: p.screen.id, node: node?.id ?? "", action: a.id, value, fields: { ...p.inputs } });
    await this.settle();
  }

  /**
   * OK on n without a primary action, as the Shell's: the values of a choice
   * row (one checked, at most CHOICE_MENU_MAX) in the menu beside it, else
   * the Options menu; either opens on the checked one.
   */
  private openMenu(n: Node): void {
    const own = n.actions?.filter((a) => !a.hidden) ?? [];
    const checked = own.findIndex((a) => a.checked);
    if (checked >= 0 && own.length <= CHOICE_MENU_MAX) {
      this.open = { row: n.id ?? "", actions: own, selected: checked, page: this.top, node: n };
      return;
    }
    const actions = [...own, ...(this.screen.actions ?? []).filter((a) => !a.hidden)];
    this.open = { row: "", actions, selected: Math.max(0, checked), page: this.top, node: n };
  }

  /** A key while a menu is open: ↑↓ move, OK picks, Back closes, an entry's key picks it. */
  private async menuKey(m: OpenMenu, name: string): Promise<void> {
    let pick: Action | undefined;
    switch (name) {
      case "esc":
        this.open = undefined;
        return;
      case "up":
        m.selected = Math.max(0, m.selected - 1);
        return;
      case "down":
        m.selected = Math.max(0, Math.min(m.actions.length - 1, m.selected + 1));
        return;
      case "enter":
      case "long-ok":
        pick = m.actions[m.selected];
        break;
      default:
        pick = m.actions.find((a) => a.key && a.key === name);
    }
    if (!pick) return;
    this.open = undefined;
    await this.run(pick, m.node, "", m.page);
  }

  /** A page with view_focus hears where the focus is now unless it knows (FakeShell.viewTell), and the app answers. */
  private async tellFocus(): Promise<void> {
    if (this.sh.viewTell()) await this.settle();
  }

  /**
   * focusOn moves the focus to a node (by id or text), as the arrow keys
   * would; an open menu closes first. It resolves once a page with
   * view_focus has heard where the focus is and answered.
   */
  focusOn(idOrText: string): Promise<void> {
    const n = this.find(idOrText);
    if (!n?.id || !focusable(n)) throw new Error(`no focusable ${JSON.stringify(idOrText)}:\n${this.dump()}`);
    this.open = undefined;
    this.top.focus = n.id;
    return this.tellFocus();
  }

  /** press: OK on a node (by id or text), or the node's action with that id or label; an open menu closes first. */
  async press(idOrText: string, action?: string): Promise<void> {
    const n = this.find(idOrText);
    if (!n) throw new Error(`no node ${JSON.stringify(idOrText)}:\n${this.dump()}`);
    this.open = undefined;
    if (n.id && focusable(n)) this.top.focus = n.id;
    const a = action ? n.actions?.find((x) => x.id === action || x.label === action) : primaryAction(n);
    if (!a) throw new Error(`${JSON.stringify(idOrText)} has no ${action ? JSON.stringify(action) : "primary action"}`);
    await this.tellFocus();
    await this.run(a, n);
  }

  /** The open menu's entries (shownMenu), else the Options menu's: the focused node's actions, then the page's (hidden ones left out). */
  menu(): string[] {
    if (this.open) return this.open.actions.map((a) => a.label);
    const n = this.focused();
    return [...(n?.actions ?? []), ...(this.screen.actions ?? [])].filter((a) => !a.hidden).map((a) => a.label);
  }

  /** choose runs the entry with this label of the open menu, else of the Options menu (accepting its confirmation). */
  async choose(label: string): Promise<void> {
    const m = this.open;
    if (m) {
      const a = m.actions.find((x) => x.label === label);
      if (!a) throw new Error(`no ${JSON.stringify(label)} in the menu: ${this.menu().join(", ")}`);
      this.open = undefined;
      await this.run(a, m.node, "", m.page);
      return;
    }
    const n = this.focused();
    const own = n?.actions?.find((a) => a.label === label && !a.hidden);
    const page = this.screen.actions?.find((a) => a.label === label && !a.hidden);
    const a = own ?? page;
    if (!a) throw new Error(`no ${JSON.stringify(label)} in the menu: ${this.menu().join(", ")}`);
    await this.run(a, n);
  }

  /**
   * key presses a key: "enter" (OK), "long-ok" (OK held), "esc" (Back),
   * "f2" (the right soft key), "up", "down", "left", "right", "backspace",
   * or one character (typed into a focused input, else a shortcut key).
   * OK on a row without a primary action opens a menu (shownMenu), which
   * takes the keys until it closes. A page with view_focus hears where a
   * key moved the focus (the view event's focus; first and last are "").
   */
  async key(name: string, count = 1): Promise<void> {
    for (let i = 0; i < count; i++) await this.key1(name);
  }

  private async move(dir: number): Promise<void> {
    const fs = focusables(this.screen);
    if (!fs.length) return;
    const i = fs.findIndex((n) => n.id === this.focus);
    const cur = fs[i];
    const grid = this.screen.columns && cur?.style === "tile" ? this.screen.columns : 1;
    const step = Math.abs(dir) === 2 ? 1 : grid;
    const j = Math.min(fs.length - 1, Math.max(0, (i < 0 ? 0 : i) + Math.sign(dir) * step));
    this.top.focus = fs[j].id!;
    await this.tellFocus();
  }

  private async key1(name: string): Promise<void> {
    if (this.open) return this.menuKey(this.open, name);
    const n = this.focused();
    const s = this.screen;
    const actionOf = (id?: string) => s.actions?.find((a) => a.id === id);
    switch (name) {
      case "long-ok": {
        const a = n?.actions?.find((x) => x.key === name) ?? s.actions?.find((x) => x.key === name);
        if (a) return this.run(a, n);
        return this.key1("enter");
      }
      case "enter": {
        if (n?.kind === "input") {
          if (!n.submit) return;
          const value = this.top.inputs[n.id!] ?? "";
          const fields = this.fields();
          if (n.clear) this.top.inputs[n.id!] = "";
          this.sh.send({ t: "action", screen_id: s.id, node: n.id, action: n.submit, value, fields });
          await this.settle();
          return;
        }
        const a = n ? primaryAction(n) : actionOf(s.center);
        if (a) await this.run(a, n);
        else if (n?.actions?.length) this.openMenu(n);
        return;
      }
      case "esc":
        await this.back();
        return;
      case "f2": {
        const a = actionOf(s.right);
        if (a) await this.run(a, n);
        return;
      }
      case "up":
      case "down":
        if (n?.kind === "canvas" && n.canvas?.keys) return this.canvasKey(n, name);
        return this.move(name === "up" ? -1 : 1);
      case "left":
      case "right": {
        if (n?.kind === "canvas" && n.canvas?.keys) return this.canvasKey(n, name);
        const a = n?.actions?.find((x) => x.key === name) ?? s.actions?.find((x) => x.key === name);
        if (a) return this.run(a, n);
        if (n?.style === "tile") return this.move(name === "left" ? -2 : 2);
        return;
      }
      case "backspace":
        if (n?.kind === "input") this.top.inputs[n.id!] = [...(this.top.inputs[n.id!] ?? "")].slice(0, -1).join("");
        return;
    }
    if ([...name].length !== 1) throw new Error(`no key ${JSON.stringify(name)}`);
    if (n?.kind === "input") {
      this.top.inputs[n.id!] = (this.top.inputs[n.id!] ?? "") + name;
      if (n.live) {
        this.sh.send({ t: "action", screen_id: s.id, node: n.id, action: "changed", value: this.top.inputs[n.id!], fields: this.fields() });
        await this.settle();
      }
      return;
    }
    if (n?.kind === "canvas" && n.canvas?.keys) return this.canvasKey(n, name);
    const a = n?.actions?.find((x) => x.key === name) ?? s.actions?.find((x) => x.key === name);
    if (a) await this.run(a, n);
  }

  private async canvasKey(n: Node, key: string): Promise<void> {
    this.sh.send({ t: "action", screen_id: this.screen.id, node: n.id, action: "key", value: key, fields: this.fields() });
    await this.settle();
  }

  /** type presses each character's key. */
  async type(text: string): Promise<void> {
    for (const c of text) await this.key1(c);
  }

  /** fill sets the focused input's text (past the input method). */
  async fill(text: string): Promise<void> {
    const n = this.focused();
    if (n?.kind !== "input") throw new Error(`no input has the focus:\n${this.dump()}`);
    this.top.inputs[n.id!] = text;
  }

  /** back is the Back key: an open menu closes, else the top page does (the app hears popped); on the first page the app leaves the screen. */
  async back(): Promise<void> {
    if (this.open) {
      this.open = undefined;
      return;
    }
    if (this.sh.stack.length > 1) {
      this.sh.send({ t: "popped", screen_id: this.sh.stack.pop()!.screen.id });
      this.sh.viewTell();
    } else {
      this.sh.front = false;
      this.sh.send({ t: "lifecycle", state: "background" });
    }
    await this.settle();
  }

  /** event sends a system event (22-developer-api.md §5), with text the line for the user some carry (why call.ended). */
  async event(name: string, value = "", text = ""): Promise<void> {
    this.sh.send(text ? { t: "event", event: name, value, text } : { t: "event", event: name, value });
    await this.settle();
  }

  /** notif is the user's choice on one of the app's notifications. */
  async notif(id: string, action: string, text = ""): Promise<void> {
    this.sh.send({ t: "notif_action", value: id, action, text });
    await this.settle();
  }

  /** background: the app leaves the screen; it returns what the app saved. */
  async background(): Promise<unknown> {
    this.sh.front = false;
    this.sh.send({ t: "lifecycle", state: "background" });
    await this.settle();
    return this.sh.saved;
  }

  async foreground(): Promise<void> {
    this.sh.front = true;
    this.sh.send({ t: "lifecycle", state: "foreground" });
    this.sh.viewTell();
    await this.settle();
  }

  /** resync: a new Shell takes over; the app sends its pages again. */
  async resync(): Promise<void> {
    this.open = undefined;
    this.sh.stack.length = 0;
    this.sh.send({ t: "resync" });
    await this.settle();
  }

  /** kill ends the process at once, as the kernel does when memory is short: the app is not told. */
  kill(): void {
    this.sh.end();
  }

  /**
   * stop ends the process as the system's low-memory cleanup does: the event
   * "stopping" first, then the end; it returns what the app saved.
   */
  async stop(): Promise<unknown> {
    this.sh.send({ t: "event", event: "stopping", value: "" });
    await this.settle();
    this.sh.end();
    return this.sh.saved;
  }

  /** relaunch starts a new process as after a tombstone: the saved state, the same storage and database. */
  async relaunch(o: LaunchOptions = {}): Promise<App> {
    this.sh.end();
    return start({ ...this.sh.o, restored: this.sh.saved, storage: { ...this.sh.store }, ...o }, this.sh.dbFile);
  }

  /** settle waits until the app has answered: its handlers, promises, the capabilities and the database work it awaits. */
  async settle(): Promise<void> {
    let quiet = 0;
    for (let i = 0; i < 1000 && quiet < 3; i++) {
      const before = this.sh.activity;
      if (this.sh.db?.busy()) {
        await this.sh.db.settled();
        quiet = 0;
        continue;
      }
      await new Promise<void>((r) => need().immediate(r));
      quiet = this.sh.activity === before ? quiet + 1 : 0;
    }
  }
}

/** launch starts the app (the build of main.js kario test made) under a fake Shell, in the foreground. */
export async function launch(o: LaunchOptions = {}): Promise<App> {
  return start(o);
}

async function start(o: LaunchOptions, dbFile?: string): Promise<App> {
  const h = need();
  // The process's count, not this module's (each test file has its own
  // copy): main.js?kario=<id> runs the app only the first time it is imported.
  const id = String(h.shells.size + 1);
  const sh = new FakeShell(id, o, dbFile);
  h.shells.set(id, sh);
  await import(`${h.appURL}?kario=${id}`);
  if (!sh.hello) throw new Error("the app sent no hello");
  sh.send({ t: "start", value: o.arg ?? "", data: o.restored });
  sh.send({ t: "lifecycle", state: "foreground" });
  const app = new App(sh);
  await app.settle();
  return app;
}

/** expectEqual fails unless the two are the same JSON. */
export function expectEqual(got: unknown, want: unknown, what = "value"): void {
  const g = JSON.stringify(got);
  const w = JSON.stringify(want);
  if (g !== w) throw new Error(`${what}: got ${g}, want ${w}`);
}
