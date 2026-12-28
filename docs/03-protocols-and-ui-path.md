# 协议与 UI 路径

实施：[05-implementation.md](05-implementation.md)。GUI：[06-gui-architecture.md](06-gui-architecture.md)。

## 1. 技术栈

| 组件 | 技术 |
|------|------|
| telephonyd | **C++23**，ModemManager D-Bus |
| phone-shell（原 phone-tui） | **Go** + Bubble Tea |
| phone-paint | **Rust**（默认在 CPU 上画，GPU 合成可选，[42](42-gpu-rendering.md)），Apache-2.0；对照用的 phone-gui 是 Rust + Slint，GPL-3.0-only |
| IPC（系统服务） | Unix 套接字上的 JSON 行（`wire` 包）；没有 D-Bus `phone.*` 接口 |
| IPC（界面） | **`phone.Ui`**：应用 → Shell 的语义树，走 Shell 交给应用的 socketpair（fd 3，§5） |

## 2. 边界

- Shell 只经系统服务的 JSON 行套接字调电话、音频这些能力，第三方应用只经 Shell 的 broker（`phone.Ui` 的 `req`），都不直连 Modem。  
- telephonyd 独占 ModemManager。  
- 音频：系统服务 phone-audiod（[20](20-audio.md)），PipeWire **未实现**。  
- 语义应用不自己画界面：经 `phone.Ui` 交出内容与动作，由 Shell 渲染并处理按键（[10](10-keyboard-interaction-model.md)）。

## 3. Linux 映射

| 能力 | 上游 |
|------|------|
| 蜂窝 | ModemManager |
| 音频 | ALSA（UCM），经 phone-audiod（[20](20-audio.md)）；PipeWire **未实现** |
| 电源 | power_supply（sysfs，Shell 经 `hal/power` 直接读；不用 upower） |
| 输入 | evdev → 像素渲染器（phone-paint 的输入助手）→ Shell |
| 显示 | DRM/KMS（phone-paint 持有面板、切换显示模式）；刷新率由 phone-displayd 决定（[08](08-display-adaptive-refresh.md)）：60Hz 基线，有 120Hz 时自动切换，模拟的 60/120Hz 屏上 ✓，**未上真机** |

## 4. `phone.*` D-Bus v0

> 现状：这一节是早期草案，**未实现**。系统服务没有 D-Bus 接口：Shell 和各服务之间是 Unix 套接字上的 JSON 行（`wire` 包），方法见各服务的文档（电话 [04](04-ui-language-telephonyd.md)、音频 [20](20-audio.md)、短信 [32](32-messaging.md)）；`phone.Display` 也没有做成 D-Bus：phone-displayd 是 JSON 行的 `displayd.sock`，方法 `state`、`setting`、`hint`、`cap`、`panel`，事件 `rate`（`svc/displayd.go`，[08](08-display-adaptive-refresh.md) §4）。

```
phone.Telephony v1
  properties: registration, signal, operator, sim_state
  methods:    dial, hangup, answer, reject, send_dtmf
  signals:    incoming_call, call_state_changed, sim_changed

phone.Power v1
  properties: percent, charging
  signals:    low_battery

phone.Audio v1
  methods:    set_call_volume, set_route (earpiece | speaker)
  signals:    route_changed

phone.Display v1
  properties: CurrentRefreshRate, MaxRefreshRate, Policy
  methods:    HintInteractionBegin, HintInteractionEnd, HintAnimationUntil
  signals:    RefreshRateChanged
```

详情：[08-display-adaptive-refresh.md](08-display-adaptive-refresh.md)。版本：major 破坏性变更；minor 只加字段。

## 5. `phone.Ui` v0（原型已实现）

定义：[ui/proto.go](../ui/proto.go)（界面）、[ui/caps.go](../ui/caps.go)（能力）。节点：`text / section / item / input / button / image / media / doc / progress / web / canvas`（`doc` 为 Markdown，系统渲染；`progress` 是进度条，`fraction` 0–1；`web` 是网页视图，[14](14-tui-route-and-app-framework.md) §5；`canvas` 见 §6）；每个可操作节点带 `actions[]`（`id / label / key / primary / group / confirm`）。`input` 可带 `keyboard`（`number / phone / email / url / date / time`，不带是文字），告诉系统输入法该用哪种键盘（[16](16-input-method.md) §4）；带 `live` 的输入框每次编辑都会发 `changed` 动作（边输边搜），焦点在列表的一行上时打的字进了页面的第一个输入框也算（2026-12-17 以前这第一个字不发，应用到下一个字才知道）。`Screen.columns` 让连续的 `tile` 项排成宫格（主屏、计算器），方向键在宫格内二维移动。动作可设 `hidden`：只响应快捷键，不进菜单。语法与示例见 [10](10-keyboard-interaction-model.md) §4。

`req` 可带 `origin`：宿主应用代其承载的内容（如小程序）请求能力时填写，系统对话框会标注；授权与责任仍归宿主应用。

**连接**：Shell 启动应用时创建 socketpair，子端作为 fd 3 交给应用（环境变量 `PHONE_UI_FD=3`）。应用没有其他途径接触系统服务，身份即这条连接。

| 方向 | 消息 |
|------|------|
| 应用 → Shell | `hello`（协议版本）、`push / replace / update / reset / pop`、`toast`、`notify`、`req`（能力请求）、`pong`（回答 `ping`）、`state`（被系统在后台结束时用来重建页面的数据，至多 64 KB） |
| Shell → 应用 | `start`、`action`（含该页所有输入框的值）、`popped`、`lifecycle`、`res`、`event`、`notif_action`、`ping`（看应用还答不答，没回答算无响应）、`resync`（接管这条连接的新 Shell 要应用重发页面栈） |

**清单（manifest）**：`permissions`（如 `camera`、`keystore`、`voip`、`phone`、`sms`、`contacts`；`net` 才能联网）、`background`（后台模式，离开前台后不冻结：`voip`（要有 `voip` 权限）、`audio`（只在它的媒体播放时）、`location`（只在它看着位置、用户允许一直定位时），`shell/freeze.go`）、`granted`（预授权运行时权限，只对系统镜像里的应用有效）。沙箱与后台规则见 [17](17-app-sandbox.md)。

**能力**（`req.cap`，由 Shell broker 检查 manifest 权限与运行时授权后转发）：`media.call.start / control / end`、`scan.qr`、`auth.confirm`、`keystore.sign`、`attest.get`、`perm.list / set`（仅系统应用）；电话 `tel.dial / answer / hangup / hold / mute / dtmf / calls / log / ussd` 与短信 `sms.send / list / read / threads / alerts / delete / block / blocked`（经 phone-smsd，[32](32-messaging.md)；收发在 telephonyd，[04](04-ui-language-telephonyd.md)）；`contacts.list`（运行时权限「通讯录」）、`contacts.save / delete / import / export`（每次由系统确认）；`alarm.set / cancel / list`（系统按时触发）；`display.hint`（前台应用提示自己在动画、内容的帧率，系统据此挑屏幕刷新率，限频，[08](08-display-adaptive-refresh.md) §4.2）；这里只列了一部分（`ui/caps.go` 里有一百多个），完整目录与规划见 [12](12-super-app-capabilities.md)、[22](22-developer-api.md)。

| 约束 | 原型 | 量产 |
|------|------|------|
| 序列化 | JSON 行 | 紧凑二进制 + 增量更新（D-Bus 不适合频繁的大消息，仍不用） |
| 图片与视频 | 节点只写 `src` / `stream` 引用，像素走媒体平面 | 同，dmabuf |
| 版本 | 握手 `phone.ui/0` | major 破坏性变更；minor 只加字段 |

## 5.1 渲染器协议（Shell ↔ 像素渲染器，原型已实现）

Shell 与像素渲染器之间是另一条 JSON 行连接（渲染器的 stdin / stdout），与应用无关，应用接触不到。规范是 `phone.frame/1`（[23](23-renderer-protocol.md)），设备上的渲染器是 phone-paint，phone-gui 用来对照。主要的消息：

| 方向 | 消息 |
|------|------|
| Shell → 渲染器 | `hello`（设备形态：像素、缩放、键盘）、`frame`（当前屏幕：状态栏、标题、节点、焦点、滚动意图、软键、候选栏、提示、最上层系统界面）、`patch`（增量帧）、`snap`（写 PNG）、`rate`（phone-displayd 选的刷新率：渲染器切换面板的模式、按它的周期出帧）、`power`（面板开、关）、`keys`（按键的计时）、`quit` |
| 渲染器 → Shell | `ready`、`key`（按键名或文字，`long` 表示长按）、`touch`、`tap`、`drag`（触摸屏上的手指、点在哪个节点上、渲染器自己跟着的拖动：Shell 换成按键，[10](10-keyboard-interaction-model.md) §2.1）、`input`（键盘、触摸屏接上、拔掉）、`power`（面板开关成了没有）、`snapped`、`rate`（切到了哪个刷新率）、`motion`（动画开始、停下：Shell 转给 phone-displayd）、`layout`（排好的帧的几何） |

完整的消息和版本规则见 [23](23-renderer-protocol.md)；Shell 一侧在 `shell/frame.go`、`shell/gui.go`；设计说明见 [06](06-gui-architecture.md) §8。

## 6. 第三方

- **语义应用**（默认）：经 `phone.Ui` 描述界面，能力经 fd 3 上的 `req` 交给 Shell 的 broker（§5）。  
- **画布应用**（例外）：页面里放 `canvas` 节点，交出图形，由系统画；画布聚焦时按键交给应用，应用必须处理按键事件（[22](22-developer-api.md) §3）。  
- **JS / TypeScript 小程序**（D5）：由宿主应用承载，JS 经宿主的 `phone.*` 桥请求能力，走同一个 broker，请求带 `origin`；视图同样是 `phone.Ui` 节点（[14](14-tui-route-and-app-framework.md) §8.3）。网页里的 `phone.call` 只开放白名单里的能力；Web 视图组件 ✓（[14](14-tui-route-and-app-framework.md) §5），同样走 broker。包格式见 [07-ecosystem-and-store.md](07-ecosystem-and-store.md)。
