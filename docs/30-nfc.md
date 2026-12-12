# NFC：门禁卡、交通卡、付款卡（卡模拟）

> 状态：**原型 ✓（模拟控制器）**。系统服务 `phone-nfcd`、硬件层 `hal/nfc`（模拟控制器和 NCI 后端的骨架）、系统应用「卡包」（`apps/cards`）、锁着息屏时不按键就能刷的门禁卡和快捷交通卡、按使用时间选门禁卡、每张卡「息屏、锁着时能不能用」、连按两下电源键的快速选卡（没有电源键的机型用挂断键）、设置 › 更多连接 › NFC 的开关、支付示例的交通卡和付款卡、按地区的节假日日历分工作日和休息日（日历由更新服务器签名下发；平台不带真的日历，**未实现**）、给应用的读卡模式（运行时权限、系统的读卡界面、和 CPU 卡交换命令的会话，只在模拟控制器上）和「读卡器离开」事件、卡包里退出「添加门禁卡」当场停止读卡都已实现，单元测试 ✓，开发机自测 9 个用例 ✓（文本界面；前 5 个也在像素渲染器下 ✓），整套自测 ✓（§9；用例数见 57（内部文档）「当前验证基线」）。**未上真机**：NCI 后端只对着假控制器测过，控制器自己应答 UID 卡、它的中断叫醒挂起的手机都只在模拟里走过（§8）。测试机红米 Note 4X 没有 NFC 芯片。一加 6T 的 NFC 控制器（NXP PN553）在主线内核上只能经内核的 NFC 子系统用，只能读卡：nfcd 的第二个后端（netlink）在它上面读 NFC 标签里的链接和文字（NDEF），手机用着时贴上标签就弹出来（§8.4），单元测试 ✓（假的内核）；6T 上（报告 011 的镜像）nfcd 打开了控制器，但找标签一直出错（§8.4），没有贴过标签，读标签**未上真机**（步骤在 [39](39-oneplus-6t.md) §14.34）；卡模拟（门禁卡、交通卡、付款卡）在 6T 上不行。

## 0. 结论

- **一部手机顶几张卡。** 门禁卡（大多是只认卡号的 UID 卡）、交通卡、付款卡都在系统的卡包里，可以有好几张门禁卡、好几张交通卡。手机一次以一个身份应答读卡器：一张门禁卡的 UID，或者「主机卡模拟」（HCE，ISO-DEP），或者两样同时（固定 UID 加 ISO-DEP，像双界面卡）。
- **卡由系统应用「卡包」管，像小米手机的卡包。** 它列出所有卡（系统保存的门禁卡、应用提供的交通卡和付款卡，写着是哪个应用的），读实体卡添加门禁卡，改名、删除、排顺序，设快捷交通卡和默认付款应用，每张卡设「息屏、锁着时能不能用」（门禁卡和快捷交通卡默认能，付款卡永远要先解锁），并写出每张门禁卡平时在什么时段刷。设置 › 更多连接 › NFC 只剩 NFC 开关和打开卡包的一行。
- **锁着不用按键。** 息屏、锁着、整机挂起时，门禁卡和快捷交通卡自己应答读卡器，屏幕一直不亮，像小米的门禁卡和 iPhone 的快捷交通卡：nfcd 事先把这时最可能用的门禁卡的 UID（和快捷交通卡的 ISO-DEP）摆进控制器，UID 卡由控制器自己答；HCE 的命令要主机答，读卡器的场叫醒系统（[28](28-battery.md) 的系统睡眠，`sleepWake`）。锁屏上原来的 → 快捷键去掉了。
- **门禁卡按使用时间选，不按读卡器选。** 每张门禁卡记下每次刷成功的时间（一天里的钟点，工作日还是休息日，存 60 天，越早的越轻）；门禁读卡器来了，手机出示此刻最可能用的那张：每次刷卡在一天的钟点上按一个约一小时宽的平滑核算分，工作日和休息日分开算（休息日是周末，有地区的节假日日历时再加上法定节假日、去掉调休上班的周末）；读卡器不认就换下一张，下一次刷就是它。附近钟点一条记录都没有时按卡包里的顺序。读卡器的轮询特征只在亮屏时作次要提示（§4）。
- **快速选卡：连按两下电源键。** 像小米双击电源键打开卡包、iPhone 双击侧边按钮打开钱包：任何界面（锁着也行）连按两下电源键，锁屏上面弹出卡的列表，选一张就出示 60 秒，给少数自动选错的时候用。键模型里新加了电源键 `power`；没有单独电源键的键盘机，挂断键按诺基亚的习惯兼作电源键：按住是关机，在待机界面或锁屏上停一下再连按两下是快速选卡（[18](18-nokia-form-factors.md) §5.1、[10](10-keyboard-interaction-model.md) §1）。
- **和安卓对齐。** 应用在清单里声明卡（AID 组、类别 `payment` / `other`、要不要解锁），读卡器选中它的 AID 后，系统把每条命令（APDU）作为事件交给它，它用 `nfc.reply` 回答，对应 Android 的 `HostApduService`；付款卡只给卡包里选的默认付款应用，像 Android 的「非接触式付款」。
- **应用不用常驻。** 刷卡时交通卡的应用可能已经冻结，甚至没在运行：系统像推送那样把它解冻几秒，或在后台启动它，再把命令交给它（刷卡是用户的动作，不占推送的唤醒预算）。读卡器用完它的卡时，还在运行的应用收到 `nfc.deactivated`（Android 的 `onDeactivated`）。
- **应用也能读卡。** 像 Android 的 `enableReaderMode`、iOS 的 Core NFC：应用要运行时权限 `nfc_reader`，读卡时系统弹出读卡界面（「把卡贴在手机背面」），读到的实体卡的 UID 交给应用，CPU 卡还能在至多 30 秒的会话里和它交换命令；支付示例用它读实体交通卡的余额。只在模拟控制器上（§6、§8）。
- **贴上标签就看到里面的东西。** 像 Android 的标签分发、iPhone 的后台读标签：只能读卡的手机（一加 6T）用着时（亮屏、没锁）一直找 NFC 标签，读到 NDEF 里的链接或文字就弹出「NFC 标签」，OK 用浏览器打开链接；同一张标签贴着只弹一次。应用的 `nfc.read` 也拿到标签的 NDEF（§6、§8.4）。

## 1. 和 Android、iOS、国内手机钱包对照

| 方面 | Android | iOS / 国内手机钱包 | Kario | 状态 |
|------|---------|--------------------|-------|------|
| 应用的卡（HCE） | `HostApduService`，`apduservice.xml` 里声明 AID 组、类别、`requireDeviceUnlock`、`requireDeviceScreenOn` | iOS 18 起开放 HCE（部分地区）；国内钱包各自实现 | 清单的 `nfc`：AID 组、类别、`requires_unlock`、`express`；`nfc.apdu` 事件 + `nfc.reply` 能力，需要 `nfc` 权限 | ✓（模拟控制器） |
| 管卡的地方 | 设置 › 非接触式付款；各应用自己管卡 | iOS 的「钱包」；小米、华为的「卡包」 / 「钱包」系统应用 | 系统应用「卡包」：所有卡、添加门禁卡、顺序、快捷交通卡、默认付款应用、每张卡息屏能不能用（§5） | ✓ |
| 读卡器离开 | `onDeactivated` | — | `nfc.deactivated` 事件：`link_loss`（场没了、读卡器让卡休眠或 DESELECT）、`deselected`（选了别的 AID）；只给还在运行的应用 | ✓（模拟控制器） |
| 付款卡 | 设置 ›「非接触式付款」选默认付款应用，只有一个时自动用它；「除非另一个付款应用已打开」 | Wallet 的默认卡 | 卡包 › 默认付款应用（只有一个时自动用它）、「用打开的应用付款」；付款卡只在解锁、亮屏时应答 | ✓ |
| 前台优先 | `setPreferredService` | — | 只有付款卡按上面的设置让前台的付款应用优先；其他类别 | **未实现** |
| AID 冲突 | `other` 类有几个应用声明同一 AID 时弹框让用户选 | — | 不弹框：按卡的顺序，被拒以后换声明同一 AID 的下一张卡（§4） | ✓（做法不同） |
| 安全芯片里的卡 | `OffHostApduService`：路由到 eSE 或 SIM | Apple Pay 的卡在安全芯片里 | 模拟的安全芯片（`hal/se`）和控制器的 AID 路由：清单里标 `se` 的卡由 nfcd 把 AID 路由给芯片，芯片自己应答，主机听不到，应用不在运行、息屏也行；应用经 `se.*`（Open Mobile API 的样子）和芯片里的 applet 说话，清单声明 AID，芯片的访问规则按开发者密钥认应用（§6.1；2026-12-08，单元测试和自测 ✓，只在模拟控制器上）；路由带 NCI 2.0 的电源状态，由卡包里的息屏开关决定、控制器自己执行（§3）；NCI 后端发现、启用 NFCEE（§8.2，只对着假控制器） | **部分**：模拟 ✓，真芯片**未实现** |
| 读卡模式 | `enableReaderMode` | Core NFC | 系统自己用（卡包添加门禁卡时读实体卡）；应用用 `nfc.read`（运行时权限 `nfc_reader`，系统的读卡界面）和 `nfc.transceive`（和 CPU 卡交换命令的会话，至多 30 秒）（§6） | ✓（模拟控制器）；NCI 上只有 UID、没有会话，**未实现**；内核的 NFC 子系统上（6T）有会话，**未上真机** |
| 读标签里的 NDEF | 标签分发（`ACTION_NDEF_DISCOVERED`，前台应用的 `enableForegroundDispatch`） | iPhone XS 起后台读标签，弹通知打开链接 | 只能读卡的手机用着时一直找标签，系统弹出链接和文字，OK 用浏览器打开（§8.4）；`nfc.read` 的回答里有 `ndef`；Type 2、Type 4 标签；没有按内容分给应用 | ✓（模拟控制器）；6T **未上真机** |
| 先看读卡器再选卡 | Android 15 观察模式 + 轮询帧过滤 | iOS 看读卡器的 ECP 帧选快捷交通卡、门禁卡 | 亮屏时 nfcd 看轮询帧里的厂商帧，知道读卡器是闸机、门还是收银台；读卡器的轮询特征只作门禁卡的次要提示（§4） | 模拟控制器 ✓；NCI 上**未实现**（要厂商扩展） |
| 门禁卡 | 没有公开接口 | 国内手机钱包用读卡模式读出未加密卡的 UID，再按这个 UID 模拟 | 同左：卡包里「添加门禁卡」；按使用时间选（§4）；加密卡要控制器支持和卡的密钥 | UID 卡 ✓（模拟）；加密卡**未实现** |
| 快捷交通卡 | 无（交通卡应用自己声明不要解锁） | iOS 快捷交通卡：息屏、锁着都能刷 | 卡包 › 快捷交通卡（清单里 `express: true` 的卡），默认息屏可刷 | ✓ |
| 息屏、挂起时刷卡 | Android 12 起 HCE 服务可以声明 `requireDeviceScreenOn: false` | 小米的门禁卡、iPhone 的快捷交通卡息屏可刷，不用按键 | 控制器按 nfcd 事先摆好的身份自己应答：UID 卡不等主处理器，HCE 由场叫醒的系统答；屏幕不亮（§3、§4、§8） | 模拟 ✓；**未上真机** |
| 快速选卡 | 原生安卓双击电源键默认打开相机，部分厂商可以设成钱包 | iPhone 双击侧边按钮、小米双击电源键打开钱包 / 卡包 | 连按两下电源键（没有电源键时在待机界面连按两下挂断键）打开快速选卡（§5） | ✓ |

## 2. 架构

```
 读卡器（门禁、闸机、收银台）
   │ 13.56 MHz：轮询帧、防冲突、ISO-DEP 的 APDU
   ▼
 NFC 控制器（真机：NXP PN7160 / PN553 一类，NCI；开发机、QEMU：模拟控制器）
   │ hal/nfc.Controller：场强、轮询帧、激活、APDU、读卡模式；息屏时按摆好的身份自己应答；真机上中断是唤醒源
   ▼
 phone-nfcd（系统服务，nfcd.sock）── 选卡、换卡、按使用时间选门禁卡；门禁卡的 UID、刷卡时间、用户的选择存盘；拥有安全芯片
   │ wire RPC + 事件（场的开关、APDU、刷卡结果）；只有 Shell 连它
   ▼
 Shell ── 锁屏、亮屏、前台应用、应用声明的卡、Shell 的时钟 → nfcd；场在时不挂起；快速选卡、倒计时、提示；电源键
   │ phone.Ui：nfc.apdu 事件 / nfc.reply；nfc.state / nfc.set（system 权限）
   ▼
 应用：卡包（系统应用，管卡）；支付示例（交通卡、付款卡；冻结的解冻，不在的后台启动）
```

| 部分 | 位置 |
|------|------|
| 控制器接口、模拟控制器、模拟读卡器、NCI 后端、内核 NFC 子系统的后端（netlink、`AF_NFC`）、唤醒源；读卡模式里留住 CPU 卡交换命令（可选的 `Exchanger`：模拟控制器和内核的后端）、模拟的 CPU 卡（`TransitApplet`）和 NFC 标签（`Type2Tag`、`Type4Tag`）；NDEF 的解析和从标签读出 | `hal/nfc`（`nfc.go`、`sim.go`、`nci.go`、`kernel.go`、`kernel_linux.go`、`wake.go`、`ndef.go`、`tag.go`，含单元测试） |
| 安全芯片：模拟的安全芯片（applet 按 AID 装在里面，收发 APDU）、按 GlobalPlatform SEAC 的访问规则（哪个应用能到哪个 AID；最具体的规则说了算，一样具体的有一条不许就不许，没有规则就不能）、会话和逻辑通道（Open Mobile API 的样子：通道号 1–19 整个芯片共用，会话关了它的通道跟着关，应用不能经通道发 MANAGE CHANNEL 和按名字的 SELECT，通道号由系统写进类字节）、读卡器经控制器来的命令（不看访问规则）、示范的交通钱包 applet（`Purse`：读卡器只能扣款，手机上的应用只能读余额、充值）；控制器把身份里 `SE` 的 AID 按各自的电源状态路由给它（§3：模拟控制器的 `SetSE`；NCI 后端发现、启用 NFCEE 并把路由写给它，§8.2；后面没有安全芯片的控制器拒绝带这种路由的身份，不会改送主机） | `hal/se`（`se.go`、`purse.go`，含单元测试）；路由在 `hal/nfc`（`nfc.go`、`sim.go`、`nci.go`） |
| 选卡、换卡、按使用时间选门禁卡（按节假日日历分日子）、门禁卡、读卡模式（卡包的读卡和应用的读卡会话，一次一个，可以取消）、用着时找标签 | `programs/nfcd`（`engine.go`、`reader.go`、`tags.go`，含单元测试）；程序名 `phone-nfcd`，状态 `<状态目录>/nfc/state.json`（0600） |
| nfcd 拥有安全芯片（§6.1）：模拟控制器上是模拟的芯片 `eSE1`，它装的 applet 的状态和访问规则存在 `<状态目录>/nfc/se.json`（0600，读卡器或应用改了就写，nfcd 重启后还在）；应用的会话和通道（按应用记，应用结束时关）；`se` 卡的 AID 带着卡的电源状态（§3）路由给芯片，屏幕、锁的状态一变就告诉控制器，主机只知道读卡器选了它（`EventOffHost`，NCI 的 RF_NFCEE_ACTION_NTF）；`SIM1`：基带里的 SIM 卡，经 telephonyd 开的逻辑通道，规则是卡里 ARA-M 的（§6.2） | `programs/nfcd/se.go`、`uicc.go`、`engine.go`（含单元测试） |
| 节假日日历的格式和签名（手机和更新服务器共用） | `ota/holidays.go`；更新服务器 `kario-otasrv`（不开源）发 `holidays.json` |
| 方法名和 Shell 与 nfcd 之间的结构 | `svc/nfcd.go` |
| 应用接口、清单检查 | `ui/nfc.go`（`CheckNFCCards`，安装器和商店后台共用）；安全芯片的 `ui/se.go`（`se.*`、`CheckSE`） |
| 卡包 | `apps/cards`（`com.phone.cards`，系统应用，`system` 权限，主菜单） |
| Shell：策略、事件、能力 | `shell/nfc.go`；应用的读卡和读卡界面 `shell/nfcread.go`；标签的弹层 `shell/nfctag.go`；取节假日日历 `shell/holidays.go`；快速选卡、出示、挂断键兼作电源键 `shell/cards.go`；应用的安全芯片会话 `shell/se.go`；电源键 `shell/keys.go`；挂起时的场 `shell/sleep.go`；自测命令 `shell/nfc_headless.go` |
| 设置 › 更多连接 › NFC | `apps/settings/nfc.go` |
| 支付示例的交通卡和付款卡 | `examples/pay-sample/nfc.go`，清单 `examples/pay-sample/manifest.json` 的 `nfc` |
| 交通卡在安全芯片里的示例应用（自测用） | `examples/setransit` |
| 电源键的键码 | 像素渲染器 `paint/src/kms.rs`（`KEY_POWER` → `power`，短按松开时发；按住满 600 ms 发长按，键还按着就发：按键自动重复时按重复，不重复的电源键按渲染器自己的计时）、`paint/src/input.rs`（只有电源键的输入设备也打开） |
| 镜像 | `phone-nfcd.service`（`phone-fw` 配方，开机启动，用主板配置的控制器；不开 IP 套接字，§8.4） |

## 3. 哪张卡什么时候能应答

| 卡 | 亮屏、解锁 | 亮屏、锁着 | 息屏（含挂起） |
|----|:--:|:--:|:--:|
| 门禁卡（系统复制的 UID 卡），「息屏、锁着时也能用」开着（默认） | ✓ | ✓ | ✓ |
| 门禁卡，用户在卡包里关掉了它 | ✓ | — | — |
| 应用的 `other` 卡（交通卡等） | ✓ | 清单里 `requires_unlock: true` 时不行，否则 ✓ | 用户在卡包里打开了「息屏、锁着时也能用」时 ✓（`requires_unlock` 的卡不能开） |
| 快捷交通卡（用户在卡包里选的、清单里 `express: true` 的卡） | ✓ | ✓ | ✓（默认；用户可以关掉） |
| 付款卡（`payment`） | 只有付款应用的：✓ | — | — |
| 设置 › 更多连接 › NFC 关掉时 | — | — | — |

- **安全芯片里的卡（`se`）照同一张表，由控制器执行。** 路由给芯片的那一次刷卡主机根本看不到，系统只能开关路由，不能逐笔放行。所以 nfcd 把每张 `se` 卡的 AID 连同它能应答的电源状态交给控制器（照上表算：NCI 2.0 的「开机」= 亮屏解锁，子状态 2 = 亮屏锁着，子状态 1、3 = 息屏，解锁或锁着），不管它此刻能不能应答；卡包里这张卡的「息屏、锁着时也能用」开关改的就是这条路由的电源状态。屏幕、锁的状态一变，nfcd 当场告诉控制器（`SetPowerState`；NCI 2.0 是 `CORE_SET_POWER_SUB_STATE`，§8.2），控制器自己按状态套用：息屏、锁着时刷开着开关的卡，芯片自己答，主机不醒也行。路由不适用的状态下，读卡器的 SELECT 像没有路由的 AID 一样交给主机（不设「拦下」限定符），nfcd 回 `6A82`，Shell 照常提示（「亮屏后才能用「X」」），和主机上的卡一样。「关机」「电池没电」两个状态从不设：手机关机时芯片里的卡不应答（iPhone 那样的「电量储备」**未实现**）。单元测试 ✓（模拟控制器和假的 NCI 控制器），**未上真机**。
- 付款应用：「用打开的应用付款」打开、前台的应用有付款卡时是它；否则是卡包里选的默认付款应用；没选、又只有一个应用有付款卡时就是它。
- Shell 把锁屏（`c.locked()`，锁屏模型 [31](31-lock-and-biometrics.md)）、亮屏、前台应用、应用声明的卡和 Shell 的时钟（相对系统时钟的偏移、时区的 UTC 偏移）交给 nfcd，变化时再交一次：Shell 的例行检查里比对（亮屏时每半秒一次，息屏时 5 秒一次），息屏、自动锁屏本身就发生在这次检查里，按电源键息屏时当场交过去。nfcd 按使用时间选卡用的就是 Shell 的时钟，自测的 `timeshift`、`nfc clock` 拨的也是它。
- 门禁卡、快捷交通卡息屏时刷成功，Shell 不点亮屏幕；读卡器不认、换了卡时的提示也不亮屏（下一次刷就是换上的卡）。只有付款卡因为锁着、其他卡因为息屏不能应答时，Shell 才亮屏提示「解锁手机后才能用「X」」/「亮屏后才能用「X」」。
- **挂起**：读卡器的场一来，nfcd 告诉 Shell（`field` 事件）；场在的时候 Shell 不让手机挂起（[28](28-battery.md) 的系统睡眠，理由「NFC reader」），叫醒后照例至少醒 10 秒。真机上叫醒手机的是控制器的中断：nfcd 打开 NCI 设备时把它所属设备的 `power/wakeup` 设成 `enabled`（`nfc.WakeSource`，驱动要提供这个属性），控制器在挂起时照样监听（§8）。开发机上的模拟睡眠先「睡」2 秒，这期间读卡器的场来了就当场醒（醒的原因「simulated NFC field」），没来才由模拟的 RTC 把时钟拨到唤醒时间。

## 4. 选卡与自动换卡

**亮屏时看轮询帧（观察模式）。** 屏幕亮着时，读卡器的场一出现，控制器先不应答，只把读卡器的轮询帧交给 nfcd（Android 15 的观察模式）。第一轮轮询结束（`off` 帧）时 nfcd 决定出示哪张卡。有的读卡器在轮询里加一帧说明自己是什么（**厂商帧**），像苹果的 ECP 帧告诉 iPhone 这是闸机、门禁还是收银台。模拟读卡器用我们自己的格式：`4B 50`（「KP」）、类别（1 交通、2 门禁、3 付款）、4 字节编号。真读卡器的 ECP 格式没有公开，nfcd 只认模拟的这种（真读卡器的厂商帧**未实现**）。

**息屏时控制器自己应答。** 屏幕一关手机就可能挂起，主处理器来不及为每个读卡器做决定，所以息屏时（以及没有观察模式的控制器，§8）nfcd 不用观察模式，而是事先把身份摆进控制器：此刻排在最前的门禁卡的 UID，加上 ISO-DEP（应用有卡时就开，路由表里是这时能应答的应用卡的 AID）。只认 UID 的门禁读卡器读到 UID 就开门，控制器自己完成，不等主处理器；闸机、收银台走 ISO-DEP，命令交给被场叫醒的主机。这个身份在场结束、策略变化（锁屏、亮屏、时钟、卡）和醒着时每分钟重新算，变了才重设控制器；挂起的手机至少每 15 分钟被 RTC 叫醒一次做例行维护（[28](28-battery.md)），醒来后 Shell 把策略再交一次，nfcd 按那时的钟点重新摆，所以摆好的卡最多旧 15 分钟；读卡器不认时照样换卡（下面），下一次刷就是换上的卡。

**门禁卡按使用时间选。** 每次门禁卡刷成功，nfcd 记下「卡、时间」（Shell 的时钟、当时的时区，存在状态文件里，至多 400 条，60 天前的丢掉）。给门禁卡排先后时，每张卡的分数是它每次刷卡的分量之和：

- 钟点：刷卡时刻和此刻在一天里相差 d 分钟（跨午夜也算），核 K(d) = (1 − (d/150)²)²，d ≥ 150 时为 0（四次核，标准差约一小时，平滑地从 1 降到 0）；
- 新旧：分量再乘 2^(−天数 / 14)，每两周减半；
- 日子：只算和今天同一类的日子，工作日或休息日，两类日子互不借用。没有节假日日历时工作日是周一到周五，休息日是周六、周日；有地区的日历时，日历里的节假日是休息日，调休上班的周末是工作日（下面）。哪天按刷卡那一刻所在时区的日期算。

分数高的先出示；分数一样（多半是附近钟点都没有记录，比如新加的卡）时，亮屏时先看读卡器的提示（下面），再按卡包里的顺序。卡包里写出每张门禁卡的「常用时段」：每次刷卡前后 60 分钟连成的时段，重叠的合并，每类日子取分量最重的 3 段，按钟点排好、两头取到半点。

例子（自测 ✓）：卡包里「家」在前、「公司」在后。第一个工作日 9:00 没有记录，公司大门先拿到排第一的「家」，不认，换成「公司」，第二次刷开，记下「公司 9:00」；9:40 再刷，9:00 那次离得近，第一次就出示「公司」；下一个工作日 9:00 也是。把「公司」在卡包里排到第一以后，20:00 附近没有记录，家门按顺序先拿到「公司」，不认，换成「家」刷开；再下一个工作日 20:00，「家」有了这个钟点的记录，比顺序优先，第一次就出示「家」，9:00 照旧先出示「公司」。卡包里分别写着「门禁卡 · 工作日 8:00–10:30」和「门禁卡 · 工作日 19:00–21:00」。

**节假日日历。** 更新服务器在 `latest.json` 旁边发 `holidays.json`（`ota.Holidays`）：按地区（ISO 3166 的两个字母）列出法定节假日（`days_off`）和调休上班的周末（`workdays`），日期是那个地区自己的；签法和 `latest.json` 一样，只是签名里多了文件名（`ota.DataMessage`，[25](25-system-update.md) §0）。有更新服务器时 Shell 每天取一次（失败了一小时后再试），核对签名、签发时间、不比手里的旧，存在 `<状态目录>/shell/holidays.json`，把手机的地区（设置 › 更多设置 › 地区，自动时取 SIM 卡的国家，[19](19-core-apps.md)）的日子随策略交给 nfcd；换了地区，下一次策略就是新地区的。没有日历或日历里没有这个地区时照旧按周一到周五。

```json
{"format": "kario-holidays/1",
 "regions": {"CN": {"source": "<通知的名称和日期>", "days_off": ["<YYYY-MM-DD>", "…"], "workdays": ["<YYYY-MM-DD>", "…"]}}}
```

平台不带日历，也不编造日期：中国的放假和调休每年由国务院办公厅发通知定，要有人对着通知核对后放到更新服务器上（真的日历数据**未实现**）。自测用的是测试日历（`nfc holidays fixture`，§7），不是官方的：锁着、息屏时（没有读卡器的提示），调休上班的周六 20:00，家门第一次就出示「家」（工作日 20:00 的刷卡算数）；放假的周三 20:00 算休息日，休息日还没有记录，按卡包里的顺序先出示「公司」，换成「家」刷开；之后「家」的常用时段里多了休息日的 19:00–21:00（自测 ✓，查的是卡包拿到的 `usual`；卡包上「休息日 …」的写法由单元测试核对）。

**读卡器的轮询特征，只作次要提示。** 亮屏时（观察模式下）nfcd 还记得哪张门禁卡被哪个读卡器收过（读卡器轮询里自己的厂商帧算出的特征，至多 32 个，60 天），只在时间分数一样时用来排先后，排在卡包的顺序之前。不当主规则的原因：普通读卡器的轮询（开场、轮询 A、关场）同一类都一样，分不出家门和公司的门，只有带厂商帧的读卡器才分得出；只有亮屏、有观察模式的控制器才看得到轮询（息屏时控制器自己应答，NCI 上还要厂商扩展）；而用户按时间刷卡的习惯在所有控制器上都看得到，主人要的也是按使用时间选。

**先出示哪张。** 依次看：
1. 用户在快速选卡或卡包里选的卡（60 秒内）；
2. 读卡器刚拒绝过一张卡时排到下一张的卡（2 分钟内的下一次刷卡）；
3. 能应答的卡里：厂商帧说的类别（门禁卡、快捷交通卡、付款卡）在前，再按卡包里的顺序，门禁卡占的那些位置按上面的分数重排；2 分钟内被拒过的卡不排。

读卡器说自己是收银台、而付款卡只是因为锁着（或息屏）不能应答时，手机什么都不出示，并亮屏提示「解锁手机后才能用「支付示例付款」」，而不是拿门禁卡去碰运气；用户就在收银台前解锁的话，nfcd 一拿到新的锁屏状态（§3），读卡器还在轮询就出示付款卡（单元测试 ✓）。息屏时同样：收银台经 ISO-DEP 选 PPSE，nfcd 回 `6A82` 并亮屏提示先解锁（自测 ✓）。

**HCE 的路由。** 出示应用的卡时，手机以 ISO-DEP 应答，那张卡的 AID 排在前面，其他能应答的应用卡的 AID 也都在：读卡器选哪个 AID，命令就交给哪张卡的应用（两张卡声明同一 AID 时给排在前面的）。选的 AID 属于一张这时不能应答的卡（比如锁着时的付款卡）时，nfcd 回 `6A82`，并提示要解锁。不知道读卡器是什么（息屏时，或没有厂商帧）时，门禁卡的 UID 和 ISO-DEP 一起出示（§8 的双界面身份）。

**算不算刷成功。**

| 出示的卡 | 成功 | 失败 |
|----------|------|------|
| UID 卡（门禁卡；读卡器没讲 ISO-DEP） | 读卡器激活一次、然后让卡休眠（HLTA），没有再轮询它 | 读卡器又轮询它（重新激活）、或者没让它休眠就撤场；一次都没激活不算 |
| 应用的卡（HCE） | 最后一条命令的回答没有出错（`9000`、`61xx`、`62xx`、`63xx`），应用都及时答了 | 回答出错（如 `6A82`、`6985`、`9401`），应用没答完读卡器就走了，或者读卡器一条命令都没发 |

门禁读卡器不会告诉卡「我认了你」，所以 UID 卡的判断是推测：认卡的读卡器多半让卡休眠、开门；不认的多半接着轮询。模拟读卡器按这个规律做，真读卡器上**未验证**。

**换卡。** 失败时，nfcd 在候选里挑下一张（门禁卡失败时只换另一张门禁卡，应用的卡已经在 ISO-DEP 里了；应用的卡失败时，只有声明了读卡器所选 AID 的另一张卡才有意义，读卡器一条命令都没发时也可以是门禁卡），作为下一次刷卡先出示的卡，Shell 提示「已换成「X」，请再刷一次」（息屏时不亮屏）；用户正在出示选的卡时，出示的换成这一张，倒计时重新开始。成功时清掉被拒的记录和「下一张」，结束出示，门禁卡记下这次刷卡的时间。

## 5. 卡包、快速选卡、电源键、设置

**卡包**（系统应用 `com.phone.cards`，主菜单里，`system` 权限）：按卡的顺序列出所有卡（「1. 家」……），每张卡下面一行写它是什么：门禁卡写常用时段（「门禁卡 · 工作日 8:00–10:00、12:00–14:00 · 休息日 10:00–12:00」，还没刷过时写 UID 的末两位；关掉了息屏可用时写「门禁卡 · 解锁后才能刷」），交通卡写应用名（息屏可用时加「· 息屏可刷」），付款卡写「付款卡 · 应用名」；快捷交通卡、默认付款卡标在右边。OK 出示这张卡（系统的倒计时，见下）；卡的选项：门禁卡改名、删除（确认），能当快捷交通卡的卡「设为快捷交通卡」/「不再作为快捷交通卡」，付款卡以外的卡「只在解锁时可用」/「息屏、锁着时也能用」（`requires_unlock` 的卡没有这一项），每张卡上移、下移。下面一组「付款和交通」：默认付款应用、用打开的应用付款、快捷交通卡；最后两行说明门禁卡和快捷交通卡息屏、锁着不用按键就能刷、按使用时间选，以及 OK 出示和连按两下电源键。页面选项里「添加门禁卡」。卡包用的全是 `nfc.state` / `nfc.set`（§6），UID 留在 nfcd 里，卡包只拿到末两位。

nfcd 重启时（崩溃后 systemd 或 Shell 自己的监管过 1 秒再起它；开机时它比卡包晚起来）卡包读不到：读到过的卡留着，不换成「这台手机没有 NFC」；还没读到过时写「卡暂时读不出来，稍后会自己显示。」。「这台手机没有 NFC」只在 Shell 答 `ui.ErrNoNFC`（没有 nfcd 的套接字，§8.1）时写。Shell 一订阅到 nfcd 就给在跑的卡包发 `nfc.state` 事件，它重新读；不轮询（`apps/cards` 的 `TestCardsStayWhileNfcdRestarts`、`TestCardsOpenedWhileNfcdRestarts`，`shell` 的 `TestCardPackHearsNfcdBack`，拿掉改动都失败；自测「打开卡包时的 phone-nfcd」，[40](40-testing.md) §12；**未上真机**）。短信、电话的最近通话也这样（[32](32-messaging.md) §9，[19](19-core-apps.md) §5.5）。

**添加门禁卡**：卡包写「把卡贴在手机背面」，nfcd 用读卡模式读卡（至多 20 秒；退出这一页时卡包发 `nfc.set` 的 `cancel_read`，当场停止，不占着读卡器）：
- 未加密的 UID 卡：nfcd 把它记下等着添加，卡包请用户起名（默认「门禁卡 N」），保存后 UID 存进 nfcd 的状态文件，应用拿不到；
- 加密的 MIFARE Classic 卡：提示复制要用卡的密钥，手机没有（**未实现**：要控制器能模拟扇区，还要从物业拿到密钥）；
- 智能卡（CPU 卡，ISO-DEP）：提示请在发卡方的应用里添加；
- 已经在卡包里的卡（同一 UID）：提示它在卡包里叫什么。

**快速选卡**：**连按两下电源键**（400 ms 内），在任何界面、锁着也行，像小米双击电源键打开卡包、iPhone 双击侧边按钮打开钱包。第一下照常（亮屏时息屏，息屏时亮屏），第二下点亮屏幕，400 ms 里没有第三下就弹出快速选卡（系统弹层，锁着的界面一样在后面；放在 Shell 里，又快又能盖在锁屏上）；连着按三下以上（比如屏幕没反应、着急乱按）不弹，只是息屏、亮屏，最后照最后一下（[28](28-battery.md) §7）。快速选卡：按卡包的顺序列出卡，此刻门禁读卡器会自动拿到的那张标着「自动」，数字键 1–9 直选，选一张就出示；锁着时选付款卡提示先解锁。通话中、来电或闹钟响着时不算。没有单独电源键的键盘机用挂断键：在待机界面或锁屏上（停一下之后）400 ms 内连按两下挂断键。第一下在那里本来就没事可做（已经在待机，或者只是点亮屏幕），所以和挂断键按一下回待机不冲突；从应用里、通话中按的挂断键照旧回待机、挂断，不算第一下，连着狂按挂断键也不会打开它。自测脚本一开始把挂断键的连按关掉（脚本的按键比人快，上一个用例最后的挂断键和下一个用例开头的挂断键会被当成连按），测它的用例用 `nfc picker on` 打开；电源键的连按一直开着。

**电源键**（键名 `power`，像素渲染器把 `KEY_POWER` 映射成它，[10](10-keyboard-interaction-model.md) §1、[18](18-nokia-form-factors.md) §5.1）：按一下息屏（锁不锁照息屏的规则，[31](31-lock-and-biometrics.md) §2.1）或亮屏；来电响铃时按一下静音；连按两下快速选卡；按住满长按的时间（默认 600 ms，不短于 500 ms，[28](28-battery.md) §7）、键还按着时打开电源菜单（不自动重复的电源键由渲染器自己计时，§9）（「关机」「重启」，在手机上交给 systemd，开发机上只提示「这不是手机，不关机」）。没有电源键的机型，按住挂断键也打开这个菜单（诺基亚的按住红键关机）。

**出示**：弹层写卡名、「请靠近读卡器」和剩余秒数，60 秒后或刷成功 1.5 秒后自己关掉；返回键停止出示。

**设置 › 更多连接 › NFC**：只有 NFC 开关和「卡包」一行（写着有几张卡，OK 打开卡包，经 `nfc.set` 的 `open_cards`），最后一行写明控制器（开发机上是「模拟的控制器：这台机器没有 NFC 芯片」）。

| 卡包 | 锁屏上的快速选卡 | 出示 | 设置 › NFC |
|:--:|:--:|:--:|:--:|
| ![](img/px-nfc-cards.png) | ![](img/px-nfc-pick.png) | ![](img/px-nfc-present.png) | ![](img/px-nfc-settings.png) |

## 6. 应用接口

清单（[22](22-developer-api.md) §1）：

```json
"permissions": ["nfc"],
"nfc": [
  {"id": "transit", "category": "other", "description": "支付示例交通卡", "aids": ["F04B5354524E53"], "express": true,
   "locales": {"en": "Pay sample transit card"}},
  {"id": "pay", "category": "payment", "description": "支付示例付款", "aids": ["325041592E5359532E4444463031", "F04B5350415901"]}
]
```

| 字段 | 说明 |
|------|------|
| `id` | 小写字母、数字、`-`、`_`，至多 16 个，清单里唯一；事件里用它说是哪张卡 |
| `category` | `payment`（只给默认付款应用、只在解锁时）或 `other` |
| `description` | 卡包里的名字，1–32 个字；`locales` 按语言给译名 |
| `aids` | 1–16 个 AID（十六进制，5–16 字节）；一个 AID 只能在一张卡里；PPSE（`2PAY.SYS.DDF01`）只能在付款卡里 |
| `requires_unlock` | `other` 卡锁着时不应答，用户也不能让它息屏可用 |
| `express` | `other` 卡可以被用户设成快捷交通卡 |
| `se` | 卡的 applet 在安全芯片里（§6.1）：AID 路由给芯片，应用收不到这张卡的命令；不能列 PPSE |

装应用时（`shell/install.go`）和商店后台（`appstore`）用同一个 `ui.CheckNFCCards` 检查，有卡没声明 `nfc` 权限的装不上。一个应用最多 8 张卡。

卸载时 Shell 请 nfcd 忘掉这个应用（`forget`，`svc.NFCForget`）：用户对它的卡做的选择（默认付款应用、快捷交通卡、息屏可用、卡的顺序）删掉、写盘，策略随即重算，同一 ID 再装的应用不会接着当默认付款应用或交通卡。以前卸载从来不删这些选择。nfcd 当时没起或没回话，Shell 记着，下一次再请（[11](11-platform-architecture.md) §17）；旧的 nfcd 不认识 `forget`，Shell 当作没有要删的。再请一次、请一个没有选择的应用都不算错。测试：`TestForgetDropsAnAppsChoices`（在改之前的 nfcd 上失败：没有这个调用）。

能力和事件（[22](22-developer-api.md) §4.11、§5）：
- `nfc.apdu` 事件：`{session, card, aid, apdu}`，读卡器选中这张卡的 AID 之后的每一条命令（包括 SELECT 本身），十六进制；
- `nfc.reply`：`{session, apdu}`，回答最近这一条命令，以状态字结尾（`9000` 成功）；只有命令交给的那个应用能答，读卡器走了以后再答会报错；
- `nfc.state` / `nfc.set`：卡包和设置用（`system` 权限，Shell 的 broker 按权限把关）。`nfc.state` 给出卡（门禁卡带常用时段 `usual`；每张卡的 `locked`：息屏、锁着时能不能用，`locked_fixed`：不能改）、此刻门禁读卡器先拿到的门禁卡 `door_first` 和用户的选择，等 nfcd 拿到此刻的策略再答（卡名是现在的语言，每个应用的卡都在；Shell 平时随整理把策略交给 nfcd，亮屏时每 0.5 秒，以前刚换语言就打开卡包会列出旧语言的卡名）；`nfc.set` 的键除了开关、默认付款应用、快捷交通卡、顺序，还有 `locked`（`card`、`on`）、卡包的 `read`（读卡模式，回答里的 `read` 说读到了什么）、`cancel_read`（停掉正在等卡的 `read`）、`add_door`、`rename`、`delete`、`present`（由 Shell 出示并显示倒计时）、`open_cards`（由 Shell 打开卡包）。
- `nfc.deactivated` 事件：`{session, card, reason}`，读卡器用完了这张卡：`link_loss`（场没了、读卡器让卡休眠或 DESELECT）或 `deselected`（读卡器选了别的 AID），每次选中一张卡至多一次；只给还在运行的应用（冻结的解冻一秒），已经结束的不为它启动。

读卡模式（`nfc.read`、`nfc.transceive`，[22](22-developer-api.md) §4.11）：应用在清单里声明运行时权限 `nfc_reader` 并在 `purposes` 里写用途，第一次读卡时系统问用户。只有前台应用能读，同一时间只有一个读卡（卡包的也算）。`nfc.read` 弹出系统的读卡界面，写着是哪个应用要读，返回键停止（应用得到 `cancelled`）；读到卡时答 UID、ATQA、SAK、是不是 ISO-DEP；标签里有 NDEF 消息时还有 `ndef`：每条记录一项，`kind` 是 `uri`（`uri`，智能海报的标题在 `text`）、`text`（`text`、`lang`）、`mime`（`type`，`text/*` 的内容在 `text`）或 `other`（`type`），至多 16 条，每条文字至多 2048 字节（§8.4）。CPU 卡（ISO-DEP）在控制器留得住它时还有一个会话：`nfc.transceive` 在里面一条条发命令、拿回答，界面改成「请让卡停在手机背面」；会话在应用 `close`、用户按返回、卡拿开、30 秒到了，或者应用结束、离开前台时结束，界面随之关掉。`phone-nfcd` 崩溃时会话随它没了：界面也关掉，等卡的 `nfc.read` 失败，原因是「NFC 服务停止了」（用户的语言），之后的 `nfc.transceive` 被拒；新进程起来后再读照常（[40](40-testing.md) §12；卡包自己读卡时和别的失败一样写「没有读到卡」）。卡模拟照常进行：读卡时手机照样能被读卡器刷。

应用要快：读卡器每条命令只等一会儿。模拟读卡器每条命令等 3 秒（乘自测的超时倍数）；真闸机给的时间短得多，冷启动可能来不及（**未上真机**，打算：快捷交通卡的应用在息屏时预先解冻，或者把卡放进安全芯片，§6.1，真机上**未实现**）。

### 6.1 安全芯片里的卡和 `se.*`

照 Android 的 `OffHostApduService` 和 GlobalPlatform 的 Open Mobile API（OMAPI）。示例应用 `examples/setransit` 的清单：

```json
"permissions": ["nfc", "secure_element"],
"nfc": [{"id": "transit", "category": "other", "description": "芯片交通卡", "aids": ["F04B4152494F5345"], "express": true, "se": true}],
"se_aids": ["F04B4152494F5345"]
```

- **读卡器这边**：nfcd 把 `se: true` 的卡的 AID 连同它能应答的电源状态（和别的卡一样照 §3：快捷交通卡、「息屏可刷」）放进控制器身份的 `SE`，控制器在这些状态下把读卡器对这些 AID 的 SELECT 和之后的命令都交给芯片，芯片自己回答；主机只收到「读卡器选了芯片里的这个 AID」（`EventOffHost`），nfcd 据此算这张卡用过了（结果事件是 `ok`：手机看不到芯片的回答，读卡器认不认它不知道）。应用不在运行、冻结、息屏都一样，不叫醒应用（HCE 的卡要叫醒应用来答，§6）。没有芯片的控制器上（模拟控制器有；NCI 控制器列出了说 APDU 协议的 NFCEE 时也有，§8.2）这些 AID 哪儿也不去，从不改送主机：主机上的应用不能替芯片回答。
- **应用这边**（[22](22-developer-api.md) §4.11.1）：`se.readers` 列出芯片（模拟控制器上是 `eSE1`），`se.open` 开会话，`se.channel` 按 AID 开逻辑通道（拿到 applet 对 SELECT 的回答），`se.transmit` 发命令，`se.close` 关。Shell 先查清单，AID 不在 `se_aids` 里的直接拒绝；再把应用的身份交给 nfcd，由芯片自己的访问规则（GlobalPlatform SEAC）决定：商店装的应用按开发者密钥的 SHA-256，系统镜像里的应用按 `image:` 加应用 ID（为什么见 [22](22-developer-api.md) §4.11.1）。拒绝和 OMAPI 一样分几种：没有这块芯片、清单没声明、规则不让、没有这个 applet、通道用完了、不许的命令（MANAGE CHANNEL、按名字的 SELECT）、会话或通道已经关了。应用结束时 Shell 请 nfcd 关掉它所有的会话（`se.end`）；nfcd 刚开好会话应用就结束了的，Shell 马上关掉那个会话。
- **谁拥有芯片**：nfcd。它本来就管控制器的路由，芯片和路由在一个进程里，读卡器能到芯片里哪个 AID、哪个应用占着哪个通道由同一处决定，Shell 或应用不在时芯片照样应答读卡器。芯片里的东西（applet 的状态、访问规则）存在 `<状态目录>/nfc/se.json`（0600），读卡器扣了款或应用充了值就写，nfcd 重启后钱包还在（真芯片存在自己的闪存里）；会话和通道不存，nfcd 重启后都没了，应用再开。
- **模拟的芯片里装什么**是发卡方的事：真的 applet 由发卡方的 TSM 用 GlobalPlatform 的 SCP02 / SCP03 密钥装进芯片、写访问规则，手机拿不到这些密钥（模拟芯片里照这个做的一遍：§6.3）；模拟控制器上由测试和自测代替发卡方（`sim.se`：装一个交通钱包 applet、给一个应用一条规则，或者收回）。示范的钱包读卡器只能扣款、应用只能读余额和充值；真的钱包只认发卡方服务器在它的密钥下发来的充值（**未实现**）。
- 测试：`hal/se`（芯片的映像：钱包和规则存下再恢复，认不出的 applet 种类、坏的状态不恢复）；`hal/nfc`（路由给芯片时主机收到 `EventOffHost`；模拟控制器按电源状态套用芯片的路由：息屏锁着时只在路由列了这个状态时由芯片付款，否则芯片、主机都听不到（有 HCE 时 SELECT 交给主机）；NCI 的部分见 §8.2）；`programs/nfcd`（卡包的开关就是路由的电源状态：关着时息屏锁着刷不了，钱包不动，提示亮屏，开了由芯片付款、应用一条命令也收不到，亮屏解锁时不管开关都能刷，控制器拿到的状态依次是息屏锁着、亮屏解锁；路由跟着卡的 `se`：HCE 的卡交给应用，`se` 的卡交给芯片，应用一条命令也收不到；锁着、息屏、应用不回答时芯片里的快捷交通卡照样过闸机，同一张卡放在主机上就超时；没有芯片时 `se` 卡的 AID 哪儿也不去；应用的会话：规则不让的应用、没有的 applet、MANAGE CHANNEL 和按名字的 SELECT、别的应用的通道都被拒，每个应用 4 个会话、整块芯片 19 个通道，应用结束后它的会话和通道都关；钱包和规则在 nfcd 重启后还在，文件 0600）；`shell`（清单没声明的 AID 不去问 nfcd；商店装的应用的身份是开发者密钥的哈希，系统应用是 `image:` 加 ID，规则不让的被拒；没有安装记录、小程序、没声明权限的开不了会话；应用结束时请 nfcd 关掉会话，应用结束后才开好的会话马上关掉）；`ui`、`appstore`（清单检查）；`apps/cards`（芯片里的卡和同一张主机上的卡显示得一样：那一行、标记、选项，息屏开关在内）。自测：§9 第 10 个用例。

### 6.2 SIM 卡当安全芯片：`SIM1`（2026-12-08，手机上的路 2026-12-09；开发机上 ✓；手机上的路对着替身测过，**未上真机**）

运营商的「超级 SIM 卡」里能装 applet（数字人民币的 SIM 卡硬钱包、交通卡、银行卡）。OMAPI 把它叫作 reader `SIM1`，和 `eSE1` 并列；应用的接口和 §6.1 一样（`se.readers` 列出 `SIM1`，`se.open` 给 `reader: "SIM1"`，之后 `se.channel`、`se.transmit`、`se.close` 照旧，清单的 `se_aids` 照样先查）。不同在三处：

- **通道走基带**：SIM 卡插在基带那边，主机碰不到它。逻辑通道（ISO 7816-4 §7.1.2：MANAGE CHANNEL，再在新通道上按名字 SELECT）由基带开、在上面收发 APDU、关：QMI 的 UIM 服务是 Open Logical Channel、Send APDU、Logical Channel，AT 基带是 3GPP TS 27.007 的 `+CCHO`、`+CGLA`、`+CCHC`。基带归 telephonyd（手机上经 ModemManager），nfcd 不另开一条到基带的路：它经 telephonyd 的 socket 调 `uicc.open`、`uicc.transmit`、`uicc.close`、`uicc.state`（[04](04-ui-language-telephonyd.md)「SIM 卡当安全芯片」一行）。telephonyd 给每个通道一个从不重复的名字（`u1`、`u2`……，卡换了也不会撞上新卡的通道），自己把通道号写进类别字节，不让 MANAGE CHANNEL 和按名字的 SELECT 经通道发出。通道归开它的连接（2026-12-09）：别的连接用这个名字发 APDU 回 `the SIM's channel is closed`，用它关通道什么也不关（回成功，和关一个已经关了的通道一样）；一个连接断了（nfcd 崩了、被杀了），telephonyd 在卡上关掉这个连接开的所有通道，别的连接的照旧，不发 `uicc` 事件（开它们的已经不在了）。SIM 卡只有 3 到 19 个逻辑通道，以前 nfcd 每死一次，它开的通道就一直占着，直到卡、基带或 ModemManager 走了。
- **规则是卡自己的**：nfcd 照 GlobalPlatform SEAC v1.1 当访问控制的执行者（Android 的 SecureElementService 也是这样）。应用每开一个通道，nfcd 先经自己的一个通道选中 ARA-M（AID `A00000015141434C00`），`GET DATA [All]`（`80 CA FF 40 00`，一次装不下的用 `GET DATA [Next]` 接着读）读出全部规则，关掉这个通道，再决定（`hal/se/seac.go`）。一条规则（REF-AR-DO）是 applet（AID-REF-DO `4F`，空的是所有 applet）、应用（Hash-REF-DO `C1`，应用签名证书的 SHA-1 或 SHA-256，空的是所有应用）和 APDU 能不能过（APDU-AR-DO `D0`：never、always，或者 8 字节一条的过滤：命令头和掩码）。Kario 的应用按开发者密钥的 SHA-256 对 `C1`（和 eSE 的规则一样按密钥，§6.1）；系统镜像里的应用没有哈希，只有对所有应用的规则管它。冲突照 SEAC §3.2.1（和 Android 的 AccessRuleCache 一样）：先找这个 applet 和这个应用的规则；没有时，这个 applet 有点名别的应用的规则就不让；再是这个 applet 对所有应用的；再是所有 applet 对这个应用的（有点名别的应用的这种规则时不让）；再是所有 applet 对所有应用的；都没有就不让。同一个 REF-DO 的几条规则合起来时 never 先于过滤，过滤先于 always；只有 NFC-AR-DO、没有 APDU-AR-DO 的规则算不让。没有 REF-DO 里 AID 的规则（Android 的运营商特权规则，管电话功能不管 applet）和默认 applet（`C0`，只在基本通道上，应用拿不到）的规则不算。过滤在这个通道上的每条命令都查。没有 ARA-M 的卡谁也不让（较老的卡把规则放在 PKCS#15 的 EF_ARF 里，**未实现**）。规则每开一个通道读一次：发卡方空中改了规则，下一个通道就照新的；不缓存（SEAC 的 Refresh Tag 能省掉重读，**未实现**）。
- **卡会被拔掉**：只要有应用开着 `SIM1` 的会话，nfcd 就订阅 telephonyd 的事件。卡取出时 telephonyd 关掉它所有的通道，发 `uicc` 事件，nfcd 关掉 `SIM1` 所有的会话：应用之后的调用回「会话或通道已经关了」，`se.readers` 里 `SIM1` 的 `present` 为 false，再开会话回「没有这块芯片」，卡放回后照常。telephonyd 退出也一样（它开的通道跟着没了）。没有会话时 nfcd 不订阅，基带的消息不叫醒它。

在哪儿有：开发机和 QEMU 上，telephonyd 的模拟基带带一张模拟的卡（`telephonyd/src/uicc.cpp`）：一个 ARA-M（规则由测试钩子 `sim.uicc` 设，起初一条也没有，谁也不让），一个钱包 applet（AID `F04B4152494F5055525345`，命令和 `hal/se` 的 Purse 一样：读余额、充值；扣款是读卡器的，经通道发来拒绝），基本通道外三个逻辑通道，像多数 SIM 卡。手机上 ModemManager 后端经板子的 SIM 通道程序（§6.2.1）到卡：6T 上是 kario-bsp 的 `phone-qcom-uicc`，经 qmi-proxy 用 QMI 的 UIM 服务（查过的、为什么选这条路见 [04](04-ui-language-telephonyd.md)「SIM 卡当安全芯片」；6T 上照 [39](39-oneplus-6t.md) §14.81 试，**未上真机**）；没有这个程序的板子上 telephonyd 回 `the SIM's logical channels are not available with this modem backend`，`se.readers` 里没有 `SIM1`。没有 NFC 的板子不跑 nfcd，也就没有 `SIM1`。SIM 卡经 SWP 接 NFC 控制器、读卡器直接刷 SIM 卡里的 applet（UICC 当 NFCEE）**未实现**。

测试：`hal/se`（`TestParseRules`：SEAC 附录 D 的布局、两字节的长度、同一 REF-DO 的规则合并、运营商特权规则和默认 applet 的规则不算、坏的长度报错；`TestDecide`：§3.2.1 的每一种情况和过滤；`TestUICC`：对着一张模拟的卡，规则分几次才读完，ARA-M 的通道读完就关，别的应用、系统应用被拒，卡改了规则下一个通道就照新的，过滤，第四个通道开不了，关通道、关会话时卡上的通道也关，卡拔掉后通道和会话都关，没有 ARA-M、没有规则都不让）；`programs/nfcd`（`TestSIMReader`、`TestSIMWithoutRules` 对着真的 `phone-telephonyd`（模拟基带，`make telephonyd`）：经 `se.*` 开会话和通道、读余额、充值，按名字的 SELECT 被拒，规则不让的应用和系统应用被拒，卡改了规则就照新的，过滤，会话关掉时卡上的通道也关、不再订阅，卡取出时所有会话和通道都关、`SIM1` 不在、开不了会话，放回后能再开，telephonyd 退出时也都关，没有 ARA-M 时不让、有了就让；`TestNoSIMReader`：没有 telephonyd、后端没有通道时没有 `SIM1`，`eSE1` 照旧排第一）；telephonyd 的 `test_uicc`（[04](04-ui-language-telephonyd.md)）和 `test_uicc_clients`（经真的 Server 的两个连接：别的连接用不了、关不了一个通道，连接断了时它的两个通道在卡上关掉，另一个连接的留着）。自测**没有加**：还没有用 `SIM1` 的应用。

#### 6.2.1 板子的 SIM 通道程序（2026-12-09；对着替身 ✓；**未上真机**）

ModemManager 没有 SIM 卡逻辑通道的接口（1.24.2 的 `Sim` 只有 PIN 的方法；`Modem.Command` 要 `--debug` 才收 AT，6T 的基带也没有 AT 口；[04](04-ui-language-telephonyd.md)「SIM 卡当安全芯片」）。所以板子的 SoC 胶水带一个到卡的程序，telephonyd 的 ModemManager 后端跟它说话（`telephonyd/src/uicc_link.hpp`）。约定就是下面的套接字和这几行，别的 SoC 的胶水照样实现：

- **套接字**：程序拥有 `/run/phone/uicc.sock`（Unix 流套接字；telephonyd 的 `--run-dir` 下的 `uicc.sock`，或者 `--uicc-socket`），只给 root（0600），telephonyd 以 root 运行。6T 上由 systemd 的套接字单元拥有，第一次连接时才起程序。有没有这个套接字就是板子有没有通道：没有时 `uicc.state` 回 `the SIM's logical channels are not available with this modem backend`，nfcd 不列 `SIM1`。
- **一行一个请求**：ASCII，按来的顺序一个一个回答，一个回答一行，字节用十六进制（大小写都收，telephonyd 发小写），一行至多 1024 字节：

  | 请求 | 回答 | 说明 |
  |------|------|------|
  | `open <aid>` | `ok <n> <select>` | 开一个到 applet `aid`（5 到 16 字节）的通道；`n` 是卡上的通道号（1 到 19），`select` 是 applet 对 SELECT 的回答，以状态字结尾 |
  | `transmit <n> <apdu>` | `ok <answer>` | 在通道 n 上发 APDU（4 到 261 字节），类别字节里已经是这个通道（telephonyd 写的）；`answer` 是卡的回答，以状态字结尾 |
  | `close <n>` | `ok` | 在卡上关掉通道 |
  | 任何一个 | `err <词> [<原因>]` | `noapplet`（没有这个 applet）、`full`（没有空的通道）、`closed`（这个连接上没开着通道 n）、`nocard`（卡不在，这个卡槽的通道跟着没了）、`failed`（别的，原因是基带的原话）；telephonyd 依次回 `no such applet on the SIM`、`the SIM has no logical channel free`、`the SIM's channel is closed`、`no SIM card` 和原因 |

- **连接就是会话**：哪一头关掉连接，这个连接上开的通道都关：程序在卡上关掉它们，telephonyd 算它们没了，发 `uicc` 事件列出它们的名字。telephonyd 在第一个 `uicc.open` 时连上，开着通道时一直连着，最后一个通道关掉 30 秒后断开；一个回答超过 10 秒没来、回答不对、没有请求却来了回答，都算程序坏了，telephonyd 断开连接。卡被拔出（Kario 的 ModemManager 把基带的 `Sim` 设成 `/`，补丁 0015）、基带消失、ModemManager 退出时 telephonyd 也放开程序：ModemManager 重新建的基带（别处插拔了卡、重新探测）也带走通道，应用再开；卡不在时 `uicc.open` 直接回 `no SIM card`，不去问程序。
- **6T 上的**（kario-bsp `meta-kario-qcom` 的 `phone-qcom` 里的 `phone-qcom-uicc`）：C 写的，用 libqmi（1.36 起），经 qmi-proxy，和 ModemManager 自己的请求、`sim-phonebook` 一样，基带不会有第二个主人。`open` 是 Get Card Status（主配置会话所在的卡槽，没有会话时用 `--slot`；卡不在回 `nocard`）加 Open Logical Channel（0x0042：卡槽、AID、P2 要 FCI；回通道号、卡的状态字、SELECT 的回答：状态字 6A82 回 `noapplet`，6A81、6881、6A84 和 QMI 的 InsufficientResources 回 `full`）；`transmit` 是 Send APDU（0x003B：卡槽、通道号、APDU）；`close` 是 Logical Channel（0x003F：卡槽、通道号）。UIM 服务只用一个客户端，第一个请求时拿，有连接就留着（通道可能属于开它的客户端，**未验证**），最后一个连接走了就放掉，程序随后退出（套接字下次再起它）。卡不在时被拒的 APDU 回 `nocard`；qmi-proxy 没了（基带没了）时所有连接都断开。不用 ModemManager 的 `--debug`，不用 AT。测试人员用 `phone-qcom-uicc --probe <aid> [<apdu> ...]` 经同样的代码开一个通道、发几条命令、关掉，每行都打出来（[39](39-oneplus-6t.md) §14.81）。

测试：telephonyd 的 `test_uicc_link`（后端这一头对着事件循环上的假程序：一来一回、拒绝换成 telephonyd 的话、没开着的通道不问程序就拒、关通道时告诉卡、空闲 30 秒后断开，程序走了、10 秒不答、回答不对、没有请求的回答、太长的一行、开着通道时说 `nocard`：通道没了，只说一次）；`mm_test.py` 的 `sim_channels*`（ModemManager 后端对着 `mock_mm.py` 和假程序：一来一回、类别字节里的通道号、被拒的 applet、在卡上关掉通道；会话中拔卡，一个 `uicc` 事件，放开程序，卡放回前回 `no SIM card`；会话中程序走了、ModemManager 退出；一个客户端开着两个通道断了：程序收到两个 `close`，另一个客户端的通道留着，别的连接用不了它；没有套接字就没有通道）；kario-bsp 的 `tests/uicc-test.py`（6T 的程序对着说 QMUX 的假 qmi-proxy：一来一回带卡槽和通道号、主配置会话的卡槽、不问基带就拒的、按顺序回答、telephonyd 关通道时和连接断开时在卡上关、另一个连接的留着、放掉客户端、程序退出、会话中拔卡、qmi-proxy 没了、`--probe`）。6T 上：[39](39-oneplus-6t.md) §14.81，**未上真机**。

### 6.3 往芯片里装 applet：SCP03 和 TSM 的替身

真芯片里的 applet 由发卡方的 TSM（可信服务管理）远程装进去、个人化：TSM 和芯片的安全域（GlobalPlatform 的发行方安全域 ISD，给服务商开的补充安全域 SSD）之间开一条 SCP03 安全通道，手机上的钱包应用只转发 APDU。模拟的芯片照这个做了一遍（`hal/se` 的 `scp03.go`、`gp.go`，TSM 的替身 `hal/se/tsm`），**只在模拟芯片里，只用测试密钥**：

- **SCP03**（GlobalPlatform Card Specification v2.3 Amendment D v1.1.2，S8 模式）：静态 AES 密钥 Key-ENC、Key-MAC、Key-DEK；每个会话从双方的挑战用 NIST SP 800-108 计数器模式的 KDF（PRF 是 AES-CMAC，SP 800-38B）派生 S-ENC、S-MAC、S-RMAC；卡的挑战是伪随机的（序列计数器加安全域的 AID；计数器存在芯片的映像里，nfcd 重启后接着数，挑战不重复）；INITIALIZE UPDATE、EXTERNAL AUTHENTICATE 双向认证；之后每条命令带 C-MAC（MAC 链）、数据加密（C-DECRYPTION，ICV 由加密计数器得出），每个回答带 R-MAC、数据加密（R-ENCRYPTION）。安全域只接受至少 C-MAC 的级别；MAC 错一次会话就作废，后面的命令都拒绝（`6982`）。两端都在 `hal/se`：芯片这端在安全域里，主机这端是 `se.Host`（TSM 用）。S16 模式（16 字节的挑战和 MAC）**未实现**。
- **安全域和卡内容管理**（GPCS v2.3 第 11 章）：ISD 在 `A000000151000000`，nfcd 起模拟芯片时装上，密钥是**测试密钥**：GlobalPlatform 公开的默认密钥 `40 41 … 4F`，人人都知道（`se.TestISDKeys`）。在 ISD 的安全通道里：INSTALL [for install and make selectable] 从芯片里的安全域代码（`A0000001515350`）装一个 SSD（权限：安全域、Authorized Management），INSTALL [for personalization] 加 STORE DATA 把它的密钥交给它（PUT KEY 的格式，每个密钥用 ISD 的 Key-DEK 加密、带校验值）。SSD 有了自己的密钥，服务商就自己和它开通道：INSTALL [for load]、LOAD（分块）、INSTALL [for install and make selectable] 装 applet，INSTALL [for personalization] 加 STORE DATA 个人化（钱包的余额），个人化过的不能再个人化；DELETE 删 applet、装载文件，或者带「相关对象」删整个 SSD 和里面的一切。每个安全域只管跟它关联的东西，SSD 不能再装安全域，安全域不能删自己。注册表（安全域和它们的密钥、计数器，装载文件，applet 属于哪个安全域、生命周期）存在 `se.json` 里（0600），nfcd 重启后还在。
- **装载文件是替身**：真的装载文件是 Java Card 的 CAP 文件（字节码）；模拟芯片里的只写芯片里已经编进去的 applet 种类的名字（现在只有 `purse`），所以 LOAD 只能在芯片已有的 applet 里挑，装不了新代码。
- **TSM 的替身**（`hal/se/tsm`，Go 的 HTTP 服务，测试里用 `httptest` 起）：拿着 ISD 的测试密钥，每次给 SSD 现抽一套随机的测试密钥（只在 TSM 和芯片里）。协议是我们自己的 JSON：应用 POST 一个作业（`install` 或 `remove`），TSM 回给某个 AID 的一批命令，应用把回答 POST 回去，直到 TSM 说完成或者给出错误（真的 TSM 多半用 GlobalPlatform Amendment B 的「经 HTTP 远程管理」）。`install`：ISD 里装 SSD、给它密钥，SSD 里装载、安装、个人化示范钱包（`F04B4152494F5450`，¥5.00）；`remove`：ISD 删掉 SSD 和里面的一切。
- **钱包应用只转发**（`tsm.Relay`）：按 TSM 说的 AID 用 `se.channel` 开通道、用 `se.transmit` 发命令，把回答原样交回。应用看得到命令头（INSTALL 还是 LOAD），看不到数据：密钥、个人化数据、applet 的 AID 都是密文。它改掉命令里任何一个受保护的字节，芯片的 C-MAC 校验不过，拒绝这条和会话里后面的命令；改掉回答，TSM 的 R-MAC 或密码校验不过，作业失败。它能做的只有不转发。
- **谁能碰安全域**：和别的 applet 一样由芯片的访问规则（§6.1）决定，ISD、SSD 也是 AID；规则不让的应用连 ISD 的通道都开不了。现在规则由测试直接写进模拟芯片；真芯片里由发卡方经 TSM 写进 ARA-M（**未实现**）。
- 测试：`hal/se`（SCP03 的已知答案。Amendment D 自己没有测试向量，所以：AES-CMAC 对 NIST SP 800-38B 附录 D.1（和 RFC 4493 §4 相同）的子密钥和 4 个例子；KDF 对 NIST CAVP 的 SP 800-108 向量（KBKDF，CAVS 14.4，`KDFCTR_gen.rsp`，`[PRF=CMAC_AES128] [CTRLOCATION=MIDDLE_FIXED] [RLEN=8_BITS]` 的 COUNT=0 和 COUNT=10，后者两块，和 AES-256 的会话密钥一样）；整个会话对 pySim（osmocom）测试里的三段 SCP03 会话（`tests/unittests/test_globalplatform.py` 的 `SCP03_Test_AES128_11`、`_03`、`_33`，安全级别 11、03、33）：主机这端逐字节生成同样的 INITIALIZE UPDATE、EXTERNAL AUTHENTICATE 和之后的命令（C-MAC、C-DECRYPTION），解开同样的回答（R-MAC、R-ENCRYPTION）；芯片这端从序列计数器和那张 eUICC 的 ISD-R AID 算出同样的伪随机挑战，逐字节给出同样的 INITIALIZE UPDATE 回答，验证、解密同样的命令，给出同样的回答。改一个字节都失败：命令（逻辑通道号、Lc、Le 不在 C-MAC 里）、INITIALIZE UPDATE 的回答（密钥分散数据由调用方查）、带 R-MAC 的回答。安全域：没有会话、MAC 错过一次以后都拒绝，读卡器碰不到 ISD，别的密钥认证不了卡，逻辑通道 4–19 上的安全通道（类字节的安全报文位，旧代码丢了它）；没有 Authorized Management 的 SSD 不能装载，SSD 不能装安全域，芯片没有的代码装载不了，个人化过的不能再个人化，删别的安全域的东西、删 ISD、不带相关对象删有内容的装载文件和 SSD 都被拒；注册表、密钥、计数器、个人化过的钱包经芯片的映像恢复，恢复后会话照常、计数器接着数，没恢复的 applet 不留注册项）；`hal/se/tsm`（经转发装上、个人化：转发的命令和回答里没有 SSD 的密钥、个人化数据、applet 的 AID 和种类，INITIALIZE UPDATE 以外的命令都带安全报文，钱包读到 ¥5.00，`remove` 后 SSD、钱包、装载文件都没了，钱包到钱包的通道关掉；转发改掉 13 条命令里任何一条的一个字节、两个 INITIALIZE UPDATE 回答的任何一个字节、别的带数据回答的一个字节，作业都失败，改了命令时钱包不会装好并个人化；没有规则的应用碰不到 ISD）；`programs/nfcd`（钱包经 `se.*` 转发：没有规则的应用被拒，装好后钱包读到 ¥5.00；nfcd 重启后钱包、安全域、计数器都在，经新进程 `remove`）。没有自测用例（还没有转发的应用）。

## 7. 模拟读卡器和简化的交易流程

自测和 nfcd 的单元测试用 `hal/nfc` 里的三种模拟读卡器。交通和付款的命令是**我们自己的简化流程**，没有密钥、MAC，不是任何运营商或 EMV 的规范；金额是 4 字节大端的「分」。模拟控制器在场来之前已经摆好身份时，第一轮轮询就应答（控制器自己应答）；没摆时它只报轮询帧，等 nfcd 决定（观察模式）。

| 读卡器 | 轮询 | 做什么 | 认 |
|--------|------|--------|----|
| 门禁（`DoorReader`） | A，厂商帧类别 2 | 读 UID（卡带不带 ISO-DEP 都一样） | UID 在名单里：让卡休眠；否则重新轮询 |
| 闸机（`TransitGate`） | A、B，类别 1 | `00 A4 04 00` SELECT 卡的 AID → `80 5C 00 02 04` 读余额 → `80 54 01 00 08 <票价> <闸机号> 04` 扣费，卡回新余额；余额不够回 `9401` | 三步都是 `9000` |
| 收银台（`PaymentTerminal`） | A、B，类别 3 | SELECT PPSE，在回答的目录里找它支持的 AID（`4F`）→ SELECT 这个 AID → `80 70 00 00 08 <金额> <终端号> 08`，卡回 8 字节密文 | 都是 `9000` |

支付示例的交通卡把余额存在应用数据里（`transit.json`，起始 ¥20.00，闸机启动它时也读得到；留一份副本，两份都坏了余额为零，[11](11-platform-architecture.md) §17）；付款卡用应用密钥（`keystore.sign`，键名 `nfcpay`）给这笔交易签名，取签名摘要的前 8 字节作密文，记一笔「感应付款」账单。读卡模式下贴在手机上的模拟 CPU 卡（`TransitApplet`）是同一个简化流程的实体交通卡：答它自己 AID 的 SELECT 和读余额，支付示例的「读交通卡余额」就读它。

自测脚本命令（`shell/headless.go`、`shell/nfc_headless.go`）：

| 命令 | 作用 |
|------|------|
| `require-nfc` | 没有 phone-nfcd 时跳过这个用例 |
| `nfc card <uid> [encrypted\|cpu]`、`nfc card none` | 把一张实体卡贴在手机背面（读卡模式读得到），或拿走 |
| `nfc card <uid> transit <aid> <分>` | 贴一张简化流程的实体交通卡（CPU 卡，余额以分计），读卡会话里答 SELECT 和读余额 |
| `nfc reader <名字> door <uid>[,…]` / `gate <aid> <票价>` / `pay <aid> <金额>` | 定义一台模拟读卡器 |
| `nfc tap <名字> ok\|fail [<卡名>]` | 把手机靠近读卡器（Shell 照常运行，命令经应用往返），断言读卡器认或不认、看到的是哪张卡 |
| `nfc clock <时:分> [workday\|weekend\|holiday\|makeup]` | 把 Shell 的时钟往后拨到下一个这个钟点（可以要求是周一到周五、周末，或节假日日历里的节假日、调休上班日），nfcd 随下一次策略拿到 |
| `nfc holidays fixture\|none` | 测试日历（不是官方的）：明天以后的第一个周六调休上班，之后的周三放假；由一个临时的更新服务器用临时密钥签名，Shell 照常取、核对、存下，交给 nfcd；`none` 忘掉日历 |
| `nfc deactivated <应用> <卡> <原因>` | 断言 Shell 最近交给应用的 `nfc.deactivated` 是这张卡、这个原因 |
| `nfc usual <卡名> workday\|dayoff <时:分>-<时:分>` | 断言 nfcd 给卡包的这张门禁卡的常用时段里，工作日或休息日有这一段（卡包那一行比自测的屏幕宽） |
| `nfc asleep`、`nfc woken` | 等模拟的睡眠开始；断言上一次睡眠是读卡器的场叫醒的 |
| `nfc picker on\|off` | 挂断键的连按打开快速选卡（脚本开始时关着） |
| `nfc tags on\|off` | 模拟控制器像只能读卡的控制器（6T）那样，手机用着时 nfcd 一直找标签 |
| `nfc tag <uid> uri <链接>`、`nfc tag <uid> text <文字>` | 等 nfcd 拿到此刻的策略，再把一张 NFC 标签贴在手机背面：NTAG213 那样的 Type 2 标签，NDEF 里一条链接或文字（`{chat}` 换成聊天服务器的地址）；`nfc card none` 拿走 |
| `nfc tagged <n>` | 断言 nfcd 到现在告诉了 Shell n 张标签，过一会儿也没有更多 |
| `key power [次数]`、`long power`、`long end` | 按电源键（`key power 2` 是连按两下）；按住电源键、挂断键 |

## 8. 硬件层与 NCI 后端

### 8.1 控制器接口

`hal/nfc.Controller`：`Events()`（场开关、轮询帧、激活、休眠、APDU）、`Present(身份)`（UID 卡、HCE 加 AID 路由表，或者两样一起；`SE` 里的 AID 路由给安全芯片（§2、§10），每个带它适用的电源状态 `Powers`（§3），控制器后面没有安全芯片时拒绝（`ErrNoSE`）；`nil` 不应答）、`Respond(APDU)`、`Read(ctx)`（读卡模式，到时或取消就停）、`Info()`（有没有观察模式、是不是模拟的、是不是只能读卡 `ReadOnly`、用着时要不要找标签 `Tags`、后面有没有安全芯片 `SE`）；手机的状态（亮屏解锁、息屏解锁、亮屏锁着、息屏锁着，`PowerState`）经可选的 `PowerStater`（`SetPowerState`，模拟控制器和 NCI 后端有）告诉控制器，芯片的路由由控制器按它套用；读卡会话要可选的 `Exchanger`（`Exchange` 给刚读到的 CPU 卡发命令、给 Type 2 标签发原始帧，`Release` 放开它），模拟控制器和内核的后端（§8.4）有，NCI 上要轮询模式的数据连接（读卡时的 ISO-DEP 接口、按 credit 收发），**未实现**，应用在 NCI 控制器上读卡只拿到 UID。nfcd 的控制器按主板配置（`sku.json` 的 `nfc`，[24](24-sku-framework.md)）选：模拟器是 `sim`，有原始 NCI 设备的板子写 `nci:<设备>`，经内核 NFC 子系统的板子写 `netlink`（或 `netlink:nfc<n>`，§8.4），没有 NFC 的板子不写，nfcd 就直接退出（以 0 退出、不建套接字：systemd 不重启它，Shell 自己起服务时也不重启、不等它，单元测试 ✓）；这时应用的 `nfc.*` 立刻答「this phone has no NFC」，设置和卡包显示「这台手机没有 NFC」；开发机没有 `sku.json`，用 `sim`；`--controller` 可以改。

### 8.2 NCI 后端（原始 NCI 设备）

NCI 后端（`hal/nfc/nci.go`）是 NXP PN7160（NCI 2.0）、PN553（NCI 1.0）这类控制器在原始 NCI 设备上的样子：NXP 的 `nxpnfc` / `pn5xx_i2c` 驱动让每次读写就是一个 NCI 包，Android 的 NCI 栈就这样用。主线内核的 `nxp-nci` 驱动把 NCI 留在内核（net/nfc）里，经 netlink 给用户态的接口不包括主机卡模拟（只能读卡，nfcd 用 §8.4 的后端）。已经写好、对着假控制器单元测试过的部分：

| 用途 | NCI 消息 | 代码 |
|------|----------|------|
| 包格式 | 控制包（MT、PBF、GID、OID）和数据包（连接号），先读 3 字节头再读负载 | `Packet`、`ReadPacket` |
| 复位、初始化 | `CORE_RESET_CMD` / `RSP` / `NTF`、`CORE_INIT_CMD` / `RSP`（1.0 和 2.0 两种格式） | `NewNCI` |
| 场强通知 | `CORE_SET_CONFIG` 的 `RF_FIELD_INFO`，`RF_FIELD_INFO_NTF` | `NewNCI` |
| 卡的身份 | `CORE_SET_CONFIG` 的 `LA_NFCID1`（UID；空的让控制器随机生成）和 `LA_SEL_INFO`（SAK：UID 卡 `08`，ISO-DEP `20`；双界面身份是固定 UID 加 `20`） | `Present` |
| 路由表 | `RF_SET_LISTEN_MODE_ROUTING`（NCI 2.0 §6.3.2）：先 AID 条目，后 ISO-DEP 协议条目（这一节要的顺序；以前协议条目在前，2026-12-08 改了）；主机的 AID 和 ISO-DEP 到主机（路由 `00`），NCI 2.0 上在所有开机状态（电源状态 `39`：第 0 位开机，第 3–5 位子状态 1–3），1.0 上是「开机」（`01`）；芯片的 AID 到它的 NFCEE，带卡的电源状态（下一行），不设限定符（「拦下」`40` 不设，见 §3）；放不下时分几条（More）。例：`00 03`、`02 08 C0 11 F04651545241`、`02 07 00 39 F001020304`、`01 03 00 39 04`（芯片里的卡只在亮屏时，`11`） | `ListenRouting`、`routes` |
| 电源状态 | NCI 2.0 的 `CORE_SET_POWER_SUB_STATE_CMD`（`20 09 01` 加 `00` 亮屏解锁、`01` 息屏解锁、`02` 亮屏锁着、`03` 息屏锁着），有芯片时屏幕、锁的状态一变就发；1.0 没有子状态，改为按当时的状态重写路由表（芯片的条目只留这时适用的，都写「开机」） | `SetPowerState` |
| 安全芯片（NFCEE） | `NFCEE_DISCOVER_CMD` / `RSP` / `NTF`（NCI 2.0 §10.2；2.0 的命令没有参数，1.0 带一个字节「开始发现」）、`NFCEE_MODE_SET_CMD` / `RSP`（§10.3；2.0 还要等 `NFCEE_MODE_SET_NTF` 说成功）：控制器列出的 NFCEE 里，取第一个说 APDU 协议（`00`）、没被拿掉的当安全芯片，没启用的先启用；没有、或者控制器不认这条命令，就当没有芯片（不算错）。设置里的控制器名写上它（「secure element NFCEE C0」） | `discoverEE`、`enableEE` |
| 芯片答过的刷卡 | `RF_NFCEE_ACTION_NTF`，触发是「SELECT 了一个 AID」（`00`）时报 `EventOffHost` 和这个 AID | `notification` |
| 监听、读卡 | `RF_DISCOVER`（监听 A、B 或轮询 A、B）、`RF_INTF_ACTIVATED_NTF`（读卡时从里面取 UID、SAK、ATQA）、`RF_DEACTIVATE` | `Present`、`Read` |
| APDU | 静态 RF 连接（0）上的数据包，PBF 分段、按 credit 发送（`CORE_CONN_CREDITS_NTF`） | `DataPackets`、`Respond` |
| 唤醒源 | 设备节点的 `/sys/dev/char/<主>:<次>/device/power/wakeup`（没有时用节点自己的 `power/wakeup`）写 `enabled`，中断叫醒挂起的手机 | `WakeSource`（假的 sysfs 上单元测试 ✓） |

NCI 2.0 的规范只给 NFC 论坛的会员，原文没有读到：上面的节号照微软 NFC 类扩展驱动（`NFC-Class-Extension-Driver`）注释里引的，位和取值照 AOSP libnfc-nci 的 `nci_defs.h`、`nfa_api.h`（2026-12-08 查）。安全芯片的部分对着假控制器测过（`hal/nfc` 的 `TestNCIDiscoversTheSE`：列出一个 HCI 网络的 NFCEE 和一个没启用的 eSE，只启用 eSE；`TestNCISERouting`：2.0 和 1.0 的路由表逐字节、电源子状态；`TestNCIOffHostAction`；`TestNCIRefusesSERoutes`：没有 NFCEE 时拒绝、不发电源子状态）。

### 8.3 卡模拟要硬件做到的

**硬件要做到的**（息屏、锁屏、挂起时也能刷，都**未上真机**）：
- **控制器的场中断是唤醒源**：读卡器的场（`RF_FIELD_INFO_NTF`）和给主机的命令都要叫醒挂起的手机；nfcd 用 `WakeSource` 打开，驱动要提供 `power/wakeup`（`device_init_wakeup`，或设备树里的 `wakeup-source`）；挂起时控制器照样供电、监听。
- **控制器自己模拟 UID 卡**：按 `LA_NFCID1` 的固定 UID 完成防冲突、选卡、休眠，不等主处理器（场的通知照样叫醒主处理器，nfcd 记下刷卡、判断成没成功）。NXP 的控制器上模拟固定 UID 要厂商设置（**未验证**）。
- **双界面身份**：固定 UID 加 ISO-DEP（SAK `20`）一起应答，门禁读卡器读 UID、闸机走 ISO-DEP。真门禁读卡器认不认带 ISO-DEP 位的 SAK（有的只认 `08` 的 MIFARE 卡）**未验证**；不认的话，息屏时要在 UID 卡和 ISO-DEP 之间选一个（门禁卡多的用户选 UID）。
- **电源子状态**：控制器后面有安全芯片时，nfcd 在屏幕、锁的状态变化时告诉控制器（NCI 2.0 的 `CORE_SET_POWER_SUB_STATE`），芯片的路由由控制器按它套用（§3）；主机的路由在所有开机状态都适用，主机上的卡照旧由 nfcd 自己按 §3 执行，息屏时换成摆好的身份（§4）。没有芯片时不发，控制器一直处在「开机」状态。真控制器在子状态里是不是照样监听、照样叫醒主机（可能要厂商设置）**未验证**。挂起时的耗电、叫醒到 nfcd 答命令要多久都没量过。
- **安全芯片要列成 NFCEE**：控制器要把 eSE 列成说 APDU 协议的 NFCEE。NXP 的 eSE 可能挂在控制器的 HCI 网络后面、要先按厂商的做法启用；控制器给它的 NFCEE ID 是多少（测试里是 `C0`）**未验证**。主机给芯片的 APDU 通道（给应用的 `se.*`、给发卡方装 applet）没有做：NCI 的 APDU 接口（逻辑连接）或厂商的 SPI 驱动都要真芯片。

**未实现**（都要真机）：在真控制器上跑；NXP 的厂商初始化（固件下载、专有命令）；观察模式的厂商扩展（Android 用的专有 NCI 消息）；UID 卡模拟在 NXP 上要的厂商设置；设备节点和权限（单元文件里加 `DeviceAllow`）。板子在 SKU 里写明 NFC 控制器 ✓（`nfc = "sim"`、`"nci:/dev/<节点>"` 或 `"netlink"`，不写就是没有，nfcd 照此打开控制器或者直接退出）和有没有单独的电源键 ✓（`power_key`，有的话挂断键不再兼作电源键，[24](24-sku-framework.md)）。

**测试机**：红米 Note 4X 没有 NFC 芯片，只能用模拟控制器。一加 6T 的控制器是 PN553（设备树里的 `"nxp,pn553"`），主线内核上用 `nxp-nci`，没有原始 NCI 设备（§8.4），所以 6T 上只能读卡；这一节的 NCI 后端和卡模拟要一台有原始 NCI 设备的机器（或者给 6T 编 NXP 自己的 `nxpnfc` 驱动，没有做）。

### 8.4 内核的 NFC 子系统（一加 6T，只读卡）

一加 6T 的 NFC 控制器是 NXP 的 PN553（在 NQ330 里），接在 I2C 3 上。`linux-sdm845` 编的 sdm845-mainline 标签（`sdm845-7.1-rc1-r0`）的设备树里已经有它：`nfc@28`，`compatible = "nxp,pn553", "nxp,nxp-nci-i2c"`，中断 TLMM 63、使能 GPIO 12、固件 GPIO 62。2023 年第一次提交这个设备树节点时作者说能认出卡的类型、读不全内容，撤回了；2026-04 它进了主线（[24](24-sku-framework.md) §6.1）。Nura（postmarketOS）的内核配置把 NFC 子系统、NCI 核心和 `nxp-nci`（含 I2C）编成模块，它的 fajita 设备包没有为 NFC 加别的（没有内核命令行、服务、固件）。kario-bsp 的 `phone-fajita.cfg` 把这四个选项固定下来（kario-bsp 的 `tests/nfc-test.py` 查它们，也查 6T 上 nfcd 的共用单元加上 `phone-sku` 的 drop-in 以后不在私有网络命名空间里、有 `AF_NETLINK` 和 `AF_NFC`、开不了 IP 套接字），模块随 `kernel-modules` 装进镜像，按设备树的 compatible 自动加载。不下载固件：控制器用 Android 留在里面的固件，不需要闭源文件。

主线的 `nxp-nci` 把 NCI 留在内核里，用户态拿到的是 netlink 的通用族 `nfc`（设备、开关、轮询、目标，事件组 `events`）和 `AF_NFC` 套接字（`NFC_SOCKPROTO_RAW`，和读到的标签交换原始帧），没有原始 NCI 设备，netlink 里也没有主机卡模拟。所以 6T 上 nfcd 用第二个后端 `hal/nfc.Kernel`（`--controller netlink[:nfc<n>]`，主板配置 `nfc = "netlink"`），只读卡：

- **打开**：等设备出现（模块比 nfcd 晚加载时至多等 30 秒，每 0.5 秒看一次，还没有就退出、由 systemd 重启），没上电就 `DEV_UP`（已经上电的 `EALREADY` 不算错）；驱动名从 sysfs 读，设置 › 更多连接 › NFC 写出来。
- **读**：`START_POLL`（A、B、F 和 ISO 15693 的标签协议，不含 NFC-DEP；正在轮询报 `EBUSY` 时先 `STOP_POLL`），等 `TARGETS_FOUND` 事件，`GET_TARGET` 取 SENS_RES（ATQA）、SEL_RES（SAK）、NFCID1（UID；B 型卡用 SENSB_RES 里的 PUPI），有 ISO 14443-4 就按它连（ISO-DEP，发 APDU），否则按 MIFARE（Type 2 的命令）连 `AF_NFC` 原始套接字；内核在收到的帧前加 1 字节状态，0 才算，错了套接字就关掉，nfcd 当作卡拿开了（`ErrLost`）。
- **放开**：关掉套接字再 `DEACTIVATE_TARGET`（只关套接字时目标还算激活着，下一次轮询会 `EBUSY`）；`TARGET_LOST` 事件说正在用的标签拿开了；`DEVICE_REMOVED` 时 nfcd 退出、由 systemd 重启。
- **身份**：`Info()` 是 `ReadOnly`（`Present` 一个身份、`Respond` 都报错，`Present(nil)` 照常）和 `Tags`。`nfc.state` 里有 `read_only`，设置 › 更多连接 › NFC 写「贴上 NFC 标签就显示里面的链接和文字；这台手机不能在读卡器上刷」，卡包写「这台手机的 NFC 只能读卡：读卡器看不到这些卡」（卡照样能加、能排）。
- **权限和沙箱**：改设备状态的命令要 `CAP_NET_ADMIN`（nfcd 以 root 运行）。nfcd 要解析贴到手机上的任何标签（不可信的输入），所以共用的 `phone-nfcd.service` 给它空的网络命名空间（`PrivateNetwork=yes`）、只许 `AF_UNIX` 套接字，模拟的和原始 NCI 设备的板子就这样跑。NFC 子系统只在最初的网络命名空间里，所以只有板子写 `nfc = "netlink"` 的 SKU（现在只有 6T）另有 `phone-sku` 装的 drop-in `phone-nfcd.service.d/netlink.conf`（`tools/sku.py gen` 写，[24](24-sku-framework.md) §3）：`PrivateNetwork=no`，地址族换成 `AF_UNIX AF_NETLINK AF_NFC`（照样开不了 IP 套接字；6T 上 nfcd 经 netlink 找到了控制器（报告 011 的开机日志），可见 drop-in 生效了；`AF_NFC` 和开不了 IP 套接字**未上真机**，[39](39-oneplus-6t.md) §14.34 第 3 步查它）。

**NDEF**（`hal/nfc/ndef.go`、`tag.go`）：从 Type 2 标签（NTAG、MIFARE Ultralight：第 3 页的能力容器，从第 4 页起找 `03` TLV，`READ` 一次 16 字节）和 Type 4 标签（ISO-DEP：SELECT NDEF 应用 `D2760000850101`、能力容器文件 `E103`、NDEF 文件，按 MLe 分段读）读出 NDEF 消息，至多 8 KiB；解析记录（短记录、分块、ID 都认，格式不对整条消息不要），认 URI（前缀表）、文本（UTF-8、UTF-16）、智能海报（链接和标题）、MIME。别的标签（MIFARE Classic 等）当作没有 NDEF。读卡模式（卡包的、应用的 `nfc.read`）读到的标签也带 NDEF（§6）。

**用着时找标签**（`programs/nfcd/tags.go`）：控制器有 `Tags`（6T；模拟控制器用自测的 `nfc tags on`）、NFC 开着、亮屏、没锁、没有读卡会话时，nfcd 一直找标签：每次至多 1.5 秒，读到后放开，0.3 秒后再找；同一张标签一直贴着只告诉 Shell 一次（随机 UID 的卡，CPU 卡常见，都算同一张），找不到标签以后再贴算新的。读卡会话（卡包的、应用的）开始前停下、等它停完，会话结束后再找。Shell 收到 `tag` 事件后（锁着、息屏时不弹）弹出「NFC 标签」：标签里的链接和文字，至多 8 行；有 http(s) 链接时 OK（Enter）用浏览器打开（`open:<链接>`），返回键（Esc）关掉；没有浏览器、或者浏览器在家长模式下藏着时提示「没有能打开这个链接的应用」。没有像 Android 那样按标签的内容（MIME、外部类型）分给应用。

**未上真机、未验证**（在 6T 上的步骤见 [39](39-oneplus-6t.md) §14.34）：
- 报告 011 的整机镜像在 6T 上开机时（开机日志，没有贴过标签）：nfcd 打开了「kernel NFC device nfc0 (nxp-nci_i2c)」，驱动探测成功；可是用着时找标签的第一次轮询回 `errno 512`（内核的 `ERESTARTSYS`），之后每 2 秒一次都是 `device or resource busy`（`EBUSY`；先 `STOP_POLL` 再开也一样），一直这样，所以这一版在 6T 上读不到标签（代码的问题，还没修）。
- PN553 在主线 `nxp-nci` 下能不能读到标签、读不读得全：`nxp-nci` 不做 NXP 的专有初始化（射频、时钟的配置），靠的是 Android 留在控制器里的设置；2023 年的作者读不全卡的内容，进主线的节点是否解决了这一点**未验证**。读到 UID、读不出 NDEF 时，Shell 的日志写着 `nfc tag <UID>: 0 records`，nfcd 的日志写出 Type 2 的哪一页 `READ`、Type 4 的哪条命令出了错（标签上没有 NDEF 不算错，不写）。
- 参考时钟：高通 Android 内核的设备树给 NQ 控制器一个 PMIC 的时钟（`ln_bb_clk3`），由它的驱动打开；主线的节点没写时钟。6T 上是不是这样**未验证**；控制器初始化了却一直找不到标签时，先查这个。
- 模块加载和探测要多久（nfcd 等 30 秒）。
- MIFARE Classic：NCI 把它报成 NXP 的专有协议，`nxp-nci` 没有把它换成内核认的协议，内核可能不收这个目标，Classic 卡（多数门禁卡）在 6T 上可能读不到 UID（**未验证**；卡包的「添加门禁卡」受影响）。
- 放开以后（`DEACTIVATE_TARGET`）同一张标签下一次轮询还能不能找到；Type 2 标签的锁定区、保留区没有跳过（NTAG 上 NDEF 在前面，不受影响）。

## 9. 验证

- 单元测试：`hal/nfc`（NCI 包格式、初始化 1.0 / 2.0、HCE 的路由表（AID 条目在协议条目前）和分段收发、按 credit 发送、读卡模式、UID 卡身份、双界面身份、安全芯片的 NFCEE 发现和启用、带电源状态的路由表和电源子状态（§8.2）；模拟控制器按电源状态套用芯片的路由；模拟读卡器对门禁卡、交通卡、付款卡、不应答的手机，场来之前摆好的身份第一轮就应答，双界面身份既开门又过闸机；唤醒源在假的 sysfs 上）；`programs/nfcd`（读卡模式添加门禁卡：加密卡、CPU 卡、没有卡、重复的卡；改名、删除；按使用时间选门禁卡：没有记录按顺序、换卡、40 分钟后还认那次刷卡、三个半小时后不认、顺序改了以后 20:00 先按顺序、第二天时间分数胜过顺序、重启后还记得、周末和工作日分开、60 天前的不再算；分数随钟点平滑下降、150 分钟外为 0、跨午夜、两周减半；常用时段的合并、取半点、跨午夜；读卡器提示只在时间分数一样时用、只在亮屏（观察模式）时有；每张卡息屏能不能用：默认、关掉门禁卡、付款卡不能开、关掉快捷交通卡；门禁卡息屏锁着能刷、场的开关事件；没有观察模式时按时段摆卡；快捷交通卡息屏可用、不是快捷卡时提示亮屏；锁着时付款提示解锁、在收银台前解锁后当场付款；两个付款应用时默认的和前台的；卡的顺序、关掉 NFC；应用不回答时超时；两个应用声明同一 AID 时换卡；取消卡包的读卡后马上能再读；应用的读卡会话：读余额、别的应用碰不到、关掉以后不能再发、只认 UID 的卡没有会话、等卡时关掉当场停、卡拿开、30 秒到了，读卡时卡包读不了；读卡器离开：闸机、收银台各一次 `link_loss`，先后选两张卡时前一张 `deselected`，门禁卡不通知应用；节假日日历：没有日历时按周一到周五，节假日是休息日，调休的周六是工作日，按刷卡时区的日期，周三放假时按顺序、调休的周六按工作日的刷卡、节假日的刷卡算进休息日的常用时段）；`hal/nfc`（读卡取消就停，CPU 卡的会话：选 AID、读余额、拿开或换了卡就断；NDEF：链接、文字（UTF-8、UTF-16）、智能海报、MIME、分块、空消息，格式不对的消息不要，模糊测试；Type 2 标签的 TLV、长度、超出标签的消息，Type 4 标签的 SELECT、能力容器、分段读，读到一半不应答的标签不当成没有 NDEF、错误里写着停在哪条命令；内核的后端对着假的内核：读 Type 2 标签和 ISO-DEP 卡、取消、标签拿开、只读、等设备出现，netlink 的族和事件组、命令和回答、`AF_NFC` 的帧和状态字节）；`programs/nfcd`（用着时找标签：同一张只告诉一次、拿开再贴、换了标签、随机 UID；锁着、息屏、NFC 关着时不找，读卡会话里不找、会话拿到 NDEF、会话后再找；`read_only`；NDEF 记录的转换和截断）；`shell`（标签弹层的行、控制字符；弹层打开链接、没有浏览器时提示、锁着和息屏时不弹）；`apps/settings`、`apps/cards`（只读卡的手机的说明）；`tools/sku.py`（`nfc` 的取值，6T 是 `netlink`；只有 `netlink` 的板子有 nfcd 的 drop-in，和共用的单元合起来是没有私有网络命名空间、`AF_UNIX AF_NETLINK AF_NFC`，别的板子照共用单元的 `PrivateNetwork=yes`、只有 `AF_UNIX`）；`scripts/yocto-check.py`（共用单元的放宽、给所有 SKU 都取 drop-in 的配方都报错）；`ota`（日历的格式检查，签名带文件名，挪不到 `latest.json` 上）；`shell`（电源键按一下息屏、亮屏，连按两下快速选卡、标出自动的那张、选卡后关掉，按住电源菜单、开发机上不关机；挂断键在待机界面连按两下打开快速选卡、狂按不打开、关掉时不打开、按住电源菜单）；`paint`（电源键松开时发、按住发长按；不自动重复时渲染器计时，满 600 ms 键还按着就发长按，松开不再发；自动重复时只发一次；短按松开时发）；`apps/cards`（常用时段的写法、休息日、息屏能不能用的写法、卡的标记和选项）；`ui`（清单检查）；`appstore`（商店后台拒绝不合格的 `nfc`）；`examples/pay-sample`（交通卡扣费、付款目录）。
- 开发机自测 10 个用例 ✓：
  1. 打开卡包；读卡模式复制两张门禁卡，起名「家」「公司」；加密的卡、已经在卡包里的卡复制不了；设置 › 更多连接 › NFC 只有开关和「卡包」一行，OK 打开卡包；
  2. 锁着、息屏、手机挂起（模拟睡眠）时不按任何键，只认「公司」的门在工作日 9:00 先拿到排第一的「家」，读卡器的场叫醒了手机（Shell 日志 `sleep: woke after 0s (simulated NFC field)`），换成「公司」第二次刷开；9:40 和下一个工作日 9:00 第一次就出示「公司」；在卡包里把「公司」上移到第一；20:00 家门先按顺序拿到「公司」，换成「家」刷开；再下一个工作日 9:00 先出示「公司」，20:00 先出示「家」；每次刷卡后屏幕都还关着；卡包里写着「门禁卡 · 工作日 8:00–10:30」「门禁卡 · 工作日 19:00–21:00」；
  3. 锁屏上连按两下电源键（`key power 2`）打开快速选卡，9:00 标着「公司 · 门禁卡 · 自动」，选「家」出示，家门第一次就开；出示结束后公司大门照旧先出示「公司」；打开挂断键的连按后，锁屏上连按两下挂断键也打开快速选卡；解锁、打开计算器后连按两下挂断键只回到待机，不打开它；
  4. 卡包里把支付示例交通卡设成快捷交通卡，它那一行写着「支付示例 · 息屏可刷」；支付示例冻结、手机锁着、息屏时过闸机扣 ¥2.00，屏幕不亮，支付示例里余额 ¥18.00；
  5. 卡包里选支付示例为默认付款应用；锁着、息屏时收银台刷不了，屏幕亮起提示「解锁手机后才能用「支付示例付款」」；解锁后收银台付款成功（支付示例不在运行，由系统在后台启动），支付示例里有一笔「感应付款」；
  6. 卡包里进「添加门禁卡」后马上按返回，读卡当场停止；接着再进，贴上「家」那张卡马上就读到（提示名字是「家」）；
  7. 支付示例的交通卡页「读交通卡余额」：先问一次「读取 NFC 卡」的权限，系统的读卡界面写着「为「支付示例」读卡」；贴上余额 ¥12.34 的 CPU 卡，支付示例经会话读出「卡上余额 ¥12.34」，界面自己关掉；只认 UID 的卡没有会话（「不是支付示例能读的交通卡」）；等卡时按返回，支付示例得到「已停止读卡」；过闸机以后支付示例收到 `nfc.deactivated`（`transit`、`link_loss`）；
  8. 测试日历（更新服务器签名、Shell 取到）：锁着、息屏时，调休上班的周六 20:00 家门第一次就出示「家」；放假的周三 20:00 按顺序先出示「公司」，换成「家」刷开；「家」的常用时段里有了休息日的 19:00–21:00；
  9. 模拟控制器像只能读卡的 6T 那样一直找标签（`nfc tags on`）：用着时贴上带链接 `https://kario.example/demo` 的 NTAG213，弹出「NFC 标签」和这个链接，OK 用浏览器打开，弹层关掉；贴上写着「会议室 3 · 下午两点」的标签弹出这段文字，返回键关掉；一直贴着的标签只告诉一次（`nfc tagged`）；锁着时贴上又拿开的标签当时不找、解锁后也不弹；
  10. 开发者商店签名装上「芯片交通卡示例」（`examples/setransit`），代替发卡方往模拟的芯片里放一个 ¥5.00 的钱包和只认它的开发者密钥的规则（`nfc se`）：应用经 `se.*` 读出「余额 ¥5.00」，充值后「余额 ¥15.00」，芯片里的钱包也是 ¥15.00；结束应用，打开这张卡的「息屏可刷」，锁上、息屏，闸机扣 ¥2.00 由芯片自己应答，应用一直没有启动，屏幕不亮；解锁打开应用读出「余额 ¥13.00」；卸载应用、收回钱包。
- Shell 日志确认了路径：`sleep: simulated until 09:16:04` 之后 `sleep: woke after 0s (simulated NFC field)`，读卡器的场结束模拟的睡眠，「家」由场来之前摆好的身份应答（`nfc: door:1 "家" ok=false next="公司" reason="refused"`）。
- 像素渲染器（phone-paint，`bar-t9`）下前 5 个用例 ✓，§5 的截图就是那次的；后 4 个只在文本界面下跑过。文本界面下整套自测 133 个用例 ✓（含锁屏、挂起的用例；同一次的兼容测试 PASS，85 个能力都调用过，`nfc.read`、`nfc.transceive` 在内）。
- **未上真机**：控制器自己应答 UID 卡、它的中断叫醒手机、挂起时的耗电、真读卡器上「刷成功」的判断和双界面身份都没在真机上验证过；电源键按住满 600 ms 时，自动重复的键由重复当场报长按，不自动重复的电源键（多数是 gpio-keys）由渲染器自己计时（`poll` 等到 600 ms）当场报，单元测试 ✓，真机的电源键上**未验证**；挂断键的按住由渲染器按自动重复报出（满 600 ms 报一次，按下照常当场发），真机键盘上**未验证**。

## 10. 未实现

| 内容 | 为什么 | 打算 |
|------|--------|------|
| 真控制器（NCI 上真机） | 要有原始 NCI 设备的机器；一加 6T 在主线上没有（§8.4） | 一台有原始 NCI 设备的机器，或者给 6T 编 NXP 的 `nxpnfc` 驱动；§8 列的厂商初始化、观察模式扩展、唤醒源、固定 UID |
| 6T 上读标签（内核的 NFC 子系统） | 写好了、对着假的内核测过；6T 上找标签的轮询一直出错（§8.4），没有贴过标签 | 先修轮询的错误，再按 [39](39-oneplus-6t.md) §14.34 在 6T 上跑；§8.4 列的未验证的地方 |
| 按标签内容分给应用、写标签 | 先只做系统弹出链接和文字 | Android 的 `ACTION_NDEF_DISCOVERED` 那样按 MIME、外部类型分给声明了的应用；写 NDEF |
| 加密门禁卡（MIFARE Classic 扇区） | 要控制器能模拟扇区，还要卡的密钥 | 依赖硬件，和物业 / 发卡方合作 |
| 真手机上的安全芯片（`OffHostApduService`：eSE、SIM）**未实现** | 要有 eSE 或支持 NFC 的 SIM 卡（SWP）；模拟的芯片、nfcd 的路由、应用的 `se.*` 都有了（§6.1，2026-12-08），按 NCI 2.0 电源状态的路由也有了（§3；NCI 后端发现、启用 NFCEE，把带电源状态的路由写给它，§8.2，2026-12-08，只对着假控制器测过，**未上真机**）；nfcd 到真芯片没有 APDU 通道，真机上 `se.readers` 是空列表、发卡方装不进 applet；手头的测试机都试不了（6T 只能读卡，§8.4；有没有 eSE **未验证**），所以 [39](39-oneplus-6t.md) 里没有这一步 | 一台有原始 NCI 设备和 eSE 的机器；nfcd 经 NCI 的 APDU 接口（或厂商的 SPI 驱动）和芯片说话；SIM 当安全芯片在 6T 上试（`SIM1`、ARA-M 的规则、ModemManager 后端经板子的程序到卡都有了，§6.2、§6.2.1，**未上真机**；还没有用 `SIM1` 的应用）；真芯片的发行方 TSM 和它的 ISD 密钥（谁持有、怎么给运营机构开 SSD，见 kario-internal 的 `strategy/72-feiqian-payments.md` §8.5）、芯片的认证；飞钱的交通卡放进芯片（feiqian 仓库）；真的交通联合卡、银行卡多半要这样 |
| 往芯片里装 applet 的其余部分 | SCP03（S8）、ISD 和一个 SSD、INSTALL / LOAD / DELETE / STORE DATA、TSM 的替身和只转发的钱包都有了（§6.3，2026-12-08），只在模拟芯片里、用测试密钥 | TSM 经 ARA-M 写访问规则（SEAC 的 STORE DATA）；GET STATUS、PUT KEY（换 SSD 的密钥）；S16 模式；DAP、令牌、回执、委托管理；真的 CAP 文件（模拟芯片只认编进去的 applet）；一个转发的示例应用和自测用例 |
| NCI 上给应用的读卡会话 | 要轮询模式下的数据连接（读卡时的 ISO-DEP 接口、按 credit 收发），没有真控制器对着写 | 和 NCI 上真机一起做；现在 NCI 上应用读卡只拿到 UID |
| 真的节假日日历 | 日期由各地政府定（中国是国务院办公厅每年的通知），平台不编造；格式、签名、下发、按日历分日子都有了 | 主人对着通知核对后放到更新服务器（`holidays.json`），每年发新通知时更新 |
| 前台优先（付款以外）、AID 冲突时弹框选 | 先按顺序和换卡解决 | 看使用情况 |
| 真读卡器的厂商帧（ECP 一类） | 格式不公开 | 有真读卡器时抓帧 |
| 闸机的时间 | 真闸机要的时间比模拟的短；冷启动可能来不及 | 快捷交通卡的应用息屏时预先解冻，或者放进安全芯片 |
| 运营商、银行的真实流程（交通联合、PBOC、EMV） | 原型只用简化流程 | 由发卡方的应用实现，平台提供 APDU 通道 |
