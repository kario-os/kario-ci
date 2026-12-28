# SKU 框架：一份硬件配置生成一个固件包

> 状态：**原型 ✓**（`sku/`、`tools/sku.py`、`phone-sku` 配方、`make sku`）。两块主线骁龙板（骁龙 662、骁龙 460）上的三个 SKU 都能构建出固件包，**未上真机**；QEMU 的九宫格、全键盘两个 SKU 开机自测通过（57（内部文档） 验证基线）。整机类主板（屏和按键是手机自带的，键盘接 USB 或蓝牙：一加 6 / 6T、红米 Note 4X）和在 Nura 上 chroot 跑我们根文件系统的套件（`tools/phone-chroot/`）是原型：单元测试和演练（dry run）✓；chroot 套件 2026-11-21 第一次在一台一加 6T 上跑（[41](41-design-gaps.md) §11：自测停在第一个失败的用例，`shell-start` 之后手机卡死，**未查明**），2026-11-22、11-23 又跑了几轮（完整自测 183/194）；整机套件 2026-11-24 起在同一台上用（最后一次完整自测是 11-26 的 204/204；11-27 到 11-29 的报告 008、009、011 用了它的 `push`、`setup` 和 `perf`），都记在 [39](39-oneplus-6t.md) §16；之后的改动**未上真机**（§6、§7.4）。KaiOS 手机是从引导开始替换还是对接它的底座，见 §7（调研，**未上真机**）；整机自带键盘的键码表（`[keymap]`，§7.4）和老内核上按探测结果降级（§7.5）：单元测试 ✓，**未上真机**。厂商不能开源的部件（固件、内核模块、用户态程序）放在哪、怎么进镜像、能和什么说话，见 §8（原则和边界；6T 的高通部分在公开的 kario-bsp 里，§8.7.6；私有的 BSP 层仓库和制品库只有 DEMO 占位的第一个例子，还没有真的厂商文件）。两部开放的参考机（全键盘、九宫格，QCM6490）的板子和 SKU 文件见 §9：`check`、`gen` 通过，叠加层合进底板自己的设备树 ✓（kario-bsp 的初稿，2026-12-16 起；以前合进 Fairphone 5 的主线设备树），机型在钉的 kario-bsp 里、`make sku` 出得了固件包（§9.12），硬件**未实现**、**未上真机**。第三部参考机是翻盖（§9.10）：板子、外屏、键盘和 SKU 的文件 ✓，框架新加的外屏（`outer_display`）、合盖开关（`[input] lid`）和 OK 键指纹的检查、`sku.json` 字段、叠加层 ✓（单元测试；叠加层 2026-12-16 起合进翻盖底板的树）；合盖开盖（2026-11-27）、外屏显示什么（Shell，2026-12-14）和 phone-paint 画外屏（2026-12-15）实现了，单元测试和开发机上 ✓，**未上真机**（§9.10.8、§9.10.14）；QEMU 的翻盖 SKU `qemu-flip`（第二个 virtio-gpu 当外屏，uinput 的盖子）2026-12-15 在它的镜像里跑过四个翻盖用例 ✓（§9.10.14）。硬件选型见 61（内部文档），键盘与屏幕见 52（内部文档）。

## 0. 结论

- 每个 SKU 一份配置，只写「哪块主板 + 哪块屏 + 哪个键盘 + 内存档 + 地区 + 产品层」；生成器检查它们彼此对得上，展开成 Yocto 配置、设备树叠加层和运行时的设备描述；`make sku SKU=<名字>` 构建镜像并收集固件包，`sku/skus/` 里的每个 SKU 也自动是一个目标 `make sku-<名字>`（`make skus` 列出全部）。Shell、服务、应用的二进制在所有 SKU 上相同。
- 键码表只有一份（`sku/keys.toml`）：设备树的 `linux,keymap` 由它生成，测试核对 phone-paint 的 evdev 表认识其中每个键码、键码数值和内核头文件一致。它的 `[pc]` 是 PC 键盘（QEMU 的 USB 键盘）上没有九宫格键码的那几个键 phone-paint 读成什么：数字行、小键盘的 `*`、按着 Shift 的 3 是 `#`；键盘是 `usb` 的 SKU，phone-boardprobe 的计划按它找键（[46](46-qcm6490-checklist.md) §1.5），测试核对它和 phone-paint 的表一致。
- 同一块主板的 SKU 共用内核和根文件系统，差别只在设备树叠加层、`sku.json` 和产品层；以后改成开机按板号选叠加层，一个镜像就能覆盖一个主板家族（**未实现**）。
- 厂商不能开源的部件不进任何 git 仓库：每家厂商一个私有的 BSP 仓库（每个产品一个层）只放配方，闭源文件在构建时按地址加校验和从制品库取，只进产品镜像；闭源的用户态部件是单独的、进沙箱的进程，只经 Linux 的标准接口或 Kario 定义的接口说话，Shell 和系统服务不链接闭源的库（§8，大部分**未实现**：私有的层和制品库只有 DEMO 占位的例子）。

## 1. 文件

```
sku/
  keys.toml            按键名 → Linux 键码
  boards/*.toml        主板：Yocto 机型、设备树、基带后端、有无 GPU（`gpu`；phone-paint 默认走不走 GPU：`paint_gpu`，显示设备不能渲染时 GPU 的 render node：`gpu_render`，GPU 就在显示设备上时它的内核驱动：`gpu_driver`，比如 msm，镜像检查按它核对 Mesa 有没有这块 GPU 的驱动，`paint_gpu` 不是 `off` 时两样必须写一样，[42](42-gpu-rendering.md) §3、§4、§5）、模块的接线（设备树标签）、通知灯和背光（[leds]、backlight、keyboard_backlight：内核设备类的名字，hal/）、光线传感器（light_sensor：IIO 设备的名字，或传感器程序给它起的名字）、传感器从哪儿读（sensors：`iio`，默认；`hub`，Kario 以外的传感器程序，§8.6.1）、距离传感器从多少算近（proximity_near：IIO 的原始读数，驱动没给 `in_proximity_nearlevel` 时用）、定位接收机（gnss）、基带的 IMS（ims：替基带开 VoLTE 承载的守护进程）、声卡（[audio]：放音的 PCM，UCM 的放音和通话设置，真机测试时调小哪些混音控件、调到多少，[20](20-audio.md) §10）、实时时钟（[rtc]：能不能设、系统时间是否存成相对它的偏移、唤醒闹钟怎么写，[28](28-battery.md) §6）、温控区（[thermal]：哪些温控区算、算哪一类、用什么阈值，[28](28-battery.md) §12）、硬件看门狗（[watchdog]：systemd 运行时、重启、kexec 时怎么设它，驱动收的最长超时，[28](28-battery.md) §7）、处理器（[cpu] features：它的 `/proc/cpuinfo` 的 Features，镜像检查按它查每个程序用的指令，§2）；分区表（[partitions]：分区名 → 角色、默认布局、谁管 A/B 槽，[43](43-phone-partitions.md)）、开机时谁验 Kario 的 vbmeta（[boot] avb：`initramfs` 或 `bootloader`，[43](43-phone-partitions.md) §2）、用户数据怎么加密（[storage] crypt：fscrypt 策略的标志，`iv_ino_lblk_64` 或 `iv_ino_lblk_32`，只给构建看，[43](43-phone-partitions.md) §11.2）；整机（class = "phone"，§7.4）另有自带的屏（[display]）和键（[input]）、自带键盘的键码表（[keymap]）、设备树根节点的 compatible、要上真机确认的值（unverified）；硬件清单（[[part]]：每个部件的种类、名字、总线、绑定它的主线驱动，在模组的哪条 I2C、SPI、I2S、USB 上（on），§9）、底板围着的模组引出几条这些总线（[module]，§9.2.1）；翻盖的合盖开关（[input] lid：霍尔开关的输入设备名；[wiring] lid_gpio：叠加层给它生成 gpio-keys）和外屏的接线（[wiring] outer_spi、outer_enable、outer_vcom，§9.10）；板子自己的键（[input] keys：keys.toml 的键名，不含电源键，产线的硬件测试按它们，[40](40-testing.md) §10）
  displays/*.toml      屏：面板驱动的 compatible、内核配置、分辨率、DSI 通道数；QEMU 的虚拟屏另可写触摸屏（touchscreen：QEMU 的设备）；可选的总线（bus：dsi / spi）、种类（kind：lcd / oled / memory-lcd / e-paper）、颜色（color：rgb / gray / mono）、有效区的毫米数、DRM 驱动名（drm_driver）、SPI 屏的时钟和片选极性（spi_max_hz、spi_cs_high）、记忆屏 VCOM 的频率范围（vcom_hz）
  keypads/*.toml       键盘：扫描芯片、地址、行列数、矩阵位置 → 按键名、形态（九宫格 / 全键盘）、全键盘的 Fn 层（[fn]：键 → 键帽上的第二个字符）、没有 Ctrl 键时什么当 Ctrl（ctrl = "fn+sym"）、指纹传感器在哪个键里（fingerprint = "ok-key"）和它的感应面、键帽的毫米数（fingerprint_mm、fingerprint_cap_mm）
  products/*.toml      产品层：并进配置层（profile.d）的内容
  skus/*.toml          SKU：以上各取一个，加内存档、地区，可选 rotate（竖屏横装）、外屏（outer_display：displays/ 里的一块）、镜像带不带网页视图（web：WPE WebKit 和 phone-webview，默认不带）、网页用不用 GPU 画（web_gpu：默认跟着板子的 gpu，没有 GPU 的板子不能写 true）、MemTotal 至少多少才开应用的网页（web_min_mb：MB，0 是不管多少都开，不写用 Shell 的默认，§9.10.1）、只给这个 SKU 的配置（[profile]：叠在产品层上，比如一加 6T 的网络定位服务；卖到印度的 SKU 写 `sos_rule = "IN"`，SOS 照印度的规则，[31](31-lock-and-biometrics.md) §14）、电池（[battery]：容量 capacity_mah，目标 use_target_days、standby_target_days，[28](28-battery.md) §13.1）、产线硬件测试的设置（[factory]：失败也不算的检查 optional、内部存储至少多少 GB storage_gb，[40](40-testing.md) §10）
```

现有的 SKU：

| SKU | 主板 | 屏 | 键盘 | 内存 |
|-----|------|----|------|------|
| `qemu-t9`（默认镜像） | QEMU | 虚拟屏 480×640 | QEMU 的 USB 键盘，九宫格形态 | 2 GB |
| `qemu-qwerty` | QEMU | 虚拟屏 640×480 | QEMU 的 USB 键盘，全键盘形态 | 4 GB |
| `qemu-t9-1g` | QEMU | 虚拟屏 480×640 | QEMU 的 USB 键盘，九宫格形态 | 1 GB（低内存压力测试，`make yocto-stress`） |
| `qemu-flip` | QEMU，带盖子（`qemuarm64-flip`：自测在客户机里用 uinput 做出盖子） | 虚拟屏 480×640，外屏是第二块虚拟屏 144×168 | QEMU 的 USB 键盘，九宫格形态 | 2 GB（翻盖的自测，§9.10.14） |
| `kario-t9-sd662-2g` | 骁龙 662（F(x)tec Pro1 X 的主线设备树） | 2.8 寸 480×640（ST7701） | 九宫格 v1（TCA8418，5×5） | 2 GB |
| `kario-t9-sd460-2g` | 骁龙 460（一加 Nord N100 的主线设备树） | 同上 | 同上 | 2 GB |
| `kario-qwerty-sd662-4g` | 骁龙 662 | 同一块屏横装（rotate 90） | 全键盘 v1（TCA8418，8×8） | 4 GB |
| `oneplus-fajita-t9` | 一加 6T（整机，骁龙 845） | 自带的 6.41 寸 1080×2340 AMOLED，按 4.5 倍画 | USB / 蓝牙键盘和手机自带的键，九宫格形态 | 2 GB（手机有 6 / 8 GB） |
| `oneplus-enchilada-t9` | 一加 6（整机，骁龙 845） | 自带的 6.28 寸 1080×2280 AMOLED，4.5 倍 | 同上 | 2 GB |
| `xiaomi-mido-t9` | 红米 Note 4X 高通版（整机，骁龙 625） | 自带的 5.5 寸 1080×1920 LCD，4.5 倍 | 同上 | 2 GB |
| `ref-qwerty-qcm6490-4g` | QCM6490 参考机主板（§9，没有机型，不构建） | 2.8 寸 480×640（ST7701）横装（rotate 90） | 全键盘 v1 | 4 GB |
| `ref-t9-qcm6490-4g` | 同上 | 同一块屏竖装 | 九宫格 v1 | 4 GB |
| `ref-flip-qcm6490-4g` | QCM6490 翻盖参考机主板（§9.10，没有机型，不构建） | 内屏同上竖装；外屏 1.26 寸 144×168 黑白记忆屏（Sharp LS013B7DH05） | 九宫格 v1，OK 键带指纹 | 4 GB |

开发板上「模块接在哪」是评估板的接线位置（键盘的中断脚选一个空闲 GPIO），产品主板的接线来自原理图。

## 2. 生成器检查什么

`tools/sku.py check`（`make test` 的一部分）展开每个 SKU：

- QEMU 主板只配 QEMU 的屏和键盘，真主板只配真的；键盘的形态和 SKU 的形态（`bar-t9` / `bar-qwerty`）一致；屏的分辨率（横装时宽高互换）等于形态的尺寸；内存档合法。
- 键盘矩阵：每个位置在行列范围内、每个键只出现一次、键都在 `keys.toml` 里；必需的键齐全（左右软键、OK、返回、清除、通话、挂断、方向键，九宫格的 0–9 / * / #，全键盘的 26 个字母、空格、Shift）。Fn 层只给矩阵里的字母键和逗号、句号，每个只打一个字符，有 Fn 层就必须有 Fn 键。`ctrl` 写成 `fn+<键>`，两个键都在矩阵里，矩阵里没有 `ctrl` 键（`ctrl` 在 `keys.toml` 里是 `KEY_LEFTCTRL`）。
- 屏和键盘芯片的内核驱动在 kario-qcom 机型的内核配置片段 `phone-qcom.cfg` 里编进去，`=y` 或 `=m`（2026-12-13 起按值算：片段里合法的 `=n` 和 `# CONFIG_... is not set` 都算没有，同一项后写的一行盖过前面的）（板子的机型在本层时）。不管机型在本层还是在给的 BSP 层里（2026-12-14 起），查得到它的内核配置的（同下面的 USB：内核配方的配置片段、BSP 层的 bbappend 给这台机型加的片段，上面盖机型文件的 `PHONE_KERNEL_KCONFIG`），键盘芯片和内屏的驱动都要 `=y`：救援模式的按键和屏幕在 initramfs 里起来，它不加载模块；参考机的 `kario-qcm6490` 就这样查（给了有它的 kario-bsp 时）。外屏的驱动编进内核或编成模块都行（`check_outer_kconfig`，§9.10.13）：根文件系统加载它，编成模块的救援模式在 initramfs 里也加载（2026-12-23，`outer.conf`，§9.11）。机型的内核没有自己的配方、由 BSP 层的 bbappend 配的（oe-core 的 linux-yocto；2026-12-14 起读）：读给的 BSP 层里这个内核的 bbappend 给这台机型（机型名或它的 `MACHINEOVERRIDES`）加的 `file://*.cfg`，次序照 SRC_URI（`+=`、`.=` 在原处，每个 `:append` 在它们后面），同一项后面的片段盖过前面的，和内核契约任务一样（用 `tools/kernel-contract.py` 的 `read_fragments`）；放到别处的（`:prepend`、`:remove`、只带覆盖或整个赋值）报错，不猜。参考机的 `kario-qcm6490` 读的是它的 `linux-yocto_%.bbappend` 的 `phone-qcom.cfg`、`phone-usb-console.cfg`、`phone-qcm6490.cfg`，外屏的 `CONFIG_TINYDRM_SHARP_MEMORY=m` 就在 `phone-qcm6490.cfg` 里。meta-phone 自己的 `linux-yocto_%.bbappend`（kario-qcom 的）不读，内核的基础配置（defconfig）也不读。外屏的选项不在时报错，写出按次序读了哪些片段、哪个片段把它关了；`sku.py check` 打一行 `outer displays checked in their machine's kernel (built in or a module): …`，写出查了的每个 SKU 的外屏选项和设它的片段（pin-21a0a4f 起钉的 kario-bsp 有 `kario-qcm6490`，查的是翻盖：`ref-flip-qcm6490-4g (ls013b7dh05: CONFIG_TINYDRM_SHARP_MEMORY=m in phone-qcm6490.cfg)`；没给它的层时是 `none`）。6T 的内核有自己的配方、没有 bbappend，读的和以前一样。kario-qcom 没写 `PHONE_KERNEL_KCONFIG`，只按 `phone-qcom.cfg` 查：那里内屏 ST7701 是模块（6T 的内核也用这个片段），所以 SM4250、SM6115 两块开发板不要求编进去。
- 板子的 kas 文件（`kas`，2026-12-13 起）：板子的机型没有哪个 kas 文件写着（`machine:`）、由 SKU 的覆盖写的，`kas` 写构建它的那个 `yocto/kas/` 里的文件（参考机：`phone-qcm6490.yml`，§9.12）；要有这个文件、板子要有自己的机型（不是 QEMU 的），文件写了 `machine:` 的话要是板子的机型，不然报错。`make yocto-build SKU=<名字>` 不写 `KASFILE` 时用 `sku.py kasfile <名字>`：板子的 `kas`，没有就用写着板子机型的 kas 文件（6T 的 `phone-fajita.yml`），再没有就用 QEMU 的。
- 通知灯（`[leds] notify`）、手电筒（`[leds] torch`，§9.3.1）、背光（`backlight`）、键盘背光（`keyboard_backlight`）和光线传感器（`light_sensor`）是合法的设备类名字，多色灯的 `notify_color` 每个通道 0–255；`sensors` 是 `iio` 或 `hub`；`proximity_near` 是大于 0 的整数，部件里要有距离传感器。
- 能否从挂起里叫醒（`suspend`）：真机的主板默认能，虚拟的主板（`virtual = true`，模拟器）默认不能，不能的板子从不挂起（[28](28-battery.md) §3）。
- 独立的电源键（`power_key = true`，侧键）：有的板子挂断键不兼当电源键；没有的照诺基亚的做法，挂断键就是电源键（[18](18-nokia-form-factors.md)）：按住打开电源菜单，闹钟响着时按一下稍后提醒。Kario 的九宫格和全键盘产品板（sm6115、sm4250）都写了 `power_key = true`，没写的现在只有 QEMU。每种机型怎么关机见 [18](18-nokia-form-factors.md) §5.1 的「怎么关机」。
- NFC 控制器（`nfc`）：`sim`（模拟器）、`nci:/dev/<节点>`（原始 NCI 设备）或 `netlink`、`netlink:nfc<n>`（内核的 NFC 子系统，只读卡，一加 6T）；不写就是没有 NFC，phone-nfcd 直接退出（[30](30-nfc.md) §8）。只有 `netlink` 的板子，`gen` 在 kas 覆盖里写 `PHONE_SKU_NFC_NETLINK = "1"`，`phone-sku` 就启用 `phone-nfcnetlink.socket`：共用的单元把 nfcd 关在空的网络命名空间里、只给 `AF_UNIX`、一项能力也不给，内核的 NFC 子系统却只在最初的网络命名空间里，命令还要 `CAP_NET_ADMIN`，所以由只带这项能力的小助手 phone-nfcnetlink 替 nfcd 发（2026-12-23 起；以前 `gen` 另写 phone-nfcd 的 systemd drop-in `nfcd-netlink.conf`；§8.4，[17](17-app-sandbox.md) §5.8）。
- eSE 的 SPI（`nfc_ese`，2026-12-15）：`spi:/dev/<节点>`（SN220 的 `/dev/p73`，§9.14.6），要 `nfc` 是 `nci:` 的控制器；phone-nfcd 经它给应用开 `eSE1` 的通道、读它的 ARA-M（[30](30-nfc.md) §6.4，**未上真机**）；模拟的 SKU 不写；udev 规则见 [17](17-app-sandbox.md) §5.8。
- 加速度计（`accelerometer`，2026-12-17）：板子上只能写 `sim` 或不写，`sim` 只给虚拟的主板（模拟器的两块写了），写在真主板上报错。真主板的加速度计是 `[[part]]` 里种类为 `accelerometer` 的部件（参考机的 BMA400），`sensors` 是 `iio` 时 `sku.json` 写 `accelerometer = "iio"`；传感器在传感器程序后面的板子（`hub`）没有它（§8.6.2）。
- 指纹传感器（`fingerprint`）是 `sim` 或 `none`：模拟器写 `sim`，真机在传感器有驱动之前不写（[31](31-lock-and-biometrics.md)）。传感器做在 OK 键上的键盘在键盘配置里写 `fingerprint = "ok-key"`：键帽表面下的面阵传感器，手指放上去就读、不用按；它是 `fingerprint = { at = "ok-key", sensor = "area", read = "touch" }` 的简写，两种写法都行，按下才读（`read = "press"`）、别种传感器、别的位置都拒绝。`tools/sku.py` 要求这个键盘的矩阵里有 OK 键，写进 `sku.json` 的 `fingerprint_at = "ok-key"`；主板的 `fingerprint` 还是后端。phone-keystored 按它只为系统的指纹框给传感器通电、不用来解锁（[31](31-lock-and-biometrics.md) §4.5）；现在只有翻盖参考机的键盘（`t9-fp-v1`，§9.10）写它，开发机上自测用 `fingerprint-at ok-key` 换过去。 真主板上，板子的 `[[part]]` 里要有种类是 `fingerprint` 的部件，键盘还要写传感器的大小：感应面 `fingerprint_mm` 和键帽 `fingerprint_cap_mm`（宽、高的毫米数，感应面要放得进键帽；没有传感器的键盘不能写），不进 `sku.json`。
- 外屏（SKU 的 `outer_display`，§9.10）：屏文件里别的键、`kind`、`color` 不在表里的都报错；外屏要写 `drm_driver`（渲染器按它分出两块屏），不能有触摸屏；QEMU 的板子只配虚拟的外屏，真板子只配真的。真主板上内屏要在 DSI 上、外屏要在 SPI 上（`bus = "spi"`，`spi_max_hz` 必填，不能写 `lanes`），外屏的内核配置要在 `SPI_PANELS` 里（现在只有 Sharp 记忆屏的 `CONFIG_TINYDRM_SHARP_MEMORY`），板子的 `[wiring]` 要有 `outer_spi` 和这块屏要的（记忆屏要 `outer_vcom`：VCOM 信号的 PWM），标签都在设备树里；记忆屏的屏文件要写 `vcom_hz`（数据手册允许的 VCOM 频率，`[最低, 最高]`），`outer_vcom` 的周期（PWM 的第二格，纳秒）要落在里面，DSI 屏不能写。整机（`class = "phone"`）的外屏写在板子的 `[outer_display]` 里，SKU 不能写；不是整机的板子不能有 `[outer_display]`。
- 合盖开关（`[input] lid`）：和声音开关一样，是一个输入设备名（不超过 79 字节、可打印、不含 `|`），不能是按键之一，也不能和声音开关同名；`[input]` 里另外只认 `buttons`、`sound_switch`、板子自己的键 `keys`（`keys.toml` 的键名，各一次，不含 `power`：有没有侧键看 `power_key`）和救援模式的键 `rescue_keys`（下一条），不是整机的板子只能写 `sound_switch`、`lid`、`keys`、`rescue_keys`，别的都报错。`[wiring] lid_gpio`（标签和单元）要有 `[input] lid`，叠加层的 gpio-keys 节点就叫这个名字。
- 救援模式的键（`[input] rescue_keys`，2026-12-05 起；[43](43-phone-partitions.md) §8.4）：开机时一起按住就进救援模式的几个键，`keys.toml` 的键名；不写就是音量下和电源键（`vol-down`、`power`，安卓进 recovery 的那一对，现在每块板子都是）。只有有 `[partitions]` 的板子（A/B 磁盘，救援模式在它的 initramfs 里）能写；每个键要是板子自己的（`[input] keys` 里的，或者 `power_key = true` 的 `power`；QEMU 的板子不查，它的键是测试按的），也要是 `phone-rescue` 认得的键（`cmd/phone-rescue` 的 `keyNames`），至少两个（一个键在口袋里就会被一直按着），各一次。initramfs 读不到这块板子的任何键时写 `rescue_keys = []`，并在旁边写明原因：那就只有 bootloader 的 `kario.rescue=1`、开机计数和验证失败进救援模式。`tools/sku.py` 把它按 `phone-rescue` 的名字写进 `partitions.conf` 的 `rescue_keys=`（`vol-down` 写成 `volumedown`），initramfs 的 `rescue` 脚本只认这些名字，读不懂的一行就照旧用音量下和电源键。
- 定位接收机（`gnss`，`location/`）：`modemmanager`（经 ModemManager 读调制解调器的 GPS，两块骁龙板这样写，**未上真机**）、`nmea:/dev/<节点>[@<波特率>]`（内核 GNSS 子系统的 `/dev/gnssN` 或串口，读 NMEA 0183）、`fifo:<名字>`（Shell 运行目录里的命名管道，第一次有应用要定位时由 Shell 建；QEMU 写 `fifo:gnss.nmea`，自测往里写 NMEA，模拟器上走的也是真的解析路径；交互运行时可以自己写，如 `cat 轨迹.nmea > /run/phone/gnss.nmea`）、`sim`（模拟接收机）。不写就是没有接收机，`location.get` 返回 `this phone has no location receiver`；开发机（没有 SKU 的 id）用模拟接收机，`kario run -sku` 模拟的表里不带它（[22](22-developer-api.md) §4.7）。
- 基带的后端（`modem`，§8.8）：telephonyd 编进的后端之一（`MODEMS`：`sim`、`modemmanager`、`android-radio`，和 `telephonyd/src/backend.cpp` 的一样，`sku_test.py` 核对；`android-radio` 要的 radio relay 只有模拟器的镜像装（phone-halhost，对着假的厂商无线电 HAL，`yocto/kas/radio-qemu.yml` 用它），手机的板子写它就没有基带，§8.9.1），不写是 `sim`；别的值报错（不然手机开机后 telephonyd 退出，没有电话）。
- 基带的 IMS（`ims`，[39](39-oneplus-6t.md) §11.1）：基带自己跑 IMS（VoLTE），要系统替它开 IMS 的承载时，写由谁开；现在只有 `81voltd`（经 QRTR 上 QMI 的 IMS 数据服务收基带的请求，经 ModemManager 开承载），`IMS` 表写着它要的后端，所以要 `modem = "modemmanager"`，别的值都报错。`gen` 在 kas 覆盖里写 `PHONE_IMS`；板子的 Yocto 机器在本层或给的 BSP 层里时（§8.7.1），机器要按 `PHONE_IMS` 装（`oneplus-fajita.conf`：`81voltd` 和按 SIM 卡激活基带配置的 `phone-qcom-pdc`），机器的配置里在 `PHONE_IMS` 以外写着 `81voltd`（不管 SKU 都装）也报错：板子文件是唯一的来源。不写就是基带不要（或者还没人替它开），镜像里没有 81voltd。现在一加 6T 和 QCM6490 的两块参考板（§9）写了（都标在 `unverified` 里）。
- 基带可用的制式（`[modem_modes]`，2026-12-19 起；§9.10.10 第 6 条）：`allowed` 是基带可以驻留、可以用的制式（`2g`、`3g`、`4g`、`5g`，ModemManager 的 MMModemMode；至少一个，各一次），`preferred` 是其中先找的那个（不写就由基带自己选；只有一个制式时不能写：ModemManager 只在另有制式时收首选）；别的键、别的值都报错，要 `modem = "modemmanager"`。`tools/sku.py` 写进 `sku.json` 的 `modem_modes`（`allowed` 按 2G 到 5G 排），telephonyd 在基带每次启用后（开机、关掉飞行模式、基带或 ModemManager 重启后新的基带）用 ModemManager 的 `Modem.SetCurrentModes` 设上，一次；有电话（紧急电话也一样）时等电话结束再设，换制式会让基带离开它驻留的小区。ModemManager 1.24 在基带已经是这些制式时立刻回答，什么也不发；QMI 的基带把它们存在自己那里（永久的系统选择偏好），重启后还在。设不上（ModemManager 拒绝，比如基带不支持这一组）写进日志，基带保持原来的制式，电话照常。不写就不设，基带用它自己的（一加 6T 照旧有 2G，QEMU 不变）。现在 QCM6490 的两块参考板（`qcm6490-ref`、`qcm6490-flip`）写 `allowed = ["4g", "3g"]`、`preferred = "4g"`：LTE 先找，WCDMA 是这个模组唯一的电路域回落（§9.2.3），不要 5G NR（§9.10.10 第 6 条），标在 `unverified` 里，**未上真机**。
- 处理器（`[cpu]`，2026-12-08 起；[47](47-6t-checklist-part1.md) §14.29）：`features` 是板子的 `/proc/cpuinfo` 里 Features 那一行的词（内核的叫法：`asimddp` 是点积，`sve`、`bf16`、`i8mm`、`sha3`、`sm4`……），每个词一次，必须有 `fp`、`asimd`，`files/phone-cpu-check.py` 不认识的词报错；别的键报错。写了的板子，`gen` 在 kas 覆盖里写 `PHONE_CPU_FEATURES` 和 `IMAGE_CLASSES += "phone-cpucheck"`：这块板子的每个镜像在 `do_image_qa` 里用交叉编译的 objdump 反汇编每个 AArch64 程序和共享库（内核模块不查：内核按 CPU 的特性自己选代码），用了列表里没有的扩展就让构建失败（`cpu-features`，在 `ERROR_QA` 里），每个文件写出扩展和前几条指令。认得的扩展：点积（`asimddp`）、SVE、SME、BF16、I8MM、SHA3、SHA512、SM3、SM4、FHM、FCMA、JSCVT、FRINTTS、FlagM、FlagM2、RCpc 的三档、LSE128、指针认证（不在提示空间的那些）、MTE、RNG、MOPS、CSSC、CRC32、AES、PMULL、SHA1、SHA2、RDM、DC CVAP、DC CVADP、SB、WFxT；不查的：LSE 原子操作（GCC 的 outline atomics 让每个按 Armv8.0 编的程序里都有，运行时才选）、LSE2（没有自己的指令）、半精度运算（是基本指令用在半精度寄存器上）、SVE2 单独的（算在 SVE 里）、提示空间的指令（BTI、PACIASP，老核上是空操作）。检查前先用一段已知的指令试 objdump，不认识这些扩展的（binutils 2.41 以前）直接报错，不会漏查；字面量池里的字（Go 的放在函数后面）不算指令（读它的 `ldr` 的地址 objdump 在没有符号的文件里写成 `0x<地址>`，在有符号的文件里（cgo 程序的动态符号）写成 `<地址> <符号+偏移>`，两种都认）；运行时自己按 HWCAP 选代码的文件按表（`KNOWN`：glibc 的 ifunc、libgcc、libatomic、OpenSSL（libcrypto 和 `ossl-modules/` 里的提供者模块，模块按路径认：它们各带一份 OpenSSL 的 CPU 探测）、GnuTLS、FFmpeg 的汇编、dav1d 的汇编（AV1 解码器：点积、I8MM、SVE2 的，2026-12-20 起）、libavif 里编进去的 libyuv（网页视图的 AVIF：点积、I8MM、SVE2、SME 的，按 HWCAP、HWCAP2 选，2026-12-22 起），和 Go 程序里 Go 自己的 SHA3、SHA512 和 gmsm 的 SM3、SM4）只许用表里写的那几种。一加 6T 写了（`fp asimd evtstrm aes pmull sha1 sha2 crc32 atomics fphp asimdhp cpuid asimdrdm lrcpc dcpop`，报告 017b 的 6T 上读的），它的机器用 meta-phone 的 `kryo385` 调优（`tune-kryo385.inc`：`-mcpu=cortex-a75.cortex-a55+nodotprod`，oe-core 的 `cortexa75-cortexa55` 让 GCC 用点积，6T 没有；kario-bsp 的改动在 pin-57fc099 里，kario 2026-12-10 起钉它，018 起的镜像都有）；`make yocto-web-test` 的镜像照 6T 的特性查（`yocto/kas/web-test.yml`）。017b 的根文件系统（1686 个 ELF，242 MB 代码）查一遍 45 秒（4 个 objdump 一起）。`yocto/cpu-check-test.py` 在拼出来的根文件系统上核对每种扩展、按操作数分的（SVE 的 `sdot` 是 SVE 的）、字面量池、`KNOWN` 和 Go、017b 的 libfontconfig 崩溃处那几条指令；有 AArch64 的 objdump 时也用真的跑一遍。
- 声卡（`[audio]`，[20](20-audio.md) §10）：`pcm`（audiod 放媒体的 PCM，`plughw:<卡>,<设备>`）必填；`card`（`hw:<n>`）、`verb`、`device` 是 UCM 的放音设置，`call_verb`、`earpiece`、`earpiece_pcm`、`call_speaker`、`call_speaker_pcm`、`call_mic` 是通话的。照 phone-audiod 的参数检查谁要带上谁（有 `card` 就要 `verb`，有 `call_verb` 就要 `earpiece`，通话的设备要 `call_verb`），PCM 要在 `card` 那张声卡上。板子的 Yocto 机器在本层或给的 BSP 层里时（§8.7.1），机器的 `PHONE_AUDIO_*` 要和 `[audio]` 一个不差（多、少、不同都报错）：板子文件是唯一的来源，整机镜像的 audiod 和 chroot 用的就是同一套值。机型文件 `require`、`include` 的文件也算（2026-12-23 起，§8.7.1）：商务键盘机的机型 require 参考机的 `kario-qcm6490.conf`，`PHONE_AUDIO_*` 是从那里来的；板子没写 `[audio]` 也照样报错。不写就是 audiod 自己找声卡（`--sink auto`）。`ucm`（2026-12-13 起）是板子的 UCM 配置在 `ucm2/` 下的路径（参考机的 `Kario/qcm6490/qcm6490.conf`），要有 `verb`：给的层里有个配方从它的 `files/ucm2/` 装这份配置时，`verb`、`call_verb`、各个设备和 PCM 都要在配置里，给了机型所在的层却没有这份配置也报错（§9.13.3）；不进 `sku.json`、不是机器的变量。`quiet_controls`（`card` 那张声卡的简单混音控件名）和 `quiet_level`（`0%`–`100%`）两个一起写、要有 `card`：真机测试套件跑 `selftest`、`pixel` 前把这些控件调到这个音量，跑完调回原来的值（§6.2）；只给套件（`phone.env`），不进 `sku.json`、不是机器的变量。`call_controls`（2026-12-14 起，混音控件名，要有 `call_verb`）：phone-audiod 每通蜂窝电话开始、结束时把这些控件的值写进日志（[20](20-audio.md) §10 的「上行」），进 `sku.json` 的 `audio`（audiod 从那里读），不是机器的变量；6T 写的是通话的上行那一串，标在 `unverified` 里。`call_mute`（一个混音控件名，要有 `call_mic`）：蜂窝通话静音时 phone-audiod 把它调到最低、取消时还原，麦克风留在通话设置里（[20](20-audio.md) §10 的「静音」）；最低要是静音（−60 dB 以下）的数字增益，不然 audiod 照旧去掉 `call_mic`。进 `sku.json` 的 `audio`，boardprobe 的计划也列它，不是机器的变量；6T 写 `DEC7 Volume`，QCM6490 的两块板子写 `TX_DEC0 Volume`（随 `audio` 标在 `unverified` 里）。`call_mute`（一个混音控件名，要有 `call_mic`）：蜂窝通话静音时 phone-audiod 把它调到最低、取消时还原，麦克风留在通话设置里（[20](20-audio.md) §10 的「静音」）；最低要是静音（−60 dB 以下）的数字增益，不然 audiod 照旧去掉 `call_mic`。进 `sku.json` 的 `audio`，boardprobe 的计划也列它，不是机器的变量；6T 写 `DEC7 Volume`，QCM6490 的两块板子写 `TX_DEC0 Volume`（随 `audio` 标在 `unverified` 里）。`call_mute`（一个混音控件名，要有 `call_mic`）：蜂窝通话静音时 phone-audiod 把它调到最低、取消时还原，麦克风留在通话设置里（[20](20-audio.md) §10 的「静音」）；最低要是静音（−60 dB 以下）的数字增益，不然 audiod 照旧去掉 `call_mic`。进 `sku.json` 的 `audio`，boardprobe 的计划也列它，不是机器的变量；6T 写 `DEC7 Volume`，QCM6490 的两块板子写 `TX_DEC0 Volume`（随 `audio` 标在 `unverified` 里）。`call_mute`（一个混音控件名，要有 `call_mic`）：蜂窝通话静音时 phone-audiod 把它调到最低、取消时还原，麦克风留在通话设置里（[20](20-audio.md) §10 的「静音」）；最低要是静音（−60 dB 以下）的数字增益，不然 audiod 照旧去掉 `call_mic`。进 `sku.json` 的 `audio`，boardprobe 的计划也列它，不是机器的变量；6T 写 `DEC7 Volume`，QCM6490 的两块板子写 `TX_DEC0 Volume`（随 `audio` 标在 `unverified` 里）。`call_mute`（一个混音控件名，要有 `call_mic`）：蜂窝通话静音时 phone-audiod 把它调到最低、取消时还原，麦克风留在通话设置里（[20](20-audio.md) §10 的「静音」）；最低要是静音（−60 dB 以下）的数字增益，不然 audiod 照旧去掉 `call_mic`。进 `sku.json` 的 `audio`，boardprobe 的计划也列它，不是机器的变量；6T 写 `DEC7 Volume`，QCM6490 的两块板子写 `TX_DEC0 Volume`（随 `audio` 标在 `unverified` 里）。`call_mute`（一个混音控件名，要有 `call_mic`）：蜂窝通话静音时 phone-audiod 把它调到最低、取消时还原，麦克风留在通话设置里（[20](20-audio.md) §10 的「静音」）；最低要是静音（−60 dB 以下）的数字增益，不然 audiod 照旧去掉 `call_mic`。进 `sku.json` 的 `audio`，boardprobe 的计划也列它，不是机器的变量；6T 写 `DEC7 Volume`，QCM6490 的两块板子写 `TX_DEC0 Volume`（随 `audio` 标在 `unverified` 里）。
- 硬件看门狗（`[watchdog]`，[28](28-battery.md) §7）：`runtime`、`reboot`、`kexec` 是 systemd 的 `RuntimeWatchdogSec`、`RebootWatchdogSec`、`KExecWatchdogSec`，每个是 `off`、`default`（硬件现有的超时）或时间（`30s`、`2min`、`1h`）；`pretimeout` 是 `RuntimeWatchdogPreSec`（复位前多久驱动的中断来、内核在那里 panic，[28](28-battery.md) §7），`off` 或比 `runtime` 短的时间（`runtime` 得是时间；不比它短的内核不收）；`max_timeout` 是板子的看门狗驱动收的最长超时（秒）：写了它，三个里是时间的（没写的按 systemd 的默认：运行时关、重启 10 分钟、kexec 关）都不能超过它，超过的驱动会以 `EINVAL` 拒绝，systemd 随即解除看门狗。别的键、格式不对的都报错。`gen` 把它写成 systemd 的 `system.conf` drop-in（`watchdog.conf`），没写的板子只有一行注释（照 systemd 自己的）。一加 6T 和 6：`max_timeout = 32`、`runtime = "30s"`、`pretimeout = "10s"`、`reboot = "30s"`（标在 `unverified` 里）；QCM6490 的参考机同样的值（2026-12-14；驱动是 Gunyah 的看门狗，kario-bsp 2026-12-15 补进内核，它没有预超时，§9.3）；QEMU：`max_timeout = 2046`、`runtime = "2min"`（开机自测的机器有 i6300esb）。
- 分区表（`[partitions]`，[43](43-phone-partitions.md) §2）：`slots` 是 `abl`（bootloader 在 `boot_a`、`boot_b` 的 GPT 属性里管槽）、`bootctl`（bootloader 在 `misc` 里 AOSP 的 `bootloader_control` 里管，U-Boot；要一个够大的 `misc`，[43](43-phone-partitions.md) §5）或 `state`（initramfs 在状态分区里管），`layout` 是 `userdata` 或 `ab` 而且是这些分区放得下的，每个分区一个名字和角色（`boot`、`dtbo`、`root`、`data`、`state`、`super`、`vbmeta`、`vbmeta_system`、`misc`、`efs`、`firmware`、`android`、`reserved`；`reserved` 只能是不成对、写着大小的 `metadata`，2026-12-19），加上槽后缀以后不重名，根是一对（有 `super` 的板子上是它里面的逻辑分区，`super = true`，[43](43-phone-partitions.md) §7.2）；禁写名单（`NEVER`：本机独有的数据、bootloader 的状态和固件的分区名，高通、展锐、联发科的）里的分区不能有要写、要擦的角色，`efs` 的必须在名单里；`slots = "state"` 的板子（QEMU）的分区就是 A/B 磁盘的和 RAUC 的槽；`[boot] avb = "bootloader"` 的板子（bootloader 验 Kario 的 `vbmeta`，参考机）A/B 布局写这个槽的 `vbmeta` 和 `vbmeta_system`，别的板子不碰它们。有分区表的板子，`gen` 在 kas 覆盖里写 `PHONE_SLOT_KEEPER`、`PHONE_ROOT_SLOTS`、`PHONE_BOOT_SLOTS`（bootloader 验 `vbmeta` 的板子还有 `PHONE_AVB_SYSTEM`、`PHONE_VBMETA_SLOTS`、`PHONE_VBMETA_SYSTEM_SLOTS`：链式的 `vbmeta_system` 和 RAUC 的子槽，[43](43-phone-partitions.md) §8.8.1、§8.8.3），另写给 initramfs 的 `partitions.conf`；`sku.py partitions <板子> [布局]` 打出刷机脚本读的表；`phone.env` 带上 `KARIO_PARTITIONS`；`sku.py check --partition-xml <板子> <文件>` 把它和方案商的 `partition.xml` 对一遍（[43](43-phone-partitions.md) §8.5）。
- 存储（`[storage]`，2026-12-14 起；只给构建和 initramfs 看，不进 `sku.json`）：`crypt` 是用户数据用哪种 fscrypt v2 策略的标志加密（[43](43-phone-partitions.md) §11.2）：`iv_ino_lblk_64`（UFS，它的内联加密引擎收 64 位的 IV）或 `iv_ino_lblk_32`（有内联加密引擎的 eMMC）；别的值、别的键、不是表的 `[storage]` 都报错。写了它，`gen` 在 kas 覆盖里写 `PHONE_CRYPT`（内核契约第 1 档上缺 `fscrypt` 这时算错，§8.10.3）、根镜像的 ext4 特性 `-O encrypt,stable_inodes`（userdata 布局里根镜像就是整个数据分区；A/B 布局的只读根用不着它们，也不碍事）和 A/B 磁盘的数据分区的 `PHONE_DATA_WKS`（`phone-ab.wks.in`：wic 给 `mkfs.ext4` 的 `--mkfs-extraopts`，wic 的默认 `-i 8192` 再加这两个特性）：两种标志都要 `stable_inodes`（inode 号永远不变，文件系统从此不能缩小）。`PHONE_CRYPT` 不空时镜像还装 `phone-fw-datakeys`（2026-12-14）：开机早的 `phone-datakeys.service`（`--crypt` 就是它）和清单上的目录的用户的单元的 drop-in（[43](43-phone-partitions.md) §11.3、§11.4）。它还写进 `partitions.conf` 的 `crypt=`（2026-12-15 起），这样的板子的 initramfs 都装 `phone-sku-partitions`（QEMU 的也是）：手机上开机时 initramfs 做的数据文件系统（第一次开机空着的分区：slot-abl 的 `data_ready`；恢复出厂：`data-wipe` 的 `wipe_format`）也带 `-O encrypt,stable_inodes`，状态分区不带，已经是 ext4 的不重做（[43](43-phone-partitions.md) §11.9）。今天没有板子写（`tools/sku_test.py` 核对），哪个镜像都不变。
- 实时时钟（`[rtc]`，`hal/rtc`，[28](28-battery.md) §6）：`read_only`（设不进去，设时间时不写它；默认 `false`）、`offset`（系统时间存成相对这个只读 RTC 的偏移，开机按两者设时钟；默认 `false`，只能和 `read_only = true` 一起）、`alarm`（唤醒闹钟：`relative` 写 `+N`，默认，哪种 RTC 都对；`absolute` 写唤醒时刻，只读的 RTC 不能这样写），别的键、不是布尔值的都报错。一加 6T 是只读、存偏移（6 和红米 Note 4X 照它写，标在 `unverified` 里），QEMU 的 pl031 能设；写了 `[rtc]` 的板子在 `sku.json` 里有完整的 `rtc`（默认值补上），没写的没有（Shell 当作能设、`+N` 闹钟）。
- 温控区（`[thermal]`，2026-12-23 起，`shell/thermal.go`，[28](28-battery.md) §12）：`zones` 把温控区的类型（`/sys/class/thermal` 的 `type`：设备树温控区的节点名、电源的名字；准确的名字或带 `*`、`?` 的通配，只能有字母、数字和 `_` `.` `-`，准确的名字不超过内核留的 19 个字符）对到 `cpu`、`gpu`、`battery`、`skin` 或 `ignore`；`cpu`、`gpu`、`battery`、`skin` 是这一类的 `[温, 热, 危急]`（度，递增，在 -40…150 度之间，Shell 的范围），换掉 Shell 自己的。别的键、别的类、什么都没说的 `[thermal]` 都报错。有内核树、里面有板子的树时（同上面按设备树的检查），以 `-thermal` 结尾的名字要对得上树里的温控区（`thermal-zones` 节点和引用它的标签的 `&thermal_zones { … }` 下的子节点，PMIC 的文件这样加自己的），表分了类的树里的温控区，这一类的危急上限要在它 `type = "critical"` 的触发点以下；电源的名字不在树里，不查。类、阈值、范围、名字的格式和 Shell 的一样（`tools/sku_test.py` 核对）。写了的板子在 `sku.json` 里有 `thermal`（`zones`、`limits`），没写的没有（Shell 按名字分、用自己的阈值，和以前一样）。QCM6490 参考机写了（按 SC7280 的设备树，标在 `unverified` 里），一加 6T 不用写。
- USB 主机（`[usb]`，`hal/usbhost`，[27](27-usb-typec.md) §2.1）：`host`（USB-C 口能不能当 USB 主机，接键盘、鼠标、U 盘；默认 `false`，Shell 不碰主机这一侧）、`vbus_ma`（当主机时口上 VBUS 最多给多少毫安，放行设备时的预算；默认 500，100 到 3000）、`controller`（只管这个 USB 控制器下的总线，设备树节点名，如 `a600000.usb`；不写是除了 dummy_hcd 以外的所有总线：板子里面接在别的控制器上的东西不用用户放行），没有 `host = true` 却写了另两个、别的键（下一条的 `device`、`phy` 除外）都报错。QEMU 写了（xHCI），骁龙参考板和翻盖机写了、标在 `unverified` 里，一加 6T 不写 `host`（内核不能当主机，[39](39-oneplus-6t.md)）；`host = true` 的板子在 `sku.json` 里有 `usb`（默认值补上，空的 `controller` 不写），Shell 读进 `SKU.USB` 并核对。
- USB 设备一侧（`[usb]` 的 `device`、`phy`，2026-12-04 起；只给构建看，不进 `sku.json`）：`device` 是口上的设备控制器（设备树节点里 SoC 的那个 compatible），`phy` 是它的高速 PHY 的；有 Yocto 机器的板子都要写 `device`，内核里没有设备控制器的写 `"none"`（QEMU：电脑那一侧是 dummy_hcd 的），这时不写 `phy`；写了控制器就要写 `phy`。`USB_DEVICE_CONTROLLERS`、`USB_PHYS` 两张表给出每个驱动要的内核选项（6.18 和 sdm845-7.1-rc1 的 `drivers/usb/dwc3`、`drivers/phy/qualcomm`）：`qcom,sdm845-dwc3`、`qcom,sm6115-dwc3`、`qcom,sc7280-dwc3` 要 `CONFIG_USB_DWC3`、`CONFIG_USB_DWC3_QCOM` 和双角色或只当设备的模式（`CONFIG_USB_DWC3_DUAL_ROLE` 或 `CONFIG_USB_DWC3_GADGET`）；`qcom,sdm845-qusb2-phy`、`qcom,sm6115-qusb2-phy` 要 `CONFIG_PHY_QCOM_QUSB2`；`qcom,sc7280-usb-hs-phy` 要 `CONFIG_PHY_QCOM_USB_SNPS_FEMTO_V2`。机器的内核配方在本层或给的 BSP 层里时（同触摸屏，§8.7.1），这些在它的配置片段里都要是 `=y`：initramfs 里停住（slot-init 的 `debug_hold`）和 USB 串口在任何模块能加载以前就要起来；表里没有的、做成模块的、没写的都报错。今天查得到片段的只有一加 6T（kario-bsp 的 `linux-sdm845` 和 `phone-fajita.cfg`，[39](39-oneplus-6t.md) §15.1）。机型的内核是 linux-yocto 加 bbappend、层里没有内核配方的（2026-12-13 起）：查 BSP 层的 bbappend 给它加的配置片段（2026-12-14 起，同上面的键盘和屏），上面盖机型文件的 `PHONE_KERNEL_KCONFIG`，那是 phone-kernel.inc 编内核前对着 `.config` 核对的要求（参考机的 `kario-qcm6490`，§9.12，给了有它的 kario-bsp 时）；SM4250 和 SM6115 两块开发板没写这个要求，只核对写的名字在表里。有内核树（`PHONE_KERNEL_SRC`）、里面有板子的树时（2026-12-14 起），板子的树给控制器的 dwc3 核心的每个 PHY（`phys`、`phy-names`；核心是 compatible 为 `device` 的打开了的节点，SDM845、SM6115 的老写法里是它的 `snps,dwc3` 子节点；`&标签` 的覆盖和 `/delete-property/` 盖过原来的，板子的 dts 盖过它 include 的文件）的驱动也要 `=y`：dwc3 核心等每个 PHY 都起来才探测（`devm_phy_get` 推迟），树里有 `usb3-phy` 而它的驱动是模块，initramfs 里这个口就一直不通。`USB3_PHYS` 给出 USB 3 PHY 要的选项：`qcom,sdm845-qmp-usb3-dp-phy`、`qcom,sc7280-qmp-usb3-dp-phy` 要 `CONFIG_PHY_QCOM_QMP_COMBO`；树里的 PHY 两张表里都没有的报错。规则跟着树走，不跟 SoC 走：Fairphone 5 的树（参考机今天的底）给 usb_1 的 `usb3-phy` 是 QMP combo PHY，所以 `kario-qcm6490` 要 `PHY_QCOM_QMP_COMBO=y`（它的 `PHONE_KERNEL_KCONFIG` 有）；6T 的树（`sdm845-oneplus-common.dtsi`）把 USB 3 PHY 去掉了，只剩 QUSB2，它的结果和以前一样。没有内核树、或者内核树里没有板子的树（BSP 层自己用补丁加的树，比如原样给的 `PHONE_KERNEL_SRC` 里没有的 kario-bsp 的 `qcm6490-kario-ref.dts`；`make sku-check` 的树里有它，见下面的「对着哪棵内核树」）时，只按 `[usb]` 查。
- 触摸屏（屏的 `touchscreen`，2026-11-25 起）：虚拟屏上只能是 QEMU 的 `virtio-multitouch-pci`，`gen` 把它加进 kas 覆盖的 `QB_GRAPHICS`（`qemu-480x640` 写了它，`qemu-t9` 和 `qemu-t9-1g` 有触摸屏，全键盘的 `qemu-640x480` 没有）；板子的 Yocto 机器在本层或给的 BSP 层里时（§8.7.1），触摸屏的驱动要编进这台机器的内核（`TOUCHSCREENS`：`syna,rmi4-i2c` 是 `CONFIG_RMI4_CORE`、`CONFIG_RMI4_I2C`、`CONFIG_RMI4_F12`，在内核配方列的配置片段里都是 `=y`：编进内核开机就有，lockdown 下也不用加载签名的模块），表里没有的触摸屏、做成模块的、没写的都报错；机器不在本层、也不在给的 BSP 层里的整机（chroot 用 Nura 的内核）不查。写了触摸屏的屏，`sku.json` 里有 `touch`。
- 机型的内核带着 `phone-kernel.inc`（2026-12-13 起；§8.7.3）：板子的 Yocto 机器在本层或给的 BSP 层里时，机型文件要写它的内核（`PREFERRED_PROVIDER_virtual/kernel`）；这些层里这个内核的每个配方（放在哪个 `recipes-*/*/`、哪个版本都算），它本身、它 `require` 的文件或者用得上的 bbappend 里要有一行 `require recipes-kernel/linux/phone-kernel.inc`（或 `require phone-kernel.inc`）；层里没有配方的内核（oe-core 的 linux-yocto：`kario-qcom`、参考机的 `kario-qcm6490`）要有一个这样的 bbappend（meta-phone 的 `linux-yocto_%.bbappend` 就是）。不然报错，写出机型和配方：没有它，内核编出来没有契约检查（`do_phone_kernel_contract`）、没有 lockdown（`phone-lockdown.cfg`）、没有 Kario 的模块钥匙，构建里什么也不说。以前只有 `yocto/boot-console-test.py` 按文件名查 `recipes-kernel/linux/linux-*.bb*`，名字或位置不一样的配方就漏过去。`tools/sku_test.py` 拿 6T 的层的一份拷贝试：配方没有这一行，在原处、换个目录、换个名字都报错；经它 `require` 的文件带上也算。
- 对着哪棵内核树（2026-12-13 起）：`make sku-check`（所以每次 `make test`）和 CI 的 `sku` 都对着 QEMU 镜像编的那个 linux-yocto 查：openembedded-core 的 `linux-yocto_6.18.bb` 在 `yocto/kas/phone-qemuarm64.yml` 固定的提交上给 qemuarm64 的 `SRCREV_machine`（6.18.54；kario-qcom 的内核用的也是这份源码）。`tools/kernel-src.py` 只取检查读的东西（`sku.py` 的 `kernel_paths()`：`arch/arm64/boot/dts`、`drivers/pinctrl` 和每块板子零件的驱动文件，约 50 MB）放进 `build/kernel-src`，里面的 `kernel-src.stamp` 记着提交和这些路径，两样都没变就不再取。Yocto 下载目录（`$(YOCTO)/cache/downloads`）里的 linux-yocto 镜像有这个提交就从那里取（构建机上 1 秒），没有就浅取这一个提交（git.yoctoproject.org 不支持部分克隆，约 270 MB，构建机上 51 秒；CI 把取到的树缓存起来，提交或路径变了才重取）。取到一半断了，留下的是原来那棵或者没有，不会是半棵；取不到 `make sku-check` 就失败。`tools/kernel-src.py mirror <下载目录>...` 只说取的话会用哪个镜像（第一个有这个提交的），一个都没有就什么也不印、退出 1，不碰网络：给只在不用联网时才对着内核树查的检查用。2026-12-16 起再加上板子机型的内核补丁里的设备树：板子有树、机型在给的层里、内核是 linux-yocto 的（今天是 kario-bsp 的 `kario-qcm6490` 和本层的 `kario-qcom`），`tools/kernel-src.py patch` 读这些层里 linux-yocto 的 bbappend 给这台机型（机型名或它的 `MACHINEOVERRIDES`）加的 `file://*.patch`（在 bbappend 旁边的 `files/` 里），次序照 SRC_URI，和读配置片段是同一套规则（放到别处的、带参数的报错）；把取到的树拷一份进 `build/kernel-src-bsp`，每个补丁只打 `arch/arm64/boot/dts/` 下的部分（`git apply --include`，不带 fuzz：驱动和绑定文档的部分检查不读，那些文件也没取）。钉的 kario-bsp（pin-6cf3c34）给 `kario-qcm6490` 的 24 个补丁里有这部分的是 0001（两块底板的树、它们共用的 `qcm6490-kario.dtsi` 和 `qcom/Makefile`）、0005、0006、0023（ramoops 的保留区）和 0022（打开内联加密引擎）。其中 9 个只在机型的开关打开时进构建（`${@...}` 里的 `PHONE_QCM6490_LPASS_PM`、`_UFS_OPP`、`_RPMH_WAIT`、`_ICE`，默认都是 `0`），这里不看开关，都打：0022 只在 `PHONE_QCM6490_ICE = "1"` 的构建里有，检查的树里总有。拷贝的 `kernel-src.stamp` 是取到的树的那份加上每个补丁所在仓库的提交和补丁的 SHA-256：linux-yocto 的提交、kario-bsp 的提交或者哪个补丁变了就重做（约一秒），都没变就不动；取到的 `build/kernel-src` 原样留着（CI 缓存的是它）。补丁打不上（上下文对不上、要加的树 linux-yocto 已经有了）就报错，写出补丁、bbappend 和 git 的原话，`make sku-check` 失败，原来的拷贝原样留着，绝不拿没打补丁的树顶替；打完以后哪块这样的板子的树还不在（bbappend 改了名、补丁丢了）、没给 BSP 层也报错。`make sku-check` 对着这份拷贝查（Makefile 的 `KERNEL_DIR`），13 个 SKU 都对着自己的树，参考机的标签、唤醒的脚、USB 的 PHY、外屏的 SPI 和 PWM 不再跳过，`tools/sku_test.py` 的 `test_the_kernels_tree` 也跑（§9.12）。`make kernel-fetch` 先取 kario-bsp（`make bsp-fetch`），CI 的 `sku` 跑的就是 `make sku-check`，也一样取。`PHONE_KERNEL_SRC=<树>` 换一棵自己的树原样用（比如 6T 的 sdm845 树），不打补丁。给了 `PHONE_KERNEL_SRC` 而那里不是内核树（没有 `arch/arm64/boot/dts`：写错了、没取）是错误，不再悄悄跳过；不给时直接跑的 `sku.py check` 照旧找 Yocto 工作目录里的那份，没有就跳过并说出来。kario-bsp 的 `make test` 还不给内核树。kas 文件挪了 openembedded-core，`tools/kernel_src_test.py` 就失败，直到照新提交上的配方改好 `kernel-src.py` 的 `OE_CORE` 和 `COMMIT`。
- 有内核源码时（上一条），沿着主板 dts 的 `#include` 收集标签，核对接线引用的标签都存在——一加 Nord N100 的稳压器叫 `vreg_l9a`，骁龙 662 那块叫 `pm6125_l9a`，写错在生成阶段就报出来。DSI 主机的输出端点默认是 `<panel_dsi>_out`（骁龙 662 的 `mdss_dsi0_out`）；SC7280 的 DSI 主机叫 `mdss_dsi`、端点却叫 `mdss_dsi0_out`，这样的板子写 `panel_dsi_out`（参考机）。
- 协处理器的固件放在哪（`[firmware]`，2026-12-13 起；§8.1）：不是整机的真主板，设备树是叠加层的底子，底子里协处理器节点的 `firmware-name` 是底子描述的那部手机的（参考机的底子 2026-12-16 起是底板自己的树，写的就是 `qcom/qcm6490/kario-ref/`；以前是 Fairphone 5 的，`qcom/qcm6490/fairphone5/`）。`dir` 是 `/lib/firmware` 下的目录（开头、结尾不带 `/`，没有 `.`、`..`），`[firmware.files]` 按节点在主板树里的标签写它加载的文件（`remoteproc_mpss = "modem.mbn"`）；叠加层给每个节点写 `firmware-name = "<dir>/<文件>"`。整机和 QEMU 的板子写了报错（整机自己的树写着它的固件，QEMU 不加载）；别的键、不是标签的键、带 `/` 的文件名、两个节点同一个文件都报错。有内核源码时，标签要在主板的树里（同接线的标签），主板树里每个写了 `firmware-name` 的节点都要在 `files` 里，不然叠加层留下的还是那部手机的路径。两块 QCM6490 板子（直板和翻盖，同一个模组）写 `qcom/qcm6490/kario-ref` 和七个文件：基带 `modem.mbn`、ADSP `adsp.mbn`、CDSP `cdsp.mbn`、WPSS `wpss.mbn`、GPU 的 zap shader `a660_zap.mbn`、IPA `ipa_fws.mbn`、Venus `venus.mbn`（高通惯用的名字，同 Fairphone 5；移远的那套可能另起名字，标在 `unverified` 里）。镜像里有没有这些文件，镜像检查 `phone-fwcheck.bbclass` 列出来（§8.1）。
- 唤醒脚（2026-11-26 起，有内核源码时）：要叫醒手机的 GPIO 都得是 SoC 深度睡眠时能叫醒它的脚。深度睡眠时 SoC 的 GPIO 控制器（TLMM）断电，脚上的中断只能经一直开着的唤醒控制器（SC7280、SDM845 是 PDC，SM6115 是 MPM）送到 CPU，它只看得见 pinctrl 驱动的唤醒表（`.wakeirq_map`，比如 `drivers/pinctrl/qcom/pinctrl-sc7280.c` 的 `sc7280_pdc_map`）里的脚。查的是：不是整机的板子上，叠加层给了 `wakeup-source` 的 `[wiring]`（`WAKE_WIRING`：键盘的中断 `keypad_irq`、合盖开关 `lid_gpio`）；每块板子上，板子自己的设备树里 `[input]` 点名的 gpio-keys 节点（`buttons`、`sound_switch`、`lid`，按节点的 `label` 找）下带 `wakeup-source`（或老写法 `gpio-key,wakeup`）的键。按脚所在控制器的标签（`tlmm`）找它的 `compatible`，按 compatible 找 `drivers/pinctrl` 里的驱动，按驱动里这个 compatible 的 `.data` 找唤醒表；驱动里没有唤醒表的控制器（PMIC 的 GPIO，经 PMIC 自己的中断叫醒）不查。表里没有的脚报错，报出脚、表和叫不醒的是什么（`board qcm6490-ref [wiring] keypad_irq: GPIO 64 of tlmm is not in sc7280_pdc_map (drivers/pinctrl/qcom/pinctrl-sc7280.c), ...: a key press would not wake the phone`）。没有内核源码时（不给 `PHONE_KERNEL_SRC` 直接跑 `sku.py check`、Yocto 工作目录里也没有）和标签的检查一样跳过，`sku.py check` 说出来（`no kernel tree (PHONE_KERNEL_SRC): device tree labels, part drivers and wake GPIOs not checked`）。一加 6T 是整机，唤醒脚都在它自己的设备树里：板子点名的电源键 `pm8941_pwrkey` 不是 gpio-keys（经 PMIC 叫醒），音量键在 PMIC 的 GPIO 上、也没写 `wakeup-source`，声音开关（7.1-rc1 才有这个节点，GPIO 126、52、24）不是唤醒源（126 不在 `sdm845_pdc_map` 里也不要紧：醒来时 gpio-keys 读一遍开关的位置）；所以 6T 现在没有要查的脚，`tools/sku_test.py` 在一棵假的树上验证它们要是唤醒源就会被查。SM6115、SM4250 两块产品板的键盘中断（GPIO 33、35）在 `sm6115_mpm_map` 里，可主线的 `sm6115.dtsi`（6.18、7.1-rc1）没有 MPM 节点、TLMM 也没有 `wakeup-parent`，深度睡眠时按键叫不叫得醒**未验证**。
- 硬件清单（`[[part]]`，§9）：每项有名字、种类（`kind`，`PART_KINDS` 里的一个或几个）、总线（`bus`，`PART_BUSES` 之一）、驱动（`driver`：内核源码里 `drivers/<路径>.c` 或 `sound/<路径>.c` 的一个或几个文件，或者 `"none"`：主线没有驱动）；有驱动的要有设备树的 `compatible`，`"none"` 的不能有；摄像头、也只有摄像头写朝向（`facing`：`front`、`back`）；`on`（2026-12-14 起）是部件占的 `i2c`、`spi`、`i2s`、`usb` 总线各是哪一条（设备树里控制器的标签，比如 `i2c9`、`spi10`、`usb_2`、`cci0_i2c0`；I2S 写 LPASS 的口，比如 `primary_mi2s`），比如 `on = { i2c = "i2c9", spi = "spi10" }`；`address`（2026-12-18 起）是 I2C 上的部件的 7 位地址（0x08 到 0x77；总线是 `i2c` 或者 `on` 里有 `i2c` 的部件才能写；同一条总线上的两个部件、部件和键盘芯片不能是同一个地址），树里还没有它的节点或者驱动没绑上时，`phone-boardprobe` 到这个地址上问芯片在不在（[46](46-qcm6490-checklist.md) §1.5）；别的键报错。有内核源码时，每个驱动文件都要在，其中一个要有带引号的这个 compatible（驱动的匹配表）。清单只给做板子的人、文档和试机镜像的探针（`share/phone/boardprobe.json`，§3）：不进 `sku.json`，也不进 `kario run -sku` 的表；`sku.py parts <板子>` 一行一个打出来（种类、总线和地址、compatible、驱动、名字）。
- 模组（`[module]`，2026-12-14 起，§9.2.1）：底板围着的模组引出几条 `i2c`、`spi`、`i2s`、`usb`（模组的产品目录或数据手册写的数，不小于 0 的整数）和它的名字（`name`），别的键报错。写了 `[module]` 的板子，总线是 `i2c`、`spi`、`i2s`、`usb` 的部件都要写 `on` 里这一种；`sku.py check` 把部件的 `on`、`[wiring]` 的 `keypad_bus`（I2C）和 `outer_spi`（SPI）、USB-C 口（模组的一个 USB 控制器）按种类数不同的标签，哪一种比模组的多就报错（「takes 2 spi buses (spi10, spi11), its module Quectel SG560D has 1」）。两块参考机的板子写的是 SG560D 的 8、1、2、2（`tools/sku_test.py` 的 `test_module`）。只数条数：哪条总线接在模组的哪个脚上要看模组的硬件设计手册，SoundWire、UART、PWM、GPIO 也不数（§9.2.1）。
- 整机类主板（`class = "phone"`，§7.4）：SKU 不写屏和键盘（是手机自己的），必须写形态（`device`）；面板去掉留黑的行（`inset`，上下各一份）以后要和形态朝向一致（横屏形态写 `rotate = 90`，有留黑的行就不能转）；`scale` 在 1–8，一个逻辑像素的物理尺寸在 0.15–0.36 mm（目标机 2.8 寸 480×640 按 2 倍是 0.178 mm；下限是 2.4 寸 240×320 按 1 倍，上限是目标机的两倍）；物理尺寸和分辨率的长宽比相差不超过 5%（毫米数写反了逃不过上一条）；有 `compatible`；`unverified` 列的每一项都是这块板子里有的值；写了键码表（`[keymap]`）的，键码在 1–767、键名在 `keys.toml` 里、形态要的键都有（§7.4），不是整机的板子不能写。板子写了 Yocto 机器（`machine`，一加 6T 的 `oneplus-fajita`，[39](39-oneplus-6t.md)）的整机，`gen` 写 `sku.json` 和 kas 覆盖（机器、SKU 名；内核自己的设备树 `dtb`，不生成覆盖层）；整机没有固件包，`package`（也就是 `make sku-<名字>`）报错，指向板子的刷机脚本（`flash`）。还没有 Yocto 机器的整机，`gen`、`package` 直接报错，指向 chroot 套件（§6.2）；`sku.py files <SKU> <目录>` 只写 `sku.json`、产品层和给套件的 `phone.env`；`kario run -sku` 模拟的表不列整机（它们是测试机，不是写应用的目标）。
- 电池（SKU 的 `[battery]`，2026-12-06 起；[28](28-battery.md) §13.1）：`capacity_mah` 是电芯的容量（设计要的最小那颗），100 到 20000 的整数，写了 `[battery]` 就必填；`use_target_days`（轻度使用能用几天）和 `standby_target_days`（只待机能用几天）可选，1 到 60 的整数，两个都写时待机的不能比轻度使用的少；轻度使用的目标要给待机留下电（0.9 × 容量 ÷ 天数 > 155 mAh，同 `hal/powerlog` 的预算，`sku_test.py` 核对两边的数）；别的键报错。两部直板写 2500 mAh、轻度使用 7 天，翻盖 1800 mAh、轻度使用 3 天、待机 7 天，6T 标称 3700 mAh、不写目标。
- `tools/sku_test.py` 另外核对：形态表和 `shell/device.go` 一致；phone-paint 认识每个键码；键码数值和 `/usr/include/linux/input-event-codes.h` 一致；整机的规则（每条都有一个写错的例子）；触摸屏的规则（QEMU 的设备，6T 的驱动编进内核，做成模块、没写都报错）；`[audio]` 的规则，它和 6T 机器的 `PHONE_AUDIO_*` 相同、改了任一边都报错，`sku.json`、`phone.env` 和 `shell.SKU` 里都是这些值；参考机的 `[audio]` 对着临时的层里的 UCM 配置（§9.13.3：没有通话 verb、没有设备、PCM 不对等各一个例子）；`[[part]]` 的规则（每条一个写错的例子，在一棵临时的内核树上核对驱动文件和 compatible），`panel_dsi_out`，别的层的机型不查内核配置，参考机的三个 SKU 展开出来的东西，本文 §9 列了每个部件和每块屏的 compatible（中英文两份）；外屏、合盖开关、OK 键指纹的规则（每条一个写错的例子），QEMU 的外屏是第二个 virtio-gpu；唤醒脚的规则（在一棵假的内核树上：直板原来的 GPIO 64 和接在 64 上的合盖报错，翻盖和 6T 通过，6T 的声音开关要是唤醒源就报错，唤醒表按驱动的 `.data` 找、分不清是哪张表时报错，没有内核树时跳过；叠加层给 `wakeup-source` 的线就是 `WAKE_WIRING` 列的；有真的内核树时每个 SKU 都过、GPIO 64 报错）；给的 `PHONE_KERNEL_SRC` 不是内核树时报错；对着内核树的检查只读 `kernel_paths()` 里的东西；`phone-qcom.cfg` 按值算（`=n`、`is not set`、被后一行盖成 `=n` 的都不算编进去）。`tools/kernel_src_test.py` 在一个顶替 linux-yocto 的临时仓库上验证取树：只有那些路径，没有 `.git`；没变就不再取，换了路径或提交就重取；下载目录里有这个提交就用它；取失败（磁盘满、取不到）时原来的树原样留着；`OE_CORE` 是 kas 文件里的那个。打补丁（`PatchTest`，2026-12-16）在一个顶替 kario-bsp 的临时层上验证：只打机型的补丁里设备树的部分（同一个补丁里驱动和绑定文档的部分、只改驱动的补丁、别的机型的补丁都不打），取到的树不动，戳记里有两个提交和补丁的摘要，没变就不重做，kario-bsp 换了提交、树重取了就重做；打不上的补丁（在别的树上做的、要加的树已经有了）报错，原来的拷贝不动；打完板子的树还不在、补丁不在 `files/` 里、带参数、写成 `:prepend`、没给层、给的不是取到的树都报错；`build/` 在一个 git 工作树里，同 kario 的。`SkuCheckTest` 核对 `make sku-check` 的内核树里有每块内核是 linux-yocto 的板子自己的树（以前的代码上失败：底板的两棵不在）。`tools/phone_chroot_test.py` 演练 chroot 套件：每一步在构建机上都能打出计划，演练不改任何东西，Nura 的基带一套不在要停的里面；`setup` 按板子设好声卡、`teardown` 拆掉 `setup` 记下的；两个脚本 shellcheck 干净。

## 3. 生成什么

| 产物 | 内容 |
|------|------|
| `sku.conf`（构建目录的 `build/conf/` 里，§8.7.1） | 机型（`MACHINE = "qemuarm64"`、`"kario-qcom"` 等，盖过 kas 按 `machine:` 写的 `MACHINE ??=`）、`PHONE_SKU`；QEMU 的屏幕尺寸和内存（有外屏的 SKU 另加一个外屏大小的 virtio-gpu 设备，§9.10.11）；真主板的设备树文件名；板子写了 `ims` 时的 `PHONE_IMS`（机器按它装 81voltd）；板子写了 `[cpu]` 时的 `PHONE_CPU_FEATURES` 和 `IMAGE_CLASSES += "phone-cpucheck"`（镜像检查 `phone-cpucheck.bbclass` 按它查每个程序用的指令，§2）；板子 `gpu = true` 时的 `PHONE_SKU_GPU = "1"`（有它 `phone-sku` 才接受 `PHONE_PAINT_GPU_DEFAULT`，[42](42-gpu-rendering.md) §3），板子写了 `gpu_render` 或 `gpu_driver` 时另有 `PHONE_SKU_GPU_DRIVER`（GPU 的内核驱动，镜像检查 `phone-gpu.bbclass` 按它找 Mesa 的驱动，[42](42-gpu-rendering.md) §5）；板子 `nfc = "netlink"` 时的 `PHONE_SKU_NFC_NETLINK = "1"`（有它 `phone-sku` 才启用 `phone-nfcnetlink.socket`；2026-12-23 以前是取、装 nfcd 的 drop-in）。是 bitbake 读的 local.conf 的行，不是 kas 文件：git 里的 `yocto/kas/sku.yml` 的 `zzz-sku` 段 `require conf/sku.conf`，Makefile 的每个 kas 配置后面都接上它（`SKUYML`）；SKU 写了 `web = true` 时 Makefile 在它前面接上 `yocto/kas/webview.yml`（网页视图本身；`tools/sku.py kasextra`，Makefile 的 `SKUEXTRA`，[47](47-6t-checklist-part1.md) §14.29） |
| `share/phone/sku.json`（`phone-sku` 包） | SKU、主板、形态、屏、键盘、内存、`web_gpu`、基带后端、指纹传感器后端（phone-keystored 按它选）、定位接收机（`gnss`，Shell 按它选）、地区、产品，全键盘另有 `fn`（Fn 层）和 `ctrl`（什么当 Ctrl，[18](18-nokia-form-factors.md) §4.2）；整机另有 `width`、`height`（画的面积：面板减去留黑的行）和 `scale`，Shell 按它们排版（文档的列数跟着逻辑宽度）、握手时交给渲染器（§7.4），还有这块面积的毫米数 `width_mm`、`height_mm`，Shell 按它们定网页的缩放（一个 CSS 像素约 0.165 毫米，[14](14-tui-route-and-app-framework.md) §5）；自带键盘的整机另有 `keymap`（键码 → 键名）和 `keypad = "builtin"`，Shell 换成键码对键码的表、握手时交给渲染器（§7.4）；屏有触摸屏时另有 `touch`，Shell 握手时交给渲染器（`--device` 换形态时也带上），phone-paint 这才读触摸屏（[10](10-keyboard-interaction-model.md) §2.1）。phone-shell 没给 `--device` 时按它选形态，握手时把 Fn 层交给渲染器，phone-paint 在按住 Fn 时按它出字（[23](23-renderer-protocol.md) §2）；网页进程的内存上限按内存档定，是否用 GPU 按 `web_gpu`（SKU 的，默认是板子的 `gpu`；6T 的 SKU 写了 `false`），SKU 写了 `web_min_mb` 时另有它，MemTotal 低于它时 Shell 不开应用的网页（§9.10.1）；板子（或 SKU）的 `paint_gpu` 不是 `off` 时另有 `paint_gpu`（`compose`、`raster`），板子写了 `gpu_render` 时另有它，Shell 核对后握手时放在 `device` 的 `gpu`、`gpu_render` 里交给渲染器（`--device` 换形态时也带上），phone-paint 没设 `PHONE_PAINT_GPU` 时按它走（[42](42-gpu-rendering.md) §3；`paint_gpu` 只有 `gpu = true` 的板子能写，现在所有板子都是 `off`）；主板配了通知灯和背光时另有 `leds`（`notify`：名字、颜色）、`backlight` 和 `keyboard_backlight`，Shell 用它们慢闪提示、按设置的亮度点亮背光和键盘背光（设置 › 显示与亮度）、息屏前调暗；配了光线传感器时另有 `light_sensor`，自动亮度读它；有加速度计时另有 `accelerometer`（部件里的是 `iio`，模拟器的是 `sim`），Shell 经 IIO 读它或用模拟的，给应用方向和步数、给系统相机转正照片、给抬起唤醒（§8.6.2）；板子的 `sensors` 是 `hub` 时另有 `sensors`，`hal/sensor` 经 Kario 以外的传感器程序读（§8.6.1）；板子的部件（`[[part]]`）里有种类为 `proximity` 的距离传感器时另有 `proximity`，Shell 通话中贴着耳朵时经 IIO 读它（§8.6.1，[19](19-core-apps.md) §5.6），板子写了 `proximity_near` 时另有它；配了声卡时另有 `audio`（`[audio]` 原样），Shell 自己起的 audiod 放到它的 `pcm`（`--services spawn`，[20](20-audio.md) §10）；写了 `[rtc]` 时另有 `rtc`（`read_only`、`offset`、`alarm`），Shell 按它写 RTC 或存偏移，`hal/pm` 按它写唤醒闹钟，`phone-clock` 开机按它设时钟（[28](28-battery.md) §6）；写了 `[thermal]` 时另有 `thermal`（`zones`：温控区的类型或通配 → 类或 `ignore`；`limits`：类 → 温、热、危急），Shell 启动时读进 `SKU.Thermal` 并核对，按它分温控区、定阈值（[28](28-battery.md) §12）；没有背光的机器上 Shell 用模拟的背光，设置页写明（[11](11-platform-architecture.md) §「那 hal/ 是什么」）；翻盖另有 `lid`（合盖开关的输入设备名）、`outer`（外屏：`display`、`width`、`height`、`kind`、`color`、`drm_driver`、毫米数）和 `fingerprint_at`（`ok-key`），`shell.SKU` 读进 `Lid`、`Outer` 并核对，谁用它们见 §9.10（**未实现**）；写了 `[battery]` 时另有 `battery`（原样），待机报告和 `phone-powerlog` 按它量预算（[28](28-battery.md) §5.2、§13.4），Shell 读进 `Battery`；每个 SKU 都有 `factory`（产线的硬件测试要查的：要按的键、面板的像素、部件的种类、自带键盘的芯片和键码、板子的按键设备，加上 SKU 的 `[factory]`），`factory/` 的测试程序读它（[40](40-testing.md) §10），Shell 读进 `Factory`，像素界面的菜单只标其中 `keys` 有的键（[13](13-prototype.md) §4.1），`keys` 有字母的全键盘手机上开机向导的按键这一步按手机自己的键叫（[19](19-core-apps.md) §1.7） |
| `share/phone/image-date.txt`（`phone-sku` 包） | 镜像的日子：没有改动的提交是它的提交时间（同一个提交每次一样），有改动的树是生成的那一刻；开机的 `phone-clock` 和 Shell 不把时钟设得比它早（[28](28-battery.md) §6.2） |
| `profile.d/20-product.json` | 产品层（关于本机里的产品名等），SKU 写了 `[profile]` 时按表合并在它上面（和 Shell 合并配置层一样，RFC 7386），叠在镜像自己的配置层上 |
| `/etc/phone/partitions.conf`（`phone-sku-partitions` 包） | 板子的分区表给 phone-initramfs 的：谁管槽，根的一对、数据、持久区的名字（[43](43-phone-partitions.md) §2），还有救援模式的键（`rescue_keys=`，[43](43-phone-partitions.md) §8.4），数据加密的板子还有 `crypt=`（initramfs 新做的数据分区带的 ext4 特性，[43](43-phone-partitions.md) §11.9）；没有分区表的板子是空文件 |
| `/etc/phone/outer.conf`（`phone-sku-outer` 包，只进 phone-initramfs，只有有外屏的 SKU） | 救援模式的外屏（2026-12-23，§9.11）：外屏的 DRM 驱动名（`drm_driver=`）、尺寸（`size=`）和机型的内核编成模块的、外屏要先加载的模块（`modules=`）；kas 覆盖跟着写 `PHONE_SKU_OUTER`、`PHONE_INITRAMFS_OUTER` |
| `/usr/lib/systemd/system.conf.d/50-phone-watchdog.conf`（`phone-sku` 包） | 板子的 `[watchdog]`，systemd 的 `RuntimeWatchdogSec`、`RebootWatchdogSec`、`KExecWatchdogSec`（[28](28-battery.md) §7）；没写的板子只有注释，照 systemd 自己的 |
| `share/phone/boardprobe.json`（`phone-sku-boardprobe` 包，只进试机镜像） | `phone-boardprobe`（`phone-fw-boardprobe` 包）照着查运行中的板子的计划：板子、屏、键盘和按键的文件说它该有的（真主板的叠加层的标签、部件和它们的 compatible、`on`、`address`、驱动，键盘芯片的总线、地址和键码，要按的键，屏和外屏的分辨率，声卡的 PCM 和板子、UCM 设的控件，基带、USB、RTC、看门狗、NFC、灯、光线传感器、协处理器的固件，板子的 `unverified`）；`sku.py boardprobe <SKU>` 打出来（[46](46-qcm6490-checklist.md) §1.5）。产品镜像没有它，也没有探针（`yocto/kas/product.yml` 的 `BAD_RECOMMENDATIONS`，`tools/productcheck.py` 拒绝） |
| `/usr/lib/systemd/system/sockets.target.wants/phone-nfcnetlink.socket`（`phone-sku` 包，只有 `nfc = "netlink"` 的板子） | 指向 `../phone-nfcnetlink.socket` 的链接：启用 phone-fw 装的小助手的套接字（`/run/phone/nfcnetlink.sock`，`root:phone-nfcd`、0660），每个连接起一个 `phone-nfcnetlink@` 实例，它只带 `CAP_NET_ADMIN`、只有 `AF_NETLINK` 和 `AF_NFC`，替 nfcd 发内核 NFC 子系统的命令（2026-12-23 起；以前这里是 nfcd 的 drop-in `phone-nfcd.service.d/netlink.conf`，给 nfcd 手机的网络命名空间和 `CAP_NET_ADMIN`）（§8.4、[30](30-nfc.md) §8.4、[17](17-app-sandbox.md) §5.8；**未上真机**）；别的板子没有这个链接，nfcd 的单元在每块板子上都一样 |
| 设备树叠加层（真主板） | 屏接在 DSI 上（compatible、复位脚、供电）、键盘接在 I2C 上（中断、行列数、键码表、能唤醒）；有外屏的接在 `outer_spi` 上（时钟、片选极性、使能脚，记忆屏的 VCOM 走 `outer_vcom` 的 PWM 并打开那个 PWM 控制器）；有 `lid_gpio` 的生成合盖的 gpio-keys（`EV_SW`、`SW_LID`、能唤醒，名字是 `[input] lid`）；有 `[firmware]` 的板子，协处理器节点的 `firmware-name` 指向板子的目录（§2、§8.1）；`phone-sku` 配方用 dtc 编译，`fdtoverlay` 合进主板的设备树（内核构建时带符号 `-@`），得到 `phone-sku-<SKU>.dtb` |
| 固件包 `build/sku/<SKU>/firmware/` | 内核（打包了 phone-initramfs，由它挂根文件系统，[25](25-system-update.md)）、合成后的设备树（真主板）、根文件系统、`sku.json` 和清单（各文件的 SHA-256 与大小）；先核对所有文件都在，再替换旧包 |

`kario-qcom` 机型：一个内核带两块板的设备树；内核用 qemuarm64 的同一份源码，配置从 arm64 的 defconfig 出发，加上平台需要的（Landlock、seccomp、命名空间、cgroup、nftables 连接标记和个人热点的 NAT、系统更新要的 dm-verity / squashfs / nbd）、SKU 用到的模块驱动和内核加固的底线（`phone-hardening.cfg`，2026-12-24 起，§8.10.8）。软件包沿用 qemuarm64 的指令集调优（ARMv8.0 + CRC，A73 / A53 都能跑），直接复用共享缓存；量产时换成 A73 + A53 的调优。

全键盘 SKU 把同一块 2.8 寸竖屏横装：phone-paint 发现屏的模式正好是形态尺寸横竖互换时，按形态的横屏尺寸画，上屏时顺时针转 90°（脏区域跟着换算）。

## 4. 斐讯 N1 盒子（不再做）

2026-11-23 起不做：N1 上能测的（计算、存储、HDMI 显示）在一加 6T 上都能测，6T 还能测基带、声音、屏和电源（§6，[39](39-oneplus-6t.md)）。

## 5. 还没做的

- 产品板（`kario-qcom`）的真机：启动方式（高通的 ABL 要 boot.img）、刷机包格式、各子系统固件（GPU、基带、音频 DSP 的签名固件要从设备厂拿）都**未实现**；固件包现在是内核、设备树、根文件系统和清单。一加 6T 有自己的 boot.img（`phone-bootimg`）和刷机脚本（`yocto/fajita-flash.sh`，[39](39-oneplus-6t.md) §6）。
- 开机按板号选叠加层（一个镜像覆盖一个主板家族）**未实现**。
- 展锐 T610：主线内核里没有显示、基带、USB，要等厂商 BSP（61（内部文档） §2.1），暂无 SKU。
- 厂商的闭源部件：私有的 BSP 仓库、制品库、闭源配方的 `LICENSE_FLAGS`、给厂商进程的沙箱单元只有 DEMO 占位的第一个例子，还没有真的厂商文件（§8.6）。
- 参考机（§9）：底板**未实现**，它自己的设备树只有 kario-bsp 照高通参考设计写的初稿（`qcm6490-kario-ref`、`qcm6490-kario-flip`，等原理图），板子文件 2026-12-16 起用它（以前用 Fairphone 5 的树）；`kario-qcm6490` 机型在发布了的 kario-bsp 里，这棵树 2026-12-16 起钉的都有它（pin-21a0a4f 起），`make yocto-build SKU=ref-…` 不用 `KARIO_BSP` 就编得出三部的镜像（§9.12，**未上真机**）；Kario 这边的耳机**未实现**，加速度计 Shell 经 IIO 读了（方向、计步、抬起唤醒，§8.6.2）、**未上真机**，NFC 换成了带 eSE 和 SWP 的 SN220（§9.14）：phone-nfcd 这一层对着假控制器测过，驱动 kario-bsp 编好了、**未上真机**，距离传感器 Shell 读了（通话时管触摸，§8.6.1）、**未上真机**，摄像头经 phone-camerad 的那一套是给 6T 写的、这块板上**未验证**（§9.3）。
- 翻盖（§9.10）：渲染器读 `lid`（phone-paint 报盖子合着没有，[23](23-renderer-protocol.md) §2），也画 `outer`（phone-paint 画外屏，2026-12-15，§9.10.14，Rust 单元测试和开发机上 ✓，**未上真机**）；Shell 照盖子熄灭、点亮内屏，合着时不算键盘的键（§9.10.8，单元测试和开发机的自测 ✓，**未上真机**），挂起时用 `lid`、`outer`（外屏的分钟唤醒、合着盖时只有一种周期唤醒，[28](28-battery.md) §3，单元测试 ✓，**未上真机**）；「合盖挂断」「开盖接听」和外屏的内容（Shell，2026-12-14）、两块屏的渲染（phone-paint，2026-12-15）都**未上真机**，带外屏点阵字体的镜像 2026-12-17 起每次都构建（`ref-flip-qcm6490-4g` 的包清单里有 `fusion-pixel-font`），OK 键的 USB 指纹传感器没有后端，扫码的取景和识别是给 6T 写的、这块板上**未验证**（§9.10.6）；外屏的叠加层节点和合盖的 gpio-keys 2026-12-16 起合进翻盖底板的树（构建里的 `fdtoverlay`），**未上真机**。QEMU 里有翻盖的 SKU `qemu-flip`（第二个 virtio-gpu 当外屏，uinput 的盖子，2026-12-15，§9.10.14）：四个翻盖用例在它的镜像里通过。

## 6. 拿现成的手机做真机测试（2026-11 调研，11-17 更新）

要测基带、声音、显示、电源，得用一台主线内核支持得好的手机。Nura（原 postmarketOS，2026 年 9 月改名）有现成的镜像：先装上它，在上面 chroot 跑我们的根文件系统做和 §4 一样的测试（§6.2 的套件），以后再做这台手机的 BSP。下表按 Nura 的安装页、设备页和社区的说法，**没有亲测**。

| 手机 | Nura 的支持 | 适不适合 |
|------|------------|---------|
| 小米 9 Pro 5G（crux，骁龙 855+） | 没有 | 不适合：没有移植 |
| 小米 9（cepheus，骁龙 855） | 「testing」类：主线内核只有帧缓冲显示、实体按键、USB，没有基带、声音、GPU | 不适合：要测的几样都没有 |
| 一加 6 / 6T（骁龙 845） | 「community」类，维护得最好的一档（安装页列着两台的 v26.06 稳定版和 edge）：通话、短信、移动数据、Wi-Fi、蓝牙、声音、GPS、GPU（freedreno）、挂起都能用；基带经 QRTR、rmtfs 和 ModemManager（`soc-qcom-modem`），内核 `linux-postmarketos-qcom-sdm845`，固件 `firmware-oneplus-sdm845`，声卡配置 `alsa-ucm-conf-sdm845`；NFC 用不了 | 适合，二手便宜；选定（6T 为主，6 替补） |
| 小米 Poco F1（骁龙 845） | 「community」类，和一加 6 同一个平台 | 适合 |
| Pixel 3a（骁龙 670） | 「community」类 | 适合 |
| 红米 Note 4X 高通版（mido，骁龙 625 / MSM8953） | 「community」类，走通用的「Generic MSM8953」镜像（v26.06）：基带固件、Wi-Fi、蓝牙、GPU（Adreno 506）、声音（UCM）都有；移动数据要 IPA 2 的驱动（Nura 的 msm8953 内核里有，在 Fairphone 3 上通了），这台机上**没人确认**；已知电池和充电状态时好时坏、充电时挂起有问题，部分屏和触摸的供应商版本驱动不全；NFC 没有 | 适合，最便宜；8 个 A53 核和骁龙 460 / 662 的小核一样，比骁龙 845 更像我们的目标机；选定为低端性能的对照。买原装屏的「mido」，别买联发科版的红米 Note 4 |

**选定（R46）**：主测机一加 6T（fajita），一加 6（enchilada）是同一个 SoC 和移植，可以替换；红米 Note 4X 高通版做低端性能的对照。三台都装 Nura，都没有实体键盘：按键用蓝牙键盘（一加的主线设备树把 USB 定死在设备模式，OTG 键盘用不了，[39](39-oneplus-6t.md)；4X 的 micro-USB OTG 见下文）。骁龙 845 和我们选的骁龙 662 / 460 都走主线内核 + ModemManager + QRTR（R16），telephonyd 的 ModemManager 后端、phone-paint 的 DRM、按键、挂起和电流都能在上面先测。第一步不做 BSP：在 Nura 上 chroot 跑我们的根文件系统，用手机自己的内核、屏、基带和声音（§6.2、§6.3）。三台的整机类主板和 SKU 已经写好（§7.4），要上真机确认的值标在板子文件的 `unverified` 里。买手机、解锁、刷 Nura、开 SSH、把手机连到构建机的网络**需要你本人**（§6.2 末尾）。

### 6.1 三台手机的细节

**一加 6 / 6T**（2026-11-17 查了主线 6.18.54 的源码）：
- 屏：6 是 6.28 寸 1080×2280，6T 是 6.41 寸 1080×2340，都是三星的 DSI 命令模式 AMOLED。6.18 的 `panel-samsung-sofef00` 只认 6 的 `samsung,sofef00`（模式里写着 68 × 145 mm）；6T 的设备树写的 `samsung,s6e3fc2x01` 在 6.18 里没有驱动认（android-mainline 里 6T 的设备树已经改写成 `samsung,s6e3fc2x01-ams641rw`），Nura 的内核能驱动。所以以后做 BSP，主线 6.18 上只有 6 的屏能亮，6T 要换内核或补驱动。背光由面板驱动注册（DCS 亮度 0–1023），名字是 DSI 设备的 `ae94000.dsi.0`，系统里只有这一个背光，`hal/backlight` 自己找得到。
- 键：电源键是 PMIC 的 `pm8941_pwrkey`，音量上下是 gpio-keys「Volume keys」；另有一个霍尔传感器（SW_LID，给翻盖皮套用），没有键，渲染器不管它。一加的三段式提醒滑块在主线设备树里是输入设备（`sdm845-oneplus-common.dtsi` 的 `alert-slider`，6 和 6T 都有）：gpio-keys「Alert slider」，三个 GPIO（126、52、24）各报 EV_ABS 的 `ABS_SND_PROFILE`，上中下三档是 `SND_PROFILE_SILENT`（0）、`SND_PROFILE_VIBRATE`（1）、`SND_PROFILE_RING`（2）；没有键。6T 的板子用 `[input] sound_switch` 写上它，渲染器读它的位置，定声音模式（§7.4、[20](20-audio.md) §4.1，**未上真机**；2026-11-26 在 7.1-rc1 的源码和 6T 构建出的 dtb 里查过）。
- 声音：6 的扬声器功放（MAX98927）主线能驱动，6T 的（TFA9894）不能，设备树里删掉了它的链路：主线上 6T 只有听筒和耳机，Nura 的内核是否补上**未验证**。
- 通知灯：6 有 PMI8998 LPG 的 RGB 灯（多色 LED 类设备 `rgb:status`），6T 没有。
- 手电筒：后摄像头的闪光灯是 PMI8998 的闪光灯，一白一黄两颗，手电筒用白的那颗的手电筒模式（`[leds] torch = "white:flash"`，§9.3.1）。
- 电池是 bq27411 电量计（第一个 Battery 类型的电源）；振动是 PMI8998 的触觉驱动，在 Nura 的内核里（输入设备的力反馈），不在主线 6.18。
- 6T 板子的 `[[part]]`（2026-11-27，产线的硬件测试照它查，[40](40-testing.md) §10）：Wi-Fi 和蓝牙是 WCN3990（`qcom,wcn3990-wifi`、`qcom,wcn3990-bt`），电量计 bq27411（`ti,bq27411`），振动是 PMI8998 的触觉（主线没有驱动，`driver = "none"`）；摄像头（2026-11-29）：接收它们的 CAMSS（`qcom,sdm845-camss`，它的 ISP Linux 驱动不了，由 libcamera 的软件 ISP 代替），后置 IMX519（主摄）、IMX376K，前置 IMX371，后置镜头的对焦 LC898217XC（这几个的驱动只在 sdm845-mainline 里，主线没有，`none`）；mediad 经 phone-camerad 开它们（§8.4，**未上真机**），SKU 仍把摄像头的检查写成可选；SLPI 后面的传感器不写（不是 IIO，测试看不到）。视频编解码器（2026-12-19）：Venus（`qcom,sdm845-venus-v2`），网页视图在它上面解网页的 H.264、HEVC（[14](14-tui-route-and-app-framework.md) §5；`tools/sku.py` 查机器的内核编了它，§9 那张表的「视频编解码」一行），**未上真机**。
- 传感器（光线、距离）在 SLPI 这颗 DSP 后面，Nura 经 hexagonrpcd 和 libssc 读，不是 IIO：`hal/sensor` 看不到，自动亮度和通话时贴脸息屏在这两台上测不了。
- NFC：芯片是 NQ330 里的 NXP PN553。2023 年第一次提交设备树时作者说能认出卡的类型、读不全内容，撤回了；sdm845-next 2025-11 的提交说明还写着「没有上游驱动，只有难看的 hack」；2026-04 设备树节点进了主线（`nxp-nci-i2c`）。这个驱动挂在内核的 NFC 子系统上（netlink，neard 那一路），没有原始 NCI 节点（`nci:/dev/…`），也就没有卡模拟；Nura 上列为用不了。phone-nfcd 为它加了经 netlink 的第二个后端，只读卡：6T 的板子写 `nfc = "netlink"` 和这颗芯片的 `[[part]]`，手机用着时读 NFC 标签里的链接和文字（[30](30-nfc.md) §8.4，2026-11-28；内核选项在 kario-bsp 的 `phone-fajita.cfg` 里），**未上真机**。
- USB：手机不给 OTG 的外设供电，键盘要带供电的转接头（社区的说法，**未验证**），所以先用蓝牙键盘。

**红米 Note 4X**（2026-11-12、11-17 查了内核源码）：主线 6.18 里有它的设备树 `msm8953-xiaomi-mido.dts`，屏幕却只是引导程序留下的帧缓冲（simple-framebuffer，1080×1920），没有 DSI 面板驱动——能显示，但关不了屏、调不了亮度，息屏省电在主线上测不了；面板驱动（五家供应商：BOE ILI9885、EBBG R63350、NT35532、OTM1911、天马 NT35596）和 PMI8950 的背光在 Nura 用的 msm8953-mainline 内核里。通知灯是 AW2013 的红、绿、蓝三个灯（`red:indicator` 等，驱动能自己闪），实体键只有音量上（GPIO）和电源、音量下（PMIC 的 `pm8941_pwrkey`、`pm8941_resin`）。触摸在主线设备树里是 FocalTech（`edt,edt-ft5406`），有的机器是 Goodix GT917D。主线设备树把 USB 控制器定死在设备模式（没有 OTG），也没有电量计和振动器；在 msm8953 内核上，OTG 要关掉 g_serial 或者开机前就插好（社区的说法）。移动数据靠 IPA 2 的驱动（`CONFIG_QCOM_IPA2_LITE`，2024 年合进 Nura 的 msm8953 内核），4X 上没人确认。所以这台主要测 CPU、内存、渲染的耗时和通话、短信。

**来源**：
- Nura 的[安装页](https://nura.eco/install/)（2026-11-17 查：一加 6、6T 和 Generic MSM8953 在「community」类，有 v26.06 和 edge），设备包 [`device-oneplus-enchilada`](https://pkgs.nura.eco/package/main/postmarketos/aarch64/device-oneplus-enchilada)（依赖 `linux-postmarketos-qcom-sdm845`、`firmware-oneplus-sdm845`、`alsa-ucm-conf-sdm845`、`soc-qcom-modem`、`hexagonrpcd`）和 [`device-oneplus-fajita`](https://pkgs.nura.eco/package/main/postmarketos/aarch64/device-oneplus-fajita)。
- linux-mobile.com 的[设备表](https://linux-mobile.com/devices/)（一加 6、6T：声音、通话、短信、数据、相机、蓝牙、Wi-Fi、GPS 都打了勾，内存 6–8 GB）。
- NFC：2023 年的[设备树补丁和撤回的说明](https://www.spinics.net/lists/devicetree/msg582210.html)、sdm845-next 的[提交说明](https://gitlab.com/sdm845/sdm845-next/-/commit/eeb765bb1166e020a771ed712fec76b56da229ee)、2026-04 进主线的[设备树提交](https://github.com/torvalds/linux/commit/50fc93244973f5ebc97eb06857fb6bed0e3cbd39)。
- msm8953 的 IPA 2：pmaports 的[合并请求 !4764](https://gitlab.com/postmarketOS/pmaports/-/merge_requests/4764)（「net: add driver for Qualcomm IPA 2.X」「arm64: dts: qcom: msm8953: add IPA」，`CONFIG_QCOM_IPA2_LITE=m`）。
- OTG：一加 6T 的[社区讨论](https://sh.itjust.works/post/58188098)，红米 Note 4X 的 [debian-on-mido](https://github.com/calico-cat-3333/debian-on-mido)（也记着电池、充电的问题）。
- 主线 6.18.54 的源码（Yocto 工作目录里的那份）：`sdm845-oneplus-common.dtsi`、`sdm845-oneplus-enchilada.dts`、`sdm845-oneplus-fajita.dts`、`msm8953-xiaomi-mido.dts`、`panel-samsung-sofef00.c`、`pm8941-pwrkey.c`、`qcom-wled.c`。

### 6.2 真机测试套件：chroot 和整机（`tools/phone-chroot/`，原型，chroot 在一台 6T 上跑过）

放在 `tools/` 而不放 `yocto/`：它不构建东西，用的是构建好的镜像，在构建机上经 SSH 指挥手机。它用同样的步骤、同样的结果，从两条路测整机的 SKU：**chroot**（默认：手机跑 Nura，我们镜像的根文件系统在它的内核、面板、基带和声卡上的 chroot 里跑）和**整机**（`--whole`：手机刷了 Kario，用自己的内核和镜像，[39](39-oneplus-6t.md) §6）。两个 POSIX sh 脚本，shellcheck 干净：`kario-phone.sh`（构建机：`--sku` 选整机的 SKU，按步骤把套件推上去（chroot 还推镜像）、在手机上跑各步、取回结果、复原）和 `on-phone.sh`（手机上以 root 跑，busybox 的 sh 也行：每一步的实际动作，两条路都是它，`KARIO_TARGET=chroot` 或 `whole`）。两条路共用的东西只有一份实现：这次运行的结果目录、`kit.txt`、事实和它的抹除、分离运行的步骤和对它的轮询、`collect`。`--dry-run` 在构建机上把每一步在这边和手机上要做的事打出来，不连手机、不改任何东西；手机上 `on-phone.sh --dry-run <步骤>` 按手机的实际情况打出要做的事。`--only 正则` 让 `selftest` 和 `pixel` 只跑名字匹配的用例（phone-shell 的 `--only`，不管里面有什么，到手机上都是一个词）。`selftest`、`pixel` 的媒体用例真的从扬声器放音：跑之前套件把板子 `[audio]` 的 `quiet_controls` 调到 `quiet_level`（6T：`RX0 Digital`–`RX4 Digital` 到 15%，是不是管得到扬声器**未验证**，[47](47-6t-checklist-part1.md) §14.10），每个控件原来的值记在状态目录里，跑完调回去，`teardown` 也调回中途停下的那次没调回的；`--quiet 30%` 换个音量，`--quiet off` 不动混音；板子没写就不动（单元测试 ✓，**未上真机**）。

**镜像**（chroot）：默认用板子自己的机型的（板子文件的 `machine`，套件 `phone.env` 里的 `KARIO_MACHINE`；6T 是 `phone-image-oneplus-fajita.rootfs…`），取 `$WORK` 下最新的；`--image` 指定文件，`--machine` 换机型。套件看文件里的字节、不看文件名来认它装的是什么，收三种：ext4（`.ext4`）、它的 zstd（`.ext4.zst`）和刷机用的 Android sparse 格式（`.ext4.sparse`，推的时候由 `tools/phone-chroot/unsparse.py` 边推边解开：6T 两条路用同一个 userdata 镜像）；别的在往手机送任何东西之前就拒绝，并说明收什么（`.wic` 是整块磁盘，tar 不能回环挂载）；解到一半失败的镜像不会留在手机上。板子自己的镜像就是刷机后手机跑的东西：6T 的有带 freedreno 的 Mesa（GPU 路径）、alsaucm 和声卡的 UCM 配置（`alsa-ucm-conf-sdm845`）、高通的那些服务和固件，按骁龙 845 调优。通用机型的镜像（不是整机的板子用的机型，`KARIO_GENERIC_MACHINES`：qemuarm64、kario-qcom；ARMv8.0 + CRC，A75、A55、A53 都能跑）照样能跑，二进制是一样的，套件会说它缺什么（QEMU 镜像里渲染器找不到 GPU 驱动，`msm: driver missing`，声卡由 Nura 的 alsaucm 设）；别的板子的镜像拒绝（`--force` 硬上）。套件只把 `sku.json` 和产品层换成这个 SKU 的（`tools/sku.py files`）。在手机上回环挂载 ext4，而不是解开 tar：属主、扩展属性（文件能力）、设备节点原样保留，构建机不需要 root，chroot 的根还是个挂载点（应用沙箱的 pivot_root 要这个）。手机上的东西都在 `/var/lib/kario-chroot/`：镜像、挂载点、我们的状态（绑定进 chroot 的 `/var/lib/phone` 和 `/root`，镜像本身几乎不写）、每一次的结果目录。**支持整机之前构建的镜像不能用**：它的 Shell 会去抢 USB 控制器，在 `usb0` 上加丢弃一切的规则，把 Nura 的 USB 网络（也就是 SSH）断掉，也不认 `scale`；套件发现镜像不支持就拒绝（`--force` 硬上，要经 Wi-Fi 连手机）。所以先用这棵树 `make yocto-build`。

**chroot 里有什么不一样，套件怎么办**（每次运行的 `facts.txt` 在 `== chroot: what is Nura's and what is the image's` 下面列出来；**未上真机**）：

- 镜像里的 systemd 单元不跑：Shell 自己起服务（`--services spawn`），基带那一套（ModemManager、rmtfs、pd-mapper、tqftpserv、q6voiced）和蓝牙由 Nura 跑；镜像里的这些从不启动，起了会和 Nura 的抢。
- 内核和它的模块是 Nura 的：它要什么模块自己从自己的 `/lib/modules` 加载；镜像里的是给 Kario 的内核的，用它的密钥签名，Nura 的内核不会接受。我们的代码不跑 `modprobe`。
- 固件是 Nura 的：`setup` 之后内核加载的固件取自 Nura 的 `/lib/firmware`，除非 `--firmware image`：它把内核的固件路径（`/sys/module/firmware_class/parameters/path`）先指到镜像的 `/lib/firmware`（GPU 的 `a630_sqe.fw`，Nura v26.06 加载不了，[41](41-design-gaps.md)）；`teardown` 把原来的路径放回去。
- 声卡：参数是 `sku.json` 里板子的 `[audio]`，和刷机后手机上的 audiod 从它的单元拿到的一样（`tools/sku.py check` 保证两边相同）。Shell 自己起的 audiod 用镜像里的 alsaucm 设声卡，和刷机后的手机一样（`programs/shellcmd` 的 `privateAudio`：放音的设置总有；通话的设置只在用 SKU 自己的基带时有，所以 `shell-start` 里有、自测里没有，自测的通话走模拟基带；单元测试 ✓，旧代码上会失败）。只有镜像里没有 alsaucm 时（QEMU 镜像）`setup` 才自己用 Nura 的 alsaucm 设；板子没写 `[audio]` 就什么都不设（以前给 0 号声卡的 `HiFi`，那是套件猜的，不是板子说的）。

**整机**（`--whole`；2026-11-24 起在一加 6T 上用，[39](39-oneplus-6t.md) §16.9 起：最后一次完整自测是 11-26 的 204/204，11-27 到 11-29 的报告 008、009、011 只用了 `push`、`setup` 和 `perf`；之后改了的步骤**未上真机**）：手机跑的是 `yocto/fajita-flash.sh flash` 写进去的东西（[39](39-oneplus-6t.md) §6；`test` 从内存里启动一次，只有 `flash` 之前写过 userdata，Kario 才起得来）。套件经 phone-bringup 的 USB 网络连它（`dbg0`、`root@172.16.42.1`，开发镜像的 dropbear，root 没有密码：`PHONE_BRINGUP = "1"` 的镜像，机型的默认；[39](39-oneplus-6t.md) §7）。这也是 Nura 的地址，所以主机密钥分开存（`~/.ssh/known_hosts.kario-whole`）；镜像第一次开机时生成新的主机密钥，所以每次刷完 `ssh-keygen -R 172.16.42.1 -f ~/.ssh/known_hosts.kario-whole`。`push` 只推套件，放在 `/var/lib/kario-test/`；`check` 要求手机上的 Kario 是为这个 SKU 构建的（手机自己的 `sku.json`）；`setup` 设时钟、记 `kit.txt` 和事实，别的都不改；`selftest`、`pixel`、`bench` 在这一步里停掉面板上的 Shell 和声音服务（`phone-display.service`、`phone-audiod.socket` 和 `.service`：开机自测 `phone.selftest=1` 时它们本来就不跑，自测自己的 audiod 要用声卡），在委派给它的 systemd scope 里跑（`-p Delegate=yes`：Shell 给每个应用一个自己的组，和开机自测的单元一样），跑完再启动它们；`teardown` 结束套件的步骤、启动还停着的单元，`--purge` 再删掉 `/var/lib/kario-test`。结果和 chroot 的一样，放在同一个地方。那边现在还做不到的，以及原因：

- 开发者通道（开发者模式加信任的数据线：`10.71.0.1`，`kario device` 登录的地方，[27](27-usb-typec.md) §4）能走 `push`、`setup`、`facts`、`collect`，走不了 `selftest`、`pixel`、`bench`：它们自己的 Shell 会接管 USB 控制器，把线上的连接设成不受信任的电脑，会话就断了（停掉 `phone-display` 也会让信任失效）；`on-phone.sh` 在这条通道上拒绝它们。没有 phone-bringup 的镜像只有这条通道和 Wi-Fi。
- 自测的 Wi-Fi、蓝牙用例是照模拟器的模拟射频写的：在手机上它们经 iwd 和 BlueZ 动的是手机自己的射频，**未验证**，可能断掉 Wi-Fi 连接；USB 的用例会跳过（phone-bringup 占着控制器）。用 `--only` 把它们排除（[47](47-6t-checklist-part1.md) §14.1）。
- `phone-bringup-awake` 持着唤醒锁时「挂起」用例过不了（`setup` 会说）；不持锁时 USB 连接随手机一起睡，轮询等得过去。
- `shell-start`、`shell-stop` 是 chroot 的：整机的 Shell 是 `phone-display.service`，它的环境用 drop-in 设（[47](47-6t-checklist-part1.md) §14.1）；`mem` 量的是正在跑的系统的进程（Kario 的单元和应用的 scope）。
- 只有带 `share/phone/source.txt` 构建的镜像（`tools/sku.py gen` 写它），`kit.txt` 才写得出镜像是从哪个提交构建的；更早的镜像写「not recorded」。2026-12-25 起构建的镜像的 `source.txt` 在 kario 那一行后面还有构建用的每个别的仓库一行（§8.7.4），`kit.txt` 和事实里写成 `image built from <仓库>: …`，有改动时改动缩进写在它下面，和 kario 的一样（**未上真机**）。
- 一台手机不能同时走两条路：Nura 和 Kario 都要占满 userdata，换路就要重刷（chroot 的 `/var/lib/kario-chroot` 随 Nura 一起没了）；`collect` 取回来的留在电脑上。

**步骤**（`tools/phone-chroot/kario-phone.sh --sku oneplus-fajita-t9 [--whole] <步骤>…`）：

| 步骤 | 做什么 |
|------|--------|
| `push` | 先核对构建机上有这台手机的备份（`~/kario-phone-backup/<板子>-<序列号>`，序列号取自内核命令行的 `androidboot.serialno`，SHA-256 对得上；没有就拒绝，`--force` 才继续，[39](39-oneplus-6t.md) §3.5；打出来的序列号只留最后两位）；生成 SKU 的文件，连同 `on-phone.sh` 和 `kit.txt`（这棵树的提交、有没有改动，由 `tools/phone-chroot/tree-note.sh` 给出，SKU，镜像的文件名和大小）拷到手机；chroot 再把镜像解开后经 SSH 写过去（手机上已经是同一个镜像就跳过，挂载着就拒绝，要约 2 GB 空间，整个过来了才留下）；整机不再推别的 |
| `setup` | 核对是不是这块板（设备树的 compatible）、aarch64；chroot 还核对有回环设备、手机跑的是 Nura 而不是刷进去的 Kario，整机核对跑的是为这个 SKU 构建的 Kario。手机的时钟比构建机慢 10 分钟以上时照构建机的设（6T 的 RTC 在主线上只能读，不联网开机是 1970），记进 `clock.txt`；测试步骤的每个命令都带 `PHONE_CLOCK=host`（chroot 里时钟是 Nura 的，整机上是系统自己的服务的，不归测试的 Shell），Shell 不设时间、不开关 NTP、不碰 RTC（[28](28-battery.md) §6）；把 `kit.txt` 拷进这次的结果，加上走的是哪条路、镜像的戳记、它的 `os-release` 和它是从哪些提交构建的（`share/phone/source.txt`：kario 的，和构建用的别的仓库的；套件的树不是 kario 那个提交时加一行提示）；记下事实（`facts`，抹掉手机的序列号、IMEI、IMSI、ICCID、号码和硬件地址）。chroot 另外：停掉会抢东西的 Nura 服务（显示管理器 tinydm、greetd、sddm、lightdm、gdm：在跑才停，记下来），结束会话里的 pipewire、pulseaudio、callaudiod、feedbackd、chatty、gnome-calls、mmsdtng；回环挂载镜像，`/dev`、`/sys`、`/run` 递归绑定并设成 slave（chroot 里卸载不会卸掉 Nura 的），新挂 `/proc`，`/tmp`、`/var/volatile` 用 tmpfs；写进 SKU 的 `sku.json`、产品层和 Nura 的 `resolv.conf`；有统一的 cgroup 层级时建 `/sys/fs/cgroup/kario`，打上 `trusted.delegate`（Shell 只接手委派的组，每个应用一个子组）；切到空闲的 8 号控制台（不然打给 Shell 的键也进了 1 号控制台的登录提示）；照上面说的设板子 `[audio]` 的放音设置（6T：`HiFi` 和 `Speaker`；镜像有 alsaucm 时由 Shell 的 audiod 设，没有时用 Nura 的 `alsaucm -c hw:0 set _verb HiFi set _enadev Speaker`；记下来给 `teardown`；哪里都没有 alsaucm 时说 phone-audiod 放不出声音、怎么装：`apk add alsa-utils`）；照上面说的处理 `--firmware image`；ModemManager 没在跑时按底座的 init 系统说怎么起。整机另外：`phone-bringup-awake` 不让手机挂起时说一声 |
| `selftest` | 兼容性测试（`phone-shell --cts --keep-going`：自测加 CTS 用例，推送走 TLCP，和镜像的开机自测一样；一个用例失败不会让整次停下，[40](40-testing.md) §2），在 chroot 里或整机上（这一步里停掉面板上的 Shell 和声音服务，见上；扬声器调小，跑完调回），超时乘 `--timeout-scale`（默认 2），给了 `--only` 就只跑那些用例；在手机上分离运行，构建机每 20 秒问一次，中途连接断了不要紧（自测的「挂起」用例在能挂起的板子上让手机真的挂起一次） |
| `pixel` | 自测由 phone-paint 无头画四遍（同样 `--keep-going`，扬声器同样调小）：SKU 自己的面板（1080×2180 按 4.5 倍）和三种形态（`--device`），留下 PNG 和每遍的耗时 |
| `bench` | 语义页面和网页的对比（`bench/bench.py`，和 `yocto/qemu-bench.sh` 一样的命令，只是不关机）；要 python3，只有网页视图的镜像有（`make yocto-web-build`），默认镜像跳过并写明 |
| `perf` | 门槛的那次运行（[39](39-oneplus-6t.md) §8.1）：每一遍重新起面板上的 Shell（应用都冷启动），渲染器照套件里固定的一串键和触摸（`tools/perf/gate.play`，`--play` 换一个）走完，GPU 的三条路（cpu、compose、raster）在面板的尺寸和产品的尺寸（480×640）上各一遍（`--perf` 只跑其中几遍，`--perf-env` 给 Shell 加环境变量），最后一张对照门槛的表（`perf.txt`）；两条路都能跑，整机上的 Shell 是 `phone-display` 加一个只在这次有效的 drop-in；报告 008、009 在 6T 上跑过 |
| `collect` | 把手机上所有的结果取回 `build/phone/<SKU>/results/`，两条路的运行放在一起 |
| `all` | `push setup selftest pixel bench collect`：无人值守的那部分 |
| `shell-start`、`shell-stop` | （chroot）Shell 上真屏（`--gui auto`，`PHONE_PAINT_TRACE=1` 记动画的帧耗时），键来自键盘和手机的键，Shell 自己起的 telephonyd 用 SKU 的基带后端（ModemManager），它的 audiod 用板子的通话设置；有 elogind-inhibit（systemd 上用 systemd-inhibit）时拦下 logind 对电源键和霍尔传感器的处理；停的时候把各服务的日志一起留下。调试开关（bring-up switches）`--stay-on`（Shell 从不熄屏：背光和显示控制器一直开着）、`--no-haptics`（不振动）交给 Shell，只在这一次有效、不存进设置：`kario-phone.sh --stay-on --no-haptics shell-start`（[41](41-design-gaps.md) §13） |
| `mem` | `shell-start` 60 秒以后，每个我们的进程的 PSS 和总数：chroot 里是根在 chroot 里的、cgroup 里的和它们的子孙；整机上是 Kario 的单元的、应用的 scope 的和套件步骤的 |
| `power-start`、`power-stop` | 待机前后记电池（电量计的 `charge_now`、`energy_now`、电量百分比、挂起次数），算平均电流和功率，列出唤醒最多的源（debugfs 挂着时）；`power-stop` 另打 `suspend_stats`（成功、失败、最后失败的设备和步骤）和 Shell 这段时间里的 `sleep:` 行（每次醒来的原因），整机上再加电源日志的表（同 `power-report`） |
| `dump` | Shell 和渲染器各写一份此刻的状态（`kill -USR1`），取进这次的结果（`dump-<时刻>.json`、`paint-<时刻>.json`）：和安卓按键机比较时数两次之间的按键和触摸（[40](40-testing.md) §9） |
| `power-sample[=秒]` | 每秒记一次 `current_now`（亮屏时的电流） |
| `power-report[=时刻]` | （整机）Shell 的电源日志从这个时刻（`@<unix 秒>`、`HH:MM`，默认 `power-start` 那时）起的表：什么叫醒了手机、醒着和挂起的时间、各自每小时掉多少电 |
| `check`、`facts` | 再核对一次板子（同 `setup` 里的）、再记一次事实 |
| `teardown` | 两条路都先把 `selftest`、`pixel` 调小后没调回的混音调回去。chroot：结束我们的所有进程，删掉 Shell 留在 Nura 内核里的 nftables 表、USB gadget 和 networkd 文件，用设的时候那个 alsaucm 拆掉 `setup` 记下的 UCM 设置（`... set _disdev Speaker set _verb Inactive`），放回固件路径，卸载全部挂载，删 cgroup，切回原来的控制台，启动 `setup` 停掉的服务；会话里结束掉的程序下次登录或重启时回来，声卡别的混音设置重启才复原。整机：结束套件的步骤，启动步骤停掉的单元。`--purge` 连套件、状态、结果一起删（chroot 还有镜像） |

**分离运行的步骤**（`selftest`、`pixel`、`bench`、`perf`；`on-phone.sh bg`、`status`、`log`；两条路一样）：步骤在自己的会话里跑，有 systemd 时还在自己的 scope 里（`systemd-run --scope`；整机上是委派的），SSH 登录结束时 logind 不会把它一起结束；它一开始就记下自己的 pid，不管怎么退出都写退出码，收到挂断或终止也记下，`status` 从不新开一次运行。`status` 既找不到退出码、也找不到步骤在跑时，说 `gone` 并打出手机上看到的（状态目录、每个 pid 文件和它的进程在不在、结果目录、相关进程的会话和 cgroup、logind 的 `KillUserProcesses`），`kario-phone.sh` 把这些和步骤输出的最后几行一起打出来（[41](41-design-gaps.md) §12.3）。`on-phone.sh scrub` 照 `facts` 的做法从任何文件里抹掉序列号、基带的身份和硬件地址。`on-phone.sh partitions` 列出手机上的分区、每个的字节数和板子文件给的角色，再列出板子文件里有、手机上没有的（`facts` 里也有这一节；A/B 布局上手机前要它，[43](43-phone-partitions.md) §3.2）。

**Nura 留着什么，我们的服务怎么连上**（chroot）：Nura 的 D-Bus、ModemManager、rmtfs、pd-mapper、tqftpserv（基带的那一套）、NetworkManager（SSH 经 USB 网络或 Wi-Fi）、bluetoothd、sshd 都留着。我们的 telephonyd 是 ModemManager 的客户端，系统总线上的 ModemManager 是 Nura 的（板子自己的镜像里也有一个，在这里不跑），所以不能停 Nura 的：`/run` 绑定进 chroot，我们的进程就在 Nura 的系统总线上（`/run/dbus/system_bus_socket`），telephonyd 以 root 调 ModemManager。chroot 里没有 systemd，Shell 自己起服务（`--services spawn`）：交互运行时它起的 telephonyd 用镜像 SKU 的基带后端（`modemmanager`），audiod 用板子的通话设置，自测和脚本照旧用模拟基带（它们拨的是模拟网络里的号码；`programs/shellcmd` 的 `privateModem` 和 `privateAudio`，单元测试 ✓）。Wi-Fi 归 Nura 的 NetworkManager，我们的 iwd 不起，设置里的 Wi-Fi 在 chroot 里用不了；移动数据：telephonyd 照样用接入点数据库经 ModemManager 连承载，但 chroot 里没有 systemd-networkd，Shell 不给移动网卡配地址，Nura 的 NetworkManager 可能也会自己去连基带的承载、配网卡，两边会不会抢**未验证**；蓝牙的设置连的是 Nura 的 bluetoothd（**未验证**）。Shell 发现 USB 控制器已经被别的 gadget 占着（Nura 的 USB 网络，整机上 phone-bringup 的）就不碰 USB：不建自己的 gadget，不加 USB 的防火墙（`shell/usb.go`，单元测试 ✓，去掉这层测试会失败）。

**你本人要先做的**：
1. 买手机：一加 6T（或 6）；红米 Note 4X 高通版（mido，原装屏，3 GB 或 4 GB 内存都行）。
2. 解锁：一加先把 OxygenOS 升级两次（两个槽都到最新），开发者选项里打开 OEM 解锁，`fastboot oem unlock`；红米申请小米的解锁，用 Mi Unlock 解。
3. 刷 Nura 之前先备份（[39](39-oneplus-6t.md) §3.5：TWRP 只在内存里跑，拷出 IMEI 和校准数据；一台 OxygenOS 11 的 6T 上 TWRP 起不来，改在 Nura 启动镜像的调试 shell 里备份，见 [39](39-oneplus-6t.md) §9.1）。刷 Nura：按[安装页](https://nura.eco/install/)下载 v26.06 的镜像（一加 6、6T 各用自己的，4X 用 Generic MSM8953），或者用 pmbootstrap 自己做；界面选「console」（没有图形界面，就不用停显示管理器），装上 SSH 服务；一加还要 `fastboot erase dtbo`。
4. 开 SSH：把构建机连开发板的公钥（`kario-board-test`）加到手机 root 的 `authorized_keys`，`PermitRootLogin prohibit-password`；或者用默认用户加 `--become doas`（doas 要免密）。
5. 连网：USB 线插构建机，Nura 的 USB 网络里手机是 `172.16.42.1`（套件的默认）；再在 Nura 里用 nmcli 连上 Wi-Fi：键盘占了 USB 口、或者量待机电流要拔掉 USB 时，经 Wi-Fi 用 `--phone root@<地址>`。
6. 键盘：蓝牙键盘在 Nura 里用 bluetoothctl 配对（之后 chroot 里的 phone-paint 直接读到它）；一加上 OTG 键盘用不了（同一份设备树，USB 只能当设备），4X 的 OTG **未验证**。
7. 构建：用这棵树构建板子自己的镜像（6T：`make yocto-build WORK=$HOME/yocto/fajita-work KASFILE=yocto/kas/phone-fajita.yml SKU=oneplus-fajita-t9`，[39](39-oneplus-6t.md) §4），chroot 和整机都用它；QEMU 的（`make yocto-build`）拿来对比；要跑网页视图的基准再 `make yocto-web-build`。

### 6.3 测试计划和要记的数（第 1–3 项从报告 002 起在一加 6T 上跑过，[39](39-oneplus-6t.md) §16；其余照本表还**未跑**）

| # | 测什么 | 怎么测 | 记什么 | 对照 |
|---|--------|--------|--------|------|
| 1 | 事实 | `setup` 里的 `facts` | 每台的 `facts.txt`：输入设备的名字和键位、DRM 的连接器和模式、背光、LED、电源、IIO、`/sys/power`（加上 `pm_wakeup_irq`、挂起失败的记录、每个按键唤醒源的设备的 `power/wakeup*` 和它的中断数）、RTC 的计数（`since_epoch`、`hctosys`）和唤醒、看门狗和上一次启动怎么结束的（journal 里看门狗、关机、重启的行，pstore 里内核控制台的最后几行）、UDC、声卡和 UCM（加上混音控件和 `quiet_controls` 的当前值）、基带那一套的进程、内核的 Landlock、seccomp、cgroup；逐项核对板子文件里 `unverified` 的值，确认了就从列表里删掉 | 板子文件 |
| 2 | 文本自测 | `selftest` | 通过、失败、跳过的用例数（JUnit）和总耗时；chroot 里跳过或失败的（没有 systemd 的 fd 存储和应用作用域，没有 iwd，VPN 没有 networkd）逐个列出 | QEMU 上的开机自测（约 20 分钟、180 个用例）、开发机（约 100 秒） |
| 3 | 像素自测 | `pixel` | 四遍各自的耗时和 `PHONE-GUI-FRAMES`；拿 SKU 面板那遍的 PNG 看排版（240 宽的逻辑尺寸，行更多） | 开发机的 `make pixel-selftest` |
| 4 | 真屏 | `shell-start`，用键盘走 [13](13-prototype.md) §4.1 的建议路线 | 从启动到 `PHONE-GUI-READY` 的秒数；`gui.log` 里动画的帧耗时（p50、p95、晚了的帧）；留黑的行够不够（状态栏避开刘海、软键避开圆角） | 4X 对 6T：A53 对骁龙 845 |
| 5 | 内存 | `mem` | 进程数、每个进程的 PSS、总数、`MemAvailable` | QEMU 上 23 个进程共 234.0 MB（其中模拟的云端服务 44.6 MB） |
| 6 | 打电话、发短信 | `shell-start` 以后拨出、接听、挂断、发收短信、SIM 卡 PIN、紧急号码 | 每项通不通；telephonyd 的日志里对 ModemManager 的调用和错误；通话的声音（Shell 起的 audiod 照板子 `[audio]` 的通话设置切 UCM，见 §6.2） | `make mm-selftest` 的 64 个用例（模拟的 ModemManager） |
| 7 | 挂起和待机电流 | 拔掉 USB，`power-start`，息屏一小时以上，`power-stop`；开着 Wi-Fi 和飞行模式各一次；Nura 自己待机一次做对照 | 平均电流（mA）和功率、电量的变化、挂起次数、唤醒源；来电、闹钟能不能叫醒 | Nura 自己的待机；电池 3300 / 3700 / 4100 mAh |
| 8 | 亮屏电流 | `power-sample=60`，待机画面亮着，亮度 50% | 平均电流 | 同一台上 Nura 的控制台 |
| 9 | 基准 | 网页视图的镜像上 `bench` | 冷启动、内存、空闲时的 CPU | [15](15-web-vs-semantic-benchmark.md) 的实测 |

数字写进验证基线（57（内部文档）），发现的问题写进本节、§7.4 和对应的主题文档。

## 7. KaiOS 手机：从引导开始替换，还是对接系统底座（2026-11 调研）

拿到一台 KaiOS 手机，有两条路：**(a) 对接底座**：留着厂商的引导程序、内核和厂商分区，只把 Gecko 和 Gaia 换成我们的用户态，经安卓的 HAL 用硬件（Ubuntu Touch、Sailfish OS 在安卓手机上用 Halium / libhybris 就是这么做的）；**(b) 从引导开始替换**：主线内核加我们整套系统，和骁龙 662 / 460 的做法一样（R16）。下面来自公开资料和本地的主线内核源码（6.18），**没有上过 KaiOS 真机**。

**结论：走 (b)，只做已经有主线移植的机型；(a) 不做。** 按 Nura 的设备列表，KaiOS 手机现在都没有维护中的主线移植（第 4 条），所以近期不在 KaiOS 手机上做，真机测试先用 §6 的手机。理由：
1. **(a) 也省不掉刷引导分区**。Halium 要按 systemd 的要求改内核配置、重编内核、刷自己的 boot 镜像；KaiOS 手机的引导程序锁着，只认厂商签名的 boot。能写 boot 的办法（EDL、解锁、2780 Flip 的 `fastboot oem sudo`）两条路是同一个：最难的一步都要走，(a) 走完还多背一层厂商用户态。
2. **厂商内核太老，我们的系统在上面起不来**。KaiOS 2.5 的诺基亚 8110 4G 是 3.10 内核；我们镜像里的 systemd 259 要 5.4 起（它的 README 叫「最低基线」），沙箱、声音环、媒体表面用的 Landlock、cgroup 冻结器、memfd 也都比 3.10 新（§7.5）。
3. **没有现成的 Halium**。Halium 只有对应安卓 7.1、9–13 的版本，Ubuntu Touch 20.04 起的新移植要 9.0 以上；KaiOS 2.5 的底座是安卓 6。libhybris 还要先按补丁重编安卓的 bionic 和 init，KaiOS 手机没有 LineageOS 的设备树可编。
4. **主线在这几台机上有过移植，但现在没人维护**。按 Nura 的设备列表（[Devices](https://wiki.nura.eco/wiki/Devices)，2026-11-14 查）：诺基亚 8110 4G、6300 4G、8000 4G、2780 Flip 的移植都在「已归档」（archived）里，不再支持；还在支持类别里的 KaiOS 手机只有 2720 Flip，属于「downstream」，用厂商的 3.10.49 内核，功能很少；通用包 `qcom-msm8909`（骁龙 210）在「testing」类，它能不能起这几台诺基亚**未验证**。2022 年移植时按键、Wi-Fi、蓝牙、充电、屏幕、背光都能用，基带经 QRTR 和 rmtfs 起来，设备树还留在社区的 msm8916-mainline 内核里；2780 Flip 的设备树在 msm89x7-mainline 内核里（§7.2）。telephonyd 的 ModemManager 后端、phone-paint 的 DRM 和 evdev 正好接在这条路上，但在 KaiOS 手机上走 (b) 要我们自己接着做这些已归档的移植。
5. **安全更新**。(a) 的内核和 HAL 停在厂商最后一版，我们的系统更新（[25](25-system-update.md)）只能更新用户态；(b) 跟着主线和长期支持版本。

(a) 只留作退路：某一类硬件在主线上始终没有驱动时，在管它的那个服务里加一个厂商后端（[11](11-platform-architecture.md) §16 的做法），而不是把整个系统放到厂商底座上。厂商内核本身（不带安卓的底座，内核照样由我们加片段构建）2026-12-05 起是支持的：基于 GKI 的 5.10 起正式支持，5.4–5.9 逐个看；内核契约、三档和要另写后端的几类硬件见 §8.10。KaiOS 手机的 3.10、4.x 在 5.4 以下，还是不支持。

不管走哪条路，KaiOS 手机都只当测试机：内存都是 512 MB，比我们最小的内存档还小一半，放不下网页视图（§7.2）；分区表也没有 A/B，我们的系统更新要重新安排分区（§7.3）。

### 7.1 KaiOS 的结构

KaiOS 从 Firefox OS（B2G）分出来，分三层：Gaia 是 HTML / JS 写的界面和应用；Gecko 是网页运行时，兼做设备接口；Gonk 是底座：Linux 内核加安卓的 HAL、厂商的二进制库和 rild 这类守护进程。没有 ART，跑不了安卓应用；Gecko 自己就是「system_server」，直接调安卓的 HAL。

| 层 | KaiOS 2.5 | KaiOS 3.x | KaiOS 4.0 |
|----|-----------|-----------|-----------|
| 运行时 | Gecko 48 | Gecko 84 | Gecko 123 |
| Gonk 的安卓底座 | 安卓 6.0：厂商库和系统在同一个 system 分区 | 安卓 10：厂商库在单独的 vendor 分区（Treble） | 安卓 14 |
| 内核 | 3.10（诺基亚 8110 4G） | 4.x（**未验证**） | 安卓 14 支持的 GKI 内核是 5.10–6.1，这一代机型用哪个**未验证** |
| 基带 | rild 的套接字，Firefox OS 的做法（KaiOS 2.5 原样沿用**未验证**） | Gecko 的 `nsRilWorker` 经 HIDL 调 `android.hardware.radio@1.1::IRadio` | 安卓 13 起改调 `IRadio` 1.6（同一个文件） |
| 显示 | Firefox OS 的 `GonkDisplay`：帧缓冲或 hwcomposer（**未验证**） | `GonkDisplay`：帧缓冲（fbdev）、DRM 或 hwcomposer 加 gralloc，按机型选 | 同左 |
| 按键 | Firefox OS 起 Gecko 里就带着一份安卓的 InputReader（**未验证**） | Gecko 里带着一份安卓的 EventHub、InputReader、InputDispatcher，读 evdev | 同左 |
| 第一台机 | 诺基亚 8110 4G | 诺基亚 2760 Flip | TCL Flip 4（高通 SM4635，5G） |

所以按键这一项两条路一样：厂商内核也把键盘报成 evdev。

### 7.2 KaiOS 手机的芯片，主线做到了哪一步

| 芯片 | 机型（举例） | CPU | 主线内核（6.18，本地源码查过） | 社区移植 | 刷机的门 |
|------|-------------|-----|------------------------------|---------|---------|
| 骁龙 205（MSM8905） | 诺基亚 8110 4G、2720 Flip、800 Tough，CAT B35 | 2 × Cortex-A7，只有 32 位 | MSM8909 一族的驱动在主线里（引脚、时钟、互连、基带的 PIL、调频、温控），SoC 和整机的设备树没有 | Nura 的 nokia-argon（8110 4G，2022 年合入：按键、Wi-Fi、蓝牙、充电、屏（SPI 屏，`panel-mipi-dbi`）、背光、基带，引导用 lk2nd）现在「已归档」，不再支持；msm8916-mainline 内核（6.12）里还有 `qcom-msm8905-nokia-argon.dts`。2720 Flip（nokia-beatles）在「downstream」类，用厂商的 3.10.49 内核 | EDL：BananaHackers 收集了签名的 firehose 加载器；8110 4G 经 EDL 刷解锁包后能 `fastboot oem unlock-go` |
| 骁龙 210（MSM8909） | 诺基亚 6300 4G、8000 4G | 4 × Cortex-A7，只有 32 位 | 同上 | Nura 的 nokia-leo（6300 4G）、nokia-sparkler（8000 4G）2022 年合入，现在都「已归档」，不再支持；社区内核里还有两台的设备树；Nura 的通用包 `qcom-msm8909` 在「testing」类，能不能起它们**未验证** | EDL 加载器有（美版除外） |
| 骁龙 215（QM215，和 MSM8917 几乎一样） | 诺基亚 2780 Flip，Alcatel Go Flip 4（KaiOS 3.x） | 4 × Cortex-A53，64 位 | MSM8917 的 SoC 设备树、时钟、引脚、显示（mdp5）都在，QM215 整机的设备树没有 | Nura 原来的 nokia-weeknd 用移植者自己的 6.4-rc4 分支，内核源码没了，准备 v25.12 时从软件仓库删掉，设备列表里是「已归档」；现在 msm89x7-mainline 内核（v7.1.3，2026 年 7 月）里有 `qm215-nokia-weeknd.dts`，写上了矩阵键盘、两块 SPI 屏（`panel-mipi-dbi-spi`）、背光、基带、Wi-Fi 和蓝牙（wcnss）、声卡、PMIC 的充电和电量计、振动器，Nura 的通用包 `device-qcom-msm89x7`（arm64，「testing」类）认 `qcom/qm215-*` 的设备树；哪些真能用**未验证** | 2780 Flip（美版 TA-1420）：fastboot 下先 `fastboot oem sudo`，就能刷 `avb_custom_key`、vbmeta、boot、system，社区的教程把 lk2nd 刷进 recovery；HMD Device Kit 也能刷大部分分区。有人解锁成功，说按理能起「arm32-binder64」的安卓通用系统镜像（也就是厂商用户态是 32 位的），但他没能起到正常系统（**未验证**） |
| 展锐 SC9820E、SC7731E | JioPhone 系列、Orange Sanza 2 | — | 没有 | 没有找到 | **未验证** |
| 联发科 MT6731（另有 3G 的 MT6572） | 南亚、非洲的一些机型 | 4 × Cortex-A53（MT6731） | MT6731 没有；MT6572 只有最基本的 dtsi | 没有找到 | **未验证** |
| 高通 SM4635（KaiOS 4.0） | TCL Flip 4 | — | **未验证** | 没有找到 | **未验证** |

有过主线移植的是两族，但 Nura 现在都不维护这些机型的移植（只有 2720 Flip 有厂商内核的 downstream 移植）。MSM8905 / 8909（诺基亚的五台、CAT B35）：社区内核里有整机的设备树，2022 年就打通过基带，刷机有 EDL 这条路；它们是 32 位的 Cortex-A7，而我们的镜像现在只有 arm64（ARMv8.0 调优，§3），沙箱和渲染器的 seccomp 也只写了 aarch64 和 x86_64 的架构号，所以先要加一个 armv7 的构建（§7.4）。QM215 的诺基亚 2780 Flip 是 64 位的 A53，我们的 arm64 镜像直接能跑，用 fastboot 就能刷，但它的主线移植各部分能不能用还没人写清楚（**未验证**）。屏是 2.4–2.8 寸 240×320，正好是 `bar-t9` 形态的逻辑尺寸（480×640 按 2 倍画，`shell/device.go`），按 1 倍画就是同一个版面。

**内存是硬伤**：这四台诺基亚（8110 4G、6300 4G、8000 4G、2780 Flip）都只有 512 MB 内存、4 GB 存储。我们最小的内存档是 1 GB（`tools/sku.py` 的 `MEMORY` 只认 1g–4g）；QEMU 上 23 个进程共 234.0 MB，去掉模拟的云端服务约 190 MB（§4）；网页进程的内存上限最低 384 MB，因为 WPE 打开一个普通页面就要约 250 MB（`shell/webview.go`）。按这几个数估，512 MB 的手机上放不下网页视图，只能跑语义界面的应用（估算，**未验证**）。所以它们只当测试机，测基带、按键、屏、挂起和电流；要加一个 512 MB 的内存档，在这一档上关掉网页节点（**未实现**）。

### 7.3 两条路逐项对比

| 项 | (a) 对接底座 | (b) 从引导开始替换 |
|----|-------------|------------------|
| 换掉什么 | Gecko、Gaia；boot 也要换（内核按 systemd 的要求重配，initramfs 换成我们的） | 内核、initramfs、根文件系统 |
| 留着什么 | 引导程序、各子系统的固件、厂商库（KaiOS 2.5 在 system 分区，3.x 在 vendor 分区）、安卓的 init 和 rild 这些厂商服务 | 引导程序（或在它后面链式引导 lk2nd）、各子系统的固件分区：基带、Wi-Fi 的固件开机时从手机自己的分区读 |
| 刷机的前提 | 能写 boot：EDL 加载器或解锁（2780 Flip：`fastboot oem sudo`） | 同左 |
| 内核 | 厂商的 3.10 / 4.x，停在最后一版 | 主线加这台机的设备树和少量补丁 |
| 怎么用硬件 | libhybris 把链接 bionic 的厂商库加载进我们的进程；Treble 的机型（KaiOS 3.x）上，做成独立服务的 HAL 也可以用 libgbinder 直接讲 HIDL，不经 libhybris；两种都要先起一个精简的安卓（Halium 的做法） | 主线驱动：DRM、evdev、ALSA、电源类、LED 类、QRTR |
| 基带 | KaiOS 2.5：rild 套接字上的 RIL 报文；3.x：HIDL 的 `IRadio` | QMI 经 QRTR，ModemManager 管（rmtfs 替基带读写它的分区） |
| 显示 | 帧缓冲（`/dev/graphics/fb0`）或 hwcomposer 加 gralloc | DRM/KMS；SPI 屏是 `panel-mipi-dbi` |
| 声音 | 安卓的音频 HAL（`audio.primary.*.so`）经 libhybris | ALSA；这几台机的声卡在主线上齐不齐**未验证** |
| 按键 | evdev（厂商内核也这样报） | evdev |
| 振动 | 安卓内核的 LED 类振动器（`/sys/class/leds/vibrator`，[20](20-audio.md) §4.1） | 主线上振动器是输入设备的力反馈（`FF_RUMBLE`）；`hal/vibrator` 两种都认，力反馈这一种**未上真机** |
| 沙箱 | 缺 Landlock 和 cgroup v2 的大部分，3.10 上还缺 memfd（§7.5） | 七层全有，和 QEMU 上一样 |
| init | systemd 259 起不来（要 5.4 起），得换 init 或用老版本 | systemd 现成 |
| 安全更新 | 内核和 HAL 都没有 | 跟着主线和长期支持版本 |
| 系统更新的分区 | 厂商的分区表没有 A/B：8110 4G 用安卓的 recovery 装签名的 update.zip，2780 Flip 只有一个 boot（另有 recovery、vbmeta、dtbo）。我们的 A/B 由 initramfs 选槽，不靠引导程序（[25](25-system-update.md) §0），但要两个系统槽加状态、数据两个分区：要么重写分区表，要么把 system 当一个槽、从 userdata 里切出另一个（**未验证**）；内核留厂商的，也就没有内核更新 | 照 Nura 的做法，lk2nd 写进 boot（2780 Flip 上是 recovery），系统镜像写进 userdata，里面用 msdos 分区表再分；我们的两个槽、状态、数据分区都能放在那里，一个槽约 460–490 MB（[25](25-system-update.md) §3），4 GB 存储放得下。lk2nd 按 extlinux.conf 起内核，换内核和 initramfs 这一步还没有 A/B（**未实现**） |
| 内存 | 512 MB（§7.2），还要多养一个精简的安卓（安卓的 init、servicemanager、HAL 服务、rild），多占多少**未验证** | 512 MB，只有我们自己的进程 |
| 每台机的活 | 构建 Halium（没有现成的设备树）、调 libhybris、写 RIL 后端、渲染器的帧缓冲输出、沙箱降级 | 设备树、屏的初始化序列、SKU |

### 7.4 我们的代码各要加什么

| 部分 | (a) 对接底座 | (b) 从引导开始替换 |
|------|-------------|------------------|
| `hal/` | 灯、背光、电量在厂商内核上也是 sysfs 的设备类，大多能用；高通的厂商内核常把背光做成 LED 类的 `lcd-backlight`，`hal/backlight` 没有背光类设备时认它（单元测试 ✓，厂商内核上**未上真机**）；3.10 内核的 USB 设备模式是安卓自己的 `android_usb`，不是 configfs，`hal/usbgadget` 要另写（**未验证**）。要用 HAL 库的那几类，后端不能把厂商库加载进 Shell：起一个单独的 HAL 宿主进程（libhybris 在它里面），`hal/` 的后端是它的客户端，宿主像 `phone-usbshared` 那样降权 | 不用新接口；主板配置写上 LED、背光的名字；振动已收进 `hal/vibrator`（LED 类和输入设备力反馈两种） |
| telephonyd | 新后端，实现 `Modem` 接口（和 `SimModem`、`MmModem` 并列）：KaiOS 2.5 讲 rild 套接字（oFono 的 rilmodem、Jolla 的 ril 驱动是先例）；3.x 讲 HIDL 的 `IRadio`（libgbinder-radio，Sailfish 的 ofono-binder-plugin 是先例；[11](11-platform-architecture.md) §16 留的就是这个后端）；主板配置的 `modem` 加一个值 | 不用加，ModemManager 后端现成；要在真机上验证 QRTR、rmtfs 和基带启动（Nura 现在用 `soc-qcom-msm8916` 包里的基带部分：`msm-modem`、通话声音的 `q6voiced`；QM215 用 `soc-qcom-msm89x7-modem`） |
| 渲染器（phone-paint） | 新输出：帧缓冲（mmap `/dev/fb0`，翻页用 `FBIOPAN_DISPLAY`），或者经 HAL 宿主进程走 hwcomposer；按键照旧读 evdev | DRM dumb buffer 现成；240×320 的屏按 1 倍画：整机类主板写 `[display] scale = 1`（下文，单元测试 ✓，**未上真机**） |
| 沙箱 | 按探测结果降级（§7.5，单元测试 ✓，老内核上**未上真机**） | 不用改；armv7 要补 `sandbox` 的 `seccomp_arm.go`（`AUDIT_ARCH_ARM`、32 位的系统调用号）、`helper_arm.go`（32 位 ARM 和 x86_64 一样还有不带 at 的路径调用，要另外挡住）和渲染器 `seccomp.rs` 的 32 位 ARM；2780 Flip 是 arm64，不用补 |
| 构建 | armv7 的用户态，加上安卓那一半（Halium） | armv7（MSM8905 / 8909）或 arm64（QM215）的 Yocto 机型；Go、Rust 都能编 armv7 |
| SKU | 「整机」类主板（下文；KaiOS 机的键在设备树里），`modem` 写 RIL 的后端；`MEMORY` 加 512 MB 一档；按 1 倍画写 `scale = 1` | 「整机」类主板已经有了（下文，原型）；KaiOS 机的键是整机设备树里的矩阵键盘，板子文件的 `[keymap]` 把它的键码对到 Kario 的键（下文，单元测试 ✓，**未上真机**）；内存档同左 |

**整机类主板（`class = "phone"`，原型：生成器、Shell、渲染器的单元测试 ✓；一加 6T 的板子 2026-11-21 起在真机上用过，chroot 和整机都有，[39](39-oneplus-6t.md) §16；另外两台**未上真机**）**：主板就是整部手机，屏、触摸屏和按键是它自己的，键盘接 USB 或蓝牙。三台的板子文件是 `sku/boards/oneplus-fajita.toml`、`oneplus-enchilada.toml`、`xiaomi-mido.toml`，SKU 是 `oneplus-fajita-t9`、`oneplus-enchilada-t9`、`xiaomi-mido-t9`（九宫格形态，2 GB 内存档，标准版）。板子的字段：

| 字段 | 意思 | 谁用 |
|------|------|------|
| `class = "phone"` | 整机：SKU 不写屏和键盘；没有接线、叠加层和 Yocto 机型 | `tools/sku.py` |
| `compatible` | 设备树根节点的 compatible | 套件核对手机是不是这块板 |
| `nura` | Nura 的设备名（`oneplus-fajita`、`qcom-msm8953`） | 文档、`phone.env` |
| `[display]` 的 `width`、`height`、`width_mm`、`height_mm` | 面板的像素和物理尺寸（毫米数来自设备树或驱动的模式） | 生成器核对长宽比和字的大小；整机的 `sku.json` 的 `width_mm`、`height_mm`（画的面积的，留黑的行按比例去掉）：Shell 定网页的缩放 |
| `[display]` 的 `scale` | 每个逻辑像素几个物理像素 | `sku.json` 的 `scale`：Shell 排版、渲染器画 |
| `[display]` 的 `inset` | 上下各留黑多少行（刘海、圆角） | `sku.json` 的 `height` 减去两份；phone-paint 把画面放在面板正中，留黑的行就在上下（`kms::letterbox`）；触摸屏也盖着它们，落在那里的手指 phone-paint 算在画面紧挨着的边上（[23](23-renderer-protocol.md) §3 `hit` 的 `inset`） |
| `[display]` 的 `id`、`name`、`panel`、`touchscreen` | 屏的名字，面板、触摸屏的 compatible | `sku.json` 的 `display`、文档、`facts`；`touchscreen` 还有 `sku.json` 的 `touch`（渲染器读触摸屏），生成器核对它的驱动编进了机器的内核（§2） |
| `[input]` 的 `buttons` | 手机自带键的输入设备名 | `facts` 核对 |
| `[input]` 的 `sound_switch` | 硬件声音开关的输入设备名：三档的滑块（响铃、振动、静音，报 `ABS_SND_PROFILE`），或两档的静音开关（gpio-keys 的 `EV_SW` `SW_MUTE_DEVICE`：置位是静音，否则响铃；要是它自己的一个 gpio-keys 设备，不和音量键放在一起，渲染器按名字认它）；没有开关的板子不写；不是整机的板子 `[input]` 里只能写它、`lid` 和 `keys`（§2） | `sku.json` 的 `sound_switch`：握手时交给渲染器，渲染器读它的位置报给 Shell（[20](20-audio.md) §4.1），自测的 `require-sound-switch` 看它；`phone.env` 的 `KARIO_SOUND_SWITCH`，`facts` 核对；生成器核对它是设备名、不是 `buttons` 里的键 |
| `[input]` 的 `keys` | 板子自己的键（`keys.toml` 的键名，不含电源键；6T 是 `vol-up`、`vol-down`） | `sku.json` 的 `factory`：产线的硬件测试要按的键（[40](40-testing.md) §10） |
| `[input]` 的 `rescue_keys` | 开机时进救援模式的键（§2；6T 不写，是音量下和电源键） | `partitions.conf` 的 `rescue_keys=`：initramfs 的救援模式等这几个键（[43](43-phone-partitions.md) §8.4） |
| `[keymap]` | 自带键盘（KaiOS 机的矩阵）的键码 → `keys.toml` 的键名（下文） | `sku.json` 的 `keymap`：Shell 核对，握手时交给 phone-paint |
| `unverified` | 要上真机确认的值（字段或「表.字段」） | 生成器核对它们都存在；`facts` 指出去哪里看 |
| `modem`、`gnss`、`ims`、`gpu`、`power_key`、`[leds]`、`backlight`、`light_sensor`、`[audio]` | 和其他主板一样 | 同 §2、§3 |

三台的值（「源码」是从主线 6.18 的设备树或驱动里读的，不是在手机上看的；**未验证** 的都在 `unverified` 里）：

| | 一加 6T | 一加 6 | 红米 Note 4X |
|---|---|---|---|
| compatible | `oneplus,fajita`（源码） | `oneplus,enchilada`（源码） | `xiaomi,mido`（源码） |
| 屏 | 1080×2340，68 × 148 mm（源码：设备树里触摸屏的尺寸） | 1080×2280，68 × 145 mm（源码：驱动的模式） | 1080×1920，68 × 122 mm（按 5.5 寸算，**未验证**） |
| 缩放、留黑 | 4.5，上下各 80 行（**未验证**） | 4.5，上下各 80 行（**未验证**） | 4.5，不留 |
| 画的面积（逻辑尺寸） | 1080×2180（240 × 484.4） | 1080×2120（240 × 471.1） | 1080×1920（240 × 426.7） |
| 面板驱动 | `samsung,s6e3fc2x01`：Nura 的内核，主线 6.18 没有（**未验证**） | `samsung,sofef00`：主线有（源码） | 五家之一，Nura 的内核 |
| 触摸 | `syna,rmi4-i2c`（源码，**未验证**） | 同左 | `edt,edt-ft5406` 或 Goodix（**未验证**） |
| 键 | `pm8941_pwrkey`、`Volume keys`（源码，**未验证**） | 同左 | `pm8941_pwrkey`、`pm8941_resin`、`gpio-keys`（源码，**未验证**） |
| 声音开关 | `Alert slider`（源码，**未验证**） | 设备树里有，板子没写 | 没有 |
| 通知灯 | 没有 | `rgb:status`，绿（源码，**未验证**） | `green:indicator`（**未验证**） |
| 手电筒 | `white:flash`：`pmi8998_flash` 的白灯（源码，**未验证**，§9.3.1） | 没写（设备树和 6T 共用 `sdm845-oneplus-common.dtsi`） | 没写 |
| 背光、电池、振动 | 自己找（主线里叫 `ae94000.dsi.0`、bq27411；振动只在 Nura 的内核） | 同左 | 自己找（主线 6.18 都没有，靠 Nura 的内核） |
| 基带、定位 | `modemmanager`，定位经 ModemManager（**未验证**）；`ims = "81voltd"`（**未验证**） | `modemmanager`，定位经 ModemManager（**未验证**）；没写 `ims`（还没有 Yocto 机器） | 同左；移动数据**未确认** |
| NFC、指纹、光线传感器 | NFC 是 `netlink`（只读卡，**未上真机**）；另两样不写 | 不写 | 不写 |

**缩放为什么是 4.5**：我们的版面按 480×640 按 2 倍设计，也就是 240 × 320 个逻辑像素。三台都是 1080 宽、约 400 ppi：1080 / 4.5 = 240，横向和九宫格直板一模一样——同样的列、同样的折行、文档的 32 列、主菜单的 3 列——只是竖向多了行（6T 去掉留黑后 484 行，4X 427 行，目标机 320 行）。一个逻辑像素在这几块屏上是 0.28 mm，在目标机的 2.8 寸屏上是 0.178 mm：正文（11 个逻辑像素）的字高 3.1 mm，约是目标机的 1.6 倍，接近安卓的最大字号，伸直手臂也看得清。比过的另外三种：按 2 倍放在中间（渲染器现成的做法）只占屏宽的 44%，一个逻辑像素 0.126 mm，正文 1.4 mm、最小的字 1.1 mm，太小；3 倍（安卓 xxhdpi 一类）是 360 × 780 个逻辑像素，字和目标机一样大（0.189 mm），但横向是另一个版面，测不出目标机上的排版；4 倍的线更锐，可 270 宽，同样换了版面。生成器要求一个逻辑像素在 0.15–0.36 mm（§2），2 倍在这几台上过不了。要看按目标机的像素数画的耗时（渲染器的开销和目标机一样），用 `--device bar-t9`：480×640 按 2 倍放在中间。开发机上也能看整机的样子：`phone-shell --device bar-t9:1080x2180@4.5`（`DeviceByID` 认 `@缩放`）。

**HID 键盘和手机自带的键**：phone-paint 读 evdev，映射和开发机上 `make run`、`make preview` 一样（[13](13-prototype.md) §4）：

| 键 | Kario 的键 |
|----|-----------|
| F1 或 Tab | 左软键（选项） |
| F2 | 右软键 |
| Enter（含小键盘的） | OK |
| Esc | 返回 |
| Backspace | 清除 |
| F5 | 通话（绿键） |
| F4 | 挂断、回待机（红键；手机有电源键，所以它不兼电源键） |
| F3 | 切换应用 |
| 方向键 | 方向 |
| F6 或 Ctrl+空格 | 输入法中 / 英 |
| F7 | 符号表 |
| F8、F9；F10–F12 | 音量下、上；播放暂停、上一首、下一首 |
| 数字、`*`、`#`（Shift+8、Shift+3 或小键盘） | 九宫格的键，按住 600 ms 是长按 |
| 字母、标点 | 直接打字，按住 Shift 是大写（HID 键盘没有我们全键盘的 Fn 层） |
| 鼠标 | 滚轮移动焦点，左键 OK，右键返回，中键选项 |
| 电源键（`pm8941_pwrkey`） | 短按亮屏、息屏（闹钟响着时是稍后提醒），按住 600 ms 是电源菜单；没接键盘时音量键在菜单里移动、电源键选择（[18](18-nokia-form-factors.md) §5.1 的「怎么关机」） |
| 音量上、下（gpio-keys、`pm8941_resin`） | 音量；通话中是通话音量，按输出记（听筒、免提、耳机），最低一档不静音，提示条「通话音量」；板子的 UCM 没给通话所在的输出音量控件时还是铃声音量（6T 的免提就是这样，[20](20-audio.md) §10），**未上真机** |
| 触摸屏（`syna,rmi4-i2c`） | 第二种输入，换成按键：点一行是焦点加 OK，点软键栏是软键，上下拖移动焦点，从左边缘往右划是返回（[10](10-keyboard-interaction-model.md) §2.1） |
| 提醒滑块（gpio-keys「Alert slider」，6T） | 声音模式：上静音，中振动，下响铃（[20](20-audio.md) §4.1，**未上真机**） |
| 霍尔传感器 | 不用 |

**两个决定**：
- 音量键不兼作上下方向：电源键的短按要留着亮屏、息屏（待机电流就靠它），只有上下、没有 OK 和返回，什么也操作不了；通话时音量键要调听筒音量；蓝牙键盘闲一会儿就断开、一按又连上，键的意思跟着键盘在不在变，测试时更乱。交互测试接键盘，无人值守的那部分（自测、基准、待机）经 SSH，不用键。
- 触摸屏是第二种输入，只换成按键（2026-11-25 起；之前不读它）：每个手势都是一个已有的键（焦点加 OK、软键、方向键、返回），键盘导航还是唯一的路，它的毛病照样测得出来；6T 上不接蓝牙键盘也能翻页、打开和返回。打字和 PIN 用屏幕上的键盘（SKU 配了触摸屏、手机上没有能打字的键时才出，`shell/softkeypad.go`，[10](10-keyboard-interaction-model.md) §2.1），键盘锁着时除了来电、闹钟不理触摸，通话中贴着耳朵时（没有距离传感器）除了响着的来电和「挂断」不理触摸，按音量键或按住屏幕一秒唤醒，触摸不点亮屏幕（[10](10-keyboard-interaction-model.md) §2.1）。

**整机自带的键盘（`[keymap]`，单元测试 ✓，**未上真机**）**：上面的映射假定键盘是 HID 键盘，手机自己只有电源键和音量键。KaiOS 一类的手机的键是整机设备树里的矩阵键盘，键码由这块板子自己定（比如左右软键报 `KEY_MENU`、`KEY_BACK`，绿键报 `KEY_SEND`，红键报 `KEY_POWER`，数字报数字行的 `KEY_1`…），phone-paint 的表不认识它们。板子文件用 `[keymap]` 写出内核报的键码（十进制）对应 `keys.toml` 里的哪个键，把这台手机键盘上的键列全，键码本来就是我们的那几个也列上：

```toml
[keymap]
139 = "soft-left"   # KEY_MENU
158 = "soft-right"  # KEY_BACK
231 = "call"        # KEY_SEND
116 = "end"         # KEY_POWER: the red key is the power key too (no power_key)
352 = "ok"          # KEY_OK
2 = "1"             # KEY_1
```

- `tools/sku.py` 核对：只有整机能写（模块键盘的键码由它的矩阵生成）；键码是 1–767（`KEY_MAX`）的十进制数；键名在 `keys.toml` 的 `[keys]` 里（为此加了 `power`，`KEY_POWER`）；形态要的键都在表里（和模块键盘一样：左右软键、OK、返回、清除、通话、挂断、方向键，九宫格另要 0–9、`*`、`#`，全键盘另要 26 个字母、空格、Shift）；`unverified` 可以标某个键码（`keymap.139`）。写了表的整机，`sku.json` 里是 `keypad = "builtin"` 和按键码排好的 `keymap`；`tools/sku_test.py` 每条规则各有一个写错的例子。
- Shell 读 `sku.json` 时再核对一遍（坏的表让 phone-shell 起不来，和不认识的形态一样），把它换成「报的键码 → 那个键在我们这里的键码」（`keys.toml` 的键码，`shell/sku.go` 的 `keyCodes`，`tools/sku_test.py` 核对两边一样），握手时放在 `device` 的 `keymap` 里交给渲染器（[23](23-renderer-protocol.md) §1）；`--device` 换形态时也带上（手机的键不跟着画法变）。单元测试：`TestBoardKeymap`、`TestKeymapHandshake`。
- phone-paint 读到每个按键先查这张表，换成我们的键码再走原来的路：九宫格的长按、软键、挂断键兼电源键都和模块键盘一样（`kms.rs` 的 `a_boards_keymap_reads_its_keys_as_ours`）。只换表里列的键码，别的照原样读；接上的 USB、蓝牙键盘也查同一张表，所以表里只写这台手机键盘的键码。输入设备只要有表里的任何一个键就当键盘读：矩阵键盘可能没有 Enter，原来只认有 Enter、电源键或音量键的设备（`input.rs` 的 `a_matrix_keypad_is_a_keyboard_by_its_keymap`）。
- phone-gui 不读这张表（**未实现**）。现在还没有哪块整机板子写了 `[keymap]`：没有 KaiOS 机的板子（§7.7），键码要从那台机的设备树里抄，再上真机核对。

**Shell 怎么用新字段**：`sku.json` 多了 `width`、`height`、`scale`（`shell.SKU`）。`SKUDevice` 用面板的尺寸和缩放替换形态自己的，文档的列数按逻辑宽度换算（`Device.WithScale`）；握手时交给渲染器，phone-paint 照着画，面板比它大就放在正中（留黑的行）。单元测试：`TestWholePhoneSKU`、`TestWholePhoneHandshake`（握手里的尺寸、主菜单 3 列、网页的面积按 4.5 倍算），`kms.rs` 的 `letterbox` 加了整机的一条。2026-12-16 起 `sku.json` 还有画的面积的毫米数 `width_mm`、`height_mm`（6T 是 68×137.88：148 毫米高的面板去掉 160 行留黑的），网页的缩放按它们算，不再用界面的 4.5（6T 的网页从 228 CSS 像素宽变成 392，[14](14-tui-route-and-app-framework.md) §5；`TestWebPageScale`，`TestWholePhoneHandshake` 也核对网页是 360–412 CSS 像素宽；两个只写一个、负数、没有面板的像素却写了毫米数的 `sku.json` Shell 不收）。2026-12-16 起 `sku.json` 还有画的面积的毫米数 `width_mm`、`height_mm`（6T 是 68×137.88：148 毫米高的面板去掉 160 行留黑的），网页的缩放按它们算，不再用界面的 4.5（6T 的网页从 228 CSS 像素宽变成 392，[14](14-tui-route-and-app-framework.md) §5；`TestWebPageScale`，`TestWholePhoneHandshake` 也核对网页是 360–412 CSS 像素宽；两个只写一个、负数、没有面板的像素却写了毫米数的 `sku.json` Shell 不收）。另外两处是为 chroot 改的（§6.2）：Shell 不碰别的 gadget 占着的 USB 控制器（`TestUSBLeavesAForeignGadgetAlone`），交互运行时自己起的 telephonyd 用 SKU 的基带后端（`TestPrivateTelephonyFollowsTheSKU`）。

**整机还缺的**（都**未实现**）：
- audiod 切 UCM：手机的声卡要按场景（放音、通话、耳机）设混音。一加 6T 的整机镜像里写好了（[20](20-audio.md) §10：听筒通话在报告 008、009 里有声，免提在 009 里没有外放，改法**未上真机**），别的手机要在设备配置里给它们的 `--ucm-*`；chroot 用的 QEMU 镜像里没有 alsaucm，也不带这些参数，还是靠 Nura 的 alsaucm 照板子的 `[audio]` 先设好 `HiFi` 和 `Speaker`（Shell 自己起的 audiod 放到 `[audio]` 的 `pcm`），通话的声音要手动切「Voice Call」。
- 距离传感器（通话时贴脸息屏）：`hal/sensor` 经 IIO 或传感器程序读它，Shell 只在通话贴着耳朵时开，贴着脸时关掉面板和背光（屏幕对 Shell 算亮着：不锁屏、不挂起，渲染器留着它的帧），触摸什么也不按，离开脸再亮；电源键照「按电源键挂断电话」挂断或点亮面板，音量键调音量、不点亮（§8.6.1，[19](19-core-apps.md) §5.6，单元测试 ✓，**未上真机**）；一加的在 SLPI 后面，要厂商的传感器 HAL 经传感器程序答（**未实现**）。读不到距离传感器的板子（板子不列它、不写 `hub`，6T 就是）通话中没有贴耳的规则，触摸照常（2026-12-14，报告 018 §4.3；**未上真机**）。
- 留黑只能上下一样多：只有刘海、下面没有圆角的机器会白丢下面的行；要渲染器接受一个偏移（协议加字段）。有留黑的面板也不能转（横屏形态加 `rotate`）。
- 512 MB 内存档（§7.2）。
- 一加 6 和红米 Note 4X 的 Yocto 机型和 BSP（内核、引导、固件分区）；一加 6T 的在 kario-bsp 里（§8.7.6）。

### 7.5 老内核上沙箱少了什么

| 机制 | 内核要求 | 我们用在哪 | 3.10（KaiOS 2.5） | 4.x（KaiOS 3.x，版本**未验证**） | 缺了它现在的代码怎么做 |
|------|---------|-----------|------------------|------------------------------|---------------------|
| systemd 259 | 5.4 起 | init、服务单元、socket 激活、fd 存储（[11](11-platform-architecture.md) §14） | 不行 | 不行 | 不支持更老的内核 |
| Landlock | 5.13 起；限制 TCP 6.7 起，限制信号和抽象套接字 6.12 起 | 应用、助手、渲染器的文件白名单（[17](17-app-sandbox.md) §3） | 没有 | 没有 | 启动器按内核的 ABI 版本加规则，没有就不加这一层，自检把对应项标「跳过」；只有自测里检查 USB 共享助手的那一步要求它。Shell 记为缺 `landlock`（编进了内核却没在 `lsm=` 里启用也一样，原因里写明）；ABI 4 以前另缺 `landlock-tcp`，6 以前缺 `landlock-scope` |
| seccomp | 过滤器 3.5 起；`seccomp()` 系统调用和 `TSYNC` 3.17 起；`SECCOMP_RET_KILL_PROCESS` 4.14 起 | 应用、助手、渲染器（[17](17-app-sandbox.md) §4） | 没有 `seccomp()`（除非厂商移植过，**未验证**） | 有；4.14 之前「杀进程」退化成只杀线程 | 启动器先调 `seccomp()` 带 `TSYNC`；内核没有这个系统调用（ENOSYS）就用 `prctl(PR_SET_SECCOMP)` 装在自己的线程上：启动器 exec 前锁在这个线程上，exec 后只剩它，应用照样在过滤器下（`TestSeccompWithoutTSync` 真的 exec 一次核对）。USB 共享助手是起来以后给自己所有的线程加过滤器，没有 `TSYNC` 做不到，就不启动。连过滤器都没有（`CONFIG_SECCOMP_FILTER` 没开）时不启动应用 |
| cgroup v2 | 统一层级 4.5 起；cpu 控制器 4.15；`memory.oom.group` 4.19；PSI 4.20；冻结器、PSI 触发器 5.2；`CLONE_INTO_CGROUP` 5.7；`cgroup.kill` 5.14 | 每个应用的内存上限、CPU 权重、冻结、低内存清理、顶在上限上卡住的应用（[17](17-app-sandbox.md) §5、§5.4） | 只有 v1 | 部分 | 开机时按功能探测。只有 v1 或混合层级、拿不到委派的组：不建应用组，冻结退回 SIGSTOP，没有每应用的内存、进程上限和 CPU 权重。有组时逐项看：没有 `cgroup.freeze` 就 SIGSTOP 应用的整个进程组；内存、进程、CPU 控制器缺哪个就没有哪一项；没有 `CLONE_INTO_CGROUP`，启动器停在管道上，Shell 把它移进组再放行；没有 `cgroup.kill` 就逐个 SIGKILL 组里的进程，直到组空；没有 `memory.oom.group`，内核的 OOM 只结束组里最大的进程；没有 `memory.pressure` 就只看可用内存，顶在上限上卡住的应用只能等内核的 OOM；有它没有触发器，卡住的应用由例行检查发现（息屏时每 5 秒） |
| `/proc/meminfo` 的 `MemAvailable` | 3.14 起 | 低内存清理（[17](17-app-sandbox.md) §5.1） | 没有（除非厂商移植过，**未验证**） | 有 | 按 MemFree + Buffers + Cached − Shmem 估算（以前算成 0，系统一直「紧张」，接连结束后台应用） |
| memfd 和封印 | 3.17 起 | audiod 的声音环、mediad 和 Shell 的表面（[11](11-platform-architecture.md) §14） | 没有（安卓 6 用 ashmem） | 有 | 没有回退：声音和媒体帧都传不了。不拿 ashmem 或 tmpfs 文件顶替：那样没有封印，应用能截短共享内存，让服务因 SIGBUS 崩溃 |
| pidfd | 5.3 起 | Go 运行时给子进程发信号、等它退出 | 没有 | 没有 | Go 自己退回按 pid 做；Shell 接管的上一个 Shell 的应用不是它的子进程，那个 pid 在应用退出以后可能被重用，有很小的窗口 |
| 命名空间（mount、pid、ipc、uts、net）、no_new_privs | 3.8 起、3.5 起 | 应用、助手、网页进程（[17](17-app-sandbox.md) §2） | 有 | 有 | 缺了就不启动应用 |
| dm-verity | 3.4 起 | 系统更新的根文件系统校验（[25](25-system-update.md)） | 有 | 有 | initramfs 自己设 verity、核对签名，和 QEMU 上一样能做；但 boot 是我们刷的，厂商引导程序不认我们的密钥，信任链从 boot 才开始，这一条 (b) 也一样 |

**降级（已实现：单元测试 ✓；老内核上**未上真机**）**：Shell 开机时探测一次（`sandbox/probe_linux.go`、`shell/cgroup.go`、`shell/kernel.go`），不按内核版本猜：Landlock 问 ABI 版本，seccomp 用不装过滤器的调用试，cgroup 看委派的组里有哪些文件，`CLONE_INTO_CGROUP` 真的在 Shell 自己的组里起一个什么也不做的 sh。结果写进 Shell 的日志（一行总的，缺的和退而求其次的每项一行：`kernel: missing …`、`kernel: fallback …`）、诊断转储（`phone-shell --dump` 的 `kernel`）和兼容测试报告（`sandbox` 字段：内核版本，`missing` 缺的保护、`fallback` 换了做法的，各带原因；报告的签名覆盖它，[22](22-developer-api.md) §11）。不说没有的保护：比如没有内存控制器时，日志里的 cgroup 一行就不写内存上限。每一项是下面三种之一：

| 处理 | 哪几项 | 为什么 |
|------|-------|-------|
| 不启动应用（和 Shell 以 root 运行却找不到 `phone-sandbox` 时一样：Shell 照常运行，打开应用时报出原因） | seccomp 过滤器、no_new_privs、应用要的命名空间（mount、pid、ipc、uts、net）；只在 Shell 以 root 运行（设备）时；网页进程和 USB 共享助手也不启动 | 这几层没有替身：没有它们，应用能调试别的进程、换掉文件系统视图、经 setuid 程序拿到特权。系统应用一样处理：它们也读不可信的输入（浏览器、短信） |
| 照常运行，如实报出来（报告的 `missing`） | `landlock`、`landlock-tcp`、`landlock-scope`、`cgroups`（没有每应用的组）、`cgroup-freezer`、`cgroup-memory`、`cgroup-kmem`（内核命令行有 `cgroup.memory=nokmem`：应用让内核分配的内存，页表、管道缓冲、内核对象，不算进它的内存上限；android12-5.10 的 gki_defconfig 编进内核的命令行就有它，§8.10.5）、`cgroup-pids`、`cgroup-cpu`、`memfd-seal`、`traffic`（没有按应用的防火墙：§8.10.3）；开发机上另有 `uid`（Shell 不是 root，应用和它同一个用户、没有命名空间） | 少了一层，别的层还在（独立 uid、命名空间、seccomp）；用户照样用手机，认证方和支付类服务看得到少了什么，可以像看到 `unlocked` 那样拒绝 |
| 换一种做法，什么也没少，只记下来（报告的 `fallback`） | `seccomp-tsync`、`seccomp-kill-process`、`clone-into-cgroup`、`cgroup-kill`、`psi`、`psi-trigger`、`pidfd`、`mem-available` | 同样的保护用老办法做到；`seccomp-tsync` 的代价是 USB 文件共享用不了（它的助手不启动）；`psi` 的代价是顶在内存上限上卡住的应用要等内核的 OOM（[17](17-app-sandbox.md) §5.4），`psi-trigger` 的是息屏时最多晚 5 秒发现它 |

- 兼容测试照旧按用例和能力判 PASS / FAIL：缺了保护的设备照样可以 PASS，认证方看报告的 `sandbox.missing` 决定收不收；`phone-cts-verify` 把它们一项项列出来。没有这个字段的旧报告照样核对得过；旧版本的 `phone-cts-verify` 读新报告时丢掉这个字段，摘要对不上，核对不过，要用这一版。
- 和原来的建议不同：memfd 的封印归「如实报出来」，不归「不启动应用」：我们本来就不拿没封印的内存顶替，缺了它，声音、视频、相机和网页直接用不了，应用碰不到没封印的共享内存，不启动应用也换不来什么。
- 设备认证（应用调的 `attest`，钱包、支付用）还不带缺了哪几层（**未实现**）：签名的消息里只有启动状态（`verified-boot:…` / `unlocked`），加一项要换消息的版本，依赖方（钱包比的就是 `unlocked`）要一起改；现在带它的只有签了名的兼容测试报告。「设置」里也不显示（**未实现**），沙箱自检照旧把缺的层的检查项标「跳过」。
- systemd 的门槛降不了：要么换 init（Shell 的 fd 存储、应用作用域都靠 systemd，要重写），要么走 (b)。
- 内核契约里哪些是必须的、哪些可降级，按内核分的三档，和本节没有的可降级项（提频、nftables、各类硬件……）见 §8.10；`tools/kernel-contract.py` 对一份内核的 `.config` 查它们，名字和 Shell 日志里的一样。
- 验证：假的 cgroupfs 树（4.19、5.1（有 PSI，没有触发器）、5.4、5.10、6.18 和厂商的 v1 内存控制器）、注入老内核的系统调用错误（ENOSYS、EINVAL、EOPNOTSUPP）的单元测试，每个修了的行为都先确认改之前失败（`TestFreezeWithoutFreezer`、`TestStartWithoutCloneInto`、`TestKillWithoutCgroupKill`、`TestMeminfoWithoutMemAvailable`、`TestSeccompWithoutTSync`）；开发机自己的 4.18 内核没有 Landlock、pidfd 和 `clone3`，上面跑的是真的探测。QEMU 的主线内核上什么都不缺，自测用例「内核特性」核对（QEMU ✓，2026-11-27 夜间链 r86）。真的 4.x、5.x 厂商内核上**未上真机**。

### 7.6 商业上

- **KaiOS 科技公司**：系统免费给手机厂商，靠服务费（比如 FOTA）、广告（KaiAds）、应用商店和搜索挣钱（2018、2019 年公开的说法，现在是否还这样**未验证**）。两条路都不用 Gecko、Gaia 和 KaiStore，所以都不需要它的许可；(a) 用到的是 Gonk 下面的 BSP，那部分属于芯片厂和手机厂。和它合作能得到的是它在低端芯片上集成 BSP、过运营商认证的经验；它的商店、广告和我们的商店、推送是竞争关系，合作的空间**未验证**。
- **厂商的二进制**（HAL、rild、基带和 Wi-Fi 的固件）：芯片厂许可给手机厂，没有给第三方再分发的权利（UBports 的移植说明也把它们当成要从设备上取的「blob」）。两条路都只能用手机上已有的那份，镜像里不带：(b) 只在开机时从固件分区读协处理器的固件；(a) 还要把厂商的用户态库加载进我们的进程，出了问题没有源码可查。
- **社区的刷机路子**（EDL 加载器、解锁包）只适合开发和爱好者版本，不能作产品的渠道。产品走自己的硬件（61（内部文档）、R16）；KaiOS 手机的用处是便宜的测试机，和 §6 的红米 Note 4X 一样。

### 7.7 要做的（都**未实现**）

1. Nura 现在没有维护中的 KaiOS 手机移植（§7.2），§6 那种「先刷 Nura 确认通话」在 KaiOS 手机上做不了；近期的真机测试用 §6 的「community」类手机（红米 Note 4X、一加 6 / 6T）。要在 KaiOS 手机上做，得自己接着做已归档的移植，两种选一：诺基亚 2780 Flip（QM215，arm64，fastboot 就能刷，不用加 armv7，msm89x7 内核里有设备树，哪些能用**未验证**）；或者 6300 4G / 8000 4G（MSM8909，有 EDL 加载器，2022 年打通过基带，要先加 armv7）。工作量**未评估**。
2. 在这台机自己的主线内核上 chroot 跑我们的根文件系统（§4 第一步的做法；MSM8909 先加 armv7 的构建）：phone-paint 在 SPI 屏上画 240×320，telephonyd 的 ModemManager 后端打一个电话。
3. 做这台机的 SKU（「整机」类主板，键盘写进 `[keymap]`，§7.4），经 lk2nd 起我们的内核和 initramfs。
4. 买手机、刷机、把手机连到构建机的网络**需要你本人**。

**来源**：
- KaiOS：[架构](https://developer.kaiostech.com/docs/sfp-3.0/)、[版本历史](https://en.wikipedia.org/wiki/KaiOS)、[3.x 以安卓 10 为底座](https://groups.google.com/g/bananahackers/c/sAhUnL_3o4I)（也是 2780 Flip 解锁的讨论）、[4.0](https://kaios.dev/2024/12/whats-coming-in-kaios-4.0/)、[8110 4G 的固件和引导链](https://garbsch.eu/posts/dumping-the-nokia-8110-4g-firmware/)；四台诺基亚的规格（[GSMArena](https://www.gsmarena.com/compare.php3?idPhone1=9089&idPhone2=9836&idPhone3=10576)、[6300 4G / 8000 4G 的发布](https://www.fonearena.com/blog/327241/nokia-8000-4g-nokia-6300-4g-price-specifications.html)、[2780 Flip](https://www.smartprix.com/mobiles/nokia_6300_4g_vs_nokia_2780_flip-cpd1nwjij3xe_pd19v2hm2fy.php)）；gecko-b2g 的[基带](https://github.com/kaiostech/gecko-b2g/blob/gonk/dom/system/gonk/radio/nsRilWorker.h)、[显示](https://github.com/kaiostech/gecko-b2g/tree/gonk/widget/gonk/libdisplay)、[按键](https://github.com/kaiostech/gecko-b2g/tree/gonk/widget/gonk/libui)；Firefox OS 的 [RIL](https://wiki.mozilla.org/B2G/RIL)。
- 刷机：BananaHackers 的 [EDL](https://wiki.bananahackers.net/guides/boot/edl) 和[加载器表](https://edl.bananahackers.net/)、[8110 4G 解锁](https://hmd.fandom.com/wiki/Nokia_8110_4G)、[2780 Flip 的刷机教程](https://github.com/gogogoghost/nokia-2780-flip-jailbreak-tutorial)。
- Nura 支持哪些设备：[设备列表](https://wiki.nura.eco/wiki/Devices)（2026-11-14 查：8110 4G、6300 4G、8000 4G、2780 Flip、Pro1X 在「已归档」，2720 Flip 在「downstream」，`qcom-msm8909`、`msm89x7` 的通用包在「testing」，红米 Note 4X、一加 6 / 6T、Poco F1 和通用的 `qcom-msm8953` 在「community」）。
- 主线和 Nura：[8110 4G](https://gitlab.com/postmarketOS/pmaports/-/merge_requests/3527)、[6300 4G / 8000 4G 和 MSM8909 基带](https://gitlab.com/postmarketOS/pmaports/-/merge_requests/3768)、[2780 Flip](https://gitlab.com/postmarketOS/pmaports/-/merge_requests/4257) 和[它的删除](https://git.mrlokop.dev/MRLokop/pmaports/commit/84303cbe008417776bee368a4854e48e9e376fd7)；现在的通用包 [`device-qcom-msm8909`](https://gitlab.nura.eco/nura/pmaports/-/tree/main/device/testing/device-qcom-msm8909)、[`device-qcom-msm89x7`](https://gitlab.nura.eco/nura/pmaports/-/tree/main/device/testing/device-qcom-msm89x7)，内核里[三台诺基亚的设备树](https://github.com/msm8916-mainline/linux/tree/v6.12.1-msm8916/arch/arm/boot/dts/qcom)和 [2780 Flip 的设备树](https://github.com/msm89x7-mainline/linux/blob/v7.1.3-r1/arch/arm64/boot/dts/qcom/qm215-nokia-weeknd.dts)；[MediaTek 和 KaiOS](https://www.mediatek.com/press-room/kaios-technologies-and-mediatek-collaborate-to-deliver-affordable-3g-4g-smart-feature-phones)。
- Halium 一路：[libhybris](https://github.com/libhybris/libhybris)、[Halium 的构建](https://docs.halium.org/en/latest/porting/build-sources.html)、[UBports 移植说明](https://docs.ubports.com/en/latest/porting/introduction/Intro.html)、oFono 的 [ril 驱动](https://github.com/sailfishos/ofono/blob/0f4cdba/ofono/drivers/ril/ril_subscription.conf)和 [binder 插件](https://github.com/mer-hybris/ofono-binder-plugin)。
- 内核要求：[systemd 259](https://github.com/systemd/systemd/blob/v259/README)、[Landlock](https://man7.org/linux/man-pages/man7/landlock.7.html)、[seccomp](https://man7.org/linux/man-pages/man2/seccomp.2.html)、[memfd](https://man7.org/linux/man-pages/man2/memfd_create.2.html)、[cgroup v2](https://docs.kernel.org/admin-guide/cgroup-v2.html)、[AOSP 通用内核](https://source.android.com/docs/core/architecture/kernel/android-common)。
- 商业：[developingtelecoms（2018）](https://developingtelecoms.com/telecom-technology/telecom-devices-platforms/7595-kaios-emerging-os.html)、[ITWeb（2019）](https://www.itweb.co.za/article/mwc-kaios-to-bring-more-smart-feature-phones-to-africa/KzQenMj892PvZd2r)。

## 8. 厂商的闭源部件

> 状态：原则和边界。已有的：6T 的固件在构建时下载、不进 git；镜像里没有 GPLv3；平台依赖的许可检查；内核的 lockdown 和模块签名的镜像检查；应用和助手的沙箱；`make product` 放在镜像旁边并检查的许可、GPL 和 LGPL 的源码、内核的配置（§8.5）。只有 DEMO 占位的第一个例子（内部的商务键盘机，还没有真的厂商文件，内部文档 60 §6）：私有的 BSP 仓库（一家厂商一个，每个产品一个层）、放闭源文件的制品库、闭源配方的 `LICENSE_FLAGS`、给厂商进程的沙箱单元。**未实现**的：随产品镜像给出的 SBOM（§8.6）。仓库怎么重组（SKU 放在哪、外部驱动怎么构建、BSP 的契约、多仓库和可复现、GPLv3、最后有哪些仓库）是 §8.7，决定了的设计；6T 的高通部分 2026-11-27 搬进了公开的 kario-bsp，还没做的见 §8.7 开头。基带分成可移植的核心、Modem 后端和 SoC 胶水（§8.8），联发科的设计在 §8.9（**未实现**）。内核契约（主线内核和厂商内核的三档、必须的和可降级的配置项、检查工具、厂商内核上要另写后端的几类硬件、厂商内核怎么构建）在 §8.10。仓库叫什么、谁能看、厂商交来的文件怎么审、迁移怎么做，在内部文档 60。

Kario 上了量产的手机，芯片厂和方案公司总有些部件不给源码：协处理器（基带、DSP、GPU、Wi-Fi）的固件，可能有内核模块，还有用户态的程序和库（VoLTE 的 IMS、相机的调校、传感器融合）。本节定它们放在哪、怎么进镜像、能和什么说话、许可怎么隔开。

### 8.1 原则

- **任何 git 仓库里都没有闭源的二进制**（本仓库和内部仓库都一样）。闭源文件放在仓库外，构建时按地址加校验和取：bitbake 核对 `SRC_URI` 的 sha256（git 源是固定的提交），对不上就停。现在的例子：6T 的固件 `firmware-oneplus-sdm845`（`LICENSE = "CLOSED"`）构建时从 sdm845-mainline 公开的 git 仓库取，固定在提交 3e31a0c3；6T 内核的基础配置从 Nura 的 pmaports 按地址加 `sha256sum` 取（[39](39-oneplus-6t.md) §10）。2026-12-19 起只有开发镜像（`yocto/kas/fajita-closedfw.yml`）装这个包；默认的 6T 镜像不带它，开机时只读挂上手机自己的 `modem`、`bluetooth`、`vendor` 分区，从那里加载（[39](39-oneplus-6t.md) §10.1，**未上真机**）；手机分区的备份也在仓库外（[39](39-oneplus-6t.md) §9.1）。量产时厂商交来的文件放在一个有权限控制的制品库里（内部的对象存储，现在只有 DEMO 占位的文件，内部文档 60 §6.4）。`scripts/binary-check.py`（`make test`，`make publish` 推送前）拦住会推出去的程序（ELF、Mach-O、PE：`.ko` 也是 ELF）和大于 512 KiB 的文件；不是这几种格式的小固件文件它认不出来（**未实现**；kario-bsp 和私有 BSP 仓库的 `scripts/layer_check.py` 按扩展名拒绝 `.mbn` 一类的固件文件）。
- **闭源文件分三类**，能进的镜像不一样：

| 类 | 例子 | 能进的镜像 |
|----|------|-----------|
| 有许可文本、允许再分发 | linux-firmware 里 Adreno 630、WCN3990 的文件 | 开源镜像和产品镜像，许可文本随着 |
| 按合同从厂商拿的 | 产品板的基带、DSP 固件，厂商的用户态程序（现在都还没有） | 只进产品镜像；文件在私有的 BSP 层和制品库里（§8.2），再分发的权利写进采购合同 |
| 没有给我们许可的 | 6T 的 `firmware-oneplus-sdm845`：取自社区的仓库 | 只进机主自己测试用的开发镜像（`fajita-closedfw.yml`），不发布、不转给别人；默认的镜像不带，读手机自己分区里的那份，带着它的用户镜像 `make product` 拒收（[39](39-oneplus-6t.md) §10.1） |

- **按合同拿的固件怎么进产品镜像**（2026-12-13 起，QCM6490 的参考机，**未上真机**）：主板的 `[firmware]`（§2）给出 `/lib/firmware` 下的目录和每个协处理器加载的文件，SKU 的叠加层把主板树里这些节点的 `firmware-name` 指过去（参考机是 `qcom/qcm6490/kario-ref/`：2026-12-16 起底板的树自己写的也是它，以前的底子 Fairphone 5 写的是 `qcom/qcm6490/fairphone5/`）；产品的私有层出一个第二类的固件包，把文件装在那里，在机型的 `PHONE_QCM6490_FIRMWARE` 里写上它的包名（私有层 2026-12-19 起有了，可模组的固件包里只有 DEMO 占位的七个文件，Quectel 签名的固件还没到）。镜像检查 `phone-fwcheck.bbclass`（`phone-qcm6490.yml` 给 phone-image 加上，6T 和 QEMU 的镜像没有它）读启动镜像里放的那棵合成的树，一行一个列出每个节点的每个 `firmware-name`，和镜像里内核的加载器在哪找到它（`/lib/firmware/updates/<内核版本>`、`/lib/firmware/updates`、`/lib/firmware/<内核版本>`、`/lib/firmware`，跟着镜像里的符号链接；内核不认压缩的固件，只找原名）；没启用的节点（自己或上级的 `status` 不是 `okay`）列出来、不算。缺文件：开源构建是警告（它本来没有这些文件），产品构建是错误（`firmware-files`；`PHONE_FIRMWARE_STRICT = "1"`：`make product` 最后加的 `yocto/kas/product.yml` 总是这样设，所以它编的产品镜像一律严格，机型的 `PHONE_QCM6490_FIRMWARE` 空着也一样（2026-12-14 起）；`phone-qcm6490.yml` 在 `PHONE_QCM6490_FIRMWARE` 不空时也这样设，产品的 kas 文件也可以直接设）；树读不出来时都是错误。6T 和 QEMU 的镜像没有这项检查，`product.yml` 的这一行它们不读。bitbake 在 local.conf 之后才读机型的配置，BSP 或产品私有层的机型配置写一句 `PHONE_FIRMWARE_STRICT = "0"` 就盖过 `product.yml` 的那一行，缺文件又只是警告；所以 `make product` 的检查（`tools/productcheck.py`）还读 phone-image 的 do_image_qa 日志里这项检查的结论（2026-12-15 起，同固件包算一项）：板子有 `[firmware]` 时（这些板子的 kas 文件正是给镜像这个类的），日志里有它的警告 `WARNING: the image lacks firmware that <树> names:`、它列的末行数出缺的文件（`… N missing`，N 不是 0），或者没有它每回跑都写的 `NOTE: phone-fwcheck: the firmware <树> names, and where the image has it:`（没跑），都拒绝。`make product` 的检查还拒绝名字以 `-demo` 结尾的包：DEMO 占位的交付编出来的固件包不进产品镜像（[27](27-usb-typec.md) §4.2）。测试：`yocto/fw-check-test.py`（这里编出来的树和根文件系统，类的函数在假的 bitbake 上跑；只有 `phone-qcm6490.yml` 给镜像这个类，6T 和 QEMU 的 kas 文件都不包含它，层里只有这个类读 `PHONE_FIRMWARE_STRICT`），`tools/sku_test.py` 的 `FirmwareTest`（叠加层的 `firmware-name`，字段的规则，在假的和真的内核树上核对节点），`tools/productcheck_test.py`（`product.yml` 设了严格、别的没变；`-demo` 的包被拒；`phone-fwcheck` 警告了、没过、没跑的镜像被拒，过了的通过，日志的行由类自己的函数和 `phone-fw-check.py` 生成；有 `[firmware]` 的板子正是 kas 文件给了这个类的）。

- **厂商不给再分发的权利时**还有一条路：固件留在工厂写进的固件分区里，镜像不带，开机时只读挂上那个分区、从那里加载（§7.6 说的做法）。这样每块板子的固件跟着工厂走，系统更新换不了它。2026-12-19 起 6T 就这样做（**未上真机**）：板子文件的 `[partitions] firmware` 列出哪个分区的哪个目录链到固件路径的哪里（`tools/sku.py` 查过、生成 `firmware.conf`），phone-initramfs 的 `fw-parts` 在 `switch_root` 之前照它只读挂上这次启动的槽的分区、把文件链到内核先找的 `firmware_class.path`（[39](39-oneplus-6t.md) §10.1）。别的板子写上 `[partitions] firmware` 就走同一条路；QCM6490 的产品要先看模组的分区里有没有这些文件（**未核实**）。
- **接口开放，实现在接口后面**：闭源部件是一个单独的东西（协处理器里的固件，或者一个单独的进程），Kario 只经 Linux 的标准接口或 Kario 定义的接口和它说话（§8.4）；Shell、系统服务、渲染器从不链接闭源的库。
- **少了一个闭源部件，只少它那一项功能**：照 SKU 说的有没有来降级，和现在一样：板子不写 `nfc`，phone-nfcd 直接退出；`fingerprint = "none"` 就没有指纹；6T 没有传感器的用户态（§8.3），就没有自动亮度和贴脸息屏，别的照常。
- **开源镜像不带按合同拿的部件**：本仓库自己就能构建完整的开源镜像。QEMU 上什么都不缺；主线的板子（kario-qcom）上没有各子系统固件的那几样（基带、GPU、Wi-Fi、DSP）用不了（§5）；6T 的默认镜像不带第三类的固件（2026-12-19 起，开机时读手机自己的分区），带着它的开发镜像只给机主自测。

### 8.2 三层

| 层 | 在哪 | 放什么 | 状态 |
|----|------|-------|------|
| 公开仓库 kario | 本仓库 | 接口：`hal/`、`svc/`、telephonyd 的 `Modem` 后端、渲染器协议；SKU 框架（`sku/`、`tools/sku.py`）；Yocto 层 `meta-phone`：开源的配方、内核配置片段（`phone-*.cfg`）、`phone-kernel.inc`（lockdown 和模块签名）；Kario 给高通写的胶水（`phone-qcom`）和只取第三方已经公开发布的闭源文件的配方（6T 的固件，机主自测用）2026-11-27 搬进了公开的 kario-bsp（§8.7.6） | ✓ |
| 每家厂商一个私有的 BSP 仓库 | 内部（60（内部文档）） | 每个产品一个 Yocto 层，只有配方：机型、厂商内核的配方（源码的仓库和提交，`require` 本仓库的 `phone-kernel.inc`，满足 §8.10 的内核契约）、每个闭源部件一个配方（制品库里的地址加 sha256、厂商的许可文本和它的 `LIC_FILES_CHKSUM`）；没有二进制 | 第一个例子（高通，内部的商务键盘机），闭源文件是 DEMO 占位，还没有真的厂商交付（内部文档 60 §6） |
| 产品配置 | 内部仓库的 kas 文件 | 按 SKU 选 BSP 层，固定它的提交；产品镜像只在这里构建 | 产品的 kas 文件 ✓（QEMU、6T 内测）；选 BSP 层：商务键盘机的例子（DEMO），2026-12-14 起内部仓库构建得出整个 A/B 镜像和固件包（闭源文件是 DEMO 占位的，**未上真机**） |

板子文件在本仓库（`sku/boards/`），它的 `machine` 可以是别的层的机型：`tools/sku.py` 在本层和给的 BSP 层（`KARIO_BSP_LAYERS`，§8.7.1）里都找不到那台机型的文件时，跳过只能对着机型文件做的检查（触摸屏的驱动编进内核、`[audio]` 和 `PHONE_AUDIO_*` 一致，§2），和 QEMU 的机型一样。6T 的高通部分现在就是这样的层，只是公开的（kario-bsp，§8.7.6）；本仓库的 kas 文件构建的机型不跳过：没给它的层时 `sku.py check` 和 `gen` 报错。

### 8.3 内核

- **内核契约**：Kario 对内核要什么（必须的、可降级的配置项）、主线内核和厂商内核的三档、厂商内核怎么构建（照交付的源码加我们的片段，厂商的模块由我们签），见 §8.10。
- **内核和链进内核的模块是 GPL-2.0**：每个模块都要有源码，这一条写进采购合同（**未实现**：还没有采购合同）。我们发出去的内核按 GPL 给源码；6T 的内核是 sdm845-mainline 的公开标签加 Nura 的配置、本仓库和 kario-bsp 的片段，再加 kario-bsp 里通话声音的一个补丁（q6voice），本来就全是公开的。
- **好的情形：驱动开源，闭源的部分在协处理器的固件里**。6T 上：基带（remoteproc、QRTR；用户态的 rmtfs、tqftpserv 是 BSD）和 `modem.mbn`；Wi-Fi（ath10k）和 `wlanmdsp.mbn`；GPU（msm、freedreno）和 `a630_zap.mbn`；视频（venus）和 `venus.mbn`；音频 DSP 和 `adsp.mbn`。传感器也是这个样子：闭源的部分在 SLPI 的 `slpi.mbn` 里（固件包里有），可在用户态和它说话的 hexagonrpcd 是 GPL-3.0，不进 Kario，所以 6T 没有传感器（§6.1、[39](39-oneplus-6t.md) §11）：开源的那一半也要过我们的许可关卡（§8.5）。
- **只有二进制的模块只作最后的退路**。它只认一个内核版本（`vermagic` 和符号的 CRC）；要在 lockdown 下加载，就要用我们的模块密钥签名：镜像里每个 `.ko` 都要用构建的密钥签过，不然镜像检查 `modules-signed` 失败（[39](39-oneplus-6t.md) §8.3，✓）。密钥不交给厂商：厂商交来没签名的模块，构建时由我们签（`inherit phone-module` 的配方在安装后签，§8.7.2；本仓库内核自己的模块在内核安装那一步签）。内核每更新一次（包括长期支持版的小版本），厂商都要重新出一次，内核的安全更新就要等厂商；闭源许可的模块还会让内核带上污染标记（`P`），也用不了只导出给 GPL 的符号。这是选芯片时要算进去的风险（61（内部文档））。
- 签模块的密钥现在是每个构建目录自己的开发密钥（`yocto/ota-keys.sh`）；产品的模块密钥放进 HSM（内核的 `CONFIG_MODULE_SIG_KEY` 也收 `pkcs11:` 地址）**未实现**。签名是什么、外来的模块怎么签，见 §8.7.2。

### 8.4 用户态的闭源部件

例子：VoLTE 的 IMS（高通的在基带固件里，[39](39-oneplus-6t.md) §11.1；展锐的经它自己的 HAL 扩展，是用户态的程序）、相机的调校（3A、ISP 的参数）、传感器融合。规则：

- **单独的进程**，自己的 uid，进沙箱：命名空间、seccomp、Landlock，只给它要的设备节点，用不着网络就放进空的网络命名空间。现在有的：`phone-sandbox` 的应用策略和助手策略（[17](17-app-sandbox.md) §2）；助手策略只给策略里列的设备节点。`phone-usbshared` 一个也没有，还不许新建套接字；相机的 `phone-camerad` 是第一个照这一条跑的部件（2026-11-29，**未上真机**，见下面一条）。给厂商进程的策略只有 DEMO 的例子：私有 BSP 仓库里两个服务单元和一个 drop-in（动态 uid、没有网络、只给要的设备节点、系统调用过滤；程序是占位的，没有上过手机，内部文档 60 §6）；系统服务自己的 systemd 单元也还没有这些（以 root 运行），只有几个服务放进了空的网络命名空间（`PrivateNetwork=yes`）。phone-nfcd 要解析贴到手机上的任何标签（不可信的输入），共用的单元给它空的网络命名空间、只许 `AF_UNIX` 套接字；例外只给板子写 `nfc = "netlink"` 的 SKU（现在只有一加 6T）：内核的 NFC 子系统只在最初的网络命名空间里，要经 netlink 和 `AF_NFC` 套接字用它，所以 `phone-sku` 只为这些 SKU 启用小助手 phone-nfcnetlink 的套接字（2026-12-23 起）：助手的单元不在私有网络里、只有 `AF_NETLINK` 和 `AF_NFC`，开不了 IP 套接字，只带 `CAP_NET_ADMIN`，替 nfcd 发白名单里的 NFC 命令，nfcd 自己照旧关着（[17](17-app-sandbox.md) §5.8；2026-12-15 到 2026-12-23 是 `tools/sku.py` 生成的 nfcd 的 drop-in，去掉 nfcd 的私有网络命名空间；6T 上**未上真机**，[47](47-6t-checklist-part1.md) §14.34）。模拟的、原始 NCI 设备的 NFC 用不着网络，照旧关着；`scripts/yocto-check.py` 拦住共用单元里的放宽。
- **相机**（6T，[47](47-6t-checklist-part1.md) §14.35，**未上真机**）：phone-mediad 不链接 libcamera，要帧时（取景框、扫码、视频通话）才起 `phone-camerad`（C++，链接 libcamera），没人看 3 秒后关掉它。手机上 mediad 以自己的用户跑，助手由 `phone-camerad.socket` 给 mediad 的每个连接起的实例（`phone-camerad@.service`，root）替它起，连接就是下面说的 fd 3（2026-12-15，[17](17-app-sandbox.md) §5.8）。沙箱经 `phone-sandbox` 的助手策略（`camerad.Config.Policy`）：uid 9900，组 video（相机的设备节点归它）；新的挂载、PID、IPC、UTS 命名空间，网络命名空间是空的，所以没有网络；Landlock 只许执行 `/usr`、`/lib` 和它自己的目录（libcamera、它的 IPA 模块、Mesa），只读 `/etc`、`/sys`、`/proc`，设备只开得了相机的 `/dev/media*`、`/dev/video*`、`/dev/v4l-subdev*`、`/dev/dma_heap/*`、`/dev/udmabuf` 和 GPU 的渲染节点（软件 ISP 在 GPU 上去马赛克）；seccomp；没有数据目录，mediad 崩了它也跟着结束（读到 EOF 自己退出，3 秒后还在就被实例杀掉）。它和 mediad 只经继承的 fd 3 说话：一行行的文字（打招呼、对焦、错误），帧放在一块封住的共享内存（memfd）里，mediad 只读。助手 20 秒内不打招呼（比如传感器探测卡住不返回），mediad 就关掉它的套接字，3 秒后还在就杀掉（手机上是实例杀），算一次没起来，过一会儿再试；以前读招呼超时会让 mediad 崩掉（`TestStartNoHello`，在旧代码上失败）。照片、扫码的结果和预览都由 mediad 做，phone-camerad 碰不到媒体库和应用。它有两个后端（`camerad/src/backend.hpp`）：libcamera（上面说的这些）和厂商的相机 provider（`hal`，§8.10.4）；板子写 `camera = "hal"` 时 mediad 让它用后者，沙箱里的设备就只有 HAL 宿主的 binder，没有 GPU。
- **先例**：libcamera 把不是随它一起构建、签名的调校模块（IPA，可以是闭源的）放进单独的隔离进程，经 IPC 调用。Kario 的镜像里只有随 libcamera 构建、签过名的软件 ISP 的模块：打包时剥了符号，所以重新签名；它在 phone-camerad 的进程里跑。没签名的模块要起隔离进程，phone-camerad 的 seccomp 不许（`clone3`），所以闭源的调校模块进来之前，要先给它的隔离进程一个自己的策略（**未实现**）。
- **只经这几种接口和 Kario 说话**：Linux 的标准接口（IIO、V4L2 和媒体控制器、ALSA 和 UCM、evdev、DRM/KMS、GNSS 的 `/dev/gnssN`、电源类、LED 类：`hal/` 和各服务现在用的就是这些）；规范公开的 D-Bus 协议（telephonyd 和 ModemManager 之间就是）；Kario 定义的 Unix 套接字协议（系统服务的 `wire` RPC，[11](11-platform-architecture.md) §14）。厂商安卓 BSP 的 HAL 经 binder：telephonyd 的后端用开源的 libgbinder 讲，不加载厂商的库（**未实现**，[11](11-platform-architecture.md) §16）；非要加载链接 bionic 的厂商库时，放进一个单独降权的 HAL 宿主进程（§7.4，**未实现**）。
- **Shell、系统服务、渲染器从不链接、也不 `dlopen` 闭源的库**：闭源部件崩了只少它那一项，它带进来的漏洞也只在它自己的进程里。GPU 的用户态驱动是装进画图进程里的库，所以闭源的（比如 Mali 的 libmali）也不用：渲染器用 CPU 画（现在的默认）或者用开源的 Mesa 驱动（[42](42-gpu-rendering.md)）。
- **只给它这项功能要的东西**：比如相机的调校只拿帧和统计、设传感器的控件，拿不到应用的数据和密钥。
- 现在的镜像里没有任何闭源的库或程序：6T 上闭源的只有固件。

### 8.5 许可的关卡

| 关卡 | 做什么 | 状态 |
|------|-------|------|
| `INCOMPATIBLE_LICENSE = "GPL-3.0* LGPL-3.0* AGPL-3.0*"`（`yocto/kas/phone-qemuarm64.yml`，6T 和产品的 kas 文件都引入它） | 镜像里没有 GPLv3。6T 那一套里 GPL-3.0 的部件换成我们自己写的：qbootctl → `phone-abslot`，msm-modem 的 UIM 选择 → `uim-select`，bootmac → `phone-btaddr`，callaudiod → phone-audiod 的 UCM 通话路由；hexagonrpcd 没有替代，所以没有传感器（[39](39-oneplus-6t.md) §10）。唯一的例外是对比渲染器用的 `yocto/kas/phone-gui.yml`：它故意带 GPL-3.0 的 phone-gui（`INCOMPATIBLE_LICENSE_EXCEPTIONS`），只在设备上比较两个渲染器时加 | ✓ |
| `LICENSE_FLAGS` | 现在只接受 ffmpeg 的 `commercial_ffmpeg`（专利的标记，和闭源无关）；`CLOSED` 不受 `INCOMPATIBLE_LICENSE` 管，6T 的固件进镜像不用任何标记。打算：每个闭源的配方带一个自己的标记（如 `vendor-<厂商>`），只有构建那台手机的 kas 文件接受它，开源镜像就不会误收。不用 `commercial`：它说的是专利，接受了它就接受了所有带它的配方 | 公开的层**未实现**（kario-bsp 的 `layer_check.py` 拒绝 `vendor-*` 标记：按合同拿的部件只在私有仓库里）；私有 BSP 仓库的第一个例子（DEMO）每个闭源配方带 `vendor-qcom` 或 `vendor-idh-demo`，只有内部的产品 kas 文件接受 |
| `scripts/license-check.py` | 平台的 Go 依赖、phone-paint 和原生模块 crate 的 Rust 依赖都是宽松许可证（`make test`、CI）；不看镜像里装了什么。Shell 编进去的第三方数据的声明随它进手机（2026-12-24 起）：`ime/data` 的每个 `NOTICE.*` 都在 phone-fw 配方的 `PHONE_LICENSE_NOTICES` 里、md5 对得上，点名的文件都在树里（下面「许可要二进制带着的别的文本」那一行） | ✓ |
| `scripts/yocto-check.py` | 每个配方有 `LICENSE`，除了 `CLOSED` 和镜像都有 `LIC_FILES_CHKSUM`。BSP 层的闭源配方写厂商的许可证名和许可文本（不写 `CLOSED`），许可文本就随镜像走、也查得到（发布的 `licenses.tar.gz` 里；手机上只列名字，除非配方允许，§8.5 开源许可那一行） | 本层 ✓；BSP 层：`yocto-check.py --layer <层>`（2026-11-27，kario-bsp 的 `make test` 对它的层跑） |
| 镜像检查 `modules-signed` | 每个模块都用构建的密钥签过、内核认得（§8.3） | ✓（QEMU；6T 上开机的 `module-check.sh` 报 `PHONE-MODULES: PASS`，报告 006–011） |
| SBOM | Yocto 构建时按默认写 SPDX（oe-core 的 `create-spdx`：`make product` 把镜像的 `.spdx.json` 留在部署目录里）；收进发布、审过、随产品镜像给出 | 随发布给出（2026-12-23）：内部仓库的三个发布目标（`make release`、`qcm6490-release`、`biz-release`）把镜像的 SPDX 收进发布，去掉了制品库的地址（内部文档 60） |
| 固件的再分发 | 产品要用的每个按合同拿的文件，再分发的权利写进采购合同 | **未实现**（还没有合同） |
| GPL 的源码 | 产品镜像里的内核和 GPL、LGPL 组件按许可给源码（随附或书面提供）；Kario 自己的代码在发布的标签上本来就公开。`make product` 把许可里有 `GPL*`、`LGPL*` 的每个目标配方的源码照下载时的样子存下来，连同补丁（顺序在 `series` 里）和配置片段（archiver.bbclass 的 `original` 模式，在 `yocto/kas/product.yml` 里设）；下载目录里只有浅克隆压缩包的 git 源码（`BB_GIT_SHALLOW`；构建机上 6T 的内核、glibc 就是），archiver 一声不响地漏掉，由 `phone-sources.bbclass` 打包；树里有名叫 `temp`、`patches`、`.pc` 的路径的克隆或目录，archiver 的压缩包不管它在哪一层都丢掉（模拟器内核的 `yocto-kernel-cache` 有 `patches/`，e2fsprogs 也有），也由它重新打包；它还给每个配方写一份索引。每个这种配方的配方本身也存下来（archiver 的 `recipe` 模式，2026-12-16 起）：archiver 自己的 `do_ar_recipe` 只拿 `.bb`、按 PN 命名的 `.bbappend` 和 `.bb` 自己 require、include 的文件，不拿类，没有 `SRC_URI` 的配方什么都不拿，所以由 `phone-sources.bbclass` 的 `do_ar_recipe` 换掉：bitbake 解析这个配方时读过的、在公开的层里的每个 `.bb`、`.bbappend`、`.inc` 和 `.bbclass`（层的配置 `conf/` 除外），按层的目录名放好，打成 `<配方>-<版本>-<修订>-recipe.tar.xz`。公开的层是 `PHONE_SOURCES_LAYERS` 按目录名列的（2026-12-16 起）：默认是本仓库的 kas 文件用到的每个层（oe-core 的 `meta`、`meta-poky`、`meta-oe`、`meta-rauc`、`meta-qcom`、`meta-lts-mixins`、`meta-webkit`、`meta-arm`、`meta-arm-toolchain`、`meta-phone` 和它的三个测试层、kario-bsp 的 `meta-kario-qcom`、`meta-kario-sdm845`、`meta-kario-qcm6490`），产品的 kas 文件用 `PHONE_SOURCES_LAYERS:append` 加上自己的公开层（写 `+=` 会把默认的盖掉）；别的层（私有层）的文件不打进去，名字记在 `deploy/sources` 里这个配方旁边的 `phone-sources-left.json`，它不进源码包；`phone-sources.json` 记下这次构建的公开层（`recipe_layers`）。linux-firmware 不收（`COPYLEFT_PN_EXCLUDE`，2026-12-16 起）：archiver 按配方的许可决定收不收，它的配方许可里有 GPL，整个固件包（6T 上 620 MB）就进来了，可镜像和 initramfs 里装的它的包（6T 上 5 个）的许可都是 `Firmware-*`，没有一个是 GPL 的。厂商许可的配方不收（2026-12-20 起按名字认），认法和手机上的开源许可一样（下面一行）：许可有一个是 `CLOSED`，或者名字里有 `proprietary`（不分大小写，如私有 BSP 仓库 DEMO 配方的 `Qualcomm-DEMO-Proprietary`）。archiver 的 `COPYLEFT_LICENSE_EXCLUDE` 是区分大小写的 fnmatch 模式（oe 的 `license.is_included` 用 `fnmatchcase` 比每个许可名），所以写成 `CLOSED *[Pp][Rr][Oo][Pp][Rr][Ii][Ee][Tt][Aa][Rr][Yy]*`；`tools/sourcepkg.py` 的 `closed()` 用同样的模式，测试拿它、`vendor()` 和 `phone-licenses.py` 的 `vendor()` 对 proprietary 每一种大小写写法比。以前只认 `CLOSED`、`Proprietary` 两个名字，许可写 `GPL-2.0-only & <厂商>-Proprietary` 的配方会被收进源码包。许可里既有 GPL、LGPL、AGPL、MPL 又有厂商许可的配方（`&`、`|` 都算）要人来定：源码按前者要给，带着的却是厂商的条款。产品构建跳过它（`phone-sources.bbclass` 的 `PHONE_SOURCES_OWED`，只看目标配方；用到它的构建失败，bitbake 报 `<配方> was skipped` 和原因），`sourcepkg.py` 的 `recipes` 一项也拒绝、点名（看配方的 `LICENSE`，连同它在镜像里的包的许可，还有源码包里的配方）。然后 `tools/sourcepkg.py` 在镜像旁边的 `tmp/deploy/release/<机型>/` 里放上：Yocto 的 `license.manifest` 和 `initramfs-license.manifest`（启动镜像里的 initramfs，它的 cryptsetup、lvm2 镜像里没有）、两者每个配方的许可文本（`licenses.tar.gz`）、`kario-<VERSION>-<机型>-sources.tar`（两者里和手机从它启动的部署文件（`image_license.manifest`：内核、引导程序）里每个 GPL、LGPL 配方一个目录，里面是源码和配方的压缩包，加 `index.tsv`：配方、版本、许可、文件、配方的压缩包）和内核的 `.config`（`config-<机型>.txt`）。镜像等着它 `do_deploy` 的配方（`PHONE_LICENSES_DEPLOYED`，下面「静态链接的代码和启动文件也有许可」那一行）没有包写着它也算：带 `fajita-uboot.yml` 构建的 6T 镜像里的 U-Boot（GPL-2.0+）在 `image_license.manifest` 里，archiver 收它的源码（`do_rootfs` 等它的 `do_deploy`，archiver 给 `do_build`、`do_rootfs` 的 `recrdeptask` 就走到它），`sources` 一项也要它的源码。下面这些它都拒绝、一次全列出来：哪个清单里的 GPL、LGPL 包的配方的源码不在包里（列出名字）、这种配方的哪个源码不在任何文件里、按名字不收的配方（linux-firmware）有哪个包的许可写着 GPL 或 LGPL、包里哪个配方没有配方的压缩包、压缩包里没有 `.bb`、压缩包里有不在它的 `phone-sources.json` 列的公开层里的文件（列出文件和它的层）或者没列公开层（这个类以前的构建）、压缩包里有清单里厂商许可的配方的 `.bb`、`.bbappend`、镜像或包里有既是 GPL、LGPL、AGPL、MPL 又是厂商许可的配方（要人来定）、包里有厂商许可的配方、包里、镜像里或 initramfs 里的文件有 PEM 私钥、包里的压缩包里或镜像的程序和库（ELF）里有这次构建自己的密钥（这两处只找它们：上游源码和库带着测试用的密钥，6T 的 libgnutls 里编着它自检用的八把；库里也写着这几个字）、镜像里有 `kernel-devsrc`。`recipes` 这一项还列出构建漏掉的私有层的文件（`left out, private layer`，带读了它的配方；通过时也列，让发布的人看见，§8.6）和产品的 kas 文件加的公开层。签模块的密钥进不去：phone-kernel.inc 在 configure 时把它拷进内核的构建目录，archiver 从不拿那里的东西，`kernel-devsrc` 也不拷 `certs/` | 构建机上 ✓（2026-12-16）：6T 的 `make product`（60 个配方，1.1 GiB）和模拟器的（`make -i product SKU=qemu-t9`：productcheck 不收模拟器的镜像，它不是哪个产品的）；收配方、不收 linux-firmware 以后又编过、查过：6T 的 `make -i product`（productcheck 只拒了 uicc 套接字那一行，[27](27-usb-typec.md) §4.2）59 个配方，504 MiB，其中配方的压缩包共 6.5 MB，模拟器的 43 个配方，375 MiB；去掉一个 GPL 配方的包过不了；只收公开层的文件以后（`PHONE_SOURCES_LAYERS`，2026-12-16）6T 的 `make -i product` 又编过，先用以前的类、再用这一版：sourcepkg 两次都 6 项全过，83 个配方的压缩包的文件一个不差、内容也一样，只有这个类自己换了（每个配方都读它），没漏掉哪个层的文件；私有层的文件留在外面并点名、压缩包里有不公开的层的文件就拒，`tools/sourcepkg_test.py` 测，这几个测试在以前的代码上不过；厂商许可按名字也不收以后（2026-12-20）ref-t9 的产品构建（`make yocto-build` 加 `product.yml` 和 `PHONE_FIRMWARE_STRICT = "0"`：私有的签名固件不在）先用以前的代码、再用这一版编过：源码包里的 68 个配方（名字、版本、许可）和 `deploy/sources` 的 89 个目录一个不差，`deploy/licenses` 里的 406 个配方没有一个是厂商许可的；sourcepkg 在以前的代码上 7 项全过，在这一版上除了 `release` 都过（从空的 `tmp` 编，内核从 sstate 来，没有 `.config`，不是这次改动的事）；一个既是 GPL 又是厂商许可的配方，产品的解析跳过它，`bitbake` 点名失败，它的 native 版和既是 MIT 又是厂商许可的配方照常解析；按名字认的厂商许可、既是 GPL 又是厂商许可的配方被拒，`tools/sourcepkg_test.py` 测，这几个测试在以前的代码上不过；只有镜像等着它部署的配方（2026-12-20）：6T 的 `bitbake -g phone-image`（`product.yml`）带 `fajita-uboot.yml` 时 `phone-image` 的 `do_build`、`do_rootfs` 都依赖 `u-boot.do_deploy_archives`（它再依赖 `do_ar_original`、`do_ar_recipe`），不带时都不依赖，两种都依赖内核的；只在 `image_license.manifest` 里的 U-Boot 进源码包和 `licenses.tar.gz`，没有它的源码 `sources` 不过，`tools/sourcepkg_test.py` 测（以前的代码也这样收，这个测试在它上面只因说明的措辞不过）；带这个叠加文件的 6T `make product` 没从头编；私有层的真实构建没验证；书面提供的承诺和联系地址在发布说明里，机主给 |
| 手机带着、显示开源许可（2026-12-19） | 每个镜像（`PHONE_LICENSES_IMAGES`，默认 `phone-image`）里有一个压缩包 `/usr/share/phone/licenses.zip`：镜像和启动镜像里的 initramfs（`PHONE_LICENSES_WITH`，默认 `phone-initramfs`，每块板子都是它）装的每个包一条索引（包名、版本、配方、许可、文件），文本照 `license_image.bbclass` 的规矩取自配方的许可目录（包的许可的通用文本，加上 `LIC_FILES_CHKSUM` 列的文件），同样的文本只存一份。做这件事的是 meta-phone 的 `phone-licenses.bbclass`（`yocto/kas/phone-qemuarm64.yml` 全局 `INHERIT`，每个机型的 kas 文件都引入它）和它调用的 `files/phone-licenses.py`。不用 Yocto 的 `LICENSE_CREATE_PACKAGE`：它给每个配方装一个不压缩的 `/usr/share/licenses/<配方>` 目录，没有索引，同一份文本存很多遍，只带 `LIC_FILES_CHKSUM` 列的文件，也没法只列许可名不放文本。每个目标配方在 `do_populate_lic` 之后，这个类还在下载解开的源码里找 NOTICE 文件（`NOTICE`、`NOTICES`，可带 `.txt`、`.md`、`.rst`；不看 `.git`、链接和超过 1 MiB 的）拷进许可目录，写一份 `phone-licenses.json` 记下每个文件在源码里的路径、哪些是 NOTICE：Apache-2.0 §4(d) 要求再分发时带上作品的 NOTICE，`LIC_FILES_CHKSUM` 却不一定列它（picotts 的 `lib/NOTICE` 列了，以前也只在构建机的许可目录里，不在镜像里）。厂商的条款不会一不小心就进了手机（2026-12-20 起）：包的许可有一个是 `CLOSED`、名字里有 `proprietary`（不分大小写，如私有 BSP 仓库 DEMO 配方的 `Qualcomm-DEMO-Proprietary`）、合 `PHONE_LICENSES_WITHHELD`（产品的 kas 文件另加的 fnmatch 模式，默认空），或者 Yocto 没带它的通用文本（oe-core 的 common-licenses、公开层的 `LICENSE_PATH`）而这个配方的 `.bb`、`.bbappend`、`.inc` 有一个在公开层以外的（私有层：它的 `LICENSE_PATH` 里是厂商的条款，`do_populate_lic` 照样当通用文本拷过来），就只列许可名、不放文本。公开层是 `PHONE_LICENSES_LAYERS` 按目录名列的，默认和源码包的 `PHONE_SOURCES_LAYERS` 一样。配方自己说了算：`PHONE_LICENSE_TEXTS = "1"`，它的文本进手机（厂商的许可允许、要求随设备带上它的声明时，私有层的配方写上）；`"0"`，什么文本都不进（不许转给别人的）；别的值构建失败。为什么按层：只按名字认，私有层里新来的厂商许可没写 proprietary 就拦不住；按层认，私有层里的许可不管叫什么都扣下，私有层里只用有通用文本的开源许可的配方（比如往内核加 `.cfg`、`.dts` 的 `.bbappend`）照常显示，公开层里没有通用文本的许可（linux-firmware 的 `Firmware-*`）也照常显示，公开的产品的索引不变。`phone-licenses.json` 还记下配方的 `PHONE_LICENSE_TEXTS` 和它的 `.bb`、`.bbappend`、`.inc` 所在的层（解析配方时按名字算出，算进 `do_populate_lic` 的哈希，私有层加了 `.bbappend` 就不会用旧的结果）。手机上：设置 › 关于本机 › 开源许可（Shell 的 `system.licenses`，[19](19-core-apps.md)，[22](22-developer-api.md) §4.5）；项目页上每份文本按它在源码里的路径列出，长的折成几行（最多三行，2026-12-24 起：以前一行放不下就截成「…」，40 列的终端界面和九宫格机型 240 点宽的屏上 phone-fw 的文本都只看得到 `src/github.com/kario-os/kari…` 或 `pkg/mod/github.com/…`，分不出是哪份）；开发机的 `make build` 用 `phone-licenses.py dev` 写一个只有 Kario 自己（phone-fw：Kario 的许可、Go 依赖的许可和配方的 `PHONE_LICENSE_NOTICES` 点名的树里的声明，后者 2026-12-24 起）的文件。`tools/sourcepkg.py`（`make product`）多一项 `notices`：镜像里没有这个文件、镜像或 initramfs 的包有不在索引里的、镜像里某个 Apache-2.0 包的配方许可目录里有 NOTICE 文件而文件里这个包没有它，或者配方的许可目录里没有 `phone-licenses.json`（这个类以前的构建，源码没找过 NOTICE），都拒绝；文件里有 `CLOSED` 或名字带 proprietary 的许可的包的文本、它的配方又没写 `PHONE_LICENSE_TEXTS = "1"` 的（2026-12-20 起），也拒绝。同时修好：它找配方的许可目录时认得 RPM 把架构名的连字符写成下划线（QCM6490 的包在清单里是 `cortexa76_cortexa55`、许可目录是 `cortexa76-cortexa55`；以前这些配方的许可目录它都找不到） | 构建机上 ✓（2026-12-19，`make yocto-build`）：模拟器（qemu-t9）的文件 575 KiB（211 个包、100 个配方、196 份文本，NOTICE 有 picotts、phone-paint、e2fsprogs、libxml2 的），`ext4.zst` 大了 550 KiB、`ext4.verity` 大了 932 KiB（连同 phone-fw 变大的部分），wic 不变；ref-t9-qcm6490-4g 的 699 KiB（1757 个包，其中 1538 个内核模块，107 个配方，211 份文本，linux-firmware 的 `qcom/NOTICE.txt` 等也在），`ext4` 大了 1.06 MiB、`super.sparse` 大了 1.6 MiB，`abboot` 不变；ref-qwerty-qcm6490-4g、ref-flip-qcm6490-4g 也编过，文件 699 KiB、708 KiB，`notices` 都通过。以前的树上 `notices` 两台都拒绝、点名 picotts，这一版都通过。模拟器上的自测（`make yocto-selftest ONLY='开源许可'`）两个用例都过：phone-fw 的 Apache-2.0 文本，picotts 的 `lib/NOTICE`。`yocto/licenses-test.py`、`tools/sourcepkg_test.py`（`notices` 的测试和连字符的测试在以前的代码上不过）。厂商的许可只列名字（2026-12-20）：`yocto/licenses-test.py`、`tools/sourcepkg_test.py` 用私有 BSP 仓库 DEMO 那样的配方测，在以前的代码上不过（以前的类把 `Qualcomm-DEMO-Proprietary` 的文本放进文件，`notices` 现在拒绝它）；ref-t9-qcm6490-4g 先用以前的树、再用这一版编，`licenses.zip` 一个字节都不差（1897 个包、160 个配方、288 份文本，没有只列名字的；没有通用文本的许可只有 linux-firmware 的两个 `Firmware-*`，它在公开层里），`notices` 通过。构建机上没有私有层，真的私有层上没验证过（§8.6） |
| 静态链接的代码和启动文件也有许可（2026-12-20） | 整个链接进程序的别人的代码，许可和文本由链接它的配方写在 `LICENSE`、`LIC_FILES_CHKSUM` 里（像 `tools/gomodinc.py` 给 phone-fw 写的 Go 依赖），这样它既进手机上的文件，也进发布的许可清单。Rust 程序（phone-paint、phone-gui）编进去的 crate：`tools/cratelicenses.py` 由 `Cargo.lock` 生成 `<配方>-licenses.inc`：`cargo metadata` 按目标和构建机两个平台、配方开的特性（phone-gui 的 `kms`）算出真编进去的 crate（没编的只写在注释里，测试用的依赖不算），每个 crate 的许可照它 `Cargo.toml` 的 SPDX 写成 bitbake 的写法（`LicenseRef-` 的选项去掉：Slint 的 `GPL-3.0-only OR LicenseRef-Slint-…` 成了 GPL-3.0-only，phone-gui 本来就是这个许可），文本是 crate 根目录的许可文件，取自 bitbake 给 cargo 解开的源码（`${CARGO_VENDORING_DIRECTORY}`），没有许可文件的 crate 只列许可名；Kario 自己的 crate 不算（配方的许可就是它的）。`do_populate_lic` 把同名、同校验和的文件只存一份，`phone-licenses.json` 的 `also` 记下其余 crate 的路径，手机上每个 crate 的文件都按自己的路径列出、文本只存一份。文件头记着 `Cargo.lock`、`Cargo.toml` 里选 crate 的表和特性的摘要：`make test` 和 CI 的 `checks` 用 `--check` 比对（不用 cargo），`make yocto-src` 发现过期就重写，手动是 `make crate-licenses`（[38](38-contributing.md)）。Go 和 Rust 的标准库：`phone-licenses.bbclass` 给每个继承 `go`、`cargo_common` 的目标配方加上 go-runtime 的 BSD-3-Clause、libstd-rs 的 `(MIT \| Apache-2.0) & Unicode-3.0` 和它们的许可文件；别的整个链接进去的库由配方用 `PHONE_LICENSES_LINKED` 点名（kario-jsrt：quickjs，QuickJS-ng 的 MIT；phone-tee 的 TA：optee-os-tadevkit，OP-TEE 的 BSD-2-Clause），文本取自那个配方的许可目录，那个配方的许可变了 `do_populate_lic` 就停下。手机从它启动、却不在根文件系统里的文件（内核的 `Image`、设备树、SKU 的设备树和叠加、QCM6490 的引导程序 abl-kario；模拟器的 `uboot-qemu.yml` 里的 U-Boot，`tee-qemu.yml` 里的 U-Boot、OP-TEE 和 TF-A，6T 的 `fajita-uboot.yml` 里的 U-Boot）每个配方一条自己的索引「<配方> (deployed)」：版本、许可、文本照它的许可目录，`deployed` 是它 `do_deploy` 写的文件（链接的最短名字）。哪些配方：`PHONE_LICENSES_DEPLOYED`（默认内核、`EXTRA_IMAGEDEPENDS`、镜像的任务等着 `do_deploy` 的；每个都得有 `do_deploy`），`do_rootfs` 等它们的 `do_deploy` 和 `do_populate_lic`。不像 `license_image.bbclass` 自己的任务那样等整个依赖图的 `do_deploy`，也不等配方的 `do_build`（`base.bbclass` 让它等每个依赖的 `do_deploy`）：那样 `do_rootfs` 的 sysroot 会装进整个图的，libgcc 和 libgcc-initial 冲突，构建停下。Shell 把这一条并进同一配方、版本、许可、文本的项（内核：模块那一项），记在 `deployed`（[22](22-developer-api.md) §4.5）；设置在项目页写「不在根文件系统里：…」；没有包的项（引导程序）`packages` 也是这些文件名，以前的设置照样列出、打开。`tools/sourcepkg.py` 的 `notices` 多拒绝两种：发布的 `image_license.manifest` 列了部署文件的配方在文件里没有自己那一条、少了某个文件或者没有许可的文本；phone-paint 那一项缺 `Cargo.lock` 里某个编进去的 crate 的许可名或许可文件（`phone-paint-licenses.inc` 跟 `Cargo.lock` 对不上也拒绝） | 构建机上 ✓（2026-12-20，`make yocto-build`）：ref-t9-qcm6490-4g 的文件从 877.1 KiB（288 份文本，160 个配方）变成 967.7 KiB（347 份文本，161 个配方），多了 abl-kario（`LinuxLoader.efi`、`abl-unsigned.elf`，BSD-2-Clause & BSD-3-Clause & MIT）、内核（`Image.gz`、三个设备树、模块的 tgz）和 phone-sku（`.dtb`、`.dtbo`）三条，phone-paint 带上 64 个 crate 的许可（127 个文件条目）和 libstd-rs，phone-fw 带上 go-runtime，kario-jsrt 带上 QuickJS-ng；`ext4` 大了 115 KiB，`super.sparse` 大了 184 KiB，`abboot` 不变。模拟器（qemu-t9）的从 583.6 KiB（200 份文本）变成 673.2 KiB（256 份文本，102 个配方，内核那一条是 `Image`、`Image-initramfs-qemuarm64.bin`、模块的 tgz），`ext4.zst` 大了 82 KiB、`ext4.verity` 大了 124 KiB，wic 不变。以前的树上新的 `notices` 两台都拒绝（点名内核、设备树、abl-kario 的文件和 phone-paint 的 64 个 crate），这一版都通过。phone-gui（`phone-gui.yml`）的 `do_populate_lic` 过了：331 个 crate，有许可文件的 320 个都按自己的路径列着；phone-tee（`tee-qemu.yml`）的过了，许可 `Apache-2.0 & BSD-2-Clause`。这些叠加文件的镜像也编了（2026-12-20，`make yocto-build`），sourcepkg 的 `notices`、`image keys` 在每个上都过（别的几项要 `make product` 收的源码包，这里没收）：带 phone-gui 的模拟器镜像的文件 942.8 KiB、415 个文本，phone-gui 的 331 个 crate 有 607 个文件条目，指向 208 个文本，每个文本按 sha256 只存一份；`uboot-qemu.yml` 的 676.1 KiB，多了 U-Boot 一行（`u-boot.bin`、`u-boot-initial-env`，GPL-2.0+），`make yocto-uboot-test` 23 个用例都过；`tee-qemu.yml` 的 680.7 KiB，多了 U-Boot、OP-TEE（`optee/` 下 14 个文件，BSD-2-Clause）和 TF-A（`flash.bin`，BSD-2-Clause & BSD-3-Clause & MIT & Apache-2.0）三行，TEE 的自测 4 个用例都过（这个镜像第一次编时只列了 U-Boot 和 OP-TEE，`notices` 拒了它：TF-A 的 `flash.bin` 在发布清单里、文件里没有；叠加文件随后加上了 TF-A）；6T 带 `fajita-uboot.yml` 的 939.4 KiB，比不带的只多 U-Boot 一行（`u-boot.bin`、`u-boot-oneplus-fajita.img`、`u-boot-initial-env`）；不带它，这一版和以前的代码编出的 6T 文件一个字节不差（936.5 KiB）；ref-qwerty-qcm6490-4g、ref-flip-qcm6490-4g 的文件从以前的类的 877.1 KiB、886.4 KiB 到 967.7 KiB、977.0 KiB，`ext4` 大了 114 KiB、120 KiB，`abboot` 不变。模拟器上的自测（`make yocto-selftest ONLY='开源许可'`）在新镜像上两个用例都过。`tools/cratelicenses_test.py`、`yocto/licenses-test.py`、`tools/sourcepkg_test.py`、设置和 Shell 的单元测试（新的测试在以前的代码上不过）。**未上真机** |
| 许可要二进制带着的别的文本（2026-12-21） | 有的许可要二进制带着另一份文本：它不是配方自己的许可，`LIC_FILES_CHKSUM` 不列它，名字也不是 NOTICE。**AOMedia 的专利许可**（AOM Patent License 1.0 §1.2.1(b)：以源码以外的形式（二进制等）分发实现（Implementation）时，要把这份许可放进随实现提供的文档、法律声明或别的书面材料）：AV1 的每个实现都要带。镜像里的 AV1 实现只有 dav1d（FFmpeg 的 AV1 只经它的 `libdav1d`，FFmpeg 自己的 `av1` 解码器和 libaom 都没编进去，[11](11-platform-architecture.md) §18.1），dav1d 的 README 指向它源码里的 `doc/PATENTS`。**LICENSE.qcom**（高通的 `Firmware-qcom` 许可，§1.2(iii)：再分发可再分发的二进制代码时，必须带上写着这份协议条款的 .txt 文件）：高通的固件都要带。做法：配方在 `PHONE_LICENSE_NOTICES` 里点名这种文件，写法和 `LIC_FILES_CHKSUM` 一样（`file://<在 S 里的路径>;md5=<它的 md5>`）；`phone-licenses.bbclass` 在 `do_populate_lic` 之后像 NOTICE 文件那样把它拷进许可目录（`notice_<路径>`），`phone-licenses.json` 把它记成 NOTICE，手机上这个配方的每个包都带它、标成声明；源码里没有它，或者它的 md5 变了（许可换了版本），`do_populate_lic` 停下。dav1d 的配方点名 `doc/PATENTS`。phone-fw 的配方（2026-12-24 起）点名 Shell 编进去的输入法数据（`ime/data`，[16](16-input-method.md) §5）的四份声明：`NOTICE.CLDR`（读屏念的表情名，Unicode CLDR，Unicode License v3）、`NOTICE.PinyinIME` 和 `NOTICE.LatinIME`（两份 AOSP 词库，Apache-2.0）、`NOTICE.cnchar`（笔画数据，MIT），写成 `file://src/${GO_IMPORT}/ime/data/NOTICE.CLDR;md5=…`（go-mod 配方的 `S` 里 Kario 的树在 `src/${GO_IMPORT}`，源码 tar 和 git 两种取法都一样）。以前它们只在源码里、不在手机上：Unicode License v3 和 MIT 要副本带着版权和许可声明，Apache-2.0 §4(d) 要带着 NOTICE。现在手机上 phone-fw 那一项的文本最后是这四份，标成声明；点名的文件不按 NOTICE 文件的 1 MiB 上限（`PHONE_LICENSES_NOTICE_MAX` 只管按名字找到的），四份共 15 KB。`scripts/license-check.py`（每轮 CI 都跑）在 `ime/data` 有一份配方没点名的 `NOTICE.*`、md5 不对或点名的文件不在树里时失败，所以加一份新数据的声明就得在配方里点名它；`phone-licenses.py dev`（开发机的 `make build`）也带上配方点名的这些。不把文本拷进 Kario 的树：上游的源码带着它。也不加进 `LIC_FILES_CHKSUM`：那里是配方自己的许可（dav1d 的 BSD-2-Clause），专利许可不是，手机上它该标成声明。LICENSE.qcom 本来就随 linux-firmware 走：它的配方写了 `NO_GENERIC_LICENSE[Firmware-qcom] = "LICENSE.qcom"`，`do_populate_lic` 把它当 `Firmware-qcom` 的通用文本拷进许可目录，许可是 `Firmware-qcom` 的包在手机上、在 `licenses.tar.gz` 里都带着它；缺的只是检查。`tools/sourcepkg.py`（`make product`）的 `release`、`notices` 两项多拒绝这些（还是 7 项）：镜像里 AV1 实现的配方（`AV1`：dav1d、aom、svt-av1、rav1e）的许可目录里没有一份写着 AOM 专利许可标题的文件，许可有 `Firmware-qcom` 或 `Firmware-qcom-*` 的包的配方没有这个许可的通用文本；`licenses.tar.gz` 里没有同样字节的这份文件；手机的索引里这个配方的某个包没带同样字节的这份文本，或者只列了许可名（私有层的配方没写 `PHONE_LICENSE_TEXTS = "1"` 就是这样，上面「手机带着、显示开源许可」那一行）。通过时两项都说带了哪些 | 镜像**未构建**（流水线下一轮编）。改之前（2026-12-21，只读地查了构建机上一轮 r147 的构建）：模拟器、6T 和三台 QCM6490 参考机（ref-t9、ref-qwerty、ref-flip）的镜像都装着 `libdav1d7`，手机上的文件里它只有 `BSD-2-Clause` 和 `COPYING`，6T 发布的 `licenses.tar.gz` 的 `licenses/dav1d/` 也只有这两份：没有 AOM 的专利许可；6T 的 `linux-firmware-qcom-adreno-a630`、QCM6490 参考机的 `linux-firmware-qcom-adreno-a660`，和两者都有的 `linux-firmware-qcom-license`（都是 `Firmware-qcom`）在手机上带着 LICENSE.qcom（13962 字节），6T 的 `licenses.tar.gz` 有 `licenses/linux-firmware/generic_Firmware-qcom`；模拟器的镜像没有高通的固件。`yocto/licenses-test.py`、`tools/sourcepkg_test.py`（新的测试在以前的代码上不过）。**未上真机**。输入法数据的四份声明（2026-12-24）：模拟器（qemu-t9）的镜像在构建机上编过（`make yocto-build`），rootfs 的 `licenses.zip` 里 phone-fw 的 8 个包每个都带着这四份，标成声明，和 `ime/data` 的同样字节，`tools/sourcepkg.py` 的 `notices` 通过；开发机的自测（`make selftest ONLY='开源许可'`）开发机上跑的两个用例都过，设置页不折行的代码上新用例停在 `NOTICE.cnchar`；以前的配方上 `yocto/licenses-test.py` 不过，`scripts/license-check.py` 报四份没进手机的声明。模拟器镜像里的自测没跑，QCM6490 参考机的镜像没编（同一个配方、同一个设置页），**未上真机** |

### 8.6 还没做的

- 私有的 BSP 仓库、制品库和厂商交付的审查：只有 DEMO 占位的第一个例子，还没有真的厂商交付和采购合同（60（内部文档））。
- `firmware-oneplus-sdm845` 也带上一个 `LICENSE_FLAGS`，由 `yocto/kas/phone-fajita.yml` 明确接受（私有层的 DEMO 配方已经带了，§8.5）。
- 本仓库认得出固件文件的检查（`scripts/binary-check.py` 只认程序和大文件；kario-bsp 和私有仓库的 `layer_check.py` 按扩展名认，§8.1）。
- 仓库重组剩下的（§8.7 开头）：内部的发布按提交从 git 取 kario（内部文档 60 §7.5）。搬家和 BSP 的契约 2026-11-27 做了，生成的 SKU 文件 2026-12-23 移进了构建目录（§8.7.1），发布记下每个仓库的提交和 SBOM 2026-12-23 做了，镜像里的 `source.txt` 写上构建用的每个仓库的提交 2026-12-25 做了，内部商务键盘机的 `make biz-gen` 2026-12-25 起把它的 kas 文件和挂载交给 kario 的 `yocto-src`（§8.7.4）。
- 真的厂商进程的沙箱策略和 systemd 单元（自己的 uid、seccomp、Landlock、只给要的设备；私有仓库里只有 DEMO 的例子，§8.4）；系统服务自己的单元也降权。libcamera 隔离闭源调校模块（IPA）的那个进程的策略（§8.4）。
- 产品的模块密钥（HSM）。`phone-module` 签不了压缩的模块（内核配置开了 `CONFIG_MODULE_COMPRESS_*` 时 `modules_install` 装出 `.ko.xz` 一类），现在遇到就停下；`yocto-check.py` 还不拦直接 `inherit module` 的配方，靠镜像检查拦（§8.7.2）。
- 源码包（§8.5）：里面是镜像的包的配方、内核和镜像等着 `do_deploy` 的配方（引导程序，§8.5 GPL 的源码那一行）；静态链接进某个包的 GPL、LGPL 库，镜像里没有包写着它，就不在包里（构建的 `deploy/sources` 里有镜像构建用到的每个 GPL、LGPL 目标配方）。配方的压缩包里没有层的配置（`conf/`：`bitbake.conf`、发行版和机器的配置），它们在各层的仓库里，kas 文件钉着提交。配方的压缩包只收公开层的文件（`PHONE_SOURCES_LAYERS`，§8.5）：私有层（比如一个产品放在私有仓库里的层）里 bitbake 解析 GPL、LGPL 配方时读了的 `.bbappend`、`.inc` 和类不进去，`tools/sourcepkg.py` 的 `recipes` 一项把它们列成 `left out, private layer`；配方本身（`.bb`）在私有层里时（比如私有 BSP 层里厂商内核的配方），压缩包里没有 `.bb`，构建失败。私有层的 `.bbappend` 往 GPL、LGPL 配方的 `SRC_URI` 里加的补丁和配置片段照样进这个配方的源码（archiver 的 `original` 模式拿每个 `SRC_URI` 条目，不管它在哪个层），漏掉的是 `.bbappend` 本身：补丁怎么打、`EXTRA_OECONF`、`PACKAGECONFIG`、`do_configure:append` 这类改了怎么构建的写法。GPL 要的源码包括控制编译和安装的脚本（GPLv2 §3，GPLv3 §1 的「对应源码」），所以带这种 `.bbappend` 的产品发布前，机主要对每个这种文件定一条（**未定**）：公开它（搬进公开的层，kario-bsp 或 meta-phone；或者在产品的 kas 文件里把它的层加进 `PHONE_SOURCES_LAYERS`，那个层里 GPL、LGPL 配方读到的文件就都公开了，类也在内）；留在私有层，由法务看已经公开的源码（连同它加的补丁和片段）够不够；或者改掉，私有层不再改 GPL、LGPL 配方，厂商的东西放进单独的、不是 GPL 的配方。6T 和模拟器只用公开的层，什么都没漏。
- 手机上的开源许可（§8.5）：静态链接的代码由链接它的配方写许可、镜像以外的启动文件各有一条，2026-12-20 做了（§8.5「静态链接的代码和启动文件也有许可」）。一加 6T 的 U-Boot（2026-12-20 定了）：`fajita-uboot.yml` 里有 `PHONE_LICENSES_DEPLOYED:append = " u-boot"`，带它构建的镜像等 U-Boot、列它，源码包也收它的源码；不带它构建的镜像（018、12-28 的发布镜像）不变。U-Boot 现在不进任何分区（[39](39-oneplus-6t.md) §5.1：只 `fastboot boot`），**从把它刷进手机的那天起，产品镜像必须带这个叠加文件构建**（现在的产品构建不带，到时候要改）。还剩：部署的文件只认 `PHONE_LICENSES_DEPLOYED` 的配方，发布清单里多出来的（依赖图里别的有 `do_deploy` 的配方）由 `notices` 拒绝，不会自动补上（`tee-qemu.yml` 的镜像第一次编时就这样被拒，为了 TF-A 的 `flash.bin`，叠加文件随后列上了它）；开发机 `make build` 的文件（`phone-licenses.py dev`）仍然只有 phone-fw，没有 crate 和标准库的许可。
- 私有层的厂商许可（§8.5）：规矩定了（2026-12-20），私有层什么都不用写，厂商的许可在手机上只有名字。哪个厂商的许可允许、要求随设备带上它的声明，由机主看过那份许可再定，定了的配方写 `PHONE_LICENSE_TEXTS = "1"`（**未定**：私有 BSP 仓库的 DEMO 配方都没写）。构建机上的构建没有私有层，真的私有层上没验证过（测试用的是那样的配方）。源码包认厂商许可也用同一条规矩（2026-12-20，§8.5 GPL 的源码那一行）：`CLOSED` 或名字里有 proprietary（不分大小写）的配方不收；许可里同时有 GPL、LGPL、AGPL、MPL 的，产品构建跳过、`tools/sourcepkg.py` 的 `recipes` 一项拒绝，由人来定（比如把开源的部分拆成自己的配方、源码照给，厂商的部分留在另一个配方里）。现在 kario 以外的层里没有这种配方：私有 BSP 仓库的四个 DEMO 配方只写厂商的许可；鸿雁、飞钱的层是私有的（仓库 kario-os/hongyan、kario-os/feiqian），它们的配方没有 GPL、LGPL、AGPL、MPL 的许可。
- 许可要二进制带着的别的文本（§8.5，2026-12-21）：SG560D-CE 的高通固件在产品的私有层里，公开的构建没有它，这条检查只在测试里对着那样的配方跑过。它的许可若是 `Firmware-qcom`（LICENSE.qcom），私有层的配方要写 `LICENSE = "Firmware-qcom"`，`LIC_FILES_CHKSUM` 列交付里的 `LICENSE.qcom`，`NO_GENERIC_LICENSE[Firmware-qcom] = "LICENSE.qcom"`，再写 `PHONE_LICENSE_TEXTS = "1"`：私有层里 Yocto 没有通用文本的许可默认只列名字，那样 `tools/sourcepkg.py` 的 `notices` 拒绝它（LICENSE.qcom 要求带上条款）。交付的固件是不是这份许可（还是高通别的协议：名字带 proprietary 的在手机上只列名字，那份协议要不要带上条款另看），机主看了交付再定（**未定**）。改了以后的镜像没编过，手机设置里 dav1d 那一项的 `doc/PATENTS` 没看过。
- 厂商安卓 HAL 的 binder 后端（§7.4、[11](11-platform-architecture.md) §16）；HAL 宿主进程的沙箱容器（第一步有了，§8.10.4）。
- 内核契约剩下的（§8.10.6）：厂商内核的公共配置片段、安卓通用内核上的测试、各类硬件在厂商内核上的后端。
- 闭源的传感器程序：Kario 定的协议和 `hal/sensor` 这一头有了（§8.6.1），光线、距离传感器经它读；厂商的传感器 HAL 答它的桥（HAL 宿主进程里的 `phone-hal-sensors`，§8.10.4）在 QEMU 的镜像里对着假的传感器 HAL 跑着，模拟器的板子经它读光线和距离（2026-12-17）；真的 HAL 还没有（要真的厂商 BSP）。协议里还没有加速度计（`accel`、`steps` 类型），所以 6T 这种传感器在中枢后面的手机没有方向和计步（§8.6.2）。
- 基带：联发科的后端和胶水（§8.9，**未实现**）；通话声音的胶水改成跟着 telephonyd 的通话、`phone-qcom-audio` 搬出高通的包、telephonyd 的单元不再写死 ModemManager（§8.8 末尾）。

#### 8.6.1 传感器程序的协议

> 状态：协议和 `hal/sensor` 这一头（`hal/sensor/hub.go`、`proximity.go`）✓，光线传感器和距离传感器（通话时贴脸，§7.4）经它读，单元测试对着一个假的传感器程序 ✓（`hal/sensor/hub_test.go`、`proximity_test.go`）；Shell 通话贴着耳朵时才开距离传感器、读数管触摸和贴脸灭屏（`shell/callprox.go`，单元测试 ✓）；模拟器的两块板子写 `sensors = "hub"`（2026-12-17），手机的板子还没有写，也没有真的传感器程序答它，**未上真机**。厂商的传感器 HAL 在 HAL 宿主进程里答它：桥 `phone-hal-sensors`（§8.10.4）在 QEMU 的镜像里对着假的传感器 HAL 开着，libgbinder 那层在那里跑过（2026-12-17，用例「传感器 HAL（模拟器）」，QEMU 上连跑三次 ✓：列出、读数、报回叫醒手机的读数、关掉、假 HAL 被杀后重新 `initialize` 都对）；接真的 HAL **未实现**（要真的厂商 BSP：真的传感器中枢；比安卓 13 老的 BSP 的传感器 HAL 是 HIDL 的，桥不讲）。

传感器在传感器中枢后面的手机（高通的 SLPI 一类，6T 就是，[39](39-oneplus-6t.md) §10），内核里没有它们的 IIO 设备，只有厂商的传感器程序（安卓的传感器 HAL）读得到。Kario 不链接它，定一个协议让它来答：

- 传感器程序在 `/run/phone-sensors/sensors.sock` 上听（Unix 流式套接字；它的沙箱只给这个目录可写），`hal/sensor` 去连；连不上或断了每秒重连一次，所以传感器程序可以比 Shell 晚起。
- 帧和系统服务的一样是 `wire` 的，一行一个 JSON：请求 `{"id", "method", "params"}`，回答带同一个 `id`，成功 `{"id", "ok": true, "result"}`，拒绝 `{"id", "err"}`。
- `subscribe`：之后每个读数单独一行、不带 `id`：`{"event": "sample", "name", "values": [...], "time_ns"}`，`time_ns` 是 CLOCK_BOOTTIME 的纳秒（和内核、安卓的传感器事件一样）。
- `list`：回答 `{"sensors": [{"name", "type", "unit", "min", "max", "resolution", "rate_max_hz"}]}`。类型现在有两种：`light`（`values[0]` 是勒克斯）和 `proximity`（`values[0]` 是厘米，小于 `max` 算近；只分远近的传感器报 0 或 `max`，和安卓的一样）。
- `start {"name", "rate_hz"}` 开一个传感器，它每秒最多发 `rate_hz` 个读数（光线、距离这种变了才报的发得更少）；`stop {"name"}` 关掉它。

Kario 这一头：板子写 `sensors = "hub"`（`tools/sku.py` 只认 `iio` 和 `hub`；`iio` 是默认，不进 `sku.json`），Shell 开光线传感器时就经传感器程序（`sensor.Open`）；`light_sensor` 这时是传感器程序给它起的名字，不写时用 `list` 里第一个 `light`。连上以后 `hal/sensor` 订阅、列出、按每秒 2 次开光线传感器。Shell 亮屏时在例行检查里读它（`Lux`），读的是收到的最后一个读数，从不等传感器程序；30 秒没人读（灭屏了）就 `stop`，下次读时再 `start`，新读数来之前还是停以前的那个。不是数的读数、别的传感器的读数、不成消息的行都不算，负数算 0。传感器程序没有这个名字的光线传感器、拒绝 `start`、还没发读数、或者断了，`Lux` 报错说是哪一样，Shell 记一次日志，自动亮度停在原来的亮度。

距离传感器（`hal/sensor` 的 `Proximity`，Shell 的 `shell/callprox.go`）：Shell 只在有通话（不只是来电在响）、声音走听筒时开它，开免提、挂断就关；`Start`、`Stop` 从不等传感器，读数从通道上来，Shell 的循环不去问它。经传感器程序时 `Start` 才去连，订阅、列出，按每秒最多 5 次开 `list` 里第一个 `proximity`，`values[0]` 小于它的 `max` 算近；`Stop` 发 `stop`，关掉自己发送的一头（程序读完 `stop` 读到结尾，照样能回），等程序回了它、断开连接、或 2 秒没回再断开：程序可能还在回前一个请求（传感器集线器开一个传感器要一会儿），马上断开它这个回答就写不出去，写不出去就丢下连接的程序读不到 `stop`，传感器会一直开着。经 IIO 时（板子不写 `hub`、部件里有距离传感器，即 `sku.json` 的 `proximity`；IIO 的距离设备也可能是天线旁的 SAR 传感器）取第一个有 `in_proximity_raw`（或 `in_proximity0_raw`）的设备，原始读数不小于驱动的 `in_proximity_nearlevel`（vcnl4000 的来自设备树的 `proximity-near-level`，没写是 0）算近，驱动没给时用板子的 `proximity_near`，两样都没有时 Shell 记一行日志、不读（算有传感器、没读数）；开着时每 200 ms 读一次（不是每个驱动都有越过阈值的中断），关了就不读，驱动自己让它断电。远近变了才报，每次开后的第一个读数总报。读不到（设备没了、读数不是数）、传感器程序没有距离传感器、拒绝 `start`、连不上或断了，报一次错，Shell 记日志、忘掉读数：传感器程序答的列表里没有距离传感器（`ErrNoSensor`）时 Shell 算这台手机没有距离传感器，通话中没有贴耳的规则、触摸照常，之后读到一个数又算有；别的错照还没读数办（贴着耳朵时按音量键或按住屏幕唤醒触摸，[19](19-core-apps.md) §5.6）；开着时每秒重连一次，读数回来接着用。板子不列距离传感器、也不写 `hub` 时 Shell 不开传感器，算没有（2026-12-14，报告 018 §4.3）。

#### 8.6.2 加速度计（2026-12-17）

> 状态：`hal/sensor/accel.go` 读 IIO 的加速度计和计步器、算方向，单元测试对着假的 IIO 目录 ✓；Shell 这边的方向、计步、抬起唤醒和相机转正照片（`shell/accel.go`）单元测试 ✓，开发机的自测用模拟的加速度计（「抬起唤醒」「方向」，[13](13-prototype.md)）。参考机的板子还没做，**未上真机**：BMA400 的轴的正负、设备树写不写 `mount-matrix`、这块板子上驱动给不给 `in_steps_input` 都**未验证**。

谁有：板子的部件里有种类为 `accelerometer` 的（参考机三部的 BMA400，§9.3），而且 `sensors` 是 `iio`，`sku.json` 就写 `accelerometer = "iio"`；模拟器的两块板子写 `accelerometer = "sim"`；开发机（没有 SKU）上也是模拟的。别的板子（6T：传感器在 SLPI 后面，§8.6.1 的协议里还没有加速度计；部件表里没列它的板子）的 `sku.json` 里没有，Shell 不开、不读：应用的三个能力都回 `this phone has no accelerometer`，设置里没有「抬起唤醒」那一行，照片照原样存、照原样看。

读法（`hal/sensor` 的 `OpenAccel`）：取第一个三个轴都有的 IIO 设备，读 `in_accel_{x,y,z}_input`（m/s²），没有时读 `_raw`，按轴自己的或共用的 `scale`、`offset` 算 (raw + offset) × scale；设备的安装矩阵（`in_accel_mount_matrix`、`in_mount_matrix` 或 `mount_matrix`，来自设备树的 `mount-matrix`）按行把芯片的轴转到屏幕的轴，全是 0 或读不懂时不转。屏幕的轴照安卓的：x 向屏幕右边，y 向顶边，z 从屏幕里出来，屏幕朝上平放时 z 读 +1 g。计步器是同一颗芯片的 `in_steps_input`（`OpenMotion`，深度待机判断静止也用这个设备，[28](28-battery.md) §13.3），从开机数起；没有这个文件就没有计步。和距离传感器一样，Shell 以 root 运行时才开。

方向（`OrientationOf`）：总加速度在 0.5–1.5 g 以外的读数不算（摇着、掉着），方向不变；屏幕平面和水平面的夹角大于 65° 算平放（`face-up`、`face-down`），平放着要小于 55° 才算竖起来；竖着时取向上的方向离得最近的那条边，原来是哪条边的，偏离它 60° 以内不换。

什么时候读：在 Shell 的循环外面每 200 ms 读一次（经 I2C），只在有东西要的时候：亮着屏、前台应用跟着方向；系统相机的取景框开着；抬起唤醒开着、屏幕熄着、盖子没合上。都不要了就停。读不到时每种错记一次日志、方向不变。

- 应用：`orientation.watch`、`orientation.stop`、`steps.get`（[22](22-developer-api.md) §4.15；`steps.get` 要运行时权限 `activity`）。
- 相机：按快门那一刻最近一次竖着的方向，把照片顺时针转 (4 − 转数) mod 4 个四分之一圈再存进图片（相机的画面在竖着拿的手机上是正的，右边朝上拿时拍到的画面顺时针转了四分之一圈）；JPEG 按质量 90 重新编码，PNG 还是 PNG；转不了时照原样存、记日志（[19](19-core-apps.md) §2）。
- 图片：看一张照片时跟着方向，在 `image` 节点写 `turn`（[22](22-developer-api.md) §3），Shell 转了再缩放，缓存按尺寸和转数分开存。
- 抬起唤醒：设置 › 显示与亮度 › 抬起唤醒（`lift_to_wake`，默认关）。熄着屏的手机从平放拿到竖着（顶边、左边或右边朝上；倒着的不算）就亮屏；两次读数之间挂起过就不算（拿起来又竖着放进口袋的不是抬起）。耗电和挂起见 [28](28-battery.md) §14。
- 模拟：模拟的加速度计开始时竖着拿、不动，步数是 0（单元测试里设）；自测的 `accel tilt <方向>` 改它，`accel orientation`、`accel turned`、`accel lifted`、`accel unlifted` 等着看结果，`require-accel` 让没有模拟加速度计的机器跳过这个用例（[13](13-prototype.md)）。抬起唤醒开着时设置里的副标题写明是模拟的。

### 8.7 仓库的组织（决定了的设计；搬家 2026-11-27 做了，搬家后的 6T 镜像 11-28 起上了真机）

负责人问的七个问题的答案。每一条都是定下来的设计。做了的：SKU 的第二个搜索路径（§8.7.1，2026-11-26）；2026-11-27 的窗口里，BSP 层的搜索路径（§8.7.1）、契约的包名和 `yocto-check.py --layer`（§8.7.3），6T 的高通部分从 `yocto/meta-phone` 搬进公开的 [kario-bsp](https://github.com/kario-os/kario-bsp)（§8.7.6）。kario-bsp 2026-11-27 起发布在 GitHub 上，`phone-fajita.yml` 固定的是它的一个真的提交（`commit:` 那一行，2026-12-08 起加上它的标签 `tag:`，§8.7.6），`make test` 和 CI 也按这个提交取它（§8.7.1）。完整的构建和测试（内部文档 60 的四条链）2026-11-27 跑过，都通过（夜间链 d99），QEMU、产品和 6T（连同 A/B）镜像的包清单和搬家前的一样；之后的夜间链 r86、d100、r87、d101、d102、d103 每次都从固定的 kario-bsp 构建 6T 的镜像，模块签名的核对都通过。搬家后构建的 6T 镜像上了真机：报告 009（2026-11-28，kario 钉的 kario-bsp `f228abe`）和 011（11-29，`85b4708`），009 里开机、模块签名、通话、移动数据和 IMS 注册都通了；报告 008 及以前的是搬家前构建的。2026-12-23 做了：kario 的 `gen` 把生成的 SKU 文件写进构建目录（§8.7.1）；内部仓库的三个发布目标记下每个仓库的提交、随发布给出 SBOM（§8.7.4）。2026-12-25 做了：镜像里的 `source.txt` 写上构建用的每个仓库的提交（§8.7.4）。还没做的：产品的模块钥匙（§8.7.6）；产品的构建照旧从旁边检出的 kario 取（按提交取是内部文档 60 §7.5 的下一步）。

#### 8.7.1 SKU 放在哪

- **SKU 文件只写硬件事实和功能开关**：哪块板、屏、键盘、内存档、地区、产品层（§1），板子上有什么（`modem`、`gnss`、`nfc`、`fingerprint`、`ims`、`[audio]`、`[partitions]`……）。开关的值是 `tools/sku.py` 认识的那几个：Kario 的一个接口，或者一个开源的实现（`ims = "81voltd"`）。
- **不写进 SKU 的**：哪个厂商配方实现这个开关、制品库的地址和校验和、用哪个 BSP 层。这些归 BSP 层的机型和产品的 kas 文件：机型把开关换成自己的配方（就像 `oneplus-fajita.conf` 按 `PHONE_IMS = "81voltd"` 装 `81voltd phone-qcom-pdc`），产品的 kas 文件选 BSP 层、固定它的提交（§8.2）。闭源的实现需要一个开关值时，`tools/sku.py` 加一个不指名实现的值（「BSP 层按契约提供」，§8.7.3），不加厂商配方的名字。
- **所以产品宣布以后它的 SKU 就公开**：一个 SKU 打开了闭源的驱动，SKU 文件里也只有「有相机」「有 IMS」这样的事实，没有厂商的东西。产品宣布以后，它的板子、屏、键盘、产品层和 SKU 进本仓库的 `sku/`，和现有的一样过 `make test` 里的 `sku.py check`。
- **还没宣布的产品**的这些文件放在内部仓库里一个结构相同的 `sku/` 目录，宣布那天整体搬进本仓库。`tools/sku.py` 的第二个搜索路径（2026-11-26 做了，`tools/sku_test.py` 的 `SKUPathTest`）和构建流程要改的：
  - **环境变量 `KARIO_SKU_PATH`**：一串目录，用 `:` 隔开，每个的结构和 `sku/` 一样（`boards/`、`displays/`、`keypads/`、`products/`、`skus/`），排在本仓库的 `sku/` 后面；内部仓库的 Makefile 设它。`load`、`names` 在所有这些目录里找，SKU 和它用的板子、屏、键盘、产品层可以各在一处（内部的 SKU 用本仓库的屏和键盘）。同一个 id 两处都有就报错，不让一个遮住另一个；目录不存在、写了两次、就是本仓库的 `sku/`，或者里面有 `keys.toml`，都报错：键码表只有一份，在本仓库。
  - `sims` 写的 `cmd/kario/skus.json` 进 git、随 SDK 公开：只写本仓库的 SKU（`names("skus", own=True)`），设了 `KARIO_SKU_PATH` 也一样，测试核对写出来的和不设时一字不差。Makefile 的 `make skus`、`sku-<名字>` 目标读 `sku/skus/*.toml`，只列本仓库的。
  - 板子的设备树内核源码里没有（产品自己的树，由 BSP 层的内核配方加进去）、板子的机型又不是本层的：标签的核对跳过，由那个构建去查；本层的机型照旧报错。`make sku-check` 和 CI 的内核树（2026-12-16 起）已经打上了给的 BSP 层里 linux-yocto 的 bbappend 给这些机型加的补丁里的设备树（§2 的「对着哪棵内核树」），kario-bsp 的两块 QCM6490 底板的树在里面，所以那里 13 个 SKU 一个也不跳过，测试也没有跳过的；补丁打不上、打完板子的树还不在就失败，不跳过。还会跳过的只有原样给的 `PHONE_KERNEL_SRC` 里没有的树，和机型的内核有自己的配方（不是 linux-yocto 加 bbappend）、由那个配方加的树。
  - `gen` 把生成的文件写进构建目录，不写进本仓库的工作树（2026-12-23 起）：可发布的构建按提交从 git 取 kario（§8.7.4），取出来的那份没有这些文件也能用。`tools/sku.py gen <SKU> --work <目录>`（`make sku-gen` 给它 `$(WORK)`）把 `phone-sku` 的文件（`sku.json`、`partitions.conf`、`overlay.dts`……）写进 `<目录>/build/phone-sku/`，配方用 `FILESEXTRAPATHS:prepend := "${TOPDIR}/phone-sku:"` 取；local.conf 里 SKU 的那几行写进 `<目录>/build/conf/sku.conf`，开头是板子的机型（`MACHINE = "kario-qcm6490"`）。git 里的 `yocto/kas/sku.yml` 只有一段 `zzz-sku`：`require conf/sku.conf`（bitbake 先在构建目录里找）；Makefile 把它接在每个 kas 配置的后面（`SKUYML`），SKU 写了 `web = true` 时在它前面接上 `yocto/kas/webview.yml`（`tools/sku.py kasextra`，`SKUEXTRA`）。`gen` 删掉旧位置的文件（`yocto/meta-phone/recipes-phone/phone-sku/files/`、`yocto/kas/generated/sku.yml`），还从那里读的构建就失败，不会悄悄拿到上一次 `gen` 的 SKU；`build/sku/<SKU>/` 里留一份给人看。`sku.conf` 的 `MACHINE =` 盖过 kas 按 `machine:` 写的 `MACHINE ??=`，所以自己换机型的 kas 文件（`tee-qemu.yml`）在 `zzz-sku` 后面的一段里再设一次机型（`zzz-sku-tee`）。测试是 `tools/sku_test.py` 的 `test_gen_writes_into_the_work_directory`（`gen` 之后 `git status --porcelain --ignored -- yocto/` 不多一行）、`test_sku_conf_names_the_machine`（也核对每个换机型的 kas 文件都再设一次）、`test_the_builds_kas_chain`。
  - 对着机型文件的检查（触摸屏编进内核、`[audio]` 和 `PHONE_AUDIO_*` 一致、按 `PHONE_IMS` 装 IMS、引导程序管槽时的 `phone-abslot`，§2、§8.7.3）在本层和 BSP 层里找机型文件（2026-11-27 做了）：**环境变量 `KARIO_BSP_LAYERS`** 是一串 BSP 层的目录（`:` 隔开，每个要有 `conf/layer.conf`，不能写两次、不能是 meta-phone），同一台机型两处都有就报错；机型文件 `require`、`include` 的文件照 bitbake 的读法算进来（2026-12-23 起）：先在它旁边找、再按给的层的顺序找，内容放在那一行，后面的赋值盖前面的，`?=`、`??=`、`+=`、`:append` 各个检查照旧读，不展开变量；`require` 的文件哪个层都没有就报错（oe-core 的 `conf/machine/include/` 下的调优文件除外，这里读的变量它们一个不设），`include` 的没有就跳过，套成圈报错；`sku.py check` 列出每个机型读到的别的文件；BSP 层的内核配方（和追加文件）取它旁边的和 meta-phone 的配置片段，也取它的 `FILESEXTRAPATHS` 在 kario 检出里指的目录（`${PHONE_FW_SRCDIR}/<目录>`，按机型的覆盖）里的，和 bitbake 一样先找那里（2026-12-22 起；kario-bsp 的 linux-sdm845 要这样取 kario 的 `phone-hardening.cfg`，§8.10.8）。本仓库的 kas 文件构建的机型（`yocto/kas/*.yml` 的 `machine:`，比如 6T 的）哪个层都没有时，`sku.py check` 和 `gen` 报错，不悄悄跳过；别的板子的机型找不到才跳过（§8.2）。`sku.py check` 列出查过的机型文件。Makefile 给它 kario-bsp 的层：`make test`、`make sku-check` 按 `phone-fajita.yml` 固定的提交把 kario-bsp 取进 `build/kario-bsp`（`make bsp-fetch`、`scripts/kario-bsp.py`，取不到、GitHub 上没有固定的标签或者标签在别的提交上都失败），`KARIO_BSP=../kario-bsp` 换成自己的检出（[38](38-contributing.md) §11）。测试是 `tools/sku_test.py` 的 `BSPLayersTest`。
  - **kario-bsp 的机型也一样**（2026-12-24 起）：板子的机型是 kario-bsp 的（`tools/sku.py bsp`：板子的镜像构建用的 kas 文件，也就是板子写的 `kas`，没写就是 `machine:` 是这台机型的那个，固定了 kario-bsp；机型不是 meta-phone 的、不是 QEMU 的，又有本仓库的板子这样构建它：6T 的 `oneplus-fajita`，三部 QCM6490 参考机的 `kario-qcm6490`），给的层里又没有这台机型时，`sku.py check`、`gen` 和 `boardprobe` 也报错，提示 `make bsp-fetch`。`phone-qcm6490.yml` 不写 `machine:`（SKU 生成的文件写），所以以前只有 6T 报错（翻盖机的 `gen` 因为读不到外屏驱动的内核设置也报错），T9 和全键盘的 SKU 照样生成，只是缺 kario-bsp 的层给的东西：新的树里 `make yocto-build SKU=ref-t9-qcm6490-4g` 生成的 `boardprobe.json` 没有 UCM 配置设的混音控件（`audio.controls`；10439 字节，带着层是 11147 字节），镜像就随构建前取没取过 kario-bsp 而不同。`make sku-gen`（`make yocto-build` 和各个 `yocto-*` 目标经它）对这样的 SKU 先跑 `make bsp-fetch`，和 `make sku` 一样，取的总是固定的那个提交（以前取过别的提交的也换回来）；QEMU 和 `kario-qcom` 的 SKU 照旧不取、不联网，给不给层生成的文件都一字不差。只看机型在不在 meta-phone 不够：内部的商务键盘机的机型 `kario-qcm6490-biz` 在私有 BSP 仓库的层里，`make biz-gen` 只给 `gen` kario-bsp 的层（先取好），它构建用的是内部仓库自己的 kas 文件，所以它照旧生成（它的计划一直带着 kario-bsp 的 UCM 控件，没有这个问题）；产品的板子用 kario 的 kas 文件、机型在自己私有层里的（`SKUPathTest` 的 `secret-board`）也照旧生成：本仓库没有板子构建这台机型，它的层由产品给。测试：`BSPLayersTest` 的 `test_files_never_depend_on_kario_bsp`、`test_sku_gen_fetches_kario_bsp_first`。
  - 内部仓库的 `make biz-check` 用两个 SKU 路径和 kario-bsp、私有 BSP 仓库的层跑 `sku.py check`；本仓库的 `make test` 只查自己的 SKU。
  - 还没做的：内部仓库读旧位置的地方跟着改。内部商务键盘机的构建照旧把生成的文件从 kario 的工作树拷进自己的构建目录（`build/biz/`）再从那里读，产品的 kas 文件照旧 `include` 旧的 `sku.yml`（内部文档 60 §7.3、§7.5）。

#### 8.7.2 外部的驱动：三种来源，怎么构建

都经 BSP 层进镜像：BSP 层的仓库只有配方（§8.2），源码和文件在别处，配方按固定的版本取。

| 来源 | 放在哪 | 配方 |
|------|-------|------|
| 内核的驱动，有源码 | 厂商的内核树（一个私有的内核仓库），或者厂商单独给的模块源码仓库 | 厂商内核：`SRC_URI` 指内核仓库，`SRCREV` 写全 40 位的提交，`require` 本仓库的 `phone-kernel.inc`。树外的模块：一个 `inherit phone-module` 的配方（oe-core 的 `module` 加安装后的签名，下面），`SRC_URI` 指模块源码的固定提交，对着镜像里的那个内核编，版本和 `vermagic` 自然一致 |
| 用户态的程序，有源码 | 厂商的 git（我们在私有仓库里镜像一份）的固定提交 | 普通的配方（meson、cmake……），装成一个单独的、进沙箱的进程（§8.4） |
| 只有二进制 | 制品库，按 sha256 寻址（§8.1） | `SRC_URI` 是制品库的地址，`SRC_URI[sha256sum]` 核对，只有 `do_install`；只有二进制的 `.ko`：配方也 `inherit phone-module`，`do_compile[noexec] = "1"`，`do_install` 把它装进内核的版本目录（`${nonarch_base_libdir}/modules/${KERNEL_VERSION}/`），装完由类签名（下面）；它的 `vermagic` 和镜像的内核对不上，签名那一步就停下（`bbfatal`） |

- 每个闭源配方写厂商的许可证名和许可文本（`LIC_FILES_CHKSUM`），不写 `CLOSED`；`LICENSE_FLAGS = "vendor-<厂商>"`，只有构建那个产品的 kas 文件接受它（§8.5）。
- **模块签名是签名，不是加密**。构建时用 SHA-512（`CONFIG_MODULE_SIG_SHA512`）算出模块文件的摘要，用私钥对摘要签名，签名（一个 PKCS#7 / CMS 结构）接在 `.ko` 文件的末尾；内核里只有对应的公钥（构建时编进内核的那张证书）。加载时内核重算摘要、用公钥验签名：没有签名、签名的钥匙内核不认识、签过以后文件改了一个字节，都验不过，lockdown（integrity）下内核就拒绝加载（[39](39-oneplus-6t.md) §8.3）。模块本身原样不动：谁拿到文件都能读、能反汇编；签名只证明「有私钥的人签过它，之后没改过」，不隐藏任何东西。签名的工具是内核源码树里的 `scripts/sign-file`，碰巧用的是 OpenSSL 的 libcrypto（所以内核配方要 `openssl-native`）。私钥放进 HSM 以后，`CONFIG_MODULE_SIG_KEY` 写一个 `pkcs11:` 地址，`sign-file` 经 OpenSSL 让 HSM 签，私钥不出 HSM（我们的内核和 OpenSSL 版本上**未验证**）。
- 本仓库的内核自己的模块在内核安装那一步签（现在就这样）。树外编的模块和只有二进制的 `.ko`：内核的 `modules_install` 要私钥才签，OE 交给别的配方的那份内核构建目录里没有私钥：`kernel.bbclass` 的 `do_shared_workdir` 只拷 `certs/signing_key.*`，用 Kario 的钥匙时那只有证书 `signing_key.x509`，`modules_install` 给树外模块签名失败了一声不吭（`scripts/Makefile.modinst` 里的 `|| true`），所以 `inherit module` 的配方装出来的模块没签名，镜像检查 `modules-signed` 让镜像构建失败（在构建机上 QEMU 和 6T 的构建里看过，2026-12-13；现在 Kario 和 kario-bsp 都没有 `inherit module` 的配方）。所以由 meta-phone 里一个公共的类在安装后用 `sign-file` 和同一把钥匙签，`modules-signed` 再核对一遍：`phone-module.bbclass`（2026-12-13，下面两条）。钥匙从不交给厂商。
- **`phone-module` 做什么**：`inherit module`，再在 `do_install` 之后、打包之前加一个任务 `do_phone_modsign`（`files/phone-modsign.py`）。配方装的每个 `.ko` 先要是镜像内核这个版本的模块：`vermagic` 的第一个词是内核的 `include/config/kernel.release`（只有二进制的模块对不上，就在这里拦下），是 ELF 的模块、没压缩（`sign-file` 签的是没压缩的模块）。有一个不是，就把所有问题一起报出来、`bbfatal`，一个文件也不动。都是，就逐个：已经带着的签名（厂商的，或这一步上次签的）先剪掉；用 `${KERNEL_STRIP} --strip-debug` 剥掉调试信息（内核自己的模块 `INSTALL_MOD_STRIP=1` 也这样剥；签了以后打包不再剥，OE 的打包认得签过的模块，不剥也不拆调试信息）；再用共享的内核构建目录里 `make-mod-scripts` 编的 `scripts/sign-file`、内核 `.config` 的 `CONFIG_MODULE_SIG_HASH`、那里的证书 `certs/signing_key.x509` 和构建目录的钥匙 `PHONE_MODULE_KEY` 签（钥匙和证书不是一对，`sign-file` 就失败）。钥匙的校验和进这个任务的签名（和 `phone-kernel.inc` 一样），共享的 sstate 就不会把一把钥匙签的模块交给另一个构建目录。镜像检查 `modules-signed` 再核对一遍，连内核开机时从 initramfs 加载的模块一起（§8.5）。测试：`yocto/modsig-test.py` 在主机上对着假的内核构建目录（假的 `sign-file`、`strip`，真的 OpenSSL）测签名这一步；`yocto/meta-phone-modtest` 层（只有 `yocto/kas/phone-qemuarm64-modtest.yml` 加它）的 `phone-modtest` 模块对着 QEMU 的内核编、进根文件系统和 initramfs，镜像检查过得了，配方换回 `inherit module` 就过不了（构建机，2026-12-13；开机加载它**未验证**，6T 上**未上真机**）。
- **配方怎么拿到它：按名字**（决定，2026-12-13）。树外的模块和只有二进制的模块的配方写 `inherit phone-module`，不写 `inherit module`；别的层的模块配方（meta-qcom 的 `*-dlkm`、oe-core 的 `lttng-modules` 一类）要进镜像时，产品的层给它一个 bbappend，一行 `inherit phone-module`。不给每个 `inherit module` 的配方自动加：那要一个全局的类（`INHERIT`）或者改 oe-core 的 `module` 类，会不声不响地改掉 BSP 层的模块配方，也改掉 6T 构建里这些配方的任务签名。忘了写的配方，镜像检查 `modules-signed` 让镜像构建失败，不会到了手机上才发现。

#### 8.7.3 BSP 的接口：要抽象，抽象在哪

**要抽象，就抽象在现在已经在用的 Linux 标准接口上**，再加几个 Linux 没有、Kario 自己定的小接口；不另造一层 HAL。Shell、服务、渲染器对着这些接口写，BSP 层负责让它们在那块板上成立。一个 BSP 层要提供的东西（「BSP 契约」）：

| 项 | BSP 层要给什么 | 谁核对 |
|----|--------------|-------|
| 机型 | `conf/machine/<机型>.conf`：调优、内核、设备树、`MACHINE_FEATURES`、镜像格式；ABL 一类的引导程序要的启动镜像参数（`phone-bootimg`） | bitbake 解析；`tools/sku.py check`（带上 BSP 层的路径，§8.7.1） |
| 内核 | `require phone-kernel.inc`：lockdown、模块签名；Kario 的配置片段一条不少（`phone-*.cfg`：沙箱要的 Landlock、seccomp、cgroup v2、memfd、命名空间，系统更新要的 dm-verity、squashfs、nbd） | 有没有 `require`：`tools/sku.py check`（§2，2026-12-13 起），机型的内核配方不论叫什么、放在哪；契约检查查不出自己没跑。然后 `phone-kernel.inc` 的内核契约检查（`do_phone_kernel_contract`，§8.10.2，也核对配方片段的每一项都落下了；`linux-sdm845` 在 kario-bsp 里另有 `do_phone_kconfig`）；镜像检查 `modules-signed`；开机后的 `module-check.sh` 和 Shell 的内核探测（§7.5） |
| Linux 的标准接口 | 显示 DRM/KMS，按键 evdev，声音 ALSA 和 UCM，传感器 IIO，相机 V4L2 和媒体控制器，电源类、LED 类、背光类，RTC，看门狗，GNSS 的 `/dev/gnssN`，Wi-Fi（nl80211，iwd 用）、蓝牙（HCI，BlueZ 用），USB gadget（configfs）和 Type-C 类，协处理器（remoteproc 和固件加载） | 自测和兼容测试（`phone-shell --cts`）在这块板上跑 |
| 板子的值 | 机型的变量和板子文件一致：`PHONE_AUDIO_*` 就是 `[audio]`，按 `PHONE_IMS` 装 IMS，触摸屏的驱动编进内核；分区表和刷机脚本 | `tools/sku.py check` |
| 基带后端 | telephonyd 的 `Modem` 后端要的东西 | 基带的契约另写（§8.8，安卓 HAL 的路见 [11](11-platform-architecture.md) §16），这里不重复 |
| 运营商配置 | 按 SIM 卡激活基带里的运营商配置（高通：`pdc-select`） | 同上 |
| 通话的声音通路 | 板子 `[audio]` 的通话设置（UCM 的通话 verb 和设备）；有通话时把基带的语音接到声卡的守护进程（高通：`q6voiced`） | 通话的触发同上；UCM 的值由 `tools/sku.py check` 查 |
| A/B 槽的切换 | 引导程序管槽的板子（`[partitions]` 的 `slots = "abl"`）：一个读写槽的程序（`slots`、`set-active`、`get-state`、`mark-good`、`mark-unbootable`；高通是 `phone-abslot`），RAUC 的引导程序后端 `/usr/lib/phone/rauc-abl`（`get-primary`、`set-primary`、`get-state`、`set-state`、`get-current`），initramfs 把这次启动的槽写进 `/var/lib/slots/boot`。`slots = "state"` 的板子不用 BSP 管；`slots = "bootctl"`（U-Boot 的 `bootloader_control`）的也不用：读写槽的 `phone-bootctl` 和后端 `rauc-bootctl` 是 meta-phone 的（[43](43-phone-partitions.md) §5） | kario-bsp 的 `tests/abslot-test.py`、`tests/rauc-abl-test.py`；本仓库的 `tools/slots_test.py`（initramfs 读的 `slot-abl`）；`tools/sku.py check`：`slots = "abl"` 的板子，它的机型所在的层里要有配方 `RPROVIDES` `phone-abslot`；系统更新的测试 |
| 许可 | 闭源配方写厂商的许可证名和文本、`LICENSE_FLAGS = "vendor-<厂商>"`；没有 GPLv3（§8.7.5） | `scripts/yocto-check.py --layer <层>` 对 BSP 层跑（kario-bsp 的 `make test`）；`INCOMPATIBLE_LICENSE` |
| 闭源的进程 | 自己的 uid、沙箱、只给要的设备（§8.4） | 交付审查（内部文档 60） |

- **符合契约，看的是自测和兼容测试**：同一份 `selftest.script` 和 CTS 用例在每块板上跑，加上上表构建时的检查；CTS 报告的 `sandbox` 字段写出内核少了什么（§7.5）。
- `phone-initramfs.bb` 在 `PHONE_SLOT_KEEPER = "abl"` 时要的是不指名厂商的 `phone-abslot`，高通的 `phone-qcom-abslot` 包 `RPROVIDES` 它（2026-11-27 做了；`tools/sku_test.py` 核对 initramfs 不指名厂商、6T 的层提供它）。

#### 8.7.4 多个仓库和可复现

- **现在**：kas 管所有上游的层，每个都写全 40 位的提交（`phone-qemuarm64.yml`：bitbake、openembedded-core、meta-rauc、meta-openembedded、meta-yocto；`phone-fajita.yml`：meta-qcom、meta-lts-mixins、kario-bsp），新的构建目录拿到的是同一套。kario 自己在 kas 里只是一个本地路径（`repos.kario` 没有 `url`）；产品的构建（内部仓库）也从旁边检出的 kario 取（`KARIO=...`，kas-container 里是 `/kario`）。一个镜像由哪几个提交拼成，镜像里的 `share/phone/source.txt` 记着：kario 的提交、有没有改动，2026-12-25 起还有构建用的每个别的仓库的提交（下一条）；内部仓库的三个发布目标（`make release`、`qcm6490-release`、`biz-release`）2026-12-23 起照下面第 3 条记下每个仓库的提交（内部文档 60）。
- **镜像里的 `source.txt`**（2026-12-25；单元测试 ✓，镜像**未构建**，流水线下一轮编）：`tools/sku.py gen` 写进 `phone-sku`，装成 `share/phone/source.txt`。第一行和它下面的改动照旧是 kario 的：提交和 `no changes`，或者 `with changes:` 加上缩进两格的 `git status --short`（最多 50 行，`tools/phone-chroot/tree-note.sh` 给出）；只读第一行的（`head -n 1`、`image-date.txt` 的日期、`kit.txt` 的提示）都不变。后面构建的 kas 文件里每个别的仓库一行，按 kas 第一次读到它的顺序（被引入的文件在引入它的文件前面）：kas 按提交取的写 `<名字>: <40 位提交>, pinned (<URL>)`（URL 里的用户名和密码去掉）；只写了分支或标签的写 `<名字>: no commit pinned (<URL>, branch <分支>)`（`gen` 时还不知道 kas 会取哪个提交）；从检出取的（kas 里没有 `url`：`local-bsp.yml` 的 kario-bsp、私有 BSP 层、鸿雁和飞钱的仓库）写 `<名字>: ` 加上 `tree-note.sh -C <检出>`，和 kario 那一行一样：它的提交，有没提交的改动时缩进列在下面；检出不在挂载说的地方时写 `not a git tree (<目录>)`。哪些仓库：`make sku-gen` 把这次构建交给 kas 的那串文件（`KASCONF`：板子的 kas 文件、SKU 的、`sku.yml`、`KASEXTRA`，内部仓库给的 `KASFILE` 也在里面）和 kas-container 的挂载（`KASMOUNTS`）交给 `gen`（`--kas`、`--mounts`）；`gen` 照 kas 的规矩读这些文件和它们引入的文件（`repo: kario` 是本仓库，路径相对 kas 文件所在仓库的根），合并仓库表（后面文件的键盖前面的，`null` 去掉），检出的路径按挂载换成构建机上的目录（kas-container 自己把第一个文件的仓库挂在 `/repo`，工作目录挂在 `/work`），相对路径在工作目录下。kario 只有第一行。`gen` 时还不在的文件（`SRC=git` 的 `src.yml` 在 `gen` 之后才写）和 kas 要先取来的仓库里引入的文件不读，这两种现在都不写仓库；仓库写在一行上的（`{...}`）拒绝，不会被当成没写。QCM6490 参考机的镜像（`make yocto-build SKU=ref-t9-qcm6490-4g`，全键盘、翻盖的一样）在 kario 那一行后面有 9 行，都是 pinned：bitbake、openembedded-core、meta-rauc、meta-openembedded、meta-yocto（`phone-qemuarm64.yml` 的提交）、meta-qcom、meta-lts-mixins、kario-bsp（`phone-qcm6490.yml` 的）、meta-webkit（`webview.yml` 的）；内部仓库的 `qcm6490-release` 再多私有 BSP 仓库一行（带上应用的叠加文件时还有鸿雁、飞钱），写它们检出的提交。一加 6T 的是 meta-qcom、meta-lts-mixins、kario-bsp 换成 `phone-fajita.yml` 的（提交相同）。内部商务键盘机的 `make biz-gen`（2026-12-25 起）把它的 `kas/biz-dev.yml` 作为 `KASFILE=` 交给 kario 的 `yocto-src`，`SKUYML=` 为空，`KASEXTRA=` 是它的叠加文件（绝对路径），`KASRUNTIME=` 是它的挂载；它的镜像在 kario 那一行后面有 12 行：pinned 的 bitbake、openembedded-core、meta-rauc、meta-openembedded、meta-yocto、meta-qcom、meta-lts-mixins、meta-webkit，从检出取的 kario-bsp（挂在 `/kario-bsp`：kario 取来的钉住的提交，或者 `KARIO_BSP`）、私有 BSP 仓库、鸿雁和飞钱。以前列的是 kario 给这个 SKU 的链（`phone-qemuarm64.yml` 和 `webview.yml` 的 6 个）。内部仓库 `release_test.py` 的 `BizGen` 测它；镜像**还没构建**。测试：`tools/sku_test.py` 的 `SourceNoteTest`（两个别的仓库、一个有改动的检出、没有别的仓库的构建、QCM6490 的链）和 `test_the_builds_kas_chain`，`tools/phone_chroot_test.py` 的 `test_kit_txt_names_every_repository` 和 `TreeNoteTest`，新的测试在以前的代码上不过。
- **计划**：
  1. 发布的构建按 URL 加 40 位的提交（发布标签的那个）取 kario，不用本地路径；平时开发照旧用本地路径。前提是生成的 SKU 文件不再写进 kario 的工作树：kario 的 `gen` 2026-12-23 起写进构建目录（§8.7.1），内部仓库读旧位置的地方还要跟着改。BSP 层同样写全提交（§8.2）。
  2. kas 的锁文件：现在用的 kas 是 5.5，按它的源码（没有运行）：`kas lock <文件>` 在第一个配置文件旁边写 `<名字>.lock.yml`，以后 kas 自动用它，`kas lock --update` 更新；`kas dump --lock` 是同一件事的旧入口。它只锁 kas 自己检出、只写了分支或标签的仓库，本地路径的仓库（kario）从不锁。我们的上游层都已经写了提交，锁文件现在一个也不多锁：**不用锁文件**，提交照旧直接写在 kas 文件里（只有一处，改它就是 PR 里看得见的一行）。
  3. **发布记下每个仓库的提交**：`kas dump --resolve-refs --resolve-local` 把展开后的整份配置写出来，每个仓库带 URL 和提交，本地路径的仓库也写上它检出的那个提交（有没提交的改动时警告）；这份文件存进发布目录，交给 kas 就能再构建一次：先用同一个 SKU 跑 `gen`，SKU 的 `sku.conf` 和 `phone-sku` 的文件在构建目录里，不在这份配置里（§8.7.1）。内部仓库的三个发布目标做了（2026-12-23）。镜像里的 `source.txt` 也写上构建用的每个仓库的提交：2026-12-25 做了（上面「镜像里的 `source.txt`」那一条）。
  4. **SBOM**：oe-core 默认写的 SPDX（`create-spdx`）收进发布、随产品镜像给出（§8.5）。BSP 层的闭源配方在里面是带厂商许可证名的包；随镜像给出的那份不写制品库的地址。内部仓库的三个发布目标做了（2026-12-23）。
- **结论：不用 Google 的 `repo`**。它按一份 XML 清单把很多 git 仓库检出到固定的版本（`repo sync`，`repo manifest -r` 记下快照），是为 AOSP 的几百个仓库和 Gerrit 设计的。我们要的 kas 都做了：按提交检出层、生成 bitbake 的配置、在容器里构建、跨仓库引用配置、展开并记下每个提交。`repo` 只会多一份清单，把 kas 的仓库表再抄一遍（两份还得保持一致），也不会配置 bitbake；它多给的只是把几个仓库并排检出来改，我们只有两到五个仓库，`git clone` 加 kas 的 `checkout`、`for-all-repos` 就够了。

#### 8.7.5 GPLv3：为什么不能「闭源管理」

- **发出去就要给源码**：产品镜像里有 GPLv3 的程序，就要随它给出「对应源码」（GPLv3 §6：源码，加上构建和安装它的脚本），厂商对它的修改也在内；GPLv3 的代码和闭源的代码链接成一个程序，整个程序都要按 GPLv3 给。所以 GPLv3 的部件不能当闭源的东西管，只能当开源的发、跟踪它的源码。
- **用户产品还要给「安装信息」**：手机是 GPLv3 说的「用户产品」，发的人还要给出在这台设备上装上、运行改过的版本所要的方法、钥匙和步骤（Installation Information，§6），除非谁都装不了（包括我们自己，比如写死在 ROM 里）。我们的根文件系统经 dm-verity 和签名核对，引导链是锁着的（[25](25-system-update.md)）：改过的 GPLv3 程序要能运行，要么交出签名的钥匙（整条信任链就没了，支付、端到端消息、设备认证都靠它），要么给一条用户能自己打开的路（下表第三种）。LGPLv3 的库也一样：它要求用户能换上改过的库，在用户产品上同样要安装信息。
- **没有问题的**：
  - 构建机上的 GPLv3 工具（GCC、binutils、make、bash、bison……）：只在构建时跑，不进镜像，不给镜像带来义务。
  - GCC 的运行时库（libgcc、libstdc++）：GPLv3 加上 GCC 运行时库例外，用 GCC 编出来的程序可以按任何许可证链接它们，镜像里有它们（`phone-qemuarm64.yml` 的说明）。
  - GPLv2 的部件（内核、81voltd）：要给源码，没有安装信息这一条（[39](39-oneplus-6t.md) §10）。
- **看起来躲不开一个 GPLv3 部件时**，有三种做法：

| 做法 | 例子 | 代价 |
|------|------|------|
| 自己写一个宽松许可证的代替品 | qbootctl → `phone-abslot`，bootmac → `phone-btaddr`，callaudiod → phone-audiod 的 UCM 通话路由，msm-modem 的 UIM 选择 → `uim-select`：照它们要做的事重写，没有用它们的代码（[39](39-oneplus-6t.md) §10） | 我们自己写、测、维护，上游修了什么要自己跟；部件大时（hexagonrpcd）工作量大，写好之前就没有这项功能（6T 没有传感器） |
| 用它还是 GPLv2 时的老版本 | GNU 工具改 GPLv3 以前的版本（Yocto 原来的 meta-gplv2 层放的就是这些，现在还有没有人维护**未验证**） | 没有安全修复，和新的依赖对不上，等于我们维护一个分叉；只适合很小、很稳定的东西 |
| 不改它，作为单独的程序发，给源码和一条用户能打开的路 | 单独的进程，不和闭源的代码链接（放在同一个镜像里不算链接）；随镜像给源码；安装信息：比如解锁引导程序后装自己的版本（设备认证随之报 `unlocked`，要求验证启动的服务可以拒绝），或者把它放在 dm-verity 管不到、机主能换掉的地方 | 产品的 kas 文件要给它开 `INCOMPATIBLE_LICENSE` 的例外；每个版本都要给源码、过法务；放在验证之外的那一份，拿到 root 的攻击者也能换掉，要靠沙箱兜住；解锁后失去设备认证算不算给了安装信息，要法务看（**未验证**） |

  默认是第一种；做不到就不要这项功能（像 6T 的传感器）；第三种要负责人和法务一起批。厂商交来的东西里有 GPLv3 的，交付审查时退回（内部文档 60）。

#### 8.7.6 最后有哪些仓库

| 仓库 | 公开吗 | 放什么 |
|------|-------|-------|
| kario | 公开 | 平台（Shell、服务、phone-paint、jsrt、SDK、应用、telephonyd、兼容测试）；公共的 Yocto 层 `meta-phone`：镜像、initramfs、系统更新、`phone-kernel.inc` 和公共的内核配置片段、Android 启动镜像的类（`phone-bootimg`、`phone-abboot`、`phone-sparse`）和 `mkbootimg-native`、`phone-bringup`、公开开发板的机型 `kario-qcom`；开源镜像的 kas 文件；SKU 框架和已经公开的板子、SKU（6T 的板子文件也留下：它是硬件事实）；`tools/phone-chroot` |
| kario-bsp（[kario-os/kario-bsp](https://github.com/kario-os/kario-bsp)） | 公开 | 只有配方（§8.2、§8.7.2）：**一个**通用的仓库，每家厂商或每颗 SoC 一个层。`meta-kario-qcom` 是任何高通板子都用的胶水，`meta-kario-sdm845` 是 6T（下表），`meta-kario-qcm6490` 是任何 QCM6490 板子都用的 Kario 的 ABL（43 §8.8）；它也是厂商 BSP 层的样板 |
| 厂商的私有 BSP 仓库 | 私有 | 一家厂商一个仓库，每个产品一个层（机型、产品的设备树、按合同拿的固件的配方），叠在 kario-bsp 里那家的层上面；厂商内核（比如展锐）的层也在那里（内部文档 60） |
| 内部仓库 | 私有 | 云端服务、产品的 kas 文件（选 BSP 层）、发布、密钥的工具、还没宣布的产品的 `sku/`（内部文档 60） |
| 厂商的驱动源码 | 私有 | 厂商给了源码的部件（比如相机、传感器的模块和用户态程序），每个一个仓库，BSP 层的配方按提交取（内部文档 60） |

6T 的高通部分从 `yocto/meta-phone/` 搬进 kario-bsp 的两个层（2026-11-27，构建和测试过；搬家后构建的镜像 11-28 起上了真机，见 §8.7 开头），在层里的路径不变。任何高通板子都用的进 `meta-kario-qcom`（集合 `kario-qcom`，内部的商务键盘机也装 `phone-qcom-uim`、81voltd、`phone-qcom-pdc`），只有 6T（SDM845）用的进 `meta-kario-sdm845`（集合 `kario-sdm845`，依赖 `kario-qcom`）；两个层的 `BBFILE_PRIORITY` 都是 15，比 meta-phone 的 10 高，所以 `base-files` 的 6T 部分在 meta-phone 的那份之后跑：

| 搬走的（相对于 `yocto/meta-phone/`） | 进哪个层 | 是什么 |
|-------|-------|-------|
| `conf/machine/oneplus-fajita.conf` | `meta-kario-sdm845` | 6T 的机型 |
| `recipes-kernel/linux/linux-sdm845_7.1.bb` | `meta-kario-sdm845` | 6T 的内核；它 `require` 的 `phone-kernel.inc` 留在 meta-phone（经 `BBPATH` 找到） |
| `recipes-kernel/linux/files/phone-fajita.cfg` | `meta-kario-sdm845` | 6T 内核的配置片段 |
| `recipes-bsp/firmware-oneplus-sdm845/` | `meta-kario-sdm845` | 6T 的固件（第三类，§8.1） |
| `recipes-bsp/alsa-ucm-conf-sdm845/`（连同 `files/fajita-voicecall-speaker.conf`） | `meta-kario-sdm845` | 一加 6、6T 的 UCM 配置 |
| `recipes-bsp/phone-qcom/`（`abslot.c`、`btaddr.c`、`uim-select`、`pdc-select`、`pdc-carriers`、`ims-status`、`rauc-abl`、四个 `phone-qcom-*.service`、`phone-audiod-ucm.conf.in` 和别的 `files/`） | `meta-kario-qcom` | Kario 给高通手机写的胶水 |
| `recipes-bsp/81voltd/`（连同 `files/81voltd.service`） | `meta-kario-qcom` | 高通基带的 IMS 数据服务 |
| `recipes-bsp/q6voiced/` | `meta-kario-qcom` | 高通的通话声音通路 |
| `recipes-core/base-files/base-files_%.bbappend` 里 `:oneplus-fajita` 的部分 | `meta-kario-sdm845` | 6T 的 `/init` 和根的 fstab 行；删 `/dev/root` 那行的 `do_install:append` 留下 |

- 跟着走的测试，进 kario-bsp 的 `tests/`：`yocto/abslot-test.py`、`yocto/btaddr-test.py`、`yocto/pdc-select-test.py`、`yocto/ims-status-test.py`，`tools/slots_test.py` 里测 `rauc-abl` 的部分（`tests/rauc-abl-test.py`）；之后 kario-bsp 自己又加了 `uim-select`、`sim-phonebook`、`q6voice`、`ucm-speaker`、`nfc`、`camera`、`gnss`、`gnss-stack`、`lockup`、`ath10k-vht`、`dload`、`wifi-diag`、`smp2p`、`usb-console`、`oom`、`uicc` 的测试。kario-bsp 的 `make test` 还跑 `scripts/layer_check.py`（没有二进制、凭据、保密的材料）、对每个层跑本仓库的 `yocto-check.py --layer` 和 `sku.py check`；它的 README 写了什么能进、什么绝不能进。
- 留在 kario 的：`phone-kernel.inc` 和公共的 `phone-*.cfg`，`phone-qcom.cfg`、`phone-usb-console.cfg` 也留下（`kario-qcom` 用前一个；`phone-kernel.inc` 把它自己的 `files/` 加进 `FILESEXTRAPATHS`，所以 6T 的内核在别的层里照样取得到这两个：`bitbake -e linux-sdm845` 看过）；`yocto/kas/phone-fajita.yml`、`phone-fajita-ab.yml`（多一个 `kario-bsp` 仓库，按标签和全提交固定：`repos.kario-bsp` 的 `tag: pin-<前 7 位>` 和 `commit:` 两行，`-ab` 经 include 拿到；同时改两个仓库用 `yocto/kas/local-bsp.yml`，[38](38-contributing.md) §11）；`yocto/fajita-flash.sh`；`sku/boards/oneplus-*.toml`。
- 跟着改了路径的：`tools/sku.py`、`tools/sku_test.py`、`scripts/yocto-check.py`、`scripts/ci-plan.py`、`phone-initramfs.bb`（§8.7.3），读这些文件的测试（`yocto/charger-generator-test.py`、`boot-console-test.py`、`svcusers-test.py` 经 `KARIO_BSP_LAYERS` 读），文档 [39](39-oneplus-6t.md)、[43](43-phone-partitions.md)、[41](41-design-gaps.md)、[38](38-contributing.md)（[20](20-audio.md) 只写文件名，不用改）。
- kario-bsp 每发布一次是一个新的根提交（`scripts/publish.sh`），旧的提交 main 上就没有了，只留在标签上。所以**每次发布马上给自己的新提交打标签** `pin-<提交的前 7 位>`、推到 GitHub（不只是给换下来的那个打），标签以后不动、不删。`phone-fajita.yml` 按这个标签和全提交固定 kario-bsp（2026-12-08 起；kas 4.1 起的 `tag:` 加 `commit:`，kas 文件头 `version: 15`，本仓库用的 kas-container 和它的镜像是 kas 5.5）：kas 检出标签，标签不在那个提交上就拒绝；`make bsp-fetch`（`scripts/kario-bsp.py fetch`）也按标签取，GitHub 上没有这个标签、或者它在别的提交上，都拒绝。`yocto/kas/local-bsp.yml` 用 `tag: null` 去掉标签（kas 4.6 起，文件头 `version: 18`）。
- 改固定的提交（re-pin）：`python3 scripts/kario-bsp.py repin <提交> [<kas 文件>...]`（不给文件时是每个钉了 kario-bsp 的 kas 文件：`phone-fajita.yml` 和 `phone-qcm6490.yml`，两个钉同一个提交，[38](38-contributing.md) §11；内部仓库的 `kas/biz.yml` 不自己钉，用 kario 的 `phone-qcm6490.yml` 的）。它先查每个 kas 文件里的 URL 上有标签 `pin-<前 7 位>`、标在这个提交上，有一个没有就什么也不写；有就把 `branch:` 或旧的 `tag:` 换成新的标签，`commit:` 换成新的提交。
- 2026-12-08 以前发布的 kario 提交写的是 `branch: main` 加提交：kas 要求 main 含有那个提交，现在取不到。`scripts/kario-bsp.py fetch` 遇到这样的固定、main 上又没有那个提交时，改取那个提交的标签 `pin-<前 7 位>`（标签在别的提交上照样拒绝），所以还写着 `branch:` 的树带上这个脚本也取得到；那些旧提交自己带的是旧脚本，没有这一步。构建这样的旧提交（比如镜像 017b 的树，**未验证**）：把 kario-bsp 按标签检出在旁边，`git clone -b pin-<前 7 位> https://github.com/kario-os/kario-bsp ../kario-bsp`，再给 `KARIO_BSP=../kario-bsp KASEXTRA=yocto/kas/local-bsp.yml`（[38](38-contributing.md) §11）。
- 第一个版本以后改成在 main 上照常加提交。
- **钥匙**：产品的模块签名钥匙每条发布线一把，在 HSM 里（`CONFIG_MODULE_SIG_KEY` 写 `pkcs11:` 地址，§8.7.2）；开发用的照旧是每个构建目录自己的（`yocto/ota-keys.sh`）。

#### 8.7.7 什么时候做

迁移要在一个独占的窗口里一次做完：搬文件会让同时在改 `yocto/` 的改动都合不上。迁移要的接口改动（`sku.py` 的第二个路径、契约的包名、`yocto-check.py` 接受层的路径）提前作为普通的改动合进去，窗口里只搬文件、固定提交、跑完整的验证（实际上 2026-11-27 的窗口里除了第二个路径都是和搬家一起做的）。时间：**在第一个厂商 BSP 到手以前**（这套机制先在公开的代码上走通，厂商的东西从一开始就不进 meta-phone），**在手上这一批改动合完、发布以后**。步骤、每一步之后核对什么、要多久、怎么回退，在内部文档 60。

### 8.8 基带：可移植的核心、Modem 后端和 SoC 胶水

> 状态：契约写进代码的部分 ✓：telephonyd 的后端表（`telephonyd/src/backend.cpp`）、状态的契约（`contract_problems`，telephonyd 在标准错误上报出后端违反的每一条）、`tools/sku.py` 的 `MODEMS` 和 `IMS` 表；单元测试、`make mm-selftest`、`make radio-selftest`、`tools/sku_test.py` 查。上过真机的实现只有高通一套（ModemManager 后端加 `phone-qcom` 等胶水）：6T 上注册上 LTE、通话（报告 008、009）、移动数据和 IMS 注册（报告 009）通了，别的项照 [47](47-6t-checklist-part1.md) §14.6 的清单试。安卓无线接口 HAL 的后端 `android-radio` 做了第一步（2026-12-15，§8.9.1：射频、注册、信号、运营商、拨接挂，宿主机上对着假的 relay 测；2026-12-17 起模拟器上经 HAL 宿主的 relay 对着假的无线电 HAL 测，**未上真机**）；联发科别的路见 §8.9，**未实现**。

换一种基带（比如把骁龙换成联发科的一体 SoC）只换两样：telephonyd 里的一个 **Modem 后端**和板子的 **SoC 胶水**；**可移植的核心**不动，Shell、应用、phone-smsd 看到的 telephonyd 协议也不变（[04](04-ui-language-telephonyd.md)）。三层：

| 层 | 是什么 | 现在（高通） | 换基带时 |
|----|-------|------------|---------|
| 可移植的核心 | telephonyd 的 `Service`（RPC、通话记录、给 phone-smsd 的待确认队列、接入点数据库和接入点计划、三个开关和漫游规则 `roaming_allowed`、紧急号码表、第二路的规则 `second_call`）；Shell（来电界面、状态栏、SIM 卡 PIN 界面、飞行模式、防火墙挡 `data_ifaces`、按 `data_ip` 写 networkd 的配置、彩信承载的策略路由、流量统计）；phone-smsd；phone-audiod 的 UCM 通话路由（跟着 telephonyd 的通话，板子的 `[audio]`） | 一套代码 | 不变 |
| Modem 后端 | `Modem` 接口（`telephonyd/src/modem.hpp`）的一个实现，跑在 telephonyd 进程里、它的事件循环上，只讲公开的协议；按名字登记在 `backend.cpp` | `MmModem`（ModemManager 的 D-Bus，`mm.cpp`、`mm_state.cpp`）；`SimModem`（模拟的，开发机和 QEMU）；`RadioModem`（安卓的无线接口 HAL，经 HAL 宿主的 radio relay，`radio.cpp`，第一步，§8.9.1） | 能用 ModemManager 的就还是 `MmModem`，有厂商 RIL 的用 `RadioModem`，否则加一个后端（§8.9） |
| SoC 胶水 | 基带起来之前和在它旁边要跑的、每种 SoC 不一样的程序和配置，各是单独的进程或配置文件，由 Yocto 机器和板子文件选 | `phone-qcom`（`uim-select`、`pdc-select`）、81voltd、q6voiced、rmtfs、tqftpserv、qrtr、`alsa-ucm-conf-sdm845`（[39](39-oneplus-6t.md) §10、§11.1） | 换成那种 SoC 的（§8.9） |

**后端要提供的**（`Modem` 接口每个方法上面的注释是准的，这里是要点）：

| 部分 | 后端要做的 | 谁靠它 |
|------|-----------|-------|
| 名字 | `backend.cpp` 里一条：名字就是板子 `modem` 的值，也是它报的 `Status.backend`；`tools/sku.py` 的 `MODEMS` 列同样的名字（`sku_test.py` 核对两边一样） | 板子选后端；Shell 只认 `sim`（自测的模拟网卡） |
| 状态 | `Status` 的每个字段，变了就发 `status` 事件；遵守 `contract_problems`：`backend` 写了名字；数据链路（`data_ip`）恰好在 `data_state` 为 `connected` 时有，射频或开关关着时 `data_state` 为 `off`（还没有基带时也是 `off`）；数据链路和彩信承载的网卡都在 `data_ifaces` 里，名字是 Shell 能写进 networkd 配置的（1–15 个字母、数字、`_.-`，不以点开头，`valid_iface`）；静态地址带地址和前缀；只在注册上时报漫游，`data_state` 为 `roaming` 只在漫游开关不让连时；信号 0–4 格、没注册时为 0；SIM 卡要 PIN 或 PUK 时才报剩余次数。地址可以晚于「已连接」到（ModemManager 就这样），Shell 等它到了再配 | Shell 的状态栏、防火墙、networkd、流量统计 |
| 通话 | 拨、接、挂、保持（恢复保持的一路时两路切换）、按键音；状态 dialing → alerting / incoming → active / held → ended 和结束原因；第二路照 `second_call`；紧急号码在射频关着、没卡、卡锁着时照拨，射频关着先上电；静音只记状态（麦克风属于声音通路）；网络的呼叫等待业务问和设（`call_waiting`、`set_call_waiting`，只在网上，答的是网络那里的状态） | 来电界面、通话记录、phone-audiod 跟着通话切 UCM、胶水的声音通路 |
| 短信、小区广播 | 要送达回执，一条的后续事件用同一个 id；收到的留在基带的存储里，`ack_sms` / `ack_cb` 后才删；id 由内容算、重启后不变 | phone-smsd 一条不丢 |
| USSD、SIM 卡 | 同一时间一个 USSD 会话；PIN、PUK、PIN 锁的结果发 `unlock`、`pin` 事件；读 SIM 卡电话簿 | Shell 的 PIN 界面、通讯录导入 |
| 射频和数据 | `set_radio`（关就是飞行模式，紧急呼叫中拒关）、`set_data`、`set_data_roaming`；`set_apn` 给的计划：数据只连上网接入点，附着接入点交给基带；IMS 和紧急的承载（胶水开的）不算数据、不断开、网卡不进 `data_ifaces` | Shell 的开关、防火墙；胶水的 IMS |
| 彩信承载 | 计划里有单独的彩信接入点时另连一条承载，有了地址再回；要静态的 IPv4（Shell 按源地址做策略路由）；和上网同一接入点时回「走数据连接」 | phone-smsd 的彩信 |
| 不阻塞 | 对基带的请求都异步、跑在 telephonyd 的 `Loop` 上；和基带的连接断了，`Backend::failed` 让 telephonyd 退出、systemd 重启它（`android-radio` 不退出：relay 不在就是没有基带，一秒后再连，越来越久，至多一分钟一次） | 整个 telephonyd |
| 不加载闭源库 | 后端只讲公开的协议（D-Bus、AT、MBIM、QMI、binder）；厂商的库只在单独的进程里（§8.4） | §8.1 |

**SoC 胶水要提供的**：

| 胶水 | 做什么 | 高通（现在） | 怎么选 |
|------|-------|------------|-------|
| 基带的引导和文件 | 让基带起来，给它的文件系统和固件 | remoteproc、`rmtfs`、`tqftpserv`、`qrtr`、`pd-mapper`，固件包 `firmware-oneplus-sdm845`（2026-12-19 起只在开发镜像里；默认的镜像开机时链手机自己分区里的，[39](39-oneplus-6t.md) §10.1） | Yocto 机器（`oneplus-fajita.conf` 的 `MACHINE_ESSENTIAL_EXTRA_RDEPENDS`；默认的镜像在 `phone-fajita.yml` 里 `:remove` 掉固件包） |
| SIM 卡槽 | 打开 SIM 卡的会话、选卡槽，后端才看得见卡 | `phone-qcom-uim`：`uim-select` 经 QMI UIM 给第一个有 USIM 应用的卡槽开会话（两张卡时先卡槽 1），排在 ModemManager 前；`phone-qcom-uim-watch`（`uim-select --watch`，2026-11-29）在手机开着时插卡、拔卡、换卡、基带重启后重开会话，**未上真机** | 机器 |
| SIM 卡的逻辑通道 | SIM 卡当安全芯片：开、关逻辑通道，在上面发 APDU（[30](30-nfc.md) §6.2.1：拥有 `/run/phone/uicc.sock`，一行一个请求） | `phone-qcom-uicc`（2026-12-09）：经 qmi-proxy 用 QMI UIM 的 Open Logical Channel、Send APDU、Logical Channel，systemd 的套接字单元第一次连接时起它，**未上真机**；没有它的板子没有 `SIM1` | 机器 |
| 运营商配置 | 按 SIM 卡的运营商激活基带里这家的配置（IMS、VoLTE 的参数在里面） | `phone-qcom-pdc`：`pdc-select` 经 QMI PDC 激活 MCFG，排在 ModemManager 前（激活会让基带重启），表在 `pdc-carriers` | 机器按 `PHONE_IMS` 和 IMS 一起装 |
| IMS | 基带要 IMS（和紧急）承载时开；IMS 注册状态 | 81voltd：在 QRTR 上答 QMI 的 IMS 数据服务，经 ModemManager 的 `CreateBearer` 开承载，后端按 `mm::bearer_role` 认出它不碰；注册状态由 `phone-qcom-ims` 的 `ims-status` 经 QMI 的 IMSA 问，telephonyd 跑它；2026-11-28 起钉的 kario-bsp（`f228abe` 起）里的版本先经 qmi-proxy 绑定订阅再问（之前的版本不绑定，报告 008 里 6T 上问不到）；报告 009 里 6T 上问到了 `registered`（[47](47-6t-checklist-part1.md) §14.21） | 板子的 `ims`；`tools/sku.py` 的 `IMS` 表写每个胶水经哪个后端开承载（81voltd 要 `modemmanager`） |
| 通话的声音 | 通话时接通基带到声卡的通路；听筒、免提、静音 | q6voiced 在通话时打开 q6voice PCM（DSP 的语音通路），**跟着 ModemManager 的通话**；phone-audiod 按 UCM 切听筒、免提和麦克风，跟着 telephonyd | 机器的 `Q6VOICED_PCM`，板子的 `[audio]`（`PHONE_AUDIO_*`） |
| 数据网卡 | 承载用的网卡 | 后端报：ModemManager 的 net 端口（IPA 的 `rmnet_ipa0`）和多路复用出来的承载网卡（`qmapmux0.N`）；名字合 `valid_iface`，Shell 不写死任何网卡名 | 后端 |
| 基带的定位 | 基带的 GPS 和辅助数据；把网络定位的位置交给引擎 | ModemManager 的 Location；预测星历只给高通的 XTRA 格式，按 `SupportedAssistanceData` 有才给。骁龙 845 的基带开机时 GNSS 引擎锁着：meta-phone 的 ModemManager 补丁和 `phone-qcom-gnss`（`gnss-setup`）解锁；`phone-qcom-gnss` 还给 `/usr/lib/phone/gnss-inject-position <纬度> <经度> <精度米>`，有这个程序 Shell 就用（`shell/location_net.go`）。`phone-qcom-gnss` 在钉的 kario-bsp 里，6T 的机器装它，**未上真机**（[47](47-6t-checklist-part1.md) §14.30） | 板子的 `gnss = "modemmanager"`；Yocto 机器装 `phone-qcom-gnss` |

胶水的规矩：不和后端抢——不连数据承载、不断开别人的承载，开的承载要让后端认得出是 IMS 或紧急的（ModemManager 上：APN 是计划里的 IMS、紧急接入点或通用的 `ims`、`sos`，或者 `apn-type` 标了）；后端起来前要做完的（卡槽、运营商配置）在 systemd 里排在后端的守护进程前面，失败时只少它那一项；跟着通话的胶水最好跟 telephonyd 的事件（`subscribe` 的 `call`），这样和后端无关，phone-audiod 就是这样；进单独的进程和沙箱（§8.4）。

**板子和 SKU 怎么选**：板子文件（`sku/boards/*.toml`）是唯一的来源。`modem` 选后端（`MODEMS` 之一，不写是 `sim`；别的值 `tools/sku.py check` 报错），经 `sku.json` 交给 telephonyd（`--sku`），`[modem_modes]` 是基带可用的制式，也经 `sku.json` 交给它（§2）；`ims` 选 IMS 的胶水（`IMS` 表，要它要的后端），写成 kas 覆盖里的 `PHONE_IMS`；`[audio]` 是声卡和通话的 UCM 设置；`gnss` 选定位接收机。别的胶水跟着 Yocto 机器走：一种 SoC 一台机器（6T 的在 kario-bsp 的层里，以后的产品在私有的 BSP 层里，§8.2），机器装这种 SoC 的胶水包；同一个 telephonyd 程序里编进所有后端，运行时按 `sku.json` 选。

**`kario-qcom` 机器不装 ModemManager**（2026-12-01 定的，不改代码）。它的两块板 `sm4250-oneplus-billie2`、`sm6115-fxtec-pro1x` 都写着 `modem`、`gnss = "modemmanager"`，镜像里却没有 ModemManager 和 libqmi，这是有意的：

- 装了也用不上：这个镜像里基带起不来。基带的签名固件要从设备厂拿，**未实现**（§5）；基带的文件服务 `rmtfs`、`tqftpserv` 和 `qrtr` 在 meta-qcom 里，kario-qcom 的构建不带这一层；ModemManager 和 libqmi 要开 QRTR（6T 的 `phone-fajita.yml` 那样）才找得到骁龙的基带。
- 基带的整套跟着这种 SoC 的机器走，在 BSP 层里：开着 QRTR 的 ModemManager、libqmi、`rmtfs`、`tqftpserv`、`qrtr`、`phone-qcom` 的胶水和固件，像 6T 的 `oneplus-fajita.conf` 装的那样（上面「SoC 胶水要提供的」）。kario-qcom 是通用机型（`KARIO_GENERIC_MACHINES`，§6），只用公开的东西，和 qemuarm64 共用调优和缓存。骁龙 460、662 的产品机器做在私有的 BSP 层里（§8.2），照 `oneplus-fajita.conf` 装这一整套；这两块板的基带在主线上只能打电话、发短信（没有移动数据，§9.1），GPS 也在基带里。
- 没有 ModemManager 时：telephonyd 说一次 `ModemManager is not available (…); waiting for it`，然后等它出现在总线上，不轮询；电话的请求回 `ModemManager is not running`。Shell 的接收机打不开，「设置 › 位置」的接收机一行写着错误；只在有应用要位置时再试，5 秒起、每次翻倍、最多隔 1 分钟。
- 板子文件照旧写 `modemmanager`：它说的是板子的硬件，产品机器装上整套以后不用改。

**新后端怎么验**：

1. 单元测试（`make telephonyd`）：`test_backends` 核对后端表的名字和每个后端报的 `Status.backend`（`android-radio` 没有 relay 也造得出来，没有基带）；`test_contract` 让模拟基带走过各种状态（连着、关数据、漫游、飞行模式、SIM 卡锁着），每个状态都不违反 `contract_problems`，每条规则各有一个违反它的例子；`android-radio` 对着假的 relay 走过没有 relay、注册上、漫游、没网、飞行模式、服务死了。新后端在这里加它自己能在宿主机上造出来的状态。
2. 套接字上的用例：`mm_test.py` 像 Shell 一样经 telephonyd 的套接字调用、收事件，只有「网络」那一边（模拟的 ModemManager 和它的控制接口）是 ModemManager 特有的。新后端照它做一个自己的传输的模拟，跑同样的用例；最后一个用例 `backend_contract` 在 telephonyd 报过任何违反契约的状态时失败（`make mm-selftest` 的 64 个用例里就有它）。`android-radio` 的是 `radio_test.py`（`make radio-selftest`，21 个用例）：`fake_radio.py` 扮 relay 和它后面厂商的 radio 服务（parcel 的读写和事务号是它自己的，照冻结的 AIDL 文件写，不是 telephonyd 的），最后一个也是 `backend_contract`。经 ModemManager 的后端（比如联发科走 ModemManager）telephonyd 这边已经由 `make mm-selftest` 测了，ModemManager 插件和基带那边只能上真机。
3. `make selftest`：模拟基带上 Shell 一侧的电话、短信、接入点、漫游用例，不随后端变。
4. `tools/sku_test.py` 的 `test_modem`：`MODEMS` 和 `backend.cpp` 的名字一样（现在是 `sim`、`modemmanager`、`android-radio`），别的值报错。
5. 真机：telephonyd 的日志里每种违反只报一次（`the <后端> backend breaks the Modem contract: …`），照 [47](47-6t-checklist-part1.md) §14.6 的清单逐项试。

**高通特有的东西在哪**（2026-11-26 查过 telephonyd、Shell、`svc/`、`hal/`、`programs/`、`location/`、`tools/sku.py` 和 `yocto/`）：

| 在哪 | 高通特有的 | 归哪层 |
|------|-----------|-------|
| kario-bsp 的 `meta-kario-qcom/recipes-bsp/phone-qcom/`：`uim-select`、`pdc-select`、`pdc-carriers` | QMI UIM 的会话、QMI PDC 的 MCFG 配置 | SoC 胶水 |
| kario-bsp 的 `recipes-bsp/81voltd`、`q6voiced`、`alsa-ucm-conf-sdm845`；`oneplus-fajita.conf` 装的 `qrtr rmtfs tqftpserv libqmi` | QMI 的 IMS 数据服务、DSP 的语音 PCM、SDM845 的 UCM、基带的文件服务 | SoC 胶水 |
| `tools/sku.py` 的 `IMS`、板子 `oneplus-fajita.toml` 的 `ims` | 只有 81voltd 一种 IMS 胶水 | SKU 选胶水 |
| `telephonyd/src/mm_state.cpp` `bearer_role` | 不带 `apn-type`、带 `profile-id` 的承载当别人的（81voltd 那样开的） | Modem 后端（ModemManager） |
| `telephonyd/src/mm.cpp` | 小区广播（ModemManager 1.24 的 `CellBroadcast`）、附着接入点（`SetInitialEpsBearerSettings`）在 ModemManager 里主要是 QMI、MBIM 基带有；SIM 卡电话簿走 AT（`Modem.Command`），QRTR 上的骁龙基带没有 AT 口，会回错误 | Modem 后端 |
| `location/mm.go` | XTRA 预测星历是高通的格式，按 `SupportedAssistanceData` 有才给 | 后端的能力，按能力降级 |
| `shell/cellnet.go` 彩信承载要静态 IPv4 | QMI、MBIM 基带经 ModemManager 报的就是静态的；PPP 和 DHCP 的不配彩信承载 | 后端契约（彩信承载一行） |
| `yocto/meta-phone/recipes-phone/phone-telephonyd/files/phone-telephonyd.service` | `Wants=` / `After=ModemManager.service`：唯一的硬件后端的守护进程写在通用的单元里 | 应归胶水（下文） |
| `phone-qcom` 里的 `phone-qcom-audio` | audiod 的 UCM 设置（从 `PHONE_AUDIO_*` 来）并不是高通特有的，却放在高通的包里 | 应归核心的配方（下文） |
| `programs/audiod`、`audio/ucm` 的注释、`modem.hpp` 的 `sim_link`、`apn.hpp` 的 `ims` | 只在注释里拿 q6voiced、QMI、81voltd 作例子 | 核心，没有依赖 |

Shell、`svc/`、`hal/`（基带部分）和 telephonyd 的 `Service` 里没有写死高通的东西：网卡名、承载、接入点都来自后端。

这次改了的（不改行为）：telephonyd 选后端从 `main.cpp` 里 `#ifdef` 的一串判断改成后端表 `backend.cpp`；`contract_problems` 把 Shell 靠的东西写成代码，telephonyd 报出违反的状态；`tools/sku.py` 检查 `modem` 是 telephonyd 编进的后端（以前不查，写错了手机开机后没有电话），`IMS` 表写上每个 IMS 胶水要的后端；CI 改了后端表或 `modem.*` 时也跑 `mm-selftest`。

还没改的（要构建镜像或真机才验得了，**未实现**）：`phone-telephonyd.service` 里的 ModemManager 依赖搬进装 ModemManager 的机器给的 drop-in；`phone-qcom-audio` 搬进 phone-audiod 的配方（联发科主线的板子也用 UCM）；q6voiced 跟 ModemManager 的通话，换成跟 telephonyd 的（或者由 phone-audiod 在通话时打开语音 PCM），这样不经 ModemManager 的后端也有通话声音。

### 8.9 联发科：三条路（第二条路的 telephonyd 后端和 relay 做了第一步，**未上真机**；别的**未实现**）

> 状态：第二条路的第一步做了（§8.9.1）：telephonyd 这一头（2026-12-15，`android-radio` 后端，宿主机上对着假的 relay 测）和 HAL 宿主里的 relay（2026-12-17，模拟器上对着 C 写的假无线电 HAL 测）；容器、真的厂商 RIL 和别的两条路只是设计，**未实现**。下面联发科的细节大多来自公开的零星资料，**未验证**；没有联发科的手机和厂商资料。

联发科的手机 SoC（天玑、Helio）里基带和应用处理器经 CCCI（联发科的内核驱动，只在厂商内核里）说话：AT 和别的通道是字符设备，数据网卡是 `ccmniN`；基带的引导、NV 数据的文件服务由厂商的守护进程做（`ccci_mdinit`、`ccci_fsd` 一类，**未验证**）。主线内核只有 PCIe 模块的 `t7xx`（WWAN 子系统，ModemManager 经 MBIM 支持），不是手机 SoC 的 CCCI。和骁龙最大的不同：骁龙的 IMS 在基带固件里，联发科的 IMS 协议栈多半在应用处理器的厂商用户态（闭源的守护进程，安卓上跟 RIL 一起，**未验证**）。

| 路 | 怎么接 | 要厂商给什么 | 合不合 Kario 的规则 |
|----|-------|-------------|------------------|
| ModemManager，经 CCCI 上的 AT（或 MBIM） | 后端还是 `MmModem`，不用写；udev 把 CCCI 的 AT 口标给 ModemManager，数据走 `ccmniN`。ModemManager 现有的联发科插件是给 USB、PCIe 模块的，要给 CCCI 写插件（开源，能进上游），承载接到 `ccmni` 要联发科的私有 AT 命令（**未验证**） | 能用的厂商内核（CCCI 驱动）、AT 命令文档（数据、双卡、运营商参数、IMS 的私有命令）、基带引导和 NV 服务（闭源进程） | 最合：telephonyd、ModemManager 都开源，闭源的只有固件和引导、NV 服务（单独的进程、沙箱）。缺 VoLTE：AP 上的 IMS 栈不经 AT 就用不上，只有 4G 的运营商上打不了电话 |
| 安卓的无线接口 HAL，经 libgbinder | 后端 `android-radio`（§8.9.1）讲 `IRadio`（AIDL 的 `android.hardware.radio.*`；老的 HIDL 1.x 要另做）和联发科的扩展，经 HAL 宿主里的 radio relay（开源的 libgbinder）；厂商的 rild、`mtk-ril`、IMS 守护进程跑在一个装着厂商 `vendor` 分区的容器里（Halium 那样，有自己的 servicemanager），[11](11-platform-architecture.md) §16 计划的就是这条 | 厂商的安卓 BSP（`vendor` 分区、厂商内核）和再分发的权利；HAL 的版本；联发科扩展的接口说明（IMS、双卡、运营商配置） | 合规则：telephonyd 不链接 binder 的库，只经套接字和 relay 说话，厂商代码只在容器里；但容器和厂商进程的沙箱策略**未实现**（§8.6），老内核上沙箱少的东西见 §7.5。通话的声音要经音频 HAL（`audio.primary.*`）设，又是一个 HAL 宿主进程（§7.4）。唯一能拿到 VoLTE 的路 |
| MIPC | 联发科较新的基带给它自己的 RIL 用的私有消息协议，也经 CCCI（**未验证**） | 协议文档（多半要保密协议），或者只给库 | 有文档：可以写一个开源的后端，最轻；只给库：库要放进单独的进程，经 Kario 定义的协议说话，等于第二条路的做法 |

**胶水在联发科上是什么**（都**未验证**）：基带的引导和文件——`ccci_mdinit`、`ccci_fsd` 和 NV 的守护进程；SIM 卡槽——双卡由 RIL 每张卡一个实例（`IRadio` 的 `slot1`、`slot2`），telephonyd 的模型现在只有一张卡；运营商配置——基带的运营商参数（联发科叫 SBP）由厂商的 RIL 按 SIM 卡设；IMS——AP 上厂商的 IMS 守护进程和 RIL 的 IMS 扩展；通话的声音——音频 HAL 经 CCCI 的语音通道设；数据网卡——`ccmniN`，RIL 建立数据连接时回网卡名和地址（正好是 `DataLink`）。

**选哪条**：要 VoLTE（中国、美国的很多运营商没有 2G、3G 了）就只有第二条：工作量是 libgbinder 后端、容器和厂商进程的沙箱、音频 HAL 宿主进程，外加厂商的 BSP 和合同。不要 VoLTE（还有 2G、3G 的市场）、厂商肯给 AT 文档时第一条最省：telephonyd 一行不改，工作在 ModemManager 的插件。第三条看采购合同给不给协议文档。不管哪条，Kario 这边要做的：后端表里一条和 `MODEMS` 里同名的一项（或者还是 `modemmanager`）；板子的 `modem`、`ims`（`IMS` 表加这种胶水和它要的后端）；这种 SoC 的 Yocto 机器（或 BSP 层）装胶水；一个那种传输的模拟，跑套接字上的用例和 `backend_contract`；双卡要先扩展 telephonyd 的模型（现在一张卡）。

#### 8.9.1 `android-radio` 后端和 relay（第一步，**未上真机**）

> 状态：第一步 ✓。telephonyd 这一头（2026-12-15）：`telephonyd/src/radio.cpp`、`aidl_parcel.cpp`，后端表和 `MODEMS` 里叫 `android-radio`；单元测试（`make telephonyd`）和套接字上的 20 个用例（`make radio-selftest`，CI 的 telephonyd 一项跑）对着假的 relay 都过了。relay（2026-12-17）：HAL 宿主的 `phone-hal-radio` 和假的厂商无线电 HAL `phone-hal-fakeradio`（C，libgbinder），单元测试（`make halhost`）对着 socketpair 过了；模拟器上 `yocto/kas/radio-qemu.yml` 的镜像里 telephonyd 经 relay 用假 HAL，自测的「HAL 无线电（模拟器）」用例见下面的「测试」。容器、真的厂商 RIL 都**未实现**，所以**未上真机**；也没有手机的板子写 `modem = "android-radio"`，写了的手机没有基带（`tools/sku.py` 的注释写着）。

**哪个版本**：AIDL 的 `android.hardware.radio.modem`、`.network`、`.voice`、`.messaging`、`.sim`、`.data` 第 1 版（安卓 13），每个是 SIM 卡槽 `slot1` 的 `IRadio<名字>` 服务，回调是 `IRadio<名字>Response` 和 `IRadio<名字>Indication`。选第 1 版是因为第 2、3 版（安卓 14、15）只在后面加方法、在 parcelable 后面加字段，第 1 版的事务号和字段它们都留着：第 1 版的客户端对三个版本的厂商 RIL 都能用（新字段按 parcelable 的长度跳过）。安卓 12 和更早的 HIDL `android.hardware.radio@1.x` 是另一套协议，不做。

**怎么接**：telephonyd 不链接 binder 的库。HAL 宿主里的 radio relay（单独的进程，用 libgbinder，和厂商的服务在一边）拿着六个服务，telephonyd 每次连上都给每个服务设回调（`setResponseFunctions`），在 Unix 的 `SOCK_SEQPACKET` 套接字上把事务的 parcel 原样两头传，一条消息一个：`u8 种类, u8 服务, u16 0, u32 事务号（小端）`，后面是 parcel，最长 64 KiB。种类：telephonyd 的调用（oneway）、厂商的 Response、Indication；「起来了」（各服务的版本，在服务发来的任何东西之前）；「死了」。回调的 `getInterfaceVersion`、`getInterfaceHash` 由 relay 自己答。套接字默认是 `<run-dir>/hal-radio.sock`，`--radio-socket` 改。relay 不在、或者服务死了，就是没有基带（像 ModemManager 不在）：一秒后再连，每次翻倍，至多一分钟一次；进行中的通话结束。

这和以前的打算（telephonyd 直接链接 libkariohal、自己讲 binder）不一样，原因：telephonyd 在哪都能构建、测试（宿主机、CI 上没有 binder 内核和 libgbinder）；libgbinder 或 GLib 崩了不带走 telephonyd；和 Go 那边的桥一个做法；telephonyd 不用碰 HAL 的 binderfs。代价是多一跳，和 relay 要在 telephonyd 每次重连时重设回调。

**第一步做了的**：射频开关（飞行模式；拨紧急号码时先开射频，开了再拨）；注册（语音或数据，本地或漫游，只能打紧急电话的单算）、制式、信号（安卓默认的门限算格数）、运营商（长名，没有就短名、数字）；一次一个通话：拨（紧急号码走 `emergencyDial`）、接、挂、拒，结束的原因由 `getLastCallFailCause` 定（占线、对方挂断、失败、没接）；挂断后基带还列着那一路（`hangup` 回答了、通话还没释放）时拨号不拒绝，新的一路先留在 telephonyd，基带不再列出挂断的那一路才拨，至多等 5 秒（`kHangupWait`），之后照拨并在日志里写一行；挂断被拒、那一路还在时，留着的这一路以 `failed` 结束；留着时挂断它当场结束（2026-12-21）。为什么等：telephonyd 和安卓的 `GsmCdmaCallTracker` 一样按基带给的编号认 `getCurrentCalls` 列出的通话，基带可能把刚释放的编号给新的一路，马上拨的话新的一路会被当成挂断的那一路；HAL 本身照样接这个拨号（安卓在挂断的那一路 `DISCONNECTING` 时就拨）。`telephonyd_test` 的 `test_android_radio`（晚释放、等满 5 秒、挂断被拒、留着时挂断）和 `radio_test.py` 的 `dial_as_the_call_ends` 测过，都在旧代码上失败（以前回 `the android-radio backend does not do that yet`）；**未上真机**；静音在 telephonyd 这边记着；Response 里要确认的（`acknowledgeRequest`、`SOLICITED_ACK_EXP`）和 Indication 要确认的都回 `responseAcknowledgement`。SIM 卡当作就绪，数据开关只记着不建连接。别的请求回 `the android-radio backend does not do that yet`。

**relay**（2026-12-17，`halhost/src/halradio.c`；对着 telephonyd 的那一半在 `relay.c`，不碰 binder，宿主机上测得了）：`phone-hal-radio` 在 HAL 宿主的 binder 上（[17](17-app-sandbox.md) §5.8）找 `slot1` 的六个服务：起来时找一遍，之后靠 servicemanager 的注册通知（servicemanager 不在就一秒后再试，每次翻倍，至多一分钟一次）；找到一个就问它的 `getInterfaceVersion`，答不上来的不用。服务来了、死了（死亡通知）以后等一秒，没有别的变化才把现状告诉 telephonyd（六个都在就不等）：modem、network、voice 三个都在才发「起来了」（六个的版本，不在的是 0）；告诉过的服务死了马上发「死了」，回来了再发「起来了」，telephonyd 当基带重来。telephonyd 连上时（一次一个连接，新的顶掉旧的）relay 给每个服务 `setResponseFunctions`，再发「起来了」：两个回调是 relay 为这个连接新建的本地对象（VINTF 稳定性：安卓 13 的 AIDL HAL 只认这种），旧连接的回调扔掉，旧回调上来的东西不转；设不上回调的服务当它不在。parcel 不读：调用和回调都只加上、去掉接口名的头（RPC 头由 libgbinder 按安卓 13 的协议写读），回调的 `getInterfaceVersion` 答 1、`getInterfaceHash` 答第 1 版冻结的哈希。telephonyd 不读、套接字满了就断开它（它重连时 relay 重设回调）。原样转的前提是无线电的调用和回调里没有 binder 对象和文件描述符（照冻结的 AIDL 文件看过），一个 parcel 放得进 64 KiB。谁连得上：套接字由 systemd 建（`phone-hal-radio.socket`，`/run/phone/hal-radio.sock`，就是 telephonyd 照 `--run-dir /run/phone` 去连的路径，它的单元不用改），属于 telephonyd 的用户、0600；relay 还按 `SO_PEERCRED` 只收 `--peer`（phone-telephonyd）的连接，root 的也不收（[17](17-app-sandbox.md) §5.8）。

**假的无线电 HAL**（`halhost/src/halfakeradio.c`；状态和应答在 `fakeradio.c`，宿主机上测得了）：`phone-hal-fakeradio` 在 HAL 宿主的 binder 上登记那六个服务（VINTF，第 1 版），扮厂商的 RIL，做 `telephonyd/test/fake_radio.py` 的一部分：射频开始时关着，telephonyd 打开（`setRadioPower`）以后在 LTE 上注册在本地，信号 RSRP −95 dBm（四格），运营商 Kario Mobile（短名 Kario，46000）；拨号（`dial`、`emergencyDial`）以后对方 0.7 秒一步振铃、接听；接、挂、拒，`getCurrentCalls`、`getLastCallFailCause`；modem 拿到回调时报 `rilConnected`；每个回调都问一遍 `getInterfaceVersion`、`getInterfaceHash`（安卓的无线电服务也问），记下来。别的请求只记一行日志、不回答（telephonyd 这一步不发别的）。测试经它自己的套接字（只有 root 连得上）看状态（`state`：射频、拿到回调的服务、回调答的版本和哈希对不对、通话、拨过的号码，接、挂、拒了几次）、叫它来电（`ring`）、让对方挂断（`hangup`）。每个模拟器的镜像都装这两个（`phone-halhost`）；普通的镜像里 telephonyd 用模拟的基带（`sim`），relay 闲着。

**模拟器上**：`yocto/kas/radio-qemu.yml` 给 phone-sku 设 `PHONE_MODEM_DEFAULT = "android-radio"`，镜像的 `sku.json` 的 `modem` 就换成它（空的照 SKU 的，别的值让构建失败），telephonyd 经 relay 用假 HAL；这个镜像在构建目录里替掉普通的。`make yocto-radio-test` 构建它，只跑名字以 `HAL` 开头的用例（`RADIO_ONLY`）：这个镜像里 telephonyd 没有模拟的基带，别的电话、短信用例的 `tel` 几步（经它的测试钩子来电、收短信）用不了，Shell 也不当手机是模拟的（`simulatedPhone()`：假的网络定位、模拟的蜂窝数据）。

**测试**：`telephonyd_test.cpp` 的 `test_aidl_parcel`（已知的字节、版本不同时跳过新字段、坏的 parcel）、`test_radio_values`（格数、原因、错误名）、`test_android_radio`（在 telephonyd 的 `Loop` 上的假 relay 走一遍整个过程），`test_backends`、`test_contract` 里各加了 `android-radio`。`telephonyd/test/radio_test.py` 起真的 `phone-telephonyd --modem android-radio`，`fake_radio.py`（自己的 parcel 读写和事务号表，照冻结的 AIDL 文件写，不和 telephonyd 共用代码）扮 relay 和厂商的服务，经 telephonyd 的套接字像 Shell 一样跑 21 个用例：开机注册、信号、漫游、没网、去电、占线、来电接了对方挂、拒接、未接、通话中掉网、基带拒拨、基带列出通话前就挂、挂断后基带还列着那一路时马上再拨、本国的紧急号码、飞行模式下打紧急电话、确认、relay 重启、服务死了、不是消息的东西、还没做的请求，最后是 `backend_contract`。`fake_radio.py` 也能单独跑（`python3 telephonyd/test/fake_radio.py <套接字>`），给手动试。

relay 和假 HAL 的测试（2026-12-17）：`halhost/test/radio_test.c`（`make halhost`，CI 的 telephonyd 一项也跑）查 parcel 的读写和六个包的名字、事务号（照冻结的 AIDL 文件）；relay 对着 socketpair 和记下来的 binder 调用：别的用户的连接被拒，六个齐了马上发「起来了」、只有必需的三个时等一秒才发，调用和回调原样两头转、旧连接的回调不转，服务死了发「死了」、回来了再发「起来了」，设不上回调的服务当它不在，不是调用的消息断开连接，新连接顶掉旧的，不读的 telephonyd 被断开；假 HAL 的注册、信号、运营商、拨号到接通、来电、拒接、挂断和控制套接字的回答。`shell/halradio_headless_test.go` 对着假 HAL 和假 telephonyd 的套接字查自测的 `hal-radio` 几步（等的条件、失败时说什么、用法、跳过的原因）。`scripts/yocto-check.py` 的 `PEER_CHECKED`：C 写的服务让 root 以外的用户连时，它的源码要读 `SO_PEERCRED`（`yocto_check_test.py` 的 `UncheckedCallers.test_a_program_in_c`）；`tools/sku_test.py` 的 `test_modem_default` 跑 phone-sku 配方里的 Python。自测的「HAL 无线电（模拟器）」用例（[13](13-prototype.md) §5）在 radio-qemu 的镜像里直接对系统的 telephonyd（`/run/phone/telephonyd.sock`，root 什么都能调）说话，不经界面：自测的 Shell 有自己的 telephonyd，用模拟的基带（`programs/shellcmd` 的 `privateModem`），屏幕上是那一个的。`hal-radio wait on` 等到假 HAL 的射频开了、六个服务都拿到 relay 的回调、回调答第 1 版和对的哈希；`hal-radio wait registered` 等到系统的 telephonyd 报后端 `android-radio`、注册在 Kario Mobile、四格信号（都经 relay 来自假 HAL）；经它拨 152，假 HAL 收到号码、对方接听，telephonyd 报通话中，挂断，两边都没有通话了；假 HAL 来电，telephonyd 报来电，接听、通话中、挂断。QEMU 上 ✓（2026-12-17：radio-qemu 的镜像上和「HAL 宿主」一起跑三次都 ✓，合并进开发树以后又 ✓，binderfs 挂到 `/dev/binderfs` 以后也 ✓）；普通的镜像里这个用例跳过，链条只建普通的镜像（r133 也是），所以还没有链条跑过它。**未上真机**。

**接下来**（都**未实现**）：
1. relay 留下的：只在模拟器上对着假 HAL 试过，真的厂商 RIL 没试过（安卓的 libbinder 认不认 libgbinder 建的 VINTF 回调，第 2、3 版的 RIL 在 parcelable 后面多出来的字段）；servicemanager 不看登记服务的是谁，phone-hal 组里的进程能冒名登记那六个服务（[17](17-app-sandbox.md) §5.8）；厂商的 RIL 在容器里、有它自己的 servicemanager 时，relay 用 `--device` 指过去，没试过；模拟器上没有用例经 Shell 的界面走这个后端（自测的 Shell 只用自己那个模拟基带的 telephonyd，Shell 读 telephonyd 的状态和通话不分后端）。
2. SIM 卡（`getIccCardStatus`、PIN、PUK、本机号码、IMEI）、短信（收发、存满）、USSD、数据连接（`setupDataCall`，回的网卡名和地址正好是 `DataLink`）、彩信承载、接入点。
3. 保持和第二路通话、DTMF、呼叫等待；没有基带时打紧急电话；请求的超时；锁屏时 `setIndicationFilter` 少报。
4. 双卡（telephonyd 的模型先要扩展）、联发科的 IMS 扩展（`vendor.mediatek.*`，没有接口说明）、装厂商 `vendor` 分区的容器和它的沙箱（§8.6）、通话声音经音频 HAL。

要厂商的安卓 BSP（`vendor` 分区里的 RIL 和 IMS 守护进程、能跑它们的内核）才验得了真的基带，今天没有。

### 8.10 内核契约：主线内核和厂商内核

> 状态：契约（本节）和查它的 `tools/kernel-contract.py` ✓（单元测试 `tools/kernel_contract_test.py`，`make test` 和 CI 的 `checks` 都跑）。在构建机上现有的 QEMU 内核配置（linux-yocto 6.18.54）上跑过：第 1 档满足，6 条警告都是 QEMU 没有的硬件（调频，所以没有 `boost` 和 `uclamp-max`；相机 ISP 的缓冲区、GNSS、光线传感器、NFC；2026-12-05）；一加 6T 构建出来的配置已经清掉了，拿 Nura 固定的基础配置（核对过 sha256）加我们的片段近似合起来（没经 Kconfig 解析，不是真的构建结果）：第 1 档满足。所有 Kario 内核都带的公共片段 `phone-platform.cfg` 和构建时的契约检查（`phone-kernel.inc` 的 `do_phone_kernel_contract`，§8.10.2）✓（2026-12-06）：QEMU 的内核用 bitbake 构建过，任务在构建里跑了、第 1 档满足（还是那 6 条警告），`.config` 和改以前一字不差；6T 镜像 017b 的内核里嵌着的配置（真的构建结果，`scripts/extract-ikconfig` 取出来的）第 1 档满足、没有警告，它和主机上合出来的只差工具链探出来的几项（编译器、汇编器的能力和版本）；6T 和 `kario-qcom` 的配置在 bitbake 之外用内核树的 `merge_config.sh` 照 kernel-yocto 的合法合过，改以前和改以后一字不差、都满足第 1 档（当时这两个内核没用 bitbake 重新构建；6T 的后来构建过：构建机上 2026-12-12、2026-12-13 的 6T 构建（sdm845 7.1-rc1）都跑了这个任务，`log.do_phone_kernel_contract` 是第 1 档满足、0 个错误、0 条警告，今天的工具查最近那次的 `.config` 也一样，第 1、2 档都是；`kario-qcom` 的任务还没跑过）。安卓通用内核 android12-5.10 上的 QEMU 机型（§8.10.7，2026-12-11）构建过，契约第 2 档满足，整套开机自测 373 个用例过了 372 个（没过的那个单独重跑通过，2026-12-12）；它在公共片段里改的（`phone-platform.cfg` 的 `SYSVIPC`、关掉静态 usermode helper，`phone-radio.cfg` 的 AEAD）6T 的基础配置本来就是这样，主线的 QEMU 内核只是 AEAD 从模块变成编进内核，`kario-qcom` 的没核对（私有）。配方片段设的每个值都落到了 `.config` 里，这个任务也查（§8.10.2）✓（2026-12-14：单元测试；构建机上 12 个内核配置带各自的片段查，都满足；6T 带它构建过，15 个片段都落下了；安卓通用内核上的模拟器也带它构建过：fbcon 的选项都挪进 `phone-console.cfg`、它的配方拿掉这个片段以后，21 个片段除了 5.10 没有的 Landlock（第 2 档算警告）都落下了，§8.10.7）。可降级项 `fscrypt`（用户数据加密，[43](43-phone-partitions.md) §11）和每个 Kario 内核都带的 `phone-crypt.cfg`（模拟器另带 `phone-crypt-sim.cfg`）✓（2026-12-14：单元测试；构建机上已经配置过的 12 个内核（QEMU、6T、QCM6490 参考机的）用改后的工具查，输出和改以前一字不差：都有 fscrypt，没有新的警告；第 1 档上板子写了 `[storage] crypt`（`--crypt`）才算错，今天没有板子写；6T 合出来的 `.config` 不变（Nura 的基础配置本来就有片段的三项，按它的配置队列核对，没用 bitbake 构建），QEMU 的内核多了内联加密和它的软件后备（没构建过））。开着无线扩展的内核的警告（`sandbox wext`，§8.10.3）✓（2026-12-23：单元测试，在旧代码上失败；构建机上配置过的 15 个内核（QEMU 的 7 个、QCM6490 参考机的 1 个 linux-yocto 6.18.54，6T 的 7 个 linux-sdm845 7.1-rc1）都没开，两档上改后的工具和改以前的输出一字不差；共享状态缓存里安卓通用内核 android12-5.10 的配置开着，多这一条）。各类硬件在厂商内核上的后端都**未实现**（§8.10.6）。

Kario 要从一开始就同时支持主线内核和厂商内核：展锐 T610 这样的芯片只有厂商的内核，以后的芯片也常这样。内核本来就在 kario 外面：主线的在公开的 kario-bsp（6T），厂商的在那家厂商的私有 BSP 仓库（§8.2、§8.7.6），配方都 `require` 本仓库的 `phone-kernel.inc`，所以不再拆仓库。本节写下 Kario 对内核要什么（契约）、怎么查、按内核分的三档、厂商内核上哪几类硬件要另写后端，以及厂商内核怎么构建。

#### 8.10.1 三档

| 档 | 内核 | 例子 | 支持 |
|----|------|------|------|
| 1 | 主线内核，我们自己配置 | QEMU（linux-yocto 6.18）、一加 6T（sdm845-mainline 7.1-rc1，kario-bsp）、三部 QCM6490 参考机（§9） | 正式。契约的必须项全有，§7.5 里可降级的沙箱几层（Landlock、每应用的内存、进程、CPU 控制器、PSI）和救援模式的屏也要有（`kernel-contract.py check --tier 1`，默认） |
| 2 | 基于安卓通用内核（GKI）的厂商内核，5.10 起 | 安卓 12 起以 5.10 以上内核发布的芯片 | 正式。必须项都要有（gki_defconfig 缺的由我们的配置片段补上，§8.10.5）；可降级的照 §7.5 降级，Shell 的日志和兼容测试报告写明少了什么（`--tier 2`） |
| 2 | 不基于 GKI 的 5.10 以上的厂商内核 | 厂商自己的 Yocto BSP 的内核 | 厂商书面答应合入长期支持版、写明支持到哪天时正式，同上一行（`--tier 2`：工具只按版本查，承诺要看合同）；没有这样的承诺就逐个看 |
| 2 | 5.4–5.9 的厂商内核 | 安卓 11 一代的 5.4 | 逐个看（`--tier 2` 多报一行「逐个看」） |
| — | 5.4 以下 | KaiOS 手机的 3.10、4.x（§7）；展锐 T610 公开的内核源码是 4.14 | 不支持（`kernel-contract.py` 报错），这样的芯片不选 |

不基于 GKI 的 5.10 以上的厂商内核（比如厂商自己的 Yocto BSP 的内核）：负责人 2026-12-05 定为第 2 档，条件是厂商书面答应合入长期支持版、写明支持到哪天；没有这样的承诺就逐个看（上表）。

为什么这样分：
- **5.4 是 systemd 259 的底线**。它的 README 说 5.4 以下「完全不支持」（minimum baseline）；5.4–5.6 能跑，但 systemd 给自己标上 `old-kernel` 的污染标记，上游的支持和测试有限（recommended baseline 是 5.7）；258 起去掉了 cgroup v1，只挂 cgroup v2。换掉 systemd 等于重写 Shell 的 fd 存储和应用作用域（§7.5）。
- **5.10 起的 GKI 正式支持**。安卓 12 起，以 5.10 以上内核发布的手机要用 GKI。GKI 的分支按安卓版本和内核版本命名（`android12-5.10`、`android14-6.1`……），照常合入上游的长期支持版，冻结以后内核模块接口（KMI）不再变，Google 公布每个分支维护到哪天：`android12-5.10`、`android13-5.10` 到 2027-07-01，`android13-5.15`、`android14-5.15` 到 2028-07-01，`android14-6.1` 到 2029-07-01，`android15-6.6` 到 2028-07-01，`android16-6.12` 到 2029-07-01（6.6 起只维护 4 年；source.android.com 的「Android common kernels」，2026-12-05 读）。厂商的树建在一个有人维护、合入安全修复的基线上；5.4–5.9 没有这样的保证，所以逐个看。
- **Landlock 要 5.13**。5.10 上应用的文件白名单那一层没有（§7.5 的 `landlock`），别的层还在，Shell 照常运行、如实报出来。GKI 自己的配置里 `android13-5.15`、`android14-6.1` 的 gki_defconfig 也没开 Landlock，`android16-6.12` 才开（2026-12-05 读）；5.13 以上的厂商内核我们构建时自己打开（§8.10.5）。
- **安全更新**：厂商内核的修复要等厂商合入：GKI 的跟着 Google 合并的长期支持版，不是 GKI 的只有厂商答应的那些（选芯片时问，61（内部文档））。内核停在厂商最后一版时，Kario 的用户态照样经系统更新更新（[25](25-system-update.md)），内核就不动了。第 1 档跟着主线和长期支持版。

5.4–5.9 比 5.10 多少的（照现在的代码）：`clone-into-cgroup`（5.7）退回让启动器等 Shell 把它移进组；systemd 的 `old-kernel`（5.7 以下）；telephonyd 的 `close_range`（5.9）退回逐个关描述符，什么也不少。`cgroup-kill`（5.14）、Landlock（5.13）5.10 上也没有。

#### 8.10.2 必须有的

缺了任何一项，`kernel-contract.py` 报错（退出码 1）。这张表是从代码里读出来的：

| 部分 | 配置项 | 谁用、为什么 |
|------|-------|-------------|
| systemd | `DEVTMPFS`、`INOTIFY_USER`、`SIGNALFD`、`TIMERFD`、`EPOLL`、`UNIX`、`SYSFS`、`PROC_FS`、`FHANDLE`、`NET_NS`；`SYSFS_DEPRECATED` 不能开 | systemd 259 的 README 列的内核选项；`NET_NS` 给 systemd 和 Kario 服务的 `PrivateNetwork=` |
| cgroups | `CGROUPS` | 258 起 systemd 只挂 cgroup v2，每个应用的组在里面（Shell 记 `missing cgroups`）；控制器是可降级的（§8.10.3） |
| initramfs | `BLK_DEV_INITRD=y` | phone-initramfs 选槽、验签（[25](25-system-update.md)） |
| 沙箱 | `SECCOMP`、`SECCOMP_FILTER`、`NAMESPACES`、`PID_NS`、`IPC_NS`、`UTS_NS`、`NET_NS`（mount 命名空间和 no_new_privs 没有配置项）；`SYSVIPC` 或 `POSIX_MQUEUE`；NAT：`NF_NAT`、`NFT_NAT`、`NFT_MASQ`（模块也行，要加载得了） | 没有替身的几层：缺了不启动应用（§7.5，Shell 记 `missing seccomp`、`missing namespaces`）。IPC 命名空间要 SysV IPC 或 POSIX 消息队列才有，两样都没有时 Kconfig 一声不响地丢掉 `IPC_NS`（gki_defconfig 两样都没开）。应用自己的网络命名空间（`PHONE_APP_NETNS=1`，[17](17-app-sandbox.md) §4.1）只经手机的 NAT 上网：缺了 NAT，开关打开时能用网络的应用不启动（`app network namespaces: …`）；现有的内核都有 |
| 应用自己的网络命名空间 | `VETH`、`IPV6`、`DUMMY`（都 `=y`） | 开关 `PHONE_APP_NETNS=1` 开着时（默认关着），有 `net` 的应用在自己的网络命名空间里，`appnet.Make` 给每个一对 veth，带 IPv4 和 IPv6 地址（[17](17-app-sandbox.md) §4.1）：缺了就没有每个应用的网络命名空间，开关开着时有 `net` 的应用都不启动（日志 `refusing to start <应用>: its network namespace: …`）。手机给这些应用的服务地址（DNS 和开发用的替身服务器）在一块 dummy 网卡 `kario-svc` 上（`appnet.ServiceUp`，任务 5）：没有 `DUMMY`，开关开着时有 `net` 的应用也都不启动（日志 `app network namespaces: the service address …`）。工具里这一项叫 `appnet`（2026-12-20 起）；`IPV6`、`DUMMY` 由 `phone-platform.cfg` 打开（linux-yocto 默认把 `DUMMY` 编成模块，镜像不装），`VETH` 由 `phone-vpn.cfg` 打开 |
| memfd | `MEMFD_CREATE`（或 `TMPFS`） | 封住的共享内存：声音环、视频和相机的帧、网页的表面。Shell 照常运行（记 `missing memfd-seal`），可这些都用不了，所以契约算它必须 |
| 显示 | `DRM` | phone-paint 在 `/dev/dri/card0` 到 `card7` 里用第一个接着屏的设备，画进 dumb buffer（主平面有 XRGB8888 就用它，否则依次 ARGB8888、XBGR8888、ABGR8888），用旧的 modeset（`set_crtc`）和翻页（page flip）上屏；不要求原子提交（翻页失败时才打开原子属性，写进日志）；KMS 驱动是 BSP 的 |
| 按键 | `INPUT_EVDEV=y` | 渲染器读按键和触摸屏；救援模式在任何模块加载前读键 |
| 声音 | `SND`、`SND_PCM` | phone-audiod 经 ALSA 放音（[20](20-audio.md)） |
| 电池 | `POWER_SUPPLY` | `hal/power` 读电池和充电器 |
| 挂起和闹钟 | `PM_SLEEP`、`SUSPEND`、`RTC_CLASS`、`RTC_INTF_SYSFS` | `hal/pm` 经 `/sys/power/state` 和 `wakeup_count` 握手挂起；没有 RTC 唤醒闹钟（`wakealarm`）就不挂起，闹钟和任务靠它叫醒手机 |
| 系统更新 | `BLK_DEV_DM`、`DM_VERITY`、`EXT4_FS`、`BLK_DEV_LOOP`、`BLK_DEV_NBD`、`SQUASHFS`（`_ZLIB`、`_XZ`、`_ZSTD`） | 系统槽是经 dm-verity 只读的 ext4；RAUC 的包是 squashfs，经 nbd 流式安装（`phone-ota.cfg`，[25](25-system-update.md)） |
| USB | `USB_GADGET`、`USB_CONFIGFS`、`USB_CONFIGFS_NCM`、`USB_CONFIGFS_F_FS=y`；`NLS_CODEPAGE_936=y` | `hal/usbgadget`：手机当 USB 设备，经 CDC-NCM 共享文件、经 FunctionFS 的 MTP（[27](27-usb-typec.md)）。Shell 挂 FAT 的 U 盘用 936 代码页读短文件名（中文 Windows 写的 GBK），内核没有这个代码页就一个 FAT 的 U 盘也不挂（[27](27-usb-typec.md) §2.1，2026-12-23 起；`phone-rescue.cfg` 编进内核，gki_defconfig 本来就有） |
| lockdown 和模块签名 | `MODULE_SIG`、`MODULE_SIG_ALL`、`MODULE_SIG_KEY="certs/kario-modules.pem"`、`SECURITY_LOCKDOWN_LSM`、`LOCK_DOWN_KERNEL_FORCE_INTEGRITY`、`SECURITYFS`（`MODULE_SIG_KEY` 以外都 `=y`）；lockdown 开机就启动：`SECURITY_LOCKDOWN_LSM_EARLY=y`（`phone-lockdown.cfg` 开的）或 `CONFIG_LSM` 里有 `lockdown` | `phone-kernel.inc`（§8.3）。没开 `MODULE_SIG_FORCE` 时拒绝没签名的模块的是 lockdown，编进了内核却没启动的 lockdown 什么都不拒绝 |
| VPN | `WIREGUARD`、`IP_MULTIPLE_TABLES`、`VETH`（都 `=y`） | `phone-kernel.inc` |
| 救援模式 | `BLK_DEV_SD`、`USB_STORAGE`、`MMC_BLOCK`、`VFAT_FS`、`EXFAT_FS`、`NLS_CODEPAGE_437`、`NLS_ISO8859_1`（都 `=y`；它读的键是上面的「按键」） | `phone-kernel.inc`（[43](43-phone-partitions.md) §8.4）：救援模式在任何模块加载前认 FAT 和 exFAT 的 U 盘、存储卡；Shell 挂的 U 盘也是这两种（[27](27-usb-typec.md) §2.1，`EXFAT_FS` 2026-12-23 起） |
| pstore | `PSTORE`、`PSTORE_RAM`、`PSTORE_CONSOLE`（都 `=y`）、`PANIC_TIMEOUT=5` | `phone-kernel.inc`：没有它每次崩溃都像掉电 |
| 控制台 | 开了 `FRAMEBUFFER_CONSOLE` 就要 `FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER=y` | `phone-kernel.inc`：不然 fbcon 在 Shell 画之前盖掉引导程序的画面 |

- **构建时查**：`phone-kernel.inc` 的 `do_phone_kernel_contract`（`do_configure` 之后、`do_compile` 之前）对每个 Kario 内核的 `${B}/.config` 跑 `kernel-contract.py check --tier ${PHONE_KERNEL_TIER}`（`??= "1"`，厂商内核的配方设 2，§8.10.5），输出在这个任务的日志里（`log.do_phone_kernel_contract`），有错构建就停：一项被依赖关系丢掉只会在手机上出错，Yocto 自己的 `do_kernel_configcheck` 只警告。机型在契约之外要的放在 `PHONE_KERNEL_KCONFIG`，经 `--require` 一样查（模拟器的 USB 用例要 `USB_DUMMY_HCD=y`，不然自测不声不响地跳过它们；模拟器的还有一项 `hardening`，让 §8.10.8 的加固各项在第 1 档算错误，2026-12-14 起；QCM6490 参考机的 `kario-qcm6490` 2026-12-19 起也有，由 meta-phone 的 `linux-yocto_%.bbappend` 加在 kario-bsp 的机型文件给的值后面）。板子的数据加密时（`[storage] crypt`，[43](43-phone-partitions.md) §11.2），`tools/sku.py` 在 SKU 的 `sku.conf` 里写 `PHONE_CRYPT`，`--crypt "${PHONE_CRYPT}"` 让第 1 档上缺 `fscrypt` 算错（§8.10.3；2026-12-14 起，今天还没有板子写）。它替掉了以前每个片段一个的 `do_phone_*_kconfig`。工具从 `phone-kernel.inc` 所在的目录找（`${THISDIR}/../../../../tools/kernel-contract.py`），BSP 层的内核经 `BBPATH` 找到这个文件，也就找到工具；工具的路径和内容都不进任务的签名：路径在两个工作区里不同，内容一改就让每个内核重编不值得，片段和契约由 `tools/kernel_contract_test.py` 核对，它核对 meta-phone 的片段，不核对 BSP 的（6T 的内核是 kario-bsp 的 `phone-fajita.cfg` 加在 Nura 的 defconfig 上），所以契约变严以后，已经配置过的内核要等重新配置才查得到。为此有 `make kernel-contract WORK=<构建目录>`（`kernel-contract.py built`，2026-12-13 起）：拿今天的检查，照构建当时的跑法，查这个构建目录里配置过的每个内核：按任务留下的运行文件找（`tmp/work/<机型>/<配方>/<版本>/temp/run.do_phone_kernel_contract`，里面是展开了的命令），从里面读 `.config`（在这个目录下找，不管 kas-container 给它的路径是什么）、档和 `--require`；同一机型的一个配方配置过几个版本的，取最后配置的那个；有一个不满足、有一个查不了（`.config` 没了），或者一个也没找到，就以非零退出。从共享状态缓存恢复的内核在这个构建目录里从没配置过，不留运行文件：`CONFIGURE=1`（变量和 `make yocto-build` 的一样）先让 bitbake 配置它、跑这个任务（在 kas 的 shell 里 `bitbake -c phone_kernel_contract virtual/kernel`）。在这之前它和 `yocto-build` 一样先跑 `make yocto-src`（2026-12-14 起）：bitbake 要解析每个配方，在没跑过 `yocto-src` 的构建目录里 bitbake 找不到 SKU 的 `conf/sku.conf`，有了它解析又因为缺源码包停下；别的 SKU 留下的 `sku.conf` 写的是别的机型，就会配置别的内核。紧跟在 `yocto-build` 之后，它写出的源码包一字不差，什么也不重编。构建机上验证过（2026-12-14，作业 wt-contractconfigure-8afa9bfee4、wt-contractconfigure-8e1d49c5f8；自己的构建目录，`YOCTO_JOBS=16`，共享的 sstate 和下载目录，`tmp/` 删掉，和夜间链 `dropwork` 之后一样）：QEMU 的 linux-yocto 6.18.54 和 6T 的 linux-sdm845 7.1-rc1（先 `make bsp-fetch`）一样，bitbake 只跑了内核的 11 个任务（`do_fetch`、`do_prepare_recipe_sysroot`、`do_unpack`、`do_symlink_kernsrc`、`do_kernel_checkout`、`do_validate_branches`、`do_kernel_metadata`、`do_patch`、`do_kernel_configme`、`do_configure`、`do_phone_kernel_contract`），其余的从共享状态恢复（121 个 setscene 任务），哪个配方都没有 `do_compile`，`tmp/deploy/images` 是空的；`built` 找到这一个内核，QEMU 的第 1 档满足、6 条警告，6T 的第 1 档满足、0 个错误、0 条警告，都退出 0；连 `yocto-src` 和解析在内 QEMU 108 秒、6T 91 秒（解析缓存在 `tmp/` 里，跟在夜间链的构建后面还要快）。同一个 `tmp/` 再跑一次：874 个任务都不用重跑，QEMU 11 秒、6T 13 秒，仍退出 0。`tools/kernel_contract_test.py` 的 `Built` 在一个假的构建目录上跑它：6T 的内核 lockdown 编进了却不在开机时启动，不满足；QEMU 的满足；厂商内核的第 2 档和模拟器的 `--require` 都读出来了；`CONFIGURE=1` 时先是 `yocto-src` 的命令（SKU 的 `sku.conf`、模块签名密钥、源码包），再是 bitbake 那一行（`make -n`，旧的 Makefile 过不了）。构建机上 2026-12-12、2026-12-13 的 13 个内核配置（QEMU、6T、`kario-qcm6490`、QEMU 的安全启动机型，在 12 个构建目录里）今天的检查都满足。协调者的夜间链要在它的 QEMU 和 6T 构建之后、删掉它们的 `tmp/` 之前，带 `CONFIGURE=1` 跑它（**还没做**：链是他们的）。
- **片段设的每个值**（2026-12-14 起）：这个任务还拿配方的配置片段（meta-phone 的和机型的）里每一行 `CONFIG_` 核对 `.config`：`--fragment` 是 `SRC_URI` 里每个 `file://….cfg`（在 `${UNPACKDIR}` 里），按 `SRC_URI` 的顺序给，kernel-yocto 就按这个顺序合（构建机上每个内核的 `.kernel-meta/config.queue` 都是这样）；几个片段设同一项的，最后一个算数（QCM6490 的 `phone-qcom.cfg` 把 `DRM_PANEL_SITRONIX_ST7701` 设成模块，它的 `phone-qcm6490.cfg` 再把它编进内核）。`=y`、`=m`（模块，或者别处把它编进了内核也行，同 `--require`）和 "is not set"（`=n` 一样）按三态比，别的值要一字不差。没落到 `.config` 里的值算错误，说是哪个片段的；内核的 Kconfig（`--kconfig ${S}`，`tmp/work-shared/` 里的源码树）说得出的，再说是什么卡住了它：`error: fragment: CONFIG_LEDS_QCOM_FLASH=m (phone-qcm6490.cfg) did not land, it is not set: depends on LEDS_CLASS_FLASH [=n]`（作业 wt-evalproducts-6d97aa16dd 里 QCM6490 的闪光灯：defconfig 没开它的菜单 `LEDS_CLASS_FLASH`，kernel-yocto 的 `do_kernel_configcheck` 一声不吭，模块就没编出来；`phone-qcm6490.cfg` 后来先开了这个菜单）。说得出的原因：没满足的 `depends on`，连同这一项外面的 `if` 块和菜单（每个符号后面跟着它的值，同 menuconfig）；片段要关的项被别的项 `select` 了；bool 要 `=m`；提示符被条件藏起来了（`if EXPERT`），或者根本没有提示符（只有 select 或默认值设得了它）。`source` 行里的 `$(SRCARCH)` 会展开，用了别的宏的依赖不判断；只有值没落下时才读 Kconfig（真的源码树 1 到 2 秒）。内核的 Kconfig 里根本没有的项（厂商的老内核，比如 5.10 没有 `phone-platform.cfg` 设的 Landlock）第 1 档算错误，第 2 档算警告；没给 Kconfig 时，没落下的都算错误。被内核缺的另一项卡住的，哪一档都算错误，所以只有 fbcon（`FRAMEBUFFER_CONSOLE`）在才落得下的都放在一个片段里，`phone-console.cfg`：推迟接管，和救援模式画字用的字体（`FONTS`、`FONT_8x16`、`FONT_TER16x32`，2026-12-14 以前在 `phone-rescue.cfg`）。内核没有 fbcon 的配方（gki_defconfig 就没有：第 2 档可以没有救援模式的屏，§8.10.3 的 `rescue-screen`）用 `SRC_URI:remove` 把它拿掉，安卓通用内核的模拟器的就这样（§8.10.7）；不拿掉，构建停在这几个值上。这样的内核以后开了 fbcon 却没带它，契约的「控制台」一项照样让构建停下。挪这三行改了每个内核都带的两个片段，每个构建目录里的每个内核要再编译一次；`.config` 不变：这几行是在 `SRC_URI` 里挨着的两个片段之间挪的，两个片段都不设对方的项。为什么用契约的任务，不把 kernel-yocto 的审计调严（`KCONF_BSP_AUDIT_LEVEL`）：审计是 kernel-yocto 自己的，不用它合配置的厂商配方就没有；要它停下构建还得设 `KMETA_AUDIT_WERROR`，那会让所有审计警告都致命，连 linux-yocto 自己 kernel-cache 里的片段也算；它的规则在 kern-tools 里，本仓库的测试管不着。这个任务对每个 `require` 了 `phone-kernel.inc` 的内核都跑（linux-yocto 的 QEMU 和 QCM6490、kario-bsp 的 `linux-sdm845`、安卓通用内核模拟器的 `linux-ack`），`make kernel-contract` 也照样查，规则有单元测试。不查的：kernel-cache 的片段（`KERNEL_FEATURES`）、`.scc` 里列的片段、不是 `file://` 取来的 `.cfg`。任务的命令变了，签名就变，每个构建目录里的每个内核要再编译一次（`.config` 没变，编出来的东西也就一样）。验证：单元测试（`Landing`，以及假的构建目录上的任务和 `built`，在旧代码上都不过）；构建机上 12 个内核配置（QEMU 在 8 个构建目录里、6T 在 3 个、`kario-qcm6490` 在 1 个；每个 147 到 215 项）拿各自的片段、按 `config.queue` 的顺序、带各自的源码树查，都满足，三个真的 `.config` 里设了的 10224 项，Kconfig 读出来没有一项依赖不满足；6T 带它构建过（构建机，作业 wt-kconfigland-ea29edd37c，21 分钟）：任务按 `SRC_URI` 的顺序拿它的 15 个片段（`phone-fajita.cfg` 在最后）和源码树查，第 1 档满足、0 个错误、0 条警告，`make kernel-contract` 也一样。kario-bsp 的 `linux-sdm845` 另有 `do_phone_kconfig`（每个 `phone-*.cfg` 的每一行，按字母顺序，不是合的顺序），现在可以去掉了（kario-bsp 的事）。
- **这些项从哪来**：`phone-kernel.inc` 给每个内核都加的片段，厂商内核也一样。`phone-platform.cfg`（2026-12-06）带 systemd 的 `DEVTMPFS`、`FHANDLE`，沙箱的 Landlock、seccomp、命名空间（连同 SysV IPC，没有它就没有 IPC 命名空间；2026-12-11）、cgroup 和它的内存、进程、CPU 控制器，nftables（按应用的流量、热点），并关掉 gki_defconfig 的静态 usermode helper（`STATIC_USERMODEHELPER`，路径是空的：内核加载模块时什么也不运行，nftables 的规则要的 conntrack、NAT 模块就永远加载不了，`traffic`、`hotspot` 都没有；2026-12-11）：这些以前只在 `phone-qcom.cfg`（只给高通的内核）或者靠 linux-yocto 的默认值，而 android12-5.10 到 android16-6.12 的 gki_defconfig 都关着 `PID_NS`、`FHANDLE`、`VT`，也都没有 `DEVTMPFS`、nftables、squashfs、nbd、lockdown（2026-12-05 读的）。squashfs、nbd、`VT`、lockdown 由 `phone-ota.cfg`、`phone-rescue.cfg`、`phone-lockdown.cfg` 打开。`IPV6`（2026-12-20 起）也在 `phone-platform.cfg` 里，编进内核：每个应用自己的网络命名空间有 IPv6 地址（上表的「应用自己的网络命名空间」，[17](17-app-sandbox.md) §4.1）。以前没有片段设它：Linux 6.18 里 arm64 的 defconfig 把它设成模块，QCM6490 参考机和 QEMU 的 linux-yocto 是 kernel-cache 的 `cfg/net/ipv6.cfg` 把它编进去的（`config.queue` 里排在 Kario 的片段前面），不用 kernel-cache 的 6.18 内核就只有模块，WireGuard（`depends on IPV6 || !IPV6`）也就只能是模块；6T 的 linux-sdm845 7.1-rc1 里它只能编进内核（bool），defconfig 是 `=y`。构建机上配置过的内核（2026-12-20 查，只读：14 份 `kernel-build-artifacts/.config`，QEMU 的 9 份、QCM6490 参考机的 3 份都是 linux-yocto 6.18.54，6T 的 2 份是 linux-sdm845 7.1-rc1；还有共享状态缓存里安卓通用内核 android12-5.10.272 的两个内核映像里嵌着的配置）都已经是 `CONFIG_IPV6=y`：新的契约连同新的 `phone-platform.cfg` 在它们上面都满足，安卓通用内核的只差 5.10 没有的 Landlock，和以前一样。所以 `.config` 不变；片段改了，每个构建目录里的每个内核要再编译一次。`phone-qcom.cfg` 只留高通的板子自己的：提频要的调频、能量模型和 uclamp（§8.10.3 的 `boost`；GKI 本来就开着，QEMU 没有调频），`QCOM_STATS`，SKU 用的模块。`USER_NS` 没搬过去：Kario 的沙箱都不建用户命名空间（应用的 seccomp 不许建任何命名空间，服务有 `RestrictNamespaces=yes`，没有一个写 `PrivateUsers=`；模拟的商店的运行时审核建得了就用一个，建不了就用录下流量的代理，[17](17-app-sandbox.md) §5.8），2026-12-16 起契约要它关着（加固项 `user-ns`，§8.10.8）；两份高通的基础配置（arm64 的 defconfig、Nura 的）自己开着它，所以从 `phone-qcom.cfg` 拿掉它这两个内核都不变，两个都报这一项的警告，等负责人定。nftables 的计数器在 5.17 以前、对象引用在 6.2 以前是单独的选项（`NFT_COUNTER`、`NFT_OBJREF`；以后编进了 nf_tables，没有这两个选项），没有它们按应用的计数器和往里计数的规则都建不起来（android12-5.10 的模拟器上按应用流量的两个用例、关掉开发者模式时数据线上 22 端口排空的用例因此失败过，§8.10.7）：`phone-kernel.inc` 只给比这两个版本老的内核加 `phone-nft-counter.cfg`、`phone-nft-objref.cfg`（`PHONE_KERNEL_BEFORE`，按配方的 `LINUX_VERSION`，没有或读不出就按 `PV`），因为新内核的配置里没有这两项，kario-bsp 逐项核对片段的检查会失败（2026-12-11）。内核的测试驱动只给模拟器（2026-12-13）：vivid（出测试图案的虚拟摄像头：`MEDIA_TEST_SUPPORT`、`V4L_TEST_DRIVERS`、`VIDEO_VIVID`）在 `phone-camera-sim.cfg`，QEMU 的 virtio 声卡（`SND_VIRTIO`）在 `phone-sound-sim.cfg`，`phone-kernel.inc` 像 `phone-radio-sim.cfg` 一样只加给 qemuarm64（安卓通用内核的模拟器也是 qemuarm64，它的 `PHONE_KERNEL_KCONFIG` 要 `SND_VIRTIO`，§8.10.7）；每个内核都有的 `phone-camera.cfg`、`phone-sound.cfg` 只留 V4L2（`MEDIA_SUPPORT`、`VIDEO_DEV`，契约的 `camera`）和 ALSA（`SOUND`、`SND`；`SND_PCM`、`SND_TIMER` 没有提示，片段设不了，是声卡的驱动选上的：模拟器、6T 的 virtio 声卡把它们编进内核，QCM6490 的声卡是模块，它们也是模块，契约的 `sound` 两样都认；2026-12-19 以前片段写着 `=y`，virtio 声卡一离开产品的内核，QCM6490 的内核就停在核对片段这一步）。以前每个内核都带这两样，产品的也是：vivid 自己建设备，产品每次开机都多一个出测试图案的摄像头，真的传感器没探测到时 phone-mediad 就用它；测试驱动又是攻击面（vivid 出过本地提权，CVE-2019-18683；Kconfig 的帮助也说媒体的测试驱动不该用在产品内核上）。一加 6T 两样都留着（vivid 是它的备用摄像头，[47](47-6t-checklist-part1.md) §14.35）：kario-bsp 的 `linux-sdm845` 自己加这两个片段，6T 的内核配置不变；产品的机型不加。两个都不以 X.Y 开头时（厂商配方的 `PV = "git"`）解析就停（`bb.fatal`，写出配方和这两个变量，2026-12-13 起；以前什么也不加、不声不响，比 5.17、6.2 老的内核就缺这两项，契约只警告 `traffic`）；`tools/kernel_contract_test.py` 拿一个替身 `d` 跑这段 Python。
- **测试**：`tools/kernel_contract_test.py` 核对契约要的每一项（必须项、第 1 档算错的、`traffic` 和 `hotspot`）要么由这些片段打开，要么在它列出的「留给基础配置的」里：Kconfig 的默认值和板子自己的驱动（inotify、epoll 一类，`UNIX`、`TMPFS`、`EXT4_FS`、`DRM`、声卡的驱动选上的 `SND_PCM`、电池、RTC、挂起），还有救援模式的屏要的 fbcon 和显示驱动的 fbdev 模拟（厂商的显示驱动可能没有，第 2 档就没有救援的屏）；`phone-kernel.inc` 的任务按 bitbake 展开以后在样例配置上跑出来对；Shell 日志里的每个名字契约都认得；除了 qemuarm64，机型从这些片段（连同 kario-bsp 给高通机型加的 `phone-qcom.cfg`）拿不到任何一个测试驱动，契约的 `camera` 在每个内核上都满足。`tools/sku_test.py` 核对 6T 的内核配方自己加了这两个片段（vivid 和 virtio 声卡都在）。
- **契约只警告的：内核自身的加固**（2026-12-14 起）：KASLR、hardened usercopy、Yama、没有 `/proc/kcore`、没有 kexec、默认关掉非特权 BPF、影子调用栈、栈变量清零、分配时清零，各内核差别很大；缺哪项契约报一条警告（`warning: hardening <名字>: …`），只有 `--require` 里要了它们的内核（`hardening`：模拟器的 linux-yocto，2026-12-19 起还有 QCM6490 参考机的，2026-12-24 起还有 6T 的 linux-sdm845 和 kario-qcom 两块开发板的 linux-yocto）第 1 档上算错误。§8.10.8 是提议的底线，模拟器上做了它的第 1、2 步，第 3 步在 QCM6490 参考机（2026-12-19）、6T 和 kario-qcom 开发板（2026-12-24）上都做了（**未上真机**）：Kario 给自己的机型编的内核都带这个片段，只有警告的是 GKI 测试层的 linux-ack 和厂商的内核。

#### 8.10.3 可降级的

缺了只报一行警告（`warning: missing <名字>: …` 或 `warning: fallback <名字>: …`），说 Kario 少了什么；名字和 Shell 日志里的一样（`kernel: missing …`、`kernel: fallback …`），不是 Shell 内核报告里的项用那个部件自己日志里的名字（`boost: off`）；`traffic` 两样都有：部件自己的 `traffic: off` 一行和报告的 `missing`。表里只有 `wext` 反过来，开着才报（`warning: sandbox wext: …`，2026-12-23 起）：Shell 不探测它，名字照同样的写法。

- **沙箱、cgroup、PSI**：§7.5 的两张表，不在这里重抄：`landlock`、`landlock-tcp`、`landlock-scope`、`cgroup-memory`、`cgroup-kmem`、`cgroup-pids`、`cgroup-cpu`、`cgroup-freezer`、`psi`、`psi-trigger`、`clone-into-cgroup`、`cgroup-kill`、`pidfd`、`seccomp-tsync`、`seccomp-kill-process`、`mem-available`。第 1 档上 `landlock`、`cgroup-memory`、`cgroup-kmem`、`cgroup-pids`、`cgroup-cpu`、`psi` 和下表的 `rescue-screen`、`device-policy` 也算错：主线内核是我们自己配的，没有理由少它们。只看版本的几项（`landlock-tcp` 6.7、`landlock-scope` 6.12、`cgroup-kill` 5.14、`clone-into-cgroup` 5.7……）工具按版本估，以 Shell 在手机上的探测为准（厂商可能移植过）；Landlock 编进了内核却不在 `CONFIG_LSM` 里也报（命令行的 `lsm=` 工具看不到）；`PSI_DEFAULT_DISABLED` 开着时要命令行加 `psi=1`。编进内核的命令行（`CONFIG_CMDLINE`，引导程序的接在它后面（`CMDLINE_EXTEND`）或者被它替掉（`CMDLINE_FORCE`）时；不然只在引导程序什么也不给时才用，手机的引导程序都给）里有 `cgroup_disable=pressure` 报 `psi`（应用的组没有 `memory.pressure`），有 `cgroup.memory=nokmem` 报 `cgroup-kmem`：android12-5.10 的 gki_defconfig 两样都有（§8.10.5）；引导程序自己的命令行工具看不到，Shell 读 `/proc/cmdline`。
- §7.5 没有的：

| 名字 | 配置项 | 谁用 | 缺了会怎样 |
|------|-------|------|-----------|
| `boost` | `UCLAMP_TASK_GROUP` | Shell 的 `boost.go`：按键、触摸、动画和应用冷启动时给 Shell 和前台应用的组设 `cpu.uclamp.min`，后台应用设 `cpu.uclamp.max` | 日志 `boost: off (…)`，没有这个提频 |
| `uclamp-max` | `UCLAMP_TASK` | phone-paint 预热字形的线程（`sched_setattr` 的 `uclamp_max`） | 日志 `glyph warm-up without uclamp_max`，预热可能拉高频率 |
| `traffic` | `NF_TABLES`、`NF_TABLES_INET`、`NF_CONNTRACK`、`NF_CONNTRACK_MARK`、`NFT_CT`、`NFT_REJECT`；5.17 以前还有 `NFT_COUNTER`、6.2 以前还有 `NFT_OBJREF`，都要编进内核（镜像里没有它们的模块） | `netfw`：按应用的流量、仅 Wi-Fi、后台数据、应用的限额，VPN 的「无 VPN 时阻止连接」 | 日志 `traffic: off (…)`，连 VPN 的阻止也点明，内核报告（dump、兼容报告的 `sandbox.missing`）里有 `traffic`：流量只按网络统计，这些规则都不生效；「设置 › VPN」的「无 VPN 时阻止连接」说明原因、打不开，之前打开的显示为未生效；只用 Wi-Fi、后台数据、流量节省和应用自己的上限照样能设、照样存着（Shell 的策略照样告诉应用、让后台任务等 Wi-Fi），「设置」在应用权限、应用的流量页和流量节省里写明它们对连接不生效和原因，日志里每个被挡的应用也注明。有 nf_tables 而只缺 `NFT_COUNTER` 或 `NFT_OBJREF` 时（开机时的探测，§8.10.7）只关按应用的部分：日志 `traffic: off for the apps (…)`，报告里照样有 `traffic`，VPN 的阻止和数据线、热点、移动数据切断的链照样有（[17](17-app-sandbox.md) §1；单元测试 ✓，没有 nftables 或缺这两项的内核上**未验证**） |
| `hotspot` | `NF_NAT`、`NFT_NAT`、`NFT_MASQ` | 个人热点的 NAT | `hotspot: firewall: …`：热点开着，连上的设备上不了网 |
| `wifi` | `CFG80211`、`RFKILL`、`CRYPTO_USER_API_HASH`、`CRYPTO_USER_API_SKCIPHER`、`KEY_DH_OPERATIONS` | iwd（nl80211、经 AF_ALG 和 keyctl 用内核的加密） | 没有 Wi-Fi |
| `wifi-aead` | `CRYPTO_USER_API_AEAD`（`phone-radio.cfg` 打开；android12-5.10 的 gki_defconfig 没开，2026-12-11）、`CRYPTO_GCM`（留给基础配置：gki_defconfig、linux-yocto 的 QEMU 配置编进内核，6T 用的 Nura 的是模块） | iwd 的 TLS（802.1X 的企业网络）经 AF_ALG 用 AES-GCM | 只有 CBC 的密码套件（iwd 的日志：「AEAD cipher algorithm not supported by the kernel」）：只接受 AEAD 套件的 RADIUS 服务器连不上 |
| `bluetooth` | `BT`、`BT_BREDR`、`BT_LE`、`BT_RFCOMM` | BlueZ；RFCOMM 上的文件推送、电话簿 | 没有蓝牙，或者没有这两样 |
| `bt-buttons` | `INPUT_UINPUT`（在 `INPUT_MISC` 下；只在开着蓝牙 `BT` 时查；是模块也行，打开 `/dev/uinput` 时加载，静态 usermode helper 什么也不运行时加载不了）。`phone-radio.cfg` 打开这两项（2026-12-25 起）。之前构建机上配置过的三个内核都已经编进内核：QEMU 和 QCM6490 的 linux-yocto 6.18.54 来自 kernel-cache 里 QEMU 的显示片段 `bsp/qemuarm64/qemuarm64-gfx.cfg`（QCM6490 的 `KMACHINE` 就是 qemuarm64），6T 的 linux-sdm845 来自 Nura 的 sdm845 配置；arm64 的 defconfig 只开 `INPUT_MISC`，板子在 kernel-cache 里有了自己的描述就没有了；gki_defconfig 开着。加了片段，三个内核照旧是 `=y`，契约照旧满足，没有这条警告 | BlueZ 经 `/dev/uinput` 把每个连上的蓝牙耳机的 AVRCP 按键（播放、暂停、上一首、下一首、音量）做成输入设备（[20](20-audio.md) §4.1） | 蓝牙耳机的按键什么也不做（声音照放） |
| `camera`、`camera-buffers` | `VIDEO_DEV`；`DMABUF_HEAPS` 加一种堆（`DMABUF_HEAPS_SYSTEM` 或 `DMABUF_HEAPS_CMA`），或 `UDMABUF`（只开 `DMABUF_HEAPS` 没有堆：gki_defconfig 就这样，堆由厂商的模块带） | phone-mediad 的 V4L2、phone-camerad 里的 libcamera；libcamera 的软件 ISP 的缓冲区 | 没有相机；软件 ISP 没有缓冲区 |
| `gnss` | `GNSS` | `gnss = "nmea:/dev/gnssN"` 的板子 | 没有接收机（ModemManager 的定位、网络定位照旧） |
| `light-sensor` | `IIO` | `hal/sensor` | 没有自动亮度 |
| `nfc` | `NFC` | `nfc = "netlink"` 的板子（`AF_NFC`） | 没有 NFC |
| `leds` | `LEDS_CLASS`、`LEDS_TRIGGER_TIMER` | `hal/led` | 没有通知灯，或者慢闪要 CPU 来闪 |
| `backlight` | `BACKLIGHT_CLASS_DEVICE` | `hal/backlight` | 退到 LED 类的 `lcd-backlight`（§7.4） |
| `usb-c` | `TYPEC`、`USB_ROLE_SWITCH` | `hal/usbhost` | 不知道 USB-C 口的数据角色和对端 |
| `wake-irq` | `PM_DEBUG`（和 `PM_SLEEP` 一起才有 `/sys/power/pm_wakeup_irq`） | `hal/pm`、电源日志 | 是谁叫醒的只能按唤醒源说，说不出中断 |
| `watchdog-reason`、`watchdog-panic` | `WATCHDOG_SYSFS`；`WATCHDOG_PRETIMEOUT_GOV_PANIC` | `hal/lastboot` 读看门狗的 `bootstatus`；看门狗咬之前先崩溃留记录 | 看门狗的复位当成原因不明；卡死只留一次光秃秃的复位 |
| `debugfs` | `DEBUG_FS` | `hal/powerlog`：SoC 的睡眠计数（`qcom_stats`）、debugfs 的 `wakeup_sources` | 电源日志里没有这两样 |
| `rescue-screen` | `VT`、`VT_CONSOLE`、`FRAMEBUFFER_CONSOLE`、`DRM_FBDEV_EMULATION` | phone-rescue 在 `/dev/tty1` 上写字（[43](43-phone-partitions.md) §8.4） | 救援模式什么也不显示（第 1 档算错） |
| `device-policy` | `BPF_SYSCALL`、`CGROUP_BPF`（留给基础配置：linux-yocto 的 QEMU 配置、Nura 的、arm64 的 defconfig（QCM6490）、gki_defconfig 都开着，构建机上配置好的 QEMU、6T、QCM6490 的内核里都是 `=y`，改后的工具查这三个都没有错；2026-12-16 起） | systemd 的设备策略（`DevicePolicy=`、`DeviceAllow=`：phone-audiod、phone-displayd、phone-mediad、HAL 宿主的三个，[17](17-app-sandbox.md) §5.8）：cgroup v2 上它是装在单元的组上的 BPF 程序 | systemd 跳过这几行、服务照起：这些服务打得开它们的用户和组的权限允许的每个设备节点（`PrivateDevices=` 的私有 `/dev` 照旧）（第 1 档算错） |
| `fscrypt` | `FS_ENCRYPTION=y`（`phone-crypt.cfg` 打开；linux-yocto 的 QEMU 配置、Nura 的、gki_defconfig 本来就开着）、`CRYPTO_AES`（`phone-radio.cfg` 打开）、`CRYPTO_XTS`、`CRYPTO_CTS`（留给基础配置：ext4 跟着 `FS_ENCRYPTION` 选上它们，`FS_ENCRYPTION_ALGS`） | 用户数据加密（[43](43-phone-partitions.md) §11）：ext4 的按目录加密，内容用 AES-256-XTS、文件名用 AES-256-CTS | 用户数据不能加密，板子写了 `[storage] crypt` 的数据锁着打不开（这时第 1 档上算错，`--crypt`；今天没有板子写） |
| `old-kernel` | 版本 5.7 | systemd | systemd 标上 `old-kernel`，上游支持有限 |
| `wext`（开着才报） | `WEXT_CORE`，连同打开它的 `CFG80211_WEXT`、`WIRELESS_EXT`（开着的都写出来）。它没有提示符，片段关不掉：cfg80211 的兼容层 `CFG80211_WEXT` 选上它，自带无线扩展的驱动经 `WIRELESS_EXT` 打开它，gki_defconfig 的 `GKI_HACKS_TO_FIX` 经 `GKI_LEGACY_WEXT_ALLCONFIG` 两样都选上（给树外编的厂商模块用） | 没有谁：Kario 不用无线扩展，应用的 seccomp 拒绝它的全部请求（[17](17-app-sandbox.md) §4） | 开着时：无线事件（连上接入点时带着接入点 MAC 的 `SIOCGIWAP`）经 rtnetlink 的网卡组到每个有 `net` 的应用，seccomp 挡不住，只有应用自己的网络命名空间挡得住（[17](17-app-sandbox.md) §4.1，**未实现**）。两档都只是警告（2026-12-23 起）：构建机上配置过的主线内核都没开；android12-5.10 开着，基于 GKI 的厂商内核多半也开着 |

- 用不着的：io_uring（我们不用，应用和渲染器的 seccomp 拦它，关着也行；GKI 开着）；binder（只有 HAL 宿主进程要，§8.10.4；现在只有 QEMU 的内核开着，`phone-binder-sim.cfg`）；安卓的 wakelock（`PM_WAKELOCKS`：`hal/pm` 只读 `/sys/power/wake_lock` 看谁拿着，Kario 自己不拿；调试用的 `bringup-awake` 写它）；`close_range`（5.9，见 §8.10.1）。
- 用法：`tools/kernel-contract.py check <内核的 .config> [--tier 1|2] [--version X.Y] [--require "CONFIG_X=v …"] [--crypt <标志>] [--fragment <片段.cfg> …] [--kconfig <内核源码树>]`。版本从 `.config` 的头一行读（`# Linux/arm64 5.10.198 Kernel Configuration`），没有就要 `--version`；`--require` 是这次构建在契约之外要的（`=y` 要编进内核，`=m` 模块或编进都行，别的值要一样），缺一项一行 `error: build: …`；其中的 `hardening` 不是配置项，它让加固各项（§8.10.8）在第 1 档算错误，缺一项一行 `error: hardening …`，也算这次构建要的，不算契约不满足（第 2 档上照样是警告）；`--crypt` 是板子的 `[storage] crypt`（`iv_ino_lblk_64` 或 `iv_ino_lblk_32`，不给或空是数据不加密），第 1 档上缺 `fscrypt` 这时算错；`--fragment` 是配方的片段，按合的顺序给，`--kconfig` 说没落下的值是什么卡住的（§8.10.2），没落下一项一行 `error: fragment: …`；这两种错误都不算契约不满足，最后一行说 `this build needs more (--require, its fragments)`；退出码 0 是满足（不管有没有警告），1 是有错，2 是参数或文件不对。安卓通用内核的模拟器（§8.10.7）构建出来的 android12-5.10 的 `.config`（gki_defconfig 加我们除 fbcon 的以外的片段，§8.10.5），第 2 档，这个任务带它的 21 个片段和源码树查、日志里的样子（2026-12-14；长的行截掉了）：

```
.config: Linux 5.10.272, tier 2
warning: fragment: CONFIG_SECURITY_LANDLOCK=y (phone-platform.cfg) did not land, it is not set: not an option of this kernel (…)
warning: missing landlock: Linux 5.10.272 < 5.13; CONFIG_SECURITY_LANDLOCK is not set: files are guarded by the apps' uids alone
warning: fallback cgroup-kill: Linux 5.10.272 < 5.14: the Shell kills a group's processes one by one (by version: …)
warning: missing camera-buffers: CONFIG_DMABUF_HEAPS_SYSTEM is not set and CONFIG_DMABUF_HEAPS_CMA is not set and …
warning: missing rescue-screen: CONFIG_FRAMEBUFFER_CONSOLE is not set; CONFIG_DRM_FBDEV_EMULATION is not set: …
0 errors, 5 warnings: the contract holds (24-sku-framework.md §8.10)
```

  gki_defconfig 自己的（没有 `phone-platform.cfg`、`phone-radio.cfg` 的 AEAD，也没重写编进内核的命令行）多四个错（`systemd` 缺 `DEVTMPFS`、`FHANDLE`；`sandbox` 缺 `PID_NS`、`IPC_NS`；`sandbox` 缺 SysV IPC 和 POSIX 消息队列；`sandbox` 缺 `NFT_NAT`、`NFT_MASQ`，`NF_NAT` 是模块而静态 usermode helper 加载不了它）和六个警告（`cgroup-pids`、`traffic`、`hotspot`、`wifi-aead`，命令行来的 `cgroup-kmem`、`psi`），`tools/kernel_contract_test.py` 核对这些。上面的输出来自 §8.10.8 第一步之前的工具；现在的工具还对加固各项报警告（§8.10.8），按 §8.10.8 的表，这份配置上应多两条：`hardening yama`（GKI 没开 Yama）和 `hardening shadow-call-stack`（GCC 编的 5.10 没有影子调用栈）；2026-12-23 起还多一条 `sandbox wext`（gki_defconfig 开着无线扩展，§8.10.3）。构建机上已经没有这份 `.config`（2026-12-15 查过）；共享状态缓存里同一个提交 2026-12-17 构建的 `kernel-dev` 包带着它的配置，2026-12-23 拿现在的工具查（第 2 档，不带片段和源码树）：0 个错误、7 条警告，就是上面除了片段那一行的 4 条加这三条。

#### 8.10.4 厂商内核上要另写后端的几类硬件

主线上 Kario 用 Linux 的标准接口（§8.7.3 的 BSP 契约）。厂商内核上有几类硬件的驱动只给厂商自己的安卓 HAL 用，或者在用户态，标准接口上看不到；这几类要在管它的那个服务里另加一个后端（§7.4，[11](11-platform-architecture.md) §16 的做法），别的部分不动：

| 类 | 主线上（现在） | 厂商内核上常见的 | 计划 | 状态 |
|----|---------------|----------------|------|------|
| 基带 | ModemManager 后端（§8.8） | 厂商的 RIL（安卓的无线接口 HAL）；联发科经 CCCI（§8.9） | telephonyd 的 `Modem` 后端 `android-radio` 讲 AIDL 的 `IRadio` 第 1 版，经 HAL 宿主里 libgbinder 上的 radio relay（§8.9 第二条路，§8.9.1） | 契约 ✓（§8.8）；`android-radio` 第一步 ✓（射频、注册、信号、运营商、拨接挂，对着假的 relay，§8.9.1），**未上真机**；relay、SIM 卡、短信、数据、IMS 扩展**未实现**，要真的厂商 BSP |
| 相机 | libcamera（V4L2、媒体控制器）在沙箱里的 phone-camerad 里（§8.4） | 厂商的相机驱动只给它的相机 HAL 用（私有的节点和 ioctl，ISP 的调校在闭源库里） | phone-camerad 加一个后端：经 binder 用 HAL 宿主进程里厂商的相机 provider（安卓的 `ICameraProvider`）拿帧，帧照旧放进封住的 memfd 交给 mediad | 后端接口和 `hal` 后端的第一步 ✓（2026-12-15，下面的「相机的 HAL 后端」：宿主机上单元测试对着假的 provider，打开、配一路 YUV、取帧、关掉；板子写 `camera = "hal"`）；QEMU 上经 HAL 宿主的 binder 对着假的 provider 跑通 ✓（2026-12-17，下面「相机的 HAL 后端」的「模拟器上」）；接真的 provider（它的 gralloc 缓冲区）**未实现**，要真的厂商 BSP；**未上真机** |
| 传感器 | `hal/sensor` 经 IIO 读环境光 | 传感器在传感器中枢后面（高通的 SLPI 一类），只经厂商的传感器 HAL | `hal/sensor` 加一个 Kario 定义的协议（§8.6.1），HAL 宿主进程里厂商的传感器 HAL 答它 | 协议和 `hal/sensor` 这一头 ✓（光线、距离传感器，单元测试对着假的传感器程序；板子写 `sensors = "hub"`）；HAL 那一头的桥 `phone-hal-sensors` 在 QEMU 上对着假的传感器 HAL ✓（2026-12-17，下面的「传感器的 HAL 桥」：单元和用户，模拟器的板子写 `sensors = "hub"`，自测用例「传感器 HAL（模拟器）」列出、读光线和距离、叫醒手机的读数报回、关掉、HAL 被杀后重新 `initialize`）；接真的传感器中枢要真的厂商 BSP，比安卓 13 老的 BSP 的 HIDL 传感器 HAL **未实现**；**未上真机** |
| 声音 | ALSA 加 UCM：phone-audiod 按场景切 verb 和设备（[20](20-audio.md) §10） | ASoC 的声卡照样是 ALSA，路由却写在安卓音频 HAL 的混音路径文件里（高通的 `mixer_paths.xml` 一类）；通话和 DSP 的会话可能只有音频 HAL 会开 | 先：一个工具把厂商的混音路径译成 UCM 配置，audiod 照旧；不够时（通话要 HAL）经 HAL 宿主进程用音频 HAL | 译混音路径的工具 ✓（`tools/ucm-from-mixer.py`，[20](20-audio.md) §10：单元测试，真的厂商声卡上**未验证**）；通话经音频 HAL 的第一步 ✓（2026-12-17，下面的「声音的 HAL 后端」：AIDL 的 `android.hardware.audio.core`，宿主机上单元测试对着假的模块，通话模式、输出设备、音量、静音；audiod 写 `--hal-call`）；QEMU 上经 binder 对着假的音频 HAL（2026-12-17：桥和假 HAL 的单元、模拟器的板子给 audiod 加 `--hal-call`、桥在通话中重启时接过上一个的通路，自测的「声音 HAL（模拟器）」三次都 ✓，`make yocto-servicepaths-test` 也过）；接真的 HAL **未实现**，要真的厂商 BSP（AIDL，安卓 14 起；安卓 13 和更早的 HIDL **未实现**）；**未上真机** |
| GPU | Mesa 的开源驱动（freedreno、panfrost……），GPU 合成可选，默认 CPU 画（[42](42-gpu-rendering.md)） | 不在主线的驱动（Mali 的 kbase、Adreno 的 kgsl），用户态是闭源的 libmali、libGLES | 不另写：用 CPU 渲染器（默认），不加载闭源的 GPU 库（§8.4）；GPU 路径在没有 Mesa 驱动的设备上本来就退回 CPU | ✓（CPU 渲染器）；厂商 GPU 上没试过 |
| 蓝牙 | BlueZ 用内核的 HCI 驱动（`hci_uart`、`btusb`……） | 厂商的蓝牙在用户态：芯片经厂商的字符设备或安卓的蓝牙 HAL（`IBluetoothHci`）讲 HCI，内核里没有 HCI 设备 | 一座桥：把厂商的 HCI（HAL 或字符设备）接到内核的 VHCI（`/dev/vhci`，`BT_HCIVHCI`），BlueZ 照常（Sailfish 的 bluebinder 是先例）；芯片讲 H4 的 UART 时直接 `btattach` | 桥的核心 ✓（`phone-btbridge`，宿主机上测过）；Shell 把桥过去的控制器当作手机自己的 ✓（宿主机上测过）；QEMU 上 BlueZ 给它上电、设置里开关它 ✓（`btvirt -S` 扮芯片，[13](13-prototype.md) 的「蓝牙桥接的控制器（模拟器）」）；接 HAL 和真的芯片**未实现**，要真的厂商 BSP；**未上真机** |
| Wi-Fi | iwd 经 nl80211（cfg80211 的驱动） | 厂商驱动多数也是 cfg80211 的，但要厂商的守护进程先加载固件、给芯片上电（高通的 cnss、联发科的 wmt 一类），有的功能只经 wpa_supplicant 的私有命令 | 起芯片的那部分作 SoC 胶水（像基带的胶水，§8.8）；先试 iwd，不行再加一个 wpa_supplicant 后端 | **未实现**，要真的厂商 BSP |
| 挂起 | `hal/pm`：`wakeup_count` 握手、`/sys/power/state`、RTC 唤醒闹钟，Shell 自己掌握全部「唤醒锁」（[28](28-battery.md) §3） | 安卓的 SystemSuspend 用的也是 `wakeup_count`；厂商驱动常握着唤醒源，有的厂商守护进程写 `/sys/power/wake_lock`；老内核用 autosleep | 不用 autosleep、不用安卓的 wakelock：`hal/pm` 照旧；挂起不成时（写回计数被拒、读计数等过界）把持着的唤醒锁和活跃的唤醒源报出来（`pm.Holders`：`/sys/power/wake_lock`，`/sys/class/wakeup/*` 的 `active_count`、`active_time_ms`、`prevent_suspend_time_ms`），不是 Kario 拿的唤醒锁标成外来的（厂商守护进程拿着的当作它的问题），待机报告按它们数；厂商守护进程开了 autosleep 时写回计数报 `EBUSY`，说是 autosleep 开着（`pm.ErrAutosleep`），不说成挂起被取消（[28](28-battery.md) §3「挂起被谁拦着」，2026-12-17） | 接口相同 ✓；报出来、标外来、待机报告的表、autosleep：单元测试 ✓（假的 sysfs，旧代码失败）；GKI 模拟器（android12-5.10，§8.10.7）上的自测「挂起被谁拦着」✓（2026-12-17，3 次都过）：真的内核和假的 sysfs 一样，读过计数后拿的锁让写回被拒（`EINVAL`）、错误点它的名、标外来的，拿着时计数等着、放掉马上来，锁在 `/sys/class/wakeup` 里有同名的唤醒源；autosleep 在那里试不了（gki_defconfig 不开 `CONFIG_PM_AUTOSLEEP`，GKI 内核上厂商开不了它）；厂商内核上**未验证**，真的厂商唤醒源**要真的厂商 BSP**（[45](45-6t-checklist.md) §14.129） |
| 显示的毛病 | phone-paint：dumb buffer、旧的 modeset 和翻页；翻页被拒就原地画，没有 vblank 事件就按定时器（§7.4） | 厂商的 KMS 驱动可能：不认某些旧接口、主平面要别的像素格式、dumb buffer 有对齐要求、命令模式的屏、显示设备不是 `card0` / `card1` | phone-paint 加：读主平面支持的格式（XRGB8888 优先，否则 ARGB8888、XBGR8888、ABGR8888，CPU 按那种字节顺序写；四种都没有就报错，列出主平面的格式）、找 `card0` 到 `card7`（displayd 也是）、旧接口被拒时走原子提交、按驱动名的毛病表；GPU 路径的 GBM 表面和 EGL 配置也用主平面的这种格式（不是 XRGB8888 时帧缓冲经 ADDFB2 说出格式；驱动没有这种格式的 EGL 配置就由 CPU 画，日志里一行写原因） | 主平面的格式和 `card0`–`card7`：**已实现，未验证**（测试用 Linux 6.18 里 virtio-gpu、msm、tilcdc 的格式表，没有厂商的 KMS 驱动上跑过）；GPU 路径的格式：**已实现，未验证**（单元测试；没有不带 XRGB8888 的主平面上跑过，QEMU 的 virgl 和 6T 都有 XRGB8888）；原子提交、毛病表：**未实现**，要真的厂商 BSP |

- **HAL 宿主进程**（§7.4、§8.4、[11](11-platform-architecture.md) §16）：Treble 以后安卓的 HAL 是独立的 binder 服务（HIDL 或 AIDL）。Kario 不把厂商的库加载进自己的进程：厂商的 HAL 服务跑在一个装着厂商 `vendor` 分区、有自己的 servicemanager 的沙箱容器里，Kario 的服务经开源的 libgbinder 讲它们的接口；只有老的直通式 HAL 才要宿主进程经 libhybris 加载。内核要 binder（`ANDROID_BINDER_IPC`、`ANDROID_BINDERFS`，GKI 有）。第一步有了（2026-12-13，`halhost/`、配方 `phone-halhost`，只在 QEMU 的镜像里）：自己的 binder、servicemanager、libgbinder、客户端库，对着一个假的 HAL 服务；沙箱容器**未实现**（下一步，见下面）；容器和厂商进程的沙箱策略见 §8.6。
  - 内核：binder 和 binderfs 现在只在 QEMU 的内核里开（`phone-binder-sim.cfg`，开机不建 binder 设备）；板子的内核等有了第一个厂商 HAL 再开。
  - 自己的 binder：每次挂载 binderfs 都是一个新的 binder 实例。`dev-binderfs.mount` 把 HAL 宿主的那个挂在 `/dev/binderfs`（2026-12-17 以前在 `/run/phone/hal/binderfs`，phone-sandbox 里的相机助手够不着，[17](17-app-sandbox.md) §5.8），和 servicemanager 分开挂，servicemanager 重启时客户端开着的设备还是同一个；别的进程看不见这个 binder，这里的进程也看不见别的。
  - servicemanager：`phone-hal-servicemanager <设备>`（C，直接用 binder 的 ioctl：libgbinder 只做客户端和服务，当不了上下文管理者）。设备不在就经旁边的 `binder-control` 建，成为它的上下文管理者，讲安卓 11 的 `IServiceManager`（libgbinder 叫 `aidl3`，安卓 11 到 14 都是它；13、14 才有 AIDL 的无线接口 HAL）：getService、checkService、addService、listServices、registerForNotifications、unregisterForNotifications 和 ping。服务注册时它拿住服务的 binder、要它的死亡通知，进程死了就删掉它的服务；登记了某个名字的客户端在这个名字注册（或重新注册）时收到单向的 `IServiceCallback.onRegistration`，所以客户端不用轮询，服务重启得快也不会漏掉。名字按安卓的规则（字母、数字和 `_-./`，至多 127 个）。表和 parcel 的读写（`svcmgr.c`、`parcel.c`）不碰设备，宿主机上单元测试（`halhost/test/halhost_test.c`：注册、查、列、替换、死亡、通知、注销、错的接口名、ping）。
  - libgbinder 1.1.56 和它要的 libglibutil 1.0.83（都是 BSD-3-Clause，钉在提交上，`recipes-support/libgbinder`）。
  - 假的 HAL 服务 `phone-hal-fake`：经 libgbinder 在这个 binder 上注册 `kario.hal.test.IEcho/default`（AIDL 接口：`echo(String)`、`pid()`）；servicemanager 走了它就退出，systemd 一秒后再起它（`Restart=always`），它向下一个 servicemanager 重新注册。
  - 客户端库 `libkariohal`（C，`halhost/include/kario_hal.h`，telephonyd 的 C++ 直接用）：`kario_hal_open(设备, 名字, 接口, 回调)` 找服务、登记这个名字的通知、要死亡通知；服务来了、走了各回调一次，`kario_hal_call` 发一次事务（写参数、读回答，AIDL 的异常算错）。libgbinder 要在跑 GLib 默认主循环的线程上发同步调用、收回调，库自己起这一个线程，别的线程的调用交给它、等它做完。服务死了库不立刻去找，等 servicemanager 的 onRegistration；servicemanager 自己走了又回来，libgbinder 重新登记。设备还没有时先每秒找一次，越来越久，至多一分钟一次：没有 HAL 宿主的手机不会为它一直醒来。
  - Go 这一头经套接字桥，不用 cgo：Go 的程序都是 `CGO_ENABLED=0` 编的静态 PIE（phone-fw 的配方），树里没有 cgo，开了它每个 Go 程序都要交叉编译 C、链接 GLib；libgbinder 的线程和 GLib 主循环放进 Go 运行时也难管；桥是单独的进程，桥或厂商服务崩了，Go 的服务不跟着崩；Go 的测试在没有 libgbinder 的开发机上照样跑（假的桥）。代价是多一跳本地套接字（大块数据以后经套接字传 fd，`wire` 已经能传）。`phone-hal-bridge` 用这个库调假的服务，在 `/run/phone/hal-bridge.sock` 上讲各服务的 wire RPC（一行一个 JSON）：`state`（注册着没有，库看到它来了几次、走了几次）、`echo`。以后每个 HAL 都有这样一座小桥，讲 Kario 自己的协议（像传感器的，§8.6.1）。
  - 测试：宿主机上 `make halhost`（servicemanager 和单元测试；装了 libgbinder 时也编别的部分）；自测的 `hal-host call`、`hal-host restart`（`shell/halhost_headless.go`）对着假的桥的单元测试（`shell/halhost_headless_test.go`：调用；重启以后客户端看到它走了又回来、新进程回答；客户端没看到时失败；服务没注册时失败；没有桥时跳过），旧代码上没有这一步，都失败；QEMU 上的用例「HAL 宿主（模拟器）」（[13](13-prototype.md)）经桥调假的服务，SIGKILL 它，systemd 重启它，客户端看到它走了又回来，再调用由新进程回答：QEMU 上 ✓（2026-12-13，`ONLY=` 单独跑：「你好 HAL」由进程 390 原样答回；杀掉后 1.4 秒内客户端看到它走了（0 → 1）又回来（1 → 2），「又见面了」由 systemd 起的进程 737 答；2026-12-17 binderfs 挂到 `/dev/binderfs` 以后，在 `yocto/kas/camerahal-qemu.yml` 的镜像上也 ✓，进程 502 答、杀掉后 843 答）；**未上真机**（还没有板子开 binder）。
  - 下一步，沙箱容器（**未实现**）：厂商的 `vendor` 树只读挂进来，自己的 uid，自己的挂载、PID、IPC 命名空间，seccomp，Landlock，只给要的设备（`DeviceAllow=`），没有网络（`PrivateNetwork=yes`），servicemanager 和厂商的 HAL 服务在它自己的 systemd 单元里。现在（2026-12-16，**未上真机**）三个进程各用自己的用户（phone-hal-servicemanager、phone-hal-fake、phone-hal-bridge），都在 phone-hal 组里，binder 节点由 servicemanager 的单元以 root 的一步建好、交给这个组（0660），不留能力，`ProtectSystem=strict`，没有网络，设备只放 binder（[17](17-app-sandbox.md) §5.8）；命名空间、seccomp、Landlock、厂商的 `vendor` 树还没有。
- 基带、相机、传感器、声音、蓝牙走 HAL 的后端都靠这个宿主进程，所以它先做；每一类都先在宿主机或 QEMU 上对着假的 HAL 服务测，接真的 HAL 要真的厂商 BSP（厂商的 `vendor` 分区和合同）。
- **相机的 HAL 后端**（2026-12-15，`camerad/src/`）：phone-camerad 的 `Backend` 接口（`backend.hpp`）后面是 `libcamera`（`libcamera.cpp`：原来 `main.cpp` 里的 libcamera 代码原样挪过去）和 `hal`。`hal` 讲安卓 13 的 AIDL 相机接口第 1 版（以后的版本只在末尾加方法、加字段）：`ICameraProvider`（`getCameraIdList`、`getCameraDeviceInterface`）、`ICameraDevice`（`getCameraCharacteristics`、`open`）、`ICameraDeviceSession`（`configureStreams`、`constructDefaultRequestSettings`、`processCaptureRequest`、`close`），自己的 `ICameraDeviceCallback` 收 `notify` 和 `processCaptureResult`，也答 AIDL 的两个元事务（第 1 版和它冻结的哈希，见下面的测试）。parcel 按 AIDL 的 NDK 后端排（`parcel.hpp`：parcelable 带长度，读的一头跳过新版本加的字段），相机的元数据按 `camera_metadata_t`（`metadata.hpp`）。它从相机的特性读朝向（`LENS_FACING`）、传感器的角度（`SENSOR_ORIENTATION`）和能出的流（`SCALER_AVAILABLE_STREAM_CONFIGURATIONS`），配一路 `YCBCR_420_888` 的输出（转正以后不小于 mediad 要的里面最小的那种），缓冲区是 phone-camerad 自己的 memfd（NV12，句柄的 ints 写宽、高、行距、色度的偏移），结果里的帧按 JFIF 的全范围 BT.601 转成 RGB、转正，照旧放进封住的 memfd 交给 mediad；fd 3 上的行和 libcamera 的一样（`format` 是 `NV12`，`lens` 是 false）。libgbinder 那层（`gbinder.cpp`；2026-12-17 从 `hal.cpp` 分出来，`hal.cpp` 是它上面的后端，假的 provider 的服务也用它）在自己的线程上跑 GLib 的默认主循环，调用从那个线程异步发出，调用的线程等回答：provider 在 `processCaptureRequest` 里等结果先送到也不会死锁。交给 provider 的回调对象是 VINTF 稳定的；libgbinder 把空的 `byte[]` 写成 null，这一层自己写长度 0。服务名是 `android.hardware.camera.provider.ICameraProvider/<实例>`（默认 `internal/0`，`--hal-instance`），binder 设备默认 `/dev/binderfs/hal`（`--hal-device`）。
  - 测试：`camerad/test/hal_test.cpp`（`go test ./camerad` 的 `TestHALUnits`，带 ASan 和 UBSan）：parcel 的字节排法（String16、parcelable 的长度、ParcelFileDescriptor、binder 和稳定性）、截断和错的 parcel、元数据的往返和坏的元数据、各个 parcelable 的往返、NV12 转 RGB（四个方向加镜像都和 `to_rgb` 逐像素一样）、挑大小；再在进程里经一个回环对着假的 provider（`test/fakeprovider.cpp`：后摄 90°、前摄 270°，按安卓的意思画转正以后上绿、左红、右蓝的图）整个跑：列相机、打招呼和 memfd、两个摄像头表面上的图都是正的、关掉套接字会话就关、相机被占着、没有这个相机、provider 死了（「the camera went away」）、provider 不答。旧代码上没有这些，都过不了。2026-12-17 加了两个，假的 provider 作 libgbinder 的服务时才碰得到：帧还停在相机的回调里时 `close` 也立刻结束会话（经 libgbinder，`close` 和那个回调的回答都要服务 provider 的那一个线程，等帧的 `close` 永远回不来）；相机的进程死了、没关会话，provider 在回调的进程走了以后结束它，相机不会一直被占着。8dcf38c 的假 provider 上这两个有三处检查失败（`close` 一秒内回来、会话数回到 0、再打开）。AIDL 的两个元事务（2026-12-18 加的，wt-cameradaidlmeta）：相机的回调（`halcam.cpp`）和 HAL 宿主的服务、回调一样经 `halhost/src/aidl.c` 的 `aidl_meta_reply` 答（`camerad/src/aidl.hpp` 的 `hal::aidl_meta`：phone-camerad 链接 HAL 宿主的 `aidl.c`、`parcel.c`，即 CMake 的 `halaidl`；Yocto 的配方把 phone-halhost 的源码包解开在 `kario/` 里 `camerad/` 的旁边，git 模式下它本来就在旁边；那个 parcel 经 `Out::raw` 原样写进回答，和 `aidlbinder.h` 一样）：`getInterfaceVersion`（`0x00ffffff`）答状态 0 加 1，`getInterfaceHash`（`0x00fffffe`）答状态 0 加 `ef5889d8da1473ff5dfc481b9ce32a3f173ea048`，就是 AOSP 的 `hardware/interfaces/camera/device/aidl/aidl_api/android.hardware.camera.device/1/.hash`（安卓 13 冻结的第 1 版，camerad 讲的版本；`android13-release` 和 main 上都是这一行）；别的事务号照旧失败，`0x00fffffd` 也是。以前回调只认 `notify`、`processCaptureResult`，厂商的 provider 问回调的版本或哈希只得到错误（安卓上回调由相机服务实现，AIDL 生成的代码都答这两个，provider 可以问）。测试：`test_aidl_meta`（两个事务号、回答的字节，`0x00fffffd` 等别的号不答、什么也不写）；`test_callback_meta`（一个打开时问回调这三个事务号的相机，经 `HalCameras` 拿到的是真的回调：版本 1、哈希对，`0x00fffffd` 是 `call_failed`）；`test_open_asks_version`（假的 provider 打开时问回调的版本，不说版本的、说 0 的都拒绝，相机不被占着，说 1 的打得开）；`test_backend` 经假的 provider 也先问版本。把 `halcam.cpp` 回调里答元事务的两行去掉，`TestHALUnits` 有 22 处检查失败（`test_backend` 的相机打不开，`test_callback_meta` 的版本和哈希）。libgbinder 那层（`gbinder.cpp`）在构建机上对着自己编的 libgbinder 1.1.56 编译、链接过（g++ 14，`-Wall -Wextra` 没有警告；构建机的内核没有 binderfs，在那里跑不了）；挪过去的 libcamera 那层在 Yocto 的构建里编译、链接过，没有跑过（模拟器上没有 libcamera 的摄像头）。QEMU 上跑的见下面的「模拟器上」。
  - 板子选后端：板子写 `camera = "hal"`（`tools/sku.py` 只认 `libcamera`、`hal`，不是默认的才写进 `sku.json`），mediad 读它（`programs/mediad` 的 `boardCamera`），`camerad.Config.Backend` 给命令行加 `--backend hal`，沙箱只给 HAL 宿主的 binder、不给 GPU；相机的名字是 `hal:<型号>`（型号是设备名去掉 `device@x.y/`）。配方 `phone-camerad` 的 `PACKAGECONFIG` 有 `hal` 才把这个后端编进去（要 libgbinder），默认关，6T 的构建不变。
  - 模拟器上（2026-12-17）：`yocto/kas/camerahal-qemu.yml` 是 QEMU 镜像的叠加，默认的构建不带它（`make yocto-build KASEXTRA=yocto/kas/camerahal-qemu.yml`，自测也加这个 `KASEXTRA`）：phone-camerad 带 `hal` 后端，镜像的 `sku.json` 写 `camera = "hal"`（phone-sku 的 `PHONE_CAMERA_BACKEND`，`tools/sku_test.py` 测它），装上 `phone-camerad-fakehal`。这个包是测试用的假 provider 作 HAL 宿主 binder 上的服务：`phone-hal-fakecamera`（`camerad/test/fakehal.cpp`：单元测试的同一个 `fakeprovider.cpp`，经 `gbinder.cpp` 服务的一头）注册 `android.hardware.camera.provider.ICameraProvider/internal/0`，后摄 90°、前摄 270°，图和单元测试的一样；servicemanager 走了它就退出，systemd 再起它。它的单元 `phone-hal-fakecamera.service` 用自己的用户 phone-hal-fakecamera（9817），在 phone-hal 组里，加固和 `phone-hal-fake` 一样。mediad 照旧经 phone-sandbox 起助手，助手的组是 phone-hal，在沙箱里开 `/dev/binderfs/hal`（[17](17-app-sandbox.md) §5.8）。自测的用例「相机：HAL 后端（模拟器）」（[13](13-prototype.md)；`require-device`、`require-hal-host`、`require-camera hal`，别的镜像和开发机上跳过）：开始时相机关着；打开相机的取景框，10 帧到达 mediad、5 帧到达屏幕；新的一步 `camera-pattern` 订阅取景框的流（90×120，和转正的帧一样是 3:4，mediad 不裁），等到一帧是转正的图：上面三个点绿，左下两个红，右下两个蓝（转错了方向或镜像了，绿的到侧面，红的到右边）；按 OK 拍照，照片是整幅 1200×1600；关掉取景框几秒内相机关掉。QEMU 上 ✓（2026-12-17，`ONLY=` 单独跑三次，都过，后两次记下 `camera-pattern` 第一帧就是转正的图；mediad 列出 `internal/0`（后）和 `internal/1`（前），开后摄时是 1200×1600、从 NV12 1600×1200 转、朝向 6，关掉前 54、67、67 帧）；同一个镜像上 `^(HAL 宿主|相机|扫码|支付示例：(设备认证|付款码|系统扫码))` 的 7 个用例都过（「相机：系统取景框」也经 HAL 的相机；「支付示例：系统扫码」的两个码由 mediad 的 `--test-codes` 贴在 HAL 相机的帧上，第 4 次、第 1 次读出；HAL 宿主的用例照旧，进程 502 → 843）。第一次在 Yocto 里构建找到一个问题：phone-camerad 链接失败（`DSO missing from command line`）：`gbinder.cpp` 自己调 GLib，libgbinder 的 `.pc` 把 GLib 放在私有的依赖里，链接器不经 libgbinder 拿它的符号；CMake 和配方现在都明写 glib-2.0（构建的问题，没有单元测试，Yocto 的构建就是检查）。QEMU 上第一次跑自测没有找到别的问题。同一个镜像上的 `make yocto-servicepaths-test`（[17](17-app-sandbox.md) §5.8）第一次有 11 项失败，都是测试自己的：一项把 phone-hal-fakecamera 的组写反了（内核按号码排，phone-hal 在前）；十项只认默认镜像的相机：要 vivid、要 `libcamera:` 开头的名字、要助手在 video 组里、要 phone-mediad 的探针连不上 `camerad.sock`，替身只在第一个参数是 `--list` 时答（camerad 在前面加了 `--backend hal`），找替身也只认程序后面紧跟着 `--camera` 的；那一段结束时还停掉了这个镜像上本来在跑的 `phone-camerad.socket`。现在镜像里的脚本报出相机的后端（`sku.json` 的 `camera`，没写就是 libcamera）和装没装助手，宿主那边照它期待，替身认得前面的 `--backend`，那一段结束时把原来在跑的套接字再起来；默认镜像上的期待一项没变。改完以后又碰到测试里早就有的一个竞争：替身和它的实例在 mediad 等招呼 20 秒放弃时就结束，测试找到替身以后又扫一遍 `/proc`、调了四次 `systemctl` 才读助手的 seccomp 过滤器，慢的模拟器上两个进程那时已经没了，读到的是空的；后面查命名空间和 fd 3 的两项也是空对空，白白通过。现在先读两个进程的 `/proc`，再读 systemd 的属性，进程已经没了就写 `gone`，那几项失败而不是通过。最后一次（2026-12-17，重编镜像以后）204 项 PASS、84 项 INFO，没有 FAIL：HAL 的各项（`/dev/binderfs/hal` 是 `root:phone-hal` 0660，phone-hal 组外打不开，phone-hal-fakecamera 以自己的用户跑）；phone-mediad 以自己的用户经 `phone-camerad.socket` 的实例和真的 hal 助手列出 `hal:internal/0`、`hal:internal/1`；替身以 uid 9900、组 phone-hal 在自己的命名空间里起，过滤器比实例的多一个（6 对 5），卡住的被实例杀掉；之后经同一条路的 mediad 用例 9/9 都过，其中「相机：HAL 后端（模拟器）」走的是正式的路：系统的 phone-mediad、套接字的实例、phone-sandbox、hal 助手、binder、假的 provider。内核日志里 binder 反复报 `RLIMIT_NICE not set`（限速）：主线的 binder 收到双向调用时要把服务线程的 nice 调成调用者的，进程没有 `RLIMIT_NICE`、也没有 `CAP_SYS_NICE` 时一次也调不了，只报这一句；这里每个 binder 进程都这样（servicemanager 也是），优先级照旧。没有给 HAL 的单元加 `LimitNICE=`：那会让它们能提高自己的优先级。2026-12-18 起假的 provider 打开相机时先问相机回调的版本（`getInterfaceVersion`，经 binder 在 `open` 里同步地问，phone-camerad 那头 libgbinder 的线程答），不是 1 以上就不打开（`illegal_argument`），所以「相机：HAL 后端（模拟器）」端到端地走了回调的元事务：镜像里回调去掉答元事务的两行时这个用例失败（0/1，mediad 每次都记 `the camera did not open (1)`），放回去重新构建以后通过（1/1，第一帧就是转正的图，1200×1600 来自 NV12 1600×1200，54 帧以后关掉；之前同一份代码单独构建的镜像也 1/1）。**未上真机**。
  - 还缺（**未实现**）：真的 provider 只认它的 gralloc 分配的缓冲区，要经 `IAllocator` 分配、经 `IMapper` 映射，句柄的 ints 是厂商的（要真的厂商 BSP）；对焦（经请求的设置发 AF 触发）；假的 provider 的图里没有码：经 HAL 相机扫码时，码是 mediad 的 `--test-codes` 贴上去的，provider 自己画一个码要在 C++ 里编 QR（等主人定要不要）。
- **传感器的 HAL 桥**（2026-12-17，`halhost/src/sensorbridge.c`，配方 `phone-halhost` 里编；单元和 QEMU 上的用例同一天，wt-sensorhalqemu）：`phone-hal-sensors [--device <设备>] [--socket <套接字>]` 讲厂商的 AIDL `android.hardware.sensors.ISensors`（第 1 版是安卓 13 的；第 2 版和现在的，调用、`Event`、`SensorInfo` 都一样），在 `/run/phone-sensors/sensors.sock` 上答 §8.6.1 的协议。
  - FMQ 怎么过 libgbinder：ISensors 的读数不走 binder。Kario 这一头建两个快速消息队列（FMQ，同步读写的那种）：事件队列（256 个 `Event`）和唤醒锁队列（256 个 int），和安卓的传感器服务一样，`initialize` 里把它们的描述交给 HAL（AIDL 的 `MQDescriptor`：grantor、装着一个 memfd 的 `NativeHandle`、quantum、flags），之后两边在共享内存上读写，用 futex 的事件标志叫醒对方。所以 libgbinder 只要把描述写进 parcel：照它自己的 AIDL 写法（parcelable 套 parcelable，fd 是 ParcelFileDescriptor）一个个字段写。libgbinder 1.1.56 的 `GBinderFmq` 只能自己建队列，接不上对方建的，也不交出 fd，所以队列自己写（`fmq.c`：一块封住的 memfd，读写计数是字节数、不回绕，后面是环和事件标志字，排法和 libfmq 建的一样），两头（桥和假的 HAL）都用它，宿主机上测。没有 FMQ 的老版本（HIDL 的 sensors@1.0，读数经 binder 的 `poll()`）和 HIDL 的 2.x 都没做：讲 HIDL 要 libgbinder 的 hidl 协议和另一个 servicemanager，等有这样的 BSP 再说。
  - 队列里一个 `Event` 是 96 字节：NDK 后端的 `@FixedSize` 结构，时间 8、句柄 4、类型 4，联合的标签在 16，值从 24 起、按最大的成员 `AdditionalInfo` 占 72。HAL 只收 quantum 是这个大小的描述。
  - HAL 来了：建新的两个队列，`initialize`（交上自己的 `ISensorsCallback`，VINTF 稳定；动态传感器只记日志、不列），再 `getSensorsList`，这以后才接客户端：之前它们的连接停在 listen 的队列里，`hal/sensor` 不重连，也看不到没有传感器的列表。`initialize` 或列表失败就一秒后再试，越来越久，至多一分钟一次。HAL 走了：断开所有客户端、停读线程、关队列，下次来了重新 `initialize`（它让 HAL 关掉所有传感器，所以桥崩了重起也不会留着开着的传感器）。桥收到 SIGTERM 先关掉客户端开着的传感器。
  - 协议怎么对上：`list` 只列光线（`light`，lux）和距离（`proximity`，cm），不叫醒手机的排前面（`hal/sensor` 取第一个），同名的后一个加 ` #<句柄>`，`rate_max_hz` 由 `minDelay` 算；`start` 的速率成了 `batch(句柄, 1e9/rate_hz 纳秒, 0)`（夹在 `minDelay`、`maxDelay` 之间；不批量，Shell 要的是现在的读数），再 `activate`；几个客户端开同一个传感器时按最快的，最后一个关了或断开了才 `activate(false)`；HAL 拒绝就回 `start <名字>: the sensors HAL: …`，传感器照原样。读数（单个 float、是数、传感器开着）发给每个 `subscribe` 了的客户端；叫醒手机的传感器的读数处理完，在唤醒锁队列里写上个数、叫醒 HAL，它就放掉自己的唤醒锁。futex 不能 poll，所以读事件队列的是一个自己的线程，经管道交给主循环；HAL 乱写了计数，就丢掉队列里的、接着用。客户端不读、套接字写满了，就断开它，不等。套接字 0660，组是桥的进程的组（单元给的，见下）。
  - 假的传感器 HAL `phone-hal-fake-sensors`：在 HAL 宿主的 binder 上注册 `android.hardware.sensors.ISensors/default`，有光线（句柄 1，开着时按 `batch` 的速率 300、310 轮流报）和叫醒手机的距离（句柄 2，开时报一次 5 cm），照 HAL 的样子读 `initialize` 的两个描述、接上队列（计数清零）、写读数、叫醒桥；日志写桥报回来处理了几个叫醒手机的读数，或者一秒内（HAL 唤醒锁的超时）没报。
  - 单元（只在 QEMU 的镜像里）：`phone-hal-sensors.service`、`phone-hal-fake-sensors.service`，各用自己的用户（9815、9816），加进 phone-hal 组开 binder 节点，收紧和 HAL 宿主别的单元一样（[17](17-app-sandbox.md) §5.8）；桥的套接字在 systemd 建的运行目录 `/run/phone-sensors` 里（0750），0660，属于桥的组，Shell（root）连得上，读传感器的服务以后加进这个组。两个都还没有看门狗（`scripts/yocto-check.py` 的 `UNWATCHED`，和 HAL 宿主别的单元一样）。模拟器的两块板子（`sku/boards/qemuarm64.toml`、`qemuarm64-flip.toml`）写 `sensors = "hub"`：Shell 的光线传感器（自动亮度）和通话时的距离传感器经桥读假的 HAL，加速度计照旧是模拟的；6T 和参考机的板子不变（`make sku-check`，`tools/sku_test.py` 钉住）。所以 QEMU 上 Shell 的光线读数是假 HAL 的 300、310 lux，「自动亮度」用例在那里跳过（`require-lux` 要模拟的光线传感器，开发机上照跑）。
  - 测试：`make halhost` 的 `halhost/test/sensors_test.c`：队列（排法和 grantor 的偏移、写读、绕过环的末尾、满和空、对方乱写的计数、从描述接上、坏的描述；事件标志跨线程、跨进程（子进程只拿 fd 和 grantor）、超时）；parcel 新加的（int64、float、任意 String16 转 UTF-8，含代理对和落单的代理；parcelable 跳过新版本加的字段）；`Event` 的字节位置，`SensorInfo` 列表的往返和截断；协议对着进程里假的 HAL（照 `hal/sensor/hub.go` 发的请求：`subscribe`、`list` 的整行、`start`/`stop` 引起的 `batch`/`activate` 和速率、两个客户端、错的请求、HAL 拒绝、读数只发给订阅了的、断开就关掉它开的、过长的行、16 个客户端、HAL 走了全断开、不读的客户端被断开）；桥听的套接字是 0660，不管进程的 umask（2026-12-17 加的：以前的 umask 007 在 QEMU 上建出 0770）；AIDL 的两个元事务（2026-12-17 加的，wt-halaidlmeta）：`getInterfaceVersion` 是 `0x00ffffff`、`getInterfaceHash` 是 `0x00fffffe`（`FIRST_CALL_TRANSACTION` 加 `0xfffffe`、`0xfffffd`，system/tools/aidl 的 `transaction_ids.h`），答的是状态 0 加第 1 版、状态 0 加第 1 版的哈希，`0x00fffffd` 和 ISensors、回调自己的调用都不当元事务答。以前 `sensors.h` 自己定义的这两个都小了一：假的 HAL 在哈希的事务号上答版本，桥的回调对厂商的 HAL 也是这样。现在两个事务号只在 `halhost/src/aidl.h` 定义一次，HAL 宿主里无线电和传感器的服务、回调都经 `aidl_meta_reply` 答，phone-camerad 的相机回调也是（2026-12-18，见上面相机的测试）（旧代码上这个测试编不过，把旧的两个值放回 `aidl.h` 它就失败）；从事件队列到客户端的套接字、再回到唤醒锁队列的整条路（另一个线程读、HAL 乱写计数、管道满时停读线程、切开的记录）。旧代码上没有这些文件，编不过。libgbinder 那层（`sensorbridge.c`、`fakesensors.c`、`libkariohal` 新加的 `kario_hal_local`）只在构建机上对着 libgbinder 1.1.56、libglibutil 1.0.83 的源码和 GLib 2.80 的头文件编译过（`-O2 -Wall -Wextra`，没有警告），构建机没有 binder；它在 QEMU 上跑（下面）。
  - QEMU 上的用例「传感器 HAL（模拟器）」（[13](13-prototype.md)，`#part btbridge` 里紧跟着 HAL 宿主的用例）：自测的 `sensor-hal` 一步（`shell/sensorhal_headless.go`）照 `hal/sensor` 连桥、订阅、列出、开关传感器，看假 HAL 的日志；列出假 HAL 的光线和距离传感器，Shell 自己的光线传感器是桥的、读到 300 或 310 lux，开光线读到 300 和 310，开距离读到 5 cm、假 HAL 说桥报回处理了叫醒手机的读数，关掉距离假 HAL 的日志里有它的 `activate off`（光线不查：Shell 自己也开着它），SIGKILL 假 HAL 后 systemd 起的新进程由桥重新 `initialize`，又读到光线，Shell 的光线传感器也又读得到。单元测试对着假的桥（`shell/sensorhal_headless_test.go`：整个用例；读数不全、列表不对、没有 `off`、没报回或报晚了、没重新 `initialize`、Shell 的光线传感器不是桥的或读数不对时失败；没有桥时跳过），旧代码上没有这一步，都失败。QEMU 上（2026-12-17，和「HAL 宿主」一起 `ONLY=` 跑，两个虚拟机）三次都 ✓：经桥列出两个假传感器；光线 0.2–0.3 秒里读到 300 和 310 lux；距离读到 5 cm，读开始后 0.1 秒假 HAL 记下桥处理了 1 个叫醒手机的读数；关掉距离，假 HAL 马上记下 `Kario Fake Proximity off`；Shell 的光线传感器是 `hub:Kario Fake Light`，读到 300、310 lux；杀掉假 HAL 后（进程 480 → 827 这样）2.4–2.6 秒新进程 `initialized`，光线又读得到，Shell 的也是。`make yocto-servicepaths-test`：桥的目录 0750、套接字 0660，都是 phone-hal-sensors 的；root 和加进这个组的 nobody 经它拿到列表，组外的 nobody 被拒；两个单元的用户、组、沙箱、系统调用过滤器都对（第一次跑查出套接字是 0770：桥的 umask 不对，改了，`halhost/test/sensors_test.c` 钉住）。
  - 还缺（**未实现**）：沙箱（和相机的一样，沙箱里开不了 binder 节点）；Shell 以外读传感器的服务（加进桥的组）；真的传感器中枢要真的厂商 BSP（6T 的在 SLPI 后面，没有安卓的 HAL 在跑）；加速度计和计步（协议里还没有，§8.6.2）；动态传感器；直接通道（`registerDirectChannel`）；HIDL 的 HAL（比安卓 13 老的 BSP）；收到叫醒手机的读数到 Shell 读到它之间，桥自己不拿唤醒锁；两个单元的看门狗；假 HAL 的光线读数由自测设（现在只有 300、310，QEMU 上「自动亮度」用例因此跳过）。
- **声音的 HAL 后端**（2026-12-17，`halhost/src/audiohal.c`、`audiobridge.c`，[20](20-audio.md) §10 的「通话经厂商的音频 HAL」）：通话的路由经厂商的音频 HAL。讲 AIDL 的 `android.hardware.audio.core`（安卓 14 起的音频 HAL，第 1 版；以后的版本只在末尾加方法、加字段），不讲 HIDL 的 `IDevicesFactory`：HIDL 要 hwservicemanager 和 `/dev/hwbinder`，HAL 宿主只有 AIDL 的 servicemanager；安卓 13 和更早的 BSP 只有 HIDL 的音频 HAL（7.x），那要另做（**未实现**）。服务是 `android.hardware.audio.core.IModule/default`。一次通话照安卓的 AudioFlinger 做：先切模式（模块有 `ITelephony` 时先 `ITelephony.switchAudioMode`，再 `IModule.updateAudioMode`，都是 `IN_CALL`），再建两条设备到设备的 patch：Telephony Rx（`IN_TELEPHONY_RX`）到听筒（`OUT_SPEAKER_EARPIECE`）、扬声器（`OUT_SPEAKER`）或有线耳机（`OUT_HEADSET`，只认没有连接类型或 `analog` 的），麦克风（`IN_MICROPHONE`，插着耳机时 `IN_HEADSET`）到 Telephony Tx（`OUT_TELEPHONY_TX`）。端口从 `getAudioPorts` 找，只要静态的（有 profile 的；没有的是要 `connectExternalDevice` 的模板），每种取第一个。每个端口先 `setAudioPortConfig` 一份全空的配置，模块不接就把它建议的原样再发一次；换输出只改 Rx 那条 patch（`setAudioPatch` 带着它的 id）。音量经 `ITelephony.setTelecomConfig` 的 `voiceVolume`（0 到 1，大于 1 当 1），静音经 `IModule.setMicMute`。挂断照安卓的顺序：模式回 `NORMAL`，删两条 patch、端口的配置，取消静音。parcel 按 AIDL 的 NDK 后端排（parcelable 带长度，union 是 tag 加值，`@nullable` 前面一个 0 或 1）；`getAudioPorts` 的回答读到底，读不懂就报错。
  - 桥 `phone-hal-audio [--device /dev/binderfs/hal] [--socket /run/phone/hal-audio.sock]`（C，用 libkariohal）找这个服务，在套接字上讲 wire RPC：`call`（`in_call`；`output` 是 `earpiece`、`speaker`、`wired`；`muted`；`volume` 0 到 1，不给就不改）、`state`（服务在不在、来了几次走了几次、现在的路由、上一次的错）。错误说出是哪一步、哪个端口（如 `setAudioPatch Telephony Rx (IN_TELEPHONY_RX) to earpiece (OUT_SPEAKER_EARPIECE): the HAL raised an exception`）。HAL 服务死了，桥丢掉它的 patch 和配置的 id；服务回来时把要的路由整个再设一遍。
  - phone-audiod 这一头（`audio/ucm/hal.go`）：`--hal-call` 给了，`ucm.Router` 每次变化把通不通、输出、静音和这个输出的通话音量交给桥（见 [20](20-audio.md) §10）。
  - 测试：`halhost/test/audiohal_test.c`（`make halhost`）对着一个假的模块（逐字节核对请求，没读完、读过头都算错；只接 48 kHz 的配置，逼出「照建议再发」）：几个请求的字节排法、读端口（每一种截断都报错）、整个通话的调用顺序（听筒、扬声器、静音、音量、超过 1 的音量、挂断）、patch 失败以后下一次接着设、HAL 重启（新的 id）、挂断时模式切不回去、没有 `ITelephony`、只有媒体端口的模块、耳机只有模板、模块不接配置、静态的耳机接口、只有 Telephony Rx。Go 这一头：`audio/ucm/hal_test.go`（假的 HAL：时机、输出、音量、静音、保持、失败重发、audiod 重启；`HALBridge` 对着假的桥核对发出去的那一行）、`programs/audiod/hal_test.go`（`--hal-call` 的参数；telephonyd 的通话经 audiod 到假的桥）。旧代码上没有这些，都编不过或失败。libgbinder 那层（`audiobridge.c`）当时只对着 libgbinder 1.1.56 的头文件做了编译检查（`-fsyntax-only`）；2026-12-17 起在 QEMU 上对着假的音频 HAL 跑（下面）。
  - 假的音频 HAL `phone-hal-fake-audio [设备]`（C，`halhost/src/halfakeaudio.c`，2026-12-17，只在 QEMU 的镜像里）：经 libgbinder 在 HAL 宿主的 binder 上注册 `android.hardware.audio.core.IModule/default`，`getTelephony` 交出它的 `ITelephony`。模块本身就是单元测试的假模块（`halhost/src/fakeaudio.c`，端口表只此一份）：一台手机的静态端口（Telephony Rx 和 Tx、内置麦克风、听筒、扬声器、有线耳机和它的麦克风；USB 只有模板），接端口的配置、建删 patch、答 `getAudioPatches` 和 `getAudioPortConfigs`、切模式、静音、通话音量。每个调用记一行日志，改了路由的调用后再记一行路由，如 `route: module in call, telephony in call, Telephony Rx -> Speaker, Built-In Mic -> Telephony Tx, 4 configs, mic muted, voice volume 0.40`，自测读的就是这一行。
  - 单元（只在 QEMU 的镜像里，phone-halhost 的配方）：`phone-hal-audio.service`、`phone-hal-fake-audio.service`，各用自己的用户（9818、9819，组同名同号），加进 phone-hal 组开 binder 节点，加固和 HAL 宿主别的单元一样（[17](17-app-sandbox.md) §5.8）；都还没有看门狗。桥的套接字在 systemd 建的运行目录 `/run/phone/hal-audio` 里，目录 0750、套接字 0660，都属于桥自己的组 phone-hal-audio，`phone-halhost-tmpfiles.conf` 从原来的路径 `/run/phone/hal-audio.sock` 链过去。phone-audiod 加进 phone-hal-audio 组，不是 phone-hal：phone-hal 开 HAL 宿主的 binder 节点，进了它就调得了每一个厂商 HAL，audiod 只要这一个套接字。
  - 板子的接线：板子写 `call_route = "hal"`（`tools/sku.py`；只给没有声卡要设的板子，有 `[audio]` 时报错），`make sku` 给 phone-sku 写 `audiod-hal.conf`、kas 的覆盖设 `PHONE_SKU_AUDIOD_HAL`，phone-sku 把它装成 `phone-audiod.service.d/hal-call.conf`：共用单元的命令加上 `--hal-call /run/phone/hal-audio.sock`、加组 phone-hal-audio，并拉进 phone-halhost。模拟器的两块板子写了；6T 和参考机不变，照旧 UCM（`tools/sku_test.py` 钉住）。没有声卡要设时 audiod 只建 HAL 的路由（`ucm.Router` 没有 `Tool`），模拟器上模拟的对方声音照旧由 audiod 放。有声卡又要经 HAL 打电话的板子，要在它机器的 audiod drop-in 里自己加 `--hal-call`（还没有一块这样）。
  - 桥在通话中重启：新的桥等模块在了（或第一个 `call` 来了），先读 HAL 里有什么（`getAudioPorts`、`getAudioPortConfigs`、`getAudioPatches`），接过上一个桥留下的通话：Telephony Rx 到听筒、扬声器或耳机的第一条 patch，麦克风到 Telephony Tx 的第一条，连同它们的配置；删掉别的碰到 Telephony Rx、Tx 的 patch 和没有 patch 用的通话端口的配置，媒体的不碰；模式和静音当作不知道，下一次 `call` 再说一遍。日志里一行说留了、删了什么（如 `take-over: kept patch 1 from Telephony Rx to Speaker; reset config 101 of the Earpiece`）。audiod 那头（`ucm.HALBridge.Watch`）一直连着桥的套接字，每次连上（启动时、桥重启以后）就把现在的通话再交一遍（`Router.HALBack`）。
  - 这一步加的测试（2026-12-17）：`audiohal_test.c` 的 `test_take_over`（扬声器上的通话，桥重启后接过两条 patch、删掉多余的配置、再说一遍模式静音音量，换听筒还用那条 patch；耳机上的通话接过后挂断；只在模块到时接一次；媒体的 patch 留着，别的碰通话端口的删掉；读 patch 失败下次再来）、`test_read_lists`（配置和 patch 的读法：截断、太多、null 的数组）、`test_route_line`（路由那一行）；Go 的 `audio/ucm` 的 `TestHALBack`（连上后再发）、`TestHALBridgeWatch`、`TestHALNoCard`（没有声卡），`programs/audiod` 的 `TestHALBridgeRestart`（通话中换了一个桥，新的桥收到静音的扬声器通话、再收到挂断）。旧代码上：C 的编不过（没有接管和读的函数），换成什么都不做的桩以后接管的测试失败；Go 的也编不过（没有 `Watch`、`HALBack`），换成什么都不做的桩以后都失败（新的桥收不到通话）。
  - QEMU 上的用例「声音 HAL（模拟器）」（[13](13-prototype.md)，`#part btbridge` 里紧跟着传感器 HAL 的用例）：自测的 `audio-hal` 一步（`shell/audiohal_headless.go`）自己起一个 `phone-audiod --hal-call`（系统的 audiod 在自测时不起），它跟着自测的 telephonyd；模拟的来电接起后假 HAL 里通话走听筒，开免提走扬声器，电话的 `m` 静音、调扬声器的通话音量到 0.4，每一步都在假 HAL 的路由那一行里查（只认它现在这个进程的）；SIGKILL 假 HAL，systemd 起新进程，桥看到模块回来、把通话整个再设上；SIGKILL `phone-hal-audio`，新的桥在日志里说接过了什么，audiod 又连上它，假 HAL 的路由还是那样；挂断后假 HAL 回到没有通话。单元测试对着假的桥和假的日志（`shell/audiohal_headless_test.go`：整个用例；路由不对、桥没再设、没接管、audiod 没再连上、连不上、模块不在时失败；没有桥时跳过；`TestHALRouteLineIsTheFakes` 拿 `audiohal_test.c` 钉住的路由行来解析，两边的格式只此一份）。QEMU 上（2026-12-17，和「HAL 宿主」「传感器 HAL」一起 `ONLY=` 跑，两个虚拟机）三次都 ✓，第一次构建、第一次跑就过，经 binder 没有找到要改的：听筒、扬声器、静音、音量 0.40 一步步到假 HAL；杀掉假 HAL（进程 483 → 894 这样）2.0–2.3 秒后桥说模块回来，路由整个再设上；杀掉桥（480 → 919 这样），新的桥记下 `take-over: kept patch 1 from Telephony Rx (IN_TELEPHONY_RX) to speaker (OUT_SPEAKER); kept patch 2 from microphone (IN_MICROPHONE) to Telephony Tx (OUT_TELEPHONY_TX)`，audiod 又连上，2.0–2.6 秒后假 HAL 里还是那个通话；挂断后没有 patch、没有配置。看得到的一点：换到扬声器以后听筒的端口配置还留着（5 个配置），挂断时才删；每个端口至多一份，不会越积越多。`make yocto-servicepaths-test` 也过（[17](17-app-sandbox.md) §5.8）。
  - 还缺（**未实现**）：通话时 audiod 自己的声音（回铃音、提示音）还走媒体的设置，要经 HAL 开输出流；插拔的外接设备（`connectExternalDevice`，USB、蓝牙）；有声卡的板子的 drop-in；看门狗；HIDL 的音频 HAL（安卓 13 和更早）；接真的 HAL 要真的厂商 BSP；**未上真机**。
- **蓝牙的桥** `phone-btbridge`（kario-system 的一个程序）：`phone-btbridge [--setup <名字>] [--vhci /dev/vhci] [--run-dir /run/phone] <厂商的设备>`。先起芯片（`--setup`，按名字挑：厂商的固件、补丁、地址放在这里；现在有 `none` 和只发 HCI_Reset、看芯片答不答的 `reset`），再让 VHCI 建控制器（打开 `/dev/vhci` 后头一次写 `ff 00`；一秒内不写，内核自己建一个），从这时起 BlueZ 看得见它；之后包原样两头过：VHCI 一次读写一个整包，厂商设备的字节流按 H4 拆开、拼齐（照内核 hci_h4 读包头的办法）。终端设备先设成原始模式。厂商的流错了位（该是包类型的地方不是，H4 没有找下一个包的标记）或哪一头出错，它带着原因退出：`/dev/vhci` 一关控制器就没了，单元再起它就从起芯片重来。VHCI 一次最多收 1028 字节（`HCI_MAX_FRAME_SIZE`，连类型字节），芯片发来的数据多于 1023 字节的 ACL、ISO 包过不去，它也报错退出。宿主机上用 socketpair 测（厂商那头是字节流，VHCI 那头是一次一包的 `SOCK_SEQPACKET`）；没有板子用它，镜像里只多一个名字。
- **Shell 认得桥过去的控制器**：hci_vhci 建的控制器都在 `/sys/devices/virtual/bluetooth` 下，自测的虚拟对端（btvirt 的控制器）也是。控制器是芯片的这段时间里，桥在运行目录里写 `btbridge/hci<N>`（默认 `/run/phone/btbridge/hci<N>`，经 `statefile` 整个写，内容是厂商的设备），Shell 把这个控制器当作手机自己的（`shell/radio_bluez.go` 的 `btVirtual`）：选它作手机的适配器，先于 btvirt 的控制器；要虚拟对端的自测用例在它旁边跳过，写着 `needs bt-peer: the phone's adapter hciN (phone-btbridge's, of <设备>) is a controller of its own`。桥结束时（出错退出，或者单元停它的 SIGTERM、SIGINT、SIGHUP）删掉这个文件；写不了时照样桥接、日志里说一句（蓝牙照常，只是自测会把它当虚拟的）。被 SIGKILL 杀掉时文件留下（`/run` 每次开机清空），最坏让自测把要虚拟对端的用例跳过。不用 HCI 命令给控制器做记号：BlueZ 上电时把自己的名字写进控制器（`Write Local Name`），芯片原来的名字就没了；厂商号是芯片答 `Read Local Version Information` 的，只读，改它就得改芯片的回答、骗 BlueZ 和内核；两样都不在 sysfs 里，Shell 只能经 mgmt 套接字读。文件给的是 VHCI 答的那个序号，BlueZ 看见控制器以前就有，不用芯片多答一条命令。单元测试：桥这头（`programs/btbridge`：建好控制器以后才写、桥结束和 SIGTERM 以后删掉、写不了照样桥接）和 Shell 这头（`shell/radio_bluez_test.go` 的假 sysfs：btvirt 的 hci0、hci1 先建，桥的 hci2 还是手机的适配器，不给虚拟对端）。

#### 8.10.5 厂商内核怎么构建

- **配方在私有 BSP 层里**（§8.2）：`SRC_URI` 是厂商内核源码在我们私有仓库里的镜像，`SRCREV` 写全 40 位提交（厂商交来的那一版：照交付的源码用，不换基线，只加我们的片段和补丁）；`require` 本仓库的 `phone-kernel.inc`；`inherit kernel kernel-yocto`（像 kario-bsp 的 `linux-sdm845`），厂商的 defconfig 和我们的片段由 kernel-yocto 合起来；`phone-kernel.inc` 的 `do_phone_kernel_contract` 对 `${B}/.config` 跑 `kernel-contract.py check --tier 2`（配方写 `PHONE_KERNEL_TIER = "2"`，§8.10.2），也核对配方每个片段的每一项都落下了（§8.10.2；厂商的老内核根本没有的项，第 2 档只是警告；内核没有 fbcon 的，像 gki_defconfig 那样，拿掉 fbcon 的片段 `phone-console.cfg`）。草稿（没构建过；照它写、构建过的是安卓通用内核的模拟器的 `linux-ack_5.10.bb`，公开的源码、GCC，§8.10.7）：

```
# A private BSP layer's kernel recipe: a sketch, not built yet
SRC_URI = "git://<the private mirror of the vendor's tree>;protocol=ssh;nobranch=1;name=machine"
SRCREV_machine = "<the delivered commit, all 40 hex digits>"
require recipes-kernel/linux/phone-kernel.inc
PHONE_KERNEL_TIER = "2"
# Without fbcon (gki_defconfig's), none of phone-console.cfg can land.
SRC_URI:remove = "file://phone-console.cfg"
SRC_URI += "file://<vendor>-gki.cfg file://phone-<product>.cfg"
KBUILD_DEFCONFIG = "gki_defconfig"
KCONFIG_MODE = "alldefconfig"
TOOLCHAIN = "clang"
inherit kernel kernel-yocto
```

- **工具链**：GKI 的内核要 clang（android12-5.10 的 gki_defconfig 开着 `LTO_CLANG_FULL`、`CFI_CLANG`、`SHADOW_CALL_STACK`）。用 oe-core 自带的 clang（我们钉的 oe-core `wrynose` 分支里有 `meta/recipes-devtools/clang`），配方写 `TOOLCHAIN = "clang"`，不用厂商预编译的工具链；只有闭源的 `.ko`（最后的退路，§8.3）才要对上厂商编它时的 clang 版本。这个 clang 编不编得过这棵树**未验证**（构建机的 sstate 里没有 clang，从源码编它要很久）。安卓通用内核的模拟器（§8.10.7）用 oe-core 默认的 GCC 15.3 编 android12-5.10，编得过、开得了机（2026-12-11）：上面三项都依赖 clang，Kconfig 一声不响地丢掉，那个内核没有 LTO、控制流完整性（CFI）和影子调用栈（SCS），别的照常。契约不查这三项（GCC 编的也满足），产品的内核还是该用 clang 编。
- **模块**：厂商的模块（内核树里的，和单独给源码的，后者用 `inherit phone-module` 对着这个内核编）在构建时用我们的密钥签（§8.3、§8.7.2）；密钥不交给厂商，lockdown 下没签的加载不了。给树外编的和只有二进制的 `.ko` 签名的是 `phone-module.bbclass`（§8.7.2；QEMU 的内核上构建过，厂商内核上**未验证**）。
- **GPL**：开发期间厂商的源码照保密协议只放在私有仓库里；产品发货时按 GPL-2.0 给我们分发的那个内核的对应源码（厂商的树、我们的片段和补丁、编进内核的和 GPL 的模块；§8.5 的「GPL 的源码」一行：`make product` 给 6T 的内核收齐了，厂商的内核**没试过**，还没有）。
- **基于 GKI 的有什么不同**：
  - 厂商的树是安卓通用内核（ACK）的某个提交加厂商的补丁，配置是 `gki_defconfig` 加厂商的片段；厂商的驱动多是单独的模块，安卓把它们装在 `vendor_boot`、`vendor_dlkm` 分区（GKI 自己的模块在 `system_dlkm`）。
  - Kario 不用 Google 编好的 GKI 内核和启动镜像，也不用这些安卓分区：内核和所有模块都从源码编，早要的模块进我们的 initramfs，别的进系统槽的 `/lib/modules`（[43](43-phone-partitions.md)），都用我们的密钥签。
  - KMI 是 GKI 给厂商的保证：模块不重编就能装到同一分支更新的 GKI 内核上。我们从源码编所有模块，KMI 就不要紧；只有闭源的 `.ko` 靠它，而我们的片段会改 KMI 里结构体的布局：比如 android12-5.10 没开模块签名，打开 `CONFIG_MODULE_SIG` 会给 `struct module` 加一个字段，按 `MODVERSIONS` 核对时厂商对着 GKI 编的二进制模块就加载不了（**未验证**：安卓通用内核的模拟器从源码编所有模块，核对不了，要一个对着 Google 的 GKI 内核编的二进制模块）。所以 GKI 的芯片上更要模块的源码（采购合同，§8.3）。
  - gki_defconfig 里 Kario 要而没开的（§8.10.2）：`FHANDLE`、`DEVTMPFS`、`PID_NS`、SysV IPC（没有它 Kconfig 丢掉 `IPC_NS`）、nftables（5.17 以前连同计数器，6.2 以前连同对象引用）、squashfs、nbd、`VT`、lockdown、AF_ALG 的 AEAD（iwd 的 TLS 用 AES-GCM，`phone-radio.cfg`），5.10 上还有模块签名，6.12 以前还有 Landlock，都由 `phone-kernel.inc` 带的片段打开（Landlock 要 5.13 起的内核才有；`phone-platform.cfg` 的 nftables 把 GKI 为 iptables 编进内核的 conntrack 和 NAT 改成模块，Kario 不用 iptables）；它开着而 Kario 要关的：静态 usermode helper（路径是空的，内核什么模块也加载不了），也由 `phone-platform.cfg` 关掉。
  - 编进内核的命令行：android12-5.10 的 gki_defconfig 有 `CONFIG_CMDLINE`（`CMDLINE_EXTEND`，引导程序的命令行接在后面），里面的 `cgroup_disable=pressure` 让应用的组没有 `memory.pressure`（`psi`），`cgroup.memory=nokmem` 让应用让内核分配的内存不算进它的上限（`cgroup-kmem`）。厂商给 Kario 编的内核在自己的片段里重写 `CONFIG_CMDLINE`，去掉这两项、别的照旧（`yocto/meta-phone-gkitest` 的 `gki-android12-5.10.cfg` 就这样写）；不去掉契约报这两项（第 2 档是警告）。别的 GKI 分支的命令行没核对过；Kario 不用的：binder（HAL 宿主进程以外）、ashmem、厂商钩子。GKI 开着 SELinux；Kario 不加载 SELinux 策略（访问控制用 Landlock），没有策略时 SELinux 不拦什么（**未验证**）。

#### 8.10.6 还没做的

- `kario-qcom` 的内核没用这一版编译过：`do_phone_kernel_contract` 在构建机上配置出来跑过（2026-12-24，作业 wt-hardeningqcom-1d4c6192b1，`make kernel-contract CONFIGURE=1 SKU=kario-t9-sd662-2g`），带上 `phone-hardening.cfg`、要了 `hardening`，第 1 档、0 个错误，加固的各项没有警告，只剩以前就有的一条 camera-buffers（没有 DMA-BUF 堆；2026-12-25 起 `phone-qcom.cfg` 带上了堆，配置出来 0 个错误、0 条警告，§8.10.8 步骤 3）；编译和上板子**未验证**。6T 的构建过了：构建机上 2026-12-12、2026-12-13 的构建都跑了这个任务，第 1 档满足、没有警告（见本节开头的状态）。
- 片段的值（§8.10.2）：kario-bsp 钉在 pin-21a0a4f 的 `kario-qcm6490` 构建带它跑过了（2026-12-16，构建机上的九宫格：`do_phone_kernel_contract` 和 `tools/kernel-contract.py built` 都是 tier 1、0 个错误、6 个加固方面的警告：usercopy、yama、kcore、kexec、shadow-call-stack、init-on-alloc）；kario-bsp 的 `do_phone_kconfig` 可以去掉（kario-bsp 的事）。
- 厂商内核上救援模式的屏：fbcon 要显示驱动的 fbdev 模拟，gki_defconfig 没开，公共片段也没开（厂商的显示驱动未必支持）；第 2 档上只报 `rescue-screen` 的警告（**未实现**），这样的内核的配方拿掉 fbcon 的 `phone-console.cfg`（§8.10.2）。
- 安卓通用内核的模拟器（§8.10.7）的下一步：android13-5.15 起的分支、clang 编的 GKI 内核、对着 Google 的 GKI 内核编的二进制模块（KMI），都**未实现**；进不进夜里的整套等负责人定。
- 蓝牙的桥（`phone-btbridge`）在 QEMU 上（QEMU 的内核有 `BT_HCIVHCI`）：BlueZ 的模拟器 `btvirt -S`（镜像里 bluez5-noinst-tools 带的）在伪终端上扮讲 H4 的芯片，BR/EDR 加 LE，答 BlueZ 上电时发的命令（Reset、Read Local Version、Features、BD_ADDR、Buffer Size……）；`phone-btbridge --setup reset /dev/pts/N` 把它交给 BlueZ。自测的 `bt-bridge on|off`（`shell/bt_headless.go`）起停两者，等到桥写下 hciK、BlueZ 给它上电（AutoEnable 没上电时这一步经 D-Bus 设 `Powered`：镜像里没有 `bluetoothctl`，BlueZ 不带 readline）、Shell 把它当作手机的适配器；停了以后等到控制器没了、手机的适配器又是 btvirt 的虚拟控制器。用例「蓝牙桥接的控制器（模拟器）」（[13](13-prototype.md)）在 QEMU 上通过 ✓（2026-12-12：hci2 由 BlueZ 自己上电，设置 › 蓝牙里关了再开的是它）。下一步：经 libgbinder 接 `IBluetoothHci` 的来源等 HAL 宿主进程（**未实现**）。
- §8.10.4 每一类的后端（**未实现**；多数接真的 HAL 要真的厂商 BSP）。HAL 宿主进程有了第一步（QEMU 上的 binder、servicemanager、libgbinder、客户端库和假的 HAL 服务），下一步是沙箱容器（**未实现**），再下来是用它的后端：基带的 `IRadio`（telephonyd 这一头的 `android-radio` 做了第一步，下一步是 HAL 宿主里的 radio relay，§8.9.1）、相机、传感器（桥 `phone-hal-sensors` 做了第一步，下一步是单元和 QEMU 上对着假的传感器 HAL 的用例）、声音（经音频 HAL 的通话路由在 QEMU 上对着假的音频 HAL 跑过，2026-12-17，§8.10.4 的「声音的 HAL 后端」；下一步要真的厂商 BSP，安卓 13 和更早的要 HIDL）、蓝牙的 `IBluetoothHci`。HAL 宿主进程有了第一步（QEMU 上的 binder、servicemanager、libgbinder、客户端库和假的 HAL 服务），下一步是沙箱容器（**未实现**），再下来是用它的后端：基带的 `IRadio`（telephonyd 这一头的 `android-radio` 做了第一步，下一步是 HAL 宿主里的 radio relay，§8.9.1）、相机、传感器（桥 `phone-hal-sensors` 在 QEMU 上对着假的传感器 HAL 跑过，下一步要真的厂商 BSP）、声音、蓝牙的 `IBluetoothHci`。
- 加固的底线（§8.10.8）：模拟器上做了第 1 步（2026-12-14）和第 2 步（2026-12-15：在 QEMU 上量代价，分配时清零量不出，加进了模拟器的内核）；负责人没选，按 A，2026-12-19 起 QCM6490 参考机的内核也带这个片段（第 3 步的那一半，构建里契约 0 个错误，**未上真机**），四个 sysctl 进了每部手机的镜像。2026-12-24 起 6T 的内核也带（第 3 步的另一半，kario-bsp `pin-da596a0`：契约从 4 条警告变成 0 个错误、0 条警告，每一行都成立；**未上真机**），带片段的内核上 `kexec_file_load` 不再能不顾 lockdown 启动没签名的内核；2026-12-24 起 kario-qcom 两块开发板的 linux-yocto（arm64 的 defconfig）也带（**未上真机**），Kario 自己的内核上那个口子都堵上了。剩下的是手机上的检查和测量（6T 上 [47](47-6t-checklist-part1.md) §14.12，分配时清零的代价在内；QCM6490 有了板子 [46](46-qcm6490-checklist.md) §4.5）和第 4 步（第 2 档）。

#### 8.10.7 安卓通用内核的模拟器（`make yocto-gki-test`，2026-12-11）

> 状态：构建、契约和 QEMU 的整套开机自测在构建机上 ✓（2026-12-12：373 个用例过了 372 个，没过的单独重跑通过）。2026-12-14 带着片段每个值的检查（§8.10.2）重新构建，检查满足（下面）；之后的自测两次、单独跑也一样，都卡在「内存不足（真的内存压力）」上，这个用例是那次以后加的，第一次在 5.10 上跑。2026-12-15 查明是这个用例的 `mem-press` 把组推到了回收不下来的地方，改了它（下面「找出来、改了的」最后一项）：改后这个用例单独跑 5.10 上 5 次、主线上 5 次都通过，`apps` 部分两边都通过（52 个过了 52 个，相机那个跳过）；整套没有再跑。它不在夜里的整套里（负责人的问题）。

- **是什么**：测试层 `yocto/meta-phone-gkitest`（像 `meta-phone-webtest`，只有 `yocto/kas/phone-qemuarm64-gki.yml` 把它加进来）的 `linux-ack_5.10.bb` 是安卓通用内核 `android12-5.10` 的 0beac9c（5.10.272，2026-12-11 的分支头），照 §8.10.5 厂商配方的样子写：`require phone-kernel.inc`、`PHONE_KERNEL_TIER = "2"`、`KBUILD_DEFCONFIG = "gki_defconfig"`、`inherit kernel kernel-yocto`。配置是 gki_defconfig 加 `phone-kernel.inc` 给每个内核的片段（fbcon 的 `phone-console.cfg` 除外：gki_defconfig 没有 fbcon，§8.10.2），再加只给它的两个：`gki-qemu.cfg`（QEMU virt 要的 virtio 驱动和 xHCI，vivid 在 5.10 上要的 `FB`，不要调试信息）、`gki-android12-5.10.cfg`（编进内核的命令行去掉 `cgroup_disable=pressure` 和 `cgroup.memory=nokmem`，§8.10.5）；一个补丁原样搬来 android13-5.15 的 virtio 声卡驱动（5.13 才有，模拟器的声卡用它）。镜像的用户态和主线的模拟器一样，只换内核。`make yocto-gki-test` 构建这个镜像，再跑 QEMU 的整套开机自测（`yocto-selftest`）：§7.5 的降级在非主线内核上真的跑。构建和自测在同一次运行里：构建目录是共用的，别人在两者之间的一次 bitbake 会换掉 deploy 里的内核。
- **契约**：构建里的 `do_phone_kernel_contract` 对真的 `.config` 跑第 2 档：没有错，4 个警告（`landlock`、`cgroup-kill`、`camera-buffers`、`rescue-screen`；2026-12-11）。
  - 这个任务也拿配方片段的每个值核对 `.config` 以后（§8.10.2），它在这里第一次跑（2026-12-14，`make kernel-contract CONFIGURE=1`，作业 wt-gkifragments-105296c93d）停在 3 个错误上，都是 fbcon 的，gki_defconfig 没开 fbcon：`FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER=y`（`phone-console.cfg`；`depends on FB [=y]=y && FRAMEBUFFER_CONSOLE [=n] && DUMMY_CONSOLE [=y]`）、`FONTS=y`（`depends on FRAMEBUFFER_CONSOLE [=n] || STI_CONSOLE [=n]`）、`FONT_TER16x32=y`（`depends on FRAMEBUFFER_CONSOLE [=n] && …`），后两个当时在 `phone-rescue.cfg`。
  - 模拟器照旧没有 fbcon，厂商的 GKI 内核也可以没有（下面的 `rescue-screen`），它的测试（`make yocto-gki-test`，就是自测）也用不着：救援模式的屏有自己的 QEMU 测试（`make yocto-rescue-test`）。所以字体那几行挪到了 `phone-console.cfg`，配方把这个片段拿掉（`SRC_URI:remove`，§8.10.2）。`.config` 和旧片段合出来的一字不差（sha256 相同）：8x16 的字体照样编进内核，`phone-camera.cfg` 的 vivid 选了它。
  - 这样构建过（2026-12-14，作业 wt-gkifragments-1fbc039f92，自己的构建目录）：任务查了 21 个片段，0 个错误、5 条警告（§8.10.3 的例子），`make kernel-contract` 也一样（退出 0）。
  - 片段设了而 5.10 根本没有的（第 2 档算警告），只一项：`SECURITY_LANDLOCK=y`（`phone-platform.cfg`）。Landlock 5.13 才有，应用的文件只靠 uid 保护，USB 文件共享的助手只靠它的 seccomp 层（`fd-only`）。契约的 `missing landlock` 和 Shell 开机时的探测（`missing [landlock]`）说的是同一件事：下面的降级。
- **自测**：每台虚拟机停在它的第一个失败处，所以每次跑的用例数不一样。前五次是 252 个过了 248 个、326 个过了 325 个、352 个过了 351 个、377 个过了 376 个（这两次剩下的都是 USB 文件共享，下面）、370 个过了 369 个（剩下 USB 文件传输，下面），下面的都改了以后（2026-12-12）373 个过了 372 个：没过的「家长远程管理」的日志被后来的作业盖掉了，单独重跑时它和家长的另外四个用例都通过。「内核特性（Android 通用内核 5.10）」通过：开机时的探测恰好缺 `landlock`、`cgroup-kill` 退而求其次（`PHONE-KERNEL: missing [landlock], fallback [cgroup-kill]`）；主线的「内核特性」跳过（`require-linux 6.12`）；镜像里的模块都加载了（`PHONE-MODULES`）。
  - 2026-12-14 镜像带上面改过的片段重新构建（内核的 `.config` 和以前一字不差），跑了两次（作业 wt-gkifragments-1fbc039f92、-737db3041e）：278 个过了 278 个，一台机器到时被掐掉；然后 190 个过了 188 个，一台被掐掉。第二次没过的两个在第一次、同一个镜像上都过了：「电话：呼叫等待的开关」（再打开以后设置还写着关）、「USB 文件传输（MTP）在模拟器上」（一个文件刚传过去，`mtp-detect` 就找不到设备）。
  - 第一次被掐掉的那台卡在「内存不足（真的内存压力）」上（2026-12-12 加的，主线的 QEMU 上过了，[13](13-prototype.md)），单独跑这个用例（`ONLY=`）也一样：`mem-press` 给 Shell 的组设上 `memory.high` 以后，Shell 和组里的应用一直是 D 状态，或者被限速（`mem_cgroup_handle_over_high`），或者等着从磁盘读回一页（`filemap_fault`），自测 8 分钟没写一行。是用例的问题，2026-12-15 查明、改了（下面「找出来、改了的」最后一项）。第二次被掐掉的那台没留下日志（单独跑那个用例时盖掉了）。每台机器停在第一个失败处，所以这两次不是每个用例都跑到了：`apps` 部分剩下的和 `media` 部分两次都没跑到。
- **找出来、改了的**（每一项都有在旧代码上失败的测试；前两项是构建以前读 gki_defconfig 看出来的，其余的是跑出来的）：
  - gki_defconfig 既没有 SysV IPC 也没有 POSIX 消息队列，Kconfig 一声不响地丢掉 `IPC_NS`，Shell 一个应用也不启动（`missing namespaces`）：`phone-platform.cfg` 打开 `SYSVIPC`，契约把它算作必须有的（§8.10.2）。
  - gki_defconfig 开着静态 usermode helper、路径是空的：内核什么模块也加载不了，nftables 的规则要的 conntrack、NAT 模块永远不来，`traffic`、`hotspot` 都没有：`phone-platform.cfg` 关掉它，契约查。
  - 5.10 的 nftables 计数器和对象引用是单独的选项（`NFT_COUNTER`、`NFT_OBJREF`，5.17、6.2 起编进了 nf_tables），gki_defconfig 没开：开机时 Shell 建好按应用的表（那时还没有应用的 uid），以后每次替换规则都失败（`netlink receive: no such file or directory`），后台数据、开发者模式的端口转发、保活三个用例失败。`phone-nft-counter.cfg`、`phone-nft-objref.cfg` 由 `phone-kernel.inc` 只加给更早的内核（`PHONE_KERNEL_BEFORE`：后来的内核没有这两个选项，而 kario-bsp 的 `linux-sdm845` 要每个片段的每一项都在 `.config` 里），契约缺它们时报 `traffic`。缺它们的内核上 Shell 以前不会干净地报 `traffic: off`，而是每次替换都失败；2026-12-12 起开机时探测一次（一个事务里建一个具名计数器和一条往里计数的规则，在自己的临时表里，同一个事务删掉），内核拒绝时只关掉按应用的部分、报 `traffic` 缺失，以后不再替换按应用的规则，不用计数器的链（数据线、移动数据的切断、热点、VPN 的阻止）照样有（[17](17-app-sandbox.md) §1；单元测试 ✓，去掉这两个片段的模拟器上**未验证**）。
  - iwd 的 TLS 没有 AES-GCM：gki_defconfig 没开 AF_ALG 的 AEAD（`CRYPTO_USER_API_AEAD`），iwd 的 TLS（ell）报「AEAD cipher algorithm not supported by the kernel」、只提 CBC 的密码套件，只接受 AEAD 套件的 RADIUS 服务器就连不上：`phone-radio.cfg` 打开它（AES-GCM 本身 gki_defconfig 有），契约缺时报 `wifi-aead`（§8.10.3）。改后不再报；ell 自己把 CBC 套件排在 GCM 前面，自测的 hostapd 照客户端的偏好选，所以照样协商到 `TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA`；让 hostapd 只给 AES-GCM 套件（一次性的实验，没进自测，2026-12-12）就协商到 `TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384`，PEAP、TTLS 都连上（没开 AEAD 的内核上没跑这个实验）。
  - 企业 Wi-Fi（802.1X）在 5.10 上连不上，iwd 回 `bad_certificate`（「Linking certificate 2 / 2 failed」）：自测生成的服务器证书没写颁发者的密钥标识（AKID），Go 拿 CA 的模板签名，模板里没有 CA 的密钥标识（Go 只在生成的证书里填）。iwd 的 TLS（ell）在内核的密钥环里核对证书链，5.17 以前的内核只按 AKID 找签发者，5.17 起也按颁发者的名字找，所以主线的模拟器上通过、5.10 上不通过。现在拿解析出来的 CA 签（`shell/radio_hostapd_test.go`）。真的 CA 签发的服务器证书都有 AKID（RFC 5280 要求，只有自签的根证书可以没有），没有的在 5.17 以前的内核上核对不过（下面的降级）。
  - 「USB 文件共享在单独的沙箱进程里」在 5.10 上失败（「the helper's sandbox lacks landlock」，USB 文件传输（MTP）的用例也走这一步）：设备上（root）自测要助手 phone-usbshared 的沙箱里有 Landlock，而缺 Landlock 是 §7.5 允许的降级；助手自己的 `fd-only` 层（seccomp）照样拒绝一切按路径的操作。现在开机探测报缺 Landlock 时不要求它（`shell/usbhelper_test.go`，[27](27-usb-typec.md) §3.2）。
  - USB 文件传输（MTP）在 5.10 上开不了（`write /dev/usb-ffs/mtp/ep0: invalid argument`）：Shell 写给 FunctionFS 的微软 OS 描述符头里 bcdVersion 是规范的 1.00（0x0100），而 Linux 6.4 以前的 FunctionFS 只收 0x0001（主线的 180bb831b232 才改，android12-5.10 没回移），别的都回 EINVAL。电脑读到的头是 gadget 框架（composite.c）自己组的，这个值只给内核看。现在先写 0x0100，内核回 EINVAL 就关上 ep0、重开、写 0x0001（`hal/usbgadget/ffs_test.go`，[27](27-usb-typec.md) §3.3）。
  - 开机向导的两个用例（全键盘、九宫格）数按键这一步的行，模拟器的 SKU（qemu-t9）有触摸屏，多出「点按」「滑动」两行：这是自测在所有 QEMU 机型上的问题，不只这个内核（主线的模拟器上这两个用例以前**未验证**）。新的步骤 `sku-touch none` 当作没有触摸屏的 SKU，`sku-touch off` 换回 SKU 自己的（`shell/setup_test.go`）。
  - 「内存不足（真的内存压力）」在 5.10 上卡住（2026-12-15，作业 wt-gkimempress-1e407cfbfb）：单独跑一次，组外面的心跳单元隔一会儿读一次组的 `memory.events`、`memory.stat`、`memory.pressure` 和各线程的 `/proc/<pid>/stack`（临时加的，没进代码）。`mem-press` 把 `memory.high` 设成组当时用的加 32 MB（246.6 MB）；组里匿名内存 133 MB、共享内存（memfd、`/tmp`）56 MB，没有交换区，都回收不了，能回收的文件页（file LRU）只有 11 MB 左右。它一次写 1 MB、一直写，不到 2 秒组就到了上限，之后一直比上限多 4 MB 左右，file LRU 空了（不到 1 MB），每秒约 2900 次 refault（程序自己的代码页刚被回收又读回来），组的 some avg10 55–75%。冻结的计算器先结束了（只放出 1.7 MB），之后 Shell 的线程、写内存的协程、应用、phone-mediad、phone-pushd 都停在 `mem_cgroup_handle_over_high` 里（R 或 D）：5.10 在回到用户态时才处理超出的部分，回收一遍以后罚时超过 10 毫秒就再回收，只要上一遍回收到一页就接着来（`nr_reclaimed || nr_retries--`），别人刚读回来的页总回收得到。闹钟一直没被结束，6 分钟里 `memory.events` 的 `high` 涨到 77 万次。`mem-press` 到了时限先等写内存的协程停下、再撤上限，协程出不来，上限也就一直不撤：卡死，不是失败。
    - 主线（6.18，没有 MGLRU，作业 wt-gkimempress-07107c88f8）上同一个用例，组也比上限多 3.4 MB、file LRU 不到 1 MB，Shell 照样在 1.6 秒、7.7 秒结束了两个应用（avg10 29.5%），7.9 秒写了 70 MB。主线在分配的当中就限速（超出 64 页就处理，5.13 起），快死的任务不再回收（`task_is_dying`）；是这两处还是 5.10 以后回收的别的改动让任务出得来，没有再分开查。
    - 内核是照设计的：`memory.high` 只限速、不杀进程，组回不到上限以下，限速就没有头。手机上 Shell 的组不设 `memory.high`（[17](17-app-sandbox.md) §5.4），整机内存不够时是全局回收和 OOM 杀手，不是这种限速。所以这是用例自己造出来的状态，不是 Shell 的清理在 5.10 上跑不动，Shell 没改。
    - 改的是 `mem-press`（`shell/memfill_headless.go`），两处。一是只在组用的低于 `memory.high` 时写，一次 256 KB：内核回收组里的页缓存、程序的代码页也在内，程序马上又读回来，这就是压力；写的协程不再把组推过上限（5.10 罚时超过 10 毫秒、开始反复回收的地方是上限的 1% 左右，这里 2.5 MB）。到时限或者两个应用都结束了，先撤上限、再等写内存的协程（被内核扣在上限上的一次写要上限撤了才回来）。只改了这些的镜像上（作业 wt-gkimempress-61da343d3a）5.10 单独跑 5 次都失败、不再卡住：清理在 3–5 秒结束了计算器，4 次在 15–40 秒时决定结束闹钟（avg10 33–63%，另一次到时限也没决定），可闹钟一直没走，到时限才撤上限。组照样被别的任务读回来的页推过上限，`memory.events` 的 `high` 动了 1.4 万到 7.4 万次：5.10 上超过 `memory.high` 的任务快死了也留在回收里（主线的 `task_is_dying` 才让它出来），闹钟的线程照样在 `mem_cgroup_handle_over_high` 和读回自己的代码页之间；Shell 决定结束它以后的 100 秒里日志没有宽限期过了杀它的那一行，Shell 自己的线程也在这个组里，有的停在同样的回收里、有的在读回自己的代码页（为什么一直没杀，没有再查到底）。二是清理决定结束一个应用时（`LowMemoryKills` 涨了）先撤上限、停下写，等那个应用走了，再按组那时用的加 32 MB 设回上限接着写。输出里多了写的协程在上限上等了多久、每个应用在清理结束它以后多久走的。单元测试 `TestMemPressWritesOnlyUnderTheLimit`、`TestMemPressLiftsTheLimitBeforeWaitingForItsWrites`、`TestMemPressLiftsTheLimitWhileAnEndedAppGoes`（应用要上限撤了才走），在旧代码上都失败。改后（2026-12-15，作业 wt-gkimempress-0daa5ba0e4、-1feb1a4528，镜像里还带着上面临时的诊断）单独跑 5.10 上 5 次都通过：`mem-press` 用了 18.6–68.3 秒（时限 120 秒），计算器在 2.4–10.2 秒、闹钟在 17.4–64.9 秒（avg10 22.6–67.7%）被结束，撤上限以后 0.2–3.4 秒都走了；有两次闹钟是 Shell 在宽限期过了以后杀的，在它决定结束闹钟以后 8.7、25.8 秒：Shell 自己的循环也在这个组里被限速，`mem-press` 晚了 7、24 秒才看到它的决定。主线上 5 次都通过：21.3–24.0 秒，闹钟被结束时 avg10 23.7–27.3%，撤上限以后 0.4 秒内走了。`apps` 部分（只让虚拟机跑这一部分）两边都是 52 个过了 52 个、相机那个跳过，5.10 上 472 秒、主线上 398 秒；主机上的总结果是 FAIL，因为只跑了一部分，fd store 和 CTS 的汇总不全。
    - 主线的 QEMU 上这个用例偶尔失败（2026-12-18，r132 设备镜像的第二次自测，8 个模拟器一起跑；同一条链的第一次通过了，闹钟在 24.2 秒、avg10 26.4% 时被结束）：`mem-press` 120 秒写了 103 MB，其中 96.7 秒在上限上等着；计算器在 20.1 秒（写到 64 MB，avg10 0.7%）被结束，闹钟到时限还在（avg10 5.5%），`memory.events` 的 `high` 动了 4814 次，没有 OOM。Shell 的触发器读的是组的 `memory.pressure`（自测的 Shell 有委派的组），它一再触发：Shell 的日志里 20.1、48、110 秒各有一次「紧张」，压力（avg10 和上次看以来的停顿取小的）都不到 10%，是触发器让清理出手的；第一次结束了计算器，后两次没有后台应用可结束。avg10 一直不到 20%，到不了「不足」，运行着的闹钟就留着：清理照设计做了。临时让 `mem-press` 每秒记一次组的 `memory.current`、`memory.stat`、`memory.pressure`（作业 wt-mempressflake-ff1fe6494f，没进代码），单独跑 6 次都通过（2 次旁边没有别的，2 次旁边 16 个忙循环，2 次再让写的协程多写到上限以上 1 MB）：组到了上限以后一直在它上面 0.2–7 MB，file LRU 只剩 40 KB 到 4 MB；上限只在组里有任务记内存时才起作用，写的协程在用户态等组回到上限以下，没有谁去回收，组也就回不去：写的协程从 2–8 秒起一页没写，直到 16–22 秒后闹钟被结束，有的秒里一页也没扫、一点也没停顿。停在上限上面的是程序读回来的页和各个任务每个 CPU 上预先记下的页（6.18 每个 CPU 最多给 7 个组各预记 64 页，组里 Shell 和每个应用各是一个子组，模拟器有 4 个 CPU，最多约 7 MB）。通过的几次靠的是别的任务一阵阵读回、回收（有的秒里 some 到 55–97%），20–25 秒时 avg10 到了 21–30%；r132 的第二次没有这样的一阵。多写 1 MB 也一样（还是在上限上等 14–17 秒，闹钟在 20–22 秒、avg10 21–22%）：组超出的比这多。手机上 Shell 的组不设 `memory.high`、触发器读整机的 `/proc/pressure/memory`，一直分配内存的应用自己就停在回收里，不会这样，所以改的是用例。
    - 改的还是 `mem-press`：Linux 5.13 起写到组超出上限的十六分之一为止（模拟器上约 15 MB；读不出内核版本时也这样），5.13 以前照旧只在上限以下写。超出得越多，内核让组里记内存的任务等得越久，和超出的比例的平方成正比：比例为 r 时每记一页约等 r² 秒，到十六分之一时 Shell 的线程每记 64 页要等 0.25 秒；写的协程一个人从上限写到那里，按内核的公式一共至少要等约 5 秒（模拟器的上限约 240 MB），大半在最后一段，而连着停顿 3 秒 avg10 就过 20%（PSI 每 2 秒按 10 秒的窗口算一次）。输出里多了写到哪里为止（`writes up to 1/16 over it` 或 `writes only under it`），「在上限上等」改成「在那里等」。单元测试 `TestMemPressWritesPastTheLimit`（假的内核把超出上限的部分从页缓存里收回，页缓存收光了假的清理才出手）在旧代码上失败（作业 wt-mempressflake-1b795b7f7e）；`TestMemPressWritesOnlyUnderTheLimit` 改名为 `TestMemPressStaysNearTheLimit`，用 6.18 和 5.10 的版本号各查一遍写不过界。改后（2026-12-18，作业 wt-mempressflake-6b59a40152，设备镜像，旁边 16 个忙循环，主机的平均负载 25–74）`^内存不足` 的三个用例连跑 10 次都通过：计算器在 0.8–1.7 秒、闹钟在 6.5–10.2 秒被结束（avg10 20.1–28.2%），写的协程在十六分之一上只等了 0–0.2 秒，`high` 动了 1133–1439 次，OOM 杀手什么也没杀；`apps` 部分里排在它前面的用例连同它和后面的「真的 cgroup」跑一次，10 个都过（闹钟在 7.9 秒，avg10 25.4%）。5.10（GKI）上没有再跑：那里写法没变，变的只是输出的字，单元测试查了；5.13 到 6.17 的内核**未验证**。
- **降级**（第 2 档允许，Shell 照常运行、如实报出来）：
  - `landlock`（5.13 才有，应用的文件只靠 uid 保护）；`cgroup-kill`（5.14 才有，Shell 逐个结束组里的进程）。
  - `camera-buffers`：只开了 `DMABUF_HEAPS`，没有堆（GKI 的堆由厂商的模块带），libcamera 的软件 ISP 拿不到缓冲区；模拟器的相机是 vivid，phone-mediad 经 V4L2 直接读，用不着它。
  - `rescue-screen`：没有 fbcon，也没有显示驱动的 fbdev 模拟，救援模式什么也画不出，配方拿掉 fbcon 的 `phone-console.cfg`（§8.10.6）。
  - 没有 ramoops：模拟器给 pstore 的内存来自内核命令行的 `reserve_mem=`，它 6.11 才有。
  - GCC 编的，没有 LTO、CFI、影子调用栈（§8.10.5）。
  - 5.17 以前，没有 AKID 的企业 Wi-Fi 服务器证书核对不过（上面）。
- **核对不了的**：KMI 和对着 Google 的 GKI 内核编的二进制模块（§8.10.5）；clang 编的 GKI 内核；真的厂商内核（厂商的补丁、驱动、HAL）；android13-5.15 起的分支（没构建，§8.10.6）；性能和功耗（TCG 模拟）。

#### 8.10.8 加固的底线（提议，等负责人定）

> 状态：**提议**，手机上**未上真机**。负责人还没在下面的几个方案里选，按 A 在模拟器上做了第 1 步（2026-12-14）和第 2 步（2026-12-15，在 QEMU 上量代价，分配时清零跟着加上；下面的步骤 1、2）：模拟器的 linux-yocto 带片段 `phone-hardening.cfg`，契约在那里把加固各项当错误查，模拟器的镜像带四个 sysctl，自测查它们。2026-12-19 做了第 3 步的 QCM6490 参考机那一半（步骤 3）：`kario-qcm6490` 的 linux-yocto 也带这个片段、也要 `hardening`，构建里契约 0 个错误；四个 sysctl 进了每个机型的镜像（6T 的也在内）；**未上真机**：没有 QCM6490 的板子。2026-12-24 做了 6T 那一半（步骤 3）：kario-bsp 的 linux-sdm845 带同一个片段、也要 `hardening`（kario-bsp `pin-da596a0`），构建机上配置出来契约 0 个错误、0 条警告（以前 4 条警告），片段的每一行都成立；没编译进镜像过，**未上真机**。同一天也做了 kario-qcom 两块开发板（F(x)tec Pro1 X、一加 Nord N100）那一份（步骤 3）：它们的 linux-yocto 也带这个片段、也要 `hardening`，构建机上配置出来加固的各项 0 个错误、0 条警告（以前 7 条警告），片段的每一行都成立；没编译进镜像过，**未上真机**。这样 Kario 给自己的机型编的内核都带同一个片段（负责人 2026-12-13 的默认答案 A）；别的内核（GKI 测试层的 linux-ack、厂商的）上契约对缺的项只警告（§8.10.2）。各内核有什么，是 2026-12-13（第 1 步以前）在构建机上读的：最近的真实配置（QEMU 的 linux-yocto 6.18.54、QCM6490 参考机的 linux-yocto 6.18.54、6T 的 sdm845 7.1-rc1），GKI 七个分支 android12-5.10 到 android16-6.12 的 gki_defconfig（android.googlesource.com），以及 7.1-rc1 和 6.18.54 的内核源码。每一项在三个主线内核上打不打得开，是对着它们的配置读 Kconfig（依赖什么、被谁 select）得出的，没有合并、构建过（构建机上没有 flex、bison，在 bitbake 之外跑不了 Kconfig）：**未验证**；QEMU 的各项，模拟器的内核加上片段构建出来都成立了（2026-12-14，步骤 1），QCM6490 参考机的（2026-12-19）、6T 和 kario-qcom 开发板的（2026-12-24）加上片段配置出来也都成立（步骤 3）。

契约（§8.10.2）要的是 Kario 能工作所需的东西，加上 lockdown；它和所有文档都没要求内核自身的加固：让内核的 bug 更难被利用，不让无关的进程拿到内核地址和内核日志，堵上 root 绕过 lockdown 的路。各内核差别很大（下表）：QEMU 的 KASLR、hardened usercopy、`dmesg_restrict`、Yama 一样也没有，还有 `/proc/kcore`（第 1 步以前）；6T 的大多都有，但既没有 hardened usercopy 也没有分配时清零，还有 kexec（2026-12-24 以前，步骤 3）。

各部分防的是谁：
- **所有进程，应用也在内**：应用经它的 seccomp 允许的调用进内核，这些调用背后的内核 bug 它都够得着。KASLR、hardened usercopy、分配时清零、影子调用栈、栈变量清零让这样的 bug 更难利用；对应用来说要紧的是这一部分。
- **既不是 root、也不在应用沙箱里的进程**：`dmesg_restrict`、`kptr_restrict`、Yama、非特权 BPF。这四样应用本来就碰不到（它的 seccomp 拒绝 `syslog`、`ptrace`、`process_vm_readv/writev`、`pidfd_getfd`、`bpf`、`perf_event_open`，Landlock 不给它 `/dev/kmsg`：[17](17-app-sandbox.md) §3、§4），所以这四样约束的是不在沙箱里的非 root 进程：开发者账号 `dev`（2026-12-13 起，[27](27-usb-typec.md) §4.2）和以自己的用户运行的服务（2026-12-19 有 18 个单元，phone-telephonyd、phone-nfcd、phone-audiod 等；写这一节时还都以 root 运行）。
- **root**：lockdown（integrity）不让 root 改正在运行的内核（§8.3），还剩两个口子。`/proc/kcore`：integrity 模式下它照样能读（`LOCKDOWN_KCORE` 是保密一级的理由），root 由它读内核的内存，连密钥在内。kexec：7.1 和 6.18 上 `kexec_file_load` 只在验签那一步里问 lockdown，那一步要开了 `KEXEC_SIG` 才编进去（`kimage_validate_signature`，在 `#ifdef CONFIG_KEXEC_SIG` 里；也没有别的东西拒绝它：Kario 的内核没有 LoadPin、IMA，Kario 也不加载 IPE 策略），而 6T 和 QCM6490 参考机的内核开了 `KEXEC_FILE`、没开 `KEXEC_SIG`：在那里 root 能启动任何内核，lockdown 管不着（只有 `kexec_load` 被拒绝，`LOCKDOWN_KEXEC`）。在 6T 上这多不了什么：它的引导程序是解锁的（[45](45-6t-checklist.md) §14.74），root 本来就能把别的内核写进 boot 分区再重启；在引导程序验内核的手机上，这就是绕过 lockdown 的路。QEMU 的内核根本没有 kexec。（这是 2026-12-13 的情形：带了片段以后，QCM6490 参考机的内核 2026-12-19 起、6T 和 kario-qcom 两块开发板（arm64 的 defconfig）的 2026-12-24 起也没有 kexec 了，步骤 3，**未上真机**；Kario 自己的内核上这个口子都堵上了，还有它的是厂商的内核。）

各项、各内核有什么（2026-12-13）和方案 A，即建议（「错误 / 警告」：第 1 档算错误，第 2 档算警告；GKI 一栏七个分支都一样）：

| 项 | 配置项 | 做什么 | 代价 | QEMU | 6T | QCM6490 | GKI | A：第 1 档 / 第 2 档 |
|----|----|----|----|----|----|----|----|----|
| KASLR | `RANDOMIZE_BASE` | 内核每次开机放在不同的地址，利用代码没法指望内核的代码和数据在哪 | 运行时没有。要一个种子：引导程序的 `/chosen/kaslr-seed`，或 CPU 的随机数指令（RNDR，6T 和 QCM6490 的 Armv8.2 核没有）；没有种子，内核报 `KASLR disabled due to lack of seed`，留在原地。QEMU 的 virt 机型会写（QEMU 10.2 的 `dtb-randomness`，默认开）；6T 的 ABL：**未上真机**；QCM6490 参考机的 ABL 照源码会写（步骤 3），**未上真机** | 关 | 开（种子**未验证**） | 开（种子**未验证**） | 开 | 错误 / 警告 |
| hardened usercopy | `HARDENED_USERCOPY` | 内核和进程之间长度运行时才知道的拷贝，对着它所在的堆对象或栈核对边界：在那里越界就停下，不会读写过界 | 每次这样的拷贝多一次核对，Kconfig 没给数字；GKI 的内核都开着（5.10 起发布的安卓手机都是）；命令行的 `hardened_usercopy=off` 关掉它 | 关 | 关（2026-12-24 起开） | 关（2026-12-19 起开） | 开 | 错误 / 警告 |
| 内核日志只给有特权的进程 | `kernel.dmesg_restrict = 1`（`SECURITY_DMESG_RESTRICT` 让开机时就是 1） | 只有有 `CAP_SYSLOG` 的进程能读内核日志（`syslog`、`/dev/kmsg`） | 没有：Kario 读它的都是 root（问题报告、网页调试器、上次重启的原因、自测的一个 Wi-Fi 步骤、phone-chroot）；不是 root 的进程不能再跑 `dmesg` | 0 | 1 | 0（2026-12-19 起的镜像 1） | 0（安卓靠 SELinux 不让应用读，Kario 不加载 SELinux） | 每个镜像都写这个 sysctl，自测查；不进契约：这是每个内核都有的设置 |
| 内核地址只给有特权的进程 | `kernel.kptr_restrict = 1`（没有配置项） | 用 `%pK` 打出的地址（`/proc/net/*` 之类里的）对没有 `CAP_SYSLOG` 的进程读出来是 0，设 0 时是散列过的值 | 没有。设 2（安卓的 `init.rc` 写的）连 root 也看不到，root 的工具（perf、drgn、crash）就对不上内核符号了：方案 B | 0 | 0（2026-12-19 起的镜像 1） | 0（2026-12-19 起的镜像 1） | 0 | 每个镜像都写这个 sysctl，自测查 |
| Yama | `SECURITY_YAMA`（`CONFIG_LSM` 里要有 `yama`，Kario 的内核和 GKI 都有）；`kernel.yama.ptrace_scope`，默认 1 | 等级 1 下一个进程只能调试（`ptrace`、`/proc/<pid>/mem`、`process_vm_readv`、`pidfd_getfd`）自己的后代，除非它有 `CAP_SYS_PTRACE`，root 有 | 没有：Kario 带的东西都不附着到别的进程（镜像里没有 gdb、strace、perf；电脑上的 `kario` 在模拟器里调试应用），开发者账号照样能调试自己启动的程序。等级 2 只让有 `CAP_SYS_PTRACE` 的调试，等级 3 连 root 也不行，直到下次开机 | 关 | 开，等级 1 | 关（2026-12-19 起开，等级 1） | 关（安卓用 SELinux） | 错误 / 警告；镜像里写 `-kernel.yama.ptrace_scope = 1`（默认值，写下来；`-` 是因为没有 Yama 的内核没有这一项） |
| 分配时清零 | `INIT_ON_ALLOC_DEFAULT_ON` | 每次分配页和 slab 都先清零，bug 漏不出前一个用户留下的东西 | Kconfig：「most cases see <1% impact. Some synthetic workloads have measured as high as 7%」；GKI 开着。QEMU 上量过（第 2 步）：开机和两个应用的冷启动都在噪声里；QEMU 的模拟说明不了手机，要在 6T 上量（**未上真机**）；`init_on_alloc=0` 关掉它 | 关（第 2 步起开） | 关（2026-12-24 起配置里开；2026-12-28 起 6T 的命令行关掉：开着多半在开机第 15 秒复位，[45](45-6t-checklist.md) §14.147） | 关（2026-12-19 起开，代价**未上真机**量） | 开 | 错误 / 警告（模拟器上第 2 步起，QCM6490 参考机上 2026-12-19 起，6T 上 2026-12-24 起：手机上都先带上，再量） |
| 没有 `/proc/kcore` | 关掉 `PROC_KCORE` | root 读不到正在运行的内核的内存了（integrity 模式下它照样能读，见上） | 手机上以 root 用 gdb、drgn、crash 现场调试内核；镜像里一样也没有，Kario 也没有东西读它 | 开 | 关 | 开（2026-12-19 起关） | 关（Kconfig 的默认） | 错误 / 警告 |
| 没有 kexec | 关掉 `KEXEC`、`KEXEC_FILE`（`CRASH_DUMP` 跟着关） | 不重启就换不了内核；堵上上面那个口子 | kexec 重启和 kdump（由第二个内核取崩溃转储），Kario 都不用（上次崩溃的记录来自 pstore，§8.10.2；systemd 的 kexec 看门狗是关的，§1）。留着 kexec、开 `KEXEC_SIG` 和 `KEXEC_SIG_FORCE`（只启动用内核信任的密钥签过的内核）也能堵上，代价是为 Kario 用不到的东西给内核签名 | 关 | 开（`KEXEC_FILE`，没有 `KEXEC_SIG`；2026-12-24 起关） | 开（同上；2026-12-19 起关） | 关（Kconfig 的默认） | 错误 / 警告 |
| 没有非特权 BPF | `BPF_UNPRIV_DEFAULT_OFF`（开机时是 2：root 还能打开）；`kernel.unprivileged_bpf_disabled = 1`（永久关掉） | 只有有特权的进程能加载 BPF 程序，这是内核 bug 和 Spectre gadget 的一大攻击面 | 没有：Kario 的 BPF 是 systemd 的，以 root 运行 | 开（2） | 开（2） | 开（2） | 关：0，允许非特权 BPF（6.1 起明写，5.10、5.15 是默认） | 错误 / 警告；每个镜像都写这个 sysctl |
| 没有用户命名空间（2026-12-16） | 关掉 `USER_NS` | 哪个进程都建不了用户命名空间：在里面它有全部能力，够得着本来只有 root 碰得到的内核代码（nftables、网络设备、有些文件系统允许的挂载） | Kario 不少什么：它的沙箱都不建（应用、phone-paint、phone-gui 的 seccomp 拒绝 `CLONE_NEWUSER`，服务有 `RestrictNamespaces=yes`，没有单元写 `PrivateUsers=`）；模拟的商店的运行时审核改用录下流量的代理看应用的网络（[17](17-app-sandbox.md) §5.8）；开发者经 SSH 跑的无 root 容器（podman、bubblewrap）跑不了 | 关（2026-12-16 起） | 开（2026-12-24 起关） | 开（2026-12-19 起关） | **未验证**（Kconfig 默认关） | 错误 / 警告 |
| 影子调用栈 | `SHADOW_CALL_STACK` | 返回地址另放在一个栈上，栈溢出改不了函数返回到哪 | 每个线程一页（4 KiB），每个函数几条指令；要 GCC 12 起或 clang：6T 的内核用 GCC 15.3 编、有它，QEMU 和 QCM6490 的也能有（Kconfig 的条件都满足），5.10 要 clang，所以 §8.10.7 用 GCC 编的模拟器没有 | 关 | 开 | 关（2026-12-19 起开） | 开（clang） | 错误 / 警告 |
| 栈变量清零 | `INIT_STACK_ALL_ZERO` | 栈上的变量都从 0 开始，忘了初始化的漏不出东西 | 不多什么：这里的内核都有（要编译器支持） | 开 | 开 | 开 | 开（编译器支持时 Kconfig 的默认；§8.10.7 的 5.10 有） | 错误 / 警告 |

- **考虑过、没放进 A 的**（各是以后的一步，像分配时清零那样先量）：
  - slab 分配器的空闲链表加固和随机化、页分配器的打乱（`SLAB_FREELIST_HARDENED`，它的 Kconfig 说明是「minor performance sacrifices」；`SLAB_FREELIST_RANDOM`、`SHUFFLE_PAGE_ALLOCATOR`），`BPF_JIT_ALWAYS_ON`、`BUG_ON_DATA_CORRUPTION`、`FORTIFY_SOURCE`（6.1 起）：GKI 都开着，Kario 的内核都没开；损坏检查会把驱动里潜伏的 bug 变成一次崩溃和重启（pstore 记下来）。
  - 每次系统调用随机挪内核栈的偏移：Kario 的内核都编进了（`RANDOMIZE_KSTACK_OFFSET`），命令行没有 `randomize_kstack_offset=on` 就不开。
  - 释放时清零（`INIT_ON_FREE_DEFAULT_ON`）：Kconfig：「Most cases see 3-5% impact. Some synthetic workloads have measured as high as 8%」；GKI 没开。
  - lockdown 的保密模式（`LOCK_DOWN_KERNEL_FORCE_CONFIDENTIALITY`）：它关掉 `/proc/kcore`，连带 kprobes、BPF 读内核内存、perf 的内核采样和 tracefs，最后一样会让 6T 检查清单里可选的 RPMh 跟踪做不了（[47](47-6t-checklist-part1.md) §14.19）；光去掉 `/proc/kcore` 就拿到了对 root 要紧的那部分。
  - `PANIC_ON_OOPS`（GKI 开着）：一次 oops 就重启手机，这更多是可靠性的取舍，不是加固。
  - `/dev/mem`（`DEVMEM`）和 `MODULE_SIG_FORCE`：lockdown 已经拒绝 `/dev/mem` 和没签名的模块。
  - `LEGACY_TIOCSTI`（Kario 的内核都开着：进程能往自己的终端里塞输入）：应用没有终端；它跟开发者账号一起做。起初和它一起没放进来的用户命名空间，2026-12-16 起是一项（见表；服务的 `RestrictNamespaces=yes`，[17](17-app-sandbox.md) §5.8）。
  - `kernel.perf_event_paranoid`：主线最高的等级 2 就是默认（安卓的 3 是它自己的补丁），应用也调不了 `perf_event_open`。
- **方案**：
  - **A（建议）**：表的最后一栏。第 1 档算错误的：KASLR、hardened usercopy、Yama、分配时清零（手机在 6T 上量过以后）、没有 `/proc/kcore`、没有 kexec、默认关掉非特权 BPF、没有用户命名空间（2026-12-16 起）、影子调用栈、栈变量清零；第 2 档缺哪样报哪样的警告。一个片段（`phone-hardening.cfg`，由 `phone-kernel.inc` 带）在每个内核里打开它们，厂商的也一样，所以第 2 档的警告多半是工具链或版本给不了的（GCC 编的 5.10 上的影子调用栈）。每个镜像都写 `kernel.dmesg_restrict = 1`、`kernel.kptr_restrict = 1`、`kernel.unprivileged_bpf_disabled = 1`、`-kernel.yama.ptrace_scope = 1`，自测查；在 GKI 内核上只有这些设置，安卓的那些来自它的 SELinux 策略和 `init.rc`，Kario 两样都没有（§8.10.5）。代价：分配时清零的时间（QEMU 上量不出，手机上要量）、影子栈的内存；Kario 用的东西一样也不少（见下）。
  - **B（一次全算错误）**：负责人的问题里列的八项（KASLR、hardened usercopy、`dmesg_restrict`、`kptr_restrict`、Yama、分配时清零、没有 `/proc/kcore`、没有 kexec）从第一步起两档都算错误，`dmesg_restrict` 也经 `SECURITY_DMESG_RESTRICT` 查，`kptr_restrict = 2` 和安卓一样。和 A 不同的是：分配时清零不量就上；厂商内核缺八项里的哪一样都构建不过（加上片段 GKI 的每个分支应该都有：5.10 以外**未验证**）；root 再也看不到内核地址，手机上的 perf、drgn、crash（镜像里都没有）对不上内核符号。
  - **C（小一点的一套）**：A 去掉分配时清零和影子调用栈这两样运行时有代价的，留到以后（6T 照样有 Nura 的配置给的影子调用栈）。
  - **D（不做）**：契约不变，这一节只记下各内核有什么；6T 和 QCM6490 参考机上 kexec 的口子还在。
- **Kario 会少什么**（2026-12-13 查的）：现在跑的一样也不少。读内核日志的都是 root（问题报告的 `dmesg`，网页调试器和上次重启的原因经 `syslog`，自测的一个 Wi-Fi 步骤经 `/dev/kmsg`，phone-chroot，它还读 debugfs 的 `wakeup_sources`）；性能工具（`tools/perf`）读的是 Go 运行时的 GC 跟踪和 `/proc` 里的上下文切换，不用 `perf_event_open`、kallsyms、`/proc/kcore`；镜像里没有 gdb、strace、perf、kexec-tools、crash、drgn（镜像特性里没有 `tools-debug`、`tools-profile`）；Kario 里没有东西附着到别的进程（`process_vm_readv`、`pidfd_getfd` 只出现在应用的 seccomp 名单里），也没有东西用 kexec 或非特权 BPF。会少东西的：计划中的开发者账号（没有特权就跑不了 `dmesg`、附着不了不是自己启动的进程，和现在的 6T 一样），离开 root 又读内核日志的服务（phone-lastboot、Shell 的网页调试器）那时要 `CAP_SYSLOG`。2026-12-19 对着那天的树又查了一遍（四个 sysctl 那天进了每部手机的镜像）：结论不变，现在跑的一样也不少。变了的有两处。开发者账号不再是计划：`dev`（uid 2000，[27](27-usb-typec.md) §4.2）在用户镜像上经 `phone-devssh` 登录，它跑不了 `dmesg`、读到的 `%pK` 地址是 0、加载不了 BPF、只能附着自己的后代，和今天 6T 上一样（6T 的内核本来就是 `dmesg_restrict = 1`、等级 1 的 Yama）；它的工具都经 Shell，Shell 以 root 运行，问题报告里照样有内核日志，电脑上的 `kario` 不在手机上跑 `dmesg` 或调试器。服务有 18 个单元以自己的用户运行了，没有一个读内核日志、kallsyms，调 `bpf`、`ptrace`。这以后加上的读者都以 root 运行：phone-lastboot（`klogctl`，单元没有 `User=`），待机功耗的记录读 debugfs（本来只给 root），Shell 的自测（Wi-Fi 的一步、内核加固的用例）读 `/dev/kmsg`；内核警告的检查读的是 journal，不归 `dmesg_restrict` 管；救援模式和槽位初始化的 initramfs 往 `/dev/kmsg` 写，`dmesg_restrict` 只管读；`phone-usbshared` 探沙箱的 `ptrace(PTRACE_ATTACH, 0)` 在 Yama 之前就失败（没有 0 号进程）；JS 运行时的调试经 Shell 的调试通道，不用 `ptrace`；BPF 只有 systemd（1 号进程）加载，Go 的 seccomp 过滤器经 `seccomp(2)`，不经 `bpf(2)`；kario-bsp 的层里没有东西读内核日志或内核地址。
- **6T 改以前、改以后**：改以前（kario-bsp 钉在 `pin-da596a0` 以前的树），6T 的内核有 KASLR、`dmesg_restrict`、等级 1 的 Yama、影子调用栈、栈变量清零、默认关掉的非特权 BPF、没有 `/proc/kcore`；没有 hardened usercopy、没有分配时清零，kexec 经 `kexec_file_load` 能用，有用户命名空间。2026-12-19 起的树编的 6T 镜像多了四个 sysctl：`kptr_restrict = 1` 和永久的 `unprivileged_bpf_disabled = 1`，`dmesg_restrict` 和 `ptrace_scope` 按它已有的值写下来（在 postmarketOS 里跑的 chroot 不经这个系统的 systemd 开机，那里不生效）。改以后（2026-12-24 起的树，步骤 3；原先计划在 2026-12-28 以后）：它的内核带 `phone-hardening.cfg`，多了 hardened usercopy 和分配时清零（先带上，代价在 [47](47-6t-checklist-part1.md) §14.12 量），去掉了 kexec（`KEXEC_CORE`、`CRASH_DUMP`、`PROC_VMCORE` 跟着没了；Kario 不用 kdump，上次崩溃的记录来自 pstore）和用户命名空间（开发者经 SSH 跑的无 root 容器跑不了，和模拟器、QCM6490 参考机上一样）；别的项本来就有，片段把它们写下来，Nura 的配置哪天改了，构建就停下。这个内核只配置过，还没编进镜像，**未上真机**。
- **负责人选定以后的步骤**（按 A；每步两小时左右，各带测试）：
  1. 先 QEMU（**做了**，2026-12-14；负责人没回答，按 A）：
     - 片段 `phone-hardening.cfg` 放在 `recipes-kernel/linux/files-emulator/`（2026-12-19 起是 `files-hardening/`，步骤 3），由 `linux-yocto_%.bbappend` 只给 `qemuarm64` 的 linux-yocto（`FILESEXTRAPATHS:prepend:qemuarm64`、`SRC_URI:append:qemuarm64`）。不经 `phone-kernel.inc`：同一机型上 GKI 测试层的 linux-ack 是 GCC 编的，5.10 的影子调用栈要 clang。也不放进 `phone-kernel.inc` 的 `files/`：kernel-yocto 把 `FILESEXTRAPATHS` 里每个目录的校验和都算进 `do_kernel_metadata` 的签名（oe-core 的 `get_dirs_with_fragments`），一个新文件放在那里，每个带 `phone-kernel.inc` 的内核都重编，6T 的也在内（2026-12-14 在构建机上比过签名：片段先放在那里时，6T 的 `do_kernel_metadata` 多了它的校验和，`do_configure`、`do_compile` 跟着变）。kario-bsp 的 `do_phone_kconfig` 只查 6T 自己的片段，看不到它。
     - `tools/kernel-contract.py` 对每个内核都查九项（§8.10.2；2026-12-16 起加上没有用户命名空间，十项），缺了只警告；`PHONE_KERNEL_KCONFIG` 里的 `hardening`（也只给 `qemuarm64` 的 linux-yocto 设）让它们在第 1 档上算错误（分配时清零起初只警告，第 2 步起也算错误），哪项不成立构建就停。工具不在任务的签名里，直接加成错误会让 6T 下一次内核构建停下，所以由机型来要。`tools/kernel_contract_test.py` 测：今天的 QEMU 配置在要了它们时不满足（5 个错误，第 2 步起 6 个，加上用户命名空间 7 个），加上片段就满足；没要的内核（同一机型上 GKI 的 linux-ack、6T 的 linux-sdm845）只有警告；片段只有模拟器的 linux-yocto 找得到。
     - 四个 sysctl 是 `systemd-conf_%.bbappend` 装的 `/usr/lib/sysctl.d/50-phone-hardening.conf`，只给 `qemuarm64`（systemd-conf 的包按机型分；2026-12-19 起每个机型都装，步骤 3）。
     - 自测用例「内核加固底线（模拟器）」（[13](13-prototype.md)）读这四个值，查 `/proc/kcore` 没有了（2026-12-16 起还有 `/proc/self/ns/user`）、这次开机的内核日志里有 `KASLR enabled`（第 2 步起还有 `heap alloc:on`）；手机和 GKI 的模拟器上跳过（2026-12-19 起四个 sysctl 是另一个用例，每部手机上跑，步骤 3）。
     - 构建机上的结果（2026-12-14）：模拟器的内核构建里契约 0 个错误，加固各项只剩分配时清零一条警告（第 2 步起没有了）；镜像里有 `/usr/lib/sysctl.d/50-phone-hardening.conf`；内核日志里是 `KASLR enabled`（QEMU 的 virt 机型给了种子）；这个用例和开机、内核特性、两个沙箱用例一起跑，都通过；整套 QEMU 自测跑了两遍（4 台机器；一个用例没过，它那台就停下）：第一遍跑到的 328 个用例 327 个通过，第二遍 261 个里 259 个通过；没过的三个（蓝牙传文件、两路通话时的紧急呼叫、Wi-Fi 认证途中再连）再跑都通过，Wi-Fi 那个单跑在这一步的镜像上 3 遍、这一步以前的镜像上 2 遍都通过。两遍都没跑到的电源那一组单跑：31 个里只有「USB 文件传输（MTP）在模拟器上」没过；它在这一步的镜像上跑了 18 遍，没过 4 遍，在这一步以前的镜像上 7 遍都通过；每次都是 libmtp 的 `mtp-detect` 还没打开设备就不声不响地放弃（`No raw devices found` 或 `Unable to open raw device 0`），自测自己经 usbfs 的 MTP 会话就在前一步照常，内核没有报错。原因 2026-12-15 查明，不是这一步的改动本身：模拟器上的 udevd 比内核晚 1 到 3 秒，信任以后手机从网络功能换成 MTP、在同一个端口上重新枚举，udevd 晚到的、前一个设备的「解绑」「移除」事件到了正在跑的 `mtp-detect`，它用的 libusb 跟着 udev 的事件，把新的 MTP 设备从列表里拿掉（开着 `LIBUSB_DEBUG=4` 抓到的 7 次失败都是这样）；电脑上的文件管理器要等 udev 报告了才打开手机。现在每个 libmtp 工具先等 `udevadm settle`（[27](27-usb-typec.md) §3.3，`TestLibmtpWaitsForUdev` 在旧代码上不过）。没修的镜像（d0a9cb9，带着这一步）上两个 MTP 用例跑 20 遍，3 遍没过（都是 `No raw devices found`）；加上修复 20 遍都通过，接着整个电源部分（两段 `#part power`，33 个用例）跑一遍，跑到的 32 个都通过（另一个只在开发机上跑）。模拟器变慢（比如下面第 2 步说的页表隔离）让它更容易出现，说得通，但**未验证**。6T：今天的工具在它的 `.config` 上 0 个错误、3 条警告（hardened usercopy、kexec、分配时清零）；linux-sdm845 的 `do_kernel_metadata`、`do_configure`、`do_compile` 等任务和 systemd-conf 各任务的签名，和这一步以前的树一样（`bb.siggen.compare_sigfiles`）；Qualcomm 板子（kario-qcom）的 linux-yocto 也一样。QCM6490 参考机的机型不在构建机钉住的 kario-bsp 里，签名比不了（**未验证**）；照代码，它的 linux-yocto 不在 `qemuarm64` 上，拿不到这些改动。
     - meta-arm 的 OP-TEE 模拟器（`qemuarm64-secureboot`，`make yocto-tee-test`）的机型覆盖里也有 `qemuarm64`，也拿到片段和 sysctl；它经 TF-A 和 U-Boot 开机，有没有 KASLR 的种子**未验证**（`make yocto-tee-test` 只跑 `TEE` 开头的用例）。
  2. 量代价（**做了**，2026-12-15；负责人没回答，按 A；只在 QEMU 上）：分配时清零、影子调用栈，和 KASLR 在 QEMU 模拟的 CPU 上顺带打开的内核页表隔离（第 1 步以后每次开机的内核日志：`kernel page table isolation forced ON by KASLR`：每次系统调用和中断都多切一次页表）。
     - 怎么量的：构建机上的 TCG 模拟（没有 KVM），`make yocto-bench` 的机器和镜像（SKU `qemu-t9`：4 个 Cortex-A57 核、2 GiB，网页版镜像；[40](40-testing.md)），`phone.bench=1` 开机跑 bench.py 的两条路线：Shell 冷启动到会话列表、WebKit（cog）冷启动，各 3 次取中位数，连同 PSS 和空闲时的 CPU；另从控制台的时间戳记开机：内核到 `/init`（内核自己的时钟），从内核第一行到真根上的 systemd、到 bench 开始、到最后一行（主机的时钟）。基线是第 1 步的镜像（KASLR、影子调用栈开着，分配时清零关着），每个变体只改一样：命令行加 `init_on_alloc=1`（和 `INIT_ON_ALLOC_DEFAULT_ON` 是同一个开关，内核日志里都是 `heap alloc:on`）、`kpti=0`（KASLR 还在，页表隔离关掉）、`nokaslr`（两样都没有），以及去掉 `CONFIG_SHADOW_CALL_STACK` 另编的内核。每一轮各变体同时开机，分到一样的主机负载，比同一轮里和基线的差；另有一个和基线一模一样的对照，它和基线的差就是噪声。第 1 到 9 轮六个一起开，第 10 到 13 轮只开基线、对照和 `init_on_alloc=1`；主机上别的构建照常在跑（负载 5 到 51，48 个 vCPU），不是独占的，所以都对着对照的差看。66 次开机，bench 的两条路线每次 3 次都测成了。
     - 结果（同一轮的差的中位数 [最小, 最大]，n 是轮数）：
       - 分配时清零（n = 13）：Shell 冷启动 +0.05 s [−0.77, +0.56]，对照 +0.02 s [−0.83, +0.55]；WebKit 冷启动 +0.31 s [−1.28, +2.63]，对照 +0.21 s [−2.10, +1.77]；整个开机 +1.86 s [−3.19, +4.68]（约 1%），对照 +0.80 s [−2.24, +4.49]；开机到 bench 开始 +0.76 s [−1.24, +2.10]（约 2.6%），对照 +0.23 s [−1.82, +2.00]；内核到 `/init` +0.03 s；PSS 少 0.5 MB。每一项都在对照的噪声里。只是开机的方向偏一边：直接和对照比（每一轮里两个都在基线之后开机），开机到 bench 开始 13 轮里 10 轮晚，中位数 +0.57 s [−1.67, +2.29]（约 2%），整个开机 11 轮晚，中位数 +0.92 s [−3.59, +3.05]（约 0.5%）；两个冷启动没有这样（8 轮、9 轮晚）。开机可能有 2% 上下的代价，比一轮里的噪声小，这些次数定不下来；应用的冷启动看不出。
       - 影子调用栈（去掉它的内核，n = 9）：两个冷启动和整个开机都不变（Shell −0.05 s [−0.62, +0.03]，WebKit −0.03 s [−2.07, +0.93]，整个开机 +0.14 s [−3.86, +1.56]）。只有内核到 `/init` 反而慢 0.40 s [−0.09, +0.75]（开机到 bench 开始的 +0.73 s [−0.72, +2.46] 里有它）：去掉影子调用栈的内核在 `clocksource: Switched to clocksource arch_sys_counter` 和 `NET: Registered PF_INET protocol family` 两行之间多停 0.6 s 左右（基线 0.04 s）；两个内核各带 `initcall_debug` 开一次，多出来的在一个 initcall 里：`init_kprobe_trace` 去掉影子调用栈时 0.51 s，基线 0.06 s。两次构建为什么在这里不同，**未查明**；方向和代价相反，算不到影子调用栈头上。
       - 页表隔离（n = 9；`kpti=0` 和 `nokaslr` 差不多，所以代价来自页表隔离，不来自 KASLR）：关掉它（`kpti=0` 的数），真根上的 systemd 早 1.14 s [−2.35, −0.63]（−19%），开机到 bench 开始早 13.2 s [−16.1, −8.9]（−47%），整个开机早 50.8 s [−66.5, −31.5]（−29%），WebKit 冷启动快 6.2 s [−10.8, −4.0]（−52%），Shell 冷启动快 1.64 s [−3.97, +0.66]（−16%），Shell 空闲时的 CPU 少 5.6 个百分点；内核到 `/init` 和 PSS 不变（百分比都是对同样 9 轮的基线）。也就是说，第 1 步打开 KASLR 让模拟器的开机和应用启动慢了这么多（TCG 上换页表为什么这么贵，**未查明**）。
     - 这些数的限度：TCG 把 ARM 指令翻译成主机的指令来跑，只看得出大的退步；清零内存、换页表、影子栈的那几条指令在真的 CPU 上代价完全不同，这些数说明不了手机。6T 的 Cortex-A75 本来就开着页表隔离（它受 Meltdown 影响），KASLR 对它不是新的代价；QCM6490 参考机的核上 KASLR 会不会也打开页表隔离，**未验证**。分配时清零在手机上的代价在第 3 步量。
     - 照这些数做的：分配时清零在这里量不出代价，加进 `phone-hardening.cfg`（`CONFIG_INIT_ON_ALLOC_DEFAULT_ON=y`）；契约在要了 `hardening` 的构建里把它和别的项一样算错误（`tools/kernel-contract.py`；`tools/kernel_contract_test.py` 在老片段上有 2 个测试失败，老片段加老工具上 5 个）；自测用例「内核加固底线（模拟器）」多查一行 `heap alloc:on`。影子调用栈不变。页表隔离留着：关掉它，模拟器的内核就和 6T 的不一样了；但模拟器上的时间预算和超时要按第 1 步以后的镜像看（第 1 步记下的 MTP 偶发失败可能和它有关，**未查明**）。要不要给模拟器设 `kpti=0`，等负责人定。
     - 构建机上的结果（2026-12-15）：带这一步的模拟器镜像构建出来，内核的契约任务 0 个错误（6 条警告都是契约本身的项，加固的一条也没有），`.config` 里 `CONFIG_INIT_ON_ALLOC_DEFAULT_ON=y`，`make kernel-contract` 也满足；内核日志是 `mem auto-init: stack:all(zero), heap alloc:on, heap free:off`；「内核加固底线（模拟器）」和「内核特性：开机时探测过」两个用例一起跑，都通过。6T（linux-sdm845）和 kario-qcom（linux-yocto）上 `bitbake -S none virtual/kernel systemd-conf`，这一步改的片段和契约工具换回以前的跑一次、用现在的跑一次，`bb.siggen.compare_sigfiles` 比：6T 的 4011 个任务、kario-qcom 的 3736 个任务签名都一样（`do_kernel_metadata`、`do_configure`、`do_compile`、`do_phone_kernel_contract`、`do_deploy` 在内）。
  3. 手机（负责人没回答，按 A）：
     - QCM6490 参考机（**做了**，2026-12-19；**未上真机**：没有板子）：`linux-yocto_%.bbappend` 给 `kario-qcm6490` 加上和 `qemuarm64` 一样的三行（`FILESEXTRAPATHS:prepend:kario-qcm6490`、`SRC_URI:append:kario-qcm6490`、`PHONE_KERNEL_KCONFIG:append:kario-qcm6490 = " hardening"`），片段从 `files-emulator/` 挪到 `files-hardening/`，选项的行一字不改。kario-bsp 不用改：它的机型文件用 `=` 设 `PHONE_KERNEL_KCONFIG`，meta-phone 的 `:append` 在那之后加上 `hardening`；它给 `kario-qcm6490` 的 `linux-yocto_%.bbappend` 只加板子的片段，不加这个，所以只应用一次。机型覆盖里带 `kario-qcm6490` 的机型也拿到。挪目录不改签名（`get_dirs_with_fragments` 只算目录里文件的相对路径和校验和），片段的注释却改了（说它也给 QCM6490），所以 QEMU 的内核因这个文件的校验和重编一次，配置不变。
     - 契约：`tools/kernel_contract_test.py` 的 `test_the_qcm6490s_kernel_asks_for_the_hardening`：不带片段的 QCM6490 配置（构建机上 2026-12-19 配置出来的 `.config`）要了 `hardening` 时 7 个错误（usercopy、yama、kcore、kexec、user-ns、shadow-call-stack、init-on-alloc），加上片段 0 个错误、0 条警告，不要时只有 7 条警告；`kario-qcm6490` 的 linux-yocto 找得到片段，6T、kario-qcom 的找不到（kario-qcom 的 2026-12-24 起也找得到，见下面）。构建机上（作业 wt-hardeningqcm6490-ccac55c59a；自己的构建目录，`YOCTO_JOBS=16`）：`make kernel-contract CONFIGURE=1 SKU=ref-t9-qcm6490-4g` 201 秒（共享的 sstate，874 个任务里 861 个不用重跑，跑的是内核从取源码到 `do_phone_kernel_contract`；换回以前的树再配置一次 133 秒，0 个错误、7 条加固的警告），`do_phone_kernel_contract` 和 `kernel-contract.py built` 都是 tier 1、0 个错误、0 条警告，`.config` 里片段的每一项都成立（arm64 的 defconfig 开着的 `CRASH_DUMP` 跟着 kexec 关掉）。
     - 签名（`bitbake -S none virtual/kernel systemd-conf`，这一步以前的树和这一步的树，`bb.siggen.compare_sigfiles`）：6T（`oneplus-fajita-t9`）的 linux-sdm845 37 个任务里 35 个一样（`do_kernel_metadata`、`do_configure`、`do_compile`、`do_phone_kernel_contract` 在内）；不同的 `do_deploy` 和跟着它的 `do_build` 只因为启动镜像带的 initramfs，往下一路查到的是 phone-sku 由 `make yocto-src` 写的 `source.txt`、`image-date.txt`（源码树的标识和日期），树有任何改动它们都变，和这一步改的内容无关。QEMU（`qemu-t9`）的 linux-yocto：片段放回以前的注释时（选项的行本来一样），38 个任务里只有 initramfs 那条线上的 4 个不同（同样的原因），所以挪目录和新的覆盖不改签名；带新的注释时 35 个不同，起因只有 `phone-hardening.cfg` 的校验和（`do_fetch`、`do_kernel_metadata`），配置不变，重编一次。systemd-conf 两个机型都变了（6T 的多装一个文件，QEMU 的配方和 `phone-hardening.conf` 的注释改了），这是这一步要的。
     - sysctl：`systemd-conf_%.bbappend` 不再按机型，每个镜像都装 `/usr/lib/sysctl.d/50-phone-hardening.conf`（模拟器、6T、QCM6490、kario-qcom 的；构建机上 QCM6490 和 6T 的 systemd-conf 包里都有它）；kario-qcom 的内核当时没有 Yama（2026-12-24 起带片段，有了，**未上真机**），`-` 让 systemd-sysctl 在没有 Yama 的内核上跳过那一行。`tools/kernel_contract_test.py` 的 `test_every_image_sets_the_sysctls`。
     - 自测：四个 sysctl 从「内核加固底线（模拟器）」挪到新的用例「内核加固的 sysctl（每部手机）」（`require-device`、`require-systemd`、`require-linux 6.12`：模拟器、6T、QCM6490 的镜像上跑，6T 的 chroot、GKI 的模拟器、开发机上跳过；[13](13-prototype.md)）。「内核加固底线（模拟器）」（`/proc/kcore`、用户命名空间、`KASLR enabled`、`heap alloc:on`）仍只在模拟器上跑：它的 `require-usb-host` 只有模拟器满足，6T 的内核又还没带片段；QCM6490 有了板子再让它在带片段的手机上跑（2026-12-24 起它在每部带片段的手机上跑，见下面 6T 那一条）。这一步的模拟器镜像（`make yocto-build SKU=qemu-t9` 596 秒）上两个用例一起跑都通过（作业 wt-hardeningqcm6490-a1e831b744：四个值都是 1，内核日志里 `KASLR enabled`、`heap alloc:on`）；开发机上（cirun）两个都跳过。板子上的检查在 [46](46-qcm6490-checklist.md) §4.5。
     - KASLR 的种子：kario-bsp 钉的 abl-kario（CodeLinaro 的 LA.UM.9.14.7 QCM6490 标签，Kario 的补丁不碰这里）的 `UpdateDeviceTree` 从固件的随机数协议（`EFI_QCOM_RNG_PROTOCOL`）取 8 字节写进 `/chosen/kaslr-seed`，再取 512 字节写 `rng-seed`；协议没有或取不到时只记日志、不写，内核留在原地（`KASLR disabled due to lack of seed`）。模组的固件有没有这个协议**未上真机**。
     - 没做的：分配时清零在板子上的代价（第 2 步只在 QEMU 上量过；QCM6490 参考机照 A 先带上，量出来太贵再从片段里拿掉）；KASLR 在 QCM6490 的核上会不会打开页表隔离。
   - 6T（**做了**，2026-12-24，原先计划在 2026-12-28 以后；**未上真机**）：kario-bsp 的 linux-sdm845 在它自己的片段之后加上三行，`FILESEXTRAPATHS:prepend := "${PHONE_FW_SRCDIR}/yocto/meta-phone/recipes-kernel/linux/files-hardening:"`、`SRC_URI += "file://phone-hardening.cfg"`、`PHONE_KERNEL_KCONFIG:append = " hardening"`（kario-bsp 的 wtb-hardening6t，发布为 `pin-da596a0`，kario 的 kas 文件 2026-12-24 起钉它）。片段从构建用的这个 kario 取（meta-phone 的 `layer.conf` 设 `PHONE_FW_SRCDIR`，和 abl-kario 取 `boot/policy` 一样），kario-bsp 里没有副本；它最后合并，值以它为准；kario-bsp 的两个测试内核（`linux-sdm845-alctest`、`linux-sdm845-sleeptest`）`require` 这个配方，也带上。`tools/sku.py` 2026-12-22 起也在配方的 `FILESEXTRAPATHS` 里找片段（wt-skufilesextra），`sku.py gen`、`check` 才认得这个配方。照 A，分配时清零要在 6T 上量过才上；这里和 QCM6490 参考机一样先带上整个片段，量出来太贵再拿掉（命令行的 `init_on_alloc=0` 关掉它）。
     - **6T 上有两样在开机时关掉**（2026-12-28 起；报告 019c-fix 到 019c-fix4）：kario-bsp 的 `oneplus-fajita.conf` 在两种布局的命令行里加 `hardened_usercopy=off init_on_alloc=0`，配置和契约不变。带着片段的 019b、019c 在 6T 上多半在开机第 15 秒没有记录地复位（12 次里 11 次；9 次里 7 次），那时 IPA 和协处理器正在加载固件；分配时清零关掉以后，这种复位 66 次开机里最多一次（那一次没有日志，只是串口消失得和早的一样快）；两样都开着、不加载 IPA 的驱动，5 次也都起来。**这只避开了早的这一种**：再晚约 10 秒还有另一种复位，137 次里有 10 次，和这两样无关：ath10k 把 Wi-Fi 固件的内存交给基带的时候 TrustZone 停的机，多半因为那块内存紧挨着 ADSP 的和基带的，kario-bsp 0015 把它挪开了（[45](45-6t-checklist.md) §14.147）。早的那一种，嫌疑最大的是分配时清零：`qcom_scm` 把固件的元数据放在 `dma_alloc_coherent()` 的缓冲区里交给 TrustZone，调用期间 TrustZone 保护它，这时 Linux 这边碰它一下（缓存也算）整机就复位；清零多写了一遍它在内核里带缓存的映射，arm64 之后只写回、不作废那些缓存行（上游的 b7d9aae40484 记过高通手机上同样的复位）。**没有证实**；不加载 IPA 的 5 次都没事，不算反证（[45](45-6t-checklist.md) §14.147）；第 019c-fix2 轮分开试过：只关 `hardened_usercopy` 第 1 次就复位，只关 `init_on_alloc` 的 4 次都没有早的复位，所以 `hardened_usercopy=off` 多半用不着，等晚的那一种确认没了再拿掉。细节在 kario-bsp 的 README「The kernel's hardening」，手机上的结果在 [45](45-6t-checklist.md) §14.147。QCM6490 参考机的内核带同一个片段、走同一段代码，**不改**，但第一块板子要数开机次数（[46](46-qcm6490-checklist.md)）。
     - 构建机上（作业 wtb-hardening6t-cadd832b14-195707）：`make kernel-contract CONFIGURE=1 SKU=oneplus-fajita-t9` 158 秒，linux-sdm845 7.1-rc1，第 1 档，`--require " hardening"`，20 个片段里 `phone-hardening.cfg` 在最后：契约 0 个错误、0 条警告（以前 0 个错误、4 条警告：usercopy、kexec、user-ns、init-on-alloc）；`bitbake -c phone_kconfig virtual/kernel` 43 秒通过，每个片段的每一行都成立。`.config` 里 `HARDENED_USERCOPY=y`、`INIT_ON_ALLOC_DEFAULT_ON=y`，没有 `KEXEC`、`KEXEC_FILE`（`KEXEC_CORE`、`CRASH_DUMP`、`PROC_VMCORE` 跟着没了），没有 `USER_NS`；`RANDOMIZE_BASE`、Yama、`SHADOW_CALL_STACK`、`INIT_STACK_ALL_ZERO`、`BPF_UNPRIV_DEFAULT_OFF` 和没有 `PROC_KCORE` 照旧。签名：QCM6490 参考机（`ref-t9-qcm6490-4g`）的 1434 个任务一个也没变，6T 的内核从 `do_fetch` 起重编一次。只配置过，没编译，没编进镜像。
     - 契约：`tools/kernel_contract_test.py` 的 `test_the_6ts_kernel_asks_for_it` 和 `test_the_6ts_kernel_asks_for_the_hardening`：6T 以前的配置（`SDM845_TODAY`）要了 `hardening` 时 4 个错误，加上片段 0 个错误、0 条警告，不要时只有 4 条警告。
     - 自测：「内核加固底线（模拟器）」改名「内核加固底线（模拟器、6T、QCM6490）」，`require-usb-host` 换成 `require-device`（`require-own-kernel`、`require-linux 6.12` 不变）：模拟器、6T、QCM6490 参考机的镜像上跑，开发机、6T 的 chroot（Nura 的内核）、GKI 的模拟器上跳过；kario-qcom 两块开发板的内核当时不带片段，它们的镜像上它不过（[13](13-prototype.md)；2026-12-24 起带了，用例又改名，见下面）。2026-12-24 在构建机上的 QEMU 镜像（`qemu-t9`）上和四个 sysctl 的用例一起通过（2/2，`KASLR enabled`，`heap alloc:on`），开发机上两个都跳过；6T 上**未上真机**。
     - 手机上的检查（KASLR 的种子、`mem auto-init`、四个 sysctl、`/proc/kcore` 和用户命名空间、分配时清零的代价）在 [47](47-6t-checklist-part1.md) §14.12（**未上真机**）。
     - 改 `phone-hardening.cfg` 或 `phone-lockdown.cfg`（注释也算），带它的每个内核都重编一次：`phone-hardening.cfg` 是模拟器、QCM6490 参考机、6T 的内核（2026-12-24 起还有 kario-qcom 开发板的）；`phone-lockdown.cfg` 在 `files/` 里，是每个带 `phone-kernel.inc` 的内核（GKI 测试层的也在内）。2026-12-24 两个文件的注释跟着改了（6T 也带片段；lockdown 只拒绝 `kexec_load`），所以这些内核各重编一次，配置不变；[17](17-app-sandbox.md) §0 也改了。
   - kario-qcom 两块开发板（**做了**，2026-12-24；**未上真机**：没有板子）：F(x)tec Pro1 X（`sm6115-fxtec-pro1x`）和一加 Nord N100（`sm4250-oneplus-billie2`），机型 `kario-qcom`，linux-yocto 从 arm64 的 defconfig 加 `phone-qcom.cfg` 配置。`linux-yocto_%.bbappend` 在 `phone-qcom.cfg` 之后给 `kario-qcom` 加上和 `qemuarm64`、`kario-qcm6490` 一样的三行（`FILESEXTRAPATHS:prepend:kario-qcom := "${THISDIR}/files-hardening:"`、`SRC_URI:append:kario-qcom = " file://phone-hardening.cfg"`、`PHONE_KERNEL_KCONFIG:append:kario-qcom = " hardening"`），同一项以片段为准。片段的每一项都照搬：QCM6490 也是 arm64 的 defconfig，带片段成立；这两块板子的驱动和开机都不用 kexec、`/proc/kcore`、用户命名空间；没有哪项要单给 kario-qcom 拿掉。
     - 构建机上（作业 wt-hardeningqcom-1d4c6192b1；自己的构建目录，`YOCTO_JOBS=16`）：`make kernel-contract CONFIGURE=1 SKU=kario-t9-sd662-2g` 116 秒（共享的 sstate，874 个任务里 861 个不用重跑），`do_phone_kernel_contract`（`--require ' hardening'`，16 个片段）和 `kernel-contract.py built` 都是第 1 档、0 个错误、1 条警告，`.config` 里片段的每一项都成立（arm64 的 defconfig 开着的 `KEXEC_CORE`、`CRASH_DUMP`、`PROC_VMCORE` 跟着 kexec 关掉）；换回以前的树配置一次 160 秒，0 个错误、8 条警告，7 条是加固的（usercopy、yama、kcore、kexec、user-ns、shadow-call-stack、init-on-alloc），这几项的值和 QCM6490 不带片段时一样，在那份 `.config` 上要 `hardening` 就是 7 个错误。剩下的一条两次都有：camera-buffers（arm64 的 defconfig 加 `phone-qcom.cfg` 没有 DMA-BUF 堆，libcamera 的软件 ISP 拿不到缓冲区），和加固无关，这次没动（2026-12-25 补上了，见下面的「DMA-BUF 堆」）。只配置，没编译进镜像。
     - 签名（`bitbake -S none virtual/kernel systemd-conf`，`bb.siggen.compare_sigfiles`）：只换 bbappend，模拟器（`qemu-t9`）和 QCM6490 参考机（`ref-t9-qcm6490-4g`）的 linux-yocto、6T（`oneplus-fajita-t9`）的 linux-sdm845 和各机型的 systemd-conf 签名都不变，只有 kario-qcom 的 linux-yocto 变（作业 wt-hardeningqcom-55aaa97cfc，每次跑完马上把 sigdata 拷出来，比里面的 taskhash：`qemu-t9` 4456 个任务、`ref-t9-qcm6490-4g` 1472 个、`oneplus-fajita-t9` 4031 个一个不差；`kario-t9-sd662-2g` 3802 个里差 46 个，是 linux-yocto 的 36 个和跟着它的 phone-initramfs、phone-fw 打包的任务，根因是 `SRC_URI`、`PHONE_KERNEL_KCONFIG` 和多出来的 `phone-hardening.cfg`）。
     - 契约：`tools/kernel_contract_test.py` 的 `test_the_kario_qcom_boards_kernel_asks_for_the_hardening`（kario-qcom 以前的配置要了 `hardening` 时 7 个错误，加上片段 0 个错误、0 条警告，没有 bbappend 的三行只有 7 条警告）、`test_meta_phone_gives_the_fragment_to_each_machines_linux_yocto_alone`（`kario-qcom` 的片段是 arm64 的那些加 `phone-qcom.cfg`、`phone-hardening.cfg`，加固的在最后）和 `test_the_emulators_own_needs`（`kario-qcom` 也要 `hardening`）；三个在以前的 bbappend 上都不过。
     - 自测：「内核加固底线（模拟器、6T、QCM6490）」改名「内核加固底线（每部手机）」，要求不变：kario-qcom 的镜像上也跑（**未上真机**），开发机上照旧跳过；[13](13-prototype.md) 的那一行和 [40](40-testing.md)、[46](46-qcm6490-checklist.md)、[47](47-6t-checklist-part1.md) 里的名字跟着改。
     - 注释：`phone-hardening.cfg`、`phone-lockdown.cfg`、`phone-hardening.conf` 和 `tools/kernel-contract.py` 的注释跟着改（kario-qcom 也带片段），和 bbappend 一起进来：带这两个片段之一的内核（模拟器、QCM6490、6T、kario-qcom、GKI 测试层的）和每个机型的 systemd-conf 各重编一次，配置不变（签名里只差这三个文件的校验和：`qemu-t9` 64 个任务、`ref-t9-qcm6490-4g` 51 个、`oneplus-fajita-t9` 62 个、`kario-t9-sd662-2g` 63 个，同一个作业）；`kernel-contract.py` 在 `vardepsexclude` 里，不重编。
     - 没做的：板子上的检查（KASLR 的种子：这两块板子的引导程序写不写 `kaslr-seed` 不知道；`mem auto-init`；四个 sysctl；分配时清零在 2 GB 的骁龙 662、460 上的代价），没有板子，**未上真机**。
     - DMA-BUF 堆（**做了**，2026-12-25；**未上真机**）：和加固无关，记在这里是因为上面配置时剩下的就是它。kario-qcom 的内核以前没有 DMA-BUF 堆，也没有 udmabuf（linux-yocto 6.18.54 里 arm64 的 defconfig 这几项一个都没开），契约警告 camera-buffers：libcamera 的软件 ISP（phone-camerad）拿不到缓冲区。`phone-qcom.cfg` 加上 QCM6490 参考机（kario-bsp 的 `phone-qcm6490.cfg`）和 6T（`phone-fajita.cfg`）开的同样四项：`DMABUF_HEAPS`、`DMABUF_HEAPS_SYSTEM`、`DMABUF_HEAPS_CMA`、`UDMABUF`，都是 `=y`，别的不加。
       - 构建机上（作业 wt-qcomdmaheap-4bd5a9a06c；自己的构建目录，`YOCTO_JOBS=16`）：`make kernel-contract CONFIGURE=1 SKU=kario-t9-sd662-2g`，只配置内核（874 个任务里 863 个不用重跑）。以前的 `phone-qcom.cfg`（和 d09b54ea 的逐字节一样）115 秒：`do_phone_kernel_contract`、`kernel-contract.py built` 和直接跑的 `kernel-contract.py check --tier 1 --require hardening` 都是第 1 档、0 个错误、1 条警告（camera-buffers），`.config` 里 `DMABUF_HEAPS`、`UDMABUF` 都没开。带上这四项 103 秒：三处都是 0 个错误、0 条警告，四项都是 `=y`（堆要的 `DMA_CMA` 本来就开着）。两份 `.config` 只差这四项，和 Kconfig 跟着它们默认打开的三项：`DMABUF_HEAPS_CMA_LEGACY`、`TEE_DMABUF_HEAPS`、`OPTEE_STATIC_PROTMEM_POOL`（后两项没有提示）。
       - QCM6490 和 6T：它们的内核在 `phone-qcom.cfg` 之后的片段里本来就开这四项、值一样，`.config` 不变（按代码；这次没配置它们）；`phone-qcom.cfg` 在它们的 `SRC_URI` 里，所以各重编一次。
       - 测试：`tools/kernel_contract_test.py` 的 `test_the_kario_qcom_boards_kernel_has_the_dma_buf_heaps`（kario-qcom 的片段开这四项，契约的 camera-buffers 在上面成立），在以前的 `phone-qcom.cfg` 上不过。
       - 没做的：编译进镜像；板子上的 `/dev/dma_heap/`、`/dev/udmabuf`；没有板子，**未上真机**。
  4. 第 2 档：§8.10.7 的 android12-5.10 模拟器加上片段（GCC 编的没有影子调用栈：一条警告）。

## 9. 开放的参考机（2026-11-26 调研和设计，硬件**未实现**）

> 状态：板子 `qcm6490-ref`、两个 SKU `ref-qwerty-qcm6490-4g`、`ref-t9-qcm6490-4g` 和产品层 `ref` 的文件 ✓；`sku.py check`、`gen` 通过；两个叠加层用 dtc 编译、`fdtoverlay` 合进主线 6.18 和 7.1-rc1 编出的 Fairphone 5 设备树 ✓，2026-12-16 起板子文件的 `dtb` 是底板自己的树（kario-bsp 的 `qcm6490-kario-ref.dtb`），构建里的 `fdtoverlay` 合进它 ✓（§9.12）；每个部件的驱动文件都在 6.18 和 7.1-rc1 的内核树里，compatible 对得上 ✓。Yocto 机型 `kario-qcm6490` 在 kario-bsp 里（这棵树 2026-12-16 起钉在有它的提交），三部的镜像编得出来（§9.12）；没有做出来的板子：硬件**未实现**，下面每一项在板子上都**未验证**。第三部翻盖的状态见 §9.10，三部的引导见 §9.11（设计，2026-12-03），声音和通话的声音见 §9.13（调研和设计，2026-12-13）。第一块板子上每项跑什么、应该看到什么、记到哪，在 [46](46-qcm6490-checklist.md)（2026-12-14，一项也没跑过）。

两部照着开源仓库就能自己做出来的键盘手机（第三部翻盖见 §9.10）：一部有诺基亚 E71 的意思（全键盘直板，横屏），一部有 N73 的意思（九宫格直板，竖屏）。用现在买得到的零件，硬件尽量配齐：前后摄像头、距离和光线传感器、USB-C、3.5 mm 耳机孔。文件里的名字都是中性的（`ref`、`qcm6490-ref`），不带诺基亚的商标。

### 9.1 新的 SKU，不是把 kario-* 的补全

`kario-*` 三个 SKU 是产品线（骁龙 662、460 的主线开发板，选型见内部文档 61），参考机另起一块板、两个 SKU，原因：

- 骁龙 662（SM6115）和 460（SM4250）在主线上**没有移动数据、没有摄像头**：IPA 驱动（`drivers/net/ipa/ipa_main.c`）认的是 msm8998、sdm845、sc7180、sdx55、sm6350、sm8350、sc7280、sdx65、milos、sm8550，没有 sm6115，`sm6115.dtsi` 只为 IPA 留了内存；camss 在 6.18、7.1-rc1 和 7.4-rc7 里都没有 sm6115（有的是 qcm2290，6.18 就有了）；venus 在 6.18 和 7.1-rc1 里也没有 sm6115，7.4-rc7 的 `sm6115.dtsi` 才有 venus 节点（`qcom,sm6115-venus`，用 `qcom,qcm2290-venus` 的数据），**未验证**。补全它们给不了参考机要的摄像头和上网。**这一条也关系到产品线：两块产品板在主线上只能打电话、发短信，不能用蜂窝数据，负责人要知道。**
- 改 `kario-*` 的板子就是改产品的决定，不是这件事该做的。
- 参考机的板子没有本层的机型（`kario-qcm6490` 在 kario-bsp 的 `meta-kario-qcm6490` 层里，这棵树钉的提交里就有，`make sku-check` 也查它的机型文件，§8.7.6、§9.12），和产品板分开，产品板的检查、构建一点不受影响。

### 9.2 SoC：为什么是 QCM6490

| SoC | 显示、GPU | 基带、移动数据 | 摄像头 | 视频硬件编解码 | 主线声卡 | 主线描述的整机 |
|-----|----------|--------------|-------|-------------|---------|-------------|
| SM6115（骁龙 662） | DPU ✓，Adreno 610 ✓ | MPSS ✓，IPA ✗ | camss ✗ | ✗（7.4-rc7 起有 venus 节点） | 只有 qrb4210-rb2 | F(x)tec Pro1 X（没有声卡节点） |
| SM4250（骁龙 460） | 同 SM6115 | 同 SM6115 | ✗ | ✗ | 同 SM6115 | 一加 Nord N100 |
| QCM6490（SC7280 家族） | DPU ✓，Adreno 643 ✓ | MPSS ✓，IPA ✓ | camss ✓（原始 Bayer，没有 ISP） | venus ✓ | `qcom,qcm6490-idp-sndcard`、Fairphone 5 的 | Fairphone 5、SHIFTphone 8、Particle Tachyon、高通 IDP；RB3 Gen 2（QCS6490） |

QCM6490 是 SC7280 家族的物联网版：以模组卖给小厂、承诺长期供货（Quectel 说 SG560D 供到 2036 年）；QCS6490 是没有基带的那一种，做不了手机。Fairphone 5 在 Nura 是 testing 一类，2026-09 起 sc7280-mainline 的 edge 内核能打电话、主摄经 libcamera 能用，声音（扬声器、麦克风）还是最大的问题；它 2026-01-12 停产了，但它的设备树是参考机的样板。骁龙 845（一加 6T）主线上什么都有，可只剩二手手机，买不到芯片或模组。2026-12-14 又看过参考机改用 4G 模组：没有改，因为手册里 4G 模组的待机电流和 SG560D-CE 只开 LTE 时差不多，而便宜的 4G 芯片在主线上缺的更多（§9.10.1）。

模组选 **Quectel SG560D-CE**（中国版，LGA 42.5 × 56.5 × 2.95 mm）：QCM6490、PMIC、内存和存储（UFS，§9.2.2）、5G / LTE Cat 18 / WCDMA 的射频（没有 GSM）、GNSS、Wi-Fi 6E 和蓝牙 5.2 都在上面，模组有 CCC、SRRC、NAL、CE、GCF 等认证（产品目录注明认证可能因型号而异，-CE 有哪些**未核实**）；底板上只剩外设、天线和电源。模组厂只给 Android，没有主线设备树。版本是机主 2026-12-14 定的：在国内卖的用 -CE，以后做海外版用 -EM（§9.2.3）。

#### 9.2.1 模组的公开资料（Quectel 产品目录，2026-12-14 读的）

来源：Quectel 的《移远通信产品手册》V8.5（中文）第 47 页（页脚印的是 44），「智能模组系列」，SG530C 和 SG560D 两列并排；机主 2026-12-14 从 Quectel 的官网下载的，PDF 不进仓库。只读 SG560D 那一列：从 PDF 复制出来的文字两列混在一起，这里按每段文字在页面上的横坐标分开（SG530C 在左，SG560D 在右）。内存那一行最容易读错：「集成」「分立」两组、五种配置（到 12 GB + 512 GB）都在左边，是 SG530C 的；SG560D 只有两种。不签保密协议能拿到的就是这一页：Quectel 的软件和设计资料（硬件设计手册、引脚定义、参考设计、固件）只在和公司签了保密协议以后给（2026-12-14 经机主转达），这家公司还没有（§9.2.4）。

| 项 | SG560D（目录写的） | 参考机 |
|-|-|-|
| 封装 | LGA，42.5 × 56.5 × 2.95 mm，约 17.5 g | 同上 |
| 网络 | 5G（3GPP R15，下行 4×4 MIMO、上行 2×2 MIMO），LTE Cat 18 | 按 LTE 和 VoLTE 设计（`ims`）；-CE 没有 GSM，打电话要 VoLTE（§9.2.3） |
| 版本 | -CE（中国）：5G n1/3/5/8/28/41/78/79，LTE B1/3/5/8/34/38/39/40/41，WCDMA B1/5/8，没有 GSM；-EM（欧洲、韩国、南非、拉美、澳大利亚、印度、新西兰、日本）：5G n1/3/5/7/8/20/28/38/40/41/77/78/79，LTE B1/2/3/4/5/7/8/12/17/18/19/20/26/28/32/34/38/39/40/41/42，WCDMA B1/2/4/5/6/8/19，GSM B2/3/5/8；-NA（北美）：5G、LTE，没有 WCDMA、GSM；-WF：只有 Wi-Fi 和蓝牙 | -CE（§9.2.3） |
| 处理器 | QCM6490，6 nm，Kryo 670（1 × 2.7 GHz、3 × 2.4 GHz、4 × 1.9 GHz），Adreno 643 @ 812 MHz，NPU 12.15 TOPS | |
| 内存和存储 | 4 GB LPDDR4X + 64 GB UFS，8 GB LPDDR4X + 128 GB UFS（没标哪个是默认） | 4 GB + 64 GB（§9.6）；存储是 UFS（§9.2.2）；没有 2 GB 的（§9.10.1），也没有 256 GB 的 |
| 系统 | Android 12/13/14/15，Ubuntu 20.04，Windows（规划中） | 主线内核（§9.12） |
| 供电 | 3.55–4.4 V，典型 4.0 V | 电芯的电压（§9.6） |
| 工作温度 | −35 ~ +75 °C | |
| 显示 | 1 路 4 通道 MIPI DSI（每通道 2.5 Gbps，最高 1200×2520 @ 144 fps）；Type-C 上 1 路 DP（4K @ 60 fps）；Wi-Fi 投屏 4K @ 60 fps；双屏异显 | 内屏 DSI 2 通道 ✓；翻盖的外屏在 SPI 上 |
| 摄像头 | 4 路 4 通道 MIPI CSI（每通道 2.5 Gbps），3 个 ISP | 直板 2 颗、翻盖 1 颗 ✓ |
| 触摸屏 | 电容式，I2C | 参考机的屏没有触摸 |
| 音频 | 要外置音频 codec 芯片 | WCD9370 ✓；它接的 SoundWire 目录没写（下表） |
| USB | 2：USB 3.1 Type-C（DP 1.4，USB 和 DP 同时）1 路，USB 2.0 Host（支持 OTG）1 路 | 下表 |
| I2C、SPI、I2S | 8、1、2（I2C 写着「用于摄像头、触摸屏、传感器等」） | 下表 |
| UART | 2（硬件流控，最高 4 Mbps；其中的调试口只给调试） | 蓝牙的 UART 在模组里面，底板不用别的 |
| SD | 1（SD 3.0，4 位 SDIO） | 不用 |
| (U)SIM | 2（1.8 / 2.95 V），双卡双待 | SN220 的 SWP 接 SIM 座的 C6（§9.14.3） |
| GPIO、PWM、ADC | 35、2、4 | 下表 |
| 电源键 | 1.8 V，内部上拉 | 顶上的电源键 |
| 马达驱动 | 1 | 不用：振动是 I2C 上的 DRV2605L |
| 闪光灯 | 1 | PM8350C 的闪光灯 ✓ |
| 指示灯 | 没有（目录写「/」） | 下表 |
| 天线 | 8：蜂窝 5，Wi-Fi 和蓝牙 1，Wi-Fi MIMO 1，GNSS 1（目录不分版本） | 同 §9.6 ✓；-CE 的 5 个蜂窝口各管哪些频段，公开的硬件设计手册 V2.0 写了（§9.2.3 的「天线口」） |
| 无线 | Wi-Fi 2.4 / 5 / 6 GHz 802.11ax（DBS，2×2 MU-MIMO），蓝牙 5.2，GNSS：GPS、GLONASS、北斗、NavIC、Galileo、QZSS、SBAS，L1 + L5 | |
| 充电 | 模组里有充电芯片和电量计 | PM7250B ✓ |
| 认证 | CCC、SRRC、NAL、Verizon（规划中）、AT&T、T-Mobile、UKCA、CE、RCM、GCF、PTCRB、FCC、IC（注：可能因型号而异） | §9.2.3 |

板子文件的 `[module]`（§2）记模组的 I2C、SPI、I2S、USB 有几条，部件的 `on` 记占的是哪一条，`sku.py check` 照它们核对（`tools/sku_test.py` 的 `test_module`：翻盖的 eSE 换到第二条 SPI、多一个接第三个 USB 的部件、加到三条 I2S、键盘单独一条 I2C 而模组只有两条，都报错）。两块板子对着模组的每一种：

| 总线 | 模组 | 直板（`qcm6490-ref`） | 翻盖（`qcm6490-flip`） | 冲突和处理 |
|-|-|-|-|-|
| I2C | 8 | 3：i2c9（键盘 TCA8418、VCNL4040、BMA400、DRV2605L、SN220），cci0_i2c0（IMX258、DW9714），cci1_i2c0（OV8858） | 2：i2c9（同左，SN220 选装），cci0_i2c0 | 没有冲突：摄像头的 CCI 也算进 8 条，还空着 5 条。所以键盘可以单独一条（可信界面要的，机主 2026-12-13 14:00 第 4 件，默认第一批不做），NFC 也不用和键盘挤一条（§9.14.3）；改不改看硬件设计公司加不加钱。哪几条引出来、在哪个脚看硬件设计手册 |
| SPI | 1 | 1：spi10（SN220 的 eSE） | 1：spi10（外屏，和选装的 SN220 的 eSE） | 翻盖的 eSE 只能和外屏共用 spi10，两个都用 GPIO 片选（§9.14.4）；用别的 QUP 不行，`sku.py check` 也不收第二条 SPI |
| I2S | 2 | 1：PRIMARY MI2S（MAX98357A） | 1：同左 | 没有冲突 |
| USB | 2 | 1：USB-C 口（usb_1） | 2：USB-C 口，usb_2（OK 键的指纹） | 没有冲突，翻盖两个都用了；目录的「USB 2.0 Host」是不是 usb_2 看手册 |
| PWM、指示灯 | PWM 2，没有指示灯 | LPG 3 路：通知灯、键盘背光、屏的背光的 PWM | LPG 4 路：外屏的 VCOM、键盘背光、外屏的前光、内屏的背光的 PWM | **可能冲突**：目录只写 2 路 PWM、没有指示灯。2 路 PWM 是不是 PM8350C LPG 的通道、LPG 别的通道和灯的电流输出引没引出来**未核实**（§9.2.4）。只有 2 路时：直板的给屏的背光和键盘背光，通知灯接 GPIO（gpio-leds，只能亮灭）；翻盖的给外屏的 VCOM（要挂起时还走的 32 kHz 时钟，只能是 LPG）和内屏的背光，键盘背光和前光接 i2c9 上的一颗 I2C 灯驱动（比如 TI LP5562，主线的 `drivers/leds/leds-lp5562.c`；**未选定**）。灯在 sysfs 的名字由设备树定，`[leds]`、`keyboard_backlight` 不用改 |
| GPIO | 35 | 键盘的中断 77，屏的复位 44，SN220 的 89、92（和 91），音量加，摄像头的复位和电源 | 再加外屏的使能 82、合盖 90、指纹的开关 83、eSE 的片选 | 个数够；号是 SoC 的（照 Fairphone 5 的树选，底板的树照它们写），要换成模组引出来的（在不在 PDC 的唤醒表里也要看），看手册（§9.2.4） |
| SoundWire | 目录没写 | WCD9370 | 同左 | 目录写要外置 codec，QCM6490 的外置 codec（WCD937x）走 SoundWire；引没引出来看手册（§9.2.4）。没有的话换一颗 I2S 的 codec，占第二条 I2S，声卡和 UCM 配置（§9.13）重写 |

#### 9.2.2 存储：UFS

机主 2026-12-13 14:05 第 2 件（模组用 UFS 还是 eMMC：弄清楚以前两种都编进内核，知道以后去掉另一种）由目录答了：两种配置都是 UFS。所以：

- 内核：kario-bsp 的机型去掉了编进内核的 eMMC（§9.2.5，2026-12-15）；UFS 和它的 PHY 照旧编进内核。
- 用户数据加密：UFS 的板子用 `iv_ino_lblk_64`（[43](43-phone-partitions.md) §11.2）。板子的 `[storage] crypt` 等打开加密的那一步再写：今天没有一块板子写它，写了镜像就变了。
- 分区表按 UFS 的 LUN 排（[43](43-phone-partitions.md) §8.8.3）；LUN 的布局等 Quectel 的分区表。Kario 的几行在 `userdata` 所在的 LUN 上：`boot_a/b`、`vbmeta_a/b`、`vbmeta_system_a/b`、`super`、`state`、留给元数据加密的 16 MiB `metadata`（负责人 2026-12-19，今天什么都不用它）和 `userdata`。
- 容量：4 GB 的配置是 64 GB，8 GB 的是 128 GB。

#### 9.2.3 版本：-CE，海外版以后用 -EM

机主 2026-12-14 11:50 定的：在国内卖的三部参考机用 **-CE**（中国版），不用文件原来写的 -EM。**-EM 留给以后的海外版**：它是欧洲、韩国、南非、拉美、澳大利亚、印度、新西兰、日本的版本，目录上它的频段包含 -CE 的全部，另有 GSM；做海外版时照下表的 -EM 一列换（板子文件的 `name` 或者一块自己的板子文件、运营商、认证、天线的匹配）。签了保密协议以后问 Quectel 两个版本的运营商配置和价钱差（§9.2.4 第 9 条）。

名字同一天改了：板子文件 `qcm6490-ref`、`qcm6490-flip` 的 `name` 和开头的注释，本文，[43](43-phone-partitions.md) §8.8，[46](46-qcm6490-checklist.md)，[28](28-battery.md) §13.1，README 都写 -CE（`tools/sku_test.py` 的 `test_module_variant` 看着板子文件和文档）。板子文件的 `[module]` 写 `Quectel SG560D`、不带版本：目录的接口一行不分版本，海外版用同一块底板时不用改它。kario-bsp 只写 SG560D（机型文件的说明），不用改；内部文档里的另改。

除了名字，版本还改了这些：

| 什么 | -CE（参考机） | -EM（以后的海外版） | Kario 这边 |
|-|-|-|-|
| 频段 | 5G n1/3/5/8/28/41/78/79，LTE B1/3/5/8/34/38/39/40/41，WCDMA B1/5/8 | 多 5G n7/20/38/40/77，LTE B2/4/7/12/17/18/19/20/26/28/32/42，WCDMA B2/4/6/19，GSM B2/3/5/8 | 板子文件、SKU 和基带的配置都不列频段：用哪些由基带固件定（按模组的版本签，§9.7 第 1 步）。kario-bsp 的 `pdc-carriers`（`phone-qcom-pdc` 给哪几家运营商激活基带的配置）只有国内的中国移动、联通、电信、广电，和 -CE 合；海外版要加那里的运营商 |
| 2G、3G | 没有 GSM；3G 只有 WCDMA | GSM、WCDMA | 见表下「打电话」 |
| 天线 | 目录的天线一行不分版本：8 根，其中蜂窝 5 根 | 同左 | 个数照旧（§9.6）；两个版本频段的两头差不多（-CE 从 n28 的 703 MHz 到 n79 的 5 GHz，-EM 从 B12 的 699 MHz 到 n79），-CE 少的在中间，天线覆盖的范围不变，匹配照 -CE 的频段调。5 个蜂窝口各管什么见表下「天线口」；关掉 NR 时能不能少接几根**未核实**（§9.2.4 第 11 条） |
| 认证 | 国内卖要 CCC、SRRC 和进网许可（NAL）；目录注明认证可能因型号而异，-CE 有哪些**未核实** | CE、GCF 等 | 整机的认证（§9.7 第 8 步） |
| 价钱 | **未查** | 分销价 2026-11 约 257 美元 | §9.6 的模组一行照 -EM 的估 |

**天线口**：-CE 的 5 个蜂窝天线口，照公开的硬件设计手册 V2.0（2024-03-05，§9.2.4 开头的那份）表 36「Pin Definition of Cellular Network Interfaces of SG560D-CE」；签了保密协议以后对最新版。LB 是低频，MHB 是中高频；TRX 收发，PRX 主集接收，DRX 分集接收，MIMO 是 4×4 接收多出来的两路：

| 口 | 脚 | 5G NR | LTE | WCDMA |
|-|-|-|-|-|
| ANT0 | 211 | LB DRX、MHB TRX（n41 是 DRX） | LB DRX、MHB TRX（B38、B41 是 DRX） | LB DRX、MHB TRX |
| ANT1 | 220 | n78/n79 TRX | 不用 | 不用 |
| ANT2 | 244 | n1 PRX MIMO、n78/n79 PRX MIMO、n41 DRX MIMO | MHB PRX MIMO | 不用 |
| ANT3 | 268 | n1 DRX MIMO、n78/n79 DRX MIMO、n41 PRX MIMO | MHB DRX MIMO | 不用 |
| ANT4 | 280 | LB TRX、MHB DRX（n41 是 TRX）、n78/n79 DRX | LB TRX、MHB DRX（B38、B41 是 TRX） | LB TRX、MHB DRX |

也就是说：LTE 和 WCDMA 的发射和接收都在 ANT0、ANT4；ANT2、ANT3 给 LTE 的中高频加上 4×4 接收；ANT1 只给 NR。手册还写 -CE 的 NR 在 NSA 和 SA 都是 1T4R（n41、n78、n79），目录写的「上行 2×2 MIMO」不是 -CE 的。所以关掉 NR、只用 LTE 时，底板也许能少接几根（ANT1 用不上，ANT2、ANT3 只多 LTE 中高频的 4×4 接收）；能不能不接、不接的口怎么办**未核实**，等 Quectel 回答（§9.2.4 第 11 条）。机主 2026-12-19 定了出厂只开 LTE 和 WCDMA、设置里没有 5G（没回答的照推荐的选项；板子的 `[modem_modes]`，§2），天线的个数（§9.6）还是先照旧，等 Quectel 回答。

**打电话**：LTE、5G 上打电话要么走 IMS（VoLTE、VoNR），要么回落到电路域（CSFB）。-CE 能回落的只有 WCDMA：国内只有联通用过 WCDMA，联通、电信都关了 2G、3G（[39](39-oneplus-6t.md) §2）；中国移动的电路域是 GSM（它的 TD-SCDMA，-CE 也没有）。所以在 -CE 上 **IMS 注册不上就打不了电话**，中国移动的卡也一样：6T 上中国移动的卡打通的那几通可能回落到了 2G（[04](04-ui-language-telephonyd.md) 的「VoLTE（IMS）」，**未验证**），-CE 没有这条退路。紧急电话也是：-CE 上只能走 IMS 的紧急呼叫（基带要的紧急承载由 81voltd 经 ModemManager 开，telephonyd 当它是 IMS 的、不断开，§8.8）或者 WCDMA；没有 SIM 卡时国内的网络收不收 LTE 的紧急附着**未核实**。telephonyd 不用改：走 IMS 还是电路域由基带定，通话失败时怪 IMS（`ims_blame`）和拨号前那行「回落到 2G 或 3G 才打得通」的日志对 -CE 也对（只是没有 2G）。板子的制式（`[modem_modes]`，§2）留着 WCDMA，回落的路还在；不开 5G，也就没有 VoNR。ModemManager 1.24 打紧急电话和别的电话一样（`mm-call-qmi.c` 拨号只带号码，`mm-iface-modem-voice.c` 写明它不分紧急和普通；Kario 的补丁 0042 起，基带没注册时给紧急呼叫带上呼叫类型「紧急」，[04](04-ui-language-telephonyd.md)「QMI 基带上的紧急呼叫类型」，SG560D-CE 上**未核实**），不为它改制式，telephonyd 有电话时也不改；基带为紧急电话会不会离开设好的制式（比如到 5G NR 上打）是基带的事，**未核实**（要问 Quectel）。板子照旧写 `ims = "81voltd"`，`test_module_variant` 也看着；在板子上怎么核对见 [46](46-qcm6490-checklist.md) §6.2。

#### 9.2.4 还要保密协议才知道的

目录答不了、要等硬件设计手册、引脚定义、参考设计和固件的（§9.10.10 的待机电流引的硬件设计手册 V2.0（2024-03-05，Released）是公开的：模组的 FCC 备案里有一份，[fccid.io 上的 PDF](https://fccid.io/m/d319a7af8d87437f6df89eb19fdf19f0c3393dca9a96ec4c821b482172c64e8b.pdf)，可以用；下面前几条可以先拿它查，签了协议再对最新版）：

1. 8 条 I2C、1 条 SPI、2 条 I2S、2 个 USB 各是 SoC 的哪个控制器、在模组的哪个脚；8 条 I2C 算不算摄像头的 CCI。板子文件和底板的树里照 Fairphone 5 的树选的标签（i2c9、spi10、usb_2、cci0_i2c0、cci1_i2c0、PRIMARY MI2S）要换成它们，`[module]` 的条数不变。
2. 35 个 GPIO 是 SoC 的哪几个、什么电平、开机时的默认状态、在不在 PDC 的唤醒表里：键盘的中断（77）、SN220 的 89、91、92、外屏的使能（82）、合盖（90）、指纹的开关（83）、音量加，翻盖 eSE 的片选。
3. 2 路 PWM 是哪个 PMIC 的哪几路；LPG 别的通道、PM8350C 的灯的电流输出引没引出来（§9.2.1 的「PWM、指示灯」）。
4. WCD9370 的 SoundWire（和它的复位、电源、MBHC 的脚）引没引出来；PRIMARY MI2S 是哪几个脚（§9.13.4）。
5. 闪光灯接口是不是 PM8350C 的闪光灯；马达驱动是什么。
6. SIM 的电源能不能经外面的开关（SN220 接管），有没有给外设的时钟输出（§9.14.5）。
7. UFS 的 LUN 布局、分区表、启动链和 firehose（[43](43-phone-partitions.md) §8.8）；熔丝的状态，XBL 加不加载我们签的 ABL（§9.7 第 2 步）。
8. ADSP 的音频固件是 APR 还是只有 GPR（§9.13.4）；看门狗归谁（§9.3）。
9. -CE 的基带固件和运营商配置（国内四家的 VoLTE、VoNR）、IMS 的紧急呼叫（没有 SIM 卡时也算）、CCC、SRRC、NAL 认证，和 -EM 的价钱差（§9.2.3）。
10. 电池：充电的参数（在 ADSP 的固件里），模组在多低的电压关机（§9.6）。
11. 天线：5 个蜂窝口各管哪些频段，公开的手册 V2.0 写了（§9.2.3 的「天线口」），要对最新版。还要问的是关掉 NR、只用 LTE 时 ANT1–ANT3 能不能不接：不接的口怎么端接（接 50 Ω 负载还是空着），基带要不要改配置（不再用 4×4 接收），LTE 的灵敏度差多少，CCC、SRRC、进网许可的认证认不认。
12. 视频编解码器（Venus）的固件：给 SG560D-CE 签过名的 `venus.mbn`（模组开着安全启动，Linux 只加载得了签过名的；venus 起不来，网页的 H.264、HEVC 就放不了，[14](14-tui-route-and-app-framework.md) §5）；它在模组的固件里叫什么（板子文件的 `[firmware]` 照 Fairphone 5 的写成 `venus.mbn`，叠加层把节点的 `firmware-name` 指向 `qcom/qcm6490/kario-ref/venus.mbn`）、是哪一版、和 6.18 的 venus 驱动对不对得上；TrustZone 让不让 Linux 经 PAS 加载、启动它。

#### 9.2.5 kario-bsp 的任务：内核去掉 eMMC（wtb-qcm6490dropemmc，2026-12-15 做了，**未上真机**）

UFS 定了（§9.2.2），`kario-qcm6490` 机型照 14:05 第 2 件去掉 eMMC：

- `phone-qcm6490.cfg`：光删掉片段里的 `CONFIG_MMC`、`CONFIG_MMC_BLOCK`、`CONFIG_MMC_SDHCI`、`CONFIG_MMC_SDHCI_PLTFM`、`CONFIG_MMC_SDHCI_MSM` 不够：6.18 的 arm64 defconfig 自己就把 `CONFIG_MMC`、`CONFIG_MMC_SDHCI`、`CONFIG_MMC_SDHCI_PLTFM` 和 `CONFIG_MMC_SDHCI_MSM` 编进内核（`MMC_BLOCK` 默认跟着 `MMC`；2026-12-14 在构建机的内核源码上查的），删了 eMMC 照样编进去。所以片段写 `CONFIG_MMC_SDHCI_MSM=m`（高通的 SDHCI 当模块，以后有 SD 卡座时照别的零件那样加载），别的 `CONFIG_MMC*` 行删掉（defconfig 照样给，别的平台的驱动也靠它们），注释改成只有 UFS。
- 机型文件：`PHONE_KERNEL_KCONFIG` 去掉 `CONFIG_MMC_SDHCI_MSM=y`，注释的「UFS with its PHY, or eMMC」改成只有 UFS。
- 底板的设备树（`qcm6490-kario.dtsi`）：不打开 `&sdhc_1`（eMMC 的控制器；它的 `vmmc-supply` 是 L7B，和 UFS 的 VCC 同一个稳压器）。以后要 SD 卡座就用 `sdhc_2`（目录的 1 路 SDIO）。
- kario-bsp 的测试跟着改：`tests/qcm6490-machine-test.py` 的 `CONFIG_MMC_SDHCI_MSM`，`tests/qcm6490-carrier-dt-test.py` 的「UFS or eMMC」（`sdhc_1`）。可以一起改的：`99-qcomtee-rpmb.rules` 里 `mmcblk0rpmb` 那条和 `qteesupplicant` drop-in 里 eMMC 的 RPMB（UFS 上用不着，留着也没害处；改了 `tests/qtee-test.py` 的 `RPMB_NODES` 跟着改）。设备树和配置片段里还写着的 PN7150 是 wtb-nfcrawnci 的事，不在这里改。
- 核对：kario-bsp 的 `make test`；这棵树的 `make sku-check`（`sku.py check` 读机型的 `PHONE_KERNEL_KCONFIG`，§8.7.3）；三部的镜像编一次，内核的契约任务过、`.config` 里是 `CONFIG_MMC_SDHCI_MSM=m`。上板子以前只能核对配置。
- 做了（2026-12-15，kario-bsp 的工作树，pin-21a0a4f 起钉的 kario-bsp 里都有）：上面几条照做，可选的两处 RPMB 也去掉了（只剩 UFS 的两个 bsg 节点）。`kario-qcm6490` 的内核编了一次：`.config` 比原来只差 `CONFIG_MMC_SDHCI_MSM` 从 `y` 变 `m`，内核的契约过，两块底板的设备树里 `sdhc_1`、`sdhc_2` 都没打开；QEMU 和 6T 的 `.config` 前后逐字节一样。kario-bsp 的 `make test` 和这棵树的 `make sku-check` 过。三部的镜像没编（那个任务只编内核）。**未上真机**。

### 9.3 两部共用的硬件

接口一列是部件接在哪；「主线驱动」是 compatible 和驱动源文件（6.18、7.1-rc1 里都在）；「Kario」是我们这边用不用得上。

| 部件 | 型号 | 接口 | 主线驱动 | Kario | 状态 |
|------|------|------|---------|-------|------|
| 基带和它的 GNSS | QCM6490 MPSS（模组上） | SoC | `qcom,sc7280-mpss-pas`，`drivers/remoteproc/qcom_q6v5_pas.c` | telephonyd 的 `modemmanager` 后端，`gnss = "modemmanager"`，VoLTE 由 81voltd（`ims`） | **未验证** |
| 移动数据 | QCM6490 IPA | SoC | `qcom,sc7280-ipa`，`drivers/net/ipa/ipa_main.c` | 和 6T 一样经 ModemManager | **未验证** |
| GPU | Adreno 643 | SoC | `qcom,adreno`，`drivers/gpu/drm/msm/adreno/adreno_device.c` | `gpu = true`（网页用 GPU）；`gpu_driver = "msm"`（显示和 GPU 是一个 msm 设备，和 6T 一样：镜像检查 `phone-gpu` 按它找 Mesa 的 freedreno，§9.12）；phone-paint 默认不走 GPU | **未验证** |
| 显示控制器 | QCM6490 DPU、DSI | SoC | `qcom,sc7280-dpu`，`drivers/gpu/drm/msm/disp/dpu1/dpu_kms.c` | 叠加层接屏（§9.4） | 叠加层合进去 ✓，**未上真机** |
| 视频编解码 | Venus | SoC | `qcom,sc7280-venus`，`drivers/media/platform/qcom/venus/core.c` | 网页视图在它上面解网页的 H.264、HEVC（有状态的 V4L2，GStreamer 的 `v4l2h264dec`、`v4l2h265dec`；带 MP4 网页的镜像，[14](14-tui-route-and-app-framework.md) §5），`phone-qcom.cfg` 编进 `CONFIG_VIDEO_QCOM_VENUS=m`，`tools/sku.py` 查；要给模组签过名的 `venus.mbn`（§9.2.4 第 12 条）。照 6.18.54 的源码，认 SC7280 的只有 venus（iris 到 7.1 才认，两个驱动的解码节点 udev 都交给网页视图）；它加载节点的 `firmware-name`，即 `qcom/qcm6490/kario-ref/venus.mbn`，没有就加载 `qcom/vpu-2.0/venus.mbn`（照源码**推断**）。mediad 仍用 ffmpeg 软件解码，硬件编码**未实现** | **未上板子** |
| Wi-Fi | WCN6750（模组上） | SoC | `qcom,wcn6750-wifi`，`drivers/net/wireless/ath/ath11k/ahb.c` | 不要板子专门的东西 | **未验证** |
| 蓝牙 | WCN6750 | UART | `qcom,wcn6750-bt`，`drivers/bluetooth/hci_qca.c` | 同上 | **未验证** |
| 声卡 | QCM6490 LPASS，ADSP 跑安卓的 APR 固件（§9.13） | SoC | `fairphone,fp5-sndcard`（先借 Fairphone 5 的），`sound/soc/qcom/sm8250.c` | 板子的 `[audio]`（设计的值，`unverified`）和 kario-bsp 的 UCM 配置（补丁，§9.13.3）；通话的声音还要内核的 q6voice（主线没有，kario-bsp 移了 sc7280-mainline 的）和 q6voiced | **未上真机**；板子文件 2026-12-16 起用底板的树：直板的声卡有通话的 `VoiceMMode1`，翻盖的只有扬声器，听筒和麦克风等原理图（§9.13.4） |
| codec 和耳机孔 | WCD9370，3.5 mm 四段插孔，MBHC 检测插拔和线控键 | SoundWire | `qcom,wcd9370-codec`，`sound/soc/codecs/wcd937x.c`、`wcd-mbhc-v2.c` | 听筒（EAR）和底部的麦克风（ADC1）在 UCM 配置里；audiod 读插孔、往耳机切（[20](20-audio.md) §12），这块板子的配置和 `[audio]` 还没有耳机 | 听筒、麦克风**未上真机**；耳机 Kario **未实现**；模组引不引出 SoundWire **未核实**（§9.2.1） |
| 扬声器功放 | MAX98357A | I2S（PRIMARY MI2S，§9.13.2） | `maxim,max98357a`，`sound/soc/codecs/max98357a.c` | 经声卡（`Speaker`、`Speaker1`） | **未验证**；底板的树里有它（两块板子），SD_MODE 的接法和 PRIMARY MI2S 在模组的哪几个脚**未核实**（§9.13.4 第 2 步） |
| 后摄像头 | Sony IMX258，13 MP | CSI-2，控制走 CCI | `sony,imx258`，`drivers/media/i2c/imx258.c` | camss 出原始 Bayer：mediad 经 phone-camerad 开它，libcamera 的软件 ISP 去马赛克（§8.4；给 6T 写的，**未上真机**） | **未验证** |
| 对焦马达 | DW9714 | I2C（CCI） | `dongwoon,dw9714`，`drivers/media/i2c/dw9714.c` | phone-camerad 按对比度扫镜头对焦 | **未验证** |
| 前摄像头 | OmniVision OV8858，8 MP | CSI-2 | `ovti,ov8858`，`drivers/media/i2c/ov8858.c` | 同后摄像头 | **未验证** |
| 摄像头接收 | CAMSS | SoC | `qcom,sc7280-camss`，`drivers/media/platform/qcom/camss/camss.c` | 同后摄像头 | **未验证** |
| ISP | Spectra | SoC | **主线没有驱动**（`driver = "none"`） | — | 没有 |
| 闪光灯 | PM8350C 的闪光灯 | SPMI | `qcom,spmi-flash-led`，`drivers/leds/flash/leds-qcom-flash.c` | 手电筒：`[leds] torch = "white:flash"`（设计的名字，`unverified`），Shell 只用它的手电筒模式（§9.3.1）；相机的闪光灯**未实现** | kario-bsp 的底板的树打开了 `pm8350c_flash`（2026-12-18：一颗灯，第一个通道，100 mA，设计的，等原理图），pin-ba7192f 起在这棵树钉的 kario-bsp 里（下面「QCM6490 参考机」）；手电筒**未上真机** |
| 光线和距离 | Vishay VCNL4040 | I2C | `vishay,vcnl4040`，`drivers/iio/light/vcnl4000.c` | 自动亮度读光线（`light_sensor = "vcnl4000"`）；通话贴着耳朵时 Shell 读距离（`in_proximity_raw` 对 `in_proximity_nearlevel`，设备树要写 `proximity-near-level`，§8.6.1），贴着脸时关掉面板、触摸不理 | 光线、距离、贴脸灭屏**未验证**（板子还没做） |
| 加速度计 | Bosch BMA400（带计步） | I2C | `bosch,bma400`，`drivers/iio/accel/bma400_i2c.c` | Shell 经 IIO 读三个轴（`in_accel_*_raw` 乘 `in_accel_scale`，按设备树的 `mount-matrix` 转到屏幕的轴）和步数（`in_steps_input`）：应用的方向和计步、系统相机转正照片、抬起唤醒（§8.6.2）；不当唤醒源（§9.10.10） | 单元测试对着假的 IIO 目录 ✓，开发机的模拟 ✓；轴的正负、安装矩阵**未验证**，**未上真机** |
| 振动 | TI DRV2605L 加线性马达 | I2C | `ti,drv2605l`，`drivers/input/misc/drv260x.c` | hal/vibrator 走输入设备的 `FF_RUMBLE` | **未验证** |
| NFC 和安全芯片 | NXP SN220：NFC 控制器加 eSE，一颗芯片；经 SWP 接 SIM 卡（§9.14） | I2C（i2c9 的 0x28），中断 GPIO 89，使能 GPIO 92；eSE 走 SPI（spi10，模组唯一的一条，§9.2.1）；SWP1 接 SIM 座的 C6 | **主线没有驱动**（`driver = "none"`）：NXP 树外的驱动，kario-bsp 的配方 `nxpnfc` 编成模块 `nfc_i2c`（`NXPNFC_I2CDriver`，`nxp,sn-nci`，出 `/dev/nxp-nci`）和 eSE 的 `p73`（`NXPESE_SPIDriver`，`nxp,p61`，出 `/dev/p73`），内核建的两个节点都是 root 的、0600，kario 的 udev 规则再把它们交给 phone-nfcd 的组（0660，§9.14.6）；主线的 `nxp-nci`（`nxp,nxp-nci-i2c`，`drivers/nfc/nxp-nci/i2c.c`，6T 的 PN553 用它）只经内核的 NFC 子系统（没有卡模拟，原来的 PN7150 因此只能读卡），认不认 SN220 **未验证** | `nfc = "nci:/dev/nxp-nci"`：phone-nfcd 的 NCI 后端，eSE 和 SWP 上的 SIM 卡各是一个 NFCEE，`se` 卡按 `se_reader` 路由（[30](30-nfc.md) §6.4）；`nfc_ese = "spi:/dev/p73"`：应用经 eSE 的 SPI 开 `eSE1` 的通道（[30](30-nfc.md) §6.4）；驱动和设备树 kario-bsp 编好了（wtb-nfcrawnci，§9.14.6） | 选定（2026-12-13）；接线**未验证**；nfcd 这一层对着假控制器 ✓，eSE 的 SPI 对着假 eSE ✓；驱动和设备树编进了 `ref-t9-qcm6490-4g` 的镜像（2026-12-14）；都**未上真机** |
| 充电、电量计、USB-C | PM7250B（模组上），经 ADSP 的 pmic_glink | SoC | `qcom,qcm6490-pmic-glink`，`drivers/soc/qcom/pmic_glink.c`、`drivers/power/supply/qcom_battmgr.c`、`drivers/usb/typec/ucsi/ucsi_glink.c` | hal/power 读 `power_supply`；ADSP 的电池管理服务起来以前和 ADSP 重启时每个属性都答 `EAGAIN`（`Supply.NotReady`）：充电程序等它，Shell 沿用电池最后一次答的读数（[28](28-battery.md) §1、§10） | **未验证** |
| RTC | PMK8350 | SPMI | `qcom,pmk8350-rtc`，`drivers/rtc/rtc-pm8xxx.c` | `[rtc]` 只读、存偏移 | **未验证** |
| 通知灯、键盘背光 | PM8350C LPG：通道 1 白色通知灯，通道 2 键盘背光，PWM 3 给屏的背光，通道 3 空着 | SPMI | `qcom,pm8350c-pwm`，`drivers/leds/rgb/leds-qcom-lpg.c` | `[leds] notify = "white:status"`，`keyboard_backlight = "white:kbd_backlight"` | **未验证**；模组只写 2 路 PWM、没有指示灯，LPG 引出来几路**未核实**（§9.2.1） |
| 屏的背光 | pwm-backlight，接一颗 PWM 调光的升压 LED 驱动芯片（自己不要驱动，型号按屏的灯串选，**未选定**） | PWM | `pwm-backlight`，`drivers/video/backlight/pwm_bl.c` | `backlight = "backlight"` | **未验证** |
| 电源键、音量减 | PMK8350 的 KPDPWR、RESIN | SPMI | `qcom,pmk8350-pwrkey`，`drivers/input/misc/pm8941-pwrkey.c` | `power_key = true`（顶上的电源键，挂断键不兼） | **未验证** |
| 音量加 | GPIO 上的按键 | GPIO | `gpio-keys`，`drivers/input/keyboard/gpio_keys.c` | `keys.toml` 的 `vol-up` | **未验证** |
| 指纹 | 不装 | — | 主线没有指纹子系统，libfprint 只认 USB 的传感器 | `fingerprint` 不写 | 没有 |
| 看门狗 | SoC 的 APSS 看门狗：高通的引导链上归 Gunyah 虚拟机管理器（`sc7280.dtsi` 里是 `reserved`，Fairphone 5 的树和底板的树都不改，只有 ChromeOS 的 SC7280 板子打开它） | SoC；Gunyah 自己的看门狗经 SMCCC | Gunyah 的 `drivers/watchdog/gunyah_wdt.c`（Linux 7.2），kario-bsp 补进 linux-yocto 6.18（meta-kario-qcm6490 的补丁 0007 到 0009：驱动、qcom_scm 的 `gunyah-wdt` 设备、7.4-rc3 的修正：挂起醒来后重新设上，不然第一次挂起以后就一直关着），内置（`phone-qcm6490.cfg` 的 `CONFIG_GUNYAH_WATCHDOG=y`，systemd 开机打开 `/dev/watchdog0` 时它已经在）。qcom_scm 只在虚拟机管理器答的是 Gunyah 的 UUID、又没有打开的 `qcom,kpss-wdt` 或 `arm,sbsa-gwdt` 节点时建这个设备；APSS 看门狗的节点还是 `reserved`，`qcom,kpss-wdt` 的 `drivers/watchdog/qcom-wdt.c`（`QCOM_WDT=m`）不绑定 | `[watchdog]`（2026-12-14）：`max_timeout = 32`、`runtime = "30s"`、`pretimeout = "10s"`、`reboot = "30s"`，和 6T 一样。Gunyah 的看门狗收 1 到 32 秒（毫秒数 16 位，0x8000 以上保留）：`max_timeout = 32` 就是它的，`runtime`、`reboot` 的 30 秒在里面，systemd 重启时默认的 10 分钟它不收。它没有 bark 中断，也就没有预超时：systemd 259 为板子的 `pretimeout` 在开机时记一条警告（`Watchdog: failed to read pretimeout governor: No such file or directory`），看门狗照常按 30 秒的超时运行（[28](28-battery.md) §7）；`pretimeout` 先留着，等知道板子会不会改用有 bark 的 qcom_wdt（引导链把 APSS 看门狗留给 Linux、底板的树打开节点时；32764 Hz 的睡眠时钟上 20 位的计数，也是最长 32 秒）。它不报 `bootstatus`，`hal/lastboot` 认不出看门狗的复位。引导链不给这个服务时没有看门狗设备：systemd 259 照常运行，开机的第一个事务做完时记一条警告（`Failed to open any watchdog device before the initial transaction completed`） | 驱动 2026-12-15 编进内核（kario-bsp 的测试拿一个假的 Gunyah 跑驱动：30 秒不喂才复位、挂起醒来后重新设上），**未上真机**；模组的引导链给不给 Gunyah 的看门狗（或把 APSS 看门狗留给 Linux）要问 Quectel；`runtime`、`pretimeout`、`reboot` 标在 `unverified` 里 |

`sku.py parts qcm6490-ref` 打出板子文件里的这张清单。

#### 9.3.1 手电筒

手电筒是相机闪光灯的 LED 用手电筒模式（torch mode）点亮（2026-12-17）。板子文件的 `[leds] torch` 是 LED 类设备的名字（`/sys/class/leds/<名字>`），`sku.json` 里是 `leds.torch.name`；主线的 `leds-qcom-flash`（PMI8998、PM8350C 的闪光灯）按设备树的 `color` 和 `function` 给灯取名，白色的闪光灯是 `white:flash`。没写 `torch` 的板子没有手电筒。

- **只用手电筒模式**：hal/led 的 `SysfsTorch` 打开时把 `trigger` 写成 `none`、`brightness` 写成 `max_brightness`（驱动把 0–255 换算到设备树的 `led-max-microamp`，6T 是 500 mA），关时写 0；不碰 `flash_strobe`、`flash_brightness`、`flash_timeout`：闪光的电流（6T 1.5 A）只给拍照的那一下，驱动也只让它亮 `flash-max-timeout-us`。
- **相机优先**：内核的 v4l2-flash（`CONFIG_V4L2_FLASH_LED_CLASS`）在相机打开闪光灯的子设备时把灯的 sysfs 关掉（写 `brightness` 得 `EBUSY`），灯也灭掉。Shell 不跟它抢：拍照要的是那一下的光，手电筒随时可以再开。被拒时（`led.ErrTaken`）提示「相机在用闪光灯」；亮着时读回的亮度变成 0，就当它关了，提示「相机在用闪光灯，手电筒已关闭」。Kario 的相机现在不用闪光灯（§8.4），6T 的内核也没开 v4l2-flash，这条现在碰不到。
- **自己关**：亮满 10 分钟（`led.TorchMax`：费电，LED 也烫；按单调时钟算，加上 Shell 的时钟偏移，改系统时间不算）、没接电源时电量到 5%（`batteryLowAt`，和低电量提示同一个数）、手机发热（`thermalHot`，[28](28-battery.md) 的温控）时关掉并提示，这些情况下也不让打开。亮着时手机不挂起（不然计时停着），可以息屏。Shell 启动时把它关掉（上一个 Shell 退出时它可能亮着）。
- **按键**：待机界面上按住 0，锁着也行，不用解锁：九宫格长按 0，带 Alt 的键盘 Alt+0，Fn 层有 0 的全键盘按住那个键（全键盘 v1 是 `.`，短按那一下打开的拨号或输进 PIN 码框的字收回）；电源菜单的第 5 项「打开手电筒」、「关闭手电筒」（能点）。亮着时状态栏有手电筒的标记（文本渲染器是 🔦，[23](23-renderer-protocol.md) 的 `torch`），待机界面和锁屏提示「按住 0：关手电筒」；关着时锁屏不加提示（锁屏的快照不变）。挑键时查过：待机界面的数字键开拨号，按住 2–9 留给快速拨号、按住 1 留给语音信箱（排着的任务），按住 0 空着；F2 在待机界面是联系人；↑ 是通知，Tab 是选项，`*` 锁键盘；方向键不能长按；锁屏的 F2 空着，但加软键会改锁屏的快照，所以没用。息屏时第一下按键只亮屏，口袋里不会误开。触屏：电源菜单的行能点，没有别的触屏入口。
- **模拟器和开发机**：`qemu-*` 的板子写 `torch = "white:flash"`；QEMU 没有这颗灯，Shell 用 uleds 建一个同名的用户态 LED（和通知灯一样），selftest 的 `led torch on|off` 看内核给它的亮度（「晚上开手电筒」「手电筒自己关」两个用例 2026-12-17 在 `qemu-t9`、`qemu-qwerty` 上 ✓）。开发机上没有 SKU 时是 Shell 模拟的灯。真机的内核不带 uleds：板子写了名字、内核里没有这颗灯时，日志写一行，不提供手电筒。
- **一加 6T**：Nura 的内核配置有 `CONFIG_LEDS_CLASS=y`、`CONFIG_LEDS_CLASS_FLASH=m`、`CONFIG_LEDS_QCOM_FLASH=m`，没有 `CONFIG_V4L2_FLASH_LED_CLASS` 和 `CONFIG_LEDS_USER`；sdm845-mainline（`sdm845-7.1-rc1-r0`）的 `sdm845-oneplus-common.dtsi` 打开了 `pmi8998_flash`：led-0 白色（`led-sources = <1>`，`led-max-microamp` 500 mA，`flash-max-microamp` 1.5 A，`flash-max-timeout-us` 1.28 s），led-1 黄色，都是 `LED_FUNCTION_FLASH`，名字是 `white:flash`、`yellow:flash`。kario-bsp 的机型装 `kernel-modules`。板子写 `torch = "white:flash"`，在 `unverified` 里。**未上真机**：模块会不会自己加载、名字对不对、500 mA 有多亮多烫，都要 6T 上看。
- **QCM6490 参考机**：PM8350C 有闪光灯，内核片段 `phone-qcm6490.cfg` 有 `CONFIG_LEDS_CLASS_FLASH=m`、`CONFIG_LEDS_QCOM_FLASH=m`。kario-bsp 里两块底板共用的 `qcm6490-kario.dtsi` 打开了 `pm8350c_flash`（2026-12-18）：一颗白色的灯，`LED_FUNCTION_FLASH`（所以名字是 `white:flash`，就是两块板子的 `torch`），`led-sources = <1>`（第一个通道），`led-max-microamp` 100 mA（手电筒模式），不写 `flash-max-microamp`。通道和电流是设计的，等底板的原理图和 LED 的规格书。取 100 mA 是因为 LED 和底板的散热都还不知道：主线的树写 100 到 500 mA（6.18 里 SHIFT axolotl 100 mA、Fairphone 4 180 mA、Fairphone 5 500 mA），先取最低的，有了 LED 的规格书、量过第一块板子亮 10 分钟有多烫再往上调。不写 `flash-max-microamp`，驱动就不给这颗灯闪光（没有 `flash_strobe`），没人能把一颗还没选定的灯打到 1.5 A；相机闪光的电流和时长等 LED 的规格书（Kario 的相机闪光灯本来也**未实现**）。kario-bsp 的设备树测试 `tests/qcm6490-carrier-dt-test.py` 也查每块板子的 `[leds] torch` 是打开的闪光灯下的一颗灯。这些都在 kario-bsp 的 pin-ba7192f 起的版本里（2026-12-19 发布；这棵树现在钉 pin-6cf3c34）；钉 pin-21a0a4f 时编出来的镜像的树里没有这颗灯，那些镜像上 Shell 不提供手电筒。板子写 `torch = "white:flash"`（`unverified`）。**未上真机**：灯亮不亮，100 mA 有多亮多烫，Shell 找灯以前模块加载了没有。

### 9.4 两部各自的

| | 全键盘（`ref-qwerty-qcm6490-4g`） | 九宫格（`ref-t9-qcm6490-4g`） |
|-|------------------------------|---------------------------|
| 意思 | E71 一路：全键盘直板，横屏 | N73 一路：九宫格直板，竖屏 |
| 屏 | Densitron DMT028VGHMCMI-1A，2.8 寸 480×640 IPS（ST7701S，DSI 2 通道，`densitron,dmt028vghmcmi-1a`，`drivers/gpu/drm/panel/panel-sitronix-st7701.c`），横装，`rotate = 90`，画 640×480 | 同一块，竖装，480×640 |
| 键盘 | 全键盘 v1：TCA8418（`ti,tca8418`，`drivers/input/keyboard/tca8418_keypad.c`），8×8，Fn 层，Fn + Sym 当 Ctrl | 九宫格 v1：TCA8418，5×5 |
| 接线 | 键盘在 i2c9 的 0x34，中断 GPIO 77（**未验证**：在 `sc7280_pdc_map` 里，深度睡眠时按键能叫醒 SoC；在底板的树和 Fairphone 5 的树里都空着、不在 QUP 的脚上，和翻盖一样；原来的 GPIO 64 不在表里，§2）；屏的复位 GPIO 44，VCC 接 L11C（2.8 V），IOVCC 接 L12C（1.65 V），DSI 的 VDDA 接 L6B（Fairphone 5 的接法，底板的树照它写了这几路电源，都在板子文件的 `[wiring]`） | 同左 |
| 机身（**估计**） | 宽约 66 mm：没找到主线有驱动的 2.4 寸左右的 640×480 面板，2.8 寸的屏横放，比 E71（57 mm）宽，和 BlackBerry Bold 9900 差不多 | 宽约 52 mm（N73 是 49 mm），模组 42.5 mm 宽放得下 |
| 内存 | 4 GB（模组的配置） | 4 GB |

两部用同一块底板的设计、同一份板子文件，只换屏的朝向和键盘；`device` 跟着键盘是 `bar-qwerty` 或 `bar-t9`。

### 9.5 3.5 mm 耳机孔要，FM 收音不要

**耳机孔：要。** 直板的机身放得下（插孔约 5 × 12 mm）；有线耳机打电话不用配对、不用充电，线控键能接、挂电话；助听、辅助功能的设备很多还是有线的；主线的 WCD937x 有 MBHC，插拔和线控键都检测得到。audiod 读插孔的状态、通话和媒体往耳机切，已经做了（[20](20-audio.md) §12，开发机自测 ✓，**未上真机**）；还差这两块板子的：UCM 配置里耳机的设备和 `[audio]` 里耳机的四个键（§9.13.4，[20](20-audio.md) §12.6）——**未实现**，硬件先留着。

**FM：不要。** 耳机线当 FM 天线是老办法，可是主线里还在的 FM 接收芯片驱动（`drivers/media/radio/`：Si470x、Si476x、TEA5764、TEA5777、TEF6862、SAA7706H 和老的 ISA、USB 收音机）里，适合手机的只有 Si4703（`silabs,si470x`，`radio-si470x-i2c.c`），它已经停产（Silicon Labs：最后订货 2026-06-15，最后出货 2026-12-15），新设计不能靠它；Si476x 还能不能买**未验证**；常见的 RDA5807 主线没有驱动。模组的 WCN6750 也没有主线的 FM。Kario 也没有收音机的服务和应用。所以 FM 不现实，不装。

### 9.6 物料（价格都是**估计**，美元，10 台的小批量）

| 部件 | 型号 | 单价 | 说明 |
|------|------|-----:|------|
| 模组 | Quectel SG560D-CE（QCM6490，4 GB + 64 GB UFS） | 260 | 照 -EM 的分销价估的（2026-11 约 257），-CE 的**未查**（§9.2.3）；资料和固件要和 Quectel 签协议 |
| 屏 | Densitron DMT028VGHMCMI-1A | 25 | 2.8 寸 480×640 IPS |
| 背光驱动 | PWM 调光的升压 LED 驱动 | 1 | 型号**未选定** |
| 键盘 | TCA8418 加锅仔片、薄膜、键帽 | 20 | 键帽开模另算 |
| 后摄像头 | IMX258 自动对焦模组（带 DW9714） | 15 | |
| 前摄像头 | OV8858 模组 | 10 | |
| 传感器 | VCNL4040、BMA400 | 3 | |
| 振动 | DRV2605L 加线性马达 | 4 | |
| NFC | SN220 加天线（铁氧体上的线圈）、匹配网络、EMC 滤波 | 10 | 单价**未查到**（NXP 不公开，10 是猜的）；NXP 的最小订货 7000 颗、交期 39 周（NXP 网站，2026-12），10 台要走代理或样品（§9.14.5） |
| 声音 | MAX98357A、扬声器、听筒、两个麦克风、3.5 mm 插孔 | 8 | codec 外接：产品目录写着要外置音频 codec 芯片（§9.2.1），这一行还没算 WCD9370 的钱（单价**未查**）；它接的 SoundWire 模组引不引出看硬件设计手册（**未核实**） |
| 电源 | 锂电池**至少 2500 mAh**、USB-C 座、保护板 | 12 | 2500 mAh 是一周轻度使用的下限（机主 2026-12-05，[28](28-battery.md) §13.1）；预计用能量密度更高、容量更大的电芯（例如约 4500 mAh），见表下；单价还是按原来的 1500–2000 mAh 估的，大的电芯贵多少**未查** |
| 射频 | 5 根蜂窝、2 根 Wi-Fi、1 根 GNSS 天线，nano-SIM 座 | 12 | |
| 底板 | 6–8 层 HDI、贴片 | 60 | |
| 外壳 | 3D 打印或 CNC | 40 | |
| 合计 | | 约 480 | 每台；不算开模、认证和人工 |

**电池：至少 2500 mAh**（机主 2026-12-05），两部一样。[28](28-battery.md) §13.1 的「轻度使用」（每天亮屏 30 分钟、通话 10 分钟、收 30 条短信或推送）一周要约 2430 mAh，前提是深度待机（[28](28-battery.md) §13.3，做了，**未上真机**）；今天的策略要约 2490 mAh，2500 mAh 是 7.0 天。这是下限，不是选定的电芯：现在手机的电池都很大（机主：8000 mAh 的很多），预计能用密度更高的电芯，例如约 4500 mAh（轻度使用约 13.0 天，只待机约 25.7 天；3000 mAh 是 8.6 天、17.1 天；[28](28-battery.md) §13.1 的表，都是**估计**）。

电芯和机身，只是说明（电芯没选、外壳没设计，下面没有一个量过的尺寸）：电芯的体积约是 容量 × 3.85 V ÷ 体积能量密度。[28](28-battery.md) §13.1 原来写的 2500 mAh 约 5 × 50 × 66 mm，是按翻盖电池（§9.10.7：1800 mAh，约 4.0 × 45 × 65 mm，合约 590 Wh/L，**估计**）的密度推的。同样的密度，3000 mAh 的体积是 2500 mAh 的 1.2 倍，4500 mAh 是 1.8 倍，机身就要厚一些或长一些；电芯密多少倍，同样的体积就装多少倍的容量，4500 mAh 要放进上面 2500 mAh 的体积里，电芯要密 1.8 倍。九宫格比全键盘窄（约 52 mm 对 66 mm，§9.4），同样体积的电芯在九宫格里要更长或更厚。买得到的电芯有多密、多大**未查**；机身的尺寸等选了电芯再定。

电芯的电压（2026-12-14，产品目录，§9.2.1）：模组的供电是 3.55–4.4 V（典型 4.0 V），电池直接接模组的 VBAT。所以电芯充满不能超过 4.4 V：上面按 3.85 V 算的那种高压电芯一般充到 4.4 V，正好在上限；充到 4.45 V 的更新的电芯只能少充一点，少多少容量看电芯（**未查**）。低的一头，电芯在 3.55 V 以下剩的电模组用不上（大电流、冷的时候电压掉得更早）：剩多少看电芯的放电曲线（**未查**），上面的天数没扣它。充电截止电压在 ADSP 的固件里（§9.8），选电芯时要和 Quectel 对。

### 9.7 做一台要做的

1. 和 Quectel 拿 SG560D 的硬件设计手册、参考设计和按模组的密钥签了名的固件（MPSS、ADSP、CDSP、WPSS、IPA 的）：这是 §8 说的闭源固件，不进 git，进私有的 BSP 层（叠在 §8.7.6 的 kario-bsp 的 `meta-kario-qcom` 上面）。
2. 先确认模组的引导程序能引导主线内核（Quectel 的 ABL 要不要签名、能不能解锁、boot.img 的格式）：**未验证**，也是最大的风险，不行就得换模组。2026-12-03 起 ABL 由 Kario 自己编（[43](43-phone-partitions.md) §8.8），要确认的就成了：模组的 XBL 肯不肯加载我们签的 ABL（熔丝烧没烧、烧的谁的钥匙），我们编的 ABL 起不起得了主线内核（§9.11）。
3. 画底板：屏的 DSI（2 通道）；键盘的 TCA8418 和 VCNL4040（0x60）、BMA400（0x14）、DRV2605L（0x5a）、SN220（0x28）都在 i2c9；SN220 的 eSE 接 spi10，SWP 接 SIM 座的 C6，NFC 的天线和电源照 §9.14.3；两颗摄像头的 CSI 和 CCI；闪光灯；I2S 的功放；耳机孔；USB-C；八根天线；SIM 座；电池；电源键在顶上，音量键在侧面。
4. 写底板的设备树：kario-bsp 照高通参考设计写了初稿（`qcm6490-kario.dtsi` 加 `qcm6490-kario-ref.dts`、`qcm6490-kario-flip.dts`：模组和高通参考设计定的照 `qcm6490-idp.dts`，手机要的照 Fairphone 5 的，没有它的 OLED 屏、AW88261 功放、PTN36502 等），板子文件的 `dtb` 2026-12-16 起换成它；接线的标签由构建里的 `fdtoverlay` 核对，`sku.py check` 只在内核源码里有这棵树时核对（kario-qcm6490 的内核源码当 `PHONE_KERNEL_SRC`；`make sku-check` 用的 linux-yocto 没有它，§9.12）。还要照原理图改：§9.3 里等原理图的部件，翻盖的 WCD9370、听筒和麦克风（§9.13.4）。以前叠加层合进 Fairphone 5 的树时，`panel@0` 里留着它 OLED 的 `vci-supply`、`dvdd-supply`（ST7701 的驱动不读），底板的树里没有这些。
5. 声卡（§9.13）：先确认 Quectel 给的 ADSP 固件是安卓的那种（APR）；声卡节点照 §9.13.2 的表排前端，先借 `fairphone,fp5-sndcard`（`sm8250.c`），之后给板子一个自己的 compatible（内核补丁，送上游）；内核加 sc7280-mainline 的 q6voice 和听筒那一路的语音混音器；kario-bsp 加了 UCM 配置、机型的 `PHONE_AUDIO_*` 和 q6voiced（2026-12-13，pin-21a0a4f 起这棵树钉的 kario-bsp 里都有，q6voice 的内核补丁也在）。板子的 `[audio]` 已经写了（设计的值，`unverified`）。
6. Yocto：kario-bsp 的 `meta-kario-qcm6490` 层里的 `kario-qcm6490` 机型（主线内核、按 `PHONE_IMS` 装 81voltd），私有层装按模组签名的固件。机型已经在了：wtb-qcm6490machine 放进 kario-bsp，这棵树 2026-12-16 起钉的都有它（pin-21a0a4f 起），`make sku SKU=ref-…` 不用别的检出就出固件包（§9.12）。固件的私有配方 2026-12-19 起有了，可只装 DEMO 占位的文件（§8.1）；Quectel 签名的固件没到，镜像里就没有能用的按模组签名的那几个文件。
7. 在板子上逐项核对 `unverified` 列的值（次序和做法照 [46](46-qcm6490-checklist.md)），核对过的删掉；§9.3 里 Kario **未实现**的各项各是一件单独的事。
8. 认证：模组有自己的认证，整机还要做无线电、SAR 等，要做什么看在哪里卖（**未验证**）；在国内卖（-CE）要 CCC、SRRC 和进网许可（NAL），-CE 模组自己有哪些**未核实**（§9.2.3）。

### 9.8 SKU 框架表达不了的

这次框架加了 `[[part]]`（硬件清单，有内核树时核对驱动）、`sku.py parts`、`panel_dsi_out`，内核配置只查本层的机型和别的层的机型写的 `PHONE_KERNEL_KCONFIG`（§2）；2026-12-14 又加了 `[module]` 和部件的 `on`（模组的 I2C、SPI、I2S、USB 有几条、部件占哪一条，§2、§9.2.1）。还表达不了、只写在本节和底板的设备树里的：

- 部件的中断脚、供电，I2C 以外的总线上的地址（`[[part]]` 记总线的种类，`on` 只记是哪一条，`address` 只记 I2C 上的地址）；哪条总线、哪个 GPIO 在模组的哪个脚；PWM、GPIO、SoundWire 模组有几条（`[module]` 只数 I2C、SPI、I2S、USB）；
- 摄像头的 CSI 通道、安装方向、标定；
- 天线、射频、SAR；
- NFC 控制器后面的东西：SWP 接哪个 SIM 座、eSE 的片选、天线和匹配网络（`[[part]]` 记 `i2c`，`on` 记 i2c9 和 eSE 的 spi10，镜像要的只有 `nfc` 和 eSE 的 `nfc_ese`；§9.14.3）；
- 电池的充电参数（在 ADSP 的固件里；容量和待机目标 SKU 的 `[battery]` 写得了，§2，2026-12-06 起）；
- 机械的：键帽、外壳尺寸，翻盖的铰链和排线；
- 每个部件 Kario 这边用不用得上（§9.3 的「Kario」一列）；
- 外屏显示什么、什么时候亮：这是 Shell 的策略和产品层的默认值，不是硬件的事实（§8.7.1：SKU 只放硬件事实和功能开关），SKU 只说外屏是什么屏（§9.10.9）；
- OK 键指纹传感器的电源开关在哪个 GPIO（只写在 `[[part]]` 的名字里，叠加层不生成，底板的设备树写；接在哪个 USB 口 `on` 记了：`usb_2`）。

### 9.9 先在一加 6T 上试 Kario

做板子以前，Kario 可以先在一加 6T 上试：[39](39-oneplus-6t.md) 一步一步讲买什么、解锁、构建、`fastboot boot` 先试、刷入，基带、VoLTE（81voltd）、声音的 UCM、GPU、只读的 RTC 这些和参考机一样走高通主线的路；键盘用 USB 或蓝牙的，在 Nura 上 chroot 跑或者刷整机（§6.2）。两部参考机的形态在开发机上已经有：`qemu-qwerty`（640×480 横屏，全键盘）和 `qemu-t9`（480×640 竖屏，九宫格）就是它们的布局，不另加 QEMU 的 SKU；`kario run -sku ref-qwerty-qcm6490-4g`（或 `ref-t9-qcm6490-4g`、`ref-flip-qcm6490-4g`）按参考机的 SKU 模拟（`cmd/kario/skus.json`）。

### 9.10 翻盖：第三部参考机（2026-11-26 调研和设计）

> 状态：板子 `qcm6490-flip`、外屏 `ls013b7dh05`、键盘 `t9-fp-v1`、SKU `ref-flip-qcm6490-4g` 的文件 ✓；框架新加的外屏（`outer_display`、屏文件的 `bus`、`kind`、`color`、`drm_driver`）、合盖开关（`[input] lid`、`[wiring] lid_gpio`）和 OK 键指纹要有部件的检查 ✓，OK 键指纹的大小（键盘的 `fingerprint_mm`、`fingerprint_cap_mm`）和外屏 VCOM 的频率（屏文件的 `vcom_hz`，板子 `outer_vcom` 的周期要落在里面）的检查 ✓，`sku.json` 的 `outer`、`lid`、`fingerprint_at` ✓（`tools/sku_test.py`、`shell` 的 `TestFlipSKU`）；叠加层（外屏在 spi10 上、合盖的 gpio-keys）用 dtc 编译、`fdtoverlay` 合进 6.18 和 7.1-rc1 编出的 Fairphone 5 设备树 ✓（VCOM 的周期从 1 秒改成 16.7 ms 以后没有再编）；每个部件的驱动文件都在两棵内核树里 ✓。合盖开盖里不用外屏的部分 2026-11-27 实现（渲染器报盖子，Shell 熄灭、点亮内屏，锁上、解锁，合着时不算键盘的键，合盖静音；§9.10.8，单元测试和开发机的自测 ✓，**未上真机**）；两块屏的 Shell 这边 2026-12-14 实现（§9.10.14：「合盖挂断」「开盖接听」和它们的设置，每种状态下外屏显示什么，经协议的 `outer` 交给渲染器，无头的外屏，挂起前等最后一帧，盖子合着才有分钟唤醒；单元测试和开发机的自测 ✓，**未上真机**）；phone-paint 画外屏 2026-12-15 实现（§9.10.14：按驱动名和尺寸找外屏的卡，点阵字体和 4×4 Bayer 抖动画成 1 位，提交整块面板的脏区，回答，无头时快照另写 1 位的 PBM；Rust 单元测试和开发机上真的 phone-paint 的 `TestOuterOnPhonePaint` ✓，**未上真机**）；QEMU 的翻盖 SKU `qemu-flip` 2026-12-15 实现（§9.10.14：第二个 virtio-gpu 当外屏，uinput 的盖子，四个翻盖用例在它的镜像里通过，两块屏都有快照；**未上真机**）；点阵字体 2026-12-15 进了镜像（§9.10.14；2026-12-17 起构建出的 `ref-flip-qcm6490-4g` 镜像都带着它）；前光**未实现**；待机的耗电预算（§9.10.10）都是**估计**；硬件**未实现**，每一项在板子上都**未验证**。

摩托罗拉 RAZR V3 / V8 一路的翻盖：便宜、好看，里外两块屏。里面是九宫格和主屏；外面一块小屏，不开盖就能看时间、未接来电和短信的提示、天气，来电时看是谁。合盖由霍尔开关报给系统。OK 键的表面就是指纹传感器：键帽下的面积式传感器，手指放上去不用按就读，只在系统的生物识别提示开着时上电、监听。合着盖要待机 7 天（§9.10.10）。摄像头要能对焦，近距离扫付款码。以后能跑微信、支付宝那样的应用：要什么能力是另一项并行的审计（[12](12-super-app-capabilities.md)、[31](31-lock-and-biometrics.md)），本节不重复，只管硬件和 SKU。

#### 9.10.1 SoC 和内存

还用 QCM6490，和两部直板同一个模组（SG560D-CE）：

- 更便宜的高通芯片在主线上没有移动数据。IPA 驱动的表（7.1-rc1 和 7.4-rc7 一样）只认 milos、msm8998、sc7180、sc7280、sdm845、sdx55、sdx65、sm6350、sm8350、sm8550；QCM2290 / QRB2210 的 camss 6.18 就有了，7.1 起 IPA 的绑定也收 `qcom,qcm2290-ipa`（退到 sc7180 的 IPA v4.2 数据，驱动不用为它加一项），7.4-rc7 的 `agatti.dtsi` 有了 IPA 节点，可没有哪块板子打开它，QCM2290 在主线上的蜂窝数据**未验证**；SM6115（§9.1）没有 IPA，msm8953 没有主线的 IPA，msm8916 的 bam-dmux 太老。不能上网的手机跑不了微信、支付宝那样的应用。
- 三部共用一个模组、一套 BSP、一份内核：便宜在这里，不在芯片单价。SG560D 没有 2 GB 的配置（产品目录只有 4 GB + 64 GB 和 8 GB + 128 GB，§9.2.1）；别家 QCM6490 模组（美格 SRM930、广和通 SC171）的价钱**未验证**。

内存 4 GB。负责人的规则（2026-11-26）：先保证用起来流畅、待机长；2 GB 只给只跑 Kario 自己应用的基础九宫格机。

- 翻盖要跑别人的应用（微信、支付宝那一类）。4 GB 放得下它们和系统，切回去不用重新启动；2 GB 能跑，但得靠结束后台的应用：2 GB 及以下的手机有 zram（负责人，2026-12-19，[17](17-app-sandbox.md) §5.1），冻结的应用压缩以后能多留几个在后台，留不下的切回去是冷启动，慢，应用重新启动也费电。
- Fairphone 5 的设备树给固件留了约 492 MiB（基带 246、removed 81、ADSP 40、开机画面 35、CDSP 30、WPSS 25、WLAN 12 等），2 GB 的机器剩给 Linux 约 1.5 GB，1 GB 的只剩约 530 MB。
- 系统自己约 190 MB（QEMU 里连模拟的云服务 234 MB）；一个网页页面约 250 MB，网页进程的上限至少 384 MB。微信那样的应用是聊天、小程序的运行时加网页，扫码时还有摄像头的缓冲。只跑 Kario 自己的应用，2 GB 绰绰有余。
- 待机的代价：多出的 2 GB 自刷新约 1.4–1.8 mW（Micron LPDDR4X Z42N 数据手册的 IDD6，每颗 16 Gb，25–45 °C），电池端约 0.4–0.5 mA。7 天的预算放得下：4 GB 约 9.7 天，2 GB 约 10.4 天（§9.10.10，**估计**）。

按产品量过的（2026-12-16，QEMU 的网页测试镜像，脚本化的一天：浸泡测试的 12 轮（经推送聊天、视频通话拨出和接听、蜂窝通话、短信、后台音乐、视频、通讯录、设置、日历、闹钟、相机、卡包和商店、灭屏亮屏、飞行模式），前后在待机界面各静置一段，[40](40-testing.md) §11.1；**未上真机**）：

| QEMU 的内存 | MemTotal | 静置时可用，一天前 → 后（最少） | 静置时系统用的，前 → 后（最多） | 静置时所有进程的 PSS，前 → 后（最多） | 为内存结束的 |
|---|---|---|---|---|---|
| 1 GB | 968 MB | 620 → 588 MB（544） | 348 → 380 MB（424） | 329 → 353 MB（399） | 没有 |
| 2 GB | 1973 MB | 1616 → 1574 MB（1520） | 357 → 399 MB（453） | 327 → 366 MB（428） | 没有 |
| 4 GB | 3982 MB | 3608 → 3579 MB（3540） | 374 → 403 MB（442） | 328 → 350 MB（415） | 没有 |

- 不管内存多大，系统静置时占约 350–375 MB，一天之后 380–405 MB，最忙时约 425–465 MB（MemTotal 减去可用的；第一次 4 GB 的运行：377 → 416，最多 467）。其中 Shell 和它启动的进程的 PSS 是 211–225 MB（自测的 `mem-report`），Kario 的应用在一次采样里最多 65 MB，QEMU 模拟的云服务（phone-chatsrv、两个 phone-pushgw、phone-storesrv）约 25 MB，手机上不跑。那时 QEMU 的内核有 `CONFIG_SWAP`，没有 zram、zswap、LZ4、zstd，没有交换区；2026-12-19 起每个内核都有 zram，2 GB 及以下的 SKU 开机就建（下面的 zram 一条）。
- 内存不够时，Shell 先结束后台应用的网页，再结束冻结的应用，再结束在跑的后台应用，各自先结束最久没用的；前台应用、通话、音乐和系统的服务从不结束（[17](17-app-sandbox.md) §5.1）。用户看到的是：切回去的应用重新启动，回到原来那一页（它的墓碑，[17](17-app-sandbox.md) §5.3），网页重新载入。上面那一天里什么都没结束，1 GB 也一样：可用内存一直在 544 MB 以上，离清理的 15%（紧张）和 10%（不足）很远。
- 各类产品最少要的内存：

| 产品 | 最少内存 | 为什么 |
|---|---|---|
| 只跑 Kario 自己应用的基础九宫格机（没有浏览器、不跑别人的应用） | 2 GB；固件占得少的板子 1 GB 也行 | QEMU 的 1 GB（给 Linux 968 MB）一天里什么都没结束；像 Fairphone 5 那样的 1 GB 只给 Linux 约 530 MB（上面），比系统最忙时只多约 100 MB，放不下应用的网页视图（384 MB） |
| 跑别人应用（微信、支付宝那一类）的手机 | 4 GB；2 GB 能跑，切回去是冷启动 | 系统最忙时的 465 MB 之外，应用的网页 2 GB 时最多 512 MB，4 GB 时 768 MB |
| 有浏览器的手机 | 4 GB（负责人，2026-12-15），要流畅还得有 llvmpipe 或 GPU（[14](14-tui-route-and-app-framework.md) §5）；三台 4 GB 参考机 2026-12-19 起带它，在 Adreno 643 上画（§9.12，流畅与否**未验证**） | 浏览器的网页 4 GB 时最多 1280 MB，6 GB 起 1536 MB |
| 翻盖 | 4 GB | 要跑别人的应用（上面） |

- zram：负责人定了（2026-12-19），2 GB 及以下的手机开：内存的一半（1 GB、2 GB 档；4 GB 档起不开），zstd，只有冻结的应用和它们的网页换进去，低内存清理先压缩它们、压缩也不够才结束（[17](17-app-sandbox.md) §5.1）。内核选项在 `phone-zram.cfg`，每个内核都有，开不开只看 SKU 的内存档。Kario 自己的应用 1 GB 也用不着它（上面）；2 GB 跑别人的应用时它让更多应用留在后台（少些冷启动），代价是压缩、解压的 CPU。有 zram 和没有（`ZRAM=0`）的对照在下一条；**未上真机**。
- 有 zram 和没有的对照（2026-12-19，QEMU，每种只跑了一次；**未上真机**）：浸泡是上面那一天的 6 轮（`make yocto-soak`，2 GB 档的镜像；QEMU 给 1 GB 时 zram 按 MemTotal 算），压力是 1 GB 档网页测试镜像的 5 轮（`make yocto-stress`，[13](13-prototype.md) §5.1），532 MB 是像 Fairphone 5 那样的 1 GB（`STRESS_MEM=532`，MemTotal 485 MB）。

| 运行 | QEMU 的内存 | zram | 最少可用 | 内存 PSI 最高 some / full | 换出去最多 | 为内存结束的 | 从墓碑重新启动的 | 结果 |
|---|---|---|---|---|---|---|---|---|
| 浸泡 | 1 GB | 484 MB | 550 MB（静置 622 → 597） | 没采 | 0 | 没有 | 0 | 通过，752 s |
| 浸泡 | 1 GB | 没有 | 544 MB（静置 622 → 666） | 没采 | — | 没有 | 0 | 通过，718 s |
| 浸泡 | 2 GB | 987 MB | 1539 MB（静置 1615 → 1577） | 没采 | 0 | 没有 | 0 | 通过，684 s |
| 浸泡 | 2 GB | 没有 | 1539 MB（静置 1622 → 1584） | 没采 | — | 没有 | 0 | 通过，679 s |
| 压力 | 1 GB | 484 MB | 325 MB | 1.86% / 1.71% | 0 | 3 个应用 | 1 | 通过（22/22），214 s |
| 压力 | 1 GB | 没有 | 324 MB | 1.34% / 1.04% | — | 2 个应用、1 个网页 | 1 | 通过（22/22），208 s |
| 压力 | 532 MB | 242 MB | 68 MB | 73.5% / 48.1% | 194 MB | 4 个应用，之后没有能结束的了 | 1 | 第 1 轮一步超时，283 s |
| 压力 | 532 MB | 没有 | — | — | — | — | — | 卡在回收里，90 分钟的期限到了也没跑完 |

  - 1 GB 和 2 GB 上 zram 一页也没用上，有没有它结果一样。浸泡里什么都没结束，可用内存一直在一半以上；静置时所有进程的 PSS 1 GB 有 zram 333 → 356 MB、没有 334 → 288 MB，2 GB 有 332 → 354 MB、没有 332 → 342 MB，应用的 PSS 静置时都是 0（最多 35–36 MB）。压力测试结束的 2、3 个应用是可用内存还有三分之一时因为内存压力（PSI）结束的，内核还没到换出的时候。视频那一步每轮 26.9–33.6 s 对 24.6–31.7 s、全程 214 s 对 208 s 是每次跑的出入：没换出去时 zram 不花时间。
  - 532 MB 放不下网页视图（上面的表），有没有 zram 都一样。有 zram 的那次换出去最多 194 MB（结束时 67 MB 的页压在 28 MB 里，约 2.4 倍），PSI full 到 48%，结束 4 个应用（3 个冻结的，1 个在跑的图库）以后再没有能结束的，第 1 轮看视频那步用了 224 s，下一步回首页超时；换进去的是谁的页没量。没有 zram 的那次卡在回收里一个多小时（343 MB 匿名页，文件缓存只剩 34 MB），内核的 OOM 一次没出手。更早的一对（改 `stress.script` 之前，两次都停在第 1 轮第 6 步）：有 zram 最少可用 118 MB、full 最高 9.4%、换出去 62 MB、结束 2 个应用；没有 zram 94 MB、5.2%、结束 3 个。各只跑一两次，说不出 zram 在这么小的内存上是好是坏。
  - 电：待机不花，没东西换出去时 zram 什么都不做，内存也还是那么多。用的时候花在压缩、解压的 CPU 上：zstd 在小核（Cortex-A55 一类）上压缩约 200 MB/s、解压约 500 MB/s，约 150 mW，换出再换回 1 GB 约 7 s、1 J，3.85 V 时约 0.07 mAh；一天换 2 GB 约 0.15 mAh，不到翻盖 7 天预算（每天 231 mAh，§9.10.10）的 0.1%。带网页的应用冷启动一次要几秒大核、几焦，多留住一个应用就抵得上一天的压缩。上面这几次换出去的：1 GB、2 GB 是 0，532 MB 最多 194 MB。这些都是**估计**，速度和功率没在手机上量过。
- 按组量的有 zram 和没有的对照（2026-12-21，QEMU，每种跑两三次，1024 MB 的压力测试只跑了一次；**未上真机**）：浸泡（`make yocto-soak`，6 轮）、压力测试（`make yocto-stress`，5 轮）和切换测试（`make yocto-webswitch`，五个小网页应用轮流打开、冻结着留在后台，4 轮，[40](40-testing.md) §11.1）。1556 MB 是 2 GB 手机减去固件占的（MemTotal 1489 MB；2 GB 档的网页测试镜像，zram 744 MB），1024 MB 是 QEMU 的 1 GB（969 MB；1 GB 档的，zram 484 MB），532 MB 是像 Fairphone 5 那样的 1 GB（485 MB；1 GB 档的，zram 242 MB）。每轮用时是每一整轮用例的时间（浸泡是平均一轮，最少–最多）；同一行的几次用 `;` 隔开；换出去的是所有样本里最多的，总共和按组（系统服务 / Shell / 应用那部分）。

| 运行 | QEMU 的内存 | zram | 每轮用时（s） | 最少可用 | 内存 PSI 最高 some / full | 换出去最多（MB） | 为内存结束的 | 从墓碑重新启动的 | 结果 |
|---|---|---|---|---|---|---|---|---|---|
| 浸泡 | 1556 MB | 744 MB | 72（60–79）；64（56–69） | 1066；1042 MB | 没采 | 0 | 没有 | 0 | 通过，751 s；710 s |
| 浸泡 | 1556 MB | 没有 | 71（62–80）；73（62–81） | 1052；1049 MB | 没采 | — | 没有 | 0 | 通过，743 s；756 s |
| 浸泡 | 532 MB | 242 MB | —；69（63–75） | —；158 MB | 没采 | —；86（41.7 / 5.1 / 38.2） | —；2 个应用 | 0 | 开机时自测的渲染器没起来；第 1 轮后停了 |
| 浸泡 | 532 MB | 没有 | 89（66–111）；78（73–84） | 108；108 MB | 没采 | — | 4 个应用；2 个应用 | 0 | 第 1 轮后停了；第 2 轮后停了 |
| 压力 | 1556 MB | 744 MB | 68.5、32.4；— | 858；1061 MB | 0 / 0 | 0 | 没有 | 0 | 第 3 轮看视频那步超时；第 1 轮的 |
| 压力 | 1556 MB | 没有 | —；— | 1095；1096 MB | 0 / 0 | — | 没有 | 0 | 第 1 轮看视频那步超时；第 1 轮的 |
| 压力 | 1024 MB | 484 MB | 83.1 | 468 MB | 0 / 0 | 0 | 没有 | 0 | 第 2 轮看视频那步超时 |
| 压力 | 1024 MB | 没有 | 86.5、28.6、18.1、15.3、20.2 | 430 MB | 0.93% / 0.72% | — | 没有 | 0 | 通过（22/22），198 s |
| 切换 | 1556 MB | 744 MB | 155.5、13.1、39.9、13.7；143.5、13.2、47.0、14.2 | 390；390 MB | 2.83% / 2.36%；5.07% / 3.07% | 0 | 2 个网页；2 个网页 | 0 | 通过（20/20），237 s；249 s |
| 切换 | 1556 MB | 没有 | 144.3、38.9、78.2、13.4；124.7、13.6、14.3、49.4 | 397；381 MB | 5.83% / 3.83%；1.75% / 1.61% | — | 4 个网页；3 个网页 | 0 | 通过（20/20），291 s；218 s |
| 切换 | 1024 MB | 484 MB | 146.5、154.5、77.1、71.0；156.5、133.4、77.7、66.8；134.3、140.8、92.8、91.2 | 312；338；369 MB | 5.18% / 4.6%；8.12% / 6.17%；6.24% / 5.53% | 12（4.7 / 3.4 / 4.3）；6（4.5 / 1.4 / 0）；6（2.6 / 0.1 / 4.2） | 18 个网页；18 个网页、2 个应用；19 个网页、2 个应用 | 0；2；2 | 通过（20/20），471 s；451 s；474 s |
| 切换 | 1024 MB | 没有 | 140.4、159.5、78.2、90.0；160.0、154.4、95.5、70.1；119.1、130.1、76.1、72.4 | 301；274；300 MB | 10.14% / 8.64%；9.49% / 8.11%；5.35% / 5.06% | — | 18 个网页、4 个应用；18 个网页、3 个应用；18 个网页 | 4；3；0 | 通过（20/20），485 s；502 s；411 s |

  - zram 什么都没改变的地方：1556 MB 的 12 次运行里它一页也没换进去，浸泡、压力测试、切换测试有它没它一样；同一种的两次之间每轮用时差得一样多（切换测试第 3 轮有 zram 39.9 和 47.0 s，没有 78.2 和 14.3 s）。1024 MB 的压力测试也什么都没换出去。1024 MB 的切换测试换出去 6–12 MB，大多是系统服务和 Shell 久不碰的页，应用自己的组最多 1.7 MB（`com.example.site4.web`）；每次都结束 18–19 个网页，有 zram 没有都一样，应用有 zram 结束 0–2 个、没有 0–4 个，PSI some 最高 5.2–8.1% 对 5.4–10.1%，全程 451–474 s 对 411–502 s：各跑三次，看不出差别。那些网页结束时可用内存还有 26–49%，远没到内核要用交换区的时候（内存压力触发器，[17](17-app-sandbox.md) §5.1）。
  - 532 MB：浸泡每次都停了，有 zram 没有都一样：一次开机时自测的渲染器没起来（有 zram），三次是 Shell 为内存刚结束了一个应用、这一轮接着去停它，浸泡的脚本失败（`appstop com.phone.clock: os: process already finished`）：是脚本的错，2026-12-21 起 `appstop` 把 Shell 为内存结束的应用算作停好，写一行说明（[40](40-testing.md) §2、§11.1，单元测试 `TestAppStopOfAnAppEndedForMemory`）。改了之后 532 MB（有 zram）的浸泡跑了两次，两次都跑完 6 轮、脚本退出 0；这两次 Shell 一个应用都没为内存结束，这个情形没有再出现，QEMU 上没验到新的那一行。有 zram 时换出去最多 86 MB，其中 41.7 MB 是系统服务的。532 MB 有 zram 的压力测试，换进去的是谁的页、不让系统服务和 Shell 交换会怎样，在 [17](17-app-sandbox.md) §5.1。
  - 压力测试看视频那步（`wait 播放中 30000`）在 1556 MB 和 1024 MB 的 6 次里超时 5 次，有 zram 没有都一样，什么都没换出去、没结束，其中一次第 1、2 轮还过了这一步。不是内存，也不是 30 秒不够：`stress-boot.sh` 带 `--timeout-scale 4`，这一步等的是 120 秒。失败时屏上是一张照片（`示例：雪山 · 8/8`）：脚本输入「湿地」后连着按两次回车，面板还没列出视频，第二次回车打开了上一段留下焦点的照片。2026-12-21 起这一段像 selftest 那样，等面板的「跳到」列出视频、等面板关上再按（[40](40-testing.md) §11.1）。
  - 应用那部分是委派组减去 Shell 的组。记在那里、却不在哪个还在的应用的组里的交换（报告里的 `no app group swapped`），是已经结束的应用留下的页：应用的组没了以后内核把它们记到上一层。这些运行把 Shell 和应用的文件放在 `/tmp`，是 tmpfs，它的页和匿名内存一样会换出去，手机上则是闪存上的文件（是哪些页**未验证**）。
- 内存太小的手机不开应用的网页（2026-12-21，wt-lowmemlivelock；负责人可以改的默认；QEMU，每种跑一两次；**未上真机**）：
  - 规则：MemTotal 低于 700 MB 的手机，Shell 不起网页进程（应用的、浏览器的都不起），网页的位置上写原因（[17](17-app-sandbox.md) §5.1）。700 MB 是 Shell 的默认（`webMinMB`）；SKU 写了 `web_min_mb`（MB，0 是不管多少都开）就按 SKU 的。负责人可以改默认，也可以只给某个 SKU 改。现在的 SKU 都没写：1 GB 档的手机 MemTotal 在 900 MB 上下（QEMU 1024 MB 是 969 MB），照开；像 Fairphone 5 那样只剩 485 MB 的不开；2 GB、4 GB、6–8 GB 的都远在上面。
  - 700 MB 怎么来的：485 MB（QEMU 532 MB，没有 zram）开着网页会卡在回收里（改之前一个多小时、两次复现都到期限也没跑完；只有循环上的最后一步时晚了 4 分钟才出来，加了循环外的看守以后约 20 秒，下表），969 MB（QEMU 1024 MB）开着网页通过，网页组最多 244 MB、最少可用 428 MB、应用组的 PSI 是 0。中间的 592 MB（640）和 718 MB（768）当时放开网页各跑了一次，都在第 1 轮看视频那步超时（云主机的负载，见上一条），一个网页也没开到。后来量了（2026-12-22，wt-lowmemloopstuck；`make yocto-stress STRESS_MEM=768|640 ZRAM=0 STRESS_WEB_MIN=0`，各两次；云主机一直不空，每次开跑时负载 58–134（32 个处理器），之前等了最多 150 分钟也没降下来）：718 MB 两次都通过（22/22），网页一次次开着（每次 5 个网页进程，网页组最多 255、250 MB），最少可用 256、246 MB，后台结束了 16、15 次（每次可用都在 15% 以上），最后一步一次也没有；592 MB 每次网页开了一回，第 1 轮里循环自己的最后一步在网页起来 23 秒、90 秒以后把它结束了（用例判失败，页面关掉、写着原因：设计如此；循环外的看守没用上），最少可用 185、138 MB，整机的 PSI full 最高 41%、30%。所以线在 592 和 718 MB 之间，700 MB 仍是默认（每种两次，**未上真机**）。
  - 这些运行（532 MB、1024 MB 是 1 GB 档的网页测试镜像，532 MB 不开 zram，1024 MB 的 zram 484 MB；2048、4096 MB 是 2 GB 档的网页测试镜像；浸泡是 2 GB 档的镜像，6 轮）。「最后一步」是低内存清理结束前台应用的网页（[17](17-app-sandbox.md) §5.1）；每轮用时是每一整轮用例的时间。

| 运行 | QEMU 的内存（MemTotal） | 网页 | 每轮用时（s） | 最少可用 | 应用组的 PSI 最高 some / full（avg10） | 为内存结束的 | 最后一步 | 结果 |
|---|---|---|---|---|---|---|---|---|
| 压力，改之前 ×2 | 532 MB（485 MB） | 开 | — | 127 MB（卡住前最后的样本） | 16.3% / 8.1%（132 s 的样本） | 后台的都结束了 | — | 15 分钟的期限到了也没跑完，两次 |
| 压力，按默认 ×2 | 532 MB | 不开（485 < 700） | 25.4、22.3、17.2、16.8、23.2；20.0、24.8、18.2、17.8、18.0 | 113；113 MB | 27.1% / 15.9%；8.7% / 2.7% | 4 个应用；3 个应用 | 0 | 通过（17/17），163 s；132 s |
| 压力，放开网页，最后一步只在循环上 ×2 | 532 MB | 开 | —；— | 115；78 MB | 22.9% / 20.3%；65.9% / 35.9% | 2 个应用；4 个应用 | 0（没开到网页）；1，晚了 4 分钟 | 都正常结束，第 1 轮失败：一次看视频那步超时，一次等的网页没出来；206 s；414 s |
| 压力，放开网页，加了循环外的看守 ×3 | 532 MB | 开 | —；—；— | 83；121；83 MB | 24.6% / 15.9%；28.8% / 20.7%；27.8% / 14.3% | 4 个应用；2 个应用；4 个应用 | 1，后台最后一个结束后 20.9 s（看守，循环停了 20.2 s）；0（没开到网页）；1，18.7 s（看守，16.4 s） | 都正常结束，第 1 轮失败：两次等的网页被关掉了（设计如此），一次看视频那步超时；450 s；208 s；427 s |
| 压力，按默认，加了看守 | 532 MB | 不开（485 < 700） | 25.5、31.3、23.8、17.9、18.3 | 109 MB | 23.2% / 17.4% | 6 个应用 | 0 | 通过（17/17），180 s |
| 压力，放开网页，开着循环看门狗的日志行 ×4（2026-12-22） | 532 MB | 开 | —；—；—；— | 108；81；104；87 MB | 22.5% / 12.9%；25.4% / 11.6%；26.5% / 14.6%；22.9% / 9.8% | 每次 4 个应用 | 每次 1（看守：15.8、13.1、23.6、10.2 秒没做内存检查） | 都正常结束，第 1 轮失败：等的网页被关掉（设计如此）；每次循环卡两回，停在哪里见 [17](17-app-sandbox.md) §5.1 |
| 压力，放开网页 ×2（2026-12-22） | 640 MB（592 MB） | 开 | —；— | 185；138 MB | 45.6% / 28.2%；36.5% / 20.6% | 3 个应用；3 个应用 | 1，循环自己的，网页起来 23 秒、90 秒以后 | 都正常结束，第 1 轮失败：网页为内存关掉；413 s；246 s |
| 压力，放开网页 ×2（2026-12-22） | 768 MB（718 MB） | 开 | 94.5、49.0、44.9、46.0、50.3；87.3、48.6、46.4、47.7、47.6 | 256；246 MB | 25.5% / 13.6%；29.6% / 18.2% | 5 个网页、11 个应用；4 个网页、11 个应用 | 0 | 通过（22/22），309 s；303 s |
| 压力 | 1024 MB（969 MB） | 开 | 108.6、25.3、16.5、17.7、27.7 | 428 MB | 0 / 0 | 没有 | 0 | 通过（22/22），237 s |
| 压力，加了看守 | 1024 MB | 开 | 97.5、39.1、32.3、28.5、128.3 | 427 MB | 0.18% / 0 | 没有 | 0 | 第 5 轮看视频那步超时（21/22），366 s |
| 压力 | 2048 MB（1974 MB） | 开 | 75.5、29.6、33.0、28.1、29.5 | 1348 MB | 0 / 0 | 没有 | 0 | 通过（22/22），224 s |
| 压力 | 4096 MB（3983 MB） | 开 | 95.2、45.1、20.3、127.3 | 3326 MB | 0 / 0 | 没有 | 0 | 第 4 轮看视频那步超时（17/18） |
| 浸泡 | 1024 MB | — | 6 轮 773 s | 548 MB（静置 615 → 589） | 没采 | 没有 | 0 | 通过 |
| 浸泡 | 2048 MB | — | 6 轮 749 s | 1517 MB（静置 1608 → 1636） | 没采 | 没有 | 0 | 失败：泄漏判定，phone-shell 的线程 28 → 40（多 6 个，限 4 个） |
| 浸泡，加了循环外的看守 | 2048 MB | — | 6 轮 858 s | 1539 MB（静置 1612 → 1652） | 没采 | 没有 | 0 | 通过，phone-shell 的线程 41 → 41：上一行开头的 28 是 Shell 还没把线程开到平常那么多时采的，不是泄漏 |
| 浸泡，静置算到 Shell 那一行为止（2026-12-22） | 2048 MB | — | 6 轮 703 s | 1526 MB（静置 1612 → 1632） | 没采 | 没有 | 0 | 通过，phone-shell 的线程 40 → 41；静置是开机后 56–206 秒，Shell 33 秒起来（[40](40-testing.md) §11.1） |

  - 和上一条（wt-zramsmall）比没有变坏：1024 MB 的压力测试那时 214 s、最少可用 325 MB、整机 PSI 最高 1.86% / 1.71%、结束 3 个应用，这次 237 s、428 MB、1.15% / 1.15%、什么都没结束，加了看守再跑一次最少可用 427 MB、1.33% / 1.15%、什么都没结束（第 5 轮看视频那步超时）；浸泡 1024 MB 那时 752 s、静置 622 → 597（最少 550），这次 773 s、615 → 589（最少 548）；2 GB 浸泡那时 684 s、静置 1615 → 1577（最少 1539），这次 749 s、1608 → 1636（最少 1517），加了看守再跑 858 s、1612 → 1652（最少 1539，多出的时间多半是那时云主机上别的任务，没量）；那时的压力测试没有 2048 MB 的，1556 MB 的两次 PSI 也是 0、什么都没结束。每轮用时的出入和上一条一样是云主机的负载。2 GB 和 4 GB 上应用组的 PSI 一直是 0，最后一步和循环外的看守都没动（看守要应用组所有任务一起等内存 10 秒里的 25%）。
  - 对产品：4 GB 的 QCM6490 参考机不变：4096 MB 的运行里最后一步一次也没有、PSI 是 0，700 MB 的规则在 3983 MB 上不起作用；一加 6T（6–8 GB）同样不变。真机上没跑过（**未验证**）。
- 内存压力触发器算什么（2026-12-22，wt-psitriggerwake；默认 `tight` 不变，[17](17-app-sandbox.md) §5.1；QEMU 带 zram，每种跑一次，532 MB 跑两次；**未上真机**）：
  - 这些运行：`make yocto-webswitch`（切换，4 轮）、`yocto-stress`（5 轮）和 `yocto-soak`（6 轮，每 30 秒采样），各用 `tight`（现在的，不给 `PRESSURE_TRIGGER`）、`PRESSURE_TRIGGER=wake`、`tight-under-25` 各跑一遍，同一个镜像。1556 MB 是 2 GB 档的网页测试镜像（MemTotal 1489 MB，zram 744 MB）；1024 和 532 MB 是 1 GB 档的（MemTotal 969 和 485 MB，zram 484 和 242 MB），532 MB 的切换和压力测试允许开网页（`STRESS_WEB_MIN=0`；照上一条的规则一个都不开），好让触发器有网页可结束。PSI 是整机 avg10 的最高值。「为内存结束的」写结束时可用内存在哪儿，括号里是光凭触发器算「紧张」的个数（`tight for the pressure trigger alone`），其余是数字定的（1024 和 532 MB 全是压力，10% 以上）。「最后一步」是清理结束前台应用的网页，和上一条一样；每轮用时是每一整轮用例的时间（浸泡的：平均，最少–最多）。浸泡每轮自己让一个应用从墓碑重新启动一次（它的墓碑用例），所以是 6。

| 运行 | QEMU 的内存 | 方式 | 每轮用时（s） | 最少可用 | 内存 PSI 最高 some / full | 换出去最多（MB） | 为内存结束的 | 从墓碑重新启动的 | 结果 |
|---|---|---|---|---|---|---|---|---|---|
| 切换 | 1556 MB | `tight` | 173.0、45.2、62.5、17.1 | 392 MB | 6.34% / 4.7% | 1 | 3 个网页，27–28%（3） | 0 | 通过，322 s |
| 切换 | 1556 MB | `wake` | 131.1、15.2、14.9、14.5 | 422 MB | 0.8% / 0.62% | 0 | 没有 | 0 | 通过，207 s |
| 切换 | 1556 MB | `tight-under-25` | 125.3、14.6、15.0、13.5 | 377 MB | 1.63% / 1.27% | 0 | 没有 | 0 | 通过，182 s |
| 压力 | 1556 MB | `tight` | 74.9、27.8、21.9、17.5、18.1 | 870 MB | 0 / 0 | 0 | 没有 | 0 | 通过，185 s |
| 压力 | 1556 MB | `wake` | 57.1、25.2、20.7、18.0、18.4 | 889 MB | 0 / 0 | 0 | 没有 | 0 | 通过，159 s |
| 压力 | 1556 MB | `tight-under-25` | 59.2、29.9、21.9、25.2、28.4 | 878 MB | 0 / 0 | 0 | 没有 | 0 | 通过，186 s |
| 切换 | 1024 MB | `tight` | 171.7、167.6、117.4、99.1 | 356 MB | 6.2% / 5.64% | 12 | 19 个网页、4 个应用，33–51%（23） | 4 | 通过，571 s |
| 切换 | 1024 MB | `wake` | 147.9、145.1、88.1、82.4 | 248 MB | 27.35% / 22.3% | 174 | 17 个网页，23–42%（0） | 0 | 通过，477 s |
| 切换 | 1024 MB | `tight-under-25` | 164.6、175.4、79.6、90.2 | 258 MB | 29.65% / 23.3% | 141 | 17 个网页，25–32%（0） | 0 | 通过，537 s |
| 压力 | 1024 MB | `tight` | 85.3、31.8、17.3、17.6、16.9 | 417 MB | 1.05% / 1.05% | 0 | 没有 | 0 | 通过，190 s |
| 压力 | 1024 MB | `wake` | 73.2、18.9、19.2、20.6、22.3 | 419 MB | 1.15% / 0.97% | 0 | 没有 | 0 | 通过，182 s |
| 压力 | 1024 MB | `tight-under-25` | 100.3、29.6、25.4、25.6、22.7 | 430 MB | 0.48% / 0.46% | 0 | 没有 | 0 | 通过，239 s |
| 切换 | 532 MB | `tight` | —；— | 136；114 MB | 25.82% / 18.9%；26.13% / 23.79% | 42；71 | 没有；没有 | 0；0 | 两次都在第一个网站的最后一步 |
| 切换 | 532 MB | `wake` | —；— | 108；120 MB | 46.19% / 37.21%；31% / 22.44% | 62；177 | 没有；没有 | 0；0 | 两次都在第一个网站的最后一步 |
| 切换 | 532 MB | `tight-under-25` | —；— | 131；114 MB | 30.48% / 23.66%；51.22% / 43.05% | 123；204 | 没有；2 个网页、2 个应用，32–52%（0） | 0；0 | 第一个网站的最后一步；第三个 |
| 压力 | 532 MB | `tight` | —；129.5、68.4、71.3、71.6 | 148；136 MB | 37.33% / 31.73%；34.2% / 35.04% | 187；213 | 4 个应用，30–39%（3）；4 个网页、12 个应用，28–50%（11） | 1；9 | 第 1 轮的最后一步；第 5 轮 |
| 压力 | 532 MB | `wake` | —；— | 120；139 MB | 39.21% / 33.05%；52.53% / 42.25% | 57；144 | 没有；3 个应用，35–50%（0） | 0；0 | 第 1 轮看视频那步超时（什么都没结束）；第 1 轮的最后一步 |
| 压力 | 532 MB | `tight-under-25` | 131.5、70.7、75.3、75.5；166.7、96.6、83.1 | 125；125 MB | 43.61% / 38.81%；62.04% / 49.33% | 203；210 | 4 个网页、11 个应用，33–48%（0）；3 个网页、9 个应用，27–49%（0） | 8；6 | 第 5 轮的最后一步；第 4 轮 |
| 浸泡 | 1556 MB | `tight` | 71（61–86） | 1031 MB | 没有采样 | 没有采样 | 没有 | 6 | 通过，756 s |
| 浸泡 | 1556 MB | `wake` | 75（63–87） | 1050 MB | 没有采样 | 没有采样 | 没有 | 6 | 通过，767 s |
| 浸泡 | 1556 MB | `tight-under-25` | 72（66–82） | 1061 MB | 没有采样 | 没有采样 | 没有 | 6 | 通过，759 s |
| 浸泡 | 1024 MB | `tight` | 63（54–67） | 500 MB | 没有采样 | 没有采样 | 没有 | 6 | 通过，696 s |
| 浸泡 | 1024 MB | `wake` | 72（61–86） | 554 MB | 没有采样 | 没有采样 | 没有 | 6 | 通过，757 s |
| 浸泡 | 1024 MB | `tight-under-25` | 68（63–71） | 527 MB | 没有采样 | 没有采样 | 没有 | 6 | 通过，732 s |
| 浸泡 | 532 MB | `tight` | 73（69–76）；85（79–94） | 144；148 MB | 没有采样 | 没有采样 | 13 个应用，27–35%（13）；27 个应用，27–36%（26） | 6；6 | 6 轮，泄漏判断失败（phone-shell 的线程），两次都是 |
| 浸泡 | 532 MB | `wake` | 86（80–95）；80（77–86） | 140；145 MB | 没有采样 | 没有采样 | 1 个应用，33%（0）；1 个应用，29%（0） | 6；6 | 6 轮，泄漏判断失败（phone-shell 的线程），两次都是 |
| 浸泡 | 532 MB | `tight-under-25` | 80（77–87）；59（54–64） | 145；147 MB | 没有采样 | 没有采样 | 2 个应用，28–33%（0）；没有 | 6；6 | 6 轮，泄漏判断失败（phone-shell 的线程）；通过，674 s |

  - 1556 MB（2 GB 手机减去固件）两种新方式什么都没结束，`tight` 光凭触发器结束了 3 个网页，当时可用的 27–28%；停顿更低，每轮不更慢。没有提前结束什么。
  - 1024 MB 两种都留下了 `tight` 结束的那 4 个冻结的应用（所以没有一个要重新启动），网页结束了 17 个而不是 19 个，但更晚、是压力结束的：内存降到 248–258 MB（`tight`：356），zram 收了 141–174 MB（12），PSI 涨到 some 27–30%、full 22–23%（6.2% 和 5.6%）。2026-12-21 算的一个都不会结束（[17](17-app-sandbox.md) §5.1），是照 `tight` 自己那次的内存状态算的；没有它提前的结束，内存降得更低。
  - 532 MB 开着网页，切换和压力测试每次都失败，和 `tight` 一样，失败在最后一步（700 MB 以下不开网页的原因，见上一条），只有一次不是：`wake` 的第一次压力测试，看视频那步超时，什么都没结束。压力测试失败前的整轮：`tight` 0 和 4，`wake` 0 和 0，`tight-under-25` 4 和 3；两种新方式的 PSI 最高值都更高。
  - 532 MB 的浸泡正是这个建议说的情形：`tight` 结束了 13 个和 27 个冻结的应用，除了一个都是光凭触发器，当时可用的 27–36%，从上一次检查以来的停顿多数不到 2%（最高 7.8%）；`wake` 每次结束 1 个，`tight-under-25` 2 个和 0 个，都是压力（10–12.7%）。1556 和 1024 MB 哪种方式都什么也没结束。每轮用时随这一次运行变，不随方式变。532 MB 的 6 次浸泡有 5 次泄漏判断失败，哪种方式都有（`tight-under-25` 的第二次通过了），都失败在 phone-shell 的线程上（轮完比轮前多 4–7 个，上限 4；静置时 27 → 39–41），和前几条一样；其中 `wake` 和 `tight-under-25` 的三次，它打开的文件在轮里还多了 35–36 个（`tight` −10 和 20），静置时还回去了（60 → 63）。每次运行先跑过一次浸泡，那时报告读的是 Shell 的输出（低内存的行只在失败的用例前后才有，所以没数到结束；现在报告读 Shell 自己的日志，[40](40-testing.md) §11.1），每种方式都跑完了 6 轮，只有一次没有：532 MB 用 `wake` 时自测的渲染器开机没起来。
  - 没有一次内核 OOM 杀进程（控制台里也没有）或渲染器重启，也没有一次跑过时限。每轮用时随云主机的负载变，和随方式变一样多（1024 MB 的压力测试用 `tight-under-25`：239 s，什么都没结束，PSI 不到 0.5%）。
  - 所以默认还是 `tight`：`wake` 在 532 MB 更差，两种都为留下那 4 个应用让 1024 MB 的停顿涨了四到五倍，虽然 532 MB 的浸泡里 `tight` 结束的冻结应用它们几乎都留下了。要上真机试的是 `tight-under-25`（[45](45-6t-checklist.md) §14.142、[46](46-qcm6490-checklist.md) §4.10）。
  - 对产品：4 GB 的 QCM6490 参考机没有 zram，跑同一个 `checkMemory`。1556 MB 新方式没有比 `tight` 早结束什么（什么都没结束），上一条 4096 MB 的运行 PSI 是 0，所以 4 GB 的手机上触发器很少响；响的时候 `wake` 和 `tight-under-25` 结束得更晚，不是更早。默认不变，对它们什么都不变。真机上没跑过（**未验证**）。

#### 9.10.2 硬件

只列和 §9.3 不同的；其余同 §9.3，去掉了前摄像头和通知灯（外屏替它提示）；NFC 是选装（§9.14.4）。

| 部件 | 型号 | 接口 | 主线驱动 | Kario | 状态 |
|------|------|------|---------|-------|------|
| 内屏 | Densitron DMT028VGHMCMI-1A，2.8 寸 480×640 IPS，竖装 | DSI 2 通道，过铰链 | `densitron,dmt028vghmcmi-1a`、`sitronix,st7701`，`drivers/gpu/drm/panel/panel-sitronix-st7701.c` | 和九宫格直板一样 | 叠加层合进去 ✓，**未上真机** |
| 外屏 | Sharp LS013B7DH05，1.26 寸 144×168 黑白记忆屏（反射式，20.88 × 24.36 mm）；带前光的同一块屏是 Azumo 11655-03 | SPI（spi10，GPIO 40–43，1 MHz，片选高有效；装了 eSE 时片选改用 GPIO，§9.14.4），使能 GPIO 82，VCOM 接 LPG 的第一个 PWM（64.1 Hz，数据手册要 57–66 Hz） | `sharp,ls013b7dh05`，`drivers/gpu/drm/tiny/sharp-memory.c`（`CONFIG_TINYDRM_SHARP_MEMORY`，DRM 驱动名 `sharp_memory_display`） | `sku.json` 的 `outer`；Shell 说它显示什么（协议的 `outer`，§9.10.14），phone-paint 画它 | 叠加层合进去 ✓，VCOM 频率的检查 ✓，机型进了 BSP 层就查外屏和盖子的内核选项（§9.10.13 第 4 条）；Shell 这边 ✓（单元测试、开发机的自测），phone-paint 那边 ✓（Rust 单元测试、开发机上的 `TestOuterOnPhonePaint`），**未上真机** |
| 合盖开关 | TI DRV5032 霍尔开关，磁铁在上半部 | GPIO 90（PDC 能唤醒） | `gpio-keys`，`drivers/input/keyboard/gpio_keys.c`（`EV_SW`、`SW_LID`） | `[input] lid = "Lid"`，`sku.json` 的 `lid`；phone-paint 读它、报给 Shell（§9.10.8） | 叠加层合进去 ✓；Kario 这边单元测试和开发机的自测 ✓，**未上真机** |
| OK 键的指纹 | 电容式面积传感器做 OK 键的表面（§9.10.5）：FPC1025 一类，160×160 像素、508 dpi，感应面 8 × 8 mm，12 × 12 mm 的封装就是键帽；片上比对（match-on-chip）在模组的 MCU 里 | 传感器到 MCU 是 SPI（模组里面）；模组到 SoC 是 USB 2.0 全速，接 usb_2 | 内核不用驱动（USB 设备）；比对在 libfprint（LGPL）的片上比对驱动（goodixmoc、fpcmoc、elanmoc、synaptics、egismoc），**主线没有指纹子系统**（`driver = "none"`） | 键盘的 `fingerprint = "ok-key"`、`fingerprint_mm = [8.0, 8.0]`、`fingerprint_cap_mm = [12.0, 12.0]`（`sku.py` 查感应面在键帽里），`sku.json` 的 `fingerprint_at`；keystored 没有这种传感器的后端 | 键帽大小、libfprint 认的模组买不买得到**未验证**；Kario **未实现** |
| 第二个 USB 控制器 | QCM6490 的 usb_2（只有 USB 2.0） | SoC | `qcom,snps-dwc3`，`drivers/usb/dwc3/dwc3-qcom.c` | 只接指纹传感器 | **未验证** |
| NFC 和安全芯片（选装） | 同 §9.3 的 SN220，结构允许才装（§9.14.4） | I2C、中断、使能、SWP 同 §9.3；eSE 的 SPI：和外屏共用 spi10（模组只有这一条），两个都用 GPIO 片选，或者不接（§9.14.4） | 同 §9.3 | 装了才写 `nfc`（`nci:/dev/nxp-nci`）；不写时 phone-nfcd 直接退出 | 结构**未定**；**未上真机** |
| 指纹的电源开关 | GPIO 83 控制的负载开关 | GPIO | `regulator-output`，`drivers/regulator/userspace-consumer.c`（开关本身是 `regulator-fixed`，`drivers/regulator/fixed.c`） | keystored 在提示时写 sysfs 的 `state` 上电 | Kario **未实现** |
| 摄像头 | IMX258 13 MP 加 DW9714 对焦，在上半部的外面 | CSI-2 2 通道，过铰链 | `sony,imx258`、`dongwoon,dw9714`（同 §9.3） | 扫码：§9.10.6 | **未验证** |
| LPG | PM8350C：通道 1 给外屏的 VCOM，通道 2 键盘背光，通道 3 外屏的前光，PWM 3 给内屏的背光 | SPMI | `qcom,pm8350c-pwm`，`drivers/leds/rgb/leds-qcom-lpg.c` | `keyboard_backlight = "white:kbd_backlight"`，没有 `[leds]` | **未验证**；VCOM 的 16.7 ms 周期，驱动选 32 kHz 时钟、9 位，出 64.1 Hz（照 `lpg_calc_freq` 算的 ✓），32 kHz 时钟挂起时还走，挂起时真出不出 PWM **未验证**；通道 3 灌 20 mA 够不够**未验证**；模组只写 2 路 PWM，四路都引出来**未核实**（§9.2.1） |

接线（板子文件的 `[wiring]`）：键盘还在 i2c9 的 0x34，中断 GPIO 77（和直板一样）；合盖 GPIO 90；外屏的使能 GPIO 82；指纹的电源 GPIO 83。这四个脚在 6.18 和 7.1-rc1 的 Fairphone 5 树里都空着、不在 QUP 的脚上；翻盖底板的树里 83 是指纹开关的 `regulator-fixed`，77、82、90 空着、留给叠加层。77、90 在 SC7280 的 PDC 唤醒表里（`sku.py check` 核对，§2）。合盖原来在 GPIO 78：它在 7.1-rc1 的 Fairphone 5 树里是前摄像头（S5KJN1）的复位脚。`sku.py parts qcm6490-flip` 打出整张清单。

直板的键盘中断原来在 GPIO 64，不在 `sc7280_pdc_map` 里（6.18 和 7.1-rc1 都是：60、61、63、68 有，64 没有），深度睡眠时按键可能叫不醒手机；2026-11-26 换到了 GPIO 77，`sku.py check` 从此查每块板子的唤醒脚（§2）。翻盖原来打算用的 GPIO 52、54 是 Fairphone 5 触摸屏的 spi13，48 是 spi12 的，都不能用。

#### 9.10.3 外屏选哪块（按待机选）

外屏要一直显示时间，所以比的是「一直显示的时钟」要多少电。功耗是数据手册的数；折到电池端、一天多少是**估计**，按 3.85 V 的电池算，和 7 天的预算（一天约 231 mAh，§9.10.10）比：

| 屏 | 种类 | 一直显示时的功耗（数据手册） | 电池端、一天（**估计**） | 黑暗里 | 主线驱动 | 单价（**估计**） |
|----|------|-------------|-------------|-------|---------|-------------|
| Sharp LS013B7DH05，1.26 寸 144×168（选这块） | 记忆屏，黑白，反射式 | 保持画面 25 µW（最大 125 µW），每秒改一次 35 µW（最大 150 µW），在 VCOM 60 Hz 时量的（Sharp 规格书 LD-27503A，表 6-5） | 约 0.01 mA，约 0.2 mAh | 看不见；带前光的同一块屏（Azumo 11655-03）LED 20 mA、3 V 时 60 mW，按键时亮几秒 | `sharp,ls013b7dh05`，`drivers/gpu/drm/tiny/sharp-memory.c`（6.18、7.1-rc1 都有） | 10 美元，带前光的**未验证** |
| SSD1306 OLED，0.96 寸 128×64 | OLED，黑白，自己发光 | 逻辑 180 µA；屏在一半像素亮、9 V 时 7.3 mA（约 66 mW），用芯片里的升压时电池端 18.8 mA；睡眠 1 µA；亮度 10000 小时降到一半（EastRising ER-OLED0.96 数据手册） | 只亮时间那 10–20% 的像素，约 2–4 mA，50–100 mAh；常亮约 14 个月亮度掉一半，而且烧屏 | 自己发光 | `solomon,ssd1306`、`sinowealth,sh1106` 等，`drivers/gpu/drm/solomon/ssd130x.c`（加 `ssd130x-spi.c`、`ssd130x-i2c.c`） | 2–4 美元 |
| ST7735S TFT，1.44 寸 128×128 | LCD，彩色，透射式 | 背光 15 mA、3.2 V 时 48 mW（Orient AFK128128A1），20 mA 时 64 mW（Rocktech RK014CE06A）；逻辑约 10 mA（4D Systems 4DLCD-144） | 约 25 mA，约 600 mAh，一天就是预算的 2.6 倍；背光调到 10% 也还要几 mA | 有背光 | `sitronix,st7735r`，`drivers/gpu/drm/sitronix/st7735r.c`（6.18、7.1-rc1 都在这里，原来在 tiny/）；别的 MIPI DBI 小屏 `drivers/gpu/drm/tiny/panel-mipi-dbi.c` | 2–3 美元 |

选记忆屏：

- 只有它能一直显示又几乎不费电。一直显示的时钟在 OLED 上一天要 50–100 mAh，是 7 天预算的四分之一到一半，还会烧屏；TFT 一天几百 mAh，只能亮几秒就灭，那就不是「不开盖看时间」了。
- 代价是黑白、小，黑暗里看不见。前光用同一块屏带前光的模组（Azumo 11655-03），接 LPG 的通道 3，按键时亮约 3 秒：一天 30 次约 5 J，约 0.4 mAh。前光模组的价钱、厚度**未验证**。
- 电子纸也不费电，但刷新要几百毫秒到几秒，主线没有这种小尺寸的驱动。
- QCM6490 只有一个 DSI 主机（`mdss_dsi`，没有 dsi1），内屏占了它，所以外屏只能走 SPI；SPI 的小屏在主线里都是一块屏一个 DRM 设备。
- 数据手册的另外几条：SPI 最快 1.1 MHz（板子用 1 MHz）；VCOM（EXTCOMIN）57–66 Hz，上面的功耗都是 60 Hz 时量的，所以 VCOM 照它出 64.1 Hz（原来的 1 秒不合规格书）；静止的画面至少 2 小时重写一次。

#### 9.10.4 合盖开关和铰链

- 霍尔开关：TI DRV5032 是 µA 级的（数据手册的数，选哪个后缀**未验证**），推挽输出的型号不用上拉；合上时磁铁靠近、输出变低，gpio-keys 报 `SW_LID = 1`。一加 6T 的设备树就是这样接的（`sdm845-oneplus-common.dtsi` 的 “Hall Effect Sensor”）。脚要在 PDC 的唤醒表里，开盖才叫得醒手机（`sku.py check` 核对，§2）；logind 已经不管合盖（[28](28-battery.md)），合盖的事由 Shell 做（§9.10.8）。
- 铰链的排线过：内屏的 DSI（2 对数据加时钟）、外屏的 SPI 加使能和 VCOM、摄像头的 CSI（2 对加时钟）和 CCI、上半部传感器的 I2C、听筒、供电和地，约 30–40 根，差分线 100 Ω；排线要经得起 10–20 万次开合（**估计**）。上半部只有内屏、外屏、摄像头、闪光灯、听筒和光线距离传感器（朝里，挨着听筒）；天线放在下半部，离铰链的金属远一点。

#### 9.10.5 OK 键的表面就是指纹传感器

- 在哪、怎么读：导航键中间的 OK 键，键帽的表面就是传感器。它是电容式的面积传感器（不是要划过去的条形传感器），涂层封装，手指放上去就读，不用按；键帽下面还是 OK 键的锅仔片，用力按下去才算按了 OK。键帽 12 × 12 mm、圆角，方向键围一圈，整个导航键区约 28 mm（**估计**）。
- 尽量大：比对靠的是感应面上的细节点，面积越大，细节点越多，拒识越少。笔记本电源键里的汇顶传感器只有约 4 × 3.25 mm（13 mm²）；FPC1025 一类是 160×160 像素、508 dpi，感应面 8 × 8 mm（64 mm²），封装 12 × 12 mm（也有 14 mm 的圆封装），就是能做的最大键帽。再大的 FPC1020（9.6 × 9.6 mm）封装 14 × 14 mm，导航键区就太大了。
- SKU：键盘文件写 `fingerprint = "ok-key"`、`fingerprint_mm = [8.0, 8.0]`（感应面）、`fingerprint_cap_mm = [12.0, 12.0]`（键帽），都是宽、高的毫米数。`sku.py` 查感应面放得进键帽，真板子的键盘两个都要写，没有传感器的键盘不能写。大小不进 `sku.json`：运行时没人读，是给做板子的人的。
- 只在系统的生物识别提示开着时上电、监听：平时负载开关（GPIO 83）断开，传感器和它的 MCU 都不耗电；keystored 为系统的提示上电，手指放上去就采图、比对，提示关了就断电（[31](31-lock-and-biometrics.md) §4.5）。按 OK 键每次都碰到它，所以它从不用来解锁，应用也打不开它。提示开着的几秒里模组约几十 mA（**估计**）。确认框和录入界面照这个决定写的是把手指放在 OK 键上、不用按下（[31](31-lock-and-biometrics.md) §4.5）。
- 实话：主线内核没有指纹子系统。手机上常见的 SPI 指纹传感器直接接 SoC 时，比对要厂商在 TEE 里的程序，我们没有，做不了。
- 所以用片上比对的模组：传感器（SPI）接模组自己的一颗 MCU，模板存在 MCU 里、比对也在 MCU 里，主机经 USB 2.0 全速只收「对上了」。驱动是用户态的 libfprint（LGPL），它的片上比对驱动有 goodixmoc（汇顶）、fpcmoc（FPC）、elanmoc（义隆）、synaptics、egismoc（神盾）；按 §8.4 放进单独的、进沙箱的进程，Shell 和系统服务不链接它。keystored 要加这种「片上比对」的后端（**未实现**）。

候选（尺寸是数据手册的；键帽大小、libfprint 认的 USB 模组买不买得到，都**未验证**）：

| 传感器 | 感应面 | 封装 | 接口 | 比对在哪 | 合不合适 |
|------|------|------|------|------|------|
| FPC1025 加一颗 USB 的 MCU（FPC 的片上比对方案） | 8.0 × 8.0 mm（160×160，508 dpi） | 12 × 12 mm 方，或 14 mm 圆 | 传感器 SPI，模组 USB | 模组的 MCU | 选这一类；采图 5 mA，深睡 1 µA；fpcmoc 认不认这样的模组**未验证** |
| 汇顶 GF3258 / GF5288（前置电容式） | **未验证** | 12 × 12 mm | 传感器 SPI | 汇顶的片上比对方案（门锁用，带安全 MCU） | 同上，goodixmoc 认不认**未验证** |
| FPC1020 | 9.6 × 9.6 mm（192×192） | 14 × 14 mm | SPI | 要另配 MCU | 键帽要 14 mm，导航键区太大 |
| 笔记本电源键的片上比对传感器（汇顶等） | 约 4 × 3.25 mm | 按键形 | USB | 传感器里 | libfprint 认，但面积太小 |
| Toyonway TFP821 模组（FPC1025AM 加 ARM9） | 8 × 8 mm | 20 × 33 mm 的板 | 串口或 USB | 模组上 | 自己的协议，主机和模组之间没有认证（**未验证**有没有加密的版本），不能用在支付上 |

- 另一种：串口的指纹模组（Grow R502 那一类），协议是公开的，可主机和模组之间不加密、不认证，换一个模组就能说「对上了」，不能用在支付上。
- 支付和安全提示怎么用它、要什么能力：另一项并行的工作（[31](31-lock-and-biometrics.md)、[12](12-super-app-capabilities.md)），本节不重复。

#### 9.10.6 摄像头和扫码

IMX258 在两条 CSI 通道上：全尺寸 4208×3120 最多 15 帧，合并像素的 2104×1560 够扫码；DW9714 对焦，付款码要在 10 cm 左右对清楚。不装前摄像头：省钱，铰链的排线也窄一点；代价是不能视频通话时露脸。闪光灯留着，暗处扫码用。扫码要的软件有了：mediad 用 gozxing（ZXing 的 Go 移植，MIT）认二维码（`media/qrscan`，[11](11-platform-architecture.md)）；libcamera 的软件 ISP（经 phone-camerad，§8.4）和按对比度对焦（`camerad/src/focus.cpp`）2026-11-29 为 6T 写了，**未上真机**；这块板上都**未验证**。

#### 9.10.7 耳机孔、电池、USB-C

- 3.5 mm 耳机孔：要，理由同 §9.5；放在下半部的底边（和电池摆不摆得下**未验证**）。FM 不要，同 §9.5。
- 电池约 1800 mAh（约 4.0 × 45 × 65 mm，**估计**），在下半部的键盘下面；合着盖待机的目标是 7 天，按 §9.10.10 的预算约 9.7 天（**估计**）。更大、更密的电芯同样能用：2500 mAh 轻度使用约 7.0 天，一周轻度使用要约 2500 mAh（[28](28-battery.md) §13.1，**估计**）。
- USB-C 同 §9.3（pmic_glink）。

#### 9.10.8 合盖和开盖（实现了，**未上真机**；前光**未实现**）

- 开盖：唤醒，点亮内屏。有来电、设置了「开盖接听」时接听。没有锁屏 PIN 码时开盖就解开键盘锁；有 PIN 码时显示输入 PIN 码。
- 合盖：内屏马上熄灭，像熄屏一样锁上。正在通话时挂断（设置「合盖挂断」，默认开），但用着耳机、免提或蓝牙时不挂。响铃时合盖是静音。闹钟照响（侧面的键稍后提醒），媒体照放。
- 合着时键盘矩阵的键都不算（盖子压着）；电源键刷新外屏，有前光时亮几秒。
- 合盖开关是唤醒源；渲染器按 `sku.json` 的 `lid` 打开这个输入设备，读 `SW_LID`，交给 Shell（[23](23-renderer-protocol.md) 的 `lid`）。

做了的（2026-11-27；Rust 单元测试 `paint/src/lid.rs`，Go 单元测试 `shell/lid_test.go`，开发机的自测用例「翻盖的盖子」✓；**未上真机**）：

- 渲染器：phone-paint 按握手里 `device` 的 `lid` 打开那个输入设备（输入助手交过来，和声音开关一样），启动时用 `EVIOCGSW` 读一次，之后每动一下发 `{"t":"lid","shut":true|false}`；读不了、设备没了时报开着。它在 `ready` 里声明 `lid`；没声明的渲染器（老的、无头的、phone-gui）Shell 当盖子开着。协议是 `phone.frame/1` 的次版本增加，两边新旧搭配都不出错（[23](23-renderer-protocol.md) §2）。
- Shell（`shell/lid.go`），只照变化做事：
  - 合盖：响着的来电静音（来电还在，开盖就看到，写着「铃声已静音」）；内屏熄灭，锁和熄屏一样（有 PIN 码时过了宽限期锁上，宽限 0 就马上锁；没有 PIN 码不锁，和熄屏一样）。
  - 合着时：内屏不亮，来电、闹钟、通知、充电、自测脚本都点不亮它；按键都丢掉（日志记第一个和开盖时的总数），只有电源键、音量键、两个音量键的辅助功能快捷方式、耳机的媒体键和电脑发来的键（`kario device key`）还算；按键不说自己来自哪个设备，接着的 USB、蓝牙键盘的键也一起丢掉。电源键只做两件事：静音响着的来电、稍后提醒响着的闹钟，和开着盖时一样；别的都不做（不点亮内屏，不开电源菜单：那里没人能回答它；不开快速选卡），只是 2026-12-14 起再让外屏整块重画（§9.10.14）。音量键在合着时直接起作用（开着盖熄屏时第一下只点亮屏幕）。
  - 开盖：先补上合着时到期的锁，再点亮内屏，键盘的自动锁从开盖时重新计时；没有 PIN 码时解开键盘锁；有 PIN 码而且锁着时打开输入 PIN 码的界面（来电、闹钟这类浮层在前面、正在通话时不打开）。
- 闹钟和媒体不变：合着时闹钟照响，电源键稍后提醒；音量键照旧调音量，侧面的键稍后提醒闹钟**未实现**。

2026-12-14 做了的（`shell/lid.go`；Go 单元测试 `shell/lidcall_test.go`、`apps/settings/flip_test.go`，开发机的自测用例「翻盖来电」「翻盖通话」✓；**未上真机**）：「合盖挂断」和「开盖接听」，两个设置在单独的一页，设置 › 「翻盖」，默认都开着（§9.10.14）。合盖挂断贴着耳朵的通话，用户自己开了免提的、在有线或 USB 耳机上的、在蓝牙上的不挂：Shell 照 phone-audiod 报的通话的输出看，phone-audiod 分不出的输出（不读插孔的耳机，§9.3）当听筒。开盖接通合着盖子时响起的来电，合盖时被静音的除外。

没做的：

- 前光，按电源键亮几秒（§9.10.3）；侧面的键稍后提醒闹钟。

#### 9.10.9 外屏显示什么、什么时候亮（2026-11-26 的设计；2026-12-14 起 Shell 怎么做见 §9.10.14，两边不一样时以它为准）

- 一直显示：时间、日期、电量、信号。
- 有了才显示：未接来电和短信（只显示数目，从不写内容，§9.10.14；不照锁屏的隐私设置）、天气（来自一个「一瞥」的数据源，**未实现**）、来电是谁、闹钟（计时器**未实现**）、充电。
- 开着盖时空白（2026-12-14 以前的设计是只显示时间；为什么改见 §9.10.14）。
- 什么时候更新：有事件时；合着时每分钟一次，走 §9.10.10 的短唤醒（主线的驱动每次都发整块面板，§9.10.14）；每小时整个重写一次（数据手册：静止的画面至少 2 小时重写一次）；按电源键时，前光亮约 3 秒（前光**未实现**）。记忆屏一直显示；OLED 和 LCD 的外屏亮 5 秒就灭（**未实现**：Shell 只驱动留得住画面的外屏）。
- 默认值放在产品层（profile.d），设置在 设置 › 显示与亮度 › 外屏（**未实现**）。显示什么是 Shell 的策略，不进 SKU；SKU 只说外屏是什么屏（`kind`、`color`、大小）。

#### 9.10.10 待机：7 天的耗电预算（**估计**）

条件：合着盖、不用；驻留 LTE，寻呼周期 1.28 秒（PF=128，网络定的）；Wi-Fi 关；外屏显示时间，每分钟改一次；推送连着，学到的心跳 28 分钟（[21](21-push.md)）。电池 1800 mAh、3.85 V（约 6.9 Wh）：7 天是 168 小时，平均不能超过 10.7 mA；留 10% 给老化、低温和电量计的误差，是 9.6 mA，一天 231 mAh。每一行都是**估计**：数据手册的数是厂商在自己的系统上量的，在主线 Linux 上都**未验证**。

| 部件 | 待机时的状态 | 电池端平均（mA） | 一天（mAh） | 依据 |
|------|------|-----:|-----:|------|
| 模组睡眠：SoC 挂起、PMIC、基带 DRX 寻呼、4 GB 内存自刷新 | s2idle，SoC 进 AOSD、CXSD | 5.5 | 132 | Quectel SG560D 硬件设计手册 V2.0（2024-03-05）§6.3 表 60（SG560D-CE），睡眠、USB 断开，典型值：LTE-FDD PF=128 5.49 mA，LTE-TDD 5.56 mA；PF=32 7.85，PF=64 6.38，PF=256 5.09（-EM 的表 61 是 5.80、6.04，比 -CE 高） |
| 其中内存自刷新 | 4 GB（2 GB 少约 0.45 mA） | 0.9–1.1 | 算在上一行 | Micron LPDDR4X Z42N 的 IDD6：每颗 16 Gb，VDD1 0.32 mA、VDD2 0.77 mA（25 °C） |
| 内屏和背光 | 关，DSI 和电源都断 | 约 0 | 0 | |
| 外屏保持画面，LPG 出 VCOM | 记忆屏保持，VCOM 64.1 Hz | 0.06 | 1.4 | 屏 25 µW（§9.10.3），约 0.01 mA；LPG 在 32 kHz 时钟上的电流**未验证**，按 0.05 mA 留 |
| 外屏每分钟改时间 | 一天 1440 次短唤醒，每次 50–100 mJ | 0.22–0.43 | 5–10 | 恢复、挂起约 0.2–0.3 秒，约 0.3 W；主线的驱动每次都发整块面板，168 行 1 MHz 约 27 ms（只发时间那几行要几毫秒，§9.10.14） |
| 推送心跳 | 学到 28 分钟，走 LTE，一天 51 次，每次 0.455 mAh | 0.98 | 23.4 | [28](28-battery.md) §8 的唤醒模型（网络的尾巴 10 秒，醒着 10 秒）；LTE 的量级见 Huang 等，MobiSys 2012：升到连接态 1.2 W、0.26 秒，尾巴 1.06 W、11.6 秒 |
| 例行唤醒 | 并进心跳的唤醒 | 0 | 0 | 不并、每 15 分钟一次是一天 96 次、每次约 1 J：0.30 mA，7.3 mAh |
| 基带叫醒主机 | 来电、短信，一天约 20 次 | 0.06 | 1.4 | 每次醒着 10 秒，约 1 J |
| 传感器和小芯片 | VCNL4040 关断 0.2 µA，BMA400 睡眠 0.16 µA，DRV5032 1.3–1.6 µA，TCA8418 空闲 3 µA，DRV2605L 待机 4.1 µA；指纹断电 | 0.01 | 0.2 | 各自的数据手册 |
| Wi-Fi | 关 | 0 | 0 | |
| 合计 | | 约 6.9 | 约 166 | 1800 mAh 约 10.8 天，留 10% 约 9.7 天 |

Wi-Fi 开着（连着、省电模式、广播不叫醒主机）：多约 0.5–1.5 mA（WCN6750 的数不公开；Huang 2012 量的旧手机收信标平均约 1.6 mW）。心跳改走 Wi-Fi，网络几乎不花电，一次只剩醒着的 10 秒，约 1 J，平均 0.16 mA 而不是 0.98。合计约 6.6–7.6 mA，留 10% 约 8.9–10.2 天。基带照样驻留 LTE 等来电，模组那一行不变。

哪些情况会达不到（别的照上表）：

| 情况 | 合计（mA） | 留 10% 的天数 |
|------|-----:|-----:|
| 上表 | 6.9 | 9.7 |
| 内存 2 GB（对照） | 6.5 | 10.4 |
| 例行唤醒不并进心跳，每 15 分钟一次 | 7.2 | 9.3 |
| 心跳 10 分钟 | 8.7 | 7.8 |
| 心跳 5 分钟（运营商的 NAT 超时短） | 11.4 | 5.9 |
| 外屏每分钟醒来都留 10 秒 | 10.9 | 6.2 |
| 网络给的寻呼周期 PF=32（0.32 秒；表 60 的 LTE-FDD 7.85 mA，多约 2.4 mA） | 9.3 | 7.3 |
| 驻留 5G NR（表 60：寻呼周期 1.28 秒时比 LTE 多 1.86 mA（FDD）到 2.38 mA（TDD）；板子的 `[modem_modes]` 不许，下面第 6 条） | 8.8–9.3 | 7.2–7.7 |
| 主线的睡眠电流比手册高 2 mA | 8.9 | 7.6 |
| 基带每 5 分钟叫醒主机一次（一天 300 次） | 7.8 | 8.7 |
| 固件没插充电器也发 USB 通知，每 15 分钟一次（每个是一次约 1 J 的唤醒：一天一次 0.003 mA，一天 96 次 0.29 mA；下面第 2 条） | 7.2 | 9.3 |

心跳间隔的下限：别的照上表，留 10% 要 7 天，网络的尾巴 10 秒时学到的心跳不能短于约 7.4 分钟，20 秒时不能短于约 13 分钟（[28](28-battery.md) §8 的表：一次唤醒 0.455、0.816 mAh）。余量约 2.7 mA：主线的睡眠电流比手册高出约 2.7 mA，就吃完了。

软件上必须成立的（都是**估计**出来的条件；没注明的都**未实现**）：

1. 挂起：熄屏 30 秒后挂起（[28](28-battery.md) §3 已有）。挂起时 SoC 要进 AOSD 和 CXSD：debugfs 的 `qcom_stats` 里 `aosd`、`cxsd` 的计数每次挂起都涨，`suspend_stats` 的失败不涨；每个驱动都放掉投票：MDSS 关，usb_2 和指纹的负载开关断，dwc3 挂起，ath11k 关或者进 WoW。量出来的睡眠电流要在手册的 0.5 mA 以内（**未验证**）。
2. 唤醒源只有这些：基带（GLINK 的 IPCRTR 通道，6T 的 `phone-qcom-wake` udev 规则打开它，翻盖的机型 `kario-qcm6490` 也装了它）、RTC 闹钟、合盖 GPIO 90、键盘 GPIO 77、电源键（PMK8350 的 KPDPWR）、充电（pmic_glink）。加速度计、光线距离、指纹、Wi-Fi 的广播都不能叫醒。6.18 的 GLINK 不让任何通道唤醒系统；kario-bsp 的内核补丁 0012（2026-12-18，wtb-qcm6490glinkwake：sdm845-mainline 的 `e4766e848a63`，6T 的内核带着的那个提交）让远端打开的每个通道都能唤醒、默认都不打开，打开了的通道上每收完一条消息就是一次唤醒事件，这条规则就有 IPCRTR 通道可打开了（kario-bsp 的主机测试 ✓，旧代码失败；内核编过；**未上真机**，[28](28-battery.md) §13.2「QCM6490 的电源路径」、[46](46-qcm6490-checklist.md) §10.2）。充电（pmic_glink）：插上、拔掉由 ADSP 经 pmic_glink 报；6.18 的 `qcom_battmgr` 只报软的唤醒事件，结束不了 s2idle；kario-bsp 的内核补丁 0013（2026-12-18，wtb-qcm6490chargerwake）让电池管理的设备 `pmic_glink.power-supply.0` 在 USB 和无线充电的通知上唤醒系统，默认打开；电池的报告不叫醒，所以上表不变（kario-bsp 的主机测试 ✓，旧代码失败；内核编过；**未上真机**，[28](28-battery.md) §13.2「QCM6490 的电源路径」、[46](46-qcm6490-checklist.md) §9.2、§10.2、§10.3）。没插充电器时固件要是也发 USB 通知，每一个都是一次唤醒（「哪些情况会达不到」）。
3. 外屏的分钟更新走短路径：盖子合着时 RTC 每分钟叫醒，画上时间（主线的驱动发整块面板，SPI 约 27 ms；§9.10.14），马上再挂起，不留 28 §3 的 10 秒；同一分钟的别的闹钟合进来；每小时整个重写一次。Shell 的睡眠策略要多一种「外屏唤醒」。Shell 这边做了（[28](28-battery.md) §3：外屏睡着保持画面、盖子合着时，RTC 在每分钟的第 1 秒叫醒，改完时间马上再挂起；13 秒内有别的事到期就是一次普通唤醒，照留 10 秒；单元测试 ✓，**未上真机**）；2026-12-14 起 Shell 每分钟把时间、每小时把整个画面发给渲染器，挂起前最多等 0.5 秒，等渲染器说面板上已是最后一帧（§9.10.14）；phone-paint 画出来、提交返回后回答（2026-12-15，§9.10.14，**未上真机**）。
4. 周期唤醒只有一种：合着盖时，28 §3 的「最迟 15 分钟」例行唤醒放宽到推送学到的心跳（最长 28 分钟），任务跟着心跳的那次唤醒跑。Shell 这边做了（[28](28-battery.md) §3：RTC 定在心跳后 10 秒兜底，推送连接靠不上时照旧 15 分钟；单元测试 ✓，**未上真机**）；盖子的位置由渲染器报（§9.10.8，phone-paint 的 Rust 单元测试 ✓，**未上真机**）。
5. 心跳间隔：在移动网络上学到 15 分钟以上才稳；运营商的 NAT 短到 8 分钟以下时 7 天达不到，设置 › 电池要看得出原因。
6. 基带：熄屏时关掉或者设门限的通告（信号强度、小区信息、网络时间），只留来电、短信、数据，ModemManager 怎么做到**未验证**。待机只驻留 LTE（SG560D-CE 驻留 5G NR 空闲多 1.9–2.4 mA，表 60）：2026-12-19 起板子的 `[modem_modes]`（§2）只许 LTE 和 WCDMA、LTE 先找，telephonyd 在基带每次启用后用 ModemManager 的 `Modem.SetCurrentModes` 设上，有电话时等电话结束；不跟着熄屏、亮屏来回换，亮屏时也不上 5G NR（机主 2026-12-19：出厂只开 LTE 和 WCDMA，设置里没有 5G）。没有 LTE 的地方基带驻留 WCDMA，那里的待机电流**未查**。telephonyd 的单元测试和 `make mm-selftest`（假的 ModemManager）✓，**未上真机**（[46](46-qcm6490-checklist.md) §6.3）。
7. Wi-Fi：没连上时关掉（不在后台扫描）；连上时开省电，主机只被发给它的单播叫醒（ARP、NS 卸载，WoWLAN；ath11k 在 WCN6750 上行不行**未验证**）。
8. 指纹模组和 usb_2 只在系统的生物识别提示开着时上电（§9.10.5）；前光只在按键时亮约 3 秒（§9.10.3）。
9. 退路：要是每分钟叫醒一次 SoC 量出来比估的贵得多，加一颗 µA 级的小 MCU 自己走时间、画外屏，SoC 只在有事时给它发内容（板子要改）。

#### 9.10.11 渲染器怎么驱动两块屏（2026-12-15 phone-paint 实现了，**未上真机**；其余见 §9.10.14）

- 手机上是两个 DRM 设备：msm（内屏）和 `sharp_memory_display`（外屏），谁是 card0 不一定。phone-paint 以前的 `Display::open()` 依次试 card0 到 card7，用第一个接着屏的连接器，可能打开外屏；2026-12-15 起它先按驱动名（`DRM_IOCTL_VERSION`）是 `sku.json` 的 `outer.drm_driver`、首选模式是外屏的尺寸找外屏的卡（`paint/src/outer.rs`），内屏的 `Display::open()` 跳过这张，照旧用其余卡里第一个接着屏的。
- 外屏：dumb buffer，XRGB8888（驱动按阈值转成 1 位），没有 vblank；脏区域用 `DIRTYFB` 交（phone-paint 这样做；驱动不实现它时是 `ENOSYS`，算成功）。6.18 的驱动不管脏区域多大都发整块面板，脏区域不从第一行开始时还会写到别的行上，所以渲染器交整块面板的脏区域（§9.10.14；以前的设计说驱动只发改了的行）。按 1 位画：不抗锯齿，只有纯黑纯白；字用 12 px 的点阵字体 Fusion Pixel（OFL 1.1，许可和覆盖查过，§9.10.14）。
- 协议：2026-12-14 做了，[23](23-renderer-protocol.md) §3 的 `outer` 消息：Shell 说外屏显示什么，渲染器排版，面板上有了再回答（§9.10.14）；应用只经通知和「一瞥」的数据给内容。合盖时内屏关掉（关 CRTC，和熄屏一样）；外屏的 CRTC 从来不关（关的时候驱动会清屏）：phone-paint 启动时打开一次。
- 外屏的 DRM 设备会有 fbdev 模拟，fbcon 可能画到上面。镜像怎么避开、还差什么见 §9.10.14（**未验证**）。
- QEMU：有虚拟外屏的 SKU，`gen` 在 `QB_GRAPHICS` 里多加一个外屏大小的 `virtio-gpu-pci`（单元测试 ✓；2026-12-15 构建了 `qemu-flip` 的镜像，翻盖的用例在它上面跑过），像手机一样是第二个 DRM 设备；它不带 EDID（`edid=off`）：QEMU 给不到 200 行的模式生成的 EDID 里垂直同步是 0 行，Linux 丢掉这个模式，连接器就首选 5120 × 2160，没有 EDID 时 virtio-gpu 的驱动首选 QEMU 报的尺寸；两个都是 `virtio_gpu`，渲染器把首选模式是外屏大小的那个当外屏，不按顺序拿第二个（为什么是第二个设备、不是第二个输出口或者模拟的记忆屏，见 §9.10.14）。合盖用客户机里的 uinput 设备模拟（像通知灯用 uleds；自测的 `lid` 步骤做出它、合上打开它，§9.10.14），因为 QMP 发不了 `EV_SW`。这样的 SKU 是 `qemu-flip`（2026-12-15，§9.10.14）。

#### 9.10.12 物料（价格都是**估计**，美元，10 台的小批量）

| 部件 | 型号 | 单价 | 说明 |
|------|------|-----:|------|
| 模组 | Quectel SG560D-CE（4 GB + 64 GB） | 260 | 同 §9.6 |
| 内屏 | Densitron DMT028VGHMCMI-1A | 25 | |
| 外屏 | Sharp LS013B7DH05，带前光（Azumo 11655-03） | 18 | 不带前光 10；带前光的价钱**未验证** |
| 背光驱动 | PWM 调光的升压 LED 驱动 | 1 | |
| 键盘 | TCA8418 加锅仔片、薄膜、键帽 | 15 | 比直板少了全键盘的键帽 |
| 指纹 | FPC1025 一类的面积传感器做 12 mm 的键帽，加片上比对的 USB MCU | 15 | 买不买得到**未验证** |
| 摄像头 | IMX258 自动对焦模组 | 15 | |
| 传感器 | VCNL4040、BMA400 | 3 | |
| 振动 | DRV2605L 加线性马达 | 4 | |
| 声音 | 功放、扬声器、听筒、麦克风、3.5 mm 插孔 | 8 | |
| 霍尔开关 | DRV5032 加磁铁 | 1 | |
| 铰链 | 带凸轮和弹簧的铰链 | 6 | |
| 排线 | 过铰链的柔性排线 | 5 | |
| 电源 | 约 1800 mAh 电池、USB-C 座、保护板 | 12 | |
| 射频 | 天线、nano-SIM 座 | 12 | |
| 电路板 | 下半部的底板加上半部的小板 | 70 | |
| 外壳 | 上下两半，3D 打印或 CNC | 50 | |
| NFC（选装） | SN220 加天线、匹配网络 | 10 | 同 §9.6；不装就是 0，SWP 的线、天线的焊盘照样留（§9.14.4） |
| 合计 | | 约 530 | 每台，装 NFC（不装约 520）；不算开模、认证和人工 |

#### 9.10.13 做一台要做的

1. §9.7 的每一步（模组的资料和固件、引导主线内核、底板、设备树、声卡、Yocto 机型、认证）。
2. 铰链和排线：先买现成的翻盖铰链试开合寿命，排线按 §9.10.4 的线数和阻抗画。
3. 底板的设备树：外屏和合盖由叠加层生成（§3），自己的树里也可以直接写；另加 usb_2 和它的 PHY、指纹的负载开关（`regulator-fixed`）和 `regulator-output`。
4. BSP 层的内核配置要有 `CONFIG_TINYDRM_SHARP_MEMORY`、`CONFIG_SPI_QCOM_GENI`（连同 `CONFIG_QCOM_GENI_SE`）、`CONFIG_PWM` 和 `CONFIG_LEDS_QCOM_LPG`（VCOM）、`CONFIG_KEYBOARD_GPIO`、`CONFIG_REGULATOR_USERSPACE_CONSUMER`、`CONFIG_USB_DWC3_QCOM`，编进内核或者编成模块都行。2026-12-14 起 `sku.py check` 要 BSP 层的机型有外屏和盖子要的选项（`check_outer_kconfig`）：屏文件里的驱动、盖子的 gpio-keys，还有板子 `[wiring]` 里说的 SPI 控制器和 PWM 的驱动，照板子设备树里的 compatible 认（`tools/sku.py` 的 `SPI_CONTROLLERS`、`PWM_CONTROLLERS`；别的 SoC 的加在那里）；`make sku-check` 拿 kario-bsp 钉住的层来查，pin-21a0a4f（2026-12-16 钉上）起有 `kario-qcm6490` 机型：翻盖过了，缺这些选项的内核过不去。最后两个选项不查。选项从机型内核的配置片段读（§2：BSP 层的 bbappend 加的片段，上面盖 `PHONE_KERNEL_KCONFIG`），arm64 的 defconfig 不读：协调者的 kario-bsp 的 `phone-qcm6490.cfg` 写了 `CONFIG_TINYDRM_SHARP_MEMORY=m`、`CONFIG_SPI_QCOM_GENI=m`，`CONFIG_QCOM_GENI_SE` 和 `CONFIG_PWM` 只在 defconfig 里，所以要在片段或 `PHONE_KERNEL_KCONFIG` 里写上才过（2026-12-14）；pin-21a0a4f 的 `phone-qcm6490.cfg` 都写了（`CONFIG_QCOM_GENI_SE=y`、`CONFIG_PWM=y`、`CONFIG_LEDS_QCOM_LPG=y`，2026-12-16）。
5. 找指纹传感器：12 mm 的键帽放得下、感应面 8 × 8 mm 左右、libfprint 认的片上比对 USB 模组（FPC1025 或者汇顶的前置电容式，加 MCU）；找不到就先不装，`fingerprint`、`fingerprint_mm`、`fingerprint_cap_mm` 从键盘文件里去掉。
6. 量待机（§9.10.10）：USB 断开、合着盖，在电池端接电源分析仪；看 `qcom_stats` 的 `aosd`、`cxsd` 计数涨不涨；挂起时用示波器看外屏的 EXTCOMIN 还有没有 64 Hz；照量出来的数改 §9.10.10 的表。
7. Kario 这边各是一件单独的事：前光、keystored 的片上比对后端（§9.10.5）、摄像头扫码（§9.10.6）。镜像里外屏的点阵字体 2026-12-15 做了（§9.10.14）。Shell 里做了的：合盖开盖连同「合盖挂断」「开盖接听」（§9.10.8）、外屏显示什么（§9.10.14）、外屏的短唤醒和合盖时的例行唤醒（§9.10.10）。phone-paint 里做了的（2026-12-15）：两块屏（§9.10.11、§9.10.14：按驱动找外屏，按 1 位画，回答；无头的 1 位快照）。QEMU 里做了的（2026-12-15）：翻盖的 SKU `qemu-flip`，第二个 virtio-gpu 设备和 uinput 的盖子，四个翻盖用例在它上面跑、两块屏都有快照（§9.10.14）。
8. NFC（§9.14.4）：画结构时先看下半部的背面放不放得下线圈（非金属、离铰链和电池的边够远、排线不过铰链）；放得下就装 SN220、板子文件写 `nfc`，放不下也把 SWP、天线的焊盘、电源留在底板上。

#### 9.10.14 两块屏：谁画、什么时候变、睡着时（2026-12-14 设计；Shell 这边实现了，单元测试和开发机的自测 ✓，**未上真机**；phone-paint 那边 2026-12-15 实现了，Rust 单元测试和开发机上 ✓，**未上真机**；QEMU 的 `qemu-flip` 2026-12-15 实现了，四个翻盖用例在它的镜像里通过）

这一节把 §9.10.8 的「没做的」、§9.10.9 和 §9.10.11 留下的事定下来，对着第一部翻盖的两块屏：内屏是 DRM_MSM 上的 DSI TFT，ST7701 一类的面板；外屏是 SPI 上的夏普 LS013B7DH05 记忆屏，用主线的 tinydrm `sharp-memory` 驱动，VCOM 来自 LPG 的一路 PWM；盖子是 gpio-keys 报的 `SW_LID`。内核以上没有哪样跟 SoC 有关：Shell 只从 `sku.json` 的 `outer`（尺寸、种类、颜色、DRM 驱动名）知道外屏、从 `lid` 知道盖子，渲染器按 DRM 驱动名找外屏。换成别的 SoC 的模组（4G 的；SG560D 只有一路 SPI），变的是板子的设备树、SPI 控制器和 PWM 的内核选项（`sku.py check` 照设备树里的 compatible 查，§9.10.13 第 4 条）和引脚，Shell 和协议都不变。

**显示栈。**

- 两个 DRM 设备归一个进程：渲染器（手机上是 phone-paint）。它本来就是内屏的 DRM master，打开设备以后就降权（[23](23-renderer-protocol.md) §5）；在同一个地方多开一张卡，降权以后它能做的事一点也不多。外屏单独一个进程的话，要有自己的沙箱、自己从 Shell 来的通道，还得知道盖子、面板的电源和挂起，这些渲染器都已经知道。两个设备互不相干（`sharp_memory_display` 是单独的一张卡），渲染器两个都是 master。
- 两块屏上 Shell 都不画像素：和内屏一样，它说显示什么，这里是 `outer` 消息（[23](23-renderer-protocol.md) §3：模式、时间和日期、状态、标题、名字和补充、几行字），渲染器用自己的字体排版，黑白屏上画成 1 位，面板上有了就回答。应用画不到外屏上：应用只经过自己的通知（只数个数）和来电、闹钟（系统的界面）到外屏。
- phone-gui 只是开发机上的另一个渲染器：它不声明 `outer`，Shell 就不发外屏的东西。
- 找卡：驱动（`DRM_IOCTL_VERSION`）是 `outer.drm_driver` 的那张；内屏是另一张接着屏的卡。phone-paint 2026-12-15 起这样找（`paint/src/outer.rs`）：驱动名对、第一个连着的连接器的首选模式是外屏的尺寸，两条都要；内屏的 `Display::open()` 跳过这张，照旧用第一张接着屏的（以前它可能拿到外屏，§9.10.11）。QEMU 里两张都是 `virtio_gpu`，按首选模式的尺寸分（见下）。找不到外屏的卡时 phone-paint 照样声明 `outer`，每帧回答 `err`，说找过哪些卡。
- 合着盖子时内屏像熄屏一样关掉（`power` 关：phone-paint 关掉它的 CRTC，面板驱动给面板和背光断电；§9.10.8，做了）。外屏的 CRTC 从来不关：6.18 的驱动在打开、关掉 CRTC 时都给面板发 CLEAR，所以渲染器启动时打开一次，以后只提交画面（phone-paint：一块 XRGB8888 的 dumb buffer，启动时填白、设一次 CRTC）。设计原以为重新启动的渲染器看到它开着、画面还在；照内核的代码，渲染器一退出，内核拿掉它的 framebuffer，外屏的 CRTC 跟着关（清屏），下一个渲染器再打开（又清一次），画上 Shell 重发的整帧（`outerRenderer`）。要跨重启留住画面，正常退出前可以用 6.8 起的 `DRM_IOCTL_MODE_CLOSEFB` 交还 framebuffer 而不关 CRTC（**未实现**；崩溃时也帮不上）。
- 上游 6.18 的驱动给它的卡设 fbdev 模拟（`drm_client_setup`）：渲染器的最后一个描述符关掉时（退出或崩溃）DRM 把 fbdev 的画面提交到屏上，直到下一个渲染器画上；fbcon 可能拿它当控制台；打开 `/dev/fbN` 的程序也能往上画。kario-bsp 2026-12-15 给翻盖定下来：外屏不建 fbdev。内核补丁 0010（`drm/tiny: sharp-memory: Add a parameter to leave out fbdev emulation`）给 `sharp_memory` 加了参数 `fbdev_emulation`，默认开，和上游一样；机器文件只给翻盖的 SKU（`PHONE_OUTER_SKUS`，现在是 `ref-flip-qcm6490-4g`）在 A/B 启动镜像的命令行上加 `sharp_memory.fbdev_emulation=0`，modprobe 加载模块时交给它，驱动就不调 `drm_client_setup`。两部直板的命令行照旧（它们的树里没有夏普屏，驱动不会绑定），6T 不动。于是外屏没有帧缓冲设备：fbcon、drm_log 和 `/dev/fb*` 只有内屏的，不管哪张卡先登记；渲染器退出或崩溃时 DRM 不往外屏提交自己的画面，外屏照上一条那样关掉 CRTC、清屏（CLEAR），等下一个渲染器画上。镜像别的照旧：内核配置开了 `CONFIG_FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER`（`yocto/meta-phone/recipes-kernel/linux/files/phone-console.cfg`），fbcon 等到有字写到虚拟终端才接管帧缓冲；产品的命令行没有 `console=tty0`（只有 `PHONE_BOOT_LOG = "1"` 的调试镜像有），`phone-display.service` 和 tty1 的 getty 互斥，所以正常开机 fbcon 不碰哪块屏；调试镜像让它接管时，它只拿得到内屏的帧缓冲；救援模式（[43](43-phone-partitions.md) §8.4）在 initramfs 里，2026-12-23 起自己加载外屏的模块（`CONFIG_TINYDRM_SHARP_MEMORY=m`，§9.11），这时 fbcon 早已在内屏的帧缓冲上；照 BusyBox 的 modprobe 的源码，它也把命令行的 `sharp_memory.fbdev_emulation=0` 交给模块（**未验证**），外屏的卡由 `phone-rescue outer` 一直开着、当主控。没用 `fbcon=map:`：它按编号指帧缓冲，编号照登记先后；内屏的 msm 连同面板一路编进内核，通常先于从根文件系统加载的外屏模块登记，但只是时机使然（msm 的某个依赖晚到、内屏没起来，外屏就成了 fb0），而且它管不到崩溃时放回的画面和别的帧缓冲用户；也没用 `video=<连接器>:d`，它让连接器对用户态也报断开，phone-paint 就找不到外屏；全局的 `drm_kms_helper.fbdev_emulation`、`drm_client_lib.active` 会连内屏的一起关掉，救援模式的控制台要用内屏的。（kario-bsp 的 `tests/qcm6490-outer-fbdev-test.py`；内核编译过，**未上真机**。）

**Shell 的状态机**（`shell/lid.go`、`shell/outer.go`、`shell/sleep.go`）。盖子要么开着、要么合着：没有「正在开」「正在合」的状态，霍尔开关每变一次报一次（gpio-keys 消抖 15 ms），Shell 照变化做事。内屏亮或灭；外屏是五种模式之一（`off`、`idle`、`ring`、`call`、`alarm`），每次有变化时照盖子和前面的界面算出来；手机醒着或挂起。

| 发生了什么 | 内屏 | 外屏 | 另外 |
|------|------|------|------|
| 合上盖子 | 马上熄灭，像熄屏一样锁上 | `idle`（前面有来电、通话、闹钟时是 `ring`、`call`、`alarm`），整块重画 | 响着的来电静音；听筒上的通话在「合盖挂断」开着时挂断；键盘的键丢掉（电源键、音量键不丢） |
| 打开盖子 | 点亮；没有 PIN 码时解开键盘锁，有就弹出 PIN 码 | `off`，空白，整块重画 | 合着时响起的来电在「开盖接听」开着时接通，合盖时被静音的除外 |
| 合着时来电 | 不亮 | `ring`：「来电」、来电人、号码、「打开翻盖接听」、「按电源键静音」 | 按电源键静音：这时写「铃声已静音」和「打开翻盖接听」，开盖照样接听；合盖时被静音的来电只写「铃声已静音」，开盖不接 |
| 对方不打了 | 不亮 | `idle`，「未接来电：1」 | |
| 合着时通话不断（免提、耳机、蓝牙，或者关了「合盖挂断」） | 不亮 | `call`：通话的状态和时长、是谁 | 通话照旧 |
| 合着时闹钟响 | 不亮 | `alarm`：「闹钟响了」、时间、标签、「按电源键稍后提醒」 | 按电源键稍后提醒 |
| 合着时来紧急警报（2026-12-19） | 不亮 | `alarm`：警报的级别（「国家级警报」等）、内容 | 开盖后在内屏上按 OK 或返回关掉 |
| 合着时来通知 | 不亮 | `idle`，只数个数：未接来电、短信、别的 | 从不写内容 |
| 合着时插上、拔掉充电器 | 不亮 | `idle`：电量带 ⚡，「正在充电」「正在快速充电」或「已充满」 | |
| 合着时按电源键 | 不亮 | 整块重画 | 来电静音，闹钟稍后提醒；点亮前光（**未实现**） |
| 开着盖子熄屏 | 熄灭 | `off` | 和直板机一样 |
| 挂起以前 | — | 更新到最新；挂起等它的回答，最多 0.5 s | |
| 合着、睡着时到了下一分钟 | — | 新的时间，一帧 | RTC 在这一分钟的第一秒叫醒手机，画完马上再挂起 |
| 上次整块重画过了一小时 | — | 整块重画 | |
| 渲染器重新启动 | 照旧 | 整块重画 | |

**外屏显示什么。** 总有状态行：左边是信号格和运营商，或者「无服务」，飞行模式时是 `✈`；右边是电量百分比，充电时带 ⚡。下面看模式：

- `idle`：大字的时间和日期（「12月14日 星期一」），下面最多五行短字，要紧的在前：「未接来电：2」「短信：1」「通知：1」（未接来电数的是电话的未接来电和系统给应用没接的来电留的通知「未接来电：<来电人>（<应用>）」，[22](22-developer-api.md) §3，按通知的 ID 认、不看文字；2026-12-15 起，以前应用的算在「通知」里；单元测试 `TestOuterCountsAppsMissedCalls`，旧代码失败；**未上真机**）、充电、下一个闹钟（「闹钟 07:00 Wake up」）、在放什么（「正在播放 Sunny Day」）。只数个数，从不写谁发的、写了什么：外屏谁都看得见，所以锁屏的隐私设置（§9.10.9）不管它（要不要显示发信人的名字，由业主定）。
- `ring`：「来电」，或者应用的视频通话邀请；谁打来的（联系人的名字，没有就是号码，再没有就是「未知号码」）；知道名字时下面是号码（视频通话是应用）；再下面几行：为什么没响铃、打开翻盖就接（只在设置开着、合盖时没被静音时）、按电源键静音。
- `call`：通话的状态和时长，和状态栏的写法一样（「● 通话 03:12」），是谁，号码。
- `alarm`：「闹钟响了」、时间、标签、按电源键稍后提醒；紧急警报也用它（2026-12-19 起，以前合着盖子时外屏不显示警报）：警报的级别、内容，没有第一行，给内容多留一行。
- `off`，盖子开着：空白。开着时外屏背对着拿手机的人；§9.10.9 的「只显示时间」要每分钟醒一次、写一次 SPI，画给没人看的地方（2026-12-14 改的；由业主定）。
- 还不显示的：天气（没有「一瞥」的来源，**未实现**）、计时器、前光。LCD、OLED 的外屏不亮就什么都看不见，不驱动（`shell/outer.go` 的 `holdsPicture`）。

无头的外屏（测试和自测用的）是 Shell 的文字界面，8 × 16 像素一格：LS013B7DH05 的 144 × 168 是 18 列 10 行（`RenderOuter`；一个汉字占两列，一行九个）。`TestOuterPictures`（`shell/outer_test.go`）拿每个状态的画面对 `shell/testdata/outer/<状态>.txt`（待机、通知、放音乐、来电、来电静音、未知号码、视频通话、通话、闹钟、紧急警报、飞行模式、盖子开着），`TestOuterWrapsAsOnThePhone` 对占不止一行或者要截断的字的画面（长的中文名字、长的拉丁字母名字、以号码结尾的名字、拨出的长号码、一屏放不下的警报、时钟闹钟的长标签、应用的通话里的长名字），自测的 `outer`、`outer-gone`、`outer-mode` 步骤读它。像素渲染器自己排版，照这些规矩：状态行 16 px 高；时间的数字约 40 px 高（144 px 宽排五个）；汉字用 12 px 的点阵字体（一行十二个），配一套同样的拉丁字母；`ring`、`call`、`alarm` 时标题、名字和补充居中。

phone-paint 这样画（`paint/src/outer.rs`，2026-12-15）。状态行 16 px：左边四个信号格（2 px 宽、3 px 一格，3、5、7、9 px 高，没亮的抖成灰）和运营商，飞行模式时只有 `✈`；右边电量的百分比，充电时左边一个 5 × 8 px 的闪电（phone-paint 自己的点阵，不是字）；最下一行是灰的点线。`idle`：时间按点阵字体的整数倍放大，取放得下的最大倍数，最多 4 倍（Fusion Pixel 的数字 9 px 高，4 倍 36 px），居中；下面居中的日期；再下面靠左的几行，放得下几行画几行。`ring`、`call`、`alarm`：标题、名字（放得下时 2 倍大）、补充和几行，都居中，空的跳过。`off` 全白。一行的高是字体的（Fusion Pixel 12 px：上 13、下 3），行间再空 2 px；放不下的一行在末尾截成「…」，只有这几样不是（2026-12-19，[23](23-renderer-protocol.md) §2，Rust 单元测试，**未上真机**）：来电人（通讯录的名字或者号码）最多两行，号码不折开；闹钟的标签（时钟的闹钟）和警报的内容用标题和下面几行之间的所有行；可能是应用的字（应用的通话里来电人的名字、应用的名字、别的应用的闹钟的标签）只占一行，从中间截断、留住结尾，折下来的一行会站在系统自己的下一行的位置上。文字界面的无头外屏在它的格子里照同样的规矩排（2026-12-22，`shell/outer.go` 的 `drawOuter`；`TestOuterWrapsAsOnThePhone`，在以前的代码上失败，以前每样一行、末尾截断）：来电人最多两行，号码不折开，更长的名字留住第一行和结尾；闹钟的标签和警报的内容用它上面那行（闹钟的时间、警报的级别）和几行上面的空行之间的所有行，还放不下时最后一行以「…」结尾；可能是应用的字只占一行，从中间截断、留住结尾；标题和几行各占一行，放不下的以「…」结尾；空的标题或补充不占行。折行和截断用文字界面自己的 `canvas.Wrap` 和 `canvas.WrapQuote`，phone-paint 的 `wrap_by` 和 `wrap_quote_by` 跟它们规矩一样，所以自测看到的就是手机上的样子，只差在格子上：18 列一行只放 9 个汉字，不是 11 个左右，所以 60 个字的警报在这里占 7 行（手机上 6 行），手机上一行放得下的名字在这里可能占两行。

**画成 1 位。**

- 驱动只收 XRGB8888，每个像素按阈值变成黑或白（`drm_fb_xrgb8888_to_mono`：灰度 128 及以上是白），不抖动；所以渲染器自己画成纯黑白。字用点阵字体，不抗锯齿（抗锯齿的边按阈值一切就毛了，笔画粗细不匀），白底黑字（反射式的屏白色最亮，反白的字在日光下更难认）。要是有图（图标、联系人的照片），渲染器提交以前自己抖动，用有序抖动（4 × 4 的 Bayer 矩阵，每帧一样，不变的图不会闪），不用误差扩散（phone-paint 灰度小于矩阵的阈值就是黑；现在要抖的只有没亮的信号格和点线）。字体：Fusion Pixel 12 px 比例宽度版（proportional）的 BDF，2026-12-15 查的是发布 2026.11.10（`fusion-pixel-font-12px-proportional-bdf-v2026.11.10.zip`，sha256 `a578bd89ef70f7b17dd8208046de12e70925a4fbda7142242c03de6d8334a275`）。许可：SIL OFL 1.1，「Copyright (c) 2022, TakWolf」，没有保留字体名；12 px 的字形来自 Ark Pixel、Cubic 11（都是 OFL 1.1）和 Galmuri（韩文，OFL 1.1），压缩包里有各自的许可。OFL 允许随软件分发、不许单卖字体，要和字体一起带上版权声明和许可全文。覆盖：Shell 外屏的字串（英文、简体、繁体、西班牙文的目录）里每个字都有，`✈` 也有；繁体用台湾的写法（`zh_tw`），香港的（`zh_hk`）另有一份。`the_bitmap_font_has_the_shells_outer_strings` 在设了 `PHONE_PAINT_OUTER_FONTS` 时查这件事（2026-12-15 在开发机上查过，✓）。phone-paint 按界面语言读 `/usr/share/fonts/fusion-pixel/` 里的 `fusion-pixel-12px-proportional-zh_hans.bdf`、`-zh_tw.bdf` 或 `-zh_hk.bdf`（香港的没有就用台湾的，再退到 `zh_hant`、`zh_hans`、等宽版；台湾的退到 `zh_hant`、`zh_hans`）。没装时 phone-paint 把字用内屏的矢量字体在同样大小画，按半覆盖切成黑白（笔画会毛），再没有的字画一个方框。界面语言是每一帧 `outer` 自己说的（`lang`，[23](23-renderer-protocol.md) §9，2026-12-22）：以前按 phone-paint 最后画过的内屏帧的语言，画第一帧以前是简体。Shell 给新启动的渲染器先发外屏的帧，所以繁体中文的翻盖手机在 phone-paint 启动（开机、重启）后，外屏的第一帧的汉字总是简体字形；合着盖子时内屏黑着、一帧也不画，外屏就一直是简体字形，直到打开盖子。测试 `TestOuterOnPhonePaint`（每种目录语言和香港各跑一遍：同一帧整块重画、重启后的渲染器画的都和原来一样）、`TestOuterFramesNameTheLanguage`，phone-paint 的 `the_outer_display_is_drawn_in_its_frames_language`、`a_frame_is_drawn_in_its_languages_han_forms`，老代码都不过；**未上真机**。
- 镜像里的字体（2026-12-15）：配方 `fusion-pixel-font` 按钉住的地址和 sha256 取上面的压缩包，只装 `zh_hans` 和 `zh_tw`（10.8 MB；香港的写法用台湾的；三种都带约 16 MB，由业主定），旁边按 OFL 的要求装 `OFL.txt` 和 `LICENSES/`；`LICENSE = "OFL-1.1"`。`sku.json` 有 `outer` 的 SKU，`tools/sku.py` 把它加进这个 SKU 的 kas 覆盖层（今天是 `qemu-flip`、`ref-flip-qcm6490-4g`）；别的镜像不变。phone-paint 只在有 `device.outer` 时、回答 `ready` 以前读一个 BDF：构建机上约 30 ms，峰值内存多 6.6 MB；手机上**未量**。单独用 bitbake 构建过这个配方；2026-12-17 起构建出的 `ref-flip-qcm6490-4g` 镜像都带着它（镜像的包清单），**未上真机**。
- 局部更新：面板按行收，每行带自己的地址，所以一分钟的更新只要时间那几行（约 40 行、每行 20 字节，1 MHz 下约 6.5 ms）。6.18 的驱动把脏区扩到整行，但总是发它整个缓冲（1 + 168 × 20 = 3361 字节，1 MHz 下约 27 ms），而且从缓冲的第一行写起，地址是 1、2、…：不从顶上开始的脏区落到面板的顶上，缓冲里其余的行照原样再发一遍。所以渲染器每次提交整块面板的脏区（对的，27 ms）。改驱动（只发 y1 到 y2 行，各带自己的地址）是个小的上游补丁，一分钟的更新能降到几 ms（**未实现**；下面的预算按 27 ms 算）。
- VCOM：面板的公共电极要按 57–66 Hz 翻转（EXTCOMIN），否则积起直流偏压，伤液晶。驱动有三种做法（`sharp,vcom-mode`）：`software`，内核线程每秒发一条消息翻转 VCOM 位，要 CPU，挂起就停；`external`，板子给的时钟；`pwm`，探测时它把 PWM 开起来（占空比十分之一），卸掉时才停。翻盖用 `pwm`，PM8350C 的 LPG 出 64.1 Hz：LPG 用 PMIC 的 32 kHz 睡眠时钟，两个驱动都没有挂起的钩子，所以 SoC 睡着时照样翻转（SoC 睡得最深时 LPG 是不是真的照走**未验证**；§9.10.13 第 6 条用示波器查）。

**待机。**

- 睡着时没有东西刷新面板：记忆屏的像素自己留着画面，约 25 µW（规格书，VCOM 60 Hz），LPG 让 VCOM 照走。留住画面不用叫醒手机，改画面才要。
- 什么都没发生时，变的只有时间。几种做法和代价（一次短唤醒 50–100 mJ，§9.10.10；**估计**）：

| 做法 | 每天醒几次 | 每天（mAh） | 平均（mA） | 代价 |
|------|-----:|-----:|-----:|------|
| RTC 每分钟叫醒手机（选这个，实现了） | 1440 | 5–10 | 0.22–0.43 | 7 天预算的 2–4%；时间总是对的 |
| 每 5 分钟一次，时间往下取整 | 288 | 1–2 | 0.04–0.09 | 时间最多慢 4 分钟：不准的钟不如没有 |
| 睡着时不显示时间（只有日期，按键才有时间） | 0 | 0 | 0 | 外屏头一个用处，看一眼就知道时间，没了 |
| µA 级的小 MCU 画时间（§9.10.10 第 9 条） | 0 | 不到 0.1 | 不到 0.005 | 要改板子，还要它自己的固件 |

- 就按分钟：7 天预算的余量约 2.3 mA（§9.10.10），每分钟的唤醒最多占五分之一。量出来一次分钟唤醒超过约 300 mJ（每天约 30 mAh）的话，小 MCU 才值得改板子。
- 分钟唤醒只在盖子合着时有（2026-12-14 改的：以前只要外屏留得住画面就有），因为盖子开着时外屏是空白的。合上盖子会叫醒手机（盖子的 gpio-keys 是唤醒源，覆盖层里有 `wakeup-source`，GPIO 90 在 PDC 的表里），那时画上时间。
- 每次挂起以前，Shell 把外屏更新到最新，在事件循环外等渲染器回答最后一帧，最多 0.5 s（记忆屏约 30 ms；从不回答的渲染器每次多花 0.5 s，日志会说），再把 RTC 定到下一分钟，或者更早的唤醒。没有别的事的分钟唤醒马上再挂起，不等那 10 秒（[28](28-battery.md) §3）。
- 合着盖子时叫醒手机的：RTC（分钟、跟着推送心跳的维护唤醒、闹钟），基带（来电、短信），打开盖子，电源键（外屏整块重画）和音量键，充电器。键盘矩阵也叫得醒（它的中断 GPIO 77 是唤醒源），虽然合着时 Shell 丢掉它的键：盖子要是压着键，每次合上手机就多醒一次；合着时关掉键盘的唤醒（它的 `power/wakeup`）要在第一块板子上量（**未实现**）。
- 对着 [28](28-battery.md) 的电源管理和 7 天的预算：睡眠策略是 28 §3 的，改了两处，都在 Shell 里：分钟唤醒，现在只在盖子合着时；挂起以前等外屏的最后一帧。§9.10.10 里外屏的两行不变（画面和 VCOM 0.06 mA；分钟唤醒 0.22–0.43 mA，整块面板的 27 ms 在一次唤醒的 0.2–0.3 s 里头），合计还是 §9.10.10 的约 6.9 mA，留 10% 约 9.7 天。

**QEMU。** 外屏是第二个 `virtio-gpu-pci` 设备，尺寸是外屏的（144 × 168），虚拟的 SKU 带外屏时 `gen` 把它加进 `QB_GRAPHICS`（§9.10.11），不用同一个 virtio-gpu 的第二个输出，也不模拟记忆屏：

- 第二个设备就是手机上的样子：两个 DRM 设备、两个 master、两个连接器。渲染器跑的是手机上的代码，驱动名一样时按首选模式的尺寸分开两个，自测能给两块屏都截图。
- 第二个输出（virtio-gpu 的 `max_outputs=2`）是一个 DRM 设备带两个连接器和 CRTC：渲染器里多一条只有 QEMU 走的路。
- 模拟记忆屏要给 QEMU 写面板的模型、给 `virt` 机器加一个 SPI 控制器，还有它们在客户机里的驱动：几个星期的活，测的是模拟的 `sharp-memory`，不是驱动本身。驱动对画面做的事（阈值、整个缓冲、打开时的 CLEAR）就是上面渲染器的规矩，由它的单元测试对着 1 位的输出查。
- 盖子：客户机里一个报 `SW_LID` 的 uinput 设备，名字照 `sku.json` 的 `lid`（QMP 发不了 `EV_SW`）。

这样的 SKU 是 `qemu-flip`（2026-12-15）：默认镜像的 `qemu-t9`，加上外屏 `qemu-144x168`（虚拟屏，种类、颜色、毫米数照 LS013B7DH05，Shell 像驱动翻盖的外屏一样驱动它）和板子 `qemuarm64-flip`（`qemuarm64` 加上 `[input] lid = "Lid"`，别的都一样；`tools/sku_test.py` 的 `test_qemu_flip` 查这件事，也查别的 QEMU SKU 既没有外屏也没有盖子）。`make yocto-build SKU=qemu-flip`，然后 `make yocto-selftest SKU=qemu-flip ONLY='^翻盖'`。

- 盖子：自测的 `lid` 步骤在 `PHONE_SELFTEST_LID` 设了时（只有 `yocto/qemu-selftest.sh` 设，每次 QEMU 自测都设；没有盖子的 SKU 上 `require-lid` 照样跳过），第一次用到时用 uinput 做出名字是 `sku.json` 的 `lid`、只报 `SW_LID` 的输入设备（`hal/input` 的 `NewSwitch`），以后每步合上、打开它，等内核（`EVIOCGSW`）报的位置到了才告诉 Shell。它找设备的办法和渲染器找盖子一样（名字和 `SW_LID`，`paint/src/lid.rs`）：自测里的渲染器是无头的，不读输入设备，所以这一步自己读。客户机的 logind 不管盖子（`phone-logind.conf` 的 `HandleLidSwitch=ignore`），合上不会挂起。开发机不设这个变量（桌面的 logind 会让电脑挂起），步骤照旧直接告诉 Shell。QEMU 的内核本来就有 uinput（`CONFIG_INPUT_UINPUT=y`），镜像不用改。
- 快照：四个翻盖用例里加了 `snap`（`flip-lid-shut`、`flip-lid-open`、`flip-outer-idle`、`flip-outer-charging`、`flip-ring`、`flip-missed`、`flip-answered`、`flip-call`）。无头的 phone-paint 每次快照都在 PNG 旁边写外屏的 1 位 `<名字>.outer.pbm`；`sku.json` 里有 `lid` 时 `selftest-boot.sh` 把这些名字加进 `--print-png`，phone-shell 把 PNG 和它旁边的 PBM 都当控制台文件交出来，`qemu-selftest.sh` 收进 `device-pixel/`；别的 QEMU SKU 交的东西不变。合着盖子时内屏熄了，Shell 不再发帧，所以那时的内屏 PNG 是熄屏前的最后一帧（渲染器截的是它手里的帧，不管面板的电源），外屏的 PBM 是外屏那时的画面。快照没有存基线：只留下，不比较。
- 自测查不到的：自测的渲染器是无头的，不开两张 DRM 卡，所以 QEMU 里按驱动名和首选模式认出外屏那张卡这一条，自测不查，下一条的 GUI 启动查了。工厂模式（`make yocto-factory-test SKU=qemu-flip`）的盖子是另做的（2026-12-15）：`factory-test.sh` 见 `sku.json` 里有 `lid`，就在自动检查以前起 `phone-factory-test --stand-in-lid`，它像自测的 `lid` 步骤那样用 uinput 做出这个名字、报 `SW_LID` 的设备，留到检查跑完；`input.lid` 只查设备和开关在不在，不用动它。只在模拟器的 SKU 上做（`factory.SKU.Emulator`），手机上 `input.lid` 照旧找真的盖子。以前 `input.lid` 报 `no input device "Lid"`，自动检查退出码 1；现在通过（[40](40-testing.md) §10.6）。
- GUI 启动（`make yocto-gui SKU=qemu-flip GUI_PARTS=power`，2026-12-15，只跑电源键那部分）：第一次渲染器找不到外屏的卡（`no virtio_gpu card at 144x168 (/dev/dri/card0 virtio_gpu 480x640, /dev/dri/card1 virtio_gpu 5120x2160)`），所以第二个设备加了 `edid=off`（§9.10.11）；重新构建以后渲染器打出 `phone-paint: outer display: qemu-144x168 144x168 on /dev/dri/card1`。GUI 里没有盖子的设备（只有自测做它），盖子算开着、外屏空白，所以外屏上画的东西 GUI 里没看。两次 GUI 启动的驱动脚本都在电源键部分的最后一步失败：连按电源键（每一步都对）以后按 OK，屏幕没变（`PHONE-GUI-POWER: a key after them NOT answered`）。不是第二块 virtio-gpu（`qemu-t9` 没有它，也失败过），`sendkey` 的键也都到了客户机；第一次以后的每个 OK 都在 0.5 秒内打开主菜单（`PHONE_PAINT_INPUTS` 量的 40–80 ms）。只跑电源键部分时这个 OK 是开机以后的第一个，而开机以后的第一个 OK 丢在 phone-paint 里（2026-12-15 在 `qemu-t9` 上查到：在那个键前后记下渲染器的帧、翻页和翻页事件，查完又拿掉了）。它带来的那一帧是主菜单，带着 `push` 转场，推入只有 180 ms；在 QEMU 模拟的 CPU 上第一次画（冷的）要 240 ms 左右，所以到转场第一步时推入已经走完了。推入结束时把这一帧当成什么都没变交了出去：QEMU 的 SKU 走 CPU 路，`kms::Held` 当它就是屏上那张，不翻页（GPU 路照样呈现：结束时把这一帧变了的行再合成一遍）。根本没有要求翻页，所以客户机的 virtio-gpu 和 QEMU 都没有份。主菜单一直不上面板，直到别的东西变了（状态栏的分钟，所以有一次 16.1 秒后才回答；或者熄屏），Shell 那边主菜单却已打开，所以下一个 OK 点了它的第一项，拨号（`foreground: com.phone.dialer`）。后面的 OK 碰到的渲染器已经热了：主菜单几毫秒画完，推入走 9 步。2026-12-15 在 phone-paint 里修好（`paint/src/main.rs` 的 `Renderer::step`，[37](37-motion.md) §5 第 11 条）：一步都没上面板就结束的转场，像走过几步那样把它的帧放上面板（CPU 路上整屏比较，所以会要求翻页）。手机也会碰到：一页冷着画得比转场还长（开机后的第一页、慢的 SoC），也会这样不上面板；手机上是否发生，**未上真机**。修了以后，只跑电源键部分（`GUI_PARTS=power`）在 `qemu-t9` 和 `qemu-flip` 上各三次启动、三次都回答了（`qemu-t9` 0.5、0.5、1.0 秒后，`qemu-flip` 每次 0.5 秒后；渲染器的输入记录里现在有这第一个键，键后 350–450 ms 上面板），`qemu-t9` 的整次 GUI 运行也通过。镜像里 systemd 的 hwdb 给 QEMU 的 USB 键盘开了自动挂起（`ID_AUTOSUSPEND=1`），但不是原因：空闲 20 秒（早已挂起）以后的键照样到。驱动那天改了一处：按 OK 以后每半秒截一次屏，屏幕（状态栏以下，待机的时钟除外）变了就算回答，最多等 20 秒（在 30 秒的熄屏以内，`PHONE_GUI_WAIT` 不放大它），并报出等了多久（`answered after 16.1 s`）；以前只在 4 秒以后看一次，比的是状态栏以下的整块，待机的时钟变了也算回答。驱动在这个 OK 前不多按键：只跑电源键部分时它仍是开机以后的第一个 OK。

跑过（2026-12-15，构建机上 `make yocto-build SKU=qemu-flip`，然后 `make yocto-selftest SKU=qemu-flip ONLY='^翻盖'`）：四个翻盖用例都通过（`PHONE-SELFTEST-RESULT: PASS (4/4 cases)`，watchdog 的检查也通过；`ONLY=` 的运行没有兼容测试，客户机里 phone-shell 因为兼容报告不全退出码是 1，主机在 `ONLY=` 时本来就不看它）。客户机的内核日志里有一行 `input: Lid as /devices/virtual/input/input4`：盖子的设备做了一次。`device-pixel/` 里留下九对快照（`00-boot` 和八个 `flip-*`），内屏是 480 × 640 的 PNG，外屏是 144 × 168 的 PBM：盖子开着时外屏全白（`00-boot`、`flip-lid-open`、`flip-answered`），合着时是时钟（`flip-lid-shut` 和 `flip-outer-idle` 一样）、充电（`flip-outer-charging`）、来电（`flip-ring`）、未接来电（`flip-missed`）、通话（`flip-call`），各不相同。加了 `edid=off` 重新构建以后又跑了一次，同样 4/4，九对快照。2026-12-15 又跑了四次（两次有外屏的字体，两次用 `SELFTEST_ENV=PHONE_PAINT_OUTER_FONTS=/nonexistent` 去掉它），都是 4/4。外屏的点阵字体：镜像装了 `fusion-pixel-font`，`/usr/share/fonts/fusion-pixel/` 里有 `fusion-pixel-12px-proportional-zh_hans.bdf` 和 `…-zh_tw.bdf`（各约 5.4 MB）、`OFL.txt`、`LICENSES/`。`qemu-flip` 的 GUI 启动里 phone-paint 打出 `outer display: qemu-144x168 144x168 on /dev/dri/card1`，没有 `no bitmap font`；同一个镜像用 `PHONE_PAINT_OUTER_FONTS=/nonexistent` 启动，就多一行 `outer display: no bitmap font for Sc (/nonexistent/…: No such file or directory …); its text in the vector fonts`。自测里渲染器的输出只在失败时留下，所以自测这边的证据是外屏的 PBM：有字体和没有字体的两次相比，有字的六张（时钟两张、充电、来电、未接、通话）都不一样，全白的三张一样；来电那张看过，有字体时是点阵字的方块笔画。启动的时间：Shell 启动到它的 `renderer:` 行，有字体 7.29 秒，没有 6.84 秒（各一次，在 TCG 上，噪声不小）；phone-paint 自己不报启动到 ready 的时间。只跑了这四个用例，整个自测没在 `qemu-flip` 上跑过；**未上真机**。

**设置。** 「开盖接听」和「合盖挂断」，在单独的一页，设置 › 「翻盖」，在「声音」后面，只在有盖子的手机上有；默认都开着，和摩托罗拉、诺基亚的翻盖一样（[19](19-core-apps.md) §5.5）。键是 `lid_answer` 和 `lid_hangup`（`settings.get`、`settings.set`），没有盖子的手机上拒绝。合盖挂断只挂断贴着耳朵的通话，和挂断键一样（网络电话按它页面上的「挂断」）：用户自己开了免提的、在有线或 USB 耳机上的、在蓝牙上的都不挂（看 phone-audiod 报的通话的输出）。开盖接听只接通合着盖子时响起的、合盖时没被静音的来电：响着时合上盖子就是「现在不接」。没有听筒的板子（开发机）上通话在扬声器上，但只有用户自己开的免提才算不在耳边。

测试（单元测试在以前的代码上失败：它们用的接口以前没有）：`shell/outer_test.go`（`TestOuterPictures`；`TestOuterSends`：只在变了时发，第一帧、模式变了、电源键、每小时一次整块重画，回答，错误只记一次；`TestOuterOnlyOnFlips`：直板机、只有盖子、LCD 和 OLED 外屏都不发；`TestOuterHandshake` 经过一个渲染器进程；`TestSleepWaitsForTheOuterFrame`），`shell/lidcall_test.go`（按通话的输出合盖挂断、开盖接听、设置、命令面板），`shell/sleep_flip_test.go`（`TestLidShutOneWake`：盖子开着时没有分钟唤醒），`apps/settings/flip_test.go`，`tools/sku_test.py` 的外屏和盖子的内核选项；自测「翻盖外屏」「翻盖来电」「翻盖通话」（[13](13-prototype.md)），开发机上用 `--sku shell/testdata/sku-lid.json`（`sku-outer on` 步骤给它模拟的 LS013B7DH05）或 `--sku shell/testdata/sku-flip.json`。phone-paint（2026-12-15，在以前的代码上失败：以前没有 `outer`）：`paint/src/outer.rs` 的 Rust 单元测试（Bayer 抖动，PBM，BDF，按语言找字体文件，按驱动名和尺寸认外屏的卡，每种模式的版面，截成「…」，没有字形的方框，每帧回答一次，只有变了或 `full` 才提交，提交失败和没有外屏的卡回答 `err`，没有点阵字体时照样有字），`paint/src/main.rs` 的 `the_outer_display_is_answered_and_snapped`（无头时快照另写 `<名字>.outer.pbm`），`shell/outer_test.go` 的 `TestOuterOnPhonePaint`（真的 phone-paint，`make paint` 以后：它声明 `outer`、回答每帧，合盖、电量变、开盖全白、再合盖、重新启动以后的 PBM 快照）。QEMU 的翻盖（2026-12-15，在以前的代码上失败：以前没有这些文件和接口）：`tools/sku_test.py` 的 `test_qemu_flip`；`hal/input/uinput_test.go`（uinput 和 evdev 的请求号对着内核头文件里的值，按名字和 `SW_LID` 找设备，`Set` 写的事件，没有 uinput 时报错；`TestSwitchInTheKernel` 在打得开 `/dev/uinput` 的地方真的做一个开关，用的不是 `SW_LID`，免得桌面挂起；构建机上没有权限，跳过）；`shell/lid_test.go` 的 `TestLidStepMovesTheDevice`（设了 `PHONE_SELFTEST_LID` 时 `lid` 步骤按 `sku.json` 的名字只做一次设备，移动它，照内核报的位置告诉 Shell，设备不动时步骤失败、Shell 的盖子不变）；`programs/shellcmd` 的 `TestSnapshotsAreConsoleFiles`（PNG 后面交外屏的 PBM，没有就不交）；`yocto/qemu-selftest-test.py`（每台机器的启动参数有 `PHONE_SELFTEST_LID=1`，PBM 收进 `device-pixel/`）。镜像里的字体（2026-12-15，都在以前的代码上失败）：`tools/sku_test.py` 的 `test_outer_font`（只有有外屏的 SKU 装它）和 phone-paint 的 `the_images_font_files_are_found_for_every_han_form`（每种语言都在配方装的文件里找得到自己的，香港的是台湾的）。工厂模式里另做的盖子（2026-12-15，在以前的代码上失败：以前没有这个接口）：`factory` 的 `TestEmulator`（只有 QEMU 的 SKU 算模拟器的），`programs/factorytest` 的 `TestStandInLid`、`TestStandInLidRefused`。GUI 驱动的最后一步（2026-12-15）：`yocto/qemu-gui-drive-test.py` 的 `answer`（7 秒后才来的菜单算回答，从不变的屏幕和只有待机的时钟变了的都不算，`PHONE_GUI_WAIT` 不放大 20 秒；以前的驱动把 7 秒的菜单和待机的时钟那两条判反了）。开机后的第一个 OK（2026-12-15）：`paint/src/main.rs` 的 `a_frame_drawn_slower_than_its_transition_still_shows`，在以前的代码上失败（每帧多画 200 ms，比推入还长：推进来的那页是最后交出去的那张）；`…_on_the_gpu` 是 GPU 路上的同一件事（多呈现了一次），在以前的代码上也通过。没做的：存下来的外屏快照基线、前光、合着时键盘的唤醒、天气；都**未上真机**。

### 9.11 引导：三部参考机（2026-12-03 设计；Kario 的 ABL 编出来了，**未上真机**）

整套引导栈在 [43](43-phone-partitions.md) §8.8：三部用同一个模组，引导链（OEM 签的 XBL、TZ，Kario 编的 ABL，链式的 `vbmeta` → `vbmeta_system`，`super` 里的 `system_a/b`）和分区表都一样；这里是每部不一样的。Kario 的 ABL 每次 `make sku` 都编进固件包（§9.12；十个补丁都在的从 2026-12-16 起，2026-12-23 起收包以前先查编进去的 AVB 公钥是这次构建的），表里的都**未上真机**。ABL 的画面和按键经 XBL 里闭源的驱动，标了**未核实**的要问 Quectel（62（内部文档））。

| | 九宫格（`ref-t9-qcm6490-4g`） | 全键盘（`ref-qwerty-qcm6490-4g`） | 翻盖（`ref-flip-qcm6490-4g`） |
|-|------|------|------|
| 板子文件 | `qcm6490-ref` | `qcm6490-ref` | `qcm6490-flip` |
| bootloader 和分区表 | [43](43-phone-partitions.md) §8.8.1、§8.8.3；板子文件的 `[partitions]` 和 `[boot] avb = "bootloader"`（2026-12-04，`sku.py check` ✓；大小是设计，厂商的几行**未核实**）；2026-12-19 起有 16 MiB 的 `metadata`（`reserved`），`userdata` 少 16 MiB | 同左 | 同左，同样的 `[partitions]` |
| 开机时按住的键 | 音量加：fastboot；音量下：救援（Kario 的 ABL 把 recovery 换成 `kario.rescue=1`，initramfs 自己也认音量下加电源键，[43](43-phone-partitions.md) §8.4）。音量下是 PMIC 的 RESIN，ABL 读得到；音量加在 TLMM 的 GPIO 上，XBL 的按键驱动认不认那个脚**未核实**（底板照模组参考设计的脚接）；九宫格的键（TCA8418）ABL 读不到 | 同左；全键盘的键 ABL 也读不到 | 同左；电源键和音量键在下半部的侧面，合着盖也按得到 |
| ABL 的画面：解锁的确认，黄色、橙色、红色的警告 | 内屏 ST7701S（DSI），经 XBL 里的显示驱动：模组的固件要认这块屏（**未核实**），不认就看不到警告，解锁时也看不到确认 | 同一块屏横装：Kario 的 ABL 把菜单排在横的画布上（640×480，每行 80 字、25 行；照源码算每个画面都放得下，字不丢，最长的解锁确认占 22 行，kario-bsp 的 `tests/qcm6490-abl-menus-test.py`），再顺时针转 90° 画到屏上，和 phone-paint 转画面一样，字是正的（kario-bsp 的 abl-kario 0011，只给 `PHONE_ROTATE_SKUS` 里的 SKU；编过，**未上真机**） | 只有内屏；外屏（SPI 上的记忆屏）ABL 画不了。合着盖开机看不到警告：黄色、橙色的等 10 秒照样启动，红色的等 30 秒后关机（公开的 ABL 源码） |
| 救援模式的画面（[43](43-phone-partitions.md) §8.4） | 内屏的 VT，480×640 | 控制台顺时针转 90°，字是正的，8×16 的字 80×30 格：命令行有 `fbcon=rotate:1`（kario-bsp 机型的 `PHONE_ROTATE_SKUS`），内核编进 `CONFIG_FRAMEBUFFER_CONSOLE_ROTATION`（没有它什么都不转，内核契约查着；2026-12-23 起，kario-bsp，**未上真机**）。只转控制台：phone-paint 经 DRM 画，自己转 | 内屏照旧；外屏说手机在救援模式、要打开翻盖，合着开着都显示（2026-12-23，见下；QEMU ✓，**未上真机**） |

**救援模式的外屏**（2026-12-23；QEMU 的 `qemu-flip` ✓，**未上真机**）。有外屏的 SKU，`gen` 写 `/etc/phone/outer.conf`（`phone-sku-outer` 包，只进 phone-initramfs）：外屏的 DRM 驱动名、尺寸和先要加载的模块。模块照 `check_outer_kconfig` 认的内核选项找（§9.10.13 第 4 条：屏文件的 `kconfig`，`SPI_CONTROLLERS`、`PWM_CONTROLLERS` 里的），机型的内核把哪个编成模块（`=m`，从配置片段读，§2）就加载哪个，控制器在前、屏在后（`tools/sku.py` 的 `OUTER_MODULES`、`outer_modules`；`=m` 的选项表里没有模块名时报错）。翻盖是 `spi-geni-qcom`、`sharp-memory`（`CONFIG_QCOM_GENI_SE`、`CONFIG_PWM`、`CONFIG_LEDS_QCOM_LPG` 编进内核）。外屏的 `spi10` 和键盘的 `i2c9` 在 `sc7280.dtsi` 里都把第二个 QUP 的 GPI DMA 引擎 `gpi_dma1` 写在 `dmas` 里（载板的树打开了它）：启动固件把一个串行引擎设成只走 GSI（没有 FIFO，`GENI_IF_DISABLE_RO` 的 `FIFO_IF_DISABLE` 位）时，`spi-geni-qcom`、`i2c-qcom-geni` 的 probe 要一直等到引擎的驱动 `gpi` 绑上；arm64 的 defconfig 把 `gpi` 编成模块，救援模式不加载它，外屏和键盘就永远起不来。所以 kario-bsp 的 `phone-qcm6490.cfg` 把 `CONFIG_QCOM_GPI_DMA` 编进内核，机型的 `PHONE_KERNEL_KCONFIG` 也管着它（2026-12-23；直板用同一个内核，也编进；`OUTER_MODULES` 里不用写它）。有 FIFO 的串行引擎不用它的通道，也不等它。模组的哪些串行引擎只走 GSI **未核实**（读法见 [46](46-qcm6490-checklist.md) §5.3），**未上真机**。QEMU 的外屏是编进内核的 virtio-gpu，不用模块。kas 覆盖写 `PHONE_SKU_OUTER = "1"`（phone-sku 取、装这个文件）和 `PHONE_INITRAMFS_OUTER`（`phone-sku-outer` 加 `kernel-module-<名字>`，phone-initramfs 装它们；模块的包带进内核的模块清单 `kernel-base`，它推荐的内核映像 `kernel-image-*` 由 `BAD_RECOMMENDATIONS` 挡掉）。直板和 6T 的覆盖没有这两行，它们的 initramfs 的文件清单前后一样。

`rescue` 脚本的 `rescue_outer` 读到这个文件，就在后台加载模块（加载不了的记进内核日志，照样等卡），再起 `phone-rescue outer`：和 phone-paint 一样按驱动名（`DRM_IOCTL_VERSION`）找卡，第一个连着的连接器的首选模式要是外屏的尺寸（§9.10.14；QEMU 的两张都是 `virtio_gpu`，按尺寸分），最多等 30 秒。画面是一块 XRGB8888 的 dumb buffer，白底黑字：`zh.psf` 的点阵按原大（GNU Unifont 的 8×16、16×16），每行在 2 点的边距里断行、居中，整段上下居中；设上 CRTC 以后整块标脏（`DIRTYFB`，记忆屏的驱动照它发）。救援模式知道用户的语言（持久区里 Shell 的那份副本，同内屏）就用它（「Kario 救援模式」「打开翻盖」），不知道就英文、简体中文各两行。它一直开着这张卡：一关，内核就拿走 framebuffer、关掉 CRTC，记忆屏随之清掉。不读盖子（`SW_LID`）：记忆屏不刷新也留着画面、几乎不耗电，合着盖时它就是用户看得到的那块，开着盖时朝外、不碍事；不读也就不用在 initramfs 里多一个读 evdev 的进程。initramfs 大了多少、板子上要看什么、没核实的，见 [46](46-qcm6490-checklist.md) §5.3。

### 9.12 镜像：怎么编（2026-12-13，编出来了，**未上真机**）

`make yocto-build SKU=<SKU>` 编三部的镜像，`make sku SKU=<SKU>` 再收成固件包。板子文件的 `kas = "phone-qcm6490.yml"` 让 Makefile 的 `KASFILE` 取 `yocto/kas/phone-qcm6490.yml`（`sku.py kasfile`，§2）：QEMU 镜像的发行版和包，加 meta-qcom（高通基带的服务）和 kario-bsp 的 `meta-kario-qcom`、`meta-kario-qcm6490`；kario-bsp 钉在 6T 的 `phone-fajita.yml` 钉的同一个提交（`scripts/kario-bsp.py repin` 两个一起改），机型由 SKU 生成的叠加配置给。`kario-qcm6490` 机型在 kario-bsp 的 `meta-kario-qcm6490` 层里（wtb-qcm6490machine 放进去的），pin-21a0a4f（2026-12-16 钉上）起钉的都有，不用另给 kario-bsp 的检出。

- 机型：`MACHINEOVERRIDES =. "qcm6490:"`（abl-kario 认它），调优 `cortexa76-cortexa55`；`PHONE_BRINGUP ??= "1"`，同 6T：镜像里有 USB 控制台和 SSH，root 没有密码（[39](39-oneplus-6t.md) §7），给用户的镜像用 `make product`（下面）。
- 内核：oe-core 的 linux-yocto 6.18（kario-qcom 的做法：qemuarm64 的源码和元数据、arm64 的 defconfig），加 `phone-qcom.cfg`、`phone-usb-console.cfg` 和机型的 `phone-qcm6490.cfg`。initramfs 不加载模块（只有翻盖的救援模式加载外屏的，§9.11），所以存储（UFS 和它的 PHY；2026-12-15 起 eMMC 不编进内核，高通的 SDHCI 是模块，§9.2.5）、dm-verity、USB 口、显示驱动、内屏和它的背光、键盘都编进内核，板子别的零件（§9.3 的表）编成模块；机型的 `PHONE_KERNEL_KCONFIG` 让 phone-kernel.inc 在编内核以前对着 `.config` 查，`sku.py check` 也读它（§2）。meta-qcom 的 linux-qcom 要它的 `qcom` 覆盖和 UEFI 的引导，没用；meta-qcom 里最接近的机型是 `qcm6490-idp`。
- 设备树：底板自己的树加 SKU 的叠加层（phone-sku 合成）；A/B 的启动镜像（phone-abboot）里放合成后的那棵（2026-12-13 起；以前放的是没叠加的 Fairphone 5 的树）。底板的树是钉的 kario-bsp（pin-21a0a4f 起）里照高通参考设计写的初稿：`qcm6490-kario-ref.dtb`（两部直板）、`qcm6490-kario-flip.dtb`（翻盖），机型和 Fairphone 5 的树一起编（`KERNEL_DEVICETREE`）。板子文件的 `dtb` 2026-12-16 起是它们（以前是 `qcm6490-fairphone-fp5.dtb`），SKU 的叠加配置照它写 `PHONE_SKU_DTB`，phone-sku 把叠加层合进内核编出的那一棵；叠加层不写根的 `compatible`、`model`，合成的树的根是底板的（`kario,qcm6490-ref`，翻盖 `kario,qcm6490-flip`）。翻盖的指纹传感器用的第二个 USB 控制器和它的电源开关在翻盖底板的树里。底板的树没对过原理图（还没有原理图），**未上真机**。
  `sku.py check` 只在内核源码里有板子的树时对着它查接线和固件的标签、唤醒的脚、USB 的 PHY、外屏的 SPI 和 PWM。底板的树在 kario-bsp 的内核补丁里，linux-yocto 本身没有。2026-12-16 起 `make sku-check` 和 CI 的 `sku` 用的内核树打上了钉的 kario-bsp 给 `kario-qcm6490` 的补丁里设备树的部分（0001、0005、0006 里 `arch/arm64/boot/dts/` 下的，§2 的「对着哪棵内核树」），不用编 Yocto 就对着底板的树全查：13 个 SKU 都对着自己的树，测试一个也不跳过（`test_the_kernels_tree` 也跑），和拿 kario-qcm6490 编过的内核源码（构建目录的 `tmp/work-shared/kario-qcm6490/kernel-source`）当 `PHONE_KERNEL_SRC` 跑的结果一样（同一天 wt-qcm6490boarddtb 那次：13 个 SKU，测试 0 个跳过；2026-12-16 ✓）。补丁打不上时 `make sku-check` 失败，不退回 Fairphone 5 的树：kario-bsp 换钉的提交（`scripts/kario-bsp.py repin`）以后，它的补丁也要打得上这个 linux-yocto（机型的 bbappend 用的就是 qemuarm64 的这个提交）。在这以前（同一天板子刚换成底板的树时），直接跑的 `make sku-check` 和 CI 跳过这几项，只有构建里的 `fdtoverlay` 核对叠加层的标签。`tools/sku_test.py` 里对着内核源码的几个测试，给的源码（原样用的 `PHONE_KERNEL_SRC`）里没有底板的树时还是拿同一个 `sc7280.dtsi` 上的 Fairphone 5 的树代替。
- 出来的：`boot`（启动镜像头 v0：内核、SKU 的树、initramfs）、`super`（sparse，两个根槽）、`vbmeta`、`vbmeta_system`，`abl-kario` 没签的 `abl-unsigned.elf` 和编出它的 `LinuxLoader.efi`；`sku.py package` 给有 `[partitions]` 的板子按 factorypkg 的名字收 `boot.img`、`super.img`、`vbmeta.img`、`vbmeta_system.img`、`sku.dtb`、`abl-unsigned.elf`（2026-12-13 起），ABL 是 Kario 的板子（`avb = "bootloader"`）部署目录里有 `LinuxLoader.efi` 时也收它、记进清单（2026-12-14 起）：ABL 里编进的 AVB 公钥只在它里面查得到（kario-bsp 的 `abl_check.py --built`；`abl.elf` 里的卷是压缩的），查它就不用再要构建的部署目录。2026-12-23 起 `make sku` 收包以前就查（`sku.py package --key <WORK>/ota-keys/avb.pub.pem --bsp <kario-bsp 的检出>`，和 `make product` 的 productcheck 用同一个函数 `sku.abl_check`）：编进 ABL 的不是这次构建签名用的 AVB 公钥，`make sku` 就失败，不留固件包；部署目录里没有 `LinuxLoader.efi`（abl-kario 还不部署它的 kario-bsp）的构建照旧收包，打出一行说没查。以前只有 `make product` 查，QCM6490 的用户镜像又等着 Quectel 签名的固件，所以这项检查在真的构建上从没跑过；2026-12-23 构建机上的 `make sku SKU=ref-t9-qcm6490-4g`（kario-bsp 钉在 pin-edbd7f4）第一次跑了它，过了（`abl-check: OK: LinuxLoader.efi 487424 bytes (sha256 9d20b2c44a070e93), abl.elf 196692 bytes; built only, not run`），换一把别的公钥就不过、不出包。`tools/sku_test.py` 的 `test_the_package_checks_the_abls_key`、`test_make_sku_checks_the_abl_against_the_builds_key`、`test_make_sku_packs_no_abl_with_another_key`（`make sku` 跑的那条打包命令，用在 ABL 里是另一把公钥的构建上：旧代码照样打包）、`test_no_abl_in_other_boards_packages` 在没有这次改动的代码上不过，`test_kario_bsps_check_of_a_built_abl` 用 kario-bsp 自己的脚本和 `abl-pubkey.py`。查的只是编进去的公钥，ABL 在模组上**未上真机**。6T 没有固件包（整机），QEMU 的包里不会有它，都不变（`tools/sku_test.py`）。工厂包还要的 XBL、TZ 和厂商的分区表在 Quectel 那里（[43](43-phone-partitions.md) §8.8）。
- 固件：只有 linux-firmware 里能再分发的（Adreno 的微码、WCN6750 的 Wi-Fi 和蓝牙）；基带、ADSP、CDSP、WPSS、IPA、Venus 和 GPU 的 zap 是按模组签名的，不进公开的层（§8.1），私有层用 `PHONE_QCM6490_FIRMWARE` 装（2026-12-19 起有了，只有 DEMO 占位的文件，§8.1）。底板的树在 `qcom/qcm6490/kario-ref/` 下找它们（Fairphone 5 的树在 `qcom/qcm6490/fairphone5/` 下）；叠加层把这七个节点的 `firmware-name` 写成板子的 `qcom/qcm6490/kario-ref/`（2026-12-13 起，§2 的 `[firmware]`），镜像检查 `phone-fwcheck` 在 `do_image_qa` 里列出镜像里有没有（§8.1）。九宫格的开源镜像上它列的是（缺的是警告，构建照样过）：

  ```
  MISSING  /soc@0/ipa@1e40000 (ipa): qcom/qcm6490/kario-ref/ipa_fws.mbn
  MISSING  /soc@0/gpu@3d00000/zap-shader (gpu_zap_shader): qcom/qcm6490/kario-ref/a660_zap.mbn
  MISSING  /soc@0/remoteproc@4080000 (remoteproc_mpss): qcom/qcm6490/kario-ref/modem.mbn
  MISSING  /soc@0/remoteproc@3700000 (remoteproc_adsp): qcom/qcm6490/kario-ref/adsp.mbn
  MISSING  /soc@0/remoteproc@8a00000 (remoteproc_wpss): qcom/qcm6490/kario-ref/wpss.mbn
  MISSING  /soc@0/remoteproc@a300000 (remoteproc_cdsp): qcom/qcm6490/kario-ref/cdsp.mbn
  MISSING  /soc@0/video-codec@aa00000 (venus): qcom/qcm6490/kario-ref/venus.mbn
  7 file(s) the enabled nodes of phone-sku-ref-t9-qcm6490-4g.dtb load: 0 in the image, 7 missing (looked in /lib/firmware/updates/6.18.54-yocto-standard, /lib/firmware/updates, /lib/firmware/6.18.54-yocto-standard, /lib/firmware)
  ```

  同一个根文件系统对着没叠加的 Fairphone 5 的树，缺的是 `qcom/qcm6490/fairphone5/` 下同样的七个；镜像里 `qcom/` 下只有 linux-firmware 的 `a660_sqe.fw`、`a660_gmu.bin`。msm 编进了内核：6T 为它把 GPU 的微码和 zap shader 放进 initramfs（`PHONE_INITRAMFS_FIRMWARE`，[42](42-gpu-rendering.md) §5），QCM6490 的镜像要不要一样没查（检查读的是根文件系统），**未实现**。
- 镜像检查读的板子字段（2026-12-14）：板子的 `gpu_driver = "msm"` 让 SKU 的叠加配置写 `PHONE_SKU_GPU_DRIVER = "msm"`，`phone-gpu` 在 `paint_gpu` 不是 `off` 的镜像上按它找 Mesa 的 freedreno。板子是 `off`，默认的镜像上检查报 `paint_gpu is off: nothing to check`；加上 `yocto/kas/paint-gpu.yml`（`compose`）的九宫格镜像上它报 `freedreno for msm in /usr/lib/libgallium-26.0.5.so`，同一个构建拿掉 `gpu_driver`（以前的板子）就在 `do_image_qa` 失败（`gpu-driver`：`the GPU's kernel driver is not known`）。根文件系统里有 `[watchdog]` 写的 `50-phone-watchdog.conf`（§9.3）。`[cpu]` 没写：要模组的 `/proc/cpuinfo`。
- 网页视图（2026-12-19 起；负责人当天定了产品上有浏览器、在 GPU 上画）：三台 4 GB 的 SKU 写了 `web = true` 和 `web_gpu = true`，所以生成的叠加配置带 `yocto/kas/webview.yml`，`make sku` 和 `make product` 不用 `KASEXTRA` 就编进去。镜像里有 WPE WebKit 2.52.6（`wpewebkit`、`libwpe-1.0-1`、`libwpebackend-fdo-1.0-1`）、`phone-webview` 和 `phone-webview-kariosink`、GStreamer 1.28.5 和 `webview.yml` 点名的 base、good 插件、libsoup 3.6.6 和 `glib-networking`、Mesa 26.0.5 的 `mesa-megadriver`（Adreno 643 的 freedreno 来自 `phone-qcm6490.yml`；zink、virtio 和 llvmpipe 来自 `webview.yml`）以及 `libgbm1`、`libegl-mesa`、`libgles2-mesa`、`libepoxy0`、`libdrm2`，LLVM 22.1.8（llvmpipe 用的），还有 WebKit 的库（ICU 78、libvpx、libwebp、woff2、brotli、libxslt、libgcrypt、libseccomp、`ttf-dejavu-sans`）。和夜间链最近一次 T9 开发镜像（`qcm6490-r134`）比，清单多了 122 个包（现在 1860 个），装上多 188 MB（`wpewebkit` 110 MB、`llvm` 55 MB）。根文件系统的 ext4 是 1099183104 字节（1048 MiB），加 dm-verity 的哈希树 1107849216，系统槽 2 GiB（`PHONE_SUPER_SLOT_SIZE`，[43](43-phone-partitions.md)）：还剩 991 MiB。2026-12-19 量的（构建机，`YOCTO_JOBS=16`，经 kproof，构建机负载约 40）：`make product SKU=ref-t9-qcm6490-4g PRODUCT_DEV=1` 约 6650 秒（7595 个任务，5809 个不用重跑：WebKit 和 LLVM 第一次按这个调优编），和以前一样停在 `do_image_qa`，缺那七个按模组签名的文件（它的根文件系统 1853 个包，网页的包一样）；接着 `make sku` 401 秒（7073 个任务，6912 个不用重跑），出了固件包。网页在 Adreno 643 上合成，进 DMA-BUF 交过来的缓冲区（[42](42-gpu-rendering.md)）；这要 msm 加上按 SG560D-CE 模组签名的 GPU zap（`a660_zap.mbn`，那七个之一，来自私有层），GPU 的路起不来时 phone-webview 说明原因，网页由 llvmpipe 合成，帧走共享内存。QEMU 上浏览器跟着机器的内存走：4 GB 时有（网页 1280 MB，WebKit 的上限 1120 MB），在 `make web-gpu-test` 的客户机里由 GPU 合成；3 GB 时没有（[14](14-tui-route-and-app-framework.md) §5）。在板子上流不流畅**未验证**（[46](46-qcm6490-checklist.md) §5.5）。
- 网页里的视频（2026-12-19，[14](14-tui-route-and-app-framework.md) §5）：三部的 SKU 带上网页视图（上一条）以后，视频跟着 `webview.yml` 一起进镜像，不用另外设置。带网页视图的镜像默认放 [11](11-platform-architecture.md) §18.1 的格式（2026-12-19 晚些时候起）：WebM、MP4、MSE（DASH）和 HLS 里的 VP8、VP9、AV1（软件解码；AV1 用 dav1d），H.264、HEVC（Venus 经有状态的 V4L2 硬件解码，要 `venus.mbn`，§9.2.4 第 12 条；没有解码器时 FFmpeg 软件解），MPEG-4、H.263，AAC、AC-3、AMR、Opus、Vorbis、FLAC、MP3（FFmpeg 和 GStreamer 的，软件解码）。kas 再接 `yocto/kas/no-patented-codecs.yml`（整个镜像的专利开关，相册的视频和音乐也一样）就没有 H.264、HEVC、MPEG-4、H.263、AAC、AC-3、AMR，这些网页说放不了。专利许可由产品的厂家在出售前自己取得，详情在 kario-internal 的 strategy/82。

量的数（构建机，`YOCTO_JOBS=16`，经 kproof）：

| 编了什么 | 时间 | 说明 |
|-|-|-|
| 九宫格，空的工作目录 | 1559 秒 | 5334 个任务里 2643 个用了构建机共享的 sstate（本地工具、和架构无关的包）；目标的包按这个调优是第一次编 |
| 接着全键盘、翻盖 | 195 秒、135 秒 | 只重做 SKU 的部分 |
| 改了内核的片段，九宫格 | 725 秒 | 内核、模块和镜像重做（130 个任务） |
| 再加零件的模块，三部接着编 | 926 秒；145 秒、135 秒 | 同上，后两部只重做 SKU 的部分 |
| 用户镜像（`make product`），九宫格 | 775 秒 | 新的工作目录，刚编过 6T 的用户镜像；构建机共享的 sstate；连收固件包和 `productcheck.py` |
| 九宫格加 `paint-gpu.yml`，新的工作目录（2026-12-14） | 1039 秒 | 5449 个任务里 4927 个用了构建机共享的 sstate；接着拿掉 `gpu_driver` 再编 157 秒（在 `do_image_qa` 失败，上面），默认的镜像 139 秒 |

查过的：`sku.py check` 对着编出来的 6.18.54 的内核树（Fairphone 5 的树里的标签、零件的驱动文件）；内核合同（tier 1，0 个错误，0 个警告）；模块签名的检查（1534 个模块，都签了）；启动镜像里是 SKU 合成的树；固件的检查（上面的清单，2026-12-13，九宫格，空的工作目录加构建机共享的 sstate，849 秒）。2026-12-16 用发布了的 kario-bsp（pin-21a0a4f）、不给 `KARIO_BSP` 又编了一次：`make yocto-build SKU=ref-t9-qcm6490-4g` 1694 秒（5504 个任务里 4766 个用共享的 sstate），`make sku` 的包里有 `boot.img`、`super.img`、`vbmeta.img`、`vbmeta_system.img`、`sku.dtb`、`abl-unsigned.elf`、`LinuxLoader.efi`，内核合同 tier 1、0 个错误、6 个加固方面的警告（§8.10.6），模块签名的检查 PASS。同一天板子文件换成底板的树以后：`make yocto-build SKU=ref-t9-qcm6490-4g` 1252 秒（5504 个任务里 4971 个不用重跑）、`make sku` 46 秒，`SKU=ref-flip-qcm6490-4g` 176 秒（5523 个里 5478 个）、19 秒，最后的树上又各编一次（155 秒、25 秒，152 秒、19 秒）；两个包的 `sku.dtb` 都是底板的树合的（根的 `compatible` 是 `kario,qcm6490-ref`、`kario,qcm6490-flip`，`model` 是 `Kario QCM6490 reference phone`、`Kario QCM6490 flip reference phone`，`firmware-name` 都在 `qcom/qcm6490/kario-ref/`，翻盖的声卡只有扬声器一个后端），`boot.img` 里放的是它；拿 kario-qcm6490 的内核源码当 `PHONE_KERNEL_SRC` 的 `make sku-check` 过了（13 个 SKU）；不给 `PHONE_KERNEL_SRC` 的 `make sku-check`（打了 kario-bsp 设备树补丁的 linux-yocto）也对着底板的树过了（13 个 SKU，测试 0 个跳过）。**未上真机**：没有板子。

用户镜像（2026-12-13，[27](27-usb-typec.md) §4.2）：`make product SKU=ref-t9-qcm6490-4g` 是同一个构建，最后加上 `yocto/kas/product.yml`（`PHONE_BRINGUP = "0"`，没有 SSH 服务，root 锁着），再收固件包，由 `tools/productcheck.py` 查过：1709 个包里没有 `phone-bringup` 和 SSH 服务；22 个账号没有一个是空密码，root 锁着；模块签名的检查 PASS；`.config` 里有 `CONFIG_LOCK_DOWN_KERNEL_FORCE_INTEGRITY=y`；固件包里 factorypkg 要刷的 `boot.img`、`super.img`、`vbmeta.img`、`vbmeta_system.img` 都是这次构建的；kario-bsp 的 `scripts/abl_check.py --built` 认出 LinuxLoader.efi 里编进的是这次签名用的 AVB 公钥。**未上真机**。2026-12-14 起 `product.yml` 设 `PHONE_FIRMWARE_STRICT = "1"`（§8.1），开源的层里没有按模组签名的那七个文件，产品镜像就编不出来：2026-12-16 钉在 pin-21a0a4f 的 `make product SKU=ref-t9-qcm6490-4g PRODUCT_DEV=1` 停在 phone-image 的 do_image_qa（「the image lacks firmware that phone-sku-ref-t9-qcm6490-4g.dtb names」，七个都缺），productcheck 因为没有镜像 11 项里 9 项不过（254 秒）。用户镜像等 Quectel 签名的固件：私有层 2026-12-19 起经 `PHONE_QCM6490_FIRMWARE` 装上模组的固件包，可包里只是 DEMO 占位的文件，`make product` 的检查拒绝它（§8.1）；内部的构建 2026-12-21 编出过带它的全键盘镜像（不是 `make product`）。

### 9.13 声音和通话的声音（2026-12-13 调研和设计，**未上真机**）

> 状态：两块板子写了 `[audio]`（设计的值，`unverified` 里标着 `audio`）和它的 UCM 配置（`ucm`）；给的层里有这份配置时，`sku.py check` 核对板子的 verb、设备和 PCM 都在里面（`tools/sku_test.py` ✓）。UCM 配置、机型的 `PHONE_AUDIO_*` 和 q6voiced 2026-12-13 进了 kario-bsp（`meta-kario-qcm6490` 的 `alsa-ucm-conf-qcm6490` 和机型文件），内核的 q6voice 和听筒那一路的语音混音器 2026-12-16 也进了（§9.13.4 第 3 步），pin-21a0a4f 起都在这棵树钉的 kario-bsp 里；2026-12-16 起板子文件用底板的树：直板的声卡有语音的服务和 `VoiceMMode1`（PCM 3），翻盖的声卡只有扬声器，听筒、麦克风和通话这一路在翻盖上都没有（§9.13.4 第 2 步）；Quectel 给的 ADSP 固件是哪一种**未核实**。没有板子：下面每个控件、每条通路都**未上真机**。

#### 9.13.1 通话的声音怎么走

基带的语音不经过 Linux：MPSS 把收到的语音交给 ADSP，ADSP 解码、做回声消除和增益，直接送到 LPASS 的口（I2S 的 MI2S，或接编解码芯片的 codec DMA），麦克风那一路反过来；Linux 只设路由和开关。6T（SDM845）就是这样：内核的 q6voice（ADSP 上 APR 的语音服务 MVM、CVS、CVP）把语音接到口上，q6voiced 在通话时开着一个不传数据的 PCM（「hostless」的前端 `VoiceMMode1`），UCM 的 `Voice Call` 设口和编解码芯片（[39](39-oneplus-6t.md) §10，[20](20-audio.md) §10）。

QCM6490 的 ADSP 固件有两种，Linux 这边的驱动完全不同：

| | 安卓的固件（APR，Elite） | 高通 Linux 的固件（AudioReach，GPR） |
|-|-|-|
| 谁用 | Fairphone 5（出厂的安卓固件；主线的 `qcm6490-fairphone-fp5.dts` 的声卡接 q6afe、q6asm） | 高通的 IDP、RB3 Gen 2（QCS6490），跑高通 Linux：主线的 `qcm6490-idp.dts` 用 `qcs6490-audioreach.dtsi` |
| 主线的驱动 | q6afe、q6asm、q6adm、q6routing；声卡 `sound/soc/qcom/sm8250.c`（`fairphone,fp5-sndcard`，驱动名 `qcm6490`） | q6apm、q6prm 和 AudioReach 的图；声卡 `sound/soc/qcom/sc8280xp.c`（`qcom,qcm6490-idp-sndcard`） |
| 媒体（扬声器、听筒、麦克风、耳机） | 主线有 | 主线有 |
| 通话的声音 | 主线没有 q6voice；sc7280-mainline 的内核有（q6voice、q6mvm、q6cvs、q6cvp、`q6voice-dai`），有人在 Fairphone 5 的 postmarketOS（现在的 Nura）上用它（lolren，2026-08）：真打电话，听筒有声，免提切过去也有 | 主线没有，也没人在写：高通 Linux 的通话在用户态（PAL 的 `SessionAlsaVoice`）和 ADSP 的 VCPM 模块之间，经主线没有的驱动 |
| Kario 能用的 | 6T 的一整套：q6voiced、phone-qcom-audio 的 drop-in、UCM 的 `Voice Call` | 要新写（§9.13.5） |

所以参考机按安卓的固件设计：模组的 ADSP 跑 APR 的固件，内核用主线的 q6afe、q6asm、q6routing 放媒体，加 sc7280-mainline 的 q6voice 打电话，用户态和 6T 一样。Quectel 主推安卓（产品页写内置 Android 14/15/16），论坛上也说支持 Ubuntu；它给的安卓固件里 ADSP 是 APR 的还是只有 GPR（AudioReach）的，要问 Quectel（**未核实**，§9.7 第 1、5 步）：只有 GPR 时这条路走不通，只能走 §9.13.5。Nura（原 postmarketOS）2026-05 起出钱请 Linaro 把 q6voice 改成能进主线的写法（codec2codec：通话的声音只靠 ALSA 的控件和 UCM，不要 q6voiced），只对 APR 的固件；能不能进主线没有保证，进了以后 q6voiced 和 `VoiceMMode1` 那个 PCM 就不要了。

#### 9.13.2 参考机的声卡

底板的声卡节点（wtb-qcm6490carrierdt：kario-bsp 的 `qcm6490-kario.dtsi` 和 `qcm6490-kario-ref.dts`，2026-12-16 起板子文件用它）和 UCM 配置照这些写；翻盖底板的树只有扬声器那一路（§9.13.4 第 2 步）：

- `compatible = "fairphone,fp5-sndcard"`：先借 Fairphone 5 的（`sm8250.c` 对它和别的几个 compatible 做的事一样，只是驱动名不同），之后给板子一个自己的（内核补丁，送上游）；`model = "Kario QCM6490"`：alsa-lib 按驱动名和它找配置，`ucm2/conf.d/qcm6490/Kario QCM6490.conf`。
- 前端排在最前面，顺序照下表：ASoC 按 dai-link 的顺序给 PCM 编号，后端也占号，`[audio]` 和 UCM 配置里的 PCM 号就是这几个。

| PCM | 前端 | 接到 | 谁用 |
|-|-|-|-|
| 0 | MultiMedia1 | `PRI_MI2S_RX` → MAX98357A → 扬声器 | 媒体、铃声（`HiFi` 的 `Speaker`）；免提通话时 audiod 的声音（`Speaker1`） |
| 1 | MultiMedia2 | `TX_CODEC_DMA_TX_3` ← TX 宏 ← WCD9370 的 ADC1（AMIC1，底部的麦克风） | 录音、VoIP（`Mic1`、`Mic`） |
| 2 | MultiMedia3 | `RX_CODEC_DMA_RX_0` → RX 宏 → WCD9370 的 EAR → 听筒 | 听筒上的 VoIP、回铃音（`Earpiece`） |
| 3 | VoiceMMode1 | 不经内存：ADSP 里基带的语音接到上面的口 | q6voiced 在通话中开着（`Q6VOICED_PCM = "hw:0,3"`） |

- 功放接 PRIMARY MI2S：主线 6.18 的 `sm8250.c` 只给 PRIMARY、SECONDARY、TERTIARY 三个 MI2S 的 RX 开时钟；模组的哪几个脚是 PRIMARY MI2S 看 Quectel 的硬件设计手册（**未核实**）。
- WCD9370（`sound/soc/codecs/wcd937x.c`）只有 ADC1（AMIC1）和 ADC2（AMIC2、AMIC3 二选一），没有数字麦克风，也没有 ADC3（那是 WCD9375 的）：底部的麦克风接 AMIC1，耳机的麦克风照 MBHC 的接法接 AMIC2，第二个麦克风（降噪）只能接 AMIC3、和耳机的麦克风分用 ADC2。通话现在只用一个麦克风：sc7280-mainline 的 q6voice 发送一侧是单声道。SC7280 的 TX 宏是 `lpass_ver_9`，WCD 的 ADC1 在它的 `TX SMIC MUX0` 里叫 `ADC0`。
- 听筒走 WCD9370 的 EAR（RX 宏的 `RX INT0` → `RDAC3_MUX` 的 RX1 → `EAR_RDAC`）。sc7280-mainline 的 `q6voice-dai.c` 只有 MI2S 的 RX 口（PRIMARY 到 SENARY）有语音混音器，没有 `RX_CODEC_DMA_RX_0` 的：Fairphone 5 的听筒是一个 I2S 功放的 Receiver 模式，用不着它。参考机要给 q6voice 加 `RX_CODEC_DMA_RX_0 Voice Mixer`（内核补丁，kario-bsp 的 pin-21a0a4f 里有，§9.13.4 第 3 步，**未上真机**）；免提时语音从听筒的口换到功放的口，还要 6T 的「语音跟着最后接上的口」补丁（[47](47-6t-checklist-part1.md) §14.27）。不想改内核，就照 Fairphone 5 的做法，听筒和扬声器都接在同一个 I2S 口的智能功放上、用功放的控件切换（底板多一颗功放，功放还要厂商调的参数文件），UCM 跟着改；这里没这样设计。

#### 9.13.3 UCM 配置和板子的 `[audio]`

- kario-bsp 的补丁加 `meta-kario-qcm6490/recipes-bsp/alsa-ucm-conf-qcm6490/`：`files/ucm2/Kario/qcm6490/` 下的 `qcm6490.conf`（两个 use case 和开机的音量）、`HiFi.conf`（`Speaker`、`Mic1`）、`VoiceCall.conf`（`Earpiece`、`Speaker1`、`Mic`），装到 `/usr/share/alsa/ucm2/Kario/qcm6490/`，`conf.d/qcm6490/Kario QCM6490.conf` 链过去。照 6T 的写法：通话 verb 里的扬声器另叫 `Speaker1`（[20](20-audio.md) §10），每个设备只开自己那一路，两个设备都要的放在 verb 里（audiod 先开新设备再关旧设备）。
- `Voice Call` 的 verb 把 `VoiceMMode1` 接到听筒的口（`RX_CODEC_DMA_RX_0 Voice Mixer VoiceMMode1`）和麦克风的口（`VoiceMMode1 Capture Mixer TX_CODEC_DMA_TX_3`）；`Speaker1` 开 `PRI_MI2S_RX Voice Mixer VoiceMMode1`，关的时候把语音接回听筒。通话音量调听筒那一路的 `RX_RX0 Digital Volume`（`Earpiece` 的 `PlaybackVolume`）。q6voiced 在 audiod 换到 `Voice Call` 之前就打开语音 PCM（[47](47-6t-checklist-part1.md) §14.20），后端这时起来，设置只读这一次：两个语音混音器（没接上时 ASoC 找不到后端，PCM 打不开）、RX 宏的通道（`RX_MACRO RX0 MUX`）、WCD9370 的 SoundWire 口（`HPHL Switch`、`ADC1 Switch`）和 TX 宏的 `TX_AIF1_CAP Mixer DEC0` 都由 verb 设，谁的关闭序列都不清；audiod 开机后第一次启动时经过 `Voice Call`（[20](20-audio.md) §10），第一通电话之前就设好了。设备只开关 DAPM 在流里跟着变的那些（插值器的输入、EAR 的 DAC、ADC1 的混音、TX 宏的选择）。
- 板子的 `[audio]`（两块一样）：

| 键 | 值 | 机型的变量 |
|-|-|-|
| `pcm`、`card` | `plughw:0,0`、`hw:0` | `PHONE_AUDIO_PCM`、`PHONE_AUDIO_UCM_CARD` |
| `verb`、`device` | `HiFi`、`Speaker` | `PHONE_AUDIO_UCM_VERB`、`PHONE_AUDIO_UCM_DEVICE` |
| `call_verb` | `Voice Call` | `PHONE_AUDIO_UCM_CALL_VERB` |
| `earpiece`、`earpiece_pcm` | `Earpiece`、`plughw:0,2` | `PHONE_AUDIO_UCM_EARPIECE`、`PHONE_AUDIO_EARPIECE_PCM` |
| `call_speaker`、`call_speaker_pcm` | `Speaker1`、`plughw:0,0` | `PHONE_AUDIO_UCM_CALL_SPEAKER`、`PHONE_AUDIO_CALL_SPEAKER_PCM` |
| `call_mic` | `Mic` | `PHONE_AUDIO_UCM_CALL_MIC` |
| `ucm` | `Kario/qcm6490/qcm6490.conf` | 没有：alsa-lib 按声卡找配置 |

- `ucm`（2026-12-13 起）：板子的 UCM 配置在 `ucm2/` 下的路径，由给的层里一个配方从它的 `files/ucm2/` 装。`sku.py check` 找到它时，读它的 `SectionUseCase`（`File` 以 `/` 开头的从 `ucm2/` 算起，不然和它同一个目录）和每个 verb 文件里的 `SectionDevice`，核对：`verb`、`call_verb` 是它的 use case；`device` 是 `verb` 的设备，`earpiece`、`call_speaker`、`call_mic` 是 `call_verb` 的；三个 PCM 是各自设备的 `PlaybackPCM`（设备没写的用 verb 的、再用 `ValueDefaults` 的，和 alsa-lib 查的顺序一样；卡写 `${CardId}` 或 `card` 的号）。给了板子机型所在的层（核对 `PHONE_AUDIO_*` 的时候）却哪个层都没有这份配置，报错；没给的时候不查（pin-21a0a4f 以前钉的 kario-bsp 没有 `kario-qcm6490`；有了以后 `make sku-check` 查两部直板和翻盖的 `qcm6490-ref`、`qcm6490-flip`）。不跟 `Include`、`If`。`sku.py check` 打一行 `UCM profiles checked ([audio] ucm): …`。6T 的配置是它的配方取来的 alsa-ucm-conf（不在层的 `files/ucm2/` 里），6T 不写 `ucm`，照旧。
- 测试（`tools/sku_test.py` 的 `test_ucm_profile`、`test_ucm_refused`、`test_ucm_checked`，在临时的层里照补丁的写法写一份配置）：两块板子都过；配置里没有 `Voice Call`，没有听筒、通话的扬声器、麦克风或放音的扬声器，PCM 号不对、没有 `PlaybackPCM`、卡号不对，`File` 指的文件没有、use case 没写 `File`、括号没合上，板子的 `ucm` 不是 `ucm2/` 下的文件、没有 `verb`，给了机型却没有配置，两个层都有，都报错；`sku.py check` 列出两块板子的配置。三个测试在旧代码上都失败（旧的 `check_audio` 不认 `ucm`）。`factory/testdata` 里三个参考机 SKU 的 `sku.json` 加上了 `audio`：产线测试的计划多了 `audio.ucm`（要过）和 `microphone`（要人听）。

#### 9.13.4 还要做的

1. 问 Quectel：SG560D 的安卓固件里 ADSP 是 APR 的还是只有 GPR 的；要 APR 的（和 §9.7 第 1 步一起问）。**未核实**。
2. 底板：功放接 PRIMARY MI2S，WCD9370 的 EAR 接听筒、AMIC1 接底部的麦克风，声卡节点照 §9.13.2 的表（wtb-qcm6490carrierdt）。直板的做了：kario-bsp 的 `qcm6490-kario.dtsi`、`qcm6490-kario-ref.dts`（补丁 0001、0005）里 MAX98357A 接 `PRIMARY_MI2S_RX`（`qcom,sd-lines = <0>`），WCD9370 照高通 IDP 的接法（复位 GPIO 83，EAR 接听筒，AMIC1 接底部的麦克风，AMIC2 接耳机的）接 `RX_CODEC_DMA_RX_0`、`TX_CODEC_DMA_TX_3`，前端 MultiMedia1 到 3 是 PCM 0 到 2，`VoiceMMode1` 是 PCM 3，和表、UCM 配置、`[audio]` 对得上；板子文件 2026-12-16 起用这棵树。翻盖底板的树（`qcm6490-kario-flip.dts`）的声卡只有扬声器：四个前端都在，后端只有 `PRIMARY_MI2S_RX`；WCD9370、听筒和麦克风等翻盖的原理图（IDP 给编解码芯片的复位 GPIO 83 在翻盖上是指纹的开关），RX、TX 宏没打开。所以翻盖的 `[audio]`（和直板一样，机型的 `PHONE_AUDIO_*` 只有一份）里的 `earpiece`、`earpiece_pcm`（`hw:0,2` 没有后端）、`call_mic` 和 `Voice Call` 里 RX 宏、TX 宏、WCD9370 的控件都没有：照 UCM 的文件推，换到 `Voice Call` 停在第一个没有的控件上，通话没有声音，`HiFi` 的 `Mic1` 也录不了音，扬声器放媒体不受影响（推的，**未上真机**）。还没核对的：功放的 SD_MODE（拉低就关断）怎么接，树里没写 `sdmode-gpios`，等两块底板的原理图；PRIMARY MI2S 是模组的哪几个脚（`sc7280.dtsi` 的 `mi2s0_*` 是 SoC 的 GPIO 97、98、100，模组引没引出来、在哪看 Quectel 的硬件设计手册，**未核实**），脚的驱动强度用的是 `sc7280.dtsi` 的；WCD9370 的电源（L17B、L18B、BOB）照 IDP 的。**未上真机**。
3. 内核：把 sc7280-mainline 的 q6voice 一套移到机型的 linux-yocto 6.18 上（或者机型改用 sc7280-mainline 的内核，像 6T 用 sdm845 的那样），加 `RX_CODEC_DMA_RX_0` 的语音混音器和 6T 的「语音跟着最后接上的口」补丁。做了（wtb-qcm6490q6voice，pin-21a0a4f（2026-12-16 钉上）起有）：sc7280-mainline v7.2.9-sc7280 的 q6voice 一套加这两个补丁，`phone-qcm6490.cfg` 编成模块，底板的树里 `VoiceMMode1` 是 PCM 3；镜像编得出来、六个模块签了名。2026-12-16 起板子文件用底板的树，镜像启动的就是有语音服务和 `VoiceMMode1` 的那棵（以前是 Fairphone 5 的树，没有这些）；翻盖的没有听筒和麦克风那一路（第 2 步）。**未上真机**。
4. kario-bsp：UCM 配置、机型的 `PHONE_AUDIO_*`、phone-qcom-audio、q6voiced（`Q6VOICED_PCM = "hw:0,3"`），2026-12-13 和机型一起进了 kario-bsp（pin-21a0a4f（2026-12-16 钉上）起有）；钉的提交有 `kario-qcm6490` 起，`sku.py check` 就核对机型的 `PHONE_AUDIO_*` 和这份配置（`make sku-check` 的 `UCM profiles checked` 一行），所以改这份配置要和机型文件一起改。启动的树里没有 `VoiceMMode1` 时（2026-12-16 以前的 Fairphone 5 的树），q6voiced 打不开 `hw:0,3`，`Voice Call` 停在第一个 q6voice 的控件上（audiod 写进日志），通话没有声音，媒体不受影响；现在启动的底板的树有它（**未上真机**）。
5. 耳机：配置加耳机的设备（媒体的、通话的，耳机的麦克风在 AMIC2），板子加 [20](20-audio.md) §12.6 的四个键。**未实现**。
6. 在板子上逐项试：开机的音量、扬声器放媒体、录音、来电在听筒、免提、静音、通话音量、对方听不听得清（照 [47](47-6t-checklist-part1.md) §14.11 的做法；第一块板子上先走 [46](46-qcm6490-checklist.md) §7）。**未上真机**。

#### 9.13.5 走 AudioReach 要什么（固件只有 GPR 时，只是说明，**未实现**）

主线的 AudioReach 驱动（q6apm）只放媒体：`sound/soc/qcom/qdsp6/audioreach.h` 定义了通话的子图种类（`APM_SUB_GRAPH_SID_AUDIO_VOICE_CALL`）和 VCPM 的模块号（`VCPM_MODULE_INSTANCE_ID`），没有驱动用它们。高通 Linux 的通话由用户态的 PAL 经它的图服务（audioreach-graphservices）配 ADSP 的 VCPM（Voice Call Proxy Manager）。Kario 要在这种固件上打电话，要一个内核里的通话图（或者给用户态一个发 GPR 命令的口，主线也没有），加一个像 q6voiced 的服务。它要做的：

- 跟着 ModemManager 的通话：第一通开始时开通话的图，最后一通挂断时关掉（q6voiced 现在做的就是这一步）；
- 每一通开下行、上行两条流的子图，带基带的 VSID（语音系统号）；用 `VCPM_PARAM_ID_VOICE_CONFIG`（0x08001162）把子图里编码器、解码器、上下行邮箱这些模块的实例号告诉 VCPM（`VCPM_PROPERTY_ID_TAG_INFO` 的 tag），和基带共用的邮箱内存事先分好；
- 按网络、采样率、设备给校准数据（高通的 ACDB，闭源，拿不拿得到**未核实**），设时序的参数；
- 接上设备的子图：听筒、扬声器、耳机的下行，麦克风的上行；换设备时断开旧的、接上新的；
- 静音（上行），音量的档位（下行），TTY 模式（`VCPM_PARAM_ID_TTY_MODE`，0x080011E4）。

到这里为止：这个服务和它要的驱动不做，只有 Quectel 的固件只有 GPR 时才要。

#### 9.13.6 来源

- 主线 6.18 的[源码](https://git.kernel.org/pub/scm/linux/kernel/git/torvalds/linux.git/tree/sound/soc/qcom?h=v6.18)：`sound/soc/qcom/sm8250.c`（`fairphone,fp5-sndcard`；MI2S 的时钟只给 PRIMARY、SECONDARY、TERTIARY）、`sound/soc/codecs/wcd937x.c`（WCD9370 只有 ADC1、ADC2）、`lpass-rx-macro.c`、`lpass-tx-macro.c`（SC7280 是 `lpass_ver_9`）、`sound/soc/qcom/qdsp6/audioreach.h`、`arch/arm64/boot/dts/qcom/qcm6490-idp.dts` 和 `qcs6490-audioreach.dtsi`（IDP 走 AudioReach）。
- sc7280-mainline 的内核，标签 [`v7.2.9-sc7280`](https://github.com/sc7280-mainline/linux/tree/v7.2.9-sc7280/sound/soc/qcom/qdsp6)：`sound/soc/qcom/qdsp6/` 的 q6voice 一套和 `q6voice-dai.c`（语音混音器只有 MI2S 的 RX 口），`qcm6490-fairphone-fp5.dts`。
- alsa-ucm-conf：上游 [`2dded92eb714`](https://github.com/alsa-project/alsa-ucm-conf/tree/2dded92eb714/ucm2/Qualcomm/qcm6490) 的 `ucm2/Qualcomm/qcm6490/`（IDP，只有 `HiFi`）；sc7280-mainline 的 [`56047f6174be`](https://github.com/sc7280-mainline/alsa-ucm-conf/tree/56047f6174be/ucm2/Fairphone/fp5) 的 `ucm2/Fairphone/fp5/`（`HiFi`、`Voice Call`，`conf.d/qcm6490/Fairphone 5.conf`）。
- Nura（原 postmarketOS）的 [q6voice(d) 项目](https://nura.eco/blog/2026/05/08/q6voice-project/)（2026-05-08）和 [2026-09 的月报](https://nura.eco/blog/2026/10/11/Nura-update-2026-09/)（Fairphone 5、Motorola Edge 30 的通话路由，pmaports 的合并请求 !9656、!9650）。
- lolren 的 [FP5-CALL-AUDIO.md](https://github.com/lolren/fairphone-5-postmarketos-development/blob/main/FP5-CALL-AUDIO.md)（2026-08-21：真打电话听筒有声，免提切过去也有；`VoiceMMode1` 是 PCM 7；听筒是左边功放的 Receiver 模式；q6voice 发送一侧是单声道）。
- Val Packett 的 [dummystreamhack](https://codeberg.org/valpackett/dummystreamhack)（MIT）：UCM 的 `exec` 在通话的设备开着时开 `VoiceMMode1` 的 PCM，做的是 q6voiced 在 Kario 里做的事。
- 高通的 [VCPM API](https://dragonwingdocs.qualcomm.com/API_Documentation/public/docs/api/audioreach-graphservices/vcpm-api)（`spf/api/vcpm/vcpm_api.h`）。
- Quectel：SG560D 的[产品页](https://www.quectel.com/product/5g-sg560d-smart-module-series/)（内置 Android 14/15/16），[论坛](https://forums.quectel.com/t/ubuntu-on-sg560d-wf/56771)（2026-04：支持 Ubuntu），[Linux 的下载仓库](https://git-master.quectel.com/smart_linux_downloads/smart_linux_downloads/-/tree/SG560D_lnx_downloads_rl)。

### 9.14 NFC：带 eSE、经 SWP 接 SIM 卡的控制器（2026-12-13 决定，硬件**未实现**）

> 状态：机主 2026-12-13 定的（76（内部文档）§10 第 2 项，选 A）：两部直板（九宫格、全键盘，还有同一块板子上的商务全键盘）的 NFC 不用 PN7150，换成手机用的、带 eSE 和 SWP 的控制器；翻盖结构允许就装，至少把 SIM 座 C6 的 SWP 线、天线、电源布好。原因是国内的芯片卡（银联卡、交通联合卡、数字人民币硬钱包、超级 SIM 卡）要它；要赶在画原理图之前。选的是 NXP SN220，第二选择 ST ST54L，国内的汇顶 GSN22、紫光青藤 THN31 待评估（§9.14.2）。板子文件 `qcm6490-ref` 的 `[[part]]`、`nfc = "nci:/dev/nxp-nci"` 和 `nfc_ese = "spi:/dev/p73"`、`qcm6490-flip` 的选装 `[[part]]` 写了；接线是设计，**未验证**；phone-nfcd 这一层（每块芯片的名字、路由、交易）对着假控制器 ✓，eSE 的 SPI 对着假 eSE ✓（[30](30-nfc.md) §6.4）；驱动和设备树 kario-bsp 编好了（wtb-nfcrawnci，2026-12-14，§9.14.6），固件带不带等负责人定；都**未上真机**。

#### 9.14.1 为什么要 eSE 和 SWP

原来的 PN7150 只能做主机卡模拟：读卡器的命令都交给主处理器，由应用回答（[30](30-nfc.md) §6），主线驱动连这个也不给用户态（只能读卡）。国内要的卡多数不是这样，是安全芯片里的 applet 自己回答读卡器：

- 手机钱包里的交通联合卡、银联卡：applet 在 eSE 里，发卡方经 TSM 装进去（银联也有不要芯片的 HCE 云闪付）；
- 数字人民币的硬钱包：在 SIM 卡（运营商的超级 SIM 卡）或 eSE 里；
- 超级 SIM 卡里的别的卡：读卡器经 NFC 控制器和 SWP（ETSI TS 102 613，SIM 卡的 C6 触点）直接到 SIM 卡。

所以控制器要带 eSE（或者能接 eSE），还要至少一路 SWP。哪种卡要哪种芯片、要什么认证以各发卡方的规范为准，**未逐一核实**。applet 在芯片里还有一个好处：读卡器不等主处理器，息屏、挂起，板子做得到的话关机也能刷（[30](30-nfc.md) §6.4）。

#### 9.14.2 选哪颗

| 型号 | 安全芯片 | SWP 接 SIM 卡 | 接主机 | Linux 驱动 | 中国 | 封装、买得到吗 | 结论 |
|------|---------|--------------|--------|-----------|------|---------------|------|
| NXP SN220 | 片上 eSE（CC EAL6+ 的硬件，JCOP 系统） | 有：NXP 的参考配置是两张 SIM 卡（`80`、`81`）加 eSE（`C0`） | I2C（NCI 2.0）；eSE 另有 SPI | NXP 开源、树外：`NXPNFC_I2CDriver`（`/dev/nxp-nci`）和 `NXPESE_SPIDriver`（`/dev/p73`）；用户态 NXP 的 HAL 也开源（Android 12 到 17 的版本都有 SN220） | NXP 写着有中国的安全认证（CFNR）、支持中国的交通卡；参考配置里有天津的射频设置 | WLCSP；NXP 最小订货 7000 颗、交期 39 周；数据手册、硬件设计指南要不要 NDA **未核实** | **选它**：驱动、HAL、参考配置都公开；2021 年起在手机、手表上大量用，2024 年第一颗过 CCC 数字车钥匙认证的 NFC 芯片 |
| ST ST54L | 片上 SE（Cortex-M35P，CC EAL6+，出厂装 Thales 的系统） | 有：两路接 UICC，一路接外部 SE | I2C（NCI 2.1）；SE 另有 SPI | ST 的 Android 驱动，树外；源码公开到什么程度、主线的 `st-nci` 认不认它都**未核实** | 支持 eSIM；中国交通卡、银联的认证**未查到** | WLCSP90；小批量**未查** | 第二选择：规格和 SN220 相当，公开的资料和代码少 |
| 汇顶 GSN22 | 片上 eSE（自研 COS；芯片 CC EAL6+，COS CC EAL5+，商密二级） | **未查到** | NCI 2.1；写着支持 Android、FreeRTOS、Linux | 开不开源**未查到** | 国内厂家；2025 年起在手机上商用 | **未查** | 待评估：SWP、Linux 驱动、资料都要问 |
| 紫光青藤 THN31 | 有（手机、手表上「关机可用」） | **未查到** | **未查到** | **未查到** | 国内厂家；华为牵头的 iTAP 用它 | **未查** | 待评估 |
| NXP PN7150（原来的） | 没有 | 没有 | I2C | 主线 `nxp-nci`，只能读卡 | — | — | 不用了 |

和 SN220 脚对脚兼容的 NXP PN560 没有 eSE（NXP 的介绍），有没有 SWP **未查到**。分立的方案（复旦微的 FM1935 控制器带 SWP 主控，加它的 FM1280B、FM151MB 安全芯片）多一颗芯片、多占面积，不选。

#### 9.14.3 接线和画板要点（给硬件设计公司）

两部直板一样（同一块底板）。SoC 的脚照 6.18 和 7.1-rc1 的 `kodiak.dtsi` 和 Fairphone 5 的树选：89、91、92 在 Fairphone 5 的树里空着、不在 QUP 的脚上，89、91 在 `sc7280_pdc_map` 里（挂起时能叫醒 SoC）；直板底板的树（kario-bsp 的补丁 0006）在这几个脚上接了 SN220 的节点，2026-12-16 起板子文件用这棵树。这些都写在板子文件 `[[part]]` 前的注释里，**未验证**。

| 信号 | SoC、板子这边 | SN220 这边 | 说明 |
|------|-------------|-----------|------|
| I2C | i2c9，地址 0x28（和键盘、传感器共用） | 主机接口（I2C） | NCI；驱动 `nxp,sn-nci`。共用 i2c9 够不够快、要不要单独一条**未核实**；模组有 8 条 I2C（§9.2.1），单独一条放得下 |
| 中断 | GPIO 89（PDC 能唤醒） | IRQ | 高电平有效（驱动用 `IRQF_TRIGGER_HIGH`，开了唤醒）；读卡器的场叫醒挂起的手机 |
| 使能 | GPIO 92，高有效 | VEN | 拉低整颗复位、关掉；SoC 关机后 VEN 怎么保持（关机刷卡要）问 NXP |
| 下载 | 不接 | DWL_REQ | NXP 的驱动说 SN220 不要（`nxp,sn-dwl-req` 不写） |
| 时钟 | 27.12 MHz 晶振；或者模组给的时钟，用 CLKREQ（GPIO 91）请求 | 晶振、时钟输入、CLKREQ | 选哪种问 NXP 和 Quectel；模组有没有给外设的时钟输出**未核实** |
| eSE 的 SPI | spi10（GPIO 40–43），模组唯一的一条 SPI（§9.2.1） | eSE 的 SPI | NXP 的 `p73` 驱动；设备树的 `nxp,nfcc` 指向控制器（它给 eSE 上电）；翻盖上和外屏共用（§9.14.4） |
| SWP1 | nano-SIM 座的 C6 | SWP1 | 单线，SIM 座的 C6 直接接过来，不接别的 |
| SWP2 | 第二个 SIM 座的 C6（有的话） | SWP2 | 双卡时；只有一个座就不接 |
| SIM 卡的电 | 基带的 SIM 电源 | SN220 的 SIM 电源开关 | 关机刷卡时 SN220 给 SIM 卡供电；怎么接看 NXP 的硬件设计指南（**未核实**） |
| 电池 | 电池正极，不经负载开关 | VBAT | 手机关机、电量低时控制器还靠它工作；最低多少伏能刷**未核实** |
| I/O 电平 | 一直开着的 1.8 V | VDD(PAD) | 和 i2c9、GPIO、spi10 同电平 |
| 天线 | 天线线圈、匹配网络、EMC 滤波 | 天线脚 | 见下面 |

画板要点：

- **SWP**：单线，最快约 1.7 Mbit/s（ST54L 的数据），走线短，离开关电源、天线和匹配网络远一点，和 SIM 卡的 CLK、IO、RST 一起走；留测试点，好用示波器看。SIM 座要把 C6 真的接出来（nano-SIM 有 C6 触点）。
- **天线**：线圈贴在铁氧体片上，放在后盖不是金属的地方，离电池和主板的地远一点（金属吸收磁场）；先打两三个尺寸的样；匹配网络和 EMC 滤波放在 SN220 旁边，元件留空位，做好整机后用网络分析仪调（板子做好前定不了值）。
- **电源**：VBAT 直接接电池（不经 PMIC 的开关），VDD(PAD) 用一直开着的 1.8 V；去耦照 NXP 的参考设计。
- **中国的射频**：NXP 参考配置里有天津读卡器的射频设置（`NXP_CHINA_TIANJIN_RF_ENABLED`，注释掉的）；在国内交通读卡器、银联 POS 上刷不刷得通，做好整机后调。
- **认证**：EMVCo L1（非接）、NFC Forum、银联、交通联合的检测都在整机上做，和 §9.7 第 8 步一起问。

#### 9.14.4 翻盖：选装

翻盖的板子文件（`qcm6490-flip`）列了 SN220 的 `[[part]]`，名字写着「结构允许才装」；装了才写 `nfc`。结构要做到：

- 线圈放在下半部的背面，那里的后盖不是金属；
- 离铰链（金属）和电池的边够远；
- 线圈和它的排线都在下半部，不过铰链（SN220 也在下半部的底板上）。

不装也要布好：SIM 座 C6 到 SN220 位置的 SWP 线（不装时 C6 悬空，卡不受影响）、天线的焊盘和匹配网络的空位、VBAT 和 1.8 V 到 SN220 的位置；中断、使能、I2C、时钟同直板。

eSE 的 SPI 在翻盖上只能和外屏共用 spi10（片选 GPIO 43）：模组只有一条 SPI（§9.2.1），用别的 QUP 不行，`sku.py check` 也不收第二条。共用时两个都要用 GPIO 片选（2026-12-14 读 6.18 的 `drivers/spi/spi-geni-qcom.c` 的结论，没在板子上试过）：驱动让 SPI 核心直接驱动 GPIO 片选（`use_gpio_descriptors`）；控制器自己的四个片选，FIFO 模式下只在模式变了时才重写选哪个（`SE_SPI_DEMUX_SEL`）和极性（`SE_SPI_DEMUX_OUTPUT_INV`，只写正在通信的那个设备的那一位）。外屏的片选高有效，接在控制器自己的脚上时，eSE 通信的时候它也是选中的，会把发给 eSE 的数据当成命令收下。所以装了 eSE：GPIO 43 当普通 GPIO 做外屏的片选（`cs-gpios` 的第一个，`spi-cs-high`），eSE 的片选用一个空着的 GPIO（低有效；哪个脚等模组的引脚定义，§9.2.4），spi10 的引脚状态只要时钟和数据（`qup_spi10_data_clk`，不要 `qup_spi10_cs`）。叠加层现在把外屏接在控制器自己的片选上，不装 eSE 时这样就行；装 eSE 时生成 `cs-gpios` 和这个引脚状态**未实现**。也可以不接 SPI：读卡器经控制器到 eSE，应用经 OMAPI 到不了（问 NXP：主机能不能经 NCI 的 APDU 通道到 eSE，§9.14.5）。

#### 9.14.5 要问厂商的

NXP：

1. SN220 的数据手册、硬件设计指南、天线设计指南、参考原理图要不要 NDA，给不给小公司。
2. 10 台的样品、小批量从哪儿买（NXP 网站：最小订货 7000 颗，交期 39 周）。
3. 固件：Linux 上谁下载（NXP 的驱动、HAL 怎么做），固件文件许不许随镜像分发；没有 DWL_REQ 时怎么进下载。
4. NFCEE：SN220 上 eSE、SIM1、SIM2 的 ID 是不是参考配置里的 `C0`、`80`、`81`；HCI 网络的 NFCEE 要不要先启用；`EVT_TRANSACTION` 是不是经 `RF_NFCEE_ACTION_NTF`（触发 `10`）报给主机（[30](30-nfc.md) §6.4）。
5. 关机、没电刷卡：VBAT 最低多少还能刷；SoC 关机后 VEN 怎么接；SIM 卡的电源由 SN220 接管的接法。
6. eSE 里的系统（JCOP）的版本，ISD 密钥在谁手里，银联、交通联合的 applet 由谁装、经哪个 TSM。
7. 中国：「CFNR」认证是什么；天津的射频设置什么时候开；「China Transit」是交通联合的哪一版。
8. 时钟用晶振还是外面给；CLKREQ 的接法。
9. 主机能不能经控制器（NCI 的 APDU 通道）到 eSE（翻盖不接 SPI 时要）。

Quectel：

1. SG560D 的 SIM 电源能不能经外面的开关（SN220 接管）；有没有给外设的时钟输出；GPIO 89、91、92 引出来没有、什么电平。

硬件设计公司：

1. 两部直板和翻盖的线圈放哪、后盖用什么、多大。
2. 调匹配网络的设备，谁来调。
3. 整机的 NFC 检测（EMVCo L1、NFC Forum、银联、交通联合）谁做、多少钱。

运营商、发卡方：

1. 带 SWP 的 SIM 卡（超级 SIM 卡）的测试卡，数字人民币 SIM 硬钱包的测试卡。

ST、汇顶、紫光青藤（备选）：

1. 有没有 SWP、几路；Linux 驱动开不开源；小批量；资料要不要 NDA；中国交通卡、银联的认证。

这些问题也抄进 62（内部文档）。

#### 9.14.6 镜像和软件

- 板子文件：`qcm6490-ref` 的 `[[part]]`（`kind = "nfc"`，`bus = "i2c"`，`driver = "none"`：主线没有驱动）、`nfc = "nci:/dev/nxp-nci"` 和 `nfc_ese = "spi:/dev/p73"`（2026-12-15；都在 `unverified` 里）；`qcm6490-flip` 的选装 `[[part]]`，不写 `nfc`、`nfc_ese`。驱动编好了也还是 `none`：`sku.py check` 的 `driver` 只认内核树里的源文件（`drivers/….c`），写 `none` 又不能写 `compatible`；树外的 `nxpnfc` 写在 `[[part]]` 的名字和注释里。
- phone-nfcd：NCI 后端启用每块芯片、按厂商起名、路由、交易（[30](30-nfc.md) §6.4）；清单的 `se_reader`（`eSE1` 或 `SIM1`）；写了 `nfc_ese` 时经 `/dev/p73` 给应用开 `eSE1` 的通道、读它的 ARA-M（2026-12-15，**未上真机**；上板子见 [46](46-qcm6490-checklist.md) §11）。
- kario-bsp（wtb-nfcrawnci，2026-12-14 合进去；编好了，**未上真机**；做法见 kario-bsp 的 README「NFC」，板子上怎么查见 [46](46-qcm6490-checklist.md) §11）：
  - 配方 `nxpnfc`（`meta-kario-qcm6490`）：NXP 两个仓库同一个标签 `NFC_AR_00_7E800_17.07.00_OpnSrc`（不是以前写的 `15.0C.00`），各钉一个提交；编出模块 `nfc_i2c`（绑 `nxp,sn-nci`，出 `/dev/nxp-nci`，类名 `nxpnfc`）和 `p73`（`NXPESE_SPIDriver` 的 `ese`，绑 `nxp,p61`，出 `/dev/p73`），`phone-module` 签名，只装在 `kario-qcm6490` 上。kario-bsp 的三个补丁：`/dev/nxp-nci` 建在 I2C 设备底下（nfcd 的 `WakeSource` 才写得到控制器的 `power/wakeup`，[30](30-nfc.md) §8.2）；关节点时不解没拿着的锁；eSE 没有中断脚和复位脚也能探测（SN220 的 eSE 由控制器上电、复位）。
  - 不用改成 gpiod：linux-yocto 6.18 还有 `CONFIG_GPIOLIB_LEGACY`（`of_get_named_gpio` 在它底下），两个驱动原样编得过。
  - 设备树（内核补丁 0006，只改 `qcm6490-kario-ref.dts`）：i2c9 上的 `nfc@28`（`nxp,sn-nci`；中断 GPIO 89 高电平、`wakeup-source`；`nxp,sn-ven-rstn` GPIO 92；不写 `nxp,sn-dwl-req`；CLKREQ 的 GPIO 91 先是带下拉的输入），别名 `i2c9` 让控制器总叫 `9-0028`；spi10 上的 `ese@0`（`nxp,p61`，模式 0，8 MHz，`nxp,nfcc = "9-0028"`）。机型的内核不再编主线的 `nxp-nci`（原来给 PN7150 的；6T 的 `phone-fajita.cfg` 照留）。翻盖的树没改：它的 spi10 是外屏的，NFC 等它的结构（§9.14.4）。
  - phone-nfcd 的单元不用改：驱动探测时就拉高 VEN，nfcd 不用 `NFC_SET_PWR`；内核建的两个节点都是 root 的、0600，kario 的 udev 规则（`60-phone-nfcd.rules`，2026-12-15）把 `/dev/nxp-nci`、eSE 的 `/dev/p73` 和 I2C 设备的 `power/wakeup` 交给 phone-nfcd 的组（0660），nfcd 以自己的用户 phone-nfcd 跑（[17](17-app-sandbox.md) §5.8），单元里没有设备的限制（`DevicePolicy`、`DeviceAllow`、`PrivateDevices`），以前写的「单元给 `/dev/nxp-nci` 的权限」不用做。
  - 还开着的：固件（下一条）；eSE 的 SPI 时钟 8 MHz（NXP 的驱动最多 25 MHz）和 CLKREQ 脚的状态（用晶振时它闲着；用模组的时钟时要另写引脚状态和时钟）是先定的，等原理图（§9.14.3 表的「时钟」一行）。
- 固件：SN220 跑它自己闪存里出厂的固件；NXP 的 HAL 只在版本不同、或控制器停在下载模式时才下载它的固件库（`libsn220u_fw.so`）。带不带这个库、nfcd 要不要会下载，等负责人定（2026-12-14 19:00 问的「SN220 的固件：第一批板子一个也不带？」）；在那以前镜像里没有固件，也不下载。

#### 9.14.7 来源

- NXP：[NFC 钱包的产品页](https://www.nxp.com/products/rfid-nfc/nfc-hf/nfc-enabled-digital-wallet:NFC-ENABLED-DIGITAL-WALLET)（SN220、PN560：接口 UART-ISO7816、HS-UART、SWP、SPI、I²C，CFNR 中国安全认证，China Transit，WLCSP）；[SN220UUK 的订货页](https://www.nxp.com/part/SN220UUK)（最小订货 7000，交期 39 周，2026-12-13 查）；[CCC 认证的新闻](https://www.nxp.com/company/about-nxp/newsroom/NW-NXP-ACCELERATES-DIGITAL-CAR)（2024-07）和 CCC 的[转载](https://carconnectivity.org/nxp-bmw-lead-drive-for-car-connectivity-consortium-certification/)（2021 年起供货，手机、穿戴上大量用）。
- NXP 的开源代码：[`NXPNFC_I2CDriver`](https://github.com/NXPNFCProject/NXPNFC_I2CDriver)（标签 `NFC_AR_00_7E800_17.07.00_OpnSrc`，kario-bsp 的配方用的：`/dev/nxp-nci`，类名 `nxpnfc`，`nxp,sn-irq`、`nxp,sn-ven-rstn`、`nxp,sn-dwl-req`，「SN220 不要下载脚」，中断 `IRQF_TRIGGER_HIGH`）；[`NXPESE_SPIDriver`](https://github.com/NXPNFCProject/NXPESE_SPIDriver)（P73 的 eSE，`/dev/p73`，`nxp,nfcc`）；[`NXPNFC_Reference`](https://github.com/NXPNFCProject/NXPNFC_Reference) 和 [`NFC_NCIHAL_Nfc`](https://github.com/NXPNFCProject/NFC_NCIHAL_Nfc)（每个版本支持的芯片，SN220 都在；参考配置 `libnfc-nxp.conf`：eSE `C0`、UICC1 `80`、UICC2 `81`，`DEVICE_HOST_ALLOW_LIST={02, 80, 81, C0}`，`NXP_DUAL_UICC_ENABLE=0x01`）。
- 用 `nxp,sn-nci` 的设备树：LineageOS 的 [ASUS sm8350 改动](https://review.lineageos.org/c/LineageOS/android_kernel_asus_sm8350/+/428036)（2025-03）；高通自己发的同一个驱动的变体用 `qcom,sn-nci`、`/dev/nq-nci`（[LineageOS 的 sm8250 内核](https://review.lineageos.org/c/LineageOS/android_kernel_qcom_sm8250/+/512160)），参考机不用它。
- ST：[ST54L 的产品页](https://www.st.com/en/secure-mcus/st54l.html)、[数据简介 DB5049](https://www.st.com/resource/en/data_brief/st54l.pdf)（NCI 2.1，三路 SWP，最快 1.695 Mbit/s，WLCSP90，电池 2.4–5.1 V，I/O 1.2 V、1.8 V），[新闻](https://newsroom.st.com/media-center/press-item.html/n4584.html)（2023-11，Thales 的系统）。
- 汇顶：[GSN22](https://www.goodix.com/zh/product/nfc_products/nfc_ese)；紫光青藤 THN31：[ITMA 的新闻](https://itma.org/cn/news/99)（2026-04）；复旦微：[NFC 控制芯片](https://www.fmsh.com/c189034f-7f93-8cee-a99c-1f72cd7508d1/)。
- 规范：ETSI TS 102 613（SWP）、ETSI TS 102 622（HCI，`EVT_TRANSACTION`）、NFC Forum 的 NCI 2.0（只给会员，[30](30-nfc.md) §8.2）、ISO/IEC 7816-6（厂商码）。
- SoC 的脚：主线的 `arch/arm64/boot/dts/qcom/kodiak.dtsi`（spi10 的脚）、`qcm6490-fairphone-fp5.dts`（Fairphone 5 用了哪些 GPIO）、`drivers/pinctrl/qcom/pinctrl-sc7280.c` 的 `sc7280_pdc_map`。
