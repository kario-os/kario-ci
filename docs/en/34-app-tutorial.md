> English translation of [the Chinese original](../34-app-tutorial.md). The Chinese text is authoritative; keep both in sync.

# Tutorial: an app with KarioUI

> A notes app step by step: a list, an input, a second page, actions and confirmation, storage and the tombstone, the clipboard capability, push, background jobs, translations, tests, debugging, packaging and publishing. The finished app is `examples/karioui-notes`: each step adds its code to your own project until it is that app, and after each step your app passes the sample's tests of what it has so far (`kario test`); push and background jobs also have a selftest case on the developer machine (§7.1, §7.2).
> Status: KarioUI, `kario run`, `kario preview`, `kario test`, `kario publish` and the Kario Studio extension work on the developer machine ([29](29-app-development.md) §5.2), and these tools run only there; KarioUI apps (the calculator, the tutorial's sample) pass the selftest on QEMU and on a OnePlus 6T (the 6T: the whole selftest of 2026-11-26, [39](39-oneplus-6t.md) §16.10); on 2026-11-29 the tutorial's sample was also installed on the 6T from kario.cloud's store and uninstalled (its bytecode compiled on the phone in 71 ms). How to design the interface and what the store reviews: [33](33-app-guidelines.md); capabilities and the protocol: [22](22-developer-api.md). To get something running first (apps in C++ or Go and native modules too): [35](35-quickstart.md). Since 2026-12-18 this tutorial runs as written in CI (`cmd/kario`'s `TestTutorial`, in the `tutorials` job): each step's code goes into a project from `kario new` as the step says and must build and pass the sample's tests of that step, at the end the project's `src/main.ts` must be the sample's, and §11 publishes it to a store on the machine; the commands that need a terminal or a debugger (`kario run` without `-preview`, `-inspect`) and the real store are not run.

## 0. What you need

| What | Where from |
|--------|--------|
| The `kario` command line and the developer machine's Shell | `make install-kario` in the Kario source tree: `make build` (`build/bin/kario`, `build/usr/bin/phone-shell`, `kario-jsrt`), `make paint`, then a link from `~/.local/bin/kario` to `build/bin/kario` ([35](35-quickstart.md) §0) |
| Node.js 22.15 or newer | For `kario run` (running and debugging under Node), `kario test` and `kario preview`; not for `kario build` and `kario package`. CI tests on Node 22 and 24 |
| The pixel UI preview (optional) | phone-paint (`make paint`, included in `make install-kario`) |
| An editor (optional) | VS Code or Cursor with Kario Studio (`ide/vscode`, §10) |

## 1. A new project

```bash
kario new notes
```

The commands of this tutorial run in the directory above `notes`, and files are named from there (`notes/src/main.ts`). The project:

| File | What it is |
|------|--------|
| `manifest.json` | The app's ID, name, `"runtime": "js"`, permissions ([22](22-developer-api.md) §1) |
| `src/main.ts` | The entry point: pages written with KarioUI |
| `src/locale/<language>.json` | The catalogs: English source to translation |
| `src/previews.ts` | Previews: pages with sample state, which `kario preview` draws without running the app (§3); `kario build` leaves it out |
| `test/main.test.ts` | Tests, run by `kario test` |
| `tsconfig.json`, `types/` | Types for the editor: `kario` (the system's interfaces), `@kario/ui` (KarioUI), `@kario/test` (the test library); `kario build` uses its own copy, no npm packages to install |

## 2. The first page: state and components

In KarioUI a page is a function that returns the page's view: a title, nodes (`Text`, `Item`, `Input`…), actions. When the state the function reads (`state`) changes, the page is drawn again, and only the pages that changed are sent to the system.

`notes/src/main.ts`, in place of the template's counter:

```ts
import { Input, Item, List, Text, act, app, page, state, tr } from "@kario/ui";

interface Note {
  text: string;
  at: number;
}

export const notes = state<Note[]>([], { store: "notes" });
const status = state("", { save: "status" });

// say shows a line for three seconds.
function say(text: string): void {
  status.set(text);
  setTimeout(() => {
    if (status.value === text) status.set("");
  }, 3000);
}

function changeNotes(change: (list: Note[]) => Note[]): void {
  notes.update(change);
}

function noteItem(n: Note) {
  return Item(n.text, { id: `n${n.at}` });
}

export const Main = page("main", () => ({
  title: tr("Notes"),
  focus: "new",
  body: [
    Input("new", {
      placeholder: tr("Write a note"),
      clear: true,
      onSubmit: (text) => {
        const t = text.trim();
        if (!t) return;
        changeNotes((list) => [...list, { text: t, at: Date.now() }]);
        say(tr("Added “%s”", t));
      },
    }),
    status.value && Text(status.value, { style: "accent" }),
    List(notes.value, noteItem).reverse(),
    Text(notes.value.length ? tr("%d notes", notes.value.length) : tr("No notes yet"), { style: "dim" }),
  ],
  right: act("clear", tr("Clear all"), () => changeNotes(() => []), { group: "danger", confirm: tr("Delete all notes?") }),
}));

app(Main);
```

- Nodes only say content and actions: focus, menus, soft keys, Back, the input method and layout are the system's. Give actionable nodes a stable `id`; the focus goes by it.
- `act(id, label, what)` is an action whose `id` stays the same and whose label the menu shows; `right` is the right soft key's (§5).
- `state(initial, { store })` is kept in the app's storage and outlives the process; `{ save }` goes to the tombstone (§6). A body takes `false` and `""` too: `status.value && Text(…)` is a line only while there is something to say.
- `List` puts every note on the page. A page holds at most 1000 nodes, so a list of thousands (contacts, a chat's history) puts only a part of itself on the page with `ListWindow`, which moves it as the screen nears its end and has a line before and after it saying how many entries are there ([22](22-developer-api.md) §9.6).
- `export`: the previews (§3) read `Main` and `notes`.

The template's `notes/test/main.test.ts` tests the counter, which is gone: delete it (§9 gives the notes' tests); §3 replaces its `src/previews.ts`.

```bash
rm notes/test/main.test.ts
```

From here on each step adds to `notes/src/main.ts`: a function, constant, page or `interface` replaces the one of the same name, a new one goes anywhere above `app(…)`, and the names in the step's `import` line join the file's.

## 3. Running it

```bash
kario run notes                               # the developer machine's Shell, the text UI in the terminal
kario run -preview 127.0.0.1:8790 notes       # the pixel UI (phone-paint) in a browser; the page's keyboard is the phone's keys
kario run -preview 127.0.0.1:8790 -watch notes   # builds again on save; the app comes back on its pages, its state kept
kario run -inspect 127.0.0.1:9229 -brk notes  # waits for a debugger first: Chrome's chrome://inspect or VS Code
kario run -engine jsrt notes                  # the device's engine, kario-jsrt, instead
kario run -sku qemu-t9-1g notes               # as a SKU: its screen, keyboard, memory tier (kario skus lists them all)
kario run -preview 127.0.0.1:8790 -profile out/trace.json notes   # records the performance timeline, written when it stops
kario run -preview 127.0.0.1:8790 hello-cpp   # an app in C, C++ or Go: exec in the manifest, the program built beside it (35 §3)
```

`kario run` builds first (with a source map), then starts `phone-shell --dev-app`: the app comes after the system's apps (in place of one with the same ID) and opens at start. Under Node the Shell starts it outside the sandbox, so a debugger can reach it; this is for the developer machine only, the device's Shell refuses it ([29](29-app-development.md) §5.2). The app's log (`console.log`) is in the Shell's run directory (on the developer machine `~/.local/state/phone-sim/run/<app ID>.log`, or `DIR/run/<app ID>.log` with `kario run -sim-dir DIR`), and in the debug console while a debugger is attached. With `-watch`, saving a change restarts the app the way the system ends and reopens it (§6): the state handed to the tombstone and the text in inputs are kept; a change to `manifest.json` needs `kario run` again.

**The model**: `-device` picks only the form factor (`bar-t9`, `bar-qwerty`, `communicator`); `-sku` picks a particular phone (`kario skus` lists every one in `sku/`), and the Shell runs with its form factor, keyboard (a full keyboard's Fn layer), memory tier (the web view's memory limit) and region. The board's hardware (lights, modem, NFC, fingerprint) is not simulated on the developer machine.

**Previews without running the app**: as SwiftUI's previews, pages get sample state, `kario preview` evaluates them under Node (the app does not start) and has the developer machine's Shell and phone-paint draw them. Previews go in `src/previews.ts`, and `main.ts` exports the pages and the state they read (§2's `export`).

`notes/src/previews.ts`, in place of the template's counter previews:

```ts
import { preview } from "@kario/ui";
import { Main, notes } from "./main";

preview("empty", Main, { state: () => notes.set([]) });
preview("three", Main, {
  state: () =>
    notes.set([
      { text: "Milk", at: 1 },
      { text: "Bread", at: 2 },
      { text: "Call the dentist at 10", at: 3 },
    ]),
});
```

```bash
kario preview notes                           # without running the app: a picture of each preview on each form factor
```

```
bar-t9: ~/notes/.kario/preview/bar-t9/empty.png (empty, 480x640)
bar-t9: ~/notes/.kario/preview/bar-t9/three.png (three, 480x640)
…
communicator: ~/notes/.kario/preview/communicator/three.png (three, 800x352)
```

The pictures go to `<project>/.kario/preview/<form factor or SKU>/<preview>.png` (a form factor with its own screen has `_` for `:` and `@`: `bar-t9:1080x2180@4.5`'s are in `bar-t9_1080x2180_4.5/`, a name Windows takes too; `kario preview` lists each picture's path); `-device bar-t9,bar-qwerty` and `-sku qemu-t9-1g` pick the models to draw on, `-skin` adds pictures inside the phone body, `-lang` changes the language; the models are drawn at once. A page with parameters: `preview("one", NotePage, { params: { index: 0 }, state: … })`; `largeText: true` draws it as with Large text turned on in Settings. Previews run one after another and state is not reset between them: each sets all the state its page reads. A whole example with several previews drawn on five models is `examples/studio-tour` (§10).

**Performance timeline**: with `-profile FILE` the Shell records the app's CPU and memory (every 250 ms), each page it sends (and the Shell's time handling it), its capability calls (request to answer), the latency from a key to the page update and the ANR probes; when `kario run` stops it writes FILE (Chrome Trace Event JSON): drop it into [ui.perfetto.dev](https://ui.perfetto.dev) or `chrome://tracing`. Under Node, `trace.cpuprofiles/` beside it also holds the JavaScript CPU profile, which VS Code or Chrome DevTools open. On the developer machine only; for the device's speed use `-engine jsrt`, real phones come later.

## 4. A second page: the navigation stack

A page can take parameters; `nav.push(page, params)` opens it, the Back key closes it (the system does; the app only hears `onPop`). The parameters are JSON: when the system ended the app in the background, they bring the page back.

`notes/src/main.ts` gets the note's page, `copy` (the clipboard is a capability: §7) and `noteItem` with an OK action, `onOk`, that opens the page:

```ts
import { Button, call, cancelled, nav } from "@kario/ui";

async function copy(text: string): Promise<void> {
  try {
    await call("clipboard.set", { text });
    say(tr("Copied “%s”", text));
  } catch (err) {
    say(cancelled(err) ? tr("Not copied") : tr("Copy failed: %s", (err as Error).message));
  }
}

const NotePage = page("note", (p: { index: number }) => {
  const n = notes.value[p.index];
  if (!n) return { title: tr("Note"), body: [Text(tr("This note was deleted"), { style: "dim" })] };
  return {
    title: tr("Note"),
    body: [
      Text(n.text, { style: "big" }),
      Text(tr("%d characters", [...n.text].length), { style: "dim" }),
      Button(tr("Copy"), act("copy", tr("Copy"), () => copy(n.text))),
      status.value && Text(status.value, { style: "accent" }),
    ],
  };
});

function noteItem(n: Note, i: number) {
  return Item(n.text, { id: `n${n.at}`, onOk: act("open", tr("Open"), () => nav.push(NotePage, { index: i })) });
}
```

For a page with state of its own, `page`'s function returns the render function: the outer one runs once when the page opens, the inner one on every redraw.

## 5. Actions, soft keys and confirmation

A list item's other actions go into the Options menu, the frequent ones with a shortcut key; delete is marked `danger` with a `confirm`, and the system asks first. The right soft key holds the page's most frequent action (§2's `right`, which also confirms first).

`notes/src/main.ts`: `noteItem` with the Options menu's actions:

```ts
function noteItem(n: Note, i: number) {
  return Item(n.text, {
    id: `n${n.at}`,
    onOk: act("open", tr("Open"), () => nav.push(NotePage, { index: i })),
    actions: [
      act("copy", tr("Copy"), () => copy(n.text), { key: "c" }),
      act("delete", tr("Delete"), () => changeNotes((list) => list.filter((x) => x !== n)), {
        group: "danger",
        confirm: tr("Delete this note?"),
      }),
    ],
  });
}
```

## 6. Storage and the tombstone

| What to keep | How | For how long |
|------------|--------|--------|
| The user's data | `state(initial, { store: "key" })`, or `storage` itself | Outlives the process (in the app's data directory, at most 1 MB) |
| The open pages | The pages and their parameters, handed over by KarioUI | When the system ended the app in the background and the user comes back (the tombstone, [17](17-app-sandbox.md) §5.3) |
| Temporary state of the interface | `state(initial, { save: "key" })` | As above |
| Anything else | `app({ root, save() { … }, onStart(arg, restored) { … } })` | As above, at most 64 KB |

Unsent text in inputs and the focus are restored by the system (as long as the page's ID stays the same).

Storage changes the memory at once and the runtime writes the file in the background, so a save never waits for the disk; a failed write (the disk full) throws nothing, and to know of one await `storage.flush()`: it resolves once what was stored before it is on disk and rejects when the write failed ([22](22-developer-api.md) §9.2). When the disk is full (`storageFull(e)`), do not show the raw error: call `tellStorageFull()` and let the system say it ([22](22-developer-api.md) §4.14). What was not saved stays in memory and the next change writes it all (Calendar's `saveFailed` does the same).

`notes/src/main.ts`: `changeNotes` waits for the write, and `notSaved` says when the disk is full:

```ts
import { storage, storageFull, tellStorageFull } from "@kario/ui";

// changeNotes changes the notes; storage writes them in the background, and
// only its flush knows of a full disk. Not written, they stay in memory and
// the next change writes them all again.
function changeNotes(change: (list: Note[]) => Note[]): void {
  notes.update(change);
  storage.flush().catch(notSaved);
}

// notSaved: for want of space the system says so (its dialog leads to
// Settings › Storage); the app's own words where the system cannot.
function notSaved(err: unknown): void {
  if (!storageFull(err)) return console.warn("notes not saved:", (err as Error).message);
  const own = () => say(tr("The phone's storage is full, so the notes were not saved. They stay here while the app is open; free some space in Settings › My device › Storage."));
  tellStorageFull().then((told) => told.shown || say(told.text), own);
}
```

## 7. Capabilities and permissions

Every capability is `call(name, args)`, returning a Promise; a failure's error is the system's own text, and `cancelled(err)` is true when the user cancelled. §4's `copy`:

```ts
async function copy(text: string): Promise<void> {
  try {
    await call("clipboard.set", { text });
    say(tr("Copied “%s”", text));
  } catch (err) {
    say(cancelled(err) ? tr("Not copied") : tr("Copy failed: %s", (err as Error).message));
  }
}
```

The clipboard needs no permission. For capabilities with a runtime permission (camera, location…) declare the permission in the manifest with its purpose (1–80 characters, shown in the grant dialog):

```json
{ "permissions": ["camera"], "purposes": { "camera": "Scan a code to add a note" } }
```

`kario manifest check notes` checks the manifest by the installer's and the store's rules (`kario build` checks it too, reporting only the first problem) and lists every problem; Kario Studio's "Edit the Manifest" is a form on the same rules (§10).

### 7.1 Push: notes a server sends

Apps do not stay running: one is frozen 10 seconds after it leaves the screen and ended when memory is short. A server that has something for it sends a push through the push gateway ([21](21-push.md)); the system decides whether to show a notification, wake the app briefly or start it in the background, and hands it the data as a `push` event ([22](22-developer-api.md) §5, §6). This is how the notes app receives notes sent from elsewhere:

1. At every start, get a token with `push.register` and give it to your server (a reinstall voids the old token; the gateway answers 410).
2. The server posts to `/v1/push` with `token`, `title`, `body` and `data` ([21](21-push.md) §2): with a title and a body the system shows a notification without waking the app (the manifest must declare `notifications`); with `data` the system hands that to the app.
3. The app gets `push` in `app({ onEvent })`; the value is JSON: `{id, kind, data, sent, notified, collapse_id}`.

`notes/src/main.ts`: a note remembers the push it came in, the token is kept, and the app registers at every start and takes `push` events (`app({ … })` in place of `app(Main)`):

```ts
import type { PushEvent } from "kario";

interface Note {
  text: string;
  at: number;
  /** The push it came in, so that a push delivered twice adds it once. */
  push?: string;
}

const token = state("");

async function register(): Promise<void> {
  try {
    token.set((await call("push.register")).token);
  } catch (err) {
    console.warn("push.register:", (err as Error).message);
  }
}

// received adds the note a push's data carries ({"note": "..."}); the
// system may have thawed the app or started it in the background for it.
function received(p: PushEvent): void {
  let text: unknown;
  try {
    text = JSON.parse(p.data ?? "").note;
  } catch {
    return;
  }
  if (typeof text !== "string" || !text.trim() || notes.value.some((n) => n.push === p.id)) return;
  const t = text.trim();
  changeNotes((list) => [...list, { text: t, at: Date.now(), push: p.id }]);
  if (!p.notified) say(tr("Received “%s”", t));
}

app({
  root: Main,
  onStart: () => void register(),
  onEvent(name, value) {
    if (name === "push") received(JSON.parse(value) as PushEvent);
  },
});
```

- Be quick: a frozen app is woken for about 3 seconds, one not running is started in the background (its lifecycle is `background`, with no page in front of the user), and it is frozen again when done; an app gets at most 20 wakes an hour, data past that waits until it comes to the foreground. So store what arrives in a `state(…, { store })` at once rather than waiting for the user.
- The same push may arrive twice (the system acknowledges it to the gateway only after handing it over): drop duplicates by `id`.
- `notified` true means the system already showed the push's notification, so the app should not announce it again; while the app is in the foreground the system shows none, `notified` is false and the app says so itself (here a line "Received “…”").
- Encrypt sensitive data end to end: `push.key` gives the public key for the server, the server seals with `push.Seal`, the app opens what arrives with `push.open` ([22](22-developer-api.md) §4.2, [21](21-push.md) §4.1); the sample does not encrypt.
- The token goes to the app's own server with `fetch` ([22](22-developer-api.md) §9.4): the manifest needs `net`, and the privacy label declares `identifiers` (the token identifies this app on this device); URLs are `https://` only, with `http://` on the device's own loopback for development. The sample takes the server's address on its "Push and reminders" page (the Options menu, `p`; `keyboard: "url"`, so the input method starts in English) and on OK POSTs to `<address>/register`.

`notes/src/main.ts`: the address in storage, `sendToken`, the "Push and reminders" page, and `Main` with the Options menu's entry that opens it:

```ts
import { appId, fetch } from "@kario/ui";

const server = state("", { store: "server" });

// sendToken tells the app's own server where to push: a POST of the token
// to <server>/register (the manifest asks for "net").
async function sendToken(): Promise<void> {
  const base = server.value.trim().replace(/\/+$/, "");
  if (!base) return;
  if (!token.value) {
    say(tr("Not registered for push yet"));
    return;
  }
  try {
    const res = await fetch(base + "/register", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ app: appId, token: token.value }),
    });
    say(res.ok ? tr("Sent the token to %s", base) : tr("The server answered %d", res.status));
  } catch (err) {
    say(tr("Not sent: %s", (err as Error).message));
  }
}

const PushPage = page("push", () => ({
  title: tr("Push and reminders"),
  body: [
    Item(tr("Push token"), {
      id: "token",
      subtitle: token.value || tr("Not registered"),
      actions: token.value ? [act("copy", tr("Copy"), () => copy(token.value), { key: "c" })] : [],
    }),
    Input("server", { placeholder: tr("Your server (https://…), OK sends the token"), keyboard: "url", value: server, onSubmit: () => void sendToken() }),
    status.value && Text(status.value, { style: "accent" }),
  ],
}));

export const Main = page("main", () => ({
  title: tr("Notes"),
  focus: "new",
  body: [
    Input("new", {
      placeholder: tr("Write a note"),
      clear: true,
      onSubmit: (text) => {
        const t = text.trim();
        if (!t) return;
        changeNotes((list) => [...list, { text: t, at: Date.now() }]);
        say(tr("Added “%s”", t));
      },
    }),
    status.value && Text(status.value, { style: "accent" }),
    List(notes.value, noteItem).reverse(),
    Text(notes.value.length ? tr("%d notes", notes.value.length) : tr("No notes yet"), { style: "dim" }),
  ],
  actions: [act("push", tr("Push and reminders"), () => nav.push(PushPage, undefined), { key: "p" })],
  right: act("clear", tr("Clear all"), () => changeNotes(() => []), { group: "danger", confirm: tr("Delete all notes?") }),
}));
```

Every failure (no connection, a timeout, a bad certificate) rejects with a `TypeError` whose message starts with `fetch: `; a 4xx or 5xx from the server is no failure, look at `res.ok`. A bad certificate's error also has `code` `"certificate"` and a `reason` (`untrusted`, `expired`, `not_yet_valid`, `name`, `other`; from platform level 2, [22](22-developer-api.md) §9.4), for telling the user which: `not_yet_valid` most likely means the phone's clock is behind. `kario test` does not reach the network: `launch({ fetch: () => ({ status: 200 }) })` gives the answer and `app.fetches` shows what the app sent (the token case of `test/notes.test.ts`).

`notes/manifest.json`: notifications, the network and the privacy label (§11); the rest of the file stays as it is:

```json
{ "permissions": ["notifications", "net"], "privacy": { "collects": [{ "data": "identifiers", "use": ["app"] }] } }
```

Try it on the developer machine: in `kario test`, `app.event("push", JSON.stringify({ id, data, sent, notified }))` plays the system (the push cases of `test/notes.test.ts`); in the Shell's selftest scripts, `push <app> <title> | <body> | <data>` plays the server, through the real gateway and phone-pushd ([22](22-developer-api.md) §10). The selftest case "教程的示例（KarioUI 便签）" (the tutorial's sample) installs the app from the store, pushes a note while it is frozen, and sees the system's notification, the app woken and the note there once it is opened:

```bash
make selftest ONLY='教程的示例'
```

### 7.2 Background jobs: a daily reminder

For something to do regularly (syncing, cleaning up, reminding), use a background job: `job.schedule` registers `{id, every_min, charging?}`, and when it is due the system wakes the app or starts it in the background with a `job` event whose value is the job's `id` ([22](22-developer-api.md) §4.7). The interval is 15 minutes at least; each run has a window (from when it is due, half a period, at most 30 minutes), the system runs the jobs whose windows are open in one wake, and they share the hourly wake budget with push; `charging: true` jobs run only on external power, for heavy work. Registering the same `id` again replaces the job, and it survives a restart; `job.cancel` cancels it. The notes app's "Daily reminder" registers a daily job when it is turned on and posts one notification when it runs.

`notes/src/main.ts`: the switch in storage, the job's `id` and interval, turning it on and off, and the job's work:

```ts
import { notify } from "@kario/ui";

const reminder = state(false, { store: "reminder" });

// The background job's id: scheduling it again replaces it, and the "job"
// event carries it.
const DIGEST = "digest";
const DAY_MIN = 24 * 60;

// setReminder shows the switch at once and puts it back if the system
// refuses.
async function setReminder(on: boolean): Promise<void> {
  reminder.set(on);
  try {
    if (on) await call("job.schedule", { id: DIGEST, every_min: DAY_MIN });
    else await call("job.cancel", { id: DIGEST });
  } catch (err) {
    reminder.set(!on);
    say(tr("Reminder not changed: %s", (err as Error).message));
  }
}

// digest is the background job's work: the app has a few seconds before it
// is frozen again, enough for one notification.
function digest(): void {
  const last = notes.value.at(-1);
  if (!reminder.value || !last) return;
  notify({ id: DIGEST, title: tr("%d notes", notes.value.length), body: last.text });
}
```

`notes/src/main.ts`: the switch on the "Push and reminders" page, and the `job` event (`PushPage` and `app({ … })` in place of §7.1's):

```ts
const PushPage = page("push", () => ({
  title: tr("Push and reminders"),
  body: [
    Item(tr("Daily reminder"), {
      id: "reminder",
      role: "switch",
      checked: reminder.value,
      onOk: act("reminder", tr("Switch"), () => setReminder(!reminder.value)),
    }),
    Item(tr("Push token"), {
      id: "token",
      subtitle: token.value || tr("Not registered"),
      actions: token.value ? [act("copy", tr("Copy"), () => copy(token.value), { key: "c" })] : [],
    }),
    Input("server", { placeholder: tr("Your server (https://…), OK sends the token"), keyboard: "url", value: server, onSubmit: () => void sendToken() }),
    status.value && Text(status.value, { style: "accent" }),
  ],
}));

app({
  root: Main,
  onStart: () => void register(),
  onEvent(name, value) {
    if (name === "push") received(JSON.parse(value) as PushEvent);
    else if (name === "job" && value === DIGEST) digest();
  },
});
```

- A job has a few seconds (as a push's wake does): do one small thing and store the result; there is no location in the background (it is for the foreground only).
- Keep the switch in storage (`state(false, { store: "reminder" })`) so that it matches the job the system holds: turning it off calls `job.cancel`, and the event checks the switch first. The switch changes at once, without waiting for the system's answer; when the system refuses (an interval too short, no `id`), the error is the system's text and the switch goes back to what it was.
- The row is a switch like Settings' (`role: "switch"`, `checked` while on, OK's action "Switch"; [22](22-developer-api.md) §3): the system draws it on or off at the row's end (`[ ●]` or `[● ]` on the text screen), so the row writes no "On" or "Off" of its own, and the screen reader says "Daily reminder, switch, off", then "on" after OK (§7.1's selftest case listens with the reader on; **not tried on a phone**). `@kario/test`'s page text has no switch in it, so a test checks the row's `role` and `checked` (`app.find("reminder")`, `reminderOn` in `test/notes.test.ts`).
- Notifications need `notifications` in the manifest; a notification with the same `id` replaces the earlier one, so there is one a day.
- Sync regularly with background jobs, receive messages through push, and do not stay alive with the `voip` background mode ([33](33-app-guidelines.md) §1.3, §2.2).

Tests: in `kario test`, `app.event("job", "digest")` plays the job falling due, and `app.notifications` holds what the app posted:

```ts
await app.choose("Push and reminders");
await app.key("enter");
expectEqual(app.calls.at(-1), { cap: "job.schedule", args: { id: "digest", every_min: 1440 } }, "the call");
await app.background();
await app.event("job", "digest");
expectEqual(app.notifications, [{ id: "digest", title: "1 notes", body: "Milk" }], "the notifications");
```

The selftest case above then moves the Shell's clock a day ahead (`timeshift 88200`): the job ran once in the background (`job com.example.kariouinotes digest runs 1`) and the system showed the app's "1 notes" notification (in Chinese, as the selftest runs); finally it turns the reminder off (`job.cancel`) and uninstalls the app through the store.

### 7.3 Paid apps and in-app purchases: the gems sample

The notes app is free. To sell the app itself, write `"paid": true` in the manifest; to sell things inside the app, declare the `purchase` permission ([22](22-developer-api.md) §4.13). Prices are not in the package: once it is with the store you set them with `kario products set com.example.gems products.toml` (the file is TOML or JSON, prices in fen, the item with `kind = "app"` is the app's price and the rest are in-app products, written as [22](22-developer-api.md) §4.13 shows; the store reviews them first and says what breaks its rules ([33](33-app-guidelines.md) §2.4); `kario products list -toml com.example.gems` writes the store's list as it is; a paid app without a price is not listed). The user buys the app in the store, and before installing and before every launch the system checks that this Kario account bought it; the app itself does nothing about it. The sample `examples/gems` sells a consumable 「100 宝石」 (100 gems) and a kept 「金色主题」 (gold theme):

```json
{ "id": "com.example.gems", "name": "宝石示例", "runtime": "js", "paid": true, "permissions": ["purchase"] }
```

```ts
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
    console.log(`gems: store update not taken: ${message(err)}`);
  }
  update(screen());
}

on("event", (name, value) => {
  if (name === "store.update") void storeUpdate(value);
});
```

- `store.products` lists the products and prices (`price_text` is like 「¥1.00」, to show as it is); `store.buy` shows the system's purchase and payment pages, which the app can neither draw nor change: on them the user sees what is bought, the price and the account, enters the payment PIN and pays by scanning a code with another phone. When the user cancels it is `cancelled`, which needs no message.
- For a consumable, first store what was delivered (by transaction ID, so one purchase counts once), then `store.finish`; one not confirmed within 3 days is refunded by the store automatically. Kept products and subscriptions need no confirming. One the full storage could not take is not finished: `notKept` has the system say the storage is full, the store keeps the purchase, and once there is room Restore purchases stores it again and finishes it (`deliver` writes before every finish).
- When the user leaves the payment page with Back without paying, `store.buy` answers `{status: "pending", order, product, kind, quantity, ref}`: no receipt, nothing to deliver and no `store.finish`; the sample says 「还没付款：付款后会送到这里」 (Not paid yet: it comes here once paid). The order stays in the store until it is paid or expires (the simulated payment code after 15 minutes). When the user pays later (in the payment provider's own app, say), the system hands the purchase to the app as a `store.update` event whose value is the purchase as JSON, the same as `store.buy` answers once paid, receipt included: at once if the app runs, else when it next starts. Until the app calls `store.finish` on it, it comes again at every start, so a purchase received as `store.update` is confirmed whatever its kind, a kept product too (`paidLater` above); the same purchase coming again is delivered once by its transaction ID ([22](22-developer-api.md) §4.13).
- On a child's phone in minor mode a purchase first asks a parent ([19](19-core-apps.md) §1.2 "Ask to buy"): the `pending` that `store.buy` answers has `reason: "parent"`, and the sample says 「已请家长同意：同意并付款后会送到这里」 (A parent was asked: it comes here once approved and paid). Approved and paid, the result comes as `store.update` as in the previous point; declined by a parent, or unanswered for 72 hours, the `store.update` has `status` `declined` or `expired` and no `transaction`: deliver nothing, tell the user it was not bought, and finish it with `store.finish` `{transaction: <order>}` (the start of `storeUpdate` above).
- "Restore purchases" is `store.purchases`: after a new phone or a reinstall, kept products, subscriptions in force and consumables not yet confirmed are all in it.
- An app with a server should not trust the phone's answer: give `p.receipt` (the store's signed receipt) to your server, which checks it with the Go `licence` package and the store's root public key, or asks the store with `GET /v1/iap/transactions/<transaction>`, before delivering ([22](22-developer-api.md) §4.13). Payment is simulated today, and receipts say `environment` `sandbox`.
- Users can ask for refunds in the store's 「已购项目」 (Purchases) (apps and kept products within 48 hours are refunded automatically): a refunded app no longer opens, and a refunded kept product is gone from the next `store.purchases`.

Tests: in `kario test`, answer these capabilities with `capabilities`, for example `"store.buy": () => ({ product: "gems_100", kind: "consumable", quantity: 1, transaction: "t1", … })`, then assert the screen and the `store.finish` in `app.calls`; for one not paid, have `store.buy` answer `status: "pending"`, then send the paid purchase with `app.event("store.update", JSON.stringify(purchase))` and assert the gems arrive once and the transaction is finished (`examples/gems/test/gems.test.ts`). The selftest case 「付费应用和应用内购买」 ([13](13-prototype.md)) goes through it on the simulated store backend: publishing, pricing, buying in the store, buying gems and the theme in the app, restoring, paying after leaving the payment page (`store.update`), refunding (passes on the developer machine, **not tried on a phone**).

## 8. Translations

Interface text is written as English source in `tr()`, translations in `src/locale/<language>.json` (Simplified Chinese is required; what Traditional Chinese and Spanish lack falls back); translate whole sentences, with the same `%s` and `%d` in the same order in every language.

```json
{
  "%d notes": "%d 条便签",
  "Added “%s”": "已添加「%s」",
  "Notes": "便签"
}
```

In the Kario source tree, `python3 scripts/i18n-check.py` checks that every `tr("…")` has Simplified Chinese and every translation is still used.

The sample's catalogs have every text of the steps above in Simplified and Traditional Chinese and Spanish; copy them over the template's (the source tree is at `~/code/kario-os/kario`, as in [35](35-quickstart.md) §0):

```bash
cp ~/code/kario-os/kario/examples/karioui-notes/src/locale/*.json notes/src/locale/
```

## 9. Tests: kario test

`kario test` builds the app and runs `test/*.test.ts` in Node against a fake Shell: the app sends and receives over the protocol as on the phone (the Node version of the same `kario` module), and the test plays the user pressing keys and reading the screen. One of the sample's cases (`examples/karioui-notes/test/notes.test.ts` has them all):

```ts
import { expectEqual, launch, test } from "@kario/test";

test("OK opens a note; the clipboard is a capability; Back returns", async () => {
  const app = await launch({ capabilities: { "clipboard.set": () => ({}) } });
  await app.type("Milk");
  await app.key("enter");
  await app.key("down");
  await app.key("enter");
  app.at("note");
  app.expect("4 characters");
  await app.key("enter");
  app.expect("Copied “Milk”");
  expectEqual(app.calls.at(-1), { cap: "clipboard.set", args: { text: "Milk" } }, "the last call");
  await app.key("esc");
  app.at("main");
});
```

```bash
cp ~/code/kario-os/kario/examples/karioui-notes/test/notes.test.ts notes/test/   # the sample's cases, for your app
kario test notes                 # all of them
kario test -run tombstone notes  # those whose name matches
kario test -lang es notes        # every launch without a lang of its own in Spanish
kario test -inspect notes        # waits for a debugger
```

A case that reads the screen expects one language: the sample's are in English, so under `-lang es` they fail; one for another language says so itself, as the sample's "Spanish" case does with `launch({ lang: "es" })`.

Cases may be split over several files in `test/`: each file runs in its own Node process, several files at once, reported in their names' order. Every `launch` in a file is a new app with a new fake Shell; nothing reaches it from another file, neither the apps it launched, the globals it set, nor its failing cases; when a file's cases are done, the apps it launched end. Under `-inspect` one process runs every file, one after another, so that the debugger attaches once.

| `@kario/test` | What it does |
|---------------|--------|
| `test(name, fn)` | One case (node:test) |
| `phoneZone(zone)` | The phone's time zone (an IANA name such as `Asia/Shanghai`): from there on the file's code and its cases see `Date`'s local time in it, and an app starts in it (as the Shell starts apps, [22](22-developer-api.md) §2); each case starts in its own file's zone; without it, UTC, whatever the developer machine's zone |
| `phoneTime(ms)` | The phone's clock (milliseconds since 1970, as `Date.now()` gives): from there on the file's code and its cases see `Date.now()` and `new Date()` run on from that instant, and so does an app it starts; each case starts on its own file's clock; without it, the developer machine's clock. A file that computes "today" as it loads and compares it in its cases with dates the app computes sets it to noon today, so that no case straddles midnight |
| `launch({ lang, platform, arg, restored, storage, capabilities, diskFull })` | Starts the app under the fake Shell; `capabilities` answers capabilities by name, throwing fails them (a message of `cancelled` is the user cancelling); `platform` is the system's platform level (the SDK's by default), every capability of a higher level answered `unknown capability "…"`, to test what the app does on an older system ([22](22-developer-api.md) §2.3); `diskFull` (or `app.diskFull` set while it runs) makes `storage`'s writes fail as on a full disk, to test the app's way to `storage.full` ([22](22-developer-api.md) §4.14) |
| `app.key(key)`, `app.type(text)`, `app.fill(text)` | Keys: `enter`, `long-ok` (OK held), `esc`, `f2` (the right soft key), the arrows, `backspace`, one character (typed into an input, else a shortcut) |
| `app.press(id or text, action?)`, `app.focusOn(…)`, `app.menu()`, `app.choose(label)`, `app.shownMenu` | OK on a node; move the focus (a page with `onFocus` hears where it is: await it for the app's answer); what the Options menu has (the open menu's entries while one is open); pick an entry (confirming); the menu OK opened on a row without a primary action (a choice row's values, else the Options menu), which takes the keys until it closes, as on the Shell |
| `app.expect(text)`, `app.expectGone(…)`, `app.at(screen ID)`, `app.wait(text, ms)` | Assert on the screen; wait for a timer or a capability's answer |
| `app.screen`, `app.stack`, `app.focus`, `app.text()`, `app.toasts`, `app.notifications`, `app.withdrawnCalls` (the `id`s of the calls it withdrew, [22](22-developer-api.md) §3), `app.calls`, `app.confirmed`, `app.storage`, `app.log` | What the app sent; `app.appId` is the manifest's ID (the one the app's `appId` reads), so a case copied into another project still holds |
| `app.back()`, `app.background()`, `app.kill()`, `app.stop()`, `app.relaunch()`, `app.resync()`, `app.event(name, value, text)` | Back; leave the foreground (returns the state handed over); end it at once without telling it, as the kernel does; end it after the `stopping` event, as the low-memory cleanup does (returns the state handed over, [22](22-developer-api.md) §5); restart after a tombstone; a new Shell takes over; a system event (`text`, which may be left out, is the line for the user some events carry, such as `call.ended`'s reason) |

The fake Shell's focus and keys simplify the real Shell's ([22](22-developer-api.md) §3): what holds on a phone is decided by the Shell's selftest ([22](22-developer-api.md) §10). The system app Calculator (`apps/calc`) has both: `kario test` cases, and its selftest in `shell/selftest.script`.

## 10. In VS Code / Cursor

Build `kario-studio-0.1.0.vsix` with `npm ci` and `npm run vsix` in `ide/vscode`, then `code --install-extension …` or `cursor --install-extension …` (in a Cursor remote session over SSH, `cursor` in Cursor's terminal installs it on the remote machine; or "Install from VSIX…" in the Extensions view). After `make install-kario` the setting `kario.cli` can stay the default `kario`; otherwise point it at `build/bin/kario` ([35](35-quickstart.md) §2):

| Command (`Kario: …`) | What it does |
|--------------------|--------|
| New App | `kario new`, then opens the folder |
| Build | Builds; errors go to the Problems view |
| Run in the Terminal / Run in the Preview Panel | The text UI in a terminal; the pixel UI in a panel beside the editor, whose keyboard is the phone's keys, reloaded on save (setting `kario.reloadOnSave`) |
| Debug (Node.js) | The preview panel plus debugging: VS Code's Node.js debugger attaches to the app, breakpoints in `src/*.ts` |
| Debug on the Phone (Developer Mode) | On a phone in developer mode over a trusted cable: builds, installs and restarts the app under kario-jsrt's debugger, breakpoints again in `src/*.ts` (the debug type `kario`, [29](29-app-development.md) §5.5) |
| Run Tests | `kario test` |
| Choose the Device | Pick a SKU (`kario skus`) or only a form factor, shown in the status bar; runs and previews use it |
| Edit the Manifest | A form over `manifest.json`: permissions and purposes, the privacy label, name, version and the like; each change is written to the file, and `kario manifest check -json`'s problems show beside the fields |
| Preview the Views / … on Every Form Factor | `kario preview`: the pages in `src/previews.ts` drawn without running the app, shown in a panel, drawn again on save; the settings `kario.previewDevices` and `kario.previewSkus` name the models the every-form-factor one draws on (the three form factors by default) |
| Run with the Performance Timeline | The preview panel with `-profile`; when it stops, open Perfetto, the timeline file or the CPU profile |
| Package / Publish to the Store | Sign and package; hand it to the store's review |
| Add a Debug Configuration | Adds configurations to `.vscode/launch.json` and `tasks.json`, for F5 from then on |

The example that goes through these commands is `examples/studio-tour` (a reading log): open that folder and follow its [README](../../examples/studio-tour/README.en.md) to preview the views on five models, see them redrawn after a change, run in the preview panel and load again on save, stop at a breakpoint with F5, run the tests and package; the timings measured and the limits are there too.

## 11. Packaging and publishing

A store runs on the developer machine too (`phone-storesrv`, which `make build` builds): with it you go through what a developer does with the real one, from a key of your own to the app in the catalog. You register with your key, the store's staff verify you (here you play them, with the staff token the store wrote at its first start), and registering again gets the store's certificate for your key; then the package you sign is published, the staff pass its review, and the catalog phones read lists it:

```bash
K=~/code/kario-os/kario/build/bin
mkdir -p ~/kario-store
$K/phone-storesrv -listen 127.0.0.1:8793 -data ~/kario-store -admin-token-file ~/kario-store/staff.token -addr-file ~/kario-store/url &
while [ ! -s ~/kario-store/url ]; do sleep 0.2; done   # until it serves
STORE=$(cat ~/kario-store/url)
$K/phone-pkg keygen -key dev.key
$K/phone-pkg register -store $STORE -key dev.key -name "Example Developer" -kind company -number 91110108MA01ABCD2H -cert dev.cert
curl -s -X POST -H "Authorization: Bearer $(cat ~/kario-store/staff.token)" "$STORE/v1/admin/developers/Example%20Developer" > /dev/null   # the staff verify you
$K/phone-pkg register -store $STORE -key dev.key -name "Example Developer" -kind company -number 91110108MA01ABCD2H -cert dev.cert
kario package -key dev.key -cert dev.cert -o notes.phoneapp notes
kario publish -store $STORE notes.phoneapp
curl -s -X POST -H "Authorization: Bearer $(cat ~/kario-store/staff.token)" -d '{}' "$STORE/v1/admin/reviews/com.example.notes/0.1"   # the staff pass the review
curl -s "$STORE/v1/catalog" | grep -o '"id":"com.example.notes"'
kill $!   # the store stops
```

```
registered Example Developer: pending  (run register again once the store has verified you)
verified; certificate from store store in dev.cert
notes.phoneapp: 27136 bytes
notes.phonesym: the symbol file (keep it; kario publish uploads it to the store, never to phones)
com.example.notes 0.1: pending_review
symbol file: the store takes no symbol files (store: 404 page not found)
{"status":"published"}
"id":"com.example.notes"
```

The store on the machine keeps no symbol files (the official store does, [29](29-app-development.md) §5.6), and runs no runtime review unless started with `-review` ([33](33-app-guidelines.md) §2.3). The same commands with the real store's address and your own key and certificate publish for real, and a phone in developer mode installs from a development store too:

```bash
kario package -key dev.key -cert dev.cert -o notes.phoneapp notes   # the developer's key and the store's certificate (phone-pkg keygen / register)
kario package -devstore ~/devstore -o notes.phoneapp notes          # or signed by a development store, which phones in developer mode trust
kario publish -store https://store.example.com notes.phoneapp      # POST /v1/submissions: new apps and new permissions go to human review
kario publish -store https://store.example.com -rollout 10 notes.phoneapp   # an update to 10% of devices first
kario accept -store https://store.example.com                      # the store's developer agreement: which version, where to read it, its text's SHA-256
kario accept -store https://store.example.com 1                    # having read it, accept version 1 (signed with the developer's key)
```

A store with a developer agreement takes no submission, once the transition is over, from a developer who has not accepted the version in force ([33](33-app-guidelines.md) §4.4); `kario publish` warns during the transition. What the store reviews: [33](33-app-guidelines.md) §2. An app with no network gets "No data leaves the phone" on the store's Details page by itself; one with network access, as the notes have since §7.1, adds a privacy label, `privacy`, to its manifest (33 §3), saying which data leaves the phone and what for (the official store refuses it without one; the notes' says the push token, `identifiers`, goes to the app's own server), and `kario build` checks it against the permissions first, or says what to add when there is none.

## 12. KarioUI reference

| Name | What it is |
|------|--------|
| `Text(text, { style, id, actions })`, `Section(text)` | A paragraph (`style`: `dim`, `accent`, `title`, `ok`, `warn`, `big`, `display`); a group heading |
| `Item(title, { id, subtitle, trailing, badge, icon, src, style, onOk, actions })`, `Tile(…)` | A list item; a cell of the grid (the page's `columns`) |
| `Input(id, { placeholder, value, secret, keyboard, accept, clear, onSubmit, onChange })` | An input; a `state` as `value` follows what the user types; `onChange` searches as you type; `accept` is what a number or phone field takes besides the digits (an amount's `"."`), each a key of the on-screen keypad ([22](22-developer-api.md) §3) |
| `DateInput(id, { value, … })`, `TimeInput(id, { value, … })` | The system's date and time fields (`keyboard: "date"` / `"time"`): the value is `YYYY-MM-DD` or `HH:MM`, the user sees the region's order with the weekday and their own 12- or 24-hour clock, ← → pick the year, month or day or the hour or minute, ↑ ↓ step it, digits type it ([22](22-developer-api.md) §3); `kario test`'s fake Shell does not model these keys: `app.fill("2026-11-20")` sets the value |
| `Button(text, onOk)`, `Progress(fraction, { text, trailing })`, `Image(src, …)`, `Doc(markdown)`, `Media(stream)`, `Web(src, { id })`, `Drawing(canvas, { id, onKey })` | Button, progress bar, image, document, video stream, web page, canvas |
| `List(array, (item, index) => node)` | A group of nodes; a page's `body` takes arrays and `false` / `""` (`cond && Text(…)`) |
| `new ListWindow({ page, ahead, max })`: `nodes(array, render, { before, after, label })`, `view(first, last)`, `start`, `end`, `inserted`, `removed` | The part of a very long list on a page: `nodes` goes in the `body`, `view` in the page's `onView` ([22](22-developer-api.md) §9.6) |
| `act(id, label, what, { key, group, confirm, hidden, primary })` | An action |
| `page(id, setup, { onPop, transient })` | A page: `setup(params)` returns the view (or a render function); a view has `title`, `body`, `actions`, `right`, `center`, `focus`, `bottom`, `columns`, `layout`, and `onView(first, last)` and `onFocus(id)`: the system says which nodes show and which node the focus came to (the `view` event, [22](22-developer-api.md) §5; preview the row the focus is on); `kario test`'s fake Shell tells a page with `onFocus` where the focus is when the page shows and each time a key or `app.focusOn` moves it, nothing when it stayed; it lays nothing out, so `first` and `last` are always empty, and a test of `onView` plays the system with `app.event("view", JSON.stringify({ screen, first, last }))` |
| `nav.push`, `nav.replace`, `nav.reset`, `nav.pop`, `nav.depth`, `nav.top` | The page stack |
| `state(initial, { store, save })`: `value`, `set`, `update` | State; `update(f)` may change it in place and still redraws |
| `refresh()` | Redraws when something outside a state changed (a variable a timer set) |
| `preview(name, page, { params, state, largeText })` | A page `kario preview` draws: `state` sets the sample state, `params` are the page's parameters, `largeText` draws it with the system's large text (in `src/previews.ts`) |
| `app(rootPage)` or `app({ root, onStart, onOpen, onEvent, onForeground, onBackground, onNotif, save })` | Runs the app |
| `tr`, `call`, `cancelled`, `toast`, `notify`, `storage`, `lang`, `appId` | The interfaces of the same names in the `kario` module ([22](22-developer-api.md) §9.2) |

### 12.1 Diagrams in documents (2026-12-14)

In a `Doc(markdown)` (`ui.doc` in a mini-program), code fenced with `` ```mermaid `` is drawn by the system as a diagram: in characters by the text renderer, typeset by the pixel renderer; the kinds it draws and how wide each is on small screens are in [22](22-developer-api.md) §3.2. A bar phone's documents are only 32 columns wide (bar-t9; bar-qwerty has 43), so draw narrow: at most three participants in a sequence diagram, short labels (a Chinese character takes 2 columns), and a pie is drawn as bars whose labels should be 5 columns at most. When a diagram does not fit, the system first tries drawing it the other way round, and if it still does not fit draws it whole and lets ← → move it; kinds it does not draw, such as `gantt`, show as their source. In a `timeline` a colon separates events and a semicolon separates statements, so write a time as "7.10", never 7:10.

Below is one example of every kind, each at most 32 columns wide (`shell/builtindocs_test.go` measures them in all four languages); the notice board mini-program (`apps/miniapp/programs/notice`) has the same nine pages under `d` "Diagrams of every kind", each with its source beneath. The system's own pages draw diagrams the same way: Settings › My device › Help, Battery › Today, Storage › What takes the space and a system update's staged rollout ([19](19-core-apps.md)).

A `flowchart`: steps and the choices between them.

```mermaid
flowchart TD
  A[Open the app] --> B{Signed in?}
  B -->|Yes| C[Home]
  B -->|No| D[Sign in]
```

A `sequenceDiagram`: who sends what to whom, in order.

```mermaid
sequenceDiagram
  participant P as Mini-program
  participant S as Server
  P->>S: Place order
  S-->>P: Order number
  P->>S: Pay
  S-->>P: Paid
```

A `stateDiagram-v2`: the states a thing goes through.

```mermaid
stateDiagram-v2
  state "Placed" as Placed
  state "Paid" as Paid
  state "Shipped" as Shipped
  state "Cancelled" as Cancelled
  [*] --> Placed
  Placed --> Paid: pay
  Placed --> Cancelled: cancel
  Paid --> Shipped: ship
  Shipped --> [*]
```

A `classDiagram`: types, their fields and how they relate. Class names are identifiers; the name shown goes in `["…"]`.

```mermaid
classDiagram
  class Order["Order"] {
    +amount
    +pay()
  }
  class Item["Item"] {
    +name
    +price
  }
  Order "1" --> "*" Item : contains
```

An `erDiagram`: records, and how many of one belong to another. Entity names have no spaces.

```mermaid
erDiagram
  Customer ||--o{ Order : places
  Order ||--|{ Item : contains
```

A `gitGraph`: versions on branches, and where they merge.

```mermaid
gitGraph
  commit id: "1.0"
  branch beta
  commit id: "1.1-beta.1"
  checkout main
  commit id: "1.0.1"
  checkout beta
  commit id: "1.1-beta.2"
  checkout main
  merge beta tag: "1.1"
```

A `pie`: shares of a whole, drawn as bars.

```mermaid
pie title Orders this week
  "Latte" : 42
  "Tea" : 21
  "Cake" : 9
```

A `mindmap`: ideas branching out of one.

```mermaid
mindmap
  root((Docs))
    Text
      Markdown
      Tables
    Diagrams
      Mermaid
    Links
      From the menu
```

A `timeline`: events in the order they happen.

```mermaid
timeline
  title Release
  Monday : Beta
  Wednesday : 10% of phones
  Friday : Every phone
```

## 13. Two engines

On the developer machine `kario run` and `kario test` use Node.js (V8); on the device it is QuickJS-ng (`kario-jsrt`). The `kario` module behaves the same on both (the runtime tests of `jsrt/` run on both engines); the differences are yours to mind:

- Only standard ECMAScript and `kario`: under Node globals such as `process` and `Buffer` can be reached, on the device they are not there; the type definitions leave them out and `tsc` reports them. Under Node too, `main.js` can import only `kario`.
- Node is not a sandbox: on the developer machine an app is not held to anything but its permissions (files, network); on the device it is ([17](17-app-sandbox.md)).
- Speed: QuickJS is an interpreter, much slower than V8; heavy computation goes to the system services, measured on a phone.
