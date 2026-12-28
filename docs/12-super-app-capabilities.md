# 超级应用能力目录：微信 / 支付宝用到的能力 → 平台能力

> 目的：把「微信、支付宝要用到的所有能力」逐项落到平台接口上，标明原型状态和量产依赖。架构见 [11](11-platform-architecture.md)，原型见 [13](13-prototype.md)。
> 状态列：**✓** 原型已实现并有自测用例；**模拟** 原型跑通但数据源是模拟的；**设计** 只有设计，未实现。
> 产品的即时通讯应用鸿雁和付款应用飞钱是私有应用（仓库 kario-os/hongyan、kario-os/feiqian），不在这个仓库里；下表「状态」里举的例子是用同样这些能力的公开示例：聊天示例（`examples/chat-sample`）和支付示例（`examples/pay-sample`），见 [19](19-core-apps.md) §0。

## 1. 界面与交互

| 能力 | 谁在用 | 平台接口 | 状态 |
|------|--------|----------|------|
| 语义界面：列表、气泡、表单、按钮、图片、媒体面 | 全部 | `phone.Ui` v0 节点 | ✓ |
| 上下文菜单（= 长按）、命令面板、返回栈、软键 | 全部 | Shell 统一提供 | ✓ |
| 中英文输入法（全键盘 / 九宫格，候选、联想） | 聊天、搜索、转账备注 | 系统输入法，应用只收到上屏文字；输入框声明 `keyboard`（number / phone / email / url / date / time）（[16](16-input-method.md)） | ✓（原型，自研引擎 + AOSP 词库，用户词库、调频、模糊音，[16](16-input-method.md) §5.1） |
| 文章富文本（公众号文章） | 微信 | `doc` 节点（Markdown + Mermaid 图，系统渲染）；完整 H5 走 Web 视图组件 | ✓（Markdown、Mermaid、代码高亮、公式）；Web 视图 ✓ |
| 小程序承载 | 微信、支付宝 | JS 逻辑层 + `phone.Ui` 视图，宿主承载；`req.origin` 来源标注；子树委托（[11](11-platform-architecture.md) §10） | ✓（宿主 + 来源标注）；子树委托 ✓ |
| 读屏 / 无障碍 | — | 语义树天然可朗读：系统的屏幕阅读器读焦点所在节点的角色、文字、状态和变化（`shell/reader.go`，[19](19-core-apps.md) §1.4）；自测每一步之后查系统和随系统应用的界面，能获得焦点的都走得到、读得出字（无障碍检查，`shell/a11yaudit.go`） | ✓（朗读引擎是模拟的，只写日志；不能获得焦点的字只读 `live` 的行、大字号下的截断没有自动查，**未实现**） |

## 2. 通信

| 能力 | 谁在用 | 平台接口 | 状态 |
|------|--------|----------|------|
| 消息推送（应用不常驻也能收到） | 全部 | `push.register` + `push` 事件；`pushd` 一条系统长连接 + 推送网关（[21](21-push.md)） | ✓（模拟网关；端到端加密、TLS ✓）；正式的网关在 kario.cloud 上，一加 6T 连上过（报告 011） |
| 来电唤醒 + 系统全屏来电界面 | 微信通话 | VoIP 推送唤醒或启动应用 → `notify{kind: call}` + `voip` 权限 | ✓ |
| 通话中状态栏指示、一键返回 | 微信通话 | Shell 状态栏 | ✓ |
| 蜂窝电话、短信 | 系统 | `telephonyd`（[03](03-protocols-and-ui-path.md)–[05](05-implementation.md)） | ✓（模拟基带、模拟的 ModemManager）；一加 6T 上打出、接听都有声音（报告 009），短信**未上真机**（[04](04-ui-language-telephonyd.md)） |
| 短信验证码自动填充 | 登录 | `sms.otp`：等下一条带验证码的短信，系统写明哪个应用要、短信和验证码，用户同意后交给发起应用，别的不给（[32](32-messaging.md) §6.1） | ✓（模拟基带，开发机自测；**未上真机**）；复制验证码 ✓ |
| 运营商一键登录（本机号码认证） | 登录 | `net.cellular`：指定请求走蜂窝数据 | 设计 |

## 3. 音视频

| 能力 | 谁在用 | 平台接口 | 状态 |
|------|--------|----------|------|
| 视频通话会话（本地流 + 远端流 + 画中画） | 微信 | `media.call.start / control / end` | 模拟（合成画面，无网络传输） |
| 相机采集 | 扫码、拍照、通话 | mediad 相机 | V4L2 ✓（模拟器上是 vivid）；libcamera 经 phone-camerad（6T，**未上真机**，[47](47-6t-checklist-part1.md) §14.35） |
| 只为可见画面解码与合成 | 全部媒体 | Shell 订阅管理 | ✓ |
| 硬件编解码 | 通话、视频播放 | `media.codec`（V4L2 M2M） | 设计 |
| 回声消除、降噪、自动增益 | 通话、语音消息 | mediad 内置音频处理 | 设计 |
| 应用自产帧（厂商自研编解码） | 微信 | `media.surface.produce`：共享缓冲，系统合成 | 设计 |
| 录音、语音消息 | 微信 | `audio.record`：运行时授权「麦克风」、状态栏指示、只限前台或通话中（[20](20-audio.md) §3.1） | ✓（模拟麦克风；聊天示例语音消息可录可放） |
| 音频焦点（来电暂停音乐、提示音压低） | 全部发声的应用 | `phone-audiod` 类别优先级（[20](20-audio.md)） | ✓ |
| 音频路由（听筒 / 扬声器 / 蓝牙） | 通话 | `audio.route` | 部分（接口 ✓；一加 6T 上经 ALSA UCM 切听筒和扬声器，[20](20-audio.md) §10：听筒有声音（报告 009），扬声器修过、**未上真机**（[47](47-6t-checklist-part1.md) §14.27）；蓝牙要 PipeWire，**未实现**） |
| 音乐播放、后台播放 | 音乐 | `media.list` + `audio.play / control / state`；`background: ["audio"]` | ✓ |
| 应用自带音频流（VoIP 解码后的声音） | 微信通话 | `audio.stream`：共享内存环形缓冲区，经 fd 传递交给应用，数据不经过 Shell | ✓ |
| 视频播放 | B站 | `video.open` | ✓ |

## 4. 支付与安全

| 能力 | 谁在用 | 平台接口 | 状态 |
|------|--------|----------|------|
| 设备认证（风控判断「真机、未篡改」） | 微信、支付宝登录风控 | `attest.get{nonce}` | ✓（软件密钥） |
| 用户确认的签名（支付、转账） | 支付宝、微信支付 | `auth.confirm{key, prompt, payload}` | ✓（软件密钥） |
| 无需确认的签名（付款码） | 付款码 | `keystore.sign` | ✓ |
| 可信输入（支付密码） | 支付 | 系统可信确认界面 | ✓（量产需 TEE 可信输入路径） |
| 服务端验证库 | 厂商服务端 | `keystore.VerifyAttestation / VerifyConfirm / VerifySign` | ✓ |
| 安全画面（防截屏、录屏、投屏） | 付款码、密码 | 节点 `secure: true`；付款码另有 `bright`（码在前台时屏幕最亮、不变暗）和条形码 `bar:`（Code 128，给收银台的激光扫码枪，[22](22-developer-api.md) §13）；系统画的码每个模块整数个屏幕像素、带静区，屏幕放不下时写明并给出号码 | ✓；整页禁止截屏**未实现** |
| 扫码（只给结果，不给画面） | 扫一扫 | `scan.qr` | ✓（mediad 从相机画面解码，开发机的合成相机、模拟器的 vivid 上测过；真机相机**未上真机**，6T 的见 [47](47-6t-checklist-part1.md) §14.35） |
| 生物识别支付 | 指纹支付 | `auth.confirm{key, bio_key, prompt, payload}`：用户打开「指纹用于支付」后，指纹匹配了用绑定指纹的密钥签名，支付密码照样能用；录入或删除指纹后这把密钥作废，用支付密码确认一次再生成（[31](31-lock-and-biometrics.md) §5）；对接 IFAA / SOTER 类标准**未实现**；键盘机的传感器可以做在 OK 键上（键帽下，手指放上去就读、不用按），只在系统指纹框里通电、不用来解锁（[31](31-lock-and-biometrics.md) §4.5）；证明里的 `security` 如实写 `software` | ✓（模拟传感器、keystored 代 TEE）；真机传感器和 TEE **未实现** |
| 国密算法 SM2 / SM3 / SM4 | 金融合规 | keystore 算法套件：应用密钥可选 SM2（`alg: "sm2"`，SM3 摘要） | SM2、SM3、SM4 ✓（软件实现，SM4 是恒定时间的）；放进 TEE **未实现** |
| NFC 卡模拟（公交卡、门禁、付款） | 支付宝、微信 | 清单的 `nfc`（AID 组、类别）+ `nfc.apdu` 事件 / `nfc.reply`；系统卡包、复制门禁卡、快捷交通卡、默认付款应用（[30](30-nfc.md)） | 模拟（模拟控制器和读卡器；真机的 NCI 后端**未实现**） |
| 应用间调起支付（系统证明调用方身份） | 第三方应用拉起支付 | `intent.invoke` / `intent.reply`（[22](22-developer-api.md) §4.10） | ✓（聊天示例转账请支付示例付款） |
| 商户订单支付（对标 `wx.requestPayment`、`my.tradePay`） | 商户应用、小程序收款 | 商户服务端签的订单串（Ed25519，`pay/merchant.SignOrder`）经 `RequestPayment` / `requestPayment` / 小程序 `phone.pay` 交给系统；系统只收写给调用方（小程序按它自己的身份）的订单，只把订单交给默认付款应用；付款应用验签、显示订单里的商户和金额、可信确认；调用方拿到 paid / cancelled / failed 和订单号，发货以商户服务端验过的通知为准（`VerifyNotify`，[22](22-developer-api.md) §4.10） | ✓（开发机单元测试；演示商户是聊天示例的服务器 phone-chatsrv，第一次起来时生成自己的密钥，下单前把公钥登记进支付示例数据目录的 `merchants.json`，聊天示例的「小店」下单、付款，自测「商户订单支付」走付了和取消两笔，2026-12-13；扫码点餐小程序经 `phone.request` 向同一个演示商户下单、用 `phone.pay` 付它签的订单，自测「小程序：扫码点餐 + 支付」，2026-12-20（[22](22-developer-api.md) §9.5；手机没有商户服务器时它照旧走 `phone.requestPayment`）；**未上真机**，[45](45-6t-checklist.md) §14.92） |
| 可重置、按应用隔离的设备标识 | 风控、广告 | `device.id`（类似 OAID） | 设计 |

## 5. 系统集成

| 能力 | 谁在用 | 平台接口 | 状态 |
|------|--------|----------|------|
| 通知：横幅、通知中心、点击打开 | 全部 | `notify` | ✓ |
| 运行时权限与撤销 | 全部 | broker + 设置应用（`perm.*`，仅系统应用） | ✓ |
| 应用隔离 | 全部，尤其支付 | 启动器 `phone-sandbox`：独立 uid、命名空间、Landlock、seccomp、rlimit（[17](17-app-sandbox.md)） | ✓（含按应用防火墙、cgroup 资源限制） |
| 分享面板 | 转发到其他应用 | `share` | ✓ |
| 相册 / 文件选择器（只给选中的项） | 发图、发文件 | `media.pick`：系统选择器，选中的照片以只读文件交给应用，`max_side` 要系统压好的 JPEG 副本（聊天发图）；`camera.capture`：系统取景框拍照（[22](22-developer-api.md) §4.6） | ✓（照片；任意文件 `file.pick` ✓） |
| 定位（WGS-84，应用自行转换 GCJ-02） | 位置共享、附近 | `location`：`location.get` 一次定位、`location.watch` 持续定位，给前台应用；授权框可选精确或大致位置（约 2 公里的格子），请求也可以只要大致位置；`location_background`：用户「始终允许」后后台也给（应用用 `location.background` 另弹一个框问，或在设置里给），在后台用时状态栏和通知写明，定期提醒；卫星定位不到时用 Wi-Fi 和基站的网络定位；A-GNSS（[22](22-developer-api.md) §4.7） | ✓（模拟接收机、QEMU 的 NMEA 管道、模拟的网络定位服务；真机 GNSS 和 A-GNSS **未上真机**；真的网络定位服务**未验证**，国内地图厂商自己的接口格式**未实现**） |
| 剪贴板（读取时提示） | 口令分享 | `clipboard.set`：应用只能复制文字，系统提示「已复制」；粘贴由用户在输入框里做（系统的「粘贴」菜单项），应用读不到剪贴板（[22](22-developer-api.md) §4.8） | 复制 ✓；应用读剪贴板不提供（口令分享要用户自己粘贴） |
| 电话与短信 | 拨号、验证码短信 | `tel.*`、`sms.*`（telephonyd，[04](04-ui-language-telephonyd.md)）；无 `phone` 权限的应用拨号需用户确认 | ✓（模拟基带） |
| 通讯录（按需授权） | 加好友、拨号、存号码 | 读：`contacts.list`（运行时权限 `contacts`）；写：`contacts.save` / `delete` / `import` / `export`，每次由系统弹框写明改什么、请用户确认（[22](22-developer-api.md) §4.2）；把号码交给通讯录新建（`intent.invoke` 的 `contact.save`，[22](22-developer-api.md) §4.10）；挑一个联系人：`contacts.pick`，系统的选择器，只交出用户选中的号码，不要权限 | 读写 ✓；系统的联系人选择器 ✓（开发机自测）；CardDAV 同步 ✓（[19](19-core-apps.md) §1.1；一加 6T 上经 kario.cloud 的 Kario 账号同步过一个空的通讯录，报告 011） |
| 闹钟与定时提醒 | 提醒、日程 | `alarm.*`，系统按时全屏响铃并播放闹钟声 | ✓（息屏挂起时 RTC 在闹钟前唤醒，模拟器上是模拟的） |
| 后台执行 | 同步、来电、音乐 | 离开前台 10 秒后冻结；例外：正在放歌的 `audio` 模式、通话中；推送按预算唤醒。聊天示例不常驻，经自己的服务器和推送收消息、来电（[17](17-app-sandbox.md) §5、[21](21-push.md) §4） | ✓（定时后台任务 `job.schedule` ✓） |
| 应用签名、安装、更新、商城 | 发布 | `.phoneapp` + 商城（[07](07-ecosystem-and-store.md)） | ✓ |

## 6. 开发者工具

| 工具 | 状态 |
|------|------|
| TypeScript 应用：KarioUI、`@kario/sdk`，在 kario-jsrt 上跑（[29](29-app-development.md)、[34](34-app-tutorial.md)） | ✓ |
| `kario` 命令行（`new`、`build`、`run`、`test`、`package`、`preview`、`manifest check`、`skus`、`publish`、`symbolize`、`device`；`dap` 给 Kario Studio 调试用） | ✓ |
| Kario Studio（VS Code / Cursor 扩展） | ✓ |
| Go SDK（`sdk`） | ✓ |
| 任意语言直连协议（Python 示例，无 SDK） | ✓ |
| JS 小程序框架：`Page` / `setData` / `phone.*`（回调风格同微信） | ✓ |
| TypeScript 小程序：`app.ts` 加载时去类型；TSX 视图（`h()` 产出 `phone.Ui` 节点）；`phone.d.ts` + `tsc` 严格检查 | ✓；`phone-pkg build` 打包时编成 JS ✓ |
| C ABI SDK（让厂商复用现有 C++ 核心） | ✓ `sdk/c`（`phoneui.h`），C++ 示例应用 |
| 桌面模拟器：phone-shell 直接在开发机终端运行 | ✓ |
| 自动化测试：`--selftest` / `--script` 按键脚本 + 文本快照 | ✓ |
| 每个应用独立日志 | ✓ |

## 7. 厂商移植路径（设想，未验证）

以微信这类应用为例，移植工作分三块：

| 部分 | 现状（公开信息） | 在本平台上 |
|------|------------------|-----------|
| 核心逻辑：网络、存储、协议 | 大型 IM 的核心多为跨平台 C++；腾讯开源过 Mars（网络）、WCDB（数据库） | 经 C ABI SDK 直接编译复用 |
| 界面层 | 各平台各写一套 | 用 `phone.Ui` 重写：按 [10](10-keyboard-interaction-model.md) 的按键语法描述页面和动作，不画像素 |
| 小程序 | 自有 JS 运行时：逻辑层（V8 / JavaScriptCore）+ 视图层（WebView 或自研 Skyline） | 逻辑层照搬；视图层把组件映射成 `phone.Ui` 节点（原型 `apps/miniapp` 演示了这一结构）；子树委托（[11](11-platform-architecture.md) §10） |

## 8. 技术之外的门槛

| 门槛 | 说明 | 平台能做的 |
|------|------|-----------|
| 用户规模 | 大厂只为有规模的平台适配（KaiOS、手表版微信的先例，见 [09](09-ui-feasibility-review.md) §2） | 先用自有原生应用与开放协议应用把产品做出来 |
| 金融安全认证 | 支付需要 TEE、国密、生物认证标准对接和检测 | 信任平面按这些要求设计（§4、[11](11-platform-architecture.md) §7） |
| 分发与签名 | 应用商城、签名协议、更新 | `.phoneapp` 签名体系（[07](07-ecosystem-and-store.md)） |
| 合规 | APP 备案、个人信息保护 | 系统级权限提示与隐私面板，降低厂商合规成本 |
