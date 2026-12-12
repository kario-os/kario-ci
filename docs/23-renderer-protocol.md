# 渲染器协议（phone.frame/1）：可替换的像素界面

> 像素渲染器是一个**可替换的插槽**。有两个渲染器，都在 kario 里：自研的 phone-paint（Apache-2.0）是设备上的渲染器；phone-gui（Slint，GPL-3.0-only）用来对照它，不进设备镜像（§10）。本文是 Shell 和渲染器之间的协议规范，社区写自己的渲染器也按它。
>
> 状态：协议 v1、握手、版本检查、增量帧（`patch`）、排版回报（`layout`）、媒体帧经共享内存直通（`shm`）、镜像里的插槽、两个渲染器（都有动效）、渲染器沙箱、看门狗、许可证检查、刷新率（`rate`、`motion`，phone-paint）已实现；phone-paint 可选的 GPU 合成（`gpu`）在 QEMU 上用软件 GPU 验证过（[42](42-gpu-rendering.md) §7），可选的在 GPU 上栅格化在开发机的 llvmpipe 上验证过，这两样 2026-11-28 在一加 6T 上跑过（报告 009：`composing with FD630`，[39](39-oneplus-6t.md) §8.1）；2026-11-29 的改动（[42](42-gpu-rendering.md) §4.4）和真机上切换刷新率**未上真机**。设置 › 辅助功能的高对比度文字、粗体文字、颜色反转和校正、放大（帧里的字段，§4）和按键的计时（`keys` 消息，§3）2026-11-21 实现，phone-paint 处理（颜色滤镜和放大只在 CPU 路径上，§4），单元测试 ✓，**未上真机**；phone-gui 不处理（**未实现**）。触摸屏（功能 `touch`、消息 `touch`，§2、§3）2026-11-25 实现：phone-paint 读有触摸屏的 SKU 的触摸屏，跟着一根手指，把它放到画面上、说按在什么上，Shell 换成按键（[10](10-keyboard-interaction-model.md) §2.1）；单元测试 ✓，QEMU 上 ✓（virtio 多点触摸设备：画面板的 phone-paint 读它，`make yocto-gui`；开机自测的两个触摸用例），一加 6T 上 ✓（报告 007、008：读 Synaptics S3706B，拖动、左右划、从左边缘划返回、长按）；phone-gui 不读触摸屏（**未实现**）。翻盖的盖子（`device` 的 `lid`、功能 `lid`、消息 `lid`，§2、§3）2026-11-27 实现：phone-paint 读 SKU 说的合盖开关，Shell 照它熄灭、点亮内屏（[24](24-sku-framework.md) §9.10.8）；Rust、Go 单元测试 ✓，开发机的自测用例 ✓（脚本模拟盖子），**未上真机**；phone-gui 不读它（**未实现**）。排版回报的帧号（`layout` 的 `n`，§3）2026-11-27 实现：phone-paint 报它，声明了 `touch` 时每排好一帧都发 `layout`；自测的触摸步骤按它等屏幕上那一帧的排版；Go、Rust 单元测试 ✓，开发机的像素自测 ✓；phone-gui 不报（**未实现**，Shell 对它照旧等到一阵子没有新的排版来）。工厂模式的整屏测试图案（帧的 `pattern`、功能 `pattern`，§2、§4）2026-11-27 实现：phone-paint 画它，Rust 单元测试 ✓，开发机的自测用例 ✓，**未上真机**；phone-gui 2026-11-28 也画它，格线和格子落在和 phone-paint 一样的面板像素上（Rust 测试 ✓，开发机上两边的图案逐像素相同，**未上真机**）。帧的界面语言（`lang`，§4）2026-11-29 实现：phone-paint 按它选汉字的写法（简体、台湾繁体、香港繁体：Noto Sans CJK 的 SC、TC、HK 三个面，在镜像已有的同一个字体文件里），Rust、Go 单元测试 ✓，**未上真机**；phone-gui 不读它（**未实现**）。Shell 放给无头渲染器的触摸带它在手势里的时间（`touch` 的 `ms`，§3）、过渡动画走着时手指落下让它停下（§2 的 `drag`）2026-11-30 实现：Go、Rust 单元测试 ✓，后一条在 phone-paint 画面板时**未上真机**。卡住的渲染器的看门狗（功能 `alive`、两个方向的消息 `alive`，§1、§2、§3）2026-11-30 实现：phone-paint 从帧循环回答，Go、Rust 单元测试 ✓，**未上真机**；phone-gui 不声明（**未实现**，Shell 对它照旧只管退出）。视频帧当 dmabuf（`dmabuf`，§4.3）：共享内存的视频表面经 udmabuf 导出、Shell 转交、phone-paint 的 GPU 路径导入（2026-12-12），**未上真机**；硬件解码器、相机的 dmabuf **未实现**（§9）。

## 0. 为什么是一份协议，而不是一个库

| 要求 | 做法 |
|------|------|
| 平台开源，渲染器可以闭源 | 渲染器是**独立程序**，由 Shell 启动，两边只通过本协议交换 JSON 行（标准输入、标准输出）。不链接、不共享库，许可证互不影响（§8） |
| 换渲染器，行为不变 | 焦点、导航、菜单、权限、输入法这些语义全在 Shell。渲染器只做两件事：把帧画出来，把按键交回去。所以同一套自测换个渲染器照样要通过（§6） |
| 不被某个工具包绑住 | 帧里只有语义（标题、条目、输入框、宫格、浮层），没有 Slint 的概念。平台代码不能依赖渲染器是怎么写的 |

渲染器是**受信任的系统组件**：它能看到屏幕上的一切，包括付款码这类安全画面。所以它以系统身份运行，不是应用；安全画面的规则见 §5。

## 1. 进程与传输

- 启动：`phone-shell --gui <程序>`。`--gui auto` 表示镜像里的插槽 `<前缀>/lib/phone/renderer`，它是一个指向实际渲染器的链接。
- Shell → 渲染器：标准输入，每行一条 JSON 消息。
- 渲染器 → Shell：标准输出，每行一条 JSON 消息。
- 标准错误：日志，Shell 写进运行目录的 `gui.log`（设备模式下同时打到控制台）。
- 测试时 Shell 会加参数 `--headless --snap-dir <目录>`：不接显示设备，在内存里画，按要求写 PNG。其他参数由渲染器自己定义。
- 帧里会出现文件路径：应用图标的 PNG。渲染器直接读这些文件。图标来自应用包，所以读之前必须检查大小（≤ 512 KB）和尺寸（≤ 256×256）。相册缩略图和壁纸不给路径：声明了 `shm` 的渲染器从共享内存取（§4.2），其他渲染器的像素直接放在帧里（`pixels`）。
- **Shell 监管渲染器**：渲染器退出（崩溃、被内核结束）后，Shell 重新启动它并发一帧完整的画面；状态全在 Shell，什么也不丢。一分钟内崩溃 3 次，就换到备用渲染器 `<前缀>/lib/phone/renderer-fallback`（装了的话；`--gui-fallback` 可指定），没有备用就放慢节奏继续重启（`shell/watchdog.go`）。
- **卡住的渲染器也重启**（声明了 `alive` 的渲染器，`shell/paintwatch.go`）：帧循环卡住的渲染器（GPU 的等待一直不返回、一步一直走不完、进程被停下）不退出，面板停在最后一帧，整个进程停下时按键也到不了 Shell。Shell 手里没有未回答的询问时，每 5 秒让事件循环发一条 `alive`，渲染器从画帧的循环里回答，不从读输入的线程回答（帧循环卡住时那个线程照样跑）。一条询问 20 秒没回答，或者 Shell 写给它的一行 20 秒没被收下，Shell 记一行日志（`renderer: has not answered for …`，带每个线程的名字、状态和 `wchan`），用 SIGKILL 结束它（停下的进程也结束得了），再照上一条重启、补发整帧，算一次崩溃。Shell 自己没读它的回答时（读线程在等不转的事件循环收消息）不算渲染器的：那归 Shell 循环的看门狗（systemd 的 `WatchdogSec=60s`，[40](40-testing.md) §6）。时间是单调时钟的，挂起不算。不用 systemd 的看门狗，因为渲染器在 Shell 的服务里，一个服务只有一个看门狗计时器，渲染器喂狗会把卡住的 Shell 也遮住。时限：渲染器循环里最慢的正常一步不到 1 秒（翻页最多等 0.5 秒，点亮面板约 170 ms，[42](42-gpu-rendering.md) §4.4）；冷启动、GPU 初始化在 `ready` 之前，归启动时等 `ready` 的 10 秒管，不算在这里。20 秒是它的 20 倍以上，挤着的 CPU 上慢的渲染器不会被当成卡住；最晚 25 秒（20 秒加一次 5 秒的询问间隔）结束它，比 Shell 的 60 秒短，渲染器卡住不会让 systemd 重启 Shell。模拟器上一帧要一分钟上下的渲染器（QEMU 里经 softpipe 的 GPU 路径：一帧约 30 秒，第一帧超过 55 秒）照这个时限第一帧就被结束，Shell 从此在 CPU 上画（`shell/gpuguard.go`）：给 Shell 的环境变量 `PHONE_PAINT_STUCK=<秒>` 把等回答的时限放长（只放长，不缩短），这时 Shell 的事件循环照常转，systemd 不会重启它；渲染器不收的写会卡住事件循环，它的时限也跟着放长，但最多到 systemd 看门狗减两次询问间隔（60 秒：亮屏 50 秒，熄屏 30 秒）。`yocto/qemu-gui-gpu.sh` 每次开机都给 300（[42](42-gpu-rendering.md) §7.1）。

## 2. 握手与版本

Shell 先发 `hello`：

```json
{"t": "hello", "proto": "phone.frame/1", "device": {"id": "bar-t9", "keypad": "t9", "width": 480, "height": 640, "scale": 2}}
```

全键盘的 SKU 在 `device` 里另带 `fn`：Fn 层，按键自己的字符到按住 Fn 时打出的字符（`{"w": "1", ".": "0", ...}`，来自键盘配置的 `[fn]` 表，[24](24-sku-framework.md) §1）。读键盘的渲染器按诺基亚的习惯处理 Fn：按住时、点一下以后的下一个键、快速点两下锁定以后的每个键都打出 Fn 层的字符，再点一下解锁；状态变了就报给 Shell（§3 的 `fn-once`、`fn-lock`、`fn-off`），Shell 在状态栏显示。Shift 一样：按住时大写，点一下只管下一个字母，快速点两下锁定大写（`shift-once`、`shift-lock`、`shift-off`）。有 Fn 层字符的键不连发：按下时照常报字母，按住 600 ms 时再报一次长按，带 `retype`（这个字母按下时已经报过），由 Shell 换成 Fn 层的字符（文字框里，诺基亚 E71 的另一种出数字的办法）。键盘配置没有 Ctrl 键时 `device` 另带 `ctrl`：哪个组合当 Ctrl 用（`"fn+sym"`：先按 Fn + Sym，下一个键就是 Ctrl + 这个键，照 E71）。编辑文字的组合键由渲染器翻成键名报给 Shell（§3；各键做什么见 [18](18-nokia-form-factors.md) §4.2）。phone-paint 这样做，phone-gui 不处理 Fn 层和这些组合（**未实现**）。自带键盘的整机（KaiOS 一类的矩阵键盘）的 `device` 另带 `keymap`：这台手机报的键码 → 读成的键码（`{"139": 59, "2": 513}`：`KEY_MENU` 当 `KEY_F1`，`KEY_1` 当 `KEY_NUMERIC_1`，来自板子的 `[keymap]`，[24](24-sku-framework.md) §7.4）；读键盘的渲染器先查它再照常处理，表里没有的键码照原样读，有表里任何一个键的输入设备都当键盘。phone-paint 这样做，phone-gui 不读它（**未实现**）。显示屏有触摸屏的 SKU（`sku.json` 的 `touch`，[24](24-sku-framework.md) §7.4）的 `device` 另带 `touch: true`：读输入设备的渲染器这时才读触摸屏（§3 的 `touch`）；没有它时触摸屏既不当键盘、也不当鼠标（QEMU 的多点触摸设备报 `BTN_LEFT`），不读。屏幕的模式比形态尺寸大时（开发板接 HDMI 显示器），phone-paint 仍按形态尺寸画，放在屏幕正中。板子在 `sku.json` 里写了 GPU 的做法时，`device` 另带 `gpu`（没设 `PHONE_PAINT_GPU` 时 phone-paint 默认走哪条路：`compose`、`raster`，没有就是 CPU）和 `gpu_render`（显示设备不能渲染时 GPU 的 render node 的内核驱动名），见 [42](42-gpu-rendering.md) §3、§4；phone-gui 不读（**未实现**）。

有硬件声音开关的 SKU（`sku.json` 的 `sound_switch`，[24](24-sku-framework.md) §7.4）在 `device` 里另带 `sound_switch`：开关的输入设备名（一加 6T 是 `"Alert slider"`）。读输入设备的渲染器打开这个名字、报 `ABS_SND_PROFILE`（三档的滑块）或开关 `SW_MUTE_DEVICE`（两档的静音开关：置位是 `silent`，否则 `ring`）的设备，不当键盘：启动时用 `EVIOCGABS` 或 `EVIOCGSW` 读它在哪一档，之后每拨一下，发 `sound_switch`（§3）给 Shell；它不算 `input` 里的设备（phone-paint 的 `paint/src/sound_switch.rs`，Rust 单元测试 ✓，一加 6T 上 ✓，报告 008；phone-gui 不读它）。不认识这个字段的渲染器不读开关，Shell 照旧按「静音模式」的设置（[20](20-audio.md) §4.1）。

翻盖手机的 SKU（`sku.json` 的 `lid`，[24](24-sku-framework.md) §9.10.8）在 `device` 里另带 `lid`：合盖开关（霍尔开关）的输入设备名（`ref-flip-qcm6490-4g` 是 `"Lid"`，板子自己的一个 gpio-keys 设备）。读输入设备的渲染器打开这个名字、报开关 `SW_LID` 的设备，不当键盘，在 `ready` 里声明 `lid`：启动时用 `EVIOCGSW` 读盖子合着没有，之后每动一下，发 `lid`（§3）给 Shell；读不了、设备没了（合着的时候）时报开着，因为 Shell 合盖时不算键盘的键，没人告诉它就一直不算了；它不算 `input` 里的设备（phone-paint 的 `paint/src/lid.rs`，Rust 单元测试 ✓，**未上真机**；phone-gui 不读它）。不认识这个字段的渲染器不读盖子、不声明 `lid`，Shell 就当盖子开着。

读键盘的渲染器按 Shell 的 `keys` 消息（§3，设置 › 辅助功能）给按键计时：按住的键由渲染器自己重复（重复延迟、每秒几次，0 是不重复；内核自己的重复丢掉，所以没有自动重复的键盘也会重复），长按到了时间就报，不管这个键重复不重复（九宫格的数字、带 Fn 层字符的字母、挂断键、Backspace 的删词）；慢速键：按住这么久才算按下，之前松开的当没按过；粘滞键：Shift 在任何键盘上都像诺基亚的那样点一下管下一个字母、点两下锁定（没有 Fn 层的 USB 键盘也一样，Shift 点一下再按方向键是选字），Ctrl、Alt 点一下管下一个键。Alt + 一个键（或粘滞键时先点 Alt）报这个键的长按（`long`），和终端里一样；Alt + Backspace 是按住的 Backspace。电源键的长按按 `keys` 的 `power_long`：长按的时间，但不短于 500 ms。两个音量键按成一对是辅助功能快捷方式（安卓的做法，2026-12-05）：一个音量键单独按下时等 150 ms 看另一个来不来（安卓 KeyCombinationManager 的 150 ms），没来才调一格音量（这之前松开就在松开时调）；150 ms 内另一个也按下就是一对，两个都不调音量、重复也不调，直到两个都松开；一对一起按住到长按的时间报 `a11y` 带 `long`（屏幕阅读器读焦点），按住 3 秒报 `a11y`（快捷方式），各报一次，先松开一个就不再报；不到 3 秒松开什么也不报（握着手机按到音量键中间的那一下不再打开放大，[28](28-battery.md) §7「放大镜和电源菜单」）；过了 150 ms 才按下的第二个照常调音量，不成对。phone-paint 这样做（`paint/src/keygate.rs`、`kms.rs`），**未上真机**；phone-gui 不处理 `keys`（**未实现**）。

渲染器回 `ready`：

```json
{"t": "ready", "proto": "phone.frame/1",
 "renderer": {"name": "phone-paint", "version": "0.1.0", "license": "Apache-2.0", "toolkit": "tiny-skia + ab_glyph"},
 "features": ["snap", "images"],
 "display": {"width": 480, "height": 640, "scale": 2}}
```

版本规则：
- `proto` 是 `phone.frame/<主版本>[.<次版本>]`。两边说同一个主版本：Shell 在 `hello` 里给出它说的，渲染器在 `ready` 的 `proto` 里说它选了哪个，此后两边都按它说。Shell 只说一个主版本时（现在，`phone.frame/1`）`hello` 只带 `proto`；换主版本的过渡期里 Shell 同时说前一个主版本，至少一个发布版，`hello` 的 `proto` 写其中最老的（不会协商的渲染器只看它），`protos` 从新到旧列出全部：`{"proto": "phone.frame/1", "protos": ["phone.frame/2", "phone.frame/1"]}`。说得了几个主版本的渲染器取 `protos` 里它说的最新的一个；只说一个的看 `proto`（或 `protos`）里有没有它，没有就以退出码 3 退出。`ready` 的主版本不是 Shell 说的，Shell 拒绝启动并报出双方的版本（`renderer speaks phone.frame/3, this shell speaks phone.frame/2 and phone.frame/1`）。
- 说旧主版本的渲染器：Shell 把发给它的每一行从自己的形式转成那个主版本的，把它发来的每一行转回来（`shell/gui.go` 的 `frameVersions` 里那一项的 `out`、`in`，可以用 `ui.ProtoForm` 的改名规则：消息类型和顶层字段改名，和 [22](22-developer-api.md) §2.1 的一样），转不了的行丢掉并记日志。帧里面的字段（`patch` 的路径也是）和侧通道（§4.2）上的消息改了，要另写代码（**未实现**，还没有这样的变化）。过渡期过了，从 `frameVersions` 去掉旧的一项。
- 到现在只有 `phone.frame/1` 一个主版本，phone-paint 和 phone-gui 只说它、只看 `proto`。机制在开发机上用一个只在测试里编出来的 `phone.frame/0` 走过（`display` 叫 `screen`、`quit` 叫 `bye`，`TestRendererMajors`）。
- 次版本只加东西：新字段都是可选的，新消息类型对方不认识就忽略。双方都要忽略不认识的字段和消息。触摸屏（2026-11-25）就是这样加进 `phone.frame/1` 的：`device` 的 `touch`、`layout` 的 `top`、`input` 的 `touchscreen` 和两个方向的 `touch` 消息都是新加的；不认识它们的 Shell 不在 `device` 里写 `touch`，渲染器就不读触摸屏，也不给它发 `touch`；不认识它们的渲染器不声明 `touch`，Shell 就不发也不听 `touch`；两边照旧只有按键。输入到上屏的计时（2026-11-26，§3.1）也是这样加的（[22](22-developer-api.md) §2.1 的规则：只加可选的字段、能力和消息，不改名、不改含义）：功能 `latency`、`hello` 的 `stats`、`key` 和 `touch` 的 `in`、`frame` 和 `patch` 顶层的 `in` 和 `start`、`shown` 和 `stats` 两种消息；不认识它们的 Shell 不发 `in`、`start`、`stats`，也不听 `shown`，渲染器报来的 `in` 是它不认识的字段，照样忽略；不声明 `latency` 的渲染器不带 `in`，Shell 就什么都不加。翻盖的盖子（2026-11-27）也是这样加的：`device` 的 `lid`、功能 `lid`、消息 `lid` 和它的字段 `shut` 都是新加的；不认识它们的 Shell 不在 `device` 里写 `lid`，渲染器就不读盖子、不发 `lid`（发了也是 Shell 不认识的消息，照样忽略）；不认识它们的渲染器不声明 `lid`，Shell 就当盖子开着（这样的渲染器启动时，之前当作合着的也算开了），按键照常；只有声明了 `lid` 的渲染器报的 `lid` Shell 才听。排版回报的帧号（2026-11-27）也是这样加的：`layout` 的 `n` 是新加的，声明了 `touch` 的渲染器每排好一帧都发 `layout`，几何没变也发。不认识它的 Shell 忽略 `n`，多来的 `layout` 几何和上一条一样，照样收下；不带 `n` 的渲染器（phone-gui、以前的 phone-paint），Shell 照旧猜它排好了没有：等到一阵子（150 ms，乘自测放慢的倍数）没有新的 `layout` 来，最多等这一阵子的十倍，排版里九宫格的键和 Shell 显示的九宫格对不上（一边有、一边没有）时接着等。触摸带设备号（2026-11-27）也是这样加的：`touch` 的 `dev` 是新加的可选字段；不认识它的 Shell 照样忽略；不带它的渲染器的触摸 Shell 都当机身触摸屏的，什么都不拦，和以前一样。工厂模式的测试图案（2026-11-27）也是这样加的：帧的 `pattern` 和功能 `pattern` 都是新加的；不认识它们的 Shell 不发 `pattern`；不认识它的渲染器忽略这个成员，照旧画帧里别的（工厂画面的说明），不声明 `pattern`，Shell 就跳过要它的屏幕检查，记下原因。跟着手指的拖动（2026-11-29，[37](37-motion.md) §5 第 12 条）也是这样加的：功能 `drag`、帧的 `drag`（`back`、`side`、`scroll`、`done`）、消息 `drag`（`kind`、`phase`、`n`、`screen`、`dir`、`offset`）和 `touch` 的 `caught` 都是新加的；不认识它们的 Shell 不发 `drag`，渲染器就什么都不自己拖，照旧把每一报 `touch` 交给 Shell（发来的 `drag` 和 `caught` 是 Shell 不认识的，照样忽略）；不认识它们的渲染器不声明 `drag`，Shell 就不在帧里写 `drag`、不听 `drag`，照旧自己认出划动和拖动、换成按键，松手以后才动。帧的 `lang`（2026-11-29）也是这样加的：不认识它的 Shell 不发它，phone-paint 就照它启动时的 `PHONE_LANG`（Shell 启动渲染器时给它，换语言时重启渲染器）选写法，`PHONE_LANG` 也没有时是简体，和以前一样；不认识它的渲染器忽略这个成员，照旧用它那一套写法画。无头时 Shell 发的 `touch` 的 `ms`（2026-11-30）也是这样加的：不认识它的渲染器忽略它，照旧按收到每一报的时刻跟手指；不带它的 Shell（以前的；2026-12-09 以前的 `touchscreen` 步骤也不带）发来的，渲染器也按收到的时刻。卡住的渲染器的看门狗（2026-11-30，§1）也是这样加的：不认识它的 Shell 不发 `alive`，渲染器什么都不用回；不声明 `alive` 的渲染器（phone-gui、以前的 phone-paint）Shell 不问、不因为卡住结束它，只在它退出时照旧重启。还没到的图的内嵌小图（2026-12-04，§4 的像素图的 `blur`）也是这样加的：不认识它的 Shell 不发 `blur`（应用写的 `thumb` 它也不认识，照旧什么都不画）；不认识它的渲染器只看到一张没有像素的 `w × h` 的图：以前的 phone-paint 在那里留出同样大的空位，phone-gui 当作没有图；图到了照常显示。渲染器的 GPU 时间（2026-12-09，§3.1）也是这样加的：`hello` 的 `gpu_time`、渲染器发给 Shell 的 `stats`、Shell 的 `stats` 的 `gpu` 都是新加的；不认识它们的 Shell 不在 `hello` 里写 `gpu_time`，渲染器放完 `PHONE_PAINT_PLAY` 就和以前一样马上写数字、不发 `stats`；不认识它们的渲染器不发 `stats`，Shell 的 `stats` 里多出的 `gpu` 是它不认识的字段，照样忽略。手指拖着的页面更新时留在原处的节点（2026-12-09，§4 `scroll` 的 `anchor`）也是这样加的：不认识它的 Shell 不发 `anchor`，渲染器照 `offset` 画，自己跟着手指拖着时也不挪正文，和以前一样（上面加的高度把看着的那几条推下去）；不认识它的渲染器照 `offset` 画（同样推下去），它排出来的 `offset` 就是 Shell 给的，Shell 照收，和以前一样。按键翻的页面也给 `anchor`（2026-12-12，没有 `offset`）也是这样：不给它的 Shell，渲染器照旧只让焦点留在屏上；不认识它的渲染器也是；只认识手指那一种的渲染器（2026-12-09 到 12-12 之间构建的 phone-paint，没有发布过）照 `y` 排，不再让焦点留在屏上。
- `ready` 不带 `proto` 的渲染器一律拒绝。10 秒内没有 `ready`，Shell 放弃并关掉它。
- 渲染器发的 `touch` 的 `ms`（2026-12-09，§3）也是照次版本的规则加的：不认识它的 Shell 照样忽略（phone-paint 发的是整数，以前的 Shell 读得了）；不带它的渲染器（phone-gui、以前的 phone-paint）的触摸，和落下时不带它的手指，Shell 照旧按收到每一报的时刻算点按和长按，长按时间一到就长按，不问渲染器；不声明 `alive` 的渲染器 Shell 也不问。

`renderer` 里的身份（`name`、`version`、`license`、`toolkit`）会记进 Shell 日志、「关于本机」和兼容测试报告。

`features` 是渲染器声明的能力：

| 功能 | 含义 |
|------|------|
| `snap` | 能按 `snap` 写 PNG 截图。自测和兼容测试的像素检查需要它；没有它时，截图步骤报错而不是悄悄跳过 |
| `kms` | 自己驱动显示（DRM/KMS） |
| `keys` | 自己读键盘，把按键发给 Shell；Shell 给它发 `keys` 消息（按键的计时，§3） |
| `images` | 能画 `image` 字段（像素图）和 PNG 路径 |
| `anim` | 有动效（焦点移动、浮层出现）。没有动效的渲染器照样合格 |
| `sandboxed` | 打开显示和输入设备之后已经降权：没有网络、不是 root、不能再提权（§5） |
| `landlock` | 文件访问也被 Landlock 限制在字体和图标目录（§5） |
| `seccomp` | 系统调用过滤，至少拒绝运行程序（§5） |
| `patch` | 收得了 `patch` 消息（§3）：Shell 改发增量 |
| `layout` | 每排好一帧、几何变了，就发 `layout`（§3）；也声明了 `touch` 时每排好一帧都发，几何没变也发（`n` 变了）。没有它照样合格 |
| `shm` | 从侧通道（`hello` 的 `side_fd`）收媒体表面，按帧里的 `surface` 从共享内存取像素（§4.2）。没有它，Shell 照旧把像素放进帧里 |
| `dmabuf` | 读得了排成可导入的媒体表面（`PHSURF2`，§4.3），收得了侧通道的 `surface` 消息带来的视频两格的 dmabuf，好让 GPU 导入；要和 `shm` 一起声明。有它 Shell 才向 mediad 要排成可导入的视频表面，没有它只给 RGB 的（§4.2）。phone-paint 在 GPU 合成视频（L1，视频那一层开着）、驱动导入得了（`EGL_EXT_image_dma_buf_import` 和 `GL_OES_EGL_image`）时声明（2026-12-12）；CPU 路径、L2、设了 `PHONE_PAINT_GPU_DMABUF=0` 时不声明，免得 mediad 白白转换。phone-gui 不声明 |
| `power` | 收得了 `power`：按 Shell 的意思关掉、打开面板（phone-paint 关掉 CRTC，面板驱动随之给面板和背光断电），关着时不画帧，打开时画收到的最后一帧（关着期间来的，或者关以前那一帧：Shell 的画面没变时不发新帧），整张放上面板，马上收触摸（phone-paint 2026-12-06 以前只在关着期间来过帧时才画，没来过就一直不收触摸，直到 Shell 的下一帧，[28](28-battery.md) §11「滑动卡住」）。排在一起的几个 `power` 照最后一个做、每个都回答；开关以前等正在翻的页完成（phone-paint 最多等 0.5 s），打开以后翻一页验证（[28](28-battery.md) §7） |
| `phase` | 浮层的相位（扫描线、来电和闹钟的脉动）自己按时间推进（§4 浮层的 `period`）：Shell 只发起点 0 和周期，相位走着帧不变，Shell 不为它发帧；快照画起点。没有它，Shell 照旧把当时的相位写进帧里（[37](37-motion.md) §3） |
| `mouse` | 鼠标当按键用：滚轮上下（横向滚轮左右）移动焦点，左键 OK，右键返回，中键选项。键盘和鼠标开机后插上也认（§5） |
| `pointer` | 鼠标有指针：一动就画出来，打字时隐去；指针在时左键点在正文节点上发 `tap`，点在软键栏上发对应的软键（左 `tab`、中 `enter`、右 `f2`），有浮层时发 `enter`，指针不在时左键仍是 `enter`。Shell 不需要它也照样工作 |
| `touch` | 读触摸屏（`hello` 的 `device` 带 `touch` 时）：每个触摸屏跟着第一根落下的手指，到它抬起为止，别的手指不管；把它在面板上的位置换到画面上（居中、留黑的行、转了 90° 的面板都算上），发 `touch`（§3），带上这个触摸屏的编号，落下时说按在什么上。面板关着时、放大镜开着时不报；落在画面外（留黑的行）的手指不跟，移出画面的停在边上。无头时也声明它：Shell 发来的 `touch` 当作画面大小的触摸屏上的手指，回答一样的 `touch`（自测的触摸步骤）。没有它，Shell 照旧只有按键 |
| `lid` | 读翻盖的盖子（`hello` 的 `device` 带 `lid` 时）：打开那个输入设备，启动时报一次 `lid`、之后每动一下报一次（§3）。无头时不声明。没有它，Shell 当盖子开着 |
| `timing` | `hello` 带 `timing: true` 时，每收到一帧（`frame` 或 `patch`）就回一条 `drawn`，说这一帧花了多少时间（§3）。Shell 只在录性能时间线（`kario run -profile`，[29](29-app-development.md) §3）时要；phone-paint 只在无头时有（它像真屏幕那样画一遍并计时，[37](37-motion.md) §5 的那套），画真屏幕时没有（**未实现**）。没有它照样合格 |
| `gpu` | 合成交给 GPU（phone-paint：设了 `PHONE_PAINT_GPU=1`、GLES 2 在 GPU 上能用时，或设了 `soft`，连软件光栅器也用的测试模式；[37](37-motion.md) §5 第 8 条，[42](42-gpu-rendering.md)；设 `PHONE_PAINT_GPU=raster` 时显示清单也由 GPU 画，第 10 条）。只是报告，Shell 不需要它；画面和不用 GPU 时一样，最多差 2 级 |
| `latency` | 给它报的每个输入编号、计它到上屏的时间（§3.1）：`key`、`touch` 带 `in`；Shell 在第一帧显示它效果的 `frame` 或 `patch` 里写回它，在应用第一页的帧里带 `start`；渲染器回 `shown`，收到 `stats` 时把数字写进 `hello` 的 `stats` 文件。phone-paint 画真屏幕和无头时都有（`paint/src/perf.rs`）；phone-gui 没有（**未实现**）。没有它照样合格 |
| `pattern` | 画帧的 `pattern`（§4）：整个面板（状态栏也在内）一种颜色，或者网格，代替帧里别的一切。Shell 只在工厂模式的屏幕和触摸检查里发它（[40](40-testing.md) §10）。没有它，Shell 跳过屏幕检查 |
| `alive` | 回答 Shell 的 `alive`（§3），只从画帧的循环里回答（§1 的看门狗）。phone-paint 画面板和无头时都有（2026-11-30，Rust 单元测试 ✓，**未上真机**）；phone-gui 没有（**未实现**）。没有它，Shell 不问，只在它退出时重启它 |
| `rate` | 收得了 `rate`：按 phone-displayd 选的刷新率出帧（动效每步一个面板周期，不比面板快），驱动面板的渲染器把面板切到那个刷新率的模式（同样尺寸、逐行；phone-paint 有 `gpu` 时也切，缓冲照旧），回答切到了哪个；动画开始、停下时发 `motion`（[08](08-display-adaptive-refresh.md) §3）。没有它，Shell 不发 `rate`，面板停在开机的模式 |
| `fps` | 收得了 `fps`：Shell 让它每秒最多出几帧（手机热了，[28](28-battery.md) §12）；动效的每一步隔开那么久，面板的模式照 `rate`，不切。phone-paint 画面板和无头时都有（2026-11-30，Rust 测试 `the_shells_cap_spaces_the_steps`，**未上真机**）；phone-gui 没有（**未实现**）。没有它，Shell 不发 `fps`，热了只降刷新率和亮度 |
| `digits` | 画浮层的 `digits`（§4）：要在别的设备上输入的码，大字，已输入的位标出来。phone-paint 有（2026-11-28，`paint/src/paint.rs` 的 `digits`，Rust 单元测试 ✓，**未上真机**）；phone-gui 2026-11-28 起也有（`gui/ui/phone.slint` 的 `CodeDigits`：照 phone-paint 的规则，一格一个字符，字是格宽的 0.9、最大 `Theme.headline` 的 1.5 倍，每格下面一道条，已输入的字变暗、条用 `ok` 色，不画密码位；phone-gui 的字比 phone-paint 大，横屏上页脚留下的高度不够时字跟着变小，最小是正文字号，页脚整个留在屏幕上；`gui/tests/digits.rs` 在无头模式下 ✓，**未上真机**；以前 phone-gui 不声明它，收到的码在 `lines` 的第三行，它只画前两行，码根本没画出来）。没有它，Shell 把码写成浮层的最后一行文字，已输入几位照旧用 `pin` |
| `wifi` | 画 `item` 的 `wifi`（§4）：网络的信号画成图标。phone-paint 有（2026-12-03，`paint/src/paint.rs` 的 `wifi_icon`，Rust 测试 `a_network_row_shows_its_signal` ✓，**未上真机**）；phone-gui 没有（**未实现**）。没有它，Shell 把信号写成 `trailing` 里的一格字符 |
| `memory` | 收得了 `memory`：Shell 的内存档（`fine`、`tight`、`low`）。phone-paint 有（2026-11-30）：`tight`、`low` 时立刻放掉开机后空闲时预先做好的字形轮廓和覆盖率（覆盖率 2026-12-01；[37](37-motion.md) §2.14），连同字形轮廓和覆盖率的缓存、上一帧没用的图标，堆里空着的页还给内核，预热停下；回到 `fine` 再从头预热。Go、Rust 单元测试 ✓，**未上真机**；phone-gui 不声明（**未实现**）。没有它，Shell 不发 `memory` |
| `drag` | 自己跟着手指拖（也声明了 `touch` 时；帧的 `drag`，§4；[37](37-motion.md) §5 第 12 条）：手指过了 8 个逻辑像素、往的方向上帧给了能拖的东西，它就归渲染器，不再报 `touch`，改报 `drag`（§3）。拖着的东西每个面板周期跟手指走一步，不等 Shell 的帧：从左边缘（20 个逻辑像素以内）往右拖，或从右边缘（同样宽，帧的逻辑宽度算起，2026-12-01）往左拖，这一页跟着走，下面从手指来的那一边露出 `back` 那一页；在 `side` 那张图上左右拖，旁边一张跟着进来；上下拖，正文跟着滚。松手时从手指的速度接着走：页面拖过一段（返回 24 个逻辑像素，旁边的图过半宽）或者往那边甩得够快（每秒 250 个逻辑像素以上）就过去，往回甩或者不够就弹回来；正文甩出去按摩擦慢慢停下；还在走的时候按下手指就停在那里，接着拖。过渡动画（[37](37-motion.md) §3）还在走、帧给了能拖的东西时，手指落下就让动画停在那里，新的一页停好放到面板上，再照常认手势，和落在停好的一页上一样（2026-11-30；以前动画走着时什么都不给拖：刚打开的一页上甩一下不甩，从左边缘划返回不跟手指；Rust 测试 `a_finger_on_a_page_opening_drags_it_as_settled`，**未上真机**）；帧没给能拖的东西时动画照走，手指照旧报给 Shell（它落在什么上本来就照停好的那一页说）。页面过去了才报 `commit`，Shell 这时才改一次（返回、← 或 →）；帧带回 `done` 以前渲染器留着过去以后的那张画面，最多 1 秒。phone-paint 画面板时（SKU 有触摸屏）和无头时都声明，无头时不画中间的步子：甩出去的正文一下就停在终点，松手的页面马上过去或弹回；页面只在 CPU 上合成、标准动效、没开放大镜和颜色滤镜时跟着拖，否则只拖正文（`paint/src/drag.rs`、`gesture.rs`，2026-11-29，Rust 单元测试 ✓，**未上真机**）。phone-gui 不声明（**未实现**）。没有它照样合格，Shell 照旧自己认手势 |

`display` 是渲染器**实际**驱动的面板。设备上以显示模式为准，不以设备档案为准。渲染器启动时不知道尺寸，可以先不带；知道或者变化时，再发一条 `display` 消息。Shell 的版面决定（例如宫格列数：竖屏 3 列、宽屏 5 列）随它调整。

## 3. 消息

| 方向 | `t` | 字段 | 说明 |
|------|-----|------|------|
| Shell → 渲染器 | `hello` | `proto`、`device`、`side_fd`、`timing`、`stats`、`gpu_time` | 第一条消息；`side_fd` 是渲染器继承的侧通道（§4.2）；`timing` 为 true 时要每一帧的 `drawn`（声明了 `timing` 的渲染器才回）；`stats` 是声明了 `latency` 的渲染器写数字的文件（Shell 的运行目录里的 `paint-stats.json`，§3.1；截图用的无头渲染器没有）；`gpu_time` 为 true（和 `stats` 一起带，2026-12-09）：渲染器自己发的 `stats` Shell 会回答，回答里有它的 GPU 时间（§3.1） |
| | `frame` | 见 §4；`in`、`in_t`、`start` | 完整的一帧。内容变了才发。给声明了 `latency` 的渲染器时顶层可以带 `in`、`start`（§3.1），还有 `in_t`：每个 `in` 编号对应 Shell 的四个时刻（单调时钟微秒：从渲染器读到、事件循环处理、前台应用回答（没有就是 0）、发出这一帧），渲染器把输入的时间分成几段（`shell_read`、`shell_loop`、`app`、`shell_frame`、`renderer_read`、`show`），写进 `stats` 文件的 `stages` 和 `slow`，`phone-paint --stats` 打印每段的 p95（2026-11-27；2026-11-28 在一加 6T 上打印过，报告 009） |
| | `patch` | `patch`、`in`、`start` | 增量的一帧：对上一帧的 JSON 合并补丁（RFC 7386），只发给声明了 `patch` 的渲染器（§4.1）；`in`、`start` 和 `frame` 的一样 |
| | `snap` | `name`、`echo` | 把当前画面写成 `<name>.png`，画完、动效停下后再写。`echo` 为 true 时，回复里带上渲染器手里的帧 |
| | `quit` | — | 退出。3 秒不退，Shell 结束它 |
| | `stats` | `gpu` | 现在把数字写进 `hello` 的 `stats` 文件（§3.1；`phone-shell --dump` 发它，渲染器自己发来的 `stats` 也拿它回答）。只发给声明了 `latency` 的渲染器。`gpu`（可选，2026-12-09）：Shell 从渲染器的 `/proc/<pid>/fdinfo` 读到的、内核按进程记的它的 GPU 用量（`shell/gputime.go`）：`drivers` 驱动的名字，`clients` 几个客户端（复制出来的描述符算同一个），`engines` 每个引擎忙了多少纳秒、`cycles` 每个引擎的周期数（内核给的话），都是各客户端加起来的；渲染器没有 DRM 文件（无头）或读不了时不带。渲染器把它换成这一次数字里的 `gpu_time` |
| | `alive` | `n` | 问它的帧循环还转不转（§1 的看门狗）：Shell 手里没有未回答的询问时每 5 秒一条，`n` 从 1 起数。只发给声明了 `alive` 的渲染器 |
| | `power` | `on` | 面板开（true）或关（false）：屏幕超时、按键唤醒（Shell 的屏幕管理，[11](11-platform-architecture.md)）。只发给声明了 `power` 的渲染器；Shell 一次只要一个，收到回答、再过 250 ms 才发下一个，只在面板要变时发（[28](28-battery.md) §7） |
| | `rate` | `hz` | phone-displayd 选的刷新率（[08](08-display-adaptive-refresh.md)）：变了才发，渲染器（重新）启动后再发一次。只发给声明了 `rate` 的渲染器 |
| | `memory` | `level` | Shell 的内存档（`shell/lowmem.go`：`fine`、`tight`、`low`，[17](17-app-sandbox.md) §5）：变了才发，渲染器起来时算 `fine`。只发给声明了 `memory` 的渲染器 |
| | `fps` | `max` | 每秒最多出几帧，0 是不限（Shell 的发热档到「热」时 30，[28](28-battery.md) §12）：变了才发，渲染器（重新）启动后再发一次。只发给声明了 `fps` 的渲染器 |
| | `keys` | `repeat_delay`、`repeat_rate`、`long_press`、`slow`、`sticky`、`power_long`、`power_down` | 按键怎么计时（设置 › 辅助功能，§2）：重复前按住多少毫秒、每秒重复几次（0 不重复）、长按的毫秒、慢速键的毫秒（0 关）、粘滞键、电源键长按（电源菜单）的毫秒（长按的时间，但不短于 500）。渲染器启动后发一次，改了再发；只发给声明了 `keys` 的渲染器。默认 250、30、600、0、false、600（内核的重复和以前的长按）。`power_down` 为 true（默认 false）：电源键一按下也报一次（`key` 带 `down`），按住的时间从内核记的按下时刻算，不从渲染器读到它算（挂起时叫醒手机的那一下解冻以后才读到）；关机充电（phone-charger，[28](28-battery.md) §10）发它，Shell 不发，Shell 的电源键照旧（2026-11-28，**未上真机**）。不认它的旧渲染器不报按下，phone-charger 照旧只等松开或长按 |
| | `touch` | `phase`、`x`、`y`、`ms` | 只发给无头、声明了 `touch` 的渲染器（自测的 `touch`、`touchscreen` 步骤）：画面上的一根手指，渲染器回答和它自己的触摸屏一样的 `touch`（落下时带 `hit`），每一报都回答，按顺序；渲染器自己拖着走的手指（`drag`）例外，它不逐报回答，只在手指离开时发一条 `drag` 的 `commit`、`cancel` 或 `end`。`touch` 步骤等 Shell 收下这些回答才结束（机器忙、回答来得晚时也一样，2026-11-29），长按等 Shell 收下落下的那一报再按住；以前步骤放完手指就结束，接着的检查有时比回答早。`ms`（可选，2026-11-30 加的）：这一报在手势里的时间，从手指落下起的毫秒，像触摸屏的报告带着内核的时间戳；渲染器按它跟手指（`drag` 甩出去的速度、松手的页面），不按收到这一报的时刻，没有 `ms` 才按收到的时刻。`touch` 步骤的每一报都带，照步骤要的时间排：落下是 0，每放一报 Shell 收 20 ms 回答，点按 50 ms 后抬起，长按按住长按时间再加 200 ms，划动的八步各隔划动时长的八分之一，机器多忙都一样。以前渲染器按收到的时刻算：忙的 QEMU 在最后一次移动和抬起之间画了一帧，甩出去的一下成了停住以后才抬起的手指，不甩（r97 的「列表甩出去」；Go 测试 `TestTouchFlickFlingsByItsOwnTimes`，Rust 测试 `a_played_flick_flings_by_its_own_times`）。`touchscreen` 步骤的每一报也带（2026-12-09）：内核给触摸屏这一报的时间戳减去手指落下那一报的（`hal/input` 读设备时请内核按 `CLOCK_MONOTONIC` 打，`EVIOCSCLOCKID`，和画面板的 phone-paint 读自己的触摸屏一样，§3.1），Shell 读得多晚、一次读到几报都一样；时间戳不知道的（落下那一报没有）不带。以前不带，渲染器按收到的时刻：Shell 一次读到的几报每放一报要收 20 ms 回答，跟出来的速度只有手指的一半，抬起读晚了就不甩（Go 测试 `TestTouchscreenFlingsByTheKernelsTimes`：假的触摸屏 10 ms 一报拖 40 像素、Shell 一次读到，在 phone-paint 上应该和 `touch` 步骤一样滚到 365 像素，旧的跑法到 199 像素，抬起晚读 150 ms 时停在拖的 40 像素；`hal/input` 的 `TestTouchReportsCarryTheKernelsTime`：照 evtest 的格式写的 QEMU virtio 多点触摸、像 6T 那样的 RMI4 和单点触摸屏的事件流，每一报的时间）。画面板的渲染器不收它：触摸只来自触摸屏（§5） |
| 渲染器 → Shell | `ready` | `proto`、`renderer`、`features`、`display` | 对 `hello` 的回答 |
| | `display` | `display` | 面板尺寸变了 |
| | `key` | `key`、`text`、`long`、`down`、`ms`、`in`、`dev` | 一次按键；电源键另带 `ms`：按了多少毫秒（短按是到松开，长按是到长按的时间）；`down`：电源键刚按下（只发给 `keys` 里 `power_down` 为 true 的一方），这时 `ms` 是渲染器读到它时内核记的按下已经过去多少毫秒，之后照旧还有一个短按或长按；声明了 `latency` 的渲染器另带 `in`：这个输入的编号（§3.1，电源键没有）；`dev`：按出它的设备在 `input` 里的 `id`（可选；Shell 按它管锁着时插上的键盘，[27](27-usb-typec.md) §2.1） |
| | `power` | `on`、`err`、`ms`、`warn` | 对 `power` 的回答：面板现在的状态；`err` 非空表示没关成 / 没开成；`ms` 是这次开关用了多少毫秒；`warn` 是开成了、但渲染器觉得不对的地方（phone-paint：打开以后 0.5 s 里翻页没完成，面板可能没起来；之前的翻页一直没完成）。打开面板的回答带着 `warn` 时，Shell 把面板关掉再开一次（只一次），背光等第二次开好再亮（[28](28-battery.md) §7） |
| | `input` | `name`、`kind`、`added`、`ok`、`id`、`bus` | 一个键盘（`keyboard`）、鼠标（`mouse`）或触摸屏（`touchscreen`，只在 `device` 带 `touch` 时）接上（`added` 为 true）或拔掉了，比如 USB-C 上的外接键盘；`ok`：它按得出 OK（读成回车的键，按板子的 keymap 换算后也算；鼠标左键；触摸屏的点按能选），手机的电源键、音量键按不出。接着的设备都按不出 OK 时，Shell 让电源键回答电源菜单（[28](28-battery.md) §7）；没有 `ok` 的渲染器当它按得出。`id`：渲染器这次运行里给设备的编号（从 1 起，不重用），它按出的 `key`、触摸屏报的 `touch` 带着它（`dev`）；`bus`：`usb`、`bluetooth`（谁都插得上的总线），机身自己的设备是空的。两个都是可选的（2026-11-27 加的），没有它们的渲染器的键和触摸 Shell 都当机身的 |
| | `sound_switch` | `position` | 声音开关在哪一档（`device` 带 `sound_switch` 时）：`ring`、`vibrate` 或 `silent`（内核的 `SND_PROFILE_RING`、`_VIBRATE`、`_SILENT`；两档的静音开关只有 `ring` 和 `silent`）；打开设备时报一次当前的，之后每拨一下报一次。Shell 照它定声音模式，第一次报的不出提示条（[20](20-audio.md) §4.1） |
| | `lid` | `shut` | 翻盖的盖子合着（true）还是开着（false）（`device` 带 `lid`、声明了 `lid` 的渲染器）：打开设备时报一次当前的，之后每动一下报一次；读不了、设备没了时报开着。Shell 只照变化做事：合上时熄灭内屏、像熄屏一样锁上，响着的来电静音，合着时键盘的键不算；打开时点亮内屏，没有 PIN 码就解开键盘锁，有就要 PIN 码（[24](24-sku-framework.md) §9.10.8） |
| | `snapped` | `name`、`err`、`frame` | `snap` 完成；`err` 非空表示失败；`frame` 是要求 `echo` 时渲染器合并出来的帧 |
| | `rate` | `hz`、`err` | 对 `rate` 的回答：面板现在的刷新率；`err` 非空表示没切成（面板没有这个刷新率的模式，或 `set_crtc` 失败），`hz` 是还在用的那个。无界面的渲染器照收到的回答。Shell 转给 phone-displayd |
| | `motion` | `on` | 动画开始（true：滚动缓动、焦点滑动、转场、横幅和提示条滑动）或停下（false），每段一次；Shell 转给 phone-displayd，它在动画期间用高刷，停下后保持 400 ms。光标闪烁、转圈这类慢的变化不报 |
| | `tap` | `screen`、`node`、`tile` | 指针点在帧 `screen` 正文的第 `node` 个节点上（网格里是第 `tile` 个图块，别的节点是 0）。Shell 把焦点移过去再当 OK 处理；`screen` 不是它最后发的那一帧、有对话框、键盘锁着，或者那个节点不能获得焦点时不理 |
| | `touch` | `phase`、`x`、`y`、`hit`、`dev`、`caught`、`ms` | 触摸屏上跟着的那根手指（声明了 `touch` 的渲染器）：`phase` 是 `down`、`move`（离上次报的至少一个逻辑像素才报）、`up` 或 `cancel`（设备没了、丢了事件、面板关了）；`x`、`y` 是它在画面上的位置，逻辑像素，和 `layout` 一样按大字号放大后的算；`down` 带 `hit`：手指落在什么上，照渲染器画的那一帧（下表）；列表正在滚、高亮正在滑的时候，照那时面板上那一步画的（phone-paint 在动画的两步之间就拿触摸屏的报告，不等动画完，Rust 单元测试 `a_touch_during_a_scroll_is_on_what_shows`）。点、拖、划、长按都由 Shell 认出来、换成按键（[10](10-keyboard-interaction-model.md) §2.1）；Shell 只听声明了 `touch` 的渲染器的。声明了 `latency` 的渲染器每一报另带 `in`（§3.1）。`dev`：手指所在的触摸屏在 `input` 里的 `id`（可选，2026-11-27 加的；无头时回答 Shell 发来的 `touch` 的不带）。有几个触摸屏时渲染器每个各跟一根手指、各自报，Shell 跟最后落下的那根，另一个触摸屏上的移动、抬起不管；锁着时插上的触摸屏报的 Shell 到解锁为止都丢掉（[27](27-usb-typec.md) §2.1）；不带 `dev` 的都当机身触摸屏的。`caught`（可选，声明了 `drag` 的渲染器，只在 `down`）：手指按在渲染器正甩着的正文上，把它停住了；Shell 不拿这根手指当点按或长按，它拖起来照旧。`ms`（可选，2026-12-09 加的）：这一报的时间，从手指落下起的整毫秒（落下是 0），照触摸屏给报告打的时间戳（phone-paint 用内核的，先用 `EVIOCSCLOCKID` 换成单调时钟，§3.1），不照渲染器什么时候拿到它；`PHONE_PAINT_PLAY` 放的手指照放出的时刻；无头时回答 Shell 发来的 `touch`，带它发来的 `ms`（取整），没带的不带。是整数：以前的 Shell 把 `ms` 读成整数（`power`、`key` 的），带小数的一行整个丢掉。Shell 按它算点按和长按：落下带了 `ms` 的手指，抬起离落下多久就照这一报的 `ms` 算，不照收到每一报的时刻，渲染器拿得晚（画一帧慢了、GPU 卡住、QEMU 忙），一秒以后才收到的、落下 100 ms 就抬起的手指照样是点（以前 Shell 的长按计时先到，成了长按）；到了长按时间这根手指还没抬起、没动时，渲染器声明了 `alive` 的，Shell 先给它发一个 `alive`，等它回答再长按：渲染器按拿到的先后处理触摸屏的报告和 Shell 的消息（phone-paint 的帧循环只有一条队列），回答以前拿到的抬起、移动都先到 Shell。长按比长按时间晚出来渲染器回答的那么久：平常不到一个面板周期，渲染器忙时它晚多少就晚多少；渲染器拿到抬起以前就回答了（读触摸屏的线程比 Shell 问的晚），照旧成了长按。Go 测试 `TestTouchTapTakenLateIsATap`（以前的代码上失败）、`TestTouchLongPressWaitsForTheRenderer`，Rust 测试 `a_touch_says_its_reports_time`；**未上真机** |
| | `drag` | `kind`、`phase`、`n`、`screen`、`dir`、`offset` | 渲染器自己跟着的拖动（声明了 `drag` 的渲染器，§2；帧的 `drag`，§4）：`kind` 是 `back`（返回那一页）、`side`（旁边的图）或 `scroll`（正文）；`n` 是这次拖动的编号，渲染器这次运行里从 1 起；`screen` 是手指归渲染器时帧的 `screen`。`phase`：`start`，手指归渲染器了，Shell 忘掉这根手指（不当点按、长按、划动），它以后的移动和抬起都不报 `touch`；`move`，正文滚到了 `offset`（逻辑像素，和 `layout` 的 `offset` 一样），最多每 50 ms 报一次，甩出去还在滚时也报；`end`，正文停在 `offset`（取到十分之一）：Shell 的焦点照它自己的拖动那样留在看得见的一行上（[10](10-keyboard-interaction-model.md) §2.1），之后的帧带这个 `scroll.offset`，渲染器等到帧里是这个位置（或者换了页）才照帧画；`commit`，页面过去了：`back` 时 Shell 按返回，`side` 时按 `dir` 的方向键（1 是 →，-1 是 ←），按键的时间是手指落下的时间，`screen` 已经不在最上面或者屏幕已经熄了时什么都不按、只把它算进 `done`；`cancel`，页面弹回去了，或者 Shell 的帧换了页、开了浮层，或者面板关了（拖着的、松手还在走的都算；正文这时停在当下的位置、报 `end`；之后渲染器不为它醒），拖动作罢，Shell 什么都不做。Shell 只听声明了 `drag` 的当前渲染器的 |
| | `shown` | `app`、`ms` | 帧的 `start` 说的那个应用的第一页上屏了：从它的进程启动到上屏的毫秒，整数（§3.1）。Shell 记一行日志 |
| | `stats` | — | 它的数字该写了（`PHONE_PAINT_PLAY` 放完，2026-12-09）：`hello` 带了 `gpu_time` 的渲染器发它，等 Shell 回一条带 `gpu` 的 `stats` 再写，写的时候才说放完了（`"state": "done"`，测量的步骤等的就是它）；2 s 没等到就不带 GPU 的时间照写，`gui.log` 记一行。Shell 在事件循环上读 fdinfo 再回答，和它发给渲染器的每一条消息一样 |
| | `alive` | `n` | 对 `alive` 的回答，带回它的 `n`；从画帧的循环里发，在它之前收到的消息都处理完以后（§1 的看门狗） |
| | `layout` | `n`、`layout`：`screen`、`area`、`offset`、`top`、`left`、`width`、`content`、`nodes`、`keys` | 刚排好的帧的几何（逻辑像素）：正文区高度、滚动偏移、`body` 里每个节点的 `y`（相对正文顶端）和 `h`；`top` 是 `y` 为 0 的地方在画面上的高度（不减滚动偏移，phone-paint 报它，自测的触摸步骤按它找一行）；`left`、`width` 是节点画在画面上的左边和宽度（点进度条按它算点在哪个十分之一），`content` 是正文排完的总高度（拖动按它知道能滚多远、整页是不是都看得见，[10](10-keyboard-interaction-model.md) §2.1）。渲染器声明了 `kms`（它就是屏幕）时，Shell 用它判断焦点节点是否比正文区高、在里面每次滚多少（可视区的 80%，相邻两屏留重叠），不再按文本排版估算；也按它算应用的页面上看得见哪些节点（[22](22-developer-api.md) §5 的 `view` 事件，宫格按行分，手指拖动时按 `drag` 报的位置）；手指拖着正文时，它排 Shell 最后发的那一帧时的 `offset` 就是 Shell 认的拖到的位置（§4 `scroll` 的 `anchor`）；以后也给无障碍用。`keys` 是屏幕上的九宫格的每个键：`id`、`x`、`y`、`w`、`h`（画面上的，自测的 `touch tap key` 按它点）。`n`：这是第几帧的排版，和 `drawn` 的 `n` 一样数（从 1 起，`frame` 和 `patch` 一样算；画面板的渲染器把排着队的几帧合成一次画，也一帧一帧算，`n` 是合进去的最后一帧），重新启动的渲染器从 1 数起。自测的触摸步骤（`touch tap row`、`touch tap key`）等到排版的 `n` 是 Shell 最后发给这个渲染器的那一帧（屏幕上的那一帧）再按它点，不拿前一个渲染器的排版当这一个的；没有 `n` 的照旧猜（§2 的版本规则） |
| | `drawn` | `n`、`parse_ms`、`layout_ms`、`draw_ms`、`transition_ms` | 第 `n` 帧（从 1 数起，`frame` 和 `patch` 一样算）花的时间，毫秒：读进来、排版、像真屏幕那样画的每一步（帧里的动效每个面板周期一步：最后一次 `rate` 的刷新率，没有时 60 Hz，16.7 ms）、它引出的转场的每一步。只在 `hello` 要了时发；Shell 把它写进性能时间线（`shell/trace.go`），时间是这台机器的，不是手机的 |

按键：
- 功能键放在 `key`：`enter`、`esc`、`tab`、`up`、`down`、`left`、`right`、`backspace`、`f2`、`f3`、`f4`（也可以写 `end`，挂断键）、`call`（通话键）、`ime`（中 / 英）、`sym`（符号）、`a11y`（辅助功能快捷方式：两个音量键一起按住 3 秒，§2；带 `long` 是一起按住到长按的时间）；全键盘 Fn 的状态 `fn-once`（点了一下）、`fn-lock`（锁定）、`fn-off`（回到字母），Shift 的状态 `shift-once`、`shift-lock`、`shift-off`，它们不是按键，只改状态栏的模式指示；全键盘编辑文字的键 `first`、`last`（Fn + ← →、Home、End）、`pageup`、`pagedown`（Fn + ↑ ↓）、`delete`（Shift 或 Fn + 退格、Delete）、`copy`、`cut`、`paste`、`selectall`、`undo`（Ctrl + C、X、V、A、Z）、`lang`（Shift + Chr、Fn + 空格：输入语言）。按住 Shift 的方向键、`first`、`last` 另带 `shift` 为 true（选字）。九宫格上这些都不报。
- 字符键 `key` 为空，字符放在 `text`。按住 Chr 时按下的字符键另带 `chr`：同一个键连着按的第几下（1 起），Shell 打出它的第 n 个变体、替换前一个；Chr 单独点一下（松开时）报 `sym`。
- 长按：`long` 为 true，九宫格上按住 600 ms 算长按；电源键按住到 `power_long` 的时间、内核也说它还按着才算长按，没到时间就松开是短按，都只报一次，自动重复不另报（[28](28-battery.md) §7；`power_down` 时按下另报一次，时间按内核记的算）；全键盘上有 Fn 层字符的键按住 600 ms 也报长按，另带 `retype: true`：按下时已经报过这个字符，长按要替换它；全键盘上退格按住 600 ms 以后，连发的每一下都带 `long`（删一个词）。
- 按键的含义（打字、导航、软键）全由 Shell 决定，渲染器只负责如实上报。

触摸落在什么上（`touch` 的 `hit`，只在 `down`）：渲染器照它画的那一帧说，Shell 不知道东西画在哪。

| `area` | 另带 | 是什么 |
|--------|------|--------|
| `soft` | `soft`：0、1、2 | 软键栏，从左到右三等分 |
| `status` | — | 状态栏 |
| `title` | — | 标题栏 |
| `ime` | `row` | 输入法的候选行，从上数（Shell 现在不用它） |
| `keypad` | `key` | 屏幕上的键盘（九宫格、全键盘）的键（帧的 `keypad` 里的 `id`）；键和键之间的空当是 `""`，Shell 不按什么 |
| `body` | `screen`；`node`、`tile` | 帧 `screen` 的正文：第 `node` 个节点（宫格里是第 `tile` 格，别的节点是 0）；落在节点之间没有 `node` |
| `overlay` | `kind`；`item`、`choice` 或 `tile` | 种类为 `kind` 的浮层：落在它 `items` 的第 `item` 项（菜单的一项、符号表的一格，分组标题不算）、`choices` 的第 `choice` 个按钮或 `tiles` 的第 `tile` 格上；落在浮层别处时三个都没有。菜单和对话框下面的软键栏照样是 `soft`；整屏的浮层（取景框、选择器、来电、闹钟）盖住软键栏 |
| `outside` | `kind` | 菜单或对话框外面变暗的地方 |
| `idle`、`boot` | — | 待机界面、开机画面 |

### 3.1 从输入到上屏（`latency`）

声明了 `latency` 的渲染器给它报的每个输入编号：`key` 和 `touch` 的每一报（`down`、`move`、`up`、`cancel`）带 `in`，从 1 起只增不减的整数（电源键不编号）。它记下这个输入是什么时候的：读输入设备的渲染器用内核给事件打的时间戳，先用 `EVIOCSCLOCKID` 把设备的时钟换成 `CLOCK_MONOTONIC`（换不成，或者时间戳在将来、早于 10 秒前，用读到它的时刻）；自己放出来的输入（phone-paint 的 `PHONE_PAINT_PLAY`，[39](39-oneplus-6t.md) §8.1）用放出的时刻。

Shell 处理完一个带 `in` 的输入就记下它；下一条发出去的 `frame` 或 `patch` 在顶层带 `in`：从上一帧以来处理完的输入的编号，一个数组。这一帧就是第一帧显示它们效果的。没有帧要发（输入什么都没改）时 Shell 丢掉这些编号，除非前台应用还欠着回答（它的动作还没回来、有为它按住的键、它的第一页还没到、动作的请求还没回答或刚回答 500 ms 内，[22](22-developer-api.md) §3.1），这时最多等 2 秒，等它的帧；息屏时全部丢掉。等能力回答了才换页面的应用，按键算到那一页上（2026-11-28 以前这样的键被丢掉，数字里看不到）。

Shell 启动的应用（不是接管过来的、不是系统的），它第一页（帧的 `screen` 不为空）的那一帧在顶层带 `start`：`{"app": "<应用 id>", "at": <进程启动的时刻，CLOCK_MONOTONIC 的微秒>}`，启动后 30 秒内才带。渲染器把这一帧上屏时回 `shown`；Shell 记成 `com.example.notes first page shown 212ms after start`，和 `ready 24ms after start` 那一行一样从进程启动算起。

上屏的时刻：这一帧要翻页时是那次翻页完成的时刻（DRM 的翻页事件；驱动的 `DRM_CAP_TIMESTAMP_MONOTONIC` 是 1 时用事件里的 vblank 时间，否则用读到事件的时刻）；原地画（不翻页）时是交给显示的时刻；什么都没画（和屏幕上的一样）时这个输入记作 `unchanged`，不算时间。无头时是画完的时刻（像真屏幕那样画一遍，[37](37-motion.md) §5）。渲染器先从帧里拿掉 `in` 和 `start` 再存，快照和 `echo` 里没有它们。

渲染器一直在记（每一类最近 4096 个）：每一帧画（`draw_ms`）和交给显示（`present_ms`）的毫秒，两者之和是帧时间（`frame_ms`）；动效里相邻两次翻页的间隔，比 1.5 个面板周期长的算晚了（`late`），照周期算少翻的页算丢了（`dropped`）；按键、连发、触摸各自从输入到上屏的毫秒；每个应用从启动到第一页上屏的毫秒。3 秒没有帧显示的输入算没回答（`unanswered`）；循环没有消息却醒来的次数（`wakes`：走一步、闪一下、读翻页事件，[37](37-motion.md) §2.7）；渲染器从启动起用的 CPU（`cpu_time`：所有线程，GPU 驱动的也在内，用户态加内核态的秒数 `s`、`user_s`、`sys_s`，墙钟 `wall_s`，占一个核的比例 `share`；给几条路比功耗，[42](42-gpu-rendering.md) §11；2026-11-30）；CPU 上留着的整屏大小的图，按谁留着各多少字节（`pictures`：图层、正文的段、备用的段、留给下一段转场的、转场中的、滑动的横幅和提示条、面板缓冲的拷贝、指针下面的，[37](37-motion.md) §2.7）；这时手指碰上的是什么（`touch`：面板亮着 `lit`，上面是当前那一帧 `shown`，这时落下的手指收不收 `takes`，落在亮着的面板上的一根手指哪里也没收、之后还没收过一根 `deaf`，手指归谁 `finger`，拖着的页 `pull`，滚着的正文 `scroll`；触摸卡住时 `phone-shell --dump` 看是不是渲染器不收，[28](28-battery.md) §11「滑动卡住」；2026-12-06）；GPU 路径上还有 `gpu_memory`：纹理、帧缓冲、GBM 缓冲的个数、字节和最多时，按谁拿着分的字节，熄屏放掉的（[42](42-gpu-rendering.md) §4.5）。Shell 的 `stats` 带了 `gpu` 时还有 `gpu_time`：内核按进程记的渲染器的 GPU 用量（DRM 文件的 fdinfo，内核 5.19 起有；渲染器在沙箱里读不到自己的 `/proc`，由 Shell 替它读），忙的秒数 `s`、墙钟 `wall_s`（`cpu_time` 的）、忙的比例 `share`、每个引擎的秒数 `engines`、周期数 `cycles`（内核给的话）、`drivers`、`clients`；内核从打开显示设备起记，比 `cpu_time` 起得早一点，GPU 启动的活也在内；CPU 路径的渲染器也有，显示设备上 GPU 没活就是 0（[42](42-gpu-rendering.md) §11.1；2026-12-09）。收到 `stats`、`PHONE_PAINT_PLAY` 放完、渲染器退出时，它把这些的个数、p50、p95、p99、最大值，连同门槛的判断（[39](39-oneplus-6t.md) §8.1），写成 JSON 到 `hello` 的 `stats` 文件，整个换掉（放完时 `hello` 带了 `gpu_time` 就先问 Shell 要 GPU 的时间，§3）；`phone-paint --stats [文件...]` 把一个或几个这样的文件排成一张表（默认 `/run/phone/paint-stats.json`），有 `gpu_time` 的每条路一行 `renderer GPU: 3.21 s busy in 50.0 s (6% of the time; gpu 3.21 s at 412 MHz; msm)`（频率是周期数除以忙的时间，内核不记引擎时间时是 `renderer GPU: not counted by the kernel (msm)`）。文件里的 `memory` 以字节计：画图的线程的缓存留着的（`images`、`patches`、`icons` 和 `icon_count`、`outlines`、`coverage`），预热做好的字形轮廓和覆盖率（`warm`，[37](37-motion.md) §2.14；2026-11-30，覆盖率 2026-12-01），malloc 在用的和空着的（`malloc`，只有 glibc），和取自 `/proc/self/status` 的驻留内存 `rss_anon`、`rss_file`、`rss_shmem`（2026-11-29，[40](40-testing.md) §11.6），和锁在内存里的 `locked`（能锁时是字体，[37](37-motion.md) §2.12；2026-11-30）。上屏那一段按它的六段另记（`show_parts`：`draw`、`compose`、`wait`、`copy`、`submit`、`flip`，加起来就是 `show`，[39](39-oneplus-6t.md) §14.3.1），慢于门槛、`show` 最耗时的输入按 `show` 里最耗时的段计数（`slow.show_by`），在真的或模拟的翻页上再记翻页本身（`flips`：从 ioctl 返回到完成、ioctl、正等着时事件读到晚了多久，几个带内核的时间，翻页数不数垂直消隐）。每一帧的交出也分段记（`hand_over`：`ms` 是不算等待的几段之和，`parts` 是 `wait`、`gpu`、`swap`、`buffer`、`copy`、`submit` 各自的分位数，`slow` 是 `ms` 超过 50 ms 的次数，`slowest` 是最慢的 10 次、各段和时刻 `at`，[42](42-gpu-rendering.md) §4.4）；GPU 路径再记合成和上屏平均画了整屏的多少（`gpu_drawn`：`composes`、`compose_pct`、`presents`、`present_pct`），和直接画进面板缓冲的转场步数（`straight`，[42](42-gpu-rendering.md) §4.6）。`PHONE_PAINT_PLAY` 的 `scene` 步分出的每个场景另记一份（`scenes`：`name`、帧数 `frames`、`frame_ms`、`interval_ms`、`late`、`dropped`，超过预算的帧数 `over` 和预算 `budget_ms`；门槛里每个场景一项，[37](37-motion.md) §2.15；2026-12-01）。设了 `PHONE_PAINT_INPUTS=<文件>` 时每个上屏的输入再记一行 JSON：种类、毫秒和各段（Shell 给了时刻时，连同 `show_parts`）、产生的时刻（`at`，`CLOCK_MONOTONIC` 的毫秒），转场途中按下的键有 `moving`，按上屏的先后，给一次只量一种按键用（[22](22-developer-api.md) §3.1 的前后对比）。Shell 被 SIGKILL 时渲染器跟着被杀（`Pdeathsig`），退出时那一次写不成：要数字先 `phone-shell --dump`。

phone-paint 这样做（`paint/src/perf.rs`，Rust 单元测试用合成的时间戳；Shell 这边 `shell/latency_test.go`；开发机上无头跑过 `tools/perf/host.sh`）。一加 6T 上跑过（报告 008、009：帧时间、晚了和丢了的翻页、按键（009 连同各段）、应用启动；触摸只有 008 量了）；`show_parts`、`flips`、`hand_over`、`gpu_drawn`、`pictures`、`wakes` 是 2026-11-29 加的，`cpu_time` 是 2026-11-30 加的，`scenes` 是 2026-12-01 加的，`touch` 是 2026-12-06 加的，`gpu_time` 是 2026-12-09 加的（Shell 这边 `shell/gputime_test.go`，用 6T 那样的 fdinfo；开发机的内核没有这些计数），**未上真机**。

## 4. 帧

每一帧描述完整的画面。Shell 只在内容变化时发送；渲染器声明了 `patch` 时，可能改发对上一帧的补丁（§4.1）。

| 字段 | 说明 |
|------|------|
| `t` | 固定为 `frame` |
| `screen` | 当前界面的编号（调试和截图用） |
| `status` | 状态栏，见下 |
| `title` | 标题栏 |
| `loading` | 非空时显示加载提示 |
| `skeleton` | 应用还没交第一页（这时 `loading` 写着正在启动）：渲染器可以在标题下画一张页面的轮廓（几行列表的形状）代替 `loading` 的文字；第一页到了就原地换上，Shell 不给它标转场（[37](37-motion.md) §3）。phone-paint 这样画，还在标题栏右端画一个转圈；别的渲染器照旧显示 `loading` |
| `busy` | 这一页已经是对用户操作的回应，正等一个服务把事情做完（歌在起播、消息在发）：页面的 `busy`（[22](22-developer-api.md) §3.1）。渲染器可以在标题栏右端转一个圈，和 `skeleton` 的那个一样；页面本身照常画。phone-paint 这样画；文字界面在标题行末尾写「…」；不认识它的渲染器只是不转圈 |
| `secure` | 这一页是安全画面（页面的 `secure`，[22](22-developer-api.md) §3）：快照里只留状态栏，下面整块画一块安全遮挡（和 `secure` 的像素图在快照里一样），标题、正文、软键、候选行、提示条、横幅、浮层都在内；画面板时照常画。待机界面、开机画面、测试图案上不起作用。phone-paint（`paint.rs` 的 `draw_frame`）和 phone-gui（`phone.slint` 的 `screen-secure`）这样做，文本界面的快照（`Core.Capture`）也一样（2026-12-08，Rust 和 Go 单元测试 ✓，**未上真机**）。不认识它的渲染器照常画，快照也不遮；开发者通道的截屏不靠它（§5） |
| `body` | 节点列表，见下 |
| `focus` | 获得焦点的节点在 `body` 里的序号，-1 表示没有 |
| `scroll` | 滚动位置：`pos`（0 顶部到 1 底部）、`frac`（焦点节点比屏幕还高时，在节点内部的位置，否则 -1）；`offset`（可选）：手指把正文拖到了这个滚动偏移（逻辑像素，和 `layout` 的 `offset` 一样），渲染器照它画、不追焦点、不缓动，焦点在哪都一样；下一个按键以后不再给。`anchor`（可选，2026-12-09 和 `offset` 一起；2026-12-12 起按键翻的页面也给）：手指拖着或者按键翻过的页面更新了（应用在看得见的那些上面加了节点：聊天里更早的消息），`{"node": k, "y": y}` 说 `body` 里第 `k` 个节点（更新前露出来的第一个有 `id`、更新后还在的）留在正文区顶端往下 `y` 逻辑像素的地方（负的在顶端上面）：渲染器照它排，偏移是这个节点的 `y` 减去 `y`（夹在能滚的范围里），代替 `offset`，在 `layout` 的 `offset` 里报出来；Shell 收到它排自己最后发的那一帧的 `layout`（`n` 对得上；不带 `n` 的渲染器，节点个数对得上）以后，把那里的 `offset` 当作拖到的位置，不再给 `anchor`，之后帧里的 `offset` 就是它。之前手指又动了（Shell 自己认的拖动），`y` 跟着改。渲染器自己跟着手指拖着正文时（§2 的 `drag`：手指还按着、甩出去还在滚、停下了还在等 Shell 的帧）不照 `y`（那是 Shell 上次听说的位置），而让这个节点留在它上一次排的地方，拖动、甩动从那里接着走，能拖多远按加了以后的算，之后报的 `move`、`end` 就是加了以后的位置。按键翻的页面（没有 `offset`，只在有焦点时给）：渲染器让这个节点留在它上一次排的地方（没排过它，比如之前是别的页面，就照 `y`），偏移挪得和这个节点上面加的一样多，然后照旧让焦点留在屏上（这样会把焦点挪出屏幕时，焦点优先）；面板上这一挪不缓动、这些行一下子到位、焦点的高光不闪不滑，看得见的那些都不动。Shell 从头一帧起每帧都给它，直到收到渲染器排过其中一帧的 `layout`（`n` 大于发它之前已经发过的帧数；不带 `n` 的渲染器，节点个数对得上的任何一条；重新启动、从 1 数起的渲染器也算），所以合进一次画的几帧丢不了它，再给一次也不再挪（`keysAnchor`、`keysLaid`）；没有焦点的页面照 `pos` 滚，不给。Shell 只在页面没露着顶上、或者页面带 `view`（[22](22-developer-api.md) §3）时给（`shell/anchor.go`）。phone-paint 这样做（`paint/src/paint.rs` 的 `arrange`、`body`，`drag.rs` 的 `drag_anchored`；Rust 测试 `a_page_updated_under_a_finger_keeps_its_anchor_in_place`、`a_list_dragged_as_rows_come_above_stays_under_the_finger`、`a_page_updated_by_keys_keeps_its_anchor_then_the_focus_in_view`，Go 测试 `TestViewAnchorUnderAFingerOnPhonePaint`、`TestViewAnchorByKeysOnPhonePaint`、`TestViewAnchorByKeysUntilLaidOut`，**未上真机**）；不认识它的渲染器照 `offset` 画，按键翻时照旧只让焦点留在屏上 |
| `soft` | 三个软键的文字：左、中、右 |
| `ime` | 输入法的候选行，见下 |
| `keypad` | 屏幕上的键盘，九宫格或全键盘（只在 SKU 有触摸屏、没有能打字的键、渲染器收触摸时，键盘手机的 SKU 从来没有，[10](10-keyboard-interaction-model.md) §2.1）：`rows`，从上数的几行，每行的键按各自的 `w` 分宽度；键是 `id`（触摸报回来的）、`label`、`sub`（下面的小字：九宫格数字的字母）、`style`（`ok` 是 OK 键，`fn` 是改字和移动的键，`on` 是开着的这种键：全键盘的 ⇧）、`w`（占几个键宽，可选：没有或 0 是一个键，全键盘的 ⇧、退格是 1.5，空格键是剩下的）；`id` 是 `""` 的是空当。渲染器把它画在软键栏上面，正文和候选行排在它上面。`w` 和 `on` 是 2026-11-28 加的，两边都可选（§2 的版本规矩）：不认识 `w` 的渲染器让一行的键平分宽度（全键盘的键窄一些、触摸照样报 `id`），不认识 `on` 的画成普通的键；不给 `w` 的 Shell 就是以前的九宫格 |
| `toast` | 短暂提示 |
| `banner` | 通知横幅的几行文字 |
| `overlay` | 系统浮层，见下；有浮层时它盖在一切之上 |
| `boot` | 开机画面：`progress`（0–1）、`brand`（系统名） |
| `pattern` | 工厂模式的测试图案（声明了 `pattern` 的渲染器，§2）：`color`（`#rrggbb`）铺满整个面板，状态栏也在内，帧里别的都不画；有 `grid`（列数、行数）时把面板等分成这么多格，用 `line` 的颜色描出格线（一个面板像素宽，落在整像素上，坏点在线上看得出），`done` 里的格（从左上按行数的序号）用 `mark` 填满（触摸检查摸过的格）。例如 `{"color": "#000000", "grid": [4, 6], "line": "#808080", "done": [0, 5], "mark": "#2e7d32"}` |
| `idle` | 待机界面：`time`、`date`、`operator`、`lines`（主动待机信息）、`hint`；`wallpaper`：壁纸（像素图，屏幕大小，只经共享内存给声明了 `shm` 的渲染器；键盘锁着时是锁屏壁纸）。有壁纸时文字一律用白色，上面压一层从上往下变淡的黑色。`progress`（可选，0 到 1）：提示上方一根进度条，填到这里；关机充电按住电源键时用（[28](28-battery.md) §10），Shell 的待机界面不带。不认它的渲染器只画提示的字（phone-paint 2026-11-28 起画，Rust 单元测试 ✓，**未上真机**） |
| `layout` | 正文内容比正文区短时放在哪：空（顶部）、`center`（居中稍偏下，留出的空白 55% 在上面，音乐的正在播放、看图）、`bottom`（贴底，计算器） |
| `theme` | 配色：空（深色）、`light`（浅色）、`retro`（复古绿）、`amber`（琥珀）。设置 › 显示与亮度 › 主题改它；渲染器按它换整套颜色，照片和网页不变 |
| `zoom` | 设置 › 显示与亮度 › 大字号：大于 0 时渲染器把整帧放大这么多倍（缩放比例乘上它，逻辑尺寸相应变小），排版回报按放大后的尺寸算；没有时是正常大小。phone-paint 处理，phone-gui 忽略 |
| `transition` | 这一帧怎么接上一帧（[37](37-motion.md)）：`kind` 为 `push`（打开下一级或应用）、`pop`（返回、回待机）、`rise`（菜单或对话框弹出）、`sink`（它们关掉）、`drop`（从上面来的页面——通知中心——打开）、`lift`（它收起），`n` 每次加一，补丁留下这个成员时据它分辨是不是新的一次。只在那一帧上；画真屏幕的渲染器从屏上的上一帧过渡到这一帧（整页左右推入推回、面板从下面升起或落下、从上面来的页面从状态栏下面落下来或收回去），快照照旧画结束时的样子。phone-paint 处理，其他渲染器忽略；不认识的 `kind`（比 `drop`、`lift` 早的 phone-paint）当作没有转场。`origin`（可选）：打开应用的 `push` 上是上一帧里启动它的那个节点（`node`：`body` 里第几个；`tile`：它是宫格时第几格），回到启动器的 `pop` 上是这一帧里那个应用的节点；有它时 phone-paint 让应用的第一页从那一格（那一行）的矩形里长出来、返回时缩回去（[37](37-motion.md) §2.11），那个节点不在屏上（滚走了、被盖住）时照旧左右推；其他渲染器忽略 |
| `bump` | 这一帧前面的按键什么都没动（列表到头：焦点和滚动都没变，[37](37-motion.md) §3）：往哪边，`dx` 或 `dy` 为 -1 或 1（省略的是 0）；`n` 每次加一，补丁留下这个成员时据它分辨是不是新的一次。只在按键后的那一帧上，例如 `{"dy": 1, "n": 7}`。画真屏幕的渲染器可以把焦点高亮往那边轻推一下再回来，让人知道按键没丢，只是到头了；快照照旧画停着的样子。phone-paint 这样做（120 ms，3 个逻辑像素），其他渲染器忽略 |
| `drag` | 手指能拖什么（只发给声明了 `drag` 的渲染器，只在 SKU 有触摸屏时：键盘手机的帧里从来没有；§2 的 `drag`，[37](37-motion.md) §5 第 12 条）。`back`：返回会显示的那一页，写成帧里是一页的那些成员（`screen`、`title`、`busy`、`layout`、`body`、`focus`、`scroll`、`soft`），渲染器把它们换进这一帧（去掉 `ime`、`keypad`、`toast`、`banner`、`overlay`）画出下面那一页；返回要先做别的事时（焦点在输入框、网页、画布上，屏幕上的九宫格、输入法、回复框开着，应用要隐藏）、回到待机界面时、下面那一页有网页或视频时、从上面来的页面（通知中心：返回是往上收）上没有。`side`：`body` 里第 `node` 个节点是一张图，`prev`、`next` 是 ← 和 → 换上来的图（格式同 `FrameImage`；页面的 ← → 不翻图的方向没有），渲染器把它换进那个节点画出旁边那一页；页面节点的 `prev`、`next` 说了旁边是哪张（[22](22-developer-api.md) §3）时才有，宫格、输入框里没有。`scroll`：正文可以由渲染器滚（从上面来的页面上没有：在它的正文上往上推是 Shell 的手势，[10](10-keyboard-interaction-model.md) §2.1）。`done`：渲染器报过 `commit` 的拖动里，这一帧已经显示了它去的那一页的最后一个的 `n`。有浮层、开机画面、待机界面、键盘锁着、通话中时只有 `done`，都没有时整个省略。例如 `{"back": {"screen": "com.phone.settings/root", "title": "设置", "body": […], "focus": 3, "scroll": {"pos": 0, "frac": -1}, "soft": ["选项", "打开", ""]}, "scroll": true, "done": 4}` |
| `motion` | 设置 › 显示与亮度 › 动画效果：空（标准）、`reduced`（没有转场，横幅和提示条不滑动，列表、宫格和输入法候选行的焦点和滚动照样缓动，选中行被截断的文字照样滚出来，到头照样轻推；原地变的文字不滚、只淡入淡出，插入删除的行直接到位；省电模式起作用时标准也减弱成这样，[28](28-battery.md) §11）、`off`（什么都不动，相位、充电的电池、光标、转圈、截断的文字也停下，到头也不推）。画真屏幕的渲染器可以让 `banner`、`toast` 出现和消失时滑进滑出（只在标准时）、焦点在宫格和候选行里滑过去、选中行被「…」截断的文字滚出来（自己计时，[37](37-motion.md) §3），快照照旧画结束时的样子；phone-paint 这样做，其他渲染器可以忽略。背光渐变是 Shell 的事，不在协议里 |
| `contrast`、`bold` | 设置 › 辅助功能：`contrast` 为 true 时文字用离底色最远的黑或白，状态色加深或变浅到能当文字读（[26](26-design-system.md) §5.1），底色不变；`bold` 为 true 时所有文字用粗体，按粗体量宽度（放不下照常截断）。phone-paint 处理，phone-gui 忽略 |
| `invert`、`daltonize` | 设置 › 辅助功能，作用在画好的整个画面上（截图也是）：`invert` 颜色反转，亮暗对调、色相不变（BT.601 的亮度 Y 换成 1 − Y，色度不动，安卓的做法；在编码后的值上做，中灰还是中灰）；`daltonize` 颜色校正：`deuteranomaly`（绿色弱）、`protanomaly`（红色弱）、`tritanomaly`（蓝色弱），在线性 RGB 里按安卓 Daltonizer 的办法（LMS 里把缺的锥细胞看不出的那部分差分给另外两种，各 0.7）。两样都开时先校正再反转。都没有时渲染器什么也不做，画面和截图逐字节和以前一样。phone-paint 处理，phone-gui 忽略 |
| `magnify` | 放大镜（辅助功能快捷方式打开）：大于 1 时整屏放大这么多倍，围着焦点（焦点所在的行或格子、菜单里选中的项、对话框）：渲染器按这么大的缩放比例把帧重画一遍，取面板大小的一块；焦点比这一块高时露出它的上端；逻辑尺寸和排版回报不变。开着放大或颜色滤镜时 phone-paint 不画转场，有 `gpu` 也在 CPU 上合成（GPU 路径还做不了这些：开着其中一样时关掉 GPU，都关了再启动，[37](37-motion.md) §5 第 8 条）。电源菜单和它再问一次的对话框在最上面时 Shell 不给它：放大时不报触摸（§2 的 `touch`），菜单要接得到手指点（[28](28-battery.md) §7）。phone-paint 处理，phone-gui 忽略 |
| `lang` | 界面语言，BCP 47 的标签：`zh-Hans`、`zh-Hant`、`en`、`es`；繁体中文、地区（设置 › 更多设置 › 地区；留给系统时由 SIM 卡的国家等决定）是香港时为 `zh-Hant-HK`。同一个汉字在简体、台湾繁体、香港繁体里写法不同（U+9AA8、U+76F4 一类），渲染器按它选写法，和安卓按语言区域选字体一样；字的宽度不变，排版不受影响。语言或地区一变，下一帧就带新的，渲染器照它重画。phone-paint：`zh-Hant`（还有 `zh-TW`、`zh-MO`）用 Noto Sans CJK TC，`zh-Hant-HK`（还有 `zh-HK`）用 HK（字体里没有 HK 时用 TC），其他语言照旧用 SC；字体里没有 TC 时繁体也用 SC，记一行日志。没有这个字段时按渲染器启动时的 `PHONE_LANG`。phone-gui 忽略 |

`status`（状态栏）：`time`；`mid`（中间的指示文字）和 `mid_kind`（`call` 通话、`secure` 安全画面、`mic` 录音、`input` 电脑正在经开发者通道按键、`location` 有应用在后台用位置、`awake` 开发者选项让手机保持唤醒（[28](28-battery.md) §4.1）、`factory` 工厂模式，渲染器按它选颜色，不认识的按普通文字画）；`ime`（输入法状态）；`net`；`signal`（0–4 格）；`volte`（通话走 VoLTE：在 4G 或 5G 上注册着、IMS 也注册着；phone-paint 在网络类型左边用常规字重写 `VoLTE`，文本渲染器写 `VoLTE`，放不下时让出，见下，可选）；`battery`（百分比）；`percent`（电池旁边写出百分比，设置 › 通知与状态栏 › 显示电量百分比，默认开）；`charging`（接着电源，可选；phone-paint 在电池旁画一道闪电，没充满时电池从电量处一格格充满、再从头来，自己计时，待机界面在日期下面另画一个大电池，[37](37-motion.md) §3）；`locked`（键盘锁，画一把锁）；`location`（有应用正在用定位，信号左边画定位图标）；`location_bg`（用位置的不在眼前：后台的应用，或家长远程管理问过位置后的 3 秒；phone-paint 把定位图标画成和麦克风一样的警示色，没有这一项时按前台画，可选）；`vpn`（VPN 隧道连着，网络类型左边画一把钥匙，文本渲染器写 `VPN`）；`hotspot`（个人热点开着，网络旁边画热点图标，可选）；`sound`（声音模式不是响铃时：`vibrate` 或 `silent`，热点图标左边画振动或划掉的铃铛的图标，文本渲染器写 📳、🔕，可选）；`speed`（实时网速的文字，如 `12K/s`、`1.2M/s`，设置里打开「显示实时网速」才有，放在最左边）；`saver`（省电模式开着，[28](28-battery.md) §11：起作用时，和接着电源、它在等着时都有；phone-paint 把电池画成警示色，电量低时也是，文本渲染器在电池左边写 🍃；不认它的渲染器照常画电池，可选）；`wifi` 和 `wifi_signal`（Wi-Fi 的状态：`connected` 连着，`wifi_signal` 是 0–4 格，按 iwd 报的信号强度：≥ -60 dBm 4 格，≥ -67 3 格，≥ -75 2 格，≥ -85 1 格；`connecting` 正在连；`no_internet` 连着但这个接口上没有默认路由（DHCP 没给路由器），`wifi_signal` 照样带格数；Wi-Fi 关着或没连任何网络时两项都不带，什么也不画，和 Android、iOS 一样。phone-paint 在 VoLTE 左边（没有 VoLTE 时在网络类型左边）画一把扇形：亮着的格数用前景色，其余用线条色，连着网络至少亮 1 格；正在连时整把用暗色；`no_internet` 时右下角另画一个警示色的「!」。文本渲染器写 `WiFi` 加一个格子字符（1–4 格是 `WiFi▂`、`WiFi▄`、`WiFi▆`、`WiFi█`）、正在连写 `WiFi…`、没有互联网写 `WiFi!`，都占 5 列，写在 VPN 和网络类型之间。不认的值不画；不认这两项的渲染器不画 Wi-Fi；phone-gui 不画，可选）。是否真能上互联网（如要先登录的强制门户网络）不探测，连着有路由就算 `connected`（`shell/wifibar.go`，Go 和 Rust 单元测试 ✓，**未上真机**，[39](39-oneplus-6t.md) §14.65）。

状态栏放不下时（窄屏，或中间有字），两个渲染器按同一个顺序让出右边的标记：先网速，再 VoLTE、键盘锁、电量百分比、热点、VPN、声音模式；电池（和闪电）、信号和网络类型、Wi-Fi、输入法、定位图标一直在。网速按 `999K/s` 的宽度留位置，数字变了别的标记不跟着跳。phone-paint：中间的字能居中就居中（让出标记直到居中放得下）；居中怎么也放不下就放在时间和标记之间的空当正中；空当也放不下就让出所有能让的标记，字从时间后面开始、放不下的部分用「…」截掉。中间的字从不压住时间和标记。文本渲染器：中间的字从第 8 列写起，让出标记直到放得下，还放不下就截掉。phone-gui 没有这条规则，也不认 `location_bg`。各形态放得下什么见 [19](19-core-apps.md) §1.5。

`body` 里的节点（`FrameNode`）：

| 字段 | 说明 |
|------|------|
| `id` | 节点在应用里的 id（可选；应用给了才有），同一行在前后两帧里相同：渲染器据它认出插入、删除、挪动了的行。phone-paint 让这些行滑到新位置、删掉的行收拢、新的气泡升上来，文字在原地变（数字滚动、标签淡入淡出）也按它认是不是同一处（[37](37-motion.md) §2.11）；其他渲染器忽略 |
| `kind` | `text`、`section`、`item`、`input`、`button`、`image`、`media`、`doc`、`progress`，以及 Shell 合成的 `grid`（宫格）和 `bubble`（聊天气泡）。`text` 为空的 `section` 是没有标题的分节（设置首页的分组之间）：phone-paint 画 `SECTION_GAP`（9 逻辑像素）高的空隙、中间一道细线，文本渲染器画一道横线，phone-gui 画成空的分节标题。`bubble` 的正文在 `title`（同时有 `text` 时，`text` 是正文，`title` 是发送者），时间和状态在 `subtitle` / `trailing`，`out` 表示自己发出 |
| `style` | 文字样式：`dim`、`accent`、`title`、`ok`、`warn`、`big`、`display`（计算器的结果：按屏宽放到最大、右对齐） |
| `text`、`title`、`subtitle`、`trailing`、`badge`、`icon`、`label` | 文字内容；`icon` 是文本界面用的单字图标 |
| `icon_image` | 图标的 PNG 路径（系统列出应用时） |
| `wifi` | `item` 上一个 Wi-Fi 网络的信号：`bars`（0–4，和状态栏用同一个 `barsOf`）、`secured`（加密的网络）。声明了 `wifi` 的渲染器把它画成这一行的图标：状态栏那样的扇形，亮 `bars` 段（0 是一段都不亮），加密的在右下角加一把锁（安卓的网络列表）。Shell 只给声明了 `wifi` 的渲染器发它；别的渲染器（phone-gui、以前的 phone-paint）和文本界面拿到的是 `trailing` 里一格和信号一样高的字符（`▁▂▄▆█`），应用自己写了 `trailing` 时不加（2026-12-03） |
| `placeholder`、`value`、`preedit`、`secret` | 输入框：提示、内容、输入法正在拼的部分、是否按密码显示 |
| `caret_back`、`selection` | 有焦点的输入框：光标在 `value` 结尾往前第几个字符处（`preedit` 画在光标处）；选中的字符 `[from, to)`。光标在结尾、没有选中时都省略，不认识它们的渲染器照旧把光标画在结尾 |
| `out` | 气泡是自己发出的 |
| `focused` | 有焦点 |
| `image`、`pip` | 像素图（见下）；`pip` 是视频通话里的小窗；`item` 的 `image`（联系人的照片）画在图标的位置 |
| `waiting` | 媒体还没到时的提示 |
| `fill` | 图像占满正文区（网页），不按图片的高度上限缩小 |
| `doc` | 文档：按行排好的文字段，每段（`FrameRun`）有 `text`、`col`（起始列）、`width`、`box`（框线字符）、`fg`、`bg`、`bold`、`italic`、`under` |
| `columns`、`tiles`、`sel` | 宫格：列数、格子、选中的格子（-1 表示没有） |
| `fraction` | 进度条的比例（0–1）。`progress` 的 `text` 是进度条的说明，`trailing` 是写在右边的注（时间、百分比、状态），有就都要画出来：文本渲染器写成一行「说明 ━━━── 注」，phone-gui 也画成一行；phone-paint 把说明和注写在进度条上面那一行的左右两头，注用行尾的值的字号，两样放不下时各占至少一半，进度条照旧和这一行一样宽（点进度条按它的十分之几跳转，[10](10-keyboard-interaction-model.md) §2.1），两样都没有时只画进度条。phone-paint 以前不画 `trailing`：音乐的播放时间、语音消息的「最长 1:00」、流量用了套餐的百分比都看不到，图片里视频的状态也没有（2026-11-28 改，Rust 单元测试 `a_progress_bar_shows_its_note` 在旧代码上失败 ✓，**未上真机**） |

宫格的格子（`FrameTile`）：`icon`、`image`（PNG 路径，有它就不画 `icon`）、`pixels`（像素图，格式同 `FrameImage`；照片缩略图用它，渲染器不直接读相册文件）、`title`、`subtitle`（只给没有图标的格子：写在标题下面的第二行，日历一天的农历；这时 `badge` 画成角上的一个点）、`badge`、`focused`；`photo`：这一格是照片或视频（图片应用的网格），图铺满格子、不画标题，焦点是一圈描边，`badge` 画在图上（视频的时长）。照片格子离焦点所在行超过 4 行时不带 `pixels`，画一个空格子：帧的大小只跟一屏有关，跟相册有多少张无关。

像素图（`FrameImage`）：`w`、`h`、`rgb`（base64，`w × h × 3` 字节）、`secure`（安全画面，见 §5）、`pixelated`（放大时不平滑）；或者 `surface`、`seq`：像素在共享内存里（§4.2），不带 `rgb`；或者 `blur`：图还没到（应用自己的图片还没交出、还在解码，[22](22-developer-api.md) §4.6 的内嵌小图），不带 `rgb`，`blur` 是 `{w, h, rgb}`：几个像素（Shell 按图最终的宽高比解出的 ThumbHash，长边 32），渲染器把它模糊着放大、铺满这张图的 `w × h` 在节点里占的那块，和图到了以后一样大，图到了就换成带 `rgb` 的这张图，版面不动。phone-paint 先双线性放大 4 倍、再做两遍同样宽的方框模糊（约等于高斯模糊），再按普通像素图平滑地缩放进去（`paint/src/canvas.rs` 的 `blurred`；Rust 单元测试 `a_thumbnail_takes_its_pictures_place`：图片节点和气泡里占的地方和真图一样，上红下蓝的小图画出来是红、紫、蓝渐变，和上面的文字在同一帧；Shell 的 `TestAppPicturePainted` 用真的 phone-paint 截图；2026-12-04，**未上真机**）；phone-gui 不认识 `blur`，当作没有图（**未实现**）。应用的画布节点（`canvas`，[22](22-developer-api.md) §3）由 Shell 画成像素，到渲染器这里就是一个 `image` 节点（`pixelated`，一个单位一个像素），渲染器不用认识画布。系统画的码（`qr:`、`bar:` 图片，[22](22-developer-api.md) §3）另带 `code`（`"qr"`、`"bar"`）：像素就是模块（一个像素一个模块，静区已经在图里），渲染器要按**整数个面板像素一个模块**画，不平滑，在给图片的地方里尽量大，左上角落在整像素上，横向居中；条形码各行一样，高度可以缩到图本身的高度为止。读码器把宽窄不一的模块当成别的模块，所以不能按小数倍缩放。连 1 个面板像素一个模块都放不下时不画码，改画 `code_note`（Shell 按用户的语言写好的「放不下」）和下面的 `code_text`（条形码的号码，收银员手输用；二维码没有）；`secure` 时 `code_text` 和码一样在截图里遮住。不认识 `code` 的渲染器照旧当普通像素图缩放，码可能读不出。phone-paint 这样做（2026-11-26，`paint/src/canvas.rs` 的 `code_box`，Rust 单元测试和 Shell 的解码测试 ✓，**未上真机**）；phone-gui 也这样做（2026-11-27，`gui/src/main.rs` 的 `code_fit`、`code_image`：给码的地方横向是这一行去掉内边距，纵向最多正文高度的 72%；码在 Rust 里放大整数倍，由 Slint 一个像素对一个像素地画，因为 Slint 的软件渲染器缩放图片时按 1/256 像素步进，模块会宽窄不一；`gui/tests/codes.rs` 在无界面模式下 ✓，Shell 的解码测试（`TestCodesReadOnEveryScreen`）换成 phone-gui 跑过一次，四种屏幕上都读得出 ✓，画屏幕（`kms`）时**未验证**）。

输入法的候选行（`FrameIMERow`）：`items`、`sel`、`active`（当前在选这一行）、`numbered`（按数字选）、`more`（还有下一页）。

浮层（`FrameOverlay`）：

| 字段 | 说明 |
|------|------|
| `kind` | `menu`、`confirm`、`perm`、`auth`、`scan`、`capture`、`picker`、`incoming`、`alarm` |
| `title`、`lines`、`warn`、`note`、`note_bad`、`footer` | 文字；`note_bad` 表示提示是错误。选择器和分享面板（`picker`）的 `footer`（按键说明「OK 选择 · 1–9 直选 · 返回取消」）画在 `lines` 下面，和多一行 `lines` 一样：phone-paint 这样做，phone-gui 2026-11-28 起也这样做（以前不画；`gui/tests/picker.rs` ✓，**未上真机**）。认证浮层（`auth`）的 `lines` 每一行都画，按发来的顺序一行接一行，同一种样式（正文），各自折行，下面是 `warn`，再下面是 `pin` 的密码位，居中，不带说明文字：phone-paint 这样做，phone-gui 2026-11-28 起也这样做（以前只画前两行，第一行小字、变暗，`warn` 夹在两行中间，第二行粗体，密码位前面在每个 PIN 界面上都写着「支付密码」：锁屏、SIM 卡、防盗锁、未成年人模式的都是）。密码位最多画 12 个，`note` 和 `footer` 的每一条各占一行，太长时末尾用省略号截短：phone-paint 这样做，phone-gui 2026-11-29 起也这样做（以前密码位全画，16 位的跑出屏幕边，提示在右边截断，页脚太长的一条折成两行）；12 个密码位按原来的间距排不下时，phone-gui 把它们排紧、画小。phone-gui 的字比 phone-paint 大，所以各部分之间的空隙不比 phone-paint 的对话框多，浮层按正文字号放不下这些行时全部改用它的小字号；这样还放不下的部分和 phone-paint 的对话框一样超出底部，在边框里面截掉。这样 SIM 卡和防盗锁的界面在三种机型上页脚都完整，communicator 矮的横屏上也是，和 phone-paint 一样（2026-11-29 以前防盗锁的页脚在三种机型上都被截掉一部分，PIN 码被锁住后 SIM 卡的界面多一行，在 communicator 上截掉页脚的最后一行）；正在通话时的防盗锁多一行，在 communicator 上仍然截掉页脚的最后一行，phone-paint 的字小，放得下（`gui/tests/auth.rs` ✓，**未上真机**） |
| `items`、`query` | 菜单项（`FrameMenuItem`：`header` 分组标题、`text`、`key` 快捷键、`sel` 选中）；命令面板的搜索词。权限框（`perm`）也用 `items` 列出请求的每一项权限，必须逐项画出来 |
| `choices`、`choice` | 按钮和当前选中的按钮 |
| `pin` | 可信确认的密码位数：已输入、总长度 |
| `digits` | 要在别的设备上输入的码（蓝牙键盘配对时手机给的配对码，[11](11-platform-architecture.md) §16）：大字画在 `lines` 下面，带 `pin` 时前 `pin[0]` 位标成已在那边输入的；这时 `pin` 不另画成密码位。只发给声明了 `digits` 的渲染器；别的渲染器收到的帧里码是 `lines` 的最后一行 |
| `image`、`phase`、`period` | 取景框画面；动画位置 0–1（扫描线、来电），-1 表示没有；`period`：一个周期多少毫秒（扫描线 2400、来电 1500、闹钟和紧急警报 1000），只发给声明了 `phase` 的渲染器，这时 `phase` 是起点（0），渲染器从这个浮层出现起自己推进，快照画起点；没有 `period` 时 `phase` 是 Shell 建帧那一刻的位置 |
| `tiles`、`columns` | 选择器和分享面板的宫格；放不下时渲染器自己按整行滚动，让 `choice` 那一格留在屏幕上（像菜单留住 `sel` 那一项，帧里没有滚到哪一行：每个渲染器放得下几行不一样），并像正文一样画滚动条。phone-paint 这样做（[18](18-nokia-form-factors.md) §4.2），phone-gui 2026-11-28 起也这样做（Rust 测试 ✓，**未上真机**）。没有图的格子（没有 `pixels`、没有 `image`：分享面板里没有图标的应用）在放图的地方画 `icon` 的第一个字符，垫一块格宽 0.56、最大 64 的方块：phone-paint 这样做（它的字母图标，白字，底色按图标挑），phone-gui 2026-11-28 起也这样做，用它自己主菜单字母图标的颜色（分隔线色的底上强调色的字，选中的那一格是强调色的底上底色的字；以前那里什么也不画；`gui/tests/picker.rs` ✓，**未上真机**）。Shell 没发图的照片（离选中的那一格远的）两边都是空格子 |

规则：
- 渲染器必须画出所有节点类型和浮层类型。遇到不认识的类型（新的次版本），至少把它的文字画出来，不能整个丢掉。
- 浮层是系统界面：永远画在最上层，应用内容不能盖住它。

### 4.1 增量帧（`patch`）

- 补丁是 JSON 合并补丁（RFC 7386）：只列变了的成员；值为 `null` 表示删掉这个成员；对象逐个成员合并；数组和其他值整个替换。
- 渲染器保存上一帧的 JSON，收到 `patch` 后合并，再按 §4 解析。重启后的渲染器先收到一个完整的 `frame`。
- 一个扩展：长度不变的数组按元素打补丁，写成 `{"$set": {"<下标>": <元素的补丁>}}`。焦点在宫格里移动时，只发两个元素的 `focused` 变化，不重发整排缩略图。帧里不会出现名为 `$set` 的成员，所以不会和普通内容混淆。
- Shell 只在补丁比整帧小时才发补丁，所以 `frame` 和 `patch` 会交替出现。
- **端到端核对**：对声明了 `patch` 的渲染器，Shell 每次 `snap` 都带 `echo`，渲染器把合并出来的帧放进 `snapped`，Shell 和自己的帧逐字段比较，不一致就让这一步失败。自测里的每个截图步骤都顺带检查了补丁。
- 效果：开发机上整套自测（直板九宫格，phone-paint），345 帧里 343 帧作为补丁发送，共 5.2 MB，整帧要 9.8 MB。状态栏时钟、动画的相位（声明了 `phase` 的渲染器自己推进，不再为它收帧）、输入法候选、宫格里的焦点这类小变化只发几十个字节；剩下的大头是视频通话的画面，每帧都在变，由共享内存直通解决（§4.2）。

### 4.2 媒体表面（`shm`）

视频画面不放进帧里：

- **共享内存**：mediad 为每路视频建一块 memfd：32 字节的头（`PHSURF1\0`、宽、高、最新的格、两格的帧号，小端），后面两格 RGB。mediad 写不在显示的那一格，写完再切过去；大小封死，读的一方映射后不会失效。读的一方取最新那格，拷贝前后对一次帧号（中途被覆盖要连写两帧，15 帧每秒时几乎不会发生），对不上就重拷。
- **交接**：Shell 向 mediad 订阅 `surface`，收到 fd；经侧通道发给渲染器一条 `{"t": "surface", "id", "w", "h"}`，fd 随消息（`SCM_RIGHTS`），每个表面只发一次，渲染器重启后重发。Shell 在提到它的第一帧之前发；渲染器画一帧时遇到还没登记的表面，先把侧通道里已经有的消息收完再取（收侧通道的线程可能还没收到它，不这样这一帧和紧接着的截图里就没有它，之后也没有帧再画它）。侧通道是 Shell 启动渲染器时建的 `SOCK_SEQPACKET` 套接字对，渲染器继承为 fd 3，降权、seccomp（禁止新建套接字）之后照样能收。
- **检查**：收的一方映射之前自己查，不靠交来的一方：大小封了缩小（`F_GET_SEALS` 里有 `F_SEAL_SHRINK`；没封的，交来的一方事后截短，映射就失效，读的一方 SIGBUS）、头里的宽高就是说好的大小、每边至多 32768、文件够大；一条消息只带一个描述符（排成可导入的视频表面带三个，§4.3），别的整条不收、描述符全关。Shell 收 mediad 的（`media.SubscribeSurface`）和 Web 进程的（`media.SealedSurface`）这样查，渲染器收 Shell 的也这样查（phone-paint `surfaces.rs` 的 `register`，没封的记一行 `phone-paint: surface …: its size is not sealed, not shown`）；不合的不映射，帧里提到它也只当还没有这个表面。
- **每帧**：mediad 只告诉 Shell 新帧号（4 个字节），Shell 在帧里写 `{"surface": id, "seq": n}`，补丁只有几十个字节；渲染器按 `surface` 从共享内存取像素。
- **效果**：同一段视频通话（开发机，直板九宫格），走共享内存时发给渲染器 54 KB，走 base64（渲染器没有 `shm`）534 KB。两个渲染器都声明 `shm`；文本界面仍按旧路订阅整帧。
- **网页**：`web` 节点在帧里是 `kind: "media"`、`fill: true`，表面名 `web:<应用>/<界面>/<节点>`。表面由网页视图进程 `phone-webview` 建，布局相同，经它和 Shell 之间的控制通道交给 Shell，Shell 照上面的方式转给渲染器；没有 `shm` 的渲染器收到 base64 的整帧。
- **同名表面换了内存**（同一个节点打开了新的页面）：Shell 记着每个表面名发出去的是哪块共享内存（按 inode），变了就重发一次 `surface`；渲染器收到同名表面时换成新的映射、解除旧的。
- **Shell 自己的表面**：照片缩略图（`thumb:<照片>@<边长>`，按宫格一格的大小裁好）和壁纸（`wallpaper:idle`、`wallpaper:lock`，屏幕大小）由 Shell 建、写一次。换了壁纸，`seq` 加一，帧就变了，新表面随之发出。视频（`video.open`）的画面是 mediad 的表面，表面名是播放器的编号。
- **不再用的表面**：一帧不再提到某个表面，Shell 在这一帧之后经侧通道发 `{"t": "drop", "id"}`（不带 fd），渲染器解除映射；以后又要用时 Shell 重发 `surface`。Shell 那边，缩略图表面不再出现后还留着，按字节限量（默认 8 MiB），超了先关最久没显示的，屏幕关掉、内存紧张时关掉帧上不显示的；所以回到看过的网格，第一帧就有像素，翻过很多张照片也只占这么多内存（[19](19-core-apps.md) §2.1）。

### 4.3 视频帧当 dmabuf（`dmabuf`）

给声明了 `dmabuf` 的渲染器（[42](42-gpu-rendering.md) §4.7 那个计划：2026-12-09 第二步，mediad 导出、Shell 转交；2026-12-12 第三步，phone-paint 导入）：

- **订阅**：Shell 订阅视频表面时带 `"dmabuf": true`（`media.SubscribeReq`），老的 mediad 不认，照旧给 RGB 的。只有渲染器声明了 `dmabuf`（和 `shm`）Shell 才这样要；渲染器重启后功能变了，就按新的重新订阅，中间的帧两种都不提（`TestVideoSurfaceDmabufs`）。
- **布局**（`PHSURF2`，`media/dmabuf.go`）：44 字节的头（`PHSURF2\0`、宽、高、最新的格、两格的帧号，和 `PHSURF1` 一样，再加每行的字节数、两格的偏移、像素格式 `XB24` 即 DRM_FORMAT_XBGR8888，小端），独占一页；后面两格各占自己的整页：高那么多行，每行 stride 字节（256 的倍数，GPU 导入线性缓冲要对齐：Adreno 64、AMD 256），每像素 4 字节：R、G、B，再一个不用的 0xff；线性排列（修饰符 `DRM_FORMAT_MOD_LINEAR`）。每像素 3 字节的 RGB 一般导不进。
- **导出**：mediad 经 `/dev/udmabuf`（`UDMABUF_CREATE`）把同一块 memfd 的每一格做成一个 dmabuf（memfd 封了缩小、没封写，偏移和大小都是整页）。写一格前后在那一格的 dmabuf 上做 `DMA_BUF_IOCTL_SYNC`：写前 `SYNC_START|SYNC_WRITE`（等 GPU 读完这一格上的旧帧），写完 `SYNC_END|SYNC_WRITE`（把写的交给设备），然后才切过去。启动时先在一页上试一遍，日志写 `phone-mediad: frames as dmabufs: yes (/dev/udmabuf)` 或 `no (原因): shared memory only`，`info` 里的 `dmabuf` 是 `yes` 或 `no: 原因`。做不了（内核没有 `CONFIG_UDMABUF`、没有这个设备、内核不让同步）或者某个表面的 dmabuf 做不出来时，照旧给 RGB 的表面。
- **交接**：mediad 把 memfd 和两个 dmabuf 放在一条消息里发（`SCM_RIGHTS`，三个描述符）；Shell 原样转给渲染器，也是一条 `surface` 消息：`{"t": "surface", "id", "w", "h", "format": "XB24", "stride"}`，三个描述符依次是共享内存、第 0 格的 dmabuf、第 1 格的 dmabuf。每帧照旧只写表面名和 `seq`；这一帧在哪一格，看头里的最新格。截图用的渲染器只拿到共享内存（同样的消息，一个描述符），而且它也要声明了 `dmabuf` 才给。
- **检查**：Shell 从 mediad 只收 RGB 的表面（一个描述符），或者排成可导入的（一个或三个描述符，而且要是它要的）；头里两格不在头后面、重叠、超出文件，每行不到每像素 4 字节或者不是整字，格式不对，都不算表面；每个 dmabuf 至少有那一格那么大（`lseek(SEEK_END)`）；不合的整条不收、描述符全关（`media.SubscribeSurface`；`TestSubscribeDmabufSurfaceRefuses`、`TestDmabufSurfaceHeaderRefused`）。渲染器映射之前自己再查一遍（phone-paint `surfaces.rs` 的 `layout_of`，和 Go 的 `layoutOf` 查的一样；消息说的格式要和头里的一样：没有 `format` 的只收 `PHSURF1`、一个描述符，`XB24` 的只收 `PHSURF2`、一个或三个描述符），留下一格的描述符之前查它确实是 dmabuf（`fstatfs` 得 `DMA_BUF_MAGIC`）、至少有那一格那么大；不是的两个都关掉、记一行 `phone-paint: surface …: …; its frames are uploaded`，表面照收，帧从共享内存上传。
- **渲染器做的**（phone-paint，2026-12-12，[42](42-gpu-rendering.md) §4.7.1）：照 `shm` 只读映射共享内存，CPU 路径和退回的上传从这里取最新那格（CPU 路径把每像素 4 字节换成 RGB，上传按 `stride` 读每行，传成 RGBA 纹理）；GPU 路径给每格的 dmabuf 建一次 EGLImage（`EGL_EXT_image_dma_buf_import`：`EGL_LINUX_DRM_FOURCC_EXT` 为 XB24，宽、高，`EGL_DMA_BUF_PLANE0_FD_EXT`，偏移 0，pitch 为 `stride`）和它的纹理（`glEGLImageTargetTexture2DOES`），每帧只看头里的最新格、合成那一格的纹理，不上传；同一个表面一直用，表面换了（同名的新内存）再导入。导入失败（建不了 EGLImage、纹理报 GL 错误）就记一行 `phone-paint: gpu: video …: dmabuf import: …; uploading its frames`，这个表面以后都上传。GPU 读那一格是在合成的时候：mediad 写下一帧写的是另一格，写再下一帧之前 `SYNC_START` 等 GPU 读完它已经交出去的读；渲染器到那时（两帧，每秒 15 帧时 133 ms）还没合成的话，那一帧可能读到一半新的（和上传时对帧号不一样，导入没法对）。
- **代价**：mediad 每帧把 RGB 转成每像素 4 字节的行，而不是直接拷贝（`media/dmabuf.go` 的 `putXBGR`，一次四个像素）：GitHub 的机器上（x86-64，4 核）480×640 每帧 0.28 ms、1080×1920 每帧 1.8 ms，直接拷贝是 0.03、0.27 ms；每秒 15 帧时约占一个核的 0.4%、2.8%（`BenchmarkPublish`）。只给声明了 `dmabuf` 的渲染器做，它导入以后省掉的是自己的上传；解码时直接出每像素 4 字节（ffmpeg 的 `rgb0`）还能省掉这次转换（**未实现**）。
- **验证**：开发机上用替身（memfd）代替 dmabuf：布局、同步的先后、交接和检查、mediad 退回、换了渲染器 Shell 重新订阅（`go test ./media ./programs/mediad`、`TestVideoSurfaceDmabufs`）；GitHub 的机器上用内核的 udmabuf（内核 7.0，`CONFIG_UDMABUF=y`，测试前 `chmod` 让测试打得开 `/dev/udmabuf`）：`TestUdmabuf` 做出表面的 dmabuf、同步，映射每一个，里面正是它那一格的像素（`fstatfs` 得 `DMA_BUF_MAGIC`，大小是那一格的整页）。开发机的 4.18 内核没有 `CONFIG_UDMABUF`，这个测试在那里跳过。渲染器（2026-12-12）：`surfaces::tests` 查头（`a_bad_layout_for_import_is_no_surface`）、每像素 4 字节读回 RGB（`a_surface_laid_out_for_import_reads_as_its_rgb`）、只留下真的 dmabuf（`only_dmabufs_are_kept_for_import`：冒充的 memfd 关掉、内核的 udmabuf 留下）；`layers::tests::a_video_imported_as_dmabufs_is_composed_without_uploading` 在 GitHub 的机器上用内核的 udmabuf 和 llvmpipe（Mesa 25.2，无表面 EGL 有 `EGL_EXT_image_dma_buf_import`）真的导入：一个像素都不上传，画面和同样的帧上传时逐字节相同，驱动拒绝导入时退回上传（[42](42-gpu-rendering.md) §4.7.1，[run 48963993577](https://github.com/kario-os/kario-ci/actions/runs/48963993577)）。**未上真机**（[39](39-oneplus-6t.md) §14.50）。

## 5. 安全要求

- **安全画面**：`secure` 为 true 的像素图（付款码）在截图里必须遮挡。状态栏 `mid_kind` 为 `secure`，表示当前是安全画面（付款码、可信确认），要用醒目的颜色提示。除了显示面板，渲染器不能把画面交给任何别的进程。所以开发者通道的截屏（`kario device screenshot`，[27](27-usb-typec.md) §4）不找面板上的渲染器要：Shell 另起同一个渲染器的无头实例（设备上以 nobody、没有网络运行），把面板那一帧交给它画成 PNG；安全画面的那一帧先换成一块 `secure` 的图，所以截图里遮住。整页的安全画面（帧的 `secure`，§4）连标题、软键、提示条、横幅、屏幕键盘也拿掉，只剩状态栏：不认识 `secure` 的旧渲染器画出来也什么都看不到。
- **按键只来自键盘**：渲染器不能自己合成按键。**触摸只来自触摸屏**：画面板的渲染器不收 Shell 发来的 `touch`，只有无头的收（自测）；Shell 把触摸换成的按键带着手指落下的时间，在它之后才弹出的对话框不拿它当回答（`shell/input.go`），触摸不点亮屏幕，键盘锁着时除了浮层（来电）不理触摸，锁着时插上的触摸屏到解锁为止连浮层也碰不到（[27](27-usb-typec.md) §2.1），通话中贴着耳朵时除了响着的来电和「挂断」不理触摸，直到音量键或按住屏幕把它唤醒（[19](19-core-apps.md) §5.6）。
- **浮层不能被盖住**（§4）。
- **渲染器要降权**：它能看到付款码，又要解码应用包里的图标，是攻击面。两个渲染器都做了四层，自检通过才在 `features` 里报出来：
  | 层 | phone-paint | phone-gui |
  |----|-------------|-----------|
  | `sandboxed`：空网络命名空间、nobody、no_new_privs | 以 root 打开显卡之后降权；键盘鼠标由降权前分出的输入助手打开 | 一启动就降权，只保留 video、input 两个组；显卡由第一个打开它的进程自动成为 DRM master，不需要 root；键盘由 libinput 自己打开 |
  | `landlock`：文件白名单 | 只读 `/usr`、已安装应用的图标目录；写的两个文件在降权前打开，之后只经打开的描述符写：`hello` 的 `stats` 文件（§3.1）和预热记下的位置（[37](37-motion.md) §2.14） | 再加 libinput 要读的 `/sys`、`/run/udev`、`/etc/udev`，以及读写 `/dev/dri`、`/dev/input` |
  | `seccomp`：系统调用过滤 | 应用沙箱拒绝的那些，加上 `execve`、`socket`、`fork` | 应用沙箱拒绝的那些，加上 `execve`（libinput 要用 netlink 套接字，不能拒绝 `socket`；没有网络由网络命名空间保证） |
  | 自检 | 读不到 `/etc/shadow`、`/etc/passwd`，连不上本机端口，`socket()` 被拒 | 读不到 `/etc/shadow`、`/etc/passwd`，连不上本机端口，`ptrace` 被拒 |
  照片缩略图和壁纸由 Shell 给像素（内嵌或共享内存），渲染器读不到相册。
- **后插上的键盘鼠标**：phone-paint 降权以后打不开 `/dev` 下的任何东西，所以降权前分出一个输入助手进程（`paint/src/input.rs`，和 seatd、logind 给合成器开设备的做法一样）：它用 inotify 看 `/dev/input`，打开新的键盘鼠标（和触摸屏，`device` 带 `touch` 时），经套接字把文件描述符交给渲染器。助手自己只留读设备节点的能力（`CAP_DAC_READ_SEARCH`），以 nobody 运行，没有网络，Landlock 只放行 `/dev/input`，关掉继承来的其他描述符，而且不从渲染器读任何东西：渲染器被攻破也没法让它打开别的文件。它在打开显卡之前分出：之后分出的话，它继承显卡两块扫描缓冲区的映射，活多久就占着显示的 DRM master 多久，一加 6T 上渲染器退出以后它留下来，下一个渲染器就打不开屏幕（2026-11-24，[11](11-platform-architecture.md) §14）。它随渲染器结束：降权会清掉父进程退出信号，它降权以后重新设上；渲染器那端的套接字关了它也结束。

## 6. 一致性检查：换渲染器时跑什么

| 检查 | 命令 | 证明什么 |
|------|------|----------|
| 完整自测 | `phone-shell --selftest --gui <渲染器> --device <形态> --pixel-dir <目录>` | 每个用例在这个渲染器下都通过，每个截图步骤都出图（需要 `snap`） |
| 兼容测试 | `phone-shell --cts <报告> --gui <渲染器>` | 报告的 `renderer` 字段记下渲染器的身份和功能，随报告一起签名 |
| 握手 | `go test ./shell -run TestRendererHandshake` | 同主版本能接上，主版本不同、不报版本都被拒绝 |
| 换主版本 | `go test ./shell -run TestRendererMajors` | 过渡期里 `hello` 的 `proto` 是旧的、`protos` 有两个：只说旧主版本的渲染器（测试里编出来的 `phone.frame/0`）接得上，它发来的、发给它的都按它的形式转；两个都说的拿到新的；只有一个主版本时旧渲染器以退出码 3 退出，报了 Shell 不说的主版本的被拒绝 |
| 文档 | `go test ./shell -run TestRendererDoc` | 帧里的每个字段、每种消息都写进了本文 |
| 看门狗 | 自测用例「渲染器崩溃」（`gui-crash`） | 渲染器被杀掉后，看门狗启动新进程、重新握手、补发当前整帧，之后的截图照常；开发机和设备开机自测都跑 |
| 看门狗（卡住） | 自测用例「渲染器卡住」（`gui-stop`，渲染器要声明 `alive`） | 渲染器被 SIGSTOP 停下后，看门狗在 20–25 秒里结束它、启动新进程、补发整帧，按键照常；开发机的像素自测和设备开机自测里跑 |

## 7. 在镜像里换渲染器（Yocto）

- `phone-renderer` 是一个虚拟的运行时包名，镜像只要求有它（`PHONE_IMAGE_PACKAGES`）。
- phone-paint 和 phone-gui 的配方都 `RPROVIDES` 并 `RCONFLICTS` 它，安装 `/usr/lib/phone/renderer` 链接。两个配方互相冲突，一个镜像里只有一个渲染器。Shell 的 `--gui-fallback auto` 会找 `/usr/lib/phone/renderer-fallback`，设备上只有 phone-paint，没有配方装它。
- `yocto/kas/phone-qemuarm64.yml`：`PREFERRED_RPROVIDER_phone-renderer = "phone-paint"`，镜像零 GPLv3；kario-internal 的产品镜像用同一份配置。对照用的 `yocto/kas/phone-gui.yml`（`make yocto-build KASEXTRA=yocto/kas/phone-gui.yml`）用 `:forcevariable` 换成 phone-gui（kas 按名字排序写入各段，不加会被覆盖），它是这个镜像里唯一允许的 GPLv3 包（`INCOMPATIBLE_LICENSE_EXCEPTIONS`；bitbake 的 `license-exception` 检查只报告、不判定失败），只用来测试，不出货。
- 显示服务 `phone-display.service` 属于 phone-fw，用 `--gui auto` 启动插槽里的渲染器；开机自测也一样。
- **镜像不含 GPLv3**：`INCOMPATIBLE_LICENSE = "GPL-3.0* LGPL-3.0* AGPL-3.0*"`，不用承担 GPLv3 第 6 条「安装信息」的义务。内核、busybox 等 GPLv2 组件的源码义务照旧；libgcc、libstdc++ 带 GCC 运行库例外，允许任何程序使用。Poky 加 systemd 里要处理的阻碍（都写在 `yocto/kas/phone-qemuarm64.yml` 的 `no-gplv3` 段，每条一个）：
  - GNU tar：基础包组和 systemd 要它，busybox 代替（oe-core 的 `no-gplv3.inc`）；
  - 测试包（ptest）要 make、bash、coreutils 一类：关掉 ptest；
  - bash：alsa-utils 的辅助脚本、systemd 的 kernel-install、e2fsprogs 的 e2scrub、opkg-utils、bash 补全、libpam 的测试包都要它，镜像都不装，去掉依赖并跳过脚本解释器检查；
  - gdbm：Python、Perl 的 gdbm 模块关掉；systemd 的 ukify、glib 的代码生成器、openssl 的 Perl 脚本、opkg-utils 的 Python 部分都不装，去掉它们对 Python、Perl 的依赖；
  - 含 GPLv3 部分的子包（bzip2 的语言文件、部分 kbd 键盘布局）直接排除，QA 只报警告。
  - 结果：镜像 104 个包，开机自测、兼容测试、声卡检查、DRM 上屏全部通过（[13](13-prototype.md) §5）。
- **产品层**（闭源，单独的仓库）：出厂配置（产品镜像的 kas 配置、云端服务的地址和信任根）✓；机型 BSP 在单独的 BSP 仓库里（6T 的在公开的 kario-bsp，厂商的在私有仓库，[24](24-sku-framework.md) §8.7.6）。

## 8. 许可边界

| 部分 | 许可 | 位置 |
|------|------|------|
| 平台：Shell、系统服务、SDK、应用、telephonyd、Yocto 层 | Apache-2.0 | `LICENSE` |
| phone-paint | Apache-2.0；依赖全是宽松许可证 | `LICENSE` |
| phone-gui | GPL-3.0-only（`gui/COPYING`），Slint 用它的 GPLv3 选项 | `gui/LICENSE` |

- `make license-check`（也在 `make test` 里）核对：
  - 平台的每个 Go 依赖都是宽松许可证。没有许可证文件的依赖要人工核实后登记（如 `go-localereader`，README 写明 MIT）。
  - phone-paint 的每个 Rust 依赖都有宽松许可证的选项。
  - phone-gui 是 GPL-3.0-only，每个 Rust 依赖都有 GPL-3.0 能用的选项（宽松许可证，或 GPL-3.0 本身：Slint 的 crate）。
- 拆出去的平台仓库里没有渲染器，许可证检查只查平台部分。
- 应用和渲染器之间隔着 Shell：应用只讲 `phone.Ui`，从不接触渲染器，所以渲染器用什么许可都不影响应用（58（内部文档） §3.2）。

## 9. 还没做的

| 内容 | 说明 |
|------|------|
| GPU 渲染 | phone-paint 的 GPU 合成可选（`gpu`，[37](37-motion.md) §5 第 8 条），在开发机的 llvmpipe 上和经 softpipe 在 QEMU 的 virtio-gpu 上测过（GBM surface、翻页、沙箱、回退；[42](42-gpu-rendering.md) §7）；在 GPU 上栅格化也可选（设 `PHONE_PAINT_GPU=raster`，GPU 画的每种操作和 CPU 逐字节相同，[37](37-motion.md) §5 第 10 条），在开发机的 llvmpipe 上测过；两样 2026-11-28 都在一加 6T 上跑过（报告 009），2026-11-29 的改动**未上真机** |
| dmabuf（R21） | 共享内存的视频帧导入做了（2026-12-12，第三步，**未上真机**）；硬件解码器、相机的 dmabuf **未实现**，要真机。第一步做了（2026-11-30，协议不变）：phone-paint 的 GPU 路径（L1）上视频已经是单独的一层，新的一帧 CPU 不画，帧从共享内存直接上传进纹理（[42](42-gpu-rendering.md) §4.7，开发机的 llvmpipe 上渲染器线程每帧的 CPU 少 5–22 倍，**未上真机**）；下面的导入代替的就是这次上传。设计：mediad 拿硬件解码器（V4L2）或相机导出的 dmabuf（NV12 一类，带格式和修饰符），经帧套接字交给 Shell，Shell 经侧通道原样转给渲染器（和 `shm` 一样：缓冲的 fd 只传一次，之后每帧只传缓冲的序号），帧里的 `image` 照旧写 `surface`；渲染器声明了新功能 `dmabuf` 才这样发，否则照旧走共享内存。phone-paint 的 GPU 路径用 `EGL_EXT_image_dma_buf_import` 把它变成 `GL_TEXTURE_EXTERNAL_OES` 纹理（YUV 转 RGB 由驱动做），合成时当一张图层放在 `image` 的位置，连渲染器的拷贝也省掉；有空的 DRM 覆盖平面时可以直接上平面（硬件合成），GPU 都不用。CPU 路径不声明它。共享内存这条路也能导入，第二步做了（2026-12-09，§4.3）：给声明了 `dmabuf` 的渲染器，mediad 把表面排成每像素 4 字节的 `XBGR8888`、每格占自己的页，经 `/dev/udmabuf` 把同一块封住的 memfd 的每格做成 dmabuf，写前后做 `DMA_BUF_IOCTL_SYNC`（不能用时照旧是共享内存），Shell 在 `surface` 消息里转交；第三步做了（2026-12-12，§4.3）：phone-paint 的 GPU 路径把两格的 dmabuf 各导入一次，合成时用最新那格的纹理，不再上传，导入不了退回上传（[42](42-gpu-rendering.md) §4.7.1：渲染器线程每帧的 CPU 比上传 RGB 少约六成）。开发机（构建机）上没有 Mesa 的 EGL，测不了；GitHub 的机器上 llvmpipe（Mesa 25.2）的无表面 EGL 有 `EGL_EXT_image_dma_buf_import`、内核有 `/dev/udmabuf`，在那里真的导入测过；6T 上有没有，phone-paint 的日志说（`dmabuf import`，[39](39-oneplus-6t.md) §14.50） |

## 10. 两个渲染器

| 项 | phone-paint（设备上） | phone-gui（对比用，GPLv3） |
|----|---------------------|-------------------|
| 绘制 | tiny-skia（形状、图片）加 ab_glyph（文字） | Slint 的软件渲染器 |
| 依赖 | 92 个 crate，全部有宽松许可证的选项（GPU 路径的 khronos-egl、glow、libloading 带来 18 个，其中 16 个是 glow 只在 WebAssembly 上用的，不编进设备上的程序；Mesa 不链接，运行时才打开） | 492 个 crate；14 个 Slint crate 按 GPL-3.0，其余宽松 |
| 许可 | Apache-2.0 | GPL-3.0-only；不进设备镜像 |
| 镜像 | `yocto/kas/phone-qemuarm64.yml` | 再加 `yocto/kas/phone-gui.yml`（对照用） |
| 程序大小、代码量 | 约 2.2 MB（x86-64 发布版，GPU 路径约占 0.2 MB）；Rust 约 9,500 行（不含单元测试） | 约 8.9 MB；Rust 加 Slint 约 3,000 行 |
| 能力 | 无界面模式 `snap`、`images`、`patch`、`layout`、`power`、`timing`、`phase`、`rate`、`fps`、`touch`、`drag`、`pattern`、`latency`、`digits`、`memory`、`shm`、`alive`；设备上 `kms`、`keys`、`images`、`patch`、`anim`、`layout`、`power`、`mouse`、`pointer`、`phase`、`rate`、`fps`、`pattern`、`latency`、`digits`、`memory`、`shm`、`alive`、`sandboxed`、`landlock`、`seccomp`，SKU 有触摸屏时 `touch`、`drag`，SKU 有盖子时 `lid`，可选 `gpu`（DRM/KMS dumb buffer 加 evdev，不依赖 libinput 和 xkb；`gpu` 时 GLES 2 加 GBM） | 无界面模式 `snap`、`images`、`anim`、`patch`、`layout`、`pattern`、`digits`、`shm`；设备上 `kms`、`keys`、`images`、`anim`、`patch`、`layout`、`pattern`、`digits`、`shm`、`sandboxed`、`landlock`、`seccomp`（排版几何取自 Slint 布局里每个节点的位置） |
| 设计 | 平面、高对比、按网格对齐；焦点在列表、宫格和候选行里滑过去（100 ms）、滚动缓动（140 ms）、转场、横幅和提示条滑进滑出（[37](37-motion.md)）；设计系统定稿：四套主题的配色、十级字号、间距、圆角和对比度规则，代码和文档由测试对上（[26](26-design-system.md)） | 圆角卡片、动效；四套主题（前十种颜色和文本界面同一份色板，另有卡片、分隔线、气泡、状态色和待机渐变），来电、闹钟、开机、安全遮挡这些固定深色的画面不随主题变 |

验证：同一套自测在两个渲染器、三种形态下全部通过（`make pixel-selftest` 是 phone-paint，`make gui-selftest` 是 phone-gui）；设备上两种镜像的开机自测、兼容测试、DRM 上屏都通过，报告里的 `renderer` 是插槽里的那一个，签名核对通过（当前基线见 57（内部文档））。

| 主菜单（直板九宫格） | 聊天示例 | 设备 DRM 上屏：计算器 | 横屏宽键盘：待机 |
|:--:|:--:|:--:|:--:|
| ![](img/paint-menu.png) | ![](img/paint-chat.png) | ![](img/paint-drm-calc.png) | ![](img/paint-idle-wide.png) |

设备模式下，phone-paint 把每一帧记成绘制清单，和上一帧的比，只重画变了的矩形（`layers.rs`，[37](37-motion.md) §5），正文按屏高分段画成图层，滚动只拷贝行；拷进 dumb buffer 的也只是这块缓冲上次写入以后变过的矩形，DirtyFB 只报这些矩形（`kms.rs`）；画面没变就什么都不做。屏所在的设备是 `/dev/dri/card0` 到 `card7` 里第一个接着屏的；dumb buffer 的像素格式按 CRTC 的主平面支持的取：有 XRGB8888 就用它，否则依次 ARGB8888、XBGR8888、ABGR8888，CPU 按那种格式的字节顺序写，画面不变；四种都没有就打不开屏，错误里列出主平面的格式；不是 XRGB8888 时日志里有一行（`kms.rs`，厂商驱动上**未验证**）。virtio-gpu 这类按需刷新的驱动，写完 dumb buffer 必须调用 DirtyFB，否则屏幕一直是黑的。设了 `PHONE_PAINT_GPU=1` 时，图层拆开、只把画过的矩形上传成纹理，由 GPU 合成、经 GBM 表面翻页上屏，不写 dumb buffer（[37](37-motion.md) §5 第 8 条，2026-11-28 在一加 6T 上跑过，报告 009）。GBM 表面和 EGL 配置的像素格式和 dumb buffer 的一样按主平面取，GL 那边不用换通道（格式说的就是缓冲里的字节顺序）；不是 XRGB8888 时帧缓冲经 ADDFB2 说出格式；驱动没有这种格式的 EGL 配置就回到 CPU 画，日志里一行写原因（`gpu.rs`、`gbm.rs`、`kms.rs`，厂商驱动上**未验证**）。

**自己写渲染器的工作量不大**：协议是语义层的，节点和浮层合起来不到二十种；中文不需要复杂的字形排版，按字符排列就行。所以不需要复制或改进 Slint，按我们的协议从头写一个专用渲染器就够了，著作权完全在我们手里。

## 11. CPU 渲染器在典型画面上的开销（2026-12-09，开发机上，不代表手机）

6T 走 CPU 路径（`paint_gpu = "off"`），渲染器的开销直接是耗电和掉帧。量了四种典型画面在 60 Hz 下的开销：主菜单的宫格（焦点绕一圈）、按键滚动的列表（通讯录往下 15 行再回来）、整页推入推回（设置的下一级）、打字（短信带输入法候选）。

怎么量：
- 手动跑的测试 `typical_screens_cost`（`paint/src/main.rs`，`cd paint && cargo test --release typical_screens_cost -- --ignored --nocapture --test-threads=1`）。
  - 渲染器真的事件循环跑在一块像 6T 那样翻页的模拟面板上（60 Hz，翻页在下一个垂直消隐完成，`kms::Display::flipping`）。
  - 喂的是这四种画面的帧，按键那样隔 200 ms（推入推回隔 600 ms）。
  - 每种先放一遍热缓存（像用着的手机），再量：循环线程的 CPU 时间，和每帧的画、交出（`frames` 的 `frame_ms`、`draw_ms`、`present_ms`）。
  - 尺寸是产品的 480×640@2 和 6T 的 1080×2340@4.5。
- 再用 `perf record -e cpu-clock -g` 跑它找热点。程序是带帧指针、不去符号的构建（`RUSTFLAGS="-C force-frame-pointers=yes" CARGO_PROFILE_RELEASE_STRIP=false CARGO_PROFILE_RELEASE_DEBUG=line-tables-only`，用单独的 `CARGO_TARGET_DIR`）。这台虚拟机没有硬件计数器，只有 `cpu-clock`。
- 真 Shell 那一条（**未跑**）：`tools/perf/screens.play` 把同样四种画面当场景放（`scene home`、`scroll`、`page`、`type`）。
  - 开发机上用 `tools/perf/host.sh --vblank --play tools/perf/screens.play`，`--paint <带符号的 phone-paint>` 换成要剖析的那个程序，外面套 `perf record -g`。
  - 这次测试锁一直被 Yocto 的整机测试占着，没跑成，数字只有上面那个测试的。
  - 6T 上的步骤见 [39](39-oneplus-6t.md) §8.1（**未上真机**）。

热点（改之前，两种尺寸、四种画面合起来，占循环线程 CPU 的份额）：

| 哪里 | 份额 | 是什么 |
|---|---|---|
| 交出 `kms::Display::show` | 31% | 拷进面板记着的副本（`Held`）。翻页的面板上后面那块缓冲落后两帧，要拷的是上一帧和这一帧的脏矩形；滚动、转场的每一步这两个是同样的行，所以每行拷两遍。手机上还要再转成 XRGB 写进扫描缓冲两遍，模拟面板上没有这一遍 |
| 画正文的段 `Layers::follow` | 24% | 帧来时画新露出来、变了的正文。其中文字 19%：按字形的覆盖率一个像素一个像素地混合（`blend_byte` 8%，`draw_text` 自己 7%：每个像素一次整数除法、一次取模算它在哪，再查一次边界）；tiny-skia 画形状 8.5% |
| 从段拷到屏幕 `compose_body` | 14% | 滚动的一步把正文的行拷一遍（[37](37-motion.md) §2.16），必要的，没改 |
| 记清单 `paint::draw` | 5% | 每帧、每一步动画都把整屏记一遍。其中约 2% 是查字体的表：每个字查一遍 cmap 找字形、读一次前进宽度，每个字还读一遍字体的 ascent、descent。字多的页上占得多：一页长文甩动的一步（`layers.rs` 的 `scroll_steps_cost`）记清单 1.2–1.4 ms，比 480×640 上画这一步（0.4 ms）还多，其中三成是查表 |

改了三处，画面逐字节不变：
1. 交出时后面那块缓冲每个变了的像素只拷一遍（`kms.rs` 的 `once`）。两个矩形合起来的框不比两个大，就换成这个框；框多出来的像素在缓冲里和帧里本来一样（矩形包着所有的不同），拷了也不变。滚动、转场的一步只拷一遍行，手机上转 XRGB 也只一遍。
2. 字形的覆盖率按行混合（`canvas.rs` 的 `blend_coverage`）：一个字形在图上的行、列只算一次，每个像素的算法和 `blend_byte` 一样。
3. 排字要的东西留着（`canvas.rs` 的 `Laid`、`METRICS`，每个线程一份）：每个字在哪个字体、哪个字形、前进宽度，字体的 ascent、height（ascent − descent）和每 em 的单位。按 ab_glyph 的算法缩放，宽度和笔的位置和以前是同一个浮点数。最多留 8192 个字（每个 40 字节，连表的空位不到 0.7 MB；一屏界面几百个字），熄屏时和别的字形缓存一起放掉。

测试：
- `a_buffer_gets_each_changed_pixel_once`：滚动的每一步行只拷一遍；随机的脏矩形下每块缓冲都和交给它的帧相同，矩形不互相包含。
- `text_recorded_again_reads_no_font_table`：同样的字测、折行、截断、再记一遍，一个字都不再查表。
- `kept_metrics_lay_text_where_the_fonts_tables_do`：三种字面、三种汉字字形、六种缩放和字号，拉丁字母、汉字、后备字体的字、空白，字体、字形、缩放、前进宽度、行的 ascent 和 ab_glyph 算的逐位相同。
- `kept_glyph_coverage_draws_what_rasterizing_did` 加了跨过图的四条边的字（段的上下边切开的行），按行混合和逐像素栅格化逐字节相同。
- 原来的 `the_damage_is_what_each_buffer_gets` 改成只拷一遍。
- 头两个在旧代码上失败（旧代码只加上查表的计数）：滚动的一步拷 `[rows, rows]`；再记一遍还是每个字查表。
- 别的比对整屏重画和缓存开关的测试照旧过（`kept_pictures_and_glyphs_draw_the_same`、`every_changed_pixel_is_inside_the_damage`、`scrolled_steps_are_full_draws` 等）。

改前改后（`typical_screens_cost`，新旧交替各两遍，平均负载 2–6，同一台机器上同时有 Yocto 的整机测试，抖得厉害）：循环线程的 CPU 占一个核的百分比；每帧的画加交出 p50/p95；交出的 p50，ms：

| 画面 | 尺寸 | CPU 旧 → 新 | 一帧 p50/p95 旧 → 新 | 交出 p50 旧 → 新 |
|---|---|---|---|---|
| 主菜单宫格 | 480×640 | 4.0、3.9 → 2.8、3.6 | 0.86/2.17、0.90/2.16 → 0.55/1.43、0.89/1.85 | 0.06、0.07 → 0.04、0.05 |
| 列表滚动 | 480×640 | 6.5、5.0 → 4.7、3.5 | 1.35/3.97、0.85/2.38 → 0.91/2.64、0.76/1.60 | 0.39、0.24 → 0.20、0.16 |
| 推入推回 | 480×640 | 1.7、2.9 → 1.5、1.8 | 0.56/1.13、1.18/1.64 → 0.58/0.92、0.73/1.05 | 0.28、0.56 → 0.20、0.22 |
| 打字 | 480×640 | 2.8、3.0 → 2.3、2.4 | 0.51/0.80、0.54/0.90 → 0.34/0.67、0.39/0.66 | 0.03、0.03 → 0.02、0.02 |
| 主菜单宫格 | 1080×2340 | 10.1、6.4 → 9.0、7.0 | 2.61/3.53、1.50/2.09 → 2.15/3.28、1.50/3.04 | 0.28、0.18 → 0.18、0.15 |
| 列表滚动 | 1080×2340 | 17.9、25.3 → 19.7、13.9 | 3.97/13.0、5.93/21.9 → 3.51/11.6、3.24/9.43 | 2.22、2.49 → 1.79、1.76 |
| 推入推回 | 1080×2340 | 17.7、19.5 → 13.2、12.7 | 8.89/14.5、10.9/16.5 → 6.19/12.0、6.18/12.6 | 4.81、5.35 → 2.23、2.32 |
| 打字 | 1080×2340 | 7.3、7.8 → 4.4、4.2 | 1.38/2.42、1.42/2.54 → 0.66/1.33、0.64/1.25 | 0.15、0.16 → 0.05、0.05 |

看得出来的：
- 推入推回的交出减半（每步只拷一遍移动的行），6T 那么大的屏上一段转场的 CPU 少三成。
- 打字少四成：输入框、候选行的字。
- 主菜单和大屏上的滚动在这台机器上分不出新旧，两遍之间差得比新旧还多。
- 改后同样剖析（份额）：交出 26%，画段 19%（其中文字 10%），从段拷到屏幕 18%，记清单 5%。

`scroll_steps_cost`（一页长文甩动，400 步的中位数，新旧各两遍）：
- 记清单：480×640 上 1.17、1.17 → 0.65、0.65 ms，1080×2180 上 1.33、1.32 → 0.80、0.80 ms，1080×2340 上 1.37、1.38 → 0.83、0.83 ms。
- 另一页落在同样的行里（画段）：480×640 上 1.07、1.06 → 0.86、0.86 ms，1080×2340 上 7.38、6.89 → 6.17、6.00 ms。

剩下的（**未实现**）：
- 交出还是两遍：拷进 `Held`，手机上再转成 XRGB。这一遍只有拿 `Held` 来比较时才要（不知道哪里变了：转场的第一步和最后一步、指针、放大镜），可以只在那时从扫描缓冲读回来，但扫描缓冲多半是写合并的内存，读得慢，要在 6T 上量。
- tiny-skia 画形状（圆角矩形的高亮、行的底色）占画段的三分之一。
- 帧来时一次画整段正文（列表滚到新的一屏，大屏上 10–17 ms 的 p95）。
- 不翻页的面板（翻页被拒两次后原地写）上另一块缓冲的脏矩形一直攒着，不再清：只是一串矩形，没量多快长。
- 用真 Shell 的 `screens.play` 在开发机（上面）和 6T 上量（[39](39-oneplus-6t.md) §8.1，**未上真机**）。
