# USB-C：充电、键盘鼠标、连接电脑

> 状态：**原型 ✓（QEMU）**。键盘鼠标插拔、连接电脑（信任 → 密码 → 拷文件 → 拔线停止）在模拟器上端到端通过（dummy_hcd 让一台虚拟机同时是手机和电脑）；文件共享搬进单独的沙箱进程（§3.2）以后在模拟器上也通过了（2026-11-14）；PD 快充的识别有单元测试，**未上真机**（一加 6T 的充电驱动的 `usb_type` 只有 SDP、DCP、CDP，报告 007、008、009、011 里没有 PD；要等带 PD 的骁龙板子，R16）。文件传输（MTP，§3.3）有单元测试，开发机自测 ✓，模拟器 ✓（经 dummy_hcd，自己的发起端和 libmtp 的工具都试过），真的 Windows、macOS、Linux 电脑**未上真机**。开发者通道对着系统的工具（§4、§4.1：推拉文件、截屏、按键打字、系统日志、端口转发、重启、旁加载系统更新、问题报告）开发机上单元测试和自测通过，经真的 SSH 的模拟器用例（推拉文件、按键、系统日志、端口转发）QEMU ✓（2026-11-27 夜间链 r86），**未上真机**；非 root 的开发者账户（§4.2）单元测试 ✓，QEMU ✓（2026-12-13，开发镜像和 `product.yml` 编的模拟器镜像），**未上真机**；解锁的设备上给 root **未实现**。手机上的硬件层见 [11](11-platform-architecture.md) §「那 hal/ 是什么」。

## 0. 结论

- 一个 USB-C 口做三件事：充电（PD 协商由 Type-C 口控制器的内核驱动做，我们只读结果）、接键盘鼠标（手机是 USB 主机）、连电脑（手机是 USB 设备，经 USB 网卡给电脑共享文件）。
- 连电脑学 iPhone：电脑插上只能充电，**用户在手机上点「信任」以后**电脑才拿得到东西；每次连接一个密码，拔线就结束，信任不保存。
- 不装驱动：手机对电脑是一块 CDC-NCM 网卡，macOS、Linux、Windows 11 都自带驱动；电脑上用浏览器或「连接网络驱动器」（WebDAV）打开，不需要我们的电脑端软件。也可以在设置 › 更多连接 › USB 改成文件传输（MTP，§3.3），电脑的文件管理器把手机认成一台设备。

## 1. 充电：USB PD

| 部分 | 做法 |
|------|------|
| 协商 | Type-C 口控制器（骁龙 662 上是 PMIC 的 Type-C 模块）的内核驱动和充电器协商电压电流（PD、PPS），手机软件不参与 |
| 读结果 | `hal/power` 读电源类（`/sys/class/power_supply`）：USB 供电的 `usb_type` 里带方括号的就是当前类型，`[PD]`、`[PD_PPS]` 是 PD 快充，`[DCP]` 等是专用充电器；老驱动直接报类型 `USB_PD` |
| 提示 | 插上电源时屏幕亮起，提示「正在快速充电」或「正在充电」（[28](28-battery.md)）；状态栏照旧是 ⚡ 加电量 |
| 手机吸多少电 | 接电脑时手机作为 USB 设备向电脑要 500 mA（USB 2 的上限，`hal/usbgadget` 的 `MaxPower`）；充电器给的电流由口控制器另外协商，和这个无关 |

真机上要确认的（**未实现**）：主线内核里骁龙 662（PMI632）的 Type-C / PD 驱动支持到哪一步，充电曲线、温度保护由充电驱动做。

## 2. 键盘和鼠标：USB HID

- 内核的 USB HID 驱动把键盘鼠标变成 evdev 设备（内核配置 `phone-usb.cfg`）。键盘和机身键盘一样走渲染器 → Shell 的按键路线（[11](11-platform-architecture.md)），全键盘的字母直接打字。
- **开机后插上的也认**：渲染器降权后打不开 `/dev/input`，由降权前分出的输入助手打开新设备、把描述符交给它（[23](23-renderer-protocol.md) §5）。接上、拔掉时渲染器发 `input` 消息，Shell 记日志。
- **鼠标**：这是按键优先的系统，鼠标首先当按键用：滚轮上下移动焦点（横向滚轮左右），右键返回，中键选项。鼠标一动就出现指针，指着某一项点一下，焦点移过去并选中它（同 OK）；点在软键栏上是对应的软键；打字时指针隐去，没指针时左键就是 OK。渲染器把指针位置换成节点（`tap`，[23](23-renderer-protocol.md) §3），Shell 只认它自己发出的那一帧里的节点。

### 2.1 手机当主机：角色、放行、供电、锁着时

> 状态：开发机上单元测试 ✓（`hal/usbhost`、`shell`、`tools/sku_test.py`、phone-paint）；模拟器用例「USB 键盘、鼠标插到手机上」写好了，**还没跑过**（QEMU 上**未验证**）；**未上真机**：一加 6T 的内核还不能当主机（[39](39-oneplus-6t.md)），它的板子文件 `sku/boards/oneplus-fajita.toml` 也没有 `[usb]`，扩展坞的数据角色交换（DR_Swap）没有对着真的口控制器试过。U 盘放行以后的挂载**未实现**。

- **板子说能不能当主机**：SKU 的 `[usb]`（[24](24-sku-framework.md)）：`host`、`vbus_ma`（当主机时口上 VBUS 最多给多少毫安，默认 500）、`controller`（只管这个控制器下的总线；板子里面接在别的控制器上的东西，比如翻盖机的指纹，不用用户放行）。没有 `host = true` 的板子 Shell 不碰主机这一侧（`shell/usbhost.go`）。
- **先拦下、看过再放行**（像 USBGuard，用内核的 USB 授权）：Shell 启动时把这些总线根集线器的 `authorized_default` 写成 0，新插上的设备内核只枚举、不绑驱动，只吃一个单位负载（100 mA）。dummy_hcd 的总线（模拟器上扮演电脑的那一侧，§3）不拦。Shell 随家务每秒读 `/sys/bus/usb/devices`，从没放行的设备也读得到的 `descriptors` 里解析设备描述符和所有配置的接口（取所有配置的并集：设备换个配置就能变成别的东西，`hal/usbhost`），一个一个决定：
  - 键盘、鼠标、别的 HID、集线器：电流在预算内就写 `authorized` 放行，内核绑上 usbhid，渲染器的输入助手打开它（上面）。
  - 存储（接口类 0x08）：先不放。手机解锁着时问「允许 USB 存储设备「…」吗？」（信任对话框，和信任电脑一样拒绝注入的按键）；锁着时提示「解锁手机后才能用这个 USB 存储设备」，解锁后再问。允许以后放行，提示手机暂时还打不开 USB 存储；不允许就一直不放，拔了重插再问。
  - 自称又是存储又是键盘的复合设备（BadUSB 常见的样子）：当存储问，问题里另说它还自称键盘或鼠标、允许后能在手机上打字点按；放行之前它的键盘接口也不工作。
  - 拔掉的忘掉；正弹着它的问题收起。
- **VBUS 预算**：放行的设备按描述符的 bMaxPower 加起来（USB 2 一单位 2 mA，USB 3 一单位 8 mA），接在自供电集线器后面的不算（集线器配置描述符里自供电那一位，所有配置都自供电才算）；超出 `vbus_ma` 的不放行，提示「「…」要 N mA，手机只给 M mA。请把它插到带电源的集线器上。」，别的拔掉、腾出电流后再试。口对面在给手机供电（手机的电源角色是 sink，比如带电源的扩展坞）时 VBUS 不是手机给的，不算预算。
- **集线器**：放行它，接在它后面的设备照上面一个一个决定；总线供电的集线器后面的设备算进手机的预算。
- **角色**：主机还是设备由口控制器决定（Type-C 类 `/sys/class/typec`、`usb_role` 类），插的是设备（键盘、U 盘、OTG 线）口就当主机、给 VBUS，插的是电脑就当设备（§3）；Shell 读出来记日志（`usb-c: host (source)`），平时不去改。例外是带电源的扩展坞、集线器：它们给手机供电，口按电源角色先当设备；对面支持 PD、口能换数据角色、3 秒内没有主机复位总线（设备控制器的状态不是 default、addressed、configured、suspended）时，Shell 往口的 `data_role` 写一次 `host`（DR_Swap），一次插上只试一次，对面不答应就算了。电脑插上会复位总线，不会被换掉。
- **锁着时插上的键盘只能输 PIN 码**（像安卓）：渲染器给每个输入设备编号，`input` 消息带编号和总线，每个按键带上设备号（[23](23-renderer-protocol.md) §3，`paint/src/kms.rs`）。手机锁着时出现的 USB、蓝牙输入设备（包括渲染器启动时已经插着的：重启不能拿来绕过）被记下（`shell/inputlock.go`）：PIN 码键盘上它只能按数字、退格、Enter、Esc，没弹 PIN 码键盘时只能按数字、Enter（有 PIN 码）或解锁的 Tab、`*`（键盘锁）；拨号键（紧急呼叫）、`#`（错多了以后清除手机）、电源键、锁屏上的快捷键都不行。丢掉的键日志里只记键名，不记打的字；第一次丢时提示一次，说被拦的是什么：「这个键盘是在手机锁着时插上的：解锁之前它只能输入 PIN 码」，鼠标是「这个鼠标是在手机锁着时插上的：解锁以后才能用」，别的（触摸屏），或者一起被拦的有几种（一个键盘常是几个输入设备，一个 U 盘可以既是键盘又是鼠标）是「这个输入设备是在手机锁着时插上的：解锁之前它受限制」；这一次提示把当时被拦的都算作说过了，不再一个一个提示。猜 PIN 码照样要等 phone-keystored 的间隔。用户解锁以后限制去掉，再锁上也不再加。机身键盘、锁之前插着的键盘不受影响；开发者通道注入的按键另有门禁（§4）。锁着时 Shell 不理鼠标点在节点上（`tap`），鼠标只能经左键（OK）、滚轮按键，也受这条管。
- **锁着时插上的触摸屏什么都碰不到**：渲染器给每个触摸报上触摸屏的编号（`touch` 的 `dev`，[23](23-renderer-protocol.md) §3），每个触摸屏的手指各跟各的。锁着时出现的 USB、蓝牙触摸屏的触摸（落下、移动、抬起都算）Shell 到解锁为止都丢掉，连 PIN 码键盘的软键栏、点外面返回、响着的来电也碰不到；日志里一次触摸记一行，不记位置，提示同上。它的手指在机身触摸屏的一次触摸当中落下、抬起，不打断机身的那次。机身的触摸屏（一加 6T 的 RMI4、QEMU 的 virtio 多点触摸都不在 USB、蓝牙上）从来不拦；不带设备号的渲染器的触摸都当机身的。和键盘不同，它连 PIN 码也不能输：解锁用机身的键或触摸屏。

## 3. 连接电脑：像 iPhone 一样先信任

| 步骤 | 手机上 | 电脑上 |
|------|--------|--------|
| 开机 | 手机一直是一块 USB 网卡（configfs 里的 CDC-NCM，`hal/usbgadget`），MAC 地址由序列号算出，电脑每次看到的是同一台设备；但手机这一侧**没有地址** | — |
| 插线 | 设备控制器的状态变成 `configured`（电脑配置了它；充电器不会），屏幕亮起，问「信任这台电脑吗？」；设了锁屏 PIN 码而手机锁着时先不问，提示「解锁手机后才能和这台电脑共享文件」，解锁后再问（下面） | 系统认出一块 USB 网卡，拿不到地址，什么也访问不了 |
| 信任 | 给链路配上 `10.71.0.1/24` 和 DHCP 服务（systemd-networkd 的运行时配置，重启就没了），起文件共享，通知里显示地址和 8 位一次性密码（锁屏上一律不显示，下面） | DHCP 拿到地址；浏览器打开 `http://10.71.0.1`，或者把它当网络驱动器（WebDAV）连接，输入密码 |
| 拷文件 | `Photos`、`Videos`、`Music`、`Files`、`Backups` 五个文件夹（名字固定是英文），都能读能加；加进来的经系统自己的库（相册、音乐库、文件库、备份）保存，和在手机上保存的一样出现在图片、音乐、「文件」和设置的备份与恢复里（§3.1） | 下载、上传，「音乐」里能建文件夹、拷整个文件夹 |
| 拔线 | 停止共享，撤掉地址和 DHCP，忘掉信任，提示「已停止与电脑共享」 | 连接断开 |

- 密码比较用常量时间，错 10 次这次连接就锁住，要在手机上重新共享。
- **信任以后手机不卡住**（2026-12-14，`shell/usb.go` 的 `shareUSB`、`usbShared`；单元测试 ✓，旧代码上失败；**未上真机**）：以前给链路配地址（写 systemd-networkd 的运行时配置，`networkctl reload`、`reconfigure`）和等地址配好（最多 15 秒）都在 Shell 的事件循环里做，这段时间按键、画面、来电都要等，循环看门狗 5 秒后记一次卡顿。现在这两步在循环以外做，做完把结果交回循环，Shell 的状态只在循环里改；超过 1 秒还没好时提示「正在开始文件共享…」，好了以后通知里照旧显示地址和密码，起不来照旧提示「文件共享没有启动：…」。拔线时撤掉地址（`networkctl reload`、清掉地址、关掉网卡）也在循环以外做，防火墙那条链（下面）照旧当场关上；配地址和撤地址按要求的次序一个接一个做，撤地址不会跑到还没做完的配地址前面。还在等地址时拔了线，信任当场结束，等完拿到的端口随即关掉，不起共享。自测里信任以后用到共享的步骤（`usb-get`、`usb-port`、`dev` 等）先等共享起好。单元测试 `TestUSBSharingStartsOffTheLoop`（等地址拖 2 秒时循环照样在 200 毫秒内应答，旧代码上失败）、`TestUSBSharingStartOvertakenByTheCable`、`TestUSBNetOpsInOrder`。文件传输（MTP，§3.3）的开始（USB 设备重新枚举）还在循环里做（**未处理**）。
- USB 总线复位不算拔线（Windows 出错后会复位；libmtp 放开一台它当成安卓的手机时也复位，DeviceInfo 里有 `android.com` 它就这么看）：设备经过 default、addressed 再回到 configured，共享和信任都留着，还在问「信任这台电脑吗？」时问题也留着（电脑第一次配好手机后马上复位一次很常见，模拟器上就是这样：以前问题被撤掉又弹出，用户这时按的确认落了空）；15 秒内没回到 configured 才当拔线。
- **每次插线都问**（报告 008，2026-11-27；一加 6T 的日常镜像上 ✓：插上电脑就问，按电源键问题不消失，拔线重插再问，报告 009，2026-11-28）：报告 008 里「信任这台电脑吗？」只出现了一次，按电源键以后没了，再插线也不再问。以前 Shell 记着「在问」的那个对话框，对话框没经回答就没了时不忘，以后就不再问。另外 Shell 每秒（熄屏时每 5 秒）读一次控制器的状态，两次读之间拔了线又插上，控制器一直说 `configured`，Shell 以为线没动过：问题不再问，信任过的电脑换了一台也还当信任的。现在充电器的话算数：充电器（`online`）说线拔了，控制器说 `configured` 也当拔线（和 bring-up 的唤醒锁 `phone-bringup-awake` 的规矩一样），充电器的插拔一来马上再读一次控制器，不等下一秒；没有充电器能说的板子（QEMU、只有电池的状态）照旧听控制器的。所以拔了线再插上的是一台新电脑，重新问，不会当成先前信任的那台。问题的对话框不管为什么没了（回答、锁屏、别的界面把它收掉），Shell 都把「在问」忘掉，下次插线照样问；锁屏 PIN 码锁上时没回答就收掉的问题不是拒绝，解锁以后电脑还在就再问一次。单元测试 `TestUSBReplugBetweenReadsAsksAgain`、`TestUSBTrustEndsWithTheCableBetweenReads`、`TestUSBQuestionGoesWithItsOverlay`、`TestUSBQuestionClosedByTheLockAskedAfterUnlock`（拿掉这次的改动都失败）、`TestUSBWithoutAChargersWord`。
- **PIN 码锁着时：不问信任，不开开发者链接，锁屏上不显示密码**（2026-12-16；单元测试 ✓，旧代码上失败；**未上真机**）：手机用锁屏 PIN 码锁着时插上电脑，网络共享和文件传输（§3.3）一样，解锁以后才问，像 iPhone 信任电脑要输锁屏密码。以前网络共享锁着也问，把共享密码当第二道关；可是锁屏上允许显示通知内容时，密码就显示在锁屏上，开发者链接也从来用不着这个密码。带密码的那条通知不管设置 › 安全里的通知内容怎么设，锁屏上一律不显示：待机界面上它那一行写「系统：内容已隐藏」，横幅只说系统有一条新通知；上锁前刚弹出的横幅一上锁就收起（[31](31-lock-and-biometrics.md) §2.2）。开发者模式下 PIN 码锁上时，开发者链接一直关到解锁（§4 的表）：数据线的 22 端口不接新的连接（已经开着的照关掉开发者模式时那样排空，下面），用户镜像的 `phone-devssh` 停下，开发者账户的会话结束（开发镜像上杀掉它的进程），链接上的请求一律拒绝（「the phone is locked: unlock it, then try again」）；记住的电脑留着，解锁后全都照旧打开。上锁前已经信任的电脑锁着时照样文件共享（80 端口要密码，或 MTP），和安卓一样。设了 PIN 码的手机开机就锁着，电脑插上以前就锁了，lock.json 丢没丢都一样（[31](31-lock-and-biometrics.md) §2.1），Shell 启动时先停掉遗留的 SSH 服务，所以第一次解锁以前这些也都不开。没有 PIN 码的键盘锁谁都能解开，什么也不改。单元测试 `TestUSBTrustWaitsForThePINUnlock`、`TestFileTransferWaitsForTheUnlock`（网络共享现在也等）、`TestDevLinkClosedUnderThePINLock`、`TestDevLinkClosedBeforeTheFirstUnlock`、`TestUSBPasswordNotOnTheLockScreen`，旧代码上都失败；自测用例见 [13](13-prototype.md) 的表。
- 防火墙给 USB 链路单独一条链（`netfw.Link`，在按应用的规则之前）：信任前什么都进不来；信任后只放行 DHCP 和文件共享（80 端口），开发者模式下、手机没被 PIN 码锁着时再放行调试终端（22 端口，上一条）；插着线打开或关掉开发者模式、PIN 码锁上或解开，这条链当场跟着改，不等拔线：关掉时 22 马上不接新的连接，已经开着的连接排空后再关（下一条）。所以手机上别的服务即使监听在所有网卡上，数据线也连不到。设备上的自测核对 80 通、22 不通，打开开发者模式后 22 通，插着线关掉后 22 又不通（新的连接进不来；单元测试 ✓，QEMU ✓）。
- 关掉开发者模式或 PIN 码锁上时，已经开着的 SSH 连接排空，手机不重置它们：Shell 一秒内结束开发者通道上的请求，会话的结束、电脑对手机数据的确认、电脑关掉转发通道的消息都要能传到；以前 22 当场对它们也关上，会话上还有数据在走（转发的连接、跟着看的日志）时，手机没被确认的数据发不出去，会话的结束到不了电脑，电脑那头的 ssh 要等 TCP 放弃（约 15 分钟）才退出。现在这条链对 22 换成一条只放行已有连接的规则（`netfw.Link` 的 `Drain`：conntrack 两个方向都见过的连接的包，`ct state established,related`，新的 SYN 照样丢），带一个计数器；Shell 每半秒读一次（`LinkDrained`），3 秒没有包进来、或者最多 30 秒以后去掉这条规则，22 对它们也关上。时长是 `shell/usbfw.go` 的常量 `usbDrainIdle`、`usbDrainMax`，`drainLimits` 先看 `usbState` 的 `drainIdle`、`drainMax`（以后的设置填它们）。按连接状态匹配要 conntrack 和 `nft_ct`，按应用的规则设、读连接标记本来就要它们（镜像装了 `nft_ct`）；Shell 的内核探测（`shell/kernel.go`）不查 netfilter，内核不接受这条规则时 22 当场关上（以前的做法，日志里一行）；连接若是在 conntrack 开始跟踪以前建的，手机发出下一个包时被认出来（`nf_conntrack_tcp_loose`），之后电脑的包照样放行。限制：SSH 会话里转发的连接还开着时会话不结束（dbclient、OpenSSH 都等转发的通道关掉），电脑一直经它送数据的话，30 秒后照样被切断，电脑的 ssh 还是要等 TCP 放弃；`kario device shell` 的交互终端不经 `phone-dev`，Shell 不结束它，安静 3 秒后 22 对它关上，手机上的 shell 留着、电脑那头挂着（**未处理**）。另外，内核没有可用的 nf_tables 时（开机时的探测因 `ENOENT` 以外的错误失败，[17](17-app-sandbox.md) §1）Shell 没有防火墙可用，数据线的这条链也不建，信任后 22 不管开发者模式都连得上（**未处理**，**未上真机**）；有 nf_tables 而只缺具名计数器或对象引用（`NFT_COUNTER`、`NFT_OBJREF`，5.17、6.2 以前单独的选项）时这条链照样建（2026-12-12 起），只是排空规则带计数器、内核不收，22 当场关上。Linux 4.10 以前（还没有有状态对象）的内核落在哪一种**未验证**。
- 文件共享只听 USB 链路上的地址，从 Wi-Fi 连不到；没信任时链路上连 IPv6 链路本地地址都没有，手机上的任何服务从数据线都到不了。这靠 Shell 开机时写的一个运行时 systemd-networkd 配置：信任之前、拔线以后 networkd 不管这条链路，系统里有匹配所有网卡的 `.network` 时也一样（QEMU 内核参数里的 `ip=dhcp` 会让 systemd-network-generator 写一个）；模拟器上电脑那一端同样不让 networkd 碰，留给自测在自己的网络命名空间里打开。
- 不信任：只充电。
- **熄屏以后睡不睡**（2026-11-29，**未上真机**）：信任的电脑只在**用着**这条链路时不让手机挂起：共享助手 1 分钟内读写过，或者开发者通道上有请求在跑、1 分钟内刚结束（醒着的原因 `computer using USB`）；插着却没在用，熄屏 30 秒后和没插线一样挂起，挂起时链路不通；文件传输（MTP）的会话开着时助手每 5 秒重列一次文件夹，算在用，所以那时手机不睡。以前只要信任、配置着就一直不睡（`computer on USB`）。要一直连着（SSH、`kario device`），在开发者选项里打开「连着信任的电脑时不休眠」（§4.3）。详见 [28](28-battery.md) §3「信任的电脑连着时」。
- 共享的服务器（`usbshare/`）在单独的沙箱进程 `phone-usbshared` 里，文件仍经 Shell 的相册、音乐库和文件库读写，所以文件的索引和权限规则不变（§3.2）。
- 设置 › 更多连接 › USB 选了文件传输（MTP）时，信任后手机重新枚举成一台 MTP 设备，在 Windows 资源管理器里直接显示成手机；规矩和这里一样，只是没有密码（§3.3）。苹果没用 MTP，Windows 上要装「Apple 设备」应用。

### 3.1 文件夹

电脑看到的是按人拷东西的习惯分的几个文件夹，名字固定是英文 `Photos`、`Videos`、`Music`、`Files`、`Backups`，不随手机的语言变（和安卓的 `DCIM`、`Music` 一样：电脑上的脚本、同步工具按名字找文件夹，名字一变就找不到了）；在网页里、挂成网络驱动器（WebDAV）时和网址里都是这个名字（小写的 `photos` 等也认）。网页上的其他文字跟手机的语言。

| 文件夹 | 里面是 | 电脑能加的 | 一个文件最大 | 加进来以后 |
|--------|--------|------------|--------------|------------|
| Photos | 系统相册里的照片 | JPEG、PNG、HEIC、AVIF、WebP、GIF、BMP（2026-12-19 以前只有 JPEG、PNG，[11](11-platform-architecture.md) §18） | 32 MB（基线 JPEG 边长 8192 以内，HEIC、AVIF 8192 以内，渐进式 JPEG、PNG、WebP、GIF、BMP 4096 以内；2026-12-17 以前都是 8 MB、4096） | 和相机拍的一样进相册，生成缩略图 |
| Videos | 系统相册里的视频 | WebM（VP8 / VP9） | 4 GB | 进相册，由 mediad 读出尺寸、时长和封面帧 |
| Music | 音乐库（`media/music`），**文件夹原样保留**：一张专辑的文件夹拷进来还是一个文件夹 | 音乐文件（FLAC、WAV、AIFF、ALAC、APE、WavPack、MP3、Ogg、DSF、DFF）、CUE 分轨表、SACD 镜像（`.iso`），以及专辑里常带的封面图、歌词（`.lrc`）、抓轨日志、播放列表 | 9 GB（双层 SACD 镜像） | 下次打开音乐（或回到它）就在曲库里；CUE 分成曲目，整轨文件不单列（[20](20-audio.md) §9） |
| Files | 用户的文件（文档、附件） | 任何文件 | 16 MB | 进「文件」，和在手机上保存的一样 |
| Backups | 手机上留着的备份（设置 › 我的设备 › 备份与恢复写的、读回来检查过的，[44](44-backup.md) §4） | Kario 的备份（`.kbak`，开头 56 个字节要是手机打得开的头，不然拒绝） | 1 TB（不动系统自己要留的空间） | 在设置 › 备份与恢复的列表里，在手机上输口令恢复；电脑不能删 |

- 重名时改成「名字 (2)」，不覆盖手机上已有的文件；电脑不能删除或改动手机上的文件。
- 往 Photos、Videos、Music、Files 拷进来的，不占系统给自己留的空间（2026-12-13 起，和 Backups 一样）：第一个字节之前和之后每 16 MiB 看一次存储（`storageRoom`，要留的之外还得有 16 MiB），不够就停下，半个文件删掉，原因是「存储空间不够：…… 可用，大约需要 ……」（网络共享回 400 带着原因，MTP 回 General_Error，日志里有原因）。以前只有 MTP 看空间，也只拿电脑说的大小比全部剩余空间（§3.3）：经网络共享拷的、不说大小的，能把数据分区写到 Shell（root）能写的最后一块（`TestUSBCopiesKeepTheRoom`，在以前的代码上失败）。
- `Music` 里能建文件夹（WebDAV 的 `MKCOL`），网页上能选整个文件夹上传，最多 8 层；名字不能以点开头，不能有控制字符或 `..`。大文件边收边写进同一个文件夹里的临时文件（名字以 `.copy-` 开头），收完先落盘（fsync）再改名，改名后再同步这个文件夹，不经过 Shell 的事件循环：断电后要么是完整的一首，要么没有这首（2026-12-14 起，和相册收进的视频一样；以前改名前不落盘，断电后刚拷进来的歌可能顶着自己的名字回来，却是空的）。拷到一半时 Shell 崩溃或断电留下的临时文件以点开头，电脑和用户都看不到，最大 9 GB；Shell 下次打开音乐库时（启动后头一次列曲库、放音乐或电脑看 `Music`）把它删掉，不管在哪一层文件夹里，日志里一行「music: removed N copies cut short」（只有个数）；真正的文件和文件夹不能以点开头，所以删不到歌（以前一直留着）。单元测试 `TestMusicCopyWholeBeforeItsName`、`TestMusicCopiesCutShortRemoved`，在以前的代码上都失败；真的断电**未上真机**。
- 录音、下载没有单独的文件夹：手机上还没有收它们的系统库（录音在各应用自己的数据目录里，浏览器下载的进「文件」）。

### 3.2 共享服务在单独的沙箱进程里

电脑发来的一切（HTTP、WebDAV、浏览器上传的 multipart）都由 `phone-usbshared` 解析。它是用户信任电脑后 Shell 启动的单独进程，就像安卓把 MTP 放在 MediaProvider 进程里、不放在 system_server 里：这段代码里有漏洞，插上来的任何电脑都碰得到，被利用了拿到的也只是这个什么都碰不到的进程，而不是掌管一切的 Shell。代码：`programs/usbshared`（助手）、`usbshare/remote.go`（两端的协议）、`shell/usbhelper.go`（启动、重启、自测）。

| 方面 | Shell | phone-usbshared |
|------|-------|-----------------|
| 网络 | 建监听套接字（链路地址的 80 端口要特权），共享期间一直留着，助手重启时电脑的连接在队列里等 | 只继承这个监听套接字（fd 3），在上面 accept；设备上在空网络命名空间里；自己建不了套接字，也不能 bind、connect、listen |
| 文件 | 相册、音乐库、文件库（`shell/usb.go` 的 `usbLibrary`），加进来的照旧经系统的库保存 | 一个路径都打不开：下载时 Shell 打开文件，只读 fd 经 `SCM_RIGHTS` 交过来；上传时 Shell 给一根管道的写端，库从读端边收边存 |
| 和对方说话 | socketpair 的一端（`usbshare.Helper`），助手的每个请求都当不可信输入 | 另一端（fd 4，`usbshare.Remote`）：列文件夹、列文件、建文件夹、打开、缩略图、保存、日志；Shell 发给它的只有自测的探测 |
| 身份 | root | 设备上：自己的 uid（`uids.json` 里的 `system/usbshared`），新的 mount、pid、ipc、uts 命名空间和空的 net 命名空间，没有能力，no_new_privs |
| 资源 | 在委派给它的 cgroup 下给助手建组 `app.system.usbshared`（开了应用作用域时是 systemd 作用域），直接在组里启动它（`CLONE_INTO_CGROUP`）；助手退出后看 `memory.events` 记下是不是超了内存，结束、删掉这个组；没有 cgroup 委派的机器（开发机）上和应用一样留在 Shell 的组里 | 自己的组：内存 64 MB、不用交换、进程和线程 64 个，Go 的软上限 `GOMEMLIMIT=48MiB`；文件经管道流过，助手自己只要几 MB。超了上限内核只结束助手，Shell 照常重启它（算进 3 次） |
| 内核层 | — | 经 `phone-sandbox` 启动（策略 `helper`）：Landlock 只许读、执行它自己的程序（开发版动态链接时加上系统库目录），TCP 的 bind、connect 也禁止；seccomp 是应用那份；拿到 fd 以后自己再加一层（`sandbox.DescriptorsOnly`，层名 `fd-only`）：exec、新建套接字和一切按路径的文件操作（打开、新建、删除、改名、链接、改权限 / 属主 / 时间 / 扩展属性、inotify）都返回 EPERM，不需要 root，也不需要 Landlock |

Shell 对助手请求的检查：

- 文件夹只认自己列出的五个（按 ID）。
- 名字：合法的 UTF-8，没有控制字符，每一段不空、不是 `.` 或 `..`；`/`（和 Windows 的 `\`）只在「音乐」里当文件夹分隔符；音乐库自己再查一遍（不以点开头、最多 8 层），再经 `os.Root` 打开自己：名字解析不到库外，库里指向库外的链接也不行。不合格的建文件夹、上传得到「手机上的文件或文件夹不能用这个名字」。
- 大小：每个文件夹的上限在 Shell 这边再数一遍。上传读到管道的头时，助手要说这份「完整」，字节数还要和管道里来的一样，库才保存，不然丢掉；超过上限的电脑照旧看到 413。
- 交出去的只能是只读打开的普通文件。
- 缩略图只给库说有缩略图的文件夹（Photos、Videos），名字照样查；给的是 Shell 自己做的 JPEG（§3.3），助手不解码图。
- 助手发来的 fd 一律关掉；同时处理的请求最多 256 个、上传 32 个；日志每秒最多 100 行，每行最多 512 字节，控制字符换成空格。助手的日志行（「电脑拷走了……」「电脑加了……」）照旧进 Shell 的日志，「加了几个文件」由 Shell 自己在保存成功时数。

生命周期：信任后启动；拔线时结束（Shell 关掉 socketpair 的一端，一秒内没走就被杀掉）；Shell 停下时（`Core.Shutdown`：systemd 停下 phone-shell、phone-shell 重新执行自己来重启手机之前、测试里结束一个 Shell）也这样结束它，在应用的宽限期（3 秒）内等它退出，到时还在就杀掉，`Shutdown` 返回时它已经不在了，之后也不再重启；Shell 的进程自己没了时，它随父进程退出信号和断开的 socketpair 结束。共享期间崩溃了由 Shell 重启，一次共享里最多重启 3 次，再崩溃就停止共享（提示「已停止与电脑共享」）。密码错误的计数在助手里，重启后从零数起，所以重启次数有上限。语言跟着 Shell：每次列文件夹时 Shell 告诉它当前的语言。

开发机上 Shell 不是 root，没有独立 uid 和命名空间，开发机的内核（4.18）也没有 Landlock：生效的是 rlimit、seccomp 和 `fd-only`。自测核对的是：助手按路径打开、新建文件、建 IPv4 和 Unix 套接字、exec、ptrace 都得到 EPERM。设备上（QEMU，root）还要求独立 uid、没有能力、命名空间和 Landlock 都生效，这部分和经真 USB 链路的用例在模拟器上通过了（2026-11-14）；开机探测报缺 Landlock 的内核上不要求 Landlock，按路径的操作照样由 `fd-only` 拒绝（安卓通用内核 5.10 的模拟器，[24](24-sku-framework.md) §8.10.7）。

| 环境 | 结果 |
|------|------|
| 单元测试（`usbshare`、`sandbox`、`programs/usbshared`） | ✓（§5） |
| 开发机自测（非 root，内核 4.18） | ✓：原有的 USB 用例（「USB 连接电脑……」「音乐：电脑经 USB……」；防火墙那个要 netfw，开发机上跳过）一步没改照样通过，新用例「USB 文件共享在单独的沙箱进程里……」通过 |
| 模拟器（QEMU，root，dummy_hcd） | ✓：上面这些 USB 用例都通过，助手在自己的 cgroup 里，带内存和进程上限 |

### 3.3 文件传输（MTP）

设置 › 更多连接 › USB 里选信任的电脑拿到什么：网络共享（默认）或文件传输（MTP）。页上一行「USB 用于」，右边写着现在的方式，副标题说这种方式电脑上怎么用；OK（触摸屏上点这一行）弹出菜单选，现在用的那个前面带「✓ 」、菜单打开时选着它（2026-12-09 起，机主选的 A，和设置 › 电池的「自动开启」一样，[28](28-battery.md) §11「设置」；以前两种方式各占一行，现在用的那一行写着「当前」）；下面一行说明信任、拷文件的规矩。MTP（媒体传输协议，建在 PTP 的容器格式上）是安卓手机连电脑的方式：Windows 资源管理器、Linux 的文件管理器（gvfs、KDE，经 libmtp）直接把手机显示成一台设备；macOS 自己不带，要装 Android File Transfer 或 OpenMTP。代码：`usbshare/mtp`（协议，手机一端和电脑一端）、`hal/usbgadget/ffs.go`（FunctionFS 函数）、`shell/usbmtp.go`（切换、自测）、`programs/usbshared/mtp.go`（助手）、`apps/settings/usb.go`（设置页）。

默认还是网络共享，理由就是 §0：电脑上什么都不用装（macOS、Linux、Windows 11 自带 NCM 驱动和浏览器），每次连接有一个只在手机上显示的密码（锁屏上不显示），开发者模式的调试终端（SSH）也只走它；MTP 在 Mac 上要第三方软件，也没有密码。MTP 换来的是 Windows 资源管理器里的拖放，以及没有 NCM 驱动的 Windows 11 以前的版本。

| 步骤 | 手机上 | 电脑上 |
|------|--------|--------|
| 插线 | 和 §3 一样：先是一块没有地址的 USB 网卡，屏幕问「信任这台电脑吗？」。设了锁屏 PIN 码、手机锁着时先不问，提示先解锁，解锁后再问，和网络共享一样（§3；网络共享是 2026-12-16 起，以前锁着也问）：MTP 没有密码，信任是唯一的门槛（安卓也是解锁后才给 MTP 存储） | 一块拿不到地址的网卡 |
| 信任 | Shell（root）在 configfs 里建 FunctionFS 函数 `ffs.mtp`，挂载它，往 ep0 写描述符和字符串，打开三个端点；再把配置里的网卡函数换成它、重新绑定控制器（产品号 `0x0105`，打开微软 OS 描述符），起沙箱助手，通知「文件传输已开启」 | 网卡没了，出来一台 MTP 设备「Kario phone」，四个存储：Photos、Videos、Music、Files |
| 拷文件 | 助手经 `usbshare.Remote` 用网络共享那同一个库：下载拿 Shell 打开的只读 fd，上传写进管道，Shell 的检查照旧（§3.2） | 拖进、拖出；Music 里能建文件夹 |
| 拔线 | 停止共享，配置换回网卡函数，忘掉信任 | 设备消失 |

- 规矩和 §3.1 一样：每个文件夹是一个存储，名字固定英文；电脑能读全部，能加文件，重名改成「名字 (2)」（再发 ObjectInfoChanged 告诉电脑新名字）；只在 Music 里能建文件夹。手机上的文件对电脑只读（ProtectionStatus 只读）：删除、改名、移动都回 Object_WriteProtected。电脑用 SendObjectInfo 说了要发的文件还没发时可以改名或删掉，它还不在手机上。库给的只读文件夹（`Writable` 为假，网页上没有上传表单的那种）是只读存储（AccessCapability 只读），往里拷文件、建文件夹、复制都回 Store_Read_Only；现在五个文件夹都可写。
- 文件夹收不下的，数据来之前就拒：往 Photos 拷不是 JPEG、PNG、HEIC、AVIF、WebP、GIF、BMP 的（看扩展名，Invalid_ObjectFormatCode），超过文件夹的上限（Object_Too_Large），比剩余空间大（Store_Full）；往 Backups 拷不是 `.kbak` 的（Invalid_ObjectFormatCode）。是 `.kbak` 却不是手机打得开的备份的，收到头就拒（General_Error，什么都不留）。数据比说好的长或短回 Incomplete_Transfer，Shell 不会留下截断的文件。4 GB 以上的文件照规范声明成 0xFFFFFFFF，数据到这次传输结束为止。
- SendObjectPropList（设备支持时 Windows、libmtp 用它代替 SendObjectInfo）：格式和大小是参数，大小是 64 位的确数（4 GB 以上也是，数据容器的长度照样写 0xFFFFFFFF）；名字取属性 ObjectFileName，没有就取 Name；我们列出的那几个属性类型要对（不对回 Invalid_ObjectProp_Format，响应的第 4 个参数说是第几个），别的属性（艺术家、时长）不管，文件里自己有。往下的检查和 SendObjectInfo 是同一段代码，顺序一样、回的码一样（存储、只读、父对象、名字、格式、上限、剩余空间），之后照样是 SendObject。libmtp 只把可设置的属性放进列表，所以 ObjectFileName 的属性描述改成了可设置：只有说了还没发的文件能改名，手机上的文件改名照旧回 Object_WriteProtected，ProtectionStatus 照旧只读。
- 缩略图（GetThumb）：库（Shell）说有缩略图的文件夹才有，就是 Photos 和 Videos；库没有缩略图时 DeviceInfo 不列 GetThumb，它回 Operation_Not_Supported。给的是相册自己存的缩略图（从中间裁，存成照片网格一格的大小：480 像素宽的屏 160×160，最大 240×240，[19](19-core-apps.md) §2.1）转成的 JPEG：照片的是加进相册以后在主循环之外做的（刚拷进来、还没做好的，等它做好，它排到最前面），丢了就从照片再做一张；视频的是 mediad 读出的封面帧，还没读出来时回 No_Thumbnail_Present，读出来以后就有。ObjectInfo 里写 ThumbFormat（JPEG）、ThumbCompressedSize、ThumbPixWidth、ThumbPixHeight，没有缩略图的对象这几项都是 0。图只由 Shell 解码（它自己的缩略图，或它相册里的照片，和相册显示时一样），助手只转交字节，只查开头是 JPEG、不超过 1 MB、边长不过 1024；一个对象的缩略图大小记到文件变了为止，最后一张的字节留给紧跟着 GetObjectInfo 的 GetThumb。
- 播放列表（对象引用）：电脑做的是抽象播放列表（格式 0xBA05，Windows Media Player 和 libmtp 的「名字.pla」，只有引用、没有内容）。手机把它存成同一个文件夹里的 M3U8 文件 `名字.m3u8`（第一行 `#EXTM3U`，每行一首，路径相对于播放列表所在的文件夹，读回来不是这首的那行前面加 `./`）。理由：音乐库本来就收电脑拷来的 `.m3u`、`.m3u8`，存成文件，拔线、助手重启、换一台电脑、经网络共享看都还是它，别的播放器也认；只记在助手内存里的引用重启就没了，音乐应用也看不到。顺序：SendObjectPropList 或 SendObjectInfo 说要做播放列表（只在收得下 `.m3u8` 的文件夹：Music、Files；Photos、Videos 回 Invalid_ObjectFormatCode），跟着的 SendObject（libmtp 发 0 或 1 个字节）收下丢掉，SetObjectReferences 给了曲目才写文件，之后它就是一个普通的 M3U 文件（ObjectInfoChanged 告诉电脑新名字和格式）。曲目要是同一个存储里的文件（没有的对象、文件夹、别的存储里的、还没发的都回 Invalid_ObjectReference）；写进手机以后不能再改（Object_WriteProtected，和改名、覆盖一样）；没给曲目就结束了会话的不留下；同时等着曲目的最多 16 个。GetObjectReferences：手机上的 M3U、M3U8、PLS 文件（电脑做的和人拷进来的）读出里面的曲目，按顺序给句柄：在助手里读前 1 MB，跳过网址、绝对路径、出了存储的路径和不存在的文件，不是 UTF-8 的按 Latin-1 读，`\` 当 `/`；别的对象给空表。音乐应用现在还没有播放列表（一个列表就是播放队列，[20](20-audio.md) §9.8），电脑做的播放列表在音乐库的文件夹里，应用里看不到它，**未实现**。
- 操作：GetDeviceInfo、OpenSession、CloseSession、GetStorageIDs、GetStorageInfo、GetNumObjects、GetObjectHandles、GetObjectInfo、GetObject、GetThumb（库有缩略图时）、GetPartialObject 和安卓的 GetPartialObject64（libmtp、gvfs 分段读）、SendObjectInfo、SendObjectPropList、SendObject、DeleteObject、MoveObject、CopyObject（在手机上复制到收得下它的文件夹）、GetObjectPropsSupported、GetObjectPropDesc、GetObjectPropValue、GetObjectPropList（Windows 按属性列表读，照安卓的理解：深度 0 一个对象，深度 1 一个文件夹和它的内容）、SetObjectPropValue、GetObjectReferences、SetObjectReferences、GetDevicePropDesc 和 GetDevicePropValue（设备名）。DeviceInfo 的格式里有抽象播放列表（libmtp 不列它就不做播放列表）。事件：ObjectAdded、ObjectRemoved（电脑看过的文件夹每 5 秒再列一遍，手机上新拍的照片、删掉的文件这样告诉电脑）、ObjectInfoChanged、StorageInfoChanged。控制端点上的类请求：Cancel、Device Reset、Get Device Status（只在取消了的事务还没停下时回 Device_Busy；回应已经发出的事务算结束，电脑拿到回应以后再取消、马上问，回 OK）。
- 电脑怎么认出 MTP：接口是静态图像类 6/1/1（PTP），接口名「MTP」（libmtp 看它）；Windows 读微软 OS 描述符（0xEE 字符串，再用里面的厂商请求读扩展兼容 ID「MTP」），这两个请求由内核的 configfs 替函数回答；DeviceInfo 里的厂商扩展是 `microsoft.com: 1.0`。
- 沙箱：还是 `phone-usbshared`，同样经 `phone-sandbox` 启动、同样加 `fd-only`；fd 3 是 ep0，fd 4 是 Shell，fd 5、6、7 是批量入、批量出和中断端点，助手一个路径也不开。Shell 一直开着这些文件（FunctionFS 在 ep0 最后一次关掉时撤掉函数），助手崩了再起一个，拿同样的文件；电脑那边的会话断了，再开一个（Windows 也这样）。
- 开发机上没有 USB 设备控制器：模拟的数据线（`mtp.NewSim`）在管道上照 USB 的分包传（一包 512 字节，短包或零长包结束一次传输），自测扮演电脑。FunctionFS 这一层在单元测试里不用 root 测：SOCK_SEQPACKET 套接字对代替函数的几个文件（一次读写是一条记录，像 FunctionFS 的一次请求；写空是零长包），`OpenMTP` 往代替挂载点的普通文件里写描述符。批量出端点总是按整包读，一包里读不下的留到下一次：FunctionFS 把请求凑成整包，老内核上数据比读的多就报 EOVERFLOW。模拟器上的电脑是 dummy_hcd 的主机一侧：自测经 usbfs（`/dev/bus/usb`）用自己的 Go 发起端，再用 libmtp 自己的工具（mtp-detect、mtp-files、mtp-getfile；Linux 的文件管理器 gvfs、KIO 用的就是 libmtp）认设备、列文件、拷文件。每个 libmtp 工具都等 udev 跟上内核的事件（`udevadm settle`）才跑，像文件管理器等 udev 说来了设备才去打开它：libmtp 用的 libusb 跟着 udev 的事件走，模拟器上的 udev 比内核晚一到三秒；信任以后手机在同一个端口上重新枚举成 MTP 设备，udev 迟到的、原先那个网络共享设备的移除让 libusb 把 MTP 设备从它的列表里去掉，mtp-detect 就说 `No raw devices found` 或 `Unable to open raw device 0`（2026-12-15 查明，[24](24-sku-framework.md) §8.10.8 第 1 步）。libmtp-bin 只进模拟器的镜像，手机的镜像里没有；libmtp、libusb 是 LGPL-2.1，镜像的许可证规则（`INCOMPATIBLE_LICENSE`）只禁 GPLv3、LGPLv3、AGPLv3，`scripts/license-check.py` 只查 Go 模块和 Rust crate，不管镜像里的包。
- 内核：`phone-usb.cfg` 打开 `CONFIG_USB_CONFIGFS_F_FS`，模拟器的 `phone-usb-sim.cfg` 打开 `CONFIG_USB_DUMMY_HCD`。内核配置里没有它们时构建停下（`phone-kernel.inc` 的内核契约检查 `do_phone_kernel_contract`：前一项是契约的，后一项是模拟器经 `PHONE_KERNEL_KCONFIG` 要的，[24](24-sku-framework.md) §8.10.2；Yocto 自己的配置检查只警告）；自测的 MTP 用例第一步 `usb-mtp kernel` 在 `require-usb` 之前，不会被跳过，再查运行着的内核：有设备控制器时它的配置（`/proc/config.gz`）里要有 `CONFIG_USB_CONFIGFS_F_FS`（functionfs 文件系统要等第一个 FunctionFS 函数建出来才注册，查不了），模拟器（QEMU 的 virt 板子）上还要有 dummy_hcd 的控制器，没有它 USB 的用例会全被跳过而看不出来。微软 OS 描述符头的 bcdVersion：Shell 先写规范的 0x0100；Linux 6.4 以前的 FunctionFS（android12-5.10 的也是）只收 0x0001，别的回 EINVAL，这时 Shell 关上 ep0、重开、写 0x0001（电脑读到的头由 gadget 框架自己组，这个值只给内核看；[24](24-sku-framework.md) §8.10.7）。

| 环境 | 结果 |
|------|------|
| 单元测试（`usbshare/mtp`、`hal/usbgadget`、`programs/usbshared`、`shell`） | ✓（§5） |
| 开发机自测（模拟的数据线，真的沙箱助手） | ✓ |
| 模拟器（QEMU，dummy_hcd，FunctionFS） | ✓（2026-11-14，`make yocto-build` 加 `make yocto-selftest`）：两个 MTP 用例都通过；libmtp 的 mtp-detect 看到 `microsoft.com: 1.0; android.com: 1.0;`，mtp-files 列出、mtp-getfile 拷走电脑放的文件 |
| 真电脑（Windows 资源管理器、macOS 的 Android File Transfer 和 OpenMTP、Linux 的 gvfs） | **未上真机**：Windows、macOS、Linux 都没试过 |

### 3.4 工厂模式：插工站不问信任（**未上真机**）

产线上手机领设备证书之前那一次开机是工厂模式（内核命令行 `kario.factory=1`，只在钥匙库没领证书时有；威胁模型在 [31](31-lock-and-biometrics.md) §13，测试在 [40](40-testing.md) §10）。那次开机电脑一配置手机（`configured`），Shell 不问「信任这台电脑吗？」，直接给链路配上和信任以后一样的 `10.71.0.1/24` 和 DHCP，但防火墙那条链（`netfw.Link`）只放行 UDP 67（DHCP）和 TCP 7171（测试程序 `phone-factory-test --serve`，工站在上面跑测试、领证书，[22](22-developer-api.md) §11）：不起文件共享、MTP，开发者模式也不放行 22。工厂画面的主页多一行「USB：已连上工站」；拔线撤掉地址、DHCP 和这条链。

除此之外的每一种状态（普通开机、领过证书的手机带着 `kario.factory=1` 开机、断电后的下一次开机）照旧走上面的信任流程：代码上是 `checkUSB` 里 `askTrust` 前面的一个判断（`c.factory != nil`），工厂模式只有 Shell 开机时过了门（标记 `/run/phone/factory/on` 在、自己再问一遍钥匙库）才有。工厂模式的链路没有认证、没有加密：线那头就是工站。

| 环境 | 结果 |
|------|------|
| 单元测试（`shell` 的 `TestFactoryUSB`） | ✓：不弹信任的问题，链上只有 TCP 7171、UDP 67，拔线后都撤掉 |
| 开发机自测（模拟的数据线，「工厂模式插上电脑」用例） | ✓ |
| 模拟器（QEMU） | 测试程序经套接字跑过（[40](40-testing.md) §10.6）；dummy_hcd 上的这条链路由 `make yocto-selftest` 里同一个用例走，这次没跑（**未跑**） |
| 一加 6T | **未上真机**：带 USB 控制台的镜像里控制器归控制台，要用 `PHONE_BRINGUP = "0"` 的镜像（[47](47-6t-checklist-part1.md) §14.24） |

## 4. 对照：iPhone 怎么用数据线连电脑调试

| 环节 | iPhone | Kario |
|------|--------|-------|
| 信任 | 插上后手机问「要信任此电脑吗？」，要输入锁屏密码；双方交换配对记录（lockdownd 生成，电脑存在 `/var/db/lockdown`、Windows 的 `Apple\Lockdown`），以后免问；「设置 › 通用 › 传输或还原 › 还原位置与隐私」清掉 | 每次插线都问，不存配对记录；拔线即失效 |
| 链路 | 一直是 usbmux：一个 USB 接口上复用多条 TCP 式的连接（电脑端 usbmuxd）；iOS 17 起另有一块 USB-NCM 网卡，开发服务走它上面的 IPv6 隧道 | USB-NCM 网卡，普通的 TCP/IP |
| 服务发现 | lockdownd（端口 62078）按名字开服务；iOS 17 起是 RemoteXPC / RSD（远程服务发现），隧道（CoreDevice）建好后服务列在那里 | 只有文件共享（80 端口）；开发者模式下另有调试终端，开发者的操作经它上的 `phone-dev` 交给 Shell（下面） |
| 文件 | AFC（Apple File Conduit）给「访达」的文件共享用，只能访问声明了文件共享的应用的沙箱；照片走 PTP | 浏览器 / WebDAV，相册、视频、音乐、文件、备份五个文件夹（§3.1） |
| 调试 | 先在「设置 › 隐私与安全性 › 开发者模式」打开（要重启、再确认一次，iOS 16 起）；Xcode 挂载个人化的开发者磁盘映像（DDI，iOS 17 起按设备签名），然后经隧道连 debugserver、instruments 等服务；也能经 Wi-Fi 配对后无线调试 | 开发者模式（设置里打开，[07](07-ecosystem-and-store.md)）下，信任过的数据线能连调试终端（SSH，以开发者账户 `dev`、用手机上允许过的公钥登录：开发镜像里是它的 dropbear，用户镜像里是 `phone-devssh`，§4.2）；电脑上的 `kario device` 经它装应用、看日志、重新载入、重启（下面）；不在开发者模式时数据线上只连得上文件共享，按链路过滤端口（`netfw.Link`） |
| 电脑端软件 | macOS 自带，Windows 要「Apple 设备」或 iTunes；开源的 libimobiledevice / pymobiledevice3 实现了同样的协议 | 不要：浏览器、文件管理器、`ssh` |

所以「怎么用手机连调试接口」的答案是：iPhone 没有单独的调试口，就是这一根数据线；先信任（配对），再开开发者模式，Xcode 经 usbmux（iOS 17 起是 USB 网卡上的隧道）找到 lockdownd / RSD 列出的开发服务。我们照搬了「先信任、开发者模式才开调试」这两条规矩，链路换成了标准的 USB 网卡，省掉 usbmux 和专用的电脑端软件。

**开发者通道（`kario device`）**：Xcode 经隧道连的那些开发服务，我们这边是 SSH 上的一个命令。电脑上 `kario device install|logs|reload|restart|uninstall|shell`，以及对着系统的 `push|pull|screenshot|key|type|syslog|forward|reverse|reboot|update|bugreport|standby-report`（`cmd/kario/device.go`；和安卓 adb、fastboot 的对照见 §4.1）跑 `ssh dev@10.71.0.1 phone-dev …`（开发者账户，用这台电脑自己的密钥，头一回连时要手机上的人允许，§4.2；`-ssh`、`-to`、`-key` 换别的 ssh、账户和地址、密钥）；手机上的 `phone-dev`（`programs/devcmd`，`kario-system` 的一个名字）只把请求连同 SSH 会话的 `SSH_CONNECTION` 交给 Shell 运行目录里的 `dev.sock`（`devctl` 包是两边的协议），由 Shell 决定（`shell/devlink.go`）：

| 规矩 | 怎么做 |
|------|--------|
| 只在开发者模式下 | 每个请求都先查（日志跟随时每秒再查一次）；关着就拒绝：「developer mode is off on the phone」 |
| 打开开发者模式要锁屏 PIN 码（2026-12-19；单元测试 ✓，旧代码上失败；**未上真机**） | 设了锁屏 PIN 码时，设置里打开开发者模式先在系统的 PIN 码界面输它（[11](11-platform-architecture.md) §7），`settings.set` 等它输完才回答，按返回或手机锁上时还关着；关掉不用问。手里拿着没锁屏的手机打不开这条链路 |
| PIN 码锁着时不行（2026-12-16；单元测试 ✓，旧代码上失败；**未上真机**） | 每个请求查过开发者模式接着查（日志跟随、转发拿着时每秒再查一次）：手机用锁屏 PIN 码锁着，开机后第一次解锁以前也算，就拒绝：「the phone is locked: unlock it, then try again」；这段时间数据线的 22 端口关着，用户镜像的 SSH 服务停着，开发者账户的会话断掉（§3、§4.2），一直到解锁。记住的电脑的公钥越不过 PIN 码。没有 PIN 码的键盘锁谁都能解开，不算 |
| 只从信任过的数据线来 | 电脑要已信任、用的是网络共享（文件传输 MTP 时没有网络）；设备上 SSH 会话的本端地址要是数据线上的 `10.71.0.1`（从 Wi-Fi 进来的 SSH 不算；dropbear 的连接由 systemd 的双栈套接字接进来，`SSH_CONNECTION` 里写成 `::ffff:10.71.0.1`，按解析出来的 IPv4 地址比，模拟器上真的 SSH 头一回就是卡在逐字比较上）；拔线、取消信任后正在跟随的日志也停 |
| 只有 Shell 自己的用户和开发者账户 | 套接字 0660、属组 `dev`，再按 `SO_PEERCRED` 核对对方的 uid：Shell 自己的（设备上是 root）或开发者账户 `dev` 的（2000，§4.2）；应用都有自己的 uid，一律拒绝 |
| bring-up 镜像上的 root 能截屏、要问题报告（2026-12-03，报告 017 §4.3；**未上真机**） | 带 `phone-bringup` 的镜像（`PHONE_BRINGUP = "1"`，[39](39-oneplus-6t.md) §7）上，`screenshot`、`bugreport` 这两样只读画面和系统记录的工具也答应 root，不要开发者模式和信任的数据线：那里 USB 控制台占着控制器，根本不会有信任的电脑，root 本来也没有密码（`shell/devlink.go` 的 `devConsoleGate`，看 `/usr/libexec/phone-bringup` 在不在）。待机报告 `standby-report`（2026-12-05，只读计数，[28](28-battery.md) §5.2）也过这道门：文字回到标准输出，压缩包总是存进开发者目录（`standby-<时刻>.zip`），附注说存在哪。别的工具、别的用户、没有 `phone-bringup` 的镜像（日常镜像、模拟器的镜像）照旧要过上面的门禁。`phone-dev` 的标准输出是终端（USB 串口控制台）或带 `-save` 时，Shell 把文件存进开发者目录（`/var/lib/phone/dev/screenshot-<时刻>.png`、`bugreport-<时刻>.zip`，0600），回答存在哪（`saved … (… bytes)`）；不是终端时照旧从标准输出出来（`ssh root@172.16.42.1 phone-dev screenshot > shot.png`），`kario device` 也照旧 |
| 只碰装上去的应用 | 看日志、重新载入、重启、卸载只认商店装的（含经这条通道装的），系统应用一律拒绝 |
| 安装走安装器 | 包的签名要是手机信任的商店（开发者模式下的开发商店）、过同一套 `checkPackage`、同一个 `unpack`，只是不弹确认框（开发者模式和信任这台电脑已经是用户点的），手机上提示「已从电脑安装「…」」；工程目录由 `kario device` 先用开发商店签名，并先 `trust` 这个开发商店的根（只有一个开发商店：换成电脑的以后，别的开发商店签的已装应用下次启动前验签不过） |
| 文件只到两个地方 | `push`、`pull` 的文件在 SSH 会话命令的标准输入输出里传（手机上不用 scp、sftp 服务），先说好字节数，少一个字节都算失败；Shell 只让碰开发者目录（`/var/lib/phone/dev`，像安卓的 `/data/local/tmp`）和开发者模式装的应用的数据（`应用ID:路径`，像 `run-as`），路径经 `os.Root` 解析，`..` 和链接都出不去；推送先写临时文件、收齐再改名，传一半断了什么也不留；写进应用数据的文件归应用的 uid；一次一个文件 |
| 注入的按键分得清 | `key`、`type` 的按键标着「电脑发来的」，一个一个经 Shell 的事件循环按下去（系统对话框刚弹出的那一下照样等过），状态栏写「● 电脑在按键」，停下 3 秒后消失；授予权限、可信确认（付款）、输 PIN 或设 PIN（锁屏、SIM 卡、支付密码、未成年人模式的家长 PIN 码；家长 PIN 码的界面 2026-12-08 起，[31](31-lock-and-biometrics.md) §10）、录指纹、解锁设备、信任电脑、蓝牙配对、设默认短信应用、应用要发短信或打电话、选照片和拍照交给应用、分享、快速选卡（会付款）这些系统对话框，以及键盘锁，都不接受它（只有取消可以，方向键也不行：不能替人把选项挪到「允许」），手机上提示要用手机自己的按键，电脑上报错。安卓同样不让注入的输入碰安全窗口。恢复出厂设置的 PIN 码界面和最后确认、防盗锁的界面也不接受（[31](31-lock-and-biometrics.md) §11） |
| 截屏遮住安全画面 | 面板上的渲染器不把画面交给别的进程（[23](23-renderer-protocol.md) §5），所以 Shell 另起同一个渲染器的无头实例（设备上以 nobody、没有网络运行，PNG 经 `os.Root` 读回），把面板那一帧画成 PNG，和自测的 `snap` 一样；正在输 PIN 或设 PIN、输验证码（锁屏、SIM 卡、支付密码、家长 PIN 码、旧手机要的蓝牙码、防盗锁的验证码；家长 PIN 码和防盗锁 2026-12-08 起，电脑上说「masked: the screen shows a PIN entry」）、可信确认、蓝牙配对码、页面上有安全内容（付款码、换机的二维码和热点密码）时，那一帧只留状态栏、标题和软键，内容换成一块 `secure` 的图，渲染器的截图一律遮住它，共享内存的画面也不交过去，电脑上说「masked: …」；整页的安全画面（页面的 `secure`，[22](22-developer-api.md) §3：账单、银行卡）连标题、软键、提示条也不留，只剩状态栏（「masked: the screen shows a secure page」，2026-12-08）。没有像素渲染器（开发机的文字界面）时拒绝 |
| 端口转发跟着门禁 | `forward`、`reverse` 是电脑那个 SSH 会话自己的端口转发（`ssh -L`、`-R`），手机这头连的是回环地址；转发的连接都在 22 端口里，数据线的防火墙（`netfw.Link`）只在开发者模式下放行 22（关掉时已开着的连接排空后再关，§3），Shell 也查这一条；回环地址在按应用的规则之前就放行（没有网络权限的应用在空的网络命名空间里，没有手机的回环地址，连不到反向转发的端口）；反向转发只用 1024 以上的端口。`phone-dev forward` 在会话里一直挂着，Shell 每秒查一次门禁，关了就结束请求，会话的命令一结束 SSH 就断，转发跟着没了；电脑上停掉 `kario device` 也一样 |
| 系统更新照常验签 | `update` 把 `.raucb` 收到数据分区，走设置里同一条更新路径。收包之前先查设置里安装要的条件，不合就当场拒绝，一个字节也不收，手机上什么也不留：电量不到 20% 又没在充电（「the battery is at 15% and not charging: an install needs 20% or the charger」），槽的状态所在的文件系统不到 4 MiB 可用（「not enough space for the slots' state in /var/lib/slots: 1.0 MB free, about 4.0 MB needed」，[25](25-system-update.md) §0），数据分区放下这个包以后剩不到 32 MB（「not enough space on the phone: … MB free, … MB needed and 32 MB kept」）；收完、装之前前两条再查一次。电量和槽的状态这两条 2026-12-14 加的（`TestDevUpdateLowBattery`、`TestDevUpdateNoSpace`，旧代码上失败；数据分区那一条以前就有），**未上真机**；电量和设置里自己点的安装一样跟着线（[28](28-battery.md) §11）：接着电脑的数据线就算在充电，所以充电器报插没插线的手机上（6T、QCM6490 的三台）这一条实际上不会拒绝旁加载。RAUC 按镜像的密钥环验签、查是不是这台机器的，没签名或签错的拒装，电脑上看到 RAUC 的原话；装进另一个槽，重启后试运行，起不来健康就退回原来的槽；版本号由 `rauc info` 读出时照常记下，等结果交更新服务器的报告（[25](25-system-update.md)）；进度一行行回给电脑；装完包就删掉；一次只收一个：从手机答应到这次请求的最后答复之间，又来的 `kario device update` 当场拒绝（「an update is being received from the computer」），不碰前一个的包，传到一半断了的（电脑走了，或门禁关了：拔线时手机上的 SSH 会话不会自己断，所以收包时 Shell 每秒查一次门禁）就此结束，不挡后来的 |
| 重启 | `reboot` 走 systemd（`systemctl reboot --reboot-argument=bootloader\|recovery`），等着的系统更新照设置里那样重启进去；开发机不重启 |
| 问题报告不含私人数据 | `bugreport` 是一个 zip：版本、`sku.json`、应用列表、崩溃记录（不带应用的日志尾巴）、问题报告（`reports.json`，[40](40-testing.md) §13）、Shell 和渲染器的日志、systemd 的日志（开发机上是服务的日志）、`dmesg`、RAUC 的状态、上一次启动怎么结束的和内核 pstore 留下的最近几次启动的日志（`restarts/`，[17](17-app-sandbox.md) §5.2）；短信和聊天内容、通讯录、照片和文件、各种密钥、Wi-Fi 密码、账号令牌、应用的数据和应用自己的日志都不在里面，zip 里的 README.txt 写明 |

验证：`devctl`、`phone-dev`、Shell 一端在开发机上有单元测试（`shell` 的 `TestDevLink`：开发者模式关、没信任、文件传输、设备上不是数据线来的会话都拒绝，信任后装、看日志、跟随中拔线就停、重启、重新载入、卸载，系统应用拒绝；`TestDevLinkRefusesBeforeThePackage`：装应用时 Shell 先答应了才传包，拒绝在包发出去以前到，8 MB 的包也不会写到一半断管（先确认过旧的「请求后面直接跟包」会这样失败，开发机自测也偶尔这样失败过）；`cmd/kario` 的 `TestDevice`：假的 ssh 和假的手机）；开发机自测「开发者模式：电脑经信任过的数据线……」✓（`phone-dev` 直接跑，没有 SSH）。模拟器上经真的 SSH（电脑一端在自己的网络命名空间里用 dropbear 的 `dbclient`）的用例「开发者模式在模拟器上：……」QEMU 上 ✓（2026-11-15；头一回卡在地址的逐字比较上，见上表「只从信任过的数据线来」；2026-12-13 起以开发者账户登录，开发镜像和 `product.yml` 编的镜像上 QEMU 都 ✓，§4.2）；真电脑上的 OpenSSH 对着真机**未上真机**。

对着系统的工具：`devctl` 的 `TestCheck`、`TestCallBinary`、`TestCallSave`（存在手机上时回答路径，后面没有字节）、`TestCallBodyAndProgress`、`TestCallForward`；`programs/devcmd` 的 `TestSave`（`-save` 和终端上存在手机上，管道上照旧给字节）；`shell` 的 `TestDevConsoleBringup`（bring-up 镜像上 root 关着开发者模式截屏、要问题报告、存进开发者目录，别的工具、别的用户、没有 `phone-bringup` 的镜像都拒绝；旧代码上失败，就是报告 017 的「developer mode is off」）、`TestDevToolsGate`（每个工具都过同一道门禁）、`TestDevInjectedKeys`（信任对话框和键盘锁拒绝注入的按键，取消可以，人自己按的照常，状态栏的提示）、`TestDevInjectedParentalPIN`（家长 PIN 码的界面：注入的数字和 OK 被拒，电脑上报「a PIN entry」，什么都没变；手机自己的按键照常输、照常确认，注入的取消可以；旧代码上失败）、`TestDevTypedText`、`TestDevPushPull`（开发者目录、开发者模式装的应用的数据；别处、`..`、系统应用、商店应用都拒绝；传一半断了不留文件）、`TestDevSyslog`（开发机上服务的日志和 Shell 的日志，应用的日志不给，`-u`、`-n`；设备上给 journalctl 的参数；跟随中关掉开发者模式就停）、`TestDevForward`（防火墙不放行 22 时拒绝，关掉开发者模式转发就断，电脑走了也断）、`TestDevReboot`、`TestDevRebootAsksTheBootloader`（真的 `phone-bootctl` 和假的 `misc`：`recovery`、`bootloader` 在回答以前写进命令，普通的重启不碰；没有 `misc` 时拒绝、不重启；旧代码上失败）、`TestDevUpdate`（进度、装进的槽，没签名的被 RAUC 拒，包不留在手机上）、`TestDevUpdateOneAtATime`（第一个还在收时第二个被拒，第一个装上的是它自己的字节，之后的照收；先确认过没有这个标记时第二个也被收下）、`TestDevUpdateCutShort`（传到一半电脑走了或拔线：什么也不留，下一个照收）、`TestDevScreenshot`（假渲染器：截图那一帧里没有配对码、付款提示，浮层换成安全图；家长 PIN 码和防盗锁的界面也遮住，这两条旧代码上失败；整页的安全画面只剩状态栏，没有标题、软键、提示条、菜单，这个渲染器不认 `secure` 也一样；没有这个标记的页面原样交过去）、`TestDevBugreport`（应用的日志和崩溃记录里的日志尾巴不进报告）；`cmd/kario` 的 `TestDeviceTools`、`TestRemoteWord`（远端命令行里的引号）。开发机自测的四个用例 ✓：按键打字、推拉文件、问题报告和系统日志和旁加载更新（模拟的 A/B 手机）、截屏（要像素渲染器，用 phone-paint 跑过）；支付示例那一部分里另有一条截账单页（整页的安全画面）的，也要像素渲染器，用 phone-paint 跑过（2026-12-08）。模拟器上经真的 SSH 推拉文件、按键、看 systemd 的日志、端口转发的用例（`dev-forward`：电脑的网络命名空间里 `dbclient -L`，数据真的经 22 端口到手机回环地址上的回显服务再回来，关掉开发者模式时会话当场结束）只在 QEMU 上跑，QEMU 上通过（2026-11-20，见 [13](13-prototype.md)）。关掉开发者模式时会话上还有数据在走（§3 的排空）：`netfw` 的 `TestLinkRules`（排空那条规则只认已有连接、带计数器，没有端口排空时不碰 conntrack），`shell` 的 `TestUSBDrainDone`（安静 3 秒或到 30 秒算完）、`TestUSBFirewallDrains`（关掉后 22 不接新连接、开着的照样进，忙着时不关、安静了或到时限才关，开发者模式再打开、拔线都结束排空，内核不接受这条规则时当场关上；去掉排空先确认过它失败）；`dev-forward` 现在在转发的连接还双向传着数据时关掉开发者模式，QEMU 上 ✓（2026-11-21：新的 SSH 连接被拒，之后开着的会话又回来 53 次回显，电脑关掉转发的连接后 dbclient 当场退出、写着原因，22 对开着的连接 3.7 秒后关上）；同一步在只少了排空的镜像上失败：关掉开发者模式 83 秒后 dbclient 还在，之后一次回显也没回来，手机上有 336 字节没被确认，Shell 那边早已结束了请求。2026-12-13 起电脑以开发者账户登录，关掉开发者模式时开发者账户的会话跟着结束（§4.2：它的进程结束，用户镜像上它的 SSH 服务停下），所以这一步不再要求开着的会话还回显、写着原因，只要新连接被拒、dbclient 退出、22 随后关上；这样改过的一步开发镜像和 `product.yml` 编的镜像上 QEMU 都 ✓（2026-12-13）。真机**未上真机**。

### 4.1 对照安卓：要不要 adb 和 fastboot

adb 要，由 `kario device` 做（下表）；fastboot 那部分 Kario 不另做：Kario 不从头写 bootloader，刷机、解锁 bootloader 用板子上 bootloader 的 fastboot：一加 6T 上是 ABL 自带的（`yocto/fajita-flash.sh` 就是用它刷的，[39](39-oneplus-6t.md)），参考机上是 Kario 从高通公开的源码编、加了自己的规矩的 ABL（[43](43-phone-partitions.md) §8.8，**未实现**），出厂刷机走 ODM 的工具（高通的 EDL，即 9008 下载模式；展锐的下载工具；自己的产品板从开机到产线见 [43](43-phone-partitions.md) §8）。安卓 recovery 做的事大多由 A/B 槽加 RAUC 的回退代替（[25](25-system-update.md)）。

| 安卓 | Kario | 说明 |
|------|-------|------|
| `adb devices`、`adb connect` | 信任过的数据线上的 `10.71.0.1` | 一根线一台手机；`-to` 换地址 |
| `adb install`、`adb uninstall` | `kario device install`、`uninstall` | 开发商店签名，走安装器 |
| `adb shell` | `kario device shell` | 开发者账户 `dev` 的 shell，不是 root（§4.2） |
| `adb push`、`adb pull` | `kario device push`、`pull` | 只到开发者目录和开发者模式装的应用的数据，一次一个文件 |
| `adb shell run-as 应用` | `应用ID:路径` | 只给开发商店签名、开发者模式装的应用 |
| `adb exec-out screencap` | `kario device screenshot` | 安全画面遮住 |
| `adb shell input keyevent`、`input text` | `kario device key`、`type` | 系统的信任对话框和键盘锁不接受 |
| `adb logcat` | `kario device syslog`（系统）、`logs`（一个应用） | |
| `adb forward`、`adb reverse` | `kario device forward`、`reverse` | SSH 的端口转发，挂到门禁关上为止 |
| `adb reboot`、`reboot bootloader`、`reboot recovery` | `kario device reboot [bootloader\|recovery]` | 每块板子不一样，见下 |
| `adb sideload` | `kario device update 包.raucb` | 有 RAUC 的 A/B 槽才行 |
| `adb bugreport` | `kario device bugreport` | 不含私人数据 |
| `adb shell am force-stop`、`am start` | `kario device restart`、`reload` | |
| 调试（JDWP） | `kario dap`（[29](29-app-development.md) §5.5） | |
| `adb root`、`remount`、`disable-verity` | 没有 | 系统分区只读、有 dm-verity；自己编的组件只在解锁的设备上换（设置 › 更多设置 › 解锁设备） |
| `fastboot flash boot`、`userdata` | 板子的 bootloader：6T 上 `fajita-flash.sh flash` | Kario 不从头写 bootloader；参考机的 ABL 是 Kario 编的（[43](43-phone-partitions.md) §8.8） |
| `fastboot boot` | 6T 上 `fajita-flash.sh test` | 只在内存里启动一次 |
| `fastboot flashing unlock`（`oem unlock`） | 板子的 bootloader（6T：`fastboot oem unlock`，[39](39-oneplus-6t.md) §3.3） | Kario 设置里的「设备解锁」是另一回事：清掉应用密钥，好换自己编的系统组件 |
| `fastboot set_active`、`--slot` | RAUC 写另一个槽、设下次启动，phone-ota 试运行、起不来就退回；6T 上由 `phone-qcom-abslot` 标「启动成功」 | 没有单独的命令 |
| EDL（9008）、展锐的下载工具 | ODM 的工具 | 出厂刷机、救砖 |
| recovery：装 OTA、清除数据 | A/B 加 RAUC 的回退；`kario device update`；设置 › 更多设置 › 恢复出厂设置，锁屏上忘了 PIN 码时也能清除（[31](31-lock-and-biometrics.md) §11） | 没有开机时按键进的清除界面（**未实现**）；不经设置的清除由防盗锁管。自己的产品板上补一个救援模式（从存储卡、U 盘或电脑装更新，存日志，清除），设计在 [43](43-phone-partitions.md) §8.4 |

**手机不答时**（2026-12-14，`cmd/kario/devkey.go` 的 `sshLimits`；单元测试 ✓，旧代码上失败；**未上真机**）：以前 `kario device` 不给 ssh 任何时限，线没插、手机关着或睡着（睡着时链路不通，§3）时每个命令都要等 TCP 放弃连接（约两分钟）才开口；会话中途断了线更久：只收不发的 `logs -f` 要等 TCP 保活（Linux 上默认两小时以后）才发现。现在 `kario device` 和 `kario dap`（[29](29-app-development.md) §5.5）给 ssh 加上 `-oConnectTimeout=10 -oServerAliveInterval=15 -oServerAliveCountMax=4`：10 秒连不上就放弃；会话里 15 秒没收到东西就问手机一次，连着 4 次没回音（一分钟多）就结束。ssh 这样放弃时（它说 `Connection timed out`、macOS 上 `Operation timed out`、`Connection to … timed out` 或 `Timeout, server … not responding`），报「the phone does not answer at 10.71.0.1: …」（地址取 `-to` 的主机），提醒查线、开机、唤醒（开发者选项「连着信任的电脑时不休眠」，§4.3）；别的 ssh 失败照旧报「ssh could not reach …」。这三项排在 `-ssh`（`$KARIO_SSH`）自己的选项后面，ssh 对一个选项只取头一个值，所以 `-ssh 'ssh -oConnectTimeout=30'`、`-oServerAliveInterval=0`（不问）照样作数；`~/.ssh/config` 里这三项的设置会被命令行上的盖过，要改就写进 `-ssh`。三项都是 OpenSSH 的选项（和钥匙那几项 `-oIdentitiesOnly=yes` 等一样），`-ssh` 换成别的 ssh 时它认不认**未验证**。变了的一处：熄屏后空着的 `kario device shell` 不算在用链路（[28](28-battery.md) §3），手机照样挂起，以前会话挂着等手机醒，现在一分钟多以后以「the phone does not answer」结束；要一直连着，打开上面那个开发者选项。验证：`cmd/kario` 的 `TestDeviceSSHLimits`（假的 ssh：`logs -f`、`shell`、`forward` 的 ssh 都带这三项，`-ssh`、`$KARIO_SSH` 里的选项排在它们前面；ssh 说上面四种超时时 `reload`、`logs -f`、`shell`、`screenshot` 都报手机不答，`-to` 的主机写在里面，连接被拒照旧报 `ssh could not reach`），旧代码上失败。模拟器上的用例经 dbclient 自己连，不经 `kario device`，不受影响；真电脑上的 OpenSSH 对着真机**未上真机**。

`reboot` 的目标按板子：

- 一加 6T（ABL）：`bootloader` 由内核写进 PMIC（pm8998 的 PON，主线设备树里 bootloader 是 0x2、recovery 是 0x1，要内核的 qcom-pon 重启模式驱动，Nura 的配置里有），ABL 读到后停在 fastboot；`recovery` 让 ABL 按 recovery 方式启动当前槽的 boot 分区，Kario 的启动镜像不分这个，原厂的 ABL 也不加 `kario.rescue=1`，照常进 Kario。**未上真机**（[39](39-oneplus-6t.md) §15.5 第 7 步）。
- 参考机（Kario 的 ABL，[43](43-phone-partitions.md) §8.8）：内核一样写进 PMIC；Kario 的 ABL 把 `recovery` 换成照常起当前槽、命令行加 `kario.rescue=1`，进救援模式（[43](43-phone-partitions.md) §8.4）。ABL 那一边只编过，**未上真机**。
- U-Boot 的板子（bootloader 管槽，`misc` 里有 AOSP 的 `bootloader_message`，系统里有 `phone-bootctl` 的，比如 QEMU 的 U-Boot 盘）：Shell 回答电脑以前先让 `phone-bootctl next-boot recovery`（`bootloader` 时是 `next-boot bootloader`）往 `misc` 里写 `boot-recovery`（`bootonce-bootloader`），`kario_boot` 下次开机读到就清掉，`recovery` 进救援模式，`bootloader` 进 fastboot；写不进（比如没有叫 `misc` 的分区）就把 `phone-bootctl` 的话告诉电脑、不重启。普通的 `reboot` 不碰 `misc`。宿主机测试 ✓（2026-12-12）；`recovery` QEMU 上 ✓（2026-12-12，[43](43-phone-partitions.md) §8.8.4 的 `reboot-recovery`：U-Boot 盘上的系统里跑 `phone-dev reboot recovery`，下一次开机进了救援模式、再下一次照常），`bootloader` QEMU 上**未验证**。
- QEMU（qemuarm64）：没有 bootloader 读这个原因（QEMU 自己加载内核），就是普通的重启。
- 开发机：不重启，报「not a phone」。

还缺的（**未实现**）：Wi-Fi 上调试（`adb tcpip`、`adb pair`：只认数据线）；目录和多个文件的 `push`、`pull`，`adb sync`；录屏（`screenrecord`）；`dumpsys` 那样经 `kario device` 看系统服务的状态（手机上有 `phone-shell --dump`）；开机时的清除界面（recovery 的清除数据，[31](31-lock-and-biometrics.md) §11.2）；解锁的设备上给 root（§4.2）。一加 6T 默认的 userdata 布局没有 RAUC 的 A/B 系统槽（根文件系统是整个 userdata），`update` 在它上面拒绝，系统靠 `fajita-flash.sh` 从 fastboot 刷（A/B 布局 `fajita-flash.sh --layout ab` 有系统槽，**未上真机**，[25](25-system-update.md) §8）；6T 上 `reboot recovery` 进不了救援模式（原厂的 ABL 不认，见上）。截屏的无头渲染器没有面板上那个渲染器的 Landlock 和 seccomp（只是 nobody、没有网络）。

### 4.2 root，还是只给开发者一个普通账号

现在镜像有两种（2026-12-13 起），像安卓的 userdebug 版和 user 版：

- 开发镜像：`make yocto-build`、`make sku` 和 QEMU 上默认编的都是它，带着 dropbear，允许 root 空密码登录（`phone-image.bb` 的 `ssh-server-dropbear`，kas 的 `allow-empty-password empty-root-password allow-root-login`），所以开发者模式下信任过的数据线上 root 照旧登录得了（整机的测试套件、bring-up 用它）；`kario device` 和用户镜像上一样以开发者账户登录（下面）；6T 和 QCM6490 的机型默认还有 bring-up 的手段（`PHONE_BRINGUP`，[39](39-oneplus-6t.md) §7）。安卓的 user 版上 adbd 以 `shell` 用户运行，`adb root` 被拒，只有 userdebug、eng 版才有 root。
- 用户镜像：`make product SKU=<SKU>`。同一个构建，最后加上 `yocto/kas/product.yml`：`PHONE_BRINGUP = "0"`（没有 USB 控制台、数据线上的 bring-up 网卡、调试串口上的登录）、`PHONE_BOOT_LOG = "0"`（屏幕上没有内核的消息）、phone-image 去掉 `ssh-server-dropbear` 和那三个空密码的特性（root 的密码字段成了 `*`，谁也登录不了）、只装 `phone-devssh`（开发者账户专用的 SSH，下面；dropbear 自己的单元不启用，也起不来）、启动命令行去掉 `phone.debug=hold`（`ab-debug.yml`）、`PHONE_FIRMWARE_STRICT = "1"`（2026-12-14 起：镜像里缺协处理器的固件是构建错误，不只是警告，机型没写固件包时也一样；只有 QCM6490 的镜像有这项检查 `phone-fwcheck`，6T 和模拟器的镜像不读它，[24](24-sku-framework.md) §8.1；bitbake 在 local.conf 之后才读机型的配置，机型配置里一句 `PHONE_FIRMWARE_STRICT = "0"` 照样盖过它，所以编完还要看这项检查的结论，下面）。kas 按名字的顺序写 local.conf 的各段，它的 `zzzz-product` 排在别的叠加配置（最后的是 SKU 的 `zzz-sku`）后面，前面写了什么都盖得住。编完像 `make sku` 那样收固件包（板子有的话），再由 `tools/productcheck.py` 逐项查、打出每一项查了什么，有一项不过 make 就失败：镜像的包清单里有 `phone-bringup`（或它的哪个包）、openssh-sshd、名字以 `-demo` 结尾的包（2026-12-14 起：DEMO 占位的交付编出来的，厂商的文件还没交来时的替身；只看名字的后缀，[24](24-sku-framework.md) §8），或者有 dropbear 却没有 `phone-devssh`；镜像的 `/etc/passwd`、`/etc/shadow` 里有没密码的账号，或者 root、`dev` 有密码（用 e2fsprogs 的 debugfs 读部署出来的 ext4）；SSH（读镜像里 systemd 的单元、它们的 drop-in 和 `/etc/default/dropbear`）：有单元跑 openssh 的 sshd，跑 dropbear 的不带 `-w`（root 能登录）、不带 `-s`（密码能登录）或带 `-B`（空密码能登录），`phone-devssh@.service` 不是只给开发者账户（`-G dev`）、用的公钥不是 Shell 管的（`-D`）、不只在数据线的地址上听（`-p 10.71.0.1:端口`）、没绑在数据线的网卡上（`-l`），开机就起 SSH 服务（dropbear 自己的单元要屏蔽），镜像里带着公钥（`-D` 的目录里、各账号家目录的 `.ssh/authorized_keys`），没有 uid、gid 都是 2000 的 `dev` 和 `dev` 组，或者 `dev` 在别的组里；系统总线（2026-12-16 起，读镜像里的 `system.conf` 和 `/usr/share/dbus-1/system.d`、`/etc/dbus-1/system.d` 里的策略）：没有 `system.conf`，有总线读不了的策略（不是它认的 XML），或者有策略让谁都能（默认的 context、`at_console`、`*`）或者让开发者账户占一个名字、调一个服务，总线自己的和 systemd 的除外（它们自己查每个调用者），给了哪个服务的用户或组什么都打出来（[17](17-app-sandbox.md) §5.8）；phone-image 的 do_image_qa 日志里没有 `phone-modsig-check: PASS`；内核的 `.config` 里没了 `CONFIG_LOCK_DOWN_KERNEL_FORCE_INTEGRITY=y`（拒绝没签名的模块的是它，[39](39-oneplus-6t.md) §8.3）；有 A/B 布局的板子的固件包里缺 `tools/factorypkg.py` 要刷的文件，或者不是这次构建的；有 `[firmware]` 的板子（协处理器的固件得在镜像里，它的镜像有 `phone-fwcheck`）的 do_image_qa 日志里 `phone-fwcheck` 没过：有它的警告 `WARNING: the image lacks firmware that <树> names:`（缺了文件构建还往下走），它列的末行数出缺的文件（`… N missing`，N 不是 0），或者根本没有它的 `NOTE: phone-fwcheck: the firmware <树> names, and where the image has it:`（没跑）（2026-12-15 起，同固件包算一项）；ABL 查 vbmeta 的板子（Kario 的 ABL，[43](43-phone-partitions.md) §8.8）上，构建出来的 LinuxLoader.efi 里编进去的 AVB 公钥不是这次签名用的（kario-bsp 的 `scripts/abl_check.py --built`）。整机（6T）没有固件包、没有 `[firmware]`，ABL 是原厂的，这两项打成「-」。严格查固件和拒绝 `-demo` 的包（2026-12-14）：`tools/productcheck_test.py` 的 `test_a_placeholder_delivery_is_refused`、`test_the_overlay_makes_the_firmware_check_strict_and_nothing_else` 和 `yocto/fw-check-test.py` 的 `Wiring` 测这两件，没有这次改动的代码上都失败；没有为它编镜像，**未上真机**。看 `phone-fwcheck` 的结论（2026-12-15）：`tools/productcheck_test.py` 的 `test_a_firmware_check_that_warned_is_refused`、`test_a_firmware_check_that_did_not_pass_or_run_is_refused`、`test_a_firmware_check_that_passed_passes`（日志里的行由类自己的函数和 `phone-fw-check.py` 生成），没有这次改动的代码上都失败，6T 那几项照旧；也没有编镜像，**未上真机**。以自己的用户跑的系统服务（[17](17-app-sandbox.md) §5.8）在镜像里打不开它要的套接字、设备节点或总线名时也不过（2026-12-16 起，services 一项：照 `tools/svcaccess.py` 的表读镜像里的单元、udev 规则和系统总线的策略，说出镜像里的文件、它写的什么、服务的用户要什么，kario-bsp 的文件还说 `yocto/kas/phone-fajita.yml` 钉着的提交，板子没有的那一行跳过并说出来），kario-bsp 钉在 pin-57fc099 时 6T 的用户镜像就过不了这一项：uicc 套接字只有 root 连得上（`SocketMode=0600`，没有 `SocketGroup=`）。2026-12-16 钉到 pin-21a0a4f 以后过了：`make product SKU=oneplus-fajita-t9 KASFILE=yocto/kas/phone-fajita.yml VERSION=0.6.0 PRODUCT_DEV=1` 在构建机上没有一行 FAIL，productcheck 过 8 项（uicc 套接字是 `root:phone-telephonyd 0660`），sourcepkg 过 6 项（1938 秒，7204 个任务里 6679 个用共享的 sstate），**未上真机**。查系统总线（2026-12-16）：`tools/productcheck_test.py` 的 `test_a_bus_service_anyone_may_call_is_refused`、`test_the_layers_bus_policies_pass`、`BusOpeningsTest`，没有这次改动的代码上都失败（以前没有这一项）；没有为它编镜像，**未上真机**。最后由 `tools/sourcepkg.py` 在镜像旁边的 `tmp/deploy/release/<机型>/` 里收好许可的材料（两份许可清单和许可文本、GPL 和 LGPL 配方的源码和配方本身、内核的 `.config`）再逐项查，有一项不过 make 同样失败（2026-12-16 起，[24](24-sku-framework.md) §8.5）：`tools/sourcepkg_test.py` 测它（假的清单、假的源码包和镜像），`tools/productcheck_test.py` 的 `test_the_overlay_makes_the_firmware_check_strict_and_nothing_else` 测叠加配置里 archiver 的几行，没有这次改动的代码上都失败；6T 的用户镜像在构建机上编过、查过（`make product SKU=oneplus-fajita-t9`，2026-12-16；模拟器的用 `make -i product SKU=qemu-t9`，productcheck 不收它的镜像），**未上真机**。收配方本身、按名字不收 linux-firmware（2026-12-16，[24](24-sku-framework.md) §8.5）：`tools/sourcepkg_test.py` 的 `test_a_recipe_without_the_archive_of_its_recipe_fails`、`test_an_archive_of_a_recipe_taken_out_of_the_tar_or_without_its_recipe_fails`、`test_the_recipe_of_a_closed_recipe_in_an_archive_of_a_recipe_fails`、`test_linux_firmware_is_left_out_by_name`、`test_a_gpl_package_of_a_recipe_left_out_by_name_fails` 和 `test_the_class_packs_every_recipe_include_and_class_of_a_layer_but_its_configuration`，没有这次改动的代码上都失败；6T 和模拟器的用户镜像在构建机上重新编过、查过，**未上真机**。收配方本身、按名字不收 linux-firmware（2026-12-16，[24](24-sku-framework.md) §8.5）：`tools/sourcepkg_test.py` 的 `test_a_recipe_without_the_archive_of_its_recipe_fails`、`test_an_archive_of_a_recipe_taken_out_of_the_tar_or_without_its_recipe_fails`、`test_the_recipe_of_a_closed_recipe_in_an_archive_of_a_recipe_fails`、`test_linux_firmware_is_left_out_by_name`、`test_a_gpl_package_of_a_recipe_left_out_by_name_fails` 和 `test_the_class_packs_every_recipe_include_and_class_of_a_layer_but_its_configuration`，没有这次改动的代码上都失败；6T 和模拟器的用户镜像在构建机上重新编过、查过，**未上真机**。

用户镜像上用不了的：USB 控制台、`ssh root@172.16.42.1`、经它取截屏和问题报告（[39](39-oneplus-6t.md) §7）；整机的测试套件（`tools/phone-chroot/kario-phone.sh --whole` 的自测、像素、性能、收集，以 root 走 SSH，[39](39-oneplus-6t.md) §13.5），所以测试用同一份源码的开发镜像；屏幕上的开机日志（加 `boot-log.yml` 也没有）。`kario device` 的工具（§4）照样能用：开发者模式下、信任过的数据线上、手机上的人允许过这台电脑以后，以开发者账户。6T 的 `yocto/fajita-flash.sh` 刷完的提示两种镜像都说到（2026-12-14 起；它看不出刷的是哪种）：开发镜像以 root 经 bring-up 的 USB 网络跑整机测试，用户镜像要测就测同一个提交的开发镜像，用户镜像上用 `kario device` 以开发者账户登录。

发布的版本号（2026-12-16 起；6T 2026-12-28 的发布要它）：`make product SKU=<SKU> VERSION=0.6.0`（`make yocto-build VERSION=` 也认，`make product` 经它编）。make 先查 `VERSION`（`tools/version-conf.py`），过了才往下走：一到三个数，每个最多三位、不以 0 开头（单独一个 0 可以），用点隔开，后面可以跟 `-rcN`（`0.6.0`、`0.6.0-rc1`）；别的都拒绝，说清要什么样的，什么都不写。RAUC 读到多于三个数的 `min-bundle-version` 就起不来，phone-avb 的回滚序号只算三个数、每个不过 999，所以只收这些。然后写 `yocto/kas/generated/version.yml`（和 `sku.yml`、`src.yml` 一样不进 git）：`PHONE_VERSION = "0.6.0"`，排在 kas 文件的最后。不给 `VERSION` 或给空的，什么都不变；只认命令行上的，环境变量里的 `VERSION` 不算；内部工作区（kario-internal，`KAS_KARIO=/kario`）的 `make release` 自己写这个叠加配置，它的 `VERSION` 也会传到这里的 make，这里不再加。`PHONE_VERSION` 改的东西，两种镜像都有的：phone-fw 链接进 Shell 的 `shell.SystemVersion`（`-X`），也就是设置 › 关于本机的版本、系统更新页的「当前版本」（在线更新只要比它新的版本）、问题报告、兼容性报告、健康记录、MTP 报的设备版本和定位服务的 User-Agent；os-release 的 `IMAGE_VERSION`（`yocto/meta-phone/recipes-core/os-release/os-release.bbappend`；空的不写，开发镜像的 os-release 照旧）。`productcheck.py` 的第一项 `version` 从镜像的 `/usr/lib/os-release` 读它：给了 `VERSION`，镜像带的不是它就失败；不给，打出镜像带的版本号，开发构建的打「none」。只在有它们的镜像上：phone-avb 的回滚序号（`0.6.0` 是 6000，候选版和正式版一样）和 RAUC 的 `min-bundle-version=0.6.0`（比它旧的更新包不装）。QEMU 的镜像有这两样；6T 的 userdata 布局没有 rauc 和 phone-avb，分区和刷法都不变。更新包 `phone-bundle` 的版本号也取它，`make product` 不编更新包。候选版按文本比：`-rc10` 排在 `-rc9` 前面（手机上 `shell/update.go` 的 `versionNewer` 和 RAUC 都这样），候选版多于九个时要留意。QEMU 的 A/B 构建只部署槽的镜像 `.ext4.verity`（同一个文件系统，后面接着哈希树），没有 `.ext4` 时 `productcheck.py` 读它。验证（2026-12-16，构建机）：`tools/version_conf_test.py`（生成的叠加配置；拒绝的 28 种，什么都不写；收下的每个版本号，phone-avb 的回滚序号、Shell 的 `releaseVersion` 和 RAUC 的格式都认；make 的接线：带 `VERSION` 时先查、kas 那行最后是 `version.yml`、`productcheck.py` 拿到 `--version`，不带、给空的、只在环境变量里、内部工作区调用时都不变，拒绝时 make 失败）和 `tools/productcheck_test.py` 的 `test_the_version_asked_is_the_one_the_image_carries`、`test_another_version_or_none_is_refused`、`test_the_slot_image_is_read_where_there_is_no_plain_ext4`，没有这次改动的代码上都失败。6T 的用户镜像 `make product SKU=oneplus-fajita-t9 KASFILE=yocto/kas/phone-fajita.yml VERSION=0.6.0` 编过，`productcheck.py` 六项都过（`version: 0.6.0, as asked`），镜像的 os-release 有 `IMAGE_VERSION="0.6.0"`，Shell 链接时 `SystemVersion=0.6.0`，镜像里没有 rauc、phone-ota、phone-avb，部署出来的没有 vbmeta。模拟器的用户镜像（`make product VERSION=0.6.0`，qemu-t9）：同样的 os-release 和 `SystemVersion`，vbmeta 的回滚序号 6000，RAUC 的 `system.conf` 有 `min-bundle-version=0.6.0`；自测「关于本机」那个用例在它上面过了，设置 › 我的设备里「关于本机」下面写着「Kario 0.6.0」（截屏）；`productcheck.py --version 0.5.0` 失败。`make product VERSION=0.6.0.1` 在 `version-conf` 就停了，什么都没编。模拟器的 `make product` 照旧有两项不过，和版本号无关：固件包要的 `.abboot` 模拟器的构建不部署，模拟器的镜像里有 `phone-bringup-network`。**未上真机**。

当发布版查（2026-12-16 起）：`make product` 跑 `productcheck.py --release`，在上面那些之后多查四项，一项一行；`make product PRODUCT_DEV=1` 不查这四项（只认命令行上的：环境变量里的会让每次构建都不查），是工程版，最后一行末尾写着 `; an engineering build (not checked as a release: no --release)`。`keys`：镜像里 RAUC 的钥匙环（`system.conf` 的 `[keyring]`，先 `/etc/rauc/` 后 `/usr/lib/rauc/`）、内核的模块签名证书（`certs/signing_key.x509`，kernel.bbclass 把它留在 `kernel-build-artifacts` 里内核的 `.config` 旁边）、部署出来的每个 vbmeta 镜像（`.vbmeta`、`.vbmeta_system`）的签名公钥，有一个是开发用的就不过：主题里有「(development)」，或者公钥 DER 的 SHA-256 是 `yocto/ota-keys.sh` 生成过的，它现在把生成的都列在 `OTAKEYS` 里的 `development-keys.txt`（别的办法放进去的钥，比如产品的，留着、不列；2026-12-16 以前的目录没有这份清单，它的 AVB 钥认不出来，这一行会说）；没有模块证书、读不了的 vbmeta、没有钥匙环也不过。`rollback`：有 RAUC 的镜像，`system.conf` 里没有 `min-bundle-version` 就不过（没用 `make product VERSION=` 编：拒绝，不在这里补），和 `--version` 不一样也不过；没有 RAUC 的镜像（6T）打「-」。`cloud`：`phone-storesrv` 或 `phone-pushgw` 开机就起（启用了，或者镜像里别的单元要它），却没有产品层给的 `/usr/share/phone/services/store` 或 `/push`（[11](11-platform-architecture.md) §15 的 `PHONE_SERVICES`），或者没有对那个文件的 `ConditionPathExists=!`，就不过；屏蔽了、镜像里没有的都过。`examples`：示例应用的服务器（`phone-chatsrv`）开机就起就不过。聊天示例的服务器现在自成一个包 `phone-fw-chatsrv`（程序、它的单元和 Shell 的 drop-in `phone-display.service.d/phone-chatsrv.conf`，这个 drop-in 要它、把它的地址 `PHONE_CHAT_SERVER` 交给聊天示例），phone-fw 只推荐它：开发镜像装它，`product.yml` 不要它（`BAD_RECOMMENDATIONS`），用户镜像上聊天示例自己扮那个机器人。它的单元还是 root（要往支付示例自己的 0700 目录里写 `merchants.json`），能力只留 `CAP_DAC_OVERRIDE`，加上 `NoNewPrivileges=yes`、`ProtectSystem=full`、`ProtectHome=yes`、`ProtectKernelTunables=yes`；给它自己的用户（`User=`）**没做**。所以 6T 2026-12-28 的发布照现在的计划（替身服务不带 `PHONE_SERVICES`，模块钥是 ota-keys.sh 生成的）过不了 `make product`：要么编成工程版（`PRODUCT_DEV=1`，发布说明里写明），要么给上产品的服务器和模块钥（`PHONE_MODULE_KEY`），由机主定。验证（2026-12-16，构建机）：`tools/productcheck_test.py` 的 `test_a_release_passes`、`test_development_keys_are_refused`、`test_an_image_without_a_rollback_floor_is_refused`、`test_the_stand_ins_without_the_products_servers_are_refused`、`test_an_example_server_is_refused`、`test_without_release_the_build_is_an_engineering_one`（`yocto/ota-keys.sh` 和 openssl 生成的钥，照 avbtool 的布局拼的 vbmeta 镜像）、`test_make_product_checks_a_release_but_with_product_dev`、`test_the_overlay_leaves_out_the_example_server`，以及 `yocto/ota-keys-test.py` 查清单的部分，没有这次改动的代码上都失败；没有为它编镜像，**QEMU 和真机上都没试过**。

机主的决定 5（2026-12-13 19:15）选了 B：用户镜像经非 root 的开发者账户留着开发者通道，只认密钥、要核对过指纹，从不给 root、从不认密码；开发镜像照旧。下面是做出来的（`devctl/devkey.go`、`shell/devkeys.go`、`shell/devssh.go`、`cmd/kario/devkey.go`、`yocto/meta-phone/recipes-phone/phone-devssh/`）。§4 的工具本来都不要 root：`phone-dev` 只连 Shell 的套接字，什么能碰由 Shell 决定。

| 部分 | 做法 |
|------|------|
| 账户 | `dev`，uid、gid 都是 2000（`phone-fw` 的 useradd；`devctl.User`、`devctl.UID`，同安卓的 `shell`），不在别的组里，shell 是 `/bin/sh`，家目录是开发者目录 `/var/lib/phone/dev`（0700，归 `dev`）；没有密码（shadow 里是 `!`）。用户镜像上 root 锁着 |
| 用户镜像上的 SSH | `phone-devssh@<网卡>.service`：`dropbear -F -E -w -s -G dev -D /var/lib/phone/devkeys -p 10.71.0.1:22 -l <网卡>`：不给 root、不认密码、只给 `dev` 组、只认 Shell 管的公钥、只在数据线的地址上听，并用 `SO_BINDTODEVICE` 绑在数据线的网卡上。开机不起；Shell 在开发者模式开着、数据线上的电脑信任过（网络共享）、手机没被 PIN 码锁着时起它，别的时候停（`shell/devssh.go`，经 systemctl；Shell 起来时先停掉以前留下的）；dropbear 自己的 `dropbear.socket`、`dropbear@.service`（在所有地址上听）在用户镜像上屏蔽掉。所以 Wi-Fi、移动数据上没有 22 端口，即便有人把包发给 10.71.0.1；数据线的防火墙也只在开发者模式下放行 22，PIN 码锁着时不放行（§3） |
| 开发镜像上的 SSH | 它自己的 dropbear 照旧（开机就在所有地址上听，root 空密码），多了 `-D /var/lib/phone/devkeys`：`dev` 和用户镜像上一样只认允许过的公钥；root 的公钥也只从那里来，root 的 `~/.ssh/authorized_keys` 不再读 |
| 交换公钥 | 电脑一边，`kario device` 头一回在用户的配置目录里生成 Ed25519 密钥（像 adb 的 `~/.android/adbkey`；`-key`、`$KARIO_DEVICE_KEY` 换别的；没有配置目录、也就是没有 `$HOME` 时不生成，用 ssh 自己的密钥），手机不认这把密钥（ssh 说 `Permission denied (publickey)`）时把公钥（authorized_keys 的一行）经 HTTP POST 交到 `http://10.71.0.1/.kario/devkey`（文件共享的服务，这一条不要共享密码；`phone-usbshared` 只把解析得出的一行交给 Shell），打出它的指纹，等手机回答，允许了再登录一次。手机一边，开发者模式开着、电脑信任过、没锁屏时，Shell 问「允许这台电脑经数据线登录开发者账户吗？」，写出指纹（SHA256，和 `ssh-keygen -l` 的一样）请人和电脑上的比；电脑注入的按键按不了「允许」（§4 表的可信确认）。允许了才写进 `/var/lib/phone/devkeys/authorized_keys`（属 root、0644，目录 0755：dropbear 以 `dev` 读它，要上面的目录只有主人能写），回电脑 200；不允许、2 分钟没人答、拔线、关掉开发者模式、锁屏（锁屏不算拒绝，解锁后再试）都回别的状态和原因。一次只问一个；只收 Ed25519，一行最长 512 字节，注释（设置里显示的名字）64 字节以内，不收选项（`command=` 之类），写回去的是解析出来的，不是收到的原样 |
| 记住、撤销 | 像安卓：允许过的电脑一直记着（最多 16 台，多了去掉最早的）；设置 › 更多设置 › 开发者选项里列出各台的名字（公钥的注释，`kario device` 写的是 `用户@主机`）和指纹，「撤销电脑的访问」（再问一次）全部忘掉；关掉开发者模式也全部忘掉（开机时开发者模式关着也清掉）。忘掉时开发者账户的会话都断：用户镜像上 `phone-devssh@` 重启（它的进程都结束），开发镜像上杀掉 `dev` 的进程；关掉开发者模式时用户镜像上的 SSH 服务停下。PIN 码锁上时一台也不忘：开发者账户的会话照样断，链接一直关到解锁（§4 的表） |
| 套接字 | `dev.sock` 0660、属组 `dev`，Shell 按 `SO_PEERCRED` 只认 Shell 自己的 uid 和 `dev` 的 |
| 工具 | 都经 Shell（§4 表），不用 root；`kario device shell` 是 `dev` 的 shell：能看 `/proc`、跑 `phone-dev`，列不了 `/var/lib/phone`（0711），读不了 Shell 的数据和应用的数据（0700 的目录）。推进开发者目录的文件归 `dev`（在打开着的文件上 chown、chmod：`dev` 在自己的目录里挪名字也换不了它们）；从开发者目录拉文件时，不归 `dev`、链接不止一个的拒绝（`dev` 做的硬链接不能让 Shell 替它读别人的文件；内核也有 `fs.protected_hardlinks=1`） |
| 内存不够时 | `phone-devssh@` 和会话里跑的命令 OOM 分数 500，在应用之后、系统服务之前被杀（[17](17-app-sandbox.md) §5.6） |
| root | 只在解锁的设备上才给（设置 › 更多设置 › 解锁设备，那时应用密钥已经清掉），相当于安卓的 userdebug：**未实现**（`-w` 在 `phone-devssh@.service` 的命令行里，`productcheck.py` 也查它；要另一个只在解锁后才起的单元，这次没做） |

还没定的：dropbear 没有 OpenSSH 的 `PermitOpen`，开发者账户的会话用端口转发（`ssh -L`）能连到手机连得着的任何地址（是 dropbear 去连，不经按应用的防火墙），`kario device forward` 只连回环地址；文件共享的服务（80 端口）只按地址听、没绑在网卡上，交公钥这一条和文件共享一样只靠数据线的防火墙挡着别的网卡（写进公钥还要开发者模式、信任着数据线上的电脑、手机上的人点了「允许」）。

验证：单元测试 ✓，没有这次改动的代码上都失败（新的函数、新的拒绝）：`devctl` 的 `TestParseKey`；`shell` 的 `TestDevLinkAnswersTheDeveloperAccount`（`dev` 的连接答应，别的 uid 拒绝）、`TestDevKeyAllowedOnThePhone`、`TestDevKeyQuestionGoesUnanswered`（拔线、关掉开发者模式、PIN 锁屏、到时都收回问题，各回各的原因，什么都不写；锁着、没信任、开发者模式关着时不问）、`TestDevKeysForgotten`、`TestDevKeysListed`、`TestDevSSHFollowsTheCable`（起停 `phone-devssh@usb0`，撤销时重启）、`TestDevSSHNotOnADevelopmentImage`、`TestDevKeyOfferedThroughTheSharing`、`TestDevPullRefusesAnotherOwnersLink`；`usbshare` 的 `TestAComputerOffersItsKey`（不要密码，只有解析得出的一行到手机）、`TestAKeyOfferCrossesToTheShell`；`cmd/kario` 的 `TestDeviceKey`、`TestDefaultDevKeyNeedsAConfigDir`（没有配置目录时不生成密钥，不放进别人也进得去的临时目录）；`apps/settings` 的 `TestDevOptionsComputers`；`tools/productcheck_test.py` 的 `test_the_developer_accounts_ssh_passes`、`test_a_weaker_ssh_is_refused`（20 种）、`test_root_or_the_developer_account_with_a_password_is_refused`。6T 的用户镜像（`make product SKU=oneplus-fajita-t9 KASFILE=yocto/kas/phone-fajita.yml`）在构建机上编过、`productcheck.py` 五项都过（2026-12-13：root 和 `dev` 锁着，24 个账号都有密码字段，只有 `phone-devssh` 的 dropbear，开机不起 SSH，dropbear 自己的单元屏蔽着，镜像里没有公钥，`dev`（2000）不在别的组里）。模拟器上（2026-12-13，构建机）：开发镜像上「开发者模式在模拟器上」的三个用例（电脑以 `dev` 带允许过的公钥登录）、「开发者账户在模拟器上」「开发镜像在模拟器上照旧」都过；`product.yml` 编的模拟器镜像（SSH 只有 `phone-devssh`，root 锁着）上那三个、「开发者账户在模拟器上」「用户镜像在模拟器上」都过（[13](13-prototype.md) 的这几行）：root 登录不了，密码登录不了（空密码也不行），没交过的、拒绝了的公钥登录不了，允许了的以 `dev` 登录，`dev` 读不了别的应用的数据，撤销后开着的会话断掉、公钥作废；22 端口只在 `10.71.0.1` 上听、绑在数据线的网卡上，开发者模式关着时没人听。**未上真机**。

### 4.3 开发者选项：连着信任的电脑时不休眠（2026-11-29，`shell/stayawake.go`；单元测试 ✓，旧代码失败；**未上真机**）

设置 › 更多设置 › 开发者选项（开发者模式开着时才有这一行，[28](28-battery.md) §4.1）里的「连着信任的电脑时不休眠」（`usb_awake`，默认关）：打开以后，用户信任过的电脑配置着这条链路（控制器 `configured`）时 Shell 不挂起，屏幕照样熄灭；SSH 会话、端口转发、跟着看的日志、文件传输熄屏以后都不断。和安卓开发者选项里的「保持唤醒状态」一样是开发用的，不同的是它看信任的电脑，不看有没有电（看电的是另一个开关「充电时屏幕常亮」，它管屏幕）。

| 规矩 | 做法 |
|------|------|
| 怎么不睡 | Shell 的睡眠决定（`sleepPlan`）多一个醒着的原因 `trusted computer (developer option)`，不持唤醒锁，也不让 CPU 空转；别的醒着的原因、闹钟和 RTC 的唤醒照旧 |
| 什么时候放手 | 拔线：充电器的 uevent 一来 Shell 马上重读控制器（§3「每次插线都问」），没有充电器能说的板子等下一次例行检查（熄屏时 5 秒一次），接着的睡眠决定就挂起；信任结束（共享起不来、总线复位后 15 秒没回来）；关掉开发者模式（两个开发者选项一起关掉，像安卓）；电量低于 15%（回到 20% 又保持，免得在 15% 上来回） |
| 看得见 | 保持着时状态栏写「● 为电脑保持唤醒」（`mid_kind` 是 `awake`，[23](23-renderer-protocol.md)）；开始、结束各记一行日志：`sleep: kept awake for the trusted computer (developer option)`，`sleep: no longer kept awake for the computer (the computer is gone)`（或 `battery at 14%, below 15%`、`option off`、`developer mode off`）；开关记 `developer option usb_awake on`、`off` |
| 机型 | 不看机型：九宫格、全键盘、横屏全键盘、触屏、翻盖都一样（翻盖合着时照样不睡） |

不开它时信任的电脑只在用着链路时不让手机睡（§3）。机主 2026-11-29 报告过旧规则（信任、配置着就不睡）在 6T 上没挡住挂起，原因没查明；这个开关用的是同一个条件，要在 6T 上验（[45](45-6t-checklist.md) §14.44）。

## 5. 测试

| 用例 | 在哪 | 测什么 |
|------|------|--------|
| 熄屏后连着电脑睡不睡 | `shell` 单元测试 `TestUSBAwakeOption`、`TestTrustedComputerAwakeOnlyWhileInUse` | 开发者选项（§4.3）：没开发者模式设不上；信任的电脑连着、熄屏、链路空着时不挂起，状态栏和日志；电量 14% 放手、19% 还放着、20% 又保持；拔线后下一次决定就挂起；信任结束也挂起；关掉开发者模式时选项跟着关、记日志。不开它时（§3）：电脑插着没在用就挂起；共享助手的 I/O 计数动了、读不到、开发者请求在跑或刚结束时醒着，过一分钟挂起。旧代码上两个都失败（没有这个设置；空闲的电脑也一直不让睡） |
| 开发者选项「连着信任的电脑时不休眠」 | 自测（`shell/selftest.script`），开发机上模拟的线和模拟的挂起 ✓（2026-11-29），模拟器上 dummy_hcd **还没跑过** | 打开后插线、信任，状态栏「● 为电脑保持唤醒」，熄屏后醒着的原因是 `trusted computer (developer option)`；拔线后 15 秒内挂起；关掉它再信任，电脑没在用，照样挂起 |
| USB 连接电脑 | 自测（`shell/selftest.script`），开发机上用模拟的线，模拟器上用 dummy_hcd | 插线 → 问信任 → 信任 → 通知里有密码 → 电脑拿到照片列表、往「文件」里放一个文件、读回来 → 拔线 → 提示停止 → 电脑连不上。模拟器上电脑一侧（cdc_ncm 的网卡）放进一个单独的网络命名空间，插线后就在那里打开（像电脑的网络管理器那样：要在手机这一端信任后打开之前开着，usbnet 在打开的过程中收到的连接通知会丢，链路就一直没有载波），从手机的 DHCP 拿地址，请求真的走过 USB 链路 |
| 鼠标、键盘插拔 | `make yocto-gui`：开机后经 QEMU 监视器插上 USB 鼠标、键盘（`device_add`），再拔掉 | 渲染器认出后插上的设备（控制台上的 `PHONE-GUI-INPUT`）；鼠标左键、滚轮各让画面变一次；拔掉后渲染器看到它们走了 |
| 手机当主机：认设备、算电流、口的角色 | `hal/usbhost` 单元测试 | 描述符：键盘、鼠标、键盘加存储的复合设备、第二个配置里藏着的存储、集线器、USB 3 的 bMaxPower 单位、截断的描述符报错；假的 sysfs 里列设备、总线（dummy_hcd、拦着的）、拦下和放行；电流只算放行的、自供电集线器后面的不算；Type-C 口和 `usb_role` 的角色、谁给 VBUS |
| 手机当主机：Shell 怎么决定 | `shell` 单元测试 | 键盘、鼠标放行；预算外的不放行、拔掉别的以后放行；U 盘先拦着、问了允许才放行，不允许就一直不放；锁着时插上的 U 盘等解锁才问；键盘加存储当存储问；只拦板子写的那个控制器下的总线，dummy_hcd 不拦；扩展坞供电、3 秒内没有主机时换一次数据角色，电脑插着时不换 |
| 锁着时插上的键盘 | `shell` 单元测试（`TestKeyboardPluggedInLockedTypesOnlyThePIN`、`…UnderTheKeypadLock`），phone-paint 单元测试（按键带设备号、USB 和蓝牙算谁都插得上的总线） | PIN 码键盘上只能输数字、退格、Enter、Esc，拨号键、`#`、Tab、字母、电源键都丢掉，提示一次；锁之前插着的、机身的照常；解锁后不再限制；键盘锁下只能按解锁的键；蓝牙的一样；不给编号的渲染器什么都不限。去掉限制先确认过第一个测试失败（拨号键打开了 PIN 码键盘） |
| 锁着时插上的鼠标、触摸屏 | `shell` 单元测试（`TestHeldBackToastNamesTheDevice`、`TestTouchscreenPluggedInLockedTouchesNothing`），phone-paint 单元测试（`each_touchscreens_finger_is_its_own`：触摸带触摸屏的编号，另一个触摸屏的手指落下、抬起不吞掉这一个的移动和抬起，回放的手指不带编号） | 鼠标被拦时提示说鼠标；键盘和鼠标一起被拦只提示一次，说「输入设备」；锁着时插上的触摸屏点外面返回关不掉 PIN 码键盘，夹在机身触摸屏的一次点按当中也不打断它，机身的、不带编号的触摸照常；解锁后它能用；两个触摸屏时另一个的移动、抬起不动这一个的手指。两个 Go 测试在改之前的代码上确认过失败（鼠标的提示说键盘、键盘加鼠标提示两次；USB 触摸屏的返回关掉了 PIN 码键盘） |
| `[usb]` | `tools/sku_test.py`，`shell` 的 `TestSKUUSB`（Shell 读 `sku.json` 时也拒绝范围外的电流） | 默认值、`sku.json` 里的 `usb`、各种报错（不认识的键、不是布尔、电流超范围、控制器名字不对、没有 `host` 却写了别的）；Shell 的 `SKUUSB` 的 JSON 名字和上限与 `tools/sku.py` 一致 |
| USB 键盘、鼠标插到手机上 | 自测，只在模拟器上跑（`require-usb-plug`），**还没跑过** | 主机经 QMP 往 QEMU 的 xHCI 上插 `usb-kbd`、`usb-mouse`（`usb-plug` 步骤、`yocto/qemu-buttons.py`，`yocto/qemu-buttons-test.py` 测了请求和 `device_add`、`device_del`），Shell 认出键盘、鼠标、放行，拔掉后放下，待机界面不动 |
| 文件共享服务 | `usbshare` 单元测试 | 密码、错 10 次锁住、列表、下载、WebDAV PROPFIND、只读文件夹拒绝写入、浏览器上传（Windows 路径只留文件名）、出库路径；按显示名的网址、文件夹里的文件夹（`MKCOL`、`PUT`、`PROPFIND`、上传整个文件夹、想出文件夹的路径只留文件名）、超过文件夹上限的文件拒收（413，不会截断着存下） |
| 往 `Music` 里拷专辑文件夹 | 自测（「音乐：电脑经 USB……」），开发机 ✓ | 电脑看到 `Music` 和 `Photos`；往「Music/电脑拷来的专辑/」里放一个歌词文件，文件夹出现在列表里，按 `Music` 和小写 `music` 的网址都读得回来 |
| 共享分成两个进程 | `usbshare` 单元测试 | Shell 一端和助手一端经真的 socketpair：列表、下载（只读 fd）、上传（管道）、`MKCOL`、上传整个文件夹；超过上限的 413（说了长度和没说长度两种），刚好等于上限的收下；不是只读打开的文件不交出去；扮演越界助手（`usbshare.Misbehave`）的每个请求都被拒绝，什么也没存下；Shell 一端关掉后助手一端结束 |
| 共享助手的沙箱 | `sandbox`、`programs/usbshared` 单元测试 | 子进程里施加 `DescriptorsOnly`：按路径打开、新建、删除，建套接字、连 Unix 套接字，exec、ptrace 都是 EPERM，继承的管道照样读、继承的监听套接字照样 accept；真的启动 phone-usbshared：它报告的沙箱层、探测结果，经它下载、上传、413，Shell 一端关掉后它以 0 退出 |
| 共享在单独的沙箱进程里 | 自测（「USB 文件共享在单独的沙箱进程里……」），开发机 ✓，模拟器 ✓ | 信任后助手的沙箱层和探测（打不开文件、建不了套接字、运行不了程序；设备上还要求独立 uid、没有能力、命名空间、内核有的话 Landlock）；有 cgroup 时助手在自己的组里，`memory.max`、`memory.swap.max`、`pids.max` 是上面的值（`usb-helper limited`；开发机上没有 cgroup，只记一行日志，组和上限模拟器上 ✓）；扮演越界助手的请求对着真的相册、音乐库、文件库全被拒绝；往「相册」拷一个比上限多 1 KB、不说长度的文件得到 413，也没存下；杀掉助手后 Shell 起一个新的，照常下载、往「音乐」里上传；拔线后助手进程不在了，电脑连不上 |
| Shell 停下时结束助手 | `shell` 单元测试（`TestShutdownEndsHelpers`） | 插着模拟的线、开着共享（网络共享和文件传输两种）时 `Shutdown`：返回时测试进程没有剩下的子进程（按 pid，僵尸也算）；Shell 关掉 socketpair 后自己退出的助手不等满宽限期，不理会的到宽限期满被杀掉，之后都不再重启；在事件循环以外调用（循环卡住时 phone-shell 收到 SIGTERM 就这样）也一样。旧代码上助手一直留着，测试杀掉它后 Shell 还又起一个 |
| PD | `hal/power` 单元测试 | `[PD]` 是快充，电脑的口不是；老驱动的 `USB_PD`；没插电、没电池 |
| USB 设备 | `hal/usbgadget` 单元测试 | configfs 的内容、绑定控制器、MAC 稳定且是本地地址 |
| MTP 协议 | `usbshare/mtp` 单元测试：模拟的数据线，Go 写的发起端 | Windows 的读法：DeviceInfo、存储、属性描述、深度 0 和 1 的属性列表；下载、GetPartialObject 和 GetPartialObject64、正好落在包边界上的大小（零长包）；上传、重名改成「(2)」和随后的事件、Music 里建文件夹、CopyObject；拒绝删除、改名、移动、往 Photos 拷文本、超过上限、说小发大、发得比说的少、错的父对象和存储、关掉会话以后的操作；只读文件夹照样能读，拷文件、建文件夹、复制进去都被拒；4 GB 以上的长度写法；手机上增删文件的事件；类请求（电脑拿到回应、再取消、马上问设备状态，回 OK，不管响应端随后多晚才往下走；旧代码回 Device_Busy）；经真的 socketpair 走 `usbshare.Remote`；缩略图（照片的，视频封面帧出来以前和以后的，文件变了以后再要的，不是 JPEG 的不转交，经 socketpair 的；库没有缩略图时 DeviceInfo 不列、回 Operation_Not_Supported）；SendObjectPropList（上传、只有 Name、建文件夹、64 位大小配长度未知的数据容器、和 SendObjectInfo 一张表里同样的拒绝和码、类型不对的属性和它的序号、不是属性列表的数据）；播放列表（libmtp 的做法和没有 SendObjectPropList 时的做法、文件夹里的、重名、等曲目时改名、空的、各种拒绝、会话结束不留、另一个响应端从文件读回电脑做的和拷进来的 M3U、PLS、Latin-1 的）；这四个操作旧代码回 Operation_Not_Supported、DeviceInfo 里没有（用旧的响应端跑过新测试，都失败） |
| MTP 经 FunctionFS | `usbshare/mtp` 单元测试：SOCK_SEQPACKET 套接字对代替 ep0 到 ep3 | 响应端原样跑在 `FFS()` 上：ep0 一次读到几个事件，Get Device Status，Cancel 带着数据，不认识的请求两个方向都 stall 以后 ep0 照样对得上；几块大的下载和上传、正好落在包边界上的（两个方向的零长包）、分段读，中断端点上的事件；函数被停用后会话结束，电脑再开一个；端点读出错时 `Serve` 返回 |
| MTP 函数 | `hal/usbgadget` 单元测试 | FunctionFS 描述符（三种速度、三个端点、微软 OS 描述符）和字符串的字节；`OpenMTP` 对着代替挂载点的普通文件：configfs 里的函数、ep0 先收描述符再收字符串、端点的顺序和方向，少一个端点就失败；只收 bcdVersion 0x0001 的老 FunctionFS 上重开 ep0、改写它，别的错照样报出；没有 FunctionFS 时错误里写出要的内核选项；configfs 换成 MTP 再换回网卡；Shell 中途退出留下的 MTP 函数由 `Setup` 拿掉 |
| MTP 助手 | `programs/usbshared` 单元测试 | 真的启动 phone-usbshared 的 MTP 模式（模拟的数据线）：沙箱层、探测，经它下载、上传，超过上限、删除被拒，Shell 一端关掉后以 0 退出 |
| 锁着时的文件传输 | `shell` 单元测试 | 有锁屏 PIN 码时 MTP 等解锁才问信任，网络共享也一样（2026-12-16 起；以前锁着也问），各自用自己的话提示先解锁；键盘锁下当场就问 |
| PIN 码锁着时的开发者链接和密码 | `shell` 单元测试（`TestDevLinkClosedUnderThePINLock`、`TestDevLinkClosedBeforeTheFirstUnlock`、`TestUSBTrustWaitsForThePINUnlock`、`TestUSBPasswordNotOnTheLockScreen`），自测（[13](13-prototype.md) 的表里两条：PIN 码锁着时插线，开发机和模拟器上；拿着的 SSH 会话，只在模拟器上） | PIN 码锁着：开发者链接拒绝（直接调和经它的套接字都拒），22 端口关着，`phone-devssh` 停下，开发者账户的会话断掉、公钥留着，锁着时建的数据线防火墙也不放行 22；解锁后全都回来；键盘锁什么也不改；设了 PIN 码的手机开机、lock.json 丢了，第一次解锁以前插上的电脑什么也不问、什么也不开；锁屏上允许显示通知内容时，密码在待机界面的行里和横幅里都不显示（上锁前刚弹出的横幅一上锁就收起），别的应用的内容照样显示，解锁后又显示。旧代码上都失败 |
| 给电脑的缩略图 | `shell`、`usbshare` 单元测试 | Shell 的库：照片的、视频有封面帧以后的、缩略图丢了从照片再做的，都是存着的大小的 JPEG（测试里不知道屏幕，240×240）；Music、Files、不存在的、放错文件夹的没有。两个进程之间：缩略图原样过 socketpair，没有缩略图的文件夹、出文件夹的名字、不认识的文件夹 Shell 一端都拒绝，越界助手的这几个请求也拒绝 |
| 总线复位 | `shell` 单元测试 | 信任后经过 default、addressed 回到 configured，共享不停；还在问要不要信任时复位，问题不撤（先确认过旧代码会撤）；复位中拔线照样停；超过等待时间没回来也停 |
| 文件传输（MTP） | 自测（「USB 文件传输（MTP）……」），开发机 ✓，模拟器 ✓ | 先查内核（`usb-mtp kernel`）；设置 › 更多连接 › USB 的「USB 用于」从菜单选文件传输；信任后五个存储（Photos、Videos、Music、Files、Backups），Windows 式的属性列表，下载、分段读、上传、在 Music 里建文件夹；删除、改名、往 Photos 拷文本、往 Backups 拷不是备份的 `.kbak` 都被拒，文件原样；杀掉助手后电脑重开会话照常；拔线后电脑看不到 MTP 设备 |
| MTP 在模拟器上 | 自测（「USB 文件传输（MTP）在模拟器上……」），只在模拟器上跑，✓ | 经 usbfs 读微软 OS 描述符里的扩展兼容 ID 和接口名，都是「MTP」；文件经 dummy_hcd 真的过线；libmtp 的 mtp-detect 看到微软的扩展，mtp-files 列出、mtp-getfile 拷走电脑刚放进 Files 的文件（镜像里要有 libmtp-bin） |

## 6. 没做的

- PIN 码锁着时关上开发者链接、锁屏上不显示密码（§3、§4）：只有单元测试和自测；模拟器上的用例（拿着的 SSH 会话在上锁时断掉、22 端口关上，解锁后又开）**还没跑过**，**未上真机**。上锁前信任的电脑锁着时照样文件共享；没有像 iOS 的 USB 限制模式那样（最后一次解锁一小时后不再给配件数据），**未实现**。应用不能把自己的通知标成私密或保密（安卓的 `Notification.visibility`）：锁屏上只藏系统的 USB 密码，**未实现**。
- MTP 没在真的 Windows、macOS（Android File Transfer、OpenMTP）、Linux（gvfs、KIO）电脑上试过，**未上真机**；Windows 读属性列表、上传的流程照规范和安卓的做法写成，测试里的发起端是我们自己的；模拟器上另有 libmtp 的工具（✓），Windows 的 MTP 驱动（WPD）、macOS 上的软件没有替身。
- MTP 传到一半取消只在两块数据之间停下（电脑停着不收或不发时，FunctionFS 上卡住的那次读写停不下来），没和 Windows 对过，**未验证**；助手在电脑枚举完之前启动，包大小按高速（512 字节）算，全速电脑**未验证**。手机上的变化最多晚 5 秒才发事件。
- 缩略图、SendObjectPropList、播放列表照规范和 libmtp 的源码写成，只对着我们自己的发起端测过，**未验证**：Windows 资源管理器显示缩略图用的是 GetThumb 还是代表样本属性（RepresentativeSampleData，我们没有，**未实现**）、它和 macOS 的「图像捕捉」信不信 ObjectInfo 里的缩略图大小；Windows Media Player 同步播放列表时发哪些属性、拿 0 字节的 `.pla` 怎么办；libmtp 列播放列表（Rhythmbox 等）只找格式是抽象播放列表的对象，手机存下的是 M3U 文件，多半不会列成播放列表；libmtp 改已有的播放列表手机会拒（手机上的文件不改），它怎么报给用户。libmtp 现在上传会用 SendObjectPropList，模拟器上的 libmtp 用例只读不传，这条路也**未验证**。
- 真机上的 PD 驱动、口的数据角色切换（手机当主机还是设备由口控制器决定，`CONFIG_TYPEC`、`USB_ROLE_SWITCH` 已打开）；扩展坞的 DR_Swap（§2.1）**未上真机**。
- 手机当主机（§2.1）：一加 6T 的内核和设备树还不能当主机（[39](39-oneplus-6t.md)），所以哪台手机上都**未上真机**；U 盘放行以后挂载、在「文件」里打开**未实现**；USB-C 耳机和解码器（音频类）当「设备」放行，放音由 audiod 接手（[20](20-audio.md) §12，**未上真机**），网卡等别的类也当「设备」放行，没有专门的处理；锁着时插上的触摸屏（§2.1）只有单元测试：QEMU 的 USB 设备里没有触摸屏（`usb-tablet` 是绝对坐标的鼠标，不带 `INPUT_PROP_DIRECT`），自测里没有用例；机身触摸屏接在 USB 上的板子（现在没有）重启后有 PIN 码时会被当成锁着时插上的，要靠机身的键解锁。
