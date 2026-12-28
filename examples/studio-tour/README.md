# 读书记录：Kario Studio 的示例

一个用 KarioUI 写的小应用，拿来把 Kario Studio（`ide/vscode`，[README](../../ide/vscode/README.md)）的实时预览走一遍：在每种形态上不跑应用就出图、改一处看图跟着重画，在预览面板里跑起来、存盘就重新载入，下断点调试，跑测试，打包。English: [README.en.md](README.en.md)。

> 状态：开发机上（RHEL 8，Node.js 24）走通。Kario Studio 的端到端测试（`ide/vscode`，`npm run e2e`）在 VSCodium 里打开它，走 §3、§4、§6：每种形态出图、存盘后重画、写调试配置、按 F5 停在断点上。§5 的存盘重新载入用脚本量过，§7、§8 在命令行跑过。**未上真机**。

## 1. 这个应用

记下每本书读到了第几页。

| 页 | 有什么 |
|----|--------|
| 书单（`Main`） | 每本书一行，右边是进度（百分比或「页/页」，读完的写「读完」）；最后一行是几本、读完几本；右软键「添加」 |
| 一本书（`BookPage`） | 作者、封面（拍过的话）、进度条、还剩几页；输入框里填读到第几页，OK 键「记下」；选项里有编辑、读完了、拍封面、删除 |
| 表单（`EditPage`） | 书名、作者、页数（数字键盘）；按了保存才说哪里不对：书名不能空、至多 80 个字，页数是 1 到 20000 的整数、不能少于已经读到的页 |
| 设置（`SettingsPage`） | 排序（最近读的、书名、进度）、开关「显示读完的书」（和系统设置里的开关一样）、进度用百分比还是页数、删掉所有书 |

书单和设置在存储里（`state(…, { store })`），关掉应用还在；表单里输到一半的东西和显示着的问题交给墓碑（`state(…, { save })`），应用被系统结束、或者存盘重新载入时，回到原来的页、原样带回来。拍封面用系统的相机（`camera.capture`），清单里只申请这一个权限，用途写「拍书的封面」，隐私标签写照片只留在手机上。界面文字有简体、繁体、英文、西班牙文。

| 文件 | 是什么 |
|------|--------|
| `manifest.json` | 清单：权限 `camera` 和它的用途、隐私标签、各语言的名字和描述、图标 |
| `src/main.ts` | 四页、状态、动作 |
| `src/books.ts` | 规则：检查表单、排序、进度，没有界面，测试直接调它 |
| `src/previews.ts` | 预览：页面配上示例状态（§3）；`kario build` 不打包它 |
| `src/locale/*.json` | 简体、繁体、西班牙文的译文（英文是原文） |
| `test/*.test.ts` | `kario test` 的 13 个用例（§7） |
| `.vscode/` | `launch.json`、`tasks.json` 是「Kario: Add a Debug Configuration」写的样子（§6）；`settings.json` 定下每种形态预览画在哪些机型上（§3） |
| `icon.png` | 图标（`tools/icons.py` 画的） |
| `shots/` | 这份说明里的截图（§10） |

## 2. 打开文件夹

先照 [35](../../docs/35-quickstart.md) §2 装好 Kario Studio，`make build`、`make paint`（`kario` 命令和渲染器）。然后「文件 › 打开文件夹」打开 `examples/studio-tour`：有 `manifest.json` 和 `src/main.ts`，Studio 就认它是一个 Kario 项目。

`tsconfig.json` 的 `paths` 指向这棵树的 `sdk/ts`，编辑器靠它认出 `@kario/ui` 的类型、给补全。把文件夹拷到别处时改这三行，指向那里能找到的 `sdk/ts`；不改的话编、跑都不受影响（`kario` 自己带着 SDK），但「问题」面板里一片红，按 F5 时 VS Code 会先问一句要不要照样调试（§6）。

## 3. 在每种形态上预览视图

命令面板（Ctrl+Shift+P）里「Kario: Preview the Views on Every Form Factor」。Studio 跑 `kario preview -json`，`src/previews.ts` 里起了名的页面不跑应用就出图，显示在编辑器旁边的面板里。画在哪些机型上由 `.vscode/settings.json` 定：

```jsonc
"kario.previewDevices": "bar-t9,bar-qwerty,communicator,bar-t9:1080x2180@4.5",
"kario.previewSkus": "ref-flip-qcm6490-4g"
```

三种形态、一块触屏手机大小的屏幕（一加 6T 的 1080×2180、4.5 倍），加一款翻盖机的 SKU。两个设置都空着时是三种形态。五个预览乘五个机型，25 张图，开发机上 1.35–1.86 秒（编应用也在里面）。图在 `.kario/preview/<机型>/<预览>.png`；触屏那个的目录是 `bar-t9_1080x2180_4.5`（`:`、`@` 换成了 `_`，Windows 上也建得出来）。

```ts
preview("list-empty", Main, { state: () => given([]) });
preview("list-full", Main, { state: () => given(sample) });
preview("detail", BookPage, { params: { id: "b2" }, state: () => given(sample) });
preview("form-error", EditPage, { params: { id: "" }, state: () => { given(sample); fill({ title: "", author: "Ursula K. Le Guin", pages: "3OO" }); tried.set(true); } });
preview("large-text", Main, { largeText: true, state: () => given(sample) });
```

| 预览 | 画的是 |
|------|--------|
| `list-empty` | 还没有书的书单：一句话告诉用户按右软键添加 |
| `list-full` | 五本书的书单 |
| `detail` | 《白鲸》读到 212 页 |
| `form-error` | 按了保存的表单：书名空着，页数写成了「3OO」（字母 O） |
| `large-text` | 系统设置里开了大字号的书单（`largeText: true`） |

预览一个接一个跑，状态不会自动复原，所以每个预览先用 `given()` 把页面读到的状态都设好。页面和状态要从 `main.ts` 导出，预览才拿得到。

书单在九宫格直板、全键盘直板、横屏的商务机和触屏大小的屏幕上：

![九宫格](shots/list-full.png) ![全键盘](shots/qwerty-list-full.png) ![横屏](shots/communicator-list-full.png) ![触屏大小](shots/touch-list-full.png)

一本书、出错的表单、大字号：

![一本书](shots/detail.png) ![出错的表单](shots/form-error.png) ![大字号](shots/large-text.png)

大字号那张里最后一行被软键栏挡住了一半：字大了，一屏放下的就少了，这正是这种预览要让你看到的。

预览默认用英文画（截图用的是简体中文）：设置 `kario.language` 选 `zh-Hans` 就换成中文。

## 4. 改一处，预览跟着重画

`src/` 下的任何文件存盘，面板里的图就重画，开发机上从存盘到 25 张都画完约 1.1–1.3 秒。

**改一个字**：`src/main.ts` 里书单的标题 `title: tr("Reading")` 改成 `tr("My reading")`，存盘，英文的图上标题跟着变。界面是中文时改 `src/locale/zh-Hans.json` 里 `"Reading"` 的译文，它也在 `src/` 下，存盘一样重画。新写的英文原文要在 `src/locale` 的三个文件里都补上译文，不然中文、西班牙文界面上显示英文（`scripts/i18n-check.py` 列出缺的）。

**改颜色和布局**：书单最后那行「共 5 本 · 读完 1 本」挪到书单上面，颜色从暗灰（`dim`）换成表示好消息的绿色（`ok`）：

```diff
     body: all.length
       ? [
+          Text(tr("Books: %d · finished: %d", all.length, done), { style: "ok" }),
           List(shown(all, s), (b) =>
             …
           ),
-          Text(tr("Books: %d · finished: %d", all.length, done), { style: "dim" }),
         ]
```

存盘以后：

![改之前](shots/list-full.png) ![改之后](shots/list-full-edited.png)

KarioUI 里的颜色是语义的样式（`dim`、`ok`、`warn`、`big`），不是色值：样式是什么颜色由系统定。

## 5. 在预览面板里运行，存盘就重新载入

「Kario: Run in the Preview Panel」：Studio 跑 `kario run -preview 地址 -watch`，应用在开发机的 Shell 里跑起来，像素界面显示在面板里。机型是状态栏上选的那个（「Kario: Choose the Device」，默认九宫格直板）。点一下面板，键盘就是手机的键：方向键，Enter 是 OK，Esc 返回，Tab 或 F1 是选项，F2 是右软键，字母和数字直接输入。

试一下：F2「添加」，输入书名，↓↓ 到页数，输入 `3OO`，F2「保存」：表单说页数不对。这时把 `src/main.ts` 里表单的标题 `tr("New book")` 改个字存盘：

- 「输出」面板的 Kario 里多一行 `kario run: built again (main.js 18.2 KB), restarting the app`；
- 约 0.7 秒后面板上是新的标题，还在表单上，输入的书名、`3OO`、出错的那行字和焦点都在；
- 书单（存储）不受影响；停掉再「Run in the Preview Panel」也还在（存储在开发机的 `~/.local/state/phone-sim/state/apps/com.example.studiotour/`）。

编不过时旧的接着跑，错误写在「输出」面板的 Kario 里（`kario run: the build failed, the app runs on unchanged`）。

重新载入是重启应用的进程：Shell 先让应用把页面栈和要交给墓碑的状态交出来，再结束它、用新编的版本起来，回到原来的页。回得来的：页面栈和页面参数、`save` 的状态、焦点、存储。回不来的：没写 `store`、`save` 的状态（重新取初值）、还在等的能力调用（比如正在拍的照片）、定时器。想让哪个状态熬过存盘，就给它一个 `save` 的名字，像表单的 `draft`。

这一步以前有个坑，这次修了：两次存盘隔 1.5 秒左右时，上一次重新载入的计时器会在新进程交出状态之前结束它，应用回到书单、表单里的东西没了。现在计时器只结束它当初等的那个进程（[29](../../docs/29-app-development.md) §5.2）。

## 6. 下断点调试

两种开法：

- 命令「Kario: Debug (Node.js)」：和预览面板一样跑起来，加上 `-inspect`，VS Code 自带的 Node.js 调试器附加上去，画面照样在面板里。
- 按 F5：用 `.vscode/launch.json` 里的「Kario: attach to the app」，它先跑 `tasks.json` 里的任务 `kario: debug`（`kario run … -inspect 127.0.0.1:9229 -brk`），等到 `PHONE-PREVIEW:` 那行再附加。画面在那行的地址上（浏览器或 VS Code 的 Simple Browser 里打开）。

这两个文件就是「Kario: Add a Debug Configuration」写出来的样子（`ide/vscode/test/examples.test.ts` 核对）。任务跑的是 `PATH` 里的 `kario`（`make install-kario` 放进 `~/.local/bin` 的那个）；设置 `kario.cli` 指向别处时，再跑一次「Add a Debug Configuration」，它照设置重写。

在 `src/main.ts` 书单那页的 `const done = all.filter(finished).length;` 一行下断点，F5：页面一画就停在这一行，鼠标停在 `all` 上看得到书单，调试控制台里能求值 `all.length`，F5 接着跑。开着存盘重新载入时，存盘后应用重启，`launch.json` 里的 `"restart": true` 是让调试器再附加到新进程上（这一点**未验证**）。「问题」面板里有 TypeScript 的错时，VS Code 按 F5 先问要不要照样调试（§2）。

这一步以前按 F5 只弹出一句「任务没有结束、也没有问题匹配器」：Studio 写的 `tasks.json` 里，后台任务的开始模式写错了键名（`activesBegin`，应该是 `beginsPattern`），VS Code 不认这个匹配器。这次改了，端到端测试按 F5 停在上面那一行、在那一帧里求值。

真机上调试用「Kario: Debug on the Phone (Developer Mode)」（[29](../../docs/29-app-development.md) §5.5）；这个示例**未上真机**。

## 7. 跑测试

「Kario: Run Tests」在终端里跑 `kario test`：`test/books.test.ts` 的 5 个用例测规则，`test/app.test.ts` 的 8 个用例对着假 Shell 按键走流程（第一本书和表单的检查、记下读到的页、编辑、删除和确认、设置和重启后还在、存盘重新载入那样的重启带回表单、假相机拍封面、西班牙文和中文），开发机上约 1 秒：

```
✔ a restart (kario run -watch on save) brings the form back as it was (20.165996ms)
✔ the cover: the system's camera takes it, the book keeps its id; a no is quiet (13.470051ms)
…
ℹ tests 13
ℹ pass 13
```

用例怎么写见 [34](../../docs/34-app-tutorial.md) §9。

## 8. 打包

「Kario: Package (.phoneapp)」跑 `kario package`，写出 `build/com.example.studiotour-1.0.phoneapp`，旁边是符号文件 `.phonesym`（源码映射，交给商店、不上手机）。签名用设置 `kario.signing.devStore` 的开发商店（开发者模式的手机认），或者 `kario.signing.key`、`kario.signing.cert` 的开发者密钥和商店发的证书。开发商店放在项目外面（比如 `~/devstore`）；密钥别进 git，`.gitignore` 里已经有 `dev.key`。命令行上是：

```bash
kario package -devstore ~/devstore -o studio-tour.phoneapp examples/studio-tour
```

包里只有编出来的东西：`main.js`（压缩后 11.5 KB）、清单、三份译文、图标，共 32 KB；`src/previews.ts`、测试、这份说明和截图都不在里面。清单里的权限、用途、隐私标签用「Kario: Edit the Manifest」的表单看和改；上架见 [34](../../docs/34-app-tutorial.md) §11。

## 9. 量出来的时间和限制

开发机（48 核，RHEL 8，Node.js 24）上：

| 做什么 | 从存盘到 | 时间 |
|--------|----------|------|
| 每种形态预览视图（5 个机型，25 张） | Studio 里 bar-t9 的图画完（端到端测试，4 次） | 1.06–1.29 秒 |
| 同上，只跑 `kario preview -json` | 命令结束 | 1.35–1.86 秒（这次改动以前 12.6–14.4 秒） |
| 预览视图（缺省三种形态，15 张） | 命令结束 | 1.25–1.29 秒（以前 7.6–9.0 秒） |
| 在预览面板里运行（`-watch`） | 面板上出新帧 | 0.60–0.83 秒，中位 0.68 秒（12 次存盘） |

视图预览快了是因为这次让几个机型同时画（至多处理器数的一半），画之前也不再等 Shell 的开机动画。预览面板里那 0.7 秒里有：每 300 ms 看一次文件、等 300 ms 写完、重新编、重启应用。

限制：

- 翻盖机的 SKU 画出来和九宫格直板一样：模拟器不画外屏。
- 没有触屏手机的 SKU（`kario skus` 里没有）。`bar-t9:1080x2180@4.5` 只是屏幕的大小和密度，键还是九宫格和软键，触摸不模拟。
- 像素渲染器不画进度条右边的文字（`Progress` 的 `trailing`，文字界面画），所以这个应用没用它。
- 视图预览只在 Node 下求值、只出静态图；在 kario-jsrt 下求值**未实现**。
- 截图状态栏上的时间是出图那一刻的。
- **未上真机**。

## 10. 重新出截图

```bash
make build paint
scripts/studio-tour-shots.sh
```

脚本把示例拷到临时目录，用 `kario preview` 按简体中文和英文各画一遍，照 §4 改了再画书单，用 `tools/pngshrink` 缩成一半、16 色，写进 `shots/`（中文的 `名字.png`，英文的 `名字.en.png`），每张几 KB。
