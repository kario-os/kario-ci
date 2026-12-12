# OnePlus 6T（fajita）：Kario 的第一台真机

> 一加 6T（骁龙 845，代号 fajita）上跑 Kario：买什么，手机怎么准备，镜像怎么构建，先用 `fastboot boot` 试、再刷入，没有串口怎么调试，开机后先查什么，怎么回到 Android，还有什么没做。设备支持照 Nura（原 postmarketOS，2026-09 改名）的做法：内核、配置、固件、声音配置都取自 Nura 用的同一份，见 §12。
> 状态：在开发机上（2026-11-18，RHEL 8，x86-64，kas-container）构建出了启动镜像和 userdata 镜像（§4，SKU `oneplus-fajita-t9`，镜像里的 `sku.json` 是这台手机的屏幕和 4.5 倍）。检查过：`unpack_bootimg` 读出的头（版本 0、页 4096、偏移、命令行）；启动镜像里的内核逐字节就是 `Image.gz` 接上 6T 的设备树（`dtc` 读出 “OnePlus 6T”、S6E3FC2X01 面板）；Kario 配置片段的 134 项在最终的内核配置里一项不少；根文件系统里该启用的服务都启用了，设备树点名的每个固件文件都在；`e2fsck` 没有问题；sparse 镜像还原后与 ext4 一样；`phone-abslot` 在磁盘镜像上测过（kario-bsp 的 `tests/abslot-test.py`），`fajita-flash.sh` 对着假的 fastboot 跑过。2026-11-21 一台 6T 在另一台电脑上做了准备（§9.1：分区备份，OxygenOS 11 上 TWRP 用不了，`boot_a` 里是 Nura 的启动镜像），2026-11-22 起 Kario 在它上面跑过：先是 Nura 上的 chroot；2026-11-24 第一次刷整机固件（`0befb13` 的镜像），刷入成功，开机每次都回到 fastboot，原因当天在手机上查明：ABL 追加的 `root=` 让内核挂上了 Android 的 system 分区（改法在 §1「为什么要 initramfs」，怎么查的、下次起不来照做，在 §8.2）；同一天改过的镜像（`d4856a3`）起来了，之后 2026-11-25 到 11-29 又刷了几轮（报告 006、007、008、009、011；011 是 `bd0a31d` 的内测镜像，那天还试了一次回 OxygenOS，没成，§9），都记在 §16。6T 的机器、内核、固件和高通的胶水 2026-11-27 起在 kario-bsp 里，镜像照 `yocto/kas/phone-fajita.yml` 钉的提交构建（§10）。除了 §9.1、§16 和各节写明了报告号的，本文关于手机上行为的说法都**未上真机**；要到手机上核对的事列在 §14。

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
- 键盘：**蓝牙键盘**。USB-C OTG 键盘现在用不了：主线设备树里 6T 的 USB 只做设备（`dr_mode = "peripheral"`），手机也不给 VBUS 供电；改成主机模式又会丢掉 §7 的 USB 控制台。Shell 一侧已经会当主机（放行、VBUS 预算、锁着时插上的键盘只输 PIN 码，[27](27-usb-typec.md) §2.1），6T 还缺（**未实现**，内核和板子文件在另一个仓库里改）：dwc3 改成 `dr_mode = "otg"` 加 `usb-role-switch`，PMI8998 的 Type-C 口驱动（主线的 `qcom_pmic_typec`，`CONFIG_TYPEC_QCOM_PMIC`；它在用的内核版本里认不认 PMI8998 要核对，**未验证**）和设备树里的 `usb-c-connector`（`data-role`、`power-role` 都是 `dual`，端点连到 dwc3），PMI8998 的 VBUS 稳压器（`CONFIG_REGULATOR_QCOM_USB_VBUS`，compatible 同样要核对）当它的 `vbus-supply`，内核另开 `CONFIG_USB_DWC3_DUAL_ROLE`、`CONFIG_USB_XHCI_PLATFORM`、`CONFIG_USB_HID`、`CONFIG_HID_GENERIC`（U 盘还要 `CONFIG_USB_STORAGE`）；之后板子文件写 `[usb] host = true`、`vbus_ma = 500`，记进 `unverified`。§7 的 USB 控制台占着设备控制器的时候插键盘会怎样（口当主机时控制台断开，拔掉后要回来）要在手机上看（**未上真机**）。
- 一根能传数据的 USB-C 线，一台装了 `fastboot` 和 `adb`（android-tools）的 Linux 电脑（§3.5 的备份还要一个 6T 的 TWRP 镜像；一台 OxygenOS 11 的 6T 上 TWRP 起不来，改用 Nura 的启动镜像，见 §9.1）。回 OxygenOS 的 `restore` 不再用 `fastboot -w`（报告 011 那次就是它在 Debian 的 platform-tools 上做不出 userdata 的文件系统），userdata 的空 ext4 由脚本用电脑上的 `mke2fs`（e2fsprogs）做，见 §9。
- 一张 SIM 卡。中国的运营商大多要 VoLTE 才能打电话（联通、电信关了 2G、3G）。中国移动的卡上 IMS 注册上了、听筒通话有声音（报告 009，§11），通话走没走 VoLTE **未验证**（§11.1，试法在 §14.6）。试通话另要第二部手机当对方。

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
yocto/fajita-flash.sh backup twrp-fajita.img
```

`twrp-fajita.img` 是能在 OxygenOS 11 上 `fastboot boot` 起来的 6T 的 TWRP（twrp.me 的 fajita 页，或 XDA 上社区维护的版本）。脚本 `fastboot boot` 它，只在内存里跑，手机上什么也不写；经 TWRP 的 adb 逐个 `dd` 出分区，每个都和手机上的 SHA-256 对一遍；写 `SHA256SUMS` 和 `phone.txt`（序列号、时间、`boot` 是不是 OxygenOS 的）；最后回到 fastboot。默认放在 `~/kario-phone-backup/oneplus-fajita-<序列号>/`，不在仓库里；**再拷一份到别的盘或网盘**：它是这台手机的 IMEI 和校准数据唯一的副本。已经有备份时脚本什么也不做，不会拿后来改过的手机覆盖它。

`test`、`flash`、`restore` 都先核对这份备份（同一个序列号、本机独有的七个分区都在、每个文件的 SHA-256），对不上就拒绝，手机上什么也不写，并说缺什么（比如 `it has no oem_dycnvbk.img, oem_stanvbk.img`：2026-12-05 以前做的备份只有前五个，照下一段新做一份）；缺 `boot`、`dtbo`（手机那时已经丢了它们，§9.1）只提醒：回 OxygenOS 写的是 OxygenOS 完整包里的镜像（`--stock`，§9），不从备份写回。

这一步对着模拟的手机测过（`yocto/fajita-flash-test.py`，在 `make test` 和 CI 里），**未上真机**。

#### 基带自己写 EFS 的镜像以前：新做一份备份（机主 2026-12-05；计划 018 起）

到 017b 为止，6T 上的 rmtfs 是只读跑的（meta-qcom 的 `rmtfs -r -P -s`）：基带往 `modemst1`、`modemst2` 这些分区写的东西只留在 rmtfs 的内存里，分区一直是 Android 留下的样子，每次开机基带都从那里开始，`phone-qcom-pdc` 激活的运营商配置、telephonyd 设的附着接入点重启就没了（§14.70、§14.72）。kario-bsp 的补丁打进去以后（`phone-qcom-rmtfs-writable`，计划 018），rmtfs 照 Android 那样可写（`rmtfs -P -s`），基带经它写自己的分区：`modemst1`、`modemst2`，备份 EFS 时 `fsg`、`fsc`，也可能写一加的两个 `oem_*`（基带写了哪几个手机上还没看过）。基带写坏了，能退回的只有一份备份，所以第一次刷这样的镜像以前新做一份，七个分区一起。

什么时候做：手机上还是 017b、017 或更早的镜像时（rmtfs 只读，没人写这几个分区，从开着的系统上拷出来的就是一致的一份；报告 017 就是这样从 016 上拷的），或者在 Nura 启动镜像的调试 shell 里（§9.1，那里没有 rmtfs）。**不要**在 rmtfs 可写的镜像开着时做：基带可能正在写，拷出来的 `modemst1`、`modemst2` 不是同一时刻的。先看 rmtfs 怎么跑的，再拷（USB 控制台的 SSH，§7；序列号是 `fastboot getvar serialno` 报的，Kario 里同一个号在 `/proc/cmdline` 的 `androidboot.serialno=`；旧的备份改个名留着，不删）：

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

一台 6T（OxygenOS 11.1.2.2）上这一步做不了：TWRP 3.7.0_9 `fastboot boot` 以后崩溃进了 EDL，别的镜像被 bootloader 拒绝。那台手机的备份改在 Nura 启动镜像的调试 shell 里用 `dd` 做，见 §9.1；脚本还不会走这条路（**未实现**）。

## 4. 构建

```
make yocto-doctor WORK=$HOME/yocto/fajita-work
make yocto-build WORK=$HOME/yocto/fajita-work KASFILE=yocto/kas/phone-fajita.yml SKU=oneplus-fajita-t9
```

- 先 `make yocto-doctor`：构建缺了就不行的（podman 或 docker、kas-container、rootless podman 的 subuid 和 subgid、不比 go.mod 旧的 Go、GCC 14、cargo、openssl、磁盘）缺一样就标 MISS、以 1 退出，见 [13](13-prototype.md) §5.1。go.mod、go.sum 改过时，`make yocto-build` 先重新生成 Go 模块清单（要联网）。

- SKU `oneplus-fajita-t9` 是这台手机当九宫格直板用（[24](24-sku-framework.md) §7.4）：它生成 `phone-sku` 的 `sku.json`（Shell 按 1080×2340 的屏幕、4.5 倍画，上下各留 80 行给刘海和圆角）和 kas 覆盖（机器 `oneplus-fajita`；整机用内核自己的设备树，不叠加覆盖层）。整机没有 `make sku` 的固件包，构建出来的镜像直接刷（§5、§6）。
- kas 文件沿用 `phone-qemuarm64.yml` 的发行版和软件包，去掉 A/B 系统槽、dm-verity 和 wic 磁盘（userdata 布局里没有；A/B 布局见这一串的最后一条），加 meta-qcom。上游各层的提交固定在 `phone-qemuarm64.yml` 里，和 QEMU 镜像用同一套（之后的 wrynose 让 udev 依赖 iproute2-devlink，最后要 bash，GPL-3.0）。并发（`BB_NUMBER_THREADS`、`PARALLEL_MAKE`）不再固定为 16，按这台机器的处理器和内存算（`make yocto-doctor` 打出来，`YOCTO_JOBS=` 可改，[13](13-prototype.md) §5.1）；8 核 15 GB 的机器上另加的 ncurses、zstd 单线程和不编 pzstd 没有采用，原因也在那里。
- `PHONE_BRINGUP = "0"`（local.conf 或 kas 覆盖）构建不带 §7 调试手段的镜像。
- GPU 的测试镜像：再加 `KASEXTRA=yocto/kas/paint-gpu.yml`，phone-paint 开机就在 GPU 上合成（[42](42-gpu-rendering.md) §3；起不来或用着出错时照旧用 CPU 画），别的和这个 SKU 的镜像一样（只多 `sku.json` 的 `"paint_gpu": "compose"`），SKU 不变；手机上照 §8.1 查。
- 网页视图（2026-11-28 起，§14.29）：SKU 写了 `web = true`，生成的 kas 覆盖包含 `yocto/kas/webview.yml`：WPE WebKit 2.52.6 和 phone-webview（meta-webkit 固定在 `0546cc09`，QEMU 网页镜像用的那个提交），浏览器和应用里的网页都靠它；以前的 6T 镜像没有，浏览器什么也打不开。网页在 CPU 上画（`web_gpu = false`）。带它的 6T 镜像 2026-11-29 构建过（img-011，`bd0a31d`，下面的表后），刷进了手机（报告 011），在手机上打开网页**未上真机**（§14.29）：要多编 WebKit 和 GStreamer 的几个部分，慢得多，根文件系统展开从 722 MiB 长到约 969 MiB；Mesa 和 QEMU 网页镜像一样带回配方默认的 Wayland、X11、Vulkan、zink、virtio 几部分（WPE 经 Mesa 的 Wayland EGL 画），加在 6T 的 freedreno 上，哪些在 6T 上用不到、能去掉**未验证**；A/B 布局的 `system_a`、`system_b` 放不放得下还没在手机上读过，照 §15.1 第 2 步核对（`fajita-flash.sh` 写之前也按 `partition-size` 核对）。
- 开机时屏幕上没有内核和 systemd 的输出、也没有光标（2026-11-26 起，报告 007，§16.13）：从引导程序的画面一直到 Shell 的开机动画。要看开机日志就加 `KASEXTRA=yocto/kas/boot-log.yml`（设 `PHONE_BOOT_LOG = "1"`，命令行多一个 `console=tty0`），它和 `PHONE_BRINGUP` 无关；串口（`console=ttyMSM0`）、pstore 和 journal 两种镜像里都有完整的日志。
- 内核模块的签名密钥：`make yocto-build` 先跑 `make ota-keys`，没有时在 `$WORK/ota-keys/` 里生成 `kernel-modules.pem`（不进 git，和更新密钥放在一起）；内核只认它，镜像构建时核对每个模块（§8.3）。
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

给内核命令行加几个词或去掉几个词、只起这一次（工厂模式的 `kario.factory=1`，§14.24；二分用的 `module_blacklist=…` 和 `qcom_scm.download_mode=full`，§14.64；浸泡把 `phone.gui=1` 换成 `phone.soak=140`，§14.38），用 `boot-with`：

```
yocto/fajita-flash.sh -n boot-with kario.factory=1    # 只打印新的命令行和那条 fastboot boot
yocto/fajita-flash.sh boot-with kario.factory=1
```

它在临时目录里拷一份 `test`、`flash` 用的启动镜像，只改头里的命令行（版本 0 的头，第 64 到 575 字节，头里的 id 不算这一段）：镜像自己的命令行在前，后面接要加的词，每个一次；核对过拷贝除此以外每个字节都和镜像一样，`fastboot boot` 它，用完删掉。不要 `unpack_bootimg`、`mkbootimg`，也不用自己填偏移。它什么也不写：不擦 dtbo，不设活动槽，所以 ABL 要起的槽被标成了不可启动时它拒绝（`Load Error`，先 `test` 一次，§8.2）；手机上要已经有起得来的 Kario（刷过的 userdata 布局；A/B 布局当前槽里是这个构建）。和 `test` 一样先要 §3.5 的备份，也一样核对镜像是 Kario 给 6T 的。写成 `-词` 的是从命令行里去掉这个词（整个词一样才算，出现几次去几次），其余的词按镜像里的顺序不动；§14.38 的浸泡就是 `boot-with -phone.gui=1 phone.soak=140`。Kario 用的内核参数没有以 `-` 开头的，所以 `--` 不是转义，它是去掉一个叫 `-` 的词，命令行里没有，拒绝。要加的词命令行里已经有、要去掉的词命令行里没有、同一个词又去又加、给了两次的词、单独一个 `-`、带空格或引号的词、不是可打印 ASCII 的词，合起来超过头里的 511 字节，都拒绝，什么也不起。起来以后 `cat /proc/cmdline` 里有加的词，没有去掉的词。对着模拟的手机测过（`yocto/fajita-flash-test.py`），**未上真机**。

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

测试者的步骤（018：**只 `fastboot boot`，手机上什么也不写**；都**未上真机**）：

1. 照 §6 刷 018（`boot_a`、`boot_b` 里是 Kario 的启动镜像），确认 Kario 照常起来、§3.5 的备份在；在 Kario 里记下 `cat /proc/cmdline`（ABL 直接起 Kario 时的命令行，第 5 步对照）。
2. 在构建 018 的那个构建目录里 `make yocto-fajita-uboot`（同样的 `WORK`、`KASFILE`、`SKU`），最后一行是 `fajita-uboot: ok …`；`yocto/fajita-flash.sh -n uboot-test` 演练一次。
3. 手机进 fastboot（关机后按住音量下和电源），`yocto/fajita-flash.sh uboot-test`：它核对镜像是 Kario 给 6T 的 U-Boot，要 §3.5 的备份和 SDM845 的手机，打出两个槽的状态，ABL 要起的槽标成了不可启动就拒绝（先 `test` 一次，§8.2），然后 `fastboot boot` 一次。手机上什么也不写，槽的属性也不改。
4. 屏幕上应该依次看到：ABL 的解锁警告；U-Boot 的输出：`kario_boot: started by ABL (boot state orange, slot _a), boot_a on scsi <N>`、`kario_boot: slot a (successful)`、`kario_boot: slot a: <验证的结果>`（手机上的 vbmeta 还是 Android 的，这里是验不过的原因，不是 `verified`）、`kario_boot: boot state orange`、`kario_boot: the bootloader is unlocked, the system cannot be trusted: ABL has warned`、`kario_boot: command line: …`；然后 Kario 起来。拍下屏幕，记下从 `fastboot boot` 到 Shell 出来用了多久。
5. Kario 起来以后：`cat /proc/cmdline` 里有 `androidboot.verifiedbootstate=orange`、`androidboot.slot_suffix=_a`、`androidboot.vbmeta.digest=…` 和 ABL 的别的 `androidboot.*`（如 `androidboot.serialno=…`），和第 1 步的对照，记下少了、多了哪些词；设置里的锁状态还是已解锁；屏幕、触摸、声音、基带照常（同一个内核、同一个设备树，U-Boot 只改 `/chosen` 和内存）。再重启：不经 U-Boot、照常从 `boot_a` 起 Kario。
6. 起不来时（屏幕黑着、停在 U-Boot 的某一行、或者 `… powering off in 30 s` 以后关机）：记下最后一行、拍照，长按电源键强制重启，ABL 照常从 `boot_a` 起 Kario（什么也没写）。把照片、`fajita-flash.sh` 的输出（第 3 步打的槽状态在里面）交回来。

第二步（把 U-Boot 写进 `boot_<槽>`）**没做，不要刷**：Kario 的内核要先在它旁边有个地方（机主待定，建议同一个 `boot_<槽>`：U-Boot 在前，Kario 的启动镜像在后，一个 vbmeta 的哈希管两者）；Kario 的 vbmeta 在 6T 上放哪还没定（ABL 读 `vbmeta_<槽>`，一加解了锁的 ABL 怎么对待别人的链式 vbmeta 不知道，6T 也没有 `vbmeta_system` 分区）；`fajita-flash.sh` 要在记过一次成功的 `uboot-test` 以后才写它；RAUC 要写合起来的镜像。在那以前 `kario_boot` 拒绝装着它自己的 `boot_<槽>`。也还没做：U-Boot 读音量键（`BUTTON_GPIO`）、U-Boot 的 USB fastboot（没有 UFS 后端）、锁着时的退路（把 GPT 里的槽标成不可启动、重启到另一个槽；解了锁的 6T 上不会走到）。

## 6. 刷入

```
yocto/fajita-flash.sh flash
```

先要有 §3.5 的备份；让基带自己写 EFS 的构建（rmtfs 不带 `-r`，计划 018 起）另要备份里每个分区完整的一份（§3.5 最后一段）。`boot` 和 `userdata` 要来自同一个构建目录：Kario 的内核强制 lockdown（integrity），只加载用这个构建目录的密钥签名的模块（§8.3）；镜像构建时已经核对过 userdata 里的模块和启动镜像里的内核是一对。

依次：擦 `dtbo_a`、`dtbo_b`；`boot_a` 和 `boot_b` 都写 Kario 的启动镜像（bootloader 退回另一个槽时还是 Kario，一位 6T 用户就遇到过没标“成功”的槽冷启动退回了 OxygenOS）；写 userdata 的 sparse 镜像；把当前槽设为活动（两种布局都是：ABL 清掉不可启动的标记、重给 7 次，Kario 起来后 `phone-qcom-abslot` 标成功，§1）；重启。每个镜像都按 `fastboot -S 64M` 分块发，一次下载最多 64 MiB（`--chunk` 改大小，比如 `--chunk 16M`）：2026-11-24 那台 6T 上，原来的 `-S 512M`（bootloader 一次最多收 512 MiB）在第一块传到 471 MB 时 USB 断了（`Write to device failed in SendBuffer()`），`-S 64M` 分 8 块、22.5 秒就写完了（2026-11-29 的 656 MiB 镜像分 11 块、30.6 秒，报告 011）。小块每次只多一个来回，几十毫秒的事；比 64M 更小也行，64M 是那台手机上试成了的。`-s` 选手机，`-d` 换镜像目录，`-n` 只打印。

要写、要擦的分区来自板子文件（`sku/boards/oneplus-fajita.toml` 的 `[partitions]`，[43](43-phone-partitions.md) §2）。写之前脚本先用 `fastboot getvar partition-size:<名字>` 读出每个要写、要擦的分区多大，没有这个分区或镜像放不下就什么也不写；演练（`-n`）先列出要写的每个分区、哪个文件、多大，再列出 fastboot 命令。`persist`、`modemst*`、`fsg`、`fsc`、基带和引导链的分区在任何路径上都不写，板子文件怎么写都一样。刷完在备份目录里记下布局（`kario.txt`）。`--layout ab` 刷 A/B 布局：先照 §15 查过再用；它只写一个槽，另一个槽和 userdata 都不碰（§15.3）。

第一次开机：initramfs 按名字找到 userdata、读写挂上（§1），systemd 把 ext4 长到整个 userdata（`x-systemd.growfs`），`phone-qcom-abslot` 标槽，然后 Kario 的界面出来。

## 7. 调试控制台

没有串口（6T 的调试串口只在主板测试点上），调试走 USB 线。`PHONE_BRINGUP = "1"`（机器的默认值）时镜像里有 `phone-bringup`：

- 开机早期绑定一个 USB 设备（`kario-bringup`，1d6b:0104），带两个功能：CDC-ACM 串口（手机上是 `ttyGS0`，root 自动登录）和 CDC-NCM 网卡（手机上是 `dbg0`，地址 172.16.42.1，给电脑分 172.16.42.11–20）。它先占了 USB 控制器，Shell 自己的 USB 共享这时不工作；它不叫 `usb0`，Shell 给 USB 链路设的防火墙不管它。
- 电脑配置了这个 USB 设备时（插着电脑、电脑认了它）持着唤醒锁 `phone-bringup`，手机不休眠，USB 控制台不会断；拔掉线、只插充电器时放开，手机照常睡（`phone-bringup-awake`，2026-11-26 改；插着电脑时持着锁，报告 008 的 facts 有 `wake locks: phone-bringup`；拔线以后放不放开**未上真机**；以前开机就持着、一直不放，一夜没电，§16.12）。`/usr/libexec/phone-bringup/awake check` 说现在该不该持、为什么。
- 屏幕上的开机日志不在这里：它另由 `PHONE_BOOT_LOG` 管（§4），bring-up 镜像默认也不在屏幕上写日志。
- 内核日志：设备树里有 ramoops 区（`sdm845-oneplus-common.dtsi` 的 `ramoops@ac300000`，4 MiB：控制台 256 KiB、崩溃记录每条 256 KiB、ftrace 256 KiB、pmsg 2 MiB，带 16 字节的 ECC；2026-11-24 照 `sdm845-7.1-rc1-r0` 读的），内核开着 `CONFIG_PSTORE_RAM` 和 `CONFIG_PSTORE_CONSOLE`，上一次开机的控制台和崩溃日志热重启后还在（6T 上**未核实**）；每次开机 phone-lastboot 把它们拷进 `/var/lib/phone/crashes/<那次启动的 boot id>/`、清空 pstore，设置 › 关于手机 › 「上次重启」据此显示上一次是怎么结束的（§14.52）；journal 也存在 userdata 上。initramfs 的那几行（`phone-initramfs:`，§1）也在里面。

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

待机报告（`phone-dev standby-report`，2026-12-05 起的镜像，[28](28-battery.md) §5.2；**未上真机**）和截屏、问题报告一样答应 root，一夜的做法见 §14.19 第 2 项。截屏和问题报告在这里不要开发者模式（2026-12-03 起构建的镜像，报告 017 §4.3；**未上真机**）：USB 控制台占着控制器，开发者模式要的信任的数据线在这种镜像上根本不会有，所以 `phone-dev screenshot`、`phone-dev bugreport` 答应 root（[27](27-usb-typec.md) §4）。在串口控制台上跑，文件存在手机上，打出它在哪；电脑上取回：`scp root@172.16.42.1:/var/lib/phone/dev/screenshot-*.png .`。经 SSH 直接取也行：`ssh root@172.16.42.1 phone-dev screenshot > shot.png`、`ssh root@172.16.42.1 phone-dev bugreport > bugreport.zip`（标准输出不是终端时照旧给字节）。`/dev/fb0` 截不到画面：渲染器经 KMS 显示自己的帧缓冲（`paint/src/kms.rs`），`/dev/fb0` 是内核的 fbdev 模拟，不是面板上的那块。手机上没有叫 `kario` 的命令；电脑上的 `kario device bugreport` 走开发者通道（开发者模式加信任的数据线，`10.71.0.1`），只在没有 USB 控制台的镜像（`PHONE_BRINGUP = "0"`）上有。更早的镜像上这两条照旧拒绝（「developer mode is off on the phone」）。

lockdown（integrity）下没签名的模块加载不了；debugfs 只有只读的文件读得到（比如 `wakeup_sources`），可写的、带 ioctl 或 mmap 的都不行：要用它们得换一个不带 `phone-lockdown.cfg` 的内核（§8.3）。

root 没有密码，谁有线谁就是 root：这是开发镜像，只在调试时用。`PHONE_BRINGUP = "0"` 的镜像里没有这些（dropbear 和空密码是 `phone-qemuarm64.yml` 的设定，所有开发镜像都有）。

SSH 的主机密钥在第一次有人连时生成，放在 `/var/lib/dropbear`（[43](43-phone-partitions.md) §3.3）：userdata 布局的根就在 userdata 上，每次刷完都是新的（电脑上 `ssh-keygen -R 172.16.42.1`）；A/B 布局上它在数据分区里，只刷 `system_a`、`boot_a` 或系统更新时不换。img-017 和以前的镜像在 A/B 布局上往只读的 `/etc/dropbear` 里写，写不进，dropbear 没有密钥，SSH 一连就断（`kex_exchange_identification: Connection reset`，串口 shell 能用，报告 017 §6）。改了以后 QEMU 的 A/B 盘上 ✓（2026-12-04，`make yocto-userdata-test` 的 `ab-ssh`、`ab-ssh-again`：经 SSH 登录，重启以后同一把主机密钥；改以前的镜像两项都失败），**未上真机**。

## 8. 先查什么

| 项 | 怎么看 | Nura 上 |
|----|--------|---------|
| 启动 | `dmesg \| grep phone-initramfs`：`command line:`（整条命令行，ABL 追加的在后面）、`the root file system: /dev/sdaNN, the partition userdata`、`starting /sbin/init`；`findmnt /` 是那个 `sdaNN`、`rw`；`sed 's/androidboot.serialno=[^ ]*/androidboot.serialno=<serial>/' /proc/cmdline` 记下来（ABL 追加了什么）。起不来时照 §8.2 | — |
| 模块 | `cat /sys/kernel/security/lockdown` 是 `[integrity]`；`/usr/libexec/phone/module-check.sh` 打出 `PHONE-MODULES: PASS`；`dmesg \| grep Lockdown:` 里没有 `unsigned module loading is restricted`；`lsmod` 里有 `qcom_q6v5_mss`、`ath10k_snoc`、`snd_soc_sdm845`（§8.3） | — |
| 屏幕 | 开机时屏幕上没有文字（§4、§16.13）：引导程序的画面以后黑一阵，然后是 Kario 的开机动画；`dmesg \| grep -i -e dsi -e dpu` | 能用 |
| 按键 | 电源键、音量键：`cat /proc/bus/input/devices`（pm8941_pwrkey、gpio-keys），界面有反应 | 能用 |
| 触摸屏 | `cat /proc/bus/input/devices` 里有 Synaptics 的触摸屏（RMI4，编进了内核）；`journalctl -u phone-display \| grep -e touchscreen -e "input:"`：phone-paint 的 `touchscreen …: x …, y … on a 1080x2340 panel` 和 Shell 的 `input: touchscreen added`；点、拖、划照 §14.17 | 能用 |
| 槽 | `phone-abslot status`：这次的槽 `successful` | — |
| Wi-Fi | `ip link` 里有 `wlan0`；设置 › Wi-Fi 连一个网络；`dmesg \| grep regulatory` 里没有 `failed to load regulatory.db`（cfg80211 编进了内核，开机时只读一次，从 initramfs 读，现在它在 initramfs 里） | 能用 |
| 蓝牙 | `journalctl -u phone-qcom-btaddr` 给了地址；设置 › 蓝牙配对键盘 | 能用 |
| 调制解调器 | `cat /sys/class/remoteproc/*/state`（running）；`systemctl status rmtfs tqftpserv phone-qcom-uim`；`mmcli -L` | 能用 |
| SIM | `mmcli -m 0`；`qmicli -d qrtr://0 --uim-get-card-status` | 能用 |
| 短信 | 发一条、收一条（信息应用）；`mmcli -m 0 --messaging-list-sms`；收不到时 `phone-sms-diag`（§14.66） | 能用 |
| 数据 | 设置里开移动数据；`mmcli -m 0` 的承载、`ip addr` 里的 rmnet 接口 | 能用 |
| 通话 | 打出、接听；听筒有没有声音、对方听不听得见，免提、静音（[20](20-audio.md) §10 末尾的清单）；`cat /run/phone/audiod-ucm.json` 是当前的 UCM 设置，`journalctl -u phone-audiod` 里看 `call routing` | 能用（Nura 用 callaudiod 切换声音路由） |
| 声音 | `aplay -l`；`systemctl status phone-audiod`（开机后第一次启动时它经 alsaucm 跑 UCM 配置的引导序列、设好 HiFi 和扬声器，放到 `hw:0,2`）；按键音、铃声从扬声器出来；`aplay -D plughw:0,2 <wav 文件>` | 能用 |
| 电池 | `cat /sys/class/power_supply/*/capacity`；充电时 `status`（电量计和充电器编进了内核，开机就在，§8.3）；充满时拔插充电器，插上时屏幕亮（充电器的 `online` 说了算，§16.11） | 能用（没有 Dash 快充） |
| 休眠 | 拔掉 USB 线（或 `systemctl stop phone-bringup-awake`），息屏后等它睡，按电源键唤醒；`cat /sys/power/suspend_stats/success`；一夜的耗电照 §14.19 | 能用 |
| 关机、重启 | 拔着 USB 线 `systemctl poweroff`，手机关住；插着线关机，手机由充电器开起来，进关机充电（只有电池的画面，拔线就关，[28](28-battery.md) §10）；`reboot` 以后 `journalctl -b -1 \| grep -i watchdog` 写着 30 秒，`journalctl --list-boots` 里没有多出来的短启动（§14.10） | — |
| 时钟 | `phone-clock show`（RTC 的 `since_epoch`、存着的偏移、RTC 加偏移离系统时钟多远）；`cat /sys/class/rtc/rtc0/hctosys` 是 1（RTC 编进了内核，§8.3）；`journalctl -u phone-clock`；关着 Wi-Fi、不插 SIM 卡重启，时间还对（§14.10，[28](28-battery.md) §6） | 不联网开机是 1970（chroot 套件那次看到的，[41](41-design-gaps.md) §11） |

“Nura 上”一栏是 Nura 设备页的说法，不是 Kario 的结果；Kario 在整机上看到的记在 §16（§16.9 起：开机、模块、槽、电源键叫醒、关机、看门狗、蓝牙、移动数据、充电；§16.19：SIM 卡、听筒通话、IMS 注册、触摸屏、提醒滑块、Wi-Fi、GPU），别的**未上真机**。

### 8.1 GPU：phone-paint 在 Adreno 630 上合成

下表前三项上了真机（2026-11-28，报告 009，`400be56`）：GPU 测试镜像开机就在 GPU 上合成（`composing with FD630`，没有 `MESA-LOADER` 那几行），`a630_sqe.fw`、`a630_gmu.bin` 开机 5.6 秒就从 initramfs 加载上，没有 `-2`；测试镜像上 `$W perf` 的 GPU 几次也在 Adreno 上画（下面的门槛）。报告 008 的 GPU 测试镜像（`008/009-gpu`，2026-11-27）GPU 没起来，退回 CPU 画；沙箱和固件是那以后改的（[42](42-gpu-rendering.md) §4、§5）。其余几项**未上真机**。phone-paint 默认用 CPU 画（板子文件写着 `paint_gpu = "off"`，[42](42-gpu-rendering.md) §3）；设 `PHONE_PAINT_GPU=1` 后在 GPU 上合成（[42](42-gpu-rendering.md)；QEMU 上只用软件 GPU 验证过）。用 `phone-fajita.yml` 构建的镜像带 freedreno 版的 Mesa（42 §5）。经 USB 控制台（§7），在上面那些不开它都查过以后。打开它（连同下面几项要用的逐帧记录）：

```
mkdir -p /etc/systemd/system/phone-display.service.d
printf '[Service]\nEnvironment=PHONE_PAINT_GPU=1 PHONE_PAINT_TRACE=1 PHONE_PAINT_STEPS=/run/phone/steps.jsonl PHONE_PAINT_DUMP=/var/lib/phone/frames.jsonl\n' \
  > /etc/systemd/system/phone-display.service.d/gpu.conf
systemctl daemon-reload && systemctl restart phone-display
```

GPU 的测试镜像（§4 的 `KASEXTRA=yocto/kas/paint-gpu.yml`）开机就在 GPU 上合成，不用这个 drop-in 打开：drop-in 里去掉 `PHONE_PAINT_GPU=1`，只留逐帧记录的三个变量；要和 CPU 路径比（§14.3、§14.4 的量法）就写 `PHONE_PAINT_GPU=0`，量完删掉。

| 要确认的 | 怎么看 | 算确认了 |
|----|--------|---------|
| 镜像默认走 GPU（只对 GPU 的测试镜像） | `grep paint_gpu /usr/share/phone/sku.json`；没有 drop-in 时开机，`grep 'phone-paint: gpu' /run/phone/gui.log`；再用 drop-in 写 `PHONE_PAINT_GPU=0`、重启 phone-display，看同一行和 `PHONE-GUI-READY` | `"paint_gpu": "compose"`；没有 drop-in 时有 `composing with`；`PHONE_PAINT_GPU=0` 时没有 `gpu:` 一行，features 里没有 `gpu`（环境变量优先） |
| 镜像里有带 freedreno 的 Mesa，GPU 固件在开机时加载 | `ls /usr/lib/gbm/dri_gbm.so`；`grep -c FD_MESA_DEBUG /usr/lib/libgallium-*.so`（构建时已经查过，[42](42-gpu-rendering.md) §5）；`dmesg \| grep -i -e a630 -e gmu -e zap -e adreno` | 文件在，计数不是 0；开机五六秒时（msm 绑定、内核的 fbdev 第一次打开 card，还在 initramfs 里）就有 `loaded qcom/a630_sqe.fw from new location`、`loaded qcom/a630_gmu.bin`，整个开机没有 `failed`、`-2` 或 zap 的错误。2026-11-27 起 GPU 的固件也在 initramfs 里（[42](42-gpu-rendering.md) §5，报告 009 上 5.60 s 加载）；报告 008 的那几个镜像开机那次是 `a630_sqe.fw failed with error -2`，到渲染器打开 card 才加载上 |
| EGL 和 GBM 在 card 的 fd 上起来 | `grep 'phone-paint: gpu' /run/phone/gui.log`；`grep -e MESA-LOADER -e 'EGL is not initialized' /run/phone/gui.log`；`journalctl -b -u phone-display \| grep PHONE-GUI-READY` | `composing with` 后面是 freedreno 给 Adreno 630 的名字（比如 `FD630`），不是 softpipe 或 llvmpipe；没有 `MESA-LOADER: failed to retrieve device information` 和 `EGL is not initialized`（报告 008 的 GPU 测试镜像就是这样退回 CPU 的：沙箱挡住了 Mesa 找设备，[42](42-gpu-rendering.md) §4；报告 009 上是 `FD630`、没有这两行）；features 里有 `gpu` |
| 按面板的刷新率翻页 | 打开主菜单、移动焦点、打开再关掉一个应用、滚动设置；然后 `grep 'motion:' /run/phone/gui.log \| tail -3` 和 `tail -1 /run/phone/steps.jsonl` | 转场和滑动里 `a frame every p50` 约 16.7 ms（60 Hz），`later than a frame and a half` 很少；最后一行的 `flips` 里完成的翻页最多比要求的少一个 |
| 带 freedreno 的沙箱 | 上面那行 `PHONE-GUI-READY`；`journalctl -b -k \| grep -i -e seccomp -e landlock`；`journalctl -b -u phone-display \| grep -e 'renderer restarted' -e crashed` | features 里有 `sandboxed landlock seccomp gpu`；没有把它杀掉的拒绝，也没有重启 |
| 设 `PHONE_PAINT_GPU=1` 后没有退步 | 再走一遍 §8 的屏幕和按键，再加：来短信的横幅、选项菜单（Tab）、相机取景、电源键灭屏再点亮、设置 › 辅助功能的颜色反转和颜色校正开了再关、放大（两个音量键一起按住 3 秒）开了再关、通话界面；然后 `grep -e 'drawing on the CPU' -e 'gpu:' /run/phone/gui.log` | 看起来都和 CPU 路径一样（滤镜和放大镜也在 GPU 路径上，[42](42-gpu-rendering.md) §4.2）；只有 `composing with`，从来没有 `drawing on the CPU from now on` |
| 出错时回到 CPU | 上面几项做完以后，drop-in 加 `PHONE_PAINT_GPU_FAIL=300`，重启 phone-display，打开主菜单、进出几个应用，直到下面那行出现；`grep -e 'failing on purpose' -e 'drawing on the CPU' /run/phone/gui.log`；然后从 drop-in 删掉它 | `failing on purpose at frame 300 (PHONE_PAINT_GPU_FAIL); drawing on the CPU from now on`；之后屏幕照常画、按键照常有反应，渲染器没有重启（[42](42-gpu-rendering.md) §7 的故意失败，这次在真的 GPU 上） |
| 翻页没被拒 | 上面几项做完以后 `grep 'page flip' /run/phone/gui.log` | 什么都没有；有的话是第一次被拒时内核看到的（`likely:` 几行，[42](42-gpu-rendering.md) §4.3），照 §14.4 再查 |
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

前提：手机没设锁屏密码、屏幕开着（操作从待机界面开始）。按键和触摸是渲染器自己放的，从放出的时刻算，不含内核和蓝牙键盘那一段，也不用接键盘。结果在手机的 `/var/lib/kario-test/results/<这次>/`：`perf.txt` 是表，`perf-<路>-<大小>.json` 是每次的数字（[23](23-renderer-protocol.md) §3.1），`perf-<路>-<大小>.log` 是那次的 `journalctl -u phone-display`，`perf-<路>-<大小>.inputs.jsonl` 是那次每个上屏的输入一行（`PHONE_PAINT_INPUTS`：毫秒、各段、`show` 的各段，产生的时刻 `at`（`CLOCK_MONOTONIC` 的毫秒），转场途中按下的键有 `moving`），`perf-<路>-<大小>.dump.json`、`perf-<路>-<大小>.allocs.pprof` 是那次的 Shell 放完操作时写的 dump 和分配的 profile（Go 的垃圾回收：§14.32，[37](37-motion.md) §7），`times.txt` 有每次的秒数；`--perf-env '变量=值 …'` 给每次的 Shell 多加环境变量（比如 `GODEBUG=gctrace=1`）。表的每一行一次：`drawn` 是实际走的路（要了 GPU 却没起来时写 `cpu`）和画面大小；`frame ms`、`key ms`、`touch ms` 是 p50/p95/p99；`late/drop` 是动效里晚了、丢了的帧；`start ms` 是最慢的冷启动；`gate` 是这一行过没过。过不了的项、没放完的操作另起一行说明，转场途中按下的键另起一行（`keys made during a transition`，个数和 p50/p95/p99）；按键、触摸的 p95 按段各一行（`by part`：Shell 读到、Shell 的循环、应用、Shell 发出帧、渲染器读到、上屏 `show`），`show` 再按它自己的段各一行（`show p95 by its part`，§14.3）；超过 50 ms 的输入按最耗时的段数一行，其中 `show` 最耗时的再按 `show` 里最耗时的段数一行；`page flips:` 一行是翻页本身（§14.3）；`gl:` 一行是 GL 的渲染器（应该是 Adreno，不是 llvmpipe），最后一行 `PASS` 或 `FAIL`（退出码 0 或 1）。没有样本的项（比如没有触摸屏的板子）算没量到，这一行不算过。表和 JSON 记到 §16 新的一节（日期、提交、镜像），数字填进 [42](42-gpu-rendering.md) §10 的表；照它们定 `paint_gpu`（上一段）。

平时用手机时也能看：`phone-shell --dump` 让渲染器把从这次 Shell 启动以来的数字（真的按键和触摸，带内核的时间戳）写进 `/run/phone/paint-stats.json`，`/usr/lib/phone/renderer --stats` 排成表。只想换个大小看一眼：照上面 `gpu.conf` 那样在 drop-in 里加 `PHONE_PAINT_TARGET=480x640`（或 `640x480`；`@2` 是缩放，默认 2；比面板大时不管它，日志里说一句）。chroot 的套件也有这一步（`$K perf`，Shell 照 `shell-start` 那样起），GPU 固件的问题见 §14.4。

开发机：`tools/perf/host.sh`（先 `make build`、`make paint`）跑同样的六次：Shell 的设备模式，phone-paint 无头（`PHONE_PAINT_HEADLESS=1`），像面板那样画、没有翻页，上屏是画完的时刻，GPU 是这台机器的（常是 llvmpipe），表和 JSON 在 `build/perf/`，每次的 Shell 的 dump 和分配的 profile 也在（`<路>-<大小>.dump.json`、`.allocs.pprof`），`perf.txt` 末尾几行是 Shell 的垃圾回收（`tools/perf/gc.py`，[37](37-motion.md) §7）。它只证明这一套能跑、数字齐全，数字不代表手机。默认的六次之后还有一次 `idle`（2026-12-08，熄屏时的唤醒预算，[28](28-battery.md) §3「熄屏时的唤醒预算」）：Shell 照样起来，不放操作、不保持亮屏，自己熄屏 20 秒后数 Shell 和它起的每个进程 300 秒里每分钟醒几次（`tools/perf/idle.py`），对着 `tools/perf/idle-budget.txt`，表在 `idle.txt` 和 `perf.txt` 末尾，超了预算 host.sh 也退出 1；`--runs idle --idle 120` 只跑这一次、数 120 秒。手机上的这一项是 `$W wakeups`（§14.58）结果里的「budget」一节。加 `--paced` 时只跑 CPU 的两次，phone-paint 把帧交给一块没有设备的模拟面板（`PHONE_PAINT_HEADLESS=paced`）：帧走实时显示的那套循环，按面板当时的刷新率每个周期交出去一张，所以动效挡住输入时量得出来（[37](37-motion.md) §2.6）。加 `--vblank` 时也只跑 CPU 的两次，模拟面板像 6T 的那样翻页（`PHONE_PAINT_HEADLESS=vblank`）：只有 60 Hz 一种刷新率（Shell 要别的时拒绝），一次只挂一个翻页，翻页在下一个 60 Hz 的垂直消隐完成、带完成的时刻，所以 `show` 的各段（等上一次翻页、等这一次翻页）和 `page flips:` 一行都量得出来（§14.3）。这两种跑法默认只跑 CPU，`--runs` 也可以给 GPU 的（比如 `--runs "soft-target soft-full"`）：GPU 画进几张当 GBM 缓冲用的纹理，上屏这一步（画了多少、交出的各段）也量得出来（[42](42-gpu-rendering.md) §4.4）。带触摸屏的 SKU（默认的 `oneplus-fajita-t9` 就是）上放操作、又没读输入设备时，渲染器报一块放出来的触摸屏、没有键盘（`input`，`kind` 是 `touchscreen`，`name` 是 `played`，`ok` 是 false），Shell 和在 6T 上一样当它是没有键盘的手机（有焦点的输入框下面出屏上键盘），开发机上放的就和 6T 上一样：报告 009 每次都有的 `touch p95: not measured` 和 `line 47: no screen com.phone.messages/list` 是这样在开发机上复现、改掉的（§14.3）。每次也写 `<次>.inputs.jsonl`。QEMU 的整机镜像上：把 `tools/phone-chroot/on-phone.sh` 和 `tools/perf/gate.play`（改名 `perf.play`）放进 `/var/lib/kario-test/kit/`，`KARIO_TARGET=whole sh /var/lib/kario-test/kit/on-phone.sh perf`（**未验证**：没在 QEMU 上跑过）。放另一套操作：`$W --play 文件 perf`（套件先带上它）、`tools/perf/host.sh --play 文件`；和安卓按键机比较时放的是 `tools/android-compare/tasks.play`（[40](40-testing.md) §8）。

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

**每一项都过了以后**（要 `raster` 的还要 §14.4 的 L2 那几项），把它定成这块板子的默认，不再靠 drop-in 或 `paint-gpu.yml`：`sku/boards/oneplus-fajita.toml` 里改成 `paint_gpu = "compose"`（或 `"raster"`），注释里写上日期和量到的数；`tools/sku_test.py` 的 `test_paint_gpu` 现在要求所有 SKU 默认都不开，跟着改；[42](42-gpu-rendering.md) §3、§10 和 [37](37-motion.md) §5 第 8 条说「所有板子都是 `off`」的地方一起改。然后 `make sku-gen SKU=oneplus-fajita-t9`、照 §4 构建、§6 刷入；chroot 的套件由 `tools/sku.py files` 生成 `sku.json`，`$K push` 带过去。`PHONE_PAINT_GPU=0` 仍然能在一台手机上关掉它（环境变量优先）。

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

   `console-ramoops-0` 是失败那次的控制台：`Kernel command line:`、`phone-initramfs:` 那几行、最后是怎么结束的。2026-11-24 那次它有 55 562 字节，ECC 改正了 5 个字节、434 块改不回来，有乱码，可 `Kernel command line:`、`Run /bin/init` 和 Android 的 init 的报错都读得出来。`dmesg-ramoops-*` 只在 oops、panic 以后才有（那时的内核是 `CONFIG_PANIC_TIMEOUT=0`：panic 以后停住，不自己重启；§14.52 以后的镜像 panic 5 秒后自己热重启）。`ls` 是空的：要么那次 Kario 的内核根本没跑，要么 ramoops 没留下来（长按电源键的复位会不会清掉它**未核实**）。`/tmp/cmdline.txt` 里 Kario 那一段后面的都是 ABL 加的（2026-11-24 的结果在 §1）；新启动镜像的 initramfs 也把整条命令行写进日志（`command line:` 那一行）。两个文件照 §9.1 的办法用 `nc` 传回电脑。系统起得来时同样的东西在 `bringup-log -a` 里。
3. `fastboot boot` 什么镜像都是 `Load Error`：多半是 ABL 把槽标成了不可启动（连续失败用完了次数；A/B 布局里也可能是 initramfs 交出去的好槽，第 1 步）。`fastboot getvar current-slot`，再 `fastboot getvar slot-unbootable:a` 和 `fastboot getvar slot-retry-count:a`（当前槽是 b 就问 b）；是 `yes` 和 `0` 就 `fastboot set_active a`：ABL 清掉标记、给它 7 次，`fastboot boot` 又能用（2026-11-24 就是这样恢复的；2026-11-29 回 OxygenOS 反复重启以后也是，§9）。`yocto/fajita-flash.sh slots` 一次打出 `current-slot` 和两个槽的 `unbootable`、`retry-count`、`successful`（不写手机）。两个槽都是 `unbootable yes`（报告 015，§16.20）：`fastboot --set-active=b`，再 `fastboot --set-active=a`，两个槽都清掉标记、都有 7 次，a 活动，a 用完了 ABL 退回 b；然后 `fajita-flash.sh slots` 应该是两个槽都 `unbootable no`、`retry-count 7`。手工写过分区以后也这样做一遍。userdata 布局的 `test`、`flash` 每次都先把当前槽设为活动，A/B 布局的设它用的那个槽（另一个没标过成功时先设另一个，§15.3），`restore` 两个槽都设一遍；三个都在写以前和设完以后打出槽的状态。
4. QEMU 上的对照（`make yocto-userdata-test`，2026-11-24 在构建机上跑过，2026-11-25 又跑过，约 3.5 分钟）：4096 字节扇区的 SCSI 盘上摆着 6T 的分区名（`boot_a/b`；`system_a/b` 上没有文件系统；`userdata` 是镜像的根文件系统，加上 6T 的 `/init` 链接和 fstab 的 `/` 行），命令行末尾照那次的样子模拟 ABL：`androidboot.*` 里夹着指向这块盘的 `system_a` 的 `root=PARTUUID=…`；另一次是不带 `root=` 的命令行，再加上 `skip_initramfs rootwait ro init=/init androidboot.slot_suffix=_a`。经 initramfs 两次都找到 `/dev/sda5`、读写挂上，systemd 按 fstab 的 `/` 行把文件系统长满分区，自测的第一个用例过了；不带 initramfs（以前的启动镜像）时，没有追加的那次内核自己按 `root=PARTLABEL=userdata` 挂上、自测也过了，追加了的那次内核去挂 `system_a`，`VFS: Unable to mount root fs`（这块盘上它是空的；手机上是 Android 的系统，跑起了它的 init），这次开机在内核 panic 时就结束。2026-11-30 起后面多了意外关机的两次开机（[43](43-phone-partitions.md) §8.7），整个测试约 8.5 分钟。

### 8.3 内核模块：lockdown 下只加载签了名的

Kario 的内核都强制 lockdown（integrity，`phone-lockdown.cfg`；6T 的基础配置是 Nura 的，本来就这样，原来 Kario 的片段没有定下它）：内核只加载带签名、签名的密钥的证书它自己带着的模块。模块在安装那一步签名（先去掉调试信息：打包不动签了名的模块），用构建目录的密钥 `$WORK/ota-keys/kernel-modules.pem`：`yocto/ota-keys.sh` 生成（`make ota-keys`，`make yocto-build` 先跑它），不进 git；`phone-kernel.inc` 把它放到 `certs/kario-modules.pem`（`CONFIG_MODULE_SIG_KEY`），内核编进去的就是它的证书。

2026-11-24 第一次整机开机（`d4856a3` 的镜像，[41](41-design-gaps.md) §18）一个模块也没加载，每次都是 `Lockdown: modprobe: unsigned module loading is restricted`：没有 RTC、电池、充电器、声卡；`qrtr` 是模块，`tqftpserv` 报 `socket(AF_QIPCRTR): Address family not supported`，调制解调器的 remoteproc 也是模块，`rmtfs` 报 `Failed to get rprocfd`；`uim-select` 每两秒要一次 qrtr、等满 60 秒，排在它后面的 Shell 晚了一分钟才上屏；「VPN（设备）」的 `netlink receive: no such file or directory` 也是它：Shell 的按应用防火墙要 `nft_ct`，加载不了时 nf_tables 回 `ENOENT`（WireGuard 本来就编进了内核）。原因（读构建机上的文件，**实测**）：1094 个模块都签了名，签名的却是 bt-work 那次构建时内核自己生成的密钥（序列号 `53:01:12:ad…`），刷进去的内核是 fajita-work 编的，只带它自己生成的那把（`5b:c1:aa:4a…`）。两个构建目录共用 sstate：fajita-work 的模块包（`do_package_write_rpm`）是从 bt-work 留下的 sstate 取的，启动镜像却用 fajita-work 自己编的内核做；内核自己生成的密钥每次构建都不一样，又不在任务签名里，sstate 分不出来。内核把「没签名」「没有这把密钥」「算法不认识」报成同一句话，所以看起来像没签名。打包没有去掉签名（OE 不 strip 签了名的模块）。

现在（构建过、QEMU 上验过；2026-11-26 整机上看到了（报告 007 的基本检查）：`nft_masq` 和它要的模块带着内核验得过的签名加载上，去掉签名的那份被拒，`/sys/class/rtc/rtc0/hctosys` 是 1）：

- 密钥固定在构建目录里，它的校验和进了内核任务的签名：密钥不同，sstate 里就是不同的内核和模块，不会再配错。代价：各个构建目录的密钥不同，内核（QEMU 的也是）不再在构建目录之间共用 sstate，每个构建目录自己编一次。
- 镜像构建时核对（`phone-modsig.bbclass`，`files/phone-modsig-check.py`）：根文件系统里每个 `.ko` 都在启动镜像里那个内核的版本目录下、带签名、用构建目录的密钥签的、验得过，那个内核也带着这把密钥的证书；不然 `do_image_qa` 失败（`modules-signed`）。`d4856a3` 的镜像过不了：1094 个模块都是 `signed by a key the kernel does not have`。`yocto/modsig-test.py` 测它（`make test`、CI）；`scripts/yocto-check.py` 另外拦住让内核自己生成签名密钥的配置。
- 编进内核的（`phone-fajita.cfg`）：6T 一直有、用户态一开始就要、又不带固件的。IPC 路由 `qrtr`、它到 DSP 的通道 `qrtr-smd` 和 DSP 启动时要问的 PD mapper（rmtfs、tqftpserv、基带的 QMI 客户端一起来就开 qrtr 套接字，是模块时每开一个都要加载一次）；PMIC 的 RTC `rtc-pm8xxx`（内核在用户态之前按它设时钟，`hctosys` 是 1，phone-clock 不用等）；电量计 bq27411（`bq27xxx_battery` 和它的 I2C 部分）、PMI8998 的充电器（`qcom_smbx`）和它读的 ADC（`qcom-spmi-rradc`），Shell 一起来电池就在。
- 照旧是模块（签了名）：要从根文件系统加载固件的，调制解调器和各个 DSP（remoteproc）、IPA、Wi-Fi（ath10k）、视频（venus）、声卡：编进内核的话，它们会在根文件系统挂上以前、从 initramfs 里要固件，只要一次。还有用到时才加载的 `nft_ct`、NAT（Shell 的防火墙、热点，nf_tables 自己加载）。WireGuard 本来就编进了内核（`phone-vpn.cfg`）。
- 查（整机）：`cat /sys/kernel/security/lockdown` 是 `[integrity]`；`/usr/libexec/phone/module-check.sh` 重新加载一个模块（默认 `nft_masq`）和它依赖的，内核验过签名（没有 `E` 污染），它的副本后面多一个字节（内核找不到签名）就被拒绝（`Operation not permitted`），打出 `PHONE-MODULES: PASS`，模块留成原来的样子；`modinfo -F signer nft_masq` 是 `Kario kernel modules (development)`。QEMU 的开机自测每次先跑它（`make yocto-selftest`）。
- QEMU 的内核（linux-yocto 6.18）原来既没有模块签名，也没有 lockdown，连 securityfs 都没有（读不出 lockdown 的级别，`module-check.sh` 第一次就因此失败）；`phone-lockdown.cfg` 给所有 Kario 的内核，QEMU 的开机自测现在也在 lockdown 下跑（2026-11-25：`PHONE-MODULES: PASS`，整套自测通过）。

### 8.4 屏幕上是「QUALCOMM CrashDump Mode」

这是引导固件的崩溃转储模式。固件的下载模式开着时复位（panic 后的重启，或内核卡死后硬件看门狗的复位；TrustZone 也可能自己把看门狗的复位当成崩溃），它就停在这里，留着内存等人转储，USB 上是 `05c6:900e`（QUSB_BULK），等电脑来读（§8.5）。Kario 什么都不在跑，手机一直停着，直到有人按住电源键。机主用镜像 016 的手机就停在过这里，谁也说不出为什么（那个内核 `CONFIG_PANIC_TIMEOUT=0`，也没有卡死检测）；[41](41-design-gaps.md) §13 的黑屏也是。有了 §14.63 的 kario-bsp 补丁，6T 的内核开机就把下载模式关掉，panic 5 秒后自己重启回 Kario，下一次开机存下内核的日志；那以后这个画面应该只在卡死、一直到硬件看门狗复位时出现，或在旧镜像上（是不是这样见 §14.63，**未上真机**）。出现时：

1. 把整个屏幕拍下来（固件写在上面的几行不在任何文件里）。记下时间、出事前手机在做什么（亮屏还是熄屏、通话、充电、屏幕上的应用），起来以后记下镜像（`cat /usr/share/phone/source.txt`）。
2. 手边有电脑时 `lsusb | grep 05c6`（应该是 `05c6:900e`），先照 §8.5 把内存转储下来再做第 3 步：只读，不要 firehose 引导程序，复位以后就没了。不用 MSM 下载工具，也不用 edl 的写入命令（§3.4）。
3. 重启：拔掉 USB 线，按住电源键直到出现 bootloader 的标志（像出 EDL 那样最多 40 秒，§9.1；不行就电源 + 音量上 20 秒）。别用别的办法断电：ramoops 在内存里。
4. Kario 起来以后先读这次开机存下的东西，别的都放后面：
   - 有 phone-lastboot 的镜像（§14.52）：设置 › 关于手机 › 上次重启（连下面那一行一起拍），再 `kario device bugreport`（开发者模式，[27](27-usb-typec.md) §4）：它打出 `last restart:` 和内核的那一行，zip 里的 `restarts/last.txt` 第一行就是它，下面列出崩溃那次启动的文件。或者经 USB 控制台（§7）：`phone-lastboot show; tar czf /tmp/crash.tgz /var/lib/phone/crashes`。
   - 在它之前的镜像（016 和更早）：systemd-pstore 已经把 pstore 里的东西挪到了 `/var/lib/systemd/pstore`：`ls -lR /var/lib/systemd/pstore; tar czf /tmp/crash.tgz /var/lib/systemd/pstore`。
   - 两种都要：`journalctl -b -1 -o short-iso > /tmp/journal-1.txt`（崩溃那次启动的日志，写到 userdata 上的那么多）和 `dmesg | grep -i -e ramoops -e pstore > /tmp/ramoops.txt`（这块区域的 ECC 错误说明复位没把它完整留下）。
5. 带回来：照片、zip 或 `/tmp/crash.tgz`、`/tmp/journal-1.txt`、`/tmp/ramoops.txt`（经 USB 控制台的网络 `scp root@172.16.42.1:/tmp/crash.tgz .`，§7），文本里的序列号照 §8.2 那样遮掉。什么都没存下（上次重启是「断电」，目录是空的）说明结束这个模式的那次复位没保住内存：也记下来，它回答 §14.63 第 4 步。

### 8.5 读 CrashDump：内存转储（Honor 的办法）

停在 900e 的手机讲 Sahara 的内存调试（memory debug）协议：引导固件自己报出一张内存区域表，电脑照表一块块读，不要 firehose 引导程序，也不往手机写任何东西。2026-12-01 Honor 这样读了一次 CrashDump，几分钟就知道是谁让手机停下的（§14.64、§16.21）。以后看到「QUALCOMM CrashDump Mode」都这样读，读完再做 §8.4 的第 3 步。

1. 电脑上（不进镜像）：把 [bkerler/edl](https://github.com/bkerler/edl)（GPLv3，Python）装进一个 venv。让普通用户能打开 05c6 的设备：`/etc/udev/rules.d/51-qcom-edl.rules` 写一行 `SUBSYSTEM=="usb", ATTR{idVendor}=="05c6", MODE="0666"`，再 `sudo udevadm control --reload; sudo udevadm trigger`。
2. 在一个新目录里（比如 `dump-20261201-1246`）跑 `edl.py memorydump`（Honor 用的命令）。它先列出区域表，再把每个区域存成一个文件；看到全部读完、没有报错再往下走（Honor 那次：44 个区域，共 8.1 GB）。下面的文件名以工具列出的为准。
3. 依次读四样东西：
   - TrustZone 的诊断日志，在 OCIMEM 的 0x14693000。OCIMEM 从 0x14680000 起，共 256 KiB，日志在 OCIMEM 那个文件的 0x13000 处：`dd if=OCIMEM.BIN bs=4096 skip=19 count=8 2>/dev/null | strings -n 6 > tzdiag.txt`（没找到就 `strings -n 6 OCIMEM.BIN | grep -e NOC -e Fatal` 搜整块）。看 `Fatal Error:` 和它前面几行：`SYSTEM_NOC ERROR`、`CONFIG_NOC ERROR` 是片上总线的错误（怎么读见 §14.64），`XPU` 是内存保护，`WDog` 是看门狗。方括号里是开机以来 19.2 MHz 计数器的值，除以 19 200 000 得到秒；内核比它晚起大约 4 s（引导固件的时间）。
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

- **TWRP 用不了**：TWRP 3.7.0_9 能 `fastboot boot`，可在 OxygenOS 11 上起来后崩溃，第一次直接进了 EDL（USB 上是 `05c6:900e`，QUSB_BULK）；TWRP 3.6.2 和 LineageOS 22.2 的 `boot.img` 被 bootloader 拒绝（`Failed to load/authenticate boot image: Load Error`；那时 `dtbo_a`、`dtbo_b` 已经擦了，是不是这个原因没有查清）。所以这台手机上 §3.5 的 `backup TWRP.img` 和 §9 的 `restore-efs TWRP.img` 都**用不了**；别的 TWRP 版本没有试。
- **`fastboot fetch` 不支持**（`Unable to get max-fetch-size`）：不启动另一个内核，就读不出分区。
- **能用的是 Nura 的启动镜像**：`fastboot boot` Nura v26.06 给 6T 的 `boot.img`（主线内核 `7.1.0-rc1-sdm845`，头版本 0），只在内存里跑，进了 postmarketOS initramfs 的调试 shell：USB 网卡上手机是 `172.16.42.1`，电脑分到 `172.16.42.2/24`，telnet 23 端口，root，没有密码。在这个 shell 里用 `dd` 读分区、`nc` 传到电脑，做完了备份；同样的办法能写回去。userdata 上装着 Nura 时，同一个启动镜像起来的是 Nura 本身，用它的 SSH 也一样（**未试过**）。
- 这个 initramfs 里没有 `/dev/block/by-name/`，分区是内核编号的 `sdX`，这台手机上是：`persist`=`/dev/sda2`、`modemst1`=`/dev/sdf2`、`modemst2`=`/dev/sdf3`、`fsg`=`/dev/sdf4`、`fsc`=`/dev/sdf5`、`boot_a`=`/dev/sde11`、`boot_b`=`/dev/sde39`、`dtbo_a`=`/dev/sde18`、`dtbo_b`=`/dev/sde46`。编号可能随内核变：每次读写以前先核对 `grep PARTNAME /sys/class/block/<名字>/uevent`。每个 LUN（`sda`…`sdf`）的 GPT 是开头 6 个 4096 字节的扇区（`dd bs=4096 count=6`，和脚本拷的一样）。
- **这台手机那时**（2026-11-21）：`boot_a` 是 Nura 的启动镜像；`boot_b` 还是 OxygenOS 原厂的（备份成了 `boot_b.img`）；`dtbo_a`、`dtbo_b` 已经擦了（装 Nura 要擦），**原厂的 dtbo 没有备份**，回 OxygenOS 时从 OxygenOS 11.1.2.2 完整包的 `payload.bin` 里取。2026-11-24 起两个槽的 `boot` 都是 Kario 的（§16.9）；2026-11-29 回 OxygenOS 写过一次两个槽的 `boot`、`dtbo`，没起来，又刷回了 Kario（§9），所以现在 `boot_a`、`boot_b` 是 Kario 的，`dtbo` 又擦了。完整包 2026-11-29 有了（报告 011 的 `--stock` 目录）。
- **备份在哪**：那台电脑的 `~/kario-phone-backup/oneplus-fajita-<序列号>/`，在仓库外面；每个分区的 SHA-256 都和手机上的对过。手机的备份、它的固件和钥匙都**不放进仓库**（也不在仓库里另建 `device/` 一类的目录）；再拷一份到别的盘或网盘。

手工做的备份要让脚本认（`test`、`flash`、`restore` 和 chroot 套件的 `push` 都先核对它，§3.5）：文件名照脚本的来，一定要有的是这台手机自己的七个分区 `persist.img`、`modemst1.img`、`modemst2.img`、`fsg.img`、`fsc.img`、`oem_dycnvbk.img`、`oem_stanvbk.img`（后两个 2026-12-05 起要，§3.5），每个是整个分区（`fajita-flash.sh backup-check` 和手机报的大小比）；`boot_a.img`、`boot_b.img`、`dtbo_a.img`、`dtbo_b.img` 只放还是原厂的（这台手机是 `boot_b.img`），缺的脚本只提醒一句（`the backup has no boot_a.img …`），照样刷；GPT 是 `gpt-sda.bin`…`gpt-sdf.bin`；`phone.txt` 里有 `serial=<序列号>` 一行（`fastboot getvar serialno` 报的那个）；这台手机的 `boot_a` 已经不是原厂的，所以写 `stock-boot=no`；最后在这个目录里 `sha256sum *.img *.bin > SHA256SUMS`。擦了以后才拷的 `dtbo_a.img`、`dtbo_b.img` 是擦过的内容，不要放进去；`restore` 不从备份写回任何东西，原厂的 `boot_b.img` 只让它认出 b 槽跑过 11.1.2.2（§9 第 3 步）。2026-11-24 那位测试者照这样做了备份，`flash` 前的核对和演练都过了（那时的脚本是他们自己改的，现在的脚本照这里说的做，`yocto/fajita-flash-test.py` ✓）。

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
| 内核 `linux-sdm845` | gitlab.com/sdm845-mainline/linux 标签 `sdm845-7.1-rc1-r0`（85f1df2a）；Nura pmaports 02c676bc 的 `config-postmarketos-qcom-sdm845.aarch64` 做基础配置（构建时下载）；Kario 的 `phone-*.cfg`；Kario 的 q6voice 补丁（kario-bsp 的 `0001-ASoC-qcom-q6voice-Follow-a-port-change-during-a-call.patch`，§14.27） | GPL-2.0-only |
| 固件 `firmware-oneplus-sdm845` | gitlab.com/sdm845-mainline/firmware-oneplus-sdm845（3e31a0c3，Nura 的 19 版装的那些文件），加 linux-firmware 的 Adreno 630、WCN3990、蓝牙文件 | `CLOSED`：构建时下载，不进 git；装了它的镜像只给机主自己测试，不能发布或转给别人 |
| 声音配置 `alsa-ucm-conf-sdm845` | gitlab.com/sdm845-mainline/alsa-ucm-conf（1b8d290e）里一加 6/6T 的文件，放在 alsa-ucm-conf 旁边；6T 的 `Voice Call` 后面接上 Kario 的通话扬声器 `Speaker1`（`fajita-voicecall-speaker.conf`，[20](20-audio.md) §10） | BSD-3-Clause（Kario 补的设备 Apache-2.0） |
| 通话声音 `q6voiced` 0.3.1 | gitlab.nura.eco/nura/q6voiced（21061751） | MIT |
| IMS 数据（VoLTE）`81voltd` 1.2.0 | gitlab.nura.eco/modem/81voltd 标签 `v1.2.0`（7c0cd944），Kario 自己的 systemd 单元（§11.1）；只装进板子写了 `ims` 的 SKU | GPL-2.0-or-later |
| `qrtr` 1.2、`rmtfs` 1.3、`tqftpserv` 1.2 | meta-qcom wrynose（c791f2b7，另加它要求的 meta-lts-mixins wrynose/linux-firmware d0fd372d）；rmtfs 照它自己的单元只读跑（`-r`），kario-bsp 的 `phone-qcom-rmtfs-writable` 打进以后可写（§3.5、§14.72） | BSD-3-Clause |
| ModemManager 1.24.2、libqmi 1.38（开了 QRTR） | meta-oe | GPL-2.0+ / LGPL-2.1+ |
| Mesa 26.0.5：EGL、GLES 2、GBM，gallium 的 freedreno 和 softpipe，给 phone-paint 的 GPU 路径（§8.1） | openembedded-core wrynose（[42](42-gpu-rendering.md) §5） | MIT |
| 网页视图：WPE WebKit 2.52.6、libwpe、WPEBackend-fdo，https 经 libsoup 3、glib-networking（GnuTLS），网页里的声音和视频经 GStreamer 的一部分；Kario 的 `phone-webview`（2026-11-28 起，§14.29） | meta-webkit wrynose（0546cc09）、openembedded-core、meta-oe | WebKit 是 BSD-2-Clause 和 LGPL-2.0+，libwpe、WPEBackend-fdo 是 BSD-2-Clause，libsoup、glib-networking、GnuTLS、GStreamer 是 LGPL；phone-webview 是 Apache-2.0 |
| libcamera 0.8.0：simple 管线、软件 ISP（GPU 上去马赛克）、`cam`（只在 bring-up 镜像里），给 phone-camerad（§14.35） | gitlab.freedesktop.org/camera/libcamera 标签 `v0.8.0`（df8e348d）；Nura pmaports d49e693d（`temp/libcamera`）的两个补丁和 IMX519、IMX376、IMX371 的调校文件（kario-bsp 的 append，用 git 取的，不是从网页上下的） | LGPL-2.1-or-later（库）、GPL-2.0-or-later（`cam`）；调校文件 CC0-1.0 |
| `phone-camerad`（相机的助手，链接 libcamera） | Kario（`camerad/`） | Apache-2.0 |
| `mkbootimg-native`（只在构建机上） | android.googlesource.com/platform/system/tools/mkbootimg（d2bb0af5） | Apache-2.0 |
| `phone-qcom`：`phone-abslot`、`phone-btaddr`、`uim-select`、`pdc-select`（按 SIM 卡激活基带里的运营商配置，§11.1）、phone-audiod 的 UCM 参数（`PHONE_AUDIO_*`：放音和通话的 verb、设备、PCM） | Kario（kario-bsp 的 `meta-kario-qcom/recipes-bsp/phone-qcom`） | Apache-2.0 |
| `phone-bringup` | Kario | Apache-2.0 |

没有用的：qbootctl（GPL-3.0，Kario 的镜像不收 GPLv3，由 `phone-abslot` 代替）、hexagonrpcd（GPL-3.0+，所以没有传感器）、msm-modem 的 UIM 选择（GPL-3.0+，由 `uim-select` 代替）、bootmac（GPL-3.0+，由 `phone-btaddr` 代替）、callaudiod（GPL-3.0+，由 phone-audiod 的 UCM 通话路由代替）。Kario 的这些代替品是照它们要做的事重新写的，没有用它们的代码。

`scripts/license-check.py` 只管平台的 Go 模块和渲染器的 crate，不看镜像里装了什么；镜像的许可边界是 kas 里的 `INCOMPATIBLE_LICENSE`（不收 GPLv3），`CLOSED` 的固件不受它限制，所以发布时要自己挡住（见上一行）。

## 11. 还没做的

- 通话的声音：听筒上了真机（报告 008、009：听筒有声音，009 上第一通也有），免提**没有声音**（报告 009），内核的改法**未上真机**（§14.27）。phone-audiod 按声卡的 UCM 配置切换（[20](20-audio.md) §10）：开机后第一次启动跑配置的引导序列、设 `HiFi` + `Speaker`；telephonyd 有通话时（拨号中、对方振铃、接通、保持）换到 `Voice Call` + `Earpiece` + `Mic`，混音放到听筒的 `hw:0,0`；通话界面开免提时换成 `Speaker1`（配置里没有，Kario 补的，放到 `hw:0,2`；009 上免提没声，原因在内核，改法是 kario-bsp 的 q6voice 补丁，见 §14.27）；静音时去掉 `Mic`；最后一路通话结束回到 `HiFi`，下一通从听筒开始；audiod 通话中重启会接着原来的设置。还缺：耳机（6T 没有 3.5 mm 插孔，主线 USB 只做设备，USB-C 耳机接不上；audiod 也不知道插孔状态）、蓝牙通话、免提的回声消除（主线 q6voice 没有 Android 的 ACDB 校准）。听筒、免提、静音和引导序列的音量都要在手机上听，见 20 §10 末尾的清单。
- VoLTE：镜像里有 81voltd 和按 SIM 卡激活基带配置的 `phone-qcom-pdc`。手机上（报告 008、009）：81voltd 为 IMS 开了承载（`apn: ims`），中国移动的卡上 IMS 注册上了（`ims-status` 答 `registered`）；`phone-qcom-pdc` 每次都说没事做（读不到归属网络，§11.1）；通话走没走 VoLTE **未验证**，状态栏的 VoLTE 标志**未上真机**（§14.21）；VoLTE 开关、Wi-Fi 通话**未实现**，见 §11.1。
- NFC：只能读卡（内核的 NFC 子系统）：用着时读标签里的链接和文字，写好了，**未上真机**（§14.34）；卡模拟做不了。
- 相机：后置主摄和前置经 phone-camerad、libcamera 的软件 ISP 取景、拍照、扫码，写好了，**未上真机**（§14.35）；要的内核选项、libcamera 的 append 和机器装的包在 kario 钉的 kario-bsp 里。还缺：闪光灯、后置的第二个摄像头（IMX376K，列得出来，不用它）、录像、手动对焦和曝光、前置的全分辨率（四合一以后是一半）。
- 传感器（hexagonrpcd 是 GPL-3.0）、屏下指纹、USB 主机（内核和设备树缺的见 §2 的键盘一条）、Dash 快充。
- 马达：Kario 的内核有 PMI8998 的马达（输入设备 `spmi_haptics`，报告 008），Shell 自己找到它（报告 009 的日志 `vibration motor rumble:/dev/input/event5`）；手上感不感得到振动**未验证**。
- 提醒滑块：当声音开关读，定响铃、振动、静音三种模式；上了真机（报告 008：开机 `sound switch: ring`，每拨一档记一行，通话中也管用；009：静音档闹钟照响，§14.18）。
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

**镜像里的 81voltd**（2026-11-25；报告 008、009 上 `active`，为 IMS 开了承载）：配方 kario-bsp 的 `meta-kario-qcom/recipes-bsp/81voltd/81voltd_1.2.0.bb` 取 gitlab.nura.eco/modem/81voltd 的标签 `v1.2.0`，提交固定为 7c0cd944（`SRCREV`）；许可的校验和核对 `LICENSE` 和 `main.c` 的 SPDX 行；meson 构建，`qmi_imsd.c` 用仓库里生成好的（不要 qmic）。它要的 glib、ModemManager 1.24.2 的 `libmm-glib`、libqmi 1.38（开了 QRTR）、meta-qcom 的 libqrtr 本来就在 6T 的镜像里。上游的单元写的是 `After=ModemManager.target`（没有这个目标，等于不排序），还装一个 OpenRC 脚本，两样都不要，换成 Kario 的 `81voltd.service`：排在 ModemManager、`phone-qcom-uim`、`phone-qcom-pdc` 之后，失败 5 秒后重启，设 `G_MESSAGES_DEBUG=all`（它记基带要了什么、开了哪个承载用的是 GLib 的 info，不设就不写）。只装进板子写了 `ims = "81voltd"` 的 SKU（[24](24-sku-framework.md) §2：`tools/sku.py` 把它写成 kas 覆盖里的 `PHONE_IMS`，机器 `oneplus-fajita` 按它装 `81voltd` 和 `phone-qcom-pdc`），现在只有 `oneplus-fajita-t9`；一加 6 的板子还没有 Yocto 机器，不写。81voltd 停掉或重启不断开它开的承载，基带再要时它另开一个：要清掉旧的就开关一次飞行模式（`Modem.Enable(false)` 断掉所有承载）。

**运营商配置：`phone-qcom-pdc`**（2026-11-25，对着模拟的 qmicli 测过；手机上每次都在第 1 步停下，什么也没做：报告 008 的内测镜像和 009 的开机日志都是 `the modem reports no home network of a SIM on qrtr://0: nothing to do`，§16.13）：Android 上厂商的服务按 SIM 卡激活基带里这家运营商的软件配置（MCFG），IMS、VoLTE 的参数在里面。Kario 的 `pdc-select`（`phone-qcom` 配方，开机时的一次性单元 `phone-qcom-pdc.service`，排在 `phone-qcom-uim` 之后、ModemManager 之前，因为激活会让基带重启；`phone-qcom-uim` 失败（没插 SIM 卡）时不跑）：

1. `qmicli --nas-get-home-network` 读 SIM 卡的归属网络（MCC、MNC；SIM 卡还没准备好时 2 秒一次，最多 10 次，读不到就什么也不做；开机的 `phone-qcom-pdc` 只问一次（`--tries 1`，kario-bsp 的补丁，§16.13）：四次开机里基带那时一次也没答过），在 `/usr/share/phone-qcom/pdc-carriers` 里找这家运营商：中国移动（460 00、02、04、07、08、13）、联通（01、06、09）、电信（03、05、11）、广电（15），每家写着配置名字里用来叫它的词（`cmcc`；`cu`、`unicom`；`ct`、`telecom`；`cbn`）。表里没有的运营商什么也不做。
2. 这家运营商处理过（有 `/var/lib/phone-qcom/pdc-<MCC>-<MNC>`）就什么也不做：一家只选一次，之后手工换的配置一直留着。这一条只在基带存得住时成立（读代码，§14.72）：激活写进基带的 EFS，rmtfs 只读的镜像（017b 和以前）上重启就没了，这个记录却在 userdata 上留着，以后的开机基带回到 Android 留下的配置，`pdc-select` 也不再激活；rmtfs 可写以后（§3.5，计划 018）激活的配置留在 EFS 里，和记录一致。
3. `qmicli --pdc-list-configs=software` 列出基带里的配置（每个的名字和状态写进日志），挑名字里有这家的词、又不是实验室或测试版（名字里有 `lab`、`test`、`cta`、`ptcrb`）的：带 VoLTE 的（`volte`、`hvolte`）先，再是商用的（`commercial`）、给不锁网手机的（`openmkt`），都一样时取版本新的。一个也没有就什么也不做，也不记下。
4. 挑中的已经是 Active 或 Pending：记下 `kept`，不动。不是：先记下 `activated`（激活没成也不会每次开机再试、每次让基带重启），`qmicli --pdc-activate-config=software,<ID>`（60 秒没回答也往下走：基带可能已经在重启），等它在列表里变成 Active（Pending 不算：那时跑的还是旧的基带；最多等一分钟，一直是 Pending 就写明「基带下次启动时生效」），再跑一次 `uim-select`（基带重启以后 SIM 卡的会话要重开）。

它从不 `--pdc-load-config`（把文件写进基带的闪存）、`--pdc-deactivate-config`、`--pdc-delete-config`，不碰 platform 配置。`pdc-select --dry-run` 只说它会做什么；关掉它：`systemctl disable --now phone-qcom-pdc`；重新选一次：删掉 `/var/lib/phone-qcom/pdc-*`。最慢的一次（第一次插这家的卡、要激活）在 ModemManager 前面多等两三分钟，平常是读一次 SIM 卡的几秒。名字里用的词照的是 Quectel 模块上看到的中国三家的配置（`Volte_OpenMkt-Commercial-CMCC`、`OpenMkt-Commercial-CU`、`OpenMkt-Commercial-CT`）和高通 MCFG 的目录（`China/CT/Commercial/hVoLTE_OpenMkt`）；6T 的基带里有哪些、叫什么（一台 LineageOS 的 6T 上列出 25 个，有 `TGL_Comb_Attach-Lab-CMCC`，至少有中国移动的实验室版）要在手机上看（§14.6）。测试：kario-bsp 的 `tests/pdc-select-test.py`（`make test`、CI；假的 qmicli 照 libqmi 1.38 的输出答）。

**把配置文件装进基带只手工做**：基带里没有这家的配置时，要从 `modem` 分区的 `image/modem_pr/mcfg/configs/mcfg_sw/generic/china/…` 拷出 `mcfg_sw.mbn`、`qmicli --pdc-load-config` 装进去。这会写基带的持久存储（EFS），装错过的基带行为异常，只能由测试的人在做了 §3.5 的备份以后照 §14.6 做，Kario 不自动装。rmtfs 只读的镜像上装进去的重启就没了；可写以后（§3.5）一直留着，要退回就照 §9.1 写回备份。

**通话、短信、紧急呼叫经 IMS**（读 ModemManager 1.24.2 和 libqmi 1.38 的源码，**未上真机**）：

- 通话：ModemManager 经 QMI Voice 的 `Dial Call` 拨号，只给号码、不给呼叫类型，走 CS 还是 IMS 由基带按它的配置定；`All Call Status` 报所有的通话，不分域。VoLTE 通话在 ModemManager 里就是普通的 Call 对象，telephonyd、q6voiced（按 Call 的状态打开语音通路）和 phone-audiod 的 UCM 通话设置都不用改，声音照样走 DSP 的语音通路（IMS 的媒体在基带和 DSP 里）；按键音（`Call.SendDtmf`）也由基带发。Nura 上 6T 用 81voltd 打通 VoLTE 的记录走的也是这条路。
- IMS 注册状态：ModemManager 1.24 没有这个接口。telephonyd 经 phone-qcom-ims 的 `ims-status`（QMI 的 IMSA 服务）问基带，状态写进日志；4G、5G 上没响铃就结束的拨出，IMS 没注册时屏上说「通话失败：VoLTE 未注册」（§14.21，对着模拟的 ModemManager 和 qmicli 测过；这句提示**未上真机**）。报告 009 上 `ims-status` 答 `registered`（退出码 0），telephonyd 记着 `IMS (VoLTE) registration: registered`。最后问到的状态在 `status` 的 `ims` 里：在 4G、5G 上注册着、IMS 也注册了时，状态栏在网络类型左边写「VoLTE」，「设置 › 移动网络」最后一行写出注册状态（§14.21，**未上真机**）；高清语音（HD）的标志**未实现**。测试时也可以直接问基带，要先绑定（§14.21 第 2 步）；不绑定时 IMSA 只回 `InvalidOperation`（008）。
- 短信：ModemManager 经 QMI WMS 收发，发的时候不指定走不走 IMS（`Raw Send` 不带「SMS on IMS」），走哪个域由基带定；没有 CS 域时（只有 4G 的电信卡）短信是不是经 IMS 走，由基带和网络定，**未上真机**。收（2026-12-03 读 ModemManager 1.24.2、libqmi 1.38 和高通 RIL 的 `qcril_qmi_sms.c`）：基带存下的短信用 WMS 的 `Event Report` 报 `MT Message`（存在哪、第几条），ModemManager 用 `Raw Read` 读出来；不存的报 `Transfer Route MT Message`，内容就在里面，要 ModemManager 回确认（`Send Ack`）。ModemManager 只给 class 0、1 设路由（`Set Routes`：存进它的默认存储再通知；默认存储先看基带原来的路由，没有就是基带自己的 `me`），class 2、3 和不带 class 的（大多数短信）照基带原来的路由；安卓的 RIL 给除 class 2 以外的都设成不存、交给它，class 2 存 SIM 卡，6T 的基带是不是还记着**未上真机**。VoLTE 注册着时经 IMS 来的短信，事件里有「SMS on IMS」，确认也要带上（高通 RIL 就这样），不然网络收不到确认，按 RIL 里的说明，上一条没确认时网络不发下一条；ModemManager 1.24.2 不带，确认的结果也不看。Kario 的补丁 0013（`yocto/meta-phone/recipes-connectivity/modemmanager/`）带上它，基带拒了确认时 ModemManager 的日志里有一行 `couldn't acknowledge MT message`（**未上真机**）。收不到短信时照 §14.66 查（报告 017 §9.2，§16.22）。
- 小区广播（紧急警报）：ModemManager 1.24.2 的 CellBroadcast 接口只有用 AT 命令的基带才有，QMI 的（6T 的）上游 1.25 开发版里才加；6T 上 telephonyd 看不到这个接口，不设频道，紧急警报**未实现**（[32](32-messaging.md) §7）。
- 紧急呼叫：基带要紧急的数据连接（APN 一般是 `sos`）时也经 IMS 数据服务要，81voltd 照样开；中国三家在 4G 上的紧急呼叫怎么走**未上真机**，也不拨真的紧急号码去试（§14.1）。
- 设置里的 VoLTE 开关（安卓的「增强型 4G LTE 模式」）、Wi-Fi 通话、视频通话、通话中切到 2G、3G（SRVCC）：**未实现**。联通、电信关了 2G、3G，关掉 VoLTE 就打不了电话，所以先不给开关。

**手机到了怎么试**（按顺序，每一步都能退回）：

1. 先做 §3.5 的备份：装错 PDC 配置会让基带行为异常（Nura 的开发者自己碰到过），`modemst1/2`、`fsg` 的备份是退路。
2. 在 OxygenOS 里看这张 SIM 卡在 Android 上能不能 VoLTE；把 `modem` 分区里的 `image/modem_pr` 拷出来，看有没有中国运营商的目录（`…/generic/china/…`）。
3. 在 Nura 上（§13.4 的测试一）装上 81voltd：`qmicli -d qrtr://0 --pdc-list-configs=software` 看基带里有哪些配置、哪个在用，需要时 `--pdc-load-config` 装对应的 `mcfg_sw.mbn`、`--pdc-activate-config` 激活，然后打 VoLTE 电话。社区的记录：Nura 上 6T 和 Pixel 3a 用 81voltd 能打 VoLTE，有的运营商（澳洲 Telstra）不行；有人在 LineageOS 的 6T 上用 qmicli 换配置，德国的卡用「Volte_OEM_Lab」能通。
4. Kario 这边已经做了（81voltd 的配方、`phone-qcom-pdc` 按 SIM 卡的 MCC、MNC 激活基带里的配置、telephonyd 认出 IMS 承载）：整机上照 §14.6 末尾的「VoLTE」一步一步试，要核对 81voltd 开的承载在 `mmcli -b` 里的属性和 telephonyd 认的一样。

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
- 定位（2026-11-28，§14.30）：postmarketOS（Nura）的 pmaports（gitlab.postmarketos.org，d49e693）的 `device/community/soc-qcom`（`modem-gnss.service`）和 `device-oneplus-fajita`；Alpine aports 的 `community/geoclue`（默认的网络定位是 BeaconDB）；ModemManager 上游的提交 90843b7、9c4aeeb、81101b0、b529b69f、0d693047、f51cc948、0e1bfdb5、efe507c2，1.24.2 以后到 2026-11-17 的主线（和 Alpine 的 `1.25.95_git20261117` 比），1.24.2 的 `src/mm-shared-qmi.c`；libqmi 1.38 的 `src/qmicli/qmicli-loc.c`（`--loc-inject-position-*` 交给引擎的精度、各个命令的输出）；BeaconDB 的 [issue 5](https://codeberg.org/beacondb/beacondb/issues/5#issuecomment-2504311)（给默认使用它的客户端提的条件）。
- linux-msm（github.com/linux-msm）的 qrtr、rmtfs、tqftpserv，Qualcomm 的 meta-qcom 里的配方。
- 高通 ABL 的命令行处理：SHIFTPHONES/android_bootable_bootloader_edk2（SHIFT6mq，骁龙 845）；一加的 ABL 不公开，它实际追加什么是 2026-11-24 在 6T 上读出来的（§1、§8.2）。Android 的 init 出致命错误时重启进 bootloader：AOSP `system/core` 的 `init/reboot_utils.cpp`（`init_fatal_reboot_target` 默认是 `bootloader`），那次的 ramoops 里就是 `InitFatalReboot`。ramoops 区：`sdm845-7.1-rc1-r0` 的 `arch/arm64/boot/dts/qcom/sdm845-oneplus-common.dtsi`。
- `fastboot getvar product` 在 6T 上报 `sdm845`：XDA 论坛上 6T 用户贴的 `getvar all`；没标“成功”的槽会退回 OxygenOS：一位在 6T 上装 Arch 的用户的记录。

## 13. 手机到了：一步一步

在你自己的 Linux 电脑上做，不用登构建机。哪一步的输出和这里说的不一样就停下，把输出发给我。两种测试（§1）用的是同一个套件 `tools/phone-chroot/kario-phone.sh`（[24](24-sku-framework.md) §6.2）、同样的步骤、同样的结果：测试一把这台手机自己的镜像放在 Nura 上的 chroot 里跑（§13.4），测试二把同一个镜像刷进去跑（§13.5，`--whole`）；不同的只是手机上跑的是什么。在那台 6T 上走过的（§16）：测试一 2026-11-22、11-23；测试二 2026-11-24 起多轮（报告 007：`$W push setup selftest pixel collect`，完整自测 204/204）。没走通的：第 8 步的 TWRP 备份（这台手机上 TWRP 起不来，§9.1），第 22 步 2026-11-29 试过一次，没成（§9）；第 23 步没做过。

### 13.1 电脑

1. 装 `adb`、`fastboot`（android-tools）、`python3`、`zstd`、`ssh`、`git`。第 22 步回 OxygenOS 还要 e2fsprogs（`mke2fs`，§9）。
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
4. 下载 6T 的 TWRP（§3.5，存成 `~/kario-images/twrp-fajita.img`）、Nura v26.06 给 6T 的启动镜像（存成 `~/kario-images/nura-boot.img`：TWRP 起不来时用它，§9.1）和 MSM 救砖包（§3.4，Windows 上用，先放着）。
5. 套件连 Nura 用的钥匙：`ssh-keygen -t ed25519 -f ~/.ssh/kario-board-test -N ''`（刷进去的镜像让 root 不用钥匙就能进，§7）。

### 13.2 手机：系统和解锁

6. 国行先刷成 OxygenOS，再本地升级到 11.1.2.2，两个槽都装一遍（§3.1、§3.2）。
7. 解锁 bootloader（§3.3，会清空手机）。

### 13.3 备份：第一次往手机写东西之前

8. 手机进 fastboot（关机后按住音量上 + 电源），插 USB 线：

   ```
   yocto/fajita-flash.sh backup ~/kario-images/twrp-fajita.img
   ```

   最后一行是 `backup in .../kario-phone-backup/oneplus-fajita-<序列号>` 才算完成，手机回到 fastboot。TWRP 起不来（崩溃、进 EDL、被拒绝）就停下：照 §9.1 从 EDL 出来，改在 Nura 的调试 shell 里备份。
9. 把 `~/kario-phone-backup` 整个再拷一份到别的盘或网盘（不放进仓库）。手机上已经跑着 Kario 的：第一次刷让基带自己写 EFS 的镜像（计划 018）以前，照 §3.5 最后一段新做一份。

### 13.4 测试一：Nura 上的 chroot

10. 按 Nura 的安装页刷 Nura（[24](24-sku-framework.md) §6.2 第 3 步：界面选 console，装 SSH；一加要 `fastboot erase dtbo`）。
11. 开机后 USB 线接电脑，手机在 `172.16.42.1`：把 `~/.ssh/kario-board-test.pub` 加进手机 root 的 `authorized_keys`（或者用默认用户，下面每条命令加 `--become doas`）。
12. 在 Nura 里用 `bluetoothctl` 配对蓝牙键盘。
13. 自动测试（要几个小时；先核对 §13.3 的备份，没有就不往手机推任何东西）：

    ```
    K="tools/phone-chroot/kario-phone.sh --sku oneplus-fajita-t9 --image $HOME/kario-images/phone-image-oneplus-fajita.rootfs.ext4.sparse"
    $K push setup selftest pixel collect
    ```

    `push` 会说这是板子自己的镜像（QEMU 的镜像也收，并说它缺什么）；`setup` 在手机的时钟比电脑慢 10 分钟以上时照电脑的设（6T 的 RTC 在主线上只能读，不联网开机是 1970）；`selftest`、`pixel` 一个用例失败后接着跑完（`--keep-going`），跑之前把扬声器调小（板子 `[audio]` 的 `quiet_controls`：`RX0 Digital`–`RX4 Digital` 到 15%），跑完调回原来的值（`--quiet 30%` 换个音量，`--quiet off` 不调，§14.5）；步骤前面加 `--only '<正则>'` 就只跑那些用例（§14.1）。每次的结果目录里 `kit.txt` 记着脚本的提交、镜像和镜像是从哪个提交构建的。和刷机后不一样的地方，`facts.txt` 在 `== chroot` 下面列出来：镜像里的 systemd 单元不跑（Shell 自己起服务，基带那一套由 Nura 跑：ModemManager、rmtfs、pd-mapper、tqftpserv、q6voiced）；内核和它的模块是 Nura 的；固件也是 Nura 的，除非步骤前面加 `--firmware image`，那样从 `setup` 起内核先到镜像的固件里找（GPU 的：Nura v26.06 的 `a630_sqe.fw` 加载不了，[41](41-design-gaps.md)）。声卡：Shell 自己起的 audiod 用镜像里的 alsaucm，照 `sku.json` 里板子的 `[audio]` 设好 `HiFi` 和 `Speaker`，和刷机后一样，放到 `plughw:0,2`（扬声器）；`teardown` 再拆掉（[20](20-audio.md) §10）。用 QEMU 的镜像时由 `setup` 用 Nura 的 alsaucm 设，Nura 也没有时它说声音放不出来（`apk add alsa-utils`）。声卡打不开时 audiod 照样走时间，`phone-audiod.log` 里留一行原因（[20](20-audio.md) §5）。只有刷机后的手机才有的，chroot 里的用例跳过，都写明原因（SKIP，原因在 `selftest.out` 和报告里）：「内核特性」（内核是 Nura 的，`require-own-kernel`，原因里列着它缺什么）、VPN（Nura 的总线上没有 systemd-networkd）、「恢复出厂设置（设备）」（chroot 里的 `systemctl` 什么都不回答，`require-systemd`）、要架测试接入点的用例（那里 Shell 不管 Wi-Fi，`require-wifi-ap`），以及探针的包从 Nura 的 Wi-Fi 出去时按应用流量的用例（`require-mobile-route`：移动数据的限制在 Wi-Fi 上不生效）。「后台任务」随它接着往下做的天气用例一起跳过（没有脚本能移动的位置接收机），只有这类用例调用的能力，兼容测试报告算作跳过并写明原因，不算从未调用。充电用例先拔掉模拟的充电器：插着线的手机本来就在充电。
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
    - 自测的 Wi-Fi、蓝牙用例是照模拟器的模拟射频写的，在这台手机上动的是真的射频（**未核实**）：用 `--only` 排除它们（§14.1）；要架测试接入点的用例自己会跳过（它要第二个 Wi-Fi 设备，`require-wifi-ap`），探针的包从 Wi-Fi 出去时按应用流量的用例也跳过（`require-mobile-route`）；USB 的用例会跳过（USB 控制台占着控制器）；
    - `phone-bringup-awake` 在电脑配置着 USB 控制台时持着唤醒锁，套件连着线就一直持着，「挂起」用例过不了（`setup` 会说；`systemctl stop phone-bringup-awake` 让手机能睡，USB 连接也随之睡；拔掉线它自己放开，§16.12）；`facts` 的 `== sleep` 一节有一行 `phone-bringup-awake: held: …` 写着为什么持着；这时内核的 `/sys/power/wakeup_count` 读不出来：有唤醒事件在处理（持着的唤醒锁就是一个）时读它一直等。`facts` 读每个属性最多等 2 秒，等不到就写 `wakeup_count=<no answer in 2 s>`，下一行 `wake-up sources active:` 列出正在起作用的唤醒源；2026-11-24 以前的套件在这里卡住，`setup` 停在唤醒锁那句话之后，`facts.txt` 是空的；
    - `shell-start`、`shell-stop` 是测试一的：这里的 Shell 是 `phone-display.service`，它的环境照 §14.1 设；`$W mem` 量的是正在跑的系统。
21. 照第 15 步把结果发给我：两种测试的运行都在同一个目录里，每个 `kit.txt` 都写着是哪一种。

### 13.6 回去

22. 回 OxygenOS：照 §15.2 从 OxygenOS 完整包取出五个镜像，手机进 fastboot，先 `yocto/fajita-flash.sh -n -b <备份目录> --stock <目录> restore` 演练，再去掉 `-n` 真做（§9）。TWRP 用不了、备份是手工做的手机照 §9.1。
23. 进不了 fastboot：MSM 工具（§3.4，备份做完以后才用），重新解锁（§3.3），然后 `yocto/fajita-flash.sh restore-efs ~/kario-images/twrp-fajita.img` 写回 IMEI 和校准数据。TWRP 起不来时改照 §9.1 在 Nura 的调试 shell 里写回；TWRP 3.7.0_9 在 OxygenOS 11 上崩溃进 EDL，不要再拿它试。

## 14. 真机待验证清单

> 给连着这台 6T 的电脑上的人或 agent。别的文档里标着 **未上真机**、**依赖硬件**、6T 答得了的事，每项写跑什么、应该看到什么、结果记到哪、不要做什么。先走完 §13 的第 1–9 步（备份），chroot 的项在 §13.4 以后做，整机的项在 §13.5 以后做。报告 006–011 跑过其中一部分（§16），跑过的写在各项里；整个清单没有一次跑完。

### 14.1 先读：怎么跑、记在哪、不要做什么

两条路（§1）：

- **chroot**（§13.4：Nura 的内核、屏、基带和声音）：`K="tools/phone-chroot/kario-phone.sh --sku oneplus-fajita-t9 --image $HOME/kario-images/phone-image-oneplus-fajita.rootfs.ext4.sparse"`，先 `$K push setup`。镜像是这台手机自己的，就是 §6 刷的那个：Shell 的 audiod 照板子的 `[audio]` 设声卡，和整机一样（放音；`$K shell-start` 里还有通话的设置），GPU 的驱动也在（固件是 Nura 的，除非 `--firmware image`，§13.4）；Wi-Fi 归 Nura 的 NetworkManager，设置里的 Wi-Fi 用不了（[24](24-sku-framework.md) §6.2）。
- **整机**（§5、§6：Kario 自己的内核和镜像）：`W="tools/phone-chroot/kario-phone.sh --whole --sku oneplus-fajita-t9"`，先 `$W push setup`（§13.5）；手动就 `ssh root@172.16.42.1`（§7）。屏上的 Shell 是 `phone-display.service`（日志 `journalctl -u phone-display`），渲染器的日志在 `/run/phone/gui.log`，服务各是各的单元（`phone-displayd`、`phone-audiod`、`phone-telephonyd`、`phone-keystored`、`phone-smsd`……）。

两种都用 `$K collect` 或 `$W collect` 把结果取回 `build/phone/oneplus-fajita-t9/results/`，每次一个目录，两种一样：`kit.txt`（走的哪条路、脚本的提交、镜像和镜像是从哪个提交构建的）、`facts.txt`（chroot 里有一节写哪些是 Nura 的）、`selftest.log`、`selftest-junit.xml`、`cts.json`、`pixel-<形态>.log` 和 `-junit.xml`，PNG 在 `pixel/` 里，`times.txt`，设过时钟时有 `clock.txt`；chroot 里还有 `shell.log`，`shell-logs/` 里是各服务和渲染器的日志，`gui.log` 是渲染器的；手机上有问题报告（崩溃、卡住）时 `reports/` 里是它们（[40](40-testing.md) §13）。

只跑自测里的几个用例：`--only` 是用例名的正则表达式，用例名是 `shell/selftest.script` 里 `== ` 开头的行（[13](13-prototype.md) §5 的表）。自测是无头的，总用它自己起的服务和模拟基带（`programs/shellcmd` 的 `privateModem`），不会拨真的号码；基带的项要在交互的 Shell 里手动试（chroot 的 `$K shell-start`，或者整机屏上的 Shell）。整机上不要不带 `--only` 跑整套自测：它的 Wi-Fi、蓝牙、USB 用例是照模拟器写的，在真的射频上会怎样**未验证**（要模拟器的虚拟蓝牙控制器当对端的用例，在手机自己的控制器旁边跳过，写着 `needs bt-peer`，报告 007 上就是这样；自测的 Shell 用模拟基带，不碰手机自己的移动数据，§16.10：报告 007 上两个 VPN 设备用例在移动数据上过了，跑完的路由没有记，**未验证**）。

```
# 两种测试一样；结果照上面，单独一次运行
$K --only '<正则>' selftest collect
$W --only '<正则>' selftest collect
```

整机上给服务加环境变量（比如 §14.3 的 `PHONE_PAINT_TRACE`、§14.2 的 `PHONE_DISPLAY_TRACE`）用 `/run` 里的 drop-in，重启手机就没了；Shell 起的渲染器继承 Shell 的环境：

```
mkdir -p /run/systemd/system/phone-display.service.d
printf '[Service]\nEnvironment=PHONE_PAINT_TRACE=1\n' > /run/systemd/system/phone-display.service.d/trace.conf
systemctl daemon-reload && systemctl stop phone-display && systemctl start phone-display
```

2026-11-24 以前构建的镜像停掉 `phone-display` 时留下渲染器读键盘的进程（§13.5 第 20 步），`start` 以后屏幕黑着、`journalctl -u phone-display` 里是 `Permission denied`：先 `systemctl kill --kill-whom=all --signal=SIGKILL phone-display`（单元停着也行）、`systemctl reset-failed phone-display`，再 `start`。

记结果：

- 在下面每项点名的那一句里，把 **未上真机** 换成结果：`一加 6T 上 ✓（日期，整机或 chroot）`、量到的数，或者 `一加 6T 上 ✗：现象`；别的板子和 QEMU 的状态照留。中文和 `docs/en/` 的英文一起改（`scripts/docs-en-check.py`）。跑了的自测用例，结果另写进 [13](13-prototype.md) §5 那一行（几个人一起改的表，改动要小）。
- 写数和现象，不贴原始日志；不写序列号、IMEI、ICCID、IMSI、手机号、蓝牙和 Wi-Fi 的 MAC 地址（`phone-btaddr` 的地址就是从序列号算的），要提到时写 `<序列号>` 一类的占位。`results/`、日志和 `cts.json`（带这台手机的设备认证签名）放在仓库外或 `build/` 里，不提交。
- 板子文件 `sku/boards/oneplus-fajita.toml` 的 `unverified`：核实了的值从列表里删掉（[24](24-sku-framework.md) §6.3 第 1 项），[24](24-sku-framework.md) §7.4 表里的「待核实」跟着改。
- 量出来的耗时、电流交给机主记进内部的验证基线（[24](24-sku-framework.md) §6.3 末尾），公开的文档里只改它们说过的那几句。

不要做的（每一节另有自己的）：

- 备份（§3.5 或 §9.1）做完、另拷一份以前，不往手机写任何东西，不用 MSM 下载工具（§3.4）。
- 不碰 `persist`、`modem`、`modemst1`、`modemst2`、`fsg`、`fsc`、`oem_dycnvbk`、`oem_stanvbk`：不擦、不刷、不 `dd` 写，Kario 的代码和刷机脚本也不写；只有它们真丢了时，照 §9.1 写回备份。写它们的只有基带自己，经 rmtfs：017b 和以前的镜像里 rmtfs 是只读的（`rmtfs -r`），基带写的只留在内存里，分区一直是 Android 留下的样子；kario-bsp 的 `phone-qcom-rmtfs-writable` 打进以后的镜像（计划 018）里 rmtfs 可写（`rmtfs -P -s`），基带像在 Android 上一样写 `modemst1`、`modemst2`（备份 EFS 时还有 `fsg`、`fsc`，也可能写两个 `oem_*`），存住运营商配置、附着接入点这些设置（机主 2026-12-05 定的：不然每次开机都回到 Android 留下的样子，§14.72）。所以第一次刷这样的镜像以前，照 §3.5 新做一份备份，`fajita-flash.sh` 不认这份备份就不刷。
- 不重新上锁 bootloader（§9）。
- 不拨紧急号码（112、110、119、120）来试：真的会接到急救、报警中心。
- SIM 卡的 PIN 最多故意输错一次（错三次要 PUK）。
- 不往基带装 PDC 配置（§14.6「VoLTE」第 8 步另算，先要有 EFS 的备份；激活基带里已有的配置由 `phone-qcom-pdc` 按 SIM 卡做，§11.1）。rmtfs 可写的镜像上装的、激活的都一直留在 EFS 里。
- 不把备份、固件（`CLOSED`，§10）、钥匙、结果放进仓库，装了固件的镜像不给别人。

### 14.2 屏幕、面板和刷新率

- 跑：chroot 的 `facts`（`== drm`、`== dmesg`、`== input`）；整机上 `cat /sys/class/drm/card*-*/modes`、`dmesg | grep -i -e dsi -e dpu`、`journalctl -u phone-displayd | grep 'panel '`；`phone-displayd.service` 加 `PHONE_DISPLAY_TRACE=1`（§14.1 的办法）后翻一翻设置，看 displayd 的每次决定；设置 › 显示与亮度；电源键息屏、亮屏，等它超时调暗、息屏。
- 应该：一个 DSI 连接器，只有 1080x2340 一种模式，60 Hz（6T 的屏规格就是 60 Hz）；displayd 报 `panel …, rates [60]`，一直在 60 Hz；设置里没有「刷新率」一行（屏只有一种刷新率时不显示）。面板驱动 `samsung,s6e3fc2x01`、触摸屏 `syna,rmi4-i2c` 探测到了；状态栏避开刘海、软键避开圆角（`inset = 80`）。息屏时面板和背光关掉，亮屏时先是关屏前的最后一帧；调暗、熄屏、亮屏和换亮度是渐变，不跳。
- 记到：[08](08-display-adaptive-refresh.md) §9 第 2 条和 §7 表「DRM 模式」一行（读真的显卡）；板子文件的 `display.panel`、`display.inset`、`display.touchscreen`；背光渐变：[37](37-motion.md) §3 表里背光那一行、[28](28-battery.md) §1 表「超时没有按键」一行；本文 §8 的「屏幕」一行。
- 不要：拿 6T 验 120 Hz 和切换模式（§14.16）。
- 跑，开机画面（2026-11-26 以后、不带 `boot-log.yml` 构建的镜像，§16.13，**未上真机**）：拍一段从按电源键到 Shell 的开机动画的视频（或用秒表），记下每一段屏幕上是什么、到几秒：引导程序的画面（解锁警告、一加的标志）、显示驱动接手以后（约 6 秒）面板是黑、是冻住的最后一幅还是花屏、Shell 的开机动画出来。应该：从头到尾屏幕上没有字、没有闪动的光标。`journalctl -b -k -o short-monotonic | grep -e 'Console: switching' -e 'fb0:'`：应该有 simplefb 和 msmdrmfb 的 `fb0:`，`Console: switching to colour frame buffer device` 不再出现（`dummy device` 那行还在）；`journalctl -b | grep PHONE-GUI-READY` 的时间和视频里开机动画出来的时间对一下。记到 §16.12。

### 14.3 渲染和动效的耗时（`PHONE_PAINT_TRACE`）

- 跑，屏上：chroot 的 `$K shell-start`（已经带 `PHONE_PAINT_TRACE=1`），或者整机用 §14.1 的 drop-in；用蓝牙键盘照 [13](13-prototype.md) §4.1 的「建议走一遍」走一遍（主菜单、设置首页上下滚动、打开再返回、弹出选项菜单、通讯录），然后 `$K shell-stop`、`$K collect`（整机看 `/run/phone/gui.log`）。渲染器每段动画写一行：每步和转场每步的 50%、95% 分位，每步重画了屏幕的多少，交给面板、等翻页和两帧之间的时间，晚了一个半周期以上的帧（[37](37-motion.md) §5 第 6 条）。
- 跑，无头（按实时显示的画法计时，不上屏）：chroot 里 `on-phone.sh enter PHONE_PAINT_STEPS=/var/lib/kario-results/motion.jsonl /usr/bin/phone-shell --selftest --gui auto --pixel-dir /var/lib/kario-results/pixel-motion --timeout-scale 2`，最后一行是 `PHONE-GUI-MOTION:`。
- 跑，帧文件：开发机上用 `PHONE_PAINT_DUMP=<文件>` 跑像素自测记下帧（[37](37-motion.md) §2.1），拷到手机，`/usr/lib/phone/renderer --bench <文件>` 跑一遍（chroot 里经 `on-phone.sh enter`，文件放在 `/var/lib/kario-results/` 下），`--size 1080x2180@4.5`（6T 画的面积）再跑一遍。
- 应该：目标是转场期间每步的 95% 分位不超过 16.7 ms；[37](37-motion.md) §2 估的是整屏的步 2.5–8.5 ms、部分的步 1–2.5 ms。从 `shell-start` 到 `PHONE-GUI-READY` 的秒数在 `times.txt`。6T 是命令模式的 DSI 面板：翻页完成的事件带不带帧号、出帧是不是按周期，看 `gap` 和晚了的帧。
- 记到：[37](37-motion.md) §2（加一小节「一加 6T」，和开发机、QEMU 的数并列，换掉「估算，未上真机」）、§5 第 1、2、6、9 条和 §6 第 6 步的「未上真机」「依赖硬件」；[08](08-display-adaptive-refresh.md) §6 的「估算，未上真机」；[24](24-sku-framework.md) §6.3 第 3、4 项。
- 不要：这一节设 `PHONE_PAINT_GPU=1`（GPU 见 §14.4；在 GPU 的测试镜像上，§4，这一节要用 drop-in 设 `PHONE_PAINT_GPU=0`，量的才是 CPU 路径）；在手机忙的时候量（chroot 里 Nura 的服务在跑、自测在跑）。

#### 14.3.1 按键到上屏的最后一段 `show`（报告 009 §2.6、§3；**未上真机**）

报告 009 的六次（CPU 和两条 GPU 路，整屏和 480×640）按键 p95 是 72–134 ms，按段的 p95：`shell_read` 0.7、`shell_loop` 14–21、`app` 0、`shell_frame` 16–18、`renderer_read` 1–1.4、`show` 69–117 ms；超过 50 ms 的输入多半最耗时的是 `show`。每次还有 `touch p95: not measured` 和 `play: line 47: no screen com.phone.messages/list in time`。2026-11-29 起：

- `show`（渲染器读到这一帧到它的翻页完成）分成六段，加起来就是 `show`（`paint/src/perf.rs` 的 `SHOW_PARTS`）：`draw` 画这一帧（转场开始时连同留下旧画面）；`compose` 合成转场的一步（CPU），GPU 路径上是到 `eglSwapBuffers` 为止的绘制；`wait` 交出时等上一次翻页（一次只能挂一个）或计时器；`copy` 拷进扫描缓冲（CPU），GPU 路径上是等 GPU 做完上一帧、交换缓冲到拿到前缓冲（2026-11-29 起这三样在 `hand-overs:` 一行里分开，见下）；`submit` 翻页的 ioctl；`flip` 交出以后到翻页完成（等这一次的垂直消隐）。`perf.txt` 每次多三行：`key show p95 by its part`（触摸也一行）、`of those most in show, by its part that took most`、`page flips:`（从 ioctl 返回到完成的 p50/p95/最大、ioctl 本身的 p50/p95/最大、渲染器正等着时事件晚了多久读到、几个带内核的时间、翻页数不数垂直消隐）。JSON 里是 `show_parts`、`slow.show_by` 和 `flips`（[23](23-renderer-protocol.md) §3.1）。
- 报告 009 的镜像（`400be56`）早于「转场中途打断」（[37](37-motion.md) §3、§2.6）：那时转场是阻塞的，转场途中来的帧（和它带的按键）要等转场走完（开发机上那时转场途中按下的键 p95 是 174–215 ms，现在 11–47 ms）；整屏 CPU 上一次转场的第一帧是整屏重画（009 那时 37 ms）加上为转场准备的三张整屏的图（留下的旧画面、压暗的那页、每步的输出，各 9 MB）。现在后者用上一次转场留下的内存（`Renderer::spare`），不再每次新分配：开发机上 `--vblank` 整屏按键的 `compose` p95 从 17.5 降到 9.8、12.3 ms（两次；开始转场的 37 个键的中位数 8.8 → 8.4 ms：新分配的内存多半只在慢的那几次里贵）。一次挂一个翻页时，一个按键的帧最坏要等两次垂直消隐（`wait` 等上一次、`flip` 等这一次，各最多一个周期，60 Hz 时一共 33 ms），这是双缓冲加翻页的代价，帧节奏不变。GPU 路径上交换缓冲（`copy`）会不会等 GPU 画完或等空闲缓冲，要在 6T 上看：2026-11-29 起 GPU 路径每一帧的交出分出 `gpu`（显式等上一帧的 GPU 活，驱动有 `EGL_KHR_fence_sync` 时）、`swap`、`buffer`，两遍都只画变了的地方（[42](42-gpu-rendering.md) §4.4）。还有一处只能在 6T 上查：009 两套镜像 `gui.log` 的 `motion:` 行里（十二次，60 段转场），有 9 段转场里有一帧交给面板花了 160–225 ms（那段的 `frames handed over` 的 p95 就是它，其余各帧 p50 4–8 ms），这一项不含等翻页和计时器的时间，也没有翻页被拒的日志：是翻页的 ioctl 自己卡住了（比如命令模式的 DSI 面板上驱动等上一帧送完：主线 DPU 驱动一次等到 84 ms 超时，两三次就是这么长；**未验证**），还是别的，009 的日志分不出来。那时转场是阻塞的，转场途中来的键都要等它。现在它落在 `submit` 段（ioctl）或 `copy` 段，`page flips:` 一行写 ioctl 的最大值；2026-11-29 起每一帧（不只是按键的）的交出都分段记下，不算等待超过 50 ms 的在 `gui.log` 写一行 `phone-paint: a hand-over took ...`、进 JSON 的 `hand_over.slowest`（带各段和时刻），`perf.txt` 有 `slow hand-over at` 几行（[42](42-gpu-rendering.md) §4.4）。
- 按键的 `shell_loop`、`shell_frame`：`shell_frame` 是 Shell 的帧节拍（`shell/frameloop.go`：上一帧发出不到 16 ms 时等到满 16 ms，否则立刻发），空闲以后来的输入不等。开发机上（`--vblank`、`--paced`）92–99% 的按键 `shell_frame` 不到 2 ms，其余最多 16.9 ms（上一帧刚发出），从不超过 18 ms；拖动的每一报（8 ms 一报）等 2–15 ms，是节拍本身。`shell_loop` 在开发机上 p95 0.4–0.9 ms：6T 上的 14–21 ms 不是节拍，是事件来时 Shell 的循环正忙（上一帧的 `Render` 和 `Push` 都在循环上跑），要从 `perf-<路>-<大小>.inputs.jsonl` 看是哪些键（`at`）。
- `touch p95: not measured`：6T 没有键盘，打开通讯录时焦点在搜索框、屏上键盘盖住下半屏，`gate.play` 从 75% 高度起的拖动按在键盘上，键盘不接从别处拖来的手势，什么都没变，没有一个触摸上屏。`line 47`：在新短信里按返回，有屏上键盘时先收起键盘，还在 `com.phone.messages/new`；`wait com.phone.messages/list` 超时，这一次就停在那里（后面的设置、转场途中打断、图库都没放）。现在：联系人先用键把焦点移进列表再拖，返回键按到列表出来（`key esc until com.phone.messages/list`，`paint/src/play.rs`），设置里多一次拖动；开发机上渲染器在带触摸屏的 SKU 上报一块放出来的触摸屏（§8.1 末尾），旧的 `gate.play` 就和 6T 上一样在第 47 行停下、没有触摸，新的放完（开发机上 155 个键、62 个触摸）。
- 开发机上的数（2026-11-29，48 核和别的任务共用，平均负载 13–35；CPU 路径；毫秒，p50/p95/p99）。「以前」是这次以前的程序和 `gate.play`：那时 Shell 当开发机有键盘，31–33 个触摸；「以后」155–184 个键、60–62 个触摸，放的不一样，不能逐项比。无头的两行是旧程序和新程序紧挨着各跑一次；`--vblank` 是新的跑法，它的「以前」是有分段、还没有复用内存的那一版，「以后」跑了两次：

| 跑法 | 次 | 按键 以前 → 以后 | 触摸 以前 → 以后 | 门槛 |
|----|----|----|----|----|
| `--paced` | cpu-full | 3.1/42.7/49.1 → 2.7/39.8/57.9 | 16.1/24.2/26.1 → 17.6/25.7/27.0 | 过 → 过 |
| `--paced` | cpu-target | 1.5/10.5/16.1 → 1.9/10.3/15.2 | 8.7/16.8/17.8 → 9.8/17.6/19.0 | 过 → 过 |
| 无头 | cpu-full | 3.6/84.4/90.6 → 3.7/66.8/103.0 | 18.0/29.7/32.2 → 16.0/24.1/25.9 | 不过 → 不过 |
| 无头 | cpu-target | 1.5/6.0/15.1 → 2.5/11.8/19.1 | 8.5/16.6/18.5 → 12.1/20.9/27.4 | 过 → 过 |
| `--vblank` | cpu-full | 15.2/52.3/74.5 → 16.8/53.7/72.4、17.7/56.2/102.3 | 31.5/39.9/40.5 → 28.2/36.2/41.9、36.3/61.6/67.5 | 不过 → 不过 |
| `--vblank` | cpu-target | 10.7/31.0/42.4 → 12.2/28.1/35.4、12.3/28.5/35.3 | 17.1/25.1/26.2 → 22.6/31.8/32.8、17.5/31.3/32.0 | 过 → 过 |

整屏 `--vblank` 的 `show` p95 分段（以前 → 以后两次）：`draw` 17.2 → 15.6、17.5，`compose` 17.5 → 9.8、12.3，`wait` 6.3 → 0.0、2.1，`copy` 6.6 → 7.5、8.4，`flip` 16.2 → 16.4、16.1；产品屏幕：`draw` 2.5 → 3.1、3.2，`compose` 1.8 → 1.3、1.2，`wait` 10.0 → 5.6、5.7，`flip` 16.4 → 16.2、16.2。各段的 p95 不相加。整屏无头的按键 p95 跟着机器忙闲走（同一个旧程序先前一次 55.4，紧挨着新程序那次 84.4）：慢的是「转场中途打断」那 12 个键，无头时渲染器把上一段转场的每一步同步计时完才读下一帧（`renderer_read`），不代表手机。`--vblank` 整屏按键过不了 50 ms：超过的 10–27 个几乎都是 `show`，里面最耗时的是 `draw`（整屏 CPU 重画，4–6 个）、`compose`（2–4 个）和 `flip`（4–16 个，机器忙时帧赶不上消隐，多等一个周期）。

- 跑（6T，整机）：2026-11-29 以后构建的镜像（带转场中途打断和这里的分段），手机没设锁屏密码、屏幕开着。`$W push`（套件带上新的 `perf.play`），`$W perf`（六次），`$W collect`。只想先看一条路：`$W perf --perf cpu-full,compose-full`。
- 应该：每次都放完（没有 `play:` 一行），`touch` 有样本（不再是 `not measured`）。看每次的 `key show p95 by its part` 和 `page flips:`：
  - `page flips:` 的 asked to completed p95 不超过一个周期多一点（60 Hz 时 17 ms 左右），`they count vertical blanks`，`flip` 段 p95 同样不超过 17 ms；超过（比如 25–35 ms）是命令模式的面板翻页完成得晚、每次多等一帧，记下数字，那是驱动和面板的事（kario-bsp），不在这里改。
  - `wait` 段 p95 不超过一个周期；更长是等了不止一次垂直消隐。
  - `draw` 段：整屏 CPU 上应在 009 的 37 ms 以下（转场开始时那一帧），GPU 两条路小得多；`compose`、`copy` 在 GPU 路上大，说明交换缓冲在等 GPU。
  - `submit` 段不到 1 ms，`page flips:` 的 ioctl 最大值（`p50/p95/max` 的第三个数）也在几毫秒以内。几十到几百毫秒就是 009 那一帧：跑 `$W perf` 时另开一个登录 `dmesg -w | grep -i -e dpu -e dsi -e 'timed out' -e underrun`，把那几行和 `perf-<路>-<大小>.inputs.jsonl` 里 `submit` 大的那几行（`at`）一起发回来；这是驱动的事（kario-bsp），这里不改。
  - 按键的 `shell_frame` 在 `inputs.jsonl` 里应是两堆：大多数 2 ms 以下，少数 16 ms 左右（上一帧刚发出）；如果空闲以后的键（`at` 前后 200 ms 内没有别的输入）也在 16 ms 左右，就是节拍有问题，记下那几行。`shell_loop` 大的键记下 `at`，对一下 `perf-<路>-<大小>.log` 里那时 Shell 在做什么（应用启动、上一个键的帧）。
  - 每条路的 `hand-overs:` 一行（交出一帧，不算等待，[42](42-gpu-rendering.md) §4.4）：`over 50 ms` 应是 0。不是 0 时看 `slow hand-over at` 几行（和 `perf-<路>-<大小>.json` 的 `hand_over.slowest`）哪一段大、在哪个时刻：`at` 是 `CLOCK_MONOTONIC` 的毫秒，除以 1000 和 `dmesg` 的秒大致对得上。`submit` 大是内核（同上一条，连 `dmesg` 那几行发回来）；`copy` 大是渲染器自己的，`gpu`、`swap`、`buffer` 大是 GPU 和 Mesa：都记下发回来。
  - GPU 两条路：`grep 'phone-paint: gpu: composing' /run/phone/gui.log` 一行有 `buffer age yes, fences yes, native fence fds yes`（freedreno 应该三样都给；`buffer age no` 时上屏每帧画整屏，记下）。`gpu drew` 一行：门槛那套操作里 `present` 的平均比例应远小于 100%（开发机的 llvmpipe 上见 [42](42-gpu-rendering.md) §4.4），接近 100% 说明 buffer age 没用上；末尾直接画进面板的转场步数（`N of them transition steps straight onto the panel`，[42](42-gpu-rendering.md) §4.6）应和转场的步差不多一样多（开发机上约占帧数的四分之一），0 说明每一步还是先画进步图再拷一遍（开着颜色滤镜、接了鼠标时本来就是这样）。`hand-overs:` 一行的 `gpu` 段 p95：几毫秒以上是交换在等 GPU 做完上一帧（GPU 画得慢或频率低：同时 `cat /sys/class/devfreq/*gpu*/cur_freq`）；`swap`、`buffer` 应不到 1 ms；009 那样 GPU 路的帧时间 p95 在两种大小上都是 17.5 ms 左右时，看它在 `gpu` 还是 `swap` 里。
- 记到：§16 新的一节（日期、提交、镜像，`perf.txt` 全文）；[42](42-gpu-rendering.md) §10 末尾 6T 的数加一行；`flip` 慢的话写进 §14.2 的面板一行。

### 14.4 GPU

- 步骤在 §8.1（L1：GPU 合成）。测试镜像是用 §4 的 GPU 开关构建的时，§8.1 的各项不用设 `PHONE_PAINT_GPU=1`，先查它表里的第一行；chroot 里套件换上自己的 `sku.json`（§13.4），开关在那里不起作用，要设环境变量。先确认 GPU 起得来：`dmesg | grep -i -E "a630|adreno|sqe"` 里不该有固件加载失败。2026-11-21 那台 6T 上 Nura v26.06 的内核加载 `a630_sqe.fw` 报 -40（ELOOP，符号链接成环）：在这样的底座上 GPU 起不来，§8.1 只能在 Kario 自己的整机镜像上做，或者在 chroot 里用这台手机自己的镜像加 `--firmware image`（§13.4，**未上真机**），或者等 Nura 的固件包修好。
- 翻页被拒（`page flip: Invalid argument`，2026-11-21 在 Nura 的 chroot 里见过，[42](42-gpu-rendering.md) §4.3）：渲染器现在第一次被拒时自己在日志里写出内核看到的 CRTC、平面、帧缓冲和 `likely:` 几行。chroot 里：`$K shell-start`，走几下，`$K shell-stop`、`$K collect`，看 `results/<这次>/gui.log` 里 `phone-paint: page flip:` 开头的几行。`likely:` 说「nothing here breaks a rule」时让内核说出原因（只这一会儿打开，drm 调试很吵）：
  ```
  # 手机上，root
  echo 0x14 > /sys/module/drm/parameters/debug && dmesg -C
  # 电脑上 $K shell-start，等 gui.log 里出现 page flip，再 $K shell-stop
  dmesg > /var/lib/kario-results/drm-debug.txt; echo 0 > /sys/module/drm/parameters/debug
  grep -i -e 'full modeset' -e 'rejecting' -e 'but off' -e 'PLANE:' -e dpu /var/lib/kario-results/drm-debug.txt | tail -40
  # 有 debugfs 时，Shell 开着的时候再存一份原子状态（平面的 rotation、CRTC 的 active、帧缓冲）
  mount -t debugfs none /sys/kernel/debug 2>/dev/null; cat /sys/kernel/debug/dri/*/state > /var/lib/kario-results/drm-state.txt
  ```
  GPU 固件：`readlink -f /lib/firmware/qcom/a630_sqe.fw`、`ls -l /lib/firmware/qcom/ | grep -i a630`、`dmesg | grep -i -e a630 -e gmu -e zap`。整机上（Kario 自己的镜像，lockdown 下没有 debugfs）：`grep 'page flip' /run/phone/gui.log`，drm 调试同上（root 能写就写）。`gui.log` 的那几行、`drm-debug.txt` 里 `grep` 出来的几行和 `drm-state.txt` 发回来。
- 门槛（§8.1 末尾）：GPU 起得来以后 `$W perf`（chroot 是 `$K perf`），六次的表在 `results/<这次>/perf.txt`；`drawn` 一栏是 `compose`、`raster` 的那几行才是 GPU 的（写着 `cpu` 的是它没起来，`perf-<路>-<大小>.log` 里有原因）。报告 008 上 GPU 没起来；报告 009 上 `compose`、`raster` 都在 Adreno 上画（`gl: FD630`），都不过（§8.1）。
- L2（`PHONE_PAINT_GPU=raster`，[37](37-motion.md) §5 第 10 条）：先在手机上跑渲染器的 L2 测试和 `phone-paint --bench <帧文件>`（freedreno 有没有 framebuffer fetch、GLSL ES 3.00 的着色器编不编得过、GPU 画的和 CPU 是否逐字节相同）；再照 §8.1 上屏，把 `PHONE_PAINT_TRACE`、`PHONE-GUI-MOTION` 和功耗在不设、`=1`、`=raster` 三种下各量一遍。
- 记到：§8.1 的各条和门槛的表（`perf.txt`，§16 新的一节），[37](37-motion.md) §2.4、§2.5，[42](42-gpu-rendering.md) §7、§4.3（翻页被拒的原因）、§10 的表。都过了以后照 §8.1 末尾把板子的 `paint_gpu` 打开。
- 不要：拿 `PHONE_PAINT_GPU=soft` 的结果当 GPU 的（那是 Mesa 的软件实现，只给 QEMU 测这条路用）。

### 14.5 声音：放音、通话路由和 UCM（整机）

- 跑：`aplay -l`；`systemctl status phone-audiod`，`journalctl -u phone-audiod` 里开机后第一次起来时跑了 UCM 的引导序列、设了 `HiFi` + `Speaker`；按键音、铃声、音乐从扬声器出来（`aplay -D plughw:0,2 <wav 文件>`）。然后照 [20](20-audio.md) §10 末尾的清单和第二部手机打一通电话：接通（`Voice Call` + `Earpiece` + `Mic`，听筒）、开免提（`Speaker1`；009 上没声，照 §14.27 查）、静音（去掉 `Mic`）、通话中 `systemctl restart phone-audiod`（接着原来的设置）、挂断（回到 `HiFi`）；每一步 `cat /run/phone/audiod-ucm.json`，`journalctl -u phone-audiod | grep 'call routing'`。
- 应该：设置照 [20](20-audio.md) §10 的表换；对方听得见，静音时听不见，取消静音又听得见；免提有没有回声（主线的 q6voice 没有 ACDB 校准）；引导序列设的音量合不合适；2G、3G 网络自己送的回铃音和本地放的叠不叠。
- 记到：[20](20-audio.md) 开头的状态、§10 的状态行和末尾的清单（每项写结果）、§7 表「真实通话音频」「蓝牙、耳机、听筒 / 扬声器真路由」两行；[11](11-platform-architecture.md) §16 表 AudioFlinger 一行；[12](12-super-app-capabilities.md) 表「音频路由」一行；本文 §8 的「通话」「声音」两行、§11 第一条。静音以后恢复不了，先记下现象（要改的代码见 [20](20-audio.md) §10 末尾）。
- 跑，测试时的音量（两条路一样）：`selftest`、`pixel` 跑之前套件把板子的 `quiet_controls` 调到 `quiet_level`，跑完调回（[24](24-sku-framework.md) §6.2）。6T 写的是 WCD934x 编解码器各 RX 通路的数字增益（`RX0 Digital`–`RX4 Digital`，2026-11-23 测试时手工调的），可扬声器的功放（TFA9894）按 UCM 配置接在 QUAT_MI2S 上，不在这些通路上：先听它们管不管得到扬声器。`$W --only '^音乐：后台播放' selftest` 时听一下，再 `$W --quiet off --only '^音乐：后台播放' selftest` 比一下；`facts.txt` 的 `== sound` 列出声卡的混音控件（`amixer scontrols`）和那五个的当前值。小不了的话，从列表里找扬声器功放的音量控件，`aplay -D plughw:0,2 <wav 文件>` 放着时 `amixer -c 0 sset '<控件>' 15%` 试，管用的名字告诉我（写进板子文件的 `quiet_controls`，从 `unverified` 里删掉 `audio.quiet_controls`）。跑完 `amixer -c 0 sget 'RX0 Digital'` 回到跑之前的值。
- chroot 里先听放音（**未上真机**）：`$K push setup` 之后 `ssh root@172.16.42.1 'chroot /var/lib/kario-chroot/root alsaucm -c hw:0 set _verb HiFi set _enadev Speaker && aplay -D plughw:0,2 <wav 文件>'`（镜像的 alsaucm；QEMU 镜像用 Nura 的，去掉 `chroot …`），扬声器要响，`dmesg` 里没有新的 `no backend DAIs`；再照 §14.1 只跑四个用例 `$K --only '^(音乐：后台播放|聊天示例：语音消息|录音：应用离开|视频：图片里)' selftest`，都要过，`selftest.log` 里打出的 `phone-audiod.log` 没有 `sink` 或 `alsaucm` 的错。整机上用 `$W` 跑同样的四个。记到 [20](20-audio.md) §10 末尾的清单。
- 不要：把 chroot 里用 QEMU 镜像看到的通话路由当成手机的（它没有 alsaucm，audiod 切不了声卡；用这台手机自己的镜像时，chroot 的 `shell-start` 和整机一样切，**未上真机**）；手工 `alsaucm` 改了声卡以后不复原就接着测（重启 audiod 或手机）。

### 14.6 基带：电话、短信、彩信、移动数据

真的基带只在交互的 Shell 里：整机屏上的 Shell，或者 chroot 的 `$K shell-start`（Shell 起的 telephonyd 用 SKU 的 `modemmanager`）。对方用自己的第二部手机。

- 跑：`cat /sys/class/remoteproc/*/state`；整机上 `systemctl status rmtfs tqftpserv phone-qcom-uim ModemManager phone-telephonyd`、`journalctl -u phone-qcom-uim`；`mmcli -L`、`mmcli -m 0`（制式、信号、运营商）。然后：
  - 电话：拨出、接听、挂断；保持了再拨第二路、来回切换（[19](19-core-apps.md) §5.4）；通话中按数字给运营商客服的语音菜单发 DTMF；通话转到后台再回来；通话中息屏上锁、按通话键回到通话（[31](31-lock-and-biometrics.md) §2.2）。
  - 呼叫等待（网络的业务，[04](04-ui-language-telephonyd.md)「呼叫等待」；设置里还没有开关，先用 `mmcli`，它走的就是 telephonyd 调的那两个方法；**未上真机**）：要第二部和第三部手机。`mmcli -m any --voice-query-call-waiting` 应该答 `call waiting service is enabled`（或 `disabled`），记下答的和用了几秒；`mmcli -m any --voice-disable-call-waiting`，再问一次是 `disabled`；第二部手机打进来、接通，通话中第三部手机打这个号码：第三部应该听到忙音（或运营商的「正在通话中」），6T 不响、不出来电界面，`journalctl -u phone-telephonyd` 里没有新的 `call c… in: incoming`；`mmcli -m any --voice-enable-call-waiting` 打开，再试一次：第二路照常响、能接（[19](19-core-apps.md) §5.4）。在 LTE（VoLTE）上做一遍，有机会在只有 2G 的地方（`mmcli -m any` 的制式是 `gsm`）再做一遍：VoLTE 上有的网络要手机自己拒第二路、或要经 Ut（XCAP）设，那样 `mmcli` 会报错、或关了第三部照样打得进来，记下错误原文和第三部听到的。最后让它开着（`--voice-enable-call-waiting`）。
  - 短信：收、发、超过 70 个汉字的长短信、送达回执；smsd 存好以后基带里的那条删了（`mmcli -m 0 --messaging-list-sms`，[32](32-messaging.md) §3；`journalctl -b -u phone-telephonyd | grep ' sms '` 每条一行 `received`、一行 `deleted from the modem`）。收不到时跑 `phone-sms-diag`（§14.66）。
  - 彩信（**MVP**）：开着移动数据，给第二部手机发一张图、收一张（[32](32-messaging.md) §11）。三家运营商的彩信都在单独的接入点上（cmwap、3gwap、ctwap）：收发时 `mmcli -m 0 --list-bearers` 多一条承载（`mmcli -b <n>` 的 APN 是 cmwap、APN 类型是 mms，网卡和上网的不同），`ip rule` 有 `29999: from <它的地址> lookup 2049`，`ip route show table 2049` 有经它网关的默认路由，`/run/systemd/network/` 里有它网卡的 `10-kario-cell-<网卡>.network`；收发完这条承载断开（最晚三分钟）、文件改成 Unmanaged；连不上时 `journalctl -u phone-telephonyd` 有 `MMS: cannot connect`，smsd 的日志有 `the MMS access point`。
  - LTE 附着接入点：插卡后第一次开机，`journalctl -u phone-telephonyd | grep 'LTE attach APN'` 有一行（中国移动的卡是 cmnet），`mmcli -m 0` 的初始 EPS 承载设置跟着变成它，之后注册在 LTE 上；再开机不再有这一行（基带存着的已经是它）。rmtfs 只读跑的镜像（017b 和以前，`rmtfs -r`，§14.70）上基带写的设置重启就没了：每次开机都有这一行，说明开机时存着的和计划的不同，要记下来；rmtfs 可写的镜像（§14.72）上只有设的那一次开机有，再开机没有了才对。2026-12-05 以后的镜像上这一行在 `to service: Enable asked` 之前（启用以前设，射频不为它重启，§14.70）；在它之后、或者注册上以后又掉了一次，记下那几行。
  - IMS 承载（装了 81voltd 时，§11.1）：`mmcli -m 0 --list-bearers` 里 81voltd 开的承载，`mmcli -b <n>` 看 APN、IP 类型、有没有 APN 类型；在设置里关移动数据，IMS 承载还连着、只有上网的断了，再打开后上网承载回来、IMS 的一直在；状态栏和设置里的移动数据跟着上网承载走。
  - 移动数据：设置里打开，`mmcli -m 0` 的承载，`ip addr`、`networkctl status` 里基带网卡的地址、路由和 DNS（整机上 Shell 经 systemd-networkd 配，[04](04-ui-language-telephonyd.md)）；用的哪个接入点（设置 › 移动网络 › 接入点名称）；下载一个大小已知的文件，看设置 › 流量记的数。chroot 里看 Nura 的 NetworkManager 会不会也去连基带的承载（[24](24-sku-framework.md) §6.2：两边会不会抢**未核实**）。
  - 自测不碰手机自己的移动数据（整机，§16.10，**未上真机**）：开着移动数据跑 `$W --only '^VPN.*（设备）' selftest`，跑之前、跑的时候（另开一个 SSH）、跑完各 `ip route show default` 一次，都有经 `qmapmux0.0` 的默认路由，`networkctl status qmapmux0.0` 是 `configured`；三个用例都过（没有 Wi-Fi、也没开移动数据时后两个跳过，写着 `needs direct-route`）；跑完 `ip link show kario-vpn` 报没有这个设备，`ip rule` 里没有 30000、30001 两条。结果记到 §16.10 那两条。
  - SIM 卡锁：开了 PIN 的卡，在 Shell 的 PIN 界面输对一次。
  - 时间：关着 Wi-Fi 开机，时间是不是跟着网络（NITZ，[19](19-core-apps.md) §2）；跟上以后 Shell 的日志（`grep rtc: /run/phone/shell.log`）有一行 `offset … kept (network)`（§14.10）。
  - 定位（板子的 `gnss`）：`mmcli -m 0 --location-status`；`mmcli -m 0 --location-enable-gps-nmea` 以后在室外等一会儿，`mmcli -m 0 --location-get` 有没有位置。引擎的锁、户外的首次定位时间、网络定位和天气按名字选城市见 §14.30。
- 应该：`phone-qcom-uim` 打开了 SIM 卡的会话，或者说它本来就开着；`mmcli -L` 有一个调制解调器；每项通还是不通。中国的运营商没有 VoLTE 时要有 2G、3G 的语音网才打得了电话（§2、§11.1）：记下哪家、什么制式。附着接入点只设一次；关移动数据时 IMS 承载不断；彩信承载只在收发时连着。
- 记到：[04](04-ui-language-telephonyd.md) 的状态行、「真机」一条和各条的「未上真机」（「彩信承载」「别的程序开的承载」「LTE 初始附着的接入点」「呼叫等待」四条也在内）；本文 §11.1；[32](32-messaging.md) 的状态行、§1 表、§10 表「设备自测」一行、§11；[19](19-core-apps.md) §1 表电话、短信两行和 §5；[11](11-platform-architecture.md) §16 表短信、彩信、移动数据、流量几行；[12](12-super-app-capabilities.md) 表「短信验证码自动填充」一行（真的收到验证码短信时）；板子文件的 `gnss`；本文 §8 的调制解调器、SIM、短信、数据、通话几行。
- 不要：拨紧急号码；故意输错 PIN 超过一次；改 APN 以后不恢复默认；试小区广播和数据漫游（§14.16）；手工用 `mmcli --3gpp-set-initial-eps-bearer-settings` 改附着接入点（和 telephonyd 设的打架，每次都让射频重启）。

#### VoLTE：联通、电信的卡和第二部手机（整机）

§11.1 写的在手机上只看过中国移动的卡（IMS 注册上了，`phone-qcom-pdc` 什么也没做，§11.1），这里是联通、电信的卡上核对的步骤。要：整机镜像（§13.5，2026-11-25 以后构建的，里面有 81voltd），§3.5 的备份另拷了一份，一张联通或电信的卡（先在第二部手机上看它打电话时有 VoLTE 或 HD 的标志，没有就先找运营商开通），第二部手机当对方，蓝牙键盘。命令都在 USB 控制台的 SSH 里跑（`ssh root@172.16.42.1`，§7）。只读的命令（列配置、读状态）随时可以跑；会改基带的（激活、装配置）先停 ModemManager 和 telephonyd，照第 7、8 步做。

1. 镜像里有它们：`systemctl status 81voltd phone-qcom-pdc --no-pager`。应该：`81voltd` 是 `active (running)`，`phone-qcom-pdc` 是 `status=0/SUCCESS` 退出（什么也没做时也是 0，看第 3 步）；`ls /usr/bin/81voltd /usr/libexec/phone-qcom/pdc-select /usr/share/phone-qcom/pdc-carriers` 三个都在。
2. 基带里有哪些配置（只读）：`qmicli -d qrtr://0 --pdc-list-configs=software`、`qmicli -d qrtr://0 --pdc-list-configs=platform`；`qmicli -d qrtr://0 --nas-get-home-network`（联通 MCC `460`、MNC `1`，电信 `460`、`11`）。把每个配置的 Description、Status、Version 抄下来（ID 不用）：有没有名字里带 `CU`、`Unicom`、`CT`、`Telecom` 的，叫什么。
3. `pdc-select` 做了什么：`journalctl -b -u phone-qcom-pdc --no-pager`、`cat /var/lib/phone-qcom/pdc-*`。应该是三种之一：`… is Active already`（`kept`）；`activating …`，接着 `… is active`、`uim-select: …`（`activated`，基带重启过一次：`dmesg | grep -i remoteproc` 里有 mpss 停下又起来，`mmcli -m any` 里 SIM 卡和注册都在）；`holds no configuration for MCC 460 MNC …`（基带里没有这家的：做第 7 步试别的，或第 8 步装）。报告 008、009 上是第四种：`the modem reports no home network of a SIM on qrtr://0: nothing to do`（读不到归属网络，§11.1），那样直接做第 7 步。挑中的名字和第 2 步的列表对不对，要是挑错了（比如该挑的名字里没有表里的词），记下名字，改 `pdc-carriers` 的词。
4. 注册上 IMS：`mmcli -m any` 的制式是 `lte`、已注册；IMS 注册照 §14.21 第 2 步问（先绑定），应该是 `Status: 'registered'`、`Technology: 'wwan'`；服务同样先绑定，再 `qmicli -p -d qrtr://0 --client-cid=<数> --imsa-get-ims-services-status`，Voice service 是 `available`。`journalctl -b -u 81voltd --no-pager | grep -i -e 'start connection' -e bearer` 有一行 `Req: Start connection, … apn: ims`（记下 APN、IPv4 还是 IPv6）、没有 `Failed to create bearer`。`mmcli -m any --list-bearers`：上网的一条，加 81voltd 开的一条；`mmcli -b <它的号>` 记下 APN、IP 类型、有没有 APN 类型（`apn-type`）、配置号（`profile-id`）、`connected: yes`、网卡。一分钟还没注册上就记下 `--imsa-get-ims-registration-status` 和 81voltd 的日志，做第 7 步。
5. 打电话（Shell 的电话应用，上面「电话」那一项照做一遍）：拨第二部手机，响铃、接通、两边都听得见（听筒）、免提、静音、保持再恢复、挂断；第二部手机打过来，接听、对方挂断；拨 10010（联通）或 10000（电信）的语音菜单按数字（按键音）。通话时 `mmcli -m any --voice-list-calls`、`mmcli -o <号>` 的状态是 `active`，`cat /run/phone/audiod-ucm.json` 是 `Voice Call`，`journalctl -u q6voiced -b --no-pager` 打开了语音 PCM。联通、电信只有 4G 时能打通就是 VoLTE；第 4 步的注册状态是旁证。每项记通不通、声音怎样（有没有断续、回声）。
6. 和移动数据、飞行模式一起：设置里关掉移动数据，`mmcli -m any --list-bearers` 里 81voltd 的承载还连着，IMS 还是 `registered`，再打一个电话能通；打开移动数据，上网回来。开关一次飞行模式：关的时候承载都断，开了以后 81voltd 的日志里又有一行 `Start connection`，一分钟内 IMS 重新注册，电话又能打。重启手机：`journalctl -b -u phone-qcom-pdc` 是 `dealt with at an earlier boot`，IMS 照样注册上；`--pdc-list-configs=software` 里 Active 的还是重启以前那个（rmtfs 可写的镜像上；只读的镜像上基带回到 Android 留下的那个，§14.72）。短信：和第二部手机互发一条（电信的卡只有 4G，看短信是不是经 IMS 走得通），记下结果。
7. 手工试别的配置（第 3 步没挑到、或挑到的注册不上）：`systemctl stop phone-telephonyd ModemManager 81voltd`（telephonyd 也停，免得它经 D-Bus 又把 ModemManager 叫起来；这中间不跑 `mmcli`），从第 2 步的列表里挑一个（另一个中国运营商的 VoLTE 配置、`Volte_OEM_Lab`：社区记录里一张德国的卡用它通了、`ROW_Commercial`），`qmicli -d qrtr://0 --pdc-activate-config=software,<ID>`；等半分钟，`qmicli -d qrtr://0 --pdc-list-configs=software` 直到它是 `Active`；`/usr/libexec/phone-qcom/uim-select qrtr://0`；`systemctl start ModemManager 81voltd phone-telephonyd`，回到第 4 步。每试一个记下名字和结果。`pdc-select` 不会在下次开机换回去（有 `/var/lib/phone-qcom/pdc-<MCC>-<MNC>` 时它不动；没有时它只会激活名字里有这家的词的那个）；rmtfs 只读的镜像上基带自己会回到 Android 留下的那个（§14.72）。回到原来的：照样激活第 2 步记下的那个 Active 的。
8. 装配置文件（写基带的持久存储，只在第 7 步都不行、§3.5 的备份另拷了一份以后做）：在电脑上用 payload-dumper 一类的工具从 OxygenOS 11.1.2.2 完整包的 `payload.bin` 解出 `modem.img`（就是 `modem` 分区，vfat），`mount -o loop,ro`，找 `image/modem_pr/mcfg/configs/mcfg_sw/generic/china/cu/…` 或 `…/ct/…` 下的 `mcfg_sw.mbn`（`commerci`、`openmkt` 目录下的），拷到手机的 `/tmp`；手机上照第 7 步停掉三个服务，`qmicli -d qrtr://0 --pdc-load-config=/tmp/mcfg_sw.mbn`，`--pdc-list-configs=software` 里多了一个（Inactive），照第 7 步激活它。只装一个、记下装了哪个文件（目录名和 SHA-256）；装坏了照 §9.1 用备份写回 `modemst1`、`modemst2`、`fsg`、`fsc`、`oem_dycnvbk`、`oem_stanvbk`。
- 记到：本文 §11.1 表的「运营商配置」「IMS 数据」两行和后面各段的「未上真机」（基带里有哪些配置、叫什么、`pdc-select` 挑没挑对、激活以后基带重启了多久；81voltd 开的承载的属性；通话、短信、紧急数据连接怎么走），`pdc-carriers` 的词（名字对不上时），板子文件的 `unverified` 里删掉 `ims`（通了以后）；[04](04-ui-language-telephonyd.md)「VoLTE」一条；[11](11-platform-architecture.md) §16 表 IMS 一行。
- 不要：拨紧急号码试紧急呼叫经 IMS；不停 ModemManager 就激活、装配置；一次装好几个配置文件；删基带里的配置（`--pdc-delete-config`）。

### 14.7 Wi-Fi、蓝牙、热点（整机）

- 第一个蓝牙键盘：Kario 的设置要键盘才走得到，手机自己只有电源键和音量键（§14.11）。镜像里**没有** `bluetoothctl`：bluez5 的 bbappend 去掉了 readline（GPLv3），它就不编（2026-11-28 构建的 6T 镜像的包列表里有 `bluez5`、`bluez5-noinst-tools`，没有 readline；这是照配方和包列表说的，手机上没有 `command -v` 过）。所以用触摸屏进设置 › 蓝牙配对（触摸屏上了真机，§14.17；用它配对蓝牙键盘**未上真机**）；要在键盘上打配对码的键盘：2026-11-28 起 BlueZ 让 Shell 显示要打的码（`DisplayPasskey`、`DisplayPinCode`）时它显示出来，要它给 PIN 或配对码时它也回答（`shell/btpasskey.go`、`shell/radio_bluez.go`），**未上真机**。配不上就记下来（[41](41-design-gaps.md) §6），要键盘的项改在 chroot 里做（在 Nura 里用它的 `bluetoothctl` 配对，§13.4 第 12 步）。
- Wi-Fi：设置 › Wi-Fi 连一个 WPA2 的网络（`ip link` 里有 `wlan0`；报告 009 上 2.4 GHz、5 GHz 都连上了，5 GHz 上 Shell 误报「密码不对」，§14.25）；再连一部安卓手机的热点，设置里应该写「按流量计费：手机热点」（DHCP 带的 `ANDROID_METERED`）。2.4 GHz、5 GHz 和输错密码照 §14.25。
- 热点：设置 › 个人热点打开，电脑或另一部手机连上，经移动数据上网，「已连接的设备」里有它。
- 蓝牙：`systemctl status phone-qcom-btaddr` 是成功退出的，`journalctl -b -u phone-qcom-btaddr` 最后一行是 `hci0 has <地址>`（控制器还在设时前面先有一行 `is not set up yet; waiting`；地址不要抄进文档），`busctl tree org.bluez` 里有 `/org/bluez/hci0`，设置 › 蓝牙打得开；`$W --only '^(飞行模式|蓝牙搜索跟着页面)' selftest` 两个都过，要虚拟对端的四个蓝牙用例跳过、写着 `needs bt-peer: the phone's adapter hci0 is a controller of its own`（报告 007 的完整自测里是这样：两个都过，三个写着 `needs bt-peer`，「Wi-Fi 和蓝牙」先因为 `needs wifi-ap` 跳过，§16.10）；配对一部真的安卓手机，给它发文件，它读通讯录以前先问（[13](13-prototype.md) §5「蓝牙传文件和电话本」）；可选：设置 › 我的设备 › 从旧手机迁移的「经蓝牙迁移」读那部安卓手机（[36](36-device-switch.md) §8）。
- 记到：[11](11-platform-architecture.md) §16 表 Wi-Fi、计费网络、热点和蓝牙（OBEX）几行；[25](25-system-update.md) §4 和 §6.1 的「问 DHCP 服务器未上真机」；[19](19-core-apps.md) §1 表设置一行里热点那一段；[36](36-device-switch.md) 的状态行和 §8；本文 §8 的 Wi-Fi、蓝牙两行。
- 不要：不带 `--only` 在整机上跑整套自测（§14.1）。

### 14.8 USB：连接电脑、文件传输、开发者模式（整机）

`phone-bringup` 先占了 USB 控制器，这时 Shell 自己的 USB 不工作（§7），Shell 只在起来时看一次控制器。要试这一节：先连上 Wi-Fi，改用 Wi-Fi 上的 SSH（`ssh root@<手机在 Wi-Fi 上的地址>`），再停掉 USB 控制台、重新起 Shell；`journalctl -u phone-display | grep usb:` 看它拿到了控制器。试完重启，USB 控制台就回来了。

```
systemctl stop phone-bringup-usb
systemctl stop phone-display && systemctl start phone-display
```

- 跑：插上电脑，手机问信不信任；信任后浏览器开 `http://10.71.0.1`，用通知里的密码拷走照片、往「文件」里拷；拔线停止共享（[27](27-usb-typec.md) §3）。设置 › USB 的「USB 用于」从菜单里选「文件传输（MTP）」：Linux 电脑上 `mtp-detect`、文件管理器（gvfs）里有 Photos、Videos、Music、Files（§3.3）。开发者模式打开后，电脑上用这个仓库的 `kario device`（[27](27-usb-typec.md) §4）装应用、看日志、推拉文件、截屏；插着线关掉开发者模式，22 端口当场关上。
- 应该：和 QEMU 上那几个用例一样（[13](13-prototype.md) §5「USB 连接电脑」「USB 文件传输（MTP）」「开发者模式……」）。记下电脑是哪种系统，Windows、macOS 有就各试一次。
- 记到：[27](27-usb-typec.md) 的状态行、§3.3 表「真电脑」一行、§4、§6；[11](11-platform-architecture.md) §16 表 MTP 那一行；[13](13-prototype.md) §5 那几个用例的行。
- 不要：只连着 USB 控制台的时候停 `phone-bringup-usb`（SSH 当场就断了）。

### 14.9 传感器、指纹、振动

- 跑：chroot 的 `facts`（`== iio`、`== input` 里的 `ff`）；整机上 `ls /sys/bus/iio/devices/`、`journalctl -u phone-keystored`；设置 › 显示与亮度 › 自动亮度，设置 › 安全；静音模式下让第二部手机打进来；设置 › 辅助功能 › 按键反馈选「声音与振动」再按键。
- 应该：没有测光照的 IIO 设备（光线和距离传感器在 SLPI 后面，要 hexagonrpcd，GPL-3.0，§10），自动亮度的页面写明是模拟的；keystored 没有指纹传感器（板子不写 `fingerprint`），设置里写「没有指纹传感器」（[31](31-lock-and-biometrics.md) §4.1）；有带力反馈（`FF_RUMBLE`）的输入设备时，来电每 1.5 秒振一次（[20](20-audio.md) §4.1），没有就记下来。
- 记到：[28](28-battery.md) §1 表「自动亮度」一行、[11](11-platform-architecture.md) §16 表环境光那一行；[31](31-lock-and-biometrics.md) §4.1 表「没有可用传感器的机型」一行；[20](20-audio.md) §4.1 的「在真的力反馈设备上振**未上真机**」、[11](11-platform-architecture.md) §16 表振动那一行、[24](24-sku-framework.md) §7.3 表「振动」一行、本文 §11 的马达。
- 不要：为了传感器装 hexagonrpcd（GPL-3.0，进不了镜像）。

### 14.10 电池、充电、挂起和唤醒

- 先（整机）：§8.3 的 `module-check.sh` 打出 PASS。RTC、电量计、充电器编进了内核（§8.3），`lsmod` 里没有它们：开机就该有 `/sys/class/rtc/rtc0`（`hctosys` 是 1）、`/sys/class/power_supply/` 里的 bq27411 和 PMI8998 的充电器；`dmesg | grep -i -e rtc -e bq27 -e smb` 里是它们探测的那几行（2026-11-24 那次整机这两处都是空的，§8.3）。
- 跑：`cat /sys/class/power_supply/*/type`，Battery 那一个的 `status`、`capacity`、`current_now`，USB 那一个的 `usb_type`（chroot 的 `facts` 里也有）；息屏时插上、拔下充电器：屏幕亮起、提示、状态栏的闪电、待机界面的大电池（[28](28-battery.md) §1）；电池充满（`Full`）时也拔插一次：拔下时屏幕不亮，插上时 1 秒内亮（`journalctl -b -u phone-display -o short-precise | grep 'screen on (charger)'`），提示在认出充电器以后出（2026-11-25 以前构建的镜像充满以后拔插都不亮，§16.11）；息屏时让第二部手机发一条短信。
- 跑，插充电器叫醒（整机，[28](28-battery.md) §1）：`$W facts` 的 `== sleep` 一节每个唤醒源一行，`wake-up source c440000.spmi:pmic@2:charger@1000: wakeup=enabled …` 说明充电器能叫醒手机（它的插线中断 `usb-plugin` 在下面一行 `/proc/interrupts` 里）。`systemctl stop phone-bringup-awake`，拔着线等它睡（`sleep: mem until …`，USB 断开），插上充电器：应该几秒内醒来、屏幕亮、出提示；`cat /sys/power/pm_wakeup_irq` 是 `usb-plugin` 那一行开头的号（2026-11-25 是 121），日志有 `sleep: woke after … (irq 121)` 和 `screen on (charger)`。记下插上到亮屏几秒；不醒就是充电器不是唤醒源，记下 facts 那一行。
- Shell 停住时（屏幕亮着，电源键、超时都没反应，SSH 通；2026-11-25 见过一次，§16.11）：先别重启。`journalctl -b -u phone-display -o short-precise | grep -E 'loop:|power key|screen' | tail -30`：2026-11-25 以后构建的镜像，循环 5 秒没转就有一行 `loop: has not turned for …`，写着循环的 goroutine 停在哪些调用、什么状态（`[IO wait]` 等一个文件，`[chan receive]`、`[select]` 等别的 goroutine，`[syscall]` 卡在内核里）；`power key: from the renderer: …` 还在一行行来，说明键到了 Shell、渲染器没事。再照下面「连按电源键」第 4 步抓线程的 `wchan`，加上 `ls -l /proc/$(pidof phone-shell)/fd`（开着的 sysfs 属性就是它正在读的）。然后 `systemctl restart phone-display`，记下恢复没有。比报告 011 的镜像（`bd0a31d`）新的镜像，循环停住 60 秒 systemd 自己重启 Shell（`WatchdogSec=60s`，[40](40-testing.md) §6），所以上面这些要在一分钟里做完；重启前的栈在日志里：`journalctl -b -u phone-display | grep -B2 -A60 'SIGABRT'`，systemd 那行是 `Watchdog timeout`。
- 渲染器卡住时（2026-11-30 加的，**未上真机**，[23](23-renderer-protocol.md) §1）：`kill -STOP $(pidof renderer)`，屏幕停住、按键没反应；25 秒以内 `journalctl -b -u phone-display | grep -E 'has not answered|renderer restarted'` 先有 `renderer: has not answered for 20s; ending it (threads: …)`，再有 `renderer restarted`，屏幕回到停住前的画面，按键照常；Shell 没有重启（`systemctl show phone-display -p NRestarts` 前后一样）。真的卡住时那一行的 `threads:` 写着每个线程的状态和停在内核的哪个函数（`wchan`，例如等 GPU 的栅栏），连同 `gui.log` 一起记下。
- Shell 的看门狗（**未上真机**）：`systemctl show phone-display -p WatchdogUSec -p NRestarts` 是 `1min`。开一个应用，`kill -STOP $(pidof phone-shell)`：约 60 秒后日志有 `phone-display.service: Watchdog timeout`，systemd 发 SIGABRT（连同 SIGCONT），10 秒（`TimeoutAbortSec`）还没退出就 SIGKILL，记下是哪一种（QEMU 上 2026-12-12 是 SIGABRT：日志里 `SIGABRT: abort`，Shell 以 2 退出，`make yocto-shellwatchdog-test`）；Shell 重新起来，那个应用还在跑（`pidof` 不变）、在后台，`NRestarts` 多 1。再在负载下放 5 分钟：`for i in $(seq 8); do taskset -c 0-3 sh -c 'while :; do :; done' & done`，期间开应用、按键，然后 `kill %1 %2 %3 %4 %5 %6 %7 %8`；日志里不该有 `Watchdog timeout`，`loop: has not turned` 的行记下有几行、各多久，前台应用不该弹「没有响应」。
- 应用的「没有响应」（**未上真机**；开发机上的见 [40](40-testing.md) §6「看门狗在挤着的 CPU 上测」）：开通讯录，`p=` 它的进程号（`ps -o pid,args | grep -i contacts`）。
  1. `cat /sys/fs/cgroup/phone-apps.slice/app-*contacts*.scope/cpu.pressure`：要有 `some … total=` 一行（Shell 读的是它）。没有的话看 `cat /proc/$p/task/*/schedstat`，每行第二个数不该都是 0（没有 cgroup 时读它）；两样都没有，等 CPU 的时间照旧算在应用头上，记下来。
  2. `kill -STOP $p`，在通讯录里按几下确定：约 5 秒后弹「没有响应」（停住的进程不在等 CPU，全算），日志有 `has not answered for … (ANR)`；弹出来以前按的确定不关通讯录。按返回（等待），约 5 秒后又弹；`kill -CONT $p`，对话框自己消失。
  3. 挤着再来一遍：`for i in $(seq 8); do sh -c 'while :; do :; done' & done`，同第 2 步：还是约 5 秒弹（不是 15 秒）；对话框出来 1 秒以后按确定，日志有 `closed by the user after an ANR`；然后 `kill %1 %2 %3 %4 %5 %6 %7 %8`。
  4. 重开通讯录，`kill -STOP $p`，等对话框出来，`kill -KILL $p`：对话框跟着消失。
  - 记到：本节；[17](17-app-sandbox.md) §5.2 和 [40](40-testing.md) §6 写上 6T 上看到的。第 1 步两样都没有：把内核配置（`zcat /proc/config.gz | grep -E 'PSI|SCHED_INFO|SCHEDSTATS|TASK_DELAY'`）交给机主。
- 结束应用的宽限期按应用自己的时间算（**未上真机**；开发机上的见 [17](17-app-sandbox.md) §5.5、[40](40-testing.md) §6）：先做完上面「没有响应」的第 1 步（`cpu.pressure` 或 `schedstat` 读得到）。
  1. 开通讯录，`p=` 它的进程号，`kill -STOP $p`，在「切换应用」里停止运行通讯录：约 3 秒后 `journalctl -b -u phone-display -o short-precise | grep 'asked to end'` 有 `still running 3.…s after it was asked to end (0s of it waiting for a CPU, 0s for the disk); killing it`（停住的进程不在等 CPU 也不在等盘，一点不挪）。
  2. 挤着：`for i in $(seq 8); do sh -c 'while :; do :; done' & done`，打开便签（karioui-notes），新建一条、写几个字存下，看到存好了马上在「切换应用」里停止运行它；日志里不该有便签的 `still running … killing it`（有的话记下那一行：括号里是它等 CPU 和等盘的时间，加起来最多 6 秒）；再打开便签，刚存的那条在。挤着照第 1 步再来一遍：还是约 3 秒杀，括号里接近 0 秒。然后 `kill %1 %2 %3 %4 %5 %6 %7 %8`，删掉新建的那条便签。
  3. 等盘（2026-12-09 加的）：`cat /sys/fs/cgroup/phone-apps.slice/app-*notes*.scope/io.pressure` 要有 `some … total=` 一行（Shell 读的是它；没有的话等盘的时间照旧算在应用头上，记下来）。让闪存忙起来：`dd if=/dev/zero of=/var/lib/phone/ddfill bs=1M count=1024 conv=fsync &`（正好有应用在更新也行），打开便签，新建一条、写几个字存下，看到存好了马上在「切换应用」里停止运行它；日志里不该有便签的 `still running … killing it`（有的话记下那一行，括号里的等盘那段最多 6 秒）；再打开便签，刚存的那条在。然后 `wait; rm /var/lib/phone/ddfill`，删掉新建的那条便签。低内存清理不在此列：它有意不等慢闪存（[17](17-app-sandbox.md) §5.5）。
  - 记到：本节；[17](17-app-sandbox.md) §5.5 写上 6T 上看到的。第 2 步便签被杀了的：那一行连同当时的 `cat /sys/fs/cgroup/phone-apps.slice/app-*notes*.scope/cpu.pressure` 交给机主；第 3 步的，连同当时的 `io.pressure`。
- 跑，按住电源键不放（整机，[28](28-battery.md) §7；2026-11-25 按住会重启，§16.11；报告 007 上按住不熄屏，约 12 秒后重启，像是 PMIC 的复位；报告里没有下面第 1、3 步的结果）：
  1. 先读 PMIC 的设置（**未验证**：寄存器照 Qualcomm 下游 qpnp-power-on 驱动的表，目录名照主线的 SPMI 命名）：`mount -t debugfs none /sys/kernel/debug`，`ls /sys/kernel/debug/regmap/` 里找 pm8998（pmic@0，主线上叫 `0-00`），`dd if=/sys/kernel/debug/regmap/0-00/registers bs=9 skip=$((0x840)) count=4 2>/dev/null`（每行 9 个字节，只读这四个寄存器）。四行是 PON 的 `KPDPWR_S1_TIMER`（0x840，低 4 位是 0、32、56、80、138、184、272、408、608、904、1352、2048、3072、4480、6720、10256 ms 里的第几个）、`KPDPWR_S2_TIMER`（0x841，低 3 位是 0、10、50、100、250、500、1000、2000 ms 里的第几个）、`KPDPWR_S2_CNTL`（0x842，低 4 位是复位方式：1 热复位、4 关机、7 硬复位）、`KPDPWR_S2_CNTL2`（0x843，最高位是 1 就开着）；按住到复位是 S1 加 S2。
  2. 屏上的 Shell 里按住电源键，别的不按，用秒表记到屏幕灭、重新开机几秒。
  3. 回来以后 `journalctl -b -1 -o short-precise | tail -20`：最后几行是 `phone-paint: power key down`、`power key: from the renderer: long press …`、`power key: long press …: the power menu`，之后没有 `Reached target Reboot`、`systemd-shutdown` 这类行，就是 PMIC 复位（不是 Kario）；有的话记下它前面几行。`grep -o 'androidboot.startupmode=[^ ]*' /proc/cmdline`，和一次 `reboot` 以后的比一比。
  4. 记到：[28](28-battery.md) §7「按住电源键不放会重启」那一条（几秒、S1、S2、复位方式）。
- 跑，挂起（整机）：`systemctl stop phone-bringup-awake`（2026-11-26 以后构建的镜像拔掉 USB 线也行；一夜耗电、来电、短信、闹钟、亮屏耗时照 §14.19）；息屏 30 秒以后 `journalctl -u phone-display | grep sleep:`（`sleep: mem after …`，或者 `sleep: off (…)` 写着为什么不挂起；2026-11-25 以前构建的镜像这几行只在 `/run/phone/shell.log`），`cat /sys/power/suspend_stats/success`；分别用电源键、第二部手机打来的电话和短信、3 分钟以后的闹钟叫醒它（`sleep: woke after … (…)`）；自测 `--only '^挂起'`（`phone-bringup-awake` 没停时它跳过，写着 `needs sleep: the wake lock phone-bringup is held`，§16.10；停了以后要过）。
- 跑，电源键叫醒（整机，[28](28-battery.md) §7；2026-11-23 在 Nura 的 chroot 里 RTC 叫得醒、电源键叫不醒，那时 `pm_wakeup_irq` 还不存在，事后也没有记下中断数）。用这棵树构建的镜像（它的内核有 `CONFIG_PM_DEBUG`，才有 `/sys/power/pm_wakeup_irq` 和 `pm_debug_messages`）。电源键的设备是 PON 下面的平台设备 `c440000.spmi:pmic@0:pon@800:pwrkey`：它的属性在 `/sys/bus/platform/devices/c440000.spmi:pmic@0:pon@800:pwrkey/power/`，也就是输入设备 `pm8941_pwrkey` 的 `device/power/`；`/sys/class/wakeup/wakeupN` 是它的唤醒源，那里没有 `power/wakeup`（要看 `wakeupN/device/power/wakeup`）。
  1. 挂起前（USB 控制台里）：

     ```
     echo 1 > /sys/power/pm_debug_messages
     P=/sys/bus/platform/devices/c440000.spmi:pmic@0:pon@800:pwrkey
     snap() { date; cat /sys/power/pm_wakeup_irq; grep -H . /sys/power/suspend_stats/success /sys/power/suspend_stats/fail /sys/power/suspend_stats/last_failed_*; grep -H . $P/power/wakeup*; grep pm8941_pwrkey /proc/interrupts; }
     snap > /var/lib/kario-test/wake-before.txt 2>&1
     nohup sh -c 'while :; do sleep 2; { date; cat /sys/power/suspend_stats/success; grep pm8941_pwrkey /proc/interrupts; } >> /var/lib/kario-test/wake-loop.txt; sync; done' > /dev/null 2>&1 &
     ```

     `$W facts` 也行：`== sleep` 一节有同样的东西（`key wake-up source pm8941_pwrkey:` 一行下面）。应该：`$P/power/wakeup` 是 `enabled`；`pm_wakeup_irq` 还没有唤醒时报 `No data available`。
  2. 等它睡（日志 `sleep: mem until …`，USB 随之断开），过一分钟按一下电源键（短按，不到半秒）。
  3. 屏幕亮了、USB 回来以后（约 10 秒）：`snap > /var/lib/kario-test/wake-after.txt 2>&1`，`dmesg | grep -E 'PM: suspend (entry|exit)|Triggering wakeup|pwrkey|dsi|dpu' | tail -30`，`journalctl -b -u phone-display -o short-precise | grep -E 'sleep:|screen (on|off)|panel'`（2026-11-25 以前构建的镜像，Shell 的这些行只在 `/run/phone/shell.log`）。
  4. 应该：`pm_wakeup_irq` 是 `/proc/interrupts` 里 `pm8941_pwrkey` 那一行开头的号（上次是 90）；`suspend_stats/success` 加 1；`pm8941_pwrkey` 的中断数加 1 或 2（按下、松开各一次）；dmesg 有 `PM: suspend exit` 和 `Triggering wakeup from IRQ 90`；Shell 的日志有 `sleep: woke after …s (irq 90)` 和 `screen on (key)`。`$P/power/wakeup_count`、`/sys/class/wakeup/wakeupN/event_count` 还是 0 是正常的：pm8941-pwrkey 只把它的中断设成唤醒中断（`enable_irq_wake`），从不向自己的唤醒源报事件，所以这两个数说明不了按键叫没叫醒手机。
  5. 屏幕没亮：`screen on (key)` 有、`panel: the renderer could not turn it on …`、`phone-paint: panel on in … ms, but …` 或 dmesg 里有 DSI、DPU 的错，是显示在恢复以后起不来（§9.1 的显示链路，不是唤醒）；没有 `sleep: woke after`，就等 15 分钟（Shell 最迟 15 分钟让 RTC 叫醒一次），USB 回来了再照第 3 步取；还不回来就长按电源键重启，`journalctl -b -1 -u phone-display | grep -E 'sleep:|screen'` 和 `wake-loop.txt` 的最后几行（睡着时它不写，醒来又写）告诉我们醒没醒过。
- 跑，关机（整机，[28](28-battery.md) §7）：这块内核的关机走 PSCI 的 `SYSTEM_OFF`，`pm_power_off` 不是空的；上次 `systemctl poweroff` 2 秒后又开机时插着 USB 线，6T 插着充电器时 PMIC 可能自己又开机（ABL 的 `off-mode-charge:1`）。分开试：
  1. 拔着线：`systemd-run --on-active=20 systemctl poweroff`，20 秒内拔掉 USB 线，等两分钟：手机一直关着才算关机成功。按电源键开机以后，`$W facts` 的 `== watchdog and the last boot's end` 一节：上一次启动 journal 的最后几行（`systemd-shutdown[1]: Powering off.`），pstore 里上一次的内核控制台最后一行：`reboot: Power down` 是内核调了 PSCI 关机，`reboot: System halted` 是内核没有关机的办法（那样手机停在原地，不会重启）。
  2. 插着线：同样关机，记下几秒以后又亮、屏幕上是充电的画面还是开机，`journalctl --list-boots` 多了几次启动。2026-11-26 以后构建的镜像应该进关机充电（下一条），不进 Shell。
  3. 记下：拔线、插线各自关没关住，几秒后又开机，pstore 最后一行。
- 跑，关机充电（整机，[28](28-battery.md) §10；2026-11-26 以后构建的镜像。报告 009 上插着线从电源菜单关机，进了充电画面（只有电量），第一次按住不开机、第二次才开，§16.15；下面各步除了写明的，**未上真机**）：
  1. 插着线 `systemctl poweroff`，用秒表记：关机到屏幕重新亮几秒，亮起来时屏幕上是什么（应该：引导程序的画面以后是待机界面式的大电池和百分比、「正在充电，N%」、下面一行充电电流（如「1520 mA」，bq27411 报 `current_now` 才有）、「长按电源键开机」，上面一条状态栏，别的没有，没有 Shell）。
  2. 等它熄屏（应该 5 秒），短按电源键：一按下就亮，松开后亮 5 秒又熄；亮着时短按一下就熄。按住电源键：一按下就亮，提示变成「继续按住，即可开机」，提示上面一条进度条从按下起约 2 秒填满，满了提示「正在开机…」，手机重启进 Shell（按住太久会碰上 PMIC 的复位，§14.10 上面「按住电源键不放」；记下两者谁先到）。2026-11-28 以前构建的镜像要松开或按满 2 秒才亮，没有进度条。
  3. 进 Shell 以后：`journalctl -b -1 -o short-precise | grep -E 'phone-charger|androidboot.mode'`：应该有 `phone-charger-generator: androidboot.mode=charger: booting phone-charger.target`，`phone-charger` 每按一次电源键一行（`power key: pressed`、`power key: held`），最后一行 `reboot`；`journalctl -b -1 -u ModemManager -u phone-display -u iwd -u bluetooth` 是空的（没起过），`journalctl -b -1 -k | grep -e q6v5 -e ath10k` 也是空的（基带、Wi-Fi 没加载）。
  4. 再插着线关机，进了充电画面以后拔线：屏幕写「充电器已拔出，即将关机」，3 秒后关机；等两分钟，手机一直关着。按电源键开机，`journalctl -b -1 | tail`：有 `charger unplugged: powering off in 3s unless it comes back`、`poweroff`，最后是 `Powering off.`。
  5. 充电画面亮着时 USB 控制台在不在（bring-up 镜像的 `phone-bringup-usb` 挂在 sysinit.target 上，应该在；唤醒锁 `phone-bringup-awake` 挂在 multi-user.target 上，不在）：在的话 `cat /run/phone/charger` 是一行 JSON（屏幕、面板、电量、`charging`、`status`、`current_ua`、`sleep`），`systemctl list-units --state=active | grep -c service` 记下数，`cat /sys/class/power_supply/*/current_now` 记下充电电流和 Shell 里同样插着线时比。充电电流（2026-11-26 以后构建的镜像，**未上真机**）：屏幕上那一行的 mA 和 bq27411 的 `current_now`（µA）除以 1000 一样；记下 `current_now` 充电时是正还是负（sysfs 的规定是正；屏幕只写大小）、电脑的 USB 口和原装充电器各多少 mA。
  6. 熄屏挂起（2026-11-26 以后构建的镜像，**未上真机**）：USB 控制台里 `journalctl -b -u phone-charger -o short-precise | grep sleep:`：开头一行 `sleep: mem 5s after the screen goes off; woken by the power key, the RTC every 10m0s and the chargers …`（列着 PMI8998 的充电器；写的是 `sleep: off (…)` 就记下为什么）。熄屏 10 秒以后 USB 控制台跟着手机睡了（断开）。按一下电源键：屏幕亮、USB 回来，`sleep: woke after … (irq …)`，中断号是 `pm8941_pwrkey` 那一行的（§14.10 上面「电源键叫醒」）。再等它睡，拔下充电器：应该几秒内醒来、写「充电器已拔出，即将关机」、3 秒后关机（`journalctl -b -1 -u phone-charger` 里 `sleep: woke after … (irq 121)` 一类、`charger unplugged`）；不醒的话，最迟 10 分钟后 RTC 叫醒它再关机，记下用了多久。插着线放半小时，`cat /run/phone/charger` 的 `sleeps` 大约是 3（每 10 分钟一次 RTC），电量在涨。充到 100% 以后屏幕上写「已充满」时 bq27411 的 `status` 是 `Full`。
  7. 电量太低不开机（可选，要把电池用到 3% 以下，**未上真机**）：Shell 里用到 2% 左右关机，插上线进关机充电：那一行是「正在充电，2%，电量过低，无法开机」；按住电源键 2 秒：不重启，提示「电量到 3% 时开机」；接着充，到 3% 自己重启进 Shell（`journalctl -b -1 -u phone-charger | grep battery`：`battery at 2%: too low to start; starting at 3%`、`battery at 3%: starting`）。记下从 2% 到 3% 用了几分钟、按住前和重启前 bq27411 的 `voltage_now`（USB 控制台里 `cat /sys/class/power_supply/bq27411-0/voltage_now`）、开机途中有没有掉电。
  8. 从电源菜单关机（2026-11-27 以后构建的镜像，报告 008，§16.14；报告 009 上点「关机」、确认以后进了关机充电，下面的日志没有取）：不接键盘，插着线按住电源键打开电源菜单，用手指点「关机」：应该先出「要关机吗？」，点「关机」。手机关掉、又被充电器开起来，进的是关机充电（第 1 步那样），不是 Shell。按住电源键开机进 Shell 以后：`journalctl -b -2 | grep 'phone-shell: power'` 有 `power menu: poweroff tapped; asking again` 和 `power: poweroff`（出的是「要重启吗？」、记的是 `reboot` 就是点到了「重启」：记下手指点在哪一行）；`journalctl -b -1 -k | grep phone-charger-generator` 有 `booting phone-charger.target`；上一次启动的命令行（`journalctl -b -1 -k | grep 'Kernel command line'`）里 `androidboot.mode=charger` 后面还有 `androidboot.mode=normal` 时也照样进了关机充电。
  9. 第一次按住就开机（2026-11-28 以后构建的镜像，报告 009，§16.15，**未上真机**）：插着线关机进充电画面，等它熄屏，再等 10 秒（挂起了，USB 控制台跟着断开）。黑屏时按住电源键不放：屏幕应该在按住的时候就亮，出「继续按住，即可开机」和进度条，第一次按住就开机。用秒表记按下到屏幕亮几秒、按下到「正在开机…」几秒（应该约 2 秒：恢复的时间算在 2 秒里，屏幕亮起来时进度条可能已经走了一截）。屏幕亮了却一直黑、或者要按第二次，都记下来。再插着线关机，等它挂起，按住约 1 秒松开：不开机，提示变回「按住电源键开机」，亮 5 秒后熄；亮着时短按一下：熄屏；再按住 2 秒：开机。进 Shell 以后 `journalctl -b -1 -u phone-charger -o short-precise | grep -E 'power key|panel|sleep:'`：每次按下有一行 `power key: down`；挂起时按的那一下是 `power key: down (N ms before the renderer read it)` 和 phone-paint 的 `power key down (N ms before it was read)`，记下 N（恢复要多久）；按满的那次接着是 `power key: held (2000 ms)` 和 `reboot`；有没有 `panel: on, but …; turning it off and on again`（面板恢复后没起来，关了再开），有的话记下那次屏幕黑了多久。可选，USB 控制台在的时候（亮屏、没挂起）：按住电源键时 `cat /run/phone/charger` 有 `"holding":true`。不插线、关着机按住电源键，用秒表记多久开机（振动或第一屏画面），记三次：这是 6T 本身开机要按多久，和充电画面的 2 秒比（[28](28-battery.md) §10「为什么还是 2 秒」）。
  10. 记到：[28](28-battery.md) §10 的「未上真机」几条（亮屏几秒、熄屏、长按、第一次按住开机和恢复后读到按下晚了几毫秒、拔线关机、充电电流和它的正负、挂起和插拔叫醒、低电量不开机、从电源菜单关机），本文 §8 表「关机、重启」一行。
- 跑，重启和看门狗（整机，[28](28-battery.md) §7）：板子的 `[watchdog]` 让重启时 systemd 把 `qcom_wdt` 设成 30 秒（它最多 32 秒，systemd 默认的 10 分钟它不收）。`reboot`，回来以后 `journalctl -b -1 | grep -iE 'watchdog|systemd-shutdown'`：应该有 `Using hardware watchdog /dev/watchdog0: 'qcom_wdt'` 和 `Watchdog running with a hardware timeout of 30s`，没有 `Failed to set watchdog hardware timeout`；`journalctl --list-boots` 里两次启动之间没有一次只活了几秒的启动。那次多出来的启动在 `fastboot reboot` 以后也有（那时 Linux 和 systemd 都不在跑），所以不会全是看门狗的事：还有的话记下来，再在 `/run/systemd/system.conf.d/90-test.conf` 里写 `[Manager]` 和 `RebootWatchdogSec=off`、`systemctl daemon-reexec` 以后重启一次对比；`fastboot reboot` 也照样数一次。
- 运行时的看门狗（整机，[28](28-battery.md) §7，2026-11-30 加的，**未上真机**）：`systemctl show -p RuntimeWatchdogUSec` 是 `30s`；`journalctl -b | grep -i watchdog` 里有 `Using hardware watchdog /dev/watchdog0: 'qcom_wdt'` 和 `Watchdog running with a hardware timeout of 30s`，没有 `Failed to set watchdog hardware timeout`；`cat /sys/class/watchdog/watchdog0/state /sys/class/watchdog/watchdog0/timeout` 是 `active` 和 `30`（2026-12-04 以后的镜像 `pretimeout` 是 `10`，§14.52 第 5 步）。睡着时不复位：拔掉 USB（插着时 `phone-bringup-awake` 不让它睡），熄屏放 10 分钟再按电源键，`journalctl --list-boots` 没多出一次启动，`uptime` 超过 10 分钟，`journalctl -b | grep 'PM: suspend entry'` 有这 10 分钟里的挂起。内核停住时复位（手机会重启）：`cat /proc/sys/kernel/panic` 是 0 时（panic 以后内核不自己重启），`echo 1 > /proc/sys/kernel/sysrq; echo c > /proc/sysrq-trigger`，手机应在约 30 秒里自己重启；不是 0 时这一步测的是 panic 的重启而不是看门狗，记下值、跳过。
- 跑，电源键和保护套归 Shell（整机，[28](28-battery.md) §7）：`busctl get-property org.freedesktop.login1 /org/freedesktop/login1 org.freedesktop.login1.Manager HandlePowerKey HandleLidSwitch` 是 `s "ignore"` 两次；屏上的 Shell 里按一下电源键熄屏，再按一下亮屏，按住长按时间（默认 600 ms）出电源菜单，手机不关机；电源菜单开着时短按一下电源键关掉它、屏幕还亮着，紧接着再按一下熄屏，亮屏后菜单不在了；电源菜单开着不动，等屏幕到时间熄灭，再亮屏时菜单也不在了（[28](28-battery.md) §7；报告 007 上按住约 0.6 秒出菜单，「取消」是第一项、选着，短按只关菜单、屏幕还亮着；其余**未上真机**）；磁铁或磁吸保护套盖上霍尔传感器（`Hall effect sensor`，开关事件，logind 把它当盖子），手机不挂起（`journalctl -u systemd-logind` 里只有 `Lid closed.`，没有挂起）。
- 跑，连按电源键（整机，[28](28-battery.md) §7；2026-11-24 那次 `d4856a3` 上连按几下以后黑屏、没有反应，过一会儿再按，花屏一下又亮了，§16.9）。用这棵树 2026-11-25 以后构建的镜像：Shell 的每一下电源键、屏幕和面板的每次变化、`sleep:` 都进 journal，渲染器写电源键的按下、松开、判断和面板每次开关用了多久；以前的镜像只有 `/run/phone/shell.log`，强制重启就没了。
  1. 先（USB 控制台里）：`mkdir -p /var/lib/kario-test`，`dmesg -w > /var/lib/kario-test/power-dmesg-live.txt &`。
  2. 屏上的 Shell 在待机界面，尽量快地连按电源键十下，停手看屏幕；再五下；再一下；再按住约一秒（出电源菜单，短按一下电源键关掉）。每次停手后数一下屏幕是亮是灭。
  3. 应该：十下以后亮着，五下以后灭，一下以后亮；短按从不出电源菜单，按住一秒出；屏幕不会黑着不动。日志里每一下一行 `power key: short press (held … ms): …`，没有少、没有多；面板一次只换一回（`panel: asking the renderer to turn it …` 后面紧跟 `panel: … in … ms`，之后才有下一个 `asking`）。
  4. 黑屏又出现（黑着、按键没反应）时**先别重启**，USB 控制台里依次抓（不要连着按电源键）：

     ```
     T=/var/lib/kario-test
     journalctl -b -u phone-display -o short-precise | grep -E 'power key|screen (on|off)|panel|sleep:|renderer|drawing in place|page flip' | tail -100 > $T/power-journal.txt
     cp /run/phone/shell.log $T/power-shell.log; cp /run/phone/gui.log $T/power-gui.log
     dmesg | grep -iE 'dsi|dpu|drm|backlight|panel|pwrkey|flip_done|timed out' | tail -100 > $T/power-dmesg.txt
     grep -H . /sys/class/backlight/*/bl_power /sys/class/backlight/*/brightness /sys/class/backlight/*/actual_brightness /sys/class/graphics/fb0/blank /sys/class/drm/card*-*/dpms /sys/class/drm/card*-*/enabled /sys/class/drm/card*-*/status > $T/power-sysfs.txt 2>&1
     for p in $(pidof phone-shell renderer phone-paint); do echo "== $p $(tr '\0' ' ' < /proc/$p/cmdline)"; for t in /proc/$p/task/*; do echo "${t##*/} $(cat $t/wchan)"; done; cat /proc/$p/stack; done > $T/power-ps.txt 2>&1
     ```

     然后按一下电源键，记下屏幕怎样（亮了、花屏一下再亮、还黑）和过了几秒，再跑一遍第一行，写到 `power-journal-after.txt`。还黑就照 §16.5 的办法手动恢复（`echo 0 > /sys/class/graphics/fb0/blank`），记下哪一步管用。
  5. 看什么：Shell 和渲染器对不对得上（Shell 最后的 `screen on|off`、`panel: on|off`，渲染器最后的 `phone-paint: panel … in … ms`）；面板每次开关用了多久；有没有 `panel: the renderer has not answered in 2s`（渲染器卡在内核里：`power-ps.txt` 里它各个线程的 `wchan` 和内核栈）、`could not turn it on`、`but no page flip completed in 500 ms after the panel came on`（面板没起来）、`a page flip was still on its way`、`drawing in place`、`page flip: …`；dmesg 里同一时刻有没有 `DSI PLL(0) lock failed`、`dpu_encoder_phys_cmd_ctl_start_irq` 超时、`flip_done timed out`；`bl_power` 是 0 还是 4（4：面板驱动没开背光，面板没开成）、`fb0/blank`、连接器的 `dpms` 和 `enabled`。
  6. 记到：[28](28-battery.md) §7 的状态行（「连按电源键……**未上真机**」）；本文 §8 的「屏幕」「按键」两行；量到的面板开关耗时交给机主（§14.1）。
- 跑，时钟（整机，[28](28-battery.md) §6；下面各步**未上真机**）。报告 011 是刷机后的第一次开机：Shell 记 `rtc: read-only, the time kept as an offset from it: none kept yet`，时钟停在镜像的 2026-03-13（下面 15 点的几个时间都是这个错的钟上的）；移动数据 15:35:52 就通了，Wi-Fi 15:38:32 也连上了，`systemd-timesyncd` 却到 15:45:03 USB 控制台的 `dbg0` 有了载波（`Network configuration changed`）才第一次去对时，约 10 秒后对上（`Initial clock synchronization`），Shell 接着记 `rtc: offset … kept (ntp)`。这十分钟里要登录验证码、XTRA、BeaconDB 都因为证书「还没生效」失败。networkd 算不算联网只看要求联网的接口：Wi-Fi 是 `Unmanaged=yes`（meta-phone 的 `05-kario-wlan.network`），Shell 给移动数据写的 `.network` 有 `RequiredForOnline=no`（`shell/cellnet.go`），都不算；`dbg0`（bring-up 的 `10-phone-bringup.network`）没写 `RequiredForOnline`，照默认算，就成了唯一要求联网的接口。所以线没接、`dbg0` 没载波时 networkd 算作没联网，timesyncd 不去对时。这是对着日志和配置推出来的，**未验证**；只有带 bring-up 的镜像（测试、内测）有 `dbg0`，没有它的日常镜像只用移动数据时对不对得上时间也**未验证**。刷机后第一次开机、不接 USB 线、只用 Wi-Fi 或移动数据时看一次（`networkctl status` 的 `Online state`、`journalctl -b -u systemd-timesyncd`），记下多久对上时间：
  1. RTC 一直在走：`cat /sys/class/rtc/rtc0/since_epoch` 和 `date -u +%s` 各记一次；`reboot`，回来再记一次：两边加的秒数一样（差不到 2 秒）。关机（不是重启）放 10 分钟以上再开，再比一次：RTC 关机时也在走。`cat /sys/class/rtc/rtc0/hctosys` 是 1（内核按它设过时钟）。
  2. 偏移文件：先连上 Wi-Fi（或者等 NITZ），`cat /var/lib/slots/rtc-offset.json`：`offset_ms` 约等于 `date +%s%3N` 减 `since_epoch` 乘 1000，`by` 是 `ntp`、`network` 或 `user`；`phone-clock show` 最后一行「RTC 加偏移」离系统时钟不到 1 秒。设置 › 日期和时间关掉自动时间、手动设一个时间，文件的 `by` 变成 `user`，再打开自动时间。
  3. 不联网重启：关掉 Wi-Fi、拔掉 SIM 卡（或飞行模式）重启：`journalctl -b -u phone-clock` 有 `the clock set from rtc0 plus the offset kept: …`，开机后的时间和电脑的差几秒以内（不是 1970，也不是上次关机的时间）；`systemd-analyze critical-chain phone-display.service` 里 phone-clock 在 Shell 之前。
  4. 掉过电的 RTC（可选，放到最后）：电池用到自己关机、再充电开机，RTC 有没有从头数（`since_epoch` 变小）；从头数了的话 `phone-clock` 写着 `started over` 不动时钟，联网后时间又对、偏移重存。
  5. 唤醒闹钟：挂起前 `cat /sys/class/rtc/rtc0/wakealarm` 是 RTC 自己的时间加几分钟（`+N` 写进去的），闹钟准时响（上面挂起那条）。
  6. 刷机后第一次开机，不插线（2026-11-29 以后构建的镜像，报告 011，[28](28-battery.md) §6.1，**未上真机**）。回到刚刷机的样子：插着线 `rm -f /var/lib/slots/rtc-offset.json /var/lib/systemd/timesync/clock`，设置里忘掉所有 Wi-Fi，取出 SIM 卡，`poweroff`；拔掉 USB 线再开机，到看完日志以前不插线。开机后状态栏的日期是镜像的日子（2026-11-30 以后构建的镜像，第 7 步），更早的镜像是 2026-03-13 一类的旧日子。
     - 只用 Wi-Fi：连上 Wi-Fi，用秒表记连上到状态栏的日期、时间对了几秒（应该 10 秒以内，不是插线以后）。
     - 只用移动数据：再回到刚刷机的样子，这次插 SIM 卡、Wi-Fi 关着：记下数据连上（状态栏的 4G）到时间对了几秒。运营商发 NITZ 时 Shell 先拿它设时钟（`clock set from the network's time (NITZ)`），那也算对，记下是谁先到。
     - 每次之后插上线看：`journalctl -b -o short-precise -u iwd -u systemd-timesyncd -u phone-display | grep -E 'connected|Network configuration changed|Contacted time server|Initial clock synchronization|network time|NITZ'`：timesyncd 的 `Initial clock synchronization` 在 Wi-Fi 或数据连上以后几秒、在 `dbg0: Gained carrier`（`journalctl -b -u systemd-networkd`）以前；Shell 的 `network time: the network changed before the first synchronisation since boot: timesyncd restarted` 有几行。`cat /run/systemd/netif/state` 里没有 `ONLINE_STATE=offline`（没有这一行，或者是 `partial`、`online`）；`networkctl status dbg0` 的 `Required For Online: no`。
     - 时间没对：拔着线等它对、记下用了多久，插线以后取上面的日志，加上 `networkctl`、`resolvectl status` 和 `timedatectl timesync-status`。
  7. 不早于镜像的日子、时钟慢了的提示、每天漂几秒（2026-11-30 以后构建的镜像，[28](28-battery.md) §6.2，**未上真机**）。
     - `cat /usr/share/phone/image-date.txt` 是一行 UTC 时间（镜像的提交的日子），`phone-clock show` 的第一行是它。
     - 回到刚刷机的样子（第 6 步），不插 SIM 卡、不连 Wi-Fi 开机：`journalctl -b -u phone-clock` 有 `the clock was …, before the image's date: set to it, …`，状态栏的日期是镜像的日子；`systemd-analyze critical-chain phone-display.service` 里 phone-clock 仍在 Shell 之前。
     - 时间还没对的时候，在设置的账号里给 Kario 账号要验证码：提示是「手机的日期不对，服务器的证书还没生效……」，不是「连不上 Kario 账号服务器」。连上 Wi-Fi、时间对了以后再要就成。
     - 同样在时间对之前（2026-12-09 以后构建的镜像，[28](28-battery.md) §6.2）：打开应用商店（配了商店后端的镜像），「商店目录」下面是同一句话，不是「连不上商店：…」。让一个准许了位置的应用要位置（天气的「我的位置」），等半分钟以上，打开设置 › 位置：「Wi-Fi 和移动网络定位」那一行（配了网络定位服务的镜像）、「辅助定位：」那一行（基带给了 XTRA 服务器时）也是这句话，不是 TLS 的错；`grep 'location:' /run/phone/shell.log` 里照旧是 TLS 的原话（`not yet valid`）。时间对了以后：商店刷新目录就有了；位置那两行要等下一次网络定位、接收机下一次打开才变。哪一行没变、说的是别的，截图并取 `shell.log`。
     - 第 3 步（不联网重启）以后 `journalctl -b -u phone-clock` 里没有 `before the image's date`：偏移对的时候不碰它。
     - 可选：关机放一天以上，再不联网开机。记下开机后的时间和电脑差几秒，和 `rtc-offset.json` 的 `at`（偏移上次存的时候），算出每天几秒。应该在 1 秒左右以内；更大是 6T 的 RTC 晶振漂得多，记下来（[28](28-battery.md) §6.2「还没做」的漂移率）。
- 跑，电流（chroot，[24](24-sku-framework.md) §6.3 第 7、8 项）：`$K power-start`，拔掉 USB、息屏一小时以上，`$K power-stop`；开着 Wi-Fi 和飞行模式各一次，Nura 自己待机一次做对照；亮屏电流 `$K power-sample=60`。
- 应该：bq27411 电量计是 Battery 类的第一个；6T 快充用 Dash，不是 USB PD，Kario 只该说「正在充电」（[27](27-usb-typec.md) §1，Dash **未实现**）；6T 没有通知灯，息屏时来短信屏幕亮起（[28](28-battery.md) §2）；`/sys/power/state` 里有 `mem`；电源键、基带的来电和短信（2026-11-26 以后构建的镜像，§16.12）、RTC 都叫得醒它，闹钟照常响。
- 记到：[28](28-battery.md) 的状态行、§1 表「来电、闹钟、插上电源」一行、§2 表「没有灯的板」一行、§5 表「挂起」一行、§6（时钟）、§6.1（刷机后第一次开机的时钟：Wi-Fi、移动数据各几秒）和 §6.2（镜像的日子、时钟慢了的提示、每天漂几秒）的状态、§7（电源键、看门狗、关机）的状态、§8 的前两条和最后一条；板子文件的 `rtc.offset`（RTC 关机、重启都在走就删掉）、`watchdog.reboot`（30 秒收下了、没有多出来的启动就删掉）；[41](41-design-gaps.md) §11 的时钟那一条；[27](27-usb-typec.md) §1；[37](37-motion.md) §3 表里充电的电池（「QEMU 上模拟的电池不充电，没看过」）；本文 §8 的「电池」「休眠」两行。
- 不要：挂起时以为 USB 控制台断了就是死机（它跟着手机睡了，按电源键或等它醒）；插着 USB 线量待机电流；拿 `wakeup_count`、`event_count` 是 0 当作电源键没叫醒（第 4 步）。

### 14.11 按键：6T 没有九宫格

- 跑：蓝牙 HID 键盘当九宫格，照 [24](24-sku-framework.md) §7.4 的表逐个按：F1 或 Tab 左软键、F2 右软键、Enter OK、Esc 返回、Backspace 清除、F5 通话、F4 挂断、F3 切换应用、F6 中英、F7 符号、F8 F9 音量、数字和 `*` `#` 是九宫格的键（按住 600 ms 是长按）；手机自己的电源键（短按亮屏、息屏，按住长按时间，默认 600 ms，是电源菜单）、音量键（调音量，通话中在听筒上调通话音量，见下一条）；chroot 的 `facts` 里 `== input` 有 `pm8941_pwrkey` 和 `Volume keys`。键盘断开再连上以后照样认（[27](27-usb-typec.md) §2）。
- 跑，通话音量（[20](20-audio.md) §10 的「通话音量」，**未上真机**；整机镜像）：
  1. `journalctl -b -u phone-audiod --no-pager | grep 'call volume'` 是 `call volume: earpiece on "RX0 Digital Volume"; no PlaybackVolume in the profile for speaker (calls there keep its volume)`；是 `none` 或没有这一行就抄下来。
  2. 打电话之前 `amixer -c0 cget name='RX0 Digital Volume' | tail -2`，记下 `: values=` 后面的数（配置的音量）和下一行的 `dBscale`。
  3. 给另一部手机打电话，接通后贴着耳朵：不接键盘时第一下音量键只打开触摸（提示「触摸已打开 10 秒」），之后的才调音量。按音量下键：提示「通话音量 70%」，听筒里对方变轻，`cget` 是 `values=-8`（−84 到 +40 dB 的控件；别的范围把两行抄下来）。一直按下键到「通话音量 10%」（`values=-22`），还听得见；按上键到「通话音量 100%」（`values=0`，0 dB），不破音。记下 100% 比第 2 步时响还是轻。
  4. 开免提：音量键提示「铃声音量」（6T 的 `Speaker1` 没有音量控件），`journalctl -b -u phone-display | grep 'no call volume'` 有一行 `no call volume on the speaker`；`RX0 Digital Volume` 回到第 2 步的数。关掉免提：听筒又是刚才调的音量，`cget` 也是。
  5. 挂断：`RX0 Digital Volume` 回到第 2 步的数。再打一通：接通就是上次调的音量。
- 跑，只有电源键和音量键的电源菜单（[28](28-battery.md) §7，**在 6T 上走不到**）：Shell 只在接着的输入设备没有一个按得了 OK 时这样做（`shell/keys.go` 的 `buttonsOnly`），渲染器把触摸屏算作按得了 OK（`paint/src/kms.rs`），所以 6T 断开键盘以后菜单照样靠手指点，音量键照样调音量：报告 007 就是这样。下面五步只在没有触摸屏也没有键盘的板子上，或自测的 `buttons-only on` 下才对得上；在 6T 上要看的是：断开蓝牙键盘（`journalctl -b -u phone-display | grep 'phone-shell: input:'` 里它最后是 `removed`，`pm8941_pwrkey` 和音量键那几行写着 `no OK key`，触摸屏那一行没有），按住电源键出菜单，用手指点每一项都管用。
  1. 按住电源键出电源菜单：第一行写着「音量键移动 · 电源键选择」，选着「取消」；短按电源键，菜单关掉，屏幕还亮着。
  2. 再按住出菜单，音量下键按一下、音量上键按一下（选中项下移又回到「取消」，状态栏下面不出「铃声音量」），短按电源键：菜单关掉，手机不关机。
  3. 再按住出菜单，音量下键按三下到「打开飞行模式」，短按电源键：飞行模式打开（状态栏 ✈）；用同样的办法（音量下键三下到「关闭飞行模式」）关掉它。
  4. 连上蓝牙键盘（日志里它是 `added`，没有 `no OK key`），按住电源键出菜单，键盘的下键移到「关机」，短按电源键：只关掉菜单，手机不关机；音量键这时调音量。键盘的 Esc 和 Enter（选着「取消」时）也关掉它。
  5. 最后（要关机时再做）：断开键盘，按住出菜单，音量下键一下到「关机」，短按电源键，手机关机。
- 应该：表里每个键都对。HID 键盘没有 Fn 层，全键盘的 Fn、Shift 点按和锁定在这里试不到。6T 上电源菜单没接键盘时靠手指点，接着键盘时电源键从不选中菜单里的项；上面五步在只有按键的板子上照走。通话音量的五步都对，最低一档听得见、最高一档不难受。
- 记到：[24](24-sku-framework.md) §7.4「整机类主板……**未上真机**」、音量键那一行的「**未上真机**」和板子文件的 `input.buttons`；[28](28-battery.md) §7 的状态行（「电源菜单……**未上真机**」）；[20](20-audio.md) §10 的状态行（「通话音量……**未上真机**」，100% 太响或太轻也写在那里）；本文 §8 的「按键」一行。
- 做不了：整机自带键盘的 `[keymap]`（KaiOS 一类的矩阵，6T 没有）、[18](18-nokia-form-factors.md) 的全键盘矩阵（§14.16）。

### 14.12 沙箱和内核特性（兼容测试报告的 `sandbox` 字段）

- 跑：两条路各一次。chroot：`$K selftest`（整套，几个小时），或者 §14.1 的 `--only '^(内核特性|沙箱)'`；整机：§14.1 的 `--only '^(内核特性|沙箱)'`（不加 `^` 会连标题里提到沙箱的网页视图、USB 用例一起选上）。在电脑上看报告的 `sandbox`（`kernel`、`missing`、`fallback`）：`python3 -c 'import json,sys; print(json.dumps(json.load(open(sys.argv[1]))["sandbox"], ensure_ascii=False, indent=1))' <cts.json>`；Shell 的日志里有一行 `kernel: Linux …, cgroups …, Landlock ABI …; N protections missing, M done another way`（整机 `journalctl -u phone-display | grep kernel:`）；设置 › 沙箱自检（[17](17-app-sandbox.md) §6）。
- 应该：整机（Kario 的内核：Nura 的配置加 Kario 的片段，§10）上「内核特性」用例通过，`missing`、`fallback` 都是空的，「沙箱自检 13/13 符合预期」，「监听 TCP 端口」显示「拒绝（Landlock）」。chroot 里是 Nura 自己的内核配置，缺什么照实记（`facts.txt` 的 `== kernel` 有 `lsm:`、Landlock、seccomp、cgroup 的配置）；那里「内核特性」带着这份清单跳过（报告的 `sandbox.foreign` 写明内核不是镜像的），「监听 TCP 端口」显示「拒绝（无网络）」（没有 Landlock：端口绑得上，但谁也连不进来）。
- 记到：[24](24-sku-framework.md) §7.5（「QEMU 的主线内核上什么都不缺」后面加 6T 的两种内核）；[17](17-app-sandbox.md) §7 的表（加一行「一加 6T」）；[13](13-prototype.md) §5「内核特性」「沙箱：……」几行。

lockdown 和模块（整机；chroot 里的内核是 Nura 的，那边不跑）：

- 跑：`cat /sys/kernel/security/lockdown`；`ssh root@172.16.42.1 /usr/libexec/phone/module-check.sh`；`dmesg | grep -c 'Lockdown:'`、`dmesg | grep Lockdown: | sort | uniq -c`；`lsmod | wc -l`；`modinfo -F signer nft_masq`。
- 应该：`none [integrity] confidentiality`；`PHONE-MODULES: PASS`（`nft_masq` 和它依赖的加载了，副本被拒绝）；`Lockdown:` 只有 module-check.sh 的副本那一次（`insmod: unsigned module loading is restricted`），没有 `modprobe`、`(udev-worker)` 的；`lsmod` 里有调制解调器、DSP、Wi-Fi、声卡的模块；签名者是 `Kario kernel modules (development)`。
- 记到：§8.3 和 §8 表「模块」一行的「**未上真机**」；[17](17-app-sandbox.md) §7 的表（「一加 6T」那一行写上 lockdown）；[41](41-design-gaps.md) §18。
- 不要：在手机上 `echo none > /sys/kernel/security/lockdown`（降不下来，2026-11-24 试过）；拿别的构建目录的 userdata 配这个启动镜像（模块全部加载不了，§8.3）。
- 不要：把 chroot 的结果当成 Kario 内核的结果（两个内核的配置不同）。

内存上限（[17](17-app-sandbox.md) §5.4：顶在上限上卡住的应用由 Shell 按内存压力结束，阈值是在 QEMU 上定的）：

- 跑：`zcat /proc/config.gz | grep -E 'CONFIG_PSI|CONFIG_LRU_GEN'`（没有 `config.gz` 就看 `ls /proc/pressure`）；`cat /proc/cmdline` 里没有 `psi=0`；§14.1 的 `--only '^兼容测试：应用(超出内存上限|读大量文件)'` 跑 10 遍（chroot 里没有委派的 cgroup 时这两个用例跳过，那就只在整机上）。
- 应该：报告的 `fallback` 里没有 `psi`、`psi-trigger`；「应用超出内存上限」每遍都过，Shell 结束它时日志里有 `stalled at its memory limit` 一行（内核先结束的是 `killed for its memory limit` 一行）；「应用读大量文件」每遍都过，日志里没有它的 `stalled at its memory limit`。
- 记下：每遍「应用超出内存上限」的秒数，谁结束的；`stalled at its memory limit` 那一行的百分比（抖的时候 2 秒里 `full` 占多少，QEMU 上 49%–69%）；「应用读大量文件」时日志里探针的 `at its memory limit` 行的百分比（QEMU 上最多 19%）。6T 的内核开着 MGLRU（`CONFIG_LRU_GEN_ENABLED`），QEMU 的没有，回收的样子不同：两个数靠得太近，就要改 `shell/memstall.go` 的 `stallShare`、`stallFor`。
- 记到：[17](17-app-sandbox.md) §5.4 的「未上真机」；[41](41-design-gaps.md) §6 那一条。

低内存清理和内核的 OOM 杀手（[17](17-app-sandbox.md) §5.1、§5.6；整机）：

- 跑：开机后 `for p in $(pidof phone-shell phone-paint phone-telephonyd phone-smsd phone-pushd ModemManager dbus-daemon iwd bluetoothd); do echo $p $(cat /proc/$p/comm) $(cat /proc/$p/oom_score_adj); done`；`for u in rmtfs tqftpserv 81voltd q6voiced phone-qcom-uim-watch; do echo $u $(cat /proc/$(systemctl show -p MainPID --value $u)/oom_score_adj); done`；`journalctl -b -u phone-display | grep -E 'memory pressure trigger|oom_score_adj'`；打开 6–8 个应用再回待机，等 15 秒，`for d in /sys/fs/cgroup/phone-apps.slice/app-*.scope; do p=$(head -1 $d/cgroup.procs); echo $d $(cat /proc/$p/oom_score_adj); done`；这时的 `free -m`、`cat /proc/pressure/memory`；§14.1 的 `--only '^(内存不足|内存紧张|内核的 OOM 杀手)'`。
- 应该：Shell、渲染器、telephonyd、ModemManager、dbus-daemon 都是 -900，smsd、pushd、iwd、bluetoothd 是 -200；基带的五个服务都是 -900；日志里有一行 `memory pressure trigger on /proc/pressure/memory: some 100ms in 1s`（应用作用域下是整机的压力），没有 `oom_score_adj` 的报错；前台的应用 0，冻结的 900–940；六个用例都过（「内核的 OOM 杀手按角色排系统服务」由 systemd 读 telephonyd、smsd、pushd、iwd 的值，和上面的循环该一样；ModemManager 的只有上面的循环看；chroot 里它跳过，说 `needs systemd`。「内存不足（真的内存压力）」「内存不足（真的 cgroup）」要自测的组是委派的：整机上自测的 scope 是，chroot 里它们跳过，说 `no per-app cgroups`）。
- 记下：开着 8 个应用时的可用内存、`some avg10`，自测最后一步 `mem-report` 的 `PHONE-MEM` 行（每个应用的 PSS）；`selftest.log` 里的两行 `PHONE-MEMFILL:`：`mem-press` 的组用了多少、写了多少 MB、计算器和闹钟各在第几秒结束、当时的 `some avg10`、`memory.events` 的 `high` 动了多少、停顿多久停下来、那时的 `some avg10`；`mem-fill` 的每个应用之前写了多少 MB、内存停顿了多久。6T 的内核开着 MGLRU，回收的样子和 QEMU 的不同，和 [17](17-app-sandbox.md) §5.6 里 QEMU 的数差得多就照实记。
- 记到：[17](17-app-sandbox.md) §5.6 的「未上真机」；[13](13-prototype.md) §5 两个「真的」用例那两行。

低内存清理先告诉应用再结束它（`stopping` 事件，[17](17-app-sandbox.md) §5.1；整机，**未上真机**）：

- 跑：§14.1 的 `--only '^(TypeScript 应用的保活 WebSocket：|TypeScript 应用：|KarioUI 计算器)'`；跑完 `journalctl -b -u phone-display | grep -E 'ending background app|tombstone with|still running'`。
- 应该：三个用例都过（保活那个用例查了示例收到 `stopping`、回去时页面上是离开前台以后才到的「最后一条消息：你好」）；每个 `lowmem-kill` 后面有一行 `tombstone with … bytes of state`，没有 `still running 1s after it was asked to end`。
- 记下：从 `lowmem-kill`（日志里的 `ending background app`）到 `app … exited` 的时间：应用收到事件、再交一次状态、存储落盘都在这里面，6T 的闪存上要多久。
- 记到：[17](17-app-sandbox.md) §5.1「结束之前先告诉它」的「未上真机」。

### 14.13 系统更新和 A/B 槽

userdata 布局里没有 Kario 的 A/B 系统槽、dm-verity 和 RAUC（§11）：增量包、断点续装、后台自动更新都验不了（§14.16）。能看的是 Android 的两个启动槽。A/B 布局的检查（分区大小、回 OxygenOS、刷入、开机、系统更新和退回）在 §15。

- 跑：第一次开机以后 `phone-abslot status`；重启进 fastboot，`fastboot getvar current-slot`，`fastboot getvar all` 里两个槽的 `slot-successful`、`slot-retry-count`、`slot-unbootable`；设置 › 系统更新写着什么。可选，只在 `boot_a`、`boot_b` 都是 Kario（`flash` 写了两个槽）、两个槽的固件一致（§3.2、§15.7）时：`fastboot --set-active=b`，开机后 `phone-abslot status` 里 b 槽是 `successful`。
- 应该：这次启动的槽 `successful`，bootloader 报的和 `phone-abslot` 写的一样；设置说这台手机装不了系统更新（`system.update` 的 `supported` 是 false）。
- 记到：本文 §1 表「A/B 槽」一行、§8 表「槽」一行；[41](41-design-gaps.md) §3。
- 不要：`fastboot --set-active` 到一个不是 Kario 的槽；手工改 GPT 的属性。

### 14.14 辅助功能：按键计时、放大、屏幕阅读器

- 跑：设置 › 辅助功能 › 按键（[19](19-core-apps.md) §1.4）：改了重复延迟和速率以后按住方向键，看重复的快慢（渲染器自己重复，内核的重复丢掉）；改了长按时间以后长按数字键；慢速键（按住够久才算按下）；粘滞键（Shift 点一下管下一个字母，Ctrl、Alt 点一下管下一个键；Alt + 键是长按）；电源键的长按跟着长按时间，但不短于 500 ms（设成 0.4 秒时是 0.5 秒）。两个音量键一起按住：不调音量，3 秒后是辅助功能快捷方式（默认是放大，第一次先问「用辅助功能快捷方式打开放大功能吗？」），不到 3 秒松开什么也不做；一起按住到长按时间是 `a11y` 带 `long`；一个音量键单独按是晚 150 ms 调一格（[23](23-renderer-protocol.md) §2）。视觉：高对比度文字、粗体文字、颜色反转、颜色校正、放大，在面板上看（CPU 路径，[23](23-renderer-protocol.md) §4）。屏幕阅读器：打开以后移动焦点，audiod 的日志（整机 `journalctl -u phone-audiod | grep tts`，chroot 在 `shell-logs/` 里）每句一行 `tts (simulated, no voice): …`，打断和排队跟得上按键；「按需朗读」时按住两个音量键才读。
- 应该：每个设置在真键盘、真音量键上的效果和 [19](19-core-apps.md) §1.4 写的一样；屏幕阅读器在手机上**听不到声音**（语音引擎**未实现**，[20](20-audio.md) §11），只看日志。
- 记到：[23](23-renderer-protocol.md) 的状态行和 §3「phone-paint 这样做……**未上真机**」；[19](19-core-apps.md) §1.4 的状态和「按键的设置在真机的键盘上**未上真机**」；[20](20-audio.md) §11 的状态行（屏幕阅读器那一半）。
- 做不了：单声道和左右声道平衡听不出来（§14.16）。

### 14.15 恢复出厂设置和防盗锁（整机，放在最后做）

- 跑：先在手机上记下 `sha256sum /var/lib/phone/keystore/device.key`（只用来前后比对，不写进文档）；设一个锁屏 PIN 码，设置 › 更多设置 › 恢复出厂设置，输入 PIN 码，最后确认；手机重启。然后 `journalctl -b -u phone-wipe`、`dmesg | grep phone-wipe`、`ls -A /var/lib/phone /var/lib/iwd /var/lib/bluetooth`、`ls /var/lib/slots`，再算一次 `device.key` 的 SHA-256。自测 `--only '^恢复出厂设置（设备）'`（在临时目录里跑镜像的 `data-wipe`，不动真的数据）。
- 应该：`phone-wipe.service` 在 `sysinit.target` 以前跑了：`phone-wipe: factory reset: emptying the data in /var/lib`、`phone-wipe: factory reset: done`；Shell 的数据、Wi-Fi 网络、蓝牙配对都没了，`keystore/device.key`、`device-sm2.key`、`factory/` 还在、SHA-256 不变，有一份新的 `keystore/data.salt`，`/var/lib/slots/wipe` 删掉了；开机像新手机（[31](31-lock-and-biometrics.md) §11.1）。蓝牙键盘要重新配对（§14.7）。
- 防盗锁：账号服务器 2026-11-25 起在内测的云主机上，只在测的时候开。报告 011（2026-11-29，内测镜像，移动数据）上手机用邮箱验证码登录了那里的 Kario 账号（验证码邮件发到了；时钟对上以前要验证码失败，§14.10「时钟」），防盗锁开了起来（Shell 记 `anti-theft lock: armed for …`）；锁开着时恢复出厂设置、开机以后要账号解锁的那一步**未上真机**。自测的「防盗锁：……」（Shell 里模拟的账号服务器，无头）不碰硬件。6T 的持久区就在 userdata 上（A/B 布局也是，[43](43-phone-partitions.md) §3.4），重刷 userdata（§6 的 `flash`）连防盗锁的记录一起没了（[31](31-lock-and-biometrics.md) §11.5 末尾）。
- 记到：[31](31-lock-and-biometrics.md) §11 的状态行、§11.5 表（加「一加 6T」一行）；[19](19-core-apps.md) §1 表设置一行里的「恢复出厂设置……**未上真机**」。
- 不要：手工建 `/var/lib/slots/wipe/request`，或者手工跑 `/usr/lib/phone/data-wipe`（有请求时它真的清空 `/var/lib/phone`）；在 chroot 里试（那里没有清除要的开机步骤 `phone-wipe.service`；自测的这个用例在那里自己跳过，`require-systemd`）。

### 14.16 6T 答不了的

- 120 Hz 和切换刷新率（[08](08-display-adaptive-refresh.md) §7 的验收、§9 第 1、3 条）：6T 的屏只有 60 Hz。
- A/B 系统槽、dm-verity、RAUC、增量包、自动更新（[25](25-system-update.md)）：userdata 布局里没有（§11）；A/B 布局照 §15 做。
- NFC 的卡模拟：门禁卡、交通卡、付款卡（控制器归内核的 NFC 子系统，没有原始的 NCI 节点；读标签照 §14.34）、相机的闪光灯（**未实现**）、屏下指纹（没有驱动）、光线和距离传感器（hexagonrpcd 是 GPL-3.0）。相机本身见 §14.35。
- 耳机、单声道和平衡（[20](20-audio.md) §11：6T 只有一个扬声器，没有耳机插孔）、蓝牙通话和蓝牙音频（**未实现**）、USB 主机和 OTG 键盘（USB 只做设备）、USB 解码器和 DSD（[20](20-audio.md) §9）。
- 整机自带键盘的 `[keymap]`、全键盘矩阵和它的 Fn 层（[18](18-nokia-form-factors.md)）。
- 小区广播（[32](32-messaging.md) §7）：自己发不出来，6T 上 ModemManager 1.24.2 也没有 QMI 的 CellBroadcast（§11.1，**未实现**）；数据漫游：要出境。
- TEE、锁住的 bootloader、量产的设备密钥（[31](31-lock-and-biometrics.md) §11）：**依赖硬件**，6T 上不做。
- 家长远程管理对着真的账号服务器：服务器 2026-11-25 起在内测的云主机上，只在测的时候开；报告 011 上手机登录了它、防盗锁开了起来（§14.15），家长远程管理对着它**未上真机**。

### 14.17 触摸屏：第二种输入（报告 007–011 上了真机；下面各项另写着的**未上真机**）

报告 007：点的位置对、上下拖换焦点、长按约 0.6 秒出选项菜单、息屏时点屏幕不亮屏；左右划没反应，返回回到了待机界面（都在 2026-11-26 改了）。报告 008：上下拖、一屏放得下时拖动不动、左右划、从左边缘往右划返回、点「接听」都对；通话中点屏幕挂不断（那时通话中整个不理触摸）。报告 009：屏幕上的九宫格给闹钟设了时间、文字框里横拖光标跟着手指、通话中按住屏幕触摸开着、松手 10 秒后关掉；九宫格里找不到 `@`（报告 009 §5.2，2026-11-28 改了，下面「九宫格填邮箱」）。报告 011：屏幕上的全键盘填了邮箱（`keypad: "email"`）、数字键盘填了验证码（`keypad: "digits"`），第一次服务器回 403，第二次登录成功；返回都是在正文上往右划（`swipe … from the body: Back`）。

触摸屏换成按键（[10](10-keyboard-interaction-model.md) §2.1）：测试时可以不接蓝牙键盘翻页、打开、返回。驱动（Synaptics RMI4 的 I2C 和 F12）编进了内核（`phone-fajita.cfg`，`tools/sku.py` 核对），不用加载模块；chroot 里是 Nura 的内核加载它自己的 RMI4 模块，`sku.json` 的 `touch` 一样，phone-paint 一样读。

- 跑：不接蓝牙键盘，按电源键亮屏；待机界面点软键栏中间（主菜单），点一格打开应用，点标题栏、从左边缘往右划各返回一次；设置里上下拖（正文跟着手指滚，焦点留在看得见的一行上），主菜单上拖（都看得见：什么也不动），点一行打开，长按一行（选项菜单出来），点菜单外面（关掉）；来一个电话（另一台手机打来），点「接听」（接通以后贴着耳朵时点屏幕没反应，挂断和唤醒触摸见 §14.23），再来一个点「拒接」；息屏后点屏幕。2026-11-26 以后构建的镜像（报告 007 改的）另外：从主菜单打开设置，点标题栏（回到主菜单，不是待机界面）；通知中心和相机的取景框里从左边缘往右划（返回）；图片里左右划、拇指随手一划（换一张，带滑动）；放一段视频，点进度条的中间、四分之三处（跳到 50%、70%）。看 `journalctl -u phone-display | grep -e touchscreen -e "input:"`（chroot：Shell 的 `gui.log`）、`grep touch: /run/phone/shell.log`（每个拖动和划一行：手指走了多远、多久、从哪里开始、认成了什么）和 `dmesg | grep -i rmi4`。
- 应该：手指落在哪就是哪：左上角点的是左上角，没有左右、上下颠倒或 x、y 对调（触摸屏的坐标照内核报的范围铺满 1080×2340 的面板，phone-paint 去掉上下各 80 行留黑的，落在那些行上的不理）；`dmesg` 里 RMI4 的 F01、F12 都探测到，没有 `Failed to read` 一类的错；`/sys/kernel/security/lockdown` 照旧 `[integrity]`；长的页面拖动时正文跟着手指，松开不弹回；整页都看得见时拖动焦点不动；从边缘划的手指在日志里起点 x 小于 20、横着划到 24 以上就是返回，认不出时日志的那一行说为什么（太短、不够横、不是从正文开始）；长按 600 ms 出菜单；息屏时点屏幕不亮屏，亮屏以后第一下就算数；键盘锁着时点了没反应，来电照样能点；双指同时按只跟第一根。
- 记到：板子文件的 `unverified` 删掉 `display.touchscreen`（上面几次报告已经够了，删不删是机主的事）；本节和 [10](10-keyboard-interaction-model.md) §2.1 的「**未上真机**」。坐标颠倒或对调：在设备树的 RMI4 节点上改（`touchscreen-inverted-x` 一类的属性），不在渲染器里补；没有触摸设备：`dmesg | grep -i rmi` 看探测失败在哪（供电 `vreg_l28a_3p0`、`ts_1p8_supply`，复位）。
- 屏幕上的九宫格（2026-11-27 以后构建的镜像，[10](10-keyboard-interaction-model.md) §2.1）：不接蓝牙键盘，打开闹钟，新建闹钟：时间框有焦点，屏幕下方出只有数字的键盘，点 0 7 3 0；点标签框换成九宫格，点 `#` 到 Abc，点 2 两下、← →、退格；点 `#` 回到拼音，点 9 4 6 6 4，候选栏出在键盘上面，点 OK 选字；点标题栏（先关掉联想，再收起键盘，页面还在），再点标签框（键盘回来），点 OK（焦点到保存按钮，键盘收起），点软键栏中间保存；再接上蓝牙键盘，点一个输入框：不出键盘。看 `grep keypad: /run/phone/shell.log`（每次换样子一行）。应该：键的字看得清，按得准（一个键约 15 × 9.5 mm），点哪个键打的是哪个；连按同一个键在 1 秒内换字母；按住 0 在号码框里是 `+`；页面的焦点行没被键盘挡住。记到本节和 [10](10-keyboard-interaction-model.md) §2.1 的「**未上真机**」；键太小、太挤或点偏了，记下哪个键、点在哪里，在 `paint/src/paint.rs` 的 `KEY_H` 和 `keypad` 改，不在这里补。
- 九宫格填邮箱、Kario 账号发验证码（2026-11-28 以后构建的镜像，报告 009 §5.2、§5.4，[10](10-keyboard-interaction-model.md) §2.1；**未上真机**）：不接蓝牙键盘，设置 › 账号 › Kario 账号。
  - 跑：邮箱框有焦点，看九宫格：上面多一行 `@` `.` `-` `_` `.com`，`*` 下面写着「符号」。先只点几个字母（点着时 `*` 下面换成「下一个」）、不点 `@` 就点 OK（`*` 下面回到「符号」）；再点 `*` 看符号表，按返回关掉。然后点出自己账号的邮箱：`#` 点两下到 abc，字母用多击，`@`、`.`、`.com` 各点一下；点 OK。到了验证码页马上点「重新发送验证码」（服务器一分钟内只发一次，要拒绝）。验证码到了以后用九宫格点进去，点 OK 登录。看 `grep keypad: /run/phone/shell.log`（邮箱框上是 `keypad: "address"`，验证码框上是 `keypad: "digits"`）。
  - 应该：`@` `.` `-` `_` `.com` 点一下上屏一个，前面多击还没定的字母先上屏；符号表只有一页、标题「符号」，里面的 `@` 是半角的，没有全角的 `＠`、`，`、`。`；邮箱框里打不出全角字。没有 `@` 时点 OK，邮箱框正上方写着里面没有 @、邮箱地址长什么样，没有「正在发送验证码…」；发出以后页面写着验证码已发到哪里、几分钟有效，验证码框在屏幕上、有焦点，键盘换成只有数字；重新发送被拒绝时，邮箱框下面、「验证码已发到」上面写着要等多久（第一页上服务器拒绝、发不出去、连不上时，原因写在邮箱框正上方）；提示整个看得见，没被键盘挡住，开头没有 `account.add:`。
  - 记到：本节和 [10](10-keyboard-interaction-model.md) §2.1 的「**未上真机**」。哪一步没反应、提示被键盘挡住、验证码框不在屏幕上，截屏并记下是哪一页、`keypad:` 那一行是什么、提示的原文；报告里不写邮箱地址和验证码。
- 数字键盘上的 `+` `:` `.` `,`（2026-11-28 以后构建的镜像，机主的报告：闹钟时间框打不出「+10」；输入框的 `accept`，[10](10-keyboard-interaction-model.md) §2.1；**未上真机**）：不接蓝牙键盘。
  - 跑：打开闹钟，新建闹钟：时间框的数字键盘上 0 左边是 `+`、右边是 `:`（号码键盘上 `*` `#` 的位置）。点 `+` 1 0，点 OK（键盘换成全键盘），点软键栏中间保存一次；记下提示的时间和当时的钟点。再新建一个，点 7 `:` 3 0，保存。然后：支付示例 › 转账，金额框的键盘 0 左边是 `.`，点 1 2 `.` 5（不转，按返回）；设置 › 流量 › 每月流量，同样点 0 `.` 5（不存，按返回）；短信新信息的收件人框是号码键盘，上面多一行 `,`，点一个号码、`,`、另一个号码（不发，按返回）。最后删掉两个闹钟。看 `grep keypad: /run/phone/shell.log`（时间框、金额框上是 `keypad: "digits"`，收件人框上是 `keypad: "phone"`）。
  - 应该：`+` `:` `.` `,` 点一下上屏一个，和旁边的 0 一样大、一样好按；时间框里是 +10、7:30，金额框里是 12.5；第一个闹钟的提示是当时往后 10 分钟，第二个是 07:30；号码键盘照旧（按住 0 是 `+`）；文字框（标签框）下面是全键盘，不是这个数字键盘。
  - 记到：本节和 [10](10-keyboard-interaction-model.md) §2.1 的「**未上真机**」。哪个键不在、点了没上屏或上屏的不对，截屏并记下是哪个框、`keypad:` 那一行；键太挤，在 `paint/src/paint.rs` 的 `keypad` 改。
- 屏幕上的全键盘（2026-11-28 以后构建的镜像，[10](10-keyboard-interaction-model.md) §2.1；**未上真机**）：文字框、邮箱框、网址框、密码框下面是全键盘，数字、号码、日期框还是九宫格。不接蓝牙键盘。
  - 跑：通讯录，右软键新建联系人。姓名框下是全键盘：四行，最下面一行有「123」、输入法键、`,`、← 空格 → `.`、OK。点 l i m i n g，候选栏出在键盘上面，点 → 再点空格键，姓名框里是选中的那个词；点 ⇧ 看字母变大写，点 a（大写 A，⇧ 放开），点 ⇧ 两下（变 ⇪，一直大写），再点一下放开；退格删掉。点输入法键换到英文，打一个词（句首大写），点空格键；按住 e 不放到出 é，再按住一次换成 è。点号码框：换成拨号的九宫格。点备注框：又是全键盘。点邮箱框：最下面一行有 `@` `_`，字母小写；点出一个邮箱，中间用「123」打两个数字、「ABC」回到字母，点 OK，再点右软键保存，看联系人页；最后删掉这个联系人。设置 › 更多设置 › 屏幕键盘用九宫格打开，再新建联系人：姓名框、邮箱框是九宫格；回去关掉。接上蓝牙键盘点一个输入框：不出键盘。看 `grep keypad: /run/phone/shell.log`（姓名框 `keypad: "qwerty"`、邮箱框 `"email"`、号码框 `"phone"`；换框时 `keypad: the input method takes the qwerty keys`、`… the t9 keys`）。
  - 应该：一个字母键约 6.8 mm 宽、9.5 mm 高，点哪个打哪个，用拇指点中间一行、两边的 q p a l 时不误碰旁边的键；字看得清，「123」「ABC」「#+=」「OK」「.com」不被截断；⇧ 开着和关着看得出不一样；候选栏、焦点所在的行没被键盘挡住；数字页的数字点一下打那个数字（拼音拼到一半点数字：先上屏第一个候选，再打数字）；邮箱框里打不出全角字；离开文字框回到待机，待机的提示照旧是九宫格的（「数字键拨号」）。
  - 记到：本节和 [10](10-keyboard-interaction-model.md) §2.1 的「**未上真机**」。键太小、点偏了，记下哪个键、点在键的哪边、用的哪只手的拇指；键宽在 `shell/softkeypad.go` 的 `qwertyRows`（每个键的 `W`）改，键高在 `paint/src/paint.rs` 的 `KEY_H` 改，不在这里补。
- 跟着手指（比报告 011 的镜像（`bd0a31d`）新的镜像，它里面还没有 `shell/drag.go`、`paint/src/gesture.rs`；机主的决定：触摸手机上的动效要像安卓那样跟着手指；[10](10-keyboard-interaction-model.md) §2.1「跟着手指」、[37](37-motion.md) §5 第 12 条；**未上真机**）：不接蓝牙键盘；设置 › 显示与亮度 › 动画效果是「标准」，放大镜、颜色滤镜关着。用 CPU 画的镜像（默认的，§8.1）；GPU 的测试镜像上只有列表跟手，页面照旧在抬手以后才滑。
  - 跑：
    - 返回：从主菜单打开设置，点「蓝牙」。从左边缘往右慢慢拖到半个屏幕宽，左右来回拖几下，最后拖回边上，停一下再松手（弹回，还在蓝牙页）；再拖出一指宽，停一下松手（回到设置）。再点「蓝牙」，从左边缘往右一下甩出去（回到设置）。
    - 照片：打开图片，打开一张照片。往左慢慢拖，不到屏幕中间就松手（弹回这一张）；拖过中间松手（下一张）；只拖一小段，但快速一甩（下一张）；往左拖过中间，再往回一甩松手（弹回这一张）；往右拖（上一张）。甩出去以后、照片还在滑的时候手指按下去接住它，再往回拖。
    - 列表：回到设置，在列表上快速往上一甩（接着滚、慢慢停下）；再甩一次，滚着的时候手指按一下（马上停住）；慢慢拖着松手（停在松手的地方）。
    - 熄屏：点「蓝牙」，从左边缘往右拖着不松手，另一只手按电源键熄屏，再松手；按电源键亮屏（还在蓝牙页）。
    - 看 `grep touch: /run/phone/shell.log`：
      - 渲染器拿走的拖动一行 `the renderer follows the finger: back drag …`（照片是 `side`，列表是 `scroll`）；
      - 过去时一行 `went through on …: esc`（照片往左是 `right`，往右是 `left`），弹回是 `went back where it was: nothing`；
      - 甩出去的列表是 `let go, stopped at …`，滚着时接住是 `stopped the list scrolling on`。
  - 应该：
    - 拖着时页面、照片一直贴着手指，不一下一下地跳，也不落后一截；
    - 下面露出的是返回会去的那一页（设置的列表），和松手以后显示的一样，不闪一下换掉；
    - 松手以后从手指的速度接着走，不顿一下，不越过头再弹回；弹回去的页面原样留着；过去以后不再滑第二次；
    - 旁边那张照片进来时已经画好，不是空白；
    - 列表甩得越快滚得越远，慢慢停下，到头就停；接住时没有打开那一行，也没出菜单。
    - 熄屏时拖着的作罢：亮屏后还在原来那一页，屏上不留拖了一半的画面，日志里那次拖动是 `went back where it was: nothing`，没有 `went through`。
  - 记到：本节、[10](10-keyboard-interaction-model.md) §2.1 和 [37](37-motion.md) §3「跟手的动效」的「**未上真机**」。
    - 拖着时卡、跟不上：用另一台手机录一段慢动作视频，记下是哪一种拖动（返回、照片、列表）。
    - 甩得太远、太近，停得太快、太慢，弹回和过去的界线不对：记下感觉，常数在 `paint/src/gesture.rs`（`FRICTION_MS`、`FLING`、`SETTLE_MS`）。
    - 该跟手却没跟（日志里没有 `the renderer follows the finger`）：记下是哪一页、日志的那几行。
- 从右边缘返回（2026-12-01 以后构建的镜像，报告 016 §2.6：用户以为两边都能划回去，像现在的安卓；[10](10-keyboard-interaction-model.md) §2.1；**未上真机**）：不接蓝牙键盘；动画效果、放大镜、颜色滤镜同上一条。
  - 跑：
    - 返回：从主菜单打开设置，点「蓝牙」。从右边缘往左慢慢拖到半个屏幕宽，再拖回边上，停一下松手（弹回，还在蓝牙页）；再拖出一指宽松手（回到设置）。再点「蓝牙」，从右边缘往左一下甩出去（回到设置）。
    - 页面不跟手的地方：从状态栏拉下通知中心，从右边缘往左划（回到待机界面）。
    - 别的手势：打开图片里的一张照片，从屏幕中间往左划（下一张），从右边缘往左划（返回图片列表）；设置里在列表上上下拖（照旧滚动）。
    - 键盘：设置 › 账号 › Kario 账号，邮箱框下出全键盘。点 P、L、退格各一下（打字、删字，不返回；不点 OK：邮箱框里它会发验证码）；从退格往左滑出去（键盘还在，页面还在）；在键盘上面的正文上从右边缘往左划（先收起键盘），再划一次（返回）。
    - 看 `grep touch: /run/phone/shell.log`：跟手的一行 `the renderer follows the finger: back drag …`，Shell 认的一行 `swipe -27 × +2 px in … ms from the body: Back`（往左是负的）。
  - 应该：
    - 从右边拖时这一页往左走，下面的设置列表从右边露出来（压暗，跟着手指往外移），和从左边拖时左右对称；松手、弹回、甩出去和从左边一样；
    - 右边缘不比左边缘难摸到：拇指从屏幕右侧滑进来就算（手指落在右边 20 个逻辑像素以内，6T 上约 5.6 mm）；
    - 翻照片、拖列表时没有误返回；键盘右边的键照常打字。
  - 记到：本节、[10](10-keyboard-interaction-model.md) §2.1 和 [37](37-motion.md) §3「跟手的动效」的「**未上真机**」。从右边划不回去时记下页面和日志那一行认成了什么（认成 `→` 是手指落下时不在右边 20 个逻辑像素以内，日志里没有起点）；右边缘太宽、太窄（误返回或摸不到），记下用的哪只手，边缘宽度是 `shell/touch.go` 的 `touchEdge` 和 `paint/src/gesture.rs` 的 `EDGE`，两边一起改。
- 点按和长按照手指的时间算（2026-12-09 以后构建的镜像，[10](10-keyboard-interaction-model.md) §2.1，[23](23-renderer-protocol.md) §3 的 `touch` 的 `ms`；**未上真机**）：不接蓝牙键盘。
  - 跑：设置里长按一行五次（选项菜单出来，点外面关掉），用慢动作视频看手指按下到菜单出来多久；点一行五次（打开它，按返回）；页面正在滑进来、滑出去时（刚点开一行、刚按返回）马上点一行，十次；打开图片，左右划几张照片。看 `grep touch: /run/phone/shell.log` 里划的那几行 `swipe … in N ms`。
  - 应该：长按约 0.6 秒出菜单，和以前看不出差别（多出的不到一个面板周期）；没有一次点成了选项菜单；划的那几行的毫秒是手指划的时间（一划一两百毫秒），页面在滑的时候也不变长。
  - 记到：本节、[10](10-keyboard-interaction-model.md) §2.1 和 [23](23-renderer-protocol.md) §3 的「**未上真机**」。点成了长按，或长按晚得看得出：记下当时屏幕上在做什么，连同那几秒的 `journalctl -u phone-display`（phone-paint 慢的帧）和 `grep touch: /run/phone/shell.log`。
- 不要：chroot 里 Nura 的显示管理器还在跑时测（它的界面也读触摸屏；`setup` 停掉它）；拿蓝牙键盘的键和触摸混着测同一个问题（分不清是谁的）。

### 14.18 提醒滑块：声音开关（报告 008、009 上了真机）

报告 008：开机 `sound switch: ring`，拨一档一行（`silent`、`vibrate`、`ring`），通话中拨也管用。报告 009：滑块在静音时闹钟照常响。下面没写到的（状态栏的图标、设置那一行、来电时拨、自测）**未上真机**。

侧面的三段式提醒滑块是主线设备树里的 gpio-keys「Alert slider」，报 `ABS_SND_PROFILE`（[24](24-sku-framework.md) §6.1）；板子的 `[input] sound_switch` 写着它，phone-paint 启动时读它的位置，之后每拨一下报给 Shell，Shell 照它定声音模式：上静音（来电和通知不响不振），中振动，下响铃；三档闹钟都照常响（[20](20-audio.md) §4.1）。gpio-keys 编进了内核（`CONFIG_KEYBOARD_GPIO=y`，`phone-fajita.cfg`，`tools/sku_test.py` 核对）；chroot 里是 Nura 的内核，设备树一样。

- 跑：`facts` 看 `== input`；`cat /proc/bus/input/devices` 找 `N: Name="Alert slider"`。滑块拨到中间开机（或重启 phone-display，chroot 里重开 Shell），再拨到上、下、中各停几秒；每一档：看状态栏、提示条；打开「设置 › 声音与振动」看那一行；用另一台手机打进来听、摸，挂掉；滑块在上（静音）时用「时钟」定一个一两分钟后的闹钟，等它响。来电响着时把滑块从下拨到中、再拨回下。最后在 Shell 的自测里跑这一项：`--only 声音开关`（它拨的是 Shell 里的位置，不动滑块；跑完放回滑块所在的那档）。看 `journalctl -u phone-display | grep -e "sound switch" -e "vibrate "`（chroot：Shell 的 `gui.log`）。
- 应该：`facts` 的 `== input` 有「Alert slider」，abs 位里有 `0x22`（`ABS_SND_PROFILE`），没有键；开机后日志第一行 `sound switch: vibrate`（开机时的位置，没有提示条），之后每拨一档一行、一个提示条（「静音」「振动」「响铃」），拨的方向和档对得上（上静音、中振动、下响铃，和手机侧面印的一样）；状态栏在网络旁边：振动是一部手机两边带抖动的线，静音是一个划掉的铃铛，响铃什么也没有；「设置 › 声音与振动」里是「声音模式」一行，写着当前的档，下面写「由手机侧面的声音开关设定」，没有开关可按，开着这一页拨滑块它跟着变；来电：响铃档响，振动档只振，来电界面写「静音模式 · 振动」，静音档不响不振，写「静音模式 · 不振动」（摸没摸到振动都看日志：振动档来电每 1.5 秒一行 `vibrate 800 ms`，静音档没有；马达见 §11）；闹钟在静音档照常响、照常振；响着的来电拨到中，铃声停、开始振，拨回下又响；拨得快（来回拨几次）最后停在哪一档就是哪一档。
- 记到：板子文件的 `unverified` 删掉 `input.sound_switch`（报告 008 已经够了，删不删是机主的事）；本节、[20](20-audio.md) §4.1、[24](24-sku-framework.md) §6.1 的「**未上真机**」。档和位置对反了：改 `sound_switch.rs` 之前先看内核报的值（`evtest` 或 `cat /dev/input/eventN | xxd`），设备树写的是上 `SND_PROFILE_SILENT`；没有这个设备：`dmesg | grep -i gpio-keys`；拨了不报：看 `/sys/kernel/debug/gpio` 里 126、52、24 三个脚的电平变不变。
- 不要：chroot 里 Nura 自己管滑块的服务还开着时测（分不清谁定的模式）；拿 Shell 自测的结果当滑块好用（自测不动硬件）。

### 14.19 睡眠和一夜的耗电（整机，报告 007 以后；**未上真机**，整项**未跑**）

用 2026-11-28 以后这棵树构建的整机镜像：有 Shell 的电量日志和读它的 `phone-powerlog`（[28](28-battery.md) §5.1），挂起失败不再关掉睡眠（[28](28-battery.md) §3 表后），推送连接不开 TCP keep-alive（[21](21-push.md) §4.3）；2026-11-26 起的也在里面（`phone-bringup-awake` 只在电脑配置着 USB 控制台时持锁，Shell 记 `sleep: awake (…)`，基带的通道能叫醒手机，§16.12）。手机插着 SIM 卡、连着 Wi-Fi，移动数据开着。下面「USB 控制台里」都是 `ssh root@172.16.42.1`；手机睡着时控制台不通，醒来以后约几秒回来。结果写进 `/var/lib/kario-test/`，取回时照 §14.1，序列号、IMEI、电话号码、地址（IP、MAC、Wi-Fi 的网络名）不要抄进报告；电量日志和它的表里没有这些。

**先跑第 2 项**（一夜的耗电，测试镜像；原定 2026-11-28 晚上，报告 008 照机主的意思跳过了，009、011 没跑）；第 1 项几分钟，拔线前顺手做；第 3–5 项另找时间。为什么先量、量出来怎么看，见 §16.16。

1. 插线和锁（先做，几分钟）：
   - 插着电脑：`/usr/libexec/phone-bringup/awake check` 打出 `held: a computer has configured kario-bringup on a600000.usb`；`cat /sys/power/wake_lock` 是 `phone-bringup`；`journalctl -b -u phone-bringup-awake` 有 `holding the wake lock phone-bringup`。
   - `$W facts`（§13.5）照样跑完，`== sleep` 一节有 `phone-bringup-awake: held: …`，`wakeup_count` 那一行是 `<no answer in 2 s>` 是正常的（锁持着）。
   - 拔掉线，等 10 秒，插回电脑：`journalctl -b -u phone-bringup-awake -o short-precise` 里拔线后 2 秒内一行 `not holding the wake lock phone-bringup, the phone may sleep: …`，插回以后一行 `holding …`（拔着线时若已经睡了，插回时手机未必醒：插线中断会叫醒它，也可能等下一次唤醒，记下哪一种）。
   - 插充电器（不是电脑）：亮屏、提示照 §14.10；30 秒以后它该睡：`awake check` 那时打的是 `not held: … is powered (no computer has configured it)`（换回电脑看日志）。
   - 记下：每一行对不对，拔线到放开、插上到持锁各几秒。
2. 一夜的耗电（**先跑这一项**；拔着线，7 小时以上）：
   - 镜像：测试镜像（带 USB 控制台，取结果方便）。先在 USB 控制台里 `ls -l /usr/bin/phone-powerlog`：没有就是 2026-11-28 以前的镜像，照本项的「旧镜像」做。日常镜像（`PHONE_BRINGUP = "0"`）另一夜做，见本项最后。
   - **镜像 018 起：一个命令**（报告 018 的一夜，待机报告 [28](28-battery.md) §5.2；**未上真机**）。下面 `$W push setup facts`、`power-start`、`power-stop` 那几步可以照做，不冲突；只做这几步也够：
     1. 拔线前，USB 控制台里：`phone-dev standby-report -hours 1`。应该打出 `Standby report: …` 开头的表，最后一行 `saved /var/lib/phone/dev/standby-<时刻>.zip (<字节数> bytes)`。拒绝（`developer mode is off on the phone`）或只打出 `usage: phone-dev …`：镜像不是 018，告诉我们 `head -1 /usr/share/phone/source.txt`，照下面原来的步骤做。看 `Since boot` 一节：`battery` 一行有 `charge_now`（6T 的 bq27411 有；没有就记下，夜里的 mA 只能用醒着时读的 `current_now`，偏高）；`SoC` 一行有 `aosd`、`cxsd`（没有：内核没有 `qcom_stats` 或 debugfs 没挂上，记下，照样做）；`suspend_stats` 一行的失败数记下。
     2. 手机照下一条（机主 008 那一夜的样子）设好；记下拔线的时刻和状态栏的电量；拔线，按电源键熄屏，屏幕朝下放一夜（7 小时以上），不碰它。
     3. 早上先按电源键，记下状态栏的电量和时刻，插回电脑，USB 控制台里：`phone-dev standby-report -hours N`，N 是拔线到现在的小时数往上取整再加 1（宁长勿短：插着电的那一段表里写 `external`，不算进电池的数；短了前面几个小时就不在表里）。屏幕上的整段文字发回（电脑上 `ssh root@172.16.42.1 phone-dev standby-report -hours N > standby.txt` 也行），压缩包取回：`scp 'root@172.16.42.1:/var/lib/phone/dev/standby-*.zip' .`，一起发回（里面没有短信、通讯录、照片、密钥、网络名和地址：只有计数、应用和硬件的名字）。
     4. 看、交给机主的几个数（每一节是什么见 [28](28-battery.md) §5.2）：`On battery` 的 `level` 一行（每小时百分之几、`a day at this rate` 一天百分之几：机主说的约 20 %）和 `charge` 一行的 mA，`by state` 一行挂起时的 mA（SoC 睡没睡到底不按 mA 猜，看 `SoC` 一行：017b 挂起时 33 mA，`aosd`、`cxsd` 却是 0，§16.16）；`Suspended` 一行占记下的时间的百分之几（九成以上才对）；`s2idle` 一行每个状态约 1.00（每次挂起每个 CPU 进一次；大于 1 是挂起中有 CPU 被叫醒过；2026-12-08 以前这里写的「占九成以上」读不出来：内核挂起到空闲时不计这段时间）、`SoC` 一行 `aosd`、`cxsd` 不是 0 %（0 % 是 SoC 没进最深的睡眠）；`Wakes:` 每小时几次、哪一类最多；每小时的两张表里哪几个小时 mA 高，那几个小时醒了几次、谁叫醒的、基带和 Wi-Fi 的中断多不多；`Kernel wake-up sources` 前几行；`Other wake-ups` 里推送心跳每小时几次（pushd 的心跳最长 28 分钟，一小时 2 次多；多得多是推送连接在断、在重连）和 Shell 熄屏时的定时器每小时几次；`Network wakes by app` 里有没有哪个应用每小时好几次。
     5. 不要：插着线量这一夜（bring-up 的唤醒锁持着，手机不睡）；手机睡着时跑它（控制台不通，醒来几秒后回来）。
     6. **熄屏的快照**（2026-12-08 加，为挂起时的底，§16.16「报告 017b 的一夜」；**未上真机**）：第 1 步之后、拔线之前，插着线（bring-up 的唤醒锁让手机醒着），按电源键熄屏，USB 控制台里 `sleep 60; phone-dev standby-report -hours 1`。这个压缩包的 `raw/` 是熄屏一分钟后的样子：`regulators.txt` 和 `regulator_summary`（每一路稳压器开没开、电压、谁要着；6T 没有电源轨的电流计，每路的电流读不到）、`interconnect_summary`（每条总线谁投了多少票）、`xo_clocks.txt`（晶振和它的缓冲 `bi_tcxo`、`ln_bb_clk2`、`rf_clk*` 有几个人要着）、`runtime_pm.txt`（每个设备的运行时状态，比如 SLIMbus 的 `171c0000.slim-ngd`）、`state_synced.txt`（哪些驱动的 `sync_state` 还没来，是 0 的）、`devices_deferred`、`asound.txt`（声卡有没有开着的流）、`remoteproc.txt`、`irq_wakeup.txt`、`cmd-db`（RPMh 每个资源的地址和名字）、`cmdline`，最后是 `clk_summary`（读它会把时钟控制器都唤醒一下，所以排在最后）。第 1 步亮屏的和这个熄屏的两个压缩包都发回。
     7. **这一夜插着 SIM 卡**（机主 2026-12-08：018 的测试的人有卡）：照下一条设好（SIM 卡插着、注册上、移动数据开着、Wi-Fi 照平时），第 2、3 步。早上除了第 4 步，再看（[28](28-battery.md) §5.2）：`SoC sleep (qcom_stats) at the first and the last line` 那张表里 `aosd`、`cxsd` 从几到几（017b 是 0 到 0），表下有没有 `The SoC reached neither …` 和 `Never asleep in these hours: …`（017b 是 `adsp`）；`modem` 一行睡着的百分比（017b 没卡是 98 %）和每小时基带叫醒几次；`At the last suspend` 里 `Crystal (XO) clocks held` 有没有不带 `_ao` 的 `ln_bb_clk2`（挂起时还有人要着晶振的缓冲）。这一夜 Shell 自己的日志压缩包里没有，另取几行：`journalctl -b -u phone-display -o short-precise --no-pager | grep -E 'sleep: |standby: |wifi: ' > /var/lib/kario-test/night-shell.txt`，一起发回。
     8. **ADSP 停一个小时**（另找时间，不在那一夜；停着时没有声音，电话没有声音，做完要重启）：USB 控制台里 `grep -H . /sys/class/remoteproc/remoteproc*/name` 找出名字是 `adsp` 的 `remoteprocN`；`grep -H . /sys/kernel/debug/qcom_stats/adsp /sys/kernel/debug/qcom_stats/aosd /sys/kernel/debug/qcom_stats/cxsd > /var/lib/kario-test/adsp-before.txt`；`echo stop > /sys/class/remoteproc/remoteprocN/state`；拔线、熄屏放一个小时；插回，`phone-dev standby-report -hours 2`，再 `grep -H … > /var/lib/kario-test/adsp-after.txt`，然后 `reboot`。看：`aosd`、`cxsd` 的 `Count` 动了没有、挂起时几 mA。动了：ADSP 醒着是一个原因，往下查声卡（第 6 步的 `asound.txt`、`runtime_pm.txt` 里 SLIMbus 和 `wcd934x`、`xo_clocks.txt` 的 `ln_bb_clk2`）；没动：先是 `ALC` 那一票（内核，§16.16）。
     9. **Wi-Fi 关一个小时**（另找时间）：设置里关掉 Wi-Fi，拔线、熄屏放一个小时，`phone-dev standby-report -hours 2`；和第 7 步比挂起时的 mA，差的是 WCN3990 连着、省电模式下的那份。
     10. （可选，内核有 tracefs 时）**睡眠组里有谁的票**：`ls /sys/kernel/tracing/events/rpmh`（没有就试 `/sys/kernel/debug/tracing/events/rpmh`）有 `rpmh_send_msg` 时：`echo > /sys/kernel/tracing/trace; echo 1 > /sys/kernel/tracing/events/rpmh/rpmh_send_msg/enable`，拔线让它挂起一次（熄屏等 2 分钟），插回，`cat /sys/kernel/tracing/trace > /var/lib/kario-test/rpmh-trace.txt; echo 0 > /sys/kernel/tracing/events/rpmh/rpmh_send_msg/enable`。进挂起前 apps RSC 写进睡眠组的那几十条（`addr`、`data`）就是 Linux 留在 AOSS 上的票，第 6 步的 `cmd-db` 对得出名字（`xo.lvl`、`cx.lvl`、`ldoa*`、各个 BCM）。没有这个目录就跳过，记下。
     11. **同样的一夜，`fastboot boot` 测试内核**（2026-12-11 加，`ALC` 那一票，§16.16「报告 017b 的一夜」；**未上真机**）：先做完第 7 步那一夜（刷进去的 018 内核，插着 SIM 卡）、报告发回，再另找一夜做这个，别的都和那一夜一样。测试启动镜像 `boot-oneplus-fajita-alctest.img` 和 018 的镜像一起发，旁边写着它的 sha256：内核就是 018 刷进去的那个，只多 Michael Auer 的 `ALC` 补丁（2026-11-20 的 v2，§16.16 上表那一行；kario-bsp 的 `linux-sdm845-alctest`），命令行多一个 `kario.alctest=1`，initramfs 一样。它只 `fastboot boot`，**不刷**：`boot_a`、`boot_b`、userdata 都不写，下一次重启手机起来的又是刷进去的 018。（构建的人：在 018 的构建目录里 `bitbake linux-sdm845-alctest`，产物在 `tmp/deploy/images/oneplus-fajita/`；别的构建目录做的不行：userdata 里的模块只认同一个构建目录的密钥，§6。）
         1. 电脑上 `sha256sum boot-oneplus-fajita-alctest.img`，和发来的一样才用。插着线，USB 控制台里 `systemctl reboot --reboot-argument=bootloader`（或关机后按住音量上 + 电源）进 fastboot；电脑上 `fastboot boot boot-oneplus-fajita-alctest.img`。不用 `fajita-flash.sh`：它的 `test`、`boot-with` 只起构建里的 `boot-oneplus-fajita.img`；dtbo 刷 018 时已经擦掉了。起不来、停在 fastboot 或 `Load Error`：长按电源键重启回 018，记下屏幕上的字，这一夜不做。
         2. Kario 起来以后，USB 控制台里：`cat /proc/cmdline` 里要有 `kario.alctest=1`（没有：起来的是刷进去的内核，回第 1 步）；`dmesg | grep -E 'ALC|bcm.voter|qcom.stats' > /var/lib/kario-test/alc-dmesg.txt`（补丁只在投票出错时写一行 `Error sending ALC … RPMH request`；有这一行就是那一票没投上，照样做完，记下）；`lsmod | grep qcom_stats`、`ls /sys/kernel/debug/qcom_stats` 和第 7 步那一夜一样（`qcom_stats` 是 userdata 里的模块，测试内核和它是同一个构建目录的密钥）；`grep -H . /sys/kernel/debug/qcom_stats/aosd /sys/kernel/debug/qcom_stats/cxsd > /var/lib/kario-test/alc-before.txt`。
         3. 第 1 步，第 6 步（熄屏一分钟的快照）也做一次，然后第 2、3 步，和第 7 步那一夜一样设好、一样放（7 小时以上，插着 SIM 卡，同一个 Wi-Fi）。夜里重启过就又回到了 018 的内核：早上 `cat /proc/cmdline` 没有 `kario.alctest=1`，或 `uptime` 比这一夜短；记下，这一夜的数不算。
         4. 早上插回电脑：先 `cat /proc/cmdline; uptime`，再 `grep -H . /sys/kernel/debug/qcom_stats/aosd /sys/kernel/debug/qcom_stats/cxsd > /var/lib/kario-test/alc-after.txt`，然后第 3 步的 `phone-dev standby-report -hours N`。发回：两夜的待机报告（屏幕上的文字和压缩包，第 7 步那一夜的和这一夜的）、`alc-before.txt`、`alc-after.txt`、`alc-dmesg.txt`。最后 `reboot`，手机回到 018。
         5. 看（[28](28-battery.md) §5.2），两夜并排：`SoC sleep (qcom_stats) at the first and the last line` 那张表里 `aosd`、`cxsd` 的 `Count` 从几到几（017b 是 0 到 0；动了，挡着的就是 `ALC` 那一票：Auer 的一加 6 一夜 139 次挂起进了 CX 塌缩），表下的 `The SoC reached neither …` 还在不在；`by state` 一行挂起时的 mA（017b 33.3 mA，一加 6 撤了以后约 27 mA）；`On battery` 的 `level` 一行一天掉百分之几；`Never asleep in these hours: …`（ADSP 一直醒着时 `cxsd` 也可能还是 0，第 8 步）。两夜只差内核里这一票。交给机主：两夜挂起时各几 mA，`aosd`、`cxsd` 动没动，一天各掉几 %。
   - 手机照机主 008 那一夜的样子：SIM 卡插着、注册上了（状态栏有信号）、移动数据开着、连着 Wi-Fi；电量 90 % 以上；没在通话、没在放音；不装自测的应用。记下：哪家运营商、Wi-Fi 是 2.4 还是 5 GHz（不写网络名）、蓝牙开没开、连没连设备。
   - 拔线前，电脑上（`W` 照 §13.5）：`$W push setup facts`。然后 USB 控制台里：

     ```
     T=/var/lib/kario-test
     { date; cat /sys/power/mem_sleep; ls /sys/kernel/debug/qcom_stats /sys/kernel/debug/pm_genpd; grep -H . /sys/class/power_supply/*/charge_now /sys/class/power_supply/*/current_now; cat /sys/bus/rpmsg/devices/*IPCRTR*/power/wakeup; systemctl show -p NRestarts ModemManager iwd; tail -n 1 /var/lib/phone/power.jsonl | cut -c 1-100; } > $T/night-check.txt 2>&1; cat $T/night-check.txt
     ```

     应该看到：`mem_sleep` 是 `[s2idle]`（sdm845 的主线内核只有它，§16.16）；`qcom_stats` 下有 `aosd`、`cxsd`、`ddr` 和 `adsp`、`cdsp`、`modem`、`slpi` 这些（没有这个目录：内核里没有 `qcom_stats`（`CONFIG_QCOM_STATS`，2026-11-28 才加）或 debugfs 没挂上；记下，照样做下去，表里只少 SoC 那一节）；电池的 `charge_now` 是个数（表里的 mA 由它前后的差算，6T 的电量计 bq27411 每次读都去芯片里读）；基带通道是 `enabled`；两个 `NRestarts=` 是 0（ModemManager 不是 0：它在崩溃重启，报告 009 §1 那样，记下数）；`power.jsonl` 最后一行的 `"t"` 在几分钟以内（插着线醒着，每 5 分钟一行）。
   - 电脑上 `$W power-start`；拔掉线；按电源键熄屏；屏幕朝下放一夜，不碰它。记下拔线的时刻和状态栏的电量。
   - 早上：先按电源键，记下状态栏的电量和时刻，再插回电脑：

     ```
     $W power-stop power-report collect
     ```

     `power-stop` 写 `power.txt`（前后的快照、`suspend_stats`、Shell 每次睡、醒的日志，最后是电量日志从 `power-start` 起的表），`power-report` 把同样的表写进 `power-report.txt`，并把日志本身（`power.jsonl`、有的话 `power.jsonl.1`）拷进结果目录，`collect` 都取回电脑（`build/phone/oneplus-fajita-t9/results/`）。再在 USB 控制台里只数数、不拷原文：`systemctl show -p NRestarts ModemManager iwd`，`journalctl -b -u ModemManager | grep -c core-dump`，`journalctl -b -u iwd | grep -c -i connected`，写进 `$T/night-check.txt` 后面。
   - 看 `power-report.txt`（每一节是什么，[28](28-battery.md) §5.1）：
     - `Time`：挂起占九成以上才对。`Suspends:` 7 小时至少 28 次（最迟 15 分钟一次例行唤醒）；`median … asleep` 只有几秒到几十秒，就是有东西一直在叫醒它（看 `What woke the phone`）。
     - `Battery` 的 `suspended` 一行的 mA：30 mA 以下是 SoC 睡到了底；40–60 mA 是 postmarketOS 在主线上量的水平，SoC 没进最深的睡眠（`SoC low-power modes` 一节 `aosd`、`cxsd` 是 0 %）；80 mA 以上是有东西没睡（`Regulators on at the last suspend` 里有没有 `cam_vaf`，`Devices runtime-active at the last suspend` 里有什么）。`awake, screen off` 一行的时间和 mA：醒着熄屏花了多少（§16.16 的估算就看它）。`8 hours …` 两行直接对得上机主的「一夜掉几 %」。
     - `What woke the phone` 和 `the modem's wakeups: N, Wi-Fi's: N`：每小时几次（N 除以挂起的小时数）。基带每小时几十次以上，就是 §16.16 说的 QMI 通告和移动数据的包。
     - `Network`：`wlan0` 一行的 `down over a suspend` 是「x of y」，x 和 y 差不多，就是 Wi-Fi 每次挂起都断开（§16.16）。
     - `Awake with the screen off, by what the Shell said kept it awake`：除了 `just woke` 以外的大头（`app … awake`、`suspend failed`、`sleep off`）。
     - `Services by CPU time`、`Apps …`：一夜里谁用了几分钟以上的 CPU（ModemManager、iwd、telephonyd……）。
     - `Time at each frequency while awake`（2026-11-30 以后的镜像）：照 §14.57 第 2 步看。
     - `Suspend failure:` 有的话，整行抄下（设备名、步骤、错误号）。
   - 旧镜像（没有 `phone-powerlog`）：`$W power-start`、`$W power-stop` 照样有前后的快照、`suspend_stats` 和 Shell 的 `sleep:` 日志，`power-report` 说 `this image has no phone-powerlog`，不用管；`power.txt` 里找 `sleep: …; sleep off`（旧的 Shell 一次挂起失败就不睡了，§16.16）。
   - 日常镜像（另一夜，`PHONE_BRINGUP = "0"`，没有 USB 控制台）：照用户那样设好（SIM、Wi-Fi、移动数据），设置里打开开发者模式（[27](27-usb-typec.md) §4），插上电脑、信任它，拔掉线、熄屏放一夜。早上先看电量，再插上电脑，`kario device bugreport`：压缩包里的 `power/report.txt` 是整份日志的表，`power/power.jsonl` 是日志。只要这一夜的表：电脑上在这棵树里 `go run ./cmd/kario-system phone-powerlog report -since 2026-11-29T23:30:00+08:00 power/power.jsonl.1 power/power.jsonl`（时刻换成拔线的时刻，带时区；没有 `.1` 就不写它）。
   - 记到：§16.16 末尾的表（实测的数，写「实测」和镜像）；交给机主：一夜几小时、掉了几 %、挂起时几 mA、醒着熄屏占多少时间和几 mA、基带每小时叫醒几次、Wi-Fi 是不是每次挂起都断。
3. 睡着时来电、短信、闹钟（拔着线，每项单独做）：
   - 先确认基带的通道能叫醒（USB 控制台里）：`cat /sys/bus/rpmsg/devices/4080000.remoteproc:glink-edge.IPCRTR.-1.-1/power/wakeup` 是 `enabled`（不是的话这一项一定不行，记下，先不做下面的）。
   - 熄屏，拔线，等 1 分钟以上（睡着了；30 秒息屏加上几秒）。
   - 来电：用第二部手机打过来。应该几秒内响铃、亮屏，接得起来。记下从对方拨出到响铃几秒。
   - 短信：再睡 1 分钟以上，让第二部手机发一条。应该几秒内亮屏、出通知。记下几秒。
   - 闹钟：设一个 3 分钟以后的闹钟，熄屏、拔线。应该准时响（差不到几秒）。
   - 每项之后插回电脑：`journalctl -b -u phone-display -o short-precise | grep -E 'sleep:|screen on|call|sms|alarm' | tail -20`：`sleep: woke after …s (irq N; wake-up sources …)`，来电、短信那次的唤醒源里应该有 `4080000.remoteproc:glink-edge.IPCRTR.-1.-1`（或同名的一项），闹钟那次有 `alarmtimer` 或 RTC；括号里只有 `irq N` 时 `grep -E "^ *N:" /proc/interrupts` 是哪个中断，记下来。
   - 不响、不亮：记下过了多久才响（15 分钟内响了，多半是等到了例行唤醒：基带没叫醒它）。
4. 电源键到亮屏（拔着线做）：
   - 先（USB 控制台里）：`echo 1 > /sys/power/pm_print_times`。
   - 拔线、熄屏、等它睡（1 分钟以上），用手机秒表或另一部手机录像，按一下电源键，记到屏幕亮（有画面）几秒。做 3 次。
   - 插回电脑：`dmesg | grep -E 'PM: suspend (entry|exit)|returned 0 after|flip_done|timed out' | tail -60 > /var/lib/kario-test/wake-times.txt`（`pm_print_times` 让每个设备的恢复写一行用了多少微秒，挑大的看），`journalctl -b -u phone-display -o short-precise | grep -E 'sleep: woke|power key: from the renderer|panel: |screen on' | tail -30 >> /var/lib/kario-test/wake-times.txt`。
   - 看：`PM: suspend exit` 到 `power key: from the renderer` 隔多久（内核恢复加渲染器读到键），到 `panel: on in N ms`（面板），再到亮屏；有没有 `flip_done timed out`（正好 10 秒的那种，显示链路的问题）；有 `turning it off and on again` 的话写下来（面板第一次没出画面，Shell 又开了一次，§16.12）。
   - 记下：按下到亮屏几秒（3 次），大头在哪一段。§16.9 的「约 10 秒」量的是 USB 和 SSH 回来，这一次量的是屏幕。
5. 霍尔传感器（有磁吸保护套或磁铁时）：盖上，手机照样会睡（不因为盖上就不睡，也不因为盖上就马上睡）；睡着以后打开保护套：屏幕亮不亮、几秒（gpio-keys 设备树里是唤醒源，打开保护套亮不亮屏看 Shell，**未核实**）。
6. 记到：[28](28-battery.md) §5 表「挂起」一行和 §1 表「来电、闹钟、插上电源」一行的状态；本文 §8 的「休眠」一行；§16.12 的唤醒源表（实测的写「实测」）；第 2 项的数记到 §16.16 末尾的表；一夜掉了几个百分点、几小时，交给机主。
- 不要：插着 USB 线量一夜的耗电（锁持着，手机不睡）；把 `<no answer in 2 s>` 当作坏了（第 1 项）；睡着时连按电源键（第 4 项一次按一下）。

### 14.20 接不了、打不出：q6voiced、服务的顺序和一通电话的日志（q6voiced 和第一通电话的改法报告 008、009 上了真机；下面另写着的**未上真机**）

007 镜像（main）上来电界面出来了，接不了，拨出也不通。日志里 q6voiced 开机时退出（`Connection error: Did not receive a reply`），systemd 重启五次以后放弃；没有它，DSP 里通话的声音通路（q6voice PCM）不开，基带接通了两边也听不见。原因（QEMU 上复现了，见下一段）：上游的 unit 是 `DynamicUser=yes`，只有 `Requires=dbus.service` 没有 `After=`。Kario 的系统总线是 dbus-daemon，systemd 启动它时给 `SYSTEMD_NSS_DYNAMIC_BYPASS=1`（免得总线和 nss-systemd 互相等），所以 dbus-daemon 查不到任何动态用户；认证时它要查连接者的组，查不到就拒绝、断开，libdbus 报 `Did not receive a reply`，总线起来以后的重启也一样。不是缺 nss-systemd：镜像的 `nsswitch.conf` 是 `passwd: compat systemd`，root 和 `messagebus` 都查得到动态用户，只有总线进程查不到。以前 postmarketOS 的镜像用 dbus-broker，它从套接字拿连接者的组、不查用户，q6voiced 在跑。现在：q6voiced 用自己的系统用户 `q6voiced`（`audio` 组）跑，排在总线和 ModemManager 后面，由 `q6voiced-wait` 等到 ModemManager 在总线上再启动（等的是什么写进日志，变了才写一行），失败后一直重启，越来越慢（2 秒到 60 秒），不放弃。ModemManager、rmtfs、tqftpserv、phone-telephonyd 也改成不放弃。接听、拨号失败不再没声音：telephonyd 的日志有 `phone-telephonyd: call cN failed: <原因>`，屏上是「通话失败：<原因>」（不在通话界面时 Shell 说），接了还没接通时电话应用写「正在接听…」。

QEMU 上（qemuarm64 的镜像加测试用的 unit，内核参数 `systemd.wants=` 开机启动）：`DynamicUser=yes` 的服务（加不加 `Group=audio` 都一样）连系统总线报 `Did not receive a reply`，静态用户 `messagebus` 连得上；dbus-daemon 的环境里有 `SYSTEMD_NSS_DYNAMIC_BYPASS=1`。换成 6T 镜像里的 q6voiced 程序（`-cpu max`）：上游的 unit 重启五次以后放弃，错误和 007 一样；加上 Kario 的 drop-in（`q6voiced` 用户）一直在跑，没有重启，等着 ModemManager。以后的镜像不会再带这种服务：构建时 `phone-svcusers.bbclass` 查开机会启动的每个服务（`.wants`、`.requires`、D-Bus 激活，套接字、定时器、路径单元带起来的），系统总线是 dbus-daemon 时用 `DynamicUser=` 的（有同名静态用户的除外，systemd 直接用那个用户），和 `User=`、`Group=` 不在镜像的 `/etc/passwd`、`/etc/group` 里的，都让 `do_image_qa` 失败（`service-users`；`files/phone-svcusers-check.py`，`yocto/svcusers-test.py` 测它，`make test`、CI）。修好以前的代码构建的三个 6T rootfs 上它只报 q6voiced，QEMU 和其他镜像的 rootfs 都通过。

008 镜像上 q6voiced 一直在跑，但开机后的第一通电话两边都听不见；以后的电话、重启过 q6voiced 以后都有声音（报告 008）。第一通的日志是 `Unable to set hw params for PLAYBACK: Invalid argument` 和 `Failed to open rx`。原因（读内核、UCM 配置和 q6voiced 的代码推出来的，**未在真机上核对**）：q6voiced 打开语音 PCM（`hw:0,6`）时，DSP 把声音送到听筒走的 SLIMbus 口，这个口用 codec 的哪条通道由 `SLIM RX0 MUX` 定；6T 的 UCM 配置里只有 `Voice Call` 把它设成 `AIF1_PB`，`HiFi` 不设，谁的关闭序列也不改回去。开机后声卡只进过 `HiFi`，通道是空的，DSP 拒绝，alsa-lib 报 `Invalid argument`。q6voiced 每次 ModemManager 说通话变成拨号中、对方振铃或接通时打开一次，失败了关掉，不再试（来电只有接通那一次）；它听 ModemManager，audiod 听 telephonyd（telephonyd 再听 ModemManager），所以 q6voiced 总比 audiod 换到 `Voice Call` 早一步。第一通里 audiod 换过 `Voice Call` 以后通道一直设着，所以以后的电话和重启了的 q6voiced 都打得开。现在：audiod 开机后第一次启动时经过 `Voice Call` 再设 `HiFi`（[20](20-audio.md) §10），第一通电话之前通道已经设好；单元测试 ✓（旧代码上会失败），报告 009 上开机后的第一通电话就有声音（听筒）。q6voiced 失败了不再试这一点没改（上游的程序，kario-bsp 里打包；给它加重试要在 kario-bsp 里打补丁）：以后别的原因让它打开失败，还是一通没声音，日志里还是那两行。

开机时谁等谁，对方晚了或不在会怎样：

| 服务 | 顺序 | 对方晚了、不在时 |
|---|---|---|
| rmtfs | 没有（`ConditionPathExists=/dev/qcom_rmtfs_mem1`） | 基带开机要读它给的文件系统；退出了每秒重启，现在不放弃，越来越慢（到 30 秒）。设备节点开机时还没有就不启动，基带起不来（007 上有） |
| tqftpserv | 没有 | 同 rmtfs；007 上一直在跑，找不到 `mcfg_hw`、`mcfg_sw` 的 `.dig` 文件是基带在问，不是错 |
| phone-qcom-uim | 在 rmtfs、tqftpserv 后，ModemManager 前 | 自己每 2 秒问一次基带，共 30 次；基带更晚、没有卡时失败退出，SIM 卡的会话没开（ModemManager 读不到卡）。以后由 phone-qcom-uim-watch 再开（§14.26；报告 011 的镜像里在跑，报告 009 的镜像里还没有它）；没有它的镜像这次开机不再试：`systemctl restart phone-qcom-uim ModemManager` |
| phone-qcom-uim-watch | 在 uim、pdc 后 | 一直跑：基带报卡槽变了时和每 60 秒看一次卡和会话，不对就开、挪、关；基带不答时下一次再看；退出了 5 秒后重启（§14.26） |
| phone-qcom-pdc | 要 uim，在它后，ModemManager 前 | uim 失败时不跑；基带不答归属网络（开机时还没注册）就没事做，原来问 10 次、ModemManager 晚 18 秒，kario-bsp 的补丁打进去以后只问一次（§16.13）。kario-bsp `f18bc8c`（2026-12-05 发布）起 kario 钉的提交里有这个补丁，017 及以前的镜像问 10 次（§14.70）；以后插的卡由 phone-qcom-uim-watch 跑 pdc-select（问 10 次） |
| ModemManager | 在 uim（和 pdc）后 | 基带在 QRTR 上出现以前 `mmcli -L` 是空的，它自己等；起来以后至少 4 秒才建基带（为 USB 基带一个个出来的口等的），补丁 0014 让 QRTR 加 IPA 网口的基带不等（§14.70）；原来只在崩溃时重启、五次放弃，现在失败就重启、不放弃（2 秒到 60 秒）。007 上开关飞行模式时、008 的试用镜像开机时（两次）它崩过（`SEGV`），重启后好了；原因和补丁见下面的「ModemManager 的崩溃」。插拔 SIM 卡时它删掉基带再建一个，两张卡时以前大约每 17 秒一次（§14.26） |
| phone-telephonyd | 在 ModemManager 后（`Wants=`） | 跟着 ModemManager 的总线名字：不在时日志 `ModemManager is not available …; waiting for it`，没有基带时 `ModemManager has no modem yet`，拨号回 `ModemManager is not running` 或 `ModemManager has no modem yet`（紧急号码不拒，等基带来了就拨，最多 30 秒，§14.26）；ModemManager 回来了自己接上；失败后重启不放弃。基带被删掉时状态留着等下一个，最多 30 秒（§14.26）。后两句 Shell 说成「没有电话服务」（§16.13） |
| q6voiced | 在总线、ModemManager 后 | `q6voiced-wait` 每 2 秒问一次总线 ModemManager 在不在；q6voiced 只听通话的信号，ModemManager 重启以后照样收得到；失败后重启不放弃。语音 PCM 在通话状态变了时打开一次，打不开不再试，所以声卡要在通话之前就能打开它（上一段） |
| 81voltd | 在 ModemManager、uim、pdc 后 | 失败 5 秒后重启（碰不到 10 秒五次的限制） |
| phone-smsd | 不等 telephonyd（2026-11-29 起，§16.13） | 会话是它自己的，开机就能读；每 0.5 秒连一次 telephonyd，没确认的短信 telephonyd 留着；失败 1 秒后重启，不放弃 |
| phone-display（Shell） | 在套接字、pushd、iwd、bluetooth 后；要 telephonyd、smsd（`Wants=`）但不等它们（2026-11-29 起，§16.13） | 状态栏「无服务」，每 0.5 秒连一次 telephonyd，连上了照常；紧急号码提示「没有电话服务」。渲染器退出时 Shell 再起它，起不来时 Shell 失败退出；Shell 失败了 1 秒后重启，一直失败时间隔到 5 秒，不放弃；它要的服务也不放弃 |
| phone-audiod 的通话路由 | 套接字激活（Shell 启动时第一次连它） | 开机后第一次启动经过 `Voice Call` 设 `HiFi`，设不了时写 `phone-audiod: call verb: …`；自己连 telephonyd，连不上每 0.5 秒再连；telephonyd 晚了只是晚切 UCM；切的错误写 `phone-audiod: call routing: …` |

phone-qcom-abslot、phone-qcom-btaddr 和基带无关。

在手机上（USB 控制台的 SSH，§7）：

1. 先记下时间：`date '+%F %T'`。
2. 打电话之前：
   - `systemctl status q6voiced ModemManager phone-telephonyd --no-pager`：三个都是 `active (running)`。新镜像里 q6voiced 下面是 `q6voiced-wait` 和它启动的 `/usr/bin/q6voiced hw:0,6`；日志里等过的话有 `q6voiced-wait: … waiting`，接着 `q6voiced-wait: ModemManager is up`。
   - `mmcli -m 0`：`state: registered`，`access tech` 是 `lte` 还是 `gsm`；3GPP 一段的 `ue mode of operation`：`csps-1`、`csps-2` 是联合附着，打电话时能回落到 2G（CSFB），`ps-1`、`ps-2` 只有数据，没有 IMS 时 LTE 上打不了电话。007 上中国移动的卡是 `csps-1`、LTE、本地网络。
   - `qmicli -d qrtr://0 --nas-get-serving-system`：`CS: 'attached'` 才能走 CS 语音（2G 或回落），`detached` 时打不了；`Radio interfaces` 是哪个制式。`qmicli -d qrtr://0 --nas-get-system-info`：LTE 那段的 `Domain` 是 `cs-ps`（CS 也注册了）还是只有 `ps`。只读，ModemManager 开着也可以跑。
   - 开机后第一通电话之前：`amixer -c0 cget name='SLIM RX0 MUX' | tail -1` 是 `: values=1`（`AIF1_PB`；上面几行列着各项：0 是 `ZERO`）。新镜像上应该是 1；是 0 时第一通会没声音，`journalctl -b -u phone-audiod --no-pager` 抄下来（有没有 `call verb` 的错）。
3. 打电话时另开一个 SSH：`journalctl -f -u ModemManager -u phone-telephonyd -u q6voiced -u phone-audiod`。
   - 拨第二部手机：telephonyd 的日志依次是 `call c1 out: dialing`、`alerting`、`active`；失败时是 `call c1 failed: …`，屏上「通话失败：…」，把这一行和同一秒 ModemManager 的几行抄下来。中国移动只有 LTE 时，接通前后 `mmcli -m 0` 的 `access tech` 应该变成 `gsm`、挂了以后回到 `lte`（回落）。
   - 第二部手机打过来、接听：`call cN in: incoming`、`call cN: answering`、`call cN in: active`；接不了时是 `call cN failed: answering failed: <ModemManager 的话>`。
   - 接通时：`mmcli -m 0 --voice-list-calls`，`mmcli -o <号>` 的 `state: active`；`cat /proc/asound/card0/pcm6p/sub0/status` 是 `state: RUNNING`（q6voiced 开着语音 PCM，没有它两边都听不见）；`cat /run/phone/audiod-ucm.json` 是 `Voice Call`。
   - 开机后的第一通也要听得见：q6voiced 的日志里没有 `Unable to set hw params` 和 `Failed to open rx`。有的话把这两行、同一秒 phone-audiod 的几行和第 2 步的 `SLIM RX0 MUX` 一起抄下来。
4. 之后：`journalctl -b -u ModemManager -u phone-telephonyd -u q6voiced -u phone-audiod --since "<第 1 步的时间>" --no-pager > /tmp/call.log`。telephonyd 的日志里没有号码；ModemManager 的可能有，发出来之前删掉号码、IMEI、IMSI。
5. 现在的 007 镜像上手工试 q6voiced（重启手机就没了）：
   - `systemctl reset-failed q6voiced; systemctl restart q6voiced; sleep 3; systemctl status q6voiced --no-pager`。还在跑：原因只是开机时排在总线前面；又是 `Did not receive a reply` 退出：是动态用户，接着做下面两步。
   - 证实：`systemd-run --pipe --wait -p DynamicUser=yes -p Group=audio busctl --system status | head -3` 报连接的错，`systemd-run --pipe --wait busctl --system status | head -3` 不报。
   - 不用动态用户跑一次：`mkdir -p /run/systemd/system/q6voiced.service.d && printf '[Service]\nDynamicUser=no\nUser=root\n' > /run/systemd/system/q6voiced.service.d/50-test.conf && systemctl daemon-reload && systemctl reset-failed q6voiced && systemctl restart q6voiced`，`systemctl status q6voiced` 是 `active (running)`，然后照第 3 步打一个电话，两边听不听得见。试完 `rm -r /run/systemd/system/q6voiced.service.d && systemctl daemon-reload`。
6. LTE 上没有 IMS（main 没有 81voltd；VoLTE 见 §14.21）时，只用 2G 试一次：`mmcli -m 0 --set-allowed-modes=2g`，等注册上再照第 3 步打；试完一定改回：`mmcli -m 0 --set-allowed-modes='2g|3g|4g' --set-preferred-mode=4g`。2G 通、4G 不通：回落没有发生，记下第 2 步的 `ue mode`、`CS` 和失败那一行。
7. 008 镜像上证实第一通没声音的原因（不用新镜像）：重启手机，打电话之前 `amixer -c0 cget name='SLIM RX0 MUX' | tail -1` 应该是 `: values=0`；然后 `alsaucm -c hw:0 set _verb "Voice Call" set _verb HiFi set _enadev Speaker`（新镜像的 audiod 开机时做的就是这个），再看一次是 `: values=1`；照第 3 步打第一通，两边听得见、q6voiced 的日志里没有那两行，原因就是这个。不做 alsaucm 那一步时第一通没声音，可以再重启一次对照。
- 应该：q6voiced 开机后一直在跑；拨出、接听都通，两边听得见，开机后的第一通也是；失败时屏上和日志里有原因，不会停在来电或「正在接听…」上；中国移动的卡只有 LTE 时打电话回落到 2G。
- 记到：本节的「未上真机」和上表；§8 的「通话」一行；§16 的实测记录（哪一步、原因那一行）；[04](04-ui-language-telephonyd.md) 「通话」一条。
- 不要：拨紧急号码；改了允许的制式不改回去；把 `/run` 下的试用设置当成修好了（新镜像里是 `q6voiced` 用户，不是 root）。

#### ModemManager 的崩溃（报告 007、008）

007 上开关飞行模式时，008 的试用镜像开机时（两次，相隔 21 秒），ModemManager 死于 `SEGV`（`code=dumped, status=11/SEGV`），systemd 重启它以后好了；它重启时 telephonyd 说 `modem … went away with ModemManager`，81voltd 跟着断言失败退出（008）。镜像里是 meta-oe 的 ModemManager 1.24.2（`mm-1-24` 分支）和 libqmi 1.38.0。交来的日志里没有 ModemManager 自己的话，也没有调用栈；三次都在承载连上、断开的时候：`rmnet_ipa0` 起来、`qmapmux0.N` 出现或消失的同一秒。上游 1.24.2 以后修了两处，都只在 main 分支上，没有进 1.24 的发布：

| 上游提交 | 问题 | 6T 上 |
|---|---|---|
| [9317cbc4](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/commit/9317cbc4702c7d6283e42a498cd9812e19eeccf3)（问题 [#1110](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/issues/1110)） | netlink 请求的回复回来时，`transaction_complete` 先把请求从表里删掉（释放了），再调它的回调：用了释放过的内存，那块内存被别人用过就是 `SEGV` | 每个承载连上时 ModemManager 经 netlink 把数据口（`rmnet_ipa0`）设成 up、设 MTU；开机时 IMS 和数据两个承载几乎同时连，请求叠在一起。和三次崩溃的时间对得上 |
| [0edcb916](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/commit/0edcb916ad2b7267caf73bbd9a31e46da0727a00) | 停下时清理承载，`mm_iface_modem_count_bearers` 数「活动的」承载只拿非复用承载的上限比，连着的复用承载一多就 `g_assert` 失败，`SIGABRT` | 6T 的 IPA 基带只有复用承载（非复用的上限是 0）：有承载连着时停 ModemManager（关机、`systemctl restart`）就会断言失败。日志里没见到（关机时的日志没留下），是读代码推的 |

现在：meta-phone 的 `modemmanager_1.24.%.bbappend` 打上这两个补丁（`Upstream-Status: Backport`）。在 1.24.2 的源码上打得上、没有偏差（`patch -F0`）；报告 009 的两个镜像（`400be56`）带着这两个，开机日志里 ModemManager 没有崩、没有重启（开关飞行模式没试）。OE 换到带这两处的 ModemManager 时，这个 append 跟着删掉（文件名只配 1.24）。

报告 009 §1（008 的试用镜像上，2026-11-28）：插上 SIM 卡以后它又崩了（重启 7 次），还是没有调用栈。插拔卡时 ModemManager 删掉基带对象再建一个（两张卡时一再重建，§14.26），上游 1.24.2 以后修了两处这时用了释放过的内存的，也打上了（0003、0004，`Upstream-Status: Backport`）：[2b1aaca4](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/commit/2b1aaca4a0f729f8a54f162ff9dc299c82162bed)（问题 [#1068](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/issues/1068)，基带拆掉以后各接口的信号处理函数还会跑）、[46a91399](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/commit/46a91399ca18e27b26e6ffc35f0b4bdf5cb14802)（问题 [#1071](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/issues/1071)，PDC 的 list-configs 指示重复来时）。Kario 自己的 0005（两张卡时第一个 active 的卡槽是基带的）、0006（QRTR 的口经节点重置）见 §14.26，`Upstream-Status: Pending`；0007–0009（熄屏时的 terse）见 §16.17，0010–0012、0019–0023（定位引擎的锁、基带要时间、NMEA 的种类、SUPL、0011 和 0012 出错时的崩溃）和 Kario 自己的 0024（0011 的解锁请求没有回复时的崩溃，`Upstream-Status: Pending`）见 §14.30；0013（经 IMS 来的短信的确认）见 §11.1，0014（QRTR 的基带马上探测）见 §14.70，0015、0016（拔卡）见 §14.26，0017、0018（紧急号码）见 [04](04-ui-language-telephonyd.md)。二十四个补丁按 `SRC_URI` 的顺序在 1.24.2 上一起打得上，编译通过（§14.30）；报告 011 的镜像（`bd0a31d`）带着前十二个，开机日志里 ModemManager 没有崩、没有重启，插拔卡、开关飞行模式时**未上真机**；崩溃是不是这几处，要调用栈才知道（下面第 3 步）。没拿的：MR !1504（双卡的卡槽，没合并，要 libqmi 的新接口），问题 #1128（LOC 指示的竞争让探测停 20 秒，没合并），225e66fe（systemd 的 `KillMode=mixed`，和崩溃无关）。main 上 1.24.2 以后还修了一处 polkit 在挂起以后的问题（f994d606），只在 ModemManager 自己处理 logind 的挂起时有关；Kario 挂起是直接写 `/sys/power/state`（`hal/pm`），没拿。

在手机上（崩溃的镜像和新镜像各做一次）：

1. `ModemManager --version`：`1.24.2`。
2. `journalctl -b -u ModemManager --no-pager | grep -E 'code=(dumped|killed)'`：新镜像开机、开关两次飞行模式以后应该没有；`systemctl show ModemManager -p NRestarts` 是 `NRestarts=0`。
3. 有崩溃时要调用栈：`coredumpctl list ModemManager`；列得出来就 `coredumpctl info ModemManager --no-pager > /tmp/mm-core.txt`，把 `Stack trace` 一段发过来（删掉号码、IMEI、IMSI 和地址）。`coredumpctl` 没有，或者 `No coredumps found`：`cat /proc/sys/kernel/core_pattern` 和 `systemctl show ModemManager -p LimitCORE` 抄下来。
4. 再崩一次时要它自己的日志：开机后 `mmcli -G DEBUG`（ModemManager 重启以后回到默认），开关飞行模式，`journalctl -b -u ModemManager --no-pager > /tmp/mm.log`，崩溃前 200 行发过来（同样删掉号码和标识）。
- 应该：新镜像上 ModemManager 不再崩，开机和开关飞行模式时 telephonyd 不说 `went away with ModemManager`。
- 记到：本节的「**未上真机**」；上表 ModemManager 一行；崩了的话调用栈交给机主，和上表两处对一对是哪一处。

### 14.21 只有 LTE 的中国移动：VoLTE 和「VoLTE 未注册」（IMS 注册报告 009、011 上了真机；通话走没走 VoLTE **未验证**）

只有 LTE 的网络上，电话要么走 VoLTE（IMS），要么回落到 2G、3G（CSFB）；没有 2G、3G 时只剩 VoLTE。镜像里有什么：

- 6T 的板子文件是 `ims = "81voltd"`（`sku/boards/oneplus-fajita.toml`），kario-bsp 的机器（`oneplus-fajita.conf`）的 `PHONE_IMS_PACKAGES` 因此装 81voltd 和 phone-qcom-pdc，两个都开机启动（报告 008、009、011 的镜像上 81voltd `active`，phone-qcom-pdc 跑一次退出）。pdc-select 按 `pdc-carriers` 的 `460 0,2,4,7,8,13 cmcc chinamobile` 认中国移动的卡，激活基带里描述带 `CMCC` 或 `ChinaMobile` 的配置，VoLTE 的优先（kario-bsp 的 `tests/pdc-select-test.py` 测过：MNC 0 的卡选 `Volte_OpenMkt-Commercial-CMCC` 的最新版本，不选实验室的）。
- 每个 6T 镜像（有没有 81voltd 都一样）装 phone-qcom-ims：`/usr/libexec/phone-telephonyd/ims-status` 用 `qmicli -d qrtr://0 --imsa-get-ims-registration-status` 问基带的 IMS 注册，只打一个词：`registered`、`registering`、`not-registered`、`limited-registered`；基带不答时退出 1，原因写在一行里（kario-bsp 的 `tests/ims-status-test.py`，模拟的 qmicli）。
- 008 上它每次都退出 1：`QMI protocol error (70): 'InvalidOperation'`。IMSA 只答绑定了订阅的客户端：先发 Bind（libqmi 1.36 起有，`qmicli --imsa-bind=<值>`；libqmi 加它的提交说，没绑定时 IMSA 的每个请求都回 InvalidOperation），上面那个脚本（008 的镜像里的）没绑定。qmicli 一次只发一种请求，QRTR 上的客户端跟着进程的套接字走，进程退出就没了，绑定也跟着没了；所以要两次 qmicli 都经 qmi-proxy（`-p`）：第一次 `--client-no-release-cid --imsa-bind=0` 绑定并留住客户端，第二次 `--client-cid=<它> --imsa-get-ims-registration-status` 问，退出时放掉它。ModemManager 也经 qmi-proxy 连基带（libqmi 1.38 的 QRTR 设备带 proxy 标志打开时走它），它开着时 proxy 里这个设备一直开着，两次之间留住的客户端和绑定都还在；ModemManager 不在时第二次照样是 InvalidOperation，telephonyd 过一会儿再问。这样改的 `ims-status` 和测试（模拟的 qmicli 像 6T 一样拒绝没绑定的请求，旧脚本上失败）在 kario 钉的 kario-bsp 里，报告 009 的镜像起就有：009、011 上 `ims-status` 打 `registered`、退出 0，telephonyd 记 `IMS (VoLTE) registration: registered`。值 0 当作第一张卡的订阅（libqmi 只说它是个 32 位的值），**未验证**。
- telephonyd 找到它就用（日志 `IMS registration from /usr/libexec/phone-telephonyd/ims-status`）：注册在 4G、5G 上时，注册、制式、IMS 承载变了问一次，每次在 4G、5G 上拨号问一次，`registering` 时 5 秒后再问，越来越慢，到 5 分钟为止；状态变了才写一行：`IMS (VoLTE) registration: <状态>`，问不到是 `IMS (VoLTE) registration unknown: <原因>`。
- 拨出的电话在 4G、5G 上没响铃就结束了（不是自己挂的、不是占线、不是紧急呼叫），而 IMS 没注册：这一路以 `failed` 结束，带 `ims`（注册状态）。屏上是「通话失败：VoLTE 未注册」（电话应用里，或者不在通话界面时 Shell 说），telephonyd 的日志是 `call cN failed on 4G with IMS (VoLTE) not-registered: <原因>`；拨号时已经知道没注册的，先写 `call cN out on 4G with IMS (VoLTE) not-registered: it goes through only if the modem falls back to 2G or 3G`。IMS 注册了、在 2G 或 3G 上（回落了）、对方响过铃的，结束原因照旧。模拟的 ModemManager 上 `mm_test.py` 的 `volte_not_registered` 测过；6T 的基带在 QRTR 上答 IMSA、81voltd 在中国移动上注册得上（报告 009、011），没注册时拨号的这一路**未上真机**。
- 状态栏和设置：`status` 的 `ims` 是最后问到的状态（没问到、不在 4G 或 5G 上注册时是 `unknown`）。在 4G、5G 上注册着、IMS 注册了时，状态栏在 4G（或 5G）左边写「VoLTE」，用常规字重，比 4G 细；12 键直板机的窄屏中间写着通话时放不下，不画。「设置 › 移动网络」最后一行「VoLTE」写着已注册、正在注册…、未注册、受限或未知。模拟的 ModemManager 上 `mm_test.py` 的 `volte_status` 测过 `ims` 的变化，画面在开发机上看过（phone-paint 的单元测试、自测脚本的「VoLTE 标志」用例），手机上的标志**未上真机**（报告里没有状态栏的照片）。

在手机上（USB 控制台的 SSH，§7；第 2 步的手工绑定只在 008 的镜像上要）：

1. `systemctl status phone-qcom-pdc 81voltd --no-pager`：pdc 跑完一次就退出（`inactive (dead)`，上次是 `status=0/SUCCESS`），81voltd 是 `active (running)`。`journalctl -u phone-qcom-pdc --no-pager`：中国移动的卡第一次开机有 `pdc-select: … is active`（或 `… is Active already`），是带 `CMCC` 的配置；以后的开机是 `… was dealt with at an earlier boot (…)`，括号里是当时激活的配置。`the modem holds …` 几行列着基带里有哪些配置。
2. `/usr/libexec/phone-telephonyd/ims-status; echo $?`：`registered` 和 `0`。008 镜像上是 `InvalidOperation` 和 `1`（没绑定，见上），手工绑定了问：`qmicli -p -d qrtr://0 --client-no-release-cid --imsa-bind=0` 应该说 `IMSA bind successful`，下面有 `CID: '<数>'`；接着 `qmicli -p -d qrtr://0 --client-cid=<那个数> --imsa-get-ims-registration-status`，`Status:` 一行就是注册状态（这一次退出时放掉客户端）。绑定被拒时先放掉：`qmicli -p -d qrtr://0 --client-cid=<那个数> --imsa-noop`，再用 `--imsa-bind=1` 试一次；两次的输出都原样抄下来，记下哪个值行。问不到注册时照 §14.6 第 4 步查 81voltd 的日志和它开的承载。
3. `journalctl -b -u phone-telephonyd --no-pager | grep -i ims`：有 `IMS registration from …` 和 `IMS (VoLTE) registration: registered`。
4. 拨第二部手机和 10086：IMS 注册了应该接通，`mmcli -m 0` 的 `access tech` 一直是 `lte`（走的 VoLTE，不是回落）；两边听得见（§14.20 第 3 步）。没注册时：屏上「通话失败：VoLTE 未注册」，日志里有上面那两行，把它们和 `ims-status` 的输出抄下来。
5. 状态栏和设置：第 2 步是 `registered` 时，状态栏 4G 左边有「VoLTE」，「设置 › 移动网络」最后一行「VoLTE」写「已注册」；不是时没有这个标志，那一行写着同一个状态（未注册、正在注册…、受限）。拍一张状态栏的照片。
- 应该：IMS 注册上；LTE 上打得通、接得了；注册不上时屏上说「VoLTE 未注册」，不是光说失败；状态栏的 VoLTE 标志和设置里的那一行跟 `ims-status` 说的一样。
- 记到：本节的「未上真机」；板子文件 `unverified` 里的 `ims`（注册上、打通了才拿掉：注册报告 009、011 上了，第 4 步的 `access tech` 没记过）；§8 的「通话」一行；[04](04-ui-language-telephonyd.md) 「通话」一条。
- 不要：拨紧急号码；手工换过配置以后把结果当作 pdc-select 选的（它对一张卡只处理一次，`/var/lib/phone-qcom` 里记着）。

### 14.22 和安卓按键机并排比（整机；**未上真机**）

这台 6T 跑 Kario，对面是一台现在卖的安卓按键机（多亲 J36）和第二台刷了 LineageOS 的 6T：同一个人做同样的七个任务，另一部手机以每秒 240 帧录下来；帧时间、启动、内存各用各的工具量；24 小时待机两台并排；数排进同一张表。要买的、公平的规则、每个数怎么取都在 [40](40-testing.md) §9。Kario 这一半是一条命令：`tools/android-compare/kario-half.sh --sku oneplus-fajita-t9 --whole`（经套件跑 `facts`、`--play tools/android-compare/tasks.play perf`、重启静置以后的 `mem`，再写表），人做的任务是 `… tasks mem-apps table`，待机是 `… standby-start`、`… standby-stop table`。

- 记到：`build/android-compare/` 整个目录（每一边一个子目录，`table.md` 是并排的表）交给机主；本节和 [40](40-testing.md) §9 的「**未上真机**」。
- 不要：在 chroot 里量待机（Nura 管电源）；插着 USB 线量待机；待机时让聊天示例连手机自己身上的模拟服务器（消息不走射频，[40](40-testing.md) §9.7）。

### 14.23 通话中挂断和触摸：「挂断」随时点得到，电源键结束通话（报告 008 §1.2、017 §9.1；报告 009 上了真机：那时默认开的电源键挂断、按住屏幕打开触摸 10 秒都对；点「挂断」挂断、ModemManager 经 QRTR 挂断**未上真机**）

报告 008：不接键盘的 6T 上通话中所有触摸都不算，只能等对方挂断。之后贴着耳朵（听筒出声）时触摸不算、按一下音量键或按住屏幕一秒才打开，电源键挂断默认开。报告 017 §9.1：机主接起的一通、拨出还在振铃的一通都挂不断，`phone-telephonyd` 里两通都是 `ended (remote)`，一次本机挂断也没有：点「挂断」也是被挡住的触摸，根本没到 telephonyd（那次的 shell.log 重启后没了，只剩滑动的几行）。现在（[19](19-core-apps.md) §5.6）：每台有触摸屏的手机上，拨号中、对方振铃、通话中、保持时，点通话界面的「挂断」按钮或软键栏中间的「挂断」都马上挂断，贴着耳朵也算（手指不动、四秒内松开）；别的触摸贴着耳朵时照旧不算；「按电源键挂断电话」和安卓一样默认关，要用在设置 › 辅助功能里打开。telephonyd 每次本机挂断都在日志里先写 `call cN: hanging up (<状态>)`。不改板子、机型和内核文件。

- 跑：用合并了这一项的镜像（018），不接蓝牙键盘，插着能打电话的卡，另有一部手机；USB 控制台的 SSH（§7）。开始前记下 `ssh root@172.16.42.1 date -u`。
  1. 接起的来电：另一部手机打来，点「接听」。通话界面「挂断」按钮下面写着「贴着耳朵时只有「挂断」能点：……」，没有「按电源键挂断」。通话 5 秒以上，点「挂断」。
  2. 拨出、对方还没响：在电话里拨另一部手机，界面是「正在呼叫 …」、另一部手机还没响时马上点「挂断」。
  3. 拨出、对方振铃：再拨，另一部手机响起来、界面是「对方振铃…」时点软键栏中间的「挂断」。
  4. 保持：再拨通，按一下音量键（提示「触摸已打开 10 秒」），点左软键「选项」›「保持」；界面是「已保持」以后等十几秒（触摸又关上），点「挂断」。
  5. 贴脸：再接通一通，手机贴到耳边说 30 秒话，脸颊碰着屏幕，再拿开，点「挂断」。
  6. 电源键：设置 › 辅助功能里打开「按电源键挂断电话」，再接通：界面多一行「按电源键挂断」；屏幕亮着时按一下电源键。再关掉这一项，再接通：按一下电源键，再按一下点亮，点「挂断」。最后让它关着（默认）。
  每一步后看：`ssh root@172.16.42.1 "journalctl -b -u phone-telephonyd --since '-5 min' --no-pager | grep -E 'call c|hanging up'"` 和 `ssh root@172.16.42.1 "grep -e 'touch:' -e 'power key' /run/phone/shell.log | tail -30"`。
- 应该：第 1–4 步每一通都马上结束，另一部手机也断了（第 2 步不响或只响一下，第 3 步停止振铃）；telephonyd 先有 `call cN: hanging up (active)`（第 2 步 `dialing`，第 3 步 `alerting`，第 4 步 `held`），再有 `call cN in|out: ended (hangup)`，不是 `ended (remote)`；shell.log 里贴着耳朵点的是 `touch: tap … : Hang up (at the ear the one touch that counts)`。第 5 步贴着脸时通话不断、不静音、不保持，那段 shell.log 里没有 `Hang up`。第 6 步打开时按电源键通话结束、屏幕还亮着（`power key: short press: the call hung up`），关着时电源键只关屏幕，通话还在。
- 改不改：有 `hanging up` 却没有 `ended (hangup)`、通话还在：交上 `journalctl -b -u ModemManager -u phone-telephonyd --since '-5 min'`（ModemManager 经 QRTR 的 `Hangup` 没挂掉；telephonyd 会接着 `DeleteCall`，看它说的错误）；没有 `hanging up`、shell.log 里点「挂断」是 `nothing (in a call touch is off at the ear)`：交上那几行和 `tail -20 /run/phone/gui.log`（点到的不是按钮）；第 5 步贴着脸挂断了（贴脸那段有 `Hang up`）：交上那段 shell.log，机主决定贴着耳朵时「挂断」要不要改成按住或滑动（`shell/calltouch.go` 的 `callHangupTap`）。
- 记到：本节、[19](19-core-apps.md) §5.6 的「**未上真机**」换成结果，中文和英文一起改；回复里每一步一行：日期、镜像、过不过、telephonyd 的那两行。
- 不要：在 chroot 里测（Nura 的电话栈不在 Kario 手里）；拨紧急号码；贴日志时带号码（换成 `<number>`）。
- 板子文件：6T 不用改。以后读得到距离传感器时（hexagonrpcd，§10），板子文件加一个种类为 `proximity` 的 `[[part]]`，再接上 Shell 的 `setProximity`（**未实现**）。

### 14.24 工厂模式和产线的硬件测试（**未上真机**）

产线给每台手机领设备证书之前跑的硬件测试，和只在没领证书时才有的工厂模式（[40](40-testing.md) §10，为什么安全见 [31](31-lock-and-biometrics.md) §13）。6T 的 SKU（`oneplus-fajita-t9`）：自带的键只有电源和音量（工厂画面上电源键打开、音量上通过、音量下不通过和移动），摄像头的检查是可选的（`camera.*`），存储要 100 GB 以上；有触摸屏、麦克风、振动马达、基带。QEMU 上跑过（[40](40-testing.md) §10.6），手机上一次也没跑过。

- 跑：用这棵树 2026-11-27 以后构建、刷好的整机镜像（§13.5），手机里插着 SIM 卡，连着 USB 控制台（§7）。
  1. 普通开机时先看钥匙库：`ssh root@172.16.42.1 'ls -l /var/lib/phone/factory/'`。有 `device.cert` 就是领过证书了，工厂模式进不去：记下来，跳到第 6 步。
  2. 普通开机时跑一遍自动检查（这一步不用工厂模式，只读硬件）：

     ```
     ssh root@172.16.42.1 'phone-factory-test --auto --out /tmp/factory-auto.json; echo exit=$?' > ~/fajita-factory-auto.txt 2>&1
     scp root@172.16.42.1:/tmp/factory-auto.json ~/fajita-factory-auto.json
     ```

  3. 进工厂模式：启动镜像的命令行加上 `kario.factory=1`，只用 `fastboot boot` 起这一次（不写手机，§5 的 `boot-with`；`~/kario-images` 是刷进手机的那次构建的镜像目录）：

     ```
     yocto/fajita-flash.sh -d ~/kario-images boot-with kario.factory=1
     ```

     屏幕上应该是「工厂测试」的主页，状态栏中间是「■ 工厂模式」，第一行是 `SKU oneplus-fajita-t9`（拍照）。不是的话取 `journalctl -b -u phone-factory-gate -u phone-factory -u phone-display`。
  4. 在工厂画面上逐项做（音量键移动、电源键打开，音量上通过、音量下不通过）：按键（电源、音量上、音量下各按一次）、屏幕（电源键开始，任意键看下一个，看有没有坏点）、触摸屏（摸遍每个方格）、扬声器、麦克风（电源键测量：先安静录 2 秒，再放着提示音录 2 秒）、振动、后置和前置摄像头（带 kario-bsp 相机部分的镜像，§14.35：各出一个预览，看得到画面就按音量上通过；没有它的镜像里 mediad 用 vivid，前置的跳过并写原因）。然后打开「自动检查」看结果。每一项拍照，特别是写着原因的。
  5. 从电脑经 USB 控制台跑完整的测试（工站拿到的就是这个，经测试程序的套接字），再用一个测试用的 CA 给它领证书：

     ```
     ssh root@172.16.42.1 'phone-factory-test --wait 1m --out /tmp/factory-full.json; echo exit=$?' > ~/fajita-factory-full.txt 2>&1
     scp root@172.16.42.1:/tmp/factory-full.json ~/fajita-factory-full.json
     ssh root@172.16.42.1 'phone-factory-test --unit unix:/run/phone/factory.sock --provision /tmp/test-ca; echo exit=$?'
     ```

     领到以后屏幕写着已拿到证书、10 秒后关机，手机关机。**领了证书这台手机就再也进不了工厂模式**（证书在 `/var/lib/phone/factory/`，恢复出厂设置也留着它）；在这台开发用的 6T 上要再试，只能经 USB 控制台把那个目录挪走（`mv /var/lib/phone/factory /var/lib/phone/factory.test-ca`），不要删。
  6. 再跑一次第 3 步的 `boot-with`：这次应该是普通开机（开机向导或待机画面，不是工厂画面），`journalctl -b -u phone-factory-gate` 写着 `normal boot: …`，`ssh root@172.16.42.1 'phone-factory-test --auto; echo exit=$?'` 是 `exit=3`。
  7. 取日志：`ssh root@172.16.42.1 'journalctl -b -1 --no-pager; grep -e "factory" /run/phone/shell.log' > ~/fajita-factory.log`（`-b -1` 是工厂模式那次开机）。
- 应该：第 2 步、第 5 步每项检查一行，没通过的都写着原因；第 3 步工厂画面一直在、状态栏一直写着工厂模式，没有应用起来；第 4 步电源键和音量键能走完每一项；第 5 步领证书后关机；第 6 步进不了工厂模式，退出码 3。
- 记到：本节和 [40](40-testing.md) §10 的「**未上真机**」；自动检查没通过的项（设备名、模式、电量这些值不对）：把 `~/fajita-factory-*.json` 和日志交给机主，多半要改 SKU 或板子文件（`sku/boards/oneplus-fajita.toml` 的 `[input]` 按钮名、`[audio]`）。
- 这台镜像带 USB 控制台（`PHONE_BRINGUP = "1"`），它占着 USB 控制器，Shell 不碰 USB（shell.log 里 `usb: … belongs to gadget …; left alone`）：工站那条不经信任的 USB 链路（`10.71.0.1:7171`，[27](27-usb-typec.md) §3.4）在这里起不来，上面都经 USB 控制台。要试那条链路得用 `PHONE_BRINGUP = "0"` 的镜像（§4）：工厂模式里插上电脑，屏幕不问信任这台电脑，主页多一行「USB：已连上工站」，电脑上 `curl http://10.71.0.1:7171/v1/unit` 回答这台的设备 ID，`build/usr/bin/phone-factory-test --unit 10.71.0.1:7171 --auto`（开发机 `make build` 以后）出报告；`curl http://10.71.0.1/` 连不上（只开了 7171 和 DHCP）。这一步可选，没有控制台，出了问题只看得到屏幕。
- 不要：在 chroot 里测（Nura 的服务不是 Kario 的，门问的钥匙库也不是这台的）；拿产品的 CA 领证书；删 `/var/lib/phone/factory/`。

### 14.25 Wi-Fi：5 GHz 上连上了却报「密码不对」（报告 009 §5.3；改法在报告 011 的镜像里，下面的步骤**未上真机**）

报告 009：AX6000 路由器的 5 GHz 网络，输对密码后 Shell 两次报「连接失败：密码不对」，systemd-networkd 和内核的日志却是连上了（关联上、有载波）；2.4 GHz 的网络没事。毛病在 Shell：iwd 的 `Network.Connect` 不管哪一步失败都回 `net.connman.iwd.Failed`（关联、认证被拒，四次握手失败，DHCP 拿不到地址都一样，回答以前它先换这个网络的下一个接入点再试），Shell 把每个 `Failed` 都当成密码不对，还删掉了刚存的密码。现在（`shell/radio_iwd.go`）：

- 按站点（`Station`）的状态判结果：`Connect` 回来时站点在这个网络上（`connected`、`roaming`）就是连上了，不管 iwd 回的是什么；还在 `connecting` 就等，从开始算最多 45 秒（iwd 等 DHCP 做完才回答）。
- 只在 iwd 自己认定时说「密码不对」：PSK 网络在四次握手里失败以后，iwd 下一次 `Connect` 要向密码代理要密码。Shell 注册了一个从不给密码的代理（`net.connman.iwd.Agent`，每次连接前注册一遍，iwd 重启过也就补上）：iwd 的每个请求它都回 `Canceled`，iwd 就回 `Aborted`，Shell 记得这次 `Connect` 里 iwd 问过代理（代理注册不上时 iwd 回 `NoAgent`，一样看待）。所以 PSK 网络回 `Failed` 以后 Shell 再连一次：iwd 问了代理就是密码不对（保存过的网络、这次没输密码时，设置打开输入密码的页面）；这次连上了就算连上；又是 `Failed` 就说「连接失败，请再试一次」。WPA3（SAE）的密码不对在 iwd 里是认证失败，iwd 不再要密码；2026-12-01 起 Shell 从内核记下的接入点拒绝 SAE 认证那一行认出来，也说「连接失败：密码不对」（本节最后「模拟射频上的密码和文件名」）。
- 代理是为了它的拒绝：iwd 把一个网络的设置从 `Connect` 读进来起记在内存里，到一次连接尝试结束、或者向代理要密码失败才丢掉，回 `NoAgent` 时留着（iwd 3.12 的 `network.c`）。没有代理时，输错以后 Shell 追问的那次 `Connect` 把错的密码又读进来记着，改对的密码写进文件后 iwd 还用记着的错密码，握手又失败，Shell 又说密码不对（模拟器上真的 iwd 3.12 这样失败过，正是报告 009 第 024 项「先错再对」的做法）。代理拒绝以后 iwd 丢掉记着的设置，下一次 `Connect` 读新的文件；保存过的网络改了密码、忘记后再输新密码也是这样。企业网络（802.1X）出错时 iwd 自己就丢掉记着的设置，没有这个问题，照旧；个人热点每次开都由 iwd 新读配置，也不受影响。
- iwd 的其他错误分开说：`Aborted`「连接被中断了」，`InProgress`「Wi-Fi 正忙着另一个连接，请稍后再试」，`NotSupported`、`NotAvailable`「这台手机连不了这个网络：不支持它的安全类型」，45 秒还没回答是「连接失败：网络没有及时回应」；密码不是 8 到 63 个可打印的 ASCII 字符的，Shell 不交给 iwd，直接说（iwd 的 `InvalidFormat` 也是这句）。隐藏网络（`ConnectHiddenNetwork`）的错误也备好了说法，可 Shell 还不会连隐藏网络（**未实现**）。
- 新输入的密码只在被拒、或者连接失败而站点也不在连的时候删掉；站点还在连（DHCP 慢）时留着，删了 iwd 会断开它。

报告 011（带这些改法的 `bd0a31d`）：5 GHz 的网络连了四次，每次内核都是 `send auth … (try 3/3)`、`authentication with … timed out`（接入点没回认证帧），iwd 记 `connect-timeout`、回 `Failed`，Shell 说「连接失败，请再试一次」，没说密码不对；随后同一台路由器不是 5 GHz 的那个网络连上了。不是密码的事；为什么 5 GHz 认证超时见本节最后「5 GHz 认证超时」。

单元测试用照 iwd 3.12 源码写的假 iwd（`shell/radio_iwd_test.go`，报告里的情形是 `Failed, the station getting there anyway`；假 iwd 也像 iwd 那样记着网络的设置，先错再对的几种情形在 `TestIwdConnectAgain`）；自测「Wi-Fi 密码输错再输对」开发机上过了（模拟的 Wi-Fi，不经 iwd），模拟器上走真的 iwd 3.12 也过了（2026-11-28）。

Wi-Fi 的国家（2026-11-30，`shell/wifireg.go`，**未上真机**）：Shell 像安卓那样把手机所在的国家告诉 cfg80211（nl80211 的 `REQ_SET_REG`，同 `iw reg set`）：先看网络的 MCC，再看 SIM 的（没插卡时上一张卡的），再看 SKU 的地区；都没有就不设，交给驱动和内核（猜错会关掉所在国家允许的信道）。设置 › 地区不用：它是语言和格式的，不说手机在哪儿；安卓也是这样，Wi-Fi 的国家看电话网络的 MCC，没有时用出厂（SKU）给的，用户设不了。开机时和网络、SIM 变了时（`applyLocale`）设，国家没变不再设，设不上的下次变了再设；开机时等 Shell 看完开机的这一次 Wi-Fi 连接再设（2026-12-01，本节最后「重启以后自己连回」）。只给 iwd 的电台设，模拟的电台不设（不碰跑测试那台机器的内核）。设了 shell.log 里有一行 `wifi: country CN (network)`（括号里是 `network`、`sim` 或 `sku`），设不上是 `wifi: country CN (network): <错误>`。它是不是 5 GHz 认证超时的原因、板级数据和要取的命令见本节最后「5 GHz 认证超时」。

- 跑：用这棵树 2026-11-28 以后构建的整机镜像（§13.5），蓝牙键盘或触摸屏（§14.17）。要一台同时发 2.4 GHz 和 5 GHz 的路由器（报告里是 AX6000）。先在路由器的管理页记下两个频段各自的频道、频宽和安全类型（WPA2-PSK、WPA2/WPA3 混合、只有 WPA3），两个频段是不是同一个名称；同名时在路由器上暂时把两个频段分开命名（或者先关掉一个频段）再做，做完改回来。每一步开始前在 SSH 里 `date` 记下时间。
  1. 2.4 GHz，密码对：设置 › Wi-Fi，选 2.4 GHz 的网络（保存过的先在它上面「忘记」），输对的密码，OK。
  2. 2.4 GHz，先错再对：忘记这个网络，再选它，输一个错的密码（对的密码后面多打一个字），OK；提示以后在同一页改成对的，OK。
  3. 5 GHz，密码对（报告 009 的情形）：照第 1 步连 5 GHz 的网络；连上以后 `journalctl -b -k | grep -c 'wlan0: associated'` 记下关联了几次。
  4. 5 GHz，先错再对：照第 2 步。
  5. 路由器是 WPA2/WPA3 混合或只有 WPA3 时，第 3、4 步各再做一遍，写明安全类型。

  每一步做完取下面两段（`wifi:` 一行是 iwd 每次回答的错误和那时站点的状态，`joined …, though iwd answered …` 是 iwd 回了错误、站点却连上了，就是报告里的情形，现在算连上；`wifi: no agent with iwd:` 是 Shell 的代理没注册上；`radios: wifi.connect:` 是屏幕上提示的那句；iwd 的 `event: connect-failed` 带着 802.11 的状态码或原因码，`event: state` 是站点状态的变化）：

  ```
  grep -e 'wifi:' -e 'radios: wifi.connect' /run/phone/shell.log
  journalctl -b -u iwd -o short-precise --no-pager | grep -e 'event:' -e '4-Way' | grep -v -e connect-info -e roam-info
  ```

- 应该：第 1、3 步屏幕上是「已连接」，没有「密码不对」，也没有别的连接失败的提示。第 2、4 步错的密码 15 秒左右以内提示「连接失败：密码不对」，还停在输入密码的页面，shell.log 里先是 `iwd answered Failed`、再是 `iwd answered Aborted (it asked the agent for a secret)`，iwd 的日志里一般有 `4-Way handshake failed`（或者 `connect-failed` 带原因码 15）；改成对的以后连上，iwd 的日志里只有错的那次握手失败，没有「No Agent registered」，shell.log 里没有 `wifi: no agent with iwd`（有的话改对的密码可能连不上，把这几行交给机主）。WPA3 下错的密码用 2026-12-01 以后构建的镜像也是「连接失败：密码不对」，shell.log 里两次都是 `iwd answered Failed`（没有 `Aborted`），`iwd's and the kernel's lines of the attempt` 下面有 `denied authentication (status 15)` 或 `(status 1)`；以前的镜像是「连接失败，请再试一次」或「连接失败：路由器拒绝了手机（802.11 状态码 1）」。
- 记到：本节、[11](11-platform-architecture.md) §16 表 Wi-Fi 一行和 [13](13-prototype.md) §5「Wi-Fi 密码输错再输对」的「**未上真机**」；路由器的频段、频道、安全类型和每步的结果（提示的那句、`wifi:` 几行、iwd 的 `event:` 几行，网络名称换成 `<网络>`）写进 §16 新的一节。第 1、3 步还是报错的：把那几行和当时的 `journalctl -b -u iwd -u systemd-networkd -k --since '<时间>'` 交给机主。
- 不要：把网络名称、路由器和手机的 MAC 地址写进文档或交上来的摘要（`journalctl` 的原始日志里都有，只交给机主）；在 chroot 里测（这一节只在整机上做，同 §14.7）。

**5 GHz 认证超时**（报告 011；2026-11-30 起 Shell 说出是哪一步、facts 多了 `== wifi`，频宽的内核补丁 2026-11-30 起在 kario 钉的 kario-bsp 里，都**未上真机**）：

手机上没有新的日志，下面是按报告 008–011 的日志、代码和上游查的：

- 日志：011 上 5 GHz 网络的两个接入点（-34 dBm、-71 dBm）每次都在一秒之内从 `send auth … (try 1/3)` 到 `(try 3/3)`、`authentication with … timed out`：认证帧没有得到接入点的确认（没确认 mac80211 就马上重发），不是信号弱，也不是密码（认证在四次握手之前）。8 秒以后同一台路由器的 2.4 GHz 网络一次认证就过。报告 009 里「连上了」的 `Connected WiFi access point: AX6000` 是 011 里 2.4 GHz 的那个网络（5 GHz 的叫 `AX6000_5G`），所以 5 GHz 大概从来没连上过；`failed to install key … -110` 也是那个 2.4 GHz 接入点、在挂起时（§16 第 5 条），和 5 GHz 无关。
- 管制域：WCN3990 的 EEPROM 管制域是 0，ath 驱动用默认的 `US` 提示 cfg80211（每次开机 `ath: Country alpha2 being used: US`）；`regulatory.db` 在 initramfs 里，011 没有 `failed to load regulatory.db`。US 允许中国的 5 GHz 信道：36–48、149–165 能主动发，52–64 是 DFS（雷达检测）。ath10k 把不能主动发（no IR）的信道和雷达信道都作为被动信道交给固件，固件在被动信道上不发帧：世界管制域（`00`，5 GHz 全是 no IR）或者路由器在 52–64 上，都会是这个样子。报告 011 的镜像没有设国家，现在 Shell 设（上面「Wi-Fi 的国家」）；照 ath 驱动的源码（`STRICT_REG`），设的国家只在驱动的 `US` 上再收紧，中国的 36–48、52–64、149–165 两边都允许，不会少信道（读源码推断，**未验证**）。国家是不是原因**未验证**；手机上实际的管制域没有日志，要下面的 `iw reg get`（`phy#0` 那段是 WCN3990 实际用的）。
- 板级数据（`board-2.bin`）：查过，不用改。sdm845-mainline `sdm845-7.1-rc1-r0` 的设备树给 WCN3990 的是 `qcom,calibration-variant = "oneplus_sdm845"`，镜像用的 linux-firmware 20261019 的 `ath10k/WCN3990/hw1.0/board-2.bin` 里有 `bus=snoc,qmi-board-id=ff,qmi-chip-id=30214,variant=oneplus_sdm845`（linux-firmware 2023-12 起就有，和 sdm845-mainline 给 OnePlus 的 `board-2.bin` 里那份一个字节不差；pmaports 的 firmware-oneplus-sdm845 也不装自己的 board-2.bin，用 linux-firmware 的）。
- 频宽（最可能的原因）：WCN3990 的固件报给驱动的 VHT 能力说支持 160 和 80+80 MHz（`Supported Channel Width Set` 2），还带着 `Extended NSS BW Support` 1，这一对是 802.11 保留的值；芯片只做 20/40/80 MHz（ath10k 给 WCN3990 的 `hw_params` 没有 160 MHz 的速率，高通的 qcacld-3.0 在同一颗芯片上报的是不支持 160）。ath10k 原样交给 mac80211（iwd 开机的日志里 `VHT Capabilities: 160 Mhz, 80+80 Mhz operation`）。AX6000 的 5 GHz 要 160 MHz 才到它标的速率，路由器一般开着 160 MHz；7.x 的 mac80211 在认证以前就按 160 MHz 把信道起起来。上游 2026 年在同一颗芯片上查到，清掉这两个字段以后，以前拒绝它的接入点次次接受。
- 上游 2026-10 还有一组 WCN3990 的补丁（"wifi: ath10k: WCN3990 station fixes for PMF and failed connections"）：一次连接失败以后，固件约 20 秒内把下一次的认证帧丢掉，日志也是 `send auth … (try 3/3)`、`timed out`。011 的第一次就失败了，之后 2.4 GHz 却一次就过，所以它不是第一原因，只能解释后面接连的失败；没有带进来（**未做**，要的话在 kario-bsp）。

改了：

- Shell（`shell/radio_iwd.go`）：连接失败、又不是密码不对时（iwd 回了 `Failed`，或者 `Connect` 回来了站点却没连上），读这次连接（从开始前一秒起）iwd 和内核的日志（`journalctl _SYSTEMD_UNIT=iwd.service + _TRANSPORT=kernel`），照 mac80211 的那几行说是哪一步：「连接失败：路由器没有回应手机（802.11 认证超时）」「连接失败：路由器没有回应手机（802.11 关联超时）」「连接失败：路由器拒绝了手机（802.11 状态码 N）」；iwd 试了几个接入点、有几行的，说最后一行的；都没有时照旧（「连接失败，请再试一次」或者 iwd 别的错误的那句）。这次连接的行（`wlan0:`、ath10k、iwd 的 `event: connect-…` 和 `event: state`，最多 24 行，MAC 换成 `<mac>`）写进 shell.log 的 `wifi: joining "<网络>": iwd's and the kernel's lines of the attempt:` 下面。WPA3（SAE）的密码不对见本节最后「模拟射频上的密码和文件名」。单元测试 `TestIwdJoinCause`（用报告 011 的原行；旧代码上是「连接失败，请再试一次」，失败）。
- facts 多一节 `== wifi`（`tools/phone-chroot/on-phone.sh`）：`iw reg get`、每个信道的 no IR/雷达、每块网卡的 `iw dev … link`（没有 `iw` 时是一行 `no iw`）、这次开机 iwd 的 `event:` 行、ath10k/cfg80211/wlan 的内核行；`tools/phone_chroot_test.py` 查这一节在。
- 国家：只有上面「Wi-Fi 的国家」（`shell/wifireg.go`）那一处设。
- `iw`：跟着 kario-bsp 的改动（机型配置 `oneplus-fajita.conf`）进带调试工具（`PHONE_BRINGUP`，默认开）的镜像，kario 的 `yocto/kas/phone-fajita.yml` 不另加。那次改动发布、`phone-fajita.yml` 里 kario-bsp 的 commit 改过以前，镜像里没有 `iw`。
- 频宽（kario-bsp 的内核补丁 `0002-wifi-ath10k-Advertise-no-160-MHz-without-160-MHz-rates.patch`，2026-11-30 发布）：硬件没有 160 MHz 速率时清掉 VHT 能力的频宽和 Extended NSS BW 两个字段，mac80211 最多用 80 MHz，关联请求里也没有保留值了。kario-bsp 的测试 `tests/ath10k-vht-test.py` 照 tag 的 `mac.c` 那一段编译，喂 WCN3990 的能力字：打了补丁是 `0x338139f2`（不支持 160），没打是 `0x738139fa`；有 160 MHz 速率的芯片不变。它和 `iw` 那次改动一起发布（kario-bsp `345f5a0`），`phone-fajita.yml` 里 kario-bsp 的 commit 跟着改了。**未上真机**。

- 跑：A–D 用报告 011 的镜像或者以后的都能做（新的三句提示、`wifi: country` 一行要这棵树 2026-11-30 以后构建的镜像；没有 `iw` 的镜像只取下面第一段的最后两条命令）。SSH 上手机，每步前 `date`；先在路由器的管理页上记下 5 GHz 原来的信道、频宽和安全类型（WPA2、WPA2/WPA3、WPA3）。
  1. A，路由器上把 5 GHz 的频宽改成 80 MHz（信道不变）：设置 › Wi-Fi 连 5 GHz 的网络一次，等提示出来，取下面第一段。
  2. B，A 连不上时：信道改成 36 或 149（不是 52–64、100–140 这些 DFS 信道），还是 80 MHz，再连，再取。
  3. C，路由器改回原来的频宽和信道（报告 011 的情形），再连，再取，和 A、B 对比。
  4. D，iwd 一次连接的调试日志（连不上的那一步再做一遍）：照下面第二段。
  5. E，带 kario-bsp 补丁的镜像，路由器还是原来的频宽和信道：连 5 GHz，取第一段。

  ```
  iw reg get
  iw dev wlan0 scan dump | grep -E '^BSS|SSID:|freq:|primary channel|channel width|center freq segment|Authentication suites|Capabilities:.*MFP'
  iw phy phy0 channels | grep -E '\* [0-9.]+ MHz|No IR|Radar|Disabled'
  iw dev wlan0 link
  dmesg | grep -E 'ath10k|ath: |cfg80211|regulatory|wlan0' | tail -n 60
  grep -A26 -e 'wifi: joining' -e 'wifi: country' -e 'radios: wifi.connect' /run/phone/shell.log | tail -n 80
  ```

  ```
  systemctl stop iwd
  /usr/libexec/iwd -d > /tmp/iwd-debug.log 2>&1 &
  # 设置 › Wi-Fi 连 5 GHz 一次，等提示出来
  kill %1; systemctl start iwd
  tail -n 400 /tmp/iwd-debug.log
  ```

- 应该：A 连上、C 连不上，就是频宽，补丁对（E 连上、`iw dev wlan0 link` 的 `tx bitrate` 是 `80MHz`）。A 不行、B 连上，是 DFS（被动信道）；这时 `iw reg get` 是 `country 00`、或者 5 GHz 的信道都是 `No IR`，就是管制域没设上（看 shell.log 的 `wifi: country` 那行）。都连不上：把 D 的日志交回来。提示是新的那三句之一，说明 Shell 读到了内核的那一行；还是「连接失败，请再试一次」时，shell.log 里 `iwd's and the kernel's lines` 下面那几行就是它读到的。5 GHz 接入点的 `freq` 在 5260–5320 或 5500–5720（雷达信道），或者 `channel width` 是 160 MHz，都写下来。
- 记到：本节；路由器的信道、频宽、安全类型和每步的结果（提示的那句、上面几条的输出，去掉 MAC 和网络名称）写进 §16 新的一节；原始日志只交给机主。

**模拟射频上的密码和文件名**（报告 011 和 wt-wifi5g3 的后续，2026-12-01，`shell/radio_iwd.go`、`shell/radio_hostapd.go`、`shell/nl80211.go`；单元测试 ✓，新的三个自测用例开发机上 ✓，模拟器上**未验证**（还没在模拟器上跑），**未上真机**）：

- 报告 011 的 `Error loading /var/lib/iwd//AX6000_5G.psk` 不是文件名的毛病。iwd 3.12 给网络起文件名的规则（`storage.c` 的 `storage_get_network_file_path`）：SSID 每个字节都是字母、数字（C 区域的 `isalnum`，只有 ASCII）、`-`、`_` 或空格时就用 SSID，不然是 `=` 加 SSID 字节的小写十六进制；Shell 写文件用的是同一条规则（`AX6000_5G` → `AX6000_5G.psk`，`Kario Test_2G` → `Kario Test_2G.psk`，带中文或 `.`、`/` 的是 `=…` 十六进制）。双斜杠是 iwd 自己拼的（`storage_get_path` 用 `"%s/%s"` 接上 `"/%s.%s"`），哪台 iwd 都这样，指的是同一个文件。这一行是 iwd 盯着目录（inotify）看到文件被删了、去读它读不到时记的（`known_networks_watch_cb`，文件建、改、删都去读一遍）：5 GHz 的那次连接失败了，Shell 照它的做法（没连上的新网络不留密码）删了自己刚写的文件。所以 `/var/lib/iwd/` 里没有 `AX6000_5G.psk` 是对的。单元测试 `TestIwdFile` 照 iwd 的这两个函数（起名、从文件名读回 SSID）核对：表里的名字和 `Kario` 加任意一个字节（1–255），iwd 都读回原来的 SSID。
- WPA3（SAE）的密码不对：SAE 是 802.11 认证的一种，在四次握手以前。hostapd 核对手机的 Confirm 不对时回认证帧拒绝：2.11 起状态码 15（`CHALLENGE_FAIL`），2.10 及以前是 1（不明原因），帧里没有内容（`ieee802_11.c` 的 `handle_auth_sae`；iwd 的 `sae.c` 对后一种的注释是「多半是密码不对」）。mac80211 记一行 `wlan0: <接入点> denied authentication (status N)`；iwd 把它当认证失败（`NETDEV_RESULT_AUTHENTICATION_FAILED`），换下一个接入点，回 `Failed`，**不**像四次握手失败那样下次向代理要密码（`station.c` 的 `station_connect_cb` 只在握手失败或原因码 15 时调 `network_connect_failed(…, true)`）。所以以前的 Shell 说「连接失败：路由器拒绝了手机（802.11 状态码 15）」（模拟器的 hostapd 2.11）或者「…状态码 1」（大多数路由器的 hostapd 2.10 及以前）。现在：这次连接里最后失败的一步是认证被拒、状态码 15 时就是密码不对（iwd 只用 SAE 和开放系统两种认证，15 只有 SAE 的 Confirm 会得到）；状态码 1 时，内核扫描结果（nl80211 的 `GET_SCAN`）里这个接入点的 RSN 元素有 SAE 的 AKM（00-0F-AC 的 8、9、24、25）才算密码不对，否则照旧说路由器拒绝了手机（开放系统认证得到 1 还有别的原因，比如 hostapd 的 MAC 名单）。网络是新的、Shell 刚写了密码时把文件删掉（和 WPA2 输错一样）；保存过的网络、这次没输密码时，设置打开输入密码的页面。单元测试：`TestIwdConnect`、`TestIwdConnectAgain` 的 `WPA3` 几种（假 iwd 照上面的 iwd 和内核的行为：密码错了回 `Failed`、不要密码、内核记一行），`TestIwdJoinCause` 的 WPA3 几种，`TestRSNSAE`；旧代码上这 9 种失败。
- 分不出、照旧的（**未验证**）：照 802.11 的状态机，Confirm 核对不对时接入点也可以不回、直接丢掉，手机重发几次后是「…802.11 认证超时」那句；hostapd 不这样，别家的实现（博通等）回什么没查。SAE 接入点在 Commit 一步就用状态码 1 拒绝（比如 MAC 名单）会被当成密码不对；WPA2/WPA3 混合的接入点手机走了 WPA2、开放系统认证被状态码 1 拒绝也一样。安卓也是这样判：SAE 网络被拒、状态码 1 或 15 就是密码不对（`SupplicantStaIfaceCallbackAidlImpl.java`）。
- 模拟器上的三个新用例（`shell/selftest.script` 的 net 部分，排在企业 Wi-Fi 后面；接入点是第三个模拟射频上的 hostapd，新的 `wifi-psk-ap`、`wifi-ap-off` 两步；它不发地址，测试网络像企业 Wi-Fi 那样用静态 IPv4）：2.4 GHz WPA2 的「Kario Test_2G」（空格和下划线）、5 GHz WPA2 的「Kario_5G」（像 `AX6000_5G`，36 信道，hostapd 的 `country_code` 是 Shell 设的 Wi-Fi 国家，没设时 US，用完把世界管制域设回去）、2.4 GHz 只有 SAE 的「Kario 咖啡」（中文，文件名是十六进制）：都是先输错，要看到「密码不对」、还在密码页，再改对，要连上。文件名不对时 iwd 读不到 Shell 写的文件，对的密码也连不上（iwd 向代理要密码，被拒），所以连上就说明文件名对。镜像里的 hostapd 是 meta-openembedded（`wrynose`，`phone-qemuarm64.yml` 定的 commit）的 2.11，`CONFIG_SAE=y`；5 GHz 要 initramfs 里的 `regulatory.db`。开发机上跑的是模拟的 Wi-Fi（不分频段和 WPA2/WPA3，只核对用例的按键和等待）。
- 6T 上（**未上真机**）：上面「跑」的第 5 步就是 WPA3 的；用 2026-12-01 以后构建的镜像，结果照上面「应该」的最后一句。另加一步：在路由器上把 2.4 GHz 网络暂时改名成带空格和中文的（如「Kario 测试」），设置 › Wi-Fi 连上以后 `ls /var/lib/iwd/`，要有一个 `=` 开头、后面是十六进制的 `.psk` 文件，没有和网络同名的文件；在它上面「忘记」以后这个文件没了；做完把名称改回来。记到本节和 §16 新的一节（不写网络名称和十六进制的文件名）。

**手机正连着别的网络、还在认证时用户连**（发布链 r110 产品镜像的自测「Wi-Fi 5 GHz WPA2」，夜跑 197；2026-12-01 起，2026-12-11 做完，`shell/radio_iwd.go` 的 `join`、`joinCause`、`clearCut`；单元测试 ✓，模拟器上 ✓（2026-12-12，见「测试」一条），**未上真机**）：

- r110：模拟器上「Kario_5G」先输错密码，iwd 回答以后站点空着，iwd 自己去连保存过的「Kario-Test」（第二个模拟射频上 iwd 的接入点）；对的密码到的时候那次还在 802.11 认证。内核记了 `wlan0: aborting authentication with … by local choice (Reason: 3=DEAUTH_LEAVING)`，之后 60 秒空中什么也没有，用例等「已连接」超时。
- 原因（读 iwd 3.12 和 6T 的内核 sdm845-mainline 7.1-rc1 的源码；6T 的 ath10k 也是 mac80211 的驱动，走同一条路）：站点正忙时来了 `Network.Connect`，iwd 先断掉正在做的那次，内核答应以后再发新的（`station.c` 的 `station_disconnect_onconnect`）；还没关联上时它断的办法是发 `NL80211_CMD_DEAUTHENTICATE`（`netdev.c` 的 `netdev_disconnect`）。WPA2-PSK 和开放网络 iwd 用 `NL80211_CMD_CONNECT` 连，认证、关联是 cfg80211 自己的 SME 做的。mac80211 收到解除认证就丢掉正在做的认证（上面那一行），cfg80211 的 `cfg80211_process_deauth` 却只在连上以后才放掉 SME 的这次连接（`wdev->conn`），没连上时留着。之后的每个 `CMD_CONNECT` 内核都当场拒绝（别的网络 `-EALREADY`，同一个网络 `-EINPROGRESS`，`sme.c`），iwd 当成关联失败，把接入点记进黑名单，回 `Failed`，空中什么也不发；关掉网卡（`cfg80211_leave` 放掉 SME）或者重启才清掉。关联途中断掉没有这个问题（mac80211 走 `cfg80211_abandon_assoc`），SAE 用 `CMD_AUTHENTICATE`，也不经 SME。r110 里对的密码那次 `Connect` 就这样回了 `Failed`，Shell 再连一次又是 `Failed`，说「连接失败，请再试一次」。
- 现在：`Connect` 回了 `Failed`（或者回来了站点却没连上；开放、PSK、802.1X 都算，PSK 网络在重问过一次以后）时，Shell 读这次连接的 iwd 和内核的行（同上面「5 GHz 认证超时」）：mac80211 最后一步是 `aborting authentication … by local choice`、它后面没有新的 `authenticate with`、`associate with`，就是内核留着那次连接。Shell 关掉 Wi-Fi 再打开（iwd 的 `Device.Powered`），赶在开机后的扫描做完以前用 `Station.Disconnect` 关掉自动连接（站点空闲时 iwd 只关自动连接、不发什么，`station_dbus_disconnect`；不关的话扫完 iwd 又去连保存过的网络，又是同样的情形），再扫一次，等这个网络列出来就重新 `Connect`（`Connect` 把自动连接打开），都在同一个 45 秒里；一次连接最多关开一次。shell.log 里有一行 `wifi: joining "<网络>": the kernel kept an attempt iwd gave up while it was authenticating and turns every connection down; Wi-Fi turned off and on (ok)`（关开不成功时括号里是错误，之后照旧报错）。用户看到的只是多等一两秒。开机时 Shell 替 iwd 连保存过的网络（下面「重启以后自己连回」）走的也是 `join`：那时 iwd 自己的自动连接要是正在认证，也是这样关开一次再连。
- 只改了 Shell。iwd 里的改法是没关联上的 `CMD_CONNECT` 连接用 `CMD_DISCONNECT` 断（cfg80211 放掉 SME），内核里的是 `cfg80211_process_deauth` 没连上时也放掉 SME；两样都没写，上游修没修过**未查**。
- 测试：单元测试 `TestIwdConnectCutIn`（假 iwd 照上面的行为：认证途中的自动连接被 `Connect` 打断后之后的 `Connect` 都回 `Failed`，关开以后扫描时没有网络、扫完自己去连保存过的网络；2026-12-11 在构建机上只去掉 `join` 里关开的那一段时它失败，说「连接失败，请再试一次」，和 r110 一样）、`TestIwdJoinCut`（哪些内核的行算）、`TestIwdJoinCutIn`（下面那一步本身：假 iwd 的内核在 iwd 说出发以后 150 毫秒才认证，或者从不认证，`Kario-Test` 的接入点漏掉手机的一次离开；2026-12-12 在构建机上用旧的那一步两种都失败，报的和模拟器上一样）。自测「Wi-Fi 认证途中再连」（`shell/selftest.script` 的 net 部分，排在 5 GHz WPA2 后面）：等 iwd 列出两个网络，先把两个都存上（之前用 `Station.Disconnect` 关掉自动连接，iwd 不会自己去连），停住第三个模拟射频上的 hostapd（`SIGSTOP`；信标是内核发的，照发，认证没人回），手机开始连它的「Kario-Held」、还在认证时像设置里那样连「Kario-Test」，30 秒内要连上；mac80211 一两秒内就放弃那次认证，来晚了就没有打断，所以最多试三次，`PHONE-WIFI` 那行写着有没有打断过一次认证；iwd 说出发的时候内核还没开始认证，所以等内核记下 `authenticate with`（读 `/dev/kmsg`）再连；每次试之前先离开「Kario-Test」，等 iwd 的接入点（`AccessPointDiagnostic`）不再列着手机，3 秒（乘时间倍数）后还列着就把接入点关了再开（`PHONE-WIFI` 那行会说）。这两处等待是 2026-12-12 两次失败（发布链 r124-7、向导的整轮）的原因，报「连接失败：密码不对」：第一次在内核认证之前就连了，什么也没打断；为第二次离开「Kario-Test」时 iwd 的接入点没收到手机的 Deauthentication，还留着手机，再关联时 `SET_STATION failed: -22`、没有四次握手，手机 5 秒后超时（原因 15），iwd 又要密码；接入点为什么漏掉那一帧还不知道。新的一步 `wifi-join-cut-in`，`require-psk-ap hostapd` 在开发机上跳过。模拟器上 ✓（2026-12-12，构建机的 QEMU，`SELFTEST_VMS=2`）：第一次就打断了认证，内核记了 `aborting authentication … by local choice`，之后连「Kario-Test」两次都回 `Failed`、空中什么也没发（旧代码到这里就报错），Shell 记下关开那一行（`(ok)`），关开一次再连，连上，整个用例 4.5 秒；同一次跑的 2.4 GHz、5 GHz WPA2 和 WPA3 用例也通过。加了上面两处等待以后模拟器上 ✓（2026-12-12，构建机的 QEMU，只跑 net 部分，连跑三次，每次 15 个用例全过、另外 3 个照它们的 `require-…` 跳过）：每次第一次就打断了认证，这个用例 2.9–4.4 秒，接入点都放开了手机；接入点关了再开的那条路只有单元测试走到。
- 6T 上（**未上真机**）：真的接入点回认证只要几毫秒，这个时机一般碰不上，这一步主要看有别的保存过的网络时先错再对照样连上。照上面「跑」的第 4 步（5 GHz 先错再对），另一个频段的网络保存着、在旁边；看到「密码不对」就马上改对、OK。之后取
  ```
  grep -e 'wifi:' -e 'radios: wifi.connect' /run/phone/shell.log
  journalctl -b -k -o short-precise --no-pager | grep -e 'aborting authentication' -e 'authenticate with'
  ```
- 应该：最后连上，屏幕上没有「连接失败，请再试一次」。内核的行里有 `aborting authentication … by local choice` 时，shell.log 里要有 `Wi-Fi turned off and on (ok)` 那一行；没有这一行的是没碰上，照常记下。记到本节和 §16 新的一节（网络名称换成 `<网络>`，不写 MAC 地址）。

**重启以后自己连回**（机主用 016 的镜像，2026-12-01，`shell/wifiboot.go`、`shell/wifireg.go`、`shell/sleep.go`；单元测试 ✓，新的自测用例开发机上 ✓，模拟器上**未验证**，**未上真机**）：

机主：保存过 5 GHz 的网络（报告里是 `AX6000_5G`），重启以后手机不连它，在设置里再选一次才连上。报告 016 和以前的报告里没有那样一次开机的 iwd 日志，下面是照代码（iwd 3.12、内核的 ath 驱动、Shell）查的，原因**未验证**：

- 查过、不是的：iwd 的 `main.conf` 只有 `EnableNetworkConfiguration=true` 和 `NameResolvingService=systemd`，没关自动连接；`/var/lib/iwd` 在持久的分区上；Shell 写的 `.psk` 文件里没有 `AutoConnect=`（只有模拟器的测试网络写 `AutoConnect=false`），iwd 默认自动连。开机时 Shell 不关 Wi-Fi：只在飞行模式里 `setEnabled(false)`（当时的 `airplaneAtBoot`；现在是 `radiosAtBoot`，用户关掉的也关，见下面「关掉的 Wi-Fi 重启后还关着」）；`hotspotAtBoot` 收拾热点时，设备不在接入点模式就什么也不做；`reconnect()`（`Disconnect` 以后 iwd 的自动连接一直关着，到下一次 `Connect` 才开）只在唤醒后租约到期时调；WoWLAN 和省电（`wifisleep.go`）不碰连接。Shell 的服务排在 `iwd.service` 后面。
- 016 新有的：Shell 一启动就设 Wi-Fi 的国家（上面「Wi-Fi 的国家」，2026-11-30）。网络还没注册时用上一张卡的国家（`sim`），所以每次开机都是在 Shell 启动时设，正是 iwd 开始自动连接的时候（6T 的 wlan0 在 Shell 启动时已经有了，报告 011 的 shell.log）。驱动的 `US` 换成 `CN`，ath10k 要把新的信道表交给固件（`ath10k_reg_notifier`），可能打断正在进行的扫描或者连接。
- iwd 自动连接失败一次以后：这个接入点进黑名单 60 秒（`blacklist.c`；自动连接跳过黑名单里的接入点，`Network.Connect` 不跳过：`network_bss_select`），定时扫描从 10 秒起翻倍、最多 300 秒；这些定时器走 `CLOCK_MONOTONIC`，手机睡着时不走。Shell 开机 30 秒不按键就关屏，再 30 秒挂起，所以 iwd 的重试多半等到用户点亮屏幕、自己去连的时候。
- 改了：
  - Shell 看着开机的这一次连接（`shell/wifiboot.go`，只对 iwd）：等 Wi-Fi 网卡出来（90 秒内）、上电，看 iwd 自己连；网卡出来 40 秒还没连上（那时还在 `connecting` 就再等 15 秒），而保存过的、自动连的网络在范围里时，Shell 像用户那样连 iwd 排在最前的那个（和用户的 Wi-Fi 请求排一个队；`Connect` 不管黑名单）；范围里没有时先叫 iwd 扫描一次（iwd 在自动连接时扫描完会自己去连）再看。飞行模式（没设成在飞行模式里开着 Wi-Fi）、热点开着时不连；看的时候用户在设置里动了 Wi-Fi 就交给用户。
  - 看完以前国家等着（`wifi: country CN (sim) waits for the boot's Wi-Fi join`），看完再设；手机不睡（睡眠的理由是 `Wi-Fi joining at boot`）。两样都最多 4 分钟。
  - shell.log 里开机的几行都以 `wifi: at boot:` 开头：第一眼 `wlan0 up 0s after the Shell started: station disconnected; saved: "…"; in range: "…" (saved, -48 dBm), …`；iwd 自己连上了是 `iwd joined "…" by itself 6.5s after wlan0 came up`；Shell 去连时是 `iwd is on no network 40s after wlan0 came up (station disconnected, then connecting "…", then disconnected); "…" (saved, -48 dBm) is in range: joining it`，接着 `iwd's and the kernel's lines of the join:` 下面是这次开机 iwd 和内核关于连接的最后 16 行（MAC 换成 `<mac>`），再是 `joined "…" at the Shell's request …` 或者 `joining "…": <错误>`；不连时说为什么：`… no saved network it joins by itself is in range (saved: …; in range: …)`、`no saved network; nothing to join`、`not joining: airplane mode is on`、`wlan0 is off …`、`no Wi-Fi device …`。
  - 单元测试（`shell/wifiboot_test.go`，用假 iwd 和照着写的各种情形）：iwd 不连时 Shell 连上并说为什么，iwd 自己连上时 Shell 不插手，国家等到连完才设，开机连接时不睡，飞行模式里不连；旧代码上其中四个失败（不连；`CN` 在站点 `connecting` 时就设了；睡眠没有这个理由；日志里没有这几行）。
  - 自测「Wi-Fi 重启以后自己连回保存过的网络」（net 部分，新的一步 `wifi-boot`）：连上 `Kario-Test` 以后，模拟器上重启 iwd、把接入点重新起来，再看连没连回；开发机上模拟的 Wi-Fi 断开、不会自己连，Shell 2 秒后替它连。开发机上 ✓（2026-12-01）；模拟器上**未验证**。
- 没改、要知道的：国家在连上以后才设，ath10k 连着时换信道表会不会断开**未验证**（断开的话 iwd 马上自己重连：内核断开的不进黑名单）；手机睡着时 Wi-Fi 断了，iwd 照样要等它的定时器，这里只管开机这一次；设置里的 Wi-Fi 开关不保存（飞行模式外关掉的 Wi-Fi 重启后又开着），后来改了，见下面「关掉的 Wi-Fi 重启后还关着」。
- 跑（**未上真机**）：用这棵树 2026-12-01 以后构建的整机镜像。先在设置 › Wi-Fi 连上 5 GHz 的网络（报告里的 `AX6000_5G`），确认「已连接」。
  1. 重启手机，开机以后不碰 Wi-Fi，过 3 分钟 SSH 上手机，取下面一段。
  2. 再重启一次，这次开机后一出现主屏就按电源键关屏、不再碰，过 3 分钟取。
  3. 路由器上暂时关掉 5 GHz，重启手机，过 3 分钟取第一条命令的输出，做完把 5 GHz 打开。

  ```
  grep -e 'wifi: at boot' -e 'wifi: country' -e 'sleep: ' /run/phone/shell.log | head -n 40
  journalctl -b -u iwd -o short-precise --no-pager | grep -e 'event:' -e 'Error' | head -n 60
  journalctl -b -k -o short-precise --no-pager | grep -E 'wlan0|ath10k|cfg80211|regulatory|ath: ' | tail -n 60
  iw dev wlan0 link
  ```

- 应该：第 1、2 步 `iw dev wlan0 link` 是 `Connected to …`，设置里是「已连接」；shell.log 里有 `wifi: at boot: iwd joined "…" by itself` 或者 `joined "…" at the Shell's request`，`wifi: country CN (sim) waits for the boot's Wi-Fi join` 在前，`wifi: country CN (sim)` 在最后一行 `wifi: at boot:` 以后。是 `at the Shell's request` 时，上面 `iwd's and the kernel's lines of the join` 那几行就是 iwd 自己为什么没连上（`connect-failed`、`authentication with … timed out` 之类），连同 iwd 的 `event:` 行交给机主。第 3 步是 `no saved network it joins by itself is in range`。
- 记到：本节和 [13](13-prototype.md) §5「Wi-Fi 重启以后自己连回保存过的网络」的「**未上真机**」；每步 `wifi: at boot:` 的几行（网络名称换成 `<网络>`）写进 §16 新的一节，原始日志只交给机主。
- 不要：把网络名称和 MAC 地址写进文档或交上来的摘要。

**关掉的 Wi-Fi 重启后还关着**（wt-wifiboot 的报告「没做」里的，2026-12-04，`shell/radios.go`、`shell/airplane.go`、`shell/wifiboot.go`、`shell/settings.go`；单元测试 ✓，新的自测用例开发机上 ✓（2026-12-04），模拟器上**未验证**，**未上真机**）：

- 以前：设置里 Wi-Fi、蓝牙的开关只交给 iwd、BlueZ（`Device.Powered`、`Adapter1.Powered`）。它们不存这个开关，每次起来都给射频上电（BlueZ 的 `AutoEnable`）；Shell 开机时只在飞行模式里照飞行模式的开关关掉，所以飞行模式外关掉的 Wi-Fi、蓝牙重启后又开着。
- 现在：
  - 用户的开关存在 Shell 的设置里（`settings.json` 的 `wifi_off`、`bt_off`，照 statefile 整个写），iwd、BlueZ 跟上了才存（没跟上的不存，比如开机时设备还没出来、热点占着网卡）。飞行模式里的开关照旧记在飞行模式的那几项里，飞行模式结束时恢复的开关就是用户的开关；热点开着时打开 Wi-Fi（热点随之关掉）也算用户打开。
  - 开机时（`startRadios` 的 `radiosAtBoot`，在热点和开机连接的看护之前）：开关是关的，就等射频的设备出来（6T 的 wlan0 在开机 20 秒左右、差不多 Shell 启动时才有），每 0.5 秒看一次，最多 90 秒；BlueZ 自己正给适配器上电（`PowerState` 是 `off-enabling`）时等它上完，免得关的请求被它盖过去。出来以后排在用户的 Wi-Fi、蓝牙请求的队里，照那时的设置关掉（用户在这之前已经打开的就不动）。飞行模式里照飞行模式的开关，和以前一样，只是也等设备出来。shell.log 里是 `radios: at boot: Wi-Fi off (the user turned it off)`、`radios: at boot: Bluetooth off (the user turned it off)`（飞行模式里是 `(airplane mode)`）；设备 90 秒没出来是 `radios: at boot: no Wi-Fi device after 1m30s; not switched`。
  - 开机连接的看护（上面「重启以后自己连回」）在 Wi-Fi 关着时说 `wifi: at boot: not joining: Wi-Fi is off`，什么也不等：国家马上设，手机照常睡。飞行模式里不连时也一样（以前要等看护的协程收尾）。
  - 单元测试（`shell/radioswitch_test.go`、`shell/wifiboot_test.go`）：关掉 Wi-Fi 和蓝牙以后，同一个状态目录上新起的 Shell（`New`，模拟射频）两个都关着，再打开后重启是开着（旧代码上重启后两个都开着）；设备晚到时等它，等的时候用户打开了就不动，还有飞行模式、热点、没有设备几种；飞行模式结束时的开关，射频没跟上的开关不存，热点开着时打开 Wi-Fi；看护在 Wi-Fi 关着、飞行模式里不占国家和睡眠（飞行模式的这一种旧代码上失败）；`PowerState`；自测里关掉 Wi-Fi 或蓝牙的用例最后都要打开（`TestSelftestRadioSwitchesRestored`）。
  - 自测「Wi-Fi 和蓝牙的开关重启后照旧」（net 部分，在「Wi-Fi 重启以后自己连回保存过的网络」后面）：设置里关掉两个，`shell-restart`，还关着、日志里有上面两行，再打开。开发机上重启后的 Shell 拿到新的、开着的模拟射频，能看出 Shell 照保存的开关关了；模拟器上 iwd 和 BlueZ 没重启，只看开关和日志。
- 没改、要知道的：手机开着时 iwd 或 BlueZ 重启（崩溃，或 `systemctl restart iwd`）、Wi-Fi 网卡掉了又出来（固件崩溃），它们又给射频上电，Shell 到下一次启动才关；等设备时不拦睡眠，设备在手机睡着以后才出来的话醒了才关（6T 的 wlan0 在 Shell 启动前后就有，**未验证**）；BlueZ 的 `PowerState` 5.66 起才有，没有时适配器一出来就关（镜像里是 5.8x）。
- 跑（**未上真机**）：用这棵树 2026-12-04 以后构建的整机镜像。
  1. 设置 › Wi-Fi 关掉 Wi-Fi，设置 › 蓝牙关掉蓝牙；重启手机，主屏出来以后不碰，过 2 分钟经 USB 线 SSH 上手机，取下面一段；再看设置里的 Wi-Fi、蓝牙是不是「关」。
  2. 在设置里把两个都打开，再重启，过 2 分钟取同一段。
  3. 关掉 Wi-Fi，打开飞行模式，重启，过 2 分钟取一段；关掉飞行模式，Wi-Fi 要还是关的，再重启取一段；做完把 Wi-Fi 打开。

  ```
  grep -e 'radios: at boot' -e 'wifi: at boot' -e 'wifi: country' /run/phone/shell.log | head -n 20
  ip link show wlan0
  iw dev wlan0 link
  busctl get-property org.bluez /org/bluez/hci0 org.bluez.Adapter1 Powered PowerState
  ```

- 应该：第 1 步 shell.log 有 `radios: at boot: Wi-Fi off (the user turned it off)`、`radios: at boot: Bluetooth off (the user turned it off)` 和 `wifi: at boot: not joining: Wi-Fi is off`，`wifi: country …` 那行前面没有 `waits for the boot's Wi-Fi join`；`ip link show wlan0` 尖括号里没有 `UP`，`iw dev wlan0 link` 是 `Not connected.`，蓝牙是 `b false` 和 `s "off"`；设置里两个都是「关」。第 2 步没有 `radios: at boot:` 行，Wi-Fi 连回保存过的网络（上面「重启以后自己连回」的第 1 步），蓝牙是 `b true`。第 3 步飞行模式里是 `radios: at boot: Wi-Fi off (airplane mode)`，关掉飞行模式后重启是第 1 步 Wi-Fi 的那两行。有 `no … device after 1m30s`，或者开关关着射频却开着的，把那一段和 `journalctl -b -u iwd -u bluetooth --no-pager | tail -n 80` 交给机主。
- 记到：本节和 [13](13-prototype.md) §5「Wi-Fi 和蓝牙的开关重启后照旧」的「**未上真机**」；每步的结果写进 §16 新的一节。

### 14.26 开着机插拔 SIM 卡、两张卡：不重启服务；拔卡马上显示，没卡时不再多等 14 秒，其间拨的紧急号码等着拨出（报告 009 §1，机主 2026-12-04、12-05；开机时自己认卡报告 009、011 上了真机，开着机插拔卡、两张卡**未上真机**）

报告 009：008 的试用镜像开着机插上 SIM 卡以后，基带里 UIM 的主配置会话（primary provisioning session）没有了（`qmicli -d qrtr://0 --uim-get-card-status` 说 `Primary GW: session doesn't exist`），ModemManager 判 `sim-missing`，还崩了（core dump，重启了 7 次）；两张卡时它大约每 17 秒删掉基带再建一个（`Modem/0` 到 `Modem/8`），日志里有 `couldn't reset QMI port 'qrtr0' … "/dev/qrtr0": No such file or directory` 和 `Couldn't get primary port`。手工重启 phone-qcom-uim 再重启 ModemManager 就好了。原因（读 ModemManager 1.24.2、libqmi 1.38 的代码和报告的日志推出来的，**未在真机上核对**）：

- 会话只在开机时开一次：phone-qcom-uim（kario-bsp 的 `uim-select`）开了会话就退出；开机时没有卡、卡拔了再插、卡换了卡槽，都没人再开。ModemManager 只在探测基带时看 SIM，判了 `sim-missing` 的基带不再看第二次。
- 两张卡时：6T 是双卡双待，两个卡槽都是 active。ModemManager 1.24.2 把最后一个 active 的卡槽（卡槽 2）当成基带的，会话却开在卡槽 1 的卡上；它查卡换了没有时经会话读 ICCID（读到卡槽 1 的），和卡槽 2 的对不上，当作换了卡，重新探测，删掉基带再建一个，没完没了（上游问题 [#664](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/issues/664)；上游的修改 MR [!1504](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/merge_requests/1504) 没合并，又要 libqmi 还没有的接口，拿不过来）。
- `/dev/qrtr0`：ModemManager 打开 QMI 口之前先重置它，按 `/dev/<口>` 找设备，QRTR 的口没有设备文件。只是警告，但重置要做的（删掉上一个 ModemManager 留下的 rmnet 链路）也就没做，崩溃重启以后旧的链路还在。`Couldn't get primary port` 是调试信息，不是错。
- 崩溃：报告里没有调用栈。基带对象拆掉时用了释放过的内存的有两处，上游 1.24.2 以后修了（§14.20「ModemManager 的崩溃」），重新探测得越多越容易碰上；是不是这两处要看 `coredumpctl info ModemManager`。

现在（报告 011 的镜像带着下面这些：开机时 phone-qcom-uim-watch 在跑，日志 `uim-select: the primary provisioning session is open on slot 1`；开着机插拔卡、两张卡**未上真机**）：

- kario-bsp 的 `uim-select`：会话开在第一个有 USIM 应用的卡上（没有时是 SIM 应用的，2G 卡），两张卡时卡槽 1 先；会话开在别的卡槽、开在拔掉的卡上时先关掉；卡还在启动（还没列出应用）时等它。新的服务 phone-qcom-uim-watch（`uim-select --watch`）一直跑：基带报卡槽状态变了（`qmicli --uim-monitor-slot-status`）时看一次，另外每 60 秒看一次（基带重启以后那个监听就聋了，所以每次重开），每次只读一下卡的状态，没有卡时也只是这些，不忙等。它开了会话以后跑 pdc-select（运营商的配置；开机时没有卡就没跑过），ModemManager 已经因为没有卡放弃了基带时（相隔 2 秒两次都是 `failed`、`sim-missing`）让它重新探测（`mmcli --inhibit` 2 秒再放开）。变了才写一行日志，不写 ICCID。这些在 kario 钉的 kario-bsp 里（测试 `tests/uim-select-test.py`：模拟的 qmicli 和 mmcli，旧脚本上 25 项失败，busybox 的 sh、awk 下也过）；报告 009 的镜像里还没有 phone-qcom-uim-watch，报告 011 的有。
- meta-phone 的 ModemManager（`modemmanager_1.24.%.bbappend`）：0005 让它把第一个 active 的卡槽当成基带的（会话开在同一张卡上，两张卡时不再循环）；0006 让 QRTR 的口经它的节点重置；0003、0004 是上游的两处（§14.20）。在 1.24.2 的源码上打得上、没有偏差；在 Debian trixie 的容器里（libqmi 1.36）编译通过，ModemManager 自己的测试和不打补丁时一样（31 个过 30 个，`test-plugin-generic` 两边都失败）；报告 011 的镜像带着它们（§14.20「ModemManager 的崩溃」）。
- telephonyd：基带被删掉时状态留着消失的基带说的，等下一个基带安顿下来，最多 30 秒（[04](04-ui-language-telephonyd.md)「跟随」）：状态栏不跟着闪，日志里一次一行。拔卡马上就说（见下）。
- 两张卡时用的是会话所在的那张（卡槽 1 的）；换成卡槽 2 的卡打电话、上网**未实现**（Kario 只用一个基带对象）。

拔卡（机主 2026-12-04 在 6T 上：拔出卡以后状态栏过了很久才说「无服务」，拔卡明明马上就报了；给镜像 018）。会发生什么，是读 ModemManager 1.24.2 的代码（`mm-shared-qmi.c`、`mm-iface-modem.c`、`mm-device.c`）得出的，**未在真机上核对**：

- 没有内核事件：6T 上看着卡的是基带的 UIM 服务，不是 Linux。它经 QRTR 上的 QMI 告诉它的客户端，是物理卡槽状态的通知（每个卡槽有没有卡，有的话带 ICCID）。ModemManager 在每个 QMI 基带上都听它（`mm-broadband-modem-qmi.c` 给所有 QMI 基带都设了 `MM_IFACE_MODEM_SIM_HOT_SWAP_SUPPORTED`，qcom-soc 插件的基带也是；它在看 SIM 之前就设好，所以没有卡而失败的基带上也听着），phone-qcom-uim-watch 也听（`qmicli --uim-monitor-slot-status`）。
- active 的卡槽变了（6T 的两个卡槽都是 active），ModemManager 就重新探测基带（`mm_iface_modem_process_sim_event`）：先禁用它（状态 `disabling`：通话、承载结束，注册没了；这期间别的请求一律拒绝，`Operation aborted`），删掉基带对象，2 秒后用同样的口（不重新探测口）建一个新的，初始化。没有卡时它查解锁听到「SIM not inserted」，隔 2 秒再问，问 7 次（刚上电的基带对有卡的也可能这么说），才判这个基带 `sim-missing` 失败：从卡拔出到失败的基带大约 20 秒（禁用 1–2 秒，2 秒，初始化几秒，14 秒）。这是 ModemManager 对一切换卡的设计，每次热插拔都是删掉基带对象再建一个（[它的维护者，2024-11](https://lists.freedesktop.org/archives/modemmanager-devel/2024-November/009944.html)），主分支现在也这样。要留着基带对象，得让基带丢掉 SIM 卡那些接口、不重新探测再拿回来，ModemManager 没有这条路：重新探测留着，插回卡时也一样（失败的基带只有 Modem 和 Voice 接口）。
- telephonyd 看到的：状态 `disabling`（不在网上了），基带被删掉，它留着消失的基带的状态等失败的那个来（最多 30 秒）；SIM 卡这段时间一直是 `ready`：状态栏最多说「无服务」，重新探测完了才说「无 SIM 卡」。机主看到很久以后还显示网络，在 ModemManager 收到通知时推不出来（禁用一秒内就让基带离开网络）：要么基带什么也没告诉 ModemManager（那样基带留着它的 SIM 卡，只有掉网才说点什么），要么禁用之前先等（等一个不是过渡的状态，最多 10 秒，`mm_iface_modem_wait_for_final_state`，比如正在建数据连接的时候）。是哪种看下面第 10 步（**未验证**）。
- 原来的 simhotplug 补丁（kario-bsp 的 `uim-select --watch`，phone-qcom-uim-watch，报告 011 的镜像起就有）是让 SIM 卡的会话跟着插拔留着：没有卡的通知来了它只多看几次、写一行日志。拔卡时它什么也不拖，插回卡时开会话的就是它。

现在（**未上真机**）：

- ModemManager 的补丁 0015（meta-phone）：收到这个通知时，从卡槽里拔走（或者在这个卡槽里换掉）的卡按 ICCID 是基带的主 SIM 卡的话，马上把基带的 `Sim` 设成 `/`，在禁用之前，并写一行 `the primary SIM card left slot <n>`（ModemManager 默认的日志级别就有）；重新探测照旧。它在 1.24.2 上接着 0001 到 0013 打得上，没有偏差；在 Debian trixie 的容器里（libqmi 1.36，所以不带要 1.38 的 0012）编译没有警告，ModemManager 自己的测试 31 个全过。
- telephonyd：从这个 `/` 起这个基带没有 SIM 卡、不在网上：状态马上说 `absent`（「无 SIM 卡」），重新探测期间一直留着，过了 30 秒还没有基带来也还是；它不去启用正被禁用的基带。Shell 显示 telephonyd 说的，来了就显示，自己不拖。插回去：失败的基带走了，phone-qcom-uim-watch 开了会话以后下一个基带带着 SIM 卡来（卡槽里有带 ICCID 的卡时 ModemManager 隔 2 秒再问，最多 30 次），telephonyd 启用它，它注册；在这之前状态栏是「无 SIM 卡」，中间不出现「无服务」（[04](04-ui-language-telephonyd.md)「跟随」；`mm_test.py` 的 `sim_out_said_at_once`、`sim_out_probe_past_the_grace` 在改之前的代码上失败，还有 `sim_out_without_the_patch`，在照上面那样拔卡、插卡的模拟 ModemManager 上，重新探测的时间按比例缩短）。
- ModemManager 的补丁 0016（meta-phone，机主 2026-12-05 选的 A）：新的基带查解锁听到「SIM not inserted」时，如果基带的卡槽状态通知是监听着的（卡来了 ModemManager 会重新探测）、上次读到的卡槽状态说哪个卡槽都没有卡、这次的卡状态也说每张卡都不在，就不再隔 2 秒问那 7 次，马上判 `sim-missing`，写一行 `no SIM card in any slot: unlock required not checked again`（默认日志级别就有）。卡在但还没准备好（会话还没开，报告 009 那样：卡状态里那张卡是 present）、卡槽状态说不知道、基带不报卡槽状态时照旧再问。刚上电的基带要是一时把有卡说成没有，这个基带就先失败，卡被看到时卡槽状态通知让 ModemManager 带着卡重新探测（多花重新探测的几秒；phone-qcom-uim-watch 开了会话以后也会让放弃了的基带重新探测）。拔卡到失败的基带从大约 20 秒变成大约 5 秒，不插卡开机少 14 秒（照代码在模拟的 ModemManager 上量的：拔卡 18.6 → 4.5 秒，开机 16.6 → 2.5 秒，[04](04-ui-language-telephonyd.md)「跟随」）。它在 1.24.2 上接着 0001 到 0015 打得上，没有偏差；带着 ModemManager 自己的测试（`test-modem-helpers-qmi` 里 7 个：6T 不插卡时的卡状态、卡在会话没开、两种状态一新一旧、卡槽状态不知道、没有卡槽状态、卡就绪），在 Debian trixie 的容器里（libqmi 1.36，不带 0012）编译没有警告，ModemManager 的测试 31 个全过。改的那一步要 QMI 基带才走得到：读过，没跑过。
- telephonyd：没有基带时（重新探测期间、开机时、ModemManager 不在）和卡正被拔出时拨的紧急号码马上是一路「拨号中」的通话，Shell 显示通话界面「正在呼叫 112…」；基带来了就在它上面拨（失败的基带射频开着就拨），最多等 30 秒，等不到以失败结束；普通号码照旧拒绝（[04](04-ui-language-telephonyd.md)「没有基带时拨紧急号码」；`mm_test.py` 的四个用例在改之前的代码上失败）。
- 没改的：重新探测本身（插拔卡都删掉基带再建一个；有补丁 0016 时没卡大约 5 秒），插回卡要的那些（重新探测、会话、启用、网络）。

在手机上（USB 控制台的 SSH，§7；用报告 011 的镜像或更新的）：

1. `systemctl status phone-qcom-uim-watch --no-pager` 是 `active (running)`。`Unit phone-qcom-uim-watch.service could not be found`：镜像比报告 011 的旧，下面照样做，记下是这种镜像。记下时间：`date '+%F %T'`；另开一个 SSH：`journalctl -f -u phone-qcom-uim -u phone-qcom-uim-watch -u phone-qcom-pdc -u ModemManager -u phone-telephonyd`。
2. 不插卡开机：`qmicli -d qrtr://0 --uim-get-card-status | grep -E 'Primary GW|Card state'` 是 `session doesn't exist`，两个 `absent`；phone-qcom-uim 失败退出（`systemctl --failed` 列着它，没卡时本来就这样）。phone-qcom-uim-watch 的日志一行 `uim-select: no card with a USIM or SIM application: no session`，以后不再有。等 3 分钟：没有新的行；`top -b -n 1 | grep -E 'uim-select|qmicli'` 的 CPU 是 0。`mmcli -m any | grep -E 'state|reason'`：`failed`、`sim-missing`。
3. 开着机插上一张卡（只放卡托上卡槽 1 的位置；哪个位置是卡槽 1 看 qmicli 说的 `Slot [1]`），记下插入的时间。应该在一分钟以内（基带报了卡槽变了时是几秒）：
   - phone-qcom-uim-watch：`uim-select: opened the primary provisioning session on the usim application in slot 1`，接着 pdc-select 的几行；ModemManager 已经放弃了基带时还有 `uim-select: ModemManager gave up on the modem before the session was open: it probes it again`。
   - phone-telephonyd：`modem /org/freedesktop/ModemManager1/Modem/<新> in place of …`（旧的走了 30 秒以后才来的只是 `modem /org/freedesktop/ModemManager1/Modem/<新>`）和 `SIM: ready`。
   - `mmcli -m any` 是 `registered`，状态栏有运营商和信号。记下从插入到有信号的秒数。
4. 拔出卡托：phone-qcom-uim-watch 一两行（`closed the session on slot 1`，或者 `no card with a USIM or SIM application: no session`），telephonyd 马上 `SIM: absent`，失败的基带来了以后 `modem … in place of …, which was removed <N> s ago`（或者 30 秒后 `… and no other has come since`），状态栏一秒左右以内是「无 SIM 卡」（第 10 步计时）。再插回去：和第 3 步一样。拔插三次。
5. 两张卡：两张都放上卡托插进去（开着机）。应该：会话在卡槽 1（`qmicli -d qrtr://0 --uim-get-card-status | grep 'Primary GW'` 是 `slot '1'`）；`mmcli -L` 一分钟一次看三次，`Modem/<数>` 一直是同一个；`mmcli -m any` 的 SIM 一段 `sim slot paths` 里 `slot 1` 是 `primary sim path` 那个；ModemManager 的日志里没有一再出现的 `couldn't reset QMI port` 和新的 `Modem/`。
6. 两张卡时换卡槽：拔出卡托，只留卡槽 2 的卡插回去：会话到卡槽 2（`opened … in slot 2`），telephonyd 一行 `in place of`，注册到卡槽 2 那张卡的网络。再拔出来，两张都放上插回去：`closed the session on slot 2`、`opened … in slot 1`，回到卡槽 1 的网络。
7. 整个过程：
   - 没有手工重启任何服务；`systemctl show ModemManager -p NRestarts` 和第 1 步一样，`journalctl -b -u ModemManager --no-pager | grep -E 'code=(dumped|killed)'` 没有。
   - `journalctl -b -u ModemManager --no-pager | grep -c "couldn't reset QMI port"` 是 0。
   - telephonyd 的日志每次换基带一行，不是一串 `was removed`、`has no modem yet`；状态栏的信号和运营商在换基带时不闪成没有服务。
8. ModemManager 还是崩了：`coredumpctl info ModemManager --no-pager > /tmp/mm-core.txt`，把 `Stack trace` 一段发过来（删掉号码、IMEI、IMSI、ICCID 和地址；没有时照 §14.20「ModemManager 的崩溃」第 3 步）。再试一次之前 `mmcli -G DEBUG`，崩溃前 200 行日志一起发。
9. 取日志：`journalctl -b -u phone-qcom-uim -u phone-qcom-uim-watch -u phone-qcom-pdc -u ModemManager -u phone-telephonyd --since "<第 1 步的时间>" --no-pager > /tmp/sim.log`。uim-select 和 telephonyd 的日志里没有 ICCID 和号码；ModemManager 的有 ICCID、IMSI、号码，发出来之前删掉。
10. 拔卡、插卡计时（回复 018；镜像 018 或更新的）：卡槽 1 一张卡，注册了有信号，亮屏解锁停在待机界面，看得见状态栏。`grep -q 'primary SIM card left' /usr/sbin/ModemManager && echo 0015`、`grep -q 'no SIM card in any slot' /usr/sbin/ModemManager && echo 0016` 打出 `0015` 和 `0016`（缺哪个就是镜像里没有那个补丁：照样做，记下来）。`mmcli -G INFO`（为了 `Processing SIM event`），再另开一个 SSH：`journalctl -f -o short-precise -u ModemManager -u phone-telephonyd -u phone-qcom-uim-watch`。看着状态栏拔出卡托，数秒（或者旁边放个秒表录下来）。应该（看日志里的时间）：
   - 拔出后一秒以内 ModemManager `the primary SIM card left slot 1` 和 `Processing SIM event`；这行之后十分之一秒以内 telephonyd `SIM: absent`，同时状态栏「无 SIM 卡」。
   - 接着 ModemManager `state changed (… -> disabling)`、`(disabling -> disabled)`，大约 5 秒后（补丁 0016；没有它时大约 20 秒，中间有 `retrying (5/7) unlock required check`）新的基带 `no SIM card in any slot: unlock required not checked again` 和 `state changed (… -> failed)`；telephonyd `modem …/Modem/<n+1> in place of …/Modem/<n>, which was removed <N> s ago`。状态栏一直是「无 SIM 卡」，中间不出现运营商，也不出现「无服务」。
   - 插回卡托：又是 `Processing SIM event`，phone-qcom-uim-watch `opened the primary provisioning session …`，telephonyd `… in place of …` 和 `SIM: ready`，然后有运营商和信号；插着卡时 ModemManager 不写 `no SIM card in any slot`（会话还没开时它照旧再问）。记下从插回到有信号的秒数。
   - 不插卡开机：拔出卡托，`systemctl reboot`，起来以后 `journalctl -b -o short-monotonic -u ModemManager | grep -E 'ModemManager .*starting|no SIM card in any slot|-> failed|unlock required check'`：记下 ModemManager 起来到 `-> failed` 的秒数（补丁 0016 时几秒，没有它时多 14 秒左右）。插回卡托：和上面插回一样。
   - 插着卡开机，三次（`systemctl reboot`）：`journalctl -b -o short-monotonic -u ModemManager -u phone-telephonyd | grep -E 'no SIM card in any slot|Processing SIM event|in place of|SIM: '`。应该没有 `no SIM card in any slot`。有的话（刚上电的基带一时说没有卡），几秒以内应该接着 `Processing SIM event`、telephonyd `in place of` 和 `SIM: ready`：记下那几行和开机到有信号的秒数。插着卡却一分钟以上都是「无 SIM 卡」：这几行日志、`mmcli -m any | grep -E 'state|reason'` 和 `qmicli -d qrtr://0 --uim-get-card-status | grep -E 'Primary GW|Card state'` 交给机主（补丁 0016 让基带失败了，却没有卡槽通知来让它重新探测）。
   - 紧急号码在手机上不拨（会打到真的急救中心）：没有基带时紧急呼叫等着拨，只在模拟的 ModemManager 上测过（[04](04-ui-language-telephonyd.md)「没有基带时拨紧急号码」）。
   拔出卡托后 10 秒以内 ModemManager 一行也没有：基带什么也没告诉 ModemManager。记下状态栏显示什么、从什么时候起（运营商、「无服务」、「无 SIM 卡」），`mmcli -m any | grep -E 'state|reason'`，`qmicli -d qrtr://0 --uim-get-card-status | grep -E 'Primary GW|Card state'`，phone-qcom-uim-watch 60 秒以内有没有写一行。最后 `mmcli -G MSG`（回到默认），日志照第 9 步取，加上 `-o short-precise`。
- 应该：插上的卡一分钟以内能用，拔了再插、两张卡、换卡槽都一样，没有人重启服务；两张卡时基带对象不再一个接一个地建；ModemManager 不崩；没卡时没有忙等；拔卡一秒左右以内状态栏是「无 SIM 卡」，大约 5 秒有失败的基带；插着卡开机时不出现 `no SIM card in any slot`，或者出现了几秒以内带着卡重新探测。
- 记到：本节的「**未上真机**」；§14.20 的表（phone-qcom-uim、phone-qcom-uim-watch、ModemManager 几行）；第 3 步、第 6 步的秒数；第 10 步的时间（拔卡到 ModemManager 那行，那行到「无 SIM 卡」，拔卡到失败的基带，插卡到有信号，不插卡开机时 ModemManager 起来到失败的基带）和插着卡开机三次里有没有 `no SIM card in any slot`；崩了的话调用栈交给机主。插上卡一分钟后会话还没开（第 3 步）：`qmicli -d qrtr://0 --uim-get-card-status` 的输出（没有 ICCID）和 phone-qcom-uim-watch 的日志交给机主。
- 不要：拿 `qmicli --uim-monitor-slot-status` 的原样输出发出来（里面有 ICCID）；测试中途重启服务（要证实的就是不用重启）；拨紧急号码。

### 14.27 免提没有外放：通话中切到扬声器（报告 009 §2.3、§5.1；**未上真机**）

报告 009：通话中在「选项」里选「免提」后扬声器没有声音，听筒是好的；audiod 照常换到 `Voice Call` + `Speaker1` + `Mic`，混音放到 `plughw:0,2`。原因（读镜像内核 `sdm845-7.1-rc1-r0` 的 `q6voice.c`、`q6voice-dai.c` 和 UCM 配置推出来的，**未在真机上核对**）：通话的声音走哪个口，DSP 只在 q6voiced 打开语音 PCM（`hw:0,6`）、驱动建 CVP 会话时取一次。`Speaker1` 写的 `QUAT_MI2S_RX Voice Mixer VoiceMMode1 1` 只让驱动记下新口、接上 QUAT_MI2S_RX 的通路，声音照旧送到听筒的 SLIMBUS_0_RX，而 audiod 这时已经关了听筒（`RX INT0_1 MIX1 INP0` 是 `ZERO`），哪边都没声。功放不缺东西：TFA9894（驱动 `tfa98xx`）跟着 QUAT_MI2S_RX 的流启动，没有要设的使能控件或 GPIO；`HiFi` 给扬声器设的只有 `QUAT_MI2S_RX Audio Mixer MultiMedia3 1`（它的 `Speaker` 设备没有序列），`Speaker1` 也设了。切回听筒也会没声：audiod 先开听筒，`Speaker1` 的关闭序列再把口清成 0。

改法在 kario 钉的 kario-bsp 里；报告 009 的镜像（kario-bsp `f228abe`）里没有，报告 011 的镜像（kario-bsp `85b4708`）里有（两个提交都还在，标签 `pin-f228abe`、`pin-85b4708`），报告 011 没试免提：

- 内核：`linux-sdm845` 加 `0001-ASoC-qcom-q6voice-Follow-a-port-change-during-a-call.patch`。通话中口变了，等最后一次写口过了 100 ms，停下语音，用新口重建 CVP 会话，再启动；MVM 会话（基带那一头）、语音 PCM、后端和功放都不动。dmesg 写一行 `restarting path 6 on ports 22/3 (rx/tx)`（22 是 QUAT_MI2S_RX，2 是 SLIMBUS_0_RX，3 是 SLIMBUS_0_TX）。
- UCM：`fajita-voicecall-speaker.conf` 里 `Speaker1` 的关闭序列先把口设回 `SLIMBUS_0_RX`，再断开 QUAT_MI2S_RX。audiod 不用改。
- 测试：kario-bsp 的 `tests/q6voice-test.py`（镜像内核的 `q6voice.c` 打上补丁，对着假的 DSP 走几通电话；不打补丁时失败）、`tests/ucm-speaker-test.py`（镜像里装的 fajita 配置，照 audiod 的 alsaucm 命令对着声卡的模型走：免提设了 `HiFi` 给功放设的控件，切回听筒有声；旧的 `Speaker1` 在切回听筒时失败）。

- 跑：
  1. 可选，用现在的 009 镜像先确认原因：打一通电话，开免提（应该还是没声），在通话界面把通话保持、再恢复。恢复时 q6voiced 重新打开语音 PCM，DSP 这时取的是扬声器的口：扬声器响了，原因就是上面那条。记下响没响。
  2. 用合入了补丁、重新构建的整机镜像，连着 USB 控制台（§7）。`dmesg | grep -e q6voice -e 'path 6' -e tfa98xx`：开机时有 `tfa_dev_start success`（功放是好的）。
  3. 和第二部手机打一通电话，接通后在听筒上存一份（`awk` 那行把每个控件折成一行，diff 里才看得到名字）：

     ```
     amixer -c0 contents > /tmp/ear-raw.txt
     awk '/^numid=/ {n = $0} /: values=/ {print n, $0}' /tmp/ear-raw.txt > /tmp/ear.txt
     cat /run/phone/audiod-ucm.json
     head -n 20 /proc/asound/card0/pcm*/sub0/status > /tmp/ear-pcm.txt
     ```

  4. 选项里开「免提」，等一秒，同样存一份（上面的 `ear` 换成 `spk`），再 `diff /tmp/ear.txt /tmp/spk.txt` 和 `diff /tmp/ear-pcm.txt /tmp/spk-pcm.txt`。听扬声器里有没有对方的声音，问对方听不听得见、有没有回声。
  5. 免提时静音、再取消静音；关掉免提（回到听筒），听筒要有声；再开一次免提。
  6. 挂断，`dmesg | grep -e q6voice -e 'path 6' -e tfa98xx`，`journalctl -u phone-audiod -b | grep 'call routing'`。再打一通，要从听筒开始、有声。
- 应该：
  - `amixer` 的 diff：`QUAT_MI2S_RX Voice Mixer VoiceMMode1` 从 off 变 on，`SLIMBUS_0_RX Voice Mixer VoiceMMode1` 从 on 变 off（两个控件管的是同一个口，只有当前那个读出 on），`QUAT_MI2S_RX Audio Mixer MultiMedia3` 是 on，`RX INT0_1 MIX1 INP0` 的值变成 0（`ZERO`；各项的编号在 raw 文件里这个控件下面）。
  - `audiod-ucm.json`：听筒时 `"devices":["Earpiece","Mic"]`、`"pcm":"plughw:0,0"`；免提时 `"devices":["Speaker1","Mic"]`、`"pcm":"plughw:0,2"`、`"speaker":true`。
  - PCM 状态：`pcm6p`、`pcm6c`（q6voiced 打开的语音 PCM）切免提前后都是 `state: PREPARED`（q6voiced 只准备、不启动）。
  - dmesg：开免提后有一行 `restarting path 6 on ports 22/3 (rx/tx)`，回听筒时是 `ports 2/3`，没有 `failed to restart path`；静音、取消静音不出这一行；切到免提时可能再有一次 `tfa_dev_start success`。
  - 扬声器里听得到对方，对方听得见；切回听筒、下一通都有声。
- 记到：本节、[20](20-audio.md) §10 的「6T 的配置里缺的」和末尾清单的「免提」、§14.5 的结果；第 1 步单独记（不用新镜像就能说明原因对不对）。还是没声时，照下面分清是哪一段，把 `/tmp/ear*.txt`、`/tmp/spk*.txt`、dmesg 那几行和 audiod 的日志交给机主：
  - diff 里 `QUAT_MI2S_RX Voice Mixer VoiceMMode1` 没变成 on：UCM 或 audiod 没切过去，看 audiod 日志里 `call routing` 的错。
  - 变成 on 了，dmesg 里没有 `restarting path 6`：镜像的内核没有这个补丁（核对构建用的 kario-bsp 提交）。
  - 有 `restarting path 6`，还是没声：DSP 那边的事（QUAT_MI2S_RX 上的 CVP 的格式、拓扑），连同 PCM 状态一起交上来。
  - 有 `failed to restart path 6`：关掉、再开一次免提（下一次写口会重试），记下错误码。
- 不要：手工 `amixer cset` 改 `Voice Mixer` 的控件来试（内核会跟着重建会话，audiod 记的设置和声卡对不上；改过就挂断，`systemctl restart phone-audiod`）；在 chroot 里测（Nura 的电话栈不在 Kario 手里）；拨紧急号码。

### 14.28 熄屏的挂起循环：基带安静、挂起退避，Wi-Fi 开着、关着各半小时（死机现场报告 2026-11-28；**未上真机**）

机主的现场报告（009-trial，`gaps/crash-report.md`）：熄屏放着，手机像死了：触摸没反应，按电源键才回来。日志里一个小时（UTC 09:11–10:05）Shell 每 15 秒试一次 `sleep: mem`，一次都没睡成：被基带的 QRTR 通道（`4080000.remoteproc:glink-edge.IPCRTR.-1.-1`）打断，或者 `PM: suspend entry` 4 秒后 `Some devices failed to suspend, or early wake event detected`，中间夹着不说是谁的；其间 `ath10k_snoc … failed to install key … -110` 一再出现。原因和改了什么在 §16.17，下面是在手机上核对的步骤。

现在（报告 011 的镜像（`bd0a31d`）带着下面除了 DHCP 续租的几条，开机日志里有第 1 步的 WoWLAN 那一行；那份日志里没有 ModemManager 自己的行，进没进 terse 看不出来。熄屏以后顺带试了 4 次挂起：1 次被基带的通道（IPCRTR）取消，3 次睡成（21 秒到 1 分 49 秒，叫醒的是插线和移动数据的 IPA），Wi-Fi 连着、没见断开，每次挂起前 Shell 都记 `sleep: Wi-Fi power save was off on wlan0; turned on`（§16.19）。下面这几步的测量都没做，**未上真机**）：

- 熄屏时基带少说话：Shell 熄屏、亮屏时告诉 telephonyd（`screen.set`），熄屏又没有通话时 telephonyd 让 ModemManager 进 terse（`SIGUSR1`），亮屏或来了电话时退出（`SIGUSR2`，ModemManager 重新读 SIM、信号和数据连接）。terse 关掉信号、注册状态、网络拒绝、数据系统状态和数据连接的统计这些通告；来电、短信、USSD、SIM 卡的事件照报。
- 挂起接连被取消时 Shell 退避：前 3 次照旧（醒 10 秒再试），以后隔 30 秒、1 分钟、2 分钟，再往后 2 分钟一次；每个唤醒源在一串里只记一行，这一串结束（睡成了、亮屏了）时记一行总数。电源键随时有用：不在挂起里的手机醒着，按键马上亮屏。
- 写回 `wakeup_count` 被拒（报告里不说是谁的那些）时也说出是哪个唤醒源。
- 睡着时 Wi-Fi 连着（2026-11-29，§16.17）：Shell 每次挂起前给 Wi-Fi 配 WoWLAN（触发条件 `disconnect`，从不设魔术包），内核挂起时不再断开 Wi-Fi、不再经 QMI 关固件；Wi-Fi 断了（被踢、收不到信标）才叫醒手机，醒来那一行写 `irq … WLAN_CE_2`。`/run/phone/wowlan-off` 在时不配，和以前一样（第 5 步用它比）。
- 睡着以后续 Wi-Fi 的 DHCP 租约（2026-11-29，比报告 011 的镜像新，§16.17「没做」第 3 条，[28](28-battery.md) §3）：iwd 的续租定时器不算挂起的时间；醒来时租约写了以后的时间（算上睡着的）过了租期的一半（T1），iwd 自己还没续，Shell 就让 iwd 断开、重新连上同一个网络，重新拿租约，日志一行 `wifi: the DHCP lease on wlan0 (…) was granted … ago, … of it asleep, which iwd's timer does not count; renewed by joining "…" again`。有通话、开着热点时不做，亮着屏时也不做（路由器的租约已经过了还是做）。

在手机上（USB 控制台的 SSH，§7；测试镜像，用这棵树 2026-11-28 以后构建的（Wi-Fi 的 WoWLAN：报告 011 的镜像就有；DHCP 续租：比它新的），§13.5；`T=/var/lib/kario-test`；手机插着 SIM 卡、注册上了，移动数据开着，电量 50 % 以上）：

1. 镜像和 ModemManager（插着电脑，几分钟）：
   - `grep -q 'caught SIGUSR1' /usr/sbin/ModemManager && echo patched`：打出 `patched`。没有：镜像里的 ModemManager 没打 0009 的补丁，下面照样做，记下是这种镜像（基带不会安静，只有退避）。
   - `cat /sys/bus/rpmsg/devices/*IPCRTR*/power/wakeup` 是 `enabled`（§16.12）。
   - 另开一个 SSH：`journalctl -f -o short-precise -u ModemManager -u phone-telephonyd`。按电源键熄屏，5 秒以内应该有 `caught SIGUSR1, setting modems in terse mode...`，接着几行 `terse state (…)` 和 `setting terse state (…): all done`；按电源键亮屏：`caught SIGUSR2, syncing modem state...` 和 `resume synchronization state (…): all done`，状态栏的信号几秒内是新的。telephonyd 的日志里不该有 `does not take SIGUSR1`（有：ModemManager 不接这两个信号，同上一条没打补丁）。
   - Wi-Fi 的 WoWLAN（Shell 开机时配一次，以后每次挂起前再看）：`journalctl -b -u phone-display | grep -o 'sleep: Wi-Fi.*' | tail -n 2` 应该是 `sleep: Wi-Fi phy0 stays connected while the phone sleeps (WoWLAN disconnect; no GTK rekey offload); power save on (wlan0)`，`cat /sys/class/ieee80211/phy0/device/power/wakeup` 是 `enabled`。说 `has no WoWLAN`、`WoWLAN not set (…)` 或者 `power save off`：照抄那一行（里面没有网络名），下面照做（Wi-Fi 还会每次断）。一行都没有：Shell 起来时 Wi-Fi 的驱动还没加载，第 3 步拔线熄屏后第一次试挂起时才配，第 3 步以后再看。
2. 熄屏时的来电和短信（插着电脑，terse 下不能漏）：熄屏等 10 秒（第 1 步的 terse 那几行出来了），用另一台手机打过来：照常响铃、亮屏，ModemManager 的日志在通话开始时 `caught SIGUSR2`。挂断，熄屏，10 秒后 `caught SIGUSR1`。再熄屏发一条短信过来：照常收到、亮屏（短信不让 ModemManager 退出 terse，亮屏才退出）。记下每一项成没成。
3. 甲：连着 Wi-Fi 熄屏半小时（拔着线）。连上 Wi-Fi（记下 2.4 还是 5 GHz，不写网络名）。电脑上 `$W power-start`；USB 控制台里：

   ```
   { date '+%F %T'; cat /sys/power/suspend_stats/success /sys/power/suspend_stats/fail; cat /sys/bus/rpmsg/devices/*IPCRTR*/power/wakeup_count; } > $T/loop-a.txt
   ```

   拔掉线，按电源键熄屏，屏幕朝下放 30 分钟，不碰它（记下拔线的时刻 `S`，本地时间）。30 分钟后按一下电源键：记下按下到亮屏的秒数（应该一秒以内）。插回电脑，`$W power-stop power-report collect`，然后在 USB 控制台里（`S` 换成拔线的时刻，比如 `S='2026-11-29 10:00'`；全都只数数，不拷原文）：

   ```
   { date '+%F %T'; cat /sys/power/suspend_stats/success /sys/power/suspend_stats/fail; cat /sys/bus/rpmsg/devices/*IPCRTR*/power/wakeup_count
     j() { journalctl -b --since "$S" --no-pager "$@"; }
     echo "woke after: $(j -u phone-display | grep -c 'sleep: woke after')"
     j -u phone-display | grep -o -e 'sleep: [0-9]* suspends in a row aborted.*' -e 'sleep: suspend aborted.*' -e 'sleep: .*; trying again.*' | sort | uniq -c
     echo "suspend entry: $(j -k | grep -c 'PM: suspend entry')"
     echo "early wake: $(j -k | grep -c 'early wake event detected')"
     echo "install key -110: $(j -k | grep -c 'failed to install key')"
     echo "wlan0 down: $(j -k | grep -c -e 'wlan0: deauthenticating' -e 'wlan0: disassociat')"
     echo "woke by Wi-Fi: $(j -u phone-display | grep -c 'sleep: woke after.*WLAN_CE')"
     echo "wow failed: $(j -k | grep -c -e 'failed to start wow' -e 'timed out while waiting for suspend completion' -e 'failed to suspend hif' -e 'failed to set wow wakeup')"
     echo "wow wakeup failed: $(j -k | grep -c -e 'failed to wakeup from wow' -e 'failed to resume hif' -e 'unexpected device state')"
     echo "firmware crashed: $(j -k | grep -c 'firmware crashed')"
     j -u phone-display | grep -o 'sleep: Wi-Fi.*' | sort | uniq -c
     j -u ModemManager | grep -o -e 'caught SIGUSR[12]' -e 'setting terse state.*all done' -e 'resume synchronization state.*all done' -e 'setting terse failed.*' | sort | uniq -c
     echo "telephonyd: $(j -u phone-telephonyd | grep -c 'does not take SIGUSR1')"
     j -u phone-display -o short-precise | grep -e 'power key down' -e 'screen on (key)' -e 'panel: on in' | tail -n 3
   } >> $T/loop-a.txt; cat $T/loop-a.txt
   ```

   亮屏以后看一眼状态栏：Wi-Fi 还连着、没有在重连（记下）。

4. 乙：关着 Wi-Fi 熄屏半小时：设置 › Wi-Fi 关掉，其余同第 3 步，文件换成 `$T/loop-b.txt`（`$W power-start` 重新做一遍）。做完再打开 Wi-Fi。
5. 丙：同一个镜像上和以前比（WoWLAN 关掉，连着 Wi-Fi 熄屏半小时）：USB 控制台里 `touch /run/phone/wowlan-off`，其余同第 3 步，文件换成 `$T/loop-c.txt`（`$W power-start` 重新做一遍）。做完插回电脑，`journalctl -b -u phone-display | grep -o 'sleep: Wi-Fi.*' | tail -n 1` 应该是 `… WoWLAN off (/run/phone/wowlan-off is there): it disconnects at each suspend …`；然后 `rm /run/phone/wowlan-off`（重启也没了）。不想多花半小时可以不做：甲睡成了、乙也睡成了，丙就是 2026-11-28 以前的样子。
6. 可选，断线叫醒（拔着线）：连着 Wi-Fi 熄屏，等 2 分钟（睡着了），关掉路由器（或者拔它的电），10 秒以内手机应该醒来（`woke after … WLAN_CE_2`），Shell 照常再睡；1 分钟后开回路由器，过几分钟按电源键亮屏，Wi-Fi 重新连上了（记下几秒）。插回电脑，`journalctl -b -u phone-display --since '-15 min' | grep -o -e 'sleep: woke after.*' -e 'sleep: Wi-Fi.*' | tail -n 6`（没有网络名、地址）。
7. 可选，比路由器的租期睡得久（拔着线；要能看路由器的 DHCP 客户端列表）：路由器的 DHCP 租期设成它能设的最短（比如 1 小时，记下 `L`），设置 › Wi-Fi 关掉再打开，手机拿到新的租约。插着电脑：`ip -4 addr show wlan0 | grep -o 'valid_lft [^ ]*'` 应该接近 `L`；路由器的列表里手机那一行剩下多久也记下（地址、MAC 不写）。拔线（记下时刻 `S`），熄屏放 `L` 再加半小时以上，不碰它。到时先看路由器的列表：手机那一行还在，剩下的时间大于 0，地址没变。再按电源键，插回电脑：

   ```
   { ip -4 addr show wlan0 | grep -o 'valid_lft [^ ]*'
     journalctl -b -u phone-display --since "$S" --no-pager | grep -o 'wifi: the DHCP lease.*' | sed -E 's/\([0-9.]+, /(/; s/"[^"]*"/…/'
   } > $T/lease.txt; cat $T/lease.txt
   ```
- 应该（**推断**，§16.17）：
  - 第 1、2 步：每一行都在；来电、短信一个都不漏；WoWLAN 那一行在，`power/wakeup` 是 `enabled`。
  - 甲（第 3 步）：大部分挂起睡成（`woke after` 几行，15 分钟一次的维护唤醒是 `rtc`），和乙差不多；`wlan0 down` 是 0，`install key -110` 不涨（挂起时不再删密钥），`wow failed`、`wow wakeup failed`、`firmware crashed` 是 0；`woke by Wi-Fi` 半小时几次以内（断线叫醒：接入点换组密钥踢下线、信号弱丢了信标）；亮屏时 Wi-Fi 还连着；电源键一按就亮。`wow failed` 不是 0、`wlan0 down` 和挂起次数差不多：固件不肯进 WoW，驱动退回断开，和丙一样（每次多等 3 秒），记下，§16.17 的「看量出来的定下一步」。
  - 乙（第 4 步）：大部分挂起睡成（`woke after` 几行，其中 15 分钟一次的维护唤醒是 `rtc`），基带取消的一个小时只有几次，`suspend_stats` 的 `success` 涨了、`fail` 涨得少；`install key -110` 是 0。
  - 丙（第 5 步）：和 2026-11-28 推断的一样：很可能睡不成（Wi-Fi 挂起时自己关固件，它的回复取消了这次挂起），但半小时里 Shell 只试 20 次左右；每个唤醒源一行 `sleep: suspend aborted by a wake-up event (…)`，一行 `3 suspends in a row aborted; trying again in 30s, …`，亮屏以后一行 `N suspends in a row aborted over 30m… (…: n; …)`；`install key -110` 和 `wlan0 down` 大约和试的次数一样多。
  - 第 6 步：关路由器 10 秒内醒一次（`WLAN_CE_2`），开回以后亮屏时连上；没醒（下一次是 `rtc`）：`disconnect` 没起作用，记下。
  - 第 7 步：睡着的每 `L/2` 左右一行 `renewed by joining … again`（过了 `L/2` 以后的第一次维护唤醒，最多晚 15 分钟）；路由器的列表里租约一直有剩，地址不变；`valid_lft` 是最后一次续租以后剩下的。单看 `valid_lft` 看不出毛病：内核也只在醒着时老化它，以前它一直接近 `L`，路由器的列表里却早到期了。有 `not renewed now (…)`：记下括号里的；`failed (…)`：照抄那一行。
  - 乙还是每次都被基带取消：基带在 terse 下还在说话，或者是别的（§16.17「其他可能」）。这时插着电脑、熄屏，`mmcli -G DEBUG`，等 5 分钟，`journalctl -u ModemManager --since '5 min ago' | grep -A10 'received generic indication' | grep -e 'service *=' -e 'message *=' | sort | uniq -c`（只有服务名和消息名，没有号码），`mmcli -G INFO` 改回来，交上来。
- 记到：本节的「**未上真机**」；§16.17 的表一行一次（甲、乙、有的话丙）：Wi-Fi 是哪个频段、`woke after` 几次（其中 Wi-Fi 叫醒几次）、取消几次（其中基带几次）、`wlan0 down` 几次、`install key -110` 几次、`wow failed` 几次、按下电源键到亮屏的秒数、`power-report.txt` 里挂起的占比、掉了多少电、「What woke the phone」里 `WLAN_CE_2` 的那一行、`Network` 一节 `wlan0` 的 `down over a suspend`；第 1 步 WoWLAN 那一行不对、第 6 步没醒：照抄 Shell 的那一行；第 2 步漏了来电或短信：马上交给机主，附 ModemManager 那段日志（删掉号码）。
- 不要：插着电脑量（`phone-bringup-awake` 持着唤醒锁，手机不睡，§16.10）；把 `failed to install key` 那几行原样抄进报告（里面有路由器的 MAC 地址），网络名称、号码也不写；中途按手机的键（按一下就亮屏，这一串就断了）。

### 14.29 网页打不开：浏览器打不开 bing.com（机主；报告 011 上起了网页进程，打开网页**未验证**）

机主：浏览器里输入 `bing.com` 打不开。浏览器把它补成 `https://bing.com`，问题在下面。查到的（2026-11-28，读代码、kas 配置和最近一次 6T 构建的软件包清单，**未在真机上核对**）：

- 那时 6T 的镜像里根本没有网页视图：`yocto/kas/phone-fajita.yml` 只包含 `phone-qemuarm64.yml`，WPE WebKit 和 phone-webview 只在 QEMU 的 `web.yml` 里。那时最近一次 6T 构建的清单（1256 个包）里没有 `wpewebkit`、`libsoup`、`glib-networking`、`phone-webview`；QEMU 网页镜像的清单没留下，是和 `web.yml` 装的包对的。Shell 找不到 `phone-webview`，以前页面一直是「正在打开网页…」，浏览器的标题停在「载入中 · bing.com」，Shell 的日志每画一帧写一行 `web view …: no web view on this device`。
- 网页进程的网络（读代码）：网页进程用应用自己的 uid（`<应用>/web`），在主机的网络命名空间里，Landlock 只挡它监听 TCP 端口；`/etc/resolv.conf` 指向 systemd-resolved 的 `127.0.0.53`，网页进程读得到，按应用的防火墙放行本机地址。Wi-Fi 和移动数据都一样，只有应用在 设置 › 流量 里是「只用 Wi-Fi」（或流量用完了被挡）时，用移动数据连接被拒（`EPERM`）。自测的网页用例都开 `http://127.0.0.1`，从没走过 DNS 和 https。
- https 的根证书：libsoup 3 经 glib-networking（GnuTLS）验证书，读 `/etc/ssl/certs/ca-certificates.crt`；以前 glib-networking 和 ca-certificates 只是推荐（RRECOMMENDS），不一定装上。6T 的 RTC 只能读（§11.2），不联网开机时钟是 1970（§8 的表「时钟」一行），这时每个网站的证书都「还没生效」。
- 打不开时：Shell 起不了网页进程时什么都不说；phone-webview 的错误页只有「打不开这个网页」和 WebKit 的英文原话，浏览器不知道打开失败，标题还是「载入中」，还把失败的网址记进最近访问。

现在（开发机上用容器里的网页视图跑过自测的 `chat` 部分，WPE WebKit 2.48.3，新用例「浏览器：打不开的网页」和别的网页用例都过，拒绝连接的错误码在那里是对得上的，[13](13-prototype.md) §5。带网页视图的 6T 镜像 2026-11-29 构建、刷进了手机（img-011，§4）：报告 011 上 Shell 起了网页进程（`web process for com.phone.browser: pid … (memory 512 MB)`），打开 `https://bing.com`；那时时钟还在 2026-03-13（§14.10「时钟」），证书多半「还没生效」，页面怎样报告里没写，`webview.log` 没取回来，**未验证**）：

- 镜像：SKU 有了 `web`（默认 `false`）和 `web_gpu`（默认跟着板子的 `gpu`），`tools/sku.py` 按 `web = true` 让生成的 kas 覆盖包含新的 `yocto/kas/webview.yml`（只有网页视图本身；`web.yml` 包含它，另加 QEMU 要的 cog、python3、更大的根文件系统和内存）。`oneplus-fajita-t9` 写了 `web = true`、`web_gpu = false`（网页在 CPU 上画；GPU 的网页路径在 6T 上没试过，[42](42-gpu-rendering.md)）。phone-webview 的配方直接依赖 glib-networking 和 ca-certificates。meta-webkit 钉在 QEMU 网页镜像用的提交（§4、§10）。
- Shell：网页进程起不来时页面写原因（「这台手机的系统没有网页视图：打不开网页」，或「网页视图启动不了：…」），日志一次一行 `web process for <应用>: not started: …`，一分钟以后再试，按刷新马上再试；应用收到一次带原因的网页事件（`WebState` 的 `error`）。
- phone-webview：打不开时错误页写可能的原因：没有网络、找不到网站的地址（DNS 答这个名字不存在）、手机查不了网站的地址（问不到 DNS；2026-12-09 起和上一种分开说，见本节末尾）、网站拒绝了连接、没有及时响应、这个应用不能使用当前网络（「只用 Wi-Fi」）、系统无法建立 https 连接（没有 glib-networking）；证书的错误分开说日期不符（先查日期和时间）、不是信任的机构签发、属于另一个网站。原因经状态消息的 `error` 交给应用。`webview.log` 每次失败一行：`phone-webview: <网址>: <WebKit 的原话> (<错误域> <错误码>)`，证书错误另有一行 `certificate errors 0x…`。
- 浏览器：打开失败时标题是「打不开 · <网站>」，不记进最近访问。
- WebKit 不让连的端口（比如 9）它直接丢掉，不报错，页面停在空白：**未处理**（网址里很少写端口）。

报告 011（2026-11-29，img-011）：网络是通的（同一时刻 `wget`、`resolvectl query bing.com` 都对），页面画不出来是因为 phone-webview 不收这个视图，`webview.log` 里每次一行 `phone-webview: bad view 1 (1026x1892 at 4.50)`。6T 的界面缩放是 4.5（1080 像素 ÷ 240 个逻辑像素），那时 phone-webview 只收边长不超过 1920 像素、缩放不超过 4 的视图，每个视图都被丢掉，Shell 不知道，页面一直是「正在打开网页…」；QEMU 的缩放是 2，自测从没碰到。改了（2026-11-30，单元测试 ✓，旧代码失败；**未上真机**）：

- 视图的边界是一组常量：`webview/bounds.h` 的 `VIEW_SIDE_*`、`VIEW_SCALE_*` 和 Shell 的 `webSideMin`/`webSideMax`、`webScaleMin`/`webScaleMax` 同值：边长 64–4096 像素，缩放 1–8（`tools/sku.py` 和 `shell.ScaleOK` 收的缩放）；`tools/sku.py` 不收边长超过 4096 像素的整机面板（`PANEL_MAX`），Shell 读 `sku.json` 时也不收。`TestWebViewBounds` 比对这三处，并对每个 SKU（本仓库的和旁边 kario-internal 的）按 Shell 的 `webSize` 算出网页视图，交给 `bounds.h` 自己的检查（`webview/bounds_test.c`，测试里用 cc 编）：`oneplus-fajita-t9` 是 1026×1892、4.5，`oneplus-enchilada-t9` 1026×1832，`xiaomi-mido-t9` 1026×1632，都在里面；按旧的边界这三个失败。
- phone-webview 不收一个视图时，除了 `webview.log` 那一行，还回给 Shell 一条 `refused`；Shell 发之前也按同一组边界核对，超出的不发。两种情况页面都写「网页视图画不了这个屏幕尺寸的网页（1026×1892，缩放 4.5）」，应用收到带这句话的网页事件（浏览器的标题是「打不开 · <网站>」），Shell 的日志一行 `web view <应用>/<界面>/<节点>: refused at 1026x1892, scale 4.5`（`TestWebViewRefusedSaysWhy`）。
- 复查（带这个改动的镜像，做下面第 4 步时）：打开 `bing.com` 以后 `grep 'bad view' /run/phone/webview.log` 和 `grep refused /run/phone/shell.log` 都没有输出；页面画出来了（Bing 的首页，或第 4 步那样写着原因的错误页），不是一直「正在打开网页…」。还看到「网页视图画不了这个屏幕尺寸的网页」时拍下页面，连同 `webview.log` 的 `bad view` 那行、`shell.log` 的 `refused` 那行交给机主。

在手机上（USB 控制台的 SSH，§7；用报告 011 的镜像或更新的，§4 那样带网页视图。没带网页视图的镜像第 4 步照样做，记下是这种镜像）：

0. 电脑上（`W` 照 §13.5）：`$W push web-check`，再在第 4、6 步以后各跑一次 `$W web-check`，最后 `$W collect`。哪一步不对，先把 `web-check-*.txt` 发回来：只看它就分得清是时钟、DNS、https、页面大小还是网页进程自己（它读什么、看哪几行：见本节末尾）。
1. 镜像里有网页视图：`ls -l /usr/lib/phone/bin/phone-webview /usr/lib/libWPEWebKit-* /usr/lib/gio/modules/libgiognutls.so /etc/ssl/certs/ca-certificates.crt`，四样都在。记下时间：`date '+%F %T'`。
2. 时钟：`timedatectl`。`System clock synchronized: no`、日期不对时先连上 Wi-Fi，等它变成 `yes`（几分钟以内）。
3. 只开 Wi-Fi（关掉移动数据）：`resolvectl query bing.com` 列出地址；`openssl s_client -connect bing.com:443 -servername bing.com -CAfile /etc/ssl/certs/ca-certificates.crt -brief </dev/null` 里有 `Verification: OK`。这两样在沙箱外面，查的是系统的 DNS 和根证书。
4. 打开浏览器，输入 `bing.com`，确认。应该：30 秒以内出 Bing 的首页，标题是网页的标题；记下秒数。打不开：标题是「打不开 · bing.com」，页面写「打不开这个网页」和一句原因，原样记下（拍照）。
5. 浏览器里输入 `http://127.0.0.1:2/`：应该是「打不开 · 127.0.0.1:2」和「网站拒绝了连接。」（核对 WebKit 交出来的错误码在真机上也对得上）。
6. 只用移动数据：关掉 Wi-Fi，打开移动数据（插着能上网的卡），状态栏有移动网络的标志。设置 › 流量 里浏览器不是「只用 Wi-Fi」。重复第 3、4 步。再把浏览器改成「只用 Wi-Fi」，刷新：应该是「这个应用不能使用当前网络：请检查它的移动数据设置。」；改回来。
7. 取日志：`grep -e 'web process' -e 'web view' /run/phone/shell.log > /tmp/web-shell.log`；`cp /run/phone/webview.log /tmp/webview.log`；`journalctl -b -u systemd-resolved --since "<第 1 步的时间>" --no-pager > /tmp/resolved.log`。`webview.log` 里有打开过的网址，发出来之前删掉和这次测试无关的。
- 应该：Wi-Fi 和移动数据上都打得开 bing.com；打不开时页面写着原因，标题是「打不开」，不是一直空白或「载入中」；Shell 的日志里没有一帧一行的同一句话。
- 记到：本节的「**未上真机**」；§8 的表加一行网页；第 4 步的秒数、两种网络各自的结果；打不开时的原因原话和 `webview.log` 里那一行（错误域、错误码）交给机主。镜像放不进 `system_a`（§15.1）、构建失败的话日志交给机主。
- 不要：测试时登录任何账号；发出带别的网址、Cookie 的日志；为了测试把浏览器之外的应用改成「只用 Wi-Fi」。

分清剩下几种原因靠的是什么（2026-11-30；**未上真机**）。开发机上用容器里的 phone-webview（WPE WebKit 2.48.3）照 6T 的 1026×1892、缩放 4.5 开页面：旧的边界下它只写 `bad view` 那一行，60 秒什么都不回；有了 `bounds.h` 它交出画面和第一帧（1026×1890）。

- 页面开了 20 秒 phone-webview 一句话没回（卡住、崩了），页面写「网页视图 20 秒没有回应：日志在 /run/phone/webview.log」，Shell 的日志一行 `web view …: no answer from phone-webview in 20s; … ends: …`，带上 `webview.log` 最后几行。按刷新重新开，拒开的页面也一样。
- `webview.log`：每起一次网页进程先有一行 `== <时间> <应用>: <命令>`；phone-webview 起来写 `WPE WebKit <版本>, pages drawn on the CPU (composed by Mesa's software rasterizer), memory limit … MB`，每开一个页面 `view N: <宽>x<高> at <缩放>`，然后 `first frame`、`load finished`；证书错误那一行带证书的有效期和手机的日期（错误页灰色的一行也有）；网页进程退出写原因（`it crashed`、`it went over its memory limit`），一分钟里第三次还有一行 `not reloaded: the web process ended 3 times within a minute`。
- 时钟照样要紧：报告 011 打开 bing.com 时（15:37）时钟还在 2026-03-13，Wi-Fi 也还没连上（15:38 才连上）。现在这种页面写「网站的证书和手机的日期对不上：请检查日期和时间。」，下面一行是两个日期。开机对时另见 §14.10「时钟」。
- `$W web-check`（第 0 步；只读）写进 `results/<这次>/web-check-<时间>.txt`：时钟（`timedatectl` 的 `NTPSynchronized`、timesyncd 最后几行）、网络和 DNS（`ip`、`resolv.conf`、`resolvectl query www.bing.com`）、沙箱外到 `www.bing.com:443` 的 https（`openssl s_client`，没有 openssl 就写没有）和证书的有效期、网页视图的文件（phone-webview、WPE、WPEBackend-fdo、libwpe、根证书和张数、gio 模块、WebKit 的进程、Mesa、字体）、Shell 日志里网页、内核和流量的行、`webview.log` 的最后 80 行。别的网站：`KARIO_WEB_SITE=<网站>` 写进套件的 `phone.env`。

报告 016（img-016，带 paint-gpu）：网络是通的（`wget http://www.baidu.com`），浏览器还是打不开网页，`webview.log` 里是：

```
libEGL warning: egl: failed to create dri2 screen
phone-webview: view 2: the web process ended: it crashed (0)
MESA: error: ZINK: failed to load libvulkan.so.1
```

查到的（2026-12-01，读代码，在开发机的容器里重现；**未上真机**）：

- 网页进程在沙箱里有的：网页 uid、新的挂载 / PID / IPC / UTS 命名空间、seccomp（拒掉的系统调用返回 `EPERM`）、rlimit（一个 uid 256 个进程和线程、一个进程 1024 个文件），Landlock（6T 的内核有，ABI 9）只放行代码目录（读、执行）、`/etc` 和 `/proc`（读）、自己的数据目录（读写）和 `/dev` 的 null、zero、random、urandom；没有 `/dev/dri`（SKU 的 `web_gpu = false`，开了也只放行渲染节点）、`/sys`、`/dev/shm`、`/run`。cgroup 给整棵网页进程树（视图、网页进程、网络进程）512 MB（2 GB 的内存档），WebKit 被告知 307 MB。
- 6T 的 Mesa（oe-core 的 Mesa 26 加我们的选项）：softpipe、freedreno、virgl、zink，EGL 默认在 Wayland 平台；没有 LLVM（所以没有 llvmpipe），镜像里没有 Vulkan 加载器，Mesa 26 默认不带 EGL_WL_bind_wayland_display。
- 那两行 EGL 的日志：WPEBackend-fdo 的共享内存合成器不告诉网页进程任何设备（没有 wl_drm、linux-dmabuf），Mesa 的 `eglInitialize` 先试硬件（没有设备），再试 Zink（要 `libvulkan.so.1`：「ZINK: failed to load libvulkan.so.1」「failed to create dri2 screen」），最后落到 softpipe，初始化成功。开发机上的容器（`webview/sandbox.Containerfile`：Mesa 26.0.5 照 6T 的选项编，只少了 freedreno）里按 Shell 的沙箱、不给 GPU 起 phone-webview，一字不差地出这两行，网页进程没崩，本机 https 页面照样画出来。所以它们不是崩溃的原因；报告里 ZINK 那行在崩溃之后，是重新起的网页进程打的。
- softpipe 很慢：6T 的 1026×1892 在开发机的一个核上约 0.8 秒一帧（Debian 的 llvmpipe 几十毫秒），真机的核更慢，页面会长时间停在第一帧（白的）。
- 内存：同一个容器里开真的网站（1026×1892、缩放 4.5），网页进程自己的匿名内存峰值 bing.com 约 750–830 MB、baidu.com 约 690 MB；456×512、缩放 2 时也有 455–665 MB。6T 上整棵树只有 512 MB，超了内核在 cgroup 里杀掉网页进程（SIGKILL），WebKit 报的正是「it crashed (0)」，不是「it went over its memory limit」（那是 WebKit 自己按 307 MB 结束的）。开发机的内存比 6T 大得多，WebKit 按物理内存定缓存，这些数偏大；这是现在最可能的原因，**未上真机**。
- 容器里 baidu.com 在 1026×1892 下有两次网页进程真的崩了（没有内存上限，内核日志里也没有段错误），再开没崩；原因**未查明**。
- 旧代码崩溃以后：重载两次，第三次换成「这个网页多次崩溃」的说明页，可说明页也要网页进程来画，起不来的网页进程就一直崩、一直重载；没提交就崩溃的页面，WebKit 的重新加载只起一个空白页。两种情况页面都是白的或停在死掉的页面上，没有一句话。

改了（2026-12-01；`make web-sandbox-test` ✓，`TestWebCrashShowsWhy` ✓，旧代码都失败；**未上真机**）：

- 不给 GPU 时 phone-webview 明确要 Mesa 的软件光栅器（`LIBGL_ALWAYS_SOFTWARE`），不再先试硬件和 Zink：`webview.log` 里没有了 ZINK、dri2 那两行，第一行写 `composed by Mesa's software rasterizer`（[14](14-tui-route-and-app-framework.md) §5）。
- 网页进程崩溃时页面的位置写原因，不留白屏或死掉的页面：「这个网页崩溃了：正在重新加载…」，一分钟里第三次停下，写「这个网页多次崩溃：已停止重新加载。」，按刷新再试；没提交就崩溃的页面按它的地址重新打开，地址还在地址栏里。
- 没改：llvmpipe（镜像要带 libLLVM，比 Mesa 别的部分大几倍，`phone-qemuarm64.yml`，机主定）；网页进程用 GPU（要 WPEBackend-fdo 的 EGL 导出，**未实现**）；内存上限按屏幕的像素调（等下面第 4、5 步的数）。

复查（带这个改动的镜像，在上面第 0–7 步之外；**未上真机**）：

1. 记下时间：`date '+%F %T'`。打开浏览器，输入 `bing.com`，确认，等 60 秒：记下页面出来用了几秒，或页面上写的话（拍照）。
2. 地址栏输入 `baidu.com`，确认，等 60 秒，同样记下。
3. `grep -c -e ZINK -e 'dri2 screen' /run/phone/webview.log` 是 0；`grep 'drawn on the' /run/phone/webview.log` 写着 `composed by Mesa's software rasterizer`。
4. 网页进程结束了几次、为什么：`grep -e 'web process ended' -e 'not reloaded' /run/phone/webview.log`；内核有没有因为内存杀它：`dmesg | grep -i -e 'out of memory' -e oom-kill -e 'Killed process'`；网页进程那一组：`g=$(find /sys/fs/cgroup -type d -name 'com.phone.browser.web' | head -1); cat $g/memory.events $g/memory.peak`，记下 `oom_kill` 和峰值。
5. 页面开着时：`for p in $(pidof WPEWebProcess WPENetworkProcess phone-webview); do grep -e Name -e RssAnon /proc/$p/status; done`，记下各自的 `RssAnon`。
- 应该：bing.com、baidu.com 都画出来（可能要十几秒）；网页进程崩了的话页面写「这个网页崩溃了：正在重新加载…」或「这个网页多次崩溃：已停止重新加载。」，不是白屏。
- 记到：本节的「**未上真机**」；第 1、2 步的秒数和页面；第 4 步的 `oom_kill`、dmesg 那几行和峰值、第 5 步的 RSS 交给机主（定内存上限、要不要 llvmpipe）。

报告 017（img-017，`0c92e0e`）：bing.com 还是打不开。`webview.log` 里软件光栅器那一行对了（没有 ZINK、dri2 了），可网页进程在任何页面提交以前崩了三次（`the web process ended: it crashed (0)`），第三次以后 `not reloaded`。没有 core（沙箱把 `RLIMIT_CORE` 设成 0），内核里没有 segfault，`com.phone.browser.web` 峰值 206 MB，没到 512 MB 的上限。

查到的（2026-12-03，QEMU；**未上真机**）：

- 那时没有一项测试跑过镜像自己的网页栈：设备自测的网页用例在默认镜像里都跳过，开发机的两项用 Debian 容器里的 WPE 和 Mesa。现在有 `make yocto-web-test`（[40](40-testing.md) §15）。
- 在 QEMU 里跑 017 自己的二进制：发给测试者的 017 的根文件系统（`to-honor-017.tgz` 里的那份；只换了沙箱启动器的外壳和 gui-console，跳过开机向导），QEMU 的内核（linux-yocto 6.18），或者 017 自己的内核（boot 镜像里的 linux-sdm845 7.1-rc1，在 virt 机器上起得来，Landlock 开着），8 个 Armv8.2 核（`-cpu cortex-a76`），2 GB 或 6 GB 内存，virtio-gpu 1080×2340（网页视图和 6T 上一样是 1026×1892、缩放 4.5）。浏览器在沙箱里（网页 uid、命名空间、Landlock、seccomp，和手机上一样）打开本机的文章（phone-chatsrv 的 `/article`）、真的 bing.com 和 baidu.com（经构建机的代理，网页进程认 `https_proxy`）：网页进程一次都没崩。文章约 2 分钟画出来，baidu 约 6 分钟（TCG 慢），bing 6 分钟里页面一直是白的；017 的内核上本机的文章也画出来了。
- 所以 017 的崩溃不是这些二进制本身，也不是 017 的内核本身。剩下的只有手机自己有的：硬件（Kryo 385 的核：JIT 出来的代码、原子操作、缓存；Adreno 和它的 DRM 设备节点），和真机的速度（模拟器慢二三十倍，竞争条件在模拟器里不一定出现）。要手机上的数：下面的步骤留 core，一层一层去掉看崩溃跟着谁走。
改了（2026-12-03；单元测试 ✓，QEMU 的设备测试 [40](40-testing.md) §15；**未上真机**）：

- 每次网页进程结束，Shell 的日志写这一组网页进程的内存峰值和上限、OOM 次数、任务数的峰值和上限、被拒的 fork，和内核最后几行提到 WebKit 的进程或 Landlock 的：`web view …: its web process ended; in place of the page: <页面上的话> (memory peak … of …, oom …, oom_kill …; tasks peak … of …, forks refused …; kernel: …)`。不用 core 就分得出内存、任务数还是一个致命信号。
- 调试运行（[17](17-app-sandbox.md) §2.1）：`PHONE_WEBVIEW_DEBUG` 放进 Shell 的环境以后，Shell 起的网页进程可以留 core（应用的网页数据目录里的 `core.<pid>`），可以一次去掉一层（seccomp、Landlock、命名空间、uid），可以给 WebKit 和 Mesa 加变量（`JSC_useJIT=false`）。平时没有这个变量，什么都不变。
- 测试者的工具（`tools/phone-chroot`）：`$W web-debug=<词>` 把它放进 systemd 的环境、重启 Shell 的服务，`$W web-debug=off` 拿掉；`$W web-check` 多写调试运行、网页那一组的计数、内核关于 WebKit 的行，有 core 时把最新的一个 gzip 进结果目录。
- 不要网络的网页：phone-chatsrv（6T 上也在跑）给 `http://127.0.0.1:8791/web-test/`（一块 `#e91e63` 的粉色横条和一个链接）、`/web-test/form/`（文本框、下拉框、勾选框、按钮、四个色块的图）。打得开它、打不开 bing.com，是网络或网站的事；它也打不开，是网页视图自己的事。
- 页面上的话：网页进程一分钟里崩三次以后，页面的位置写「这个网页多次崩溃：已停止重新加载。」，Shell 的日志有同一句（QEMU 的 `crash` 项查这两样，[40](40-testing.md) §15）。

定位崩溃的步骤（原来计划给 018；报告 017b 照第 1–5 步留下了 core，见下面；整机，USB 控制台的 SSH，§7；`W` 照 §13.5；先做本节前面第 0–7 步里的第 1–3 步）：

1. `$W push`，再 `$W web-check`（这时还没打开网页）。记下时间：`date '+%F %T'`。
2. 本机的网页：浏览器的地址栏打 `http://127.0.0.1:8791/web-test/`（键盘上的数字要长按，短按是字母），确认。应该：30 秒以内一块粉色的横条、标题「Kario web test」、链接「Form and image」；方向键到链接、OK：四个色块的图和一个表单。拍照，记下秒数。
3. bing.com、baidu.com：照上面「复查」的第 1、2 步，各等 60 秒，拍照。
4. `$W web-check`。在 `web-check-<时间>.txt` 的「the Shell's log」一段里找 `its web process ended`，括号里的数是这样读的：
   - `oom_kill` 不是 0，或 `memory peak` 到了上限：内核在这一组里按内存杀的。
   - `forks refused` 不是 0，或 `tasks peak` 到了上限：线程和进程数到了上限。
   - `kernel:` 后面有 `unhandled exception` 或 `fatal signal N`：网页进程自己崩的，N 是信号：11 段错误，4 非法指令，5 断点（WebKit 的 `RELEASE_ASSERT` 在 ARM64 上是 BRK），6 abort，7 总线错误。
   - `landlock` 和 `denied`：Landlock 挡了什么，那一行写着路径（内核的审计开着时才有）。
   - 括号里都是 0、没有 `kernel:`：上面都不是，看第 5、6 步。
5. 留 core：`$W web-debug=core`（Shell 重启，回到待机，十几秒），再做第 2 步，等它崩完三次（页面写「这个网页多次崩溃：已停止重新加载。」，拍照）；`$W web-check`：结果目录里有 `web-core-core.<pid>.gz`。只开本机网页时留的 core 里没有别的网站的东西。
6. 一层一层去掉（每一行：`$W web-debug=<词>`，再做第 2 步，记下画出来没有、`grep -c 'the web process ended' /run/phone/webview.log` 比上一行多了几个）：
   - `core,noseccomp`（没有 seccomp）
   - `core,nolandlock`（没有 Landlock）
   - `core,nons`（没有自己的命名空间）
   - `core,nouid`（用 root，也就没有一个 uid 256 个进程和线程的上限）
   - `core,JSC_useJIT=false`（JavaScript 不编译成机器码）
   - `core,gl-hw`（Mesa 先试硬件）
   - `core,gpu-paint`（WebKit 用 GL 画）
   哪一行以后不崩了，就是那一层或那个库。
7. 恢复：`$W web-debug=off`，`$W web-check`（第一行写 `none`），`$W collect`。
- 应该：第 2 步的本机网页画出来；崩溃时页面写着上面那句，不是白的。
- 记到：本节的「**未上真机**」；第 2、3 步的照片和秒数；第 4 步括号里的数；第 6 步的表；第 5 步的 core（gz，连同 `web-check-*.txt`）交给机主，只交给机主（core 是那个进程的内存）。
- 不要：开着调试运行日常使用手机（第 7 步以后再用）；在调试运行里登录账号、打开别的网站。

报告 017b（img-017b，`ee144f2`）：定位了。网页进程死于 SIGILL（非法指令，`si_code=1`），PC 在 `/usr/lib/libfontconfig.so.1.16.0+0x12068`，那里是 `udot v31.4s, v29.16b, v27.16b`：Armv8.2 可选的点积指令（DOTPROD）。6T 的 `/proc/cpuinfo` 的 Features 是 `fp asimd evtstrm aes pmull sha1 sha2 crc32 atomics fphp asimdhp cpuid asimdrdm lrcpc dcpop`，没有 `asimddp`（CPU part `0x803`，Kryo 385）。镜像的 `kernel.core_pattern` 是 `|/bin/false`，core 是测试者临时改成写文件才留下的。

查到的（2026-12-08，读 017b 的根文件系统和构建配置，用 Yocto 自己的 GCC 15.3 重编；**未上真机**）：

- 6T 的机器（kario-bsp 的 `oneplus-fajita.conf`）用 oe-core 的 `cortexa75-cortexa55` 调优，编译参数是 `-mcpu=cortex-a75.cortex-a55`。Arm 的 Cortex-A75、A55 有点积指令，GCC 就拿它做自动向量化：fontconfig 的 `FcCharSetIntersectCount`、`FcCharSetSubtractCount` 数字符集里有几位是 1，`cnt` 数每个字节，再用 `udot` 乘一个全 1 的向量把字节加起来。高通从 A75、A55 改出来的 Kryo 385 没有点积指令。用 Yocto 的 GCC 15.3 照 fontconfig 2.17.1 的 `-O2` 重编 `fccharset.c`：`-mcpu=cortex-a75.cortex-a55` 编出 4 条 `udot`（和 017b 的 libfontconfig 一样的两个函数、一样的寄存器），加 `+nodotprod` 编出 0 条（换成 `uaddlp`、`uadalp`）。
- 不只 fontconfig：017b 的根文件系统（1686 个 ELF，242 MB 代码）里编译器生成的点积指令还在 libavutil（23 条）、libavfilter（1 条）、libgcrypt（2 条 `sdot`）、liborc（1 条）里，哪个先走到那段代码就先崩。网页进程一起来就经 fontconfig 配字体，所以浏览器最先死。
- QEMU 上为什么不崩：`make yocto-web-test` 的 `-cpu cortex-a76` 有点积指令，QEMU 照常执行；上面「查到的（2026-12-03）」在 QEMU 里跑 017 自己的二进制也是这样。[40](40-testing.md) §15 写着 Kryo 385「有点积」，是错的。
- 为什么没有 core：镜像的 systemd 编的时候没有 systemd-coredump，开机就把 `kernel.core_pattern` 设成 `|/bin/false`（管道给 `false`，什么都不留）；`web-debug=core` 只放开了 `RLIMIT_CORE`。

改了（2026-12-08；单元测试 ✓，旧代码失败；017b 的根文件系统上检查失败 ✓；用新调优编的 fontconfig 过了检查，只装它和 busybox 的镜像在构建机上的 `do_image_qa` 里过了检查（2 秒）；QEMU 的 `kryo385` 编出来了，**未在 QEMU 里跑**；新调优的整个镜像**未构建**、**未上真机**）：

- 6T 的调优：kario 的 `yocto/meta-phone/conf/machine/include/tune-kryo385.inc`（`kryo385`：`-mcpu=cortex-a75.cortex-a55+nodotprod`，clang 是 `cortex-a55+nodotprod`；包的架构是它自己的 `kryo385`，不会拿 `cortexa75-cortexa55` 编的包来装）。6T 的机器改用它要改 kario-bsp：补丁在协调者那里（`.verify/archive/kario-bsp-pending/6tnodotprod/`），打进 kario-bsp、kario 的 `phone-fajita.yml` 钉上新提交以后的镜像（计划 018）才有。Rust（LLVM 的 generic）和 Go（GOARM64 v8.0）不按调优选 CPU 特性，不用改。见 [24](24-sku-framework.md) §2、[42](42-gpu-rendering.md) §5。
- 每个镜像构建时查 CPU：板子文件写 CPU 的特性（6T 的 `[cpu] features` 就是上面那行 Features），`phone-cpucheck.bbclass` 在 `do_image_qa` 里用交叉编译的 objdump 反汇编镜像里每个程序和库，用了板子没有的扩展（点积、SVE、BF16、I8MM、SHA3、SM3、SM4 等，[24](24-sku-framework.md) §2）就让构建失败，列出文件和前几条指令。017b 的根文件系统：失败，就是上面那五个库；6T 的镜像查一遍约一分钟。
- QEMU：`make yocto-web-test` 的 CPU 换成 `kryo385`（给 QEMU 加的型号：QEMU 的 cortex-a55 去掉点积和 SSBS，[40](40-testing.md) §15），这种指令在模拟器上也是非法指令；镜像也照 6T 的特性检查。
- `web-debug=core` 留得下 core 了：开关（`$W web-debug=<词>`，`tools/phone-chroot`，root 跑，和以前一样）的词里有 `core` 时，把 `kernel.core_pattern` 设成 `/var/lib/phone/web/com.phone.browser/core.%e.%p`（浏览器的网页数据目录，`web-check` 从这里取最新的一个），原来的值存在 `/run/kario-test/core_pattern`；不带 `core` 的词或 `off` 把原来的值放回去（重启也回到 `|/bin/false`）。开关打的那一行和 `web-check` 都写出当时的 `core pattern`。别的应用的网页进程在沙箱里只进得了自己的目录，留不下 core。

回复 018 的 §4.1：浏览器打开 bing.com 和本机的测试页（整机，USB 控制台的 SSH，§7；`W` 照 §13.5）：

1. 镜像：`head -1 /usr/share/phone/source.txt` 记下；`grep -m1 Features /proc/cpuinfo` 整行记下（6T 上没有 `asimddp`）。
2. `$W push`，再 `$W web-check`（这时还没打开网页）。记下时间：`date '+%F %T'`。
3. 本机的网页：浏览器的地址栏打 `http://127.0.0.1:8791/web-test/`（键盘上的数字要长按），确认。应该：30 秒以内一块粉色的横条、标题「Kario web test」、链接「Form and image」；方向键到链接、OK：四个色块的图和一个表单。拍照，记下秒数。
4. bing.com：地址栏输入 `bing.com`，确认，等 60 秒。应该：Bing 的首页画出来（CPU 上的软件光栅器慢，可能要十几秒）。拍照，记下秒数。`baidu.com` 照样做一遍。
5. `$W web-check`：「the Shell's log」一段里不该有 `its web process ended`。有的话照上面「定位崩溃的步骤」第 4 步读括号里的数；`kernel:` 后面是 `fatal signal 4`（非法指令）就是镜像里还有板子没有的指令，记下那几行。
6. 只在第 3、4 步还崩的时候：`$W web-debug=core`，`cat /proc/sys/kernel/core_pattern` 应该是 `/var/lib/phone/web/com.phone.browser/core.%e.%p`；再做第 3 步，等它崩完三次；`$W web-check` 的结果目录里有 `web-core-core.WPEWebProcess.<pid>.gz`。然后 `$W web-debug=off`，`cat /proc/sys/kernel/core_pattern` 回到 `|/bin/false`。
7. `$W collect`。
- 应该：本机的网页、bing.com 和 baidu.com 都画出来，`webview.log` 里没有 `it crashed`。
- 记到：本节的「**未上真机**」；第 1 步的两行；第 3、4 步的照片和秒数；第 5 步有没有 `its web process ended`；第 6 步的 core（gz，连同 `web-check-*.txt`）只交给机主。

沙箱里的 DNS 和 https：按名字打开网站，打不开时说清楚是哪一种（2026-12-09；GitHub 的运行器上 `make web-sandbox-test` ✓（内核的 Landlock ABI 8），旧的 `view.c` 和去掉放行解析器目录的那一条都失败；**未上真机**）：

- 以前：设备自测和开发机的测试只开 `http://127.0.0.1` 和 `https://127.0.0.1`（本节开头「查到的」），`make web-sandbox-test` 的容器没有网络（`--network none`）：网页进程在沙箱里从没按名字查过地址，也没碰到过坏证书。打不开时的那几句原因（上面「现在」的 phone-webview 一条）只在代码里。
- `TestWebSandboxNames`（`shell/websandbox_test.go`，`make web-sandbox-test` 跑）：容器里照镜像摆解析器的文件（`phone-qemuarm64.yml` 的 `RESOLV_CONF = "stub-resolv"`：`/etc/resolv.conf` → `resolv-conf.systemd` → `/run/systemd/resolve/stub-resolv.conf`，写着 `nameserver 127.0.0.53`），测试自己在 `127.0.0.53:53` 当 systemd-resolved 的 stub。网页进程照 Shell 在 6T 上起的那样进沙箱（网页 uid、命名空间、Landlock、seccomp；有 `net` 权限时 Landlock 放行 `/run/systemd/resolve`，[17](17-app-sandbox.md) §2 的表），6T 的选项，不给 GPU。打开 `https://web.kario.test:<端口>/`（证书由测试的 CA 签发，这个 CA 加进了 glib-networking 读的 `/etc/ssl/certs/ca-certificates.crt`）：stub 收到这个名字的查询，页面载入、画出来。
- 打不开时，页面的标题、写的原因（状态消息的 `error`，应用收到的就是它）和 `webview.log` 那一行都核对：
  - 名字不存在（stub 答 NXDOMAIN）：「打不开这个网页」，「找不到这个网站的地址：请检查网址。」；`webview.log` 里 `(g-resolver-error-quark 0)`。
  - stub 查不了（答 SERVFAIL，resolved 问不到上游时就这样答）：「手机查不了这个网站的地址：请确认手机已联网（Wi-Fi 或移动数据）。」；`(g-resolver-error-quark 1)`。以前这两种是同一句「找不到这个网站的地址：请检查网址，并确认手机已联网（Wi-Fi 或移动数据）。」，分不出是网址错了还是没网；现在 phone-webview 按 GLib 的错误码分开说（`webview/view.c` 的 `load_hint`）。
  - 证书不是信任的机构签发的：「连接不安全」，「网站的证书不是这台手机信任的机构签发的。」
  - 证书过期了：「网站的证书与手机的日期不符：请检查日期和时间。」；灰色那一行和 `webview.log` 的 `certificate errors` 一行写着证书的有效期和手机的日期，测试逐字核对（以前没有端到端看到过）。
  - 证书属于另一个网站：「网站的证书属于另一个网站。」
  - 没有网络（飞行模式：网页进程在只有一个没开的回环网卡的网络命名空间里）：「没有网络：请打开 Wi-Fi 或移动数据。」
- 为什么没网要单说：GLib 查名字时 IPv4、IPv6 分开查，都带 `AI_ADDRCONFIG`；机器除了回环地址没有别的地址时，glibc 不问任何服务器，直接答「没有这个名字」（`(g-resolver-error-quark 0)`，0.2 秒）。只按错误码分，飞行模式下就会写「请检查网址」。现在 phone-webview 先问 GLib 的网络监视器有没有网络（有没有默认路由），没有就写「没有网络」。同样的原因，`make web-sandbox-test` 的容器不能再是 `--network none`：现在用 podman 默认的网络，给网页进程一个地址和默认路由，像联着网的手机；名字照样只由测试自己的 stub 答。
- 测试管得住沙箱的那一条：把 Shell 放行 `/run/systemd/resolve` 的那条（`shell/sandbox.go` 的 `readOnly`）去掉，在有 Landlock 的内核上按名字的那一页就打不开，页面写「手机查不了这个网站的地址」（网页进程读不到解析器的配置，去问 `127.0.0.1:53`，那里没有服务）。
- 顺带查到的：Landlock 只让沙箱里运行代码目录（`/usr`、`/lib` 等）里的程序，测试从挂进容器的 `/w` 运行 phone-webview，所以在有 Landlock 的内核上 `make web-sandbox-test` 的每一项都在第一步失败（`phone-sandbox: permission denied`；以前跑过它的开发机内核没有 Landlock）。测试现在把 `/w` 算作代码目录；手机上 phone-webview 在 `/usr/lib/phone/bin`，本来就在代码目录里。
- 设备自测的新用例「浏览器：名字查不到、证书不可信的网站都不打开」（chat 部分，`require-webview`，[13](13-prototype.md) §5）：地址栏输入 `https://kario-selftest.invalid/`（`.invalid` 永远查不到，RFC 6761），标题「打不开 · kario-selftest.invalid」，页面写两种 DNS 原因之一（解析器答没有这个名字还是答问不了，看它是哪一种、机器联没联网）；再打开自测步骤 `tls-server` 给的本机 https（证书自己签自己），标题「打不开 · 127.0.0.1:<端口>」，页面「连接不安全」和「网站的证书不是这台手机信任的机构签发的。」。QEMU 的 web 镜像上（`make yocto-web-test` 的 `selftest`：网页进程在沙箱里，经镜像自己的 systemd-resolved、GnuTLS 和根证书，`tls-server` 在虚拟机里的 Shell 上）2026-12-12 通过（25.9 秒，[40](40-testing.md) §15.3）：`webview.log` 是 `Error resolving “kario-selftest.invalid”: Name or service not known (g-resolver-error-quark 0)`。镜像的 `nsswitch.conf` 是 `hosts: files myhostname dns`，glibc 去问 `127.0.0.53` 的 stub，systemd-resolved（259.5）对 `.invalid` 自己答 NXDOMAIN（RFC 6761）；模拟器的网卡经 slirp 的 DHCP 有默认路由，网络监视器说有网络，所以按 `load_hint` 页面写的是「找不到这个网站的地址：请检查网址。」（截屏没有留下这一页）。本机 https 那页：`certificate errors: GTlsCertificateFlags 0x1`（不是信任的机构签发的）。

在手机上（**未上真机**；带这个改动的镜像，先做本节的第 0–4 步；USB 控制台的 SSH，§7；`W` 照 §13.5）：

1. `$W web-check`；记下时间：`date '+%F %T'`。确认在线：第 3 步的 `resolvectl query bing.com` 列出地址。
2. 地址栏输入 `https://kario-selftest.invalid/`，确认。应该：标题「打不开 · kario-selftest.invalid」，页面「打不开这个网页」和「找不到这个网站的地址：请检查网址。」或「手机查不了这个网站的地址：……」。拍照，记下是哪一句。
3. 证书（要联网；badssl.com 是公开的测试网站）：依次打开 `https://expired.badssl.com/`、`https://wrong.host.badssl.com/`、`https://untrusted-root.badssl.com/`。应该：标题都是「打不开 · …」，页面「连接不安全」，原因依次是「网站的证书与手机的日期不符：请检查日期和时间。」（灰色一行写着证书的有效期和手机的日期）、「网站的证书属于另一个网站。」、「网站的证书不是这台手机信任的机构签发的。」。拍照。
4. 没网：打开飞行模式，等状态栏没有网络的标志；地址栏输入 `https://example.org/`（这次开机还没打开过的网站：网页进程没有记着它的地址），确认。应该：「没有网络：请打开 Wi-Fi 或移动数据。」（飞行模式下还留着默认路由时是「手机查不了这个网站的地址：……」），不是「请检查网址」、不是空白，也不是一直「载入中」。拍照，关掉飞行模式。
5. `grep -e 'g-resolver-error' -e 'certificate errors' /run/phone/webview.log`，再 `$W web-check`、`$W collect`。
- 应该：每一种都有自己的那句话；第 3 步过期的那页灰色一行里手机的日期是对的（不对先看 §14.10「时钟」）。
- 记到：本节的「**未上真机**」；第 2、4 步页面上是哪一句；第 5 步的几行（错误域和错误码）和第 2–4 步的照片交给机主。
- 不要：登录任何账号；发出带别的网址的 `webview.log`。

### 14.30 定位：天气的「我的位置」、基带的 GPS 和网络定位（机主 2026-11-28；报告 011 上第 1 步对了，其余**未上真机**）

机主：6T 上天气的「我的位置」不能用。查到的（读这棵树、Nura 的 pmaports、ModemManager 1.24.2 和 libqmi 1.38 的源码推出来的，**未在真机上核对**）：

- 板子文件写着接收机：`gnss = "modemmanager"`（`sku/boards/oneplus-fajita.toml`，列在 `unverified` 里）。Shell 经 ModemManager 的 Location 接口打开 GPS 的 NMEA 源、读里面的 NMEA（`location/mm.go`）；ModemManager 经 QRTR 上的 QMI LOC 和基带（骁龙 845 的 MPSS）里的 GNSS 引擎说话。
- 引擎开机时锁着：6T 的基带开机时引擎的锁是 `all`，哪种定位会话都不许（ModemManager 上游提交 9c4aeeb 的说明写的就是 6T）。ModemManager 1.24.2 从不解锁：打开 GPS 不报错，NMEA 却一直是空的，没有定位，也读不到 XTRA 的服务器。Nura 在 ModemManager 起来后另跑 `modem-gnss.service`（pmaports 的 `device/community/soc-qcom`）：`qmicli -d qrtr://0 --loc-set-engine-lock=mt` 和 `--loc-set-nmea-types=all`。`mt` 只锁网络发起的会话，手机自己的照常。
- 没有网络定位：产品层没配网络定位服务，真机没有配置就没有网络定位（[22](22-developer-api.md) §4.7），GPS 不定位时什么位置都没有。
- 天气：定位不到时只写「（未定位）」，不说为什么；错误是英文原文（`location.watch: location is off in Settings`）。

现在（报告 011 的镜像带着下面这些：开机日志有 `gnss-setup: the engine runs for the phone (lock mt), every NMEA sentence`；Shell 的接收机开了 22 秒、没有定位（`location: modemmanager off (0 fixes in 22s)`），那时时钟还不对，XTRA 和 BeaconDB 都因为证书「还没生效」失败（§14.10「时钟」）；其余**未上真机**）：

- ModemManager（meta-phone 的 `modemmanager_1.24.%.bbappend`）：和定位有关的上游提交 backport 了八个（0010–0012、0019–0023）。
  - 0010（90843b7）、0011（9c4aeeb）让它在基带开机时把锁设成 `mt`，以后不再锁回去；0012（81101b0）在引擎要时间时把系统时间交给它。都在 1.24.2 上打得上，在容器里对着 libqmi 1.38.0 编译通过；报告 011 的镜像带着它们（§14.20）。
  - 后加的五个，都是 Nura 的 ModemManager 有、1.24.2 没有的（下面「和 Nura 的差别」），改动和上游的提交逐行一样（只有行号不同）。0019（b529b69f）：每次打开 GPS 都设 NMEA 的种类；1.24.2 只在引擎说 GGA、GSA、GSV 有一种关着时才设，引擎说三种都开着也可能一句不发。0020（0d693047）：先接上设种类的回音、再等请求的回复；1.24.2 等回复来了才接，回音来得早就漏掉，10 秒超时以后引擎照样开始（日志里 `couldn't setup required NMEA traces`），种类可能没设上。0021（f51cc948）：IP 形式的 SUPL 服务器按 QMI 要的字节序发。0022（0e1bfdb5）：主机名形式的 SUPL 服务器按 URL 发，不再是 0.0.0.0。0023（efe507c2）：0011 的解锁或 0012 的注册失败时，警告把 QMI 的 client 当成了基带的日志对象，ModemManager 会崩。
  - Kario 自己的一个，0024（`Upstream-Status: Pending`），补 0011 的错。基带起来时发的引擎锁请求没有回复（超时了，或者基带走了、传输失败，比如第 9 步基带重启时），回调释放了错误，却拿着没有的回复接着走：libqmi 看结果时拒绝这个空的回复，不设错误（GLib 的 critical），回调接着读已经释放的错误、再释放一次，基带回来时 ModemManager 可能就崩了。0024 没有回复时不看结果，错误只在一处释放，顺带释放了「no permission」回复留下的错误（这时引擎照旧，不值得警告）。上游 main 分支是同样的代码（2026-12-12 在 2c0ecd73 上看过）；1.24.2 和 mm-1-24 分支根本没有 0011 的代码。它的测试是 `yocto/mm-loc-unlock-test.py`（CI 的 yocto 任务），照 `yocto/btvirt-test.py` 的做法：拿 1.24.2 的 `src/mm-shared-qmi.c`（按 sha256 对过），按 `SRC_URI` 的顺序、不带 fuzz 打上各补丁里这个文件的部分，把回调剪出来，用 AddressSanitizer 和 `yocto/mm-loc-unlock-test.c` 一起编；后者给 GLib 和 libqmi 做替身，对请求不回复、回复解了锁、回复拒绝、回复「no permission」。每种都要在基带的日志对象上给该给的警告、读一次能力、释放每个错误和回复、不把空的回复交给 libqmi：四种都过。`--without 0024`（旧代码）时，「不回复」在 `g_error_matches` 里读了释放过的堆内存而失败，「no permission」因为有错误没释放而失败。
  - 二十四个补丁按 `SRC_URI` 的顺序在 1.24.2 上打得上：2026-12-12 在构建机上 `bitbake modemmanager -c compile`（qemuarm64 的配置，libqmi 1.38.0，不开 QRTR；0019–0024 不碰 QRTR 的代码），do_patch 没有 fuzz、没有偏移，`mm-shared-qmi.c` 编译没有警告，编出来的 `mm-shared-qmi.c` 和 `yocto/mm-loc-unlock-test.py` 做出来的逐字节一样。QEMU 的镜像不装 ModemManager（只有 kario-bsp 里 6T 的机器装），所以没有自测用例跑这些补丁。还没有镜像带着 0019–0024，**未上真机**（下面第 9、10 步）。
  - `scripts/yocto-check.py` 查配方目录里的每个补丁都在旁边配方或 bbappend 的 `SRC_URI` 里（漏写的补丁 bitbake 不打也不报，镜像里就没有这个修正），`SRC_URI` 写的补丁文件也都在（不在时 do_fetch 停下）；写在内联 Python 里的（u-boot 的两个，`PHONE_UBOOT_KARIO` 时才打）也算写了。`scripts/yocto_check_test.py` 另查这个 bbappend 打着这八个上游提交（按补丁里 `Upstream-Status: Backport` 的提交号）。
- kario 钉的 kario-bsp：`phone-qcom` 配方分出的包 `phone-qcom-gnss`，6T 的机器装它。
  - `phone-qcom-gnss.service` 在 ModemManager 之后跑 `gnss-setup`：和 Nura 一样设锁 `mt`、打开所有 NMEA 语句（多了带速度和日期的 RMC；ModemManager 只要 GGA、GSA、GSV），再读回锁。失败时一行写明原因，30 秒后再试，5 分钟内最多 10 次。
  - `/usr/lib/phone/gnss-inject-position <纬度> <经度> <精度米>`：经 QMI LOC 把一个位置交给引擎。qmicli 1.38 交给引擎的精度总是 ±1000 米，所以比这粗的位置不收。
  - 测试 `tests/gnss-test.py`（模拟的 qmicli，旧树上 7 项都失败）。报告 011 的镜像里有这个包。
- Shell：
  - ModemManager 的 GPS 打开 30 秒还没有一句 NMEA（在找卫星的引擎每秒都发字段空着的语句），就当接收机出错：`modemmanager: the modem's GPS sent no NMEA in 30s after it was turned on (is its engine locked?)`。「设置 › 位置」的接收机一行写着这句，Shell 隔一会儿再试。
  - 6T 的 SKU（`sku/skus/oneplus-fajita-t9.toml` 的 `[profile.location.network]`）用 BeaconDB 做网络定位：`https://api.beacondb.net/v1/geolocate`，不要密钥，Alpine 的 geoclue（Nura 用的）默认也是它，每小时最多问 30 次。它的 Wi-Fi 数据少，基站是 Mozilla Location Service 最后公开的那份。请求带 `User-Agent: Kario location/<版本>`，这是 BeaconDB 给默认使用的客户端提的条件。从国内连不连得上、认得多少国内的接入点和基站：**未验证**。SKU 自己的 `[profile]` 叠在产品层上，是 `tools/sku.py` 新加的（[24](24-sku-framework.md) §1）。
  - 网络给了 ±1000 米以内的位置、接收机还没定位时，Shell 跑板子的 `gnss-inject-position` 把这个位置交给基带，10 分钟最多一次。冷启动的引擎知道了大概在哪，要搜的卫星少，首次定位应该快些，快多少**未验证**。没有这个程序的板子不做。结果在 `settings.get` 的 `location.seeded` 和 Shell 的日志里。
- 天气（[19](19-core-apps.md) §2）：
  - 定位不到时写出原因：「位置信息已在设置里关闭」「这台手机没有办法知道自己在哪里」「没能及时定位：在户外，卫星第一次定位可能要几分钟；在室内可能定不到」「天气没有使用位置的权限」，下面一行「也可以在菜单里选择城市」。
  - 菜单里的「选择城市」（`c`）：输入城市名回车（中文、英文都行，比如「杭州」「Hangzhou」），或者从列表里选。选了以后预报一直是这个城市，不再要位置，退出重进还在；选「使用我的位置」回到定位。表里只有 13 个大城市（`apps/weather/city.go`），和模拟的预报一样是示例。
  - 「我的位置」还没有定位时写「正在定位…」，下面说户外、室内各要等多久。

Nura 怎么让骁龙 845 的 GPS 工作，6T 的镜像对不对得上（2026-12-01 重新读 Nura 的 pmaports 166e98e 的 `device-oneplus-fajita`、`soc-qcom`、`firmware-oneplus-sdm845`、`linux-postmarketos-qcom-sdm845`，Alpine 的 aports b5e3b11 的 `msm-modem`、`libqmi`、`modemmanager`；R25、R46）：GNSS 引擎在基带里，没有内核的 GNSS 驱动，也没有单独的 GNSS 服务。Nura 有的每一样，6T 镜像的包清单（`phone-image-oneplus-fajita.rootfs.manifest`）里都有，kario-bsp 不用再加包：

| 部分 | Nura | 6T 的镜像 |
|------|------|-----------|
| 内核 | 没有 GNSS 驱动（`CONFIG_GNSS=m`，它的驱动一个没开）；基带的 remoteproc（`QCOM_Q6V5_MSS`）和 sysmon、rmtfs 的共享内存、QRTR 和它的 SMD 传输、内核里的 PD mapper | 同一个 sdm845-mainline 标签、同一份 Nura 配置；`phone-fajita.cfg` 再设一遍这几项 |
| 固件 | `firmware-oneplus-sdm845` 19（sdm845-mainline 3e31a0c）：基带的 `mba.mbn`、`modem.mbn`、`modemr.jsn`、`modemuw.jsn`；GPS 没有自己的文件 | 同一个提交、同样的文件 |
| 基带的服务 | `rmtfs`、`tqftpserv`、`qrtr`；`msm-modem-uim-selection` | 同样三个；`phone-qcom-uim` |
| ModemManager | Alpine 的 1.25.95 git，经 QRTR 讲 QMI，基带开机时自己给引擎解锁；qmicli 在 `qmi-utils` 里 | 1.24.2 加 backport 的解锁、时间、NMEA 的种类、SUPL 和一处崩溃（0010–0012、0019–0023），加 Kario 补的解锁里的一处崩溃（0024）；qmicli 在 `libqmi` 包里 |
| 引擎的锁和 NMEA | `soc-qcom-modem` 的 `modem-gnss.service`：锁设成 `mt`、打开所有 NMEA（它的注释说 ModemManager 带上 MR 1409 发版以后就删掉） | `phone-qcom-gnss`（`gnss-setup`） |
| 谁读 GPS | geoclue 的 ModemManager 源 | Shell 自己读 ModemManager 的 Location 接口（`location/mm.go`）；6T 的 SKU 的 `sku.json` 写着 `"gnss": "modemmanager"`（`tools/sku_test.py` 查） |

- kario-bsp 的补丁（2026-12-01 发布，kario 钉的提交里有）：包清单检查 `tests/gnss-stack-test.py`。查 6T 的机器不管哪个 SKU 都装上表的包（不在 `PHONE_BRINGUP`、`PHONE_IMS` 的条件里），`phone-qcom-gnss` 依赖 `libqmi` 和 ModemManager，`phone-fajita.cfg` 把这几个内核选项设成 `y` 或 `m`，固件有基带的四个文件；给了 Nura 的配置（配方钉的 sha256）时，合并以后这些选项还在；给了 kario 的树时，6T 板子的 `gnss`、`modem` 都是 `modemmanager`。拿掉任何一样（比如 weatherloc 之前没有 `phone-qcom-gnss` 的机器），测试就失败，说出少了什么。
- 和 Nura 的差别在 ModemManager。Nura 用的是上游主线 2026-11-17 的快照（Alpine 的 `1.25.95_git20261117`）。2026-12-01 把 1.24.2 以后主线上到这一天的提交逐个看过（标题里说到定位、GPS、NMEA、SUPL、XTRA 的，和改到 `src/mm-shared-qmi.c`、`src/mm-iface-modem-location.c`、`libmm-glib/mm-location-gps-nmea.c` 的）：
  - backport 了（0019–0023，上面）：b529b69f、0d693047（NMEA 的种类：Pixel 3a 的引擎不设就只发 `$PQXXX`；`gnss-setup` 开机时设了所有 NMEA，盖住了这两个，基带重启以后它不再跑，第 9 步查）；f51cc948、0e1bfdb5（SUPL 服务器：6T 的 SKU 没配，现在用不上；主机名到没到基带第 10 步查）；efe507c2（0011、0012 出错时的崩溃）。
  - 不是从 Nura 来的：0024（上面）。Nura 的快照是同样的解锁代码，也有同样的崩溃。
  - 没有 backport：8ac3dfb9 和 8b6116fe（新的位置缓存类，基带要位置时把它上次报的位置交回去，比如基带重启以后）。这是个新功能，和 Shell 把网络给的位置交给基带（上面「Shell」）重叠，要不要加看第 4 步的秒数。f7da9798（libmm-glib 把一组几句的 GSV 一起放进 trace）：1.24.2 的 `mmcli -m any --location-get` 有时只列出一组的前几句；Shell 只读 GSV 里「看得见几颗」那一栏，每句都有，不受影响。其余是错误信息、拼写，和检查 SUPL 主机名的格式（a39d46c6）。
  - 都**未上真机**。

在手机上做（整机，USB 控制台的 SSH，§7；用报告 011 的镜像或更新的。更旧的镜像也照做，记下是这种）：

1. 记下时间：`date '+%F %T'`。`systemctl status phone-qcom-gnss --no-pager` 应该是 `inactive (dead)`、上次 `status=0/SUCCESS`（`Type=oneshot`，跑完就退出，没有 `RemainAfterExit`），日志里有 `gnss-setup: the engine runs for the phone (lock mt), every NMEA sentence`。`Unit phone-qcom-gnss.service could not be found`：镜像比报告 011 的旧，里面没有这个包。失败的：把 `journalctl -b -u phone-qcom-gnss --no-pager` 交给机主。
2. 引擎的锁：`qmicli -d qrtr://0 --loc-get-engine-lock`。`mt` 或 `none` 是对的；`all`：引擎还锁着，ModemManager 的补丁和 phone-qcom-gnss 都没起作用。比报告 011 旧的镜像上先记下 `all`，再手工跑 `qmicli -d qrtr://0 --loc-set-engine-lock=mt`，然后接着做（重启以后又锁上）。
3. ModemManager（天气关着，Shell 没在定位时做）：`mmcli -m any --location-status` 的 capabilities 里有 `gps-nmea`。`mmcli -m any --location-enable-gps-nmea`，在室内等 30 秒，再 `mmcli -m any --location-get`：有 `$GPGSV`、`$GPGGA` 一类的语句（没定位时字段空着）就是引擎在跑；一句都没有：引擎还锁着，回到第 2 步。做完 `mmcli -m any --location-disable-gps-nmea`。
4. 户外的首次定位时间（机主要的数字）：到开阔的户外（不靠楼、不在树下），手机平放、屏幕朝上。每次开始前记下时间，计到「我的位置」出现卫星数为止；Shell 自己记的时间：`grep 'first fix after' /run/phone/shell.log | tail -1`。
   开始前：时钟要对，`timedatectl` 写着 `System clock synchronized: yes`，或者 `date` 和别的钟差不到一分钟；不对就先连上网络等它对时（§14.10「时钟」）。时钟错时 ModemManager 交给引擎的时间也是错的（0012），XTRA 和 BeaconDB 的 https 也因为证书的日期失败（报告 011 就是这样），这次的秒数不算，照实记下。第 4.1 步关了网络就不会再对时，重启以后先看一眼 `date`。重启以后等 `mmcli -L` 列出基带、`systemctl show -p Result phone-qcom-gnss` 是 `Result=success` 再按 `l`：基带还没起来时 Shell 的接收机会失败，隔 5 秒到 1 分钟再试，`first fix after` 从最后打开的那次算起。每次记下：按 `l` 的时间、出现卫星数的时间、`first fix after` 的秒数和卫星数、Wi-Fi 和移动数据开着没有。
   1. 只靠卫星：在「设置」里关掉 Wi-Fi 和移动数据，重启手机，打开天气，按 `l`（我的位置）。
   2. 有网络：打开移动数据，重启手机，同样做。另外看 `grep -e 'placed by the network' -e "network's position" -e 'receiver assisted' /run/phone/shell.log`：网络定位、交给基带的位置和 XTRA 数据（`bytes of assistance data`）各有没有。
   3. 刚定过位以后：返回、等一分钟，再按 `l`。

   没有辅助数据的冷启动在开阔处一般要 30 秒到几分钟，引擎还没有历书时最长 12 分钟以上（这是 GPS 的一般数字，不是在 6T 上量的）。重启手机不一定清掉基带存的星历，所以第 4.1 步不一定是真的冷启动，照实记。15 分钟还没定位：`mmcli -m any --location-enable-gps-nmea` 后用 `mmcli -m any --location-get` 看 GSV 里有几颗卫星、信号多强（SNR），记下来。
5. 网络定位（室内，Wi-Fi 或移动数据连着）：打开天气，按 `l`。5 秒左右「我的位置」写着「由 Wi-Fi 和移动网络定位：卫星没有定位」和精度。看 `grep -e 'network location' -e 'placed by the network' /run/phone/shell.log`：`network location by http (api.beacondb.net)` 是配置用上了；`location: network location: …` 是服务的错误，原样记下（连不上、超时，或者 `not found`：BeaconDB 不认得附近的网络）。那样的话手机在室内没有位置，只能选城市。
6. 天气按名字选城市：室内、没有定位时（或者先在「设置 › 位置」关掉位置）打开天气，应该写着原因和「也可以在菜单里选择城市」。按 `c`，输入「杭州」回车，预报是杭州；返回退出，再打开还是杭州，不弹授权框，状态栏没有定位图标。再按 `c` 选「使用我的位置」，回到定位。
7. 「设置 › 位置」：接收机一行有没有错误。引擎锁着时（比报告 011 旧的镜像，第 2 步之前）写着 `modemmanager: the modem's GPS sent no NMEA in 30s …`。
8. 状态栏（做第 4、5 步时一起看）：天气的主页面等定位时（最多 30 秒，后台刷新最多 20 秒）和「我的位置」开着的整段时间，右上角有定位的图钉，卫星还没定位时也有：图钉说的是有应用在用位置，不是已经定位了；定位没有看「我的位置」页（「正在定位…」，还是坐标和卫星数）。按返回关掉「我的位置」，最多 3 秒图钉消失；返回 5 秒后接收机关掉，Shell 的日志写 `location: modemmanager off (<次数> fixes in <秒数>s)`。「我的位置」开着时按 Home：没有「始终允许」时位置暂停、图钉消失；有「始终允许」时图钉变成隐私提示的颜色，中间写「● 天气 · 后台定位」。「设置 › 位置」关着时不出图钉。
9. 基带重启以后的 NMEA（0019、0020、0024；用带着它们的镜像，天气关着时做；电话和数据会断开）：`grep . /sys/class/remoteproc/*/name` 里名字是 `4080000.remoteproc` 的是基带，记下它的目录（比如 `remoteproc1`），也记下 `systemctl show -p NRestarts ModemManager` 说的数。`echo stop > /sys/class/remoteproc/remoteproc1/state`，几秒后 `echo start > /sys/class/remoteproc/remoteproc1/state`，再 `cat` 它是 `running`。写不进（`Permission denied`、`Invalid argument` 一类）：这一步不做，记下错误。等 `mmcli -L` 重新列出基带（一分钟左右），`qmicli -d qrtr://0 --loc-get-engine-lock` 还是 `mt`（0011），`systemctl show -p NRestarts ModemManager` 还是记下的数：基带走了又回来时 ModemManager 没崩（0024 管的是这时解锁请求没得到回复，这一步造不出来；`journalctl -b -u ModemManager --no-pager | grep -e 'QMI operation failed' -e 'unlock GPS engine'` 看得出这次有没有）。再照第 3 步做：要有 `$GPGGA`、`$GPGSV`。`gnss-setup` 这时不再跑，有没有 `$GPRMC` 都对（RMC 是它打开的）。做完重启手机。
10. SUPL 服务器的主机名到没到基带（0022；用带着它的镜像，天气关着时做）：`mmcli -m any --location-status` 的 capabilities 里要有 `agps-msa` 或 `agps-msb`，都没有就是基带不报 A-GPS，这一步不做、记下来。先记下 `a-gps supl server` 那一行（可能是空的或 `--`）。`mmcli -m any --location-set-supl-server=supl.example.net:7275`，应该写 `successfully set SUPL server address`（example.net 是留给例子的域名，没有这台服务器；基带只在打开 A-GPS 时用 SUPL，Shell 只在配置的 `location.supl_server` 写着服务器时才打开，6T 没写）。这时 `--location-status` 显示的是 ModemManager 自己记下的，不算：`systemctl restart ModemManager`，等 `mmcli -L` 重新列出基带（一分钟左右），再看 `mmcli -m any --location-status`。ModemManager 开始时从基带读回服务器：`a-gps supl server: supl.example.net:7275` 是基带存下了这个主机名；空着或者还是原来的值，就是没到（不带 0022 的 1.24.2 发的是 0.0.0.0，读回来是空的）。做完把记下的值设回去（`--location-set-supl-server=<原来的值>`）；原来是空的就留着（ModemManager 没有清掉它的办法，不开 A-GPS 时基带不用它），记下这一点。
- 应该：第 1–3 步引擎解了锁、有 NMEA；第 4 步户外几分钟以内定位，第 4.2 步比 4.1 快，第 4.3 步几秒；第 5 步有网络位置（BeaconDB 认得时）；第 6 步选的城市一直在，不再要位置；第 8 步等定位时一直有图钉，关掉以后几秒内图钉消失、接收机跟着关；第 9 步基带重启以后还有 GGA、GSV，ModemManager 的重启次数没变；第 10 步重启 ModemManager 以后 `a-gps supl server` 是设的主机名。
- 记到：本节和 [22](22-developer-api.md) §4.7 的「**未上真机**」；第 4 步有定位时，板子文件的 `unverified` 删掉 `gnss`；第 4 步三种的秒数（连同时钟对不对）、第 5 步的结果写进 §16 新的一节。第 2 步还是 `all`、第 3 步一句 NMEA 都没有：`journalctl -b -u ModemManager -u phone-qcom-gnss --no-pager | grep -i -e loc -e gnss -e lock` 交给机主。第 8 步图钉关掉以后一直不消失（接收机没关，费电）或者根本不出现：截图和 `grep 'location:' /run/phone/shell.log | tail -20` 交给机主。第 9 步没有 GGA、GSV：`journalctl -b -u ModemManager --no-pager | grep -i -e nmea -e 'gps engine'` 交给机主（`couldn't setup required NMEA traces` 是设种类没成）；它的重启次数多了：`journalctl -b -u ModemManager --no-pager | tail -60` 交给机主。第 10 步读回来不是设的主机名：`journalctl -b -u ModemManager --no-pager | grep -i supl` 交给机主。
- 不要：把坐标写进文档或交上来的摘要（`first fix after` 那一行、`mmcli --location-get` 的 GGA 和基站号都是位置，换成 `<位置>`）。

### 14.31 通知中心从状态栏下面落下来（机主报告：原来是从右往左推进来；**未上真机**）

2026-11-29 以后构建的镜像：通知中心打开时从状态栏下面整页落下来、盖住原地不动的页面，离开时收回去（转场 `drop` / `lift`，[37](37-motion.md) §3）；触摸屏上从状态栏往下拉打开它，在它上面往上推收起（[10](10-keyboard-interaction-model.md) §2.1）。页面还不跟着手指走：手指走到 24 个逻辑像素（6T 上约 6.7 mm）时一次打开或收起（`shell/touch.go`）；跟手的只有返回、照片和列表（§14.17「跟着手指」），通知中心的还没做。Kario 没有快捷设置那一页。

- 跑：
  1. 先让另一台手机发两三条短信过来（通知中心里有东西）。接上蓝牙键盘：待机按 ↑（落下来），按返回（收回去）；按 OK 进主菜单，按 n（落在主菜单上），按返回（收回到主菜单）；再按 ↑ 打开，马上按返回（落到一半就往回收）；打开通知中心，选一条短信按 OK（短信应用从右边推进来），按返回（从左边推回到通知中心，不是再落一次），再按返回（收回去）。
  2. 断开蓝牙键盘，只用触摸：待机界面上手指按在状态栏上（屏幕最上面那条，时间和电池那一行），往下拉 1–2 cm；在通知中心的列表上往上推 1–2 cm。打开设置，再从状态栏往下拉（落在设置上），点标题栏（收回到设置）。长按设置里的一行（选项菜单出来），从状态栏往下拉（不应打开），点菜单外面关掉。手指从屏幕最上沿（状态栏上面的黑边）开始往下拉一次。
  3. 让短信多到一屏放不下（十几条），打开通知中心，往上推一次（列表滚动，不收起），推到底以后再推一次（收起）。
  4. 看 `grep touch: /run/phone/shell.log`：每次拉、推一行，`... from the status: the notification centre pulled down`、`... from the body: Back, the notification centre pushed up`。能的话用另一台手机的慢动作录像拍下落下、收回各一次。
- 应该：通知中心从状态栏正下面往下滑，状态栏和软键栏不动，下面那页原地不动、暗一点，不左右滑；落下约 180 ms，收回约 150 ms，收回时露出的页面原地、最后恢复亮度；落到一半按返回从当时的位置往回收，不跳、不闪；从它打开的应用照旧左右推入推回；状态栏上点一下不会打开它，拉 7 mm 左右就打开；列表没到底时往上推是滚动；浮层上拉不开；日志里每个手势都认对了。
- 记到：本节、[37](37-motion.md) §3 「从上面来的页面落下、收回」那一行和 [10](10-keyboard-interaction-model.md) §2.1 那两行的「**未上真机**」。门槛太远、太近：记下拉了多少毫米才开，改 `shell/touch.go` 的 `touchPull`；从最上沿的黑边开始拉没反应（phone-paint 不理落在上下留黑的行上的触摸，§14.17）、状态栏太窄按不准：记下来，交给机主定要不要把黑边算作状态栏；画面一顿一顿：照 §14.1 的 drop-in 开 `PHONE_PAINT_TRACE=1`，再落下、收回几次，把 `/run/phone/gui.log` 里那几段转场的行交上来（§14.3）。
- 不要：评判跟不跟手（通知中心还不跟手，上面）；chroot 里 Nura 的显示管理器还在跑时测（§14.17）。

### 14.32 Shell 的垃圾回收和卡顿（**未上真机**）

开发机上绑两个核量的和改的见 [37](37-motion.md) §7：去掉出帧路上的分配以后，默认的 GOGC 和关掉 GC 在帧、按键、启动上一样，GOGC、GOMEMLIMIT、GOMAXPROCS 都不设。6T 上要看两件事：同样的数在 6T 上是不是也这么小；8 个核（4 个大核、4 个小核）时 GOMAXPROCS 默认的 8 会不会让 Shell 在标记期间占满闲着的核、和渲染器抢（[37](37-motion.md) §7.5 的推断）。整项**未上真机**。

- 跑（整机，§14.1 的 `$W`）：
  1. 带 gctrace 跑门槛里 CPU 的两次：`$W --perf cpu-full,cpu-target --perf-env GODEBUG=gctrace=1 perf collect`。每次的 `perf-<路>-<大小>.log`（那次的 `journalctl -u phone-display`）里有 Shell 的 `gc N @…` 行；`perf-<路>-<大小>.dump.json` 是那次的 Shell 放完操作时写的 dump（其中的 `go`），`.allocs.pprof` 是它的分配 profile（§8.1）。
  2. 在电脑上，每次（`<结果>` 是 `build/phone/oneplus-fajita-t9/results/<这次>`）：`python3 tools/perf/gc.py --name cpu-full <结果>/perf-cpu-full.dump.json <结果>/perf-cpu-full.log`，`go tool pprof -sample_index=alloc_space -top <结果>/perf-cpu-full.allocs.pprof | head -20`。`perf.txt` 里 `key p95 by part` 那一行是按键各段的 p95，`shell_loop`、`shell_frame` 两段是 Shell 的。
  3. GOMAXPROCS：`$W --perf cpu-full,cpu-target --perf-env 'GODEBUG=gctrace=1 GOMAXPROCS=4' perf collect`，和第 1 步比；第 1 步和这一步再各跑一遍（手机上遍与遍之间也差）。
  4. 对照（可选）：`--perf-env 'GODEBUG=gctrace=1 GOGC=off'` 跑一次 `cpu-target`：和第 1 步比每帧、按键、`start ms`，看 GC 还占多少。
  5. 服务（可选）：照 §14.1 的办法给 `phone-audiod`、`phone-mediad` 的单元（`systemctl list-units 'phone-*'` 看真名）加 drop-in `Environment=GODEBUG=gctrace=1`，重启它们；放一分钟音乐，在图库里放完一段视频（15 s），`journalctl -b -u phone-audiod | grep -c ' gc [0-9]* @'`，mediad 一样。完了删掉 drop-in，`systemctl daemon-reload`，再重启它们。
- 应该：第 1 步每次 Shell 开机 1.5 s 以后一分钟只有几个周期（开发机的两个核上 8–14 s 一个），停顿都在 1 ms 以下（偶尔几毫秒的记下来，在 `perf-<路>-<大小>.log` 里看那时在做什么）；`a frame made allocates` 是几 KB（开发机 480×640 上 4.5–5.5 KB；1080×2340 上应该还在十几 KB 以内）；第 4 步和第 1 步的每帧 p95 / p99、按键 p95、`start ms` 之差在两遍之间的差以内。第 5 步：audiod 放音乐的一分钟里不到一个周期，mediad 只在视频开始的那一下有几个。
- 改不改：第 3 步的每帧 p99、按键 p95 或 `start ms` 两遍都比第 1 步好，而且超过第 1 步两遍之间的差，就在 `phone-display.service` 加 `Environment=GOMAXPROCS=4`，再照 [37](37-motion.md) §7.5 改那一条；不然不改。第 4 步明显比第 1 步好时，先看第 2 步的 profile 里是谁在分配、去掉它，不调 GOGC。
- 记到：本节（数、日期、镜像），[37](37-motion.md) §7 加一小节「一加 6T」，§7.5 的「推断」换成结果；中文和英文一起改。
- 不要：在手机忙的时候量（自测、`bench` 在跑）；把 gctrace 的 drop-in 留着（每个周期一行日志）。

### 14.33 状态栏放不下时、设置首页的分组和定位的最近访问（R57；**未上真机**）

6T 的逻辑宽度是 240，和 bar-t9 一样窄（[19](19-core-apps.md) §1.5 的表）：标记多、中间又有字时，以前标记画到中间的字上、中间的字画到时间上。现在按网速、VoLTE、键盘锁、电量百分比、热点、VPN、声音模式的顺序让出，电池、信号和网络、输入法、定位图标一直在（[23](23-renderer-protocol.md) §4）。开发机上的像素基线看过，真机的屏、字体缩放 4.5 下**未上真机**。

- 跑：
  1. 用这棵树构建的整机镜像，`$W --only '状态栏：设置|设置首页照小米的分组|设置 › 位置|始终允许」也能在设置里给' selftest collect`；再 `$W --only '状态栏：设置|设置首页照小米的分组' pixel collect`（像素自测，PNG 在结果的 `pixel/` 里）。
  2. 屏上的 Shell 里手动：设置 › 通知与状态栏打开「显示实时网速」，在浏览器里开个网页，看右上角最左边的数字在变时，右边的标记不跟着左右跳。
  3. 把能开的都开上：显示实时网速、电量百分比、提醒滑块拨到振动、插上充电线（中国移动的卡注册着 VoLTE 时还有 `VoLTE`）、天气 › 我的位置（定位图标）。用 `kario device screenshot` 存一张（中间没字：应该只让出网速）；按电源键熄屏再点亮，锁屏的状态栏上多一把锁，再存一张，解锁（左软键再按 `*`，或 PIN 码）。
  4. 和第二部手机打一通电话，接通后按返回键把通话转到后台，回到待机或设置，状态栏中间是「● 通话 00:0x」：存一张截屏。应该：时间、中间的字和右边的标记互不相压；网速、VoLTE、锁、百分比、热点、VPN、振动的图标让出，定位图标、输入法、网络和信号、闪电、电池还在。挂断。
  5. 设置 › 隐私与安全 › 位置：最近访问里点开天气，那一页列着刚才每次用位置的时间和「在前台」；在这页按 `p` 改成大致位置，回到天气 › 我的位置看到「大致位置」，再回来按 `p` 改回精确。
- 应该：第 1 步的用例都通过；截屏和开发机上同名的像素快照（`shell/testdata/snapshots/pixel` 的基线，`build/pixel/bar-t9/*.png`）一样排；第 3、4 步的截屏如上。
- 记到：本节、[19](19-core-apps.md) §1.5 的「**未上真机**」；有压住的、该在却没画的标记，把截屏和 `$W collect` 的结果交给机主，写明当时开着什么。
- 不要：拨紧急号码；为了凑满状态栏去开个人热点（6T 上的热点在 §14.7 里单独测）。

### 14.34 NFC：读标签里的链接和文字（内核的 NFC 子系统；**未上真机**）

演示用（机主 2026-11-28）。6T 的 NFC 控制器是 NQ330 里的 NXP PN553，接在 I2C 3 上（设备树 `nfc@28`）。主线的 `nxp-nci` 把它交给内核的 NFC 子系统，没有原始 NCI 设备，所以 phone-nfcd 在 6T 上用 netlink 的后端，只读卡（[30](30-nfc.md) §8.4）：手机亮屏、没锁时一直找标签，读到 NDEF 里的链接或文字就弹出「NFC 标签」，OK 用浏览器打开链接。卡模拟（门禁卡、交通卡、付款卡）在 6T 上不行，不用试。不要闭源固件：控制器用 Android 留在里面的固件，什么都不下载。

要的镜像：合入 kario 这次改动的整机镜像，按 `SKU=oneplus-fajita-t9` 构建（板子 `nfc = "netlink"`；`phone-sku` 为它装 `phone-nfcd.service.d/netlink.conf`，nfcd 不用共用单元的 `PrivateNetwork`，[30](30-nfc.md) §8.4；这个 drop-in **未上真机**，第 3 步查它）。内核的四个 NFC 选项 Nura 的基础配置本来就有，kario-bsp 的 `phone-fajita.cfg` 把它们固定了下来。chroot 那条路不测这一项（Shell 和 nfcd 在 Nura 的系统里，和整机不一样）。

要准备的：两张 NTAG213 / 215 / 216 一类的 Type 2 标签（便宜的白卡、贴纸都是），用别的手机（比如安卓上的 NFC Tools）写好：一张写一个 https 网址，一张写一段文字（中文、英文各一行最好）；有的话再加一张写了 NDEF 的 Type 4 卡（DESFire、NTAG 424 一类）。可选：一张小区的门禁卡（多半是 MIFARE Classic）。

- 跑（整机，连着 USB 控制台，§7）：
  1. 可选，先在 Nura 上看驱动（不用新镜像）：开进 Nura，`lsmod | grep -e nxp_nci -e '^nci' -e '^nfc'`、`ls /sys/class/nfc/`、`dmesg | grep -i -e nxp-nci -e nfc`。记下有没有 `nfc0`、有没有探测的错误。
  2. 刷入整机镜像（§13.5），开机后：

     ```
     lsmod | grep -e nxp_nci -e '^nci' -e '^nfc'
     ls /sys/class/nfc/ /sys/bus/i2c/drivers/nxp-nci_i2c/
     dmesg | grep -i -e nxp-nci -e nfc
     journalctl -u phone-nfcd -b | head -n 20
     systemctl status phone-nfcd | head -n 5
     ```

  3. nfcd 的沙箱（6T 的 drop-in）：

     ```
     systemctl show phone-nfcd -p PrivateNetwork -p RestrictAddressFamilies -p DropInPaths
     ```

     然后回到待机界面，亮屏、不锁，贴一次写了网址的标签：照样弹出「NFC 标签」，按返回键关掉。
  4. 设置 › NFC：开关开着，说明一行是「贴上 NFC 标签就显示里面的链接和文字；这台手机不能在读卡器上刷」，最后一行是「控制器：kernel NFC device nfc0 (nxp-nci_i2c)」。卡包里有一行「这台手机的 NFC 只能读卡：读卡器看不到这些卡」。
  5. 回到待机界面，亮屏、不锁，把写了网址的标签贴在手机背面，慢慢挪，找到读得到的位置（记下在背面哪儿、隔多远还读得到）。弹出「NFC 标签」后按 OK：浏览器打开这个网址（Wi-Fi 或移动数据连着时页面要载入）。回待机。
  6. 标签一直贴着：不再弹。拿开两秒以上再贴：再弹一次，这次按返回键关掉。
  7. 换写了文字的标签：弹出那段文字（中文显示正常），底下一行是「OK 或返回键关闭」。有 Type 4 卡的话也贴一次。
  8. 息屏时贴：不弹。亮屏但锁着（息屏后锁上的，[31](31-lock-and-biometrics.md) §2.1）时贴：不弹。解锁以后拿开再贴：弹。
  9. 可选：卡包 › 添加门禁卡，贴门禁卡，记下读不读得到（读到时提示起名，读不到时 20 秒后说没有卡）。不保存也行。
  10. 取日志：

      ```
      journalctl -u phone-display -b | grep 'nfc tag'
      journalctl -u phone-nfcd -b | grep -v '^-- '
      ```

- 应该：
  - 第 2 步：`nxp_nci_i2c`、`nxp_nci`、`nci`、`nfc` 四个模块都在，有 `nfc0`，`nxp-nci_i2c` 下面绑着一个 `<总线>-0028`，dmesg 没有 `nxp-nci` 的错误；nfcd 的日志第一行是 `kernel NFC device nfc0 (nxp-nci_i2c) on /run/phone/nfcd.sock`，`active (running)`，没有反复重启。
  - 第 3 步：`PrivateNetwork=no`；`RestrictAddressFamilies` 是 `AF_UNIX`、`AF_NETLINK`、`AF_NFC` 三个，没有别的（`AF_INET`、`AF_INET6`、`AF_PACKET` 都不能有：nfcd 解析的是谁都能贴上来的标签，不能上网）；`DropInPaths` 是 `/usr/lib/systemd/system/phone-nfcd.service.d/netlink.conf`；标签照样弹出。
  - 第 5–8 步：贴上一两秒内弹出；Shell 的日志每贴一次一行 `nfc tag <UID>: 1 records, link true`（文字标签 `link false`），一直贴着不多出行；nfcd 的日志里没有 `looking for tags:` 和 `NDEF:` 的错误。
- 记到：本节、第 3 步对上了的话 [24](24-sku-framework.md) §8.4 和 [30](30-nfc.md) §8.4 里 drop-in 的「未上真机」、[30](30-nfc.md) 的状态行和 §8.4「未上真机、未核实」的各条（读到标签了没有、读全了没有、能读的距离、门禁卡读不读得到）、[24](24-sku-framework.md) §6.1 的 NFC 一条、[13](13-prototype.md) §5 里「NFC 标签」那一行；读到标签以后，板子文件 `unverified` 里删掉 `nfc`。标签和门禁卡的 UID 不写进文档。
- 不行的时候，照下面分清是哪一段，把第 2、3、10 步的输出交给机主：
  - 没有 `nfc0`、模块都在：探测失败，看 dmesg 的错误码；`find /sys/firmware/devicetree/base -name 'nfc@28'` 看设备树里有没有这个节点。模块不在：`modprobe nxp_nci_i2c`，记下报错（锁定模式下没签名的模块不让加载）。
  - nfcd 反复重启，日志写 `address family not supported by protocol`，或者 `nfc` 模块在却写 `the kernel has no NFC subsystem`：nfcd 还关在共用单元的沙箱里，第 3 步的 `DropInPaths` 里没有 `netlink.conf`，镜像不是按这台手机的 SKU 构建的（`PHONE_SKU_NFC_NETLINK`，[24](24-sku-framework.md) §3）。
  - nfcd 反复重启：日志写 `the kernel has no NFC subsystem`（`nfc` 模块没加载）、`no nfc device`（30 秒里没等到 `nfc0`）或 `nfc device nfc0: up:` 后面的错误（控制器没初始化，连同 dmesg 交上来）；`journalctl -u phone-nfcd -b` 里第一条错误最要紧。
  - nfcd 正常、一直读不到标签（Shell 的日志里没有 `nfc tag`）：射频没起来。先查参考时钟（[30](30-nfc.md) §8.4）：`mount -t debugfs none /sys/kernel/debug`、`grep -i bb_clk /sys/kernel/debug/clk/clk_summary`，记下 `ln_bb_clk` 几个时钟的开关；dmesg 里 `nci` 的超时。
  - 读到了 UID，没有内容（`0 records`）：nfcd 日志里 `tag <UID>: NDEF:` 那一行写着 Type 2 的哪一页 `READ` 出错，或者 Type 4 的哪条命令出错；换一张别家的标签再试一次。
- 不要：在这台手机上写标签（nfcd 不写，别的工具也别装）；`rmmod` 正在用的 NFC 模块（nfcd 会退出、由 systemd 重启，日志就乱了）；拿银行卡、交通卡来试（nfcd 会给 ISO-DEP 的卡发一条 NDEF 的 SELECT，不扣钱，但没必要）。

### 14.35 相机：取景、拍照和扫码（整机；报告 011 上开机认出了三个摄像头，取景、拍照、扫码**未上真机**）

6T 有三个摄像头：后置的主摄 IMX519 和第二个 IMX376K（各带一个对焦马达 LC898217XC），前置的 IMX371（定焦，四合一的像素）。它们都接在 CAMSS 上，传感器和马达挂在它的 CCI 总线上；镜像内核的设备树（`sdm845-7.1-rc1-r0`）里都有，驱动是 sdm845-mainline 的。CAMSS 的 ISP 没有 Linux 驱动，Kario 和 Nura 一样用 libcamera 0.8.0 的 simple 管线和软件 ISP：去马赛克在 GPU 上，曝光和白平衡在 CPU 上。补丁和调校文件也照 Nura 的来：两个补丁，第二个把 IMX371 的四合一像素按 2×2 读，没有它前置的颜色是错的；三个传感器的调校文件（黑电平、颜色矩阵）。这些在 kario 钉的 kario-bsp（`yocto/kas/phone-fajita.yml`）的相机部分里（内核选项、libcamera 的 append、机器装的包）。报告 011 的镜像里有：开机时 phone-mediad 列出 `camera: front imx371 (…)`、`camera: back imx519 (…)`、`camera: back imx376 (…)`。没有这些的旧镜像里 mediad 照旧用 vivid。

mediad 自己不链接 libcamera，只在要帧时起 `/usr/lib/phone/bin/phone-camerad`：取景框、扫码、视频通话的本地画面。它经 `phone-sandbox` 用助手策略（[24](24-sku-framework.md) §8.4、[17](17-app-sandbox.md) §2）：自己的 uid 9900，组是 video；网络命名空间是空的；Landlock 只许打开相机的设备节点（`/dev/media*`、`/dev/video*`、`/dev/v4l-subdev*`、`/dev/dma_heap/*`、`/dev/udmabuf`）和 GPU 的渲染节点；加上 seccomp。`/dev/dma_heap/*` 由 phone-camerad 的 udev 规则交给 video 组。帧是竖着的 1200×1600、每秒 15 帧（照传感器的 `rotation` 转过来），经一块封住的共享内存交给 mediad，取景框按自己的大小裁中间。拍照存整幅 1200×1600 的 JPEG，等到第 8 帧以后才拍，那时曝光已经稳住。没人看 3 秒后 mediad 关掉它，摄像头断电；换前后摄像头时，前一个还有人看就再等 1 秒。对焦是 phone-camerad 自己做的（simple 管线不管对焦）：照画面的清晰度把镜头先粗后细扫一遍；画面清晰度掉到一半以下时再扫，扫码试了 12 次读不出时也再扫。后置有两个，用的是设备树里排在前面的 IMX519。mediad 启动时 phone-camerad 一个也没列出来（摄像头的驱动还没探测完）时，一分钟内每 5 秒再列一次，这期间用合成的画面；一分钟后还没有，才用 V4L2 的摄像头（vivid）：V4L2 的摄像头一打开就一直出帧，到 mediad 退出。

- 跑（整机，§13.5 以后，连着 USB 控制台，§7）：
  1. 驱动：`lsmod | grep -e camss -e imx -e lc898217xc -e cci`，`dmesg | grep -i -e camss -e imx519 -e imx376 -e imx371 -e lc898217 -e cci`，`cat /sys/class/video4linux/*/name | sort | uniq -c`，`ls -l /dev/media* /dev/v4l-subdev* /dev/dma_heap/ /dev/udmabuf /dev/dri/`。
  2. 不经沙箱，只看 libcamera（`cam` 在 libcamera-tools 里，bring-up 镜像装着它）：先 `systemctl stop phone-mediad`（它的 phone-camerad 开着摄像头时 `cam` 打不开），然后 `cam -l`，再 `LIBCAMERA_LOG_LEVELS='*:INFO' cam -c 1 -C 30 2>&1 | tail -40`。
  3. 经 mediad：`systemctl restart phone-mediad`（平时是套接字叫起它的，`restart` 马上起），然后 `journalctl -u phone-mediad -b | grep camera`。
  4. 相机应用：打开取景框，对着窗边、室内各看几秒；对着 30 cm 外的一页字等它对上焦；按 OK 拍照，在图片里打开这张。关掉取景框，等 5 秒，再 `journalctl -u phone-mediad -b | grep camera`。
  5. 扫码：在电脑的终端里打一个二维码（`qrencode -t ANSIUTF8 'WIFI:S:test;T:WPA;P:12345678;;'`，或者网页上的任何二维码），在支付示例里点「扫一扫」对着它；然后 `journalctl -u phone-mediad -b | grep 'scan '`。
  6. 前置：在聊天示例里和张三的会话里按 F2 视频通话，看小窗里的本地画面，再挂断；工厂测试的「前置摄像头」一项见 §14.24 第 4 步。
  7. 看沙箱：取景框开着时 `ps -o pid,user,group,args -C phone-camerad`，`cat /proc/$(pgrep -f phone-camerad | head -1)/status | grep -e Uid -e Gid -e Seccomp -e NoNewPrivs`，`ls -l /proc/$(pgrep -f phone-camerad | head -1)/ns/net /proc/1/ns/net`。
- 应该：
  1. 模块 `qcom_camss`、`i2c_qcom_cci`、`camcc_sdm845`、`imx519`、`imx376`、`imx371`、`lc898217xc` 都在；dmesg 里三个传感器都探测到了，没有 `failed`、`probe ... -110`、`-ENODEV`。`/dev/dma_heap/` 里有 `system`，也许还有 `linux,cma` 或 `reserved`，组都是 video；`/dev/dri/renderD128` 有，权限 `crw-rw-rw-`。
  2. `cam -l` 列出三个摄像头，id 是 `/base/soc@0/cci@ac4a000/i2c-bus@0/camera@10`、`.../i2c-bus@0/camera@1a`、`.../i2c-bus@1/camera@10`，型号 imx371、imx519、imx376（`cam -l` 的排列不一定是这个顺序）。`cam -c 1 -C 30` 拍到 30 帧；日志里没有 `EGL not available, falling back to CPU debayer`（有它就是 GPU 那段没起来，在 CPU 上做的），没有 `Failed to allocate`。
  3. 日志三行 `camera: front imx371 (...)`、`camera: back imx519 (...)`、`camera: back imx376 (...)`，然后什么也没有，摄像头这时还关着。
  4. 打开取景框不到 2 秒出画面，日志 `camera on: back imx519, 1200x1600 from <像素格式> <libcamera 给的大小>, orientation <度>, lens true`。竖着拿手机时画面上就是上，没转 90°，左右和实际一样；白纸是白的，不偏绿、不偏紫；从窗边转到室内，几秒内亮度稳住；字在几秒内对上焦，对上以后不再前后拉。照片在图片里是 1200×1600。关掉取景框以后日志有 `camera off after <n> frames`，`pgrep phone-camerad` 什么也没有。
  5. 几秒内读出（日志 `scan …: read a code of <n> bytes on try <k>`），支付示例说「无法识别的二维码」（它只认商户码，读出来了才会这样说）。
  6. 本地画面来自前置的 IMX371（日志 `camera on: front imx371`），颜色正常，没有一格一格的花纹。
  7. phone-camerad 的用户是 9900、组 video；`NoNewPrivs: 1`，`Seccomp: 2`；它的 `ns/net` 和 1 号进程的不一样。
- 记到：本节、[24](24-sku-framework.md) §8.4 和 [19](19-core-apps.md) 相机一行的「**未上真机**」，[13](13-prototype.md) §5 表里「相机：libcamera 的摄像头（6T）」一行（自测 `--only '^相机：libcamera'`，§14.1）。三个传感器、CAMSS 和对焦马达都对了，就把 `sku/skus/oneplus-fajita-t9.toml` 的 `optional = ["camera.*"]` 去掉。不对的地方照下面分清是哪一段：
  - 第 1 步就没有：内核或设备树的事，把 dmesg 的那几行交给机主（kario-bsp 的相机部分、`phone-fajita.cfg`）。
  - `cam -l` 没有、dmesg 却好：看 `LIBCAMERA_LOG_LEVELS='*:DEBUG' cam -l` 里 `SimplePipeline` 的那几行（管线认不认这个 CAMSS）。
  - `cam` 好、mediad 没有：`journalctl -u phone-mediad -b | grep -e camera -e phone-camerad`，有 `Permission denied`、`Operation not permitted` 就是沙箱或 udev 规则少给了东西（哪个节点）。不改沙箱，把那几行交上来。要 libcamera 更多的日志：`mkdir -p /run/systemd/system/phone-mediad.service.d && printf '[Service]\nEnvironment=LIBCAMERA_LOG_LEVELS=*:INFO\n' > /run/systemd/system/phone-mediad.service.d/lc.conf && systemctl daemon-reload && systemctl restart phone-mediad`（§14.1 的办法，重启手机就没了）。
  - GPU 那段不行（日志里有 EGL 的错，或者画面是黑的）：同一个 drop-in 再加 `Environment=LIBCAMERA_SOFTISP_MODE=cpu` 改在 CPU 上去马赛克，看画面出不出来、每秒几帧；两种都记下。
  - 画面转了 90°、上下颠倒或左右反了：记下是哪个摄像头、怎么错的，拍一张照片；改在设备树的 `rotation`，或者 phone-camerad 的转法（`camerad/src/convert.cpp`），不在 mediad 里补。
  - 颜色偏、太暗：照片交给机主，调校文件是 Nura 的、给三个传感器的是同一份。
  - 启动后摄像头一直没有，而 `cam -l` 有：`systemctl restart phone-mediad` 以后有了，就是 mediad 列的时候驱动还没探测完、一分钟内也没探测完（日志里有 `camera: phone-camerad found none in 1m0s`，接着是 vivid 那行），记下 dmesg 里传感器探测的时间。
- 不要：在 chroot 里测（Nura 的 udev 规则和服务不是 Kario 的，Nura 的内核没有 Landlock）；mediad 开着摄像头时跑 `cam`；拿 `cam` 好用当相机好用（它不经沙箱，以 root 跑）。

### 14.36 从旧手机迁移：名片、SIM 卡、经蓝牙读旧手机（整机；**未上真机**）

开发机上做完、测过的（[19](19-core-apps.md) §1 通讯录一行，[36](36-device-switch.md) §7、§8）：导入时同一个人的并进已有的联系人、导入完的结果页和「撤销这次导入」、经蓝牙读旧手机的通讯录、通话记录和短信（Kario 当 PBAP、MAP 的客户端）。在 6T 上要看的是真的文件、真的 SIM 卡和真的旧手机。6T 没有九宫格，用蓝牙键盘或触摸屏（§14.11）。

准备：一部有几个联系人、几条短信和通话记录的安卓旧手机；一张存过联系人的 SIM 卡（老手机存的，或者安卓通讯录「导出到 SIM 卡」）；电脑上一个 `.vcf`：一个 Kario 上也有的人（同名、同一个号码，另加一个邮箱）和一个新的人。先在 Kario 的通讯录里新建那个也有的人（只有名字和号码）。

1. 名片经 USB：照 §14.8 连上电脑，用浏览器（`http://10.71.0.1`）或 MTP 把 `.vcf` 拷进「文件」。通讯录里按 `/` 打「导入」，选它。应该：确认框写「里有 1 个新联系人」「另有 1 个并进同一个人的联系人：<名字>」；确认后通讯录打开「从「<文件名>」导入」，新加的 1 个、并进的 1 个；那个人的联系人页上多了邮箱。在结果页按 `u`（「撤销这次导入」），系统确认后新加的人没了，那个人的邮箱也拿掉了，名字和号码还在。
2. 名片经蓝牙：旧手机和 Kario 配对（§14.7），在旧手机的通讯录里把一个联系人经蓝牙分享给 Kario。应该：Kario 问收不收这个文件，收下后问要不要加入通讯录（「来自：<旧手机>」），确认后加入，结果页同上。记下旧手机发来的是 vCard 几（2.1 / 3.0），名字有没有乱码。
3. SIM 卡：插上存过联系人的卡（插拔照 §14.26）。先看镜像里有没有读电话簿的程序：`ls -l /usr/libexec/phone-telephonyd/sim-phonebook`；有它时 telephonyd 起来时写一行，`journalctl -b -u phone-telephonyd --no-pager | grep "phone book from"` 看得到。
   - 有（kario 钉的 kario-bsp 的 phone-qcom-phonebook，6T 的机器装它；报告 011 的镜像里有，开机时 telephonyd 记 `the SIM's phone book from /usr/libexec/phone-telephonyd/sim-phonebook`，[04](04-ui-language-telephonyd.md)「SIM 卡电话簿」）：先单独跑 `time /usr/libexec/phone-telephonyd/sim-phonebook | wc -l`，再跑一次看退出码（`/usr/libexec/phone-telephonyd/sim-phonebook >/dev/null; echo $?`，失败时 stderr 只有一行原因），只记行数、秒数和退出码，不看内容（一行是一个联系人）。再在通讯录里按 `/` 打「导入」，选「SIM 卡上的联系人」（`s`）。应该：确认框写着卡上有几个联系人，名字（中文、英文）没有乱码，号码对；确认后是结果页，Kario 上已有的人并进或算已有；再导一次都已有。名字乱码或少了联系人时记下卡是哪家的、2G 还是 4G 的卡，和那一行原因一起交给机主。
   - 没有：应该是「读不了 SIM 卡上的联系人」（ModemManager 不带 `--debug`，基带没有 AT 口）；`journalctl -b -u phone-telephonyd --no-pager | grep -i -e 'AT commands' -e 'phone book'` 里有原因，记下那一行（没有号码）。可选，看 QMI 读不读得到：`qmicli --help-uim` 核对写法后，`qmicli -p -d qrtr://0 --uim-get-file-attributes=0x3F00,0x7F10,0x6F3A` 只记有没有、`Record size` 和 `Record count`，不贴记录。
4. 经蓝牙读旧手机：设置 › 我的设备 › 从旧手机迁移 ›「经蓝牙迁移」，选那部安卓手机。应该：页面写「请在「…」上允许」，旧手机上弹出读通讯录和通话记录、读短信的请求；允许后各类有「x / y」的进度，结束后列出各类的数量，Kario 上也有的那个人算并进（「x 个已合并」）或已有；通讯录、短信、最近通话里有旧手机的东西，名字、时间、未读对得上。「撤销这次导入」后新加的都没了，并进那个人的拿掉了。记下读 N 个联系人、M 条短信用了多久，和旧手机的品牌、系统版本。
5. 可选，抓一份蓝牙日志给录下的会话（[36](36-device-switch.md) §8.2）：第 4 步之前 `command -v btmon`，有就 `btmon -w /tmp/migrate.btsnoop` 开着做第 4 步，做完 Ctrl-C。
- 记到：[19](19-core-apps.md) §1 通讯录一行里「合并、结果页、撤销」和「从 SIM 卡导入」的状态，[36](36-device-switch.md) 的状态行和 §8.2 的「**未上真机**」，[04](04-ui-language-telephonyd.md)「SIM 卡电话簿」，本节。第 3 步要交的和第 5 步的文件给机主。
- 不要：把 `.vcf`、btsnoop、qmicli 的输出放进仓库或贴出来（都有别人的名字、号码和短信）；往 SIM 卡写（`--uim-write-record` 之类）；拿不愿意的人的手机试。

### 14.37 电话、短信、数据的基本功：飞行模式、插拔 SIM 卡、没信号、发短信时来电（整机；**未上真机**）

开发机上做完、测过的（2026-11-29，[04](04-ui-language-telephonyd.md) 的「测试」两条和「紧急号码」，[13](13-prototype.md) 的自测表）：模拟基带上通话中取出 SIM 卡、失去信号、开飞行模式，通话以「断开」结束，电话说「通话已中断」；没有 SIM 卡、没有网络时拨号和发短信，Shell 用用户的语言说为什么；发短信时来电；模拟的 ModemManager 上没有 SIM 卡时拨紧急号码（以前飞行模式下一直不拨出，修好了）、没有 SIM 卡时飞行模式关掉射频（以前失败的基带照样全功率开着，修好了）、通话中失去信号和开飞行模式时通话以「断开」结束（以前报成对方挂断）、发长中文短信时来电。这里看真的基带和网络是不是这样。§14.6 的电话、短信、彩信几项先做完。

准备：整机镜像，能用的卡（中国移动），第二部手机当对方（第 6 步要第三部），USB 控制台的 SSH（§7）。记下时间 `date '+%F %T'`，另开一个 SSH：`journalctl -f -u ModemManager -u phone-telephonyd -u phone-smsd`。

1. 移动数据连着时开关飞行模式：关掉 Wi-Fi，浏览器打开一个网页。长按电源键选「打开飞行模式」。应该：状态栏 ✈，`mmcli -m any | grep -E 'state|power'` 是 `disabled`、`low`，`ip addr show qmapmux0.0` 没有地址。再关掉：一分钟内状态栏有信号，网页能刷新。记下从关飞行模式到网页打开的秒数。
2. 通话中开飞行模式：第二部手机打过来，接听，说两句，开飞行模式。应该：通话断掉，电话说「通话已中断」，第二部手机那边也断了；关掉飞行模式后打给第二部手机能通。
3. 通话中拔出 SIM 卡（卡托）：打给第二部手机，接通后拔出卡托。应该：通话断掉，电话说「通话已中断」，状态栏「无 SIM 卡」（ModemManager 可能删掉基带再建一个，状态栏 30 秒内跟上，§14.26）；拨 10086 说「没有 SIM 卡，只能拨打紧急号码」；发短信说「没有 SIM 卡，短信没有发出」，短信标「未发出」。插回卡托：一分钟内信号回来（PIN 锁开着时先要 PIN），在短信里重发那一条，对方收到。
4. 没有 SIM 卡时的紧急号码，只看条件，不拨：卡托拔着，`mmcli -m any | grep -E 'state|reason'` 是 `failed`、`sim-missing`，`mmcli -m any --voice-list-calls` 不报错（失败的基带上 Voice 接口还在，telephonyd 就在它上面拨）。没卡时的飞行模式在第 9 步。
5. 失去信号又回来：通话中走进电梯或地下车库，到信号没了（状态栏「无服务」）。应该：通话断掉时电话说「通话已中断」或「通话失败：…」（记下哪个，和 `journalctl -u phone-telephonyd` 里那一路结束的那一行）；说「对方已挂断」的话，是通话在 ModemManager 报出没有注册之前就结束了（telephonyd 靠注册认断开，[04](04-ui-language-telephonyd.md)「通话」一条），记下来，连同 `journalctl -u ModemManager` 里那几秒的注册状态。没信号时拨号、发短信：ModemManager 上 telephonyd 先拒绝（§14.43），电话说原因（如「通话失败：附近没有网络」），记下电话和短信说的是什么、要多久才说。回到有信号的地方：记下多少秒后状态栏有信号、移动数据回来（`ip addr show qmapmux0.0` 有地址），重发那条短信，对方收到。
6. 两路通话：和第二部手机通话中，第三部手机打进来。应该：系统来电界面写着「接听后和 … 的通话保持」，按通话键接听后原来的保持；`o` 来回切换，两边听到的是对的人；挂断一路后另一路还在，`h` 恢复。再试一次：通话中按挂断键拒接第三部的来电，回到原来的通话。
7. 长的中文短信，两个方向：给第二部手机发一条 150 个汉字左右的中文短信（输入框下写「… · 3 条」）。应该：对方收到的是一整条（不是三条）、没有乱码、顺序对；开了送达回执的话 Kario 上标「已送达」。第二部手机回一条同样长的中文短信：Kario 上收到一整条，通知里也是一条。
8. 发短信时来电：发一条长中文短信，按下发送的同时让第二部手机打过来（事先拨好号、等这边按发送）。接听，说两句挂断。应该：短信照样发出（对方收到一整条）、通话正常，两边都不报错；`journalctl -u phone-telephonyd` 里没有那条短信的 `failed`。
9. 没有 SIM 卡时的飞行模式（**未上真机**）：关机拔出卡托再开机（或者拔出后等状态栏「无 SIM 卡」），`mmcli -m any | grep -E 'state|reason|power'` 是 `failed`、`sim-missing`、`power state: on`。打开飞行模式，十秒后再看：应该 `state` 还是 `failed`，`power state: low`（射频关了；telephonyd 对失败的基带直接 `SetPowerState` 到低功耗，[04](04-ui-language-telephonyd.md)「射频与移动数据」），ModemManager 的日志有 `power state updated: low`，`journalctl -u phone-telephonyd` 里没有 `powering the radio down:`。关掉飞行模式：`power state: on`，`state` 还是 `failed`。记下每次的 `power state`；如果开着飞行模式时还是 `on`，或者 `mmcli -L` 里基带的编号变了（ModemManager 删掉基带又建了一个），记下来和那几行日志。插回卡托，一分钟内信号回来。
10. 飞行模式和 Wi-Fi 开关一起动（2026-12-04 起，[11](11-platform-architecture.md) §16「飞行模式」一条；**未上真机**）：Wi-Fi 开着、连着网络，打开「设置 › Wi-Fi」。长按电源键选「打开飞行模式」，菜单一关就按一下 Wi-Fi 页上的开关。应该：「飞行模式已打开」出来以后，Wi-Fi 是按完那一下页面上显示的样子，十秒后还是那样；关掉飞行模式，Wi-Fi 还是那样（开着的话连回那个网络）。做三次，开和关都要有。再关掉 Wi-Fi、打开飞行模式，等「飞行模式已打开」出来；从电源菜单关掉飞行模式，菜单一关就打开 Wi-Fi。应该：Wi-Fi 开着、连上网络，不会被关回去。也做三次。以前这两种都可能停在别的样子（飞行模式最后一下盖掉用户的开关）。不对的那次留下 `journalctl -u phone-display | grep 'airplane mode'` 的那几行。紧急呼叫中拒绝打开飞行模式的那种要真的拨紧急号码，不试。
11. 没有 SIM 卡时的紧急号码按国家（2026-12-06 起，[04](04-ui-language-telephonyd.md)「紧急号码」「ModemManager 和紧急号码」两条；只看，不拨；**未上真机**）：卡托拔着、状态栏「无 SIM 卡」以后，`systemctl show ModemManager -p Environment` 里应该有 `MM_EMERGENCY_NUMBERS_FILE=/run/phone/emergency-numbers`；`cat /run/phone/emergency-numbers` 应该一行一个，有 112、911、110、120、119、122（在中国）；`journalctl -u phone-telephonyd | grep -E 'emergency numbers|networks within reach'` 应该有 `networks within reach: MCC 460` 和 `emergency numbers 112 911 110 120 119 122 (CN's, from a network within reach)`。如果是 `no networks within reach from ModemManager (…)`，后面跟着 `from the last network seen` 或 `from the region`，记下这几行：基带没卡时不报小区，或者镜像里没有补丁 0018（这时国家按上次注册的网络或地区定，120 还是紧急号码，换了国家就不对了）。`mmcli -m any --get-cell-info` 只记下有没有 `operator id` 那一行和它的值（不记小区号、位置码）。再左软键、`*` 锁上键盘，打 120：屏上应该是「紧急号码 120 · 按通话键拨打」；**不要按通话键**，按挂断键回到待机，左软键、`*` 解锁。插回卡托，一分钟内信号回来。120 在没卡时能不能真的拨通（基带当不当它是紧急呼叫）不试：会接到真的急救中心。
- 记到：[04](04-ui-language-telephonyd.md)「紧急号码」一条的「未上真机」「未验证」，「射频与移动数据」一条没插卡时的飞行模式，[11](11-platform-architecture.md) §16「飞行模式」一条，本节；第 1、5 步的秒数，第 5 步电话和短信说的话（说的是英文原话或不清楚时，交给机主，Shell 那边可以再翻），第 9 步的 `power state`，第 10 步哪一种、第几次不对，第 11 步的那几行日志和 `operator id`（[04](04-ui-language-telephonyd.md)「ModemManager 和紧急号码」一条的「未上真机」）。
- 不要：拨紧急号码（112、110、119、120 都会真的接到应急部门）；在开车或别人要用电话时试；把日志里的号码、IMSI、ICCID 贴出来。

### 14.38 两小时的浸泡（整机；**未上真机**）

QEMU 上的两小时见 [40](40-testing.md) §11：140 轮，每分钟采一次每个进程的 RSS、描述符、线程和 Shell 的 goroutine，没有判定为泄漏的增长。6T 上要看的是同样的曲线在真的内核、真的内存和 8 个核上是不是也平。镜像跑完会关机，`/tmp` 里的样本跟着没了，所以边跑边经 USB 拷回电脑。

1. 在电脑上把启动镜像的命令行里的 `phone.gui=1` 换成 `phone.soak=140`（不起平常的 Shell，浸泡的 Shell 自己起服务），只用 `fastboot boot` 起这一次，什么也不写进手机（§5 的 `boot-with`；`~/kario-images` 是刷进手机的那次构建的镜像目录，A/B 布局再加 `--layout ab`）：

   ```
   yocto/fajita-flash.sh -d ~/kario-images -n boot-with -phone.gui=1 phone.soak=140    # 只打印新的命令行
   yocto/fajita-flash.sh -d ~/kario-images boot-with -phone.gui=1 phone.soak=140
   ```

   打印出来的命令行里没有 `phone.gui=1`，最后一个词是 `phone.soak=140`，别的词和镜像里的一样、顺序不变。

2. 开机后照 §7 连上 USB 网络，在电脑上每 5 分钟拷一次，手机关机时循环自己停：

   ```
   while sleep 300; ssh root@172.16.42.1 'cat /tmp/soak-samples.csv' > ~/fajita-soak.csv.new; do
     mv ~/fajita-soak.csv.new ~/fajita-soak.csv
     ssh root@172.16.42.1 'cat /tmp/soak-report.txt 2>/dev/null; tail -5 /tmp/soak.out' > ~/fajita-soak-tail.txt
   done
   ```

3. 在电脑上（仓库里）：`sh yocto/meta-phone/recipes-phone/phone-fw/files/soak-boot.sh report ~/fajita-soak.csv 0 > ~/fajita-soak-report.txt`。
- 应该：两小时左右关机（140 轮；QEMU 上 2 小时，6T 应该更快）；`~/fajita-soak-tail.txt` 里没有 `FAIL`；报告里每行是 `ok`、没有 `GROWTH: FAIL`；Shell 的 goroutine、各进程的描述符和线程不涨；服务的 RSS 在前 20 分钟涨一点然后平（QEMU 上 phone-smsd 两小时涨约 3.5 MB、越来越慢，phone-telephonyd 在通话记录满 200 条之前一直涨，见 [40](40-testing.md) §11）。2026-11-30 起一轮里还有设置滚到底再回来、闹钟、相机的取景框（等 5 帧，不拍照）、支付示例和应用商店（[40](40-testing.md) §14.1）：相机在这台手机上出不了帧时，`soak.out` 里失败的是「the camera's viewfinder」那一段，把那几行交给机主，别的段照样看。
- 记到：[40](40-testing.md) §11 加一小段「一加 6T」（轮数、用时、各进程的起点和终点、趋势），[13](13-prototype.md) 的 `make yocto-soak` 一行；中文和英文一起改。曲线不平的进程，把它那几列和 `fajita-soak-tail.txt` 交给机主。
- 不要：带着 `phone.gui=1` 跑（两个 Shell 抢一块屏）；把改过命令行的镜像写进手机（`fastboot flash`；`boot-with` 什么也不写，下次开机又是平常的 Kario）。

### 14.39 渲染器的内存和闲着时的醒来（整机；**未上真机**）

开发机上量的和改的见 [37](37-motion.md) §2.7：熄屏以后渲染器不再醒，亮着闲着时只为下一个看得见的变化醒，字体只读映射。6T 上要看：同样的屏上醒来几次；熄屏时是不是真的不醒（真面板关了以后翻页事件还来不来，开发机上看不到）；用了几轮以后常驻内存停在哪；GPU 路径上纹理另占多少。整项**未上真机**。

- 跑（整机，§14.1 的 `$W`，`ssh root@172.16.42.1`）：
  1. 先把设置里的熄屏时间调到最长，插上充电线。找到屏上的渲染器（Shell 的快照渲染器带 `--headless`，不算），定义一个量 N 秒的函数：60 s 里醒来几次（所有线程的自愿上下文切换）、用了多少 ms 的 CPU，再加上常驻内存：

```
p=$(for q in $(pidof renderer phone-paint); do tr '\0' ' ' < /proc/$q/cmdline | grep -q -- --headless || echo $q; done | head -1)
n() { cat /proc/$p/task/*/status | awk '/^voluntary_ctxt_switches/ {n += $2} END {print n}'; }
c() { cat /proc/$p/task/*/schedstat | awk '{n += $1} END {print n}'; }
w() { a=$(n); b=$(c); sleep "$1"; echo "$1 s: $(($(n) - a)) wake-ups, $((($(c) - b) / 1000000)) ms CPU"; grep -E 'VmRSS|VmHWM|RssAnon|RssFile' /proc/$p/status; }
```

  2. 亮着闲着，各量一次：待机界面不动（拔掉充电线）`w 60`；短信 › 新短信，光标在号码框里闪 `w 60`；插上充电线回到待机（没充满时电池在动）`w 60`；让第二部手机打过来，响着时 `w 20`，挂断。
  3. 熄屏：插着线，按电源键熄屏，马上 `w 60`；这 60 s 里让第二部手机发一条短信。完了 `journalctl -b -o short-precise --since -2min | grep -i -e suspend -e sleep` 看这段时间里挂起过没有。
  4. 用一阵：通讯录、短信、设置、图库（看几张照片）各进出两遍，回到待机，`grep -E 'VmRSS|VmHWM|RssAnon|RssFile' /proc/$p/status`；再各两遍，再看一次。然后 `phone-shell --dump`，`grep -o '"wakes": *[0-9]*' /run/phone/paint-stats.json`（这次 Shell 起来以来没有消息时醒来的次数）。
  5. 熄屏以后的内存（**未上真机**）：第 4 步之后进出一次通讯录，`grep VmRSS /proc/$p/status`；按电源键熄屏，等 2 s，再 `grep -E 'VmRSS|RssAnon' /proc/$p/status`，`phone-shell --dump` 后 `grep -o '"pictures": *{[^}]*}' /run/phone/paint-stats.json`（熄屏时还留着的整屏图，按谁留着，字节）。
  6. GPU 路径（可选，照 §8.1 的 `gpu.conf` 设 `PHONE_PAINT_GPU=1`，重启 `phone-display`）：再做第 4 步，加上 `for f in /proc/$p/fdinfo/*; do grep -H '^drm-' "$f"; done`（内核给的话，`drm-total-*`、`drm-resident-*` 是这个进程的 GPU 内存）。完了删掉 drop-in，`systemctl daemon-reload`，重启 `phone-display`。
- 应该：待机不动的 60 s 里只有分钟变的那一两次；光标、充电的电池 60 s 里 120–240 次（每次变化一两次），CPU 不到 200 ms；来电的脉动 20 s 里 640–1300 次（6T 的缩放 4.5，[37](37-motion.md) §2.7 的 1080×2340 一行）；熄屏的 60 s 里只有收消息的那几次（短信来时 Shell 发来的帧），没有每秒几十次的；第 4 步第二次和第一次的 `VmRSS` 差不多（不再一遍遍涨），不超过 140 MB 左右，`RssFile`（字体和程序）在 15 MB 上下；第 5 步熄屏以后 `VmRSS` 少 40–60 MB（[37](37-motion.md) §2.7：留给下一段转场的 3 张整屏、面板缓冲的 2 份拷贝、备用的段），`pictures` 里只有 `layers`、`bands` 不是 0。
- 记到：本节；[37](37-motion.md) §2.7 加一段「一加 6T」写这些数（日期、镜像）；中文和英文一起改。熄屏时还在一秒几十次地醒：照 §14.1 的 drop-in 开 `PHONE_PAINT_TRACE=1`，再熄屏一次，把 `/run/phone/gui.log` 里熄屏前后的行交上来。常驻内存一遍遍涨：记下每遍以后的 `VmRSS` 和 `RssAnon`，和 `cat /proc/$p/smaps_rollup` 一起交给机主。
- 不要：在自测、`bench` 跑着的时候量；把 trace、GPU 的 drop-in 留着。

### 14.40 存储空间满了（整机；**未上真机**）

开发机上做完、测过的（[19](19-core-apps.md) §1.6）：可用空间少于 5%（最多 500 MB）时「设置 · 存储空间不足」、少于 50 MB 时「设置 · 存储空间已满」，腾出空间后通知自己消失；装不下的应用被拒绝并写明原因；phone-smsd 的日志写到一半磁盘满了时不留下写了一半的行；存不下的短信留在 telephonyd，「有短信还没收下」，腾出空间后 30 秒内自己来；相机放不下照片时不打开取景框。在 6T 上要看的是真的 userdata 分区写满时手机还好好的。准备：USB 控制台的 shell（§14.8），另一部能发短信的手机。先 `df -B1M /var/lib/phone` 记下可用的 MB 数（`Available`；ext4 给 root 留的那部分不在里面，root 写的填充文件能写进去，所以下面都按 `Available` 算）。

1. 快满：`fallocate -l <可用的 MB 数减 300>M /var/lib/phone/fill`。30 秒内应该：横幅和通知中心里有「设置 · 存储空间不足」，写着「… 可用，共 …」和「占用最多的：」（填充文件在状态目录的顶层，算「系统」）。`journalctl -b -u phone-display --no-pager | grep "storage:"` 有一行级别 1。
2. 满了：`rm /var/lib/phone/fill`，再 `fallocate -l <可用的 MB 数减 30>M /var/lib/phone/fill`。应该：换成「设置 · 存储空间已满」；在应用商店装一个没装过的应用，在确认框之前就提示「存储空间不够：… 可用，大约需要 …」。
3. 一点不剩：`dd if=/dev/zero of=/var/lib/phone/fill2 bs=1M` 直到报 `No space left on device`。从另一部手机发一条短信过来。应该：手机不崩溃、Shell 不重启（`systemctl status phone-display phone-smsd` 的启动时间不变）；`journalctl -b -u phone-smsd --no-pager | grep "not stored"` 有这条短信，只有一行（不是每 30 秒一行）；横幅和通知中心里有「短信 · 有短信还没收下」；短信应用里没有它（不是乱码、不是空的一条）。打开相机按 OK：不打开取景框，提示「无法拍照：存储空间不够：… 可用，大约需要 …」。
4. 腾出空间：`rm /var/lib/phone/fill /var/lib/phone/fill2`，不重启任何服务。30 秒内应该：「存储空间已满」的通知自己消失；短信自己来了，只有一条、内容对、有新短信的通知，「有短信还没收下」消失；第 2 步的应用能装上；相机能打开取景框。再 `systemctl restart phone-smsd`，短信还在、没有多出来。
5. 彩信（运营商开着彩信、§14.6 里的彩信能收时才做）：照第 3 步写满，从另一部手机发一条带图片的彩信。应该：「有短信还没收下」；`journalctl -b -u phone-smsd --no-pager | grep "not downloaded"` 有一行。照第 4 步腾出空间，30 秒内彩信下载下来、图片能看。
- 记到：[19](19-core-apps.md) §1.6 的状态，[13](13-prototype.md) 的「存储空间快满了」「存储空间满了不能拍照」两行，本节。phone-smsd 和 phone-display 的日志里和存储有关的行给机主。
- 不要：在 `/var/lib/phone` 以外的分区上写满（系统分区是只读的，`/tmp` 是内存）；做完不删填充文件。

### 14.41 断电不坏状态：写到一半重启（整机；**未上真机**）

开发机上做完、测过的（[11](11-platform-architecture.md) §17，第一到第七轮）：状态文件整份写（临时文件、fsync、改名、fsync 目录），坏了照副本读；相册收进的视频、换机收下的文件、小程序的安装在列出或换上之前 fsync；启动状态和槽的描述改名之前 `sync`。单元测试里的「断电」是让写停在一半（限制文件大小、停在每一步之后）；QEMU 上真的断过电（`sysrq b`，[11](11-platform-architecture.md) §17「QEMU 上真的断电」，2026-12-12 ✓）：页缓存丢了以后 ext4 照 fsync 的顺序留下了文件。QEMU 的虚拟盘不丢已经交给它的写，UFS 自己的写缓存是不是也照这个顺序，只有真机答得了。6T 的电池拔不下来，用两种不同步的重启代替：`sysrq` 的 `b`（内核不写回页缓存就重启，存储一直有电，[25](25-system-update.md) 的断电测试也用它），和按住电源键到 PMIC 复位（§14.10「按住电源键不放」；复位时存储断不断电**未验证**）。

准备：这棵树合并这项以后构建的整机镜像（§13.5 走完）；`phone-abslot status` 里这次的槽 `successful`（§14.13：标过成功的槽，不同步重启不往下数次数）；`ls /proc/sysrq-trigger` 在。

1. 存着就重启：设置里改三样（比如熄屏时间、铃声、一个应用的一项权限），改完最后一样立刻在 USB 控制台（§7）`echo b > /proc/sysrq-trigger`。起来以后每一样是改之前的或改之后的，没有回到默认值的。做三次，每次最后改的不一样。
2. 写大文件时重启：照 §14.8 连上电脑，经浏览器（`http://10.71.0.1`）往相册传一段 200 MB 以上的视频，进度过半时 `echo b > /proc/sysrq-trigger`。起来以后打开相册：要么没有这段视频，要么有、放得完、大小和电脑上的一样；没有放不出来的、0 字节的条目。`journalctl -b --no-pager | grep 'media: removed'` 应该有一行（被打断的拷贝删掉了）。
3. 第 1 步再做一次，这次不用 `sysrq`，改完按住电源键直到手机复位（记下按了几秒）。
4. 每次起来以后：
   - `journalctl -b --no-pager | grep -e 'read the copy' -e 'damaged' -e 'cut short'`：记下每一行（哪个文件照副本读了、哪个挪成了 `.damaged`）。照副本读是预料之中的；挪成 `.damaged`、两份都坏了的，要连同前面在做什么一起记下。
   - `find /var/lib/phone /var/lib/slots -name '.*.tmp' -o -name '.copy-*' | wc -l`：被打断的写入留下的临时文件，下一次写同一个文件时删掉；只记个数。
   - `phone-abslot status`：还是这个槽、`successful`。
   - 启动状态和当前槽的描述（initramfs 每次开机写，`keep_booted`，第七轮）：`cat /var/lib/slots/boot` 是四行（`slot=`、`good=`、`tries=`、`booted=`，`booted` 是 `phone-abslot status` 说的这个槽），后面一行 `md5=`（发布了 kario-bsp 的 bootstatecopy 补丁以后；[25](25-system-update.md) §1.1），`cmp /var/lib/slots/boot /var/lib/slots/boot.bak` 没有输出；`grep -c '^root_hash=[0-9a-f]\{64\}$' /var/lib/slots/rootfs_<这个槽>.verity` 是 1。`ls /var/lib/slots/*.new` 有的话记下名字（写到一半被打断的，下次开机再写）。
5. QEMU 上的断电测试在手机上（`make yocto-statecut-test` 做的，[11](11-platform-architecture.md) §17「QEMU 上真的断电」）：USB 控制台里 `phone-statecut check /var/lib/phone/statecut`，最后一行是 `next: <点>`；接着 `phone-statecut cut /var/lib/phone/statecut <点>`：它用 `statefile` 写完一轮，在下一轮的这一处 `sysrq b`，手机重启。起来以后先做第 4 步，再 `phone-statecut check /var/lib/phone/statecut`，记下每一行（`cut <n> (<点>): …`，最后一行之前是 `PASS` 或 `FAIL (…)`），照最后一行的 `next:` 再 cut。七次以后最后一行是 `done: 7 cuts`；然后 `rm -r /var/lib/phone/statecut`。`FAIL` 里说 `the cut lost no page cache` 的，那次重启没丢页缓存，不算数；别的 `FAIL` 照原样记下，连同那次 cut 的点。
- 记到：[11](11-platform-architecture.md) §17 第六轮那几条、「换应用的代码」「启动状态和槽的描述」和「QEMU 上真的断电」里的「**未上真机**」、本节；照副本读、挪开的文件名和次数，第 5 步每次 `check` 的输出，交给机主。
- 不要：在第 1 步改锁屏 PIN 码或家长 PIN 码（两份都坏了要清除手机，[11](11-platform-architecture.md) §17「没做的」）；在系统更新进行时重启（§14.13、[25](25-system-update.md) 另有自己的断电测试）；把日志里的文件内容贴出来。

### 14.42 系统服务被杀（整机；**未上真机**）

开发机上做完、测过的见 [40](40-testing.md) §12：Shell 在 telephonyd、audiod 重启后对上新进程，mediad 丢了播放器时视频算播放失败，网络通话随开着它的 mediad 一起结束，拼到一半时 imed 走了、接着按的键不交给输入框。手机上服务由 systemd 管（`Restart=on-failure`，smsd 是 `always`），要看的是真的基带、声卡和解码器上，systemd 重启它们以后用户看到什么。经 USB 控制台或 SSH（§7）；准备另一部能打电话、收短信的手机。每一步这样杀，再看重启了：

```
systemctl kill -s KILL phone-<服务>.service
systemctl show -p NRestarts -p ActiveState phone-<服务>.service
```

1. 通话中杀 telephonyd：给另一部手机打电话，接通后杀 `phone-telephonyd`。新进程起来时基带那头的通话可能还在（ModemManager 管着）。应该是两种之一：通话页照旧（新进程还有这通电话），或者 8 秒内拨号器写「通话失败：电话服务停止了」、状态栏没有「● 通话」。记下是哪一种，对方那头断没断；对方没断而 Kario 写失败了，记下来（挂不掉的通话，要在 telephonyd 里认回基带上的通话）。
2. 来电响铃时杀 telephonyd：另一部手机打来，响铃时杀。应该：来电界面走开、铃声停、有「电话：未接来电」的通知，或者照常响、接得起。记下哪一种。
3. 来电响铃时、通话中杀 audiod（`phone-audiod`，套接字激活，下一次用时 systemd 起它）：应该 8 秒内铃声或通话声回来；记下断了几秒，对方听不听得到。通话中这样杀 3 次（等声音回来再杀下一次），每次都要回来，挂断后没有声音留下：开发机上 Shell 以前偶尔没把新进程里的通话声算进自己的那份（[40](40-testing.md) §6，2026-12-04 改了），手机上**未上真机**。
4. 放音乐时杀 audiod：音乐页写「已停止」，没有声音；OK 接着放。
5. 放视频时杀 mediad：图片里放示例视频，杀 `phone-mediad`。应该：视频页写「无法播放：媒体服务停止了」，OK 重新打开、接着放。
6. 发短信时杀 smsd、telephonyd（各一次）：给另一部手机发短信，按发送后马上杀。应该：对方收到一条（不是两条，也不是没有）；会话里这条最后是已送达、已发出或未发出，记下用了多久（telephonyd 交给基带后被杀的那种，最长约 4 分钟后才算未发出，[40](40-testing.md) §12.4）。
7. 付款确认时杀 keystored：支付示例转账的系统安全确认框开着时杀 `phone-keystored`，再输支付密码。应该：照常付款；设置里的设备可信、指纹都还在。
8. displayd：杀 `phone-displayd`。6T 的屏只有 60 Hz，设置里没有「刷新率」一行（§14.2），看的是它回来：几秒内 `journalctl -b -u phone-displayd --no-pager | tail -5` 又报 `panel …, rates [60]`，屏幕不黑、不闪，按键、转场照常。
9. 推送时杀 pushd：另一部手机给聊天示例发消息的同时杀 `phone-pushd`。应该：消息照常到，最多晚一次重连。
10. 网络通话时杀 mediad：聊天示例里给张三打视频通话（前置摄像头经 phone-camerad），通话页有画面后杀 `phone-mediad`。应该：8 秒内聊天示例写「通话断了：媒体服务停止了」、回到会话，状态栏没有「● 通话」，听筒没有声音留下；`journalctl -b -u phone-display --no-pager | grep 'phone-mediad went away'` 有一行。再打一次，接得通（新的 mediad 重新开摄像头）；记下摄像头有没有卡住（camerad 那头的会话随 mediad 断了）。
11. 收短信时杀 smsd：另一部手机发一条短信，状态栏一出新短信的提示就杀 `phone-smsd`。应该：短信里这条只有一条（不是两条，也不是没有），有通知；`journalctl -b -u phone-smsd --no-pager | grep pending` 看新进程从 telephonyd 接回了几条。
12. 找标签时杀 nfcd：6T 只读卡（§14.34，内核的 NFC 子系统；应用读卡的会话和「NFC 服务停止了」的提示只在模拟控制器上测过，[40](40-testing.md) §12.2）。亮屏、解锁，贴着 §14.34 写了网址的标签时杀 `phone-nfcd`。应该：`systemctl show -p NRestarts phone-nfcd.service` 加了一，`journalctl -b -u phone-nfcd --no-pager | tail -5` 看新进程又找到控制器；拿开标签再贴，几秒内弹出「NFC 标签」。
13. 拼到一半时杀 imed（`phone-imed`，套接字激活）：在通讯录「新建联系人」的姓名框里（不会发给谁）先打两个字上屏，再拼下一个字，候选栏出来后杀 `phone-imed`，按一下退格。应该：上屏的两个字还在（不少一个），拼着的拼音少了最后一个字母、候选栏还在（内置引擎接着拼这个词，候选的次序可能变了），空格上屏一个候选；接着打字照常（内置引擎），`journalctl -b -u phone-display --no-pager | grep 'phone-imed:'` 有 `using the built-in input method` 和 `takes on the word being typed`；过几秒再打，`systemctl show -p NRestarts -p ActiveState phone-imed.service` 是 `active`（下一次用时 systemd 起它）。最后不存这个联系人。
14. Wi-Fi 关着时杀 iwd（上游的 `iwd.service`，不是 `phone-` 开头的；meta-phone 的 `phone-restart.conf` 让 systemd 两秒后重启它、永不放弃，[17](17-app-sandbox.md) §5.6）：设置里关掉 Wi-Fi，`systemctl kill -s KILL iwd.service`。应该：几秒内 `systemctl show -p NRestarts -p ActiveState iwd.service` 加了一、是 `active`；`journalctl -b -u phone-display --no-pager | grep -E 'iwd started again'` 有两行，后一行是 `radios: after iwd started again: Wi-Fi off (the user turned it off)`；设置里 Wi-Fi 还是关。打开 Wi-Fi，几秒内自己连回保存过的网络。再打开个人热点，让另一部手机连上，再杀一次 iwd：应该十几秒内热点回来（同一条 `journalctl` 里有 `hotspot: after iwd started again: the access point is made again` 和新的 `hotspot: on as`），那部手机重新连上；没回来时热点开关变成关，`journalctl -b -u phone-display --no-pager | grep 'hotspot:'` 最后几行写着原因，记下来。最后关掉热点（Wi-Fi 回到开热点前的样子）。
15. 蓝牙关着时杀 bluetoothd（上游的 `bluetooth.service`，同样由 `phone-restart.conf` 重启）：先配对一个耳机或车载，设置里关掉蓝牙，`systemctl kill -s KILL bluetooth.service`。应该：`systemctl show -p NRestarts -p ActiveState bluetooth.service` 加了一、`active`；`journalctl -b -u phone-display --no-pager | grep 'bluetoothd started again'` 有 `agent and profiles registered with it` 和 `radios: after bluetoothd started again: Bluetooth off (the user turned it off)`；设置里蓝牙还是关。打开蓝牙：配对过的设备还在，连得上，给手机发一个文件照常收到（WCN3990 重启后是不是同一个控制器、设置还在，**未上真机**）。
- 记到：[40](40-testing.md) §12.2 的结果一列和 §12.5，本节。
- 不要：拿不愿意的人的手机试；把电话号码、短信内容贴出来。
### 14.43 打不出、发不出时说清楚为什么：没有网络、飞行模式、只允许紧急呼叫（整机；**未上真机**）

开发机上做完、测过的（2026-11-29，[04](04-ui-language-telephonyd.md) 的「没有网络时」一条和 Shell 一侧的原因码）：电话打不出、短信发不出的每个原因都是一个原因码（没有网络、飞行模式、没有 SIM 卡、SIM 卡锁着、网络只允许紧急呼叫、不是电话号码、通信模块出错），Shell、电话和短信用用户的语言说，不再出现 telephonyd 或基带的英文原话；ModemManager 上 telephonyd 拨号、发短信之前看注册状态，没有网络时直接拒绝（以前交给基带：§14.37 第 5 步的「telephonyd 不拦」从此不对了，照本节做），紧急号码照样交给基带。这里看真的基带报的注册状态和这些说法对不对得上。可以和 §14.37 第 5 步一起做。

准备：同 §14.37（整机镜像、中国移动的卡、第二部手机、USB 控制台的 SSH）。另开一个 SSH：`journalctl -f -u ModemManager -u phone-telephonyd -u phone-display`（Shell 的日志在 phone-display 里）。

1. 没有网络：走进电梯或地下车库（或者把手机包在锡纸里两三分钟），等状态栏「无服务」，`mmcli -m any | grep -E 'state|registration'`，记下两项（应该是 `searching` 或 `enabled`、`searching` 或 `idle`）。拨 10086。应该：一秒内电话说「无法拨打：没有网络，等手机有信号后再拨」，`mmcli -m any --voice-list-calls` 里没有新的通话（没交给基带），telephonyd 的日志有 `dial refused: not registered on the network`。发一条短信。应该：短信说「发送失败：没有网络，等手机有信号后再重发」，短信标「未发出」。回到有信号的地方，状态栏有信号后在短信里重发那一条，对方收到。
2. 刚出覆盖时：再进一次电梯，这次一看到信号格变少就连着拨 10086，到状态栏「无服务」为止。记下 ModemManager 报出不在网络上（ModemManager 的日志里注册状态变成 `searching` 或 `idle` 的那一行）之前拨的那几次电话说了什么、要多久才说：那时 telephonyd 还当注册着，交给了基带，失败的应该说「通话失败：附近没有网络」或「通话失败：网络或通信模块出错」，不该有英文。
3. 飞行模式：打开飞行模式，拨 10086。应该：「无法拨打：飞行模式已打开，关闭后才能打电话」。发短信。应该：「发送失败：飞行模式已打开，关闭后才能发短信」，短信标「未发出」。关掉飞行模式，一分钟内有信号，重发，对方收到。
4. 只允许紧急呼叫（只看，不拨紧急号码）：有停机、欠费或者没开通的卡（网络拒绝它注册）的话，关机换上它再开机，`mmcli -m any | grep -E 'state|registration'` 记下 `registration`（ModemManager 的 `denied` 或只允许紧急呼叫的那一种）。拨 10086。应该：「无法拨打：网络只允许紧急呼叫」；发短信：「发送失败：网络只允许紧急呼叫，短信没有发出」；状态栏不写运营商。换回原来的卡。没有这样的卡就跳过，记下「没试」。
5. 通话失败时的说法：这几天里碰上通话失败（信号很差时拨出、基带出错）的话，电话和状态栏说的应该是「通话失败：附近没有网络」「通话失败：网络或通信模块出错」或「通话失败：VoLTE 未注册」，没有英文。碰上英文的话，记下那一句和 telephonyd 日志里 `call cN failed` 那一行。
6. 刚有信号时（2026-12-01 起，[04](04-ui-language-telephonyd.md)「状态」一条）：先在短信里写好一条给第二部手机、停在发送前。打开飞行模式，十秒后关掉，一看到状态栏出现信号格就马上发出；再做一次，这次马上拨 10086（接通后挂断）。应该：短信发出、对方收到，电话拨出，都不说「没有网络」。在 ModemManager 的日志里找关飞行模式后注册状态变成 `home`（或 `roaming`）的那一行和基带状态变成 `registered` 的那一行，记下前后差多少毫秒、哪个先到。以前状态栏在注册状态一到就画信号格，基带状态到之前 telephonyd 还回「没有网络」；现在状态栏等两个都到才画。
7. 飞行模式开了马上又关（2026-12-03 起，[04](04-ui-language-telephonyd.md)「状态」一条）：从电源菜单打开飞行模式，一秒内再关掉；做三次，每次等信号格回来再做下一次。应该：关掉飞行模式以后信号格只出现一次，出现了就不再消失（以前可能先出现、消失、再出现：状态还按停用前基带报的说）；信号格一回来就发一条短信给第二部手机，对方收到；`journalctl -u phone-telephonyd` 里没有 `mobile data: cannot connect`。用 `journalctl -o short-precise -u phone-display -u ModemManager`，每次记下 Shell 的 `airplane mode true` 那一行到 ModemManager 报基带状态从 `registered`（或 `connected`）变成 `disabling` 的那一行隔了多少毫秒：以前飞行模式打开以后状态还说已注册的就是这么长。飞行模式刚打开时拨的紧急号码现在等基带再启用以后才拨出，只在模拟的 ModemManager 上测过，这里不试（见「不要」）。
- 应该（每一步）：说的话都是中文，里面没有英文词（SIM、PIN、VoLTE 除外）；被拒的拨号和短信一秒内就说，不等基带超时。
- 记到：[04](04-ui-language-telephonyd.md)「没有网络时」和「状态」两条的「未上真机」，本节；第 1、4 步 `mmcli` 报的 `state` 和 `registration`，第 2 步那几次电话说的话和秒数（交给机主：要是基带报得晚，telephonyd 可能还要看信号），第 6 步两行日志的先后和间隔，第 7 步三次的毫秒数和有没有 `cannot connect`。
- 不要：拨紧急号码（112、110、119、120 都会真的接到应急部门）；在开车或别人要用电话时试；把日志里的号码、IMSI、ICCID 贴出来。

### 14.44 熄屏时间、开发者选项、连着电脑时睡不睡（整机，日常镜像；**未上真机**）

开发机上做完、测过的（[28](28-battery.md) §3「信任的电脑连着时」、§4、§4.1，[27](27-usb-typec.md) §3、§4.3）：息屏多了 10 分钟、30 分钟；开发者选项「充电时屏幕常亮」「连着信任的电脑时不休眠」；两个都关着时信任的电脑只在用着链路时不让手机睡。6T 上要看的是真的 USB 控制器、充电器和挂起。镜像：这棵树合并这项以后构建的日常镜像（`PHONE_BRINGUP = "0"`，没有 USB 控制台：控制台的 `phone-bringup` 自己持着唤醒锁，这一项在测试镜像上看不出来）；电量 50% 以上；电脑上有 `kario device`（[27](27-usb-typec.md) §4），设置里打开开发者模式。日志都在电脑上读：`kario device syslog | grep -e 'sleep:' -e 'usb:' -e 'screen:' -e 'developer option'`（睡过以后要再信任就信任）。

1. 旧规则（机主 2026-11-29 的报告，[28](28-battery.md) §3 最后一段）：手边还有 2026-11-29 以前构建的日常镜像的话，先在它上面插上电脑、信任，熄屏 2 分钟，按一下键亮屏，读日志：记下有没有 `sleep: awake (computer on USB)`、`usb:` 后面的状态（`configured`、`suspended`、`not attached`）和挂起、醒来的行。睡过却没有 `usb: not attached`，就是旧规则在 6T 上不灵（这次没查明的原因），新镜像上第 3 步用的是同一个条件，多半也不灵：记下来交给机主。
2. 两个开发者选项都关：插上电脑、信任，熄屏，什么都不做 2 分钟。应该睡过（`sleep: woke after …`）；记下电脑那边链路断没断、醒来后要不要重新信任。再信任一次，经浏览器（`http://10.71.0.1`）往相册传一段 200 MB 以上的视频，传的时候熄屏：应该传完，传的时候醒着的原因是 `computer using USB`，传完 1 分钟多以后才睡。
3. 「连着信任的电脑时不休眠」：设置 › 更多设置 › 开发者选项 打开它，插上电脑、信任。状态栏写「● 为电脑保持唤醒」，日志 `sleep: kept awake for the trusted computer (developer option)`。在电脑上开 `ssh root@10.71.0.1`，熄屏放 10 分钟，每分钟在 SSH 里敲一次 `date`：每次马上回，日志里醒着的原因是 `trusted computer (developer option)`，没有 `woke after`。拔线：日志 `sleep: no longer kept awake for the computer (the computer is gone)`；记下拔线到挂起隔了几秒（插回电脑、读日志，看那一行和下一行 `sleep: woke after` 前的挂起时刻），应该在 10 秒左右以内（熄屏时例行检查 5 秒一次，充电器的 uevent 来了更快）。
4. 低电量：开着它、插着电脑放到电量低于 15%。6T 插在电脑口上多半照样充电、电量不掉：那就记「充着，到不了」，跳过。到了的话，应该有 `sleep: no longer kept awake for the computer (battery at 14%, below 15%)`，状态栏的提示没了，之后睡；回到 20% 又保持。
5. 「充电时屏幕常亮」：打开它，插上充电器。状态栏「● 充电时屏幕常亮」，屏幕 10 分钟不暗不灭；电源键熄屏，再按亮；拔掉充电器后照常超时熄屏（日志 `screen: no longer kept on (external power out)`）。插在电脑上也一样。
6. 息屏 30 分钟：拔着线，点设置 › 键盘锁的「息屏」一行（2026-12-09 起弹出菜单，选着「✓ 30 秒」，10 分钟、30 分钟两项写着「，更耗电」），点「30 分钟，更耗电」（那一行写着「30 分钟」和「更耗电：屏幕最费电」），设置 › 电池里有提醒；不碰手机，29 分钟时屏还亮，30 分钟时熄屏。做完从同一个菜单改回 30 秒。
7. 一个值的菜单（2026-12-09 加，[28](28-battery.md) §4、§11「设置」；**未上真机**）：设置 › 键盘锁的「自动锁定」、健康使用手机 › 屏幕使用时间里一个应用（不是电话）的那一行、更多连接 › USB 的「USB 用于」，各点一下（接着蓝牙键盘时再各按一次 OK）。应该：弹出菜单，现在的值前面带「✓ 」、选着它（6T 的字体里「✓」显示得出来），点另一项那一行马上写新的值，返回（或点菜单外面）什么也不改；不再打开一页。拍一张屏幕使用时间那个菜单。做完都改回去（自动锁定「关」、「不限」、「网络共享」）。
8. 关掉开发者模式：两个开发者选项跟着关，日志 `developer option stay_awake off (developer mode off)`、`developer option usb_awake off (developer mode off)`，状态栏的提示没了。
- 记到：[28](28-battery.md) §3「信任的电脑连着时」、§4.1，[27](27-usb-typec.md) §3、§4.3 的「**未上真机**」，[13](13-prototype.md) 的「息屏时间」「开发者选项」三行，本节；第 7 步的照片、「✓」显示不出来的话也交给机主；第 1 步的结果、第 2 步醒来后要不要重新信任交给机主。
- 不要：开着「连着信任的电脑时不休眠」插着电脑过夜，再拿那一夜的电量去比 §14.19 的日常镜像那一夜；做完不关开发者选项。

### 14.45 GPU 路径的内存（整机；**未上真机**）

开发机上做的和量的见 [42](42-gpu-rendering.md) §4.5：GPU 路径自己数纹理、帧缓冲和 GBM 缓冲（`paint-stats.json` 的 `gpu_memory`，`--stats` 表的 `gpu memory:` 一行），备用的纹理有上限，熄屏放掉只为动画留的（1080×2340 上约 19 MB）。6T 上要看：GBM 缓冲几块、每块多大；用一阵以后停在哪；熄屏放掉的是不是这么多；和内核按进程记的 GPU 内存差多少（自己数的不含 Mesa 自己的着色器、命令缓冲，也不含 UBWC 压缩的元数据）。整项**未上真机**。

- 跑（整机，GPU 测试镜像，或者照 §8.1 的 `gpu.conf` 设 `PHONE_PAINT_GPU=1` 再重启 `phone-display`；§14.1 的 `$W`，`ssh root@172.16.42.1`）：
  1. `grep 'phone-paint: gpu' /run/phone/gui.log` 要有 `composing with`（不然是 CPU 在画，这一节不用做）。照 §14.39 第 1 步找到屏上渲染器的 `p`，再定义一个看一眼的函数：

```
g() { phone-shell --dump; sleep 1; /usr/lib/phone/renderer --stats | grep 'gpu memory'; cat /proc/$p/fdinfo/* | grep -E '^drm-(total|resident)'; }
```

  2. 开机进了待机：`g`。
  3. 用一阵：通讯录、短信、设置、图库（看几张照片）各进出两遍（每次进出都有转场），回到待机，`g`；再各两遍，再 `g`。
  4. 熄屏：插着线按电源键熄屏，等 5 秒，`g`。亮屏，进出一次通讯录，回到待机，`g`。
  5. 不是 GPU 测试镜像的：删掉 drop-in，`systemctl daemon-reload`，重启 `phone-display`。
- 应该：每次都有 `gpu memory` 一行；GBM buffers 2 到 4 块，每块至少 9.6 MB（1080×2340×4，pitch 对齐的话再大些）；第 3 步两次的 `held` 一样（不再越用越多），`peak` 不超过 110 MB 加 GBM 缓冲（开发机上 1080×2340 的 L1 最多 96.4 MB，[42](42-gpu-rendering.md) §4.5）；第 4 步熄屏时 `held` 比第 3 步少 19 MB 以上，`the panel off let go of` 多一次；亮屏进出以后回到第 3 步的数；`drm-total-*` 比 `held` 多、但多得有数（多出的是 Mesa 自己的）。
- 记到：本节；[42](42-gpu-rendering.md) §4.5 加一段「一加 6T」写这些数（日期、镜像）；中文和英文一起改。`held` 一遍遍涨、熄屏不降、或者和 `drm-total-*` 差得多：把每次 `g` 的输出和 `/run/phone/paint-stats.json` 交给机主。
- 不要：在自测、`bench` 跑着的时候量；把 GPU 的 drop-in 留着。

### 14.46 一套动效模型：跑马灯、转场途中的横幅、每一步的耗时（整机；**未上真机**）

开发机上做完、测过的见 [37](37-motion.md) §8.2：跑马灯每帧挪一样多的面板像素（6T 的缩放 4.5、60 Hz 时每帧两个），转场那一帧让动起来的横幅、提示条跟着转场走，横幅离开途中又出现时从静止起。6T 上要看真面板上匀不匀，再量每种步要多少毫秒，换掉 [37](37-motion.md) §8.4 的估算。准备：这棵树合并这项以后构建的整机镜像；第二部手机，能拍 240 帧（至少 120 帧）一秒的慢动作，也用来发短信；§14.1 的 `$W`。

1. 跑马灯：设置首页找一行副标题被「…」截断的（6T 上逻辑宽度只有 240，多半有几行），把焦点移到它上面，等 1 s 它开始滚；第二部手机贴近屏幕拍 3 s 慢动作。应该：文字匀速往左走，慢动作里一帧帧看，每个面板帧挪得一样多，没有每三四帧多跳一下或停一下；滚到头停 1 s，回到截断的样子。在短信的会话列表（长的预览被截断）里再看一遍。
2. 转场途中来的横幅：在设置里连着打开、返回（每秒一两次），同时让第二部手机连发三四条短信，拍慢动作。应该：推入、推回途中出现的横幅在转场里就从状态栏后面滑下来，不是等转场走完一下出现。
3. 横幅掉头（碰上就记）：横幅停留的时间到了、往上收的途中又来一条短信时，横幅从收到一半的地方回来，起步慢，没有一下猛冲。
4. 每一步多少毫秒：照 §14.1 的 drop-in 给 `phone-display` 设 `PHONE_PAINT_TRACE=1`，重启它。然后：设置里打开、返回各 10 次；回到设置首页，焦点停在第 1 步那一行 10 s；通讯录里按住 ↓ 滚 3 s；待机按 ↑ 打开通知中心、返回，5 次；打开短信、返回，5 次。完了 `grep 'motion:' /run/phone/gui.log | tail -60 > /tmp/motion.txt`，交上来。
- 应该：转场每步 p95 不超过 16.7 ms（[37](37-motion.md) §5 第 6 条的目标）；跑马灯的步算在只因计时而画的帧里（同一行后面的合计），p50 不超过 8 ms（[37](37-motion.md) §8.4 的预算）。
- 记到：[37](37-motion.md) §8.4 的表加一列「6T 实测」（日期、镜像），§8.2 的「未上真机」改成第 1–3 步看到的；中文和英文一起改。跑马灯还是一跳一跳的：慢动作视频和 `/tmp/motion.txt` 交给机主。
- 不要：在自测、`bench` 跑着的时候量；把 trace 的 drop-in 留着（完了删掉，`systemctl daemon-reload`，重启 `phone-display`）。

### 14.47 按键和动画时提频，大小核（整机；**未上真机**）

开发机上做的和量的见 [37](37-motion.md) §5 第 13 条、§2.13：按键、触摸以后 200 ms 和动画期间，Shell 的组和前台应用的组 `cpu.uclamp.min` 是 40%，离开前台的应用 `cpu.uclamp.max` 是小核的容量；开发机没有 uclamp，量的只是窗口和窗口里的 CPU 时间。6T 上要看：内核和组有没有这些文件、Shell 写不写得上；按键快多少、按频率的时间多多少（开着、关着、别的下限）。整项**未上真机**。

- 跑（整机，这棵树合并这项以后构建的镜像：内核要带 `phone-qcom.cfg` 新加的 uclamp、EAS、频率统计；§14.1 的 `$W`，`ssh root@172.16.42.1`）：
  1. 有没有：`journalctl -b -u phone-display --no-pager | grep 'boost:'`；`cat /sys/fs/cgroup/system.slice/phone-display.service/cpu.uclamp.min /sys/fs/cgroup/system.slice/cpu.uclamp.min`；`cat /sys/devices/system/cpu/cpu*/cpu_capacity`；`cat /sys/devices/system/cpu/cpufreq/policy*/scaling_governor`；`ls /sys/kernel/debug/energy_model/`（debugfs 挂着时）；`dmesg | grep -i -e 'energy' -e 'EAS'`；`ls /sys/devices/system/cpu/cpufreq/policy*/stats/`。
  2. 看它动：开一个登录跑 `f=/sys/fs/cgroup/system.slice/phone-display.service/cpu.uclamp.min; while :; do echo "$(date +%T.%N | cut -c1-12) $(cat $f)"; sleep 0.05; done`，按一下方向键、停两秒；在联系人里按住 ↓ 滚一阵；按电源键熄屏。再打开联系人，回主菜单，打开短信：`grep -H . /sys/fs/cgroup/phone-apps.slice/*/cpu.uclamp.max /sys/fs/cgroup/phone-apps.slice/*/cpu.uclamp.min`。
  3. 大小核：音乐里放一首、回主菜单（音乐在后台放着），`for t in $(cat /sys/fs/cgroup/phone-apps.slice/app-com.phone.music-*.scope/cgroup.threads); do cut -d' ' -f39 /proc/$t/stat; done | sort | uniq -c`（每个线程刚才在哪个核：0–3 是小核）；隔几秒再看两次；回到音乐前台再看一次。
  4. 比：在电脑上定义一个取按频率的时间的函数，每次 `$W perf` 前后各取一次：

```
s() { ssh root@172.16.42.1 'for p in /sys/devices/system/cpu/cpufreq/policy*; do sed "s|^|${p##*/} |" $p/stats/time_in_state; done' > "$1"; }
d() { awk 'NR == FNR { a[$1 " " $2] = $3; next } { t = ($3 - a[$1 " " $2]) * 10; if (t) printf "%s %5d MHz %8d ms\n", $1, $2 / 1000, t; c[$1] += t * $2 / 1e6 } END { for (p in c) printf "%s %.0f Mcycles\n", p, c[p] }' "$1" "$2"; }
s a0; $W --perf cpu-full --perf-env PHONE_BOOST_MIN=0 perf collect; s a1; d a0 a1
s b0; $W --perf cpu-full perf collect; s b1; d b0 b1
```

     再各跑一遍（两遍之间也差），再用 `PHONE_BOOST_MIN=30`、`=60` 各跑两遍。每次记下 `perf.txt` 里 `key ms`、`touch ms`、`key p95 by part`，`perf-cpu-full.dump.json` 的 `boost`（`grep -A 12 '"boost"'`）和 `d` 的输出。有 debugfs 的话再记一次能量模型：`grep -r . /sys/kernel/debug/energy_model/ | grep -e frequency -e power`。2026-11-30 以后的镜像，电量日志的表也给每遍按频率的时间（§14.57 第 4 步说怎么让日志的行落在一遍的两头）。
- 应该：第 1 步日志是 `boost: cpu.uclamp.min 40% for 200ms … background apps at most 37.59% (the little cores)`，两个 `cpu.uclamp.min` 是 `0.00`（`system.slice` 的在第一次提频以后是 `40.00`），`cpu_capacity` 四个 380 上下、四个 1024，两个 policy 都是 `schedutil`，`energy_model/` 里有两个性能域（`cpu0`、`cpu4`；没有的话 EAS 没起来，大小核照旧由调度器按容量放，后台的上限还管用，下限不一定把任务放到大核上），`stats/` 里有 `time_in_state`。第 2 步：按键 50 ms 内变成 `40.00`，停下 0.3 s 内回到 `0.00`；滚着的时候一直是 `40.00`；熄屏马上 `0.00`；前台应用 `max`、后台的 `37.59`，前台的 `cpu.uclamp.min` 只在按键后是 `40.00`。第 3 步：后台时音乐的线程都在 0–3，前台时可以在 4–7。第 4 步：开着的按键 p95 比 `PHONE_BOOST_MIN=0` 的低，差得超过两遍之间的差；`d` 里开着的 policy4 高频的时间多一些、低频的少一些；`cpu_boosted_ms` 占 `cpu_ms` 的比例和开发机上的差不多（[37](37-motion.md) §2.13：200 ms 时九成上下）。
- 改不改：开着和关着的按键 p95 差在两遍之间的差以内：下限没用，把 `boostMin` 改成 0（或者整项关掉）以前先看 `d`，确认 policy4 真的在高频上跑了；`=60` 的按键 p95 比 40 好、超过两遍之间的差，而 policy4 的 Mcycles 多不到一成：`boostMin` 改成 60；`=30` 和 40 一样快：改成 30（小核的容量以下，先在小核上跑，EAS 放得更省）。改了就照 [37](37-motion.md) §5 第 13 条改那一条和这一节。
- 记到：本节（数、日期、镜像）；[37](37-motion.md) §2.13 加一段「一加 6T」，§5 第 13 条、[28](28-battery.md) §3 表那一行的「**未上真机**」换成结果；中文和英文一起改。第 1 步缺东西：哪个文件没有、`dmesg` 里关于 EAS 的行，交给机主（内核配置或设备树的 `capacity-dmips-mhz`、能量模型，kario-bsp 的事）。
- 不要：在自测、`bench` 跑着的时候量；手写 `cpu.uclamp.*` 以后不重启 `phone-display` 就去比；拿插着 USB（充着电）时的电池电流比耗电。

### 14.48 推送连接跟着网络走：Wi-Fi 和移动数据来回换（整机；**未上真机**）

开发机上做完、测过的见 [21](21-push.md) §3.1：Shell 看到手机换了网络（Wi-Fi 连上、离开、关掉，移动数据连上、断开、换地址，内核的路由事件）就告诉 pushd，pushd 马上在新的网络上重连网关、不退避，学到的心跳间隔不变；建连接 20 秒没回应就放弃重试。开发机上的网络是模拟的、网关在本机，这里看真的网卡、地址和云端网关。

准备：这棵树合并这项以后构建的**试用镜像**（产品层给了云端网关 `push.kario.cloud:8790`，[21](21-push.md) §6；日常镜像的网关在手机上，经回环，看不出连接搬没搬过去），中国移动的卡、移动数据开着，一个能上网的 Wi-Fi，第二部手机（给聊天示例发消息），USB 控制台的 SSH。另开一个 SSH：`journalctl -f -u phone-pushd -u phone-display | grep -E 'network now|connected=|reconnecting|retry in|no answer'`。看连接走哪个网卡：`ss -tnp | grep pushd`（本地地址）对 `ip -br addr`。

1. Wi-Fi 换到移动数据：连着 Wi-Fi，等 pushd 的 `connected=true`，`ss` 的本地地址是 `wlan0` 的。在设置里关掉 Wi-Fi。应该：几秒内 Shell 写 `push: network now mobile <地址>`，pushd 写 `network now mobile …`、`the network changed; reconnecting`、`connected=true`；`ss` 的本地地址是移动网卡的。第二部手机在聊天示例里给这台发一条，应该照常到（横幅）。
2. 移动数据换回 Wi-Fi：打开 Wi-Fi、等它连上。应该：`network now wifi <名字> <地址>`、重连、`ss` 又是 `wlan0` 的地址；发一条消息照到。记下从 Wi-Fi 连上到 `connected=true` 隔了几秒。
3. 熄屏睡着：连着 Wi-Fi，熄屏放 10 分钟，再亮屏。数这 10 分钟里 `network now` 有几行。Shell 挂起前配了 WoWLAN、Wi-Fi 睡着时连着的话（§16.17），应该是 0 行；Wi-Fi 每次挂起都断的话，每次醒来 1 到 2 行（各重连一次）：记下几行、醒了几次（`grep -c 'sleep: woke after'`）。睡着时第二部手机发一条，记下亮屏前到没到、亮屏后几秒到。
4. 只有 IPv6 的移动数据（可选）：Wi-Fi 关着，设置 › 移动网络 › 接入点里把上网的接入点的 IP 类型改成 `ipv6`，等移动数据重连。应该：`network now mobile <IPv6 地址>`，pushd 连上（`getent ahostsv6 push.kario.cloud` 先看网关有没有 IPv6 地址；没有、网络又不做 DNS64 时连不上，记下 `retry in` 的那几行）。做完把 IP 类型改回原来的。
5. 强制门户（有的话：商场、酒店、机场的免费 Wi-Fi）：连上，不登录。应该：pushd 不会一直没动静：20 秒内 `no answer in 20s` 或者连接出错，之后 `retry in` 的间隔一次比一次长（最多 30 秒）；手机上没有「登录这个网络」的通知、状态栏也不说上不了网（**未实现**，[21](21-push.md) §7）。在浏览器里登录后，记下 pushd 过了多久才 `connected=true`（下一次重试，最多 30 秒）。
- 应该（每一步）：换网络后几秒内连上，不是等几十分钟；没有 `heartbeat now` 变短的行（换网络不算 NAT 超时）。
- 记到：[21](21-push.md) §3.1 的「**未上真机**」，[13](13-prototype.md)「推送连接跟着网络走」一行，本节；第 2 步的秒数，第 3 步每次醒来几行，第 4、5 步的结果交给机主。
- 不要：把日志里的 Wi-Fi 名字、地址、设备号贴出来（`network now` 那几行有 Wi-Fi 的名字和地址）；连自己不该连的网络。

### 14.49 省电模式（整机；**未上真机**）

做了什么见 [28](28-battery.md) §11：手动（设置 › 电池，2026-12-07 起也在电源菜单里）或电量到设定值时打开（2026-12-07 起自己打开时通知中心里留一条通知），减弱动画、刷新率封顶 60 Hz、后台任务（商店的更新检查也是）、后台定位和自动系统更新等着、照片网格不预取缩略图、应用自己的长连接少叫醒、15 秒息屏，状态栏的电池换成警示色；接着电源时暂停（2026-12-04 起电脑的 USB 口这类带不动的电源不算：电池放电满一分钟照样起作用），充到 90% 自己关。开发机上单元测试和自测过，6T 上整项**未上真机**。6T 的面板只有 60 Hz，封顶在它上面不起作用。

- 跑（整机，这棵树合并这项以后构建的镜像；§14.1 的 `$W`，`ssh root@172.16.42.1`；拔掉 USB 线量电，看日志时再插上）：
  1. 开关：USB 线接着电脑，设置 › 电池 › 省电模式打开，看状态栏的电池颜色；拔掉线再看一次（2026-12-01 起接着线也标，[28](28-battery.md) §11 的「状态栏」一行；**未上真机**，测试报告 016 §2.7 看到的是接着线时没有标）；`journalctl -b -u phone-display --no-pager | grep 'battery saver'`；待机界面不按键数秒数，到熄屏；关掉再数一次，再看一次电池颜色。
  2. 自己打开：电量低于 30% 时把「自动开启」选成 30%，马上应该打开、出提示；关掉，再选回 15%。
  3. 充到 90%：电量在 90% 以下打开省电模式，插上充电器充到 90% 以上，`journalctl -b -u phone-display --no-pager | grep 'battery saver'`。
  4. 省多少：同样的一个小时（熄屏、同样的应用开着、同一个 Wi-Fi 或同一张卡）跑两次，一次开着、一次关着，每次 `$W power-start`、拔线、熄屏，一小时后插上线 `$W power-stop power-report collect`（§14.19），比两份 `power-report.txt` 里挂起、醒着熄屏各多少时间和平均 mA、唤醒次数和谁叫醒的；有应用自己的长连接时比设置 › 电池「自己的连接」里系统为它醒的次数。
  5. 后台的活等着：(a) 自动系统更新（只有 A/B 布局上有，§15.4；更新服务器上要有比手机新的版本）：拔掉充电器、电量过半、连着不计费的 Wi-Fi，设置 › 系统更新打开自动更新，再打开省电模式，`journalctl -b -u phone-display --no-pager | grep 'automatic update'`；关掉省电模式，一两秒后再看一次。再来一次，这次先让它在后台装（有进度），装到一半打开省电模式，看设置 › 系统更新和日志，再关掉。(b) 照片：图片应用里一个几百张照片的网格，省电模式开着时一行一行往下翻，看新的一行的缩略图是不是晚一点才出来，打开一张大图；关掉后再翻。(c) 商店：省电模式开着、商店不在前台过 6 小时（或者夜里放着），`journalctl -b -u phone-display --no-pager | grep 'of com.phone.store waits'`。
  6. 电脑的 USB 口（2026-12-04 加；[28](28-battery.md) §11「接着电源，电池却在放电」一行）：电量 90% 以下，省电模式打开，USB 线插在笔记本自己的口上（不经集线器），屏幕一直亮着（开发者选项「充电时屏幕常亮」打开，或隔几秒按一下方向键），在设置 › 电池上停两分钟，其间每 15 秒 `cat /sys/class/power_supply/bq27411-0/status /sys/class/power_supply/bq27411-0/current_now /sys/class/power_supply/pmi8998-charger/online` 一次，两分钟后刷新那一页（操作里的「刷新」，键盘上是 r）；`journalctl -b -u phone-display --no-pager | grep 'battery saver'`。再拔线、插上 6T 自己的充电器，看那一行和日志；最后熄屏五分钟接着电脑，看 `status`。自动更新（2026-12-05 加，[25](25-system-update.md) §6 的条件；只有 A/B 布局上有，§15.4；更新服务器上要有比手机新的版本）：省电模式关掉，电量不到一半，连着不计费的 Wi-Fi，USB 线插在笔记本自己的口上、屏幕一直亮着，设置 › 系统更新打开自动更新，两分钟后 `journalctl -b -u phone-display --no-pager | grep 'automatic update'`，看设置 › 系统更新；再换插 6T 自己的充电器，两分钟后再看。
  7. 电源菜单和通知（2026-12-07 加，[28](28-battery.md) §11「电源菜单和通知」；**未上真机**）：不接蓝牙键盘，按住电源键，用音量键移到最后一项「打开省电模式」、按一下电源键；再按住电源键，看那一项；移过去再按一下电源键关掉。拔掉线、电量低于 30% 时把「自动开启」选成 30%（第 2 步），从状态栏往下拉开通知中心，看有没有设置的「省电模式已开启」、手机响没响、通知灯闪没闪；点开它；回到通知中心（这时它已经不在了），在设置 › 电池里关掉省电模式，插上充电器几秒再拔掉（充过电才会再自己打开），通知又来了，点它下面的「关闭」（触摸屏上：先点开这一行的菜单）；最后把「自动开启」选回 15%。`journalctl -b -u phone-display --no-pager | grep 'battery saver'`。
- 应该：第 1 步状态栏的电池是警示色（深色主题是橙黄），接着线时和拔掉线后都是（接着线时旁边有充电的闪电），关掉后变回原来的颜色，GPU 合成时也是（`grep 'gpu: composing' /run/phone/gui.log` 有这一行）；日志有 `battery saver: on (the user)`、接着线时 `battery saver: not in force (external power)`、拔掉后 `battery saver: in force`，15 秒熄屏（设置的 30 秒照旧在设置里），关掉后 30 秒；第 2 步日志 `battery saver: on by itself (battery at …%, set to turn on at 30%)`；第 3 步 `battery saver: not in force (external power)`，到 90% 时 `battery saver: off (charged to 90%)`；第 4 步开着的一小时醒着熄屏的时间不多于关着的，系统为长连接醒的次数约是一半，平均 mA 不高于关着的（两次之间本来就有差，差得少时再各跑一次）；第 5 步 (a) 开着时日志只有 `automatic update: not now: battery saver`，没有 `installing`，关掉后几秒内有 `automatic update: installing <版本>`；装到一半打开时有 `stopping: battery saver`、`paused (battery saver)`，设置写「省电模式开着，自动更新已暂停；关掉省电模式或充电时继续」，`phone-abslot status` 里下次启动的槽不变，关掉后接着装好；(b) 新的一行晚一点出来但不会一直空着，大图照常，关掉后翻到的行马上就有；(c) 有 `job revocations of com.phone.store waits: battery saver`；第 7 步电源菜单最后一项是「打开省电模式」，选了状态栏的电池变成警示色、出提示「省电模式已开启」，再打开菜单那一项是「关闭省电模式」，选了颜色变回去、提示「省电模式已关闭」，日志 `battery saver: on (the user)`、`battery saver: off (the user)`；自己打开时通知中心里有「设置 · 省电模式已开启」、正文从「电量到了 30%」开始，不响、不振、通知灯不闪、熄着的屏不亮；点开是设置 › 电池、开关开着；通知里的「关闭」以后状态栏的颜色变回去、通知没了，日志 `battery saver: off (the user)`；第 6 步亮屏时 `online` 是 1、`status` 一直是 `Discharging`、`current_now` 是负的（几十万，微安），插上线后日志先有 `battery saver: not in force (external power)`，约一分钟后 `battery saver: in force (external power, but the battery discharging at … mA)`，设置里那一行写「已开启：减少动画、降低刷新率，15 秒后息屏；暂缓应用的后台任务和后台定位、自动更新、预先生成缩略图」，不是「已开启，接着电源时暂停」；插上充电器后马上 `battery saver: not in force (external power)`，那一行写「已开启，接着电源时暂停」。第 6 步的自动更新：插上头一分钟里就检查了的，先有 `installing <版本>`（头一分钟还算充电），约一分钟后有 `stopping: the battery is at …% and the power source is too weak to charge the phone` 和 `paused (…)`，设置写「自动更新已暂停：电量 …%，接的电源（比如电脑的 USB 口）太弱，充不进电；接上充电器后继续」，`phone-abslot status` 里下次启动的槽不变；一分钟以后才检查的只有 `not now: the battery is at …% and the power source is too weak to charge the phone`，没有 `installing`；换上充电器后，暂停着的约两分钟内 `going on with <版本>`、接着装好，没开始过的在一小时内的下一次检查 `installing <版本>`。笔记本的口上一直没有这几行、照样装下去：先看同一步的 `status` 是不是一直 `Discharging`（不是的话这个电源本来就充得进电）。
- 改不改：第 6 步亮屏时 `status` 在 `Charging` 和 `Discharging` 之间几秒一变：一分钟凑不满，省电模式一直暂停，改成看一段时间里的平均（`current_avg`）或把 `saverWeakAfter` 放长；`status` 一直是 `Charging`（笔记本的口给得多，比如 CDP 的 1.5 A）：本来就不该起作用，记下 `current_now`；接着 6T 自己的充电器、充满以后 `status` 是 `Discharging`：省电模式会在充电器上起作用，要加一条「放电至少多少 mA」（`current_now`）；第 5 步 (b) 晚得看得出来、用户觉得卡：让省电模式只预取 1 行（`aheadRows`）而不是不预取；开着的平均 mA 和关着的差在两次之间的差以内：省电模式在 6T 上省不下什么，看表里醒着的原因和唤醒源，找真正费电的（基带、Wi-Fi），再定要不要让省电模式多做（比如熄屏时关掉 Wi-Fi 的扫描、降 CPU 频率）；15 秒太短、用户老是按键点亮：改 `saverScreenOff`。
- 记到：本节（数、日期、镜像）；[28](28-battery.md) §11 的「**未上真机**」换成结果；中文和英文一起改。
- 不要：插着 USB 量电；两次之间换网络、换应用；在自测跑着时量。

### 14.50 GPU 路径上放视频：每帧的 CPU，和帧当 dmabuf 导入（整机；**未上真机**）

开发机上做的和量的见 [42](42-gpu-rendering.md) §4.7：GPU 合成时视频是单独的一层，新的一帧 CPU 什么都不画，GPU 从共享内存直接上传源的帧；llvmpipe 上渲染器线程每帧的 CPU 从 3.8 ms 降到 0.7 ms（480×640）、从 16.9 ms 降到 0.75 ms（1080×2180）。6T 上要看：画面对不对（焦点条、画中画的框在视频上面，视频里没有黑块、没有错位）；放视频时渲染器每帧用多少 CPU，设 `PHONE_PAINT_GPU_VIDEO=0`（照以前画进分段）和不设各量两次；GPU 的频率；帧当 dmabuf 导入（[42](42-gpu-rendering.md) §4.7.1，2026-12-12 以后构建的镜像：mediad 经 `/dev/udmabuf` 导出、渲染器导入成 EGLImage，新的一帧 GPU 也不上传；GitHub runner 的 llvmpipe 上渲染器线程每帧的 CPU 比上传 RGB 少 0.27–0.30 ms，约六成）在 6T 上导不导得进、比上传省多少，设 `PHONE_PAINT_GPU_DMABUF=0`（照上传）和不设各量两次。整项**未上真机**。

- 跑（整机，这棵树合并这项以后构建的 GPU 测试镜像，或者照 §8.1 的 `gpu.conf` 设 `PHONE_PAINT_GPU=1` 再重启 `phone-display`；§14.1 的 `$W`，`ssh root@172.16.42.1`）：
  1. `grep 'phone-paint: gpu: composing' /run/phone/gui.log` 要有这一行（不然是 CPU 在画，这一节不用做），记下末尾的 `dmabuf import`、`external textures`。再看导出的一方：`ls -l /dev/udmabuf /dev/dma_heap/ 2>&1`；`grep -H . /sys/class/video4linux/video*/name`（venus 的解码器叫什么）；mediad 能不能把视频帧导出成 dmabuf（[23](23-renderer-protocol.md) §4.3，2026-12-09 以后构建的镜像）：`journalctl -b -u phone-mediad | grep 'frames as dmabufs'`；渲染器要不要（2026-12-12 以后构建的镜像）：`journalctl -b -u phone-display | grep 'renderer: .*features'`，记下 features 里有没有 `dmabuf`。
  2. 照 §14.39 第 1 步找到屏上渲染器的 `p`、定义 `c`，再定义一个量 10 s 的函数（播放器每秒 15 帧，`programs/mediad/player.go` 的 `playerFPS`，10 s 是 150 帧）：

```
v() { a=$(c); sleep 10; echo "$((($(c) - a) / 150000)) us CPU a frame"; cat /sys/class/devfreq/*gpu*/cur_freq; }
```

  3. 闲着的底数：待机界面不动，`v`。
  4. 放视频：在图片里打开示例视频（15 s），开始放 1–2 s 后 `v`，等它放完；再放一遍，再 `v`。屏幕亮着，不按键。看画面：视频下面的焦点条、进度条都在，视频里没有黑块、闪动、错开的一条。放完 `grep -e 'phone-paint: surface' -e 'dmabuf import:' /run/phone/gui.log`、`journalctl -b -u phone-mediad | grep 'surface .*dmabufs'`。
  5. 对比：`mkdir -p /run/systemd/system/phone-display.service.d && printf '[Service]\nEnvironment=PHONE_PAINT_GPU_VIDEO=0\n' > /run/systemd/system/phone-display.service.d/video.conf && systemctl daemon-reload && systemctl restart phone-display`（§14.1 的办法，重启手机就没了；`gpu.conf` 留着），重新找 `p`，再做第 4 步。完了 `rm /run/systemd/system/phone-display.service.d/video.conf && systemctl daemon-reload && systemctl restart phone-display`。
  5a. 对比上传（第 1 步 features 里有 `dmabuf` 时）：同第 5 步，文件叫 `dmabuf.conf`，内容 `Environment=PHONE_PAINT_GPU_DMABUF=0`；重新找 `p`，再做第 4 步；完了照样删掉 `dmabuf.conf`、重启 `phone-display`。导入和上传两种做法下 mediad 的 CPU 也各量一次：放视频时 `p=$(pidof phone-mediad); v`（导入时 mediad 每帧多写三分之一、多两次同步），量完照第 2 步把 `p` 找回渲染器。
  6. 不是 GPU 测试镜像的：删掉 `gpu.conf`，`systemctl daemon-reload`，重启 `phone-display`。
- 应该：第 1 步是 `composing with FD630`，freedreno 给 `dmabuf import yes, external textures yes`（Mesa 的 freedreno 有这两个扩展，6T 上**未验证**）；`/dev/dma_heap/` 下有 `system`（相机用它，§14.35）；`/dev/udmabuf` 有没有都记下（共享内存做成 dmabuf 要它，内核的 `CONFIG_UDMABUF`）；有它时 mediad 那行是 `frames as dmabufs: yes (/dev/udmabuf)`，没有时是 `no (open /dev/udmabuf: no such file or directory): shared memory only`；`video*` 里有 venus 的解码器。features 里有 `dmabuf`（freedreno 有 `GL_OES_EGL_image`），mediad 那行是 `yes` 时第 4 步放完 gui.log 里没有 `phone-paint: surface …; its frames are uploaded`、`dmabuf import: …; uploading its frames`，mediad 没有 `surface … no dmabufs`；第 4 步（导入）每帧的 CPU 比第 5a 步（上传）的少（runner 的 llvmpipe 上少约六成；手机上上传还要经驱动拷贝，少得更多也对），画面一样，视频里也没有撕开的一条（导入时 GPU 合成时才读那一格，[42](42-gpu-rendering.md) §4.7.1）。第 4 步每帧的 CPU 减去第 3 步的底数以后，比第 5 步的少一半以上（开发机上少 5–20 倍；手机上驱动上传时要拷贝一遍、还有提交，少得没那么多也算对）；同一种做法两次之间差不到两成；两种做法的画面看起来一样。GPU 的频率两种做法都记下。
- 记到：本节（日期、镜像、第 1 步的输出、每次 `v` 的数）；[42](42-gpu-rendering.md) §4.7 加一段「一加 6T」写这些数；中文和英文一起改。第 1 步是 `dmabuf import no`，或者没有 `/dev/dma_heap`、venus：记下来；mediad 那行是别的 `no`（`UDMABUF_CREATE: …`、`DMA_BUF_IOCTL_SYNC: …`）：整行交给机主；[23](23-renderer-protocol.md) §9 的 dmabuf 在 6T 上要先补这些（kario-bsp 的事）。gui.log 里有 `dmabuf import: …; uploading its frames`：整行交给机主（6T 的驱动不肯导入 udmabuf，帧照上传，画面没问题）；第 4 步有撕开的一条、第 5a 步没有：拍下来交给机主（[42](42-gpu-rendering.md) §4.7.1 的撕裂）。画面不对（黑块、视频盖住焦点条、错位）：拍一张照片，在第 5 步的 `PHONE_PAINT_GPU_VIDEO=0` 下再拍一张，一起交给机主。
- 不要：在自测、`bench` 跑着的时候量；把 `video.conf`、`dmabuf.conf`、`gpu.conf` 留着。

### 14.51 问题报告：崩溃、卡住以后的报告和通知（整机；**未上真机**）

开发机上做完、测过的见 [40](40-testing.md) §13：应用、Shell、渲染器崩溃或卡住时留一份报告，有一条安静的通知，设置 › 更多设置 › 开发者选项 › 问题报告列着，`$W collect` 取回。6T 上要看：真的死法（信号、systemd 的看门狗）各留下什么报告；通知不点亮熄着的屏；报告里没有这台手机上的私人数据；collect 取得回。准备：这棵树合并这项以后构建的整机镜像，照用户那样设好（SIM、Wi-Fi，通讯录里有几个人），设置里打开开发者模式；§14.1 的 `$W`，`ssh root@172.16.42.1`；Shell 记的报告：`journalctl -b -u phone-display | grep 'report '`。

1. 应用崩溃：打开计算器，`p=` 它的进程号（`ps -o pid,args | grep -i calc`），`kill -SEGV $p`。应该：计算器没了，没有横幅；通知中心里有「设置 · 「计算器」崩溃了」；日志 `report <编号>: crash of app com.phone.calc: signal: segmentation fault`；设置 › 更多设置 › 开发者选项 › 问题报告 写「留着 1 份，最新的 …」，点开有时间、系统、应用版本、原因和日志。
2. 同一件事再来一次：再打开计算器，同样 `kill -SEGV`。应该：通知还是一条，报告页写「…，共 2 次，最后一次在 …」，列表里还是一份。
3. 熄屏时：打开计算器，按电源键熄屏，5 秒内 `kill -KILL $p`（新的进程号）。应该：屏幕不亮（日志里这时没有 `screen: on`）；亮屏后通知改成「2 份问题报告」（原因 `signal: killed` 是另一件事）。
4. 存和分享：通知中心里选这条，按 u：提示「已存到「文件」，名为「kario-reports-….txt」」；「文件」里打开它，读得到两份。在信任的电脑上经 USB 取得到它（[27](27-usb-typec.md) §3）。报告页上按 s：分享面板列出收文件的应用；按返回取消。
5. 渲染器崩溃：`kill -SEGV $(pidof renderer)`。应该：几秒内屏上回到原来的画面；通知里有「屏幕的渲染器崩溃了」，报告的原因是 `signal: segmentation fault`（可能带 `(core dumped)`），日志是 `gui.log` 的最后几行。
6. Shell 被 systemd 的看门狗结束：照 §14.10「Shell 的看门狗」那一条 `kill -STOP $(pidof phone-shell)`，约 60 秒后 systemd 结束它、再起一个。应该：新的 Shell 起来后通知里有「系统崩溃后已重启」，报告的原因是 `SIGABRT: abort`，日志是调用栈的行；可能还多一份「系统停止响应」（SIGCONT 以后循环的看门狗先醒过来）。记下是哪几份。
7. 私人数据：在报告页和第 4 步存的文件里读日志：不该有电话号码、联系人的名字、Wi-Fi 的名字、邮件地址、IP 地址。看到了：把那一行（私人的部分先涂掉）交给机主，过滤要补（`shell/reports.go` 的 `scrub`）。
8. 取回：`$W collect`。应该：`results/<这次>/reports/` 里每份一个 `.json`，和设置里列的一样多。
9. 收尾：报告页上一份份删掉（d），通知中心清空（x）。
- 记到：本节，[40](40-testing.md) §13 的「**未上真机**」换成结果；中文和英文一起改。第 6 步的报告少了「系统崩溃后已重启」：把 `journalctl -b -u phone-display | grep -A5 SIGABRT` 和 `ls -l /var/lib/phone/reports` 交给机主。
- 不要：通话中、自测跑着的时候做第 6 步。

### 14.52 上次重启的原因：内核崩溃、看门狗复位、复位、断电（整机；**未上真机**）

做了什么见 [17](17-app-sandbox.md) §5.2：每次开机 `phone-lastboot.service` 判断上一次启动是怎么结束的，把 ramoops 留下的（`/sys/fs/pstore/*`）拷进 `/var/lib/phone/crashes/<那次启动的 boot id>/`，再清空 pstore；设置 › 关于手机 › 「上次重启」显示「正常」「内核崩溃」「看门狗复位」「复位（没有正常关机）」或「断电」，问题报告里有 `restarts/`。「看门狗复位」只在有证据时说：内核卡死检测器的、看门狗预超时的 panic（预超时：2026-12-04，[28](28-battery.md) §7），或者看门狗的驱动开机时说上一次是它的计时器复位的（`/sys/class/watchdog/watchdog0/bootstatus` 是 32；6T 上是 `qcom_wdt` 读 SoC 看门狗的 `WDT_STS`，这一位熬不熬得过复位、固件清不清它**未核实**；sysfs 里的这个文件要 `CONFIG_WATCHDOG_SYSFS`，`phone-pstore.cfg` 给每个 Kario 内核都开了，kario-bsp 的 `do_phone_kconfig` 会查它，不用改 kario-bsp；2026-12-01 在 bitbake 之外拿 Nura 的 defconfig 加全部 Kario 片段跑过一遍 `merge_config.sh`，它和 `CONFIG_QCOM_WDT=y` 都在、片段里没有落空的，6T 内核本身没重新构建）。没正常关、内存还在、又没有这两样证据的，就是「复位（没有正常关机）」、原因不明，除非 PMIC 证明了原因：`sdm845-7.1-rc1-r0` 里没有驱动读 PMIC（PM8998）的开机、关机原因（`qcom-pon` 只写重启模式 `PON_SOFT_RB_SPARE`，`pm8941-pwrkey` 只读按键的实时状态、去抖时间和 PON 的版本、子类型，唯一读 `POFF_REASON` 的 `pm8916_wdt` 只认 `qcom,pm8916-wdt`，`pm8998.dtsi` 里没有这个节点，SPMI 也没有给用户态的接口）；kario-bsp 给 linux-sdm845 的补丁（2026-12-05，还没发布）让 `qcom-pon` 开机时读一次、打一行 `PON reasons:`，phone-lastboot 从这次开机的内核日志里读它，把它证明了的原因写进记录（「按住了电源键」「处理器复位了手机」……，[17](17-app-sandbox.md) §5.2）。寄存器的位置和各位的意思照高通下游的 qpnp-power-on 驱动，6T 上要拿第 4 步的 debugfs 读法核对（**未核实**）。内核 panic 以后 5 秒自己重启（`CONFIG_PANIC_TIMEOUT=5`，meta-phone 的 `phone-pstore.cfg`；6T 的内核原来是 0，停在那里、屏幕定住，直到按住电源键）。6T 的设备树不用改：linux-sdm845 构建的那个 tag（`sdm845-7.1-rc1-r0`，Nura 的 linux-postmarketos-qcom-sdm845 构建的也是它）的 `sdm845-oneplus-common.dtsi` 本来就有 reserved-memory 节点 `ramoops@ac300000`（4 MiB，§7），2026-11-24 热复位以后读到过它的控制台（§16.1）。6T 上整项**未上真机**。

- 跑（整机，这棵树合并这项以后构建的镜像；`ssh root@172.16.42.1`；线可以插着）：
  1. 正常重启（`systemctl reboot`）以后：设置 › 关于手机 › 上次重启；`phone-lastboot show`；`ls /sys/fs/pstore /var/lib/phone/crashes/*/`；`cat /sys/class/watchdog/watchdog0/identity /sys/class/watchdog/watchdog0/bootstatus`。
  2. panic：`sync; echo c > /proc/sysrq-trigger`。屏幕定住，大约 5 秒后手机应该自己重启（出 bootloader 的 logo）。起来以后：设置 › 关于手机 › 上次重启和它下面那一行；`phone-lastboot show`；`grep -l 'sysrq triggered crash' /var/lib/phone/crashes/*/dmesg-*`；`journalctl -b -u phone-lastboot --no-pager`。
  3. 再 `systemctl reboot` 一次，然后再做第 2 步的检查。
  4. 长按复位：手机起着、屏幕亮着，按住电源键直到它重启（不用 `reboot`）；起来以后看上次重启和它下面那一行、`phone-lastboot show`、`cat /sys/class/watchdog/watchdog0/bootstatus`。PMIC 自己怎么说（**未验证**，读法同 §14.10 读 PON 的计时器）：`mount -t debugfs none /sys/kernel/debug`，`dd if=/sys/kernel/debug/regmap/0-00/registers bs=9 skip=$((0x805)) count=1 2>/dev/null`（PON 的子类型：`04` 是第二代的主 PMIC），同样的 `skip=$((0x8c0)) count=11`（0x8c0–0x8ca）和 `skip=$((0x808)) count=6`（0x808–0x80d）：照高通下游 qpnp-power-on 驱动（一加的 msm-4.9）的表，第二代 PMIC 的开机原因在 0x8c0、热复位原因 0x8c2、关机原因 0x8c5、说关机原因在哪个寄存器的 PON_OFF_REASON 0x8c7、故障原因 0x8c8–0x8c9、S3 复位原因 0x8ca，0x808–0x80d 是第一代的位置（2026-12-05 以前这一步读的 0x808 起那几个，在第二代上不是开机原因）；原样记下。有 kario-bsp 的 qcom-pon 补丁的镜像再比一比：`dmesg | grep 'PON reasons:'` 和 `phone-lastboot show` 的 `the PMIC's reasons:` 那一行，每个 `名字=0x..` 应该和 debugfs 里同一个寄存器的值一样（`subtype` 对 0x805，`pon_reason1` 对 0x8c0，`warm_reset_reason1` 对 0x8c2，`poff_reason1` 对 0x8c5，`off_reason` 对 0x8c7，`fault_reason1`、`fault_reason2` 对 0x8c8、0x8c9，`s3_reset_reason` 对 0x8ca；内核那一行是开机时读的，debugfs 是现在的值，两次之间没有复位就该一样）。
  5. 看门狗复位：先看预超时（2026-12-04 以后的镜像，[28](28-battery.md) §7）：`cat /sys/class/watchdog/watchdog0/pretimeout /sys/class/watchdog/watchdog0/pretimeout_governor`，`journalctl -b | grep -i pretimeout`，`grep wdt_bark /proc/interrupts`（记下计数）。然后 `busctl set-property org.freedesktop.systemd1 /org/freedesktop/systemd1 org.freedesktop.systemd1.Manager RuntimeWatchdogUSec t 0`（PID 1 放开看门狗），`sync`，`sh -c 'exec 3> /dev/watchdog0; sleep 120'`（打开它、一直不喂；超时、预超时还是 PID 1 设的 30 秒、10 秒）。约 30 秒后手机应该复位（有预超时的镜像约 25 秒：20 秒没喂时 bark 中断让内核 panic，5 秒后内核自己重启）；起来以后看上次重启、`phone-lastboot show`、`cat /sys/class/watchdog/watchdog0/bootstatus`。QEMU 上同样的做法见 `lastboot-test.sh` 的第 4 次启动。
  6. `kario device bugreport`（开发者模式，[27](27-usb-typec.md) §4），对 zip `unzip -l`。
  7. Shell 卡住、被看门狗重启（[17](17-app-sandbox.md) §5.2 的「Shell 重启」）：没设 PIN 码时在待机界面上 `kill -STOP $(systemctl show -p MainPID --value phone-display)`，等着别按键；屏幕定住一分多钟（`WatchdogSec=60s`；systemd 发 SIGABRT 时连同 SIGCONT，停着的 Shell 照样收到，打出调用栈后以 2 退出，QEMU 上停下后 64 秒新的 Shell 起来；10 秒（`TimeoutAbortSec`）还没退出才是 SIGKILL）。起来以后看屏幕上的提示；`phone-lastboot show`；`cat /var/lib/phone/shell/shell-restart-told`；`journalctl -b -u phone-display --no-pager | grep -E 'atchdog|SIGABRT|Main process|phone-lastboot'`；`grep 'restart:' /run/phone/shell.log`（Shell 的日志）。然后 `systemctl restart phone-display`（正常停下）再看一次。设好锁屏 PIN 码后再做一遍 `kill -STOP`。QEMU 上同样的做法（不设 PIN 码的那一遍）见 `shellwatchdog-test.sh`（`make yocto-shellwatchdog-test`，[17](17-app-sandbox.md) §5.2）。
- 应该：第 1 步「正常」，`last restart: normal`，pstore 是空的（phone-lastboot 清的），上一次的 `console-ramoops-0` 存在它那个目录里，看门狗是 `qcom_wdt`、`bootstatus` 是 0，有 qcom-pon 补丁时 `phone-lastboot show` 还有 `the PMIC's reasons:`，多半是 `cold; on: hard-reset; off: ps-hold`（推断：pm8941-pwrkey 重启前把 PS_HOLD 设成硬复位），原因仍是「正常」；第 2 步「内核崩溃」，下面一行「Kernel panic - not syncing: sysrq triggered crash」，有一个带这一行的 `dmesg-ramoops-*`，旁边是崩溃那次的 `console-ramoops-0`，journal 里有 `ended: panic`；第 3 步「正常」，带 panic 的文件还是一个（没再存一遍）；第 4 步长按复位保住了内存就是「复位（没有正常关机）」、下面一行「原因不明」，没保住就是「断电」、下面一行「或者一次没保住内存的复位」（这也回答了 §8.2 留下的问题：这种复位会不会清掉 ramoops），都不是「看门狗复位」；有 qcom-pon 补丁的镜像上，长按设成硬复位时那一行是 `cold; on: hard-reset; off: kpdpwr`，保没保住内存都是「复位（没有正常关机）」、下面一行「按住了电源键」，`phone-lastboot show` 是 `last restart: reset (cause: power-key)`；设成热复位时那一行是 `warm`，下面一行照旧（热复位原因的各位没有公开的名字）；第 5 步「看门狗复位」，`last restart: watchdog (reset by qcom_wdt)`，`bootstatus` 是 32，有 qcom-pon 补丁时那一行多半是 `off: ps-hold`（推断），原因仍是「看门狗复位」（`bootstatus` 在先），记下那一行；有预超时的镜像第 5 步先看到的是 `10` 和 `panic`、systemd 的 `Watchdog running with a pretimeout of 10s with governor 'panic'.` 和一行 `wdt_bark`，复位以后是「看门狗复位」，下面一行 `Kernel panic - not syncing: watchdog pretimeout event`，有一个带这一行的 `dmesg-ramoops-*`，`phone-lastboot show` 在它下面列出中断打断的那几帧（`sleep` 等着时多半是空闲的 `do_idle`），`bootstatus` 是 0（复位是 panic 的重启）或 32（`WDT_STS` 照样置上），记下是哪个；第 6 步列出 `restarts/boot.json` 和存下的各次启动的文件（第 7 步以后还有 `restarts/shell.json`）；第 7 步开机动画以后待机界面上出现一次「系统界面刚才没有响应，已经重新启动」，没有锁屏，`phone-lastboot show` 多一行 `shell stopped: watchdog (exited 2)` 和这次的 boot id（QEMU 上是这样；是 `killed KILL` 就记下），journal 里有 `phone-lastboot: the Shell stopped: watchdog`，`shell.log` 里有 `restart: systemd restarted the Shell` 和一行 `restart: told:`，`systemctl restart` 以后没有提示、`shell.json` 不变（journal 里那次是 `status=143` 而没有新的 `phone-lastboot` 行）；设了 PIN 码时锁屏上出现同一条提示。
- 改不改：第 7 步没有提示：journal 里没有 `phone-lastboot` 那一行是 `ExecStopPost` 没跑（`systemctl cat phone-display` 看镜像里有没有它）；有 `not kept within 1s` 是存储那一秒没回应，记下当时在写什么；记下了却没说，看 Shell 的那一行和 `shell-restart-told`。屏幕定住远超 70 秒：systemd 的看门狗没起作用，记下 `systemctl show phone-display -p WatchdogUSec -p Result`。第 2 步 5 秒后没重启（一直定着，或进了 fastboot、崩溃转储模式）：bootloader 或 TrustZone 对 panic 的复位另有处理；记下屏幕上是什么（§8.4），按住电源键，要是这时上次重启说「断电」，6T 上的 panic 会丢掉 ramoops：接下来在 kario-bsp 里查复位那条路：先是下载模式（§14.63：kario-bsp 给出它的寄存器以后开机就关），再是命令行的 `reboot=warm`。第 2 步手机自己重启了却是「断电」：复位丢了那块区域：`dmesg | grep -i ramoops`（找到区域没有、ECC）和 §8.2 见过的 ECC 错误。第 1 步或第 4 步读出「看门狗复位」、`bootstatus` 是 32：6T 上 `WDT_STS` 在不是看门狗的复位以后也是 1，`qcom_wdt` 的话不能信：记下来，`hal/lastboot` 就得在这块板子上不认它。第 5 步没复位：`cat /sys/class/watchdog/watchdog0/state` 看它开着没有；进了崩溃转储模式（USB 上是 `05c6:900e`，[41](41-design-gaps.md) 里见过）：TrustZone 把看门狗当崩溃处理，按住电源键起来再看上次重启。第 5 步复位了却是「复位（没有正常关机）」或「断电」、`bootstatus` 是 0：复位途中 `WDT_STS` 被清了，6T 上看门狗的复位认不出来，照样记下。有预超时的镜像第 5 步：`pretimeout` 是 0、journal 里有 `Watchdog does not support pretimeouts.`：驱动没拿到 bark 中断（`/proc/interrupts` 里没有 `wdt_bark`），记下 `dmesg | grep -i wdt`；有 `Watchdog: no pretimeout governor detected`：内核里没有 panic 的 governor（`phone-pstore.cfg` 没进内核）；`wdt_bark` 的计数没变、约 30 秒才复位、没有 panic 那一行：bark 中断没到 Linux（TrustZone 留给了自己），这块板子用不了预超时：板子文件的 `pretimeout` 改成 `"off"`，照旧靠复位和 `bootstatus`；panic 以后没重启、进了崩溃转储模式：同第 2 步。有 qcom-pon 补丁的镜像：没有 `PON reasons:` 那一行：`dmesg | grep -i -e pon -e spmi`（`not read` 是读寄存器失败；子类型不是 1–5 时不打），记下；那一行和 debugfs 读的不一样：补丁读错了寄存器，交给机主，`hal/lastboot` 的推断要停用；长按、看门狗、正常重启三次的那一行一样，或者置上的位和名字对不上（比如长按以后没有 `kpdpwr`、`hard-reset`）：下游的表在这块 PMIC 上不对，原样记下每次的那一行和 debugfs 的值交给机主，phone-lastboot 证明原因的规则要照真机改；一次热复位以后每次开机都是 `warm`（WARM_RESET_REASON1 不清；下游的 `qcom,clear-warm-reset` 要内核清它）：记下，那时 phone-lastboot 什么也证明不了。
- 记到：本节（日期、镜像、每步看到什么）；[17](17-app-sandbox.md) §5.2 的「**未上真机**」换成结果；中文和英文一起改。
- 不要：在系统更新安装时、或者有在乎的东西正在写的时候做第 2 步（panic 马上停住内核，所以先 `sync`）。

### 14.53 备份：密钥派生的时间和内存，设置里的备份与恢复（整机或 chroot；**未上真机**）

备份文件的口令经 Argon2id 派生密钥（[44](44-backup.md) §2.1），默认 3 遍、64 MiB、4 个线程；开发机上一次 64 毫秒。要在骁龙 845 上量：一次要多久（备份开始和每次打开备份时用户等着它），内存是不是真的只多 64 MiB，大小核上差多少。第 1–4 步只跑 `backup` 包；第 5–9 步在整机上走设置 › 我的设备 › 备份与恢复（[44](44-backup.md) §1，要这棵树合并那一项以后构建的整机镜像，`ssh root@172.16.42.1` 看日志和文件）。准备：这棵树合并这项以后的源码；电脑上 `GOARCH=arm64 CGO_ENABLED=0 go test -c -o /tmp/backup.test ./backup`，`scp /tmp/backup.test root@172.16.42.1:/tmp/`（§7）。

1. 整个包的测试：`ssh root@172.16.42.1 'cd /tmp && ./backup.test -test.count=1'`。应该：`PASS`（`TestGolden` 读的 `testdata/v1.kbak` 不在手机上，这一条失败是正常的：加 `-test.skip TestGolden`）。
2. 密钥派生：`ssh root@172.16.42.1 'cd /tmp && ./backup.test -test.run XXX -test.bench DefaultKey -test.benchtime 10x -test.benchmem'`。记下 `ns/op` 和 `B/op`。应该：一次不到 1 秒（1 000 000 000 ns），`B/op` 约 67 MB。
3. 大核和小核：`taskset -c 4-7 ./backup.test …`（大核）、`taskset -c 0-3 ./backup.test …`（小核），同第 2 步的参数。记下两个 `ns/op`。
4. 熄屏时手机还在跑（备份时屏幕可以熄）：第 2 步跑着的时候按电源键熄屏，结果和亮屏时差不多。
5. 备份：手机上先拍几张照片；设置 › 我的设备 › 备份与恢复 › 「备份这台手机」（`b`），口令输两次（至少 8 个字），开始时掐表。应该：页面写着「正在备份这台手机…」和进度条，写完是「已备份 · 时间 · 大小」和各类的数量；`ls -l /var/lib/phone/backups/` 有一个 `kario-<日期>-<时间>.kbak`、没有 `.part`；`journalctl -b -u phone-display | grep 'backup: '` 有 `writing` 和 `wrote … bytes` 两行。记下用了多久、文件多大、照片和视频共多少 MB。
6. 熄屏备份：再备份一次，开始后马上按电源键熄屏，等第 5 步那么久再亮屏。应该：日志有 `sleep: awake (backup or restore running)`，`wrote` 那一行之前没有 `sleep: woke after`；页面写着已备份。记下这段时间电量掉了多少（设置 › 电池）。
7. 口令不对、恢复：在「这台手机上的备份」里选第一个按 OK，输一个错的口令，「打开」。应该：只提示「口令不对」，等的时间约是第 2 步的一次；再输对的：列出备份里有什么（手机名、时间、各类数量）。按 `r` 恢复（有日历的数据时先确认）。应该：完了写「已恢复」，同一台手机上每类都是「已有」；日志有一行 `restore: <文件>: added …`。
8. 停止：再恢复一次，进度条出来后按 `x`、确认。应该：「恢复已停止」，通讯录、短信、照片都还在。
9. 删除：在列表里对第 5、6 步的两个备份各按 `d`、确认。应该：`ls /var/lib/phone/backups/` 是空的，页面写「这台手机上还没有备份」。
- 记到：本节和 [44](44-backup.md) §2.1 的「估计半秒以内（**未上真机**）」换成量到的数，第 5、6 步的时间、大小、耗电写进 [44](44-backup.md) §1；中文和英文一起改。小核上超过 2 秒：告诉机主，默认参数要降（遍数先降到 2）。
- 不要：在自测跑着的时候跑（它也量时间）。

### 14.54 开机向导：刷机后第一次开机（整机；**未上真机**）

做了什么见 [19](19-core-apps.md) §1.7：数据分区是新的（刷了 userdata、恢复出厂设置）时第一次开机，待机界面前面是开机向导：语言、日期和时间、Wi-Fi、SIM 卡、Kario 账号（配了账号服务器时）、隐私、按键；每一步右软键跳过、返回键回上一步，重启后回到那一步；开始时把位置关掉，有光线传感器时打开自动亮度。开发机上单元测试和自测过，6T 上整项**未上真机**。准备：这棵树合并这项以后构建的整机镜像（kario-std 的 `profile.json` 里有 `"setup": true`），SIM 卡带 PIN 锁更好；§14.1 的 `$W`，`ssh root@172.16.42.1`（要等第 4 步以后连上 Wi-Fi 或插线才有）；向导的日志：`journalctl -b -u phone-display | grep 'setup:'`。

1. 刷机：照 §15.3 连 userdata 一起刷，开机。应该：开机动画以后不是待机界面，是「设置 · 第 1 步，共 N 步」的语言页（有 Wi-Fi、基带，配了账号服务器时 N 是 7）；挂机键、返回键都不离开；日志 `setup: begun`。
2. 语言：选「简体中文」以外的一种，再回来（返回键回到语言）选回简体中文。应该：界面立即换语言，没有重启 Shell。
3. 日期和时间：看大字的时钟和时区；还没联网时「自动设置时间」下面写着联网后从网络获取。点「时区」。应该：直接打开设置的时区页（不是设置的首页，也不是「更多设置」那一页）。选一个别的城市，从左边缘向内滑一次（返回一次）。应该：回到向导这一步，时区写着选的那个城市。再点「时区」选回「自动」，滑回来。
4. Wi-Fi：「选择 Wi-Fi 网络」。应该：直接打开设置的 Wi-Fi 页（不是设置的首页）。连上一个网络，从左边缘向内滑一次（返回一次）。应该：回到向导这一步，几秒内写着「已连接 <网络名>」，焦点在「继续」上。回到第 3 步（返回键）看时钟是不是已经对上网络时间（`timedatectl` 的 `System clock synchronized: yes`）。走完向导以后从菜单打开设置：应该是设置的首页，不是 Wi-Fi 页、时区页或账号页。
5. SIM 卡：带 PIN 锁的卡，系统的 PIN 界面自己弹出来（或者按「输入 SIM 卡 PIN 码」）；输入 PIN。应该：这一步写着「SIM 卡可以用了：<运营商>」。没插卡：写着没有 SIM 卡、可以以后再插。接着是 Kario 账号这一步（配了账号服务器时才有）：点「登录」。应该：直接打开设置的账号页（不是设置的首页），焦点在「Kario 账号」上。从左边缘向内滑一次。应该：回到向导这一步。右软键跳过（这里不用真的登录）。
6. 重启接着走：走到隐私这一步，按住电源键重启。应该：开机后直接回到隐私这一步；日志 `setup: back at the step "privacy"`。
7. 隐私和省电的默认：位置写着「关」，下面写着卫星定位也不开；`grep -o '"location_off": *true' /var/lib/phone/shell/settings.json` 有；`grep -o '"auto_brightness": *true' /var/lib/phone/shell/settings.json`：6T 的光线传感器 Shell 读得到时有（[28](28-battery.md)），读不到时没有、亮度不动。打开位置再关上。
8. 按键：不接键盘的 6T 上只有触摸的两行（点按、从左边缘向内滑），写着「已试 0 个，共 2 个」。从左边缘向内滑一次。应该：这一行打勾（✓），还在这一步，「已试 1 个，共 2 个」；日志 `setup: the key "swipe" tried`。再滑一次：回到隐私（第二次照常），再走回来，勾没了。滑一次、点一下随便哪一行。应该：「所有键都试过了」，焦点在「开始使用手机」上。接着蓝牙键盘时（可选）多出全键盘的六行，Tab、Esc、/、字母、F4 第一次按只打勾。点「开始使用手机」。应该：回到待机，提示「手机可以用了」；日志 `setup: finished (…)`；`cat /var/lib/phone/shell/setup.json` 里 `"done": true`、`"keys": "done"`（没试完就点的是 `"skipped"`）。再重启：直接是待机界面。
- 应该（每一步）：右软键跳过、返回键回上一步；向导开着时屏幕照常按设置的时间熄屏、锁屏，解锁后还在这一步。
- 记到：本节（日期、镜像、每一步的结果，第 7 步两行 `grep` 的输出）；[19](19-core-apps.md) §1.7 和 [13](13-prototype.md) 三个「开机向导」用例那几行的「**未上真机**」换成结果；中文和英文一起改。
- 不要：在要留着数据的手机上做第 1 步（刷 userdata 清掉手机上的一切）；把日志里的 Wi-Fi 名字、运营商、电话号码贴出来。

### 14.55 GPU 还是 CPU：确认默认的测量（整机；**未上真机**）

按报告 009 的数定的（第一版都在 CPU 上画）、6T 改成 GPU 的条件见 [42](42-gpu-rendering.md) §11。这一节在同一个镜像上把 CPU 和 `compose` 两条路再比一遍：按键、帧、渲染器用的 CPU、GPU 忙了多久、拔线掉的电；再在手机上试 Shell 的退路（GPU 路径上崩了、发热时回到 CPU）。整项**未上真机**。

准备：这棵树合并这项以后构建的 GPU 测试镜像（§8.1 的 `gpu` 镜像；`$W perf` 每次自己设 `PHONE_PAINT_GPU`，第 1–3 步在测试镜像上也行，第 4 步要 GPU 路径）；§14.1 的 `$W`，`ssh root@172.16.42.1`；设置里熄屏时间调到最长、关掉自动亮度、亮度放在中间；手机凉着开始（不在充电器上热着）。

1. 有什么：温区、GPU 的频率、内核按进程记的 GPU 时间：

```
for z in /sys/class/thermal/thermal_zone*; do echo "${z##*/} $(cat $z/type) $(cat $z/temp)"; done
ls /sys/class/devfreq/; cat /sys/class/devfreq/*gpu*/cur_freq /sys/class/devfreq/*gpu*/available_frequencies
p=$(for q in $(pidof renderer phone-paint); do tr '\0' ' ' < /proc/$q/cmdline | grep -q -- --headless || echo $q; done | head -1)
grep -h '^drm-' /proc/$p/fdinfo/* | sort -u
```

2. 在旁边看着：另开一个登录跑下面这段，一直跑到第 3 步两遍都完（每秒一行：时刻、屏上渲染器的进程号、它的用户态和内核态 CPU（1/100 s）、它的 GPU 忙了多少纳秒、GPU 的频率、最热的温区（千分之一度））。GPU 忙的纳秒和 `perf.txt` 的 `renderer GPU` 一行（2026-12-09 起，Shell 替渲染器读的）是内核的同一个计数：这一步拿来对照它，再看频率和温度：

```
while :; do
  f=$(cat /sys/class/devfreq/*gpu*/cur_freq 2>/dev/null | head -1)
  h=$(cat /sys/class/thermal/thermal_zone*/temp 2>/dev/null | sort -n | tail -1)
  for q in $(pidof renderer phone-paint); do
    tr '\0' ' ' < /proc/$q/cmdline | grep -q -- --headless && continue
    e=$(cat /proc/$q/fdinfo/* 2>/dev/null | awk '$1 == "drm-client-id:" {id = $2} $1 == "drm-engine-gpu:" {n[id] = $2} END {for (i in n) s += n[i]; print s + 0}')
    echo "$(date +%s) $q $(cut -d' ' -f14,15 /proc/$q/stat) $e ${f:-0} ${h:-0}"
  done
  sleep 1
done > /tmp/gpu-watch.txt
```

   第 3 步完了停掉它（Ctrl-C），每个渲染器（每次跑一个）一行：

```
awk '{if (!s[$2]) s[$2] = $1; t[$2] = $1; u[$2] = $3 + $4; e[$2] = $5; if ($7 > h[$2]) h[$2] = $7} END {for (p in t) printf "%d %s %d s: CPU %.2f s, GPU busy %.2f s, hottest %.1f C\n", s[p], p, t[p] - s[p], u[p] / 100, e[p] / 1e9, h[p] / 1000}' /tmp/gpu-watch.txt | sort -n
```

3. 比两遍，第二遍顺序反过来（先跑的手机凉一些）；两遍之间放 5 分钟，等第 2 步最后一列回到开始时的温度：

```
$W --perf cpu-full,compose-full,cpu-target,compose-target perf collect
$W --perf compose-target,cpu-target,compose-full,cpu-full perf collect
```

   每遍的 `perf.txt` 里每条路记下：`drawn`、`frame ms`、`late/drop`、`key ms`、`touch ms`、`start ms`，`renderer CPU` 一行（这一项以后才有；没有就是镜像太老），`renderer GPU` 一行（2026-12-09 以后的镜像才有；`not counted by the kernel` 是内核不记，记下），`key p95 by part`、`hand-overs:` 两行；第 2 步每条路那一行的 GPU busy 和 hottest，按时刻对上是哪条路（每次跑一个新的渲染器）。
4. 退路（GPU 路径上；不是 GPU 测试镜像的照 §8.1 的 `gpu.conf` 设 `PHONE_PAINT_GPU=1`，重启 `phone-display`）。先 `grep 'phone-paint: gpu' /run/phone/gui.log | tail -1` 要是 `composing with FD630`。照第 1 步找 `p`，再定义一个看屏上渲染器在哪条路的函数：

```
w() { p=$(for q in $(pidof renderer phone-paint); do tr '\0' ' ' < /proc/$q/cmdline | grep -q -- --headless || echo $q; done | head -1); echo "renderer $p: $(tr '\0' '\n' < /proc/$p/environ | grep '^PHONE_PAINT_GPU=' | tail -1)"; grep 'renderer:' /run/phone/shell.log | tail -n 2; }
```

   1. 用着出错（渲染器自己接住）：`mkdir -p /run/systemd/system/phone-display.service.d && printf '[Service]\nEnvironment=PHONE_PAINT_GPU=1 PHONE_PAINT_GPU_FAIL=30\n' > /run/systemd/system/phone-display.service.d/fail.conf && systemctl daemon-reload && systemctl restart phone-display`，按几下方向键，`grep 'drawing on the CPU' /run/phone/gui.log | tail -1`。完了 `rm /run/systemd/system/phone-display.service.d/fail.conf && systemctl daemon-reload && systemctl restart phone-display`。
   2. 在 GPU 路径上崩了（Shell 接住）：`kill -SEGV $p`，等 3 s，`w`。再按几下方向键、打开一个应用看画面。然后 `systemctl restart phone-display`，`w`。
   3. 热（Shell 接住）：从第 1 步挑一个温区的 `type`（哪个都行，这一步只看退路），给 displayd 一个低于室温的热限：

```
mkdir -p /run/systemd/system/phone-displayd.service.d
printf '[Service]\nExecStart=\nExecStart=/usr/bin/phone-displayd --run-dir /run/phone --panel auto --thermal-zones <type> --thermal-cap 20\n' > /run/systemd/system/phone-displayd.service.d/hot.conf
systemctl daemon-reload && systemctl restart phone-displayd; sleep 15; w
```

      再把 `--thermal-cap 20` 改成 `90`，`systemctl daemon-reload && systemctl restart phone-displayd; sleep 15; w`。完了 `rm -r /run/systemd/system/phone-displayd.service.d && systemctl daemon-reload && systemctl restart phone-displayd`。
5. 不是 GPU 测试镜像的：删掉 `gpu.conf`，`systemctl daemon-reload`，重启 `phone-display`（它留着会盖过第 6 步的 `PHONE_PAINT_GPU`）。
6. 拔线掉的电（可选，[42](42-gpu-rendering.md) §11.4 第 3 条要它；每条路一次，同一天，手机凉着开始，同一个 Wi-Fi）：在手机上做一段放十遍的固定操作，开头等 60 s 留给拔线：

```
f=$(ls -t /var/lib/kario-test/results/*/perf.play | head -1)
{ echo 'sleep 60000'; for i in 1 2 3 4 5 6 7 8 9 10; do cat "$f"; done; } > /run/energy.play
mkdir -p /run/systemd/system/phone-display.service.d
printf '[Service]\nEnvironment=PHONE_PAINT_GPU=0 PHONE_PAINT_PLAY=/run/energy.play\n' > /run/systemd/system/phone-display.service.d/energy.conf
```

   电脑上 `$W power-start`，手机上 `systemctl daemon-reload && systemctl restart phone-display`，马上拔线，屏幕亮着不碰它；正好 30 分钟后插回，`$W power-stop collect`，手机上 `ls -l --time-style=+%T /run/phone/paint-stats.json`（放完的时刻，要在插回以前；不然下次少放几遍）和 `grep -o '"cpu_time": *{[^}]*}' /run/phone/paint-stats.json`。再把 `energy.conf` 里的 `0` 改成 `1`，手机放凉以后照样做一遍。完了 `rm /run/systemd/system/phone-display.service.d/energy.conf /run/energy.play && systemctl daemon-reload && systemctl restart phone-display`。两次各用了多少电：`power.txt` 前后两个快照的 `charge_now` 之差（µAh）。

- 应该：第 1 步有几个温区（`cpu*`、`gpu*`、电池、机身之类的 `type`），`/sys/class/devfreq/` 下有 Adreno 的（`5000000.gpu` 之类），渲染器的 `fdinfo` 有 `drm-driver: msm`、`drm-engine-gpu`（内核太老没有就记下，第 2 步的 GPU busy 是 0，照样做）。第 3 步每条路的 `drawn` 是它自己（`compose` 的不是 `cpu`），四个 `PASS`/`FAIL` 都记下；`renderer CPU` 和第 2 步同一条路的 CPU 差不多（第 2 步多出放完到下一次之间的一点）；CPU 路径的 GPU busy 差不多是 0。`renderer GPU` 一行末尾是 `msm`，和第 2 步同一条路最后的 GPU busy 差不多（同样少放完以后的一点）；CPU 路径的是 `0.00 s busy`，`compose` 的不是 0、带 `at N MHz`（N 大致在第 1 步 `available_frequencies` 的范围里）；没有这一行而 `gui.log` 有 `the Shell did not answer with the GPU's time`：把 `shell.log` 里 `its GPU's time` 那一行交给机主。第 4.1 步 `gui.log` 有 `... drawing on the CPU from now on`。第 4.2 步 `shell.log` 有 `renderer: the renderer died on the GPU path (signal: segmentation fault...); the renderers from now on draw on the CPU`，`w` 给的是新的进程号和 `PHONE_PAINT_GPU=0`，画面照常、按键照常，有一份渲染器崩溃的报告（§14.51 第 5 步）；重启 `phone-display` 以后 `w` 没有 `PHONE_PAINT_GPU=0`，`gui.log` 又有 `composing with`。第 4.3 步 20 以后 15 s 内 `renderer: the phone is hot; starting it again on the CPU`、`PHONE_PAINT_GPU=0`，没有崩溃报告；90 以后 `renderer: the phone cooled down; starting it again on the GPU path`，`w` 没有 `PHONE_PAINT_GPU=0`。第 6 步两次都在插回以前放完。
- 改不改：照 [42](42-gpu-rendering.md) §11.4 的四条比第 3、6 步的数，两遍都满足才把 `sku/boards/oneplus-fajita.toml` 的 `paint_gpu` 改成 `compose`（还要在 GPU 测试镜像上日常用几天）；不满足就不改，把差在哪写进 42 §11。`compose` 的 GPU busy 加上它的 CPU 比 CPU 路径的 CPU 还多、第 6 步也多掉电：热时回 CPU 那一条（42 §11.3）是对的；反过来 `compose` 明显省电：那一条要反过来，交给机主。第 1 步找到了机身或电池的温区：把它的 `type` 交给机主，写进 6T 的 displayd 单元（`--thermal-zones`，42 §11.4 末尾）。
- 记到：本节（日期、镜像、第 1 步的输出、第 3 步两遍的表和 `renderer CPU`、`renderer GPU` 行、第 2 步每条路的一行、第 4 步每一小步的 `w` 和日志行、第 6 步两次的 µAh 和 `cpu_time`）；[42](42-gpu-rendering.md) §11.1 加一段「一加 6T，<日期>」，§10 末尾加一行；中文和英文一起改。第 4 步没有那几行日志、或者崩了以后渲染器没再起来：`/run/phone/shell.log`、`/run/phone/gui.log` 的最后 50 行和 `journalctl -b -u phone-display | tail -50` 交给机主。
- 不要：在自测、`bench` 跑着的时候量；插着 USB 比第 6 步的电；把 `gpu.conf`、`fail.conf`、`energy.conf`、`hot.conf` 留着；第 4.3 步在 displayd 的单元里写死温区（这一步的 20 °C 只为试退路）。

### 14.56 打开应用时提频到第一页（冷启动；整机；**未上真机**）

开发机上做的、量的见 [37](37-motion.md) §5 第 13 条「冷启动」：用户打开一个没有进程的应用，从起进程之前到 Shell 收到它的第一页（最多 1.5 s），Shell 的组和这个应用的组 `cpu.uclamp.min` 是 40%（应用的组在进程的第一条指令之前就写上，2026-12-09），第一页以后再 200 ms 让它画上面板；还在跑的应用、后台起的不提。开发机没有 uclamp，只量了基线。6T 上要看：提得上、按时落回来；开着、关着各从起进程到第一页上屏多快。准备：这棵树合并这项以后构建的整机镜像，§14.47 第 1 步过了（内核有组的 uclamp；没有的话日志是 `boost: off (…)`，开着关着一样，不用比）；§14.1 的 `$W`，`ssh root@172.16.42.1`；便签 karioui-notes 用 `kario device install examples/karioui-notes` 装上（开发者模式，[29](29-app-development.md) 的「调试」那一行）。下面的「结束」都是在「切换应用」里对它选「结束运行」：不要 `kill`，被杀算崩溃，10 分钟里崩 3 次的应用就不提了。

1. 有没有：`journalctl -b -u phone-display --no-pager | grep 'boost:'`。应该：`… and from an app's cold start to its first page (1.5s at most) …`。
2. 看它动：开一个登录跑 `while :; do echo "$(date +%T.%N | cut -c1-12) $(cat /sys/fs/cgroup/system.slice/phone-display.service/cpu.uclamp.min) $(cat /sys/fs/cgroup/phone-apps.slice/app-com.phone.calc-*.scope/cpu.uclamp.min 2>/dev/null)"; sleep 0.02; done`。结束计算器，回主菜单打开它，不按键等 2 秒；回主菜单，马上再打开它（这次它还在跑）。然后 `journalctl -o short-precise -u phone-display --since -1min --no-pager | grep -e 'com.phone.calc ready' -e 'com.phone.calc first page shown'`。应该：打开后第一行就是 `40.00`（Shell 的组），计算器的 scope 一有就是 `40.00`；`first page shown` 那一刻以后 0.3 s 内两个都回到 `0.00`，不等满 1.5 s；第二次打开只在按键以后 0.2 s 是 `40.00`（按键的窗口）。
3. 比：一遍是四个应用各冷打开 5 次（每次先结束它，回主菜单停 2 秒再打开，等第一页出来），顺序：时钟、设置（Go）、hello-ts、便签 karioui-notes（TypeScript）。记下这遍开始的时间，完了取 `journalctl -u phone-display --since '<开始的时间>' --no-pager | grep -e 'ready .* after start' -e 'first page shown'`，再 `phone-shell --dump; grep -A 16 '"boost"' /run/phone/shell-dump.json`。开着做一遍；只关掉冷启动的提频（按键、动画照提，两遍只差在冷启动；日志那一行变成 `… while the renderer animates, not in a cold start (PHONE_BOOST_COLD_MS=0) …`）：

```
mkdir -p /run/systemd/system/phone-display.service.d
printf '[Service]\nEnvironment=PHONE_BOOST_COLD_MS=0\n' > /run/systemd/system/phone-display.service.d/cold-off.conf
systemctl daemon-reload && systemctl restart phone-display
```

   再做一遍；`rm /run/systemd/system/phone-display.service.d/cold-off.conf`、`systemctl daemon-reload`、`systemctl restart phone-display`，开着再做一遍（两遍开着的差是噪声）。
4. Go 应用在真的操作里（可选，和 §14.47 第 4 步一起跑）：`$W --perf cpu-full --perf-env PHONE_BOOST_MIN=0 perf collect` 和 `$W --perf cpu-full perf collect` 各两遍；每遍 Shell 重新起，`gate.play` 里的通讯录、短信、设置、图库都是冷启动。记下 `perf.txt` 的 `start ms`（最慢的那个）、`perf-cpu-full.json` 的 `"start"`（每个应用一个，`grep -A 12 '"start"'`）和 `perf-cpu-full.dump.json` 的 `boost`。
- 应该：第 3 步开着时转储的 `cold_ended` 几乎都是 `page`，没有 `cap`（有就是哪个应用的第一页过了 1.5 s 还没来：记下来）；`first page shown` 每个应用 5 次的中位数开着的比关着的低，差得超过两遍开着之间的差；hello 前的那段（`ready … after start`）和到第一页上屏的那段都该变短。大约多少：开发机上同样四个（时钟、设置、hello-ts、便签）的基线见 [37](37-motion.md) §5 第 13 条；6T 上小应用关着时约 80–90 ms（[29](29-app-development.md) 报告 007）。
- 改不改：开着关着的差在噪声以内：先看第 2 步，下限真写上了没有，写上了还没用，冷启动的提频可以去掉（按键的不动）；有 `cap`、而那个应用的第一页在 1.5–3 s 之间：它是在等 CPU 以外的东西，查它为什么慢，不要把上限加大；第 2 步落回 `0.00` 比 `first page shown` 早：200 ms 不够画第一页，记下差多少。改了就照 [37](37-motion.md) §5 第 13 条改那一条和这一节。
- 记到：本节（数、日期、镜像）；[37](37-motion.md) §5 第 13 条「冷启动」、[28](28-battery.md) §9 的「**未上真机**」换成结果；中文和英文一起改。
- 不要：在自测、`bench` 跑着的时候量；用 `kill` 结束应用（算崩溃，三次以后就不提了）；把 `cold-off.conf` 留着。

### 14.57 电量日志里 CPU 和 GPU 按频率的时间（整机；**未上真机**）

开发机上做的、测的见 [28](28-battery.md) §5.1「按频率的时间」：电量日志每一行带 CPU 每个调频策略和 GPU 在每个频率上的时间，`phone-powerlog report` 多一节 `Time at each frequency while awake`，亮屏、醒着熄屏、插着电源各一行，给四档的时间占比和平均频率（`avg`）。要回答的：一夜待机里醒着的那部分 CPU 跑得多高（报告 009 第 026 项，§16.16），按键提频（§14.47）多跑了多少高频。6T 上要看：读得到没有，和手取的 `time_in_state` 对不对得上。准备：这棵树合并这项以后构建的整机镜像（测试镜像，带 USB 控制台）；内核选项不用改（`CONFIG_CPU_FREQ_STAT=y`、`CONFIG_PM_DEVFREQ=y`，fajita-work 2026-11-30 最后一次构建的 `.config` 里都有）；§14.1 的 `$W`，`ssh root@172.16.42.1`。

1. 有没有（插着线，几分钟），USB 控制台里：

   ```
   ls /sys/devices/system/cpu/cpufreq/ /sys/class/devfreq/; head -n 3 /sys/devices/system/cpu/cpufreq/policy*/stats/time_in_state; cat /sys/class/devfreq/*gpu*/trans_stat
   grep -c '"freq"' /var/lib/phone/power.jsonl; grep -o '"nofreq":[^]]*]' /var/lib/phone/power.jsonl | sort | uniq -c
   ls /sys/kernel/debug/energy_model/; cat /sys/kernel/debug/energy_model/cpu*/cpus /sys/kernel/debug/energy_model/cpu*/flags; dmesg | grep 'EM: '
   grep -o '"unit":"[a-z]*","from":"[^"]*"' /var/lib/phone/power.jsonl | sort | uniq -c
   ```

   能耗模型（2026-12-06 以后的镜像）：`energy_model` 里有 `cpu0`、`cpu4`，`cpus` 是 `0-3`、`4-7`，`flags` 是 `0x1` 或 `0x3`，`dmesg` 里两行 `EM: created perf domain`；日志里是 `"unit":"uW","from":"flags 0x1, kernel 7.1"`（或 `0x3`）这样的。没有 `energy_model` 目录或 `dmesg` 里没有那两行：记下 `dmesg | grep -i -E 'EM|opp|cpufreq'`，交给机主（模型要设备树的 `dynamic-power-coefficient` 和硬件频率表的电压）。`unit` 不是 `uW`：抄下那一行，报告里的能耗估计这时是 unknown。
   应该：有 `policy0`、`policy4`，devfreq 里有 `5000000.gpu`（也许还有 UFS 的 `1d84000.ufshc`：2026-12-06 以后的镜像日志也读它，报告里是 `gpu` 后面那一块）；`time_in_state` 每行「kHz 时间」，`trans_stat` 是一张表，最后一列 `time(ms)`；日志里有带 `"freq"` 的行（这个镜像起来以后的每一行都有）；`nofreq` 没有，或只有 `"nofreq":[]`。有 `["gpu"]`：Shell 没找到 GPU 的 devfreq，记下 `ls -l /sys/class/devfreq/`；有 `["cpu"]`：哪个 policy 都没有 `stats/`（内核没有 `CONFIG_CPU_FREQ_STAT`），交给机主（kario-bsp 的内核配置）。
2. 一夜待机以后（就是 §14.19 第 2 项那一夜，不用另做）：早上的 `power-report.txt` 里找 `Time at each frequency while awake`，整节抄下。看 `awake, screen off` 那几行：`policy0`、`policy4` 的 `avg` 和最高一档的占比，`gpu` 的 `of awake`，有 `1d84000.ufshc` 那一块的话它的 `of awake`（UFS 在读写的时间）；`not read` 是 `-` 或很少。应该：熄屏醒着时 CPU 多数时间在最低一档（醒来那几秒的活很少），`gpu` 的 `of awake` 接近 0 %（熄屏时 GPU 该关着）。不是这样：最高一档占得多，是熄屏时有东西让 CPU 跑满，对着同一份报告的 `Services by CPU time` 看是谁；`gpu` 开着，熄屏几秒后记下 `cat /sys/class/devfreq/5000000.gpu/device/power/runtime_status`。
3. 打 10 分钟字（拔着线：插着线时这几段算 `on external power`，不算 `screen on`）：USB 控制台里 `date +%H:%M` 记下时刻，拔线；按电源键亮屏，打开短信给自己写一条长消息，连着打 10 分钟字（不熄屏、不切走）；按电源键熄屏，插回线，再 `date +%H:%M`，然后 `phone-powerlog report -since <前一个时刻> -until <后一个时刻> > /var/lib/kario-test/freq-typing.txt`，看 `screen on` 那几行。应该：`counted` 约 10 分钟、`of awake` 约 100 %（`policy4` 明显低于 100 % 是大核下过线）；`policy4` 的 `avg` 比第 2 步熄屏时高；`gpu` 的 `of awake` 比熄屏时高（渲染器走 GPU 时；走 CPU 时接近 0，§14.4）。
4. 和手取的对一对（可选，插着线，亮屏）：用 §14.47 第 4 步的 `s`、`d`。电脑上 `s a0; date +%s`，按两下电源键（熄屏再亮屏：日志里各记一行），在联系人里按住 ↓ 滚 1 分钟，再按两下电源键，`date +%s; s a1; d a0 a1`。USB 控制台里 `phone-powerlog report -since @<第一个 date> -until @<第二个 date>`：`on external power` 一行每个 policy 的 `avg` 和 `d` 的 Mcycles 除以那个 policy 各行毫秒数之和（换成秒）差不到 5 %，`counted` 和那个和差不到几秒（`d` 从 `s a0` 算到 `s a1`，比日志的两行各宽几秒）。差得多：两份都交给机主。
5. 能耗估计和电量计比（拔着线，约 15 分钟；第 1 步有能耗模型时）：多出来的 CPU 活，估计多出来的功率和电量计多出来的电流应是一个量级。USB 控制台里先 `cat /sys/kernel/debug/energy_model/cpu4/ps:*/power | sort -n | tail -n 1`（大核最高一档一个核的功率，µW），再 `date +%s` 记下（叫它 T），`nohup sh -c 'sleep 420; timeout 360 taskset -c 7 sh -c "while :; do :; done"' > /dev/null 2>&1 &`（7 分钟后让 CPU 7 空转 6 分钟），从记下 T 那一刻起用手机以外的表计时；拔线，亮屏，打开设置 › 电池，不再碰别的：每 20 秒按一下 ↓ 或 ↑ 让屏幕一直亮，第 1、5、8、12 分钟各按两下电源键（熄屏再亮屏：日志里各记一行）。第 13 分钟插回线，USB 控制台里 `phone-powerlog report -since @$((T+30)) -until @$((T+330)) > /var/lib/kario-test/energy-idle.txt; phone-powerlog report -since @$((T+450)) -until @$((T+750)) > /var/lib/kario-test/energy-busy.txt`。每份看 `Battery` 表 `screen on` 的 `mA` 和按频率的时间里 `policy4` 的 `screen on` 一行。应该：忙的那份 `policy4` 的 `mean (est.)` 比闲的多约开头那个最高一档的功率（换成 mW），它的 `avg` 接近大核的最高频率；电量表的 `mA` 忙的比闲的多，多出来的 mA 乘 3.85 V 和多出来的 `mean (est.)` 差两倍以内（估计不含簇、内存和稳压器的损耗，电量计也有误差）。差得远或 `mean (est.)` 是 `unknown`：两份都交给机主。
- 记到：本节（日期、镜像、第 2、3 步抄下的那一节、第 4 步差多少、第 5 步两份的 `mA` 和 `policy4` 那行）；[28](28-battery.md) §5.1「按频率的时间」和「能耗估计」的「**未上真机**」换成结果；提频的比较照 §14.47 记。中文和英文一起改。交给机主：第 2 步熄屏醒着时两个 policy 的 `avg`、最高一档的占比和 GPU 的 `of awake`，和 §14.19 第 2 项的数放在一起；第 3 步的 `screen on` 那几行；第 5 步的两份。
- 不要：插着线做第 3、5 步；拿插着线时（`on external power`）的数和拔着线的比耗电；把能耗估计当成量出来的数。
### 14.58 熄屏时谁叫醒 CPU：每个进程、每个中断（整机或 chroot；**未上真机**）

开发机上量的和改的见 [28](28-battery.md) §3「熄屏时谁叫醒 CPU」：熄屏后 Shell 的例行检查、主循环和渲染器的看门狗对齐到同一个 5 秒的格子一起醒，不再给每个事件设帧定时器；audiod 没东西放、没在录、没有通话 3 秒后关掉声卡（aplay 退出），不再每秒醒 50 次；displayd 没有温度区就不读；smsd 没有存不下的消息就不设重试定时器。开发机上整套服务从每秒 310 次降到 9 次。6T 上要看：这几个进程熄屏时是不是也这么少醒；开发机上没有的（telephonyd 接 ModemManager、ModemManager、iwd、systemd、journald、dbus、内核线程）各醒多少；哪些中断在叫醒 CPU；声卡待机以后第一声晚多少。整项**未上真机**。

- 跑（整机 `$W` 或 chroot `$K`，§14.1；线插着）：
  1. 熄屏时让手机醒着，量的才是醒着的次数：整机上打开开发者选项「连着信任的电脑时不休眠」（[28](28-battery.md) §4.1）；chroot 里挂起归 Nura，看第 2 步结果里的 `suspends`。按电源键熄屏，等 1 分钟。
  2. `$W wakeups`（10 分钟；`wakeups=S` 是 S 秒），这期间不碰手机。结果在这次运行的 `wakeups-<时间>.txt`：每个进程 10 分钟里醒了几次（所有线程的自愿上下文切换）；「budget」一节（2026-12-08 起，先 `$W push`：套件带上性能门槛的 `idle-budget.txt`）是 Kario 的进程每分钟醒几次、对着预算 `ok` 还是 `OVER`，最后 `PASS` 或 `FAIL`（[28](28-battery.md) §3「熄屏时的唤醒预算」）；每个中断几次、`suspend_stats` 前后，Shell 自己数的（转储的 `screen_off_wakes`），最后是 `/proc/timer_list` 里排着的定时器。等着的 ssh 会话（dropbear 或 sshd）也在表里，不算。
  3. 关掉那个开发者选项，再熄屏、再 `$W wakeups`：这回手机该挂起，看 `suspends` 前后差多少、表里还剩谁。
  4. 待机以后的第一声：熄屏 1 分钟后按一下键亮屏（有按键音的话听它），再让第二部手机打过来，听铃声是不是一响就有。
- 应该：第 2 步 `phone-shell` 每秒 3 次以下（开发机 2.6 次）、`phone-audiod` 0.5 次以下（以前 6T 上 aplay 一直开着声卡，至少每秒 50 次），`phone-displayd`、`phone-smsd`、`phone-paint` 各 0.6 次以下；`screen_off_wakes` 的 `timer_instants` 大约是 `seconds` 的五分之一（每 5 秒一个时刻），`frame_timers` 是 0；「budget」一节是 `PASS`（预算是开发机上定的：6T 上超了的那几行连同 `wakeups-*.txt` 交给机主，由机主定是改代码还是改预算）；中断里排在前面的是每个 CPU 的 `arch_timer`，再是基带、Wi-Fi 的。第 3 步 `suspends` 涨了，表里的次数比第 2 步少得多。第 4 步按键音、铃声和以前一样马上响（aplay 起来在 0.1 秒以内，听不出来）。
- 记到：本节；[28](28-battery.md) §3「熄屏时谁叫醒 CPU」的表加一列「6T」（日期、镜像）；中文和英文一起改。表里排在前面的不是 Kario 的进程（ModemManager、iwd、journald……）：把那几行和它们的 `cat /proc/<pid>/status`、`cat /proc/<pid>/stack` 交给机主。telephonyd 每秒醒一次以上是它的 1 秒定时器（`MmModem::tick`，[28](28-battery.md) §9 里还没改的）。第 4 步听得出晚：记下大概多久，把 `journalctl -u phone-audiod --since -5min` 交上来。
- 不要：在自测、`bench`、`power-sample` 跑着的时候量；量完忘了关开发者选项。
### 14.59 熄屏时的 Wi-Fi：节能、Shell 不扫描，推送跟着睡眠（2026-11-30；单元测试 ✓；整项**未上真机**）

做了什么（[28](28-battery.md) §3「熄屏时 Wi-Fi 少干活」，`shell/wifiidle.go`、`programs/pushd`）：
- 熄屏时 Shell 把每个 station 接口的节能模式（power save）关着的打开，和每次挂起前那一步是同一个函数；亮屏时不关（内核默认开，安卓亮屏时也开着，只有低时延锁才关）。又见它关着时日志说是不是同一个接口：`wifi: screen off: Wi-Fi power save was off on wlan0 again, 12m0s after the Shell turned it on (the same interface); turned on` 是接口还在、有人把它关了（iwd、驱动、固件重启），`… again: a new interface (index 5, was 3); turned on` 是接口重建了（iwd 或驱动重启）：查 §16.19 里每次挂起前它都关着是谁关的。设不上记一行 `wifi: screen off: Wi-Fi power save off (wlan0: …)`，同样的错只记一次。
- 6T 的 ath10k 没有节能的模块参数：节能经 nl80211 到 mac80211，再由 ath10k 交给固件（`WMI_STA_PS_MODE_ENABLED`，固件闲 `dynamic_ps_timeout` 以后睡，mac80211 默认 100 ms）。所以 kario-bsp 不要补丁。熄屏时跳过 DTIM 信标（安卓高通驱动的做法）ath10k 经 mac80211 没有开关，**未查**、**未做**。
- 熄屏时 Shell 不让 iwd 为它扫描：网络列表（`wifi.state`）等亮屏；通讯录、日历同步看 Wi-Fi 连没连以前要网络列表、每次都让 iwd 扫一遍（亮屏时也这样），现在只问连着的网络；网络定位只在 station 换了接入点（iwd 的 `ConnectedAccessPoint`，iwd 不报时按网络）或没连着时才扫，连着同一个接入点就当手机没动，用 iwd 上次扫到的。Shell 不看运动传感器（**未做**）。
- iwd 自己（`main.conf` 没改）：连着时不周期扫描，信号低于 `RoamThreshold`（2.4 GHz −70 dBm、5 GHz −76 dBm）才扫描找漫游的接入点，一直弱就每 `RoamRetryInterval`（60 秒）再试；睡着时固件报的信号变化不叫醒手机（§16.17）。「只在信号弱时漫游扫描」就是它的默认。
- 推送的心跳和 DTIM：心跳间隔照旧按网络学（30 秒起，最长 28 分钟，[21](21-push.md) §2），不跟 DTIM 走。心跳是网关发给手机的 `ping`：节能时接入点把它存着、在信标的 TIM 里报，射频在下一个它听的 DTIM 信标取走（DTIM 是 1 到 3 个信标，约 0.1–0.3 秒）；pushd 等 3 个心跳周期（至少 45 秒）没收到才算断，DTIM 的延迟比它短几个数量级。缩短间隔只多叫醒射频（Wi-Fi 和移动数据共用一个间隔）。接入点的空闲超时（hostapd 默认 300 秒）到了先发空数据帧问，WoW 里固件照答，不会因为手机不说话被踢（**推断**）。
- 睡着时才有事：WoWLAN 只为断线叫醒手机，网关的 `ping` 和推送被固件丢掉；网关的 TCP 重传约 15 分钟（Linux 的 `tcp_retries2`）后放弃这条连接，手机这边却还连着。pushd 以前的看门狗是 Go 的定时器，挂起的时间不算，要醒着的时间累计到 3 个心跳（28 分钟的心跳就是醒着 84 分钟，熄屏的手机要好几天）才重连。现在看门狗是 `CLOCK_BOOTTIME` 的 timerfd（不叫醒手机），过了 3 个心跳以后手机第一次醒来（最迟 15 分钟的维护唤醒）就重连；在 Wi-Fi 上大半睡过去的沉默不算 NAT 超时，学到的心跳不变，日志 `gateway silent for 1h25m0s on Wi-Fi, 1h24m50s of it asleep; heartbeat stays 28m0s`；移动数据上基带为每个 `ping` 叫醒手机，沉默照旧算 NAT 超时。所以睡着时走 Wi-Fi 的推送：网关的重传正好落在手机醒着的那十来秒就到，不然等这次重连时网关补发（28 分钟的心跳最晚约 1 小时 40 分钟）。马上到要给推送连接配 WoWLAN 的包匹配（§16.17「没做」第 1 条，**未实现**）。
- 单元测试：`TestWifiScreenOffScans`、`TestAccountSyncAsksWifiForNoScan`（旧代码上失败：扫了 1 次）、`TestWifiScreenOffPowerSave`，pushd 的 `TestSilenceAsleep`（去掉 Wi-Fi 那一条就失败：心跳从 4 分钟缩到 2 分钟）、`TestBootTimer`。自测没加：模拟器不挂起，Shell 在那里不配 Wi-Fi 的挂起、熄屏节能（不碰没法睡的板子的网卡），iwd 扫没扫屏幕上也看不出。

在手机上（这棵树合并这项以后构建的试用镜像，推送走云端网关，§14.48 的准备；一个能上网的 Wi-Fi，记下 2.4 还是 5 GHz，不写名字；USB 控制台的 SSH，§7；`T=/var/lib/kario-test`）：

1. 熄屏时的节能（插着电脑，几分钟）：连上 Wi-Fi，按电源键熄屏，10 秒后 `journalctl -b -u phone-display | grep -o -e 'wifi: screen off: .*' -e 'sleep: Wi-Fi power save.*' | tail -n 5`，镜像里有 `iw` 时再 `iw dev wlan0 get power_save`。亮屏等 2 分钟，再熄屏，再看一次。
2. 熄屏时 Shell 不扫描（插着电脑：插着线手机不睡，正好量醒着熄屏的时候）：打开设置 › Wi-Fi，另开一个 SSH 数 iwd 开始扫描的次数：

   ```
   n() { timeout "$1" busctl --json=short monitor net.connman.iwd | grep -c '"Scanning":{"type":"b","data":true}'; }
   n 60; echo "screen on, the Wi-Fi page open"
   ```

   接着按电源键熄屏（设置页留着），马上 `n 600; echo "screen off"`，10 分钟后亮屏。同时记下信号（状态栏的格数）。
3. 推送睡着时（拔着线，2 小时以上；可以和 §14.48 第 3 步一起做）：连着 Wi-Fi，等 `journalctl -b -u phone-pushd | grep connected=true` 有了。记下时刻 `S`（本地时间），拔线熄屏，不碰它；第 30、90 分钟用第二部手机在聊天示例里给这台各发一条。2 小时后亮屏，记下两条消息到了没有、各在通知中心里是几点，再插线：

   ```
   { journalctl -b -u phone-pushd --since "$S" --no-pager | grep -o -e 'gateway silent for .*' -e 'gateway connection lost while idle.*' -e 'heartbeat now .*' -e 'connected=true' | sort | uniq -c
     echo "woke: $(journalctl -b -u phone-display --since "$S" --no-pager | grep -c 'sleep: woke after')"
   } > $T/push-asleep.txt; cat $T/push-asleep.txt
   ```

- 应该（**推断**）：第 1 步 `Power save: on`；Shell 的行没有（本来开着）或 `… was off on wlan0; turned on`；第二次又见 `again` 时看括号（上面），`the same interface` 时再 `journalctl -b -k | grep -c -e 'firmware crashed' -e 'ath10k.*restart'`。第 2 步亮屏开着 Wi-Fi 页一分钟 6 次左右（每 10 秒一次），熄屏 10 分钟 0 次；信号弱（一两格）时 iwd 自己漫游扫描，每分钟最多一次，记下。第 3 步每过约 3 个心跳一行 `gateway silent for … on Wi-Fi, … of it asleep; heartbeat stays …`，后面跟着 `connected=true`；没有 `heartbeat now` 变短、没有 `gateway connection lost while idle`；两条消息在亮屏前到了（通知的时刻比发的时刻晚多少都记下）。
- 改不改：第 1 步每次都 `the same interface`：找关它的（iwd 的 `[DriverQuirks]`、驱动、固件重启），交上那几行内核日志；第 2 步熄屏还在扫、信号又不弱：把 `n` 的输出和 `journalctl -b -u iwd --since '-15 min'` 交上来；第 3 步消息晚到 1 小时以上：做 WoWLAN 的包匹配（§16.17「没做」第 1 条）；有 `heartbeat now` 变短：pushd 把睡着的沉默当成了 NAT 超时，交上 `push-asleep.txt`。
- 记到：本节（日期、镜像、频段、每步的数）；[28](28-battery.md) §3 那一段的「**未上真机**」；中文和英文一起改。
- 不要：贴 Wi-Fi 的名字、地址、设备号；插着线做第 3 步（插着线手机不睡）。

### 14.60 开机后预先做好字形：轮廓和覆盖率（渲染器；**未上真机**）

做了什么见 [37](37-motion.md) §2.14：开机后画面板的 phone-paint 在一个 `SCHED_IDLE`、`uclamp_max` 为 0 的线程上一次一个字形地做界面的字和 GB2312 一级字库其余的字的轮廓，再在画图线程学到的最常见的位置上把界面最常用的 256 个字栅格化（2026-12-01）；只在面板亮着、屏上没在动、内存不紧、1 秒没有输入时做；轮廓和覆盖率一共最多占内存的 1/128（6T 上 12 MB）；Shell 的 `memory` 消息让它放掉。开发机上轮廓花 24–32 ms 的 CPU，1080×2340 上的覆盖率再花约 70 ms（放得下的 6.9 MB）；一页约 200 个新字形第一次画，只有轮廓时快 1.1–1.5 ms，字的覆盖率也做好了快 5.9–6.1 ms；6T 上整项**未上真机**，`uclamp_max` 真设上**未验证**。

- 跑（整机，这棵树合并这项以后构建的镜像；`ssh root@172.16.42.1`）：
  1. 开机，停在待机屏 10 秒，然后：`pid=$(pidof phone-paint); for t in /proc/$pid/task/*; do echo $(cat $t/comm) $(cat $t/sched 2>/dev/null | grep -E '^policy' ) $(awk '{print $14+$15}' $t/stat); done`（线程 `paint-warm`、它的调度策略和 CPU 的 tick 数）；再 `w=$(grep -l paint-warm /proc/$pid/task/*/comm | cut -d/ -f5); grep -i uclamp /proc/$pid/task/$w/sched; journalctl -b -u phone-display | grep 'without uclamp_max'`。
  2. `phone-shell --dump`（§8.1），然后看 `/run/phone/paint-stats.json` 里 `memory` 的 `warm`、`outlines` 和 `rss_anon`。
  3. 同一个镜像，在 `phone-display.service` 的环境里加 `PHONE_PAINT_WARM=0`（`systemctl edit phone-display`），重启，再做第 2 步；做完删掉。
  4. 两种都做：开机等 10 秒，打开设置，依次第一次进五个子页（它们的字是界面的字），再打开联系人（名字不在界面的字符串里的一个列表），用键往下翻两屏，再打开有对话的短信，在短信里打 `n`；`phone-shell --dump`，记下 `/run/phone/paint-stats.json` 里 `show_parts` 的 `key` 的 `draw`（每个键画了多久），有预热时再做一次第 2 步。
  5. 内存紧张：照 §14.1 跑 `--only '^(内存不足|内存紧张)'`，然后 `journalctl -b -u phone-display | grep -i memory`，再做第 2 步。
  6. 预热时核的频率：重启，开机后照第 4 步进设置的子页，最后一个键一放就跑 `for i in $(seq 40); do s=$(cat /proc/$pid/task/$w/stat); c=$(echo $s | awk '{print $39}'); echo $c $(cat /sys/devices/system/cpu/cpu$c/cpufreq/scaling_cur_freq) $(echo $s | awk '{print $14+$15}'); sleep 0.05; done`（`pid`、`w` 照第 1 步；两秒里每 50 ms 一行：预热线程在哪个核上、那个核的频率、预热的 tick）。
- 应该：第 1 步 `paint-warm` 的策略是 5（`SCHED_IDLE`），最多一百个 tick 左右（每秒 100 个；开发机上轮廓加覆盖率约 100 ms，是 10 个），之后不再涨；`/proc/…/sched` 里有 uclamp 的行时 `uclamp.max` 是 0（这个文件要内核开 `CONFIG_SCHED_DEBUG`，没有 uclamp 的行就跳过），journal 里没有 `without uclamp_max` 那一行。第 2 步 `warm` 约 1080 万字节（只有轮廓：待机屏上的汉字少，还学不出位置）；第 4 步以后的第 2 步接近 1258 万（12 MB 满了：覆盖率挤掉了界面以外的字的轮廓）。第 3 步 `warm` 是 0，`rss_anon` 低约 10 MB。第 4 步有预热时 `draw` 比没有时短，设置的子页短得最多。第 5 步用例跑完 `warm` 是 0，内存回到正常几秒后又是约 1080 万，再翻几页又接近 1258 万。第 6 步预热的 tick 涨的那几行，核的频率是它的最低一档（`scaling_available_frequencies` 的第一个），除非同一时刻那个核上还有别的在跑。
- 改不改：第 1 步的 tick 远超过 100（超过 1 s 的 CPU）：小核比估计的慢，考虑少做些（覆盖率少几轮，或只做界面的字的轮廓）或晚些做。journal 里有 `without uclamp_max`：括号里的错误码和 `zcat /proc/config.gz | grep UCLAMP`（有这个文件时）交上来（`EOPNOTSUPP` 是内核没开 `CONFIG_UCLAMP_TASK`，`do_phone_kconfig` 本该拦下）。第 6 步 tick 涨时频率在高档、那个核上又没别的：uclamp 没起作用，交上第 1 步和第 6 步的输出。有预热时第一个键反而慢：它没为输入停下（打字时看 `paint-warm` 的 tick 涨不涨）。内存回到正常后 `warm` 一直不回来：Shell 没发 `fine`（journal 里它的 `memory` 档）。
- 记到：本节（日期、镜像、每步的数字）；[37](37-motion.md) §2.14 的「**未上真机**」换成结果；中文和英文一起改。
- 不要：第 3 步以后留着 `PHONE_PAINT_WARM=0`。

### 14.61 发热降速：温控区、Shell 的档、内核和充电器（整机；**未上真机**）

做了什么见 [28](28-battery.md) §12：Shell 每 5 秒读温控区，按 CPU、GPU、电池、外壳分档，坏读数、没印证的跳变和读不出来的一次（第 3 次才不算这个温控区）不算，温时停提频、推迟后台任务、自动更新和预取的缩略图，热时渲染器最高 30 帧、背光暗 20%、提示，危急时亮屏提示、约 10 秒后关机。6T 上要看：有哪些温控区，平时和忙时多少度；Shell 认出了哪些；用内核的 `emul_temp`（`CONFIG_THERMAL_EMULATION`，6T 的内核有）假装热时各档做没做；内核自己的降频从哪里开始；接着充电器时 PMI8998 怎么管电池的温度。整项**未上真机**。

- 跑（整机，这棵树合并这项以后构建的镜像；§14.1 的 `$W`，`ssh root@172.16.42.1`；日志 `journalctl -b -u phone-display --no-pager | grep 'thermal:'`）：
  1. 有哪些：`for z in /sys/class/thermal/thermal_zone*; do echo "$z $(cat $z/type) $(cat $z/temp) $(cat $z/policy)"; done`，和上面的日志。
  2. 忙时：`for i in 1 2 3 4 5 6 7 8; do (while :; do :; done) & done`，然后 `for i in $(seq 12); do cat /sys/class/thermal/thermal_zone*/temp | tr '\n' ' '; cat /sys/devices/system/cpu/cpufreq/policy*/scaling_cur_freq | tr '\n' ' '; echo; sleep 10; done`，两分钟后 `kill $(jobs -p)`。屏幕亮着，看日志里有没有 `thermal: warm`、`thermal: hot`。
  3. 假装热（电池的温控区）：`z=$(dirname $(grep -l '^bq27411-0$' /sys/class/thermal/thermal_zone*/type))`；先 `cat /sys/class/backlight/*/brightness`；`echo 48000 > $z/emul_temp`，`cat $z/temp` 应该是 48000（不是：这种没有触发点的温控区不认 `emul_temp`，下面改用 `cpu0-thermal` 的那个，度数换成 91000、88000、86000、106000）；10 秒内看屏幕和日志（比真的温度高 20 度以上时 Shell 要两次读数才算，日志先有一行 `went from … in one read`），再 `cat /sys/class/backlight/*/brightness`，在设置里划一划看动画。然后 `echo 45000 > $z/emul_temp`，等 10 秒；`echo 43000 > $z/emul_temp`，等 10 秒；`echo 0 > $z/emul_temp`（回到真的温度）。
  4. 危急：`echo 61000 > $z/emul_temp`，看到横幅后 3 秒内 `echo 0 > $z/emul_temp`（不关机；回到真的温度也是跳 20 度以上，要下一次读数印证，`echo 0` 晚过下一次读就照样关机）；再 `echo 61000 > $z/emul_temp`，不动它，用秒表记到关机用了几秒。开机以后 `journalctl -b -1 -u phone-display --no-pager | grep -e 'thermal:' -e 'power:'`。
  5. 充电器：插着原装充电器，`grep -H . /sys/class/power_supply/pmi8998-charger/health /sys/class/power_supply/pmi8998-charger/status /sys/class/power_supply/bq27411-0/temp /sys/class/power_supply/bq27411-0/current_now`，第 2 步跑着时每 30 秒再读一次。
  6. 读错一次（这一步用 `cpu0-thermal`）：`c=$(dirname $(grep -l '^cpu0-thermal$' /sys/class/thermal/thermal_zone*/type))`；`echo 91000 > $c/emul_temp; sleep 4; echo 0 > $c/emul_temp`，然后看日志；没有 `went from` 那一行（4 秒里没赶上一次读）就再来一次。最后 `ls /sys/class/power_supply/bq27411-0/`。
  7. 读不出来（电量计）：第 3 步的 `$z`；屏幕亮着，`n=0; for i in $(seq 120); do cat $z/temp > /dev/null 2>&1 || n=$((n+1)); sleep 0.5; done; echo $n`（一分钟读 120 次，每次都经 I2C），第 2 步跑着时再来一次；然后 `journalctl -k -b --no-pager | grep -i -e bq27 -e i2c | grep -i -e error -e fail | tail`，`journalctl -b -u phone-display --no-pager | grep -c 'thermal: watching'`，`journalctl -b -u phone-display --no-pager | grep 'did not read'`。
  8. GPU 路径（只在 `gpu` 测试镜像上，§14.55；别的镜像跳过）：照第 3 步让电池到 48 度，10 秒内 `journalctl -b -u phone-display --no-pager | grep 'renderer:'`、`tr '\0' '\n' < /proc/$(pgrep -x phone-paint)/environ | grep PHONE_PAINT_GPU`；再照第 3 步降到 43 度，两条再看一次；最后 `echo 0 > $z/emul_temp`。
- 应该：第 1 步有 `cpu0-thermal`…`cpu7-thermal`、`aoss0-thermal`、`cluster0-thermal`、`cluster1-thermal`、`gpu-top-thermal`、`gpu-bottom-thermal`、tsens1 的 8 个、`pm8998-thermal` 和 `bq27411-0`，`policy` 是 `step_wise`；日志一行 `thermal: watching cpu0-thermal (cpu), …, bq27411-0 (battery)`，13 个（8 个 CPU、2 个 cluster、2 个 GPU、电池）。第 2 步记下各温控区两分钟里最高多少度、大核（policy4）的频率从什么温度起往下掉（LMh 95 度起）。第 3 步 48 度时提示「手机发热，正在降速降温」，日志 `thermal: hot (was normal): bq27411-0 (battery) at 48.0 C, limits 42/47/60`，背光的数是原来的约 80%，动画明显顿一些（每秒 30 帧）；45 度还是 hot；43 度 `thermal: warm (was hot)`，背光回去；0 以后 `thermal: normal`。第 4 步横幅「手机过热 · 正在关机降温」，熄着的屏也亮；第一次 `thermal: cooled under critical; not powering off`，不关；第二次 15 到 20 秒关机（从真的温度跳到 61 度，要下一次读数印证，比原来多 5 秒），上一次启动的日志有 `thermal: critical for 10s (…): powering off` 和 `power: poweroff`。第 5 步平时 `health` 是 `Good`；电池到 45 度上下时变成 `Warm`、`current_now` 变小，就是 PMI8998 的硬件 JEITA 在管；一直 `Good`、电流不变，记下最高的电池温度。第 6 步日志一行 `thermal: cpu0-thermal (cpu) went from … to 91.0 C in one read: counted once the next read agrees`，之后没有 `thermal: hot`、没有提示，屏幕不变；`ls` 里没有 `health`（这个内核的 bq27411 不报它，[28](28-battery.md) §12），有的话记下 `cat` 出来的值。第 7 步两次都是 0，内核日志里没有电量计、I2C 的错误；`thermal: watching` 一般只有 1 行（温控区的驱动比 Shell 晚起来时多一行；读不出来的那一次不再让它多记），没有 `did not read`。第 8 步 48 度以后 `renderer: the phone is hot; starting it again on the CPU (thermal level hot: bq27411-0)`、`PHONE_PAINT_GPU=0`，没有渲染器崩溃的报告；43 度以后 `renderer: the phone cooled down; starting it again on the GPU path`，没有 `PHONE_PAINT_GPU=0`（[42](42-gpu-rendering.md) §11.3）。
- 改不改：一个温控区 Shell 没认出来，或认错了类（日志的 `watching`）：改 `shell/thermal.go` 的 `thermalKind`；平时就到了温（比如 CPU 闲着 80 度以上）、或者第 2 步一下就到了热：按第 2 步的数改 `thermalLimits`；第 5 步电池过了 45 度还是 `Good`、电流不降：PMI8998 的 JEITA 没管，要在 kario-bsp 的内核里补（充电器驱动按温度写 `FAST_CHARGE_CURRENT_CFG`，或设好 JEITA 的阈值），交给机主，Shell 不做；没有 `emul_temp` 时（第 1、2 步、平时用）日志里就有 `not a temperature` 或 `went from`：那个传感器会读错，记下温控区、读数和前后的读数，交给机主（是驱动的错误值就加进 `shell/thermal.go` 的 `thermalFault`）；第 7 步不是 0、内核日志有错误，或日志里有 `did not read`：电量计的读会失败，记下多少次里失败几次、忙时多不多，交给机主（常常连着失败 15 秒以上就要看 kario-bsp 的 I2C 和电量计，或改 `thermalFails`）；第 6 步 `ls` 里有 `health`：电量计的过温标志用户态读得到，告诉机主（拿它互相印证就不用先改内核，[28](28-battery.md) §12「没做的」）。
- 记到：本节（日期、镜像、每步的数）；[28](28-battery.md) §12 的「**未上真机**」换成结果，「和内核的分工」「高温充电」两段按看到的改；中文和英文一起改。
- 不要：往 `cpu*`、`gpu*`、`cluster*` 的 `emul_temp` 写 110000 以上（内核的临界点，马上关机，没有提示）；做完不写 `echo 0` 把 `emul_temp` 留着；用吹风机、太阳晒给手机加热；在自测跑着时做。

### 14.62 内核卡死时留下记录：soft lockup、hard lockup、hung task、workqueue 卡住（整机；**未上真机**）

6T 的内核照 Nura 的配置，原来没有 soft lockup、hard lockup 和 hung task 的检测：内核卡死时什么也不写，pstore 里没有记录，「上次重启」最多说「看门狗复位」。kario-bsp 的补丁（`phone-fajita.cfg` 和 `tests/lockup-test.py`，2026-12-01；2026-12-03 发布，kario 钉的提交里有）打开三种检测：

- soft lockup：一个 CPU 在内核里 20 秒没让出（`watchdog_thresh` 10 的两倍），打出 `BUG: soft lockup - CPU#4 stuck for 23s! [modprobe:611]` 和调用栈，然后 panic（`CONFIG_BOOTPARAM_SOFTLOCKUP_PANIC=1`）。
- hard lockup：Nura 的配置没有 pseudo-NMI，所以是 buddy 那种：每个 CPU 在自己的定时器里查前一个 CPU 的定时器中断还在不在走，连续 3 次（约 12 秒）没走就打出 `CPU3: Watchdog detected hard LOCKUP on cpu 4`，然后 panic（`CONFIG_BOOTPARAM_HARDLOCKUP_PANIC=y`）。没有 NMI，卡住的那个 CPU 不回答，它的调用栈拿不到。
- hung task：一个任务在 D 状态（不可中断地等）120 秒，打出 `INFO: task … blocked for more than 120 seconds.` 和调用栈，只警告（`CONFIG_BOOTPARAM_HUNG_TASK_PANIC=0`）：往慢的 U 盘回写、卸载它（USB 主机，[27](27-usb-typec.md)）就能这样等两分钟，那不是卡死，重启会丢掉正在拷的东西。
- workqueue 卡住（kario-bsp 的又一个补丁，`phone-fajita.cfg` 和 `tests/lockup-test.py`，2026-12-04；还没发布，kario 钉的提交里没有）：一个 worker pool 里排着工作、30 秒（`workqueue.watchdog_thresh`）一件也没往前走，打出 `BUG: workqueue lockup - pool cpus=4 node=0 flags=0x0 nice=0 stuck for 31s!`，接着是忙着的 workqueue 和 pool（`in-flight: 87:blk_mq_run_work_fn for 31s`：正跑着哪个工作、跑了多久）和忙着的 worker 的调用栈，只警告（`CONFIG_WQ_WATCHDOG=y`、`CONFIG_BOOTPARAM_WQ_STALL_PANIC=0`）。

panic 以后 ramoops 存下记录，5 秒后热重启（`CONFIG_PANIC_TIMEOUT=5`，§14.52）。下一次开机 phone-lastboot 判为「看门狗复位」，设置 › 关于手机 › 上次重启下面一行是检测器自己那一行（以前是 `Kernel panic - not syncing: softlockup: hung tasks`），调用栈存进记录（`phone-lastboot show` 列出），Shell 留一份问题报告「手机卡死后已重启」（§14.51；普通的 panic 是「内核崩溃后手机已重启」），一次启动只一份。只警告过、随后被长按或硬件看门狗复位（保住了内存）的，phone-lastboot 从控制台里找检测器那一行，同样有这一行和报告（[17](17-app-sandbox.md) §5.2）。只在 pstore 留得住记录的地方 panic：phone-lastboot 每次开机看 `/sys/module/pstore/parameters/backend`，没有后端（ramoops 没起来）就把 `softlockup_panic`、`hardlockup_panic`、`hung_task_panic` 写回 0，只警告。`test_lockup` 是内核的测试模块（只有 root 加载得了，加载时做完就失败退出，不留在内核里），用来在手机上让每种检测各发生一次。

只警告、手机接着用的两种（hung task、workqueue 卡住）以前只在 journal 里（2026-12-04 起有报告）：Shell 在屏幕亮起时（至多每分钟一次，在循环之外）读这次开机 journal 里内核自己的行（`journalctl -b -o json _TRANSPORT=kernel SYSLOG_FACILITY=0`，接着上次读到的地方；用户空间写进 `/dev/kmsg` 的是 `LOG_USER`，不算），每次开机每个任务名留一份问题报告「系统有一部分卡住了」，workqueue 卡住一次开机一份；原因是检测器那一行，日志是它下面的调用栈（workqueue 的先是正跑着的工作）。同一个任务再被警告、Shell 重启以后都不再报（`reports/kernelwarned` 记着这次开机报过的名字），下一次开机再有就再报。熄屏时不读，没有自己的定时器；自测里关着（[40](40-testing.md) §13.1）。

耗电（推断，**未验证**）：唯一的定时器是每个 CPU 一个 hrtimer，每 4 秒一次（`watchdog_thresh` 的两倍除以 5），空闲的核也被它叫醒：醒着时 8 个核一共每秒 2 次；挂起（s2idle）时时钟冻住，一次也不响。8 个核的定时器开机时一起起，相位一直一样，大概是每 4 秒整簇醒一次。hard lockup 的检查就在这个定时器里，没有自己的定时器、perf 事件或中断；khungtaskd 120 秒醒一次。workqueue 的检测只有一个全局的定时器，每 30 秒一次，而且是 deferrable 的：`kernel/time/timer.c` 里 deferrable 定时器不挡 CPU 进 tickless、空闲路径不看它（`trigger_dyntick_cpu` 的注释；`fetch_next_timer_interrupt` 只看 local 和 global 两个 base，Nura 的配置是 `NO_HZ_IDLE`），所以它不叫醒任何核，只在某个本来醒着的核的时钟软中断里跑：看一遍各个 pool 的队列空不空。它比的进度时间戳（`last_progress_ts`）不开它内核也照样写；多出来的只有 `touch_softlockup_watchdog` 里写一个每 CPU 的时间。所以空闲时它不耗电。Shell 读 journal：亮屏时至多每分钟多起一次 `journalctl`，熄屏时什么也不做。对比：醒着时 PID 1 每 10 秒喂一次硬件看门狗（有预超时以前 15 秒，[28](28-battery.md) §7）；开发机上照设备的跑法量，Kario 的服务熄屏醒着时一共每秒醒约 9 次（[28](28-battery.md) §3）。熄屏的手机大多在挂起里，醒着的是每 15 分钟维护唤醒的 10–15 秒和来事的时候，所以一夜多出来的很少；亮屏时屏幕和渲染器的耗电大得多。

- 跑（整机：这棵树合并这项、又钉住带这个补丁的 kario-bsp 以后构建的镜像；`ssh root@172.16.42.1`；线可以插着）：
  1. 开着什么：`sysctl kernel.watchdog kernel.nmi_watchdog kernel.watchdog_thresh kernel.softlockup_panic kernel.hardlockup_panic kernel.hung_task_timeout_secs kernel.hung_task_panic`；`cat /sys/module/pstore/parameters/backend`；`journalctl -b -u phone-lastboot --no-pager | grep lockup`；`modinfo -n test_lockup`；`cat /sys/module/workqueue/parameters/watchdog_thresh /sys/module/workqueue/parameters/panic_on_stall`。
  2. 耗电：屏幕亮着、不动它（或者熄屏但插着线，`phone-bringup-awake` 不让它睡），`grep arch_timer /proc/interrupts` 隔 60 秒读两次；`sysctl kernel.watchdog=0`，再读 60 秒；`sysctl kernel.watchdog=1`；`echo 0 > /sys/module/workqueue/parameters/watchdog_thresh`，再读 60 秒；`echo 30 > /sys/module/workqueue/parameters/watchdog_thresh`。
  3. hung task（只警告）：`sysctl kernel.hung_task_timeout_secs=20; modprobe test_lockup time_secs=60 state=D &`，45 秒后 `dmesg | grep -A12 'blocked for more than'`；等 modprobe 结束（它报 `Resource temporarily unavailable`），`sysctl kernel.hung_task_timeout_secs=120`。然后熄屏、按电源键亮屏，看通知中心和设置 › 更多设置 › 开发者选项 › 问题报告（Shell 至多每分钟读一次：没有就过一分钟再熄屏亮屏一次）；再熄屏亮屏一次、`systemctl restart phone-display` 以后过一分钟熄屏亮屏一次，再看问题报告。
  4. soft lockup：`sync; modprobe test_lockup time_secs=40 disable_preempt=1`。屏幕和按键停住，20 多秒后 panic，再 5 秒手机自己重启。起来以后：设置 › 关于手机 › 上次重启和它下面那一行；`phone-lastboot show`；通知中心；设置 › 更多设置 › 开发者选项 › 问题报告。然后重启一次 Shell（`systemctl restart phone-display`），再看问题报告。
  5. hard lockup：`sync; modprobe test_lockup time_secs=60 disable_irq=1`，然后同第 4 步的检查。
  6. workqueue 卡住（只警告）：`echo 5 > /sys/module/workqueue/parameters/watchdog_thresh; sync; taskset -c 4 modprobe test_lockup time_secs=12 disable_preempt=1`：CPU 4 关着抢占忙 12 秒（不到 soft lockup 的 20 秒），它的 pool 里排着的工作跑不了，屏幕可能停一会儿。modprobe 结束以后 `dmesg | grep -A30 'workqueue lockup'`；`echo 30 > /sys/module/workqueue/parameters/watchdog_thresh`；然后熄屏亮屏，看同第 3 步。
  7. 取回：`$W collect`（`W` 照 §13.5）。
- 应该：第 1 步是 `1 1 10 1 1 120 0`，后端是 `ramoops`，journal 有 `lockup detectors: softlockup_panic, hardlockup_panic on, pstore's ramoops keeps the panic`，`modinfo` 给出 `test_lockup.ko` 的路径，workqueue 的两项是 `30` 和 `0`。第 2 步关掉 `kernel.watchdog` 以后每个核的 `arch_timer` 每分钟少约 15 次，关掉 workqueue 的那一项看不出差别。第 3 步有 `INFO: task modprobe:… blocked for more than 20 seconds.`、`state:D` 和带 `test_lockup` 的调用栈，手机照常、不重启；亮屏以后通知中心有「设置 · 系统有一部分卡住了」，报告的原因是那一行、日志是带 `test_lockup+` 的几帧；再亮屏、重启 Shell 以后还是这一份。第 4 步上次重启是「看门狗复位」，下面一行 `BUG: soft lockup - CPU#… stuck for …s! [modprobe:…]`，`phone-lastboot show` 在它下面列出带 `test_lockup+` 的几帧；通知中心有「设置 · 手机卡死后已重启」，报告的原因是那一行、日志是那几帧；重启 Shell 以后还是这一份，不多一份。第 5 步下面一行 `CPU…: Watchdog detected hard LOCKUP on cpu …`，报告没有调用栈（没有 NMI）。第 6 步有 `BUG: workqueue lockup - pool cpus=4 … stuck for …s!`，下面是 `Showing busy workqueues and worker pools:` 和 `pending:`、`in-flight:` 几行，手机不重启；亮屏以后又一份「系统有一部分卡住了」，原因是第一行 `BUG: workqueue lockup`，日志是 `in-flight:` 那几行和忙着的 worker 的调用栈（那时 CPU 4 上没有跑到一半的工作，就只有原因那一行）。第 7 步 `reports/` 里有这四份。
- 改不改：第 1 步 `softlockup_panic` 是 0、journal 说 `no pstore backend`：ramoops 没起来，照 §14.52 查 `dmesg | grep -i ramoops`。第 4、5 步过了一分钟手机还停着：检测没起作用（第 1 步的 `nmi_watchdog`、`watchdog`）或 panic 以后没复位（同 §14.52 第 2 步的改不改），按住电源键，看上次重启说什么。自己重启了却是「断电」：复位丢了 ramoops（§14.52）。是「看门狗复位」但下面一行是 `Kernel panic - not syncing: softlockup: hung tasks`：panic 的记录（Nura 的 `CONFIG_PSTORE_DEFAULT_KMSG_BYTES=10240`，只留日志的最后 10 KiB）和控制台里都没有检测器那一行，把 `ls -l /var/lib/phone/crashes/*/` 和那次的 `dmesg-ramoops-*` 交给机主。第 2 步每个核少得远不止 15 次，或者亮屏时整机的电流明显不同：记下数字。第 6 步没有 `workqueue lockup`：那 12 秒里 CPU 4 上没排进工作，`time_secs=18` 再来一次（不要到 20：那就是 soft lockup，会 panic）。dmesg 有检测器那一行（第 3、6 步），亮屏过了一分钟还没有报告：`journalctl -b -u phone-display --no-pager | grep 'kernel log'` 看 Shell 读 journal 的错，连同 `journalctl -b -o json _TRANSPORT=kernel SYSLOG_FACILITY=0 -n 20` 交给机主。
- 记到：本节（日期、镜像、每步看到什么和数字）；[17](17-app-sandbox.md) §5.2、[40](40-testing.md) §13、[28](28-battery.md) §7 的「**未上真机**」换成结果；中文和英文一起改。
- 不要：通话中、系统更新安装时、自测跑着的时候做第 4、5、6 步（先 `sync`）；第 3 步以后留着 20 秒的 `hung_task_timeout_secs`，第 6 步以后留着 5 秒的 `watchdog_thresh`；第 6 步的 `time_secs` 到 20 秒以上。

### 14.63 开机关掉崩溃转储模式：panic 后重启回 Kario（整机；**未上真机**）

做了什么：kario-bsp 给 linux-sdm845 的补丁 `0003-arm64-dts-qcom-sdm845-Describe-the-download-mode-register.patch` 在设备树里写上 sdm845 在 `0x1fc0000` 的 TCSR 块，把其中的 `TCSR_BOOT_MISC_DETECT`（`0x1fd3000`，一加给 6 和 6T 的厂商内核里叫 `tcsr-boot-misc-detect`）设成 scm 节点的 `qcom,dload-mode`。`qcom_scm` 在 probe 时把固件的下载模式写到那里，`qcom_scm.download_mode=` 不要求就是关，正常关机时再写一次关；没有寄存器时（sdm845 的设备树原来没有，这个 TrustZone 有没有旧的 SCM 调用不知道）它什么也写不了，固件开着的下载模式就一直开着，panic 后的重启或看门狗的复位都可能停在崩溃转储模式（§8.4）。默认关的理由：手机得自己回来（闹钟、来电）；我们要读的是内核自己的日志，ramoops 在热重启后还留着；转储模式留下的整块内存不用高通的工具也读得出（§8.5），可只有手机停在那里等人的时候才读得到。要转储时 root 用 `echo full > /sys/module/qcom_scm/parameters/download_mode` 打开，到下一次正常重启为止；要从开机就开着（§14.64 那种开机十几秒就出的错），在内核命令行加 `qcom_scm.download_mode=full`（§14.64 讲怎么一次性加）。耗电：开机时进一次 TrustZone，之后什么都没有。内核其余的部分：`CONFIG_PANIC_TIMEOUT=5`（§14.52）；没有卡死检测（kario-bsp 另一项改动）时卡死不会 panic，30 秒后由硬件看门狗复位（第 5 步）。kario-bsp 的 `tests/dload-test.py` 对着那个 tag 的 `sdm845.dtsi` 查这个寄存器，给了 Linux 源码树时用那个 tag 的 `dtc` 编出 6T 的设备树（2026-12-01：属性和块都在里面，没有新警告；kario-bsp 的 `make test` 通过）。6T 的内核本身没编。

- 跑（kario-bsp 固定的版本里有这个补丁的镜像；`ssh root@172.16.42.1`）：
  1. `cat /sys/module/qcom_scm/parameters/download_mode; dmesg | grep -i -e 'download mode' -e qcom_scm`。
  2. panic：`sync; echo c > /proc/sysrq-trigger`，看着屏幕。
  3. 起来以后：设置 › 关于手机 › 上次重启；`phone-lastboot show`。
  4. 要转储：`echo full > /sys/module/qcom_scm/parameters/download_mode; sync; echo c > /proc/sysrq-trigger`，看着屏幕；然后照 §8.4 的第 1–4 步。
  5. 下载模式关着时看门狗的复位：§14.52 第 5 步，看着屏幕。
- 应该：第 1 步 `off`，没有 `failed to set download mode`；第 2 步定住约 5 秒后自己重启，回到 Kario，不是 CrashDump 画面；第 3 步「内核崩溃」，下面一行「Kernel panic - not syncing: sysrq triggered crash」；第 4 步出现 CrashDump 画面（固件读的就是这个寄存器），按住电源键以后要么是「内核崩溃」和同一行（用电源键离开转储模式保住了内存），要么是「断电」（没保住：那么停在转储模式的崩溃给下一次开机什么也留不下，只有照片）；第 5 步约 30 秒后重启回 Kario，上次重启是「看门狗复位」或「复位（没有正常关机）」（什么时候是哪个见 §14.52）。
- 改不改：第 1 步有 `failed to set download mode: <错误>`：TrustZone 不让经 SCM 读写这个寄存器，内核没有别的路，这个补丁在这个固件上没用；记下错误。第 1 步对、第 2 步却进了 CrashDump 画面：固件不是看这个寄存器决定的，或者它自己又把模式打开了；第 4 步能分清（那里也没有画面：不是这个寄存器）。第 2 步重启了、第 5 步却进了 CrashDump 画面：TrustZone 自己把看门狗的复位当成崩溃（它的调试镜像；下载模式关着时 `qcom_scm` 在 probe 时请它关掉，回答不记日志）：那么检测器抓不到的卡死还是停在那里，测试的人照 §8.4 做。
- 记在：这一节和 §8.4（日期、镜像、照片上是什么）；结果替换 [17](17-app-sandbox.md) §5.2 里的「**未上真机**」；中英文一起改。
- 不要：在装更新或在写重要东西时做第 2、4 步；第 4 步以后把转储模式开着日常用（正常重启一次就关了）。

### 14.64 基带起来以后 SYSTEM_NOC 上的安全违规：怎么二分（整机；**未上真机**）

2026-12-01 Honor 读的转储（§8.5、§16.21）：userdata 布局刷好后的第一次开机，基带起来 1.5 s 后，TrustZone 截住片上总线 SYSTEM_NOC 上的一次安全违规，直接进了 CrashDump，Linux 来不及打印任何东西；PMIC 记的是 PS_HOLD 热复位。只有这一个样本，之前几次 userdata 布局的开机基带都正常。

- TZ 日志：`ERRLOG0_LOW = 0x415`、`ERRLOG0_HIGH = 0x3f`、`ERRLOG1_LOW = 0x12b`、`ERRLOG1_HIGH = 0x2101`、`ERRLOG2_LOW = 0x92adf300`、`ERRLOG3_LOW = 0x200`，然后 `Fatal Error: NOC_ERROR`，CPU 1 上的 FIQ 198。按 Arteris FlexNoC 通用的格式读（高通没公开 SDM845 的）：ERRLOG0 的 bit 10:8 是错误码，4 是安全违规；ERRLOG0_HIGH 是长度减一，64 字节；ERRLOG2 是地址 0x92adf300，在 mpss（0x8e000000–0x957fffff，基带的内存，基带起来以后只归它）里面；ERRLOG1 是路由号，说明是哪个主设备发的，要高通的 SDM845 路由表才解得开；ERRLOG3 当作用户位（当作地址的高 32 位，地址就不在内存里了）；ERRLOG0 的操作码对不上通用格式，是读是写不知道。TZ 的时间戳 0x16e73f3d 是开机 20.0 s，对到内核大约 16.0 s。
- 内核最后几行：14.52 s `ipa 1e40000.ipa: received modem running event`、`remoteproc3 … is now up`，15.70 s `qcom-q6v5-mss 4080000.remoteproc: Handover signaled, but it already happened`。这一行不是基带重启：从报告 001 起每次开机都有，总在 `is now up` 以后 1.1–1.2 s（报告 011 里 cdsp 也有）。7.1-rc1 给 SMP2P 加的 v2（42c4cf5d4828）在协商了 SSR 应答以后，每来一次中断都把所有入站位记的「上次的值」清零，提交说明写的却是「检测到 SSR 时」；于是下一次中断把还是 1 的位都当成新的上升沿再报一遍。收到的一方都挡住了重复（q6v5 的 `handover_issued`、IPA 的 `notified`），所以只多一行日志，它不碰内存，和这次崩溃无关。上游到 master 都还是这样。kario-bsp 给 linux-sdm845 的补丁 `0004-soc-qcom-smp2p-Reset-the-inbound-values-only-on-a-restart.patch` 只在对方真的重启了才清零（kario-bsp 的 `tests/smp2p-test.py`：一个位置 1 以后它的处理函数只跑一次，对方重启以后再跑一次；原来的代码每次中断都再跑）；带它的镜像上这一行应该不再出现（**未上真机**）。
- 谁会碰 mpss，看 `drivers/interconnect/qcom/sdm845.c` 的拓扑：SYSTEM_NOC 上过的是 aggre1（UFS、SD 卡、QUP1、PCIe0）、aggre2（IPA、加密引擎、QDSS、USB、QUP2、PCIe1）、PCIe、GIC 和 IMEM。GPU（走 mem_noc）、视频编解码 venus、显示和相机（走 mmss_noc）不经过它，排除；基带自己的主设备在 mpss 里是允许的。
  - IPA：6T 上它的固件由 Linux 加载（`qcom,gsi-loader = "self"`），在 ipa-fw（0x8c400000）和 ipa-gsi（0x8c410000），都不在 mpss 里；`IPA driver setup completed` 在基带起来以前。基带「正在启动」时驱动给 IPA 的微控制器上电、把 SMP2P 上的时钟回答复位；「已经起来」（`received modem running event`）时只记这一行。之后基带经 QMI 和 IPA 驱动握手，成功时什么也不记：正在这个窗口里。
  - Wi-Fi：WCN3990 的固件跑在基带的处理器上。正常的开机（报告 016）handover 那行之后 0.09 s 就是 ath10k 的 `qmi chip_id`，接着 `qmi fw_version`：也在这个窗口里。ath10k 只把 wlan-msa（0x8df00000，1 MiB，紧挨在 mpss 下面）分给 Wi-Fi，范围外的一律拒绝，分不到 mpss 的页；可 WCN3990 的拷贝引擎自己就是一个 DMA 主设备。
  - 其余：rmtfs 用 0xf5b00000 那块（不在 mpss 里），也是它启动基带（`rmtfs -r -P -s`）；memshare 内核和用户态里都没有。第一次开机 ext4 在扩、UFS 很忙，可 UFS、USB、QUP 都经过 SMMU，地址错了先报的是 SMMU 的错误。sdm845-mainline 关掉了加密引擎（`crypto@1dfa000`：用它会陷进 TrustZone、硬复位）。
- 7.1-rc1 里查过：`qcom_q6v5_mss`（新 SoC；sdm845 不设 `need_pas_mem_setup`）、`qcom_q6v5.c`（2025-09 以来没变）、`drivers/net/ipa`（IMEM 那块改从设备树读，sdm845 上还是 0x146bd000、0x2000，和以前一样；其余是 IPA v5 的）、ath10k 的 QMI：没有碰 mpss 的回归。Kario 原样用 sdm845-mainline 的设备树，它和上游 7.1-rc1 在基带、IPA、Wi-Fi 和保留内存这几个节点上一样。
- 固件：sdm845-mainline 的 firmware-oneplus-sdm845 只有 `enchilada` 一个目录，6 和 6T 共用（上游 6T 的设备树也指向它）；6T 的 MBA 每次开机都验过、跑起来了。是不是和这台 6T 自己 `modem` 分区里的同一版：第 5 步。

所以还说不出是谁。二分的开关是内核的 `module_blacklist=`（逗号分开的模块名，内核加载模块时照它拒绝；这三个都编成了模块）：

| 模块 | 关掉的 | 代价 |
|---|---|---|
| `ipa` | IPA | 没有移动数据；电话、短信、Wi-Fi 还在 |
| `ath10k_snoc` | Wi-Fi | 没有 Wi-Fi |
| `qcom_q6v5_mss` | 基带 | 没有电话、短信、移动数据，也没有 Wi-Fi（它的固件跑在基带上）；rmtfs 起不来、一直重启，不碍事；充电模式也不加载它 |

- 跑（装着 userdata 布局的 6T，镜像照旧）：
  1. 复现率：同一个安装正常重启 10 次（Shell 的电源菜单或 `systemctl reboot`）。每次起来记上次重启（§14.52）和 `dmesg | grep -e 'is now up' -e 'Handover signaled' -e 'qmi chip_id' -e 'ipa 1e40000'`。10 次都不出：是第一次开机才有的条件（ext4 在扩，什么都是第一次），那就重刷、看第一次开机，做 3 次（`fajita-flash.sh flash` 重写 userdata，手机上 Kario 的数据没了）。
  2. 每次 CrashDump：照 §8.5 读，ERRLOG1、ERRLOG2、ERRLOG3 和上面的比。带 §14.63 补丁的镜像出错时不停在 CrashDump，重启回来，上次重启是「复位（没有正常关机）」、控制台停在 16 s 左右：数次数照样数，要转储时用第 4 步的命令行。
  3. 10 次里出 2 次以上：分别关掉 `ipa`、`ath10k_snoc`、`qcom_q6v5_mss`，每个 10 次（第一次开机才出的，每个 3 次，用第 4 步）。正常重启的长期关法（userdata 布局的根可写；A/B 布局只能用第 4 步）：`echo 'blacklist ipa' > /etc/modprobe.d/zz-noc.conf; sync; systemctl reboot`，起来以后 `lsmod | grep -w ipa` 是空的。换下一个就改这个文件，做完删掉。udev 按别名加载模块，`blacklist` 挡得住（充电模式就是这样关掉基带和 Wi-Fi 的）。
  4. 只这一次开机（第一次开机，或要从开机就开着转储模式）：启动镜像的命令行加上开关，用 `fastboot boot` 起一次（§5 的 `boot-with`，同 §14.24 工厂模式的做法；关别的就把 `ipa` 换成 `ath10k_snoc` 或 `qcom_q6v5_mss`）：

     ```
     yocto/fajita-flash.sh -d ~/kario-images boot-with module_blacklist=ipa qcom_scm.download_mode=full
     ```

     `qcom_scm.download_mode=full` 让带 §14.63 补丁的镜像出错时也停在 CrashDump；旧镜像本来就停在那里。第一次开机：`fajita-flash.sh -n flash` 打出它要跑的 fastboot 命令，照着手工跑，最后的 `fastboot reboot` 不跑，换成上面这条 `boot-with`。起来以后 `cat /proc/cmdline` 里有这两个，`lsmod | grep -w -e ipa -e ath10k_snoc -e qcom_q6v5_mss` 里没有关掉的那个。
  5. 固件版本（经 USB 控制台，§7；只读挂，不写那个分区）：

     ```
     mkdir -p /tmp/modem && mount -o ro -t vfat /dev/disk/by-partlabel/modem_b /tmp/modem
     strings /tmp/modem/image/modem.b* | grep -m1 -o 'QC_IMAGE_VERSION_STRING=MPSS[^ ]*'
     strings /lib/firmware/qcom/sdm845/OnePlus/enchilada/modem.mbn | grep -m1 -o 'QC_IMAGE_VERSION_STRING=MPSS[^ ]*'
     umount /tmp/modem
     ```

     `modem_a` 也做一遍。挂不上（内核里没有 vfat）时，`dd` 出分区，在电脑上 `mount -o loop,ro`。
- 应该（怎么读）：关掉哪一个以后 10 次都不出、开着时出，就是它那条路：`ipa` 是 IPA 和基带的握手或 IPA 的 DMA，`ath10k_snoc` 是 Wi-Fi 的 MSA 握手或拷贝引擎；只有关掉 `qcom_q6v5_mss` 才不出，是基带起来以后的别的什么（rmtfs 的服务、基带自己）。关了基带还出：和基带无关，这时 mpss 不归基带，转储里的地址会在别处。几次转储的地址和路由号都一样：同一个主设备、同一块缓冲区；每次不一样：有东西在乱写。第 5 步两行一样：固件就是这台手机的那一版；不一样：记下两行，先别换（要把 `modem.mdt` 和 `modem.bNN` 合成一个 `.mbn`，还没写）。
- 改不改：等第 3 步说清是哪条路再改那个驱动；现在什么也不改。
- 记在：这一节和 §16.21（每次开机一行：日期、镜像、第几次、出没出、上次重启、开关）；中英文一起改。
- 不要：往 `modem` 分区写任何东西；把 `zz-noc.conf` 留在日常用的手机上；用 MSM 下载工具或 edl 的写入命令（§3.4）。

### 14.65 状态栏的 Wi-Fi 标记（报告 016 §2.5；单元测试 ✓；**未上真机**）

做了什么见 [23](23-renderer-protocol.md) §4 的 `wifi`、`wifi_signal`：连着 Wi-Fi 时状态栏在 VoLTE（没有时在网络类型）左边画一把扇形，亮几格按 iwd 报的信号强度（`StationDiagnostic` 的 RSSI，拿不到时用扫描列表里的信号）；正在连时整把暗着；这个接口上没有默认路由时右下角一个警示色的「!」；Wi-Fi 关着或没连时什么也不画。亮屏时 Shell 每 5 秒看一次，网络一变（连上、断开、换网络、netlink 报地址或路由变了）马上看；熄屏时不看。不探测是否真能上互联网（强制门户照样算连着）。

- 跑（这棵树合并这项以后构建的试用镜像；一个能上网的 Wi-Fi，记下 2.4 还是 5 GHz，不写名字；USB 控制台的 SSH，§7）：
  1. 设置 › Wi-Fi 关掉：看状态栏。再打开，盯着状态栏网络类型的左边，直到连上。
  2. 站在路由器旁边记下几格，同时 `iwctl station wlan0 show | grep -i rssi`；走到隔两道墙的地方等 10 秒，再记一次、再跑一次；走回来。
  3. 没有路由：`ip route show dev wlan0; ip -6 route show dev wlan0 | grep default`，然后 `ip route del default dev wlan0`（有 IPv6 的默认路由也 `ip -6 route del default dev wlan0`），等 10 秒看状态栏；再在设置里把 Wi-Fi 关掉、打开（iwd 重新 DHCP），等它连上。
  4. 连着 Wi-Fi 打一个电话（或让第二部手机打进来接起），看状态栏中间的通话字和扇形。
  5. 强制门户（有的话）：连上，不登录，看状态栏。
- 应该：第 1 步关着时网络类型左边什么也没有，打开后先是一把暗的扇形（一两秒），连上后亮起来；第 2 步 RSSI ≥ -60 是 4 格、≥ -67 3 格、≥ -75 2 格、≥ -85 1 格，再弱也亮 1 格，换地方后 5 秒内跟着变；第 3 步 5 秒内扇形右下角出现警示色的「!」，重新连上以后没了；第 4 步通话的字放在时间和标记之间，不压住扇形，扇形也不被让掉；第 5 步扇形照常亮，没有「!」（没有探测，**未实现**）。
- 改不改：格数和 RSSI 对不上一档以上：按第 2 步的数改 `shell/radios.go` 的 `barsOf`；`iwctl` 不显示 RSSI（ath10k 的 iwd 不给诊断）时格数来自扫描列表，可能慢一些，记下；能上网却有「!」：交上 `cat /proc/net/route /proc/net/ipv6_route`（`shell/wifibar.go` 的 `hasDefaultRoute` 没认出来）；暗的扇形一直不亮：交上 `journalctl -b -u iwd --since '-5 min'`。
- 记到：本节（日期、镜像、频段、每步看到的）；[23](23-renderer-protocol.md) §4 那一段的「**未上真机**」换成结果；中文和英文一起改。
- 不要：贴 Wi-Fi 的名字、地址；第 3 步以后不重连就走（没有默认路由，推送、同步都断着）。

### 14.66 短信能发、收不到（报告 017 §9.2；对着模拟的 ModemManager 测过；**未上真机**）

做了什么（2026-12-03，读源码的结果见 §11.1「短信」、§16.22）：

- telephonyd 的日志：每条收到的短信一行 `sms <id> in: received (<ModemManager 的对象>, storage <sm|me|none>[, class N][, 8-bit data])`，phone-smsd 存好、基带里删掉时一行 `sms <id> in: deleted from the modem`，分段的没到齐时 `sms <对象>: receiving, its other parts to come`，还有 `sms: ModemManager's default storage: <sm|me>`；不写号码和内容。ModemManager 报了短信却读不出来时写 `sms <对象>: cannot read it: …; again in N s`，1、2、4、8 秒后再读（以前不再读，等下次重启）。报告 017 的日志里看不出 ModemManager 报没报过短信，现在看得出。
- ModemManager 的补丁 0013：经 IMS 来、不存的短信，确认也经 IMS 回（§11.1）。
- `phone-sms-diag`（`/usr/bin`，root 跑，telephonyd 一起装）：基带、存储和里面的短信、IMS 注册和它的短信服务、基带的短信路由、telephonyd、phone-smsd 和 ModemManager 开机以来的相关日志，然后让 ModemManager 打 DEBUG 日志（连 QMI 的消息）一分钟，这一分钟里给手机发一条短信，再收一遍。报告里没有号码、内容、IMEI、ICCID（七位以上的数字一律写成 `<number>`），也没有小区号。

- 跑（这棵树合并这项以后构建的镜像；USB 控制台的 SSH（§7）或者串口上的 root shell；第二部手机当对方，没有就用这张卡自己的号码；先看 `mmcli -m any` 是 `registered`、`lte`）：
  1. `phone-sms-diag`。它先记下现在的状态（几秒），然后打出 `>>> send a text to this phone now; listening for 60 s`；看到这一行就用第二部手机给 6T 发一条短信，记下发出的时刻。60 秒后它自己结束，报告在 `/var/lib/phone/sms-diag.txt`。没有第二部手机：`phone-sms-diag -t <这张卡的号码>`，它开始时自己给自己发一条。中途 Ctrl-C 也会把 ModemManager 的日志级别改回去。
  2. 看 6T 的短信应用里有没有这条；`journalctl -b -u phone-telephonyd --no-pager | grep ' sms '`。
  3. 关掉 IMS 再来一遍：`systemctl stop 81voltd`，等到 `/usr/libexec/phone-telephonyd/ims-status` 不再说 `registered`（最多一分钟），`phone-sms-diag -o /var/lib/phone/sms-diag-noims.txt`，再发一条；做完 `systemctl start 81voltd`，一分钟内 IMS 又注册上（§14.21）。
  4. 交上两份报告（`cat /var/lib/phone/sms-diag*.txt`，或者 `scp` 拷出来），交以前自己看一遍。
- 应该（怎么读报告）：
  - `== the minute: ModemManager` 里有 `wms` 服务的 `Event Report` 通告（libqmi 打出的 QMI 消息），里面是 `MT Message`（存进去了：存储、第几条，后面跟一次 `Raw Read`）或者 `Transfer Route MT Message`（`Ack Indicator`、`SMS on IMS`），接着 `== the minute: telephonyd` 里有 `sms … in: received`：基带到 telephonyd 这一路通。telephonyd 有 `received`、短信应用里没有：看 `== the minute: phone-smsd`。
  - 有 `Event Report`、telephonyd 没有 `received`：ModemManager 收到了没交出来，找那一段里的 `error parsing PDU`、`couldn't take part`、`couldn't read raw message`。
  - 一个 `Event Report` 也没有：短信没到 ModemManager。看 `== IMS (VoLTE)` 里 SMS service 的 `Status`（`available` 才是 IMS 上收得了短信）；`modem.3gpp.eps.ue-mode-operation`（`ps-1`、`ps-2` 只有分组域，没有 SGs，短信只能经 IMS 来；`csps-1`、`csps-2` 也能经 SGs）；`--wms-get-routes` 的每一路，特别是 `Message Class: none` 那一路的 `Receipt Action`（`discard`：基带把它扔了；`transfer-only`、`transfer-and-ack`：交出来、等确认；`store-and-notify`：存下再报）；第 3 步关了 IMS 以后收不收得到。
  - 有 `Transfer Route MT Message`、`SMS on IMS` 是 yes：补丁 0013 的那一路；ModemManager 的日志里有没有 `couldn't acknowledge MT message`。
  - `== ModemManager's messages`：基带里留着的短信（状态、存在哪）。`state received` 一直留着：telephonyd 在等 smsd 存；`storage sm` 的很多条：SIM 卡满了，新的 class 2 短信存不下。
- 改不改：
  - `Message Class: none` 是 `discard`（或者列表里没有这一路）：手工设成存下再报：`qmicli -p -d qrtr://0 --wms-set-routes="type=point-to-point,class=none,storage=nv,receipt-action=store-and-notify"`，再做第 1 步；这样收到了，就在 ModemManager 里也给 class none、3 设路由（**未做**）。设回去：用第 1 步报告里原来那一路的值再设一次。
  - 关了 IMS 收得到、开着收不到：IMS 上的短信那一路；交上两份报告和 SMS service 的状态。
  - telephonyd 有 `cannot read it` 一直读不出：交上 telephonyd 的日志。
- 记到：本节；§11.1「短信」；§16.22；[19](19-core-apps.md) §1 表短信一行；[32](32-messaging.md) 的状态行；中英文一起改。
- 不要：贴号码、内容；让 ModemManager 一直打 DEBUG（日志很快写满；`phone-sms-diag` 结束、Ctrl-C 时自己改回去，它被 `kill -9` 时手工 `mmcli -G MSG`）；在 `--wms-set-routes` 里动 class 2（存 SIM 卡的那一路）和 class 0、1（ModemManager 每次启用基带时自己设）。

### 14.67 启动时就没网的应用：`start` 先说没网（单元测试 ✓；**未上真机**）

做了什么见 [22](22-developer-api.md) §9.4 的「网络不在」：有 `net` 权限的应用说了 `hello`，Shell 先在循环外看一眼网络（iwd 的 Wi-Fi、无线电、不在 Wi-Fi 上时内核的缺省路由），看完才发 `start`，最多等 100 ms；没网时 `start` 带着 `net`，TypeScript 的运行时在应用的 `start` 处理函数之前读它。Shell 的日志：没网时 `<应用> starts offline, <n>ms after its hello`；100 ms 里没看完时 `<应用>: no look at the network within 100ms of its hello; started without`。镜像里有 `net` 权限的应用（浏览器、聊天示例、应用商店）都是 Go 的，Go 的 SDK 不用 `net`，所以手机上能看的是 Shell 这一半；运行时那一半和开发机上测的是同一份代码。

- 跑（整机，这棵树合并这项以后构建的镜像；USB 控制台的 SSH，§7）：
  1. `ip route show default; ip -6 route show default`：记下有没有缺省路由、走哪张网卡。USB 的 `dbg0` 上不该有；有的话应用不算没网（走别的网卡的缺省路由），记下来再做下去。
  2. 打开飞行模式（Wi-Fi、移动数据都断）。结束浏览器（同 §14.56 第 3 步），回主菜单停 2 秒，打开它，等第一页出来，再 `journalctl -u phone-display --since '-1 min' --no-pager | grep -e 'starts offline' -e 'no look at the network' -e 'ready .* after start'`。做 3 次。
  3. 关掉飞行模式、连上 Wi-Fi，同样结束、打开浏览器 3 次，取同样的日志。
- 应该：第 2 步每次有 `com.phone.browser starts offline, <n>ms after its hello`，n 在 100 以下（iwd 的一次 D-Bus 调用加读一次路由），没有 `no look at the network`；第 3 步没有这两行；两步的 `ready … after start` 和以前差不多（等那一眼不算在它里面）。
- 改不改：第 2 步有 `no look at the network`，或者 n 常在 50 以上：记下 n 和当时的 `journalctl -b -u iwd --since '-2 min'`，交给改 `shell/netmove.go` 的 `netStartWait` 的人；第 1 步没有缺省路由而第 2 步没有 `starts offline`：交上 `ip route show table all; ip -6 route show table all`。
- 记到：本节（日期、镜像、每步的 n）；[22](22-developer-api.md) §9.4「网络不在」那一行的「**未上真机**」后面补上结果；中文和英文一起改。
- 不要：飞行模式下做完不关就走（推送、同步都断着）。

### 14.68 应用自己的图片（`image.put`）：解码的时间和内存（2026-12-04；单元测试 ✓；**未上真机**）

做了什么见 [22](22-developer-api.md) §4.6 的「应用自己的图片」：应用把图（JPEG、PNG、WebP，至多 8 MB、每边 4096）交给系统，Shell 在事件循环外一张接一张地解码、缩到 240 像素见方留着；图没来以前节点的 ThumbHash 模糊着画在那里（[23](23-renderer-protocol.md) §4 的 `blur`）。开发机（Xeon E5-2670，2.6 GHz）上解一张 4096×3072 的 JPEG 再缩小约 590 ms、分配 19 MB（`BenchmarkDecodePicture`）。手机上要知道的：一张最大的图要多久（聊天里图来了以后多久换上）、Shell 的内存跟着涨多少。还没有随系统的应用用它（聊天示例按需加载图片是 `wt-chatmedialazy`），所以先量解码，画在面板上的样子等聊天示例用上以后看。

- 跑（电脑上，这棵树合并这项以后；手机开着、USB 控制台的 SSH，§7）：
  1. `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -o /tmp/shell.test ./shell`，`scp /tmp/shell.test root@172.16.42.1:/tmp/`。
  2. 手机上：`cd /tmp && ./shell.test -test.run '^$' -test.bench BenchmarkDecodePicture -test.benchtime 5x -test.benchmem`；再 `taskset -c 0 ./shell.test -test.run '^$' -test.bench BenchmarkDecodePicture -test.benchtime 3x`（小核）。
  3. 手机上：`./shell.test -test.run 'TestAppPicture(FromMemfd|Refused|Limits|OwnAndGone)' -test.v`。
  4. 跑第 2 步时另开一个 SSH：`grep VmHWM /proc/$(pidof shell.test)/status`，跑完前再看一次。
- 应该：第 2 步大核每张 1.5 s 以内、小核 4 s 以内，`B/op` 和开发机差不多（约 19 MB）；第 3 步全部 `PASS`；第 4 步的 `VmHWM` 在 100 MB 以内。
- 改不改：大核超过 1.5 s：解码时先按 JPEG 的 DCT 缩放解小图（Go 的 `image/jpeg` 没有，要换解码器，交负责人）或把每边上限降到 2560（`shell/media.go` 的 `maxPhotoSide` 是相册共用的，只给 `image.put` 另设一个）；`VmHWM` 超过 100 MB：记下，同样降上限。
- 记到：本节（日期、镜像或提交、每一步的数）；[22](22-developer-api.md) §4.6 那一段的「**未上真机**」换成结果；中文和英文一起改。
- 不要：在手机上跑整个 `shell.test`（不带 `-test.run`，它要起假的应用、要几分钟，还会碰 `/run/phone`）。

### 14.69 聊天示例的聊天记录：结束、重启、断电以后还在（整机；**未上真机**）

做了什么见 [19](19-core-apps.md) §3.1：聊天示例把会话和消息存在它的数据目录 `/var/lib/phone/apps/com.example.chat/chat/` 里，列表先从一份小摘要（`chats.json`）画出来，会话打开时才读它的消息文件（`msgs/`）。

- 跑（这棵树合并这项以后构建的试用镜像；USB 控制台的 SSH，§7）：
  1. 打开聊天示例，进张三的会话发三条消息（机器人各回一条）；进李四的会话写一句不发，按返回回到列表，回待机。
  2. 像系统停应用那样结束它：`kill -TERM $(pidof phone-app-chat-sample)`，等 5 秒，再打开聊天示例，进李四的会话。
  3. 在张三的会话里再发一条，机器人回复之前 `kill -KILL $(pidof phone-app-chat-sample)`，再打开聊天示例。
  4. 设置里重启手机；开机后打开聊天示例，用秒表记从按 OK 到会话列表出来。
  5. 不同步的重启：在张三的会话里发一条，看见机器人的回复、数到 2，立刻在 USB 控制台 `echo b > /proc/sysrq-trigger`（§14.41）；起来以后打开聊天示例。
  6. 每次起来以后：`ls -l /var/lib/phone/apps/com.example.chat/chat/ /var/lib/phone/apps/com.example.chat/chat/msgs/`，`journalctl -b --no-pager | grep 'chat store'`。
- 应该：第 2 步列表里张三那一行是最后一条回复，李四那一行写「[草稿] …」，进李四的会话那句话在输入框里；还是四个会话，示例的消息没有多出一份；第 3 步发出的那条在或者不在都行，没有半条、没有乱码，列表上和会话里说的一样；第 4 步都在，列表在 1 秒内出来；第 5 步看见过的回复在；`msgs/` 里的文件个数和会话个数一样，没有 `chats.json.damaged`，日志里没有 `chat store` 的行。
- 改不改：列表慢过 1 秒：交上 `ls -l` 的大小和秒表的数；有 `chats.json.damaged` 或 `chat store` 的行：交上那几行和文件的大小（不要内容）；第 5 步看见过的回复没了：交上这一次的 `journalctl -b -1 --no-pager | grep -e 'chat store' -e com.example.chat`。
- 记到：本节（日期、镜像、每步看到的）；[19](19-core-apps.md) §3.1 的「**未上真机**」换成结果；中文和英文一起改。
- 不要：贴聊天的文字、`chats.json` 和 `msgs/` 的内容。
### 14.70 开机很久才有信号：从上电到注册上每一段的时间（机主 2026-12-04；对着模拟的 ModemManager 测过；**未上真机**）

机主：开机以后很久没有移动网络。读了 017 镜像的这一串（kario `50d8682`，kario-bsp `dafbc14`，ModemManager 1.24.2 加 meta-phone 的 0001–0013），时间是报告 008、009 四次开机的 journal（§16.13）和 017 的 `4080000.remoteproc is now up`（14.9 s）；这一版上每段多长**未量过**：

| 段 | 现在 | 在哪 |
|---|---|---|
| 内核到 `/sbin/init`，到 `basic.target` | 约 6.6 s；约 12.3 s | |
| rmtfs 到基带起来 | rmtfs、tqftpserv 是普通服务，排在 `basic.target` 后面；rmtfs 发布了自己的服务才让 remoteproc 启动基带（`-s`），基带加载固件，约 2.6 s（017：14.9 s 起来） | meta-qcom 的单元 |
| phone-qcom-uim | 和 rmtfs 一起起，每 2 秒问一次 UIM，SIM 卡的会话开了就退出，约 17 s | kario-bsp |
| phone-qcom-pdc | 问 SIM 卡的归属网络 10 次、每次隔 2 秒，开机时基带从来不答（四次开机都是），18–19 s 什么也没做；ModemManager 排在它后面，约 35 s 才起。只问一次的补丁（§16.13）2026-12-05 进了 kario 钉的 kario-bsp（`f18bc8c`），017 以后的镜像有它 | kario-bsp |
| ModemManager 起来到建基带 | 至少 4 s：插件管理器在一个设备的第一个口来了 2 s 后才探测，4 s 后、最后一个口来了 2 s 后才建基带（`mm-plugin-manager.c` 的 `MIN_WAIT_TIME_MSECS`、`MIN_PROBING_TIME_MSECS`、`EXTRA_PROBING_TIME_MSECS`），是给 USB 基带的口一个个冒出来留的。6T 的基带只有两个口：QRTR 节点（`qrtr0`，`mm-qrtr-bus-watcher.c` 等它的 WDS、NAS、DMS 服务都在了才报，最多等 4 s）和 IPA 的网口（`rmnet_ipa0`，基带起来时 IPA 驱动就建好）。插件是 `qcom-soc`：QRTR 口自己带 `ID_MM_QCOM_SOC`，网口由 `77-mm-qcom-soc.rules` 按驱动 `ipa` 加上，两个口同一个 `ID_MM_PHYSDEV_UID`（`qcom-soc`）；没有 AT 口，不跑 AT 的探测和超时 | ModemManager |
| 建基带到报出来 | 初始化：开各个 QMI 服务的客户端、读 SIM 卡（卡还在启动时每 2 秒再看一次，有卡最多 30 次） | ModemManager |
| 报出来到 `Enable` | telephonyd 自己：不到 10 毫秒（模拟的 ModemManager 上量的，`mm_test.py` 的 `stages_with_the_modem_late`） | kario |
| `Enable` 到注册上 | 开射频、找网络、附着。附着接入点和计划的不同时，以前在启用以后才设，ModemManager 把射频降到低功耗再开回来，注册上了又掉、再注册一次；017b 和以前 rmtfs 是只读跑的（`rmtfs -r -P -s`：`-r` 让基带写进它的文件系统的东西只留在 rmtfs 的内存里），基带改过的附着设置重启就没了，开机时存着的和计划的不同就每次开机都这样；rmtfs 可写以后（§14.72）只有第一次 | 网络；telephonyd |
| 注册上到状态栏有信号 | ModemManager 注册上时马上读一次信号；telephonyd 和 Shell 跟着事件走，都不轮询 | |

最大的一段是 phone-qcom-pdc 的 18 秒，在 kario-bsp 里，补丁已经有、测过。改了的（2026-12-05）：

- telephonyd 和 Shell 在 journal 里写开机到有信号的每一步，带开机以来的单调时钟（[04](04-ui-language-telephonyd.md)「开机到有信号的每一步」）：一条命令看全（下面第 2 步）。
- telephonyd 在启用基带以前设 LTE 附着接入点，射频不再为它关了再开、不注册两次（[04](04-ui-language-telephonyd.md)「LTE 初始附着的接入点」；`mm_test.py` 的 `attach_apn`：旧代码上先 `Enable` 再设、注册两次）。
- ModemManager 的补丁 0014（meta-phone）：QRTR 节点和 IPA 网口都到了的设备马上探测，探测完就建基带，不再等 4 秒；每次开机、换 SIM 卡、基带重启都早约 4 秒。在 1.24.2 上和 0001–0013 一起打得上（`patch --fuzz=0`），在 Debian trixie 的容器里（libqmi 1.36，所以不带要 libqmi 1.38 的 0012）编译没有警告，ModemManager 自己的测试和不打补丁时一样（31 个过 30 个，`test-plugin-generic` 两边都失败）；探测本身只有手机上看得到。
- kario-bsp 的 pdc 补丁（§16.13）打进了 kario-bsp（`f18bc8c`，2026-12-05 发布），`yocto/kas/phone-fajita.yml` 钉上了它：开机的 `phone-qcom-pdc` 只问一次（kario-bsp 的 `tests/pdc-select-test.py` 全过，新的两项在旧脚本、旧 unit 上失败）。
- 没改的：rmtfs 排在 `basic.target` 后面（基带也许能早几秒，先看第 3 步的数）；uim-select 每 2 秒问一次（最多多等 2 秒）；`Enable` 失败以后 telephonyd 不再试（要开关一次飞行模式；日志 `cannot enable the modem: …`，四次开机里没有）。

- 跑（018 的镜像，userdata 布局，插着能打电话、没开 PIN 锁的卡；USB 控制台的 SSH，§7）：
  1. 关机，插着 USB 线。另一部手机开秒表，按电源键开机的同时开始计时；状态栏一出现信号格就停，记下秒数，同时在电脑上 `ssh root@172.16.42.1 cat /proc/uptime`，记下第一个数（SSH 还连不上就再来一次，记下是第几次）。
  2. 每一段的时间，一条命令：
     ```
     ssh root@172.16.42.1 "journalctl -b -o short-monotonic --no-pager | grep -E 'remoteproc is now up|Reached target Basic System|(Started|Finished) (Qualcomm remotefs|QRTR TFTP|Open the SIM|Activate the modem|Modem Manager|Phone telephony)|to service:|uim-select:|pdc-select:|LTE attach APN|cannot enable|creating modem|successfully created|state changed'" > boot-service-018.txt
     ```
  3. 谁在等谁：`ssh root@172.16.42.1 "systemd-analyze critical-chain ModemManager.service phone-telephonyd.service rmtfs.service; systemd-analyze blame | head -25; mmcli -m any | grep -i -A3 ports"` 存成 `boot-chain-018.txt`。
  4. 再开一次机，第 1–3 步再做一遍（文件名加 `-2`）。
- 应该：
  - `boot-service-018.txt` 里 telephonyd 的 `to service:` 依次是 `ModemManager on the bus`、`ModemManager's modem … (disabled)`、`SIM ready`、`Enable asked`、`enabled`、`registered on 4G`、`signal, N of 4 bars`，然后 Shell 的 `signal shown`；`signal shown` 的秒数和第 1 步 `/proc/uptime` 的数、秒表的数差不多（`/proc/uptime` 从内核起来算，秒表还多了引导程序那几秒）。
  - ModemManager 的 `Started Modem Manager` 到它的 `creating modem with plugin 'qcom-soc' and '2' ports` 不到 1 秒（没有 0014 时至少 4 秒）；`mmcli` 的 ports 只有 `qrtr0 (qmi)` 和 `rmnet_ipa0 (net)`。
  - `pdc-select:` 只有一行结论，`Finished Activate the modem…` 在 uim 结束 1 秒以内：kario-bsp 的补丁进了。还是隔 18 秒左右才 `nothing to do`：没进，ModemManager 因此晚 18 秒。
  - `LTE attach APN` 没有，或者在 `Enable asked` 之前；`registered` 之后没有又掉回 `searching`、`enabled` 的 `state changed`。镜像的 rmtfs 可写时（§14.72），第 4 步那次开机（`-2`）应该没有这一行。
  - 推算（**未验证**）：pdc 补丁和 0014 都在时，`Started Modem Manager` 约 18 s（017 以前的镜像约 35 s），`ModemManager's modem` 约 19 s（约 40 s），`signal` 再看网络要几秒。
- 改不改：`Started Qualcomm remotefs` 紧跟在 `Basic System` 后面、基带 `is now up` 离 `/sbin/init` 很远：rmtfs 可以不等 `basic.target`（kario-bsp 给它的 drop-in 加 `DefaultDependencies=no` 和它真要的设备、文件系统），交上第 3 步的 `critical-chain rmtfs.service` 再定。`creating modem` 离 ModemManager 起来还有 4 秒：0014 没起作用，下一次开机前 `mkdir -p /etc/systemd/system/ModemManager.service.d && printf '[Service]\nExecStart=\nExecStart=/usr/sbin/ModemManager --debug\n' > /etc/systemd/system/ModemManager.service.d/50-debug.conf`，开机后 `journalctl -b -u ModemManager --no-pager | grep -e 'plugin-manager' -e 'qrtr' | head -80` 交上，再 `rm -r /etc/systemd/system/ModemManager.service.d && systemctl daemon-reload`。`Enable asked` 到 `registered` 超过 20 秒：基带和网络，交上那一段 ModemManager 的行。`SIM pin`：那一段里有输 PIN 的时间，另记。
- 记到：§16 新的一节（日期、镜像、两次开机每一段的秒数）；本节和 [04](04-ui-language-telephonyd.md) 两条的「未上真机」；§14.20 表 phone-qcom-pdc、ModemManager 两行。
- 不要：量的时候重启服务、开关飞行模式；把 `--debug` 的 drop-in 留在手机上；贴号码、IMEI、ICCID、IMSI（这几条命令的输出里没有，`--debug` 的日志里有）。

### 14.71 同时按电源键和音量键：卡住、画面溢出屏幕、电源菜单里点不了「关机」（机主 2026-12-05，镜像 017；改法在 2026-12-05 以后构建的镜像里，**未上真机**）

机主在 017 上同时按下电源键和一个音量键（哪一个没说），手机卡住，然后画面溢出屏幕，电源菜单里点「关机」没反应，只有重启才好。分析见 [28](28-battery.md) §7「放大镜和电源菜单」：Shell 没有电源键加音量键的组合；两个音量键一起按下（握着手机按到音量键中间）是辅助功能快捷方式，默认打开放大镜，放大时每帧整屏按 2 倍重画（6T 上一秒两三帧），画面围着焦点放大 2 倍，渲染器不报触摸，重启以后放大就没了。这是推断：017 的 Shell 不记快捷方式，journal 里看不出来。熄屏亮屏时的显示模式在代码里查过不变（同一个模式、同一块缓冲）；在手机上用下面第 1 步对一下。PMIC 自己按住电源键（或电源键加音量键）一段时间就复位（§14.10，[28](28-battery.md) §7「按住电源键不放会重启」），按的时间量下来记在这里。

- 跑（USB 控制台的 SSH，§7；不接蓝牙键盘，屏幕亮着、在待机界面）：
  1. 先记下显示：`ssh root@172.16.42.1 'cat /sys/class/drm/card*-*/modes; journalctl -b -u phone-display --no-pager | grep -e "renderer:" -e "phone-paint: panel" -e "CRTC" | tail -20' > drm-before.txt`。
  2. 017 那一次的日志（手机还没再重启过、没重刷时）：`ssh root@172.16.42.1 'journalctl --list-boots | tail -5'`，挑 2026-12-05 10:40 前后那一次（多半是 `-1`），`ssh root@172.16.42.1 'journalctl -b -1 -u phone-display -u phone-shell --no-pager' > journal-017.txt`。
  3. 照机主那样按，每样按完看屏幕、点一下屏幕上的一行、按住电源键出电源菜单再点「取消」，记下看到的：（a）按住电源键的同时按音量下键，一起约 1 秒松开；（b）同样换音量上键；（c）先按音量键、再按电源键，各约 0.3 秒、1 秒、3 秒；（d）按住电源键，同时用手指按在两个音量键中间（两个一起按下），约 0.3 秒松开；（e）同样约 1 秒；（f）不按电源键，两个音量键一起按住约 4 秒再松开。
  4. 屏幕上的东西变大、溢出，或者点了没反应：马上 `ssh root@172.16.42.1 phone-dev screenshot > shot.png`，`ssh root@172.16.42.1 phone-dev bugreport > bugreport.zip`，`ssh root@172.16.42.1 'journalctl -b -u phone-display -u phone-shell --no-pager' > journal.txt`，`ssh root@172.16.42.1 'cat /sys/class/drm/card*-*/modes; cat /sys/kernel/debug/dri/0/state' > drm-after.txt 2>&1`（lockdown 下读不了 debugfs 就只有前半）；拍一张屏幕的照片。然后按两下电源键（熄屏、亮屏），看回没回到正常。
  5. PMIC 的复位：拿秒表按住电源键加音量上键不放，记下几秒后屏幕黑了、重启；再试电源键加音量下键。起来以后设置 › 关于手机 › 上次重启拍一张。
- 应该（2026-12-05 以后的镜像）：（a）（b）（c）按住不到 0.6 秒是熄屏（或亮屏），到了是电源菜单，音量键调一格音量（电源菜单开着时也是），短按电源键只关掉电源菜单，不关机；画面不变大，点得到。（d）（e）什么也不发生，音量也不变（两个音量键要一起按住 3 秒才是快捷方式）。（f）没接键盘：不放大，提示「放大要接键盘：它跟着焦点走，放大时点屏幕不起作用」；`journal.txt` 里有 `a11y shortcut: the magnifier stays off (no keyboard)`。接着蓝牙键盘再按（f）：第一次问「用辅助功能快捷方式打开放大功能吗？」，选「打开」：放大，日志 `a11y shortcut: asked the first time, yes`、`a11y shortcut: the magnifier on (2×)`；这时按住电源键，电源菜单不放大，手指点「关机」问「要关机吗？」（点「取消」）；熄屏再亮屏，放大取消，日志 `magnifier off (the screen went off)`。第 1 步：一个连接器，只有 `1080x2340` 一种模式；第 4 步的 `drm-after.txt` 里的模式和第 1 步一样。
- 怎么看（交给开发的）：截屏（`shot.png`，渲染器画的那一帧）和屏幕的照片一样大、一样溢出：是 Shell 叫它画的（放大镜，`journal.txt` 里找 `a11y shortcut`、`magnifier`）；截屏正常、只有屏幕上溢出：是显示那一层（模式、平面），交上 `drm-before.txt`、`drm-after.txt`。`journal-017.txt` 里有 `power menu: poweroff tapped; asking again`：017 上点到了，放大镜这条推断不对，一起交上。卡住时 `journal.txt` 里的 `loop: has not turned` 一行说 Shell 的循环停在哪。
- 记到：本节（日期、镜像、每一步看到的、第 5 步的秒数）；[28](28-battery.md) §7「放大镜和电源菜单」的「**未上真机**」「**未验证**」换成结果；中文和英文一起改。
- 不要：第 5 步复位以后马上接着做别的（等它起来）；把 `bugreport.zip`、日志放进仓库。

### 14.72 基带自己写 EFS：rmtfs 不再只读跑（机主 2026-12-05；刷机脚本的核对对着模拟的手机测过；**未上真机**）

到 017b 为止：meta-qcom 的 rmtfs 单元是 rmtfs 1.3 自己的，`rmtfs -r -P -s`。`-r` 时 rmtfs 把基带要的分区读进内存（它的 `storage.c` 给每个打开的分区一块影子缓冲区，基带关掉那个文件时连它一起丢掉），基带写的只改这块内存，分区本身从来不写：`modemst1`、`modemst2` 这些一直是 Android 留下的样子（§3.5）。读代码看对电话的影响（**未上真机**）：

- `phone-qcom-pdc` 激活的运营商配置存在基带的 EFS 里，重启就没了。`pdc-select` 激活以前先在 `/var/lib/phone-qcom/pdc-<MCC>-<MNC>` 记下 `activated`，以后的开机看到记录就不动（§11.1 第 2 步），基带却回到了 Android 留下的配置：激活过的只在那一次开机里有效。报告 008、009 上开机那次它读不到归属网络，一次也没激活过（§16.13）；SIM 卡开机以后才插进来时 `phone-qcom-uim-watch` 跑的那次可能激活。手工激活的（§14.6「VoLTE」第 7 步）、装进去的（第 8 步）也一样重启就没了。
- telephonyd 设的 LTE 附着接入点（`SetInitialEpsBearerSettings`）也存在 EFS 里，重启就回到 Android 留下的；开机时存着的和计划的不同，就每次开机都设一次（2026-12-05 起在 `Enable` 以前设，射频不为它重启，§14.70）。
- 基带自己记的别的（IMS 的设置、找过的网络和小区这一类）也每次回到 Android 的；开机找网络会不会因此慢**未知**。

改了（2026-12-05）：

- kario-bsp：`phone-qcom-rmtfs-writable`，rmtfs.service 的 drop-in `20-phone-qcom-writable.conf`：清掉 `ExecStart=`，换成 `ExecStart=/usr/bin/rmtfs -P -s`（`-P` 按名字交分区，`-s` 由 rmtfs 起停基带），别的不变（失败后的重启、OOM 的位置照旧）；只有 6T 的机器（`oneplus-fajita`）装它。打进 kario-bsp、发布、`yocto/kas/phone-fajita.yml` 钉上以后的镜像才有（计划 018）。kario-bsp 的 `tests/rmtfs-test.py`：drop-in 和 meta-qcom 的单元合起来只剩这一条命令，包和机器对，kario 的刷机脚本认得出这样的镜像。
- kario：板子文件里 `oem_dycnvbk`、`oem_stanvbk` 的角色改成 `efs`（报告 016 的分区图里有，rmtfs 1.3 把它们当 `/oem/nvbk/static`、`/oem/nvbk/dynamic` 交给基带）：在备份里，`restore-efs` 也写回它们；`fajita-flash.sh` 刷 rmtfs 可写的镜像以前要备份里每个分区完整的一份，`backup-check` 只核对（§3.5）。

可写以后（读代码，**未上真机**）：

- `pdc-select` 激活的配置留在 EFS 里，下次开机还是 Active，和 `/var/lib/phone-qcom/pdc-*` 的记录一致；手工激活、装的也一直留着（要退回就激活原来的那个，或照 §9.1 写回备份）。userdata 布局每次 `flash` 换掉整个 userdata，记录跟着没了，`pdc-select` 会再选一次；A/B 布局刷机不动 userdata，只读那些开机留下的记录还在：第一次可写的开机以后 `rm /var/lib/phone-qcom/pdc-*`，让它再选一次（它只在读得到 SIM 卡的归属网络时选，开机那次多半读不到）。
- 附着接入点只在第一次设（`LTE attach APN` 一行），以后的开机基带存着的就是它，telephonyd 不再设。
- 关机：`systemctl poweroff` 时 systemd 停 rmtfs，rmtfs 先让 remoteproc 停基带，一直替它读写到它停下（`-s`），基带最后写的落进分区。按住电源键强制关机、死机后看门狗复位时基带可能写到一半；高通的做法是 `modemst1`、`modemst2` 轮流写，一份写坏还有另一份（照公开的说法，6T 上**未核实**）。
- 基带固件：Kario 装的是 `firmware-oneplus-sdm845` 的基带固件（Nura 的那份，§10），和手机 `modem` 分区里 OxygenOS 的是不是同一版**未核实**（§14.64 第 5 步）。可写以后是它写 EFS，回 OxygenOS 以后 OxygenOS 的基带读的是它写过的 EFS；不同版本的基带一般认同一份 EFS（升级基带时 EFS 不动），**未核实**；不对时照 §9.1 写回备份。

- 跑（第一个 rmtfs 可写的镜像，计划 018；userdata 布局；插着能打电话、没开 PIN 锁的卡）：
  1. 刷以前，手机上还是 017b（或 017）：照 §3.5 新做备份、`backup-check`；记下基带固件的两个版本（§14.64 第 5 步的命令，只读）；`ssh root@172.16.42.1 "qmicli -d qrtr://0 --pdc-list-configs=software; mmcli -m any | grep -i 'initial bearer'; mmcli -m any -K | grep equipment-identifier | sha256sum | cut -c1-12" > rmtfs-017.txt`（最后一行是 IMEI 的摘要，不是号码）。
  2. `yocto/fajita-flash.sh -d ~/kario-images flash`。应该有一行 `… runs rmtfs writing the modem's partitions (ExecStart=/usr/bin/rmtfs -P -s): the backup holds a whole copy of each of persist modemst1 modemst2 fsg fsc oem_dycnvbk oem_stanvbk`，备份目录的 `kario.txt` 里有 `rmtfs=writable`。拒绝了就照它说的补备份（§3.5），不要用 `--rmtfs-without-backup`。
  3. 第一次开机，有信号以后（打一个电话、发一条短信，再跑）：
     ```
     ssh root@172.16.42.1 "tr '\0' ' ' < /proc/\$(pidof rmtfs)/cmdline; echo; journalctl -b -u rmtfs --no-pager | tail -20; journalctl -b --no-pager | grep -E 'LTE attach APN|pdc-select:|to service:'; cat /var/lib/phone-qcom/pdc-* 2>/dev/null; qmicli -d qrtr://0 --pdc-list-configs=software; mmcli -m any | grep -i 'initial bearer'; mmcli -m any -K | grep equipment-identifier | sha256sum | cut -c1-12; cd /dev/disk/by-partlabel && sha256sum modemst1 modemst2 fsg fsc oem_dycnvbk oem_stanvbk" > rmtfs-018-1.txt
     ```
  4. `systemctl poweroff`（不是按住电源键），再开机，有信号以后第 3 步的命令再跑一遍，存成 `rmtfs-018-2.txt`。
- 应该：
  - 第一行是 `/usr/bin/rmtfs -P -s`；rmtfs 的日志里没有 `failed to open`（打不开分区）。`request for unknown partition '/boot/modem_fsg_oem_1'`（和 `_2`）以前就有（报告 007、008 的日志），不是新的。
  - `-1` 里 `LTE attach APN` 最多一行，`-2` 里没有；两次的 `initial bearer apn` 都是计划的（中国移动的卡是 cmnet）。
  - `-2` 里 Active 的配置和 `-1` 的一样；`-1` 里有 `pdc-select: activating …` 的，`-2` 里它还是 Active，`pdc-select` 说 `dealt with at an earlier boot`。
  - IMEI 的摘要三次一样；电话、短信、移动数据和 017b 一样。
  - 分区的 SHA-256 和备份的 `SHA256SUMS` 比：`modemst1`、`modemst2` 变了是基带写了（预料之中）；记下哪几个变了、哪几个没变，`fsg`、`oem_*` 尤其要记。
- 不对的时候（没信号、`mmcli -L` 没有基带、`dmesg` 里 remoteproc 一再崩溃、IMEI 的摘要变了）：关机，照 §9.1 在 Nura 的调试 shell 里写回七个分区，刷回 017b，把三个文件和经过发回来。
- 记到：§16 新的一节（日期、镜像、两次开机的结果、哪几个分区变了）；本节、§3.5、§11.1 第 2 步和 [04](04-ui-language-telephonyd.md)「LTE 初始附着的接入点」的「未上真机」。
- 不要：在 rmtfs 可写的镜像开着时做备份、写回分区；为了试断电按住电源键强制关机；贴 IMEI、ICCID、IMSI（上面只取 IMEI 的摘要）。
### 14.73 省电模式下滑动卡住（机主 2026-12-06，镜像 017；改法在 2026-12-06 以后构建的镜像里，**未上真机**）

机主在 017 上：省电模式下有时滑动会卡住，界面无任何反应，电源键锁屏后再打开可以恢复。分析见 [28](28-battery.md) §11「滑动卡住」：查到的一处是面板关了再开、关着期间没来过 Shell 的帧时（同一分钟里亮屏、没被锁上，Shell 的画面没变就不发新帧），渲染器一直不收触摸，直到 Shell 的下一帧；省电模式的 15 秒息屏让「熄了马上亮、接着划」常见得多。018 里改了。是不是机主碰到的那一次是推断：017 的日志里看不出渲染器丢了触摸（018 起丢的时候记一行，统计里也有）。QEMU 上的自测用的是无头的渲染器，显示不出这一处。

- 跑（USB 控制台的 SSH，§7，`ssh root@172.16.42.1`；不接蓝牙键盘；量的时候拔掉 USB 线，接着线时省电模式不起作用）：
  1. 先记下：设置 › 安全性里有没有 PIN、「息屏后多久锁定」选的是多少；`ssh root@172.16.42.1 'journalctl -b -u phone-display -u phone-shell --no-pager | grep -e "battery saver" -e rate -e "a finger dropped" | tail -30' > before.txt`（有没有带 `err` 的 `rate` 回答）。
  2. 设置 › 电池打开省电模式，拔掉线。
  3. 照平时那样划，每样十来次，快的慢的都有：设置首页、图片的网格、一条长短信里上下拖，甩一下又按住；打开一张照片左右划；从左边缘、右边缘往里划返回；从状态栏下拉通知中心再推回去；划到一半停住几秒再松手。再：停在一页上不碰它，等它 15 秒熄屏，马上按电源键亮屏，接着点、划；这样十次，有的熄屏后 2 秒内就按，有的等 30 秒以上，有的跨过整分钟。
  4. 卡住了（点、划都没反应）：**先别按电源键**，插上线，马上 `ssh root@172.16.42.1 phone-shell --dump > dump.txt`，`ssh root@172.16.42.1 'sleep 1; cat /run/phone/paint-stats.json' > paint-stats.json`，`ssh root@172.16.42.1 'journalctl -b -u phone-display -u phone-shell --no-pager | tail -300' > journal.txt`，`ssh root@172.16.42.1 phone-dev bugreport > bugreport.zip`；记下时间、屏上是哪一页、最后一下是什么手势、之前屏幕熄过没有、是怎么亮的。然后按一下音量键，看回没回来；没回来再按电源键熄屏、再按亮屏，看回没回来，记下。
  5. 关掉省电模式，照第 3 步再来一遍，比一比。最后不管卡没卡，照第 4 步取一份日志。
- 应该（2026-12-06 以后的镜像）：第 3 步一次也不卡；熄屏后马上亮屏，第一下点、划就有反应；日志里没有 `phone-paint: a finger dropped`（放大镜开着时有 `the frame is magnified`，那时本来不收）。
- 怎么看（交给开发的）：`paint-stats.json` 的 `touch`：`takes` 是 `false`、`lit` 是 `true`：渲染器不收触摸（`shown` 是 `false` 是面板上没有当前那一帧，`finger` 是 `dropped`、`pull` 不空是一页拖着没完）；`takes` 是 `true`：渲染器收着，卡在 Shell 那边，看 `bugreport.zip` 里 `shell.log` 最后的 `touch:` 行（Shell 收到的拖动、划和它做了什么；点不记）、`dump.txt` 的 `overlays`、`keylock`、前台应用，`journal.txt` 里的 `loop: has not turned` 说 Shell 的循环停在哪；卡住以后划了几下 `shell.log` 里却没有一行 `touch:`、统计里 `takes` 是 `true`：触摸没到渲染器，交上 `bugreport.zip`（里面有内核日志）。`journal.txt` 里卡住前不久有 `screen on (key)`、`panel: on`，之后划了 `shell.log` 里却没有 `touch:`：就是 [28](28-battery.md) §11 改掉的那一处，018 上不该再有。`rate` 的回答带 `err`：刷新率的切换出了错，一起交上。
- 记到：本节（日期、镜像、卡了几次、每次第 4 步的文件和看到的）；[28](28-battery.md) §11「滑动卡住」的「**未上真机**」换成结果；中文和英文一起改。
- 不要：卡住时先按电源键（那时的状态就没了）；把 `bugreport.zip`、日志放进仓库。

### 14.74 启动状态从 ABL 来：6T 的设备认证报「已解锁」（2026-12-07；宿主机测试 ✓；**未上真机**）

6T 的 ABL 解锁着，追加给内核的命令行上有 `androidboot.verifiedbootstate=orange`（2026-11-24 在这台 6T 上记下的那一串，§1；`yocto/qemu-userdata.sh` 照它模拟）。2026-12-07 以后构建的镜像里，系统的 `phone-keystored` 读它，照「设置 › 解锁设备」的解锁做：第一次开机清掉全部应用密钥（飞钱的、推送的；账号的密码不在其中），写解锁标记和解锁过的记录，设备认证从此报 `unlocked`，设置里写着「已解锁」，锁不回去（[43](43-phone-partitions.md) §7.1、§8.2）。这台 6T 没有出厂证书，镜像 018 起的飞钱（kario-os/feiqian，2026-12-09）把它当测试设备：照样付款，并在屏上写明（只有出厂认证过的手机，设备证书连到飞钱钉住的生产根，解锁了才不付款；[43](43-phone-partitions.md) §7.1）；更早的镜像里的飞钱在这里不付款。更新服务器收它的回报但分批推送不计入（[25](25-system-update.md) §0）。自测、浸泡用 Shell 自己起的服务，那里的设备照旧可信（§14.1）。

- 跑（USB 控制台的 SSH，§7）：
  1. 装这个镜像以前（旧镜像上）：飞钱首页写着「设备可信」，「设置 › 更多设置 › 解锁设备」是「未解锁」（以前在设置里解锁过的照实记下）。
  2. 装好后第一次开机：`ssh root@172.16.42.1 "grep -o 'androidboot.verifiedbootstate=[^ ]*' /proc/cmdline; journalctl -b -u phone-keystored --no-pager | grep 'boot state'; cat /var/lib/phone/keystore/unlocked /var/lib/phone/keystore/ever-unlocked"` > boot-state-1.txt。
  3. 屏上：「设置 › 更多设置 › 解锁设备」；选它、确认「重新上锁？」；看提示。
  4. 打开飞钱：看首页设备那一行和它下面一行；进「安全中心」，看「启动状态」「设备证书」两行和下面一行。
  5. 飞钱首页「转账」：对方账户 `test@example.com`，金额 `0.01`，「下一步」；系统的确认框里输支付密码（没改过的是 `123456`）。看结果页。回首页：余额；「账单」里新的一笔；「付款码」：条形码和二维码出来，30 秒刷新。开着「指纹用于支付」的：再转一笔 `0.01`，确认框里按指纹。
  6. 重启，再照第 2 步取一份（`boot-state-2.txt`）。
  7. 自测里的飞钱：`$W --only '^飞钱：设备认证' selftest collect`。
- 应该：第 2 步是 `androidboot.verifiedbootstate=orange`，日志里有 `boot state: the bootloader is unlocked (orange): the device is unlocked, as in Settings; every app key erased` 和 `boot state: unlocked`，两个文件是 `unlocked by the bootloader` 和 `unlocked by the bootloader once`（以前在设置里解锁过的：没有 `every app key erased` 那一行，文件里是 `by the owner`）；第 3 步设置里是「已解锁」，重新上锁提示「操作失败：the bootloader is unlocked: …」，还是「已解锁」；第 4 步首页「✓ 设备可信 · 硬件密钥认证（模拟）」，下面「测试设备（没有出厂证书）：已解锁的设备也可付款」，没有「✗ 设备不可信」；「安全中心」里「启动状态：unlocked」、「设备证书：由这台手机自己的根签发，不是出厂时签发的（测试设备）」，下面也是那一行（镜像 018 以前的飞钱：首页「✗ 设备不可信：设备已解锁，飞钱不在解锁的设备上付款」，第 5 步不做）；第 5 步「支付成功」、「服务端验签：通过」、「已用支付密码确认」，余额少 ¥0.01，「账单」里有「转账给 test@example.com」，付款码正常；按指纹的那一笔收指纹、「已用指纹确认」（输支付密码确认时重新生成了指纹付款的密钥）；第 6 步没有 `every app key erased`，还是 `boot state: unlocked`；第 7 步通过。
- 记到：本节（日期、镜像、两份文件、看到的）；[43](43-phone-partitions.md) §8.2 解锁那一行的「**未上真机**」换成结果；中文和英文一起改。
- 不要：为了看绿色给 6T 重新上锁（§9：锁错了要清空 userdata 才救得回来）。

### 14.75 TypeScript 应用的数据库 `kario.db`（开发机 ✓；**未上真机**）

做了什么见 [22](22-developer-api.md) §9.2 的 `db`：kario-jsrt 带 SQLite（镜像里链接 oe-core 的 `sqlite3`），每个应用在数据目录里一个 `kario-db.sqlite`（WAL，旁边有 `-wal`），活在运行时自己的线程上。

- 跑（这棵树合并这项以后构建的试用镜像，整机；开发者模式、信任过的数据线，[22](22-developer-api.md) §9.2 的 `kario device`；SSH 见 §7）：
  1. 手机上：`ldd /usr/lib/phone/bin/kario-jsrt | grep -i sqlite`。
  2. 电脑上：`kario new dbcheck`，把 `cmd/kario/kario_test.go` 里的 `dbApp`（`TestKarioTestDB` 用的便签：「Add」提交一条，「Fail」在事务里写一条再回滚）存成 `dbcheck/src/main.ts`，`kario device install -open dbcheck`。
  3. 选项菜单里「Add」三次、「Fail」一次；`kario device restart com.example.dbcheck`，等它回来。
  4. 手机上：`ls -la /var/lib/phone/apps/com.example.dbcheck/`；`kario device logs com.example.dbcheck`。
  5. 再「Add」一次，紧接着在手机上 `kill -9` 这个应用的 kario-jsrt（`pgrep -f dbcheck`），从主菜单再打开。
- 应该：第 1 步有 `libsqlite3.so`；第 3 步每次「Add」以后列表马上多一条（不等），重开以后是 `3 notes`、没有 `lost`；第 4 步有 `kario-db.sqlite`（和 `-wal`），属主是这个应用的 uid，日志里没有 `db:` 开头的错误；第 5 步打开后是 3 条或 4 条，界面照常（不是半条、不报错）。
- 记到：本节（日期、镜像、每步看到的）；[22](22-developer-api.md) §9.2 `db` 一行里的「**未上真机**」换成结果，Yocto 构建的「**未验证**」也改掉；中文和英文一起改。
- 不要：在手机上用别的程序打开这个数据库（锁一直在应用手里，它会等到超时）；把 `dbcheck` 留在手机上（`kario device uninstall com.example.dbcheck`）。

### 14.76 整页的安全画面：截屏只留状态栏（2026-12-08；单元测试、开发机自测 ✓；**未上真机**）

页面的 `secure`（[22](22-developer-api.md) §3）：屏上照常显示，电脑经数据线截屏只留状态栏，任务切换器不写这一页的标题。2026-12-08 以后构建的镜像里，支付示例（`examples/pay-sample`）的账单页、账单详情、银行卡页和添加银行卡页用它；飞钱的账单页、银行卡页是 feiqian 仓库的后续项。

- 跑（开发者模式、信任的数据线，[27](27-usb-typec.md) §4）：
  1. 打开支付示例的「账单」（还没付过款时页面写「暂无账单」，也一样）；电脑上 `kario device screenshot -o secure-page.png`，记下它在终端里说的。
  2. `kario device key f3`（任务切换）；看屏上支付示例那一行；`kario device screenshot -o secure-tasks.png`。
  3. `kario device key enter` 回到账单页，再按返回到支付示例首页（不是安全画面），`kario device screenshot -o plain-page.png`。
- 应该：第 1 步屏上照常看得到账单；终端里是 `masked: the screen shows a secure page`；图里只有状态栏（时间、信号、电池和屏上一样），下面整块是「安全画面」的遮挡，没有标题、软键、账单的字。第 2 步支付示例那一行只写应用名，不写「账单」。第 3 步终端里没有 `masked`，图和屏上一样。
- 记到：本节（日期、镜像、三张图）；[22](22-developer-api.md) §3 `secure` 那一行和 [23](23-renderer-protocol.md) §4 的「**未上真机**」换成结果；中文和英文一起改。

### 14.77 深度待机：唯一的周期唤醒和维护窗口（2026-12-08；单元测试 ✓；**未上真机**）

2026-12-08 以后构建的镜像里，不接充电器、灭屏满 60 分钟后（6T 没有 Shell 读得到的加速度计），Shell 进深度待机（[28](28-battery.md) §13.3 第 2 步）：手机应该只为 pushd 的心跳（约 28 分钟一次，经基带）、电话、短信、推送、闹钟和定时通知醒，不再每 15 分钟一次维护唤醒；应用的作业、应用商店的检查、自动更新的检查和 `normal` 数据推送等维护窗口（深度待机里第 1、2、4 次心跳的唤醒，之后约每 2 小时一个）。

- 跑：§14.19 第 2 项那一夜（不接充电器、灭屏、不碰，7 小时以上；插着 SIM、开着移动数据，Wi-Fi 照平时）。早上按一下电源键，接上电脑，在 USB 控制台里：`journalctl -b -u phone-display -u phone-shell -o short-precise --no-pager | grep -E 'standby: |sleep: woke after' > /tmp/deep-night.txt`；用 `scp root@172.16.42.1:/tmp/deep-night.txt .` 取回来，和待机报告一起发回。
- 应该：灭屏约一小时后有 `standby: deep (quiet for 1h0m0s with the screen off, no accelerometer)`。之后 `sleep: woke after …` 约每 28 分钟一行（学到的心跳；运营商的 NAT 撑不了这么久时更短），由基带叫醒，此外是夜里的电话、短信和推送，没有只由 `alarmtimer` 叫醒、隔约 15 分钟的（那是浅待机的维护唤醒；深度待机里 RTC 只为闹钟、定时通知、应用自己的长连接或过了时候的心跳响）。然后是 `standby: maintenance window 1 (the push heartbeat, periodic wake 1 of deep standby)`、`… window 2 (… periodic wake 2 …)`、`… window 3 (… periodic wake 4 …)`，之后约每 2 小时一个。推送连接断着时：`(the maintenance wake, …)`，每 15 分钟醒一次。
- 记下：`standby: deep` 什么时候来的；之后每小时 `woke after` 有几行，几行是基带、几行是 `alarmtimer`、几行是别的叫醒的；每个窗口的时间和第几次周期唤醒；夜里有没有 `standby: light` 或 `standby: awake`，原因是什么；待机报告里每小时的唤醒（018 起，§14.19 第 2 项）。
- 记到：本节（日期、镜像、这些数）；[28](28-battery.md) §13.2「只有一个周期唤醒」那一行和 §13.3 第 2 步的「**未上真机**」换成结果；中文和英文一起改。
- 不要：夜里碰手机（按键或亮屏就出深度待机），或者接着线放一夜（外部电源让它停在浅待机）。

### 14.78 深度待机里没连上 Wi-Fi 时 iwd 不扫描、只在每个维护窗口找一次，后台不给位置（2026-12-08，窗口 2026-12-12；单元测试 ✓；**未上真机**）

2026-12-08 以后构建的镜像里，熄屏 60 分钟（6T 没有加速度计，按时间）、不接电源、没有通话和声音时手机进深度待机（[28](28-battery.md) §13.3）；Wi-Fi 开着但没连上时，Shell 让 iwd 停掉自己的周期扫描（`Station.Disconnect`），亮屏时把 Wi-Fi 关了再开让它接着扫；后台应用拿不到位置。2026-12-12 以后构建的镜像里，每个维护窗口（约 2 小时一次）开的时候先找一次存过的网络：Wi-Fi 关了再开，iwd 快扫存过的网络的信道，一个也不在时再全扫一次；找到就连上、留着，找不到窗口关时再停。要看的：iwd 3.12 在 6T 上是不是这样、夜里打开的热点下一个窗口连不连上、亮屏后多久连回存过的网络，和扫一次、找一次花多少电。

- 跑（USB 控制台的 SSH，§7；夜里那一段不接 USB：接着就不进深度待机）：
  1. 准备：Wi-Fi 开着，存过一个这时不在范围里的网络（比如另一部手机的热点，存好后把热点关掉）；开发者选项「不进深度待机」关着。`ssh root@172.16.42.1 "setsid sh -c 'iw event -T > /run/iw-events.txt 2>&1' < /dev/null > /dev/null 2>&1 &"`（记下内核的扫描事件，重启以前一直记）。
  2. 拔掉 USB，按电源键熄屏，放着不动 3 小时以上。
  3. 不碰 6T，打开另一部手机的热点，两部手机再放 2 小时（这期间会有一个窗口）。
  4. 关掉热点，等 5 分钟，按电源键亮屏，马上再打开热点，看 6T 多久连上（状态栏的 Wi-Fi 图标）。
  5. 接上 USB：`ssh root@172.16.42.1 "journalctl -b -u phone-shell --no-pager | grep -E 'standby: |wifi: (deep standby|standby|maintenance window)|location: '; cat /run/iw-events.txt"` > standby-radios.txt。
  6. 扫一次花多少（粗量）：拔掉 USB、亮屏，经 Wi-Fi 的 SSH（或先在手机上放一个脚本）跑 `echo t > /sys/power/wake_lock; for i in $(seq 60); do cat /sys/class/power_supply/bq27411-0/current_now; sleep 1; done > /run/idle.txt; for i in $(seq 12); do iw dev wlan0 scan > /dev/null; for j in 1 2 3 4 5; do cat /sys/class/power_supply/bq27411-0/current_now; sleep 1; done; done > /run/scan.txt; echo t > /sys/power/wake_unlock`，再接上 USB 取回两个文件。
  7. 找一次花多少（粗量）：热点关着，拔掉 USB、亮屏，先在手机上放一个脚本（里面 Wi-Fi 会关掉）跑 `echo t > /sys/power/wake_lock; for i in $(seq 6); do iwctl device wlan0 set-property Powered off; iwctl device wlan0 set-property Powered on; for j in $(seq 10); do cat /sys/class/power_supply/bq27411-0/current_now; sleep 1; done; done > /run/look.txt; echo t > /sys/power/wake_unlock`，再接上 USB 取回来。
- 应该：第 5 步熄屏约 60 分钟时有 `standby: deep (quiet for 1h0m0s with the screen off, no accelerometer)`，紧跟着 `wifi: deep standby: iwd's own scans held (the station is on no network)`；第 3 步之前每个 `standby: maintenance window N (…)` 时有 `wifi: maintenance window N: iwd looks for a saved network: Wi-Fi turned off and on; iwd scanned and is on no network (…s)`，几秒后 `wifi: deep standby: iwd's own scans held (maintenance window N over, the station is on no network)`；第 3 步以后的第一个窗口 `…; joined "…" (…s)` 和 `wifi: deep standby: maintenance window N over, the station is connected: left as it is`，之后到关热点不再找；第 4 步关热点后不久有 `iwd's own scans held (the station is on no network)`（WoWLAN 的 `disconnect` 叫醒手机）；亮屏时 `standby: awake (screen on)` 和 `wifi: standby awake (screen on): iwd's own scans go on again: Wi-Fi turned off and on`；`iw event` 里 `deep` 那一行以后到亮屏之间，`scan started`、`new scan results` 只在各窗口的时间，每次几个，窗口之间没有（浅待机那一小时的醒来里可能有），亮屏后马上有；第 4 步十几秒内连上热点；夜里没有 `location: … on`（除非家长问过）。第 6 步两份电流的平均差就是连着扫描时多的电流，乘上一次扫描的时长（`iw` 跑一次的秒数）是一次扫描的电量；第 7 步 `look.txt` 的平均电流减 `idle.txt` 的，乘 60 秒、除以 6，是找一次的电量（里面有每次关开后 10 秒 iwd 的周期扫描，比窗口里的多一点）。
- 改：第 3 步以后的第一个窗口没有 `joined`，或者找的结果是 `the station is still … after 10s`：连同文件交 `journalctl -b -u iwd --no-pager`（`shell/wifistandby.go` 的 `windowLook` 对 6T 可能太短）。
- 记到：本节（日期、镜像、文件、看到的）；[28](28-battery.md) §13.3「实现（第 4 步）」和 §13.2 的「**未上真机**」换成结果；中文和英文一起改。
- 不要：夜里接着 USB（电脑在用 USB、外部电源都让它不进深度待机）。

### 14.79 TypeScript 应用的文件缓存 `kario.cache`（开发机 ✓；**未上真机**）

做了什么见 [22](22-developer-api.md) §9.2 的 `cache`：每个应用在数据目录里一个 `kario-cache/`（索引 `index.sqlite` 和每个条目一个文件），在 kario.db 的线程上读写，一次 `put` fsync 一次。

- 跑（这棵树合并这项以后构建的试用镜像，整机；开发者模式、信任过的数据线，[22](22-developer-api.md) §9.2 的 `kario device`；SSH 见 §7）：
  1. 电脑上：`kario new cachecheck`，把 `cmd/kario/kario_test.go` 里的 `cacheApp`（`TestKarioTestCache` 用的：「Add」放进一个 3 字节的条目，「Drop」删掉第一个）存成 `cachecheck/src/main.ts`，`kario device install -open cachecheck`。
  2. 选项菜单里「Add」三次；`kario device restart com.example.cachecheck`，等它回来。
  3. 手机上：`ls -la /var/lib/phone/apps/com.example.cachecheck/ /var/lib/phone/apps/com.example.cachecheck/kario-cache/`；`kario device logs com.example.cachecheck`。
  4. 再「Add」一次，紧接着在手机上 `kill -9` 这个应用的 kario-jsrt（`pgrep -f cachecheck`），从主菜单再打开，再做一次第 3 步的 `ls`。
- 应该：第 2 步每次「Add」以后计数马上多一（不等），重开以后是 `3 cached, first 0,1,2`；第 3 步 `kario-cache/` 属主是这个应用的 uid、权限 `drwx------`，里面有 `index.sqlite`（和 `-wal`）和 3 个只有数字名字、各 3 字节、权限 `-rw-------` 的文件，没有 `.part`，日志里没有 `cache:` 开头的错误；第 4 步打开后是 `3 cached` 或 `4 cached`、`first 0,1,2`，界面照常，`ls` 里没有 `.part`、数字名字的文件和计数一样多。
- 记到：本节（日期、镜像、每步看到的）；[22](22-developer-api.md) §9.2 `cache` 一行里的「**未上真机**」换成结果；中文和英文一起改。
- 不要：把 `cachecheck` 留在手机上（`kario device uninstall com.example.cachecheck`）。

### 14.80 没有按应用防火墙时，设置写明「只用 Wi-Fi」、后台数据、流量节省对连接不生效（2026-12-08；单元测试 ✓；**未上真机**）

内核没有 nftables 时（[24](24-sku-framework.md) §8.10.3 的 `traffic`），这些选择照样能设、照样存着，「设置」在应用权限、应用的流量页和流量节省里写明对连接不生效和原因（[17](17-app-sandbox.md) §1）。6T 的内核有 nftables（`NF_TABLES=y`），这一面在 6T 上走不到；安卓通用内核的模拟器也有（Kario 的片段给每个内核都打开 nftables，[24](24-sku-framework.md) §8.10.7），这一面只有单元测试；6T 上要查的是有防火墙时什么都没变。

- 跑（2026-12-08 以后构建的镜像）：
  1. 设置 › 隐私与安全 › 应用权限：浏览器的「网络」设成「只用 Wi-Fi」。设置 › 移动网络 › 流量 › 流量节省 › 浏览器：「后台数据」关掉。看应用权限里浏览器「网络」那一行、浏览器的流量页和流量节省页上浏览器那一行。
  2. 接上电脑：`ssh root@172.16.42.1 "journalctl -b -u phone-shell --no-pager | grep -E 'traffic: |net: com.phone.browser'"` > traffic-rules.txt。
  3. 改回来：「网络」设成「允许」，「后台数据」打开。
- 应该：日志里有 `traffic: per-app counters, Wi-Fi only and the apps' mobile data blocks in nftables table inet phone`，没有 `traffic: off`；`net: com.phone.browser mobile data blocked: wifi_only` 后面没有 `(not on its connections: no per-app firewall)`；三处都没有「不生效」「未生效」，浏览器的流量页照旧写「「应用权限」里设成了只用 Wi-Fi：完全不用移动数据」。
- 记到：本节（日期、镜像、traffic-rules.txt）；中文和英文一起改。没有 nftables 的内核上的「**未验证**」（[17](17-app-sandbox.md) §1、[24](24-sku-framework.md) §8.10.3）留着。
- 不要：把浏览器之外的应用改成「只用 Wi-Fi」。

### 14.81 SIM 卡当安全芯片：卡里有没有 ARA-M、基带开不开逻辑通道、经 Kario 的路到卡（2026-12-08，Kario 的路 2026-12-09；开发机上、对着替身 ✓；**未上真机**）

`SIM1` 在模拟基带上有（[30](30-nfc.md) §6.2）；手机上 ModemManager 后端经板子的 SIM 通道程序到卡，6T 上是 kario-bsp 的 `phone-qcom-uicc`（[30](30-nfc.md) §6.2.1；kario-bsp 发布、kario 钉上它的新提交以后的镜像才有）。要在 6T 上知道：卡里有没有 ARA-M，基带让不让经 QMI 开逻辑通道，通道是不是跟着开它的客户端（第 1 到 6 步，只用 qmicli，哪个镜像都能跑）；Kario 的路通不通（第 7 到 10 步，镜像里有 `phone-qcom-uicc` 时）。还没有用 `SIM1` 的应用，所以 Kario 的路经程序的 `--probe` 试：它走的就是 telephonyd 连上来时的那些代码（卡状态、开通道、发命令、关通道、放掉客户端）。只读，不改卡里的东西。

- 跑（USB 控制台的 SSH，§7；插着平常用的 SIM 卡；借得到运营商的「超级 SIM 卡」（营业厅换的，数字人民币的 SIM 卡硬钱包用它）的话两张都跑）：
  1. 卡和卡槽：`qmicli -p -d qrtr://0 --uim-get-card-status`，只记每个卡槽的 `Card state` 和应用的 `Application type`。
  2. 开一个到 ARA-M 的通道：`qmicli -p -d qrtr://0 --client-no-release-cid --uim-open-logical-channel=1,A0:00:00:01:51:41:43:4C:00`（卡在卡槽 2 时把 `1` 换成 `2`；AID 的写法先用 `qmicli --help-uim` 核对）。记下 `Open Logical Channel operation successfully completed: <N>` 的 N 和留下的客户端号 `CID: '<cid>'`，或者出错的那一行（`QMI protocol error (…)`）。
  3. 开成了就读规则：`qmicli -p -d qrtr://0 --client-cid=<cid> --client-no-release-cid --uim-send-apdu=1,<N>,80:CA:FF:40:00`；再不带 `--client-cid`（一个新的客户端）发同样的命令。记下两次的回答：最后两个字节是状态字，`90:00` 是有规则，`6A:88` 是没有规则（规则是应用的哈希和 AID，不是个人的，可以整条贴上）。第一次成了、第二次失败：通道跟着客户端。
  4. 关通道、放掉客户端：`qmicli -p -d qrtr://0 --client-cid=<cid> --uim-close-logical-channel=1,<N>`（不带 `--client-no-release-cid`，客户端随之放掉）。
  5. 不带 AID 开通道、再经它选：`qmicli -p -d qrtr://0 --client-no-release-cid --uim-open-logical-channel=1`，然后 `qmicli -p -d qrtr://0 --client-cid=<cid> --client-no-release-cid --uim-send-apdu=1,<N>,0<N>:A4:04:00:09:A0:00:00:01:51:41:43:4C:00`（N 是 1 到 3 时类别字节是 `0N`），记下回答，再照第 4 步关掉。
  6. 之后打一个电话、发一条短信、关开一次移动数据，看电话功能照常。
  7. 程序在不在：`systemctl status phone-qcom-uicc.socket` 是 `active (listening)`，`ls -l /run/phone/uicc.sock` 是 `srw-------`、root 的；`journalctl -b -u phone-telephonyd | grep 'logical channels through'` 有一行 `the SIM's logical channels through /run/phone/uicc.sock`。
  8. 经程序读 ARA-M 的规则：`/usr/libexec/phone-qcom/phone-qcom-uicc --probe A00000015141434C00 80CAFF4000; echo $?`。记下打出的每一行（`open …`，`ok <N> <SELECT 的回答>` 或 `err …`，`transmit <N> …caff4000`（类别字节像 telephonyd 写的：通道 1 到 3 是 `8<N>`），`ok <回答>`，`close <N>`，`ok`）、退出码，和 stderr 上的 `the UIM service's client <cid> through qmi-proxy`。
  9. 卡不在时再跑第 8 步（关机取出卡再开机，或者按 §14.26 开着机拔卡，等 `SIM: absent`）：记下回答和退出码。插回卡、等到 `SIM: ready` 以后再跑一次第 8 步。
  10. 之后照第 6 步再试一遍电话功能；`journalctl -b -u ModemManager --since '<第 7 步的时间>'` 里没有新的错误。
- 应该：第 2 步开成，通道号在 1 到 19 之间；有 ARA-M 的卡第 3 步第一次回 `FF:40:…:90:00` 或 `6A:88`；没有 ARA-M 的卡第 2 步就失败（记下错误）；第 6 步照常。第 7 步三样都在。第 8 步和第 2、3 步一致：有 ARA-M 的卡 `ok <N> …9000`（N 在 1 到 19 之间，SELECT 的回答以状态字 `9000` 结尾，比 qmicli 多出 SELECT 的回答），第二个 `ok` 和第 3 步第一次的回答一样，最后 `ok`，退出码 0；没有 ARA-M 的卡 `err noapplet`（或 `err failed …`，记下原话），退出码 1。第 9 步卡不在时 `err nocard`、退出码 1，插回后和第 8 步一样。第 10 步照常。
- 记到：本节（日期、镜像、卡是哪家运营商的、是不是超级 SIM 卡、每一步的回答，第 8 步的输出可以整条贴上）；[04](04-ui-language-telephonyd.md)「SIM 卡当安全芯片」和 [30](30-nfc.md) §6.2.1 里的「**未验证**」「**未上真机**」换成结果；中文和英文一起改。
- 不要：发第 3、5、8 步以外的 APDU（别的命令可能改卡里的东西、用掉 PIN 的次数）；贴出 ICCID、IMSI。
- 还试不了：会话中拔卡（要一个开着 `SIM1` 会话的应用，还没有；对着替身测过，[30](30-nfc.md) §6.2.1）。

### 14.82 深度待机里应用自己的长连接不单独叫醒手机（2026-12-08；单元测试 ✓；**未上真机**）

合并这一项以后构建的镜像里，深度待机（熄屏 60 分钟、不接电源）里系统不再为应用自己的长连接（`net.keepalive`）单独叫醒手机：10 分钟的心跳只搭推送心跳（约 28 分钟一次）和维护窗口；服务器关了连接，应用到下一个窗口才知道（[28](28-battery.md) §13.3 第 3 步）。要看的：真的推送心跳上心跳搭得上、手机不再每 10 分钟为它醒，服务器那边看到的心跳间隔，和连接撑不撑得住。

- 跑（日常镜像，`PHONE_BRINGUP = "0"`：夜里那一段不接 USB）：
  1. 准备：SIM、移动数据、Wi-Fi 照平时；设置里打开开发者模式，插上电脑、信任它，`kario device install examples/keepalive`（「长连接示例」，[29](29-app-development.md)）。同一个 Wi-Fi 上的电脑：`ncat -lk 7000 | while read -r l; do echo "$(date +%T) $l"; done | tee keep-server.txt`。
  2. 手机上打开「长连接示例」，填 `<电脑的地址>:7000`、连接：电脑上出现 `HELLO`。回到待机界面，拔掉线，按电源键熄屏，放着不动 3 小时以上。
  3. 熄屏约 2 小时时在电脑上按 Ctrl-C 停掉 `ncat`（服务器关了连接）；过 1 小时再亮屏。
  4. 插上电脑：`kario device syslog | grep -E 'standby: |keepalive: |sleep: woke after' > keep-night.txt`，连同 `keep-server.txt` 发回。
- 应该：熄屏约一小时后有 `standby: deep (…)`。之前 `keep-server.txt` 里约每 10 分钟一个 `PING`，日志里有 `keepalive: woke for com.example.keepalive's heartbeat (every 10m0s)`；之后不再有这一行，有一次 `keepalive: com.example.keepalive's heartbeat waits for the push heartbeat or a maintenance window (deep standby)`，`PING` 约每 28 分钟一个（推送心跳的间隔），日志 `keepalive: com.example.keepalive's heartbeat rides the push heartbeat`，`sleep: woke after` 里没有约 10 分钟一次、由 `alarmtimer` 叫醒的。停掉 `ncat` 后有 `keepalive: com.example.keepalive's connection to … ended: the server closed it` 和 `… is told at the next maintenance window (deep standby)`，到下一个 `standby: maintenance window` 时（或亮屏时）`keepalive: told com.example.keepalive its server closed the connection (…)`。
- 记下：`standby: deep` 的时刻；它前后 `PING` 的间隔；有没有 `PING` 之间超过 30 分钟的；连接有没有在 `ncat` 停之前就断了（运营商的 NAT 撑不了 28 分钟时会，日志里早有 `ended`）；停掉以后到 `told …` 隔了多久。
- 记到：本节（日期、镜像、这些数）；[28](28-battery.md) §13.3「实现（第 3 步）」和 §13.2 那一行的「**未上真机**」换成结果；中文和英文一起改。
- 不要：夜里碰手机、接着线（都让它出深度待机）。豁免（「待机时不限制」）这一夜不试，它在 §14.85。

### 14.83 从通知打开时，它的横幅跟着走（2026-12-08；开发机上 ✓；**未上真机**）

合并这一项以后构建的镜像里，从通知中心打开、清掉一条通知时，它的横幅当场走，不再压在打开的会话顶上停满 4 秒（[22](22-developer-api.md) §6 的通知规则；开发机上的 `TestBannerGoesWithItsNotification` 和自测的彩信用例）。要看的：真面板上横幅收走的样子，和转场一起时顺不顺。

- 跑：第二部手机发一条短信过来；横幅出来后 4 秒内按 ↑ 打开通知中心，选中这条按 OK。
- 应该：短信的会话推入时横幅收走（动画效果是「标准」时往上滑走，「减弱」时直接没有），会话的标题（号码或联系人）和第一行看得见，上面没有「短信 · …」的横幅；回到待机界面也没有。再来一条，在通知中心选中它按 D 清掉：横幅也当场走。
- 记到：本节（日期、镜像、看到的）；中文和英文一起改。

### 14.84 应用知道页面上看得见哪些节点：聊天示例的长会话往上翻（2026-12-09；单元测试、开发机自测 ✓；**未上真机**）

页面的 `view`（[22](22-developer-api.md) §3、§5）：前台应用最上面的一页看得见的节点变了，系统告诉应用，至多每 100 毫秒一次。6T 上 phone-paint 就是屏幕，看得见的按它排好的那一帧算（`layout`，手指拖动时按拖到的位置），这一路只在单元测试里走过。合并这一项以后构建的镜像里，聊天示例的会话打开时页面只放最新的 50 条，往上翻到页面上头 10 条之内或「更早的消息」那一行时，它把更早的 50 条加到前面（[19](19-core-apps.md) §3.1）。

- 跑（开发者模式、信任的数据线，[27](27-usb-typec.md) §4）：
  1. 打开聊天示例 › 张三，电脑上：`for i in $(seq 1 30); do kario device type "第 $i 条"; kario device key enter; sleep 2; done`。张三每条都回「收到：第 N 条」，会话一共 63 条。返回会话列表，再进张三。
  2. 用方向键一条一条往上翻（`kario device key up`，或者手机上的键），一直到最上面。
  3. 返回、再进张三；这次用手指在会话上往下拖（内容往下走，看更早的），一直拖到最上面；最后 `kario device screenshot -o view-top.png`。
  4. 拖着时加进来的那一刻（2026-12-09 以后构建的镜像，[23](23-renderer-protocol.md) §4 `scroll` 的 `anchor`）：返回、再进张三；手指在会话上慢慢往下拖，屏幕最上面还是收到的消息、「更早的消息」那一行还没露出来时停住，手指不松开，记下屏幕最上面那一条，等一秒（更早的 13 条在这期间加进来）；再接着往下拖一点，松手。再来一次：返回、再进张三，往下甩一下、让它自己停下，停下以后等一秒。
- 应该：第 2、3 步都一直翻得上去，最上面是张三的第一条「周末去爬山吗？」；第 2 步加进来的那一刻画面不动（2026-12-12 以后构建的镜像，按键翻时也有 [23](23-renderer-protocol.md) §4 `scroll` 的 `anchor`）：屏幕最上面那条消息还在原来的高度，焦点还在原来那条上、高光不闪也不滑，更早的那些在屏幕上面，接着按上键才一条一条翻出来（以前焦点所在的那条可能挪到屏幕的另一头；单元测试 ✓，**未上真机**）；「更早的消息：13」那一行最多一闪而过；拖到顶以后不到半秒上面就有了更早的消息。第 4 步加进来的那一刻画面不动：手指按着时，屏幕最上面还是记下的那一条，在原来的高度，更早的那些在屏幕上面，接着往下拖才露出来；接着拖时内容跟着手指走、不跳；甩出去停下以后加进来的也一样（以前画面跳到更早的那些上，单元测试 ✓，**未上真机**）。
- 记下：翻的时候有没有卡一下、跳一下（更早的加进来的那一刻，跳了多远；第 2 步焦点的高光有没有闪一下、滑一下）；第 4 步加进来的那一刻画面有没有动、动了多远（按着的和甩出去停下的分开记），接着拖时有没有跳一下；第 3 步停在顶上以后多久出现「周末去爬山吗？」；有没有看见「更早的消息」那一行、按 OK 有没有用。
- 记到：本节（日期、镜像、截图）；[22](22-developer-api.md) §5 `view` 那一行的「**未上真机**」换成结果；中文和英文一起改。

### 14.85 设置 › 电池 › 待机：昨夜的结果和「待机时不限制」（2026-12-09；单元测试、开发机自测 ✓；**未上真机**）

合并这一项以后构建的镜像里，设置 › 电池的省电模式下面多了「待机」一行（[28](28-battery.md) §13.3「实现（设置 › 电池 › 待机）」）：昨夜睡着的时间、每小时唤醒、每小时用电；有自己的连接、后台任务或始终允许位置的应用，每个一个「待机时不限制」的开关和不限制时每天的电量估计。要看的：6T 上昨夜的三个数和待机报告对得上，估计合不合理，豁免一个应用以后深度待机里它真的照浅待机的规则。

- 跑（日常镜像，`PHONE_BRINGUP = "0"`：夜里那一段不接 USB）：
  1. 照 §14.82 第 1、2 步准备好「长连接示例」（连着电脑上的 `ncat`，心跳 10 分钟），再打开一次天气（它排上每小时一次的后台任务）。睡前拔掉线、熄屏，放一夜（6 小时以上）。
  2. 早上亮屏，打开设置 › 电池 › 待机，拍下这一页（或记下「睡着的时间」「每小时唤醒」「每小时用电」三个数和每个应用那一行的副标题）。插上电脑，`phone-dev standby-report`，存下输出。
  3. 在这一页打开「长连接示例」的开关（变「开」），拔线、熄屏，再放 3 小时。亮屏后插上电脑：`kario device syslog | grep -E 'standby: |keepalive: |sleep: woke after' > exempt-night.txt`，连同 `keep-server.txt` 发回。最后把开关关掉。
- 应该：第 2 步的三个数和待机报告「Budget」一节的睡着的占比、每小时唤醒、平均电流一样（同一个量法）；6T 的 SKU 没有目标，「每小时用电」下面没有「这台手机的设计」。「长连接示例」一行是「不限制时：每天约 42.2 mAh · 自己的连接，心跳间隔 10 分钟」（推送心跳学到 28 分钟时；学到的不比 10 分钟长时是「不会单独唤醒手机」），天气「不限制时：每天约 7.3 mAh · 后台任务 2 个」。第 3 步：日志里有 `standby: com.example.keepalive not held back in deep standby`；`standby: deep (…)` 之后照旧有 `keepalive: woke for com.example.keepalive's heartbeat (every 10m0s)`，`sleep: woke after` 里有约 10 分钟一次由 `alarmtimer` 叫醒的（每小时最多 6 次），没有 `… waits for the push heartbeat or a maintenance window (deep standby)`。
- 记下：页面上的三个数和报告里的；每个应用的估计；豁免的 3 小时里每小时的唤醒，和 §14.82 不豁免的一夜比多了多少（估计说每天多 92.6 次，约每小时 3.9 次）。
- 记到：本节（日期、镜像、这些数）；[28](28-battery.md) §13.3「实现（设置 › 电池 › 待机）」的「**未上真机**」换成结果；中文和英文一起改。
- 不要：夜里碰手机、接着线（都让它出深度待机）；豁免以后忘了关掉。

### 14.86 GPU 路径用自己的缓冲：晚的那一帧（2026-12-09；单元测试 ✓；**未上真机**）

[42](42-gpu-rendering.md) §4.8：GPU 路径上渲染器画进自己的 GBM 缓冲，不再经 GBM surface（不调 `eglSwapBuffers`），挑最后画过的那块，翻页完成了就马上放出前一块；`PHONE_PAINT_GPU_POOL=0` 照以前走 surface。这一节在同一个镜像上比这两样：按键晚的那一帧（报告 009：GPU 两条路都比 CPU 路径晚差不多一个面板周期，42 §11.1）、卡在 17.5–17.9 ms 的帧时间 p95、上屏那一遍画多少。整项**未上真机**。

准备：同 §14.55（合进去以后用这棵树出的 GPU 测试镜像，§14.1 的 `$W`，`ssh root@172.16.42.1`，一样的设置，手机先凉着）。

1. 用的哪种缓冲、画面：`mkdir -p /run/systemd/system/phone-display.service.d && printf '[Service]\nEnvironment=PHONE_PAINT_GPU=1\n' > /run/systemd/system/phone-display.service.d/gpu.conf && systemctl daemon-reload && systemctl restart phone-display; sleep 5; grep -e 'phone-paint: gpu' -e 'buffers of our own' /run/phone/gui.log | tail -3`。按方向键，打开设置和里面的一页，返回，滚一个长列表。再把 `gpu.conf` 换成 `Environment=PHONE_PAINT_GPU=1 PHONE_PAINT_GPU_POOL=0` 做一遍。然后 `rm /run/systemd/system/phone-display.service.d/gpu.conf && systemctl daemon-reload && systemctl restart phone-display`。
2. 跑四次，每次隔 5 分钟（如果同时跑着 §14.55 第 2 步，等最热的区回到开始的温度）：

```
$W --perf cpu-full,compose-full,cpu-target,compose-target perf collect
$W --perf compose-full,compose-target --perf-env PHONE_PAINT_GPU_POOL=0 perf collect
$W --perf compose-target,compose-full --perf-env PHONE_PAINT_GPU_POOL=0 perf collect
$W --perf compose-target,cpu-target,compose-full,cpu-full perf collect
```

   每次之后 `grep 'own buffers' /run/phone/gui.log | tail -1`（最后一次跑用的哪种缓冲）。每次的 `perf.txt` 每条路记下：`frame ms`、`late/drop`、`key ms`、`key p95 by part` 和 `show p95 by its part` 两行、`hand-overs:`（用自己的缓冲时它的 `swap` 那段是 `glFlush`）、`gpu drew`、`renderer CPU`、`gpu memory`。
3. 熄屏放掉、亮屏再建（42 §4.5、§4.8，2026-12-09）：照第 1 步放回只有 `Environment=PHONE_PAINT_GPU=1` 的 `gpu.conf`，`systemctl daemon-reload && systemctl restart phone-display`，进出一次设置；`phone-shell --dump; sleep 1; grep -o '"gbm": *{[^}]*}' /run/phone/paint-stats.json`。按电源键熄屏，等 5 s，同样 `--dump` 再 `grep` 一次；按电源键亮屏，看亮屏那一下的画面，按一下方向键，再 `--dump`、`grep`。熄屏、亮屏再来四遍，每遍看亮屏那一下。最后 `grep -e 'buffers of our own' -e 'drawing on the CPU' /run/phone/gui.log`。
4. 启动以后退到 surface（42 §4.8）：`gpu.conf` 换成 `Environment=PHONE_PAINT_GPU=1 PHONE_PAINT_GPU_POOL_FAIL=300`，`systemctl daemon-reload && systemctl restart phone-display`，打开主菜单、进出几个应用，直到 `grep -e 'buffers of our own' -e 'drawing on the CPU' /run/phone/gui.log | tail -3` 出来一行；再按方向键、进出设置，熄屏亮屏一次。然后 `rm /run/systemd/system/phone-display.service.d/gpu.conf && systemctl daemon-reload && systemctl restart phone-display`。
- 应该：第 1 步第一遍 `composing with FD630 …; own buffers yes, …`，没有 `buffers of our own: …; through a GBM surface` 这一行，第二遍 `own buffers no (PHONE_PAINT_GPU_POOL=0)`；两遍画面都和 CPU 路径一样：正着、不撕裂、不闪黑帧或旧帧。第 2 步：第一、四次最后的 `grep` 是 `own buffers yes`，第二、三次是 `no (PHONE_PAINT_GPU_POOL=0)`；用自己的缓冲时 `compose` 的按键 p50 更接近 CPU 路径（009：整个面板上晚 13 ms，产品大小晚 6–10 ms），帧时间 p95 低于 17.5 ms，`gpu drew` 上屏画的比例更低，`swap` 约等于 0；`gpu memory` 差不多。第 3 步：亮着时 `"gbm"` 的 `n` 是 3（`bytes` 三块，1080×2340 上一块约 10 MB），熄屏时 `n` 是 1、`bytes` 剩三分之一，亮屏后又是 3；亮屏那一下就是熄屏以前的画面，不黑、不闪旧帧、不撕；最后的 `grep` 什么也没有。第 4 步：一行 `buffers of our own: failing on purpose at frame 300 (PHONE_PAINT_GPU_POOL_FAIL); through a GBM surface from now on`，没有 `drawing on the CPU`；那一下屏幕不黑，之后画面、按键、熄屏亮屏都照常。
- 改什么：自己的缓冲满足了 42 §11.4 按键和帧的条件、surface 的没满足：把四张表交给负责人（6T 换不换 `compose` 还是按 §14.55，那时用自己的缓冲）。不比 surface 好：写进 42 §4.8；那晚的一帧就不在 Mesa 的交换里（看 `submit`，内核的提交，42 §4.4），下一步是 42 §4.6 说的不阻塞的上屏。有 `through a GBM surface` 这一行（第 4 步以外），或者画面倒着、撕裂、闪：把那一行和 `gui.log` 前后 20 行、或者照片交给负责人，修好以前 GPU 测试镜像上设 `PHONE_PAINT_GPU_POOL=0`。第 3 步熄屏时 `n` 不降、亮屏后画面不对或者有 `drawing on the CPU`，第 4 步出了 `drawing on the CPU` 或者黑了一下：同样交给负责人（`gui.log` 前后 20 行、每次 `grep` 的输出）。
- 记到：本节（日期、镜像、第 1 步的几行、第 2 步四张表里 `compose` 的行和各段、第 3 步每次的 `"gbm"`、第 4 步的那一行）；42 §4.8 里加一段「一加 6T，<日期>」；中文和英文一起改。
- 不要：留下 `gpu.conf`；跑自测或 `bench` 的时候量。

### 14.87 家长远程管理：家长撤回认领，同一个或另一个账号再输入配对码（2026-12-09；单元测试 ✓；**未上真机**）

[19](19-core-apps.md) §1.2「家长撤回」：家长撤回认领以后配对码还在，到 10 分钟为止任何账号都能再输入；手机上次问过以后认领变了，服务器拒绝「允许」（409），手机留着配对码、马上再问、显示现在的家长。要看的：真的账号服务器和手机一起这样走（单元测试用的是模拟的服务器）。

- 准备：合并这一项以后构建的镜像（未成年人模式开着，产品的账号服务器是内测的那台，§14.16 最后一条）；内测的账号服务器先换上撤回不删配对的 kario-accountsrv（内部仓库，随 r124 发布，要重新部署）；两个能收验证码的邮箱 A、B；一台电脑上的浏览器打开家长网页（`<账号服务器>/family/`）。
- 跑：
  1. 手机：设置 › 健康使用手机 › 未成年人模式 › 家长远程管理 › 关联家长的账号（家长 PIN 码）。电脑：`kario device syslog | grep 'family: pairing as'`，记下设备号。
  2. 电脑的浏览器上以 A 登录，输入手机上的配对码。手机上显示 A 的邮箱。
  3. 撤回 A 的认领（网页上没有这个按钮）：浏览器的开发者工具里 `localStorage.getItem('kario.family.token')` 是 A 的会话令牌，`curl -X DELETE -H "Authorization: Bearer <令牌>" <账号服务器>/v1/family/children/<设备号>`，应该回 204。
  4. 3 秒左右以后手机上又是配对码，不写家长；按「允许」，提示「没有等你允许的家长」，配对码还在。
  5. 换 B 登录（另一个浏览器窗口或退出 A），输入同一个配对码。手机显示 B 的邮箱，按「允许」，设置里写「由 <B 的邮箱> 管理」。
  6. 在设置里解除关联（家长 PIN 码），再从第 1 步做一遍到第 3 步；这次撤回以后马上（1 秒内）以 B 输入，手机上还写着 A 时就按「允许」。
- 应该：第 3 步以后手机的日志有 `family: the parent's claim was withdrawn`；第 4 步的「允许」不发给服务器（日志里没有 `family: confirm:`），配对码和它的到期时间不变；第 5 步关联的是 B（家长网页上 B 看得到这台手机，A 看不到）。第 6 步：手机上还写着 A 时按下的「允许」不让 B 管理这台手机，提示「这期间 <B 的邮箱> 输入了配对码，请看清再回答」（日志 `family: confirm: … 409 another parent entered the code …`），页面上变成 B 的邮箱，再按一次「允许」才关联 B；按的时候手机已经显示 B 的，就和第 5 步一样。
- 记到：本节（日期、镜像、每一步看到的、第 6 步赶没赶上）；[19](19-core-apps.md) §1.2「家长撤回」的「**未上真机**」换成结果；中文和英文一起改。
- 不要：把 A 的会话令牌贴到别处、留在终端的历史里；拿真的孩子的手机做。

### 14.88 TypeScript 应用把缓存里的图交给 `image.put`（2026-12-12；单元测试 ✓；**未上真机**）

[22](22-developer-api.md) §7「应用这边怎么交」：TypeScript 应用经 `call` 的 `files`（KarioUI 的 `putImage(id, 文件)`）随请求交出自己的文件，kario-jsrt 经 C SDK 用 `SCM_RIGHTS` 发；Shell 照原生应用的规矩收（§4.6）。要看的：手机上 kario-jsrt 发得出、Shell 收得下、图显示出来，解一张照片要多久，Shell 不多留描述符。

- 准备：合并这一项以后构建的镜像；设置里打开开发者模式，插上电脑、信任它；相册里有一张 8 MB 以内的 JPEG 照片；§14.1 的 `ssh root@172.16.42.1`。
- 跑：
  1. 电脑上：`kario new picsend`，把下面存成 `picsend/src/main.ts`，`kario device install -open picsend`。
     ```ts
     import { Image, act, app, call, imageSrc, page, putImage, state } from "@kario/ui";
     import { cache } from "kario";

     const said = state("Pick a photo");
     const Main = page("main", () => ({
       title: said.value,
       body: [Image(imageSrc("pic"), { id: "pic" })],
       right: act("pick", "Pick", async () => {
         const picked = (await call("media.pick", { kind: "image" })).files[0];
         await cache.put("pic", picked.readAll());
         picked.close();
         const f = (await cache.get("pic"))!;
         const t0 = Date.now();
         const info = await putImage("pic", f);
         f.close();
         said.set(`put ${info.w}x${info.h} in ${Date.now() - t0} ms`);
       }),
     }));

     app({ root: Main });
     ```
  2. 手机：`ssh root@172.16.42.1 'ls /proc/$(pidof phone-shell)/fd | wc -l'`，记下数目。在 picsend 里按右软键「Pick」，选那张照片。
  3. 再按 9 次「Pick」，每次选同一张；然后再数一次 Shell 的描述符。
  4. 电脑：`kario device syslog | grep -i 'picsend\|image.put'`。
- 应该：第 2 步以后页面上是那张照片，标题 `put <宽>x<高> in <毫秒> ms`（照片原来的大小）；日志里没有 `image.put … refused`；第 3 步的描述符数和第 2 步的差不到 3。
- 记到：本节（日期、镜像、照片的大小和像素、十次的毫秒数）；[22](22-developer-api.md) §7「应用这边怎么交」和 §4.6「应用自己的图片」的「**未上真机**」换成结果；中文和英文一起改。
- 不要：用超过 8 MB 的照片（那是另一种拒绝，`picture too large`，不是这一项要看的）。

## 15. A/B 布局：上手机之前要查的

> 给连着这台 6T 的电脑上的人或 agent。A/B 布局（[43](43-phone-partitions.md)：根文件系统在 `system_a`、`system_b`，经 dm-verity 只读；数据在 userdata；RAUC 更新，ABL 管槽）的脚本和逻辑在电脑上测过，镜像 2026-11-24 起构建过多次，最近 2026-11-29（img-011 的 trial-ab，§4、§11），都没开过机，整个**未上真机**；15.2 在 2026-11-29 走过一次，没成（报告 011，§9）。2026-11-30 img-015 照当时的脚本刷进了两个槽，没起来，ABL 把两个槽的次数都用完，停在 fastboot（报告 015，§16.20）；脚本从此只写一个槽，另一个槽留着起得来的系统给 ABL 退回（15.3）。下面 15.1、15.2 都对了以前不要用 `--layout ab` 刷这台手机，默认的 userdata 布局照旧能用。先走完 §13 的第 1–9 步（备份），结果照 §14.1 记，不要做的照 §14.1。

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
   - 数据分区满了：手机上持久区 `/var/lib/slots`（RAUC 的状态、`boot` 文件）就在 userdata 上（[43](43-phone-partitions.md) §3.4），QEMU 上它在单独的状态分区，所以这一条 QEMU 证明不了。先确认 `/var/lib/phone/shell/update-room` 在（64 KiB，Shell 启动时留的）。用 root 把 userdata 填满（`fallocate` 一个大文件，再 `dd` 到写不下），装一次、重启：要看 RAUC 和 `phone-abslot` 写不写得进去、新槽起不起得来、起不来时 ABL 是不是退回原来的槽；Shell 的日志里应该有 `the data partition is full: update-installing.json goes into the room kept for it`，新槽起来后报了 `good`（`reported … good`）。还满着时再装一次、有进度时强制关机：再开机设置应该写「没有更新：安装 … 没有完成」。现在的 Shell 装之前看 `/var/lib/slots` 所在的文件系统 root 还能写多少（[25](25-system-update.md) §10）：填到 root 也只剩不到 4 MiB 时（`df` 看 userdata；`stat -f /var/lib/slots` 的空闲块乘块大小）经设置装，应该不装、写「没有更新：存储空间不够：… 可用，大约需要 4.0 MB。腾出一些空间后再试。」，`rauc` 没运行；删掉一点、留出 4 MiB 以上再装就装。所以上面「装一次、重启」那几步要留 4 MiB 以上再装（只填到 Shell 的记录写不下为止），或者用 `rauc install` 直接装。测完删掉填的文件。应用不是 root，填不进 ext4 给 root 留的那 5%，这一步比用户能做到的更满。
6. 回 OxygenOS：15.2 那样 `--stock <目录> restore`（和 userdata 布局写的一样：五个镜像进两个槽，`system` 盖掉 Kario 的根槽，userdata 写空的 ext4）。

```
dd if=/dev/zero of=/dev/disk/by-partlabel/system_a bs=4096 count=1 conv=notrunc,fsync   # 只在第 3、4 步，只对 system_a
```

记到：[25](25-system-update.md) §8；[43](43-phone-partitions.md) §3.5、§7；[41](41-design-gaps.md) §3。

不要做的（另加 §14.1 的）：15.1、15.2 没做完以前用 `--layout ab`；对 `system_a`、`system_b` 以外的分区 `dd`；`fastboot --set-active` 到一个起不来的系统的槽（`flash` 留下的、标过成功的另一个槽可以：它就是退路；§8.2 第 3 步那样两个都设一遍也可以）；除了 `phone-abslot`，手工改 GPT 的属性。`fastboot -w` 清掉数据和持久区（防盗锁的记录也在里面），手机照样起来，initramfs 重做数据分区。

### 15.5 救援模式（[43](43-phone-partitions.md) §8.4，**未上真机**）

A/B 布局刷好、15.3 都对了以后做（userdata 布局没有救援模式）。6T 没有状态分区：只有按键这条路，不计数。6T 也读不了 U 盘和存储卡：主线设备树里它的 USB 只做设备（§2 键盘那一条），也没有卡槽，所以存日志、装更新在 6T 上都做不了。initramfs 里也没有 RAUC 和 `rauc-abl`：加上它们 ramdisk 压缩后多 2.4 MB，读得了 U 盘以前不加（[43](43-phone-partitions.md) §8.4）。

1. 关机，同时按住音量下和电源键开机。6T 的 ABL 自己也认这一对键（进 recovery）：先看 ABL 是照常启动 Kario 的 `boot`、还是停在它自己的画面上；照常启动时，松开以前 initramfs 能不能读到两个键（内核日志里 `phone-rescue: rescue keys volumedown+power: held`；读不到时看 `no device reports …`：音量键和电源键是哪两个输入设备、initramfs 里有没有它们的驱动）。按多久才进，记下来。
2. 画面：VT 上的英文（中文的界面也是英文），1080 像素宽时字是 16×32 的；音量键上下移动、电源键选；1 分钟不按键熄屏，按键亮回来。
3. 看日志：能翻到 pstore 里上一次开机的内核日志（先热重启一次）。`slots.txt` 那一段（6T 没有状态分区，只有这些）：`--- phone-abslot status` 下两行 `boot_a: …`、`boot_b: …`（active、priority、tries left、successful、unbootable）和 `booted: <槽>`，再是 `--- phone-abslot --booted <槽> slots` 的四行 `slot=`、`good=`、`tries=`、`booted=`；和 Kario 起来以后 `phone-abslot status` 说的对得上（救援模式不改槽）。
4. 存日志和装更新（6T 读不了 U 盘，这里只看它们怎么说做不了）：选「存日志」，约 10 秒后是「No USB storage or SD card」，回到菜单；手机自己的分区不当成 U 盘，什么也不写。选「从 U 盘或存储卡装更新」：马上是「Updates cannot be installed here」，不等 U 盘。6T 的 USB 能当主机以后（§2 键盘那一条列的改动）再插 vfat 的 U 盘（USB-C 转接头）存日志：U 盘上多一个 `kario-rescue-<时间>/`，原有的文件不变；拔下来在电脑上看 `kernel.txt`、`slots.txt`。
5. 清除数据：先选「取消」，数据还在；再选清除、确认：重启以后像第一次开机，`/var/lib/slots/antitheft.json` 还在、防盗锁锁着（[31](31-lock-and-biometrics.md) §11.2），设备的钥匙还在（`/var/lib/phone/keystore/device.key`）。「允许 OEM 解锁」（[31](31-lock-and-biometrics.md) §11.4）：清除以前在设置 › 开发者选项里打开它，root 的 shell 里 `phone-oemunlock` 说 `allowed`；清除时内核日志里有 `phone-initramfs: rescue mode: OEM unlocking off: phone-oemunlock: not allowed`（说 `could not be turned off` 时记下后面的原因）；重启以后 `phone-oemunlock` 说 `not allowed`，进 fastboot 时 `fastboot flashing get_unlock_ability` 回 0。
6. 什么都不按 10 分钟：关机。
7. 从电脑重启（开发者模式照 §14.8 接好）：`kario device reboot recovery`。6T 原厂的 ABL 不加 `kario.rescue=1`，应该照常进 Kario、不进救援模式（6T 上进救援只有第 1 步的按键）；回来以后 `journalctl -b -1 | grep 'dev link'` 有 `restarting into recovery, as the computer asked`，没有 `phone-bootctl:` 那一行（6T 的系统里没有它）。ABL 停在它自己的画面上时记下来：[27](27-usb-typec.md) §4.1 的 6T 那一条要改。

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

   文件数和第 2 步 `differ` 的数一样。照 §14.1 把 `fw-b/` 整个取回电脑，和 §3.5 的备份放在一起（手机上的这份第 5 步以后可以删）。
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

不要做（除了 §14.1 的）：在不稳定的手机上、没有备份时做；在不是手机一直在用的那个槽上跑 `--write`；自己把 `fw-b/` 写回去（要写回时问机主）；`dd` 写别的分区。

## 16. 真机实测记录（2026-11-22 到 12-01）

§9.1 那台国行 6T，在另一台电脑上照 §13、§14 又跑了几轮：先是 Nura 上的 chroot（§13.4，2026-11-22、11-23），2026-11-24 第一次刷整机（§13.5），2026-11-25 第二次（§16.10），2026-11-26 第三次（报告 007：完整自测 204/204，§16.10 开头；§16.12、§16.13），2026-11-27 第四次（报告 008：手动检查和 `$W perf`，没跑自测；§8.1、§16.14），2026-11-28 第五次（报告 009；§16.15、§16.19），2026-11-29 第六次（报告 011，`bd0a31d` 的内测镜像：账号、推送、回 OxygenOS；§16.19）。下面按主题记下手机上实际看到的事：哪天、看到了什么、是**实测**还是**推断**、Kario 现在怎么做。序列号这类只属于这台手机的号码不写。和本文别处说的不一样时，以这里为准，别处标着出处。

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

- **重启后多启动一次**（2026-11-23，实测，原因不明）：`reboot` 或 `fastboot reboot` 以后手机先起一次、约 2 秒后复位，第三次才正常（`journalctl --list-boots` 里有一次只活了 2 秒的启动）。Nura 关机时 systemd 记着 `Using hardware watchdog /dev/watchdog0: 'qcom_wdt'` 和 `Failed to set watchdog hardware timeout to 10min: Invalid argument`：sdm845 的 `qcom_wdt` 最多约 32 秒（计数上限 0xFFFFF，时钟 32764 Hz），systemd 默认的 10 分钟它不收；systemd 收到 EINVAL 后是解除看门狗。`fastboot reboot` 时 Linux 不在跑，也多启动一次，所以不全是看门狗的事。Kario 板子的 `[watchdog]` 让重启时的看门狗设 30 秒（**未上真机**，对比的做法在 §14.10）。
- **关机 2 秒后又开机**（2026-11-23，实测；原因是推断）：Nura 上 `systemctl poweroff` 走到 `Reached target System Power Off`，2 秒后手机又起来了。测试的一方当时以为内核没有关机的办法（`pm_power_off` 是空的）；看内核：sdm845 有 PSCI 1.0、`ARM_PSCI_FW=y`，关机走 PSCI 的 `SYSTEM_OFF`，没有办法时内核会停住而不是重启。当时插着 USB 线，ABL 又是 `off-mode-charge:1`，更可能是 PMIC 见到充电器又开了机（§14.10 分拔线、插线试）。
- 那几次 `pstore` 是空的，`ramoops` 只有 `error in header`（PMIC 里的旧数据）：没有崩溃。

### 16.4 挂起和唤醒

- **RTC 从 1970 数起、只能读**（2026-11-22，实测）：`hwclock -w` 报 `ioctl(RTC_SET_TIME) failed: No such device`；开机时 `rtc-pm8xxx … setting system clock to 1970-01-01…`，联网以后系统时间才对，两边差约 56.9 年。`wakealarm` 写绝对秒数是按 RTC 自己的钟算，写 `+N` 才是从现在起 N 秒。Kario 原来写系统时间的绝对值，闹钟落到 57 年后，挂起后就醒不来；现在写 `+N`（`hal/pm`，[11](11-platform-architecture.md)）。2026-11-22 `echo +30 > wakealarm` 叫醒了手机，2026-11-23 自测的「挂起」用例通过。时间怎么保住：板子的 `[rtc]`（[28](28-battery.md) §6）。
- **挂起以后 USB 整个消失**（实测）：s2idle 时 USB 控制器不是唤醒源（唤醒源只有电源键、充电器、霍尔传感器、remoteproc、IPA、RTC、alarmtimer），电脑上 `lsusb` 里没有手机，USB 网卡没了，醒来以后才回来。所以经 USB 跑测试时手机不能睡：整机的 bring-up 镜像在电脑配置着 USB 控制台时持着 `phone-bringup-awake` 唤醒锁（§13.5；2026-11-26 以前的镜像开机就持着、一直不放，一夜没电，§16.12）。
- **Nura 上拦不住挂起**（2026-11-22，实测）：最后一个 SSH 会话一断，3 秒后就 `PM: suspend entry (s2idle)`。`systemctl mask sleep.target …` 挡不住（`systemd-suspend.service` 是 static 的）；mask 了服务本身、`autosleep` 关着、logind 的 `IdleAction=ignore`，也还是睡了；Nura 的 `sleep-inhibitor` 开着 3 个 SSH 会话也不持锁；`systemd-inhibit --mode=block` 能让 `systemctl suspend` 被拒，手机还是睡了。最后查出是自测自己的「挂起」用例让手机真的挂起，又因为上面的 RTC 问题醒不来；RTC 修好以后这些都不用再拦。
- **chroot 里电源键叫不醒**（2026-11-23，实测；原因没查清）：`shell-start` 后约 40 秒熄屏挂起，按电源键没有反应，只能长按重启；同一天 RTC 叫得醒。那时 logind 被套件的 `systemd-inhibit --what=handle-power-key` 挡着，Shell 也睡着。`/sys/class/wakeup/wakeupN/event_count` 是 0、那里没有 `power/wakeup`，都说明不了什么：pm8941-pwrkey 从不向自己的唤醒源报事件，属性在 `/sys/bus/platform/devices/c440000.spmi:pmic@0:pon@800:pwrkey/power/`。整机上照 §14.10 抓。
- **Kario 镜像里的 logind**（2026-11-23 查出，QEMU 上实测）：没配置时按电源键就关机、盖上磁吸保护套就挂起，绕过 Shell；镜像现在带 `logind.conf.d/50-phone.conf`，这些都交给 Shell（[28](28-battery.md) §7）。

### 16.5 显示

- 开机时 `msm_dsi_phy: DSI PLL(0) lock failed, status=0x00000000`（2026-11-22、11-23 都有）。
- **挂起以后显示没回来**（2026-11-22，实测）：黑屏、按电源键不亮，系统还活着；`bl_power` 是 4、`fb0/blank` 是 4，dmesg 有 `PM: suspend exit`、上面那行 DSI 的错和 `dpu_encoder_phys_cmd_ctl_start_irq` 超时。手动 `echo 0 > /sys/class/graphics/fb0/blank`、`echo 0` 写进背光的 `bl_power`、写回 `brightness`、`chvt 1` 都能恢复。背光调到 0 再调回、控制台熄屏再亮屏，连做 5 次都正常：面板本身断电上电没问题。Kario 的 Shell 在这条路上怎么做、修没修好：§16.12。
- **屏幕状态对不上**（2026-11-23，`off true, panel on true`）：一部分是 Shell 的 bug（重启的 Shell 碰到灭着的背光，以为屏幕亮着，之后也不让面板关；已修），其余可能是上面的显示链路。
- `page flip: Invalid argument`（2026-11-21 见过）：2026-11-23 开着 drm 调试抓了 15 秒没有复现（[42](42-gpu-rendering.md) §4.3）。
- **GPU 固件**：Nura v26.06 加载 `a630_sqe.fw` 报 -40（ELOOP，符号链接成环），`msm_dpu: failed to load a630_sqe.fw`；Kario 的镜像自带 a630 的固件（§8.1）。

### 16.6 声音

- HiFi 的 UCM 里扬声器是 MultiMedia3，也就是 `hw:0,2`；MultiMedia1（`hw:0,0`）接听筒，HiFi 下没有路由，往它放音内核报 `no backend DAIs enabled for MultiMedia1`；话筒在 MultiMedia2、MultiMedia4。`alsaucm -c hw:0 set _verb HiFi set _enadev Speaker` 以后 `speaker-test -D plughw:0,2` 响了（2026-11-23，人耳确认）。板子的 `[audio]` 照这个写（[20](20-audio.md) §10）。
- **扬声器很响**（2026-11-23）：自测和像素自测的媒体用例真从扬声器放，默认音量太大，像素自测那轮因此中止。测试的一方把 `RX0 Digital`…`RX4 Digital` 调到 15%（`RX0 Digital` 19/124，-65 dB）；扬声器功放 TFA9894 在 QUAT_MI2S 上，这几个增益管不管得到它**没确认**。套件在 `selftest`、`pixel` 之前调小、跑完调回（板子 `[audio]` 的 `quiet_controls`，§14.5）。

### 16.7 Nura 底座（chroot 的环境）

- Nura v26.06 console，内核 `7.1.0-rc1-sdm845`，systemd；USB 网络上手机是 `172.16.42.1`，用户 `user` 加免密的 `sudo`。
- LSM 只有 `capability,bpf`，没编 Landlock；Wi-Fi 归 NetworkManager，没有 systemd-networkd；基带那一套（ModemManager、rmtfs、pd-mapper、tqftpserv、q6voiced）由 Nura 跑。chroot 里内核特性、VPN、恢复出厂、要移动网络出口的用例因此跳过，跳过时写明原因（[40](40-testing.md)）。
- 新的网络命名空间里 `lo` 是 DOWN 的，这时 `bind` 照样成功、连自己失败。沙箱的自检原来只看 `bind`，在没有 Landlock 网络规则的内核上都误报「允许」（已修，[17](17-app-sandbox.md)）。
- Nura 的 postmarketOS initramfs 自己按分区找根、不管 `root=`，所以 ABL 追加的 `root=`（§16.1）碰不到它。
- 相机和视频：`/dev/video7: no streaming video capture`，`qcom-venus aa00000.video-codec: non legacy binding`；那时 mediad 只会直接读 V4L2，CAMSS 的节点出不了图。2026-11-29 起经 phone-camerad 和 libcamera（§14.35，**未上真机**，chroot 里不测）。
- 一遍自测加兼容测试（`--keep-going`）在 chroot 里跑了约 18 分钟（2026-11-23，1107 秒）。

### 16.8 其他

- 电量计：`bq27xxx-battery 10-0055: missing battery:energy-full-design-microwatt-hours` 和 `invalid … -22`，不影响开机，`capacity` 可能不准（设备树的 `monitored-battery` 缺这一项，没改）。

### 16.9 第一次整机开机（2026-11-24，`d4856a3`）

`d4856a3` 的整机镜像（回复 005）照 §13.5 刷入（备份核对缺 `boot_a`、`dtbo` 只提醒；`-S 64M` 分 8 块写 userdata；`--set-active=a`）以后**第一次就起来了**：

- **挂根**（实测）：`phone-initramfs: … not used from the command line: root=PARTLABEL=userdata root=PARTUUID=92049492-…`，`the root file system: /dev/sda17, the partition userdata (found after 0 s)`，`starting /sbin/init`。ABL 照样追加它的 `root=`（§16.1），initramfs 不管它。
- **槽**（实测）：`phone-qcom-abslot` 把 `boot_a` 标成成功，几次重启、一次关机以后重试次数没有往下扣。
- **自测**（实测）：完整一遍 193/194（chroot 那轮 183/194），兼容测试的能力 132/137（没调用的 5 个是跟着要模拟接收机的定位用例一起跳过的）；内核特性和沙箱 3/4、四项媒体 4/4。失败的：「VPN（设备）」（`netlink receive: no such file or directory`）、「沙箱里的 DNS」（`chown …/state/apps/com.example.chat: no such file or directory`：只在「内核特性 + 沙箱」那一小段里失败，那时聊天示例从没启动过、数据目录还没有；完整一遍里它是通过的。已修：这一步先照应用第一次启动那样建好目录，[40](40-testing.md) §6 加了一条规矩：用例单独跑也要能过）。
- **电源键叫醒**（实测，§14.10）：`echo mem > /sys/power/state`，USB 断开后短按电源键，约 10 秒醒来（量的是 USB 和 SSH 回来，不是亮屏，§16.12）；`pm_wakeup_irq` 从 `No data available` 变成 90，`suspend_stats/success` 0 → 1，`pm8941_pwrkey` 的中断 16 → 17，dmesg 有 `PM: Triggering wakeup from IRQ 90`。chroot 里叫不醒（§16.4）是 logind 和套件的事，不是内核。
- **关机**（实测）：拔着线 `systemctl poweroff` 关住了两分钟以上；插回线，手机被充电器开机（命令行里 `androidboot.mode=charger`），和 `off-mode-charge:1` 对得上（§16.3 的推断成立）。Kario 现在认这个参数，进关机充电而不是整个系统（[28](28-battery.md) §10，2026-11-26，**未上真机**）。pstore 是空的，看不到内核最后一行。
- **重启和看门狗**（实测）：`Watchdog running with a hardware timeout of 30s`（systemd 和 systemd-shutdown 都是），没有 `Failed to set`，`journalctl --list-boots` 里**没有**多出来的短启动；`watchdog0: watchdog did not stop!` 是有意留着兜底的。
- **电源键归 Shell**（实测）：logind 的 `HandlePowerKey`、`HandleLidSwitch` 都是 `ignore`；短按熄屏、再按亮屏，按住约 600 ms 出电源菜单，手机不关机。保护套没有磁铁，**没测**。
- **连按电源键以后黑屏**（实测，用户在手机上看到的）：单按熄屏、亮屏都对；连按几下以后屏幕黑了、按键没反应；过一会儿再按，花屏一闪又亮了。没取到日志：这个镜像的 Shell 只把熄屏、面板的记录写在 `/run/phone/shell.log`。**原因**（推断，**未在真机上核实**）：Kario 自己的四处：每次按键都直接交给渲染器，面板的开关一个接一个排队（面板换一次要 2 秒时，按 6 下要换 10 秒左右）；「打开面板」失败了不重试，Shell 以为屏幕亮着；背光在面板还没上电时就点亮（多半就是那一下花屏）；面板开关前后迟到的翻页完成事件被算给下一帧，帧画进了还在屏上的缓冲区。**已修**（2026-11-25，**未上真机**）：面板一次只换一个、最后停在最后一下按的状态，背光等面板，失败重试一次，每次按键和面板的变化都进 journal；下一轮照 §14.10「连按电源键」取证。
- **内核 lockdown 挡住了所有模块**（实测，最要紧）：`Lockdown: modprobe: unsigned module loading is restricted`，`/sys/kernel/security/lockdown` 是 `[integrity]`、降不下来；`rtc-pm8xxx`、`bq27xxx_battery` 都是模块，于是 `/sys/class/rtc/`、`/sys/class/power_supply/` 都空，`phone-clock` 报 `no rtc0 after 15s`，跨启动时间倒退了 3 秒，时钟那一步（§14.10）做不了。VPN 用例（防火墙要的 `nft_ct` 是模块）、基带那一串（qrtr 是模块：`tqftpserv: socket(AF_QIPCRTR): Address family not supported`，`rmtfs: Failed to get rprocfd`）、没有声卡、Shell 晚一分钟才上屏（`uim-select` 每 2 秒 modprobe 一次、等满 60 秒）都是这个原因。**原因**（构建机上查出来的）：模块都签了名，但签名的钥匙不是刷进去的内核认的那一把：几个构建目录共用 sstate，内核每次构建自己随机生成签名钥匙，又不在任务的哈希里，于是 `fajita-work` 的启动镜像配上了 `bt-work` 编出来的模块（内核报的「unsigned」对没签名、钥匙不认、算法不认都是同一句）。lockdown 本身来自 Nura 的 defconfig（`CONFIG_LOCK_DOWN_KERNEL_FORCE_INTEGRITY=y`）。**已修**：lockdown 留着；每个构建目录一把固定的模块签名钥匙（`$WORK/ota-keys/kernel-modules.pem`，不进 git），它的校验和进了任务哈希；RTC、电量计、充电器、qrtr 和 PD mapper 编进内核；镜像构建时核对每个模块的签名，QEMU 开机时实际加载一个模块、改过一个字节的必须被拒（[17](17-app-sandbox.md)；2026-11-26 整机上看到签了名的模块加载上、没签名的被拒，RTC 开机就设了时钟，§8.3）。
- **套件读 `/sys/power/wakeup_count` 卡死**（实测）：有唤醒锁持着的时候（整机的 bring-up 镜像一直持着 `phone-bringup-awake` 那把），内核让这个读一直等，`setup` 的 facts 停住、`facts.txt` 是空的；Nura 上没有人持唤醒锁，chroot 那几轮碰不到。已修：套件读每个属性最多等 2 秒，写 `<no answer in 2 s>`，另列出持着的唤醒源；Shell 本来就在后台读它（**未上真机**）。
- **自测后面板起不来**（实测）：套件停掉 `phone-display` 以后，留下的「renderer」（1004）是面板渲染器替自己打开输入设备的子进程：它降权（setuid）时把「父进程没了就退出」清掉了，又是在扫描输出的缓冲区映射好以后才 fork 的，于是一直攥着 DRM master；新渲染器 `/dev/dri/card0: Permission denied`，重启五次后放弃、`bl_power` 是 4。机理在 QEMU 上复现了，手机上是照同样的代码和报错推断的。已修：子进程在打开显示设备以前 fork，降权以后重新设好父进程退出信号、渲染器那头一关就退；`phone-display` 改成 `KillMode=mixed`（`yocto-check` 拒绝跑 phone-shell 的单元用 `process`）；套件停单元以后等它的组空掉，10 秒还有人就点名杀掉（**未上真机**）。
- 其他：`a630_sqe.fw` 开机时报 -2，85 秒后才从新位置加载上；`DSI PLL(0) lock failed`、`crtc85 event 1 overflow`（显示链路，老问题）；缺 `regulatory.db`。

### 16.10 第二次整机自测的失败（2026-11-25，`86fae7a`，报告 006）

插着中国移动的 SIM 卡、移动数据连着（`qmapmux0.0` 有地址），完整自测 186/195，像素自测四个形态各 181/188。下面是那 9 个失败和跑完留下的 `kario-vpn` 网卡，当时都**已修，未上真机**。下一轮（2026-11-26，`48026c7`，报告 007）完整自测 204/204（跳过的 73 个都写明了原因），兼容测试 132/137：hci0 有了地址（`phone-qcom-btaddr` 记着 `hci0 has …`），「飞行模式」「蓝牙搜索跟着页面」、两个 VPN 设备用例和「设置：撤销权限后能力调用被拒绝」都通过；三个要虚拟对端的蓝牙用例和「挂起」照下面的改法跳过（`needs bt-peer`、`needs sleep`），配对耳机的「Wi-Fi 和蓝牙」因为手机只有一个 Wi-Fi 设备、开不了测试接入点而跳过（`needs wifi-ap`）。跑完还留不留 `kario-vpn` 网卡，报告 007 没有记（**未验证**）；其余照 §14.6、§14.7、§14.10 看。

- **蓝牙控制器一直没有地址**（实测）：开机日志里 `phone-btaddr: hci0: reading its configuration failed (17)` 和内核的 `Bluetooth: hci0: QCA setup on UART is completed` 在同一秒，`phone-qcom-btaddr.service` 失败后没有谁再试，控制器一直没配置好，BlueZ 没有适配器；「飞行模式」（`bt is on: false`）、「蓝牙搜索跟着页面」（`配对新设备` 不出现）因此失败。**原因**（日志和内核的管理接口对得上）：hci0 一出现服务就起了，那时 WCN3990 的固件还在经 UART 下载；控制器设好以前内核对它的管理命令一律答 17（`MGMT_STATUS_INVALID_INDEX`），程序一收到就退出。**改法**：`phone-btaddr` 等控制器设好（订阅内核的控制器通告，没有通告就每秒再读一次，最多 `--wait 60` 秒）再设地址，地址照旧从序列号算；kario-bsp 的 `tests/btaddr-test.py` 用一对套接字扮内核测，旧代码报的正是 `failed (17)`。
- **要虚拟对端的蓝牙用例**（实测）：「换机（模拟器，蓝牙）」（`0 Bluetooth adapters, need two`）、「蓝牙传文件和电话本」「通讯录：蓝牙收名片」（`通过蓝牙给你发来` 不出现）。**原因**：它们的对端是 btvirt 的虚拟控制器，只有 QEMU 的内核有 hci_vhci（`phone-radio-sim.cfg`）；虚拟控制器也只连得到别的虚拟控制器，够不着手机自己的射频，所以整机上本来就跑不了。**改法**：这几个用例和配对耳机的「Wi-Fi 和蓝牙」加了 `require-bt-peer`，手机的适配器是它自己的控制器、或者内核没有 hci_vhci 时跳过并写明原因；Shell 选手机的适配器时先选手机自己的控制器，虚拟的排在后面，自测的对端只能是虚拟控制器。
- **VPN 的两个设备用例**（实测）：「VPN 始终开启和按应用（设备）」（`write udp4 10.77.7.2:…->192.0.2.1:9: network is unreachable`）、「VPN 屏蔽未使用 VPN 的连接（设备）」（`dial udp4 192.0.2.1:9: network is unreachable`）；同一轮里要移动网络出口的用例都跳过了，写着 `no route for the packets to 192.0.2.1:9`。**原因**（推断：日志和代码对得上，路由表没有记下）：自测的 Shell 用模拟基带，它管基带网卡的代码一起来就接管了 `/run/systemd/network` 里所有 `10-kario-cell-*.network`，也包括手机自己的 Shell 给 `qmapmux0.0` 写的那个（开机日志里 networkd 正是照它配的网卡），又因为模拟基带报的是 `simwwan0`，把 `qmapmux0.0` 当成旧网卡拿下（`Unmanaged`、清地址、关网卡），默认路由跟着没了。不走隧道的包带着隧道的标记、只查主表，主表没有默认路由就是 network unreachable；分隧道时 `connect` 就过不去，轮不到防火墙报 EPERM。`vpn` 包的 `TestMarkedPacketsNeedTheMainTablesRoute` 在网络命名空间里复现了这个路由（`unshare -rn`）。**改法**：模拟基带的 Shell 只接管模拟网卡的文件；这两个用例加了 `require-direct-route`，隧道外没有路由（没有 Wi-Fi、也没有移动数据）时跳过并写明原因。
- **跑完还留着 `kario-vpn` 网卡**（实测）：VPN 用例失败后手机从用例开始前的状态重来，新的 Shell 没有生效的配置，就不管还起着的隧道，全隧道的策略路由把后面用例的包都送进那条死隧道；自测以后手机自己的 Shell 也一样。**改法**：Shell 起来时没有生效的配置、却有隧道（网卡、networkd 的文件或那两条策略路由）在，就拆掉。
- **「设置：撤销权限后能力调用被拒绝」**（实测）：`wait 无法通话` 没等到。**原因**（从日志确认，和基带、时序无关）：前一个用例失败，手机重来，聊天示例新起来停在会话列表，列表上 F2 是「发起聊天」；只有在会话里 F2 才是视频通话，摄像头被拒才有「无法通话」。QEMU 和开发机上前面的用例都通过，聊天示例一直停在张三的会话里。**改法**：用例自己进张三的会话（停在会话里时先返回列表）再按 F2，单独跑也能过。
- **「挂起：息屏后没事可做就整机挂起」**（实测）：`slept 0 times, not 1 (awake: )`，`setup` 也提示过它跑不过。**原因**：bring-up 镜像的 `phone-bringup-awake` 持着唤醒锁 `phone-bringup`，内核不挂起，读 `wakeup_count` 也一直等；Shell 还是去睡，卡在读计数上，不说为什么醒着。**改法**：别人持着唤醒锁（`/sys/power/wake_lock`）时 Shell 不去睡，醒着的原因写成 `wake lock phone-bringup`；这个用例加了 `require-sleep`，这时跳过，写明 `systemctl stop phone-bringup-awake` 能让手机睡。

### 16.11 第二次整机（2026-11-25，`86fae7a`，报告 006）：充电、Shell 停住、按住电源键

同一份报告里的这三件事；手机插着 SIM 卡，持着 bring-up 唤醒锁（一直没挂起过，`suspend_stats` 的 `success=0`）。

- **充满以后拔插充电器屏幕不亮**（实测）：充电器驱动看到了（手机上每 0.5 秒采一次：`pmi8998-charger` 的 `online` 1→0→1，它的 `status` 跟着是 `Full`、`Discharging`、`Not charging`），电量计 bq27411 一直报 `Full`；`bl_power` 一直是 4，没有提示，日志里没有 `screen on (charger)`。**原因**（读代码查出，单元测试复现）：`hal/power` 把电池的 `status` 是 `Charging` 或 `Full` 都算插着电，bq27411 在 100% 拔掉电源以后照样报 `Full`，Shell 眼里一直插着电，插回去也不算「插上」。息屏时的例行检查每 5 秒查一次，手机又没睡，拔插是看得见的：挂起不是原因。**已修**（**未上真机**）：看充电器的 `online`，电池的 `status` 只在没有充电器报 `online` 时看、只认 `Charging`；内核的 power_supply uevent 让 Shell 马上查（以前息屏时最多晚 5 秒）；提示等认出充电器再出（[28](28-battery.md) §1）。挂起时插充电器能不能叫醒：这个内核（sdm845-7.1-rc1）的充电器驱动把插线中断 `usb-plugin` 设成唤醒中断（读的内核源码，推断）；那次的 facts 只列按键的唤醒源，没看到，facts 现在列出每个唤醒源，下一轮照 §14.10 试。
- **Shell 停住一次**（实测，08:37）：屏幕亮着，电源键不能熄屏，系统活着（SSH 通，logind 照记 `Power key pressed short.`）；`/run/phone/shell.log` 最后一行是 `08:37:03 screen on (key)`，之后什么都没写，30 秒的超时也没熄屏；phone-shell（728）和两个渲染器都在，phone-shell 和面板渲染器（764）的主线程在 `futex_do_wait`，另一个渲染器（770，输入助手）在 `poll`，`bl_power` 是 0，dmesg 没有错；`systemctl restart phone-display` 恢复了。**原因**（推断，单元测试复现）：
  - phone-shell 的 fd 10 开着 `pmi8998-charger/usb_type`，08:40 抓的时候还开着。Shell 读它只是打开、读、关上（`hal/power` 的 `os.ReadFile`），开着就是这个读没返回。
  - 这个内核的充电器驱动在认出充电器以前对 `usb_type` 答 `EAGAIN`（`smb_apsd_get_charger_type` 的 `Apsd not ready`，插上以后的几百毫秒到一两秒）；内核的 sysfs 不为 `EAGAIN` 记日志，所以 dmesg 是干净的。
  - Go 打开文件时把 epoll 收的文件设成非阻塞、挂到自己的轮询器上，sysfs 的属性 epoll 也收（构建机上用 strace 看到 `EPOLL_CTL_ADD` 成功）；读到 `EAGAIN`，Go 就等这个文件「可读」，sysfs 的属性从不通知，goroutine 一直停着。Go 程序这时的样子就是主线程在 `futex_do_wait`、内核里什么错都没有。
  - Shell 只有一个循环，画帧和例行检查都在里面读电源（状态栏的电池、`checkScreen`、低电量时减弱动效），所以按键、超时、日志一起停了；渲染器那边没事，它的主线程在等消息（`futex_do_wait` 是它空闲时的样子）。那几分钟用户在做插拔线的关机试验（报告 §4.8），亮屏时正碰上认充电器那一会儿是说得通的（插拔的时刻没有记）。
  - 电源键修正以后的 `b67dbc4` 这条路没变，同样会停：同一个单元测试在 `86fae7a` 和 `b67dbc4` 上都卡住（「the loop is stuck reading usb_type」），在这棵树上通过。

  **已修**（**未上真机**）：`hal/` 读写设备属性不经 Go 的文件对象（`hal.ReadAttr`、`hal.WriteAttr`，直接系统调用），`EAGAIN` 马上返回，`usb_type` 读不出时算「正在认」；设备暂时不让挂起、`/sys/power/state` 答 `EAGAIN` 时，挂起的 goroutine 也不再一直等。加了循环的看门狗（5 秒没转就记一行，写明停在哪）和电源键一到就记的一行（[28](28-battery.md) §7）。Shell 往渲染器写不会这样停：渲染器有一个线程一直读它的输入，排进不限长的队列，主线程卡住时也照读。
- **按住电源键不放会重启**（实测，用户看到的，按了多久没记）：长按出电源菜单（菜单里的项目当时用按键选不了，另行修），再按着不放手机重启（`journalctl --list-boots`：上一次最后一条 08:35:45，这一次最早一条 08:35:46）。**原因**（推断）：PMIC 的 KPDPWR S2 复位，时间是引导程序设的；Kario 这边没有这样重启的路（[28](28-battery.md) §7）。两次启动「只差 1 秒」量不出按了多久：上一次的最后一条只是最后一条日志（logind 按下时就记 `Power key pressed short.`，不记按了多久），不是复位的时刻；从复位到 journald 起来要过 ABL、内核、initramfs，开机最早的日志时间在 phone-clock 设好时钟以前不对（这次报告附的开机日志开头是 `Mar 13`）。不改：手机卡死时靠它重启，Android 也是。下一轮照 §14.10 量时间、读 PMIC 的设置。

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
- **6T 的唤醒源**（读 `sdm845-7.1-rc1` 的内核源码和设备树，**推断**，照 §14.19 核对）：

| 唤醒源 | 怎么叫醒 | 默认 |
|---|---|---|
| 电源键 `pm8941_pwrkey` | 唤醒中断（`enable_irq_wake`）；只看到松开时驱动补报一次按下 | 开（2026-11-24 实测叫得醒，§16.9） |
| 音量键、霍尔传感器（`gpio-keys`） | 设备树的 `wakeup-source` | 开；打开保护套亮不亮屏**未上真机** |
| 充电器插线 `usb-plugin` | 唤醒中断（`devm_pm_set_wake_irq`） | 开 |
| RTC 闹钟（`rtc-pm8xxx`）、`alarmtimer` | 唤醒中断 | 开（2026-11-22 实测叫得醒，§16.4） |
| IPA（移动数据的包） | 唤醒中断 | 开 |
| 基带：QRTR 走的 GLINK `IPCRTR` 通道（来电、短信、QMI 的通告） | GLINK 给每个通道 `device_set_wakeup_capable`，但不打开 | **关**：睡着时来电、短信要等下一次 RTC 唤醒（最迟 15 分钟）；2026-11-26 加了 udev 规则打开基带的这一个（下面） |
| ADSP、CDSP（`qcom_q6v5_pas`，不是基带） | `device_init_wakeup` | 开 |
| USB 控制器、触摸屏、Wi-Fi | 不是唤醒源（§16.4） | — |

  - 基带的通道在 `/sys/bus/rpmsg/devices/4080000.remoteproc:glink-edge.IPCRTR.-1.-1/power/wakeup`；新包 `phone-qcom-wake`（`60-phone-qcom-wake.rules`，6T 的机器文件带上它）在通道出现时写 `enabled`。通道能叫醒以后，GLINK 收到基带的消息时就报一次唤醒事件（读的 `qcom_glink_native.c`，**推断**）；醒来以后 Shell 照来电、新短信亮屏。代价：基带的每条 QMI 通告（信号、注册状态）也会叫醒手机，一夜叫醒几次要量（§14.19 第 2 项）；每条完整的消息都算，连 AP 自己发的请求的回复也算，挂起途中来一条就打断挂起（§16.17）。
  - Shell 醒来写 `sleep: woke after …s (irq N; wake-up sources …)`：除了 `pm_wakeup_irq`，2026-11-26 起还写挂起期间 `wakeup_count` 涨了的唤醒源（`/sys/class/wakeup/wakeup*/`），分得出闹钟、基带的通道和充电器（`hal/pm` 的 `TestWokenByNamesTheWakeUpSources`，旧代码失败；**未上真机**）。
- **挂起以后显示没回来**（§16.5，2026-11-22）：那是在 Nura 上，Kario 的整机以前；面板是怎么关、怎么开的没有记下（**推断**：内核自己在挂起、恢复时关开，恢复时 DSI 没起来），手动再做一次模式设置（`fb0/blank=0`）就好了。Kario 的 Shell 挂起前总是先关面板（屏幕灭了 30 秒才睡），醒来亮屏时渲染器做一次完整的模式设置（`phone-paint` 的 `power(on)`），就是那次手动做的那一步；2026-11-24 第一次整机上电源键叫醒以后屏幕亮了（§16.9），只看过这一次。还会出事的一种：面板上了电，500 ms 内没有一次翻页完成（渲染器的 `but no page flip completed in 500 ms after the panel came on`，指令模式的 DSI 面板没起来就是这样）。以前 Shell 只记下这句，背光照亮、屏是黑的；2026-11-26 起 Shell 碰到它就把面板关掉再开一次（只一次，背光等第二次开好再亮，日志 `panel: on …; turning it off and on again`；`TestPanelOnWithAWarningOffAndOnAgain`，旧代码失败；**未上真机**）。
- **按电源键到亮屏约 10 秒**（§16.9）：那次量的是按下到 USB 和 SSH 回来，不是到屏幕亮，而且是控制台里 `echo mem`，不是 Shell 让它睡的。USB 回来要过：控制器重新上电，电脑重新枚举（一两秒），电脑那头重新 DHCP（NetworkManager 常要几秒），SSH 重连。屏幕要过：内核恢复各设备（UFS、DSI、GPU……，`pm_print_times` 会一个个写用了多久），渲染器读到电源键（日志 `power key: from the renderer`），Shell 让面板开（`panel: on in N ms`；报告 007 里插充电器亮屏时面板是 188 ms），然后背光亮。内核恢复里会凑出 10 秒的只有一处像：DRM 等 `flip_done` 的超时正好 10 秒（`flip_done timed out`，§16.5 那种显示链路的问题）。所以先量（§14.19 第 4 项），没量到以前不改。能缩短的：电脑那头给 USB 网卡设静态地址（`172.16.42.2/24`，§7），省掉 DHCP，只影响测试；内核里慢的设备照 `pm_print_times` 找；真是 `flip_done` 的 10 秒，那是显示链路没起来，要修的是它，不是等的时间。

### 16.13 开机时屏幕上是内核日志（2026-11-26，报告 007）

- **现象**（实测，报告 007 的照片和 `fajita-boot-1.log`）：从引导程序的画面以后到 Shell 出来，屏幕上滚着内核和 systemd 的输出，左上角一个闪动的光标。用户的手机不该这样。
- **原因**：命令行里的 `console=tty0`（§4），加上内核的 fbcon 一有帧缓冲就接管：0.214 s 接管引导程序留下的 simplefb（`Console: switching to colour frame buffer device 135x146`），5.99 s 再接管 msm 的 `msmdrmfb`，之后内核和 systemd 往 tty0 写的都画在面板上。
- **改法**（**未上真机**）：
  - 默认的命令行不再有 `console=tty0`，改加 `vt.global_cursor_default=0`（不画光标）。机器文件里的 `PHONE_BOOT_LOG ??= "0"`；`KASEXTRA=yocto/kas/boot-log.yml` 设成 1，命令行就是原来的 `console=tty0`（§4）。启动镜像和 A/B 布局的 `abboot` 用同一个开关。串口的 `console=ttyMSM0`、pstore、journal 不变，`quiet` 没有加：日志一行不少，只是不画在屏幕上。
  - 内核加 `CONFIG_FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER=y`（`phone-console.cfg`，所有用 `phone-kernel.inc` 的内核）：没有 `console=tty0` 时 tty1 照样是 VT，systemd 的 vconsole-setup 往上写转义序列，不开这个 fbcon 照样接管、把屏幕刷黑；开了以后 fbcon 等到真有字要画才接管，没人往 tty1 写字（getty@tty1 和 phone-display 互斥，渲染器直接用 DRM），就一直不接管。内核配置里有 fbcon 而没有这一项，构建就失败（`phone-kernel.inc` 的内核契约检查 `do_phone_kernel_contract`，[24](24-sku-framework.md) §8.10.2）。
  - 2026-11-26 构建过（`linux-sdm845`、`phone-fw`、`phone-qcom`，没刷机）：内核的 `.config` 里有 `CONFIG_FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER=y`，`boot-oneplus-fajita.img` 的命令行读出来是 `root=PARTLABEL=userdata console=ttyMSM0,115200 phone.gui=1 vt.global_cursor_default=0`；`yocto/boot-console-test.py` 在构建机上查两种布局、开关 `PHONE_BOOT_LOG` 的命令行。
  - 别的机器：QEMU 的命令行由 runqemu 照 `SERIAL_CONSOLES` 拼（`console=ttyAMA0 console=hvc0`），本来就没有 `console=tty0`；`kario-qcom` 的机器文件不写命令行。两者的内核（linux-yocto，也用 `phone-kernel.inc`）同样带上 `DEFERRED_TAKEOVER`，virtio-gpu 上渲染器起来以前也不再有 fbcon 的空控制台和光标。
- **测量**（`fajita-boot-1.log`，内核时间）：simplefb 0.21 s；msm 接手显示 5.75 s（`switching to colour dummy device`）；initramfs 7.12 s 切到 `/sbin/init`；`Reached target Basic System` 约 11 s（这一行只记到秒）；`phone-display` 15.7 s 才起（`Startup finished … = 15.659s`）；`PHONE-GUI-READY` 约 17.3 s（GPU 固件 17.21 s 加载，之后才是第一帧）。改了以后引导程序的画面留到 5.75 s，**从 5.75 s 到第一帧约 11.5 s 屏幕上没有 Kario 的东西**；这段时间面板是黑的、停在最后一幅还是花屏，要看面板驱动探测时有没有复位面板，只有手机上看得到（§14.2「开机画面」）。
- **黑的那 11.5 秒大半是用户空间的顺序**：`phone-display.service` 排在 `phone-telephonyd.service` 后面，telephonyd 又等基带那一串（`phone-qcom-uim` 15:35:16 才结束，紧接着 telephonyd、Shell 同一秒起来）。basic.target 到 Shell 起来有 5 秒。
- **要不要在 phone-initramfs 里画一个静态的标志**：现在不做。能盖住的是 6.75 s（initramfs 起来）到第一帧，约 10.5 s；但是：
  - initramfs 里只有 busybox，要另写一个静态链接的小程序。它不能当 DRM 主控一直开着卡（程序一退出，它的帧缓冲被删掉，CRTC 关掉，又黑了；要留着就得像 plymouth 那样跨过 `switch_root` 活到渲染器接手）；能用的办法是往 `msmdrmfb` 写图、再用 `FBIOPUT_VSCREENINFO` 让内核的 fbdev 做一次模式设置，图留在 fbdev 的帧缓冲上，渲染器第一次模式设置时换掉。
  - 这一次模式设置就是以前 fbcon 在 5.99 s 做的那次，6T 的命令模式面板开机时报过 DSI 的锁相环锁不上（`DSI PLL(0) lock failed`，§16.5、§16.9），多一个开屏的时刻多一份风险；开机日志模式下它还要和 fbcon 抢屏。
  - 标志和 Shell 开机动画的第一帧要对齐，否则 17 秒时跳一下。
  - 先挪顺序更值：让 `phone-display` 不等 telephonyd（Shell 本来就要能在 telephonyd 晚到、重启时工作），开机动画能早约 5 秒出来，剩下的黑屏约 5 秒，再看要不要标志。标志没做。
- **报告 008、009 的测量**（四次开机的 journal：008 test、008 trial、009 test、009 gpu，内核时间由 `Startup finished` 推）：加了 `phone-qcom-pdc` 以后黑屏从 11.5 秒变成约 30 秒。四次几乎一样：`/sbin/init` 6.4–6.8 s，`Basic System` 约 12.3 s，`phone-qcom-uim` 约 17 s 结束，`phone-qcom-pdc` 接着跑 18–19 秒（009 test 上的结论是 `the modem reports no home network of a SIM on qrtr://0: nothing to do`：基带那时还没注册，它每 2 秒问一次、问 10 次），然后 ModemManager、telephonyd、Shell 同一秒起来（`Startup finished … = 35.2–35.6 s`），`PHONE-GUI-READY` 约 36–37 s。Shell 从启动到第一帧约 1 秒。四次里两次用户在黑屏时按了电源键（logind 的 `Power key pressed short`），以为没开机。基带那一串还可能更久：uim 最多问 60 秒，pdc 的 `TimeoutStartSec=240`，都排在 Shell 前面时，基带不答就是几分钟的黑屏。
- **改了**（2026-11-29，**未上真机**）：`phone-display.service` 去掉 `After=phone-telephonyd.service`，`Wants=` 留着（还是开机就拉起 telephonyd）。Shell 只排在套接字、pushd、iwd、bluetooth 这些后面，009 上它们 12–13 s 都起来了。Shell 没有 telephonyd 时状态栏写「无服务」，每 0.5 秒连一次它的套接字，连上了状态栏换成运营商和信号；锁屏键盘拨紧急号码这时提示「无法拨打 112：没有电话服务」，不会卡住（`shell` 的 `TestTelephonydAfterTheShell`）。`scripts/yocto-check.py` 查：在屏幕上跑 `phone-shell --gui` 的 unit 不能 `After=` telephonyd、smsd、ModemManager、q6voiced、81voltd、rmtfs、tqftpserv、`phone-qcom-*`（`yocto_check_test.py` 的 `ShellUnitModemWaits`，旧的 unit 上失败）。推算（**未验证**）：Shell 约 13 s 起，第一帧约 14–15 s，开机动画后的待机界面约 16 s；黑屏从约 30 秒减到约 8–9 秒（5.85 s 显示驱动接手到第一帧）；电话还是约 35 s 才有（状态栏先是约 20 秒的「无服务」）。关机时 Shell 和 telephonyd 不再按先后停，Shell 停时 telephonyd 可能已经走了，Shell 只是看到「无服务」。
- **改了，第二步**（2026-11-29，**未上真机**）：屏幕不会一直黑，开机不为电话多等。
  - 渲染器没了：渲染器退出时 Shell 再起它一次；以前再起也起不来时，Shell 写 `PHONE-GUI-EXIT` 以后以 0 退出，`Restart=on-failure` 不重启它，屏幕黑到手机重启。现在 Shell 以失败退出，systemd 重启它，它再起一个渲染器（`programs/shellcmd` 的 `TestRendererGoneForGoodFailsTheShell`：假的渲染器握手一次就退出，再起时也退出；旧代码上 Shell 以 0 退出，测试失败）。
  - 不放弃：systemd 默认 10 秒里失败 5 次就不再启动一个服务（`start-limit-hit`；套接字激活的连套接字一起关），要等手机重启。`phone-display` 和它要的服务（keystored、imed、audiod、mediad、pushd、chatsrv、storesrv、smsd；telephonyd 本来就是）改成 `StartLimitIntervalSec=0`。一直失败的 Shell 重启的间隔从 1 秒加到 5 秒（`RestartSteps=3`、`RestartMaxDelaySec=5`，它启动一次要一秒的 CPU）；它要的服务失败 1 秒后重启（原来是默认的 0.1 秒，一起来就失败的会空转）。`scripts/yocto-check.py` 查：屏幕上的 Shell 的 unit 和它 `Wants=` 的层里的服务（套接字换成它的服务）都不放弃、有 `Restart=`、`RestartSec` 至少 1 秒（`yocto_check_test.py` 的 `ScreenUnitsGivenUp`，旧的层上 14 处不对）。
  - smsd 不等 telephonyd：`phone-smsd.service` 去掉 `After=phone-telephonyd.service`。会话、拉黑名单是它自己的，telephonyd 晚了它每 0.5 秒连一次；它没确认的短信 telephonyd 留着，所以关机时两者不按先后停也不丢。第一步以后 Shell 约 13 s 就起，短信应用却要等 smsd 到约 35 s。`phone-display` 现在 `Wants=phone-smsd.service`（不 `After=`）；`yocto-check` 查 Shell 要的服务除了基带自己的都不 `After=` 基带那一串（同一个测试，旧的层上 smsd 不在 Shell 要的服务里）。推算（**未验证**）：smsd 约 12–13 s 起，原来约 35 s。
  - 基带起来以前打电话：telephonyd 在、基带还没有时（开机时 ModemManager 还没起来或还没认出基带），拨号和锁屏拨紧急号码以前屏上是 telephonyd 的英文原话（「紧急呼叫失败：ModemManager has no modem yet」），现在和没有 telephonyd 时一样是「无法拨打 112：没有电话服务」（`shell` 的 `TestDialBeforeTheModem`，旧代码上失败；`svc` 的 `TestTelephonydRefusals` 查这两句和 telephonyd 源码里的一样）。2026-12-05 起 telephonyd 不再拒绝这时拨的紧急号码，等基带来了就拨（§14.26），锁屏上是通话界面「正在呼叫 112…」；「没有电话服务」只剩普通号码和没有 telephonyd 的时候。
  - `phone-qcom-pdc` 开机只问一次（kario-bsp 的补丁，2026-12-05 发布、kario 钉上，**未上真机**）：`pdc-select --tries 1`。四次开机里基带那时一次也没答过归属网络，原来问 10 次、每 2 秒一次，ModemManager 和电话因此晚 18 秒。开机时这张卡的运营商配置照旧不选（原来也是「没事做」）；以后插的卡由 phone-qcom-uim-watch 跑的 pdc-select 照旧问 10 次。kario-bsp 的 `tests/pdc-select-test.py` 多两项，旧脚本、旧 unit 上失败。推算（**未验证**）：ModemManager 约 18 s 起，原来约 35 s；电话早约 18 秒。kario-bsp `f18bc8c`（2026-12-05）起 kario 钉的提交里有它，017 及以前的镜像还是等 18 秒。
- **没改的**：开机时按 SIM 卡选运营商配置（基带没注册时不答归属网络；要从 SIM 卡经 UIM 读 IMSI，那样开机时第一次真的会激活配置、让基带重启，要先在手机上照 §14.6「VoLTE」试过）；第一次开机（和恢复出厂设置以后）Shell 日志里装完应用到读 RTC 之间多 1.3–1.4 秒（再起时 0.01 秒），推测是 `shell/media.go` 的 `openMedia` 第一次放示例照片（解码、缩略图、一张一次 fsync），**未验证**，没改；q6voiced、81voltd 的顺序（不挡画面）；开机标志。
- **在手机上**（2026-11-29 以后构建的镜像）：
  1. `journalctl -b -o short-monotonic | grep -e 'Reached target Basic System' -e 'Started Phone shell' -e PHONE-GUI-READY -e 'Started Phone telephony' -e 'Finished Activate the modem' -e 'Startup finished'`：`Started Phone shell` 应该在 `Basic System` 后一两秒内、在 `Started Phone telephony` 之前；`PHONE-GUI-READY` 约 15 s。把这几行抄下来。
  2. 用秒表或录像：从按电源键到开机动画几秒、到待机界面几秒；状态栏先「无服务」，约 35 s 时换成运营商。黑屏时不要按电源键（会熄屏）。
  3. 基带不答时（模拟）：`mkdir -p /etc/systemd/system/phone-qcom-pdc.service.d && printf '[Service]\nExecStartPre=/bin/sleep 120\n' > /etc/systemd/system/phone-qcom-pdc.service.d/50-test.conf && reboot`。应该：开机动画和待机界面照第 2 步的时间出来，状态栏「无服务」约 2 分半，然后有信号；`systemctl status phone-display` 是 `active (running)`。试完一定删掉：`rm -r /etc/systemd/system/phone-qcom-pdc.service.d && systemctl daemon-reload`。
  4. 不要拨紧急号码；「没有电话服务」的提示由单元测试管。
  5. 不放弃（不在通话中做）：`systemctl show -P StartLimitIntervalSec phone-display phone-keystored phone-smsd`，三行都是 `0`。`for i in 1 2 3 4 5 6 7; do systemctl kill -s KILL phone-keystored; sleep 2; done; sleep 3; systemctl is-active phone-keystored.socket`：`active`（原来几次以后是 `failed`，`start-limit-hit`）；锁屏，用 PIN 解得开。`for i in 1 2 3 4 5 6 7 8; do systemctl kill -s KILL phone-display; sleep 2; done`：屏幕多半黑着，最后一次以后 10 秒内回到待机界面，`systemctl is-active phone-display` 是 `active`，`journalctl -b -u phone-display | grep -c start-limit` 是 `0`。渲染器再起也起不来的路径由单元测试管。
  6. smsd 早起：`journalctl -b -o short-monotonic | grep -e 'Started Phone messages' -e 'Started Phone telephony'`：`Phone messages` 在 `Basic System` 后一两秒、`Phone telephony` 之前。开机动画一过就打开短信，会话列表在。
  7. kario-bsp 打了补丁的镜像：`journalctl -b -u phone-qcom-pdc --no-pager` 里 pdc-select 只有一行结论（`… no home network … nothing to do`，或者选了配置），`systemd-analyze blame | grep phone-qcom-pdc` 约 1 秒以内（原来 18 秒）；第 1 步的 `Started Phone telephony` 约 18–20 s。
  - 记到：本节的数字（改前约 36–37 s，改后多少；第 6、7 步的时间），§14.2「开机画面」那一步。

### 16.14 插着线关机，起来的是整个系统（2026-11-27，报告 008）

- **现象**（实测，报告 008 的 journal）：插着线在电源菜单里点「关机」：打开菜单、电源键松开以后约 4 秒，上一次启动走的是 `systemd-reboot.service`（`Reached target System Reboot`），不是关机；起来的是整个系统（Shell 和画面都起来了），不是关机充电。再打开电源菜单关机，这次走了 `systemd-poweroff.service`；充电器把手机开起来，命令行里有两个 mode：前面 `androidboot.mode=charger`，后面 `androidboot.mode=normal`，生成器取最后一个，又进了整个系统，充电画面一直没出来。用户看到的是「关机要很久」「没有充电画面」。
- **命令行**：ABL 在充电器开机时照样写 `androidboot.mode=charger`（§16.9 那次只看到它一个），这次后面多了一个 `androidboot.mode=normal`；为什么有时多一个**不知道**（ABL 的源码不在手边）。**改了**：生成器只要命令行里有 `androidboot.mode=charger` 就进关机充电，前后有别的 `androidboot.mode=` 都一样；`systemd.unit=` 仍然优先（[28](28-battery.md) §10，`yocto/charger-generator-test.py` 有报告 008 那样的命令行，旧的生成器在它上面失败；**未上真机**）。
- **关机变成重启**：Kario 里没有把关机改成重启的地方（「关机」一项只调 `systemctl poweroff`）；Shell 的 `power: …` 一行只写在 `/run`，看不出选了哪一项。推断（**未验证**）是手指点到了「关机」下面紧挨着的「重启」：6T 上菜单一行约 5 mm 高。**改了**：点屏幕选「关机」「重启」要再确认一次，这一行进 journal（[28](28-battery.md) §7、§10）。下一轮照 §14.10「关机充电」第 8 步取证；要是那时记的是 `power: poweroff`、上一次启动却还是 `systemd-reboot`，就不是点错，要接着查关机的那一段。
- 这几处改动都不在 OnePlus 6T 的板级文件里（`recipes-bsp`、fajita 的机器和内核文件、`phone-fajita*.yml` 都没动）：生成器在 phone-fw，触屏的确认在 Shell。

### 16.15 关机充电时第一次按住不开机（2026-11-28，报告 009）

- **现象**（用户实测，报告 009 §2.5）：插着线关机，进了充电画面；第一次长按电源键不开机，屏幕一直黑；第二次长按才开机。那次启动的 journal 没取。
- **推断**（**未验证**）：充电画面熄屏 5 秒后手机挂起。叫醒它的那一下电源键，恢复以后渲染器才读到；渲染器的 2 秒从读到按下算，屏幕要等松开或按满 2 秒才亮。按住时什么都看不到，用户在「恢复的时间加 2 秒」之前松了手，就成了短按；这时手机醒着，第二次按住的 2 秒算满了。屏幕「一直黑」也可能有面板恢复后没起来的份：渲染器的回答带 `warn`，充电程序以前不看它，照样开背光。
- **改了**（[28](28-battery.md) §10「按住电源键开机」「面板开了却没起来」）：充电程序在 `keys` 里要 `power_down`，phone-paint 一读到按下就报，按住从内核记的按下算（事件的 `CLOCK_MONOTONIC` 时间戳），恢复的时间算在 2 秒里；Shell 不要，它的电源键照旧。一按下就亮屏，提示「继续按住，即可开机」，提示上面的进度条 2 秒填满；没到 2 秒松开不开机，亮 5 秒；亮着时短按（0.5 秒内松开）还是熄屏。阈值还是 2 秒，同 AOSP healthd 关机充电的 `POWER_ON_KEY_TIME`（也从按下算）；关着的 6T 开机要按多久**没量过**。面板开了带 `warn` 时关了再开一次，同 Shell。QEMU 的充电测试（`charger-test.sh`）多了 `hold-down` 一项。单元测试 ✓（Go、Rust），QEMU 上 `hold-down` ✓（2026-11-29），其余 QEMU **未验证**，**未上真机**；下一轮照 §14.10「关机充电」第 9 步取证。充电程序起来后的第一下键起初还是老样子（phone-paint 开始等键时取设置，`keys` 在它等着时才到；d107 的 QEMU 充电测试第二次启动的 `hold-down` 因此失败），而第 9 步插着线关机后的第一次按住正是这一下，2026-11-28 改成读到事件以后才取设置，**未上真机**。
- 这几处改动都不在 OnePlus 6T 的板级文件里（`recipes-bsp`、fajita 的机器和内核文件、`phone-fajita*.yml` 都没动）：改的是 phone-charger、phone-paint 和 QEMU 的充电测试。

### 16.16 一夜掉了 87 %（机主，镜像 008，2026-11-28）：查了什么、和 postmarketOS 比、能做到多少

- **现象**（机主说的）：008 的整机镜像，息屏放一夜，100 % 到 13 %；007 那一夜没电了（bring-up 的唤醒锁，§16.12）。安卓手机一夜掉 5 % 左右。目标：日常镜像一夜掉几个百分点。那一夜没有日志，报告 009 里也没有一夜的测量；下面是读 Kario 的代码、内核和 ModemManager 的源码、比公开的数字得出的，**都没在 6T 上量过**。先照 §14.19 第 2 项量一夜，再照量出来的改。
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
- **可能的大头**（**推断**，表里怎么看在 §14.19 第 2 项）：
  1. **被叫醒得勤，每次又醒 10–15 秒**：Shell 每次醒来至少留 10 秒（`awakeAfterWake`，给唤醒带来的来电、短信、推送），再等下一次 5 秒的例行检查。基带通道能叫醒手机以后（§16.12），ModemManager 1.24 给基带开的每条 QMI 通告都叫醒它：信号每变 5 dB 一次（`NAS Config Signal Info v2` 的 RSSI、LTE、5G 的 delta 都是 5 dB；不支持 v2 的基带用 −100 到 −65 dBm 之间 10 个门限），服务系统和系统信息变了、网络拒绝、数据系统状态（读 `mm-broadband-modem-qmi.c` 的 `mm-1-24` 分支）；移动数据的包经 IPA 也叫醒它（IPA 的中断默认是唤醒源）。下面那份 6T 的修补集说「连着移动数据，基带每几秒叫醒一次手机」。ModemManager 只在 logind 发 `PrepareForSleep` 时才少报（1.24 起的 terse），Kario 的 Shell 自己写 `/sys/power/state`，logind 不知道，这些就一条不少。还有：WCN3990 的 Wi-Fi 固件跑在基带的 DSP 上，经 QMI 和主机说话（`wlanmdsp.mbn`），Wi-Fi 的一部分通告也可能算在基带通道的唤醒里。
     估算：一次唤醒多花约（醒着 115 mA − 睡着 50 mA）× 12 秒 ≈ 0.2 mAh，射频不算在内。每小时 30 次约 6 mAh，一夜约 2 %；每小时 120 次约 7 %；叫醒的间隔短过 12 秒左右，手机就根本睡不下去，一夜就是醒着熄屏的 1 Ah 加上射频一直在连接态，和 008 那一夜对得上。
     改法（**未做**，等量出来；表里基带每小时几十次以上才做）：
     - ModemManager 进 terse 不经 logind：上游 MR 1511（数据承载那部分）加一个让睡眠守护进程进出 terse 的口子（修补集里是 `SIGUSR1`/`SIGUSR2`），Shell 挂起前、亮屏时各发一次。Kario 的 `meta-phone` 本来就给 ModemManager 打补丁（`modemmanager_1.24.%.bbappend`），这是 Kario 自己的活。2026-11-28 做了（黑屏时就进，不等挂起，§16.17，**未上真机**）。
     - 或者 telephonyd 熄屏时经 ModemManager 的 `Modem.Signal.SetupThresholds` 把信号门限放宽（比如 15 dB），亮屏时改回（**推断**：它改的是同一个 `Config Signal Info`，没核对）。
     - Shell 被基带叫醒、又什么都没来时早点睡（比如 3 秒）：要先量出来电、短信从叫醒到 Shell 知道要几秒（§14.19 第 3 项），否则会漏掉睡着时的来电。
  2. **Wi-Fi 每次挂起都断开，醒来重连**：主线 `net/wireless/sysfs.c` 的 `wiphy_suspend`，没有配 WoWLAN（或驱动不肯）时调 `cfg80211_leave_all`，断开连接，挂起到空闲也一样；ath10k 的 SNOC 驱动（WCN3990）只在设备 `device_may_wakeup` 时才肯配 WoW（`ath10k_snoc_hif_suspend`）。固件说支持 WoWLAN 时 ath10k 自己把设备设成能唤醒（`ath10k_wow_init` 的 `device_set_wakeup_capable`），用户空间配了 WoWLAN 的触发条件才打开（`ath10k_wow_op_set_wakeup`）；6T 的固件每次开机都说 `features wowlan`（报告 002 起的开机日志），可没有人配触发条件（iwd 不配，镜像里没有 `iw`），所以 Wi-Fi 一挂起就断（读源码；2026-11-28 以前这里写的「驱动自己从不把设备设成能唤醒」不对）。断开时 ath10k 经 QMI 关 Wi-Fi 固件，回复走基带的通道，挂起自己就被打断了（§16.17）。每次醒来 iwd 都要重新扫描、关联、握手、DHCP；推送走 Wi-Fi 时连接也跟着断、跟着重连（云端网关时还有一次 TLS 握手）；睡着时 Wi-Fi 上什么都收不到。估算：一次重连 2–5 秒，0.2–0.5 mAh，一夜 40 次 10–20 mAh，不到 1 %；大的是功能上的：Wi-Fi 上的推送要等醒来、重连完才到。表里 `wlan0` 的 `down over a suspend` 证实这一条。安卓靠 WoWLAN 一直连着；postmarketOS 那位 6T 用户是睡前关掉 Wi-Fi（它不关就常常叫醒手机）。改法：内核的活（下面）；或者睡着时关 Wi-Fi（推送改走移动数据），先不做。2026-11-29：不要内核的活，Shell 挂起前自己经 nl80211 配 WoWLAN（`disconnect`），睡着时连着（§16.17，**未上真机**）。
  3. **SoC 睡不到底**（内核的活）：主线 sdm845 挂起到空闲时 `qcom_stats` 的 `aosd`、`cxsd` 一直是 0：引导程序在 RPMh 上留下的总线投票（`ALC`、`SH4`）没人撤，AOSS 不肯给 SoC 断电；PMIC 仲裁器（电源键、RTC、充电器）的中断不经 PDC，深睡时晚几分钟才到；UFS、显示、相机的 CCI 在挂起时还留着时钟或 CX 的投票。Kario 的内核和 postmarketOS 用的是同一棵 sdm845-mainline，一样。这时一夜的底：50 mA × 8 小时 = 400 mAh，约 15 %（按 2735 mAh）。表里 `SoC low-power modes` 一节 `aosd`、`cxsd` 是 0 % 就是这一条。
  4. **相机的对焦马达一直上着电**：sdm845-mainline 里的 `lc898217xc` 驱动让两个对焦马达的电源（`main_cam_vaf`、`sub_cam_vaf`，2.8 V）一直开着，修补集量的是挂起时多约 30 mA。2026-11-29 查了 Kario 的内核（标签 `sdm845-7.1-rc1-r0`，读源码）：设备树里有这两个节点（`actuator@72`、`actuator@74`），Nura 的配置把驱动编成模块，所以 Kario 的镜像一直会探测它；这一版的驱动有运行时电源管理，探测完 1 秒后断电，只在有人打开它的子设备时上电，也就是 phone-camerad 开着后置摄像头时（§14.35）。修补集说的一直开着，**推断**是没有这一层的那一版，没在手机上核对：表里 `Regulators on at the last suspend` 没有 `cam_vaf` 就是对的；有的话看是谁开着子设备（`fuser -v /dev/v4l-subdev*`）。
  5. **ModemManager 崩溃重启**（报告 009 §1，008-trial 上 `core-dump` 重启到 7 次）：每次重启重新探测基带、重新开通告，CPU 和 QMI 都忙。009 上没复现。§14.19 第 2 项数 `NRestarts`，表里 `Services by CPU time` 看 ModemManager。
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
  - Wi-Fi 的 WoWLAN：固件说支持（`features wowlan`），驱动在这时自己把设备设成能唤醒（上面第 2 条），缺的是用户空间配 WoWLAN 的触发条件（`iw phy phy0 wowlan enable …`，或者 Kario 自己经 nl80211 配），6T 上 SNOC 的 WoW 挂起好不好用**未上真机**（§14.28 第 5 步）。没有这个就只能睡着时断 Wi-Fi。2026-11-29 Shell 自己配了（§16.17），§14.28 第 3、5 步量；组密钥的续订（GTK rekey offload）ath10k 没有，要的话是这里的内核补丁（§16.17「没做」）。
  - 蓝牙：修补集 22 的 2 个补丁（挂起时不断连接的模块参数、关掉 WCN3990 的调试日志），用户真连着蓝牙设备过夜时才值得。
  - 触摸屏双击唤醒（[LKML](https://lists.openwall.net/linux-kernel/2026/11/22/280) 的 3 个补丁）和省电无关，记在这里：不带第 2 个补丁就加 `wakeup-source`，每次挂起几秒就醒。
- **报告 017b 的一夜**（2026-12-07 晚到 12-08 早，img-017b，Honor；**没插 SIM 卡**，Wi-Fi 开着；附件 `standby-20261208-012155.zip`、`power-night.jsonl`、`standby-night.txt`、`bugreport-017b.zip`。下面的数是 2026-12-08 改过的读法读这份日志得出的，[28](28-battery.md) §5.2）：
  - **数**：12.0 小时，11.6 小时用电池，挂起 96 %（用电池时 98 %），53 次挂起、0 次失败，每次挂起中位 14.9 分钟；88 % 到 77 %，398 mAh，平均 34.2 mA，每小时 1.29 %、一天 31 %（电量计的满电 2407 mAh，报告 009 时是 2735 mAh）。按状态：**挂起时 33.3 mA，380 mAh，占这一夜的 95 %**；醒着熄屏 13.5 分钟，71 mA，16 mAh；亮屏 43 秒，2 mAh。所以电差不多都花在挂起时的底上，唤醒再少也只省得下那 16 mAh（4 %）。
  - **附件已经说明的**：
    1. **SoC 一次也没睡到底**：`qcom_stats` 的 `aosd`、`cxsd` 开机以来 24.1 小时、99 次挂起都是 `Count: 0`：AOSS 睡眠（晶振关、DDR 自刷新）和 CX 塌缩一次都没进过。
    2. **CPU 这边到了底**：每个 CPU 每次挂起进它最深的空闲状态一次（8 个 CPU 的 `s2idle/usage` 都是 99，等于挂起的次数；这一夜 `cpu-sleep-0-0`、`cpu-sleep-1-0` 各 212 次、53 次挂起，4 个 CPU 各一次），挂起中没有 CPU 被叫醒过；簇的电源域断了电（`power-domain-cluster`），apps RSC 交出了睡眠组的投票。差的在 SoC 层面：AOSS 收到的票里有人要晶振、CX 或 DDR。报告里以前的「s2idle 0 %」是读法错了：`s2idle/time` 记在 sched_clock 上，所有 CPU 都挂起到空闲时内核让它停着（`tick_freeze`），99 次一共只记了 0.08–0.15 秒；2026-12-08 起打的是进了几次（[28](28-battery.md) §5.2）。
    3. **子系统**：CDSP、SLPI 一直睡着（100 %）；基带没有 SIM 卡也 98 % 睡着（一夜进睡眠 19002 次，约 2 秒一次，**推断**是没卡时找网的周期）。**ADSP 一直醒着**：`adsp` 的 `Count: 15`，最后一次醒来在常开计数器的 17.6 秒（这个计数器从上电数起，含引导程序的几秒，约是内核的 11–12 秒），之后 24 小时没再睡过（`Last Entered At` 早于 `Last Exited At`：读的时候它醒着）。一个子系统醒着，它对 CX、MX 和晶振的票就都在，SoC 就进不了 CX 塌缩和 AOSS 睡眠。
    4. **那几秒内核在起声卡**：11.1 秒 WCD9340 编解码器，11.2 秒耳机插孔（`OnePlus 6T Headset Jack`：编解码器的 MBHC 检测耳机插拔，要它的主时钟一直走，设备树里是 PMIC 晶振的缓冲 `ln_bb_clk2`，**推断**），11.6 秒 ADSP 上 SLIMbus 的控制器 `qcom,slim-ngd-ctrl 171c0000.slim-ngd: QMI wait timeout`（13.2、14.5 秒又握了两次手）。Shell 和 phone-audiod 约 13 秒才起来，audiod 3 秒没声音就关声卡（[28](28-battery.md) §3 的表）。所以让 ADSP 醒着的**推断**是内核这边的声卡：SLIMbus 控制器运行时挂起时要经 QMI 告诉 ADSP 可以歇了，QMI 那时没起来；或者 MBHC 让编解码器一直要时钟。不是 Kario 在放音。
    5. **内核日志里还有**：`gcc-sdm845 100000.clock-controller: sync_state() pending due to 506a000.gmu`，`sdm845-gpucc` 也一样：GMU 的节点没有驱动绑定（adreno 驱动自己用它），这两个时钟控制器的 `sync_state` 永远不来；命令行里没有修补集说的 `fw_devlink.sync_state=timeout`。挂起时它们的 GDSC 照样断电（`pm_genpd` 里 mdss、usb30_prim、ufs_phy、各个 tbu 的 `S0` 每次挂起都进了，53 次），所以**推断**不是挂起时的底的原因；7.1 里没来的 `sync_state` 还留着什么，要读 kario-bsp 的源码。
    6. **每小时 4.4 次唤醒，闹钟是谁设的**：RTC 的 3.1 次全是 Shell 15 分钟的维护唤醒（每个挂起那一行的 `until` 都是例行检查后 15 分钟；`alarmtimer.0.auto` 叫醒 0 次，别的程序没设闹钟）；Wi-Fi 的 0.9 次是 `WLAN_CE_2`，那 11 次挂起后 `wlan0` 都断了（接入点约每小时换组密钥，睡着的手机答不上被踢下线，WoWLAN 的 `disconnect` 叫醒它重连，§16.17）；按键 0.2 次（测试的人）、充电器 0.2 次、基带 0.1 次。每次醒中位 14.2 秒（醒来留 10 秒，再等例行检查 5 秒的格）。这 4 % 醒着的时间一共 16 mAh；Wi-Fi 每小时约 1000 次中断都在醒着的那几秒里（挂起中没有 CPU 被叫醒，第 2 条）。
    7. **Shell 熄屏时的 16265 个事件（每小时 1365 个）不是真的**：按电源键叫醒的两次，主循环先记了亮屏那一行，挂起的 goroutine 后记醒来那一行，照抄挂起时的计数（6925，亮屏那一行是 6926）和「屏幕关着」；读法把计数少了 1 当成 Shell 重新起来，把 6925 和 8062 又加了一遍。真的是 1276 个，每小时 107 个：一次 14 秒的唤醒 15–22 个（三圈例行检查和它们带出的事），插着电脑那一小时 466 个。同一个错让电源键叫醒的 2 次不算唤醒（51 对 53），亮屏的时间少算（0.2 秒对用电池时的 43 秒）。两边都改了（[28](28-battery.md) §5.1、§5.2；`TestPowerLogKeyWakeAfterTheResume`、`TestStandbyKeyWakeOldShell`，旧代码都失败）；2026-12-08 起 Shell 还按事件跑的函数数（[28](28-battery.md) §3），下一夜说得出是谁的。
    8. **挂起前一刻开着的**：稳压器 17 个、运行时醒着的设备 11 个（UFS、USB、显示和 DSI、两个串口、电量计的 I2C）。这是挂起前读的，设备挂起时还会放手；从 `pm_genpd` 看，显示、USB、UFS 的 GDSC 每次挂起都断了电，GPU 的一直断着。相机对焦马达的 `cam_vaf` 不在里面（「可能的大头」第 4 条读源码说的对）。
  - **附件说明不了的**：AOSS 上到底是谁的票让晶振、CX 或 DDR 开着（Linux 只看得到 `qcom_stats` 的结果；要看 apps RSC 挂起前写进睡眠组的命令，§14.19 第 2 项第 10 步）；每一路电源轨的电流（6T 没有电源轨的电流计，电量计只有总的；稳压器只读得到开关、电压和谁要着，第 6 步）；ADSP 醒着和 `ALC` 那一票各占多少；挂起期间哪些时钟还开着；这一夜 Shell 自己的日志（问题报告里的 journal 是之后那次开机的）；有 SIM 卡时基带的份。
  - **和公开的数比**：上表新加的一行：Michael Auer（[patchew v2](https://patchew.org/linux/20261120122152.198114-1-mick@yoxcu.de/)，2026-11-20）在一加 6 上查到引导程序在 `ALC` 这个 BCM 上留了票，没有一个 interconnect 节点对着它，Linux 从来不撤，「DDR 进不了睡眠，SoC 挂起时进不了 CX 塌缩和 AOSS 睡眠，qcom_stats 的 cxsd、aosd 一直是 0」；撤了以后一夜平均约 27 mA。Kario 的 6T 内核是同一个 `sdm845-7.1-rc1` 标签，没有这个补丁，017b 的 0 和它说的一样，33 mA 也在它的「之前」（43.7 mA）和「之后」（27–35.6 mA）之间。高通自己查睡眠电流的第一步也是看 AOSD 的次数（[Debug high sleep current](https://docs.qualcomm.com/bundle/publicresource/topics/80-70018-30/debug.html)，QCS6490）。安卓：上表的 10–25 mA；同一个问题单估计安卓的内核 10–15 mA（[sdm845/linux #9](https://codeberg.org/sdm845/linux/issues/9)）。
  - **能做到多少**（**估计**，按 2407 mAh）：今天 34 mA，一天 31 %；`ALC` 修好（Auer 的 27 mA）一天约 27 %；再让 ADSP 睡下、加上修补集的其余几项，到上面「能做到多少」表的 15–20 mA，一天 15–20 %。这一夜 Kario 的用户空间能省的只有醒着的 16 mAh。
  - **下一步**：内核（kario-bsp，机主定，`.verify/owner-questions.md`）：Auer 的 `ALC` 补丁先 `fastboot boot` 试（§5），不直接刷：2026-12-11 起 kario-bsp 的 `linux-sdm845-alctest` 是这个测试内核（v2 原样，刷的内核不变），018 和它的测试启动镜像一起发；ADSP 为什么醒着，等 018 量了第 6–8 步再定。测试的人（018，插 SIM 卡）：§14.19 第 2 项「镜像 018 起」的第 6–11 步（第 11 步是同样的一夜换测试内核），**未上真机**。
- **实测**（照 §14.19 第 2 项填）：

  | 日期、镜像 | 小时 | 掉了 | 挂起占比 | 挂起时 mA | 醒着熄屏 mA | 基带叫醒 / 小时 | Wi-Fi 每次挂起都断 | SoC `aosd` |
  |---|---|---|---|---|---|---|---|---|
  | 2026-12-07/08，017b（没插 SIM 卡，Wi-Fi 开着） | 12.0（用电池 11.6） | 88 → 77 %，398 mAh，34.2 mA | 96 %（用电池时 98 %） | 33.3 | 71（13.5 分钟） | 0.1 | 不：53 次里 11 次（接入点换组密钥） | 0（`cxsd` 0，ADSP 一直醒着） |

### 16.17 熄屏时像死了：挂起循环（机主的现场报告，009-trial，2026-11-28）

- **现象**（`gaps/crash-report.md`）：熄屏放着，触摸没反应，看着像死机；按电源键（或插线）就回来了。不是崩溃：没有 panic、看门狗、OOM，Shell 也没卡住。日志里一个小时（UTC 09:11–10:05）Shell 每 15 秒试一次挂起，一次都没睡成，取消的有三种，交替出现：`sleep: suspend aborted by a wake-up event` 不带唤醒源（内核日志里没有 `PM: suspend entry`）；带 `4080000.remoteproc:glink-edge.IPCRTR.-1.-1`、和 `PM: suspend entry` 同一秒；带它、`suspend entry` 4 秒后 `Some devices failed to suspend, or early wake event detected`。其间 `ath10k_snoc 18800000.wifi: failed to install key for vdev 0 peer …: -110` 一再出现。
- **原因**（读 Shell、主线内核（`qcom_glink_native.c`、cfg80211、mac80211、ath10k）和 ModemManager 1.24.2 的源码，对着报告的日志推出来的，**未在真机上核对**）：
  1. **Shell 不退避**：挂起被取消（`pm.ErrAborted`）以后 Shell 照醒来那样留 10 秒（`awakeAfterWake`），下一次 5 秒的例行检查又试，所以每 15 秒一次，每次都写几行日志。那一个小时手机一直醒着、熄着屏；熄屏时触摸不亮屏是本来的设计（只有按键亮屏），电源键一直有用。
  2. **基带通道上的每条消息都是唤醒事件**：通道能唤醒以后（§16.12），`qcom_glink_native.c` 收完一条消息就 `pm_wakeup_ws_event(…, 0, true)`（硬的唤醒事件，取消正在进行的挂起），连 AP 自己发的请求的回复也算。挂起要几秒（冻结进程、挂起设备），这几秒里 ModemManager 开着的通告（§16.16 第 1 条）来一条，这次就白试了。
  3. **Wi-Fi 挂起时自己取消挂起**（多半是 4 秒那一种）：没人配 WoWLAN 的触发条件（§16.16 第 2 条），`wiphy_suspend` 调 `cfg80211_leave_all` 断开连接，删掉密钥（`ath10k_install_key` 等固件的 `install_key_done` 最多 3 秒，等不到就是 `-110`）；接着 mac80211 停掉设备（`ath10k_stop` → `ath10k_snoc_wlan_disable` → `ath10k_qmi_wlan_disable`：经 QMI 请基带 DSP 上的 Wi-Fi 固件服务 WLFW 关掉），回复走基带的通道（IPCRTR），是硬的唤醒事件，设备挂起这一步就失败了。3 秒的等待加上其余的，正好是 `suspend entry` 后 4 秒。这一条对的话，Wi-Fi 开着（连没连上都一样：iwd 开着网卡）每次挂起都会自己取消，基带再安静也没用。2026-11-29 起 Shell 配 WoWLAN，挂起时不断开、不停网卡，这一条应该没了（下面「Wi-Fi：睡着时连着」）。
  4. **不带唤醒源的那些**：Shell 先读 `wakeup_count`，安排好（RTC、电量日志的一行，最多 2 秒）再写回；其间来了唤醒事件，写回被拒（`EINVAL`），根本没进挂起，所以内核日志里没有 `suspend entry`。`hal/pm` 以前只说被取消了，不知道是谁。
  5. **`install key -110`**：是驱动在等固件。`ath10k_set_key` → `ath10k_install_key` 发了 WMI 的命令，3 秒等不到固件回答就是 `-ETIMEDOUT`，装密钥（连上时）和删密钥（断开时）都走这里；iwd 和 mac80211 只是让它装、删（连接、断开），不是它们的错。报告里的这些和挂起循环一起出现，就是第 3 条每次断开时删一个快拆掉的对端的密钥。内核在这条路上没有分频段的代码，和 5 GHz 有没有关系**不知道**（报告说和 §14.25 的「密码不对」同源，没有证据：那个是 Shell 读错了 iwd 的 `Failed`，已经改了；连上时固件不确认装好密钥，四次握手会超时，iwd 也回 `Failed`：§14.25 第 1、3 步前后各数一次 `journalctl -b -k | grep -c 'failed to install key'`，2.4 GHz 那步没涨、5 GHz 那步涨了才和频段有关）。它自己不叫醒手机：是内核里的超时，没有中断；它让每次挂起多等 3 秒，取消挂起的是第 3 条的 QMI 回复。和报告 009 pstore 里的 `Error in receiving vdev delete response: -110` 是一类（固件没按时回 WMI）。挂起这一路的：2026-11-29 起配了 WoWLAN，挂起时不断开、不删密钥，应该不再出现（下面）；连上时装密钥的那些照旧，要改得在固件或驱动里（kario-bsp），先数。
  6. **其他可能**（Wi-Fi 关着还是常被基带取消时看）：不是 ModemManager 的 QRTR 消息，基带自己发起的：rmtfs（基带读写它的文件系统）、tqftpserv、pd-mapper、QRTR 名字服务的上下线通告；Kario 这边让它们安静不了，要先量出是哪个。移动数据的包经 IPA 叫醒手机（IPA 自己的中断，不是 IPCRTR），不在这次报告里。
- **改了**（单元测试 ✓，旧代码失败的写在下面；报告 011 的镜像（`bd0a31d`）带着这些，日志里顺带有 4 次挂起（§14.28、§16.19），§14.28 的测量没做，**未验证**）：
  - **Shell 退避**（`shell/sleep.go`）：前 3 次照旧（醒 10 秒再试，被一下事件取消的那种，马上再试就睡成了），接连取消 3 次以后隔 30 秒、1 分钟、2 分钟，再往后 2 分钟一次（`abortsQuick`、`abortsRetryMax`）；睡成一次、或者亮屏，就重新算。退避时醒着的原因是 `suspends called off`（电量日志里和 `suspend failed` 分得开）。这一串里每个唤醒源只在第一次记一行 `sleep: suspend aborted by a wake-up event (…)`，第 3 次记一行 `sleep: 3 suspends in a row aborted; trying again in 30s, then less often (every 2m0s at most) while they go on`，退避时不再每次记 `sleep: mem until …`；这一串结束时记一行总数：`sleep: 7 suspends in a row aborted over 7m50s (4080000.remoteproc:glink-edge.IPCRTR.-1.-1: 5; no source named: 2)`。电源键不受影响：不在挂起里的手机醒着，按键马上亮屏；挂起中的手机由按键的唤醒中断叫醒，和以前一样。2 分钟的上限：基带取消的那种过一会儿就可能睡成，隔得太久就白醒着；Wi-Fi 取消的那种 2 分钟一次，一次醒约 15 秒，半小时约 20 次，比以前的约 120 次少得多。单元测试 `TestAbortedSuspendsBackOff`（旧代码上每 10 秒一次、每次都记一行，失败）。
  - **说出是谁取消的**（`hal/pm`）：读 `wakeup_count` 时记下每个唤醒源的事件数，写回被拒时报事件数涨了的（`pm.Aborted` 带 `Sources`，`errors.Is(err, pm.ErrAborted)` 照旧）；没读过就照旧不带。`TestWokenByNamesTheWakeUpSources` 加了这一种（旧代码只说被取消，失败）。
  - **熄屏时基带安静**（`telephonyd`、`meta-phone` 的 ModemManager）：
    - Shell 熄屏、亮屏，telephonyd 连上（重启）时发 `screen.set {"on": …}`（`svc.TelScreenSet`），一次一个，不挡主循环。
    - telephonyd：屏幕熄着、又没有没结束的通话时让基带安静（`Modem::set_quiet`），否则不安静；没听到过 `screen.set` 就不动基带。来电时退出，挂断以后屏幕还熄着就再进。`test_quiet` 测这些。
    - 对 ModemManager（`mm.cpp`）：安静是给 ModemManager 的进程发 `SIGUSR1`（进 terse），不安静是 `SIGUSR2`（同步：重新开通告，读 SIM、信号、数据连接）。基带 `enabled` 以后才发（ModemManager 的 terse 那一步要它，早了就失败）；ModemManager 重启、基带对象重建以后再发一次。进程号经 D-Bus 的 `GetConnectionUnixProcessID` 问。发之前读 `/proc/<pid>/status` 的 `SigCgt`，两个信号都接才发：没打补丁的 ModemManager 收到 `SIGUSR1` 会被杀掉（默认动作）；不接就记一行 `ModemManager (process N) does not take SIGUSR1 and SIGUSR2 (…)`，以后不发。`mm_test.py` 的 `quiet_screen_off`、`quiet_across_a_modemmanager_restart`、`quiet_needs_the_patch` 用 `mock_mm.py`（接两个信号，`--no-terse` 时不接）测这些。
    - ModemManager 1.24 的补丁：0007、0008 是上游 MR [!1511](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/merge_requests/1511)（作者在一加 6 上做的，没合并），terse 时也关掉数据连接的 WDS 事件报告；0009 是 Kario 自己的：`SIGUSR1` 让每个基带进 terse，`SIGUSR2` 同步，要 systemd 的 PACKAGECONFIG 带来的挂起、恢复支持（`WITH_SUSPEND_RESUME`）。没用上游 logind 那条路上的 `mm_base_manager_cleanup`：它把管理对象的授权永远取消了，以后 `InhibitDevice` 这些都失败（phone-qcom-uim-watch 要用它，§14.26）。三个补丁在 1.24.2 上打得上、没有偏差，在 Debian trixie 的容器里（libqmi 1.36）编译通过；没有基带时起来，收到两个信号各记一行、不退出。报告 011 的镜像带着它们（连同 0001–0006、0010–0012），开机以后 ModemManager 没崩、没重启；那份日志里没有 ModemManager 自己的行，进没进 terse 看不出来（§14.28）。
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
- **Wi-Fi：睡着时连着**（2026-11-29，挂起退避改完以后读出来的：Wi-Fi 开着时挂起还是全被取消，半小时约 20 次；单元测试 ✓，旧代码失败；报告 011 的镜像带着，开机日志里有配 WoWLAN 那一行，Wi-Fi 连着时睡成了 3 次、没见 `wlan0` 断开；§14.28 的测量没做，**未验证**）：
  - **查了什么**（读 sdm845-mainline `sdm845-7.1-rc1-r0` 的 ath10k（`wow.c`、`snoc.c`、`mac.c`）、cfg80211（`sysfs.c`）、mac80211（`pm.c`），iwd 和 ell 的源码，**推断**）：
    - **没配 WoWLAN**：就是上面第 3 条，Wi-Fi 开着睡不成的原因。配了以后 `wiphy_suspend` 不调 `cfg80211_leave_all`，mac80211 不停网卡（没有 `drv_stop`，也就没有经 QMI 关固件那一步），ath10k 走 `ath10k_wow_op_suspend`：清掉旧的唤醒事件、按触发条件设新的、发 `WMI_WOW_ENABLE` 等固件说暂停好了（最多 3 秒），再 `ath10k_snoc_hif_suspend`（`enable_irq_wake` 开 CE 2 的中断）。哪一步失败都回 1，cfg80211 退回断开那条路，和以前一样（多等最多 3 秒）。
    - **ath10k_snoc 的唤醒中断**：不配 WoWLAN 时 Wi-Fi 的中断挂起时都关着，从来不叫醒手机，取消挂起的是 QMI 回复（IPCRTR 的唤醒源）。配了以后只有 CE 2（`/proc/interrupts` 里的 `WLAN_CE_2`，WMI 事件走它）能叫醒，固件在 WoW 里只为配了的事件发：`disconnect` 是被踢（deauth）、断开（disassoc）、信标丢失（BMISS）、接入点宣布换信道（CSA）。
    - **信标、组播、广播**：WoW 里固件自己收信标（看 TIM），没配包匹配就丢掉别的包，都不叫醒手机；醒着熄屏那 10 来秒里照常到主机，不是唤醒事件。
    - **iwd、networkd 的定时器**：iwd 的定时器（ell 的 `l_timeout`）是 `CLOCK_MONOTONIC` 的 timerfd，不叫醒挂起的手机，挂起的时间也不算；Wi-Fi 的地址是 iwd 自己 DHCP 的（`main.conf` 的 `EnableNetworkConfiguration=true`），systemd-networkd 不管 Wi-Fi（`05-kario-wlan.network`）。iwd 连着时没有周期扫描（信号弱了的漫游靠固件报 CQM，WoW 里不叫醒）。代价见「没做」第 3 条。
    - **Kario 的定时器**：Go 的定时器按单调时钟，挂起时停着；定时叫醒手机的只有 Shell 的 RTC 闹钟（§16.16），推送的心跳按它自己的时间表，不因为醒了就发。配了 WoWLAN 以后醒来不用重新扫描、握手、DHCP、建推送连接，射频反而少干活。没有要改的。
    - **`install key -110`**：第 5 条。挂起时不断开，就不删密钥，挂起这一路的 `-110` 应该没了；连上时装密钥的 `-110` 是固件不回答，和 WoWLAN 无关，照旧数（§14.25、§14.28）。
    - **GTK rekey offload**：ath10k 没有（不实现 mac80211 的 `set_rekey_data`；`wiphy_wowlan_support` 只有 `DISCONNECT`、`MAGIC_PKT`，加上包匹配和固件有 NLO 时的 net detect）。iwd 连上后会把 KEK、KCK 经 `NL80211_CMD_SET_REKEY_OFFLOAD` 交给支持的驱动，ath10k 用不上。睡着时接入点换组密钥，手机答不上，接入点重试几次以后把它踢下线，`disconnect` 叫醒它，iwd 重连。多久一次看路由器的设置（几分钟到一天都有）。
  - **改了**（`shell/wifisleep.go`，挂起那几行在 `shell/sleep.go`；醒来那一行的中断名在 `hal/pm`）：
    - Shell 开机时（`setupSleep`）和每次挂起前（读 `wakeup_count` 以前）经 nl80211 看每块网卡：`GET_WIPHY`（分段的 dump，支持哪些触发条件在其中一段里）、`GET_WOWLAN`、`GET_INTERFACE`、`GET_POWER_SAVE`。用的是 Shell 自己的 generic netlink（`shell/nl80211.go`），不要 `iw`；几个来回，毫秒级，每个回答最多等 2 秒。驱动重载、网卡重新注册以后配置就没了，下一次挂起前又配上。
    - 支持 WoWLAN、不是热点：触发条件设成 `disconnect`，网卡能自己续组密钥的（报 `GTK_REKEY_SUPPORTED`）再加 `GTK rekey failure`；魔术包从不设（网络上谁都能用它叫醒手机）；和现在的不一样才 `SET_WOWLAN`，别人设的魔术包也去掉。ath10k 收到以后把设备设成能唤醒（`device_set_wakeup_enable`，`/sys/class/ieee80211/phy0/device/power/wakeup` 变成 `enabled`）。
    - 是热点（网卡上有 AP 接口）：去掉触发条件，挂起照旧停热点。热点开着时手机照样挂起，是另一个问题，没改。
    - station 接口的节能模式关着就打开（`SET_POWER_SAVE`），记一行 `sleep: Wi-Fi power save was off on wlan0; turned on`。内核默认开（Nura 的配置 `CONFIG_CFG80211_DEFAULT_PS=y`），iwd 只对它 quirk 列表（`[DriverQuirks] PowerSaveDisable`）里的驱动关，Kario 的 `main.conf` 没有：这是保险。报告 011 上它开机时就读到关着，以后每次挂起前又是关着、又打开一次（§16.19）：是谁关的、Shell 读得对不对**未查**（2026-11-30 起熄屏时也打开，又见关着时日志说是不是同一个接口，§14.59 第 1 步）。
    - `/run/phone/wowlan-off` 在时一个都不设（设着的去掉），手机和以前一样，在同一个镜像上比（§14.28 第 5 步）；`/run` 下的，重启就没了。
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
       - 地址的 `valid_lft` 是 iwd 按租期写的，续租时重写；内核按 jiffies 老化（`net/ipv4/devinet.c` 的 `check_lifetime`、`set_ifa_lifetime`），挂起时也停。所以一夜以后单看 `valid_lft` 看不出来，要和路由器的客户端列表比（§14.28 第 7 步）。
       - 现在：醒来时租约写了以后的时间（算上睡着的）过了 T1、醒着的还没到（iwd 自己没续），Shell 让 iwd 断开、重新连上同一个网络。要上游改的：ell 的 DHCP 定时器用 `CLOCK_BOOTTIME`（没做，那样也只在醒着时续，不叫醒手机）。
    4. **ARP、NS offload**：ath10k 没有。睡着时路由器的 ARP 请求（广播）手机答不上；只在第 1 条做了以后才有影响（路由器的 ARP 过期了，推送的包就到不了手机）。单播的 ARP 探测可以一起配进第 1 条的包匹配。
  - **kario-bsp**：这一部分不要补丁：WCN3990 的固件报 `wowlan`（开机日志），`ath10k_wow_init` 自己把设备设成能唤醒，GIC 的中断能把 CPU 从挂起到空闲里叫醒。以后 SoC 能深睡（§16.16 第 3 条，AOSS、CX 塌缩）时，Wi-Fi 的中断不经 PDC，深睡里可能叫不醒（和 SPMI 那条一样），到时候第 6 步再做一遍。GTK offload（「没做」第 2 条）是唯一要内核补丁的。
  - **看量出来的定下一步**（§14.28 第 3、5、6 步和一夜的 §14.19 第 2 项）：

    | 量出来 | 说明 | 下一步 |
    |---|---|---|
    | 甲睡成、`wlan0 down` 0、`wow failed` 0 | WoWLAN 好用 | 看下面 Wi-Fi 叫醒的次数；做「没做」第 1 条 |
    | 甲 `wow failed` 不是 0、`wlan0 down` 和挂起次数差不多 | 固件不肯进 WoW，驱动退回断开 | 内核日志那几行交上来，查驱动、固件（kario-bsp）；或者睡着时关 Wi-Fi（Shell 的活，**未实现**） |
    | `wow wakeup failed` 或 `firmware crashed` 不是 0 | 醒来时固件不答，驱动重启 Wi-Fi | `touch /run/phone/wowlan-off` 先用着，内核日志交上来（kario-bsp） |
    | Wi-Fi 叫醒一小时多于 4 次 | 断线叫醒得勤：接入点频繁换组密钥，或者信号弱、信标丢 | 看 iwd 每次是不是重连；是组密钥就做「没做」第 2 条 |
    | 第 6 步关路由器没叫醒 | `disconnect` 没起作用 | 内核日志交上来；推送照旧在维护唤醒时补上 |

- **自测**：没加。模拟的挂起不会被取消，模拟的基带安不安静只在它里面，屏幕上看不出来；单元测试和 `mm-selftest` 测这些。Wi-Fi 的 WoWLAN 也没有：QEMU 不挂起（没有能叫醒它的键，Shell 用模拟的挂起，不碰 Wi-Fi），开发机的网卡 Shell 不去配；单元测试测这些。
- **实测**（照 §14.28 填，还没有；报告 011 顺带的 4 次挂起不是这种测量，在 §16.19）：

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
- **SIM 卡**：两次开机都不用重启服务，`Modem/0` 直接 `connected`、LTE、中国移动、`packet attached`（008 的内测镜像上插卡没信号、要手工重启 phone-qcom-uim 和 ModemManager，在报告 009 §1，§14.26）。011 的开机日志里 uim-select 开了会话，phone-qcom-uim-watch 记 `uim-select: the primary provisioning session is open on slot 1`；pdc-select 还是 `the modem reports no home network of a SIM on qrtr://0: nothing to do`（§14.21）。两次都没见 ModemManager 崩溃、重启（§14.20）。开着机插拔卡、两张卡没试（§14.26）。
- **电话**（009）：听筒打了两通，第一通就有声音（§14.20）；电源键挂断、按住屏幕打开触摸 10 秒都对（§14.23）；免提没有外放（§14.27）。
- **IMS**：009、011 都是 `IMS (VoLTE) registration: registered`；通话走没走 VoLTE 没看（§14.21）。
- **触摸屏、键盘**（§14.17）：009 用九宫格给闹钟设时间，文字框里横拖光标跟着手指；九宫格上找不到 `@`（2026-11-28 改了），验证码框没看到。011 用全键盘输邮箱、数字键盘输验证码，在页面上右滑返回。
- **提醒滑块、闹钟**（009，§14.18）：滑块在静音时闹钟照样响；短按电源键稍后提醒，长按出电源菜单。
- **关机充电**（009）：插着线关机进了充电画面；第一次长按不开机，第二次才开（§16.15）。
- **GPU**（009）：测试、GPU 两套镜像都 `composing with FD630`，`a630_sqe.fw` 5.6 秒加载好；`$W perf` 六轮都没过（§8.1）。
- **Wi-Fi**（§14.25）：009 报告说两个频段都连上，5 GHz 那次 Shell 误报「密码不对」（已改；连上的 `AX6000` 在 011 里是 2.4 GHz 的网络）。011 连 5 GHz 次次是 802.11 认证超时（`authentication … timed out`，iwd 的 `connect-timeout`），Shell 说「连接失败，请再试一次」，不再说密码不对；同一台路由器不是 5 GHz 的那个网络连上了。认证超时最可能是 WCN3990 报的 160 MHz（芯片没有），kario-bsp 的补丁（2026-11-30 起在钉的提交里）清掉它；Shell 现在设 Wi-Fi 的国家、说是哪一步，facts 有 `== wifi`（§14.25 最后，**未上真机**）。
- **挂起**（011，顺带的，§14.28）：熄屏以后 4 次：1 次被基带的通道（IPCRTR）取消，3 次睡成，21 秒、27 秒、1 分 49 秒，叫醒的是插线和移动数据（IPA）。Wi-Fi 一直连着。每次挂起前 Shell 都记 `sleep: Wi-Fi power save was off on wlan0; turned on`：节能模式每次都又关了，谁关的**未查**（§16.17）。推送的连接在一次醒来后断了，2 秒后重连。
- **时钟**（011）：刷机后第一次开机，时钟停在 2026-03-13 约 10 分钟，到 USB 控制台的 `dbg0` 有了载波 timesyncd 才去对时（§14.10「时钟」，原因是**推断**）。这段时间登录验证码、XTRA、BeaconDB 都因为证书「还没生效」失败；推送那时已经连上了。
- **云端**：009 的内测镜像那时连不上云主机（443、8790 都超时），账号这些没测。011：推送 `connected=true`；验证码邮件发到了真的邮箱，第一次登录得 403，第二次登录成功；通讯录同步（空的）；防盗锁 `armed`（§14.15）；商店装、卸载了一个示例应用（打开那一步日志里没有）；Shell 起了浏览器的网页进程，页面怎样没记（§14.29）。
- **相机**（011）：mediad 列出前 imx371、后 imx519 和 imx376（§14.35）；没拍照。
- **定位**（011）：gnss-setup 是 `lock mt`；天气要定位，22 秒没定到（时钟还错着，XTRA、BeaconDB 都失败；§14.30）。
- **回 OxygenOS**（011）：`restore` 失败，OxygenOS 起不来，`fastboot set_active a` 以后刷回 Kario（§9、§15.2、§16.18）；trial-ab 因此停了。

### 16.20 A/B 布局第一次上手机：两个槽都起不来（报告 015，2026-11-30）

- **实测**：img-015（`4de5581`，开源的产品配置，没有 bring-up 的 USB 控制台，屏幕上也没有开机日志）。刷以前 `current-slot: a`、`slot-successful:a: yes`（011-trial 的 Kario），b 槽没记。照当时的脚本，`--layout ab flash` 把 015 写进两个槽的 `boot`、`system`，擦了 `dtbo_a/b` 和 userdata，`--set-active=a`；`system_a` 第一次写到第 2 块 `Error reading sparse file`（USB 不稳，电脑的 xHCI 崩过两次），之后手工补写了两个槽，另外手工写了 015 的 `vbmeta_a/b`。重启 90 秒后在 fastboot。之后 `fastboot boot` 015、011、009 的启动镜像（不写入）都回到 fastboot；写回 011-trial、写回 OxygenOS 的五个分区、`fastboot format:ext4 userdata` 以后也一样。没拿到失败那次的日志。
- **推断**：起得来的镜像 `fastboot boot` 也起不来，像是两个槽都被 ABL 标成了不可启动（§8.2 第 3 步；2026-11-24、11-29 都见过）：两个槽里是同一个起不来的构建，userdata 也擦了，OxygenOS、userdata 布局的 Kario 哪个都没留下，ABL 无处可退；之后手工写分区不改槽的属性，标记一直在。`fastboot --set-active=b`、`--set-active=a` 清掉它（§8.2 第 3 步）。015 自己为什么起不来，下面比过，不知道。
- **改了**（2026-11-30，**未上真机**）：A/B 布局的 `flash`、`test` 只用一个槽，没标过成功的那个；另一个槽（分区和属性）和 userdata 原样留着，新构建用完次数以后 ABL 退回那里（§15.3，[43](43-phone-partitions.md) §4）；两个槽都没标过成功时拒绝，除非 `--slot`。`fajita-flash.sh slots` 打出槽的状态，`flash`、`test`、`restore` 写以前和设完活动槽以后也打，两个槽都不可启动时说怎么出来。`yocto/kas/ab-debug.yml`：试机的 A/B 镜像带 USB 控制台和屏幕上的开机日志，initramfs 里起不来时停在 USB 串口 shell 上、不重启（`phone.debug=hold`，取自 img-016 的 a3b0dec，§4）。`yocto/fajita-flash-test.py` 的模拟手机：以前的脚本刷一个起不来的 A/B 构建以后停在 fastboot、两个槽都不可启动，现在的退回另一个槽里的 OxygenOS 或 userdata 布局的 Kario。
- **和起得来的启动镜像比**（011-trial 的 `boot-oneplus-fajita.img` 对 015 的 `….abboot`，在电脑上读的，自己写的解包脚本，没有 `unpack_bootimg`）。一样的：头版本 0、页 4096、§1 的各偏移、没有 second；内核后面接的设备树逐字节相同（121 100 字节）；命令行都有 `root=`（ABL 就不加 `skip_initramfs` 和槽后缀，§1）；内核配置除了救援模式要的几项（`USB_STORAGE`、`EXFAT`、16×32 的字体）都一样，`DM_VERITY=y`。不一样的：压缩的内核 15 929 438 → 15 989 580 字节（解开多 128 KiB）；ramdisk 7 247 009 → 9 575 342 字节（initramfs 解开 17.5 → 23.4 MB，多了 `phone-avb`、`phone-rescue` 和救援模式的脚本）；整个镜像 23 187 456 → 25 571 328 字节；命令行 85 → 92 个字符。015 本身核对过的：根描述的签名用 initramfs 里的更新 CA 验得过，照描述算出的根哈希和描述的一样、和镜像里的哈希树对得上，ext4 的超级块正常，`partitions.conf` 是 `slots=abl`、`root=system`、`data=userdata`；initramfs 和 `phone-abslot` 在 sysfs 里按名字找分区（不要 udev），ABL 管槽的这条路不验 vbmeta（所以写不写 `vbmeta_a/b` 都一样）。没找到肯定的错，没有改。
- **还要手机上看**（候选，都**未验证**）：(1) ABL 读不进这个启动镜像，内核根本没跑：比如一加的 ABL 对内核或 ramdisk 有大小上限（015 的 ramdisk 比 011 的大 2.3 MB），它不公开，有没有、多大**不知道**；那样屏幕上不会有内核的字，用 `ab-debug.yml` 的镜像一看便知。(2) `system_a`、`system_b` 是在不稳的 USB 上补写的，没读回核对：dm-verity 验不过时 initramfs 说 `slot a: dm-verity refused it` 或 `its data does not match the root hash`，10 秒后重启（`ab-debug.yml` 的镜像不重启，停在 USB 串口 shell 上）。(3) 内核起来以后很早就崩了：015 的内核还是 `CONFIG_PANIC_TIMEOUT=0`（`phone-pstore.cfg` 的 5 秒是之后加的），panic 以后停住，不会自己回 fastboot，所以 90 秒后在 fastboot 不像这一种，除非看门狗复位了它（**未核实**）。下一次照 §15.3：带 `ab-debug.yml` 构建，只刷一个槽，另一个槽留着 011-trial 那样起得来的 userdata 布局；起不来时拍屏幕（停在 initramfs 时再从 USB 串口 shell 看 `dmesg`），按住电源键重启，直到 ABL 用完次数退回，再从那里 `bringup-log -a` 取 pstore。

### 16.21 userdata 布局刷好后第一次开机，基带起来以后 CrashDump（Honor，2026-12-01）

- **实测**：bring-up 的 userdata 布局镜像（内核 `7.1.0-rc1-sdm845`，固件取自 `qcom/sdm845/OnePlus/enchilada/`），刷好以后第一次开机（initramfs 把 ext4 从 248 460 块扩到 28 836 027 块），systemd 和基带都起来了，之后屏幕上是「QUALCOMM CrashDump Mode」。Honor 照 §8.5 用 bkerler/edl 的 `memorydump` 读了转储（44 个区域，8.1 GB，没有错误）：TZ 日志、内核控制台的最后几行和 PMIC 的复位原因（PS_HOLD 热复位）抄在 §14.64；内存里 printk 的环形缓冲区也停在 15.70 s 那一行。pstore 里还有之前那次开机的日志：跑了 198 秒，关机时 `Not all DM devices detached, 1 left`，最后 `reboot: Restarting system with command 'bootloader'`。之前几次 userdata 布局的开机基带都正常。
- **推断**：之前那次开机是 A/B 布局的系统（userdata 布局没有 device-mapper，那个留下的应该是 dm-verity 的根），正常结束。这一次是 SYSTEM_NOC 上某个主设备访问了基带的 mpss（0x92adf300，64 字节），TrustZone 当作致命错误复位，停在转储模式；是哪个主设备要高通的路由表才知道（§14.64）。重复的 handover 那一行每次开机都有，不是原因（§14.64）。
- **改了**（2026-12-01，**未上真机**）：崩溃本身什么也没改。§8.5 写下怎么读 CrashDump，§14.64 写下怎么二分；kario-bsp 的补丁 `0004-…` 去掉重复的 handover 那一行（§14.64）。
- **还要手机上看**：§14.64 的第 1–5 步。

### 16.22 短信能发、收不到（报告 017 §9.2，img-017，2026-12-03）

- **实测**：机主那次开机（11:26–11:42）发出一条，`state=sent`；`/var/lib/phone/smsd/log` 里没有一条 `dir=in`，phone-smsd 的 journal 只有启动时的「0 messages」和连上 telephonyd。telephonyd 那时收到短信不记日志，看不出 ModemManager 报没报过。
- **读了**（ModemManager 1.24.2、libqmi 1.38、高通 RIL，§11.1「短信」）：telephonyd 收短信这一路和 ModemManager 对得上：启用基带时 ModemManager 读 SIM 卡（`sm`）和基带（`me`）两个存储，每条发一个 `Added`，收到的标着 received，之后来的每条也这样；telephonyd 收到就读、交给 smsd，smsd 存好以后删；telephonyd 起来时读 `Messages`（和 `List` 一样：ModemManager 的 `List` 只是它自己的单子，不再读一遍基带）。分段的等到齐了再交。对不上的：ModemManager 读不出来时 telephonyd 不再读（改了）；日志里什么也没有（改了）；ModemManager 关基带（飞行模式）时扔掉短信对象、不清 `Messages`，再启用时同样的短信换了新对象再报一遍（telephonyd 认得同一条，测试用的模拟现在也这样）。别人发的、没收全的分段和 SIM 卡上以前的「已发」短信 telephonyd 不删，会一直占着地方。
- **推断**：短信没到 ModemManager，或者到了没交出来。候选：经 IMS 来的短信的确认（补丁 0013）；基带上 class none 的路由；IMS 上的短信服务；都**未验证**。
- **改了**（2026-12-03，**未上真机**）：telephonyd 的日志和再读（§14.66）；ModemManager 的补丁 0013；`phone-sms-diag`。测试：`make mm-selftest` 的 `stored_sms_waits_for_smsd`（日志）、`sms_read_again`（两个在旧代码上都失败）、`received_sms_across_airplane_mode`、`sms_diag`（busybox 的 shell 和工具，mmcli 对着模拟的 ModemManager）；`mock_mm.py` 照 ModemManager 1.24 存短信（启用时才报、关基带时扔掉对象）。
- **还要手机上看**：§14.66。
