# 手机的分区：Kario 写哪些、读哪些、绝不碰哪些

> Android 手机上有几十个分区。这里按作用把它们分类，定下 Kario 在每一类上做什么，再说一加 6T 上的两种布局（现在的 userdata 布局和新的 A/B 布局）、板子文件里的分区表、刷机脚本的保护，以及别的手机怎么接上。
> 状态：设计已定；能在电脑上查的部分已实现：板子文件的分区表和它的检查（`tools/sku.py`）、刷机脚本按分区表刷两种布局（写之前量大小、绝不写本机独有和固件的分区、演练列出要写的）、`phone-abslot` 和 RAUC 的后端 `rauc-abl`、initramfs 按槽挂根，单元测试和对着模拟手机的测试 ✓。A/B 布局的 initramfs 在 QEMU 上打开槽、槽验不过时重启，试机镜像（`phone.debug=hold`）停住、控制台和 USB 串口上的 shell 回话 ✓（`make yocto-userdata-test`，2026-12-01，§3.3）。A/B 布局的镜像 2026-11-24 第一次构建（构建机的 bt-work），2026-11-27 又构建了几次（[39](39-oneplus-6t.md) §11），2026-11-29 的试用镜像也有一份（`trial-ab`，`gaps/out/011-trial/`），都没开过机，全部**未上真机**；上手机前要查的在 [39](39-oneplus-6t.md) §15，它的第一步（先回 OxygenOS）2026-11-29 没成，`restore` 之后改了（§9，[39](39-oneplus-6t.md) §16.18）。userdata 布局照旧是默认；2026-11-24 起它的启动镜像也带 phone-initramfs，按分区名挂 userdata（[39](39-oneplus-6t.md) §1 为什么），QEMU 上 ✓（`make yocto-userdata-test`），同一天 6T 上 ✓（`d4856a3` 经 phone-initramfs 挂上 userdata，[39](39-oneplus-6t.md) §16.9；之后每一回整机都这样起来）。Android 的新分区机制（AVB、动态分区、Virtual A/B、dlkm 分区）Kario 要哪些，决定在 §7；动态分区（`super`）的构建、initramfs 和 RAUC 这一边 2026-11-29 做了，电脑上的测试 ✓，QEMU 上两个槽从 `super` 起来 ✓（`make yocto-super-test`），**未上真机**（§7.2）；刷机脚本写整个 `super`、每个槽的组能长到 `super` 能用的一半、initramfs 照每个槽自己的那份元数据建槽，2026-12-04 做了，宿主机测试 ✓，更新改逻辑分区的大小**未实现**；AVB 的 vbmeta（构建、initramfs 在 QEMU 的磁盘上验它、防回滚）2026-11-29 做了，宿主机测试 ✓，QEMU 上 ✓（`make yocto-ota-test` 的 vbmeta 几段，§7.1）；这两个 QEMU 测试都是 2026-11-29 夜间整套里跑的，那次发布的 main 是 `10b018a`；锁上的 bootloader、Virtual A/B 和 dlkm 分区**未实现**。自己的产品板从按下电源键到出产线（引导链、救援模式、分区表、产线写什么、用谁的工具）在 §8，是设计，**未实现**。三部参考机（QCM6490）的整套引导栈（Kario 编的 ABL、链式的 `vbmeta` → `vbmeta_system`、`super` 里的根槽）2026-12-03 定了设计（§8.8），**未实现**；还没做的和对应的任务在 §9。把另一个 A/B 槽的固件弄成和在跑的槽一样的 `phone-abcopy`（§3.7，2026-12-01）做了，电脑上的测试 ✓，**未上真机**。U-Boot 管的槽（`misc` 里 AOSP 的 `bootloader_control`，`slots = "bootctl"`）的系统那一半（`phone-bootctl`、RAUC 的 `rauc-bootctl`、initramfs）2026-12-07 做了，宿主机测试 ✓，2026-12-11 QEMU 的 U-Boot 盘用上了（QEMU 上 ✓，`make yocto-uboot-test`），**未上真机**（§5）。

## 0. 结论

- Android 手机的分区按作用分几类（§1）。Kario 只写自己的几种角色：启动镜像（`boot`）、根文件系统（`root`）、数据（`data`）、持久区（`state`），另外擦掉 Android 的设备树覆盖层（`dtbo`）；验证元数据（`vbmeta`）、`misc`、固件、Android 自己的分区和这台手机独有的数据（EFS、`persist`）一律不写（固件只有一个例外：手动跑的 `phone-abcopy --write` 把在跑的槽的固件拷到另一个槽，§3.7）。
- 每块板子在板子文件里有一张分区表（`[partitions]`：分区名 → 角色，§2）；刷机脚本、initramfs、RAUC、更新包、chroot 套件都从它取名字。别的手机写自己的名字，代码不变。
- 一加 6T 有两种布局（§3）：**userdata 布局**（现在的做法，默认：整个 userdata 是根文件系统）和 **A/B 布局**（根文件系统在 `system_a`、`system_b`，经 dm-verity 只读；数据在 userdata；RAUC 更新不在运行的那个槽，起不来时 ABL 退回另一个槽）。
- 6T 的持久区（清除的请求、防盗锁的记录）留在 userdata 上的 `/var/lib/slots`（理由见 §3.4）；自己定分区表的产品板另给一个小的 `state` 分区，和 QEMU 的磁盘一样。
- 刷机脚本在任何路径上都不写 EFS、`persist`、基带和引导链的分区，板子文件怎么写都一样；写之前先读每个要写的分区多大，镜像放不下就一个字节也不写；演练列出要写的每一个分区（§4）。
- Android 的新分区机制（§7）：AVB 要（Kario 签的 vbmeta 带启动镜像的哈希和根槽的哈希树，回滚号防降级：构建和 initramfs 这边做了，QEMU 上 ✓；bootloader 用 Kario 的钥匙锁上要到量产，**未实现**；参考机改用链式的 `vbmeta_system`，2026-12-03，§8.8.1）；动态分区（`super`）兼容 Android 10 起出厂的手机，参考机也用（根槽是 `super` 里的逻辑分区，2026-11-29 做了，QEMU 上 ✓，**未上真机**；参考机的 2026-12-03 定，§8.8.3）；Virtual A/B 以后给存储小的手机做；`vendor_dlkm`、`system_dlkm` 不要。Virtual A/B **未实现**。
- 自己的产品板（§8）：ROM 和厂商的前几级用熔丝里我们的 OEM 公钥验，我们改的 bootloader 用 Kario 的 AVB 钥匙验系统、管 A/B 槽、只在允许时解锁；没有 recovery 分区，补一个 initramfs 里的救援模式（从 U 盘或存储卡装更新、清除数据、看和存日志；第一版 2026-11-30，**未上真机**，§8.4）；分区表我们定、产线经 EDL 写；IMEI、射频校准由方案商的工具写进基带，传感器校准由我们的出厂测试写进 `persist`，设备证书由 kario-station 领。除了已有的出厂测试和领证书，都**未实现**。三部参考机的整套（每一级谁构建、谁签，bootloader 选哪个，分区表，没有板子能测的）在 §8.8。

## 1. Android 手机上有哪些分区

6T 上核对过的分区名和设备号在 [39](39-oneplus-6t.md) §9.1；下表的名字是骁龙 845 一类 A/B 手机常见的，6T 的完整清单要到手机上读（§3.2）。「Kario」一列是 6T 上的做法，「角色」是板子文件里给它的（§2）。

| 分区（例） | 作用 | Kario | 角色 |
|------|------|------|------|
| `boot_a`、`boot_b` | bootloader 加载的 Android 启动镜像：内核、ramdisk、命令行；系统即根（system-as-root）的手机上 ramdisk 是 recovery 的 | 写 Kario 的启动镜像，两种布局都带 phone-initramfs：userdata 布局的 ramdisk 里写着布局，A/B 布局的带根的签名 verity 描述（§3.3） | `boot` |
| `dtbo_a`、`dtbo_b` | Android 的设备树覆盖层，ABL 叠到内核的设备树上 | 擦掉：不擦，ABL 会把它们叠到主线的设备树上，手机停在 fastboot（[39](39-oneplus-6t.md) §5） | `dtbo` |
| `vbmeta_a`、`vbmeta_b` | Android 验证启动（AVB）的元数据：boot、system、vendor 的哈希和哈希树的描述，带签名 | 不写。解锁的 bootloader 对不上也启动（橙色状态；`boot_a` 里装着 Nura 的那台 6T 就是这样起来的）；别的手机要关掉验证时见 §3.3；A/B 布局的构建做出的 Kario 签名的 vbmeta 也不写（§7.1）；量产的手机反过来写它、锁上 bootloader（**未实现**） | `vbmeta` |
| `system_a`、`system_b` | Android 的系统（6T 上是系统即根） | userdata 布局不碰；A/B 布局写 Kario 的根槽：ext4 加 dm-verity 的哈希树 | `root` |
| `vendor_a`、`vendor_b`、`odm` | 厂商的 HAL、库、一部分固件 | 不写、不读：Kario 自带固件包（[39](39-oneplus-6t.md) §10）；留着，回 OxygenOS 时就不用再写；6T 的 `odm_a/b` 是一对，`phone-abcopy` 手动跑时拷（§3.7） | `android` |
| `userdata` | Android 的用户数据（加密的） | userdata 布局：整个是根文件系统；A/B 布局：`/var/lib`，数据和持久区 | `data` |
| `metadata` | Android 10 起元数据加密的密钥 | 6T 上没有（**未核实**） | — |
| `misc` | bootloader 消息（进 recovery、恢复出厂的命令）；有的手机的 A/B 槽元数据也在这里（展锐，§5） | 不写；6T 的槽在 GPT 属性里，不在这里 | `misc` |
| `persist` | 传感器、指纹的校准，Wi-Fi 等的出厂数据（ext4），只有这台手机有 | 绝不写；在备份里（[39](39-oneplus-6t.md) §3.5）；以后要用校准时只读拷一份（**未实现**） | `efs` |
| `modemst1`、`modemst2`、`fsg`、`fsc` | 基带的 EFS：IMEI、射频校准、运营商配置；`fsg` 是出厂的一份，`fsc` 是标记 | Kario 的代码绝不写：rmtfs 把它们交给基带，基带经它读写自己的 EFS；在备份里。6T 上 017b 和以前的 rmtfs 只读跑（`-r`），基带写的只在内存里；kario-bsp 让它可写以后（计划 018）基带照 Android 写回分区，刷这样的镜像要备份里每个分区完整的一份（§4，[39](39-oneplus-6t.md) §3.5、§14.72） | `efs` |
| `oem_dycnvbk`、`oem_stanvbk` | 一加给基带设置做的两份备份（从名字看，**未核实**）；报告 016 的分区图里有，各 10 MiB | 绝不写（在禁写名单里）；在备份里（2026-12-05 起）：rmtfs 1.3 把它们当 `/oem/nvbk/static`、`/oem/nvbk/dynamic` 交给基带，可写的 rmtfs 下基带可能写它们 | `efs` |
| `modem_a/b`、`dsp_a/b`、`bluetooth_a/b` | 基带、DSP、蓝牙的固件（`modem` 是 vfat，里面还有运营商的 MBN） | 不写、不读：固件来自 Kario 的固件包；VoLTE 要的 MBN 以后可能只读挂上 `modem` 去取（[39](39-oneplus-6t.md) §11.1）；只有手动跑的 `phone-abcopy --write` 把在跑的槽的拷到另一个槽（§3.7） | `firmware` |
| `xbl`、`abl`、`tz`、`hyp`、`aop`、`keymaster`、`cmnlib`、`devcfg`、`qupfw`、`storsec` | SoC 的引导链和 TrustZone：一阶段 bootloader（`xbl` 在两个 UFS LUN 上各一份，按槽切换）、ABL（fastboot 就在里面）、安全世界 | 刷机脚本绝不写；Kario 不做 bootloader（[27](27-usb-typec.md) §4.1）；只有手动跑的 `phone-abcopy --write` 把在跑的槽的拷到另一个槽（§3.7） | `firmware` |
| `devinfo`、`frp`、`keystore`、`cdt`、`ddr`、`ssd`、`param`、`op2`、`reserve*` | bootloader 的解锁状态、Android 的恢复出厂保护、板子的数据、内存的训练结果、一加自己的 | 绝不写（`devinfo`、`cdt`、`ddr` 在禁写名单里）；其余是 Android 的，留着 | `android` |
| `logdump`、`minidump`、`rawdump` | 崩溃转储（崩溃转储模式 `900e` 写的） | 不写；以后可以只读取出来查崩溃（[41](41-design-gaps.md) §13，**未实现**） | — |
| `super` | 动态分区：`system`、`vendor`、`product` 都在它里面（Android 10 起出厂的手机） | 6T 上没有；有它的手机：写整个 `super`，Kario 的根槽是它里面的逻辑分区（§5、§7.2） | `super` |
| `recovery`、`cache` | 不是 A/B 的手机的恢复系统和缓存 | 6T 上没有 | — |
| `vendor_boot`、`init_boot` | GKI 的手机（Android 12、13 起出厂）把 ramdisk 和厂商的模块从 `boot` 里分出来 | 6T 上没有 | — |
| `vendor_dlkm`、`odm_dlkm`、`system_dlkm` | 内核模块按谁构建分开放：厂商的在 `vendor_dlkm`、`odm_dlkm`（Android 11 起），GKI 的在 `system_dlkm`（Android 13 起） | 6T 上没有；Kario 的模块都在根槽里，不分（§7.4） | — |
| RPMB（UFS 的一个 LUN，不是分区） | 防重放的安全存储，TEE 用 | 量产时防盗锁的记录该放在这里（**依赖硬件**，[31](31-lock-and-biometrics.md) §11.4） | — |

## 2. 板子文件里的分区表

`sku/boards/<板子>.toml` 的 `[partitions]`：`layout` 是默认的布局（`userdata` 或 `ab`），`slots` 是谁管 A/B 槽（`abl`：bootloader，记在 `boot_a`、`boot_b` 的 GPT 属性里，高通；`bootctl`：bootloader，记在 `misc` 里 AOSP 的 `bootloader_control`，U-Boot，§5；`state`：phone-initramfs，记在状态分区里，QEMU 的磁盘），`part` 每个分区一项：名字、角色，`ab = true` 是一对 `_a`、`_b`，`size` 是核实过的字节数（可写可不写）。有 `super` 的板子（动态分区，§7.2）：`super` 分区写上 `size`，根的那一对写 `super = true` 和每个槽的 `size`，是 `super` 里的逻辑分区。开机时谁验 Kario 的 `vbmeta` 写在 `[boot]` 的 `avb`：`initramfs`（默认：只有 phone-initramfs 验，bootloader 不验 Kario 的东西，6T 和 QEMU）或 `bootloader`（bootloader 里编着 Kario 的 AVB 公钥，三部参考机，§8.8）。表里没列的分区一律不碰。6T 的（节选）：

```toml
[partitions]
layout = "userdata"
slots = "abl"
part = [
    { name = "boot", ab = true, role = "boot" },
    { name = "dtbo", ab = true, role = "dtbo" },
    { name = "vbmeta", ab = true, role = "vbmeta" },
    { name = "system", ab = true, role = "root" },
    { name = "userdata", role = "data" },
    { name = "misc", role = "misc" },
    { name = "persist", role = "efs" },
    { name = "modemst1", role = "efs" },
    { name = "modem", ab = true, role = "firmware" },
    { name = "vendor", ab = true, role = "android" },
]
```

角色和刷机时做什么：

| 角色 | 是什么 | userdata 布局 | A/B 布局 |
|------|------|------|------|
| `boot` | Kario 的启动镜像 | 写 `boot-<机器>.img` | 写 A/B 启动镜像（`phone-image-<机器>.rootfs.abboot`） |
| `dtbo` | Android 的设备树覆盖层 | 擦 | 擦 |
| `root` | Kario 的根文件系统，一对槽 | 不碰 | 写根槽映像（`phone-image-<机器>.rootfs.ext4.verity.sparse`） |
| `data` | Kario 的数据 | 写根文件系统（`phone-image-<机器>.rootfs.ext4.sparse`） | 擦；第一次开机 initramfs 做 ext4 |
| `state` | Kario 的持久区（有这个分区的板子） | 不碰 | 擦（bootloader 管槽：`slots = "abl"`、`"bootctl"`）；状态分区的出厂内容（`slots = "state"`） |
| `super` | 动态分区（§7.2）：元数据和根的两个槽 | 不碰 | 写整个 `super` 映像（`phone-image-<机器>.rootfs.super.sparse`），里面的根槽不按名字写（`logical`）；两个槽一起写（§4） |
| `vbmeta` | 验证启动的元数据（§7.1） | 不碰 | bootloader 验它的板子（`[boot] avb = "bootloader"`）写这个槽的（`phone-image-<机器>.rootfs.vbmeta`）；别的板子不碰：6T 的 ABL 不验 Kario 的，也永远不重新上锁（[39](39-oneplus-6t.md) §9） |
| `vbmeta_system` | 从 `vbmeta` 链过去、验根槽的那一级（§8.8.1） | 不碰 | 同 `vbmeta`（`phone-image-<机器>.rootfs.vbmeta_system`，`phone-avb.bbclass` 在有它的板子上做，§7.1） |
| `misc`、`firmware`、`android` | Android 的 | 不碰 | 不碰 |
| `efs` | 这台手机独有的 | 不碰；在备份里，只有 `restore-efs` 从核对过的备份写回 | 同左 |

`tools/sku.py check`（`make test` 的一部分）核对：

- `slots`、`layout`、角色都是认得的；名字是字母、数字、下划线，加上槽后缀以后不重名；一对的名字不带 `_a`、`_b`；`boot`、`dtbo`、`root`、`data`、`state`、`vbmeta`、`vbmeta_system`、`misc` 各至多一个；根是一对；`slots = "abl"` 要有一对 `boot`，`slots = "state"` 要有 `state`；默认的布局是这些分区放得下的（userdata 布局要 `boot` 和 `data`，A/B 布局要一对 `root` 和 `data`）。`slots = "bootctl"` 要有一对 `boot` 和一个叫 `misc` 的分区（不是一对：bootloader 和 AOSP 的 boot control 按这个名字找），写着 `size`、至少 16 KiB：前 4 KiB 是 AOSP 的 `bootloader_message_ab`（2 KiB 处是 `bootloader_control`），Kario 的记录在它之后（规矩模块的，4 KiB 处 16 个字节，§8.8.3），都在 AOSP 留给 bootloader 的前 16 KiB 里；userdata 布局只给 `slots = "abl"`。
- 动态分区：`super` 角色至多一个，不是一对，写着 `size`；`super = true` 只能是根的，有它就要有 `super` 分区，有 `super` 分区根就要在里面；根的每个槽写着 `size`（1 MiB 的整数倍），两个槽加上 1 MiB 的元数据放得进 `super`；这样的根不叫 `root`（`root_a`、`root_b` 是 dm-verity 设备的名字）。
- 验证启动：`[boot]` 只有 `avb`，是 `initramfs` 或 `bootloader`；`bootloader` 要有分区表，`vbmeta` 是一对，有 `vbmeta_system` 的话它也是一对；`vbmeta_system` 要有 `vbmeta`（从它链过去）。
- 禁写名单（`NEVER`）：高通、展锐、联发科手机上放本机独有数据、bootloader 状态、板子数据和固件的分区名（`persist`、`modemst1`、`modemst2`、`fsg`、`fsc`、`oem_dycnvbk`、`oem_stanvbk`、`devinfo`、`cdt`、`ddr`、`xbl`、`abl`、`tz`、`modem`、`dsp`、`bluetooth`……；展锐的 `prodnv`、`miscdata`、`l_fixnv1/2`、`l_runtimenv1/2`、`l_modem`、`uboot`、`sml`、`trustos`……；联发科的 `nvram`、`nvdata`、`protect1/2`、`proinfo`、`seccfg`、`preloader`、`lk`……），带不带槽后缀都算：这样的分区不能有要写、要擦的角色；角色是 `efs` 的必须在名单里。刷机脚本另有一份同样的名单，测试核对两份相同。
- QEMU 的板子（`slots = "state"`）：分区就是 A/B 磁盘的（`phone-ab.wks.in`），根的一对就是 RAUC 的槽（`system.conf`），改了任一边都报错；有 `super` 的不算，那是 `yocto/qemu-super.py` 的磁盘。

谁从表里拿什么：

| 谁用 | 怎么拿到 |
|------|------|
| `yocto/fajita-flash.sh` | `tools/sku.py partitions oneplus-fajita [布局]`：第一行是布局和谁管槽，以后每行一个分区：名字、角色、刷机做什么（write、erase、keep、efs；`super` 里的逻辑分区是 logical）、写哪个镜像 |
| phone-initramfs | `/etc/phone/partitions.conf`（`phone-sku-partitions` 包，`sku.py gen` 写；bootloader 管槽的板子和有 `super` 的板子装进 initramfs）：`slots=`、`root=`、`data=`、`state=`，有 `super` 的板子还有 `super=`，bootloader 验 `vbmeta` 的板子还有 `avb=bootloader`、`vbmeta=`、`vbmeta_system=`（bootloader 管槽时 initramfs 照它们读这两个分区、再验一遍链，`slot-avb` 的 `avb_conf`，§8.8.1），只解析不执行；没有这个文件就是 QEMU 磁盘的名字 |
| RAUC | SKU 的 kas 覆盖里的 `PHONE_SLOT_KEEPER`、`PHONE_ROOT_SLOTS`、`PHONE_BOOT_SLOTS`：`rauc-conf` 按它们写 `system.conf`（§3.5；`bootctl` 的后端是 `rauc-bootctl`，§5）；有 `super` 的板子还有 `PHONE_SUPER`，根槽写 `/dev/mapper/<名字>`（§7.2）；bootloader 管槽又验 `vbmeta` 的板子还有 `PHONE_VBMETA_SLOTS`、`PHONE_VBMETA_SYSTEM_SLOTS`（A/B 布局写的那两对），`vbmeta`、`vbmeta_system` 成了根槽的子槽（§8.8.3） |
| 构建 | 有 `super` 的板子：kas 覆盖里的 `PHONE_SUPER`、`PHONE_SUPER_SIZE`、`PHONE_SUPER_SLOT_SIZE`，`phone-super.bbclass` 按它们做 `super` 映像（§7.2）；还有 `PHONE_SUPER_GROUP_SIZE`，每个槽的组最多多大：`super` 去掉 1 MiB 元数据以后的一半，按 MiB 往下取整（§8.8.3；今天的构建还不用，wt-superflash 用）。bootloader 验 `vbmeta` 又有 `vbmeta_system` 的板子：`PHONE_AVB_SYSTEM`（它的名字），`phone-avb.bbclass` 做链式的那一对，initramfs 带上系统钥匙的公钥（§8.8.1） |
| 更新包 | 同上：bootloader 管槽时整包和增量包里都带启动槽，有 `vbmeta` 子槽时也带 `vbmeta`、`vbmeta_system` |
| chroot 套件 | `phone.env` 的 `KARIO_PARTITIONS`：`on-phone.sh partitions`（`facts` 里也有一节）列出手机上的每个分区、字节数和板子文件给的角色，再列出板子文件里有、手机上没有的（`super` 里的逻辑分区不是 GPT 分区，不列） |

## 3. 一加 6T

### 3.1 两种布局

| 分区 | userdata 布局（默认） | A/B 布局（**未上真机**） |
|------|------|------|
| `boot_a`、`boot_b` | Kario 的启动镜像：内核接设备树、phone-initramfs（按分区名读写挂上 userdata），ramdisk 里写着 `layout=userdata` | A/B 启动镜像：内核接设备树、phone-initramfs、根的签名 verity 描述，命令行带 `phone.layout=ab` |
| `dtbo_a`、`dtbo_b` | 擦 | 擦刷进的那个槽的 |
| `system_a`、`system_b` | OxygenOS 的，不碰 | Kario 的根槽：ext4 加 dm-verity 的哈希树，只读；刷机只写一个槽，另一个留着原来的系统（§4） |
| `userdata` | 根文件系统，读写，第一次开机长满整个分区 | `/var/lib`：数据和持久区；刷机不碰（另一个槽的系统要它原样），上面没有文件系统时 initramfs 做 ext4 |
| `vbmeta`、`vendor`、`misc`、固件、EFS、`persist` | 不碰 | 不碰 |
| 系统更新 | 没有（重刷 userdata） | RAUC 写不在运行的那个槽（根槽和它的启动槽），健康检查以后标好；起不来的新槽，ABL 数完次数退回 |

两种布局用同一个刷机脚本：`fajita-flash.sh flash` 是 userdata 布局，`fajita-flash.sh --layout ab flash` 是 A/B 布局，镜像来自 `KASFILE=yocto/kas/phone-fajita-ab.yml` 的构建（[39](39-oneplus-6t.md) §4、§15）。A/B 布局在手机上试过、[39](39-oneplus-6t.md) §15 的每一项都核对过以前，默认仍是 userdata 布局。

### 3.2 分区多大

文档里没有 6T 各分区的大小（[39](39-oneplus-6t.md) §9.1 只记了名字和设备号），所以这里不写数，到手机上读：

```
fastboot getvar partition-size:system_a        # fastboot 下：十六进制的字节数；fastboot getvar all 列出全部
blockdev --getsize64 /dev/disk/by-partlabel/system_a     # 有 udev 的系统里（Nura）
for d in /sys/class/block/sd*[0-9]; do echo "$(sed -n 's/^PARTNAME=//p' $d/uevent) ${d##*/} $(( $(cat $d/size) * 512 ))"; done   # 哪个内核都行，size 按 512 字节计
```

chroot 套件的 `on-phone.sh partitions`（`facts` 里也有一节）就是第三条，再标上板子文件给的角色、列出板子文件里有而手机上没有的。刷机脚本在写之前自己读要写、要擦的每个分区（第一条），镜像放不下就停。

要放下的：根槽映像是 ext4 加哈希树，2026-11-18 的构建 ext4 是 684 MiB，哈希树约多 0.8%（每 4 KiB 一个 32 字节的哈希，加上几层上级），QEMU 给每个槽 1 GiB 留余量；A/B 启动镜像是 15.2 MiB 的启动镜像加上 initramfs（解压后约 16 MB，压缩后多大**没量**）。`system_a` 原来放 OxygenOS 的系统，`boot_a` 放 OxygenOS 的启动镜像，应该都够，**未核实**。

### 3.3 启动：ABL 选槽，initramfs 挂根

- ABL 看 `boot_a`、`boot_b` 的 GPT 属性（每项属性的第 6 个字节：优先级、活动、剩余次数、成功、不可启动），启动活动的那个槽；没标成功的每次启动扣一次（共 7 次），用完标为不可启动、换另一个槽。这是照高通公开的 ABL 源码读的，一加的 ABL 不公开，**未核实**。
- A/B 启动镜像的命令行也带 `root=`（`root=/dev/dm-0`，正是 initramfs 打开的 dm-verity 设备）：有它，一加的 ABL 不加 `skip_initramfs`、`ro init=/init` 和槽后缀，可照样追加自己的 `root=PARTUUID=<Android 的 system 分区>`（2026-11-24 在 6T 上读到的，[39](39-oneplus-6t.md) §1）；initramfs 不看 `root=`。没有 `androidboot.slot_suffix`，`phone-abslot booted` 读 GPT 里活动的那个槽（kario-bsp 的 `tests/abslot-test.py` 用那次 ABL 给的命令行测过）。
- userdata 布局（2026-11-24 起）：启动镜像的 ramdisk 前面是一个写着 `layout=userdata` 的小 cpio（`/etc/phone/layout`，phone-bootimg），后面是同一个 phone-initramfs。initramfs 按板子的 `partitions.conf` 的 `data=`（6T 是 `userdata`）在 sysfs 里按分区名找（最多等 30 秒），不跑 fsck、读写挂上 ext4，`switch_root` 到 `/sbin/init`；命令行的 `root=`、`init=`、`ro`、`skip_initramfs` 都不用，整条命令行和它的决定写进内核日志。分区上不是 ext4、没有 `/sbin/init`（还是 Android 或 Nura 的数据）时 10 秒后重启，从不格式化它。
- initramfs（`slot-init`；板子的 `partitions.conf` 写着 `slots=abl`）取这个槽的根分区（`system_<槽>`），用启动镜像里的描述验签名、经 dm-verity 只读挂上。根槽和它的启动镜像总是一起写（刷机脚本、RAUC 的父子槽），描述就是和这个内核一起构建的根文件系统的，内核也只加载用那个构建目录的密钥签名的模块（[39](39-oneplus-6t.md) §8.3），所以每个槽自己是一致的。
- 验不过、挂不上：10 秒后重启，ABL 扣这个槽的次数，用完换另一个槽。只有没标成功的槽会被扣：标过成功的（好的）槽验不过（存储坏了），照上面读的源码 ABL 不数，会一直重启、不换到另一个槽；所以重启之前 initramfs 把它交出去（`slot-init` 的 `give_up`）：另一个槽也标着成功时，先 `phone-abslot set-active` 另一个（和 `fastboot set_active` 一样，试用 7 次，直到它的健康检查标好），再 `phone-abslot mark-unbootable` 这个。只在这时写 GPT 属性，而且 `boot_<槽>` 里得有这次的描述（它的 root hash，A/B 启动镜像的 ramdisk 开头那份没压缩的 cpio 里有）：`fastboot boot` 只在内存里试一个 A/B 启动镜像、槽里是别的系统（OxygenOS、userdata 布局、另一次构建）时找不到，什么都不写；bootloader 验 vbmeta 的板子（`avb=bootloader`）上命令行没有 `androidboot.vbmeta.digest` 时（bootloader 没验 vbmeta：解锁着 `fastboot boot` 起的这次构建的启动镜像，2026-12-12，QEMU 上 ✓，`make yocto-uboot-test` 的 `chain-fb-boot`）也什么都不写；根分区内核没找到、另一个槽没标成功时也不写。另一个槽没标成功时无处可去，重启了 ABL 还起这个槽，所以不重启、进救援模式（§8.4，原因 `nowhere`；`phone.debug=hold` 时先 `debug_hold`）；另一个槽标着成功、`set-active` 却失败（GPT 写不进去）时也什么都没写，ABL 照样起这个槽，同样进救援模式，原因 `stuck`；只有 `mark-unbootable` 失败时另一个槽已经活动、带着次数，照旧重启，ABL 起它；两个槽都没标成功（都手动 `set_active` 过）时这个槽在试用，ABL 数次数，照旧重启（[25](25-system-update.md) §1.2；宿主机测试 ✓，ABL 照这样换槽**未核实**，**未上真机**，[39](39-oneplus-6t.md) §15.4 第 4 步）。
- 数据：userdata 上没有文件系统（擦过的，或者 `fastboot -w`）时做一个 ext4；有 ext4 就挂上；是别的文件系统（Android 的 f2fs）就不碰，`/var/lib` 只读。根槽验过以后才碰 userdata：槽里还是 Android 的系统时，`fastboot boot` 试 A/B 启动镜像不会动 userdata。A/B 刷机不擦 userdata（§4）：上面可能是 OxygenOS 的 `/data` 或 userdata 布局的根文件系统，挂在 `/var/lib` 上，Kario 在它的根目录下新建自己的目录（`slots`、`phone`、`systemd`、`dbus`、`iwd`、`bluetooth` 这些），别的不动。OxygenOS 的 `/data` 是文件级加密的，Android 自己的目录没有钥匙写不进；Kario 用的名字在它下面都没有，**未上真机**。
- 开发镜像的 dropbear 第一次有人连时生成主机密钥，放在 `/var/lib/dropbear`（`/etc/default/dropbear` 的 `DROPBEAR_RSAKEY_DIR`，meta-phone 的 dropbear bbappend；oe-core 的 read-only-rootfs 也这样放）：每台手机一把，不在镜像里；A/B 布局上它在数据分区里，刷系统槽、系统更新、换槽都不换。以前它写 `/etc/dropbear`，只读的根上写不进，dropbear 没有密钥、每个连接一上来就断（报告 017 §6：`kex_exchange_identification: Connection reset`，串口 shell 能用）。QEMU 上 ✓（2026-12-04，`make yocto-userdata-test` 的 `ab-ssh`、`ab-ssh-again`，§6；改以前的镜像两项都失败），**未上真机**（[39](39-oneplus-6t.md) §7）。
- 试机的 A/B 启动镜像（`yocto/kas/ab-debug.yml`，命令行带 `phone.debug=hold`）在上面验不过、挂不上时不重启（`slot-init` 的 `debug_hold`）：原因留在屏幕上，ABL 也不再数下去；控制台（命令行最后一个 `console=`；6T 的试机镜像是屏幕 `tty0`，没有键盘可打）和 USB 线上的串口（configfs 的 `acm.GS0`，电脑上 `/dev/ttyACM0`；电脑那边回车以后才起来，免得提示符在电脑的串口还没设成 raw 时被回显回来、当成命令跑）各等着一个 shell，按住电源键才重启。30 秒等不到 USB 设备控制器、内核没有 ACM 功能、绑不上时，日志里各说一句。QEMU 上 ✓（2026-12-01，`make yocto-userdata-test` 的 A/B 三次开机，§6）；6T 的内核里它要的都编进了内核，不是模块（[39](39-oneplus-6t.md) §15.1）；**未上真机**（[39](39-oneplus-6t.md) §15.3 第 6 步）。
- 然后把槽的状态照 QEMU 磁盘的格式写进 `/var/lib/slots/boot`（`phone-abslot slots`：下次启动哪个槽、哪个是好的、剩几次、这次启动的是哪个；和 QEMU 的磁盘一样带 `md5=` 行、写两份，[25](25-system-update.md) §1.1），把这个槽的描述拷成 `/var/lib/slots/rootfs_<槽>.verity`：Shell 的「系统更新」和增量包的钩子照旧从那里读。
- `vbmeta`：解锁的 6T 上 Kario 不写它，Android 的 vbmeta 和 Kario 的 boot 对不上，ABL 照样启动（Nura 的安装也不碰它）。别的手机的 bootloader 不肯时，刷一个关掉验证的 vbmeta（`fastboot --disable-verity --disable-verification flash vbmeta_a <空的 vbmeta>`，用 avbtool 做）：**未实现**，要的时候在分区表里给 `vbmeta` 一个要写的角色。量产的手机正相反：写 Kario 签名的 vbmeta、锁上 bootloader（§7.1）。A/B 布局的构建做出的 vbmeta 在 6T 上也不写（§7.1）。

### 3.4 持久区：留在 userdata 上

决定：6T 的持久区（`/var/lib/slots`：清除的请求、防盗锁的记录、RAUC 的状态、增量包的检查点、槽的状态）是 userdata 上的一个目录，不另占分区。理由：

1. 6T 的 bootloader 谁都能解锁，任何分区都能 `fastboot erase`：单独的分区只挡得住 `fastboot -w` 和重刷 userdata，挡不住认真的小偷（[31](31-lock-and-biometrics.md) §11.4 的威胁表；真要挡得靠锁住的 bootloader 和 RPMB，**依赖硬件**）。
2. 6T 的分区表里没有 Kario 能占的空分区：要么改 LUN 0 的 GPT、从 userdata 切一块出来（这台唯一的测试机、MSM 工具和回 OxygenOS 都多一层风险），要么占 Android 的分区（`frp`、`misc`、`vendor_b`……回 OxygenOS 要用它们）。
3. 启动不再依赖它：根槽的描述在启动镜像里（§3.3），userdata 清掉了只丢数据和持久区里的记录，手机照样起来、重新做数据分区。

后果：重刷 6T 的 userdata 或 `fastboot -w`，防盗锁的记录跟着没了（和现在一样，[31](31-lock-and-biometrics.md) §11.5）；Kario 自己的恢复出厂设置不碰 `/var/lib/slots`（`phone-wipe.service` 只清空 `phone`、`iwd`、`bluetooth`）。自己定分区表的板子在表里给一个 `state` 分区（16 MB，ext4，和 QEMU 的一样）：initramfs 把它挂在 `/var/lib/slots`，恢复出厂时重做整个数据分区（`wipe_format`），两条路代码里都有。

### 3.5 系统更新

照 [25](25-system-update.md) 的整套做，换了两样：槽由 ABL 管，根槽带着它的启动槽。

| RAUC 要的 | `rauc-abl`（`phone-qcom-rauc` 包）做的 |
|------|------|
| `get-primary` | `phone-abslot slots` 的 `slot`：活动且可启动的那个槽 |
| `set-primary <槽>` | `phone-abslot set-active <槽>`：照 ABL 的 `fastboot set_active`，这个槽活动、优先级 3、7 次、未成功；另一个不活动、优先级 2，成功的标记留着 |
| `get-state <槽>` | `phone-abslot get-state <槽>`：成功且可启动是 good |
| `set-state <槽> good` | `phone-abslot mark-good <槽>`（健康检查以后，`phone-ota-good`） |
| `set-state <槽> bad` | `phone-abslot mark-unbootable <槽>`（写槽之前） |
| `get-current` | initramfs 写下的 `booted`：`set-primary` 改了活动标记以后，GPT 就说不清正在运行的是哪个了 |

- 每次改完，`rauc-abl` 把槽的状态重新写进 `/var/lib/slots/boot` 和它的备份（读写都用 meta-phone 的 `slot-choose`；`boot` 坏了读备份，两份都坏了 `get-current` 是 dm-verity 设备开着的那个槽，[25](25-system-update.md) §1.1；kario-bsp 那边是个补丁，和 kario 这一边一起发布，**未上真机**）。
- `system.conf` 由 `system-abl.conf.in` 生成：`rootfs.0`、`rootfs.1` 是板子的根对（6T 是 `system_a`、`system_b`），`boot.0`、`boot.1` 是启动对，父槽是对应的根槽。整包和增量包里都带 A/B 启动镜像，RAUC 原样写（增量包里的启动镜像也是整个的，多大**没量**）。
- 第一次更新：A/B 刷机只写一个槽（§4），另一个槽里还是 OxygenOS 或 userdata 布局的 Kario。RAUC 照常写不在运行的那个槽：先标坏，原样写它的 `boot` 和 `system`，再设活动；自适应更新（块哈希索引）从那个槽里读的块先算哈希，和索引对不上就不用（RAUC 1.15.2 的 `hash_index.c`：`data chunk hash differs from index`），所以里面原来是什么都不要紧。`rauc status` 只读 RAUC 自己在 `/var/lib/slots/rauc` 里的记录和 `rauc-abl get-state`（GPT 属性），不挂、不读那个槽，照样能用：那个槽是 good 还是 bad，看它标没标过成功。另一个槽标过成功时，新刷的槽在健康检查标好以前算试用（`good` 是另一个槽），Shell 不装更新（「新系统还在试用」，[25](25-system-update.md) §10）；标好以后第一次更新就写掉另一个槽，从那以后退回的是上一个 Kario，不再是原来的系统。
- userdata 布局里 `phone-qcom-abslot.service` 一开机就标成功（标 GPT 里活动的那个槽：ABL 不给槽后缀，§3.3；它等 udev 建好 `/dev/disk/by-partlabel/boot_a` 再跑）；A/B 布局里它不起（`phone.layout=ab`），由健康检查（`phone-ota-good`）标：起不来的新槽才会被 ABL 退回。
- 和 QEMU 的不同：次数是 ABL 的 7 次（QEMU 是 3 次）；验不过时 initramfs 不能当场换槽（换槽就要换启动镜像，那是 ABL 的事），而是重启，让 ABL 扣次数。好的槽验不过时，initramfs 重启前把它标成不可启动、另一个标着成功的槽设成活动（§3.3），ABL 下次起另一个（**未上真机**）；另一个槽起来时 `slot-init` 的 `given_up` 从上一次写的启动状态和 GPT 属性认出这次退回，照 A/B 磁盘的样子写 `fallback`，Shell 说「系统是从备份启动的」（[25](25-system-update.md) §1.2，宿主机测试 ✓，**未上真机**）。

### 3.6 留给 Android 的

- EFS（`modemst1`、`modemst2`、`fsg`、`fsc`，6T 上还有一加的 `oem_dycnvbk`、`oem_stanvbk`）：rmtfs 按名字把它们交给基带，基带经它读写自己的 EFS；Kario 自己的代码和刷机脚本都不写。rmtfs 只读跑（meta-qcom 的 `-r`，6T 上到 017b）时基带写的只在 rmtfs 的内存里，重启就回到 Android 留下的；可写（kario-bsp 的 `phone-qcom-rmtfs-writable`，6T 上计划 018 起）时基带像在 Android 上一样存住它的设置（[39](39-oneplus-6t.md) §14.72）。tqftpserv 把固件文件交给基带和 DSP，文件来自 Kario 的固件包，不读 `modem` 分区。
- `persist`：校准。Kario 现在不读（传感器、指纹没做，[39](39-oneplus-6t.md) §11）；以后只读挂上、拷一份（[41](41-design-gaps.md) §15 第 3 条）。
- 固件分区、`vendor`、`vbmeta`、`misc`、`frp`、`devinfo`：Android 的，刷机留着；回 OxygenOS 时两种布局一样，把同一个 OxygenOS 包的 `vbmeta`、`boot`、`dtbo`、`vendor`、`system` 写进两个槽，userdata 写空的 ext4，固件分区不写（[39](39-oneplus-6t.md) §9）。两个槽的固件不一样时，`phone-abcopy` 手动把在跑的槽的拷到另一个槽（§3.7）。

### 3.7 另一个槽的固件：`phone-abcopy`（2026-12-01，**未上真机**）

ABL 起另一个槽（A/B 刷入的槽、系统更新、退回）时，那一槽的整条引导链和固件都跟着换：另一个 LUN 上的 `xbl`，还有 `abl`、`tz`、`hyp`、`aop`、`modem`、`dsp`……。跑过 Android 的手机上，OxygenOS 每次升级只写不在用的槽，两个槽的固件可能是两个版本；另一个槽的旧固件起不起得来在这一槽上验过的 Kario、基带在它上面好不好，都说不准。以前的办法是 OxygenOS 装两次或者 LineageOS 的 copy-partitions（[39](39-oneplus-6t.md) §3.2）；`phone-abcopy` 在 Kario 里做同一件事。

- 拷哪些：内核读到的 GPT（sysfs 里每个分区的 `PARTNAME` 和 `size`）里每一对 `<名字>_a`、`<名字>_b`，系统自己的除外（`boot`、`system`、`vendor`、`dtbo`、`vbmeta`：每个槽的系统自己带、自己写），`persist`、`modemst*`、`fsg`、`fsc` 不管叫什么都不碰；不成对的分区不动。6T 上是 27 对：`LOGO abl aop bluetooth cmnlib cmnlib64 devcfg dsp fw_4j1ed fw_4u1ea fw_ufs3`…`fw_ufs8 hyp keymaster mdtp mdtpsecapp modem odm qupfw storsec tz xbl xbl_config`（报告 016 的分区表，`programs/abcopycmd` 的测试就用它）。从在跑的槽拷到另一个槽：在跑的是 `phone-abslot slots` 的 `booted=`；A/B 布局里 dm-verity 打开的根（`root_a` 或 `root_b`）也要是这个槽。
- 默认是演练：每一对一行（名字、大小、两边的设备、两边的 SHA-256 一样不一样），再列不拷的、不碰的、不成对的，最后说几对不一样、一共多大；只读，什么也不写。
- `--write` 什么也不写就拒绝的：一对两边大小不一样、两个分区同名、设备的大小和 sysfs 说的不一样；在跑的槽不是下次启动的槽、没标成功；A/B 布局里打开的根和 `phone-abslot` 说的不是一个槽（更新在等重启）；Shell 这次开机有系统更新在装（`/var/lib/phone/shell/update-installing.json`），或者 RAUC 的 `Operation` 不是 `idle`（`busctl --auto-start=no`，RAUC 没跑就是没在装）；要写的分区只读（sysfs 的 `ro`）或者独占打不开（`O_EXCL`：挂着或者别人占着）。这些在写第一对以前都查，写保护的 LUN 不会写到一半才发现。
- 每一对：先再问一次 `phone-abslot` 和两处更新；只写不一样的；独占打开，边读边算哈希，要和演练时算的一样，`fsync`、丢掉页缓存，再从设备读回来比哈希；不一样就停。写到一半停了（断电也一样）：下次启动的还是在跑的、标过成功的这个槽，另一个槽一半新一半旧的固件不会被启动；它说拷了哪几对，再跑一次 `--write` 补齐以前不要启动另一个槽。
- 没有任何东西自动跑它：它不是服务，刷机脚本、系统更新都不调它；它是 `kario-system` 里的一个程序，在 USB 控制台里用 root 手动跑。6T 上怎么跑（只在稳定的手机上、先备份）见 [39](39-oneplus-6t.md) §15.7。
- 没做的：写以前把另一个槽的旧固件存一份（[39](39-oneplus-6t.md) §15.7 让测试的人手动存）；别的手机上成对又是本机独有的分区（不碰的名单只按高通的写）：在别的手机上先看演练列的对不对。

## 4. 刷机脚本不写什么

- 写、擦的只是分区表里角色要写（`boot`、`root`、`data`）和要擦（`dtbo`）的分区；A/B 布局的 `userdata` 是不碰的（`keep`）。脚本的 fastboot 包装（`fb`）对每个 `flash`、`erase` 再核对一遍，表里不让改的、禁写名单里的一律拒绝。`restore` 另有自己能写的一组（两个槽的 `vbmeta`、`boot`、`dtbo`、`vendor`、`system` 和 `userdata`），每个都要在分区表里、不在禁写名单里。`fastboot -w`、`fastboot format` 一律拒绝：它们用电脑上的 `mke2fs` 做文件系统，没有 Android 版的就在擦掉 userdata 以后失败（[39](39-oneplus-6t.md) §9）。
- 禁写名单在脚本里另有一份（`NEVER`，和 `tools/sku.py` 的相同，测试核对）：分区表把 `persist`、`modemst1`、`fsg`、`modem_a` 这类分区写成要写、要擦的角色时，脚本在写任何东西以前拒绝，演练也拒绝。`restore-efs` 只写表里角色是 `efs` 而且在名单里的分区，只从核对过的备份写。
- 写之前先读要写、要擦的每个分区的大小（`fastboot getvar partition-size:<名字>`）：手机上没有这个分区，或者镜像（sparse 镜像按展开后的大小算）放不下，一个字节也不写。
- 演练（`-n`）不用手机：先列出每个要写的分区、写哪个文件、多大、要和什么比，要擦的、不碰的、本机独有的分区，再列出每条 fastboot 命令。
- A/B 布局的 `test`、`flash` 只用一个槽，另一个槽的分区和属性都不动（报告 015：两个槽都写了同一个起不来的构建、userdata 也擦了，ABL 把两个槽的次数都用完，停在 fastboot，[39](39-oneplus-6t.md) §16.20）。标过「成功」的槽是上次真起来过的系统（OxygenOS、userdata 布局的 Kario、以前的 A/B 构建），新构建用完 7 次以后 ABL 退回的就是它。所以用的是没标成功的那个槽，两个都标过时用现在的槽；两个都没标时哪个也不知道起不起得来，拒绝，除非 `--slot a|b` 指定（另一个槽这时先 `set_active`，有 7 次）；`--slot` 指的是唯一标过成功的那个槽，拒绝。userdata 也不碰：OxygenOS 起不来空的 userdata（它的 fstab 没有 `formattable`，[39](39-oneplus-6t.md) §9），userdata 布局的 Kario 的根就在上面。
- 两种布局刷完后、`test` 启动前都 `fastboot --set-active=<用的槽>`：ABL 记下的不可启动清掉（2026-11-24 那台 6T 上，连续起不来的槽被标成不可启动以后，连 `fastboot boot` 都是 `Load Error`），这个槽重新数 7 次、「成功」标记清掉，起不来时 ABL 会换到另一个槽。userdata 布局用现在的槽，固件的槽就不换（两个槽的 `boot` 都写，userdata 上的根只配新的启动镜像，退回另一个槽也是新构建）。`restore` 写完后先设另一个槽、再设要起的槽，两个槽都有 7 次。`test`、`flash`、`restore` 写以前和设完活动槽以后都打出两个槽的状态（`fajita-flash.sh slots`：`current-slot`，每个槽的 `unbootable`、`retry-count`、`successful`）；两个槽都不可启动时说怎么出来（[39](39-oneplus-6t.md) §8.2 第 3 步）。
- 刷机在备份目录里记下布局、用的槽和 rmtfs 可写还是只读（`kario.txt`，不在 `SHA256SUMS` 里）；`restore` 两种布局写的一样，写完删掉它。
- 让基带写自己分区的构建（2026-12-05）：`flash` 在要写进根的镜像（userdata 布局的根文件系统、A/B 布局的根槽、`super`）里找 rmtfs 的 `ExecStart=` 行；有一行按名字交分区（`-P`）又不带 `-r`，就要备份里有本机独有的每个分区、和 rmtfs 1.3 交给基带而手机上有的每个分区完整的一份（文件的字节数等于 `partition-size`），差一个就一个字节也不写。`--rmtfs-without-backup` 只跳过这一项，危险；`backup-check` 只核对、不写（[39](39-oneplus-6t.md) §3.5）。
- 分区表里有 `super`（动态分区，§7.2）的（2026-12-04 起；以前一律拒绝）：`flash` 把整个 `super` 映像当一个分区写（`phone-super.bbclass` 做的：元数据加两个根槽，两个槽里都是这次的构建），里面的逻辑分区从不按名字写。`super` 装着两个槽的根，新的元数据也不留以前系统的任何东西，所以这样的表上 `flash` 写两个槽（两个 `boot` 都写，两个 `dtbo` 都擦）：没有以前的系统可以退回，用现在的槽（`--slot` 指定时用它），先给另一个槽次数、再设这个槽活动。`super` 要正好和映像一样大：映像的元数据里写着 `super` 的大小，手机上的分区大一点小一点都拒绝（板子文件写的大小不是这台手机的）。`test` 不写 `super`，照旧只擦这个槽的 `dtbo`、设活动、从内存起。宿主机测试 ✓（`fajita-flash-test.py`），**未上真机**；还没有用这个脚本、有 `super` 的手机（参考机的刷机见 §8.5、§8.8.3）。

## 5. 别的手机

| 机型 | 引导 | 槽谁管 | 根槽放哪 | 现状 |
|------|------|------|------|------|
| 一加 6T（骁龙 845，Android 9 出厂） | ABL，Android 启动镜像 | ABL（GPT 属性） | `system_a`、`system_b` | 写好了，**未上真机** |
| 一加 6（骁龙 845） | 同上 | 同上 | 同上 | 板子还没有 Yocto 机器和分区表，**未实现** |
| 骁龙 662 / 460 的手机（Android 10、11 出厂） | ABL | ABL | 没有物理的 `system_a`：`system` 在 `super` 里（动态分区）。Kario 的 `system_a`、`system_b` 是 `super` 里的逻辑分区：构建写整个 `super`，initramfs 照它的元数据建 dm-linear（§7.2） | 动态分区做了（2026-11-29，电脑上的测试 ✓），刷机脚本写整个 `super`（2026-12-04，§4），**未上真机**；板子文件还没有 `[partitions]` |
| 展锐 T610（Android 10、11） | SPL 和 U-Boot，Android 启动镜像 | U-Boot：AOSP 的 `bootloader_control` 在 `misc` 里 | 同上（`super`） | 槽的系统那一半做了（`slots = "bootctl"`，下面，2026-12-07，宿主机测试 ✓；2026-12-11 QEMU 的 U-Boot 盘用上了，QEMU 上 ✓；**未上真机**），板子文件和 Yocto 机器还没有，**未实现**（`super` 那一边同上一行）；展锐的 NV 分区（`prodnv`、`l_fixnv1`……）已在禁写名单里 |
| KaiOS 手机（[24](24-sku-framework.md) §7） | LK 或 lk2nd | 没有 A/B | userdata 里再分（[24](24-sku-framework.md) §7.3） | **未实现** |
| 自己的产品板（§8） | 我们改的厂商 bootloader（ABL、U-Boot），Android 启动镜像 | bootloader（ABL 的 GPT 属性，U-Boot 的 `misc`）；不用 initramfs 管槽（`state`）：锁着时 AVB 验的是 bootloader 选的那个槽（§8.2） | 自己定（§8.5）：`rootfs_a/b` 或 `system_a/b`，再加 `state`、`data`；量产时加 Kario 签名的 `vbmeta_a/b`（§7.1） | 分区的样子和 QEMU 的磁盘一样 ✓（QEMU，那里槽由 initramfs 管）；QEMU 磁盘的 vbmeta 在状态分区里（§7.1）；`vbmeta_a/b` 分区、验它的 bootloader 和产品板**未实现** |

**U-Boot 管的槽：`slots = "bootctl"`**（2026-12-07，宿主机测试 ✓；QEMU 的 U-Boot 盘 2026-12-11 用上了，QEMU 上 ✓；**未上真机**）

- 槽在 `misc` 里 AOSP 的 `bootloader_control`：2 KiB 处 32 个字节，槽后缀、魔数、版本、槽数，每个槽的优先级（0–15）、剩余次数（0–7）、成功、dm-verity 的标记，最后是前 28 个字节的 CRC-32。U-Boot 照它选槽（`ab_select_slot`：能起的槽里优先级高的，再是标过成功的，再是次数多的；没标成功的每次开机数一次），QEMU 的 `kario_boot` 就是这样（§8.8.4）。`tools/sku.py` 查什么见 §2。
- `phone-bootctl`（meta-phone 的 `phone-bootctl` 包，C）：命令和输出和 kario-bsp 的 `phone-abslot` 一样（`booted`、`slots`、`get-state`、`mark-good`、`mark-unbootable`、`set-active`、`status`），initramfs 和 RAUC 的后端对两种槽用同样的话。改法照 AOSP 的 boot control（`libboot_control.cpp`）：`set-active` 是优先级 15、6 次，另一个槽在 15 的降到 14，成功的标记不动；`mark-good` 是标成功、次数 1；`mark-unbootable` 是次数 0、不成功。能起是还有次数、没有 dm-verity 的标记；好是能起又标过成功。这次启动的槽是命令行上最后一个 `androidboot.slot_suffix`，没有就是 bootloader 选槽时写进去的后缀。CRC、魔数、版本、槽数对不上的读成 AOSP 这时做的默认值（两个槽优先级 7、7 次，在跑的那个标成功），要改时才照它写。只写这 32 个字节，写完 `fsync`；`misc` 别处的（AOSP 的 `bootloader_message`、Kario 的记录）不碰。`next-boot recovery|bootloader|normal`（2026-12-12，§8.4）另写 AOSP 的 `bootloader_message` 开头 32 个字节的命令：`boot-recovery`、`bootonce-bootloader` 或者空，后面补零；AOSP 写在它后面的 recovery 的参数救援模式用不上，不写；已经是那样时不写，`--dry-run` 也不写。`misc` 是内核叫 `misc` 的那个分区。
- RAUC：`rauc-bootctl`（`phone-bootctl-rauc` 包）是 `bootloader=custom` 的后端，做的和 `rauc-abl` 一样（每次改完重写 `/var/lib/slots/boot` 和它的备份，新槽试用时不写要退回的那个槽）。`system.conf` 用同一个 `system-abl.conf.in`：`PHONE_SLOT_KEEPER = "bootctl"` 时后端是 `rauc-bootctl`，`rauc-conf` 带上 `phone-bootctl-rauc`；更新包和 `abl` 一样带启动槽。
- initramfs：`partitions.conf` 写着 `slots=bootctl` 时走 bootloader 管槽的那条路（§3.3），用 `phone-bootctl` 代替 `phone-abslot`（`phone-initramfs` 装进去）：起这次启动的槽；标过成功的槽验不过时交给另一个（`give_up`：U-Boot 也不数标过成功的槽），另一个起来时记下退回；另一个也没标成功时进救援模式。
- 第一个用户是 QEMU 的 U-Boot 盘（`qemu-uboot.py`，§8.8.4，2026-12-11）：它的板子写着 `slots = "bootctl"`，过 `tools/sku.py` 的检查（测试核对），测试里的 `misc` 就照它的写法。`make yocto-uboot-test` 的构建（`yocto/kas/uboot-qemu.yml`）照这块盘的板子设管槽的、根槽、启动槽和 `super`：initramfs 带 `phone-bootctl`，盘上每个启动镜像的 ramdisk 前面带根槽的 verity 描述（`phone-abboot` 放的地方），initramfs 照 `androidboot.slot_suffix` 打开 `system<后缀>`；系统里是 `rauc-bootctl` 和 bootctl 的 `system.conf`，起来以后自己标成功（`rauc status mark-good`，测试里宿主机不再改 `misc`），装更新经 `misc` 换到另一个槽。这个构建的镜像是这块盘的，不是 runqemu 那块 A/B 盘的。QEMU 上 ✓（§6，2026-12-11）。还没有展锐的板子文件。

## 6. 验证

| 测试 | 测什么 |
|------|------|
| `tools/sku_test.py`（`PartitionsTest`） | 6T 在两种布局里写、擦什么；分区表的每条规则各有一个写错的例子（禁写名单里的分区当数据、当根、被擦，`efs` 不在名单里，重名，带后缀的一对……）；kas、`partitions.conf`、`phone.env` 里的值；QEMU 的板子和 wic、RAUC 的名字一致；`system-abl.conf.in` 填上 6T 的名字；脚本里的禁写名单和 `sku.py` 的相同；动态分区：`super` 的每条规则各有一个写错的例子，计划、kas、`partitions.conf`、`phone.env` 里的值，`rauc-conf.bbappend` 的 `do_install` 真跑一遍，根槽成了 `/dev/mapper/<名字>`；U-Boot 管的槽（`slots = "bootctl"`）：QEMU 的 U-Boot 盘的分区这样写过检查，每条规则一个写错的例子（没有一对 `boot`、没有 `misc`、名字不是 `misc`、`misc` 是一对、没写大小、小于 16 KiB、userdata 布局），`misc` 里 Kario 的记录的位置和规矩模块的头文件一样，`rauc-conf.bbappend` 按管槽的写后端（`rauc-abl`、`rauc-bootctl`，别的拒绝），initramfs、更新包、`rauc-conf` 按管槽带的包；bootloader 验 `vbmeta` 的参考机：kas 里有 `PHONE_AVB_SYSTEM`、`PHONE_VBMETA_SLOTS`、`PHONE_VBMETA_SYSTEM_SLOTS`（6T、initramfs 验的板子没有），照它们真跑 `do_install` 写出的 `system.conf` 里 `vbmeta`、`vbmeta_system` 各两个子槽、父槽是对应的根槽，不是两个名字的、只有 `vbmeta_system` 的、状态分区管槽时给了的都拒绝，两种更新包把两个映像当这两类槽的映像带上（新的两项在旧代码上不过） |
| `tools/slots_test.py`（`Bootctl`、`BootctlRauc`、`BootctlInit`） | U-Boot 管的槽（§5），`misc` 的映像照 `qemu-uboot.py` 的写法。`phone-bootctl`：改法和 AOSP 的 boot control 一样，dm-verity 的标记，`slots` 给的下一个槽和 U-Boot 的 `ab_select_slot` 的模型选的一样，这次启动的槽（命令行最后一个 `androidboot.slot_suffix`，没有就是 bootloader 写的后缀），`qemu-uboot.py` 读得懂它写的、它读得懂 `qemu-uboot.py` 写的，对不上的读成 AOSP 的默认值、要改时才写，演练和已经是那样时不写，`misc` 的别的字节（Kario 的记录）从不改，在 sysfs 里按名字找 `misc`，不认的参数拒绝；`next-boot`（2026-12-12）：`bootloader_message` 的命令（`boot-recovery` 规矩模块的 `kbp_rescue` 认成救援、`bootonce-bootloader` 照 `qemu-uboot.py` 的写法、`normal` 清掉），长的命令换成短的不留尾巴，`misc` 别的字节不变，没有叫 `misc` 的分区时拒绝、什么也不写（这两个在旧的 `bootctl.c` 上不过）。RAUC 经 `rauc-bootctl`：装到 B、健康以后留在 B；B 从没健康过，6 次以后退回 A；写之前标坏的槽不起；试用中不写要退回的槽；每次改完整个写、带备份；`boot` 坏了读备份。initramfs：`slots=bootctl` 读成 `phone-bootctl`；标过成功的槽验不过交给另一个，U-Boot 的模型下次起另一个；另一个也没标成功时进救援模式；另一个起来时记下退回（initramfs 交出去的和 `kario_boot` 拒绝的都记）；U-Boot 没给摘要（解锁着 `fastboot boot` 起的这次的启动镜像）时拒绝、`misc` 不动（2026-12-12，在旧的 `slot-init` 上不过：它把槽交了出去）。initramfs 的 4 个在旧的 `slot-init`、`slot-abl` 上不过，别的在旧代码上没有可测的 |
| `yocto/fajita-flash-test.py` | 模拟的 6T（假的 fastboot 报分区大小）：userdata 布局照旧；A/B 布局只写、只擦一个槽的那几个，最后 `--set-active`，userdata 和另一个槽不碰（标过成功的槽留着，两个都标过用现在的槽）；起不来的 A/B 构建用完次数以后，模拟的 ABL 退回另一个槽里的 OxygenOS、userdata 布局的 Kario（以前的脚本两个槽都写、userdata 也擦，模拟手机像报告 015 那样停在 fastboot），再刷还是写那个槽；两个槽都没标成功时拒绝，`--slot` 指定时先给另一个槽次数，指唯一标过成功的槽拒绝；`slots` 打出槽的状态，`test`、`flash`、`restore` 写以前和设完活动槽以后也打；每个要改的分区在第一次写以前量过；槽太小、少一个分区、userdata 太小都在写以前拒绝；分区表把 `persist`、`modem_a`、`fsg` 列成要写或要擦的，拒绝（演练也拒绝）；演练列出要写什么；布局和镜像对不上拒绝；两种布局的 `flash`、`test` 都把当前槽设为活动，ABL 标成不可启动、拒绝 `fastboot boot`（`Load Error`）的槽之后又起得来；启动镜像不带 initramfs（2026-11-24 以前的）、ramdisk 里没写 userdata 布局或没有 A/B 的根描述，拒绝；每个镜像按 `-S 64M`（`--chunk`）分块下载，丢掉 100M 以上一次下载的模拟手机照样写得进，`--chunk 512M` 写不进；备份里缺 `boot`、`dtbo` 时提醒。`restore`（[39](39-oneplus-6t.md) §9）：模拟的 ABL 数次数、退到另一个槽，模拟的 OxygenOS 只在一个槽的五个分区是一个版本、userdata 有 ext4（或空着而 fstab 说 `formattable`）时起来，`fastboot -w` 像 Debian 的 platform-tools 那样擦了才失败；以前的做法在上面像报告 011 那样起不来，现在的从跑过这个版本的槽起来，两种布局都是；没有 `--stock`、少一个镜像、两个包混着、哈希树是 0、`vbmeta.img` 描述别的分区、只有 f2fs、要 ext4 而没有 `mke2fs`，都在写以前拒绝（演练也是）；从不 `fastboot -w`、`format`；有 `super` 的分区表：`flash` 先量 `super`、写整个映像和两个槽的 `boot`，`system_a`、`system_b` 不按名字写，先给另一个槽次数再设活动，`--slot b` 设 b；`super` 比映像大、比映像小、手机上没有都在写以前拒绝；演练列出它和要对上的大小；`test` 不写 `super`（以前这样的表一律拒绝）；根的镜像里 rmtfs 不带 `-r` 的构建：备份缺两个 `oem_*`、一个分区的拷贝比分区短、手机上有 rmtfs 交的而备份里没有的分区（`study`），都在写以前拒绝，七个都完整（和 `partition-size` 一样大）才刷，`kario.txt` 记 `rmtfs=writable`；`--rmtfs-without-backup` 只跳过完整的核对；只读的构建照旧刷；演练把 rmtfs 的十种命令行读对（`-rPs`、`-o` 带参数、`rmtfsd` 不算）；A/B 布局的根槽也读；`backup-check` 什么也不写 |
| `yocto/super-test.py` | `phone-lpmake.py` 写的 `super`：和 AOSP 的 `lpmake` 逐字节相同（lpmake 做的两个映像的 SHA-256，组的上限是 `super` 能用的一半和正好是槽的大小各一套），每个槽的组的上限是 `super` 在元数据之后的一半（整 MiB；参考机的 8 GiB 是 4095 MiB，QEMU 的 `super` 正好两个槽、没有能长的地方），比它大的组、放不进组的槽拒绝，读回来一样，主的几何信息、元数据坏了用备份，校验和、版本、表的边界、条目大小不对的拒绝，PATH 上有 `lpdump` 时它也读得懂；`phone-super.bbclass` 的命令照 bitbake 那样跑（用 kas 覆盖给的变量）；`slot-super` 对着假的 sysfs 和一个照内核那样建设备的 `dmsetup`：表和 `phone-lpmake.py table` 的一样，设备里正是那个槽，`/dev/mapper/system_a`、`system_b` 在（假的 `dmsetup` 照 libdevmapper 那样只在 `DM_DISABLE_UDEV` 下建它们；以前的 `slot-super` 没有），每个槽的逻辑分区照它自己那个槽的那份元数据建（只有槽 b 的那份说 `system_b` 长了一段时，`system_b` 是两段、`system_a` 照槽 a 的；以前的 `slot-super` 取第一份对的，`system_b` 少了新的一段），槽自己的主的坏了用它的备份、从不用另一个槽的，一个槽的两份都坏了只不建这个槽，元数据都坏了、区段超出分区、没有这个逻辑分区、`dmsetup` 失败时不建；整个 `slot-init` 在假的根上跑：bootloader 管槽（槽 b）和状态分区管槽（`qemu-super.py` 的磁盘，槽 a、b）都经 dm-verity 起到 `switch_root`，没有 `super` 的 6T 照旧，2026-11-29 以前的 initramfs 在这两块板子上找不到根（重启、停在 shell）；有 root、`losetup`、`dmsetup` 时对着 loop 设备用内核的 device mapper 再跑一遍（否则跳过） |
| `make yocto-super-test`（QEMU，`qemu-super.sh`） | A/B 磁盘的两个根槽搬进一个 `super`（`qemu-super.py`）：initramfs 建好两个 dm-linear，槽 a、槽 b 各起一次，都过自测的第一个用例。2026-11-29 在 QEMU 上通过 ✓：两个槽各经 dm-linear 和 dm-verity 起来，自测的第一个用例都过（夜间整套，那次发布的 main 是 `10b018a`） |
| `yocto/qemu-uboot-test.py` | `make yocto-uboot-test` 的驱动（`qemu-uboot.py`）：它的板子过 `tools/sku.py` 的检查；它给 U-Boot 写的存储记录和 `misc` 里的出厂标记和规矩模块（`boot/policy`，测试里编译）写的逐字节相同，规矩模块读它写的、改一个字节的读成新设备的；AOSP 的 `bootloader_control` 的各位、CRC，坏了读成没有；头版本 0 的启动镜像（内核、ramdisk 按页对齐，超过 512 字节的命令行接进 `extra_cmdline`）；initramfs 前面的小 cpio；一次开机在控制台出现要等的那一行、QEMU 退出、超时时各自结束；fastboot 的 UDP 客户端对着一个照 U-Boot 的 `net/fastboot_udp.c` 回答的替身：命令、FAIL 的原因、分块下载，丢了的回答照序号再要、命令只执行一次，没有设备时按时放弃；后台读控制台的那一种等到要的行、停下、退出、超时；`misc` 里的命令和出厂标记、`frp` 的那一位、`userdata` 里做记号的地方，假内核的头；驱动等的词就是规矩模块（`oem kario-ship`、「the device is locked」）和 U-Boot 的配置、源码（UDP 的 fastboot 打开、`UUU`、`oem run` 关着，默认端口）里的。盘的板子是 `slots = "bootctl"`（2026-12-11）：initramfs 的 `parts_conf` 读成 `phone-bootctl`，启动镜像前的 cpio 带根槽的描述和签名（`phone-abboot` 放的地方），`uboot-qemu.yml` 设的值就是这块板子的，`rauc-conf` 照它们写 `rauc-bootctl`、`/dev/mapper/system_a/b`、`boot_a/b`、没有 `vbmeta` 子槽，驱动做的更新包和 `phone-bundle.bb` 的一样（`compatible`、格式、钩子、改名，描述的名字是钩子找的），`system_a/b` 在 `super` 里、写一个不碰另一个，从构建的盘拷来的分区整个拷回（零也写），从控制台读系统报的槽（`ota-test` 的控制台文件，中间夹着内核的行）；新加的 14 个和改了的 2 个（板子、小 cpio）在旧的 `qemu-uboot.py` 上都不过。链式的那一对（wt-avbchained，2026-12-12 接到这块盘上）：`vbmeta` 有链到 `vbmeta_system` 的描述（位置 1、系统钥匙的 SHA-1）和 `boot` 的哈希描述、没有哈希树描述，`vbmeta_system` 有根的哈希树描述，两个都只要 libavb 1.0，摘要是两个映像的；回滚号低的、链描述指别的钥匙的那两对照样做得出来；小 cpio 带系统钥匙的公钥（`/etc/phone/avb-system.pub.pem`，`slot-avb` 拿它验 `vbmeta_system`），公钥照 `ota-keys.sh` 那样写；别的根的描述照 `phone-verity` 那样签，`openssl cms -verify` 过；驱动把一对写进槽的两个分区；它等的 initramfs 的话就是 `phone-avb` 的格式串 |
| `make yocto-uboot-test`（QEMU，`qemu-uboot.sh`，§8.8.4） | U-Boot 带着 `kario_boot` 当 QEMU 的固件（`-bios`），磁盘照参考机摆（`qemu-uboot.py`，每个用例一次或几次开机，`-no-reboot`：复位就是这一次开机的结束），槽由 U-Boot 管（`slots = "bootctl"`，§5），每个用例都核对 U-Boot 起的槽和 initramfs 打开的根槽是同一个：好的开机（`good`：试用中的槽 a，绿色，回滚号不提，内核拿到 `androidboot.slot_suffix=_a androidboot.verifiedbootstate=green androidboot.vbmeta.digest=<摘要>`，没有 `kario.factory=1`，initramfs 认的就是 U-Boot 验的那一对，根是槽 a 的；系统自己把 a 标成功，`misc` 里 a 成功、次数 1；下一次开机把存着的两个回滚号（位置 0 是 `vbmeta` 的，位置 1 是 `vbmeta_system` 的）都提到那一对的 2）；`boot_a` 改了一个字节（拒绝，槽 a 标成不可启动、复位，下一次起槽 b，绿色，根是槽 b 的，系统起来、过自测的第一个用例）；vbmeta 用别的钥匙签（锁着：拒绝；解锁着：橙色，等 10 秒，照样起，词照给）；试用中的槽 b（2 次）的根槽验不过（启动镜像里的描述改了根 hash，签名对不上）：起两次 b，每次 initramfs 重启、U-Boot 数一次，第三次退回 a，根是 a 的；存着的回滚号 5 和 5、槽 a 的那一对 3（拒绝，槽 b 的那一对 5 照起、号不变）；装进另一个槽（`install`：槽 a 的系统用 RAUC 的命令行装宿主机给的更新包，RAUC 写 `boot_b` 和 `super` 里的 `system_b`，经 `rauc-bootctl` 在 `misc` 里让 b 活动；下一次起试用中的 b，根是 b 的，那个系统把 b 标成功）；没有能起的槽（`no-slot`：两个 vbmeta 都是别的钥匙签的，锁着：a 拒绝、复位，b 拒绝、红色，等 30 秒关机，不复位；下次开机找不到能起的槽，也等 30 秒关机）；重启进救援（`recovery`：`misc` 的命令是 `boot-recovery`，U-Boot 清掉它、命令行加 `kario.rescue=1`，initramfs 进救援模式、不打开根槽；下一次照常起）；系统自己要求重启进救援（`reboot-recovery`：宿主机不往 `misc` 里写什么；系统起来以后 `ota-test` 开一个 Shell，照开发者那样打开开发者连接（`devlink.script`：开发者模式打开、信任数据线那头的模拟电脑，和自测一样），再照经数据线的 SSH 会话跑 `phone-dev reboot recovery`；Shell 回答以前让 `phone-bootctl` 写下 `boot-recovery`，然后带着 `recovery` 重启；下一次 U-Boot 加 `kario.rescue=1`、清掉命令，initramfs 进救援模式，再下一次照常起，槽一直没变）。这一套 QEMU 上 ✓（2026-12-11，bt-work 的构建上，三组用例各拿一次锁）；`reboot-recovery` 2026-12-12 在 QEMU 上通过 ✓（gui-work 的构建，和 `recovery` 一起拿一次锁；三次开机 37 秒、13 秒、14 秒）。2026-12-12 起每个槽的 `vbmeta`、`vbmeta_system` 是链式的一对（§8.8.4 的「磁盘」），每次开机 U-Boot 验整条链、initramfs 再核对这一对和摘要；加了链式的七个用例：两个槽的那一对都是 2（`chain-good`：绿色，两个位置都提到 2，命令行上的摘要是这一对的，initramfs 认的就是 U-Boot 验的那一对，根是 a 的）；`vbmeta_system_a` 的描述改了一个字节（`chain-tampered`：拒绝，a 标成不可启动，下一次起 b）；`vbmeta_system_a` 用链描述以外的钥匙签（`chain-key`：拒绝）；存着 6 和 6，`vbmeta_a` 是 6、`vbmeta_system_a` 是 5（`chain-rollback`：拒绝，槽 b 的 6 照起、号不变）；`boot_a` 带另一个根的 verity 描述（照 `phone-verity` 那样签过），`vbmeta_a` 的哈希就是这个启动镜像的，`vbmeta_system_a` 担保的却是这次构建的根（`chain-root`：U-Boot 照绿色起，initramfs 以「`vbmeta_system` 里 `system` 的哈希树描述不是这个槽的 verity 描述」拒绝、交出 a，下一次起 b、根是 b 的）；U-Boot 验过槽 a 的那一对、起了内核以后，盘上换成 Kario 签的另一对（回滚号 6）（`chain-digest`：initramfs 以「这一对的摘要不是 bootloader 验的那个」拒绝、交出 a，下一次起 b、根是 b 的）；解锁着 `fastboot boot` 这次构建的启动镜像（`chain-fb-boot`：U-Boot 照橙色起、不给 `androidboot.vbmeta.digest`，initramfs 以「bootloader 没给摘要」拒绝，`misc` 不动（§3.3 的 `give_up`），下一次照常起 a、那一对照样核对）。2026-12-12 全部 21 个用例 QEMU 上 ✓（gui-work 的构建，四组 `UBOOT_ONLY` 各拿一次锁，连 bitbake 各约 4、6、2、2 分钟；`chain-fb-boot` 经 UDP 下载 37 MB 的启动镜像）。2026-12-07 那一套（盘照 `slots = "state"` 起，标成功由宿主机改 `misc`，没有 `install`、`no-slot`、`recovery`）在 QEMU 上通过 ✓（bt-work 的构建，7 个用例 12 次开机，约 6 分钟；好的那次开机经 `super` 的 dm-linear 和 dm-verity 起来，自测 2/2 过）。fastboot 的五个用例（`misc` 说 `bootonce-bootloader`，U-Boot 的 fastboot 走 UDP，§8.8.4 的「QEMU 上的 fastboot」）：锁着时读状态的 `getvar` 回答对，`download`、`flash`、`erase`、`boot`、`set_active`、`continue`、`oem format`、`oem run`、`getvar all`、分区大小、`reboot-recovery`、`flashing unlock_critical` 都以「the device is locked」拒绝，盘和存储记录不变，`reboot-bootloader` 下次回到 fastboot（`fb-locked`）；`frp` 的那一位没置时 `flashing unlock` 拒绝，置了以后清 `userdata`、解锁、下次开机橙色等 10 秒（`fb-unlock`）；解锁着 `erase`、下载加 `flash`、`set_active` 照做，厂商的 `oem` 照样拒绝，`flashing lock` 再清 `userdata`、锁上、下次绿色（`fb-lock`）；没出厂（`kario.factory=1`）的锁着的设备 `oem kario-ship` 写上标记，再写一次什么也不变，没有清它的命令，下次没有 `kario.factory=1`（`fb-ship`）；解锁着 `fastboot boot` 起下载的映像，橙色、等 10 秒、带词（`fb-boot`）。2026-12-07 在 QEMU 上通过 ✓（bt-work 的构建，12 个用例一起约 6.5 分钟，fastboot 的五个约 1 分钟；原来的七个照样过）；用什么都放行的替身构建的 U-Boot（`KASEXTRA=…:yocto/kas/uboot-qemu-stub.yml`）上五个都不过 ✓（同一天：锁着的命令照做、`frp` 没置也解锁、不清数据、不是橙色、没有 `kario.factory=1`） |
| `yocto/fajita-uboot-test.py` | 6T 的 U-Boot（[39](39-oneplus-6t.md) §5.1，`kario_boot` 的 ABL 那条路）。`fajita-uboot.py check`：对的镜像过；头的魔数和版本、页、各偏移、板名、头里的命令行和 `root=`、不是 gzip、不是 arm64 Image、U-Boot 的版本旧了或没有、环境、内核末尾没有设备树或后面还有东西、compatible、msm-id、board-id、帧缓冲的各项、开机画面的保留内存太小或带 `no-map`、ramdisk 不是 cpio 或里面有文件、超过 64 MiB、编进去的钥匙不是这把或格式不对，每样一个写错的例子，各自说出原因；钥匙的格式和 avbtool 的 `extract_public_key` 逐字节一样（有 openssl 时）；`FAJITA_UBOOT=` 给了构建出来的镜像时也核对它。`kario_bootimg.c`（`cc -std=c99 -Wall -Wextra -Werror -pedantic` 编）：启动镜像的各部分和大小，内核后面接的设备树（只认正好到末尾的那个），512 和 4096 字节扇区的 GPT（头和条目的 CRC 坏了、没用的条目、差一个字的名字），槽的标记，ABL 的命令行（最后一个词算、`orange` 才是解锁、ABL 说的槽、颜色取差的那个、传下去的 `androidboot.*` 不带 Kario 写的三个）。源码对得上：板名、环境、dtsi 和板子文件的屏幕、配方、kas、补丁、Makefile、kario-bsp 里机型的页和偏移（要 `KARIO_BSP_LAYERS`）。模块和检查在旧代码上都没有 |
| `yocto/fajita-flash-test.py` 的 `uboot-test` | 模拟的 6T：演练不要手机和备份，只打一条 `fastboot boot`；没有备份拒绝；`uboot-test` 起一次构建的 U-Boot，什么也不写、槽的属性不变，先打槽的状态；`uboot-test <镜像>` 起那一个；没有构建的 U-Boot 时说用什么构建；Kario 自己的启动镜像、头里有命令行或 `extra`、头版本 2、内核不是 gzip、一加 6 的、超过 64 MiB、不是启动镜像，都拒绝、什么也不起，演练也拒绝；多给参数、`--slot` 拒绝；ABL 要起的槽标成不可启动时拒绝。旧的 `fajita-flash.sh` 上这些都不过 |
| kario-bsp 的 `tests/abslot-test.py` | `phone-abslot` 的 `booted`、`slots`、`set-active`、`mark-unbootable`、`get-state`、`mark-good <槽>`，在 512 和 4096 字节扇区的 GPT 磁盘镜像上：两份 GPT 都改、CRC 对、别的字节不变、演练不写、不认的参数拒绝；用 6T 的 ABL 给 Kario 的命令行（没有槽后缀），`booted`、`mark-good` 取活动的槽 |
| `tools/slots_test.py`（`SlotAbl`、`UserdataLayout`、`AblGivesUp`）、kario-bsp 的 `tests/rauc-abl-test.py`（`AblSlots`） | RAUC 经 `rauc-abl` 在 GPT 磁盘镜像上：装到 B、健康以后留在 B；B 从没健康过，7 次以后（照源码读的 ABL 模型）退回 A；写之前标坏的槽不启动；改了活动标记以后 `get-current` 仍是正在运行的槽。标过成功的槽验不过（`slot-init` 重启前那一段，kario-bsp 的 `phone-abslot` 改 4096 字节扇区的 GPT 镜像）：它不可启动、另一个活动，ABL 模型下次起另一个；`boot_<槽>` 里不是这次的启动镜像、根分区没找到、另一个没标成功时 GPT 一个字节不改；试用的槽照旧由 ABL 数 7 次（`AblGivesUp` 要 `KARIO_BSP_LAYERS`，`make sku-check` 给）。initramfs 读 `partitions.conf`（只解析不执行），判断数据分区上有没有文件系统、只在空的分区上做 ext4。userdata 布局：在 sysfs 里按分区名找数据分区（等它出来），读写挂上，另一个分区（`root=` 指的）有根文件系统也不管；不是 ext4、没有 `/sbin/init` 的不挂，从不格式化；整条命令行分段写进日志（每行不过 1024 字节） |
| `make yocto-userdata-test`（QEMU） | 4096 字节扇区的 SCSI 盘上摆着 6T 的分区名，`userdata` 里是镜像的根文件系统（加上 6T 的 `/init` 和 fstab 的 `/` 行），命令行末尾模拟 ABL 追加的 `root=`：经 initramfs 都起来、过了自测的第一个用例；不带 initramfs 时追加的 `root=` 让内核挂错分区或一直等（[39](39-oneplus-6t.md) §8.2）；最后两次开机：用 debugfs 弄坏、像断电一样没卸载的 userdata 先查后修再挂，Shell 说修过了，下一次断电后的检查没什么可修（§8.7） |
| `make yocto-userdata-test`（QEMU）的 A/B 布局 | 同一种盘摆成 A/B 布局：`system_a` 里是镜像的 dm-verity 根槽，ramdisk 里有它的描述和 6T 的 `partitions.conf`（`slots=abl`；QEMU 里没有 `phone-abslot`，取槽 a）。槽经 dm-verity 打开；槽里 ext4 的超级块改一个字节，挂不上（`its data does not match the root hash`）、照旧重启，不停住；同一块盘带 `phone.debug=hold` 时停住（`DEBUG HOLD`）、30 秒后还在，控制台上的 shell 回话，USB 串口上的 shell 经 dummy_hcd 从宿主一边的 `ttyACM0` 回话、只跑打给它的（§3.3）。2026-12-01 ✓；以前的 `slot-init` 上停住的那一项不过（重启了），后两项也就没跑；一开始就起 USB 串口 shell 的 `debug_hold` 上最后一项不过（它把 `ttyACM0` 打开时回显的提示符当命令跑了）。同一块盘（拷一份、不用快照）不带自测起两次，每次宿主一边的 OpenSSH 经模拟器转发的 22 端口以 root 登录（开发镜像的空密码）、跑一条命令：根是只读的 dm-verity 槽，主机密钥在 `/var/lib/dropbear`，第二次给的还是第一次那把（`ab-ssh`、`ab-ssh-again`，报告 017 §6）：**未验证** |
| `tools/phone_chroot_test.py` | `on-phone.sh partitions`：手机上的分区、字节数、板子文件给的角色，板子文件里有、手机上没有的 |
| `ota/avb`（Go） | vbmeta 的解析和验签（§7.1），Go 做的和 avbtool 做的映像：头、辅助块、签名里改一个字节，别的钥匙签的、没签名的、标记里关掉验证的，截断的、长度和偏移乱写的都拒绝（还有模糊测试）；avbtool 的哈希树和 veritysetup 格式的一样（root digest 相同）；公钥的几种写法；存最小回滚号的文件；链描述（分区、回滚号位置、公钥、标记，一个分区只许一个，公钥越界的拒绝），vbmeta 摘要（libavb 交给内核的那个）照映像本身算、不带分区后面的填充、按链的顺序，avbtool 做的那一对上和 `calculate_vbmeta_digest` 的一样 |
| `cmd/phone-avb`、`tools/slot_avb_test.py` | initramfs 的检查（§7.1），vbmeta 都是构建用的 `phone-avb.py` 拿 avbtool 做的：`slot-init` 打开槽的那一段对着模拟的状态分区（veritysetup 和 mount 是记录调用的替身），好的打开；改过的、别的钥匙签的、别的构建的、回滚了的、存着最小值时没有 vbmeta 的、最小值的文件坏了的都拒绝，不调 veritysetup；vbmeta 以前写的槽照旧打开；好的槽提高最小值，之后旧的拒绝；描述先验；bootloader 管槽、又不验 vbmeta 的板子（6T）不看 vbmeta。bootloader 验的板子（`avb=bootloader`，§8.8.1）：分区里的 `vbmeta` 和 `vbmeta_system` 链对了、摘要是命令行上最后一个 `androidboot.vbmeta.digest` 的就打开（不存最小值：回滚号低的那一对也开，状态分区里的最小值不读不写）；没有摘要、摘要不对（换成别的那一对、旧的那一对、`vbmeta_system` 换成别的、只改了没签名的填充）、`vbmeta_system` 改过的、链描述指别的钥匙的、`vbmeta_system` 用 `vbmeta` 的钥匙签的、少了哪个分区的、别的构建的那一对（担保的是另一个根）都拒绝；`slots = "state"`、`avb=bootloader` 的盘照旧验状态分区里的（QEMU 的 U-Boot 盘以前是这样，2026-12-11 起槽由 U-Boot 管）。链的两个测试在旧的 `slot-avb`、`slot-init` 上不过（不验就开了槽，10 处失败），新加的 `phone-avb chain` 的测试在旧代码上编译不过 |
| `yocto/avb-test.py` | 构建用的 `phone-avb.py`：原样的 avbtool 做出 vbmeta、`verify_image` 过；改过的启动镜像、改过的树、别的构建的描述、没有钥匙都让构建停下；版本到回滚号。链式的那一对（`--system-out`）：`info_image` 看 `vbmeta` 有链到 `vbmeta_system` 的描述（位置 1、系统钥匙的 SHA-1）和 `boot` 的哈希描述、没有哈希树描述，`vbmeta_system` 有回滚号、根槽的哈希树描述，头里的位置是 0，两个都只要 libavb 1.0；各用各的钥匙 `verify_image` 过，`calculate_vbmeta_digest` 是两个映像的；改过的树、`vbmeta` 的钥匙验 `vbmeta_system` 都不过；系统钥匙没有、不是 initramfs 信的、根不是描述的、映像要更新的 libavb 的（头里写了位置，第一版就是这样，U-Boot 不认）都让构建停下；令牌里的两把钥匙签出来和钥匙文件签的逐字节相同。新的四个在旧的 `phone-avb.py` 上都不过（不认这些参数） |
| `cmd/phone-ota-delta`（`TestVerityHook`、`TestDeltaHook`） | 包的钩子：写槽以前删掉这个槽旧的 vbmeta，写好以后放上包里的；另一个槽的不动；不带 vbmeta 的包、装失败的都不留 vbmeta |
| `cmd/phone-rescue`（Go）、`tools/rescue_test.py`、`tools/rescuefont_test.py`、`yocto/qemu-rescue-test.py` | 救援模式（§8.4）。`phone-rescue`：两个键分在两个输入设备上也认、只按一个不进、等输入设备出来、没有设备时说哪个键没有、只报边沿的键按收到的按下算；画面上下移动、选、返回，开始时还按着的键要先松开，主画面没有返回，清除默认是取消，日志翻页，没按键时超时，按宽度折行（中文在汉字之间断，标点不放错行）；中文的字：读字体、交给 VT 的调用和别名、装不上就画英文、英文和西班牙文不碰它，生成器（`tools/rescuefont.py`）缺字、不占一格的字、超过 512 个都停下，它做的字体由 Go 读回来对过；`oemunlock off` 只清 `frp` 最后一个字节的最低位（别的位、别的分区不动，再来一次照样），`on` 和别的写法不收，没有 `frp` 时退出码 3。`rescue` 脚本（`slot-abl`、`slot-choose`、`data-wipe` 一起 source，替身记下调用，PATH 上只有 busybox 有的那几样）：好的槽三次没健康第四次进、计数从头来、计数文件只解析不执行，充电和工厂模式的开机不算；命令行上只有 `kario.rescue=1` 这一个词才进（`=0`、`=10`、前面多字母的都不算），主画面的原因是 `asked`，`slot-init` 两种管槽的路上都先看按键再看它；按的键是板子的（`partitions.conf` 的 `rescue_keys=`，`tools/sku.py` 写的那一行也照样读得懂），没有这一行或者没有这个文件就是音量下和电源键，`rescue_keys=` 空着就不看键，别的写法（不是 `phone-rescue` 认得的名字、命令、通配符、大写、制表符）一律不用、照旧用那一对，也不执行；计数和清除请求都整个写（改名前后都 sync）；只认 USB 和 SD 卡上的 vfat、exFAT，手机自己的存储不认；存日志进一个新目录、两次两个，卡上原有的不动；清除先问，取消什么也不写，有状态分区时重做数据分区、身份和防盗锁的记录留下，没有状态分区时就地清空、不重做，失败时说原因、请求留着；两种都在写下请求以后、清除以前用 `phone-rescue oemunlock off` 关掉「允许 OEM 解锁」，关不掉时日志里写明、照样清除，没有 `frp` 的板子不提（这几条在原来的脚本上失败）；装更新时 RAUC 拿到 `--override-boot-slot=<好的槽>`、只读挂卡、分区名的链接和 `/var/lib/slots` 都对，名字怪的包不列，取消、返回不装，签名不对时说 RAUC 的原因，没有包、没有 RAUC、没有状态分区时说明；没有 `phone-rescue` 时退回原来的路；语言只认 `lang=<代码>`，Shell 提供的每种语言照它写的那样都认；除了清除，数据分区从不挂；`slot-init` 在选槽以前、`exec sh` 以前调它。QEMU 的按键驱动：按住两个键直到主画面出来，选一项先移到它再回车，等最后一个键之后的画面，截屏（`shot:`），没有这一项、没有主画面、QEMU 不收按键、截不了屏时失败 |
| `make yocto-rescue-test`（QEMU，`qemu-rescue.sh`） | 一块 A/B 磁盘开 8 次：三次不健康（没有显示设备）以后第四次自己进救援模式、状态分区里的计数对；经 QMP 在 USB 键盘上按住音量下和电源键进：看日志、存到 U 盘（FAT 映像）、从 U 盘装构建的整包、重启后槽 b 在试用；再进：清除先取消、再清除，数据分区里放的文件没了，这一次另接一块只有 `frp` 的盘（`yocto/qemu-frp.py`），那一位先置上，清除时日志里有 `OEM unlocking off`、之后是 0（2026-12-12 加，QEMU 上 ✓）；最后状态分区里写 `lang=zh-Hans` 再进：装上中文的字、标题是中文、截屏（`rescue-test/zh/main.ppm`）。✓（2026-11-30，QEMU 的构建：9 项都过；从 U 盘装大约 110 秒）；中文那一次（2026-12-06 加的）还没跑，**未验证** |
| `scripts/yocto-check.py` | 新的配方、类、脚本（shellcheck） |
| `programs/abcopycmd`（`phone-abcopy`，§3.7） | 假的 sysfs 和设备文件，分区表是报告 016 里 6T 的（27 对固件）：演练列出 27 对、哪些一样哪些不一样、不拷的，什么也不写；`--write` 只写不一样的，写完和在跑的槽的一个字节不差，系统的、本机独有的不动，再跑一次什么也不写；在跑的是 b（`root_b`）时从 b 拷到 a；什么也不写就拒绝的 11 种（下次启动的是另一个槽、没标成功、打开的根和 bootloader 说的不是一个槽、Shell 这次开机在装、Shell 的记录读不了、RAUC 在装、一对大小不一样、设备大小和 sysfs 不一样、两个分区同名、倒数第二对只读、没有 `phone-abslot`），要写的分区打不开时也什么都不写；上次开机的记录、RAUC 没跑、没有 `busctl` 时照常拷；中途 RAUC 开始装，拷完两对就停，其余不动；读回来不一样时停下、说哪一对写了一半；`stage.sh` 和 `kario-system` 里有它。有 root、`losetup`、`sgdisk` 时再对着环回设备上 sgdisk 写的 GPT 跑一遍（内核读到的分区名、别人独占着的分区、从设备读回来），否则跳过：构建机上不是 root，**没跑过** |

没有测试跑过的：`phone-fajita-ab.yml` 里的 `vbmeta` 没构建过，**未验证**（QEMU 的构建 2026-11-29 用 `phone-avb.bbclass` 和 `avbtool-native` 做了 vbmeta，更新包带着它，QEMU 上为它加的两段（[25](25-system-update.md) §3）同一天通过 ✓）；`slot-init` 里 A/B 的那一段过了打开槽的部分（数据分区、`phone-abslot` 写槽的状态、`switch_root`）在真的内核上（`super-test.py` 在假的根上跑过整段，QEMU 上只跑到槽打开、验不过时重启或停住，§3.3；userdata 布局的那一段在 QEMU 上整段跑过）；更新包里的启动槽（6T 的更新包照 `phone-bundle.bb` 带上它，2026-11-27 构建过一个：008 的试用 A/B 镜像的，[39](39-oneplus-6t.md) §11；2026-11-29 又一个，011 的 `trial-ab`；包里有什么没拆开看过，也没装过）；`phone-abboot.bbclass`、`phone-fajita-ab.yml`、`rauc-conf` 生成的 `system.conf` 2026-11-24 起构建过多次，镜像没开过机；动态分区：`phone-super.bbclass` 没在 bitbake 里构建过（它的命令在 `super-test.py` 里跑过；`make yocto-super-test` 的 `super` 是 `qemu-super.py` 写的，initramfs 和它里面的 `dmsetup` 是构建出来的）；手机上的一切。

## 7. Android 的新分区机制：Kario 要哪些

> 状态：决定了（2026-11-26，负责人问 Kario 要不要现代安卓的这几样）；AVB 的 vbmeta 和 initramfs 对它的检查 2026-11-29 做了（§7.1，QEMU 上**未验证**），动态分区 2026-11-29 做了（§7.2，**未上真机**），锁上的 bootloader、Virtual A/B 和 dlkm **未实现**；6T 上的做法（§3）不变。2026-12-03 负责人要参考机有自己的 bootloader、链式验证和动态分区：两处改了（链式的 `vbmeta_system`、产品板也用 `super`），整套在 §8.8。链式的 `vbmeta_system`、bootloader 验的板子上 initramfs 对链的检查和 RAUC 的 `vbmeta` 子槽 2026-12-07 做了（§7.1、§8.8.1、§8.8.3，宿主机测试 ✓，没有哪台参考机构建过，**未上真机**）。

| 机制 | 安卓用它做什么 | Kario |
|------|------|------|
| AVB（`vbmeta`，链式验证） | bootloader 验 vbmeta 的签名，再按里面的描述验 boot、dtbo、system……；回滚号防降级 | **要**：vbmeta 和 initramfs 的检查做了，锁上的 bootloader 量产时做（§7.1）；参考机链到 `vbmeta_system`（§8.8.1） |
| 动态分区（`super`） | `system`、`vendor`、`product` 这些逻辑分区放在一个 `super` 里，大小可以互相让 | **兼容别的手机，参考机也用**：Android 10 起出厂的手机上把 Kario 的槽放进 `super`（§7.2，2026-11-29 做了）；参考机的根槽也在 `super` 里（2026-12-03 改，§8.8.3） |
| Virtual A/B | 每个分区只留一份，更新写进快照，新系统起来以后合并 | **以后给存储小的手机做**（§7.3） |
| `vendor_dlkm`、`system_dlkm` | 内核模块按谁构建、谁签名分进不同的分区 | **不要**（§7.4） |

### 7.1 AVB：vbmeta 已做，锁上 bootloader 量产时

> 状态（2026-11-29）：构建出 Kario 签名的 vbmeta，phone-initramfs 在 QEMU 的磁盘上打开根槽以前验它（签名、根槽的哈希树描述、回滚号）：已实现，宿主机测试 ✓；QEMU 的系统更新测试为它加的两段 2026-11-29 通过 ✓（改过的 vbmeta 和低于存着的最小值的回滚号都当场被拒、回到另一个槽；夜间整套，那次发布的 main 是 `10b018a`）。6T 的构建也做 vbmeta，不写到手机上。bootloader 验 vbmeta（锁上的手机）**未实现**。2026-12-07：有 `vbmeta_system`、bootloader 验它的板子（参考机）构建出链式的那一对，bootloader 管槽时 initramfs 读分区里的这一对、核对 bootloader 给的摘要（下面「链式的 `vbmeta_system`」，§8.8.1），宿主机测试 ✓。2026-12-12：QEMU 的 U-Boot 盘上每个槽都是链式的那一对，U-Boot 验链、initramfs 核对摘要，摘要对不上的（另一个根的描述、U-Boot 起了内核以后换掉的那一对、解锁着 `fastboot boot` 起的、没有摘要的）都被拒，QEMU 上 ✓（`make yocto-uboot-test`，§8.8.4）；参考机**未上真机**。

以前的链：启动镜像里带着根槽的签名 verity 描述和验它的 CA 证书，phone-initramfs 验描述的签名，dm-verity 守着根槽（§3.3，[25](25-system-update.md) §0）。可启动镜像本身没人验：6T 的 bootloader 解锁着（橙色状态），换一个自己的 boot（连同里面的 CA 证书）就绕过了整条链（[25](25-system-update.md) §4 的「引导链」）。产品上信任的根是厂商的 bootloader（高通的 ABL、联发科的 LK），它们讲的就是 AVB，所以 Kario 照它做，不另做一套：

- **vbmeta 里有什么**（`phone-avb.bbclass` 的镜像类型 `vbmeta`，`yocto/meta-phone/files/phone-avb.py` 调 avbtool 做）：
  - 根槽的哈希树描述：avbtool 对根槽映像的数据（`hash_offset` 以前的部分）重算哈希树，用 phone-verity 的盐。avbtool 的树和 veritysetup 的（格式 1、没有超级块、上层在前）逐字节一样，所以描述里的 root digest 就是 verity 描述的 root hash，树的位置（`tree_offset`）就是 `hash_offset`；构建时核对这两样，`ota/avb` 的测试也拿 avbtool 做的映像核对过。不带 FEC（槽没有，dm-verity 也不用）。根槽自己不加 AVB 的尾部：RAUC 和增量包写的槽，布局不变。
  - 启动镜像的哈希描述，只在有 A/B 启动镜像（`phone-abboot`）的构建里（6T）：avbtool 在启动镜像的副本上 `add_hash_footer`，只取它的描述；写到手机上的启动镜像不带尾部（libavb 按描述里的 `image_size` 读分区开头那么多字节）。
  - SHA256_RSA4096，Kario 的 AVB 密钥签名；回滚号是发布版本的（下面）。
  - 构建时 `avbtool verify_image` 对着根槽映像和启动镜像验一遍（签名、哈希、整个哈希树），再核对 root digest、盐和大小都是 verity 描述的；对不上构建就停。
- **包含的描述，不用链式分区**（2026-12-03 改了：参考机用链式的 `vbmeta_system`，为什么在 §8.8.1，2026-12-07 做了，下一条；QEMU 和 6T 的构建照下面的做，它们没有 `vbmeta_system` 分区）：一把钥匙签一个 vbmeta，boot 的哈希和根槽的哈希树直接放在里面。链式分区（`chain_partition`）让 boot 或根槽带一个自己签名的 vbmeta 尾部，好处是那个分区单独换时不用换顶层的 vbmeta；可 Kario 的启动槽和根槽总是一起写（刷机脚本、RAUC 的父子槽，§3.3），省不下什么，反倒多一把钥匙、一个回滚号的位置，根槽还要加尾部（RAUC 的块哈希索引、增量包的应用器都按现在的布局写槽），厂商的 bootloader 认不认链式分区也要另试。2026-11-26 定的是 vbmeta 里不放根槽的哈希树、根槽只接在启动镜像里的签名描述后面；现在两样都有，initramfs 核对它们说的是同一个 root hash，dm-verity 的表照旧从签名的 verity 描述来，那时的理由 1、3 仍然成立；理由 2（initramfs 要带 libavb）换成了一个小的 Go 解析器（`ota/avb`：只认用到的描述，照 libavb 的规则查每个长度和偏移）。
- **链式的 `vbmeta_system`**（2026-12-07；板子有 `vbmeta_system` 分区、bootloader 验它时，`tools/sku.py gen` 在 kas 覆盖里写 `PHONE_AVB_SYSTEM`，它的名字；今天只有参考机）：`phone-avb.py vbmeta --system-out` 把根槽的哈希树描述放进 `<镜像>.vbmeta_system`，用 Kario 的系统 AVB 密钥（`PHONE_AVB_SYSTEM_KEY`，开发时是 `ota-keys.sh` 生成的 `avb-system.key.pem`；令牌里的用 `PHONE_AVB_SYSTEM_PKCS11_URI`，同一个库）签；`vbmeta` 只带启动镜像的哈希描述和一个链到 `vbmeta_system` 的链描述（系统钥匙的公钥、回滚号的位置 1），用 `avb` 签；两个都带发布版本的回滚号。位置 1 只写在链描述里：libavb 验链过去的映像时用的就是它；写进 `vbmeta_system` 自己的头，avbtool 就标成要 libavb 1.2，U-Boot 2026.01 带的 libavb 不认（`ERROR_UNSUPPORTED_VERSION`，2026-12-07 在 QEMU 上看到的，§8.8.4），所以构建核对两个映像都只要 libavb 1.0，不是就停。构建时各用各的钥匙 `verify_image`（`vbmeta` 的链描述对着系统钥匙核对；avbtool 顺着链验时会拿 `vbmeta` 的钥匙去验 `vbmeta_system`，所以分开验），再核对 `vbmeta_system` 的 root digest 是 verity 描述的；系统钥匙不是 `PHONE_OTA_KEYS` 里 `avb-system.pub.pem` 的、根不是描述的，构建都停。链式的那一对写在分区里，不放进出厂的状态分区（initramfs 从分区读，`slot-avb` 的 `avb_chain`）。根槽照旧不加尾部。
- **phone-initramfs 验它**（`slot-avb`，`phone-avb check`；bootloader 管槽又验 vbmeta 的板子走另一条，`phone-avb chain`，§8.8.1）：状态分区里每个槽一个 `vbmeta_<槽>.img`；`veritysetup open` 以前：
  1. 签名：只认 Kario 的 AVB 公钥（`/etc/phone/avb.pub.pem`，和镜像一起构建）；没签名的、算法不认的、标记里关掉了验证的（avbtool 的 `--set_hashtree_disabled_flag`、`--set_verification_disabled_flag`）都拒绝；头和辅助块的哈希、RSA 签名都要对。
  2. 回滚号不小于状态分区里存的最小值（`/state/rollback_index`，一行 `rollback_index=<数>`）。
  3. 根槽（`rootfs`）的哈希树描述正好一个，而且就是这个槽的 verity 描述：root hash、盐、数据块数、树的位置都一样。vbmeta 是又一道签名加上回滚号，不是另一条打开槽的路。
  4. 给了 `-image` 时核对哈希描述（给以后验启动分区用；QEMU 的磁盘没有启动分区）。
  哪一样不过，都和描述验不过一样：当场换回好的那个槽（[25](25-system-update.md) §1），原因写进内核日志（`phone-initramfs: slot a: vbmeta: …`）。没有 vbmeta 的槽，存着的最小值还是 0 时照旧只用 verity 描述（vbmeta 以前写的槽、旧构建的更新包、QEMU 的发布版测试里起旧磁盘），大于 0 就拒绝。存最小值的文件坏了（不是一行 `rollback_index=<数>`）时，带 vbmeta 的槽一律拒绝：宁可起不来，也不当成 0。
  QEMU 上内核和 initramfs 是外面传进去的，谁也不验它们：这里验的是根槽和回滚号，整条链要 bootloader 先验 boot（量产时，下面）。
- **防回滚**：回滚号由发布版本算：`主 × 1000000 + 次 × 1000 + 补丁`（`1.2.3` 是 `1002003`；预发布版和正式版一样，开发构建是 0；哪一段过了 999 构建就停）。每个发布版都加（以前**未定**的这样定：版本只增不减，号跟着增，不用另记）。initramfs 打开「好」的那个槽（状态里 `good=` 是它）时把存着的最小值提到它的回滚号；试用中的新槽不提，所以健康检查以前退回旧槽照样起得来（AVB 的建议就是这样）。退回总是退到好的那个槽，它的号已经算进最小值里，不会因此起不来。提的时候写不进（状态分区满了）不拒绝这个槽，日志里说一句。
  最小值存在状态分区里，不是防重放的存储：拿着关了机的手机、能写磁盘的人可以把它改回 0，再写进一个旧的、签名对的槽。它挡的是装错包、在线的降级和只能写槽的人；真正的防回滚要 bootloader 把值放进 RPMB（高通）一类防重放的存储（**依赖硬件**，**未实现**）。
- **更新包带上 vbmeta**：状态分区管槽的板子（QEMU）的整包，和目标是这个构建的映像的增量包，多带一个文件 `<镜像>.vbmeta`。包的钩子（`verity-hook`、`delta-hook`）写槽以前删掉这个槽旧的 `vbmeta_<槽>.img`（和旧描述一起），写好了先放 vbmeta（写 `.new` 再改名），再放描述。它不是 RAUC 的槽：已经在跑的旧系统的 `system.conf` 里没有 vbmeta 这一类槽，RAUC 遇到包里有它没有的槽类的映像就拒装，从旧版本来的更新就断了；QEMU 的磁盘也没有 vbmeta 分区，和描述放在一起最自然。不带 vbmeta 的包（旧的构建）装完，那个槽没有 vbmeta，最小值大于 0 时起不来，防回滚要的正是这样。bootloader 管槽的板子（6T）的包不带：手机上不写 vbmeta（下面）。有 `vbmeta_a/b` 分区、bootloader 验它的产品板，`vbmeta` 和 `vbmeta_system` 是 RAUC 的子槽（父槽是根槽，2026-12-07，§8.8.3）。
- **密钥**：开发时每个构建目录一把（`yocto/ota-keys.sh` 生成 `avb.key.pem`、`avb.pub.pem`，4096 位 RSA，和模块密钥一样不进 git；还有签 `vbmeta_system` 的 `avb-system.key.pem`、`avb-system.pub.pem`，只有带 `vbmeta_system` 的板子用，那时 initramfs 里多一个 `/etc/phone/avb-system.pub.pem`），`PHONE_AVB_KEY` 换成产品的。产品的 AVB 密钥放在哪、谁管，内部的密钥策略里还没有这一项，要负责人加；`ota-keys.sh` 给缺这把钥匙的密钥目录都生成一把，产品的也一样，所以第一次做产品构建以前要先放进产品的钥匙。
  **钥匙也可以留在 PKCS#11 的令牌（HSM）里**：`PHONE_AVB_PKCS11_URI` 是私钥的 RFC 7512 地址（如 `pkcs11:token=kario;object=avb;type=private?pin-source=file:/run/kario/avb-pin`），PIN 只经 `pin-source` 指的文件给，地址里写着 `pin-value` 构建就停；`PHONE_AVB_PKCS11_MODULE` 是令牌的 PKCS#11 库。设了地址，`phone-avb.py` 先从令牌读出公钥，avbtool 拿这把公钥、经 `--signing_helper_with_files` 签：助手是工作目录里的一个脚本，跑 `phone-avb.py sign`，用 OpenSSL 的 pkcs11 提供者（`pkcs11-provider-native`，meta-oe 的配方，只在设了地址时才构建）对 avbtool 给的、已经补齐的摘要做不加填充的 RSA 签名，和 avbtool 自己用钥匙文件时的 `openssl rsautl -raw` 一样；构建里从来没有私钥文件。令牌拒绝 PIN 时构建停下，说「the token refused the PIN」。不管用哪种钥匙，`PHONE_OTA_KEYS` 里 phone-ota 的 `avb.pub.pem`（initramfs 拿它验 vbmeta）必须就是签名的那把钥匙的公钥，不是就停（以前对不上要到开机时 initramfs 拒绝每个槽才看出来）；`phone-avb.py pubkey --pkcs11-uri … --out avb.pub.pem` 从令牌写出这个文件，第一次用令牌构建以前放进密钥目录。宿主机测试（`yocto/avb-test.py`，`make test` 里跑）用一个假的 `openssl` 扮令牌：用令牌签出来的 vbmeta 和用钥匙文件签的逐字节一样，PIN 错、令牌的钥匙不是 initramfs 认的、地址里带 PIN 都让构建停下，构建目录里没有私钥。**未验证**：真的 SoftHSM2 令牌（构建机上没装，kario-internal 的 `ops/setup.sh packages` 装它）、真的 pkcs11 提供者，和 kas 的容器里够不够得着令牌的库（要把它挂进容器，**未实现**）。
- **avbtool**：AOSP `external/avb` 的 `avbtool.py`（提交 `761178607206`，MIT 许可，文件头里写着）原样放在 `yocto/meta-phone/recipes-devtools/avbtool/files/`，`avbtool-native` 配方只装这个脚本（要 python3、openssl）；只在构建机上跑，不进镜像。手机上验 vbmeta 的是 `phone-avb`（`phone-fw-avb` 包，进 initramfs，约 3 MB）。
- **6T**：A/B 布局的构建也做 vbmeta（`phone-fajita-ab.yml`：启动镜像的哈希和 `system` 的哈希树，检查同上），刷机脚本不写它，更新包不带它，initramfs 在 bootloader 管槽的那条路上（`slot-abl`）也不验它：解锁的 ABL 是橙色状态，vbmeta 对不上照样启动（AOSP 的设备状态文档；`boot_a` 里装着 Nura 的那台 6T 就是这样起来的），而 bootloader 不验 boot 时，initramfs 自己验 vbmeta 也挡不住换掉的 boot。6T 的 ABL 认不认 `avb_custom_key`：社区的报告说认（XDA 上 2020 年的一篇指南：自己签名的 LineageOS 17.1，在一加 6 和 6T 上 `fastboot flash avb_custom_key` 再 `fastboot oem lock`，开机是黄色的「Custom OS」；avbroot 的支持设备列表里一加 6、6T 也是用户报告能锁上，2025 年又有人确认），我们没试，**未验证**。就是认，现在的 vbmeta 也锁不了它：那篇指南说锁上以后 vbmeta 要有 `system`、`vendor`、`boot`、`dtbo` 每一个的描述，缺一个就是红色的损坏警告、停下；Kario 擦了 `dtbo`，`vendor` 还是 OxygenOS 的。锁错了只能再解锁（清空 userdata）。所以 Kario **绝不给 6T 重新上锁**（[39](39-oneplus-6t.md) §9），也不写它的 vbmeta。
- **U-Boot 的 AVB**：原来定的是 QEMU 上不做。QEMU 的测试由 runqemu 直接把内核交给 QEMU（磁盘上没有启动分区，wic 也不构建 bootloader：`phone-qemuarm64.yml` 的 `QB_FSINFO` 是 `wic:no-kernel-in-fs`），加 U-Boot 要换掉整条启动路径、多构建一个 GPL 的 bootloader，验的也不是手机上的 ABL；划不来。2026-12-03 改了：参考机的 bootloader 是 Kario 的（§8.8），没有板子时能测验证链、选槽和 bootloader 的规矩的地方只有 QEMU，所以 QEMU 上另加一条 U-Boot 的参考链（§8.8.4，wt-ubootavbqemu），原来的 runqemu 那条照旧；「验的不是 ABL」由同一个规矩模块补上：ABL 的补丁和 U-Boot 调同一份 C 代码（§8.8.2）。第一步 2026-12-07 做了（§8.8.4 的「QEMU 上的参考链」）：oe-core 的 U-Boot 2026.01（`qemu_arm64_defconfig`，`yocto/kas/uboot-qemu.yml` 打开）带 Kario 的 `kario_boot` 命令，验 `vbmeta_<槽>` 和 `boot_<槽>`，钥匙是构建的 AVB 公钥，编在 U-Boot 里；`make yocto-uboot-test` 2026-12-07 在 QEMU 上通过 ✓。2026-12-12 起它验的是链式的那一对（`vbmeta` → `vbmeta_system`，§8.8.1），QEMU 上 ✓。
- **bootloader 锁上，认 Kario 的钥匙**，三种做法，越靠前越好：
  1. 自己的产品板：方案公司编 bootloader 时把 Kario 的 AVB 公钥编进去（高通的 ABL 自己由芯片的安全启动从熔丝里的 OEM 公钥哈希一路验下来），锁上以后是绿色状态。整条链、fastboot 和解锁的规矩在 §8.2；三部参考机的在 §8.8（ABL 由 Kario 自己编）。
  2. bootloader 认用户的 AVB 钥匙（`fastboot flash avb_custom_key`，Pixel 这样；[24](24-sku-framework.md) §7 的诺基亚 2780 Flip 也能刷）：刷上 Kario 的公钥再 `fastboot flashing lock`，开机显示黄色状态和钥匙的指纹。6T 见上。
  3. 厂商的签名服务：每个发布版的 vbmeta 交给厂商用他们的钥匙签。
  锁着的手机在设备认证里报验证过的启动状态（2026-12-07，宿主机测试 ✓）：keystored 开机时读 `/proc/cmdline` 里 bootloader 给的 `androidboot.verifiedbootstate`、`androidboot.vbmeta.digest`（QEMU 上 U-Boot 的 `kario_boot` 给，ABL 给的是同样的词，`keystore.ReadCmdline`）。认证的 `boot`：绿色是 `verified-boot:green`，黄色 `verified-boot:yellow`，红色和不是颜色的词 `verified-boot:red`，有摘要时接在后面（`verified-boot:green;vbmeta=<十六进制>`，`keystore.ParseBoot` 分开）；橙色（解锁着）报 `unlocked`，和「设置 › 解锁设备」的一样（§8.2 解锁的那一行）；没有这两个词（runqemu 那条路、开发机）照旧是 `verified-boot:simulated`。同一个词给了几次取最坏的（橙色最坏：启动镜像自己的命令行写了 `green`，bootloader 后面加的 `orange` 照样算），几个不同的摘要一个也不取，读不了 `/proc/cmdline` 当红色；怪的地方写进 keystored 的日志。Shell 自己起的服务（自测、开发机，`programs/shellcmd`）的 keystored 不读命令行（`--cmdline ""`；默认 `/proc/cmdline`）：那是这次运行自己的设备，不是起这台机器的那个，所以 6T 上跑的自测、浸泡照旧是可信的设备。系统里读到的命令行只和读它的系统一样可信：量产要从 TEE 取（§8.2 交给 TEE 的那一行），**未实现**，要板子。[25](25-system-update.md) §0 的回报签名、更新服务器都照这个 `boot` 判断；飞钱只信出厂认证过的手机报的（设备证书连到它钉住的生产根）：链只到手机自己的根的（没有出厂证书：开发机、模拟器、每个 6T 镜像）是测试设备，它的 `boot` 是手机自己说的，飞钱解锁着也付款，并在屏上写明（2026-12-09，飞钱的宿主机测试 ✓，[39](39-oneplus-6t.md) §14.74）。分区表里 `vbmeta` 的角色要能是「写」（现在一律不碰，§2），`tools/sku.py` 和刷机脚本跟着改，**未实现**。

### 7.2 动态分区：兼容别的手机，参考机也用

- `super` 让安卓的 `system`、`vendor`、`product`、`odm` 共用一块空间，更新时可以改各自的大小：liblp 的元数据记着每个逻辑分区由哪些区段组成，第一阶段 init 用 dm-linear 把它们拼出来；Virtual A/B 的快照也放在它的空闲处。
- 原来定的是 Kario 自己的产品板用不着（2026-12-03 改了：参考机的根槽放进 `super`，§8.8.3：分区表出厂以后改不了，`super` 里面的大小改得了，两个槽能长，以后放得下 `vendor` 或 Virtual A/B 的快照）。原来的理由：每个槽只有一个根文件系统（Kario 自带固件，不要 `vendor`，§1），没有几个分区要互相让大小；分区表自己定，`rootfs_a/b`（或 `system_a/b`）是实在的 GPT 分区，启动路径上也不用解析 liblp（§5 的最后一行）。
- 可 Android 10 起出厂的手机都用动态分区，没有物理的 `system_a/b`：`sku/boards` 里骁龙 662 的 `sm6115-fxtec-pro1x` 和骁龙 460 的 `sm4250-oneplus-billie2`（`kario-t9-sd662-2g`、`kario-t9-sd460-2g`、`kario-qwerty-sd662-4g` 用它们）就是。在这些手机上 Kario 的两个槽只能放进 `super`。
- 做法（2026-11-29 定的，做了）：照 liblp 写元数据，initramfs 也照元数据建 dm-linear，和安卓的第一阶段 init 一样。原来也想过 initramfs 按构建时算出的偏移取、不解析元数据：省一个解析器，可偏移和设备上的元数据就成了两份要对上的东西。照元数据取，设备上是什么就建什么，元数据坏了、对不上就不建（这个槽不启动），里面的数据对不对照旧由 dm-verity 管。解析只是读几个定长的表、核两个 SHA-256，`slot-super` 二百来行 shell。厂商的 fastbootd、recovery 和 `lpdump` 照样读得懂这样的 `super`。
- 构建：`yocto/meta-phone/files/phone-lpmake.py`（照 liblp 的 `metadata_format.h` 自己写的，没用 AOSP 的代码）做整个 `super` 映像 `phone-image-<机器>.rootfs.super`（和它的 sparse 版）：元数据版本 10.0（Android 10 读得懂的），两个元数据槽，每份 64 KiB，主的、备份各一份，1 MiB 对齐，4 KiB 的逻辑块；逻辑分区就是根的两个槽，各一个区段、只读，分在 `kario_a`、`kario_b` 两组里，每组的上限是 `super` 在元数据之后的一半（整 MiB；2026-12-04 起，以前正好是槽的大小）：一个槽以后能长进 `super` 的空闲处，长不进另一个槽的那一半；两个槽里都是这次构建的根槽映像（和 A/B 磁盘一样）。和 AOSP 的 `lpmake` 做的逐字节相同，`lpdump` 读得懂（Alpine 3.22 的 android-tools 35.0.2，2026-11-29 比过，组的上限改了以后 2026-12-04 又比过）。`phone-super.bbclass` 按 kas 覆盖里的 `PHONE_SUPER`、`PHONE_SUPER_SIZE`、`PHONE_SUPER_SLOT_SIZE`、`PHONE_ROOT_SLOTS` 做它，这些由 `tools/sku.py gen` 从板子文件写（§2）；覆盖里有 `PHONE_SUPER_GROUP_SIZE` 时它是组的上限（不能超过那一半）。
- 启动：板子的 `partitions.conf` 有 `super=` 时，`slot-init` 先跑 `slot-super`：在 sysfs 里按分区名等 `super`（最多 30 秒），读几何信息（主的不对用备份）和元数据：每个槽的逻辑分区照它自己那个槽的那份（liblp 每个槽一份，主的不对用这个槽的备份；校验和、版本、表的边界和条目大小都要对）。起的那个槽照它自己的那份，和安卓的第一阶段 init 一样；另一个槽也照它自己的那份：那是上一次写它的更新留下的，说的正是写进去的区段（改大小的更新只改它写的那个槽的那份，§8.8.3）。一个槽的两份都不对，就不建这个槽（2026-12-04 起；以前取四份里第一份对的，因为从来不改）。给根的两个槽各建一个 dm-linear 设备（`dmsetup create`，名字就是逻辑分区的名字；区段只能在 `super` 自己上、不能超出分区，`DISABLED` 的不建）。initramfs 里没有 udev，系统里也没有 device-mapper 的 udev 规则，所以 `dmsetup` 带 `DM_DISABLE_UDEV=1` 跑、自己建 `/dev/mapper/<名字>`，它随 `/dev` 进系统，RAUC 按它找根槽（2026-12-11 以前没有这个名字：`dmsetup` 把它留给 udev，RAUC 往 `super` 的槽里装的每个包都说找不到设备，是 `make yocto-uboot-test` 的 `install` 发现的；有了它这个用例过了，2026-12-11）。`part` 在 GPT 里找不到一个名字时按 device-mapper 设备的名字找，所以之后选槽、验描述的签名、开 dm-verity 和 GPT 上的根槽一模一样。`dmsetup` 在 meta-oe 的 lvm2 打的 `libdevmapper` 包里，veritysetup 本来就要它。两个设备都可写：RAUC 写不在运行的那个，正在运行的由 dm-verity 只读打开。
- 更新：RAUC 的根槽是 `/dev/mapper/<名字>`（`rauc-conf.bbappend`），写进构建时定的区段。**这一版不改大小**：元数据从来不改，根槽映像比 `PHONE_SUPER_SLOT_SIZE` 大了，就要重刷整个 `super`。改大小是 §8.8.3 的设计，**未实现**；它要的两样（组留出能长的地方、initramfs 读每个槽自己的那份元数据）2026-12-04 做了。
- 刷机：`fajita-flash.sh` 写整个 `super`（`fastboot flash super <super.sparse>`，分块下载；写之前量 `super`，要正好和映像一样大），连同两个槽的 `boot`（§4，2026-12-04；以前拒绝这样的表），宿主机测试 ✓，**未上真机**。回 Android 要刷回原厂的 `super`。工厂包里的 `super`（§8.5）**未实现**（工厂包本身还没有）。
- 还没有的：骁龙 662、460 那两块板子的板子文件还没有 `[partitions]`；分在几个块设备上的 `super`（老手机改造的 retrofit）不支持；Virtual A/B 的快照（§7.3）。整个**未上真机**。

### 7.3 Virtual A/B：以后给存储小的手机做

[25](25-system-update.md) §7.1 掂量过：每个分区只留一份，省一个根槽（现在 1 GB，[25](25-system-update.md) §1），代价是快照和合并。那里原来定的是「不做」，现在改成「现在不做，存储小的手机上以后做」：

- 省下的值不值，看存储多大：1 GB 在 64 GB 的手机上不到 2%；在 8 GB 的手机上是八分之一，两个槽加起来四分之一，挤的是用户的照片和应用。低端的九宫格 SKU（`kario-t9-sd460-2g`、`kario-t9-sd662-2g`）正是会配小存储的那一档，可它们的存储还没定：SKU 文件只记了内存（`memory = "2g"`），没有存储这一项。九宫格 SKU 的存储定下来时按它决定做不做；SKU 文件也该记下存储（**未实现**）。
- 更新的时候也要空间，但只是暂时的：快照（COW）里放的是变了的块，一轮开发约 118 MB 没压缩（[25](25-system-update.md) §3：新槽 457.1 MB 里 30270 块是手机上没有的），合并完就还回去，不是一直占着的 1 GB。
- 代价（[25](25-system-update.md) §7.1）：合并完以前不能再装更新，合并完旧系统就没了（标为好以前照样能退回）；断电后要接着合并；initramfs 要先把快照拼起来（dm-snapshot，安卓在第一阶段 init 里做）再开 dm-verity，选槽和回滚的逻辑跟着改；RAUC 没有现成的 Virtual A/B，写槽要换成写快照设备。快照放哪也要定：动态分区的手机放 `super` 的空闲处（安卓的做法），别的放 userdata 上的文件；可现在 initramfs 在根槽验过以后才碰 userdata（§3.3），快照在 userdata 上就要先挂 userdata，这个次序要改。
- **未实现**。

### 7.4 dlkm 分区：不要

- 安卓把内核模块分进几个分区，是因为构建和签名的是不同的人：`system_dlkm` 里是 GKI 的模块，和 GKI 内核一起由 Google 构建、签名；`vendor_dlkm`（和 `odm_dlkm`）里是芯片厂、手机厂按内核的 KMI 自己构建的模块，靠 AVB 验过的分区（dm-verity）担保；两边各自更新。
- Kario 的内核和全部模块在同一次构建里出来，安装时用同一把钥匙签名（开发时每个构建目录一把，产品每条发布线一把、在 HSM 里，[24](24-sku-framework.md) §8.3、§8.7.6），模块在根槽的 `/lib/modules` 里，根槽和启动槽总是一起写（§3.3）：内核只加载同一次构建签了名的模块，一起发出去。分开放只是多一样要保持一致的东西。
- 什么时候再看：厂商非要用 GKI 内核、模块只给二进制（[24](24-sku-framework.md) §8.3 的最后退路），而且这些模块要按厂商自己的节奏另外更新。就算那样，厂商交来的没签名的模块也是构建时由 Kario 签（[24](24-sku-framework.md) §8.3：密钥不交给厂商），照样能放进根槽；只有模块不能跟着 Kario 的发布走时，才另给一个分区。

## 8. 自己的产品板：从开机到产线

> 状态：设计（2026-11-29，负责人要一处说清楚 Kario 自己的手机从按下电源键到出产线是什么样）。原来散在几处：§7（量产的 AVB）、[40](40-testing.md) §10（产线的硬件测试）、[22](22-developer-api.md) §11（工站和设备证书）、[31](31-lock-and-biometrics.md) §11、§13（恢复出厂设置、工厂模式），内部文档 61（引导程序那一行）、67 §8（熔丝里的 OEM 密钥、Sectools 签名）、51（IMEI）、59 §2（工站）。这一节把它们接成一条，补上原来没有的救援模式（§8.4；2026-11-30 起有了 initramfs 里的第一版，**未上真机**）。还没有自己的板子：除了标 ✓ 的（开发机或 QEMU 上的），全是**设计**、**未实现**，全部**未上真机**。方案商的资料还没有：高通的做法照公开的 ABL 源码（§10）和 AOSP 的文档写，没在板子上核对过。三部参考机的整套引导栈（2026-12-03）在 §8.8，它改了下面几处的细节（出厂标记放在 `misc` 里、根槽在 `super` 里、链式的 `vbmeta_system`），改的地方都标了。

### 8.1 一览

一条链：熔丝 → ROM → 厂商的前几级 → 我们的 bootloader → `vbmeta` → `boot`（内核、initramfs）→ 根槽的签名描述 → dm-verity。每一步用自己（已经验过的）映像里的钥匙验下一步；前三步是芯片厂和方案商的东西，后面是 Kario 的。

| 阶段 | 是谁的 | 用谁的钥匙验 | Kario 做什么 | 现状 |
|------|------|------|------|------|
| SoC 的 ROM（高通叫 PBL，联发科、展锐叫 BootROM） | 芯片厂的，做在芯片里，改不了 | — | 什么也不做；产线把我们的 OEM 公钥哈希烧进熔丝、打开安全启动（§8.6） | 不是我们的 |
| 厂商的前几级（高通：XBL、TZ、hyp、AOP、devcfg……；联发科：preloader；展锐：SPL） | 芯片厂的二进制 | ROM 用熔丝里的 OEM 公钥哈希验；我们用 OEM 密钥签，高通的是 Sectools（67 §8.1） | 只签、只装，不改 | **未实现**；在哪台机器上签**未定**（67 §8.2） |
| 我们的 bootloader（高通 ABL；展锐 U-Boot；联发科 LK） | 厂商的源码，我们或方案公司改、编 | 前一级用同一把 OEM 密钥验 | AVB 认 Kario 的钥匙、管 A/B 槽、fastboot 和解锁的规矩、工厂和救援的开机（§8.2） | **未实现** |
| `vbmeta`、`boot`（内核、设备树、initramfs） | Kario | bootloader 用编在它里面的 Kario 产品 AVB 公钥验 vbmeta，再按 vbmeta 里的哈希验 boot（§7.1） | 和今天的 A/B 启动镜像一样，多一个 vbmeta | 启动镜像 ✓（QEMU；6T 上构建过，**未上真机**）；vbmeta **未实现** |
| 根槽（`rootfs_a/b`） | Kario | initramfs 用启动镜像里的 CA 证书验描述，dm-verity 逐块验（§3.3） | 照旧 | ✓（QEMU） |
| 系统起来、自证健康 | Kario | — | 健康检查标好槽，起不来的槽由 bootloader 数完次数退回（§3.5） | ✓（QEMU）；ABL 那边**未上真机** |

### 8.2 引导链

**ROM 和厂商的前几级**

- 高通的 PBL 从存储读 XBL，用熔丝（QFPROM）里的 OEM 公钥哈希验它的证书链；安全启动的熔丝没烧时，什么签名的都启动（开发板就是这样）。XBL 再验、再加载 TZ（安全世界）、hyp、AOP 和 ABL。这些都是高通的二进制，我们不改，只用我们的 OEM 密钥经 Sectools 签（67 §8.1：熔丝烧过的机器只认这把钥匙签的）；协处理器的固件（基带、ADSP……）也用这把钥匙签，remoteproc 加载时由 TZ 验。
- OEM 密钥按 65（内部文档）管：在 HSM 里；Sectools 在我们控制的机器上签还是方案商签，**未定**（67 §8.2）。熔丝一烧就改不了，钥匙丢了或泄露，卖出去的手机就再也换不了引导链：所以先在没烧熔丝的板子上用同一把钥匙签的整条链开机过，才烧；熔丝里能不能放几把根、以后作废其中一把：高通公开的 Kodiak（QCM6490）安全配置文件写着支持多根证书（MRC 2.0）和作废根，真机上**未核实**。
- 用模组时（[24](24-sku-framework.md) §9 的 Quectel SG560D，67 的 QCM6490 模组）SoC 在模组上：模组出厂烧没烧熔丝、烧的谁的钥匙，要和模组厂谈：买没烧的、由我们的产线烧，或者让模组厂按我们的公钥哈希烧。不然信任根是模组厂的，ABL 也只能由他们签（**未定**，要问，62（内部文档））。

**我们的 bootloader**

Kario 不另写 bootloader（[27](27-usb-typec.md) §4.1），用厂商给的那一份、改它：高通是 ABL（edk2 里的 `QcomModulePkg`，开机时跑的 UEFI 应用 LinuxLoader；§10 的来源是它公开的一份），展锐和很多别家是 U-Boot，联发科是 LK。参考机上 Kario 自己从高通公开的源码编 ABL，为什么不用 U-Boot 在 §8.8.2。改的几样：

| 项 | 做法 | 现状 |
|------|------|------|
| AVB 认 Kario 的钥匙 | 把 Kario 的产品 AVB 公钥编进去（公开的 ABL 源码里是 `QcomModulePkg/Library/avb/OEMPublicKey.h` 的 `OEMPublicKey`），锁着时只启动这把钥匙签的 vbmeta 和它管的 boot，绿色状态（§7.1）。用户自己的钥匙（`fastboot flash avb_custom_key`，ABL 记在 `devinfo` 里，黄色状态）也留：自己编系统的机主解锁、刷上自己的公钥、再上锁，dm-verity 和防盗锁照样起作用；设备认证报的不是绿色，支付类服务照样能拒 | **未实现** |
| A/B 槽 | ABL 本来就有：槽的状态在 `boot_a/b` 的 GPT 属性里，次数用完换槽（§3.3）；板子文件写 `slots = "abl"`，RAUC 用 `rauc-abl`（§3.5），和 6T 一样。U-Boot 的板子用 AOSP 的 `bootloader_control`（在 `misc` 里）：板子文件写 `slots = "bootctl"`，RAUC 用 `rauc-bootctl`（§5）。产品不用 `slots = "state"`（initramfs 管槽，QEMU 的磁盘）：根槽总是带着它的启动槽一起换（§3.3），换启动镜像只有 bootloader 做得了，AVB 验的也是它选的那个槽的 vbmeta 和 boot | `rauc-abl` ✓（宿主机测试，GPT 磁盘镜像），**未上真机**；U-Boot 的：QEMU 上 bootloader 那一半做了（`kario_boot` 照 `misc` 选槽、数次数、退回，§8.8.4），系统那一半（`slots = "bootctl"`、`phone-bootctl`、`rauc-bootctl`、initramfs）宿主机测试 ✓（2026-12-07，wt-bootctlslots），2026-12-11 QEMU 的 U-Boot 盘用上了（§8.8.4，QEMU 上 ✓），**未上真机** |
| fastboot | 留着：解锁、返修要它。锁着时只认读状态（`getvar` 的一部分）、重启、允许时的 `flashing unlock`；`flash`、`erase`、`boot`、`set_active` 和厂商的 `oem` 命令一律拒绝（AOSP 对锁着的设备的要求；ABL 默认放过哪些、有哪些 `oem` 命令，要在源码里逐个看，**未核实**）。解锁以后照 6T 的做法刷（§4）。进 fastboot：开机时按住的键由板子定（键盘手机可以用键盘上的键），系统里 `kario device reboot bootloader`（[27](27-usb-typec.md) §4.1） | QEMU 的 U-Boot 上做了（2026-12-07，§8.8.4 的「QEMU 上的 fastboot」）：UDP 上的 fastboot，每条命令先过规矩模块，`make yocto-uboot-test` 的五个用例；ABL 的**未实现**，**未上真机** |
| 解锁的规矩 | 照安卓的「OEM 解锁」：先在系统里允许，再 `fastboot flashing unlock`、在手机上按键确认。允许的开关在「设置 › 更多设置 › 开发者选项」里（开发者模式开着时才列出；只在有 `frp` 分区的手机上有），打开要锁屏 PIN 码和系统自己的确认，防盗锁开着时、未成年人模式下不给；防盗锁一开、关掉开发者模式、恢复出厂设置（救援模式里的清除也是，§8.4）都把它关掉（[31](31-lock-and-biometrics.md) §11.4）。Shell 经特权程序 `phone-oemunlock` 把它写进 bootloader 读的地方（公开的 ABL 源码读 `frp` 分区最后一块的最后一个字节的最低位，`ReadAllowUnlockValue`；自己的 ABL 也可以另定；只改那一位，写完读回来核对），关掉时清掉。解锁、上锁时 bootloader 清掉数据分区（AOSP 的要求：解锁的人读不到机主的数据）。解锁以后开机显示橙色状态；设备认证报 `unlocked`，和「设置 › 解锁设备」（[11](11-platform-architecture.md) §7）报的一样：keystored 第一次看到命令行上的 `orange` 时照设置里的解锁做（清掉全部应用密钥，写解锁标记和解锁过的记录 `keystore/ever-unlocked`），所以设置里也写着已解锁、能换自己的渲染器；bootloader 解锁着时设置里锁不回去（`keystore.ErrBootloaderUnlocked`），要 `fastboot flashing lock`（它清数据，解锁标记跟着没了，解锁过的记录留着，[31](31-lock-and-biometrics.md) §11.1）。量产时启动状态取自 bootloader 交给 TEE 的（下一行） | 系统里的开关 ✓（单元测试，2026-12-07；**未上真机**），QEMU 的自测用例「允许 OEM 解锁」（模拟器另接一块只有 `frp` 的盘，2026-12-12）QEMU 上 ✓；bootloader 那一半 QEMU 的 U-Boot 上做了（2026-12-07，§8.8.4）：`frp` 的那一位没置时拒绝 `flashing unlock`，解锁、上锁前都清 `userdata`，解锁以后下次开机橙色；在手机上按键确认没有（QEMU 没有键）；设备认证和设置跟着 bootloader 的橙色：宿主机测试 ✓（2026-12-07，§7.1），**未上真机**（6T 的 ABL 给的就是 `orange`，[39](39-oneplus-6t.md) §14.74）；ABL 的**未实现**，**未上真机** |
| 启动状态交给 TEE | ABL 把启动状态和信任根（vbmeta 的摘要、验它的钥匙）交给 TEE（公开源码里是交给 keymaster，**未核实**），设备认证从 TEE 取，不信系统里读到的命令行（§7.1）。要板子：主线 6.18 的 `qcomtee` 驱动、QTEE 的 keymaster 给不给非安卓的客户用、Kario 的密钥服务怎么问它，都**未核实** | **未实现**：keystored 今天从命令行取（§7.1） |
| 工厂、救援的开机 | 内核命令行的 `kario.factory=1`（工厂模式，[31](31-lock-and-biometrics.md) §13.4）和 `kario.rescue=1`（救援模式，§8.4）由 bootloader 加；锁着的手机上命令行在签名里，所以只有我们的 bootloader 加得上。工厂模式：没有出厂标记（刚写完的板子）就加（标记原来想放 `devinfo`，参考机上放 `misc` 里 Kario 的一块，§8.8.3）；产线最后用一条 fastboot 命令写上出厂标记（锁着也认这一条，只能写、不能清）；就算漏了，领过证书的手机也进不了工厂模式（[31](31-lock-and-biometrics.md) §13.4 性质 1）。这样产线不用另做一个带 `kario.factory=1` 的启动镜像、最后再刷一遍。救援模式：第一版不要 bootloader，initramfs 自己读按键（§8.4）；命令行上有 `kario.rescue=1` 时 initramfs 也进（§8.4）；系统要的重启原因还要 bootloader 读、换成它 | QEMU 的 U-Boot 没有出厂标记时加 `kario.factory=1`（2026-12-07），锁着也认写标记的 `oem kario-ship`、只能写（2026-12-07，§8.8.4）；ABL 的**未实现**；重启原因系统这一边做了（2026-12-12，§8.4：高通上经 PMIC，U-Boot 上经 `misc`），宿主机测试 ✓，QEMU 上从系统重启进救援模式 ✓（2026-12-12，系统里跑 `phone-dev reboot recovery`，§8.8.4）；救援模式的按键和 initramfs 认 `kario.rescue=1` 宿主机测试 ✓，**未上真机** |

**内核和根**：和今天的 A/B 启动镜像一样（§3.3）：AVB 验过 boot（内核、设备树、initramfs、CA 证书、根槽的签名描述），initramfs 验描述、开 dm-verity，根槽只读。自己的板子还省掉 6T 上的两件麻烦：没有 `dtbo` 要擦（分区表里不放它；ABL 没有 `dtbo` 肯不肯启动，§7.1，**未核实**），也不用防 ABL 追加的 `root=`（自己的 ABL 不加，§3.3）。运行中读到坏块是报 I/O 错误还是重启换槽（`restart_on_corruption`），到板子上定（[25](25-system-update.md) §4）。

### 8.3 恢复：A/B 手机上没有 recovery 分区

安卓的 A/B 手机多把 recovery 放进 `boot` 的 ramdisk（6T 就是，§1），不再有 `recovery` 分区；它做的是装更新包（ADB sideload、存储卡）、清除数据、看日志、进 bootloader。Kario 自己的板子也不要 `recovery` 分区：多一个要签、要跟着更新的映像，而它做的事大多已经有别的路：

| recovery 做的 | Kario 的路 | 现状 |
|------|------|------|
| 新系统起不来时回去 | A/B 加健康检查：起不来的槽数完次数退回（§3.5，[25](25-system-update.md) §3.1） | ✓（QEMU）；ABL **未上真机** |
| 好的系统所在的存储坏了 | 状态分区管槽的板子上 initramfs 从照现在的样子被标记为好过的另一个槽起来一次，Shell 说一声（[25](25-system-update.md) §1.2）；bootloader 管槽的，标过成功的槽它不数次数，initramfs 重启前把它标成不可启动、另一个标着成功的槽设成活动（§3.3），另一个槽起来时记下，Shell 说一声 | 宿主机测试 ✓，QEMU ✓（2026-11-30，[25](25-system-update.md) §1.2）；ABL 那边宿主机测试 ✓（换槽 2026-12-01，Shell 说一声 2026-12-03），**未上真机** |
| 清除数据 | 设置里恢复出厂设置、锁屏上忘了 PIN 码：Shell 在持久区写下请求，下次开机 phone-initramfs 在挂数据分区以前重做它，设备的身份留下（[31](31-lock-and-biometrics.md) §11.1） | 宿主机上对脚本的测试 ✓，QEMU 的「恢复出厂设置（设备）」✓；initramfs 重做数据分区的多次开机测试**未实现** |
| 装更新包 | 在线更新（[25](25-system-update.md)）；电脑上 `kario device update`（要开发者模式和信任过的电脑，[27](27-usb-typec.md) §4.1） | ✓（QEMU）；`kario device update` 开发机 ✓ |
| 看日志 | `kario device bugreport`（同上） | 开发机 ✓ |
| 进 bootloader | `kario device reboot bootloader`；开机时按键 | **未上真机** |
| 两个槽都起不来 | 状态分区管槽的板子上 initramfs 进救援模式（§8.4，**未上真机**）；bootloader 管槽的停在 fastboot（ABL 找不到能启动的槽时这样做，照公开源码，**未核实**），售后用刷机工具重写（§8.5） | 救援模式在 QEMU 上计数和按键进 ✓（2026-11-30）；两个槽都过不了验证时进只有宿主机测试；bootloader 那边**未实现** |

缺的是中间一档：手机还开得到 initramfs 和根槽，可 Shell 起不来或者一开就崩（比如数据分区里的什么东西让它崩），机主又没打开开发者模式：这时上面几条路都要先进 Shell，既没法从存储卡或电脑装一个修好的版本、没法清除，也没法把日志拿给售后。救援模式补这一档（§8.4）。

### 8.4 救援模式（第一版在 phone-initramfs 里，2026-11-30）

> 状态：第一版做了（2026-11-30）：在 phone-initramfs 里，A/B 磁盘上。宿主机测试 ✓：`cmd/phone-rescue`（Go：按键、画面）、`tools/rescue_test.py`（`rescue` 脚本对着模拟的 sysfs、`/dev` 和 U 盘跑，30 个用例）、`yocto/qemu-rescue-test.py`（QEMU 测试的按键驱动，对着模拟的 QMP）。QEMU 上构建、开机 ✓（2026-11-30）：`make yocto-rescue-test` 过了（计数、经 QMP 在 USB 键盘上按住音量下和电源键、看和存日志、`rauc-rescue` 从 U 盘装构建的整包、新槽试用、清除），initramfs 里有了救援模式，更新、super、userdata 三个测试也还过；两个槽都过不了验证时进、6T 上标过成功的槽无处可去时进（§3.3，2026-12-03）只有宿主机测试；**未上真机**（一加 6T 的步骤在 [39](39-oneplus-6t.md) §15.5）。中文的字（2026-12-06，下面）：宿主机测试 ✓，QEMU 上**未验证**。清除时关掉「允许 OEM 解锁」（2026-12-12，下面「清除数据」）：宿主机测试 ✓，QEMU 上 ✓（`make yocto-rescue-test`）。

**是什么**：phone-initramfs 在打开任何系统槽以前进的一个模式，画面是 `phone-rescue`（Go，Yocto 构建的 arm64 程序 2.5 MB）在 VT（`/dev/tty1`）上写的字：英文和西班牙文用内核的控制台字体，中文用救援模式自己带的字（下面「中文的字」），不用渲染器，也不起 systemd 和任何服务。英文和西班牙文在屏幕宽（超过 100 列）时换成内核自带的 Terminus 16×32。1 分钟不按键屏幕熄掉（控制台的 blank），10 分钟不按键关机。

**为什么在 initramfs 里**（原来的设计放在 Shell 里，从验过的根槽开机，负责人 2026-11-30 改成 initramfs）：

1. 两个槽都过不了验证时也进得去：以前这时 initramfs 停在控制台上的 root shell（`exec sh`），现在进救援模式，shell 只在 initramfs 里没有 `phone-rescue` 时才有。
2. 不用渲染器、不用数据分区、不起服务：小、省电，和系统坏在哪儿无关。
3. 代价：控制台字体只有拉丁字母，中文（简、繁）要救援模式自己带字（下面「中文的字」：只有目录里用到的那些，格子 32×32，拉丁字母也一样宽），西班牙文照常显示（文字都经 `tr.T`，三种语言的目录都有）；initramfs 每个槽一份（在 `boot` 里），和原来一样。

**怎么进**（四条路，都在 `slot-init` 里，`rescue` 脚本，照这个次序看）：

1. 按键：开机时同时按住**音量下和电源键**（安卓进 recovery 的那一对）。initramfs 一开始就在后台起 `phone-rescue held`：等报这些键的输入设备最多 2 秒，再看 0.5 秒；几个键都按着（`EVIOCGKEY`，只报边沿的 PMIC 键按收到的按下算）就进。和等分区同时做，不多花开机时间。不要 bootloader 改什么。哪几个键是板子定的（2026-12-05 起）：板子文件的 `[input] rescue_keys`（[24](24-sku-framework.md) §2；不写就是这一对，现在每块板子都没写），`tools/sku.py` 查过（板子自己的键、至少两个、`phone-rescue` 认得）以后写进 `partitions.conf` 的 `rescue_keys=`，initramfs 的 `rescue` 脚本照它等（`rescue_keys_conf`）；读不懂的一行照旧用这一对，空着（initramfs 读不到这块板子的任何键时板子写 `rescue_keys = []`）就不看键。宿主机测试 ✓（`tools/sku_test.py`、`tools/rescue_test.py`），没在 QEMU 和真机上开机试过别的键（QEMU 的板子照旧是这一对）。
2. bootloader 要求（2026-12-05）：内核命令行上有 `kario.rescue=1` 就进，画面上的原因是「开机时要求进入救援模式。」（`phone-rescue ui main asked`）。只认这一个词：`kario.rescue=0`、`kario.rescue=10` 都不算。加它的是我们的 bootloader：把 recovery 的重启原因和它自己认的开机按键换成照常起当前槽、命令行加 `kario.rescue=1`（§8.2、§8.8.2）：QEMU 的 U-Boot 认 `misc` 里的 `boot-recovery`（§8.8.4），Kario 的 ABL 认 PMIC 里的原因（wti-ablkario 的补丁，只编过）；锁着的手机上命令行在签名里，只有我们的 bootloader 加得上。系统这一边（2026-12-12）：`kario device reboot recovery` 经 systemd 带着 `recovery` 重启（`systemctl reboot --reboot-argument=recovery`），高通上内核的 qcom-pon 把它记在 PMIC 里；bootloader 读 `misc` 的板子（U-Boot，`slots = "bootctl"`：系统里有 `phone-bootctl` 的才是）上，Shell 回答电脑以前先让 `phone-bootctl next-boot recovery` 写 AOSP 的 `boot-recovery`，`kario_boot` 用过就清掉，下一次开机照常；写不进（没有叫 `misc` 的分区）就告诉电脑、不重启（[27](27-usb-typec.md) §4.1）。一加 6T 原厂的 ABL 不加这个词，那里 `reboot recovery` 照常进 Kario。按键也按着时原因算按键（先看按键）。两种槽的管法都认：状态分区管槽的在选槽以前，bootloader 管槽的在打开槽以前；进了以后不计数。宿主机测试 ✓（`tools/rescue_test.py`；系统写 `misc`：`shell` 的 `TestDevRebootAsksTheBootloader`、`tools/slots_test.py` 的 `Bootctl`）；QEMU 的 U-Boot 盘上 ✓（2026-12-11，`make yocto-uboot-test` 的 `recovery`：`misc` 里的 `boot-recovery` 让 U-Boot 加上 `kario.rescue=1`，进了救援模式，下一次照常）；从系统重启进救援模式也在 QEMU 的 U-Boot 盘上 ✓（2026-12-12，`make yocto-uboot-test` 的 `reboot-recovery`：盘上起来的系统里经开发者连接跑 `phone-dev reboot recovery`，电脑的 `kario device reboot recovery` 经 SSH 在手机上跑的就是它，只少了 SSH 那一段；Shell 回答「restarting into recovery」以前 `phone-bootctl` 写下了 `boot-recovery`，内核带着 `recovery` 重启，下一次 U-Boot 加上 `kario.rescue=1`、清掉命令，进了救援模式，再下一次照常，槽没变）；真机上没开机试过（6T 上照 [39](39-oneplus-6t.md) §15.5 第 7 步，**未上真机**）。
3. 计数：已经标为好的槽（不是在试用的新槽）连着 3 次开机都没过健康检查，第 4 次开机进救援模式。次数记在状态分区的 `rescue`（`unhealthy=<n>`，只解析不执行），initramfs 在选槽以前加一，`phone-ota-good` 过了健康检查就删掉它；进了救援模式也从头数。充电模式（`androidboot.mode=charger`）和工厂模式（`kario.factory=1`）的开机从来不标健康，不算。只有有状态分区的板子数（QEMU 的磁盘；bootloader 管槽的板子要有状态分区才数，且只数 bootloader 当成好的槽）。
4. 验证：两个槽都过不了验证（状态分区管槽的板子）。bootloader 管槽的板子上槽过不了验证时照旧重启、让 bootloader 数次数（§3.3）；只有标过成功的槽（ABL 不数它的次数）过不了、另一个槽又没标成功、无处可去时进救援模式，画面上的原因是「这个系统没有通过验证，手机上也没有另一个确定能用的系统。」（`phone-rescue ui main nowhere`；以前会一直重启）；另一个槽标着成功、却换不过去（`phone-abslot set-active` 失败）时也一样，原因是「这个系统没有通过验证，手机也没能换到另一个系统。」（`stuck`）。

没做的：ABL 那一边没在板子上跑过；QEMU 上从电脑经 SSH 发 `kario device reboot recovery` 没跑过（`reboot-recovery` 在系统里直接跑 `phone-dev`，§8.8.4）。

**里面有什么**：↑↓（音量键也行）移动，OK（回车、电源键）选，返回键（Esc、退格）回去。

| 项 | 做什么 | 写什么 |
|------|------|------|
| 清除数据 | 先问（默认是「取消」）；照板子自己的恢复出厂设置（data-wipe）：有状态分区的，先在状态分区写下清除的请求（`kario-wipe/1 rescue <时间>`），再 `wipe_format` 重做数据分区；没有状态分区的（持久区是数据分区上的 `slots/`），`wipe_empty` 就地清空，身份和防盗锁的记录不会只在内存里。两种都在写下请求以后、清除以前关掉「允许 OEM 解锁」（`phone-rescue oemunlock off`：initramfs 里没有 kario-system，`phone-oemunlock` 的代码编在 `phone-rescue` 里），和 Shell 做的每一次恢复出厂设置一样（[31](31-lock-and-biometrics.md) §11.4）；中途断电、下次开机接着清除时它已经关了，关不掉时日志里写明、照样清除，没有 `frp` 的板子不提。设备的身份（钥匙、工厂的文件）留下；清完重启 | 持久区里的请求、数据分区、`frp` 最后一个字节的最低位 |
| 从 U 盘或存储卡装更新 | 列出卡上根目录的 `.raucb`（名字只认字母、数字和 `._+-`），选一个、再问一次，交给 `rauc-rescue`：RAUC 1.15.2 不带 D-Bus 服务编的一份，用系统的 `system.conf` 和钥匙环，验签名、机型、版本（`min-bundle-version`），和在线更新一样；`--override-boot-slot=<好的槽>`，所以 RAUC 写另一个槽、设为下次启动，好的槽留着；新槽照样要自证健康。只装整包：增量包的应用器不在 initramfs 里 | 另一个槽、状态分区里槽的状态 |
| 看日志 | 一屏一屏翻：槽的状态（`boot`、`rescue`、`rollback_index`、RAUC 的 `*.raucs`；bootloader 管槽的板子上还有 `phone-abslot status`：两个槽在 GPT 里的属性和这次启动的槽，和 `phone-abslot --booted <槽> slots`：这次启动要写的启动状态，没有状态分区的 6T 上槽的状态只有这两样，2026-12-03）、命令行、这次开机的内核日志、pstore 里上一次开机的（热重启时留下的） | — |
| 存日志 | 同样几样存进卡上一个新目录 `kario-rescue-<时间>/`，卡上原有的不改、不删 | 卡上的新目录 |
| 重启、关机 | — | — |

**能碰什么**：

- 数据分区：只有清除时挂（为了清除），别的项都不挂、不读。
- U 盘、存储卡：只认 USB 总线上的块设备和 SD 卡（sysfs 的路径），从不认手机自己的存储（UFS、eMMC、模拟器的 virtio 盘）；只认 vfat 和 exFAT（按引导扇区），`nosuid,nodev,noexec` 挂，装更新时只读、存日志时读写。卡上的东西都不可信：包由 RAUC 验签名，文件系统由内核解析。
- 状态分区：清除的请求、计数、RAUC 写的槽的状态（绑定挂到 `/var/lib/slots`，和系统里一样）。

**谁都进得去，所以**：装更新不要 PIN 码：包签了名、不降级、不碰用户的数据。清除不受信任：防盗锁的记录在持久区里，清除不动它，数据区里的标记跟着清掉，下次开机手机照样锁着（[31](31-lock-and-biometrics.md) §11.2）；「允许 OEM 解锁」关掉，bootloader 不能借它解锁、刷一个不认防盗锁的系统（§8.2）。日志里没有数据分区的东西。捡到手机的人进救援模式，得到的不比在锁屏上清除多。

**构建**：`phone-ota-init` 带上 `rescue` 和 `phone-fw-rescue`（`phone-fw` 分出来的包，只有 `phone-rescue`，它要中文的字 `phone-rescue-font`，下面）；状态分区管槽、有 meta-rauc 的构建，initramfs 还带 `rauc-rescue`、`rauc-conf`、`phone-ota-raucboot`（`rauc-boot`）；内核的 `phone-rescue.cfg` 把 evdev、VT 和字体、USB 存储、SD 卡、vfat、exFAT 和它们的代码页编进内核（initramfs 里没有模块），少一样构建就停下。initramfs 因此从解压后 20.8 MB 变成 30.4 MB（压缩后 8.6 MB 变成 12.0 MB，QEMU 的构建，2026-11-30）：`phone-rescue` 2.5 MB，glib 5.3 MB（RAUC 要它），RAUC 0.4 MB，其余是 glib 要的 libpcre2、libmount、libffi、zlib。glib 推荐的 MIME 数据库（`shared-mime-info`，连同它要的 libxml2、libstdc++ 约 8 MB）RAUC 装更新包用不到，initramfs 不装（`BAD_RECOMMENDATIONS`）。

**界面语言**（2026-12-05）：数据分区不读，用的是 Shell 抄到持久区的那份 `/var/lib/slots/locale`（`lang=<代码>` 一行）：Shell 每次换语言时写，开机时那份没有或者不是现在的语言时也写，用 `statefile` 整个写、不在主循环上写，关机前写完；有状态分区的板子上它就在状态分区上，`slot-abl` 的 `persist_lang` 只解析、不执行，救援模式和查数据分区的那一屏（§8.7）都用它。恢复出厂设置不动持久区，这份留到 Shell 下一次起来时改成那时的语言。没有状态分区的板子（6T）上 `/var/lib/slots` 在数据分区里，查以前读不到（§8.7），救援模式不读数据分区，也读不到：6T 的救援模式总是英文（负责人定，见下面「中文的字」最后一条）。中文用救援模式自己带的字画（2026-12-06，下面）。宿主机测试 ✓（`TestLanguageCopiedForRescue`：Shell 写的那份用 `slot-abl` 自己的 `persist_lang` 读回来，几种语言来回换，开机时一样就不再写；`rescue_test.py` 对 Shell 提供的每种语言），**未上真机**。

**中文的字**（2026-12-06，负责人 2026-12-05 选的）：救援模式自己带一份控制台字体，只有它的目录用到的字：ASCII、两种中文目录（`cmd/phone-rescue/locale/zh-Hans.json`、`zh-Hant.json`）的键和译文里的每个字、U+FFFD，现在 384 个字形（246 个汉字），取自 GNU Unifont 18.0.02（OFL-1.1），16×16 的点阵每个点放大成 2×2，格子 32×32（和宽屏用的 Terminus 16×32 一样高；6T 上一个汉字约 2 毫米高，16×16 只有 1 毫米）；8 点宽的字形（拉丁字母）放在格子中间。

- 构建时从目录生成：配方 `phone-rescue-font`（`LICENSE = "OFL-1.1"`）取 Unifont 的 BDF（sha256 固定）、工作树（或那次提交）里的两个中文目录和 `tools/rescuefont.py`，做成带 Unicode 表的 PSF2 字体 `/usr/share/phone-rescue/zh.psf`。目录里有一个字 Unifont 没有、在 VT 的 16 位编码以外、或者不占一格（控制字符、组合符号、格式字符），或者字形超过 512 个（内核控制台的上限，`vt.c` 的 `max_font_glyphs`），生成器说出是哪些字，构建就停下：新加的译文不会缺字。旁边装 `NOTICE`（BDF 自己的版权声明）和 `OFL-1.1.txt`，OFL 要每一份都带这两样。`phone-fw-rescue` 依赖它，initramfs 里有 `phone-rescue` 就有它。
- 字形的位置：0–127 是 ASCII 自己的位置（VT 清屏用第 0x20 个字形；Unicode 表里没有的、128 以下的字按自己的编码取字形），控制字符和 DEL 是空的；后面按编码排。
- 装进 VT：语言（Shell 抄到持久区的那份，上面「界面语言」）是 zh-Hans 或 zh-Hant 时，`phone-rescue` 每画一屏以前用 `KDFONTOP` 把它装进 VT（fbcon 只收 256 或 512 个字形，补成 512 个），再用 `PIO_UNIMAPCLR`、`PIO_UNIMAP` 装 Unicode 表。内核把汉字当两格宽，字形画在第一格、第二格是空格（6.18 的 `vt.c`），格子和汉字一样宽时每个字后面就空一格；所以 ASCII 以外的每个字形在表里再多一个私用区的别名（U+E000 加字形的序号，内核当一格宽），`phone-rescue` 写给 VT 的是别名，每个字正好一格；字体里没有的字（文件名、RAUC 报的错里的）写成 `?`。装不上（没有这个文件、内核不收）就画英文，内核日志里说原因（`no Chinese glyphs (…): drawn in English`）；装上了日志里有 `font /usr/share/phone-rescue/zh.psf: 384 glyphs, 32x32`。英文、西班牙文不装它，照旧用控制台字体。内核把 fbcon 的接管推迟到 VT 第一次画字（`CONFIG_FRAMEBUFFER_CONSOLE_DEFERRED_TAKEOVER`；空格和转义序列不算）时，那以前 VT 是哑控制台，不收字体（`ENOSYS`），fbcon 在那以后才接管：所以 `phone-rescue` 装字形和大字体以前先在 VT 上画一个点、马上擦掉，等它收字体（最多 2 秒，过了就画英文）（2026-12-07 QEMU 上 6.18 的内核就是这样：没等的时候字形在 6.26 秒被拒，fbcon 6.36 秒才接管，画成了英文；只写隐藏光标的转义序列时等满 2 秒也没接管）。
- 折行：中文没有空格，汉字之间都能断；全角的逗号、句号、顿号、冒号、分号、问号、叹号、右括号、右引号、省略号、百分号不放在行首，左括号、左引号不放在行尾。
- 代价：拉丁字母也占一个 32 点宽的格子：QEMU 的 480 点宽是 15 列，6T 的 1080 点宽是 33 列（英文用 Terminus 16×32 是 67 列），看日志时一行字少一半。512 个字形的字体前景色只有 8 种（反显照常）。查数据分区的那一屏（§8.7）装了它以后，VT 上一直是这份字体，直到系统的界面接管屏幕。
- 大小（2026-12-06 量的）：拿 QEMU 的构建（2026-12-06）出的 initramfs，不解包，把 `phone-rescue` 换成改以前的和改以后的（同样的编译参数），改以后的再加上字体包的三个文件，照构建的 `pigz -9 -n --rsyncable` 压：解开多 55.6 KB（30.88 → 30.94 MB），压缩后多 19.1 KB（12.162 → 12.181 MB，0.16%）：字体 9.8 KB，版权声明和 OFL 2.3 KB，`phone-rescue` 多的代码 6.6 KB。原来估的 9.4 KB 只算了字体本身（用 gzip，不带 `--rsyncable`）。没有用 bitbake 构建。
- 测试：宿主机 ✓：`cmd/phone-rescue`（读 PSF2，坏文件不收；交给 VT 的调用和 Unicode 表（替身），表不收时换回控制台字体；中文主画面写给 VT 的只有 ASCII 和别名，每行不超过列数，日志里是中文标题；字体装不上就画英文；英文、西班牙文不碰中文的字；两种中文目录的每一句在 8 到 33 列都照规矩折行；生成器从目录做的字体由 Go 读回来，每个字的字形、ASCII 的位置和居中都对），`tools/rescuefont_test.py`（位置、放大和居中、Unicode 表、版权声明；没有字形、不占一格、16 位以外、超过 512 个、字形不像 Unifont 的都停下；两种中文目录装得下，配方取的、传给生成器的正是 `locale/` 里所有的中文目录），`yocto/qemu-rescue-test.py`（截屏 `shot:`）。QEMU：`make yocto-rescue-test` 最后多开一次（`zh`）：状态分区里写 `lang=zh-Hans`，按住键进救援模式，内核日志里要有装上字体的那一行和中文标题，截屏存在 `rescue-test/zh/main.ppm`；要 bitbake 构建的镜像，还没跑，**未验证**。**未上真机**。
- 没有状态分区的板子（6T）：救援模式读不到语言（上面「界面语言」），总是英文，字体包照样在 initramfs 里（压缩后 12 KB）。要在 6T 上显示中文，得把语言放到救援模式读得到的地方，或者让它读数据分区里持久区的那份（不挂载，比如 `debugfs`），和「数据分区只在清除时碰」相冲：负责人定（`owner-questions`，2026-12-06）。

**还没做的**：

- 两个槽都过不了验证时进救援模式，没开机试过（只有宿主机测试）。
- bootloader 管槽的板子（6T）：initramfs 里没有 RAUC 和 `rauc-abl`（它在 kario-bsp 里），装更新那一项说没有安装程序；按键能不能在 initramfs 里读到（6T 的 ABL 自己也认音量下加电源键）要在手机上看（[39](39-oneplus-6t.md) §15.5）；没有状态分区就不计数。光把 `rauc-abl` 加进 initramfs 不够，所以先不加（2026-12-01 查的）：
  - 6T 读不了 U 盘和存储卡：主线设备树里它的 USB 只做设备，也没有卡槽（USB 主机要改的在 [39](39-oneplus-6t.md) §2 键盘那一条），存日志也一样做不了。包得先有路进来：USB 主机，或者从电脑经 USB 设备口送进来（下面「从电脑装更新」那一条，像安卓 recovery 的 `adb sideload`）。
  - 大小：RAUC 连同它要的 glib、libpcre2、libmount、libffi、zlib，加上 `rauc-abl`、`rauc-conf`，6T 的 initramfs 解开 23.4 → 30.5 MB，压缩后 9.64 → 12.05 MB（多 2.4 MB；解开的 7.0 MB 里 glib 占 5.3 MB）。量法：2026-12-01 构建的 6T A/B initramfs 后面接上这几个包的文件，照构建的 `gzip -9 -n --rsyncable` 压，没有用 bitbake 构建。ramdisk 从 7.2 MB 涨到 9.6 MB 本身就是 A/B 镜像起不来的候选原因之一（[39](39-oneplus-6t.md) §16.20），ABL 有没有上限弄清以前不该再加。
  - 没有状态分区时 RAUC 的状态：RAUC 的数据目录和 `rauc-abl` 读的 `boot` 都在数据分区的 `/var/lib/slots` 上，救援模式不挂数据分区。要么放在内存里（`phone-abslot --booted <槽> slots` 写一份 `boot`，好的槽取它的 `good=`；写的那个槽在数据分区上的 RAUC 记录要等系统下一次更新才对，`rauc status` 先显示旧的版本，自适应更新复用块以前都重算哈希，不会写错，§3.5），要么改「数据分区只在清除时挂」。要负责人定。
- 从电脑装更新、把日志交给电脑（经 USB 链路，原来设计的 `kario device rescue-update`、`rescue-logs`）。
- 目录以外的汉字（文件名、RAUC 报的错里的）显示成 `?`：全的字库装不进 VT（一个字体最多 512 个字形），GB2312 的 6763 个汉字 32×32 压缩后 214 KB，GB2312 加 Big5 共 15443 个 486 KB（2026-12-05 量的，Unifont 18.0.02），只有 `phone-rescue` 自己在 framebuffer 上画字才用得上，没打算做。救援模式自己的那份做了（上面「中文的字」，2026-12-06）。
- 重启原因：initramfs 认 `kario.rescue=1`（2026-12-05），系统往 `misc` 里写 `boot-recovery`（2026-12-12，上面「怎么进」第 2 条），宿主机测试 ✓，QEMU 的 U-Boot 盘上认 `kario.rescue=1`（2026-12-11）和从系统重启到救援模式（2026-12-12）都 ✓（§8.8.4）；ABL 那一边（§8.2）没在板子上跑过。板子文件里的按键做了（2026-12-05），6T 上 initramfs 读不读得到音量下和电源键还是要在手机上看（上面那一条）。

### 8.5 分区表：板子文件，和产线怎么写进去

**我们定的表**（高通 UFS 板子的例子；Kario 那几行的大小是设计，**未定**）：

| 分区 | 角色 | 大小 | 谁写 | 说明 |
|------|------|------|------|------|
| `xbl_a/b`、`xbl_config_a/b`、`tz_a/b`、`hyp_a/b`、`aop_a/b`、`devcfg_a/b`、`abl_a/b`…… | `firmware` | 厂商定 | 产线（EDL） | 引导链，我们的 ABL 也在这里。出厂以后要不要更新、怎么更新（RAUC 再加一组子槽，和启动槽一起换），**未定** |
| `modem_a/b`、`dsp_a/b`、`bluetooth_a/b` | `firmware` | 厂商定 | 产线 | 协处理器的固件；Kario 运行时从根槽里的固件包取（§1），随系统更新；这几个分区留着，省得改方案商的工具 |
| `modemst1`、`modemst2`、`fsg`、`fsc` | `efs` | 厂商定 | 基带自己（经 rmtfs）；产线的写号、校准经基带写（§8.6） | IMEI、射频校准 |
| `persist` | `efs` | 厂商定 | 产线：方案商的工具，和我们的出厂测试写校准（§8.6） | 系统里只读 |
| `devinfo`、`misc`、`frp`、`ddr`、`cdt`…… | `misc`、`android` | 厂商定 | bootloader、产线 | 解锁状态、出厂标记、允许解锁、内存训练、板子的数据 |
| `boot_a/b` | `boot` | 各 64 MiB | Kario：产线、RAUC | 6T 的 A/B 启动镜像今天整个 22 MiB（内核、设备树、initramfs，[39](39-oneplus-6t.md) §4） |
| `vbmeta_a/b` | `vbmeta` | 各 64 KiB | Kario：产线、RAUC 的子槽 | §7.1 |
| `rootfs_a/b` | `root` | 各 2 GiB | Kario：产线、RAUC | 名字照 QEMU 的磁盘（[25](25-system-update.md) §1） |
| `state` | `state` | 16 MiB | Kario：产线擦，第一次开机 initramfs 做 ext4 | 持久区（§3.4） |
| `userdata` | `data` | 余下的 | 同上 | 数据；名字沿用厂商的，方案商的工具认得 |

不放的：`dtbo`、`recovery`、`super`、`system`、`vendor`、`metadata`、`vendor_boot`、`init_boot`、各种 dlkm（§1、§7）。这是不用动态分区的表；参考机的根槽改放在 `super` 里（`system_a/b`），另有 `vbmeta_system_a/b`（§8.8.3）。

大小要一次留够：分区表出厂以后改不了，要改只能用刷机工具重写整个存储（数据全丢，卖出去的手机上做不到）。所以根槽按以后的版本留：今天的根约 0.7 GiB（§3.2），QEMU 给 1 GiB，产品给 2 GiB；存储 8 GB 的低端九宫格 SKU 上这太贵，到时按它定，或者做 Virtual A/B（§7.3）。

**板子文件和厂商的分区表**：板子文件的 `[partitions]`（§2）照旧只列 Kario 关心的（上表 Kario 的几行和 `efs` 的几行），`layout = "ab"`、`slots = "abl"`；用 AVB 的板子每个 Kario 的分区都写 `size`（`avbtool add_hash_footer` 要它，§7.1）。整张 GPT 是方案商的分区表（高通是 `partition.xml`，他们的 `ptool.py` 由它生成每个 LUN 的 GPT 映像和刷机用的 `rawprogram*.xml`、`patch*.xml`）加上 Kario 的这几行。两边要一致：`tools/sku.py check --partition-xml <板子> <文件>`（2026-12-04）读方案商的 `partition.xml`（每个 LUN 一个 `physical_partition`，按 LUN 的次序；每个分区只读 `label` 和 `size_in_kb`，没写大小或写 0 的由刷机工具定大小），核对：板子文件的每个分区都在，A/B 的两半都在；板子写了大小的，表里一样大；板子没写大小的 A/B 两半，表里一样大；禁写名单里的分区，板子文件一个也没加、没改大小；`super` 里的逻辑分区不在 GPT 里；Kario 的分区（角色是启动、`dtbo`、根、数据、`state`、`super`、`vbmeta`、`vbmeta_system` 的）都在数据分区所在的 LUN 上。不对的一次全列出来。测试用自己写的一份（`tools/testdata/qcm6490-ref-partition.xml`，厂商的几行是示意），真的表要等方案商（§8.8.3）。高通 UFS 的分区分在几个 LUN 上（6T 的 `xbl` 在两个 LUN 上各一份，§1），Kario 的放在 `userdata` 所在的 LUN（**未核实**）。这是 Kario 自己排的表的规矩：高通给 Android 手机的表把 `boot`、`vbmeta`、`dtbo` 和固件放在一个 LUN 上（6T 的 `boot_a` 是 `/dev/sde11`，在 LUN 4，`userdata` 是 `/dev/sda17`，在 LUN 0，[39](39-oneplus-6t.md) §9.1），这样的表过不了这一条。方案商的表要是也这样放，到时再定：是把 Kario 的几行挪到数据分区的 LUN 上，还是只要求 Kario 新加的分区（`state`）跟着数据分区。

**产线怎么写进去**：

- 刚贴好的板子存储是空的，高通的 ROM 找不到能启动的 XBL 就进 EDL（9008 下载模式）。产线的刷机工具（高通的 QFIL、`fh_loader`，或方案商自己的）先送一个 firehose 引导程序（`prog_firehose_*.elf`）进去，由它照 `rawprogram*.xml` 写每个 LUN 的 GPT 和分区；空的 UFS 先要划分一次 LUN（provision）。一次写好：厂商的引导链和固件、我们的 ABL、Kario 的 `boot`、`vbmeta`、两个根槽（出厂时两个槽一样，[25](25-system-update.md) §1）；`state`、`userdata` 擦掉，第一次开机 initramfs 做 ext4。
- 熔丝烧过以后 firehose 引导程序也要我们的 OEM 密钥签（ROM 只认这把），拿到它的人能经 EDL 重写任何分区（EFS 也能），挡得住旧镜像的只有 AVB 的回滚号（§7.1）。所以它和签名的钥匙一样管：只在产线和售后，不外发。
- fastboot 刷：小批量和返修也可以在 bootloader 里 `fastboot flash`；锁着的 bootloader 不让（§8.2），产线上是先解锁再刷（解锁清数据分区）还是留一条产线专用的路，**未定**。刷机脚本照 6T 的做法：从板子文件取名字、写之前量大小、绝不写禁写名单里的（§4），只是不擦 `dtbo`。
- Kario 交给产线一个**工厂包**（`tools/factorypkg.py`，2026-12-04）：从构建的部署目录取 A/B 布局要写的启动镜像、`vbmeta`、`vbmeta_system` 和稀疏格式的 `super`（根槽在它里面），每个 LUN 一个 `kario-rawprogram<LUN>.xml`（Kario 写的分区各一行 `<program>`，`state` 一行 `<erase>`），加上包里每个文件的 `SHA256SUMS`。每个分区从哪个扇区开始，它不自己算：取方案商的 `ptool.py` 照同一份 `partition.xml` 写的 `rawprogram<LUN>.xml` 里的那一行，填上 Kario 的文件名。ptool 排分区有它自己的规矩（写保护的边界，表里没写时还有个默认的；按性能对齐），我们算的要是跟它做的 GPT 差一点，就写到隔壁的分区上了。每一行先核对：LUN 和大小跟 `partition.xml` 一样，板子文件跟表对得上（`sku.py check --partition-xml`）。不出包、一次全列出来的：禁写名单里的分区，比分区大的映像（稀疏的 `super` 按它写出来的大小算），ptool 没给大小的那一行（长到 LUN 尾的分区），缺的映像、行或者分区，两个映像一个名字，Kario 的分区那一行写的文件名、方案商自己的分区那一行也写着（产线照名字找文件，两个分区会写进同一个文件），只擦不写的 `state` 那一行写了文件。`userdata` 不在包里：它是长到 LUN 尾的那个，行里没有大小；产线擦不擦它，**未定**。方案商的 `rawprogram<LUN>.xml` 里 Kario 的分区那几行本来就写着文件名（ptool 照 `partition.xml` 写的，测试用的那份就是这样），产线要是把它和 `kario-rawprogram<LUN>.xml` 都跑，这几个分区就写两次，方案商目录里同名的文件还可能顶掉 Kario 的。加 `--vendor-rows`（2026-12-05）时，包里也放进给它的每个 `rawprogram` 文件（名字不变），Kario 的分区那几行的 `filename` 改成空的，别的每个字节照 ptool 写的（测试逐字节比）；文件名空着的行刷机工具不写，ptool 给没有映像的分区就这样写。产线跑包里的这几份、不跑方案商原来的，Kario 的每个分区就只由 Kario 那一行写一次。文件名跟包里已有的文件重了的，不出包。宿主机测试用自己写的那份表（`tools/testdata`）和高通的 ptool（qcom-ptool 41cbac4）照它写的 `rawprogram0.xml`；产线的工具认不认这些行，**未核实**；`vbmeta_system` 的映像构建会做了（2026-12-07，§7.1），可参考机还没有能构建的机型，所以还没从真的构建出过包。烧了熔丝的板子上，firehose 只收签过的摘要表（高通的 VIP，镜像 ID `VIP`）里有的包：表是产线那一次刷机发的每个包的 SHA-256，所以它跟着这个包、方案商的那一半（签过的引导链）、刷机工具（qdl）和它的那一行命令走，包里的文件改一个字节就要重做。表在内部仓库做、签（`kario-oemsign vip`，内部文档 67 §8.4；2026-12-05，宿主机测试 ✓，**未上真机**）：先照 `SHA256SUMS` 核对包，行写的文件要在包里或引导链的记录里，qdl 干跑出表，再核对表里按顺序有每一行的数据包。所以包要带上产线这一次写的全部东西：带方案商的行（`--vendor-rows`）时还缺 ptool 同一次出的 `gpt_main<N>.bin`、`gpt_backup<N>.bin` 和 `patch<N>.xml`，**未实现**；产线要用 qdl（`qdl --storage=ufs --vip-table-path=...`），用 QFIL 或方案商的工具时它们的 VIP 表怎么做**未核实**。厂商那一半由方案商交，经制品库（67 §5）。

联发科（SP Flash Tool、scatter 文件）、展锐（ResearchDownload、`.pac` 包）是同样的流程、各自的工具，到那块板子上再写。

### 8.6 产线写什么、用谁的工具

| 写什么 | 存在哪 | 谁定、谁给 | 谁写、用什么 | Kario 的事 | 现状 |
|------|------|------|------|------|------|
| 熔丝：OEM 公钥哈希、打开安全启动、关掉调试口 | SoC 的熔丝（QFPROM） | 我们的 OEM 密钥（HSM，65） | 产线照高通的流程（Sectools 做熔丝的映像，开机时由 TZ 烧，**未核实**） | 同一把钥匙签的整条链在没烧的板子上开机过，才烧（§8.2） | **未实现**（61 的引导程序那一行） |
| 分区表和映像 | UFS / eMMC | 方案商的 `partition.xml` 加 Kario 的几行（§8.5） | EDL 刷机工具；返修可以用 fastboot | 工厂包 | 工厂包 ✓（`tools/factorypkg.py`，宿主机测试）；产线的工具认不认**未核实**；VIP 的签名摘要表做了第一步（内部），工厂包还缺 ptool 的 GPT 文件 |
| IMEI | 基带的 NV（EFS：`modemst1/2`；`fsg` 是出厂的备份） | 正规渠道申请的号（51：不写来路不明的号）：品牌的所有者（我们，不是代工厂）向 GSMA 指定的发号机构申请每个型号的 TAC（IMEI 的前 8 位；国内是电信终端产业协会 TAF），后面的序号我们按台分配 | 芯片厂或方案商的写号工具经 Diag 和基带说话（高通是 QPST 一类），写进 NV，再备份到 `fsg` | 工厂模式里给出 Diag 的通道（下面）；Kario 的代码从不写 IMEI，只读出来（`*#06#`，出厂测试的 `modem` 检查，报告里不写，[40](40-testing.md) §10.1） | **未实现** |
| 射频校准（蜂窝、GNSS；Wi-Fi、蓝牙的看芯片） | 基带的 NV（EFS）；Wi-Fi、蓝牙的存哪看芯片（**未核实**） | 方案商 | 方案商的校准工位：综测仪加高通的校准工具（QDART 一类），经 Diag | 同上 | **未实现** |
| 传感器校准（加速度计、陀螺仪的零偏，距离传感器的串扰，光线传感器的增益） | `persist`（ext4，照安卓的放法，方案商的工具和固件也认这里） | 我们 | 我们的出厂测试：`phone-factory-test` 加几项校准，只在工厂模式里写 `persist`，正常系统只读挂 | 别人的手机上 `persist` Kario 一律不写（§0、§3.6）；自己的板子上产线就是我们，写它的只有工厂模式里的这个程序，刷机脚本照旧不写 | 出厂测试 ✓（开发机、QEMU，[40](40-testing.md) §10）；校准**未实现** |
| 屏的校准（伽马、白点） | 屏的驱动芯片里（OTP） | 屏厂 | 屏厂出厂时写 | 不校准，只查：纯色和坏点网格（[40](40-testing.md) §10.1 的 `display.patterns`） | 检查 ✓（开发机、QEMU） |
| 序列号、Wi-Fi 和蓝牙的 MAC 地址 | 看芯片（高通的手机常在 `persist` 或基带的 NV 里，**未核实**） | 方案商、我们 | 方案商的工具 | 现在不读；设备号是钥匙库的，和它们无关 | **未实现** |
| 设备证书 | 钥匙库（今天在数据分区的 `phone/factory/`，恢复出厂设置留着它；量产在 TEE 里，**依赖硬件**） | 认证方的 CA（HSM） | `kario-station` 经 USB 连工厂模式的手机，跑 `phone-factory-test`，合格的领证书（[22](22-developer-api.md) §11，59 §2） | 手机这一侧都有；领之前查启动状态是绿色（锁着、我们的钥匙）：`keystore.VerifyPossession`（灌装服务核对设备认证时调它）和 `factory.Provision` 只给认证的启动状态是 `verified-boot:green`，或者是模拟的（QEMU 的 runqemu 那条路、开发机：Kario 的 bootloader 总会说）的发证书；黄色、红色、解锁的（设置里的或 bootloader 的橙色）都拒绝（`keystore.CertifiableBoot`，§7.1） | 领证书 ✓（开发机、网络命名空间、QEMU），**未上真机**，没接过真的 USB 硬件；查启动状态宿主机测试 ✓（2026-12-07），**未上真机** |
| 出厂标记 | `misc` 里 Kario 的一块（§8.8.3；原来想放 `devinfo`） | — | 产线最后一条 fastboot 命令（§8.2） | 有了它 bootloader 不再加 `kario.factory=1` | **未实现** |

**Diag 通道**：写号和射频校准的工具都经高通的 Diag 和基带说话；安卓上内核的 `diag` 驱动把它接到 USB。Kario 的主线内核没有这个驱动，镜像里的 Diag 也默认关（67 §8.2）。做法：工厂模式里 USB 多开一个 FunctionFS 的功能，由 linux-msm 的 `diag-router`（BSD-3-Clause）在它和基带之间转发；只在工厂模式的门开着时起，单独一个用户、在沙箱里，只给它 USB 的这个功能和到基带的通道（方案商的产线工具也是这样单独一个用户，67 §5.6）。它让线那头的电脑能写基带的 NV，所以加它以前先改 [31](31-lock-and-biometrics.md) §13 的威胁模型：拿着没领证书的手机的人（T2）本来就能做这些，领过证书的手机进不了工厂模式（性质 1）。不选的路：在跑方案商安卓的工厂镜像上写号、校准，再刷 Kario：多一次刷机，多花产线的时间、多一次出错的机会。方案商的工具认不认非安卓的手机，要问（62（内部文档）第 27 问）。

**产线的顺序**（设计）：

1. 贴片以后：EDL 写分区表和全部映像（§8.5）。bootloader 从这时起就是锁着的；`devinfo` 里没有出厂标记，它给内核加 `kario.factory=1`。
2. 第一次开机，查整条链起得来；烧熔丝；再开一次机，查烧过以后照样起得来。
3. 射频校准、写 IMEI：方案商的工位，经工厂模式的 Diag。
4. 组装以后：Kario 的出厂测试（按键、屏、声音、振动、传感器……，[40](40-testing.md) §10）和传感器校准（写 `persist`）。
5. 领设备证书，启动状态不是绿色的不发（[22](22-developer-api.md) §11）；手机写着已拿到证书，关机。
6. 最后一条 fastboot 命令写出厂标记（漏了也不要紧，领过证书的手机进不了工厂模式），装箱。

bootloader 一开始就锁着，不放到最后锁：解锁、上锁都清数据分区（§8.2），今天的设备密钥和证书就在数据分区上，最后才锁会把第 5 步领的证书清掉。

**返修**：基带换了、`persist` 坏了，要重写 IMEI、重新校准，可领过证书的手机进不了工厂模式，也就没有 Diag。原型上用 EDL 重写整个存储时，数据分区里的设备密钥和证书跟着没了，手机回到没领证书的样子，又能进工厂模式，正好能重来一遍；量产的密钥和证书在 TEE 里，不会这样丢，返修要另一条路（**未定**）。

### 8.7 意外关机之后：数据分区先查再挂（2026-11-30）

> 状态：做了（2026-11-30），三种布局（userdata 布局、bootloader 管槽的 A/B、状态分区管槽的 A/B）挂数据分区以前都走 `slot-abl` 的 `data_check`。宿主机测试 ✓：`tools/slots_test.py` 的 `DataCheck`（主机的 e2fsprogs 对着用 debugfs 弄坏的小 ext4 跑 `data_check`；2026-12-04 加了查的时候的那一屏和截停以后再查的三个用例，旧的 `slot-abl` 三个都不过）和 `UserdataLayout` 的两个新用例、`ota/bootstate` 的 `TestReadDataCheck`、`shell` 的 `TestDataCheckTold`；2026-12-06 加了记录里的 `lost=`（`DataCheck` 的 `test_the_record_counts_what_went_into_lost_and_found`，旧的 `slot-abl` 不过）、设置的「存储」页（`apps/settings` 的 `TestStorageNoticesOpenTheirPage`、`TestStoragePage`，前者在旧代码上失败：通知点开什么页面也没有）和看过就拿掉的通知（`shell` 的 `TestNoticeReadOnItsPage`、`TestDataCheckView`，**未验证**：夜间的 Shell 测试排在验证链之后）。QEMU ✓：`make yocto-userdata-test` 加了两次开机（下面），2026-11-30 在构建机上六次开机都过了（2026-12-04 的两处改动还没在 QEMU 上跑：下一条验证链的 `make yocto-userdata-test` 跑到，**未验证**）。**未上真机**（6T 上的步骤在 [39](39-oneplus-6t.md) §15.6）。

**什么时候查**：initramfs 挂数据分区以前读它的超级块：日志还要恢复（`needs_recovery`：挂着的时候断电、内核崩溃、长按电源键强制关机都会留下它），或者没标成有效，或者内核标了错误，就是没有干净卸载。干净关机的不查，开机不多花时间。

**怎么查**：

1. 先 `e2fsck -f -p`（preen：只修不用问就能安全修的，比如位图和计数）。要 `-f`：ext4 有日志，断电以后超级块照样标着干净，不加 `-f` 只重放日志，坏的地方查不出来。
2. preen 修不了的（退出码 4 到 7：还有错没修，没出操作错误、也没被截停；比如一个文件的目录项没了）再 `e2fsck -f -y`：全修，找不到目录的文件放进 `lost+found`。
3. 每一遍最多 `FSCK_SECONDS`（120 秒）：到时发 SIGTERM，e2fsck 在能停的地方停下（退出码 32，查出了错没修时是 36，还在重放日志时是 8）；截停的那一遍以后不再跑 `-y`；两遍加起来最多 240 秒。截停的那一遍已经重放了日志、超级块标着干净（构建机的 e2fsprogs 1.45.6 上量的），以后正常关机再开机就不查了：所以截停以后 `data_again` 用 `tune2fs -E force_fsck` 在超级块里标上「查出过错误」，下一次开机不管怎么关的机都再查，查完整的那一遍把标记去掉（2026-12-04）；两遍 240 秒总也查不完的手机每次开机都这样再查一次。busybox 没有 `timeout`，看门狗是脚本自己的循环，每秒看一次 e2fsck 还在不在：它的 `sleep` 最多比这一遍多活一秒，不会留到起来的系统里。
4. 查出什么都接着开机：读写挂上；挂不上读写就只读挂（内核日志写明写进去的不会留下）；都挂不上才照以前（userdata 布局：10 秒后重启，让 ABL 数次数；A/B：`/var/lib` 留在只读的根上）。从不停在 initramfs 里。

重放日志、清掉打开着被删的文件（orphan）不算修复：e2fsck 对这些的退出码是 0，真修了问题才是 1（e2fsprogs 1.47.4 的 `fix_problem`：`PROMPT_NONE` 和 `PR_NOT_A_FIX` 的不算）。所以多数断电以后什么也不说。每一遍的前 40 行输出和结论写进内核日志（`phone-initramfs: userdata: …`），pstore 和 `bringup-log` 里看得到。

**查的时候屏幕上**（2026-12-04）：开始查以前，救援模式的 `phone-rescue` 在 VT 上画一屏「正在检查手机的存储……」（`busy checking`），下面是「手机上次没有正常关机，检查可能要几分钟。」和「请不要关机。」；画完就退出，不读按键，也不像救援模式那样让屏幕一分钟后熄掉（VT 的熄屏照原样留给起来的系统）；画不出来（没有 VT）也照样查。语言是系统抄到状态分区里的那份（`locale`，和救援模式读的一样，`slot-abl` 的 `persist_lang`）；没有状态分区的板子（6T）查以前读不到语言，用英文；中文用救援模式自己带的字（§8.4「中文的字」，2026-12-06）。查完这一屏留在 VT 上，直到系统的界面接管屏幕。**未上真机**。

**告诉用户**：修了（哪一遍的退出码是 1 到 3，或者跑了 `-y`）记成 `repaired`；没修好（退出码 4 以上，或者被截停）记成 `unrepaired`；写进 `/var/lib/slots/data-check`（三行：`result=`、`boot=<这次开机的 boot_id>`、`lost=<放进 lost+found 的文件和目录数>`（两遍里 e2fsck 每回答一次 `Connect to /lost+found? yes` 算一个；2026-12-06 以前的记录没有这一行）；只解析、从不执行；临时文件、sync、改名、sync）；什么都没修就不写，上一次的记录留着。有状态分区的板子上它在状态分区里，数据分区只读时也写得下；userdata 布局和没有状态分区的板子上它在数据分区上。Shell 启动时读它（`ota/bootstate` 的 `ReadDataCheck`），`boot` 是这次开机时以「设置」的名义通知一次：

- 修了：「有些文件修复过了」，正文「手机意外关机了，再开机时检查并修复了存储。」
- 没修好：「手机的存储有错误」，正文「手机意外关机了，再开机时的检查没能修好存储。请备份重要的内容。」

日志里写 `storage: the data partition, not unmounted cleanly, was checked as the phone started: repaired`。说过的那次开机记在 `<状态目录>/shell/data-check-told`（第一行是 boot，第二行 `at=` 是说的时间，Unix 秒）：同一次开机里 Shell 重启不再说，以后的开机也不说。这次开机 Shell 没起来就没人说了（和 [25](25-system-update.md) 里退回到另一个槽的通知一样）。

**设置里看得到**（2026-12-06，机主在 6T 上看到设置有角标 1、点进去什么也没有）：通知点开是「设置 › 我的设备 › 存储」（`settings.get` 的 `storage`：`free`、`total`、`level`、`data_check`），写着可用多少、共多少，以及「上次意外关机」一节：手机没有正常关机就断电了、再开机（说的那一刻，`at`）时检查了存储；检查结果「已修复」或「未能修复」；放进 lost+found 的有几个（记录里没有 `lost=` 时不写这一行）；有的话说明 lost+found 里是检查时找不到所在文件夹的文件，任何应用都不会去那里找，可能有照片、短信或某个应用的数据不见了；最后是要做什么：修好了「不需要做什么。」，没修好「请备份重要的东西：存储里还有错误。」。记录一直留着，这一节以后的开机也在。「存储空间不足」「存储空间已满」的通知也通向这一页。这一页在前面过（点开通知，或者自己从设置里打开），通知就从通知中心里拿掉，设置的角标随之消失（[19](19-core-apps.md) §1 设置一行）。lost+found 在数据分区的根上、只有 root 读得到，手机上没有看它的界面：**未实现**。**未上真机**。

**initramfs 多了什么**：`e2fsprogs-e2fsck`（只有 `e2fsck`）和 `e2fsprogs-tune2fs`（`tune2fs`，给截停的检查做标记；busybox 没有 `tune2fs`），它们要的库 `mke2fs` 已经带进来了。

**QEMU 测试**（`make yocto-userdata-test` 的最后两次开机，6T 的 userdata 布局，不用快照）：用 debugfs 在 userdata 上建两个文件，删掉一个的目录项、把另一个的 inode 在位图里标成空闲，再标上 `needs_recovery`（像断电），确认 `e2fsck -fn` 报错；开机：initramfs 先 preen、再修，系统起来，自测的「存储检查」用例看到通知（这次带 `PHONE_SELFTEST_DATA_REPAIRED` 跑）；关机后在 QEMU 外 `e2fsck -fn` 干净，丢了目录项的文件在 `lost+found` 里，记录是 `result=repaired`。再标一次 `needs_recovery`（一次什么都没弄坏的断电）开机：查了，没什么可修，记录没变，自测照样过。2026-11-30 跑的那次：坏了的 userdata（13 万个 inode，约 530 MB）preen 加修复在 QEMU 里花了 3.7 秒，第二次开机只重放日志、查一遍花了 0.7 秒。

**数据分区只读时**（2026-12-05）：Shell 每次启动看自己的状态目录（`/var/lib/phone`）在不在只读挂的文件系统上（statfs 的 `ST_RDONLY`：initramfs 只能只读挂上数据分区，或者 A/B 上挂不上、`/var/lib` 留在只读的根上）。是的话日志写一行 `storage: … mounted read-only`，每次开机在「设置」的名下通知一次「手机现在什么都存不下」：说过的标记放在 `/run` 里（状态目录写不进），同一次开机里 Shell 重启不再说，下次开机还是只读就再说；每半分钟、每分钟要存一次的流量记录和屏幕使用时间不再去写（写不进，每次都会失败、记一行日志、留到下次再写）；数据检查的通知的标记这时也放到 `/run`，不然 Shell 每次重启它都再说一遍。开机引导（产品有的话）这时既不开始，也不回到它停的那一步（2026-12-06）：它问的（语言、密码、账号）存不下，而 A/B 上数据分区挂不上时每台手机看着都是新的，挂不上的手机会每次开机都走一遍引导；这样一次看着是新手机的启动用新手机的默认（定位先关：引导的隐私那一步本来要先问），只有上面那条通知；状态目录写得进的第一次启动才开始引导，或者回到它停的那一步。用户自己改的、存的（2026-12-07）：Shell 替用户做的一件事（一个按键、一次触摸、前台应用的一个请求，比如在设置里改一项、存联系人、定闹钟、给权限）这时写了状态目录的，每次开机提示一次「改动存不下：手机的存储现在只读，重启后就没了」，说过的标记也放在 `/run`，同一次开机里 Shell 重启不再说；Shell 自己在后台存的不算，后台应用的请求也不算。宿主机测试 ✓（替身说只读），**未上真机**（[39](39-oneplus-6t.md) §15.6 第 5 步）。

**还没做的**：

- 没有状态分区的板子（6T）上，查的那一屏不知道用户的语言（系统抄的那份在数据分区上，查完才能读）。
- 数据分区只读时，应用在自己的进程里写的（TypeScript 应用的存储、Go 应用自己的文件）Shell 看不到，不提示：应用自己收到写不进的错；它经系统的接口请求存的照上面提示。
- 状态分区（16 MiB）不查。

### 8.8 三部参考机的整套引导栈（QCM6490，2026-12-03 设计）

> 状态：设计（2026-12-03，负责人要参考机有我们自己的 bootloader、链式验证和动态分区，整套查过、补全）。三部参考机（[24](24-sku-framework.md) §9：九宫格 `ref-t9-qcm6490-4g`、全键盘 `ref-qwerty-qcm6490-4g`、翻盖 `ref-flip-qcm6490-4g`）用同一个模组（Quectel SG560D-EM），引导链和分区表三部一样；每部不一样的（开机按的键、bootloader 的画面画在哪块屏上）在 [24](24-sku-framework.md) §9.11。下面的全部**未实现**、**未上真机**；还没有模组的资料，高通的部分照公开的源码和文档写（§10，2026-12-03 读的），标了**未核实**的到板子上核对。它改了以前的三处决定：§7.1 的「包含的描述，不用链式分区」和「U-Boot 的 AVB：QEMU 上不做」，§7.2 的「自己的产品板用不着 `super`」；6T 和 QEMU 今天的做法不变，到对应的任务做完才改（§9 的表）。

#### 8.8.1 一级一级：谁构建、谁签、用哪把钥匙

熔丝 → PBL → XBL → ABL → `vbmeta` →（链）`vbmeta_system` → `boot`（内核、设备树、initramfs）→ `super` 里的根槽 → dm-verity。

| 阶段 | 分区 | 谁构建 | 谁签、用哪把钥匙 | 它用什么验下一级 | 回滚号 | 现状 |
|------|------|------|------|------|------|------|
| PBL（ROM） | 芯片里 | 高通 | — | QFPROM 熔丝里的 OEM 公钥哈希验 XBL 的证书链；安全启动的熔丝没烧时什么都启动 | — | 不是我们的 |
| XBL（SBL、XBL_SEC 和它里面的 UEFI 核心）、`xbl_config` | `xbl_a/b`、`xbl_config_a/b` | 高通，经 Quectel 的发布 | OEM 根密钥，经 Sectools 签；熔丝没烧的开发板上高通的测试签名就够 | 同一个 OEM 根的证书链验 TZ、hyp、AOP……和 ABL | 高通的防回滚熔丝（OEM 的版本号），用不用**未定** | 签名的一步在内部仓库做了（`kario-oemsign`：经 PKCS#11 用 HSM 里的 OEM 密钥签，SoftHSM 上测过，内部文档 67 §8.4）；真的 Sectools 没跑过，**未上真机**（wti-oemsigning） |
| TZ（QTEE）、hyp（Gunyah）、AOP、devcfg、qupfw、uefisecapp、cpucp、shrm…… | 各自的 `_a/b` | 高通，经 Quectel | 同上 | TZ 在 remoteproc 加载时验协处理器的固件 | 同上 | 签名的一步在内部仓库做了（`kario-oemsign`：经 PKCS#11 用 HSM 里的 OEM 密钥签，SoftHSM 上测过，内部文档 67 §8.4）；真的 Sectools 没跑过，**未上真机** |
| 协处理器的固件（基带、ADSP、CDSP、WPSS） | 根槽的固件包（§1）；`modem_a/b` 这些留着不写 | 高通，经 Quectel | 同上（熔丝烧过的机器只认这把签的，67 §8.1） | — | — | 签名的一步在内部仓库做了（`kario-oemsign`：经 PKCS#11 用 HSM 里的 OEM 密钥签，SoftHSM 上测过，内部文档 67 §8.4）；真的 Sectools 没跑过，**未上真机** |
| ABL（UEFI 应用 LinuxLoader） | `abl_a/b` | **Kario**：CodeLinaro 的 edk2 `QcomModulePkg`，模组用的 QCM6490 标签，加 Kario 的补丁（§8.8.2） | OEM 根密钥，经 Sectools | 编在它里面的 Kario 产品 AVB 公钥验 `vbmeta`（绿色）；机主刷的 `avb_custom_key`（黄色） | 跟 XBL 一样（防回滚熔丝） | **未实现**（wti-ablkario、wt-bootpolicy） |
| `vbmeta` | `vbmeta_a/b` | Kario（`phone-avb.py`、avbtool） | Kario 产品 AVB 密钥 `avb`（SHA256_RSA4096，HSM） | `boot` 的哈希描述；指向 `vbmeta_system` 的链式描述（它的公钥、回滚号的位置 1） | 位置 0 | 构建做了（2026-12-07，`phone-avb.py --system-out`，宿主机测试 ✓，§7.1）；QEMU 的 U-Boot 验这条链的用例 **未验证**（§8.8.4）；没有哪台参考机构建过 |
| `vbmeta_system` | `vbmeta_system_a/b` | Kario | Kario 系统 AVB 密钥 `avb-system`（HSM；开发时 `ota-keys.sh` 生成；和 `avb` 一样可以经 PKCS#11 在令牌里签，真的令牌**未验证**） | 根槽（`system`）的哈希树描述：每个槽的 `vbmeta_system` 描述它自己那个槽的根 | 位置 1 | 同上 |
| `boot`：内核、设备树、initramfs | `boot_a/b` | Kario（`phone-abboot`；不要 `vendor_boot`、`dtbo`；没有 `vendor_boot`，启动镜像头只能是第 0–2 版：今天写第 0 版，`Image.gz` 后面接一个设备树，Kario 的 ABL 找得到；不压缩的内核要第 2 版；用哪一版到板子上定，**未核实**） | 不单独签：`vbmeta` 的哈希描述管它 | initramfs 带着两把 AVB 公钥和根槽的 CA 证书 | 跟 `vbmeta` | 启动镜像 ✓（QEMU；6T 构建过） |
| 根槽 `system_a/b` | `super` 里的逻辑分区 | Kario（根槽映像：ext4 加哈希树） | 不单独签：`vbmeta_system` 的哈希树描述，加上今天的签名 verity 描述 | dm-verity 逐块验 | 跟 `vbmeta_system` | `super` ✓（QEMU） |
| `super` 的元数据（liblp） | `super` 开头 1 MiB | Kario（`phone-lpmake.py`） | 不签（安卓也不签，只有校验和）：改了区段，读出来的内容对不上 root digest，dm-verity 照样拒 | — | — | ✓（QEMU） |

- **为什么改成链式**（§7.1 原来定的是包含的描述）：
  1. 两把钥匙分开管：`avb` 是编进 ABL 的根，换它要发一个重新签过的 ABL；`avb-system` 的公钥写在 `vbmeta` 的链式描述里，下一个发布版的 `vbmeta` 换上新公钥就换了，不碰 bootloader。签得最勤的那把（每个发布版）就不是信任的根。
  2. 别家做的手机：bootloader 和 `vbmeta` 由做手机的签（他们的根），链到 Kario 签的 `vbmeta_system`，各签各的；Android 11 起出厂的手机也这样分出 `vbmeta_system`，Kario 的映像放上去不用改。
  3. 回滚号分两个位置：以后只换系统、不换 `boot` 的更新（今天没有：两个总是一起写）也有自己的号。
  代价是 §7.1 说过的：多一把钥匙、多一个位置。根槽不用加 AVB 的尾部：链式描述指向的是单独的 `vbmeta_system` 分区，RAUC 和增量包写的槽布局不变。
- **回滚号**：两个位置都用发布版本算的那个数（§7.1），每个发布版一起加。bootloader 只在这个槽标过成功（成功位置上、不可启动位没置）以后才把存着的值提上去，试用中的新槽不提：公开的 ABL 源码就是这样（`avb_should_update_rollback` 只在 `IsCurrentSlotBootable` 时为真）。ABL 把它们和解锁状态一起存在 `DeviceInfo` 的 `rollback_index[32]` 里，经高通闭源的 `QCOM_VERIFIEDBOOT_PROTOCOL`（`VBRwDeviceState`）读写；底下是 RPMB 还是 `devinfo` 分区，**未核实**：要是 `devinfo`，经 EDL 就能改回去，防回滚就没有防重放的保证（板子上第一件要查的，§8.8.4）。
- **initramfs**（bootloader 验过的板子上）：从 `vbmeta_<槽>`、`vbmeta_system_<槽>` 两个分区读，用同样两把公钥再验一遍链，再核对 `vbmeta` 的摘要就是 bootloader 在命令行上给的 `androidboot.vbmeta.digest`：它打开的根槽就是 bootloader 担保的那一个；dm-verity 的表照旧和签名的 verity 描述对上（§7.1）。这样的板子上 initramfs 不再存自己的最小回滚号（状态分区里的挡不住重放，bootloader 存的才算）。做了（2026-12-07，宿主机测试 ✓；2026-12-12 QEMU 上 ✓；**未上真机**）：`partitions.conf` 有 `avb=bootloader`、bootloader 管槽（`slots=abl` 或 `bootctl`）时，`slot-avb` 的 `avb_chain` 在 `veritysetup open` 以前跑 `phone-avb chain`：`vbmeta` 用 `/etc/phone/avb.pub.pem` 验，它对 `vbmeta_system` 的链描述正好一个、公钥就是 `/etc/phone/avb-system.pub.pem`、位置 1、带槽后缀，`vbmeta_system` 用这把验、不再往下链，`vbmeta` 里没有根的哈希树描述；`vbmeta_system` 里根槽的哈希树描述就是启动镜像里的 verity 描述；两个映像（各自的头和两块，不带后面的填充）的 SHA-256 等于命令行上最后一个 `androidboot.vbmeta.digest`（bootloader 的词接在启动镜像自己的命令行后面）。没有摘要、少一个分区、哪一样不对，都当这个槽验不过（`give_up`、重启或救援，§3.3）。没有 `vbmeta_system` 的这种板子只验 `vbmeta` 里包含的描述和摘要。QEMU 的 U-Boot 盘 2026-12-11 换到 U-Boot 管槽（wt-ubootslotroot），2026-12-12 起每次开机走这条路（§8.8.4）：好的那一对打开；`boot_a` 带另一个根的描述、U-Boot 照样验过的（`vbmeta_system` 里的哈希树描述对不上），U-Boot 起了内核以后盘上换掉的那一对（摘要不是 U-Boot 给的），解锁着 `fastboot boot` 起的、命令行上没有摘要的，都被拒，QEMU 上 ✓（`make yocto-uboot-test` 的 `chain-root`、`chain-digest`、`chain-fb-boot`，2026-12-12）；参考机**未上真机**。
- **ABL 给命令行加的**：`androidboot.slot_suffix`、`androidboot.verifiedbootstate`（`green`、`yellow`、`orange`）、`androidboot.vbmeta.digest`，Kario 的补丁再加 `kario.factory=1`、`kario.rescue=1`（§8.2）；不加 `root=`、`skip_initramfs`。启动镜像里只有一个设备树时，Kario 的补丁原样用它，不要 `qcom,msm-id`、`qcom,board-id`、`qcom,pmic-id`（wti-ablkario2，只编过，**未上真机**）；有几个时 ABL 照这些编号和板子的比着挑（值看模组的 CDT）。
- **开机时的键**（公开的 ABL 源码，`LinuxLoader.c`）：按着音量加进 fastboot，按着音量下按 recovery 起；Kario 的补丁把 recovery 换成照常起当前槽、命令行加 `kario.rescue=1`。PMIC 记的重启原因（`kario device reboot bootloader`、`recovery`）走同一条路。黄色、橙色的警告等 10 秒照样启动，红色的等 30 秒后关机。

**钥匙**（产品的都在 HSM 里，内部文档 65；开发时每个构建目录一把，§7.1）：

| 钥匙 | 签什么 | 公钥在哪 | 换它要什么 |
|------|------|------|------|
| OEM 根密钥（高通的 OEM 钥匙） | XBL、TZ……、ABL、协处理器的固件、firehose 引导程序 | 公钥的哈希烧在 QFPROM 里 | 换不了：熔丝烧了就是它（能不能放几把、作废一把，**未核实**，§8.2） |
| `avb`（Kario 产品 AVB 密钥） | `vbmeta` | 编在 ABL 里（`OEMPublicKey.h` 的那一份） | 重新签一个 ABL 发出去（引导链出厂以后怎么更新**未定**，§8.8.5） |
| `avb-system`（Kario 系统 AVB 密钥） | `vbmeta_system` | `vbmeta` 的链式描述里 | 下一个发布版的 `vbmeta` 换上新公钥 |
| 根槽的 CA（今天的） | 根槽的签名 verity 描述 | 启动镜像里（§3.3） | 跟启动镜像一起换 |
| 模块密钥 | 内核模块 | 内核里 | 每条发布线一把（§7.4） |
| 更新包的密钥 | RAUC 的更新包 | 根槽的钥匙环（[25](25-system-update.md)） | 照 [25](25-system-update.md) |

#### 8.8.2 bootloader 选哪个

QCM6490 上能走的四条路（公开的资料，2026-12-03 查的，§10）：

| | A：Kario 编的 ABL（推荐） | B：ABL 链式加载 U-Boot | C：U-Boot 换掉 ABL 和 UEFI | D：开放的启动固件（TF-A、OP-TEE、U-Boot） |
|------|------|------|------|------|
| 是什么 | CodeLinaro 的 edk2 `QcomModulePkg`（`git.codelinaro.org/clo/la/abl/tianocore/edk2`，有 QCM6490 的标签，比如 `LA.UM.9.14.6.r1-02800-QCM6490.QISI14.0`），BSD-3-Clause；Kario 加补丁、编，XBL 里的 UEFI 从 `abl_a/b` 加载它。SHIFTphone 8（QCM6490）公开的 ABL 就是它的改版 | 厂商的（或我们的）ABL 照常起，`boot` 里装的是打包成 boot.img 的 U-Boot（U-Boot 的高通文档写的第一种装法），U-Boot 再验系统、选槽 | 上游 U-Boot 的 `qcm6490_defconfig`：给 LE 布局的开发板烧进 `uefi_a/b`；安卓布局的模组 UEFI 在 `xbl` 里，要 `patchxbl` 改了再签 | meta-qcom 2026-03-05 合进的 PR #1172：TF-A（BL2、BL31）、OP-TEE、U-Boot 换掉高通的 TZ 和 UEFI，只有 RB3 Gen 2（QCS6490） |
| 签名 | OEM 根密钥，和 XBL 一样 | ABL 同 A；U-Boot 由 ABL 当成 boot 验，只能用 `avb_custom_key`，黄色（Linaro 2024-08：安全启动「只有链式加载这一种直截了当」） | 改过的 `xbl` 要我们签 | BL2 现在还要高通（QTI）自己的签名，经 Sectools；「以后新的 XBL 会去掉这个要求」，只用 OEM 签的办法还没公开 |
| AVB、锁、防回滚 | libavb；锁的状态和回滚号经 TZ 存（§8.8.1），强制 | U-Boot 的 libavb：没有 OP-TEE 时锁的状态和防回滚不强制（U-Boot 的 AVB 文档） | 同 B | OP-TEE 的 AVB 可信应用存在 RPMB 里，强制（RB3 Gen 2 上，**未核实**） |
| A/B | GPT 属性（§3.3），`rauc-abl`、`phone-abslot` 照 6T 用 | 两层：ABL 的槽加 U-Boot 的 `bootloader_control`（`misc`） | `bootloader_control`（`CONFIG_ANDROID_AB`、`bcb ab_select`） | 同 C |
| fastboot | 有，在 UFS 上，`flashing lock/unlock`、`avb_custom_key` | ABL 的有；U-Boot 的没有 UFS 后端 | U-Boot 的 fastboot 在高通手机上没有 UFS 后端，RB3 Gen 2 上「还不支持」 | 同 C |
| 解锁 | `frp` 的那一位（§8.2）、清数据，规矩由 Kario 的补丁改 | 两层都要管 | 上游 U-Boot 的 fastboot 没有 `flashing` 命令（2026.01 里也没有 `CONFIG_FASTBOOT_CMD_FLASHING`；QEMU 上 Kario 用补丁加了，§8.8.4），锁的状态要有 OP-TEE 才存得住 | 同 C，有 OP-TEE |
| 交给 TEE | `KeyMasterSetRotAndBootState`（颜色、信任根、系统版本和补丁级别）、`SetVerifiedBootHash`（vbmeta 的摘要）交给 QTEE 的 keymaster | ABL 交的是 U-Boot 那一级的（黄色），系统的没人交 | 没有 | 交给 OP-TEE（keymaster 要另找或自己写） |
| 代价 | 高通的代码，大；没有公开的配方从源码编它（meta-qcom 只有编好的 ABL 和 `abl2esp`），Yocto 配方（edk2 的工具链）要自己写；它调的闭源部分（验证启动的协议、显示、按键，都在 XBL 里）改不了；模组厂的 ABL 有没有自己的改动**未核实** | 两个 bootloader、两套槽；锁、防回滚不强制；多一级要签、要更新 | 锁和防回滚不强制，没有 keymaster 的交接，没有 UFS 的 fastboot，U-Boot 画不出我们的屏；改 `xbl` 就离开了模组厂测过的东西 | 只有 QCS6490（没有基带）：QCM6490 上基带的认证和它要的 TZ 服务离了 QTEE 行不行**未核实**（有一个给 OP-TEE 加高通 PAS 可信应用的 PR，#7721，合没合**未核实**；PR #1172 的测试表里 RB3 Gen 2 的 ADSP、CDSP、Wi-Fi 过了）；还要高通签 BL2；换掉了模组厂的 TZ |

**推荐 A**：只有它在 QCM6490 上锁的状态和防回滚是强制的（经 TZ），把启动状态和信任根交给 TEE（设备认证要它，§8.2），有 UFS 上的 fastboot；槽照旧在 GPT 属性里，6T 上做的 `rauc-abl`、`phone-abslot`、`give_up`（§3.3）原样用；QCM6490 的手机已经这样出厂（SHIFTphone 8），Fairphone 5（QCM6490）上 CalyxOS 用自己的 AVB 钥匙锁上（黄色）也是现成的例子；BSD-3-Clause，补丁能公开。「我们自己的 bootloader」就是这个意思：源码是高通公开的那一份，构建、补丁、编进去的钥匙和规矩是 Kario 的；不从头写（[27](27-usb-typec.md) §4.1）。

- 参考机上不用 U-Boot：它用在 QEMU 上做参考链（§8.8.4），6T 上也用它做测试和演示（负责人 2026-12-03；6T 上第一步做了：ABL 当启动镜像起的 U-Boot 用 Kario 的钥匙验 `boot_<槽>` 再起它，只 `fastboot boot`，[39](39-oneplus-6t.md) §5.1，宿主机测试 ✓，**未上真机**；写进 `boot_<槽>` 是第二步）：同样的 libavb、同样的规矩，没有板子时测。规矩写成一个小的 C 模块（宿主机的单元测试），ABL 的补丁和 QEMU 的 U-Boot 都调它，两边是同一份逻辑：`boot/policy/`（wt-bootpolicy，2026-12-04，宿主机测过，§8.8.4 的表后）；它的许可是 MIT（负责人 2026-12-04 定的，§8.8.5）。
- B 不用：两套槽、两次签名，系统那一级还是不强制。开发时可以临时用（不签、解锁着），不是产品的路。
- C 不用：丢掉的正是产品要的（强制的锁、防回滚、TEE、fastboot）。
- D 先看着：等它支持 QCM6490 和基带、不要高通签 BL2；那时安全世界整个是开放的（OP-TEE 上可以放 Kario 自己的钥匙库可信应用）。第二代板子再看（§8.8.5）。

#### 8.8.3 分区表、动态分区和更新

三部一样（`qcm6490-ref` 和 `qcm6490-flip` 两个板子文件写同样的 `[partitions]`）。厂商的分区（引导链、固件、EFS、`persist`、`devinfo`、`frp`……）照 Quectel 的 `partition.xml`（还没有，**未核实**），就是 §8.5 那张表的上半；模组的存储是 UFS 还是 eMMC 看 Quectel 的手册（**未核实**）。Kario 的几行（大小是设计）：

| 分区 | 角色 | 大小 | 谁写 | 说明 |
|------|------|------|------|------|
| `boot_a/b` | `boot` | 各 64 MiB | Kario：产线、RAUC 的子槽 | 内核、设备树、initramfs |
| `vbmeta_a/b` | `vbmeta` | 各 64 KiB | Kario：产线、RAUC 的子槽 | 回滚号的位置 0 |
| `vbmeta_system_a/b` | `vbmeta_system`（新的角色） | 各 64 KiB | Kario：产线、RAUC 的子槽 | 位置 1 |
| `super` | `super` | 8 GiB | Kario：产线写整个；之后只有更新改元数据（下面） | 1 MiB 元数据加逻辑分区 |
| `system_a`、`system_b`（`super` 里） | `root`（`super = true`） | 各 2 GiB 起，能长 | Kario：产线、RAUC（根槽） | 组 `kario_a`、`kario_b`，每组最多是 `super` 能用的一半 |
| `misc` | `misc` | 厂商定 | bootloader；Kario 的出厂标记（下面） | |
| `frp` | `android` | 厂商定 | 系统只写「允许 OEM 解锁」那一位（§8.2）；刷机脚本不写 | |
| `devinfo` | `android`（禁写） | 厂商定 | 只有 ABL | 解锁状态、`avb_custom_key`；回滚号也许在这里（§8.8.1） |
| `state` | `state` | 16 MiB | Kario：产线擦，第一次开机 initramfs 做 ext4 | 持久区（§3.4）；救援模式计数要它（§8.4） |
| `userdata` | `data` | 余下的 | 同上 | 64 GB 的模组上约 50 GB（**估计**） |

不放的：`dtbo`、`vendor_boot`、`init_boot`、`recovery`、`metadata`、dlkm；`super` 里也没有 `vendor`、`product`、`system_ext`、`odm`：Kario 的固件在根槽里（§1）；要不要一对放闭源固件的 `vendor_a/b` 由负责人定（§8.8.5）。

这一版 ABL 原来每次启动都要 `dtbo`，少载入一个就不启动：Kario 的补丁只在槽有 `dtbo` 分区时要它，签过名的 `vbmeta` 描述了的才必须有（分区表里丢了它也不启动），没描述的不载入也不要（wti-ablkario2，只编过，**未上真机**）。别的不放的它不要：`vendor_boot` 只在启动镜像头第 3 版以后要，`recovery` 只在 recovery 启动时要（Kario 的补丁把它换成照常起这个槽），`init_boot` 这一版不认。

板子文件（`sku/boards/qcm6490-ref.toml`、`qcm6490-flip.toml`，2026-12-04，`sku.py check` 核对过，测试核对这里的表就是它们的；大小是设计，厂商的几行等 Quectel 的 `partition.xml` 核对（`sku.py check --partition-xml`，§8.5），标在 `unverified` 里）。`avb = "bootloader"`：A/B 布局写这个槽的 `vbmeta`、`vbmeta_system`（§2）：

```toml
[boot]
avb = "bootloader"

[partitions]
layout = "ab"
slots = "abl"
part = [
    { name = "boot", ab = true, role = "boot", size = 67108864 },
    { name = "vbmeta", ab = true, role = "vbmeta", size = 65536 },
    { name = "vbmeta_system", ab = true, role = "vbmeta_system", size = 65536 },
    { name = "super", role = "super", size = 8589934592 },
    { name = "system", ab = true, role = "root", super = true, size = 2147483648 },
    { name = "state", role = "state", size = 16777216 },
    { name = "userdata", role = "data" },
    { name = "misc", role = "misc" },
    { name = "persist", role = "efs" },
    { name = "modemst1", role = "efs" },
    { name = "modemst2", role = "efs" },
    { name = "fsg", role = "efs" },
    { name = "fsc", role = "efs" },
    { name = "modem", ab = true, role = "firmware" },
    { name = "xbl", ab = true, role = "firmware" },
    { name = "abl", ab = true, role = "firmware" },
    { name = "tz", ab = true, role = "firmware" },
    { name = "frp", role = "android" },
    { name = "devinfo", role = "android" },
]
```

**`misc` 里 Kario 的一块**：出厂标记放在 `misc` 里 AOSP 的 `bootloader_message` 之后留给厂商的地方（偏移照 `bootloader_message.h`），一个带校验和的小记录；ABL 和 QEMU 的 U-Boot 读写同一个格式（同一个规矩模块）。不放 `devinfo`：它经高通闭源的协议读写，结构能不能加字段**未核实**。标记被清掉也没有安全上的问题：领过证书的手机进不了工厂模式（§8.2）。QEMU 上重启的原因也经 `misc`（AOSP 的 `boot-recovery` 命令）；高通上经 PMIC（§8.8.1）。

**动态分区和更新**：

- 产线写整个 `super`（`phone-lpmake.py` 做的映像，两个槽一样，§8.5）；刷机脚本写整个 `super` 做了（2026-12-04，§4，宿主机测试 ✓，**未上真机**），工厂包里的**未实现**（wt-factorypkg 以后）。
- RAUC：根槽是 `/dev/mapper/system_<槽>`（§7.2），`boot`、`vbmeta`、`vbmeta_system` 是它的三个子槽，一起写；换槽照 6T 的 `rauc-abl`（GPT 属性），最后才设为下次启动，所以写的次序无所谓。第一个出厂的版本的 `system.conf` 就要有这几类槽：RAUC 不装带着它不认的槽类的包（§7.1），以后再加就断了从旧版本来的更新。`vbmeta`、`vbmeta_system` 两类子槽 2026-12-07 做了：`sku.py gen` 给 bootloader 管槽又验 `vbmeta` 的板子写 `PHONE_VBMETA_SLOTS`、`PHONE_VBMETA_SYSTEM_SLOTS`（A/B 布局写的那两对），`rauc-conf.bbappend` 照它们在 `system.conf` 里加 `slot.vbmeta.0/1`、`slot.vbmeta_system.0/1`（raw，按 GPT 名字，父槽 `rootfs.0/1`），两种更新包把 `<镜像>.vbmeta`、`<镜像>.vbmeta_system` 当这两类槽的映像整个带上；状态分区管槽的盘照旧把 vbmeta 当文件放在描述旁边（§7.1），给了这两个变量就停。宿主机测试 ✓（照参考机的值真跑 `do_install`）；bitbake 没构建过参考机的 `rauc-conf` 和包，RAUC 没读过这份 `system.conf`，**未验证**；QEMU 的 U-Boot 盘的构建不设这两个变量，RAUC 写这两类子槽在 QEMU 上也没试（§8.8.4 的「还没做的」）。
- 改大小（**未实现**，wt-superflash）：新的根槽映像比它的逻辑分区大时，RAUC 写之前由一个钩子改 `super` 的元数据：只改要写的那个槽的那一份（liblp 每个槽一份元数据），在它的组里还空着的地方让它长；组的上限是 `super` 能用的一半，一个槽长不进另一个槽的地方，正在跑的槽的区段和元数据都不动；放不下就拒装，更新的错误里说原因。改元数据的钩子**未实现**；它要的另外两样 2026-12-04 做了（§7.2，宿主机测试 ✓）：initramfs 照每个槽自己的那份元数据建槽，起的那个槽照它自己的那份，和安卓的第一阶段 init 一样（以前读四份里第一份对的）；`phone-lpmake.py` 把组的上限设成 `super` 能用的一半（以前正好是槽的大小，没有能长的地方）；板子的上限 `sku.py gen` 已经写进 kas 覆盖（`PHONE_SUPER_GROUP_SIZE`，8 GiB 的 `super` 是 4095 MiB，§2）。
- 回滚：更新连同新的 `vbmeta`、`vbmeta_system` 一起写，回滚号是新版本的；新槽试用时 bootloader 不提存着的值，旧槽照样起得来，新槽标好以后才提（§8.8.1）。QEMU 上 U-Boot 照这样提两个位置（0 是 `vbmeta` 的，1 是 `vbmeta_system` 的）：试用中的槽不提，标过成功的下一次开机才提；`vbmeta_system` 的号低于存着的就拒绝（`make yocto-uboot-test` 的 `good`、`chain-rollback`，2026-12-12 ✓）；**未上真机**。
- Virtual A/B（§7.3）：64 GB 的参考机用不着；以后要做，快照放 `super` 的空闲处，这也是 `super` 留大一些的一个原因。

#### 8.8.4 不要板子能做的，要板子的

| 做什么 | 不要板子：怎么测 | 要板子才知道的 | 任务 |
|------|------|------|------|
| bootloader 的规矩：锁着的 fastboot 认哪几条、解锁的条件和清数据、出厂标记和 `kario.factory=1`、救援的原因和 `kario.rescue=1`、启动状态的颜色、什么时候提回滚号、命令行加什么 | 一个 C 模块，宿主机的单元测试（每条规矩一个在旧代码上失败的用例） | ABL 调它的那几处在板子上照样走到 | wt-bootpolicy：模块和测试有了（`boot/policy/`，`make bootpolicy-test`），哪个 bootloader 都还没调它 |
| 验证链：`vbmeta` → `vbmeta_system` → `boot`、根槽 | QEMU 上的参考链：U-Boot（`qemu_arm64`、libavb、`CONFIG_ANDROID_AB`）当 QEMU 的固件起今天的 A/B 镜像；改过的 `boot`、`vbmeta`、`vbmeta_system`，别的钥匙，低的回滚号都拒，解锁时是橙色 | ABL 照样拒、照样给颜色 | wt-ubootavbqemu（第一步做了，2026-12-07：`vbmeta` → `boot`，下面的「QEMU 上的参考链」）、wt-avbchained（`vbmeta_system`：2026-12-07 盘上有了 `vbmeta_system_a/b`，加了链式的四个用例；2026-12-12 到了 U-Boot 管槽的盘上，每个槽都是链式的一对，加了摘要对不上的三个用例，QEMU 上 ✓，§6） |
| 选槽、数次数、退回 | 同上，`misc` 里的 `bootloader_control`；6T 的 GPT 属性那一套已有宿主机测试（§3.3） | ABL 真的这样做（§9） | wt-ubootavbqemu（bootloader 那一半做了，2026-12-07）、wt-bootctlslots（系统那一半：照 `misc` 标成功、initramfs 跟着 `androidboot.slot_suffix`；宿主机测试 ✓，2026-12-07，§5）、wt-ubootslotroot（QEMU 的 U-Boot 盘用上了，2026-12-11：系统自己标成功、装进另一个槽，下面的「QEMU 上的参考链」；QEMU 上 ✓） |
| 回滚号存在哪 | QEMU 上存在第二块 pflash 里，替 RPMB；只测「什么时候提」 | `VBRwDeviceState` 底下是不是 RPMB；经 EDL 重写以后还在不在 | wt-ubootavbqemu（做了，2026-12-07：规矩模块的第 7 条，存储记录） |
| fastboot，锁着和解锁着 | U-Boot 的 fastboot 走 UDP（QEMU 的 virtio 网卡）：`flashing lock/unlock`、拒绝的命令、清数据 | ABL 在 USB 上一样 | wt-ubootfastbootqemu（做了，2026-12-07：下面的「QEMU 上的 fastboot」） |
| 「允许 OEM 解锁」 | 设置里的开关写 `frp` 的那一位，QEMU 的磁盘上加一个 `frp` | ABL 读得到 | wt-oemunlocktoggle、wt-oemunlockswitch（开关）；QEMU 的 `frp` 随 wt-ubootavbqemu，QEMU 的 U-Boot 读那一位做了（wt-ubootfastbootqemu）；自测的模拟器另接一块只有 `frp` 的盘（`yocto/qemu-frp.py`，wt-oemunlockqemu） |
| 启动状态到设备认证 | keystored 从 U-Boot 给的命令行取（QEMU） | 经 TEE 取：主线 6.18 有 `qcomtee` 驱动，QTEE 的 keymaster 给不给非安卓的客户用**未核实** | wt-bootstatekeystored：命令行那一半做了（2026-12-07，§7.1，宿主机测试 ✓；QEMU 的 U-Boot 盘上的系统还没查过它报的）；TEE 那一半要板子 |
| 重启进救援 | `kario device reboot recovery` 在 QEMU 上写 `misc`，高通上写 PMIC 的重启原因；initramfs 认 `kario.rescue=1` | ABL 读到 PMIC 的原因 | wt-rescuereason：initramfs 认 `kario.rescue=1` 做了（2026-12-05，宿主机测试 ✓）；QEMU 的 U-Boot 照 `misc` 里的 `boot-recovery` 加 `kario.rescue=1`，有了用例（wt-ubootslotroot 的 `recovery`，2026-12-11，QEMU 上 ✓）；wt-rescuebcb：系统这一边做了（2026-12-12，宿主机测试 ✓）：`bootctl` 的板子上 Shell 先让 `phone-bootctl next-boot recovery` 写 `misc` 的 `boot-recovery`，高通上是内核经 qcom-pon 写的 PMIC 的原因；QEMU 上从系统重启进救援模式 ✓（wt-rescuerebootqemu，2026-12-12：`make yocto-uboot-test` 的 `reboot-recovery`，系统里跑 `phone-dev reboot recovery`）；ABL 那一边是 wti-ablkario 的 |
| 签名 | avbtool 的 `--signing_helper` 经 PKCS#11 签 `vbmeta`、`vbmeta_system`，测试用 SoftHSM；OEM 签名的适配器同样用 SoftHSM | 真的 HSM、Sectools | wt-avbhsmsign、wti-oemsigning |
| 分区表 | 板子文件的 `[partitions]`、新的角色；`sku.py` 核对 Quectel 的 `partition.xml`（测试用自己写的一份） | 真的 `partition.xml`、LUN | wt-refpartitions、wt-partitionxml |
| 动态分区 | 刷机脚本写 `super`；QEMU 上往 `super` 的另一个槽装更新、改大小 | 板子上照样 | wt-superflash |
| 工厂包 | 从构建的部署目录出包，宿主机测试核对每个文件、每一行和 SHA-256 | 产线的工具认它 | wt-factorypkg |
| ABL 编得出来 | 配方 `abl-kario` 加八个补丁（公开的 kario-bsp 的 `meta-kario-qcm6490` 层，§8.8.5 第 2 条；签名在私有的一边）；`make abl-check` 在容器里从 CodeLinaro 的标签编出 `LinuxLoader.efi`（只编，不跑），编以前查打过补丁的源码：要 `dtbo` 的每一处都有 Kario 的条件、只有一个设备树时不挑；bitbake 也编得出来（只取标签那一个提交，不要目标的 C 库和 GCC），产品构建编完再查编进去的是这次构建的 AVB 公钥（kario-bsp 的 `abl_check.py --built`） | 它在模组上起得了主线内核（启动镜像头、没有 `dtbo`、一个设备树）、画面和按键 | wti-ablkario（第一、二步）、wtb-ablpublic（搬进 kario-bsp）、wti-ablkariobuild（bitbake）：`make abl-check` 2026-12-07 过了（clang 19），2026-12-08 在 kario-bsp 里又过了；2026-12-10 bitbake 给一台 QCM6490 的机器编出来了（oe-core 的 clang 22，和容器里编的一样大、Kario 的词都在；只编，不跑） |
| 熔丝、OEM 签的整条链 | — | 全部 | wti-oemsigning、负责人 |

**规矩模块**（`boot/policy/`，2026-12-04；纯 C99，不分配内存，不要 UEFI 或 U-Boot 的头文件，MIT）：调用方把读到的交进来（锁的状态、`frp` 的最后一块、libavb 的结果、槽的标记、`misc`），照回答办。定下的细节：锁着的 fastboot 只认 `getvar` 的 `version`、`version-bootloader`、`version-baseband`、`product`、`serialno`、`secure`、`unlocked`、`current-slot`、`slot-count`、`slot-successful:*`、`slot-unbootable:*`、`slot-retry-count:*`、`has-slot:*`、`kario-shipped`（不认 `all`、分区的大小和类型），加上 `reboot`、`reboot-bootloader`、`flashing get_unlock_ability`、允许时的 `flashing unlock` 和写出厂标记的 `oem kario-ship`（只能写）；解锁着的再认 `getvar:*`、`download`、`flash`、`erase`、`boot`、`continue`、`set_active`、`flashing lock`；别的（厂商的 `oem`、`flashing unlock_critical`……）都拒；锁的状态每变一次先清数据。回滚号只在锁着、libavb 验过、槽标过成功又没标不可启动时提：解锁的手机跑的映像没人验过，它的号不能在机主再上锁以后挡住旧系统（比 `avb_should_update_rollback` 多的这个条件 ABL 有没有，**未核实**）。出厂标记的记录：`misc` 的 4 KiB 处 16 个字节（AOSP 留给厂商的 2-16 KiB 里，2-4 KiB 的 `bootloader_message_ab` 之后：它的 `slot_suffix` 里放着 U-Boot 的 `bootloader_control`），`KRBP`、格式版本 1、标志（第 0 位：已出厂）、保留的零、前 12 个字节的 CRC-32；短的、别的、更新的格式、坏的都读成没出厂。`make bootpolicy-test`（`make test` 和 CI 的 checks 都跑）先跑测试，再拿同样的测试跑一个什么都放行的替身，每条规矩都要有失败的用例；编译器有消毒器的运行库时（CI 的 Ubuntu）带 AddressSanitizer 和 UBSan，Rocky 的构建主机上没有。第 7 条（2026-12-07）：锁的状态和存着的回滚号的记录（`kbp_store_read`、`kbp_store_write`；ABL 存在 `devinfo` 里，经高通的协议；QEMU 的 U-Boot 存在第二块 pflash 里），44 个字节：`KRBS`、格式版本 1、标志（第 0 位：解锁着）、两个零字节、4 个回滚号的位置各 64 位、前 40 个字节的 CRC-32，小端；擦过的闪存、短的、别的、更新的格式、坏的都读成新设备的（锁着、号都是 0），坏的记录从不读成解锁着。QEMU 的 U-Boot 调它了（下一段），ABL 还没有（wti-ablkario），**未上真机**。

**QEMU 上的参考链**（wt-ubootavbqemu 的第一步，2026-12-07；那时的 `make yocto-uboot-test` 在 QEMU 上通过 ✓，2026-12-11 改成槽由 U-Boot 管的那一套 QEMU 上 ✓，2026-12-12 起验链式的那一对，21 个用例 QEMU 上 ✓；**未上真机**）：

- **U-Boot**：oe-core 的 `u-boot` 配方（2026.01，`qemu_arm64_defconfig`），`yocto/kas/uboot-qemu.yml` 设 `PHONE_UBOOT_KARIO = "1"`，`meta-phone` 的 `u-boot_%.bbappend` 才加上 Kario 的东西：`kario_boot` 命令（`recipes-bsp/u-boot/files/kario_boot.c`，MIT）和规矩模块（取自 `boot/policy/`），一个只加 Kconfig 和 Makefile 两行的补丁，配置片段 `kario-boot.cfg`（`CONFIG_LIBAVB`、`CONFIG_ANDROID_AB`、`CONFIG_PARTITION_UUIDS`、`CONFIG_CMD_FLASH`；`bootcmd` 只是 `kario_boot virtio 0; reset`，`CONFIG_BOOTDELAY=-2`：开机时停不下来，环境不从闪存读：锁着的 bootloader 不能经改环境换掉要启动的东西）。Kario 的 AVB 公钥是构建的（`PHONE_OTA_KEYS/avb.pub.pem`，phone-avb 签 vbmeta 用的那把），配置时用 avbtool 的 `extract_public_key` 转成 libavb 的格式、编进去。U-Boot 只在这个测试的构建里有；这个构建的镜像是这块盘的（下面的「槽由 U-Boot 管」），不带这个覆盖的构建（runqemu 那条路和它的 A/B 盘）不变。
- **为什么不用 U-Boot 自己的 `CONFIG_AVB_VERIFY`**：它只认 MMC（`avb init <mmc>`，Kconfig 里 `depends on MMC`，还要 `FASTBOOT`），QEMU 的 virt 机器上的盘是 virtio；它的 AvbOps 没有 OP-TEE 时总说解锁着、回滚号总是 0（U-Boot 的 AVB 文档），锁着时拒绝就测不了。所以 `kario_boot` 直接用 U-Boot 里的 libavb，AvbOps 是自己的：按名字读 GPT 分区（任何块设备）、公钥只认编进去的那把、锁的状态和回滚号取自存储记录。
- **一次开机**（`kario_boot virtio 0`）：读存储记录（第二块 pflash 里 U-Boot 看得到的前一半的最后 256 KiB，`0x05fc0000`：U-Boot 的 CFI 探测把 QEMU virt 的每块 64 MiB 当成 32 MiB，两片交错的 x16 芯片读成一片）和 `misc`（AOSP 的 `bootloader_message`、2 KiB 处的 `bootloader_control`、4 KiB 处 Kario 的出厂标记）；`misc` 的命令是 `boot-recovery` 时加 `kario.rescue=1`、清掉这条命令；用 U-Boot 的 `ab_select_slot` 选槽（AOSP 的规则：优先级高的、还有次数的；没标成功的槽每次开机数一次）；`avb_slot_verify` 验这个槽的 `vbmeta_<槽>`、它链到的 `vbmeta_system_<槽>` 和 `boot_<槽>`（`boot` 的哈希描述，读进固定的地址，启动的就是验过的那份字节）；颜色和动作照 `kbp_boot_state`：锁着、验不过（改过的 `boot`、别的钥匙、低于存着的回滚号）是红色：这个槽照 AOSP 标成不可启动，另一个槽能起就复位（照 ABL 的 `HandleActiveSlotUnbootable`），都不能起就等 30 秒关机；解锁着是橙色、等 10 秒照样起；回滚号照 `kbp_rollback_next` 写回存储记录（锁着、验过、这个槽在这次开机以前就标过成功）；命令行是启动镜像头里的加上 `kbp_cmdline` 的词，和 ABL 的一样：`androidboot.slot_suffix`、`androidboot.verifiedbootstate`、`androidboot.vbmeta.digest`（libavb 的 `avb_slot_verify_data_calculate_vbmeta_digest`）；没有出厂标记时 `kario.factory=1`；不另加 `kario.bootstate`。内核、ramdisk 从头版本 0 的启动镜像里取（6T 的 `phone-abboot` 那种），设备树是 QEMU 给的（虚拟机的硬件由 QEMU 定，手机上的在启动镜像里），`booti` 启动。
- **磁盘**（`yocto/qemu-uboot.py`，测试时用构建的映像做，不是构建的产物）：`boot_a/b`（各 64 MiB）、`vbmeta_a/b`、`vbmeta_system_a/b`、`misc`、`frp`、`super`（`system_a`、`system_b` 两个逻辑分区，都是构建的根槽映像，phone-lpmake）、`state`、`userdata`，GPT；分区表照板子文件的写法写在脚本里，过 `tools/sku.py` 的检查（`[boot] avb = "bootloader"`）。启动镜像里是构建的内核和 phone-initramfs，ramdisk 前面一个小 cpio 放这块盘的 `partitions.conf`（`slots=bootctl`、`avb=bootloader`、`vbmeta=`、`vbmeta_system=`）、根槽的 verity 描述（`/etc/phone/rootfs.verity` 和它的签名，`phone-abboot` 放的地方）和系统钥匙的公钥（`/etc/phone/avb-system.pub.pem`：这个构建不设 `PHONE_AVB_SYSTEM`，系统钥匙是测试时生成的）。每个槽的 `vbmeta`、`vbmeta_system` 是链式的一对，照 `phone-avb.py` 给有 `vbmeta_system` 的板子做的（2026-12-12 起，以前是包含两个描述的一个 `vbmeta`）：`vbmeta` 带 `boot` 的哈希描述和链到 `vbmeta_system` 的描述（位置 1），用构建的 AVB 钥匙（或测试时生成的别的钥匙）签；`vbmeta_system` 带 `system` 的哈希树描述，用系统钥匙签。所以每次开机 U-Boot 验整条链，initramfs 再核对这一对和 U-Boot 给的摘要（§8.8.1）。
- **槽由 U-Boot 管**（wt-ubootslotroot，2026-12-11，QEMU 上 ✓）：`yocto/kas/uboot-qemu.yml` 照这块盘的板子设 `PHONE_SLOT_KEEPER = "bootctl"`、`PHONE_ROOT_SLOTS = "system_a system_b"`、`PHONE_BOOT_SLOTS = "boot_a boot_b"`、`PHONE_SUPER = "super"`（`:forcevariable`：SKU 的覆盖在它之后，写的是 runqemu 的 A/B 盘），initramfs 带 `phone-bootctl`（不带 `phone-sku-partitions`：`partitions.conf` 在启动镜像里）。initramfs 照命令行上的 `androidboot.slot_suffix` 打开 `system<后缀>`，对着这个启动镜像里的描述：U-Boot 起的启动槽和根槽总是同一个。系统里的 RAUC 是 `rauc-bootctl` 和 bootctl 的 `system.conf`（根槽 `/dev/mapper/system_a/b`，启动槽 `boot_a/b`）：起来以后自己标成功（`phone-ota-good` 的 `rauc status mark-good`），装更新写另一个槽的 `boot` 和 `system`、在 `misc` 里让它活动；测试里宿主机不再改 `misc`。`slot-super` 建 dm-linear 时自己建 `/dev/mapper/<名字>`（§7.2：没有它 RAUC 找不到 `super` 里的槽）。
- **还没做的**：这个构建的 RAUC 没有 `vbmeta`、`vbmeta_system` 子槽（wt-avbchained 的子槽只在 `sku.py gen` 写了 `PHONE_VBMETA_SLOTS`、`PHONE_VBMETA_SYSTEM_SLOTS` 的板子上有，`uboot-qemu.yml` 不设），更新包不带那一对：换了 `boot_b` 的更新对不上旧的那一对，所以 `install` 先写好槽 b 的那一对；RAUC 写这两类子槽在 QEMU 上**未验证**；`avb_custom_key` 和黄色（存储记录里还没有机主的钥匙）；画面上的警告（QEMU 上只有串口的字）；救援的键；存储记录不防重放（替 RPMB，只测「什么时候提」）。fastboot 和解锁见下一段。

**QEMU 上的 fastboot**（wt-ubootfastbootqemu，2026-12-07；`make yocto-uboot-test` 的五个用例在 QEMU 上通过 ✓；**未上真机**）：

- **进 fastboot**：`misc` 里 `bootloader_message` 的命令是 `bootonce-bootloader`（AOSP 的 `reboot bootloader` 在没有别处记重启原因的设备上写的）时，`kario_boot` 清掉它、先进 fastboot；fastboot 的 `reboot-bootloader` 写的也是它（U-Boot 的 `fastboot_set_reboot_flag`），系统里的 `kario device reboot bootloader` 经 `phone-bootctl next-boot bootloader` 写的也是（2026-12-12，§8.4，宿主机测试 ✓，QEMU 上**未验证**）。QEMU 上没有按键。`continue` 以后照常启动（重新读 `misc` 和存储记录）。
- **传输**：U-Boot 的 fastboot 走 UDP（`CONFIG_UDP_FUNCTION_FASTBOOT`，virtio 网卡，地址由 DHCP 给，端口 5554）。测试里 QEMU 把它转到宿主机的一个 UDP 端口，`yocto/qemu-uboot.py` 的 `Fastboot` 照 AOSP 的 UDP 协议说话（查询序号、初始化、一个包一条命令、空包读回答，丢了的包照序号重发）：构建机和 kas 的容器里都没有 `fastboot` 程序；`fastboot -s udp:<地址>:<端口>` 说的是同一个协议，没试过。
- **U-Boot 缺的**：2026.01 的 fastboot 没有地方插规矩，没有 `flashing` 命令（也没有 `CONFIG_FASTBOOT_CMD_FLASHING` 这个选项），`flash`、`erase` 只认 MMC、NAND、SPI 闪存（QEMU 的盘是 virtio），`set_active` 只回 OKAY、什么也不改，`getvar current-slot` 总说 a。meta-phone 的补丁 `0002-fastboot-a-board-s-own-commands-and-rules.patch` 只加一个弱符号的钩子 `fastboot_board_command`（每条命令先问它，答了就不再交给 U-Boot）和 `kario_fastboot` 的 Kconfig、Makefile 两行；其余在 Kario 的 `recipes-bsp/u-boot/files/kario_fastboot.c`（MIT）里。
- **规矩**：每条命令先过 `kbp_fastboot`（锁着时只认 §8.8.4 的表后那几条；拒绝的回 FAIL 和模块给的原因，盘和存储记录一个字节不改）。`flashing unlock` 要 `frp` 最后一块最后一个字节的最低位（`kbp_frp_allows_unlock`），然后先清 `userdata`（virtio 的 write-zeroes，整个分区，每次 128 MiB；不支持时写零；盘上有 `metadata` 也清），再把存储记录改成解锁；`flashing lock` 一样先清再锁；清不成锁的状态不变。`flashing get_unlock_ability` 的回答在 OKAY 后面（U-Boot 的 UDP 那一边不发 INFO）。`oem kario-ship` 锁着也认：写 `misc` 里的出厂标记、读回来核对，已经有了就什么也不写，没有清它的命令。`getvar` 的 `unlocked`、`secure`、`kario-shipped`、`current-slot`（`ab_select_slot` 会选的那个，不数次数）、`slot-count`、`slot-successful`、`slot-unbootable`、`slot-retry-count`、`has-slot`，解锁着再有 `partition-size`、`partition-type`。解锁着：`set_active` 照 AOSP 的 boot control 改 `bootloader_control`（这个槽优先级 15、次数 6，别的槽从 15 降到 14，成功位不动）；`flash` 写原样的映像（sparse 的拒绝），`erase` 写零，都是盘上的 GPT 分区；`fastboot boot` 经 `kario_boot` 的启动那一步起下载的头版本 0 的映像，橙色，先等 10 秒，命令行加 `kbp_cmdline` 的词（没有 vbmeta 的摘要）。下载、`continue`、`reboot`、U-Boot 自己有的 `getvar` 照旧由 U-Boot 做。
- **测试**：`make yocto-uboot-test` 的五个用例 `fb-locked`、`fb-unlock`、`fb-lock`、`fb-ship`、`fb-boot`（§6）；拿规矩模块的什么都放行的替身构建的 U-Boot（`yocto/kas/uboot-qemu-stub.yml`）上五个都不过。
- **还没做的**：解锁时在手机上按键确认（ABL 的解锁菜单；QEMU 没有键）；USB 上的 fastboot（6T 的 U-Boot，wt-uboot6t）；sparse 映像；这块盘 2026-12-11 起走 bootloader 管槽的路，清过的 `userdata` 由 `slot-abl` 的 `data_ready` 重做 ext4，解锁、上锁以后系统的 `/var/lib` 应当照常可写（fastboot 的用例不起到系统，QEMU 上没查过）；锁的状态和存储记录一样不防重放。

#### 8.8.5 负责人要定的

每一项几个选择，第一个是推荐的：

1. **bootloader**：(a) Kario 编的 ABL（§8.8.2 的 A）；(b) 开放的启动固件（D），等它支持 QCM6490 和基带；(c) U-Boot 换掉 ABL（C）。推荐 (a)，(b) 到第二代板子再看。**负责人定了（2026-12-03）：(a)**，产品上是我们改的高通 ABL；QEMU 和 6T 上用 U-Boot，做测试和演示。
2. **ABL 的补丁和配方放哪**：(a) 公开的 kario-bsp（`meta-kario-qcm6490` 层里一个 ABL 的配方；源码从 CodeLinaro 按标签取，补丁是 BSD-3-Clause 的），私有的只有签名和模组厂改过的源码（要是有）；(b) 私有的 `kario-bsp-qcom-private`（wti-ablkario 原来写的）。推荐 (a)：参考机是开放的，解锁和验证的规矩谁都该看得到，要保密的是钥匙，不是代码；商务机（67）用同一个配方、自己的钥匙。**负责人定了（2026-12-07）：(a)**：配方 `abl-kario`、八个补丁、`python2-native` 和构建、检查的脚本在 kario-bsp 新的 `meta-kario-qcm6490` 层里（wtb-ablpublic）；私有仓库里只留签名（那里今天一样也没有：配方出没签的 `abl-unsigned.elf`，由 `kario-oemsign` 签）和模组厂改过的源码（今天没有）。同一天还定了：锁状态一变，Kario 的 ABL 擦 `userdata`（有 `metadata` 也擦），持久区 `state` 留着。
3. **规矩的 C 模块用什么许可**：(a) MIT（和 libavb 一样，BSD 的 ABL、GPL 的 U-Boot 都能收）；(b) Apache-2.0（Kario 的默认；可 U-Boot 整体按 GPL-2.0 发，Apache-2.0 和 GPL-2.0 不兼容）；(c) BSD-3-Clause。推荐 (a)。**负责人定了（2026-12-04）：(a) MIT**，「Copyright The Kario Authors」（`boot/policy/LICENSE`）。
4. **`vbmeta_system` 另用一把钥匙吗**：(a) 另一把 `avb-system`；(b) 和 `vbmeta` 同一把（少管一把，可换它就要重签 ABL）。推荐 (a)。
5. **`super` 多大**：(a) 8 GiB；(b) 6 GiB；(c) 正好两个 2 GiB 的槽加元数据（不能长）。推荐 (a)：64 GB 的模组上是八分之一，换来两个槽各能长到约 4 GiB、以后放得下 `vendor` 或 Virtual A/B 的快照；分区表出厂以后就改不了（§8.5）。
6. **闭源固件放 `vendor_a/b` 吗**：(a) 不放，照旧在根槽的固件包里（§1）；(b) `super` 里再一对 `vendor_a/b`，由 `vbmeta` 链到它自己的 `vbmeta_vendor`（位置 2）：根槽里就没有闭源的东西，能公开发，闭源的经受限的更新包下（[25](25-system-update.md) §9）。推荐先 (a)：一个映像、一对槽；`super` 留够了地方，以后要 (b) 不用改分区表。
7. **模组的熔丝**：(a) 买没烧的，我们的产线照 wti-oemsigning 的清单烧我们的 OEM 公钥哈希；(b) Quectel 照我们的哈希烧；(c) 用 Quectel 的钥匙（那样 ABL 只能由 Quectel 签，每次发 bootloader 都要经他们）。推荐 (a)，要问 Quectel（62（内部文档））。负责人（2026-12-04、12-05）：钥匙是我们自己的（我们的机器和 HSM，ECDSA P-384），不用 Quectel 的，所以不是 (c)；熔丝里烧两个根证书的哈希，一个在用、一个离线备用，丢了或泄露了能换（高通的 MRC），烧以前先演练离线备份；(a) 还是 (b)、SG560D-EM 支不支持两个根证书、熔丝的哈希怎么算，等 Quectel 回答（62（内部文档）§8）。
8. **引导链出厂以后更新吗**：(a) 只更新 ABL：`abl_a/b` 当根槽的又一个子槽，和 `boot` 一起换（XBL 照活动的槽加载 `abl_<槽>`，**未核实**）；(b) 整条（XBL、TZ……）照模组厂的版本一起换；(c) 不更新，只在产线写。推荐 (a)：Kario 的规矩和钥匙在 ABL 里，它的错不能等到下一台手机才修；(b) 要模组厂的防回滚版本的规矩，到时再看。
9. **产线用不用 fastboot 写**：(a) 只用 EDL（firehose）写，锁着的 fastboot 只认写出厂标记那一条；(b) 先解锁、用 fastboot 写、再上锁。推荐 (a)（§8.5 原来**未定**的那一项）。

## 9. 还没做的

- A/B 布局的镜像构建过多次（2026-11-24 起，最近 2026-11-29 的 `trial-ab`），都没开过机，整个**未上真机**；上手机前要查的在 [39](39-oneplus-6t.md) §15。
- 回 OxygenOS（[39](39-oneplus-6t.md) §15.2 的第一步）2026-11-29 没成（报告 011 §3）：`yocto/fajita-flash.sh -y --stock <目录> restore` 写了原厂的 `boot_a/b`、`dtbo_a/b`，擦了 userdata，最后的 `fastboot -w` 报 `mke2fs failed with status 1`、`Cannot generate image for userdata`（platform-tools 里没有 fastboot 用的 `mke2fs`，系统的 `mke2fs` 1.47.0 不支持 `-E android_sparse`）；OxygenOS 一直重启，ABL 的 `slot-retry-count:a` 数到 0，`fastboot boot` 也是 `Load Error`；`fastboot set_active a` 再刷回 Kario 才好。原因的推断和之后 `restore` 的改动（不再用 `fastboot -w`，userdata 写脚本自己做的空 ext4，同一个包的五个镜像写进两个槽，写以前核对）在 [39](39-oneplus-6t.md) §16.18，**未上真机**。这一步在手机上走通以前，A/B 布局不上手机。
- 6T 的 ABL 怎么处理 GPT 属性（7 次、退回、`set_active` 清不清成功标记、换不换 `xbl` 的 LUN）是照高通公开的源码读的，**未核实**。
- `phone-abcopy`（§3.7）：电脑上的测试 ✓，**未上真机**；Linux 下写不写得了 `xbl_b` 所在的 UFS 启动 LUN（写保护）、ABL 换槽时是不是真的换 `xbl` 的 LUN，**未核实**；写以前存一份另一个槽的旧固件、按板子写成对的本机独有分区的名单（现在只有高通的名字），**未实现**。
- 6T 上好的（标过成功的）槽验不过：initramfs 把它标成不可启动、另一个标着成功的槽设成活动（§3.3），宿主机测试 ✓，ABL 是不是真的照这样起另一个**未上真机**（[39](39-oneplus-6t.md) §15.4 第 4 步）；换过去以后 Shell 说一声：宿主机测试 ✓，**未上真机**；另一个槽也没标成功时无处可去，不再一直重启，进救援模式（§8.4，2026-12-03），宿主机测试 ✓，**未上真机**；那里 6T 上装不了更新、存不了日志，只能看日志、清除、重启、关机，要回 fastboot 重刷。
- 动态分区（`super`）：构建、initramfs、RAUC 做了，**未上真机**，`make yocto-super-test` 2026-11-29 在 QEMU 上通过 ✓（RAUC 往 `super` 里的槽装更新：QEMU 的 U-Boot 盘上有了用例，`make yocto-uboot-test` 的 `install`，2026-12-11，QEMU 上 ✓）；刷机脚本写整个 `super`、组留出能长的地方、initramfs 读每个槽自己的那份元数据（2026-12-04，宿主机测试 ✓）；更新不改逻辑分区的大小，工厂包里没有 `super`（§7.2、§8.8.3）。
- 放在 `misc` 里的槽元数据（AOSP 的 `bootloader_control`，展锐和 U-Boot 的板子）：系统那一半做了（2026-12-07，§5，宿主机测试 ✓），QEMU 的 U-Boot 盘用上了（2026-12-11，§8.8.4，QEMU 上 ✓），展锐的板子文件没有，**未上真机**；关掉验证的空 vbmeta：**未实现**（§3.3）。
- 量产的 AVB：bootloader 验 vbmeta（用 Kario 的钥匙锁上）、防重放存储里的回滚号、产品的 AVB 密钥和 HSM 签名、有 vbmeta 分区的板子上 RAUC 的 vbmeta 槽、经 TEE 取认证里的启动状态：**未实现**；vbmeta 的构建、更新包里的 vbmeta 和 initramfs 的检查在 QEMU 上 ✓（2026-11-29，§7.1）；QEMU 的 U-Boot 参考链验链式的那一对、initramfs 核对它给的摘要，QEMU 上 ✓（2026-12-12，§8.8.4）；认证里的启动状态从命令行取（2026-12-07，§7.1），宿主机测试 ✓，**未上真机**。
- 救援模式（§8.4）：第一版在 phone-initramfs 里（2026-11-30），宿主机测试 ✓，QEMU 上 ✓（`make yocto-rescue-test`，2026-11-30），**未上真机**；bootloader 管槽的板子上不能装更新（initramfs 里没有 RAUC 和 `rauc-abl`；6T 还读不了 U 盘和存储卡）、没有状态分区时不计数，从电脑装和交日志**未实现**；重启原因系统这一边做了（2026-12-12，宿主机测试 ✓），从系统重启进救援模式 QEMU 上 ✓（2026-12-12，§8.8.4）；板子文件里的按键、Shell 抄给它的界面语言（都是 2026-12-05）只有宿主机测试，initramfs 认 `kario.rescue=1` 在 QEMU 的 U-Boot 盘上 ✓（2026-12-11，§8.8.4）；中文的字（2026-12-06：救援模式自己的 384 个字形，构建时从目录生成）宿主机测试 ✓，QEMU 上**未验证**，没有状态分区的 6T 上读不到语言、照旧英文。
- 意外关机后数据分区的检查（§8.7）：宿主机测试 ✓、QEMU 的 userdata 布局上测了，**未上真机**；查的时候屏幕上说在查（还不知道 6T 用户的语言），截停的下次开机再查；只读挂上时 Shell 说一次（宿主机测试 ✓）；状态分区不查。
- Virtual A/B：**未实现**，等低端九宫格 SKU 的存储定下来（§7.3）。
- 只读取 `persist` 里的校准、`logdump` 一类的崩溃转储、`modem` 分区里的 MBN：**未实现**。
- 增量包里的启动镜像是整个的，没有按块差分。
- 自己的产品板（§8）：熔丝和 OEM 签名、我们改的 bootloader（AVB 的钥匙、fastboot 和解锁的规矩、出厂标记、救援的开机）、工厂模式的 Diag 通道、传感器校准写 `persist`：都**未实现**；领证书前查启动状态做了（2026-12-07，§8.6，宿主机测试 ✓）；引导链出厂以后怎么更新、OEM 密钥在哪签、返修的路，**未定**；方案商的细节照公开的资料写，**未核实**。
- 三部参考机的整套引导栈（§8.8）：都**未实现**、**未上真机**；负责人要定的九项在 §8.8.5（第 1、2、3 项定了，第 7 项定了一部分）。
- 6T 上的 U-Boot（[39](39-oneplus-6t.md) §5.1）：第一步（ABL 起它、它验 `boot_<槽>`、只 `fastboot boot`）宿主机测试 ✓，**未上真机**；写进 `boot_<槽>`、U-Boot 读按键、USB fastboot、锁着时的退路：**未实现**。

**对应的任务**（2026-12-03；任务在协调者的待办 `.verify/agents/backlog.md` 的第一层；「—」是没有给代理的任务，后面写为什么）：

| 还没做的（§8、§9） | 任务 |
|------|------|
| A/B 布局在 6T 上开机、回 OxygenOS、ABL 怎么处理 GPT 属性 | — 要 6T，测的人照 [39](39-oneplus-6t.md) §15 做 |
| `phone-abcopy`：写以前存一份旧固件、按板子的成对分区名单 | — 等 A/B 布局在 6T 上起来 |
| 好的槽验不过、换过去以后 Shell 说一声 | wt-abfallbacknotice |
| 无处可去时进救援模式 | wt-abnowhere（做了：§3.3，原因 `nowhere`；宿主机测试 ✓，**未上真机**）；`set-active` 失败的那一支：wt-abgptfail（做了：原因 `stuck`；宿主机测试 ✓，**未上真机**） |
| 刷机脚本写 `super`、RAUC 往 `super` 里的槽装、改大小 | wt-superflash（第一步做了：刷机脚本写整个 `super`、组的上限、initramfs 读每个槽的那份；改大小的钩子、工厂包里的 `super` 还没有）；QEMU 上装进 `super` 里另一个槽的测试（wt-ubootslotroot，2026-12-11，QEMU 上 ✓） |
| 展锐放在 `misc` 里的槽元数据（`bootloader_control`） | wt-bootctlslots（第一步做了，2026-12-07：`slots = "bootctl"`、`phone-bootctl`、`rauc-bootctl`、initramfs，宿主机测试 ✓）；QEMU 的 U-Boot 盘用上了：wt-ubootslotroot（2026-12-11，QEMU 上 ✓） |
| 关掉验证的空 vbmeta | — 还没有要它的手机 |
| bootloader 验 vbmeta（QEMU 的参考链） | wt-ubootavbqemu（第一步做了，2026-12-07：U-Boot 的 `kario_boot`，`make yocto-uboot-test` 在 QEMU 上通过 ✓，§8.8.4） |
| 6T 上的 U-Boot：ABL 起它，它验 Kario 的系统 | wt-uboot6t（第一步做了：`make yocto-fajita-uboot`，`fajita-flash.sh uboot-test` 只 `fastboot boot`，[39](39-oneplus-6t.md) §5.1；宿主机测试 ✓，**未上真机**）；写进 `boot_<槽>`、Kario 的内核放哪、6T 上的 vbmeta：第二步，先要机主定 |
| 链式的 `vbmeta_system`、initramfs 核对 bootloader 给的摘要、RAUC 的 `vbmeta` 和 `vbmeta_system` 子槽 | wt-avbchained（第二步做了，2026-12-07：构建链式的那一对、initramfs 的检查、RAUC 的子槽，宿主机测试 ✓，QEMU 上 U-Boot 验链的四个用例加了；2026-12-12 到了 U-Boot 管槽的盘上（wt-avbchainedrebase）：每个槽都是链式的那一对，加了摘要对不上的三个用例（另一个根的描述、U-Boot 起了内核以后换掉的那一对、`fastboot boot` 没有摘要），21 个用例 QEMU 上 ✓；还没做：QEMU 上 RAUC 写这两类子槽；参考机的构建；**未上真机**） |
| 防重放存储里的回滚号 | wt-ubootavbqemu（QEMU 上的替身做了，2026-12-07：第二块 pflash 里的存储记录）；真的要板子（§8.8.4） |
| 产品的 AVB 密钥、HSM 签名 | wt-avbhsmsign；钥匙放哪、谁管：负责人（内部文档 65） |
| 认证里的启动状态、领证书前查启动状态 | wt-bootstatekeystored（做了，2026-12-07：从命令行取，§7.1；领证书前查，§8.6；宿主机测试 ✓）；经 TEE 的要板子 |
| 熔丝和 OEM 签名 | wti-oemsigning |
| 我们改的 bootloader：AVB 的钥匙、fastboot 和解锁的规矩、出厂标记、救援的开机 | wt-bootpolicy（规矩和测试）、wti-ablkario（ABL 的补丁和配方：第一、二步做了，只编过）、wt-ubootfastbootqemu（QEMU 上的 fastboot，做了，2026-12-07，§8.8.4） |
| 设置里「允许 OEM 解锁」 | wt-oemunlocktoggle（第一步做了，2026-12-05：写那一位的 `phone-oemunlock`，只改 `frp` 最后一个字节的最低位，已经是那样就不写，写完读回来核对，没有 `frp` 的板子退出码 3；宿主机测试 ✓）；wt-oemunlockswitch（2026-12-07：设置 › 开发者选项里的开关，PIN 码、防盗锁、恢复出厂设置的规矩见 [31](31-lock-and-biometrics.md) §11.4；单元测试 ✓，**未上真机**）；wt-oemunlockqemu（2026-12-12：自测的模拟器另接一块只有 `frp` 的盘（`yocto/qemu-frp.py`），自测用例「允许 OEM 解锁」（`require-frp`）开关两次、从设置恢复出厂设置后读到不允许，QEMU 上 ✓；救援模式的清除也关掉它，§8.4） |
| `kario.rescue=1`、重启原因、板子文件里救援的按键 | wt-rescuereason（第一步做了，2026-12-05：initramfs 认 `kario.rescue=1`，宿主机测试 ✓）、wt-rescuekeys（板子文件里的按键，2026-12-05，宿主机测试 ✓）、wt-rescuebcb（重启原因的系统这一边，2026-12-12：`bootctl` 的板子上写 `misc` 的 `boot-recovery`，宿主机测试 ✓）；`misc` 里的 `boot-recovery`：QEMU 的 U-Boot 读它有了用例（wt-ubootslotroot 的 `recovery`，QEMU 上 ✓），系统自己写、重启进救援也有了（wt-rescuerebootqemu 的 `reboot-recovery`，2026-12-12，QEMU 上 ✓） |
| 参考机板子文件的分区表、要写的 `vbmeta`、`vbmeta_system` 的角色 | wt-refpartitions（做了，2026-12-04：两个板子文件的 `[partitions]` 和 `[boot] avb`、新的角色、`partitions.conf` 的 `avb=`、`vbmeta=`、`vbmeta_system=`，`PHONE_SUPER_GROUP_SIZE`；宿主机测试 ✓；参考机没有机型、没有镜像） |
| `tools/sku.py` 核对方案商的 `partition.xml` | wt-partitionxml（做了，2026-12-04：`sku.py check --partition-xml`，§8.5；宿主机测试 ✓，用自己写的一份表；真的 `partition.xml` 还没有） |
| 工厂包 | wt-factorypkg（做了，2026-12-04：`tools/factorypkg.py`，§8.5；宿主机测试 ✓，用自己写的表和 ptool 照它写的行；还没从真的构建出过包，`vbmeta_system` 的映像构建会做了，wt-avbchained，2026-12-07）；wt-factorypkgrows（做了，2026-12-05：`--vendor-rows` 带上去掉 Kario 文件名的厂商行，文件名和方案商的重了拒绝；宿主机测试 ✓）；wti-oemvip（2026-12-05，内部：VIP 摘要表） |
| 救援模式的界面语言、中文字体 | wt-rescuelocale（界面语言做了，2026-12-05：Shell 抄到持久区，宿主机测试 ✓）；wt-rescuefont（中文的字做了，2026-12-06：Unifont 的 384 个字形、32×32、构建时从目录生成，宿主机测试 ✓，QEMU **未验证**，§8.4） |
| 救援模式：bootloader 管槽的板子上装更新、没有状态分区时计数 | — 负责人先定 §8.4 的那一条 |
| 救援模式：从电脑装更新、把日志交给电脑 | — 先要 USB 设备口上的链路的设计（[27](27-usb-typec.md)） |
| 意外关机后的检查：屏幕黑着、截停以后不再查、只读时 Shell 不说 | wt-datacheckgaps；wt-datareadonly（做了，2026-12-05：只读时 Shell 在「设置」的名下说一次；宿主机测试 ✓，**未上真机**） |
| 工厂模式的 Diag 通道、传感器校准写 `persist` | — 要板子 |
| 只读取 `persist` 的校准、`logdump`、`modem` 里的 MBN | — 要板子或 6T |
| 增量包里的启动镜像按块差分 | — 排在后面：启动镜像 22 MiB，省得不多 |
| Virtual A/B | — 等低端九宫格的存储定下来（§7.3） |
| 引导链出厂以后怎么更新、OEM 密钥在哪签、返修的路 | — 负责人（§8.8.5；返修的路还没有选择可列） |

## 10. 来源

- [39](39-oneplus-6t.md) §9.1：一台 6T 上读到的 9 个分区名和设备号；§1：ABL 怎么处理命令行里的 `root=`（SHIFT6mq 公开的 ABL 源码）。
- 高通 ABL（SHIFTPHONES/android_bootable_bootloader_edk2）的 `PartitionTableUpdate.c`：A/B 属性的各位、`SetActiveSlot`、`FindBootableSlot`；高通的 boot control HAL（`gpt-utils.h`）。
- AOSP 的文档：A/B 系统更新、动态分区（`super`）、`boot_control` 的 AOSP 实现（`bootloader_control`）、AVB 的 vbmeta 和 `avbtool`、Virtual A/B、`vendor_dlkm` 和 `system_dlkm`。
- AOSP 的 `external/avb`：avbtool、libavb 和它的 README（哈希和哈希树描述、链式分区、回滚号、启动状态的颜色）；各文件的许可写在文件头里（2026-11-26 读的）；构建用的 `avbtool.py` 取自提交 `761178607206f4cb2af79ed9eec52d8cbd814adb`（2026-11-29）。
- AOSP 的 `system/core/fs_mgr/liblp`（`metadata_format.h`、`reader.cpp`、`writer.cpp`、`builder.cpp`、`images.cpp`）和 `fs_mgr_dm_linear.cpp`：元数据的格式、校验和读法，第一阶段 init 怎么建 dm-linear（2026-11-29 读的）；meta-oe 的 lvm2 配方：`dmsetup` 在 `libdevmapper` 包里。
- 6T 认不认自己的 AVB 钥匙（2026-11-29 查的，都是社区的报告，没试）：XDA 论坛的「Re-locking the bootloader on the OnePlus 6t with a self-signed build of LOS」（WhitbyGreg，2020-06，一加 6 和 6T 上试过）；avbroot（GitHub chenxiaolong/avbroot）的 issue #299「Supported devices」（一加 6、6T，用户报告，2025-09 又有人确认）；AOSP 的「Device state」文档（解锁的 bootloader 验不过也启动）。
- linux-msm 的 rmtfs、tqftpserv。
- §8（2026-11-29 读的公开资料，没在板子上核对）：高通 ABL（同上）的 `QcomModulePkg/Library/avb/OEMPublicKey.h`（编进去的 AVB 公钥）、`FastbootCmds.c` 的 `ReadAllowUnlockValue`（允许解锁的那一位在 `frp` 里）；AOSP 的文档：锁着和解锁的设备上 fastboot 的规矩、解锁时清数据、`avb_custom_key`、启动状态、恢复（recovery）、Rescue Party；linux-msm 的 `diag`（`diag-router`，BSD-3-Clause，经 USB FunctionFS 转发 Diag）；GSMA 的 TAC 分配（发号机构，国内是电信终端产业协会 TAF；品牌的所有者申请）。高通的安全启动（PBL、QFPROM 里的 OEM 公钥哈希、Sectools）、EDL 和 firehose、`partition.xml` 和 `ptool.py`、QPST 和 QDART 照公开的说明和厂商资料的摘要写，各处标了**未核实**的到板子上核对。
- §8.8（2026-12-03 读的公开资料，没在板子上核对）：SHIFTphone 8（QCM6490）公开的 ABL（SHIFTPHONES/android_bootable_bootloader_edk2 的 `otter/sos-6.x` 分支）的 `VerifiedBoot.c`（`KeyMasterSetRotAndBootState`、`SetVerifiedBootHash`、`avb_verify_partition_name`、哈希树出错时的几种处理）、`avb_util.c`（`avb_should_update_rollback`）、`DeviceInfo.h`（`rollback_index[32]`、`user_public_key`）、`LinuxLoaderLib.c`（`ReadWriteDeviceInfo` 经 `VBRwDeviceState`）、`LinuxLoader.c`（开机的键、重启原因）、`VerifiedBootMenu.c`（警告等 10 秒、30 秒）；CodeLinaro 的 `clo/la/abl/tianocore/edk2` 的 QCM6490 标签；上游 U-Boot 的文档：高通的板子（`qcm6490_defconfig`，三种装法，fastboot 没有 UFS 后端）、RB3 Gen 2（fastboot 还不支持）、AVB（`AVB_ROOT_KEY_*`，没有 OP-TEE 时锁的状态和防回滚不强制）、`CONFIG_ANDROID_AB` 和 `bcb ab_select`；Linaro 2024-08 讲 QCM6490 上 U-Boot 的那篇（安全启动只有链式加载直截了当）；edk2-platforms 的 `KodiakPkg`（RB3 Gen 2，2025-07：只到 UEFI 的 shell，没有 UFS）；meta-qcom：编好的 ABL、`abl2esp`、PR #1172（开放的启动固件，2026-03-05 合进，BL2 还要高通签）、`trusted-firmware-a-qcom-rb3gen2`、`optee-os-qcom-kodiak`、`u-boot-qcom` 的配方；OP-TEE 的 PR #7721（高通的 PAS 可信应用）；Linux 6.18 的 `drivers/tee/qcomtee`；CalyxOS 在 Fairphone 5 上重新上锁（自己的 AVB 钥匙，黄色）的说明和锁错时的警告。
