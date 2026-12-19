# 开发者文档：能力与接口

> 面向在本平台上开发应用的厂商和个人开发者（系统名 Kario，见 58（内部文档） §1）。
> - 本文和代码一致：能力目录对应 `ui/caps.go` 和 Shell 的权限表，`shell/apidoc_test.go` 会检查每个能力都在本文里出现，新增能力不写文档，测试就会失败。
> - 标「**未实现**」的是计划。
> - 协议版本 `phone.ui/0`，还没有冻结，兼容策略见 [11](11-platform-architecture.md) §11。

## 0. 为什么在这个平台上开发

| 你得到什么 | 说明 |
|------------|------|
| **写一次界面，所有形态都能用** | 应用只描述「有什么内容、能做什么」（语义界面），焦点、菜单、软键、返回、输入法、排版都由系统负责。同一个应用不改一行，就能跑在竖屏九宫格、直板全键盘、横屏宽键盘三种机型上，也能在终端里运行 |
| **任何语言都能写** | 应用和系统之间是 fd 3 上的 JSON 行协议。Go 有 SDK；Python 不用 SDK 也只要几十行（`apps/hello-py`）；小程序用 JS 或 TypeScript |
| **省资源** | 同一个聊天应用，语义界面版在设备上占内存 66 MB、启动 1.1 秒；Web 版是 413 MB、6.7 秒（[15](15-web-vs-semantic-benchmark.md)）。低价机型也跑得动 |
| **难做的事系统替你做好** | 可信支付确认（所见即所签）、设备认证证书链、扫码只给结果、系统来电界面、推送（应用不用常驻）、共享内存音频、相册选择器。你的服务端可以用系统给的验证库核对签名 |
| **安全默认就有** | 每个应用独立 uid 和沙箱。你的数据别的应用碰不到，系统界面也不会被别的应用仿冒 |
| **好测试** | 同一份按键脚本能在开发机终端、像素渲染器和真机上跑完整链路（§10） |
| **开源** | 平台和 SDK 以 Apache-2.0 开源（58（内部文档） §3.1），可以在上面做闭源应用，不会被一家公司卡住 |

## 1. 应用由什么组成

一个应用是一个目录：`manifest.json`、可执行文件（TypeScript 应用是编好的 `main.js`，§9.2）、可选的图标 `icon.png`。

| 清单字段 | 说明 |
|----------|------|
| `id` | 反向域名，全局唯一，如 `com.example.notes`；`system.` 开头的留给系统 |
| `name` / `icon` / `icon_image` | 名称；文本界面用的单字图标；像素界面用的 PNG（应用目录内，≤ 512 KB，≤ 256×256） |
| `description` | 一句话说明 |
| `exec`、`args` | 启动的程序和参数 |
| `runtime`、`main` | `"runtime": "js"` 是 TypeScript 应用（§9.2）：不写 `exec`，系统用 `kario-jsrt` 运行包根目录下的模块 `main`（缺省 `main.js`）；包里不能有可执行文件和字节码，机器码只能是 `native` 声明的模块。不写 `runtime` 是自带程序的应用 |
| `native` | TypeScript 应用带的原生模块（§9.3）：`["imgproc"]`，至多 32 个，名字 `[a-z][a-z0-9_]*`、至多 32 个字符；每个是包里的 `lib/<架构>/<名字>.so`。带它的应用照原生应用审核，每个版本都进人工审核 |
| `permissions` | 要用的权限（§6），没声明的能力一律拒绝 |
| `purposes` | 每个运行时权限的用途：`{"camera": "扫码付款"}`，1–80 个字，授权框里显示；声明了运行时权限却没写用途的应用装不上（§6） |
| `privacy` | 隐私标签：哪些数据发出手机、做什么用（`collects`），哪些只在手机上用（`local`），商店的「详情」页显示；写了就要和权限对得上；能上网（`net`）的应用不写，官方商店拒收（已上架的应用的更新有宽限期，宽限期里上架的显示「没有提供」），设备上照装（[33](33-app-guidelines.md) §3） |
| `background` | 后台模式：`voip`（要有 `voip` 权限）、`audio`（正在播放时不冻结）、`location`（用户「始终允许」位置、正在持续定位时不冻结，§4.7） |
| `requires` | 运行依赖，如 `["python3"]`，缺了就不显示这个应用 |
| `order` | 系统镜像里的应用在主菜单里的位置；从商店装的应用排在它们后面，按第一次安装的先后，不管它写的 `order`。分享面板、意图选择也按这个顺序列应用，用户没挪过的卡在卡顺序里也是（[30](30-nfc.md) §6.4） |
| `share` | 能从分享面板接收什么：`text`、`image`、`link`、`file` 的组合（§4.9） |
| `intents` | 能替别的应用做的事：`[{"action", "label"}]`，最多 8 个；`action` 是小写的名字（如 `pay`），`label` 1–8 个字（§4.10） |
| `links` | 应用打开的链接（§1.1）：`["examplepay:", "https://pay.example.com/kpay"]`，最多 8 个，不重复。URL scheme 写成 `<scheme>:`：小写字母开头，2–32 个小写字母、数字或 `+ . -`，网页和系统自己的（`http`、`https`、`tel`、`sms`、`mailto`、`intent`、`javascript` 等）不行；https 链接写成 `https://<域名>[/<路径>]`：域名小写，不带端口、查询、`#`、`%`、通配符，路径只有字母、数字和 `- . _ ~ /`，至多 128 字节。网页走到这样的链接时系统问用户要不要用这个应用打开，用户选了才打开；商店装的应用的 https 链接要商店验证过域名才起作用 |
| `commands` | 贡献给命令面板的入口：`[{"id", "label", "arg"}]`，最多 8 个，标签 1–16 个字（装应用时检查；系统镜像里的设置每一项都是一条，标签就是那一项的标题，至多 32 个字）。命令面板里打了字才列出它们（「应用名 · 标签」），空着时不列，免得盖住本页的动作。用户选中，系统就用 `arg` 作深链接打开应用（如电话的「最近通话」是 `log`）；应用已经在运行时收到 `open` 事件，这也算一个动作，应用处理完以前按的键等它（[11](11-platform-architecture.md) §「一次一个动作」）；没在运行时带着它启动，答复 `start` 以前按的键也等它 |
| `settings` | 应用的设置：`[{"key", "title", "type", "default", ...}]`，`type` 是 `toggle`（开关）、`choice`（选项，带 `choices`）、`number`（数字，带 `min`、`max`、可选 `step`，系统给 +/− 两个动作）或 `text`（一行文字，`max_len` 默认 64 个字，不能有换行和制表符）。由系统在「设置 › 应用 › 应用设置」里统一呈现、保存并核对类型和范围，应用不用自己画设置页；用户改了以后应用收到 `settings` 事件，用 `app.settings` 读当前值：在后台被冻结的应用为此解冻几秒（和推送一样，不计每小时的唤醒次数），它的待机小组件马上跟着改；没在运行的应用启动时读 |
| `widget` | `true` 时应用可以用 `widget.set` 在待机界面放一行字（最多 32 个字，显示为「应用名：内容」，最多 3 个应用）；用户在待机界面按 ↓ 选中这一行、按 OK，系统用这一行的 `arg` 作深链接打开应用 |
| `version` | 版本号，打包时写进签名（§12）；商店只收点分数字（`1.0`、`2.13.1`，至多 8 段、每段至多 9 位），按它比新旧；手机上的商店应用也只列出应用 ID 和版本号合这个样子的条目（它们拼成下载的文件名和地址） |
| `min_platform` | 应用能跑的最低平台级别（§2.2），整数；不写或 `0` 是任何级别。比系统新的，安装器拒装、商店不列出；`kario new` 写上 SDK 的级别 |
| `paid` | `true` 是付费应用（§4.13，[07](07-ecosystem-and-store.md) §8）：价格在商店后台设，没定价的不上架；系统在安装前和每次启动前离线核对手机上的 Kario 账号买过它，没买的、退了款的不装也不启动。同一个商店最新的目录把它列为免费时照常运行 |
| `capabilities` | 应用离不了的能力版本（§2.3）：`["media.list@2"]`，不写就是没有。这台手机不提供其中任何一个（更新的版本、已经移除的版本、没有这个能力）时安装器拒装，已经装好的不启动；`kario manifest check`、`kario build` 和商店还要每个版本的级别不高于 `min_platform`。broker 不因此只让应用用这几个 |
| `notify_actions` | 系统替应用显示推送通知（只带标题、正文的推送）时挂在通知上的动作：`[{"id", "label", "key", "input"}]`，如聊天示例的「回复」。用户在通知中心选中后，系统在后台把 `notif_action` 交给应用，不把它带到前台；带 `input` 的先弹系统的输入界面（快捷回复），文字放在消息的 `text` 里。应用自己发的通知（`notify`）在 `actions` 里带同样的动作 |
| `nfc` | 应用的非接触卡（NFC 卡模拟，[30](30-nfc.md) §6）：`[{"id", "category", "description", "aids", "requires_unlock", "express", "se", "se_reader", "se_routes", "locales"}]`，最多 8 张；`category` 是 `payment`（只给默认付款应用、只在解锁时应答）或 `other`；`aids` 是十六进制的 AID（5–16 字节，一个 AID 只在一张卡里，PPSE 只在付款卡里）；`express: true` 的 `other` 卡可以被用户设成快捷交通卡（息屏、锁着也能刷）；`se: true` 的卡 applet 在安全芯片里，`se_reader` 选哪块（`eSE1` 或 `SIM1`，§4.11.1）；`locales` 按语言给卡名。要声明 `nfc` 权限。`se_routes` 给读卡器不发 AID 的 `se` 卡用：`nfc-a`、`iso-dep` 或 `felica:<系统码>`，每个值只写在一张卡上；系统照用户的卡顺序把每条给一张卡（§4.11.1，**未上真机**） |
| `filing` | APP 备案号（如 `京ICP备2026001234号-1A`）。商店后台检查格式，在应用页公示；在国内公开的商店里没有备案号的应用不能上架（[07](07-ecosystem-and-store.md) §4.1） |
| `lang`、`locales` | `lang`：清单里这些文字是用哪种语言写的（`zh-Hans`、`zh-Hant`、`en`、`es`，不写是 `zh-Hans`）。`locales`：同样的文字在其他语言里怎么写，按语言给出，没译的项不写：`{"es": {"name": "Notas", "description": "…", "settings": {"sort": {"title": "Orden", "choices": ["Fecha", "Nombre"]}}, "purposes": {"camera": "…"}, "commands": {"log": "…"}, "intents": {"pay": "…"}, "notify_actions": {"reply": "…"}}}`。`settings` 按设置键给 `title` 和与 `choices` 一一对应的显示名（应用存的值不变），`commands`、`notify_actions` 按 `id`，`intents` 按 `action`。系统按设备语言的回退链（§9.1）取用，主菜单、切换应用、权限框、设置 › 应用 › 应用设置都显示设备语言的名字，选项也显示译名（`settings.apps` 的 `labels`）。装应用时和商店后台都核对：只能是这四种语言，长度限制和清单本身一样（名字 1–32 个字），不能翻译清单里没有声明的设置、权限、命令、意图或通知动作；商店目录的条目带上名字、简介和用途的译文 |
| `granted` | 预授权，**只对系统镜像里的应用有效**，安装器会拒绝这个字段；Shell 也只认系统镜像里的应用的（2026-12-13 以前装进来的应用的清单里要是带着它，照样生效，`TestPresetGrantsOnlyForSystemApps`，改之前失败） |

### 1.1 打开应用的链接（URL scheme、https 链接）

网页要把用户交给应用（H5 收银台拉起钱包付款、商品页打开商城应用），对标 Android 的 URL scheme 和 App Links、iOS 的通用链接：

- 应用在清单的 `links` 里声明它打开的链接：一个 scheme（`examplepay:`，这个 scheme 的任何链接），或者一个域名下一个路径的 https 链接（`https://pay.example.com/kpay` 管 `/kpay` 和 `/kpay/…`，不管 `/kpayx`；不写路径是整个域名；端口只认不写和 443）。
- 网页走到声明过的链接时（点链接、脚本跳转、提交表单、服务器重定向），系统在网页上面问：「<网页所在的应用>里的网页 <域名>想用「<应用>」打开链接：」加上链接，OK 是「用<应用>打开」，返回就留在网页里；几个应用声明了同一个链接时列出来让用户选（同分享面板，按主菜单的顺序）。**网页自己打开不了应用**，没有不问用户就打开的路：用户说了不以后，这个网页视图要等用户在页面里再按一次 OK（或提交表单）才能再问，在页面里移动不算，所以网页不能一直弹；同一时间只问一次；网页所在的应用不在前台时不问；对话框出来的头 0.5 秒里按的 OK 不算回答（和别的系统对话框一样）。
- scheme 的链接网页视图本来就不打开（只认 http、https、about、data、blob），系统用问用户代替了原来的只记日志；https 链接照常在网页里打开（网站自己的落地页，没装应用的手机看它），问的框盖在上面，在同一组应用的链接之间走（同一个网站里翻页）不再问。应用自己网页里的链接不问它自己。
- 用户选了以后应用被打开（或收到 `open` 事件），深链接是 `link:`（`ui.LinkPrefix`）加上 `ui.Link` 的 JSON：`{url, from, from_name}`。`from` 是系统看到的来源，冒充不了：网页的源（`https://shop.example.com`，带端口时带端口）；没有源的页面（`data:`）和应用自己叫网页视图打开的链接（节点的 `src`）是网页所在的应用的 ID。`from_name` 是给用户看的（「网页 shop.example.com」，不安全的 http 页面带 `http://`）。`from` 说的是当时显示的是哪个网站的页面：页面里别的网站的框架（iframe）走的链接也算这个页面的。
- NFC 标签上的链接也一样交给声明了它的应用（2026-12-13，[30](30-nfc.md) §8.4）：用户贴上标签，「NFC 标签」弹层底下写「OK 用「<应用>」打开」，OK 就打开；`from` 是 `nfc:tag`（`ui.LinkFromTag`），`from_name` 是「NFC 标签」。标签谁都写得了，没有谁替它担保：付款应用不能把标签上来的订单当成哪个网站的订单（订单的 `app` 对不上，§4.10），只能像扫到的码那样让用户确认。
- 系统镜像里的应用的 https 链接都算；商店装的应用，https 链接只在**商店验证过那个域名**时算，没验证的照装，那条 https 链接不起作用，scheme 照样起作用；`kario run` 的开发中应用不认 https 链接（开发者在开发者模式下用自己的开发商店签包和授权）。
- 日志只记链接的 scheme 和域名，不记它带的东西（订单、令牌）。

**域名怎么验证、手机上怎么离线核对**：像 Android App Links 的 Digital Asset Links 一样由网站说了算，但不是手机去问网站，而是商店审核时问一次，把结果签进包里：

1. 商店审核时，对清单里 https 链接的每个域名取 `https://<域名>/.well-known/kario-app-links.json`（`pkg.LinksPath`）：`{"apps": [{"id": "<应用 ID>", "developer_key": "<开发者公钥，base64，和开发者证书里的一样>"}]}`，里面有这个应用和它的开发者的钥匙，这个域名才算验证过。
2. 商店把验证过的域名签成一份授权（`pkg.Links`：`{domains, store, sig, key}`，至多 8 个域名），签在 `phoneapp-links/1\n<商店>\n<应用 ID>\n<开发者公钥>\n<域名，一行一个>` 上，放进包的 `META/signature.json` 的 `links`，和开发者的签名在一起（`pkg.Store.GrantLinks`、`pkg.AddLinks`）。开发者的签名不覆盖它（商店在开发者签过以后才加），所以加进去不用开发者重签，不认识 `links` 的旧系统照常验包。
3. 手机要打开 https 链接时，从装好的应用目录读这份授权，先照装应用、启动应用时那样验开发者的签名，再用手机信任的商店根（系统镜像的、出厂的，开发者模式下加上开发者的）验授权：是给这位开发者发证书的那家商店签的、是这个应用、是这位开发者的钥匙、域名都合格（`pkg.LinkDomains`）。全在手机上，没有网络请求；应用换了开发者钥匙，授权就不算了。
4. 网站撤回（把应用从 `kario-app-links.json` 里拿掉）在应用的下一个版本审核时生效，已经装好的版本里的授权一直算，和 Android 在安装时验证一次一样。

- **未实现**：商店那一侧（审核时取 `kario-app-links.json`、签授权放进包）：Go 库有了，商店后台（`appstore/`）还没调用，所以现在只有开发者自己的开发商店签得出授权；短信里的链接打开应用（短信应用还不让链接可点，要先有请系统打开链接的能力 `link.open`，[19](19-core-apps.md)）；在地址栏里输入 scheme 的链接走的是同一条路（浏览器打开它，网页视图不打开，系统问用户），没有单独测过。
- 参考：支付示例声明 `examplepay:`，接 H5 收银台的付款链接（§4.10「付款订单」）。
- **未上真机**：scheme 的跳转、重定向和 https 链接的跳转要在 phone-webview（WPE WebKit）上走一遍；开发机上的测试是给 Shell 模拟 phone-webview 发来的消息。

## 2. 协议

系统启动应用时把一个 Unix 套接字放在 fd 3（环境变量 `PHONE_UI_FD`），另外给出 `PHONE_APP_ID`、`PHONE_DATA_DIR`（应用自己的数据目录，也是 `HOME`）、`PHONE_LANG`（界面语言，§9.1）、`PHONE_PLATFORM`（系统的平台级别，§2.2）和 `TZ`（时区，IANA 名称，如 `America/Mexico_City`）。要连服务器的应用也从环境变量得知地址：`PHONE_CHAT_SERVER`（聊天示例的服务器 `phone-chatsrv`）、`PHONE_STORE_SERVER`（商店后台）、`PHONE_PAY_SERVER`（付款应用的服务器，飞钱的 `phone-paysrv`，在 kario-os/feiqian；2026-12-12 起）、`PHONE_MESSAGING_SERVER`（产品的即时通讯应用自己的服务器，比如鸿雁的；2026-12-13 起）。开发机上和自测里，Shell 自己起前三个服务器，各用一个空闲端口，把它们写下的地址交给应用（服务器的地址文件里有了地址才算起来了，那时读到的就是这次运行里一直交出的；2026-12-13 以前 `phone-storesrv` 先建好空文件再写地址，忙的机器上 Shell 正好在中间读到空的，这次运行里商店都写着「没有配置商店后台」，现在它和 `phone-chatsrv` 一样整个写好再换上去：`cmd/phone-storesrv` 的 `TestAddrFileAppearsWhole`、`programs/shellcmd` 的 `TestAppsGetAnAddressWrittenLate`，都在旧代码上失败）；`phone-paysrv` 只在装了时起（和 `phone-shell` 在同一个 `bin` 目录里，比如带飞钱的镜像），它的账本在运行目录旁边的 `paysrv/`（开发机上是 `~/.local/state/phone-sim/paysrv`），算服务器的，恢复出厂碰不到，它认设备自己的根（`factory/root.pub`）。手机上 Shell 交出的是它自己的环境：它的单元先给聊天和商店本机的默认地址，再读产品的 `services.env`（[11](11-platform-architecture.md) §15）；镜像不给 `PHONE_PAY_SERVER` 时这个变量不设，飞钱用自己的默认地址（`http://127.0.0.1:8796`，它的 `phone-paysrv.service`）。开发机上用替身程序测过（`programs/shellcmd` 的 `TestAppsGetThePayServer`、`TestPaysrvStartsWhereInstalled`、`TestNoPaysrvWhereNotInstalled`）；和真的 `phone-paysrv`、在带飞钱的镜像上自测**未验证**，**未上真机**。`PHONE_MESSAGING_SERVER` 只由产品给：Shell 不为它起服务器，在哪儿都只交出自己环境里的值（手机上是 `services.env` 写的，开发机上是启动 Shell 时设的）；没有时这个变量不设，应用用 `PHONE_CHAT_SERVER`，和以前一样（`programs/shellcmd` 的 `TestAppsGetTheMessagingServer`；**未上真机**）。在设备上装了自己服务器的层，可以给 `phone-display.service` 加一个 drop-in（`Environment=PHONE_MESSAGING_SERVER=…`）当默认地址，`services.env` 写了的仍然盖过它（systemd 的 `EnvironmentFile` 盖过 `Environment`；在镜像上**未验证**）。这个变量只说服务器在哪，它讲什么协议是应用自己的事。设备的时钟本身是 UTC；时区在应用启动时给出；应用运行期间时区变了（用户改了、换了网络），系统发 `time.zone` 事件（§5），Go、C 的 SDK 和 TypeScript 运行时收到后先把新时区设进 `TZ`（`localtime`、`Date` 随之改变），再交给应用（kario-jsrt 经它链接的 C 接口，Node.js 下是运行时自己：`jsrt` 的 `TestTimeZoneEvent`、`TestNodeTimeZoneEvent`）。Go 的 SDK 另把生效的时区记在自己那里：`sdk.Now()` 在这个时区里，存下的时刻用 `sdk.Zone()` 换算（`time.Unix(at, 0).In(sdk.Zone())`）；它不改写 `time.Local`，进程里的 goroutine 随时在读它（`time.Now`、`log`），改写是数据竞争，所以 `time.Local` 和直接用 `time.Now()` 的停在应用开始时的时区。Go 在第一次用到 `time.Local` 时才从 `TZ` 读出它，`sdk.New()` 先读一次，事件后来设的 `TZ` 就只给应用启动的进程（`sdk` 的 `TestTimeZoneEvent`、`TestZoneChangeWhileNowIsRead`；`TestLocalKeepsTheStartZone` 让在 Asia/Shanghai 开始的应用在什么都还没读 `time.Local` 时收到 Europe/Madrid 的事件，`time.Local` 仍是 Asia/Shanghai；2026-11-28 以前 `sdk.New()` 不先读，这样的应用把 Europe/Madrid 当成了自己的 `time.Local`，直接用 `time.Now()` 显示的时刻要看应用最早什么时候读钟，这次启动和下次可能不一样）。自测拨 Shell 的钟时（`timeshift`、`clock-at`，[40](40-testing.md) §2），应用读到的钟跟着它：启动时给出 `PHONE_CLOCK_OFFSET_MS`（比机器的钟快多少毫秒，慢为负；没拨时不设），运行中拨了发 `time.clock` 事件（§5）；Go SDK 的 `sdk.Now()`、kario-jsrt 和 Node.js 下的 `Date`（`new Date()`、`Date()`、`Date.now()`）都加上这个偏差，在应用收到事件之前（`sdk`、`jsrt` 的 `TestClockEvent`，`jsrt` 的 `TestNodeClockEvent`，`shell` 的 `TestClockTellsApps`）；C 的 SDK 还不加（**未实现**；Rust、Python 没有讲协议的 SDK，直接讲协议的程序要自己读这个变量），Go 应用里直接用 `time.Now()` 的也不跟（天气、聊天示例、支付示例、电话、浏览器、小程序里还有，多是量时长和起编号）。量时长用单调的 `time.Now()`、`time.Since`，不用 `sdk.Now()`。每条消息是一行 JSON，`t` 字段区分类型：

| 方向 | `t` | 作用 |
|------|-----|------|
| 应用 → 系统 | `hello` | 第一条消息，带 `proto: "phone.ui/0"`；说得了几个主版本的应用另带 `protos`（§2.1，四个 SDK 都会）。还没收到 `start` 就收到 `resync` 时再发一次，一模一样（见下面的 `resync`） |
| | `reset` / `push` / `replace` / `update` / `pop` | 管理页面栈：重置、压入、替换栈顶、按 `id` 更新、弹出。`update` 只改栈里有的页面；Go SDK 对栈里没有的页面干脆不发，一次刷新许多页时不占 Shell 读这个应用的配额（§8.1），应用回 ping 不会因此变慢。`update` 以后，更新前屏幕上露出来的第一个有 `id`、更新后还在的节点留在屏幕上原来的地方，它上面加了、删了什么都一样（滚动锚定，和 CSS 的 `overflow-anchor`、安卓 RecyclerView 一样；按键和手指拖着时都是，渲染器就是屏幕时（phone-paint）经 [23](23-renderer-protocol.md) §4 的 `scroll.anchor`，按键时 2026-12-12 起）；焦点照旧留在屏幕上。页面露着它的顶上时不锚定，上面加的照常露出来，带 `view`（§3）的页面除外：它是边翻边往上加载的。不该留在原处的节点（排在最上面、每次加载都还在的「更早的消息」那一行）每次换一个 `id`，留在原处的就是它下面的那一条（聊天示例这样做；2026-12-09，开发机上 ✓，`shell` 的 `TestViewAnchorWithKeys`、`TestViewAnchorAtTheTop`、`TestViewAnchorUnderAFingerOnPhonePaint`、`TestViewAnchorByKeysOnPhonePaint`，**未上真机**） |
| | `toast` / `notify` | 提示条；通知（`kind: "call"` 是来电，需要 `voip` 权限，一个应用的来电一分钟最多响 10 次，§3） |
| | `withdraw_call` | `value`：应用自己的一个来电通知（`kind: "call"`）的 `id`。对方在接听前挂断了：系统马上撤掉这个来电的界面和铃声，当成没接的来电（§3）。平台级别 2 起（2026-12-15）；旧系统不认识，照 §2.1 忽略，来电照样响到 60 秒 |
| | `req` | 请求能力：`req`（编号）、`cap`、`args` |
| | `pong` | 回答 `ping`，带同样的 `value` |
| | `state` | `data`：重建页面要的东西（至多 64 KB 的 JSON）。系统在内存紧张时结束了后台的应用，下次启动时原样交回（`start` 的 `data`，[17](17-app-sandbox.md) §5.3）；SDK 在每次离开前台时、收到 `stopping` 事件时（§5）向应用要（Go 的 `OnSave`、TypeScript 的 `save`）、发出 |
| 系统 → 应用 | `start` | 启动，`value` 是启动参数（深链接）；`data` 是上一个进程交来的 `state`（只在系统结束了它、用户又回来时才有；Go SDK 的 `Restore`）；`proto` 是系统选定的协议版本（§2.1）；`net` 只在有 `net` 权限的应用启动时就没网时才有：紧跟着 `start` 的那个 `net.state` 事件的值（对象，不是字符串），TypeScript 的运行时在调 `start` 的处理函数之前先读它（§9.4 的「网络不在」）；没有它就当网络在，和以前一样 |
| | `action` | 用户触发了动作：`screen`、`node`、`action`、`value`、`fields`（页面上所有输入框的值） |
| | `popped` / `lifecycle` | 页面被返回键关掉；前台 / 后台 |
| | `res` | 能力的结果：`req`、`ok`、`data` 或 `err`；带文件时有 `fds`（§7） |
| | `event` / `notif_action` | 系统事件（§5）；用户在通知上的操作 |
| | `ping` | 系统检查应用有没有卡住：用户操作之后发出，应用要在处理动作的同一个循环里回 `pong`（Go SDK 自动回）。前台应用 5 秒没回，系统弹框「没有响应」，用户可以等待或关闭它；应用的进程等 CPU 的时间不算（最多不算 10 秒，[17](17-app-sandbox.md) §5.2）。Shell 自己的循环也被看着：停住 60 秒时 systemd 重启 Shell（`WatchdogSec`，[40](40-testing.md) §6），应用接着跑，由新的 Shell 接过去，都算在后台；新的 Shell 起来后对用户说一次「系统界面刚才没有响应，已经重新启动」（[17](17-app-sandbox.md) §5.2），应用不会收到什么 |
| | `resync` | 接管这条连接的新 Shell 发出（前一个 Shell 崩溃或重启了，应用进程没动）：应用要把页面栈重新发一遍，先 `reset` 第一页，再逐页 `push`。前一个 Shell 读了却没回复的请求不会再有回复（连接上还没被读的，新 Shell 会读并回复，`shell/handoff.go` 的 `Adopt`）：SDK 让还在等的调用都以 "the shell restarted" 失败，之后到的回复丢掉（C SDK 把它作为 `res` 交给应用）。还没收到过 `start` 的应用（前一个 Shell 读了它的 `hello`，`start` 没发到它就走了）先再发一次 `hello`：新 Shell 在这条连接上还没收到过 `hello`，像启动任何应用那样回 `start`（不带深链接：前一个 Shell 启动它时带的没有交过来）；以前它被当成已经启动，屏幕一直是「正在启动…」。这既不是新消息也不是新字段：以前的 Shell 同样回 `start`，不再发 `hello` 的旧应用照旧。Go SDK 自动处理（它记着页面栈；页面以外的状态可在 `OnResync` 里刷新，`start` 以前不调它），C SDK 由库自己再发 `hello`，再把 `resync` 交给应用，还在等的 `phoneui_call` 以「the shell restarted」返回，和别的 SDK 没回的调用一样失败；两个 TypeScript 运行时和 Go SDK 一样，`start` 以前不调 `resync` 的处理函数。开发机上测过（`shell` 的 `TestStartLostInARestart`、`TestAdoptedAnswersWithItsPages`，`sdk` 和 `jsrt` 的 `TestResyncBeforeStart`，`jsrt` 的 `TestNodeResyncBeforeStart`，`sdk/c` 的 `test_phoneui.c`），**未上真机** |

最小的例子（Python，不用 SDK）：

```python
send({"t": "hello", "app": os.environ["PHONE_APP_ID"], "proto": "phone.ui/0"})
for line in rx:
    msg = json.loads(line)
    if msg["t"] == "ping":
        send({"t": "pong", "value": msg.get("value", "")})
    elif msg["t"] == "start":
        send({"t": "reset", "screen": {"id": "main", "title": "你好", "body": [
            {"kind": "button", "id": "inc", "text": "点我",
             "actions": [{"id": "inc", "label": "点我", "primary": True}]}]}})
```

### 2.1 兼容规则

握手：`hello` 的 `proto` 写 `phone.ui/<主版本>[.<次版本>]`，这一版系统说 `phone.ui/0`。系统接受它说的主版本的任何次版本（`phone.ui/0`、`phone.ui/0.3`）；不写版本的应用按系统自己的主版本对待（记一行日志）。说得了几个主版本的应用在 `protos` 里列出全部，`proto` 写其中最老的（不会协商的旧系统只看它），系统取两边都说的最新的一个；没有共同的主版本时系统结束应用，崩溃记录写明「protocol version」，并提示用户「与当前系统版本不兼容」。系统在 `start` 的 `proto` 里说它选了哪个（旧系统不带这个字段：那就是 `hello` 的 `proto`），此后两边都按它说话。重复的 `hello` 不理会：一个 Shell 在一条连接上只认第一个（接管连接的新 Shell 没收到过，应用在 `start` 以前回 `resync` 的那个就是它的第一个，§2 的表）。握手本身（`hello` 的 `proto`、`protos`，`start` 的 `proto`）在所有主版本里都一样。

| 变化 | 次版本里可以 | 只能在新的主版本里 |
|------|------|------|
| 消息类型、字段、能力、事件、节点类型、错误文字 | 新增（新字段都是可选的） | 改名、删除 |
| 字段的 JSON 类型和含义 | 不变 | 改变，或者可选改成必填 |

能力的参数或结果要变成右边一栏那样时，不必等新的主版本：给这个能力加一个新版本（`name@2`），旧版本照样提供（§2.3）。

不认识的东西怎么处理：

- 不认识的字段：Shell 和 Go SDK 都忽略，不拒绝多出来的字段。
- 应用发来不认识的消息类型：忽略，每种类型每次运行只记一行日志，不算错误，应用不会因此被结束；新应用在旧系统上用不上新消息，但照样能跑。系统发来的消息类型应用不认识时也要忽略（Go SDK 就是这样）。
- 不认识的能力：`res` 带 `err: "unknown capability \"…\""`（不提供的版本、已经移除的版本也这样开头，后面写明提供哪些版本，§2.3；系统列着、却没有哪一部分提供的能力是系统自己的毛病，也立即这样回，以 `: not served by this system` 结尾（`ui.ErrCapNotServed`），Shell 的日志记下应用和能力，以前这种请求得不到回复，应用一直等到自己的期限）；不认识的节点类型：两个渲染器都不画；不认识的事件名：应用忽略。
- 不是 JSON、字段的 JSON 类型不对、嵌套超过 10000 层的行：丢掉并记日志；一次运行里到第 16 行时系统结束应用（§8.1）。

主版本：Shell 自己的形式（`ui.Msg` 和 `ui` 包里的类型）总是最新的主版本（`ui.ProtoMajor`）。过渡期里 Shell 同时说它前面的一个主版本，至少一个发布版：`shell/protover.go` 的 `protoVersions` 里那一项把应用发来的旧版消息转成 Shell 的形式、把 Shell 发出的转成旧版的（`in`、`out`，按消息的字段，JSON），转不了的应用消息当格式错误丢掉（§8.1 的计数）；说旧版的应用在日志里记一行，带差别。Shell 重启后接管应用时（systemd 的 fd store、原地重启），连接的名字带着应用说的旧主版本（`app-<应用>-<pid>.v<主版本>`），新的 Shell 照样转；新 Shell 不说那个主版本就关掉这条连接。

| 主版本 | 和 Shell 自己的形式的差别 | 系统接受 |
|------|------|------|
| `phone.ui/0` | 就是 Shell 自己的形式，不转 | 现在，唯一的主版本 |

到现在还没有过主版本变化，所以这张表只有一行。机制在开发机上用一个只在测试里编出来的 `phone.ui/1` 走过一遍（三处不同：`toast` 叫 `notice`、文字在 `body` 里；`action` 用 `page` 指页面；`resync` 叫 `resend`），见下面的「怎么验证」。

SDK 这边（Go 的 `sdk`、C 的 `sdk/c`（kario-jsrt 也经它讲协议）、Node 下的运行时 `sdk/ts/node/runtime.mjs`）都会协商：一个主版本和 SDK 自己的形式（`ui` 包的、`PHONEUI_PROTO`）差在哪，写成改名的规则（`ui.ProtoForm`：一条规则把消息类型 `t` 改名成 `as`、把这种消息（不写 `t` 时是每种消息）里的字段从自己的名字改成那个主版本的名字），四个 SDK 读的是同一种 JSON。SDK 说得了不止一个主版本时，`hello` 的 `proto` 写最老的、`protos` 从新到旧列出全部；`start` 到来以前发的消息先留着（那时还不知道系统选了哪个）；`start` 里的 `proto` 说了哪个就按哪个的规则改名，发出的从自己的形式改成它的，收到的改回来，那个主版本没有的消息类型丢掉；`start` 不带 `proto`（不会协商的旧系统）就按 `hello` 的 `proto`。只说一个主版本时什么都不变：只发 `proto`，不留消息、不改名。现在只有一个主版本，所以 SDK 里没有别的主版本的规则；测试用环境变量 `PHONE_UI_TEST_FORMS`（`ui.EnvTestForms`，系统从不设它）把那个只在测试里有的 `phone.ui/1` 交给 SDK。到真的换主版本时，SDK 把旧主版本的规则编进去（照下面第 4 步），Shell 那边的 `protoVersions` 也可以用同样的规则（`ui.ProtoForm` 的 `FromMajor`、`ToMajor` 就是 `in`、`out`）。改名表达不了的变化（字段的类型或含义变了）要各个 SDK 另写代码，**未实现**（还没有这样的变化）。

引入一个新的主版本（比如 `phone.ui/1`）时：

1. 在这份文档里写出变什么，要删的先标成「弃用」（见下面）；新主版本也是一个新的平台级别（§2.2）。
2. `ui` 包改成新主版本的形式（`ui.Proto`、`ui.ProtoMajor`、改了的类型），Shell 和系统自带的应用跟着改；`shell/protover.go` 的 `protoVersions` 第二项放旧的主版本，带 `changes`、`in`、`out`；上面的表加一行。
3. `shell/testdata/compat/` 里旧主版本的录音经 `in` 照样要被接受（`TestCompatTranscripts`），`make compat-old` 用旧提交编出的应用对着新的 Shell 跑。
4. SDK 改说新主版本，过渡期里两个都说：`hello` 带 `proto: "phone.ui/0"` 和 `protos: ["phone.ui/1", "phone.ui/0"]`，按 `start` 的 `proto` 说话（没有这个字段的是旧系统：说 `phone.ui/0`）。
5. 至少一个发布版以后，从 `protoVersions` 去掉旧的一项：只说旧版的应用从此被拒（崩溃记录和提示同上）。

弃用：要删掉的消息类型、字段或能力先在本文档标成「弃用」，至少保留一个主版本，下一个主版本才删。被新版本取代的能力版本按 §2.3 的规则移除。

怎么验证：`shell/testdata/compat/` 里是系统自带的应用在一次自测里发出的消息（每个应用一份，按消息的结构去重；`PHONE_COMPAT_RECORD=1 go test ./shell -run '^TestCompatRecord$'` 重新录），`make test` 里的 `TestCompatTranscripts` 把它们原样发给当前的 Shell：一行都不能被当成格式错误或不认识的消息，能力都要认识，请求都要有回复，应用不能被结束；`TestProtoVersions` 查握手的版本规则；`ui` 的 `TestNegotiate` 查版本名和协商；`shell` 的 `TestProtoTransition` 用上面那个只在测试里有的 `phone.ui/1`：假的应用（测试程序自己起的进程）在 `start` 里得知是 `phone.ui/1`，它的消息转成 Shell 的形式、Shell 的转成它的，它发来 Shell 形式的 `toast` 当格式错误丢掉，两个都说的应用拿到较新的，只有一个主版本时同一个应用被拒；`TestProtoAdopted`：接管过来的连接按名字里的主版本接着转，新 Shell 不说的主版本被关掉；`TestSDKProtoMajors`：四个 SDK 各一个应用（Go 的、用 `sdk/c` 现编的 C 程序、kario-jsrt 和 Node 下的同一个 `main.js`），经 `PHONE_UI_TEST_FORMS` 说 `phone.ui/0` 和 `phone.ui/1`，对着只说 `phone.ui/0` 的 Shell 讲 `phone.ui/0`、对着过渡期的 Shell 讲 `phone.ui/1`，两种情况下提示都到了、读得出动作的页面、`resync` 后重发了页面，没有一行被当成格式错误。各个 SDK 自己的测试：`ui` 的 `TestProtoForm`（改过去再改回来不变、那个主版本没有的类型报错），`sdk` 的 `TestProtoMajors`，`sdk/c` 的 `test_phoneui.c`，`jsrt` 的 `TestProtoMajors`、`TestNodeProtoMajors`（`hello` 带两个主版本、`start` 以前发的留到 `start` 以后、三种 `start` 各讲对的形式）。`make compat-old OLD_REV=<提交>` 用旧提交的源码编出应用程序，在当前的 Shell 和服务上逐个启动、按几个键：这是二进制兼容的检查（Go 应用和 Python 示例；TypeScript 和 C++ 应用不在内）。

### 2.2 平台级别

照安卓的 `minSdkVersion`：系统有一个平台级别（`ui.PlatformLevel`，这一版是 2），应用在清单里写它能跑的最低级别 `min_platform`。

- 级别怎么涨：上一个级别发布之后，第一个往协议里加东西（能力、能力的新版本、消息类型、字段、事件、节点类型、错误文字，§2.1 里次版本可以加的）或者移除一个能力版本（§2.3）的发布版把级别加 1，同一个发布版里再加的东西都算这个级别；什么都没加的发布版不涨，级别从不降。主版本变化（`phone.ui/1`）也是新的级别。
- 每个能力的每个版本记着它从哪个级别开始有（`ui/caps.go` 的 `CapLevels`，TypeScript 里是 `ui.d.ts` 的 `CapLevel` 和 `PlatformLevel`）；新加的能力或版本写上新的级别，没写的话 `ui` 的测试（`ui` 里每个 `Cap…` 常量）和 `shell` 的测试（broker 认的每个能力）都失败，`tools/tsgen` 也不生成。级别 2 是这一版加的 `media.list@2`（§2.3）、`location.background`、`net.keepalive`、`calendar.undone`、`image.put` 和 `image.drop`（§4.6）、`se.*`（§4.11.1）、`keystore.seal`、`keystore.unseal` 和 `origin.forget`（§4.1）、`backup.*`、`callwaiting.*`、`contacts.speeddial` 和 `system.licenses`（下面的能力表）、`store.*`（§4.13）、`storage.full`（§4.14）、`orientation.watch`、`orientation.stop` 和 `steps.get`（§4.15）、`speech.say` 和 `speech.stop`（§4.16），其余的能力都是级别 1。级别 2 还加了应用发的消息 `withdraw_call`（§3）。
- 安装：`min_platform` 比系统的级别高的包，安装器拒装（「需要更新的系统」）；已经装好的（系统回到了旧的槽）不启动。清单的 `capabilities` 里有这台手机不提供的能力版本时也一样（§2.3）。商店后台只收它认识的级别；手机上的商店应用带着本机的级别取目录（`GET /v1/catalog?platform=`），后台不发一个版本都跑不了的应用，系统（`pkg.catalog`）再去掉本机跑不了的：分批发布的新版本要的级别更高时，给这台手机上一个版本。
- 运行：broker 不按 `min_platform` 拦能力。`min_platform` 只保证安装的系统至少有那个级别的能力；更新的能力，应用在系统有的时候照样能用，先看 `PHONE_PLATFORM`（Go SDK 的 `App.Platform`，C 的 `phoneui_platform()`，TypeScript 的 `kario.platform`；没有这个变量的系统是级别 1），或者接住旧系统对它的回答 `unknown capability`（§2.1）。和安卓的 `targetSdkVersion` 对应的东西没有：§2.1 不许在主版本之内改变已有能力的行为，所以没有要应用声明才换上的新行为。
- `kario new` 把 SDK 的级别写成新项目的 `min_platform`；`kario manifest check` 和 `kario build` 不收比 SDK 新的级别，`capabilities` 里的版本的级别也不能比 `min_platform` 高，TypeScript 代码按名字从 `"kario"` 导入的导出也一样（§2.3）。商店后台审核时也查这两样：`capabilities`（`ui.CheckCapabilities`），和 TypeScript 应用（`"runtime": "js"`）包里的模块（`main.js`）按名字导入的导出（`ui.KarioImports`、`ui.CheckImports`，和 `kario build` 用的是同一份代码），拒绝的话和 `kario build` 一字不差。Kario Studio 的清单编辑器打开的是项目自己的清单时，把项目目录交给 `kario manifest check`（存过盘的交目录，没存盘的改动从标准输入交、带 `-dir 目录`），导入的问题在改 `min_platform` 的时候就显示在表单的这一栏旁边；存盘（清单或 `src/` 下的文件）以后再查一遍。

状态：开发机上单元测试 ✓（`ui` 的能力级别表和导出级别表、`shell` 的安装和启动、`pkg` 的目录、`appstore` 的 `?platform=` 和 `TestSubmitImportLevels`、`apps/store`、`cmd/kario` 的模板、`sdk`、`jsrt` 的 `TestPlatformLevel`、`TestKarioUIPlatform`、`TestKarioExports` 和它们的 `TestNode…`、`cmd/kario` 的 `TestKarioTestPlatform`、`TestKarioImportLevels`、`TestManifestCheckStdinDir`、`TestPreviewEval`、Kario Studio 的节点测试：表单的 `min_platform`、存过盘的项目清单交目录、没存盘的带 `-dir`，用这棵树编出的 `kario` 查出按名字导入的 `platform`）。级别 2（`media.list@2`）是第一次涨级别：表、测试、`tools/tsgen` 和 `kario new` 的模板跟着涨，开发机上单元测试、自测、兼容测试 ✓；级别 2 的系统还没有发布过，级别 1 的手机碰上级别 2 的应用只在单元测试里走过（`pkg`、`appstore`、`apps/store`），**未上真机**。

### 2.3 能力版本

能力的参数或结果要改成旧应用不认识的样子（§2.1 表里只能在新主版本里做的：改名、删字段、改类型、可选改必填、结果换个形状）时，不改这个能力，而是给它加一个新版本：有自己的参数和结果类型，和旧版本一起提供（`ui/capver.go`）。

- **名字**：应用请求 `name` 或 `name@N`（`N` 是从 1 开始的十进制数，不带前导零）。不带版本就是版本 1，`media.list@1` 和 `media.list` 是同一个：不带版本的名字是有能力版本以前的系统也认识的，所以 SDK 发版本 1 时都发它。broker 收到请求先把名字归一（`ui.ResolveCap`），此后的权限、运行时授权、位置的开关、对话框的配额、产品的能力提供方、网页能用的能力、兼容测试的计数都按归一以后的键（版本 1 是不带版本的名字，后面的版本是 `name@N`）：`sms.send@1` 要的权限和 `sms.send` 一样。
- **提供哪些版本**：`ui.CapLevels` 里每个版本一个键，带它从哪个级别开始有，同一个能力的几个版本同时提供。现在有两个版本的只有一个能力：

| 能力 | 级别 | 和另一个版本的差别 |
|------|------|------|
| `media.list`（版本 1） | 1 | 整个媒体库放在一个数组里回来；参数 `MediaArgs` 和 `media.pick`、`media.delete` 共用，不认识的 `kind` 当成 `audio`。数组超过 4 MB 的媒体库回 `the answer is over 4 MB`（§8.1） |
| `media.list@2` | 2 | 一页：`{kind?, offset?, limit?}`（`ui.MediaListArgs`，`limit` 1–500，默认 100）回 `{items, total, next?}`（`ui.MediaPage`，`next` 是下一页的 `offset`，没有它就是最后一页），顺序和版本 1 一样；参数的类型、范围、`kind` 不对都报错。为什么要它：音乐库大了（几千首，每首几百字节），版本 1 的一个回答就超过一条消息的上限（`wire.MaxLine`，4 MB）；裸数组也加不进 `total` 这样的字段。系统的音乐、图片应用用它，每次 500 项读到 `total`，两页之间 `total` 变了就从第一页重读一次（[19](19-core-apps.md) §2.2） |

- **不提供的版本**：回 `unknown capability "media.list@3" (served: media.list@1, media.list@2)`；没有这个能力时和以前一样是 `unknown capability "…"`。都以 `unknown capability` 开头，所以照 §2.2 接住旧系统这个回答的应用，在旧系统上调用新版本也接得住。不提供的版本不计进兼容测试的调用次数。
- **移除**：一个版本有了下一个版本就算被取代（`ui.d.ts` 在它上面注明），之后至少再提供 `ui.CapKeepLevels`（3）个平台级别：下一个版本在级别 L 加进来，它最早在级别 L+3 移除（`media.list` 最早在级别 5）。移除也改协议，那个发布版涨级别；移除的版本从 `CapLevels` 挪进 `ui.CapRemoved`（记着在哪个级别移除），`ui` 的测试按这些规则核对两张表（`CheckCapTables`：移除得太早、没有下一个版本、还在提供、级别还没到都失败）。移除以后，请求它回 `unknown capability "media.list@1": removed at platform level 5 (served: media.list@2)`，清单的 `capabilities` 里有它的应用装不上、已经装好的不启动。版本 1 移除以后，不带版本的名字一起拒绝，**不**改成还在提供的最老的版本：用不带版本的名字的是照版本 1 写的应用，发来的是版本 1 的参数。到现在还没有移除过版本（`CapRemoved` 是空的）。
- **清单**：`capabilities`（§1）写应用离不了的版本。安装器只能查这台手机提供不提供（应用实际调用什么它不知道）：不提供就拒装，装好以后系统不再提供的不启动（「“…”需要 …，这部手机没有」）。`kario manifest check`、`kario build` 和商店后台还查每个版本的级别不高于 `min_platform`（`ui.CheckCapabilities`）：写了 `media.list@2` 的应用 `min_platform` 至少是 2。没写在 `capabilities` 里的新版本，应用照 §2.2 先看级别，或者接住 `unknown capability`。
- **SDK**：Go 用 `ui` 里的常量（`ui.CapMediaList2`）和 `App.Platform`。TypeScript 照旧用 `call`，新版本在 `CapArgs`、`CapResult`、`CapLevel` 里是自己的键：`call("media.list@2", { kind: "audio", limit: 50 })` 的结果类型是 `MediaPage`，`call("media.list")` 还是 `MediaItem[]`；不另外生成每个能力的函数（`kario.media.list()` 这种），`call` 本来就按能力名定类型，新版本只多一个键，读起来一样清楚。被取代的版本在 `ui.d.ts` 里带一句说明（被哪个版本取代、至少提供到哪个级别），编辑器里悬停看得到；`ui.d.ts` 不列 `name@1`（写不带版本的名字，级别 1 的系统也认识）。TypeScript 用 `kario.platform` 读级别（kario-jsrt 和 Node 一样照 `phoneui_platform()` 的规则读 `PHONE_PLATFORM`，没有或不是级别时是 1），比如 `(kario.platform ?? 1) >= 2 ? call("media.list@2", …) : call("media.list")`；也可以 `catch` 接住 `unknown capability`。比这一版旧的 kario-jsrt（级别 1 的系统都是）没有 `platform` 这个导出，所以类型是 `number | undefined`：要经 `import * as kario` 读 `kario.platform ?? 1`，那样的运行时上读到的是 `undefined`；不要写成 `import { platform } from "kario"`，那样的运行时连接模块失败，应用起不来（`kario build` 保留按模块对象读的写法，`cmd/kario` 的 `TestKarioTestPlatform` 查打出来的 `main.js`）。KarioUI 转出 `platform`（`import { platform } from "@kario/ui"`，类型是 `number`）：KarioUI 自己经模块对象读 `kario.platform ?? 1`，不是按名字转出，所以旧的运行时上它是 1，应用照样起得来（`jsrt` 的 `TestKarioUIPlatform`、`TestNodeKarioUIPlatform`：同一个包读一个哪个运行时都没有的导出，扮演旧的 kario-jsrt）。后来加的导出都是这样：`ui.ExportLevels` 记着 `"kario"` 模块的每个导出从哪个级别开始有（`db`、`cache`、`platform` 和 `withdrawCall` 是级别 2，其余的是级别 1），`jsrt` 的 `TestKarioExports`、`TestNodeKarioExports` 查两个运行时导出的正好是这张表里的名字，新加导出不写级别就失败。`kario build`（`kario run`、`kario test`、`kario package`、`kario preview` 都先经它）和 `kario manifest check`（给的是目录或文件时，或者从标准输入读清单、`-dir` 给了目录时；只从标准输入读的清单没有代码可查。Kario Studio 的清单编辑器查项目自己的清单时总带上目录，§2.2）查打出来的 `main.js`，商店后台审核 TypeScript 应用的包时查包里的模块（`appstore` 的 `TestSubmitImportLevels`）：按名字导入（或转出）一个级别比 `min_platform` 高的导出就拒绝，和 `capabilities` 里级别过高的能力版本一样，说出是哪个导出、它的级别和该怎么写，比如 `import { platform } from "kario": platform came in at platform level 2, above min_platform 0, and an older system does not start an app importing it by name; read it as kario.platform through import * as kario from "kario" (undefined there), or raise min_platform to 2`；`manifest check` 把它算在 `min_platform` 这一项下。查的是打包以后的代码，所以应用自己的模块、npm 包按名字转出的也查得到；按模块对象读的、`min_platform` 够高的、KarioUI 的 `platform` 都通过（`cmd/kario` 的 `TestKarioImportLevels`）。`kario test` 的 `launch({ platform: 1 })` 让应用跑在级别 1 的系统上：`kario.platform` 是 1，级别更高的能力不管测试给没给回答，假 Shell 都回 `unknown capability "…"`，和那样的系统一样；不写就是 SDK 的级别（[34](34-app-tutorial.md) §9）。`kario preview` 也在 SDK 的级别上求页面（`cmd/kario` 的 `TestPreviewEval`）。C 的 `sdk/c`：`phoneui_call_version(ui, "media.list", 2, args, &res, &err)`（版本 1 发不带版本的名字），`phoneui_platform()` 读级别（没有这个变量是 1）；`phoneui_call` 也可以直接写 `"media.list@2"`。
- **兼容测试**：每个提供的版本算一个能力，`media.list` 和 `media.list@2` 都要至少被调用一次（报告的能力数从 137 变成 138），`media.list@1` 的调用记在 `media.list` 名下。兼容测试应用查 `media.list@2` 分页、`@1` 就是不带版本的名字、系统没有的版本被拒绝（§11）。
- **加一个新版本**：`ui/caps.go` 里加常量（`CapXxx2 = "xxx@2"`）和它的参数、结果类型，`CapLevels` 写上新的级别（这个发布版还没涨级别的话，`PlatformLevel` 加 1）；broker 的 `capPerms` 和分发里加上它（权限一般和旧版本一样，按参数加权限的地方，如 `media.list` 列照片要 `photos`，两个版本都要写）；`tools/tsgen` 的 `capTypes` 写上类型，跑 `go run ./tools/tsgen`；本文的能力目录和上面的表各加一行；兼容测试应用调用它。旧版本的代码不动。

怎么验证：`ui` 的 `TestParseCap`、`TestResolveCap`、`TestCapTables`、`TestCheckCapabilities`；`shell` 的 `TestCapVersionDispatch`（不带版本、`@1`、`@2` 的回答和计数，不提供的版本）、`TestCapVersionChecks`（`@1`、`@2` 要的权限和不带版本时一样）、`TestCapVersionRemoved`（版本 1 移除以后不带版本的名字和 `@1` 被拒、`@2` 照答）、`TestMediaPage`、`TestManifestCapabilities`、`TestSystemManifestCapabilities`（系统应用的清单）；`cmd/kario` 的 `TestManifestCapabilities`、`appstore` 的 `TestSubmitCapabilities`；`tools/tsgen` 的 `TestTypes`；`sdk/c` 的 `test_phoneui.c`；兼容测试应用的「能力版本」一项。

状态：开发机上单元测试、自测、兼容测试 ✓，**未上真机**；移除版本只在测试的表上走过（**未验证**）。

## 3. 界面：描述内容，不画像素

**页面（Screen）**：

| 字段 | 说明 |
|------|------|
| `id`、`title`、`body` | 页面编号、标题、节点列表 |
| `actions` | 页面动作，出现在「选项」菜单和命令面板里；`key` 是快捷键 |
| `right` | 右软键执行的页面动作 |
| `center` | 没有焦点时 OK 执行的页面动作 |
| `focus` | 初始焦点；`bottom: true` 表示从底部开始（聊天） |
| `columns` | 连续的 `tile` 项排成宫格，方向键在宫格里二维移动；`src` 是照片或视频（`media:<id>`）的格子，由系统铺满图片、不显示标题（图片应用的网格） |
| `layout` | 内容比屏幕短时放在哪：缺省靠上，`center` 居中稍偏下（音乐的正在播放、看图），`bottom` 贴底（计算器）。系统按人眼舒适的位置摆，应用不算坐标 |
| `busy` | 页面已经回应了用户、正等一个服务做完（开始播放、连接、发送）：系统在标题末尾画一个转圈，文本界面写「…」（[23](23-renderer-protocol.md) §4）；服务回答后应用去掉它（§3.1） |
| `secure` | 整页是安全画面（账单、银行卡、聊天记录：Android 的 `FLAG_SECURE`）：屏幕上照常显示，系统的每一种截取都只留状态栏，下面整块遮住，标题、软键、提示条、菜单也在内——电脑经数据线截屏（`kario device screenshot`，[27](27-usb-typec.md) §4）、像素渲染器和文本界面的快照（自测、兼容测试的截图，[23](23-renderer-protocol.md) §5）；任务切换器里没有应用画面的缩略图，只在应用名下写它最上面那一页的标题，这样的一页不写（应用在后台被结束以后也不写）。录屏、投屏**未实现**，做的时候要照样遮。只遮整页里的一块（付款码）用节点的 `secure`。读屏照样读（和 Android 一样，读屏不是截取）；状态栏中间的「■ 安全模式」只留给系统自己的可信确认，这样的页面不亮它（应用不能把自己扮成系统的确认框）。不认它的旧系统照常显示、照常截得到；旧的渲染器不认它时，开发者通道的截屏照样遮住（Shell 先把那一帧换掉），只有它自己的快照（自测）不遮。KarioUI 的页面写 `View.secure`。支付示例的账单页、账单详情、银行卡页和添加银行卡页用它（自测「支付示例：账单页整页是安全画面……」和截屏账单页的那一条，[13](13-prototype.md)）。开发机上单元测试和自测 ✓（截屏的那条要像素渲染器，用 phone-paint 跑过），**未上真机** |
| `view` | 页面要知道自己的哪些节点在屏幕上（安卓 RecyclerView 的 `findFirstVisibleItemPosition`、iOS 的 `indexPathsForVisibleRows`）：它是前台应用最上面的一页时，看得见的节点一变，系统就发 `view` 事件（§5）。聊天靠它在用户往上翻时提前取图、加载更早的消息（聊天示例的长会话）。平台级别 2：旧系统不认这个字段、从不发这个事件，应用要留一条不靠它的路（聊天示例那一行「更早的消息」按 OK 也加载）；不写它的页面什么都收不到，线上和以前一样。KarioUI 的页面写 `View.onView(first, last)`：有它的一页带上 `view`，只收自己的 `view` 事件（§5） |

**节点（Node）**：

| 种类 `kind` | 用途 | 主要字段 |
|-------------|------|----------|
| `text`、`section` | 文字、分组标题 | `text`，`style`：`dim` / `accent` / `title` / `ok` / `warn` / `big` / `display`（计算器的结果：按屏宽放到最大、右对齐） |
| `item` | 列表项 | `title`、`subtitle`、`trailing`、`badge`、`icon`；`style: bubble-in / bubble-out` 是聊天气泡，`tile` 是宫格项（没有图标的宫格项把 `subtitle` 写在标题下面，`badge` 是角上的一个点：日历一天的农历和有没有日程）；`src` 可带图；`src` 是联系人照片（`contact:<photo>`）又有 `icon` 时，照片画在图标的位置，没有照片时画 `icon`；`wifi`（`{bars: 0–4, secured}`）是一个 Wi-Fi 网络的信号，像素界面画成状态栏那样的扇形图标、加密的带锁，文本界面写成行尾一格字符（设置的 Wi-Fi 页、开机向导用它，[23](23-renderer-protocol.md) §4）；`wrap: true`：标题和副标题折成几行、不以「…」截短（标题最多 3 行、副标题最多 6 行），给要读全的文字：收款人、通知的内容（支付示例的账单、系统的通知中心用它；2026-12-19，不认它的渲染器照旧截短，[23](23-renderer-protocol.md) §4） |
| `input` | 输入框 | `placeholder`、`value`、`secret`、`submit`（OK 执行的动作）、`keyboard`（`number` / `phone` 数字不经拼音，全键盘上按键直接打出键上的数字、不用按 Fn，[18](18-nokia-form-factors.md) §4.1；`email` / `url` 输入法从英文开始；`date` / `time` 是系统的日期、时间输入框：值两边都是 `YYYY-MM-DD`、`HH:MM`（24 小时制），用户看到的是地区的年月日顺序加星期（`2026-11-17 周二`、`17/11/2026 Tue`）、自己选的 12 / 24 小时制；刚移到框上时 ↑ ↓ 照常移焦点，← → 选年、月、日或时、分（选中的写在方括号里），这时 ↑ ↓ 加减它（日跨月、跨年进位，月、年不让日超出那个月，分钟 5 分钟一档、进位到小时），数字直接打（九宫格的数字键，全键盘的数字层不用按 Fn；两位，年四位，打不出两位的第一位直接定下来，如日的 4），打完一段选下一段，最后一段打完结束编辑；OK、返回也结束编辑，退格删一位、没选时清空；系统的粘贴和输入法不进这种框；开发机上单元测试和自测 ✓，**未上真机**）、`accept`（`number` / `phone` 框除了数字还收的字符，如闹钟时间框的 `+:`（`+10` 是 10 分钟以后）、金额的 `.`、几个收件人号码之间的 `,`：只有触摸屏、没有能打字的键的手机（一加 6T）上，屏幕上的数字键盘给前四个各一个键，点一下打一个，按住也一样：数字框的放在 0 的左边、右边，再多的、号码框的（它已经有 `*` `#`，按住 0 是 `+`）从左排在键盘上面一行；数字、空格、控制字符和重复的不算。键盘手机不受影响（屏幕上的键盘从来不出），系统也不拿它检查打进来的字，应用照旧自己检查；不认这个字段的旧系统没有这些键，[10](10-keyboard-interaction-model.md) §2.1。开发机上单元测试和像素自测 ✓，**未上真机**）、`live`（每次编辑都通知应用） |
| `button` | 按钮 | `text`，动作放在 `actions` |
| `image` | 图片 | `src`：`media:<id>`（相册照片）、`contact:<photo>`（联系人的照片，`contacts.list` 的 `photo`）、`image:<名字>`（应用自己交给系统的图片，`image.put`，§4.6）、`qr:<文本>`（二维码）、`bar:<文本>`（Code 128 条形码，收银台的激光扫码枪读它；至多 32 个可打印 ASCII 字符，偶数位数字用 C 码集）；`qr:`、`bar:` 由系统画：每个模块整数个屏幕像素，带标准要求的静区（二维码 4 个模块，Code 128 10 个），居中，在给它的地方里尽量大；连 1 个像素一个模块加上静区都放不下时不画码（画出来也读不出），写明放不下，条形码另写出号码，收银员可以手输（[23](23-renderer-protocol.md) §4 的 `code`）；`rows` 是高度；`secure` 是安全画面；`bright` 只对 `qr:`、`bar:` 有效：码在前台、上面没有别的界面时屏幕调到最亮、不变暗，最后一次按键后至多 2 分钟（`ui.CodeAwakeSecs`），离开后回到设置的亮度（付款码，§13）；`prev`、`next`：页面的 ← 和 → 换上来的那张图的 `src`（看图：上一张、下一张），只用来让触摸手机上左右拖这张图时旁边那张跟着手指进来（[37](37-motion.md) §5 第 12 条），翻页照旧是应用收到 ← → 的动作以后换页面；不写时图不跟着手指走，划一下照旧在松手以后翻（Shell 把划动换成 ← →）；`turn`（0–3，平台级别 2）：`media:` 照片（连同 `prev`、`next`）顺时针转几个四分之一圈画，看图的应用跟着方向（§4.15 的 `orientation.watch`，`ui.OrientationTurn`）写它，照片在横着、倒着拿的手机上还是正的；别的 `src` 不认，不认它的旧系统照原样画；`thumb`：内嵌小图 `{hash, w, h}`（§4.6）：`src` 还显示不出图的时候（应用的图还没交出、还在解码、已经放掉），系统在图的位置按图最终的宽高比把它模糊着画出来，和节点的文字在同一帧里，图到了就原地换上；列表项和聊天气泡的 `src` 也认它 |
| `media` | 实时画面（视频通话、视频播放） | `stream`、`pip`：只能写自己的通话和播放器给的流名，写别的应用的流名系统不显示 |
| `doc` | Markdown 文档（含 Mermaid 图、代码高亮、`$…$` 公式），系统排版（§3.2） | `text`，链接自动变成菜单动作 |
| `web` | 网页（存量 H5），由系统的网页视图在独立进程里渲染（一个应用的所有网页共用一个进程）；方向键在链接间移动，文本框用系统输入法输入，下拉框和 `alert` / `confirm` 显示成系统界面，返回键先在页面里后退（[14](14-tui-route-and-app-framework.md) §5）；应用拿不到页面内容 | `src`：http / https 网址 |
| `progress` | 进度条 | `fraction`（0–1），`text`，`trailing` |
| `canvas` | 应用给图形、系统来画（游戏、地图、图表；[07](07-ecosystem-and-store.md) §0 的例外档）：系统把图形画成像素（一个单位一个像素），像素界面里是一张不插值放大的图，文本界面里是半块字符：一格一个单位宽、两个单位高，画布比屏幕宽时按比例取样——40 列的屏上，76 个单位宽、高是 4 的倍数的画布正好横竖都隔一个单位取一个（贪吃蛇按这个尺寸画，要在文本界面里看得见的点都落在偶数坐标上）；要读的文字放在旁边的普通节点里（各个渲染器按文字排版，搜索和自测也认得），画布上没有文字绘制，游戏的分数这类像素字由应用自己用矩形拼 | `canvas`：`w`、`h`（自己的单位，各至多 320）、`bg`、`ops`（至多 4000 个：`rect` 的 `x y w h`、`line` 的 `x y x2 y2 width`、`circle` 的圆心 `x y` 和 `r`、`dot`、`poly` 的 `pts`；`color` 是 `#rrggbb`，`fill` 填充）、`keys`：为 true 时画布聚焦后 OK、方向键、数字、字母、`*` `#` 交给应用，是 `key` 动作，`value` 是键名（`enter`、`up`、`5`…），返回、软键、挂断仍归系统 |

**动作（Action）**：
- `id`、`label`、`key`；
- `primary`（OK 执行它）；
- `group: "danger"` 或 `confirm`（系统先弹确认框）；
- `hidden`（只响应快捷键，不进菜单）；
- `input`（只用于通知上的动作）：先让用户输入一段文字，值是输入框里的提示，文字随 `notif_action` 交给应用（Go SDK 的 `OnNotifText`）；
- `checked`（2026-12-08 加）：节点的动作是一个设置可选的值、都不是 `primary` 时（OK 打开菜单，设置 › 电池的「自动开启」，[28](28-battery.md) §11；2026-12-09 起还有键盘锁的「自动锁定」「息屏」、屏幕使用时间里每个应用的限额、USB 的「USB 用于」），标出现在用的那一个：菜单里它前面带「✓ 」，菜单打开时选着它，所以按两下 OK 什么也不改。不认它的系统照旧列出这些值，打开时选着第一个。2026-12-15 起触摸屏上点这样一行（至多 8 个值、有一个 `checked`）时，这些值在这一行旁边弹出、只列它们，不是选项菜单；按 OK 照旧是选项菜单（[28](28-battery.md) §11「设置」；应用什么也不用做）。

**方向键左右**：焦点元素或页面上 `key` 为 `left` / `right` 的动作由 ← → 触发（音量的调小 / 调大、播放器的上一首 / 下一首、看图的上一张 / 下一张）；没有绑定时，文档里比屏幕宽的 Mermaid 图在屏幕上就左右移动它、到头就停（§3.2），不然 ← 返回上一级，→ 打开焦点项（同 OK）。宫格里方向键照旧移动；输入框里有字时移动光标，到头就停（[18](18-nokia-form-factors.md) §4.2）。

**给屏幕阅读器的字段**：任何节点都可以带 `role`（`switch` 开关、`checkbox` 复选框、`radio` 单选按钮、`button` 按钮、`link` 链接、`heading` 标题；`live` 是「变了就读」的一行，焦点不在它上面阅读器也读它的新内容，比如计算器的结果、状态行，TalkBack 的 live region；换了页面时不读）、`checked`（开关、复选框、单选按钮的状态）和 `a11y_label`（屏幕阅读器读它，不读节点上的文字：只有符号或图标的项，比如计算器上的「×」标成「乘」；没有占位文字的输入框，比如日历标题「开始」下面的日期框标成「开始日期」）；屏幕上不显示它们（设置 › 辅助功能的屏幕阅读器，[19](19-core-apps.md) §1.4），只有一样例外：`role: "switch"` 的列表项在行尾画成一个开关，开着还是关着照 `checked`（2026-12-15，[26](26-design-system.md) §4 的「开关」；不画开关的渲染器上 Shell 在 `trailing` 里写「开」「关」），所以 `trailing` 不必再写它的状态。没有 `role` 时阅读器按种类读（编辑框、按钮、进度条……），列表项读标题、副标题、`trailing`、`badge` 和第几项。KarioUI 的 `Item`、`Tile`、`Input`（`DateInput`、`TimeInput`）和 `Text` 有 `a11yLabel` 选项，写进 `a11y_label`；`Text` 的 `live: true` 是 `live` 角色；别的 `role` 和 `checked` 在 KarioUI 的组件里还没有对应的属性（**未实现**），TypeScript 应用直接写节点的这两个字段。系统界面和随系统的应用，自测的每一步之后都查一遍：能获得焦点的节点都要有 ID、不重复，读出来要有字（[19](19-core-apps.md) §1.4 的「无障碍检查」）。

**动作的命名约定**：几个动作 ID 绑定实体键，应用不用自己处理按键。
- `call` / `dial`：通话键（绿键）触发。先看焦点元素上的动作，再看页面动作；拨号框的 `submit` 是 `dial` 时，通话键直接拨出。
- `hangup`：挂断键（红键）触发页面上的这个动作；页面上没有时，有通话在后台就挂断它（诺基亚的红键），否则回待机。
- `hide`（`ui.ActionHide`）：系统自己处理，不发给应用：应用连同这一页转到后台，回到它来到前台之前的那个应用（没有就回系统界面、待机）；页面上有这个动作时，返回键也这样做，不再退出这一页。给通话界面这种通话还在、页面不能关的场合（电话的通话界面用它当右软键「最小化」，[19](19-core-apps.md) §5）。安全锁锁着时不起作用。
- 页面上没有 `call` / `dial` 时，通话键回到进行中的通话（电话的通话界面、VoIP 应用的通话），没有通话才打开最近通话。
- 来电界面由系统画，通话键接听、挂断键拒接也由系统处理，你的应用收到 `notif_action` 消息，`action` 是 `answer`（接听，应用同时到前台）或 `decline`（拒接）；响了 60 秒没人接，界面和铃声撤掉，应用收到 `missed`（2026-12-15；一分钟里响过 10 次以后报告的来电不响，马上就是 `missed`，见下）；别的 `action` 以后也许会有，不认识的不要当成拒接（聊天示例收到 `missed` 在会话里留来电人的一行「[未接视频通话]」，`decline` 留「[已拒绝视频通话]」，别的不管）。拒接和没接以后，在后台的应用至少还能运行 3 秒（和带数据的推送一样），好告诉自己的服务器，之后照常冻结。来电是你的进程的：界面还在时进程结束了（崩了，或者系统结束了它），界面和铃声跟着结束（2026-12-14；以前界面留着，接听就把你的应用带到前台，却没有进程，它的界面一直写着「正在启动…」，2,282 轮浸泡里唯一的那次失败，[40](40-testing.md) §14.8；单元测试 `TestPlaceholderNotKeptByACallWhoseAppEnded`）。
  - **没接的来电留一条系统的通知**（2026-12-15）：响铃超时，或者响铃时你的进程结束了，系统以自己的名义留「未接来电：<来电通知的标题>（<应用名>）」，选中打开你的应用（应用不会收到这条通知的 `notif_action`）；用户拒接的不留，和电话拒接的来电一样（电话只给 `missed` 的来电留通知）。这条通知算你的应用的（2026-12-16）：通知中心每个应用最多留 24 条、每分钟最多 5 条带横幅（§6），它占的是你的应用的份额，挤掉的是你的应用最旧的通知，不挤掉系统自己的通知（「文件传输已开启」「系统更新已安装」「你的数据还锁着」这些），也不用系统的横幅；卸载你的应用、未成年人模式藏起它时，它和你的应用的通知一起去掉。以前它算系统的：一个应用报告又撤回 25 个来电，系统自己的通知就全被挤出了通知中心，系统的通知也没了横幅。单元测试 `TestMissedCallsCountAsTheirApps`，在以前的代码上失败。**未上真机**。
  - **一个应用的来电一分钟最多响 10 次**（2026-12-16）：一分钟里你的应用的来电已经响过 10 次（接听、拒接、没接、撤回的都算），再报告的来电不弹来电界面、不响铃，马上算没接：系统照样留「未接来电：…」的通知（算你的应用的，见上），应用马上收到 `missed`，只是这次不给拒接、没接以后的那 3 秒（应用刚报告了来电，正在运行；给了的话，一直报告来电就能一直不被冻结），之后对这个来电发 `withdraw_call` 照没有这个 `id` 的来电忽略。不然一个应用可以在用户每次拒接以后马上再报告一个来电，来电界面一直盖着，用户用不了手机的别的部分；真人在每次被拒接以后重拨，大约十秒才响一次，一分钟到不了 10 次（安卓也降级被应用滥用的来电样式通知）。别的应用的来电、电话的来电照常响；Shell 的日志记一行 `its call … not rung`（每个应用的日志有限速）。单元测试 `TestCallOverTheRingLimitIsMissed`，在以前的代码上失败；自测「来电：一个应用的来电一分钟最多响 10 次」用聊天示例走一遍（[13](13-prototype.md)）。**未上真机**。
  - **对方在接听前挂断：撤回来电**（2026-12-15，平台级别 2）：你的服务器告诉应用对方挂了（聊天示例的服务器发一条带数据的推送 `{"type":"hangup","peer":…}`；要用普通的数据推送，VoIP 推送要求应用报告来电，§6），应用发 `withdraw_call`，`value` 是来电通知的 `id`（Go SDK 的 `App.WithdrawCall(id)`，TypeScript 的 `withdrawCall(id)`）。系统马上撤掉这个来电的界面，应用没有别的来电在响时铃声也停，留一条和响铃超时一样的「未接来电：…」通知；应用不会收到 `notif_action`（撤回是它自己说的）。只认发消息的应用自己的来电：别的应用的来电即使 `id` 一样也不碰。没有这个 `id` 的来电在响时（不认识的 `id`，或者用户已经接听、拒接，或者已经响满 60 秒）忽略，每个 `id` 只记一行日志（一次运行里至多记 8 个）。用户接听和撤回赶在一起时，先到 Shell 的算数：已经接听了，撤回被忽略，应用照样收到 `answer`，要自己处理（比如告诉用户对方已经挂了）。旧系统（平台级别 1）不认识这条消息，照 §2.1 忽略，来电照样响到 60 秒、应用收到 `missed`；TypeScript 应用的 `min_platform` 低于 2 时，经 `import * as kario` 写 `kario.withdrawCall?.(id)`（§9.2；KarioUI 不转出它）。单元测试 `TestCallWithdrawnByItsApp`、`TestCallWithdrawnOnlyByItsApp`、`TestCallWithdrawnUnknownID`，在以前的代码上都失败；自测「来电在接听前对方挂断」用聊天示例走一遍（[13](13-prototype.md)）。**未上真机**。
  - **一个应用有几个来电一起响**（2026-12-15）：铃声跟着还在屏幕上的来电走。用户拒接或接听了其中一个，别的来电的界面还在，铃声接着响；最后一个来电接听、拒接、没接或者撤回时铃声才停（以前拒接或接听一个就停了这个应用的铃声，另一个来电的界面还在却不响）。接听以后用户在你的应用的通话里，另一个来电照常响铃，和电话通话中来的第二路（呼叫等待，[19](19-core-apps.md) §5.4）一样；系统不知道你的应用接听第二个来电时怎么处理正在进行的那个，所以来电界面上没有电话那样的「接听后和…的通话保持」，接听了应用就收到 `answer`，由它自己决定（聊天示例一次只有一个通话：通话中不报告新的来电，在通话里接听另一个来电只提示「已在通话中」）。通话中整段铃声从听筒出来会不会太响，和电话的呼叫等待一样没在真机上听过（[20](20-audio.md) §10）。单元测试 `TestRingingGoesOnWhenItsOtherCallIsDeclined`、`TestRingingGoesOnWhenItsOtherCallIsAnswered`，在以前的代码上都失败；自测「来电：同一个应用的两个来电一起响」（[13](13-prototype.md)）。**未上真机**。
  - **露出来的来电界面重新等一下才接听**（2026-12-16）：几个来电叠在一起时（你的应用的两个，或者别的应用的、SIM 卡的盖在你的上面），上面那个接听、拒接或撤掉以后，露出来的那个从这时起重新等 500 毫秒才认 OK、通话键，和刚出来的来电界面一样（[11](11-platform-architecture.md) §16.1）：用户接起一个以后手快多按的一下不会接起露出来的那个：你的应用不会因为这一下收到它的 `answer`，它照样响（以前这一下把它也接了；两个来电都是你的应用的时，应用接连收到两个 `answer`）。返回、挂断键照旧当时就拒接，只有露出来以前按下的不算。详见 [19](19-core-apps.md) §5.4；单元测试 `TestRingingCallUncoveredArmsAgain`，在以前的代码上失败。**未上真机**。
  - **响铃时系统护着你的应用**（2026-12-15）：来电界面在的时候（最多 60 秒），系统像安卓对待正在响铃的自管理通话的应用那样对待它：不冻结（推送的唤醒过了也一样；报告来电时它刚好被冻结了，就解冻它），不因为后台用的 CPU 被点名（[28](28-battery.md) §3），低内存清理不结束它、也不结束它的网页，内核的 OOM 杀手排在后台应用后面（`oom_score_adj` 200，和在后台工作的应用同一档，[17](17-app-sandbox.md) §5.6）；你的应用在前台时来的电，来电界面在的时候也不弹「没有响应」（它会盖住来电界面，在那里按确定就关掉了应用和来电）。和通话中的应用一样（2026-12-15 补上；以前这几样会结束正在响铃的应用，来电成了未接来电）：商店的后台更新这时不装，回「需要用户」，等用户自己点或者商店下一次查更新（[07](07-ecosystem-and-store.md) §4.1）；切换语言不结束它，它照旧用原来的语言，下次启动才换（通话中的应用也一样；等响铃、通话完了再重启它**未实现**）；关了后台数据也能用移动数据（[19](19-core-apps.md) §1.3）；手机不挂起，铃声静音了（合上翻盖、按电源键）也不挂起，和电话的来电一样（[28](28-battery.md) §3）。违反协议和资源限制的（§8.1）、顶在自己的内存上限上卡住的（[17](17-app-sandbox.md) §5.4）照样被结束：限制是给每个应用的，响铃不改变它。这些只管响铃的时候，响铃时还拿不到通话中的权利（比如在后台录音，§6）：接听以后是通话，拒接、没接以后又是普通的后台应用。单元测试 `TestRingingAppNotFrozen`、`TestRingingCallMissedWhenItRingsOut`、`TestRingingCallMissedWithItsApp`、`TestANRNotWhileItsCallRings`、`TestBackgroundCPUNotWhileItsCallRings`、`TestRingingAppAfterTheBackgroundApps`、`TestQuietUpdateWaitsForARingingCall`、`TestLanguageSwitchSparesARingingApp`、`TestRingingAppKeepsItsBackgroundData`、`TestPhoneAwakeWhileACallRings`，在以前的代码上都失败。**未上真机**。

应用从不画像素，也拿不到别的应用的画面。图片由系统解码显示：`media:<id>` 只对能访问这张照片的应用显示（§4.6），`contact:<photo>` 只对有 `contacts` 权限的应用显示，`image:<名字>` 只在交出这张图的应用自己的页面上显示（别的应用写同一个名字，看到的是它自己用这个名字交出的图，没有就什么都没有）。

**网页里的能力**：`web` 节点里的页面有 `phone.call(能力, 参数)`，返回 Promise，结果和错误与应用的 `req` 相同。请求以宿主应用的身份、页面的来源经 broker 处理：授权记在这个来源名下，键是 `<应用 ID>/<协议>:<主机>[:<端口>]`（如 `com.phone.browser/https:maps.example`、`com.phone.browser/http:127.0.0.1:8791`，协议的默认端口不写），不随界面语言变，同一主机的 http 和 https 是两个来源；系统界面按当前语言写明是哪个网页（「网页 maps.example」，不安全的页面带 `http://`），与小程序的 `origin` 同一机制，但这种来源只有系统给得出：应用自己报的 `origin` 是这种形式的，broker 拒绝。只开放 `share.open`、`clipboard.set`、`location.get`、`auth.confirm`，其余返回错误；**而且只给安全的页面**：https，或手机本机的 http（`localhost`、`*.localhost`、`127.0.0.0/8`、`::1`，即浏览器说的安全上下文），别的 http 页面调哪个都返回错误（“…is not available to pages without a secure connection (https)”），不弹授权框：浏览器也只给安全上下文定位、分享、异步剪贴板和 WebAuthn，没有 TLS 的页面路上谁都能改。授权框里的用途是宿主应用在清单里给这项权限写的（页面自己没有用途，浏览器的位置用途就写着它替问位置的网页要），答案除了允许、拒绝还有「仅这一次」：不记下来，设置里仍是询问，宿主的网页视图还显示这个网站的页面时一直有效，页面去了别的网站、视图关了或网页进程结束就收回，下次再问（Android 11 的「仅限这一次」、Chrome 的「这次允许」）；这样允许的位置是精确的，除非页面只要大致的。2026-12-18 以前授权记在「网页 <主机>」这几个界面上的字名下，换了界面语言就对不上，http 和 https 共用一份；Shell 启动时把这种旧键（任一种语言的字）连同使用记录、位置精度挪到 https 来源名下，http 页面要重新问。页面用 `auth.confirm` 在这种旧身份下建的钥匙也跟着挪：phone-keystored 让设备钥匙为 https 来源的身份重新给它签证书（`rename`），私钥不出 phone-keystored、公钥不变，登记过这个公钥的网站照样认得；两个身份有同一个别名的，留后建的那把。授权挪动时找到的旧身份记进 `shell/web-keys.json`，直到 phone-keystored 挪完（Shell 启动时、凭据类打开时请，没成就过一会儿再请）；每次运行里 https 页面第一次调用 phone-keystored 之前，它的主机的每个旧身份（任一种语言的字）先挪过来，挪不成这次调用就被拒绝，所以旁边没有授权的钥匙也找得到。只用 http 的网站的钥匙一样挪到它的 https 来源名下，只有这个主机的 https 页面用得到：旧身份没写协议，而 http 页面（本机的除外：它的身份是 `http:…`，用新钥匙）不能用钥匙。设置里不列钥匙。（2026-12-19，wt-webkeysmove；**未上真机**。）安全的网页（https、本机的地址）里还有标准的 `navigator.geolocation`（`getCurrentPosition`、`watchPosition`、`clearWatch`），背后就是 `location.get`，宿主应用同样要声明 `location`，错误是标准的代码（用户拒绝 1、拿不到 2、超时 3；2026-12-18）。框架（iframe）里没有 `phone.call`，`navigator.geolocation` 要上面每一层框架的权限策略都允许（`allow="geolocation"`，没写时只给同源的框架），和浏览器一样以顶层页面的来源去问、记授权；页面和框架自己的 HTTP 响应头 `Permissions-Policy`（如 `geolocation=()`、`geolocation=(self "https://maps.example")`）也照规范算数，管它自己用和它直接的框架（2026-12-19）；`navigator.permissions.query({name: "geolocation"})` 不问用户，答系统对这个网页（框架里是顶层页面）的答复 `granted`、`denied`、`prompt`（「仅这一次」还算数时也是 `granted`；`location.get` 的 `state`，§4.7；2026-12-18，[14](14-tui-route-and-app-framework.md) §5）。页面自己做的控件（给了 `tabindex` 的元素，不是链接、按钮、输入框）有焦点时，方向键、OK、打的字先作为它的 keydown / keypress / keyup 给它，`preventDefault` 就是它要了，返回是它的 Escape（[14](14-tui-route-and-app-framework.md) §5「交互」）：给地图、棋盘这样的控件一个 `tabindex` 和自己的 `keydown`，在电脑和这里都一样能用。不给元素 `tabindex`、在 `document` 上听 `keydown` 的页面也行：焦点框不在任何东西上时按键给它，它拦下第一个以后返回才是它的 Escape。放在别的网页的框架（iframe）里也行：页面的焦点在框架里（点进去，或页面调框架元素的 `focus()`：别的网站的框架在 WebKit 里 `contentWindow.focus()` 拿不到焦点），或页面自己不听按键、框架是屏上唯一占了至少三分之一屏的。只 `stopPropagation` 不 `preventDefault` 的键算页面拿了，默认动作照常（方向键滚动页面），和电脑上的浏览器一样。这些按键事件是真的（`isTrusted` 为真）。

### 3.1 屏幕先回答

按键之后，屏幕当场回应，能力的结果晚到时再填进已经显示的页面。等能力（开始播放、发短信、联网、读写存储、系统服务）回答了才换页面，用户就对着旧页面等完整个等待，以为按键没起作用，再按一次（2026-11-28 的音乐：选歌后先出声，过一会儿才换到正在播放）。规则：

- **要去的页面在动作到达时就推入**：用手头已有的内容（选中那一项的标题、号码）画出起始状态，页面带 `busy: true`（系统画转圈）和一句「正在开始…」这样的话；能力回答后 `update` 这一页，去掉 `busy`、填进结果。
- **先出的页面不丢第一个按键**：数据到之前就推入的页面，用户知道在那儿的那一行（开关）要从已知的内容当场画出来，数据到之前按下的先记着、到了再照它做（设置的 Wi-Fi、蓝牙页：系统在 `settings.get` 里说手机有哪些射频，页面一打开就有开关，没有这个射频的手机当场说没有）；用户还没见过的行（商店还没读到的列表）不先画，按键也不补到后来出现的行上。
- **开关和选择当场显示新状态**：先改应用自己的状态、更新页面，再调能力；系统拒绝时退回原状态，用一条提示（toast）说明原因，能读到系统的真实状态时再读一次。
- **最后一个回答说了算**：用户连按几次时，先发的请求晚回来的答案不能盖掉后来的选择：每次请求编号，只认最新的那个（音乐、图库的播放控制）。
- **失败写在新页面上**：已经推入的页面上写明错误（`warn` 样式），同时提示；不要悄悄退回上一页。
- **例外**：系统界面（选择器、确认框、权限、扫码、拍照、分享）自己当场出现，等用户在那里的回答再换页面是对的；只读写应用自己的数据、几毫秒就完的不用转圈。

Go：`Call` 会阻塞事件循环，换页面前不要用它；`Go` 立刻返回，回调在事件循环上执行（音乐的 `start`，`apps/music/main.go`）。`Call` 等着的时候系统发来的东西（事件、动作、`Go` 的回答）不论多少都在应用里等它，之后按来的顺序执行；`Call` 自己的回答从不被它们挡住（2026-12-14 以前，这样的消息排到 1024 条应用就不再读，等着用户慢慢选的对话框的 `Call` 永远不返回：`sdk` 的 `TestManyEventsDuringACall`）。`Post` 也从不等，连接断了以后什么都不做。连接断了时，还在等的 `Call` 返回、`Go` 的回调在 `Run` 返回前执行，都是 `connection lost`，和 C SDK、TypeScript 运行时没回的调用一样失败；之后再调用立刻失败（`sdk` 的 `TestCallsFailWhenConnectionEnds`）：

```go
p.seq++
seq := p.seq
p.app.Push(p.nowScreen()) // busy: true，「正在开始…」
p.app.Go(ui.CapAudioPlay, args, &s, func(err error) {
	if seq != p.seq {
		return // 用户已经换了歌
	}
	if err != nil {
		p.failed = sdk.Reason(err) // 写在正在播放页上
		p.app.Toast(tr.T("Cannot play: %s", sdk.Reason(err)))
	}
	p.app.Update(p.nowScreen()) // 去掉 busy
})
```

开关（设置的飞行模式、黑名单这类）：

```go
p.on = !p.on
p.app.Update(p.screen())
p.app.Go(ui.CapSettingsSet, ui.SettingArgs{Key: key, Value: b2f(p.on)}, nil, func(err error) {
	if err != nil {
		p.on = !p.on
		p.app.Update(p.screen())
		p.app.Toast(tr.T("Not changed: %s", sdk.Reason(err)))
	}
})
```

TypeScript：`await call(...)` 写在 `push` 前面就是等完再换页面；先 `push`，再等。KarioUI 里页面函数读信号，改了信号页面自己更新（`examples/karioui-notes` 的每日提醒开关）：

```ts
async function setReminder(on: boolean): Promise<void> {
  reminder.set(on); // 开关当场变
  try {
    if (on) await call("job.schedule", { id: DIGEST, every_min: DAY_MIN });
    else await call("job.cancel", { id: DIGEST });
  } catch (err) {
    reminder.set(!on); // 退回
    say(tr("Reminder not changed: %s", (err as Error).message));
  }
}
```

要去的页面带 `busy: true`（KarioUI 的 `View.busy`），回答到了改信号去掉它。

**系统怎么帮你找出来**：Shell 记下这样的页面：动作发出后，它的某个请求刚回答（500 ms 内）应用就推入、替换或重置了页面，而这期间应用没更新过任何页面（`shell/late.go`）。日志里写一行（应用、页面和动作、等的哪个能力、等了多久），自测最后一行 `PHONE-LATE-PAGES:` 把整轮的汇总列出来，等得最久的在前。只报告不判定：几毫秒就回答的本地读写也会列出来，作者自己判断。要系统界面的请求（选择器、确认框这些）和期间出现过系统界面（权限、来电）的动作不算。`kario test` 里没有这项检查（**未实现**：测试里的假能力当场回答，哪些能力会弹系统界面的名单只在 Shell 里）。开发机上的单元测试 ✓。

**怎么量**：从按键到上屏的时间按段记（[23](23-renderer-protocol.md) §3.1），等请求才来的页面也算在按键上（动作的请求还没回答、或回答不到 500 ms 时，按键等这一页的帧）；`PHONE_PAINT_INPUTS=文件` 让渲染器把每个上屏的输入连同各段写成一行 JSON。`tools/perf/music.play` 在音乐里按 OK 播一首、再返回，12 次（`sh tools/perf/host.sh --runs cpu-full --play tools/perf/music.play`）。2026-11-28 在开发机上（CPU 画整屏；没有声卡，audiod 用空输出，`audio.play` 一毫秒内回答）改前改后各跑两次、各 24 次按键：按键到正在播放页上屏的中位数 28.8 ms 和 28.4 ms，其中应用那一段 1.5 ms 和 0.6 ms，其余几乎都是画（约 27 ms）。这台机器上 `audio.play` 本来就快，总时间没变；改后页面不再等它，手机上它要多久就省多久（**未上真机**）。

### 3.2 文档节点（`doc`）：Markdown 和 Mermaid 图

`doc` 的 `text` 是 Markdown，系统排版（[14](14-tui-route-and-app-framework.md) §6、§8.1）。反斜杠加标点（`\*`、`\#`、`\.`）照 CommonMark 显示成标点本身、不当作标记，代码里的反斜杠照原样（2026-12-19 起；以前反斜杠也显示出来）：要把纯文本原样放进文档，给每个 ASCII 标点加反斜杠就行，设置的开源许可就这样显示许可文本（[24](24-sku-framework.md) §8.5）。其中 ```` ```mermaid ```` 代码块由系统画成字符框图，画图的只有开源的 lovely-mermaid：它画不了的种类我们不自己实现（自己写的排版和画法维护不起），只跟着它最新的发布走（机主 2026-12-13 的决定；`make mermaid-check` 说 npm 上有没有比打包的更新的发布）。

画得出的图（lovely-mermaid 0.3.3 打包文件里登记的，单元测试照打包文件核对这一行）：`flowchart` / `graph`、`sequenceDiagram`、`stateDiagram` / `stateDiagram-v2`、`classDiagram` / `classDiagram-v2`、`erDiagram`、`pie`、`mindmap`、`timeline`、`gitGraph`。

- **不支持的种类显示源码**：甘特图（`gantt`）、用户旅程、象限图、XY 图、C4、桑基图、需求图等不在上面一行里，系统照代码块显示源码，上面一行灰字「（这种图不支持绘制，显示源码）」；种类对、但一句也读不懂的写「（图里没有能读懂的内容，显示源码）」。读得懂一部分的照样画出读得懂的（lovely-mermaid 跳过读不懂的语句）。
- **太宽时先换方向**：图比文档宽、源码又能写方向的，系统改写方向再请 lovely-mermaid 画一次，取窄的那张，上面一行灰字说明（「屏幕较窄，已改为纵向排布」或「横向排布」）：流程图改第一行的方向（`LR` / `RL` 和 `TB` / `TD` 互换），状态图、类图改（没有就加）`direction` 语句。系统只改源码里的这个选项，不排版、不画图。时序图、ER 图（lovely-mermaid 不认它的 `direction`）、饼图、思维导图、时间线、gitGraph（总是像 `git log --graph` 那样竖着画，`gitGraph LR:` 也一样）没有可改的方向。
- **还是太宽就左右移动**：整张画出来，透过文档宽的窗口看，图上面一行灰字写明多宽；← → 每次移动半个窗口，到头就停（这时 ← 不返回，像有字的输入框；返回键照样离开）。只在 ← → 到得了这张图时这样：图在屏幕上，文档有焦点（有链接或动作）或者页面上什么都没有焦点，而且文档和页面都没把 ← → 绑给自己的动作（阅读应用的上一章、下一章）。到不了的地方显示源码，写明图宽多少列、屏幕多少列。像素界面和文本界面一样：窗口由 Shell 裁好再交给渲染器，渲染器协议不变（`shell/docpan.go`）。

典型大小在直板机上的样子（像素界面的文档宽：bar-t9 32 列，bar-qwerty 43 列；列表、引用里更窄）。✓ 照原样放得下，↻ 换个方向放得下，←→ 还是太宽、左右移动着看；每格是「中文标签 / 英文标签」，单元测试（`TestMermaidSmallScreens`）照打包文件核对这张表：

| 图 | 典型大小 | 宽（列） | 32 列 | 43 列 |
|---|---|---|---|---|
| `flowchart TD` | 4 个节点，含一个判断 | 31 / 42 | ✓ / ←→ | ✓ / ✓ |
| `flowchart LR` | 一行 4 步 | 44 / 47 | ↻ / ↻ | ↻ / ↻ |
| `sequenceDiagram` | 3 个参与者、4 条消息 | 29 / 33 | ✓ / ←→ | ✓ / ✓ |
| `stateDiagram-v2` | 4 个状态连成一串 | 10 / 14 | ✓ / ✓ | ✓ / ✓ |
| `classDiagram` | 3 个类、2 个继承 | 27 / 36 | ✓ / ↻ | ✓ / ✓ |
| `erDiagram` | 3 个实体、2 个关系 | 9 / 14 | ✓ / ✓ | ✓ / ✓ |
| `pie` | 4 块 | 31 / 36 | ✓ / ←→ | ✓ / ✓ |
| `mindmap` | 根、3 个分支、4 个叶子 | 14 / 16 | ✓ / ✓ | ✓ / ✓ |
| `timeline` | 3 个时期、4 件事 | 12 / 17 | ✓ / ✓ | ✓ / ✓ |
| `gitGraph` | 2 个分支、3 次提交、带标签的合并 | 27 / 27 | ✓ / ✓ | ✓ / ✓ |

所以在 32 列上，英文标签的判断流程图、3 个参与者的时序图和饼图要左右移动着看，← → 到不了的地方显示源码；中文标签的这些都放得下，但时序图到 4 个参与者（35 列）也要移动。43 列上这些典型大小都放得下。

状态：开发机上单元测试 ✓（`shell/mermaid_test.go`、`shell/docpan_test.go`，`FuzzDoc`、`FuzzMermaid`）；左右移动在像素界面上只经单元测试核对过 Shell 交给 phone-paint 的帧，没有自测用例；**未上真机**。

## 4. 能力目录

请求格式：`{"t": "req", "req": 编号, "cap": 能力名, "args": {...}}`。

**被拒绝的调用**：`res` 的 `err` 是系统的原话，Shell 自己拒绝时多半是用用户的语言写的一句话（「SIM 卡已锁定，先输入 PIN 码」）。给人看（提示、页面上的说明）的只是这句话：Go 的 `Call`、`Go` 失败时给 `*sdk.CallError`，`Error()` 是「能力名: 原话」（`tel.dial: …`），`sdk.Reason(err)` 才是原话（别的错误照原文）；TypeScript 的 `CallError` 的 `message` 本来就是原话，能力名在 `cap`（§9.2）。日志里记整个错误，`strings.HasSuffix`、`ui.Cancelled` 这类判断照旧对整个错误做。结果里有 JSON 装不下的值（不是数的数：NaN 或无穷大，系统自己的毛病）时，回答被拒绝，回 `the answer could not be encoded`（`ui.ErrUnencodable`），应用的日志记一行，兼容性报告里这个能力算一次出错；以前这样的回答会以「成功、没有数据」发出去。应用接着跑，可以再问（`shell` 的 `TestAnswerUnencodable`）。

权限一栏：
- 「—」表示不需要权限；
- 带「运行时」的，第一次使用时会弹出系统授权框。

### 4.1 支付与安全

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `attest.get` | `{nonce, alg?}` | 设备认证：设备号、设备证书、应用、启动状态、签名（设备号和设备证书每个应用拿到的都一样，重装、恢复出厂设置也不变，服务器凑在一起认得出是同一台手机：§6）；服务端用 `keystore.VerifyAttestation` 核对。`nonce` 不能带 `\|`：签的语句用 `\|` 连起应用、随机数和启动状态，密钥服务拒绝这样的随机数（`keystore.ErrNonceBar`，§13）。`alg: "sm2"` 用设备的 SM2 密钥签、附 SM2 设备证书（国密链）；不填是 Ed25519。`alg: "p256"` 用设备的 ECDSA P-256 密钥签（摘要用 SHA-256）、附 P-256 设备证书：这张证书是认证方的 Ed25519 根签的（`phone-cert-v0\|device-p256\|<设备号>\|<公钥>`，`keystore.DeviceCertMsgP256`；级别不是 `software` 时同 `auth.confirm` 一行），所以 `root.pub` 不变，服务端不用多钉一个根；要 P-256 是因为每个 TEE 都有它，设备和应用的密钥以后放得进去（现在密钥服务的后端把它放在软件里，TEE 后端也是，[31](31-lock-and-biometrics.md) §12.7）。P-256 的公钥是非压缩的点（65 字节：`0x04`、X、Y），签名是 r、s 接起来，各 32 字节、大端（IEEE P1363：GlobalPlatform TEE 的 `TEE_ALG_ECDSA_P256`、PKCS #11 的 `CKM_ECDSA`、WebCrypto 给的都是这样），不用 ASN.1 DER，都写成 base64；产线没发 P-256 证书的手机拒绝 `p256`（2026-12-19，宿主机测试 ✓，**未上真机**）。启动状态 `boot` 为 `unlocked` 表示机主解锁了设备（在设置里，或者 bootloader 解锁着：橙色；可能换过系统组件），支付类服务可以拒绝；`verified-boot:green` 是 bootloader 锁着、用 Kario 的钥匙验过，`verified-boot:yellow` 是用机主自己的钥匙验过，`verified-boot:red` 是没验过，有 vbmeta 的摘要时接在后面（`verified-boot:green;vbmeta=<十六进制>`，`keystore.ParseBoot` 分开）；没有 Kario 的 bootloader 的（QEMU 的 runqemu 那条路、开发机）是 `verified-boot:simulated`（[43](43-phone-partitions.md) §7.1）。启动状态（和下面的风险信号）只在证书链连到服务端钉住的根（认证方的生产根，出厂认证过的手机）时才算数；链只到手机自己做的根（没有出厂证书：开发机、模拟器、每个 6T 镜像）时，它是手机自己说的，不老实的系统也能说绿色，支付服务只能拿模拟的钱信它（飞钱把这种手机当测试设备，解锁着也付款，并在屏上写明）。认证还带**风险信号** `signals`：`developer_mode`（开发者模式开着）、`usb_debugging`（开发者模式开着，并且一台信任的电脑插在数据线上、不是文件传输，这时电脑能用开发者通道注入按键、读屏幕）、`ever_unlocked`（出厂以来解锁过）、`level`（平台级别）；开发者模式和 USB 调试是 Shell 在应用请求的那一刻说的，另两项是密钥服务自己的，调用方说了也不算。`ever_unlocked` 是密钥服务的记录（`keystore/ever-unlocked`）：解锁时写下，再锁上不删，恢复出厂设置也留着（[31](31-lock-and-biometrics.md) §11.1）；bootloader 在命令行上说解锁着（`androidboot.verifiedbootstate=orange`，6T 的 ABL、QEMU 上解锁的 U-Boot）时密钥服务也写它，和设置里的解锁一样（2026-12-07，宿主机测试 ✓，**未上真机**）；记录在数据分区的文件里，解锁着的人删得掉（量产要熔丝，像三星 Knox 的保修位）。风险信号由设备密钥另签一份 `sig_signals`（签的是认证本身加这几项），所以旧的服务端照旧只核对 `sig`、照样收下；改了任何一项、或者挪到另一份认证上，`keystore.VerifyAttestation` 都核对不过；旧系统和产线工站的认证没有 `signals`。第 2 版的风险信号（2026-12-08）说应用是不是**开发版本**：`dev_install`（开发商店签名的包，也就是开发者模式下电脑装的，`kario device install`、`phone-dev install`，[29](29-app-development.md) §3；或者开发机上 `kario run` 里的应用）和 `dev_key`（签这个包的开发者密钥，安装记录里的 `dev_pub`；`kario run` 的应用没签名，没有），是 Shell 说的；商店装的、系统自带的应用和小程序（代码来自它的网站，不管宿主是什么）都不是。只有开发版本带这两项，这时设备密钥再签一份 `sig_signals_v2`（认证本身、第 1 版的几项和这两项），`sig_signals` 照旧只签第 1 版的几项，所以只认第 1 版的服务端照样收下；给商店装的应用的认证加上 `dev_install` 或 `dev_key`、改了或去掉它们、拿走 `sig_signals_v2`，`keystore.VerifyAttestation` 都核对不过。服务端用 `keystore.Judge` 得出像 Play Integrity 那样的判定：`device`（证书链连到根，认证和风险信号都没被改过，启动状态是绿色或模拟的，没解锁、出厂以来也没解锁过）、`basic`（链和认证都对，但现在解锁着、以前解锁过、用机主自己的钥匙启动（黄色）、没验过（红色，或者不认识的启动状态），或者系统不带风险信号：去掉 `signals` 只会降成 `basic`）、`none`（核对不过），附上原因（`unlocked`、`ever_unlocked`、`self_signed`、`not_verified`、`no_signals`）；开发者模式、USB 调试和开发版本不降判定，由支付服务自己定（Play Integrity 也把它们留给应用），`Judge` 把它们一起交出来。判定还带 `security`：设备证书写的设备密钥在哪里（`software` 或 `tee`，见 `auth.confirm` 一行），不是认证里那个没签名的字段。**付款的规则**：`keystore.PayRefusal(判定, 开发者密钥...)`，Kario 的支付示例照它，服务端也可以另定：`device` 付款，再锁上的手机（`basic`，唯一的原因是 `ever_unlocked`）也付；别的 `basic` 都不付，`no_signals` 也不付，因为去掉了 `signals` 的认证和旧系统的认证分不出来，收下它，开发者模式的规则就谁都绕得过（代价：2026-12-07 以前的系统要先更新才能付款，Kario 还没有在用户手里的手机）；出厂以来解锁过、现在又锁上的手机照付，恢复出厂设置以后也一样（像 Google Pay：锁回原厂系统就能付；不像三星 Knox 的熔丝；机主 2026-12-08 定的），`ever_unlocked` 照旧在认证里，更严的服务端可以照它拒付；开发者模式开着（USB 调试也是）时不付，除非应用是开发版本、并且 `dev_key` 是这个应用的开发者自己交给服务端的开发者密钥之一：开发商店是电脑自己的，什么密钥、什么应用 ID 都给签，只看 `dev_install` 的话，谁都能在手机上没装那个支付应用时，开着开发者模式装一个顶着它的 ID 的应用，拿到能付款的认证。所以开发者模式下商店装的支付应用不付款，关掉开发者模式、再认证一次就付；开发者自己的开发版本照付（`kario run` 的应用没有 `dev_key`，不付）。拒绝的原因是 `none`、`basic` 的第一个原因或 `developer_mode`。宿主机测试 ✓（`keystore`、`programs/keystored`、`shell` 的 `TestAttestSaysWhichAppsAreDevelopmentBuilds`）。支付示例（`examples/pay-sample`）照它拒付，开发者密钥表是它的 `devKeys`（空的：开发者模式下谁的开发版本都不付）：打开时认证一次，首页写拒付的原因（「✗ 开发者模式下不付款：……」「✗ 设备不可信：设备已解锁……」）；每次付款前（扫码付款、转账、替别的应用付款）再认证一次，拒付时不叫出系统的安全确认，换成「未付款」页、再写一遍原因，所以关掉开发者模式不用重启，下一次付款就付（`examples/pay-sample` 的 `TestPayRefusal`，自测「支付示例：开发者模式下不付款……」✓）；付款码和感应付款（NFC）不看它（付款码页要在开发者模式下给电脑截屏，自测「开发者模式：电脑经数据线截屏……」）。飞钱（在 kario-os/feiqian）也照它拒付：它的服务器 phone-paysrv 登录时判，钱包每次付款前重新认证，所以开发者模式下转账停在「未付款」、不叫出系统的确认框，关掉开发者模式以后下一次就付；测试设备也一样，它们的例外只放过「已解锁」（2026-12-12，宿主机测试 ✓，**未上真机**，[45](45-6t-checklist.md) §14.91 的 T6）。服务端也可以把收到的认证交给信任服务核对（`POST /v1/attest/verify`，`{app, nonce, attestation}` → `{valid, model, certified, provisioned, unlocked, integrity, reasons, developer_mode, usb_debugging, dev_install, dev_key, level}`：证书链连到认证方的根，并且是哪个已认证型号、在产线上哪天灌装的，加上 `keystore.Judge` 的判定；证书链和陈述都对、但认证方的工厂记录里没有这台或它的型号没认证的，最多 `basic`（原因 `uncertified`）；开发版本的答复还带 `dev_install` 和 `dev_key`（商店装的应用的没有），字段名和 `keystore.Verdict` 的一样，后台可以直接按它读、交给 `keystore.PayRefusal`（kario-internal 的测试 ✓）；答复也带判定的 `security`，取自核对过的设备证书，不看认证里没签名的那个（2026-12-13，kario-internal 的测试 ✓）） | `attest` |
| | | 小程序发起的 `attest.get`、`auth.confirm`、`keystore.sign` 用的是**它自己的身份和密钥**：身份是「宿主 ID/小程序名」（如 `com.phone.miniapp/晨光咖啡点餐`），写进证书和签名摘要，服务端核对时用这个身份。宿主不能用小程序的密钥签名，小程序之间、小程序和宿主之间也不能。小程序的确认框在「应用：」那一行下面写着「来源：……（由该应用承载）」，中间是宿主给的小程序名：里面让文字另起一行或倒过来的字符换成空格，这一行在页面上只占一行，放不下时在「（由该应用承载）」前截短、以「…」结尾，所以名字再长也折不出以系统的字开头的一行（2026-12-16；文字界面和 phone-paint，帧里覆盖层的 `warn_keep`，[23](23-renderer-protocol.md) §4；phone-gui **未实现**；`shell` 的 `TestMiniProgramSourceOnOneLine`、phone-paint 的 `a_quoted_warning_is_drawn_on_one_line`，改以前的代码上失败；**未上真机**）。系统权限框上写着谁要的那一行也这样（2026-12-17）：小程序借宿主的权限时是「「宿主」中的「小程序名」」，下面一行「请求使用（授权给「宿主」）：」，应用自己要时是「「应用名」请求使用：」；里面的名字同样把让文字另起一行或倒过来的字符换成空格，每一行只占一行，放不下时在系统自己的结尾（右引号、「」请求使用：」、「」）：」）前截短、以「…」结尾，所以小程序名再长也折不出以「请求使用」这样的系统的字开头的一行（以前文字界面把整行截短，连右引号一起截掉，phone-paint 折行；文字界面和 phone-paint，帧里覆盖层的 `quotes`，[23](23-renderer-protocol.md) §4；phone-gui **未实现**，照旧折行；`shell` 的 `TestPermissionAskerOnOneLine`，改以前的代码上失败；phone-paint 的 `a_permission_dialogs_asker_is_drawn_on_one_line`；**未上真机**） | |
| `auth.confirm` | `{key, prompt, payload, alg?, bio_key?}` | 系统可信确认框，用户输入密码后，用应用密钥对「显示的文字 + 载荷」签名，返回签名和证书链（所见即所签）。证明和设备认证都带 `security`：`software`（现在，密钥服务是系统进程）或 `tee`。这个级别由设备证书担保：工站知道让设备在哪里生成的设备密钥，认证方的 CA 把它签进证书（§11 的 `CertifySecurity`；每条链写各自的级别是 `CertifyLevels`）。说 `software` 的证书还是原来的样子，签的是 `phone-cert-v0\|device\|<设备号>\|<公钥>`，不认识级别的旧服务端照样核对；说 `tee` 的证书是 `tee:` 加上对 `phone-cert-v1\|device\|<设备号>\|<公钥>\|tee` 的签名（`keystore.DeviceCertMsgSecurity`；SM2 链是 `device-sm2`，`DeviceCertMsgSM2Security`；P-256 链是 `device-p256`，`DeviceCertMsgP256Security`，Ed25519 根签，2026-12-19）。改了或去掉级别，证书就核对不过，不认识的级别也不过。设备认证里的 `security` 密钥服务照自己的证书报，但这一份不在签名里：服务端以 `keystore.Judge` 判定里的 `security` 为准（取自核对过的证书），不看认证里的字段；密钥放在软件里的密钥服务不装说 `tee` 的证书（`InstallCert` 拒绝）。证书的级别说的是设备密钥。证明里的 `security` 说应用密钥在哪、密码和指纹在哪验，不比设备证书说的高：应用密钥由同一个密钥服务生成和保管，现在都是 `software`，设备密钥在 TEE 里的手机上也是（2026-12-16 起，[31](31-lock-and-biometrics.md) §12.7「TEE 后端」）；这一份也不在签名里，有了 TEE 以后每把应用密钥在哪里要另外证明（**未实现**）。现在所有证书都说 `software`（2026-12-13，宿主机测试 ✓，[31](31-lock-and-biometrics.md) §4.5）：TEE 的 QEMU 镜像上只有 Ed25519 的设备密钥在 TA 里，工站能只给那条链写 `tee`（`factory.ProvisionLevels`，要 TA 的声明验过），默认关，等负责人决定（2026-12-14，宿主机测试 ✓，**未上真机**，[31](31-lock-and-biometrics.md) §12.7）。`alg: "sm2"` 在第一次创建这把密钥时选国密 SM2（摘要用 SM3），之后密钥一直用这个算法；不填是 Ed25519。`alg: "p256"` 选 ECDSA P-256（摘要用 SHA-256，公钥和签名的写法同 `attest.get`）：设备的 P-256 密钥签应用密钥的证书，Ed25519 根签设备的 P-256 密钥，`keystore.VerifyConfirm` 照样核对（2026-12-19，宿主机测试 ✓，**未上真机**）。`bio_key` 再给一把绑定指纹的密钥：用户在设置里打开了「指纹用于支付」并录了指纹时，确认框也收指纹，匹配后用 `bio_key` 签名（证明里 `key_alias` 是它、`bio: true`，证书写明指纹绑定，`keystore.VerifyConfirm` 照样验）；支付密码照旧用 `key` 签名，并顺带生成 `bio_key`（只在这时生成）；录入或删除指纹后 `bio_key` 作废，确认框退回支付密码，确认后重新生成（[31](31-lock-and-biometrics.md) §5）。**确认签的是什么**：`phone-confirm-v0\|<身份>\|<key>\|<prompt>\|<payload>` 的 SHA-256（SM2 密钥用 SM3）的十六进制，即证明里的 `digest`（`keystore.ConfirmDigest`、`ConfirmDigestAlg`），密钥签这串十六进制；身份是应用 ID，小程序是「宿主 ID/小程序名」。字段用 `\|` 连接、不转义，载荷在最后、可以有任何字符，所以 **`prompt` 里不能有 `\|`**：否则提示「`Pay ¥1\|x`」配载荷「`y`」和提示「`Pay ¥1`」配「`x\|y`」摘要相同，服务端分不清用户看到的是哪段文字、配的是哪个载荷。这样的请求系统不弹确认框，`auth.confirm` 直接返回错误 `a confirmation's prompt cannot hold "\|"`（`keystore.ErrPromptBar`）；密钥服务也不签（支付密码和指纹的令牌都不算用过），`keystore.VerifyConfirm` 也不收（规则是 `keystore.CheckPrompt`）。身份和 `key` 不用管：`key` 只能有字母、数字和 `._-`；小程序名可以有 `\|`，但证书把身份和 `key` 绑在密钥上，`VerifyConfirm` 只收这个身份、这个 `key` 的密钥的签名，所以对一把密钥来说 `prompt` 前面那段是固定的。把外来文字（商户名、收款人）放进提示的应用要先去掉或换掉其中的 `\|`，否则这笔确认被拒。`keystore.sign` 签 `phone-sign-v0\|<身份>\|<key>\|<payload>`，载荷在最后，有 `\|` 无妨。服务端的 `keystore.VerifySign` 和 `VerifyConfirm` 一样只收所问身份、所问 `key` 的密钥的签名，两者也都拒绝密钥服务不会为之生成密钥的身份或 `key`（`keystore.CheckKeyName`，`key` 里有 `\|` 就拒），否则问小程序「`o`」的 `a\|y` 时会收下小程序「`o\|a`」的密钥 `y` 的签名。格式没变，旧的服务端照样核对新系统的证明；更新前的系统仍会签带 `\|` 的提示，这样的证明按带 `\|` 的读法核对时新的 `VerifyConfirm` 拒绝，按另一种读法（`\|` 后面那段算载荷）它分辨不出（2026-12-13，宿主机测试 ✓） | `keystore` |
| `keystore.sign` | `{key, payload, alg?}` | 不需要确认的签名（如付款码）；`alg` 同上 | `keystore` |
| `keystore.seal` | `{purpose, data}` | 密封存储（级别 2，2026-12-13）：把至多 4096 字节的 `data`（base64）交给密钥服务，用这个应用自己的密钥（AES-256-GCM）封好，返回 `{sealed}`（`k1.` 开头的文本），应用自己存（文件、`storage`），要用时 `keystore.unseal`。适合登录令牌、数据库密钥这类不想明文落盘的东西：抄到别的手机上、恢复出厂设置以后都打不开。密钥从设备密钥、数据分区的盐、应用的身份和一个跟应用的其它密钥放在一起的随机数派生，不出密钥服务（[31](31-lock-and-biometrics.md) §11.3）；应用的身份和 `purpose`（1 到 128 字节，应用自己起名，比如 `token`）写进附加数据，别的应用、换个用途都打不开，改一个字节也打不开。宿主替小程序封（Go 的 `SealAs`）时用的是小程序自己的身份，宿主和别的小程序打不开。小程序用 `phone.seal(purpose, data)`（2026-12-13）：要在 `app.json` 里声明 `keystore` 权限（第一次用时系统问用户，授权记在这个小程序名下），宿主先查参数（用途 1 到 128 字节、至多 4096 字节，和密钥服务同一条规则 `keystore.CheckSeal`），再以小程序的名字作 origin 调这个能力，只带用途和数据，小程序在参数里写别的来源也没用；小程序关掉后留着时（[29](29-app-development.md) §5.4）调用直接失败（`the mini-program is not open`），和扫码一样，因为第一次用时要问用户。系统自己封存的秘密（账户的密码）是另一套，解锁设备时不清。Go：`app.Seal(purpose, data)`；TypeScript：`@kario/ui` 的 `seal(purpose, data)`（字符串按 UTF-8） | `keystore` |
| `keystore.unseal` | `{purpose, sealed}` | 打开 `keystore.seal` 给的 `sealed`，返回 `{data}`（base64）；只有封它的应用用同一个 `purpose` 打得开。应用的密钥清掉以后（卸载、恢复出厂设置、设置里解锁设备、再锁上：和它的其它密钥一起清），以前封的再也打不开，错误是 `the key it was sealed under is gone`（`ui.ErrSealGone`；Go 的 `sdk.SealGone(err)`，TypeScript 的 `sealGone(err)`），应用当作刚装好那样重来（重新登录、换新的数据库密钥）；不是这个应用、这个用途封的，或者被改过，错误是 `not sealed by this app for this purpose, or changed`（`ui.ErrSealInvalid`）。Go：`app.Unseal(purpose, sealed)`；TypeScript：`unseal(purpose, sealed)`（字节）、`unsealText`（字符串）；小程序：`phone.unseal(purpose, sealed)`（`Uint8Array`）、`phone.unsealText`（字符串），被拒时 Promise 的错误的 `message` 就是上面的错误原文，`phone.sealGone(e)` 判断是不是密钥清掉了。宿主机测试 ✓（`keystore`、`programs/keystored`、`shell` 的 `TestAppSealThroughTheShell`、`TestAppSealGoneWithTheAppsKeys`、`sdk`、`cmd/kario` 的 `TestKarioUISeal`；小程序桥：`apps/miniapp` 的 `TestSealForTheProgramOnly`（小程序 A 封的 A 打得开，B 和宿主自己是 `ErrSealInvalid`，宿主的密钥清掉后 A 是 `ErrSealGone`）和 `TestSealRefusedWhileClosed`），兼容测试的探针也查（§11），**未上真机** | `keystore` |
| `origin.forget` | — | 让系统忘掉为应用承载的一个来源记着的东西（级别 2，2026-12-17），宿主删掉它承载的小程序时用：来源就是请求的 origin，忘掉身份「宿主 ID/来源」（如 `com.phone.miniapp/计数器`）下用户的授权和使用记录、系统收回授权的日期、只给大概位置的设置、交给它的文件，以及密钥服务里它的密钥（像卸载一样先把欠密钥服务的 `forget` 记在盘上再调，调成之前这个身份的密钥调用一律拒绝），所以它封的再也打不开（`ErrSealGone`），以后装上的同名小程序从头开始。宿主自己的和它的其它来源的都留着。返回 `{forgotten: true}`；不带 origin 的请求被拒。小程序宿主的「删除」用它（[29](29-app-development.md) §5.4）。Go：`app.GoAs(origin, ui.CapOriginForget, nil, nil, done)`。宿主机测试 ✓（`shell` 的 `TestOriginForgetThroughTheShell`、`TestOriginForgetOwedUntilDropped`，`keystore` 的 `TestForgetOneMiniProgram`），**未上真机** | — |
| `scan.qr` | — | 系统扫码界面，只返回识别出的文本，应用拿不到画面 | `camera`（运行时） |

### 4.2 通信

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `push.register` | — | `{token}`：交给你的服务器，通过网关给这个设备上的你的应用发推送（[21](21-push.md)）。网关回 410 表示应用已被卸载，服务器应删掉这个令牌。数据部分建议端到端加密，网关只转发密文：用 `push.key` 取公钥交给服务器，服务器用 `push` 的 `Seal` 加密，应用收到后用 `push.open` 解开 | — |
| `push.key` | `{rotate}`（可选） | `{key}`：本应用的端到端推送公钥（X25519）。私钥由系统密钥服务保管，应用拿不到，以后放进 TEE。`rotate: true` 换一把新密钥：上一把还能解开换钥前加密的数据，再早的就解不开了 | — |
| `push.open` | `{data}`：`e1.` 开头的密文 | `{data}`：base64 的明文。系统用本应用的私钥解密；别的应用的密文解不开 | — |
| `media.call.start` | `{peer, video}` | `{call_id, local, remote}`：音视频通话的画面流名称；媒体服务走了时通话结束，应用收到 `call.ended`（§5） | `microphone`（运行时），视频另需 `camera` |
| `media.call.control` | `{call_id, mic, cam}` | 开关麦克风、摄像头 | — |
| `media.call.end` | `{call_id}` | 结束通话 | — |
| `tel.dial` | `{number}` | 拨打电话；商店安装的应用每次都由系统写明打给谁、请用户确认，声明了 `phone` 也一样（付费号码是最老的骗术）；系统镜像里的电话、通讯录应用不问（通讯录拨出的通话界面归电话应用）。已经在通话时是第二路：接通的那一路先保持；还在接通或振铃、已有两路、正在紧急呼叫时不拨，错误里写明原因和「按通话键回到通话」。紧急号码只在正在紧急呼叫时不拨，别的时候系统挂掉挡路的通话再拨（同安卓，[04](04-ui-language-telephonyd.md)） | — |
| `tel.answer` / `tel.hangup` / `tel.hold` / `tel.mute` | `{call_id, on}` | 接听、挂断、保持、静音；另一路接通时接听等待的来电先保持那一路，恢复保持的那一路是两路切换 | `phone` |
| `tel.dtmf` | `{call_id, tones}` | 往接通的电话里发按键音（DTMF，打语音菜单）：`tones` 是 1–32 个 `0`–`9`、`*`、`#`、`A`–`D`；最近发的 64 个在通话的 `dtmf` 里 | `phone` |
| `tel.calls` / `tel.log` | — | 进行中的通话；通话记录 | `phone` |
| `sms.send` / `sms.list` / `sms.read` | `{to, text, media?, subject?, at?, zone?}`（默认短信应用还能用 `{id}` 重发没发出去的、立即发定时的）/ `{peer?, query?, folder?, limit?, before?}` / `{peer}` | 发短信、列短信（一个会话的，号码怎么写都行；或内容、号码含 `query` 的；或 `folder: "blocked"` 拦截文件夹的；都不给就是拦截文件夹以外的全部；旧的在前；`limit` 和 `before` 从最新的一头往前一页一页地读：这些里最新的 `limit` 条，`before` 给的是哪条就只要比它早的（phone-smsd 没有这个 id 时报错），定时的算比别的都新，所以最新的一页末尾带着定时的；不给就是整个列表）、把一个会话标为已读。`to` 里几个号码用逗号隔开是群发；`media` 是应用看得到的照片（`media:<id>`，至多 5 张）；带图片、主题或群发的作为彩信发。短信存在 phone-smsd（[32](32-messaging.md)）；每条带 `thread`（会话：按 E.164 规整的号码，群聊是成员号码排序后用逗号连起来）、`state`（`sending` / `sent` / `delivered` 送达 / `failed`）、`code`（识别出的验证码）；彩信还带 `kind: "mms"`、`subject`、`parts`（`{type, name, size, media}`，图片的 `media` 可放进图片节点）、`members`（群聊的号码）、`mms`（没下载完时：`pending` / `downloading` / `failed` / `expired`）；保存的闪信带 `flash`。`at`（Unix 秒，只给默认短信应用）是定时发送：短信存成 `state: "scheduled"`，带 `due`（发出的时刻）和 `zone`（选时间时的时区，只用来显示），phone-smsd 到点发出，重启后照旧；那一刻是固定的，手机之后换了时区也在这一刻发；时间已过（超过 1 分钟）或超过一年后的不收；`sms.delete` 删掉就是取消。不是默认短信应用的商店应用发的每一条，系统都写明发给谁、内容是什么，用户确认才发 | `sms` |
| `sms.threads` / `sms.alerts` | `{folder?}` / — | 会话列表（最后一条、条数、未读数、草稿 `draft` 和它的时间 `draft_at`，新的在前；只有草稿的会话条数为 0）；收到过的紧急警报（小区广播：级别、频道、内容、时间） | `sms` |
| `sms.delete` / `sms.block` / `sms.blocked` / `sms.download` | `{ids}` 或 `{peer}` / `{number, on}` / — / `{id}` | 删短信或整个会话；拦截或取消拦截号码或号段（`1065*`，回拦截名单）；拦截名单；重新下载没下载下来的彩信。只给默认短信应用（`sms` 角色：默认是系统的短信，用户可在设置里换成别的有 `sms` 权限的应用）：别的应用有 `sms` 权限也不行（Android 只让默认短信应用写短信库） | `sms` |
| `block.list` / `block.set` | — / `{number?, word?, on?, hidden?, unknown?}` | 系统的拦截名单（来电和短信共用）：`{numbers, hidden, unknown, words}`，`numbers` 里是 E.164 号码和以 `*` 结尾的号段，`hidden` 拦截隐藏号码，`unknown` 拦截通讯录以外的号码，`words` 是关键词（含有它的短信不管谁发的都进「已拦截」，只管短信；比较时只看字母和数字，不分大小写和全角半角，至多 200 个，每个至多 40 字）；`block.set` 拦截（`on`）或取消拦截一个号码、号段或关键词、设两个开关，回新的名单。拦截的来电不响铃直接拒接、通话记录里是 `blocked`。只给默认短信应用、系统的电话和设置 | — |
| `tel.ussd` | `{code}` / `{text}` / `{cancel}` | 发 USSD 码（`*100#`）、回复网络的菜单或提问、结束会话；回 `{state, text}`：`done` 是网络的最后答复，`input` 表示网络在等回复。`*#06#` 由手机自己答 IMEI，不发给网络。网络主动发来的 USSD 作为 `tel.ussd` 事件交给电话应用。只给系统镜像里的应用：这类码能开通收费业务 | `phone` |
| `contacts.list` | — | 联系人，按拼音排：`{id, name, number, numbers, emails, addresses, notes, nickname, org, title, birthday, anniversary, urls, pinyin, groups, photo, book, read_only}`（`groups` 是它所在群组的 ID）。`numbers` 是 `[{number, label}]`，`label` 是 `mobile` / `home` / `work` / `other`；`emails` 是 `[{address, label}]`，`addresses` 是 `[{label, po_box, extended, street, city, region, postcode, country}]`（vCard ADR 的七个部分），这两种的 `label` 是 `home` / `work` / `other`；`photo` 是照片的键（没有时为空，显示用图片的 `src: "contact:<photo>"`）；`book` 是它所在的通讯录（`contacts.books` 的 `id`，空的是只在手机上），`read_only` 为真时那本通讯录只读（联系人只在服务器上改，系统不让改、搬、删，也不能加进群组、合并）；`nickname`、`org`（单位，vCard ORG 的第一部分）、`title`（职位）各一行，`birthday`、`anniversary` 是 `YYYY-MM-DD`，不带年份的是 `--MM-DD`，`urls` 是网址（至多 4 个）；`number` 是第一个号码（只认一个号码的旧应用照旧能用）；`pinyin` 由系统按名字算（拉丁字母的名字就是它的词），供九宫格搜索（`ui.ContactMatches`） | `contacts`（运行时） |
| `contacts.save` | 联系人（没有 `id` 是新建；只给 `number` 也行） | 存好的联系人（带 `id`）。系统先弹框写明存什么（姓名、每个号码和类型、邮箱、地址、有没有照片、备注、昵称、单位、职位、生日、纪念日、网址）、哪个应用要存，用户确认才存；改已有的联系人（带 `id`）还要 `contacts` 权限。保存的就是给的样子：没给的邮箱、地址、照片、备注和别的字段都算没有，改联系人时把 `contacts.list` 读到的原样带回来。名字最多 64 字，号码最多 8 个、每个 40 字节，邮箱最多 8 个、每个 254 字节，地址最多 4 个、每部分 100 字，备注最多 1000 字，昵称、单位、职位各 100 字，网址最多 4 个、每个 1000 字节，多出的截掉；不是日期的生日、纪念日不存；没有名字时用第一个号码。`photo` 是 `contacts.photo` 给的键（系统没有的键拒绝）。新建的进默认的通讯录（设置 › 账号 › 新联系人存到）；`book` 为 `phone` 只存在手机上，系统的通讯录应用还可以给 `contacts.books` 里能写的一本（给只读的一本时进默认的通讯录）。只有系统的通讯录应用能把联系人搬到另一本：改的时候给另一个 `book`（能写的一本，或 `phone`），联系人的 ID、照片、群组不变，旧的那本在下次同步时从服务器上删掉它、新的那本建一张新名片；别的应用改的时候 `book` 不管用。只读通讯录里的联系人改、删都拒绝（「…在只读的通讯录里：只能在它的服务器上改」）。答的时候已经写到盘上；写的时候系统照常收键（在主循环外写，其间又存的并进下一次写，只写最新的一份）。写失败时答这个错误，通讯录回到上次写到盘上的样子：其间别的存、删也一起退回、各自答这个错误，其间读过 `contacts.list` 的正在运行的应用收到 `contacts` 事件（[37](37-motion.md) §9.7） | 新建 —；修改 `contacts`（运行时） |
| `contacts.delete` | `{id}` | 系统写明删谁、请用户确认后删除；和 `contacts.save` 一样写到盘上才答，写失败时一样退回 | `contacts`（运行时） |
| `contacts.import` | `{undo?}` | `{file, count, skipped, merged?, same?, unreadable?, full?, undone?}`。系统列出「文件」里的 vCard 名片（`.vcf`，2.1 / 3.0 / 4.0；菜单里还有 SIM 卡上的联系人），用户选一个，系统读出里面的联系人（姓名、号码、邮箱、地址、内嵌的照片、备注；不带群组），写明有几个新的、几个并进同一个人的已有联系人（[19](19-core-apps.md) §1；已在通讯录里的、没有名字也没有号码的不算）、请用户确认后加入（新的进默认的通讯录）：`count` 是新加的，`merged` 是并进去的，`skipped` 是 `same`（已有）、`unreadable`（读不出）、`full`（通讯录满了）的和。系统记下最近一次导入，菜单里可以撤销。`{undo: true}` 撤销它（系统确认；回 `{file, count, merged, undone}`：删掉的、拿掉内容的个数），只给系统的通讯录。应用只知道数量，看不到文件 | — |
| `contacts.export` | — | `{file, count}`。系统确认后把全部联系人写成一个 vCard 3.0 文件存进「文件」（带邮箱、地址；照片也带上，除非文件会超过 4 MB，这时都不带，确认框里写明）；文件不交给发起的应用，用户自己决定给谁 | `contacts`（运行时） |
| `contacts.groups` / `contacts.group` | — / `{op, id?, name?, contacts?}` | 群组：`[{id, name, members}]`（`members` 是联系人 ID；`contacts.list` 的每个联系人也带 `groups`）。`op` 是 `create`（`name`）、`rename`（`id`、`name`）、`delete`（`id`，联系人保留）、`add` / `remove`（`id`、`contacts`），回群组。群组名至多 40 字、不重名，至多 100 个。系统先写明改什么、请用户确认；群组按名字和账号同步（[19](19-core-apps.md) §1.1） | `contacts`（运行时） |
| `contacts.photo` / `contacts.books` | `{media}` / — | `photo`：把应用能看的一张照片（`media.pick` 交给它的那张，`media:<id>`）做成联系人的照片，回 `{photo}`，再用 `contacts.save` 存到联系人上：系统取照片中间的正方形，缩到至多 256 × 256，存成至多 48 KB 的 JPEG（`ui.ContactPhotoSide`、`ui.ContactPhotoBytes`）；没交给应用的照片、不是图片的拒绝。`books`：账号里打开着的通讯录 `[{id, name, account, default, read_only}]`：`account` 是账号的名字（Kario 账号或服务器的主机名，系统应用另带用户名），`default` 是新联系人默认存进的那本（都不是时存在手机上），`read_only` 的那本只从服务器同步下来，联系人不能存进去、搬进去 | `contacts`（运行时） |
| `contacts.dates` | — | 只给系统的日历应用（别的应用一律拒绝）：有生日或纪念日的联系人 `[{id, name, birthday?, anniversary?}]`（格式同 `contacts.list`），联系人别的东西一样不给；日历拿它显示每年的生日、纪念日（[19](19-core-apps.md) §1） | — |
| `contacts.speeddial` | — / `{key, number, id?}` / `{key}` | 待机界面的快速拨号（[19](19-core-apps.md) §5.7），只给系统的电话和通讯录（别的应用一律拒绝）：不带参数读，回设了的键 `[{key, id, name, number}]`（`ui.SpeedDial`，按 2–9 排）；带 `key` 和 `number` 把有这个号码的联系人设到这个键上（`id` 指明是哪个联系人，`key` 是 `2`–`9` 之一，`ui.SpeedDialKeys`；电话经选择器设键时交的是 `contacts.pick` 给它的 `id`，同一个号码的两个联系人也设得对），只带 `key` 把这个键空出来；改了以后回新的键，另一个应用收到 `contacts` 事件。键存在 Shell 的状态里，跟着联系人（号码删掉打第一个号码，联系人删掉键就空），备份时跟着手机自己的联系人的名片走。平台等级 2 | `contacts`（运行时） |
| `contacts.merge` | `{ids}` | 把几个联系人合并成第一个：号码（合起来超过 8 个就不合并）、邮箱、地址、备注、群组合在一起，名字用第一个的（第一个只有号码时用别的名字），照片用第一个有照片的，其余的删掉；回留下的联系人。系统先列出要合并的联系人、请用户确认 | `contacts`（运行时） |
| `contacts.pick` | — | 系统的联系人选择器：列出联系人的每个号码，边打边找（名字、拼音全拼或首字母、号码），用户选一个，应用只拿到 `{name, number, numbers}`（只有选中的这个号码）；`contacts.speeddial` 服务的应用（系统的电话和通讯录，有 `contacts` 权限时）另外拿到联系人的 `id`，好把选中的这个联系人设到快速拨号的键上（两个联系人可能是同一个号码，[19](19-core-apps.md) §5.7），别的应用（第三方的、冒充系统应用 ID 的装上的应用）都没有；关掉回 `cancelled`。不要权限：用户自己选就是授权 | — |
| `sms.draft` | `{peer, text}` | 存一个会话的草稿（`peer` 是号码或群聊的号码，和 `sms.send` 的 `to` 一样；`text` 为空就删掉），phone-smsd 存着，重启后还在，`sms.threads` 里带出来；往这个会话发短信时草稿自动删掉。只给默认短信应用 | `sms` |
| `sms.backup` / `sms.restore` | — | `{file, count, skipped?}`。备份：系统写明要存几条短信、文件名（`sms-年月日时分秒.xml`），用户确认后把全部短信（含「已拦截」，不含定时的和正在发的）写成安卓「SMS Backup & Restore」的 XML 存进「文件」；彩信只存主题和文字（图片在相册里）。恢复：系统列出「文件」里的 `.xml`，读出用户选的那个（短信和彩信的文字部分；草稿、只有图片的彩信不算），写明有几条，确认后交给 phone-smsd 导入，已有的（同一会话、方向、时间、内容）跳过。文件不交给应用，应用只知道数量。只给默认短信应用 | `sms` |
| `sms.vcard` | `{id, index}` | `{file, count, skipped}`。彩信里的名片（`text/vcard`、`text/x-vcard` 或 `.vcf`）：系统读出里面的联系人，和从「文件」导入 vCard 一样写明有几个新的、请用户确认后加入 | `sms` |
| `sms.otp` | `{seconds?}`（默认 120，至多 300） | `{code, from}`。等下一条带验证码的短信（发起之后到的才算），系统弹框写明哪个应用要、短信是谁发的、内容和验证码，用户同意才交出验证码，别的都不给；拒绝回 `cancelled`，等不到回错误。同一个应用再发起就替换上一次；几个应用都在等时先给前台的。锁屏设了 PIN 码时不弹（继续等）。像安卓的 SMS User Consent API，不要权限：用户同意就是授权 | — |
| | | 系统的通讯录应用（`com.phone.contacts`）写入时不弹这些框：用户就在它里面编辑，删除前的确认是它的动作的 `confirm`，同样由系统画。通讯录变了（系统确认的写入、蓝牙收到的名片）时，有 `contacts` 权限、正在运行的应用收到 `contacts` 事件（§5） | |

### 4.3 声音（[20](20-audio.md)）

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `media.list` | `{kind}`（缺省为 `audio`） | 媒体库里的条目；`kind: "image"` 列照片，需要 `photos`（运行时） | — / `photos` |
| `media.list@2` | `{kind?, offset?, limit?}` | 一页（§2.3）：`{items, total, next?}`，从第 `offset` 项起至多 `limit` 项（1–500，默认 100），顺序和 `media.list` 一样，`next` 是下一页的 `offset`（没有就是最后一页）；`kind`、`offset`、`limit` 不对报错；照片、视频同样要 `photos` | — / `photos` |
| `audio.play` | `{media}` | 播放媒体库里的一项（类别 `media`） | — |
| `audio.control` | `{id, op}` | `pause` / `resume` / `stop`，只能控制自己的流 | — |
| `audio.state` | — | 自己的流 | — |
| `audio.route` | `{route}` | `earpiece` / `speaker`（`ui.RouteEarpiece` / `ui.RouteSpeaker`）；最后一路通话结束时系统切回 `earpiece` | `phone` |
| `audio.stream` | `{name}` | 一路自己的声音：回复带一块共享内存环形缓冲区（§7） | — |
| `audio.record` | `{name}` | 录音：回复带环形缓冲区，麦克风的声音写进去；只在前台或通话中可用，离开前台即停止，状态栏有指示 | `microphone`（运行时） |

### 4.4 时间

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `alarm.set` | `{id, time: "HH:MM", label, daily, workdays, days, on}` | 系统闹钟：应用没运行也会按时响。带着已有的 `id` 是改那个闹钟；重复：`daily` 每天，`workdays` 地区的工作日（周一到周五，有节假日安排时按它），`days` 星期几（0 星期日到 6 星期六），都不给是一次；回答带 `next`（下一次响，Unix 毫秒） | — |
| `alarm.cancel` / `alarm.list` | `{id}` / — | 取消；列出自己的闹钟（各带 `next`） | — |
| `notify.schedule` | `{id, at, zone?, repeat?, title, body?, arg?}` | 定时通知：系统在 `at`（`YYYY-MM-DDTHH:MM`）那个钟点显示这条通知。`zone` 是 IANA 时区名：09:00 Asia/Shanghai 的会议在哪儿都是那个时刻；不写是浮动时间，跟着到点时手机所在的时区（每天 08:00 吃药，出差也是当地 08:00）。夏令时跳过的钟点（02:00–03:00 里的 02:30）在跳过之后同样远的地方来（03:30），重复的钟点取第一次。`repeat` 是 `daily` 或 `weekly`（按日历的天，不是 24 小时）。`arg`（至多 256 字节）是用户打开这条通知时应用收到的深链接。同一个 `id`（1–64 字节）再排就替换旧的；不重复的时间已经过了就拒绝。回复带 `next`：下一次的时刻（Unix 毫秒）。系统保存（重启 Shell、重启手机都在），到点自己显示，冻结的、没在运行的应用不被唤醒；挂起时 RTC 像闹钟一样在它之前 3 秒叫醒手机（[28](28-battery.md) §3）；手机关着时到点的，开机后补上，正文写明「关机期间错过」，重复的从下一次接着排。每个应用至多 64 个（`ui.MaxScheduledNotifs`，同 iOS）；用户在设置里关了它的通知时到点什么也不显示；卸载时删掉。开发机上单元测试和自测 ✓，QEMU 上自测「日历：新建带提醒的日程……」✓（2026-11-27 夜间链 r86），一加 6T 上同一用例 ✓（2026-11-26）；挂起时的 RTC 唤醒**未上真机**（只在单元测试里查过） | `notifications` |
| `notify.cancel` / `notify.list` | `{id}` 或 `{all: true}` / — | 取消一个或全部（回 `{cancelled}`，个数）；列出自己的（最近的在前，带 `next`） | `notifications` |
| `locale.get` | — | 系统排日期用的：`{lang, region, zone, clock_24h, first_weekday, date_order}`，`first_weekday` 是一周的第一天（0 周日 … 6 周六，按地区，照 CLDR：中国大陆周一，美国、台湾周日），`date_order` 是 `ymd`、`dmy` 或 `mdy`（中文和东亚的地区年月日，美国月日年，其余日月年）；系统的日期输入框也照这些显示 | — |
| `holidays.get` | — | 地区的法定节假日日历：`{region, source, days_off, workdays}`，`days_off` 是放假的日子，`workdays` 是调休上班的周末（`YYYY-MM-DD`）；就是卡包门禁卡用的那份（更新服务器签名下发，每天取一次，[25](25-system-update.md) §0）；手机没有这个地区的日历时两个都是空的。仓库里只有自测用的测试日历（`source` 写着），真的日历数据**未实现** | — |
| `time.offsets` | `{zone, from, to}`（Unix 秒，至多相隔 50 年） | 一个时区在这段时间里的 UTC 偏移：`{zone, spans: [{start, offset}]}`，每段从 `start` 起是 `offset` 秒（东为正），第一段从 `from` 之前开始；不认识的时区报错。给要显示别的时区时间的应用（日历导入的事件）：TypeScript 的运行时里只有手机自己的时区，没有时区库 | — |

### 4.5 系统设置（仅系统应用）

| 能力 | 说明 | 权限 |
|------|------|------|
| `perm.list` / `perm.set` | 列出、修改所有应用的运行时权限（设置应用用）；每一项带 `last_used`（毫秒时间戳）和 `uses`：这项授权最近一次被用到的时间和次数；`reset`：应用 90 天没打开，系统哪天收回了这项授权（[17](17-app-sandbox.md) §1）；`location` 那一项的 `approximate`：只给大致位置；`state_off`：这项的状态在这台手机上为什么不生效（网络权限设成 `wifi`、内核没有按应用防火墙时，[17](17-app-sandbox.md) §1），状态照样存着。`location_background` 只能设成 `granted` 或 `denied`（没给过、还没问过的也列为 `denied`；问不问是 `location.background` 的事），只给声明了它的应用本身（不给小程序），设成 `granted` 时连带允许 `location`；`location` 改成 `denied` 或 `ask` 时连带收回 `location_background`，改成 `ask` 时精度也回到精确（§4.7） | `system` |
| `wifi.state` / `wifi.set` / `wifi.connect` / `wifi.forget` | Wi-Fi（iwd）：状态、附近的网络（信号强的在前，`signal` 是 0–4 格，`known` 已保存，`connected`）、连上后的地址；`set` 的 `{enabled}` 开关；`connect` 的 `{ssid, passphrase}`：没保存过的加密网络要带密码，不带时回 `the network needs its passphrase`（保存过的网络、iwd 说保存的密码不对时也是这个）；没保存过的企业网络（802.1X）要带 `{identity, passphrase, domain}`，`eap` 是 `peap`（默认）或 `ttls`（内层都是 MSCHAPv2），或 `ttls-pap`（TTLS，内层 PAP），缺了回 `the network needs a user name, password and domain`；密码只交给 iwd 保存（`/var/lib/iwd`），用来自动重连；`forget` 的 `{ssid}` 删掉保存的网络（连同它的计费选择）。每个网络还有 `metered_choice`（用户选的 `metered` 或 `unmetered`，自动时没有）、`metered`（算不算计费，连着的那个是最后的结论）和 `metered_hint`（自动检测为什么算计费：`dhcp` 或 `hotspot`）；`set` 的 `{ssid, metered}` 改一个网络的选择（`auto`、`metered`、`unmetered`，[25](25-system-update.md) §6.1）。开发机上是模拟的网络 | `system` |
| `bt.state` / `bt.set` / `bt.pair` / `bt.forget` | 蓝牙（BlueZ）：本机名称、开关、是否在搜索、已配对和附近的设备（已配对的设备带 `phonebook`：`allowed` / `denied`，它能不能经 PBAP 读通讯录和通话记录，没问过时没有）；`set` 的 `{enabled, discover}`，或 `{address, phonebook}` 允许、收回这台设备读通讯录；搜索（`discover: true`）归发起它的应用，只有在前台、亮着屏的应用能开，不然回错误；这个应用离开前台、被冻结、退出或息屏时系统替它停掉（安卓的设置只在配对页面在前台时搜索，忘了停的搜索会让射频每隔十几秒查询一次）；`pair` 的 `{address}`：对方有屏幕（手机、车载）时系统弹框给出配对码，用户核对和对方设备上的一样才配上，回复等用户答完；键盘要在它上面输入配对码时，系统的界面盖在页面上显示这个码，在键盘上打了几位就标出几位，配对结束时自己关上，用户按返回就取消配对，`pair` 回 `cancelled`；对方要手机这边输入 PIN 或 passkey（2.1 以前的设备）时系统的认证码界面让用户输入，按返回或没输就拒绝（这两样 2026-11-28，**未上真机**）；耳机这类没有屏幕的设备直接配上（Just Works）；`forget` 取消配对（连同读通讯录的许可）。改动（`wifi.set`、`connect`、`forget`，`bt.set`、`pair`、`forget`）按发来的先后一个个做：先开蓝牙再搜索，搜索一定在开了以后；`wifi.state`、`bt.state` 立刻回答当时的状态。开发机上是模拟的设备 | `system` |
| `bt.send` | `{address}`：把一个文件经蓝牙（OBEX Object Push）发给已配对的设备。系统列出「文件」里的文件，用户选一个，调用的应用看不到它；回复 `{sent}`（文件名）等对方接收完；对方拒收回 `“…” declined the file`，用户不选回 `cancelled`。对方要认证码（OBEX 认证）时系统弹出认证码界面：码不对回 `“…” did not take the code`，按 Esc 回 `cancelled`，60 秒没输回 `No code typed in time: “…” was not sent`，输码时对方断开，界面马上收起，回 `Sending failed: …`（[36](36-device-switch.md) §8.1）。开发机上是模拟的设备 | `system` |
| `vpn.list` / `vpn.import` / `vpn.connect` / `vpn.disconnect` / `vpn.delete` / `vpn.keygen` / `vpn.set` | VPN（WireGuard）：`list` 回 `{backend, profiles, pending_key, always_on?, kill_switch?, kill_switch_off?, blocking?, apps?, app_list}`，`backend` 是 `networkd`（设备上经 systemd-networkd）、`sim`（开发机上模拟）或空（这台手机没有 VPN），每个配置有 `{id, name, state, error, address, dns, endpoint, peers, full_tunnel, allowed_ips, public_key}`，`state` 是 `connecting` / `connected` / `disconnecting` 或空，连着时另有 `since`、`handshake`（最近一次握手，Unix 秒，0 是还没握手）、`rx_bytes`、`tx_bytes`；`pending_key` 是 `keygen` 生成、还没被配置用掉的密钥对的公钥。`import` 不带参数：系统列出「文件」里的 `.conf`，用户选一个，系统按 wg-quick 的格式严格检查（密钥是 32 字节的 base64，地址和 AllowedIPs 是 CIDR，Endpoint 是「主机:端口」，`PostUp` 之类的脚本和 `Table`、`FwMark` 不支持，不认识的键一律拒绝），错误带行号；文件名（去掉 `.conf`）是配置的名字，同名的替换（没有私钥时沿用原来的密钥对）；文件没有 `PrivateKey` 时用 `keygen` 的密钥对，没有就回 `the configuration has no PrivateKey and the phone has no key pair waiting`；回复是这个配置。`connect` / `disconnect` / `delete` 的 `{id}`，回复 `list` 的样子：同时只连一个，连另一个会替换它；删除连着的先断开。`keygen` 回 `{public_key}`。`always_on` 是始终开启的配置（Shell 启动时、隧道断了、连接失败、底下换了网络时自己重连），`kill_switch` 是屏蔽未使用 VPN 的连接，`kill_switch_off` 说这台手机为什么屏蔽不了（没有按应用的防火墙：内核没有 nftables，[24](24-sku-framework.md) §8.10.3），这时 `kill_switch` 只是存着的选择、不生效，`blocking` 是屏蔽正挡着（始终开启的配置没连上），`apps` 是哪些应用走隧道：空（全部应用和系统）、`only`（只有选中的）、`except`（除选中的外的全部），`app_list` 是用网络的应用 `{id, name, chosen?}`。`set` 的 `{id, always_on}`（`true` 把这个配置设为始终开启并连上，`false` 关掉始终开启，屏蔽随之关掉）、`{kill_switch}`（要先有始终开启的配置；有 `kill_switch_off` 时打开会以它的原因被拒，关掉照常）、`{apps}` 或 `{app, chosen}`（把一个用网络的应用选进或拿出），回复 `list` 的样子；有始终开启的配置时 `connect` 别的配置被拒，`disconnect` 或 `delete` 它会关掉始终开启。私钥和预共享密钥只在系统里（Shell 的状态文件，0600），应用只拿得到公钥（[11](11-platform-architecture.md) §16） | `system` |
| `radio.state` / `radio.set` | 飞行模式、移动数据、数据漫游和国内漫游：`{airplane, mobile_data, cellular, data, data_roaming, national_roaming, roaming, apn, address, limit_held?, ims}`，`cellular` 是基带的射频 `on` / `off`、`data` 是移动数据链路 `connected` / `idle` / `roaming`（漫游中、漫游开关不让连）/ `off`（没有 telephonyd 时都是空），`data_roaming` 是数据漫游开关（管国际漫游，默认关），`national_roaming` 是国内漫游开关（管 SIM 卡本国别家的网络，默认开），`roaming` 是正在漫游时的 `national` / `international`，`apn` 是数据连接用的接入点，`address` 是连着时移动网卡的地址（IPv4，没有就 IPv6），`ims` 是基带的 IMS（VoLTE）注册状态 `registered` / `registering` / `not-registered` / `limited-registered` / `unknown`（读不到、不在 4G 或 5G 上注册时是 `unknown`，没有 telephonyd 时没有这一项，[04](04-ui-language-telephonyd.md)）；`set` 的 `{airplane?, mobile_data?, data_roaming?, national_roaming?}`。飞行模式关掉射频（telephonyd）、Wi-Fi 和蓝牙，记住用户原来的开关，结束时恢复；飞行模式下用户可以再打开 Wi-Fi、蓝牙，下次飞行模式就留着它们；拨紧急号码时基带自己打开射频，系统随之退出飞行模式；紧急呼叫中不能打开飞行模式。飞行模式被拒时错误是用户语言写的原因（紧急呼叫中；电话服务没有回应，飞行模式没有改变），设置和电源菜单照原样显示，telephonyd 的原话记进日志（2026-12-16 起；以前是 telephonyd 或套接字的英文原话，`TestAirplaneRefusalInTheUsersWords`，旧代码上失败）。移动数据关掉时 telephonyd 断开数据连接，防火墙挡住它报的移动网卡；漫游开关不让连时也不连、防火墙同样挡住，系统以「设置」的名义通知用户。流量套餐的硬上限（`settings.set` 的 `data_limit_off`）用满时同样挡住移动数据，但不动开关：`limit_held` 为真、`mobile_data` 为假；这时 `set` 的 `mobile_data: true` 就是用户确认超出上限（设置应用先问），到这个周期结束或调高套餐前不再挡，新周期开始时移动数据自己回来。这些开关都重启后保持 | `system` |
| `apn.list` / `apn.set` | SIM 卡的接入点（APN）：`list` 答 `{mcc, mnc, spn, carrier, apns, selected, edited}`，SIM 卡的网络不明时 `mcc` 为空、没有接入点，`carrier` 为空表示系统里没有这个运营商的接入点（数据连接用网络默认的）；每个接入点 `{id, name, apn, types, ip_type, auth, user, password_set, mmsc, mms_proxy, mms_port, edited}`，`types` 有 `default`（上网）、`mms`、`ims`、`ia`、`supl`、`xcap`、`emergency`，`ip_type` 为 `ipv4` / `ipv6` / `ipv4v6`，`auth` 为 `none` / `pap` / `chap` / `pap-chap`；密码不出系统，`password_set` 只说有没有；`selected` 是数据连接用的上网接入点，`edited` 说列表是用户改过的。`set` 的 `{op, apn?, id?}`：`save`（`apn`，带 `id` 改那一条，不带就新加；不给 `password` 就保留原来的）、`delete`、`select`（只能选带 `default` 的）、`reset`（回到运营商的），答同样的列表；接入点换了，数据连接跟着重连。拒绝时错误以 `ErrAPN*` 之一结尾（SIM 卡的网络还不知道、一张卡至多 32 个、没有这个 `id`、不是上网接入点、名称、APN、用户名、密码、MMSC、彩信代理各自的限制、有控制字符），设置用用户的语言说出来；没有 telephonyd 时 Shell 自己拒绝，错误是 `ErrNoService` 用用户的语言说的（「无服务」，不以英文结尾），设置照原话显示 | `system` |
| `callwaiting.get` / `callwaiting.set` | 网络的呼叫等待业务（记在网络那里、跟着 SIM 卡，[04](04-ui-language-telephonyd.md)「呼叫等待」），给设置用：`get` 问网络开着没有，`set` 的 `{on}` 让网络开或关，都等网络答复了才回 `{on}`（网络那里是什么样，最多等两分钟）；开着时通话中的来电作为第二路响，关着时对方听到忙音。拒绝时错误是用户的语言说的原因（没有 SIM 卡、SIM 卡锁着、飞行模式、不在网上、只能打紧急电话；网络拒绝或没答复时说没有更改、没有答复），设置照原话显示；没有 telephonyd 时是 `ErrNoService`。平台级别 2 | `system` |
| `account.state` / `account.add` / `account.sync` / `account.set` / `account.remove` | 通讯录的账号（CardDAV，[19](19-core-apps.md) §1.1），给设置用：`state` 回 `{accounts, default, kario_server}`，`kario_server` 是产品的 Kario 账号服务器（没有时为空），`default` 是新联系人存进的通讯录（`books` 的 `id`，空的是只在手机上），`accounts` 是每个账号 `{id, kind, server, user, device, books, state, waiting, error, last_sync, next_sync, contacts, remote, pending, failed, phase, done, total, mobile_data}`：`kind` 是 `kario` 或 `carddav`，`device` 是用验证码登录的 Kario 账号里服务器给这台手机建的密码在账号网页上的名字（输入密码登录的没有），`books` 是它的通讯录 `[{id, name, on, read_only, contacts, remote, pending}]`（能写的在前；`on` 是开着同步，`read_only` 的只从服务器同步下来、手机上什么都不写），`state` 是 `idle`（同步好了）、`syncing`（`phase` 是 `pull` 或 `push`，`done` / `total` 是进度）、`waiting`（`waiting` 是 `network` 或 `wifi`）、`failed`（`error` 说为什么，`next_sync` 是什么时候再试）或 `auth`（服务器不认密码，等用户）；`contacts` 是账号里的联系人数，`remote` 是其中从服务器来的，`pending` 是手机上还没传上去的改动，`failed` 是上次没写上的名片数；`calendar` 是这个账号上日历的同步 `{on, finding, name, state, error, last_sync, events, pending, waiting, full}`（`finding`：正在打开，在找日历；`state` 同账号的；`events` 是服务器上的日程数，`pending` 是手机上还没传上去的改动，`waiting` 是日历应用还没取走的服务器的改动，`full` 是因为日历满了）。`add` 的 `{kind, server?, user, password}`：系统把密码交给 keystored 封存、找到通讯录、服务器认了密码才留下账号（第一本能写的通讯录打开，别的关着；只有只读的时打开第一本只读的），回 `state` 的样子；同一个服务器的同一个用户已登录时拒绝。Kario 账号也能用验证码登录（[19](19-core-apps.md) §1.1「用验证码登录」）：`add` 的 `{kind: "kario", user, send_code: true}` 让账号服务器把验证码发到这个邮箱，回 `{to, expires_in}`（发到的地址、几秒内有效）；再 `{kind: "kario", user, code, agree?}`（不带 `password`）登录：服务器给这台手机建一个它自己的应用专用密码，系统封存、找到通讯录才留下账号，回 `state` 的样子，应用看不到这个密码；验证码不对时错误写着还能试几次，新邮箱没带 `agree`（用户同意账号的隐私条款）时错误以 `ui.ErrAccountConsent`（`a new Kario account needs your consent`）结尾，验证码还能用。`sync` 的 `{id}` 马上同步（不等退避，也试被拒过的密码）；`set` 的 `{id, mobile_data}`，或 `{id, calendar}`（`calendar` 为真时用账号的密码找到服务器上的日历（CalDAV），找到了才回答，找不到回为什么；为假时停止日历的同步，日程留在手机上；日历只和一个账号同步，另一个账号开着时拒绝），或 `{id, book, on, remove_contacts?}` 开关一本通讯录（关掉时 `remove_contacts` 为真就删掉从它来的联系人，否则联系人照原样留着），或 `{default}` 设新联系人存进的通讯录（只读的拒绝）；`remove` 的 `{id, remove_contacts?}` 退出这个账号，`remove_contacts` 为真时删掉从它来的联系人和日历里的日程（手机上新建的留着），服务器上什么都不删；用验证码登录的账号还请服务器吊销这台手机的密码，没吊销成（连不上）时回答里的 `unrevoked` 是它在账号网页上的名字。密码交出去以后谁也拿不回 | `system` |
| `calendar.pull` / `calendar.push` | 这个账号上日历的同步（[19](19-core-apps.md) §1.1），只给系统的日历应用（别的应用一律拒绝）：日程在应用和系统之间是 `{uid, ics?, gone?, copy?, first?, all?, seq?}`，一个日程连同它单独改过的那几次的 iCalendar，或者它的删除。`pull` 的 `{taken?, full?}` 回 `{account, items, more?, want_all?, schedule?, addresses?}`：服务器上等着应用取的改动，按顺序，每次至多 50 个、约 512 KB（`taken` 是上一次回答里取走了的 `seq`；`full` 是应用因为放不下停了：不再给，剩下的留在系统里），`copy` 标着「服务器也改了这个日程，手机的改动另存成的新日程」，`first` 标着第一次同步带来的（服务器上原有的，不用提示），`want_all` 是要应用把全部日程交出来，`schedule` 是账号的服务器会调度（RFC 6638：邀请、更新、取消和回复由服务器发，应用不再生成 iTIP 文件），`addresses` 是用户在那里的地址（`mailto:`）；没有账号在同步日历时 `account` 为 `""`。`push` 的 `{items, done?}` 把应用的改动交给系统（系统一直留着直到同步写到服务器，同一 UID 后来的改动顶掉前面的），`all` 标着 `want_all` 要的那次交出，`done` 是最后一批；回 `{account, pending}`，什么都没留下时 `account` 为 `""`。有改动在等或服务器调度与否变了时，系统用深链接 `calendar.sync:` 叫醒应用；同步日历的账号退出登录、关掉日历时也用它叫醒在运行的应用（应用启动时自己去取），应用取到没有账号，马上不再按那个账号调度；退出账号并删掉它的日程时先用 `calendar.undo:account:<账号>` 让它删掉从这个账号来的日程，应用这时就停下（正在取的那一页里从账号来的不存），删掉的写到磁盘后用 `calendar.undone` 说（见下一行） | — |
| `calendar.undone` | `{id}`：系统的日历应用说深链接 `calendar.undo:<id>`（撤销 `calendar.import:<文件 ID>` 那次导入，或 `account:<账号>` 退出账号时删日程，[19](19-core-apps.md) §1）要它删的已经写到磁盘（`storage.flush()` resolve 之后）。系统把这两种请求一直留着（`<状态目录>/shell/calundo.json`，重启后也在），应用每次启动时（hello 之后）再给一次，直到应用这样说：应用在内存里删完、后台的写还没完就被结束（内存不够、崩溃、断电），下次启动读回的旧文件里的日程照样删掉。从旧手机迁移的 `switch.undo` 等它说了才回答、设置才写「已撤销」，至多等 5 秒，没等到就回答并标上 `calendar_pending`（设置写「撤销还没完成」，日历说了以后变成「已撤销」）。只给系统的日历应用（别的应用一律拒绝），平台级别 2。开发机上 ✓（`shell` 的 `TestSwitchUndoCalendarOnDisk`：真的日历应用跑在 kario-jsrt 上，慢闪存 `jsrt/testdata/slowfs` 让写停住，撤销后马上 SIGKILL 再启动；`TestSwitchUndoWaitsForTheCalendar`、`TestCalendarSync`；`apps/calendar` 的 `kario test`），**未上真机** | — |
| `hotspot.state` / `hotspot.set` | 个人热点：`{backend, enabled, started, ssid, passphrase, clients, upstream?, security, hidden?, band, max_clients?, securities, can_hide?, bands, devices, usage, daily_limit?}`，`backend` 是 `iwd`、`sim`（开发机）或空（没有 Wi-Fi），`enabled` 是开关、`started` 是接入点已经起来，`passphrase` 是密码（设置里照手机的做法显示出来；第一次用时随机生成 12 位，网络名称默认是 `Kario-` 加 4 位十六进制数），`clients` 是连着的设备数，`devices` 是它们 `{mac, name?, address?, since}`（`name` 是设备申请地址时报的主机名，`since` 是连上的时间，Unix 秒），`usage` 是设备用的流量 `{session_down, session_up, today_down, today_up, limit_reached?}`（字节，按接入点网卡的计数器；关着时是上一次的；`limit_reached`：今天用满了每天的上限），`daily_limit` 是设备每天能用的流量（字节，0 不限）：用到 80% 时以「设置」的名义提醒一次，用满时关掉热点并发通知说明，当天再打开就不再关，`upstream` 是分享出去的网卡（默认路由的网卡，手机上是移动数据；没有时为空）；`security`（`wpa2`、`wpa2-wpa3`、`wpa3`）、`hidden`、`band`（`2.4`、`5`）、`max_clients`（0 是不限）是设置，`securities`、`can_hide`、`bands` 是这台手机的接入点做得到的（iwd 的：只有 `wpa2`，不能隐藏，`5` 要射频和所在国家允许）；`set` 的 `{enabled?, ssid?, passphrase?, security?, hidden?, band?, max_clients?, daily_limit?}`：名称 1–32 字节、不含 `/` 和控制字符，密码 8–63 个可打印 ASCII 字符，安全性、隐藏、频段只能取接入点做得到的，设备数上限 0–10，开着时改名称、密码、安全性、隐藏或频段会重启热点，改上限不重启、只管之后来的设备（超出的被请走）；回的是 `hotspot.state` 的结果。开着时 Wi-Fi 关着（只有一个射频），关掉后 Wi-Fi 回到打开热点前的样子；打开 Wi-Fi（`wifi.set`）会关掉热点；飞行模式下打不开，打开飞行模式会关掉它。Shell 让 iwd 把手机的 Wi-Fi 变成接入点（iwd 自己的 DHCP 服务器发地址，DNS 是手机在用的上游服务器），给这两块网卡打开 IPv4 转发，在防火墙里把热点的子网伪装（masquerade）成默认路由网卡的地址，只放回包进来（[17](17-app-sandbox.md) §1）；关掉时都撤掉。开关、名称、密码是 Shell 的设置，重启后保持；密码不写进日志。开发机上是模拟的热点，不分享网络；模拟器上 ✓，**未上真机** | `system` |
| `switch.state` / `switch.start` / `switch.stop` / `switch.undo` | 从旧手机迁移（kario-switch/1，[36](36-device-switch.md)），给设置用：`start` 的 `{kinds, hotspot?}` 是用户勾选的种类（`contacts`、`call_log`、`sms`、`calendar`、`photos`、`videos`，Kario 上没有去处的去掉），Wi-Fi 连着时在 Wi-Fi 的地址上听 TCP 47800，没连上或 `hotspot` 为真时打开个人热点、在热点的地址上听（`hotspot` 为真时还在 Wi-Fi 上等旧手机的会话先结束）；带 `bluetooth`（已配对设备的地址）时不开接收端，而是经蓝牙读那台旧手机的通讯录、通话记录和短信（PBAP、MAP，[36](36-device-switch.md) §8，种类里只取这三样）；四个都回 `{state, kinds?, code?, address?, network?, passphrase?, wifi?, bluetooth?, device?, progress?, error?, lost?, last?}`：`state` 是 `idle`、`starting`（热点正在打开，或正在连旧手机）、`waiting`（等旧手机；经蓝牙时是等旧手机的用户允许）或 `receiving`，`bluetooth` 是经蓝牙迁移时旧手机的名字，`code` 是二维码里的配对 URL（设置把它画在安全界面上），`network`、`passphrase` 是旧手机要连的热点，`wifi` 是 Wi-Fi 路上旧手机也要连的那个网络（两样只有一样），`progress` 是每类的 `{kind, expected, stored, skipped, failed, note?}`（经蓝牙时没全过来的那类有 `note`：`not_offered` 旧手机不经蓝牙提供、`refused` 旧手机上没有允许、`partial` 只过来一部分），`error` 是上次开始或撤销为什么不行，或者会话为什么自己停了：`lost` 是 `wifi`（Wi-Fi 断开、换了网络、地址变了）或 `hotspot`（热点被关掉），`last` 是上一次导入 `{at, ended, device, added, failed, undone, calendar_pending?}`（`ended` 是 `done`、`timeout`、`stopped`、`network`）；`stop` 结束会话（令牌作废，热点是它打开的就关掉）；`undo` 删掉上一次导入加的联系人、短信、通话记录和文件（按记下的 ID），并让日历删掉导入的日程：日历说已写到磁盘（`calendar.undone`）才回答，5 秒内没说就照样回答、`calendar_pending` 为真（日历下次启动时系统再让它删）。开发机上走模拟的热点和模拟的 Wi-Fi ✓，经蓝牙的走模拟的旧手机 ✓，QEMU 上热点、同一 Wi-Fi 和蓝牙三个用例 ✓（2026-11-27 夜间链 r86），**未上真机** | `system` |
| `backup.state` / `backup.start` / `backup.open` / `backup.restore` / `backup.stop` / `backup.delete` | 备份与恢复（kario-backup/1，[44](44-backup.md) §5.1），给设置用：`start` 的 `{passphrase}`（至少 8 个字）把整台手机备份进手机存储里的 `<状态目录>/backups/kario-<时间>.kbak`，放不下时不写，写完从存储读回来整个检查一遍，读不回来就删掉、算失败；`open` 的 `{file, passphrase}` 读头和清单、回答多一个 `info`（`{file, created, device?, system?, kinds, apps?, left_out?, need?}`，`need` 是恢复最多要的空闲字节，含系统自己留的空间；口令不对是错误）；`restore` 的 `{file, passphrase}` 恢复，已有的不重复加，应用数据换成备份里的；`stop` 停下在跑的那个；`delete` 的 `{file}` 删掉一个；同一时间只有一个备份或恢复，在事件循环之外跑，跑着时手机不睡；六个都回 `{state, file?, done?, total?, checking?, files?, free, error?, last?}`：`state` 是 `idle`、`writing` 或 `restoring`，`done`/`total` 是字节数（`checking` 时是读回来的字节和文件的大小），`files` 是留着的备份 `{name, size, at}`，`last` 是上一次 `{restore?, at, ended, file, size?, kinds?, apps?, apps_left?}`（`ended` 是 `done`、`stopped`、`failed`，`kinds` 里每类 `{kind, count?, bytes?, added?, skipped?, failed?}`）。`file` 只能是备份目录里的文件名；数据线上信任的电脑在「Backups」文件夹里拷走、拷进的也是这个目录（[44](44-backup.md) §4）。平台级别 2。开发机上单元测试和自测 ✓，**未上真机** | `system` |
| `settings.get` / `settings.set` | 系统设置（铃声、媒体、提示音音量，`speech_volume` 朗读音量（读屏和朗读的声音，低于 `ui.MinSpeechVolume`（0.2）的当 0.2，[20](20-audio.md) §11），自动键盘锁，`silent` 静音模式（手机的声音开关定着模式时回错误，[20](20-audio.md) §4.1），`ime_fuzzy` 模糊音，`large_text` 大字号（0 关、1 大、2 特大，`ui.LargeTextZooms` 里的序号；读回来的设置里「大」是 `large_text: true`，「特大」另加 `larger_text: true`），`developer_mode`（设了锁屏 PIN 码时，打开先要在系统的 PIN 码界面输它，输完才回答，[11](11-platform-architecture.md) §7），`device_unlocked` 解锁设备、`crash_send` 把一条崩溃记录发给开发者——这两项由系统弹框确认；`theme` 主题（值是 `themes` 里的序号），`wallpaper_clear` 恢复默认壁纸（1 待机、2 锁屏、3 都恢复）；`sim_pin_lock`（1 开、0 关）和 `sim_pin_change`：系统弹出自己的 PIN 码界面，PIN 码只交给 SIM 卡，设置应用拿不到，回复等用户在那个界面上办完；`language`、`region`、`time_zone`：`languages`、`regions`、`zones` 里从 1 起的序号，0 是自动；`auto_time`（1 网络时间，0 手动）、`time`（手动时间：时区里的日期和时间，按「这个钟面从 1970-01-01 00:00 起的秒数」给，应用不用知道时区）、`clock_24h`（1 是 24 小时制）；`refresh_rate`（屏幕刷新率：0 自动、1 标准 60 Hz、2 屏的最高一档，[08](08-display-adaptive-refresh.md) §5）；`usb_mode`（信任的电脑拿到什么：1 文件传输 MTP，0 网络共享，默认；从下一台电脑起生效，[27](27-usb-typec.md) §3.3）；`screen_off`（息屏时间，秒：`screen_off_choices` 里的一个，15 秒到 30 分钟；0 是默认的 30 秒，[28](28-battery.md) §4）；`stay_awake`、`usb_awake`、`no_deep_standby`（开发者选项「充电时屏幕常亮」「连着信任的电脑时不休眠」「不进深度待机」，1 开、0 关，默认关；只在开发者模式下设得上，关掉开发者模式时一起关掉，[28](28-battery.md) §4.1）；`app_standby_exempt`（按应用的「待机时不限制」，文字是应用 id：1 深度待机里照浅待机的规则，0 默认；`settings` 的 `standby_exempt` 列出豁免的应用；`standby_apps` 是设置 › 电池 › 待机的应用：有自己的连接、后台任务或始终允许位置的和豁免了的，每个带不限制时每天的电量估计 `mah_day`，[28](28-battery.md) §13.3）；`oem_unlock`（开发者选项「允许 OEM 解锁」：1 系统先弹自己的锁屏 PIN 码界面和确认，回复等用户办完，防盗锁开着时、未成年人模式下回错误；0 关掉；只有 `settings.get` 的 `developer` 里有 `oem_unlock` 的手机才有，[43](43-phone-partitions.md) §8.2、[31](31-lock-and-biometrics.md) §11.4）；`battery_saver`（省电模式，1 开、0 关）、`battery_saver_at`（没接电源时电量降到百分之几自己打开：`saver` 的 `at_choices` 里的一个，0 从不，默认 15，[28](28-battery.md) §11）；`auto_system_update`（1 系统更新自己在后台下载安装、装好后问要不要重启，0 由用户装；默认关，产品可在配置里打开，[25](25-system-update.md) §6）；辅助功能（[19](19-core-apps.md) §1.4）：`high_contrast_text`、`bold_text`、`color_inversion`、`screen_reader`、`screen_reader_on_demand`（按需朗读）、`sticky_keys`、`mono_audio`（1 开、0 关），`a11y_shortcut_asked`（辅助功能快捷方式第一次的问题答过了：1 是、0 否；设 `a11y_shortcut` 也算答过），`power_ends_call`（电源键结束通话，1 开、0 关，默认关；只有有自己电源键的板子在 `settings.get` 里有它，[19](19-core-apps.md) §5.6），`soft_keypad_t9`（屏幕键盘用九宫格：1 文字框、地址框也出九宫格，0 出全键盘，默认；只有用触摸屏打字的手机在 `settings.get` 里有它，[10](10-keyboard-interaction-model.md) §2.1），`color_correction`、`key_feedback`、`a11y_shortcut`（`ui.ColorCorrections`、`ui.KeyFeedbacks`、`ui.A11yShortcuts` 里的序号），`magnification`（2 或 3 倍），`key_repeat_delay`、`slow_keys`、`long_press`（毫秒，取 `ui.KeyRepeatDelays`、`ui.SlowKeyDelays`、`ui.LongPressDelays` 里的一个），`key_repeat_rate`（每秒几次，`ui.KeyRepeatRates` 里的一个，0 不重复），`audio_balance`（−1 只有左边到 1 只有右边，按 0.1 取整），`settings.get` 的 `settings.accessibility` 是现在的值；流量套餐（[19](19-core-apps.md) §1.3）：`data_limit`（每月流量，字节，0 不设）、`data_cycle_day`（每个周期从每月的第几天开始，1–31，当月没有这一天时用月末）、`data_warning`（提醒的流量，字节；0 改回按套餐的比例）、`data_warning_percent`（提醒设在套餐的百分之几，1–100，0 不提醒；没设过时是 80）、`data_limit_off`（1 用完套餐时挡住移动数据，0 只提醒）；后台数据和应用自己的上限（[19](19-core-apps.md) §1.3）：`data_saver`（1 打开流量节省：应用只在屏幕上时能用移动数据，不受限制的除外）、`app_background_data`（`text` 是应用 ID；0 关掉它的后台数据，1 打开，默认）、`app_data_unrestricted`（`text` 是应用 ID；1 不受流量节省限制）、`app_data_limit`（`text` 是应用 ID；它每个周期的移动数据，字节，0 不设：用到 80% 时提醒，用满后挡住它的移动数据，到周期结束或调高为止）——应用要有 `net` 权限；安全（[31](31-lock-and-biometrics.md) §6）：`lock_pin`（1 设置或修改，0 删除）、`fingerprint_auth`（管理指纹前先确认 PIN 码）、`fingerprint_enroll`（录入）——这三项弹系统自己的 PIN 码或录入界面，设置应用拿不到 PIN 码和指纹，回复等用户办完；`lock_grace`（息屏后多久锁定，秒）、`lock_show_content`、`fingerprint_unlock`、`fingerprint_pay`（开关）、`fingerprint_rename`（值是指纹 ID，`text` 是新名字）、`fingerprint_delete`（值是指纹 ID）；恢复出厂设置（[31](31-lock-and-biometrics.md) §11）：`factory_reset`（1 清除，2 清除并保留防盗锁）——系统先弹自己的 PIN 码界面（未成年人模式下是家长 PIN 码）和最后确认，用户停在那里时回复取消，否则手机重启；紧急警报（[32](32-messaging.md)）：`alert_extreme`、`alert_severe`、`alert_amber`、`alert_test`（1 显示、0 不显示；最高级别没有开关，总是显示）；`sms_app`（默认短信应用：`text` 是应用 ID，空是系统的短信；商店装的应用系统先问，回复等用户答完）；位置（§4.7）：`location`（1 开，默认；0 关，所有应用都拿不到位置）、`location_approximate`（`text` 是应用的授权键，即应用 ID 或「应用 ID/小程序」；1 只给大致位置，0 给精确位置）、`location_network`（1 开，默认；0 不再问网络定位服务，存在手机上的结果一起删掉；没有网络定位服务的手机回错误））、`location`（`on` 总开关，`receiver` 接收机：`sim` / `fifo` / `nmea` / `modemmanager`，空是没有；`on_now` 接收机开着，`error` 它上次的错误，`using` 正在用位置的应用，`recent` 最近 24 小时用过位置的应用 `{app, name, at, bg_at?, uses?, system?}`（毫秒，最近用的在前；`bg_at` 是 24 小时内最近一次在后台用；`uses` 是 24 小时内的每次使用 `{from, to, bg?}`，从第一次拿到定位到最后一次，相隔不到 2 分钟、前台后台一样的算一次，每个应用最多留 48 次；`system` 不是应用的：`family` 是家长远程管理问位置，`name` 是家长的账号），`approximate` 只给大致位置的应用，`network` 网络定位 `{provider, host?, on?, error?, requests?, cached?}`（`provider` 是 `http`、`fake` 或空），接收机经 ModemManager 时还有 `assistance` `{modem, supl?, agps?, injected?, held?, error?}`：上次打开时给了它什么辅助数据，板子有 `gnss-inject-position` 时还有 `seeded` `{at?, error?}`：上次把网络的位置交给调制解调器的时间（毫秒）和错误）、`data_usage`（流量，[19](19-core-apps.md) §1.3：`{source, start, end, mobile, wifi, roaming?, mobile_today, prev_mobile, lines, plan, held?, override?, apps, data_saver?}`；`source` 是计数从哪来：`apps`（防火墙按应用的计数器，加上网卡的计数器算系统的）、`links`（只有网卡的计数器：内核没有按应用的计数器）、`sim`（开发机，自己不计数）；`start`、`end` 是这个周期的第一天和下个周期的第一天；`mobile` 是本国网络上的移动数据（套餐算它），`roaming` 是在国外漫游的，另记；`lines` 是各应用 `{id, name?, mobile_rx, mobile_tx, wifi_rx, wifi_tx, roam_rx?, roam_tx?}`，另有 `hotspot`（热点上的设备）、`system`（系统和应用的计数器没看到的）、`removed`（已卸载的应用），按移动数据从多到少排；`plan` 是 `{limit?, cycle_day, warning?, warning_percent?, limit_off?}`；`held`：硬上限正挡着移动数据，`override`：用户确认过超出上限；`apps` 是有 `net` 权限的应用 `{id, name, background_off?, unrestricted?, wifi_only?, limit?, used, blocked?}`，按名字排：`used` 是它本周期国内外的移动数据（它的上限算这个），`blocked` 是它的移动数据现在为什么被挡（同 `net.state`）；`data_saver`：流量节省开着）、`alerts`（各级别的名字、开关和是否锁定）、`sound`（`mode`：现在的声音模式 `ring` / `vibrate` / `silent`；`switch`：由手机的声音开关定）、`roles`（`sms`：`app` 拿着角色的应用、`choices` 可选的应用 `{id, name, system}`）、`blocking`（拦截名单，同 `block.list`）、`usb`（`mode`：`mtp` 或 `network`；`sharing`：正和电脑共享）、`developer`（开发者选项：`stay_awake`、`usb_awake`、`no_deep_standby` 三个开关，`standby` 现在的待机阶段 `awake`、`light`、`deep`（[28](28-battery.md) §13.3），`stay_awake_holds`、`usb_awake_holds` 现在是不是保持着，`usb_awake_low` 电量低而放手了，`usb_awake_below` 是那个电量，百分之几；有 `frp` 分区的手机还有 `oem_unlock` `{allowed, error, theft, minor}`：`phone-oemunlock` 上次读回的允许与否、上次没写成时它的话、防盗锁开着、未成年人模式）、`saver`（省电模式：`{on, in_force, at, at_choices, off_at, timeout}`：开关、现在是不是起作用（接着电源时不起作用，电池在放电的除外，[28](28-battery.md) §11）、自己打开的电量和可选值、充电到百分之几自己关、起作用时最多几秒息屏）、`display`（刷新率：`{up, panel, rates, hz, reason, refresh_rate}`：phone-displayd 在不在、面板、它有的刷新率、现在的刷新率和原因、设置的序号）、`security`（是否设了 PIN 码、宽限时间和选项、传感器、指纹的 ID 和名字、开关、指纹暂时不能用的原因）、`reset`（`supported` 这台设备能不能在这里恢复出厂设置、`minor`、`pin`，防盗锁开着时 `theft` 是 `{email}`）、「关于本机」的信息、最近 10 条应用崩溃记录、`themes` 和 `theme_index`、`sim`（`state`、`pin_lock`）、`languages`（四种语言，名字用它自己的文字写）、`language` 和 `language_auto`（生效的和自动会选的）、`regions`（按当前语言排序的地区名）、`region` 和 `region_auto`（`code`、`from`：`sim` / `sku` / `default`）、`zones`（每个时区的城市名和现在的 UTC 偏移）、`region_zones`、`time_zone` 和 `time_zone_auto`（`id`、`city`、`from`：`user` / `network` / `region`）、`clock`（当前日期时间的文字、能不能手动设时间、NTP 用的是什么）、`storage`（数据分区可用的 `free`、共 `total` 字节，空间不足的级别 `level`，上次意外关机后的检查 `data_check`；数过以后还有 `use`：每类的 `kind`（`apps`、`media`、`files`、`messages`、`system`）、按用户语言的 `name` 和 `bytes`，多的在前，和数的时间 `use_at`，[19](19-core-apps.md)）、`battery_today`（今天从零点到 `until` 每种状态的分钟数 `minutes`（`screen`、`awake`、`asleep`、`charging`）和今天插拔充电器的 `charger`（`at`、`in`、`pct`，不知道电量时 `pct` 是 -1）；只在有电量日志的手机上、今天数过时才有，[28](28-battery.md) §4.2）；`set` 的参数是 `{key, value, text?}`；`set` 的 `storage_count` 不改什么，让系统数一遍数据分区上各类占多少（一分钟内数过的不重数），数好才回答，回答里的 `storage` 带着 `use` | `system` |
| `system.update` | 系统更新（A/B 系统槽）：参数 `{action}`，`status` 返回当前版本、正在运行和下次启动的系统槽、安装状态，装的时候还有 `progress`（`percent` 是 RAUC 的百分比；增量包有 `done`、`total`、`resumed`：应用器做到第几步、共几步、从第几步接着装的）和等着重试时的 `retry`（`attempt`、`of`、`at`），自动装好的有 `automatic`，选了今晚重启的有 `tonight`，自动更新装到一半因条件没了停下、等着接着装的有 `paused`（为什么等着，给用户看的话，[25](25-system-update.md) §6；用户暂停的还有 `paused_by_user`，不会自己接着装；重启以后两项都还在，§10），这次启动看到上次更新的新系统被标记为好时有 `updated`（`version`、`notes`，[25](25-system-update.md) §10）；`check` 读更新服务器的 `latest.json`（分批推送：`rollout` 是已推给的设备比例（%），`paused` 暂停推送；每台设备按自己的随机分桶决定，分桶不上传），没轮到时 `held` 写明原因，推送没暂停、不到 100% 时 `rollout` 给版本 `version`、已推给的比例 `share` 和这台手机轮到的那一档 `turn`（分桶按百分之一取整加 1，分桶本身不给，[25](25-system-update.md) §10），`available` 带 `restricted` 的是受限的包（凭设备认证换的令牌下载，服务器不给就装不了，[25](25-system-update.md) §9），它的 `notes` 是按用户的语言挑好的更新说明；`install` 把更新包流式写进没在运行的那个槽（签名不可信、不是给这台设备的都拒装；只下载两个槽里都没有的数据块；电量不到 20% 又没在充电、槽的状态所在的文件系统不到 4 MiB 可用时不装并说明怎么办），下载断了过 30 秒、2 分钟、8 分钟再试（增量包接着装，[25](25-system-update.md) §5.6），装完或三次都不行才回复；`pause` 停下正在装的（增量包停在检查点，整包断它经 Shell 的下载），等着的 `install` 这时得到回复，再 `install` 就接着装，[25](25-system-update.md) §10；`tonight` 今晚安装可安装的版本（夜里 2:00–5:00 在充电、息屏、其他条件也满足时装，装好就在夜里重启；已经装好的就是今晚重启），选择记在状态目录里，这时 `status` 里有 `install_tonight`、`night_note`（几点到几点、什么条件，给用户看的话）和 `night_skipped`（上一夜为什么没装），`cancel_tonight` 取消，[25](25-system-update.md) §10；`reboot` 重启进新系统，systemd 接下重启以后回答状态，系统拒绝重启时回答给用户看的原因（更新仍然装着，`state` 还是 `installed`，[25](25-system-update.md) §6） | `system` |
| `system.licenses` | 系统带的开源软件的许可（级别 2，仅系统应用，设置的「开源许可」用它）：读镜像里的 `/usr/share/phone/licenses.zip`（开发机上是安装目录的 `share/phone/licenses.zip`，[24](24-sku-framework.md) §8.5）。不带参数返回 `entries`：一个配方的版本、许可和文本都一样的包合成一项（`name` 是配方，`packages` 是包名，内核的一千多个模块是一项），每项的 `files` 是它的文本（`name` 是源码里的路径或许可的名字，`size`，`notice` 标出 NOTICE 文件）；许可不许转给别人的项 `withheld`、没有 `files`。参数 `{package}` 返回这个包那一项和它的文本（`texts`，和 `files` 一一对应）。没有这个文件的系统回答「这个系统没有带开源许可清单」，没有这个包回答「没有这个软件包」 | 单元测试和开发机自测 ✓（2026-12-19） |
| `settings.apps` / `settings.app.set` | 各应用在清单里声明的设置和当前值；改其中一项（`{app, key, value}`，类型和选项由系统核对），应用随即收到 `settings` 事件 | `system` |
| `pkg.install` | `{file, sha256?, auto?}`：调用方数据目录里的 `.phoneapp` 包，或从已装版本起的增量包（系统用已安装的文件补齐）。系统验签、检查清单（给了 `sha256` 还核对整包摘要），再弹框列出开发者和权限，用户确认后安装或更新（§12）。`auto: true` 是商店在后台装的更新：不改变用户同意过的东西（已安装、同一开发者、版本更高、不多要权限、不新带原生模块、应用不在前台、没在后台工作、来电也没在响，§3）时不弹框就装，否则回 `the update needs the user` | `install` |
| `pkg.revocations` | `{data}`：商店签名的下架清单（JSON）。系统按信任的商店根验签，比已有的旧就忽略；清单上的已安装应用不再能启动，正在运行的结束。商店撤回的下架不在 `revoked` 里、在 `restored` 里（另有签名，验不过整份不收），这个应用又能启动（[07](07-ecosystem-and-store.md) §4.1） | `install` |
| `pkg.catalog` | `{data}`：商店签名的目录（JSON）→ `{store, issued, apps}`。系统按信任的商店根验签，签发超过 7 天、或比上次从同一商店收到的旧就拒绝；`apps` 是目录里的应用列表，分批发布中的应用按这台设备在不在这一批换成它该拿的版本（[07](07-ecosystem-and-store.md) §4.1） | `install` |
| `pkg.uninstall` / `pkg.list` | `{id}` / —：卸载（系统确认，数据一起删除）；列出已安装的包 | `install` |

### 4.6 照片与视频

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `media.list` | `{kind: "image"}` / `{kind: "video"}` | 照片 / 视频（视频带 `len_ms`、`mime`：`video/webm`） | `photos`（运行时） |
| `video.open` | `{media, at_ms?}`，或 `{size, ranges, at_ms?}` 加一个文件 | 系统解码播放一段视频（WebM：VP8 / VP9 视频，Opus / Vorbis 声音），返回 `{player, stream, state, pos_ms, duration_ms, w, h, sound}`：把 `stream` 写进 `media` 节点。声音走系统音频（类别 `media`，听从音频焦点），画面跟着声音走。应用拿不到文件和像素。第二种写法播放应用自己的、还在下载的视频（下文「应用自己的视频」） | 能看到这段视频（同照片）；自己的视频不要权限 |
| `video.control` | `{player, op, at_ms?, ranges?}` | `pause` / `resume` / `seek`（到 `at_ms`）/ `state` / `ranges`（自己的视频已到的字节范围）/ `close`，返回同上的状态（`state`：`playing` / `paused` / `buffering` / `ended` / `failed`）。流不在应用的前台界面上时系统自动暂停，回来时继续：这时 `state` 仍是 `playing`（位置不走），`paused` 只表示应用自己暂停了；控制按发出的顺序生效；最后一个写着它的界面关掉时系统关掉播放器 | — |
| `wallpaper.set` | `{media, target}` | 把一张照片设为待机（`idle`）、锁屏（`lock`）或两者（`both`）的壁纸；系统存一份副本，删掉照片壁纸还在。系统镜像外的应用先由系统问用户 | 能看到这张照片 |
| `camera.capture` | — | 系统取景框，用户按 OK 拍照；照片存进系统相册，返回这张照片的条目（`id` 形如 `media:p4`）。存储空间放不下一张照片时不打开取景框，直接失败，错误用用户的语言写明可用多少、大约要多少（[19](19-core-apps.md) §1.6） | `camera`（运行时） |
| `media.pick` | `{kind: "image", max_side?}` | 系统选择器，用户选中的那一张以**只读文件**随回复交给应用（§7），同时返回条目（含 `mime`：`image/png` 或 `image/jpeg`）。`max_side`（64–4096）要发送用的副本：系统把照片缩到长边至多这么多像素、存成 JPEG（质量 80）再交出，条目的 `w`、`h`、`size`、`mime` 是副本的，`original` 是原图的大小；原图已经是这么小的 JPEG 时交原图。聊天发图用 `ui.PhotoSendSide`（1280），像微信默认不发原图 | — |
| `media.save` | `{data?, src?, name?}` | 把一张图存进系统相册：`data` 是应用手里的 PNG / JPEG（base64，如下载来的图），`src` 是系统替它显示的图（`gen:` 图片）。系统先解码校验，再弹框写明来源和尺寸，用户同意才存；返回条目。应用之后看得到自己存的这一张，看不到相册里的其他照片。存储空间放不下时不弹框，直接失败，写明可用多少、大约要多少 | — |
| `image.put` | `{id, screen?, data?}`，图随请求以文件交出（`fds: 1`，§7），或者放在 `data` 里（base64） | 系统解码、留下应用自己的一张图（JPEG、PNG、WebP），`src` 写 `image:<id>` 的图片节点显示它；回 `{id, w, h, mime}`（图本身的大小）。`id` 是应用起的名字，再交一次同一个名字就换掉原来的图；有 `screen` 时那一页离开页面栈它就没了。见下面的「应用自己的图片」 | — |
| `image.drop` | `{id}` | 放掉这张图，回 `{dropped}`（有没有这张图） | — |
| `app.settings` | — | 读自己在清单里声明的设置的当前值（没改过的是默认值） | — |
| `widget.set` | `{text, arg}` | 设置待机界面上自己那一行；空字符串去掉。`arg`（最多 256 字节）是用户选中这一行按 OK 时的深链接，应用收到的 `start` / `open` 就带它。清单里要有 `"widget": true` | — |
| `media.delete` | `{id}` | 删除一张照片：系统先弹确认框，应用跳不过这一步 | `photos`（运行时） |

- 照片和视频属于系统，不属于拍它的应用。
- 应用能看到的只有：自己拍的、用户在选择器里交给它的；持有 `photos` 权限的，可以看全部。
- 图片节点写 `src: "media:<id>"`（联系人照片 `contact:<photo>`），由系统解码显示。

#### 应用自己的视频（边下边播）

应用从自己的服务器下载的视频，不用等下完、也不用存进相册，就能交给系统的播放器，像网页的 Media Source Extensions：

- `video.open` 不写 `media`，请求随带**一个文件**（消息的 `fds` 为 1，§7）：应用正在往里写的那个视频文件，只读或读写打开的普通文件。`size` 是整个视频的字节数（至多 `ui.VideoMaxSize`，4 GB），`ranges` 是已经到了的字节范围 `[[起, 止), …]`（至多 `ui.VideoMaxRanges` 段，64）。Go SDK 用 `app.CallWithFile`，C 的 `sdk/c` 用 `phoneui_call_fds`，TypeScript 用 `call("video.open", { size, ranges }, { files: [文件] })`（§9.2）。系统只在这些范围里读这个文件，不写它，也不碰应用数据目录里的路径。
- 以后每到一段，用 `video.control {player, op: "ranges", ranges}` 把**全部**已到的范围再说一遍（可以比上次少：应用从缓存里删掉的那段，播放器到了那里会再等）。
- 系统不替应用联网：媒体服务（phone-mediad）从不用应用的身份取任何东西。播放器读到还没到的字节就停下等：状态是 `buffering`（应用自己暂停着时仍是 `paused`），`need` 是它等的那个字节；那段到了就接着放。
- 变化经 `video` 事件告诉应用（值同 `video.control` 的结果，§5）：开始缓冲、又放起来、要的字节变了、放完、失败。应用的下载器按 `need` 先取那一段（Telegram 的做法：先取开头一小段，边放边往后取，拖动时从拖到的位置取）。
- 什么时候能开：已到的部分里要有容器的文件头。MP4 是 `ftyp`、`moov`（在媒体数据之前，即「faststart」）到 `mdat` 的头；WebM 是第一个 Cluster 之前的部分（EBML 头、SeekHead、Info、Tracks）。不够时打开失败，错误写明要前多少字节。打开以后第一批画面到了就开始放，不等别的部分。
- 拖动（`seek`）：系统按容器的索引算出这个位置从哪个字节读起。MP4 是这个位置之前最近的关键帧，声音再往前四分之一秒，另外还要读第一个关键帧（解码器靠它初始化），所以开头那段也得在；WebM 是 Cues 里这个位置之前最近的 Cluster。那一段没到时 `need` 就是那个字节，应用先取那里。WebM 的 Cues 一般在文件末尾：还没到时 `need` 先是 Cues 的位置，到了以后才是 Cluster 的。没有 Cues 的 WebM 拖动时从头读到那个位置。
- `moov` 在媒体数据后面的 MP4（没做 faststart）：没全到时打开失败，错误是「这个 MP4 的索引在视频后面，全部到了才能放」；全到以后照常能放。
- 全部到了以后的打开和拖动，播放器像相册里的视频一样直接读这个文件。
- 文件读不出应用说已经到了的字节（被关掉、被截短、读出错）：播放器失败（`failed`），`error` 写明在哪个字节，不会一直缓冲下去。
- 和相册里的视频一样，解码的只有 VP8 / VP9 画面和 Opus / Vorbis 声音（MP4 里通常的 H.264、AAC 要设备的硬件解码器，**未实现**），每个应用至多同时开 2 个播放器。
- TypeScript 应用交的是文件缓存的条目文件（`cache.get` 交出的 `KarioFile`，`ranges: [[0, size]]`）：条目 `put` 完才拿得到，所以只能交下完的整个视频；边下边交（应用一边往文件里写、播放器一边读）要一个应用自己能写的文件，TypeScript 里没有，**未实现**。
- 实现：phone-mediad 读文件头和索引（`programs/mediad/container.go`），文件没全到时经管道喂给 ffmpeg，在没到的字节前等（`appsrc.go`）；Shell 把应用的文件交给它（`shell/video.go`）。**未上真机**：主机上用替身解码器和 ffmpeg 7.0 测过（`programs/mediad/appsrc_test.go`；没有 ffmpeg 的机器跳过真解码的那个），手机上的 ffmpeg 8.0 没跑过。

**应用自己的图片**（`image.put`、`image.drop`，2026-12-04）：聊天应用收到的照片、商店的商品图不用先存进相册（`media.save` 要用户同意）才显示得出。应用把图的字节交给系统，系统解码、按应用起的名字留着，应用的页面写 `image:<名字>` 就显示它。

- **怎么交**：首选随请求交一个文件：`req` 带 `fds: 1`，消息的第一个字节带着这个描述符（`SCM_RIGHTS`，§7）。系统只收普通文件：memfd，或者应用自己打开的文件（TypeScript 应用的文件缓存的条目文件，在数据目录里也行），从开头读到结尾就关掉；管道、套接字、设备不收（读它们可能一直等下去）。系统从不按路径打开应用数据目录里的东西。Go SDK 的 `app.PutImage(id, 字节, screen, done)` 把字节放进一个封死的 memfd（`F_SEAL_WRITE`、`SHRINK`、`GROW`、`SEAL`，`sdk.MemFile`）交出；别的文件用 `app.GoFiles`。C 的 `sdk/c` 用 `phoneui_call_fds`。TypeScript（KarioUI）的 `putImage(id, 文件)` 交一个 `KarioFile`（比如 `cache.get` 交出的，至多 8 MB），kario-jsrt 和 Node 下都随请求交出（§7）；`putImage(id, 字节)` 和不会传文件的运行时（Python）把字节放在 `data` 里（base64）；一条消息至多 4 MB（§8.1），所以 `data` 至多约 3 MB 的图。文件和 `data` 只能有一样。
- **系统查什么**：至多 8 MB、每边至多 4096 像素（2026-12-17 以前和相册收照片一样，以后相册自己的照片可以更大，[19](19-core-apps.md) §2.1），PNG、JPEG，再加上 WebP（`golang.org/x/image/webp`，BSD-3-Clause；动图 WebP 不收）。先只读文件头查类型和尺寸，过了才解码；解码不在 Shell 的事件循环上，所有应用的图一张接一张地解（一张大图要几十 MB、几百毫秒）。拒绝时 `err` 写明原因（`picture too large: 9000000 bytes, 8 MB at most`、`picture too large: 5000×300 pixels, 4096 at most on a side`、`picture damaged: …`、`not a JPEG, PNG or WebP picture`、`the file is not a regular file …`、`no picture: …`、`both a file and data: send one`、名字不对）。
- **留下什么**：缩到 240 像素见方以内（`ui.ImageSide`，相册照片在帧里的大小，不放大）的像素；帧里按节点的大小再缩（照片的那套，`photoBox`），给渲染器的就是这些像素，渲染器把它放大到节点的位置。按每像素 7 字节算（3 字节像素、4 字节发给渲染器的 base64），一个应用至多 64 张（`ui.ImagesMax`）、合计 8 MB（`ui.ImageBytesMax`，和相册缩略图缓存一样大，[19](19-core-apps.md) §2.1；240 像素见方的图约 20 张，聊天里一屏的小图多得多）；超了的那张被拒绝（`too many pictures: 64 at most; …`、`the pictures would take … KB, 8192 KB at most; …`），先放掉不用的。同一个名字再交一次是换掉，不多占。
- **什么时候没**：`image.drop`；`put` 时带了 `screen`、那一页在栈上出现过又离开了（弹出、被替换、重置，用户按返回也算；交的时候那一页在栈上，解码完之前它已经走了，就回 `its page "…" has gone`，不留）；应用结束（退出、崩溃、被系统结束）。Shell 重启以后（`resync`）新的 Shell 不知道以前的图，应用要再交一次（Go SDK 不会自动重交，**未实现**），这期间显示内嵌小图。
- **只在自己的页面上**：`image:<名字>` 只按正在显示的应用自己交出的图来找；别的应用写同一个名字只会找到它自己的，看不到别人的。
- **内嵌小图**：图片节点（还有列表项、聊天气泡）的 `thumb`：`{hash, w, h}`，`hash` 是这张图的 [ThumbHash](https://evanw.github.io/thumbhash/)（base64，约 25 字节），`w`、`h` 是图的大小（只用宽高比，不写就用 hash 里粗略的比例）。图还没来的时候（还没交、还在解码、已经放掉），系统按最终的宽高比把小图模糊着画在图的位置上，和节点的文字同一帧出现，不多一次往返；图到了原地换上，版面不动。服务器（或者发图的手机，Go 的 `sdk.Thumb(img)`）做好它、随消息发来。为什么是 ThumbHash，不是 Telegram 那种去掉固定文件头的小 JPEG（`photoStrippedSize`，几百字节）：每次 `update` 应用都把整页发一遍、Shell 在事件循环上解析，渲染器每帧收整页，200 张图的聊天页里 25 字节和 600 字节差 100 KB；它带宽高比和透明度；格式是公开的、各种语言都有现成的库（服务器端做起来不受我们的 JPEG 表约束：去掉文件头的 JPEG 要求所有编码器用同一套量化表和霍夫曼表，换一个库就对不上）；解码就是几十项余弦求和，花的时间和内存是定的，不用在事件循环上解一个应用给的 JPEG。代价是细节少（大约 7×7 的亮度项），只够看出颜色和大块的形状，本来也是模糊着画的。系统的解码器（`media/thumbhash`）照参考算法逐步实现，和另一个实现（`go.n16f.net/thumbhash`）对过 400 张随机图，字节一样（单元测试里留了它算的几个 hash）。
- **SDK**：Go：`app.PutImage`、`app.DropImage`、`sdk.ImageSrc(id)`、`sdk.Thumb(img)`、`sdk.MemFile`、`app.GoFiles`。TypeScript（KarioUI）：`putImage(id, 字节或文件, {screen})`（字节放进 `data`，`KarioFile` 随请求交出；返回 `Promise<ImageInfo>`）、`dropImage(id)`、`imageSrc(id)`，`Image`、`Item` 的 `thumb`；不经 KarioUI 时是 `call("image.put", { id }, { files: [文件] })`（§9.2）。C：`phoneui_call_fds`。TypeScript 把字节放进 memfd 再交（kario-jsrt 建 memfd）**未实现**：字节的走 `data`，大的图先放进文件缓存再交它的文件。
- **怎么验证**：`shell` 的 `TestAppPictureFromMemfd`（memfd 交出的图在帧里和文本界面上显示；之前是内嵌小图，宽高比和图一样，和文字在同一帧）、`TestAppPictureRefused`（上面每一种拒绝；JPEG、PNG、两种 WebP、文件和 `data` 都收）、`TestAppPictureLimits`（张数和字节的上限，换名字、放掉以后腾出地方）、`TestAppPictureOwnAndGone`（别的应用看不到；放掉、页面离开、应用结束以后不再显示）、`TestAppPictureOverTheSocket`（真的套接字上 Go SDK 的 memfd；一个请求带两个文件时两个都不收，Shell 不留它们）、`TestTSAppPictureFromCache`（kario-jsrt 上的 TypeScript 应用把文件缓存里的图交给 `image.put`：帧里显示它；不是图的字节、两个文件照样拒绝；`video.open` 收到文件，走到文件之后的检查；Shell 不留描述符）、`TestAppPicturePainted`（phone-paint 的截图：先是模糊的小图，交了以后是图）；`media/thumbhash`、`sdk` 的 `TestPutImage`、`TestThumb`，`wire` 的 `TestLimitFiles`，`cmd/kario` 的 `TestKarioUIPictures`、`TestKarioUIPictureFile`，`jsrt` 的 `TestCacheSend`、`TestNodeCacheSend`（§7），phone-paint 的 `a_thumbnail_takes_its_pictures_place`；兼容测试应用的「应用自己的图片」一项（§11）。开发机上 ✓，**未上真机**（6T 上的解码时间和内存要量，[39](39-oneplus-6t.md) 的步骤）。

### 4.6.1 网页节点

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `web.control` | `{screen, node, op, text?, value?}` | 控制自己的 `web` 节点：`reload`、`back`、`forward`、`stop`，`zoom`（`value` 0.5–3），页内查找 `find`（`text`）、`find_next`、`find_prev`、`find_end`，`clear_data`（清掉本应用的网站数据：Cookie、缓存、本地存储），`sites`（系统界面列出存着数据的网站，用户选一个删掉；应用拿不到列表）。页面的状态经 `web` 事件来 | — |

页面里的下载完成后进系统的「文件」区（最大 16 MB），系统提示并以应用的名义发通知（用户关了应用的通知、或安装的应用没声明 `notifications` 时不发，下载失败改用提示说，§6），`<input type=file>` 由系统的文件选择器交出一个文件，`prompt` 显示成系统界面；应用清单里的 `content_blocking` 设置打开时，网页进程按系统的规则拦截网页从广告和跟踪域名加载的东西（脚本、图片、请求、ping、框架等，`share/phone/web/blocklist.json`），这些公司自己的网页上也拦；用户打开的网页本身不拦，所以名单上的公司自己的网站照样打开（[14](14-tui-route-and-app-framework.md) §5「内容拦截」）。参考：浏览器应用（`apps/browser`）。

### 4.7 位置与后台任务

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `location.get` | `{max_age_s?, timeout_s?, approximate?, state?}` | 一次定位：`{lat, lon, accuracy_m, at, source}`（WGS-84 度数；水平精度，米，约一个标准差；定位的时间，Unix 秒；`source` 是 `gnss` 卫星或 `network` 网络定位），接收机给得出时还有 `altitude_m`（海拔，米）、`speed_mps`（对地速度，米/秒）、`bearing`（航向，正北起顺时针的度数）、`satellites`（参与定位的卫星数）。`max_age_s` 秒内的上一次定位直接交回（默认只要当前的，2 秒内），否则打开接收机等下一次定位，最多 `timeout_s` 秒（默认 30，最多 120），等不到返回 `no location fix in time`（括号里是接收机的错误）。`approximate: true`：应用只要大致位置（下文），问用户时授权框也只给这一种。`state: true`：不定位、不问用户，只答调用者现在能不能拿到位置：`{state}`（`ui.LocationState`），`granted` 已允许（包括「仅这一次」还算数时），`denied` 用户拒绝过或清单没声明 `location`，`prompt` 再调会问用户；只看调用者自己的授权（网页看它的来源的，网页的 `navigator.permissions.query` 就是它；TypeScript 的返回类型仍写 `Location`，要当 `LocationState` 读；更早的系统不认 `state`，当普通的 `location.get` 处理，可能问用户、交回一次定位，看答复里有没有 `state`；2026-12-18）。只有坐标，地名请应用自己换算 | `location`（运行时） |
| `location.watch` | `{interval_s?, min_distance_m?, approximate?}` | 持续定位：发 `location` 事件（值同上），相隔至少 `interval_s` 秒（默认 1，1–3600），离上次发出的位置至少 `min_distance_m` 米才发；每个应用一个，再调用就替换。应用到后台时暂停（没人要了接收机就关；用户「始终允许」的应用不暂停，见下文），回到前台接着发，有当前的定位先发一次；应用退出、授权被收回时停止。大致位置的持续定位只在换了格子时发，同一个格子 10 分钟最多再发一次。回复 `{watching: true}` | `location`（运行时） |
| `location.stop` | — | 停止自己的持续定位，回复 `{watching: false}` | — |
| `location.background` | — | 请用户「始终允许」位置（下文的后台定位）：要在用户已允许「使用时」位置之后、由前台的应用自己问（没允许返回 `the location must be allowed while in use first`，在后台的应用和小程序返回 `location is for the foreground app only`，都不弹框）；系统另弹一个授权框，写着清单里 `location_background` 的理由，两个选择「始终允许」「仅在使用时允许」，默认后者，左右键切换。只问一次：允许了回复 `{background: true}`，选了「仅在使用时允许」返回 `permission denied by user`，以后再调用不再弹框、照这个答案回复（用户在设置里改了就按改的）；「位置」改回「下次询问」后可以再问 | `location_background`（运行时） |
| `job.schedule` | `{id, every_min, charging?, unmetered?, network?}` | 后台定时任务：每隔 `every_min` 分钟（至少 15）系统唤醒或在后台启动应用，发 `job` 事件。每次运行有个时间窗口：从到期起，到半个周期后（最多 30 分钟）截止。系统不会为了没到截止的任务唤醒手机：有任务到截止时，所有窗口已开的任务在同一次唤醒里一起跑；刚收到推送（射频醒着）时也顺带跑。`charging: true` 的任务只在接着电源、电池在充电时跑（接着电源电池却放电满 1 分钟的，比如电脑的 USB 口，不算充电，照安卓 JobScheduler 看电池是否真在充电的做法，[28](28-battery.md) §11），从不单独唤醒，插上电源后运行；它们可以做重活（商店的自动更新），每次有 1 分钟才被再冻结，一般的唤醒是 3 秒。`unmetered: true` 的任务只在不计费的 Wi-Fi 上跑（大的下载；移动数据和按流量计费的 Wi-Fi 上等着，[25](25-system-update.md) §6.1），商店的自动更新两样都要。系统看一次网络，结论最多用 30 秒；手机换了网络（连上、断开或换了 Wi-Fi 网络、飞行模式，或用户改了网络的计费选择）时马上重看，换网络之前开始、之后才看完的那一次不算数，再看一次（`TestLookDuringAMove`，在旧代码上失败：任务按手机离开的那个网络放行）。这样的任务跑着时（这次唤醒的时间里，系统每 2 秒看一次网络）手机离开了不计费的 Wi-Fi（换到移动数据、按流量计费的 Wi-Fi，或者没网了），系统照安卓 JobScheduler 的做法停掉它：应用收到 `job.stop` 事件（§5），应该停下下载、记好进度；5 秒后这次运行的唤醒结束（在后台的应用被冻结；在前台的、或者另有任务在跑的不冻结）。任务的周期和条件都不变，回到不计费的 Wi-Fi 后马上重跑（为它唤醒手机），不等下一个周期。`charging` 的任务跑着时拔掉电源也一样（系统每次例行检查时看电源，大约每秒一次），电源变得太弱（电池在上面放电满 1 分钟）也一样：应用收到 `job.stop`（原因 `unplugged`），5 秒后这次唤醒结束，手机再充上电时马上重跑。商店收到它（不管哪种原因）就断开后台正在下载的更新包，重跑时再下。`network: true` 的任务要有网络才跑：没网时等着，应用的移动数据在后台被挡住时（关了后台数据、开着流量节省、它自己的上限用完，[19](19-core-apps.md) §1.3）等 Wi-Fi（按流量计费的也行），照安卓 JobScheduler 对受限应用的做法；跑着时手机换到它不能用的网络，同样被停掉（`job.stop` 的 `reason` 是 `blocked` 或 `offline`）。和推送共用每小时的唤醒预算，超出预算的等应用回到前台再给。同一个 `id` 再登记就替换旧的；重启后仍然有效 | — |
| `net.state` | — | 手机现在的网络和应用的移动数据是不是被挡住（[19](19-core-apps.md) §1.3）：`{network, metered?, background_data, data_saver?, blocked?, limit?, used?, offline?}`；`network` 是 `wifi`、`mobile` 或 `none`，`metered` 是移动数据或按流量计费的 Wi-Fi，`background_data` 是它在后台能不能用移动数据（用户关了它的后台数据，或开着流量节省、它不在不受限制的应用里，就是假），`blocked` 是它的移动数据现在为什么被挡，不管手机在什么网络上：`wifi_only`（应用权限里只用 Wi-Fi）、`app_limit`（它自己本周期的上限用完了）、`background_data`（它不在屏幕上，后台数据关着）；在移动数据上 `blocked` 时它的连接马上失败（设备上防火墙给 EPERM；fetch 被拒）。`limit` 是它自己每个周期的上限（字节），`used` 是用了多少（国内外的移动数据）。`offline` 为真：应用现在没有能用的网络，手机没联网（`none`：没有 Wi-Fi 也没有移动数据连接、飞行模式），或者在移动数据上而 `blocked`；`none` 只在 Shell 的无线电真的承载应用流量的手机上算，开发机（`kario run`）和 QEMU 的无线电是模拟的、应用用的是机器自己的网络，不算；手机上还要内核没有让它有路可走的缺省路由（走别的网卡的，或者应用移动数据没被挡时走基带网卡的，§9.4 的「网络不在」）；这时它的 fetch 马上失败（§9.4）。`moved` 只在事件里：这个事件是因为手机换了网络（换了 Wi-Fi 网络或地址、Wi-Fi 和移动数据之间换、移动数据换了地址、断了）才来的，它还在连接的请求随之失败（§9.4）。挡不挡、`offline` 一变，或者手机换了网络，在运行、没被冻结的应用收到 `net.state` 事件（§5）。开发机上没有防火墙，挡不挡只是 Shell 的策略，应用的连接照样能通；内核没有按应用防火墙的手机也是这样 | `net` |
| `job.cancel` | `{id}` | 取消自己的任务 | — |
| `net.keepalive` | `{host, port, every_s}` / `{close: true}` | 应用自己的一条长连接（[21](21-push.md) §8；平台级别 2）：系统以应用的身份连上服务器（TCP，10 秒内连不上报错），把套接字随回复交给应用（§7），回 `{every_s, push_s, addr}`（`push_s` 是推送连接现在的心跳间隔，还不知道时为 0）。应用冻结时连接还在：来了数据系统解冻它 3 秒，发 `keepalive` 事件（`data`）；心跳**不要**用自己的计时器发，等 `keepalive` 事件（`beat`）再发：系统按 `every_s`（60–3600 秒）把它排进本来就有的唤醒，到期了还没有才单独为它醒，每小时至多 6 次。每个应用一条，再调用就换掉旧的；`close: true` 关掉；应用结束时关掉。Shell 重启后接着管；接不过来时发 `keepalive` 事件（`lost`），应用再调用一次。TypeScript 应用不直接调它（运行时拒绝）：它开一个保活的 WebSocket（§9.4 的 `keepalive` 选项，[21](21-push.md) §8.3），运行时替它调用、在交来的套接字上说 TLS 和 WebSocket。参考 `examples/keepalive`、`examples/keepalive-ts` | `net`、`keepalive` |

位置默认只给前台应用：后台应用的请求返回 `location is for the foreground app only`，在系统问用户要授权之前就拒绝（不会在别的应用上面弹出位置授权框），正在等定位的 `location.get` 在应用离开前台时也这样结束。系统设置里的位置总开关（`location`，§4.5）关着时，两项请求都返回 `location is off in Settings`，接收机立即关掉；关掉的那一刻正在持续定位的应用收到 `location.off` 事件，持续定位留着但不再发，打开后接着发。既没有定位接收机、也没有（或关掉了）网络定位的手机返回 `this phone has no location receiver`。有应用在持续定位、有 `location.get` 在等定位、或 3 秒内交出过定位时，状态栏显示位置图标；最近 24 小时谁用过位置（哪些是在后台用的）记在「设置 › 隐私与安全 › 位置」里。

**精确和大致位置**（Android 12）：第一次要位置时，系统的授权框给三个选择：「精确」「大致」「拒绝」（默认精确，左右键切换），选的精度按应用记住；请求带 `approximate: true` 时授权框只给「大致」和「拒绝」。只给大致位置的应用（用户选的，或请求自己只要大致）拿到的是约 2 公里见方的格子的中心（Android 的 LocationFudger 用 2000 米）：格子的位置每台设备随机错开，同一个地方总落在同一个格子，所以反复定位求平均也只能得到格子；在格子边上，定位的抖动不会让它在两个格子之间来回跳（离开上一个格子不到 0.15 个格子时仍给上一个格子），否则来回跳的位置会暴露格子的边、也就暴露了人在哪；`approximate: true`，`accuracy_m` 至少 2000，没有海拔、速度、航向和卫星数。用户之后可以在「设置 › 隐私与安全 › 位置」或「设置 › 隐私与安全 › 应用权限」（`p` 键）里改精度。

**后台定位**（Android 10/11，iOS 的「始终」）：应用在清单里声明 `location_background`（运行时权限，要写 `purposes`，没写的安装器和商店都拒收；还要同时声明 `location`，只声明它的也拒收；`location.background` 是平台级别 2 的能力，§2.2）。第一个授权框从不问它，只问「使用时」的位置；「始终允许」是单独的第二步（Android 11 起不能和位置一起问）：应用之后调 `location.background`，系统另弹一个框问（上表；和其他授权框一样只认它出现以后按的键，头 500 毫秒只收方向键和返回，[11](11-platform-architecture.md) §16.1），或者用户在「设置 › 隐私与安全 › 位置」（`b` 键）或「设置 › 隐私与安全 › 应用权限」（「后台使用位置」那一行）里改成「始终允许」。给了之后，应用不在前台、但没被冻结时（后台任务的唤醒窗口里、冻结前的宽限期里）也能拿到位置，持续定位也不暂停；没给时这样的请求照旧被拒（不弹框）。声明了 `location` 后台模式的应用在「始终允许」且正在持续定位时不被冻结（iOS 的 location 后台模式）。小程序没有后台定位。

在后台用位置时用户看得见：有应用在后台持续定位、在后台等定位、或 3 秒内在后台拿到过定位时，状态栏中间写着「● <应用> · 后台定位」（几个应用时写个数；`mid_kind` 是 `location`，[23](23-renderer-protocol.md) §4），右上角的位置图标照常亮。后台持续定位期间，系统以「设置」的名义挂一条通知「「<应用>」正在后台使用你的位置」（安卓前台服务的通知；不弹横幅、不响、不算未读），应用回到前台、被冻结、停了持续定位或授权被收回时撤掉，再到后台持续定位时再挂；用户在通知中心清掉的，到下一次后台持续定位前不再出现。通知的「停止」（`s` 键）让这个应用在下次回到前台之前拿不到后台位置：持续定位留着但不发，在后台等着的 `location.get` 返回 `location is for the foreground app only`，后台的请求照样被拒，`location` 后台模式也不再让它免于冻结（于是也不再像前台服务那样在关了后台数据时用移动数据，[19](19-core-apps.md) §1.3）；应用收到 `location.stopped` 事件（§5）。回到前台，或用户在设置里再给一次「始终允许」，就恢复；这个「停止」只记在内存里，Shell 重启后不再算。点开通知是「设置 › 隐私与安全 › 位置」，「正在使用」下面这个应用标着「正在后台使用」（`settings.get` 的 `location.using_background`）。每次在后台用位置都记进最近访问（`bg_at`）；系统每小时看一次，在后台用过位置的应用以「设置」的名义发通知提醒（「有应用在后台使用了你的位置」），同一个应用一周最多提醒一次、且只在上次提醒后又用过时提醒；点开通知就是「设置 › 隐私与安全 › 位置」。90 天没打开的应用，这项授权和其他运行时授权一起被收回。

省电模式起作用时（[28](28-battery.md) §11），「始终允许」的应用在后台也拿不到位置：请求返回 `location is for the foreground app only while battery saver is on`（没有「始终允许」的照旧返回 `location is for the foreground app only`），持续定位留着但不发，`location` 后台模式不再让它免于冻结；省电模式结束（关掉或接上电源）时，因此被冻结的应用被叫醒，持续定位接着发。前台应用和家长远程管理问位置不受影响。深度待机里（灭屏 30 分钟以上静止，没有加速度计的手机 60 分钟，[28](28-battery.md) §13.3；2026-12-08 起）也一样，请求返回 `location is for the foreground app only in deep standby`（省电模式同时起作用时返回省电模式的那一句）；亮屏、动了、接上电源，深度待机就结束，因此被冻结的应用被叫醒。

接收机按硬件 SKU 选（[24](24-sku-framework.md) §2 的 `gnss`）：开发机上是模拟接收机，它输出真的 NMEA 0183 语句，走和真机一样的解析器（`location/`）；QEMU 读 Shell 运行目录里的命名管道，自测往里写 NMEA 语句；真机读内核 GNSS 子系统的 `/dev/gnssN` 或串口，或经 ModemManager 的 Location 接口读调制解调器的 GPS（一加 6T 上 2026-11-29 开过、关过，22 秒里没有定位，定位本身**未验证**）；ModemManager 的 GPS 打开 30 秒还没有一句 NMEA（在找卫星的接收机每秒都发字段空着的语句）算接收机出错，错误里问引擎是不是锁着（骁龙 845 的基带开机时 GNSS 引擎锁着，[47](47-6t-checklist-part1.md) §14.30）。接收机只在有人要定位时打开，最后一个请求结束 5 秒后关掉；接收机出错时（设备不在、ModemManager 没有调制解调器）隔 5 秒到 1 分钟再试。

**辅助定位（A-GNSS）**：接收机是 ModemManager 的调制解调器时，每次打开前先给它辅助数据（`location.ModemManager`）：调制解调器支持 A-GPS（`Capabilities` 里有 `AGPS_MSB` 或 `AGPS_MSA`）且产品配置了 SUPL 服务器时，`SetSuplServer` 设好服务器（已是这个就不设），和 GPS 一起打开 A-GPS（优先 MSB）；`Setup` 不接受 A-GPS 时退回只开 GPS。调制解调器支持预测星历注入（`SupportedAssistanceData` 里有 XTRA）时，从它的 `AssistanceDataServers` 下载数据（只认 http/https，最大 1 MB），存在状态目录（`shell/gnss/`，0600），一天更新一次，下载不到时一周内的旧数据照样用，失败后一小时内不再试；`InjectAssistanceData` 注入，同一份数据一天内不重复注入。哪一步失败都不影响接收机照常开。用完把调制解调器的定位源恢复原样。上次给了什么在 `settings.get` 的 `location.assistance` 里，设置页显示。网络定位给出 ±1000 米以内的位置、接收机还没定位时，Shell 跑板子的 `/usr/lib/phone/gnss-inject-position <纬度> <经度> <精度米>`（BSP 给的，[24](24-sku-framework.md) §8.8；没有这个程序就不做），把位置交给调制解调器，让冷启动的引擎少搜些卫星，10 分钟最多一次，结果在 `location.seeded`。产品配置层（`profile.d`，[14](14-tui-route-and-app-framework.md) §2.1）的 `location`：`supl_server`（`host:port`，空是不用 SUPL）、`no_assistance_data`（true：不下载预测星历）。用模拟的 ModemManager 测过调用顺序和参数；一加 6T 上 2026-11-29 走过一次：没配 SUPL 服务器，从调制解调器给的 XTRA 服务器下载时手机的钟还停在 2026-03-13，TLS 证书核对不过，接收机照常打开；真的 SUPL 服务器和 XTRA 服务器**未验证**。

**网络定位**：接收机没有定位（开始要位置 5 秒后还没有，或者丢了）时，按附近的 Wi-Fi 接入点和所在的基站问网络定位服务，最多每 30 秒一次；卫星一有定位就不再问。只在总开关开着、有已经授权的应用在要位置时问；只发 `location.Observation.Usable` 允许的：隐藏网络（没有名字）、名字里有 `_nomap` 或 `_optout`（网络主人不愿被收录）的、随机或组播的 MAC 地址都不发，最多发最强的 20 个，不到 2 个就不发 Wi-Fi；基站要有完整的标识（MCC、MNC、LAC/TAC、CI）。请求不带按 IP 定位（`considerIp: false`，`fallbacks` 全关）。服务的结果存在手机上（状态目录 `shell/netloc.json`，0600，一周）：以后听到同样的网络（至少 2 个、而且至少一半相同的接入点；只有基站时是同一个基站）就直接用，「不认识」的结果记一小时；每小时最多问 60 次（产品可调低）、两次至少隔 10 秒，服务出错后隔 1 分钟起翻倍到 30 分钟再问。得到的定位 `source: "network"`，没有海拔、速度和卫星数；只给大致位置的应用同样只拿到格子。用户可以在「设置 › 隐私与安全 › 位置」里关掉「Wi-Fi 和移动网络定位」，关掉时存在手机上的结果一起删掉。服务由产品配置层的 `location.network` 指定：`provider` 是 `http`（说 Geolocation API 的 JSON 的服务：Google 的 geolocate、Mozilla Ichnaea 和用它的 BeaconDB 等；`url` 必须是 https，本机回环地址可以 http）、`fake` 或 `none`；要 API 密钥的服务（国内地图厂商的定位接口和多数国外服务都要）用 `key_file`（设备上一个文件的路径）或 `key_env`（环境变量名）给出，密钥由手机的主人自己申请、放在镜像和仓库之外，系统不带任何密钥，也不把它写进日志和错误；`max_per_hour` 按服务的配额调低次数。请求带 `User-Agent: Kario location/<系统版本>`（BeaconDB 要客户端写明自己和版本）。没有配置时，模拟的手机（开发机、模拟调制解调器的 QEMU）用模拟的服务（`location.FakeProvider`：按模拟接收机的位置给，Wi-Fi ±25 米、只有基站 ±1200 米），真机没有网络定位（一加 6T 的 SKU 在自己的 `[profile]` 里配了 BeaconDB，[24](24-sku-framework.md) §1、[47](47-6t-checklist-part1.md) §14.30）。Wi-Fi 来自 iwd（每个网络的 `ExtendedServiceSet` 里各个 BSS 的地址，信号用网络的；已知网络的 `Hidden` 标为隐藏）或模拟的 Wi-Fi；基站来自 ModemManager Location 接口的 3GPP 源（`MCC,MNC,LAC,CI,TAC`，读之前没开就打开），模拟的手机用一个模拟基站。国内地图厂商自己的接口格式（不是 Geolocation API 的 JSON）**未实现**，要接时在 `location.Provider` 后面加一个实现；它们返回的 GCJ-02 坐标也要先换回 WGS-84。一加 6T 上 2026-11-29 问过 BeaconDB，同样因为手机的钟不对，TLS 证书核对不过；真的服务、iwd 的 BSS 地址和 ModemManager 的基站**未验证**。

参考天气应用（`apps/weather`）：前台定位，被后台任务在后台启动时要位置被拒（`location is for the foreground app only`），就等回到前台（生命周期 `foreground`）再要一次，拒绝晚于 `foreground` 才到时马上再要一次（以前 Go SDK 会把拒绝的回调排到后来的 `foreground` 后面；现在按顺序，见下面 §9 的 `Go`）；后台定时刷新时试着要位置（`max_age_s` 1800），用户「始终允许」时拿得到，否则按上次的位置刷新；只在用户选了「后台也跟着我的位置」（`b` 键）时才用 `location.background` 问「始终允许」；「我的位置」页用 `location.watch` 实时显示坐标、精度、海拔、速度、航向和卫星数，网络定位时写明来源，被用户从通知里停了后台定位时也写明，返回时 `location.stop`。

### 4.8 剪贴板

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `clipboard.set` | `{text}` | 复制文字（最多 16 KB），系统提示「已复制」 | — |

- 剪贴板**只能写，不能读**，所以应用没法在后台偷看剪贴板。
- 粘贴由系统完成：输入框获得焦点时，系统菜单里应用自己的动作后面、「系统」一组的第一项是「粘贴「…」」（按 `v`，页面上按 `v` 的动作这时把这个键让给它；全键盘上也可按 Ctrl + V），文字插在光标处，应用只收到输入的结果。应用自己的动作不管剪贴板里、输入框里有什么都排在前面，输入框本身没有动作时，九宫格上按 OK 就是页面的第一个动作（2026-12-18 起；以前粘贴、复制、全选排在最前面，短信会话里按 OK 把刚复制的验证码贴进了回复框，而不是「朗读」）。用户在输入框里选中、复制的字也进这个剪贴板（系统菜单的「复制」，或 Ctrl + C）。
- 10 分钟后剪贴板自动清空。

### 4.9 分享

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `share.open` | `{kind: "text", text}`、`{kind: "image", media}`、`{kind: "link", url, text}`（`text` 是标题）或 `{kind: "file", file}` | 系统的「分享到…」面板，列出清单里声明能接收这类内容的应用；用户选中后返回 `{shared: true}`，取消则报 `cancelled`。接收方用深链接 `share:<kind>:<内容>` 打开；分享的照片和文件只授权那一个给它 | — |
| `file.save` | `{name, data}`（base64，最大 16 MB） | 把一个文件存进系统的「文件」区（文档、附件），系统先问用户；返回条目 `{id, name, mime, size}` | — |
| `file.pick` | `{types?, read?}`（扩展名或 MIME 前缀） | 系统列出「文件」区里的文件，用户选中的那一个以只读文件随回复交给应用；`read: true` 时改成把内容放在回复的 `data` 里（base64，至多 1 MB，`ui.MaxFileRead`），给收不了文件的运行时（TypeScript 应用） | — |
| `file.open` | `{id, read?}` | 打开交给过这个应用的文件（分享给它的、它选过或存过的），只读文件随回复交出；`read` 同上 | — |

- 发起方只知道分享成功与否，不知道用户装了哪些应用、选了哪个。
- 分享的照片必须是发起方自己能看到的；分享出去时，系统把这张照片授权给目标应用。
- 目标应用被打开（或收到 `open` 事件），深链接是 `share:text:<文字>` 或 `share:image:media:<编号>`；文字最多 4 KB。
- 参考：图片应用分享照片给聊天示例（用户再选会话）；天气分享文字给短信（用户自己填收件人）。

### 4.10 应用间调起

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `intent.invoke` | `{action, payload?, what?}`：`payload` 是给处理方的数据（最多 4 KB），`what` 是一句说明（最多 64 字） | 清单里声明了这个 `action` 的应用（不含自己）只有一个时直接打开它，有几个时系统列出来让用户选（选择菜单上标着「<发起方>请求<what>」）。处理方答复后返回 `{app, ok, result}`，并把发起方带回前台；用户取消、处理方退出或 5 分钟没答复报 `cancelled`（付款订单不报错，见下面「付款订单」），没有应用能处理报 `no app handles this` | — |
| `intent.reply` | `{id, ok, result?}`（`result` 最多 4 KB） | 处理方的答复，只有请求交给的那个应用能答，答一次 | — |

- 处理方被打开（或收到 `open` 事件），深链接是 `intent:` 加上 `{id, action, payload, from, from_name}` 的 JSON：`from` 是发起方的应用 ID，系统填的，冒充不了。
- 要不要做、怎么跟用户确认，是处理方自己的事：付款这类要用系统的可信确认（§4.1），用户看到的金额和收款方来自处理方，不是发起方。
- 发起方只知道哪个应用答了、答了什么，不知道用户还装了哪些能处理的应用。
- 参考：聊天示例的「转账」请支付示例付款（`action: "pay"`，`payload: {to, amount, memo}`，金额以分计），支付示例显示「<发起方>请求付款」，经可信确认付款后答复 `{bill, amount}`，聊天示例在对话里记下「已转账」。
- 系统应用处理的：`contact.save`（通讯录：`payload` 是联系人，至少有 `number`；打开填好号码的新建页，用户存好后答复 `{id}`，返回则 `ok: false`；电话的号码框和最近通话、短信的会话里「保存号码」用它），`message.compose`（短信：`payload` 是联系人；打开和这个号码的会话，用户离开会话时答复；通讯录的「发短信」用它）。

#### 付款订单（对标 `wx.requestPayment`、`my.tradePay`）

上面聊天示例的 `{to, amount, memo}` 是调用方自己填的。商户收款走订单：商户的服务端在支付服务商那里下单，用商户的 Ed25519 私钥签一个订单串交给自己的应用，应用交给系统，系统交给默认付款应用，用户在系统的可信确认里确认。

- 订单串：`kpay1.<订单 JSON>.<签名>`，两段都是不带填充的 base64url，签名签在 `kpay1.<订单 JSON>` 上，整串至多 2048 字节。订单（Go 的 `pay.Order`）：`mchid`（商户号）、`merchant`（给用户看的商户名，至多 64 字，不许有控制字符和方向控制符）、`app`（能交出这个订单的应用：应用 ID；小程序是 `<宿主 ID>/<小程序名>`，即它的密钥身份，§4.1；H5 收银台是网页的 https 源，见下）、`prepay_id`（服务商的预付单号）、`out_trade_no`（商户订单号）、`amount`（分）、`currency`（默认 `CNY`）、`description?`、`timestamp`、`nonce`、`expire`（Unix 秒）、`serial`（签名公钥 SHA-256 前 8 字节的大写十六进制，换钥匙时用）。
- 商户服务端用 Go 库 `pay/merchant`：`SignOrder(私钥, 订单)` 出订单串，`VerifyNotify(服务商公钥, 请求头, 正文, 现在)` 验服务商的通知。
- 应用：Go 用 `app.RequestPayment(订单串, done)`（宿主替小程序用 `RequestPaymentAs(小程序名, …)`），TypeScript 用 `@kario/ui` 的 `requestPayment(订单串)`，小程序用 `phone.pay({orderStr, success, fail})`（要 `payment` 权限；`success` 只在 `paid` 时调，`errMsg` 是 `pay:ok`；`fail` 的 `errMsg` 是 `pay:fail cancel` 或 `pay:fail <原因>`）。它们都是 `intent.invoke`：`action` 为 `pay`，`payload` 为 `{"order": "<订单串>"}`。
- 系统：订单的 `app` 不是调用方（小程序按它自己的身份算），或者订单格式不对，就报错，不交出去；交给付款应用的 `payload` 只有 `{order}`，调用方放在旁边的金额、收款方和 `what` 都不带；默认付款应用（卡包里设的，就是 NFC 付款用的那个，[30](30-nfc.md)）声明了 `pay` 就直接打开它，不弹选择菜单，问不到 nfcd 时用系统上次知道的；没有默认或默认不处理 `pay` 时照旧让用户选，菜单上不写调用方的话。系统不验签名：它不认识商户的钥匙，验签是付款应用的事。
- 付款应用：用商户在它那里登记的公钥 `merchant.VerifyOrder` 验签（`pay.ParseOrder` 只看格式），只显示订单里的商户名、金额、说明和订单号，经可信确认付款，再用 `intent.reply` 答 `pay.Answer`，即 `{status, reason?}`：付了是 `ok: true`；用户取消是 `ok: false`、`status: "cancelled"`；别的是 `ok: false`、`status: "failed"` 加原因。
- 调用方拿到的 `result` 是 `pay.Result` 的 JSON：`{status, out_trade_no, prepay_id, app, reason?, trust: "notify"}`，`status` 为 `paid`、`cancelled` 或 `failed`，订单号取自订单。选择菜单里取消是 `cancelled`；付款应用 5 分钟没答复是 `failed`、`reason: "timeout"`，付款应用退出是 `failed`、`reason: "ended"`，这两种可能其实已经付了。`ok` 只在 `paid` 时为真。
- 结果只是提示，和微信、支付宝的 SDK 一样（`trust: "notify"`）：发货以商户服务端收到服务商签名的通知为准，或者主动查单。通知照微信支付 API v3 的做法签名，改用 Ed25519：请求头 `Kario-Pay-Timestamp`、`Kario-Pay-Nonce`、`Kario-Pay-Serial`、`Kario-Pay-Signature`（base64），签在 `<时间戳>\n<随机串>\n<正文>\n` 上，和商户的时钟相差 5 分钟以内才收；同一个通知每次重试的 `id` 都一样，按它去重。
- 订单签过以后改了任何一项（金额、商户名、`app`……）验签都不过，付款应用拒付；拿别家商户的订单换上自己的金额也一样；应用交不出写给别的应用的订单。
- H5 收银台（商户的网页，对标微信支付的 H5 支付、支付宝的手机网站支付）：订单的 `app` 写网页的 https 源（`https://shop.example.com`，带端口时带端口；`http` 的不行），网页走到付款应用声明的付款链接（§1.1），订单串放在链接查询参数的 `order` 里：`examplepay:pay?order=kpay1…` 或 `https://pay.example.com/kpay?order=kpay1…`（`pay.LinkOrder` 读出来，只认一个 `order`）。用户选了付款应用，它收到 `link:`，`from` 是网页的源，付款应用核对它就是订单的 `app` 再照上面验签、显示、付款；别的网站转来的订单、应用自己叫网页视图打开的付款链接（`from` 是应用 ID）、NFC 标签上的付款链接（`from` 是 `nfc:tag`，§1.1）都对不上。没有谁等付款应用答复，它不调 `intent.reply`，自己显示结果：网页从商户的服务端得知付没付（服务商的通知、查单），和微信的 H5 支付一样。
- 参考：支付示例（`examples/pay-sample`）按上面验签、显示、答复，也照旧接聊天示例的转账，还声明了 `examplepay:`，接 H5 收银台的付款链接；它只付登记过的商户的订单，商户的公钥在它数据目录的 `merchants.json` 里（`{"<商户号>": {"name": …, "key": "<Ed25519 公钥的 base64>"}}`，像商户在支付机构登记自己的密钥），别的商户答 `failed`（`unknown merchant`）；演示商户是聊天示例的服务器（`cmd/phone-chatsrv` 的 `POST /v1/orders`，第一次起来时在服务器数据里生成自己的密钥，每次下单前登记），聊天示例的「小店」向它下单再 `RequestPayment`（2026-12-13，自测「商户订单支付」，**未上真机**）；NFC 标签上的 `examplepay:pay?code=<收款码>` 打开和扫码一样的付款确认，只认 `from` 是 `nfc:tag` 的（碰一下付款，[30](30-nfc.md) §8.4）。飞钱（`feiqian` 仓库）要在自己的清单里声明它的付款链接（它的 scheme，或商店验证过的 https 域名）并照支付示例接 `link:`，**还没做**。

### 4.11 NFC 卡模拟和读卡（[30](30-nfc.md)）

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `nfc.reply` | `{session, apdu}`：十六进制的回答，以状态字结尾（`9000` 成功） | 回答 `nfc.apdu` 事件里最近的那条命令；只有命令交给的那个应用能答，读卡器走了以后再答报错 | `nfc` |
| `nfc.state` / `nfc.set` | `set` 的 `{key, on?, app?, card?, by?, name?, seconds?}`：`enabled`（`on`）、`default_payment`（`app`）、`foreground_payment`（`on`，用打开的付款应用付款）、`express`（`card`，空为无）、`move`（`card`、`by` 为 -1 或 1）、`locked`（`card`、`on`：这张卡息屏、锁着时能不能用；付款卡和 `requires_unlock` 的卡不能开）、`power_off`（`card`、`on`：芯片里的这张卡关机、电池没电时能不能刷，锁着也能用时才生效；只有 `can_power_off` 的卡能开，默认关；做了，**未上真机**，[30](30-nfc.md) §6.4）；卡包的门禁卡：`read`（读卡模式等 `seconds` 秒，至多 60）、`cancel_read`（马上停掉正在等卡的 `read`，它答 `none`）、`add_door`（`name`，加刚读到的卡）、`rename`（`card`、`name`）、`delete`（`card`）；`present`（`card`，由系统出示一分钟并显示倒计时，空为停止）、`open_cards`（打开卡包） | 控制器、是不是模拟的、卡按顺序的列表（门禁卡只给 UID 的末两位，带常用时段 `usual`：`{weekend, from, to}`，一天里的分钟，`weekend` 是休息日：周末和地区节假日日历里的节假日，调休上班的周末不算；每张卡的 `locked`、`locked_fixed`：息屏、锁着时能不能用，能不能改；`no_room`：芯片里的卡，控制器的路由表放不下它，读卡器选不到，[30](30-nfc.md) §6.4；`power_off`、`can_power_off`：芯片里的卡关机、没电时也能刷，用户能不能打开它：控制器后面有它的芯片、支持关机或电池没电状态，不是付款卡也不是 `requires_unlock` 的卡）、此刻门禁读卡器先拿到的门禁卡 `door_first`、默认付款应用和有付款卡的应用、快捷交通卡；`read` 的回答另有 `read`：`{result, uid?, name?}`，`result` 是 `ok`、`none`、`encrypted`、`smart`（CPU 卡）或 `duplicate`（`name` 是它在卡包里的名字） | `system`（卡包、设置） |
| `nfc.read` | `{seconds?}`：等卡多久，默认 20 秒，至多 60 | 读卡模式（Android 的 `enableReaderMode`、iOS 的 Core NFC）：系统弹出读卡界面（「把卡贴在手机背面」，写着是哪个应用要读，返回键停止），读到卡就答 `{uid, atqa, sak, iso_dep, session?, until?, ndef?}`（十六进制）；`ndef` 是标签里的 NDEF 消息，每条记录一个 `{kind, uri?, text?, lang?, type?}`（`kind`：`uri`、`text`、`mime` 或 `other`；至多 16 条，每条文字至多 2048 字节，[30](30-nfc.md) §6）；ISO-DEP 的卡（CPU 卡）在控制器能留住它时有 `session`，`until`（Unix 毫秒）之前可以用 `nfc.transceive` 和它交换命令，界面这时写「请让卡停在手机背面」。没有卡报 `no card was held to the phone`，用户按返回或应用关掉会话报 `cancelled`；只有前台应用能读，同一时间只有一个读卡 | `nfc_reader`（运行时） |
| `nfc.transceive` | `{session, apdu?, close?}`：给会话里的卡发一条命令（十六进制，4 到 4096 字节）；`close` 结束会话（有命令时发完再结束） | `{apdu}`：卡的回答，以状态字结尾。会话最长 30 秒（`ui.NFCReaderHold`），卡拿开、用户按返回、应用 `close` 或离开前台时结束，读卡界面随之关掉；之后再发报错 | `nfc_reader`（运行时） |

- 读卡器选中应用某张卡的 AID 以后，每一条命令（包括 SELECT）都作为 `nfc.apdu` 事件交给它；冻结的应用被解冻几秒，不在运行的在后台启动，不占推送的唤醒预算。读卡器每条命令只等一会儿，应用要马上答。
- 读卡器用完应用的卡（场没了、休眠或 DESELECT，或者选了别的 AID）时，还在运行的应用收到 `nfc.deactivated` 事件（Android 的 `onDeactivated`），可以在这里重置自己的命令状态；已经结束的应用不会为它启动。
- 应用看不到卡包里的其他卡，也看不到门禁卡的 UID；哪张卡什么时候应答由系统决定（[30](30-nfc.md) §3、§4）。
- 读卡模式和卡模拟分开：读到的是贴在手机上的实体卡，应用拿到的 UID 就是那张卡的（卡包复制的门禁卡的 UID 从不给应用）。模拟控制器和内核的 NFC 子系统（一加 6T，[30](30-nfc.md) §8.4，**未上真机**）能留住 ISO-DEP 的卡做会话；原始 NCI 设备上读卡只给 UID，没有 `session`（**未实现**，[30](30-nfc.md) §8.2）。
- 参考：支付示例的交通卡（闸机读余额、扣费）和付款卡（收银台选 PPSE、付款）；支付示例用读卡模式读实体交通卡的余额（`SELECT` 卡的 AID，再 `80 5C 00 02 04`）。

### 4.11.1 安全芯片（[30](30-nfc.md) §10）

照 GlobalPlatform 的 Open Mobile API（Android 的 `android.se.omapi`）：应用经系统和安全芯片里的 applet（交通卡钱包、银行卡）交换 APDU。平台级别 2。

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `se.readers` | — | 手机有的安全芯片 `[{name, present}]`（OMAPI 的 reader：`eSE1`、`SIM1`）；没有的手机是空列表 | `secure_element` |
| `se.open` | `{reader}` | `{session}`：和这块芯片的一个会话；一个应用同时至多 4 个（`ui.MaxSESessions`，再开报 `too many sessions open`）；没有这块芯片报 `no such secure element` | `secure_element` |
| `se.channel` | `{session, aid}`：applet 的 AID（十六进制） | `{channel, select}`：到这个 applet 的逻辑通道，`select` 是 applet 对 SELECT 的回答（以状态字结尾，OMAPI 的 `getSelectResponse`）。AID 不在清单的 `se_aids` 里报 `the manifest does not declare this AID (se_aids)`（不去问芯片）；芯片的访问规则不让报 `the secure element's access rules do not let this app reach the applet`；芯片里没有报 `no such applet in the secure element`；逻辑通道整块芯片共用 19 个，都占着报 `the secure element has no logical channel free` | `secure_element` |
| `se.transmit` | `{channel, apdu}`：一条命令（十六进制，4 到 261 字节） | `{apdu}`：applet 的回答，以状态字结尾；系统把通道号写进类字节。MANAGE CHANNEL 和按名字的 SELECT 报 `an app may not send MANAGE CHANNEL or SELECT by name on a channel`（应用不能经通道换到别的 applet） | `secure_element` |
| `se.close` | `{channel}` 或 `{session}` | 关掉通道，或会话和它所有的通道；`{ok}` | `secure_element` |

- 清单的 `se_aids` 声明应用能用的 applet（至多 16 个），要同时声明 `secure_element` 权限；安装器和商店后台用同一个 `ui.CheckSE` 检查。
- 清单声明了只是第一道，芯片自己的访问规则（GlobalPlatform SEAC，发卡方经它的 TSM 写进芯片）再决定。规则这样认应用：商店装的应用按**开发者密钥的 SHA-256**（十六进制大写；`.phoneapp` 开发者证书里那把 Ed25519 公钥的 32 个字节，每次更新都要它签名），系统镜像里的应用按 `image:` 加应用 ID（`ui.SEImageApp`）。为什么不按应用 ID：发卡方的规则写在手机外面，它只能为自己认得的签名担保；商店装的应用的 ID 只是一个声称，卸载以后别的开发者可以用同一个 ID 装，开发者模式下别的商店能签任何 ID；SEAC 认的也是签名证书的哈希。系统镜像里的应用没有开发者密钥，它的 ID 别的应用拿不走（安装器拒收同 ID 的包）。
- 应用结束时它的会话和通道都关掉（冻结时还在）；`phone-nfcd` 重启后所有会话都没了，再用报 `the session or channel is closed`，应用重新打开一个。小程序不能用。
- 清单里的卡标 `se: true`：卡的 applet 在安全芯片里，控制器把卡的 AID 路由给芯片，芯片自己应答读卡器，应用在不在运行都一样，收不到这张卡的 `nfc.apdu`（Android 的 `OffHostApduService`）；什么时候能应答照 [30](30-nfc.md) §3（快捷交通卡、「息屏可刷」的开关）；`se` 卡不能列 PPSE。卡的 `se_reader` 选 applet 在哪块芯片：`eSE1`（不写就是它，手机的 eSE）或 `SIM1`（SIM 卡，控制器经 SWP 接它，比如交通联合卡在运营商的 SIM 卡里）；手机上没有这块芯片时卡不路由，读卡器选不到它，也不会落到应用或别的芯片；`se_reader` 只能写在 `se` 卡上（[30](30-nfc.md) §6.4）。控制器的路由表放不下芯片里的每张卡时，用户卡顺序里排在最后的卡不路由（卡包提示用户上移，不告诉应用，[30](30-nfc.md) §6.4）。读卡器不发 SELECT AID 的卡（MIFARE Classic 一类、用自己的命令选的 DESFire 一类、FeliCa）要声明 `se_routes`：`nfc-a`、`iso-dep` 或 `felica:<系统码>`（四位十六进制，不能是 `FFFF`），只能写在 `se` 卡上，每个值在一份清单里只写在一张卡上；安装器和商店后台用 `ui.CheckNFCCards` 拒绝不合这些的清单（2026-12-15），不写的清单照旧。条目照用户的卡顺序给，声明了也抢不走前面的卡的路由：NFC-A 给顺序里第一张要它的卡，门禁卡也算；ISO-DEP 只在这张卡在出示或排在第一时给芯片；系统码给第一张有它的卡；路由表放不下的卡整张不路由（卡包提示用户上移）。经这些路由刷卡和按 AID 的一样，应用收不到命令。在模拟控制器上测过（NCI 后端写的条目对着假控制器测过），**未上真机**（[30](30-nfc.md) §6.4）。
- 芯片里的 applet 替读卡器做完一笔（扣了款）、报给系统（`EVT_TRANSACTION`）时，卡的应用收到 `nfc.transaction` 事件 `{card, reader, aid, data, at, clock_set}`（§5；Android 的 `ACTION_TRANSACTION_DETECTED`），平台级别 2（旧系统不发）。`at` 是系统（nfcd）听到这笔的时间，Unix 毫秒，照系统的时钟；排着等应用的也带着它，所以应用关着时扣的款，下次打开时写得出什么时候扣的，不是打开的时间（2026-12-16）。`clock_set` 说那时手机的时间设好了没有：网络时间、用户设的，或者关机时记下的时间（[28](28-battery.md) §6.3）算设好了；没设好（没有网络时间、开机后时钟只是猜的）时 `at` 可能差得远，应用要这样标出来。两个都是可选字段（§2.1）：不带它们的系统给的没有 `at`，应用就不写时间；不认识它们的应用照旧忽略。只给声明了这张卡的应用：清单里有这张 `se` 卡，`se_reader` 是报的那块芯片，`aids` 里有这个 AID；还要芯片的访问规则让它收（SEAC 的 NFC 事件权限：规则写了 NFC-AR-DO 照它，没写的照能不能开通道到这个 applet），由拥有芯片的 nfcd 判断；规则不让的应用什么也收不到。在运行的应用马上收到（冻结的解冻后读到，和 `notify.fired` 一样）；没在运行的不为它启动（芯片不用它就付了款），留到它下次启动或回到前台时交给它（像超出每小时唤醒次数的推送那样排着，只是从不为它唤醒）；每个应用至多留 32 条，多了丢最旧的，Shell 重启就没了：要完整记录的应用经 `se.*` 读 applet 自己的记录。读得出规则的芯片：模拟的芯片；真手机上经 SWP 接着 NFC 控制器的 SIM 卡（`se_reader` 是 `SIM1`），nfcd 经 telephonyd 读卡里 ARA-M 的规则（要板子的 SIM 通道程序；**未上真机**）。真 eSE 的规则 nfcd 经它自己的 SPI 读（板子写了 `nfc_ese` 的，2026-12-15，对着假 eSE ✓，**未上真机**，[30](30-nfc.md) §6.4），没有这条 SPI 的手机上那里的卡的应用收不到。
- 开发机和 QEMU 上是模拟的芯片（`hal/se`，[30](30-nfc.md) §10）和模拟基带里的模拟 SIM 卡（`SIM1`，规则是卡里 ARA-M 的，[30](30-nfc.md) §6.2）；真手机上 eSE **未实现**：参考机的 NXP SN220 有 eSE 和经 SWP 接的 SIM（[24](24-sku-framework.md) §9.14），它的驱动是 kario-bsp 的（**未实现**）；NCI 后端会发现每块芯片并把 `se` 卡路由过去（对假控制器测过，**未上真机**），应用经 `se.*` 到 eSE 还要 eSE 的 SPI（**只有设计**，[30](30-nfc.md) §6.4）；SIM 卡（`SIM1`）经 ModemManager 后端和板子的 SIM 通道程序到（[30](30-nfc.md) §6.2.1，6T 上**未上真机**），没有这个程序的手机上 `se.readers` 是空列表。参考：`examples/setransit`。

### 4.12 屏幕刷新率（[08](08-display-adaptive-refresh.md)）

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `display.hint` | 三者之一：`{animating_ms}`（应用自己在画动画，至多 3000，要继续就再发）、`{fps}`（内容的帧率，1–240，直到收回）、`{clear: true}`（收回） | `{hz, rates}`：面板现在的刷新率和它有的刷新率（从低到高）。刷新率由系统（phone-displayd）决定：动画时用屏的最高一档，内容按帧率挑能整除它的一档（24 帧在 60/120Hz 的屏上用 120） | —；只有前台应用 |

- 只是提示，不是命令：设置里固定了「标准」或「高」、电量低、手机发热时系统照样封顶，应用不会因此报错。系统界面的滚动、焦点和转场由系统自己提示，应用不用发。
- 只收前台应用的（在屏幕最前面、屏幕亮着、键盘没锁；上面弹着系统菜单时照收），否则回 `only the app in front hints the display`；每个应用一次至多 8 个，之后每秒 4 个（`ui.DisplayHintBurst`、`ui.DisplayHintPerSecond`），多了回 `too many display hints`。应用离开前台时系统收回它的提示，回到前台（`lifecycle` 的 `foreground`）后要再发。没有 phone-displayd 的系统回 `no display service`。
- Go SDK：`App.HintDisplay(ui.DisplayHintArgs{AnimatingMS: 1000}, done)`；TypeScript：`call("display.hint", {animating_ms: 1000})`，类型 `DisplayHintArgs`、`DisplayHintRes`（`ui.d.ts`）。
- 原型里没有应用用它；单元测试（`shell` 的 `TestDisplayHintFromApps`、`sdk` 的 `TestHintDisplay`）✓。

### 4.13 应用内购买（[07](07-ecosystem-and-store.md) §8）

应用卖给用户的东西经商店的购买页买：钱付给商店，商店照内部文档 70 结算给开发者（**未实现**：真的支付机构和结算，现在的付款是模拟的，收据的 `environment` 是 `sandbox`）。平台级别 2。要 `purchase` 权限，手机上要登录 Kario 账号（设置 › 账号）；商店按账号服务器签的断言认这个账号，所以买、恢复、确认、同步、退款时系统还要连得上账号服务器，连不上、账号已不认这台手机时报一句给人看的话（[07](07-ecosystem-and-store.md) §8）。小程序调这些能力报错（它们用宿主的付款，§4.10 的付款订单），网页也没有。

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `store.products` | `{ids?}`：商品编号，不写是全部 | 开发者在商店后台给这个应用设的应用内商品 `[{id, kind, title, description?, price, price_text, period_days?, renews?}]`：`kind` 是 `nonconsumable`（永久）、`consumable`（消耗型）或 `subscription`（订阅，一次 `period_days` 天；`renews` 是商店会自动续费，下面），`title`、`description` 是系统语言的（开发者给了这种语言的用它，没有就按语言的回退链，到应用自己的语言为止），`price` 是含税的分，`price_text` 是手机显示的样子（「¥6.00」）；应用本身的价格不在里面 | `purchase` |
| `store.buy` | `{product, quantity?, ref?}`：`quantity` 只给消耗型（1–99，默认 1），`ref` 是开发者自己的参考号（至多 64 个可见字符，原样写进收据） | 系统查账号、另一笔有没有在买、未成年人限额，弹系统安全确认页和付款页（应用画不了），付了以后答这次购买 `{receipt, transaction, original, product, kind, quantity, ref, purchased, expires, renews, grace, environment}`，`receipt` 是商店签名的收据（下面），订阅的 `renews` 是会自动续费、`grace` 是续费不成时宽限到哪（下面）。没付的答 `{status: "pending", reason, order, product, kind, quantity, ref}`，没有收据，`reason` 说在等什么：`payment` 是用户在付款页没付款就按返回键离开了，订单在商店留到过期或付款；`parent` 是未成年人模式下请家长同意（[19](19-core-apps.md) §1.2「找家长买」，下面），`order` 是请求号（`ask-` 开头），家长 72 小时内同意并付款，或者拒绝。之后的结果作为 `store.update` 事件交给应用（下面、§5）。用户在确认页取消报 `cancelled`；没登录、商店不卖这个商品、限额到了这类报一句给人看的话 | `purchase` |
| `store.purchases` | — | 这个应用现在算数的购买（格式同上）：永久商品、在期的订阅、还没确认的消耗型；先和商店同步，不通时用手机上存的；这个账号一分钟内同步过、或一分钟内为它问过商店的，直接用手机上存的，同时来的几次合成一次同步。「恢复购买」就用它 | `purchase` |
| `store.finish` | `{transaction}`：没有交易号的 `store.update`（家长拒绝的、过期的请求）给它的 `order` | 消耗型商品给了货以后确认，答 `{finished: true}`；3 天不确认的，下次同步时商店自动退款。永久商品和订阅不用确认，作为 `store.update` 收到的（哪种商品都一样，没买成的也是）要用它确认，确认以后不再发 | `purchase` |
| `store.sync` | `{offline?}` | 仅商店应用：和商店同步这个账号的购买，答 `{account, grant, until, owned, problem, open, lapsed}`：`account` 是掩码后的账号，`grant` 是设备授权，`owned` 每项 `{app, product, kind, transaction, purchased, expires, refundable, licence}`，`problem` 是同步不成的原因（这台手机从账号的手机里移除了也写在这里）；`open` 是付款页上没付就离开、还开着的订单，`lapsed` 是一周内过期或关了、没付的，每项 `{order, app, product, title, price, expires, status, ended, reason}`（`status` 是 `pending`、`expired`、`closed` 或 `declined`（家长拒绝了），`ended` 是什么时候结束的，`reason` 同 `store.buy` 的；等家长同意的请求也在 `open` 里，`order` 是请求号）；`subscriptions` 是账号的订阅（在期的和 30 天内结束的），每项 `{app, product, title, original, transaction, price, period_days, expires, renews, grace, failed, cancelled, ended}`（下面）；`offline` 只读手机上存的 | `install` |
| `store.download` | `{app, path}`：`path` 是付费应用的包的 URL 路径（`/v1/packages/<app>/…`，不带查询） | 仅商店应用：答 `{headers}`，下载这个包的 GET 要带的请求头：使用许可、设备授权和这台手机用设备认证对这个方法和路径签的名（只用一次，5 分钟内有效，[07](07-ecosystem-and-store.md) §8）。手机没有这个应用能用的许可时报一句给人看的话 | `install` |
| `store.devices` | `{remove?, add?}` | 仅设置：答账号的手机 `{account, devices, this, removed, max}`，`devices` 每项 `{id, name, added, seen, this}`，`this` 是这台手机的设备号，`removed` 是这台被移除了；`remove` 移除那台、`add` 把这台加进来，都先弹系统安全确认页要支付密码，答改过的表。用户取消报 `cancelled` | `system` |
| `store.buyapp` | `{app}` | 仅商店应用：按系统核对过的目录里的价格买付费应用，答买到的那项（同 `owned` 的一项），商店应用再带着使用许可下载；没付的答 `{app, kind, status: "pending", order, reason}`（`reason` 同 `store.buy` 的），商店应用不下载 | `install` |
| `store.refund` | `{transaction, reason?}` | 仅商店应用：申请退款，答 `{status: "refunded"}`（商店的规矩内自动退了：48 小时内的应用或永久商品，每个应用一次，一年 5 次）或 `{status: "review", reason}`（交给工作人员，`reason` 是规矩为什么不管） | `install` |
| `store.manage` | `{product?}` | 打开商店应用的「订阅」页，停在这个应用的这个订阅上（不写是它的第一个），用户在那里取消或恢复续费；只有在屏幕上的应用能调，答 `null` | `purchase` |
| `store.renew` | `{original, renew}` | 仅商店应用：取消（`renew: false`）或恢复（`true`）这个订阅的自动续费，再同步，答同 `store.sync` | `install` |

- 清单写 `"paid": true` 的是付费应用（§1）：价格在商店后台设，系统在安装前、每次启动前核对使用许可（[07](07-ecosystem-and-store.md) §8）。应用自己不用做什么。
- 收据是一份记录 `{format, body, key, sig, cert}`：`format` 是 `kario-receipt/1`，`body` 是收据 JSON 的原文（`transaction`、`original`、`app`、`product`、`kind`、`quantity`、`ref`、`user`、`purchased`、`expires`、`grace`、`price`、`currency`、`environment`），`user` 是按开发者区分的化名用户号，`original` 是订阅第一次买的交易号，`grace` 只有自动续费的订阅有：续费不成时这一期宽限到哪。发货、开通以开发者的服务器核对收据为准：Go 用开源的 `licence` 包，`licence.Verifier{Roots: 商店根公钥, Retired: 退役的许可钥}.Receipt(记录)` 离线核对签名链、证书期和格式，再核对 `app` 是自己的、`transaction` 没用过、`environment` 不是 `sandbox`（模拟的付款）；别的语言照 [07](07-ecosystem-and-store.md) §8 的格式自己核对。`Retired` 是商店根签名的吊销清单（`GET /v1/revocations`）里 `keys` 列的钥号和退役的时刻（`pkg.RetiredKey`）：退役的钥那一刻以后签的收据不算，以前签的照样算，可「以前」看的是收据自己写的签名时间，拿到泄露的钥的人想写多早就写多早。所以收据是退役的钥签的时，别只信收据上的时间：要么问商店（下面的 `GET /v1/iap/transactions/<交易号>`，商店按自己的记录答），要么用自己信得过的时间，比如自己的服务器第一次收到这份收据早于退役的时刻才认。也可以问商店：`GET /v1/iap/transactions/<交易号>`，请求头 `X-Developer`、`X-Time` 和 `X-Signature`（开发者密钥对 `phone-iap/1|<名字>|<时间>|<交易号>` 的签名，`licence.TransactionMsg`），答 `{receipt, status, refunded, subscription?}`，`status` 是 `active`、`grace`（订阅过了期、在宽限期里）、`finished`、`expired` 或 `refunded`，订阅的交易带着 `subscription`（同 `store.sync` 的一项：这个订阅现在会不会续、下一期的价格、扣款失败、取消、结束的时间）。购买、续订、到期和退款，商店还用签名的通知告诉开发者的服务器（下一条）。
- 服务器通知（对标 App Store 的 App Store Server Notifications、Google Play 的实时开发者通知，2026-12-18）：开发者自己有服务器（账号、在服务器上开通的内容）的，不用等手机来说，商店把每笔购买的变化签了名发过去。开发者用 `kario notices` 设通知地址、看通知日志、核对收到的通知（`phone-pkg notices` 一样；包 `storedev`，和 `kario products` 同一套签名和报错）：

  ```
  kario notices url set com.example.gems https://dev.example.com/kario/notices   # 设通知地址
  kario notices url show com.example.gems                                        # 商店现在往哪里发
  kario notices url clear com.example.gems                                       # 不要了，还没送到的也不再送
  kario notices log                                                              # 通知日志，每条一行，送到没有
  kario notices log -since 41 -json                                              # 从上次的 next 接着拉，原样的 JSON
  kario notices verify notice.json                                               # 核对服务器收到的一条（不给文件就读标准输入）
  kario notices revocations                                                      # 存下商店的吊销清单（revocations.json），核对过才存
  kario notices verify -revocations revocations.json notice.json                 # 连商店收回的许可钥一起核对
  ```

  `-store`、`-key`、`-cert`、`-name` 和 `kario products` 一样（默认 `$KARIO_STORE`，`phone-pkg` 默认 `$PHONE_STORE_SERVER`；密钥只从文件读，不上命令行）。商店拒收时打印它的原话和该怎么办：地址不合规矩的就是规矩本身（`licence.CheckNoticeURL` 的话，比如 `a notice URL is https, with a host`），不是这个应用的开发者、钟差 5 分钟以上、密钥不对的各有提示；同一秒发两次同样的请求商店回 409，命令等到下一秒重签一次。`log` 打印一张表：序号、时间、应用、类型（`purchased` 等）、商品（应用本身写 `(the app)`）、交易号、状态（`pending`、`delivered`、`failed`，没有地址时产生的写 `not sent`）、试了几次、下一次试或送到的时间、最近一次的错误；它一页一页拉到底，最后打印 `next`，下次用 `-since <next>` 接着拉；`-json` 把所有页合成一份 `{notices, next}` 原样打印。`verify` 用 `licence.Verifier.Notice` 离线核对签名链和格式，通过时打印通知的内容，不通过时报原因、退出码非零：开发者做自己的接收地址时用。商店的根用 `-root` 给（`<商店>.pub`，一行一把钥，文件名是商店证书里的名字，`phone-storesrv --root-out` 写的就是；也可以给放着这些文件的目录），默认是 `kario run` 的模拟手机信任的模拟商店的根（`~/.local/state/phone-sim/state/factory/stores`）；这两个工具自己不带任何商店的根，官方商店的根随产品镜像（`share/phone/trust`）或产线灌装进手机，开发者要另存一份交给 `-root`。商店收回的许可钥（泄露了的，退役的）列在它的根签名的吊销清单里（`GET /v1/revocations` 的 `keys`，`pkg.RetiredKey`，手机读的就是这一份）：`revocations` 不用开发者密钥，从 `-store` 取这份清单，用 `pkg.VerifyRevocations` 对着 `-root` 核对过，原样存进 `-out`（默认 `revocations.json`），打印收回了哪几把钥、从什么时候起、为什么；核对不过的不存，报原因。`verify -revocations <文件>` 照旧离线：先对着同一个 `-root` 核对这份清单（核对不过的、别的商店的、改过的都报原因、退出码非零，不会当没给），再把清单里的钥交给 `licence.Verifier` 的 `Retired`：退役的钥从退役时刻起签的通知不通过（`signed with a licence key the store took back`，带钥号、退役时刻和原因，退出码非零）；退役以前签的照样通过，但在标准错误上提醒：「以前」看的是通知自己写的时间，拿到泄露的钥的人想写多早就写多早，要自己的服务器在那以前就收到过，或者商店认这笔交易（`GET /v1/iap/transactions/<交易号>`）才算。清单和通知不是同一个商店的也不通过。不给 `-revocations` 时只核对根，和以前一样，通过了在标准错误上说一次没查商店收回的钥。存下的清单只到存的那一刻，核对前再取一次。

  - 地址：每个应用一个 HTTPS 地址，开发者用 `kario notices url set` 设、`url show` 看、`url clear` 拿掉（拿掉以后还没送到的也不再送）；只收 `https`、有主机名、没有用户名密码和 `#` 片段、至多 2048 字节的地址（`licence.CheckNoticeURL`）。地址存在商店后台的状态里（`purchases.json`，经 `statefile` 整份写），重启还在。设地址以前的通知不补发，只在下面的日志里。
  - 什么时候发：买了（付费应用本身和应用内商品都发）`purchased`；订阅在期内再买或商店自动续了一期 `renewed`；自动续费第一次扣款失败 `renew_failed`（宽限期开始）；用户在商店应用里取消续费 `cancelled`，又恢复 `resumed`；订阅结束（最后一期到期，自动续费的过了宽限期）`expired`（商店一分钟内发现；结束超过 72 小时才发现的不发；退款结束的只发 `refunded`）；退款 `refunded`（用户按规矩自己退的、工作人员退的、消耗型商品应用 3 天没确认、手机同步时自动退的都算）。格式里有 `revoked`，现在商店没有不退款就收回的事（家庭共享**未实现**），不发；找家长买的请求不发通知：家长同意、付了以后才有交易，发 `purchased`，拒绝和过期的没有交易，不发。
  - 格式：和收据一样的记录 `{format, body, key, sig, cert}`，`format` 是 `kario-store-notice/1`，`body` 是 `{id, type, app, product, kind, transaction, original, user, expires, time, environment}`：`id` 是这条通知的号，每次重发都一样；`kind` 是买的是什么（`app` 是应用本身，没有 `product`；`nonconsumable`、`consumable`、`subscription` 有）；`user` 就是这个开发者的收据上那个化名用户号（按开发者区分，付费应用本身没有收据，通知里也是这个号），从不写账号名，也不写商店自己给账号的号；`original` 是订阅第一次买的交易号；`expires` 是订阅到哪天；`time` 是商店发现这件事的时间；`type` 的 `renew_failed`、`cancelled`、`resumed` 是 2026-12-18 起有的，旧版 `licence` 包核对时不认，要更新。和收据一样是商店的许可钥签的、商店根公钥认证的：`licence.Verifier{Roots: 商店根公钥, Retired: 退役的许可钥}.Notice(请求体)` 离线核对（`kario notices verify` 用的就是它），再核对 `app` 是自己的、`environment`。以前只能拉的 `kario-iap-notice/1` 不再发，`Notice` 也不再认它。
  - 怎么送：`POST <地址>`，`Content-Type: application/json`，请求体就是这份记录。回 2xx 算送到；别的都算没送到，等一会儿再试，跳转（3xx）不跟。等的时间从 1 分钟起每次翻倍，最长 6 小时，从通知产生起试 72 小时（最后一次正好在 72 小时），还不成就放弃（日志里是 `failed`）。一次最多等 15 秒回答。至少送到一次：同一条可能来不止一次（比如商店在收到 2xx 以后、记下以前停了），按 `id` 只处理一次；同一笔交易（订阅按 `original`，从第一期算起）的通知按先后送，前一条送到或放弃以前后一条不送；不同交易之间不保证先后。送通知不挡购买：通知排在 `purchases.json` 的队列里，由商店后台自己的一个 goroutine 发（`appstore.Server.StartNotices`），商店重启以后接着发。商店只往公网地址发（回环、RFC 1918、CGNAT、链路本地、ULA 等一概不连，按连接时真连的地址查，`appreview.DialPublic`），证书按系统的根证书核对；模拟商店 `phone-storesrv` 的 `--notice-private` 也往本机、局域网的地址发，`--notice-ca <PEM 文件>` 再信任测试服务器自己的证书。
  - 日志：`kario notices log` 拉这个开发者的通知（商店每次至多答 100 条，命令一页一页拉到底），每条是 `{seq, notice, app, status, tries, retry, delivered, error}`（`-json` 原样打印）：`notice` 是记录，`status` 是 `pending`（还在试，`retry` 是下一次试的时间）、`delivered`（`delivered` 是送到的时间）、`failed`（放弃了），没有地址时产生的没有 `status`；`tries` 是试了几次，`error` 是最近一次没送到的原因（`HTTP 500`、`not a public address`、`its TLS certificate is not trusted`、`no answer in time`、`could not connect`，不写商店这边的网络）。服务器停过的，用 `-since` 接着上次的 `next` 拉，补上没收到的。商店留最新的 10000 条（还在试的另外留着）。
  - 命令背后的请求（别的工具照着做）：都带请求头 `X-Developer`（名字，百分号编码）、`X-Time`、`X-Signature`（开发者密钥的签名）。设地址：`POST /v1/developer/notice-url?app=<应用>`，请求体 `{"url": "https://…"}`（`{"url": ""}` 是拿掉），签 `phone-notice-url/1|<名字>|<时间>|<应用>|<请求体的 SHA-256，十六进制>`（`licence.NoticeURLMsg`：签的是这一份请求体；和设商品一样同一个签名只收一次，再发回 409），答 `{app, url}`（`licence.NoticeURL`）；地址不合规矩答 422，不是这个应用的已验证的开发者答 403，请求体不是这样的 JSON 答 400。看地址（2026-12-18 加的，以前的商店只能设不能看）：`GET /v1/developer/notice-url?app=<应用>`，签 `phone-notice-url-read/1|<名字>|<时间>|<应用>`（`licence.NoticeURLReadMsg`），答 `{app, url}`（没设时 `url` 是 `""`），只答这个应用已验证的开发者，别人 403；在没有它的旧商店上 `url show` 报商店不说，再设一次就确定了。日志：`GET /v1/iap/notices?since=<序号>`，签 `phone-iap-notices/1|<名字>|<时间>`（`licence.NoticesMsg`），答 `{notices: [...], next}`（`licence.NoticeLog`），每次至多 100 条，`next` 是这一页最后一条的序号（没有更新的时候就是 `since`）。
  - 单元测试 ✓（`appstore` 的 `TestNoticesPosted`、`TestNoticeRetried`、`TestNoticesResumeAfterRestart`、`TestNoticeNamesNoAccount`、`TestNoticeGivenUp`、`TestSubscriptionEndNoticed`、`TestNoticeClientRefuses`、`TestNoticeURL`、`TestNoticeURLRead`、`TestNoticesCommand`（`kario notices` 对着商店后台的代码：设、看、拿掉，拒收的 http 地址和别人的应用，一条送到、一条还在试的日志，`-since`、`-json`，`verify` 认商店真发的通知、不认改过的和别的商店的根下的；工作人员收回签它的许可钥以后，不给吊销清单照样认、标准错误上说没查，给了 `revocations` 存的清单不认，别的商店的清单不收），`licence` 的 `TestNoticeRules`、`TestCheckNoticeURL`，`phone-storesrv` 的 `TestNoticeClient`，`storedev` 的 `TestNoticesClient`（签名、一页一页拉、409 重签、旧商店）、`TestNoticesRetired`（吊销清单不签名地取、核对过才存；退役以后签的给了清单不认、以前签的认但提醒；改过的、别的商店的、冒充的清单不收，以前存的不动；清单和通知不是一个商店的不认）、`TestPrintNotices`，`cmd/kario` 的 `TestNoticesAtStore`（商店重启后地址还在、自己签的通知 `verify` 认、改过的不认；商店收回签它的钥以后，`revocations` 存的清单让它不通过，改过的清单不收），`cmd/phone-pkg` 的 `TestNotices`），都对着本机的 HTTPS 测试服务器；官方商店后端还没接上（**未上线**），没有往公网上开发者真的服务器发过，命令也没对官方商店跑过（**未验证**）。
- 商品：开发者用 `kario products` 设和看应用的价格和应用内商品（`phone-pkg products` 一样，开发者密钥放在哪个工具旁边就用哪个；包 `storedev`）：

  ```
  kario products set com.example.gems products.toml           # 设整张表
  kario products list com.example.gems                         # 商店现在的表，审核的提醒打印在 stderr
  kario products list -toml com.example.gems > products.toml   # 写成一份能再 set 的文件（-json 也行）
  ```

  `-store` 是商店后台的地址（默认 `$KARIO_STORE`，`phone-pkg` 默认 `$PHONE_STORE_SERVER`）；请求用 `-key dev.key`（`phone-pkg keygen` 的）签名，开发者的名字从 `-cert dev.cert`（`phone-pkg register` 写的，和密钥对不上时先报错）读，也可以 `-name` 直接给。密钥只从文件读，不上命令行。文件是 TOML（`.toml`）或 JSON（`.json`：`{app, products: [...]}`，或只是那个列表），价格都是分：

  ```toml
  app = "com.example.gems"

  [[products]]
  kind = "app"          # 应用本身的价格，没有 id
  price = 600           # ¥6.00

  [[products]]
  id = "gems_100"
  kind = "consumable"   # nonconsumable、consumable 或 subscription
  title = "100 宝石"     # 应用自己的语言（清单的 lang）
  description = "在商店里买装饰"
  price = 100

  [products.locales.en]
  title = "100 gems"

  [[products]]
  id = "pro"
  kind = "subscription"
  title = "专业版"
  price = 1500
  period_days = 30
  ```

  TOML 只认商品文件用得着的那部分（注释、开头的 `app`、`[[products]]`、它下面的 `[products.locales.<语言>]` 或 `locales.<语言>.title = …`、一行里的字符串和十进制整数），别的写法、拼错的键、设了两次的键都报第几行；写成 `6.00` 的价格报「价格是整数的分」。JSON 里不认识的键也报错。`set` 换掉整张表：表里没有的商品下架（打印出来；应用本身的价格拿掉时提醒付费应用没有价格就不上架），空文件不发。商店的自动审核（[33](33-app-guidelines.md) §2.4）拒收时逐条打印哪个商品、哪个字段、为什么，商品保持原样；收下时打印下架的、涨价的订阅和审核的提醒（比如应用的列表有英文、商品没有英文标题）。
  每项 `{app, id, kind, title, description, price, period_days, locales}`：`kind: "app"` 的那项（没有 `id`，也没有标题、描述和翻译：应用的名字和描述在清单里）是应用本身的价格；`title` 至多 64 字节、`description` 至多 200 字，都是一行，用应用自己的语言（清单的 `lang`）写；`locales` 是别的语言的 `{title, description}`，只能是系统提供的语言（zh-Hans、zh-Hant、en、es）、不能是应用自己的。手机上 `store.products` 和付款页按系统语言挑（`licence.Product.In`，和清单的名字、描述一样按回退链）。至多 100 项；价格只能是商店的档位：0（免费），1 到 1000 元的整元，到 1 万元每 10 元一档，到 10 万元每 100 元一档。
  订阅涨价（一期的价格高了，或摊到每天贵了）时，商店给每个有在期订阅的账号记一条通知（`purchases.json` 的 `price_notices`：原价和新价、新旧天数、已付的到哪天，至多留 1 万条），回答的 `raised` 写着哪个订阅从多少涨到多少、记给了几个订阅者；订阅者的手机怎么知道、什么时候按新价扣，见下面的「订阅涨价」。
  命令背后的请求（别的工具照着做）：`POST /v1/developer/products?app=<应用>`，请求体 `{products: [...]}`，请求头 `X-Developer`（名字，百分号编码）、`X-Time`、`X-Signature`（签 `phone-products/2|<名字>|<时间>|<应用>|<请求体的 SHA-256，十六进制>`，`licence.ProductsMsg`：签的是这一份请求体；同一个签名只收一次，再发回 409，命令这时等到下一秒重签一次），答 `{products, removed, warnings, raised}`（`licence.ProductsAnswer`；`removed` 里的 `""` 是应用本身的价格）；审核拒收答 422 `{error, problems: [{product, kind, field, message}]}`（`licence.ProductsRefusal`），请求体超过 512 KiB 答 413。`GET /v1/developer/products?app=<应用>`（签 `phone-products-list/1|<名字>|<时间>|<应用>`，`licence.ProductsListMsg`）答商店存着的表和审核现在的提醒，还在审核的应用也行，按现在的规则会拒收的旧商品写在提醒里；`GET /v1/store/products?app=<应用>` 是手机用的，只列目录里的应用的（没有开发者列表的旧商店，`list` 退回用它）。
- 订阅续费（2026-12-18 起）：付款机构支持代扣（签约）时，`store.products` 里的订阅写着 `renews: true`，购买页写着「每 N 天自动续费，在商店里取消前一直续」，付款时同时签约。到期时商店按当时的价格扣下一期（商店后台每分钟看一遍到期的），扣到了是一笔新的交易：新的 `transaction`、同一个 `original`，从原到期时间往后延一期；开发者收到 `renewed`，手机下次同步时拿到新收据，作为 `store.update` 交给应用（`transaction` 和 `original` 不同的就是续费），应用 `store.finish` 它。扣款失败时有宽限期，`min(3 天, 一期)`，每 24 小时再扣一次：宽限期里订阅照样算数，开发者收到 `renew_failed`，查交易答 `grace`；宽限期里扣到了照常续（新的一期还从原到期时间算），到宽限期末还没扣到就结束。为什么 3 天：每天再扣一次给用户两次机会充值或换卡，手机周末没网也撑得过去，又不至于白送短的订阅太多（Google Play 周订阅默认的宽限期也是 3 天）。订阅结束时开发者收到 `expired`，手机同步后作为 `store.update` 交给应用 `{transaction, original, product, kind: "subscription", quantity: 1, expires, status: "expired"}`（没有收据，`expires` 是结束的时间），应用 `store.finish` 它；`store.purchases` 不再列它。续费在商店的 `purchases.json` 里是一笔交易，结束记在订阅的记录上（什么时候、为什么），和别的购买一起原子地写；扣款按订单号只扣一次（商店重启、付款机构没回话时再问同一笔，不重扣），手机经平常的同步和推送（`system.store`）拿到。涨了价的照原价续，等涨价通知到了手机满 7 天才按新价（见下面的「订阅涨价」）。不自动续费的到期就结束：付款机构不支持代扣（`renews` 不写）、商品改了周期或下架了、没签约（未成年人模式下不签：未成年人的订阅不自动续费，在期内再买一次往后延，和以前一样）。自动续费的订阅不能在期内再买（答 409「已经订阅：会自动续费」）。
- 管理订阅：商店应用「已购项目」最后一项是「订阅」页，列这个账号的订阅：应用、商品、价格、下次续费或哪天结束（扣款失败的写着宽限到哪，结束了的留 30 天写着哪天结束）。自动续费的可以「取消续费」：本期照常用到期末，到期不再扣，开发者收到 `cancelled`；到期前可以「恢复续费」，开发者收到 `resumed`（不付钱，不要支付密码）。宽限期里取消的马上结束。应用用 `store.manage` 打开这一页并停在自己的订阅上（只有在屏幕上的应用能，商店应用没装时报一句给人看的话），取消和恢复都在商店应用里，经系统（`store.renew`）到商店后台 `POST /v1/store/subscriptions`（`{original, renew}`，带账号断言和设备认证）；应用不能自己取消。取消不发 `store.update`（订阅还在期），到期结束时才发。
- 续费前提醒（2026-12-19 起）：《网络交易监督管理办法》第十八条要求自动续费日前五日以显著方式提醒消费者。商店会自动续费的订阅（最近一次同步里 `renews` 的），离续费只剩 5 天或更少时，系统以「应用商店」的名义发一条通知，标题「订阅将在 <日期> <时间> 自动续费」，正文「<应用> · <商品>：将扣款 <价格>，续 <天数> 天。不想续就打开这条通知，在商店里取消续费。」（价格是下一期要扣的）；打开它是商店的「订阅」页、停在这个订阅上（和 `store.manage` 同一个链接）。它像系统自己的通知一样有横幅和提示音，用户关了商店应用的通知也照样发。每期只提醒一次：提醒过的那一期（交易号）记在手机的 `licences.json` 里，再同步、重启 Shell 都不再提醒，那一期结束后删掉；下一期快到时再提醒。系统按最近一次同步时商店签的日期判断，比的是 `storeNow`（手机的钟，不早于商店签过的最晚时间），所以没网也照样提醒；Shell 每分钟随例行检查看一次，同步以后也马上看；到点时手机挂起或关着的，醒来或开机后补上。取消了的、不再自动续的（涨价、下架、付款机构不支持代扣）不提醒，已经挂着的提醒在同步到它不再续时撤掉；未成年人模式下买的订阅不自动续费，所以没有提醒（成年人买的自动续费的订阅，手机后来开了未成年人模式也照样提醒：照样扣款）。一期不到 5 天的订阅（比如 3 天）：在这台手机上买下的那一期，购买页上的「每 N 天自动续费，在商店里取消前一直续」就是这次续费的提醒，不再发通知；以后商店每自动续上一期，手机同步到新的一期时就提醒下一次续费。商店不为提醒另外推送：每一期开始时（购买、续费）商店已经推送账号的手机去同步（推送网关为离线的手机留 24 小时），商店应用每 6 小时的后台任务也同步，手机从那时起就知道这一期哪天结束，到提醒时用不着联网；取消、恢复、退款、结束也都推送。所以提醒时刻再推一次，只能叫醒本来就在线、6 小时内就会同步的手机。测试：`shell` 的 `TestRenewalReminder`、`TestRenewalRemindedAtPurchase`、`TestRenewalReminderOpensStore`；自测「付费应用和应用内购买」把时间快进 25 天，看到这条通知，点开到订阅页。**未上真机**。
- 订阅涨价（2026-12-19 起）：商店记下涨价通知时推那些账号的手机去同步（`system.store`）。同步的答复（签名的 `licence.Sync`）多了 `price_notices`：这个账号每个在期订阅还没付上的涨价，各是最新的一条（通知号 `id`、订阅的 `original`、`app`、`product`、`title`、原价 `old` 和新价 `new`、各几天一期 `old_period_days`、`new_period_days`，`from` 从哪天起按新价，`at` 开发者什么时候涨的，`seen` 账号的手机什么时候显示过，0 是还没有；至多 20 条，没显示过的在前）；旧手机不认这个字段，照旧。`seen` 为 0 的，手机以商店应用的名义发一条通知「订阅涨价」（应用 · 商品：新价，哪天起，现为原价；点开是商店应用的「订阅」页，停在那个订阅的涨价那一行），马上再同步一次告诉商店显示了：请求头 `X-Kario-Seen` 写通知号（逗号分开），这次同步的设备声明的 nonce 在随机数后面带上它们的摘要（`licence.SeenNonce`：keystore 签的就是这个 nonce，不另加密钥），商店只认签了的、自己账号的（`licence.Seen`），记下 `seen`；商店没收到的，手机以后每次同步都再带。别的手机同步时 `seen` 已经不是 0，就不再通知，所以每个账号一次。应用收到 `store.update` `{transaction, original, product, kind: "subscription", quantity: 1, status: "price", rise: {old, new, old_period_days, new_period_days, from, at}}`（没有收据，`transaction` 是订阅最新一期的；每台手机一次），应用 `store.finish` 它。「订阅」页在那个订阅下面多一行：「涨价：新价，每 N 天，哪天起」，自动续费的还写着「现为原价，每 N 天；在哪天前取消续费就不多付」，带「取消续费」（和订阅那一行的一样）；`store.sync` 的订阅带着 `rise`。续费的价格是商品现在的价格，但不超过上一期付的，或通知到了手机满 7 天（`licence.PriceNoticeDelay`）的涨价：`from` 是 `seen`（还没显示过的按现在算）加 7 天以后的第一个续费日，在那之前续的照原价；哪台手机都没显示过的一直照原价。按新价续了以后这条不再列。不自动续费的（没签约、取消了、改了周期），`from` 就是这一期的末尾：再买按新价。降价不记通知，下一期就按低的价扣。**未实现**：涨价要订阅者同意（比如涨过 50% 或一期多 10 元的要用户在手机上点同意，不同意就在期末结束；待定）。
- 离线时：系统按商店签的日期判断订阅还算不算（收据的 `expires`、`grace`，同步来的订阅状态：取消了的、不再续的只到 `expires`，结束了的到结束的时间），比的时间是手机的钟，但不早于最近一次同步时商店签的时间（手机的钟往回拨没用）；没有用安全时钟或 TEE。所以没网时过了期再过宽限期，`store.purchases` 就不再列它；在别的手机上取消、这台没同步过的，最多多算一段宽限期。**未实现**：家庭共享、兑换码、沙盒账号、真的付款机构的代扣（现在只有模拟的）。
- 付款页上没付就离开（像 StoreKit 的交易观察者）：付款页写着订单留到几点；按返回键时系统再问一次商店，已经付了的照常答这次购买，订单过期或关了的报「没有付款」，别的订单留着、`store.buy` 答 `pending`。系统把留着的订单记在手机上（至多 20 笔，只问登录着的账号的），这些时候问商店付了没有：每次和商店同步以后（`store.purchases`、`store.sync`，商店应用每 6 小时的任务也同步），有这样订单的应用启动时，订单还可能付的时候每 30 秒（到过期后 5 分钟）。付了的（比如用户在付款机构自己的应用里付的）系统收下收据和使用许可，作为 `store.update` 事件交给应用：应用在运行就马上发，没运行就在下次启动时发，系统重启以后也一样；每次启动都再发，直到应用 `store.finish` 它（消耗型给了货、别的记下了以后）。同步时商店不再列的（退了款、消耗型 3 天没确认退掉了的）不再发。过期或关了的订单拿掉，商店应用的「已购项目」写着它没付款、什么时候过期或关的（留一周）；还开着的写着等付款到几点。商店后台：付款机构说付了时马上给货（模拟的付款机构收款时就通知商店，像真的回调），同步时问一遍账号还开着的订单；过了时间没付的订单是 `expired`（模拟的付款码 15 分钟过期）；同一个账号再买同一个应用或永久商品时，先关掉开着的那笔，那笔已经付了就答「已经买了：恢复购买」，所以付不了两次。**未实现**：真的付款机构的回调（现在只有模拟的）。
- 找家长买（2026-12-19，像 StoreKit 的 Ask to Buy、Google Play 的家长批准）：手机在未成年人模式下，超出家长每月免询问额度的购买先请家长同意（[19](19-core-apps.md) §1.2「找家长买」）。孩子在系统的页面上「问」了以后，`store.buy` 答 `{status: "pending", reason: "parent", order: "ask-…", product, kind, quantity, ref}`；应用不给货，写着在等家长（家长在这台手机上用家长 PIN 码同意或拒绝，至多等 72 小时），不必自己轮询。家长同意并付了，应用收到平常的 `store.update`（带收据和交易号，`order` 是这个请求号），照常给货、确认。家长拒绝的、72 小时没人回答的，`store.update` 是 `{status: "declined"` 或 `"expired", reason: "parent", order, product, kind, quantity, ref, ended}`，没有 `transaction` 和收据：应用不给货，告诉用户没买成，用 `store.finish` 带 `{transaction: <order>}` 确认。家长同意以后在付款页上离开的，订单留在商店：之后付了照上一条交给应用；过期或关了的也来一个这样的 `store.update`，`status: "expired"`、`reason: "payment"`，`order` 还是请求号（孩子不在场，应用要知道请求结束了；平常的订单过期不发，用户自己在付款页上看到了）。孩子再买同一个账号、应用和商品时，还在等的请求原样再答一次。旧版 `sdk.PurchaseUpdate`、`purchaseUpdate` 把没有 `transaction` 的更新当成没有，2026-12-19 起有 `order` 的也读出来。商店后台不知道这些请求：同意以后付的是一笔平常的订单（订单里带着未成年人标记，商店照样按每笔、每天的限额算）。
- Go SDK：`app.Products(ids, done)`、`app.Buy(product, quantity, ref, done)`、`app.Purchases(done)`、`app.FinishPurchase(transaction, done)`、`app.ManageSubscription(product, done)`，`sdk.PurchaseUpdate(name, value)` 从 `OnEvent` 收到的事件读出 `store.update` 的那次购买、续费、结束或涨价；TypeScript：`@kario/ui` 的 `products(ids?)`、`buy(product, {quantity, ref})`、`purchases()`、`finishPurchase(transaction)`、`manageSubscription(product?)`、`purchaseUpdate(name, value)`，类型 `StoreProduct`、`StorePurchase`、`StoreOrder`、`StoreSubscription`、`StoreRise`（`ui.d.ts`）。示例：`examples/gems`（宝石、金色主题和会员（订阅），没付的写着「还没付款」，`store.update` 给货后确认，涨价的记一行日志后确认，会员按「管理」打开商店的订阅页；教程 [34](34-app-tutorial.md) §7.3）。
- 单元测试 ✓（`licence` 的 `TestProductCheck`、`TestProductIn` 等、`appstore` 的 `TestOrderLeftOpen`、`TestProductReviewRefuses`、`TestProductReviewTakes`、`TestSubscriptionPriceRaiseNoticed`、`TestDeveloperListsProducts` 等、`storedev`、`shell` 的 `TestLicensedFor`、`TestStoreRefusesMiniPrograms`、`TestPurchasePrompt`、`TestPaymentPageLeft`、`TestStoreOrderLeftOpen`、`TestStoreUpdateDroppedAtSync`、`TestStoreProductsInThePhonesLanguage` 等，找家长买的 `TestMinorBuyAnswersPendingWithoutAPIN`、`TestMinorPurchasePaysOnlyAfterTheParentsPIN`、`TestMinorPurchaseDeclined`、`TestMinorPurchaseExpires`、`TestMinorMonthLimit`，`sdk` 的 `TestStoreCalls`、`TestPurchaseUpdate`，`apps/store` 的 `TestOpenOrders`、`TestParentRequests`，`apps/settings` 的 `TestWellbeingPurchaseRequests`，`examples/gems` 的测试（家长拒绝时不给货、按 `order` 确认），`cmd/kario` 的 `TestRepoApps` 跑 `examples/gems` 的 `kario test`、`TestProductsAtStore` 对着商店后台的代码跑 `kario products`，`cmd/phone-pkg` 的 `TestProducts`；订阅：`appstore` 的 `TestSubscriptionRenewsAtPeriodEnd`、`TestRenewalFailsThenExpires`、`TestCancelStopsRenewal`、`TestSubscriptionExpiresWithoutRenewals`、`TestRenewalAskedAgain`，`licence` 的 `TestSubscriptionGrace`，`shell` 的 `TestSubscriptionExpiresOffline`、`TestSubscriptionUpdatesAtSync`、`TestStoreManageOpensSubscriptions`、`TestPurchasePromptRenews`，`apps/store` 的 `TestSubscriptionsPage`、`TestManageTarget`；涨价：`licence` 的 `TestPriceNotice`，`appstore` 的 `TestPriceRiseReachesPhonesOnce`、`TestPriceRiseRenewsAfterDelay`、`TestPriceDecreaseNoNotice`，`shell` 的 `TestPriceRiseNotifiedOnce`，`apps/store` 的 `TestPriceRiseLine`）；自测「付费应用和应用内购买」开发机上通过（2026-12-14），付款页没付就离开的那段见 [13](13-prototype.md) 的用例表；**未上真机**。

### 4.14 存储满了（[19](19-core-apps.md) §1.6）

应用的写因为手机的存储满了而失败时（`storage.flush()` reject、`db` 和 `cache` 的写、自己写的文件，错误是 `ENOSPC`、`No space left on device`、SQLite 的 `database or disk is full`），别把这段原文给用户看：调 `storage.full`，系统用用户的语言说存储满了、去哪儿腾空间。平台级别 2（2026-12-17）。

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `storage.full` | — | `{shown, text}`：`text` 是一句给人看的话：存储满了，只剩多少可用、共多少，去「设置 › 我的设备 › 存储」腾出空间再试；空间已经够了（用户或别的应用刚腾出来）时说又有空间了、请再试一次。`shown` 说系统已经弹了自己的框：应用在最前面、屏幕亮着、键盘没锁、上面没有别的系统框时，同一个应用一分钟内的第一次；框上「管理存储」打开设置的那一页。没弹框时应用把 `text` 写在原来写错误的地方（提示条、页面） | — |

- 系统收到时马上重读数据分区，状态栏的标记和「存储空间已满」的通知随之出来，不等每 30 秒一次的检查。
- 没存下的东西留着，下次再存（日历把日程留在内存里，下一次改动全部重写）。别的失败照旧：应用自己的上限（`storage` 的 1 MB、`db` 的上限、`cache.limit`，都是 `RangeError`）不算存储满了。
- Go SDK：`sdk.StorageFull(err)` 说 `err` 是不是存储满了（`errors.Is` 认 `ENOSPC` 和配额下的 `EDQUOT`；系统替应用写的能力，比如 `contacts.save`、`sms.draft`，存不下时是 `*sdk.CallError`，它的 `Reason` 是 Shell 的错误原文，里面有 `no space left on device` 或 `disk quota exceeded`（不分大小写）也算，2026-12-18），`app.TellStorageFull()` 调这个能力（和 `Call` 一样等回答）。TypeScript：`@kario/ui` 的 `storageFull(err)`（`code` 是 `ENOSPC` 或 `EDQUOT`、SQLite 的 `errcode` 是 `SQLITE_FULL`，或者消息里有 `No space left on device`、`Disk quota exceeded`、`database or disk is full`；`RangeError` 不算）和 `tellStorageFull()`，类型 `StorageFullRes`（`ui.d.ts`）。旧系统回 `unknown capability "storage.full"`，这时照旧给原文（日历 `apps/calendar/src/main.ts` 的 `saveFailed` 就这样写），或者给自己的一句话（通讯录 `apps/contacts/main.go` 的 `notKept`）。
- `kario test`：`launch({ diskFull: true })` 或运行中 `app.diskFull = true` 让 `storage` 的写像磁盘满了那样失败（`storage.flush()` reject `storage: No space left on device`，什么也没写），`storage.full` 的回答由 `capabilities` 给（[34](34-app-tutorial.md) §9）。
- 用它的：日历、示例 `examples/notes`（`notSaved`）；2026-12-18 起还有通讯录（`notKept`）、短信的草稿（`draftNotKept`）、浏览器（`keep`）、示例 `examples/chat-sample`（`notSaved`，存储的写线程经 `whenFull` 告诉它）和 `examples/karioui-notes`（`notSaved`），照着写就抄它们（[19](19-core-apps.md) §1.6）。兼容测试的探针只在自己的「存储已满检查」里调它：`shell/cts.script` 的用例先让数据分区读作只剩 30 MB，按下这个检查，等系统的框出来再关掉，探针拿到的回答要有 `shown` 和那句话；自动跑的那串检查不调它，免得存储快满的机器上它的框接住后面的 OK 键、打开设置。它有回答由 `shell` 的 `TestEveryCapabilityAnswers` 管。
- 单元测试（`shell` 的 `TestStorageFullTells`、`sdk` 的 `TestStorageFull`、`cmd/kario` 的 `TestKarioUIStorageFull`、日历存储写满的用例、`examples/notes` 的 `TestNotSavedFullDisk`；2026-12-18 起还有通讯录的 `TestNotSavedStorageFull`、短信的 `TestDraftKeptStorageFull`、浏览器的 `TestStorageFullTold`、`examples/chat-sample` 的 `TestStoreFullTold`、`examples/karioui-notes` 的两个磁盘满的用例；都在旧代码上失败）✓，**未上真机**。

### 4.15 方向和计步（加速度计，[24](24-sku-framework.md) §8.6.2）

有加速度计的手机（参考机的 BMA400）上，应用能知道手机是怎么拿着的、读计步器数的步数。平台级别 2（2026-12-17）。

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `orientation.watch` | — | `{watching, orientation?, upright?}`（`ui.OrientationState`）：开始跟着方向，之后每次变了发 `orientation` 事件（§5），值也是这个。`orientation` 是现在的方向：`normal`（竖着拿，顶边朝上）、`left-up`（左边朝上）、`right-up`（右边朝上）、`bottom-up`（倒着拿）、`face-up`（屏幕朝上平放）、`face-down`（屏幕朝下）；`upright` 是最近一次竖着的那个方向（平放时还是平放前的）。刚开始还没读到时两个都没有，读到第一次就发事件 | —；只有前台应用 |
| `orientation.stop` | — | `{watching: false}`：不再跟着 | — |
| `steps.get` | — | `{steps, since}`（`ui.Steps`）：计步器从 `since`（Unix 秒）起数的步数；加速度计的计步器从开机数起（BMA400 的），模拟的从 Shell 启动数起 | `activity`（运行时权限，第一次用时问） |

- 只给前台应用：后台的应用调 `orientation.watch` 回 `orientation is for the app in front only`；跟着方向的应用到了后台，系统不再读、也不发事件（跟着的登记留着），回到前台时先发一次现在的方向（在后台时变了的）。屏幕熄了也不读。`orientation.stop`、应用结束都取消跟着；没有前台应用跟着时加速度计就不读了。
- 方向是系统按重力判断的：读数离 1 g 太远（摇着、走着时）不算，方向不变；屏幕平面和水平面的夹角大于 65° 算平放，小于 55° 才算竖起来，竖着时偏离一个方向 60° 以内不换，所以拿在手里斜着不会来回跳。轴的方向照安卓的（屏幕朝上平放时 z 是 +g），板子的设备树写了安装矩阵（`mount-matrix`）时系统先按它转。参考机上轴的正负和安装矩阵**未验证**。
- 计步只在加速度计自己带计步器时有（BMA400 有，内核的 `bma400` 驱动给 `in_steps_input`）；没有时回 `this phone has no step counter`，读不出来时回 `the step counter does not read`。
- 没有加速度计的手机（`sku.json` 没有 `accelerometer`：一加 6T 的传感器在 SLPI 后面，传感器程序的协议（[24](24-sku-framework.md) §8.6.1）现在只有光线和距离）上，三个能力都回 `this phone has no accelerometer`；应用照常用，照片不转、没有计步。开发机和 QEMU 上是模拟的加速度计，自测的 `accel tilt` 设它朝哪边（[13](13-prototype.md)）。
- 系统自己用它：相机拍的照片按拍时的方向转正了再存（[19](19-core-apps.md) §2），图片应用看照片时跟着方向（`image` 节点的 `turn`，§3），设置 › 显示与亮度的「抬起唤醒」（[28](28-battery.md) §14）。
- Go SDK：`app.Go(ui.CapOrientationWatch, nil, &st, done)`，事件在 `OnEvent` 里（`ui.EventOrientation`，值是 `ui.OrientationState` 的 JSON），转多少用 `ui.OrientationTurn(st.Upright)`；TypeScript：`call("orientation.watch")`、`on("event")` 里 `name` 是 `"orientation"`，类型 `OrientationState`、`Steps`（`ui.d.ts`）。KarioUI 的 `Image` 还没有 `turn` 属性（**未实现**），TypeScript 应用直接写节点的 `turn`。
- 单元测试 ✓（`hal/sensor` 的 `TestOpenAccel`、`TestOrientationOf`、`TestMotionSteps`、`TestSimAccel`，`shell` 的 `TestOrientationWatch`、`TestStepsGet`、`TestLiftToWake`、`TestAccelerometerFromSKU`、`TestTurnPhoto`、`TestPhotoImageTurned`，图片的 `TestPhotoFollowsOrientation`，设置的 `TestLiftToWakeRow`，`cts/probe` 的 `TestOrientationCheck`）；自测「抬起唤醒」「方向」（[13](13-prototype.md)）；**未上真机**。

### 4.16 朗读（系统的语音服务，[19](19-core-apps.md) §1.4）

前台应用请系统把一段文字读出来，比如一条短信：走屏幕阅读器用的同一个语音服务（phone-audiod 的 `speech.*`，[20](20-audio.md) §11），用系统语言、屏幕阅读器的语速和声音，发信人的名字先读。应用拿不到音频设备，也不用什么权限：它只是请系统说话，和屏幕阅读器的输出在同一层。平台级别 2（2026-12-18）。

| 能力 | 参数 | 结果 | 权限 |
|------|------|------|------|
| `speech.say` | `{from?, text}`（`ui.SpeechArgs`） | `{ms}`（`ui.SpeechRes`）：大约读多久（毫秒）。先停掉自己之前在读的，再读「`from`：`text`」（`from` 是空的就只读 `text`）；读完了发 `speech` 事件 `done`，被打断发 `stopped`（§5） | — |
| `speech.stop` | — | `{stopped}`：停掉自己在读的（`false`：没有在读的），不发事件 | — |

- 只给前台应用：后台的应用调 `speech.say` 回 `reading aloud is for the app in front only`；文字是空的回 `nothing to read aloud`；超过 2000 个字的只读前面的（和屏幕阅读器一样，`tts.MaxRunes`）。
- 通话中、来电响铃时什么都不读，回 `nothing is read aloud during a call`；正在读的时候来了电话或者拨出去，系统马上停掉它。
- 一段朗读属于开始它的那一页：在那一页上按返回键只停下朗读（页面不退，这一下返回键就用掉了），再按才退出；那一页不在最上面了（推了新页、换成别的页、退出了）或者应用到了后台，系统停掉它；系统的菜单、对话框盖在上面不停。屏幕阅读器马上要说的话（新页面、焦点）也打断它，另一个应用或者通知中心开始朗读也一样。除了 `speech.stop` 自己停的，应用都收到 `speech` 事件 `stopped`。
- 什么时候算读完听引擎的：到了估计的时候系统问语音服务还在不在读这一句，读完了才发 `done`。现在的引擎是模拟的（没有声音，只记日志、按屏幕阅读器的语速算时间，[19](19-core-apps.md) §1.4），所以手机上还**听不到**声音。
- 屏幕阅读器还没有语速、声音的设置；朗读和它用同一个引擎、同样的语速，以后有了设置两边一起变。
- 系统自己用它：通知中心里短信通知的「朗读」，短信应用会话的「选项 › 朗读」（[19](19-core-apps.md) §1 的短信、§1.4）。
- Go SDK：`app.Go(ui.CapSpeechSay, ui.SpeechArgs{From: name, Text: text}, &res, done)`，事件在 `OnEvent` 里（`ui.EventSpeech`，值是 `ui.SpeechDone` 或 `ui.SpeechStopped`）；TypeScript：`call("speech.say", {from, text})`、`on("event")` 里 `name` 是 `"speech"`，类型 `SpeechArgs`、`SpeechRes`（`ui.d.ts`）。
- 单元测试 ✓（`shell` 的 `TestReadAloud`、`TestReadAloudNotInCall`、`TestReadAloudNotification`，短信的 `TestReadAloud`、`TestReadAloudNumber`）；自测「老人的一天（九宫格）：读短信、听短信、回一个字」（[13](13-prototype.md)）。**没在真机上试过**。

## 5. 事件（`event`）

| 名称 | 值 | 什么时候 |
|------|----|----------|
| `time.zone` | 新时区的 IANA 名称 | 时区变了；SDK 已经把它设进 `TZ`（Go 的 SDK 是 `sdk.Now`、`sdk.Zone`），应用重画显示时间的地方就行 |
| `time.clock` | 系统的钟比机器的快多少毫秒（慢为负，回到机器的钟时是 `0`） | 只有自测会拨钟（`timeshift`、`clock-at`）；SDK 的钟（Go 的 `sdk.Now`、JavaScript 的 `Date`）已经跟上，应用重画显示时刻和日期的地方就行（时钟、日历这样做）。真的过了半夜没有事件：显示「今天」的应用自己定时到半夜（`setTimeout` 的钟在手机睡着时停着，`focus` 的 `gained` 时再看一次；日历这样做） |
| `open` | 深链接，同 `start` 的参数 | 应用已在运行，又被要求打开某处（如待机时按数字，电话应用收到 `dial:<号码>`） |
| `push` | `{id, kind, data, sent, notified, collapse_id}` | 推送的数据部分；系统可能为此把冻结的应用恢复几秒，或在后台启动它。`notified` 为 true 表示系统已经显示了这条推送的通知（应用在前台、或用户关了它的通知时系统不显示），应用就不要再发自己的通知 |
| `push.key_changed` | — | 设备解锁或重新上锁，密钥服务清空了全部应用密钥：推送密钥是新的，旧公钥加密的数据解不开。用了端到端加密推送的应用要重新 `push.key`，把新公钥交给自己的服务器。冻结的应用会为此恢复几秒，没在运行的不会被启动（它们启动时本来就取钥） |
| `focus` | `lost` / `gained` | 系统的菜单或对话框盖到应用的页面上、或者息屏了（`lost`），按键又归应用了（`gained`）；对应安卓的 `onWindowFocusChanged`。应用还在前台，生命周期不变；游戏在 `lost` 时暂停（贪吃蛇就这样做） |
| `audio` | 流的状态 `{id, state, pos_ms, …}` | 自己的流变化（播完是 `ended`） |
| `media` | `next` / `previous` | 用户按了媒体键（耳机线控、键盘），发给正在播放的应用；播放 / 暂停由系统直接处理 |
| `settings` | `{key, value}` | 用户在「设置 › 应用 › 应用设置」里改了这个应用声明的设置 |
| `web` | `{screen, node, url, title, loading, can_back, can_forward, zoom}` | 自己的网页节点的状态变了（打开了新页面、加载完、缩放） |
| `video` | 播放器的状态（同 `video.control` 的结果，可以有 `need`） | 自己交给系统的视频（§4.6「应用自己的视频」）开始缓冲、又放起来、要的字节变了、放完或失败 |
| `alarm.fire` | 闹钟编号 | 自己的闹钟响了（系统已经显示全屏闹钟） |
| `notify.fired` | `{id, missed}` | 自己的一条定时通知刚由系统显示（`missed`：关机期间错过的）；只发给正在运行的应用（冻结的解冻后读到），不为它唤醒、启动应用（§4.4） |
| `job` | 任务编号 | 后台定时任务到期（§4.7）；应用可能刚被唤醒，几秒后会再次冻结 |
| `keepalive` | `beat` / `data` / `closed` / `lost` | 自己的连接（§4.7 的 `net.keepalive`）：该发心跳了（应用被解冻 2 秒）、连接上来了数据（解冻 3 秒，应用自己去读）、服务器关了连接（连接已经没了，要的话再 `net.keepalive`）、重启了的系统没能接过它那份套接字（连接也许还通，但系统不再替它看着、为它唤醒：再 `net.keepalive`，旧的自己关掉）；`lost` 的文字说为什么：`full`（系统存套接字的地方没有它的位置，别的应用更近用过自己的连接，[28](28-battery.md) §8）、`dropped`（没带过来）、`unsaved`（没有存下的心跳安排） |
| `job.stop` | `{id, reason}` | 正在跑的后台任务要的网络或电源没了：`reason` 是 `metered`（要不计费网络的任务换到了移动数据或按流量计费的 Wi-Fi）、`blocked`（要网络的任务换到了移动数据，而应用的移动数据在后台被挡住）、`offline`（没网了）或 `unplugged`（`charging` 的任务，电源拔掉了，或者太弱、充不进电）；应用停下手里的活、记好进度，几秒后系统结束这次运行，网络或电源回来后重跑（§4.7） |
| `net.state` | `net.state` 的结果，事件里可以多一个 `moved` | 应用的移动数据被挡住或放开了（关了后台数据的应用离开、回到屏幕，它自己的上限用完、调高，流量节省开关，应用权限改成只用 Wi-Fi），`offline` 变了，或者手机换了网络（`moved`）；应用启动时没有网络，或者解冻时错过了这些，也马上收到一个（启动时的那个紧跟着 `start`，它的值 `start` 的 `net` 里已经带着，§2）；只发给有 `net` 权限、在运行、没被冻结的应用（§4.7）。TypeScript 的运行时（kario-jsrt 和 Node 的）先读它的 `offline`、`moved`（§9.4 的「网络不在」），再照样交给应用。两个字段都可以没有：旧的 Shell 不发，在换网络时也不发事件，新的运行时就当网络一直在，和以前一样；旧的运行时把它们原样交给应用 |
| `sms` | 短信 | 收到短信，或发出的短信状态变了（`state`：`sending` / `sent` / `delivered` / `failed`，同一个 `id`），或短信被删、被标为已读（值为 `{}`）（`sms` 权限） |
| `contacts` | — | 通讯录变了（别的应用经系统确认写入、蓝牙收到的名片加进来了），要显示联系人的重新 `contacts.list`（`contacts` 权限，只发给正在运行的应用） |
| `tel.call` / `tel.open` / `tel.ussd` | 通话 / 通话编号 / 网络主动发来的 USSD（`{state, text}`，同 `tel.ussd` 的结果，§4.2） | 电话应用专用 |
| `tel.log` | — | 电话应用专用：telephonyd（重启后、开机时）又应答了，重新 `tel.log`：它不在时读通话记录失败（[19](19-core-apps.md) §5） |
| `call.resume` | 通话编号 | 用户从系统菜单「返回通话」 |
| `call.ended` | 通话编号；消息的 `text` 是给用户看的原因 | 应用的通话（`media.call.start`）不是应用自己结束的：承载它的媒体服务走了（崩溃、重启）。应用关掉通话页、告诉用户；再 `media.call.end` 它会失败。Go 应用用 `OnEventText` 读原因（聊天示例写「通话断了：媒体服务停止了」） |
| `call.hint` | 文字（空是没有） | 电话应用专用：这台手机上怎么挂断、触摸现在能不能用，一行一条，通话界面写在「挂断」下面（[19](19-core-apps.md) §5.6） |
| `nfc.apdu` | `{session, card, aid, apdu}` | 读卡器对自己的卡发来一条命令（十六进制），用 `nfc.reply` 回答（§4.11，`nfc` 权限） |
| `nfc.deactivated` | `{session, card, reason}` | 读卡器用完了这张卡：`reason` 是 `link_loss`（场没了、休眠或 DESELECT）或 `deselected`（选了别的 AID）（§4.11，`nfc` 权限） |
| `nfc.transaction` | `{card, reader, aid, data, at, clock_set}`（`ui.NFCTransaction`；`reader` 是 `eSE1` 或 `SIM1`，`aid`、`data` 是十六进制；可选的 `at` 是系统听到它的时间，Unix 毫秒，`clock_set` 说那时时钟设好了没有） | 安全芯片里自己的 `se` 卡的 applet 替读卡器做完一笔（扣了款），芯片报给系统（`EVT_TRANSACTION`）；`data` 是 applet 自己的数据（示范钱包是 `C2 08` 加 4 字节扣的钱、4 字节余额），没有时是空串。只在芯片的访问规则让应用收时发；没在运行的应用不为它启动，下次启动或回到前台时收到，至多留 32 条（§4.11.1，`nfc` 权限；平台级别 2，旧系统不发） |
| `nfc.state` | — | 卡包专用：phone-nfcd（重启后、开机时）又应答了，重新 `nfc.state`：它不在时读卡失败（[30](30-nfc.md) §5） |
| `store.update` | 一次购买（同 `store.buy` 付了以后的结果，带收据） | `store.buy` 答了 `pending` 以后用户才付了款、订阅续了一期（新的 `transaction`，同一个 `original`）、结束了（`status: "expired"`，没有收据）或要涨价（`status: "price"`，没有收据，`rise` 写着原价、新价和从哪天起）；或者没买成：家长拒绝了、没人付款或没人回答过期了（`status: "declined"` 或 `"expired"`，`order` 是 `store.buy` 答的那个，没有 `transaction` 和收据，应用不给货，用 `store.finish` 带 `{transaction: <order>}` 确认）（§4.13）：应用在运行就马上发，没运行就在下次启动时发，每次启动都再发，直到应用 `store.finish` 它。Go：`sdk.PurchaseUpdate`；TypeScript：`purchaseUpdate`（`purchase` 权限；旧系统不发） |
| `location` | 一次定位（同 `location.get` 的结果） | 自己的持续定位有了新的位置（§4.7，只在前台） |
| `orientation` | `{watching, orientation, upright}`（`ui.OrientationState`） | 跟着方向的前台应用（§4.15 的 `orientation.watch`）：手机换了拿法，或者应用回到前台（平台级别 2；旧系统不发） |
| `speech` | `done` / `stopped` | 自己的朗读（§4.16 的 `speech.say`）读完了，或者被打断了：在那一页按了返回键、那一页或应用离开了前台、来了电话、屏幕阅读器或别的朗读插了进来（平台级别 2；旧系统不发） |
| `location.off` | — | 用户在系统设置里关掉了位置；持续定位留着，不再发，打开后接着发（§4.7） |
| `location.stopped` | — | 用户在系统的通知里停了应用的后台定位；持续定位留着，不再发，后台的请求被拒，应用回到前台后接着发（§4.7） |
| `stopping` | — | 系统马上要在后台结束这个应用（内存不够时的低内存清理，[17](17-app-sandbox.md) §5.1）：这是它收到的最后一条消息，紧跟着就是连接结束，1 秒后还在就被强杀。SDK 先把事件交给应用，再向它要一次状态（Go 的 `OnSave`、TypeScript 的 `save`），等它存的东西写完后发出；下次打开时 `start` 把它带回来，所以离开前台以后在后台变了的（推送、后台任务、保活连接上来的消息）也回得来。应用在这里只做马上做得完的事，比如把只放在内存里的东西 `storage.set` 进去或者用 `db` 写进数据库（进程等这些落盘才退出，状态也等它们落盘才发）；要联网、要等回答的来不及。C SDK 只把事件交给应用，状态由应用自己发。旧的 Shell 不发；旧的应用不认识，忽略（§2.1），照旧只读到连接结束。内核的 OOM 杀手结束应用时不先说。示例：`examples/keepalive-ts`。开发机 ✓（`sdk`、`jsrt`、`shell` 的测试，[17](17-app-sandbox.md) §5.1），**未上真机** |
| `view` | `{screen, first, last}`（`ui.ViewState`） | 带 `view` 的页面（§3）是前台应用最上面的一页、上面看得见的节点变了：`first`、`last` 是看得见的第一个和最后一个有 `id` 的节点（按 `body` 的顺序，露出一部分也算，两者之间的都看得见；一个都没有时是空串）。看得见的是什么：渲染器就是屏幕时（`kms`）照它排好的那一帧（`layout` 的 `offset`、`area` 和每个节点的 `y`、`h`，宫格按行，手指拖动时按拖到的位置，[23](23-renderer-protocol.md) §3），否则照文本界面的排版。变了以后等 100 毫秒（`ui.ViewEveryMS`）再发那时的样子，应用已经知道的不再发，所以按住方向键滚动时一秒至多十次。新打开的页面（`push`、`replace`、`reset`）总有一次，`update` 只在看得见的变了时才有。只发给前台、没被冻结的应用：冻结时到期的只留最新的，解冻时发。Go：`App.OnView`（`sdk.ViewEvent`，代替 `OnEvent`）；TypeScript：`on("event")` 里 `name` 是 `"view"`，`JSON.parse(value)` 是 `ViewState`（`ui.d.ts`）；KarioUI：事件说的那一页的 `View.onView(first, last)`（按它最近一次画出来的样子），返回以后、它的 Promise 落定以后都重画页面，和动作一样；那一页已经不在栈里、或者没有 `onView` 时谁也不给，`AppConfig.onEvent` 从来收不到 `view`。开发机上 ✓（`shell` 的 `TestViewEventWhenScrolled`、`TestNoViewEventWithoutView`、`TestViewEventsUnderKeyRepeat`、`TestViewEventForANewPage`、`TestViewEventWhileFrozen`、`TestViewFromTheRenderersLayout`，`sdk` 的 `TestViewEvent`，`jsrt` 的 `TestKarioUIOnView`、`TestNodeKarioUIOnView`（KarioUI，两种引擎），`cmd/kario` 的 `TestKarioUIViewScreen`，聊天示例的 `TestEarlierMessagesWhenTheTopShows`，自测「聊天示例：长会话……往上翻」），**未上真机**（按 phone-paint 的排版算的那一路只在单元测试里走过） |

## 6. 权限与后台

| 类别 | 权限 | 说明 |
|------|------|------|
| 运行时（第一次使用时询问，用户可在设置里撤销） | `camera`、`microphone`、`contacts`、`photos`、`location`、`nfc_reader`（读贴在手机上的 NFC 卡）、`activity`（读计步器的步数，§4.15）、`location_background`（后台也拿位置：不和位置一起问，应用之后用 `location.background` 另弹一个框问，或由用户在设置里给） | 授权框由系统画，应用无法仿冒；商店安装的应用 90 天没打开，这些授权由系统收回，下次再问；`location` 的授权框可选精确或大致位置，之后也可在「设置 › 隐私与安全 › 位置」「设置 › 隐私与安全 › 应用权限」里改（§4.7） |
| 声明即有 | `keystore`、`attest`、`notifications`、`voip`、`net`、`phone`、`sms`、`nfc`、`secure_element`（经 `se.*` 用清单 `se_aids` 里的安全芯片 applet，§4.11.1）、`keepalive`（冻结时保留自己的一条连接，要同时声明 `net`）、`purchase`（应用内购买，§4.13；安装确认和商店详情页的权限里写着「应用内购买」） | 商店自动审核只拒绝 `system`、`install` 和预先授权，新应用和多要权限的更新进人工审核；`keepalive` 要在 `purposes` 里写用途，有它的应用**每个版本**都进人工审核（它花的是整机的待机）；`phone`、`sms` 也不让商店应用自己打电话、发短信：每次都由系统请用户确认（§4.2）。运行时权限要在清单的 `purposes` 里写明用途，授权框里显示，审核台核对 |
| 仅系统应用 | `system`、`install`（应用商店） | 安装器拒绝声明了它们的包；已安装的应用即使声明了也拿不到 |

**设备认证认得出是同一台手机**：声明了 `attest` 的应用和它的服务器，从 `attest.get`（§4.1）拿到的设备号（`device_id`）、设备公钥和设备证书，和别的每个声明了 `attest` 的应用拿到的一样；卸载重装不变，恢复出厂设置也不变（出厂身份留下：[31](31-lock-and-biometrics.md) §11.3、[43](43-phone-partitions.md) §8.6）。所以几个应用的服务器把收到的认证凑在一起，就认得出这是同一台手机。安卓不给普通应用这样的标识：认证证书是一批手机共用的（至少十万台），或者远程发放、定期更换；设备标识（IMEI、序列号）的认证只给有特权的系统应用。Kario 今天在技术上不拦，靠商店的规则：不许拿认证里的设备号跨应用认出用户（[33](33-app-guidelines.md) §4.1）。让每个应用拿到各自的认证身份（信任服务按应用或按批发的中间证书）在计划里，**未实现**。

后台规则（[17](17-app-sandbox.md) §5）：
- 离开前台 10 秒后进程被暂停（冻结）。
- 内存紧张时系统可能结束后台的应用（不算崩溃）。用户回来时它在原来的页面上：系统先显示原来的页面，新进程启动时收到它最后交上来的 `state`（离开前台时交一次，结束之前系统发 `stopping` 事件再要一次，§5；Go SDK：`OnSave` 返回要存的东西，`Restore` 读回来），照着重建页面；屏幕 ID 不变的页面，输入框里没发出的字和焦点由系统还原。
- 例外：`voip` 后台模式；正在播放的 `audio` 模式；「始终允许」位置、正在持续定位的 `location` 模式；通话中；来电在系统的来电界面上响铃时（最多 60 秒，§3）。有 `keepalive` 权限的应用照样冻结，只是它的一条连接还在（§4.7 的 `net.keepalive`）。
- 要在后台收消息，请用推送（合作方的接入步骤在 [21](21-push.md) §8.1）：只带标题、正文的推送由系统显示，不唤醒应用；带数据的推送按预算短暂唤醒应用（每个应用每小时最多 20 次）。服务器发推送时带 `collapse_id`，同一个键的新推送会替换还没送到的旧推送和它的通知（未读数、比分这类只要最新值的内容）。
- 推送在后台启动应用时（应用没在运行；或者正在启动，还没交出第一个页面；或者旧进程正在结束），唤醒从应用就绪（交出第一个页面）时算起，不从进程启动时算：应用总能在就绪后收到这条推送，有完整的一段唤醒处理它（数据推送 3 秒，VoIP 推送 10 秒），然后才被冻结。启动期间不冻结，但最多等 20 秒：20 秒还没就绪算后台启动失败，进程被冻结，推送留着；下一条推送或别的唤醒解冻它时，再等 20 秒。一条推送仍只占每小时 20 次里的一次。后台任务、通知动作、NFC、日历导入这些在后台启动应用的事件也一样。以前唤醒从进程启动时算：手机忙、启动比唤醒还长时，应用刚就绪就被冻结，推送没来得及处理（夜间第 127 轮的 QEMU 自测里，聊天示例启动 3.49 秒后才就绪，10 毫秒后就被冻结，「聊天示例：长会话……」等不到推送来的第 60 条）。另外，旧进程在结束的宽限期里还说了 hello，留给下一个进程的推送就交给了这个马上要结束的进程，推送丢了；现在要结束的进程说了 hello 也不算启动完成，推送等下一个进程（2026-12-17；单元测试 `TestAPushThatStartsAnAppWakesItOnceReady` 覆盖以上三种情况，`TestAVoIPPushThatStartsAnAppCountsItsDeadlineFromReady` 覆盖 VoIP 期限，两个都在以前的代码上失败；`TestBackgroundStartFrozenWhenNeverReady` 覆盖 20 秒上限；QEMU 自测见 [40](40-testing.md) §6）。开发机 ✓，QEMU ✓，**未上真机**。
- VoIP 推送唤醒应用后，应用要在 10 秒内报告来电（`kind: "call"` 的通知；推送在后台启动应用时，从应用就绪算起；20 秒没就绪的照旧算没报告）；24 小时内 3 次没报告，之后的 VoIP 推送按普通数据推送处理。以前这 10 秒从推送到达时算，启动慢于 10 秒的应用会为还没收到的来电记一次没报告。
- 推送带 `priority: "normal"` 时，数据不立刻唤醒冻结的应用，等应用因为别的原因醒来（回到前台、别的唤醒）时一起交付，最迟 15 分钟后系统统一唤醒一次。
- 应用在通话中（VoIP 或电话）开的音频流和录音都算「通话」类别：通话时有优先权，离开前台也不会被停（[20](20-audio.md)）。
- 通知：每个应用每分钟最多 5 条带横幅和提示音，超出的只进通知中心；时钟往回调过（用户改了时间、网络校时），记下的时刻比现在还晚的横幅不算（不然要等时钟走回那里才再有横幅）；通知中心每个应用最多留 24 条，最旧的先删（你的应用的来电留下的系统的「未接来电」通知也算你的应用的，§3；系统点名你的应用在后台耗电的通知也是，2026-12-16，[28](28-battery.md) §3：以前它算系统的，25 个应用被点名就把系统自己的通知挤出通知中心，一分钟里 5 个应用被点名系统的通知就没了横幅，应用卸载了这条通知还在；单元测试 `TestBackgroundCPUNoticesCountAsTheirApps`，在以前的代码上失败）。系统以自己的应用的名义发的通知也照这两条：电话的未接来电、短信应用的短信通知和「有短信等着收」、网页下载完成或失败的通知（算显示网页的那个应用的）。以前它们不受限制，每条都留在通知中心、每条都弹横幅，而短信谁都能发、网页能用任意文件名开始下载，一阵短信或下载就让通知中心无限变长、横幅不停（2026-12-16，单元测试 `TestSystemAppNoticesKeptWithinLimits`，在以前的代码上失败）。横幅停 4 秒；这期间通知先离开了通知中心（用户打开、清掉它或用了它的动作，系统撤回它，比如它说的短信删了；同一个 ID 的新通知顶掉它时，新的带不带横幅照上面的配额），横幅跟着走，不盖在它打开的页面上（夜间第 349 轮以前，从通知打开的短信会话顶上还压着这条短信的横幅）。用户可以在「设置 › 隐私与安全 › 应用权限」里关掉一个应用的通知（`notifications` 和网络一样只有「允许」「关闭」两档），关掉后它的通知直接丢弃，来电不受影响（来电有自己的限制：一分钟最多响 10 次，§3）。网页下载完成或失败的通知算显示网页的那个应用的，也照这一条：用户关了它的通知，或者安装的应用（不在系统镜像里的）没声明 `notifications`，就不发这些通知；下完时的提示照旧，下载失败改用提示说；系统自己的应用照旧发（浏览器没声明这项权限）。以前它们照样进通知中心、弹横幅，关了通知的应用、没声明通知权限的应用里的网页也能用任意文件名往通知中心写字（2026-12-16，单元测试 `TestDownloadNoticesFollowTheAppsNotifications`，在以前的代码上失败）。定时通知（§4.4）到点时也照这些规则显示：在横幅的配额里，用户关了就不显示。
- 通知上的动作（快捷回复）：通知中心里选中应用的动作，系统在后台把它交给应用（冻结的先解冻，不在运行的在后台启动，不占推送的唤醒预算），然后清掉这条通知。
- 要定时同步，请用后台任务（§4.7），它和推送共用同一份唤醒预算。
- 参考聊天示例的做法（[21](21-push.md) §4）：不常驻；上线时把推送令牌交给自己的服务器；对方的消息作为「通知 + 数据」推送下来，并带会话 `thread`；来电用 VoIP 推送。
- TypeScript 应用的写法：教程 [34](34-app-tutorial.md) §7.1（推送）、§7.2（后台任务），示例 `examples/karioui-notes`。

## 7. 文件与共享内存（fd 传递）

有些能力的回复会附带打开的文件，消息的 `fds` 字段写明有几个：

| 能力 | 附带的文件 | 你能做什么 |
|------|------------|------------|
| `audio.stream`、`audio.record` | 一块 memfd，48 kHz 单声道 16 位的环形缓冲区，大小已经封住 | 映射后读写样本；格式见 `audio/ring.go`，Go SDK 是 `app.GoAudio`，TypeScript 是结果的 `ring`（§9.2） |
| `media.pick` | 选中照片的只读文件（PNG 或 JPEG，看条目的 `mime`） | 读取、上传；写不了，也接触不到相册里的其他文件。Go SDK 是 `app.CallFile`，TypeScript 是结果的 `files[0]`（§9.2） |
| `file.pick`、`file.open` | 用户选的、或交给过这个应用的那个文件，只读（§4.9） | 同上 |
| `net.keepalive` | 系统替应用连好的 TCP 套接字（§4.7） | 用自己的协议（TLS 在内）收发；Go SDK 是 `app.CallFile` 加 `net.FileConn`。系统手里另有一份，只看有没有数据、不读；Go 的 `FileConn` 会打开 TCP keep-alive，请关掉（`SetKeepAlive(false)`），冻结时系统也会关掉。TypeScript 应用的由运行时收下，给保活的 WebSocket 用（§9.4） |

规则：
- **不限制每次只能带一个 fd。** 一条消息最多带 8 个，这只是防止单条消息过大的上限。真正要管住的是下面几条：
- **接收**：文件随它那条消息的第一个字节到达，所以整行到了，它的文件就都到了；消息的 `fds` 写几个，就按到达的顺序取几个。Go SDK（`wire` 的 `TakeFiles`）、C SDK（`phoneui_fds` / `phoneui_take_fd`，没取走的在下一条消息时关掉）、kario-jsrt 都这样取；没有消息认领的文件至多留 32 个，多的关掉。
- **方向**：文件从系统流向应用，只有两个例外：`image.put`（应用自己的图片）和 `video.open`（应用自己的视频）的请求带 `fds: 1`、正好带着一个文件时，系统收下它，只读（必须是普通文件：memfd 或应用自己打开的文件，§4.6）；图片读完就关，视频交给媒体服务（phone-mediad）以后 Shell 就关掉自己的那份。别的消息带来的文件（`fds` 写几个就拿几个）立即关闭，一个请求带了两个也是；还没被消息拿走的文件系统至多留 4 个（`shell/guard.go` 的 `appMaxFiles`），再来的立即关闭，所以应用没法用塞 fd 的方式耗尽系统的文件描述符表（2026-12-04 以前应用发来的一律立即关闭）。
- **应用这边怎么交**：系统拿到的是自己的一份描述符，应用手里的那份照旧是它的（用完自己关）。Go SDK：`app.GoFiles`、`app.CallWithFile`。C SDK：`phoneui_call_fds(ui, cap, args, fds, n, &res, &err)`（替应用写上 `fds`）、`phoneui_send_fds`，至多 8 个。TypeScript：`call(cap, args, { files: [KarioFile, …] })`（`CallOptions`，至多 8 个）：kario-jsrt 先复制每个文件的描述符（参数里的 getter 在复制之前跑完，关掉了的文件当场抛 `TypeError`），经 C SDK 发出就关掉复制的那份；Node 下（`kario run`）经 `kario-native.node` 的 `uiSend` 发（Node 自己的套接字发不了描述符），没有它（没有 C 编译器）时调用 reject 并写明原因，`kario test` 的假系统把交来文件的字节记在 `app.calls` 那一项的 `files` 里。交出去的文件还是应用的 `KarioFile`，照样算在 64 个里（§9.2），交的时候不另占。`options` 不对（不是对象、`files` 不是 `KarioFile` 的数组、超过 8 个、文件已经关掉）时 `call` 当场抛 `TypeError`，什么都不发。测试用的另一个主版本还在等 `start` 时（`PHONE_UI_TEST_FORMS`，§2.1），带文件的调用 reject（`call: files go with a call once the system has started the app`），不替应用留着描述符。验证：`jsrt` 的 `TestCacheSend`、`TestNodeCacheSend`（假系统收到的描述符是条目的字节、只读；应用的文件照样往下读、还开着；64 个的上限；每一种拒绝；描述符数回到原来的）、`TestNodeCacheSendWithoutAddon`、`TestProtoFilesBeforeStart`、`TestNodeProtoFilesBeforeStart`，`sdk/c/test_phoneui.c`，`shell` 的 `TestTSAppPictureFromCache`（§4.6）。开发机 ✓，**未上真机**。
- **数量**：每个应用最多同时开 4 路音频流，其中录音只能 1 路；系统服务另有总上限。应用进程自己的打开文件数受沙箱限制（1024）。
- **类型**：系统只发它自己验证过的对象，比如封住大小的 memfd、只读打开的文件。收到的一方也会再检查，比如环形缓冲区没封印就拒绝映射。

## 8. 沙箱里的限制

- 只能读写 `PHONE_DATA_DIR`。没有共享的 `/tmp`，临时文件放在 `$TMPDIR`（数据目录下）。
- 不能执行数据目录里的文件，也就是不能下载代码来运行。小程序请用宿主提供的 JS 运行时。TypeScript 应用的原生模块（§9.3）只从包里加载；Landlock 只管 `execve`，管不到原生代码把文件映射成可执行页，所以模块加载完以后 kario-jsrt 用 seccomp 封住可执行内存（§9.3）。
- 没有 `net` 权限就没有网络；有权限也不能监听端口。
- 看不到其他进程，不能调试别的进程，危险的系统调用被拦截。
- 内存上限 192 MB（不用交换），进程和线程合计最多 128 个。超过内存上限时，系统只结束你的应用，并提示用户「超出内存上限」；顶在上限上的 2 秒里，组里的任务一半以上的时间都在等内存（内核把你的程序页回收了又读回来），也一样结束（[17](17-app-sandbox.md) §5.4）。读文件占满的页缓存不算，内核会回收它。数据要及时存盘。Go 程序会收到 `GOMEMLIMIT=144MiB`，垃圾回收在硬上限之前就会加紧。
- 系统内存紧张时，先结束在后台的应用，最久没用的先结束；前台应用、通话中、正在后台播放的应用不会被选中。被结束的应用下次打开时冷启动，所以收到 `lifecycle: background` 时就要存盘。结束之前它还会收到 `stopping` 事件（§5），之后至多 1 秒：够把内存里的东西存下、交出状态。
- 一个页面最多 1000 个节点（`ui.MaxScreenNodes`），多的截掉；页面栈最多 32 层，再压入就替换栈顶。标题里有「系统」一词的页面（四种界面语言里的都算，比如西班牙语的「…del sistema」），系统会在前面加上应用名，应用冒充不了系统对话框；触摸屏上点一个值的那种行时系统画的菜单以这一行的名字为标题，名字里有这个词时前面也加上应用名（2026-12-16，`shell` 的 `TestChoicesTitleOfAnAppMarked`，改以前的代码上失败）；系统画的选项菜单和命令面板以选中那一行的名字作它的动作上面的分组标题，名字里有这个词时也加上应用名，应用的一行冒充不了系统自己的分组（同日，`TestOptionsGroupOfAnAppMarked`，改以前的代码上失败）。
- 有 `net` 权限的应用，用户可以在「设置 › 隐私与安全 › 应用权限 › 网络」里关掉它的网络：系统结束应用，下次在没有网络的环境里启动。
- 应用自己退出并且退出码不是 0（崩溃、panic、被信号结束）时，系统记下时间、原因和日志最后 20 行，「设置 › 应用崩溃记录」里能看到。系统停下它的不算：关机、重启、Shell 停下时结束的，请进程退出的信号（SIGTERM、SIGINT、SIGHUP）结束的；SIGKILL 和崩溃的信号（SIGSEGV、SIGABRT 等）照样算（[17](17-app-sandbox.md) §5.2）。系统停下应用时发 SIGTERM：Go SDK 的 `Run` 接住它、返回 nil，应用以 0 退出（2026-12-15 起），kario-jsrt 存完以后以 0 退出；自己接 SIGTERM 的应用也请以 0 退出。10 分钟内崩溃 3 次，系统暂时不在后台启动它（推送和后台任务留到用户打开它时再交付）。
- 离开前台约 10 秒后，整个应用连同子进程一起被冻结；在后台时 CPU 份额也比前台低。

### 8.1 中间件的健壮性

Shell 对每个应用都有一份限额：出了错或者有意捣乱的应用只拖慢、拖垮它自己，系统界面和别的应用照常响应，Shell 的内存有上限。超过限额的应用被放慢、被拒绝，或者被结束并留下写明原因的崩溃记录（「设置 › 应用崩溃记录」）。限额都是 `shell/guard.go` 等处的具名常量。

| 限额 | 值 | 超过时 |
|------|----|--------|
| 一条消息（一行） | 4 MB | 立即结束应用，崩溃记录「protocol violation: a message over 4 MB」。系统的回答也守这个上限：结果会让一行更长时拒绝，回 `the answer is over 4 MB`（`ui.ErrTooBig`，日志记下大小），应用接着跑；分页的版本（`media.list@2`）或者更窄的参数要得少一些（`shell` 的 `TestAnswerTooBig`）。SDK 发之前也先查自己的消息：一行（连换行）会超过 4 MB 的（比如很长的列表的页面）不发，应用接着跑。Go SDK：`Call`、`Go` 以 `the message is over 4 MB` 失败（`CallError`）；`Push`、`Replace`、`Update`、`Reset`、`Toast`、`Notify` 没有返回值，消息不发、记一行日志（`send push: the message is over 4 MB (N bytes)`），Shell 留着原来的页面。C SDK：`phoneui_send` 返回 -1、`errno` 为 `EMSGSIZE`，`phoneui_call` 返回 -1、`err` 为 `the message is over 4 MB`。kario-jsrt 和 Node：`reset`、`push`、`replace`、`update`、`toast`、`notify` 抛 `RangeError`（`push: the message is over 4 MB`），`call` 以 `the message is over 4 MB` reject。没发的页面不记进 SDK 留着的页面栈，`resync` 时也不重发（`sdk` 的 `TestMessageOverMaxLineNotSent`，`jsrt` 的 `TestSendLimit`、`TestNodeSendLimit`，`sdk/c` 的 `test_phoneui.c`；以前这样的消息照发，应用被结束），**未上真机** |
| 格式错误的行 | 每次运行 16 行 | 丢掉、记日志；到第 16 行结束应用，崩溃记录写明 |
| 消息速率 | 平均每秒 250 条，突发 500 条 | Shell 放慢读这个应用的套接字，应用自己的写会阻塞；记一行日志，`phone-shell --dump` 里计数 |
| 等事件循环处理的消息 | 8 份，每份 64 KB（每条至少算一份） | 停止读这个应用，等循环跟上：一个应用占不满系统的事件队列，大消息也堆不满内存 |
| 占用事件循环的时间 | 约五分之一；一次最多先用 50 毫秒（启动的头几页、对一个按键的回答），超过了就歇到份额补上为止（`shell/guard.go` 的 `loopShare`，2026-11-27 起；以前每用掉 1 毫秒就歇 4 倍的时间，应用的下一页等在后面）。算在应用头上的是循环为它的消息干的活（`loopCost`）：循环的线程处理这条消息花的 CPU 时间（`CLOCK_THREAD_CPUTIME_ID`，处理时 goroutine 锁在这个线程上），加上线程在这条消息里停着的时间（等磁盘写完、CPU 让别的进程占着），后者每条至多算 20 毫秒（`appLoopWait`：大约是这条消息自己的持久写在不忙的闪存上要的时间）；再多的是磁盘或整台机器的事，不算应用的（2026-11-28 起；以前算墙上时间，循环在应用启动的一个请求里卡住一次，比如磁盘忙时一行日志写了 2.46 秒，应用就要歇约 5 倍的时间，第一页等在后面，屏幕一直写着正在启动）。让 Shell 为它烧 CPU 的应用照旧被放慢，算的和以前一样；让 Shell 一次接一次做持久写的应用（比如一直 `widget.set`），在不忙的磁盘上每次写全算，照旧只得约五分之一（开发机上一次 `widget.set` 占循环约 0.55 毫秒，一半在 CPU 上、一半等磁盘，全算；一直调 3 秒，Shell 答了约 1180 次，正好是 50 毫秒加 3 秒的五分之一，消息速率本来放得过 1250 次；旧代码一样）。**弱点**：磁盘让别的事占着、它每次写超过约 100 毫秒时，份额在写的那段时间里补回来的比这次算的多，它不再歇，只剩消息速率和磁盘本身拦着它，循环在它的两次写之间照常处理别的事 | 同上 |
| 发给应用、它没读走的消息 | 512 条（另有套接字缓冲；2026-11-28 以前 256 条），装得下一次突发（500 条）请求的回答：Shell 读到请求就回答，拒绝的当时就回，机器忙时写回答的 goroutine 落后于循环。`-race` 下四核上另有 4 到 32 个空转进程时，256 条的队列 11 次里满过 2 次，那时应用已读走写出来的全部或几乎全部，Shell 还有 257 条没写，却当它不读连接结束了它；512 条时 9 次都过，4 次排过 256 条（最多 320 条）。每个在跑的应用为此多占约 96 KB | Shell 从不阻塞在写上。没冻结的应用：结束，崩溃记录「not reading its connection」；冻结的应用：像低内存清理那样结束（留着墓碑；先解冻、请它退出，3 秒后还在才强杀，[17](17-app-sandbox.md) §5.5） |
| 没回复的能力请求 | 每个应用 64 个 | 再来的请求立即得到 `err: "too many requests in flight"`（`ui.ErrBusy`） |
| 动作交出去、应用还没处理完时按的键 | 存着，至多 32 个、500 ms（等应用回 ping，[11](11-platform-architecture.md) §16.1） | 到时照常交出去，应用只是晚收到 |
| 要用户做决定的系统框出现以前按的键，和它头 500 ms 里的确认键 | 不算回答（[11](11-platform-architecture.md) §16.1） | 扔掉、记日志；方向键、Fn + ◀ ▶（`first`、`last`）和返回当时就起作用 |
| 会弹系统对话框的请求（`auth.confirm`、`scan.qr`、`camera.capture`、`media.pick`、`file.pick`、`file.save`、`media.delete`、`share.open`、`nfc.read`、`wallpaper.set`、`tel.dial`、`contacts.save`、`contacts.delete`、`contacts.import`、`contacts.export`、`contacts.group`、`contacts.merge`、`contacts.pick`、`sms.backup`、`sms.restore`、`sms.vcard`、`sms.otp`） | 每个应用同时 1 个 | 同上 |
| 授权对话框 | 同一个应用（小程序）、同一组权限只弹一个 | 后来的请求等同一个回答 |
| 一个节点的文字 | 64 KB（doc 节点的 Markdown 也是：页面到达时解析，之后每帧重新排版，各约 0.5 毫秒 1 KB）；标题、标签、ID 等短字段 4 KB | 截断，末尾加「…」；每次运行记一次日志 |
| 动作 | 每个节点、每个页面 64 个 | 多的不要 |
| 画布 | 每页 8 个；每个画布的图形先裁到画布里，合计访问 8×320×320 个像素，多边形至多 1024 个点 | 多的画布不画；超出的图形不画 |
| 提示条、通知 | 提示条 300 字；通知标题 200 字、正文 2000 字、8 个动作 | 截断 |
| 应用自己的图片（`image.put`，§4.6） | 64 张，像素合计 8 MB；一张至多 8 MB、每边 4096 像素；还没被消息拿走的文件 4 个 | 这一张被拒绝，`err` 写明；多的文件立即关闭 |
| 一个应用引起的日志 | 每 10 秒 20 行 | 只计数（「N more lines not logged」） |
| 连接已关、进程还在 | 5 秒 | 杀掉进程 |
| 进程已退出、子进程还拿着套接字 | 不等 | Shell 关掉自己这一端，并在回收进程之前杀掉它的进程组（开发机；设备上靠 pid 命名空间和 cgroup） |

系统服务：Shell 对服务的每次调用都有期限，默认 15 秒；等外界的方法另有期限：拨号和 USSD 60 秒，发短信 120 秒，NFC 读卡等待 75 秒；等用户或硬件的方法（解锁时等手指、录指纹时等下一次触碰、扫码等结果）没有期限，由各自的取消方法或服务连接断开结束。超时的调用失败（`service did not answer in time`），应用收到的 `res` 带这个错误，等待计数随之减掉，「没有响应」的检测照常；连接断了（服务崩溃、答了不是 JSON 或超长的行）就丢掉，下一次调用重新连接（服务由 systemd 重启，开发机上由 phone-shell 或测试重启）。输入法（phone-imed）每次调用 2 秒；失败后内置引擎接手 2 秒，连续失败时加倍，最多 1 分钟，卡住的 imed 不会每按一个键都让系统停 2 秒。

怎么验证（都在 `make test` 里，开发机上运行）：

- `TestHostileApps` 让假应用经真实的套接字对真实的 Shell 狂发消息、发接近 4 MB 的消息、发超长的行、格式错误的行和深嵌套、不认识的消息、错的协议版本，从不读，传大量文件描述符，紧循环请求能力，发荒唐的页面，派生子进程，关掉连接不退出；同时一个正常的应用每 20 毫秒请求一次能力。界限：事件循环 p99 延迟 ≤ 250 ms，正常应用的往返 p99 ≤ 500 ms，Shell 的堆增长 ≤ 96 MB，捣乱的应用被放慢或者带着原因被结束，Shell 不崩溃。
- `TestServiceFaults` 让假服务挂住、乱答、答错编号、答超长的行（一个完整、只是比 `wire.MaxLine` 长的回答，也有慢过一次调用期限才传完的）、崩溃、消失再回来：挂住和答错编号的调用到期限时失败，其余的带着连接断了的错误失败、不是等到期限（按调用怎么结束来判断，不按机器快慢），事件循环不受影响，没有泄漏的 goroutine，服务回来后照常使用。
- `TestPlaceholderNotKeptByALoopStall`、`TestPlaceholderNoRestForAStall`、`TestPlaceholderAfterARestartNotKeptByAStall`：假应用像「设置」那样启动（第一页等三个接连的请求的回答），事件循环在第二个请求里停 1 秒（写日志时睡 1 秒，像忙的磁盘）：应用在前台、在后台、Shell 重启后被接管，第一页都在停顿过后马上到，不歇；有了页面以后的停顿也不歇。三个都在旧代码上失败（歇到停顿后约 4.8 秒）。`TestPlaceholderWaitsForARestOfWork`、`TestAnAppsHeavyStartIsRested`：同一个请求改成让循环在 CPU 上干 0.5 秒的活：应用照旧歇约 2.3 秒（新旧代码一样），在后台歇着时打开它，歇也不提前结束，页面在歇完以后才到，其间屏幕写着正在启动。`TestAnAppIsChargedItsWorkNotTheLoopsStalls`：CPU 上的活和真的持久写按用掉的时间全算，0.4 秒的停顿只算 20 毫秒。

浸泡测试：`make soak`（默认 `SOAK=30m`）在完整的服务栈上一轮接一轮跑 `shell/soak.script`（应用启动和退出、经推送的端到端加密聊天、视频通话打出和打进、横幅和通知中心、墓碑和复活、蜂窝电话、短信收发、后台音乐、TypeScript 计算器、系统播放的视频、灭屏再亮屏、飞行模式打开再关上（断网再联网）、通讯录、设置（滚到底再回来）、日历、闹钟、相机的取景框、支付示例和应用商店打开再关上），旁边一个无头的 phone-paint；每分钟（`SOAK_SAMPLE`）和每轮结束时记下 Shell、渲染器和每个系统服务的 RSS、描述符、线程和 goroutine（Shell 和 Go 写的服务还有活着的堆），写进 `SOAK_OUT`（CSV，默认 `build/soak.csv`，和 QEMU 浸泡的格式一样）和旁边的 `-rounds.csv`。判定看每轮结束时的样本在整段上的斜率（Theil–Sen，去掉第一轮）：判的这段里增长超过界限（Shell：描述符 4、goroutine 8、活着的堆 4 MB、RSS 16 MB；渲染器和每个服务：描述符 3、线程 3（只判不是 Go 写的：Go 的运行时留着起过的每个线程）、goroutine 6、活着的堆 4 MB、RSS 8 MB）就算泄漏，服务或渲染器重启了也算失败；一个高的样本、锯齿（垃圾回收、缓存第一次填满）不算。`make soak-short` 是五分钟、每 10 秒采一次的版本，抓明显的增长（每轮多一个描述符这样的）。做法和结果见 [40](40-testing.md) §14。

## 9. SDK 与语言

| 语言 | 状态 | 说明 |
|------|------|------|
| Go | ✓ `sdk` | `sdk.New`、`Run`；页面：`Reset` / `Push` / `Update` / `Pop` / `Toast` / `Notify`，`Top` 是栈顶页面的 ID（Shell 说弹出了才算离开）；能力：`Call`（阻塞）、`Go`（异步，结果在应用的派发协程里解码并回调；请求按调用的顺序发出，回答可能先后不同；回调按回答到达的顺序：在系统先于回答发来的消息之后、后于回答发来的消息（生命周期、事件、动作）之前，和 TypeScript 一样（`sdk` 的 `TestGoCallbackBeforeLaterMessages`，在旧代码上失败））、`GoAudio`、`CallFile`，被拒绝时的错误是 `*sdk.CallError`，给人看的用 `sdk.Reason(err)`（§4）；回调：`OnStart` / `OnAction` / `OnEvent`（带文字的事件给 `OnEventText`，设了的话）/ `OnLifecycle` / `OnPopped` / `OnNotif` / `OnSave`（离开前台时、收到 `stopping` 事件时（在 `OnEvent` 之后）返回重建页面要的状态），`Restore` 在 `OnStart` 里读回系统结束前存的状态。能力的结果会**整体替换**传进去的变量，不和旧值合并。能力名在 `ui/caps.go`，动作 ID、生命周期、媒体种类、播放状态和操作、事件名、设置键、`ui.Cancelled(err)`（用户取消）在 `ui/names.go`：用常量，不要自己写字符串 |
| Python 或任何语言 | ✓ 直接用协议 | `apps/hello-py/hello.py` |
| 小程序（JS / TypeScript） | ✓ 宿主 `apps/miniapp`；运行时授权按「宿主 + 小程序」分开记账，每个小程序第一次使用都要用户同意，宿主的授权和预授权不会传给小程序，设置里能单独撤销。除了内置的，宿主也装签名的小程序包（同 §12 的格式，由宿主厂商的小程序商店签发），装之前和每次启动前都验签；每个小程序的存储在自己的目录里，最多 1 MB；每个小程序跑在自己的 kario-jsrt 进程里（和 TypeScript 应用同一个引擎，[29](29-app-development.md) §5.4），一轮 JS 超过 300 ms 被中断，内存最多 64 MB，页面最多 10 层；关掉后运行时留 5 分钟（至多 3 个），再打开回到原来的页（[29](29-app-development.md) §5.4），页面有 `onShow` / `onHide` / `onUnload` | `Page({data, render, onAction})`、`setData`；`phone.toast / navigateTo / navigateBack / getStorage / setStorage / scanCode / requestPayment / pay / seal / unseal / unsealText / sealGone / t`（`pay` 是商户签名的订单，§4.10；`seal` 等是密封存储，返回 Promise，要 `keystore` 权限，§4.1；`t` 是界面文字，§9.1）；`ui.text / section / doc / item / input / image / button / progress`；类型声明在 `types/phone.d.ts` |
| TypeScript | ✓ 开发机（单元测试、自测）；QEMU 自测 ✓；一加 6T 上自测 ✓ | 主力语言（[29](29-app-development.md)），§9.2：`kario new` / `build` / `package`；`import { reset, on, call, tr, storage } from "kario"`；类型 `@kario/sdk`（`sdk/ts`）；示例 `examples/hello-ts`；性能要紧的部分做成原生模块（§9.3，示例 `examples/imgproc`） |
| C / C++ | ✓ `sdk/c`（`phoneui.h`，C11，没有依赖） | `phoneui_open` / `phoneui_next`（自动回答 `ping`）/ `phoneui_send` / `phoneui_call`（同步调用能力，期间到达的消息排队）；回复带的文件（§7）用 `phoneui_fds`、`phoneui_take_fd` 取，随请求交文件用 `phoneui_call_fds` / `phoneui_send_fds`；自己有事件循环的程序用 `phoneui_try_next`（不阻塞，没有完整消息时返回 0，照样回答 `ping`）和 `phoneui_pending`（库里已经收下、`poll` 看不到的消息）；JSON 写入器 `phoneui_json_*`；`phoneui_get_string` 取输入框的值。示例 `sdk/c/examples/hello-cpp`（C++17 或更新）；镜像里的 `phone-capi` 包带 `libphoneui.so`，头文件和静态库在 `-dev` 包。TypeScript 应用的原生模块只包含 `sdk/c/include/kario_native.h`，C++ 的也可以用它的封装 `kario_native.hpp`（§9.3） |

开发机上跑自带程序的应用（Go、C / C++，或任何讲协议的程序）：应用目录里放清单（写 `exec`，不写 `runtime`）和编好的程序，`kario run [-preview ADDR] [-device ID | -sku ID] 目录` 不编译，把目录交给开发机的 Shell，Shell 在目录里启动这个程序（系统里有同名的程序也不顶替它）；`-watch`、`-inspect`、`-engine` 只对 TypeScript 应用。一步一步见 [35](35-quickstart.md) §3。

### 9.1 界面文字和翻译

代码里只写英文（注释也是，`scripts/no-chinese.py` 在 `make test` 里检查）；界面上的字写成英文消息，英文是原文，不用目录；译文放在旁边的 `locale/<语言>.json`（`{"英文": "译文"}`）。系统提供四种界面语言：

| 语言 | 标签 | 缺的消息从哪里来 |
|------|------|------|
| 简体中文 | `zh-Hans` | 英文 |
| 繁體中文 | `zh-Hant` | 简体中文，再英文 |
| English | `en` | （原文） |
| Español | `es` | 英文 |

语言由 `PHONE_LANG` 定：Shell 交给每个应用（只有这四个值；进程没拿到时是 `zh-Hans`）。一种语言的目录缺哪条消息，就按上表的回退链往下找，最后显示英文原文，所以只译了一部分的目录也能用。带参数的消息用 `%s`、`%d`，每种语言的译文都保留同样的、顺序相同的占位符；日期这种各语言语序不同的文字，Shell 用不含占位符的版式消息（如 `{weekday}, {month} {day}`，西班牙语译成 `{weekday}, {day} de {month}`）。

用户在「设置 › 更多设置 › 语言」里选（或选「自动」：按地区，CN 简体中文，TW、HK、MO 繁體中文，西班牙语国家西班牙语，其他英文；开发机上 Shell 自己的 `PHONE_LANG` 代替自动）。换语言时 Shell 自己的文字马上换（`i18n.SetLang`，Go 包里 `i18n.New` 的目录都跟着变），应用则像 iOS 那样重新启动：系统带着墓碑（[17](17-app-sandbox.md) §5.3）结束它们，前台的应用马上回来、回到原来的页面，后台的在用户打开时回来，新进程拿到新的 `PHONE_LANG`；正在通话或在后台工作（放音乐、VoIP）的应用不打断，到它停下后再启动时才换。渲染器和网页进程也重新启动。应用想回到原来的页面，就在 `OnSave` 里交出页面状态（设置应用就是这样回到语言页的）。

`scripts/i18n-check.py` 核对：每个调用都有简体中文译文；每种语言的每条译文都还在用、占位符一致；逐个目录报告繁体中文和西班牙语译了多少、缺多少（`--strict zh-Hant` 让缺的算错；`make test` 和 CI 对繁体中文和西班牙语都加 `--strict`，2026-11-29 起缺一条就失败；`testdata` 下的目录是回退的测试数据，故意缺，`--strict` 不管它们）。Shell、设置应用、终端前端（`programs/shellcmd`）和其余系统应用、小程序宿主和内置小程序、示例、渲染器、网页视图、输入法、沙箱自检、USB 共享、兼容测试应用、支付示例（`examples/pay-sample`）、TypeScript 的计算器、示例和 `kario` 的项目模板的目录都已译全；只有 `jsrt` 的测试应用（测试数据）还缺繁体中文和西班牙语，以 `i18n-check.py` 的报告为准。繁体中文和西班牙语译文是机器翻译，**还没有母语者审校**。

软键的字要短：最窄的屏（2.8 寸九宫格，240 逻辑像素宽）上每个软键只有三分之一宽，按渲染器的字号大约 13 个西文字母或 7 个汉字（中键是粗体，还少一点），放不下的结尾截成「…」。会成为中键的字（带 `Primary: true` 的动作、按钮的字、页面的 `Center`）和右键的字（页面的 `Right`）就照这个写，译文也不要比英文长出很多。页面标题也有限：标题栏是粗体，左右各留边距，在这块屏上大约 18 个汉字，页面在忙（转圈）时还要让出转圈的位置；系统应用清单里的名字就是它启动时标题栏上的字。列表行的标题和它同一行的尾字、角标、开关挤在一起，这块屏上没有尾字时大约 33 个西文字母，放不下的用「…」截（有焦点时滚动显示）；一句话、带几个数值的行设 `Wrap`，最多折成三行；菜单项放不下一行会折行，对话框的正文本来就折行，但标题和选项不折。系统自带的应用由 phone-paint 的测试在两种直板机上逐个量软键、标题、菜单项、列表行的标题和对话框（[40](40-testing.md) §7「软键放得下」「菜单、列表行和对话框也量」）；第三方应用没有这个检查。几个到处出现的词在每种语言里的固定译法（比如「Add」西班牙语一律「Agregar」）、不该用的词和放不下时约定的短说法记在词汇表 `i18n/glossary.json` 里，`scripts/i18n-check.py` 拿它查 Shell 和系统应用的目录；写新的文字和译文时照它。

| 语言 | 写法 | 目录 |
|------|------|------|
| Go | `var tr = i18n.New(localeFS)`（`//go:embed locale`），`tr.T("Saved %d photos", n)`；固定一种语言用 `tr.In("es")` | 包旁边的 `locale/` |
| 小程序（JS / TS） | `phone.t("Order placed: %s", id)` | 小程序目录（或包）里的 `locale/`，随包签名 |
| Python | `T("Clicked %d times", n)`（`apps/hello-py/hello.py` 里的小函数） | 脚本旁边的 `locale/` |
| C / C++ | `tr("Hello")`（`sdk/c/examples/hello-cpp`：从应用目录读 `locale/`） | 应用目录的 `locale/` |
| TypeScript | `tr("Saved %d notes", n)`（`kario` 模块，按回退链） | 代码旁边的 `src/locale/`，`kario build` 拷进应用目录的 `locale/` |
| 清单 | 名字、描述、设置项、权限用途、命令和意图的标签是数据，用 `lang` 写的语言写，其他语言放在 `locales` 里（§1） | `manifest.json` |

小程序宿主（每个小程序自己的目录）、Python 和 C/C++ 示例、渲染器（`paint/`、`gui/`）和网页视图（`webview/`）读目录时也按这条回退链（小程序宿主和渲染器单元测试 ✓；Python、C++ 示例和网页视图用缺几条消息的目录在开发机上核对过；都未上真机）。小程序的 `app.json` 和清单一样用 `lang` 说名字和简介（`name`、`description`）是哪种语言写的（不写是 `zh-Hans`），`locales` 按语言给它们的译文（`{"en": {"name": "Notes", "description": "…"}}`，只能有名字和简介，用途照旧由 `locale/` 翻译）；宿主按这条回退链（`i18n.PickText`）在小程序列表、「关于这个小程序」、没写标题的页面和支付确认的说明里显示设备语言的那个，装的时候和每次加载时都按清单的规则核对（只能是四种语言，名字 1–32 个字，简介最多 200 个字）。小程序的身份（「宿主 ID/小程序名」：授权、密钥、系统对话框里的来源，§4）一直是 `name` 原来的写法，不随语言变；所以系统的授权框、设置里的授权列表显示的还是原名。内置的三个小程序和示例 `examples/mp-counter` 都带了四种语言的名字和简介（单元测试 ✓，**未上真机**）。

### 9.2 TypeScript 应用

TypeScript 是应用的主力语言（[29](29-app-development.md)）。应用只写 TypeScript：`kario` 命令行（Go 写，内嵌 esbuild，不用装 Node）把它编成一个 ES2023 模块，系统的 `kario-jsrt`（QuickJS-ng 加 `kario` 模块，经 C 接口 `sdk/c` 讲 §2 的协议）在应用的沙箱里运行它。代码只能 `import` 一个模块 `"kario"`（和应用自己的原生模块 `"native:<名字>"`，§9.3）：没有 QuickJS 的 `std`、`os` 模块，不能自己打开文件、套接字和进程（文件只有能力的回复交给它的那几个，§7；网络只经 `fetch`、`WebSocket`，§9.4）；能力照旧经 broker（权限、用途、系统界面），应用的数据只经 `storage`、`db` 和 `cache` 存取。开发机上单元测试和自测通过；QEMU 上自测 ✓（[29](29-app-development.md) §5）；一加 6T 上整机自测的 TypeScript 用例 ✓（2026-11-26，自测带的模拟服务），内测镜像从商店装上、卸载过 KarioUI 的便签（2026-11-29）。

```bash
kario new notes            # manifest.json、src/main.ts、src/locale/zh-Hans.json、tsconfig.json、types/kario/（类型）
kario build notes          # → notes/build/：manifest.json、main.js、locale/、图标；先按安装器的规则检查清单
kario package -key dev.key -cert dev.cert -o notes.phoneapp notes   # 先编再签名打包，密钥和证书同 phone-pkg（§12）
kario package -devstore DIR -o notes.phoneapp notes                 # 用开发商店签名，开发者模式的手机认它
kario device install -open notes                                    # 开发者模式、信任过的数据线上：签名、装到手机上、打开
kario device logs -f com.example.notes                              # 应用写的日志（标准输出和错误输出），跟着往下看
kario device reload com.example.notes                               # 重新载入（经墓碑回到原来的页）；restart 从头开，uninstall 卸载
kario device push seed.json com.example.notes:files/seed.json       # 文件放进开发者模式装的应用的数据里；pull 取回来
kario device screenshot -o shot.png                                 # 屏幕截图（安全画面遮住）；key、type 按键打字
kario device syslog -f                                              # 系统日志（系统服务的和 Shell 的），像 logcat
kario device forward 9229 9229                                      # 电脑的端口转到手机的回环地址（ssh -L）；reverse 反过来
kario symbolize -symbols notes.phonesym crash.json                  # 崩溃里 main.js 的栈映射回 TypeScript（符号文件，§12）
```

`kario device` 经 SSH 以开发者账户登录手机在数据线上的地址（`dev@10.71.0.1`，用这台电脑自己的密钥：头一回连时手机显示它的指纹、问让不让登录，允许过的设置里能撤销，[27](27-usb-typec.md) §4.2；开发镜像、用户镜像都一样，从不以 root）运行 `phone-dev`，由 Shell 决定：开发者模式关着、这台电脑没被信任、不是从数据线来的，一律拒绝；只碰装上去的应用；装的包走安装器同一套检查（[29](29-app-development.md) §3、[27](27-usb-typec.md) §4）。开发机 ✓，QEMU ✓（经真的 SSH），**未上真机**。手机开机以后还没解锁过、应用的数据还锁着时（数据加密的板子，[43](43-phone-partitions.md) §11.4「锁着时的边角」），装、卸载、重载、重启、调试应用，看它的日志，推拉它的数据都被拒绝，包传过来以前就回答，`kario device` 打印 `the phone has not been unlocked since it started, so the apps' data is locked: unlock the phone first`：解锁一次再来（2026-12-15，Shell 的测试 ✓；还没有板子打开数据加密，**未上真机**）。推拉文件、截屏、按键打字、系统日志、端口转发、重启、旁加载系统更新、问题报告这些对着系统的工具，和安卓 adb、fastboot 的对照在 [27](27-usb-typec.md) §4.1（开发机 ✓；经真的 SSH 的模拟器用例（推拉文件、按键、系统日志、端口转发）QEMU ✓，2026-11-27 夜间链 r86；**未上真机**）。

在真机上调试：Kario Studio 的「Kario: Debug on the Phone」（调试类型 `kario`，launch.json 里写 `"type": "kario"`、`"project"`；适配器是 `kario dap`）把工程不压缩地编好、用开发商店签名装上，经同一条数据线让应用在 kario-jsrt 的调试器下重启（`phone-dev debug`）；「Debug the App Already on the Phone」（launch.json 里 `"request": "attach"`）不装、不重启，接到正在跑的应用上（`phone-dev debug -attach`，应用的状态都在；没在跑就在调试器下启动它）。断点、条件断点、命中次数、日志点、函数断点、单步跳过、步入、步出、暂停、调用栈、局部和闭包变量、在帧里求值和改变量、`debugger` 语句、未捕获（或全部）异常时暂停，像 Node 下那样，位置按源码映射在 `.ts` 里。只给开发者模式下装上的（开发商店签名的）应用，商店装的和系统应用不行；差什么见 [29](29-app-development.md) §5.5。开发机 ✓（单元测试），**未上真机**。

包里只有 JavaScript（带 `main.jsc` 的包装不上）：TypeScript 应用装好后，系统在设备上把它预编译成字节码，放在应用写不了的系统目录里，按包签名里模块的摘要记着，每次启动前核对，对不上就跑源码并重新编，更新、卸载时删掉（[29](29-app-development.md) §5.1）。开发者什么都不用做。

| 项目里的 | 说明 |
|----------|------|
| 清单 `"runtime": "js"`、`"main": "main.js"` | 见 §1；不写 `exec`，包里不带可执行文件。`kario manifest check` 和 `kario build` 用安装器和商店审核共用的规则（`ui` 和 `pkg` 包：id、`commands` 且标签里没有系统的词（`ui.SystemWords`：系统提供的每种语言里的「系统」，有测试对着 Shell 的翻译目录核对）、`intents`、`links`（`pkg.CheckLinks`）、权限和用途、`nfc`、`se_aids`、隐私标签、能力版本），一处收的清单别处也收。商店另有自己的规则（点分的版本号、id 不以 `com.phone.` 开头、能联网的要有隐私标签、备案号至多 64 字节），侧载的应用不必满足：`kario manifest check -store` 和 `kario build -store` 也查这些（§12）。测过：`cmd/kario` 的 `TestBuildRefuses` 和 `TestStoreRules`、`appstore` 的 `TestReviewManifestRules`、`ui` 的 `TestManifestRules`、`shell` 的 `TestSystemWords` 和 `TestLinkDeclarations` |
| `src/main.ts` | 入口。它 import 的本地文件和纯 JS 的 npm 包一起打进 `main.js`，`"kario"` 留给运行时；`fs` 这类 Node 模块找不到，构建失败 |
| `src/locale/<语言>.json` | 译文，放在代码旁边（`scripts/i18n-check.py` 在这里核对）；也可以放在项目顶层的 `locale/`，二选一。`kario build` 拷进应用目录的 `locale/` |
| `tsconfig.json`、`types/kario/` | 编辑器用的类型：`"kario"` 映射到 `@kario/sdk`（`sdk/ts`），`lib` 只有 ES2023，没有 DOM 和 Node 的接口。`kario build` 不做类型检查（那要 Node），类型错误由编辑器（VS Code 自带的 TypeScript）报 |

`kario` 模块（`sdk/ts/index.d.ts`）：

| 接口 | 说明 |
|------|------|
| `reset` / `push` / `replace` / `update` / `pop` | 页面栈，参数是 `Screen`（§3）的普通对象。运行时记着页面栈，新 Shell 接管连接（`resync`）时自动重发 |
| `toast` / `notify` | 提示条、通知 |
| `withdrawCall(id)` | 撤回 `notify` 报告的来电（`kind: "call"`）：对方在接听前挂断了，系统撤掉来电界面和铃声，留一条未接来电的通知，不发 `notif`（§3）。`id` 不是字符串时抛 `TypeError`。平台级别 2 加的：旧的 kario-jsrt 上没有，`min_platform` 低于 2 时经 `import * as kario` 写 `kario.withdrawCall?.(id)`，按名字导入 `kario build` 拒绝（§2.3）。`kario test` 的假 Shell 把撤回的 `id` 记在 `app.withdrawnCalls`（`cmd/kario` 的 `TestKarioTestWithdrawCall`；两个运行时：`jsrt` 的 `TestWithdrawCall`、`TestNodeWithdrawCall`） |
| `call(cap, args, options)` | 能力调用（§4），返回 Promise。`options.files` 是随请求交给系统的应用自己的文件（`KarioFile` 的数组，至多 8 个：`image.put` 的图、`video.open` 的视频，§4.6、§7），应用的文件照旧是它的。失败时 reject 一个 `Error`：`message` 是系统给的原文，`cap` 是能力名；`cancelled(err)` 判断是不是用户取消。随回复交出的文件（§7）在结果上，不可枚举（`JSON.stringify`、`storage`、交给墓碑的状态都不带它们）：`media.pick`、`file.pick`、`file.open` 的在 `files` 里，每个是一个 `KarioFile`；`audio.stream`、`audio.record` 的环形缓冲区已经映射好，是 `ring`（`AudioRing`）。类型 `CallResult`、`CapFiles`；「文件」里的文件也可以用 `file.pick`、`file.open` 的 `read: true` 直接拿到内容（至多 1 MB，§4.9） |
| `KarioFile` | `size`（现在的字节数）、`read(max)`（从上次读到的地方往后，至多 `max` 字节，缺省 64 KB，1 字节到 1 MB；读完是空的 `Uint8Array`）、`readAll()`（从头读整个文件，不管 `read` 读到哪；超过 16 MB 抛 `RangeError`，大文件用 `read` 分段读）、`close()`、`closed`。只读。文件归应用，用完就 `close()`；应用丢下不管的，被回收时由运行时关掉（kario-jsrt 引用计数，马上；Node 下等垃圾回收）；应用手里同时开着 64 个时，再来的回复的文件被关掉、调用失败（`too many files open from replies (at most 64)…`），描述符表（1024）用不完。运行时只收普通文件（照片、文件、memfd），别的关掉并记日志。`cache.get` 交出的条目文件也是 `KarioFile`，和这些算在一起（开着 64 个时 `get` reject 同一句话）。`call` 的 `files` 把它交给系统（§7），交出去的还开着、照样算一个 |
| `AudioRing` | `rate`（48000）、`capacity`、`buffered`（等着读的样本数）、`write(samples)`（`audio.stream`：`Int16Array`，能放下多少写多少，返回写了几个）、`read(samples)`（`audio.record`：读出等着的样本，返回几个）、`finish()`（播放写完了，放完就结束）、`finished`、`close()`（放开映射；录音要 `call("audio.control", { id, op: "stop" })` 才停）。映射前运行时像 `audio.MapRing` 那样查：封住了缩小、大小在 10 秒以内、头对得上，不对就让调用失败（`the audio ring is not sealed against shrinking` 等）。位置按容量取模，对面写坏了也只坏自己的声音。环里至多 10 秒：定时（20 ms 左右）写或读，写慢了的空档放成静音 |
| `fetch`、`WebSocket`、`Blob`、`File`、`FormData`、`Headers`、`Request`、`Response` | 网络（§9.4） |
| `on(name, handler)` | `start(arg, restored)`、`action(e)`、`key(key, e)`（聚焦的画布收到的按键）、`input(e)`（`live` 输入框的每次编辑）、`popped`、`foreground`、`background`、`save()`（离开前台时返回重建页面要的状态，至多 64 KB；系统马上要结束它时（`stopping` 事件，在 `event` 处理函数之后）再调一次；系统结束了进程，新进程在 `start` 的 `restored` 里拿回）、`event(name, value)`（§5）、`notif(n)`、`resync`（`start` 以前不调，§2）。每种一个处理函数，新的替换旧的；没有 `key`、`input` 处理函数时，按键和编辑照常作为动作交给 `action` |
| `tr(msg, ...args)` | 界面文字：按设备语言的回退链（§9.1）查 `locale/`，`%s`、`%v`、`%d` 按顺序替换 |
| `storage.get` / `set` / `remove` / `keys` / `clear` / `flush` | 键值存储，值是 JSON，合计至多 1 MB。运行时把它存在应用数据目录里，JavaScript 看不到路径；进程被结束后还在。照安卓 SharedPreferences 的 `apply()`：`set`、`remove`、`clear` 当场改内存（`get` 马上读到新值），文件由运行时自己的一个线程在后台写（先写新文件、fsync，再改名，再 fsync 所在目录，断电后改名也还在），存一次不等磁盘，闪存再慢也卡不住应用的主循环（不会因此 ANR，定时器照样准时）；正在写时又存的合并成下一次写，写的总是最新的内容（文件是整份存储，后一次写包含前面所有的改动，合并不丢东西），按存的先后落盘，文件永远是完整的旧版本或新版本，不会倒退。`set` 返回只说明内存里有了，落盘以 `flush()` resolve 为准。超过 1 MB 的 `set` 当场抛 `RangeError`。`flush()` 返回 Promise：在它之前存的都落盘了才 resolve；写失败（磁盘满、目录只读）时 reject 一个 `message` 以 `storage: ` 开头的 `Error`，日志里也记一行 `storage not saved: …`，值还在内存里，下次再存时整份重写。离开前台时 `save()` 交给墓碑的状态，要等已存的写完才发给系统（系统收到状态就可能结束进程）；Shell 关掉连接、主模块失败、SIGTERM 时运行时也先写完再退出（SIGKILL 结束的进程丢掉还没写完的那次，文件还是上一个完整版本）；连接结束之前要的状态（`stopping`，§5）等写完以后照样发出，Shell 读得到（以前连接一结束就不再发，它就丢了：`TestStorageDurable/stopping`）。kario-jsrt 和 Node（`kario run`、`kario test`）一样，`jsrt/storage_test.go` 在两个引擎上用同一批用例核对（慢闪存用预加载的 `testdata/slowfs` 模拟：每次 fsync 慢 3 秒时动作和 ping 照样马上答复、写着的时候到点的定时器准时触发、工作线程上依次 fsync 文件、改名、fsync 目录、合并、写完才发状态、退出（包括主模块失败）和 SIGTERM 等写完、只读目录的错误）。Shell 结束应用（低内存清理、更新、卸载、用户停止、换语言重启等）都是先关掉连接请它退出，过了宽限期还在才 SIGKILL：低内存清理 1 秒、其余 3 秒，应用的进程等 CPU 的时间不算在内，其余的连它等盘的时间也不算（最晚 2 秒、9 秒）；违规、下架这些不等（[17](17-app-sandbox.md) §5.5，`shell/endapp_test.go` 用同一个慢闪存的应用核对更新和低内存清理之后存的还在）；开发机 ✓，**未上真机** |
| `db` | 应用自己的 SQLite 数据库（SQLite 是公有领域的；开发机的 kario-jsrt 编进 3.54.1，设备上链接 oe-core 的 `sqlite3`（现在是 3.51.3，用到的功能 3.37 起就都有）：数据目录里的一个文件（`kario-db.sqlite`，JavaScript 看不到路径），由运行时自己的一个线程打开和执行，主循环从不等磁盘（闪存再慢也不会因此 ANR，定时器、按键、ping 照常）；每个调用返回 Promise，按调用的先后一个一个执行。`exec(sql)` 执行一条或几条不带参数的语句（建表）；`run(sql, ...参数)` 返回 `{ changes, lastInsertRowid }`；`all` 返回所有行，`get` 返回第一行（没有时 `undefined`）；`prepare(sql)` 编译一次、执行多次（`Statement` 的 `run` / `all` / `get`，用完 `finalize()`，丢下不管的被回收时释放，之后再用就失败）；一次只能一条语句（多了报 `one statement at a time`）。参数是 `?`，按位置给（少给的是 NULL）：`null`、数字（安全整数存成 INTEGER，其余是 REAL）、`bigint`（64 位以内）、字符串、布尔（1、0）、字节（`Uint8Array`、`ArrayBuffer`）；`undefined` 和对象当场 reject 一个 `TypeError`。行是没有原型的对象，列名是键（同名的后一列算数）；INTEGER 在安全整数范围内是数字，超出是 `bigint`，BLOB 是 `Uint8Array`；一次的结果至多 16 MB（多了用 `LIMIT` 分页读）。`transaction(fn)`：`BEGIN IMMEDIATE`，`fn(tx)` 经 `tx` 的调用在事务里，别的调用（别的处理函数的、`Statement` 自己的 `run`）等事务结束再按先后执行，所以 `fn` 里只用 `tx`（在里面用 `db` 会和 `fn` 互相等）；`fn` 的 Promise resolve 了就提交，提交落盘后 `transaction` 才 resolve `fn` 的值；`fn` 抛错、reject 或提交失败就回滚并 reject；不能嵌套。落盘：WAL 加 `synchronous=FULL`，锁一直拿着（`locking_mode=EXCLUSIVE`，没有共享内存文件），一次提交的 Promise resolve 时已经 fsync 了；进程被 SIGKILL 或断电，留下的是最后一次提交，不会有半个事务。清单写了 `"backup": true` 的应用，这个文件进手机的备份（[44](44-backup.md) §6）：备份先结束应用再复制它（屏幕上的应用复制完重新打开），复制下来的不会被正在写的提交弄坏（`TestBackupTakesAWritingDatabaseWhole`）。离开前台时和收到 `stopping`（§5）时交给系统的状态、Shell 关掉连接、主模块失败、SIGTERM 都等已经发出的调用做完（SIGTERM 只等它到达时已经发出的）；连接结束之前要的状态等这些调用做完以后照样发出（`TestDBDurable/stopping`）。上限：每个应用 256 MB（`db.limit`；系统可用 `KARIO_JSRT_DB_LIMIT_KB` 改），超过的那次 reject 一个 `RangeError`（`db: over the app's 256 MB (db.limit)`），删掉的行腾出的地方照样能用；`size()` 是现在占的字节数。别的失败 reject 一个 `message` 以 `db: ` 开头的 `Error`，`errcode` 是 SQLite 的扩展结果码（如 UNIQUE 冲突 2067）。`ATTACH` 和会改上限、日志、锁、临时存放的 PRAGMA（`max_page_count`、`journal_mode`、`synchronous`、`locking_mode` 等）一律拒绝（`not authorized`），读它们照常；外键约束开着；SQLite 的临时数据放在内存里。Node 下（`kario run`、`kario test`）是 Node 自带的 `node:sqlite`（22.13 起就有，`kario` 要的 22.15 以上都带），跑在一个 worker 线程上，外面是两个引擎共用的 `sdk/ts/node/db.js`，PRAGMA、上限、授权、值和错误都一样（Node 22 的 `node:sqlite` 没有授权回调：在那里每条语句执行前照它的文字拒绝同样的那些，字符串、带引号的名字和注释不算；`jsrt` 的用例在 Node 22 和 24 上都过）；`kario test` 里每次 `launch` 有一个自己的数据库文件，`relaunch` 接着用上一个进程留下的，驱动等数据库的活干完才算应用答完（`settle`）。`jsrt/db_test.go` 在两个引擎上用同一批用例核对：语句、事务的提交和回滚、事务期间别的调用等着、值的往返、各种错误；慢闪存用 `testdata/slowfs` 扣住 fsync，动作、ping、定时器照常，fsync 都在工作线程上；状态、退出、SIGTERM 都等提交落盘；一边连续提交一边 SIGKILL 六轮（随机的时刻、提交的 fsync 被扣住时），说过提交了的都在，没有半个事务，`integrity_check` 是 ok；上限。`cmd/kario` 的 `TestKarioTestDB` 跑 `kario test`。开发机 ✓；设备上的 Yocto 构建（链接 oe-core 的 sqlite3）**未验证**，**未上真机** |
| `cache` | 应用自己的文件缓存（下载的图片、视频的片段）：字节按键（1 到 1024 个字符，不含 NUL）存在数据目录的 `kario-cache/` 里，每个条目一个文件，外加一个索引（`index.sqlite`，SQLite，记着键、大小、放进去的时间和用过的先后），JavaScript 看不到路径。`put(key, data)` 放进去（替换这个键原来的），`data` 是字节（`Uint8Array`、`ArrayBuffer`、别的视图）、`Blob`、字节的 `ReadableStream` 或 `Response`（比如 `fetch` 的回应：读它的 body，磁盘写多快就读多快，不先整个读进内存；body 已经当流读过的当场 reject `TypeError`；状态码由应用自己看），resolve `{ key, size, time }`（`time` 是放进去时的 `Date.now()`）；`get(key)` 返回条目的文件，一个只读的 `KarioFile`（用完 `close()`，和回复交来的算在一起，至多 64 个），没有时 `undefined`，算用了一次；`delete(key)` 返回有没有这个条目；`list(prefix)` 返回键以 `prefix` 开头的条目（缺省是全部），最近用过的在前；`size()` 是条目合计的字节数。上限：每个应用 256 MB（`cache.limit`；系统可用 `KARIO_JSRT_CACHE_LIMIT_KB` 改）：`put` 让条目超过上限时，在加进新条目的同一个事务里删掉最久没用过的，直到放得下；一个条目本身比上限大的 reject 一个 `RangeError`（`cache: an entry over the app's 256 MB (cache.limit)`），什么都不删。读写都在 kario.db 的线程上做（和 `db` 的调用排在一起，按调用的先后），主循环从不等磁盘；离开前台和收到 `stopping` 时交给系统的状态、Shell 关掉连接、主模块失败、SIGTERM 都等已经发出的 `cache` 调用做完，和 `db` 一样。落盘：字节先写进 `<编号>.part`，fsync，改名成条目的文件，然后才进索引；进程被 SIGKILL、断电，留下的条目都是完整的，不会有半个；没写完的 `.part` 和索引里没有的文件，下一个进程第一次用缓存时删掉。索引的提交不 fsync（WAL，`synchronous=NORMAL`），一次 `put` 只 fsync 一次：进程被杀什么也不丢，断电可能丢掉最后几次 `put` 和用过的先后，条目的字节不会坏。拿在手里的 `KarioFile` 在条目被替换、删掉、挤掉以后照样读得到原来的内容（`put` 总是写一个新文件）。同时至多 16 个流式的 `put`。别的失败 reject 一个 `message` 以 `cache: ` 开头的 `Error`（磁盘满了是 `cache: not written: …`）；没有数据目录的应用，每个调用都抛 `cache: the app has no data directory`。Node 下（`kario run`、`kario test`）同一个 `sdk/ts/node/cache.js` 跑在 kario.db 的 worker 线程上（`cachecore.mjs`，`node:sqlite`），文件、索引、顺序和错误都一样（`get` 的文件由主线程打开：Node 在 worker 线程结束时关掉它打开的文件）；`kario test` 里每次 `launch` 有一个自己的缓存，`relaunch` 接着用上一个进程留下的。`jsrt/cache_test.go` 在两个引擎上用同一批用例核对：每种数据放进去取出来一样、替换和删掉以后先拿到的文件照样读得到、`list` 的顺序和前缀、各种错误和失败以后什么都没留下、64 个文件的上限；到了上限删最久没用过的（`get` 算用），重启以后顺序还在；慢闪存（`testdata/slowfs` 扣住 fsync）时动作、ping、定时器照常，fsync 和改名都在工作线程上，离开前台的状态等 `put` 做完；一边接连 `put` 一边 SIGKILL 四轮（随机的时刻、fsync 被扣住时）和流式的 `put` 写了一段时 SIGKILL：说过放好了的都在、都完整，没有 `.part` 留下。`cmd/kario` 的 `TestKarioTestCache` 跑 `kario test`。用户在「设置 › 我的设备 › 存储」按「清理缓存」时，系统删掉每个应用的条目（应用在跑时也删；索引和正在写的 `.part` 留着，[19](19-core-apps.md) §1.6，2026-12-17）：以后 `get` 得到 `undefined` 并去掉那条记录，在那以前 `list` 和 `size()` 还算着它；所以缓存里只放能重新取到的东西。把缓存的文件当描述符交给 `image.put`（§4.6）和视频的播放器**未实现**：现在要读出字节，经 `image.put` 的 `data` 交。开发机 ✓，**未上真机**（[45](45-6t-checklist.md) §14.79） |
| `appId`、`lang` | 应用 ID、设备语言 |
| `platform` | 系统的平台级别（§2.2、§2.3），没说的系统是 1；旧的 kario-jsrt 上没有：经 `import * as kario` 读 `kario.platform ?? 1`，或者用 KarioUI 的 `platform`（它就是这样读的）。这个导出和 `db`、`cache`、`withdrawCall` 是平台级别 2 加的（`ui.ExportLevels`）：`min_platform` 低于 2 时按名字导入它们，`kario build` 拒绝（§2.3） |
| 全局 | `setTimeout` / `setInterval` / `clearTimeout` / `clearInterval`（跑在运行时的事件循环上，和协议的套接字一起 poll）、`console.log` / `info` / `warn` / `error` / `debug`（写到 stderr，就是系统给应用留的日志）、`queueMicrotask`、`atob` / `btoa`、`performance.now`；网页的 `AbortController`、`AbortSignal`（`abort()`、`timeout(ms)`、`any(signals)`、`throwIfAborted()`、`onabort`、`addEventListener`）、`TextEncoder`、`TextDecoder`（手机上只有 UTF-8，`stream`、`fatal`、`ignoreBOM`；Node 认得更多编码）、`ReadableStream`（手机上是子集，§9.4；Node 用它自己的）；ECMAScript 本身的全部（`Promise`、`JSON`、`Date`、`RegExp`、`Map`……）。拒绝了的 Promise 到这一轮的任务跑完还没有处理函数，才记一行「unhandled promise rejection」 |

- 类型 `@kario/sdk` 里的 `Screen`、`Node`、`Action`、节点种类和样式、能力名和各自的参数与结果、事件名都由 `tools/tsgen` 从 `ui/` 生成（`sdk/ts/ui.d.ts`，`make tsgen`），接口只有一个来源；Go 那边改了而没有重新生成，`make test` 就失败。
- 字节码：`kario build -bytecode` 另写一份 `main.jsc`（`kario-jsrt --compile` 预编译，带引擎的版本），运行时先用它，版本不对时用 `main.js`。只给系统镜像用（`scripts/stage.sh`）：QuickJS 的字节码格式防不住恶意的写入方，所以安装器和商店都拒收带字节码的包；装好以后由系统在设备上预编译（像安卓的 dex2oat，见上文和 `shell/jscache.go`）✓。
- 随回复的文件在开发机上：Node 下（`kario run`）它们经 `kario-native.node` 的读线程到达（Node 自己的套接字用 `read` 读，文件被内核丢掉），`kario` 在开发机有 C 编译器时就编它；没有时带文件的回复让调用失败并写明原因。反过来，随请求交出的文件（`call` 的 `files`）经它的 `uiSend` 发出，没有它时带文件的调用 reject。Node 下 `AudioRing` 经文件读写（pread、pwrite）而不是映射，Node 读不到 memfd 的封印，只拒收不是 memfd 的环形缓冲区。`kario test` 里假能力用 `withFiles(数据, ...文件)` 交文件（字符串或字节），`app.openFiles` 是应用还开着几个。文件的情形 `jsrt` 的 `TestReplyFiles` 和 `TestNodeReplyFiles` 用同一批核对（照片、几个文件、超过 16 MB、不是普通文件、64 个的上限、丢下的结果、失败的调用、播放和录音的环形缓冲区、没封印的环），C SDK 的在 `sdk/c/test_phoneui.c`。开发机 ✓，**未上真机**。
- 示例：`examples/hello-ts`（列表、输入框、软键、剪贴板、选一张照片读出大小和文件头、存储、墓碑、定时器）；开发机上 `stage.sh` 把它编好放进系统应用目录，自测有它的用例（「TypeScript 应用」里经系统选择器选照片）。
- 声明式框架 KarioUI（`@kario/ui`，`kario build` 打进 `main.js`）、在 Node 下跑和调试（`kario run`）、测试（`kario test`）、上架（`kario publish`）：教程 [34](34-app-tutorial.md)；系统的计算器（`apps/calc`）和日历（`apps/calendar`，[19](19-core-apps.md) §1）就是用它写的；日期、时间输入框是 `DateInput`、`TimeInput`。

### 9.3 原生模块

TypeScript 应用里慢的部分（编解码、图片处理、加密、数据库、自己的网络协议）可以用 C、C++ 或 Rust 写成共享库，随包签名，在同一个进程里给 JavaScript 调用，像鸿蒙的 NAPI、React Native 的 TurboModules。开发机上单元测试和自测通过；C 接口和示例在 QEMU 和一加 6T 上跑过（自测用例「原生模块」，QEMU ✓（2026-11-27 夜间链 r86），一加 6T ✓（2026-11-26））。封住可执行内存在 QEMU 和一加 6T（都是 arm64）上随这个用例装上了：封不上时 kario-jsrt 不跑应用，用例就会失败；被封的调用在 arm64 上返回 `EPERM` **未验证**（那次的用例不试这些调用，整个不封它也照样过）。现在 kario-jsrt 封完自己试带 `PROT_EXEC` 的 `mmap` 和 `mprotect`，都返回 `EPERM` 才跑应用并在日志里写一行，用例查这一行，QEMU 上**还没跑过**；被封的调用有几个开发机（x86_64）的单元测试核对过，见 [29](29-app-development.md) §5.3。C++ 和 Rust 的封装、原生调用栈、按架构瘦身只在开发机上测过；真机上**未跑**（[29](29-app-development.md) §5.3）。

```ts
import { blur } from "native:imgproc";              // 包里的 lib/<架构>/imgproc.so
blur(pixels, 320, 240, 4);                           // 同步：就地改 pixels 的字节
const out = await blurAsync(pixels, 320, 240, 4);    // KARIO_ASYNC：在工作线程上，得到新的 ArrayBuffer
const mod = await import("native:imgproc").catch(() => undefined);   // 加载不了时降级到 TypeScript
```

```cpp
#include "kario_native.hpp"                          // C++17，只有头文件
static double add(kario::call &c) { return c.arg<double>(0) + c.arg<double>(1); }   // 参数不对就抛，JS 拿到 Error
KARIO_NATIVE_CPP_MODULE([](kario::module &m) { m.function("add", add); })
```

```rust
// crate sdk/rust/kario-native，模块的 Cargo.toml 写 crate-type = ["cdylib"]
fn add(c: &mut kario_native::Call) -> Result<f64, kario_native::Error> { Ok(c.arg::<f64>(0)? + c.arg::<f64>(1)?) }
kario_native::module!(|m: &mut kario_native::Module| m.function("add", add));
```

| 方面 | 规则 |
|------|------|
| 清单和包 | 清单写 `"native": ["imgproc"]`；库是包里的 `lib/<架构>/<名字>.so`，架构是 `arm64`（手机，商店只收带它的包）和 `x86_64`（开发机），权限 0644（是库，不是程序）；`lib/` 下不能有别的，包里别处不能有 ELF 文件。安装器、商店审核、`kario build` 用同一个 `jsrt.Check`：64 位、小端、机器对得上的共享库，导出 `kario_native_abi` 和 `kario_native_init`，接口版本对得上，不要可执行栈；安装器要本机的架构，商店要 `arm64`。一个包可以带几种架构（`kario package` 缺省放进编好的每一种，`-arch arm64,x86_64` 指定、每种都得有）：商店按设备只发它那种（`GET /v1/packages/…?arch=arm64`，目录的 `thinned` 是那一份的大小和摘要），设备用开发者原来的签名核对，只许别的架构的 `lib/<架构>/` 缺席，别的文件缺了或变了照样拒收 |
| 加载 | `kario-jsrt` 只从应用自己的目录加载：名字合法、清单里声明了、路径解析后还在包里（符号链接不行）、ELF 是本机的架构、接口主版本相同且次版本不比运行时新；不满足时 import 失败，错误信息说原因（如 `native:imgproc: lib/x86_64/imgproc.so is a library for arm64, not x86_64`）。静态 import 失败时应用起不来；要降级就用 `import()` 接住错误。kario-jsrt 在应用的代码跑之前按清单的顺序加载声明的全部模块（`init` 在那时跑），加载不了的到 `import` 时抛那句错误；然后封住可执行内存（「不能做的」）。模块的类型由开发者写在 `.d.ts` 里（`declare module "native:imgproc"`） |
| C 接口 | `sdk/c/include/kario_native.h`（镜像里在 `phone-capi` 的 `-dev` 包）：库用 `KARIO_NATIVE_MODULE(init)` 导出入口，`init` 用 `export_fn`、`export_number`、`export_string` 登记名字；函数从一张函数表（`kario_api`）取参数、设结果，不链接运行时的任何符号，也碰不到 JavaScript 的对象，所以同一个 `.so` 在 kario-jsrt 和 Node 里都能加载，换引擎版本不用重编。值只有数字、布尔、字符串、字节（`ArrayBuffer` 或 typed array）和 JSON；原生代码不回调 JavaScript |
| C++ 和 Rust | 都在同一个 C 接口上，模块还是一样的 `.so`。C++：`sdk/c/include/kario_native.hpp`（C++17，只有头文件；`c++ -std=c++17 -shared -fPIC -I sdk/c/include`），`KARIO_NATIVE_CPP_MODULE` 里用 `m.function(name, f[, kario::async])`、`m.value` 导出，`f` 是拿 `kario::call&` 的函数或 lambda，返回值就是结果；`c.arg<T>(i)` 按类型取参数，不对就抛 `kario::error`；函数抛的任何异常在边界上变成 JavaScript 的 `Error`（异步的就是 reject），`m.events()` 给自己的线程 `emit`。Rust：crate `sdk/rust/kario-native`（没有依赖，带 `Cargo.lock`），模块的 `Cargo.toml` 写 `crate-type = ["cdylib"]`、依赖它；`kario_native::module!`、`Module::function` / `function_async`、`Call::arg::<T>()`，函数返回 `Result<R, Error>`，`Err` 和 panic 都成为 `Error`，`Module::emitter()` 给自己的线程。编出来的 `lib<名字>.so` 放成 `native/<架构>/<名字>.so`。为手机交叉编译这两种还没试过 |
| 内存 | 访问器给的字符串、字节、JSON 归运行时，到函数返回为止有效，不能 `free`、不能留着；`ret_string`、`ret_json`、`fail`、`emit` 收下的会复制；`ret_bytes(len)` 给一块清零的内存，返回后成为结果的 `ArrayBuffer`。同步函数拿到的字节就是 JavaScript 的内存（可以就地改），异步函数拿到的是副本 |
| 线程 | 引擎只有一个线程。普通函数在它上面同步执行，执行期间应用不响应按键和系统（前台 5 秒不响应，系统提示关闭），要短；`KARIO_ASYNC` 的函数在运行时的工作线程上执行（每个应用至多 4 个，多的排队），JavaScript 拿到 Promise，在引擎线程上兑现；模块可以开自己的线程（算进应用的 128 个进程和线程），它们只能用 `emit(event, json)` 交事件给 JavaScript（每个模块自带的 `on(event, handler)`，至多排队 1024 个）。函数表的其他函数只能在调用里、在调用所在的线程上用 |
| 不能做的 | 原生代码在应用的进程里，受同一个沙箱限制（uid、命名空间、seccomp、Landlock、按应用的防火墙），没有多出来的权利：系统能力仍然只经 JavaScript 的 `kario.*` 和 broker 要。模块加载完以后，系统封住可执行内存：带 `PROT_EXEC` 的 `mmap` 和 `mprotect`、`dlopen`、`exec` 都返回 `EPERM`，所以不能加载、不能生成包外的代码（下载的库、数据目录里的文件、JIT），不能开别的程序；`init` 留下以后还能变的可执行内存（可写又可执行、共享、匿名）的模块，应用起不来。名字解析只剩 libc 自带的（files 和 DNS）。规范还要求（审核看，系统拦不全）：不碰运行时的描述符（fd 3 上的协议、工作线程的 eventfd）和内存，不改信号处理，不开子进程，不 `exit`。崩溃时进程结束，系统照常记录：日志和崩溃记录（`backtrace`）里有模块、函数、信号和每一帧（`kario-jsrt: #0 native:imgproc +0x1139 build-id …`），发给开发者时一起发 |
| 开发机 | `kario build` 不编 C：开发者用自己的工具编（`cc -shared -fPIC -I sdk/c/include`；手机的用 `aarch64-linux-gnu-gcc` 或 Yocto 导出的 SDK），放在项目的 `native/<架构>/<名字>.so`（`-native DIR` 指向别处）；`kario build` 拷进 `lib/<架构>/`，缺 `arm64` 时提醒，`kario package` 缺 `arm64` 就拒绝。`kario run`（Node）和 `kario test` 经 `kario-native.node`（`sdk/ts/node/native.c`，Node-API，由 `kario` 用本机的 C 编译器现编）加载同一个 `.so`，VS Code 的调试器照样断在 TypeScript 里；`kario run -engine jsrt` 在 kario-jsrt 里跑，C 代码用 gdb 附加。留着没剥符号的库（`-g`，链接时带 build-id，多数工具链缺省就带）：`kario symbolize -so native/ crash.json` 把崩溃记录（或日志、商店的崩溃列表）里的帧变成函数和 `文件:行`，按 build-id 找库，不要外部工具。Node 下不封可执行内存，崩溃也没有调用栈 |
| 审核 | 带 `native` 的应用每个版本都进人工审核，照原生应用审（[33](33-app-guidelines.md) §2.2）；商店的「详情」页和安装确认框写明含原生代码；更新新带了原生模块时不在后台自动装，要用户确认 |

示例：`examples/imgproc`（C 写的方框模糊加同样的 TypeScript 版本，`kario test` 4 个用例，自测里从商店安装、比较两边的速度）。

### 9.4 网络（`fetch`、`WebSocket`）

TypeScript 应用自己联网用 `kario` 模块的 `fetch` 和 `WebSocket`（`import { fetch, WebSocket } from "kario"`，KarioUI 也导出它们），连同 `Blob`、`File`、`FormData`、`Headers`、`Request`、`Response`（本节后面的表），是网页接口的子集。设备上在 `kario-jsrt` 里经 libcurl（`jsrt/src/net.c`、`ws.c`：每个请求、每条连接在自己的工作线程里，有了进展经 eventfd 叫醒事件循环），开发机的 Node 下用 Node 自带的 `fetch` 和套接字（`sdk/ts/node/net.mjs`），两边规则、上限和出错的文字一样，`jsrt` 的 `TestFetch` 和 `TestNodeFetch`、`TestNet` 和 `TestNodeNet` 用同一批情形核对；请求的上限（地址、头的个数和长短、body、重定向、同时 8 个，WebSocket 的地址和头也在内）由 `TestFetchLimits` 和 `TestNodeFetchLimits` 核对：正好在上限上的发得出，多一个字节、一个头、一次的被拒。地址和头按 UTF-8 的字节算，以前 Node 下按 UTF-16 的码元算，不是 ASCII 的长地址、长头在 Node 下发得出、手机上被拒；头里不是 ASCII 的值以前 Node 下一个字符发一个字节、超过 U+00FF 的 reject（这几样在旧代码上失败）。地址、字符串对象里的头（名字或值）、`method`、`credentials` 里有 NUL 的，两个引擎都拒绝，和 `Headers` 一样；以前 kario-jsrt 把它们当 C 字符串读，到 NUL 就断，NUL 前面那截照发（`TestFetchLimits` 里这几样在旧的 kario-jsrt 上失败，头的值在旧的 Node 下也失败：Node 以前不查，交给它自己的 fetch，WebSocket 的握手更是原样发出）。请求从应用自己的进程发出：用应用的 uid、网络命名空间、按应用的防火墙和流量统计，和 Go 写的应用自己连网一样，不经 Shell 转。普通的请求随自测「教程的示例」在 QEMU 和一加 6T（2026-11-26）上跑过；两个方向的流式 body、取消、Cookie、`WebSocket` 在开发机上测过（单元测试 ✓，kario-jsrt 在本机的 libcurl 7.61 上、也在按镜像的选项编出的 libcurl 8.19.0 上各跑过：oe-core wrynose 的配方，不带 WebSocket、HTTP/2 和公共后缀表）；QEMU 上自测「TypeScript 应用自己的网络在真的沙箱里」✓（2026-11-27 夜间链 r86：流式读响应、取消、Cookie、`WebSocket` 回声），流式上传的 body 在 QEMU 上**还没跑**；都**未上真机**。

| 项目 | 规则 |
|------|------|
| 权限 | 清单要有 `net`（安装时给，用户能在「设置 › 隐私与安全 › 应用权限 › 网络」里关掉）；没有时 `fetch` 一律拒绝（`fetch: the app's manifest does not ask for the "net" permission`），`new WebSocket` 抛同样的话；用户关掉网络时连不出去 |
| 地址 | 只许 `https://`；`http://` 只许本机回环（`localhost`、`127.x`、`[::1]`），开发调试用；不许带用户名密码、空格和控制字符（NUL 也算），至多 8 KB（UTF-8 的字节） |
| 证书 | 系统的 CA（镜像里的 `ca-certificates`，libcurl 的 `/etc/ssl/certs/ca-certificates.crt`），不能关掉校验。libcurl 只推荐这个包，所以 `kario-jsrt` 的包自己依赖它（`TestFetchSystemCAs` 查配方），不带推荐包的镜像也有；开发机上的测试换成测试的 CA（`KARIO_JSRT_CA_FILE`，Shell 从不设它，应用改不了自己的环境）。自测「TypeScript 应用经系统的 CA 连 HTTPS（真的沙箱）」（只在 QEMU 上：要真的沙箱、可写的根文件系统）走系统的这条路：测试服务器（`fetch-server`）另在一个空闲端口上说 `https://`，证书由它自己的机构签发；`fetch-trust on` 把这个机构加进镜像的证书包（加在 `/etc/ssl/certs/ca-certificates.crt` 后面，`off` 和用例结束时截回原来的长短），沙箱里的 `examples/netcheck` 不带 `KARIO_JSRT_CA_FILE`：加进以前它的 `https://` 被拒、页面说「证书不可信」，加进以后流式读、取消、Cookie、`wss://` 回声都过，证书自己签自己的服务器（`tls-server`）照样被拒；这一条同时证明了 libcurl 编进去的证书包路径、Landlock 让应用读 `/etc` 下的它、镜像里有 `ca-certificates`。QEMU 上 ✓（2026-12-12，和「TypeScript 应用自己的网络在真的沙箱里」一起单独跑；镜像的 libcurl 拒绝时说 `SSL certificate OpenSSL verify result: unable to get local issuer certificate (20)`，对自己签自己的说 `… self-signed certificate (18)`）；**未上真机**（A/B 的手机根文件系统只读，用例跳过；手动的步骤见 [47](47-6t-checklist-part1.md) §14.12） |
| 方法 | `GET`（缺省）、`HEAD`、`POST`、`PUT`、`PATCH`、`DELETE`、`OPTIONS`；`GET`、`HEAD` 不能带 body |
| 头 | 一个字符串对象、`Headers` 或 `[名, 值]` 对；至多 64 个，名字是 token，值不能换行、不能有 NUL（`fetch: a header value with a line break or NUL, or over 8 KB`），名字加值至多 8 KB（UTF-8 的字节）；不是 ASCII 的值按 UTF-8 的字节发；`Host`、`Content-Length`、`Transfer-Encoding`、`Connection` 这类网络自己设的不许写 |
| body | 字符串按 UTF-8 发，没写 `Content-Type` 时是 `text/plain;charset=UTF-8`；`ArrayBuffer` 或类型化数组原样发；`Blob` 原样发，没写 `Content-Type` 时用它的 `type`；`FormData` 按 `multipart/form-data` 发（`Content-Type` 带分界）；至多 4 MB。`Uint8Array` 的 `ReadableStream`（带 `duplex: "half"`，网页的 fetch 也这么要求）按网络收的快慢分块（chunked）发，多长都行：运行时只在等着发的不到 256 KB 时才往前读（所以最多占这么多，加上越过它的那一块），所以一个永不结束的流发给一个不读的服务器，也只读到网络收下的那么多；一个响应的 `body` 可以接着当另一个请求的发。块不是字节（`fetch: the body's stream gave a chunk that is not bytes …`）、流出错（`fetch: the body's stream failed: …`，它的错误是 `cause`）、流已被锁住、没写 `duplex`、`GET` 或 `HEAD` 都 reject；请求失败、被取消、或者 body 还没发完回应就结束了的时候，流被取消（带上原因）。也可以整个交一个 `Request`：`fetch(request, 选项)`，选项盖过它的 |
| 重定向 | `GET`、`HEAD`、`POST` 跟着走，至多 5 次（再多 reject：`fetch: more than 5 redirects`），只往 `https://` 走；`POST` 遇到 301、302、303 改成 `GET`、不带 body（和浏览器一样）；别的方法拿到 3xx 本身，body 是流的请求也一样（它只发一遍） |
| 回来的 | 一个 `Response`（下面的表）：`ok`、`status`、`url`、`redirected`、`headers`、`body`、`text()`、`json()`、`arrayBuffer()`、`bytes()`、`blob()`，响应头一到就兑现；`headers` 是只读的 `Headers`，名字小写，同名的用「, 」连起来，每个头照旧也是它小写名字的属性（`res.headers["content-type"]`；和 `Headers` 的方法同名的头只能 `get()`；`__proto__`、`constructor` 也是普通的头）。回应头里有 NUL 时 fetch 失败（`fetch: Nul byte in header`，两个引擎一样），有别的控制字符、名字不是 token、没有冒号或是折行时也失败（说法两个引擎不同；折行 Node.js 22 的 fetch 接上收下）；回应头两个引擎都至多收 64 KB 左右（数法差几个字节），多了 fetch 失败（`fetch: the response's headers are over 64 KB`，两个引擎一样；Node 自己至多 16 KB，`kario run`、`kario test`、`kario preview` 起 Node 时给它 `--max-http-header-size=65536`）；还不一样的：只用 LF 换行的回应 kario-jsrt 收、Node 拒绝，头里不是 ASCII 的字节 kario-jsrt 当 UTF-8 读、Node 当 Latin-1 读（[17](17-app-sandbox.md) §9.4）；`statusText` 是 ""，`type` 是 `basic`，不能 `clone()`。body 二选一：整个读（`text()`、`json()`、`arrayBuffer()`，至多 8 MB，可以读多次），或者当流读（`res.body` 是 `ReadableStream`：`res.body.getReader().read()`、`for await (const chunk of res.body)`，一块至多 64 KB，总长不限）；选了一种，另一种 reject。运行时最多比应用多读 256 KB，应用读得慢时不再从网络收（TCP 背压），所以多长的下载也只占这么多内存；`body.cancel()` 停掉传输。没人拿着的响应被回收时，没读完的传输也停掉 |
| 时间、并发 | `timeout`（毫秒，1 到 120000，缺省 30000）管到响应头到达，整个读 body 时一直管到读完（都从发出时算；body 从流来时从它最后发出的字节算，所以流这么久不出数据就失败：`fetch: no data from the body's stream for the timeout`）；当流读时改管安静：应用在等下一块、这么久没来一个字节就失败（`fetch: no data for the timeout while the body was read`）。同时至多 8 个，读完、取消、出错或被回收才算完；多的不排队，马上 reject（`fetch: at most 8 requests at a time`） |
| 取消 | `signal`（`AbortController` 的、`AbortSignal.timeout(ms)`，或用 `AbortSignal.any([...])` 合起来的几个）：任何时候都能取消，发 body、读 body 的时候也行；不管走到哪一步（查名字、连接、等服务器、收发数据），传输马上停：每个请求的工作线程在自己的 libcurl multi 句柄上推传输，经 eventfd 叫醒；请求的连接和它在 8 个里占的位子随即放掉（以前要等 libcurl 下一次进度回调，在 libcurl 8.19 上最多一秒，「连接时取消 8 个、再发第 9 个」的用例在旧代码上就在那儿失败）；从流发的 body 带着原因被取消；`fetch` 和读 body 的 Promise reject `signal.reason`：缺省是 `name` 为 `AbortError` 的 `Error`（`This operation was aborted`），`timeout` 的是 `TimeoutError`，应用给了原因就是它 |
| Cookie | 缺省不收不发：`credentials` 缺省是 `same-origin`（浏览器的缺省），应用不是网页来源，于是和 `omit` 一样，也和 Node 的 `fetch` 一样。`credentials: "include"` 用应用自己的 Cookie 罐，规则是 libcurl 的（RFC 6265；Node 下的罐 `net.mjs` 照镜像里 libcurl 8.19 的做）：`Domain`（没有时只归这个主机；指向别的域或只有一段的拒收）、`Path`（缺省是请求的目录；路径长的先发）、`Secure`（只经 `https://` 收发，用镜像的 libcurl 和在 Node 下，本机回环 `localhost`、`127.0.0.1`、`[::1]` 也算，和浏览器一样）、`Expires` 和 `Max-Age`（`Max-Age=0` 删掉）、`__Secure-` 和 `__Host-` 前缀（旧的 libcurl，比如开发机上的 7.61，这些前缀和回环的规矩都不管）；不安全的来源发的 Cookie 盖不掉 `Secure` 的。发出匹配的，收下 `Set-Cookie`，重定向的每一跳都照办。`SameSite` 用不上（应用没有站点之分，每个请求都是它自己的），`HttpOnly` 也用不上（没有网页脚本）。镜像的 libcurl 没有公共后缀表（`--without-libpsl`），所以指向带点的公共后缀（`co.uk`）的 `Domain` 也收，只进这个应用自己的罐。罐在数据目录里（`kario-cookies.txt`，libcurl 的 Netscape 格式，JavaScript 看不到路径），别的应用看不到（每个应用的数据目录是它自己的，[17](17-app-sandbox.md)）；有期限的跨进程保留，会话 Cookie 只活到进程结束。WebSocket 的握手不带 Cookie。没有清空罐的接口，「设置」里也没有按应用清数据、可以挂上去的地方（只有恢复出厂）；卸载应用时随数据目录一起删掉，要删某个由服务器发过期的 `Set-Cookie` |
| 出错 | 请求不合规则、连不上、超时、证书不对、太大，都是 reject 一个 `TypeError`，消息以 `fetch: ` 开头；404 之类是正常的回应（`ok` 为 false）；取消见上。证书不对时两个引擎的消息里都有 `certificate`（kario-jsrt 是 libcurl 的话，随版本不同：镜像里的是 `fetch: SSL certificate OpenSSL verify result: unable to get local issuer certificate (20)`，旧一些的 libcurl 说 `fetch: SSL certificate problem: self-signed certificate`；Node 下是它的 TLS 的话；`TestFetch`、`TestNodeFetch` 查这个词），没有 `code`：`examples/netcheck` 凭这个词用用户的话说「证书不可信」 |
| 网络不在 | 应用现在没有能用的网络（`net.state` 的 `offline`，§4.7；怎么算见下）时，新的 `fetch` 马上 reject 一个 `TypeError`：`fetch: offline (no network the app may use now)`，它的 `code` 是 `"offline"`，不再等到 `timeout`；Shell 说没网的那一刻，还在等响应头的请求（查名字、连接、TLS、发请求、等服务器）也这样马上失败。手机换了网络（`net.state` 事件的 `moved`：Wi-Fi 换到移动数据或反过来、换了 Wi-Fi 网络、地址变了）时，还在等响应头的请求马上失败：`fetch: the network changed before the response came`，`code` 是 `"network_changed"`（换到没网时是 `"offline"`），它们的连接走的是旧的网络。已经在收 body 的请求不动，它的连接真断了才照原样失败（超时、连接出错）；到本机回环（`localhost`、`127.x`、`[::1]`）的请求两样都不管。`code` 是错误自己的、可枚举的属性（类型 `FetchError`、`FetchErrorCode`，`ui.FetchError*`），别的失败没有 `code`。怎么重试：`network_changed` 马上再发一次（新的连接走新的网络）；`offline` 等一个不带 `offline` 的 `net.state` 事件再发（不在运行时错过的，下次启动或解冻时补上），不要立刻循环重试，界面上说没有网络。启动时就没网的应用：Shell 收到它的 `hello` 后先在循环外看一眼网络（Wi-Fi、无线电、不在 Wi-Fi 上时的缺省路由，按下面同样的算法），看完才发 `start`；没网时 `start` 的 `net` 带上紧跟着发的那个 `net.state` 事件的值（§2），两个运行时在调 `start` 的处理函数之前先读它，所以处理函数里马上发的 `fetch`、新建的 WebSocket 也马上以 `"offline"` 失败，不去连。以前 `start` 先到，`net.state` 事件要等 Shell 看完网络才到，这中间发出的请求照样去连：连不上时报的是别的错（没有 `code`），开发机上被挡的移动数据甚至连得通。这一眼最多等 100 毫秒（`shell/netmove.go` 的 `netStartWait`；一般运行时还在加载应用时就看完了，等的时间和它加载重叠）；没看完的（iwd 不回答）不带 `net` 先启动，看完了照旧补一个事件。没有 `net` 权限的应用不等。Go 应用（`sdk`）照样收到 `start` 的 `net` 和事件，但 SDK 不用它们，Go 应用自己的连接不跟 `offline`、`moved`（**未实现**）。手机上怎么算没网：无线电报的既没有 Wi-Fi 也没有移动数据连接（飞行模式也在内），而且内核在回环以外的任何网卡上都没有能用的缺省路由（哪张路由表都算；单播，下一跳没死、网卡有载波）；或者在移动数据上、它的移动数据被挡（只用 Wi-Fi、自己的上限用完、后台数据关着又不在屏幕上），而且能用的缺省路由全走基带的数据网卡（telephonyd 报的那些）。所以走别的网卡的缺省路由（开发用手机经 USB 连电脑上网、USB 有线网卡、自带缺省路由的 VPN、无线电还没报上来的 Wi-Fi）让所有应用都不算没网；走基带网卡的，telephonyd 还没说连上（6T 的基带还在起来）时也让移动数据没被挡的应用不算没网。按应用的防火墙在起作用时，被挡的应用走 Wi-Fi 以外网卡的连接照旧马上被拒（`EPERM`，只用 Wi-Fi 的规则），不算没网。Shell 读不到路由时当作有路可走：错说有网只让请求多等到 `timeout`，错说没网却丢了一个能用的网络。Shell 在循环外经 rtnetlink 读路由（`shell/netroute.go`），每次看网络时读，内核的路由事件一阵过去后（最后一个之后 2 秒，`netwatch.go`）也读，应用的 `offline` 因此变了就告诉它（不算 `moved`）；只有应用的 `offline` 跟着路由走，状态栏、流量统计、按流量计费的网络、等网络的后台任务照旧跟无线电。只靠 Shell 告诉的：网络在、连接却被吞掉（不回应的网关、强制门户）时照旧等到 `timeout`；Shell 是旧的（不发 `offline`、`moved`）时也和以前一样。Node 下（`kario run`）错误和 `code` 一样，跟的是开发用 Shell 的 `net.state`，不看开发机自己的网络变化；那里的无线电是模拟的，`none` 不算没网，被挡的移动数据算；`kario test` 的 `fetch` 是测试给的回应，不跟 `net.state`。开发机上两个引擎同一批测试（`jsrt` 的 `TestFetchOffline`、`TestNodeFetchOffline`：起来就没网、本机回环照通、连接中换网络、换到没网、收着 body 时换网络照收完，前两样在旧代码上失败；`TestOfflineAtStart`、`TestNodeOfflineAtStart`：`start` 带着没网的 `net`，`start` 的处理函数里的 fetch 和 WebSocket 在 `net.state` 事件发出之前就以 `"offline"` 失败、服务器什么也没看到，之后有网照通，不带 `net` 的 `start` 照通，两个引擎在旧代码上都失败（请求去连了，一直等着）；Shell 的 `TestNetStateWithStart`：有 `net` 权限的应用的 `start` 等那一眼、没网时带 `net`、同样的事件跟着，看不完的等过了时限不带 `net` 启动、看完再告诉，没有 `net` 权限的马上启动，在旧代码上失败；`TestNetMoveTellsApps`、`TestNetStateEvents`、`TestNetOfflineRoutes` 用假的路由表：没有缺省路由算没网，经 USB 上网不算，telephonyd 还没说连上时走基带网卡不算、移动数据被挡的应用除外，移动数据被挡而有走 Wi-Fi 的路由不算，读不到路由不算，只有路由变了也告诉应用，这几样都在旧代码上失败；`TestDefaultRouteLinks`：内核的哪些路由算数），**未上真机**（经 USB 上网、VPN、6T 的基带还没说连上时都在内，启动时就没网的那一眼在手机上要多久也在内）；没有自测用例：QEMU 的无线电是模拟的（也不读它的路由），没网和换网络都造不出来；被挡的移动数据在那里算没网，但自测的测试服务器都在本机回环上，回环的请求不管没网 |
| 测试 | `kario test` 不连网络：`launch({ fetch: (req) => ({ status, headers, body }) })` 给回应，`body` 也可以是分块的异步迭代器（测流式读），回应的 `Set-Cookie` 进 Cookie 罐；`app.fetches` 是应用发过的请求（`FormData` 的 body 是发出去的 multipart 字节，从流发的 body 是它的全部字节）；没给时 `fetch` 失败。WebSocket 连到测试自己的服务器（下面的 `WebSocket` 表） |

`WebSocket` 是浏览器的接口，加了一个参数：

| 项目 | 规则 |
|------|------|
| 接口 | `new WebSocket(url, protocols?, { headers?, signal?, keepalive? })`；`readyState`、`protocol`、`bufferedAmount`、`send()`、`close(code?, reason?)`、`onopen` / `onmessage` / `onerror` / `onclose` 和 `addEventListener`；消息是字符串或 `ArrayBuffer`（`binaryType` 只有 `arraybuffer`：收到的不是 `Blob`，`send` 也不收 `Blob`）。第三个参数浏览器没有：握手的头（fetch 的规则，不许 `Sec-WebSocket-*`，协议名走第二个参数）、取消和保活（下面） |
| 权限、地址 | 同 fetch：要 `net`；只许 `wss://`，`ws://` 只许本机回环；不许片段（`#`）；系统的 CA。地址、协议名（token，不重复，至多 16 个）、头不对时构造函数抛错（`SyntaxError`、`TypeError`），连不上是异步的 `error` 和 `close` |
| 怎么连 | kario-jsrt：libcurl 只负责连上（`CONNECT_ONLY`，fetch 的那套 TLS 和 CA，只说 HTTP/1.1），握手和分帧运行时自己做（`jsrt/src/wsframe.c`），所以不依赖 libcurl 的 WebSocket，镜像里的也没有（oe-core 的 curl 8.19.0 配方没开 `websockets` 这个 PACKAGECONFIG，即 `--disable-websockets`）；Node 下经 `node:tls` 和同样的分帧。不带 Cookie；服务器的 ping 自动回 pong |
| 上限 | 同时至多 4 个；收到的一条消息（分片合计）至多 4 MB，帧头一说超过就让连接失败（1009），不先分配；发出的一条至多 4 MB，等着发的至多 16 MB（`bufferedAmount`），超过时 `send` 抛 `RangeError`；收到了、还没交给应用的至多 8 MB，超过就不再读套接字（TCP 背压），应用忙的时候服务器怎么狂发也撑不爆内存；握手 30 秒，回应头至多 64 KB；关闭握手等 5 秒 |
| 服务器不守规矩 | 带掩码的帧、保留位、不认识的操作码、分片的或超过 125 字节的控制帧、不是 UTF-8 的文本、不合法的关闭码：先 `error`（`message` 写明），再 `close`（1002、1007 或 1009，`wasClean` 为 false），运行时回服务器同样的关闭码；握手不对（不是 101、`Sec-WebSocket-Accept` 不对、选了没提的协议或扩展）：`error` 再 `close` 1006 |
| 关闭、取消 | `close(code, reason)`：`code` 是 1000 或 3000 到 4999，`reason` 至多 123 字节；服务器先关时回同样的关闭码，`close` 事件带它的码和原因、`wasClean` 为 true；连接断了、服务器 5 秒不回关闭是 1006。`signal` 取消时马上断开，不等关闭握手（`close` 1006，原因 `aborted`），libcurl 还在连接时也一样：它的套接字被关掉（还在查名字、没有套接字时，到 libcurl 下一次进度回调）；以前连接中取消要等连接结束，最多它的 15 秒（这个用例在旧代码上失败）。连着的 WebSocket 由运行时拿着（像浏览器），关了以后应用不拿着就回收 |
| 网络不在 | 和 fetch 还在等响应头的请求一样（上面的表）：应用没网时新建的、不到本机回环的不去连就失败，启动时就没网的应用在 `start` 的处理函数里新建的也是（`start` 的 `net`，`TestOfflineAtStart`）；Shell 说没网或者手机换了网络时，还在开头握手的马上失败，不等握手的 30 秒：先 `error`，`message` 是 `offline (no network the app may use now)` 或 `the network changed before the connection opened`，`code` 是 `"offline"` 或 `"network_changed"`（`ErrorEvent.code`，fetch 的码；别的错误没有），再 `close` 1006，原因同上，`wasClean` 为 false。保活的也一样：没网时新建的不叫系统去拨，`net.keepalive` 还没回就失败的，套接字来了就关掉并告诉系统 `close: true`。已经连上的 WebSocket 不动，它的连接真断了才照原样失败；到本机回环的两样都不管。Node 下一样。两个引擎同一批测试（`jsrt` 的 `TestWebSocketOffline`、`TestNodeWebSocketOffline`：没网时新建、服务器拖着握手时换网络和没网、服务器看到连接断开、本机回环的握手换网络照通、连上的换网络和没网照用；没网时新建和握手中换网络在旧代码上失败；保活的几样在 `TestKeepaliveWebSocket`、`TestNodeKeepaliveWebSocket` 里，没在旧代码上跑），**未上真机** |
| 保活 | `keepalive: every_s`（60–3600 的整秒，清单还要有 `keepalive`，没有或不合规时构造函数抛 `TypeError`）：应用唯一的那条冻结时系统看着的连接（[21](21-push.md) §8.3）。运行时用地址里的主机和端口调 `net.keepalive`（§4.7，一次一个），系统以应用的 uid 拨号、留一份、把套接字交给运行时，运行时在上面说 TLS 和 WebSocket；冻结时来了消息系统解冻它，整条交给 `message`；心跳等 `keepalive` 事件的 `beat` 再发（§5）。开第二个就换掉第一个（关闭码 1001，原因 `replaced`）；结束时运行时告诉系统 `close: true`。`kario test` 里和别的 WebSocket 一样连测试自己的服务器。两个引擎同一批测试（`jsrt` 的 `TestKeepaliveWebSocket`、`TestNodeKeepaliveWebSocket`）；示例 `examples/keepalive-ts` |
| 测试 | `kario test` 里 `wss://`、`ws://` 到哪儿都连到测试自己的服务器上（`sdk/ts/node/wstest.mjs`，一对内存里的套接字，运行时对它和对真的服务器说同样的握手和分帧），不连网络：`launch({ websocket: (req) => ({ protocol }) })` 决定握手（`req` 有 `url`、`protocols`、`headers`；回 `{ status: 403 }` 就拒绝，应用得到 `error` 再 `close` 1006；不给时一律接受、不选协议），`await app.websocket()` 是应用开的下一条连接的服务器那头：`messages`、`await next()`（下一条消息）、`send(文本或字节)`、`ping()`、`close(code, reason)`（应用回关闭，`wasClean` 为 true）、`drop()`（连接断了，1006）、`sendRaw(字节)`（测不守规矩的服务器）、`await closed`（结束时的码和原因）；`app.websockets` 是全部连接。`cmd/kario` 的 `TestKarioTestNetwork` 用一个真的工程跑过：握手的地址、协议、头，两个方向的文本和二进制，ping，应用先关、服务器先关，被拒的握手，断掉的连接（以前这里的连接马上以 1006 结束，这个用例在旧代码上失败） |

服务器发来的帧由 `tools/cfuzz` 的 `FuzzWebSocketFrames` 模糊测试（[17](17-app-sandbox.md) §9）。示例：教程的便签（`examples/karioui-notes`，[34](34-app-tutorial.md) §7.1）把推送令牌 POST 给自己的服务器；自测「教程的示例」里对着本机回环上的测试服务器发、核对服务器收到了。自测「TypeScript 应用自己的网络在真的沙箱里」（只在 QEMU 上：要真的沙箱）用开发商店装的 `examples/netcheck` 对着同一个测试服务器（`shell/fetch_headless.go`）流式读响应、取消服务器扣着不答的请求（服务器看到连接断开）、Cookie 只在 `include` 时收发、有期限的跨进程而会话的不跨、WebSocket 回声，在 arm64 的 kario-jsrt 和镜像的 libcurl 上都过了（2026-11-26）；「TypeScript 应用经系统的 CA 连 HTTPS（真的沙箱）」让它对着同一个服务器的 `https://` 再做一遍（上面「证书」一行）。`netcheck` 先要服务器的根（`GET /`），连不上就在页面上说为什么、不做检查：证书不可信的用用户的话说（消息里有 `certificate`，上面「出错」一行），别的照登消息。`Blob`、`File`、`FormData`、`Headers`、`Request`、`Response`（`import { Blob, FormData, Request, Response } from "kario"`，KarioUI 也导出），网页接口的子集，两个引擎跑的是同一份 JavaScript（`sdk/ts/node/web.js`），kario-jsrt 上的全局 `ReadableStream` 也是它的（Node 下用 Node 自己的，那边这些类也用它）：kario-jsrt 在应用第一次用到它们或 `fetch` 时才编译它（36 KB，开发机上编译约 3.5 ms），用不到的应用启动时一点不多花；在那以前模块导出的是替身，`new`、`instanceof`、继承、静态方法都转给真的，编好以后真的顶替它们（import 是活绑定），全局的 `ReadableStream` 是一个照此办理的访问器。开发机上两个引擎都测过（`jsrt` 的 `TestFetchWeb`、`TestNodeFetchWeb`：离线的各类、在第一次用之前就取到的替身、`FormData` 由 Go 的 multipart 解析器收、带类型的 `Blob`、`Request` 和盖过它的选项、`fetch` 回来的 `Response` 和照旧能用的属性写法；`TestNet`、`TestNodeNet`：`ReadableStream` 和 Node 的对照，答案一样），QEMU 上**还没跑**，**未上真机**。

| 类 | 有的 | 没有的 |
|------|------|------|
| `Headers` | 由 `Headers`、字符串对象或 `[名, 值]` 对构造；`append`、`set`、`get`、`has`、`delete`、`getSetCookie`、按名字排序的 `entries` / `keys` / `values` / `forEach` / 迭代；名字不分大小写，存成小写；名字不是 token、值带换行或 NUL 时抛 `TypeError` | 只有一种 guard：网络来的响应头只读 |
| `Blob`、`File` | 由字符串（UTF-8）、`ArrayBuffer`、类型化数组和 `Blob` 拼成；`size`、`type`（小写，不是可打印的 ASCII 就是 ""）、`slice`、`text()`、`arrayBuffer()`、`bytes()`、`stream()`（`ReadableStream`，每块至多 64 KB）；`File` 多 `name`、`lastModified` | `URL.createObjectURL`；行尾转换（`endings`） |
| `FormData` | `append`、`set`、`get`、`getAll`、`has`、`delete`、迭代；`Blob` 变成 `File`（名字是给的文件名、它自己的，或 `blob`）；当 body 时按 `multipart/form-data` 发（RFC 7578，和浏览器一样：16 个随机字符的分界，字符串值里的换行变成 CRLF，名字里的 `"`、CR、LF 写成 `%22`、`%0D`、`%0A`） | 从表单元素构造；从 body 读回（`formData()`） |
| `Request` | `new Request(地址或 Request, 选项)`：fetch 的选项（方法、头、body、`signal`、`credentials`、`timeout`、`duplex`，body 是流时要它）；方法只许 fetch 的 7 个，`GET`、`HEAD` 不能带 body，构造时就抛；地址的规则 `fetch` 时才查；读 body（`text()` 等）、`clone()` | `mode`、`cache`、`redirect`、`referrer`、`integrity`、`keepalive`：应用不是网页来源，也不缓存；body 是流的不能 `clone()` |
| `Response` | `new Response(body, { status, statusText, headers })`（`status` 200 到 599，204、205、304 不带 body；body 可以是流）、`Response.json()`、`Response.redirect()`；`ok`、`status`、`statusText`、`headers`、`url`、`redirected`、`type`、`body`（`ReadableStream`）、`bodyUsed`、`text()`、`json()`、`arrayBuffer()`、`bytes()`、`blob()`；整个读可以读多次（同 fetch 的；给的是流时读一遍、留下字节），当流读过就不能再整个读；内存里的能 `clone()` | `Response.error()`；网络来的不能 `clone()`（再整个读一次就行），body 是流的也不能；`formData()` |
| `ReadableStream` | 全局的，什么值都行：源的 `start`、`pull`、`cancel`，策略的 `highWaterMark`、`size`，控制器的 `enqueue`、`close`、`error`、`desiredSize`；`getReader()`（`read`、`releaseLock`、`cancel`、`closed`）、`locked`、`cancel`、`for await` 和 `values({ preventCancel })`（提前跳出循环就取消）、`ReadableStream.from`（可迭代或异步可迭代的） | 字节流（`type: "bytes"`、BYOB 读者）、`tee`、`pipeTo`、`pipeThrough`（没有 `WritableStream`、`TransformStream`）；Node 的有，手机上的没有 |

没有的：WebSocket 的压缩扩展（permessage-deflate）、经 HTTP/2 的 WebSocket、WebSocket 的 `Blob` 消息、WebSocket 握手带 Cookie；body 是流时跟着重定向走；`URLSearchParams` 当 body（QuickJS 没有 `URL`）；上表各类「没有的」一列。

## 10. 测试

Shell 自带无界面的脚本运行器，同一份脚本能跑在终端、像素渲染器（`--gui`）和设备开机自测上：

```bash
make build
build/usr/bin/phone-shell --dev-app DIR --script my-app.script   # 你的用例测你的应用，DIR 是 kario build 编出来的目录（下面）
build/usr/bin/phone-shell --selftest                    # 系统自带的用例
build/usr/bin/phone-shell --selftest --only '视频' --junit report.xml   # 只跑名字匹配的用例，写 JUnit 报告
build/usr/bin/phone-shell --selftest --keep-going      # 一个用例失败后接着跑（手机从头起），最后列出所有失败
```

常用命令：
- 按键与输入：`key <键> [次数]`（含 `call` 通话键、`end` 挂断键）、`type <文字>`；
- 等待：`wait <文字> [毫秒]`、`wait-re <正则> [毫秒]`（会往前走的文字，如播放位置；两者也认上一次输入之后出现过、已经消失的提示条）、`gone <文字>`、`at <界面编号>`；
- 截图：`snap <名字>`；
- 系统状态：`appstate <应用> frozen|running|stopped`、`audio <类别>`、`frames <帧数>`；
- 模拟外部事件：`push <应用> <标题> | <正文> | <数据>`（扮演你的服务器）、`tel ring <号码>`（模拟来电）、`timeshift <秒>`。

完整列表在 `shell/headless.go` 文件开头。

给 §9.2 `kario new notes` 出来的应用（模板的计数器）写的用例：`--dev-app` 把应用放进系统的应用里，ID 相同就顶替那个，和 `kario run` 一样；`--script` 时 Shell 自己不打开任何应用，所以用例像用户那样从主菜单的搜索打开它，`PHONE_LANG=en` 让手机以用例文字的语言启动。

`my-app.script`：

```
== the counter counts
sleep 800
at sys.idle 5000
type /
type notes
key enter
at com.example.notes/main
wait Tapped 0 times
key enter
wait Tapped 1 times
```

在 `notes` 的上一级目录里，源码树在 `~/code/kario-os/kario`（[35](35-quickstart.md) §0）：

```bash
kario new notes                # §9.2 建过就不用
kario build notes              # 编进 notes/build
PHONE_LANG=en ~/code/kario-os/kario/build/usr/bin/phone-shell --dev-app notes/build --script my-app.script
```

```
notes/build: main.js 4.9 KB, locale es zh-Hans zh-Hant
…
PASS  the counter counts  (1.0s)
…
PHONE-SELFTEST-RESULT: PASS (1/1 cases)
```

用例失败时那一行是 `FAIL`，结尾的 `PHONE-SELFTEST-FAILED:` 给出用例名和原因（脚本的第几行），再打出各服务的日志，Shell 以状态 1 退出。

## 11. 兼容测试（给设备厂商）

```bash
make cts     # = phone-shell --cts build/cts-report.json
```

16 个处理器以上的开发机上 `make cts` 加 `--parallel`：脚本的各段同时跑，每段一份签了名的报告（`build/cts-report-<段>.json`），`phone-cts-verify --root-beside` 一起查，和 QEMU 的开机自测一样（[40](40-testing.md) §2）；交给认证方的是一次跑完整份的一份报告（`make cts CTS_PARTS=0`）。

- **跑什么**：整套自测，加上兼容测试用例。兼容测试应用 `com.phone.ctsprobe`（`cts/probe`）只在这个模式下安装，它检查：
  - 没声明权限的能力一律被拒绝；
  - 后台任务的间隔不能少于 15 分钟，能登记和取消；
  - 有电话权限的应用能自己接听和控制通话；
  - 沙箱自检的每一项（和设置应用同一份 `sandbox.SelfChecks`）；
  - 超出内存上限时只结束它自己，并提示原因；
  - 卡住时系统提示「没有响应」，可以等它恢复，也可以关闭它；
  - 崩溃后系统留下记录，设置里能看到；
  - 前台应用能提示屏幕刷新率（`display.hint` 回答面板现在的刷新率），两种一起发被拒绝；一下子发出 16 个（不等回答），准许的不多于一次的上限加上答完这些的时间里补回的（§4.12）：慢的设备答一个的工夫就补回一个，全准许了也不算不过；
  - 前台应用能跟着方向（`orientation.watch`）、再停下；没有加速度计的手机说没有，也算过；没有 `activity` 权限读不了步数（§4.15，2026-12-17，`cts/probe` 的 `TestOrientationCheck` ✓，在 `make cts` 里跑**未验证**）；
  - 没有对应权限时，不能装包、不能给自己授权、不能改系统设置、不能看相册里别人的照片，不能应答 NFC 读卡器（`nfc`）、不能看和改卡包（`nfc.state` / `nfc.set` 要 `system`）、不能读 NFC 卡或给它发命令（`nfc.read` / `nfc.transceive` 要 `nfc_reader`）、不能看和开关飞行模式、移动数据、个人热点，不能经蓝牙发文件，不能看、开始、停止或撤销从旧手机迁移（`radio.state` / `radio.set` / `hotspot.state` / `hotspot.set` / `bt.send` / `switch.*` 要 `system`），不能看、导入、连接、断开、删除 VPN、改它的始终开启和按应用或生成它的密钥对（`vpn.*` 要 `system`），不能排、看、取消定时通知（`notify.*` 要 `notifications`）；不要权限的 `locale.get`、`holidays.get`、`time.offsets` 答得出来，不认识的时区被拒绝；
  - 冒充不了系统界面（标题里有任何一种界面语言的「系统」一词，前面会加上应用名）；
  - 能力版本（§2.3）：`media.list@2` 分页列出 `media.list` 一次给全的，`media.list@1` 就是 `media.list`，系统没有的版本（`media.list@99`）被当作不认识的能力拒绝；
  - 应用自己的图片（§4.6）：经 memfd 交出的图解得出、尺寸对，坏了一半的被拒绝，`image.drop` 放得掉；
  - 密封存储（§4.1）：`keystore.seal` 封的，`keystore.unseal` 用同一个用途打得开、换个用途是 `ui.ErrSealInvalid`（2026-12-13，在 `make cts` 里跑**未验证**）；
  - 应用的设备认证带着风险信号（§4.1），Ed25519 和 SM2 两条链上都核验得过（`keystore.Judge` 不是 `none`），平台级别就是系统的，随系统来的探针不是开发版本（2026-12-08，`cts/probe` 的 `TestSignalsCheck` ✓，在 `make cts` 里跑**未验证**）。
- **灌装**：兼容测试开跑前，先模拟产线给设备灌装证书：一个代表认证方的 CA（`phone-provision`）签发设备证书，装进密钥服务（`csr` / `install_cert`），报告因此链到认证方的根，而不是设备自己生成的开发根。
- **报告**：JSON 格式，包括设备信息、每个用例的结果、每个能力的调用次数和成功、失败次数、从没被调用过的能力，以及 `skipped`：调用它们的用例都跳过了、所以没被调用的能力（各带那个用例和原因，比如手机上没有脚本能移动的位置接收机；它们和跳过的用例一样不让报告失败）；`sandbox` 是设备的内核缺了沙箱和应用生命周期的哪几层：内核版本、`missing`（不在起作用的保护）和 `fallback`（换了做法、什么也没少的），各带原因（[24](24-sku-framework.md) §7.5），这次运行用的内核不是设备系统自带的时还有 `foreign`（在别的系统上的 chroot 里测：缺的是那个系统的）。缺了保护照样可以 PASS，由认证方决定收不收；`phone-cts-verify` 把缺的一项项列出来。
- **通过的条件**：所有用例通过，并且 §4 里的每个能力都至少被调用过一次；一个能力的每个版本各算一个（`media.list` 和 `media.list@2`，§2.3）。新增能力或版本而没有补用例，兼容测试就不会通过。
- **报告有签名**：报告的 `attestation` 字段是设备密钥服务对报告摘要（去掉签名后的 JSON 的 SHA-256）做的设备认证，证书链连到根证书。厂商改动报告里的任何一项，签名就核对不过。认证方这样核对：

  ```bash
  phone-cts-verify --root root.pub cts-report.json   # 签名、证书链、结果都要通过
  ```

  兼容测试的报告用的是不带风险信号的认证（报告摘要是它的随机数）；应用的 `attest.get` 带不带风险信号由探针查（上面「跑什么」的最后一项）。
  `make cts` 开跑前用一个临时的 CA 模拟灌装（上一条），`phone-shell --cts` 把它的根另存为 `<报告>.root`，只用于演示；设备开机自测不灌装，根是设备第一次开机时自己生成的。量产时 CA 在认证方手里（HSM），认证方用自己手里的根核对，不信任报告里带来的任何东西。
- **认证按型号做一次**：厂商用这个型号的样机跑兼容测试，在认证方的门户上填企业名称、统一社会信用代码、型号，交上签了名的报告；认证方的后台当场核对签名连到它的根、结果是 PASS、设备没有解锁，工作人员审批后这个型号进公开的已认证名单（这部分服务不开源）。
- **每台设备只要灌装**：量产的每一台不再跑整套兼容测试，在产线工站上跑厂商自己的出厂测试，通过后联网领设备证书。工站读出设备的公钥申请（密钥服务的 `csr`），让设备对一个只用于这次请求的随机数做设备认证（应用名 `system.provision`，证明设备手里有这把密钥；启动状态要是绿色的，没有 Kario 的 bootloader 的开发机、QEMU 是模拟的，也收；黄色、红色、解锁的都不发证书：`keystore.VerifyPossession` 查，`keystore.CertifiableBoot`，[43](43-phone-partitions.md) §8.6），交给认证方的灌装服务；服务核对工站的令牌和配额、型号已经认证，用 CA 签发证书，工站装回设备（`install_cert`）。CA 的私钥只在认证方那里，工站拿不到；每一台的签发都有记录。开源的这一侧是 `keystore` 包的 `ReadCSR`、`AttestFor`、`AttestForSM2`、`AttestForP256`、`VerifyPossession`、`VerifyPossessionSM2`、`VerifyPossessionP256`、`(*CA).Certify`、`(*CA).CertifySecurity`（证书写上工站让设备在哪里生成的设备密钥：`software` 或 `tee`，`Certify` 写 `software`，§4.1）、`(*CA).CertifyLevels`（每条链写各自的级别，`keystore.Levels`：只有 Ed25519 的设备密钥在 TEE 里的手机，Ed25519 的证书写 `tee`、SM2 的写 `software`；`CertifySecurity` 给两条写同一个，证书一字不差，2026-12-14）、`InstallCerts`（`phone-provision` 是 CA 在手边时的本地版，测试用）；设备证书用 `|` 连起设备号和公钥，所以申请的设备号和每把公钥里都不能有 `|`，`Certify` 和 `VerifyPossession` 都不收，不然设备 `PH-x` 的 SM2 公钥 `Y|<钥>` 签出来就是设备 `PH-x|Y` 的公钥 `<钥>`（`keystore.CheckCSR`，2026-12-13）；申请的设备号还得是它那把 Ed25519 公钥的（`keystore.DeviceIDFor`，公钥照密钥服务给的写成标准 base64），`Certify` 和 `VerifyPossession` 都不收别的：推送网关的接管规则和防盗的绑定都认证书上的设备号，不然一台手机能拿自己的钥匙领到另一台设备号的证书、冒充它（`keystore.ErrCSRDeviceID`，2026-12-13）；`VerifyPossession` 只收 Ed25519 链上的认证（`alg` 是空的），SM2 公钥由同一个随机数在 SM2 链上的第二次认证证明（`AttestForSM2`、`VerifyPossessionSM2`；没领证书的密钥服务用开发用的 SM2 证书做这次认证，`VerifyPossessionSM2` 不看那张证书），不然 SM2 根对申请里写的任何 SM2 公钥都签；`factory.Provision` 两次都查（2026-12-13，宿主机测试 ✓，**未上真机**，[45](45-6t-checklist.md) §14.101），认证方的工站和灌装服务也两次都要、都查（kario-internal：`server/factory` 的 `Request.AttestationSM2`，`kario-storesrv` 的 `/v1/factory/provision` 缺这一份或它不对时 403、什么也不签，2026-12-14，宿主机测试 ✓，**未上真机**）；两次认证签的都是 `keystore.ProvisionMsg`（`phone-provision-v0|<设备号>|<随机数>|<启动状态>|<Ed25519 公钥>|<SM2 公钥>`，别的应用的认证还签 `AttestMsg`），两把公钥是密钥服务的后端自己填的，不是请求方给的，`VerifyPossession` 和 `VerifyPossessionSM2` 都对着申请里的两把公钥核对，所以设备号所属的 Ed25519 密钥为申请里的 SM2 密钥担保，SM2 密钥也为 Ed25519 的担保：以前两次认证都只签设备号、应用、随机数和启动状态，一个自己有 SM2 密钥的工站拿真手机 X 的 Ed25519 认证、再用自己的 SM2 密钥签一份，就能把自己的 SM2 密钥以 X 的设备号领到证书；旧格式（签 `AttestMsg`）的认证两条链上都不收（`keystore.ErrProvisionForm`），没有过渡期，比这一条旧的手机镜像领不了证书；TEE 后端上这条消息也是普通世界拼的、TA 用 `SIGN` 签（它不以 `kario-tee-keys-` 开头，TA 照签；只有 `TEEStatement` 是 TA 自己拼的）（2026-12-15，宿主机测试 ✓，**未上真机**）；申请里的 P-256 公钥（`device_pub_p256`，比它旧的密钥服务没有）由 Ed25519 根签证书（装回时是 `install_cert` 的 `cert_p256`；工站不给，手机就没有 P-256 链）：`Certify` 和 `CertifySecurity` 只要申请里有就签，`CertifyLevels` 要 `keystore.Levels.P256` 写了才签，级别的写法同 Ed25519 链；证明持有它的是同一个随机数在 P-256 链上的第三份认证（`AttestForP256`、`VerifyPossessionP256`，attest 接口的 `alg: "p256"`，[40](40-testing.md) §10.4），签的还是同一条 `ProvisionMsg`，里面只写 Ed25519 和 SM2 两把公钥：P-256 密钥替那两把担保，Ed25519 密钥却不替 P-256 担保，所以这份证明只在工站可信时够用（工站手里有 CA，像 `phone-provision` 和 `factory.ProvisionLevels`，申请里有 P-256 公钥时它们核对它）；认证方的商店（kario-internal）在灌装消息写上 P-256 公钥以前不给 P-256 密钥签证书，那是另一项改动，它灌装的手机没有 P-256 链（2026-12-19，宿主机测试 ✓，**未上真机**）；`keystore.CA` 的 Ed25519 钥可以是 HSM 里的（任何持有 Ed25519 钥的 `crypto.Signer`），SM2 钥还得是私钥本身（PKCS#11 没有标准的 SM2 机制）。工站经 USB 连手机见下一条；密钥放进 TEE 要随硬件做（**未实现**），在那以前工站只能写 `software`。工作人员在审核台看到申请（报告里的系统版本、用例数、能力覆盖、渲染器、测试设备号，可下载原报告），认证或带理由驳回，记进审计日志；厂商凭申请编号查进度（`GET /v1/certifications/<编号>`）；已认证的型号公开（`GET /v1/certified`：厂商、信用代码、型号、系统版本、认证时间）。没给 `--cert-root` 的后台不收申请。
- **产线上经 USB**（手机这一侧 2026-11-27 有了，QEMU 上跑过；工站（kario-internal）2026-11-28 起一次测几台，在开发机上对着真的测试程序跑过，也在网络命名空间里经真的内核链路跑过；都**未上真机**，也没接过真的 USB 硬件）：手机用内核命令行的 `kario.factory=1` 开机进工厂模式（只在钥匙库没领证书时有，威胁模型在 [31](31-lock-and-biometrics.md) §13），插上工站后 USB 链路上手机是 `10.71.0.1`，测试程序 `phone-factory-test --serve` 在 TCP 7171 上回答工站（接口在 [40](40-testing.md) §10.4）。工站一次接几台，每台插在自己的 USB 口上，给工站的目标是 `usb:接口名`，一个口一个；几台同时测，对每台：
  1. 等测试程序回答（手机还在开机、链路还在等 DHCP），读 `csr`（`GET /v1/keystore/csr`；领过证书的手机回答 403，这台算不合格并报出来），得到设备 ID；
  2. 跑出厂测试：默认是完整测试（`POST /v1/test` 的 `full`：等操作员在手机的工厂画面上做完要人做的检查，几台的先后随意），无人值守的线只跑自动检查（`auto`）；也可以换成厂商自己的测试命令，环境变量 `DEVICE_ID` 是这个设备 ID，`UNIT` 是这台测试程序的地址（`factory.Dial` 认的写法），命令要退出码 0，它在标准输出上打出的出厂报告就是这台的：

     ```bash
     phone-factory-test --unit "$UNIT" --wait 10m
     ```

     报告（`kario.factory-report/1`）的设备 ID 不是 `csr` 的就停（[31](31-lock-and-biometrics.md) §13.4 性质 6），每台的报告工站都留一份。`phone-factory-test` 的退出码 0 合格，1 有必需的检查没过，2 测不了（连不上，或报告的设备 ID 不是 `DEVICE_ID`），3 这台不在工厂模式（[40](40-testing.md) §10.2）；`--wait` 是等操作员做完的时间；
  3. 合格的：让手机对同一个随机数做两次设备认证（`POST /v1/keystore/attest`，一次不带 `alg`，一次带 `"alg": "sm2"`），连同 `csr` 和测试的摘要（设备 ID、SKU、完整测试还是自动检查、开始的时间、过没过、没过的检查）交给认证方的灌装服务（`/v1/factory/provision`；服务两份都查，`keystore.VerifyPossession`、`keystore.VerifyPossessionSM2`，缺一份或不对的回 403、什么也不签），拿回的证书装回手机（`POST /v1/keystore/install_cert`）；手机画面写着已拿到证书，10 秒后关机，之后再也进不了工厂模式。不合格的不领证书，结果也交给灌装服务记下。灌装服务可以按型号要求先过出厂测试（完整测试，或者自动检查就够）：要求了的型号，没有合格的测试结果不签发。

  每台测完，工站报一行合格或不合格（哪个口、设备 ID、没过的检查）；合格的手机自己关机，不合格的放到一边，细节在它的报告里。

  **为什么不按地址分**：工厂模式里每台手机在自己的链路上都是 `10.71.0.1`，工站在各条链路上的地址也常常一样（每台手机的 DHCP 只发 `10.71.0.10` 到 `10.71.0.13`），按地址分不出是哪一台：一个普通的连接到 `10.71.0.1`，到的总是路由选中的那一台。所以工站给每个 `usb:接口名` 开一个只有它自己读写得了的 Unix 套接字，经这个套接字的每个连接都用 `SO_BINDTODEVICE` 绑在那一个接口上，再连 `10.71.0.1:7171`；`UNIT` 就是这个套接字（`unix:…`），手机和 kario 的客户端都不用变。

  **工站的机器要**：Linux 5.7 以上（更早的内核上绑接口要 `CAP_NET_RAW`）；每个 USB 接口上一个 DHCP 客户端；这些接口上 `rp_filter=2`（宽松：严格的 `1` 只留得下一条链路上的回答，别的都被丢掉）；每个 USB 口的接口名固定，操作员才知道工站报的哪一行是哪个口上的手机。

  工站要手机的只有测试程序的这几个请求，都经 `factory` 包的客户端：`factory.Dial(地址)` 得到的 `*factory.Unit`（`Info`、`Test`，和 `Keystore` 接口的 `CSR`、`Attest`、`AttestSM2`、`TEEEvidence`、`InstallCerts`；`TEEEvidence` 是设备密钥在 TEE 里时 TA 的声明，软件的手机上是空的，[31](31-lock-and-biometrics.md) §12.7），`factory.KeystoreSock(路径)` 是套接字上的钥匙库（开发机、测试）。`factory.Dial` 从不经代理：手机总是直接插着的，工站机器上设了 `HTTP_PROXY` 也不走它。开发机上接一台手机时照旧直接测它：`phone-factory-test --unit 10.71.0.1:7171`；`factory.Provision` 是同一个流程配手边的 CA（`phone-factory-test --unit … --provision <CA 目录>`，测试用），两条链都写 `software`；`factory.ProvisionLevels` 多一个开关：打开时向手机要 TA 的声明，验过才给 Ed25519 那条写 `tee`（`factory.UnitLevels`），默认关，没有调用的人打开（[31](31-lock-and-biometrics.md) §12.7）。工站和手机之间没有认证。
- **分段跑的报告**：`phone-shell --cts --parts <段,…>` 只跑脚本里这几段（`#part` 行，兼容用例是 `cts` 一段）的用例，报告带 `parts`（跑了哪几段）、`all_parts`（脚本一共哪几段）和 `part_result`（这几段的用例过没过），`result` 是 `PART`：一段的报告自己永远不算通过，查 `result` 是不是 PASS 的认证后台和旧版 `phone-cts-verify` 都不收它。几段的报告要一起核对：`phone-cts-verify --root root.pub a.json b.json …`（或 `--root-beside`：每份的根在 `<报告>.root`，原型设备自己生成根时用），每份的签名各自核对，再要求它们是同一个版本、每段正好在一份里、每份的用例都过了、合起来每个能力都调用过（一份里调用过就算）。
- 设备开机自测也是这个模式：脚本分段在几个模拟器里同时跑（[40](40-testing.md) §1），每个模拟器的报告从它的串口取回（`build/selftest/vm<n>/cts-device.json`，根公钥在旁边的 `.root`），`make yocto-selftest` 最后在宿主机上用 `--root-beside` 一起核对；只有一个模拟器（`SELFTEST_VMS=1`）时是一整份报告，照旧核对。认证计划见 59（内部文档） §2。

## 12. 打包与发布

签名包、安装器、增量更新和下架已实现；开源仓库里的商店后台是模拟的（[07](07-ecosystem-and-store.md) §4.1：开发者身份核验、人工审核、增量包、吊销清单、崩溃报告鉴权），正式运营的后台不开源、用的是同一个核心；一加 6T 的内测镜像从商店装上、卸载过应用（2026-11-29）。

**包的格式（`phoneapp/1`）**：一个 tar，里面是应用目录的全部文件，再加一份 `META/signature.json`：
- 列出每个文件的路径、权限（0644 或 0755）、大小和 SHA-256；
- 附开发者证书：开发者名字和公钥，由商店的根密钥签发；
- 整份清单由开发者密钥签名（Ed25519）。

打包和核验都用 `pkg`：

```go
dev, _ := pkg.DevDeveloper(keyDir, "我的工作室", store) // 开发者密钥 + 商店签发的证书
raw, _ := pkg.Build("notes/", dev)                    // notes/ 下有 manifest.json 和程序
p, err := pkg.Open(raw, roots)                        // 设备上安装前的核验
```

**安装时系统检查什么**：

| 检查 | 不通过时 |
|------|----------|
| 签名、证书链连到设备信任的商店根；文件和签名清单一一对应，不多不少 | 拒收 |
| 只有普通文件；路径不能跳出包外 | 拒收 |
| 清单：`id` 是反向域名（不以 `system.` 开头），有 `name` 和 `exec`，`exec` 是包根目录下的可执行文件 | 拒收 |
| 清单的 `nfc`：有卡就要声明 `nfc` 权限，卡的编号、类别、AID 合法，`se` 卡不列 PPSE，`se_reader` 只在 `se` 卡上、是 `eSE1` 或 `SIM1`（`ui.CheckNFCCards`，商店后台也这样查） | 拒收 |
| 清单的 `se_aids`：要声明 `secure_element` 权限，AID 合法、不重复、至多 16 个（`ui.CheckSE`，商店后台也这样查） | 拒收 |
| 清单的 `privacy`：类别和用途合法；没有 `net` 不能声明发出数据；有 `net` 时每个运行时权限打开的数据都写在 `collects` 或 `local` 里（`ui.CheckPrivacy`，商店后台和 `kario build` 也这样查；[33](33-app-guidelines.md) §3） | 拒收 |
| 清单的 `privacy` 里没有第三方广告和跟踪：用途不能有 `ads`，`identifiers` 不能既 `linked` 又 `shared`（`ui.CheckPrivacy`；[33](33-app-guidelines.md) §4） | 拒收 |
| 包里的文件里没有第三方广告和跟踪：和商店同一个扫描（`adscan`，[33](33-app-guidelines.md) §4.3），在弹框以前、不在 Shell 的事件循环上做（2026-12-19 起） | 不拒收：弹框里多一行「含有第三方广告或跟踪：<名单上的条目>」（前三条，再写还有几条），有扫描打不开的压缩数据的再多一行「没能查全有没有第三方广告或跟踪」；用户照样可以装。扫到东西的后台自动更新不自己装，留给用户，用户更新时看到弹框 |
| TypeScript 应用（`"runtime": "js"`）：没有 `exec`，不带可执行文件和字节码（`.jsc`），`main` 是包根目录下的 `.js` 文件；机器码只能是 `native` 声明的模块 `lib/<架构>/<名字>.so`，是本机架构的库、接口版本对得上（§9.3）；商店审核用同一条检查（`jsrt.Check`，要 `arm64`） | 拒收 |
| 不能有 `granted`，不能声明仅系统权限（`system`、`install`），不能声明不认识的权限 | 拒收 |
| 不能和系统镜像里的应用同名 | 拒收 |
| 更新必须由同一个开发者密钥签名 | 拒收 |
| 以上都通过：系统弹框列出名称、版本、开发者、签发的商店和权限，带原生模块的写明含原生代码，写明广告扫描扫到了什么 | 用户取消则不安装 |

**商店另外拒收的：广告和跟踪**（[33](33-app-guidelines.md) §4）。商店后台收包时还扫包里的每个文件（JS、清单、原生模块的字符串和动态符号、写在里面的网址），对名单 `adscan/list.json`；命中就拒收（HTTP 422），`kario publish` 打印 `error`，回答里还有逐条的证据和包的摘要：

```json
{
  "error": "found third-party advertising or tracking, which Kario does not allow (33-app-guidelines.md §4): main.js:2:19: doubleclick.net [ads: Google AdMob, Ad Manager and AdSense (DoubleClick)]; if the scan is wrong, the store's staff can send package 9f86…0a08 to review",
  "findings": [{ "file": "main.js", "line": 2, "column": 19, "offset": 30, "match": "doubleclick.net", "entry": "Google AdMob, Ad Manager and AdSense (DoubleClick)", "kind": "ads" }],
  "sha256": "9f86…0a08"
}
```

二进制文件没有行列，只有 `offset`（字节），命中在原生模块的动态符号里的再带 `symbol`；同一个文件里别的命中数在 `more`。压缩在包里的文件（zip、gzip、bzip2）也解开扫，`file` 写成 `外层.zip!里面/路径`；解不开的（xz、zstd、brotli、加了密的）或超过限度的（压缩炸弹）也拒收，那条的 `kind` 是 `unscanned`，`match` 写着原因（33 §4.3）。`kario build` 打包后跑同一个扫描，只提示（同样的证据）。扫错了（比如应用是广告拦截器，本身带着名单）就找商店的工作人员：他们按 `sha256` 放行这一个包，它再提交时进人工审核。设备安装应用时也跑同一个扫描，但不因此拒收：系统弹框写明扫到了什么，装不装由用户定（上表，2026-12-19 定的）；小程序宿主装小程序和每次启动时扫，命中不装（33 §4.3）。

**商店另外要求的**：版本号是点分数字（`1.0`、`2.13.1`，商店按它比新旧；`ui.CheckStoreVersion`），id 不以 `com.phone.` 开头（那是系统镜像的；`ui.CheckStoreID`），能联网的应用要有隐私标签（开了 `RequirePrivacy` 的商店，Kario 商店就是；它以前没带标签上架的应用的更新有一段宽限），备案号至多 64 字节（`ui.CheckFiling`）。安装器一条都不要求，侧载的应用不必满足；`kario manifest check -store` 和 `kario build -store` 在上传前就查这些（能联网的都要隐私标签，不管宽限）。开发机 ✓（`cmd/kario` 的 `TestStoreRules`：每个清单也交给商店后台的代码，它一样拒收）。

**装好以后**：
- 代码放在系统目录 `packages/<id>`，应用自己只能读和执行，不能改；
- 应用只运行包里的程序，不能借用系统目录里同名的程序；
- 签名清单随代码一起保存（`META/signature.json`）。每次开机后第一次启动、开发者模式变化之后，系统都按当时信任的商店根重新核对一遍：文件被改过、多出没签名的文件、商店不再受信任，都不让启动（`pkg.VerifyDir`）；
- 卸载时删除代码和数据，并清掉运行时授权和使用记录、后台任务、闹钟、照片授权、密钥服务里的全部密钥（应用自己的、它的小程序的、推送密钥）、NFC 里用户对它的卡做的选择，推送令牌作废。服务当时没起、卸载到一半断电也一样：系统记着，服务下一次起来时补上，补上之前替同一 ID 的应用发的密钥和推送调用报错（[11](11-platform-architecture.md) §17）。以后别的开发者用同一个 ID 发布的应用拿不到这些东西。
- 装、更新（包括后台的自动更新）、卸载的磁盘活不在 Shell 的事件循环上做（`shell/install.go` 的 `pkgOps`，2026-12-06 起；以前都在循环上，闪存慢或者盘忙时整个界面跟着停，测试台上一次卸载约 3 秒）：解包、逐个文件 fsync、改名、`packages/` 和数据目录的 fsync、删掉旧的，照原来的先后在一个后台 goroutine 上做，一次一个；只有检查和 Shell 内存里的改动回到循环上。排在后面的装或卸载等前一个做完，轮到它时按那时的应用再查一遍：同一个 ID 第一次安装还没装完时排进来的别的开发者的包，轮到时按更新查，拒收。换代码的那一段（从请旧版本结束到新版本在 `packages/` 里落盘）应用不启动：这时打开它，屏幕上是正在启动，新版本到位就起来；这时来的推送等新版本起来再给。被更新、卸载的应用照旧先被请求结束，它的宽限期（3 秒）从 Shell 自己的 fsync 做完才算起，Shell 等盘不再用掉应用写完存储的时间。还在循环上的写：卸载时忘掉它的记录（权限、闹钟、设置等各存一次，每次几次 fsync，`forgetRecords`）。它的任务和权限的使用记录各交给自己的写入者在循环以外写，卸载等这两次写完才删掉挪开的代码和数据；第一次安装记下的打开时间（`saveUse`）也在循环以外写（[40](40-testing.md) §6）。单元测试 `TestInstallsLeaveTheLoopFree`（装、更新、卸载的 fsync 被拦住时循环照常转，做完以前应用还是原来的）、`TestInstallsLeaveTheAppItsWholeGrace`（Shell 的 fsync 拖过宽限期，存储写被拦住的应用照样自己结束）、`TestUpdateHoldsTheAppsStart`（换代码时打开、推送都等新版本）、`TestPackageOperationsTakeTurns`，在旧的做法上都失败；**未上真机**。装应用弹框以前、后台自动更新以前扫广告和跟踪，也是这些活里的一件（2026-12-19 起）：等排在前面的做完，这期间循环照常转，弹框还不出来；一般的应用要几毫秒，64 MB 上限的包在手机上要几秒（[33](33-app-guidelines.md) §4.3）。单元测试 `TestInstallScansOffTheLoop`（扫描被拦住时循环照常转、不弹框，扫完才弹）、`TestInstallWarnsOfAdvertising`（弹框写出条目，用户照样可以装，带广告的后台更新留给用户，干净的自己装上；改以前的代码上失败）。

设备信任哪些商店：镜像里的 `share/phone/trust/<商店>.pub`；打开开发者模式（「设置 › 更多设置 › 开发者模式」）时，再加上状态目录里的 `trust/`。原型的自测用状态目录里的「开发商店」签名（`pkg.DevStore`），它扮演商店后台。开发者模式关掉以后，开发商店签名的包装不上，已经装好的也不能启动。正式商店的根随产品镜像或产线灌装进来，开发者在商店后台注册（[07](07-ecosystem-and-store.md) §4.1）。

不打包时，也可以把应用目录直接放进 `share/phone/apps/`，这相当于系统镜像里的应用，只在开发机上这样做。

**符号文件**：TypeScript 应用的包里是压缩过的 `main.js`，`kario package` 把它的源码映射写进包旁边的符号文件（`app.phonesym`：zip，`symbols.json` 记着应用、版本、包和模块的 SHA-256，`main.js.map`，压缩过的 `main.js` 本身（栈里的函数靠它找回源码里的名字），可选没剥符号的原生模块），从不进包、不到手机上。`kario publish` 交了包再传它：`POST /v1/symbols/<应用>/<版本>`，开发者的密钥签 `phone-symbols/1|<名字>|<时间>|<应用>|<版本>|<符号文件的 SHA-256>`。正式商店核对它就是这个包的（包的摘要、模块的摘要、库的 build-id），只给开发者和审核人员，开发者在门户（或 `GET /v1/developer/crashes`）看到的崩溃报告里，栈已经映射回 TypeScript；自己手里的崩溃记录用 `kario symbolize -symbols app.phonesym` 映射。开源核心（模拟商店）不收符号文件。开发机 ✓（[29](29-app-development.md) §5.6），**未上真机**。

## 13. 微信、支付宝这类应用要的底层能力：盘点

机主想要一台怀旧的键盘机或翻盖机，以后也许能跑微信、支付宝：由腾讯、蚂蚁基于 Kario 的 SDK 做轻量客户端，或者经小程序。下表逐项列出这类客户端要的底层能力：Kario 现在有什么（代码、文档）、两个示例——聊天示例（`examples/chat-sample`，像微信，`phone-chatsrv` 是它的模拟云端）和支付示例（`examples/pay-sample`，像支付宝）——用了没有、还缺什么。能力和产品功能的对照见 [12](12-super-app-capabilities.md)，这里只看底层。状态照全书：**未实现**、**未上真机**、**未验证**；「模拟」是跑通了但数据源是模拟的。

| 能力 | Kario 有的 | 示例用了没有 | 缺的 |
|------|-----------|-------------|------|
| 长连接与推送 | 一条系统长连接（`phone-pushd` + 网关，TLS / TLCP，端到端加密，[21](21-push.md)）；冻结的应用由系统解冻 3 秒（VoIP 10 秒）或后台启动后交付；数据推送每个应用每小时唤醒 20 次，超出的排队到回前台；VoIP 推送 10 秒内不报来电、24 小时 3 次后降级成数据推送 | 聊天示例：`push.register`、消息和 VoIP 推送（`phone-chatsrv` 发）；支付示例：到账推送 | 量产的推送服务不开源、用同一个核心（开源的是模拟网关，[21](21-push.md) §5），一加 6T 连上它、心跳正常（2026-11-26 起）；应用冻结时只能留一条自己的长连接（`net.keepalive`，商店审核的 `keepalive` 权限，平台级别 2，[21](21-push.md) §8.2），首选还是系统推送，腾讯、蚂蚁要接 Kario 的推送网关 |
| 语音、视频通话 | 系统来电界面、VoIP 推送、状态栏通话指示；`audio.record`、`audio.stream`（共享内存环形缓冲区，应用自己传声音）；`media.call.*` | 聊天示例：语音和视频通话、来电、最小化后返回 | 视频通话的画面是合成的，没有网络传输（模拟）；应用拿不到相机帧，也不能自己出帧（`media.surface.produce` 只有设计）；硬件编解码、回声消除、降噪只有设计。`audio.route` 要 `phone` 权限，VoIP 应用切不了扬声器。所以现在第三方能做语音通话（没有系统回声消除），做不了视频通话 |
| 语音消息 | `audio.record`（麦克风授权、状态栏指示、只在前台或通话中）；`audio/voice`：Ogg Opus 编解码（Go）；`audio.stream` 播放 | 聊天示例：录、发、播（Opus，约 PCM 的 1/50） | TypeScript 应用没有 Opus 编码接口（Go 包；原生模块能自带）；聊天示例的语音只存在本机，没传给 `phone-chatsrv` |
| 拍照、视频、压缩 | `camera.capture`（系统取景框，只交出拍的那张）；`media.pick`，`max_side` 要发送用的 JPEG 副本（§13.2）；视频只放 WebM | 聊天示例：发图走选择器，发压缩后的副本；`camera.capture` 两个示例都**没用** | 相机录像要硬件编码器，**未实现**；没有视频压缩，所以发不了小视频 |
| 文件传输与分享 | `file.pick` / `file.save` / `file.open`（只交出用户选的那个）、`share.open`、`media.save`、`intent.invoke`（§4.9、§4.10、§7） | 聊天示例：打开收到的文件、存图、接收别的应用分享的照片；转账请支付示例付款（`intent.invoke`） | 后台上传、下载：离开前台 10 秒冻结，只有 `job.schedule`（至少 15 分钟一次），没有「后台传完这个文件」的接口，**未实现** |
| 通讯录 | `contacts.list`（运行时权限）、`contacts.pick`（系统选择器，不要权限）、`contacts.save` 等（每次系统确认） | 两个示例都**没用**（聊天示例的好友来自 `phone-chatsrv`） | 平台够；示例没演示「加手机通讯录里的朋友」 |
| 通知 | `notify`：横幅、通知中心、点开回到会话、快捷回复（`input`）、来电类；锁着时只显示应用名和条数 | 聊天示例：消息通知和快捷回复；支付示例：到账通知（推送的通知部分由系统显示） | 基本够用；没有通知渠道、免打扰规则、通知里的图片和应用角标接口 |
| 深层链接 | `open` 事件带参数（启动、通知、推送点开）；`intent.invoke` 调起别的应用并拿回结果，系统证明调用方；网页里的链接打开应用（URL scheme、商店验证过的 https 链接，用户选了才打开，`link:` 带上网页的源，§1.1，**未上真机**） | 支付示例：`intent.invoke` 的 `pay`，聊天示例调它；支付示例声明 `examplepay:`，接 H5 收银台的付款链接（§4.10） | 短信里的链接打开应用、商店那一侧的域名验证（审核时取 `kario-app-links.json`、签授权）**未实现**；飞钱还没声明它的付款链接 |
| 相机扫码 | `scan.qr`：phone-mediad 从相机画面解码（gozxing），每秒解 4 帧 640×480 灰度，读出第一个码为止；开发机上有码的帧 2.4 ms，Cortex-A53 估 12–15 ms（**估算**）；只给结果（[13](13-prototype.md) §「扫码识别」） | 支付示例：扫商户码付款；小程序宿主扫桌码 | 一加 6T 的后摄经 libcamera（phone-camerad，软件 ISP 管曝光和白平衡）取画面，系统按对比度对焦（读不出码时重新扫一遍镜头）；别的板子只用 V4L2 取画面，不控对焦、曝光；闪光灯、低光处理都没有；黑底白码、透视大的版本 1 码读不出；只认二维码，不认条形码；不能识别相册里的图片；真机相机**未上真机**（[47](47-6t-checklist-part1.md) §14.35） |
| 付款码（动态码、高亮、防截屏） | `keystore.sign` 签动态码；`image` 的 `qr:`、`bar:`（Code 128，本次）、`secure`（截屏时遮住）、`bright`（本次：码在前台时屏幕最亮、不变暗） | 支付示例：每 30 秒换的签名码，条形码 + 二维码，安全画面，最亮 | 码按整数个屏幕像素一个模块画（2026-11-26）：以前按屏宽最近邻缩放，每模块不到约 1.5 个像素时 ZXing 读不出，240×320 的屏上 18 位付款码的条形码是 1.48 个像素一个模块，读不出；现在是 1 个像素一个模块、154 像素宽，读得出（单元测试在四种屏上解码 phone-paint 画的码）；放不下时写明并给出号码；在真扫码枪、真屏上**未验证**；离线付款码的种子、算法要和支付公司的服务端一致，那是他们的 |
| 系统安全确认、支付密码 | `auth.confirm`：系统画的确认框，密码只交给密钥服务，「所见即所签」，`keystore.VerifyConfirm` 逐级验（§4.1） | 支付示例：扫码付款、转账、替聊天示例付款 | 支付密码和锁屏 PIN 码一样存成慢哈希（PBKDF2；旧手机上加盐的一次 SHA-256 在下一次输对时改写），输错 5 次起要等（不再永远锁死），在设置 › 指纹与密码里改（Shell 的系统界面上输现在的、新的输两遍，设置应用拿不到数字，出厂的 `123456` 不能当新的；改后指纹支付密钥作废），那一行写着还是不是出厂的、要等多久（[31](31-lock-and-biometrics.md) §3.1；开发机上 ✓，**未上真机**）；可信输入路径（密码从按键直达 TEE）要 TEE，**未实现** |
| 生物识别 + 硬件密钥（SOTER / IFAA 的模式） | `auth.confirm` 的 `bio_key`：指纹匹配后只给这把密钥这一次签名的令牌，指纹集合一变密钥作废（[31](31-lock-and-biometrics.md) §5）；OK 键上的面阵传感器（键帽下，手指放上去就读、不用按）只在系统指纹框里通电（本次，[31](31-lock-and-biometrics.md) §4.5）；`security` 字段如实说是 `software` | 支付示例：指纹付款，支付密码兜底 | **密钥服务是软件的**：phone-keystored 是系统进程，代 TEE，没有硬件隔离；SOTER、IFAA 要 TEE 里的可信应用、产线灌装的认证密钥和联盟认证，**未实现**（有 TrustZone 为什么还不够，见 [31](31-lock-and-biometrics.md) §12）；真机指纹传感器**未实现** |
| 设备认证 | `attest.get`：厂商根 → 设备证书 → 应用密钥证书，启动状态取自 bootloader（`verified-boot:green` 加 vbmeta 的摘要、`yellow`、`red`，解锁的是 `unlocked`；没有 Kario 的 bootloader 时 `verified-boot:simulated`），风险信号（开发者模式、USB 调试、出厂以来解锁过、平台级别，第 2 版加上开发版本和签它的开发者密钥）另签一份，服务端的 `keystore.Judge` 判 `device` / `basic` / `none`，`keystore.PayRefusal` 是付款的规则；信任服务核对型号和灌装，回同样的判定（§4.1、§11）；兼容测试查应用的认证带着核验得过的风险信号；签的语句用 `\|` 连起应用、随机数和启动状态，小程序的来源可以带 `\|`，所以密钥服务不给带 `\|` 的随机数做认证，`keystore.VerifyAttestation`（和灌装用的 `VerifyPossession`）也不收带 `\|` 的随机数和启动状态，不然小程序 `o\|x` 对 `n` 的认证能当成小程序 `o` 对 `x\|n` 的（`keystore.CheckAttest`，2026-12-13） | 支付示例：打开时和每次付款前认证，照 `keystore.PayRefusal` 拒付（解锁着、开发者模式下），首页和付款时写原因 | 设备密钥在数据分区的文件里，不是硬件里的；启动状态是系统从命令行读的，不是 TEE 给的（[43](43-phone-partitions.md) §8.2），现在只有 6T（橙色，报 `unlocked`）和 QEMU 的 U-Boot 给它，别的都是模拟的；「出厂以来解锁过」是密钥服务自己的记录，不是熔丝；国内支付公司认不认 Kario 的根，看合作 |
| 密码键盘 | `input` 的 `secret: true`：系统画、显示圆点，输入法不学习、不出候选，不能复制，读屏不读（§3） | 两个示例都**没用**（没有登录页；支付密码在系统确认框里） | 按键不经过输入法，但经过 Shell（不是 TEE 里的可信输入）；应用调不出系统的数字密码盘（只有 `auth.confirm` 里那个） |
| 禁止截屏 | 节点级 `secure`（图片、媒体流）和整页的 `secure`（2026-12-08，§3，Android 的 FLAG_SECURE：只留状态栏）：电脑经数据线截屏时遮住（Kario 现在只有这一种截屏，面板的渲染器不交出画面；录屏、投屏**未实现**，做的时候要照样遮），渲染器的快照也遮，任务切换器不写这一页的标题；`secret` 输入框显示圆点 | 支付示例：付款码（节点）；账单、账单详情、银行卡、添加银行卡（整页） | 飞钱（产品的钱包）也用：账单、账单详情、银行卡、添加银行卡是整页的 `secure`，付款码的条形码和二维码是节点的 `secure`（2026-12-11，宿主机测试 ✓，**未上真机**，[45](45-6t-checklist.md) §14.91 的 T5）；鸿雁的聊天页还没用整页的 `secure`（在它自己的仓库里改） |
| Root / 篡改信号 | 设备认证的 `boot`（解锁着就是 `unlocked`）和风险信号（开发者模式、USB 调试、出厂以来解锁过、开发版本，§4.1）；付款的规则 `keystore.PayRefusal`：开发者模式下只有开发者自己的开发版本付款（2026-12-08）；应用沙箱（独立 uid、Landlock、seccomp，[17](17-app-sandbox.md)）；系统分区 dm-verity | 支付示例：照 `keystore.PayRefusal` 拒付 `unlocked` 和开发者模式，首页和付款时写原因（2026-12-10） | 支付示例的付款码和感应付款不看开发者模式；飞钱照 `keystore.PayRefusal` 拒付在它自己的仓库里：phone-paysrv 登录时判，钱包每次付款前重新认证（2026-12-12，宿主机测试 ✓，**未上真机**），飞钱的感应付款和公交卡充值还不在付款时重查；没有运行时完整性（像 Play Integrity 的）信号 |
| 短信验证码 | `sms.otp`：等下一条带验证码的短信，系统写明谁要、短信内容，用户同意才交出验证码（[32](32-messaging.md) §6.1） | 支付示例：添加银行卡（本次） | 运营商一键登录（本机号码认证）只有设计。本次修了一处：交出验证码的系统框以前能被电脑注入的按键答应，现在和授权框一样只认手机自己的按键 |
| 小程序运行时 | `apps/miniapp`：kario-jsrt（QuickJS）逻辑层 + `phone.Ui` 视图，`Page` / `setData`、`phone.*`，来源标注，小程序自己的密钥和身份（§4.1、[11](11-platform-architecture.md) §10） | 小程序宿主（扫码点餐 + 支付）；聊天示例、支付示例本身不带小程序 | 微信、支付宝小程序用的是它们自己的基础库和 `wx.*` / `my.*` 接口，后端（登录、支付）在腾讯、蚂蚁；Kario 的宿主跑不了现有的小程序包 |
| 网页（H5） | `web` 节点：独立进程的网页视图，方向键走链接，系统输入法；页面里的 `phone.call` 只开放 `share.open`、`clipboard.set`、`location.get`、`auth.confirm`（§3） | 两个示例都**没用** | 没有像 JSSDK 那样完整的网页接口（扫码、支付、选图都不行）；网页拉起应用见「深层链接」 |
| 定位 | `location.get` / `location.watch`、大致位置、后台定位另授权、网络定位（§4.7） | 两个示例都**没用** | 真机 GNSS：一加 6T 上开过接收机、还没定到位（2026-11-29），**未验证**；GCJ-02 由应用自己转 |
| NFC（交通卡的 HCE） | 清单的 `nfc` AID 组、`nfc.apdu` 事件、快捷交通卡、默认付款应用、读卡（[30](30-nfc.md)） | 支付示例：交通卡（模拟）、感应付款、读实体卡余额 | NCI 后端写好了、只对着假控制器单元测试过，在真控制器上跑**未实现**（[30](30-nfc.md) §8.2、§8.3）；一加 6T 走内核的 NFC 子系统，只能读卡、不能卡模拟（[30](30-nfc.md) §8.4；2026-11-29 的镜像在 6T 上找标签的轮询一直报忙，读不到标签）。国内交通卡（交通联合、城市一卡通）多数发在安全芯片（eSE、SIM）里，要钱包厂商和发卡方的 TSM 协议，HCE 发卡少见（**未验证**）；对这类手机现实的是二维码乘车码，它只要付款码那套能力 |
| 后台任务限制 | 离开前台 10 秒冻结；例外：放歌、通话中；`job.schedule` 至少 15 分钟、合并唤醒；推送按预算唤醒（[17](17-app-sandbox.md) §5） | 聊天示例不常驻，靠推送；支付示例冻结后到账推送叫醒 | 没有「前台服务」那样的长任务（导航、大文件传输），见上 |
| 存储加密 | 应用数据按 uid 隔离（沙箱）；系统分区只有 dm-verity（防篡改，不加密） | — | 用户数据分区不加密（fscrypt / dm-crypt），**未实现**：手机丢了，拆出存储能读到聊天记录；设计（fscrypt v2，应用的数据在凭据类，第一次解锁以前打不开）见 [43](43-phone-partitions.md) §11（2026-12-13） |

### 13.1 微信、支付宝在 Kario 上现实吗

| 路径 | 现实吗 | 谁来做 |
|------|--------|--------|
| 腾讯、蚂蚁做轻量客户端 | 技术上最现实：核心逻辑（网络、存储、协议）多是跨平台 C++，经 C ABI SDK（`sdk/c`）编译复用；界面用 `phone.Ui` 重写（[12](12-super-app-capabilities.md) §7）。先例是手表版微信和手表上的支付宝离线付款码：大厂为非安卓的小设备做过精简客户端（**未验证**细节，多半在保密协议里） | 腾讯、蚂蚁自己做，或授权给手机厂商做；要规模（[12](12-super-app-capabilities.md) §8） |
| 小程序 | 现有的微信、支付宝小程序跑不了：要它们的基础库、`wx.*` / `my.*` 接口和后端（登录凭证、支付）；腾讯、蚂蚁也授权第三方应用承载小程序（各自的小程序容器 SDK，安卓、iOS 版），移植到 Kario 要他们点头 | 腾讯、蚂蚁 |
| 网页（H5） | 部分现实：商户网站的 H5 收银台、公众号文章能显示；拉起钱包付款走 URL scheme 或商店验证过的 https 链接（§1.1，开发机上 ✓，**未上真机**；钱包要声明它的付款链接），网页版微信对多数账号不可用 | Kario 补深层链接；支付公司决定 H5 收银台在没有钱包的手机上怎么付 |
| Kario 自己的钱包 + 银行、银联 | 支付示例演示了平台这一侧；真的钱包要支付牌照，和本节无关 | — |

不管哪条路，下面这些只能来自 Kario 之外：

| 来自谁 | 什么 |
|--------|------|
| 腾讯、蚂蚁 | 客户端本身、推送接入（或在 Kario 的推送网关上收他们的消息）、小程序基础库、付款码和离线码的算法与服务端、SOTER / IFAA 的服务端和认证、风控认不认 Kario 的设备认证 |
| TEE 厂商（高通 QTEE、Trustonic Kinibi、豆荚 ISEE，或板子上的 OP-TEE；ARM 都有 TrustZone，为什么还要厂商，见 [31](31-lock-and-biometrics.md) §12） | 把 phone-keystored 的密钥、PIN 码校验、指纹模板和比对放进可信应用；可信输入（密码从按键直达 TEE）；SOTER / IFAA 的可信应用和产线灌装的认证密钥；指纹传感器在 TEE 里的驱动 |
| 芯片、模组厂商 | 相机的对焦、曝光、闪光灯控制，硬件编解码器（视频通话、录像）、NFC 控制器的 NCI 驱动 |

### 13.2 这次补的三处，为什么是它们

照「这类客户端天天用、示例里缺、补了能测」挑，最多三处：

| 缺口 | 为什么 | 补了什么 | 测试 |
|------|--------|----------|------|
| 付款码在收银台读不读得出 | 付款码是支付宝、微信支付在线下用得最多的功能；收银台的扫码枪很多只认条形码，屏幕暗了读不出 | `image` 的 `bar:`（Code 128，Shell 自己编码，不链接 gozxing）和 `bright`（只对系统画的码有效：码在前台时背光 100%，不变暗，至多按键后 2 分钟，上面有对话框或离开就回到设置的亮度）；支付示例的付款码页：18 位数字的条形码 + 二维码，都在安全画面上；系统画的码每个模块整数个屏幕像素、带静区，放不下时写明（条形码另给号码） | `shell`：`TestBarcodeReads`（ZXing 的 Code 128 读出各种长度和码集、240–720 像素宽的屏上读出、越界拒绝）、`TestCodesReadOnEveryScreen`（phone-paint 在 bar-t9、bar-qwerty、communicator 和 240×320 的屏上画的 18 位付款码条形码和 100 个字符的二维码，从快照里解得出，每个模块整数个像素、静区完整；240×320 的条形码在旧代码上读不出）、`TestCodesInTheTextRenderer`（文本渲染器的二维码从字符的颜色里解得出、静区完整；放不下的码写明，安全的号码在快照里遮住）；`paint`：`codes_are_drawn_at_whole_pixels_a_module`、`a_code_too_wide_says_so`；`TestBrightCode`（最亮、不变暗、2 分钟后照常息屏、对话框盖住和应用自己的图不算）；`examples/pay-sample`：`TestPaycodeForTheTill`；自测「支付示例：付款码在收银台」 |
| 短信验证码 | 绑卡、登录、改密码都要；`sms.otp` 早有，两个示例都没用 | 支付示例「银行卡」：输卡号后经 `sms.otp` 等银行的短信，用户在系统框里同意后交给支付示例，模拟银行核对 | `examples/pay-sample`：`TestBankCard`；自测「支付示例：添加银行卡」 |
| 发图前压缩 | 微信默认不发原图；键盘机的网络慢、流量贵，TypeScript 应用没有图像编解码库 | `media.pick` 的 `max_side`：系统缩到长边至多这么多像素、存成 JPEG 再交出，条目写明原图大小；聊天示例发 1280 的副本 | `shell`：`TestPickedPhotoShrunk`（缩放比例、PNG 转 JPEG、够小的 JPEG 交原图、6000 万像素的头不解码、不是图片报错）；自测「聊天示例：发图」核对提示里的两个大小 |

没补、但更大的缺口：视频通话（要应用能拿相机帧、自己出帧、硬件编解码）、网页拉起应用、整页禁止截屏、存储加密、TEE。它们不是改示例能补的。
