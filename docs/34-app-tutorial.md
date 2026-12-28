# 教程：用 KarioUI 写一个应用

> 一步一步写出一个便签应用：列表、输入、第二页、动作和确认、存储和墓碑、剪贴板能力、推送、后台任务、翻译、测试、调试、打包上架。成品是 `examples/karioui-notes`：每一步把代码加进你自己的项目，最后就是这个应用，每一步之后你的应用都通过示例里管到这一步的测试（`kario test`）；推送和后台任务另有开发机上的自测用例（§7.1、§7.2）。
> 状态：KarioUI、`kario run`、`kario preview`、`kario test`、`kario publish`、Kario Studio 扩展在开发机上可用（[29](29-app-development.md) §5.2），这些工具只在开发机上跑；用 KarioUI 写的应用（计算器、教程的示例）在 QEMU 上和 OnePlus 6T 上自测通过（6T：2026-11-26 的整套自测，[39](39-oneplus-6t.md) §16.10）；教程的示例 2026-11-29 还从 kario.cloud 的商店装上 6T、再卸载过（设备上编字节码 71 ms）。界面怎么设计、商店审什么见 [33](33-app-guidelines.md)，能力和协议见 [22](22-developer-api.md)。只想先跑起来（也包括 C++、Go 写的应用和原生模块）：[35](35-quickstart.md)。2026-12-18 起这份教程照原样在 CI 里跑（`cmd/kario` 的 `TestTutorial`，`tutorials` 作业）：每一步的代码照这一步说的放进 `kario new` 出来的项目，要编得过、通过示例里这一步的测试，最后项目的 `src/main.ts` 要和示例的一样，§11 把它发布到本机的商店；要终端或调试器的命令（不带 `-preview` 的 `kario run`、`-inspect`）和真的商店不跑。

## 0. 准备

| 要什么 | 怎么来 |
|--------|--------|
| `kario` 命令行和开发机上的 Shell | 在 Kario 的源码树里 `make install-kario`：`make build`（`build/bin/kario`、`build/usr/bin/phone-shell`、`kario-jsrt`）、`make paint`，再把 `build/bin/kario` 链到 `~/.local/bin/kario`（[35](35-quickstart.md) §0） |
| Node.js 22.15 或更新 | `kario run`（在 Node 下跑、调试）、`kario test` 和 `kario preview` 要；`kario build`、`kario package` 不要。CI 在 Node 22 和 24 上测 |
| 像素界面的预览（可选） | phone-paint（`make paint`，`make install-kario` 已经包括） |
| 编辑器（可选） | VS Code 或 Cursor，装 Kario Studio（`ide/vscode`，§10） |

## 1. 新建项目

```bash
kario new notes
```

这份教程的命令都在 `notes` 的上一级目录里跑，文件也从那里起名（`notes/src/main.ts`）。项目里有：

| 文件 | 是什么 |
|------|--------|
| `manifest.json` | 应用的 ID、名字、`"runtime": "js"`、权限（[22](22-developer-api.md) §1） |
| `src/main.ts` | 入口：用 KarioUI 写的页面 |
| `src/locale/<语言>.json` | 翻译表：英文原文对译文 |
| `src/previews.ts` | 预览：页面配上示例状态，`kario preview` 不跑应用就出图（§3）；`kario build` 不打包它 |
| `test/main.test.ts` | 测试，`kario test` 跑 |
| `tsconfig.json`、`types/` | 给编辑器的类型：`kario`（系统接口）、`@kario/ui`（KarioUI）、`@kario/test`（测试库）；`kario build` 用自己带的一份，不用装 npm 包 |

## 2. 第一页：状态和组件

KarioUI 里一页是一个函数，返回这一页的视图：标题、节点（`Text`、`Item`、`Input`……）、动作。函数读的状态（`state`）一变，页面就重画，只有变了的页面发给系统。

`notes/src/main.ts`，换掉模板里的计数器：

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

- 节点只说内容和动作：焦点、菜单、软键、返回、输入法、排版都是系统的。可操作的节点给稳定的 `id`，焦点跟着它走。
- `act(id, 标签, 做什么)` 是一个动作，`id` 不要变，标签在菜单里显示；`right` 是右软键的（§5）。
- `state(初值, { store })` 存进应用的存储，进程结束也还在；`{ save }` 交给墓碑（§6）。页面的 body 也收 `false` 和 `""`：`status.value && Text(…)` 只在有话要说时才有这一行。
- `List` 把每条便签都放进页面。一个页面至多 1000 个节点，几千条的列表（通讯录、聊天记录）用 `ListWindow` 只放一部分，屏幕快到头时再挪，前后各一行说那边还有几条（[22](22-developer-api.md) §9.6）。
- `export`：预览（§3）要读 `Main` 和 `notes`。

模板的 `notes/test/main.test.ts` 测的是计数器，计数器已经没了：删掉它（§9 给便签自己的测试）；它的 `src/previews.ts` 在 §3 换掉。

```bash
rm notes/test/main.test.ts
```

从这里起每一步都往 `notes/src/main.ts` 里加：函数、常量、页面、`interface` 和同名的那个换掉，新的放在 `app(…)` 上面哪里都行，这一步 `import` 行里的名字并进文件的 `import` 行。

## 3. 跑起来

```bash
kario run notes                               # 开发机上的 Shell，终端里的文本界面
kario run -preview 127.0.0.1:8790 notes       # 像素界面（phone-paint）在浏览器里，网页的键盘就是手机的键
kario run -preview 127.0.0.1:8790 -watch notes   # 存盘就重新编译，应用回到原来的页、状态还在
kario run -inspect 127.0.0.1:9229 -brk notes  # 等调试器连上再开始：Chrome 的 chrome://inspect 或 VS Code
kario run -engine jsrt notes                  # 换成设备上的引擎 kario-jsrt
kario run -sku qemu-t9-1g notes               # 按 SKU 跑：它的屏幕、键盘、内存档（kario skus 列出全部）
kario run -preview 127.0.0.1:8790 -profile out/trace.json notes   # 录性能时间线，停下时写出
kario run -preview 127.0.0.1:8790 hello-cpp   # C、C++、Go 写的应用：清单写 exec，程序先编好放在清单旁边（35 §3）
```

`kario run` 先编（带源码映射），再启动 `phone-shell --dev-app`：应用放在系统应用后面（ID 相同就顶替它），一开机就打开。用 Node 跑时 Shell 不给它套沙箱，好让调试器连得上；这是开发机专用的，设备上的 Shell 不接受（[29](29-app-development.md) §5.2）。应用的日志（`console.log`）在 Shell 的运行目录里（开发机上是 `~/.local/state/phone-sim/run/<应用 ID>.log`，`kario run -sim-dir DIR` 时是 `DIR/run/<应用 ID>.log`），连着调试器时也在调试控制台。`-watch` 时改了代码存盘，Shell 照被系统结束再打开那样重启应用（§6）：交给墓碑的状态和输入框里的字都在；改了 `manifest.json` 要重新 `kario run`。

**机型**：`-device` 只选形态（`bar-t9`、`bar-qwerty`、`communicator`）；`-sku` 选一款具体的手机（`kario skus` 列出 `sku/` 里的全部），Shell 照它的形态、键盘（全键盘的 Fn 层）、内存档（网页视图的内存上限）和地区跑。板子上的硬件（灯、基带、NFC、指纹）开发机上不模拟。

**不跑应用的预览**：像 SwiftUI 的预览，给页面配示例状态，`kario preview` 在 Node 下求值它（应用不启动），交给开发机的 Shell 和 phone-paint 出图。预览写在 `src/previews.ts`，页面和它读的状态要从 `main.ts` 导出（§2 的 `export`）。

`notes/src/previews.ts`，换掉模板里计数器的预览：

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
kario preview notes                           # 不跑应用：每个预览在每种形态上各出一张图
```

```
bar-t9: ~/notes/.kario/preview/bar-t9/empty.png (empty, 480x640)
bar-t9: ~/notes/.kario/preview/bar-t9/three.png (three, 480x640)
…
communicator: ~/notes/.kario/preview/communicator/three.png (three, 800x352)
```

图写在 `<项目>/.kario/preview/<形态或 SKU>/<预览>.png`（带自己屏幕的形态把 `:`、`@` 换成 `_`：`bar-t9:1080x2180@4.5` 的在 `bar-t9_1080x2180_4.5/`，Windows 上也能用；`kario preview` 列出的就是每张图的路径）；`-device bar-t9,bar-qwerty`、`-sku qemu-t9-1g` 选画在哪些机型上，`-skin` 另出带机身的图，`-lang` 换语言；几个机型同时画。带参数的页面写 `preview("one", NotePage, { params: { index: 0 }, state: … })`，`largeText: true` 按系统设置里开了大字号的样子画。预览一个接一个跑，状态不会自动复原：每个预览把页面读到的状态都设好。几个预览画在五个机型上的完整例子是 `examples/studio-tour`（§10）。

**性能时间线**：`-profile FILE` 让 Shell 录下应用的 CPU 和内存（每 250 ms）、发来的每一页（和 Shell 处理它花的时间）、能力调用（从请求到回答）、按键到页面更新的延迟、ANR 探测；停下 `kario run` 时写成 FILE（Chrome Trace Event JSON），拖进 [ui.perfetto.dev](https://ui.perfetto.dev) 或 `chrome://tracing` 看。用 Node 跑时旁边的 `trace.cpuprofiles/` 里还有 JS 的 CPU profile，VS Code 或 Chrome DevTools 能打开。只在开发机上有；量设备上的速度用 `-engine jsrt`，真机上以后再做。

## 4. 第二页：导航栈

页面可以有参数，`nav.push(页面, 参数)` 打开它，返回键关掉它（系统的，应用只听到 `onPop`）。参数是 JSON：系统在后台结束了应用，回来时就靠它重建这一页。

`notes/src/main.ts` 加上便签的页面、`copy`（剪贴板是能力：§7），`noteItem` 换成带 OK 动作 `onOk` 的、打开这一页：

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

一页要有自己的状态时，`page` 的函数返回渲染函数：外面这层在页面打开时跑一次，里面那层每次重画都跑。

## 5. 动作、软键和确认

列表项的其他动作进「选项」菜单，常用的给快捷键；删除标 `danger` 并写 `confirm`，系统先弹确认框。右软键放这一页最常用的事（§2 的 `right`，也是先确认）。

`notes/src/main.ts`：`noteItem` 换成带「选项」菜单动作的：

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

## 6. 存储和墓碑

| 要留住什么 | 怎么写 | 留多久 |
|------------|--------|--------|
| 用户的数据 | `state(初值, { store: "键" })`，或者直接用 `storage` | 进程结束后还在（应用数据目录里，最多 1 MB） |
| 打开着的页面 | 页面和它的参数，KarioUI 自动交 | 系统在后台结束应用、用户回来时（墓碑，[17](17-app-sandbox.md) §5.3） |
| 界面上的临时状态 | `state(初值, { save: "键" })` | 同上 |
| 别的 | `app({ root, save() { … }, onStart(arg, restored) { … } })` | 同上，最多 64 KB |

输入框里没发出的字和焦点由系统还原（页面的 ID 不变就行）。

存储当场改内存，文件由运行时在后台写，存一次不等磁盘；写失败（磁盘满）不抛错，要知道就等 `storage.flush()`：在它之前存的都落盘了才 resolve，写失败时 reject（[22](22-developer-api.md) §9.2）。磁盘满了（`storageFull(e)`）时别把原文给用户看，调 `tellStorageFull()` 让系统说（[22](22-developer-api.md) §4.14）。没存下的留在内存里，下一次改动全部重写（日历的 `saveFailed` 也是这样）。

`notes/src/main.ts`：`changeNotes` 等着写盘，`notSaved` 在磁盘满时说出来：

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

## 7. 能力和权限

能力都是 `call(名字, 参数)`，返回 Promise；失败时的错误是系统的原话，用户取消时 `cancelled(err)` 为真。§4 的 `copy`：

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

剪贴板不要权限。要运行时权限的能力（相机、位置……）在清单里声明权限，并写用途（1–80 个字，授权框里显示）：

```json
{ "permissions": ["camera"], "purposes": { "camera": "Scan a code to add a note" } }
```

`kario manifest check notes` 按安装器和商店的规则查清单（`kario build` 也查，只报第一个问题），列出全部问题；Kario Studio 的「Edit the Manifest」是同一套规则的表单（§10）。

### 7.1 推送：服务器发来的便签

应用不常驻：离开前台 10 秒就被冻结，内存紧张时被结束。服务器要给它东西，就经推送网关发推送（[21](21-push.md)），系统决定显示通知、短暂唤醒应用还是在后台启动它，再把数据作为 `push` 事件交给它（[22](22-developer-api.md) §5、§6）。便签这样收别处发来的便签：

1. 每次启动用 `push.register` 取令牌，交给自己的服务器（重装以后旧令牌作废，网关回 410）。
2. 服务器 `POST /v1/push`，带 `token`、`title`、`body`、`data`（[21](21-push.md) §2）：有标题和正文，系统显示通知，不唤醒应用（清单里要声明 `notifications`）；有 `data`，系统把它交给应用。
3. 应用在 `app({ onEvent })` 里收 `push`，值是 JSON：`{id, kind, data, sent, notified, collapse_id}`。

`notes/src/main.ts`：便签记下它来自哪条推送，令牌留着，应用每次启动都登记、收 `push` 事件（`app({ … })` 换掉 `app(Main)`）：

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

- 处理要快：冻结的应用被唤醒约 3 秒，不在运行的在后台启动（生命周期是 `background`，没有页面给用户看），做完就再被冻结；每个应用每小时至多 20 次唤醒，超出的数据等它回到前台再交。所以收到就存进 `state(…, { store })`，不要等用户。
- 同一条推送可能到两次（系统交给应用以后才向网关确认），按 `id` 去重。
- `notified` 为真说明系统已经显示了这条推送的通知，应用别再提示；应用在前台时系统不显示通知，`notified` 为假，由应用自己说（这里是一行「收到「…」」）。
- 要紧的数据端到端加密：`push.key` 取公钥交给服务器，服务器用 `push.Seal` 加密，应用收到后 `push.open` 解开（[22](22-developer-api.md) §4.2、[21](21-push.md) §4.1）；示例没加密。
- 令牌用 `fetch` 交给自己的服务器（[22](22-developer-api.md) §9.4）：清单里要有 `net`，隐私标签里申报 `identifiers`（令牌认得出这台设备上的这个应用）；地址只许 `https://`，开发时可以用本机回环上的 `http://`。示例在「推送和提醒」页（选项菜单，`p`）上填服务器地址（`keyboard: "url"`，输入法从英文开始），确定后 POST 到 `<地址>/register`。

`notes/src/main.ts`：存储里的地址、`sendToken`、「推送和提醒」页，`Main` 换成「选项」菜单里有打开它的一项的：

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

失败（连不上、超时、证书不对）都是 reject 一个消息以 `fetch: ` 开头的 `TypeError`；服务器回 4xx、5xx 不算失败，看 `res.ok`。证书不对的错误还带 `code` `"certificate"` 和 `reason`（`untrusted`、`expired`、`not_yet_valid`、`name`、`other`；平台级别 2 起，[22](22-developer-api.md) §9.4），用来告诉用户是哪一种：`not_yet_valid` 多半是手机的时钟慢了。`kario test` 不连网络，`launch({ fetch: () => ({ status: 200 }) })` 给回应，`app.fetches` 看应用发了什么（`test/notes.test.ts` 的令牌用例）。

`notes/manifest.json`：通知、网络和隐私标签（§11），文件的其余部分不动：

```json
{ "permissions": ["notifications", "net"], "privacy": { "collects": [{ "data": "identifiers", "use": ["app"] }] } }
```

在开发机上试：`kario test` 里 `app.event("push", JSON.stringify({ id, data, sent, notified }))` 扮演系统（`test/notes.test.ts` 的推送用例）；Shell 的自测脚本里 `push <应用> <标题> | <正文> | <数据>` 扮演服务器，经真的网关和 phone-pushd 发（[22](22-developer-api.md) §10）。自测用例「教程的示例（KarioUI 便签）」从商店装上这个应用，冻结时推一条便签，看到系统的通知、应用被唤醒、打开后便签在：

```bash
make selftest ONLY='教程的示例'
```

### 7.2 后台任务：每天提醒

要定期做点事（同步、清理、提醒），用后台任务：`job.schedule` 登记 `{id, every_min, charging?}`，到时系统唤醒应用或在后台启动它，发 `job` 事件，值是任务的 `id`（[22](22-developer-api.md) §4.7）。间隔至少 15 分钟；每次有个窗口（到期起半个周期，最多 30 分钟），系统把窗口里的任务合进一次唤醒，和推送共用每小时的唤醒预算；`charging: true` 的只在接着电源时跑，给重活用。同一个 `id` 再登记就替换旧的，重启后还在；`job.cancel` 取消。便签的「每天提醒」打开时登记一个每天一次的任务，到时发一条通知。

`notes/src/main.ts`：存储里的开关、任务的 `id` 和间隔、打开和关掉、任务要做的事：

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

`notes/src/main.ts`：「推送和提醒」页上的开关和 `job` 事件（`PushPage` 和 `app({ … })` 换掉 §7.1 的）：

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

- 任务里只有几秒（和推送的唤醒一样），只做一件小事，结果存进存储；后台拿不到位置（定位只给前台）。
- 开关存进存储（`state(false, { store: "reminder" })`），和系统登记的任务对得上：关掉时 `job.cancel`，事件来了先看开关。开关当场就变，不等系统回答；系统拒绝时（间隔太短、没有 `id`）错误是系统的原话，开关变回原样。
- 这一行和设置里的开关一样（`role: "switch"`，开着时 `checked`，OK 的动作叫「切换」，[22](22-developer-api.md) §3）：系统在行尾画出开着还是关着（文字界面上是 `[ ●]`、`[● ]`），行上不用再写「开」「关」；读屏读「每天提醒，开关，已关闭」，按 OK 以后读「已开启」（§7.1 的自测用例开着读屏听过，**未上真机**）。`@kario/test` 的页面文字里没有开关，测试看这一行的 `role` 和 `checked`（`app.find("reminder")`，`test/notes.test.ts` 的 `reminderOn`）。
- 通知要清单里的 `notifications`；同一个 `id` 的通知替换旧的，所以每天只留一条。
- 定期同步用后台任务，收消息用推送，不要用 `voip` 后台模式保活（[33](33-app-guidelines.md) §1.3、§2.2）。

测试：`kario test` 里 `app.event("job", "digest")` 扮演到期，`app.notifications` 是应用发的通知：

```ts
await app.choose("Push and reminders");
await app.key("enter");
expectEqual(app.calls.at(-1), { cap: "job.schedule", args: { id: "digest", every_min: 1440 } }, "the call");
await app.background();
await app.event("job", "digest");
expectEqual(app.notifications, [{ id: "digest", title: "1 notes", body: "Milk" }], "the notifications");
```

上面那个自测用例接着把 Shell 的时钟拨快一天（`timeshift 88200`），任务在后台跑了一次（`job com.example.kariouinotes digest runs 1`），系统显示了应用发的「1 条便签」通知；最后关掉提醒（`job.cancel`），从商店卸载。

### 7.3 付费应用和应用内购买：宝石示例

便签是免费的。要卖应用本身，清单里写 `"paid": true`；要在应用里卖东西，声明 `purchase` 权限（[22](22-developer-api.md) §4.13）。价格不写在包里：交给商店以后用 `kario products set com.example.gems products.toml` 设（文件是 TOML 或 JSON，价格是分，`kind = "app"` 的那项是应用的价格，其余是应用内商品，写法见 [22](22-developer-api.md) §4.13；商店先审一遍，不合规矩的说明哪里不合（[33](33-app-guidelines.md) §2.4）；`kario products list -toml com.example.gems` 写出商店现在的表；没定价的付费应用不上架）。用户在商店里买应用，系统在安装前和每次启动前核对这个 Kario 账号买过它，应用自己不用管。示例 `examples/gems` 卖消耗型的「100 宝石」和永久的「金色主题」：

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

- `store.products` 列商品和价格（`price_text` 是「¥1.00」这样的，直接显示）；`store.buy` 弹的是系统的购买页和付款页，应用画不了也改不了：用户在上面看到买什么、价格、账号，输支付密码，用另一部手机扫码付款。用户取消时是 `cancelled`，不用提示。
- 消耗型的先存好给了多少（按交易号记，同一笔只算一次），再 `store.finish`；3 天不确认的商店自动退款。永久商品和订阅不用确认。存储满了存不下的不确认：`notKept` 让系统说存储满了，商店留着这笔，腾出空间后「恢复购买」再存一次、再确认（`deliver` 每次确认前都写一遍）。
- 用户在付款页没付款就按返回键离开时，`store.buy` 答 `{status: "pending", order, product, kind, quantity, ref}`：没有收据，不给货，也不 `store.finish`；示例写着「还没付款：付款后会送到这里」。订单在商店留到付款或过期（模拟的付款码 15 分钟）。用户之后付了（比如在付款机构自己的应用里），系统把这次购买作为 `store.update` 事件交给应用，事件的值是这次购买的 JSON，和付了时 `store.buy` 答的一样，带收据：应用在运行就马上发，没运行就在下次启动时发。应用 `store.finish` 它以前，每次启动都再发，所以作为 `store.update` 收到的哪种商品都要确认，永久商品也一样（上面的 `paidLater`）；重发的同一笔按交易号只给一次货（[22](22-developer-api.md) §4.13）。
- 孩子的手机在未成年人模式下，购买先请家长同意（[19](19-core-apps.md) §1.2「找家长买」）：`store.buy` 答的 `pending` 带 `reason: "parent"`，示例写着「已请家长同意：同意并付款后会送到这里」。家长同意、付了，结果和上一条一样作为 `store.update` 来；家长拒绝或 72 小时没人回答时，`store.update` 的 `status` 是 `declined` 或 `expired`，没有 `transaction`：不给货，告诉用户没买成，用 `store.finish` 带 `{transaction: <order>}` 确认（上面 `storeUpdate` 开头那段）。
- 「恢复购买」是 `store.purchases`：换了手机、重装以后，永久商品、在期的订阅和还没确认的消耗型都在里面。
- 有服务器的应用不要信手机上的结果：把 `p.receipt`（商店签名的收据）交给自己的服务器，服务器用 Go 的 `licence` 包和商店的根公钥核对，或者问商店 `GET /v1/iap/transactions/<交易号>`，再发货（[22](22-developer-api.md) §4.13）。现在的付款是模拟的，收据的 `environment` 是 `sandbox`。
- 用户在商店的「已购项目」里能申请退款（48 小时内的应用和永久商品自动退）：退了的应用打不开，永久商品下次 `store.purchases` 就不在了。

测试：`kario test` 里用 `capabilities` 回答这几个能力，比如 `"store.buy": () => ({ product: "gems_100", kind: "consumable", quantity: 1, transaction: "t1", … })`，再断言屏幕和 `app.calls` 里的 `store.finish`；没付款的让 `store.buy` 答 `status: "pending"`，再用 `app.event("store.update", JSON.stringify(购买))` 送来付了的那笔，断言宝石只到账一次、交易被确认（`examples/gems/test/gems.test.ts`）。自测「付费应用和应用内购买」（[13](13-prototype.md)）在模拟的商店后台上走一遍：上架、定价、在商店里买、在应用里买宝石和主题、恢复、在付款页离开以后再付（`store.update`）、退款（开发机上通过，**未上真机**）。

## 8. 翻译

界面文字写成英文原文放进 `tr()`，译文放在 `src/locale/<语言>.json`（简体中文必须有，繁体中文和西班牙语缺的会回退）；整句翻译，`%s`、`%d` 的个数和顺序在每种语言里都一样。

```json
{
  "%d notes": "%d 条便签",
  "Added “%s”": "已添加「%s」",
  "Notes": "便签"
}
```

在 Kario 的源码树里，`python3 scripts/i18n-check.py` 检查每个 `tr("…")` 都有简体中文、每条译文都还在用。

示例的翻译表里有上面每一步的文字，简体、繁体中文和西班牙语都有；把它们拷过来盖掉模板的（源码树在 `~/code/kario-os/kario`，和 [35](35-quickstart.md) §0 一样）：

```bash
cp ~/code/kario-os/kario/examples/karioui-notes/src/locale/*.json notes/src/locale/
```

## 9. 测试：kario test

`kario test` 把应用编好，在 Node 里对着一个假的 Shell 跑 `test/*.test.ts`：应用和真机上一样经协议收发（同一个 `kario` 模块的 Node 版），测试扮演用户按键、读屏幕。示例的一个用例（`examples/karioui-notes/test/notes.test.ts` 里有全部）：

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
cp ~/code/kario-os/kario/examples/karioui-notes/test/notes.test.ts notes/test/   # 示例的用例，拿来测你的应用
kario test notes                 # 全部
kario test -run tombstone notes  # 名字匹配的
kario test -lang es notes        # 没自己指定 lang 的 launch 都以西班牙语启动
kario test -inspect notes        # 等调试器连上
```

读屏幕的用例只认一种语言：示例的是英文，所以 `-lang es` 下会失败；给别的语言写的用例自己说明，像示例的「Spanish」用例那样写 `launch({ lang: "es" })`。

用例可以分在 `test/` 下的几个文件里：每个文件在自己的 Node 进程里跑，几个文件同时跑，结果按文件名的顺序报。一个文件里每次 `launch` 都是新的应用和新的假 Shell，别的文件启动的应用、设的全局变量、失败的用例都带不过来；文件的用例跑完，它启动的应用就结束。`-inspect` 时所有文件在一个进程里依次跑，调试器只连一次。

| `@kario/test` | 做什么 |
|---------------|--------|
| `test(名字, fn)` | 一个用例（node:test） |
| `phoneZone(时区)` | 手机的时区（IANA 名称，如 `Asia/Shanghai`）：这个文件此后的代码和用例里 `Date` 的本地时间是它的，启动的应用也在这个时区（和 Shell 一样，[22](22-developer-api.md) §2）；每个用例从自己文件的时区开始；不设就是 UTC，和开发机的时区无关 |
| `phoneTime(毫秒)` | 手机的时钟（从 1970 年起的毫秒数，和 `Date.now()` 一样）：这个文件此后的代码和用例里 `Date.now()`、`new Date()` 从这个时刻往后走，启动的应用也一样；每个用例从自己文件的时钟开始；不设就是开发机的时钟。文件加载时算了「今天」、用例里又和应用算的日期比的，设成今天的中午，用例就不会正好跨过午夜 |
| `launch({ lang, platform, arg, restored, storage, capabilities, diskFull })` | 在假 Shell 下启动应用；`capabilities` 按名字给能力的回答，抛错就是失败（消息写 `cancelled` 是用户取消）；`platform` 是系统的平台级别（不写是 SDK 的），级别更高的能力都回 `unknown capability "…"`，测应用在旧系统上怎么办（[22](22-developer-api.md) §2.3）；`diskFull`（运行中也可以设 `app.diskFull`）让 `storage` 的写像磁盘满了那样失败，测应用调 `storage.full` 的那条路（[22](22-developer-api.md) §4.14） |
| `app.key(键)`、`app.type(文字)`、`app.fill(文字)` | 按键：`enter`、`long-ok`（按住 OK）、`esc`、`f2`（右软键）、方向键、`backspace`、一个字符（输入框里打字，否则是快捷键） |
| `app.press(id 或文字, 动作?)`、`app.focusOn(…)`、`app.menu()`、`app.choose(标签)`、`app.shownMenu` | OK 一个节点；移焦点（带 `onFocus` 的页面听到焦点在哪，`await` 它等应用答完）；「选项」菜单里有什么（开着菜单时是它的项）；选一项（自动确认）；在没有主动作的行上按 OK 打开的菜单（选项行的值，不然是「选项」菜单），关上以前按键都给它，和 Shell 一样 |
| `app.expect(文字)`、`app.expectGone(…)`、`app.at(页面 ID)`、`app.wait(文字, 毫秒)` | 断言屏幕；等定时器、能力的回答 |
| `app.screen`、`app.stack`、`app.focus`、`app.text()`、`app.toasts`、`app.notifications`、`app.withdrawnCalls`（撤回的来电的 `id`，[22](22-developer-api.md) §3）、`app.calls`、`app.confirmed`、`app.storage`、`app.log` | 应用发来的东西；`app.appId` 是清单里的 ID（应用的 `appId` 读到的那个），用例拷到别的项目里也对 |
| `app.back()`、`app.background()`、`app.kill()`、`app.stop()`、`app.relaunch()`、`app.resync()`、`app.event(名字, 值, 文字)` | 返回；离开前台（返回它交出的状态）；像内核那样马上结束它，不先说；像低内存清理那样先发 `stopping` 事件再结束它（返回它交出的状态，[22](22-developer-api.md) §5）；墓碑后重启；新 Shell 接管；系统事件（`文字` 是有的事件带的给用户看的一句，比如 `call.ended` 的原因，可以不给） |

假 Shell 的焦点和按键是真 Shell 的简化（[22](22-developer-api.md) §3）：判断「在真机上对不对」以 Shell 的自测为准（[22](22-developer-api.md) §10）。系统应用计算器（`apps/calc`）两种都有：`kario test` 的用例，和 `shell/selftest.script` 里的自测。

## 10. 在 VS Code / Cursor 里

在 `ide/vscode` 里 `npm ci`、`npm run vsix` 编出 `kario-studio-0.1.0.vsix`，再 `code --install-extension …` 或 `cursor --install-extension …`（在 Cursor 经 SSH 的远程会话里，Cursor 终端里的 `cursor` 把它装到远程那台机器上；或者扩展视图的「从 VSIX 安装…」）。`make install-kario` 以后设置 `kario.cli` 用缺省的 `kario` 就行，不然指向 `build/bin/kario`（[35](35-quickstart.md) §2）：

| 命令（`Kario: …`） | 做什么 |
|--------------------|--------|
| New App | `kario new`，然后打开文件夹 |
| Build | 编；错误进「问题」面板 |
| Run in the Terminal / Run in the Preview Panel | 终端里的文本界面；编辑器旁边的面板里是像素界面，面板里的键盘就是手机的键，存盘就重新载入（设置 `kario.reloadOnSave`） |
| Debug (Node.js) | 预览面板加上调试：VS Code 的 Node 调试器附加到应用，`src/*.ts` 里下断点 |
| Debug on the Phone (Developer Mode) | 开发者模式的手机、信任过的数据线上：编、装上，应用在 kario-jsrt 的调试器下重启，同样在 `src/*.ts` 里下断点（调试类型 `kario`，[29](29-app-development.md) §5.5） |
| Run Tests | `kario test` |
| Choose the Device | 选一款 SKU（`kario skus`）或只选形态，状态栏上显示；运行、预览都用它 |
| Edit the Manifest | `manifest.json` 的表单：权限和用途、隐私标签、名字、版本这些；改了就写回文件，`kario manifest check -json` 的问题显示在字段旁边 |
| Preview the Views / … on Every Form Factor | `kario preview`：`src/previews.ts` 里的页面不跑应用就出图，显示在面板里，存盘重画；每种形态的那个画在哪些机型上由设置 `kario.previewDevices`、`kario.previewSkus` 定（缺省三种形态） |
| Run with the Performance Timeline | 预览面板加 `-profile`；停下后可以打开 Perfetto、时间线文件、CPU profile |
| Package / Publish to the Store | 签名打包；交给商店审核 |
| Add a Debug Configuration | 往 `.vscode/launch.json` 和 `tasks.json` 里加配置，以后按 F5 |

把这些命令走一遍的示例是 `examples/studio-tour`（读书记录）：打开这个文件夹，照它的 [README](../examples/studio-tour/README.md) 在五个机型上预览视图、改一处看图重画、在预览面板里跑并存盘重新载入、按 F5 停在断点上、跑测试、打包；量出来的时间和限制也写在那里。

## 11. 打包和上架

开发机上也跑得起商店（`phone-storesrv`，`make build` 编好了）：用它把开发者在真商店要做的事走一遍，从自己的密钥到应用出现在目录里。用你的密钥注册，商店的工作人员核实你（这里由你扮演，用商店第一次启动时写下的工作人员令牌），再注册一次就拿到商店给你的密钥发的证书；然后你签名的包发布上去，工作人员通过审核，手机读的目录里就有它了：

```bash
K=~/code/kario-os/kario/build/bin
mkdir -p ~/kario-store
$K/phone-storesrv -listen 127.0.0.1:8793 -data ~/kario-store -admin-token-file ~/kario-store/staff.token -addr-file ~/kario-store/url &
while [ ! -s ~/kario-store/url ]; do sleep 0.2; done   # 等它开始服务
STORE=$(cat ~/kario-store/url)
$K/phone-pkg keygen -key dev.key
$K/phone-pkg register -store $STORE -key dev.key -name "Example Developer" -kind company -number 91110108MA01ABCD2H -cert dev.cert
curl -s -X POST -H "Authorization: Bearer $(cat ~/kario-store/staff.token)" "$STORE/v1/admin/developers/Example%20Developer" > /dev/null   # 工作人员核实你
$K/phone-pkg register -store $STORE -key dev.key -name "Example Developer" -kind company -number 91110108MA01ABCD2H -cert dev.cert
kario package -key dev.key -cert dev.cert -o notes.phoneapp notes
kario publish -store $STORE notes.phoneapp
curl -s -X POST -H "Authorization: Bearer $(cat ~/kario-store/staff.token)" -d '{}' "$STORE/v1/admin/reviews/com.example.notes/0.1"   # 工作人员通过审核
curl -s "$STORE/v1/catalog" | grep -o '"id":"com.example.notes"'
kill $!   # 商店停下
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

本机的商店不收符号文件（官方商店收，[29](29-app-development.md) §5.6），不带 `-review` 启动就没有运行时审核（[33](33-app-guidelines.md) §2.3）。同样的命令换成真商店的地址和你自己的密钥、证书，就是真的上架；开发者模式的手机也能从开发商店装：

```bash
kario package -key dev.key -cert dev.cert -o notes.phoneapp notes   # 开发者的密钥和商店发的证书（phone-pkg keygen / register）
kario package -devstore ~/devstore -o notes.phoneapp notes          # 或者开发商店签名，开发者模式的手机认
kario publish -store https://store.example.com notes.phoneapp      # POST /v1/submissions：新应用、新权限进人工审核
kario publish -store https://store.example.com -rollout 10 notes.phoneapp   # 更新先给 10% 的设备
kario accept -store https://store.example.com                      # 商店的开发者协议：哪一版、在哪里读、文本的 SHA-256
kario accept -store https://store.example.com 1                    # 读过以后接受第 1 版（用开发者密钥签名）
```

商店有开发者协议的，过渡期以后不收没接受现行版本的开发者的提交（[33](33-app-guidelines.md) §4.4）；`kario publish` 在过渡期里提醒。商店审什么见 [33](33-app-guidelines.md) §2。不上网的应用，商店的「详情」页自己会写「数据不出手机」；要上网的应用（便签从 §7.1 起就是）在清单里加隐私标签 `privacy`（33 §3），说清哪些数据发出手机、做什么用（没有的话官方商店拒收；便签的写着推送令牌 `identifiers` 发给应用自己的服务器），`kario build` 先核对它和权限对不对得上，没写时提示要补什么。

## 12. KarioUI 参考

| 名字 | 是什么 |
|------|--------|
| `Text(文字, { style, id, actions })`、`Section(文字)` | 一段文字（`style`：`dim`、`accent`、`title`、`ok`、`warn`、`big`、`display`）；分组标题 |
| `Item(标题, { id, subtitle, trailing, badge, icon, src, style, onOk, actions })`、`Tile(…)` | 列表项；宫格里的一格（页面的 `columns`） |
| `Input(id, { placeholder, value, secret, keyboard, accept, clear, onSubmit, onChange })` | 输入框；`value` 给一个 `state` 时跟着用户输入走；`onChange` 是边打边搜；`accept` 是数字框、号码框除了数字还收的字符（金额的 `"."`），屏幕上的数字键盘给它们各一个键（[22](22-developer-api.md) §3） |
| `DateInput(id, { value, … })`、`TimeInput(id, { value, … })` | 系统的日期、时间输入框（`keyboard: "date"` / `"time"`）：值是 `YYYY-MM-DD`、`HH:MM`，用户看到地区的顺序加星期、自己的 12 / 24 小时制，← → 选年月日或时分、↑ ↓ 加减、数字直接打（[22](22-developer-api.md) §3）；`kario test` 的假 Shell 不模拟这套按键，用 `app.fill("2026-11-20")` 填值 |
| `Button(文字, onOk)`、`Progress(比例, { text, trailing })`、`Image(src, …)`、`Doc(markdown)`、`Media(stream)`、`Web(src, { id })`、`Drawing(画布, { id, onKey })` | 按钮、进度条、图片、文档、视频流、网页、画布 |
| `List(数组, (项, 下标) => 节点)` | 一组节点；页面的 `body` 里可以放数组和 `false` / `""`（`条件 && Text(…)`） |
| `new ListWindow({ page, ahead, max })`：`nodes(数组, 渲染, { before, after, label })`、`view(first, last)`、`start`、`end`、`inserted`、`removed` | 很长的列表放进页面的一部分：`nodes` 放进 `body`，`view` 写在页面的 `onView` 里（[22](22-developer-api.md) §9.6） |
| `act(id, 标签, 做什么, { key, group, confirm, hidden, primary })` | 动作 |
| `page(id, setup, { onPop, transient })` | 页面：`setup(参数)` 返回视图（或者返回渲染函数）；视图有 `title`、`body`、`actions`、`right`、`center`、`focus`、`bottom`、`columns`、`layout`，还有 `onView(first, last)`、`onFocus(id)`：系统说哪些节点看得见、焦点到了哪个节点上（`view` 事件，[22](22-developer-api.md) §5；焦点停在哪一项就先预览哪一项）；`kario test` 的假 Shell 在带 `onFocus` 的页面出来时、按键或 `app.focusOn` 每挪一次焦点时告诉它焦点在哪，焦点没动不发；它不排版，`first`、`last` 总是空串，测 `onView` 用 `app.event("view", JSON.stringify({ screen, first, last }))` 扮演系统 |
| `nav.push`、`nav.replace`、`nav.reset`、`nav.pop`、`nav.depth`、`nav.top` | 页面栈 |
| `state(初值, { store, save })`：`value`、`set`、`update` | 状态；`update(f)` 里可以就地改，照样重画 |
| `refresh()` | 状态以外的东西变了（定时器改了变量）时重画 |
| `preview(名字, 页面, { params, state, largeText })` | `kario preview` 画的一页：`state` 设好示例状态，`params` 是页面参数，`largeText` 按系统的大字号画（写在 `src/previews.ts`） |
| `app(根页面)` 或 `app({ root, onStart, onOpen, onEvent, onForeground, onBackground, onNotif, save })` | 运行应用 |
| `tr`、`call`、`cancelled`、`toast`、`notify`、`storage`、`lang`、`appId` | `kario` 模块里的同名接口（[22](22-developer-api.md) §9.2） |

### 12.1 文档里的图（2026-12-14）

`Doc(markdown)`（小程序里是 `ui.doc`）中用 `` ```mermaid `` 围起来的代码由系统画成图：文本渲染器用字符画，像素渲染器排版；支持哪些种类、小屏幕上各占多宽见 [22](22-developer-api.md) §3.2。直板手机的文档只有 32 列（bar-t9；bar-qwerty 是 43 列），图要画窄：时序图最多三个参与者，标签写短（一个汉字占 2 列），饼图画成条形，标签最好不超过 5 列。放不下时系统先试着换个方向画，还放不下就整张画出来、用 ← → 左右移；甘特图（`gantt`）这类不支持的种类显示源码。时间线（`timeline`）里冒号分隔事件、分号分隔语句，时刻要写成「7点10分」或「7.10」，不能写 7:10。

下面每种一个例子，每个都不超过 32 列（`shell/builtindocs_test.go` 在四种语言里量过）；公告板小程序（`apps/miniapp/programs/notice`）按 `d`「各种图」有同样的九页，每页下面附着源码。系统自己的页面也这样画图：设置 › 我的设备 › 使用帮助、电池 › 今天、存储 › 占用空间的内容、系统更新的分批推送（[19](19-core-apps.md)）。

流程图 `flowchart`：步骤和其间的选择。

```mermaid
flowchart TD
  A[打开应用] --> B{已登录?}
  B -->|是| C[首页]
  B -->|否| D[登录]
```

时序图 `sequenceDiagram`：谁按顺序给谁发了什么。

```mermaid
sequenceDiagram
  participant P as 小程序
  participant S as 服务器
  P->>S: 下单
  S-->>P: 订单号
  P->>S: 付款
  S-->>P: 已付款
```

状态图 `stateDiagram-v2`：一样东西经过的各种状态。

```mermaid
stateDiagram-v2
  state "已下单" as Placed
  state "已付款" as Paid
  state "已发货" as Shipped
  state "已取消" as Cancelled
  [*] --> Placed
  Placed --> Paid: 付款
  Placed --> Cancelled: 取消
  Paid --> Shipped: 发货
  Shipped --> [*]
```

类图 `classDiagram`：类型、字段和它们之间的关系。类名写英文，显示的名字放在 `["…"]` 里。

```mermaid
classDiagram
  class Order["订单"] {
    +金额
    +付款()
  }
  class Item["商品"] {
    +名称
    +价格
  }
  Order "1" --> "*" Item : 包含
```

实体关系图 `erDiagram`：记录，以及一条记录对应几条另一种记录。实体名里不能有空格。

```mermaid
erDiagram
  顾客 ||--o{ 订单 : 下单
  订单 ||--|{ 商品 : 包含
```

Git 图 `gitGraph`：分支上的版本，以及在哪里合并。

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

饼图 `pie`：整体中的各个部分，画成条形。

```mermaid
pie title 本周订单
  "拿铁" : 42
  "茶" : 21
  "蛋糕" : 9
```

思维导图 `mindmap`：从一个想法分出来的想法。

```mermaid
mindmap
  root((文档))
    文字
      Markdown
      表格
    图
      Mermaid
    链接
      从菜单打开
```

时间线 `timeline`：按发生顺序排列的事件。

```mermaid
timeline
  title 发布
  周一 : 测试版
  周三 : 10% 的手机
  周五 : 所有手机
```

## 13. 两个引擎

开发机上 `kario run` 和 `kario test` 用 Node.js（V8），设备上是 QuickJS-ng（`kario-jsrt`）。两边的 `kario` 模块行为一样（`jsrt/` 的运行时测试在两个引擎上都跑），差别要自己留意：

- 只用标准 ECMAScript 和 `kario`：Node 里 `process`、`Buffer` 这些全局变量摸得到，设备上没有；类型定义里没有它们，`tsc` 会报错。`main.js` 在 Node 里也只能导入 `kario`。
- Node 不是沙箱：开发机上的应用不受权限以外的限制（文件、网络），设备上有（[17](17-app-sandbox.md)）。
- 速度：QuickJS 是解释器，比 V8 慢得多；重的计算放到系统服务里，真机上量。
