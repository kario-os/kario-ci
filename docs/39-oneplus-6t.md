# OnePlus 6T（fajita）：Kario 的第一台真机

> 一加 6T（骁龙 845，代号 fajita）上跑 Kario：买什么，手机怎么准备，镜像怎么构建，先用 `fastboot boot` 试、再刷入，没有串口怎么调试，开机后先查什么，怎么回到 Android，还有什么没做。设备支持照 Nura（原 postmarketOS，2026-09 改名）的做法：内核、配置、固件、声音配置都取自 Nura 用的同一份，见 §12。
> 状态：在开发机上（2026-11-18，RHEL 8，x86-64，kas-container）构建出了启动镜像和 userdata 镜像（§4，SKU `oneplus-fajita-t9`，镜像里的 `sku.json` 是这台手机的屏幕和 4.5 倍）。检查过：`unpack_bootimg` 读出的头（版本 0、页 4096、偏移、命令行）；启动镜像里的内核逐字节就是 `Image.gz` 接上 6T 的设备树（`dtc` 读出 “OnePlus 6T”、S6E3FC2X01 面板）；Kario 配置片段的 134 项在最终的内核配置里一项不少；根文件系统里该启用的服务都启用了，设备树点名的每个固件文件都在；`e2fsck` 没有问题；sparse 镜像还原后与 ext4 一样；`phone-abslot` 在磁盘镜像上测过（kario-bsp 的 `tests/abslot-test.py`），`fajita-flash.sh` 对着假的 fastboot 跑过。2026-11-21 一台 6T 在另一台电脑上做了准备（§9.1：分区备份，OxygenOS 11 上 TWRP 用不了，`boot_a` 里是 Nura 的启动镜像），2026-11-22 起 Kario 在它上面跑过：先是 Nura 上的 chroot；2026-11-24 第一次刷整机固件（`0befb13` 的镜像），刷入成功，开机每次都回到 fastboot，原因当天在手机上查明：ABL 追加的 `root=` 让内核挂上了 Android 的 system 分区（改法在 §1「为什么要 initramfs」，怎么查的、下次起不来照做，在 §8.2）；同一天改过的镜像（`d4856a3`）起来了，之后 2026-11-25 起又刷了多轮（报告 006 到 018；011 是 `bd0a31d` 的内测镜像，那天还试了一次回 OxygenOS，没成，§9），记在 §16 和 [47](47-6t-checklist-part1.md)、[45](45-6t-checklist.md) §14 的各项里。6T 的机器、内核、固件和高通的胶水 2026-11-27 起在 kario-bsp 里，镜像照 `yocto/kas/phone-fajita.yml` 钉的提交构建（§10）。除了 §9.1、§16 和各节写明了报告号的，本文关于手机上行为的说法都**未上真机**；要到手机上核对的事列在 [47](47-6t-checklist-part1.md)、[45](45-6t-checklist.md) §14。

## 1. 一览

| 项 | 做法 |
|----|------|
| 启动 | 手机自带的 bootloader（ABL）直接加载 Android 启动镜像（头版本 0，页 4096，内核偏移 0x8000，ramdisk 0x01000000，tags 0x100，与 Nura 的 deviceinfo 一样），写进 `boot_a` 和 `boot_b` |
| 内核 | sdm845-mainline 的 `sdm845-7.1-rc1-r0`（Nura 的 linux-postmarketos-qcom-sdm845 用的标签），Nura 的配置加 Kario 的配置片段；`Image.gz` 后面接 `sdm845-oneplus-fajita.dtb`；强制 lockdown（integrity），只加载用构建目录的密钥签名的模块（§8.3） |
| 根文件系统 | 整个 `userdata` 分区就是一个 ext4（4 KiB 块，不再分区），由启动镜像里的 phone-initramfs 按分区名找到、读写挂上，不看命令行的 `root=`；第一次开机长到整个分区。这是默认的 userdata 布局；A/B 布局（根文件系统在 `system_a`、`system_b`，数据在 userdata）见 [43](43-phone-partitions.md) 和 §15，**未上真机** |
| A/B 槽 | 开机后 `phone-qcom-abslot` 把这次启动的槽在 GPT 属性里标成“启动成功”，bootloader 就不会数完次数退回另一个槽（A/B 布局里改由健康检查以后标，[43](43-phone-partitions.md) §3.5） |
| 调试 | USB 线上的串口控制台和 SSH（§7）；上一次开机的内核日志留在 ramoops 里 |
| 机型 | Yocto 机器 `oneplus-fajita`（kario-bsp 的 `meta-kario-sdm845/conf/machine/oneplus-fajita.conf`），kas 文件 `yocto/kas/phone-fajita.yml`，SKU `oneplus-fajita-t9`（板子 `sku/boards/oneplus-fajita.toml`，[24](24-sku-framework.md)） |

为什么要 initramfs（2026-11-24 改）：原来的启动镜像里只有一个空的 cpio，由内核按 `root=PARTLABEL=userdata` 自己挂根。这靠的是高通 ABL 的源码（SHIFT6mq 公开的那份，同为骁龙 845）：启动镜像自己的命令行里有 `root=` 时，ABL 不再追加系统分区的 `root=`、`skip_initramfs`、`ro init=/init` 和槽后缀。一加的 ABL 不是这样，2026-11-24 在那台 6T 上查明（做法在 §8.2）：

- ABL **总是**在它那一串 `androidboot.*` 里追加 `root=PARTUUID=<Android 的 system 分区>`，启动镜像自己的命令行里有没有 `root=` 都一样；内核以最后一个 `root=` 为准。
- 启动镜像的命令行里有 `root=` 时，ABL 不加 `skip_initramfs rootwait ro init=/init`，也不加 `androidboot.slot_suffix=_a`；没有时（Nura 的命令行）全都加。
- 失败那次的控制台（ramoops，热重启后读出来的）：内核挂上了 Android 的 system 分区，`/etc/init` 执行不了，跑的是 `/bin/init`（Android 的 init），它在第一阶段挂不上 selinuxfs，`InitFatalReboot: signal 6` 后重启进 bootloader：开机 17 秒回到 fastboot。
- 连续失败用完 a 槽的次数以后，ABL 把它标成不可启动（`slot-unbootable:a: yes`、`slot-retry-count:a: 0`），之后连 `fastboot boot` 任何镜像都是 `Load Error`，直到 `fastboot set_active a`（次数回到 7）。

Kario 的内核、设备树、UFS 和根文件系统都没问题：Kario 的内核换上 Nura 的 initramfs 就起来了，看得到 UFS（`sda1`…`sda17`）和完好的 userdata（`sda17`，`PARTLABEL=userdata`）。那次 busybox 的 `mount PARTLABEL=userdata` 失败说明不了内核：busybox 的 `mount` 本来就不认 `PARTLABEL=`，内核的挂根代码认（QEMU 上没有追加时内核照样按它挂上，§8.2）。

现在 userdata 布局的启动镜像也带 phone-initramfs（QEMU 和 A/B 布局用的同一个，[43](43-phone-partitions.md)），不再靠 ABL 怎么处理命令行：它从 ramdisk 里的 `/etc/phone/layout` 知道是 userdata 布局，按板子的分区表（`partitions.conf`，数据分区是 `userdata`）在 sysfs 里按分区名找（不要 udev；UFS 的几个单元先后出来，最多等 30 秒），没有干净卸载时先查一遍（`e2fsck`，[43](43-phone-partitions.md) §8.7，2026-11-30 起），读写挂上 ext4（挂不上读写时只读挂），`switch_root` 到 `/sbin/init`；命令行里的 `root=`、`init=`、`ro`、`skip_initramfs` 一概不用。它把整条 `/proc/cmdline`（ABL 追加的也在里面）和它做了什么写进内核日志（`phone-initramfs:` 开头的几行），下次开机在 pstore 和 `bringup-log` 里看得到（§8.2）。分区找不到、上面不是 ext4（Android 或 Nura 的数据）、没有 `/sbin/init` 时，写明原因，10 秒后重启（热重启，pstore 留着这次的日志）；它从不格式化 userdata。启动镜像自己的命令行还留着 `root=PARTLABEL=userdata`，谁也不读它：有它，ABL 就不加 `skip_initramfs`、`ro init=/init` 和 `androidboot.slot_suffix`（自己的 `root=` 照加）。没有槽后缀，`phone-abslot` 就把 GPT 里标成活动的那个槽当作这次启动的槽：ABL 启动的就是活动的槽，`fajita-flash.sh` 的 `flash`、`test` 也先把当前槽设为活动，所以 `phone-qcom-abslot` 照样标对槽（kario-bsp 的 `tests/abslot-test.py` 用那次 ABL 给的命令行测过）。`rootfstype`、`rootwait`、`rw` 是给自己挂根的内核的，去掉了。根文件系统里照旧有 fstab 的 `/` 行，让 systemd 第一次开机把 ext4 长到整个分区；`/init` 链接也还在，可它是给自己挂根的内核的，6T 上那样的内核挂的总是 ABL 给的 Android 分区，用不上了。UFS、GPT、ext4 都编进内核，initramfs 不需要模块。QEMU 上证过（`make yocto-userdata-test`：4096 字节扇区的 SCSI 盘上 6T 的分区名，命令行末尾照那次的样子模拟 ABL 追加的参数，§8.2）；2026-11-24 起 6T 就是这样开机的（§16.9）。

为什么不用 U-Boot + systemd-boot：Nura 现在给 sdm845 同时装 systemd-boot，那是给另刷了 U-Boot（UEFI）的人用的；用原厂 bootloader 时 Nura 刷的也是同样的 Android 启动镜像。多一层 U-Boot 就多一个要刷、要调的东西，第一台真机先用最少的。Kario 自己的引导规矩要一个 U-Boot（ABL 当启动镜像起它，不是 UEFI），018 起先只 `fastboot boot` 试（§5.1）。

两种测试，先后做，**都要先做 §3.5 的备份**（第一次往手机写任何东西之前），用同一个套件（`tools/phone-chroot/kario-phone.sh --sku oneplus-fajita-t9`，[24](24-sku-framework.md) §6.2）、同样的步骤、同样的结果；§13 是两者共同的步骤：

1. chroot：手机装 Nura，这台手机自己的镜像（§6 刷的那个）的根文件系统在它的内核上跑：应用、Shell、自测、兼容测试、像素自测、内存和耗电，用 Nura 的内核、屏幕、调制解调器和声音。
2. 整机（`--whole`）：手机启动我们自己的镜像（§5 先试、§6 刷入），内核、固件、启动和 A/B 槽都是我们的；同样的自测、兼容测试、像素自测、事实和结果，经它的 USB 控制台的网络（§7）。

回到 OxygenOS 见 §9；最坏的情况（进不了 fastboot）有 §3.4 的 MSM 下载工具，它之后用 §3.5 的备份把 IMEI 和校准数据写回去。

## 2. 买什么

- 一加 6T，国行 A6010 就行（和国际版是同一种硬件，只是出厂的系统是氢 OS）。8 GB 或 6 GB 内存都行。屏幕要好，碎屏或换过的屏可能不是原装面板。
- 键盘：**蓝牙键盘**，可有可无（报告 008 的测试者没有，之后的报告也没提到：这些轮用的是触摸屏和屏幕键盘；6T 配蓝牙键盘**未上真机**，[47](47-6t-checklist-part1.md) §14.7）。USB-C OTG 键盘现在用不了：主线设备树里 6T 的 USB 只做设备（`dr_mode = "peripheral"`），手机也不给 VBUS 供电；改成主机模式又会丢掉 §7 的 USB 控制台。Shell 一侧已经会当主机（放行、VBUS 预算、锁着时插上的键盘只输 PIN 码，[27](27-usb-typec.md) §2.1），6T 还缺（**未实现**，内核和板子文件在另一个仓库里改）：dwc3 改成 `dr_mode = "otg"` 加 `usb-role-switch`，PMI8998 的 Type-C 口驱动（主线的 `qcom_pmic_typec`，`CONFIG_TYPEC_QCOM_PMIC`；它在用的内核版本里认不认 PMI8998 要核对，**未验证**）和设备树里的 `usb-c-connector`（`data-role`、`power-role` 都是 `dual`，端点连到 dwc3），PMI8998 的 VBUS 稳压器（`CONFIG_REGULATOR_QCOM_USB_VBUS`，compatible 同样要核对）当它的 `vbus-supply`，内核另开 `CONFIG_USB_DWC3_DUAL_ROLE`、`CONFIG_USB_XHCI_PLATFORM`、`CONFIG_USB_HID`、`CONFIG_HID_GENERIC`（U 盘还要 `CONFIG_USB_STORAGE`）；之后板子文件写 `[usb] host = true`、`vbus_ma = 500`，记进 `unverified`。§7 的 USB 控制台占着设备控制器的时候插键盘会怎样（口当主机时控制台断开，拔掉后要回来）要在手机上看（**未上真机**）。
- 一根能传数据的 USB-C 线，一台装了 `fastboot` 和 `adb`（android-tools）的 Linux 电脑（§3.5 的备份还要一个 6T 的 TWRP 镜像；一台 OxygenOS 11 的 6T 上 TWRP 起不来，改用 Nura 的启动镜像，见 §9.1）。回 OxygenOS 的 `restore` 不再用 `fastboot -w`（报告 011 那次就是它在 Debian 的 platform-tools 上做不出 userdata 的文件系统），userdata 的空 ext4 由脚本用电脑上的 `mke2fs`（e2fsprogs）做，见 §9。
- 一张 SIM 卡。中国的运营商大多要 VoLTE 才能打电话（联通、电信关了 2G、3G）。中国移动的卡上 IMS 注册上了、听筒里听得见对方（报告 009，§11），可对方听不见这边（报告 018，[45](45-6t-checklist.md) §14.110），通话走没走 VoLTE **未验证**（§11.1，试法在 [47](47-6t-checklist-part1.md) §14.6）。试通话另要第二部手机当对方。

## 3. 准备手机

### 3.1 系统：OxygenOS 11.1.2.2

Nura 和社区的说法是先升到 6T 的最后一版 OxygenOS（11.1.2.2）：主线内核用的是手机分区里的固件（调制解调器、DSP 等），这一版测得最多。

国行出厂是氢 OS。A6010 的硬件相同，可以改刷 OxygenOS：

1. 先按 §3.3 解锁，或者直接用 §3.4 的 MSM 下载工具刷国际版 OxygenOS（社区的 fajita 国际版 MSM 包是 OxygenOS 9 或 10）。
2. 进 OxygenOS 后，在“设置 › 系统 › 系统更新 › 本地升级”装 11.1.2.2 的完整升级包（OnePlus 官网或社区镜像下载）。

这些步骤是社区的做法，Kario 没有试过（**未上真机**）。

### 3.2 两个槽的固件一致

6T 是 A/B 双槽，另一个槽里可能是旧固件。Kario 的启动镜像写两个槽（§6），bootloader 退回另一个槽时用的就是那一槽的调制解调器等固件，所以两个槽要一样。三种做法：

- 用“本地升级”把同一个 11.1.2.2 完整包装两次（每次装进不在用的那个槽）。
- 或者照 LineageOS 的 fajita 安装说明，在它的 recovery 里 `adb sideload` 它的 copy-partitions 包，把 a 槽的分区拷到 b 槽。
- 或者在 Kario 里（2026-12-01 起的镜像）：`phone-abcopy` 把在跑的槽的固件拷到另一个槽（§15.7，[43](43-phone-partitions.md) §3.7，**未上真机**）。Kario 第一次起另一个槽（15.3）以前要做。

### 3.3 解锁 bootloader

1. 设置 › 关于手机，连点“版本号”七次打开开发者选项；在开发者选项里打开“OEM 解锁”和“USB 调试”。
2. `adb reboot bootloader`（或关机后按住音量上 + 电源）进 fastboot。
3. `fastboot oem unlock`，在手机上用音量键选确认、电源键确定。**这会清空手机上的所有数据。**
4. 重启进系统走一遍开机向导，再回 fastboot：`fastboot getvar unlocked` 应该是 `yes`（或 `fastboot oem device-info` 里 `Device unlocked: true`）。

### 3.4 变砖了：MSM 下载工具

一加 6T 真变砖（进不了 fastboot）时，用高通 EDL 模式加 OnePlus 的 MSM 下载工具（Windows，社区发布的 fajita 包）恢复：关机，按住音量上和音量下插 USB 线，手机进 EDL（9008），工具把所有分区写回出厂状态，bootloader 也会重新上锁。Kario 只写 `dtbo`、`boot`、`userdata` 三处（§6；A/B 布局另写 `system`，§15），一般用不到它；但它是最后的退路，动手前先找好对应型号的包。它会清掉或换掉 `persist`（指纹和传感器的校准）和存 IMEI 的分区，出厂包里的不是这台手机的：用过它以后，用 §3.5 的备份 `fajita-flash.sh restore-efs` 写回去。**§3.5 的备份做完以前不要用它**：那时手机上的这几个分区是唯一的一份。手机进了 EDL、又不想刷时怎么出来，见 §9.1。

### 3.5 备份：只有这台手机有的分区

解锁之后、第一次往手机写任何东西之前（装 Nura 也算），把这几样拷到电脑上：`persist`（指纹和传感器的校准，换一台手机的不能用）、`modemst1`、`modemst2`、`fsg`、`fsc`（IMEI 和基带的配置，丢了就没有 IMEI、打不了电话）、`oem_dycnvbk`、`oem_stanvbk`（一加给基带设置做的两份备份，报告 016 的分区图里有，rmtfs 也按名字把它们交给基带），两个槽的 `boot` 和 `dtbo`（原厂的 `boot` 告诉回 OxygenOS 的 `restore` 哪个槽跑过哪个版本，§9），还有每个 LUN 的 GPT。

```
yocto/fajita-flash.sh -d ~/kario-images backup
```

不用 TWRP（2026-12-16 起，**未上真机**）：脚本把这次构建自己的启动镜像（`boot-oneplus-fajita.img`）复制一份，命令行后面加 `phone.backup=read`（和 `boot-with` 做的一样，只改命令行），`fastboot boot` 它一次，只在内存里跑。initramfs 见到这个词，什么分区都不挂：不跑 rmtfs，基带不起来，也不跑 e2fsck。它只起一个 USB 串口（电脑上是 `/dev/serial/by-id/usb-Kario_Kario_backup_<序列号>-if00`），在上面只答读：板子的 `partitions.conf` 里 `backup=` 那一行列的分区（6T 是上面那七个和两个槽的 `boot`、`dtbo`，`tools/sku.py` 照板子文件写），和每个 LUN 的 GPT；每读一个都附上手机上再读一遍算的 SHA-256。没有 shell，不写，别的请求不理（`backup-read`，在 `yocto/meta-phone` 的 initramfs 里；用户镜像里也有，但只有这个词叫得动它，而这个词只有脚本临时启动的那份拷贝里有）。电脑这边 `yocto/fajita-backup.py` 逐个读，每个都要够手机 bootloader 报的大小、和手机的 SHA-256 一样，不对就再要，三次不过整份都不要；手机说的序列号和 fastboot 报的不一样也不要。都过了才放进备份目录，文件名、`SHA256SUMS`、`phone.txt`（`stock-boot=`）和 TWRP 那条路写的一样，`backup-check` 照样核对。最后叫手机重启回 fastboot（`phone-rescue restart bootloader`）。要知道的几点：

- 镜像要是 2026-12-16 以后构建的。initramfs 里没有 `usr/lib/phone/backup-read` 的旧镜像不认这个词，会去挂 userdata（e2fsck 会写），所以脚本先查，没有就拒绝，什么也不启动。
- ABL 见 `dtbo_a`、`dtbo_b` 里还是 OxygenOS 的 dtbo，会把那些设备树覆盖层套到 Kario 的主线设备树上，起不来，停在 fastboot（§5）。脚本等 5 秒见手机又回到 fastboot，就说明原因，问过（`-y` 不问）才 `fastboot erase dtbo_a`、`dtbo_b`，再启动一次；这样的备份里就没有 `dtbo`（回 OxygenOS 从完整包里取，§9；`test`、`flash` 本来也要擦）。6T 的 ABL 这时到底套不套、套了是不是一定起不来，**没在真机上看过**。不是 dtbo 表（开头不是 `d7b7ab1e`，比如早就擦了的）的 `dtbo` 拷贝不留（§9.1）。
- 电脑上要能开那个串口：用户要在 `dialout` 组里（`sudo usermod -aG dialout $USER`，再重新登录）。ModemManager 会拿 AT 命令探新出来的串口，协议不理那些行，脚本也会等它放开；一直占着就 `sudo systemctl stop ModemManager` 再来。
- 90 秒内既没有串口、手机也没回 fastboot（`PHONE_BACKUP_WAIT` 改秒数），脚本就停下，说怎么办：按住音量上 + 电源回 fastboot；屏幕停在 bootloader 的警告上是 dtbo 的事。

为什么不用 Nura 的启动镜像（§9.1 那台手机就是靠它备份的）：那是别人的镜像，版本和行为跟着它的发布变；它给的是 root 的 telnet shell，能写任何分区；电脑上要配 USB 网卡；脚本没法稳稳地驱动它，测试里也没法照它模拟。Kario 自己的启动镜像本来就在用户下载的镜像里；读的那一段只读、只认 `backup=` 列的名字，测试里跑的就是它本身。

TWRP 起得来的手机照旧可以用 TWRP：

```
yocto/fajita-flash.sh backup twrp-fajita.img
```

`twrp-fajita.img` 是能在 OxygenOS 11 上 `fastboot boot` 起来的 6T 的 TWRP（twrp.me 的 fajita 页，或 XDA 上社区维护的版本）。脚本 `fastboot boot` 它，只在内存里跑，手机上什么也不写；经 TWRP 的 adb 逐个 `dd` 出分区，每个都和手机上的 SHA-256 对一遍；写 `SHA256SUMS` 和 `phone.txt`（序列号、时间、`boot` 是不是 OxygenOS 的）；最后回到 fastboot。默认放在 `~/kario-phone-backup/oneplus-fajita-<序列号>/`，不在仓库里；**再拷一份到别的盘或网盘**：它是这台手机的 IMEI 和校准数据唯一的副本。已经有备份时脚本什么也不做，不会拿后来改过的手机覆盖它。

`test`、`flash`、`restore` 都先核对这份备份（同一个序列号、本机独有的七个分区都在、每个文件的 SHA-256），对不上就拒绝，手机上什么也不写，并说缺什么（比如 `it has no oem_dycnvbk.img, oem_stanvbk.img`：2026-12-05 以前做的备份只有前五个，照下一段新做一份）；缺 `boot`、`dtbo`（手机那时已经丢了它们，§9.1）只提醒：回 OxygenOS 写的是 OxygenOS 完整包里的镜像（`--stock`，§9），不从备份写回。

两条路都对着模拟的手机测过（`yocto/fajita-flash-test.py`，在 `make test` 和 CI 里；不用 TWRP 的那条，模拟的手机上跑的就是 `backup-read` 本身，串口是一对伪终端），`tools/slots_test.py` 测 `backup-read` 和 initramfs 在挂任何分区以前转去它，**未上真机**。

#### 基带自己写 EFS 的镜像以前：新做一份备份（机主 2026-12-05；018 起的镜像）

到 017b 为止，6T 上的 rmtfs 是只读跑的（meta-qcom 的 `rmtfs -r -P -s`）：基带往 `modemst1`、`modemst2` 这些分区写的东西只留在 rmtfs 的内存里，分区一直是 Android 留下的样子，每次开机基带都从那里开始，`phone-qcom-pdc` 激活的运营商配置、telephonyd 设的附着接入点重启就没了（[45](45-6t-checklist.md) §14.70、§14.72）。有了 kario-bsp 的补丁（`phone-qcom-rmtfs-writable`，在 pin-57fc099 里，kario 2026-12-10 起钉它，018 起的镜像都有），rmtfs 照 Android 那样可写（`rmtfs -P -s`），基带经它写自己的分区：`modemst1`、`modemst2`，备份 EFS 时 `fsg`、`fsc`，也可能写一加的两个 `oem_*`（基带写了哪几个手机上还没看过）。基带写坏了，能退回的只有一份备份，所以第一次刷这样的镜像以前新做一份，七个分区一起。

什么时候做：手机上还是 017b、017 或更早的镜像时（rmtfs 只读，没人写这几个分区，从开着的系统上拷出来的就是一致的一份；报告 017 就是这样从 016 上拷的），或者在 Nura 启动镜像的调试 shell 里（§9.1，那里没有 rmtfs），或者手机进 fastboot 跑不带 TWRP 的 `yocto/fajita-flash.sh -d ~/kario-images backup`（上面，initramfs 里也没有 rmtfs，**未上真机**；它不覆盖已有的备份，旧的照下面先改个名）。**不要**在 rmtfs 可写的镜像开着时做：基带可能正在写，拷出来的 `modemst1`、`modemst2` 不是同一时刻的。先看 rmtfs 怎么跑的，再拷（USB 控制台的 SSH，§7；序列号是 `fastboot getvar serialno` 报的，Kario 里同一个号在 `/proc/cmdline` 的 `androidboot.serialno=`；旧的备份改个名留着，不删）：

```
S=<序列号>
D=~/kario-phone-backup/oneplus-fajita-$S
ssh root@172.16.42.1 "tr '\0' ' ' < /proc/\$(pidof rmtfs)/cmdline; echo"     # 应该是 /usr/bin/rmtfs -r -P -s；没有 -r 就停下
[ -d $D ] && mv $D $D-$(date +%Y%m%d)
mkdir -p $D && cd $D
for p in persist modemst1 modemst2 fsg fsc oem_dycnvbk oem_stanvbk; do
  ssh root@172.16.42.1 "cat /dev/disk/by-partlabel/$p" > $p.img
  want=$(ssh root@172.16.42.1 "sha256sum /dev/disk/by-partlabel/$p" | cut -d ' ' -f 1)
  [ "$(sha256sum < $p.img | cut -d ' ' -f 1)" = "$want" ] && echo "$p $(wc -c < $p.img) ok" || echo "$p: DIFFERS, again"
done
for l in a b c d e f; do ssh root@172.16.42.1 "dd if=/dev/sd$l bs=4096 count=6 2>/dev/null" > gpt-sd$l.bin; done
printf 'serial=%s\ntaken=%s\nstock-boot=no\n' "$S" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > phone.txt
sha256sum *.img *.bin > SHA256SUMS
```

怎么核对：每个分区一行 `ok`（`DIFFERS` 就再拷那一个）；`sha256sum -c SHA256SUMS` 每行 `OK`；大小在报告 016 那台 6T 上是 `persist` 33 554 432，`modemst1`、`modemst2`、`fsg` 各 2 097 152，`fsc` 131 072，`oem_dycnvbk`、`oem_stanvbk` 各 10 485 760 字节。最后以手机自己报的大小为准：手机进 fastboot，

```
yocto/fajita-flash.sh backup-check
```

它核对序列号、七个分区都在、SHA-256，再把每个文件的字节数和 `fastboot getvar partition-size:<名字>` 比（rmtfs 交给基带、手机上又有的别的分区也要在，6T 上没有），最后一行是 `the backup is this phone's, unchanged, with a whole copy of each of persist modemst1 modemst2 fsg fsc oem_dycnvbk oem_stanvbk; nothing written`，手机上什么也不写。放在哪：同上，`~/kario-phone-backup/oneplus-fajita-<序列号>/`，仓库外面，**再拷一份到别的盘或网盘**，改了名的旧备份留在旁边。

刷机脚本怎么用它：`flash` 先在要写进根的镜像（userdata 布局的 `….rootfs.ext4.sparse`，A/B 布局的 `….ext4.verity.sparse`）里找 rmtfs 的 `ExecStart=` 行（rmtfs 的单元和 drop-in 是镜像块里的文字）；有一行按名字交分区（`-P`）又不带 `-r` 的，就要备份里有上面每个分区完整的一份（文件的字节数等于手机上那个分区的大小，SHA-256 只说明文件拷来以后没变），差一个就拒绝，手机上什么也不写；过了就说 `… runs rmtfs writing the modem's partitions (ExecStart=/usr/bin/rmtfs -P -s): the backup holds a whole copy of each of …`，刷完在备份目录的 `kario.txt` 里记 `rmtfs=writable`（只读的镜像记 `rmtfs=read-only`）。演练（`-n`）说它会查什么。`--rmtfs-without-backup` 只跳过这一项（序列号、七个分区、SHA-256 照查）：**危险**，基带写坏了 IMEI 和射频校准就可能没有地方找回来，只在手机不报分区大小这类脚本查不了的时候用。`test`、`boot-with` 不查：它们起的是 userdata 上已经有的系统，rmtfs 怎么跑由上次 `flash` 写进去的定。A/B 布局的系统更新（RAUC）不经过脚本：第一个 rmtfs 可写的镜像要用 `flash` 刷。对着模拟的手机测过（`yocto/fajita-flash-test.py`），**未上真机**。

怎么写回：只在基带的分区真坏了时（没有 IMEI、`mmcli` 找不到基带、基带每次开机都崩溃重启），照 §9.1 在 Nura 的调试 shell 里写回这七个，不在开着的 Kario 里写（rmtfs 开着它们，可写的 rmtfs 下基带还在往里写）；TWRP 起得来的手机用 `fajita-flash.sh restore-efs`。写回以后先刷回 rmtfs 只读的镜像（017b），把经过发回来。

一台 6T（OxygenOS 11.1.2.2）上 TWRP 那条路走不通：TWRP 3.7.0_9 `fastboot boot` 以后崩溃进了 EDL，别的镜像被 bootloader 拒绝。那台手机的备份改在 Nura 启动镜像的调试 shell 里用 `dd` 做，见 §9.1；不用 TWRP 的 `backup` 就是给这样的手机的（**未上真机**；[45](45-6t-checklist.md) §14.127 在那台手机上做一份，和手工的那份比）。

## 4. 构建

```
make yocto-doctor WORK=$HOME/yocto/fajita-work
make yocto-build WORK=$HOME/yocto/fajita-work KASFILE=yocto/kas/phone-fajita.yml SKU=oneplus-fajita-t9
```

- 先 `make yocto-doctor`：构建缺了就不行的（podman 或 docker、kas-container、rootless podman 的 subuid 和 subgid、不比 go.mod 旧的 Go、GCC 14、cargo、openssl、磁盘）缺一样就标 MISS、以 1 退出，见 [13](13-prototype.md) §5.1。go.mod、go.sum 改过时，`make yocto-build` 先重新生成 Go 模块清单（要联网）。

- SKU `oneplus-fajita-t9` 是这台手机当九宫格直板用（[24](24-sku-framework.md) §7.4）：它生成 `phone-sku` 的 `sku.json`（Shell 按 1080×2340 的屏幕、4.5 倍画，上下各留 80 行给刘海和圆角）和 kas 覆盖（机器 `oneplus-fajita`；整机用内核自己的设备树，不叠加覆盖层）。整机没有 `make sku` 的固件包，构建出来的镜像直接刷（§5、§6）。
- kas 文件沿用 `phone-qemuarm64.yml` 的发行版和软件包，去掉 A/B 系统槽、dm-verity 和 wic 磁盘（userdata 布局里没有；A/B 布局见这一串的最后一条），加 meta-qcom。上游各层的提交固定在 `phone-qemuarm64.yml` 里，和 QEMU 镜像用同一套（之后的 wrynose 让 udev 依赖 iproute2-devlink，最后要 bash，GPL-3.0）。并发（`BB_NUMBER_THREADS`、`PARALLEL_MAKE`）不再固定为 16，按这台机器的处理器和内存算（`make yocto-doctor` 打出来，`YOCTO_JOBS=` 可改，[13](13-prototype.md) §5.1）；8 核 15 GB 的机器上另加的 ncurses、zstd 单线程和不编 pzstd 没有采用，原因也在那里。
- `PHONE_BRINGUP = "0"`（local.conf 或 kas 覆盖）构建不带 §7 调试手段的镜像，它仍是开发镜像（SSH、root 没有密码）；给用户的镜像用 `make product PRODUCT_DEV=1 SKU=oneplus-fajita-t9 KASFILE=yocto/kas/phone-fajita.yml`（root 锁着，开发者通道只有开发者账户，§7、[27](27-usb-typec.md) §4.2）（工程版：用这个构建目录自己的钥匙，见下面内核模块签名密钥一条）。
- GPU 的测试镜像：再加 `KASEXTRA=yocto/kas/paint-gpu.yml`，phone-paint 开机就在 GPU 上合成（[42](42-gpu-rendering.md) §3；起不来或用着出错时照旧用 CPU 画），别的和这个 SKU 的镜像一样（只多 `sku.json` 的 `"paint_gpu": "compose"`），SKU 不变；手机上照 §8.1 查。
- 网页视图（2026-11-28 起，[47](47-6t-checklist-part1.md) §14.29）：SKU 写了 `web = true`，生成的 kas 覆盖包含 `yocto/kas/webview.yml`：WPE WebKit 2.52.6 和 phone-webview（meta-webkit 固定在 `0546cc09`，QEMU 网页镜像用的那个提交），浏览器和应用里的网页都靠它；以前的 6T 镜像没有，浏览器什么也打不开。网页在 CPU 上画（`web_gpu = false`）；2026-12-19 起 SKU 写 `web_gpu = true`，网页在 Adreno 630 上合成，GPU 的路起不来时照旧在 CPU 上（[14](14-tui-route-and-app-framework.md) §5「CPU 还是 GPU」，**未上真机**，[45](45-6t-checklist.md) §14.134）。带它的 6T 镜像 2026-11-29 构建过（img-011，`bd0a31d`，下面的表后），刷进了手机（报告 011），在手机上打开网页**未上真机**（[47](47-6t-checklist-part1.md) §14.29）：要多编 WebKit 和 GStreamer 的几个部分，慢得多，根文件系统展开从 722 MiB 长到约 969 MiB；Mesa 和 QEMU 网页镜像一样带回配方默认的 Wayland、X11、Vulkan、zink、virtio 几部分（WPE 经 Mesa 的 Wayland EGL 画），加在 6T 的 freedreno 上，哪些在 6T 上用不到、能去掉**未验证**；A/B 布局的 `system_a`、`system_b` 放不放得下还没在手机上读过，照 §15.1 第 2 步核对（`fajita-flash.sh` 写之前也按 `partition-size` 核对）。
- 命令行里有 `hardened_usercopy=off init_on_alloc=0`（2026-12-28 起，kario-bsp 的 `oneplus-fajita.conf`，`PHONE_HARDENING_CMDLINE`）：只在 6T 上，开机时关掉内核加固里的两样；内核的配置不变。开着它们，019b、019c 多半在开机第 15 秒没有记录地复位，关掉以后 66 次开机里最多一次；再晚约 10 秒的另一种复位（137 次里 10 次）是另一件事，见下一条。`hardened_usercopy=off` 多半用不着，等晚的那一种确认没了再拿掉。[24](24-sku-framework.md) §8.10.8 步骤 3。
- Wi-Fi 固件的内存（MSA）单独放，不挨着基带的（kario-bsp 0015，2026-12-28；**没刷过**）：上游的 `sdm845.dtsi` 把它放在 0x8df00000，和基带的内存（0x8e000000）之间一个字节也不空，两块都归基带用。保护区挨在一起时 TrustZone 会把它们并成一组，这期间基带碰不到自己的内存，片上总线报错，TrustZone 停住整机，约 6 秒后复位：这就是上一条说的晚的那种复位，也是 2026-12-01 的 CrashDump（§16.21）。这个机理是高通自己写的，它在 SDM845 上试过同一个位置，两周后撤回；OnePlus 的 Android 11 内核也不用那里（出处在 [45](45-6t-checklist.md) §14.147）。现在它在 0xac800000–0xac8fffff，两头各留一页不用，老地方留着不用。以后改 6T 的保留内存：归基带用的任何两块（`mpss`、`mba`、`mpss-metadata`、`wlan-msa`、`rmtfs`、`fastrpc`）之间至少空一页，kario-bsp 的 `tests/wlan-msa-test.py` 守着。
- 开机时屏幕上没有内核和 systemd 的输出、也没有光标（2026-11-26 起，报告 007，§16.13）：从引导程序的画面一直到 Shell 的开机动画。要看开机日志就加 `KASEXTRA=yocto/kas/boot-log.yml`（设 `PHONE_BOOT_LOG = "1"`，命令行多一个 `console=tty0`），它和 `PHONE_BRINGUP` 无关；串口（`console=ttyMSM0`）、pstore 和 journal 两种镜像里都有完整的日志。
- 内核模块的签名密钥：`make yocto-build` 先跑 `make ota-keys`，没有时在 `$WORK/ota-keys/` 里生成 `kernel-modules.pem`（不进 git，和更新密钥放在一起）；内核只认它，镜像构建时核对每个模块（§8.3）。它是开发用的钥（主题里有「(development)」，2026-12-16 起还列在那里的 `development-keys.txt` 里），`make product` 拒绝它，除非 `PRODUCT_DEV=1`（[27](27-usb-typec.md) §4.2）；产品把自己的放在那里，或者用 `PHONE_MODULE_KEY` 指过去。
- A/B 布局（[43](43-phone-partitions.md)，2026-11-24 起构建过多次，最近 2026-11-29（img-011 的 trial-ab，§11）；2026-11-30 第一次上手机（img-015）没起来，§16.20）：`KASFILE=yocto/kas/phone-fajita-ab.yml`（包含 `phone-fajita.yml`，设 `PHONE_LAYOUT = "ab"`，加上 RAUC、dm-verity 和更新密钥），SKU 不变。在手机上试的镜像再加 `KASEXTRA=yocto/kas/ab-debug.yml`：不管前面的覆盖怎么设，都带 §7 的调试手段（`PHONE_BRINGUP = "1"`：系统起来以后的 USB 控制台和 SSH）和屏幕上的开机日志（`PHONE_BOOT_LOG = "1"`，同 `boot-log.yml`），起不来的槽在屏幕上说为什么；A/B 启动镜像的命令行还带 `phone.debug=hold`：initramfs 里起不来时不重启（slot-init 的 `debug_hold`），原因留在屏幕上，USB 线上的串口（电脑上 `picocom /dev/ttyACM0`，回车）和控制台各等着一个 shell（这里的控制台是屏幕，没有键盘；USB 串口起不来时日志说为什么），按住电源键才重启，ABL 把每次开机算一次尝试（QEMU 上 ✓，2026-12-01，[43](43-phone-partitions.md) §3.3；**未上真机**）；日常、产品的镜像不加。

产物在 `$WORK/build/tmp/deploy/images/oneplus-fajita/`：

| 文件 | 写到哪 | 大小（2026-11-24 的构建） |
|------|--------|------|
| `boot-oneplus-fajita.img` | `boot_a`、`boot_b`：内核接设备树、phone-initramfs | 23 101 440 B (22.0 MiB) |
| `phone-image-oneplus-fajita.rootfs.ext4.sparse` | `userdata`（全零的一段只传 4 个字节） | 494 244 860 B (471 MiB) |
| `phone-image-oneplus-fajita.rootfs.ext4` | 同一个文件系统，原始格式 | 756 830 208 B (722 MiB) |
| `phone-image-oneplus-fajita.rootfs.abboot`（A/B 布局） | `boot_a`、`boot_b`：内核、设备树、phone-initramfs、根的签名 verity 描述 | 23 101 440 B (22.0 MiB) |
| `phone-image-oneplus-fajita.rootfs.ext4.verity.sparse`（A/B 布局） | `system_a`、`system_b`：ext4 加 dm-verity 的哈希树 | 502 748 180 B（展开 766 509 056 B） |

2026-11-29 的构建（img-011，带网页视图）：启动镜像和 `….abboot` 都是 23 187 456 B；`….rootfs.ext4.sparse` 测试镜像 687 871 416 B（656 MiB；日常镜像 687 232 452 B，内测镜像 687 900 088 B），展开 1 015 959 552 B（969 MiB）；`….ext4.verity.sparse` 698 455 504 B（展开 1 027 715 072 B）。

启动镜像由 AOSP 的 mkbootimg 做（`mkbootimg-native`）；sparse 镜像由 `yocto/meta-phone/files/phone-img2simg.py` 做：全零和重复同一个字的块写成 fill 块，不写成 “don't care”，分区里原来的数据不会在文件系统以为是零的地方露出来。检查启动镜像：`unpack_bootimg --boot_img boot-oneplus-fajita.img`（同一套 AOSP 工具，构建里在 `tmp/sysroots-components/x86_64/mkbootimg-native/usr/bin/`）应该列出头版本 0、页 4096、上面的偏移和命令行。2026-11-24 的构建（在构建机的 `bt-work` 里）读出来是：内核 15 885 968 B（就是 `Image.gz` 接 `sdm845-oneplus-fajita.dtb`，逐字节），ramdisk 7 204 986 B：前 1024 字节是只装着 `etc/phone/layout`（`layout=userdata`）的 cpio，后面逐字节就是 `phone-initramfs-oneplus-fajita.cpio.gz`（7 203 962 B，解开约 18 MB：busybox、`/init` 即 `slot-init`、板子的 `partitions.conf`，还有 A/B 布局要的 veritysetup、openssl、mke2fs）；命令行 `root=PARTLABEL=userdata console=ttyMSM0,115200 phone.gui=1 console=tty0`（2026-11-26 起默认是 `… phone.gui=1 vt.global_cursor_default=0`，`console=tty0` 只在 `PHONE_BOOT_LOG = "1"` 时有，上面一条）；以前那个（`0befb13`）的 ramdisk 是 512 字节的空 cpio。`boot_a`、`boot_b` 多大文档里还没有（§15.1）：那台 6T 的 `boot_a` 装过 Nura 的启动镜像（它自己构建的同一版内核加 14 MB 的 initramfs），比这个大；`flash` 写之前照旧读 `partition-size` 核对。`fajita-flash.sh` 的 `test`、`flash` 拒绝 ramdisk 里没有 initramfs 或没写布局的启动镜像（§5）。

## 5. 先试：fastboot boot

```
yocto/fajita-flash.sh -n test     # 只打印要执行的 fastboot 命令
yocto/fajita-flash.sh test
```

先要有 §3.5 的备份。`test` 擦掉 `dtbo_a`、`dtbo_b`，然后 `fastboot boot` 启动镜像一次：`boot` 和 `userdata` 都不写，重启后 bootloader 又从自己的 `boot` 分区启动。dtbo 必须擦：不擦的话 ABL 会把 Android 的设备树覆盖层套到主线设备树上，手机停在 fastboot（sdm845-mainline 的安装说明）。擦了 dtbo，OxygenOS 在 dtbo 刷回去之前也起不来（§9）。

这一步 userdata 里还是 Android 或 Nura 的数据，不是 Kario 的根文件系统：用 `KASEXTRA=yocto/kas/boot-log.yml` 构建的启动镜像（§4）能在屏幕上看到内核的输出（`console=tty0`）和 initramfs 的几行（`phone-initramfs: … no ext4 on /dev/sda17` 或 `has no /sbin/init`）；默认的镜像屏幕上不写这些，引导程序的画面停到显示驱动接手（约 6 秒），之后黑着，所以这一步要用带开机日志的镜像。10 秒后它重启，手机起来的是 `boot` 分区里原来的系统（擦了 dtbo 的 OxygenOS 起不来，§9）。确认屏幕亮、内核起来、initramfs 找到了 userdata，再刷入。脚本先检查 `fastboot getvar product` 是 `sdm845`，不是就拒绝；bootloader 报的是芯片，一加 6 也是 `sdm845`，所以写之前还要你确认是 6T（`-y` 跳过确认）。启动镜像不带 initramfs（2026-11-24 以前的构建）、ramdisk 里没写 userdata 布局的，`test` 和 `flash` 都拒绝。`test` 在 `fastboot boot` 以前先把当前槽设为活动（`fastboot --set-active`，只改 GPT 里槽的属性）：ABL 把连续起不来的槽标成不可启动以后，连 `fastboot boot` 都拒绝（`Load Error`，§8.2），设为活动就清掉这个标记、重给 7 次；它也清掉那个槽的“成功”标记，装在 `boot` 里的系统下次起来自己再标（Kario 的 `phone-qcom-abslot`、OxygenOS 自己的）。

给内核命令行加几个词或去掉几个词、只起这一次（工厂模式的 `kario.factory=1`，[47](47-6t-checklist-part1.md) §14.24；二分用的 `module_blacklist=…` 和 `qcom_scm.download_mode=full`，[45](45-6t-checklist.md) §14.64；浸泡把 `phone.gui=1` 换成 `phone.soak=140`，[47](47-6t-checklist-part1.md) §14.38），用 `boot-with`：

```
yocto/fajita-flash.sh -n boot-with kario.factory=1    # 只打印新的命令行和那条 fastboot boot
yocto/fajita-flash.sh boot-with kario.factory=1
```

它在临时目录里拷一份 `test`、`flash` 用的启动镜像，只改头里的命令行（版本 0 的头，第 64 到 575 字节，头里的 id 不算这一段）：镜像自己的命令行在前，后面接要加的词，每个一次；核对过拷贝除此以外每个字节都和镜像一样，`fastboot boot` 它，用完删掉。不要 `unpack_bootimg`、`mkbootimg`，也不用自己填偏移。它什么也不写：不擦 dtbo，不设活动槽，所以 ABL 要起的槽被标成了不可启动时它拒绝（`Load Error`，先 `test` 一次，§8.2）；手机上要已经有起得来的 Kario（刷过的 userdata 布局；A/B 布局当前槽里是这个构建）。和 `test` 一样先要 §3.5 的备份，也一样核对镜像是 Kario 给 6T 的。写成 `-词` 的是从命令行里去掉这个词（整个词一样才算，出现几次去几次），其余的词按镜像里的顺序不动；[47](47-6t-checklist-part1.md) §14.38 的浸泡就是 `boot-with -phone.gui=1 phone.soak=140`。Kario 用的内核参数没有以 `-` 开头的，所以 `--` 不是转义，它是去掉一个叫 `-` 的词，命令行里没有，拒绝。要加的词命令行里已经有、要去掉的词命令行里没有、同一个词又去又加、给了两次的词、单独一个 `-`、带空格或引号的词、不是可打印 ASCII 的词，合起来超过头里的 511 字节，都拒绝，什么也不起。起来以后 `cat /proc/cmdline` 里有加的词，没有去掉的词。对着模拟的手机测过（`yocto/fajita-flash-test.py`），**未上真机**。

### 5.1 Kario 的 U-Boot：先只 fastboot boot（018 起的第一步，**未上真机**）

一加的 ABL 不认 Kario 的 AVB 钥匙，也不写 Kario 要的开机状态。Kario 自己的引导规矩（`boot/policy/`，[43](43-phone-partitions.md) §8.8.4）在 QEMU 上由 U-Boot 的 `kario_boot` 执行（`make yocto-uboot-test`）；6T 上用同一个 `kario_boot`，放在上游的 U-Boot 里，由 ABL 当作 Android 启动镜像启动：

- ABL 起 U-Boot（上游 v2026.01，`qcom_defconfig`，上游的 `sdm845-oneplus-fajita` 设备树），U-Boot 跑 `kario_boot scsi`：在 UFS 的几个 LUN 里找有 `boot_a` 的那个；槽用 ABL 的 `androidboot.slot_suffix`（ABL 写在交给 U-Boot 的设备树的 `/chosen/bootargs` 里），没有就用 GPT 属性标为活动的槽；槽的「成功」「不可启动」从 GPT 属性的第 6 字节读，只读。
- 管槽的还是 ABL：它数次数、退回另一个槽，和现在一样（`phone-qcom-abslot`、`rauc-abl`、initramfs 用的 GPT 属性不变）。U-Boot 什么也不写：没有 `misc` 里的 `bootloader_control`，没有 QEMU 那份存储记录，不加 `kario.factory=1`、`kario.rescue=1`。
- 用 Kario 的钥匙验 `vbmeta_<槽>`（libavb），从 `boot_<槽>` 读 Kario 的启动镜像（就是现在刷进去的那个），内核后面接的设备树拷到 `fdt_addr_r`，`booti` 解开 `Image.gz`；加载的内存由 U-Boot 的 lmb 分。
- 开机状态写进命令行：`androidboot.verifiedbootstate`（不会比 ABL 的颜色好；6T 都解了锁，ABL 报 orange，所以和现在一样是 orange，keystored 照旧说已解锁）、`androidboot.slot_suffix`、`androidboot.vbmeta.digest`；ABL 别的 `androidboot.*` 词照样传给内核（这三个以 Kario 的为准）。
- 解了锁时验不过也起（现在手机上的 `vbmeta_<槽>` 是 Android 的，Kario 的钥匙验不过），屏幕上写为什么；橙色不再等 10 秒，ABL 已经警告过（机主待定）。锁着时（解了锁的 6T 上不会有）拒绝，红色，30 秒后关机。`boot_<槽>` 里装的是这个 U-Boot 自己（头里的板名 `kario-u-boot`）时拒绝，不会自己起自己。
- 上游有的、没有的（2026-12-10 读的 v2026.01）：UFS 有。6T 没有 simple-framebuffer，Kario 加一个（`sdm845-oneplus-fajita-u-boot.dtsi`：`0x9d400000`，1080×2340，a8r8g8b8，和 6T 上跑的内核设备树一样），开机画面那段内存登记为保留，不带 `no-map`（U-Boot 把 `no-map` 的区域映射成不可访问）。USB fastboot 没有 UFS 的后端（`phones.rst`），不用；`qcom_defconfig` 带的上游 `fastboot` 命令还编在里面，只有 U-Boot 的命令行起得了它，这里到不了命令行（`BOOTDELAY=-2`，不读按键，`bootcmd` 最后关机或复位，串口只在主板的测试点上），写进 `boot_<槽>` 以前去掉。音量键是 gpio-keys，`qcom_defconfig` 没有 `BUTTON_GPIO`，U-Boot 不读按键。`qcom-phone.config`（启动菜单、U 盘模式、shell）不用：Kario 的引导程序不起别的。

构建（只 `bitbake u-boot`，不构建镜像）：

```
make yocto-fajita-uboot WORK=$HOME/yocto/fajita-work KASFILE=yocto/kas/phone-fajita.yml SKU=oneplus-fajita-t9
```

产物是 `$WORK/build/tmp/deploy/images/oneplus-fajita/u-boot-oneplus-fajita.img`：头版本 0，页、基址和偏移和 Kario 的启动镜像一样，板名 `kario-u-boot`，命令行空着（ABL 往后加槽后缀），内核是 gzip 的 `u-boot-nodtb.bin` 接 `u-boot.dtb`，ramdisk 是空的 cpio。构建最后由 `yocto/fajita-uboot.py check <镜像> --key $WORK/ota-keys/avb.pub.pem` 照 ABL 拿到它的样子核对：头、偏移、gzip 的 arm64 Image、U-Boot 的版本、环境、设备树的 compatible、msm-id、board-id、帧缓冲、保留的内存、编进去的钥匙是 avbtool 的格式而且就是这把，有一样不对就以 1 退出。编进 U-Boot 的 Kario 公钥来自这个构建目录的 `ota-keys`：给测试者的 U-Boot 要在构建 018 的那个构建目录里构建，换了目录钥匙就不同，验不过（解了锁照样起，屏幕上写验证失败）。

2026-12-11 的构建（云构建机的 `gui-work`，`KASEXTRA=yocto/kas/generated/hostlocal.yml YOCTO_JOBS=16`）：1558 个任务都成功；`u-boot-oneplus-fajita.img` 647 168 B（SHA-256 `1f8fd23d…3072ab14`；内核 637 036 B，ramdisk 512 B），`fajita-uboot.py check` 带这个构建目录的钥匙过，`fajita-flash.sh -n uboot-test` 过；`u-boot-initial-env` 正是 `kario-fajita.env` 的四行；U-Boot 里有 ABL 的那条路，没有 QEMU 的存储记录；编译日志里一条警告也没有。这个镜像里是 `gui-work` 的开发钥匙，不给测试者。

许可（2026-12-20）：U-Boot 是 GPL-2.0+。带 `fajita-uboot.yml` 构建的手机镜像（`make yocto-build SKU=oneplus-fajita-t9 KASEXTRA=yocto/kas/fajita-uboot.yml`）等 U-Boot 的 `do_deploy`，`/usr/share/phone/licenses.zip` 里有「u-boot (deployed)」一条（叠加文件里的 `PHONE_LICENSES_DEPLOYED:append = " u-boot"`，[24](24-sku-framework.md) §8.5「静态链接的代码和启动文件也有许可」），`make product` 的源码包也收它的源码（§8.5「GPL 的源码」）；不带这个叠加文件构建的镜像不变（018 和 12-28 的发布镜像都不带）。现在 U-Boot 不进任何分区，只 `fastboot boot`，手机上没有它；**从把 U-Boot 写进 `boot_<槽>` 的那天起，产品镜像必须带这个叠加文件构建**，不然手机上的开源许可漏了它，源码包里也没有它的源码（[24](24-sku-framework.md) §8.6）。构建机上编过（2026-12-20）：带叠加文件的镜像的 `licenses.zip` 939.4 KiB，比不带的只多「u-boot (deployed)」一条（2026.01，GPL-2.0-or-later，文件 `u-boot.bin`、`u-boot-oneplus-fajita.img`、`u-boot-initial-env`），sourcepkg 的 `notices` 过；不带它，这一版和以前的代码编出的 `licenses.zip` 一个字节不差（958993 字节）；`product.yml` 加这个叠加文件的任务图里镜像的 `do_build`、`do_rootfs` 依赖 `u-boot.do_deploy_archives`，不加时不依赖；带它的 `make product` 没从头编。**未上真机**。

测试者的步骤（018：**只 `fastboot boot`，手机上什么也不写**；都**未上真机**）：

1. 照 §6 刷 018（`boot_a`、`boot_b` 里是 Kario 的启动镜像），确认 Kario 照常起来、§3.5 的备份在；在 Kario 里记下 `cat /proc/cmdline`（ABL 直接起 Kario 时的命令行，第 5 步对照）。
2. 在构建 018 的那个构建目录里 `make yocto-fajita-uboot`（同样的 `WORK`、`KASFILE`、`SKU`），最后一行是 `fajita-uboot: ok …`；`yocto/fajita-flash.sh -n uboot-test` 演练一次。
3. 手机进 fastboot（关机后按住音量上和电源），`yocto/fajita-flash.sh uboot-test`：它核对镜像是 Kario 给 6T 的 U-Boot，要 §3.5 的备份和 SDM845 的手机，打出两个槽的状态，ABL 要起的槽标成了不可启动就拒绝（先 `test` 一次，§8.2），然后 `fastboot boot` 一次。手机上什么也不写，槽的属性也不改。
4. 屏幕上应该依次看到：ABL 的解锁警告；U-Boot 的输出：`kario_boot: started by ABL (boot state orange, slot _a), boot_a on scsi <N>`、`kario_boot: slot a (successful)`、`kario_boot: slot a: <验证的结果>`（手机上的 vbmeta 还是 Android 的，这里是验不过的原因，不是 `verified`）、`kario_boot: boot state orange`、`kario_boot: the bootloader is unlocked, the system cannot be trusted: ABL has warned`、`kario_boot: command line: …`；然后 Kario 起来。拍下屏幕，记下从 `fastboot boot` 到 Shell 出来用了多久。
5. Kario 起来以后：`cat /proc/cmdline` 里有 `androidboot.verifiedbootstate=orange`、`androidboot.slot_suffix=_a`、`androidboot.vbmeta.digest=…` 和 ABL 的别的 `androidboot.*`（如 `androidboot.serialno=…`），和第 1 步的对照，记下少了、多了哪些词；设置里的锁状态还是已解锁；屏幕、触摸、声音、基带照常（同一个内核、同一个设备树，U-Boot 只改 `/chosen` 和内存）。再重启：不经 U-Boot、照常从 `boot_a` 起 Kario。
6. 起不来时（屏幕黑着、停在 U-Boot 的某一行、或者 `… powering off in 30 s` 以后关机）：记下最后一行、拍照，长按电源键强制重启，ABL 照常从 `boot_a` 起 Kario（什么也没写）。把照片、`fajita-flash.sh` 的输出（第 3 步打的槽状态在里面）交回来。

第二步（把 U-Boot 写进 `boot_<槽>`）**没做，不要刷**：Kario 的内核要先在它旁边有个地方（机主待定，建议同一个 `boot_<槽>`：U-Boot 在前，Kario 的启动镜像在后，一个 vbmeta 的哈希管两者）；Kario 的 vbmeta 在 6T 上放哪还没定（ABL 读 `vbmeta_<槽>`，一加解了锁的 ABL 怎么对待别人的链式 vbmeta 不知道，6T 也没有 `vbmeta_system` 分区）；`fajita-flash.sh` 要在记过一次成功的 `uboot-test` 以后才写它；RAUC 要写合起来的镜像。在那以前 `kario_boot` 拒绝装着它自己的 `boot_<槽>`。也还没做：U-Boot 读音量键（`BUTTON_GPIO`）、U-Boot 的 USB fastboot（没有 UFS 后端）、锁着时的退路（把 GPT 里的槽标成不可启动、重启到另一个槽；解了锁的 6T 上不会走到）。

## 6. 刷入

```
yocto/fajita-flash.sh flash
```

先要有 §3.5 的备份；让基带自己写 EFS 的构建（rmtfs 不带 `-r`，018 起）另要备份里每个分区完整的一份（§3.5 最后一段）。`boot` 和 `userdata` 要来自同一个构建目录：Kario 的内核强制 lockdown（integrity），只加载用这个构建目录的密钥签名的模块（§8.3）；镜像构建时已经核对过 userdata 里的模块和启动镜像里的内核是一对。

依次：擦 `dtbo_a`、`dtbo_b`；`boot_a` 和 `boot_b` 都写 Kario 的启动镜像（bootloader 退回另一个槽时还是 Kario，一位 6T 用户就遇到过没标“成功”的槽冷启动退回了 OxygenOS）；写 userdata 的 sparse 镜像；把当前槽设为活动（两种布局都是：ABL 清掉不可启动的标记、重给 7 次，Kario 起来后 `phone-qcom-abslot` 标成功，§1）；重启。每个镜像都按 `fastboot -S 64M` 分块发，一次下载最多 64 MiB（`--chunk` 改大小，比如 `--chunk 16M`）：2026-11-24 那台 6T 上，原来的 `-S 512M`（bootloader 一次最多收 512 MiB）在第一块传到 471 MB 时 USB 断了（`Write to device failed in SendBuffer()`），`-S 64M` 分 8 块、22.5 秒就写完了（2026-11-29 的 656 MiB 镜像分 11 块、30.6 秒，报告 011）。小块每次只多一个来回，几十毫秒的事；比 64M 更小也行，64M 是那台手机上试成了的。`-s` 选手机，`-d` 换镜像目录，`-n` 只打印。

要写、要擦的分区来自板子文件（`sku/boards/oneplus-fajita.toml` 的 `[partitions]`，[43](43-phone-partitions.md) §2）。写之前脚本先用 `fastboot getvar partition-size:<名字>` 读出每个要写、要擦的分区多大，没有这个分区或镜像放不下就什么也不写；演练（`-n`）先列出要写的每个分区、哪个文件、多大，再列出 fastboot 命令。`persist`、`modemst*`、`fsg`、`fsc`、基带和引导链的分区在任何路径上都不写，板子文件怎么写都一样。默认的镜像开机时从其中的 `modem`、`bluetooth` 和 `vendor` 读协处理器的固件（§10.1，**未上真机**），所以刷 Kario 的手机两个槽上都要有完整的 OxygenOS（§3.1、§3.2）。刷完在备份目录里记下布局（`kario.txt`）。`--layout ab` 刷 A/B 布局：先照 §15 查过再用；它只写一个槽，另一个槽和 userdata 都不碰（§15.3）。

第一次开机：initramfs 按名字找到 userdata、读写挂上（§1），systemd 把 ext4 长到整个 userdata（`x-systemd.growfs`），`phone-qcom-abslot` 标槽，然后 Kario 的界面出来。

## 7. 调试控制台

没有串口（6T 的调试串口只在主板测试点上），调试走 USB 线。`PHONE_BRINGUP = "1"`（机器的默认值）时镜像里有 `phone-bringup`：

- 开机早期绑定一个 USB 设备（`kario-bringup`，1d6b:0104），带两个功能：CDC-ACM 串口（手机上是 `ttyGS0`，root 自动登录）和 CDC-NCM 网卡（手机上是 `dbg0`，地址 172.16.42.1，给电脑分 172.16.42.11–20）。它先占了 USB 控制器，Shell 自己的 USB 共享这时不工作；它不叫 `usb0`，Shell 给 USB 链路设的防火墙不管它。
- 电脑配置了这个 USB 设备时（插着电脑、电脑认了它）持着唤醒锁 `phone-bringup`，手机不休眠，USB 控制台不会断；拔掉线、只插充电器时放开，手机照常睡（`phone-bringup-awake`，2026-11-26 改；插着电脑时持着锁，报告 008 的 facts 有 `wake locks: phone-bringup`；拔线以后放不放开**未上真机**；以前开机就持着、一直不放，一夜没电，§16.12）。`/usr/libexec/phone-bringup/awake check` 说现在该不该持、为什么。
- 屏幕上的开机日志不在这里：它另由 `PHONE_BOOT_LOG` 管（§4），bring-up 镜像默认也不在屏幕上写日志。
- 内核日志：设备树里有 ramoops 区（`sdm845-oneplus-common.dtsi` 的 `ramoops@ac300000`，4 MiB：控制台 256 KiB、崩溃记录每条 256 KiB、ftrace 256 KiB、pmsg 2 MiB，带 16 字节的 ECC；2026-11-24 照 `sdm845-7.1-rc1-r0` 读的），内核开着 `CONFIG_PSTORE_RAM` 和 `CONFIG_PSTORE_CONSOLE`，上一次开机的控制台和崩溃日志热重启后还在（6T 上**未核实**）；每次开机 phone-lastboot 把它们拷进 `/var/lib/phone/crashes/<那次启动的 boot id>/`、清空 pstore，设置 › 关于手机 › 「上次重启」据此显示上一次是怎么结束的（[45](45-6t-checklist.md) §14.52）；journal 也存在 userdata 上。initramfs 的那几行（`phone-initramfs:`，§1）也在里面。

```
picocom /dev/ttyACM0                 # 串口：电脑上出现 ttyACM0（screen /dev/ttyACM0 也行）
ssh root@172.16.42.1                 # 网络：电脑的新网卡用 DHCP；没有就 ip addr add 172.16.42.2/24 dev <网卡>
journalctl -b -1                     # 上一次开机的日志
bringup-log                          # pstore 留下的上一次内核日志（-a：全部）
phone-abslot status                  # 两个槽的状态
systemctl stop phone-bringup-awake   # 连着电脑也放开唤醒锁，试休眠
phone-dev screenshot                 # 屏幕现在的样子：存成 /var/lib/phone/dev/screenshot-<时刻>.png，打出路径
phone-dev bugreport                  # 问题报告：存成 /var/lib/phone/dev/bugreport-<时刻>.zip，打出路径
phone-dev standby-report -hours 10   # 待机报告：最近 10 小时电去了哪（默认 12），文字打出来，连原始文件存成 /var/lib/phone/dev/standby-<时刻>.zip
```

待机报告（`phone-dev standby-report`，2026-12-05 起的镜像，[28](28-battery.md) §5.2；**未上真机**）和截屏、问题报告一样答应 root，一夜的做法见 [47](47-6t-checklist-part1.md) §14.19 第 2 项。截屏和问题报告在这里不要开发者模式（2026-12-03 起构建的镜像，报告 017 §4.3；**未上真机**）：USB 控制台占着控制器，开发者模式要的信任的数据线在这种镜像上根本不会有，所以 `phone-dev screenshot`、`phone-dev bugreport` 答应 root（[27](27-usb-typec.md) §4）。在串口控制台上跑，文件存在手机上，打出它在哪；电脑上取回：`scp root@172.16.42.1:/var/lib/phone/dev/screenshot-*.png .`。经 SSH 直接取也行：`ssh root@172.16.42.1 phone-dev screenshot > shot.png`、`ssh root@172.16.42.1 phone-dev bugreport > bugreport.zip`（标准输出不是终端时照旧给字节）。`/dev/fb0` 截不到画面：渲染器经 KMS 显示自己的帧缓冲（`paint/src/kms.rs`），`/dev/fb0` 是内核的 fbdev 模拟，不是面板上的那块。手机上没有叫 `kario` 的命令；电脑上的 `kario device bugreport` 走开发者通道（开发者模式加信任的数据线，`10.71.0.1`），只在没有 USB 控制台的镜像（`PHONE_BRINGUP = "0"`）上有。更早的镜像上这两条照旧拒绝（「developer mode is off on the phone」）。

lockdown（integrity）下没签名的模块加载不了；debugfs 只有只读的文件读得到（比如 `wakeup_sources`），可写的、带 ioctl 或 mmap 的都不行：要用它们得换一个不带 `phone-lockdown.cfg` 的内核（§8.3）。

root 没有密码，谁有线谁就是 root：这是开发镜像，只在调试时用。`PHONE_BRINGUP = "0"` 只去掉上面这些 bring-up 的手段，镜像仍是开发镜像：dropbear 和 root 的空密码是 `phone-image.bb` 和 `phone-qemuarm64.yml` 的设定，所有开发镜像都有，开发者模式下信任过的数据线上照样是 root。给用户的镜像用 `make product SKU=oneplus-fajita-t9`（2026-12-13，[27](27-usb-typec.md) §4.2）：`yocto/kas/product.yml` 排在所有叠加配置后面，设 `PHONE_BRINGUP = "0"`、`PHONE_BOOT_LOG = "0"`，去掉 dropbear 自己的 SSH 服务、锁上 root，编完由 `tools/productcheck.py` 查过；上面这一节的命令用不了。

6T 的用户镜像上的开发者通道（2026-12-13，机主的决定 5 选 B，[27](27-usb-typec.md) §4.2；**未上真机**）：编 `make product PRODUCT_DEV=1 SKU=oneplus-fajita-t9 KASFILE=yocto/kas/phone-fajita.yml`，照 §6 刷（`fajita-flash.sh` 的 `-d` 指向这个构建目录的 `build/tmp/deploy/images/oneplus-fajita`）。手机上没有 root 能登录的路，也没有密码：打开设置里的开发者模式、插上电脑、信任它以后，Shell 才在数据线的地址 `10.71.0.1` 上起 `phone-devssh@<数据线的网卡>`（内核给 NCM 起的名字，多半是 `usb0`；dropbear，`-w -s`，只给开发者账户 `dev`，绑在数据线的网卡上，Wi-Fi、移动数据上没有 22 端口）。电脑上的 `kario device` 头一回连时把自己的公钥交给手机，手机显示它的指纹、问让不让这台电脑登录开发者账户，和电脑上打出的比对后在手机上按「允许」；之后 `kario device` 的工具（[27](27-usb-typec.md) §4）都以 `dev` 用，`kario device shell` 是 `dev` 的 shell。允许过的电脑在设置 › 更多设置 › 开发者选项里列着、能撤销；关掉开发者模式就全部忘掉。在真机上要看的见 [45](45-6t-checklist.md) §14.103。

发布的镜像带上版本号（2026-12-16 起，[27](27-usb-typec.md) §4.2）：`make product PRODUCT_DEV=1 SKU=oneplus-fajita-t9 KASFILE=yocto/kas/phone-fajita.yml VERSION=0.6.0`。设置 › 关于本机显示 `0.6.0`，`productcheck.py` 的 `version` 一项查镜像的 `/usr/lib/os-release` 里是 `IMAGE_VERSION="0.6.0"`。6T 的 userdata 布局没有 rauc 和 phone-avb，回滚序号和 `min-bundle-version` 不在它上面，分区和 §6 的刷法都不变。`VERSION` 只收 `0.6.0`、`0.6.0-rc1` 这样的，别的 make 先拒绝，什么都不编。

SSH 的主机密钥在第一次有人连时生成，放在 `/var/lib/dropbear`（[43](43-phone-partitions.md) §3.3）：userdata 布局的根就在 userdata 上，每次刷完都是新的（电脑上 `ssh-keygen -R 172.16.42.1`）；A/B 布局上它在数据分区里，只刷 `system_a`、`boot_a` 或系统更新时不换。img-017 和以前的镜像在 A/B 布局上往只读的 `/etc/dropbear` 里写，写不进，dropbear 没有密钥，SSH 一连就断（`kex_exchange_identification: Connection reset`，串口 shell 能用，报告 017 §6）。改了以后 QEMU 的 A/B 盘上 ✓（2026-12-04，`make yocto-userdata-test` 的 `ab-ssh`、`ab-ssh-again`：经 SSH 登录，重启以后同一把主机密钥；改以前的镜像两项都失败），**未上真机**。

## 8. 先查什么

| 项 | 怎么看 | Nura 上 |
|----|--------|---------|
| 启动 | `dmesg \| grep phone-initramfs`：`command line:`（整条命令行，ABL 追加的在后面）、`the root file system: /dev/sdaNN, the partition userdata`、`starting /sbin/init`；`findmnt /` 是那个 `sdaNN`、`rw`；`sed 's/androidboot.serialno=[^ ]*/androidboot.serialno=<serial>/' /proc/cmdline` 记下来（ABL 追加了什么）。起不来时照 §8.2 | — |
| 模块 | `cat /sys/kernel/security/lockdown` 是 `[integrity]`；`/usr/libexec/phone/module-check.sh` 打出 `PHONE-MODULES: PASS`；`dmesg \| grep Lockdown:` 里没有 `unsigned module loading is restricted`；`lsmod` 里有 `qcom_q6v5_mss`、`ath10k_snoc`、`snd_soc_sdm845`（§8.3） | — |
| 屏幕 | 开机时屏幕上没有文字（§4、§16.13）：引导程序的画面以后黑一阵，然后是 Kario 的开机动画；`dmesg \| grep -i -e dsi -e dpu` | 能用 |
| 按键 | 电源键、音量键：`cat /proc/bus/input/devices`（pm8941_pwrkey、gpio-keys），界面有反应 | 能用 |
| 触摸屏 | `cat /proc/bus/input/devices` 里有 Synaptics 的触摸屏（RMI4，编进了内核）；`journalctl -u phone-display \| grep -e touchscreen -e "input:"`：phone-paint 的 `touchscreen …: x …, y … on a 1080x2340 panel` 和 Shell 的 `input: touchscreen added`；点、拖、划照 [47](47-6t-checklist-part1.md) §14.17 | 能用 |
| 槽 | `phone-abslot status`：这次的槽 `successful` | — |
| Wi-Fi | `ip link` 里有 `wlan0`；设置 › Wi-Fi 连一个网络；`dmesg \| grep regulatory` 里没有 `failed to load regulatory.db`（cfg80211 编进了内核，开机时只读一次，从 initramfs 读，现在它在 initramfs 里） | 能用 |
| 蓝牙 | `journalctl -u phone-qcom-btaddr` 给了地址；设置 › 蓝牙配对键盘 | 能用 |
| 调制解调器 | `cat /sys/class/remoteproc/*/state`（running）；`systemctl status rmtfs tqftpserv phone-qcom-uim`；`mmcli -L` | 能用 |
| SIM | `mmcli -m 0`；`qmicli -d qrtr://0 --uim-get-card-status` | 能用 |
| 短信 | 发一条、收一条（信息应用）；`mmcli -m 0 --messaging-list-sms`；收不到时 `phone-sms-diag`（[45](45-6t-checklist.md) §14.66） | 能用 |
| 数据 | 设置里开移动数据；`mmcli -m 0` 的承载、`ip addr` 里的 rmnet 接口 | 能用 |
| 通话 | 打出、接听；听筒有没有声音、对方听不听得见，免提、静音（[20](20-audio.md) §10 末尾的清单）；`cat /run/phone/audiod-ucm.json` 是当前的 UCM 设置，`journalctl -u phone-audiod` 里看 `call routing` | 能用（Nura 用 callaudiod 切换声音路由） |
| 声音 | `aplay -l`；`systemctl status phone-audiod`（开机后第一次启动时它经 alsaucm 跑 UCM 配置的引导序列、设好 HiFi 和扬声器，放到 `hw:0,2`）；按键音、铃声从扬声器出来；`aplay -D plughw:0,2 <wav 文件>` | 能用 |
| 电池 | `cat /sys/class/power_supply/*/capacity`；充电时 `status`（电量计和充电器编进了内核，开机就在，§8.3）；充满时拔插充电器，插上时屏幕亮（充电器的 `online` 说了算，§16.11） | 能用（没有 Dash 快充） |
| 休眠 | 拔掉 USB 线（或 `systemctl stop phone-bringup-awake`），息屏后等它睡，按电源键唤醒；`cat /sys/power/suspend_stats/success`；一夜的耗电照 [47](47-6t-checklist-part1.md) §14.19 | 能用 |
| 关机、重启 | 拔着 USB 线 `systemctl poweroff`，手机关住；插着线关机，手机由充电器开起来，进关机充电（只有电池的画面，拔线就关，[28](28-battery.md) §10）；`reboot` 以后 `journalctl -b -1 \| grep -i watchdog` 写着 30 秒，`journalctl --list-boots` 里没有多出来的短启动（[47](47-6t-checklist-part1.md) §14.10） | — |
| 时钟 | `phone-clock show`（RTC 的 `since_epoch`、存着的偏移、RTC 加偏移离系统时钟多远）；`cat /sys/class/rtc/rtc0/hctosys` 是 1（RTC 编进了内核，§8.3）；`journalctl -u phone-clock`；关着 Wi-Fi、不插 SIM 卡重启，时间还对（[47](47-6t-checklist-part1.md) §14.10，[28](28-battery.md) §6） | 不联网开机是 1970（chroot 套件那次看到的，[41](41-design-gaps.md) §11） |

“Nura 上”一栏是 Nura 设备页的说法，不是 Kario 的结果；Kario 在整机上看到的记在 §16（§16.9 起：开机、模块、槽、电源键叫醒、关机、看门狗、蓝牙、移动数据、充电；§16.19：SIM 卡、听筒通话、IMS 注册、触摸屏、提醒滑块、Wi-Fi、GPU），别的**未上真机**。

### 8.1 GPU：phone-paint 在 Adreno 630 上合成

下表前三项上了真机（2026-11-28，报告 009，`400be56`）：GPU 测试镜像开机就在 GPU 上合成（`composing with FD630`，没有 `MESA-LOADER` 那几行），`a630_sqe.fw`、`a630_gmu.bin` 开机 5.6 秒就从 initramfs 加载上，没有 `-2`；测试镜像上 `$W perf` 的 GPU 几次也在 Adreno 上画（下面的门槛）。报告 008 的 GPU 测试镜像（`008/009-gpu`，2026-11-27）GPU 没起来，退回 CPU 画；沙箱和固件是那以后改的（[42](42-gpu-rendering.md) §4、§5）。其余几项**未上真机**。phone-paint 默认用 CPU 画（板子文件写着 `paint_gpu = "off"`，[42](42-gpu-rendering.md) §3）；设 `PHONE_PAINT_GPU=1` 后在 GPU 上合成（[42](42-gpu-rendering.md)；QEMU 上只用软件 GPU 验证过）。用 `phone-fajita.yml` 构建的镜像带 freedreno 版的 Mesa（42 §5）。经 USB 控制台（§7），在上面那些不开它都查过以后。打开它（连同下面几项要用的逐帧记录）：

```
mkdir -p /etc/systemd/system/phone-display.service.d
printf '[Service]\nEnvironment=PHONE_PAINT_GPU=1 PHONE_PAINT_TRACE=1 PHONE_PAINT_STEPS=/run/phone/steps.jsonl PHONE_PAINT_DUMP=/var/lib/phone/frames.jsonl\n' \
  > /etc/systemd/system/phone-display.service.d/gpu.conf
systemctl daemon-reload && systemctl restart phone-display
```

GPU 的测试镜像（§4 的 `KASEXTRA=yocto/kas/paint-gpu.yml`）开机就在 GPU 上合成，不用这个 drop-in 打开：drop-in 里去掉 `PHONE_PAINT_GPU=1`，只留逐帧记录的三个变量；要和 CPU 路径比（[47](47-6t-checklist-part1.md) §14.3、§14.4 的量法）就写 `PHONE_PAINT_GPU=0`，量完删掉。

| 要确认的 | 怎么看 | 算确认了 |
|----|--------|---------|
| 镜像默认走 GPU（只对 GPU 的测试镜像） | `grep paint_gpu /usr/share/phone/sku.json`；没有 drop-in 时开机，`grep 'phone-paint: gpu' /run/phone/gui.log`；再用 drop-in 写 `PHONE_PAINT_GPU=0`、重启 phone-display，看同一行和 `PHONE-GUI-READY` | `"paint_gpu": "compose"`；没有 drop-in 时有 `composing with`；`PHONE_PAINT_GPU=0` 时没有 `gpu:` 一行，features 里没有 `gpu`（环境变量优先） |
| 镜像里有带 freedreno 的 Mesa，GPU 固件在开机时加载 | `ls /usr/lib/gbm/dri_gbm.so`；`grep -c FD_MESA_DEBUG /usr/lib/libgallium-*.so`（构建时已经查过，[42](42-gpu-rendering.md) §5）；`dmesg \| grep -i -e a630 -e gmu -e zap -e adreno` | 文件在，计数不是 0；开机五六秒时（msm 绑定、内核的 fbdev 第一次打开 card，还在 initramfs 里）就有 `loaded qcom/a630_sqe.fw from new location`、`loaded qcom/a630_gmu.bin`，整个开机没有 `failed`、`-2` 或 zap 的错误。2026-11-27 起 GPU 的固件也在 initramfs 里（[42](42-gpu-rendering.md) §5，报告 009 上 5.60 s 加载）；报告 008 的那几个镜像开机那次是 `a630_sqe.fw failed with error -2`，到渲染器打开 card 才加载上 |
| EGL 和 GBM 在 card 的 fd 上起来 | `grep 'phone-paint: gpu' /run/phone/gui.log`；`grep -e MESA-LOADER -e 'EGL is not initialized' /run/phone/gui.log`；`journalctl -b -u phone-display \| grep PHONE-GUI-READY` | `composing with` 后面是 freedreno 给 Adreno 630 的名字（比如 `FD630`），不是 softpipe 或 llvmpipe；没有 `MESA-LOADER: failed to retrieve device information` 和 `EGL is not initialized`（报告 008 的 GPU 测试镜像就是这样退回 CPU 的：沙箱挡住了 Mesa 找设备，[42](42-gpu-rendering.md) §4；报告 009 上是 `FD630`、没有这两行）；features 里有 `gpu` |
| 按面板的刷新率翻页 | 打开主菜单、移动焦点、打开再关掉一个应用、滚动设置；然后 `grep 'motion:' /run/phone/gui.log \| tail -3` 和 `tail -1 /run/phone/steps.jsonl` | 转场和滑动里 `a frame every p50` 约 16.7 ms（60 Hz），`later than a frame and a half` 很少；最后一行的 `flips` 里完成的翻页最多比要求的少一个 |
| 带 freedreno 的沙箱 | 上面那行 `PHONE-GUI-READY`；`journalctl -b -k \| grep -i -e seccomp -e landlock`；`journalctl -b -u phone-display \| grep -e 'renderer restarted' -e crashed` | features 里有 `sandboxed landlock seccomp gpu`；没有把它杀掉的拒绝，也没有重启 |
| 设 `PHONE_PAINT_GPU=1` 后没有退步 | 再走一遍 §8 的屏幕和按键，再加：来短信的横幅、选项菜单（Tab）、相机取景、电源键灭屏再点亮、设置 › 辅助功能的颜色反转和颜色校正开了再关、放大（两个音量键一起按住 3 秒）开了再关、通话界面；然后 `grep -e 'drawing on the CPU' -e 'gpu:' /run/phone/gui.log` | 看起来都和 CPU 路径一样（滤镜和放大镜也在 GPU 路径上，[42](42-gpu-rendering.md) §4.2）；只有 `composing with`，从来没有 `drawing on the CPU from now on` |
| 出错时回到 CPU | 上面几项做完以后，drop-in 加 `PHONE_PAINT_GPU_FAIL=300`，重启 phone-display，打开主菜单、进出几个应用，直到下面那行出现；`grep -e 'failing on purpose' -e 'drawing on the CPU' /run/phone/gui.log`；然后从 drop-in 删掉它 | `failing on purpose at frame 300 (PHONE_PAINT_GPU_FAIL); drawing on the CPU from now on`；之后屏幕照常画、按键照常有反应，渲染器没有重启（[42](42-gpu-rendering.md) §7 的故意失败，这次在真的 GPU 上） |
| 翻页没被拒 | 上面几项做完以后 `grep 'page flip' /run/phone/gui.log` | 什么都没有；有的话是第一次被拒时内核看到的（`likely:` 几行，[42](42-gpu-rendering.md) §4.3），照 [47](47-6t-checklist-part1.md) §14.4 再查 |
| `phone-paint --bench`：GPU 的数字和画面 | 用几分钟以后：`systemctl stop phone-display; /usr/lib/phone/renderer --bench /var/lib/phone/frames.jsonl --size 1080x2180@4.5 > /var/lib/phone/bench.txt; systemctl start phone-display`（1080×2180：面板去掉上下各 80 行暗区；[37](37-motion.md) §5 第 6 条） | `gpu:` 那行是 Adreno；最后一行说 GPU 每步都正好是拆开的图层之和、和 CPU 路径最多差 2 级（超过就让这次运行失败） |

把 `/run/phone/gui.log`、`/run/phone/steps.jsonl`、`/var/lib/phone/bench.txt` 和 `journalctl -b -u phone-display` 发回来。删掉 `gpu.conf`（还有每帧都在变大的 `frames.jsonl`）就回到 CPU 路径。

**门槛：量出来再定（`$W perf`）。** 2026-11-27 在 6T 上跑过两遍（报告 008）：GPU 没起来，十二次都在 CPU 上画，都不过。2026-11-28 又跑了两遍（报告 009，测试镜像和 GPU 测试镜像）：`compose`、`raster` 几次都在 Adreno 上画（`gl: FD630`），十二次还是都不过：帧的 p95 整个面板上 14.9–17.7 ms、产品的屏幕上 7.9–17.9 ms，按键的 p95 73–134 ms，大半在上屏的 `show` 一段（69–117 ms），冷启动 236–311 ms；触摸没量到，`gate.play` 的第 47 行每次都没放完（下面「开发机」一段）。数字都在 [42](42-gpu-rendering.md) §10 末尾。6T 现在在 CPU 上画 1080×2340，机主觉得不够流畅；走哪条路照下面三条门槛定，数字从 `$W perf` 来：

- 在产品的屏幕大小上（480×640，放在 6T 面板正中），帧时间（画加上交给显示）的 p95 ≤ 16.7 ms；
- 按键到上屏、触摸到上屏的 p95 ≤ 50 ms：软件这一段，从内核给输入事件打的时间戳到显示它效果的那次翻页完成（[23](23-renderer-protocol.md) §3.1）；
- 每个应用冷启动（进程启动到第一页上屏，和 Shell 日志里 `ready <n>ms after start` 一样从进程启动算）≤ 300 ms。

phone-paint 一直在量（每帧几次读时钟，[23](23-renderer-protocol.md) §3.1）。`$W perf` 让它放一套固定的操作（`tools/perf/gate.play`，`PHONE_PAINT_PLAY`：打开主菜单、滚联系人（先用键把焦点移进列表，再在列表上拖）、打开短信、用九宫格打一条短信再删掉（返回键在屏上键盘开着时先收起键盘，所以按到短信列表出来为止，`key esc until com.phone.messages/list`，最多 4 次）、进出设置的几层（也在列表上拖）、在设置里连着推入推回（每个键都按在上一页的转场途中，[37](37-motion.md) §3「转场中途打断」）、回待机、图库），CPU、`PHONE_PAINT_GPU=1`、`PHONE_PAINT_GPU=raster` 三条路各在整个面板上和产品的屏幕上（`PHONE_PAINT_TARGET=480x640`）跑一次，一共六次。每次都经 `/run` 下的 drop-in（`kario-perf.conf`）重启 `phone-display`，应用都是冷启动；跑完删掉 drop-in、照原样再起 `phone-display`。最后排成一张表，写明过没过：

```
$W push                                   # 套件带上 perf.play
$W perf                                   # 每次一两分钟；--perf cpu-target,compose-target 只跑这两次
$W collect                                # 取回 build/phone/oneplus-fajita-t9/results/<这次>/
```

前提：手机没设锁屏密码、屏幕开着（操作从待机界面开始）。按键和触摸是渲染器自己放的，从放出的时刻算，不含内核和蓝牙键盘那一段，也不用接键盘。结果在手机的 `/var/lib/kario-test/results/<这次>/`：`perf.txt` 是表，`perf-<路>-<大小>.json` 是每次的数字（[23](23-renderer-protocol.md) §3.1），`perf-<路>-<大小>.log` 是那次的 `journalctl -u phone-display`，`perf-<路>-<大小>.inputs.jsonl` 是那次每个上屏的输入一行（`PHONE_PAINT_INPUTS`：毫秒、各段、`show` 的各段，产生的时刻 `at`（`CLOCK_MONOTONIC` 的毫秒），转场途中按下的键有 `moving`），`perf-<路>-<大小>.dump.json`、`perf-<路>-<大小>.allocs.pprof` 是那次的 Shell 放完操作时写的 dump 和分配的 profile（Go 的垃圾回收：[47](47-6t-checklist-part1.md) §14.32，[37](37-motion.md) §7），`times.txt` 有每次的秒数；`--perf-env '变量=值 …'` 给每次的 Shell 多加环境变量（比如 `GODEBUG=gctrace=1`）。表的每一行一次：`drawn` 是实际走的路（要了 GPU 却没起来时写 `cpu`）和画面大小；`frame ms`、`key ms`、`touch ms` 是 p50/p95/p99；`late/drop` 是动效里晚了、丢了的帧；`start ms` 是最慢的冷启动；`gate` 是这一行过没过。过不了的项、没放完的操作另起一行说明，转场途中按下的键另起一行（`keys made during a transition`，个数和 p50/p95/p99）；按键、触摸的 p95 按段各一行（`by part`：Shell 读到、Shell 的循环、应用、Shell 发出帧、渲染器读到、上屏 `show`），`show` 再按它自己的段各一行（`show p95 by its part`，[47](47-6t-checklist-part1.md) §14.3）；超过 50 ms 的输入按最耗时的段数一行，其中 `show` 最耗时的再按 `show` 里最耗时的段数一行；`page flips:` 一行是翻页本身（[47](47-6t-checklist-part1.md) §14.3）；`gl:` 一行是 GL 的渲染器（应该是 Adreno，不是 llvmpipe），最后一行 `PASS` 或 `FAIL`（退出码 0 或 1）。没有样本的项（比如没有触摸屏的板子）算没量到，这一行不算过。表和 JSON 记到 §16 新的一节（日期、提交、镜像），数字填进 [42](42-gpu-rendering.md) §10 的表；照它们定 `paint_gpu`（上一段）。

平时用手机时也能看：`phone-shell --dump` 让渲染器把从这次 Shell 启动以来的数字（真的按键和触摸，带内核的时间戳）写进 `/run/phone/paint-stats.json`，`/usr/lib/phone/renderer --stats` 排成表。只想换个大小看一眼：照上面 `gpu.conf` 那样在 drop-in 里加 `PHONE_PAINT_TARGET=480x640`（或 `640x480`；`@2` 是缩放，默认 2；比面板大时不管它，日志里说一句）。chroot 的套件也有这一步（`$K perf`，Shell 照 `shell-start` 那样起），GPU 固件的问题见 [47](47-6t-checklist-part1.md) §14.4。

开发机：`tools/perf/host.sh`（先 `make build`、`make paint`）跑同样的六次：Shell 的设备模式，phone-paint 无头（`PHONE_PAINT_HEADLESS=1`），像面板那样画、没有翻页，上屏是画完的时刻，GPU 是这台机器的（常是 llvmpipe），表和 JSON 在 `build/perf/`，每次的 Shell 的 dump 和分配的 profile 也在（`<路>-<大小>.dump.json`、`.allocs.pprof`），`perf.txt` 末尾几行是 Shell 的垃圾回收（`tools/perf/gc.py`，[37](37-motion.md) §7）。它只证明这一套能跑、数字齐全，数字不代表手机。默认的六次之后还有一次 `idle`（2026-12-08，熄屏时的唤醒预算，[28](28-battery.md) §3「熄屏时的唤醒预算」）：Shell 照样起来，不放操作、不保持亮屏，自己熄屏 20 秒后数 Shell 和它起的每个进程 300 秒里每分钟醒几次（`tools/perf/idle.py`），对着 `tools/perf/idle-budget.txt`，表在 `idle.txt` 和 `perf.txt` 末尾，超了预算 host.sh 也退出 1；`--runs idle --idle 120` 只跑这一次、数 120 秒。手机上的这一项是 `$W wakeups`（[45](45-6t-checklist.md) §14.58）结果里的「budget」一节。加 `--paced` 时只跑 CPU 的两次，phone-paint 把帧交给一块没有设备的模拟面板（`PHONE_PAINT_HEADLESS=paced`）：帧走实时显示的那套循环，按面板当时的刷新率每个周期交出去一张，所以动效挡住输入时量得出来（[37](37-motion.md) §2.6）。加 `--vblank` 时也只跑 CPU 的两次，模拟面板像 6T 的那样翻页（`PHONE_PAINT_HEADLESS=vblank`）：只有 60 Hz 一种刷新率（Shell 要别的时拒绝），一次只挂一个翻页，翻页在下一个 60 Hz 的垂直消隐完成、带完成的时刻，所以 `show` 的各段（等上一次翻页、等这一次翻页）和 `page flips:` 一行都量得出来（[47](47-6t-checklist-part1.md) §14.3）。这两种跑法默认只跑 CPU，`--runs` 也可以给 GPU 的（比如 `--runs "soft-target soft-full"`）：GPU 画进几张当 GBM 缓冲用的纹理，上屏这一步（画了多少、交出的各段）也量得出来（[42](42-gpu-rendering.md) §4.4）。带触摸屏的 SKU（默认的 `oneplus-fajita-t9` 就是）上放操作、又没读输入设备时，渲染器报一块放出来的触摸屏、没有键盘（`input`，`kind` 是 `touchscreen`，`name` 是 `played`，`ok` 是 false），Shell 和在 6T 上一样当它是没有键盘的手机（有焦点的输入框下面出屏上键盘），开发机上放的就和 6T 上一样：报告 009 每次都有的 `touch p95: not measured` 和 `line 47: no screen com.phone.messages/list` 是这样在开发机上复现、改掉的（[47](47-6t-checklist-part1.md) §14.3）。每次也写 `<次>.inputs.jsonl`。QEMU 的整机镜像上：把 `tools/phone-chroot/on-phone.sh` 和 `tools/perf/gate.play`（改名 `perf.play`）放进 `/var/lib/kario-test/kit/`，`KARIO_TARGET=whole sh /var/lib/kario-test/kit/on-phone.sh perf`（**未验证**：没在 QEMU 上跑过）。放另一套操作：`$W --play 文件 perf`（套件先带上它）、`tools/perf/host.sh --play 文件`；和安卓按键机比较时放的是 `tools/android-compare/tasks.play`（[40](40-testing.md) §8）。

手势分开计时（[37](37-motion.md) §2.15：打开一页、甩列表、从左边缘拖回、拉下通知中心、切换应用，每个是表里的一行、门槛的一项；开发机上是 `tools/perf/host.sh --gestures`），6T 上（**未上真机**）：

```
$W --play tools/perf/gestures.play --perf cpu-full,cpu-target perf   # 两次，每次约一分半
$W collect
```

前提和上面一样（没有锁屏密码、屏幕开着、从待机开始）。发回 `perf.txt` 和两个 `perf-cpu-*.json`、`perf-cpu-*.log`。看什么：`scene` 开头的五行（每个手势的帧 p50/p95/p99、面板上的间隔、晚了和丢了的帧、超过预算的帧）；`back` 一行和开发机上比（整个面板上开发机每次返回的第一步一帧 11–12 ms，Shell 那一帧画 10–28 ms）；`flick` 一行也比（2026-12-04 起甩动的一步只把正文的行拷一遍，[37](37-motion.md) §2.16：开发机上整个面板的中位数从 11 ms 左右降到 6–8 ms；6T 上**未上真机**）。GPU 测试镜像上可以再加 `compose-full,compose-target`。之后再跑 `gate.play` 要先 `$W push`（或 `$W --play tools/perf/gate.play perf`）：不带 `--play` 的 `perf` 放的是手机上套件里那一份。

典型画面的开销（[23](23-renderer-protocol.md) §11：主菜单的宫格、按键滚动的列表、推入推回、打字，各是表里 `scene` 开头的一行），6T 上（**未上真机**）：

```
$W --play tools/perf/screens.play --perf cpu-full,cpu-target perf   # 两次，每次约一分钟
$W collect
```

前提和上面一样。发回 `perf.txt` 和两个 `perf-cpu-*.json`。看 `home`、`scroll`、`page`、`type` 四行，和 23 §11 的表比（开发机上的数，2026-12-09 起推入推回的交出减半、打字少四成）。

重度用户的快慢（[37](37-motion.md) §9：每个应用的冷启动、热启动，几千个联系人、几千条短信、几百张照片时的按键到上屏，每个进程的内存）：开发机上 `tools/perf/apps.sh`（`tools/perf/seed.py` 做数据，`host.sh --vblank --seed` 放 `tools/perf/apps.play`，`tools/perf/apps.py` 出表，每次的内存在 `<次>.mem.json`）；6T 上见 [45](45-6t-checklist.md) §14.130（数据放在单独的模拟目录里，不碰用户的）。

**每一项都过了以后**（要 `raster` 的还要 [47](47-6t-checklist-part1.md) §14.4 的 L2 那几项），把它定成这块板子的默认，不再靠 drop-in 或 `paint-gpu.yml`：`sku/boards/oneplus-fajita.toml` 里改成 `paint_gpu = "compose"`（或 `"raster"`），注释里写上日期和量到的数；`tools/sku_test.py` 的 `test_paint_gpu` 现在要求所有 SKU 默认都不开，跟着改；[42](42-gpu-rendering.md) §3、§10 和 [37](37-motion.md) §5 第 8 条说「所有板子都是 `off`」的地方一起改。然后 `make sku-gen SKU=oneplus-fajita-t9`、照 §4 构建、§6 刷入；chroot 的套件由 `tools/sku.py files` 生成 `sku.json`，`$K push` 带过去。`PHONE_PAINT_GPU=0` 仍然能在一台手机上关掉它（环境变量优先）。

### 8.2 起不来时：失败那次的日志和 ABL 的命令行

2026-11-24 那台 6T 上就是这样查出来的（§1），下次起不来照做。除了第 3 步的 `set_active`（只改 GPT 里槽的属性）都只在内存里跑，不写手机。先在电脑上打一个 `test-kb.img`：Kario 的内核加 Nura 的 initramfs，命令行用 Kario 自己的。Nura 的 initramfs 不管 `root=`，起来进它的调试 shell，所以 Kario 的根文件系统起不来时它也起得来。要 Nura v26.06 给 6T 的启动镜像（`~/kario-images/nura-boot.img`）和 AOSP 的 `unpack_bootimg`、`mkbootimg`（构建里的 `mkbootimg-native`，§4）：

```
unpack_bootimg --boot_img boot-oneplus-fajita.img --out kario   # kario/kernel：Image.gz 接 6T 的设备树
unpack_bootimg --boot_img nura-boot.img --out nura               # nura/ramdisk：Nura 的 initramfs
mkbootimg --header_version 0 --kernel kario/kernel --ramdisk nura/ramdisk \
  --cmdline 'root=PARTLABEL=userdata console=ttyMSM0,115200 phone.gui=1 console=tty0' \
  --base 0 --pagesize 4096 --kernel_offset 0x8000 --ramdisk_offset 0x01000000 \
  --second_offset 0x00f00000 --tags_offset 0x100 -o ~/kario-images/test-kb.img
```

1. 看现象，记下从开机到出事的秒数和屏幕上的字（拍照）：
   - 屏幕上有内核的字和 `phone-initramfs:` 几行，过十几秒重启，一遍又一遍：initramfs 没找到或没挂上 userdata，最后几行写着为什么（也在 pstore 里）。重启时按住音量上进 fastboot（槽没标过“成功”时，ABL 数完次数也会停在 fastboot）。
   - 十几秒就回到 fastboot：2026-11-24 那次就是这样（17 秒），自己挂根的内核挂上了 ABL 给的 Android 分区、跑了 Android 的 init（§1）。带 initramfs 的镜像不该再这样：取 pstore（第 2 步）。
   - 内核的字停在 `Waiting for root device`：那是不带 initramfs 的旧镜像（`fajita-flash.sh` 现在拒绝它）。
   - systemd 起来了、Kario 的界面没出来：已经过了挂根这一层，照 §7 连 USB 控制台。
   - A/B 布局，`phone-initramfs: slot a, marked successful, failed verification: marked unbootable, slot b made active for the bootloader to start`，重启一次就从 b 起来（b 上是什么就起什么：上一个 Kario，或者第一次 A/B 刷机前的 OxygenOS、userdata 布局）：a 是好的槽，它的根槽验不过（存储坏了，或 `system_a` 被写坏了），initramfs 重启前把它交给了 b（[25](25-system-update.md) §1.2，[43](43-phone-partitions.md) §3.3）。`fajita-flash.sh slots` 里 a 是 `unbootable yes`、`successful no`，b 是当前槽；b 是 A/B 布局的 Kario 时，它的日志里有 `slot a, the good one, was given up …`，Shell 通知「系统是从备份启动的」（§15.4 第 4 步）。a 等下一次更新（或 `--layout ab flash`）重写，别 `fastboot set_active a`（它的系统还是坏的）。同一处写着 `boot_a is not this boot image`（`fastboot boot` 起的镜像不是 `boot_a` 里那个）或 `no partition system_a`（内核没找到这个分区）时不写 GPT，照旧 10 秒重启；后一种会一直重启，按住救援模式的按键（[43](43-phone-partitions.md) §8.4）或进 fastboot。写着 `nowhere to turn`（b 没标过成功）时也不写 GPT，但不重启，进救援模式（原因 `This system does not pass verification, and no other system on the phone is known to work.`）：在那里看日志、关机，进 fastboot 重刷（§15.4 第 4 步）。这一条**未上真机**，在手机上照 §15.4 第 4 步试。
2. 失败那次的内核日志和 ABL 的命令行：**不要断电**（ramoops 在内存里，热重启才留得住），回到 fastboot 后紧接着 `fastboot boot ~/kario-images/test-kb.img`，在它的调试 shell 里（`telnet 172.16.42.1 23`）：

   ```
   mount -t pstore pstore /sys/fs/pstore 2>/dev/null; ls -l /sys/fs/pstore
   for f in /sys/fs/pstore/*; do echo "== $f"; tail -c 60000 "$f"; done | sed 's/androidboot.serialno=[^ ]*/androidboot.serialno=<serial>/g' > /tmp/pstore.txt
   sed 's/androidboot.serialno=[^ ]*/androidboot.serialno=<serial>/' /proc/cmdline > /tmp/cmdline.txt
   ```

   `console-ramoops-0` 是失败那次的控制台：`Kernel command line:`、`phone-initramfs:` 那几行、最后是怎么结束的。2026-11-24 那次它有 55 562 字节，ECC 改正了 5 个字节、434 块改不回来，有乱码，可 `Kernel command line:`、`Run /bin/init` 和 Android 的 init 的报错都读得出来。`dmesg-ramoops-*` 只在 oops、panic 以后才有（那时的内核是 `CONFIG_PANIC_TIMEOUT=0`：panic 以后停住，不自己重启；[45](45-6t-checklist.md) §14.52 以后的镜像 panic 5 秒后自己热重启）。`ls` 是空的：要么那次 Kario 的内核根本没跑，要么 ramoops 没留下来（长按电源键的复位会不会清掉它**未核实**）。`/tmp/cmdline.txt` 里 Kario 那一段后面的都是 ABL 加的（2026-11-24 的结果在 §1）；新启动镜像的 initramfs 也把整条命令行写进日志（`command line:` 那一行）。两个文件照 §9.1 的办法用 `nc` 传回电脑。系统起得来时同样的东西在 `bringup-log -a` 里。
3. `fastboot boot` 什么镜像都是 `Load Error`：多半是 ABL 把槽标成了不可启动（连续失败用完了次数；A/B 布局里也可能是 initramfs 交出去的好槽，第 1 步）。`fastboot getvar current-slot`，再 `fastboot getvar slot-unbootable:a` 和 `fastboot getvar slot-retry-count:a`（当前槽是 b 就问 b）；是 `yes` 和 `0` 就 `fastboot set_active a`：ABL 清掉标记、给它 7 次，`fastboot boot` 又能用（2026-11-24 就是这样恢复的；2026-11-29 回 OxygenOS 反复重启以后也是，§9）。`yocto/fajita-flash.sh slots` 一次打出 `current-slot` 和两个槽的 `unbootable`、`retry-count`、`successful`（不写手机）。两个槽都是 `unbootable yes`（报告 015，§16.20）：`fastboot --set-active=b`，再 `fastboot --set-active=a`，两个槽都清掉标记、都有 7 次，a 活动，a 用完了 ABL 退回 b；然后 `fajita-flash.sh slots` 应该是两个槽都 `unbootable no`、`retry-count 7`。手工写过分区以后也这样做一遍。userdata 布局的 `test`、`flash` 每次都先把当前槽设为活动，A/B 布局的设它用的那个槽（另一个没标过成功时先设另一个，§15.3），`restore` 两个槽都设一遍；三个都在写以前和设完以后打出槽的状态。
4. QEMU 上的对照（`make yocto-userdata-test`，2026-11-24 在构建机上跑过，2026-11-25 又跑过，约 3.5 分钟）：4096 字节扇区的 SCSI 盘上摆着 6T 的分区名（`boot_a/b`；`system_a/b` 上没有文件系统；`userdata` 是镜像的根文件系统，加上 6T 的 `/init` 链接和 fstab 的 `/` 行），命令行末尾照那次的样子模拟 ABL：`androidboot.*` 里夹着指向这块盘的 `system_a` 的 `root=PARTUUID=…`；另一次是不带 `root=` 的命令行，再加上 `skip_initramfs rootwait ro init=/init androidboot.slot_suffix=_a`。经 initramfs 两次都找到 `/dev/sda5`、读写挂上，systemd 按 fstab 的 `/` 行把文件系统长满分区，自测的第一个用例过了；不带 initramfs（以前的启动镜像）时，没有追加的那次内核自己按 `root=PARTLABEL=userdata` 挂上、自测也过了，追加了的那次内核去挂 `system_a`，`VFS: Unable to mount root fs`（这块盘上它是空的；手机上是 Android 的系统，跑起了它的 init），这次开机在内核 panic 时就结束。2026-11-30 起后面多了意外关机的两次开机（[43](43-phone-partitions.md) §8.7），整个测试约 8.5 分钟。

### 8.3 内核模块：lockdown 下只加载签了名的

Kario 的内核都强制 lockdown（integrity，`phone-lockdown.cfg`；6T 的基础配置是 Nura 的，本来就这样，原来 Kario 的片段没有定下它）：内核只加载带签名、签名的密钥的证书它自己带着的模块。模块在安装那一步签名（先去掉调试信息：打包不动签了名的模块），用构建目录的密钥 `$WORK/ota-keys/kernel-modules.pem`：`yocto/ota-keys.sh` 生成（`make ota-keys`，`make yocto-build` 先跑它），不进 git；`phone-kernel.inc` 把它放到 `certs/kario-modules.pem`（`CONFIG_MODULE_SIG_KEY`），内核编进去的就是它的证书。

2026-11-24 第一次整机开机（`d4856a3` 的镜像，[41](41-design-gaps.md) §18）一个模块也没加载，每次都是 `Lockdown: modprobe: unsigned module loading is restricted`：没有 RTC、电池、充电器、声卡；`qrtr` 是模块，`tqftpserv` 报 `socket(AF_QIPCRTR): Address family not supported`，调制解调器的 remoteproc 也是模块，`rmtfs` 报 `Failed to get rprocfd`；`uim-select` 每两秒要一次 qrtr、等满 60 秒，排在它后面的 Shell 晚了一分钟才上屏；「VPN（设备）」的 `netlink receive: no such file or directory` 也是它：Shell 的按应用防火墙要 `nft_ct`，加载不了时 nf_tables 回 `ENOENT`（WireGuard 本来就编进了内核）。原因（读构建机上的文件，**实测**）：1094 个模块都签了名，签名的却是 bt-work 那次构建时内核自己生成的密钥（序列号 `53:01:12:ad…`），刷进去的内核是 fajita-work 编的，只带它自己生成的那把（`5b:c1:aa:4a…`）。两个构建目录共用 sstate：fajita-work 的模块包（`do_package_write_rpm`）是从 bt-work 留下的 sstate 取的，启动镜像却用 fajita-work 自己编的内核做；内核自己生成的密钥每次构建都不一样，又不在任务签名里，sstate 分不出来。内核把「没签名」「没有这把密钥」「算法不认识」报成同一句话，所以看起来像没签名。打包没有去掉签名（OE 不 strip 签了名的模块）。

现在（构建过、QEMU 上验过；2026-11-26 整机上看到了（报告 007 的基本检查）：`nft_masq` 和它要的模块带着内核验得过的签名加载上，去掉签名的那份被拒，`/sys/class/rtc/rtc0/hctosys` 是 1）：

- 密钥固定在构建目录里，它的校验和进了内核任务的签名：密钥不同，sstate 里就是不同的内核和模块，不会再配错。代价：各个构建目录的密钥不同，内核（QEMU 的也是）不再在构建目录之间共用 sstate，每个构建目录自己编一次。
- 镜像构建时核对（`phone-modsig.bbclass`，`files/phone-modsig-check.py`）：根文件系统里每个 `.ko`，还有内核开机时从 initramfs 里加载的（2026-12-13 起），都在启动镜像里那个内核的版本目录下、带签名、用构建目录的密钥签的、验得过，那个内核也带着这把密钥的证书；不然 `do_image_qa` 失败（`modules-signed`）。`d4856a3` 的镜像过不了：1094 个模块都是 `signed by a key the kernel does not have`。`yocto/modsig-test.py` 测它（`make test`、CI）；`scripts/yocto-check.py` 另外拦住让内核自己生成签名密钥的配置。
- initramfs 是部署出来的那个文件（`PHONE_MODSIG_INITRAMFS`：内核打包进去的 `INITRAMFS_IMAGE`，没有就是启动镜像带的 `phone-initramfs`），内核打包、`phone-bootimg` 和 `phone-abboot` 拿的也是它；`PHONE_INITRAMFS_EXTRA` 可以给它加模块。initramfs 自己的 `do_image_qa` 查不了：它等不到内核的部署那一步，内核打包它、做启动镜像时反过来要等它。读不出来的文件也报成一行 FAIL：比头还短的启动镜像（原来抛出 `struct.error`，检查没有结果）、内核比头里写的短的启动镜像、截断的或者不认识怎么压缩的 initramfs。
- 不在内核树里的模块（树外编的、只有二进制的）由 `phone-module.bbclass` 在安装后用同一把密钥签（[24](24-sku-framework.md) §8.7.2）。
- 编进内核的（`phone-fajita.cfg`）：6T 一直有、用户态一开始就要、又不带固件的。IPC 路由 `qrtr`、它到 DSP 的通道 `qrtr-smd` 和 DSP 启动时要问的 PD mapper（rmtfs、tqftpserv、基带的 QMI 客户端一起来就开 qrtr 套接字，是模块时每开一个都要加载一次）；PMIC 的 RTC `rtc-pm8xxx`（内核在用户态之前按它设时钟，`hctosys` 是 1，phone-clock 不用等）；电量计 bq27411（`bq27xxx_battery` 和它的 I2C 部分）、PMI8998 的充电器（`qcom_smbx`）和它读的 ADC（`qcom-spmi-rradc`），Shell 一起来电池就在。
- 照旧是模块（签了名）：要从根文件系统加载固件的，调制解调器和各个 DSP（remoteproc）、IPA、Wi-Fi（ath10k）、视频（venus）、声卡：编进内核的话，它们会在根文件系统挂上以前、从 initramfs 里要固件，只要一次。还有用到时才加载的 `nft_ct`、NAT（Shell 的防火墙、热点，nf_tables 自己加载）。WireGuard 本来就编进了内核（`phone-vpn.cfg`）。
- 查（整机）：`cat /sys/kernel/security/lockdown` 是 `[integrity]`；`/usr/libexec/phone/module-check.sh` 重新加载一个模块（默认 `nft_masq`）和它依赖的，内核验过签名（没有 `E` 污染），它的副本后面多一个字节（内核找不到签名）就被拒绝（`Operation not permitted`），打出 `PHONE-MODULES: PASS`，模块留成原来的样子；`modinfo -F signer nft_masq` 是 `Kario kernel modules (development)`。QEMU 的开机自测每次先跑它（`make yocto-selftest`）。
- QEMU 的内核（linux-yocto 6.18）原来既没有模块签名，也没有 lockdown，连 securityfs 都没有（读不出 lockdown 的级别，`module-check.sh` 第一次就因此失败）；`phone-lockdown.cfg` 给所有 Kario 的内核，QEMU 的开机自测现在也在 lockdown 下跑（2026-11-25：`PHONE-MODULES: PASS`，整套自测通过）。

### 8.4 屏幕上是「QUALCOMM CrashDump Mode」

这是引导固件的崩溃转储模式。固件的下载模式开着时复位（panic 后的重启，或内核卡死后硬件看门狗的复位；TrustZone 也可能自己把看门狗的复位当成崩溃），它就停在这里，留着内存等人转储，USB 上是 `05c6:900e`（QUSB_BULK），等电脑来读（§8.5）。Kario 什么都不在跑，手机一直停着，直到有人按住电源键。机主用镜像 016 的手机就停在过这里，谁也说不出为什么（那个内核 `CONFIG_PANIC_TIMEOUT=0`，也没有卡死检测）；[41](41-design-gaps.md) §13 的黑屏也是。有了 [45](45-6t-checklist.md) §14.63 的 kario-bsp 补丁，6T 的内核开机就把下载模式关掉，panic 5 秒后自己重启回 Kario，下一次开机存下内核的日志；那以后这个画面应该只在卡死、一直到硬件看门狗复位时出现，或在旧镜像上（是不是这样见 [45](45-6t-checklist.md) §14.63，**未上真机**）。出现时：

1. 把整个屏幕拍下来（固件写在上面的几行不在任何文件里）。记下时间、出事前手机在做什么（亮屏还是熄屏、通话、充电、屏幕上的应用），起来以后记下镜像（`cat /usr/share/phone/source.txt`）。
2. 手边有电脑时 `lsusb | grep 05c6`（应该是 `05c6:900e`），先照 §8.5 把内存转储下来再做第 3 步：只读，不要 firehose 引导程序，复位以后就没了。不用 MSM 下载工具，也不用 edl 的写入命令（§3.4）。
3. 重启：拔掉 USB 线，按住电源键直到出现 bootloader 的标志（像出 EDL 那样最多 40 秒，§9.1；不行就电源 + 音量上 20 秒）。别用别的办法断电：ramoops 在内存里。
4. Kario 起来以后先读这次开机存下的东西，别的都放后面：
   - 有 phone-lastboot 的镜像（[45](45-6t-checklist.md) §14.52）：设置 › 关于手机 › 上次重启（连下面那一行一起拍），再 `kario device bugreport`（开发者模式，[27](27-usb-typec.md) §4）：它打出 `last restart:` 和内核的那一行，zip 里的 `restarts/last.txt` 第一行就是它，下面列出崩溃那次启动的文件。或者经 USB 控制台（§7）：`phone-lastboot show; tar czf /tmp/crash.tgz /var/lib/phone/crashes`。
   - 在它之前的镜像（016 和更早）：systemd-pstore 已经把 pstore 里的东西挪到了 `/var/lib/systemd/pstore`：`ls -lR /var/lib/systemd/pstore; tar czf /tmp/crash.tgz /var/lib/systemd/pstore`。
   - 两种都要：`journalctl -b -1 -o short-iso > /tmp/journal-1.txt`（崩溃那次启动的日志，写到 userdata 上的那么多）和 `dmesg | grep -i -e ramoops -e pstore > /tmp/ramoops.txt`（这块区域的 ECC 错误说明复位没把它完整留下）。
5. 带回来：照片、zip 或 `/tmp/crash.tgz`、`/tmp/journal-1.txt`、`/tmp/ramoops.txt`（经 USB 控制台的网络 `scp root@172.16.42.1:/tmp/crash.tgz .`，§7），文本里的序列号照 §8.2 那样遮掉。什么都没存下（上次重启是「断电」，目录是空的）说明结束这个模式的那次复位没保住内存：也记下来，它回答 [45](45-6t-checklist.md) §14.63 第 4 步。

### 8.5 读 CrashDump：内存转储（Honor 的办法）

停在 900e 的手机讲 Sahara 的内存调试（memory debug）协议：引导固件自己报出一张内存区域表，电脑照表一块块读，不要 firehose 引导程序，也不往手机写任何东西。2026-12-01 Honor 这样读了一次 CrashDump，几分钟就知道是谁让手机停下的（§16.21、[45](45-6t-checklist.md) §14.64）。以后看到「QUALCOMM CrashDump Mode」都这样读，读完再做 §8.4 的第 3 步。

1. 电脑上（不进镜像）：把 [bkerler/edl](https://github.com/bkerler/edl)（GPLv3，Python）装进一个 venv。让普通用户能打开 05c6 的设备：`/etc/udev/rules.d/51-qcom-edl.rules` 写一行 `SUBSYSTEM=="usb", ATTR{idVendor}=="05c6", MODE="0666"`，再 `sudo udevadm control --reload; sudo udevadm trigger`。
2. 在一个新目录里（比如 `dump-20261201-1246`）跑 `edl.py memorydump`（Honor 用的命令）。它先列出区域表，再把每个区域存成一个文件；看到全部读完、没有报错再往下走（Honor 那次：44 个区域，共 8.1 GB）。下面的文件名以工具列出的为准。
3. 依次读四样东西：
   - TrustZone 的诊断日志，在 OCIMEM 的 0x14693000。OCIMEM 从 0x14680000 起，共 256 KiB，日志在 OCIMEM 那个文件的 0x13000 处：`dd if=OCIMEM.BIN bs=4096 skip=19 count=8 2>/dev/null | strings -n 6 > tzdiag.txt`（没找到就 `strings -n 6 OCIMEM.BIN | grep -e NOC -e Fatal` 搜整块）。看 `Fatal Error:` 和它前面几行：`SYSTEM_NOC ERROR`、`CONFIG_NOC ERROR` 是片上总线的错误（怎么读见 [45](45-6t-checklist.md) §14.64），`XPU` 是内存保护，`WDog` 是看门狗。方括号里是开机以来 19.2 MHz 计数器的值，除以 19 200 000 得到秒；内核比它晚起大约 4 s（引导固件的时间）。
   - pstore 的控制台。ramoops 从 0xac300000 起，共 4 MiB（DT 的 `ramoops@ac300000`）；前 1.5 MiB 是 6 个 panic 记录，控制台那块在 0xac480000，256 KiB。它开头 12 字节是头（`DBGC`、写到哪里、写了多少），后面是文本，写满了从头接着写。在区域表里找包含 0xac480000 的 DDR 区域，记下它的起始地址 BASE：`dd if=DDR.BIN bs=4096 skip=$(( (0xac480000 - BASE) / 4096 )) count=64 2>/dev/null | strings -n 4 > console-ramoops.txt`。这是内核直到 SoC 复位那一刻的控制台，结束 900e 的那次复位保不住内存时（§8.4 第 4 步什么都没有）也在。要确认它是全的，在 DDR 文件里搜它的最后一行：printk 的环形缓冲区也在内存里。
   - PMIC 的复位原因，在区域表里名字带 PMIC 或 PON 的那块。PS_HOLD 热复位是 SoC 自己要的复位（TrustZone 的致命错误、看门狗、内核重启都走这条路）；KPDPWR 是长按电源键。Honor 那次是 PS_HOLD 热复位。怎么解码这块 Honor 的记录里没写，下次请补上。
   - 照片上固件写的几行（§8.4 第 1 步）。
4. 带回来：`tzdiag.txt`、`console-ramoops.txt`（序列号照 §8.2 遮掉）、工具列出的区域表、复位原因、照片。转储本身是整块内存，里面有手机当时内存里的一切（Wi-Fi 密码、短信、密钥）：只在自己的电脑上读，别上传，读完删掉。

## 9. 回到 Android

Kario 只写了 `dtbo_a/b`、`boot_a/b` 和 `userdata`；`system`、`vendor`、`vbmeta` 和各固件分区还是 OxygenOS 的（A/B 布局另写了 `system_a/b`，[43](43-phone-partitions.md) §3.1），但两个槽的不一定是同一个版本：OTA 只写另一个槽，§9.1 那台手机最后跑 OxygenOS 11.1.2.2 的是 b 槽，a 槽是以前的版本。回去的办法，从轻到重：

- `yocto/fajita-flash.sh --stock <目录> restore`：目录里是同一个 OxygenOS 完整包（这台手机是 11.1.2.2）的 `payload.bin` 解出来的 `boot.img`、`dtbo.img`、`vbmeta.img`、`system.img`、`vendor.img`（§15.2 第 1 步）。没有 `--stock`、缺哪一个都拒绝：备份里只有 `boot`、`dtbo`，凑不成一个能起来的槽。脚本照下面的顺序做，前三步哪一步不过就停下，手机上一个字节也不写：
  1. 核对五个文件是一个版本（`yocto/fajita-stock.py check`）：`vbmeta.img` 里记着 `boot`、`dtbo` 的 SHA-256 和 `system`、`vendor` 的 dm-verity 哈希树的根。脚本算一遍 `boot.img`、`dtbo.img` 的摘要，照 avbtool 的做法从头算一遍 `system.img`、`vendor.img` 的哈希树，和镜像里带的树、`vbmeta.img` 里的根比；`vbmeta.img` 把某个分区交给它自己镜像尾上的 vbmeta 时（chain），到那里去核对。两个包混在一起的、解包工具没写哈希树的（那一段是 0，留给手机上的 update_engine 算；dm-verity 读到哪块错哪块）、`vbmeta.img` 还描述脚本不写的分区的，都拒绝。
  2. 看 userdata 要什么：从 `vendor.img` 里找出 fstab 里 `/data` 那几行。都有 `formattable` 时，OxygenOS 第一次开机见 userdata 是空的，自己建文件系统，脚本只擦掉它、把开头 1 MiB 写成 0。没有时（一加 SDM845 的 fstab 是 `wait,check,fileencryption=ice,quota,reservedsize=512M`，没有 `formattable`），fs_mgr 挂不上空的 userdata，手机起不来，所以脚本自己做一个空的 ext4（`yocto/fajita-stock.py userdata`）：用电脑上的 `mke2fs`（e2fsprogs；`MKE2FS` 可以指定一个），照 Android 的 `mke2fs.conf`（`fastboot -w` 交给它自己那个 `mke2fs` 的那份：4096 字节的块、256 字节的 inode、`has_journal,extent,huge_file,dir_nlink,extra_isize,uninit_bg`，不开 `metadata_csum`、`64bit`），inode 表和日志留给内核去清（`lazy_itable_init`、`lazy_journal_init`），做成带洞的映像，再自己转成 Android 稀疏镜像：洞是「不用管」的块，100 多 GB 的 userdata 只写不到 1 MB。核对超级块的特性，电脑上有 `e2fsck` 就 `e2fsck -fn` 读一遍。`encrypt`、`quota` 这些是 OxygenOS 第一次挂的时候自己加的（fs_mgr 跑 tune2fs），和 `fastboot -w` 之后一样。没有 `mke2fs`、或者 `/data` 只有 f2fs，就拒绝，说要装 e2fsprogs。`fastboot -w`、`fastboot format` 脚本一律不用（下面「为什么」第 1 条）。
  3. 选槽：备份里哪个槽的 `boot` 正是这个包的（§9.1 那台是 `boot_b.img`），那个槽跑过这个版本，它的固件（`modem`、`dsp` 这些，脚本不写）也是这个版本的，就从它起；都不是、或者两个都是，就从现在的槽起。
  4. 写：先写另一个槽，再写要起的槽，每个槽依次 `vbmeta`、`boot`、`dtbo`、`vendor`、`system`（写以前每个分区都核对过够大）；`fastboot erase userdata`，再写第 2 步的空 ext4（或 1 MiB 的 0）。写以前打出两个槽现在的 `retry-count`、`successful`、`unbootable`。
  5. `fastboot --set-active=<另一个槽>`，再 `--set-active=<要起的槽>`：两个槽都清掉不可启动的标记、各有 7 次（§8.2）。要起的槽连着失败 7 次时，ABL 退到的另一个槽是同一个版本。
  6. 删掉备份目录里的 `kario.txt`，重启。OxygenOS 第一次开机要几分钟（建加密、走开机向导）。

  `-n` 演练不用手机：一样核对五个文件，说 userdata 是哪一种，照做一个 64 MiB 的试验镜像（这一步要 `mke2fs`），列出全部 fastboot 命令（现在的槽按 a 算；加 `-b <备份目录>` 时按备份选槽）。
- IMEI 没了、指纹录不进（MSM 工具或别的东西动了那几个分区）：`yocto/fajita-flash.sh restore-efs twrp-fajita.img`，经 TWRP 把备份里的 `persist`、`modemst1`、`modemst2`、`fsg`、`fsc`、`oem_dycnvbk`、`oem_stanvbk` 写回去，每个写完再读一遍核对。TWRP 起不来时改在 Nura 的调试 shell 里写回，见 §9.1。
- 进不了 fastboot：MSM 下载工具（§3.4），重新解锁（§3.3：MSM 工具会重新上锁），然后 `restore-efs`（或 §9.1）。

**为什么以前的 `restore` 让 OxygenOS 反复重启**（报告 011，2026-11-29，§16.18）：那时它只写两个槽的 `boot`、`dtbo`，`set_active` 现在的槽（a），再 `fastboot -w`。

1. **userdata 擦了、没有文件系统**（实测加推断）：`fastboot -w` 先擦 userdata，再用电脑上的 `mke2fs` 做 ext4。Debian 的 platform-tools 不带 `mke2fs`，系统的 `mke2fs` 1.47.0 不认 fastboot 要的 `-E android_sparse`，于是 `mke2fs failed with status 1`、`Cannot generate image for userdata`，这时 userdata 已经擦了（实测）。OxygenOS 的 fstab 没有 `formattable`，fs_mgr 不在空分区上建文件系统，`/data` 挂不上，init 走不下去，手机重启；7 次以后 ABL 把 a 标成不可启动（`slot-retry-count:a: 0`、`slot-successful:a: no`，实测）。fstab 没有 `formattable` 是照一加 SDM845 的 fstab（OnePlus 6 的 OxygenOS 10 里的、LineageOS 收的 `fstab.qcom`）推断的，这台手机上 OxygenOS 11 的没读过（新 `restore` 会从 `vendor.img` 里读出来打出，§15.2）；fs_mgr 怎么做是照 AOSP 的源码。
2. **a 槽不是一个版本**（推断）：Kario 只写 `boot`、`dtbo`、`userdata`，a 槽的 `system`、`vendor`、`vbmeta` 是 OTA 到 11.1.2.2 以前的版本。11.1.2.2 的 `boot` 配旧的 `system`：引导程序按旧 `vbmeta` 里的摘要验 `boot`（解了锁只警告），内核的 dm-verity 按旧 `vbmeta` 里的根验 `system`、`vendor`（照样验）；就算验过了，内核和 system、vendor 也不是一个版本。userdata 好好的也多半起不来（模拟的手机就是这样：§9 的测试）。
3. **vbmeta**：要写包里原样的（标志位 0，验证和 dm-verity 都开着）。五个文件核对过是一个版本，就用不着关验证；关了（`fastboot --disable-verity`）只会把一个不配的 `system` 藏起来。以前的 `restore` 不写 `vbmeta`，a 槽留着旧版本的。
4. **固件**：`modem`、`dsp`、`bluetooth`、`abl`、`xbl` 这些在禁写名单里，脚本不写；两个槽的固件不是一个版本时，从配不上的那个槽起来可能没有信号、甚至起不来（§3.2）。所以第 3 步优先跑过这个版本的槽。剩下的风险：备份里两个槽的 `boot` 都不是原厂的时，看不出哪个槽的固件配这个包。
5. **`fastboot boot boot.img` 报 `Load Error`**（实测）：不是镜像坏了，是当前槽被标成了不可启动（§8.2 第 3 步、§16.1），`fastboot set_active a` 以后就好（报告 011 就是这样回到 Kario 的）。

不要做的：手机上不是原厂系统时**不要重新上锁 bootloader**（`fastboot oem lock` / `flashing lock`），会锁死成砖；也不要把 A/B 布局构建出的 `….vbmeta` 刷进 `vbmeta_a`、`vbmeta_b`，不要为它 `fastboot flash avb_custom_key`：6T 的 ABL 据社区报告认自己的钥匙，可锁上以后 vbmeta 还要有 `vendor`、`dtbo` 的描述，Kario 的没有（[43](43-phone-partitions.md) §7.1）；不要 `fastboot erase` 或刷写 `modem`、`persist`、`modemst*`、`fsg`、`fsc` 这些分区（`flash` 只碰 `dtbo`、`boot`、`userdata`，A/B 布局另加 `system`；`restore` 写的是 OxygenOS 的 `vbmeta`、`boot`、`dtbo`、`vendor`、`system` 和 `userdata`；这些分区在脚本的禁写名单里，`restore-efs` 只在核对过的备份上写回）；回 OxygenOS 时不要 `fastboot -w`（上面第 1 条）。

`restore`、`restore-efs` 对着模拟的手机测过（`yocto/fajita-flash-test.py`：模拟的 ABL 数重试次数、退到另一个槽，模拟的 OxygenOS 只在一个槽的五个分区是同一个版本、userdata 上有 ext4（或者是空的而 fstab 说 `formattable`）时起来；以前的 `restore` 在它上面像报告 011 那样反复重启），**未上真机**。2026-11-29 改过的 `restore` 还没在手机上跑过。

### 9.1 一台 6T 上的实际记录（2026-11-21）

一台国行 6T（A6010，OxygenOS 11.1.2.2，`ONEPLUS A6010_41_210805`）在另一台电脑上走了一遍准备和备份。序列号、IMEI 这类只属于这台手机的号码不写进文档，下面写作 `<序列号>`。和上面说的不一样的地方：

- **TWRP 用不了**：TWRP 3.7.0_9 能 `fastboot boot`，可在 OxygenOS 11 上起来后崩溃，第一次直接进了 EDL（USB 上是 `05c6:900e`，QUSB_BULK）；TWRP 3.6.2 和 LineageOS 22.2 的 `boot.img` 被 bootloader 拒绝（`Failed to load/authenticate boot image: Load Error`；那时 `dtbo_a`、`dtbo_b` 已经擦了，是不是这个原因没有查清）。所以这台手机上 §3.5 的 `backup TWRP.img` 和 §9 的 `restore-efs TWRP.img` 都**用不了**；别的 TWRP 版本没有试。2026-12-16 起 `backup` 不带 TWRP 也能做（§3.5，启动的是 Kario 自己的启动镜像，**未上真机**）；写回还要 TWRP 或下面的办法。
- **`fastboot fetch` 不支持**（`Unable to get max-fetch-size`）：不启动另一个内核，就读不出分区。
- **能用的是 Nura 的启动镜像**：`fastboot boot` Nura v26.06 给 6T 的 `boot.img`（主线内核 `7.1.0-rc1-sdm845`，头版本 0），只在内存里跑，进了 postmarketOS initramfs 的调试 shell：USB 网卡上手机是 `172.16.42.1`，电脑分到 `172.16.42.2/24`，telnet 23 端口，root，没有密码。在这个 shell 里用 `dd` 读分区、`nc` 传到电脑，做完了备份；同样的办法能写回去。userdata 上装着 Nura 时，同一个启动镜像起来的是 Nura 本身，用它的 SSH 也一样（**未试过**）。
- 这个 initramfs 里没有 `/dev/block/by-name/`，分区是内核编号的 `sdX`，这台手机上是：`persist`=`/dev/sda2`、`modemst1`=`/dev/sdf2`、`modemst2`=`/dev/sdf3`、`fsg`=`/dev/sdf4`、`fsc`=`/dev/sdf5`、`boot_a`=`/dev/sde11`、`boot_b`=`/dev/sde39`、`dtbo_a`=`/dev/sde18`、`dtbo_b`=`/dev/sde46`。编号可能随内核变：每次读写以前先核对 `grep PARTNAME /sys/class/block/<名字>/uevent`。每个 LUN（`sda`…`sdf`）的 GPT 是开头 6 个 4096 字节的扇区（`dd bs=4096 count=6`，和脚本拷的一样）。
- **这台手机那时**（2026-11-21）：`boot_a` 是 Nura 的启动镜像；`boot_b` 还是 OxygenOS 原厂的（备份成了 `boot_b.img`）；`dtbo_a`、`dtbo_b` 已经擦了（装 Nura 要擦），**原厂的 dtbo 没有备份**，回 OxygenOS 时从 OxygenOS 11.1.2.2 完整包的 `payload.bin` 里取。2026-11-24 起两个槽的 `boot` 都是 Kario 的（§16.9）；2026-11-29 回 OxygenOS 写过一次两个槽的 `boot`、`dtbo`，没起来，又刷回了 Kario（§9），所以现在 `boot_a`、`boot_b` 是 Kario 的，`dtbo` 又擦了。完整包 2026-11-29 有了（报告 011 的 `--stock` 目录）。
- **备份在哪**：那台电脑的 `~/kario-phone-backup/oneplus-fajita-<序列号>/`，在仓库外面；每个分区的 SHA-256 都和手机上的对过。手机的备份、它的固件和钥匙都**不放进仓库**（也不在仓库里另建 `device/` 一类的目录）；再拷一份到别的盘或网盘。

不带 TWRP 的 `backup`（§3.5）写出来的就是下面这样一份：只放原厂的 `boot`、`dtbo`（不是 dtbo 表的 `dtbo` 拷贝它不留，`boot_a` 是 Nura 的或 Kario 的就写 `stock-boot=no`），**未上真机**。手工做的备份要让脚本认（`test`、`flash`、`restore` 和 chroot 套件的 `push` 都先核对它，§3.5）：文件名照脚本的来，一定要有的是这台手机自己的七个分区 `persist.img`、`modemst1.img`、`modemst2.img`、`fsg.img`、`fsc.img`、`oem_dycnvbk.img`、`oem_stanvbk.img`（后两个 2026-12-05 起要，§3.5），每个是整个分区（`fajita-flash.sh backup-check` 和手机报的大小比）；`boot_a.img`、`boot_b.img`、`dtbo_a.img`、`dtbo_b.img` 只放还是原厂的（这台手机是 `boot_b.img`），缺的脚本只提醒一句（`the backup has no boot_a.img …`），照样刷；GPT 是 `gpt-sda.bin`…`gpt-sdf.bin`；`phone.txt` 里有 `serial=<序列号>` 一行（`fastboot getvar serialno` 报的那个）；这台手机的 `boot_a` 已经不是原厂的，所以写 `stock-boot=no`；最后在这个目录里 `sha256sum *.img *.bin > SHA256SUMS`。擦了以后才拷的 `dtbo_a.img`、`dtbo_b.img` 是擦过的内容，不要放进去；`restore` 不从备份写回任何东西，原厂的 `boot_b.img` 只让它认出 b 槽跑过 11.1.2.2（§9 第 3 步）。2026-11-24 那位测试者照这样做了备份，`flash` 前的核对和演练都过了（那时的脚本是他们自己改的，现在的脚本照这里说的做，`yocto/fajita-flash-test.py` ✓）。

在调试 shell 里备份一个分区（电脑先听，手机再发；两边的 `sha256sum` 要一样）：

```
nc -l -p 9999 > persist.img                       # 电脑上（OpenBSD 的 nc 写 nc -l 9999）
grep PARTNAME /sys/class/block/sda2/uevent        # 手机上：PARTNAME=persist
dd if=/dev/sda2 bs=4096 | nc 172.16.42.2 9999     # 手机上
sha256sum /dev/sda2                               # 手机上；电脑上 sha256sum persist.img
```

**回 OxygenOS（这台手机）**：照 §15.2 做：从 OxygenOS 11.1.2.2 完整包的 `payload.bin` 里取出 `boot.img`、`dtbo.img`、`vbmeta.img`、`system.img`、`vendor.img`，先演练，再 `yocto/fajita-flash.sh --stock <那个目录> restore`。备份里原厂的是 `boot_b.img`，脚本从 b 槽起。2026-11-29 照以前的 `restore`（只写 `boot`、`dtbo`，`fastboot -w`）做过一次，反复重启（§9「为什么」、§16.18）。脚本不认这份备份时，同样的事手工做，不要 `fastboot -w`；先 `python3 yocto/fajita-stock.py check <那个目录> b=<备份目录>/boot_b.img` 核对五个文件、看 userdata 要什么（最后一行 `userdata ext4` 或 `userdata erase`）。下面是 `userdata ext4`、从 b 槽起的样子（`<字节数>` 是 `partition-size:userdata` 换成十进制）；是 `userdata erase` 时，`head -c 1048576 /dev/zero > userdata.img` 代替 `fajita-stock.py userdata` 那行：

```
fastboot getvar all 2>&1 | grep -e current-slot -e slot- -e partition-size:userdata
python3 yocto/fajita-stock.py userdata <字节数> userdata.img
for s in a b; do for p in vbmeta boot dtbo vendor system; do fastboot -S 64M flash ${p}_$s $p.img; done; done
fastboot erase userdata
fastboot -S 64M flash userdata userdata.img
fastboot --set-active=a
fastboot --set-active=b
fastboot reboot
```

**写回 EFS（IMEI、指纹和传感器的校准），不用 TWRP**：只在这几个分区真丢了时做（没有 IMEI、指纹录不进，§9）。在 Nura 的调试 shell 里写，不在开着的 Kario 或 Nura 里写：那里 rmtfs 开着 `modemst1`、`modemst2`、`fsg`、`fsc`（和一加的两个 `oem_*`），正替基带读写它们；rmtfs 可写的镜像上（§3.5）基带写的会盖掉写回去的。

```
fastboot boot ~/kario-images/nura-boot.img   # Nura v26.06 给 6T 的启动镜像，只在内存里跑
telnet 172.16.42.1 23                        # USB 网卡起来、电脑有了 172.16.42.2/24 以后
```

每个备份写回同名的分区，**只写** `persist`、`modemst1`、`modemst2`、`fsg`、`fsc`、`oem_dycnvbk`、`oem_stanvbk` 这七个（以前的备份只有前五个时只写那五个）：先传到手机的 `/tmp`（电脑上 `nc -l -p 9999 < persist.img`，手机上 `nc 172.16.42.2 9999 > /tmp/persist.img`），`sha256sum /tmp/persist.img` 和备份的 `SHA256SUMS` 对上，核对目标分区的 `PARTNAME`，`dd if=/tmp/persist.img of=/dev/sda2 bs=4096`，再 `sha256sum /dev/sda2` 读回来核对，最后 `sync`。

**从 EDL 出来**：手机停在 `05c6:900e` 时，电脑这边的 Sahara、Firehose、USB 复位都没用；**拔掉 USB 线，按住电源键 40 秒**（不行再按住电源 + 音量上 20 秒），手机就复位了。备份做完以前不要拿 MSM 下载工具（§3.4）脱困：它重写 `persist`、`modemst*`、`fsg`，那时它们是唯一的一份。

这一节是那台电脑上的记录，命令照这个仓库的脚本核对过。写回 EFS 在这台手机上还**没做过**；回 OxygenOS 照以前的 `restore` 做过一次，没成（2026-11-29，§16.18），照现在的 `restore` 还**没做过**。

## 10. 组成与许可

| 部分 | 来源（固定的版本） | 许可 |
|------|------|------|
| 内核 `linux-sdm845` | gitlab.com/sdm845-mainline/linux 标签 `sdm845-7.1-rc1-r0`（85f1df2a）；Nura pmaports 02c676bc 的 `config-postmarketos-qcom-sdm845.aarch64` 做基础配置（构建时下载）；Kario 的 `phone-*.cfg`；Kario 的五个补丁（kario-bsp 的 `meta-kario-sdm845/recipes-kernel/linux/files/`）：0001 通话中语音跟着换口（q6voice，[47](47-6t-checklist-part1.md) §14.27），0002 ath10k 没有 160 MHz 的速率时不报 160 MHz，0003 sdm845 的设备树写下载模式的寄存器，0004 smp2p 只在重启时清入站的值，0005 qcom-pon 记下 PMIC 的开机、关机原因 | GPL-2.0-only |
| 固件 `firmware-oneplus-sdm845` | gitlab.com/sdm845-mainline/firmware-oneplus-sdm845（3e31a0c3，Nura 的 19 版装的那些文件），加 linux-firmware 的 Adreno 630、WCN3990、蓝牙文件 | `CLOSED`：构建时下载，不进 git。2026-12-19 起默认的镜像不装它，开机时读手机自己分区里 OxygenOS 的那份（§10.1，**未上真机**）；装了它的开发镜像（`yocto/kas/fajita-closedfw.yml`）只给机主自己测试，不能发布或转给别人，`make product` 拒收 |
| 声音配置 `alsa-ucm-conf-sdm845` | gitlab.com/sdm845-mainline/alsa-ucm-conf（1b8d290e）里一加 6/6T 的文件，放在 alsa-ucm-conf 旁边；6T 的 `Voice Call` 后面接上 Kario 的通话扬声器 `Speaker1`（`fajita-voicecall-speaker.conf`，[20](20-audio.md) §10） | BSD-3-Clause（Kario 补的设备 Apache-2.0） |
| 通话声音 `q6voiced` 0.3.1 | gitlab.nura.eco/nura/q6voiced（21061751） | MIT |
| IMS 数据（VoLTE）`81voltd` 1.2.0 | gitlab.nura.eco/modem/81voltd 标签 `v1.2.0`（7c0cd944），Kario 自己的 systemd 单元（§11.1）；只装进板子写了 `ims` 的 SKU | GPL-2.0-or-later |
| `qrtr` 1.2、`rmtfs` 1.3、`tqftpserv` 1.2 | meta-qcom wrynose（c791f2b7，另加它要求的 meta-lts-mixins wrynose/linux-firmware d0fd372d）；rmtfs 照它自己的单元只读跑（`-r`），有 kario-bsp 的 `phone-qcom-rmtfs-writable` 时可写（018 起的镜像，§3.5、[45](45-6t-checklist.md) §14.72） | BSD-3-Clause |
| ModemManager 1.24.2、libqmi 1.38（开了 QRTR） | meta-oe | GPL-2.0+ / LGPL-2.1+ |
| Mesa 26.0.5：EGL、GLES 2、GBM，gallium 的 freedreno 和 softpipe，给 phone-paint 的 GPU 路径（§8.1） | openembedded-core wrynose（[42](42-gpu-rendering.md) §5） | MIT |
| 网页视图：WPE WebKit 2.52.6、libwpe、WPEBackend-fdo，https 经 libsoup 3、glib-networking（GnuTLS），网页里的声音和视频经 GStreamer 的一部分；Kario 的 `phone-webview`（2026-11-28 起，[47](47-6t-checklist-part1.md) §14.29） | meta-webkit wrynose（0546cc09）、openembedded-core、meta-oe | WebKit 是 BSD-2-Clause 和 LGPL-2.0+，libwpe、WPEBackend-fdo 是 BSD-2-Clause，libsoup、glib-networking、GnuTLS、GStreamer 是 LGPL；phone-webview 是 Apache-2.0 |
| libcamera 0.8.0：simple 管线、软件 ISP（GPU 上去马赛克）、`cam`（只在 bring-up 镜像里），给 phone-camerad（[47](47-6t-checklist-part1.md) §14.35） | gitlab.freedesktop.org/camera/libcamera 标签 `v0.8.0`（df8e348d）；Nura pmaports d49e693d（`temp/libcamera`）的两个补丁和 IMX519、IMX376、IMX371 的调校文件（kario-bsp 的 append，用 git 取的，不是从网页上下的） | LGPL-2.1-or-later（库）、GPL-2.0-or-later（`cam`）；调校文件 CC0-1.0 |
| `phone-camerad`（相机的助手，链接 libcamera） | Kario（`camerad/`） | Apache-2.0 |
| `mkbootimg-native`（只在构建机上） | android.googlesource.com/platform/system/tools/mkbootimg（d2bb0af5） | Apache-2.0 |
| `phone-qcom`：`phone-abslot`、`phone-btaddr`、`uim-select`、`pdc-select`（按 SIM 卡激活基带里的运营商配置，§11.1）、phone-audiod 的 UCM 参数（`PHONE_AUDIO_*`：放音和通话的 verb、设备、PCM） | Kario（kario-bsp 的 `meta-kario-qcom/recipes-bsp/phone-qcom`） | Apache-2.0 |
| `phone-bringup` | Kario | Apache-2.0 |

没有用的：qbootctl（GPL-3.0，Kario 的镜像不收 GPLv3，由 `phone-abslot` 代替）、hexagonrpcd（GPL-3.0+，所以没有传感器）、msm-modem 的 UIM 选择（GPL-3.0+，由 `uim-select` 代替）、bootmac（GPL-3.0+，由 `phone-btaddr` 代替）、callaudiod（GPL-3.0+，由 phone-audiod 的 UCM 通话路由代替）。Kario 的这些代替品是照它们要做的事重新写的，没有用它们的代码。

`scripts/license-check.py` 只管平台的 Go 模块和渲染器的 crate，不看镜像里装了什么；镜像的许可边界是 kas 里的 `INCOMPATIBLE_LICENSE`（不收 GPLv3），`CLOSED` 的固件不受它限制，所以发布时要另外挡住：板子写了 `[partitions] firmware` 的用户镜像，镜像或 initramfs 里有 `CLOSED`、`Proprietary` 的包，`tools/productcheck.py` 就拒收（§10.1）。用户镜像（`make product`，[24](24-sku-framework.md) §8.5）旁边的 `tmp/deploy/release/oneplus-fajita/` 里放着许可的材料：`license.manifest`、`initramfs-license.manifest`、`licenses.tar.gz`、`kario-<VERSION>-oneplus-fajita-sources.tar`（上表内核那一行的标签上的源码、pmaports 的基础配置、Kario 和 kario-bsp 的配置片段、kario-bsp 的补丁和它们的顺序，还有镜像里其他每个 GPL、LGPL 配方，每个连同它的配方、引入的文件和类）和内核的 `.config`（`config-oneplus-fajita.txt`）；哪个这种配方的源码或配方不在包里、固件的配方（`CLOSED`）进了包、linux-firmware 哪个包的许可写着 GPL、包里或镜像里有私钥，`tools/sourcepkg.py` 都让构建失败。linux-firmware 不收：它的配方的许可里有 GPL，以前整个压缩包（620 MB）也进了包，可镜像和 initramfs 里它的 5 个包都不是 GPL 的。构建机上编过、查过（2026-12-16，`make -i product SKU=oneplus-fajita-t9`：59 个配方，504 MiB，以前 1.1 GiB；productcheck 只拒了 uicc 套接字那一行，[27](27-usb-typec.md) §4.2）；**未上真机**（手机上的东西没有变）。

### 10.1 固件：从手机自己的分区读（2026-12-19，**未上真机**）

`firmware-oneplus-sdm845` 没有给我们再分发的许可，可这些文件每台 6T 上本来就有，sdm845-mainline 的那份就是从 OxygenOS 里取的：基带、ADSP、CDSP、视频、Wi-Fi 的固件在 `modem` 分区（vfat）的 `image/`，蓝牙的在 `bluetooth` 分区（vfat）的 `image/`，GPU 的 zap 着色器和 IPA 的在 `vendor` 分区（ext4）的 `firmware/`，功放的在它的 `etc/firmware/`（报告 019）。所以默认的 6T 镜像不再装它，开机时自己去读，镜像就可以给别人：

1. **构建**：`phone-fajita.yml` 设 `PHONE_FIRMWARE_PARTS = "1"`，从 kario-bsp 机器文件的 `MACHINE_ESSENTIAL_EXTRA_RDEPENDS` 里拿掉 `firmware-oneplus-sdm845`（`PHONE_FAJITA_CLOSED`），它依赖的 linux-firmware 的三个包（`linux-firmware-qcom-adreno-a630`、`-ath10k-wcn3990`、`-qca-wcn399x`，可以再分发）明写进 `PHONE_IMAGE_PACKAGES`；initramfs 只带 linux-firmware 的 `qcom/a630_sqe.fw`、`qcom/a630_gmu.bin`。phone-sku 把板子的 `[partitions] firmware`（`tools/sku.py` 生成的 `firmware.conf`）装成 initramfs 里的 `/etc/phone/firmware.conf`。
2. **开机**：两种布局都在 `switch_root` 之前，`fw-parts`（phone-ota-init）照这个文件，把这次启动的槽（`androidboot.slot_suffix`，没有就问 `phone-abslot`，还不知道就用 a 槽，日志里说一声）的 `vendor_<槽>`、`modem_<槽>`、`bluetooth_<槽>` 只读挂到 `/run/phone-firmware/parts/`：vfat 用 `ro,shortname=lower`（OxygenOS 写的是大写的短文件名），ext4 用 `ro,noload`（日志也不重放），一个字节也不写。里面的文件逐个链到 `/run/phone-firmware/lib/` 下内核和 rmtfs、tqftpserv 要的名字：`qcom/sdm845/OnePlus/enchilada/`（`vendor` 的 `firmware/` 和 `modem` 的 `image/`；同名的先到先得，`vendor` 在前，和 Android 的 ueventd 先找 `/vendor/firmware` 一样）、`qca/OnePlus/enchilada/` 和 `qca/`（蓝牙）、顶层的 `tfa98xx.cnt`（功放：`vendor` 的 `etc/firmware/` 里只链这一个，`firmware/` 里也有时用 `firmware/` 的，第 4 条）。分段的镜像（`X.mdt` 加 `X.b00`、`X.b01`…）另链一个 `X.mbn`：设备树写的是 `.mbn`，内核的 mdt 加载器从它读头、从它旁边读各段。然后把这个目录写进 `/sys/module/firmware_class/parameters/path`（内核先找这里；tqftpserv 也读它，给基带找文件），`/run` 连同挂着的分区搬进根文件系统，systemd 接着用。以前的镜像这些固件只在根文件系统里（initramfs 里只有 GPU 的），所以要它们的都是 `switch_root` 以后才要；链接在 `switch_root` 之前就有了，谁也不会比以前晚找到。只有以前放在 initramfs 里的 zap shader 来得比 msm 第一次启动晚（[42](42-gpu-rendering.md) §5）。日志是 `phone-initramfs: firmware:` 开头的几行：挂了哪个分区、从哪里链了多少、设备树要的哪个文件哪里都没有。
3. **带固件的开发镜像**：`KASEXTRA=yocto/kas/fajita-closedfw.yml`（和别的 overlay 用 `:` 连起来）把包装回镜像、zap 着色器放回 initramfs，不装 `firmware.conf`；就算装了，initramfs 看到根文件系统里有 `/lib/firmware/qcom/sdm845/OnePlus/enchilada/` 也不读分区。这样的镜像不能当用户镜像：板子写了 `[partitions] firmware`，镜像或 initramfs 的 `license.manifest` 里有 `CLOSED`、`Proprietary` 的包，`tools/productcheck.py` 就失败。
4. **两份的差别**：sdm845-mainline 的是压成一个文件的 `.mbn`，分区里是 `.mdt` 加 `.bNN`，内核两种都认。分区里的是这台手机自己装的 OxygenOS（11.1.2.2，§3.1）那一版，和基带自己的数据（`modemst*`）、`modem` 分区里的运营商配置（`modem_pr/`）同一版；sdm845-mainline 的那份取自哪一版**未核实**。`.jsn`（PD mapper 的服务表）不用：6T 的内核用内核里的 PD mapper（kario-bsp 的 `phone-fajita.cfg`：`CONFIG_QCOM_PD_MAPPER=y`），镜像里没有用户态的 pd-mapper；分区里有就一起链上。蓝牙的 `crbtfw21.tlv` 和功放的 `tfa98xx.cnt`，sdm845-mainline 装的是 postmarketOS 那份（它的 `postmarketos/` 目录，装到 `updates/`），和 OxygenOS 的一不一样**未核实**。`tfa98xx.cnt` 不在 `vendor` 的 `firmware/`，在它的 `etc/firmware/`（报告 019，OxygenOS 11.1.2.2）：以前只从 `firmware/` 链，`/run/phone-firmware/lib/tfa98xx.cnt` 没有，开机时 `Direct firmware load for tfa98xx.cnt failed with error -2`，放声音时功放的驱动说 `Container file not loaded`、`ASoC error (-22)`，扬声器没声音；initramfs 的日志里只有 `0 from vendor_a's firmware/ into .`，设备树不要它，所以也没有 `the device tree names what is not there`。2026-12-23 起板子在 `firmware/` 那行后面再从 `etc/firmware/` 链它：两处都有时用 `firmware/` 的（前面那行先到）；`etc/firmware/` 里只链这一个文件，别的会链到固件路径的顶层，挡在镜像的 `/lib/firmware` 前面。只链它，是因为报告 019 那次开机的内核日志（开机到第 564 秒）里，除了链好以前要的那一次 zap 着色器（[42](42-gpu-rendering.md) §5），内核要了没找到的只有 `tfa98xx.cnt`；协处理器、GPU、蓝牙、Wi-Fi 要的都找到了。**未上真机**（[45](45-6t-checklist.md) §14.144）。
5. **状态**：宿主机的测试（`tools/fwparts_test.py`：两种文件系统、挂不上、没有分区、选槽、链的规则、`firmware.conf` 的检查；`tools/slots_test.py` 跑整个 slot-init 的 userdata 布局）✓。QEMU 上用假的分区（`make yocto-fwparts-test`，`yocto/qemu-fwparts.sh`）：4096 字节扇区的盘上两个槽的 `modem`、`bluetooth`（FAT16，大写的短文件名）和 `vendor`（ext4），每个文件写着自己是哪个分区的，从 b 槽启动；initramfs 要只读挂上 b 槽的三个、链好，起来的系统经 SSH 要在 `/run/phone-firmware/lib` 读到 b 槽的内容，关机以后六个分区一个字节都不能变。2026-12-19 在云构建机上 ✓：initramfs 只读挂上 b 槽的三个、链了 23 个，起来的系统里 29 个链接（多出的 6 个是 `.mbn`）读到的都是 b 槽的文件，六个分区一个字节没变；QEMU 的 CPU 是模拟的，挂三个分区、链完是开机第 9.5 秒到第 16.8 秒，每个 vfat 挂上要 3 秒左右，手机上的时间看 [45](45-6t-checklist.md) §14.135 第 1 步的日志。2026-12-23 起宿主机的测试和 QEMU 的假分区都照报告 019 把 `tfa98xx.cnt` 放在 `vendor` 的 `etc/firmware/`（旁边还有一个板子不要的文件，不许链上），`fwparts_test.py` 另测两处都有、没有 `etc/firmware/` 的 `vendor`；QEMU 上要的变成链 22 个、有 `1 from vendor_b's etc/firmware/ into .`。宿主机的测试 ✓（2026-12-23），改了以后 QEMU 上**还没跑**（`make yocto-fwparts-test`）。内核真的从这个目录加载固件，QEMU 上没有协处理器，验不了。报告 019 第一次在手机上做了 §14.135：扬声器 ✗，原因和改法见第 4 条。**未上真机**：信号、通话、GPU、扬声器、蓝牙都要在手机上过一遍（[45](45-6t-checklist.md) §14.135）；不行的话先用 `fajita-closedfw.yml` 的镜像。
6. **kario-bsp 那边**（Kario 不改它）：机器文件把固件包写在 `MACHINE_ESSENTIAL_EXTRA_RDEPENDS` 里，Kario 现在用 `:remove` 拿掉；改成一个变量（比如 `FAJITA_CLOSED_FIRMWARE ?= "firmware-oneplus-sdm845"`）就不用 `:remove`，它的 `RDEPENDS`（linux-firmware 的三个包）也可以挪进机器文件，Kario 就不用在 kas 里再写一遍。

## 11. 还没做的

- 通话的声音：听筒上了真机（报告 008、009：听筒有声音，009 上第一通也有），免提**没有声音**（报告 009）；有了 kario-bsp 内核的改法，免提上听得到对方，但又响又有回响，对方听不到 6T（报告 019b，[47](47-6t-checklist-part1.md) §14.27）。这一部分是 6T 自己的：扬声器的功放 TFA9894 用自己的 DSP，按它的容器（`tfa98xx.cnt`）里选的配置放音，开机是音乐配置 `MUSIC_48000`，容器里还有 `VOICE_48000`，每个配置都只有一档音量；现在 `Speaker1` 通话时选 `VOICE_48000`，之后选回 `MUSIC_48000`。免提的上行为什么断还没定，**未上真机**（[20](20-audio.md) §10「6T 的配置里缺的」，[45](45-6t-checklist.md) §14.166）。对方听不见（报告 018 §4.3，VoLTE、听筒）：麦克风那一路的采集流没人启动，WCD934x 不接 SLIMbus 口；audiod 现在在蜂窝通话里从麦克风的 PCM（`plughw:O6T,1`）录音、扔掉。报告 019 §4.2 对方还是听不见：alsaucm 给的是带 alsa-lib 前缀的 `_ucm0001.hw:O6T,1`，arecord 打不开（`No such device`），手动录 `plughw:O6T,1` 时对方听得到；audiod 现在去掉这个前缀，**未上真机**（[20](20-audio.md) §10「上行」，[45](45-6t-checklist.md) §14.110、§14.143）。phone-audiod 按声卡的 UCM 配置切换（[20](20-audio.md) §10）：开机后第一次启动跑配置的引导序列、设 `HiFi` + `Speaker`；telephonyd 有通话时（拨号中、对方振铃、接通、保持）换到 `Voice Call` + `Earpiece` + `Mic`，混音放到听筒的 `hw:0,0`；通话界面开免提时换成 `Speaker1`（配置里没有，Kario 补的，放到 `hw:0,2`；009 上免提没声，原因在内核，改法是 kario-bsp 的 q6voice 补丁，见 [47](47-6t-checklist-part1.md) §14.27）；静音时 `Mic` 留着，`DEC7 Volume` 调到最低（019b 上去掉 `Mic` 以后对方听不到了，取消静音也回不来，见 20 §10 的「静音」）；最后一路通话结束回到 `HiFi`，下一通从听筒开始；audiod 通话中重启会接着原来的设置。还缺：耳机（6T 没有 3.5 mm 插孔，主线 USB 只做设备，USB-C 耳机接不上；audiod 也不知道插孔状态）、蓝牙通话、调过的免提回声消除（主线 q6voice 让 DSP 用单麦克风的回声消除，没有 Android 的 ACDB 校准）、免提的通话音量（功放的配置各只有一档音量）。听筒、免提、静音和引导序列的音量都要在手机上听，见 20 §10 末尾的清单。
- VoLTE：镜像里有 81voltd 和按 SIM 卡激活基带配置的 `phone-qcom-pdc`。手机上（报告 008、009）：81voltd 为 IMS 开了承载（`apn: ims`），中国移动的卡上 IMS 注册上了（`ims-status` 答 `registered`）；`phone-qcom-pdc` 每次都说没事做（读不到归属网络，§11.1）；通话走没走 VoLTE **未验证**，状态栏的 VoLTE 标志**未上真机**（[47](47-6t-checklist-part1.md) §14.21）；VoLTE 开关、Wi-Fi 通话**未实现**，见 §11.1。
- NFC：只能读卡（内核的 NFC 子系统）：用着时读标签里的链接和文字，写好了，**未上真机**（[47](47-6t-checklist-part1.md) §14.34）；卡模拟做不了。
- 相机：后置主摄和前置经 phone-camerad、libcamera 的软件 ISP 取景、拍照、扫码，写好了，**未上真机**（[47](47-6t-checklist-part1.md) §14.35）；要的内核选项、libcamera 的 append 和机器装的包在 kario 钉的 kario-bsp 里。还缺：闪光灯、后置的第二个摄像头（IMX376K，列得出来，不用它）、录像、手动对焦和曝光、前置的全分辨率（四合一以后是一半）。
- 传感器（hexagonrpcd 是 GPL-3.0）、屏下指纹、USB 主机（内核和设备树缺的见 §2 的键盘一条）、Dash 快充。
- 马达：Kario 的内核有 PMI8998 的马达（输入设备 `spmi_haptics`，报告 008），Shell 自己找到它（报告 009 的日志 `vibration motor rumble:/dev/input/event5`）；手上感不感得到振动**未验证**。
- 提醒滑块：当声音开关读，定响铃、振动、静音三种模式；上了真机（报告 008：开机 `sound switch: ring`，每拨一档记一行，通话中也管用；009：静音档闹钟照响，[47](47-6t-checklist-part1.md) §14.18）。
- A/B 系统槽、dm-verity 和 OTA（[25](25-system-update.md)）在默认的 userdata 布局里没有：userdata 只有一个根文件系统。A/B 布局（[43](43-phone-partitions.md)：根文件系统在 `system_a`、`system_b`，RAUC 经 `rauc-abl` 更新）写好了，镜像 2026-11-24 第一次构建；2026-11-27 照 `phone-fajita-ab.yml` 又构建了三次（每次都核对过模块签名，包列表都一样，1268 个包），008 的试用镜像也有 A/B 的一份，连同签了名的更新包；009、011 的内测镜像也各有一份（2026-11-28、11-29）。都没开过机：报告 008 没刷 A/B 那份，报告 009 没有 OxygenOS 的完整包、跳过了，报告 011 先走 §15.2 回 OxygenOS，没成（§9），A/B 那份就停了。**未上真机**（§15）。
- phone-paint 默认用 CPU 画（dumb buffer）；经 freedreno 在 Adreno 630 上合成（`PHONE_PAINT_GPU=1`）和栅格化（`=raster`）已配进镜像，6T 的镜像 2026-11-25 起带着 freedreno 构建（[42](42-gpu-rendering.md) §5）。报告 008 的 GPU 测试镜像（`008/009-gpu`，2026-11-27）EGL 没起来，退回 CPU 画（沙箱挡住了 Mesa 找设备）；沙箱改了、GPU 固件也放进 initramfs 以后，报告 009（2026-11-28）的测试镜像和 GPU 测试镜像上 GPU 都起来了（`composing with FD630`），`$W perf` 的门槛还是都不过（§8.1，[42](42-gpu-rendering.md) §4、§10），板子的默认还是 `paint_gpu = "off"`。Nura 的内核加载 GPU 固件 `a630_sqe.fw` 失败（ELOOP，符号链接成环，[41](41-design-gaps.md)）：在那个底座上 GPU 起不来。

### 11.1 VoLTE（81voltd、运营商配置和 telephonyd 这边都做了；IMS 注册上了，通话走没走 VoLTE **未验证**）

中国的运营商大多要 VoLTE 才能打电话（§2），这是 6T 当电话用的最大缺口。下面是 2026-11-18 读源码和公开讨论的结果；手机上看到的（报告 008、009，中国移动的卡）写在各条里，其余**未上真机**。骁龙 845 上 IMS 的协议栈（SIP、RTP、语音编码）跑在基带固件里，Linux 这边要做的是给基带选对运营商配置、替它连上 IMS 的数据网：

| 部分 | 做什么 | 现状 |
|------|--------|------|
| 运营商配置（MBN） | 基带按运营商打开 IMS、VoLTE 和它们的参数。文件在 `modem` 分区（vfat）的 `image/modem_pr/mcfg/configs/mcfg_sw/…`，Android 上由厂商的服务按 SIM 卡选，经 QMI PDC 装进基带 | Kario 的固件包和 Nura 的一样，不装 `modem_pr`；基带自己会不会经 tqftpserv 去读、读哪一个，**未知**。基带里已经有的配置（Android 装进去的，留在基带的持久存储里）由 `phone-qcom-pdc` 按 SIM 卡的运营商激活，把文件装进基带只手工做（下文）。手机上 `phone-qcom-pdc` 每次都读不到归属网络，什么也没做（下文），基带里有哪些配置还没列过 |
| IMS 数据（QMI 服务 770） | 基带请应用处理器为 IMS 开一个数据连接（APN 一般是 `ims`） | Nura 用 81voltd：收到请求就经 ModemManager 的 `CreateBearer`（APN、IP 版本、3GPP 配置号）开承载。Kario 的镜像也装了它（板子写了 `ims` 的 SKU，下文）；报告 008、009 上它起来了，日志有 `Start connection … apn: ims` |
| ModemManager | 在已有的上网承载之外再开一个（多路复用的 rmnet），带配置号 | 镜像里是 1.24.2，有 `profile-id` 和多路复用；009 上 IMS 注册着、移动数据也连着，`mmcli -b` 没列过，QRTR 上开第二个承载**未验证** |
| telephonyd | 不把 IMS 承载当成移动数据，也不断开它 | 2026-11-25 做了，对着模拟的 ModemManager 测过，见下；009 上 IMS 注册着时移动数据照常能用，承载的细节**未验证** |
| 通话的声音 | VoLTE 通话也走 DSP 的语音通路，q6voiced 和 audiod 的 UCM 设置照用 | IMS 通话在 ModemManager 里是不是普通的 Call 对象，**未知** |

**81voltd**：gitlab.nura.eco/modem/81voltd 的 1.2.0，Alpine community 里有这个包，Nura 的 `soc-qcom-modem` 依赖它。许可是 **GPL-2.0-or-later**（LICENSE 是 GPLv2 原文，每个源文件都标 `GPL-2.0-or-later`），不是 GPL-3.0，可以进镜像。大约两千行 C，依赖 libqmi（`qmi-glib`）、ModemManager 的 `mm-glib` 和 libqrtr，meson 构建；三样在 Yocto 里都有（meta-oe、meta-qcom）。它自己写明的问题：停掉它不会断开它开的承载；ModemManager 的错误不告诉基带。加进它的 pmaports 合并请求说它是临时办法，长远要并进 ModemManager。读它的源码（`qvd-modem.c`、`qvd-server.c`）：它按端口 `qrtr0` 认 ModemManager 的 QRTR 基带，基带还没出来时请求先排着；`CreateBearer` 只给 APN、IP 版本和配置号（基带给了才给），不给 `apn-type`；承载被别人断开（飞行模式、射频重启）时它告诉基带连接断了，基带会再要。

**和 telephonyd 冲突的地方**（2026-11-25 改了，见 [04](04-ui-language-telephonyd.md)「别的程序开的承载」，对着模拟的 ModemManager 测过，**未上真机**）：

- 以前 telephonyd 把任何一个连上的承载都当成「移动数据已连接」：IMS 承载一连上，它就不再为上网开承载。现在按承载的 `BearerType`、`apn-type` 和 APN 认：81voltd 1.2.0 的 `CreateBearer` 只给 APN、IP 版本和配置号，不给 `apn-type`（读过它的源码），telephonyd 按这张卡的 IMS 接入点和通用的 `ims`、`sos` 认出它，不当数据。
- 以前关数据开关时调 `Simple.Disconnect("/")`，断开**所有**承载，IMS 的一起断。现在只断自己的数据承载（给它的路径）；飞行模式照旧由 `Modem.Enable(false)` 断掉所有承载（射频本来就要关）。
- `status` 的 `data_ifaces` 不再带 IMS 承载的接口，Shell 的防火墙关移动数据时不挡它。
- 还要注意：telephonyd 头一次给基带设 LTE 附着接入点时（[04](04-ui-language-telephonyd.md)「LTE 初始附着的接入点」），ModemManager 把射频关了再开，IMS 承载跟着断一次，81voltd 要能再开起来。

**镜像里的 81voltd**（2026-11-25；报告 008、009 上 `active`，为 IMS 开了承载）：配方 kario-bsp 的 `meta-kario-qcom/recipes-bsp/81voltd/81voltd_1.2.0.bb` 取 gitlab.nura.eco/modem/81voltd 的标签 `v1.2.0`，提交固定为 7c0cd944（`SRCREV`）；许可的校验和核对 `LICENSE` 和 `main.c` 的 SPDX 行；meson 构建，`qmi_imsd.c` 用仓库里生成好的（不要 qmic）。它要的 glib、ModemManager 1.24.2 的 `libmm-glib`、libqmi 1.38（开了 QRTR）、meta-qcom 的 libqrtr 本来就在 6T 的镜像里。上游的单元写的是 `After=ModemManager.target`（没有这个目标，等于不排序），还装一个 OpenRC 脚本，两样都不要，换成 Kario 的 `81voltd.service`：排在 ModemManager、`phone-qcom-uim`、`phone-qcom-pdc` 之后，失败 5 秒后重启，设 `G_MESSAGES_DEBUG=all`（它记基带要了什么、开了哪个承载用的是 GLib 的 info，不设就不写）。只装进板子写了 `ims = "81voltd"` 的 SKU（[24](24-sku-framework.md) §2：`tools/sku.py` 把它写成 kas 覆盖里的 `PHONE_IMS`，机器 `oneplus-fajita` 按它装 `81voltd` 和 `phone-qcom-pdc`），现在只有 `oneplus-fajita-t9`；一加 6 的板子还没有 Yocto 机器，不写。81voltd 停掉或重启不断开它开的承载，基带再要时它另开一个，被基带拒掉（`call-already-present`），IMS 就注册不回来；网络那边还当这部手机在 IMS 上，短信照旧往 IMS 上发（报告 019 §4.4、§4.5）。2026-12-23 起 telephonyd 的配方给 81voltd 的单元装一个 drop-in `phone-ims-bearers.conf`：81voltd 停掉、崩溃、重启之前，`/usr/libexec/phone-telephonyd/ims-bearers-release` 经 ModemManager 删掉它留下的承载（有配置号的、类型 `ims`、`emergency` 的、APN 是 `ims`、`sos` 的；telephonyd 自己的数据、彩信承载不动），每个一行 `ims-bearers-release: deleted …`（[45](45-6t-checklist.md) §14.145，**未上真机**）。以前要清掉旧的就开关一次飞行模式（`Modem.Enable(false)` 断掉所有承载）。81voltd 在 ModemManager 退出时崩溃（报告 019：`qvd-connection.c:201` 的断言，基带对象没了以后承载的信号还连着）是 81voltd 自己的错；2026-12-23 起 kario-bsp 的配方打两个补丁：承载的信号随承载一起断开，承载或基带没了连接就结束、等基带回来，ModemManager 拒了 Connect 就记下原因、5 秒起每次两倍（最长 120 秒）再连（[45](45-6t-checklist.md) §14.145，**未上真机**）。承载删掉了也不够（报告 019b §4.2，中国移动的卡，2026-12-27 读的日志）：81voltd 停掉时 IMS 没有注销，网络那边这部手机的 IMS 注册还在，来的短信照旧往 IMS 送，送不到就扣着（像是记下了手机不可达，等手机再出现），5 分钟多一条也没下来，基带那 5 分钟里没有一条 NAS 或 WMS 的消息；开关一次飞行模式，基带分离再附着，扣着的两条马上经 SGs 到了（`stored in me`，不带 `over IMS`），之后 IMS 关着时来的也照常到。这是网络的做法（基带联合附着着，`ue-mode-operation csps-1`、LTE 的域 `cs-ps`，收短信那一路是好的），不是基带的毛病，**未核实**网络具体是怎么记的（IMS 注册过期以前还当手机在 IMS 上，或者 HSS 里的「手机不可达」标志，附着时才通知短信中心）。所以 telephonyd 在 IMS 掉了 60 秒以后让基带重新注册一次网络（[04](04-ui-language-telephonyd.md) ModemManager 一节「射频与移动数据」，[45](45-6t-checklist.md) §14.165，**未上真机**）；根上的办法是 IMS 停之前先注销（81voltd 或基带发 SIP 的注销），在 kario-bsp，没做。

**运营商配置：`phone-qcom-pdc`**（2026-11-25，对着模拟的 qmicli 测过；手机上每次都在第 1 步停下，什么也没做：报告 008 的内测镜像和 009 的开机日志都是 `the modem reports no home network of a SIM on qrtr://0: nothing to do`，§16.13）：Android 上厂商的服务按 SIM 卡激活基带里这家运营商的软件配置（MCFG），IMS、VoLTE 的参数在里面。Kario 的 `pdc-select`（`phone-qcom` 配方，开机时的一次性单元 `phone-qcom-pdc.service`，排在 `phone-qcom-uim` 之后、ModemManager 之前，因为激活会让基带重启；`phone-qcom-uim` 失败（没插 SIM 卡）时不跑）：

1. `qmicli --nas-get-home-network` 读 SIM 卡的归属网络（MCC、MNC；SIM 卡还没准备好时 2 秒一次，最多 10 次，读不到就什么也不做；开机的 `phone-qcom-pdc` 只问一次（`--tries 1`，kario-bsp 的补丁，§16.13）：四次开机里基带那时一次也没答过），在 `/usr/share/phone-qcom/pdc-carriers` 里找这家运营商：中国移动（460 00、02、04、07、08、13）、联通（01、06、09）、电信（03、05、11）、广电（15），每家写着配置名字里用来叫它的词（`cmcc`；`cu`、`unicom`；`ct`、`telecom`；`cbn`）。表里没有的运营商什么也不做。
2. 这家运营商处理过（有 `/var/lib/phone-qcom/pdc-<MCC>-<MNC>`）就什么也不做：一家只选一次，之后手工换的配置一直留着。这一条只在基带存得住时成立（读代码，[45](45-6t-checklist.md) §14.72）：激活写进基带的 EFS，rmtfs 只读的镜像（017b 和以前）上重启就没了，这个记录却在 userdata 上留着，以后的开机基带回到 Android 留下的配置，`pdc-select` 也不再激活；rmtfs 可写以后（§3.5，018 起的镜像）激活的配置留在 EFS 里，和记录一致。
3. `qmicli --pdc-list-configs=software` 列出基带里的配置（每个的名字和状态写进日志），挑名字里有这家的词、又不是实验室或测试版（名字里有 `lab`、`test`、`cta`、`ptcrb`）的：带 VoLTE 的（`volte`、`hvolte`）先，再是商用的（`commercial`）、给不锁网手机的（`openmkt`），都一样时取版本新的。一个也没有就什么也不做，也不记下。
4. 挑中的已经是 Active 或 Pending：记下 `kept`，不动。不是：先记下 `activated`（激活没成也不会每次开机再试、每次让基带重启），`qmicli --pdc-activate-config=software,<ID>`（60 秒没回答也往下走：基带可能已经在重启），等它在列表里变成 Active（Pending 不算：那时跑的还是旧的基带；最多等一分钟，一直是 Pending 就写明「基带下次启动时生效」），再跑一次 `uim-select`（基带重启以后 SIM 卡的会话要重开）。

它从不 `--pdc-load-config`（把文件写进基带的闪存）、`--pdc-deactivate-config`、`--pdc-delete-config`，不碰 platform 配置。`pdc-select --dry-run` 只说它会做什么；关掉它：`systemctl disable --now phone-qcom-pdc`；重新选一次：删掉 `/var/lib/phone-qcom/pdc-*`。最慢的一次（第一次插这家的卡、要激活）在 ModemManager 前面多等两三分钟，平常是读一次 SIM 卡的几秒。名字里用的词照的是 Quectel 模块上看到的中国三家的配置（`Volte_OpenMkt-Commercial-CMCC`、`OpenMkt-Commercial-CU`、`OpenMkt-Commercial-CT`）和高通 MCFG 的目录（`China/CT/Commercial/hVoLTE_OpenMkt`）；6T 的基带里有哪些、叫什么（一台 LineageOS 的 6T 上列出 25 个，有 `TGL_Comb_Attach-Lab-CMCC`，至少有中国移动的实验室版）要在手机上看（[47](47-6t-checklist-part1.md) §14.6）。测试：kario-bsp 的 `tests/pdc-select-test.py`（`make test`、CI；假的 qmicli 照 libqmi 1.38 的输出答）。

**把配置文件装进基带只手工做**：基带里没有这家的配置时，要从 `modem` 分区的 `image/modem_pr/mcfg/configs/mcfg_sw/generic/china/…` 拷出 `mcfg_sw.mbn`、`qmicli --pdc-load-config` 装进去。这会写基带的持久存储（EFS），装错过的基带行为异常，只能由测试的人在做了 §3.5 的备份以后照 [47](47-6t-checklist-part1.md) §14.6 做，Kario 不自动装。rmtfs 只读的镜像上装进去的重启就没了；可写以后（§3.5）一直留着，要退回就照 §9.1 写回备份。

**通话、短信、紧急呼叫经 IMS**（读 ModemManager 1.24.2 和 libqmi 1.38 的源码，**未上真机**）：

- 通话：ModemManager 经 QMI Voice 的 `Dial Call` 拨号，只给号码、不给呼叫类型（基带没注册时的紧急呼叫例外：Yocto 层的补丁 0042 给它带上「紧急」，[04](04-ui-language-telephonyd.md)「QMI 基带上的紧急呼叫类型」），走 CS 还是 IMS 由基带按它的配置定；`All Call Status` 报所有的通话，不分域。VoLTE 通话在 ModemManager 里就是普通的 Call 对象，telephonyd、q6voiced（按 Call 的状态打开语音通路）和 phone-audiod 的 UCM 通话设置都不用改，声音照样走 DSP 的语音通路（IMS 的媒体在基带和 DSP 里）；按键音（`Call.SendDtmf`）也由基带发。Nura 上 6T 用 81voltd 打通 VoLTE 的记录走的也是这条路。
- IMS 注册状态：ModemManager 1.24 没有这个接口。telephonyd 经 phone-qcom-ims 的 `ims-status`（QMI 的 IMSA 服务）问基带，状态写进日志；4G、5G 上没响铃就结束的拨出，IMS 没注册时屏上说「通话失败：VoLTE 未注册」（[47](47-6t-checklist-part1.md) §14.21，对着模拟的 ModemManager 和 qmicli 测过；这句提示**未上真机**）。报告 009 上 `ims-status` 答 `registered`（退出码 0），telephonyd 记着 `IMS (VoLTE) registration: registered`。最后问到的状态在 `status` 的 `ims` 里：在 4G、5G 上注册着、IMS 也注册了时，状态栏在网络类型左边写「VoLTE」，「设置 › 移动网络」最后一行写出注册状态（[47](47-6t-checklist-part1.md) §14.21，**未上真机**）；高清语音（HD）的标志**未实现**。测试时也可以直接问基带，要先绑定（[47](47-6t-checklist-part1.md) §14.21 第 2 步）；不绑定时 IMSA 只回 `InvalidOperation`（008）。
- 短信：ModemManager 经 QMI WMS 收发，发的时候不指定走不走 IMS（`Raw Send` 不带「SMS on IMS」），走哪个域由基带定；没有 CS 域时（只有 4G 的电信卡）短信是不是经 IMS 走，由基带和网络定，**未上真机**。收（2026-12-03 读 ModemManager 1.24.2、libqmi 1.38 和高通 RIL 的 `qcril_qmi_sms.c`）：基带存下的短信用 WMS 的 `Event Report` 报 `MT Message`（存在哪、第几条），ModemManager 用 `Raw Read` 读出来；不存的报 `Transfer Route MT Message`，内容就在里面，要 ModemManager 回确认（`Send Ack`）。ModemManager 只给 class 0、1 设路由（`Set Routes`：存进它的默认存储再通知；默认存储先看基带原来的路由，没有就是基带自己的 `me`），class 2、3 和不带 class 的（大多数短信）照基带原来的路由；安卓的 RIL 给除 class 2 以外的都设成不存、交给它，class 2 存 SIM 卡，6T 的基带是不是还记着**未上真机**。VoLTE 注册着时经 IMS 来的短信，事件里有「SMS on IMS」，确认也要带上（高通 RIL 就这样），不然网络收不到确认，按 RIL 里的说明，上一条没确认时网络不发下一条；ModemManager 1.24.2 不带，确认的结果也不看。Kario 的补丁 0013（`yocto/meta-phone/recipes-connectivity/modemmanager/`）带上它，基带拒了确认时 ModemManager 的日志里有一行 `couldn't acknowledge MT message`（**未上真机**）。报告 018 两轮（IMS 开、关）都没收到，诊断报告里 ModemManager 一行日志也没有：它经 syslog（`/dev/log`）写日志，镜像里 busybox 的 syslogd（poky 的镜像推荐的 `busybox-syslog`）起来时从 journald 手里拿走了 `/dev/log`，它的日志全进了 `/var/log/messages`（dropbear、bluetoothd、dbus-daemon 的也是）。现在 ModemManager 以 `--log-journal` 启动（drop-in `phone-journal.conf`）。补丁 0025 把收短信每一步的结果从 DEBUG 提到默认级别：注册 WMS 的事件成没成（ModemManager 1.24.2 注册失败只在 DEBUG 里说一句，照样当作注册上了，之后一条短信也报不上来）、每个事件（存在哪、第几条，或者不存、经不经 IMS、要不要确认）、确认、读不出和解不开的。补丁 0026 让 class 3 和不带 class 的短信也存进默认存储再通知：报告 018 里 6T 的基带把它们设成 `transfer-only`（不存、交给 ModemManager、等它确认，确认没到网络，网络就扣着后面的）；存下的由基带自己确认，ModemManager 没读到的下次启用基带时再列出来。SIM 卡的 EF_SMSS 里「存储满」的标志立着时，网络扣着短信，等手机说有地方了（RP-SMMA，WMS 的 `Set Memory Status`，libqmi 1.38 没有）才发；`phone-sms-diag` 读出这个标志，发 SMMA **未做**。这几项都**未上真机**（§16.23）。收不到短信时照 [45](45-6t-checklist.md) §14.66 查（报告 017 §9.2、018 §4.4，§16.22、§16.23）。
- 小区广播（紧急警报）：ModemManager 1.24.2 的 CellBroadcast 接口只有用 AT 命令的基带才有，QMI 的（6T 的、QCM6490 的 SG560D-CE 的）上游主线 1.25 开发版里才加；Yocto 层把它回移到 1.24.2（2026-12-23，`yocto/meta-phone/recipes-connectivity/modemmanager/` 的补丁 0032–0037）：基带有 WMS 时 ModemManager 导出这个接口，telephonyd 的 `SetChannels` 经 WMS 的 `Set Broadcast Config` 设频道，启用基带时 `Set Broadcast Activation` 打开广播、`Get Broadcast Config` 读回频道；广播页和不存的短信一样在 WMS 的 `Event Report` 里报成 `Transfer Route MT Message`（格式是广播），要确认的回 `Send Ack`。0038 是上游的 CVE-2026-95622：编码是 8 位或保留值的广播页让 ModemManager 断言退出（AT 的基带也是）。Kario 的 0039 让短信和广播各归各的接口：上游的写法里两个接口都处理每个事件，每条不存的短信由广播那边再确认一次、不带「SMS on IMS」，停用再启用基带后这一次排在前面，0013 修好的事又回来了；收到的广播页在默认级别记一行 `new cell broadcast page`，解不开的记一条警告。0040：基带回答的频道里没有列表、或者有倒着的区间时，读频道一直不结束，基带就一直启用不完。telephonyd 不用改：接口出现的时候、频道的格式、收齐了才报的 `Cbm` 都和 AT 的一样。WMS 事件里的 ETWS 字段（ETWS 的主通知）ModemManager 不读。Kario 的 0041：telephonyd 只在接口出现时设一次频道，基带已经启用着时（telephonyd 重启后设的、以后改的）设完频道再发一次 `Set Broadcast Activation`，和安卓每次改了设置都重新打开广播一样（不重新打开新频道生不生效没查到）；基带拒绝时 `SetChannels` 带着基带的错误失败；基带还没启用时只设频道，启用时再打开。`yocto/mm-cbm-test.py` 对着模拟的 libqmi 测过，ModemManager 自己的 `test-cbm-part`（有 0038 的两个用例，没有 0038 的解析就断言退出）在 Yocto 的构建里用 QEMU 跑过，**未上真机**（[32](32-messaging.md) §7）。
- 紧急呼叫：基带要紧急的数据连接（APN 一般是 `sos`）时也经 IMS 数据服务要，81voltd 照样开；中国三家在 4G 上的紧急呼叫怎么走**未上真机**，也不拨真的紧急号码去试（[47](47-6t-checklist-part1.md) §14.1）。基带没注册时 ModemManager 给紧急呼叫带上呼叫类型「紧急」（0x09，补丁 0042，2026-12-23）；基带拿它走 CS 还是 IMS（高通的表里经 IMS 的紧急呼叫另有一个类型 0x0B，libqmi 没有，补丁不用）只有实验室的网络模拟器看得到，**未上真机**。
- 设置里的 VoLTE 开关（安卓的「增强型 4G LTE 模式」）、Wi-Fi 通话、视频通话、通话中切到 2G、3G（SRVCC）：**未实现**。联通、电信关了 2G、3G，关掉 VoLTE 就打不了电话，所以先不给开关。

**手机到了怎么试**（按顺序，每一步都能退回）：

1. 先做 §3.5 的备份：装错 PDC 配置会让基带行为异常（Nura 的开发者自己碰到过），`modemst1/2`、`fsg` 的备份是退路。
2. 在 OxygenOS 里看这张 SIM 卡在 Android 上能不能 VoLTE；把 `modem` 分区里的 `image/modem_pr` 拷出来，看有没有中国运营商的目录（`…/generic/china/…`）。
3. 在 Nura 上（§13.4 的测试一）装上 81voltd：`qmicli -d qrtr://0 --pdc-list-configs=software` 看基带里有哪些配置、哪个在用，需要时 `--pdc-load-config` 装对应的 `mcfg_sw.mbn`、`--pdc-activate-config` 激活，然后打 VoLTE 电话。社区的记录：Nura 上 6T 和 Pixel 3a 用 81voltd 能打 VoLTE，有的运营商（澳洲 Telstra）不行；有人在 LineageOS 的 6T 上用 qmicli 换配置，德国的卡用「Volte_OEM_Lab」能通。
4. Kario 这边已经做了（81voltd 的配方、`phone-qcom-pdc` 按 SIM 卡的 MCC、MNC 激活基带里的配置、telephonyd 认出 IMS 承载）：整机上照 [47](47-6t-checklist-part1.md) §14.6 末尾的「VoLTE」一步一步试，要核对 81voltd 开的承载在 `mmcli -b` 里的属性和 telephonyd 认的一样。

**工作量**：81voltd 的配方、telephonyd 区分承载、按 SIM 卡激活基带里已有的配置都做了；把配置文件装进基带（`--pdc-load-config`）有意不自动做；最难估的是运营商兼容性，只能拿真卡一家一家试。

**风险和未知**（没有手机都答不了）：

- OxygenOS 11.1.2.2 的 `modem_pr` 里有没有中国移动、联通、电信的 VoLTE 配置，Android 装进基带的有哪几个、叫什么（`pdc-carriers` 里的词对不对得上），基带会不会按 SIM 卡自己选。
- 装 PDC 配置会不会弄乱 EFS（配置存在基带的持久存储里）；激活一个已有的配置以后基带是不是自己重启、要多久，重启以后 rmtfs、tqftpserv 和 ModemManager 跟不跟得上。
- `--nas-get-home-network` 在 ModemManager 启用基带以前（基带还在低功耗）读不读得到 SIM 卡的归属网络：读不到（报告 008 的内测镜像、009，§16.13），所以 `phone-qcom-pdc` 现在什么也不做；改法（从 SIM 卡读，或者基带启用以后再问）在 kario-bsp 里，**未做**。
- ModemManager 1.24 在 QRTR 上开第二个承载行不行，81voltd 给的配置号对不对。
- IMS 通话在 ModemManager 里是普通的 Call 对象（读源码是这样，见上），在手机上要核对；通话中切到 2G、3G（SRVCC）时怎么样。
- 紧急呼叫和经 IMS 收发的短信怎么走。

### 11.2 只读的 RTC：内核那边的办法（调研，不改内核）

6T 的 RTC 是 PM8998 里的（`pm8998.dtsi` 的 `rtc@6000`，`qcom,pm8941-rtc`，驱动 `rtc-pm8xxx`）。2026-11-23 读了 `linux-sdm845` 那个标签（`sdm845-7.1-rc1-r0`）的源码和 Nura 的配置（就是配方下载、校验的那一份）：

- 驱动设时间有三条路：设备树写了 `allow-set-time`，直接改 RTC 的计数器；有名为 `offset` 的 nvmem 单元（`nvmem-cells`、`nvmem-cell-names = "offset"`，一般是 PMIC 的 SDAM 里的 4 个字节），计数器不动，偏移写进那个单元，读时间时加上（30 秒以内的漂移攒到关机才写，省闪存）；有 `qcom,uefi-rtc-info`，偏移存在 UEFI 变量里（骁龙的 Windows 笔记本，和 Windows 共用一份）。三样都没有时 `set_time` 返回 `-ENODEV`。6T 的设备树（`pm8998.dtsi`、`sdm845-oneplus-common.dtsi`）三样都没有，`rtc@6000` 连标签都没有。
- Nura 的配置：`CONFIG_RTC_DRV_PM8XXX=m`（模块）、`CONFIG_RTC_HCTOSYS=y`、`CONFIG_RTC_SYSTOHC=y`（都是 `rtc0`）、`CONFIG_NVMEM_SPMI_SDAM=m`。RTC 注册时（模块由 udev 加载以后）内核按它的数设一次时钟，所以 `phone-clock` 等它（[28](28-battery.md) §6）；NTP 同步时每 11 分钟写一次 RTC，在只读的 RTC 上失败，不碍事。

**`allow-set-time`**：给设备树打一个补丁（节点没有标签，要按路径写），RTC 就能设，内核的 `hctosys`、hwclock、timedated 也就都对了。不用：
- 高通手机上基带和 TrustZone 的时间服务把 PMIC 的 RTC 当作单调的时基，Android 不写它，偏移由高通的 time-services 守护进程存在 `/data` 里（Android 内核的 qpnp-rtc 驱动只在设备树写了 `qcom,qpnp-rtc-write = <1>` 时才写 RTC）。这一条和 Linux 改了计数器、基带那边按它算的时间会不会跟着错，都**未核实**（没找到公开的说明）。
- PMIC 外设的访问权限是 TrustZone 给 SPMI 仲裁器配的：HLOS 能不能写 RTC 的写寄存器，在 6T 上**没试过**。

**nvmem 单元**（主线上 sc8280xp 的参考板 CRD 这样做：PMK8280 的 SDAM 6 里的 `rtc-offset@bc`；联想 X13s 这个标签里已经改用 `qcom,uefi-rtc-info`）：要一块 Linux 能写、别人都不用的 SDAM。PM8998 的设备树里没有 SDAM 的节点（这个标签的 `pm8998.dtsi` 里没有；SDAM 是不是新一代 PMIC 才有，**未核实**），哪几个字节空着只有高通的固件文档知道，写错了会改掉引导程序或基带存在那里的东西。不做。

**UEFI 变量**：6T 由 Android 的 ABL 引导，没有 UEFI 运行时服务，用不了。

**决定**：Kario 自己的 6T 内核（`linux-sdm845`，§10）不让 RTC 能设（不打设备树补丁，也不用偏移单元），RTC 照旧只读，偏移由用户态存（板子的 `[rtc] read_only = true`、`offset = true`，[28](28-battery.md) §6）：哪块板子都一样做，不靠固件里的空字节，也不碰基带的时基。以后哪块板子的内核给了能设的 RTC（设备树里有 `allow-set-time` 或偏移单元），把它的板子文件改成 `read_only = false`、去掉 `offset` 就行。另一个小改动 2026-11-24 做了：`phone-fajita.cfg` 写 `CONFIG_RTC_DRV_PM8XXX=y`（依赖的 `MFD_SPMI_PMIC`、`RTC_CLASS` 在 Nura 的配置里都是 `y`），RTC 在用户态起来之前就注册好，内核按它设时钟，`phone-clock` 不用等模块（§8.3；`linux-sdm845` 的配置检查确认它进了最终的配置，**未上真机**）。

## 12. 来源

- Nura 的 pmaports（gitlab.nura.eco/nura/pmaports，读的是 02c676bc，2026-11-17）：`device/community/device-oneplus-fajita`（deviceinfo：启动镜像格式、偏移、命令行、刷机方法），`linux-postmarketos-qcom-sdm845`（标签和配置），`firmware-oneplus-sdm845`（文件清单），`alsa-ucm-conf-sdm845`，`soc-qcom`（模块和服务的组合）。
- sdm845-mainline（gitlab.com/sdm845-mainline）：内核、固件、UCM，以及 pmtools 的安装说明（为什么要擦 dtbo）。通话路由读的是 alsa-ucm-conf 1b8d290e 的 `OnePlus/fajita`、`Xiaomi/beryllium` 和提交历史（`HiFi` 里也有 q6voice 路由的原因、`Mic1` 改名的原因），内核 `sdm845-7.1-rc1-r0` 的 `q6voice-dai.c`（有哪些语音混音控件、没有静音控件）。
- 通话：q6voiced 0.3.1 的源码（哪些 ModemManager 通话状态打开语音通路）；alsa-utils 的 alsaucm 和 alsa-lib 的 `src/ucm/main.c`（一次运行一个状态、换 verb 先拆旧设备、关没开的设备什么也不做）；OnePlus 6T 没有耳机插孔：主线设备树的提交说明（Caleb Connolly，2020）。
- VoLTE：81voltd 1.2.0 的源码和 Alpine 的 APKBUILD；Nura pmaports f2795e91（2026-11-18）的 `soc-qcom`、`firmware-oneplus-sdm845`；pmaports 的合并请求 !5387（81voltd）、!4674（`modem_pr` 文件）和 issue #1878（OnePlus 6 的 VoLTE）；openimsd.com 的「Activating Voice over LTE on Android」（6T 上用 qmicli 换 PDC 配置，那台 6T 的配置列表）。2026-11-25 加读：ModemManager 1.24.2 的 `mm-call-qmi.c`、`mm-broadband-modem-qmi.c`（拨号不给呼叫类型、所有通话一个列表）；libqmi 1.38 的 `qmicli-pdc.c`、`qmicli-nas.c`（`pdc-select` 解析的输出）、`qmicli-imsa.c`；Quectel EC20 上中国三家配置的名字（blog.inyes.net，2025）、高通 MCFG 的目录（jishuzhan.net，2026）、`mbn_ota.txt` 列出基带装哪些配置（telegra.ph 上 crok 的文章，2019）。
- 定位（2026-11-28，[47](47-6t-checklist-part1.md) §14.30）：postmarketOS（Nura）的 pmaports（gitlab.postmarketos.org，d49e693）的 `device/community/soc-qcom`（`modem-gnss.service`）和 `device-oneplus-fajita`；Alpine aports 的 `community/geoclue`（默认的网络定位是 BeaconDB）；ModemManager 上游的提交 90843b7、9c4aeeb、81101b0、b529b69f、0d693047、f51cc948、0e1bfdb5、efe507c2，1.24.2 以后到 2026-11-17 的主线（和 Alpine 的 `1.25.95_git20261117` 比），1.24.2 的 `src/mm-shared-qmi.c`；libqmi 1.38 的 `src/qmicli/qmicli-loc.c`（`--loc-inject-position-*` 交给引擎的精度、各个命令的输出）；BeaconDB 的 [issue 5](https://codeberg.org/beacondb/beacondb/issues/5#issuecomment-2504311)（给默认使用它的客户端提的条件）。
- linux-msm（github.com/linux-msm）的 qrtr、rmtfs、tqftpserv，Qualcomm 的 meta-qcom 里的配方。
- 高通 ABL 的命令行处理：SHIFTPHONES/android_bootable_bootloader_edk2（SHIFT6mq，骁龙 845）；一加的 ABL 不公开，它实际追加什么是 2026-11-24 在 6T 上读出来的（§1、§8.2）。Android 的 init 出致命错误时重启进 bootloader：AOSP `system/core` 的 `init/reboot_utils.cpp`（`init_fatal_reboot_target` 默认是 `bootloader`），那次的 ramoops 里就是 `InitFatalReboot`。ramoops 区：`sdm845-7.1-rc1-r0` 的 `arch/arm64/boot/dts/qcom/sdm845-oneplus-common.dtsi`。
- `fastboot getvar product` 在 6T 上报 `sdm845`：XDA 论坛上 6T 用户贴的 `getvar all`；没标“成功”的槽会退回 OxygenOS：一位在 6T 上装 Arch 的用户的记录。

## 13. 手机到了：一步一步

在你自己的 Linux 电脑上做，不用登构建机。哪一步的输出和这里说的不一样就停下，把输出发给我。两种测试（§1）用的是同一个套件 `tools/phone-chroot/kario-phone.sh`（[24](24-sku-framework.md) §6.2）、同样的步骤、同样的结果：测试一把这台手机自己的镜像放在 Nura 上的 chroot 里跑（§13.4），测试二把同一个镜像刷进去跑（§13.5，`--whole`）；不同的只是手机上跑的是什么。在那台 6T 上走过的（§16）：测试一 2026-11-22、11-23；测试二 2026-11-24 起多轮（报告 007：`$W push setup selftest pixel collect`，完整自测 204/204）。没走通的：第 8 步的 TWRP 备份（这台手机上 TWRP 起不来，§9.1；2026-12-16 起第 8 步不用 TWRP，**未上真机**），第 22 步 2026-11-29 试过一次，没成（§9）；第 23 步没做过。

### 13.1 电脑

1. 装 `adb`、`fastboot`（android-tools）、`python3`（3.11 或更新：刷机脚本调用的 `tools/sku.py` 用 `tomllib` 读板子文件）、`zstd`、`ssh`、`git`。第 22 步回 OxygenOS 还要 e2fsprogs（`mke2fs`，§9）。
2. 取代码：`git clone https://github.com/kario-os/kario && cd kario`（下面的命令都在这个目录里跑）。
3. 从构建机拷这台手机的两个镜像（固件是 `CLOSED` 的，只给你自己测，不要传到别处）。userdata 镜像是两种测试共同的根文件系统：`flash` 把它写进去，chroot 套件往手机送的时候边送边解开：

   ```
   mkdir -p ~/kario-images
   B=<构建机>
   rsync -aL --progress \
     $B:yocto/fajita-work/build/tmp/deploy/images/oneplus-fajita/boot-oneplus-fajita.img \
     $B:yocto/fajita-work/build/tmp/deploy/images/oneplus-fajita/phone-image-oneplus-fajita.rootfs.ext4.sparse \
     ~/kario-images/
   ```

   QEMU 的镜像（`phone-image-qemuarm64.rootfs.ext4.zst`）在 chroot 里照样能跑，拿来对比：二进制一样，但没有 GPU 的驱动，也没有 alsaucm 和声卡的配置，所以在它上面 GPU 路径、声卡的设置和通话路由都不是刷机后的样子。
4. 下载 6T 的 TWRP（§3.5，存成 `~/kario-images/twrp-fajita.img`；第 8 步的备份不再要它，第 23 步的 `restore-efs` 还要）、Nura v26.06 给 6T 的启动镜像（存成 `~/kario-images/nura-boot.img`：TWRP 起不来时用它，§9.1）和 MSM 救砖包（§3.4，Windows 上用，先放着）。
5. 套件连 Nura 用的钥匙：`ssh-keygen -t ed25519 -f ~/.ssh/kario-board-test -N ''`（刷进去的镜像让 root 不用钥匙就能进，§7）。

### 13.2 手机：系统和解锁

6. 国行先刷成 OxygenOS，再本地升级到 11.1.2.2，两个槽都装一遍（§3.1、§3.2）。
7. 解锁 bootloader（§3.3，会清空手机）。

### 13.3 备份：第一次往手机写东西之前

8. 手机进 fastboot（关机后按住音量上 + 电源），插 USB 线（电脑上的用户要在 `dialout` 组里，§3.5）：

   ```
   yocto/fajita-flash.sh -d ~/kario-images backup
   ```

   脚本 `fastboot boot` 构建自己的启动镜像一次（命令行加 `phone.backup=read`：什么分区都不挂、什么也不写，§3.5），经 USB 串口拷分区，每个都和手机算的 SHA-256 对一遍。最后一行是 `backup in .../kario-phone-backup/oneplus-fajita-<序列号>` 才算完成，手机回到 fastboot。它问要不要擦 `dtbo_a`、`dtbo_b` 时（ABL 没起来这个镜像，§3.5），答 `yes` 就擦掉 OxygenOS 的 dtbo 再启动一次（`test`、`flash` 也要擦）。不成就停下，把输出发给我；TWRP 起得来的手机可以改用 `yocto/fajita-flash.sh backup ~/kario-images/twrp-fajita.img`，TWRP 崩溃、进 EDL 就照 §9.1 从 EDL 出来，改在 Nura 的调试 shell 里备份。不带 TWRP 的这一步**未上真机**。
9. 把 `~/kario-phone-backup` 整个再拷一份到别的盘或网盘（不放进仓库）。手机上已经跑着 Kario 的：第一次刷让基带自己写 EFS 的镜像（018）以前，照 §3.5 最后一段新做一份。

### 13.4 测试一：Nura 上的 chroot

10. 按 Nura 的安装页刷 Nura（[24](24-sku-framework.md) §6.2 第 3 步：界面选 console，装 SSH；一加要 `fastboot erase dtbo`）。
11. 开机后 USB 线接电脑，手机在 `172.16.42.1`：把 `~/.ssh/kario-board-test.pub` 加进手机 root 的 `authorized_keys`（或者用默认用户，下面每条命令加 `--become doas`）。
12. 在 Nura 里用 `bluetoothctl` 配对蓝牙键盘。
13. 自动测试（要几个小时；先核对 §13.3 的备份，没有就不往手机推任何东西）：

    ```
    K="tools/phone-chroot/kario-phone.sh --sku oneplus-fajita-t9 --image $HOME/kario-images/phone-image-oneplus-fajita.rootfs.ext4.sparse"
    $K push setup selftest pixel collect
    ```

    `push` 会说这是板子自己的镜像（QEMU 的镜像也收，并说它缺什么）；`setup` 在手机的时钟比电脑慢 10 分钟以上时照电脑的设（6T 的 RTC 在主线上只能读，不联网开机是 1970）；`selftest`、`pixel` 一个用例失败后接着跑完（`--keep-going`），跑之前把扬声器调小（板子 `[audio]` 的 `quiet_controls`：`RX0 Digital`–`RX4 Digital` 到 15%），跑完调回原来的值（`--quiet 30%` 换个音量，`--quiet off` 不调，[47](47-6t-checklist-part1.md) §14.5）；步骤前面加 `--only '<正则>'` 就只跑那些用例（[47](47-6t-checklist-part1.md) §14.1）。每次的结果目录里 `kit.txt` 记着脚本的提交、镜像和镜像是从哪个提交构建的。和刷机后不一样的地方，`facts.txt` 在 `== chroot` 下面列出来：镜像里的 systemd 单元不跑（Shell 自己起服务，基带那一套由 Nura 跑：ModemManager、rmtfs、pd-mapper、tqftpserv、q6voiced）；内核和它的模块是 Nura 的；固件也是 Nura 的，除非步骤前面加 `--firmware image`，那样从 `setup` 起内核先到镜像的固件里找（GPU 的：Nura v26.06 的 `a630_sqe.fw` 加载不了，[41](41-design-gaps.md)）。声卡：Shell 自己起的 audiod 用镜像里的 alsaucm，照 `sku.json` 里板子的 `[audio]` 设好 `HiFi` 和 `Speaker`，和刷机后一样，放到 `plughw:0,2`（扬声器）；`teardown` 再拆掉（[20](20-audio.md) §10）。用 QEMU 的镜像时由 `setup` 用 Nura 的 alsaucm 设，Nura 也没有时它说声音放不出来（`apk add alsa-utils`）。声卡打不开时 audiod 照样走时间，`phone-audiod.log` 里留一行原因（[20](20-audio.md) §5）。只有刷机后的手机才有的，chroot 里的用例跳过，都写明原因（SKIP，原因在 `selftest.out` 和报告里）：「内核特性」（内核是 Nura 的，`require-own-kernel`，原因里列着它缺什么）、VPN（Nura 的总线上没有 systemd-networkd）、「恢复出厂设置（设备）」（chroot 里的 `systemctl` 什么都不回答，`require-systemd`）、要架测试接入点的用例（那里 Shell 不管 Wi-Fi，`require-wifi-ap`），以及探针的包从 Nura 的 Wi-Fi 出去时按应用流量的用例（`require-mobile-route`：移动数据的限制在 Wi-Fi 上不生效）。「后台任务」随它接着往下做的天气用例一起跳过（没有脚本能移动的位置接收机），只有这类用例调用的能力，兼容测试报告算作跳过并写明原因，不算从未调用。充电用例先拔掉模拟的充电器：插着线的手机本来就在充电。
14. 手动试：`$K shell-start`，屏幕上出 Kario，用蓝牙键盘打电话、发短信、连 Wi-Fi（通话时 Shell 的 audiod 把声卡切到 `Voice Call`，和刷机后一样）；`$K mem`；`$K shell-stop`。耗电：`$K power-start`，熄屏放 30 分钟，`$K power-stop`。一台 6T 上 `shell-start` 之后卡死过一次，先照 [41](41-design-gaps.md) §13 的隔离步骤；调试开关（bring-up switches，只在这一个 Shell 里有效、不存进设置）：`$K --stay-on --no-haptics shell-start`，Shell 不熄屏（背光和显示控制器一直开着，也就不休眠）、不振动。
15. 把结果发给我：`tar -czf ~/fajita-chroot.tgz -C build/phone/oneplus-fajita-t9 results`（`facts.txt` 里的序列号、基带的身份和硬件地址已经抹掉，结果仍放在仓库外，不要提交）。
16. 让 Nura 回到原样：`$K teardown`。

### 13.5 测试二：整机

17. 手机进 fastboot，先试一次（`boot` 和 `userdata` 都不写，§5）：

    ```
    yocto/fajita-flash.sh -d ~/kario-images test
    ```

    看屏幕上有没有内核的输出和 `phone-initramfs:` 那几行（§1），电脑上有没有出现 USB 串口和网卡。userdata 上还是 Nura 或 Android 时，initramfs 写明那里不是 Kario 的根文件系统，10 秒后重启进 `boot` 分区里的系统；userdata 上是以前另一次构建的 Kario 时，它照样挂上、systemd 起来，可那些模块是那次构建的密钥签的，这个内核不加载（USB 控制台、Wi-Fi 这类做成模块的起不来）：要等 `flash` 写进同一次构建的 userdata。还是回到 fastboot、屏幕上什么也没有：照 §8.2 取失败那次的日志；`fastboot boot` 报 `Load Error` 时照 §8.2 第 3 步（脚本先设当前槽为活动，一般遇不到）。
18. 刷入（§6）：`yocto/fajita-flash.sh -d ~/kario-images flash`。这会把 userdata 从 Nura 手里拿走：之后要再做测试一得重装 Nura（§13.4 第 10 步），手机上它的状态也随之没了；已经取回的结果留在电脑上。
19. 第一次开机按 §8 查。屏幕不亮也照样取日志（USB 控制台不靠屏幕）：

    ```
    ssh root@172.16.42.1 'bringup-log; journalctl -b --no-pager' > ~/fajita-boot-1.log
    ```

    把 `~/fajita-boot-1.log` 发给我（它也带着序列号，不放进仓库）。`grep phone-initramfs` 那几行里有整条命令行，ABL 追加的在后面。起不来（又回到 fastboot、一遍遍重启）时照 §8.2：先取失败那次的 pstore 和命令行，`Load Error` 时先 `set_active`。
20. 在刷好的手机上用同一个套件跑同样的自动测试（要几个小时；先核对备份）：

    ```
    W="tools/phone-chroot/kario-phone.sh --whole --sku oneplus-fajita-t9"
    $W push setup selftest pixel collect
    ```

    它经 USB 控制台的网络连手机（`root@172.16.42.1`，§7；root 没有密码，不用钥匙），这也是 Nura 的地址：它的主机密钥存在 `~/.ssh/known_hosts.kario-whole`，镜像第一次开机时生成新的主机密钥，所以每次刷完 `ssh-keygen -R 172.16.42.1 -f ~/.ssh/known_hosts.kario-whole`。`push` 只推套件（到 `/var/lib/kario-test/`），并核对刷进去的是为这个 SKU 构建的 Kario；`setup` 只改时钟；`selftest`、`pixel`、`bench` 跑的时候停掉面板上的 Shell 和声音服务（这时屏幕上是控制台），等停掉的单元在自己的控制组里留下的进程都退出，跑完再启动：2026-11-24 以前构建的镜像里 `phone-display` 是 `KillMode=process`，停掉以后渲染器 fork 出来读键盘的那个进程还在，它占着屏幕的 DRM master，再启动的渲染器打不开屏幕（`display: /dev/dri/card0: Permission denied`），`phone-display` 一遍遍失败、黑屏；套件等 10 秒，还在就让 systemd 结束它们（`systemctl kill --kill-whom=all`），并写明是哪几个进程（[11](11-platform-architecture.md) §14）；`selftest`、`pixel` 照测试一调小扬声器、跑完调回。结果和测试一的放在一起，在 `build/phone/oneplus-fajita-t9/results/`，格式一样；`kit.txt` 写着 `path: the whole phone` 和镜像是从哪个提交构建的（带 `share/phone/source.txt` 之前构建的镜像写「not recorded」）。现在还做不到的，以及原因（[24](24-sku-framework.md) §6.2）：
    - 开发者通道（开发者模式加信任的数据线，`10.71.0.1`，`kario device` 连的地方，[27](27-usb-typec.md) §4）只能走 `push`、`setup`、`collect`：自测自己的 Shell 会接管 USB 控制器、把它断掉，所以套件在这条通道上拒绝 `selftest`、`pixel`、`bench`；没有 USB 控制台的镜像（`PHONE_BRINGUP = "0"`）没有别的有线连接；
    - 自测的 Wi-Fi、蓝牙用例是照模拟器的模拟射频写的，在这台手机上动的是真的射频（**未核实**）：用 `--only` 排除它们（[47](47-6t-checklist-part1.md) §14.1）；要架测试接入点的用例自己会跳过（它要第二个 Wi-Fi 设备，`require-wifi-ap`），探针的包从 Wi-Fi 出去时按应用流量的用例也跳过（`require-mobile-route`）；USB 的用例会跳过（USB 控制台占着控制器）；
    - `phone-bringup-awake` 在电脑配置着 USB 控制台时持着唤醒锁，套件连着线就一直持着，「挂起」用例过不了（`setup` 会说；`systemctl stop phone-bringup-awake` 让手机能睡，USB 连接也随之睡；拔掉线它自己放开，§16.12）；`facts` 的 `== sleep` 一节有一行 `phone-bringup-awake: held: …` 写着为什么持着；这时内核的 `/sys/power/wakeup_count` 读不出来：有唤醒事件在处理（持着的唤醒锁就是一个）时读它一直等。`facts` 读每个属性最多等 2 秒，等不到就写 `wakeup_count=<no answer in 2 s>`，下一行 `wake-up sources active:` 列出正在起作用的唤醒源；2026-11-24 以前的套件在这里卡住，`setup` 停在唤醒锁那句话之后，`facts.txt` 是空的；
    - `shell-start`、`shell-stop` 是测试一的：这里的 Shell 是 `phone-display.service`，它的环境照 [47](47-6t-checklist-part1.md) §14.1 设；`$W mem` 量的是正在跑的系统。
21. 照第 15 步把结果发给我：两种测试的运行都在同一个目录里，每个 `kit.txt` 都写着是哪一种。

### 13.6 回去

22. 回 OxygenOS：照 §15.2 从 OxygenOS 完整包取出五个镜像，手机进 fastboot，先 `yocto/fajita-flash.sh -n -b <备份目录> --stock <目录> restore` 演练，再去掉 `-n` 真做（§9）。TWRP 用不了、备份是手工做的手机照 §9.1。
23. 进不了 fastboot：MSM 工具（§3.4，备份做完以后才用），重新解锁（§3.3），然后 `yocto/fajita-flash.sh restore-efs ~/kario-images/twrp-fajita.img` 写回 IMEI 和校准数据。TWRP 起不来时改照 §9.1 在 Nura 的调试 shell 里写回；TWRP 3.7.0_9 在 OxygenOS 11 上崩溃进 EDL，不要再拿它试。

## 14. 真机待验证清单

> 2026-12-13 起在 [45](45-6t-checklist.md)：本文的英文版过了 1 MiB，这一节（中文、英文）整节搬了过去，小节号没变（[45](45-6t-checklist.md) §14.44 起；2026-12-19 起 45 的英文版也过了 1 MiB，14.1 到 14.43 在 [47](47-6t-checklist-part1.md) §14.1 起）。别处写的「39 §14.N」现在是「45 §14.N」，14.1 到 14.43 是「47 §14.N」；新的一项加在 45 里。

## 15. A/B 布局：上手机之前要查的

> 给连着这台 6T 的电脑上的人或 agent。A/B 布局（[43](43-phone-partitions.md)：根文件系统在 `system_a`、`system_b`，经 dm-verity 只读；数据在 userdata；RAUC 更新，ABL 管槽）的脚本和逻辑在电脑上测过，镜像 2026-11-24 起构建过多次，最近 2026-11-29（img-011 的 trial-ab，§4、§11），都没开过机，整个**未上真机**；15.2 在 2026-11-29 走过一次，没成（报告 011，§9）。2026-11-30 img-015 照当时的脚本刷进了两个槽，没起来，ABL 把两个槽的次数都用完，停在 fastboot（报告 015，§16.20）；脚本从此只写一个槽，另一个槽留着起得来的系统给 ABL 退回（15.3）。下面 15.1、15.2 都对了以前不要用 `--layout ab` 刷这台手机，默认的 userdata 布局照旧能用。先走完 §13 的第 1–9 步（备份），结果照 [47](47-6t-checklist-part1.md) §14.1 记，不要做的照 [47](47-6t-checklist-part1.md) §14.1。

### 15.1 不写手机就能查的

1. 构建：`make yocto-build WORK=$HOME/yocto/fajita-work KASFILE=yocto/kas/phone-fajita-ab.yml SKU=oneplus-fajita-t9`。产物里要有 `phone-image-oneplus-fajita.rootfs.abboot` 和 `phone-image-oneplus-fajita.rootfs.ext4.verity.sparse`（§4），记下两个的大小；还有 `phone-image-oneplus-fajita.rootfs.vbmeta`（Kario 的 AVB 密钥签的 vbmeta，构建时 avbtool 验过），它只是做出来，不刷（[43](43-phone-partitions.md) §7.1）。`unpack_bootimg --boot_img …rootfs.abboot` 应该列出头版本 0、页 4096、§1 的偏移，命令行有 `root=/dev/dm-0` 和 `phone.layout=ab`；ramdisk（前面是一个不压缩的 cpio，后面是 gzip 的 initramfs）里有 `etc/phone/rootfs.verity` 和 `.sig`、`etc/phone/partitions.conf`（`slots=abl`、`root=system`、`data=userdata`、`state=`）、`usr/bin/phone-abslot`。内核的 `.config`（`tmp/work/oneplus_fajita-poky-linux/linux-sdm845/*/build/.config`）里 `USB_CONFIGFS`、`USB_CONFIGFS_ACM`、`USB_DWC3`、`USB_DWC3_QCOM`、`PHY_QCOM_QUSB2` 都是 `=y`：initramfs 停住时的 USB 串口要它们，那时根文件系统里的模块还加载不了。前两个由 `phone-usb-console.cfg` 定，后三个由 kario-bsp 的 `phone-fajita.cfg` 定（还有 dwc3 的双角色模式 `USB_DWC3_DUAL_ROLE`，它的设备一侧要用；Nura 的 defconfig 里本来也都是 `=y`），构建时都核对，少一个构建就停，`make test` 的 `tools/sku.py check` 也按板子文件 `[usb]` 的 `device`、`phy` 核对 kario-bsp 的片段（[24](24-sku-framework.md) §2）；2026-12-01 在一次 A/B 构建（`phone-fajita-ab.yml` 加 `ab-debug.yml`）的 `.config` 上查过，都是 `=y`。
2. 分区的大小：手机进 fastboot，下面第一条。应该：`system_a`、`system_b`、`boot_a`、`boot_b`、`dtbo_a`、`dtbo_b`、`userdata` 都有 `partition-size`，十六进制（`0x…`）；`system_a`、`system_b` 比根槽映像展开后的大小（演练里 `# write system_a:` 那行的字节数）大，`boot_a`、`boot_b` 比 `….abboot` 大。Nura 上（§13.4）`ssh root@172.16.42.1 sh /var/lib/kario-chroot/kit/on-phone.sh partitions` 列出整个分区图、每个的字节数、板子文件给的角色，最后是板子文件里有、手机上没有的。记到：板子文件 `sku/boards/oneplus-fajita.toml` 的 `[partitions]`（核实过的分区写上 `size`，不在手机上的删掉，手机上有而表里该有的补上；都核实了就从 `unverified` 删掉 `partitions.part`），[43](43-phone-partitions.md) §3.2 的「**未核实**」。分区大小不要抄进别的地方：它们不是这台手机的身份，但分区图的设备号会变。
3. 槽的属性：`yocto/fajita-flash.sh slots`（`current-slot`，两个槽的 `unbootable`、`retry-count`、`successful`），记下来，刷完要比。要有一个槽是 `successful yes`、`unbootable no`：A/B 刷机写另一个槽，起不来时 ABL 退回这一个。两个都不是时先让一个系统起来一次（§6 的 userdata 布局，或 15.2 的 OxygenOS），否则 `flash` 拒绝。
4. 回 OxygenOS 要的都在：OxygenOS 11.1.2.2 完整包的 `payload.bin` 解出 `boot.img`、`dtbo.img`、`vbmeta.img`、`system.img`、`vendor.img`，放在仓库外的一个目录里（15.2 第 1 步）；15.2 第 2 步的演练核对过它们。
5. 演练：下面第三条，不用手机。演练把 a 当作标过成功的槽，所以写 b。应该：只写 `boot_b`（`….abboot`）、`system_b`（`….ext4.verity.sparse`），擦 `dtbo_b`，最后 `fastboot --set-active=b`、`fastboot reboot`；有一行 `# slot b gets this build; slot a, marked successful, stays as it is (boot_a dtbo_a system_a), and userdata with it`；`# kept, never written:` 和 `# the phone's own, never written` 两行列出不碰的和本机独有的分区，`vbmeta_a`、`vbmeta_b`、`userdata` 在不碰的里面。

```
fastboot getvar all 2>&1 | grep -e partition-size -e partition-type -e slot- -e current-slot
yocto/fajita-flash.sh slots
yocto/fajita-flash.sh -n --layout ab -d ~/kario-images flash
```

### 15.2 先把回 OxygenOS 走一遍

A/B 布局要写 `system_a`、`system_b`，回去时要从 OxygenOS 的包里写回来（§9）。先在现在的样子（userdata 布局的 Kario）上走一遍，确认 OxygenOS 起得来。2026-11-29 照以前的 `restore` 走过一次，反复重启（报告 011，§16.18）；`restore` 改过了（§9），这一次照下面的顺序跑：

1. 取镜像（只在电脑上）：OxygenOS 11.1.2.2 的**完整**包（一两 GB 的 `.zip`，里面有 `payload.bin`；不是几百 MB 的增量包），和手机上的同一个版本（`ONEPLUS A6010_41_210805`）。报告 011 用的 `~/kario-images/stock-11.1.2.2` 里只有 `boot.img`、`dtbo.img`；五个一起从同一个 `payload.bin` 重取：

```
cd ~/kario-images/stock-11.1.2.2
unzip -o <完整包>.zip payload.bin
payload-dumper-go -p boot,dtbo,vbmeta,system,vendor -o . payload.bin
ls -l boot.img dtbo.img vbmeta.img system.img vendor.img
```

2. 演练（不写手机，手机不用连）：下面第一条。要一分钟左右，`system.img` 的哈希树要从头算。应该看到：
   - `fajita-stock: vbmeta.img: …, flags 0`；`boot.img`、`dtbo.img` 各一行 `… is vbmeta.img's`；`system.img`、`vendor.img` 各一行 `its hash tree is the one it carries, with vbmeta.img's root digest`；
   - `fajita-stock: the backup's boot_b: this package` 和 `fajita-flash: … slot b is made active`；
   - `fajita-stock: OxygenOS's fstab: …` 一两行（`/data` 的 ext4、f2fs），然后 `userdata: not formattable: … writes an empty ext4`（或者 `formattable`：只擦）和 `userdata: an empty ext4 of 67108864 bytes (mke2fs …), … e2fsck: clean`；
   - `# write …` 十一行，然后 fastboot 命令：a 槽的 `vbmeta`、`boot`、`dtbo`、`vendor`、`system`，b 槽的同样五个，`fastboot erase userdata`，`fastboot -S 64M flash userdata …/userdata.img`，`fastboot --set-active=a`，`fastboot --set-active=b`，`fastboot reboot`。

   演练停下来时（手机上什么也没写）照它说的办：`no mke2fs here` 是电脑上没有 e2fsprogs（`sudo apt install e2fsprogs`）；`carries none (zeros) where vbmeta.img puts its hash tree` 是解包工具没写哈希树，换一个（payload-dumper-go 别的版本，或 Python 的 `payload_dumper`），确认是完整包；`the images are of two packages`、`is not the boot vbmeta.img describes` 是五个文件不是同一个包的，五个一起重取。别的（`vendor.img holds no fstab line for /data`、`describes …, which restore does not write` 一类）：不要往下做，整段输出发回来。
3. 真做：手机进 fastboot（关机，按住电源和音量上），下面第二条和第三条：先记下槽的状态，再 `restore`（问的时候输 `yes`）。它先打出和演练一样的核对、`slot a now: …`、`slot b now: …` 两行，然后写（`system` 每个槽几十秒），最后重启。OxygenOS 第一次开机要几分钟，走完开机向导；拨 `*#06#` 看 IMEI 还在（不要抄下来）；Wi-Fi、电话能用。
4. 又反复重启（开机画面出来又黑掉，三次以上到不了开机向导），或者回到 fastboot：按住电源和音量上进 fastboot，**不要** `fastboot -w`；记下第二条命令的输出，和整段 `restore` 的输出一起发回来。停在 OxygenOS 的恢复模式、说读不了数据（「Can't load Android system」一类）时，先选重试（Try again）：报告 011 那次挂不上 `/data` 时，init 可能在 `misc` 里留了进恢复模式的请求，重试就清掉它；又回到这里，再选清除数据（Wipe data / Format data）：那是手机自己建 `/data`，不碰别的分区（都**未验证**）；记下选了什么、起没起来。要回 Kario 就直接 §6 的 `flash`（它先把当前槽设为活动，`Load Error` 也就没了）。
5. 回到要测的样子：§13.4 重装 Nura，或 §6 刷 userdata 布局（`restore` 以后现在的槽是 b，`flash` 两个槽的 `boot` 都写）。

```
yocto/fajita-flash.sh -n -b ~/kario-phone-backup/oneplus-fajita-<序列号> --stock ~/kario-images/stock-11.1.2.2 restore
fastboot getvar all 2>&1 | grep -e current-slot -e slot-
yocto/fajita-flash.sh --stock ~/kario-images/stock-11.1.2.2 restore
```

记到：§9.1 末尾那句（回 OxygenOS 的一半）、§9 末尾的「**未上真机**」、§16.18；没起来时第 4 步的输出。

### 15.3 刷入和第一次开机

1. 先让一个槽有起得来的系统：§6 刷 userdata 布局的 Kario、开一次机（它把自己的槽标成功），或者 15.2 的 OxygenOS。再把另一个槽的固件弄成和这个槽一样（15.7，在 userdata 布局的 Kario 里做）：A/B 刷入写的是另一个槽，起它时用的是它自己的固件。镜像用带 `KASEXTRA=yocto/kas/ab-debug.yml` 构建的（bring-up 的 USB 控制台、屏幕上的开机日志，§4）。`yocto/fajita-flash.sh --layout ab -d <镜像目录> flash`：先打出两个槽的状态和用哪个槽（`slot b gets this build; slot a, marked successful, stays as it is (boot_a dtbo_a system_a), and userdata with it`），每个要写的分区多大、镜像多大，再写那一个槽的 `boot`、`system`，擦它的 `dtbo`，设它活动，再打一次槽的状态，最后重启。另一个槽和 userdata 都不碰：OxygenOS 在空的 userdata 上起不来（§9），userdata 布局的 Kario 的根就在上面。下面照写的是 b、留着的是 a 写，反过来时 a、b 对调。
2. 第一次开机，经 USB 控制台（§7）看：`dmesg | grep phone-initramfs` 有 `slot b (…, verified)`；userdata 上已经有 ext4（OxygenOS 的 `/data`、userdata 布局的根）时没有 `making it anew`，挂上的就是它；`findmnt /` 是 `/dev/mapper/root_b`、只读，`findmnt /var/lib` 是 userdata、读写；`cat /var/lib/slots/boot` 有 `booted=b`（标好以前 `good=a`：a 是标过成功的那个，Shell 这时不装更新）；`grep -o 'androidboot.slot_suffix=[^ ]*' /proc/cmdline`（[43](43-phone-partitions.md) §3.3 说没有）；`journalctl -b -u phone-ota-good`：健康检查过了、`rauc status mark-good`；之后 `phone-abslot status` 里 b 是 `successful`；`journalctl -b -u phone-qcom-abslot` 说它没起（`phone.layout=ab`）；SSH 也连得上（`ssh root@172.16.42.1`，img-017 在这里是 `kex_exchange_identification: Connection reset`，报告 017 §6）：`ls /var/lib/dropbear` 有 `dropbear_rsa_host_key`，重启以后再连，电脑不说主机密钥变了（§7；QEMU 上 ✓ 2026-12-04，**未上真机**）。
3. `rauc status`：根槽是 `system_a`、`system_b`，各带一个启动槽，正在运行的是 b、好的；a 里还是原来的系统，RAUC 不读它，它是 good 还是 bad 看它标没标过成功，第一次更新写的就是它（[43](43-phone-partitions.md) §3.5）。
4. 重启进 fastboot，`yocto/fajita-flash.sh slots`，和 15.1 第 3 步比：b 是 `successful yes`；刷完到标成功之间 `retry-count` 有没有从 7 往下数（ABL 怎么数是照源码读的，[43](43-phone-partitions.md) §3.3）。
5. 再照 §8 查一遍屏、按键、基带、声音：和 userdata 布局应该一样。
6. 起不来（屏幕上的日志停住，或者一遍遍重启）：拍下屏幕上最后几行。屏幕上有 `DEBUG HOLD`（`ab-debug.yml` 的 `phone.debug=hold`）时 initramfs 停在那里不重启，下面几行说 USB 串口起没起来：`USB serial console up on …` 时电脑上 `picocom --logfile debug-hold.log /dev/ttyACM0`，回车出提示符，`dmesg`，Ctrl-A Ctrl-X 退出，`debug-hold.log` 发回来；`no USB device controller after 30 s`、`no USB serial function in the kernel`、`does not start on …` 时只有屏幕，照下来（QEMU 上 ✓，2026-12-01，[43](43-phone-partitions.md) §3.3；**未上真机**）。再按住电源键重启，每次开机是 b 的一次尝试，重启到 ABL 退回 a 为止；没停住时什么也不按，等 ABL 数完 b 的 7 次、退回 a。a 是 userdata 布局的 Kario 时它照常起来：经 USB 控制台 `bringup-log -a` 取失败那次的内核日志（pstore，只有热重启留得住，不要断电），再进 fastboot `yocto/fajita-flash.sh slots`：b `unbootable yes`，a `successful yes`。修好以后再刷，用的还是 b。两个槽都停在 fastboot、`fastboot boot` 也 `Load Error`：§8.2 第 3 步。
记到：本文 §1 表「根文件系统」「A/B 槽」两行、§8 表「槽」一行、§16.20；[43](43-phone-partitions.md) 的状态和 §3.3、§7。

### 15.4 系统更新和退回

只在 15.3 都对了以后做。下面照运行的是 a 写，15.3 刷的是 b 时 a、b 对调。第一次更新写掉的是另一个槽里原来的系统（OxygenOS 或 userdata 布局的 Kario），从此退回的是这一个 Kario（[43](43-phone-partitions.md) §3.5）。

1. 装一个更新包（同一次构建的 `make yocto-bundle`，[25](25-system-update.md) §2）：设置 › 系统更新，或 `rauc install <包的网址或路径>`。装完 `rauc status`：b 是下次启动的槽；`phone-abslot status`：b 活动、7 次、未成功；`cat /var/lib/slots/boot`：`slot=b`、`booted=a`。
2. 重启：从 b 起来（`cat /var/lib/slots/boot` 有 `booted=b`），健康检查以后 b 是 `successful`；`rauc status` 说 b 好。经设置装的（第 1 步走更新服务器）：b 标为好以后通知中心里有「设置 · 已更新到 <版本>」，打开就是设置 › 系统更新，写着「已更新到 <版本>」和更新说明；再重启一次不再通知（[25](25-system-update.md) §10）。
3. 退回：再装一次（这次写 a），重启以前把 a 的根槽开头的一个块写坏（下面那条命令，只在 A/B 布局、只对 `system_a`），再重启。a 验不过，initramfs 每次 10 秒后重启；ABL 数完次数以后应该把 a 标成不可启动、从 b 起来。数一数重启了几次（应该是 7 次），b 起来以后 `phone-abslot status`、`rauc status` 里 a 是坏的。之后再装一次就把 a 写好了。设置 › 系统更新应该写「没有更新：… 没能正常启动，手机已回到原来的系统」，经设置装的还应该有通知「设置 · 系统更新没有装上」。
4. 好的槽验不过（存储坏了，[25](25-system-update.md) §1.2、[43](43-phone-partitions.md) §3.3）：第 3 步之后再装一次、重启，a 起来、健康检查以后 `phone-abslot status` 里 a 活动、成功，b 不活动、也还是成功。先试一次从内存起：`fastboot boot` 另一次构建（也带 2026-12-01 这次改动）的 A/B 启动镜像（`….abboot`），它的描述对不上 `system_a`，验不过：日志（`bringup-log -a`，或 §8.2 第 2 步的 pstore）里有 `slot a, marked successful: boot_a is not this boot image (started with fastboot boot?), the slots left as they are`，10 秒后重启、照旧从 a 起来，前后两次 `yocto/fajita-flash.sh slots` 一样。再把 a 的根槽开头的一个块写坏（下面那条命令），重启。应该是：日志里有 `slot a, marked successful, failed verification: marked unbootable, slot b made active for the bootloader to start`，只重启这一次就从 b 起来；在 b 上 `phone-abslot status`：a 不可启动、不成功，b 活动，健康检查以后成功；`rauc status` 里 a 是坏的。要看的：ABL 是不是真的起了 b、重启了几次（应该 1 次）。还停在 a、一直重启（照读过的源码不该这样）：数到 10 次就停，进 fastboot（音量上加电源键）记下 `yocto/fajita-flash.sh slots`，`fastboot set_active b` 起到 b，取 pstore 里的 `phone-initramfs:` 几行。换到了 b：`journalctl -b -k | grep phone-initramfs:` 里有 `slot a, the good one, was given up when it failed verification: slot b started instead`；`cat /var/lib/slots/fallback` 是 `from=a`、`to=b`、`boot=…` 三行，`boot=` 和 `cat /proc/sys/kernel/random/boot_id` 一样；Shell 起来以后通知中心里有「设置 · 系统是从备份启动的」，正文「手机平时启动的那份系统没有通过校验，下次系统更新会替换它。」，打开就是设置 › 系统更新；`grep 'backup copy' /run/phone/shell.log` 有 `system update: started from the backup copy: slot a failed verification, slot b started instead`（[25](25-system-update.md) §1.2）。再重启一次（还是 b）：内核日志里没有 `was given up`，`fallback` 没变，不再通知。没有通知时记下 `/var/lib/slots/fallback` 在不在、它的 `boot=` 和这次的 `boot_id`、`cat /var/lib/slots/boot`、`phone-abslot status`、`journalctl -b -k | grep phone-initramfs:` 和 `/run/phone/shell.log`。最后再装一次把 a 写好（a 又可启动）。再试无处可去（2026-12-03 起的镜像）：a 起来、健康检查以后（a 活动、成功），`phone-abslot mark-unbootable b`（b 不可启动、不再成功，和 RAUC 写 b 以前一样；a 不变），照上面写坏 a 的根槽，重启。应该是：不再一直重启，进救援模式，画面上的原因是 `This system does not pass verification, and no other system on the phone is known to work.`（控制台字体没有汉字，中文界面也显示英文，[43](43-phone-partitions.md) §8.4）；选 `Show the boot logs`，内核日志里有 `slot a, marked successful, failed verification; slot b is not marked successful: nowhere to turn, the slots left as they are` 和 `rescue mode: nowhere`；选一次 `Restart`，又回到同一个画面；选 `Power off`，按住音量上和电源进 fastboot，`yocto/fajita-flash.sh slots` 和写坏以前一样（a 活动、成功，b 不可启动）。这一步或上面交出去的那一步里画面上的原因要是 `This system does not pass verification, and the phone could not switch to the other system.`，就是另一支（2026-12-04 起的镜像）：`phone-abslot set-active` 写不进 GPT，日志里有 `cannot make slot b active, the slots left as they are` 和 `rescue mode: stuck`，GPT 没改；手机上没法有意造出来，见到了就记下 `yocto/fajita-flash.sh slots` 和这几行日志（**未上真机**）。还是一直重启、没有救援画面：数到 10 次就停，进 fastboot 记下 `yocto/fajita-flash.sh slots`，取 pstore 里的 `phone-initramfs:` 几行。回到能用：`yocto/fajita-flash.sh --layout ab flash`（§15.3）重写两个槽。不管哪样，都记到 [43](43-phone-partitions.md) §3.3、[25](25-system-update.md) §1.2。
5. 失败时的安全（[25](25-system-update.md) §3.1 在 QEMU 上跑过的几种，这里看 A/B 布局上是不是一样）：
   - 电量：拔掉充电器、电量不到 20% 时在设置里安装：不装，写「电量只有 N%：充到 20% 或接上充电器后再安装更新」；插上充电器再装就装。
   - 装的时候断电：设置里有进度时长按电源键强制关机（电池拆不了）。再开机从原来的槽起来（`phone-abslot status`），设置写「没有更新：安装 … 没有完成」，下面就有「可安装」这一行，不检查、直接从那儿再装一次装好（[25](25-system-update.md) §3.2）。下载时（进度还是 0%）和写到一半各断一次。装好、重启进新槽以后，标为好以前（`phone-abslot status` 里新槽还没 `successful`）在设置里再装：不装，写「没有更新：新系统还在试用：确认好了再安装，重启后几分钟就好」。
   - 暂停、继续（[25](25-system-update.md) §10）：经设置装、有进度时按 p，设置写「已暂停。继续后从停下的地方接着装。」，`phone-abslot status` 里下次启动的槽不变；开着自动更新、插着充电器在不计费的 Wi-Fi 上等两分钟，不自己接着装（Shell 的日志里没有新的 `system update: installing`）。重启手机（**未上真机**）：设置里还写着已暂停，可安装的那一行还是「继续」，不用再检查；`/var/lib/phone/shell/update-paused.json` 里有 `"why":"by the user"`，Shell 的日志里有 `system update: <版本> waits, paused (by the user), as before the restart`；再等两分钟也不自己接着装。在可安装的那一行上按 OK（「继续」）装好，增量包时日志里有 `resumed at operation`（检查点在重启以后还在），`update-paused.json` 没了。再装一次，装到一半关掉 Wi-Fi、换到移动数据：手动装的下载跟着走（经 Shell 的代理，不绑网络），最多像断网那样等一次重试。
   - 今晚安装（[25](25-system-update.md) §10，**未上真机**）：有可安装的版本时在那一行上按 t（「今晚安装」），设置写「今晚 02:00 到 05:00 之间……」。重启手机，设置里还写着，`/var/lib/phone/shell/update-auto.json` 里有 `night`。晚上插着充电器、连着不计费的 Wi-Fi、息屏放一夜，2:00–6:00 之间不设闹钟。第二天早上：Shell 的日志里 2:00 后不久有 `automatic update: installing <版本> tonight`（之前手机挂起着，是 RTC 叫醒的），之后是 `installed <版本> tonight` 和 `restarting into the update: it is night and the phone is not in use`；手机在 b 槽上，设置写「已更新到 <版本>」。再提供一个更新、再选今晚安装，这一夜不插充电器：早上亮屏后有通知「设置 · 昨晚没有安装更新」，说手机没有接充电器，只有一次（息屏再亮屏不再通知）；下一夜插着充电器就装。再来一次，设一个 2:30 的闹钟：闹钟响以前不装（2:00 前后日志里有 `not installing tonight yet: an alarm is due within the hour`），闹钟关掉、息屏以后才装、才重启。页面上的「取消今晚安装」（t）取消以后，`update-auto.json` 里没有 `night` 了。
   - 写槽失败的两种新说法（[25](25-system-update.md) §3.1，**未上真机**）：映像比 `system_b` 大的包（构建时把映像做大；别的办法都不要用）：`rauc install` 写之前就拒绝（`is too small for image`），经设置装写「这个更新比手机的系统分区大……」，只试一次；`phone-abslot status` 里下次启动的槽不变。
   - 坏的、给别的设备的包：`rauc install` 一个第一块里改了一个字节的包（做法照 `yocto/qemu-ota.sh`）和一个 qemuarm64 的包，都装不上，`phone-abslot status` 里下次启动的槽不变。经设置装（更新服务器的 `latest.json` 指向这两个包）时，设置分别写「没有更新：更新包已损坏，没有安装」（中间先等 30 秒再试一次）和「没有更新：这个更新包不是给这台设备的」，不说签名不可信。
   - 签名不可信的包：trial-ab 目录里的 `phone-bundle-untrusted-oneplus-fajita.raucb`（`phone-bundle-untrusted`：同一个更新，用手机不信的钥匙签）。`rauc install` 装不上，`phone-abslot status` 里下次启动的槽不变；经设置装时写「没有更新：更新包的签名不可信，没有安装」。
   - 试用中再装（[25](25-system-update.md) §3.2，QEMU 上 ✓，**未上真机**）：第 1 步装好、重启进 b，b 还没标成功时 `rauc install` 同一个包。健康检查等 Shell 起来就标，所以开机就要动手：电脑上先跑着 `until ssh root@172.16.42.1 'phone-abslot status; rauc install <第 1 步的包>; journalctl -u rauc -b | tail -n 5; phone-abslot status'; do sleep 1; done`（§7）。应该装不上，报 `Failed marking slot … non-bootable (bad)`，`journalctl` 里是 `slot b is on trial and slot a is the one to go back to`；前后两次 `phone-abslot status` 一样（b 活动、未成功，a 成功），`rauc status` 里下次启动的还是 b。第一次 `phone-abslot status` 里 b 已经成功的，这次照常装到了 a：重启进 a，照样再试一次（这时 a 在试用、要回去的是 b）。之后 `touch /var/lib/slots/install-on-trial`，什么都不装：标成功以后这个文件没了。
   - 试用的新系统检查不过（[25](25-system-update.md) §2 第 5 步，QEMU 见 [25](25-system-update.md) §3，**未上真机**）：第 1 步装好、重启进 b，开机就让它的健康检查不过：电脑上先跑着 `until ssh root@172.16.42.1 'systemctl mask --runtime phone-telephonyd && systemctl stop phone-telephonyd'; do sleep 1; done`（`--runtime` 只管这一次开机）。亮着屏等两分钟多：`systemctl is-failed phone-ota-good` 是 `failed`，`cat /run/phone/trial-failed` 是 `telephonyd is not running`，设置 › 系统更新写「新系统重启后没通过检查：手机会在没人用时自己重启再试，一直不过就回到原来的系统」，在设置里安装也这样回答；`grep 'health check' /run/phone/shell.log` 有 `system update: slot b on trial did not pass its health check (telephonyd is not running): restarting into its next try once the phone is not in use; slot a is the one to go back to`。亮屏、通话中、一小时内有闹钟时不重启；关掉屏幕、没有通话和闹钟时几秒内重启。再开机什么都不动：b 健康、标成功，`phone-abslot status` 里 b 的次数比上一次开机又少了一次。再来一次，开机时连 Shell 也停掉（命令里再加 `systemctl stop phone-display`）：检查不过以后约 30 秒就重启，不等息屏。没重启时记下 `systemctl status phone-ota-good phone-ota-unhealthy`、`ls /run/phone/` 和 `/run/phone/shell.log` 的最后几行。
   - 数据分区满了：手机上持久区 `/var/lib/slots`（RAUC 的状态、`boot` 文件）就在 userdata 上（[43](43-phone-partitions.md) §3.4），QEMU 上它在单独的状态分区，所以这一条 QEMU 证明不了。先确认 `/var/lib/phone/shell/update-room` 在（64 KiB，Shell 启动时留的）。用 root 把 userdata 填满（`fallocate` 一个大文件，再 `dd` 到写不下），装一次、重启：要看 RAUC 和 `phone-abslot` 写不写得进去、新槽起不起得来、起不来时 ABL 是不是退回原来的槽；Shell 的日志里应该有 `the data partition is full: update-installing.json goes into the room kept for it`，新槽起来后报了 `good`（`reported … good`）。还满着时再装一次、有进度时强制关机：再开机设置应该写「没有更新：安装 … 没有完成」。现在的 Shell 装之前看 `/var/lib/slots` 所在的文件系统 root 还能写多少（[25](25-system-update.md) §10）：填到 root 也只剩不到 4 MiB 时（`df` 看 userdata；`stat -f /var/lib/slots` 的空闲块乘块大小）经设置装，应该不装、写「没有更新：存储空间不够：… 可用，大约需要 4.0 MB。腾出一些空间后再试。」，`rauc` 没运行；删掉一点、留出 4 MiB 以上再装就装。所以上面「装一次、重启」那几步要留 4 MiB 以上再装（只填到 Shell 的记录写不下为止），或者用 `rauc install` 直接装。测完删掉填的文件。应用不是 root，填不进 ext4 给 root 留的那 5%，这一步比用户能做到的更满。
6. 回 OxygenOS：15.2 那样 `--stock <目录> restore`（和 userdata 布局写的一样：五个镜像进两个槽，`system` 盖掉 Kario 的根槽，userdata 写空的 ext4）。

```
dd if=/dev/zero of=/dev/disk/by-partlabel/system_a bs=4096 count=1 conv=notrunc,fsync   # 只在第 3、4 步，只对 system_a
```

记到：[25](25-system-update.md) §8；[43](43-phone-partitions.md) §3.5、§7；[41](41-design-gaps.md) §3。

不要做的（另加 [47](47-6t-checklist-part1.md) §14.1 的）：15.1、15.2 没做完以前用 `--layout ab`；对 `system_a`、`system_b` 以外的分区 `dd`；`fastboot --set-active` 到一个起不来的系统的槽（`flash` 留下的、标过成功的另一个槽可以：它就是退路；§8.2 第 3 步那样两个都设一遍也可以）；除了 `phone-abslot`，手工改 GPT 的属性。`fastboot -w` 清掉数据和持久区（防盗锁的记录也在里面），手机照样起来，initramfs 重做数据分区。

### 15.5 救援模式（[43](43-phone-partitions.md) §8.4，**未上真机**）

A/B 布局刷好、15.3 都对了以后做（userdata 布局没有救援模式）。6T 没有状态分区：只有按键这条路，不计数。6T 也读不了 U 盘和存储卡：主线设备树里它的 USB 只做设备（§2 键盘那一条），也没有卡槽，所以存日志、装更新在 6T 上都做不了。initramfs 里也没有 RAUC 和 `rauc-abl`：加上它们 ramdisk 压缩后多 2.4 MB，读得了 U 盘以前不加（[43](43-phone-partitions.md) §8.4）。

1. 关机，同时按住音量下和电源键开机。6T 的 ABL 自己也认这一对键（进 recovery）：先看 ABL 是照常启动 Kario 的 `boot`、还是停在它自己的画面上；照常启动时，松开以前 initramfs 能不能读到两个键（内核日志里 `phone-rescue: rescue keys volumedown+power: held`；读不到时看 `no device reports …`：音量键和电源键是哪两个输入设备、initramfs 里有没有它们的驱动）。按多久才进，记下来。
2. 画面：VT 上的英文（中文的界面也是英文），1080 像素宽时字是 16×32 的；音量键上下移动、电源键选；1 分钟不按键熄屏，按键亮回来。
3. 看日志：能翻到 pstore 里上一次开机的内核日志（先热重启一次）。`slots.txt` 那一段（6T 没有状态分区，只有这些）：`--- phone-abslot status` 下两行 `boot_a: …`、`boot_b: …`（active、priority、tries left、successful、unbootable）和 `booted: <槽>`，再是 `--- phone-abslot --booted <槽> slots` 的四行 `slot=`、`good=`、`tries=`、`booted=`；和 Kario 起来以后 `phone-abslot status` 说的对得上（救援模式不改槽）。
4. 存日志和装更新（6T 读不了 U 盘，这里只看它们怎么说做不了）：选「存日志」，约 10 秒后是「No USB storage or SD card」，回到菜单；手机自己的分区不当成 U 盘，什么也不写。选「从 U 盘或存储卡装更新」：马上是「Updates cannot be installed here」，不等 U 盘。6T 的 USB 能当主机以后（§2 键盘那一条列的改动）再插 vfat 的 U 盘（USB-C 转接头）存日志：U 盘上多一个 `kario-rescue-<时间>/`，原有的文件不变；拔下来在电脑上看 `kernel.txt`、`slots.txt`。
5. 清除数据：先选「取消」，数据还在；再选清除、确认：重启以后像第一次开机，`/var/lib/slots/antitheft.json` 还在、防盗锁锁着（[31](31-lock-and-biometrics.md) §11.2），设备的钥匙还在（`/var/lib/phone/keystore/device.key`）。「允许 OEM 解锁」（[31](31-lock-and-biometrics.md) §11.4）：清除以前在设置 › 开发者选项里打开它，root 的 shell 里 `phone-oemunlock` 说 `allowed`；清除时内核日志里有 `phone-initramfs: rescue mode: OEM unlocking off: phone-oemunlock: not allowed`（说 `could not be turned off` 时记下后面的原因）；重启以后 `phone-oemunlock` 说 `not allowed`，进 fastboot 时 `fastboot flashing get_unlock_ability` 回 0。
6. 什么都不按 10 分钟：关机。
7. 从电脑重启（开发者模式照 [47](47-6t-checklist-part1.md) §14.8 接好）：`kario device reboot recovery`。6T 原厂的 ABL 不加 `kario.rescue=1`，应该照常进 Kario、不进救援模式（6T 上进救援只有第 1 步的按键）；回来以后 `journalctl -b -1 | grep 'dev link'` 有 `restarting into recovery, as the computer asked`，没有 `phone-bootctl:` 那一行（6T 的系统里没有它）。ABL 停在它自己的画面上时记下来：[27](27-usb-typec.md) §4.1 的 6T 那一条要改。

记到：[43](43-phone-partitions.md) §8.4；[25](25-system-update.md) §3.1；第 7 步记到 [27](27-usb-typec.md) §4.1。

### 15.6 意外关机之后（[43](43-phone-partitions.md) §8.7，**未上真机**）

两种布局都做（userdata 布局在 15.2 以前就能做）。

1. 开着机长按电源键十几秒强制关机（不走正常关机），再开机：内核日志（`bringup-log`，或热重启后 pstore 里）有 `phone-initramfs: userdata: not unmounted cleanly`、`e2fsck -p:` 几行和 `checked, nothing to repair`；记下从这一行到 `starting /sbin/init`（userdata 布局）花了几秒，userdata 用了多少（`df -h /`）、多少个文件（`df -i /`）。多数时候 Shell 什么也不说。
2. 正常关机再开机：没有这几行（不查）。
3. 弄坏一次（只在不要的数据上做）：在电脑上用 `fastboot boot` 起诊断镜像（§16.1），`debugfs -w /dev/sda17` 照 `yocto/qemu-userdata.sh` 删掉一个测试文件的目录项、标上 `feature needs_recovery`，热重启进 Kario：日志里有 `more than a preen can fix: repairing` 和 `checked and repaired`，通知中心里有「设置 · 有些文件修复过了」，`/lost+found` 里有那个文件；点开通知是「设置 › 我的设备 › 存储」，写着检查结果「已修复」、放进 lost+found 的 1 个，回到设置的首页、主菜单里设置的角标没了（2026-12-06 起的镜像；拍一张这一页）；再强制关机一次，开机不再修、不再通知，存储页的「上次意外关机」还在。
4. 查的时候的那一屏（2026-12-04 起的镜像）：照 1 强制关机再开机，看屏幕：查的时候有一屏英文的「Checking the phone's storage...」，查完到 Kario 的界面出来以前它还在；日志里有 `phone-rescue: screen busy checking`。拍一张照片或记下有没有、留了几秒。
5. 数据分区只读时（A/B 布局，2026-12-05 以后的镜像；什么都不弄坏）：在 root 控制台 `systemctl stop phone-display`，`mount -o remount,ro /var/lib`（说忙的话记下 `fuser -vm /var/lib` 列的进程，`systemctl start phone-display`，这一步到此为止），`systemctl start phone-display`：通知中心里有「设置 · 手机现在什么都存不下」，`journalctl -b -u phone-display | grep 'mounted read-only'` 有一行；`systemctl restart phone-display`：不再通知；再 `systemctl stop phone-display`、`mount -o remount,rw /var/lib`、`systemctl start phone-display`：不通知，改个设置重启以后还在。

记到：[43](43-phone-partitions.md) §8.7。

### 15.7 另一个槽的固件和在跑的一样（[43](43-phone-partitions.md) §3.7，**未上真机**）

Kario 第一次起另一个槽（15.3 的 A/B 刷入写的那个槽）以前做一次：起那个槽时 ABL 用的是它的整条引导链和固件（§3.2）。只在稳定的手机上做：userdata 布局的 Kario 用了至少一天，基带、Wi-Fi 都好（像报告 016 那样）；刚刷过、刚换过槽、有更新在等的都不行。先做好 §3.5 的备份（`fajita-flash.sh` 每次刷机都核对它），**没有备份不要做这一节**。镜像：这棵树 2026-12-01 起构建的 userdata 布局的测试镜像（带 USB 控制台；`ls -l /usr/bin/phone-abcopy` 有它）。电量 50% 以上，插着充电器。下面照在跑的是 a、另一个是 b 写；反过来时 a、b 对调。

1. 留哪个槽的固件：在 fastboot 里 `yocto/fajita-flash.sh slots`：`current-slot` 要是手机一直在用、`successful yes` 的那个槽（报告 016 里是 a），它的固件拷到另一个槽。不是的话先别做，把输出交给机主。然后开机进 Kario。
2. 演练（什么也不写），在 USB 控制台里：

```
mkdir -p /var/lib/kario-test
phone-abslot status > /var/lib/kario-test/abcopy-slots.txt
phone-abcopy > /var/lib/kario-test/abcopy-dry.txt; echo "exit $?"
```

   应该：`exit 0`；第一行 `phone-abcopy: slot a runs; its firmware goes to slot b`；下面 27 行，每行一对（[43](43-phone-partitions.md) §3.7 的名单），最后一列是 `differs` 或 `the same`，设备是 `sd…` 到 `sd…`（`xbl` 是 `sdb1 to sdc1`）；有一行 `not copied, each slot's system writes them: boot dtbo system vbmeta vendor`，没有 `never copied` 一行；最后一行 `a dry run, nothing written: N of 27 differ (…)`。
   - `0 of 27 differ`：两个槽的固件已经一样，这一节到此为止，记下来就行。
   - `--write would refuse now: …` 或者 `exit 1`：照它说的做。`is not marked successful`：userdata 布局开机时由 `phone-qcom-abslot` 标成功，看 `journalctl -b -u phone-qcom-abslot`；`boots next, not slot a`：先重启。别的（不是 27 对、名单里有没见过的名字、一对大小不一样）：不要往下做，把输出交给机主。
3. 先存一份另一个槽要被盖掉的固件（只存不一样的；几百 MB，userdata 上放得下）：

```
mkdir -p /var/lib/kario-test/fw-b
phone-abcopy | while read n size unit from x to state; do [ "$state" = differs ] && dd if=/dev/$to of=/var/lib/kario-test/fw-b/${n}_b.img bs=1M; done
(cd /var/lib/kario-test/fw-b && sha256sum *.img > SHA256SUMS && ls -l)
```

   文件数和第 2 步 `differ` 的数一样。照 [47](47-6t-checklist-part1.md) §14.1 把 `fw-b/` 整个取回电脑，和 §3.5 的备份放在一起（手机上的这份第 5 步以后可以删）。
4. 写：插着充电器，不要动手机：

```
phone-abcopy --write | tee /var/lib/kario-test/abcopy-write.txt; echo "exit $?"
```

   应该：每个不一样的一对一行 `copied <名字>_a to <名字>_b (…), read back the same`，最后一行 `slot b's firmware is slot a's: N copied, M the same already`，`exit 0`；几百 MB 一两分钟，记下用了多久。
   - `refused, nothing written: …`：什么也没写。`read-only` 或 `device or resource busy`：把整段输出交给机主，不要再试；别的照它说的做。
   - `stopped: …`：它说拷了哪几对、哪一对写了一半。手机照样从 a 起（a 没被写，下次启动的还是 a）。原因去掉以后再跑一次 `phone-abcopy --write`，直到最后一行是 `slot b's firmware is slot a's`；在这以前**不要**起 b 槽（不要 `fastboot --set-active=b`，不要做 15.3）。
5. 查：`phone-abcopy > /var/lib/kario-test/abcopy-after.txt` 里是 `0 of 27 differ`。重启：还是从 a 起，和以前一样（基带、Wi-Fi、通话，§8）；在 fastboot 里 `yocto/fajita-flash.sh slots` 和第 1 步一样（`current-slot: a`，a `successful yes`）。b 槽里要是还有 OxygenOS，它以后也用 a 的固件（两个槽装的是同一个 11.1.2.2 包时本来就该这样，§3.2）。
6. 这以后才做 15.3：A/B 刷入写 b，b 起来时用的是和 a 一样的固件。

记到：§3.2（这一种做法上手机试过了）、§16；[43](43-phone-partitions.md) §3.7、§9 的「**未上真机**」。交回 `abcopy-slots.txt`、`abcopy-dry.txt`、`abcopy-write.txt`、`abcopy-after.txt` 和 `fw-b/SHA256SUMS`；固件文件本身留在电脑上。

不要做（除了 [47](47-6t-checklist-part1.md) §14.1 的）：在不稳定的手机上、没有备份时做；在不是手机一直在用的那个槽上跑 `--write`；自己把 `fw-b/` 写回去（要写回时问机主）；`dd` 写别的分区。

## 16. 真机实测记录（2026-11-22 起）

§9.1 那台国行 6T，在另一台电脑上照 §13、[47](47-6t-checklist-part1.md)、[45](45-6t-checklist.md) §14 又跑了几轮：先是 Nura 上的 chroot（§13.4，2026-11-22、11-23），2026-11-24 第一次刷整机（§13.5），2026-11-25 第二次（§16.10），2026-11-26 第三次（报告 007：完整自测 204/204，§16.10 开头；§16.12、§16.13），2026-11-27 第四次（报告 008：手动检查和 `$W perf`，没跑自测；§8.1、§16.14），2026-11-28 第五次（报告 009；§16.15、§16.19），2026-11-29 第六次（报告 011，`bd0a31d` 的内测镜像：账号、推送、回 OxygenOS；§16.19）。下面按主题记下手机上实际看到的事：哪天、看到了什么、是**实测**还是**推断**、Kario 现在怎么做。序列号这类只属于这台手机的号码不写。和本文别处说的不一样时，以这里为准，别处标着出处。

### 16.1 引导程序（ABL）和开机

- **ABL 总是追加自己的 `root=`**（2026-11-24，实测）：ABL 交给内核的命令行末尾那一串 `androidboot.*` 里总有一个 `root=PARTUUID=<GUID>`，指向 Android 的 system 分区，启动镜像自己的命令行里已经有 `root=` 时也照加；内核以最后一个 `root=` 为准。镜像的命令行有 `root=` 时，ABL 不再加 `skip_initramfs rootwait ro init=/init` 和 `androidboot.slot_suffix=_a`；没有时（Nura 的命令行）这些都加。高通公开的 ABL 源码（§12，SHIFT6mq）有 `root=` 时连 `root=` 也不加，一加的 ABL 不是这样。
- **后果**（2026-11-24，实测，从 ramoops 读出）：`0befb13` 的整机镜像（空 ramdisk，`root=PARTLABEL=userdata`，靠内核自己挂根，见本文开头「为什么不用 initramfs」）每次开机，内核都挂上了 Android 的 system 分区，跑起 `/system/bin/init`；它在第一阶段找不到 selinuxfs，`InitFatalReboot: signal 6`，重启，约 17 秒后回到 fastboot。内核、设备树、UFS 驱动和刷进 userdata 的根文件系统都没问题：Kario 的内核配上 Nura 的 initramfs 能起来，看得到 `sda1`…`sda17`，userdata（这台是 `sda17`）是完好的 ext4。
- **Kario 的改法**：userdata 布局也走 initramfs（phone-initramfs，2026-11-24 起）：它从启动镜像的 ramdisk 知道是 userdata 布局，在 sysfs 里按板子的分区名找 userdata，读写挂上，命令行里的 `root=` 一概不管，整条命令行和它的决定写进内核日志（pstore 里看得到）；启动镜像的命令行仍留着 `root=PARTLABEL=userdata`，只为让 ABL 不加 `skip_initramfs`、`ro init=/init` 和槽后缀（本文开头、[43](43-phone-partitions.md)）。QEMU 上照这次的命令行模拟 ABL 证过（`make yocto-userdata-test`），2026-11-24 在 6T 上第一次整机开机就是这样起来的（§16.9）。
- **槽的重试次数会耗光**（2026-11-24，实测）：开机连续失败时 ABL 每次把当前槽的重试数减一，减到 0 就把它标成不可启动（`fastboot getvar slot-unbootable:a` 是 `yes`、`slot-retry-count:a` 是 `0`）；这以后 `fastboot boot` 任何镜像都报 `Load Error`，以前能起来的也一样。`fastboot set_active a` 以后恢复（重试数回到 7）。所以碰到 `Load Error` 先查这两个 `getvar`。Kario 开机成功后要把槽标成成功，不然每次开机都扣一次：`phone-qcom-abslot.service` 的 `phone-abslot mark-good`，命令行里没有 `androidboot.slot_suffix` 时按标为活动的那个槽算。`fajita-flash.sh` 的 `test`、`flash` 现在每次都先 `fastboot --set-active=<当前槽>`（两种布局），`restore` 两个槽都设（§9）；没有槽后缀时 `phone-abslot` 取 GPT 里活动的槽，用这次 ABL 给的命令行测过（kario-bsp 的 `tests/abslot-test.py`），`phone-qcom-abslot.service` 等 udev 建好 `by-partlabel/boot_a` 再标（2026-11-24 整机上实测标上了，§16.9）。
- **读开机失败那次的内核日志**（2026-11-24，实测可用）：6T 的设备树有 `ramoops@ac300000`，Kario 的内核开着 `CONFIG_PSTORE_RAM` 和控制台记录，`CONFIG_PANIC_TIMEOUT=0`（崩溃后不自己重启）。失败以后**热重启**（不断电），`fastboot boot` 一个能起来的镜像（下一条），`mount -t pstore pstore /sys/fs/pstore`，读 `console-ramoops-0`。那次有 55562 字节，ECC 报 5 个可纠正字节、434 个坏块，有乱码，关键行能读。
- **诊断用的启动镜像**（2026-11-24）：Kario 的内核（启动镜像里的，接着设备树）配 Nura 的 initramfs，按 Android 启动镜像头版本 0 重新打包（偏移和页大小照 `oneplus-fajita.conf` 的 `PHONE_BOOTIMG_*`），`fastboot boot` 只在内存里跑：进 postmarketOS initramfs 的调试 shell（§9.1 那样连），跑的是 Kario 的内核。把它的命令行换成别的（比如 Kario 自己的）再 `cat /proc/cmdline`，就看得到 ABL 追加了什么。这个 shell 不是 1 号进程，`switch_root` 用不了。
- **busybox 的 `mount` 不认 `PARTLABEL=`**：那个调试 shell 里 `mount PARTLABEL=userdata /mnt` 报 `No such file or directory`，`mount /dev/sda17 /mnt` 能挂。这说明不了内核：内核挂根的代码认 `PARTLABEL=`。
- `androidboot.bootcount=1919247457`：ABL 每次都给这个很大的数，原因不明，看不出影响。

### 16.2 刷机和 fastboot

- **大镜像要分块传**（2026-11-24，实测）：`fastboot flash userdata`（约 470 MB 的稀疏镜像）传到 471 MB 时 USB 断开（`Write to device failed in SendBuffer()`）；`fastboot -S 64M` 分块后成功（8 块，22.5 秒）。fastboot 的 USB 有时几秒后自己断开（`usb 1-1: USB disconnect`），重插再来。`fajita-flash.sh` 现在每个镜像都按 `fastboot -S 64M` 分块（`--chunk` 可改），对着丢掉 100M 以上下载的模拟手机测过。
- **备份里缺 `boot_a`、`dtbo`**（2026-11-24）：这台手机装 Nura 时 `boot_a` 被覆盖、`dtbo` 被擦，备份是之后做的（§9.1），`fajita-flash.sh` 核对备份时因此拒绝刷机；EFS 的五个分区和 6 个 GPT 头都在。已改：本机独有的五个分区必须在，缺 `boot`、`dtbo` 只提醒（`yocto/fajita-flash-test.py`）。2026-11-29 起 `restore` 不从备份写回，一律用 OxygenOS 完整包里的五个镜像（§16.18）。
- **fastboot 里没有软件关机**（2026-11-23，实测）：`fastboot oem poweroff`、`oem shutdown`、`oem help` 在 `18d1:d001` 和 `18d1:d00d` 下都是 `unknown command`，`getvar all` 里只有充电的设置（`off-mode-charge:1`、`charger-screen-enabled:1`）。关机只能长按电源键 15–20 秒。
- **两种 `Load Error`**：擦了 dtbo 以后 TWRP 3.6.2、LineageOS 22.2 的 `boot.img` 被拒（§9.1）；2026-11-24 的那次是槽不可启动（§16.1）。碰到时先查 `getvar slot-unbootable:a`（§8.2）；脚本先 `set_active`，第二种一般遇不到。
- 重启以后 `lsusb` 有时是 `18d1:d001`、`fastboot devices` 却是空的：它还要自己再复位一次（§16.3），等 60–90 秒再动，不要以为刷坏了。

### 16.3 重启、关机和看门狗

- **重启后多启动一次**（2026-11-23，实测，原因不明）：`reboot` 或 `fastboot reboot` 以后手机先起一次、约 2 秒后复位，第三次才正常（`journalctl --list-boots` 里有一次只活了 2 秒的启动）。Nura 关机时 systemd 记着 `Using hardware watchdog /dev/watchdog0: 'qcom_wdt'` 和 `Failed to set watchdog hardware timeout to 10min: Invalid argument`：sdm845 的 `qcom_wdt` 最多约 32 秒（计数上限 0xFFFFF，时钟 32764 Hz），systemd 默认的 10 分钟它不收；systemd 收到 EINVAL 后是解除看门狗。`fastboot reboot` 时 Linux 不在跑，也多启动一次，所以不全是看门狗的事。Kario 板子的 `[watchdog]` 让重启时的看门狗设 30 秒（**未上真机**，对比的做法在 [47](47-6t-checklist-part1.md) §14.10）。
- **关机 2 秒后又开机**（2026-11-23，实测；原因是推断）：Nura 上 `systemctl poweroff` 走到 `Reached target System Power Off`，2 秒后手机又起来了。测试的一方当时以为内核没有关机的办法（`pm_power_off` 是空的）；看内核：sdm845 有 PSCI 1.0、`ARM_PSCI_FW=y`，关机走 PSCI 的 `SYSTEM_OFF`，没有办法时内核会停住而不是重启。当时插着 USB 线，ABL 又是 `off-mode-charge:1`，更可能是 PMIC 见到充电器又开了机（[47](47-6t-checklist-part1.md) §14.10 分拔线、插线试）。
- 那几次 `pstore` 是空的，`ramoops` 只有 `error in header`（PMIC 里的旧数据）：没有崩溃。

### 16.4 挂起和唤醒

- **RTC 从 1970 数起、只能读**（2026-11-22，实测）：`hwclock -w` 报 `ioctl(RTC_SET_TIME) failed: No such device`；开机时 `rtc-pm8xxx … setting system clock to 1970-01-01…`，联网以后系统时间才对，两边差约 56.9 年。`wakealarm` 写绝对秒数是按 RTC 自己的钟算，写 `+N` 才是从现在起 N 秒。Kario 原来写系统时间的绝对值，闹钟落到 57 年后，挂起后就醒不来；现在写 `+N`（`hal/pm`，[11](11-platform-architecture.md)）。2026-11-22 `echo +30 > wakealarm` 叫醒了手机，2026-11-23 自测的「挂起」用例通过。时间怎么保住：板子的 `[rtc]`（[28](28-battery.md) §6）。
- **挂起以后 USB 整个消失**（实测）：s2idle 时 USB 控制器不是唤醒源（唤醒源只有电源键、充电器、霍尔传感器、remoteproc、IPA、RTC、alarmtimer），电脑上 `lsusb` 里没有手机，USB 网卡没了，醒来以后才回来。所以经 USB 跑测试时手机不能睡：整机的 bring-up 镜像在电脑配置着 USB 控制台时持着 `phone-bringup-awake` 唤醒锁（§13.5；2026-11-26 以前的镜像开机就持着、一直不放，一夜没电，§16.12）。
- **Nura 上拦不住挂起**（2026-11-22，实测）：最后一个 SSH 会话一断，3 秒后就 `PM: suspend entry (s2idle)`。`systemctl mask sleep.target …` 挡不住（`systemd-suspend.service` 是 static 的）；mask 了服务本身、`autosleep` 关着、logind 的 `IdleAction=ignore`，也还是睡了；Nura 的 `sleep-inhibitor` 开着 3 个 SSH 会话也不持锁；`systemd-inhibit --mode=block` 能让 `systemctl suspend` 被拒，手机还是睡了。最后查出是自测自己的「挂起」用例让手机真的挂起，又因为上面的 RTC 问题醒不来；RTC 修好以后这些都不用再拦。
- **chroot 里电源键叫不醒**（2026-11-23，实测；原因没查清）：`shell-start` 后约 40 秒熄屏挂起，按电源键没有反应，只能长按重启；同一天 RTC 叫得醒。那时 logind 被套件的 `systemd-inhibit --what=handle-power-key` 挡着，Shell 也睡着。`/sys/class/wakeup/wakeupN/event_count` 是 0、那里没有 `power/wakeup`，都说明不了什么：pm8941-pwrkey 从不向自己的唤醒源报事件，属性在 `/sys/bus/platform/devices/c440000.spmi:pmic@0:pon@800:pwrkey/power/`。整机上照 [47](47-6t-checklist-part1.md) §14.10 抓。
- **Kario 镜像里的 logind**（2026-11-23 查出，QEMU 上实测）：没配置时按电源键就关机、盖上磁吸保护套就挂起，绕过 Shell；镜像现在带 `logind.conf.d/50-phone.conf`，这些都交给 Shell（[28](28-battery.md) §7）。

### 16.5 显示

- 开机时 `msm_dsi_phy: DSI PLL(0) lock failed, status=0x00000000`（2026-11-22、11-23 都有）。
- **挂起以后显示没回来**（2026-11-22，实测）：黑屏、按电源键不亮，系统还活着；`bl_power` 是 4、`fb0/blank` 是 4，dmesg 有 `PM: suspend exit`、上面那行 DSI 的错和 `dpu_encoder_phys_cmd_ctl_start_irq` 超时。手动 `echo 0 > /sys/class/graphics/fb0/blank`、`echo 0` 写进背光的 `bl_power`、写回 `brightness`、`chvt 1` 都能恢复。背光调到 0 再调回、控制台熄屏再亮屏，连做 5 次都正常：面板本身断电上电没问题。Kario 的 Shell 在这条路上怎么做、修没修好：§16.12。
- **屏幕状态对不上**（2026-11-23，`off true, panel on true`）：一部分是 Shell 的 bug（重启的 Shell 碰到灭着的背光，以为屏幕亮着，之后也不让面板关；已修），其余可能是上面的显示链路。
- `page flip: Invalid argument`（2026-11-21 见过）：2026-11-23 开着 drm 调试抓了 15 秒没有复现（[42](42-gpu-rendering.md) §4.3）。
- **GPU 固件**：Nura v26.06 加载 `a630_sqe.fw` 报 -40（ELOOP，符号链接成环），`msm_dpu: failed to load a630_sqe.fw`；Kario 的镜像自带 a630 的固件（§8.1）。

### 16.6 声音

- HiFi 的 UCM 里扬声器是 MultiMedia3，也就是 `hw:0,2`；MultiMedia1（`hw:0,0`）接听筒，HiFi 下没有路由，往它放音内核报 `no backend DAIs enabled for MultiMedia1`；话筒在 MultiMedia2、MultiMedia4。`alsaucm -c hw:0 set _verb HiFi set _enadev Speaker` 以后 `speaker-test -D plughw:0,2` 响了（2026-11-23，人耳确认）。板子的 `[audio]` 照这个写（[20](20-audio.md) §10）。
- **扬声器很响**（2026-11-23）：自测和像素自测的媒体用例真从扬声器放，默认音量太大，像素自测那轮因此中止。测试的一方把 `RX0 Digital`…`RX4 Digital` 调到 15%（`RX0 Digital` 19/124，-65 dB）；扬声器功放 TFA9894 在 QUAT_MI2S 上，这几个增益管不管得到它**没确认**。套件在 `selftest`、`pixel` 之前调小、跑完调回（板子 `[audio]` 的 `quiet_controls`，[47](47-6t-checklist-part1.md) §14.5）。

### 16.7 Nura 底座（chroot 的环境）

- Nura v26.06 console，内核 `7.1.0-rc1-sdm845`，systemd；USB 网络上手机是 `172.16.42.1`，用户 `user` 加免密的 `sudo`。
- LSM 只有 `capability,bpf`，没编 Landlock；Wi-Fi 归 NetworkManager，没有 systemd-networkd；基带那一套（ModemManager、rmtfs、pd-mapper、tqftpserv、q6voiced）由 Nura 跑。chroot 里内核特性、VPN、恢复出厂、要移动网络出口的用例因此跳过，跳过时写明原因（[40](40-testing.md)）。
- 新的网络命名空间里 `lo` 是 DOWN 的，这时 `bind` 照样成功、连自己失败。沙箱的自检原来只看 `bind`，在没有 Landlock 网络规则的内核上都误报「允许」（已修，[17](17-app-sandbox.md)）。
- Nura 的 postmarketOS initramfs 自己按分区找根、不管 `root=`，所以 ABL 追加的 `root=`（§16.1）碰不到它。
- 相机和视频：`/dev/video7: no streaming video capture`，`qcom-venus aa00000.video-codec: non legacy binding`；那时 mediad 只会直接读 V4L2，CAMSS 的节点出不了图。2026-11-29 起经 phone-camerad 和 libcamera（[47](47-6t-checklist-part1.md) §14.35，**未上真机**，chroot 里不测）。
- 一遍自测加兼容测试（`--keep-going`）在 chroot 里跑了约 18 分钟（2026-11-23，1107 秒）。

### 16.8 其他

- 电量计：`bq27xxx-battery 10-0055: missing battery:energy-full-design-microwatt-hours` 和 `invalid … -22`，不影响开机，`capacity` 可能不准（设备树的 `monitored-battery` 缺这一项，没改）。

### 16.9 第一次整机开机（2026-11-24，`d4856a3`）

`d4856a3` 的整机镜像（回复 005）照 §13.5 刷入（备份核对缺 `boot_a`、`dtbo` 只提醒；`-S 64M` 分 8 块写 userdata；`--set-active=a`）以后**第一次就起来了**：

- **挂根**（实测）：`phone-initramfs: … not used from the command line: root=PARTLABEL=userdata root=PARTUUID=92049492-…`，`the root file system: /dev/sda17, the partition userdata (found after 0 s)`，`starting /sbin/init`。ABL 照样追加它的 `root=`（§16.1），initramfs 不管它。
- **槽**（实测）：`phone-qcom-abslot` 把 `boot_a` 标成成功，几次重启、一次关机以后重试次数没有往下扣。
- **自测**（实测）：完整一遍 193/194（chroot 那轮 183/194），兼容测试的能力 132/137（没调用的 5 个是跟着要模拟接收机的定位用例一起跳过的）；内核特性和沙箱 3/4、四项媒体 4/4。失败的：「VPN（设备）」（`netlink receive: no such file or directory`）、「沙箱里的 DNS」（`chown …/state/apps/com.example.chat: no such file or directory`：只在「内核特性 + 沙箱」那一小段里失败，那时聊天示例从没启动过、数据目录还没有；完整一遍里它是通过的。已修：这一步先照应用第一次启动那样建好目录，[40](40-testing.md) §6 加了一条规矩：用例单独跑也要能过）。
- **电源键叫醒**（实测，[47](47-6t-checklist-part1.md) §14.10）：`echo mem > /sys/power/state`，USB 断开后短按电源键，约 10 秒醒来（量的是 USB 和 SSH 回来，不是亮屏，§16.12）；`pm_wakeup_irq` 从 `No data available` 变成 90，`suspend_stats/success` 0 → 1，`pm8941_pwrkey` 的中断 16 → 17，dmesg 有 `PM: Triggering wakeup from IRQ 90`。chroot 里叫不醒（§16.4）是 logind 和套件的事，不是内核。
- **关机**（实测）：拔着线 `systemctl poweroff` 关住了两分钟以上；插回线，手机被充电器开机（命令行里 `androidboot.mode=charger`），和 `off-mode-charge:1` 对得上（§16.3 的推断成立）。Kario 现在认这个参数，进关机充电而不是整个系统（[28](28-battery.md) §10，2026-11-26，**未上真机**）。pstore 是空的，看不到内核最后一行。
- **重启和看门狗**（实测）：`Watchdog running with a hardware timeout of 30s`（systemd 和 systemd-shutdown 都是），没有 `Failed to set`，`journalctl --list-boots` 里**没有**多出来的短启动；`watchdog0: watchdog did not stop!` 是有意留着兜底的。
- **电源键归 Shell**（实测）：logind 的 `HandlePowerKey`、`HandleLidSwitch` 都是 `ignore`；短按熄屏、再按亮屏，按住约 600 ms 出电源菜单，手机不关机。保护套没有磁铁，**没测**。
- **连按电源键以后黑屏**（实测，用户在手机上看到的）：单按熄屏、亮屏都对；连按几下以后屏幕黑了、按键没反应；过一会儿再按，花屏一闪又亮了。没取到日志：这个镜像的 Shell 只把熄屏、面板的记录写在 `/run/phone/shell.log`。**原因**（推断，**未在真机上核实**）：Kario 自己的四处：每次按键都直接交给渲染器，面板的开关一个接一个排队（面板换一次要 2 秒时，按 6 下要换 10 秒左右）；「打开面板」失败了不重试，Shell 以为屏幕亮着；背光在面板还没上电时就点亮（多半就是那一下花屏）；面板开关前后迟到的翻页完成事件被算给下一帧，帧画进了还在屏上的缓冲区。**已修**（2026-11-25，**未上真机**）：面板一次只换一个、最后停在最后一下按的状态，背光等面板，失败重试一次，每次按键和面板的变化都进 journal；下一轮照 [47](47-6t-checklist-part1.md) §14.10「连按电源键」取证。
- **内核 lockdown 挡住了所有模块**（实测，最要紧）：`Lockdown: modprobe: unsigned module loading is restricted`，`/sys/kernel/security/lockdown` 是 `[integrity]`、降不下来；`rtc-pm8xxx`、`bq27xxx_battery` 都是模块，于是 `/sys/class/rtc/`、`/sys/class/power_supply/` 都空，`phone-clock` 报 `no rtc0 after 15s`，跨启动时间倒退了 3 秒，时钟那一步（[47](47-6t-checklist-part1.md) §14.10）做不了。VPN 用例（防火墙要的 `nft_ct` 是模块）、基带那一串（qrtr 是模块：`tqftpserv: socket(AF_QIPCRTR): Address family not supported`，`rmtfs: Failed to get rprocfd`）、没有声卡、Shell 晚一分钟才上屏（`uim-select` 每 2 秒 modprobe 一次、等满 60 秒）都是这个原因。**原因**（构建机上查出来的）：模块都签了名，但签名的钥匙不是刷进去的内核认的那一把：几个构建目录共用 sstate，内核每次构建自己随机生成签名钥匙，又不在任务的哈希里，于是 `fajita-work` 的启动镜像配上了 `bt-work` 编出来的模块（内核报的「unsigned」对没签名、钥匙不认、算法不认都是同一句）。lockdown 本身来自 Nura 的 defconfig（`CONFIG_LOCK_DOWN_KERNEL_FORCE_INTEGRITY=y`）。**已修**：lockdown 留着；每个构建目录一把固定的模块签名钥匙（`$WORK/ota-keys/kernel-modules.pem`，不进 git），它的校验和进了任务哈希；RTC、电量计、充电器、qrtr 和 PD mapper 编进内核；镜像构建时核对每个模块的签名，QEMU 开机时实际加载一个模块、改过一个字节的必须被拒（[17](17-app-sandbox.md)；2026-11-26 整机上看到签了名的模块加载上、没签名的被拒，RTC 开机就设了时钟，§8.3）。
- **套件读 `/sys/power/wakeup_count` 卡死**（实测）：有唤醒锁持着的时候（整机的 bring-up 镜像一直持着 `phone-bringup-awake` 那把），内核让这个读一直等，`setup` 的 facts 停住、`facts.txt` 是空的；Nura 上没有人持唤醒锁，chroot 那几轮碰不到。已修：套件读每个属性最多等 2 秒，写 `<no answer in 2 s>`，另列出持着的唤醒源；Shell 本来就在后台读它（**未上真机**）。
- **自测后面板起不来**（实测）：套件停掉 `phone-display` 以后，留下的「renderer」（1004）是面板渲染器替自己打开输入设备的子进程：它降权（setuid）时把「父进程没了就退出」清掉了，又是在扫描输出的缓冲区映射好以后才 fork 的，于是一直攥着 DRM master；新渲染器 `/dev/dri/card0: Permission denied`，重启五次后放弃、`bl_power` 是 4。机理在 QEMU 上复现了，手机上是照同样的代码和报错推断的。已修：子进程在打开显示设备以前 fork，降权以后重新设好父进程退出信号、渲染器那头一关就退；`phone-display` 改成 `KillMode=mixed`（`yocto-check` 拒绝跑 phone-shell 的单元用 `process`）；套件停单元以后等它的组空掉，10 秒还有人就点名杀掉（**未上真机**）。
- 其他：`a630_sqe.fw` 开机时报 -2，85 秒后才从新位置加载上；`DSI PLL(0) lock failed`、`crtc85 event 1 overflow`（显示链路，老问题）；缺 `regulatory.db`。

### 16.10 第二次整机自测的失败（2026-11-25，`86fae7a`，报告 006）

插着中国移动的 SIM 卡、移动数据连着（`qmapmux0.0` 有地址），完整自测 186/195，像素自测四个形态各 181/188。下面是那 9 个失败和跑完留下的 `kario-vpn` 网卡，当时都**已修，未上真机**。下一轮（2026-11-26，`48026c7`，报告 007）完整自测 204/204（跳过的 73 个都写明了原因），兼容测试 132/137：hci0 有了地址（`phone-qcom-btaddr` 记着 `hci0 has …`），「飞行模式」「蓝牙搜索跟着页面」、两个 VPN 设备用例和「设置：撤销权限后能力调用被拒绝」都通过；三个要虚拟对端的蓝牙用例和「挂起」照下面的改法跳过（`needs bt-peer`、`needs sleep`），配对耳机的「Wi-Fi 和蓝牙」因为手机只有一个 Wi-Fi 设备、开不了测试接入点而跳过（`needs wifi-ap`）。跑完还留不留 `kario-vpn` 网卡，报告 007 没有记（**未验证**）；其余照 [47](47-6t-checklist-part1.md) §14.6、§14.7、§14.10 看。

- **蓝牙控制器一直没有地址**（实测）：开机日志里 `phone-btaddr: hci0: reading its configuration failed (17)` 和内核的 `Bluetooth: hci0: QCA setup on UART is completed` 在同一秒，`phone-qcom-btaddr.service` 失败后没有谁再试，控制器一直没配置好，BlueZ 没有适配器；「飞行模式」（`bt is on: false`）、「蓝牙搜索跟着页面」（`配对新设备` 不出现）因此失败。**原因**（日志和内核的管理接口对得上）：hci0 一出现服务就起了，那时 WCN3990 的固件还在经 UART 下载；控制器设好以前内核对它的管理命令一律答 17（`MGMT_STATUS_INVALID_INDEX`），程序一收到就退出。**改法**：`phone-btaddr` 等控制器设好（订阅内核的控制器通告，没有通告就每秒再读一次，最多 `--wait 60` 秒）再设地址，地址照旧从序列号算；kario-bsp 的 `tests/btaddr-test.py` 用一对套接字扮内核测，旧代码报的正是 `failed (17)`。
- **要虚拟对端的蓝牙用例**（实测）：「换机（模拟器，蓝牙）」（`0 Bluetooth adapters, need two`）、「蓝牙传文件和电话本」「通讯录：蓝牙收名片」（`通过蓝牙给你发来` 不出现）。**原因**：它们的对端是 btvirt 的虚拟控制器，只有 QEMU 的内核有 hci_vhci（`phone-radio-sim.cfg`）；虚拟控制器也只连得到别的虚拟控制器，够不着手机自己的射频，所以整机上本来就跑不了。**改法**：这几个用例和配对耳机的「Wi-Fi 和蓝牙」加了 `require-bt-peer`，手机的适配器是它自己的控制器、或者内核没有 hci_vhci 时跳过并写明原因；Shell 选手机的适配器时先选手机自己的控制器，虚拟的排在后面，自测的对端只能是虚拟控制器。
- **VPN 的两个设备用例**（实测）：「VPN 始终开启和按应用（设备）」（`write udp4 10.77.7.2:…->192.0.2.1:9: network is unreachable`）、「VPN 屏蔽未使用 VPN 的连接（设备）」（`dial udp4 192.0.2.1:9: network is unreachable`）；同一轮里要移动网络出口的用例都跳过了，写着 `no route for the packets to 192.0.2.1:9`。**原因**（推断：日志和代码对得上，路由表没有记下）：自测的 Shell 用模拟基带，它管基带网卡的代码一起来就接管了 `/run/systemd/network` 里所有 `10-kario-cell-*.network`，也包括手机自己的 Shell 给 `qmapmux0.0` 写的那个（开机日志里 networkd 正是照它配的网卡），又因为模拟基带报的是 `simwwan0`，把 `qmapmux0.0` 当成旧网卡拿下（`Unmanaged`、清地址、关网卡），默认路由跟着没了。不走隧道的包带着隧道的标记、只查主表，主表没有默认路由就是 network unreachable；分隧道时 `connect` 就过不去，轮不到防火墙报 EPERM。`vpn` 包的 `TestMarkedPacketsNeedTheMainTablesRoute` 在网络命名空间里复现了这个路由（`unshare -rn`）。**改法**：模拟基带的 Shell 只接管模拟网卡的文件；这两个用例加了 `require-direct-route`，隧道外没有路由（没有 Wi-Fi、也没有移动数据）时跳过并写明原因。
- **跑完还留着 `kario-vpn` 网卡**（实测）：VPN 用例失败后手机从用例开始前的状态重来，新的 Shell 没有生效的配置，就不管还起着的隧道，全隧道的策略路由把后面用例的包都送进那条死隧道；自测以后手机自己的 Shell 也一样。**改法**：Shell 起来时没有生效的配置、却有隧道（网卡、networkd 的文件或那两条策略路由）在，就拆掉。
- **「设置：撤销权限后能力调用被拒绝」**（实测）：`wait 无法通话` 没等到。**原因**（从日志确认，和基带、时序无关）：前一个用例失败，手机重来，聊天示例新起来停在会话列表，列表上 F2 是「发起聊天」；只有在会话里 F2 才是视频通话，摄像头被拒才有「无法通话」。QEMU 和开发机上前面的用例都通过，聊天示例一直停在张三的会话里。**改法**：用例自己进张三的会话（停在会话里时先返回列表）再按 F2，单独跑也能过。
- **「挂起：息屏后没事可做就整机挂起」**（实测）：`slept 0 times, not 1 (awake: )`，`setup` 也提示过它跑不过。**原因**：bring-up 镜像的 `phone-bringup-awake` 持着唤醒锁 `phone-bringup`，内核不挂起，读 `wakeup_count` 也一直等；Shell 还是去睡，卡在读计数上，不说为什么醒着。**改法**：别人持着唤醒锁（`/sys/power/wake_lock`）时 Shell 不去睡，醒着的原因写成 `wake lock phone-bringup`；这个用例加了 `require-sleep`，这时跳过，写明 `systemctl stop phone-bringup-awake` 能让手机睡。

### 16.11 第二次整机（2026-11-25，`86fae7a`，报告 006）：充电、Shell 停住、按住电源键

同一份报告里的这三件事；手机插着 SIM 卡，持着 bring-up 唤醒锁（一直没挂起过，`suspend_stats` 的 `success=0`）。

- **充满以后拔插充电器屏幕不亮**（实测）：充电器驱动看到了（手机上每 0.5 秒采一次：`pmi8998-charger` 的 `online` 1→0→1，它的 `status` 跟着是 `Full`、`Discharging`、`Not charging`），电量计 bq27411 一直报 `Full`；`bl_power` 一直是 4，没有提示，日志里没有 `screen on (charger)`。**原因**（读代码查出，单元测试复现）：`hal/power` 把电池的 `status` 是 `Charging` 或 `Full` 都算插着电，bq27411 在 100% 拔掉电源以后照样报 `Full`，Shell 眼里一直插着电，插回去也不算「插上」。息屏时的例行检查每 5 秒查一次，手机又没睡，拔插是看得见的：挂起不是原因。**已修**（**未上真机**）：看充电器的 `online`，电池的 `status` 只在没有充电器报 `online` 时看、只认 `Charging`；内核的 power_supply uevent 让 Shell 马上查（以前息屏时最多晚 5 秒）；提示等认出充电器再出（[28](28-battery.md) §1）。挂起时插充电器能不能叫醒：这个内核（sdm845-7.1-rc1）的充电器驱动把插线中断 `usb-plugin` 设成唤醒中断（读的内核源码，推断）；那次的 facts 只列按键的唤醒源，没看到，facts 现在列出每个唤醒源，下一轮照 [47](47-6t-checklist-part1.md) §14.10 试。
- **Shell 停住一次**（实测，08:37）：屏幕亮着，电源键不能熄屏，系统活着（SSH 通，logind 照记 `Power key pressed short.`）；`/run/phone/shell.log` 最后一行是 `08:37:03 screen on (key)`，之后什么都没写，30 秒的超时也没熄屏；phone-shell（728）和两个渲染器都在，phone-shell 和面板渲染器（764）的主线程在 `futex_do_wait`，另一个渲染器（770，输入助手）在 `poll`，`bl_power` 是 0，dmesg 没有错；`systemctl restart phone-display` 恢复了。**原因**（推断，单元测试复现）：
  - phone-shell 的 fd 10 开着 `pmi8998-charger/usb_type`，08:40 抓的时候还开着。Shell 读它只是打开、读、关上（`hal/power` 的 `os.ReadFile`），开着就是这个读没返回。
  - 这个内核的充电器驱动在认出充电器以前对 `usb_type` 答 `EAGAIN`（`smb_apsd_get_charger_type` 的 `Apsd not ready`，插上以后的几百毫秒到一两秒）；内核的 sysfs 不为 `EAGAIN` 记日志，所以 dmesg 是干净的。
  - Go 打开文件时把 epoll 收的文件设成非阻塞、挂到自己的轮询器上，sysfs 的属性 epoll 也收（构建机上用 strace 看到 `EPOLL_CTL_ADD` 成功）；读到 `EAGAIN`，Go 就等这个文件「可读」，sysfs 的属性从不通知，goroutine 一直停着。Go 程序这时的样子就是主线程在 `futex_do_wait`、内核里什么错都没有。
  - Shell 只有一个循环，画帧和例行检查都在里面读电源（状态栏的电池、`checkScreen`、低电量时减弱动效），所以按键、超时、日志一起停了；渲染器那边没事，它的主线程在等消息（`futex_do_wait` 是它空闲时的样子）。那几分钟用户在做插拔线的关机试验（报告 §4.8），亮屏时正碰上认充电器那一会儿是说得通的（插拔的时刻没有记）。
  - 电源键修正以后的 `b67dbc4` 这条路没变，同样会停：同一个单元测试在 `86fae7a` 和 `b67dbc4` 上都卡住（「the loop is stuck reading usb_type」），在这棵树上通过。

  **已修**（**未上真机**）：`hal/` 读写设备属性不经 Go 的文件对象（`hal.ReadAttr`、`hal.WriteAttr`，直接系统调用），`EAGAIN` 马上返回，`usb_type` 读不出时算「正在认」；设备暂时不让挂起、`/sys/power/state` 答 `EAGAIN` 时，挂起的 goroutine 也不再一直等。加了循环的看门狗（5 秒没转就记一行，写明停在哪）和电源键一到就记的一行（[28](28-battery.md) §7）。Shell 往渲染器写不会这样停：渲染器有一个线程一直读它的输入，排进不限长的队列，主线程卡住时也照读。
- **按住电源键不放会重启**（实测，用户看到的，按了多久没记）：长按出电源菜单（菜单里的项目当时用按键选不了，另行修），再按着不放手机重启（`journalctl --list-boots`：上一次最后一条 08:35:45，这一次最早一条 08:35:46）。**原因**（推断）：PMIC 的 KPDPWR S2 复位，时间是引导程序设的；Kario 这边没有这样重启的路（[28](28-battery.md) §7）。两次启动「只差 1 秒」量不出按了多久：上一次的最后一条只是最后一条日志（logind 按下时就记 `Power key pressed short.`，不记按了多久），不是复位的时刻；从复位到 journald 起来要过 ABL、内核、initramfs，开机最早的日志时间在 phone-clock 设好时钟以前不对（这次报告附的开机日志开头是 `Mar 13`）。不改：手机卡死时靠它重启，Android 也是。下一轮照 [47](47-6t-checklist-part1.md) §14.10 量时间、读 PMIC 的设置。

### 16.12 一夜没电（报告 007，2026-11-26）：bring-up 的唤醒锁和整条睡眠路径

`48026c7` 的整机镜像，用户息屏放了一夜，早上电池没电了。

- **原因**（读镜像的单元和 Shell 的代码查出，和报告的日志对得上）：bring-up 的 `phone-bringup-awake` 是个 oneshot，开机就 `echo phone-bringup > /sys/power/wake_lock`（开机日志里的 `Bring-up: keep the phone out of suspend …`），不带超时、谁也不放，内核一直不挂起；Shell 见别人持着唤醒锁就不去睡（§16.10 的改法），醒着的原因只记在内存里。报告的 Shell 日志里只有开机时的 `sleep: mem after 30s with the screen off`，之后一行 `sleep:` 也没有。屏幕关着，CPU、Wi-Fi、基带照常跑一整夜。
- **改法**（2026-11-26，**未上真机**）：
  - `phone-bringup-awake` 改成一个一直跑的小脚本（`/usr/libexec/phone-bringup/awake`）：只在电脑配置了 bring-up 的 USB 设备时持锁：`kario-bringup/UDC` 绑的控制器，它的 `/sys/class/udc/<udc>/state` 是 `configured`；电脑把链路挂起时是 `suspended`，线插着、还供着电就也持着。拔掉线、只插充电器（`powered`、`default`，没有电脑来配置）、或者 USB 那个 power_supply 的 `online` 是 0（控制器没有 VBUS 检测时拔线以后可能还停在 `configured`）都放开。电池供电时从不持锁。
  - 锁带 6 秒超时、每 2 秒续一次：脚本死了（哪怕是 `kill -9`）锁自己过期；`systemctl stop` 时放开（`ExecStopPost`）。
  - 每 2 秒读一次这两个属性，不用 udev：UDC 的 `state` 变化只有 `sysfs_notify`，没有 uevent（内核的 `usb_gadget_set_state`），udev 看不到它；读一次只是两个 sysfs 属性，不碰 USB 本身，2 秒一次的开销小到量不出（**推断**）；挂起时它和别的进程一起冻住，不会叫醒手机，醒来以后 2 秒内跟上。电脑配置好到持锁最多晚 2 秒：Shell 要息屏 30 秒以上才睡，这 2 秒里正好要睡的话手机睡一次，像没有锁时一样，醒来电脑重新配置时再持（**推断**）。
  - 变一次记一行：`phone-bringup-awake: holding the wake lock phone-bringup: a computer has configured kario-bringup on a600000.usb`，或者 `… not holding the wake lock phone-bringup, the phone may sleep: …`；`awake check` 打出现在该不该持和原因，`$W facts` 的 `== sleep` 里也有这一行。
  - 套件照旧走 USB：连着就持锁，`wakeup_count` 读不出时照 §13.5 等 2 秒写 `<no answer in 2 s>`；「挂起」用例照旧跳过，`systemctl stop phone-bringup-awake` 以后能跑。
  - Shell 醒着的原因一变就记一行 `sleep: awake (…)`（屏幕亮着、刚熄屏、刚醒、马上有事这几种几秒内自己过去的不记），一夜的日志说得出它为什么没睡；报告 007 那样会是 `sleep: awake (wake lock phone-bringup)`。
  - 测试：`yocto/bringup-awake-test.py`（假的 sysfs：UDC 的状态、充电器的 `online`、`wake_lock`、`wake_unlock`；旧单元在这里失败），`shell` 的 `TestForeignWakeLockKeepsThePhoneUp`（旧代码不记这一行，失败）。`bitbake phone-bringup phone-qcom` 在 fajita 的构建目录里构建过，包里是新的脚本、单元和填好基带名字的 udev 规则。
- **Shell 什么时候去睡**（`shell/sleep.go`，[28](28-battery.md) §5）：每次例行检查（息屏时每 5 秒）看一遍：屏幕关了 30 秒以上、醒来 10 秒以上；没有通话或来电响铃、没有放音、没在安装更新、没在同步通讯录、没在备份或恢复、信任的电脑没连着 Shell 自己的 USB（bring-up 镜像里控制器归 bring-up，这一条不起作用）、没有 NFC 读卡器、没有被推送或任务叫醒还在跑的应用；下一件事（闹钟、定时通知、任务截止、最迟 15 分钟一次的例行唤醒）在 13 秒以后；别人没持唤醒锁。然后读 `wakeup_count`、再查一遍、写回计数、把 RTC 闹钟设在下一件事前 3 秒、写 `/sys/power/state`。计数写不回去或内核中途放弃（`EBUSY`）时记 `sleep: suspend aborted by a wake-up event`，2026-11-26 起括号里写着哪些唤醒源报了事件。Shell 自己写 `/sys/power/state`，logind 不知道这次挂起，ModemManager 也就不在挂起前关基带（**推断**），来电才叫得醒它。
- **6T 的唤醒源**（读 `sdm845-7.1-rc1` 的内核源码和设备树，**推断**，照 [47](47-6t-checklist-part1.md) §14.19 核对）：

| 唤醒源 | 怎么叫醒 | 默认 |
|---|---|---|
| 电源键 `pm8941_pwrkey` | 唤醒中断（`enable_irq_wake`）；只看到松开时驱动补报一次按下 | 开（2026-11-24 实测叫得醒，§16.9） |
| 音量键、霍尔传感器（`gpio-keys`） | 设备树的 `wakeup-source` | 开；打开保护套亮不亮屏**未上真机** |
| 充电器插线 `usb-plugin` | 唤醒中断（`devm_pm_set_wake_irq`） | 开 |
| RTC 闹钟（`rtc-pm8xxx`）、`alarmtimer` | 唤醒中断 | 开（2026-11-22 实测叫得醒，§16.4） |
| IPA（移动数据的包） | 唤醒中断 | 开 |
| 基带：QRTR 走的 GLINK `IPCRTR` 通道（来电、短信、QMI 的通告） | GLINK 给每个通道 `device_set_wakeup_capable`，但不打开 | **关**：睡着时来电、短信要等下一次 RTC 唤醒（最迟 15 分钟）；2026-11-26 加了 udev 规则打开基带的这一个（下面） |
| ADSP（`qcom_q6v5_pas`，不是基带；CDSP 不启动，[45](45-6t-checklist.md) §14.147） | `device_init_wakeup` | 开 |
| USB 控制器、触摸屏、Wi-Fi | 不是唤醒源（§16.4） | — |

  - 基带的通道在 `/sys/bus/rpmsg/devices/4080000.remoteproc:glink-edge.IPCRTR.-1.-1/power/wakeup`；新包 `phone-qcom-wake`（`60-phone-qcom-wake.rules`，6T 的机器文件带上它）在通道出现时写 `enabled`。通道能叫醒以后，GLINK 收到基带的消息时就报一次唤醒事件（读的 `qcom_glink_native.c`，**推断**）；醒来以后 Shell 照来电、新短信亮屏。代价：基带的每条 QMI 通告（信号、注册状态）也会叫醒手机，一夜叫醒几次要量（[47](47-6t-checklist-part1.md) §14.19 第 2 项）；每条完整的消息都算，连 AP 自己发的请求的回复也算，挂起途中来一条就打断挂起（§16.17）。
  - Shell 醒来写 `sleep: woke after …s (irq N; wake-up sources …)`：除了 `pm_wakeup_irq`，2026-11-26 起还写挂起期间 `wakeup_count` 涨了的唤醒源（`/sys/class/wakeup/wakeup*/`），分得出闹钟、基带的通道和充电器（`hal/pm` 的 `TestWokenByNamesTheWakeUpSources`，旧代码失败；**未上真机**）。
- **挂起以后显示没回来**（§16.5，2026-11-22）：那是在 Nura 上，Kario 的整机以前；面板是怎么关、怎么开的没有记下（**推断**：内核自己在挂起、恢复时关开，恢复时 DSI 没起来），手动再做一次模式设置（`fb0/blank=0`）就好了。Kario 的 Shell 挂起前总是先关面板（屏幕灭了 30 秒才睡），醒来亮屏时渲染器做一次完整的模式设置（`phone-paint` 的 `power(on)`），就是那次手动做的那一步；2026-11-24 第一次整机上电源键叫醒以后屏幕亮了（§16.9），只看过这一次。还会出事的一种：面板上了电，500 ms 内没有一次翻页完成（渲染器的 `but no page flip completed in 500 ms after the panel came on`，指令模式的 DSI 面板没起来就是这样）。以前 Shell 只记下这句，背光照亮、屏是黑的；2026-11-26 起 Shell 碰到它就把面板关掉再开一次（只一次，背光等第二次开好再亮，日志 `panel: on …; turning it off and on again`；`TestPanelOnWithAWarningOffAndOnAgain`，旧代码失败；**未上真机**）。
- **按电源键到亮屏约 10 秒**（§16.9）：那次量的是按下到 USB 和 SSH 回来，不是到屏幕亮，而且是控制台里 `echo mem`，不是 Shell 让它睡的。USB 回来要过：控制器重新上电，电脑重新枚举（一两秒），电脑那头重新 DHCP（NetworkManager 常要几秒），SSH 重连。屏幕要过：内核恢复各设备（UFS、DSI、GPU……，`pm_print_times` 会一个个写用了多久），渲染器读到电源键（日志 `power key: from the renderer`），Shell 让面板开（`panel: on in N ms`；报告 007 里插充电器亮屏时面板是 188 ms），然后背光亮。内核恢复里会凑出 10 秒的只有一处像：DRM 等 `flip_done` 的超时正好 10 秒（`flip_done timed out`，§16.5 那种显示链路的问题）。所以先量（[47](47-6t-checklist-part1.md) §14.19 第 4 项），没量到以前不改。能缩短的：电脑那头给 USB 网卡设静态地址（`172.16.42.2/24`，§7），省掉 DHCP，只影响测试；内核里慢的设备照 `pm_print_times` 找；真是 `flip_done` 的 10 秒，那是显示链路没起来，要修的是它，不是等的时间。

### 16.13 开机时屏幕上是内核日志（2026-11-26，报告 007）

- **现象**（实测，报告 007 的照片和 `fajita-boot-1.log`）：从引导程序的画面以后到 Shell 出来，屏幕上滚着内核和 systemd 的输出，左上角一个闪动的光标。用户的手机不该这样。
- **原因**：命令行里的 `console=tty0`（§4），加上内核的 fbcon 一有帧缓冲就接管：0.214 s 接管引导程序留下的 simplefb（`Console: switching to colour frame buffer device 135x146`），5.99 s 再接管 msm 的 `msmdrmfb`，之后内核和 systemd 往 tty0 写的都画在面板上。
- **改法**（**未上真机**）：
  - 默认的命令行不再有 `console=tty0`，改加 `vt.global_cursor_default=0`（不画光标）。机器文件里的 `PHONE_BOOT_LOG ??= "0"`；`KASEXTRA=yocto/kas/boot-log.yml` 设成 1，命令行就是原来的 `console=tty0`（§4）。启动镜像和 A/B 布局的 `abboot` 用同一个开关。串口的 `console=ttyMSM0`、pstore、journal 不变，`quiet` 没有加：日志一行不少，只是不画在屏幕上。
  - 内核加 `CONFIG_FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER=y`（`phone-console.cfg`，所有用 `phone-kernel.inc`、有 fbcon 的内核）：没有 `console=tty0` 时 tty1 照样是 VT，systemd 的 vconsole-setup 往上写转义序列，不开这个 fbcon 照样接管、把屏幕刷黑；开了以后 fbcon 等到真有字要画才接管，没人往 tty1 写字（getty@tty1 和 phone-display 互斥，渲染器直接用 DRM），就一直不接管。内核配置里有 fbcon 而没有这一项，构建就失败（`phone-kernel.inc` 的内核契约检查 `do_phone_kernel_contract`，[24](24-sku-framework.md) §8.10.2）。
  - 2026-11-26 构建过（`linux-sdm845`、`phone-fw`、`phone-qcom`，没刷机）：内核的 `.config` 里有 `CONFIG_FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER=y`，`boot-oneplus-fajita.img` 的命令行读出来是 `root=PARTLABEL=userdata console=ttyMSM0,115200 phone.gui=1 vt.global_cursor_default=0`；`yocto/boot-console-test.py` 在构建机上查两种布局、开关 `PHONE_BOOT_LOG` 的命令行。
  - 别的机器：QEMU 的命令行由 runqemu 照 `SERIAL_CONSOLES` 拼（`console=ttyAMA0 console=hvc0`），本来就没有 `console=tty0`；`kario-qcom` 的机器文件不写命令行。两者的内核（linux-yocto，也用 `phone-kernel.inc`）同样带上 `DEFERRED_TAKEOVER`，virtio-gpu 上渲染器起来以前也不再有 fbcon 的空控制台和光标。
- **测量**（`fajita-boot-1.log`，内核时间）：simplefb 0.21 s；msm 接手显示 5.75 s（`switching to colour dummy device`）；initramfs 7.12 s 切到 `/sbin/init`；`Reached target Basic System` 约 11 s（这一行只记到秒）；`phone-display` 15.7 s 才起（`Startup finished … = 15.659s`）；`PHONE-GUI-READY` 约 17.3 s（GPU 固件 17.21 s 加载，之后才是第一帧）。改了以后引导程序的画面留到 5.75 s，**从 5.75 s 到第一帧约 11.5 s 屏幕上没有 Kario 的东西**；这段时间面板是黑的、停在最后一幅还是花屏，要看面板驱动探测时有没有复位面板，只有手机上看得到（[47](47-6t-checklist-part1.md) §14.2「开机画面」）。
- **黑的那 11.5 秒大半是用户空间的顺序**：`phone-display.service` 排在 `phone-telephonyd.service` 后面，telephonyd 又等基带那一串（`phone-qcom-uim` 15:35:16 才结束，紧接着 telephonyd、Shell 同一秒起来）。basic.target 到 Shell 起来有 5 秒。
- **要不要在 phone-initramfs 里画一个静态的标志**：现在不做。能盖住的是 6.75 s（initramfs 起来）到第一帧，约 10.5 s；但是：
  - initramfs 里只有 busybox，要另写一个静态链接的小程序。它不能当 DRM 主控一直开着卡（程序一退出，它的帧缓冲被删掉，CRTC 关掉，又黑了；要留着就得像 plymouth 那样跨过 `switch_root` 活到渲染器接手）；能用的办法是往 `msmdrmfb` 写图、再用 `FBIOPUT_VSCREENINFO` 让内核的 fbdev 做一次模式设置，图留在 fbdev 的帧缓冲上，渲染器第一次模式设置时换掉。
  - 这一次模式设置就是以前 fbcon 在 5.99 s 做的那次，6T 的命令模式面板开机时报过 DSI 的锁相环锁不上（`DSI PLL(0) lock failed`，§16.5、§16.9），多一个开屏的时刻多一份风险；开机日志模式下它还要和 fbcon 抢屏。
  - 标志和 Shell 开机动画的第一帧要对齐，否则 17 秒时跳一下。
  - 先挪顺序更值：让 `phone-display` 不等 telephonyd（Shell 本来就要能在 telephonyd 晚到、重启时工作），开机动画能早约 5 秒出来，剩下的黑屏约 5 秒，再看要不要标志。标志没做。
- **报告 008、009 的测量**（四次开机的 journal：008 test、008 trial、009 test、009 gpu，内核时间由 `Startup finished` 推）：加了 `phone-qcom-pdc` 以后黑屏从 11.5 秒变成约 30 秒。四次几乎一样：`/sbin/init` 6.4–6.8 s，`Basic System` 约 12.3 s，`phone-qcom-uim` 约 17 s 结束，`phone-qcom-pdc` 接着跑 18–19 秒（009 test 上的结论是 `the modem reports no home network of a SIM on qrtr://0: nothing to do`：基带那时还没注册，它每 2 秒问一次、问 10 次），然后 ModemManager、telephonyd、Shell 同一秒起来（`Startup finished … = 35.2–35.6 s`），`PHONE-GUI-READY` 约 36–37 s。Shell 从启动到第一帧约 1 秒。四次里两次用户在黑屏时按了电源键（logind 的 `Power key pressed short`），以为没开机。基带那一串还可能更久：uim 最多问 60 秒，pdc 的 `TimeoutStartSec=240`，都排在 Shell 前面时，基带不答就是几分钟的黑屏。
- **改了**（2026-11-29，**未上真机**）：`phone-display.service` 去掉 `After=phone-telephonyd.service`，`Wants=` 留着（还是开机就拉起 telephonyd）。Shell 只排在套接字、pushd、iwd、bluetooth 这些后面，009 上它们 12–13 s 都起来了。Shell 没有 telephonyd 时状态栏写「无服务」，每 0.5 秒连一次它的套接字，连上了状态栏换成运营商和信号；锁屏键盘拨紧急号码这时提示「无法拨打 112：没有电话服务」，不会卡住（`shell` 的 `TestTelephonydAfterTheShell`）。`scripts/yocto-check.py` 查：在屏幕上跑 `phone-shell --gui` 的 unit 不能 `After=` telephonyd、smsd、ModemManager、q6voiced、81voltd、rmtfs、tqftpserv、`phone-qcom-*`（`yocto_check_test.py` 的 `ShellUnitModemWaits`，旧的 unit 上失败）。推算（**未验证**）：Shell 约 13 s 起，第一帧约 14–15 s，开机动画后的待机界面约 16 s；黑屏从约 30 秒减到约 8–9 秒（5.85 s 显示驱动接手到第一帧）；电话还是约 35 s 才有（状态栏先是约 20 秒的「无服务」）。关机时 Shell 和 telephonyd 不再按先后停，Shell 停时 telephonyd 可能已经走了，Shell 只是看到「无服务」。
- **改了，第二步**（2026-11-29，**未上真机**）：屏幕不会一直黑，开机不为电话多等。
  - 渲染器没了：渲染器退出时 Shell 再起它一次；以前再起也起不来时，Shell 写 `PHONE-GUI-EXIT` 以后以 0 退出，`Restart=on-failure` 不重启它，屏幕黑到手机重启。现在 Shell 以失败退出，systemd 重启它，它再起一个渲染器（`programs/shellcmd` 的 `TestRendererGoneForGoodFailsTheShell`：假的渲染器握手一次就退出，再起时也退出；旧代码上 Shell 以 0 退出，测试失败）。2026-12-14 起再起不来时隔一会儿接着试，没有渲染器满 5 分钟才以失败退出，有 fd 存储时不结束应用、留给下一个 Shell（[23](23-renderer-protocol.md) §1，**未上真机**）。
  - 不放弃：systemd 默认 10 秒里失败 5 次就不再启动一个服务（`start-limit-hit`；套接字激活的连套接字一起关），要等手机重启。`phone-display` 和它要的服务（keystored、imed、audiod、mediad、pushd、chatsrv、storesrv、smsd；telephonyd 本来就是）改成 `StartLimitIntervalSec=0`。一直失败的 Shell 重启的间隔从 1 秒加到 5 秒（`RestartSteps=3`、`RestartMaxDelaySec=5`，它启动一次要一秒的 CPU）；它要的服务失败 1 秒后重启（原来是默认的 0.1 秒，一起来就失败的会空转）。`scripts/yocto-check.py` 查：屏幕上的 Shell 的 unit 和它 `Wants=` 的层里的服务（套接字换成它的服务）都不放弃、有 `Restart=`、`RestartSec` 至少 1 秒（`yocto_check_test.py` 的 `ScreenUnitsGivenUp`，旧的层上 14 处不对）。
  - smsd 不等 telephonyd：`phone-smsd.service` 去掉 `After=phone-telephonyd.service`。会话、拉黑名单是它自己的，telephonyd 晚了它每 0.5 秒连一次；它没确认的短信 telephonyd 留着，所以关机时两者不按先后停也不丢。第一步以后 Shell 约 13 s 就起，短信应用却要等 smsd 到约 35 s。`phone-display` 现在 `Wants=phone-smsd.service`（不 `After=`）；`yocto-check` 查 Shell 要的服务除了基带自己的都不 `After=` 基带那一串（同一个测试，旧的层上 smsd 不在 Shell 要的服务里）。推算（**未验证**）：smsd 约 12–13 s 起，原来约 35 s。
  - 基带起来以前打电话：telephonyd 在、基带还没有时（开机时 ModemManager 还没起来或还没认出基带），拨号和锁屏拨紧急号码以前屏上是 telephonyd 的英文原话（「紧急呼叫失败：ModemManager has no modem yet」），现在和没有 telephonyd 时一样是「无法拨打 112：没有电话服务」（`shell` 的 `TestDialBeforeTheModem`，旧代码上失败；`svc` 的 `TestTelephonydRefusals` 查这两句和 telephonyd 源码里的一样）。2026-12-05 起 telephonyd 不再拒绝这时拨的紧急号码，等基带来了就拨（[47](47-6t-checklist-part1.md) §14.26），锁屏上是通话界面「正在呼叫 112…」；「没有电话服务」只剩普通号码和没有 telephonyd 的时候。
  - `phone-qcom-pdc` 开机只问一次（kario-bsp 的补丁，2026-12-05 发布、kario 钉上，**未上真机**）：`pdc-select --tries 1`。四次开机里基带那时一次也没答过归属网络，原来问 10 次、每 2 秒一次，ModemManager 和电话因此晚 18 秒。开机时这张卡的运营商配置照旧不选（原来也是「没事做」）；以后插的卡由 phone-qcom-uim-watch 跑的 pdc-select 照旧问 10 次。kario-bsp 的 `tests/pdc-select-test.py` 多两项，旧脚本、旧 unit 上失败。推算（**未验证**）：ModemManager 约 18 s 起，原来约 35 s；电话早约 18 秒。kario-bsp `f18bc8c`（2026-12-05）起 kario 钉的提交里有它，017 及以前的镜像还是等 18 秒。
- **没改的**：开机时按 SIM 卡选运营商配置（基带没注册时不答归属网络；要从 SIM 卡经 UIM 读 IMSI，那样开机时第一次真的会激活配置、让基带重启，要先在手机上照 [47](47-6t-checklist-part1.md) §14.6「VoLTE」试过）；第一次开机（和恢复出厂设置以后）Shell 日志里装完应用到读 RTC 之间多 1.3–1.4 秒（再起时 0.01 秒），推测是 `shell/media.go` 的 `openMedia` 第一次放示例照片（解码、缩略图、一张一次 fsync），**未验证**，没改；q6voiced、81voltd 的顺序（不挡画面）；开机标志。
- **在手机上**（2026-11-29 以后构建的镜像）：
  1. `journalctl -b -o short-monotonic | grep -e 'Reached target Basic System' -e 'Started Phone shell' -e PHONE-GUI-READY -e 'Started Phone telephony' -e 'Finished Activate the modem' -e 'Startup finished'`：`Started Phone shell` 应该在 `Basic System` 后一两秒内、在 `Started Phone telephony` 之前；`PHONE-GUI-READY` 约 15 s。把这几行抄下来。
  2. 用秒表或录像：从按电源键到开机动画几秒、到待机界面几秒；状态栏先「无服务」，约 35 s 时换成运营商。黑屏时不要按电源键（会熄屏）。
  3. 基带不答时（模拟）：`mkdir -p /etc/systemd/system/phone-qcom-pdc.service.d && printf '[Service]\nExecStartPre=/bin/sleep 120\n' > /etc/systemd/system/phone-qcom-pdc.service.d/50-test.conf && reboot`。应该：开机动画和待机界面照第 2 步的时间出来，状态栏「无服务」约 2 分半，然后有信号；`systemctl status phone-display` 是 `active (running)`。试完一定删掉：`rm -r /etc/systemd/system/phone-qcom-pdc.service.d && systemctl daemon-reload`。
  4. 不要拨紧急号码；「没有电话服务」的提示由单元测试管。
  5. 不放弃（不在通话中做）：`systemctl show -P StartLimitIntervalSec phone-display phone-keystored phone-smsd`，三行都是 `0`。`for i in 1 2 3 4 5 6 7; do systemctl kill -s KILL phone-keystored; sleep 2; done; sleep 3; systemctl is-active phone-keystored.socket`：`active`（原来几次以后是 `failed`，`start-limit-hit`）；锁屏，用 PIN 解得开。`for i in 1 2 3 4 5 6 7 8; do systemctl kill -s KILL phone-display; sleep 2; done`：屏幕多半黑着，最后一次以后 10 秒内回到待机界面，`systemctl is-active phone-display` 是 `active`，`journalctl -b -u phone-display | grep -c start-limit` 是 `0`。渲染器再起也起不来的路径由单元测试管。
  6. smsd 早起：`journalctl -b -o short-monotonic | grep -e 'Started Phone messages' -e 'Started Phone telephony'`：`Phone messages` 在 `Basic System` 后一两秒、`Phone telephony` 之前。开机动画一过就打开短信，会话列表在。
  7. kario-bsp 打了补丁的镜像：`journalctl -b -u phone-qcom-pdc --no-pager` 里 pdc-select 只有一行结论（`… no home network … nothing to do`，或者选了配置），`systemd-analyze blame | grep phone-qcom-pdc` 约 1 秒以内（原来 18 秒）；第 1 步的 `Started Phone telephony` 约 18–20 s。
  - 记到：本节的数字（改前约 36–37 s，改后多少；第 6、7 步的时间），[47](47-6t-checklist-part1.md) §14.2「开机画面」那一步。

### 16.14 插着线关机，起来的是整个系统（2026-11-27，报告 008）

- **现象**（实测，报告 008 的 journal）：插着线在电源菜单里点「关机」：打开菜单、电源键松开以后约 4 秒，上一次启动走的是 `systemd-reboot.service`（`Reached target System Reboot`），不是关机；起来的是整个系统（Shell 和画面都起来了），不是关机充电。再打开电源菜单关机，这次走了 `systemd-poweroff.service`；充电器把手机开起来，命令行里有两个 mode：前面 `androidboot.mode=charger`，后面 `androidboot.mode=normal`，生成器取最后一个，又进了整个系统，充电画面一直没出来。用户看到的是「关机要很久」「没有充电画面」。
- **命令行**：ABL 在充电器开机时照样写 `androidboot.mode=charger`（§16.9 那次只看到它一个），这次后面多了一个 `androidboot.mode=normal`；为什么有时多一个**不知道**（ABL 的源码不在手边）。**改了**：生成器只要命令行里有 `androidboot.mode=charger` 就进关机充电，前后有别的 `androidboot.mode=` 都一样；`systemd.unit=` 仍然优先（[28](28-battery.md) §10，`yocto/charger-generator-test.py` 有报告 008 那样的命令行，旧的生成器在它上面失败；**未上真机**）。
- **关机变成重启**：Kario 里没有把关机改成重启的地方（「关机」一项只调 `systemctl poweroff`）；Shell 的 `power: …` 一行只写在 `/run`，看不出选了哪一项。推断（**未验证**）是手指点到了「关机」下面紧挨着的「重启」：6T 上菜单一行约 5 mm 高。**改了**：点屏幕选「关机」「重启」要再确认一次，这一行进 journal（[28](28-battery.md) §7、§10）。下一轮照 [47](47-6t-checklist-part1.md) §14.10「关机充电」第 8 步取证；要是那时记的是 `power: poweroff`、上一次启动却还是 `systemd-reboot`，就不是点错，要接着查关机的那一段。
- 这几处改动都不在 OnePlus 6T 的板级文件里（`recipes-bsp`、fajita 的机器和内核文件、`phone-fajita*.yml` 都没动）：生成器在 phone-fw，触屏的确认在 Shell。

### 16.15 关机充电时第一次按住不开机（2026-11-28，报告 009）

- **现象**（用户实测，报告 009 §2.5）：插着线关机，进了充电画面；第一次长按电源键不开机，屏幕一直黑；第二次长按才开机。那次启动的 journal 没取。
- **推断**（**未验证**）：充电画面熄屏 5 秒后手机挂起。叫醒它的那一下电源键，恢复以后渲染器才读到；渲染器的 2 秒从读到按下算，屏幕要等松开或按满 2 秒才亮。按住时什么都看不到，用户在「恢复的时间加 2 秒」之前松了手，就成了短按；这时手机醒着，第二次按住的 2 秒算满了。屏幕「一直黑」也可能有面板恢复后没起来的份：渲染器的回答带 `warn`，充电程序以前不看它，照样开背光。
- **改了**（[28](28-battery.md) §10「按住电源键开机」「面板开了却没起来」）：充电程序在 `keys` 里要 `power_down`，phone-paint 一读到按下就报，按住从内核记的按下算（事件的 `CLOCK_MONOTONIC` 时间戳），恢复的时间算在 2 秒里；Shell 不要，它的电源键照旧。一按下就亮屏，提示「继续按住，即可开机」，提示上面的进度条 2 秒填满；没到 2 秒松开不开机，亮 5 秒；亮着时短按（0.5 秒内松开）还是熄屏。阈值还是 2 秒，同 AOSP healthd 关机充电的 `POWER_ON_KEY_TIME`（也从按下算）；关着的 6T 开机要按多久**没量过**。面板开了带 `warn` 时关了再开一次，同 Shell。QEMU 的充电测试（`charger-test.sh`）多了 `hold-down` 一项。单元测试 ✓（Go、Rust），QEMU 上 `hold-down` ✓（2026-11-29），其余 QEMU **未验证**，**未上真机**；下一轮照 [47](47-6t-checklist-part1.md) §14.10「关机充电」第 9 步取证。充电程序起来后的第一下键起初还是老样子（phone-paint 开始等键时取设置，`keys` 在它等着时才到；d107 的 QEMU 充电测试第二次启动的 `hold-down` 因此失败），而第 9 步插着线关机后的第一次按住正是这一下，2026-11-28 改成读到事件以后才取设置，**未上真机**。
- 这几处改动都不在 OnePlus 6T 的板级文件里（`recipes-bsp`、fajita 的机器和内核文件、`phone-fajita*.yml` 都没动）：改的是 phone-charger、phone-paint 和 QEMU 的充电测试。

### 16.16 一夜掉了 87 %（机主，镜像 008，2026-11-28）：查了什么、和 postmarketOS 比、能做到多少

- **现象**（机主说的）：008 的整机镜像，息屏放一夜，100 % 到 13 %；007 那一夜没电了（bring-up 的唤醒锁，§16.12）。安卓手机一夜掉 5 % 左右。目标：日常镜像一夜掉几个百分点。那一夜没有日志，报告 009 里也没有一夜的测量；下面是读 Kario 的代码、内核和 ModemManager 的源码、比公开的数字得出的，**都没在 6T 上量过**。先照 [47](47-6t-checklist-part1.md) §14.19 第 2 项量一夜，再照量出来的改。
- **数一数**（**估计**）：电量计报的满电 2735 mAh（报告 009 的 `facts.txt`，`charge_full`），87 % 约 2.4 Ah；一夜按 8–9 小时算，平均 265–300 mA。postmarketOS 在 sdm845 主线上量的：挂起时约 50 mA，醒着熄屏、什么都不跑 110–120 mA（下面的表）。就算一夜都醒着熄屏，也只要约 1 Ah（35 %）。所以那一夜的手机大部分时间没睡，而且醒着时还在忙（CPU 或射频）。对得上的几种在下面「可能的大头」。
- **2026-11-28 改了的**（Kario 自己的，**未上真机**）：
  - 电量日志和 `phone-powerlog report`（[28](28-battery.md) §5.1）：一夜以后说得出睡了多久、谁叫醒的、睡着和醒着各几 mA；测试镜像、日常镜像都有，`$W power-report`、错误报告里都有表。内核加 `CONFIG_QCOM_STATS=m`（`phone-qcom.cfg`），表里有 SoC 睡没睡到底。
  - 一次挂起失败不再关掉这次开机的睡眠，30 秒以后再试，最长 15 分钟一次（[28](28-battery.md) §3 表后）。以前一个驱动挂起超时一次（主线 sdm845 上 UFS、DSI 这些出过错，下面的修补集），Shell 就整夜不睡，熄屏醒着一整夜。
  - 推送连接两端不开 TCP keep-alive（[21](21-push.md) §4.3）：日常镜像的网关在手机上（`127.0.0.1:8790`），不经射频，影响的是云端网关的镜像：以前网关那端 15 秒一次探测，挂起的手机要么被叫醒、要么被断开。
- **读代码查过、不会叫醒挂起的手机的**：
  - Shell 的例行检查（息屏 5 秒一次：USB、电池、时钟、闹钟都在里面，读几个 sysfs 属性）和 Kario 所有 Go 程序的定时器都按单调时钟，挂起到空闲时停着，不叫醒手机；醒着时的开销量不出。`phone-bringup-awake` 每 2 秒读两个属性，挂起时冻住（§16.12）。
  - 定时叫醒手机的只有 Shell 的 RTC 闹钟：闹钟、定时通知、任务截止、最迟 15 分钟一次的维护唤醒。维护唤醒每小时 4 次，每次醒 10–15 秒：平均约 1 mA，一夜不到 0.5 %（**估计**）。代码里没有别的 `wakealarm`、`timerfd` 的闹钟时钟；镜像里没有 `WakeSystem=` 的 systemd 定时器；看门狗运行时由 PID 1 每 10 秒喂一次（`RuntimeWatchdogSec=30s`，2026-11-30；`RuntimeWatchdogPreSec=10s`，2026-12-04，以前 15 秒），只在醒着时：它等的是普通的超时，不是闹钟，不叫醒手机，挂起时驱动停下看门狗（[28](28-battery.md) §7）；关机、重启时是 `RebootWatchdogSec=30s`。
  - 面板和背光：熄屏时渲染器关掉 CRTC，面板驱动给面板和背光断电（`phone-paint` 的 `power(off)`）。触摸屏（Synaptics S3706B，`rmi4`，设备树里 `syna,nosleep-mode`）：不是唤醒源，系统挂起时 `rmi_i2c` 断它的电；醒着熄屏时渲染器开着输入设备，芯片还在扫（几 mA，只在醒着的那几秒里，**估计**，不改）。GPU：没有帧就运行时挂起（msm 的 GMU，**推断**；表里 `Power domains` 一节看得到）。
  - 内核：Kario 不用 `CONFIG_PM_AUTOSLEEP`，Shell 自己决定什么时候睡（读 `wakeup_count`、写回、写 `/sys/power/state`，§16.12）。6T 上 `mem` 就是挂起到空闲（Nura 上实测 `PM: suspend entry (s2idle)`，§16.4；主线 sdm845 没有 `deep`），省电全靠 CPU 最深的空闲状态加上 SoC 的 AOSS 睡眠、CX 塌缩，后者要下面的内核修补。
- **可能的大头**（**推断**，表里怎么看在 [47](47-6t-checklist-part1.md) §14.19 第 2 项）：
  1. **被叫醒得勤，每次又醒 10–15 秒**：Shell 每次醒来至少留 10 秒（`awakeAfterWake`，给唤醒带来的来电、短信、推送），再等下一次 5 秒的例行检查。基带通道能叫醒手机以后（§16.12），ModemManager 1.24 给基带开的每条 QMI 通告都叫醒它：信号每变 5 dB 一次（`NAS Config Signal Info v2` 的 RSSI、LTE、5G 的 delta 都是 5 dB；不支持 v2 的基带用 −100 到 −65 dBm 之间 10 个门限），服务系统和系统信息变了、网络拒绝、数据系统状态（读 `mm-broadband-modem-qmi.c` 的 `mm-1-24` 分支）；移动数据的包经 IPA 也叫醒它（IPA 的中断默认是唤醒源）。下面那份 6T 的修补集说「连着移动数据，基带每几秒叫醒一次手机」。ModemManager 只在 logind 发 `PrepareForSleep` 时才少报（1.24 起的 terse），Kario 的 Shell 自己写 `/sys/power/state`，logind 不知道，这些就一条不少。还有：WCN3990 的 Wi-Fi 固件跑在基带的 DSP 上，经 QMI 和主机说话（`wlanmdsp.mbn`），Wi-Fi 的一部分通告也可能算在基带通道的唤醒里。
     估算：一次唤醒多花约（醒着 115 mA − 睡着 50 mA）× 12 秒 ≈ 0.2 mAh，射频不算在内。每小时 30 次约 6 mAh，一夜约 2 %；每小时 120 次约 7 %；叫醒的间隔短过 12 秒左右，手机就根本睡不下去，一夜就是醒着熄屏的 1 Ah 加上射频一直在连接态，和 008 那一夜对得上。
     改法（**未做**，等量出来；表里基带每小时几十次以上才做）：
     - ModemManager 进 terse 不经 logind：上游 MR 1511（数据承载那部分）加一个让睡眠守护进程进出 terse 的口子（修补集里是 `SIGUSR1`/`SIGUSR2`），Shell 挂起前、亮屏时各发一次。Kario 的 `meta-phone` 本来就给 ModemManager 打补丁（`modemmanager_1.24.%.bbappend`），这是 Kario 自己的活。2026-11-28 做了（黑屏时就进，不等挂起，§16.17，**未上真机**）。
     - 或者 telephonyd 熄屏时经 ModemManager 的 `Modem.Signal.SetupThresholds` 把信号门限放宽（比如 15 dB），亮屏时改回（**推断**：它改的是同一个 `Config Signal Info`，没核对）。
     - Shell 被基带叫醒、又什么都没来时早点睡（比如 3 秒）：要先量出来电、短信从叫醒到 Shell 知道要几秒（[47](47-6t-checklist-part1.md) §14.19 第 3 项），否则会漏掉睡着时的来电。
  2. **Wi-Fi 每次挂起都断开，醒来重连**：主线 `net/wireless/sysfs.c` 的 `wiphy_suspend`，没有配 WoWLAN（或驱动不肯）时调 `cfg80211_leave_all`，断开连接，挂起到空闲也一样；ath10k 的 SNOC 驱动（WCN3990）只在设备 `device_may_wakeup` 时才肯配 WoW（`ath10k_snoc_hif_suspend`）。固件说支持 WoWLAN 时 ath10k 自己把设备设成能唤醒（`ath10k_wow_init` 的 `device_set_wakeup_capable`），用户空间配了 WoWLAN 的触发条件才打开（`ath10k_wow_op_set_wakeup`）；6T 的固件每次开机都说 `features wowlan`（报告 002 起的开机日志），可没有人配触发条件（iwd 不配，镜像里没有 `iw`），所以 Wi-Fi 一挂起就断（读源码；2026-11-28 以前这里写的「驱动自己从不把设备设成能唤醒」不对）。断开时 ath10k 经 QMI 关 Wi-Fi 固件，回复走基带的通道，挂起自己就被打断了（§16.17）。每次醒来 iwd 都要重新扫描、关联、握手、DHCP；推送走 Wi-Fi 时连接也跟着断、跟着重连（云端网关时还有一次 TLS 握手）；睡着时 Wi-Fi 上什么都收不到。估算：一次重连 2–5 秒，0.2–0.5 mAh，一夜 40 次 10–20 mAh，不到 1 %；大的是功能上的：Wi-Fi 上的推送要等醒来、重连完才到。表里 `wlan0` 的 `down over a suspend` 证实这一条。安卓靠 WoWLAN 一直连着；postmarketOS 那位 6T 用户是睡前关掉 Wi-Fi（它不关就常常叫醒手机）。改法：内核的活（下面）；或者睡着时关 Wi-Fi（推送改走移动数据），先不做。2026-11-29：不要内核的活，Shell 挂起前自己经 nl80211 配 WoWLAN（`disconnect`），睡着时连着（§16.17，**未上真机**）。
  3. **SoC 睡不到底**（内核的活）：主线 sdm845 挂起到空闲时 `qcom_stats` 的 `aosd`、`cxsd` 一直是 0：引导程序在 RPMh 上留下的总线投票（`ALC`、`SH4`）没人撤，AOSS 不肯给 SoC 断电；PMIC 仲裁器（电源键、RTC、充电器）的中断不经 PDC，深睡时晚几分钟才到；UFS、显示、相机的 CCI 在挂起时还留着时钟或 CX 的投票。Kario 的内核和 postmarketOS 用的是同一棵 sdm845-mainline，一样。这时一夜的底：50 mA × 8 小时 = 400 mAh，约 15 %（按 2735 mAh）。表里 `SoC low-power modes` 一节 `aosd`、`cxsd` 是 0 % 就是这一条。
  4. **相机的对焦马达一直上着电**：sdm845-mainline 里的 `lc898217xc` 驱动让两个对焦马达的电源（`main_cam_vaf`、`sub_cam_vaf`，2.8 V）一直开着，修补集量的是挂起时多约 30 mA。2026-11-29 查了 Kario 的内核（标签 `sdm845-7.1-rc1-r0`，读源码）：设备树里有这两个节点（`actuator@72`、`actuator@74`），Nura 的配置把驱动编成模块，所以 Kario 的镜像一直会探测它；这一版的驱动有运行时电源管理，探测完 1 秒后断电，只在有人打开它的子设备时上电，也就是 phone-camerad 开着后置摄像头时（[47](47-6t-checklist-part1.md) §14.35）。修补集说的一直开着，**推断**是没有这一层的那一版，没在手机上核对：表里 `Regulators on at the last suspend` 没有 `cam_vaf` 就是对的；有的话看是谁开着子设备（`fuser -v /dev/v4l-subdev*`）。
  5. **ModemManager 崩溃重启**（报告 009 §1，008-trial 上 `core-dump` 重启到 7 次）：每次重启重新探测基带、重新开通告，CPU 和 QMI 都忙。009 上没复现。[47](47-6t-checklist-part1.md) §14.19 第 2 项数日志里 ModemManager 的 `Scheduled restart job`（不数 `NRestarts`：ModemManager 占着总线名字一分钟后 telephonyd 就让它回到 0），表里 `Services by CPU time` 看 ModemManager。
  6. **蓝牙**：开着、连着设备时，内核每次挂起都断开所有蓝牙连接（`hci_suspend_sync`），醒来再连；WCN3990 的蓝牙每次启动以后开着芯片的调试日志，往主机送数据（修补集 22）。没连设备时代价小。表里看蓝牙的串口中断。
- **和 postmarketOS 比**（公开的数字，都是 sdm845 主线；一台手机、一个人量的居多，不是基准）：

  | 状态 | 电流 | 出处 |
  |---|---|---|
  | 主线挂起到空闲，没修 | 约 50 mA（同一台 6T 上安卓约 25 mA） | [6T 修补集](https://github.com/mojavemesa-lgtm/oneplus6t-pmos-fixes) 18 |
  | 打了 18 的 8 个内核补丁 | 约 26 mA 挂起；放兜里混着用平均 57 mA | 同上 |
  | 深睡修好以后，对焦马达不修 / 修了 | 55–64 mA / 约 25 mA | 同上 26 |
  | 撤掉 `ALC` 的投票（Wi-Fi 开着，推送待机） | 43.7 → 35.6 mA | [LKML RFC](https://lists.openwall.net/linux-kernel/2026/10/13/3454) |
  | 撤掉 `ALC` 的投票，一加 6 一夜 8.9 小时（2026-11-20 的 v2；起作用的是只醒着时的 (12, 0) 那一票） | 139 次挂起进了 CX 塌缩，共 7.6 小时；平均约 27 mA | [patchew v2](https://patchew.org/linux/20261120122152.198114-1-mick@yoxcu.de/) |
  | 一加 6 醒着熄屏、不挂起，Wi-Fi 和基带开着 | 110–120 mA；去掉 CCI 55–60 mA | [sdm845/linux #9](https://codeberg.org/sdm845/linux/issues/9) |
  | 安卓（同一类问题单里说的） | 10–25 mA | 同上两处 |

- **能做到多少**（**估计**，按 2735 mAh、一夜 8 小时）：

  | 条件 | 挂起时 | 一夜 |
  |---|---|---|
  | 现在的内核，Kario 这边干净（挂起九成五以上，基带叫醒得不勤） | 约 50 mA，加上醒着的 | 15–20 % |
  | 加上深睡的内核补丁和对焦马达的修 | 约 25 mA | 7–9 % |
  | 再加上基带 terse、Wi-Fi 的 WoWLAN 或睡着时关 Wi-Fi、蓝牙安静 | 15–20 mA | 5–6 %，安卓的水平 |

  所以「一夜几个百分点」**光靠 Kario 的用户空间做不到**：现在的内核下 Kario 能做的是让手机真的睡着（目标一夜 15–20 %），再往下要内核。
- **要内核、固件做的**（都在 kario-bsp 的 6T 内核和机器文件里，**未做**；Kario 这棵树改不了，要做的话写成 kario-bsp 的补丁，交给机主合进 kario-bsp）：
  - 修补集 18 的 8 个补丁（基于同一个 `sdm845-7.1-rc1` 标签）：设备树让 SPMI 仲裁器的中断走 PDC；`sdm845` interconnect 认下 `ALC`、`SH4` 两个 BCM、在 `sync_state` 时撤掉投票；`rpmh` 在 TX done 超时后接着等（不然深睡醒来后释放后使用）；UFS 只开 lane 时钟（上游 `f07317a8d57f`）、挂起时撤掉 OPP 投票；CCI 用 `pm_runtime_force_suspend/resume`（上游 `b08c9857aa1f`）；DSI、DPU 不再背着时钟把 OPP 清零（上游 `06b7ba2065`、`811c38907eab`）。命令行还要 `fw_devlink.sync_state=timeout`。修补集说：只撤其中一个投票会冻住手机，`IP0` 不能撤；先用 `fastboot boot`（§5）试，不要直接刷。
  - 对焦马达：修补集 26 的 2 个补丁（`lc898217xc` 跟着传感器上电、加系统睡眠的回调），表里真有 `cam_vaf` 再做。
  - Wi-Fi 的 WoWLAN：固件说支持（`features wowlan`），驱动在这时自己把设备设成能唤醒（上面第 2 条），缺的是用户空间配 WoWLAN 的触发条件（`iw phy phy0 wowlan enable …`，或者 Kario 自己经 nl80211 配），6T 上 SNOC 的 WoW 挂起好不好用**未上真机**（[47](47-6t-checklist-part1.md) §14.28 第 5 步）。没有这个就只能睡着时断 Wi-Fi。2026-11-29 Shell 自己配了（§16.17），[47](47-6t-checklist-part1.md) §14.28 第 3、5 步量；组密钥的续订（GTK rekey offload）ath10k 没有，要的话是这里的内核补丁（§16.17「没做」）。
  - 蓝牙：修补集 22 的 2 个补丁（挂起时不断连接的模块参数、关掉 WCN3990 的调试日志），用户真连着蓝牙设备过夜时才值得。
  - 触摸屏双击唤醒（[LKML](https://lists.openwall.net/linux-kernel/2026/11/22/280) 的 3 个补丁）和省电无关，记在这里：不带第 2 个补丁就加 `wakeup-source`，每次挂起几秒就醒。
- **报告 017b 的一夜**（2026-12-07 晚到 12-08 早，img-017b，Honor；**没插 SIM 卡**，Wi-Fi 开着；附件 `standby-20261208-012155.zip`、`power-night.jsonl`、`standby-night.txt`、`bugreport-017b.zip`。下面的数是 2026-12-08 改过的读法读这份日志得出的，[28](28-battery.md) §5.2）：
  - **数**：12.0 小时，11.6 小时用电池，挂起 96 %（用电池时 98 %），53 次挂起、0 次失败，每次挂起中位 14.9 分钟；88 % 到 77 %，398 mAh，平均 34.2 mA，每小时 1.29 %、一天 31 %（电量计的满电 2407 mAh，报告 009 时是 2735 mAh）。按状态：**挂起时 33.3 mA，380 mAh，占这一夜的 95 %**；醒着熄屏 13.5 分钟，71 mA，16 mAh；亮屏 43 秒，2 mAh。所以电差不多都花在挂起时的底上，唤醒再少也只省得下那 16 mAh（4 %）。
  - **附件已经说明的**：
    1. **SoC 一次也没睡到底**：`qcom_stats` 的 `aosd`、`cxsd` 开机以来 24.1 小时、99 次挂起都是 `Count: 0`：AOSS 睡眠（晶振关、DDR 自刷新）和 CX 塌缩一次都没进过。
    2. **CPU 这边到了底**：每个 CPU 每次挂起进它最深的空闲状态一次（8 个 CPU 的 `s2idle/usage` 都是 99，等于挂起的次数；这一夜 `cpu-sleep-0-0`、`cpu-sleep-1-0` 各 212 次、53 次挂起，4 个 CPU 各一次），挂起中没有 CPU 被叫醒过；簇的电源域断了电（`power-domain-cluster`），apps RSC 交出了睡眠组的投票。差的在 SoC 层面：AOSS 收到的票里有人要晶振、CX 或 DDR。报告里以前的「s2idle 0 %」是读法错了：`s2idle/time` 记在 sched_clock 上，所有 CPU 都挂起到空闲时内核让它停着（`tick_freeze`），99 次一共只记了 0.08–0.15 秒；2026-12-08 起打的是进了几次（[28](28-battery.md) §5.2）。
    3. **子系统**：CDSP、SLPI 一直睡着（100 %）；基带没有 SIM 卡也 98 % 睡着（一夜进睡眠 19002 次，约 2 秒一次，**推断**是没卡时找网的周期）。**ADSP 一直醒着**：`adsp` 的 `Count: 15`，最后一次醒来在常开计数器的 17.6 秒（这个计数器从上电数起，含引导程序的几秒，约是内核的 11–12 秒；报告 018 对出来这个计数器比内核早约 4.7 秒，也就是约 12.9 秒，下面「报告 018 的 24 小时」第 3 条），之后 24 小时没再睡过（`Last Entered At` 早于 `Last Exited At`：读的时候它醒着）。一个子系统醒着，它对 CX、MX 和晶振的票就都在，SoC 就进不了 CX 塌缩和 AOSS 睡眠。
    4. **那几秒内核在起声卡**：11.1 秒 WCD9340 编解码器，11.2 秒耳机插孔（`OnePlus 6T Headset Jack`：编解码器的 MBHC 检测耳机插拔，要它的主时钟一直走，设备树里是 PMIC 晶振的缓冲 `ln_bb_clk2`，**推断**），11.6 秒 ADSP 上 SLIMbus 的控制器 `qcom,slim-ngd-ctrl 171c0000.slim-ngd: QMI wait timeout`（13.2、14.5 秒又握了两次手）。Shell 和 phone-audiod 约 13 秒才起来，audiod 3 秒没声音就关声卡（[28](28-battery.md) §3 的表）。所以让 ADSP 醒着的**推断**是内核这边的声卡：SLIMbus 控制器运行时挂起时要经 QMI 告诉 ADSP 可以歇了，QMI 那时没起来；或者 MBHC 让编解码器一直要时钟。不是 Kario 在放音。
    5. **内核日志里还有**：`gcc-sdm845 100000.clock-controller: sync_state() pending due to 506a000.gmu`，`sdm845-gpucc` 也一样：GMU 的节点没有驱动绑定（adreno 驱动自己用它），这两个时钟控制器的 `sync_state` 永远不来；命令行里没有修补集说的 `fw_devlink.sync_state=timeout`。挂起时它们的 GDSC 照样断电（`pm_genpd` 里 mdss、usb30_prim、ufs_phy、各个 tbu 的 `S0` 每次挂起都进了，53 次），所以**推断**不是挂起时的底的原因；7.1 里没来的 `sync_state` 还留着什么，要读 kario-bsp 的源码。
    6. **每小时 4.4 次唤醒，闹钟是谁设的**：RTC 的 3.1 次全是 Shell 15 分钟的维护唤醒（每个挂起那一行的 `until` 都是例行检查后 15 分钟；`alarmtimer.0.auto` 叫醒 0 次，别的程序没设闹钟）；Wi-Fi 的 0.9 次是 `WLAN_CE_2`，那 11 次挂起后 `wlan0` 都断了（接入点约每小时换组密钥，睡着的手机答不上被踢下线，WoWLAN 的 `disconnect` 叫醒它重连，§16.17）；按键 0.2 次（测试的人）、充电器 0.2 次、基带 0.1 次。每次醒中位 14.2 秒（醒来留 10 秒，再等例行检查 5 秒的格）。这 4 % 醒着的时间一共 16 mAh；Wi-Fi 每小时约 1000 次中断都在醒着的那几秒里（挂起中没有 CPU 被叫醒，第 2 条）。
    7. **Shell 熄屏时的 16265 个事件（每小时 1365 个）不是真的**：按电源键叫醒的两次，主循环先记了亮屏那一行，挂起的 goroutine 后记醒来那一行，照抄挂起时的计数（6925，亮屏那一行是 6926）和「屏幕关着」；读法把计数少了 1 当成 Shell 重新起来，把 6925 和 8062 又加了一遍。真的是 1276 个，每小时 107 个：一次 14 秒的唤醒 15–22 个（三圈例行检查和它们带出的事），插着电脑那一小时 466 个。同一个错让电源键叫醒的 2 次不算唤醒（51 对 53），亮屏的时间少算（0.2 秒对用电池时的 43 秒）。两边都改了（[28](28-battery.md) §5.1、§5.2；`TestPowerLogKeyWakeAfterTheResume`、`TestStandbyKeyWakeOldShell`，旧代码都失败）；2026-12-08 起 Shell 还按事件跑的函数数（[28](28-battery.md) §3），下一夜说得出是谁的。
    8. **挂起前一刻开着的**：稳压器 17 个、运行时醒着的设备 11 个（UFS、USB、显示和 DSI、两个串口、电量计的 I2C）。这是挂起前读的，设备挂起时还会放手；从 `pm_genpd` 看，显示、USB、UFS 的 GDSC 每次挂起都断了电，GPU 的一直断着。相机对焦马达的 `cam_vaf` 不在里面（「可能的大头」第 4 条读源码说的对）。
  - **附件说明不了的**：AOSS 上到底是谁的票让晶振、CX 或 DDR 开着（Linux 只看得到 `qcom_stats` 的结果；要看 apps RSC 挂起前写进睡眠组的命令，[47](47-6t-checklist-part1.md) §14.19 第 2 项第 10 步）；每一路电源轨的电流（6T 没有电源轨的电流计，电量计只有总的；稳压器只读得到开关、电压和谁要着，第 6 步）；ADSP 醒着和 `ALC` 那一票各占多少；挂起期间哪些时钟还开着；这一夜 Shell 自己的日志（问题报告里的 journal 是之后那次开机的）；有 SIM 卡时基带的份。
  - **和公开的数比**：上表新加的一行：Michael Auer（[patchew v2](https://patchew.org/linux/20261120122152.198114-1-mick@yoxcu.de/)，2026-11-20）在一加 6 上查到引导程序在 `ALC` 这个 BCM 上留了票，没有一个 interconnect 节点对着它，Linux 从来不撤，「DDR 进不了睡眠，SoC 挂起时进不了 CX 塌缩和 AOSS 睡眠，qcom_stats 的 cxsd、aosd 一直是 0」；撤了以后一夜平均约 27 mA。Kario 的 6T 内核是同一个 `sdm845-7.1-rc1` 标签，没有这个补丁，017b 的 0 和它说的一样，33 mA 也在它的「之前」（43.7 mA）和「之后」（27–35.6 mA）之间。高通自己查睡眠电流的第一步也是看 AOSD 的次数（[Debug high sleep current](https://docs.qualcomm.com/bundle/publicresource/topics/80-70018-30/debug.html)，QCS6490）。安卓：上表的 10–25 mA；同一个问题单估计安卓的内核 10–15 mA（[sdm845/linux #9](https://codeberg.org/sdm845/linux/issues/9)）。
  - **能做到多少**（**估计**，按 2407 mAh）：今天 34 mA，一天 31 %；`ALC` 修好（Auer 的 27 mA）一天约 27 %；再让 ADSP 睡下、加上修补集的其余几项，到上面「能做到多少」表的 15–20 mA，一天 15–20 %。这一夜 Kario 的用户空间能省的只有醒着的 16 mAh。
  - **下一步**：内核（kario-bsp，机主定，`.verify/owner-questions.md`）：Auer 的 `ALC` 补丁先 `fastboot boot` 试（§5），不直接刷：2026-12-11 起 kario-bsp 的 `linux-sdm845-alctest` 是这个测试内核（v2 原样，刷的内核不变），它的测试启动镜像和第 019 轮一起发（kario 钉的 kario-bsp 从 pin-21a0a4f 起才有它，2026-12-16；018 钉的 pin-57fc099 没有）；ADSP 为什么醒着，等 018 量了第 6–8 步再定。测试的人（018，插 SIM 卡）：[47](47-6t-checklist-part1.md) §14.19 第 2 项「镜像 018 起」的第 6–11 步（第 11 步是同样的一夜换测试内核），**未上真机**。018 以后的见下一条。
- **报告 018 的 24 小时**（2026-12-14 下午到 12-15 下午，img-018，Honor；**插着 SIM 卡**（中国移动），连着 5 GHz 的 Wi-Fi，机主没用它；附件 `report-power.md`、`standby-24h.txt`、`power.jsonl`、`standby-20261215-143350.zip`。下面是 2026-12-15 读附件、Kario 内核的源码（标签 `sdm845-7.1-rc1-r0`）和修补集 18 的补丁得出的，换内核、在手机上分开都还没做；改动都**未上真机**）：
  - **数**：24.0 小时，23.9 小时用电池，亮屏 2 分钟；挂起 98 %，100 次挂起、0 次失败、0 次被唤醒事件取消；90 % 到 59 %，911 mAh，平均 38.2 mA，一天 32 %（电量计的满电 2766 mAh：bq27411 又学过一次，017b 时 2407 mAh）。按状态：**挂起时 37.6 mA，882 mAh，占 97 %**；醒着熄屏 24.4 分钟，71.2 mA，29 mAh；亮屏 9 秒。挂起时比 017b 多 4.3 mA，**推断**是插着卡的基带（017b 没卡）和 5 GHz 的 Wi-Fi。`qcom_stats`：`aosd`、`cxsd` 还是 0；`adsp` 的 `Count` 这 24 小时从 20 到 20，一次没睡；`cdsp`、`slpi` 100 % 睡着，基带 92 %。每小时醒来 4.2 次：RTC 3.6、基带 0.5、按键 0.1，Wi-Fi 0；每次醒中位 14.2 秒。最后一次挂起前一刻开着 15 路稳压器、10 个设备运行时醒着，晶振的时钟 `bi_tcxo`、`rf_clk2` 有人要着。
  - **附件和源码说明的**：
    1. **晶振每次挂起都开着：UFS 驱动开的时钟比关的多**（**推断**，换了内核才算证实）：读的那一刻（开机 35.7 小时）`bi_tcxo`（RPMh 的晶振时钟，不带 `_ao` 的那个：它的票挂起时也算）的 `clk_enable_count` 是 1774，UFS 的每个时钟约 1766，ICE 1767，没有哪个驱动该要着它们一千多次。Kario 内核的 `drivers/ufs/host/ufs-qcom.c` 里，`ufs_qcom_init_lane_clks` 用 `devm_clk_bulk_get_all` 拿 UFS 节点的**所有**时钟（参考时钟 `ref_clk` 就是 `bi_tcxo`），`ufs_qcom_enable_lane_clks` 每次把它们全开一遍，前面却没有「已经开着」的检查；UFS 每次从 hibern8 出来（`ufs_qcom_setup_clocks` 的 `PRE_CHANGE`）和恢复（`ufs_qcom_resume`）都调它，关却只关一次。于是 UFS 每运行时挂起、恢复一圈，这些时钟就多一个计数，再也回不到 0：晶振在每次挂起里都开着，AOSS 睡眠（`aosd`，要关晶振）一次也进不去。上游 `f07317a8d57f`（Nitin Rawat，2026-09-09，进了 SCSI 的 7.4 队列）只开三个 lane 时钟、加回那个检查，提交说明写的就是多出来的计数「blocking CXO shutdown during low-power states」；修补集 18 的 0004 就是它。它只挡 AOSS 睡眠，不挡 CX 塌缩（CX 塌缩不要关晶振）。这个驱动 v6.6 时没有这个错（每个 lane 时钟单独拿，有检查），v6.12、v6.18 有（2026-12-15 读的 stable 树）：Kario 的 QCM6490 手机用 Yocto `wrynose` 的 linux-yocto，存储只有 UFS，它们的内核也有；kario-bsp 的补丁 0011 修了它（编过，**未上真机**；[28](28-battery.md) §13.2）。
    2. **谁挡着 CX 塌缩**（**推断**；哪一项单独多大没人量过，修补集 18 只量了全打上的约 26 mA）：引导程序在 `ALC`、`SH4` 上留的票（上面「和公开的数比」；`linux-sdm845-alctest` 只撤 `ALC`，修补集 18 的 0002 两个一起撤）；醒着的 ADSP（第 3 条）；UFS 挂起时留着它对 CX 的性能票：`ufshcd` 用 OPP 定 CX 的档，系统挂起时不降，电源域那边（`drivers/pmdomain/core.c` 的 `genpd_finish_suspend`）也不替设备撤，CX 自己在 6T 上又从不断电（`ufs_card_gdsc` 开着，`gcc` 的 `sync_state` 一直没来，上面 017b 第 5 条），UFS 挂起那一刻要的档就留在 apps 的睡眠组里；Shell 挂起前正好写电量日志的一行，UFS 这时常醒着（018 的挂起那一行里约一半运行时醒着的有 `1d84000.ufshc`），修补集 18 的 0005 在 UFS 系统挂起时撤这个票；显示：挂起前一刻 `ae94000.dsi`、`ae94400.phy`、`ae00000.display-subsystem` 还是运行时醒着（018、017b 都是），修补集 18 的 0007（DSI 断电时不再先 `pm_runtime_get_sync` 再把 OPP 设成 0，上游 `06b7ba2065`）、0008（DPU，上游 `811c38907eab`）；显示的 GDSC 每次挂起都断电（017b 第 5 条），它是嫌疑里最小的。
    3. **ADSP 为什么醒着：两个嫌疑**（**推断**，要在手机上分）：常开计数器（从上电数）比内核的时间早约 4.7 秒（± 0.5 秒，按读的那一刻基带的 `Last Exited At` 对出来），ADSP 最后一次醒来在它的 17.86 秒，约是内核的 13.1 秒，之后 24 小时没睡；017b 的 17.6 秒照这个是约 12.9 秒，比上面 017b 第 4 条说的起声卡（11.1–11.6 秒）晚一秒多。同一个镜像装机那次开机的内核日志（报告 018 的 `fajita-boot.log`，不是这 24 小时那次开机，前后会差零点几秒）里那时候有两件事。**蓝牙**（排第一）：11.2–11.5 秒内核探测时给 WCN3990 的蓝牙下了一次固件，下完断电；12.1 秒 BlueZ 起来（`MGMT ver 1.23`），给它重新上电，13.25 秒又下固件，13.285 秒 `QCA setup on UART is completed`。Kario 的蓝牙默认开着（BlueZ 的 `AutoEnable`，设置里关掉才关），之后一直上着电；sdm845 上蓝牙的声音（通话、A2DP 卸载）走另一条 SLIMbus（`slim_qca`），那条总线归 ADSP 管，主线 apps 这边没有它的控制器，没有人告诉 ADSP 可以歇了（读安卓的设备树和主线源码）。**声卡的 SLIMbus 控制器**（`171c0000.slim-ngd`，排第二）：12.86 秒 ADSP 那边的主控又一次 `SLIM SAT: Rcvd master capability`（11.5 秒那一次是 `QMI wait timeout`）；读源码它的运行时引用是平衡的（每条消息的回复都放手，挂起时告诉 ADSP `SLIMBUS_PM_INACTIVE`）。查过、不是的：Kario 没在放音（`asound.txt` 没有开着的流）；编解码器的主时钟 `ln_bb_clk2` 计数 0（耳机检测没要着它，上面 017b 第 4 条那个推断不对）；q6voice 闲着；蓝牙和调试的串口挂起时撤了它们的 CX 票。分开它们：[47](47-6t-checklist-part1.md) §14.19 第 2 项第 12 步，一步两分钟（关蓝牙、拆声卡、拆 SLIMbus 控制器，看 ADSP 的 `Count` 动不动）。是蓝牙的话，修法在内核（`slim_qca` 在 apps 这边的控制器，或者蓝牙驱动让 ADSP 歇），或者是策略（没连设备时关蓝牙，机主定）。2026-12-25：两个都不是，见下面「报告 019-power 以后」。
    4. **每小时 3.6 次 RTC 唤醒是 Shell 的周期唤醒**：这 24 小时 100 次挂起（95 次在深度待机里），Shell 设的唤醒离挂起 15 分钟的 72 次、16 分钟的 23 次（深度待机的周期唤醒，[28](28-battery.md) §13.3），别的 5 次 3–10 分钟（更早到期的事）；别的程序没设闹钟。整个日志（12-12 到 12-15）RTC 叫醒的 118 次比设的晚 0.6–2.5 秒，中位 1.3 秒：醒来、记一行的时间。醒着的一共 24 分钟、29 mAh，平均约 1.2 mA，占 3 %：再少醒也省不出多少。
    5. **Wi-Fi**：每小时 400–850 次中断，全在醒着的那几秒（挂起中没有 CPU 被叫醒），不在挂起时的底里；Shell 熄屏时开着省电模式（[28](28-battery.md) §3），DTIM、信标过滤是固件和接入点的事，这一夜看不出要改。Wi-Fi 开着时 ath10k 一直要着 `rf_clk2`（PMIC 给 WCN3990 的时钟缓冲，挂起时也算票），它挡不挡 AOSS 睡眠不知道：UFS 修了以后关 Wi-Fi 一小时看（[47](47-6t-checklist-part1.md) §14.19 第 2 项第 15 步）。相机对焦马达的 `cam_vaf` 照旧不在开着的稳压器里。
  - **2026-12-15 Kario 改的**（`hal/powerlog`、`shell/sleep.go`；单元测试 ✓，老代码失败；只多记、多打，挂起、通话、声音、充电的行为不变；**未上真机**）：电量日志每一行记每个晶振时钟开着的计数，报告在「最后一次挂起时」写出来，挂起之间涨了的（上面第 1 条）单独一行点名；Shell 在挂起那一行记它设的唤醒时刻，报告说 RTC 叫醒的准不准，晚一分钟以上写 `alarms ring late`（撤 `ALC` 的测试内核那一夜看 PMIC 的中断是不是晚到）；电量计的满电比 SKU 的容量少 5 % 以上时，预算多一行按满电的天数；原始文件多了 `rfkill.txt`（蓝牙、Wi-Fi 的开关）、`asoc.txt`（声卡和每个部件的偏置）。都在 [28](28-battery.md) §5.2。
  - **能做到多少**（**估计**，按 018 的满电 2766 mAh 的九成；轻度使用按 [28](28-battery.md) §13.1 给 6T 的一天 239 mAh，括号里是报告按产品的一天 155 mAh 算的）：

    | 条件 | 待机时平均 | 只待机 | 轻度使用 |
    |---|---|---|---|
    | 今天（018，插着 SIM 卡） | 38.2 mA | 2.7 天 | 2.2 天（2.3） |
    | 撤 `ALC`（Auer 的一加 6） | 约 27 mA | 3.8 天 | 2.8 天（3.1） |
    | 修补集 18 全打上 | 约 26 mA | 4.0 天 | 2.9 天（3.2） |
    | 再让 ADSP 睡下、UFS 不漏（进 AOSS 睡眠） | 15–20 mA | 5.2–6.9 天 | 3.5–4.2 天（3.9–4.8） |

    一周的轻度使用要待机 4.9 mA（按 155 mAh 是 8.4 mA；换一块新的 3700 mAh 电池是 9.9 mA），低于 sdm845 主线上量过的任何一个数和 6T 上的安卓（10–25 mA）：6T 到不了，它是量的地方（[28](28-battery.md) §13.1）。
  - **下一步**：内核（kario-bsp，机主定）：2026-12-16 起 kario-bsp 的 `linux-sdm845-sleeptest` 是只 `fastboot boot` 的测试内核，在 `linux-sdm845-alctest` 的 `ALC` 补丁上再加 UFS 的上游 `f07317a8d57f`（第 18 项的 0004）、PDC（0001）和 `rpmh`（0003），启动镜像 `boot-oneplus-fajita-sleeptest.img`（`kario.sleeptest=1`），不刷，刷进去的内核不变（有它没它任务签名都一样）；第 019 轮的几夜以后再进 6T 刷进去的内核，PDC 先进或一起进（UFS 修好的内核可能睡到 AOSS 睡眠，没有它闹钟、电源键就可能晚到）；第 18 项的 0005、`ALC` 和 `SH4`（0002）在第 11 步那一夜以后；QCM6490 的内核要查（2026-12-18 从源码查过：[28](28-battery.md) §13.2「QCM6490 的电源路径」）；`rpmh` 补丁的卡死（等不到的 TX done 让调用它的代码一直等，也没有什么会让手机自己重启）做默认前要掂量；DSI、DPU（0007、0008）、CCI（0006）和命令行上的 `fw_devlink.sync_state=timeout` 随后（QCM6490 从 2026-12-19 起在 kario-bsp 里有同一个词的开关 `PHONE_QCM6490_SYNC_STATE_TIMEOUT`，板子的对照小时以前默认关着，见 [46](46-qcm6490-checklist.md) §10.3；6T 的另外定）。测试的人（第 019 轮）：[47](47-6t-checklist-part1.md) §14.19 第 2 项第 11–16 步，第 11 步那一夜用 `boot-oneplus-fajita-alctest.img`，第 13、14 步另找一夜用 `boot-oneplus-fajita-sleeptest.img`，**未上真机**。两个测试内核都在 kario 钉的 kario-bsp 里（pin-21a0a4f 起，2026-12-16），019 的构建不用 `KARIO_BSP` 就编得出；启动镜像要和刷进去的来自同一个构建目录（模块的密钥，§8.3）。第 11 步只在 [47](47-6t-checklist-part1.md) §14.19 写全，这里只记它的要点：手动 `fastboot boot`，不刷；那一夜以前和早上 `/proc/cmdline` 里都要有 `kario.alctest=1`；`alc-dmesg.txt`、`alc-before.txt`、`alc-after.txt` 和两夜的待机报告一起发回。 第 019b 轮起 UFS 的 `f07317a8d57f` 在刷进去的内核里（kario-bsp `linux-sdm845` 的 0007，两个测试内核从它那里拿，`sleeptest` 不再另带）：报告 019 第三夜的 `sleeptest` 上 `bi_tcxo (5)`、没有泄漏那一行；刷进去的内核还投着 `ALC`，进不了 CX 塌缩，PDC 的补丁照旧只在 `sleeptest` 里；下一轮的步骤在 [45](45-6t-checklist.md) §14.160。
- **报告 019-power 以后：ADSP 为什么醒着**（2026-12-25，wt-adspsleep；读源码，宿主机测试 ✓，内核编过（r169）；**未上真机**）：上面第 3 条的两个嫌疑都不是（019 的第 12 步关蓝牙、拆声卡、拆 SLIMbus，ADSP 的 `Count` 一直是 14）。是声卡驱动 `sdm845.c`：每次启动扬声器的后端（`QUATERNARY_MI2S_RX`）都让 ADSP 开这个口的位时钟，停下、启动失败回滚时都不关，ADSP 开着它就不断电；audiod 一起来就开一下扬声器，所以开机十几秒起 ADSP 再也不睡（019：ADSP 最后一次醒来约在内核的 17.8 秒，18.23 秒是 audiod 第一次开扬声器、功放拒了；018：约 13.1 秒，装机那次开机 audiod 在 13.6–14.1 秒开扬声器）。修法是上游 `cef5d087d681`（v7.4-rc1，Michael Auer），kario-bsp 给刷进去的 `linux-sdm845` 加了它（0011；驱动是模块，测试内核用的也是镜像里的，所以要进刷进去的内核）。刷进去的内核上它只让 ADSP 睡（`ALC` 还挡着 CX 塌缩），`sleeptest` 上三样一起。测试的人：[45](45-6t-checklist.md) §14.162。QCM6490 的 `sm8250.c` 有同样的错，kario-bsp 的 0024 修它（[28](28-battery.md) §13.2）。
- **实测**（照 [47](47-6t-checklist-part1.md) §14.19 第 2 项填）：

  | 日期、镜像 | 小时 | 掉了 | 挂起占比 | 挂起时 mA | 醒着熄屏 mA | 基带叫醒 / 小时 | Wi-Fi 每次挂起都断 | SoC `aosd` |
  |---|---|---|---|---|---|---|---|---|
  | 2026-12-07/08，017b（没插 SIM 卡，Wi-Fi 开着） | 12.0（用电池 11.6） | 88 → 77 %，398 mAh，34.2 mA | 96 %（用电池时 98 %） | 33.3 | 71（13.5 分钟） | 0.1 | 不：53 次里 11 次（接入点换组密钥） | 0（`cxsd` 0，ADSP 一直醒着） |
  | 2026-12-14/15，018（插着 SIM 卡，Wi-Fi 5 GHz） | 24.0（用电池 23.9） | 90 → 59 %，911 mAh，38.2 mA | 98 % | 37.6 | 71.2（24.4 分钟） | 0.5 | 不：Wi-Fi 一次也没叫醒 | 0（`cxsd` 0，ADSP 一直醒着，`bi_tcxo` 的计数 1774） |

### 16.17 熄屏时像死了：挂起循环（机主的现场报告，009-trial，2026-11-28）

- **现象**（`gaps/crash-report.md`）：熄屏放着，触摸没反应，看着像死机；按电源键（或插线）就回来了。不是崩溃：没有 panic、看门狗、OOM，Shell 也没卡住。日志里一个小时（UTC 09:11–10:05）Shell 每 15 秒试一次挂起，一次都没睡成，取消的有三种，交替出现：`sleep: suspend aborted by a wake-up event` 不带唤醒源（内核日志里没有 `PM: suspend entry`）；带 `4080000.remoteproc:glink-edge.IPCRTR.-1.-1`、和 `PM: suspend entry` 同一秒；带它、`suspend entry` 4 秒后 `Some devices failed to suspend, or early wake event detected`。其间 `ath10k_snoc 18800000.wifi: failed to install key for vdev 0 peer …: -110` 一再出现。
- **原因**（读 Shell、主线内核（`qcom_glink_native.c`、cfg80211、mac80211、ath10k）和 ModemManager 1.24.2 的源码，对着报告的日志推出来的，**未在真机上核对**）：
  1. **Shell 不退避**：挂起被取消（`pm.ErrAborted`）以后 Shell 照醒来那样留 10 秒（`awakeAfterWake`），下一次 5 秒的例行检查又试，所以每 15 秒一次，每次都写几行日志。那一个小时手机一直醒着、熄着屏；熄屏时触摸不亮屏是本来的设计（只有按键亮屏），电源键一直有用。
  2. **基带通道上的每条消息都是唤醒事件**：通道能唤醒以后（§16.12），`qcom_glink_native.c`（6T 的内核，sdm845-mainline 的分支；主线没有这个调用，QCM6490 的 6.18 由 kario-bsp 的补丁 0012 加上，所以那里也会这样，[28](28-battery.md) §13.2）收完一条消息就 `pm_wakeup_ws_event(…, 0, true)`（硬的唤醒事件，取消正在进行的挂起），连 AP 自己发的请求的回复也算。挂起要几秒（冻结进程、挂起设备），这几秒里 ModemManager 开着的通告（§16.16 第 1 条）来一条，这次就白试了。
  3. **Wi-Fi 挂起时自己取消挂起**（多半是 4 秒那一种）：没人配 WoWLAN 的触发条件（§16.16 第 2 条），`wiphy_suspend` 调 `cfg80211_leave_all` 断开连接，删掉密钥（`ath10k_install_key` 等固件的 `install_key_done` 最多 3 秒，等不到就是 `-110`）；接着 mac80211 停掉设备（`ath10k_stop` → `ath10k_snoc_wlan_disable` → `ath10k_qmi_wlan_disable`：经 QMI 请基带 DSP 上的 Wi-Fi 固件服务 WLFW 关掉），回复走基带的通道（IPCRTR），是硬的唤醒事件，设备挂起这一步就失败了。3 秒的等待加上其余的，正好是 `suspend entry` 后 4 秒。这一条对的话，Wi-Fi 开着（连没连上都一样：iwd 开着网卡）每次挂起都会自己取消，基带再安静也没用。2026-11-29 起 Shell 配 WoWLAN，挂起时不断开、不停网卡，这一条应该没了（下面「Wi-Fi：睡着时连着」）。
  4. **不带唤醒源的那些**：Shell 先读 `wakeup_count`，安排好（RTC、电量日志的一行，最多 2 秒）再写回；其间来了唤醒事件，写回被拒（`EINVAL`），根本没进挂起，所以内核日志里没有 `suspend entry`。`hal/pm` 以前只说被取消了，不知道是谁。
  5. **`install key -110`**：是驱动在等固件。`ath10k_set_key` → `ath10k_install_key` 发了 WMI 的命令，3 秒等不到固件回答就是 `-ETIMEDOUT`，装密钥（连上时）和删密钥（断开时）都走这里；iwd 和 mac80211 只是让它装、删（连接、断开），不是它们的错。报告里的这些和挂起循环一起出现，就是第 3 条每次断开时删一个快拆掉的对端的密钥。内核在这条路上没有分频段的代码，和 5 GHz 有没有关系**不知道**（报告说和 [47](47-6t-checklist-part1.md) §14.25 的「密码不对」同源，没有证据：那个是 Shell 读错了 iwd 的 `Failed`，已经改了；连上时固件不确认装好密钥，四次握手会超时，iwd 也回 `Failed`：[47](47-6t-checklist-part1.md) §14.25 第 1、3 步前后各数一次 `journalctl -b -k | grep -c 'failed to install key'`，2.4 GHz 那步没涨、5 GHz 那步涨了才和频段有关）。它自己不叫醒手机：是内核里的超时，没有中断；它让每次挂起多等 3 秒，取消挂起的是第 3 条的 QMI 回复。和报告 009 pstore 里的 `Error in receiving vdev delete response: -110` 是一类（固件没按时回 WMI）。挂起这一路的：2026-11-29 起配了 WoWLAN，挂起时不断开、不删密钥，应该不再出现（下面）；连上时装密钥的那些照旧，要改得在固件或驱动里（kario-bsp），先数。
  6. **其他可能**（Wi-Fi 关着还是常被基带取消时看）：不是 ModemManager 的 QRTR 消息，基带自己发起的：rmtfs（基带读写它的文件系统）、tqftpserv、pd-mapper、QRTR 名字服务的上下线通告；Kario 这边让它们安静不了，要先量出是哪个。移动数据的包经 IPA 叫醒手机（IPA 自己的中断，不是 IPCRTR），不在这次报告里。
- **改了**（单元测试 ✓，旧代码失败的写在下面；报告 011 的镜像（`bd0a31d`）带着这些，日志里顺带有 4 次挂起（§16.19、[47](47-6t-checklist-part1.md) §14.28），[47](47-6t-checklist-part1.md) §14.28 的测量没做，**未验证**）：
  - **Shell 退避**（`shell/sleep.go`）：前 3 次照旧（醒 10 秒再试，被一下事件取消的那种，马上再试就睡成了），接连取消 3 次以后隔 30 秒、1 分钟、2 分钟，再往后 2 分钟一次（`abortsQuick`、`abortsRetryMax`）；睡成一次、或者亮屏，就重新算。退避时醒着的原因是 `suspends called off`（电量日志里和 `suspend failed` 分得开）。这一串里每个唤醒源只在第一次记一行 `sleep: suspend aborted by a wake-up event (…)`，第 3 次记一行 `sleep: 3 suspends in a row aborted; trying again in 30s, then less often (every 2m0s at most) while they go on`，退避时不再每次记 `sleep: mem until …`；这一串结束时记一行总数：`sleep: 7 suspends in a row aborted over 7m50s (4080000.remoteproc:glink-edge.IPCRTR.-1.-1: 5; no source named: 2)`。电源键不受影响：不在挂起里的手机醒着，按键马上亮屏；挂起中的手机由按键的唤醒中断叫醒，和以前一样。2 分钟的上限：基带取消的那种过一会儿就可能睡成，隔得太久就白醒着；Wi-Fi 取消的那种 2 分钟一次，一次醒约 15 秒，半小时约 20 次，比以前的约 120 次少得多。单元测试 `TestAbortedSuspendsBackOff`（旧代码上每 10 秒一次、每次都记一行，失败）。
  - **说出是谁取消的**（`hal/pm`）：读 `wakeup_count` 时记下每个唤醒源的事件数，写回被拒时报事件数涨了的（`pm.Aborted` 带 `Sources`，`errors.Is(err, pm.ErrAborted)` 照旧）；没读过就照旧不带。`TestWokenByNamesTheWakeUpSources` 加了这一种（旧代码只说被取消，失败）。
  - **熄屏时基带安静**（`telephonyd`、`meta-phone` 的 ModemManager）：
    - Shell 熄屏、亮屏，telephonyd 连上（重启）时发 `screen.set {"on": …}`（`svc.TelScreenSet`），一次一个，不挡主循环。
    - telephonyd：屏幕熄着、又没有没结束的通话时让基带安静（`Modem::set_quiet`），否则不安静；没听到过 `screen.set` 就不动基带。来电时退出，挂断以后屏幕还熄着就再进。`test_quiet` 测这些。
    - 对 ModemManager（`mm.cpp`）：安静是给 ModemManager 的进程发 `SIGUSR1`（进 terse），不安静是 `SIGUSR2`（同步：重新开通告，读 SIM、信号、数据连接）。基带 `enabled` 以后才发（ModemManager 的 terse 那一步要它，早了就失败）；ModemManager 重启、基带对象重建以后再发一次。进程号经 D-Bus 的 `GetConnectionUnixProcessID` 问。发之前读 `/proc/<pid>/status` 的 `SigCgt`，两个信号都接才发：没打补丁的 ModemManager 收到 `SIGUSR1` 会被杀掉（默认动作）；不接就记一行 `ModemManager (process N) does not take SIGUSR1 and SIGUSR2 (…)`，以后不发。`mm_test.py` 的 `quiet_screen_off`、`quiet_across_a_modemmanager_restart`、`quiet_needs_the_patch` 用 `mock_mm.py`（接两个信号，`--no-terse` 时不接）测这些。
    - ModemManager 1.24 的补丁：0007、0008 是上游 MR [!1511](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/merge_requests/1511)（作者在一加 6 上做的，没合并），terse 时也关掉数据连接的 WDS 事件报告；0009 是 Kario 自己的：`SIGUSR1` 让每个基带进 terse，`SIGUSR2` 同步，要 systemd 的 PACKAGECONFIG 带来的挂起、恢复支持（`WITH_SUSPEND_RESUME`）。没用上游 logind 那条路上的 `mm_base_manager_cleanup`：它把管理对象的授权永远取消了，以后 `InhibitDevice` 这些都失败（phone-qcom-uim-watch 要用它，[47](47-6t-checklist-part1.md) §14.26）。三个补丁在 1.24.2 上打得上、没有偏差，在 Debian trixie 的容器里（libqmi 1.36）编译通过；没有基带时起来，收到两个信号各记一行、不退出。报告 011 的镜像带着它们（连同 0001–0006、0010–0012），开机以后 ModemManager 没崩、没重启；那份日志里没有 ModemManager 自己的行，进没进 terse 看不出来（[47](47-6t-checklist-part1.md) §14.28）。
    - terse 关掉的：信号、服务系统和系统信息、网络拒绝、数据系统状态、数据连接的统计；照报的：来电和通话（Voice）、短信（WMS）、USSD、SIM 卡（UIM）。熄屏时状态栏的信号、运营商就不更新，没人看；亮屏时同步，一两秒内是新的。
    - 插着充电器也安静：安卓插着电时不安静（下面），Kario 简单起见只看屏幕，插着电熄屏时也没人看状态栏。
- **和安卓比**：安卓的 `DeviceStateMonitor` 在屏幕熄着、没充电、没开热点时调 RIL 的 `setIndicationFilter`，一个都不要：`SIGNAL_STRENGTH`、`FULL_NETWORK_STATE`、`DATA_CALL_DORMANCY_CHANGED`、`LINK_CAPACITY_ESTIMATE`、`PHYSICAL_CHANNEL_CONFIG`、`REGISTRATION_FAILURE`、`BARRING_INFO`；另外 `sendDeviceState` 报省电模式、充电、少用数据，信号的上报门限另设。厂商的 RIL 把这些变成各个 QMI 服务的通告注册（NAS、WDS 这些）；QMI 里没有一条「屏幕熄了」的消息（libqmi 里也没有）。来电、短信安卓也照报。ModemManager 的 terse 关的和安卓的过滤差不多。
- **为什么不另写一个经 qmicli 的小程序**：QMI 的通告是按客户端注册的（每个客户端自己 `Register Indications`、`Config Signal Info`、`Set Event Report`），另一个客户端只关得了它自己的，ModemManager 的客户端照样收；背着 ModemManager 改基带，亮屏时它记的状态也不对。所以要 ModemManager 自己来。
- **熄屏时触摸亮屏：不做**（任务让考虑的，按机主「一夜掉几个百分点」的目标定）：
  - 只在手机醒着时才有用：挂起时 `rmi_i2c` 给触摸屏断电，它不是唤醒源，同一个动作有时亮、有时不亮，比一直不亮更让人糊涂。
  - 兜里、包里、屏幕朝下放在沙发上的触碰都会亮屏，每次一个面板上电加上息屏超时（默认 30 秒），比省下的多。
  - 要触摸芯片熄屏时一直扫、Shell 一直处理事件，和省电的目标相反（§16.16）。
  - 报告里的「死了」是手机一直醒着白试挂起，退避改的是这个；电源键一直有用。
  - 安卓默认也不让触摸亮屏。正经的做法是双击唤醒：触摸芯片自己认出手势，作为唤醒源（§16.16 最后一条内核的活），带自己的设置，以后另做（**未实现**）。
- **Wi-Fi：睡着时连着**（2026-11-29，挂起退避改完以后读出来的：Wi-Fi 开着时挂起还是全被取消，半小时约 20 次；单元测试 ✓，旧代码失败；报告 011 的镜像带着，开机日志里有配 WoWLAN 那一行，Wi-Fi 连着时睡成了 3 次、没见 `wlan0` 断开；[47](47-6t-checklist-part1.md) §14.28 的测量没做，**未验证**）：
  - **查了什么**（读 sdm845-mainline `sdm845-7.1-rc1-r0` 的 ath10k（`wow.c`、`snoc.c`、`mac.c`）、cfg80211（`sysfs.c`）、mac80211（`pm.c`），iwd 和 ell 的源码，**推断**）：
    - **没配 WoWLAN**：就是上面第 3 条，Wi-Fi 开着睡不成的原因。配了以后 `wiphy_suspend` 不调 `cfg80211_leave_all`，mac80211 不停网卡（没有 `drv_stop`，也就没有经 QMI 关固件那一步），ath10k 走 `ath10k_wow_op_suspend`：清掉旧的唤醒事件、按触发条件设新的、发 `WMI_WOW_ENABLE` 等固件说暂停好了（最多 3 秒），再 `ath10k_snoc_hif_suspend`（`enable_irq_wake` 开 CE 2 的中断）。哪一步失败都回 1，cfg80211 退回断开那条路，和以前一样（多等最多 3 秒）。
    - **ath10k_snoc 的唤醒中断**：不配 WoWLAN 时 Wi-Fi 的中断挂起时都关着，从来不叫醒手机，取消挂起的是 QMI 回复（IPCRTR 的唤醒源）。配了以后只有 CE 2（`/proc/interrupts` 里的 `WLAN_CE_2`，WMI 事件走它）能叫醒，固件在 WoW 里只为配了的事件发：`disconnect` 是被踢（deauth）、断开（disassoc）、信标丢失（BMISS）、接入点宣布换信道（CSA）。
    - **信标、组播、广播**：WoW 里固件自己收信标（看 TIM），没配包匹配就丢掉别的包，都不叫醒手机；醒着熄屏那 10 来秒里照常到主机，不是唤醒事件。
    - **iwd、networkd 的定时器**：iwd 的定时器（ell 的 `l_timeout`）是 `CLOCK_MONOTONIC` 的 timerfd，不叫醒挂起的手机，挂起的时间也不算；Wi-Fi 的地址是 iwd 自己 DHCP 的（`main.conf` 的 `EnableNetworkConfiguration=true`），systemd-networkd 不管 Wi-Fi（`05-kario-wlan.network`）。iwd 连着时没有周期扫描（信号弱了的漫游靠固件报 CQM，WoW 里不叫醒）。代价见「没做」第 3 条。
    - **Kario 的定时器**：Go 的定时器按单调时钟，挂起时停着；定时叫醒手机的只有 Shell 的 RTC 闹钟（§16.16），推送的心跳按它自己的时间表，不因为醒了就发。配了 WoWLAN 以后醒来不用重新扫描、握手、DHCP、建推送连接，射频反而少干活。没有要改的。
    - **`install key -110`**：第 5 条。挂起时不断开，就不删密钥，挂起这一路的 `-110` 应该没了；连上时装密钥的 `-110` 是固件不回答，和 WoWLAN 无关，照旧数（[47](47-6t-checklist-part1.md) §14.25、§14.28）。
    - **GTK rekey offload**：ath10k 没有（不实现 mac80211 的 `set_rekey_data`；`wiphy_wowlan_support` 只有 `DISCONNECT`、`MAGIC_PKT`，加上包匹配和固件有 NLO 时的 net detect）。iwd 连上后会把 KEK、KCK 经 `NL80211_CMD_SET_REKEY_OFFLOAD` 交给支持的驱动，ath10k 用不上。睡着时接入点换组密钥，手机答不上，接入点重试几次以后把它踢下线，`disconnect` 叫醒它，iwd 重连。多久一次看路由器的设置（几分钟到一天都有）。
  - **改了**（`shell/wifisleep.go`，挂起那几行在 `shell/sleep.go`；醒来那一行的中断名在 `hal/pm`）：
    - Shell 开机时（`setupSleep`）和每次挂起前（读 `wakeup_count` 以前）经 nl80211 看每块网卡：`GET_WIPHY`（分段的 dump，支持哪些触发条件在其中一段里）、`GET_WOWLAN`、`GET_INTERFACE`、`GET_POWER_SAVE`。用的是 Shell 自己的 generic netlink（`shell/nl80211.go`），不要 `iw`；几个来回，毫秒级，每个回答最多等 2 秒。驱动重载、网卡重新注册以后配置就没了，下一次挂起前又配上。
    - 支持 WoWLAN、不是热点：触发条件设成 `disconnect`，网卡能自己续组密钥的（报 `GTK_REKEY_SUPPORTED`）再加 `GTK rekey failure`；魔术包从不设（网络上谁都能用它叫醒手机）；和现在的不一样才 `SET_WOWLAN`，别人设的魔术包也去掉。ath10k 收到以后把设备设成能唤醒（`device_set_wakeup_enable`，`/sys/class/ieee80211/phy0/device/power/wakeup` 变成 `enabled`）。
    - 是热点（网卡上有 AP 接口）：去掉触发条件，挂起照旧停热点。热点开着时手机照样挂起，是另一个问题，没改。
    - station 接口的节能模式关着就打开（`SET_POWER_SAVE`），记一行 `sleep: Wi-Fi power save was off on wlan0; turned on`。内核默认开（Nura 的配置 `CONFIG_CFG80211_DEFAULT_PS=y`），iwd 只对它 quirk 列表（`[DriverQuirks] PowerSaveDisable`）里的驱动关，Kario 的 `main.conf` 没有：这是保险。报告 011 上它开机时就读到关着，以后每次挂起前又是关着、又打开一次（§16.19）：是谁关的、Shell 读得对不对**未查**（2026-11-30 起熄屏时也打开，又见关着时日志说是不是同一个接口，[45](45-6t-checklist.md) §14.59 第 1 步）。
    - `/run/phone/wowlan-off` 在时一个都不设（设着的去掉），手机和以前一样，在同一个镜像上比（[47](47-6t-checklist-part1.md) §14.28 第 5 步）；`/run` 下的，重启就没了。
    - 日志只在状态变了时记一行：`sleep: Wi-Fi phy0 stays connected while the phone sleeps (WoWLAN disconnect; no GTK rekey offload); power save on (wlan0)`；`… has no WoWLAN: it disconnects at each suspend`；`… WoWLAN not set (…): it disconnects at each suspend`；`… is the hotspot (wlan0): no WoWLAN, the hotspot stops at each suspend`；`… WoWLAN off (/run/phone/wowlan-off is there) …`。醒来那一行的中断带上 `/proc/interrupts` 里的名字（`sleep: woke after 14m0s (irq 230 WLAN_CE_2)`），日志里就数得出 Wi-Fi 叫醒几次；电量报告本来就分得开（「What woke the phone」、`Network` 的 `down over a suspend`）。
    - 单元测试：`TestSuspendKeepsWifiConnected`（挂起前、读计数前设 `disconnect`，第二次挂起不再设、不再记；旧代码上没设，失败）、`TestWifiSleepTriggers`（ath10k、别人设了魔术包、能续组密钥的网卡、热点、没有 WoWLAN、被拒、节能关着、`wowlan-off`、读不了网卡、没有网卡）、`TestWowlanAttrs`（和 `iw phy phy0 wowlan enable disconnect` 发的字节一样）、`TestParseWiphyWowlan`、`TestKernelWifiRadios`（开发机上只读一遍）、`hal/pm` 的 `TestWokenByNamesTheInterrupt`。
  - **和别人比**：
    - postmarketOS（Nura 的 pmaports `02c676bc`，Kario 的内核配置就是从它来的）：6T 的设备包（`device-oneplus-fajita`）、`soc-qcom`、`postmarketos-base-ui`（NetworkManager 的配置）里都没有 WoWLAN，NetworkManager 的 `wifi.wake-on-wlan` 默认不动它。所以 pmOS 的 6T 上 Wi-Fi 也是每次挂起都断，和 Kario 以前一样；那位 6T 用户睡前关 Wi-Fi（§16.16）。
    - 安卓（一加 6T 原厂；WCN3990 用高通的 qcacld-3.0 驱动，不是 ath10k）：挂起时一直进 WoW；除了断线，还由固件续组密钥（GTK offload）、答 ARP 和 IPv6 的邻居请求（offload），丢掉组播、广播（APF 过滤），单播的包叫醒手机（推送走 Wi-Fi 也马上到）；DHCP 续租用叫醒手机的闹钟。（按 qcacld-3.0 和 AOSP 公开的代码说的，没对着 6T 的厂商代码核对。）
    - Kario 现在在中间：连着，断了马上知道；不能续组密钥（被踢下线再重连）；睡着时 Wi-Fi 上来的包不叫醒手机。
  - **没做**（按价值排；第一个是下一步）：
    1. **推送走 Wi-Fi 时睡着也马上到**：现在睡着时推送的包被固件丢掉，网关的 TCP 重传，下一次醒来（最迟 15 分钟的维护唤醒）才收到（以前更糟：连接每次都断）。改法：给推送连接配一个包匹配（从网关的地址、到本地端口的 TCP；ath10k 支持包匹配，偏移最多 114 字节、长 134 字节，IPv4、IPv6 都够），网关的心跳和推送就像走移动数据时那样叫醒手机。要 Shell 知道推送连接的地址和端口，换网络、重连时跟着改。**未实现**。
    2. **组密钥**：ath10k 补 GTK rekey offload（WMI-TLV 的 GTK offload 命令；固件有，安卓用它；ath11k 有可以照着写的实现）：kario-bsp 的内核补丁，要真机验证，没写。或者配一个 EAPOL（以太类型 0x888E）的包匹配，换密钥时叫醒手机让 iwd 答，每次换密钥醒一次、不用重连。**未实现**，先数一夜被 Wi-Fi 叫醒几次、每次是不是重连。
    3. **DHCP 续租**（2026-11-29 读了源码，Shell 里做了，`shell/wifilease.go`，[28](28-battery.md) §3；单元测试 ✓，旧代码失败；**未上真机**）：
       - 镜像的 iwd 是 meta-openembedded（kas 定的那个提交）的 `iwd_3.12.bb`，不依赖外面的 ell，用 tar 包里自带的 ell（0.83）。ell 的 `l_timeout` 是 `CLOCK_MONOTONIC` 的相对 timerfd（`ell/timeout.c` 的 `timeout_create_with_nanoseconds`）；DHCP 收到 ACK 时按 T1 起一个（`ell/dhcp.c` 的 `dhcp_client_rx_message`），到了才发续租（`dhcp_client_t1_expired`），T2、到期也这样接着起。`l_time_now` 是 `CLOCK_BOOTTIME`（记下的 `bound_time`、重发的间隔用它），定时器却不是：挂起的时间不算，该在睡着时到的醒来时也不到，要等醒着的时间累计够。上游 ell 的 master（0.83）和 iwd（3.12）一样，没改。
       - 以前每次挂起都断、醒来重新 DHCP；现在连着，手机大半时间睡着，续租要等醒着的时间累计到租期的一半，路由器那边的租约早到期了，地址可能给了别的设备（ell 的 ACD 一直守着这个地址，两边都上不好网；家用路由器多半照旧转发、再给同一个地址；开了 DHCP snooping 的企业网会挡）。
       - iwd 没有续租的路子：D-Bus 上不露租约，没有续租、重新 DHCP 的方法（`StationDebug` 只在 `--developer` 下有，它的 `Roam` 也不续）；对连着的网络 `Network.Connect` 直接回成功、什么也不做（`network.c` 的 `network_connect`）；漫游以后 `netconfig_reconfigure` 不碰 DHCP（发 DHCPINFORM 还是 TODO）。只有断开再连：`Station.Disconnect` 关掉自动连接，开始了的 `Network.Connect` 才打开（`station.c` 的 `station_dbus_disconnect`、`station_connect_network`）。
       - 地址的 `valid_lft` 是 iwd 按租期写的，续租时重写；内核按 jiffies 老化（`net/ipv4/devinet.c` 的 `check_lifetime`、`set_ifa_lifetime`），挂起时也停。所以一夜以后单看 `valid_lft` 看不出来，要和路由器的客户端列表比（[47](47-6t-checklist-part1.md) §14.28 第 7 步）。
       - 现在：醒来时租约写了以后的时间（算上睡着的）过了 T1、醒着的还没到（iwd 自己没续），Shell 让 iwd 断开、重新连上同一个网络。要上游改的：ell 的 DHCP 定时器用 `CLOCK_BOOTTIME`（没做，那样也只在醒着时续，不叫醒手机）。
    4. **ARP、NS offload**：ath10k 没有。睡着时路由器的 ARP 请求（广播）手机答不上；只在第 1 条做了以后才有影响（路由器的 ARP 过期了，推送的包就到不了手机）。单播的 ARP 探测可以一起配进第 1 条的包匹配。
  - **kario-bsp**：这一部分不要补丁：WCN3990 的固件报 `wowlan`（开机日志），`ath10k_wow_init` 自己把设备设成能唤醒，GIC 的中断能把 CPU 从挂起到空闲里叫醒。以后 SoC 能深睡（§16.16 第 3 条，AOSS、CX 塌缩）时，Wi-Fi 的中断不经 PDC，深睡里可能叫不醒（和 SPMI 那条一样），到时候第 6 步再做一遍。GTK offload（「没做」第 2 条）是唯一要内核补丁的。
  - **看量出来的定下一步**（[47](47-6t-checklist-part1.md) §14.28 第 3、5、6 步和一夜的 [47](47-6t-checklist-part1.md) §14.19 第 2 项）：

    | 量出来 | 说明 | 下一步 |
    |---|---|---|
    | 甲睡成、`wlan0 down` 0、`wow failed` 0 | WoWLAN 好用 | 看下面 Wi-Fi 叫醒的次数；做「没做」第 1 条 |
    | 甲 `wow failed` 不是 0、`wlan0 down` 和挂起次数差不多 | 固件不肯进 WoW，驱动退回断开 | 内核日志那几行交上来，查驱动、固件（kario-bsp）；或者睡着时关 Wi-Fi（Shell 的活，**未实现**） |
    | `wow wakeup failed` 或 `firmware crashed` 不是 0 | 醒来时固件不答，驱动重启 Wi-Fi | `touch /run/phone/wowlan-off` 先用着，内核日志交上来（kario-bsp） |
    | Wi-Fi 叫醒一小时多于 4 次 | 断线叫醒得勤：接入点频繁换组密钥，或者信号弱、信标丢 | 看 iwd 每次是不是重连；是组密钥就做「没做」第 2 条 |
    | 第 6 步关路由器没叫醒 | `disconnect` 没起作用 | 内核日志交上来；推送照旧在维护唤醒时补上 |

- **自测**：没加。模拟的挂起不会被取消，模拟的基带安不安静只在它里面，屏幕上看不出来；单元测试和 `mm-selftest` 测这些。Wi-Fi 的 WoWLAN 也没有：QEMU 不挂起（没有能叫醒它的键，Shell 用模拟的挂起，不碰 Wi-Fi），开发机的网卡 Shell 不去配；单元测试测这些。
- **实测**（照 [47](47-6t-checklist-part1.md) §14.28 填，还没有；报告 011 顺带的 4 次挂起不是这种测量，在 §16.19）：

  | 日期、镜像 | Wi-Fi | 分钟 | 睡成（其中 Wi-Fi 叫醒） | 取消（其中基带） | `wlan0 down` | `install key -110` | `wow failed` | 电源键到亮屏 | 挂起占比 | 掉了 |
  |---|---|---|---|---|---|---|---|---|---|---|
  | — | — | — | — | — | — | — | — | — | — | — |

### 16.18 回 OxygenOS 反复重启（报告 011 §3，2026-11-29）

- **实测**：011-trial（userdata 布局）的 Kario 在 a 槽上，`yocto/fajita-flash.sh -y --stock ~/kario-images/stock-11.1.2.2 restore`（目录里只有 OxygenOS 11.1.2.2 的 `boot.img`、`dtbo.img`）写好了 `boot_a`、`boot_b`、`dtbo_a`、`dtbo_b`，擦了 userdata；接着 `fastboot -w` 报 `/usr/lib/android-sdk/platform-tools/mke2fs failed with status 1`、`fastboot: error: Cannot generate image for userdata`（Debian 的 platform-tools 不带 `mke2fs`，系统的 `mke2fs` 1.47.0 不认 `-E android_sparse`），脚本停下。OxygenOS 反复重启；fastboot 里 `slot-retry-count:a: 0`、`slot-successful:a: no`，`fastboot boot boot.img` 报 `Load Error`。`fastboot set_active a`、重刷 011-trial 以后 Kario 照常起来。
- **推断**（§9「为什么」）：userdata 擦了没有文件系统，OxygenOS 的 fstab 没有 `formattable`，`/data` 挂不上；a 槽的 `system`、`vendor`、`vbmeta` 是 11.1.2.2 以前的版本，和写进去的 `boot` 不配；`Load Error` 是 a 槽的次数用完、被标成了不可启动。
- **改了**（2026-11-29，**未上真机**）：`restore` 一定要 `--stock`，目录里要有同一个包的 `boot`、`dtbo`、`vbmeta`、`system`、`vendor`，写以前照 `vbmeta.img` 核对（摘要、哈希树）；五个写进两个槽，另一个槽先写；备份里原厂的 `boot` 说哪个槽跑过这个版本，就从那个槽起；userdata 擦掉以后写脚本自己做的空 ext4（fstab 说 `formattable` 时只把开头写成 0），做不了就在写以前拒绝；两个槽都 `set_active`；不再用 `fastboot -w`、`fastboot format`（`fb` 一律拒绝）；`-n` 演练也做这些核对（§9、§15.2）。`yocto/fajita-flash-test.py` 的模拟手机：ABL 数次数、退到另一个槽，OxygenOS 照上面的推断起不起；以前的 `restore` 在它上面像报告 011 那样起不来，现在的起来；没有 `mke2fs`、两个版本混着、少一个镜像、哈希树是 0、`vbmeta.img` 描述别的分区、只有 f2fs，都在写以前拒绝。
- **还要手机上看**：`restore` 打出的 OxygenOS 11 的 fstab（`/data` 那几行有没有 `formattable`）；OxygenOS 在脚本做的空 ext4 上起不起得来、加密建不建得上；从 b 槽起来以后基带、Wi-Fi 是不是正常（§9「为什么」第 4 条）。照 §15.2 跑。

### 16.19 报告 009、011：SIM 卡、电话、云端和回 OxygenOS（2026-11-28、11-29）

报告 009（2026-11-28，`400be56`，kario-bsp `f228abe`）刷了测试、日常、GPU、内测四套镜像，trial-ab 没刷（手边没有 OxygenOS 11.1.2.2 的完整包）。报告 011（2026-11-29，`bd0a31d` 的内测镜像，kario-bsp `85b4708`）只带 trial、trial-ab 两套。kario-bsp 每次重新发布成一个提交，旧的提交留在标签上（`pin-f228abe`、`pin-85b4708`）。下面除了写着**推断**的，都是**实测**；邮箱、IP、序列号、网络的名字不抄进来。

- **刷机、开机**：两次都是 userdata 布局；`source.txt` 是那个提交、`no changes`，`PHONE-MODULES: PASS`，`boot_a` 活动、成功。011 的 userdata 分 11 块写，30.6 秒。
- **SIM 卡**：两次开机都不用重启服务，`Modem/0` 直接 `connected`、LTE、中国移动、`packet attached`（008 的内测镜像上插卡没信号、要手工重启 phone-qcom-uim 和 ModemManager，在报告 009 §1，[47](47-6t-checklist-part1.md) §14.26）。011 的开机日志里 uim-select 开了会话，phone-qcom-uim-watch 记 `uim-select: the primary provisioning session is open on slot 1`；pdc-select 还是 `the modem reports no home network of a SIM on qrtr://0: nothing to do`（[47](47-6t-checklist-part1.md) §14.21）。两次都没见 ModemManager 崩溃、重启（[47](47-6t-checklist-part1.md) §14.20）。开着机插拔卡、两张卡没试（[47](47-6t-checklist-part1.md) §14.26）。
- **电话**（009）：听筒打了两通，第一通就有声音（[47](47-6t-checklist-part1.md) §14.20）；电源键挂断、按住屏幕打开触摸 10 秒都对（[47](47-6t-checklist-part1.md) §14.23）；免提没有外放（[47](47-6t-checklist-part1.md) §14.27）。
- **IMS**：009、011 都是 `IMS (VoLTE) registration: registered`；通话走没走 VoLTE 没看（[47](47-6t-checklist-part1.md) §14.21）。
- **触摸屏、键盘**（[47](47-6t-checklist-part1.md) §14.17）：009 用九宫格给闹钟设时间，文字框里横拖光标跟着手指；九宫格上找不到 `@`（2026-11-28 改了），验证码框没看到。011 用全键盘输邮箱、数字键盘输验证码，在页面上右滑返回。
- **提醒滑块、闹钟**（009，[47](47-6t-checklist-part1.md) §14.18）：滑块在静音时闹钟照样响；短按电源键稍后提醒，长按出电源菜单。
- **关机充电**（009）：插着线关机进了充电画面；第一次长按不开机，第二次才开（§16.15）。
- **GPU**（009）：测试、GPU 两套镜像都 `composing with FD630`，`a630_sqe.fw` 5.6 秒加载好；`$W perf` 六轮都没过（§8.1）。
- **Wi-Fi**（[47](47-6t-checklist-part1.md) §14.25）：009 报告说两个频段都连上，5 GHz 那次 Shell 误报「密码不对」（已改；连上的 `AX6000` 在 011 里是 2.4 GHz 的网络）。011 连 5 GHz 次次是 802.11 认证超时（`authentication … timed out`，iwd 的 `connect-timeout`），Shell 说「连接失败，请再试一次」，不再说密码不对；同一台路由器不是 5 GHz 的那个网络连上了。认证超时最可能是 WCN3990 报的 160 MHz（芯片没有），kario-bsp 的补丁（2026-11-30 起在钉的提交里）清掉它；Shell 现在设 Wi-Fi 的国家、说是哪一步，facts 有 `== wifi`（[47](47-6t-checklist-part1.md) §14.25 最后，**未上真机**）。
- **挂起**（011，顺带的，[47](47-6t-checklist-part1.md) §14.28）：熄屏以后 4 次：1 次被基带的通道（IPCRTR）取消，3 次睡成，21 秒、27 秒、1 分 49 秒，叫醒的是插线和移动数据（IPA）。Wi-Fi 一直连着。每次挂起前 Shell 都记 `sleep: Wi-Fi power save was off on wlan0; turned on`：节能模式每次都又关了，谁关的**未查**（§16.17）。推送的连接在一次醒来后断了，2 秒后重连。
- **时钟**（011）：刷机后第一次开机，时钟停在 2026-03-13 约 10 分钟，到 USB 控制台的 `dbg0` 有了载波 timesyncd 才去对时（[47](47-6t-checklist-part1.md) §14.10「时钟」，原因是**推断**）。这段时间登录验证码、XTRA、BeaconDB 都因为证书「还没生效」失败；推送那时已经连上了。
- **云端**：009 的内测镜像那时连不上云主机（443、8790 都超时），账号这些没测。011：推送 `connected=true`；验证码邮件发到了真的邮箱，第一次登录得 403，第二次登录成功；通讯录同步（空的）；防盗锁 `armed`（[47](47-6t-checklist-part1.md) §14.15）；商店装、卸载了一个示例应用（打开那一步日志里没有）；Shell 起了浏览器的网页进程，页面怎样没记（[47](47-6t-checklist-part1.md) §14.29）。
- **相机**（011）：mediad 列出前 imx371、后 imx519 和 imx376（[47](47-6t-checklist-part1.md) §14.35）；没拍照。
- **定位**（011）：gnss-setup 是 `lock mt`；天气要定位，22 秒没定到（时钟还错着，XTRA、BeaconDB 都失败；[47](47-6t-checklist-part1.md) §14.30）。
- **回 OxygenOS**（011）：`restore` 失败，OxygenOS 起不来，`fastboot set_active a` 以后刷回 Kario（§9、§15.2、§16.18）；trial-ab 因此停了。

### 16.20 A/B 布局第一次上手机：两个槽都起不来（报告 015，2026-11-30）

- **实测**：img-015（`4de5581`，开源的产品配置，没有 bring-up 的 USB 控制台，屏幕上也没有开机日志）。刷以前 `current-slot: a`、`slot-successful:a: yes`（011-trial 的 Kario），b 槽没记。照当时的脚本，`--layout ab flash` 把 015 写进两个槽的 `boot`、`system`，擦了 `dtbo_a/b` 和 userdata，`--set-active=a`；`system_a` 第一次写到第 2 块 `Error reading sparse file`（USB 不稳，电脑的 xHCI 崩过两次），之后手工补写了两个槽，另外手工写了 015 的 `vbmeta_a/b`。重启 90 秒后在 fastboot。之后 `fastboot boot` 015、011、009 的启动镜像（不写入）都回到 fastboot；写回 011-trial、写回 OxygenOS 的五个分区、`fastboot format:ext4 userdata` 以后也一样。没拿到失败那次的日志。
- **推断**：起得来的镜像 `fastboot boot` 也起不来，像是两个槽都被 ABL 标成了不可启动（§8.2 第 3 步；2026-11-24、11-29 都见过）：两个槽里是同一个起不来的构建，userdata 也擦了，OxygenOS、userdata 布局的 Kario 哪个都没留下，ABL 无处可退；之后手工写分区不改槽的属性，标记一直在。`fastboot --set-active=b`、`--set-active=a` 清掉它（§8.2 第 3 步）。015 自己为什么起不来，下面比过，不知道。
- **改了**（2026-11-30，**未上真机**）：A/B 布局的 `flash`、`test` 只用一个槽，没标过成功的那个；另一个槽（分区和属性）和 userdata 原样留着，新构建用完次数以后 ABL 退回那里（§15.3，[43](43-phone-partitions.md) §4）；两个槽都没标过成功时拒绝，除非 `--slot`。`fajita-flash.sh slots` 打出槽的状态，`flash`、`test`、`restore` 写以前和设完活动槽以后也打，两个槽都不可启动时说怎么出来。`yocto/kas/ab-debug.yml`：试机的 A/B 镜像带 USB 控制台和屏幕上的开机日志，initramfs 里起不来时停在 USB 串口 shell 上、不重启（`phone.debug=hold`，取自 img-016 的 a3b0dec，§4）。`yocto/fajita-flash-test.py` 的模拟手机：以前的脚本刷一个起不来的 A/B 构建以后停在 fastboot、两个槽都不可启动，现在的退回另一个槽里的 OxygenOS 或 userdata 布局的 Kario。
- **和起得来的启动镜像比**（011-trial 的 `boot-oneplus-fajita.img` 对 015 的 `….abboot`，在电脑上读的，自己写的解包脚本，没有 `unpack_bootimg`）。一样的：头版本 0、页 4096、§1 的各偏移、没有 second；内核后面接的设备树逐字节相同（121 100 字节）；命令行都有 `root=`（ABL 就不加 `skip_initramfs` 和槽后缀，§1）；内核配置除了救援模式要的几项（`USB_STORAGE`、`EXFAT`、16×32 的字体）都一样，`DM_VERITY=y`。不一样的：压缩的内核 15 929 438 → 15 989 580 字节（解开多 128 KiB）；ramdisk 7 247 009 → 9 575 342 字节（initramfs 解开 17.5 → 23.4 MB，多了 `phone-avb`、`phone-rescue` 和救援模式的脚本）；整个镜像 23 187 456 → 25 571 328 字节；命令行 85 → 92 个字符。015 本身核对过的：根描述的签名用 initramfs 里的更新 CA 验得过，照描述算出的根哈希和描述的一样、和镜像里的哈希树对得上，ext4 的超级块正常，`partitions.conf` 是 `slots=abl`、`root=system`、`data=userdata`；initramfs 和 `phone-abslot` 在 sysfs 里按名字找分区（不要 udev），ABL 管槽的这条路不验 vbmeta（所以写不写 `vbmeta_a/b` 都一样）。没找到肯定的错，没有改。
- **还要手机上看**（候选，都**未验证**）：(1) ABL 读不进这个启动镜像，内核根本没跑：比如一加的 ABL 对内核或 ramdisk 有大小上限（015 的 ramdisk 比 011 的大 2.3 MB），它不公开，有没有、多大**不知道**；那样屏幕上不会有内核的字，用 `ab-debug.yml` 的镜像一看便知。(2) `system_a`、`system_b` 是在不稳的 USB 上补写的，没读回核对：dm-verity 验不过时 initramfs 说 `slot a: dm-verity refused it` 或 `its data does not match the root hash`，10 秒后重启（`ab-debug.yml` 的镜像不重启，停在 USB 串口 shell 上）。(3) 内核起来以后很早就崩了：015 的内核还是 `CONFIG_PANIC_TIMEOUT=0`（`phone-pstore.cfg` 的 5 秒是之后加的），panic 以后停住，不会自己回 fastboot，所以 90 秒后在 fastboot 不像这一种，除非看门狗复位了它（**未核实**）。下一次照 §15.3：带 `ab-debug.yml` 构建，只刷一个槽，另一个槽留着 011-trial 那样起得来的 userdata 布局；起不来时拍屏幕（停在 initramfs 时再从 USB 串口 shell 看 `dmesg`），按住电源键重启，直到 ABL 用完次数退回，再从那里 `bringup-log -a` 取 pstore。

### 16.21 userdata 布局刷好后第一次开机，基带起来以后 CrashDump（Honor，2026-12-01）

- **实测**：bring-up 的 userdata 布局镜像（内核 `7.1.0-rc1-sdm845`，固件取自 `qcom/sdm845/OnePlus/enchilada/`），刷好以后第一次开机（initramfs 把 ext4 从 248 460 块扩到 28 836 027 块），systemd 和基带都起来了，之后屏幕上是「QUALCOMM CrashDump Mode」。Honor 照 §8.5 用 bkerler/edl 的 `memorydump` 读了转储（44 个区域，8.1 GB，没有错误）：TZ 日志、内核控制台的最后几行和 PMIC 的复位原因（PS_HOLD 热复位）抄在 [45](45-6t-checklist.md) §14.64；内存里 printk 的环形缓冲区也停在 15.70 s 那一行。pstore 里还有之前那次开机的日志：跑了 198 秒，关机时 `Not all DM devices detached, 1 left`，最后 `reboot: Restarting system with command 'bootloader'`。之前几次 userdata 布局的开机基带都正常。
- **推断**：之前那次开机是 A/B 布局的系统（userdata 布局没有 device-mapper，那个留下的应该是 dm-verity 的根），正常结束。这一次是 SYSTEM_NOC 上某个主设备访问了基带的 mpss（0x92adf300，64 字节），TrustZone 当作致命错误复位，停在转储模式；是哪个主设备要高通的路由表才知道（[45](45-6t-checklist.md) §14.64）。2026-12-28 对准两边的时钟以后知道了是哪一步：ath10k 把 Wi-Fi 固件的内存交给基带的那一刻，和 019c 开机时晚的那种复位是同一件事（[45](45-6t-checklist.md) §14.147）。重复的 handover 那一行每次开机都有，不是原因（[45](45-6t-checklist.md) §14.64）。
- **改了**（2026-12-01，**未上真机**）：崩溃本身那时什么也没改，2026-12-28 的 kario-bsp 0015 把那块内存挪开了。§8.5 写下怎么读 CrashDump，[45](45-6t-checklist.md) §14.64 写下怎么二分；kario-bsp 的补丁 `0004-…` 去掉重复的 handover 那一行（[45](45-6t-checklist.md) §14.64）。
- **还要手机上看**：[45](45-6t-checklist.md) §14.147 的第 4 步；§14.64 的二分不用做了。

### 16.22 短信能发、收不到（报告 017 §9.2，img-017，2026-12-03）

- **实测**：机主那次开机（11:26–11:42）发出一条，`state=sent`；`/var/lib/phone/smsd/log` 里没有一条 `dir=in`，phone-smsd 的 journal 只有启动时的「0 messages」和连上 telephonyd。telephonyd 那时收到短信不记日志，看不出 ModemManager 报没报过。
- **读了**（ModemManager 1.24.2、libqmi 1.38、高通 RIL，§11.1「短信」）：telephonyd 收短信这一路和 ModemManager 对得上：启用基带时 ModemManager 读 SIM 卡（`sm`）和基带（`me`）两个存储，每条发一个 `Added`，收到的标着 received，之后来的每条也这样；telephonyd 收到就读、交给 smsd，smsd 存好以后删；telephonyd 起来时读 `Messages`（和 `List` 一样：ModemManager 的 `List` 只是它自己的单子，不再读一遍基带）。分段的等到齐了再交。对不上的：ModemManager 读不出来时 telephonyd 不再读（改了）；日志里什么也没有（改了）；ModemManager 关基带（飞行模式）时扔掉短信对象、不清 `Messages`，再启用时同样的短信换了新对象再报一遍（telephonyd 认得同一条，测试用的模拟现在也这样）。别人发的、没收全的分段和 SIM 卡上以前的「已发」短信 telephonyd 不删，会一直占着地方。
- **推断**：短信没到 ModemManager，或者到了没交出来。候选：经 IMS 来的短信的确认（补丁 0013）；基带上 class none 的路由；IMS 上的短信服务；都**未验证**。
- **改了**（2026-12-03，**未上真机**）：telephonyd 的日志和再读（[45](45-6t-checklist.md) §14.66）；ModemManager 的补丁 0013；`phone-sms-diag`。测试：`make mm-selftest` 的 `stored_sms_waits_for_smsd`（日志）、`sms_read_again`（两个在旧代码上都失败）、`received_sms_across_airplane_mode`、`sms_diag`（busybox 的 shell 和工具，mmcli 对着模拟的 ModemManager）；`mock_mm.py` 照 ModemManager 1.24 存短信（启用时才报、关基带时扔掉对象）。
- **还要手机上看**：[45](45-6t-checklist.md) §14.66。

### 16.23 还是收不到，ModemManager 的日志不在 journal 里（报告 018 §4.4，img-018，2026-12-14）

- **实测**：两轮 `phone-sms-diag`（IMS 注册着，它的 SMS service 是 `available`；停了 81voltd，IMS 没注册，SMS service 是 `unavailable`；两轮的 `ue-mode-operation` 都是 `csps-1`，也能经 SGs 收）都没收到，那一分钟里 telephonyd、phone-smsd 和 ModemManager 都是 `No entries`，ModemManager 开着 DEBUG 也一行没有。发出去的照常 `sent`。基带的路由：class 0、1 存 `nv` 再通知（ModemManager 设的），class 2 存 SIM 卡再通知，class 3、不带 class 的和 CDMA 的 `transfer-only`。中文短信发出去内容是空的是另一项（UCS2 编码），不在这里。
- **读了**：ModemManager 1.24.2 默认经 syslog（`/dev/log`）写日志；镜像里有 busybox 的 syslogd（poky 的 `packagegroup-core-boot` 推荐 `busybox-syslog`），它起来时把 `/dev/log` 从 journald 手里拿走，ModemManager、dropbear、bluetoothd、dbus-daemon 的日志都只进了 `/var/log/messages`，`journalctl -u ModemManager` 什么也没有，所以两份报告看不出 ModemManager 收到过什么。ModemManager 启用基带时注册 WMS 的事件（`Set Event Report`），失败了只在 DEBUG 里说一句、照样当作注册上了；收到不存的短信、读不出存下的、解不开 PDU 也都只在 DEBUG 里。postmarketOS 在 6T 上用原版的 ModemManager，不设 WMS 的路由；上游 1.24.2 以后收短信这一路没改过。
- **推断**：短信没到 ModemManager，或者到了、丢在只有 DEBUG 看得见的那几步上。候选：WMS 的事件没注册上；`transfer-only` 的短信等的确认没到网络，网络扣着后面的；SIM 卡的 EF_SMSS 里「存储满」的标志立着，网络扣着所有短信。都**未验证**。
- **改了**（2026-12-14，**未上真机**）：ModemManager 以 `--log-journal` 启动（`phone-journal.conf`，构建时查它的 journal 支持编进去了、上游的启动命令没变）；补丁 0025（这几步在默认级别各有一行）、0026（class 3 和不带 class 的存进默认存储再通知）；`phone-sms-diag` 打出 ModemManager 的启动命令、基带的版本和 EF_SMSS 的「存储满」标志，journal 里没有 ModemManager 时读 `/var/log/messages`。测试：`yocto/mm-sms-test.py`（ModemManager 1.24.2 的源码带上层里的补丁，对着替身用 AddressSanitizer 跑；`--without 0025`、`--without 0026` 会失败），`make mm-selftest` 的 `sms_diag`（在旧的 `phone-sms-diag` 上失败）。
- **还要手机上看**：[45](45-6t-checklist.md) §14.66（第 019 轮）。

### 16.24 用户镜像上「重启」后手机没起来（报告 019 §5.7、§4.1、§8.4；2026-12-26 读）

- **现象**（测试的人实测，报告 019 §5.7 第 2、3 步，6T 刷的是用户镜像 `make product PRODUCT_DEV=1`）：电源菜单里的「重启」「手机确实关机，但不自动开机」，要手动按电源键。「关机」：点完马上黑屏，开机要按住电源键「好久」；电脑的内核日志里 USB 设备 13:04:01 断开、13:04:23 又有设备回来（22 秒）。开发镜像上电源菜单的「重启」两次、`systemctl reboot` 一次都回来了（§8.4），都插着线。失败的那次重启没有日志：用户镜像的两份问题报告（12:43 取的）都是刷机后那一次开机的，在这几步之前（`restarts/last.txt`：「that boot: not recorded」；PMIC 的原因 `pon_reason1=0x21`、`on: hard-reset,pon1`：刷机自己的那次重启）。重启是在哪一次开机里、几点、插没插线、屏幕上出现了什么，都没记下。
- **读了**（2026-12-26）：
  - 两种镜像上 Kario 走的路一样：「重启」（点了再确认，或按键 2）往 journal 写 `power: reboot`，跑 `systemctl reboot`（`shell/keys.go` 的 `powerOff`；Shell 配置里的 `Reboot` 钩子是 chroot 套件的，手机上是 nil）。两种镜像上 Shell 都以 root 运行，logind 不管电源键（[28](28-battery.md) §7），所以根本不问 polkit。用户镜像少了或改了的东西（`yocto/kas/product.yml`：`PHONE_BRINGUP`，所以没有 USB 控制台、root 的 SSH、调试用的唤醒锁 `phone-bringup-awake`；`PHONE_BOOT_LOG`；dropbear 只留给开发者通道 `phone-devssh`，默认不启动）都不参与关机；内核、它的命令行、systemd 的配置都一样。
  - 6T 上内核的重启：pm8941-pwrkey 的重启通知把 PMIC 的 PS_HOLD 复位设成硬复位（关机则设成关机），然后走 PSCI 的 `SYSTEM_RESET`；电源菜单不带重启参数，所以 qcom-pon 的 reboot-mode 不给 bootloader 写原因。这样重启以后，PMIC 的开机原因里有 `hard-reset`。
  - ABL 按 PMIC 的开机原因和插没插充电器决定进关机充电还是系统（高通 edk2 ABL 的 `TargetPauseForBatteryCharge`，QCM6490 板子的 ABL 也调它）；它不知道启动的是哪种镜像。一加的 ABL 没公开，那个函数的内容手边也没有：「只有不是硬复位的冷开机才进关机充电」是推断（**未验证**），根据是 6T 做过的事：开发镜像插着线重启都回到了整个系统（§8.4，报告 008、009），报告 019 那次开机之前刷机的重启也插着线，记的是 `on: hard-reset,pon1`（硬复位），起来的也是整个系统。所以重启不会进关机充电，哪种镜像都一样。
  - §4.1 第 2 步（开发镜像：插着线 `systemctl poweroff`，17 秒后 SSH 回来、uptime 0 分钟，然后什么都没了，按住电源键才开机）就是设计如此的关机充电（§16.14，[28](28-battery.md) §10）：PMIC 看到充电器就开机，ABL 进关机充电，开发镜像的 USB 控制台（在 `sysinit.target` 里）起来了，它的调试唤醒锁（只在整个系统里）不起来，所以充电画面熄屏 5 秒后手机挂起，USB 设备跟着没了；开机要按住电源键 2 秒。
  - 用户镜像的关机充电根本没有 USB 设备（只有 Shell 建 gadget，关机充电没有 Shell），所以「关机」后 22 秒电脑看到的设备（§5.7 第 2 步）对不上关机充电；倒是对得上整个系统起来了（§5.2 里刷机重启后 23 秒出现 Shell 的 gadget）。没解释（**未验证**）。
  - 用户镜像不拿调试唤醒锁：开机后过了息屏时间（默认 30 秒）屏幕熄灭，再过 30 秒手机挂起（§5.2 里 USB 设备一来一去）。没人看着时重启好了的手机看起来是关着的，短按一下电源键马上亮。
  - 时钟：刷机后第一次开机（还没存偏移）第一次 NTP 对时把时钟往前拨了 21 小时，Shell 把它当成没操作的时间（`screen off (timeout)` 比 `clock: known (ntp)` 早 9 毫秒）；以后每次开机 phone-clock 都在 Shell 起来之前恢复存下的偏移，所以后来的重启不会这样跳。
- **推断**（**未验证**；没有一个候选得到证实）：那次重启（一）在 PMIC 那里变成了关机（这时开机原因里没有 `hard-reset`），（二）黑着屏卡住了，（三）起来了、没人看时睡了，短按一下叫醒，或者（四）点的不是这一项（§16.14 关机走了重启，这里反过来；那以后点屏要再确认一次，不太可能）。排除了：重启后进关机充电（见上），两种镜像上 Kario 的路不一样，第一次开机的时钟跳变。
- **已知的行为和绕过的办法**（6T 自己的：它的 PMIC 和一加的 ABL）：
  - 插着线（充电器或电脑）关机，手机不会一直关着：PMIC 又开机，ABL 进关机充电（屏幕上电池 5 秒，然后熄屏睡着）；要开机就按住电源键 2 秒（从按下算，叫醒的时间也算在里面，[28](28-battery.md) §10）。要它一直关着：先拔线，再「关机」。
  - 重启应该自己回来，插不插线都一样（开发镜像上回来了，一分钟以内；报告 019 用户镜像上那次看起来没回来，见上）。「重启」一分钟后屏幕还黑着，就短按一次电源键（重启好了又睡着的手机马上亮）；什么都不亮，就按住直到开机，记下按了多久（6T 要按多久没量过；[45](45-6t-checklist.md) §14.164 量它）。
- **改了**（2026-12-26；单元测试 ✓，旧代码上不过；QEMU 上 `make product` 的用户镜像 ✓，`make yocto-reboot-test` 每项 PASS，旧代码上 `said`、`record` 不过、重启本身也回来了；**未上真机**）：
  - phone-lastboot 在关机时停下的那一刻记下 systemd 走的是哪种关机（`reboot.target` 或 `poweroff.target` 的 start 任务：重启或关机），并写进 journal：`phone-lastboot: this boot ended as it should: shutting down to restart`。下一次开机拿它和 PMIC 的开机原因对：重启以后 PMIC 不是靠它的硬复位、而是冷开机的，就是变成了关机；关机以后 PMIC 复位了手机，就是变成了重启。这时那次开机的 journal 一行写 `phone-lastboot: the boot before: shut down to restart, but the phone powered off and was started again by the power key`（或 by a charger），`phone-lastboot show`、问题报告的 `restarts/last.txt`（`normal (shut down to restart; instead: power-off)`）和问题报告的附注都这么说（[17](17-app-sandbox.md) §5.2）。
  - Shell 自己的重启（恢复出厂、自测的）现在往 journal 写 `restarting: …`，systemd 拒绝时也写；以前只在 `/run` 里的 `shell.log`，重启就没了。
  - QEMU：`make yocto-reboot-test`（[13](13-prototype.md) §5：在构建出的镜像上、`make product` 的也行，从电源菜单「重启」；机器必须回来，不能停）和 `make yocto-lastboot-test` 的 `restart-asked` 检查。
- 这些改动都不在一加 6T 的板级文件里：是 phone-lastboot、Shell 和 QEMU 测试的。
- **又看到了**（报告 019b ★6 和 §5.2，019b 的用户镜像，机主）：开机向导走完（中文，设了锁屏 PIN）以后，从电源菜单「重启」「变成了关机」（「重启还是关机」）；手动开机，先几次出现 ★1 的 bootloop 画面（给 cdsp 上电时整机复位，另一项），然后是锁屏、没有向导。还是没有日志：§5.7 的问题报告没取，插没插线也没记。
- **再读**（2026-12-27，wt-rebootpoweroff，任务里的三条线索）：
  - 019b 的两个镜像对比：启动镜像只差 initramfs 里的两个程序（`phone-avb`、`phone-rescue`，每次构建各自编出来的）；根文件系统只差 bring-up 的那几样（USB 控制台、root 的 SSH、bring-up 的唤醒锁、屏幕上的开机日志、几个测试单元）和 dropbear 起不起。内核、模块、命令行、systemd 的配置都一样，重启的路径也一样（上面）。
  - （a）冷开机进关机充电：高通公开的 ABL（`UpdateCmdLine.c` 的 `TargetPauseForBatteryCharge`，和 LK 的 `target_pause_for_battery_charge` 同一条规矩，那里的注释说重启是「带 PON 硬复位位的冷启动」）只在冷开机、没有硬复位位、不是电源键开的、开机原因是 `PON1` 或 `USB_CHG`、插着充电器时进关机充电。一加的 ABL 没公开；它也是这条规矩是推断的（开发镜像插着线重启回来时是 `androidboot.mode=normal`），**未验证**。所以复位手机的重启后面不会是关机充电；变成了断电、又插着线的重启后面会是：充电器把手机开起来，关机充电的画面 5 秒后熄灭，在用户看来就是「重启把它关了」。这是候选，没有证实。
  - （b）给 bootloader 的原因：电源菜单的重启不带参数（`systemctl reboot`），qcom-pon 的 reboot-mode 什么都不写（6T 的 PMIC 节点只有 `mode-bootloader` 和 `mode-recovery`），高通判断关机充电时也不读它（只看 PMIC 的开机原因和充电器）。要写一个（`reboot normal`）得在 kario-bsp 的设备树里加 `mode-normal`，也改不了 PMIC 说的话：不是办法。
  - （c）用户镜像的关机：没有开发镜像不跑、只有它跑的东西（6T 上数据不加密，锁屏 PIN 的密钥关机时不碰，里面没有 TEE）。两个镜像进内核重启时都还绑着一个 USB gadget：用户镜像是 Shell 的网络 gadget；开发镜像的 bring-up 控制台关机时从来不停（它的单元 `DefaultDependencies=no`、没有 `Conflicts=shutdown.target`，systemd 不管它）。bring-up 的唤醒锁在关机时没有关系：Kario 不用内核的 autosleep，只有 Shell 让手机睡，而它很早就停了。
  - 两个镜像的 journal 都留在盘上（`/var/log/journal`），可问题报告里只有这一次开机的（`journal.txt`），开发者账号又读不了系统的 journal：用户镜像上拿不到出了问题的那次重启的 journal。
- **改了**（2026-12-27，wt-rebootpoweroff；单元测试和生成器的测试 ✓，旧代码上不过；QEMU 上用户镜像的配置（`yocto/kas/product.yml`）✓，见下；**未上真机**）：
  - 刚重启过的关机充电开机进系统（[28](28-battery.md) §10「刚重启过」）：`phone-charger-generator` 问 `phone-lastboot asked`（上一次启动是为哪种关机而关的，读 phone-lastboot 的记录，在 `phone-lastboot boot` 跑以前），回答 `restart` 就不动默认目标，往内核日志写 `phone-charger-generator: androidboot.mode=charger, but the boot before was shut down to restart: booting the system`。这次开机 `phone-lastboot` 那一行说 `shut down to restart, but the phone powered off and was started again by a charger (USB)`。每块板子都这样；记录在崩溃记录目录里（`de` 类），数据加密、那时还锁着的板子照旧进关机充电。
  - 问题报告里多了 `journal-before.txt`：上一次启动的 journal 的最后 10000 行（[27](27-usb-typec.md) §4），关机那一段就在里面。
  - QEMU：`make yocto-reboot-test` 的第二部分（[13](13-prototype.md) §5）：一块盘，这次写进去；从电源菜单「重启」，让 QEMU 在客机重启时结束（`-action reboot=shutdown`），像 6T 的 PMIC 断电那样；带 `androidboot.mode=charger`（照 6T 的 ABL 的写法）的一次开机必须到 Shell，从那里关机以后的下一次必须是关机充电。每项 PASS；换回旧的生成器，重启以后那次开机进了关机充电，那次开机的三项失败。每项 PASS；换回旧的生成器，重启以后那次开机进了关机充电，那次开机的三项失败。
- 这些改不了的：没插线、变成断电的重启还是关着（没有东西把手机开起来），卡住的重启还是卡着。下一轮的步骤能把这两种和修了的那种分开：每次之后的问题报告（[45](45-6t-checklist.md) §14.169）。
- **还要手机上看**：[45](45-6t-checklist.md) §14.169（019c 这一轮；它代替 §14.164）。
