# QCM6490 参考机：第一块板子的真机待验证清单

> 给连着第一块 QCM6490 板子（Quectel SG560D-CE 模组的样品，熔丝没烧，[24](24-sku-framework.md) §9）的电脑上的人或 agent。三部参考机（九宫格 `ref-t9-qcm6490-4g`、全键盘 `ref-qwerty-qcm6490-4g`、翻盖 `ref-flip-qcm6490-4g`）里，别的文档标着 **未上真机**、**未验证**、**未核实**、要板子才答得了的事，按第一块板子起来的次序排：调试串口和模组原来的引导程序、Kario 的 ABL、内核、屏和键盘、基带、声卡、QTEE、充电、挂起、NFC、工厂包。每项写跑什么、应该看到什么、证据存成哪个文件、结果记到哪、不要做什么。系统第一次起来以后的第一步是板子探针 `phone-boardprobe`（§1.5，2026-12-18）：一次跑完，每个部件答 PASS、FAIL 或 MISSING，再照它的答案一节节看。2026-12-14 照这棵树的文档和 kario-bsp 2026-12-13 的版本（后来发布了，这棵树 2026-12-19 起钉在 pin-4d202cb）写的；还没有板子，**没有一项跑过**，「应该」写的是文档预计的，不是结果。一加 6T 的清单在 [47](47-6t-checklist-part1.md)、[45](45-6t-checklist.md)。

## 1. 先读：要什么、怎么跑、记在哪、不要做什么

### 1.1 要的东西

- 板子：SG560D-CE 的样品贴在底板上（九宫格、全键盘共用板子文件 `qcm6490-ref`，翻盖是 `qcm6490-flip`）。板子文件的 `dtb` 2026-12-16 起是底板自己的树（钉的 kario-bsp 里的初稿 `qcm6490-kario-ref.dtb`、`qcm6490-kario-flip.dtb`，SKU 的叠加层合进去；以前是 Fairphone 5 的 `qcm6490-fairphone-fp5.dtb`），这棵树还没对着原理图核过（[24](24-sku-framework.md) §9.12）；树里的稳压器和电压照高通 IDP 和 Fairphone 5 的写，不是照底板的原理图。所以那棵树对着原理图核过以前，不给底板上电跑这份镜像（kario-bsp 的机型文件也这样写；[24](24-sku-framework.md) §9.7 第 4 步）。
- Quectel 的资料：硬件设计手册（调试串口在哪几个脚、什么电平；存储是 UFS，产品目录写了，[24](24-sku-framework.md) §9.2.2）、`partition.xml`、EDL 用的 firehose 引导程序（`prog_firehose_*.elf`）和读写分区的工具、按模组签名的固件（[24](24-sku-framework.md) §9.7 第 1 步）。
- 固件：开源的镜像缺七个按模组签名的文件（基带、ADSP、CDSP、WPSS、IPA、GPU 的 zap、Venus，[24](24-sku-framework.md) §9.12 里 `phone-fwcheck` 的清单），私有层的 `PHONE_QCM6490_FIRMWARE` **未实现**。没有 ADSP 的就没有电量、充电器和声音，没有基带的就没有电话，没有 WPSS 的就没有 Wi-Fi。先用一个自己的、不进 git 的层把 Quectel 给的文件装进 `/lib/firmware/qcom/qcm6490/kario-ref/`；没有固件时 §6、§7、§9 记「缺固件，没跑」，不算失败。
- 镜像：试机镜像（机型默认 `PHONE_BRINGUP=1`）：USB 控制台和 SSH（`ssh root@172.16.42.1`，root 没有密码，[39](39-oneplus-6t.md) §7），调试串口上也有登录。`kario-qcm6490` 机型在这棵树钉的 kario-bsp 里（2026-12-16 的 pin-21a0a4f 起就有，现在钉 pin-4d202cb），构建不用另给 kario-bsp 的检出（[24](24-sku-framework.md) §9.12）。构建在构建机上做，`make sku` 先跑 `yocto-build`，再把要刷的收进 `build/sku/<SKU>/firmware/`（`boot.img`、`super.img`、`vbmeta.img`、`vbmeta_system.img`、`sku.dtb`、没签的 `abl-unsigned.elf`）：

```
make sku WORK=$HOME/yocto/qcm6490-work SKU=ref-t9-qcm6490-4g KARIO_BSP=<有 kario-qcm6490 的 kario-bsp 检出> KASEXTRA=yocto/kas/local-bsp.yml
```

- 钥匙：「测试钥匙」是这个构建目录的开发钥匙（`<WORK>/ota-keys/`，`yocto/ota-keys.sh` 生成）：`vbmeta` 用它的 `avb` 签，abl-kario 把 `avb.pub.pem` 编进 ABL（kario-bsp 的 `abl-pubkey.py`），`vbmeta_system` 用 `avb-system` 签，内核模块用它签。换一个构建目录就是换一套钥匙。
- 没有给这块板子的刷机脚本（`fajita-flash.sh` 只认 6T）和测试套件（`tools/phone-chroot/kario-phone.sh --sku` 只认 `oneplus-fajita-t9`、`oneplus-enchilada-t9`、`xiaomi-mido-t9`，用在参考机上**未验证**）：下面都是手动的 `fastboot` 和 `ssh` 命令。

### 1.2 怎么跑、证据放哪

两条路：调试串口（`ttyMSM0`，115200，§2.1），和 USB 线上的 SSH（`ssh root@172.16.42.1`，系统起来以后）。屏上的 Shell 是 `phone-display.service`（日志 `journalctl -u phone-display`），服务各是各的单元（`phone-displayd`、`phone-audiod`、`phone-telephonyd`、`phone-keystored`……）。

每次一个结果目录，放在仓库的 `build/` 里或仓库外，不提交；下面每项写的「证据」是这个目录里的文件名：

```
R=build/phone/<SKU>/results/<日期>
mkdir -p $R
ssh root@172.16.42.1 '<命令>' > $R/<证据文件> 2>&1
```

串口的日志用 `picocom -b 115200 --logfile $R/<证据文件> /dev/ttyUSB0`（或 `screen`、`minicom` 的记录）。照片和视频也放这里，不拍模组的标签（上面有 IMEI 和序列号）。

### 1.3 记结果

- 在每项点名的那一句里，把 **未上真机**（或 **未验证**、**未核实**）换成结果：`<SKU> 的样板上 ✓（日期）`、量到的数，或者 `<SKU> 的样板上 ✗：现象`；6T 和 QEMU 的状态照留。中文和 `docs/en/` 的英文一起改（`scripts/docs-en-check.py`）。这份清单里的项跑过了，也在这一项里写一句结果和日期。
- 写数和现象，不贴原始日志；不写序列号、IMEI、ICCID、IMSI、手机号、蓝牙和 Wi-Fi 的 MAC 地址，要提到时写 `<序列号>` 一类的占位。
- 板子文件的 `unverified`：核实了的值从那块板子的文件里删（[24](24-sku-framework.md) §9.7 第 7 步）；模组上的值（`partitions.part`、`firmware.files`、`watchdog.*`、`rtc.offset`）核实一次，`qcm6490-ref` 和 `qcm6490-flip` 两个文件都删，底板的值（`wiring.*`、`audio`、`backlight`、`input.lid`……）只删核实了的那块的。
- 量出来的耗时、电流交给负责人记进内部的验证基线，公开的文档里只改它们说过的那几句。

### 1.4 不要做的（每一节另有自己的）

- 底板的树没对着原理图核过以前不上电（§1.1）。
- 备份（§2.3）做完、另拷一份以前，不往模组写任何东西：不 `fastboot flash`、不 `erase`、不经 EDL 写。
- 不碰 `persist`、`modemst1`、`modemst2`、`fsg`、`fsc`、`devinfo`、`frp`、`ddr`、`cdt`（[43](43-phone-partitions.md) §8.5 表里 `efs`、`misc` 那几行）：不擦、不刷、不 `dd` 写；它们真坏了时只写回 §2.3 的备份。这个机型的 rmtfs 是可写的（kario-bsp 的 `phone-qcom-rmtfs-writable`）：基带像在安卓上一样自己写 `modemst1`、`modemst2`，所以第一次带基带固件开机以前就要有备份。
- 不烧熔丝：Quectel 或高通的工具里烧 OEM 公钥哈希、打开安全启动、关掉调试口的那一步（[43](43-phone-partitions.md) §8.6 表的第一行）。样板要的就是熔丝没烧的，烧了以后 XBL 只认那把钥匙签的 ABL。
- 不跑 `rpmb_client`，不给 RPMB 灌钥匙（灌了改不了，§8.4）；不跑 meta-qcom 的 `mount-tee-partition`（它会格式化 `persist`）。
- 不在「允许 OEM 解锁」关着时上锁，也不在确认 EDL 写得回 `abl` 以前上锁（§3.3）。
- 不拨紧急号码（112、110、119、120）来试；SIM 卡的 PIN 码最多故意输错一次。
- 不把备份、固件、TA、钥匙、结果放进仓库；装了固件的镜像不给别人。测试钥匙只用在样板上，产品的钥匙（HSM 里的）不拿来签试机镜像。

### 1.5 第一步：`phone-boardprobe` 一次看出哪些在

Kario 第一次起来（§3.2）以后、从 §4 起一项项试以前，先跑一遍板子探针 `phone-boardprobe`。它照这部 SKU 的计划查运行中的板子；计划是 `/usr/share/phone/boardprobe.json`，`tools/sku.py boardprobe <SKU>` 从板子文件（`sku/boards/qcm6490-*.toml`）、屏和键盘的文件、叠加层写出来（[24](24-sku-framework.md) §3）。查的是：设备树的节点在不在、驱动绑上没有，I2C 上的芯片（键盘的 TCA8418、传感器、NFC 的 SN220）答不答，屏、键盘、基带、声卡、USB、电池和充电器、RTC、看门狗、UFS（连同它的时钟漏不漏）、唤醒源，最后挂起 5 秒再醒。每项答 PASS（在，查的那件事也对）、FAIL（在，但没绑驱动、停着或者值不对）、MISSING（根本没有：没节点、没设备、没文件）或 SKIP（这块板子上没什么可查，或者没让查），后面跟着它读到的证据。探针只在试机镜像里（`phone-fw-boardprobe`、`phone-sku-boardprobe` 两个包；产品镜像不装，`tools/productcheck.py` 拒绝），要 root。

- 跑：挂起会断开 USB 线上的 SSH（试机镜像的 `phone-bringup-awake` 就为这个不让它睡；它的锁拿着时探针不挂起，那一项 SKIP），所以整遍在调试串口上跑，结果写进 `/run`，再经 SSH 拿回来。不挂起的几项随时可以在 USB 线上的 SSH 里跑（`--no-suspend`）。按键模式另跑一次，每个键按一次：

```
# 调试串口上
mount -t debugfs none /sys/kernel/debug
systemctl stop phone-bringup-awake
phone-boardprobe --json > /run/boardprobe.json 2> /run/boardprobe.txt; echo $?
systemctl start phone-bringup-awake
# 电脑上
ssh root@172.16.42.1 cat /run/boardprobe.json > $R/boardprobe.json
ssh root@172.16.42.1 cat /run/boardprobe.txt > $R/boardprobe.txt
ssh root@172.16.42.1 'phone-boardprobe keys --timeout 2m' > $R/boardprobe-keys.txt
# 不挂起的，随时
ssh root@172.16.42.1 'phone-boardprobe --no-suspend --json' > $R/boardprobe-nosuspend.json 2> $R/boardprobe-nosuspend.txt
```

- 应该看到：整遍十几秒（RTC 等 1.1 秒，UFS 读 5 次，挂起 5 秒）。`boardprobe.txt` 按节给人看；`boardprobe.json` 给报告，`phone-boardprobe --show $R/boardprobe.json` 再打成文字。退出码：没有 FAIL 和 MISSING 是 0，有是 1，参数或计划不对是 2。`--no-ask` 不在 I2C 上问芯片，`--skip 'dsp.*,modem.qmi'` 让那几项不查也不碰，`--suspend-for 10s` 睡久一点。按键模式下探针抓住按键的输入设备（屏上的 Shell 这时收不到键，电源键也不让它睡），每个键答从哪个输入设备来、TCA8418 的行和列；没按到的 MISSING，板子文件里没有的键码 FAIL（`keys.other`）。没挂 debugfs 时 `dt.deferred` 和 `storage.clocks` 是 SKIP。
- 证据：`$R/boardprobe.json`、`$R/boardprobe.txt`、`$R/boardprobe-keys.txt`。
- 记到：每项的结果记到下表列的那一节的「记到」处（§1.3），探针的 JSON 不进仓库；探针自己对不对，记在这一节末尾的状态里。
- 不要：在别人用着板子时跑整遍（它挂起一次）；只凭探针删板子文件的 `unverified`（PASS 项后面的「confirms the board file's unverified …」只说这一项印证了哪些值，比如 `backlight` 有设备不等于背光的电压对，照各节核实了再删）。

| 项 | 查什么 | 节 |
|---|---|---|
| `dt.tree`、`dt.overlay`、`dt.firmware`、`dt.deferred` | 运行的树是这块板子的、SKU 的叠加层的标签在、每个协处理器的 `firmware-name` 和 `/lib/firmware` 里的文件对得上、没有等着别人的设备 | §1.1、§4.1 |
| `part.*` | 板子文件的每个部件有节点、绑了驱动 | 各节 |
| `i2c.*` | I2C 上的芯片（键盘、传感器、NFC）：按总线和地址找节点，client 绑了驱动；树里没有节点或者没驱动时，到那个地址上问芯片 | §5.2、§11.1 |
| `pmic` | SPMI 上的 PMIC 都绑了（这颗 SoC 的 PMIC 不在 I2C 上） | §9.1 |
| `display.*` | 屏的节点和驱动，DRM 连接器连着、有屏的分辨率，背光；翻盖的外屏 | §5.1、§5.4 |
| `keys.*`、`key.*` | 键盘的输入设备报告矩阵的每个键，每个要按的键有输入设备报告，合盖开关；按键模式下每个键按一次 | §5.2、§5.4 |
| `modem.*` | 基带的 remoteproc 在跑，QRTR 上有 ModemManager 要的 QMI 服务（WDS、DMS、NAS、WMS、VOICE、UIM），DMS 答得出固件版本 | §6.1 |
| `dsp.*` | ADSP、CDSP、WPSS 的 remoteproc 在跑 | §7.1、§9.1 |
| `audio.*` | 声卡、PCM，板子和 UCM 设的混音控件都在 | §7.1、§7.2 |
| `usb.*` | 设备控制器和 UDC，PHY，能当主机（角色切换） | §1.2、§9.2 |
| `power.*` | 电池和充电器的电源，pmic_glink 的客户端绑了 | §9.1 |
| `rtc` | RTC 在走、有唤醒闹钟（`wakealarm`） | §9.2、§10.2 |
| `watchdog` | 硬件看门狗按 systemd 的超时开着 | §4.4 |
| `storage`、`storage.clocks` | UFS 主机绑了、有盘；读 5 次以后 UFS 的时钟和晶振的 enable 计数回到原样（6T 上那个漏，[39](39-oneplus-6t.md) §16.16） | §4.1、§10.1 |
| `nfc`、`nfc.ese` | NFC 的设备文件，eSE 的 SPI 设备 | §11.1、§11.4 |
| `led.*`、`sensor.light` | 灯，光线传感器在 IIO 上 | §5.1、§5.2 |
| `suspend.wakeup` | RTC、电源键、键盘、合盖开关能唤醒 | §10.2 |
| `suspend.cycle` | RTC 叫醒的一次挂起：睡了多久，`suspend_stats`，唤醒的中断，`qcom_stats` 里 AOSS 和 CX 的次数 | §10.1 |
| `keys.other` | 按键模式下没有板子文件以外的键码 | §5.2 |

MISSING 或 FAIL 后面写着「a chip answers at 0x28 on i2c-9: it is there」的，是芯片在，缺的是树里的节点（MISSING）或者驱动（FAIL，比如模块没加载）：去补树或者内核，不是板子坏了；写着「nothing answers」的，才去看它的电源、复位和焊接。SN220 的驱动是 kario-bsp 的树外模块（`nfc_i2c`，§11.1）：模块没加载时 `i2c.nfc` 答 FAIL，证据里有 `9-0028 (no driver)` 和芯片答不答。翻盖的板子文件也列了 SN220，它的树却还没有 NFC 的节点（§11），所以翻盖上 `i2c.nfc` 眼下总是 MISSING，证据里的问答说 SN220 焊了没有。

状态：探针本身 **未上真机**。只在假板子上跑过：`boardprobe` 包的测试和用户态 QEMU 上 arm64 的 `phone-boardprobe --fake --sku <SKU>`，假的 sysfs 和设备树照三部参考机（两个板子文件）和 6T 的计划做，每个部件一个个弄坏时的答案也在测试里。真板子上的名字和路径（TCA8418 的输入设备名、`qcom_stats` 的文件、UFS 的时钟名、pmic_glink 的辅助设备）以第一次跑的为准，对不上的改探针（`boardprobe/`），不改板子文件。

模拟器上（2026-12-19 加，QEMU **还没跑过**）：自测用例「板子探针在开发镜像上」（[13](13-prototype.md)，`#part dev`）在开发镜像上以 root 跑 `phone-boardprobe --json --no-suspend`，对着真的内核、sysfs 和 QEMU 的设备树，要没有 FAIL 和 MISSING；下一次发布链的 `make yocto-selftest`（`qemu-t9`，还有 `SKU=qemu-flip`、全键盘和 GKI 内核的那几趟）第一次跑。模拟器不挂起（RTC 叫得醒它，恢复却卡在 QEMU 的 xHCI 上，[28](28-battery.md) §5.3），`suspend.cycle` 在虚拟的板子上答 SKIP 并写明原因，不带挂起的这一遍就是全部。为它改的，都在探针和计划生成器里，没改用例：QEMU 的 USB 键盘（`QEMU QEMU USB Keyboard`，xHCI 上的 hid-generic）报 PC 的键码，计划原来要的是九宫格的 `KEY_NUMERIC_*`（512–523），`keys.codes` 会 MISSING；键盘是 `usb` 的 SKU，计划改要 `sku/keys.toml` 的 `[pc]`（数字行，`*` 是小键盘的 `KEY_KPASTERISK`，`#` 是按着 Shift 的 3，和 phone-paint 在 US 布局下读的一样，`tools/sku_test.py` 核对），探针认按着 Shift 的键。`qemu-flip` 的外屏：QEMU 的设备树没有 `sku_outer` 标签，`display.outer` 会 MISSING；虚拟的板子上按 DRM 驱动和连接器的首选分辨率找（phone-paint 也这样找）；驱动绑在卡的设备上，或绑在它下面一层的设备上（6.18 的 virtio-gpu 把卡挂在 PCI 设备上，驱动绑的是它下面的 virtio 设备；5.10 挂在 virtio 设备上）。`qemu-flip` 的盖子是自测的 `lid` 步骤用 uinput 做的，用例跑到它之前没有，计划不再列虚拟板子的盖子。TCG 上 1.1 秒的睡眠会睡好几秒，`rtc` 按实际睡了多久判断走没走。假板子的虚拟板子照 QEMU 的设备做（PCI 上的 virtio、i6300ESB、pl031、两个 virtio-gpu）。

## 2. 调试串口和模组原来的引导程序

### 2.1 调试串口

- 跑：照 Quectel 的手册把 USB 转串口接到模组的调试串口（Fairphone 5 的树和底板的树里都是 `uart5`，GPIO 22、23，`serial0`；内核里是 `ttyMSM0`），115200 8N1。先量电平（模组的 GPIO 一般是 1.8 V，**未核实**），用同样电平的转接板。从上电开始一直录（§1.2），先录 Quectel 原来的系统开机一次，再录 Kario 的镜像（§3.2 以后）每次开机。
- 应该：Quectel 原来的系统开机时串口上有字（接对了）；Kario 的镜像上：XBL 和 ABL 的行（高通的引导链打不打在这个口上**未核实**），内核从第一行起（启动镜像的命令行里有 `console=ttyMSM0,115200`，机型的 `PHONE_ABBOOT_CMDLINE`），initramfs 和 systemd 的行，最后 `ttyMSM0` 上的登录提示（只有试机镜像有，机型的 `SERIAL_CONSOLES`），root 不要密码。
- 证据：`uart-vendor.log`（Quectel 的系统）、`uart-boot.log`（Kario 的镜像，以后每步一个 `uart-<步骤>.log`）。
- 记到：[24](24-sku-framework.md) §9.12 末尾「**未上真机**：没有板子」那一句写上起到了哪一步；[24](24-sku-framework.md) §9.7 第 2 步（引导主线内核，**未验证**）。
- 不要：拿用户镜像（`make product`，`PHONE_BRINGUP=0`）查串口：它没有串口登录，没有提示不是坏了；把 3.3 V 的转接板直接接到 1.8 V 的脚上。

### 2.2 模组出厂的状态：熔丝、槽和分区表

- 跑：起 Quectel 原来的系统（样品出厂时装的，**未核实**是不是安卓），照 Quectel 的资料进它的 fastboot（怎么进**未核实**）。`fastboot getvar all`（它的 ABL 不认 `all` 时逐个：`secure`、`unlocked`、`current-slot`、`slot-count`、`version-bootloader`、`product`）；板子文件的每个分区（`python3 tools/sku.py partitions qcm6490-ref` 列的名字）和 `xbl`、`abl`、`devinfo`、`frp`、`misc`、`persist` 各一个 `getvar partition-size:<名字>`。电脑上 `python3 tools/sku.py check --partition-xml qcm6490-ref <Quectel 的 partition.xml>`（翻盖用 `qcm6490-flip`）。
- 应该：`secure: no`（熔丝没烧）；`slot-count: 2`；板子文件的每个分区都在、A/B 两半都在、写了大小的一样大；`sku.py check` 没有错。
- 证据：`vendor-fastboot.txt`（去掉 `serialno` 那一行）、`partition-check.txt`。
- 记到：[24](24-sku-framework.md) §9.7 第 2 步（Quectel 的 ABL 要不要签名、能不能解锁，**未验证**）；[43](43-phone-partitions.md) §8.8.3（`partition.xml`、UFS 的 LUN 布局，**未核实**）和 [43](43-phone-partitions.md) §8.8.5 第 7 条（模组的熔丝）；[24](24-sku-framework.md) §9.11 表「bootloader 和分区表」一行（厂商的几行**未核实**）；板子文件的 `unverified` 删 `partitions.part`。是 `secure: yes` 就停在这里告诉负责人：XBL 只认烧进去的那把钥匙签的 ABL，§3 以后都走不了。
- 不要：在 Quectel 的 ABL 上 `fastboot flashing unlock`、`flashing unlock_critical`、`oem` 命令、`erase`、`flash`；这一步只读。

### 2.3 备份

- 跑：经 EDL 用 Quectel 的 firehose 引导程序和工具读回（怎么进 EDL、用哪个工具读**未核实**，先问 Quectel）：每个 LUN 的 GPT；两个槽的引导链和固件分区（`xbl`、`xbl_config`、`tz`、`hyp`、`aop`、`devcfg`、`abl`、`modem`、`dsp`、`bluetooth`……，照 `partition.xml`）；`persist`、`modemst1`、`modemst2`、`fsg`、`fsc`、`devinfo`、`frp`、`misc`、`ddr`、`cdt`。`super`、`userdata` 不用。放在仓库外（`~/kario-qcm6490-backup/<样板的编号>/`），`sha256sum * > SHA256SUMS`，另拷一份到别的盘。
- 应该：每个文件和它的分区一样大；隔一会儿再读一次 `persist`、`modemst1`，哈希不变。
- 证据：`backup.txt`：分区名、大小、哈希（不写序列号）。
- 记到：这是前提，没有要改的句子；它护着的是 [43](43-phone-partitions.md) §8.5 表里 `efs`、`misc` 那几行（IMEI、射频校准、解锁状态，只有基带、bootloader 和产线写）。
- 不要：只留一份；把备份放进 `build/` 或仓库；用读的工具「下载」（写）任何东西。

## 3. Kario 的 ABL：fastboot、A/B 槽、AVB（测试钥匙）

### 3.1 第一次起 Kario 的 ABL

- 跑：熔丝没烧的板子上高通的测试签名就够（[43](43-phone-partitions.md) §8.8.1），把 `abl-unsigned.elf` 签成 XBL 认的样子（用内部 `kario-oemsign` 的测试钥匙还是 Quectel 的工具**未核实**）。先只写一个槽，而且只在两个槽的其余固件一样时（比 §2.3 里 `xbl_a`、`xbl_b`、`tz_a`、`tz_b`……的哈希）：Quectel 的 ABL 允许时 `fastboot flash abl_b <签好的 abl>`、`fastboot --set-active=b`，不允许就经 EDL 只写 `abl_b`、设 b 为活动槽（**未核实**）。串口录着重启，开机时按住音量加进 Kario 的 fastboot（§5.3），`fastboot getvar kario-shipped`、`getvar version-bootloader`、`getvar unlocked`、`getvar current-slot`。
- 应该：XBL 加载了它（串口上的错误是什么样子**未核实**）；`getvar kario-shipped` 有回答（只有 Kario 的 ABL 认这个变量），是 `no`（`misc` 里还没有 Kario 的那一块）；`unlocked` 是 `devinfo` 原来的状态（Quectel 的样品解没解锁**未核实**）。
- 证据：`abl-first.log`（串口）、`abl-getvar.txt`。
- 记到：[43](43-phone-partitions.md) §8.8.4 表「ABL 编得出来」一行（要板子才知道的：它在模组上起得了主线内核）、[43](43-phone-partitions.md) §8.8.1 表 ABL 一行（**未实现**）；[24](24-sku-framework.md) §9.7 第 2 步（模组的 XBL 肯不肯加载我们签的 ABL）。
- 不要：两个槽的 `abl` 一起写；XBL 不加载时换别的签法以前，先把 `abl_b` 写回备份、活动槽设回 a，确认 Quectel 的系统照样起来。

### 3.2 解锁着刷这份镜像、第一次开机和出厂标记

- 跑：Kario 的 ABL 解锁着时（`getvar unlocked: yes`；锁着就先走 §3.3 的解锁）：`fastboot flash boot_b boot.img`、`flash vbmeta_b vbmeta.img`、`flash vbmeta_system_b vbmeta_system.img`、`flash super super.img`（`build/sku/<SKU>/firmware/` 里的；名字照 `tools/sku.py partitions qcm6490-ref`，每个写之前 `getvar partition-size:<名字>` 量一下），`fastboot --set-active=b`、`fastboot reboot`，串口录着。起来以后 `cat /proc/cmdline`，`journalctl -b | grep -i factory`，`fastboot getvar slot-successful:b`（重启进 fastboot 后）。然后 `fastboot oem kario-ship`、`getvar kario-shipped`，再开机，再看 `/proc/cmdline`。
- 应该：橙色警告，等 10 秒（解锁着）。第一次开机是工厂模式：命令行有 `kario.factory=1`（`misc` 里没有出厂标记），屏上只有工厂测试的画面（[31](31-lock-and-biometrics.md) §13.4）；工厂画面起来以后这个槽标成好的（`slot-successful:b` 是 `yes`，[43](43-phone-partitions.md) §8.2）。`oem kario-ship` 以后 `kario-shipped: yes`，命令行没有 `kario.factory=1`，Shell 正常起来。§4 以后的项都在写了出厂标记的开机上做。
- 证据：`first-boot.log`（串口）、`cmdline.txt`（两次开机的 `/proc/cmdline`）。
- 记到：[43](43-phone-partitions.md) §8.2 表「工厂、救援的开机」一行（ABL 的**未实现**）、[43](43-phone-partitions.md) §8.6 表「出厂标记」一行（**未实现**）；[43](43-phone-partitions.md) §8.8.4 表「动态分区」一行（要板子才知道的：板子上照样）。
- 不要：写 Kario 的表里没有的分区（`dtbo`、`recovery`、`vendor_boot`，[43](43-phone-partitions.md) §8.5）；拿这块板子在工厂模式里去领真的设备证书（§12.3）。

### 3.3 fastboot 的规矩：锁着和解锁着

- 跑：解锁着试 `fastboot getvar all`、`fastboot oem device-info`、`fastboot flashing unlock_critical`。系统里打开「设置 › 更多设置 › 开发者选项 › 允许 OEM 解锁」（[43](43-phone-partitions.md) §8.2 表「解锁的规矩」），回 fastboot：`fastboot flashing lock`。锁着逐个试：`getvar unlocked`、`getvar all`、`flash boot_b boot.img`、`erase misc`、`boot boot.img`、`set_active a`、`oem device-info`、`flashing get_unlock_ability`；开机，关掉「允许 OEM 解锁」，回 fastboot 试 `flashing unlock`；再打开它，试 `flashing unlock`（手机上按键确认）。每条的回答存下来。
- 应该：照规矩模块（`boot/policy` 的 `kbp_fastboot`）：锁着只答这些 `getvar`：`version`、`version-bootloader`、`version-baseband`、`product`、`serialno`、`secure`、`unlocked`、`current-slot`、`slot-count`、`slot-successful:*`、`slot-unbootable:*`、`slot-retry-count:*`、`has-slot:*`、`kario-shipped`；锁着、解锁着都认 `reboot`、`reboot-bootloader`、`flashing get_unlock_ability`、`oem kario-ship`；锁着别的都回 `the device is locked`；开关关着时 `flashing unlock` 回 `unlocking is not allowed (Settings, Developer mode, Allow OEM unlocking)`；解锁着不认的（`oem device-info`、`flashing unlock_critical`）回 `unknown command`。锁上、解锁都先清 `userdata`，`state` 留着；清不掉时锁的状态不变。
- 证据：`fastboot-rules.txt`（去掉 `serialno` 的回答）。
- 记到：[43](43-phone-partitions.md) §8.2 表「fastboot」「解锁的规矩」两行；[43](43-phone-partitions.md) §8.8.4 表「fastboot，锁着和解锁着」「「允许 OEM 解锁」」两行（要板子才知道的：ABL 在 USB 上一样、读得到 `frp` 的那一位）。
- 不要：在「允许 OEM 解锁」关着时上锁，或者在确认 EDL 写得回 `abl`、`devinfo`（§2.3 的备份）以前上锁：锁着又起不来系统时只有 EDL 救得回来。

### 3.4 A/B 槽：选槽、数次数、退回

- 跑：`fastboot getvar current-slot`，两个槽各自的 `slot-successful:`、`slot-retry-count:`、`slot-unbootable:`；系统里 `phone-abslot slots`、`cat /var/lib/slots/boot`。坏槽：解锁着 `fastboot erase boot_a`、`fastboot --set-active=a`、重启，串口录着，数 ABL 试了几次 a、什么时候换回 b；然后把 `boot_a` 写回（`flash boot_a boot.img`）。再照 [47](47-6t-checklist-part1.md) §14.13 装一次更新包（RAUC 写另一个槽、换过去、标好）。
- 应该：槽在 `boot_a/b` 的 GPT 属性里（`slots = "abl"`，RAUC 用 `rauc-abl`）：新写的槽在试用（`successful: no`，有次数），起来、健康检查过了才标好；ABL 认出 a 起不来，换到标好的 b（[43](43-phone-partitions.md) §3.3；是马上标 `unbootable` 还是先扣完次数，记下来）；`phone-abslot` 读到的和 fastboot 说的一样；更新以后起的是新槽，标好以后才提回滚号（§3.5）。
- 证据：`slots.txt`（每一步的 `getvar` 和 `phone-abslot slots`）、`uart-slots.log`。
- 记到：[43](43-phone-partitions.md) §8.8.4 表「选槽、数次数、退回」一行（要板子才知道的：ABL 真的这样做）、[43](43-phone-partitions.md) §8.3 表「新系统起不来时回去」一行；[43](43-phone-partitions.md) §3.3（ABL 照这样换槽**未核实**，**未上真机**）。
- 不要：两个槽一起弄坏；没确认开机按住音量加进得去 fastboot（§5.3）以前把活动槽设到坏的那个上。

### 3.5 AVB：测试钥匙下的颜色和回滚号

- 跑：先在电脑上认钥匙：`python3 scripts/abl_check.py --built <有 LinuxLoader.efi 的目录> --key <WORK>/ota-keys/avb.pub.pem`（kario-bsp 的脚本）。锁着（§3.3）开机：`cat /proc/cmdline`、`dmesg | grep phone-initramfs`、`journalctl -b -u phone-keystored | grep 'boot state'`。解锁着开机一次。别的钥匙：解锁着写一份另一个构建目录（另一个 `WORK`，另一套 `ota-keys`）的 `vbmeta`，上锁，开机。回滚号：版本号高的一次构建起来、标好，解锁着写回版本号低的那份，上锁，开机（版本号就是回滚号，[43](43-phone-partitions.md) §7.1）。可选：经 EDL 把 `devinfo` 写回 §2.3 的备份，再看存着的回滚号还在不在。
- 应该：锁着、这次构建的钥匙：绿色，不停，命令行有 `androidboot.verifiedbootstate=green` 和 `androidboot.vbmeta.digest=<hex>`，initramfs 打 `phone-initramfs: slot <槽>: vbmeta signed with Kario's AVB key, rollback index …`，keystored 打 `boot state: verified-boot:green;vbmeta=<hex>`；解锁着：橙色，警告等 10 秒，keystored 打 `boot state: unlocked`，第一次还有 `every app key erased`（照「设置 › 解锁设备」的解锁做，[45](45-6t-checklist.md) §14.74）；别的钥匙签的：红色，等 30 秒关机，不起内核；版本号低的：拒绝。回滚号存在哪：`VBRwDeviceState` 底下是 RPMB 还是 `devinfo`（[43](43-phone-partitions.md) §8.8.1 下面写的，板子上要查的第一件）。
- 证据：`avb.txt`（每种情况的颜色、命令行里的 `androidboot.*`，`uart-avb-<情况>.log`）。
- 记到：[43](43-phone-partitions.md) §8.2 表「AVB 认 Kario 的钥匙」一行；[43](43-phone-partitions.md) §8.8.4 表「验证链」「回滚号存在哪」两行（要板子才知道的：ABL 照样拒、照样给颜色；`VBRwDeviceState` 底下是不是 RPMB，经 EDL 重写以后还在不在）。
- 不要：拿产品的钥匙签试机镜像；把测试钥匙的 ABL 留在以后要烧熔丝的板子上；红色时反复按电源键开机（每次都等 30 秒关机）。

## 4. 内核和 `phone-kernel.inc` 的契约

### 4.1 起来的是哪个内核、哪棵树、哪种存储

- 跑：`uname -r`；`cat /proc/cmdline`；`tr '\0' '\n' < /proc/device-tree/model`；`tr '\0' ' ' < /proc/device-tree/compatible`；`findmnt /`；`dmsetup ls`；`ls /sys/bus/platform/drivers/ | grep -i -e ufs -e sdhci`；`dmesg | grep -i -e 'Machine model' -e ufs -e mmc`；`journalctl -b -k -p warning`。
- 应该：`6.18.54-yocto-standard`（今天钉的版本）；命令行是机型的 `root=/dev/dm-0 console=ttyMSM0,115200 phone.gui=1 phone.layout=ab` 加 ABL 的 `androidboot.slot_suffix=_<槽>`、`androidboot.verifiedbootstate=…`、`androidboot.vbmeta.digest=…`；设备树是 SKU 合成的那棵（启动镜像里放的就是它，[24](24-sku-framework.md) §9.12），model 和 compatible 记下来（底板的树写的：九宫格、全键盘是 `Kario QCM6490 reference phone`、`kario,qcm6490-ref`，翻盖是 `Kario QCM6490 flip reference phone`、`kario,qcm6490-flip`）；根是 `/dev/dm-0`（`super` 里的 `system_<槽>` 经 dm-verity）；存储是 UFS（产品目录写的，[24](24-sku-framework.md) §9.2.2；不是就记下来）；第 0 版的启动镜像头、一棵树，ABL 照样起。
- 证据：`kernel.txt`。
- 记到：[24](24-sku-framework.md) §9.12「设备树」一条和末尾「**未上真机**」一句；[43](43-phone-partitions.md) §8.8.3（板子上的存储是不是 UFS）、[43](43-phone-partitions.md) §8.8.1 表 `boot` 一行（启动镜像头用哪一版到板子上定，**未核实**）。
- 不要：把 `dmesg` 原样贴进文档（写现象和数）。

### 4.2 契约：构建时查的、开机后查的

- 跑：构建机上 `make kernel-contract WORK=$HOME/yocto/qcm6490-work`（`tools/kernel-contract.py built`，对着编出来的 `.config`）。板子上：`journalctl -u phone-display | grep kernel:`（Shell 的内核探测）；设置 › 沙箱自检（[17](17-app-sandbox.md) §6）；救援模式和 initramfs 里的 USB 控制台起不起来（§5.3、[43](43-phone-partitions.md) §8.4：initramfs 不加载模块，它们要的存储、dm-verity、USB、显示、内屏、背光、键都要编进内核）。
- 应该：契约 0 个错误（tier 1，[24](24-sku-framework.md) §8.10.2）；`kernel: Linux 6.18.54…; 0 protections missing`（[24](24-sku-framework.md) §7.5）；沙箱自检每一项都符合预期，「直连调制解调器、蓝牙或 Wi-Fi（如 QRTR）」和「读设备序列号」被拒（ABL 加的 `androidboot.*` 不管在命令行还是 bootconfig 里，应用都读不到，[17](17-app-sandbox.md) §2）；救援模式的画面和按键在 initramfs 里就有。
- 证据：`kernel-contract.txt`（构建机）、`kernel-probe.txt`（`kernel:` 那一行、沙箱自检的结果）。
- 记到：[24](24-sku-framework.md) §9.12「查过的」一句（内核合同在构建上过了，板子上**未上真机**）；[17](17-app-sandbox.md) §7 的表（加一行 QCM6490 参考机）。
- 不要：在板子上改内核配置去凑契约：缺的照实记下来，改的是 kario-bsp 的 `phone-qcm6490.cfg`。

### 4.3 lockdown 和模块签名

- 跑：`cat /sys/kernel/security/lockdown`；`/usr/libexec/phone/module-check.sh`；`dmesg | grep Lockdown: | sort | uniq -c`；`lsmod`；`modinfo -F signer qcomtee`。
- 应该：`none [integrity] confidentiality`；`PHONE-MODULES: PASS`；`Lockdown:` 只有 module-check.sh 的副本那一次；`lsmod` 里有 `qcomtee` 和基带、DSP、Wi-Fi、声卡的模块（固件在时）；签名者是 `Kario kernel modules (development)`。
- 证据：`lockdown.txt`。
- 记到：[24](24-sku-framework.md) §9.12「查过的」一句（模块签名的检查在构建上过了，**未上真机**）；[17](17-app-sandbox.md) §7 的表那一行写上 lockdown。
- 不要：拿别的构建目录的 `userdata` 配这个启动镜像（模块的钥匙跟着构建目录，全部加载不了，[47](47-6t-checklist-part1.md) §14.12）；`echo none > /sys/kernel/security/lockdown`。

### 4.4 看门狗

- 跑：`cat /sys/class/watchdog/watchdog0/identity /sys/class/watchdog/watchdog0/timeout`；`ls /sys/bus/platform/devices/ | grep gunyah-wdt`；`journalctl -b | grep -i watchdog`；`systemd-analyze cat-config systemd/system.conf | grep -i watchdog`；`dmesg | grep -i -e wdt -e gunyah`。有 `watchdog0` 时再：`sysctl kernel.panic=0`（panic 以后不重启），`echo c > /proc/sysrq-trigger`，数到整机复位；开机后挂起一次、醒来，再做一次。
- 应该：`Gunyah Watchdog`、`30`；systemd 用 `/dev/watchdog0`（`'Gunyah Watchdog'`，硬件超时 30 秒），为板子的 `pretimeout` 记一条 `failed to read pretimeout governor`（Gunyah 的看门狗没有预超时，[28](28-battery.md) §7），没有 `Failed to open any watchdog device`；配置里是板子 `[watchdog]` 写的 `50-phone-watchdog.conf`（`runtime = "30s"`……）；panic 以后 30 秒内整机复位，挂起醒来以后也一样（kario-bsp 的补丁 0009）。没有 `gunyah-wdt`：虚拟机管理器答的不是 Gunyah 的 UUID（或有打开的看门狗节点），qcom_scm 什么也没建；有 `gunyah-wdt`、没有 `watchdog0`：Gunyah 没有看门狗服务（驱动的 probe 以 `-ENODEV` 放弃）。这两种 systemd 都照常运行，开机记一条 `Failed to open any watchdog device before the initial transaction completed`。
- 证据：`watchdog.txt`。
- 记到：[24](24-sku-framework.md) §9.3 表「看门狗」一行；有设备、复位验过了，从板子文件的 `unverified` 删掉 `watchdog.runtime`，`watchdog.reboot`（要一次卡住的重启才看得到）和 `watchdog.pretimeout`（等定下是 Gunyah 的还是 qcom_wdt）照留；没有设备时三个都留着，写下是上面哪一种，问 Quectel。
- 不要：为了有看门狗去改 Gunyah 或引导链的配置；在存着东西的手机上 `echo c > /proc/sysrq-trigger`（没写进存储的会丢）。

### 4.5 内核的加固：KASLR 和四个 sysctl（2026-12-19；构建里契约 0 个错误；**未上真机**）

- 跑：`dmesg | grep -e KASLR -e 'mem auto-init' -e 'page table isolation'`；`ls /proc/device-tree/chosen/`；`sysctl kernel.dmesg_restrict kernel.kptr_restrict kernel.unprivileged_bpf_disabled kernel.yama.ptrace_scope`；`ls /proc/kcore /proc/self/ns/user`；`cat /sys/kernel/security/lsm`。
- 应该：`KASLR enabled`（内核带 `phone-hardening.cfg`，[24](24-sku-framework.md) §8.10.8 步骤 3）；`/chosen` 里有 `kaslr-seed`（Kario 的 ABL 从固件的随机数协议取来写进去，内核用过就清成 0）；`mem auto-init: stack:all(zero), heap alloc:on, heap free:off`；四个 sysctl 都是 `= 1`（镜像的 `/usr/lib/sysctl.d/50-phone-hardening.conf`）；`/proc/kcore` 和 `/proc/self/ns/user` 都没有；`lsm` 里有 `yama`。是 `KASLR disabled due to lack of seed`、`/chosen` 里没有 `kaslr-seed`：模组的固件没有给 ABL 随机数协议（调试串口上 ABL 的日志说取不到种子），内核每次都在同一个地址；有没有 `kernel page table isolation forced ON by KASLR` 照实记。
- 证据：`hardening.txt`。
- 记到：[24](24-sku-framework.md) §8.10.8 表里 QCM6490 一栏的 KASLR（种子）和步骤 3 的「**未上真机**」；页表隔离和分配时清零在板子上的代价（同几个应用的冷启动，命令行临时加 `init_on_alloc=0` 比一比）记在步骤 3 没做的那一条。
- 不要：没有种子时在 kario-bsp 里关掉 KASLR 或在命令行加 `nokaslr` 凑过去（种子是 ABL 和固件的事，问 Quectel）；把 `init_on_alloc=0` 留在镜像里。

### 4.6 UFS 的内联加密引擎（ICE），`PHONE_QCM6490_ICE = "1"` 的镜像（2026-12-19；构建得出来；**未上真机**）

- 跑：不在板子第一次开机时跑。先用默认的镜像过了 §4.1，再把 `PHONE_QCM6490_ICE = "1"` 构建的镜像只写进一个槽，卡住了还能退回另一个槽（§3.4）。起来以后：`dmesg | grep -i -e qcom-ice -e 'inline encryption' -e ufshcd -e HWKM`；`ls /sys/bus/platform/drivers/qcom-ice/`；`cat /sys/block/sda/queue/crypto/num_keyslots /sys/block/sda/queue/crypto/max_dun_bits /sys/block/sda/queue/crypto/modes/AES-256-XTS`；UFS 闲着时 `grep -A4 ufs_phy_gdsc /sys/kernel/debug/pm_genpd/pm_genpd_summary`，这份镜像和 `"0"` 的各一次。读回来，在一个什么都没存的 UFS 分区上（开发板上空着的 `metadata`，[43](43-phone-partitions.md) §8.8.3，16 MiB；完了用 `blkdiscard` 擦掉）：`mkfs.ext4 -O encrypt,stable_inodes`，带 `-o inlinecrypt` 挂上；用拷到板子上的 `fscryptctl`（镜像里没有）给一个目录设 fscrypt v2 的策略，带 `IV_INO_LBLK_64`（AES-256-XTS、AES-256-CTS）；写一个 8 MiB 的随机文件，`sha256sum`；`sync; echo 3 > /proc/sys/vm/drop_caches`，拿掉钥匙，卸下，不带 `inlinecrypt` 挂上，加回钥匙，再 `sha256sum`；再反过来：不带 `inlinecrypt` 写，带着读。UFS 主机复位：先记下 `/sys/bus/platform/devices/1d84000.ufshc/spm_lvl` 原来的值，`echo 5 >` 它（链路关掉，醒来时主机复位、钥匙槽重新写），挂起再唤醒，带 `inlinecrypt` 再读一次那个文件，然后 `dmesg | grep -e WARNING -e ufshcd`；把 `spm_lvl` 改回去。
- 应该：`qcom-ice 1d88000.crypto: Found QC Inline Crypto Engine (ICE) v3.2.0`（版本是推断的）和 `A supported HWKM is not present. Supporting raw keys only.`；`ICE SCM interface not found`、`Disabling inline encryption support`、`Unsupported ICE version`、`Fuses are blown` 一条都没有；qcom-ice 的目录里有 `1d88000.crypto`；`modes/AES-256-XTS` 在（数据单元大小的掩码），`num_keyslots` 大于 0，`max_dun_bits` 是 64（推断的）；两个方向和复位以后 sha256 都一样，没有 WARNING。每种失败是什么意思：`ICE SCM interface not found` 加 `Disabling inline encryption support`：这个 TrustZone 没有 ICE 的调用，留在 CPU 上（格式一样，不用搬），问 Quectel；`inlinecrypt` 挂载上 `EIO`：TrustZone 拒绝这些调用，ICE 关着；sha256 不一样：引擎不对，关着；卡住或复位：照串口的日志记下在哪一步，槽会退回；复位以后有 WARNING：钥匙没重新写进去，关着；`ufs_phy_gdsc` 带 ICE 时一直 `on`、不带时 `off`：记成耗电的代价（[43](43-phone-partitions.md) §11.8；是内核的问题）。
- 证据：`ice.txt`（dmesg 的那几行、sysfs 的值、两次 sha256、复位、genpd 的那几行）。
- 记到：[43](43-phone-partitions.md) §11.7 表里 QCM6490 一栏：「钥匙怎么进去」写上是三种 TrustZone 里的哪一种，还有「状态」；[43](43-phone-partitions.md) §11.10 wtb-qcomice 那一行。参考底板（`qcm6490-ref`）和翻盖（`qcm6490-flip`）上都过了：负责人定 kario-bsp 里 `PHONE_QCM6490_ICE` 默认开不开，和 Kario 给数据分区挂 `inlinecrypt`（[43](43-phone-partitions.md) §11.2）。
- 不要：在板子第一次开机时跑，或者两个槽里都是 ICE 的镜像；用存着数据的分区，或者给产品的 `userdata` 挂 `inlinecrypt`；UFS 还指着引擎时在树里关掉 `&ice`（UFS 的 probe 失败，就没有根）；把 `spm_lvl` 留在改过的值上。

## 5. 屏和键盘（每部）

### 5.1 内屏和背光（三部一样的屏）

- 跑：`cat /sys/class/drm/card*-*/modes`；`ls /sys/class/drm/`；`dmesg | grep -i -e dsi -e dpu -e st7701`；`journalctl -u phone-displayd | grep 'panel '`；`cat /sys/class/backlight/backlight/{brightness,max_brightness}`；设置 › 显示与亮度里换亮度，电源键息屏、亮屏。拍屏上的 Shell，每部一张。
- 应该：一个 DSI 连接器，480x640 一种模式；面板驱动是 ST7701（`densitron,dmt028vghmcmi-1a`）；九宫格、翻盖竖着画 480×640，全键盘的屏横装，Shell 画 640×480，渲染器转 90°（SKU 的 `rotate = 90`）；背光跟着亮度走，息屏时面板和背光都关。
- 证据：`display.txt`、`display-<SKU>.jpg`。
- 记到：[24](24-sku-framework.md) §9.3 表「显示控制器」「屏的背光」两行（**未上真机**、**未验证**）；[24](24-sku-framework.md) §9.4 表「接线」一行（屏的复位 GPIO 44、VCC、IOVCC，**未验证**）；翻盖还有 [24](24-sku-framework.md) §9.10.2 表「内屏」一行；板子文件的 `unverified` 删 `backlight`、`wiring.panel_vcc`、`wiring.panel_iovcc`。
- 不要：屏不亮时改面板的电压试（先对原理图，§1.1）。

### 5.2 键盘、电源键和音量键（每部的键盘文件）

- 跑：`cat /proc/bus/input/devices`；`journalctl -b -u phone-display | grep 'phone-shell: input:'`；照 SKU 的键盘文件（九宫格 `sku/keypads/t9-v1.toml`，全键盘 `qwerty-v1.toml`，翻盖 `t9-fp-v1.toml`）的键表逐个按，看 Shell 做的对不对（[24](24-sku-framework.md) §7.4 的键）；按住 600 ms 的长按；全键盘的 Fn 层、Fn + Sym 当 Ctrl；电源键（短按亮屏、息屏，按住是电源菜单）、音量下、音量上；`/sys/class/leds/` 下的键盘背光（`white:kbd_backlight`）和通知灯（`white:status`，翻盖没有）亮不亮。
- 应该：TCA8418 在 i2c9 的 0x34 上探测到，中断是 GPIO 77；九宫格 5×5、全键盘 8×8 每个键都对；电源键和音量下是 PMK8350 的（`pm8941_pwrkey` 一类），音量上是 `gpio-keys`；键盘背光跟着按键亮。
- 证据：`keys.txt`（输入设备的列表、每个键对不对）。
- 记到：[24](24-sku-framework.md) §9.4 表「键盘」「接线」两行（中断 GPIO 77 **未验证**）；[24](24-sku-framework.md) §9.3 表「电源键、音量减」「音量加」「通知灯、键盘背光」三行（**未验证**）；板子文件的 `unverified` 删 `wiring.keypad_irq`、`keyboard_backlight`、`leds.notify`（翻盖的文件没有这一个）。
- 不要：拿蓝牙或 USB 键盘的结果当成板子的键盘（6T 只能那样试，[47](47-6t-checklist-part1.md) §14.11）。

### 5.3 开机时按住的键，ABL 和救援模式的画面（每部）

- 跑：关机后按住音量加开机、按住音量下开机；系统里 `kario device -to root@172.16.42.1 reboot bootloader`、`reboot recovery`；解锁着开机看橙色的警告，锁着开机看有没有画面；三部各拍一段视频。救援模式里按它画面上写的键。
- 应该：音量加进 fastboot；音量下进救援模式（ABL 把 recovery 换成 `kario.rescue=1`，[43](43-phone-partitions.md) §8.4）；音量下是 PMIC 的 RESIN，ABL 读得到；音量上在 TLMM 的 GPIO 上，XBL 的按键驱动认不认**未核实**；九宫格、全键盘的键 ABL 读不到。ABL 的画面在内屏上，经 XBL 里的显示驱动，模组的固件认不认这块屏**未核实**（不认就看不到警告和解锁的确认）；全键盘上字是侧着的。救援模式：内屏的 VT，480×640；全键盘字也是侧着的（`fbcon=rotate:1` **未实现**）；翻盖合着盖时外屏什么也不说。
- 证据：`abl-screen.txt`（每部每种情况看到了什么）、`abl-screen-<SKU>.mp4`。
- 记到：[24](24-sku-framework.md) §9.11 的表（都**未实现**、**未上真机**；按键和画面的**未核实**）；[43](43-phone-partitions.md) §8.8.4 表「重启进救援」一行（ABL 读到 PMIC 的原因）。
- 不要：看不到 ABL 的画面时在锁着的板子上做要按键确认的事（解锁的确认看不到）。

### 5.4 翻盖：合盖开关和外屏

- 跑：`zcat /proc/config.gz | grep -E 'SHARP_MEMORY|QCOM_GENI|CONFIG_PWM=|LEDS_QCOM_LPG|KEYBOARD_GPIO'`（或者镜像内核的 `.config`）；`cat /proc/bus/input/devices | grep -A4 Lid`；开盖、合盖各几次，`journalctl -b -u phone-display | grep -iE 'lid|outer display'`；合着盖时按键盘的键、电源键、音量键，来一通电话再合盖；合着盖来电时打开，听筒上通话时合上，再在免提通话时合上；`ls /sys/class/drm/`、`cat /sys/class/drm/card*/device/uevent | grep DRIVER`，看渲染器开的是哪张卡（`/run/phone/gui.log`）；`ls -l /sys/bus/spi/devices/*/driver`、`cat /sys/kernel/debug/pwm`、`cat /proc/fb`，开机时看着外屏；示波器看外屏的 EXTCOMIN，醒着和挂起时各看一次；合着盖睡一小时，再 `journalctl -b -u phone-display | grep -E 'short wakes|not drawn'`，开着盖再睡一小时。
- 应该：内核有 `sku.py check` 对这台机型要的每个选项（[24](24-sku-framework.md) §9.10.13 第 4 条），编进内核或者编成模块都行。`Lid` 的 gpio-keys 报 `SW_LID`（GPIO 90，磁铁近时低）；合盖：内屏熄灭、锁上，响着的来电静音，键盘矩阵的键都丢掉，电源键和音量键还算；开盖：亮屏，没有 PIN 码时解开键盘锁（[24](24-sku-framework.md) §9.10.8 的列表）。「开盖接听」「合盖挂断」开着时（默认，[19](19-core-apps.md) §5.5），开盖接通合着盖时响起的来电，合盖挂断听筒上的通话，免提的不挂。两个 DRM 设备：msm 和 `sharp_memory_display`，谁是 card0 不一定；phone-paint 今天开第一个接着屏的，可能开到外屏上（[24](24-sku-framework.md) §9.10.11），记下是哪张。`sharp,ls013b7dh05` 的 SPI 设备绑上了驱动；它用的 PWM 开着，周期约 15.6 ms（64.1 Hz），挂起时也在走（驱动在探测时打开，只在移除时关）；开机时外屏上没有控制台的字（`/proc/fb` 里可能有它：fbdev 模拟；fbcon 画到它上面算毛病，[24](24-sku-framework.md) §9.10.14）。Shell 的日志在合盖时写 `outer display: idle`（或者 `ring`、`call`、`alarm`），开盖时写 `outer display: off`；合着盖睡着时一小时约 60 次短唤醒，开着盖时没有。渲染器还不画外屏（**未实现**，[24](24-sku-framework.md) §9.10.14），虽然 Shell 发帧给它。
- 证据：`lid.txt`（盖子的事件，接通、挂断的通话）、`outer.txt`（内核选项、卡的次序、渲染器开的哪张、绑上的 SPI 驱动、`/sys/kernel/debug/pwm`、`/proc/fb`、醒着和挂起时示波器量的频率）、`outer-sleep.txt`（两个小时的日志）。
- 记到：[24](24-sku-framework.md) §9.10.8 和 §9.10.14 的状态（**未上真机**）；[24](24-sku-framework.md) §9.10.2 表「合盖开关」「外屏」「LPG」三行；[24](24-sku-framework.md) §9.10.11 第一条（开到外屏上时写现象）；§9.10.13 第 4 条（查到的内核选项）；§9.10.10 每分钟那一行（数到的短唤醒）；板子文件的 `unverified` 删 `input.lid`、`wiring.lid_gpio`、`wiring.outer_enable`、`wiring.outer_vcom`（各自核实了的）。
- 不要：把外屏没有画面当成坏了（渲染器还不画）；手动关外屏的 CRTC（对它那张卡跑 `modetest`）：那时驱动会清屏；渲染器画外屏以前量分钟唤醒的耗电（那时还不发 SPI 帧，量出来偏低）。

### 5.5 GPU：Adreno 643 起来没有，网页在它上面合成（2026-12-19；QEMU 的 virgl 上 ✓；**未上真机**）

- 跑：要有 GPU 的 zap 着色器（§1.1 的固件，按 SG560D-CE 签的，Quectel 给；还没有时照样跑，看的是退路）。网页视图：三台参考机的 SKU 2026-12-19 起写明 `web = true`、`web_gpu = true`，§1.1 的 `make sku` 构建的镜像就带 WPE、phone-webview、浏览器和带 freedreno、llvmpipe 的 Mesa，不用再加 `KASEXTRA`。`dmesg | grep -i -e adreno -e a6xx -e zap -e gmu`；`ls -l /dev/dri/`；`cat /sys/class/drm/renderD128/device/uevent`；浏览器在不在：`grep MemTotal /proc/meminfo`（乘 8/7 到 3500 MB 以上，也就是 MemTotal 至少 3063 MB，浏览器才在主菜单里，[14](14-tui-route-and-app-framework.md) §5），主菜单里有「浏览器」，打开一页后 `journalctl -u phone-display | grep 'web process for'`。然后照 [45](45-6t-checklist.md) §14.134 的第 1–8 步做流畅那一步：`make web-smooth` 量的那几页（手机上 phone-chatsrv 的 `http://127.0.0.1:8791/web-test/smooth/`：feed、comments、news、search、anim）和哔哩哔哩的手机首页 `https://m.bilibili.com/`，先 GPU 一半，再 `PHONE_WEBVIEW_GPU=0`（llvmpipe）一半（板子的屏是参考机的大小：456×512 的视图、缩放 2；哔哩哔哩的那一页要连 Wi-Fi 或移动数据）。
- 应该：zap 着色器加载上了（没有 `zap shader` 加载失败的行），GPU 起来了，`/dev/dri/` 里有 `card0` 和 `renderD128`（显示和 GPU 是一个 msm 设备，和 6T 一样）；`webview.log` 开头那一行写 `composed by the GPU: msm on /dev/dri/renderD128, frames by DMA-BUF (XR24, linear)`，帧的行是 `composed on the GPU (frames by DMA-BUF): WPEWebProcess N has /dev/dri/renderD128 open (msm, T ms of GPU time so far)`，T 一行比一行大；画面的颜色、上下和 CPU 那一半一样；feed、search 和哔哩哔哩甩的行有 95% 以上的间隔在 25 ms 以内、按键的行一帧在 100 ms 以内就算流畅（[14](14-tui-route-and-app-framework.md) §5）。MemTotal 约 3.4–3.7 GB（模组的固件占掉的不知道多少，**未验证**），主菜单里有浏览器；浏览器的网页进程是 `web process for com.phone.browser: pid N (memory 1280 MB, GPU)`，应用的网页（聊天示例的文章）是 `memory 768 MB, GPU`（`GPU` 只说要了 GPU，用上没有看 `webview.log` 开头那一行；QEMU 上 4 GB 和 3 GB 的结果见 [14](14-tui-route-and-app-framework.md) §5）。没有签过名的 zap 着色器时 GPU 起不来：`webview.log` 里有一行 `phone-webview: no GPU path, frames through shared memory as without the GPU: <原因>`，页面照样画出来（在 CPU 上由 llvmpipe 合成，比 GPU 慢），网页进程不崩溃：这就是退路，也要记下。
- 证据：`gpu.txt`（内核的那几行、`ls -l /dev/dri/`、`uevent`），[45](45-6t-checklist.md) §14.134 的两份日志（这里叫 `webview-gpu.log`、`webview-cpu.log`）。
- 记到：[24](24-sku-framework.md) §9.3 表「GPU」一行（**未验证**换成看到的）；[14](14-tui-route-and-app-framework.md) §5「CPU 还是 GPU」里 QCM6490 的**未上真机**；[42](42-gpu-rendering.md) §4.9 参考机大小上的拷贝；[24](24-sku-framework.md) §9.12「网页视图」那一条和 [14](14-tui-route-and-app-framework.md) §5「哪些手机有浏览器」里板子上的流畅（**未验证**换成量到的）。负责人 2026-12-19 定了产品带浏览器、在 GPU 上画；GPU 一半不流畅时怎么办（llvmpipe 一半流畅不流畅、要不要先收起浏览器）由负责人按这里的数定。
- 不要：为了让 GPU 起来换上别的模组、别的机型的 zap 着色器（要按这个模组签名，别的加载不上）；GPU 那一半写着 `no GPU path` 时把它的数当成 GPU 的记。

## 6. 基带和 SIM 卡

### 6.1 基带起来了、ModemManager 认得

- 跑：要有基带的固件（§1.1）和 EFS 的备份（§2.3）。`for r in /sys/class/remoteproc/remoteproc*; do echo $r $(cat $r/name $r/state); done`；`systemctl status rmtfs tqftpserv phone-qcom-uim ModemManager phone-telephonyd`；`mmcli -L`、`mmcli -m 0`；`ip link`；`journalctl -u phone-telephonyd | grep -i contract`。
- 应该：基带的 remoteproc（`remoteproc@4080000`）是 `running`；rmtfs 可写（`-P -s`）；`mmcli -L` 有一个经 QRTR 的调制解调器；IPA 的网口在（`rmnet_ipa0` 一类）；telephonyd 用 `modemmanager` 后端，没有 `breaks the Modem contract`（[24](24-sku-framework.md) §8.8）。
- 证据：`modem.txt`（去掉 IMEI、ICCID、IMSI、手机号）。
- 记到：[24](24-sku-framework.md) §9.3 表「基带和它的 GNSS」「移动数据」两行（**未验证**）；[24](24-sku-framework.md) §9.7 第 1 步（按模组签名的基带固件）。
- 不要：没有 EFS 的备份就起基带（rmtfs 可写，§1.4）；往基带装 PDC 配置。

### 6.2 SIM 卡、注册、电话、短信、移动数据

- 跑：插着 SIM 卡，在屏上的 Shell 里照 [47](47-6t-checklist-part1.md) §14.6 的做法（同样是 ModemManager 的后端）：注册上网络、给第二部手机打电话和接电话、收发短信、开移动数据（`ping` 一个地址、打开网页）、VoLTE（81voltd）、定位（ModemManager 的 GNSS）。有几家的卡试几家（中国移动、联通、电信、广电）；每通电话时记下 `mmcli -m 0` 的 `access tech`、`ue mode of operation` 和 `qmicli -d qrtr://0 --nas-get-serving-system` 的 CS 一项（[47](47-6t-checklist-part1.md) §14.20 的读法）。通话的声音在 §7.3。
- 应该：照 [47](47-6t-checklist-part1.md) §14.6；VoLTE 注册上（板子的 `ims = "81voltd"`）；定位出位置（`gnss = "modemmanager"`）。-CE 没有 GSM（[24](24-sku-framework.md) §9.2.3）：[47](47-6t-checklist-part1.md) §14.6 说的「没有 VoLTE 时要有 2G、3G 的语音网才打得了电话」在这里不成立，IMS 没注册上时哪家的卡都打不了电话（中国移动的也一样，打不通时照 [47](47-6t-checklist-part1.md) §14.21 看 IMS 的注册）；`access tech` 不会是 `gsm`。
- 证据：`calls.txt`（每一项 ✓ 或 ✗ 和现象，运营商、网络制式，IMS 的注册）。
- 记到：[24](24-sku-framework.md) §9.3 表「基带和它的 GNSS」「移动数据」两行；板子文件的 `unverified` 删 `ims`、`gnss`。
- 不要：拨紧急号码（-CE 上紧急电话只走 IMS 的紧急呼叫或 WCDMA，[24](24-sku-framework.md) §9.2.3：通不通要在有网络模拟器的实验室里试，**未验证**）；PIN 码输错一次以上。

### 6.3 基带的制式：LTE 先找、还有 WCDMA，不上 5G NR（**未上真机**）

- 跑：插着 SIM 卡、注册上以后：`mmcli -m 0` 的 `Modes` 一节；`journalctl -u phone-telephonyd | grep "modem's modes"`；`journalctl -u ModemManager | grep "current modes"`。开关一次飞行模式再看这两样，重启一次再看。在有 5G 信号的地方（拿第二部 5G 手机看）待一会儿，看 `mmcli -m 0` 的 `access tech`。
- 应该：`current: allowed: 3g, 4g; preferred: 4g`，`supported` 里有这一组；telephonyd 的日志开头有 `the modem's modes from the board: 3G 4G, 4G preferred`，基带每次启用后有一行 `the modem's modes: 3G 4G, 4G preferred`，第一次开机时后面是 `(were …)`（基带原来的制式），以后是 `(as they were)`（QMI 的基带存着它，[24](24-sku-framework.md) §2 的 `[modem_modes]`）；没有 `cannot set the modem's modes`；有 LTE 时 `access tech` 是 `lte`，从不出现 `5gnr`。
- 证据：`modes.txt`（`mmcli -m 0` 的 `Modes`、`access tech` 两项，两段日志）。
- 记到：板子文件的 `unverified` 删 `modem_modes.allowed`、`modem_modes.preferred`；[24](24-sku-framework.md) §9.10.10 第 6 条。
- 不要：拨紧急号码看它走哪种制式（§6.2 的「不要」）。

## 7. 声卡

### 7.1 拿到的是哪张声卡、哪些 PCM，ADSP 的固件是哪一种

- 跑：要有 ADSP 的固件（§1.1）。`cat /proc/asound/cards`；`cat /proc/asound/pcm`；`aplay -l`、`arecord -l`；`tr '\0' '\n' < /proc/device-tree/sound/model`；`ls /sys/bus/aprbus/devices/`；`dmesg | grep -i -e asoc -e apr -e q6 -e wcd -e 'no backend' -e adsp`。
- 应该：ADSP 的 remoteproc（`remoteproc@3700000`）是 `running`；设备树里 APR 的服务（q6core、q6afe、q6asm、q6adm）都探测到，日志里没有 APR 不回应的错误：ADSP 的固件是安卓的那种（APR）。探测不到时固件可能只有 GPR（AudioReach），记下现象，问 Quectel（[24](24-sku-framework.md) §9.13.4 第 1 条）。卡 0 是 `Kario QCM6490`（底板的树，`fairphone,fp5-sndcard` 的驱动，`model` 是这块板子的），PCM 0 是 MultiMedia1（扬声器），1 是 MultiMedia2（麦克风），2 是 MultiMedia3（听筒），3 是 `VoiceMMode1`（q6voiced 的 `hw:0,3`）；翻盖的卡也有这四个 PCM，可后端只有扬声器（[24](24-sku-framework.md) §9.13.4 第 2 条）。记下实际是哪张卡、哪些 PCM。
- 证据：`sound-card.txt`。
- 记到：[24](24-sku-framework.md) §9.13 开头的状态（每个控件、每条通路都**未上真机**；ADSP 的固件是哪一种**未核实**）和 [24](24-sku-framework.md) §9.13.4 第 1 条；[24](24-sku-framework.md) §9.3 表「声卡」一行。
- 不要：APR、GPR 没弄清以前接着试通话（只有 GPR 时走 [24](24-sku-framework.md) §9.13.5，**未实现**）。

### 7.2 UCM 配置和 phone-audiod 的设置：放音、录音

- 跑：`alsaucm -c hw:0 list _verbs`；`alsaucm -c hw:0 list _devices/HiFi`；`systemctl status phone-audiod`；`journalctl -u phone-audiod`；`cat /run/phone/audiod-ucm.json`；`aplay -D plughw:0,0 <wav 文件>`（扬声器）；`arecord -D plughw:0,1 -f S16_LE -r 48000 -d 5 /tmp/mic.wav` 再放出来；按键音、铃声、音乐应用。
- 应该：配置是 `Kario/qcm6490/qcm6490.conf`：verb `HiFi`（`Speaker`、`Mic1`）和 `Voice Call`（`Earpiece`、`Speaker1`、`Mic`）；audiod 开机后第一次起来时跑了引导序列、设了 `HiFi` + `Speaker`（板子的 `[audio]`）；它第一次起来时也走一遍 `Voice Call`：直板上应该设得上；翻盖底板的树没有 RX 宏和 WCD9370，停在第一个没有的控件上，写进日志，媒体不受影响（[24](24-sku-framework.md) §9.13.4 第 2 条）；扬声器（MAX98357A，PRIMARY MI2S）响，麦克风（WCD9370 的 ADC1）在直板上录得到，翻盖上没有（`Mic1` 设不上）。
- 证据：`sound-ucm.txt`（verb、设备、audiod 的日志里停在哪个控件、放音录音听到了什么）。
- 记到：[24](24-sku-framework.md) §9.13.4 第 6 条（**未上真机**）；[24](24-sku-framework.md) §9.3 表「codec 和耳机孔」「扬声器功放」两行；板子文件的 `unverified` 删 `audio`（全部核实了以后）。
- 不要：手工 `alsaucm`、`amixer` 改了声卡不复原就接着测（重启 phone-audiod）；满音量贴着耳朵听听筒。

### 7.3 q6voiced 和通话的声音

- 跑：`systemctl status q6voiced`；`journalctl -u q6voiced`；给第二部手机打电话（§6.2），接通、开免提、静音、挂断，每一步 `cat /run/phone/audiod-ucm.json`、`journalctl -u phone-audiod | grep 'call routing'`。
- 应该：九宫格、全键盘：内核有 q6voice，底板的树有 `VoiceMMode1`（[24](24-sku-framework.md) §9.13.4 第 3 条），照 [47](47-6t-checklist-part1.md) §14.5、§14.20 的做法试听筒、免提、静音、通话音量。翻盖：底板的树没有 WCD9370，`Voice Call` 停在第一个没有的控件上（audiod 写进日志），通话接得通、没有声音，挂断后媒体照常（[24](24-sku-framework.md) §9.13.4 第 2 条）。q6voiced 打不开 `hw:0,3` 时把它的日志记下来。
- 证据：`q6voiced.txt`。
- 记到：[24](24-sku-framework.md) §9.13.4 第 4、6 条；[24](24-sku-framework.md) §9.3 表「声卡」一行（通话的声音**未实现**）。
- 不要：把翻盖上通话没声音记成新问题（预计的，等翻盖的原理图和底板的树里的 WCD9370）。

## 8. QTEE

这一节的东西在 kario-bsp 2026-12-13 的版本里（qcomtee 的内核配置、minkipc、`qtee-smoke`，这棵树钉的 pin-21a0a4f 里有，§1.1）。

### 8.1 qcomtee 拿到的是 tee0 还是 tee1

- 跑：`dmesg | grep -i -e qcomtee -e qcom_scm -e tzmem -e optee`；`ls -l /dev/tee* /dev/teepriv*`；`for d in /sys/class/tee/*; do echo $d $(readlink -f $d/device); done`；`lsmod | grep qcomtee`。
- 应该：没有错误；`qcomtee` 加载了，`/dev/tee0` 是它的。内核配置里有 defconfig 带来的 `CONFIG_OPTEE=y`：底板的树（和 Fairphone 5 的树）没有 OP-TEE 的节点，它不注册设备；要是固件让 OP-TEE 先注册，qcomtee 就成了 `tee1`，而 minkipc 的单元绑的是 `dev-tee0.device`：记下来，这要 kario-bsp 改。没有 `/dev/tee0`：QTEE 不答对象调用（`qcom_scm` 会说）或者 qcomtee 失败了。
- 证据：`tee.txt`。
- 记到：[43](43-phone-partitions.md) §8.2 表「启动状态交给 TEE」一行（主线 6.18 的 `qcomtee` 驱动**未核实**）；[31](31-lock-and-biometrics.md) §12.7 表 `TEEC_InitializeContext` 一行（QTEE 经 libqcomtee 给不给 GP 的客户端接口**未验证**）。
- 不要：qcomtee 拿到 `tee1` 时手动改单元凑过去再接着记结果（照实记，改 kario-bsp）。

### 8.2 共享内存桥没弄坏别的

- 跑：`systemctl status rmtfs`；`mmcli -L`；`ip link show wlan0`；`dmesg | grep -i -e shmbridge -e tzmem`。
- 应该：rmtfs、基带、Wi-Fi 和没有 qcomtee 时一样起来（`CONFIG_QCOM_TZMEM_MODE_SHMBRIDGE` 改的是内核给 TrustZone 的所有缓冲怎么共享）。起不来时退路是 `CONFIG_QCOM_TZMEM_MODE_GENERIC=y`、不要 qcomtee（kario-bsp 改）。
- 证据：`tee-bridge.txt`。
- 记到：[43](43-phone-partitions.md) §8.2 表「启动状态交给 TEE」一行；[24](24-sku-framework.md) §9.3 表「基带和它的 GNSS」「Wi-Fi」两行（坏了时写是桥弄坏的）。
- 不要：桥弄坏了基带时一直开着测别的（换 `GENERIC` 的内核再测）。

### 8.3 qtee_supplicant 起来了

- 跑：`systemctl status qteesupplicant sfsconfig`；`journalctl -u qteesupplicant`；`systemd-analyze critical-chain phone-keystored.service`；`ls /var/lib/tee /var/lib/qtee_supplicant`。
- 应该：两个都是 active，`qtee_supplicant` 的 listener 注册了；一起起时 `phone-keystored` 在 `qteesupplicant` 之后（它的 drop-in 写的 `Before=phone-keystored.service`）；目录在 `userdata` 上。
- 证据：`tee-supplicant.txt`。
- 记到：[31](31-lock-and-biometrics.md) §12.7 表 `TEEC_InitializeContext` 一行；[43](43-phone-partitions.md) §8.8.4 表「启动状态到设备认证」一行（经 TEE 取，**未核实**）。
- 不要：把 `qteesupplicant` 改成跟着 `multi-user.target` 起（它跟着 `/dev/tee0` 起是故意的）。

### 8.4 qtee-smoke 和更深的测试

- 跑：TA 不在任何镜像里；装 Qualcomm 测试签名的 TA 就是接受它的许可（kario-bsp 的 README「The test-signed TAs」），装不装等负责人定。装了的话：照那一节从 minkipc `v1.2.10`（`d60a85d90776ecb3badeff2598974e46212d231b`）取 `ta/qcm6490/`，`mkdir -p /var/lib/qtee-tas/qcm6490`、拷进去、`mount --bind /var/lib/qtee-tas /lib/qtee-tas`。`qtee-smoke` 也不在镜像里：`bitbake qtee-smoke` 出的包，或自己的镜像加 `IMAGE_INSTALL:append = " qtee-smoke"`；跑 `qtee-smoke; echo exit=$?`。更深的：`minkipc-tests` 的 `smcinvoke_client`（带 `tzecotestapp`）、`gp_test_client`、`xtest_qtee`。重启，再挂一次 TA，再跑 `qtee-smoke`。
- 应该：`qtee-smoke` 打出 PKCS#11 TA 答了和它的版本（OP-TEE 的 TA 是 0.1.0），`exit=0`；3 是没有上下文（没有 `/dev/tee0`），4 是开不了会话（TA 找不到或被拒），5 是 TA 答得不像 OP-TEE 的 pkcs11 TA。重启以后 `/var/lib/tee`、`/var/lib/qtee_supplicant` 里 QTEE 写的还在，`qtee-smoke` 照样过。
- 证据：`qtee-smoke.txt`（输出和退出码，测试程序的结果）。
- 记到：[31](31-lock-and-biometrics.md) §12.7 表 `TEEC_InitializeContext` 一行（GP 的客户端接口**未验证**：`gp_test_client` 的结果）；[43](43-phone-partitions.md) §8.8.4 表「启动状态到设备认证」一行。
- 不要：`rpmb_client`（它给 RPMB 灌钥匙、擦 RPMB；测试钥匙灌上以后改不了）；把 TA 拷进镜像或仓库。

## 9. 充电和电池

### 9.1 battmgr 的三个电源和 ADSP 起来以前

- 跑：要有 ADSP 的固件（§1.1）。`ls /sys/class/power_supply/`；`journalctl -b -k -o short-monotonic | grep -i -e adsp -e battmgr -e pmic_glink`；`cat /sys/class/power_supply/qcom-battmgr-bat/{capacity,status,present,health,current_now,voltage_now,temp}`；`journalctl -b | grep -e 'the battery does not answer yet' -e 'the battery answers'`。
- 应该：`qcom-battmgr-bat`、`qcom-battmgr-usb`、`qcom-battmgr-wls` 三个，没有 AC；ADSP 的电池管理服务起来以前每个属性答 `EAGAIN`，记下从 ADSP 启动到第一次答了隔几秒；电量、电压、温度合理。
- 证据：`battery.txt`（每个属性的值，ADSP 启动和第一次答了的时间）。
- 记到：[28](28-battery.md) §10「QCM6490 的手机」（ADSP 启动以后几秒，**未上真机**）；[24](24-sku-framework.md) §9.3 表「充电、电量计、USB-C」一行（**未验证**）。
- 不要：装 6T 的 `phone-qcom-charger`（它连 ADSP 一起拦掉，[28](28-battery.md) §10）。

### 9.2 充电器的种类、插拔、正负号、RTC

- 跑：一个一个插：USB PD 充电器、普通的专用充电器、电脑的口、苹果的充电头；每个 `cat /sys/class/power_supply/qcom-battmgr-usb/{online,usb_type,current_max}`、电池的 `status`、`current_now`；熄屏挂起时插、拔（§10 的挂起要先能用），看手机醒不醒、状态栏有没有闪电。RTC：`cat /sys/class/rtc/rtc0/since_epoch`、`date`，断电重启以后再看，`journalctl -b | grep -i rtc`。
- 跑，充电器叫醒（2026-12-18 加，kario-bsp 的内核补丁 0013，[28](28-battery.md) §13.2「QCM6490 的电源路径」的「充电器叫醒」；**未上真机**）：`cat /sys/bus/auxiliary/devices/pmic_glink.power-supply.0/power/wakeup`；关机充电时（§9.3，串口上）`journalctl -b -u phone-charger | grep sleep:`，等它熄屏挂起以后拔掉充电器，记下几秒醒来、是不是 3 秒后关机；系统起来以后照 §10.1 停掉 `phone-bringup-awake`，熄屏等它挂起，插上、拔掉充电器各十次，每次都等它又睡下去（`sleep: mem until …`）再插拔，`journalctl -b | grep 'sleep: woke after'`，记下每次从插拔到醒来隔几秒。
- 应该：`usb_type` 里方括号括着的依次是 `PD`、`DCP`、`SDP` 或 `CDP`、`BrickID`（苹果的算专用充电器）；充电时 `status` 是 `Charging`；`current_now` 的正负记下来；插拔能不能把挂起的手机叫醒记下来（叫不醒时 RTC 每 10 分钟醒一次照样看得到）。RTC 只读，Kario 存偏移，重启以后时间对。
- 应该，照源码（**推断**）：`power/wakeup` 读出 `enabled`；关机充电的日志那一行是 `sleep: … woken by the power key, the RTC every 10m0s and the chargers qcom-battmgr-usb qcom-battmgr-wls`，挂起时拔线几秒内醒来、3 秒后关机，不等 10 分钟的 RTC；二十次插拔每次都在几秒内叫醒手机，Shell 的 `sleep: woke after …` 那一行在 wake-up sources 里列出 `pmic_glink.power-supply.0`。没有 0013 的内核上没有这个 `power/wakeup`，日志那一行没有 `and the chargers …`，插拔要到下一次醒来才看得到；叫不醒时查什么见 §10.2。
- 证据：`chargers.txt`、`rtc.txt`、`charger-wake.txt`（`power/wakeup`、关机充电的那一行、每次插拔的延迟和 `sleep: woke after` 那一行）。
- 记到：[28](28-battery.md) §10「QCM6490 的手机」末尾（插拔叫不叫得醒、`current_now` 的正负，**未上真机**）；[28](28-battery.md) §13.2「QCM6490 的电源路径」的「充电器叫醒」和 §10「没做的」里关机充电那两条（拔线马上叫醒关机充电）；[24](24-sku-framework.md) §9.10.10「软件上必须成立的」第 2 条；[24](24-sku-framework.md) §9.3 表「充电、电量计、USB-C」「RTC」两行；板子文件的 `unverified` 删 `rtc.offset`、`usb.*`（核实了的）。
- 不要：没人看着时给手工做的底板和电池充电（电池保护没核实）。

### 9.3 关着机插上充电器

- 跑：关机，插上充电器，串口录着。
- 应该：起来的是充电画面（`phone-charger.target`），不是整个系统：abl-kario 的 0010 起充电器开的机一律往命令行加 `androidboot.mode=charger`，不看 `devinfo` 的 `is_charger_screen_enabled`（[28](28-battery.md) §10，**未上真机**）；串口里内核命令行有 `androidboot.mode=charger`，`fastboot getvar off-mode-charge` 答 1。
- 证据：`uart-charger-off.log`、`charger-off.txt`。
- 记到：[28](28-battery.md) §10「QCM6490 的手机」的「谁开的」一段（**未上真机**）。
- 不要：`fastboot oem off-mode-charge`、`oem enable-charger-screen`（规矩拒绝，[28](28-battery.md) §10 也不采用）。

## 10. 挂起和唤醒

### 10.1 挂起时 SoC 睡多深

- 跑：`systemctl stop phone-bringup-awake`（试机镜像接着 USB 时不挂起）；`mount -t debugfs none /sys/kernel/debug`；挂起前后各 `cat /sys/kernel/debug/qcom_stats/aosd /sys/kernel/debug/qcom_stats/cxsd`、`cat /sys/power/suspend_stats/success /sys/power/suspend_stats/fail`；`cat /sys/power/mem_sleep`；熄屏等 30 秒（Shell 的日志里 `sleep: mem until …`）。
- 跑，查谁挡着 SoC（2026-12-18 加，[28](28-battery.md) §13.2「QCM6490 的电源路径」；**未上真机**）：`grep -H . /sys/kernel/debug/qcom_stats/*`（sc7280 还有 `ddr` 和子系统 `wpss`）；`grep . /sys/bus/platform/devices/*/state_synced | grep ':0$'` 和 `dmesg | grep -E 'sync_state\(\) pending|Forcing sync_state'`；`grep . /sys/kernel/debug/clk/LPASS_*/clk_prepare_count`；`grep -w -c ALC /sys/kernel/debug/cmd-db`；然后挂起一小时，`phone-dev standby-report -hours 1`（看它的 `SoC`、`sync_state`、`LPASS votes held` 几行和晶振漏计数那一行）。
- 应该：`mem_sleep` 选着 `[s2idle]`；每次挂起 `aosd`、`cxsd` 的计数都涨（6T 上一次也没涨，[28](28-battery.md) §13.2），`suspend_stats` 的失败不涨。
- 应该，照源码（**推断**）：今天的内核（默认的命令行没有 `fw_devlink.sync_state=timeout`：kario-bsp 的 `PHONE_QCM6490_SYNC_STATE_TIMEOUT` 默认是 `"0"`；开发镜像没有 venus、IPA 的固件）上，互连、`18200000.rsc:power-controller`、gcc、gpucc、videocc 的 `state_synced` 是 0，`dmesg` 说 `sync_state() pending due to` venus、IPA 和 GMU，`aosd`、`cxsd` 一直是 0；每次挂起 `LPASS_HW_MACRO`、`LPASS_HW_DCODEC` 都 prepare 着（参考机各 4：LPI 引脚控制器和三个编解码宏；翻盖各 1）；cmd-db 里有 `ALC`（引导程序在上面留没留票 Linux 读不到：别的都修了 `aosd` 还是 0，就是留了）。有了 kario-bsp 的修（wt-qcm6490pm 的 wtb 任务）：命令行带着 `fw_devlink.sync_state=timeout`（`PHONE_QCM6490_SYNC_STATE_TIMEOUT = "1"`）时，延迟探测超时（6.18.54 默认 10 秒）以后，每个等过的提供者在 `dmesg` 里有一行 `Timed out. Forcing sync_state()`，没有 `state_synced` 是 0 的（6.18.54 的 `fw_devlink_dev_sync_state()` 对每个有消费者没绑上的提供者都强制调，GMU 的也算）；不带它、有 venus 和 IPA 的固件（产品镜像）时，只有 gcc、gpucc（GMU）还是 0。用 `PHONE_QCM6490_LPASS_PM = "1"` 编的内核（kario-bsp 的补丁 0014–0017，2026-12-19，wtb-qcm6490lpasspm）上，什么也不放的时候没人 prepare `LPASS_HW_MACRO`、`LPASS_HW_DCODEC`（0 和 0），挂起时没有 `LPASS votes held` 那一行；不带它就是上面今天的数。都修了：`aosd`、`cxsd` 占挂起时间的 90 % 以上，`adsp`、`cdsp`、`wpss` 差不多 100 % 睡着，基带大部分时间睡着（寻呼每 1.28 秒叫醒它一次）。
- 证据：`suspend.txt`（挂起前后的计数）、`holders.txt`（`state_synced` 是 0 的、`dmesg` 那几行、`LPASS_*` 的计数、`ALC` 的个数）和待机报告的 zip。
- 记到：[24](24-sku-framework.md) §9.10.10「软件上必须成立的」第 1 条（**估计**、**未验证**）；[28](28-battery.md) §13.2 表「内核睡多深」一行（参考手机的 QCM6490 在主线上睡多深**未验证**）；[28](28-battery.md) §13.2「QCM6490 的电源路径」的每一项（看到没有）。
- 不要：拿接着 USB 的挂起当结果（USB 的电流、`phone-bringup-awake`）。

### 10.2 唤醒源

- 跑：挂起后一个一个叫醒：电源键、键盘的键（GPIO 77）、翻盖开盖（GPIO 90）、RTC 闹钟（时钟应用定 2 分钟后）、来电和短信、插充电器；每次 `cat /sys/power/pm_wakeup_irq`，`journalctl -b -u phone-display | grep -i wake`。挪动手机、挡住光线距离传感器，看醒不醒。
- 跑，2026-12-18 加（[28](28-battery.md) §13.2「QCM6490 的电源路径」；**未上真机**）：来电以前先 `ls /sys/bus/rpmsg/devices/4080000.remoteproc:glink-edge.IPCRTR.-1.-1/power/`，有 `wakeup` 就 `cat` 它；插充电器以前先 `cat /sys/bus/auxiliary/devices/pmic_glink.power-supply.0/power/wakeup`（kario-bsp 的 0013）；连着 Wi-Fi 时，挂起后把路由器关掉（Kario 的 WoWLAN 触发条件 `disconnect`，[28](28-battery.md) §3）；挂起时让配过对的蓝牙设备（耳机）连上来。每次用 `grep "^ *$(cat /sys/power/pm_wakeup_irq):" /proc/interrupts` 看中断叫什么。
- 应该：上面这些都叫得醒（[24](24-sku-framework.md) §9.10.10 第 2 条：基带经 GLINK 的 IPCRTR 通道，`phone-qcom-wake` 的 udev 规则打开它）；加速度计、光线距离、Wi-Fi 的广播不叫醒。
- 应该，照源码（**推断**）：没有 kario-bsp 补丁 0012 的内核上基带的通道没有 `power/wakeup`（6.18 的 GLINK 不让任何通道唤醒系统），电话和短信要到下一次醒来才到；带着 0012（2026-12-18，wtb-qcm6490glinkwake），`wakeup` 读出 `enabled`，挂起时来电几秒内就响、短信几秒内就到，Shell 的 `sleep: woke after …` 那一行在 wake-up sources 里列出 `4080000.remoteproc:glink-edge.IPCRTR.-1.-1`。充电器在基带旁边：没有 kario-bsp 补丁 0013 的内核上 `pmic_glink.power-supply.0` 没有 `power/wakeup`，插拔不叫醒；带着 0013（2026-12-18，wtb-qcm6490chargerwake），`wakeup` 读出 `enabled`，插上、拔掉都叫醒，wake-up sources 里是 `pmic_glink.power-supply.0`。挂起久到 `qcom_stats` 的 `aosd` 涨了以后来电和插充电器都再试一次：基带的和 ADSP 的 GLINK 中断都是 IPCC 的（GIC SPI 229），不经 PDC，模组睡到 AOSS 睡眠时叫不叫得醒只有这样才看得出来。插上充电器没叫醒时：`grep -H . /sys/class/wakeup/wakeup*/name` 找到唤醒源 `qcom-battmgr-usb`，看它的 `event_count` 涨没涨：涨了是通知来了却没叫醒，查内核带没带 0013（上面的 `power/wakeup` 在不在）；没涨是固件什么也没发，或者中断没到。Wi-Fi 经 `ce2`（ath11k 的拷贝引擎 2）叫醒，蓝牙经 `99c000.serial:wakeup`（它的 UART 的唤醒中断，GPIO 31，是 PDC 的引脚）；待机报告把它们算成 Wi-Fi 和蓝牙。
- 证据：`wake.txt`（每个来源醒没醒、`pm_wakeup_irq` 和它的名字、IPCRTR 通道 `power/` 下有什么、`pmic_glink.power-supply.0` 的 `power/wakeup`，充电器没叫醒时 `qcom-battmgr-usb` 的 `event_count` 前后）。
- 记到：[24](24-sku-framework.md) §9.10.10「软件上必须成立的」第 2 条；[24](24-sku-framework.md) §9.4 表「接线」一行（键盘的 GPIO 77 能叫醒 SoC，**未验证**）；[28](28-battery.md) §10「QCM6490 的手机」末尾（充电器叫不叫得醒）；[28](28-battery.md) §13.2「QCM6490 的电源路径」的「基带叫醒」「充电器叫醒」（AOSS 睡眠时叫不叫得醒）。
- 不要：在只有一个唤醒源能用时把手机放着过夜（醒不来时只能拔电池）。

### 10.3 一夜的待机和电池端的电流

- 跑：充满，拔掉 USB，熄屏，插着 SIM 卡过一夜；早上 `phone-dev standby-report`（[28](28-battery.md) §5.2）。另一次：USB 断开，在电池端接电源分析仪量挂起时的电流；翻盖合着盖量，示波器看外屏的 EXTCOMIN 挂起时还有没有 64 Hz（[24](24-sku-framework.md) §9.10.13 第 6 条）。
- 跑，对照的几个小时（2026-12-18 加，[28](28-battery.md) §13.2「QCM6490 的电源路径」；**未上真机**）：每样单独开一次机，接着电源分析仪，做完那一步挂起一小时，然后 `phone-dev standby-report -hours 2`，再 `reboot`：(1) 强制调还在等的 `sync_state`：先手动，就像内核的 `fw_devlink.sync_state=timeout` 会做的：`for f in /sys/bus/platform/devices/*/state_synced; do [ "$(cat "$f")" = 0 ] && printf 1 > "$f"; done`（内核只认不带换行的 `1`：`echo 1` 会被拒），然后 `dmesg | tail`，再跑一遍 §10.1 的 `grep`（现在全是 1）；手机要是卡死，长按电源键，记下写到哪一个时卡死的，到此为止：超时那样也会卡死，所以继续关着。没卡死：用 kario-bsp 的 `PHONE_QCM6490_SYNC_STATE_TIMEOUT = "1"` 编的镜像开一次机（自己写一个不进 git 的 kas 覆盖文件，`local_conf_header:` 里写这一行，在 `KASEXTRA` 里放在 `yocto/kas/local-bsp.yml` 后面；照 §3.2 刷）：`grep -o fw_devlink.sync_state=timeout /proc/cmdline`；`dmesg | grep -E 'Timed out. Forcing sync_state|sync_state\(\) pending'`（每个等过的提供者一行 `Timed out. Forcing sync_state()`，没有 `pending`）；§10.1 查 `state_synced` 的 `grep` 什么也不列；然后挂起一小时。这一次开机定机器的默认：开机和这一小时都没卡死，`aosd`、`cxsd` 涨了、电流降了，就由负责人打开（kario-bsp 默认改成 `"1"`，或者产品的层设）；卡死了或者什么都没变，就继续关着，把卡死前最后一行 `Forcing` 的提供者记进 [28](28-battery.md) §13.2。(2) LPASS 的票：用 kario-bsp 的 `PHONE_QCM6490_LPASS_PM = "1"` 编的镜像（覆盖文件和 (1) 一样，`local_conf_header:` 里写这一行，在 `KASEXTRA` 里放在 `yocto/kas/local-bsp.yml` 后面；照 §3.2 刷）和今天的镜像各开一次机、各挂起一小时（三个编解码宏有 `suppress_bind_attrs`，从 sysfs 解绑不了，所以比的是两个镜像）。什么也不放的时候：`grep . /sys/kernel/debug/clk/LPASS_HW_*/clk_prepare_count`（带着变量是 0 和 0；今天的镜像参考机是 4 和 4，翻盖 1 和 1）；`cat /sys/bus/platform/devices/33c0000.pinctrl/power/runtime_status` 和 `for d in va_macro rx_macro tx_macro qcom-soundwire; do grep -H . /sys/bus/platform/drivers/$d/*/power/runtime_status; done`（带着变量都是 `suspended`；SoundWire 控制器要是一直 `active`，它的宏就跟着醒着，票也放不掉）；然后放音乐、打一个电话、两个麦克风各录一段，每样之前先放着一分钟，都还要好用；再挂起一小时，记 `qcom_stats` 的 `adsp`、`aosd`、`cxsd` 和电流。这两次开机定机器的默认：带着变量时两票是 0、声音都好用、电流降了，就由负责人打开（kario-bsp 默认改成 `"1"`，或者产品的层设）；放一会儿以后没声音了（先怀疑 LPASS 断电时 LPI 引脚的设置没保住），或者什么都没变，就继续关着，记进 [28](28-battery.md) §13.2。0017 是 Kario 自己的补丁（`Upstream-Status: Pending`），板子上这样证明了以后再发给上游。(3) UFS 在 CX 上的票（2026-12-19 加，kario-bsp 的 0018，[28](28-battery.md) §13.2「QCM6490 的电源路径」的「运行时 PM 和别的」）：用 kario-bsp 的 `PHONE_QCM6490_UFS_OPP = "1"` 编的镜像（覆盖文件和 (1) 一样，`local_conf_header:` 里写这一行；(1) 没卡死的话，同一个覆盖文件里也写上 (1) 的 `PHONE_QCM6490_SYNC_STATE_TIMEOUT = "1"`；照 §3.2 刷）和同一个镜像不带这一行的各开一次机、各挂起一小时。rpmhpd 到它的 `sync_state` 以前都把 CX 放在最高档，所以 (1) 没走通以前这一小时什么也看不出来，(1) 卡死了 (3) 就先等着。挂起以前：`cat /sys/bus/platform/devices/1d84000.ufshc/power/runtime_status`（`active` 才是 0018 管的情形：genpd 在运行时挂起时放掉 UFS 的档，系统挂起时不放；每次挂起时都是 `suspended`，0018 就什么也不改，这一夜照实记下来）。这一小时前后：`grep . /sys/kernel/debug/qcom_stats/cxsd /sys/kernel/debug/qcom_stats/aosd` 和电流。醒来以后：`dmesg | grep -i ufs` 里没有 UFS 的错，手机还读得写得（`dd if=/dev/urandom of=/var/lib/phone/ufs-ab bs=1M count=64 conv=fsync && sha256sum /var/lib/phone/ufs-ab && echo 3 > /proc/sys/vm/drop_caches && sha256sum /var/lib/phone/ufs-ab; rm /var/lib/phone/ufs-ab`，两次的 sha256 一样）。这两次开机定机器的默认：带着变量时 `cxsd` 涨了、电流降了、UFS 没事，就由负责人打开（kario-bsp 默认改成 `"1"`，或者产品的层设）；不然就继续关着，记进 [28](28-battery.md) §13.2。(4) RPMh 的 TX done（2026-12-19 加，kario-bsp 的 0019，[28](28-battery.md) §13.2 同一项）：§10.3 的每一夜、每个对照小时，重启以前 `dmesg | grep -B2 -A12 'WARNING:.*rpmh'`（今天的内核上 TX done 10 秒没来，`rpmh_write()` 报一个 `WARN_ON`、返回 -110，把 RSC 还拿着的请求还回去，晚到的 TX done 就用了释放过的内存）；重启以后看 pstore 留下的日志里有没有死在 `rpmh_tx_done` 里的（`grep -l rpmh_tx_done /sys/fs/pstore/*`；kario-bsp 给这几部手机的设备树（它的 0001）和 6.18.54 的 `sc7280.dtsi` 都没有留 `ramoops` 的内存：`/sys/fs/pstore` 是空的就看 §2.1 调试串口的日志）。哪一样看到了，以后的夜里用覆盖文件里再加上 `PHONE_QCM6490_RPMH_WAIT = "1"` 编的镜像：`dmesg | grep 'no TX done'`（`rpmh: no TX done after 10000 ms for addr …, waiting`），再看发请求的代码接着走了（它后面没有别的错，手机照常），还是跟着来了 hung task 的警告（`dmesg | grep -A20 'blocked for more than'`）。两台机器的默认（6T 的 0008 也是这个问题）由负责人定（owner-questions 2026-12-18 18:45 第 4 条：宁可卡住，也不用释放过的内存）。引导程序留下的 `ALC` 那一票没有对照小时，和 §10.1 一样只列出来（`grep -w ALC /sys/kernel/debug/cmd-db`）：kario-bsp 里没有撤它的补丁。
- 跑，充电器的通知（2026-12-18 加，kario-bsp 的 0013，[28](28-battery.md) §13.2「QCM6490 的电源路径」的「充电器叫醒」；**未上真机**）：拔着线的那一夜，睡前和早上各用 `grep -H . /sys/class/wakeup/wakeup*/name` 找到唤醒源 `qcom-battmgr-bat` 和 `pmic_glink.power-supply.0`，记下它们目录里的 `event_count`；另一夜插着充电器过夜，早上一样记 `pmic_glink.power-supply.0` 的 `event_count`，再用 `journalctl -b | grep 'sleep: woke after' | grep -c pmic_glink.power-supply.0` 数它叫醒了手机几次。
- 应该：待机报告的「Budget」一节对着 SKU 的 `[battery]`（九宫格、全键盘 2500 mAh 七天轻度使用，翻盖 1800 mAh 三天轻度使用、七天待机）；挂起时的电流在 Quectel 手册 SG560D-CE 的数（表 60，寻呼周期 1.28 秒：驻留 LTE-FDD 5.49 mA，LTE-TDD 5.56 mA，看手机驻留的是哪种）加 0.5 mA 以内（[24](24-sku-framework.md) §9.10.10 第 1 条）。这条过了不等于一周：加 0.5 mA 时 2500 mAh 的直板轻度使用约 6.9 天（[28](28-battery.md) §13.1 的公式，深度待机）。
- 应该，完整的数（**估计**，[28](28-battery.md) §13.1、§13.4）：2500 mAh 轻度使用一周，挂起时最多只能 5.85 mA，比模组的 5.49 mA 只多 0.36 mA；多 0.5、1、2、5 mA，轻度使用就是 6.9、6.7、6.2、5.2 天。今天的内核上（**推断**）SoC 既进不了 AOSS 睡眠也进不了 CX 塌缩，电流是 6T 那样的底（那里 33 到 38 mA），远远超过；对照 (1)、(2)、(3) 量出其中每样占多少：(1) 以后 `aosd`、`cxsd` 涨了、电流降了，怪 `sync_state`；(2) 以后是这样，怪 LPASS 的票；(3) 开着时 `cxsd` 涨了、电流降了，是 UFS 在 CX 上的票；三个以后都没有，就是引导程序的 `ALC` 那一票或者还没看到的东西（晶振那一行、`runtime-active`）。
- 应该，充电器的通知（**推断**）：`qcom-battmgr-bat` 的 `event_count` 涨的数除以小时数，是固件每小时报几次电量，这些都不叫醒手机；拔着线的一夜 `pmic_glink.power-supply.0` 的 `event_count` 一直是 0：每涨一个都是没插充电器时来的一个通知，也是一次唤醒（每天一次约 0.003 mA，一天 96 次 0.29 mA，[24](24-sku-framework.md) §9.10.10「哪些情况会达不到」）。插着充电器的那一夜，它叫醒手机的次数记下来（那些电是充电器出的，不是电池）。
- 证据：`standby-report.txt`、`standby-current.txt`（量的条件和数：驻留的制式、频段、网络给的寻呼周期，和电流一起记）；`ab-syncstate.txt`、`ab-sound.txt`（每个对照小时的待机报告 zip、前后的 `qcom_stats` 和电流；`ab-syncstate.txt` 还有带着那个变量那次开机的 `/proc/cmdline`、`Forcing sync_state` 那几行和 `state_synced` 的列表；`ab-sound.txt` 还有两次开机各自的 `LPASS_HW_*` 计数、`runtime_status` 和放音、通话、录音好不好用）；`ab-ufsopp.txt`（两次开机各自的 `runtime_status`、一小时前后的 `qcom_stats`、电流，和 `dmesg` 里 UFS 的那几行）；`rpmh-timeouts.txt`（`WARNING` 和 `no TX done` 那几行，每行记下是哪一夜的）；`charger-notifications.txt`（两夜每个唤醒源睡前、早上的 `event_count`，插着充电器那一夜叫醒的次数）。
- 记到：[28](28-battery.md) §5.2 的状态（**未上真机**）、[28](28-battery.md) §13.4 表（加一列 QCM6490）；[24](24-sku-framework.md) §9.10.10 的表（照量的数改，**估计**换成量的）；[28](28-battery.md) §13.2「QCM6490 的电源路径」（每个对照小时动了什么；(3)、(4) 记在它的「运行时 PM 和别的」）；充电器的通知记到 [28](28-battery.md) §13.2「QCM6490 的电源路径」的「充电器叫醒」和 §10「QCM6490 的手机」的「唤醒」、[24](24-sku-framework.md) §9.10.10「软件上必须成立的」第 2 条（没插充电器时有通知，就照量的次数加进「哪些情况会达不到」）；量的数交给负责人记进验证基线（§1.3）。
- 不要：量的时候接着 USB 或串口的电源脚；把一夜的数直接当成七天的结论（写清条件）；像 6T 那样把 ADSP 停一小时（[47](47-6t-checklist-part1.md) §14.19）：QCM6490 上电池的电量计、充电和 USB-C（`pmic_glink`）也在它上面跑。

## 11. NFC 和 eSE（SN220）

这一节的驱动和设备树在 kario-bsp 2026-12-14 合进去的版本里（配方 `nxpnfc`、内核补丁 0006，[24](24-sku-framework.md) §9.14.6），照 kario-bsp 的 README「NFC bring-up checklist」写的。只在装了 SN220 的直板上做（九宫格、全键盘，板子文件 `qcm6490-ref`）；翻盖的树没有 NFC 的节点（[24](24-sku-framework.md) §9.14.4），跳过这一节。镜像里没有 i2c-tools：要 `i2cdetect` 时用自己的镜像加 `IMAGE_INSTALL:append = " i2c-tools"`。

### 11.1 驱动、两个节点、设备树和时钟

- 跑：`lsmod | grep -e nfc_i2c -e p73`；`modinfo -F signer nfc_i2c`、`modinfo -F signer p73`；`dmesg | grep -i -e nfc -e p61 -e p73`；`readlink /sys/bus/i2c/devices/9-0028/driver`；`i2cdetect -y 9`（要 i2c-tools，上面）；`ls -l /dev/nxp-nci /dev/p73`；`mount -t debugfs none /sys/kernel/debug`（§10.1 挂过就不用），`grep -e 'gpio89 ' -e 'gpio91 ' -e 'gpio92 ' /sys/kernel/debug/gpio`。对着原理图看 SN220 的时钟：晶振，还是模组给的时钟、用 CLKREQ（GPIO 91）请求；eSE 的 SPI 能跑多快。
- 应该：两个模块都加载了（`p73` 依赖 `nfc_i2c`），签名者是 `Kario kernel modules (development)`；dmesg 没有探测的错误（SPI 核心可能说 `SPI driver p73 has no spi_device_id for nxp,p61`：不碍事，它按 `spi:p61` 绑定）；`9-0028` 的驱动是 NXP 的，不是主线的 `nxp-nci_i2c`（机型的内核不编它）；`i2cdetect` 在 28 显示 `UU`（驱动占着）；`/dev/nxp-nci` 和 `/dev/p73` 都是 `crw-rw----`、root 的、组 phone-nfcd（kario 的 udev 规则；`p73` 那一行 2026-12-15 才加，更早的镜像上它是 `crw-------`、root 的）。GPIO 89（中断）是带下拉的输入，92（VEN）是输出、高电平（驱动探测时就给控制器上电，nfcd 不用 ioctl），91 是带下拉的输入（补丁 0006 先这样写）：用晶振时 91 就这样闲着；用模组的时钟时 CLKREQ 要另写引脚状态和时钟（kario-bsp 改）。eSE 的 SPI 现在是 8 MHz（NXP 的驱动最多 25 MHz），也是先定的，原理图和 NXP 的资料说的不一样就记下来。
- 证据：`nfc-driver.txt`（`dmesg` 只摘 NFC 的几行）。
- 记到：[24](24-sku-framework.md) §9.3 表「NFC 和安全芯片」一行（**未上真机**）；[24](24-sku-framework.md) §9.14.6 kario-bsp 那一条（**未上真机**；「还开着的」里的时钟、CLKREQ、SPI 的频率照原理图改）；[24](24-sku-framework.md) §9.14.3 表「I2C」「中断」「使能」「时钟」「eSE 的 SPI」几行（**未验证**）。
- 不要：探测不到时改设备树的脚号、电平去试（先对原理图，§1.1）；nfcd 开着节点时 `rmmod nfc_i2c`（NXP 的驱动这时移除不干净）。

### 11.2 nfcd 停着时经 `/dev/nxp-nci` 复位控制器

- 跑：`systemctl stop phone-nfcd`；照下面发 NCI 的 CORE_RESET，读回应和通知（`<n>` 是通知头的第 3 个字节，`hexdump` 打的是十六进制，换成十进制填）；完了 `systemctl start phone-nfcd`。

```sh
exec 3<>/dev/nxp-nci
printf '\040\000\001\001' >&3                      # CORE_RESET_CMD，重置配置
dd bs=4 count=1 <&3 2>/dev/null | hexdump -v -e '/1 "%02x "'; echo      # 40 00 01 00：CORE_RESET_RSP，成功
dd bs=3 count=1 <&3 2>/dev/null | hexdump -v -e '/1 "%02x "'; echo      # 60 00 <n>：CORE_RESET_NTF 的头
dd bs=<n> count=1 <&3 2>/dev/null | hexdump -v -e '/1 "%02x "'; echo    # 原因、配置、NCI 版本、厂商号、固件版本
exec 3>&-
```

- 应该：回应是 `40 00 01 00`；通知头是 `60 00 <n>`，负载的第 3 个字节是 NCI 版本 `20`（2.0），第 4 个是厂商号 `04`（NXP，nfcd 按它给芯片起名，[30](30-nfc.md) §6.4），最后几个是固件的版本（记下来：负责人定固件时要，[24](24-sku-framework.md) §9.14.6）。`dd` 一直不返回：中断没来，看 §11.1 的 GPIO 89、92。
- 证据：`nfc-core-reset.txt`（三次读到的字节）。
- 记到：[24](24-sku-framework.md) §9.14.6 kario-bsp 那一条（**未上真机**）和固件那一条（写上出厂固件的版本）；[30](30-nfc.md) §8.2（NCI 后端只对着假控制器测过）。
- 不要：nfcd 开着时发（两边抢同一个包）；发 `NFC_SET_PWR` 的 ioctl、让控制器进下载模式（板子没接下载脚，固件要不要下载等负责人定，[24](24-sku-framework.md) §9.14.6；进了下载模式出不来时要 NXP 的固件库才救得回来）。

### 11.3 nfcd、控制器后面的芯片、读卡和唤醒

- 跑：NFC 开着时（设置 › 更多连接 › NFC），`systemctl start phone-nfcd`；`cat /sys/dev/char/$(cat /sys/class/nxpnfc/nxp-nci/dev)/device/power/wakeup`；`journalctl -u phone-nfcd`；设置 › 更多连接 › NFC 最后一行的控制器名（[30](30-nfc.md) §5）。插一张支持 SWP 的 SIM 卡（运营商的 NFC SIM 卡、超级 SIM 卡）再看一次，有第二个卡座时两张都插；再换一张普通的卡看一次。卡包里「添加门禁卡」，拿一张门禁卡贴在背面的线圈上读。挂起（§10.1 的做法）以后拿读卡器（另一部手机的读卡模式，或者门禁的读卡器）靠近，醒了 `cat /sys/power/pm_wakeup_irq`，对着 `/proc/interrupts` 看是哪个中断。关掉 NFC：先在设置 › 更多连接 › NFC 关掉开关，再看一次 `power/wakeup`，挂起几次；再 `systemctl stop phone-nfcd`，再看一次，再挂起几次；每次比 `cat /sys/power/suspend_stats/fail` 前后。
- 应该：NFC 开着时 `power/wakeup` 是 `enabled`（nfcd 的 `WakeSource` 写的；kario-bsp 的补丁 0001 让 `device` 是 I2C 设备 `9-0028`）。nfcd 的日志里控制器初始化了；NFCEE 有 `0xC0`（eSE，`eSE1`），插着支持 SWP 的卡时有 `0x80`（`SIM1`），第二张时还有 `0x81`（`SIM2`）；控制器名是「secure elements eSE1 (NFCEE C0), SIM1 (NFCEE 80)」那样。普通的卡上 `0x80` 是不在、还是启用不了，记下来。门禁卡读到了（NCI 上只读得到 UID，[30](30-nfc.md) §8.1）。挂起的手机被读卡器的场叫醒，`pm_wakeup_irq` 是控制器的中断（GPIO 89）。NFC 关着（两种关法）时 `power/wakeup` 是 `disabled`（nfcd 写的，[30](30-nfc.md) §8.2），手机照样挂起、一直睡着，`fail` 不涨，读卡器的场也叫不醒它：i2c-core 从探测起就为 `wakeup-source` 开了控制器的唤醒中断，不写 `disabled` 的话控制器一直拉高中断就会让每次挂起都失败；失败了照实记下是哪种关法。
- 证据：`nfc-nfcd.txt`（`power/wakeup`，nfcd 日志里控制器和 NFCEE 的几行，每种 SIM 卡时的控制器名）、`nfc-wake.txt`（读没读到卡、`pm_wakeup_irq`、NFC 关着时挂起前后的 `suspend_stats`）。
- 记到：[30](30-nfc.md) §6.4「每块芯片有名字」一条（SN220 上实际列出哪些 ID **未验证**）；[30](30-nfc.md) §8.3「硬件要做到的」（场中断是唤醒源，**未上真机**）；[24](24-sku-framework.md) §9.14.5 给 NXP 的第 4 个问题（NFCEE 的 ID）；[24](24-sku-framework.md) §9.3 表「NFC 和安全芯片」一行；板子文件的 `unverified` 删 `nfc`（读到了卡、NFCEE 对了以后）。
- 不要：拿真的闸机、POS 机试付款（eSE、SIM 卡里没有发卡方装的卡，[30](30-nfc.md) §10）；把卡的 UID、SIM 卡的 ICCID 写进证据（§1.3）。

### 11.4 经 SPI 到 eSE：ATR、ISD 和 `se.readers`

nfcd 经 eSE 自己的 SPI 开通道是 2026-12-15 写的，只对着假 eSE 测过（[30](30-nfc.md) §6.4「应用经 SPI 到真 eSE」，**未上真机**）；这一步是它第一次碰真芯片。要 2026-12-15 以后的镜像（板子文件写了 `nfc_ese`，udev 规则有 `p73`，§11.1）。

- 跑：`systemctl stop phone-nfcd`；`phone-nfcd --probe-ese`（照 `sku.json` 的 `nfc_ese` 开 `/dev/p73`，读 ATR，在一个逻辑通道上 SELECT ISD）；`systemctl start phone-nfcd`；`journalctl -u phone-nfcd -b | grep eSE1`。开发者模式装上 Transit SE Sample（`examples/setransit`）、打开它：它经 `se.readers` 拿第一块芯片，开会话，开它钱包 applet 的通道。
- 应该：`--probe-ese` 几秒内打出两行：`ATR` 后面是 ATR 的十六进制（NXP 的格式：头 5 个字节是厂商号，第 9、10 个是 BWT 的毫秒数，第 14 个是默认 IFSC），`ISD` 后面是 ISD 对 SELECT 的回答，`6F` 开头、`9000` 结尾。nfcd 的日志里没有 `eSE1:` 开头的错误。示例应用写的不是「no such secure element」（那是 nfcd 没到 eSE），而是 eSE 自己的回答：出厂的 eSE 里没有这个钱包 applet，ARA-M 里多半也没有给它的规则，所以是「Refused: the secure element's access rules do not let this app reach the applet」或「…no such applet in the secure element」。这就说明 `se.readers` 列出了在的 `eSE1`，规则和通道都经 SPI 到了 eSE。
- 证据：`nfc-ese.txt`（`--probe-ese` 打的两行，日志里 `eSE1` 的几行，示例应用写的那一句）。
- 记到：[30](30-nfc.md) §6.4「应用经 SPI 到真 eSE」（真 ATR 的格式和 BWT；「没验证的」里对上的删掉）；[24](24-sku-framework.md) §9.14.6 phone-nfcd 那一条；板子文件的 `unverified` 删 `nfc_ese`（ATR 读到了、ISD 答了以后）。
- 不对时：说设备忙：phone-nfcd 没停，或别的进程开着 `/dev/p73`。说 eSE 没按时答（`did not answer in time`）：看 §11.1 的 `/dev/p73`、dmesg 里的 `p61` 和 SPI 的频率，过 3 秒再跑一次（每次 eSE 不答接口复位时，它都经控制器冷复位 eSE 再试一次，NFC 驱动 3 秒内只做一次冷复位）。说链路坏了（`broke down`）或 ATR 的格式不像上面：记下打出的整句和 ATR，交给 kario（NXP 的帧、BWT 和真芯片对不上，[30](30-nfc.md) §6.4）。说 `the ISD's SELECT: no such applet`（ISD 回答了 `6A82` 或 `6999`）：这块 eSE 不让在逻辑通道上选 ISD，链路本身是好的，记下来，再看示例应用那一步。
- 不要：phone-nfcd 开着时跑 `--probe-ese`（设备同时只能一个进程开着，nfcd 的 eSE 通道会断）；往 ISD 发 SELECT 以外的命令（INSTALL、PUT KEY、DELETE 要发卡方的密钥，出错多了 ISD 会锁卡，[30](30-nfc.md) §6.3）。

## 12. 工厂包和工厂模式

### 12.1 工厂包对着 Quectel 的分区表

- 跑：电脑上 `python3 tools/sku.py check --partition-xml qcm6490-ref <partition.xml>`；用 Quectel 的 `ptool.py` 照同一份 `partition.xml` 出 `rawprogram<N>.xml`、`patch<N>.xml`、`gpt_main<N>.bin`、`gpt_backup<N>.bin`；`python3 tools/factorypkg.py --board qcm6490-ref --partition-xml <partition.xml> --rawprogram <rawprogram0.xml> … --deploy <WORK>/build/tmp/deploy/images/kario-qcm6490 --vendor-rows <出包的目录>`（参数照 `tools/factorypkg.py` 开头的说明）。
- 应该：包出来了，没有拒绝（禁写名单里的分区、比分区大的映像、缺的行都会拒）；每个 `kario-rawprogram<LUN>.xml` 的扇区和 ptool 的那一行一样；带 `--vendor-rows` 时方案商的 `rawprogram` 里 Kario 那几行的文件名是空的；还缺 ptool 同一次出的 `gpt_main<N>.bin`、`gpt_backup<N>.bin`、`patch<N>.xml`（**未实现**），从 ptool 的输出拿。
- 证据：`factorypkg.txt`（命令、输出、包的 `SHA256SUMS`）。
- 记到：[43](43-phone-partitions.md) §8.5「产线怎么写进去」的工厂包一条（还没从真的构建出过包；产线的工具认不认这些行，**未核实**）。
- 不要：包里放禁写名单里的分区；改 ptool 出的扇区。

### 12.2 用 EDL 刷工厂包

- 跑：板子进 EDL；用 Quectel 的 firehose 引导程序和 qdl（或 Quectel 的工具）只跑包里的 `rawprogram` 和 `patch`，不跑方案商原来的那几份：`qdl --storage=ufs <prog_firehose_*.elf> <rawprogram*.xml> <patch*.xml>`（SG560D 是 UFS，[24](24-sku-framework.md) §9.2.2；§4.1）。刷完开机。
- 应该：Kario 的每个分区只写一次；`persist`、EFS、`devinfo`、`frp` 不动（刷完和 §2.3 的备份比哈希）；开机进工厂模式（§12.3）。
- 证据：`edl-flash.log`、`edl-after.txt`（刷完以后几个不该动的分区的哈希，和备份比）。
- 记到：[43](43-phone-partitions.md) §8.6 表「分区表和映像」一行（产线的工具认不认**未核实**）；[43](43-phone-partitions.md) §8.8.4 表「工厂包」一行（要板子才知道的：产线的工具认它）。
- 不要：同时跑方案商原来的 `rawprogram` 和包里的（Kario 的分区写两次，同名的文件还可能顶掉）；在熔丝没烧的样板上试 VIP 的签名摘要表（那是烧了熔丝以后的，[43](43-phone-partitions.md) §8.5）。

### 12.3 工厂模式和出厂标记

- 跑：刚刷完、没有出厂标记的开机（§12.2，或 §3.2 的第一次开机）：`cat /proc/cmdline`；`ls -l /var/lib/phone/factory/`；`phone-factory-test --auto --out /tmp/factory-auto.json; echo exit=$?`（照 [47](47-6t-checklist-part1.md) §14.24 的做法）；工厂画面上逐项试（SKU 的计划里有 `audio.ucm` 和 `microphone`，[24](24-sku-framework.md) §9.13.3）；`fastboot getvar slot-successful:<槽>`。最后 `fastboot oem kario-ship`，开机。
- 应该：命令行有 `kario.factory=1`；Shell 只有工厂测试的画面（[31](31-lock-and-biometrics.md) §13.4）；`phone-factory-test` 按这个 SKU 的计划跑完（[40](40-testing.md) §10）；工厂画面起来以后槽标成好的（[43](43-phone-partitions.md) §8.2）；`oem kario-ship` 以后不再进工厂模式。
- 证据：`factory-mode.txt`、`factory-auto.json`（只放在结果目录里）。
- 记到：[40](40-testing.md) §10.6（一加 6T 那一行是**未上真机**，加一行 QCM6490 参考机）；[43](43-phone-partitions.md) §8.2 表「工厂、救援的开机」一行、[43](43-phone-partitions.md) §8.6 表「出厂标记」一行。
- 不要：让这块板子接真的工站、领真的设备证书：测试钥匙的板子锁着也是绿色，产品的 CA 会给它发证书（[43](43-phone-partitions.md) §8.6 表「设备证书」一行）。

## 13. 网页里的视频：Venus 和 MP4 网页

负责人 2026-12-19 的决定：QCM6490 的产品上也要放 B 站的手机网页，H.264、HEVC 由 SoC 解码（[14](14-tui-route-and-app-framework.md) §5「网页里的视频」；开发机的容器和 QEMU ✓；**未上板子**）。三台参考机的 SKU 2026-12-19 起写明 `web = true`（[24](24-sku-framework.md) §9.12），`make sku` 编出的镜像就带网页视图和网页里的视频。板子要什么，照源码（这一节跑过以前都是**推断**）：6.18.54 的内核编进 `CONFIG_VIDEO_QCOM_VENUS=m`（arm64 的 defconfig 就有，`phone-qcom.cfg` 守着它，`tools/sku.py` 拿板子的视频编解码器部件对着查），机器装上所有的模块（`kernel-modules`）；6.18.54 里认 `qcom,sc7280-venus` 的只有 venus（7.1 起 iris 也认，那时两个驱动都会去认这个节点；两个驱动的解码节点 udev 都交给网页视图）。Venus 加载节点的 `firmware-name`，叠加层写的是 `qcom/qcm6490/kario-ref/venus.mbn`（没有的话是 `qcom/vpu-2.0/venus.mbn`），经 TrustZone（PAS）启动它，TrustZone 只认给模组签过名的：由 Quectel 交付（§1.1；[24](24-sku-framework.md) §9.2.4 第 12 条）。

### 13.1 Venus 起来：驱动、固件、解码器的节点

- 跑：§1.1 那一行编的镜像（SKU 自己带网页视图，不用再接 `yocto/kas/webview.yml`；翻盖机用翻盖机的 SKU），Venus 的固件照 §1.1 装好，照 §3.2 刷。构建时的固件检查（`phone-fwcheck`，清单的样子见 [24](24-sku-framework.md) §9.12）放进证据。板子上：

  ```
  lsmod | grep -E '^(venus|iris)'
  dmesg | grep -i -E 'venus|iris|aa00000|video-codec' | tail -30
  for v in /sys/class/video4linux/video*; do echo "${v##*/} $(cat $v/name)"; done
  ls -l /dev/video*; grep phone-videodec /etc/group
  tr -c '[:print:]' '\n' < /lib/firmware/qcom/qcm6490/kario-ref/venus.mbn | grep -m 3 -E 'VERSION|VIDEO\.'
  ```

- 应该（照 6.18.54 的源码**推断**）：构建时的检查里 `video-codec@aa00000 (venus)` 没有 `MISSING` 行；`venus_core`、`venus_dec`、`venus_enc` 加载了，没有 iris；`dmesg` 里 `aa00000.video-codec` 没有固件、PAS 或者 `hfi` 的错；两个 video4linux 设备，`qcom-venus-decoder` 和 `qcom-venus-encoder`；解码器的节点 `crw-rw----`、属 `root phone-videodec`，编码器的不在这个组；`phone-videodec:x:9820:`；固件的版本字符串（记下来）。
- 证据：`venus.txt`（连同固件检查的那几行）。
- 记到：[24](24-sku-framework.md) §9.3 表里「视频编解码」那一行（它的**未上板子**，和哪个驱动、哪个文件的「**推断**」）；[24](24-sku-framework.md) §9.2.4 第 12 条（这个文件在 Quectel 交付里叫什么、哪一版、6.18 的 venus 起不起得来它）。
- 不要：把 Quectel 的 `venus.mbn` 放进仓库或者结果目录（它是给模组签的，不是 Kario 能发布的）；没有那两个 video4linux 设备就往 13.2 走。

### 13.2 B 站的手机网页、MSE 上的 DASH 和 HLS 放得出来，带声音

- 跑：在这块板子上做 [45](45-6t-checklist.md) §14.136 的第 2 到 5 步（同样的网页，`http://127.0.0.1:8791/web-test/mp4/`；这个镜像里 `systemctl is-active phone-chatsrv` 写 `active`），地址用 QWERTY 的键或者九宫格的键输入；声音要 ADSP 的固件和 §7.1 的声卡。然后板子有网的话（§6.2 的移动数据，或者 Wi-Fi），在 B 站的手机站（`https://m.bilibili.com/`）放一个视频 30 秒，不登录。
- 应该：标题 `MP4 played: H.264+AAC`、`MSE played: HEVC+AAC`、`HLS played: H.264+AAC`，画面在动，声卡起来了的话听得到音；Shell 那一行 `web process for com.phone.browser: pid N (memory M MB, …video decoder /dev/videoN)` 写的是 13.1 的解码器节点；B 站的视频有画面有声音（**推断**，和 6T 上一样）。
- 证据：`webvideo.txt`（[45](45-6t-checklist.md) §14.136 第 4 步的那几行和每页最后的标题），屏幕的照片。
- 记到：[24](24-sku-framework.md) §9.12 的「网页里的视频」那一条和 [14](14-tui-route-and-app-framework.md) §5「网页里的视频」（QCM6490 的「**未上真机**」），中文和英文一起改；带网页视图的镜像多大、`super` 还剩多少（[43](43-phone-partitions.md)；这块板子第一个带它的镜像）。
- 不要：在网站上登录。

## 14. 还没写进这份清单的、第一块板子答不了的

- 还没写的项（各自一步，写法照上面）：Wi-Fi 和蓝牙（WCN6750）、两颗摄像头和对焦、光线距离、加速度计和振动（都在 [24](24-sku-framework.md) §9.3 的表里，**未验证**）、3.5 mm 耳机（Kario **未实现**，[24](24-sku-framework.md) §9.13.4 第 5 条）、phone-paint 的 GPU 路（`paint_gpu` 是 `off`，[24](24-sku-framework.md) §9.12；网页在 GPU 上合成是 §5.5）、系统更新的整条路（[47](47-6t-checklist-part1.md) §14.13，本清单的 §3.4 只装了一次更新包）、上次重启的原因和 pstore（[45](45-6t-checklist.md) §14.52）。
- 第一块板子答不了的：烧了熔丝的整条链（Sectools、HSM 里的 OEM 密钥、VIP 的摘要表，[43](43-phone-partitions.md) §8.8.4 表「熔丝、OEM 签的整条链」「签名」两行）；翻盖的外屏画面和 OK 键的指纹（Kario **未实现**，[24](24-sku-framework.md) §9.10.9、§9.10.5）；通话的声音（等内核的 q6voice，§7.3）；关机充电（§9.3，abl-kario 的 0010 没编过）；看门狗（等 Gunyah 的驱动，§4.4）；应用经 OMAPI 到 eSE（nfcd 经 `/dev/p73` 的通道 Kario **未实现**，[30](30-nfc.md) §6.4）。
