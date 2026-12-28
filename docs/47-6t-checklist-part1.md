# 一加 6T：真机待验证清单，第一部分（14.1–14.43）

> 这是 [45](45-6t-checklist.md) 的前一部分：2026-12-19 那份文档的英文版又过了 1 MiB，14.1 到 14.43 这 43 项（中文、英文）搬到这里，小节号不变；别处引的「45 §14.1」到「45 §14.43」现在是「47 §14.N」，14.44 以后照旧在 [45](45-6t-checklist.md) 里，新的一项也加在 45 里。小节号从 14 开始，因为这份清单原是 [39](39-oneplus-6t.md) 的 §14（2026-12-13 搬到 45）。

## 14. 真机待验证清单

> 给连着这台 6T 的电脑上的人或 agent。别的文档里标着 **未上真机**、**依赖硬件**、6T 答得了的事，每项写跑什么、应该看到什么、结果记到哪、不要做什么。先走完 [39](39-oneplus-6t.md) §13 的第 1–9 步（备份），chroot 的项在 [39](39-oneplus-6t.md) §13.4 以后做，整机的项在 [39](39-oneplus-6t.md) §13.5 以后做。报告 006–011 跑过其中一部分（[39](39-oneplus-6t.md) §16），跑过的写在各项里；整个清单没有一次跑完。

### 14.1 先读：怎么跑、记在哪、不要做什么

两条路（[39](39-oneplus-6t.md) §1）：

- **chroot**（[39](39-oneplus-6t.md) §13.4：Nura 的内核、屏、基带和声音）：`K="tools/phone-chroot/kario-phone.sh --sku oneplus-fajita-t9 --image $HOME/kario-images/phone-image-oneplus-fajita.rootfs.ext4.sparse"`，先 `$K push setup`。镜像是这台手机自己的，就是 [39](39-oneplus-6t.md) §6 刷的那个：Shell 的 audiod 照板子的 `[audio]` 设声卡，和整机一样（放音；`$K shell-start` 里还有通话的设置），GPU 的驱动也在（固件是 Nura 的，除非 `--firmware image`，[39](39-oneplus-6t.md) §13.4）；Wi-Fi 归 Nura 的 NetworkManager，设置里的 Wi-Fi 用不了（[24](24-sku-framework.md) §6.2）。
- **整机**（[39](39-oneplus-6t.md) §5、§6：Kario 自己的内核和镜像）：`W="tools/phone-chroot/kario-phone.sh --whole --sku oneplus-fajita-t9"`，先 `$W push setup`（[39](39-oneplus-6t.md) §13.5）；手动就 `ssh root@172.16.42.1`（[39](39-oneplus-6t.md) §7）。屏上的 Shell 是 `phone-display.service`（日志 `journalctl -u phone-display`），渲染器的日志在 `/run/phone/gui.log`，服务各是各的单元（`phone-displayd`、`phone-audiod`、`phone-telephonyd`、`phone-keystored`、`phone-smsd`……）。

两种都用 `$K collect` 或 `$W collect` 把结果取回 `build/phone/oneplus-fajita-t9/results/`，每次一个目录，两种一样：`kit.txt`（走的哪条路、脚本的提交、镜像和镜像是从哪个提交构建的）、`facts.txt`（chroot 里有一节写哪些是 Nura 的）、`selftest.log`、`selftest-junit.xml`、`cts.json`、`pixel-<形态>.log` 和 `-junit.xml`，PNG 在 `pixel/` 里，`times.txt`，设过时钟时有 `clock.txt`；chroot 里还有 `shell.log`，`shell-logs/` 里是各服务和渲染器的日志，`gui.log` 是渲染器的；手机上有问题报告（崩溃、卡住）时 `reports/` 里是它们（[40](40-testing.md) §13）。

只跑自测里的几个用例：`--only` 是用例名的正则表达式，用例名是 `shell/selftest.script` 里 `== ` 开头的行（[13](13-prototype.md) §5 的表）。自测是无头的，总用它自己起的服务和模拟基带（`programs/shellcmd` 的 `privateModem`），不会拨真的号码；基带的项要在交互的 Shell 里手动试（chroot 的 `$K shell-start`，或者整机屏上的 Shell）。整机上不要不带 `--only` 跑整套自测：它的 Wi-Fi、蓝牙、USB 用例是照模拟器写的，在真的射频上会怎样**未验证**（要模拟器的虚拟蓝牙控制器当对端的用例，在手机自己的控制器旁边跳过，写着 `needs bt-peer`，报告 007 上就是这样；自测的 Shell 用模拟基带，不碰手机自己的移动数据，[39](39-oneplus-6t.md) §16.10：报告 007 上两个 VPN 设备用例在移动数据上过了，跑完的路由没有记，**未验证**）。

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

2026-11-24 以前构建的镜像停掉 `phone-display` 时留下渲染器读键盘的进程（[39](39-oneplus-6t.md) §13.5 第 20 步），`start` 以后屏幕黑着、`journalctl -u phone-display` 里是 `Permission denied`：先 `systemctl kill --kill-whom=all --signal=SIGKILL phone-display`（单元停着也行）、`systemctl reset-failed phone-display`，再 `start`。

手机上（整机和 chroot 里都一样）的 `head`、`tail`、`dd`、`od`、`hexdump` 是镜像的 busybox，镜像里没有 coreutils：`head` 只认 `-n N`，给它 `-1`、`-c 4` 只打出 `invalid option`，别的什么也没有；`od` 是精简版，不认 `-A`、`-t`；文件开头的几个字节用 `dd if=<文件> bs=<字节数> count=1 2>/dev/null`，按十六进制看用 `hexdump -n <字节数> -v -e '/1 "%02x "' <文件>`。下面的命令都这样写（`scripts/docs-busybox-check.py` 查着），自己加的命令也照这样。

记结果：

- 在下面每项点名的那一句里，把 **未上真机** 换成结果：`一加 6T 上 ✓（日期，整机或 chroot）`、量到的数，或者 `一加 6T 上 ✗：现象`；别的板子和 QEMU 的状态照留。中文和 `docs/en/` 的英文一起改（`scripts/docs-en-check.py`）。跑了的自测用例，结果另写进 [13](13-prototype.md) §5 那一行（几个人一起改的表，改动要小）。
- 写数和现象，不贴原始日志；不写序列号、IMEI、ICCID、IMSI、手机号、蓝牙和 Wi-Fi 的 MAC 地址（`phone-btaddr` 的地址就是从序列号算的），要提到时写 `<序列号>` 一类的占位。`results/`、日志和 `cts.json`（带这台手机的设备认证签名）放在仓库外或 `build/` 里，不提交。
- 板子文件 `sku/boards/oneplus-fajita.toml` 的 `unverified`：核实了的值从列表里删掉（[24](24-sku-framework.md) §6.3 第 1 项），[24](24-sku-framework.md) §7.4 表里的「待核实」跟着改。
- 量出来的耗时、电流交给机主记进内部的验证基线（[24](24-sku-framework.md) §6.3 末尾），公开的文档里只改它们说过的那几句。

不要做的（每一节另有自己的）：

- 备份（[39](39-oneplus-6t.md) §3.5 或 [39](39-oneplus-6t.md) §9.1）做完、另拷一份以前，不往手机写任何东西，不用 MSM 下载工具（[39](39-oneplus-6t.md) §3.4）。
- 不碰 `persist`、`modem`、`modemst1`、`modemst2`、`fsg`、`fsc`、`oem_dycnvbk`、`oem_stanvbk`：不擦、不刷、不 `dd` 写，Kario 的代码和刷机脚本也不写；只有它们真丢了时，照 [39](39-oneplus-6t.md) §9.1 写回备份。写它们的只有基带自己，经 rmtfs：017b 和以前的镜像里 rmtfs 是只读的（`rmtfs -r`），基带写的只留在内存里，分区一直是 Android 留下的样子；kario-bsp 的 `phone-qcom-rmtfs-writable` 打进以后的镜像（018 起：它在 kario-bsp 的 pin-57fc099 里，kario 2026-12-10 起钉它）里 rmtfs 可写（`rmtfs -P -s`），基带像在 Android 上一样写 `modemst1`、`modemst2`（备份 EFS 时还有 `fsg`、`fsc`，也可能写两个 `oem_*`），存住运营商配置、附着接入点这些设置（机主 2026-12-05 定的：不然每次开机都回到 Android 留下的样子，[45](45-6t-checklist.md) §14.72）。所以第一次刷这样的镜像以前，照 [39](39-oneplus-6t.md) §3.5 新做一份备份，`fajita-flash.sh` 不认这份备份就不刷。
- 不重新上锁 bootloader（[39](39-oneplus-6t.md) §9）。
- 不拨紧急号码（112、110、119、120）来试：真的会接到急救、报警中心。
- SIM 卡的 PIN 最多故意输错一次（错三次要 PUK）。
- 不往基带装 PDC 配置（§14.6「VoLTE」第 8 步另算，先要有 EFS 的备份；激活基带里已有的配置由 `phone-qcom-pdc` 按 SIM 卡做，[39](39-oneplus-6t.md) §11.1）。rmtfs 可写的镜像上装的、激活的都一直留在 EFS 里。
- 不把备份、固件（`CLOSED`，[39](39-oneplus-6t.md) §10）、钥匙、结果放进仓库，装了固件的镜像不给别人。

### 14.2 屏幕、面板和刷新率

- 跑：chroot 的 `facts`（`== drm`、`== dmesg`、`== input`）；整机上 `cat /sys/class/drm/card*-*/modes`、`dmesg | grep -i -e dsi -e dpu`、`journalctl -u phone-displayd | grep 'panel '`；`phone-displayd.service` 加 `PHONE_DISPLAY_TRACE=1`（§14.1 的办法）后翻一翻设置，看 displayd 的每次决定；设置 › 显示与亮度；电源键息屏、亮屏，等它超时调暗、息屏。
- 应该：一个 DSI 连接器，只有 1080x2340 一种模式，60 Hz（6T 的屏规格就是 60 Hz）；displayd 报 `panel …, rates [60]`，一直在 60 Hz；设置里没有「刷新率」一行（屏只有一种刷新率时不显示）。面板驱动 `samsung,s6e3fc2x01`、触摸屏 `syna,rmi4-i2c` 探测到了；状态栏避开刘海、软键避开圆角（`inset = 80`）。息屏时面板和背光关掉，亮屏时先是关屏前的最后一帧；调暗、熄屏、亮屏和换亮度是渐变，不跳。
- 记到：[08](08-display-adaptive-refresh.md) §9 第 2 条和 §7 表「DRM 模式」一行（读真的显卡）；板子文件的 `display.panel`、`display.inset`、`display.touchscreen`；背光渐变：[37](37-motion.md) §3 表里背光那一行、[28](28-battery.md) §1 表「超时没有按键」一行；[39](39-oneplus-6t.md) §8 的「屏幕」一行。
- 不要：拿 6T 验 120 Hz 和切换模式（§14.16）。
- 跑，开机画面（2026-11-26 以后、不带 `boot-log.yml` 构建的镜像，[39](39-oneplus-6t.md) §16.13，**未上真机**）：拍一段从按电源键到 Shell 的开机动画的视频（或用秒表），记下每一段屏幕上是什么、到几秒：引导程序的画面（解锁警告、一加的标志）、显示驱动接手以后（约 6 秒）面板是黑、是冻住的最后一幅还是花屏、Shell 的开机动画出来。应该：从头到尾屏幕上没有字、没有闪动的光标。`journalctl -b -k -o short-monotonic | grep -e 'Console: switching' -e 'fb0:'`：应该有 simplefb 和 msmdrmfb 的 `fb0:`，`Console: switching to colour frame buffer device` 不再出现（`dummy device` 那行还在）；`journalctl -b | grep PHONE-GUI-READY` 的时间和视频里开机动画出来的时间对一下。记到 [39](39-oneplus-6t.md) §16.12。

### 14.3 渲染和动效的耗时（`PHONE_PAINT_TRACE`）

- 跑，屏上：chroot 的 `$K shell-start`（已经带 `PHONE_PAINT_TRACE=1`），或者整机用 §14.1 的 drop-in；用蓝牙键盘照 [13](13-prototype.md) §4.1 的「建议走一遍」走一遍（主菜单、设置首页上下滚动、打开再返回、弹出选项菜单、通讯录），然后 `$K shell-stop`、`$K collect`（整机看 `/run/phone/gui.log`）。渲染器每段动画写一行：每步和转场每步的 50%、95% 分位，每步重画了屏幕的多少，交给面板、等翻页和两帧之间的时间，晚了一个半周期以上的帧（[37](37-motion.md) §5 第 6 条）。
- 跑，无头（按实时显示的画法计时，不上屏）：chroot 里 `on-phone.sh enter PHONE_PAINT_STEPS=/var/lib/kario-results/motion.jsonl /usr/bin/phone-shell --selftest --gui auto --pixel-dir /var/lib/kario-results/pixel-motion --timeout-scale 2`，最后一行是 `PHONE-GUI-MOTION:`。
- 跑，帧文件：开发机上用 `PHONE_PAINT_DUMP=<文件>` 跑像素自测记下帧（[37](37-motion.md) §2.1），拷到手机，`/usr/lib/phone/renderer --bench <文件>` 跑一遍（chroot 里经 `on-phone.sh enter`，文件放在 `/var/lib/kario-results/` 下），`--size 1080x2180@4.5`（6T 画的面积）再跑一遍。
- 应该：目标是转场期间每步的 95% 分位不超过 16.7 ms；[37](37-motion.md) §2 估的是整屏的步 2.5–8.5 ms、部分的步 1–2.5 ms。从 `shell-start` 到 `PHONE-GUI-READY` 的秒数在 `times.txt`。6T 是命令模式的 DSI 面板：翻页完成的事件带不带帧号、出帧是不是按周期，看 `gap` 和晚了的帧。
- 记到：[37](37-motion.md) §2（加一小节「一加 6T」，和开发机、QEMU 的数并列，换掉「估算，未上真机」）、§5 第 1、2、6、9 条和 §6 第 6 步的「未上真机」「依赖硬件」；[08](08-display-adaptive-refresh.md) §6 的「估算，未上真机」；[24](24-sku-framework.md) §6.3 第 3、4 项。
- 不要：这一节设 `PHONE_PAINT_GPU=1`（GPU 见 §14.4；在 GPU 的测试镜像上，[39](39-oneplus-6t.md) §4，这一节要用 drop-in 设 `PHONE_PAINT_GPU=0`，量的才是 CPU 路径）；在手机忙的时候量（chroot 里 Nura 的服务在跑、自测在跑）。

#### 14.3.1 按键到上屏的最后一段 `show`（报告 009 §2.6、§3；**未上真机**）

报告 009 的六次（CPU 和两条 GPU 路，整屏和 480×640）按键 p95 是 72–134 ms，按段的 p95：`shell_read` 0.7、`shell_loop` 14–21、`app` 0、`shell_frame` 16–18、`renderer_read` 1–1.4、`show` 69–117 ms；超过 50 ms 的输入多半最耗时的是 `show`。每次还有 `touch p95: not measured` 和 `play: line 47: no screen com.phone.messages/list in time`。2026-11-29 起：

- `show`（渲染器读到这一帧到它的翻页完成）分成六段，加起来就是 `show`（`paint/src/perf.rs` 的 `SHOW_PARTS`）：`draw` 画这一帧（转场开始时连同留下旧画面）；`compose` 合成转场的一步（CPU），GPU 路径上是到 `eglSwapBuffers` 为止的绘制；`wait` 交出时等上一次翻页（一次只能挂一个）或计时器；`copy` 拷进扫描缓冲（CPU），GPU 路径上是等 GPU 做完上一帧、交换缓冲到拿到前缓冲（2026-11-29 起这三样在 `hand-overs:` 一行里分开，见下）；`submit` 翻页的 ioctl；`flip` 交出以后到翻页完成（等这一次的垂直消隐）。`perf.txt` 每次多三行：`key show p95 by its part`（触摸也一行）、`of those most in show, by its part that took most`、`page flips:`（从 ioctl 返回到完成的 p50/p95/最大、ioctl 本身的 p50/p95/最大、渲染器正等着时事件晚了多久读到、几个带内核的时间、翻页数不数垂直消隐）。JSON 里是 `show_parts`、`slow.show_by` 和 `flips`（[23](23-renderer-protocol.md) §3.1）。
- 报告 009 的镜像（`400be56`）早于「转场中途打断」（[37](37-motion.md) §3、§2.6）：那时转场是阻塞的，转场途中来的帧（和它带的按键）要等转场走完（开发机上那时转场途中按下的键 p95 是 174–215 ms，现在 11–47 ms）；整屏 CPU 上一次转场的第一帧是整屏重画（009 那时 37 ms）加上为转场准备的三张整屏的图（留下的旧画面、压暗的那页、每步的输出，各 9 MB）。现在后者用上一次转场留下的内存（`Renderer::spare`），不再每次新分配：开发机上 `--vblank` 整屏按键的 `compose` p95 从 17.5 降到 9.8、12.3 ms（两次；开始转场的 37 个键的中位数 8.8 → 8.4 ms：新分配的内存多半只在慢的那几次里贵）。一次挂一个翻页时，一个按键的帧最坏要等两次垂直消隐（`wait` 等上一次、`flip` 等这一次，各最多一个周期，60 Hz 时一共 33 ms），这是双缓冲加翻页的代价，帧节奏不变。GPU 路径上交换缓冲（`copy`）会不会等 GPU 画完或等空闲缓冲，要在 6T 上看：2026-11-29 起 GPU 路径每一帧的交出分出 `gpu`（显式等上一帧的 GPU 活，驱动有 `EGL_KHR_fence_sync` 时）、`swap`、`buffer`，两遍都只画变了的地方（[42](42-gpu-rendering.md) §4.4）。还有一处只能在 6T 上查：009 两套镜像 `gui.log` 的 `motion:` 行里（十二次，60 段转场），有 9 段转场里有一帧交给面板花了 160–225 ms（那段的 `frames handed over` 的 p95 就是它，其余各帧 p50 4–8 ms），这一项不含等翻页和计时器的时间，也没有翻页被拒的日志：是翻页的 ioctl 自己卡住了（比如命令模式的 DSI 面板上驱动等上一帧送完：主线 DPU 驱动一次等到 84 ms 超时，两三次就是这么长；**未验证**），还是别的，009 的日志分不出来。那时转场是阻塞的，转场途中来的键都要等它。现在它落在 `submit` 段（ioctl）或 `copy` 段，`page flips:` 一行写 ioctl 的最大值；2026-11-29 起每一帧（不只是按键的）的交出都分段记下，不算等待超过 50 ms 的在 `gui.log` 写一行 `phone-paint: a hand-over took ...`、进 JSON 的 `hand_over.slowest`（带各段和时刻），`perf.txt` 有 `slow hand-over at` 几行（[42](42-gpu-rendering.md) §4.4）。
- 按键的 `shell_loop`、`shell_frame`：`shell_frame` 是 Shell 的帧节拍（`shell/frameloop.go`：上一帧发出不到一个面板周期时等到满一个周期，否则立刻发；周期取整毫秒，6T 的 60 Hz 是 16 ms，2026-12-16 起 120 Hz 的面板是 8 ms，以前不管面板都是 16 ms），空闲以后来的输入不等。开发机上（`--vblank`、`--paced`）92–99% 的按键 `shell_frame` 不到 2 ms，其余最多 16.9 ms（上一帧刚发出），从不超过 18 ms；拖动的每一报（8 ms 一报）等 2–15 ms，是节拍本身。`shell_loop` 在开发机上 p95 0.4–0.9 ms：6T 上的 14–21 ms 不是节拍，是事件来时 Shell 的循环正忙（上一帧的 `Render` 和 `Push` 都在循环上跑），要从 `perf-<路>-<大小>.inputs.jsonl` 看是哪些键（`at`）。
- `touch p95: not measured`：6T 没有键盘，打开通讯录时焦点在搜索框、屏上键盘盖住下半屏，`gate.play` 从 75% 高度起的拖动按在键盘上，键盘不接从别处拖来的手势，什么都没变，没有一个触摸上屏。`line 47`：在新短信里按返回，有屏上键盘时先收起键盘，还在 `com.phone.messages/new`；`wait com.phone.messages/list` 超时，这一次就停在那里（后面的设置、转场途中打断、图库都没放）。现在：联系人先用键把焦点移进列表再拖，返回键按到列表出来（`key esc until com.phone.messages/list`，`paint/src/play.rs`），设置里多一次拖动；开发机上渲染器在带触摸屏的 SKU 上报一块放出来的触摸屏（[39](39-oneplus-6t.md) §8.1 末尾），旧的 `gate.play` 就和 6T 上一样在第 47 行停下、没有触摸，新的放完（开发机上 155 个键、62 个触摸）。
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
- 记到：[39](39-oneplus-6t.md) §16 新的一节（日期、提交、镜像，`perf.txt` 全文）；[42](42-gpu-rendering.md) §10 末尾 6T 的数加一行；`flip` 慢的话写进 §14.2 的面板一行。

### 14.4 GPU

- 步骤在 [39](39-oneplus-6t.md) §8.1（L1：GPU 合成）。测试镜像是用 [39](39-oneplus-6t.md) §4 的 GPU 开关构建的时，[39](39-oneplus-6t.md) §8.1 的各项不用设 `PHONE_PAINT_GPU=1`，先查它表里的第一行；chroot 里套件换上自己的 `sku.json`（[39](39-oneplus-6t.md) §13.4），开关在那里不起作用，要设环境变量。先确认 GPU 起得来：`dmesg | grep -i -E "a630|adreno|sqe"` 里不该有固件加载失败。2026-11-21 那台 6T 上 Nura v26.06 的内核加载 `a630_sqe.fw` 报 -40（ELOOP，符号链接成环）：在这样的底座上 GPU 起不来，[39](39-oneplus-6t.md) §8.1 只能在 Kario 自己的整机镜像上做，或者在 chroot 里用这台手机自己的镜像加 `--firmware image`（[39](39-oneplus-6t.md) §13.4，**未上真机**），或者等 Nura 的固件包修好。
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
- 门槛（[39](39-oneplus-6t.md) §8.1 末尾）：GPU 起得来以后 `$W perf`（chroot 是 `$K perf`），六次的表在 `results/<这次>/perf.txt`；`drawn` 一栏是 `compose`、`raster` 的那几行才是 GPU 的（写着 `cpu` 的是它没起来，`perf-<路>-<大小>.log` 里有原因）。报告 008 上 GPU 没起来；报告 009 上 `compose`、`raster` 都在 Adreno 上画（`gl: FD630`），都不过（[39](39-oneplus-6t.md) §8.1）。
- L2（`PHONE_PAINT_GPU=raster`，[37](37-motion.md) §5 第 10 条）：先在手机上跑渲染器的 L2 测试和 `phone-paint --bench <帧文件>`（freedreno 有没有 framebuffer fetch、GLSL ES 3.00 的着色器编不编得过、GPU 画的和 CPU 是否逐字节相同）；再照 [39](39-oneplus-6t.md) §8.1 上屏，把 `PHONE_PAINT_TRACE`、`PHONE-GUI-MOTION` 和功耗在不设、`=1`、`=raster` 三种下各量一遍。
- 记到：[39](39-oneplus-6t.md) §8.1 的各条和门槛的表（`perf.txt`，[39](39-oneplus-6t.md) §16 新的一节），[37](37-motion.md) §2.4、§2.5，[42](42-gpu-rendering.md) §7、§4.3（翻页被拒的原因）、§10 的表。都过了以后照 [39](39-oneplus-6t.md) §8.1 末尾把板子的 `paint_gpu` 打开。
- 不要：拿 `PHONE_PAINT_GPU=soft` 的结果当 GPU 的（那是 Mesa 的软件实现，只给 QEMU 测这条路用）。

### 14.5 声音：放音、通话路由和 UCM（整机）

- 跑：`aplay -l`；`systemctl status phone-audiod`，`journalctl -u phone-audiod` 里开机后第一次起来时跑了 UCM 的引导序列、设了 `HiFi` + `Speaker`；按键音、铃声、音乐从扬声器出来（`aplay -D plughw:0,2 <wav 文件>`）。然后照 [20](20-audio.md) §10 末尾的清单和第二部手机打一通电话：接通（`Voice Call` + `Earpiece` + `Mic`，听筒）、开免提（`Speaker1`；009 上没声，照 §14.27 查）、静音（去掉 `Mic`）、通话中 `systemctl restart phone-audiod`（接着原来的设置）、挂断（回到 `HiFi`）；每一步 `cat /run/phone/audiod-ucm.json`，`journalctl -u phone-audiod | grep 'call routing'`。
- 应该：设置照 [20](20-audio.md) §10 的表换；对方听得见，静音时听不见，取消静音又听得见；免提有没有回声（主线的 q6voice 没有 ACDB 校准）；引导序列设的音量合不合适；2G、3G 网络自己送的回铃音和本地放的叠不叠。
- 记到：[20](20-audio.md) 开头的状态、§10 的状态行和末尾的清单（每项写结果）、§7 表「真实通话音频」「蓝牙、耳机、听筒 / 扬声器真路由」两行；[11](11-platform-architecture.md) §16 表 AudioFlinger 一行；[12](12-super-app-capabilities.md) 表「音频路由」一行；[39](39-oneplus-6t.md) §8 的「通话」「声音」两行、[39](39-oneplus-6t.md) §11 第一条。静音以后恢复不了，先记下现象（要改的代码见 [20](20-audio.md) §10 末尾）。
- 跑，测试时的音量（两条路一样）：`selftest`、`pixel` 跑之前套件把板子的 `quiet_controls` 调到 `quiet_level`，跑完调回（[24](24-sku-framework.md) §6.2）。6T 写的是 WCD934x 编解码器各 RX 通路的数字增益（`RX0 Digital`–`RX4 Digital`，2026-11-23 测试时手工调的），可扬声器的功放（TFA9894）按 UCM 配置接在 QUAT_MI2S 上，不在这些通路上：先听它们管不管得到扬声器。`$W --only '^音乐：后台播放' selftest` 时听一下，再 `$W --quiet off --only '^音乐：后台播放' selftest` 比一下；`facts.txt` 的 `== sound` 列出声卡的混音控件（`amixer scontrols`）和那五个的当前值。小不了的话，从列表里找扬声器功放的音量控件，`aplay -D plughw:0,2 <wav 文件>` 放着时 `amixer -c 0 sset '<控件>' 15%` 试，管用的名字告诉我（写进板子文件的 `quiet_controls`，从 `unverified` 里删掉 `audio.quiet_controls`）。跑完 `amixer -c 0 sget 'RX0 Digital'` 回到跑之前的值。
- chroot 里先听放音（**未上真机**）：`$K push setup` 之后 `ssh root@172.16.42.1 'chroot /var/lib/kario-chroot/root alsaucm -c hw:0 set _verb HiFi set _enadev Speaker && aplay -D plughw:0,2 <wav 文件>'`（镜像的 alsaucm；QEMU 镜像用 Nura 的，去掉 `chroot …`），扬声器要响，`dmesg` 里没有新的 `no backend DAIs`；再照 §14.1 只跑四个用例 `$K --only '^(音乐：后台播放|聊天示例：语音消息|录音：应用离开|视频：图片里)' selftest`，都要过，`selftest.log` 里打出的 `phone-audiod.log` 没有 `sink` 或 `alsaucm` 的错。整机上用 `$W` 跑同样的四个。记到 [20](20-audio.md) §10 末尾的清单。
- 不要：把 chroot 里用 QEMU 镜像看到的通话路由当成手机的（它没有 alsaucm，audiod 切不了声卡；用这台手机自己的镜像时，chroot 的 `shell-start` 和整机一样切，**未上真机**）；手工 `alsaucm` 改了声卡以后不复原就接着测（重启 audiod 或手机）。

### 14.6 基带：电话、短信、彩信、移动数据

真的基带只在交互的 Shell 里：整机屏上的 Shell，或者 chroot 的 `$K shell-start`（Shell 起的 telephonyd 用 SKU 的 `modemmanager`）。对方用自己的第二部手机。

- 跑：`cat /sys/class/remoteproc/*/state`；整机上 `systemctl status rmtfs tqftpserv phone-qcom-uim ModemManager phone-telephonyd`、`journalctl -u phone-qcom-uim`；`mmcli -L`、`mmcli -m 0`（制式、信号、运营商）。然后：
  - 电话：拨出、接听、挂断；保持了再拨第二路、来回切换（[19](19-core-apps.md) §5.4）；通话中按数字给运营商客服的语音菜单发 DTMF；通话转到后台再回来；通话中息屏上锁、按通话键回到通话（[31](31-lock-and-biometrics.md) §2.2）。
  - 呼叫等待（网络的业务，[04](04-ui-language-telephonyd.md)「呼叫等待」；在设置里开关，[19](19-core-apps.md) §5.4；**未上真机**）：要第二部和第三部手机。命令面板「设置 · 呼叫等待」打开移动网络页：这一行先写「正在询问网络…」，然后是「开」（或「关」），记下用了几秒；这一行说了原因的话（比如网络没答复），记下它和 `journalctl -b -u phone-display | grep 'call waiting'` 里网络的原话。按 OK 关掉：等到写着「关」和「通话中来电的人听到忙音」，`journalctl -u phone-telephonyd` 有一行 `call waiting off`；返回、再打开这一页，还是「关」（问的是网络）。第二部手机打进来、接通，通话中第三部手机打这个号码：第三部应该听到忙音（或运营商的「正在通话中」），6T 不响、不出来电界面，`journalctl -u phone-telephonyd` 里没有新的 `call c… in: incoming`。挂断后在设置里按 OK 打开（日志 `call waiting on`），再试一次：第二路照常响、能接（[19](19-core-apps.md) §5.4）。再开着飞行模式打开这一页：写着「飞行模式已打开，关闭后才能设置呼叫等待」；关掉飞行模式，这一行自己再问（可能先说「没有网络，等手机有信号后再试」，移动数据连上后变成「开」）。设置说的和网络对不上时用 `mmcli -m any --voice-query-call-waiting` 对照（它走的就是 telephonyd 调的那两个方法，答 `call waiting service is enabled` 或 `disabled`）。在 LTE（VoLTE）上做一遍，有机会在只有 2G 的地方（`mmcli -m any` 的制式是 `gsm`）再做一遍：VoLTE 上有的网络要手机自己拒第二路、或要经 Ut（XCAP）设，那样设置会提示「网络没有更改呼叫等待」、或关了第三部照样打得进来，记下日志里的原话和第三部听到的。最后让它开着。
  - 短信：收、发、超过 70 个汉字的长短信、送达回执；smsd 存好以后基带里的那条删了（`mmcli -m 0 --messaging-list-sms`，[32](32-messaging.md) §3；`journalctl -b -u phone-telephonyd | grep ' sms '` 每条一行 `received`、一行 `deleted from the modem`）。收不到时跑 `phone-sms-diag`（[45](45-6t-checklist.md) §14.66）。
  - 彩信（**MVP**）：开着移动数据，给第二部手机发一张图、收一张（[32](32-messaging.md) §11）。三家运营商的彩信都在单独的接入点上（cmwap、3gwap、ctwap）：收发时 `mmcli -m 0 --list-bearers` 多一条承载（`mmcli -b <n>` 的 APN 是 cmwap、APN 类型是 mms，网卡和上网的不同），`ip rule` 有 `29999: from <它的地址> lookup 2049`，`ip route show table 2049` 有经它网关的默认路由，`/run/systemd/network/` 里有它网卡的 `10-kario-cell-<网卡>.network`；收发完这条承载断开（最晚三分钟）、文件改成 Unmanaged；连不上时 `journalctl -u phone-telephonyd` 有 `MMS: cannot connect`，smsd 的日志有 `the MMS access point`。
  - LTE 附着接入点：插卡后第一次开机，`journalctl -u phone-telephonyd | grep 'LTE attach APN'` 有一行（中国移动的卡是 cmnet），`mmcli -m 0` 的初始 EPS 承载设置跟着变成它，之后注册在 LTE 上；再开机不再有这一行（基带存着的已经是它）。rmtfs 只读跑的镜像（017b 和以前，`rmtfs -r`，[45](45-6t-checklist.md) §14.70）上基带写的设置重启就没了：每次开机都有这一行，说明开机时存着的和计划的不同，要记下来；rmtfs 可写的镜像（[45](45-6t-checklist.md) §14.72）上只有设的那一次开机有，再开机没有了才对。2026-12-05 以后的镜像上这一行在 `to service: Enable asked` 之前（启用以前设，射频不为它重启，[45](45-6t-checklist.md) §14.70）；在它之后、或者注册上以后又掉了一次，记下那几行。
  - IMS 承载（装了 81voltd 时，[39](39-oneplus-6t.md) §11.1）：`mmcli -m 0 --list-bearers` 里 81voltd 开的承载，`mmcli -b <n>` 看 APN、IP 类型、有没有 APN 类型；在设置里关移动数据，IMS 承载还连着、只有上网的断了，再打开后上网承载回来、IMS 的一直在；状态栏和设置里的移动数据跟着上网承载走。
  - 移动数据：设置里打开，`mmcli -m 0` 的承载，`ip addr`、`networkctl status` 里基带网卡的地址、路由和 DNS（整机上 Shell 经 systemd-networkd 配，[04](04-ui-language-telephonyd.md)）；用的哪个接入点（设置 › 移动网络 › 接入点名称）；下载一个大小已知的文件，看设置 › 流量记的数。chroot 里看 Nura 的 NetworkManager 会不会也去连基带的承载（[24](24-sku-framework.md) §6.2：两边会不会抢**未核实**）。
  - 自测不碰手机自己的移动数据（整机，[39](39-oneplus-6t.md) §16.10，**未上真机**）：开着移动数据跑 `$W --only '^VPN.*（设备）' selftest`，跑之前、跑的时候（另开一个 SSH）、跑完各 `ip route show default` 一次，都有经 `qmapmux0.0` 的默认路由，`networkctl status qmapmux0.0` 是 `configured`；三个用例都过（没有 Wi-Fi、也没开移动数据时后两个跳过，写着 `needs direct-route`）；跑完 `ip link show kario-vpn` 报没有这个设备，`ip rule` 里没有 30000、30001 两条。结果记到 [39](39-oneplus-6t.md) §16.10 那两条。
  - SIM 卡锁：开了 PIN 的卡，在 Shell 的 PIN 界面输对一次。
  - 时间：关着 Wi-Fi 开机，时间是不是跟着网络（NITZ，[19](19-core-apps.md) §2）；跟上以后 Shell 的日志（`grep rtc: /run/phone/shell.log`）有一行 `offset … kept (network)`（§14.10）。
  - 定位（板子的 `gnss`）：`mmcli -m 0 --location-status`；`mmcli -m 0 --location-enable-gps-nmea` 以后在室外等一会儿，`mmcli -m 0 --location-get` 有没有位置。引擎的锁、户外的首次定位时间、网络定位和天气按名字选城市见 §14.30。
- 应该：`phone-qcom-uim` 打开了 SIM 卡的会话，或者说它本来就开着；`mmcli -L` 有一个调制解调器；每项通还是不通。中国的运营商没有 VoLTE 时要有 2G、3G 的语音网才打得了电话（[39](39-oneplus-6t.md) §2、§11.1）：记下哪家、什么制式。附着接入点只设一次；关移动数据时 IMS 承载不断；彩信承载只在收发时连着。
- 记到：[04](04-ui-language-telephonyd.md) 的状态行、「真机」一条和各条的「未上真机」（「彩信承载」「别的程序开的承载」「LTE 初始附着的接入点」「呼叫等待」四条也在内）；[39](39-oneplus-6t.md) §11.1；[32](32-messaging.md) 的状态行、§1 表、§10 表「设备自测」一行、§11；[19](19-core-apps.md) §1 表电话、短信两行和 §5；[11](11-platform-architecture.md) §16 表短信、彩信、移动数据、流量几行；[12](12-super-app-capabilities.md) 表「短信验证码自动填充」一行（真的收到验证码短信时）；板子文件的 `gnss`；[39](39-oneplus-6t.md) §8 的调制解调器、SIM、短信、数据、通话几行。
- 不要：拨紧急号码；故意输错 PIN 超过一次；改 APN 以后不恢复默认；试小区广播和数据漫游（§14.16）；手工用 `mmcli --3gpp-set-initial-eps-bearer-settings` 改附着接入点（和 telephonyd 设的打架，每次都让射频重启）。

#### VoLTE：联通、电信的卡和第二部手机（整机）

[39](39-oneplus-6t.md) §11.1 写的在手机上只看过中国移动的卡（IMS 注册上了，`phone-qcom-pdc` 什么也没做，[39](39-oneplus-6t.md) §11.1），这里是联通、电信的卡上核对的步骤。要：整机镜像（[39](39-oneplus-6t.md) §13.5，2026-11-25 以后构建的，里面有 81voltd），[39](39-oneplus-6t.md) §3.5 的备份另拷了一份，一张联通或电信的卡（先在第二部手机上看它打电话时有 VoLTE 或 HD 的标志，没有就先找运营商开通），第二部手机当对方，蓝牙键盘。命令都在 USB 控制台的 SSH 里跑（`ssh root@172.16.42.1`，[39](39-oneplus-6t.md) §7）。只读的命令（列配置、读状态）随时可以跑；会改基带的（激活、装配置）先停 ModemManager 和 telephonyd，照第 7、8 步做。

1. 镜像里有它们：`systemctl status 81voltd phone-qcom-pdc --no-pager`。应该：`81voltd` 是 `active (running)`，`phone-qcom-pdc` 是 `status=0/SUCCESS` 退出（什么也没做时也是 0，看第 3 步）；`ls /usr/bin/81voltd /usr/libexec/phone-qcom/pdc-select /usr/share/phone-qcom/pdc-carriers` 三个都在。
2. 基带里有哪些配置（只读）：`qmicli -d qrtr://0 --pdc-list-configs=software`、`qmicli -d qrtr://0 --pdc-list-configs=platform`；`qmicli -d qrtr://0 --nas-get-home-network`（联通 MCC `460`、MNC `1`，电信 `460`、`11`）。把每个配置的 Description、Status、Version 抄下来（ID 不用）：有没有名字里带 `CU`、`Unicom`、`CT`、`Telecom` 的，叫什么。
3. `pdc-select` 做了什么：`journalctl -b -u phone-qcom-pdc --no-pager`、`cat /var/lib/phone-qcom/pdc-*`。应该是三种之一：`… is Active already`（`kept`）；`activating …`，接着 `… is active`、`uim-select: …`（`activated`，基带重启过一次：`dmesg | grep -i remoteproc` 里有 mpss 停下又起来，`mmcli -m any` 里 SIM 卡和注册都在）；`holds no configuration for MCC 460 MNC …`（基带里没有这家的：做第 7 步试别的，或第 8 步装）。报告 008、009 上是第四种：`the modem reports no home network of a SIM on qrtr://0: nothing to do`（读不到归属网络，[39](39-oneplus-6t.md) §11.1），那样直接做第 7 步。挑中的名字和第 2 步的列表对不对，要是挑错了（比如该挑的名字里没有表里的词），记下名字，改 `pdc-carriers` 的词。
4. 注册上 IMS：`mmcli -m any` 的制式是 `lte`、已注册；IMS 注册照 §14.21 第 2 步问（先绑定），应该是 `Status: 'registered'`、`Technology: 'wwan'`；服务同样先绑定，再 `qmicli -p -d qrtr://0 --client-cid=<数> --imsa-get-ims-services-status`，Voice service 是 `available`。`journalctl -b -u 81voltd --no-pager | grep -i -e 'start connection' -e bearer` 有一行 `Req: Start connection, … apn: ims`（记下 APN、IPv4 还是 IPv6）、没有 `Failed to create bearer`。`mmcli -m any --list-bearers`：上网的一条，加 81voltd 开的一条；`mmcli -b <它的号>` 记下 APN、IP 类型、有没有 APN 类型（`apn-type`）、配置号（`profile-id`）、`connected: yes`、网卡。一分钟还没注册上就记下 `--imsa-get-ims-registration-status` 和 81voltd 的日志，做第 7 步。
5. 打电话（Shell 的电话应用，上面「电话」那一项照做一遍）：拨第二部手机，响铃、接通、两边都听得见（听筒）、免提、静音、保持再恢复、挂断；第二部手机打过来，接听、对方挂断；拨 10010（联通）或 10000（电信）的语音菜单按数字（按键音）。通话时 `mmcli -m any --voice-list-calls`、`mmcli -o <号>` 的状态是 `active`，`cat /run/phone/audiod-ucm.json` 是 `Voice Call`，`journalctl -u q6voiced -b --no-pager` 打开了语音 PCM。联通、电信只有 4G 时能打通就是 VoLTE；第 4 步的注册状态是旁证。每项记通不通、声音怎样（有没有断续、回声）。
6. 和移动数据、飞行模式一起：设置里关掉移动数据，`mmcli -m any --list-bearers` 里 81voltd 的承载还连着，IMS 还是 `registered`，再打一个电话能通；打开移动数据，上网回来。开关一次飞行模式：关的时候承载都断，开了以后 81voltd 的日志里又有一行 `Start connection`，一分钟内 IMS 重新注册，电话又能打。重启手机：`journalctl -b -u phone-qcom-pdc` 是 `dealt with at an earlier boot`，IMS 照样注册上；`--pdc-list-configs=software` 里 Active 的还是重启以前那个（rmtfs 可写的镜像上；只读的镜像上基带回到 Android 留下的那个，[45](45-6t-checklist.md) §14.72）。短信：和第二部手机互发一条（电信的卡只有 4G，看短信是不是经 IMS 走得通），记下结果。
7. 手工试别的配置（第 3 步没挑到、或挑到的注册不上）：`systemctl stop phone-telephonyd ModemManager 81voltd`（telephonyd 也停，免得它经 D-Bus 又把 ModemManager 叫起来；这中间不跑 `mmcli`），从第 2 步的列表里挑一个（另一个中国运营商的 VoLTE 配置、`Volte_OEM_Lab`：社区记录里一张德国的卡用它通了、`ROW_Commercial`），`qmicli -d qrtr://0 --pdc-activate-config=software,<ID>`；等半分钟，`qmicli -d qrtr://0 --pdc-list-configs=software` 直到它是 `Active`；`/usr/libexec/phone-qcom/uim-select qrtr://0`；`systemctl start ModemManager 81voltd phone-telephonyd`，回到第 4 步。每试一个记下名字和结果。`pdc-select` 不会在下次开机换回去（有 `/var/lib/phone-qcom/pdc-<MCC>-<MNC>` 时它不动；没有时它只会激活名字里有这家的词的那个）；rmtfs 只读的镜像上基带自己会回到 Android 留下的那个（[45](45-6t-checklist.md) §14.72）。回到原来的：照样激活第 2 步记下的那个 Active 的。
8. 装配置文件（写基带的持久存储，只在第 7 步都不行、[39](39-oneplus-6t.md) §3.5 的备份另拷了一份以后做）：在电脑上用 payload-dumper 一类的工具从 OxygenOS 11.1.2.2 完整包的 `payload.bin` 解出 `modem.img`（就是 `modem` 分区，vfat），`mount -o loop,ro`，找 `image/modem_pr/mcfg/configs/mcfg_sw/generic/china/cu/…` 或 `…/ct/…` 下的 `mcfg_sw.mbn`（`commerci`、`openmkt` 目录下的），拷到手机的 `/tmp`；手机上照第 7 步停掉三个服务，`qmicli -d qrtr://0 --pdc-load-config=/tmp/mcfg_sw.mbn`，`--pdc-list-configs=software` 里多了一个（Inactive），照第 7 步激活它。只装一个、记下装了哪个文件（目录名和 SHA-256）；装坏了照 [39](39-oneplus-6t.md) §9.1 用备份写回 `modemst1`、`modemst2`、`fsg`、`fsc`、`oem_dycnvbk`、`oem_stanvbk`。
- 记到：[39](39-oneplus-6t.md) §11.1 表的「运营商配置」「IMS 数据」两行和后面各段的「未上真机」（基带里有哪些配置、叫什么、`pdc-select` 挑没挑对、激活以后基带重启了多久；81voltd 开的承载的属性；通话、短信、紧急数据连接怎么走），`pdc-carriers` 的词（名字对不上时），板子文件的 `unverified` 里删掉 `ims`（通了以后）；[04](04-ui-language-telephonyd.md)「VoLTE」一条；[11](11-platform-architecture.md) §16 表 IMS 一行。
- 不要：拨紧急号码试紧急呼叫经 IMS；不停 ModemManager 就激活、装配置；一次装好几个配置文件；删基带里的配置（`--pdc-delete-config`）。

### 14.7 Wi-Fi、蓝牙、热点（整机）

- 第一个蓝牙键盘：Kario 的设置要键盘才走得到，手机自己只有电源键和音量键（§14.11）。镜像里**没有** `bluetoothctl`：bluez5 的 bbappend 去掉了 readline（GPLv3），它就不编（2026-11-28 构建的 6T 镜像的包列表里有 `bluez5`、`bluez5-noinst-tools`，没有 readline；这是照配方和包列表说的，手机上没有 `command -v` 过）。所以用触摸屏进设置 › 蓝牙配对（触摸屏上了真机，§14.17；用它配对蓝牙键盘**未上真机**）；要在键盘上打配对码的键盘：2026-11-28 起 BlueZ 让 Shell 显示要打的码（`DisplayPasskey`、`DisplayPinCode`）时它显示出来，要它给 PIN 或配对码时它也回答（`shell/btpasskey.go`、`shell/radio_bluez.go`），**未上真机**。配不上就记下来（[41](41-design-gaps.md) §6），要键盘的项改在 chroot 里做（在 Nura 里用它的 `bluetoothctl` 配对，[39](39-oneplus-6t.md) §13.4 第 12 步）。
- Wi-Fi：设置 › Wi-Fi 连一个 WPA2 的网络（`ip link` 里有 `wlan0`；报告 009 上 2.4 GHz、5 GHz 都连上了，5 GHz 上 Shell 误报「密码不对」，§14.25）；再连一部安卓手机的热点，设置里应该写「按流量计费：手机热点」（DHCP 带的 `ANDROID_METERED`）。2.4 GHz、5 GHz 和输错密码照 §14.25。
- 热点：设置 › 个人热点打开，电脑或另一部手机连上，经移动数据上网，「已连接的设备」里有它。
- 蓝牙：`systemctl status phone-qcom-btaddr` 是成功退出的，`journalctl -b -u phone-qcom-btaddr` 最后一行是 `hci0 has <地址>`（控制器还在设时前面先有一行 `is not set up yet; waiting`；地址不要抄进文档），`busctl tree org.bluez` 里有 `/org/bluez/hci0`，设置 › 蓝牙打得开；`$W --only '^(飞行模式|蓝牙搜索跟着页面)' selftest` 两个都过，要虚拟对端的四个蓝牙用例跳过、写着 `needs bt-peer: the phone's adapter hci0 is a controller of its own`（报告 007 的完整自测里是这样：两个都过，三个写着 `needs bt-peer`，「Wi-Fi 和蓝牙」先因为 `needs wifi-ap` 跳过，[39](39-oneplus-6t.md) §16.10）；配对一部真的安卓手机，给它发文件，它读通讯录以前先问（[13](13-prototype.md) §5「蓝牙传文件和电话本」）；可选：设置 › 我的设备 › 从旧手机迁移的「经蓝牙迁移」读那部安卓手机（[36](36-device-switch.md) §8）。
- 蓝牙耳机（第 019b 轮起的镜像，**未上真机**）：设置 › 蓝牙配对一副耳机，在「音乐」里放：声音在耳机里，提示条和「音频输出」写着它的名字；来电时铃声在扬声器和耳机里一起响，通话在听筒里；关掉耳机，音乐暂停，再放从扬声器出。照 [45](45-6t-checklist.md) §14.146 做、记。
- 记到：[11](11-platform-architecture.md) §16 表 Wi-Fi、计费网络、热点和蓝牙（OBEX）几行；[25](25-system-update.md) §4 和 §6.1 的「问 DHCP 服务器未上真机」；[19](19-core-apps.md) §1 表设置一行里热点那一段；[36](36-device-switch.md) 的状态行和 §8；[39](39-oneplus-6t.md) §8 的 Wi-Fi、蓝牙两行。
- 不要：不带 `--only` 在整机上跑整套自测（§14.1）。

### 14.8 USB：连接电脑、文件传输、开发者模式（整机）

`phone-bringup` 先占了 USB 控制器，这时 Shell 自己的 USB 不工作（[39](39-oneplus-6t.md) §7），Shell 只在起来时看一次控制器。要试这一节：先连上 Wi-Fi，改用 Wi-Fi 上的 SSH（`ssh root@<手机在 Wi-Fi 上的地址>`），再停掉 USB 控制台、重新起 Shell；`journalctl -u phone-display | grep usb:` 看它拿到了控制器。试完重启，USB 控制台就回来了。

```
systemctl stop phone-bringup-usb
systemctl stop phone-display && systemctl start phone-display
```

- 跑：插上电脑，手机问信不信任；信任后浏览器开 `http://10.71.0.1`，用通知里的密码拷走照片、往「文件」里拷；拔线停止共享（[27](27-usb-typec.md) §3）。设置 › USB 的「USB 用于」从菜单里选「文件传输（MTP）」：Linux 电脑上 `mtp-detect`、文件管理器（gvfs）里有 Photos、Videos、Music、Files（[39](39-oneplus-6t.md) §3.3）。开发者模式打开后，电脑上用这个仓库的 `kario device`（[27](27-usb-typec.md) §4）装应用、看日志、推拉文件、截屏；插着线关掉开发者模式，22 端口当场关上。
- 应该：和 QEMU 上那几个用例一样（[13](13-prototype.md) §5「USB 连接电脑」「USB 文件传输（MTP）」「开发者模式……」）。记下电脑是哪种系统，Windows、macOS 有就各试一次。
- 记到：[27](27-usb-typec.md) 的状态行、§3.3 表「真电脑」一行、§4、§6；[11](11-platform-architecture.md) §16 表 MTP 那一行；[13](13-prototype.md) §5 那几个用例的行。
- 不要：只连着 USB 控制台的时候停 `phone-bringup-usb`（SSH 当场就断了）。

### 14.9 传感器、指纹、振动

- 跑：chroot 的 `facts`（`== iio`、`== input` 里的 `ff`）；整机上 `ls /sys/bus/iio/devices/`、`journalctl -u phone-keystored`；设置 › 显示与亮度 › 自动亮度，设置 › 安全；静音模式下让第二部手机打进来；设置 › 辅助功能 › 按键反馈选「声音与振动」再按键。
- 应该：没有测光照的 IIO 设备（光线和距离传感器在 SLPI 后面，要 hexagonrpcd，GPL-3.0，[39](39-oneplus-6t.md) §10），自动亮度的页面写明是模拟的；keystored 没有指纹传感器（板子不写 `fingerprint`），设置里写「没有指纹传感器」（[31](31-lock-and-biometrics.md) §4.1）；有带力反馈（`FF_RUMBLE`）的输入设备时，来电每 1.5 秒振一次（[20](20-audio.md) §4.1），没有就记下来。
- 记到：[28](28-battery.md) §1 表「自动亮度」一行、[11](11-platform-architecture.md) §16 表环境光那一行；[31](31-lock-and-biometrics.md) §4.1 表「没有可用传感器的机型」一行；[20](20-audio.md) §4.1 的「在真的力反馈设备上振**未上真机**」、[11](11-platform-architecture.md) §16 表振动那一行、[24](24-sku-framework.md) §7.3 表「振动」一行、[39](39-oneplus-6t.md) §11 的马达。
- 不要：为了传感器装 hexagonrpcd（GPL-3.0，进不了镜像）。

### 14.10 电池、充电、挂起和唤醒

- 先（整机）：[39](39-oneplus-6t.md) §8.3 的 `module-check.sh` 打出 PASS。RTC、电量计、充电器编进了内核（[39](39-oneplus-6t.md) §8.3），`lsmod` 里没有它们：开机就该有 `/sys/class/rtc/rtc0`（`hctosys` 是 1）、`/sys/class/power_supply/` 里的 bq27411 和 PMI8998 的充电器；`dmesg | grep -i -e rtc -e bq27 -e smb` 里是它们探测的那几行（2026-11-24 那次整机这两处都是空的，[39](39-oneplus-6t.md) §8.3）。
- 跑：`cat /sys/class/power_supply/*/type`，Battery 那一个的 `status`、`capacity`、`current_now`，USB 那一个的 `usb_type`（chroot 的 `facts` 里也有）；息屏时插上、拔下充电器：屏幕亮起、提示、状态栏的闪电、待机界面的大电池（[28](28-battery.md) §1）；电池充满（`Full`）时也拔插一次：拔下时屏幕不亮，插上时 1 秒内亮（`journalctl -b -u phone-display -o short-precise | grep 'screen on (charger)'`），提示在认出充电器以后出（2026-11-25 以前构建的镜像充满以后拔插都不亮，[39](39-oneplus-6t.md) §16.11）；息屏时让第二部手机发一条短信。
- 跑，插充电器叫醒（整机，[28](28-battery.md) §1）：`$W facts` 的 `== sleep` 一节每个唤醒源一行，`wake-up source c440000.spmi:pmic@2:charger@1000: wakeup=enabled …` 说明充电器能叫醒手机（它的插线中断 `usb-plugin` 在下面一行 `/proc/interrupts` 里）。`systemctl stop phone-bringup-awake`，拔着线等它睡（`sleep: mem until …`，USB 断开），插上充电器：应该几秒内醒来、屏幕亮、出提示；`cat /sys/power/pm_wakeup_irq` 是 `usb-plugin` 那一行开头的号（2026-11-25 是 121），日志有 `sleep: woke after … (irq 121)` 和 `screen on (charger)`。记下插上到亮屏几秒；不醒就是充电器不是唤醒源，记下 facts 那一行。
- Shell 停住时（屏幕亮着，电源键、超时都没反应，SSH 通；2026-11-25 见过一次，[39](39-oneplus-6t.md) §16.11）：先别重启。`journalctl -b -u phone-display -o short-precise | grep -E 'loop:|power key|screen' | tail -30`：2026-11-25 以后构建的镜像，循环 5 秒没转就有一行 `loop: has not turned for …`，写着循环的 goroutine 停在哪些调用、什么状态（`[IO wait]` 等一个文件，`[chan receive]`、`[select]` 等别的 goroutine，`[syscall]` 卡在内核里，`[runnable]` 能跑却轮不到 CPU：行上的主缺页数（2026-12-22 以后构建的镜像）几秒里几十个，就是内存抖动，[17](17-app-sandbox.md) §5.1，记下 `cat /proc/pressure/memory` 和 `grep pgmajfault /proc/vmstat`）；`power key: from the renderer: …` 还在一行行来，说明键到了 Shell、渲染器没事。再照下面「连按电源键」第 4 步抓线程的 `wchan`，加上 `ls -l /proc/$(pidof phone-shell)/fd`（开着的 sysfs 属性就是它正在读的）。然后 `systemctl restart phone-display`，记下恢复没有。比报告 011 的镜像（`bd0a31d`）新的镜像，循环停住 60 秒 systemd 自己重启 Shell（`WatchdogSec=60s`，[40](40-testing.md) §6），所以上面这些要在一分钟里做完；重启前的栈在日志里：`journalctl -b -u phone-display | grep -B2 -A60 'SIGABRT'`，systemd 那行是 `Watchdog timeout`。
- 渲染器卡住时（2026-11-30 加的，**未上真机**，[23](23-renderer-protocol.md) §1）：`kill -STOP $(pidof renderer)`，屏幕停住、按键没反应；25 秒以内 `journalctl -b -u phone-display | grep -E 'has not answered|renderer restarted'` 先有 `renderer: has not answered for 20s; ending it (threads: …)`，再有 `renderer restarted`，屏幕回到停住前的画面，按键照常；Shell 没有重启（`systemctl show phone-display -p NRestarts` 前后一样）。真的卡住时那一行的 `threads:` 写着每个线程的状态和停在内核的哪个函数（`wchan`，例如等 GPU 的栅栏），连同 `gui.log` 一起记下。
- Shell 的看门狗（**未上真机**）：`systemctl show phone-display -p WatchdogUSec -p NRestarts` 是 `1min`。开一个应用，`kill -STOP $(pidof phone-shell)`：约 60 秒后日志有 `phone-display.service: Watchdog timeout`，systemd 发 SIGABRT（连同 SIGCONT），10 秒（`TimeoutAbortSec`）还没退出就 SIGKILL，记下是哪一种（QEMU 上 2026-12-12 是 SIGABRT：日志里 `SIGABRT: abort`，Shell 以 2 退出，`make yocto-shellwatchdog-test`）；Shell 重新起来，那个应用还在跑（`pidof` 不变）、在后台，`NRestarts` 多 1。再在负载下放 5 分钟：`for i in $(seq 8); do taskset -c 0-3 sh -c 'while :; do :; done' & done`，期间开应用、按键，然后 `kill %1 %2 %3 %4 %5 %6 %7 %8`；日志里不该有 `Watchdog timeout`，`loop: has not turned` 的行记下有几行、各多久，前台应用不该弹「没有响应」。别的系统服务的看门狗见 [45](45-6t-checklist.md) §14.116。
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
- 跑，按住电源键不放（整机，[28](28-battery.md) §7；2026-11-25 按住会重启，[39](39-oneplus-6t.md) §16.11；报告 007 上按住不熄屏，约 12 秒后重启，像是 PMIC 的复位；报告里没有下面第 1、3 步的结果）：
  1. 先读 PMIC 的设置（**未验证**：寄存器照 Qualcomm 下游 qpnp-power-on 驱动的表，目录名照主线的 SPMI 命名）：`mount -t debugfs none /sys/kernel/debug`，`ls /sys/kernel/debug/regmap/` 里找 pm8998（pmic@0，主线上叫 `0-00`），`dd if=/sys/kernel/debug/regmap/0-00/registers bs=9 skip=$((0x840)) count=4 2>/dev/null`（每行 9 个字节，只读这四个寄存器）。四行是 PON 的 `KPDPWR_S1_TIMER`（0x840，低 4 位是 0、32、56、80、138、184、272、408、608、904、1352、2048、3072、4480、6720、10256 ms 里的第几个）、`KPDPWR_S2_TIMER`（0x841，低 3 位是 0、10、50、100、250、500、1000、2000 ms 里的第几个）、`KPDPWR_S2_CNTL`（0x842，低 4 位是复位方式：1 热复位、4 关机、7 硬复位）、`KPDPWR_S2_CNTL2`（0x843，最高位是 1 就开着）；按住到复位是 S1 加 S2。
  2. 屏上的 Shell 里按住电源键，别的不按，用秒表记到屏幕灭、重新开机几秒。
  3. 回来以后 `journalctl -b -1 -o short-precise | tail -20`：最后几行是 `phone-paint: power key down`、`power key: from the renderer: long press …`、`power key: long press …: the power menu`，之后没有 `Reached target Reboot`、`systemd-shutdown` 这类行，就是 PMIC 复位（不是 Kario）；有的话记下它前面几行。`grep -o 'androidboot.startupmode=[^ ]*' /proc/cmdline`，和一次 `reboot` 以后的比一比。
  4. 记到：[28](28-battery.md) §7「按住电源键不放会重启」那一条（几秒、S1、S2、复位方式）。
- 跑，挂起（整机）：`systemctl stop phone-bringup-awake`（2026-11-26 以后构建的镜像拔掉 USB 线也行；一夜耗电、来电、短信、闹钟、亮屏耗时照 §14.19）；息屏 30 秒以后 `journalctl -u phone-display | grep sleep:`（`sleep: mem after …`，或者 `sleep: off (…)` 写着为什么不挂起；2026-11-25 以前构建的镜像这几行只在 `/run/phone/shell.log`），`cat /sys/power/suspend_stats/success`；分别用电源键、第二部手机打来的电话和短信、3 分钟以后的闹钟叫醒它（`sleep: woke after … (…)`）；自测 `--only '^挂起'`（`phone-bringup-awake` 没停时它跳过，写着 `needs sleep: the wake lock phone-bringup is held`，[39](39-oneplus-6t.md) §16.10；停了以后要过）。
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
  5. 屏幕没亮：`screen on (key)` 有、`panel: the renderer could not turn it on …`、`phone-paint: panel on in … ms, but …` 或 dmesg 里有 DSI、DPU 的错，是显示在恢复以后起不来（[39](39-oneplus-6t.md) §9.1 的显示链路，不是唤醒）；没有 `sleep: woke after`，就等 15 分钟（Shell 最迟 15 分钟让 RTC 叫醒一次），USB 回来了再照第 3 步取；还不回来就长按电源键重启，`journalctl -b -1 -u phone-display | grep -E 'sleep:|screen'` 和 `wake-loop.txt` 的最后几行（睡着时它不写，醒来又写）告诉我们醒没醒过。
- 跑，关机（整机，[28](28-battery.md) §7）：这块内核的关机走 PSCI 的 `SYSTEM_OFF`，`pm_power_off` 不是空的；上次 `systemctl poweroff` 2 秒后又开机时插着 USB 线，6T 插着充电器时 PMIC 可能自己又开机（ABL 的 `off-mode-charge:1`）。分开试：
  1. 拔着线：`systemd-run --on-active=20 systemctl poweroff`，20 秒内拔掉 USB 线，等两分钟：手机一直关着才算关机成功。按电源键开机以后，`$W facts` 的 `== watchdog and the last boot's end` 一节：上一次启动 journal 的最后几行（`systemd-shutdown[1]: Powering off.`），pstore 里上一次的内核控制台最后一行：`reboot: Power down` 是内核调了 PSCI 关机，`reboot: System halted` 是内核没有关机的办法（那样手机停在原地，不会重启）。
  2. 插着线：同样关机，记下几秒以后又亮、屏幕上是充电的画面还是开机，`journalctl --list-boots` 多了几次启动。2026-11-26 以后构建的镜像应该进关机充电（下一条），不进 Shell。
  3. 记下：拔线、插线各自关没关住，几秒后又开机，pstore 最后一行。
- 跑，关机充电（整机，[28](28-battery.md) §10；2026-11-26 以后构建的镜像。报告 009 上插着线从电源菜单关机，进了充电画面（只有电量），第一次按住不开机、第二次才开，[39](39-oneplus-6t.md) §16.15；下面各步除了写明的，**未上真机**）：
  1. 插着线 `systemctl poweroff`，用秒表记：关机到屏幕重新亮几秒，亮起来时屏幕上是什么（应该：引导程序的画面以后是待机界面式的大电池和百分比、「正在充电，N%」、下面一行充电电流（如「1520 mA」，bq27411 报 `current_now` 才有）、「长按电源键开机」，上面一条状态栏，别的没有，没有 Shell）。
  2. 等它熄屏（应该 5 秒），短按电源键：一按下就亮，松开后亮 5 秒又熄；亮着时短按一下就熄。按住电源键：一按下就亮，提示变成「继续按住，即可开机」，提示上面一条进度条从按下起约 2 秒填满，满了提示「正在开机…」，手机重启进 Shell（按住太久会碰上 PMIC 的复位，§14.10 上面「按住电源键不放」；记下两者谁先到）。2026-11-28 以前构建的镜像要松开或按满 2 秒才亮，没有进度条。
  3. 进 Shell 以后：`journalctl -b -1 -o short-precise | grep -E 'phone-charger|androidboot.mode'`：应该有 `phone-charger-generator: androidboot.mode=charger: booting phone-charger.target`，`phone-charger` 每按一次电源键一行（`power key: pressed`、`power key: held`），最后一行 `reboot`；`journalctl -b -1 -u ModemManager -u phone-display -u iwd -u bluetooth` 是空的（没起过），`journalctl -b -1 -k | grep -e q6v5 -e ath10k` 也是空的（基带、Wi-Fi 没加载）。
  4. 再插着线关机，进了充电画面以后拔线：屏幕写「充电器已拔出，即将关机」，3 秒后关机；等两分钟，手机一直关着。按电源键开机，`journalctl -b -1 | tail`：有 `charger unplugged: powering off in 3s unless it comes back`、`poweroff`，最后是 `Powering off.`。
  5. 充电画面亮着时 USB 控制台在不在（bring-up 镜像的 `phone-bringup-usb` 挂在 sysinit.target 上，应该在；唤醒锁 `phone-bringup-awake` 挂在 multi-user.target 上，不在）：在的话 `cat /run/phone/charger` 是一行 JSON（屏幕、面板、电量、`charging`、`status`、`current_ua`、`sleep`），`systemctl list-units --state=active | grep -c service` 记下数，`cat /sys/class/power_supply/*/current_now` 记下充电电流和 Shell 里同样插着线时比。充电电流（2026-11-26 以后构建的镜像，**未上真机**）：屏幕上那一行的 mA 和 bq27411 的 `current_now`（µA）除以 1000 一样；记下 `current_now` 充电时是正还是负（sysfs 的规定是正；屏幕只写大小）、电脑的 USB 口和原装充电器各多少 mA。
  6. 熄屏挂起（2026-11-26 以后构建的镜像，**未上真机**）：USB 控制台里 `journalctl -b -u phone-charger -o short-precise | grep sleep:`：开头一行 `sleep: mem 5s after the screen goes off; woken by the power key, the RTC every 10m0s and the chargers …`（列着 PMI8998 的充电器；写的是 `sleep: off (…)` 就记下为什么）。熄屏 10 秒以后 USB 控制台跟着手机睡了（断开）。按一下电源键：屏幕亮、USB 回来，`sleep: woke after … (irq …)`，中断号是 `pm8941_pwrkey` 那一行的（§14.10 上面「电源键叫醒」）。再等它睡，拔下充电器：应该几秒内醒来、写「充电器已拔出，即将关机」、3 秒后关机（`journalctl -b -1 -u phone-charger` 里 `sleep: woke after … (irq 121)` 一类、`charger unplugged`）；不醒的话，最迟 10 分钟后 RTC 叫醒它再关机，记下用了多久。插着线放半小时，`cat /run/phone/charger` 的 `sleeps` 大约是 3（每 10 分钟一次 RTC），电量在涨。充到 100% 以后屏幕上写「已充满」时 bq27411 的 `status` 是 `Full`。
  7. 电量太低不开机（可选，要把电池用到 3% 以下，**未上真机**）：Shell 里用到 2% 左右关机（开着 `PHONE_EMPTY_POWEROFF` 时是 Shell 在 bq27411 说 Critical 时有序关机，下面「电量耗尽」，两条可以一起做；没开时用到电池的保护断电），插上线进关机充电：那一行是「正在充电，2%，电量过低，无法开机」；按住电源键 2 秒：不重启，提示「电量到 3% 时开机」；接着充，到 3% 自己重启进 Shell（`journalctl -b -1 -u phone-charger | grep battery`：`battery at 2%: too low to start; starting at 3%`、`battery at 3%: starting`）。记下从 2% 到 3% 用了几分钟、按住前和重启前 bq27411 的 `voltage_now`（USB 控制台里 `cat /sys/class/power_supply/bq27411-0/voltage_now`）、开机途中有没有掉电。
  8. 从电源菜单关机（2026-11-27 以后构建的镜像，报告 008，[39](39-oneplus-6t.md) §16.14；报告 009 上点「关机」、确认以后进了关机充电，下面的日志没有取）：不接键盘，插着线按住电源键打开电源菜单，用手指点「关机」：应该先出「要关机吗？」，点「关机」。手机关掉、又被充电器开起来，进的是关机充电（第 1 步那样），不是 Shell。按住电源键开机进 Shell 以后：`journalctl -b -2 | grep 'phone-shell: power'` 有 `power menu: poweroff tapped; asking again` 和 `power: poweroff`（出的是「要重启吗？」、记的是 `reboot` 就是点到了「重启」：记下手指点在哪一行）；`journalctl -b -1 -k | grep phone-charger-generator` 有 `booting phone-charger.target`；上一次启动的命令行（`journalctl -b -1 -k | grep 'Kernel command line'`）里 `androidboot.mode=charger` 后面还有 `androidboot.mode=normal` 时也照样进了关机充电。
  9. 第一次按住就开机（2026-11-28 以后构建的镜像，报告 009，[39](39-oneplus-6t.md) §16.15，**未上真机**）：插着线关机进充电画面，等它熄屏，再等 10 秒（挂起了，USB 控制台跟着断开）。黑屏时按住电源键不放：屏幕应该在按住的时候就亮，出「继续按住，即可开机」和进度条，第一次按住就开机。用秒表记按下到屏幕亮几秒、按下到「正在开机…」几秒（应该约 2 秒：恢复的时间算在 2 秒里，屏幕亮起来时进度条可能已经走了一截）。屏幕亮了却一直黑、或者要按第二次，都记下来。再插着线关机，等它挂起，按住约 1 秒松开：不开机，提示变回「按住电源键开机」，亮 5 秒后熄；亮着时短按一下：熄屏；再按住 2 秒：开机。进 Shell 以后 `journalctl -b -1 -u phone-charger -o short-precise | grep -E 'power key|panel|sleep:'`：每次按下有一行 `power key: down`；挂起时按的那一下是 `power key: down (N ms before the renderer read it)` 和 phone-paint 的 `power key down (N ms before it was read)`，记下 N（恢复要多久）；按满的那次接着是 `power key: held (2000 ms)` 和 `reboot`；有没有 `panel: on, but …; turning it off and on again`（面板恢复后没起来，关了再开），有的话记下那次屏幕黑了多久。可选，USB 控制台在的时候（亮屏、没挂起）：按住电源键时 `cat /run/phone/charger` 有 `"holding":true`。不插线、关着机按住电源键，用秒表记多久开机（振动或第一屏画面），记三次：这是 6T 本身开机要按多久，和充电画面的 2 秒比（[28](28-battery.md) §10「为什么还是 2 秒」）。
  10. 记到：[28](28-battery.md) §10 的「未上真机」几条（亮屏几秒、熄屏、长按、第一次按住开机和恢复后读到按下晚了几毫秒、拔线关机、充电电流和它的正负、挂起和插拔叫醒、低电量不开机、从电源菜单关机），[39](39-oneplus-6t.md) §8 表「关机、重启」一行。
- 跑，电量耗尽（整机，[28](28-battery.md) §11「电量耗尽」；2026-12-13 以后构建的镜像，第 4 步睡着的手机要 2026-12-14 以后的，它醒来读完就睡要 2026-12-15 以后的，**未上真机**；要把电池用到 2% 左右，放到最后，和上面「关机充电」第 7 步一起做）：
  1. 打开开关（默认关，6T 2026-12-28 的版本以前也不开）：`mkdir -p /run/systemd/system/phone-display.service.d && printf '[Service]\nEnvironment=PHONE_EMPTY_POWEROFF=1\n' > /run/systemd/system/phone-display.service.d/90-empty.conf && systemctl daemon-reload && systemctl restart phone-display`；`systemctl show phone-display -p Environment` 里有 `PHONE_EMPTY_POWEROFF=1`。
  2. 拔掉线（USB 线也拔：接着电脑算接着电源，放电满一分钟才算没接），亮着屏用（视频、相机耗电快）。电量到 5% 时提示「电量低（5%）：请接上充电器」，只一次。
  3. 用到 bq27411 说 `Critical`：屏幕亮起，横幅「电量耗尽」「正在关机」，十几秒内（第二次读隔 5 秒，再等 10 秒）手机关机。用秒表记横幅出来到黑屏几秒。可以先试一次叫停：横幅出来马上插上充电器，横幅收起、不关机；再拔掉，两次读以后横幅又出来，这回让它关。
  4. 睡着的手机（[28](28-battery.md) §11「电量低时的唤醒」；另一次放电，照第 1 步再打开开关，`/run` 每次开机都清空）：亮着屏用到 3%，熄屏放着不碰（不接线；它挂起，推送连着时 30 分钟后进深度待机），让它自己关机：睡着时耗电少，从 3% 到 Critical 可能要几个小时，可以放一夜。开机以后（下一步的样子）：`journalctl -b -1 -u phone-display -u phone-shell -o short-precise | grep -E 'sleep: (mem|freeze) until|sleep: woke after|battery:'`。5% 及以下挂起的那几行后面有 `; the battery at N%: waking at least every 15m0s`（深度待机里推送心跳先到时没有这句），2% 及以下 `…: waking at least every 2m0s`；接着的 `sleep: woke after …` 睡了多久不超过 15 分钟、2 分钟；这样的唤醒读到电池不空，下一行挂起就在 `woke after` 那行之后 2–5 秒（`-o short-precise` 的时间戳相减），后面还有 `; the wake was the battery's and read it not empty`（[28](28-battery.md) §3「为电池醒的唤醒读到不空就睡」；以前隔 10–15 秒，没有这句），中间没有 `battery:` 的行；最后一次醒来读到空，就没有这样的挂起，半分钟内依次有 `battery: empty (…) on two reads 5s apart: …`、`screen on (battery empty)`、`battery: still empty 10s later (…): powering off`、`power: poweroff`。再充到 6% 以上、拔线熄屏睡一会儿：挂起的那几行不带这句。
  5. 插上充电器开机（2% 时关机充电不开机，充到 3% 自己开，上面「关机充电」第 7 步），进 Shell 以后：`journalctl -b -1 -u phone-display | grep -i battery` 依次有 `battery: at 5%: asking for the charger`、`battery: empty (the gauge says Critical at N%) on two reads 5s apart: powering off in 10s unless a charger comes in`、`screen on (battery empty)`（只在屏幕熄着时有）、`battery: still empty 10s later (…): powering off`（叫停过的那次还有 `battery: external power in; not powering off`）；`journalctl -b -1 -u phone-display | grep 'power: poweroff'` 是一行，没有 `refused`；`journalctl -b -1 | tail` 最后是 `systemd-shutdown[1]: Powering off.`：有序关机（断电的话 journal 停在半路，没有这一行）。
  6. 记下：几 % 时说 Critical（那一行的 N）、5% 到 Critical 用了多久、横幅到黑屏几秒、有没有 `battery: one read said empty`；睡着的那次：两次醒来最长隔多久、读完就睡的唤醒每次醒几秒（最长的那次）、最后一次醒来到关机几秒，有没有断电（journal 停在半路）。没开开关时应该只有一行 `battery: empty (…) on two reads 5s apart; not powering off: PHONE_EMPTY_POWEROFF=1 turns that on`，不出横幅，手机用到断电，挂起的那几行也不带 `waking at least every`。
  7. 记到：[28](28-battery.md) §11「电量耗尽」「电量低时的唤醒」和它「没做的」里的「未上真机」几条（Critical 的电量、到断电还剩多久、关机的日志、睡着时醒得勤不勤）。
- 跑，重启和看门狗（整机，[28](28-battery.md) §7）：板子的 `[watchdog]` 让重启时 systemd 把 `qcom_wdt` 设成 30 秒（它最多 32 秒，systemd 默认的 10 分钟它不收）。`reboot`，回来以后 `journalctl -b -1 | grep -iE 'watchdog|systemd-shutdown'`：应该有 `Using hardware watchdog /dev/watchdog0: 'qcom_wdt'` 和 `Watchdog running with a hardware timeout of 30s`，没有 `Failed to set watchdog hardware timeout`；`journalctl --list-boots` 里两次启动之间没有一次只活了几秒的启动。那次多出来的启动在 `fastboot reboot` 以后也有（那时 Linux 和 systemd 都不在跑），所以不会全是看门狗的事：还有的话记下来，再在 `/run/systemd/system.conf.d/90-test.conf` 里写 `[Manager]` 和 `RebootWatchdogSec=off`、`systemctl daemon-reexec` 以后重启一次对比；`fastboot reboot` 也照样数一次。
- 运行时的看门狗（整机，[28](28-battery.md) §7，2026-11-30 加的，**未上真机**）：`systemctl show -p RuntimeWatchdogUSec` 是 `30s`；`journalctl -b | grep -i watchdog` 里有 `Using hardware watchdog /dev/watchdog0: 'qcom_wdt'` 和 `Watchdog running with a hardware timeout of 30s`，没有 `Failed to set watchdog hardware timeout`；`cat /sys/class/watchdog/watchdog0/state /sys/class/watchdog/watchdog0/timeout` 是 `active` 和 `30`（2026-12-04 以后的镜像 `pretimeout` 是 `10`，[45](45-6t-checklist.md) §14.52 第 5 步）。睡着时不复位：拔掉 USB（插着时 `phone-bringup-awake` 不让它睡），熄屏放 10 分钟再按电源键，`journalctl --list-boots` 没多出一次启动，`uptime` 超过 10 分钟，`journalctl -b | grep 'PM: suspend entry'` 有这 10 分钟里的挂起。内核停住时复位（手机会重启）：`cat /proc/sys/kernel/panic` 是 0 时（panic 以后内核不自己重启），`echo 1 > /proc/sys/kernel/sysrq; echo c > /proc/sysrq-trigger`，手机应在约 30 秒里自己重启；不是 0 时这一步测的是 panic 的重启而不是看门狗，记下值、跳过。
- 跑，电源键和保护套归 Shell（整机，[28](28-battery.md) §7）：`busctl get-property org.freedesktop.login1 /org/freedesktop/login1 org.freedesktop.login1.Manager HandlePowerKey HandleLidSwitch` 是 `s "ignore"` 两次；屏上的 Shell 里按一下电源键熄屏，再按一下亮屏，按住长按时间（默认 600 ms）出电源菜单，手机不关机；电源菜单开着时短按一下电源键关掉它、屏幕还亮着，紧接着再按一下熄屏，亮屏后菜单不在了；电源菜单开着不动，等屏幕到时间熄灭，再亮屏时菜单也不在了（[28](28-battery.md) §7；报告 007 上按住约 0.6 秒出菜单，「取消」是第一项、选着，短按只关菜单、屏幕还亮着；其余**未上真机**）；磁铁或磁吸保护套盖上霍尔传感器（`Hall effect sensor`，开关事件，logind 把它当盖子），手机不挂起（`journalctl -u systemd-logind` 里只有 `Lid closed.`，没有挂起）。
- 跑，连按电源键（整机，[28](28-battery.md) §7；2026-11-24 那次 `d4856a3` 上连按几下以后黑屏、没有反应，过一会儿再按，花屏一下又亮了，[39](39-oneplus-6t.md) §16.9）。用这棵树 2026-11-25 以后构建的镜像：Shell 的每一下电源键、屏幕和面板的每次变化、`sleep:` 都进 journal，渲染器写电源键的按下、松开、判断和面板每次开关用了多久；以前的镜像只有 `/run/phone/shell.log`，强制重启就没了。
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

     然后按一下电源键，记下屏幕怎样（亮了、花屏一下再亮、还黑）和过了几秒，再跑一遍第一行，写到 `power-journal-after.txt`。还黑就照 [39](39-oneplus-6t.md) §16.5 的办法手动恢复（`echo 0 > /sys/class/graphics/fb0/blank`），记下哪一步管用。
  5. 看什么：Shell 和渲染器对不对得上（Shell 最后的 `screen on|off`、`panel: on|off`，渲染器最后的 `phone-paint: panel … in … ms`）；面板每次开关用了多久；有没有 `panel: the renderer has not answered in 2s`（渲染器卡在内核里：`power-ps.txt` 里它各个线程的 `wchan` 和内核栈）、`could not turn it on`、`but no page flip completed in 500 ms after the panel came on`（面板没起来）、`a page flip was still on its way`、`drawing in place`、`page flip: …`；dmesg 里同一时刻有没有 `DSI PLL(0) lock failed`、`dpu_encoder_phys_cmd_ctl_start_irq` 超时、`flip_done timed out`；`bl_power` 是 0 还是 4（4：面板驱动没开背光，面板没开成）、`fb0/blank`、连接器的 `dpms` 和 `enabled`。
  6. 记到：[28](28-battery.md) §7 的状态行（「连按电源键……**未上真机**」）；[39](39-oneplus-6t.md) §8 的「屏幕」「按键」两行；量到的面板开关耗时交给机主（§14.1）。
- 跑，时钟（整机，[28](28-battery.md) §6；下面各步**未上真机**）。报告 011 是刷机后的第一次开机：Shell 记 `rtc: read-only, the time kept as an offset from it: none kept yet`，时钟停在镜像的 2026-03-13（下面 15 点的几个时间都是这个错的钟上的）；移动数据 15:35:52 就通了，Wi-Fi 15:38:32 也连上了，`systemd-timesyncd` 却到 15:45:03 USB 控制台的 `dbg0` 有了载波（`Network configuration changed`）才第一次去对时，约 10 秒后对上（`Initial clock synchronization`），Shell 接着记 `rtc: offset … kept (ntp)`。这十分钟里要登录验证码、XTRA、BeaconDB 都因为证书「还没生效」失败。networkd 算不算联网只看要求联网的接口：Wi-Fi 是 `Unmanaged=yes`（meta-phone 的 `05-kario-wlan.network`），Shell 给移动数据写的 `.network` 有 `RequiredForOnline=no`（`shell/cellnet.go`），都不算；`dbg0`（bring-up 的 `10-phone-bringup.network`）没写 `RequiredForOnline`，照默认算，就成了唯一要求联网的接口。所以线没接、`dbg0` 没载波时 networkd 算作没联网，timesyncd 不去对时。这是对着日志和配置推出来的，**未验证**；只有带 bring-up 的镜像（测试、内测）有 `dbg0`，没有它的日常镜像只用移动数据时对不对得上时间也**未验证**。刷机后第一次开机、不接 USB 线、只用 Wi-Fi 或移动数据时看一次（`networkctl status` 的 `Online state`、`journalctl -b -u systemd-timesyncd`），记下多久对上时间：
  1. RTC 一直在走：`cat /sys/class/rtc/rtc0/since_epoch` 和 `date -u +%s` 各记一次；`reboot`，回来再记一次：两边加的秒数一样（差不到 2 秒）。关机（不是重启）放 10 分钟以上再开，再比一次：RTC 关机时也在走。`cat /sys/class/rtc/rtc0/hctosys` 是 1（内核按它设过时钟）。
  2. 偏移文件：先连上 Wi-Fi（或者等 NITZ），`cat /var/lib/slots/rtc-offset.json`：`offset_ms` 约等于 `date +%s%3N` 减 `since_epoch` 乘 1000，`by` 是 `ntp`、`network` 或 `user`；`phone-clock show` 最后一行「RTC 加偏移」离系统时钟不到 1 秒。设置 › 日期和时间关掉自动时间、手动设一个时间，文件的 `by` 变成 `user`，再打开自动时间。
  3. 不联网重启：关掉 Wi-Fi、拔掉 SIM 卡（或飞行模式）重启：`journalctl -b -u phone-clock` 有 `the clock set from rtc0 plus the offset kept: …`，开机后的时间和电脑的差几秒以内（不是 1970，也不是上次关机的时间）；`systemd-analyze critical-chain phone-display.service` 里 phone-clock 在 Shell 之前。
  4. 掉过电的 RTC（可选，放到最后）：电池用到自己关机（不开 `PHONE_EMPTY_POWEROFF`：开着时 Shell 在约 2% 有序关机，电池还有电，RTC 不掉电），再充电开机，RTC 有没有从头数（`since_epoch` 变小）；从头数了的话 `phone-clock` 写着 `started over` 不动时钟，联网后时间又对、偏移重存。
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
     - 可选：关机放一天以上，再不联网开机。记下开机后的时间和电脑差几秒，和 `rtc-offset.json` 的 `at`（偏移上次存的时候），算出每天几秒。应该在 1 秒左右以内；更大是 6T 的 RTC 晶振漂得多，记下来（学出漂移率以后见第 8 步）。
  8. 状态栏的「时间未设置」、学出来的漂移率（2026-12-13 以后构建的镜像，[28](28-battery.md) §6.3，**未上真机**）。
     - 照第 7 步回到刚刷机的样子，不插 SIM 卡、不连 Wi-Fi 开机：状态栏中间写「● 时间未设置」，警示色（深色主题是橙黄，和录音时的「● 麦克风」一样）；`cat /run/phone/clock-unknown` 是一行原因（`no offset kept yet: …`），`phone-clock show` 有 `clock: not known since boot (…)`，`grep 'clock:' /run/phone/shell.log` 有 `clock: not known since boot (…)`。截一张图。连上 Wi-Fi：时间对了以后几秒内那几个字没了，`/run/phone/clock-unknown` 不在了，`shell.log` 有 `clock: known (ntp)`（插着 SIM 卡、运营商发 NITZ 时可能是 `clock: known (network)`）。
     - 第 3 步（不联网重启，偏移对）以后状态栏没有这几个字，`/run/phone/clock-unknown` 不在。
     - 漂移率：自动时间开着、联着网用一天以上（中间不手动设时间），`cat /var/lib/slots/rtc-offset.json` 里有 `ppm`（RTC 漂了 0.5 秒才重存：晶振差 10 ppm 时约 14 小时一次），`phone-clock show` 有 `drift: … ppm`，记下这个数。然后做第 7 步最后一条（关机放一天以上、不联网开机）：`journalctl -b -u phone-clock` 是 `the clock set from rtc0 plus the offset kept and its drift (… ppm): …`，开机后的时间和电脑差的应该在 1 秒以内（读 RTC 不知道在这一秒哪儿的半秒，加学的误差），记下差几秒、关了多久。差得多：取 `rtc-offset.json` 和 `journalctl -b -u phone-clock`。
- 跑，电流（chroot，[24](24-sku-framework.md) §6.3 第 7、8 项）：`$K power-start`，拔掉 USB、息屏一小时以上，`$K power-stop`；开着 Wi-Fi 和飞行模式各一次，Nura 自己待机一次做对照；亮屏电流 `$K power-sample=60`。
- 应该：bq27411 电量计是 Battery 类的第一个；6T 快充用 Dash，不是 USB PD，Kario 只该说「正在充电」（[27](27-usb-typec.md) §1，Dash **未实现**）；6T 没有通知灯，息屏时来短信屏幕亮起（[28](28-battery.md) §2）；`/sys/power/state` 里有 `mem`；电源键、基带的来电和短信（2026-11-26 以后构建的镜像，[39](39-oneplus-6t.md) §16.12）、RTC 都叫得醒它，闹钟照常响。
- 记到：[28](28-battery.md) 的状态行、§1 表「来电、闹钟、插上电源」一行、§2 表「没有灯的板」一行、§5 表「挂起」一行、§6（时钟）、§6.1（刷机后第一次开机的时钟：Wi-Fi、移动数据各几秒）和 §6.2（镜像的日子、时钟慢了的提示、每天漂几秒）、§6.3（时间未设置的提示、漂移率）的状态、§7（电源键、看门狗、关机）的状态、§8 的前两条和最后一条；板子文件的 `rtc.offset`（RTC 关机、重启都在走就删掉）、`watchdog.reboot`（30 秒收下了、没有多出来的启动就删掉）；[41](41-design-gaps.md) §11 的时钟那一条；[27](27-usb-typec.md) §1；[37](37-motion.md) §3 表里充电的电池（「QEMU 上模拟的电池不充电，没看过」）；[39](39-oneplus-6t.md) §8 的「电池」「休眠」两行。
- 不要：挂起时以为 USB 控制台断了就是死机（它跟着手机睡了，按电源键或等它醒）；插着 USB 线量待机电流；拿 `wakeup_count`、`event_count` 是 0 当作电源键没叫醒（第 4 步）。

### 14.11 按键：6T 没有九宫格

- 跑：蓝牙 HID 键盘当九宫格，照 [24](24-sku-framework.md) §7.4 的表逐个按：F1 或 Tab 左软键、F2 右软键、Enter OK、Esc 返回、Backspace 清除、F5 通话、F4 挂断、F3 切换应用、F6 中英、F7 符号、F8 F9 音量、数字和 `*` `#` 是九宫格的键（按住 600 ms 是长按）；手机自己的电源键（短按亮屏、息屏，按住长按时间，默认 600 ms，是电源菜单）、音量键（调音量，通话中在听筒上调通话音量，见下一条；放音乐时按住音量下键连调几格再松开，声音停在提示条最后那一档，不回到之前的哪一档，按住上键也一样，[20](20-audio.md) §4.1，**未上真机**）；chroot 的 `facts` 里 `== input` 有 `pm8941_pwrkey` 和 `Volume keys`。键盘断开再连上以后照样认（[27](27-usb-typec.md) §2）。
- 跑，快按播放 / 暂停（[20](20-audio.md) §4.1，**未上真机**）：音乐应用放着歌，耳机的播放 / 暂停键（USB-C 或蓝牙耳机的；没有就用蓝牙键盘的 F10）很快按两下：音乐停一下又接着放，最后在放；很快按三下：最后停着。每次停手以后，命令面板里那一项和听到的对得上（停着时是「继续播放…」，放着时是「暂停播放…」）。接着 USB-C 或蓝牙耳机时，在命令面板的「音频输出」里很快地接连选两个输出：音乐在后选的那个上出声。音乐应用的「正在播放」页上，焦点在「暂停」按钮时很快按两下 OK（蓝牙键盘的 Enter，或者 p）：音乐停一下又接着放，最后在放，按钮是「暂停」；在应用里按暂停后马上按一下耳机的播放 / 暂停：音乐接着放。在应用里按暂停后马上按音量下键，提示条是「铃声音量 …」；按播放后马上按，是「媒体音量 …」。对不上就记下按了几下、最后听到的，和 `journalctl -b -u phone-display | grep -e 'media pause' -e 'media resume' -e 'audio output'`。
- 跑，通话音量（[20](20-audio.md) §10 的「通话音量」，**未上真机**；整机镜像）：
  1. `journalctl -b -u phone-audiod --no-pager | grep 'call volume'` 是 `call volume: earpiece on "RX0 Digital Volume"; no PlaybackVolume in the profile for speaker (calls there keep its volume)`；是 `none` 或没有这一行就抄下来。
  2. 打电话之前 `amixer -c0 cget name='RX0 Digital Volume' | tail -2`，记下 `: values=` 后面的数（配置的音量）和下一行的 `dBscale`。
  3. 给另一部手机打电话，接通后贴着耳朵：不接键盘时第一下音量键只打开触摸（提示「触摸已打开 10 秒」），之后的才调音量。按音量下键：提示「通话音量 70%」，听筒里对方变轻，`cget` 是 `values=-8`（−84 到 +40 dB 的控件；别的范围把两行抄下来）。一直按下键到「通话音量 10%」（`values=-22`），还听得见；按上键到「通话音量 100%」（`values=0`，0 dB），不破音。记下 100% 比第 2 步时响还是轻。
  4. 开免提：音量键提示「铃声音量」（6T 的 `Speaker1` 没有音量控件），`journalctl -b -u phone-display | grep 'no call volume'` 有一行 `no call volume on the speaker`；`RX0 Digital Volume` 回到第 2 步的数。关掉免提：听筒又是刚才调的音量，`cget` 也是。
  5. 挂断：`RX0 Digital Volume` 回到第 2 步的数。再打一通：接通就是上次调的音量。
  6. VoIP 通话（聊天示例，[20](20-audio.md) §10「VoIP 通话走听筒」）：在和张三的会话里按 F2 视频通话。通话页有画面后，对方模拟的说话声从听筒出来，扬声器不响；这时 `cat /run/phone/audiod-ucm.json` 是 `Voice Call`、`Earpiece`、`Mic`，`in_call` 是 `false`（不是蜂窝通话），`journalctl -b -u phone-audiod | grep 'VoIP call routing'` 没有输出。接通时声音停顿多久记下来。声音在听筒上，Shell 当作贴着耳朵：第一下音量键只打开触摸（提示「触摸已打开 10 秒」，和第 3 步一样），之后的才调音量。按音量下键：提示「通话音量 …%」（比第 5 步最后的低一档），不是「铃声音量」，听筒里的声音变轻；再按上键回去，变响。免提（应用切自己的通话，[20](20-audio.md) §4.2，**未上真机**）：在通话页按 `s`（「扬声器」），状态行出现「扬声器已打开」，动作变成「关闭扬声器」，没有「无法切换声音」的提示；声音从底部扬声器出来、听筒不响（§14.27 的免提修法在 011 以后的镜像里，没声时照那一节分清是哪一段）；`audiod-ucm.json` 是 `Voice Call`、`Speaker1`、`Mic`，`pcm` 是 `plughw:0,2`；`grep 'call audio' /run/phone/shell.log` 不应有 `back to the earpiece`。按音量键：第一下就调音量（不在耳边，不先打开触摸），提示「通话音量 …% · 手机扬声器」。再按 `s`：回到听筒，`audiod-ucm.json` 又是 `Earpiece`。系统收回（2026-12-20 起，[20](20-audio.md) §4.2，**未上真机**）：再按 `s` 开免提，用另一部手机打这台 6T、接起：声音到听筒，`grep 'call audio' /run/phone/shell.log` 有 `back to the earpiece` 和 `told com.example.chat its call is on earpiece`；让对方挂断，从系统菜单的「返回通话」回到聊天示例的通话页：状态行没有「扬声器已打开」，Tab 菜单里是「扬声器」不是「关闭扬声器」（以前还显示开着）；按 `s` 又从扬声器出声，没有「无法切换声音」的提示。蜂窝通话里在拨号界面开了免提的，shell.log 那时有 `told com.example.chat its call is on speaker`，对方挂断后又有一行 `… on earpiece`。再开一次免提，然后挂断：下一通视频通话从听筒开始，通话页的「扬声器」是关的。挂断：`audiod-ucm.json` 回到 `HiFi`、`Speaker`，接着放一段音乐从扬声器出来；按音量键又是「铃声音量」。`journalctl -b -u phone-display | grep 'no call volume'` 里除了第 4 步那行，最多再有一行 `the call's sound is not in audiod's mixer yet`（接通后马上按的那一下）。
- 跑，只有电源键和音量键的电源菜单（[28](28-battery.md) §7，**在 6T 上走不到**）：Shell 只在接着的输入设备没有一个按得了 OK 时这样做（`shell/keys.go` 的 `buttonsOnly`），渲染器把触摸屏算作按得了 OK（`paint/src/kms.rs`），所以 6T 断开键盘以后菜单照样靠手指点，音量键照样调音量：报告 007 就是这样。下面五步只在没有触摸屏也没有键盘的板子上，或自测的 `buttons-only on` 下才对得上；在 6T 上要看的是：断开蓝牙键盘（`journalctl -b -u phone-display | grep 'phone-shell: input:'` 里它最后是 `removed`，`pm8941_pwrkey` 和音量键那几行写着 `no OK key`，触摸屏那一行没有），按住电源键出菜单，用手指点每一项都管用。
  1. 按住电源键出电源菜单：第一行写着「音量键移动 · 电源键选择」，选着「取消」；短按电源键，菜单关掉，屏幕还亮着。
  2. 再按住出菜单，音量下键按一下、音量上键按一下（选中项下移又回到「取消」，状态栏下面不出「铃声音量」），短按电源键：菜单关掉，手机不关机。
  3. 再按住出菜单，音量下键按三下到「打开飞行模式」，短按电源键：飞行模式打开（状态栏 ✈）；用同样的办法（音量下键三下到「关闭飞行模式」）关掉它。
  4. 连上蓝牙键盘（日志里它是 `added`，没有 `no OK key`），按住电源键出菜单，键盘的下键移到「关机」，短按电源键：只关掉菜单，手机不关机；音量键这时调音量。键盘的 Esc 和 Enter（选着「取消」时）也关掉它。
  5. 最后（要关机时再做）：断开键盘，按住出菜单，音量下键一下到「关机」，短按电源键，手机关机。
- 应该：表里每个键都对。HID 键盘没有 Fn 层，全键盘的 Fn、Shift 点按和锁定在这里试不到。6T 上电源菜单没接键盘时靠手指点，接着键盘时电源键从不选中菜单里的项；上面五步在只有按键的板子上照走。通话音量的六步都对，最低一档听得见、最高一档不难受，VoIP 通话在听筒里、挂断后回到扬声器。
- 记到：[24](24-sku-framework.md) §7.4「整机类主板……**未上真机**」、音量键那一行的「**未上真机**」和板子文件的 `input.buttons`；[28](28-battery.md) §7 的状态行（「电源菜单……**未上真机**」）；[20](20-audio.md) §10 的状态行（「通话音量……**未上真机**」，100% 太响或太轻也写在那里；「VoIP 通话的路由……**未上真机**」，接通时停顿多久也写在那里）；[39](39-oneplus-6t.md) §8 的「按键」一行。
- 做不了：整机自带键盘的 `[keymap]`（KaiOS 一类的矩阵，6T 没有）、[18](18-nokia-form-factors.md) 的全键盘矩阵（§14.16）。

### 14.12 沙箱和内核特性（兼容测试报告的 `sandbox` 字段）

- 跑：两条路各一次。chroot：`$K selftest`（整套，几个小时），或者 §14.1 的 `--only '^(内核特性|沙箱)'`；整机：§14.1 的 `--only '^(内核特性|沙箱)'`（不加 `^` 会连标题里提到沙箱的网页视图、USB 用例一起选上）。在电脑上看报告的 `sandbox`（`kernel`、`missing`、`fallback`）：`python3 -c 'import json,sys; print(json.dumps(json.load(open(sys.argv[1]))["sandbox"], ensure_ascii=False, indent=1))' <cts.json>`；Shell 的日志里有一行 `kernel: Linux …, cgroups …, Landlock ABI …; N protections missing, M done another way`（整机 `journalctl -u phone-display | grep kernel:`）；设置 › 沙箱自检（[17](17-app-sandbox.md) §6）。
- 应该：整机（Kario 的内核：Nura 的配置加 Kario 的片段，[39](39-oneplus-6t.md) §10）上「内核特性」用例通过，`missing`、`fallback` 都是空的，「沙箱自检 19/19 符合预期」（2026-12-23 以前的镜像是 18/18；2026-12-13 起 14 项，多的是「直连调制解调器、蓝牙或 Wi-Fi（如 QRTR）」：6T 的内核有 QRTR，这一项在 6T 上最要紧，[17](17-app-sandbox.md) §4；2026-12-14 起 17 项，又多了「向系统的 DNS 解析器查询（无网络权限时）」和「连接系统总线」，都显示「拒绝（命名空间）」，[17](17-app-sandbox.md) §4、§6，和「读设备序列号」：6T 的引导程序把 `androidboot.serialno` 放在内核命令行里，[17](17-app-sandbox.md) §2；2026-12-15 起 18 项，又多了「经 ioctl 读网卡的 MAC 地址（SIOCGIFHWADDR、ethtool）」，显示「拒绝（seccomp）」，[17](17-app-sandbox.md) §4、§6；2026-12-23 起 19 项，又多了「经无线扩展读 Wi-Fi 接入点和扫描结果（SIOCGIWAP、SIOCGIWSCAN）」，显示「拒绝（seccomp）」：6T 的内核没有无线扩展，这一项查的是过滤器，[17](17-app-sandbox.md) §4、§6），「监听 TCP 端口」显示「拒绝（Landlock）」。chroot 里是 Nura 自己的内核配置，缺什么照实记（`facts.txt` 的 `== kernel` 有 `lsm:`、Landlock、seccomp、cgroup 的配置）；那里「内核特性」带着这份清单跳过（报告的 `sandbox.foreign` 写明内核不是镜像的），「监听 TCP 端口」显示「拒绝（无网络）」（没有 Landlock：端口绑得上，但谁也连不进来）。
- 记到：[24](24-sku-framework.md) §7.5（「QEMU 的主线内核上什么都不缺」后面加 6T 的两种内核）；[17](17-app-sandbox.md) §7 的表（加一行「一加 6T」）；[13](13-prototype.md) §5「内核特性」「沙箱：……」几行。

lockdown 和模块（整机；chroot 里的内核是 Nura 的，那边不跑）：

- 跑：`cat /sys/kernel/security/lockdown`；`ssh root@172.16.42.1 /usr/libexec/phone/module-check.sh`；`dmesg | grep -c 'Lockdown:'`、`dmesg | grep Lockdown: | sort | uniq -c`；`lsmod | wc -l`；`modinfo -F signer nft_masq`。
- 应该：`none [integrity] confidentiality`；`PHONE-MODULES: PASS`（`nft_masq` 和它依赖的加载了，副本被拒绝）；`Lockdown:` 只有 module-check.sh 的副本那一次（`insmod: unsigned module loading is restricted`），没有 `modprobe`、`(udev-worker)` 的；`lsmod` 里有调制解调器、DSP、Wi-Fi、声卡的模块；签名者是 `Kario kernel modules (development)`。
- 记到：[39](39-oneplus-6t.md) §8.3 和 [39](39-oneplus-6t.md) §8 表「模块」一行的「**未上真机**」；[17](17-app-sandbox.md) §7 的表（「一加 6T」那一行写上 lockdown）；[41](41-design-gaps.md) §18。
- 不要：在手机上 `echo none > /sys/kernel/security/lockdown`（降不下来，2026-11-24 试过）；拿别的构建目录的 userdata 配这个启动镜像（模块全部加载不了，[39](39-oneplus-6t.md) §8.3）。
- 不要：把 chroot 的结果当成 Kario 内核的结果（两个内核的配置不同）。

内核的加固（整机，2026-12-24 起的树编的镜像：内核带 `phone-hardening.cfg`，[24](24-sku-framework.md) §8.10.8 步骤 3；chroot 里的内核是 Nura 的，不带片段，那边不跑；**未上真机**）：

- 跑：`dmesg | grep -e KASLR -e 'mem auto-init' -e 'page table isolation'`；`ls /proc/device-tree/chosen/`；`sysctl kernel.dmesg_restrict kernel.kptr_restrict kernel.unprivileged_bpf_disabled kernel.yama.ptrace_scope`；`ls /proc/kcore /proc/self/ns/user`；§14.1 的 `--only '^内核加固'`（两个用例：「内核加固底线（每部手机）」和「内核加固的 sysctl（每部手机）」）。
- 应该：`KASLR enabled`，或者 `KASLR disabled due to lack of seed`：6T 的 ABL 给不给 `/chosen/kaslr-seed` 没验证过（6T 的核没有 RNDR 指令，内核只能用 ABL 给的种子），没给时 `/chosen` 里也没有 `kaslr-seed`，内核每次开机都在同一个地址，「内核加固底线」用例在 `KASLR enabled` 那一步不过；两种都照实记。`mem auto-init: stack:all(zero), heap alloc:off, heap free:off`（2026-12-28 起，6T 的命令行有 `init_on_alloc=0`，[45](45-6t-checklist.md) §14.147；以前是 `heap alloc:on`，那样的镜像多半在第 15 秒复位；另一种晚一点的复位和它无关，kario-bsp 0015 管），所以「内核加固底线」用例在 6T 上停在最后一行 `heap alloc:on`，这是预期的；四个 sysctl 都是 `= 1`；`ls` 对两个路径都说 `No such file or directory`（没有 `/proc/kcore`，没有用户命名空间）；第二个用例过，第一个别的行都过（种子没给时停在 KASLR 那一步）。有没有 page table isolation 那一行照实记（6T 的 Cortex-A75 受 Meltdown 影响，本来就开着）。
- 分配时清零的代价（**2026-12-28 起先不做**：开着的那几次多半在第 15 秒复位，[45](45-6t-checklist.md) §14.147；§8.10.8 第 2 步的做法，换到手机上）：同一个镜像开机若干次，都用 [39](39-oneplus-6t.md) §5 的 `boot-with` 只起一次、什么也不写：关掉的是 `yocto/fajita-flash.sh boot-with init_on_alloc=0`，开着的是 `yocto/fajita-flash.sh boot-with init_on_alloc=1`（和镜像的默认一样，只为两种都走 `fastboot boot`）；轮流各起至少三次（关、开、关、开……）。每次起来先看 `cat /proc/cmdline` 末尾是这个词、`dmesg | grep 'mem auto-init'` 是 `heap alloc:off` 或 `heap alloc:on`，等 2 分钟让开机的事做完，再记 `systemd-analyze`（内核、用户空间、合计）和 `systemd-analyze critical-chain phone-display.service`，然后做 [45](45-6t-checklist.md) §14.56 第 3 步的一遍冷启动（时钟、设置、hello-ts、便签各冷打开 5 次，取 `ready … after start` 和 `first page shown` 两行）。
- 记下：`dmesg` 那几行，`/chosen` 里有没有 `kaslr-seed`；每次开机的 `systemd-analyze` 三个数，每个应用 5 次 `first page shown` 的中位数；关、开两种各自的中位数和它们的差，和同一种两次开机之间的差（那是噪声）比。
- 记到：[24](24-sku-framework.md) §8.10.8 表里 6T 一栏的 KASLR（种子）和分配时清零（代价），步骤 3 的 6T 那一条的「**未上真机**」；[13](13-prototype.md) §5「内核加固底线（每部手机）」一行。代价大（应用冷启动或开机慢得明显超过噪声）：写进 §8.10.8，由负责人定 6T 要不要一个不带 `INIT_ON_ALLOC_DEFAULT_ON` 的片段。
- 不要：没有种子时在 kario-bsp 里关掉 KASLR，或在命令行加 `nokaslr` 凑过去（种子是 ABL 的事）；把 6T 的启动镜像里的 `init_on_alloc=0` 拿掉（[45](45-6t-checklist.md) §14.147）；把 chroot 的结果当成 Kario 内核的（Nura 的内核不带这个片段）。

内存上限（[17](17-app-sandbox.md) §5.4：顶在上限上卡住的应用由 Shell 按内存压力结束，阈值是在 QEMU 上定的）：

- 跑：`zcat /proc/config.gz | grep -E 'CONFIG_PSI|CONFIG_LRU_GEN'`（没有 `config.gz` 就看 `ls /proc/pressure`）；`cat /proc/cmdline` 里没有 `psi=0`；§14.1 的 `--only '^兼容测试：应用(超出内存上限|读大量文件)'` 跑 10 遍（chroot 里没有委派的 cgroup 时这两个用例跳过，那就只在整机上）。
- 应该：报告的 `fallback` 里没有 `psi`、`psi-trigger`；「应用超出内存上限」每遍都过，Shell 结束它时日志里有 `stalled at its memory limit` 一行（内核先结束的是 `killed for its memory limit` 一行）；「应用读大量文件」每遍都过，日志里没有它的 `stalled at its memory limit`。
- 记下：每遍「应用超出内存上限」的秒数，谁结束的；`stalled at its memory limit` 那一行的百分比（抖的时候 2 秒里 `full` 占多少，QEMU 上 49%–69%）；「应用读大量文件」时日志里探针的 `at its memory limit` 行的百分比（QEMU 上最多 19%）。6T 的内核开着 MGLRU（`CONFIG_LRU_GEN_ENABLED`），QEMU 的没有，回收的样子不同：两个数靠得太近，就要改 `shell/memstall.go` 的 `stallShare`、`stallFor`。
- 记到：[17](17-app-sandbox.md) §5.4 的「未上真机」；[41](41-design-gaps.md) §6 那一条。

低内存清理和内核的 OOM 杀手（[17](17-app-sandbox.md) §5.1、§5.6；整机）：

- 跑：开机后 `for p in $(pidof phone-shell phone-paint phone-telephonyd phone-smsd phone-pushd ModemManager dbus-daemon iwd bluetoothd); do echo $p $(cat /proc/$p/comm) $(cat /proc/$p/oom_score_adj); done`；`for u in rmtfs tqftpserv 81voltd q6voiced phone-qcom-uim-watch; do echo $u $(cat /proc/$(systemctl show -p MainPID --value $u)/oom_score_adj); done`；`journalctl -b -u phone-display | grep -E 'memory pressure trigger|oom_score_adj'`；打开 6–8 个应用再回待机，等 15 秒，`for d in /sys/fs/cgroup/phone-apps.slice/app-*.scope; do p=$(head -n 1 $d/cgroup.procs); echo $d $(cat /proc/$p/oom_score_adj); done`；这时的 `free -m`、`cat /proc/pressure/memory`；§14.1 的 `--only '^(内存不足|内存紧张|内核的 OOM 杀手)'`。
- 应该：Shell、渲染器、telephonyd、ModemManager、dbus-daemon 都是 -900，smsd、pushd、iwd、bluetoothd 是 -200；基带的五个服务都是 -900；日志里有一行 `memory pressure trigger on /proc/pressure/memory: some 100ms in 1s`（应用作用域下是整机的压力），没有 `oom_score_adj` 的报错；前台的应用 0，冻结的 900–940；六个用例都过（「内核的 OOM 杀手按角色排系统服务」由 systemd 读 telephonyd、smsd、pushd、iwd 的值，和上面的循环该一样；ModemManager 的只有上面的循环看；chroot 里它跳过，说 `needs systemd`。「内存不足（真的内存压力）」「内存不足（真的 cgroup）」要自测的组是委派的：整机上自测的 scope 是，chroot 里它们跳过，说 `no per-app cgroups`）。
- 记下：开着 8 个应用时的可用内存、`some avg10`，自测最后一步 `mem-report` 的 `PHONE-MEM` 行（每个应用的 PSS）；`selftest.log` 里的两行 `PHONE-MEMFILL:`：`mem-press` 的组用了多少、写了多少 MB、计算器和闹钟各在第几秒结束、当时的 `some avg10`、`memory.events` 的 `high` 动了多少、停顿多久停下来、那时的 `some avg10`；`mem-fill` 的每个应用之前写了多少 MB、每次杀之前多少毫秒撤的上限、内存停顿了多久。6T 的内核开着 MGLRU，回收的样子和 QEMU 的不同，和 [17](17-app-sandbox.md) §5.6 里 QEMU 的数差得多就照实记。
- 记到：[17](17-app-sandbox.md) §5.6 的「未上真机」；[13](13-prototype.md) §5 两个「真的」用例那两行。

低内存清理先告诉应用再结束它（`stopping` 事件，[17](17-app-sandbox.md) §5.1；整机，**未上真机**）：

- 跑：§14.1 的 `--only '^(TypeScript 应用的保活 WebSocket：|TypeScript 应用：|KarioUI 计算器)'`；跑完 `journalctl -b -u phone-display | grep -E 'ending background app|tombstone with|still running'`。
- 应该：三个用例都过（保活那个用例查了示例收到 `stopping`、回去时页面上是离开前台以后才到的「最后一条消息：你好」）；每个 `lowmem-kill` 后面有一行 `tombstone with … bytes of state`，没有 `still running 1s after it was asked to end`。
- 记下：从 `lowmem-kill`（日志里的 `ending background app`）到 `app … exited` 的时间：应用收到事件、再交一次状态、存储落盘都在这里面，6T 的闪存上要多久。
- 记到：[17](17-app-sandbox.md) §5.1「结束之前先告诉它」的「未上真机」。

应用自己的 HTTPS 经系统的证书（[22](22-developer-api.md) §9.4「证书」一行；整机，**未上真机**）：自测用例「TypeScript 应用经系统的 CA 连 HTTPS（真的沙箱）」2026-12-20 起在 6T 的开发镜像上也跑（`require-test-ca`：沙箱只在应用自己的挂载命名空间里盖上测试的证书包，根文件系统只读也行，[17](17-app-sandbox.md) §2；6T 上**未上真机**），以前在 6T 上跳过（`require-rw-root`）。下面是手动试的步骤，手机要能上网：

- 跑：`ls -l /etc/ssl/certs/ca-certificates.crt`；设置里打开开发者模式，从开发商店装「网络检查」；在它的输入框里输 `https://example.com`（连不上就换一个公开的 https 网站），OK；再输 `https://self-signed.badssl.com`，OK；`grep 'not reached' /run/phone/com.example.netcheck.log`。
- 应该：证书包在、不是空的；第一次页面上没有「证书不可信」「连不上服务器」（拿到了根；后面四项检查对着公开的网站不过，是对的：那是测试服务器的路径）；第二次页面写着「证书不可信」和「服务器的证书不是这台手机信任的机构签发的，所以没有开始检查」，日志里有一行 `netcheck: not reached (certificate untrusted): fetch: SSL certificate OpenSSL verify result: self-signed certificate (18)`（证书错误还没有 `code` 的旧镜像上没有括号这一段，页面的第二行是「这台手机不信任服务器的证书，所以没有开始检查」）。手机的日期不对时第一次也是「证书不可信」，第二行是「服务器的证书与手机的日期不符（请检查日期和时间）……」（证书还没生效，日志里是 `(certificate not_yet_valid)`）：先对好时间。
- 记到：[22](22-developer-api.md) §9.4「证书」一行的「**未上真机**」；[13](13-prototype.md) §5「TypeScript 应用随回复的文件和网络」那一行。
- 不要：往手机的证书包里加证书（根文件系统只读，dm-verity 验它）。

### 14.13 系统更新和 A/B 槽

userdata 布局里没有 Kario 的 A/B 系统槽、dm-verity 和 RAUC（[39](39-oneplus-6t.md) §11）：增量包、断点续装、后台自动更新都验不了（§14.16）。能看的是 Android 的两个启动槽。A/B 布局的检查（分区大小、回 OxygenOS、刷入、开机、系统更新和退回）在 [39](39-oneplus-6t.md) §15。

- 跑：第一次开机以后 `phone-abslot status`；重启进 fastboot，`fastboot getvar current-slot`，`fastboot getvar all` 里两个槽的 `slot-successful`、`slot-retry-count`、`slot-unbootable`；设置 › 系统更新写着什么。可选，只在 `boot_a`、`boot_b` 都是 Kario（`flash` 写了两个槽）、两个槽的固件一致（[39](39-oneplus-6t.md) §3.2、§15.7）时：`fastboot --set-active=b`，开机后 `phone-abslot status` 里 b 槽是 `successful`。
- 应该：这次启动的槽 `successful`，bootloader 报的和 `phone-abslot` 写的一样；设置说这台手机装不了系统更新（`system.update` 的 `supported` 是 false）。
- 记到：[39](39-oneplus-6t.md) §1 表「A/B 槽」一行、[39](39-oneplus-6t.md) §8 表「槽」一行；[41](41-design-gaps.md) §3。
- 不要：`fastboot --set-active` 到一个不是 Kario 的槽；手工改 GPT 的属性。

### 14.14 辅助功能：按键计时、放大、屏幕阅读器

- 跑：设置 › 辅助功能 › 按键（[19](19-core-apps.md) §1.4）：改了重复延迟和速率以后按住方向键，看重复的快慢（渲染器自己重复，内核的重复丢掉）；改了长按时间以后长按数字键；慢速键（按住够久才算按下）；粘滞键（Shift 点一下管下一个字母，Ctrl、Alt 点一下管下一个键；Alt + 键是长按）；电源键的长按跟着长按时间，但不短于 500 ms（设成 0.4 秒时是 0.5 秒）。两个音量键一起按住：不调音量，3 秒后是辅助功能快捷方式（默认是放大，第一次先问「用辅助功能快捷方式打开放大功能吗？」），不到 3 秒松开什么也不做；一起按住到长按时间是 `a11y` 带 `long`；一个音量键单独按是晚 150 ms 调一格（[23](23-renderer-protocol.md) §2）。视觉：高对比度文字、粗体文字、颜色反转、颜色校正、放大，在面板上看（CPU 路径，[23](23-renderer-protocol.md) §4）。屏幕阅读器：打开以后移动焦点，audiod 的日志（整机 `journalctl -u phone-audiod | grep tts`，chroot 在 `shell-logs/` 里）每句一行 `tts (simulated, no voice): …`，打断和排队跟得上按键；「按需朗读」时按住两个音量键才读。
- 应该：每个设置在真键盘、真音量键上的效果和 [19](19-core-apps.md) §1.4 写的一样；屏幕阅读器在手机上**听不到声音**（语音引擎**未实现**，[20](20-audio.md) §11），只看日志。
- 记到：[23](23-renderer-protocol.md) 的状态行和 §3「phone-paint 这样做……**未上真机**」；[19](19-core-apps.md) §1.4 的状态和「按键的设置在真机的键盘上**未上真机**」；[20](20-audio.md) §11 的状态行（屏幕阅读器那一半）。
- 做不了：单声道和左右声道平衡听不出来（§14.16）。

### 14.15 恢复出厂设置和防盗锁（整机，放在最后做）

- 跑：先在手机上记下 `sha256sum /var/lib/phone/keystore/device.key`（只用来前后比对，不写进文档）；设一个锁屏 PIN 码，设置 › 更多设置 › 恢复出厂设置，输入 PIN 码，最后确认；手机重启。然后 `journalctl -b -u phone-wipe`、`dmesg | grep phone-wipe`、`ls -A /var/lib/phone /var/lib/iwd /var/lib/bluetooth`、`ls /var/lib/slots`，再算一次 `device.key` 的 SHA-256。自测 `--only '^恢复出厂设置（设备）'`（在临时目录里跑镜像的 `data-wipe`，不动真的数据）。
- 应该：`phone-wipe.service` 在 `sysinit.target` 以前跑了：`phone-wipe: factory reset: emptying the data in /var/lib`，然后一行 `phone-wipe: fstrim: /var/lib: … trimmed`（存储丢弃了空闲的块），或者 `phone-wipe: fstrim failed (exit …; storage without discard?), the wipe stands: …`（两种都算通过，记下是哪一种和这次开机比平常多等了多久：丢弃整个 userdata 的空闲块可能要一会儿，[43](43-phone-partitions.md) §11.6），最后 `phone-wipe: factory reset: done`；Shell 的数据、Wi-Fi 网络、蓝牙配对都没了，`keystore/device.key`、`device-sm2.key`、`device-p256.key`（2026-12-19 以后的镜像才有）、`factory/` 还在、SHA-256 不变，有一份新的 `keystore/data.salt`，`/var/lib/slots/wipe` 删掉了；开机像新手机（[31](31-lock-and-biometrics.md) §11.1）。蓝牙键盘要重新配对（§14.7）。
- 防盗锁：账号服务器 2026-11-25 起在内测的云主机上，只在测的时候开。报告 011（2026-11-29，内测镜像，移动数据）上手机用邮箱验证码登录了那里的 Kario 账号（验证码邮件发到了；时钟对上以前要验证码失败，§14.10「时钟」），防盗锁开了起来（Shell 记 `anti-theft lock: armed for …`）；锁开着时恢复出厂设置、开机以后要账号解锁的那一步**未上真机**。自测的「防盗锁：……」（Shell 里模拟的账号服务器，无头）不碰硬件。6T 的持久区就在 userdata 上（A/B 布局也是，[43](43-phone-partitions.md) §3.4），重刷 userdata（[39](39-oneplus-6t.md) §6 的 `flash`）连防盗锁的记录一起没了（[31](31-lock-and-biometrics.md) §11.5 末尾）。
- 记到：[31](31-lock-and-biometrics.md) §11 的状态行、§11.5 表（加「一加 6T」一行）；[19](19-core-apps.md) §1 表设置一行里的「恢复出厂设置……**未上真机**」。
- 不要：手工建 `/var/lib/slots/wipe/request`，或者手工跑 `/usr/lib/phone/data-wipe`（有请求时它真的清空 `/var/lib/phone`）；在 chroot 里试（那里没有清除要的开机步骤 `phone-wipe.service`；自测的这个用例在那里自己跳过，`require-systemd`）。

### 14.16 6T 答不了的

- 120 Hz 和切换刷新率（[08](08-display-adaptive-refresh.md) §7 的验收、§9 第 1、3 条）：6T 的屏只有 60 Hz。
- A/B 系统槽、dm-verity、RAUC、增量包、自动更新（[25](25-system-update.md)）：userdata 布局里没有（[39](39-oneplus-6t.md) §11）；A/B 布局照 [39](39-oneplus-6t.md) §15 做。
- NFC 的卡模拟：门禁卡、交通卡、付款卡（控制器归内核的 NFC 子系统，没有原始的 NCI 节点；读标签照 §14.34）、相机的闪光灯（**未实现**）、屏下指纹（没有驱动）、光线和距离传感器（hexagonrpcd 是 GPL-3.0）。相机本身见 §14.35。
- 耳机、单声道和平衡（[20](20-audio.md) §11：6T 只有一个扬声器，没有耳机插孔）、蓝牙通话和蓝牙音频（**未实现**）、USB 主机和 OTG 键盘（USB 只做设备）、USB 解码器和 DSD（[20](20-audio.md) §9）。
- 整机自带键盘的 `[keymap]`、全键盘矩阵和它的 Fn 层（[18](18-nokia-form-factors.md)）。
- 小区广播（[32](32-messaging.md) §7）：自己发不出来，国内的运营商也不按需发测试广播；Yocto 层的 ModemManager 有了 QMI 的 CellBroadcast（2026-12-23，[39](39-oneplus-6t.md) §11.1，**未上真机**），碰上运营商真的发了一条时，`journalctl -u ModemManager | grep 'cell broadcast page'` 有没有一行、手机有没有弹出这条警报；数据漫游：要出境。
- TEE、锁住的 bootloader、量产的设备密钥（[31](31-lock-and-biometrics.md) §11）：**依赖硬件**，6T 上不做。
- 家长远程管理对着真的账号服务器：服务器 2026-11-25 起在内测的云主机上，只在测的时候开；报告 011 上手机登录了它、防盗锁开了起来（§14.15），家长远程管理对着它**未上真机**。

### 14.17 触摸屏：第二种输入（报告 007–011 上了真机；下面各项另写着的**未上真机**）

报告 007：点的位置对、上下拖换焦点、长按约 0.6 秒出选项菜单、息屏时点屏幕不亮屏；左右划没反应，返回回到了待机界面（都在 2026-11-26 改了）。报告 008：上下拖、一屏放得下时拖动不动、左右划、从左边缘往右划返回、点「接听」都对；通话中点屏幕挂不断（那时通话中整个不理触摸）。报告 009：屏幕上的九宫格给闹钟设了时间、文字框里横拖光标跟着手指、通话中按住屏幕触摸开着、松手 10 秒后关掉；九宫格里找不到 `@`（报告 009 §5.2，2026-11-28 改了，下面「九宫格填邮箱」）。报告 011：屏幕上的全键盘填了邮箱（`keypad: "email"`）、数字键盘填了验证码（`keypad: "digits"`），第一次服务器回 403，第二次登录成功；返回都是在正文上往右划（`swipe … from the body: Back`）。

触摸屏换成按键（[10](10-keyboard-interaction-model.md) §2.1）：测试时可以不接蓝牙键盘翻页、打开、返回。驱动（Synaptics RMI4 的 I2C 和 F12）编进了内核（`phone-fajita.cfg`，`tools/sku.py` 核对），不用加载模块；chroot 里是 Nura 的内核加载它自己的 RMI4 模块，`sku.json` 的 `touch` 一样，phone-paint 一样读。

- 跑：不接蓝牙键盘，按电源键亮屏；待机界面点软键栏中间（主菜单），点一格打开应用，点标题栏、从左边缘往右划各返回一次；设置里上下拖（正文跟着手指滚，焦点留在看得见的一行上），主菜单上拖（都看得见：什么也不动），点一行打开，长按一行（选项菜单出来），点菜单外面（关掉）；来一个电话（另一台手机打来），点「接听」（接通以后贴着耳朵时点屏幕没反应，挂断和唤醒触摸见 §14.23），再来一个点「拒接」；息屏后点屏幕。2026-11-26 以后构建的镜像（报告 007 改的）另外：从主菜单打开设置，点标题栏（回到主菜单，不是待机界面）；通知中心和相机的取景框里从左边缘往右划（返回）；图片里左右划、拇指随手一划（换一张，带滑动）；放一段视频，点进度条的中间、四分之三处（跳到 50%、70%）。看 `journalctl -u phone-display | grep -e touchscreen -e "input:"`（chroot：Shell 的 `gui.log`）、`grep touch: /run/phone/shell.log`（每个拖动和划一行：手指走了多远、多久、从哪里开始、认成了什么）和 `dmesg | grep -i rmi4`。
- 应该：手指落在哪就是哪：左上角点的是左上角，没有左右、上下颠倒或 x、y 对调（触摸屏的坐标照内核报的范围铺满 1080×2340 的面板，phone-paint 去掉上下各 80 行留黑的，落在那些行上的手指算在画面紧挨着的边上：点一下什么都不做，从那里划是从边上划，[45](45-6t-checklist.md) §14.148；2026-12-27 以前不理）；`dmesg` 里 RMI4 的 F01、F12 都探测到，没有 `Failed to read` 一类的错；`/sys/kernel/security/lockdown` 照旧 `[integrity]`；长的页面拖动时正文跟着手指，松开不弹回；整页都看得见时拖动焦点不动；从边缘划的手指在日志里起点 x 小于 20、横着划到 24 以上就是返回，认不出时日志的那一行说为什么（太短、不够横、不是从正文开始）；长按 600 ms 出菜单；息屏时点屏幕不亮屏，亮屏以后第一下就算数；键盘锁着时点了没反应，来电照样能点；双指同时按只跟第一根。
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
- 跟着手指（比报告 011 的镜像（`bd0a31d`）新的镜像，它里面还没有 `shell/drag.go`、`paint/src/gesture.rs`；机主的决定：触摸手机上的动效要像安卓那样跟着手指；[10](10-keyboard-interaction-model.md) §2.1「跟着手指」、[37](37-motion.md) §5 第 12 条；**未上真机**）：不接蓝牙键盘；设置 › 显示与亮度 › 动画效果是「标准」，放大镜、颜色滤镜关着。用 CPU 画的镜像（默认的，[39](39-oneplus-6t.md) §8.1）；GPU 的测试镜像上只有列表跟手，页面照旧在抬手以后才滑。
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
- 手指落下也照触摸屏的时间算（2026-12-13 以后构建的镜像，[10](10-keyboard-interaction-model.md) §2.1，[23](23-renderer-protocol.md) §3 的 `touch` 的 `age`；**未上真机**）：不接蓝牙键盘，和上一条一起测。
  - 跑：设置里刚点开一行、新的一页正滑进来时，马上长按它上面的一行，十次；再在停着的页面上长按一行五次，比一比。都用慢动作视频看手指按下到选项菜单出来多久。
  - 应该：菜单离手指按下约 0.6 秒，页面在滑时和停着时一样，不更晚；没有一次点成了选项菜单，也没有一次长按没出菜单。
  - 记到：本节、[10](10-keyboard-interaction-model.md) §2.1 和 [23](23-renderer-protocol.md) §3 的「**未上真机**」。长按在页面滑着时晚得看得出，或者没出来：记下是哪一次，连同那几秒的 `journalctl -u phone-display` 和 `grep touch: /run/phone/shell.log`。
- 屏幕键盘上按住退格（2026-12-14 以后构建的镜像，第 019 轮，报告 018 §7.1 11:06 的补充，[10](10-keyboard-interaction-model.md) §2.1；单元测试 ✓；**未上真机**）：不接蓝牙键盘；设置 › 辅助功能的按键重复延迟、按键重复速率、长按时间是默认的（0.25 秒、每秒 30 次、0.6 秒），按键反馈选「振动」。
  - 跑：
    1. 通讯录，右软键新建联系人；姓名框下是全键盘，点输入法键换到英文，打 `one two three four five six seven`。按住退格不放，看着框，删空了再松手。
    2. 再打 `one two three four`，按住退格，删掉两三个字母就把手指往上滑出退格键（不抬起），停一秒再抬起。
    3. 设置 › 更多设置 › 屏幕键盘用九宫格打开，回到姓名框：`#` 换到拼音，打 9 4 6 6 4 不选字，按住退格到拼音删光；`#` 换到 abc，多击打几个字母，按住退格到删空。再按住 2（出数字 2），点一下退格。做完关掉九宫格，按返回，不存联系人。
    4. `grep 'Backspace held' /run/phone/shell.log`。
  - 应该：落下马上删一个、振动一下（只这一下）；约 0.25 秒后一个一个删（每秒约 30 个），约 0.6 秒以后一次删一个词，删空就停，删空前松手马上停；第 2 步手指出了键的那一刻停，抬起时不再删；九宫格上一样，拼音先一个一个删字母；按住 2 照旧出 2，点一下退格只删一个。日志每次连删一行，第 1、3 步结尾 `until the field was empty`，第 2 步 `then the finger left the key`。
  - 记到：本节和 [10](10-keyboard-interaction-model.md) §2.1 的「**未上真机**」。删得太快、太慢，换成删词太早、太晚：和蓝牙键盘按住退格比一比，记下感觉；滑出了还在删，或手指在键上没动就停了：记下哪个键盘、日志那一行。
- 不要：chroot 里 Nura 的显示管理器还在跑时测（它的界面也读触摸屏；`setup` 停掉它）；拿蓝牙键盘的键和触摸混着测同一个问题（分不清是谁的）。

### 14.18 提醒滑块：声音开关（报告 008、009 上了真机）

报告 008：开机 `sound switch: ring`，拨一档一行（`silent`、`vibrate`、`ring`），通话中拨也管用。报告 009：滑块在静音时闹钟照常响。下面没写到的（状态栏的图标、设置那一行、来电时拨、自测）**未上真机**。

侧面的三段式提醒滑块是主线设备树里的 gpio-keys「Alert slider」，报 `ABS_SND_PROFILE`（[24](24-sku-framework.md) §6.1）；板子的 `[input] sound_switch` 写着它，phone-paint 启动时读它的位置，之后每拨一下报给 Shell，Shell 照它定声音模式：上静音（来电和通知不响不振），中振动，下响铃；三档闹钟都照常响（[20](20-audio.md) §4.1）。gpio-keys 编进了内核（`CONFIG_KEYBOARD_GPIO=y`，`phone-fajita.cfg`，`tools/sku_test.py` 核对）；chroot 里是 Nura 的内核，设备树一样。

- 跑：`facts` 看 `== input`；`cat /proc/bus/input/devices` 找 `N: Name="Alert slider"`。滑块拨到中间开机（或重启 phone-display，chroot 里重开 Shell），再拨到上、下、中各停几秒；每一档：看状态栏、提示条；打开「设置 › 声音与振动」看那一行；用另一台手机打进来听、摸，挂掉；滑块在上（静音）时用「时钟」定一个一两分钟后的闹钟，等它响。来电响着时把滑块从下拨到中、再拨回下。最后在 Shell 的自测里跑这一项：`--only 声音开关`（它拨的是 Shell 里的位置，不动滑块；跑完放回滑块所在的那档）。看 `journalctl -u phone-display | grep -e "sound switch" -e "vibrate "`（chroot：Shell 的 `gui.log`）。
- 应该：`facts` 的 `== input` 有「Alert slider」，abs 位里有 `0x22`（`ABS_SND_PROFILE`），没有键；开机后日志第一行 `sound switch: vibrate`（开机时的位置，没有提示条），之后每拨一档一行、一个提示条（「静音」「振动」「响铃」），拨的方向和档对得上（上静音、中振动、下响铃，和手机侧面印的一样）；状态栏在网络旁边：振动是一部手机两边带抖动的线，静音是一个划掉的铃铛，响铃什么也没有；「设置 › 声音与振动」里是「声音模式」一行，写着当前的档，下面写「由手机侧面的声音开关设定」，没有开关可按，开着这一页拨滑块它跟着变；来电：响铃档响，振动档只振，来电界面写「静音模式 · 振动」，静音档不响不振，写「静音模式 · 不振动」（摸没摸到振动都看日志：振动档来电每 1.5 秒一行 `vibrate 800 ms`，静音档没有；马达见 [39](39-oneplus-6t.md) §11）；闹钟在静音档照常响、照常振；响着的来电拨到中，铃声停、开始振，拨回下又响；拨得快（来回拨几次）最后停在哪一档就是哪一档。
- 记到：板子文件的 `unverified` 删掉 `input.sound_switch`（报告 008 已经够了，删不删是机主的事）；本节、[20](20-audio.md) §4.1、[24](24-sku-framework.md) §6.1 的「**未上真机**」。档和位置对反了：改 `sound_switch.rs` 之前先看内核报的值（`evtest` 或 `cat /dev/input/eventN | xxd`），设备树写的是上 `SND_PROFILE_SILENT`；没有这个设备：`dmesg | grep -i gpio-keys`；拨了不报：看 `/sys/kernel/debug/gpio` 里 126、52、24 三个脚的电平变不变。
- 不要：chroot 里 Nura 自己管滑块的服务还开着时测（分不清谁定的模式）；拿 Shell 自测的结果当滑块好用（自测不动硬件）。

### 14.19 睡眠和一夜的耗电（整机，报告 007 以后；**未上真机**，整项**未跑**）

用 2026-11-28 以后这棵树构建的整机镜像：有 Shell 的电量日志和读它的 `phone-powerlog`（[28](28-battery.md) §5.1），挂起失败不再关掉睡眠（[28](28-battery.md) §3 表后），推送连接不开 TCP keep-alive（[21](21-push.md) §4.3）；2026-11-26 起的也在里面（`phone-bringup-awake` 只在电脑配置着 USB 控制台时持锁，Shell 记 `sleep: awake (…)`，基带的通道能叫醒手机，[39](39-oneplus-6t.md) §16.12）。手机插着 SIM 卡、连着 Wi-Fi，移动数据开着。下面「USB 控制台里」都是 `ssh root@172.16.42.1`；手机睡着时控制台不通，醒来以后约几秒回来。结果写进 `/var/lib/kario-test/`，取回时照 §14.1，序列号、IMEI、电话号码、地址（IP、MAC、Wi-Fi 的网络名）不要抄进报告；电量日志和它的表里没有这些。

**先跑第 2 项**（一夜的耗电，测试镜像；原定 2026-11-28 晚上，报告 008 照机主的意思跳过了，009、011 没跑）；第 1 项几分钟，拔线前顺手做；第 3–5 项另找时间。为什么先量、量出来怎么看，见 [39](39-oneplus-6t.md) §16.16。

1. 插线和锁（先做，几分钟）：
   - 插着电脑：`/usr/libexec/phone-bringup/awake check` 打出 `held: a computer has configured kario-bringup on a600000.usb`；`cat /sys/power/wake_lock` 是 `phone-bringup`；`journalctl -b -u phone-bringup-awake` 有 `holding the wake lock phone-bringup`。
   - `$W facts`（[39](39-oneplus-6t.md) §13.5）照样跑完，`== sleep` 一节有 `phone-bringup-awake: held: …`，`wakeup_count` 那一行是 `<no answer in 2 s>` 是正常的（锁持着）。
   - 拔掉线，等 10 秒，插回电脑：`journalctl -b -u phone-bringup-awake -o short-precise` 里拔线后 2 秒内一行 `not holding the wake lock phone-bringup, the phone may sleep: …`，插回以后一行 `holding …`（拔着线时若已经睡了，插回时手机未必醒：插线中断会叫醒它，也可能等下一次唤醒，记下哪一种）。
   - 插充电器（不是电脑）：亮屏、提示照 §14.10；30 秒以后它该睡：`awake check` 那时打的是 `not held: … is powered (no computer has configured it)`（换回电脑看日志）。
   - 记下：每一行对不对，拔线到放开、插上到持锁各几秒。
2. 一夜的耗电（**先跑这一项**；拔着线，7 小时以上）：
   - 镜像：测试镜像（带 USB 控制台，取结果方便）。先在 USB 控制台里 `ls -l /usr/bin/phone-powerlog`：没有就是 2026-11-28 以前的镜像，照本项的「旧镜像」做。日常镜像（`PHONE_BRINGUP = "0"`）另一夜做，见本项最后。
   - **镜像 018 起：一个命令**（报告 018 的一夜，待机报告 [28](28-battery.md) §5.2；**未上真机**）。下面 `$W push setup facts`、`power-start`、`power-stop` 那几步可以照做，不冲突；只做这几步也够：
     1. 拔线前，USB 控制台里：`phone-dev standby-report -hours 1`。应该打出 `Standby report: …` 开头的表，最后一行 `saved /var/lib/phone/dev/standby-<时刻>.zip (<字节数> bytes)`。拒绝（`developer mode is off on the phone`）或只打出 `usage: phone-dev …`：镜像不是 018，告诉我们 `head -n 1 /usr/share/phone/source.txt`，照下面原来的步骤做。看 `Since boot` 一节：`battery` 一行有 `charge_now`（6T 的 bq27411 有；没有就记下，夜里的 mA 只能用醒着时读的 `current_now`，偏高）；`SoC` 一行有 `aosd`、`cxsd`（没有：内核没有 `qcom_stats` 或 debugfs 没挂上，记下，照样做）；`suspend_stats` 一行的失败数记下。
     2. 手机照下一条（机主 008 那一夜的样子）设好；记下拔线的时刻和状态栏的电量；拔线，按电源键熄屏，屏幕朝下放一夜（7 小时以上），不碰它。
     3. 早上先按电源键，记下状态栏的电量和时刻，插回电脑，USB 控制台里：`phone-dev standby-report -hours N`，N 是拔线到现在的小时数往上取整再加 1（宁长勿短：插着电的那一段表里写 `external`，不算进电池的数；短了前面几个小时就不在表里）。屏幕上的整段文字发回（电脑上 `ssh root@172.16.42.1 phone-dev standby-report -hours N > standby.txt` 也行），压缩包取回：`scp 'root@172.16.42.1:/var/lib/phone/dev/standby-*.zip' .`，一起发回（里面没有短信、通讯录、照片、密钥、网络名和地址：只有计数、应用和硬件的名字）。
     4. 看、交给机主的几个数（每一节是什么见 [28](28-battery.md) §5.2）：`On battery` 的 `level` 一行（每小时百分之几、`a day at this rate` 一天百分之几：机主说的约 20 %）和 `charge` 一行的 mA，`by state` 一行挂起时的 mA（SoC 睡没睡到底不按 mA 猜，看 `SoC` 一行：017b 挂起时 33 mA，`aosd`、`cxsd` 却是 0，[39](39-oneplus-6t.md) §16.16）；`Suspended` 一行占记下的时间的百分之几（九成以上才对）；`s2idle` 一行每个状态约 1.00（每次挂起每个 CPU 进一次；大于 1 是挂起中有 CPU 被叫醒过；2026-12-08 以前这里写的「占九成以上」读不出来：内核挂起到空闲时不计这段时间）、`SoC` 一行 `aosd`、`cxsd` 不是 0 %（0 % 是 SoC 没进最深的睡眠）；`Wakes:` 每小时几次、哪一类最多；每小时的两张表里哪几个小时 mA 高，那几个小时醒了几次、谁叫醒的、基带和 Wi-Fi 的中断多不多；`Kernel wake-up sources` 前几行；`Other wake-ups` 里推送心跳每小时几次（pushd 的心跳最长 28 分钟，一小时 2 次多；多得多是推送连接在断、在重连）和 Shell 熄屏时的定时器每小时几次；`Network wakes by app` 里有没有哪个应用每小时好几次。`charge` 一行下面有 `left out` 一行时（2026-12-25 起），它列的是电量计的跳变（`charge_now` 一下掉或涨得比手机能用的还多，报告 019 第二夜 13:19 那 14 秒掉了 74 mAh），所有的 mA 都已经不算它们：把这一行原样交给机主，跳了几次、每次多少 mAh、在什么状态；`too short to measure`（每小时的表里 `-`）是那个状态不到一分钟，没有 mA 可读。
     5. 不要：插着线量这一夜（bring-up 的唤醒锁持着，手机不睡）；手机睡着时跑它（控制台不通，醒来几秒后回来）。
     6. **熄屏的快照**（2026-12-08 加，为挂起时的底，[39](39-oneplus-6t.md) §16.16「报告 017b 的一夜」；**未上真机**）：第 1 步之后、拔线之前，插着线（bring-up 的唤醒锁让手机醒着），按电源键熄屏，USB 控制台里 `sleep 60; phone-dev standby-report -hours 1`。这个压缩包的 `raw/` 是熄屏一分钟后的样子：`regulators.txt` 和 `regulator_summary`（每一路稳压器开没开、电压、谁要着；6T 没有电源轨的电流计，每路的电流读不到）、`interconnect_summary`（每条总线谁投了多少票）、`xo_clocks.txt`（晶振和它的缓冲 `bi_tcxo`、`ln_bb_clk2`、`rf_clk*` 有几个人要着）、`runtime_pm.txt`（每个设备的运行时状态，比如 SLIMbus 的 `171c0000.slim-ngd`）、`state_synced.txt`（哪些驱动的 `sync_state` 还没来，是 0 的）、`devices_deferred`、`asound.txt`（声卡有没有开着的流）、`remoteproc.txt`、`irq_wakeup.txt`、`cmd-db`（RPMh 每个资源的地址和名字）、`cmdline`，最后是 `clk_summary`（读它会把时钟控制器都唤醒一下，所以排在最后）。第 1 步亮屏的和这个熄屏的两个压缩包都发回。
     7. **这一夜插着 SIM 卡**（机主 2026-12-08：018 的测试的人有卡）：照下一条设好（SIM 卡插着、注册上、移动数据开着、Wi-Fi 照平时），第 2、3 步。早上除了第 4 步，再看（[28](28-battery.md) §5.2）：`SoC sleep (qcom_stats) at the first and the last line` 那张表里 `aosd`、`cxsd` 从几到几（017b 是 0 到 0），表下有没有 `The SoC reached neither …` 和 `Never asleep in these hours: …`（017b 是 `adsp`）；`modem` 一行睡着的百分比（017b 没卡是 98 %）和每小时基带叫醒几次；`At the last suspend` 里 `Crystal (XO) clocks held` 有没有不带 `_ao` 的 `ln_bb_clk2`（挂起时还有人要着晶振的缓冲）。这一夜 Shell 自己的日志压缩包里没有，另取几行：`journalctl -b -u phone-display -o short-precise --no-pager | grep -E 'sleep: |standby: |wifi: ' > /var/lib/kario-test/night-shell.txt`，一起发回。
     8. **ADSP 停一个小时**（另找时间，不在那一夜；停着时没有声音，电话没有声音，做完要重启）：USB 控制台里 `grep -H . /sys/class/remoteproc/remoteproc*/name` 找出名字是 `adsp` 的 `remoteprocN`；`grep -H . /sys/kernel/debug/qcom_stats/adsp /sys/kernel/debug/qcom_stats/aosd /sys/kernel/debug/qcom_stats/cxsd > /var/lib/kario-test/adsp-before.txt`；`echo stop > /sys/class/remoteproc/remoteprocN/state`；拔线、熄屏放一个小时；插回，`phone-dev standby-report -hours 2`，再 `grep -H … > /var/lib/kario-test/adsp-after.txt`，然后 `reboot`。看：`aosd`、`cxsd` 的 `Count` 动了没有、挂起时几 mA。动了：ADSP 醒着是一个原因，往下查声卡（第 6 步的 `asound.txt`、`runtime_pm.txt` 里 SLIMbus 和 `wcd934x`、`xo_clocks.txt` 的 `ln_bb_clk2`）；没动：先是 `ALC` 那一票（内核，[39](39-oneplus-6t.md) §16.16）。
     9. **Wi-Fi 关一个小时**（另找时间）：设置里关掉 Wi-Fi，拔线、熄屏放一个小时，`phone-dev standby-report -hours 2`；和第 7 步比挂起时的 mA，差的是 WCN3990 连着、省电模式下的那份。
     10. （可选，内核有 tracefs 时）**睡眠组里有谁的票**：`ls /sys/kernel/tracing/events/rpmh`（没有就试 `/sys/kernel/debug/tracing/events/rpmh`）有 `rpmh_send_msg` 时：`echo > /sys/kernel/tracing/trace; echo 1 > /sys/kernel/tracing/events/rpmh/rpmh_send_msg/enable`，拔线让它挂起一次（熄屏等 2 分钟），插回，`cat /sys/kernel/tracing/trace > /var/lib/kario-test/rpmh-trace.txt; echo 0 > /sys/kernel/tracing/events/rpmh/rpmh_send_msg/enable`。进挂起前 apps RSC 写进睡眠组的那几十条（`addr`、`data`）就是 Linux 留在 AOSS 上的票，第 6 步的 `cmd-db` 对得出名字（`xo.lvl`、`cx.lvl`、`ldoa*`、各个 BCM）。没有这个目录就跳过，记下。
     11. **同样的一夜，`fastboot boot` 测试内核**（2026-12-11 加，`ALC` 那一票，[39](39-oneplus-6t.md) §16.16「报告 017b 的一夜」；**未上真机**）：先做完第 7 步那一夜（刷进去的 018 内核，插着 SIM 卡）、报告发回，再另找一夜做这个，别的都和那一夜一样。测试启动镜像 `boot-oneplus-fajita-alctest.img` 和 019 那一轮的镜像一起发（kario 钉的 kario-bsp 从 pin-21a0a4f 起才有 `linux-sdm845-alctest`，2026-12-16；018 钉的 pin-57fc099 没有），旁边写着它的 sha256：内核就是同一个构建刷进去的那个，只多 Michael Auer 的 `ALC` 补丁（2026-11-20 的 v2，[39](39-oneplus-6t.md) §16.16 上表那一行；kario-bsp 的 `linux-sdm845-alctest`），命令行多一个 `kario.alctest=1`，initramfs 一样。它只 `fastboot boot`，**不刷**：`boot_a`、`boot_b`、userdata 都不写，下一次重启手机起来的又是刷进去的 018。（构建的人：在 019 的构建目录里 `bitbake linux-sdm845-alctest linux-sdm845-sleeptest`，两个镜像都在 `tmp/deploy/images/oneplus-fajita/`，和 `boot-oneplus-fajita.img` 在一起；别的构建目录做的不行：userdata 里的模块只认同一个构建目录的密钥，[39](39-oneplus-6t.md) §6。）
         1. 电脑上 `sha256sum boot-oneplus-fajita-alctest.img`，和发来的一样才用。插着线，USB 控制台里 `systemctl reboot --reboot-argument=bootloader`（或关机后按住音量上 + 电源）进 fastboot；电脑上 `fastboot boot boot-oneplus-fajita-alctest.img`。不用 `fajita-flash.sh`：它的 `test`、`boot-with` 只起构建里的 `boot-oneplus-fajita.img`；dtbo 刷 018 时已经擦掉了。起不来、停在 fastboot 或 `Load Error`：长按电源键重启回 018，记下屏幕上的字，这一夜不做。
         2. Kario 起来以后，USB 控制台里：`cat /proc/cmdline` 里要有 `kario.alctest=1`（没有：起来的是刷进去的内核，回第 1 步）；`dmesg | grep -E 'ALC|bcm.voter|qcom.stats' > /var/lib/kario-test/alc-dmesg.txt`（补丁只在投票出错时写一行 `Error sending ALC … RPMH request`；有这一行就是那一票没投上，照样做完，记下）；`lsmod | grep qcom_stats`、`ls /sys/kernel/debug/qcom_stats` 和第 7 步那一夜一样（`qcom_stats` 是 userdata 里的模块，测试内核和它是同一个构建目录的密钥）；`grep -H . /sys/kernel/debug/qcom_stats/aosd /sys/kernel/debug/qcom_stats/cxsd > /var/lib/kario-test/alc-before.txt`。
         3. 第 1 步，第 6 步（熄屏一分钟的快照）也做一次，然后第 2、3 步，和第 7 步那一夜一样设好、一样放（7 小时以上，插着 SIM 卡，同一个 Wi-Fi）。这一夜别靠这台手机的闹钟起床（第 14 步）。夜里重启过就又回到了 018 的内核：早上 `cat /proc/cmdline` 没有 `kario.alctest=1`，或 `uptime` 比这一夜短；记下，这一夜的数不算。
         4. 早上插回电脑：先 `cat /proc/cmdline; uptime`，再 `grep -H . /sys/kernel/debug/qcom_stats/aosd /sys/kernel/debug/qcom_stats/cxsd > /var/lib/kario-test/alc-after.txt`，然后第 3 步的 `phone-dev standby-report -hours N`。发回：两夜的待机报告（屏幕上的文字和压缩包，第 7 步那一夜的和这一夜的）、`alc-before.txt`、`alc-after.txt`、`alc-dmesg.txt`。最后 `reboot`，手机回到 018。
         5. 看（[28](28-battery.md) §5.2），两夜并排：`SoC sleep (qcom_stats) at the first and the last line` 那张表里 `aosd`、`cxsd` 的 `Count` 从几到几（017b 是 0 到 0；动了，挡着的就是 `ALC` 那一票：Auer 的一加 6 一夜 139 次挂起进了 CX 塌缩），表下的 `The SoC reached neither …` 还在不在；`by state` 一行挂起时的 mA（017b 33.3 mA，一加 6 撤了以后约 27 mA）；`On battery` 的 `level` 一行一天掉百分之几；`Never asleep in these hours: …`（ADSP 一直醒着时 `cxsd` 也可能还是 0，第 8 步）。两夜只差内核里这一票。交给机主：两夜挂起时各几 mA，`aosd`、`cxsd` 动没动，一天各掉几 %。
     12. **ADSP 为什么醒着：一步两分钟分开**（2026-12-15 加，[39](39-oneplus-6t.md) §16.16「报告 018 的 24 小时」第 3 条；**未上真机**）：另找时间，插着线（bring-up 的唤醒锁让手机醒着；ADSP 睡不睡和手机挂不挂起无关），没在通话、没在放音，亮屏熄屏都行。拆了的到重启都回不来：做的时候没有声音、电话也没有声音，做完 `reboot`。USB 控制台里：

         ```
         T=/var/lib/kario-test; A=/sys/kernel/debug/qcom_stats/adsp
         s() { { date +%T; echo "== $1"; grep -H . $A; } >> $T/adsp-bisect.txt; }
         s start; sleep 120; s 'nothing changed'
         ```

         两次的 `Count` 一样、`Last Entered At` 比 `Last Exited At` 小：ADSP 醒着，往下做；`Count` 涨了：它这会儿在睡，记下，这一步不做。下面每做一步就 `sleep 120; s '<这一步>'`；哪一步之后 `Count` 涨了（ADSP 睡下了），停在那一步，后面的不做：
         1. 关蓝牙：设置 › 蓝牙关掉（设置用不了时：`grep -H . /sys/class/rfkill/rfkill*/type` 找出 `bluetooth` 的 `rfkillN`，`echo 1 > /sys/class/rfkill/rfkillN/soft`）；`sleep 120; s 'bluetooth off'`。涨了：再打开蓝牙，`sleep 120; s 'bluetooth on'`，看它是不是又不睡了（`Count` 不涨、`Last Exited At` 比 `Last Entered At` 大）。
         2. 拆声卡：`ls /sys/bus/platform/drivers/msm-snd-sdm845/` 里有 `sound`，`echo sound > /sys/bus/platform/drivers/msm-snd-sdm845/unbind`；`sleep 120; s 'sound card unbound'`。
         3. 拆声卡的 SLIMbus 控制器：`echo 171c0000.slim-ngd > /sys/bus/platform/drivers/qcom,slim-ngd-ctrl/unbind`；`sleep 120; s 'slimbus unbound'`。
         4. `dmesg > $T/adsp-dmesg.txt`，`reboot`。发回 `adsp-bisect.txt`、`adsp-dmesg.txt`，记下蓝牙原来开没开、连没连设备。

         哪一步让 ADSP 睡下，嫌疑就是它；三步都没有：第 8 步（停 ADSP 一个小时）看 `aosd`、`cxsd` 和挂起时的 mA。
     13. **UFS 修了没有**（2026-12-15 加，[39](39-oneplus-6t.md) §16.16「报告 018 的 24 小时」第 1 条；**未上真机**）：2026-12-15 以后的镜像，待机报告 `At the last suspend` 那一节的 `Crystal (XO) clocks held … (…; enable counts in brackets)` 里每个时钟后面括号里是它开着的计数。018 的内核上 `bi_tcxo` 随挂起涨（018 开机 35.7 小时是 1774），那一节还有一行 `Crystal clocks enabled more often than disabled (…): bi_tcxo N (up M in K suspends)`：这一行在，就是 [39](39-oneplus-6t.md) 说的 UFS 的错；第 019 轮刷的还是 018 的内核，这一行应该在，先看它。睡眠测试内核那一夜（2026-12-16 起；kario-bsp 的 `linux-sdm845-sleeptest`：第 11 步的测试内核再多三个补丁，UFS 的上游 `f07317a8d57f`、PDC 的补丁和 `rpmh` 的补丁；启动镜像 `boot-oneplus-fajita-sleeptest.img`，和 019 的镜像一起发，旁边写着 sha256，命令行多一个 `kario.sleeptest=1`；只 `fastboot boot`，**不刷**；第 11 步那一夜以后另找一夜，照第 11 步的第 1–5 小步做，处处把 `alctest` 换成 `sleeptest`：镜像、`/proc/cmdline`、文件 `sleep-before.txt`、`sleep-after.txt`、`sleep-dmesg.txt`，dmesg 的过滤用 `'ALC|bcm.voter|qcom.stats|rpmh'`）：开机几个小时 `bi_tcxo` 括号里的计数还是个位数（修复集第 18 项：修了 8，没修 37），每次挂起都一样，`Crystal clocks enabled more often than disabled …` 那一行没有（有：记下它的 `bi_tcxo N (up M in K suspends)`，修复没起作用）。第 7 步那一夜（刷进去的 018 内核）和第 11 步那一夜（`boot-oneplus-fajita-alctest.img`）这一行应该在，`bi_tcxo` 随挂起涨（018 开机 35.7 小时是 1774）。睡眠测试内核那一夜手机不理人或者起不完（屏幕不亮、USB 控制台没了）：长按电源键到它重启，起来的是刷进去的内核，记下时间；有了 `rpmh` 的补丁，一个 RPMh 请求等不到 TX done 时发它的代码就一直等，不再报错返回，也没有什么会自己让手机重启。`sleep-dmesg.txt` 里的 `rpmh: no TX done after 10000 ms for addr …, waiting` 是补丁等到了的晚回答，发回。那一夜的报告里看 `aosd` 的 `Count` 动没动（动了：挡着 AOSS 睡眠的就是它；还是 0：还有别人要着晶振：ADSP 还醒着时（`Never asleep in these hours: adsp`）它也要着，先照第 12 步让它睡下；再看 `xo_clocks.txt` 里不带 `_ao` 的，`rf_clk2` 见第 15 步）。2026-12-15 以前的 `power.jsonl` 没有计数，报告照旧只列名字。
     14. **两个测试内核的那一夜：闹钟和电源键准不准**（2026-12-15 加，和第 11 步那一夜、第 13 步睡眠测试内核那一夜一起看；**未上真机**）：第 11 步的内核（`boot-oneplus-fajita-alctest.img`）上，PMIC 的中断（电源键、RTC 闹钟、充电器插拔）不经 PDC，SoC 睡到 CX 塌缩以后可能晚几分钟才到（[39](39-oneplus-6t.md) §16.16「要内核、固件做的」第一项）；睡眠测试内核（`boot-oneplus-fajita-sleeptest.img`）有 PDC 的补丁，它上面应该准。两夜都**别靠这台手机的闹钟起床**，也别等要紧的电话（来电走基带，会不会也晚不知道）。早上看待机报告 `Wakes:` 下面 `RTC` 那一行：睡眠测试内核上应该是 `RTC N of these wakes at the time the Shell set, the latest … after it`，最晚几秒（018 是 0.6–2.5 秒），按电源键 1 秒左右屏幕亮；`RTC K of N of these wakes 1.0 min or more after the time the Shell set (the latest …): alarms ring late …` 是晚了：记下最晚几分钟，睡眠测试内核上再记下 `ls /proc/device-tree/*/spmi@c440000/ | grep interrupts` 的输出（应该是 `interrupts-extended`）。早上第一次按电源键时数一数屏幕几秒亮，记下。第 11 步的内核晚了：没有 PDC 的补丁它不能做默认；睡眠测试内核也晚了：光有 PDC 的补丁不够，睡到 CX 塌缩的内核都不能做默认。
     15. **Wi-Fi 关着时谁要着晶振**（2026-12-15 加，和第 9 步一起看；**未上真机**）：第 9 步的报告里 `Crystal (XO) clocks held` 那一行 `rf_clk2` 应该没有了（Wi-Fi 开着时 ath10k 一直要着它）；和第 7 步比 `aosd`。UFS 没修时 `bi_tcxo` 先挡着，`aosd` 总是 0，看不出 `rf_clk2` 挡不挡：这一步等 UFS 修了的内核再做一次才有意思。
     16. **第 019 轮发回什么、预计什么数**（2026-12-15，**估计**）：
         - 发回：第 7 步那一夜（能放 24 小时更好）的待机报告（屏幕上的文字和压缩包；2026-12-15 以后的镜像压缩包的 `raw/` 多了 `rfkill.txt`：蓝牙、Wi-Fi 的开关，`asoc.txt`：声卡和每个部件的偏置，`Off` 以外的是还有一路声音开着）；第 12 步的 `adsp-bisect.txt`、`adsp-dmesg.txt`；有测试内核时第 11、14 步的；记下蓝牙开没开、连没连设备、Wi-Fi 是几 GHz。
         - 018 的内核、2026-12-15 以后的 Kario（只多记了东西，耗电不变）：和 018 一样，挂起时约 37–38 mA（插着卡、Wi-Fi 开着），一天约 32 %，`aosd`、`cxsd` 0；报告里多两行：`Crystal clocks enabled more often than disabled …: bi_tcxo …`（第 13 步）和 `RTC … wakes at the time the Shell set, the latest 2–3 s after it`。
         - 第 12 步关了蓝牙 ADSP 就睡下的话，下一夜蓝牙关着再量一次第 7 步：ADSP 的票没了，`cxsd` 还挡在 `ALC` 和 UFS、显示的票上，预计还是 0，挂起时少多少 mA 不知道。
         - 第 11 步的测试内核（撤 `ALC`）：ADSP 还醒着时 `cxsd` 多半还是 0；蓝牙关着、ADSP 能睡的一夜换测试内核，预计 `cxsd` 动，挂起时降到约 27 mA（Auer 的一加 6）。
         - 睡眠测试内核那一夜（第 13 步，`boot-oneplus-fajita-sleeptest.img`）：每次挂起 `bi_tcxo` 都是个位数，没有 `Crystal clocks enabled …` 那一行；`RTC` 那一行准（最晚几秒）；ADSP 还醒着时 `aosd`、`cxsd` 多半还是 0，挂起时的 mA 和第 11 步那一夜差不多；ADSP 睡得下时（关蓝牙，第 12 步）预计 `aosd`、`cxsd` 都动，挂起时 15–25 mA（第 18 项全部补丁约 26 mA）。
         - UFS 修了、ADSP 睡了、`ALC` 撤了：`aosd` 也动，挂起时 15–25 mA（修补集 18 全打上约 26 mA，安卓 10–25 mA）；按 2766 mAh 只待机约 4.1–6.9 天，轻度使用（一天 239 mAh）约 3.0–4.2 天（[39](39-oneplus-6t.md) §16.16 的表）。
   - 手机照机主 008 那一夜的样子：SIM 卡插着、注册上了（状态栏有信号）、移动数据开着、连着 Wi-Fi；电量 90 % 以上；没在通话、没在放音；不装自测的应用。记下：哪家运营商、Wi-Fi 是 2.4 还是 5 GHz（不写网络名）、蓝牙开没开、连没连设备。
   - 拔线前，电脑上（`W` 照 [39](39-oneplus-6t.md) §13.5）：`$W push setup facts`。然后 USB 控制台里：

     ```
     T=/var/lib/kario-test
     { date; cat /sys/power/mem_sleep; ls /sys/kernel/debug/qcom_stats /sys/kernel/debug/pm_genpd; grep -H . /sys/class/power_supply/*/charge_now /sys/class/power_supply/*/current_now; cat /sys/bus/rpmsg/devices/*IPCRTR*/power/wakeup; systemctl show -p NRestarts ModemManager iwd; journalctl -b -u ModemManager --no-pager | grep -c 'Scheduled restart job'; journalctl -b -u iwd --no-pager | grep -c 'Scheduled restart job'; tail -n 1 /var/lib/phone/power.jsonl | cut -c 1-100; } > $T/night-check.txt 2>&1; cat $T/night-check.txt
     ```

     应该看到：`mem_sleep` 是 `[s2idle]`（sdm845 的主线内核只有它，[39](39-oneplus-6t.md) §16.16）；`qcom_stats` 下有 `aosd`、`cxsd`、`ddr` 和 `adsp`、`cdsp`、`modem`、`slpi` 这些（没有这个目录：内核里没有 `qcom_stats`（`CONFIG_QCOM_STATS`，2026-11-28 才加）或 debugfs 没挂上；记下，照样做下去，表里只少 SoC 那一节）；电池的 `charge_now` 是个数（表里的 mA 由它前后的差算，6T 的电量计 bq27411 每次读都去芯片里读）；基带通道是 `enabled`；两个 `NRestarts=` 是 0，后面两个数也是 0：ModemManager、iwd 这次开机自动重启的次数（ModemManager 的不是 0：它在崩溃重启，报告 009 §1 那样，记下数）。崩溃数日志里的，不数 `NRestarts`：ModemManager 占着总线名字一分钟后 telephonyd、iwd 跑满一分钟后 Shell 就让 systemd 把它们的 `NRestarts` 设回 0（[17](17-app-sandbox.md) §5.6），一分钟以前的崩溃那里就看不到了；systemd 每次自动重启都在日志里写一行 `Scheduled restart job, restart counter is at N.`，设回 0 也不删（ModemManager 的重启次数本节、§14.20、§14.26、§14.30 都这样数）；`power.jsonl` 最后一行的 `"t"` 在几分钟以内（插着线醒着，每 5 分钟一行）。
   - 电脑上 `$W power-start`；拔掉线；按电源键熄屏；屏幕朝下放一夜，不碰它。记下拔线的时刻和状态栏的电量。
   - 早上：先按电源键，记下状态栏的电量和时刻，再插回电脑：

     ```
     $W power-stop power-report collect
     ```

     `power-stop` 写 `power.txt`（前后的快照、`suspend_stats`、Shell 每次睡、醒的日志，最后是电量日志从 `power-start` 起的表），`power-report` 把同样的表写进 `power-report.txt`，并把日志本身（`power.jsonl`、有的话 `power.jsonl.1`）拷进结果目录，`collect` 都取回电脑（`build/phone/oneplus-fajita-t9/results/`）。再在 USB 控制台里只数数、不拷原文：`systemctl show -p NRestarts ModemManager iwd`，`journalctl -b -u ModemManager | grep -c core-dump`，`journalctl -b -u ModemManager | grep -c 'Scheduled restart job'`，`journalctl -b -u iwd | grep -c -i connected`，`journalctl -b -u iwd | grep -c 'Scheduled restart job'`（ModemManager、iwd 重启了几次，夜里的也在内，它们的 `NRestarts` 不再留着这些），写进 `$T/night-check.txt` 后面。
   - 看 `power-report.txt`（每一节是什么，[28](28-battery.md) §5.1）：
     - `Time`：挂起占九成以上才对。`Suspends:` 7 小时至少 28 次（最迟 15 分钟一次例行唤醒）；`median … asleep` 只有几秒到几十秒，就是有东西一直在叫醒它（看 `What woke the phone`）。
     - `Battery` 的 `suspended` 一行的 mA：30 mA 以下是 SoC 睡到了底；40–60 mA 是 postmarketOS 在主线上量的水平，SoC 没进最深的睡眠（`SoC low-power modes` 一节 `aosd`、`cxsd` 是 0 %）；80 mA 以上是有东西没睡（`Regulators on at the last suspend` 里有没有 `cam_vaf`，`Devices runtime-active at the last suspend` 里有什么）。`awake, screen off` 一行的时间和 mA：醒着熄屏花了多少（[39](39-oneplus-6t.md) §16.16 的估算就看它）。`8 hours …` 两行直接对得上机主的「一夜掉几 %」。
     - `What woke the phone` 和 `the modem's wakeups: N, Wi-Fi's: N`：每小时几次（N 除以挂起的小时数）。基带每小时几十次以上，就是 [39](39-oneplus-6t.md) §16.16 说的 QMI 通告和移动数据的包。
     - `Network`：`wlan0` 一行的 `down over a suspend` 是「x of y」，x 和 y 差不多，就是 Wi-Fi 每次挂起都断开（[39](39-oneplus-6t.md) §16.16）。
     - `Awake with the screen off, by what the Shell said kept it awake`：除了 `just woke` 以外的大头（`app … awake`、`suspend failed`、`sleep off`）。
     - `Services by CPU time`、`Apps …`：一夜里谁用了几分钟以上的 CPU（ModemManager、iwd、telephonyd……）。
     - `Time at each frequency while awake`（2026-11-30 以后的镜像）：照 [45](45-6t-checklist.md) §14.57 第 2 步看。
     - `Suspend failure:` 有的话，整行抄下（设备名、步骤、错误号）。
   - 旧镜像（没有 `phone-powerlog`）：`$W power-start`、`$W power-stop` 照样有前后的快照、`suspend_stats` 和 Shell 的 `sleep:` 日志，`power-report` 说 `this image has no phone-powerlog`，不用管；`power.txt` 里找 `sleep: …; sleep off`（旧的 Shell 一次挂起失败就不睡了，[39](39-oneplus-6t.md) §16.16）。
   - 日常镜像（另一夜，`PHONE_BRINGUP = "0"`，没有 USB 控制台）：照用户那样设好（SIM、Wi-Fi、移动数据），设置里打开开发者模式（[27](27-usb-typec.md) §4），插上电脑、信任它，拔掉线、熄屏放一夜。早上先看电量，再插上电脑，`kario device bugreport`：压缩包里的 `power/report.txt` 是整份日志的表，`power/power.jsonl` 是日志。只要这一夜的表：电脑上在这棵树里 `go run ./cmd/kario-system phone-powerlog report -since 2026-11-29T23:30:00+08:00 power/power.jsonl.1 power/power.jsonl`（时刻换成拔线的时刻，带时区；没有 `.1` 就不写它）。
   - 记到：[39](39-oneplus-6t.md) §16.16 末尾的表（实测的数，写「实测」和镜像）；交给机主：一夜几小时、掉了几 %、挂起时几 mA、醒着熄屏占多少时间和几 mA、基带每小时叫醒几次、Wi-Fi 是不是每次挂起都断。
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
   - 看：`PM: suspend exit` 到 `power key: from the renderer` 隔多久（内核恢复加渲染器读到键），到 `panel: on in N ms`（面板），再到亮屏；有没有 `flip_done timed out`（正好 10 秒的那种，显示链路的问题）；有 `turning it off and on again` 的话写下来（面板第一次没出画面，Shell 又开了一次，[39](39-oneplus-6t.md) §16.12）。
   - 记下：按下到亮屏几秒（3 次），大头在哪一段。[39](39-oneplus-6t.md) §16.9 的「约 10 秒」量的是 USB 和 SSH 回来，这一次量的是屏幕。
5. 霍尔传感器（有磁吸保护套或磁铁时）：盖上，手机照样会睡（不因为盖上就不睡，也不因为盖上就马上睡）；睡着以后打开保护套：屏幕亮不亮、几秒（gpio-keys 设备树里是唤醒源，打开保护套亮不亮屏看 Shell，**未核实**）。
6. 记到：[28](28-battery.md) §5 表「挂起」一行和 §1 表「来电、闹钟、插上电源」一行的状态；[39](39-oneplus-6t.md) §8 的「休眠」一行；[39](39-oneplus-6t.md) §16.12 的唤醒源表（实测的写「实测」）；第 2 项的数记到 [39](39-oneplus-6t.md) §16.16 末尾的表；一夜掉了几个百分点、几小时，交给机主。
- 不要：插着 USB 线量一夜的耗电（锁持着，手机不睡）；把 `<no answer in 2 s>` 当作坏了（第 1 项）；睡着时连按电源键（第 4 项一次按一下）。

### 14.20 接不了、打不出：q6voiced、服务的顺序和一通电话的日志（q6voiced 和第一通电话的改法报告 008、009 上了真机；下面另写着的**未上真机**）

007 镜像（main）上来电界面出来了，接不了，拨出也不通。日志里 q6voiced 开机时退出（`Connection error: Did not receive a reply`），systemd 重启五次以后放弃；没有它，DSP 里通话的声音通路（q6voice PCM）不开，基带接通了两边也听不见。原因（QEMU 上复现了，见下一段）：上游的 unit 是 `DynamicUser=yes`，只有 `Requires=dbus.service` 没有 `After=`。Kario 的系统总线是 dbus-daemon，systemd 启动它时给 `SYSTEMD_NSS_DYNAMIC_BYPASS=1`（免得总线和 nss-systemd 互相等），所以 dbus-daemon 查不到任何动态用户；认证时它要查连接者的组，查不到就拒绝、断开，libdbus 报 `Did not receive a reply`，总线起来以后的重启也一样。不是缺 nss-systemd：镜像的 `nsswitch.conf` 是 `passwd: compat systemd`，root 和 `messagebus` 都查得到动态用户，只有总线进程查不到。以前 postmarketOS 的镜像用 dbus-broker，它从套接字拿连接者的组、不查用户，q6voiced 在跑。现在：q6voiced 用自己的系统用户 `q6voiced`（`audio` 组）跑，排在总线和 ModemManager 后面，由 `q6voiced-wait` 等到 ModemManager 在总线上再启动（等的是什么写进日志，变了才写一行），失败后一直重启，越来越慢（2 秒到 60 秒），不放弃。ModemManager、rmtfs、tqftpserv、phone-telephonyd 也改成不放弃。接听、拨号失败不再没声音：telephonyd 的日志有 `phone-telephonyd: call cN failed: <原因>`，屏上是「通话失败：<原因>」（不在通话界面时 Shell 说），接了还没接通时电话应用写「正在接听…」。

QEMU 上（qemuarm64 的镜像加测试用的 unit，内核参数 `systemd.wants=` 开机启动）：`DynamicUser=yes` 的服务（加不加 `Group=audio` 都一样）连系统总线报 `Did not receive a reply`，静态用户 `messagebus` 连得上；dbus-daemon 的环境里有 `SYSTEMD_NSS_DYNAMIC_BYPASS=1`。换成 6T 镜像里的 q6voiced 程序（`-cpu max`）：上游的 unit 重启五次以后放弃，错误和 007 一样；加上 Kario 的 drop-in（`q6voiced` 用户）一直在跑，没有重启，等着 ModemManager。以后的镜像不会再带这种服务：构建时 `phone-svcusers.bbclass` 查开机会启动的每个服务（`.wants`、`.requires`、D-Bus 激活、2026-12-16 起还有 udev 规则的 `SYSTEMD_WANTS`，套接字、定时器、路径单元带起来的），系统总线是 dbus-daemon 时用 `DynamicUser=` 的（有同名静态用户的除外，systemd 直接用那个用户），和 `User=`、`Group=` 不在镜像的 `/etc/passwd`、`/etc/group` 里的，都让 `do_image_qa` 失败（`service-users`；`files/phone-svcusers-check.py`，`yocto/svcusers-test.py` 测它，`make test`、CI）。修好以前的代码构建的三个 6T rootfs 上它只报 q6voiced，QEMU 和其他镜像的 rootfs 都通过。

008 镜像上 q6voiced 一直在跑，但开机后的第一通电话两边都听不见；以后的电话、重启过 q6voiced 以后都有声音（报告 008）。第一通的日志是 `Unable to set hw params for PLAYBACK: Invalid argument` 和 `Failed to open rx`。原因（读内核、UCM 配置和 q6voiced 的代码推出来的，**未在真机上核对**）：q6voiced 打开语音 PCM（`hw:0,6`）时，DSP 把声音送到听筒走的 SLIMbus 口，这个口用 codec 的哪条通道由 `SLIM RX0 MUX` 定；6T 的 UCM 配置里只有 `Voice Call` 把它设成 `AIF1_PB`，`HiFi` 不设，谁的关闭序列也不改回去。开机后声卡只进过 `HiFi`，通道是空的，DSP 拒绝，alsa-lib 报 `Invalid argument`。q6voiced 每次 ModemManager 说通话变成拨号中、对方振铃或接通时打开一次，失败了关掉，不再试（来电只有接通那一次）；它听 ModemManager，audiod 听 telephonyd（telephonyd 再听 ModemManager），所以 q6voiced 总比 audiod 换到 `Voice Call` 早一步。第一通里 audiod 换过 `Voice Call` 以后通道一直设着，所以以后的电话和重启了的 q6voiced 都打得开。现在：audiod 开机后第一次启动时经过 `Voice Call` 再设 `HiFi`（[20](20-audio.md) §10），第一通电话之前通道已经设好；单元测试 ✓（旧代码上会失败），报告 009 上开机后的第一通电话就有声音（听筒）。q6voiced 失败了不再试这一点没改（上游的程序，kario-bsp 里打包；给它加重试要在 kario-bsp 里打补丁）：以后别的原因让它打开失败，还是一通没声音，日志里还是那两行。

开机时谁等谁，对方晚了或不在会怎样：

| 服务 | 顺序 | 对方晚了、不在时 |
|---|---|---|
| rmtfs | 没有（`ConditionPathExists=/dev/qcom_rmtfs_mem1`） | 基带开机要读它给的文件系统；退出了每秒重启，现在不放弃，越来越慢（到 30 秒）。设备节点开机时还没有就不启动，基带起不来（007 上有） |
| tqftpserv | 没有 | 同 rmtfs；007 上一直在跑，找不到 `mcfg_hw`、`mcfg_sw` 的 `.dig` 文件是基带在问，不是错 |
| phone-qcom-uim | 在 rmtfs、tqftpserv 后，ModemManager 前 | 自己每 2 秒问一次基带，共 30 次；基带更晚、没有卡时失败退出，SIM 卡的会话没开（ModemManager 读不到卡）。以后由 phone-qcom-uim-watch 再开（§14.26；报告 011 的镜像里在跑，报告 009 的镜像里还没有它）；没有它的镜像这次开机不再试：`systemctl restart phone-qcom-uim ModemManager` |
| phone-qcom-uim-watch | 在 uim、pdc 后 | 一直跑：基带报卡槽变了时和每 60 秒看一次卡和会话，不对就开、挪、关；基带不答时下一次再看；退出了 5 秒后重启（§14.26） |
| phone-qcom-pdc | 要 uim，在它后，ModemManager 前 | uim 失败时不跑；基带不答归属网络（开机时还没注册）就没事做，原来问 10 次、ModemManager 晚 18 秒，kario-bsp 的补丁打进去以后只问一次（[39](39-oneplus-6t.md) §16.13）。kario-bsp `f18bc8c`（2026-12-05 发布）起 kario 钉的提交里有这个补丁，017 及以前的镜像问 10 次（[45](45-6t-checklist.md) §14.70）；以后插的卡由 phone-qcom-uim-watch 跑 pdc-select（问 10 次） |
| ModemManager | 在 uim（和 pdc）后 | 基带在 QRTR 上出现以前 `mmcli -L` 是空的，它自己等；起来以后至少 4 秒才建基带（为 USB 基带一个个出来的口等的），补丁 0014 让 QRTR 加 IPA 网口的基带不等（[45](45-6t-checklist.md) §14.70）；原来只在崩溃时重启、五次放弃，现在失败就重启、不放弃（2 秒到 60 秒）。007 上开关飞行模式时、008 的试用镜像开机时（两次）它崩过（`SEGV`），重启后好了；原因和补丁见下面的「ModemManager 的崩溃」。插拔 SIM 卡时它删掉基带再建一个，两张卡时以前大约每 17 秒一次（§14.26） |
| phone-telephonyd | 在 ModemManager 后（`Wants=`） | 跟着 ModemManager 的总线名字：不在时日志 `ModemManager is not available …; waiting for it`，没有基带时 `ModemManager has no modem yet`，拨号回 `ModemManager is not running` 或 `ModemManager has no modem yet`（紧急号码不拒，等基带来了就拨，最多 30 秒，§14.26）；ModemManager 回来了自己接上；失败后重启不放弃。基带被删掉时状态留着等下一个，最多 30 秒（§14.26）。后两句 Shell 说成「没有电话服务」（[39](39-oneplus-6t.md) §16.13） |
| q6voiced | 在总线、ModemManager 后 | `q6voiced-wait` 每 2 秒问一次总线 ModemManager 在不在；q6voiced 只听通话的信号，ModemManager 重启以后照样收得到；失败后重启不放弃。语音 PCM 在通话状态变了时打开一次，打不开不再试，所以声卡要在通话之前就能打开它（上一段） |
| 81voltd | 在 ModemManager、uim、pdc 后 | 失败 5 秒后重启（碰不到 10 秒五次的限制） |
| phone-smsd | 不等 telephonyd（2026-11-29 起，[39](39-oneplus-6t.md) §16.13） | 会话是它自己的，开机就能读；每 0.5 秒连一次 telephonyd，没确认的短信 telephonyd 留着；失败 1 秒后重启，不放弃 |
| phone-display（Shell） | 在套接字、pushd、iwd、bluetooth 后；要 telephonyd、smsd（`Wants=`）但不等它们（2026-11-29 起，[39](39-oneplus-6t.md) §16.13） | 状态栏「无服务」，每 0.5 秒连一次 telephonyd，连上了照常；紧急号码提示「没有电话服务」。渲染器退出时 Shell 再起它，起不来时 Shell 失败退出；Shell 失败了 1 秒后重启，一直失败时间隔到 5 秒，不放弃；它要的服务也不放弃 |
| phone-audiod 的通话路由 | 套接字激活（Shell 启动时第一次连它） | 开机后第一次启动经过 `Voice Call` 设 `HiFi`，设不了时写 `phone-audiod: call verb: …`；自己连 telephonyd，连不上每 0.5 秒再连；telephonyd 晚了只是晚切 UCM；切的错误写 `phone-audiod: call routing: …` |

phone-qcom-abslot、phone-qcom-btaddr 和基带无关。

在手机上（USB 控制台的 SSH，[39](39-oneplus-6t.md) §7）：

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
   - 证实：`systemd-run --pipe --wait -p DynamicUser=yes -p Group=audio busctl --system status | head -n 3` 报连接的错，`systemd-run --pipe --wait busctl --system status | head -n 3` 不报。
   - 不用动态用户跑一次：`mkdir -p /run/systemd/system/q6voiced.service.d && printf '[Service]\nDynamicUser=no\nUser=root\n' > /run/systemd/system/q6voiced.service.d/50-test.conf && systemctl daemon-reload && systemctl reset-failed q6voiced && systemctl restart q6voiced`，`systemctl status q6voiced` 是 `active (running)`，然后照第 3 步打一个电话，两边听不听得见。试完 `rm -r /run/systemd/system/q6voiced.service.d && systemctl daemon-reload`。
6. LTE 上没有 IMS（main 没有 81voltd；VoLTE 见 §14.21）时，只用 2G 试一次：`mmcli -m 0 --set-allowed-modes=2g`，等注册上再照第 3 步打；试完一定改回：`mmcli -m 0 --set-allowed-modes='2g|3g|4g' --set-preferred-mode=4g`。2G 通、4G 不通：回落没有发生，记下第 2 步的 `ue mode`、`CS` 和失败那一行。
7. 008 镜像上证实第一通没声音的原因（不用新镜像）：重启手机，打电话之前 `amixer -c0 cget name='SLIM RX0 MUX' | tail -1` 应该是 `: values=0`；然后 `alsaucm -c hw:0 set _verb "Voice Call" set _verb HiFi set _enadev Speaker`（新镜像的 audiod 开机时做的就是这个），再看一次是 `: values=1`；照第 3 步打第一通，两边听得见、q6voiced 的日志里没有那两行，原因就是这个。不做 alsaucm 那一步时第一通没声音，可以再重启一次对照。
- 应该：q6voiced 开机后一直在跑；拨出、接听都通，两边听得见，开机后的第一通也是；失败时屏上和日志里有原因，不会停在来电或「正在接听…」上；中国移动的卡只有 LTE 时打电话回落到 2G。
- 记到：本节的「未上真机」和上表；[39](39-oneplus-6t.md) §8 的「通话」一行；[39](39-oneplus-6t.md) §16 的实测记录（哪一步、原因那一行）；[04](04-ui-language-telephonyd.md) 「通话」一条。
- 不要：拨紧急号码；改了允许的制式不改回去；把 `/run` 下的试用设置当成修好了（新镜像里是 `q6voiced` 用户，不是 root）。

#### ModemManager 的崩溃（报告 007、008）

007 上开关飞行模式时，008 的试用镜像开机时（两次，相隔 21 秒），ModemManager 死于 `SEGV`（`code=dumped, status=11/SEGV`），systemd 重启它以后好了；它重启时 telephonyd 说 `modem … went away with ModemManager`，81voltd 跟着断言失败退出（008）。镜像里是 meta-oe 的 ModemManager 1.24.2（`mm-1-24` 分支）和 libqmi 1.38.0。交来的日志里没有 ModemManager 自己的话，也没有调用栈；三次都在承载连上、断开的时候：`rmnet_ipa0` 起来、`qmapmux0.N` 出现或消失的同一秒。上游 1.24.2 以后修了两处，都只在 main 分支上，没有进 1.24 的发布：

| 上游提交 | 问题 | 6T 上 |
|---|---|---|
| [9317cbc4](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/commit/9317cbc4702c7d6283e42a498cd9812e19eeccf3)（问题 [#1110](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/issues/1110)） | netlink 请求的回复回来时，`transaction_complete` 先把请求从表里删掉（释放了），再调它的回调：用了释放过的内存，那块内存被别人用过就是 `SEGV` | 每个承载连上时 ModemManager 经 netlink 把数据口（`rmnet_ipa0`）设成 up、设 MTU；开机时 IMS 和数据两个承载几乎同时连，请求叠在一起。和三次崩溃的时间对得上 |
| [0edcb916](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/commit/0edcb916ad2b7267caf73bbd9a31e46da0727a00) | 停下时清理承载，`mm_iface_modem_count_bearers` 数「活动的」承载只拿非复用承载的上限比，连着的复用承载一多就 `g_assert` 失败，`SIGABRT` | 6T 的 IPA 基带只有复用承载（非复用的上限是 0）：有承载连着时停 ModemManager（关机、`systemctl restart`）就会断言失败。日志里没见到（关机时的日志没留下），是读代码推的 |

现在：meta-phone 的 `modemmanager_1.24.%.bbappend` 打上这两个补丁（`Upstream-Status: Backport`）。在 1.24.2 的源码上打得上、没有偏差（`patch -F0`）；报告 009 的两个镜像（`400be56`）带着这两个，开机日志里 ModemManager 没有崩、没有重启（开关飞行模式没试）。OE 换到带这两处的 ModemManager 时，这个 append 跟着删掉（文件名只配 1.24）。

报告 009 §1（008 的试用镜像上，2026-11-28）：插上 SIM 卡以后它又崩了（重启 7 次），还是没有调用栈。插拔卡时 ModemManager 删掉基带对象再建一个（两张卡时一再重建，§14.26），上游 1.24.2 以后修了两处这时用了释放过的内存的，也打上了（0003、0004，`Upstream-Status: Backport`）：[2b1aaca4](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/commit/2b1aaca4a0f729f8a54f162ff9dc299c82162bed)（问题 [#1068](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/issues/1068)，基带拆掉以后各接口的信号处理函数还会跑）、[46a91399](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/commit/46a91399ca18e27b26e6ffc35f0b4bdf5cb14802)（问题 [#1071](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/issues/1071)，PDC 的 list-configs 指示重复来时）。Kario 自己的 0005（两张卡时第一个 active 的卡槽是基带的）、0006（QRTR 的口经节点重置）见 §14.26，`Upstream-Status: Pending`；0007–0009（熄屏时的 terse）见 [39](39-oneplus-6t.md) §16.17，0010–0012、0019–0023（定位引擎的锁、基带要时间、NMEA 的种类、SUPL、0011 和 0012 出错时的崩溃）和 Kario 自己的 0024（0011 的解锁请求没有回复时的崩溃，`Upstream-Status: Pending`）见 §14.30；0013（经 IMS 来的短信的确认）见 [39](39-oneplus-6t.md) §11.1，0014（QRTR 的基带马上探测）见 [45](45-6t-checklist.md) §14.70，0015、0016（拔卡）见 §14.26，0017、0018（紧急号码）见 [04](04-ui-language-telephonyd.md)，0025、0026（收短信这一路的日志，class 3 和不带 class 的短信存下再报）见 [45](45-6t-checklist.md) §14.66，0027（转不成 UTF-16 的短信发送失败，不发空的）见 [45](45-6t-checklist.md) §14.109，0028（卡锁着的基带也能开射频，紧急呼叫要它）见 [04](04-ui-language-telephonyd.md)「紧急号码」，0029（卡锁着、没插卡、从没启用过的基带也接通话状态的指示，紧急呼叫的对方响铃、接听、挂断才报得出来）也见那一条。二十四个补丁按 `SRC_URI` 的顺序在 1.24.2 上一起打得上，编译通过（§14.30），0025、0026 接着也打得上（`yocto/mm-sms-test.py`，[45](45-6t-checklist.md) §14.66），0028、0029 也是（2026-12-15，`patch -F0`，没编译；0029 **未上真机**）；报告 011 的镜像（`bd0a31d`）带着前十二个，开机日志里 ModemManager 没有崩、没有重启，插拔卡、开关飞行模式时**未上真机**；崩溃是不是这几处，要调用栈才知道（下面第 3 步）。没拿的：MR !1504（双卡的卡槽，没合并，要 libqmi 的新接口），问题 #1128（LOC 指示的竞争让探测停 20 秒，没合并），225e66fe（systemd 的 `KillMode=mixed`，和崩溃无关）。main 上 1.24.2 以后还修了一处 polkit 在挂起以后的问题（f994d606），只在 ModemManager 自己处理 logind 的挂起时有关；Kario 挂起是直接写 `/sys/power/state`（`hal/pm`），没拿。

在手机上（崩溃的镜像和新镜像各做一次）：

1. `ModemManager --version`：`1.24.2`。
2. `journalctl -b -u ModemManager --no-pager | grep -E 'code=(dumped|killed)'`：新镜像开机、开关两次飞行模式以后应该没有；`journalctl -b -u ModemManager --no-pager | grep -c 'Scheduled restart job'` 是 0（这次开机 ModemManager 自动重启的次数；不看 `NRestarts`，新镜像上 telephonyd 一分钟后就让它回到 0，§14.19 第 2 项）。
3. 有崩溃时要调用栈：`coredumpctl list ModemManager`；列得出来就 `coredumpctl info ModemManager --no-pager > /tmp/mm-core.txt`，把 `Stack trace` 一段发过来（删掉号码、IMEI、IMSI 和地址）。`coredumpctl` 没有，或者 `No coredumps found`：`cat /proc/sys/kernel/core_pattern` 和 `systemctl show ModemManager -p LimitCORE` 抄下来（2026-12-15 以后的镜像上应是 `|/bin/false` 和 `LimitCORE=0`：服务都不留 core，没有调用栈可取，只有第 4 项的日志，[17](17-app-sandbox.md) §5.6）。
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

在手机上（USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；第 2 步的手工绑定只在 008 的镜像上要）：

1. `systemctl status phone-qcom-pdc 81voltd --no-pager`：pdc 跑完一次就退出（`inactive (dead)`，上次是 `status=0/SUCCESS`），81voltd 是 `active (running)`。`journalctl -u phone-qcom-pdc --no-pager`：中国移动的卡第一次开机有 `pdc-select: … is active`（或 `… is Active already`），是带 `CMCC` 的配置；以后的开机是 `… was dealt with at an earlier boot (…)`，括号里是当时激活的配置。`the modem holds …` 几行列着基带里有哪些配置。
2. `/usr/libexec/phone-telephonyd/ims-status; echo $?`：`registered` 和 `0`。008 镜像上是 `InvalidOperation` 和 `1`（没绑定，见上），手工绑定了问：`qmicli -p -d qrtr://0 --client-no-release-cid --imsa-bind=0` 应该说 `IMSA bind successful`，下面有 `CID: '<数>'`；接着 `qmicli -p -d qrtr://0 --client-cid=<那个数> --imsa-get-ims-registration-status`，`Status:` 一行就是注册状态（这一次退出时放掉客户端）。绑定被拒时先放掉：`qmicli -p -d qrtr://0 --client-cid=<那个数> --imsa-noop`，再用 `--imsa-bind=1` 试一次；两次的输出都原样抄下来，记下哪个值行。问不到注册时照 §14.6 第 4 步查 81voltd 的日志和它开的承载。
3. `journalctl -b -u phone-telephonyd --no-pager | grep -i ims`：有 `IMS registration from …` 和 `IMS (VoLTE) registration: registered`。
4. 拨第二部手机和 10086：IMS 注册了应该接通，`mmcli -m 0` 的 `access tech` 一直是 `lte`（走的 VoLTE，不是回落）；两边听得见（§14.20 第 3 步）。没注册时：屏上「通话失败：VoLTE 未注册」，日志里有上面那两行，把它们和 `ims-status` 的输出抄下来。
5. 状态栏和设置：第 2 步是 `registered` 时，状态栏 4G 左边有「VoLTE」，「设置 › 移动网络」最后一行「VoLTE」写「已注册」；不是时没有这个标志，那一行写着同一个状态（未注册、正在注册…、受限）。拍一张状态栏的照片。
- 应该：IMS 注册上；LTE 上打得通、接得了；注册不上时屏上说「VoLTE 未注册」，不是光说失败；状态栏的 VoLTE 标志和设置里的那一行跟 `ims-status` 说的一样。
- 记到：本节的「未上真机」；板子文件 `unverified` 里的 `ims`（注册上、打通了才拿掉：注册报告 009、011 上了，第 4 步的 `access tech` 没记过）；[39](39-oneplus-6t.md) §8 的「通话」一行；[04](04-ui-language-telephonyd.md) 「通话」一条。
- 不要：拨紧急号码；手工换过配置以后把结果当作 pdc-select 选的（它对一张卡只处理一次，`/var/lib/phone-qcom` 里记着）。

### 14.22 和安卓按键机并排比（整机；**未上真机**）

这台 6T 跑 Kario，对面是一台现在卖的安卓按键机（多亲 J36）和第二台刷了 LineageOS 的 6T：同一个人做同样的七个任务，另一部手机以每秒 240 帧录下来；帧时间、启动、内存各用各的工具量；24 小时待机两台并排；数排进同一张表。要买的、公平的规则、每个数怎么取都在 [40](40-testing.md) §9。Kario 这一半是一条命令：`tools/android-compare/kario-half.sh --sku oneplus-fajita-t9 --whole`（经套件跑 `facts`、`--play tools/android-compare/tasks.play perf`、重启静置以后的 `mem`，再写表），人做的任务是 `… tasks mem-apps table`，待机是 `… standby-start`、`… standby-stop table`。

- 记到：`build/android-compare/` 整个目录（每一边一个子目录，`table.md` 是并排的表）交给机主；本节和 [40](40-testing.md) §9 的「**未上真机**」。
- 不要：在 chroot 里量待机（Nura 管电源）；插着 USB 线量待机；待机时让聊天示例连手机自己身上的模拟服务器（消息不走射频，[40](40-testing.md) §9.7）。

### 14.23 通话中挂断和触摸：「挂断」随时点得到，电源键结束通话（报告 008 §1.2、017 §9.1；报告 009 上了真机：那时默认开的电源键挂断、按住屏幕打开触摸 10 秒都对；点「挂断」挂断、ModemManager 经 QRTR 挂断**未上真机**）

报告 008：不接键盘的 6T 上通话中所有触摸都不算，只能等对方挂断。之后贴着耳朵（听筒出声）时触摸不算、按一下音量键或按住屏幕一秒才打开，电源键挂断默认开。报告 017 §9.1：机主接起的一通、拨出还在振铃的一通都挂不断，`phone-telephonyd` 里两通都是 `ended (remote)`，一次本机挂断也没有：点「挂断」也是被挡住的触摸，根本没到 telephonyd（那次的 shell.log 重启后没了，只剩滑动的几行）。现在（[19](19-core-apps.md) §5.6）：每台有触摸屏的手机上，拨号中、对方振铃、通话中、保持时，点通话界面的「挂断」按钮或软键栏中间的「挂断」都马上挂断，贴着耳朵也算（手指不动、四秒内松开）；2026-12-14 起没有距离传感器的手机通话中没有贴耳的规则（报告 018 §4.3，[45](45-6t-checklist.md) §14.111）：6T 上别的触摸也照常，音量键直接调音量；有距离传感器的手机上别的触摸贴着耳朵时照旧不算；「按电源键挂断电话」和安卓一样默认关，要用在设置 › 辅助功能里打开。telephonyd 每次本机挂断都在日志里先写 `call cN: hanging up (<状态>)`。不改板子、机型和内核文件。

- 跑：用合并了这一项的镜像（018），不接蓝牙键盘，插着能打电话的卡，另有一部手机；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）。开始前记下 `ssh root@172.16.42.1 date -u`。
  1. 接起的来电：另一部手机打来，点「接听」。通话界面「挂断」按钮下面没有「贴着耳朵时只有「挂断」能点：……」（6T 没有距离传感器，2026-12-14 起），也没有「按电源键挂断」。通话 5 秒以上，点「挂断」。
  2. 拨出、对方还没响：在电话里拨另一部手机，界面是「正在呼叫…」、另一部手机还没响时马上点「挂断」。
  3. 拨出、对方振铃：再拨，另一部手机响起来、界面是「对方振铃…」时点软键栏中间的「挂断」。
  4. 保持：再拨通，点左软键「选项」›「保持」（不用先按音量键）；界面是「已保持」以后等十几秒，点「挂断」。
  5. 贴脸：再接通一通，手机贴到耳边说 30 秒话，脸颊碰着屏幕，再拿开，看界面，点「挂断」。
  6. 电源键：设置 › 辅助功能里打开「按电源键挂断电话」，再接通：界面多一行「按电源键挂断」；屏幕亮着时按一下电源键。再关掉这一项，再接通：按一下电源键，再按一下点亮，点「挂断」。最后让它关着（默认）。
  每一步后看：`ssh root@172.16.42.1 "journalctl -b -u phone-telephonyd --since '-5 min' --no-pager | grep -E 'call c|hanging up'"` 和 `ssh root@172.16.42.1 "grep -e 'touch:' -e 'power key' /run/phone/shell.log | tail -30"`。
- 应该：第 1–4 步每一通都马上结束，另一部手机也断了（第 2 步不响或只响一下，第 3 步停止振铃）；telephonyd 先有 `call cN: hanging up (active)`（第 2 步 `dialing`，第 3 步 `alerting`，第 4 步 `held`），再有 `call cN in|out: ended (hangup)`，不是 `ended (remote)`；shell.log 里点的是 `touch: tap … : Hang up (no proximity sensor: touch in a call as outside one)`（有距离传感器的手机贴着耳朵时是 `… (at the ear the one touch that counts)`）。第 5 步：6T 没有距离传感器，脸颊碰到哪里就按了哪里，这是 2026-12-14 起的规则的代价；脸颊一直贴着（四秒以上）不会挂断，碰一下松开可能会。记下通话断没断、静没静音、保没保持、开没开免提、有没有转到后台，和那段 shell.log 的 `touch:` 行，交给机主。第 6 步打开时按电源键通话结束、屏幕还亮着（`power key: short press: the call hung up`），关着时电源键只关屏幕，通话还在。
- 改不改：有 `hanging up` 却没有 `ended (hangup)`、通话还在：交上 `journalctl -b -u ModemManager -u phone-telephonyd --since '-5 min'`（ModemManager 经 QRTR 的 `Hangup` 没挂掉；telephonyd 会接着 `DeleteCall`，看它说的错误）；没有 `hanging up`、shell.log 里点「挂断」是 `nothing (…)`：交上那几行和 `tail -20 /run/phone/gui.log`（点到的不是按钮；6T 上有 `nothing (in a call touch is off at the ear)` 就是错的，见 [45](45-6t-checklist.md) §14.111）；第 5 步贴着脸挂断、静音、保持了：交上那段 shell.log，机主决定没有距离传感器的手机要不要改回贴耳的规则，或者「挂断」改成按住或滑动（`shell/calltouch.go`）。
- 记到：本节、[19](19-core-apps.md) §5.6 的「**未上真机**」换成结果，中文和英文一起改；回复里每一步一行：日期、镜像、过不过、telephonyd 的那两行。
- 不要：在 chroot 里测（Nura 的电话栈不在 Kario 手里）；拨紧急号码；贴日志时带号码（换成 `<number>`）。
- 板子文件：6T 不用改。以后读得到距离传感器时（hexagonrpcd，[39](39-oneplus-6t.md) §10），板子文件加一个种类为 `proximity` 的 `[[part]]`（或写 `sensors = "hub"`），Shell 那边已经接好（`shell/callprox.go`）：有了它，贴耳的规则回来（读到「近」时面板关掉、什么都不按，还没读数时只有「挂断」能点）。

### 14.24 工厂模式和产线的硬件测试（**未上真机**）

产线给每台手机领设备证书之前跑的硬件测试，和只在没领证书时才有的工厂模式（[40](40-testing.md) §10，为什么安全见 [31](31-lock-and-biometrics.md) §13）。6T 的 SKU（`oneplus-fajita-t9`）：自带的键只有电源和音量（工厂画面上电源键打开、音量上通过、音量下不通过和移动），摄像头的检查是可选的（`camera.*`），存储要 100 GB 以上；有触摸屏、麦克风、振动马达、基带。QEMU 上跑过（[40](40-testing.md) §10.6），手机上一次也没跑过。

- 跑：用这棵树 2026-11-27 以后构建、刷好的整机镜像（[39](39-oneplus-6t.md) §13.5），手机里插着 SIM 卡，连着 USB 控制台（[39](39-oneplus-6t.md) §7）。
  1. 普通开机时先看钥匙库：`ssh root@172.16.42.1 'ls -l /var/lib/phone/factory/'`。有 `device.cert` 就是领过证书了，工厂模式进不去：记下来，跳到第 6 步。
  2. 普通开机时跑一遍自动检查（这一步不用工厂模式，只读硬件）：

     ```
     ssh root@172.16.42.1 'phone-factory-test --auto --out /tmp/factory-auto.json; echo exit=$?' > ~/fajita-factory-auto.txt 2>&1
     scp root@172.16.42.1:/tmp/factory-auto.json ~/fajita-factory-auto.json
     ```

  3. 进工厂模式：启动镜像的命令行加上 `kario.factory=1`，只用 `fastboot boot` 起这一次（不写手机，[39](39-oneplus-6t.md) §5 的 `boot-with`；`~/kario-images` 是刷进手机的那次构建的镜像目录）：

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
- 这台镜像带 USB 控制台（`PHONE_BRINGUP = "1"`），它占着 USB 控制器，Shell 不碰 USB（shell.log 里 `usb: … belongs to gadget …; left alone`）：工站那条不经信任的 USB 链路（`10.71.0.1:7171`，[27](27-usb-typec.md) §3.4）在这里起不来，上面都经 USB 控制台。要试那条链路得用 `PHONE_BRINGUP = "0"` 的镜像（[39](39-oneplus-6t.md) §4）：工厂模式里插上电脑，屏幕不问信任这台电脑，主页多一行「USB：已连上工站」，电脑上 `curl http://10.71.0.1:7171/v1/unit` 回答这台的设备 ID，`build/usr/bin/phone-factory-test --unit 10.71.0.1:7171 --auto`（开发机 `make build` 以后）出报告；`curl http://10.71.0.1/` 连不上（只开了 7171 和 DHCP）。这一步可选，没有控制台，出了问题只看得到屏幕。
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

- 跑：用这棵树 2026-11-28 以后构建的整机镜像（[39](39-oneplus-6t.md) §13.5），蓝牙键盘或触摸屏（§14.17）。要一台同时发 2.4 GHz 和 5 GHz 的路由器（报告里是 AX6000）。先在路由器的管理页记下两个频段各自的频道、频宽和安全类型（WPA2-PSK、WPA2/WPA3 混合、只有 WPA3），两个频段是不是同一个名称；同名时在路由器上暂时把两个频段分开命名（或者先关掉一个频段）再做，做完改回来。每一步开始前在 SSH 里 `date` 记下时间。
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
- 记到：本节、[11](11-platform-architecture.md) §16 表 Wi-Fi 一行和 [13](13-prototype.md) §5「Wi-Fi 密码输错再输对」的「**未上真机**」；路由器的频段、频道、安全类型和每步的结果（提示的那句、`wifi:` 几行、iwd 的 `event:` 几行，网络名称换成 `<网络>`）写进 [39](39-oneplus-6t.md) §16 新的一节。第 1、3 步还是报错的：把那几行和当时的 `journalctl -b -u iwd -u systemd-networkd -k --since '<时间>'` 交给机主。
- 不要：把网络名称、路由器和手机的 MAC 地址写进文档或交上来的摘要（`journalctl` 的原始日志里都有，只交给机主）；在 chroot 里测（这一节只在整机上做，同 §14.7）。

**5 GHz 认证超时**（报告 011；2026-11-30 起 Shell 说出是哪一步、facts 多了 `== wifi`，频宽的内核补丁 2026-11-30 起在 kario 钉的 kario-bsp 里，都**未上真机**）：

手机上没有新的日志，下面是按报告 008–011 的日志、代码和上游查的：

- 日志：011 上 5 GHz 网络的两个接入点（-34 dBm、-71 dBm）每次都在一秒之内从 `send auth … (try 1/3)` 到 `(try 3/3)`、`authentication with … timed out`：认证帧没有得到接入点的确认（没确认 mac80211 就马上重发），不是信号弱，也不是密码（认证在四次握手之前）。8 秒以后同一台路由器的 2.4 GHz 网络一次认证就过。报告 009 里「连上了」的 `Connected WiFi access point: AX6000` 是 011 里 2.4 GHz 的那个网络（5 GHz 的叫 `AX6000_5G`），所以 5 GHz 大概从来没连上过；`failed to install key … -110` 也是那个 2.4 GHz 接入点、在挂起时（[39](39-oneplus-6t.md) §16 第 5 条），和 5 GHz 无关。
- 管制域：WCN3990 的 EEPROM 管制域是 0，ath 驱动用默认的 `US` 提示 cfg80211（每次开机 `ath: Country alpha2 being used: US`）；`regulatory.db` 在 initramfs 里，011 没有 `failed to load regulatory.db`。US 允许中国的 5 GHz 信道：36–48、149–165 能主动发，52–64 是 DFS（雷达检测）。ath10k 把不能主动发（no IR）的信道和雷达信道都作为被动信道交给固件，固件在被动信道上不发帧：世界管制域（`00`，5 GHz 全是 no IR）或者路由器在 52–64 上，都会是这个样子。报告 011 的镜像没有设国家，现在 Shell 设（上面「Wi-Fi 的国家」）；照 ath 驱动的源码（`STRICT_REG`），设的国家只在驱动的 `US` 上再收紧，中国的 36–48、52–64、149–165 两边都允许，不会少信道（读源码推断，**未验证**）。国家是不是原因**未验证**；手机上实际的管制域没有日志，要下面的 `iw reg get`（`phy#0` 那段是 WCN3990 实际用的）。
- 板级数据（`board-2.bin`）：查过，不用改。sdm845-mainline `sdm845-7.1-rc1-r0` 的设备树给 WCN3990 的是 `qcom,calibration-variant = "oneplus_sdm845"`，镜像用的 linux-firmware 20261019 的 `ath10k/WCN3990/hw1.0/board-2.bin` 里有 `bus=snoc,qmi-board-id=ff,qmi-chip-id=30214,variant=oneplus_sdm845`（linux-firmware 2023-12 起就有，和 sdm845-mainline 给 OnePlus 的 `board-2.bin` 里那份一个字节不差；pmaports 的 firmware-oneplus-sdm845 也不装自己的 board-2.bin，用 linux-firmware 的）。
- 频宽（最可能的原因）：WCN3990 的固件报给驱动的 VHT 能力说支持 160 和 80+80 MHz（`Supported Channel Width Set` 2），还带着 `Extended NSS BW Support` 1，这一对是 802.11 保留的值；芯片只做 20/40/80 MHz（ath10k 给 WCN3990 的 `hw_params` 没有 160 MHz 的速率，高通的 qcacld-3.0 在同一颗芯片上报的是不支持 160）。ath10k 原样交给 mac80211（iwd 开机的日志里 `VHT Capabilities: 160 Mhz, 80+80 Mhz operation`）。AX6000 的 5 GHz 要 160 MHz 才到它标的速率，路由器一般开着 160 MHz；7.x 的 mac80211 在认证以前就按 160 MHz 把信道起起来。上游 2026 年在同一颗芯片上查到，清掉这两个字段以后，以前拒绝它的接入点次次接受。
- 上游 2026-10 还有一组 WCN3990 的补丁（"wifi: ath10k: WCN3990 station fixes for PMF and failed connections"）：一次连接失败以后，固件约 20 秒内把下一次的认证帧丢掉，日志也是 `send auth … (try 3/3)`、`timed out`。011 的第一次就失败了，之后 2.4 GHz 却一次就过，所以它不是第一原因，只能解释后面接连的失败；没有带进来（**未做**，要的话在 kario-bsp）。

改了：

- Shell（`shell/radio_iwd.go`）：连接失败、又不是密码不对时（iwd 回了 `Failed`，或者 `Connect` 回来了站点却没连上），读这次连接（从开始前一秒起）iwd 和内核的日志（`journalctl _SYSTEMD_UNIT=iwd.service + _TRANSPORT=kernel`），照 mac80211 的那几行说是哪一步：「连接失败：路由器没有回应手机（802.11 认证超时）」「连接失败：路由器没有回应手机（802.11 关联超时）」「连接失败：路由器拒绝了手机（802.11 状态码 N）」；iwd 试了几个接入点、有几行的，说最后一行的；都没有时照旧（「连接失败，请再试一次」或者 iwd 别的错误的那句）。这次连接的行（`wlan0:`、ath10k、iwd 的 `event: connect-…` 和 `event: state`，最多 24 行，MAC 换成 `<mac>`）写进 shell.log 的 `wifi: joining "<网络>": iwd's and the kernel's lines of the attempt:` 下面。WPA3（SAE）的密码不对见本节最后「模拟射频上的密码和文件名」。单元测试 `TestIwdJoinCause`（用报告 011 的原行；旧代码上是「连接失败，请再试一次」，失败）。
- facts 多一节 `== wifi`（`tools/phone-chroot/on-phone.sh`）：`iw reg get`、每个信道的 no IR/雷达、每块网卡的 `iw dev … link`（没有 `iw` 时是一行 `no iw`）、这次开机 iwd 的 `event:` 行、ath10k/cfg80211/wlan 的内核行；`tools/phone_chroot_test.py` 查这一节在。
- 国家：只有上面「Wi-Fi 的国家」（`shell/wifireg.go`）那一处设。
- `iw`：跟着 kario-bsp 的改动（机型配置 `oneplus-fajita.conf`）进带调试工具（`PHONE_BRINGUP`，默认开）的镜像，kario 的 `yocto/kas/phone-fajita.yml` 不另加。那次改动和下面信道宽度的补丁一起发布了（kario-bsp `345f5a0`），kario-bsp 的 pin-57fc099、pin-21a0a4f 里也都有；在它以前构建的镜像里没有 `iw`。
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
- 记到：本节；路由器的信道、频宽、安全类型和每步的结果（提示的那句、上面几条的输出，去掉 MAC 和网络名称）写进 [39](39-oneplus-6t.md) §16 新的一节；原始日志只交给机主。

**模拟射频上的密码和文件名**（报告 011 和 wt-wifi5g3 的后续，2026-12-01，`shell/radio_iwd.go`、`shell/radio_hostapd.go`、`shell/nl80211.go`；单元测试 ✓，新的三个自测用例开发机上 ✓，模拟器上**未验证**（还没在模拟器上跑），**未上真机**）：

- 报告 011 的 `Error loading /var/lib/iwd//AX6000_5G.psk` 不是文件名的毛病。iwd 3.12 给网络起文件名的规则（`storage.c` 的 `storage_get_network_file_path`）：SSID 每个字节都是字母、数字（C 区域的 `isalnum`，只有 ASCII）、`-`、`_` 或空格时就用 SSID，不然是 `=` 加 SSID 字节的小写十六进制；Shell 写文件用的是同一条规则（`AX6000_5G` → `AX6000_5G.psk`，`Kario Test_2G` → `Kario Test_2G.psk`，带中文或 `.`、`/` 的是 `=…` 十六进制）。双斜杠是 iwd 自己拼的（`storage_get_path` 用 `"%s/%s"` 接上 `"/%s.%s"`），哪台 iwd 都这样，指的是同一个文件。这一行是 iwd 盯着目录（inotify）看到文件被删了、去读它读不到时记的（`known_networks_watch_cb`，文件建、改、删都去读一遍）：5 GHz 的那次连接失败了，Shell 照它的做法（没连上的新网络不留密码）删了自己刚写的文件。所以 `/var/lib/iwd/` 里没有 `AX6000_5G.psk` 是对的。单元测试 `TestIwdFile` 照 iwd 的这两个函数（起名、从文件名读回 SSID）核对：表里的名字和 `Kario` 加任意一个字节（1–255），iwd 都读回原来的 SSID。
- WPA3（SAE）的密码不对：SAE 是 802.11 认证的一种，在四次握手以前。hostapd 核对手机的 Confirm 不对时回认证帧拒绝：2.11 起状态码 15（`CHALLENGE_FAIL`），2.10 及以前是 1（不明原因），帧里没有内容（`ieee802_11.c` 的 `handle_auth_sae`；iwd 的 `sae.c` 对后一种的注释是「多半是密码不对」）。mac80211 记一行 `wlan0: <接入点> denied authentication (status N)`；iwd 把它当认证失败（`NETDEV_RESULT_AUTHENTICATION_FAILED`），换下一个接入点，回 `Failed`，**不**像四次握手失败那样下次向代理要密码（`station.c` 的 `station_connect_cb` 只在握手失败或原因码 15 时调 `network_connect_failed(…, true)`）。所以以前的 Shell 说「连接失败：路由器拒绝了手机（802.11 状态码 15）」（模拟器的 hostapd 2.11）或者「…状态码 1」（大多数路由器的 hostapd 2.10 及以前）。现在：这次连接里最后失败的一步是认证被拒、状态码 15 时就是密码不对（iwd 只用 SAE 和开放系统两种认证，15 只有 SAE 的 Confirm 会得到）；状态码 1 时，内核扫描结果（nl80211 的 `GET_SCAN`）里这个接入点的 RSN 元素有 SAE 的 AKM（00-0F-AC 的 8、9、24、25）才算密码不对，否则照旧说路由器拒绝了手机（开放系统认证得到 1 还有别的原因，比如 hostapd 的 MAC 名单）。网络是新的、Shell 刚写了密码时把文件删掉（和 WPA2 输错一样）；保存过的网络、这次没输密码时，设置打开输入密码的页面。单元测试：`TestIwdConnect`、`TestIwdConnectAgain` 的 `WPA3` 几种（假 iwd 照上面的 iwd 和内核的行为：密码错了回 `Failed`、不要密码、内核记一行），`TestIwdJoinCause` 的 WPA3 几种，`TestRSNSAE`；旧代码上这 9 种失败。
- 分不出、照旧的（**未验证**）：照 802.11 的状态机，Confirm 核对不对时接入点也可以不回、直接丢掉，手机重发几次后是「…802.11 认证超时」那句；hostapd 不这样，别家的实现（博通等）回什么没查。SAE 接入点在 Commit 一步就用状态码 1 拒绝（比如 MAC 名单）会被当成密码不对；WPA2/WPA3 混合的接入点手机走了 WPA2、开放系统认证被状态码 1 拒绝也一样。安卓也是这样判：SAE 网络被拒、状态码 1 或 15 就是密码不对（`SupplicantStaIfaceCallbackAidlImpl.java`）。
- 模拟器上的三个新用例（`shell/selftest.script` 的 net 部分，排在企业 Wi-Fi 后面；接入点是第三个模拟射频上的 hostapd，新的 `wifi-psk-ap`、`wifi-ap-off` 两步；它不发地址，测试网络像企业 Wi-Fi 那样用静态 IPv4）：2.4 GHz WPA2 的「Kario Test_2G」（空格和下划线）、5 GHz WPA2 的「Kario_5G」（像 `AX6000_5G`，36 信道，hostapd 的 `country_code` 是 Shell 设的 Wi-Fi 国家，没设时 US，用完把世界管制域设回去）、2.4 GHz 只有 SAE 的「Kario 咖啡」（中文，文件名是十六进制）：都是先输错，要看到「密码不对」、还在密码页，再改对，要连上。文件名不对时 iwd 读不到 Shell 写的文件，对的密码也连不上（iwd 向代理要密码，被拒），所以连上就说明文件名对。镜像里的 hostapd 是 meta-openembedded（`wrynose`，`phone-qemuarm64.yml` 定的 commit）的 2.11，`CONFIG_SAE=y`；5 GHz 要 initramfs 里的 `regulatory.db`。开发机上跑的是模拟的 Wi-Fi（不分频段和 WPA2/WPA3，只核对用例的按键和等待）。
- 6T 上（**未上真机**）：上面「跑」的第 5 步就是 WPA3 的；用 2026-12-01 以后构建的镜像，结果照上面「应该」的最后一句。另加一步：在路由器上把 2.4 GHz 网络暂时改名成带空格和中文的（如「Kario 测试」），设置 › Wi-Fi 连上以后 `ls /var/lib/iwd/`，要有一个 `=` 开头、后面是十六进制的 `.psk` 文件，没有和网络同名的文件；在它上面「忘记」以后这个文件没了；做完把名称改回来。记到本节和 [39](39-oneplus-6t.md) §16 新的一节（不写网络名称和十六进制的文件名）。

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
- 应该：最后连上，屏幕上没有「连接失败，请再试一次」。内核的行里有 `aborting authentication … by local choice` 时，shell.log 里要有 `Wi-Fi turned off and on (ok)` 那一行；没有这一行的是没碰上，照常记下。记到本节和 [39](39-oneplus-6t.md) §16 新的一节（网络名称换成 `<网络>`，不写 MAC 地址）。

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
- 记到：本节和 [13](13-prototype.md) §5「Wi-Fi 重启以后自己连回保存过的网络」的「**未上真机**」；每步 `wifi: at boot:` 的几行（网络名称换成 `<网络>`）写进 [39](39-oneplus-6t.md) §16 新的一节，原始日志只交给机主。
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
- 记到：本节和 [13](13-prototype.md) §5「Wi-Fi 和蓝牙的开关重启后照旧」的「**未上真机**」；每步的结果写进 [39](39-oneplus-6t.md) §16 新的一节。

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

在手机上（USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；用报告 011 的镜像或更新的）：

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
   - 没有手工重启任何服务；`journalctl -b -u ModemManager --no-pager | grep -c 'Scheduled restart job'` 是 0（第 2 步开机以来 ModemManager 没有自动重启过；不是 0 就记下数，照第 8 步做；不看 `NRestarts`，§14.19 第 2 项），`journalctl -b -u ModemManager --no-pager | grep -E 'code=(dumped|killed)'` 没有。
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
- 报告 019b（§6.0 第 3 步，2026-12-26）：免提上听得到对方（`restarting path 6 on ports 22/3 (rx/tx)`），但又响又有回响，对方听不到 6T；功放用的是音乐配置。2026-12-27 起 `Speaker1` 还选功放的 `VOICE_48000`；还没解决的和下一轮的步骤在 [45](45-6t-checklist.md) §14.166。

- 跑：
  1. 可选，用现在的 009 镜像先确认原因：打一通电话，开免提（应该还是没声），在通话界面把通话保持、再恢复。恢复时 q6voiced 重新打开语音 PCM，DSP 这时取的是扬声器的口：扬声器响了，原因就是上面那条。记下响没响。
  2. 用合入了补丁、重新构建的整机镜像，连着 USB 控制台（[39](39-oneplus-6t.md) §7）。`dmesg | grep -e q6voice -e 'path 6' -e tfa98xx`：开机时有 `tfa_dev_start success`（功放是好的）。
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

机主的现场报告（009-trial，`gaps/crash-report.md`）：熄屏放着，手机像死了：触摸没反应，按电源键才回来。日志里一个小时（UTC 09:11–10:05）Shell 每 15 秒试一次 `sleep: mem`，一次都没睡成：被基带的 QRTR 通道（`4080000.remoteproc:glink-edge.IPCRTR.-1.-1`）打断，或者 `PM: suspend entry` 4 秒后 `Some devices failed to suspend, or early wake event detected`，中间夹着不说是谁的；其间 `ath10k_snoc … failed to install key … -110` 一再出现。原因和改了什么在 [39](39-oneplus-6t.md) §16.17，下面是在手机上核对的步骤。

现在（报告 011 的镜像（`bd0a31d`）带着下面除了 DHCP 续租的几条，开机日志里有第 1 步的 WoWLAN 那一行；那份日志里没有 ModemManager 自己的行，进没进 terse 看不出来。熄屏以后顺带试了 4 次挂起：1 次被基带的通道（IPCRTR）取消，3 次睡成（21 秒到 1 分 49 秒，叫醒的是插线和移动数据的 IPA），Wi-Fi 连着、没见断开，每次挂起前 Shell 都记 `sleep: Wi-Fi power save was off on wlan0; turned on`（[39](39-oneplus-6t.md) §16.19）。下面这几步的测量都没做，**未上真机**）：

- 熄屏时基带少说话：Shell 熄屏、亮屏时告诉 telephonyd（`screen.set`），熄屏又没有通话时 telephonyd 让 ModemManager 进 terse（`SIGUSR1`），亮屏或来了电话时退出（`SIGUSR2`，ModemManager 重新读 SIM、信号和数据连接）。terse 关掉信号、注册状态、网络拒绝、数据系统状态和数据连接的统计这些通告；来电、短信、USSD、SIM 卡的事件照报。
- 挂起接连被取消时 Shell 退避：前 3 次照旧（醒 10 秒再试），以后隔 30 秒、1 分钟、2 分钟，再往后 2 分钟一次；每个唤醒源在一串里只记一行，这一串结束（睡成了、亮屏了）时记一行总数。电源键随时有用：不在挂起里的手机醒着，按键马上亮屏。
- 写回 `wakeup_count` 被拒（报告里不说是谁的那些）时也说出是哪个唤醒源。
- 睡着时 Wi-Fi 连着（2026-11-29，[39](39-oneplus-6t.md) §16.17）：Shell 每次挂起前给 Wi-Fi 配 WoWLAN（触发条件 `disconnect`，从不设魔术包），内核挂起时不再断开 Wi-Fi、不再经 QMI 关固件；Wi-Fi 断了（被踢、收不到信标）才叫醒手机，醒来那一行写 `irq … WLAN_CE_2`。`/run/phone/wowlan-off` 在时不配，和以前一样（第 5 步用它比）。
- 睡着以后续 Wi-Fi 的 DHCP 租约（2026-11-29，比报告 011 的镜像新，[39](39-oneplus-6t.md) §16.17「没做」第 3 条，[28](28-battery.md) §3）：iwd 的续租定时器不算挂起的时间；醒来时租约写了以后的时间（算上睡着的）过了租期的一半（T1），iwd 自己还没续，Shell 就让 iwd 断开、重新连上同一个网络，重新拿租约，日志一行 `wifi: the DHCP lease on wlan0 (…) was granted … ago, … of it asleep, which iwd's timer does not count; renewed by joining "…" again`。有通话、开着热点时不做，亮着屏时也不做（路由器的租约已经过了还是做）。

在手机上（USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；测试镜像，用这棵树 2026-11-28 以后构建的（Wi-Fi 的 WoWLAN：报告 011 的镜像就有；DHCP 续租：比它新的），[39](39-oneplus-6t.md) §13.5；`T=/var/lib/kario-test`；手机插着 SIM 卡、注册上了，移动数据开着，电量 50 % 以上）：

1. 镜像和 ModemManager（插着电脑，几分钟）：
   - `grep -q 'caught SIGUSR1' /usr/sbin/ModemManager && echo patched`：打出 `patched`。没有：镜像里的 ModemManager 没打 0009 的补丁，下面照样做，记下是这种镜像（基带不会安静，只有退避）。
   - `cat /sys/bus/rpmsg/devices/*IPCRTR*/power/wakeup` 是 `enabled`（[39](39-oneplus-6t.md) §16.12）。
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
- 应该（**推断**，[39](39-oneplus-6t.md) §16.17）：
  - 第 1、2 步：每一行都在；来电、短信一个都不漏；WoWLAN 那一行在，`power/wakeup` 是 `enabled`。
  - 甲（第 3 步）：大部分挂起睡成（`woke after` 几行，15 分钟一次的维护唤醒是 `rtc`），和乙差不多；`wlan0 down` 是 0，`install key -110` 不涨（挂起时不再删密钥），`wow failed`、`wow wakeup failed`、`firmware crashed` 是 0；`woke by Wi-Fi` 半小时几次以内（断线叫醒：接入点换组密钥踢下线、信号弱丢了信标）；亮屏时 Wi-Fi 还连着；电源键一按就亮。`wow failed` 不是 0、`wlan0 down` 和挂起次数差不多：固件不肯进 WoW，驱动退回断开，和丙一样（每次多等 3 秒），记下，[39](39-oneplus-6t.md) §16.17 的「看量出来的定下一步」。
  - 乙（第 4 步）：大部分挂起睡成（`woke after` 几行，其中 15 分钟一次的维护唤醒是 `rtc`），基带取消的一个小时只有几次，`suspend_stats` 的 `success` 涨了、`fail` 涨得少；`install key -110` 是 0。
  - 丙（第 5 步）：和 2026-11-28 推断的一样：很可能睡不成（Wi-Fi 挂起时自己关固件，它的回复取消了这次挂起），但半小时里 Shell 只试 20 次左右；每个唤醒源一行 `sleep: suspend aborted by a wake-up event (…)`，一行 `3 suspends in a row aborted; trying again in 30s, …`，亮屏以后一行 `N suspends in a row aborted over 30m… (…: n; …)`；`install key -110` 和 `wlan0 down` 大约和试的次数一样多。
  - 第 6 步：关路由器 10 秒内醒一次（`WLAN_CE_2`），开回以后亮屏时连上；没醒（下一次是 `rtc`）：`disconnect` 没起作用，记下。
  - 第 7 步：睡着的每 `L/2` 左右一行 `renewed by joining … again`（过了 `L/2` 以后的第一次维护唤醒，最多晚 15 分钟）；路由器的列表里租约一直有剩，地址不变；`valid_lft` 是最后一次续租以后剩下的。单看 `valid_lft` 看不出毛病：内核也只在醒着时老化它，以前它一直接近 `L`，路由器的列表里却早到期了。有 `not renewed now (…)`：记下括号里的；`failed (…)`：照抄那一行。
  - 乙还是每次都被基带取消：基带在 terse 下还在说话，或者是别的（[39](39-oneplus-6t.md) §16.17「其他可能」）。这时插着电脑、熄屏，`mmcli -G DEBUG`，等 5 分钟，`journalctl -u ModemManager --since '5 min ago' | grep -A10 'received generic indication' | grep -e 'service *=' -e 'message *=' | sort | uniq -c`（只有服务名和消息名，没有号码），`mmcli -G INFO` 改回来，交上来。
- 记到：本节的「**未上真机**」；[39](39-oneplus-6t.md) §16.17 的表一行一次（甲、乙、有的话丙）：Wi-Fi 是哪个频段、`woke after` 几次（其中 Wi-Fi 叫醒几次）、取消几次（其中基带几次）、`wlan0 down` 几次、`install key -110` 几次、`wow failed` 几次、按下电源键到亮屏的秒数、`power-report.txt` 里挂起的占比、掉了多少电、「What woke the phone」里 `WLAN_CE_2` 的那一行、`Network` 一节 `wlan0` 的 `down over a suspend`；第 1 步 WoWLAN 那一行不对、第 6 步没醒：照抄 Shell 的那一行；第 2 步漏了来电或短信：马上交给机主，附 ModemManager 那段日志（删掉号码）。
- 不要：插着电脑量（`phone-bringup-awake` 持着唤醒锁，手机不睡，[39](39-oneplus-6t.md) §16.10）；把 `failed to install key` 那几行原样抄进报告（里面有路由器的 MAC 地址），网络名称、号码也不写；中途按手机的键（按一下就亮屏，这一串就断了）。

### 14.29 网页打不开：浏览器打不开 bing.com（机主；报告 011 上起了网页进程，打开网页**未验证**）

机主：浏览器里输入 `bing.com` 打不开。浏览器把它补成 `https://bing.com`，问题在下面。查到的（2026-11-28，读代码、kas 配置和最近一次 6T 构建的软件包清单，**未在真机上核对**）：

- 那时 6T 的镜像里根本没有网页视图：`yocto/kas/phone-fajita.yml` 只包含 `phone-qemuarm64.yml`，WPE WebKit 和 phone-webview 只在 QEMU 的 `web.yml` 里。那时最近一次 6T 构建的清单（1256 个包）里没有 `wpewebkit`、`libsoup`、`glib-networking`、`phone-webview`；QEMU 网页镜像的清单没留下，是和 `web.yml` 装的包对的。Shell 找不到 `phone-webview`，以前页面一直是「正在打开网页…」，浏览器的标题停在「载入中 · bing.com」，Shell 的日志每画一帧写一行 `web view …: no web view on this device`。
- 网页进程的网络（读代码）：网页进程用应用自己的 uid（`<应用>/web`），在主机的网络命名空间里，Landlock 只挡它监听 TCP 端口；`/etc/resolv.conf` 指向 systemd-resolved 的 `127.0.0.53`，网页进程读得到，按应用的防火墙放行本机地址。Wi-Fi 和移动数据都一样，只有应用在 设置 › 流量 里是「只用 Wi-Fi」（或流量用完了被挡）时，用移动数据连接被拒（`EPERM`）。自测的网页用例都开 `http://127.0.0.1`，从没走过 DNS 和 https。
- https 的根证书：libsoup 3 经 glib-networking（GnuTLS）验证书，读 `/etc/ssl/certs/ca-certificates.crt`；以前 glib-networking 和 ca-certificates 只是推荐（RRECOMMENDS），不一定装上。6T 的 RTC 只能读（[39](39-oneplus-6t.md) §11.2），不联网开机时钟是 1970（[39](39-oneplus-6t.md) §8 的表「时钟」一行），这时每个网站的证书都「还没生效」。
- 打不开时：Shell 起不了网页进程时什么都不说；phone-webview 的错误页只有「打不开这个网页」和 WebKit 的英文原话，浏览器不知道打开失败，标题还是「载入中」，还把失败的网址记进最近访问。

现在（开发机上用容器里的网页视图跑过自测的 `chat` 部分，WPE WebKit 2.48.3，新用例「浏览器：打不开的网页」和别的网页用例都过，拒绝连接的错误码在那里是对得上的，[13](13-prototype.md) §5。带网页视图的 6T 镜像 2026-11-29 构建、刷进了手机（img-011，[39](39-oneplus-6t.md) §4）：报告 011 上 Shell 起了网页进程（`web process for com.phone.browser: pid … (memory 512 MB)`），打开 `https://bing.com`；那时时钟还在 2026-03-13（§14.10「时钟」），证书多半「还没生效」，页面怎样报告里没写，`webview.log` 没取回来，**未验证**）：

- 镜像：SKU 有了 `web`（默认 `false`）和 `web_gpu`（默认跟着板子的 `gpu`），`tools/sku.py` 按 `web = true` 让生成的 kas 覆盖包含新的 `yocto/kas/webview.yml`（只有网页视图本身；`web.yml` 包含它，另加 QEMU 要的 cog、python3、更大的根文件系统和内存）。`oneplus-fajita-t9` 写了 `web = true`、`web_gpu = false`（网页在 CPU 上画；GPU 的网页路径在 6T 上没试过，[42](42-gpu-rendering.md)）。phone-webview 的配方直接依赖 glib-networking 和 ca-certificates。meta-webkit 钉在 QEMU 网页镜像用的提交（[39](39-oneplus-6t.md) §4、§10）。
- Shell：网页进程起不来时页面写原因（「这台手机的系统没有网页视图：打不开网页」，或「网页视图启动不了：…」），日志一次一行 `web process for <应用>: not started: …`，一分钟以后再试，按刷新马上再试；应用收到一次带原因的网页事件（`WebState` 的 `error`）。
- phone-webview：打不开时错误页写可能的原因：没有网络、找不到网站的地址（DNS 答这个名字不存在）、手机查不了网站的地址（问不到 DNS；2026-12-09 起和上一种分开说，见本节末尾）、网站拒绝了连接、没有及时响应、这个应用不能使用当前网络（「只用 Wi-Fi」）、系统无法建立 https 连接（没有 glib-networking）；证书的错误分开说日期不符（先查日期和时间）、不是信任的机构签发、属于另一个网站。原因经状态消息的 `error` 交给应用。`webview.log` 每次失败一行：`phone-webview: <网址>: <WebKit 的原话> (<错误域> <错误码>)`，证书错误另有一行 `certificate errors 0x…`。
- 浏览器：打开失败时标题是「打不开 · <网站>」，不记进最近访问。
- WebKit 不让连的端口（比如 9）它直接丢掉，不报错，页面停在空白：**未处理**（网址里很少写端口）。

报告 011（2026-11-29，img-011）：网络是通的（同一时刻 `wget`、`resolvectl query bing.com` 都对），页面画不出来是因为 phone-webview 不收这个视图，`webview.log` 里每次一行 `phone-webview: bad view 1 (1026x1892 at 4.50)`。6T 的界面缩放是 4.5（1080 像素 ÷ 240 个逻辑像素），那时 phone-webview 只收边长不超过 1920 像素、缩放不超过 4 的视图，每个视图都被丢掉，Shell 不知道，页面一直是「正在打开网页…」；QEMU 的缩放是 2，自测从没碰到。改了（2026-11-30，单元测试 ✓，旧代码失败；**未上真机**）：

- 视图的边界是一组常量：`webview/bounds.h` 的 `VIEW_SIDE_*`、`VIEW_SCALE_*` 和 Shell 的 `webSideMin`/`webSideMax`、`webScaleMin`/`webScaleMax` 同值：边长 64–4096 像素，缩放 1–8（`tools/sku.py` 和 `shell.ScaleOK` 收的缩放）；`tools/sku.py` 不收边长超过 4096 像素的整机面板（`PANEL_MAX`），Shell 读 `sku.json` 时也不收。`TestWebViewBounds` 比对这三处，并对每个 SKU（本仓库的和旁边 kario-internal 的）按 Shell 的 `webSize` 算出网页视图，交给 `bounds.h` 自己的检查（`webview/bounds_test.c`，测试里用 cc 编）：`oneplus-fajita-t9` 是 1026×1892、4.5，`oneplus-enchilada-t9` 1026×1832，`xiaomi-mido-t9` 1026×1632，都在里面；按旧的边界这三个失败。
- phone-webview 不收一个视图时，除了 `webview.log` 那一行，还回给 Shell 一条 `refused`；Shell 发之前也按同一组边界核对，超出的不发。两种情况页面都写「网页视图画不了这个屏幕尺寸的网页（1026×1892，缩放 4.5）」，应用收到带这句话的网页事件（浏览器的标题是「打不开 · <网站>」），Shell 的日志一行 `web view <应用>/<界面>/<节点>: refused at 1026x1892, scale 4.5`（`TestWebViewRefusedSaysWhy`）。
- 复查（带这个改动的镜像，做下面第 4 步时）：打开 `bing.com` 以后 `grep 'bad view' /run/phone/webview.log` 和 `grep refused /run/phone/shell.log` 都没有输出；页面画出来了（Bing 的首页，或第 4 步那样写着原因的错误页），不是一直「正在打开网页…」。还看到「网页视图画不了这个屏幕尺寸的网页」时拍下页面，连同 `webview.log` 的 `bad view` 那行、`shell.log` 的 `refused` 那行交给机主。

在手机上（USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；用报告 011 的镜像或更新的，[39](39-oneplus-6t.md) §4 那样带网页视图。没带网页视图的镜像第 4 步照样做，记下是这种镜像）：

0. 电脑上（`W` 照 [39](39-oneplus-6t.md) §13.5）：`$W push web-check`，再在第 4、6 步以后各跑一次 `$W web-check`，最后 `$W collect`。哪一步不对，先把 `web-check-*.txt` 发回来：只看它就分得清是时钟、DNS、https、页面大小还是网页进程自己（它读什么、看哪几行：见本节末尾）。
1. 镜像里有网页视图：`ls -l /usr/lib/phone/bin/phone-webview /usr/lib/libWPEWebKit-* /usr/lib/gio/modules/libgiognutls.so /etc/ssl/certs/ca-certificates.crt`，四样都在。记下时间：`date '+%F %T'`。
2. 时钟：`timedatectl`。`System clock synchronized: no`、日期不对时先连上 Wi-Fi，等它变成 `yes`（几分钟以内）。
3. 只开 Wi-Fi（关掉移动数据）：`resolvectl query bing.com` 列出地址；`openssl s_client -connect bing.com:443 -servername bing.com -CAfile /etc/ssl/certs/ca-certificates.crt -brief </dev/null` 里有 `Verification: OK`。这两样在沙箱外面，查的是系统的 DNS 和根证书。
4. 打开浏览器，输入 `bing.com`，确认。应该：30 秒以内出 Bing 的首页，标题是网页的标题；记下秒数。打不开：标题是「打不开 · bing.com」，页面写「打不开这个网页」和一句原因，原样记下（拍照）。
5. 浏览器里输入 `http://127.0.0.1:2/`：应该是「打不开 · 127.0.0.1:2」和「网站拒绝了连接。」（核对 WebKit 交出来的错误码在真机上也对得上）。
6. 只用移动数据：关掉 Wi-Fi，打开移动数据（插着能上网的卡），状态栏有移动网络的标志。设置 › 流量 里浏览器不是「只用 Wi-Fi」。重复第 3、4 步。再把浏览器改成「只用 Wi-Fi」，刷新：应该是「这个应用不能使用当前网络：请检查它的移动数据设置。」；改回来。
7. 取日志：`grep -e 'web process' -e 'web view' /run/phone/shell.log > /tmp/web-shell.log`；`cp /run/phone/webview.log /tmp/webview.log`；`journalctl -b -u systemd-resolved --since "<第 1 步的时间>" --no-pager > /tmp/resolved.log`。`webview.log` 里有打开过的网址，发出来之前删掉和这次测试无关的。
- 应该：Wi-Fi 和移动数据上都打得开 bing.com；打不开时页面写着原因，标题是「打不开」，不是一直空白或「载入中」；Shell 的日志里没有一帧一行的同一句话。
- 记到：本节的「**未上真机**」；[39](39-oneplus-6t.md) §8 的表加一行网页；第 4 步的秒数、两种网络各自的结果；打不开时的原因原话和 `webview.log` 里那一行（错误域、错误码）交给机主。镜像放不进 `system_a`（[39](39-oneplus-6t.md) §15.1）、构建失败的话日志交给机主。
- 不要：测试时登录任何账号；发出带别的网址、Cookie 的日志；为了测试把浏览器之外的应用改成「只用 Wi-Fi」。

分清剩下几种原因靠的是什么（2026-11-30；**未上真机**）。开发机上用容器里的 phone-webview（WPE WebKit 2.48.3）照 6T 的 1026×1892、缩放 4.5 开页面：旧的边界下它只写 `bad view` 那一行，60 秒什么都不回；有了 `bounds.h` 它交出画面和第一帧（1026×1890）。

- 页面开了 20 秒 phone-webview 一句话没回（卡住、崩了），页面写「网页视图 20 秒没有回应：日志在 /run/phone/webview.log」，Shell 的日志一行 `web view …: no answer from phone-webview in 20s; … ends: …`，带上 `webview.log` 最后几行。这 20 秒从网页进程说它起来了（`ready`）算：起来以前它不读页面的消息。网页进程启动 60 秒还没起来，它的页面写「网页视图 60 秒没有回应：…」，日志一行 `web view …: its web process was not up 1m0s after its start; … ends: …`；每起来一次 Shell 的日志一行 `web process for <应用>: up in <时间>`（2026-12-25，[40](40-testing.md) §15.5；**未上真机**）。按刷新重新开，拒开的页面也一样。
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
- 内存：同一个容器里开真的网站（1026×1892、缩放 4.5），网页进程自己的匿名内存峰值 bing.com 约 750–830 MB、baidu.com 约 690 MB；456×512、缩放 2 时也有 455–665 MB。6T 上整棵树只有 512 MB，超了内核在 cgroup 里杀掉网页进程（SIGKILL），WebKit 报的正是「it crashed (0)」，不是「it went over its memory limit」（那是 WebKit 自己按 307 MB 结束的；更正，2026-12-14：那时的设置下 WebKit 从不结束网页进程，见本节末尾「回复 018 的 §7.1」）。开发机的内存比 6T 大得多，WebKit 按物理内存定缓存，这些数偏大；这是现在最可能的原因，**未上真机**。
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
4. 网页进程结束了几次、为什么：`grep -e 'web process ended' -e 'not reloaded' /run/phone/webview.log`；内核有没有因为内存杀它：`dmesg | grep -i -e 'out of memory' -e oom-kill -e 'Killed process'`；网页进程那一组：`g=$(find /sys/fs/cgroup -type d -name 'com.phone.browser.web' | head -n 1); cat $g/memory.events $g/memory.peak`，记下 `oom_kill` 和峰值。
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
- 不要网络的网页：phone-chatsrv（6T 上也在跑）给 `http://127.0.0.1:8791/web-test/`（一块 `#e91e63` 的粉色横条和一个链接）、`/web-test/form/`（文本框、下拉框、勾选框、按钮、四个色块的图），`/web-test/scroll/`（比一屏长的编号的行，中间一块自己能滚的框，[45](45-6t-checklist.md) §14.115）。打得开它、打不开 bing.com，是网络或网站的事；它也打不开，是网页视图自己的事。
- 页面上的话：网页进程一分钟里崩三次以后，页面的位置写「这个网页多次崩溃：已停止重新加载。」，Shell 的日志有同一句（QEMU 的 `crash` 项查这两样，[40](40-testing.md) §15）。

定位崩溃的步骤（原来计划给 018；报告 017b 照第 1–5 步留下了 core，见下面；整机，USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；`W` 照 [39](39-oneplus-6t.md) §13.5；先做本节前面第 0–7 步里的第 1–3 步）：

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

- 6T 的调优：kario 的 `yocto/meta-phone/conf/machine/include/tune-kryo385.inc`（`kryo385`：`-mcpu=cortex-a75.cortex-a55+nodotprod`，clang 是 `cortex-a55+nodotprod`；包的架构是它自己的 `kryo385`，不会拿 `cortexa75-cortexa55` 编的包来装）。6T 的机器改用它要改 kario-bsp（`oneplus-fajita.conf`：`DEFAULTTUNE ?= "kryo385"`），已发布：在 kario-bsp 的 pin-57fc099（kario 2026-12-10 起钉它）和 pin-21a0a4f 里，018 起的镜像都有。Rust（LLVM 的 generic）和 Go（GOARM64 v8.0）不按调优选 CPU 特性，不用改。见 [24](24-sku-framework.md) §2、[42](42-gpu-rendering.md) §5。
- 每个镜像构建时查 CPU：板子文件写 CPU 的特性（6T 的 `[cpu] features` 就是上面那行 Features），`phone-cpucheck.bbclass` 在 `do_image_qa` 里用交叉编译的 objdump 反汇编镜像里每个程序和库，用了板子没有的扩展（点积、SVE、BF16、I8MM、SHA3、SM3、SM4 等，[24](24-sku-framework.md) §2）就让构建失败，列出文件和前几条指令。017b 的根文件系统：失败，就是上面那五个库；6T 的镜像查一遍约一分钟。
- QEMU：`make yocto-web-test` 的 CPU 换成 `kryo385`（给 QEMU 加的型号：QEMU 的 cortex-a55 去掉点积和 SSBS，[40](40-testing.md) §15），这种指令在模拟器上也是非法指令；镜像也照 6T 的特性检查。
- `web-debug=core` 留得下 core 了：开关（`$W web-debug=<词>`，`tools/phone-chroot`，root 跑，和以前一样）的词里有 `core` 时，把 `kernel.core_pattern` 设成 `/var/lib/phone/web/com.phone.browser/core.%e.%p`（浏览器的网页数据目录，`web-check` 从这里取最新的一个），原来的值存在 `/run/kario-test/core_pattern`；不带 `core` 的词或 `off` 把原来的值放回去（重启也回到 `|/bin/false`）。开关打的那一行和 `web-check` 都写出当时的 `core pattern`。别的应用的网页进程在沙箱里只进得了自己的目录，留不下 core。

回复 018 的 §4.1：浏览器打开 bing.com 和本机的测试页（整机，USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；`W` 照 [39](39-oneplus-6t.md) §13.5）：

1. 镜像：`head -n 1 /usr/share/phone/source.txt` 记下；`grep -m1 Features /proc/cpuinfo` 整行记下（6T 上没有 `asimddp`）。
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

报告 019 §7.8：两种坏证书和飞行模式下的网站都写「Operation was cancelled」（2026-12-26；开发机的容器里新起的 phone-webview 的头一页重现不了，紧接着拒了证书的再一次载入重现了；`make web-sandbox-test` 的新测试 ✓，旧代码失败；**未上真机**）：

- 019 的镜像（WPE WebKit 2.52.6）上做下面「在手机上」的第 3、4 步：`wrong.host.badssl.com`、`untrusted-root.badssl.com` 和飞行模式下的 `example.org` 都是「打不开这个网页」，灰色一行是 GLib 的英文原话 `Operation was cancelled`；`webview.log` 是 `Operation was cancelled (g-io-error-quark 19)`，没有 `certificate errors` 一行。`expired.badssl.com` 和 `kario-selftest.invalid` 是对的。每个网址都是刚起的 phone-webview 打开的第一页。
- 这个取消不是 phone-webview 要的：停止和换页是 WebKit 自己的取消（`WEBKIT_NETWORK_ERROR_CANCELLED`），phone-webview 不理它。WebKit 每开一页先预连接那个网站（UI 进程的 `preconnectTo`），libsoup 让随后真正的请求接过还在连的那条连接，连同预连接的 cancellable：预连接拒了证书或者被取消，接过连接的请求就只看到取消。这是最可能的原因，开发机容器里的 WebKit 2.48.3 上见到了一半：新起的 phone-webview 打开的头一页（三种坏证书，服务器把握手拖 0–1.5 秒，共 60 次）每次都对，服务器每页只见到一次 ClientHello（证书到之前真正的请求就接过了连接）；服务器不答握手时，连接挂了 200 秒也没有取消。可是拒了证书以后马上在同一个 phone-webview 里再载这个地址（下面的测试在回环上、握手不拖时），160 次里有 17 次是真的 `Operation was cancelled (g-io-error-quark 19)`，没有 `certificate errors`：回环上证书一下就到，新的预连接在真正的请求接过连接之前就拒了它。6T 上新起的 phone-webview 慢，头一页的请求大概也是这样来晚了。飞行模式下为什么是取消没查清。
- 现在（`webview/view.c` 的 `on_load_failed`）：还没提交的页面碰到 GIO 自己的取消，有网时同一个地址再载，最多两次（`webview.log` 每次一行 `view N: loading it again (1 of 2): nothing here cancelled it`；再载也会碰上上面那种取消，在回环上十次里约有一次，所以是两次），这期间状态一直是载入中，不发「载完了」（浏览器不会把这一页记进历史）；第三次还是取消就是「打不开这个网页」。没网时（GLib 的网络监视器说没有默认路由），解析错误和除了「拒绝连接」「没有权限」以外的 GIO 错误都写「没有网络：请打开 Wi-Fi 或移动数据。」，取消也不再载。页面上不再写引擎的英文原话：打不开时灰色一行是「错误码：io 19」这样的错误域和错误码，原话只在 `webview.log` 里。
- `TestWebSandboxCancelled`（`shell/websandbox_test.go`）：容器里的 WebKit 不会这样取消，所以由 `PHONE_WEBVIEW_DEBUG=cancel`（[17](17-app-sandbox.md) §2.1）把地址里有 `kario-debug-cancel` 的头一次失败换成 GIO 的取消，走的仍是 WebKit 真的 load-failed 和 phone-webview 的处理；服务器像隔着互联网那样过 300 毫秒才答握手，免得碰上上面回环上的那种真取消。另一个网站的证书、不是信任的机构签发的证书各起一个新的 phone-webview：有了地址以后状态从不「没在载、也没有错误」，再载一次以后页面写各自的那句话。每次都取消（`kario-debug-cancel-all`）：再载两次，然后「打不开这个网页」，页面上查得到 `io 19`，查不到 `Operation was cancelled`。没网（只有没开的回环网卡）：「没有网络：请打开 Wi-Fi 或移动数据。」，不再载。旧的 `view.c` 只加上这个调试钩子时，四项都失败：页面是「打不开这个网页」和 `Operation was cancelled`，跟 6T 上一样。

在手机上（**未上真机**；带这个改动的镜像，先做本节的第 0–4 步；USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；`W` 照 [39](39-oneplus-6t.md) §13.5）：

1. `$W web-check`；记下时间：`date '+%F %T'`。确认在线：第 3 步的 `resolvectl query bing.com` 列出地址。
2. 地址栏输入 `https://kario-selftest.invalid/`，确认。应该：标题「打不开 · kario-selftest.invalid」，页面「打不开这个网页」和「找不到这个网站的地址：请检查网址。」或「手机查不了这个网站的地址：……」。拍照，记下是哪一句。
3. 证书（要联网；badssl.com 是公开的测试网站）：依次打开 `https://expired.badssl.com/`、`https://wrong.host.badssl.com/`、`https://untrusted-root.badssl.com/`。应该：标题都是「打不开 · …」，页面「连接不安全」，原因依次是「网站的证书与手机的日期不符：请检查日期和时间。」（灰色一行写着证书的有效期和手机的日期）、「网站的证书属于另一个网站。」、「网站的证书不是这台手机信任的机构签发的。」，不是「打不开这个网页」和 `Operation was cancelled`（报告 019 §7.8）。拍照。
4. 没网：打开飞行模式，等状态栏没有网络的标志；地址栏输入 `https://example.org/`（这次开机还没打开过的网站：网页进程没有记着它的地址），确认。应该：「没有网络：请打开 Wi-Fi 或移动数据。」（飞行模式下还留着默认路由时是「手机查不了这个网站的地址：……」），不是「请检查网址」、不是「Operation was cancelled」、不是空白，也不是一直「载入中」。拍照，关掉飞行模式。
5. `grep -e 'g-resolver-error' -e 'certificate errors' -e 'g-io-error' -e 'loading it again' /run/phone/webview.log`，再 `$W web-check`、`$W collect`。
- 应该：每一种都有自己的那句话，页面上没有英文的引擎原话（打不开的通用页灰色一行是「错误码：…」）；第 3 步过期的那页灰色一行里手机的日期是对的（不对先看 §14.10「时钟」）。第 5 步有 `(g-io-error-quark 19)` 时，它后面应该紧跟一行 `loading it again`，最后是那个网址的 `certificate errors`（有网）；没网时没有 `loading it again`。
- 记到：本节的「**未上真机**」；第 2、4 步页面上是哪一句；第 5 步的几行（错误域和错误码，有没有 `loading it again`、在哪个网址后面）和第 2–4 步的照片交给机主。
- 不要：登录任何账号；发出带别的网址的 `webview.log`。

回复 018 的 §7.1：同一页因为内存被杀了五次，每次都重新加载（2026-12-14；宿主机测试 ✓，旧代码失败；开发机的容器里量过；**未上真机**）

报告 018（img-018）：必应的搜索结果页（`https://cn.bing.com/search?q=localhost%3A8791%2Fweb-test`）四分钟里被内核杀了五次（02:55:32 到 02:59:30），每次都重新加载。网页进程那一组每次都是 `memory peak 512 MB of 512 MB, oom 1, oom_kill 1`，内核写 `Memory cgroup out of memory: Killed process … (WPEWebProcess)`，网页进程的匿名内存 462–473 MB；页面每次写「这个网页崩溃了：正在重新加载…」。查到的（读代码、018 的 `shell.log`，开发机的容器里量过；**未上真机**）：

- 512 MB 从哪来：6T 的 SKU（`sku/skus/oneplus-fajita-t9.toml`）写的是 `memory = "2g"`，故意按 2 GB 的产品档测；Shell 按 SKU 的档给网页进程树 512 MB，可 Honor 的 6T 有 6 或 8 GB。别的 SKU：三个 QCM6490 参考机、`kario-qwerty-sd662-4g`、`qemu-qwerty` 是 4g（768 MB），`qemu-t9-1g` 是 1g（384 MB），其余都是 2g（512 MB）。没有 SKU 时以前一律 512 MB，不看手机有多少内存。
- WebKit 为什么不管：phone-webview 只告诉 WebKit 一个上限（307 MB，512 的 60%），不给阈值和测量的间隔。WebKit 的默认值是 30 秒量一次、到上限的 33% 清缓存、50% 清得更多，**不结束**网页进程（结束的阈值默认关着）。页面就一路长到 cgroup 的上限，由内核杀掉。开发机的容器里（WPE WebKit 2.48.3）phone-webview 起来时读回 WebKit 的设置，旧的是 `memory limit 307 MB (frees caches from 33%, more from 50%, never ends the web process, measures every 30 s)`。上面「查到的（2026-12-01）」那句「WebKit 自己按 307 MB 结束」不对。
- 为什么一直循环：内核在范围里杀了一个进程以后，systemd 按范围默认的 `OOMPolicy=stop` 停掉整个范围，phone-webview 跟着结束（`web process for com.phone.browser ended`），Shell 再起一个、重新打开这一页。phone-webview 自己「一分钟三次就停」每次从零数，Shell 的「一分钟最多重启 3 次」也到不了：几次之间隔着几秒到几分钟。

改了（2026-12-14；宿主机测试 ✓，旧代码失败；**未上真机**）：

- 内存上限（[14](14-tui-route-and-app-framework.md) §5）：浏览器按 SKU 的档和手机自己的内存里大的那个，6 GB 及以上 1536 MB，6T 上就是 1536 MB；应用的网页照旧按档（6T 上 512 MB）。没有 SKU 时按 `/proc/meminfo` 定档，不再一律 512 MB。Shell 的日志：`web process for com.phone.browser: pid … (memory 1536 MB)`。
- WebKit 的设置：上限是 cgroup 上限的 7/8，每秒量一次，到 70% 清缓存、85% 清得更多、到上限结束网页进程。`webview.log` 第一行写着 WebKit 读回来的值，6T 的浏览器是 `memory limit 1344 MB (frees caches from 70%, more from 85%, ends the web process at 100%, measures every 1 s)`。WebKit 结束的，phone-webview 的状态带 `memory`，页面写「这个网页占用的内存太多：正在重新加载…」。
- 不循环：因为内存被结束的页面只自动重新加载一次；同一个地址十分钟内又被结束，Shell 关掉它的视图，页面写「这个网页又用完了内存，已关闭。按 OK 重新加载」，浏览器的标题是「打不开 · cn.bing.com」，按 OK 或菜单里的「重新加载」才再打开。Shell 的日志：`web view com.phone.browser/page/page: … ran out of memory again, … after the last time; not loaded again until Reload`。内核杀的也认得出来：组的 `oom_kill` 多了，或者范围已经被 systemd 停掉时内核自己的计数（`/proc/vmstat`）多了。
- 测试（`shell/weboom_test.go`）：照 018 的时间杀五次，旧代码杀五次、打开六次，新代码杀两次（自己重新加载一次）以后等用户；范围连组一起没了的那种；6T 的 SKU 给浏览器 1536 MB；每个 SKU 交给 WebKit 的上限都在 cgroup 的上限以下、每秒量。`make web-sandbox-test` 的 `TestWebSandboxMemoryPressure` 读 `webview.log` 第一行，核对 WebKit 真的收下了这些值。

量的（开发机的容器，WPE WebKit 2.48.3、x86-64，视图 1026×1890、缩放 4.5，CPU 上画，下面的数都是整棵网页进程树的峰值）：不设上限时同一个搜索结果页约 290–345 MB，新浪新闻首页约 477 MB，必应首页约 340 MB；旧设置下 512 MB 里新闻页到了 475 MB，WebKit 一直没动它。6T 上同一个搜索结果页在 512 MB 里装不下（WPE WebKit 2.52.6、ARM64），比开发机至少大一半，容器的数只能当下限：768 MB 不稳，1536 MB 留了三倍左右的余量。强制试过 WebKit 自己结束：上限 400 MB 时搜索页在常驻 357 MB 时被 WebKit 结束（`Unable to shrink memory footprint of process (357 MB) below the kill thresold (350 MB). Killed`），这时整棵树只到 305 MB，内核没动手；上限 512 MB 时新闻页在常驻 448 MB（整棵树 414 MB）时被结束。WebKit 量的常驻内存连着库的页面（开发机上约 180 MB，6T 上约 110 MB），所以上限小时它比 cgroup 早一点结束页面。

第 019 轮（带这个改动的镜像；USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；`W` 照 [39](39-oneplus-6t.md) §13.5；先做本节前面第 0–7 步里的第 1–3 步）：

1. 记下时间：`date '+%F %T'`；`grep -m1 MemTotal /proc/meminfo` 记下。`$W push`。
2. 打开浏览器，地址栏输入 018 崩了的那一页 `https://cn.bing.com/search?q=localhost%3A8791%2Fweb-test`，确认，等它画出来，记下秒数，拍照。用方向键一直往下翻到底，再翻回顶上（一两分钟）。应该：页面一直在，不写「这个网页崩溃了」；`grep 'web process for com.phone.browser: pid' /run/phone/shell.log | tail -1` 写着 `(memory 1536 MB)`；`grep 'memory limit' /run/phone/webview.log | tail -1` 写着 `memory limit 1344 MB (frees caches from 70%, more from 85%, ends the web process at 100%, measures every 1 s)`。
3. 再开三个页面：浏览器一次只开一页、没有标签页，每一个在地址栏里输入、确认，等它画出来，往下翻一翻：`news.sina.com.cn`、`baidu.com`、`bing.com`。最后按返回键回到搜索结果页。记下每一页画出来的秒数，哪一页写了「崩溃了」「占用的内存太多」或「又用完了内存」（拍照）。
4. 网页进程那一组：`g=$(find /sys/fs/cgroup -type d -name 'app-com.phone.browser.web-*.scope' | head -n 1); cat $g/memory.events $g/memory.peak`，记下 `oom_kill` 和峰值；`dmesg | grep -c 'Killed process'`。
5. 取日志：`grep -e 'web process' -e 'web view' /run/phone/shell.log > /tmp/web-shell.log`；`cp /run/phone/webview.log /tmp/webview.log`；`$W web-check`；`$W collect`。
- 应该：第 2、3 步每一页都画出来，没有一页被杀了以后自己重新加载第二次；`oom_kill` 是 0。真被结束了：页面写「这个网页占用的内存太多：正在重新加载…」或「这个网页崩溃了：正在重新加载…」，自己最多重新加载一次；十分钟里第二次时页面写「这个网页又用完了内存，已关闭。按 OK 重新加载」，不再自己重新加载，按 OK 才再打开；`shell.log` 里有 `ran out of memory`。
- 记到：本节的「**未上真机**」；第 1 步的 MemTotal；第 2、3 步的秒数和照片；第 4 步的数；`/tmp/web-shell.log`、`/tmp/webview.log` 交给机主。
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

在手机上做（整机，USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；用报告 011 的镜像或更新的。更旧的镜像也照做，记下是这种）：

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
9. 基带重启以后的 NMEA（0019、0020、0024；用带着它们的镜像，天气关着时做；电话和数据会断开）：`grep . /sys/class/remoteproc/*/name` 里名字是 `4080000.remoteproc` 的是基带，记下它的目录（比如 `remoteproc1`），也记下 `journalctl -b -u ModemManager --no-pager | grep -c 'Scheduled restart job'` 说的数（ModemManager 这次开机自动重启的次数；不看 `NRestarts`，§14.19 第 2 项）。`echo stop > /sys/class/remoteproc/remoteproc1/state`，几秒后 `echo start > /sys/class/remoteproc/remoteproc1/state`，再 `cat` 它是 `running`。写不进（`Permission denied`、`Invalid argument` 一类）：这一步不做，记下错误。等 `mmcli -L` 重新列出基带（一分钟左右），`qmicli -d qrtr://0 --loc-get-engine-lock` 还是 `mt`（0011），`journalctl -b -u ModemManager --no-pager | grep -c 'Scheduled restart job'` 还是记下的数：基带走了又回来时 ModemManager 没崩（0024 管的是这时解锁请求没得到回复，这一步造不出来；`journalctl -b -u ModemManager --no-pager | grep -e 'QMI operation failed' -e 'unlock GPS engine'` 看得出这次有没有）。再照第 3 步做：要有 `$GPGGA`、`$GPGSV`。`gnss-setup` 这时不再跑，有没有 `$GPRMC` 都对（RMC 是它打开的）。做完重启手机。
10. SUPL 服务器的主机名到没到基带（0022；用带着它的镜像，天气关着时做）：`mmcli -m any --location-status` 的 capabilities 里要有 `agps-msa` 或 `agps-msb`，都没有就是基带不报 A-GPS，这一步不做、记下来。先记下 `a-gps supl server` 那一行（可能是空的或 `--`）。`mmcli -m any --location-set-supl-server=supl.example.net:7275`，应该写 `successfully set SUPL server address`（example.net 是留给例子的域名，没有这台服务器；基带只在打开 A-GPS 时用 SUPL，Shell 只在配置的 `location.supl_server` 写着服务器时才打开，6T 没写）。这时 `--location-status` 显示的是 ModemManager 自己记下的，不算：`systemctl restart ModemManager`，等 `mmcli -L` 重新列出基带（一分钟左右），再看 `mmcli -m any --location-status`。ModemManager 开始时从基带读回服务器：`a-gps supl server: supl.example.net:7275` 是基带存下了这个主机名；空着或者还是原来的值，就是没到（不带 0022 的 1.24.2 发的是 0.0.0.0，读回来是空的）。做完把记下的值设回去（`--location-set-supl-server=<原来的值>`）；原来是空的就留着（ModemManager 没有清掉它的办法，不开 A-GPS 时基带不用它），记下这一点。
- 应该：第 1–3 步引擎解了锁、有 NMEA；第 4 步户外几分钟以内定位，第 4.2 步比 4.1 快，第 4.3 步几秒；第 5 步有网络位置（BeaconDB 认得时）；第 6 步选的城市一直在，不再要位置；第 8 步等定位时一直有图钉，关掉以后几秒内图钉消失、接收机跟着关；第 9 步基带重启以后还有 GGA、GSV，ModemManager 的重启次数没变；第 10 步重启 ModemManager 以后 `a-gps supl server` 是设的主机名。
- 记到：本节和 [22](22-developer-api.md) §4.7 的「**未上真机**」；第 4 步有定位时，板子文件的 `unverified` 删掉 `gnss`；第 4 步三种的秒数（连同时钟对不对）、第 5 步的结果写进 [39](39-oneplus-6t.md) §16 新的一节。第 2 步还是 `all`、第 3 步一句 NMEA 都没有：`journalctl -b -u ModemManager -u phone-qcom-gnss --no-pager | grep -i -e loc -e gnss -e lock` 交给机主。第 8 步图钉关掉以后一直不消失（接收机没关，费电）或者根本不出现：截图和 `grep 'location:' /run/phone/shell.log | tail -20` 交给机主。第 9 步没有 GGA、GSV：`journalctl -b -u ModemManager --no-pager | grep -i -e nmea -e 'gps engine'` 交给机主（`couldn't setup required NMEA traces` 是设种类没成）；它的重启次数多了：`journalctl -b -u ModemManager --no-pager | tail -60` 交给机主。第 10 步读回来不是设的主机名：`journalctl -b -u ModemManager --no-pager | grep -i supl` 交给机主。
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
  1. 带 gctrace 跑门槛里 CPU 的两次：`$W --perf cpu-full,cpu-target --perf-env GODEBUG=gctrace=1 perf collect`。每次的 `perf-<路>-<大小>.log`（那次的 `journalctl -u phone-display`）里有 Shell 的 `gc N @…` 行；`perf-<路>-<大小>.dump.json` 是那次的 Shell 放完操作时写的 dump（其中的 `go`），`.allocs.pprof` 是它的分配 profile（[39](39-oneplus-6t.md) §8.1）。
  2. 在电脑上，每次（`<结果>` 是 `build/phone/oneplus-fajita-t9/results/<这次>`）：`python3 tools/perf/gc.py --name cpu-full <结果>/perf-cpu-full.dump.json <结果>/perf-cpu-full.log`，`go tool pprof -sample_index=alloc_space -top <结果>/perf-cpu-full.allocs.pprof | head -n 20`。`perf.txt` 里 `key p95 by part` 那一行是按键各段的 p95，`shell_loop`、`shell_frame` 两段是 Shell 的。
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

要的镜像：合入 kario 这次改动的整机镜像，按 `SKU=oneplus-fajita-t9` 构建（板子 `nfc = "netlink"`；2026-12-23 起 `phone-sku` 为它启用 `phone-nfcnetlink.socket`：nfcd 照旧是共用的单元，私有网络、只有 `AF_UNIX`、没有能力，内核 NFC 子系统的命令由小助手 phone-nfcnetlink 的实例替它发，[30](30-nfc.md) §8.4、[17](17-app-sandbox.md) §5.8；**未上真机**，第 3 步查它。2026-12-15 到 2026-12-23 的镜像装的是 nfcd 的 drop-in `phone-nfcd.service.d/netlink.conf`，那样的镜像照这一节 2026-12-23 以前的版本查（git 历史））。内核的四个 NFC 选项 Nura 的基础配置本来就有，kario-bsp 的 `phone-fajita.cfg` 把它们固定了下来。chroot 那条路不测这一项（Shell 和 nfcd 在 Nura 的系统里，和整机不一样）。

要准备的：两张 NTAG213 / 215 / 216 一类的 Type 2 标签（便宜的白卡、贴纸都是），用别的手机（比如安卓上的 NFC Tools）写好：一张写一个 https 网址，一张写一段文字（中文、英文各一行最好）；有的话再加一张写了 NDEF 的 Type 4 卡（DESFire、NTAG 424 一类）。可选：一张小区的门禁卡（多半是 MIFARE Classic）。

- 跑（整机，连着 USB 控制台，[39](39-oneplus-6t.md) §7）：
  1. 可选，先在 Nura 上看驱动（不用新镜像）：开进 Nura，`lsmod | grep -e nxp_nci -e '^nci' -e '^nfc'`、`ls /sys/class/nfc/`、`dmesg | grep -i -e nxp-nci -e nfc`。记下有没有 `nfc0`、有没有探测的错误。
  2. 刷入整机镜像（[39](39-oneplus-6t.md) §13.5），开机后：

     ```
     lsmod | grep -e nxp_nci -e '^nci' -e '^nfc'
     ls /sys/class/nfc/ /sys/bus/i2c/drivers/nxp-nci_i2c/
     dmesg | grep -i -e nxp-nci -e nfc
     journalctl -u phone-nfcd -b | head -n 20
     journalctl -u 'phone-nfcnetlink@*' -b | head -n 20
     systemctl status phone-nfcd | head -n 5
     ```

  3. nfcd 的沙箱和小助手（2026-12-23）：

     ```
     systemctl show phone-nfcd -p PrivateNetwork -p RestrictAddressFamilies -p DropInPaths -p AmbientCapabilities -p CapabilityBoundingSet
     systemctl is-enabled phone-nfcnetlink.socket
     ls -l /run/phone/nfcnetlink.sock
     systemctl list-units --no-legend 'phone-nfcnetlink@*'
     systemctl show 'phone-nfcnetlink@*' -p User -p PrivateNetwork -p RestrictAddressFamilies -p AmbientCapabilities -p CapabilityBoundingSet -p DevicePolicy
     for p in $(systemctl show -p MainPID --value phone-nfcd 'phone-nfcnetlink@*'); do grep -e CapEff -e CapBnd -e 'Seccomp:' /proc/$p/status; done
     ```

     然后回到待机界面，亮屏、不锁，贴一次写了网址的标签：照样弹出「NFC 标签」，按返回键关掉。再结束助手：`systemctl kill -s KILL 'phone-nfcnetlink@*'`，等五秒，再跑一遍上面 `systemctl list-units` 那一行和 `journalctl -u phone-nfcd -b | tail -n 5`，再贴一次这张标签。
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
  - 第 2 步：`nxp_nci_i2c`、`nxp_nci`、`nci`、`nfc` 四个模块都在，有 `nfc0`，`nxp-nci_i2c` 下面绑着一个 `<总线>-0028`，dmesg 没有 `nxp-nci` 的错误；nfcd 的日志里有 `kernel NFC device nfc0 (nxp-nci_i2c) on /run/phone/nfcd.sock`，`active (running)`，没有反复重启；助手的实例的日志里有 `phone-nfcnetlink: no netlink socket but generic netlink from here on`（它自己的 seccomp 过滤器，[30](30-nfc.md) §8.4；2026-12-23 以前这一行在 nfcd 的日志里），没有 `refused`。
  - 第 3 步（2026-12-23 起）：nfcd 是 `PrivateNetwork=yes`，`RestrictAddressFamilies` 只有 `AF_UNIX`，`DropInPaths` 是空的，`AmbientCapabilities` 是空的，`CapabilityBoundingSet` 是空的（nfcd 解析的是谁都能贴上来的标签，不能上网，也不留能力）；`phone-nfcnetlink.socket` 是 `enabled`；`/run/phone/nfcnetlink.sock` 是 `srw-rw----`、`root phone-nfcd`；正好一个 `phone-nfcnetlink@…` 实例在跑（nfcd 的那个连接），它是 `User=phone-nfcnetlink`、`PrivateNetwork=no`，`RestrictAddressFamilies` 是 `AF_NETLINK AF_NFC`，没有 `AF_INET`、`AF_INET6`、`AF_PACKET`，`AmbientCapabilities` 和 `CapabilityBoundingSet` 都只有 `cap_net_admin`，`DevicePolicy=closed`；`/proc` 里 nfcd 的 `CapEff`、`CapBnd` 都是 `0000000000000000`，助手的都是 `0000000000001000`，两个的 `Seccomp:` 都是 `2`；标签照样弹出（助手的过滤器装上以后照样读标签：读到时开的 `AF_NFC` 套接字它不管）。结束助手以后：nfcd 的日志最后写 `the controller went away`，systemd 重启它（几秒以内），又有一个新的 `phone-nfcnetlink@…` 实例，标签照样弹出。
  - 第 5–8 步：贴上一两秒内弹出；Shell 的日志每贴一次一行 `nfc tag <UID>: 1 records, link true`（文字标签 `link false`），一直贴着不多出行；nfcd 的日志里没有 `looking for tags:` 和 `NDEF:` 的错误。
- 记到：本节、第 3 步对上了的话 [24](24-sku-framework.md) §8.4 和 [30](30-nfc.md) §8.4 里 phone-nfcnetlink 的「未上真机」（[30](30-nfc.md) §8.4、[17](17-app-sandbox.md) §5.8 里助手的过滤器和 nfcd 没有能力的也是）、[30](30-nfc.md) 的状态行和 §8.4「未上真机、未核实」的各条（读到标签了没有、读全了没有、能读的距离、门禁卡读不读得到）、[24](24-sku-framework.md) §6.1 的 NFC 一条、[13](13-prototype.md) §5 里「NFC 标签」那一行；读到标签以后，板子文件 `unverified` 里删掉 `nfc`。标签和门禁卡的 UID 不写进文档。
- 不行的时候，照下面分清是哪一段，把第 2、3、10 步的输出交给机主：
  - 没有 `nfc0`、模块都在：探测失败，看 dmesg 的错误码；`find /sys/firmware/devicetree/base -name 'nfc@28'` 看设备树里有没有这个节点。模块不在：`modprobe nxp_nci_i2c`，记下报错（锁定模式下没签名的模块不让加载）。
  - nfcd 反复重启，日志写 `no NFC netlink helper (phone-nfcnetlink.socket)`：套接字没启用（第 3 步 `is-enabled` 不是 `enabled`），镜像不是按这台手机的 SKU 构建的（`PHONE_SKU_NFC_NETLINK`，[24](24-sku-framework.md) §3）。
  - nfcd 反复重启，日志写 `the NFC netlink helper hung up` 或 `the controller went away`，助手的日志里有 `refused`：助手拒了 nfcd 的一条命令，或者不认 nfcd 的用户，把助手的日志整段交上来（`journalctl -u 'phone-nfcnetlink@*' -b`）。助手的日志写 `the kernel has no NFC subsystem`：`nfc` 模块没加载，或者助手不在最初的网络命名空间里（第 3 步它的 `PrivateNetwork` 不是 `no`）。
  - nfcd 的日志里 `nfc device nfc0: up:` 后面是 `operation not permitted`：助手没拿到 `CAP_NET_ADMIN`，看第 3 步助手的 `AmbientCapabilities`、`CapabilityBoundingSet` 和 `CapEff`。
  - 助手的日志写 `generic netlink only: seccomp:` 或 `generic netlink only: no_new_privs:`：它连上了内核，却装不上自己的过滤器（[30](30-nfc.md) §8.4），把这一行和第 3 步的 `Seccomp:` 交上来。
  - nfcd 反复重启：日志写 `the kernel has no NFC subsystem`（`nfc` 模块没加载）、`no nfc device`（30 秒里没等到 `nfc0`）或 `nfc device nfc0: up:` 后面的错误（控制器没初始化，连同 dmesg 交上来）；`journalctl -u phone-nfcd -b` 里第一条错误最要紧。
  - nfcd 正常、一直读不到标签（Shell 的日志里没有 `nfc tag`）：射频没起来。先查参考时钟（[30](30-nfc.md) §8.4）：`mount -t debugfs none /sys/kernel/debug`、`grep -i bb_clk /sys/kernel/debug/clk/clk_summary`，记下 `ln_bb_clk` 几个时钟的开关；dmesg 里 `nci` 的超时。
  - 读到了 UID，没有内容（`0 records`）：nfcd 日志里 `tag <UID>: NDEF:` 那一行写着 Type 2 的哪一页 `READ` 出错，或者 Type 4 的哪条命令出错；换一张别家的标签再试一次。
- 不要：在这台手机上写标签（nfcd 不写，别的工具也别装）；`rmmod` 正在用的 NFC 模块（nfcd 会退出、由 systemd 重启，日志就乱了）；拿银行卡、交通卡来试（nfcd 会给 ISO-DEP 的卡发一条 NDEF 的 SELECT，不扣钱，但没必要）。

### 14.35 相机：取景、拍照和扫码（整机；报告 011 上开机认出了三个摄像头，取景、拍照、扫码**未上真机**）

6T 有三个摄像头：后置的主摄 IMX519 和第二个 IMX376K（各带一个对焦马达 LC898217XC），前置的 IMX371（定焦，四合一的像素）。它们都接在 CAMSS 上，传感器和马达挂在它的 CCI 总线上；镜像内核的设备树（`sdm845-7.1-rc1-r0`）里都有，驱动是 sdm845-mainline 的。CAMSS 的 ISP 没有 Linux 驱动，Kario 和 Nura 一样用 libcamera 0.8.0 的 simple 管线和软件 ISP：去马赛克在 GPU 上，曝光和白平衡在 CPU 上。补丁和调校文件也照 Nura 的来：两个补丁，第二个把 IMX371 的四合一像素按 2×2 读，没有它前置的颜色是错的；三个传感器的调校文件（黑电平、颜色矩阵）。这些在 kario 钉的 kario-bsp（`yocto/kas/phone-fajita.yml`）的相机部分里（内核选项、libcamera 的 append、机器装的包）。报告 011 的镜像里有：开机时 phone-mediad 列出 `camera: front imx371 (…)`、`camera: back imx519 (…)`、`camera: back imx376 (…)`。没有这些的旧镜像里 mediad 照旧用 vivid。

mediad 自己不链接 libcamera，只在要帧时起 `/usr/lib/phone/bin/phone-camerad`：取景框、扫码、视频通话的本地画面。mediad 以自己的用户 phone-mediad 跑（2026-12-15，[17](17-app-sandbox.md) §5.8），它连 `/run/phone/camerad.sock`，systemd 给每个连接起一个 `phone-camerad@.service` 的实例（root），实例替它经 `phone-sandbox` 用助手策略起助手（[24](24-sku-framework.md) §8.4、[17](17-app-sandbox.md) §2），连接就是助手的套接字：自己的 uid 9900，组是 video；网络命名空间是空的；Landlock 只许打开相机的设备节点（`/dev/media*`、`/dev/video*`、`/dev/v4l-subdev*`、`/dev/dma_heap/*`、`/dev/udmabuf`）和 GPU 的渲染节点；加上 seccomp。`/dev/dma_heap/*` 由 phone-camerad 的 udev 规则交给 video 组。帧是竖着的 1200×1600、每秒 15 帧（照传感器的 `rotation` 转过来），经一块封住的共享内存交给 mediad，取景框按自己的大小裁中间。拍照存整幅 1200×1600 的 JPEG，等到第 8 帧以后才拍，那时曝光已经稳住。没人看 3 秒后 mediad 关掉它，摄像头断电；换前后摄像头时，前一个还有人看就再等 1 秒。对焦是 phone-camerad 自己做的（simple 管线不管对焦）：照画面的清晰度把镜头先粗后细扫一遍；画面清晰度掉到一半以下时再扫，扫码试了 12 次读不出时也再扫。后置有两个，用的是设备树里排在前面的 IMX519。mediad 启动时 phone-camerad 一个也没列出来（摄像头的驱动还没探测完）时，一分钟内每 5 秒再列一次，这期间用合成的画面；一分钟后还没有，才用 V4L2 的摄像头（vivid）：V4L2 的摄像头一打开就一直出帧，到 mediad 退出。

- 跑（整机，[39](39-oneplus-6t.md) §13.5 以后，连着 USB 控制台，[39](39-oneplus-6t.md) §7）：
  1. 驱动：`lsmod | grep -e camss -e imx -e lc898217xc -e cci`，`dmesg | grep -i -e camss -e imx519 -e imx376 -e imx371 -e lc898217 -e cci`，`cat /sys/class/video4linux/*/name | sort | uniq -c`，`ls -l /dev/media* /dev/v4l-subdev* /dev/dma_heap/ /dev/udmabuf /dev/dri/`。
  2. 不经沙箱，只看 libcamera（`cam` 在 libcamera-tools 里，bring-up 镜像装着它）：先 `systemctl stop phone-mediad`（它的 phone-camerad 开着摄像头时 `cam` 打不开），然后 `cam -l`，再 `LIBCAMERA_LOG_LEVELS='*:INFO' cam -c 1 -C 30 2>&1 | tail -40`。
  3. 经 mediad：`systemctl restart phone-mediad`（平时是套接字叫起它的，`restart` 马上起），然后 `journalctl -u phone-mediad -b | grep camera`。
  4. 相机应用：打开取景框，对着窗边、室内各看几秒；对着 30 cm 外的一页字等它对上焦；按 OK 拍照，在图片里打开这张。关掉取景框，等 5 秒，再 `journalctl -u phone-mediad -b | grep camera`。
  5. 扫码：在电脑的终端里打一个二维码（`qrencode -t ANSIUTF8 'WIFI:S:test;T:WPA;P:12345678;;'`，或者网页上的任何二维码），在支付示例里点「扫一扫」对着它；然后 `journalctl -u phone-mediad -b | grep 'scan '`。
  6. 前置：在聊天示例里和张三的会话里按 F2 视频通话，看小窗里的本地画面，再挂断；工厂测试的「前置摄像头」一项见 §14.24 第 4 步。
  7. 看沙箱：取景框开着时 `ps -o pid,user,group,args -C phone-camerad`，`cat /proc/$(pgrep -f phone-camerad | head -n 1)/status | grep -e Uid -e Gid -e Seccomp -e NoNewPrivs`，`ls -l /proc/$(pgrep -f phone-camerad | head -n 1)/ns/net /proc/1/ns/net`；`ps -o user,group,args -C phone-mediad`，`systemctl list-units --no-legend 'phone-camerad@*'`，`grep -e CapBnd -e Seccomp /proc/$(systemctl show -P MainPID "$(systemctl list-units --no-legend --plain 'phone-camerad@*' | awk 'NR==1 { print $1 }')")/status`；关掉取景框 5 秒后再 `systemctl list-units --no-legend 'phone-camerad@*'`。
- 应该：
  1. 模块 `qcom_camss`、`i2c_qcom_cci`、`camcc_sdm845`、`imx519`、`imx376`、`imx371`、`lc898217xc` 都在；dmesg 里三个传感器都探测到了，没有 `failed`、`probe ... -110`、`-ENODEV`。`/dev/dma_heap/` 里有 `system`，也许还有 `linux,cma` 或 `reserved`，组都是 video；`/dev/dri/renderD128` 有，权限 `crw-rw-rw-`。
  2. `cam -l` 列出三个摄像头，id 是 `/base/soc@0/cci@ac4a000/i2c-bus@0/camera@10`、`.../i2c-bus@0/camera@1a`、`.../i2c-bus@1/camera@10`，型号 imx371、imx519、imx376（`cam -l` 的排列不一定是这个顺序）。`cam -c 1 -C 30` 拍到 30 帧；日志里没有 `EGL not available, falling back to CPU debayer`（有它就是 GPU 那段没起来，在 CPU 上做的），没有 `Failed to allocate`。
  3. 日志三行 `camera: front imx371 (...)`、`camera: back imx519 (...)`、`camera: back imx376 (...)`，然后什么也没有，摄像头这时还关着。
  4. 打开取景框不到 2 秒出画面，日志 `camera on: back imx519, 1200x1600 from <像素格式> <libcamera 给的大小>, orientation <度>, lens true`。竖着拿手机时画面上就是上，没转 90°，左右和实际一样；白纸是白的，不偏绿、不偏紫；从窗边转到室内，几秒内亮度稳住；字在几秒内对上焦，对上以后不再前后拉。照片在图片里是 1200×1600。关掉取景框以后日志有 `camera off after <n> frames`，`pgrep phone-camerad` 什么也没有。
  5. 几秒内读出（日志 `scan …: read a code of <n> bytes on try <k>`），支付示例说「无法识别的二维码」（它只认商户码，读出来了才会这样说）。
  6. 本地画面来自前置的 IMX371（日志 `camera on: front imx371`），颜色正常，没有一格一格的花纹。
  7. phone-camerad 的用户是 9900、组 video；`NoNewPrivs: 1`，`Seccomp: 2`；它的 `ns/net` 和 1 号进程的不一样。mediad 的用户是 phone-mediad；取景框开着时有一个 `phone-camerad@` 的实例在跑，它的 `CapBnd` 是 `00000000002000e0`（`CAP_KILL`、`CAP_SETGID`、`CAP_SETUID`、`CAP_SYS_ADMIN`），`Seccomp: 2`（systemd 的过滤器，2026-12-16 起）；关掉取景框 5 秒后一个也没有。
- 记到：本节、[24](24-sku-framework.md) §8.4 和 [19](19-core-apps.md) 相机一行的「**未上真机**」，[13](13-prototype.md) §5 表里「相机：libcamera 的摄像头（6T）」一行（自测 `--only '^相机：libcamera'`，§14.1）。三个传感器、CAMSS 和对焦马达都对了，就把 `sku/skus/oneplus-fajita-t9.toml` 的 `optional = ["camera.*"]` 去掉。不对的地方照下面分清是哪一段：
  - 第 1 步就没有：内核或设备树的事，把 dmesg 的那几行交给机主（kario-bsp 的相机部分、`phone-fajita.cfg`）。
  - `cam -l` 没有、dmesg 却好：看 `LIBCAMERA_LOG_LEVELS='*:DEBUG' cam -l` 里 `SimplePipeline` 的那几行（管线认不认这个 CAMSS）。
  - `cam` 好、mediad 没有：`journalctl -u phone-mediad -b | grep -e camera -e phone-camerad`，再看助手和实例的日志 `journalctl -b -u 'phone-camerad@*'`（2026-12-15 起助手的 stderr、libcamera 的日志在这里），有 `Permission denied`、`Operation not permitted` 就是沙箱或 udev 规则少给了东西（哪个节点）；`refused` 是实例不认 mediad（看 mediad 的用户和组）。不改沙箱，把那几行交上来。有 `Address family not supported` 或 `fork/exec` 时的 `operation not permitted`，可能是实例的 seccomp（2026-12-16 起，[17](17-app-sandbox.md) §5.8）：只为分清是哪一项，照下面的办法写一份附加配置 `[Service]\nRestrictAddressFamilies=\nRestrictNamespaces=no\n`，关掉取景框再打开；好了就一项一项拿回去，看是哪一项，记下来交上，再删掉这份配置。要 libcamera 更多的日志（设置给的是助手，所以写在实例的单元上）：`mkdir -p /run/systemd/system/phone-camerad@.service.d && printf '[Service]\nEnvironment=LIBCAMERA_LOG_LEVELS=*:INFO\n' > /run/systemd/system/phone-camerad@.service.d/lc.conf && systemctl daemon-reload`，关掉取景框再打开（下一个实例就带上；§14.1 的办法，重启手机就没了）。
  - GPU 那段不行（`phone-camerad@*` 的日志里有 EGL 的错，或者画面是黑的）：同一个 drop-in 再加 `Environment=LIBCAMERA_SOFTISP_MODE=cpu` 改在 CPU 上去马赛克，看画面出不出来、每秒几帧；两种都记下。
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

准备：整机镜像，能用的卡（中国移动），第二部手机当对方（第 6 步要第三部），USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）。记下时间 `date '+%F %T'`，另开一个 SSH：`journalctl -f -u ModemManager -u phone-telephonyd -u phone-smsd`。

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
11. 没有 SIM 卡时的紧急号码按国家（2026-12-06 起，[04](04-ui-language-telephonyd.md)「紧急号码」「ModemManager 和紧急号码」两条；只看，不拨；**未上真机**）：卡托拔着、状态栏「无 SIM 卡」以后，`systemctl show ModemManager -p Environment` 里应该有 `MM_EMERGENCY_NUMBERS_FILE=/run/phone/telephony/emergency-numbers`；`cat /run/phone/telephony/emergency-numbers` 应该一行一个，有 112、911、110、120、119、122（在中国）；`journalctl -u phone-telephonyd | grep -E 'emergency numbers|networks within reach'` 应该有 `networks within reach: MCC 460` 和 `emergency numbers 112 911 110 120 119 122 (CN's, from a network within reach)`。如果是 `no networks within reach from ModemManager (…)`，后面跟着 `from the last network seen` 或 `from the region`，记下这几行：基带没卡时不报小区，或者镜像里没有补丁 0018（这时国家按上次注册的网络或地区定，120 还是紧急号码，换了国家就不对了）。`mmcli -m any --get-cell-info` 只记下有没有 `operator id` 那一行和它的值（不记小区号、位置码）。再左软键、`*` 锁上键盘，打 120：屏上应该是「紧急号码 120 · 按通话键拨打」；**不要按通话键**，按挂断键回到待机，左软键、`*` 解锁。插回卡托，一分钟内信号回来。120 在没卡时能不能真的拨通（基带当不当它是紧急呼叫）不试：会接到真的急救中心。
- 记到：[04](04-ui-language-telephonyd.md)「紧急号码」一条的「未上真机」「未验证」，「射频与移动数据」一条没插卡时的飞行模式，[11](11-platform-architecture.md) §16「飞行模式」一条，本节；第 1、5 步的秒数，第 5 步电话和短信说的话（说的是英文原话或不清楚时，交给机主，Shell 那边可以再翻），第 9 步的 `power state`，第 10 步哪一种、第几次不对，第 11 步的那几行日志和 `operator id`（[04](04-ui-language-telephonyd.md)「ModemManager 和紧急号码」一条的「未上真机」）。
- 不要：拨紧急号码（112、110、119、120 都会真的接到应急部门）；在开车或别人要用电话时试；把日志里的号码、IMSI、ICCID 贴出来。

### 14.38 两小时的浸泡（整机；**未上真机**）

QEMU 上的两小时见 [40](40-testing.md) §11：140 轮，每分钟采一次每个进程的 RSS、描述符、线程和 Shell 的 goroutine，没有判定为泄漏的增长。6T 上要看的是同样的曲线在真的内核、真的内存和 8 个核上是不是也平。镜像跑完会关机，`/tmp` 里的样本跟着没了，所以边跑边经 USB 拷回电脑。

1. 在电脑上把启动镜像的命令行里的 `phone.gui=1` 换成 `phone.soak=140`（不起平常的 Shell，浸泡的 Shell 自己起服务），只用 `fastboot boot` 起这一次，什么也不写进手机（[39](39-oneplus-6t.md) §5 的 `boot-with`；`~/kario-images` 是刷进手机的那次构建的镜像目录，A/B 布局再加 `--layout ab`）：

   ```
   yocto/fajita-flash.sh -d ~/kario-images -n boot-with -phone.gui=1 phone.soak=140    # 只打印新的命令行
   yocto/fajita-flash.sh -d ~/kario-images boot-with -phone.gui=1 phone.soak=140
   ```

   打印出来的命令行里没有 `phone.gui=1`，最后一个词是 `phone.soak=140`，别的词和镜像里的一样、顺序不变。

2. 开机后照 [39](39-oneplus-6t.md) §7 连上 USB 网络，在电脑上每 5 分钟拷一次，手机关机时循环自己停：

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
p=$(for q in $(pidof renderer phone-paint); do tr '\0' ' ' < /proc/$q/cmdline | grep -q -- --headless || echo $q; done | head -n 1)
n() { cat /proc/$p/task/*/status | awk '/^voluntary_ctxt_switches/ {n += $2} END {print n}'; }
c() { cat /proc/$p/task/*/schedstat | awk '{n += $1} END {print n}'; }
w() { a=$(n); b=$(c); sleep "$1"; echo "$1 s: $(($(n) - a)) wake-ups, $((($(c) - b) / 1000000)) ms CPU"; grep -E 'VmRSS|VmHWM|RssAnon|RssFile' /proc/$p/status; }
```

  2. 亮着闲着，各量一次：待机界面不动（拔掉充电线）`w 60`；短信 › 新短信，光标在号码框里闪 `w 60`；插上充电线回到待机（没充满时电池在动）`w 60`；让第二部手机打过来，响着时 `w 20`，挂断。
  3. 熄屏：插着线，按电源键熄屏，马上 `w 60`；这 60 s 里让第二部手机发一条短信。完了 `journalctl -b -o short-precise --since -2min | grep -i -e suspend -e sleep` 看这段时间里挂起过没有。
  4. 用一阵：通讯录、短信、设置、图库（看几张照片）各进出两遍，回到待机，`grep -E 'VmRSS|VmHWM|RssAnon|RssFile' /proc/$p/status`；再各两遍，再看一次。然后 `phone-shell --dump`，`grep -o '"wakes": *[0-9]*' /run/phone/paint-stats.json`（这次 Shell 起来以来没有消息时醒来的次数）。
  5. 熄屏以后的内存（**未上真机**）：第 4 步之后进出一次通讯录，`grep VmRSS /proc/$p/status`；按电源键熄屏，等 2 s，再 `grep -E 'VmRSS|RssAnon' /proc/$p/status`，`phone-shell --dump` 后 `grep -o '"pictures": *{[^}]*}' /run/phone/paint-stats.json`（熄屏时还留着的整屏图，按谁留着，字节）。
  6. GPU 路径（可选，照 [39](39-oneplus-6t.md) §8.1 的 `gpu.conf` 设 `PHONE_PAINT_GPU=1`，重启 `phone-display`）：再做第 4 步，加上 `for f in /proc/$p/fdinfo/*; do grep -H '^drm-' "$f"; done`（内核给的话，`drm-total-*`、`drm-resident-*` 是这个进程的 GPU 内存）。完了删掉 drop-in，`systemctl daemon-reload`，重启 `phone-display`。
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
6. 满着断电（QEMU 上的 `make yocto-fulldata-test` 照这样做，2026-12-14 ✓，[19](19-core-apps.md) §1.6；**未上真机**）：还有空间时先在设置里设一个锁屏 PIN 码，打开一次计算器再回到主屏（应用第一次运行时才有自己的 uid 和数据目录）。照 `yocto/meta-phone/recipes-phone/phone-ota/files/fulldata-test` 那样写满：先以计算器的 uid、在它的沙箱里写一个文件，直到报 `No space left on device`（ext4 给 root 留的那部分还空着）：`a=/var/lib/phone/apps/com.phone.calc; uid=$(ls -lnd $a | awk '{print $3}'); /usr/lib/phone/bin/phone-sandbox "{\"uid\": $uid, \"namespaces\": false, \"data_dir\": \"$a\", \"code\": [\"/usr\", \"/bin\", \"/lib\"], \"read_only\": [\"/etc\", \"/proc\"], \"read_files\": [], \"net\": false}" "$(command -v dd)" if=/dev/zero of=$a/fulldata.fill bs=1M`；再以 root 往同一个文件接着写，直到 root 也报 `No space left on device`：`dd if=/dev/zero bs=1M >> $a/fulldata.fill; dd if=/dev/zero bs=1k >> $a/fulldata.fill; sync`，`df -B1M /var/lib/phone` 的 `Available` 是 0。然后拔电池：6T 的电池拔不下来，照 §14.41 用 `echo b > /proc/sysrq-trigger` 代替（不写回页缓存就重启，数据分区没有正常卸下）。起来以后还是满的，应该：
   - 数据分区查过、没什么可修：`journalctl -b -k --no-pager | grep phone-initramfs` 有 `userdata: not unmounted cleanly (the phone switched off or crashed): checking …` 和 `userdata: checked, nothing to repair`，没有 `checked and repaired`、`not repaired`；通知中心里没有「设置 · 有些文件修复过了」；`/var/lib/slots/data-check` 不在，或者它的 `boot=` 不是 `cat /proc/sys/kernel/random/boot_id` 说的这次开机。
   - 服务都在：`systemctl --failed` 里没有 `phone-` 开头的；`systemctl show -p Id -p ActiveState -p NRestarts phone-telephonyd phone-smsd phone-pushd phone-nfcd phone-keystored phone-imed` 每个的 `NRestarts` 都是 0（phone-keystored 和 phone-imed 第一次被用到时才起，还没起的是 `inactive`）；横幅和通知中心里还是「设置 · 存储空间已满」。
   - 锁屏 PIN 码照样用：按电源键锁屏，再用 PIN 码解开；在短信里打几个字，输入法照常。
   然后 `rm /var/lib/phone/apps/com.phone.calc/fulldata.fill`，不重启手机、不重启任何服务：30 秒内「存储空间已满」的通知自己消失，相机能打开取景框，`df -B1M /var/lib/phone` 的 `Available` 回到开头记下的那么多。最后在设置里删掉 PIN 码。
- 记到：[19](19-core-apps.md) §1.6 的状态，[13](13-prototype.md) 的「存储空间快满了」「存储空间满了不能拍照」两行，本节。phone-smsd 和 phone-display 的日志里和存储有关的行给机主；第 6 步 initramfs 的那几行和六个服务的 `NRestarts` 也给机主（[43](43-phone-partitions.md) §8.7）。
- 不要：在 `/var/lib/phone` 以外的分区上写满（系统分区是只读的，`/tmp` 是内存）；做完不删填充文件；在第 6 步满着的时候改或删 PIN 码（写不进，先腾出空间）。

### 14.41 断电不坏状态：写到一半重启（整机；**未上真机**）

开发机上做完、测过的（[11](11-platform-architecture.md) §17，第一到第七轮）：状态文件整份写（临时文件、fsync、改名、fsync 目录），坏了照副本读；相册收进的视频、换机收下的文件、小程序的安装在列出或换上之前 fsync；启动状态和槽的描述改名之前 `sync`。单元测试里的「断电」是让写停在一半（限制文件大小、停在每一步之后）；QEMU 上真的断过电（`sysrq b`，[11](11-platform-architecture.md) §17「QEMU 上真的断电」，2026-12-12 ✓）：页缓存丢了以后 ext4 照 fsync 的顺序留下了文件。QEMU 的虚拟盘不丢已经交给它的写，UFS 自己的写缓存是不是也照这个顺序，只有真机答得了。6T 的电池拔不下来，用两种不同步的重启代替：`sysrq` 的 `b`（内核不写回页缓存就重启，存储一直有电，[25](25-system-update.md) 的断电测试也用它），和按住电源键到 PMIC 复位（§14.10「按住电源键不放」；复位时存储断不断电**未验证**）。

准备：这棵树合并这项以后构建的整机镜像（[39](39-oneplus-6t.md) §13.5 走完）；`phone-abslot status` 里这次的槽 `successful`（§14.13：标过成功的槽，不同步重启不往下数次数）；`ls /proc/sysrq-trigger` 在。

1. 存着就重启：设置里改三样（比如熄屏时间、铃声、一个应用的一项权限），改完最后一样立刻在 USB 控制台（[39](39-oneplus-6t.md) §7）`echo b > /proc/sysrq-trigger`。起来以后每一样是改之前的或改之后的，没有回到默认值的。做三次，每次最后改的不一样。
2. 写大文件时重启：照 §14.8 连上电脑，经浏览器（`http://10.71.0.1`）往相册传一段 200 MB 以上的视频，进度过半时 `echo b > /proc/sysrq-trigger`。起来以后打开相册：要么没有这段视频，要么有、放得完、大小和电脑上的一样；没有放不出来的、0 字节的条目。`journalctl -b --no-pager | grep 'media: removed'` 应该有一行（被打断的拷贝删掉了）。
3. 第 1 步再做一次，这次不用 `sysrq`，改完按住电源键直到手机复位（记下按了几秒）。
4. 每次起来以后：
   - `journalctl -b --no-pager | grep -e 'read the copy' -e 'damaged' -e 'cut short'`：记下每一行（哪个文件照副本读了、哪个挪成了 `.damaged`）。照副本读是预料之中的；挪成 `.damaged`、两份都坏了的，要连同前面在做什么一起记下。
   - `find /var/lib/phone /var/lib/slots -name '.*.tmp' -o -name '.copy-*' | wc -l`：被打断的写入留下的临时文件，下一次写同一个文件时删掉；只记个数。
   - `phone-abslot status`：还是这个槽、`successful`。
   - 启动状态和当前槽的描述（initramfs 每次开机写，`keep_booted`，第七轮）：`cat /var/lib/slots/boot` 是四行（`slot=`、`good=`、`tries=`、`booted=`，`booted` 是 `phone-abslot status` 说的这个槽），后面一行 `md5=`（kario-bsp 的 `rauc-abl` 从 pin-57fc099 起也写它，kario 2026-12-10 起钉它，所以 018 起的镜像都有；[25](25-system-update.md) §1.1），`cmp /var/lib/slots/boot /var/lib/slots/boot.bak` 没有输出；`grep -c '^root_hash=[0-9a-f]\{64\}$' /var/lib/slots/rootfs_<这个槽>.verity` 是 1。`ls /var/lib/slots/*.new` 有的话记下名字（写到一半被打断的，下次开机再写）。
5. QEMU 上的断电测试在手机上（`make yocto-statecut-test` 做的，[11](11-platform-architecture.md) §17「QEMU 上真的断电」）：USB 控制台里 `phone-statecut check /var/lib/phone/statecut`，最后一行是 `next: <点>`；接着 `phone-statecut cut /var/lib/phone/statecut <点>`：它用 `statefile` 写完一轮，在下一轮的这一处 `sysrq b`，手机重启。起来以后先做第 4 步，再 `phone-statecut check /var/lib/phone/statecut`，记下每一行（`cut <n> (<点>): …`，最后一行之前是 `PASS` 或 `FAIL (…)`），照最后一行的 `next:` 再 cut。七次以后最后一行是 `done: 7 cuts`；然后 `rm -r /var/lib/phone/statecut`。`FAIL` 里说 `the cut lost no page cache` 的，那次重启没丢页缓存，不算数；别的 `FAIL` 照原样记下，连同那次 cut 的点。
- 记到：[11](11-platform-architecture.md) §17 第六轮那几条、「换应用的代码」「启动状态和槽的描述」和「QEMU 上真的断电」里的「**未上真机**」、本节；照副本读、挪开的文件名和次数，第 5 步每次 `check` 的输出，交给机主。
- 不要：在第 1 步改锁屏 PIN 码或家长 PIN 码（两份都坏了要清除手机，[11](11-platform-architecture.md) §17「没做的」）；在系统更新进行时重启（§14.13、[25](25-system-update.md) 另有自己的断电测试）；把日志里的文件内容贴出来。

### 14.42 系统服务被杀（整机；**未上真机**）

开发机上做完、测过的见 [40](40-testing.md) §12：Shell 在 telephonyd、audiod 重启后对上新进程，mediad 丢了播放器时视频算播放失败，网络通话随开着它的 mediad 一起结束，拼到一半时 imed 走了、接着按的键不交给输入框。手机上服务由 systemd 管（`Restart=on-failure`，smsd 是 `always`），要看的是真的基带、声卡和解码器上，systemd 重启它们以后用户看到什么。经 USB 控制台或 SSH（[39](39-oneplus-6t.md) §7）；准备另一部能打电话、收短信的手机。每一步这样杀，再看重启了：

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
14. Wi-Fi 关着时杀 iwd（上游的 `iwd.service`，不是 `phone-` 开头的；meta-phone 的 `phone-restart.conf` 让 systemd 两秒后重启它、永不放弃，[17](17-app-sandbox.md) §5.6）：设置里关掉 Wi-Fi，`systemctl kill -s KILL iwd.service`。应该：几秒内 `systemctl show -p NRestarts -p ActiveState iwd.service` 加了一、是 `active`，再过一分钟（iwd 一直在跑）`NRestarts` 回到 0（Shell 让 systemd 重新计数，[17](17-app-sandbox.md) §5.6，**未上真机**）；`journalctl -b -u phone-display --no-pager | grep -E 'iwd started again'` 有两行，后一行是 `radios: after iwd started again: Wi-Fi off (the user turned it off)`；设置里 Wi-Fi 还是关。打开 Wi-Fi，几秒内自己连回保存过的网络。再打开个人热点，让另一部手机连上，再杀一次 iwd：应该十几秒内热点回来（同一条 `journalctl` 里有 `hotspot: after iwd started again: the access point is made again` 和新的 `hotspot: on as`），那部手机重新连上；没回来时热点开关变成关，`journalctl -b -u phone-display --no-pager | grep 'hotspot:'` 最后几行写着原因，记下来。最后关掉热点（Wi-Fi 回到开热点前的样子）。
15. 蓝牙关着时杀 bluetoothd（上游的 `bluetooth.service`，同样由 `phone-restart.conf` 重启）：先配对一个耳机或车载，设置里关掉蓝牙，`systemctl kill -s KILL bluetooth.service`。应该：`systemctl show -p NRestarts -p ActiveState bluetooth.service` 加了一、`active`，再过一分钟（bluetoothd 一直在跑）`NRestarts` 回到 0（同 iwd，**未上真机**）；`journalctl -b -u phone-display --no-pager | grep 'bluetoothd started again'` 有 `agent and profiles registered with it` 和 `radios: after bluetoothd started again: Bluetooth off (the user turned it off)`；设置里蓝牙还是关。打开蓝牙：配对过的设备还在，连得上，给手机发一个文件照常收到（WCN3990 重启后是不是同一个控制器、设置还在，**未上真机**）。
16. 杀 ModemManager（上游的 `ModemManager.service`，不是 `phone-` 开头的；meta-phone 的 `phone-restart.conf` 让 systemd 1 秒后重启它，重启多了最长隔 30 秒，永不放弃，[17](17-app-sandbox.md) §5.6；通话和数据会断，不在通话中做）：先记下 `journalctl -b -u ModemManager --no-pager | grep -c 'Scheduled restart job'` 的数，再 `systemctl kill -s KILL ModemManager.service`。应该：几秒内 `systemctl show -p NRestarts -p ActiveState ModemManager.service` 加了一、是 `active`，`journalctl -b -u phone-telephonyd --no-pager | grep 'ModemManager is up'` 多了一行，一分钟左右以内状态栏又有运营商和信号；再过一分钟（ModemManager 一直在跑）`NRestarts` 回到 0（telephonyd 让 systemd 重新计数，[17](17-app-sandbox.md) §5.6，**未上真机**），`journalctl -b -u phone-telephonyd --no-pager | grep 'restarts counted again'` 没有（有就是 systemd 拒绝了，记下那一行）。再连着杀 6 次，每次等 `ModemManager is up` 多一行就杀下一次（一分钟以内）：`NRestarts` 到 6，后几次隔得越来越久（最长 30 秒）；然后不再杀，跑满一分钟后 `NRestarts` 回到 0，再杀一次几秒内又是 `active`（不是 30 秒后）。最后日志里的数比开始时多 8（设回 0 不删这些行），状态栏有运营商和信号，打一个电话照常。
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
