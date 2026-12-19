# 一加 6T：真机待验证清单

> 这份清单原是 [39](39-oneplus-6t.md) 的 §14：2026-12-13 那份文档的英文版过了 1 MiB，整节搬到这里，小节号不变，所以从 14 开始；别处引的「39 §14.N」现在是「45 §14.N」，39 的其他节照旧在 39 里。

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
- 不碰 `persist`、`modem`、`modemst1`、`modemst2`、`fsg`、`fsc`、`oem_dycnvbk`、`oem_stanvbk`：不擦、不刷、不 `dd` 写，Kario 的代码和刷机脚本也不写；只有它们真丢了时，照 [39](39-oneplus-6t.md) §9.1 写回备份。写它们的只有基带自己，经 rmtfs：017b 和以前的镜像里 rmtfs 是只读的（`rmtfs -r`），基带写的只留在内存里，分区一直是 Android 留下的样子；kario-bsp 的 `phone-qcom-rmtfs-writable` 打进以后的镜像（018 起：它在 kario-bsp 的 pin-57fc099 里，kario 2026-12-10 起钉它）里 rmtfs 可写（`rmtfs -P -s`），基带像在 Android 上一样写 `modemst1`、`modemst2`（备份 EFS 时还有 `fsg`、`fsc`，也可能写两个 `oem_*`），存住运营商配置、附着接入点这些设置（机主 2026-12-05 定的：不然每次开机都回到 Android 留下的样子，§14.72）。所以第一次刷这样的镜像以前，照 [39](39-oneplus-6t.md) §3.5 新做一份备份，`fajita-flash.sh` 不认这份备份就不刷。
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
  - 短信：收、发、超过 70 个汉字的长短信、送达回执；smsd 存好以后基带里的那条删了（`mmcli -m 0 --messaging-list-sms`，[32](32-messaging.md) §3；`journalctl -b -u phone-telephonyd | grep ' sms '` 每条一行 `received`、一行 `deleted from the modem`）。收不到时跑 `phone-sms-diag`（§14.66）。
  - 彩信（**MVP**）：开着移动数据，给第二部手机发一张图、收一张（[32](32-messaging.md) §11）。三家运营商的彩信都在单独的接入点上（cmwap、3gwap、ctwap）：收发时 `mmcli -m 0 --list-bearers` 多一条承载（`mmcli -b <n>` 的 APN 是 cmwap、APN 类型是 mms，网卡和上网的不同），`ip rule` 有 `29999: from <它的地址> lookup 2049`，`ip route show table 2049` 有经它网关的默认路由，`/run/systemd/network/` 里有它网卡的 `10-kario-cell-<网卡>.network`；收发完这条承载断开（最晚三分钟）、文件改成 Unmanaged；连不上时 `journalctl -u phone-telephonyd` 有 `MMS: cannot connect`，smsd 的日志有 `the MMS access point`。
  - LTE 附着接入点：插卡后第一次开机，`journalctl -u phone-telephonyd | grep 'LTE attach APN'` 有一行（中国移动的卡是 cmnet），`mmcli -m 0` 的初始 EPS 承载设置跟着变成它，之后注册在 LTE 上；再开机不再有这一行（基带存着的已经是它）。rmtfs 只读跑的镜像（017b 和以前，`rmtfs -r`，§14.70）上基带写的设置重启就没了：每次开机都有这一行，说明开机时存着的和计划的不同，要记下来；rmtfs 可写的镜像（§14.72）上只有设的那一次开机有，再开机没有了才对。2026-12-05 以后的镜像上这一行在 `to service: Enable asked` 之前（启用以前设，射频不为它重启，§14.70）；在它之后、或者注册上以后又掉了一次，记下那几行。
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
6. 和移动数据、飞行模式一起：设置里关掉移动数据，`mmcli -m any --list-bearers` 里 81voltd 的承载还连着，IMS 还是 `registered`，再打一个电话能通；打开移动数据，上网回来。开关一次飞行模式：关的时候承载都断，开了以后 81voltd 的日志里又有一行 `Start connection`，一分钟内 IMS 重新注册，电话又能打。重启手机：`journalctl -b -u phone-qcom-pdc` 是 `dealt with at an earlier boot`，IMS 照样注册上；`--pdc-list-configs=software` 里 Active 的还是重启以前那个（rmtfs 可写的镜像上；只读的镜像上基带回到 Android 留下的那个，§14.72）。短信：和第二部手机互发一条（电信的卡只有 4G，看短信是不是经 IMS 走得通），记下结果。
7. 手工试别的配置（第 3 步没挑到、或挑到的注册不上）：`systemctl stop phone-telephonyd ModemManager 81voltd`（telephonyd 也停，免得它经 D-Bus 又把 ModemManager 叫起来；这中间不跑 `mmcli`），从第 2 步的列表里挑一个（另一个中国运营商的 VoLTE 配置、`Volte_OEM_Lab`：社区记录里一张德国的卡用它通了、`ROW_Commercial`），`qmicli -d qrtr://0 --pdc-activate-config=software,<ID>`；等半分钟，`qmicli -d qrtr://0 --pdc-list-configs=software` 直到它是 `Active`；`/usr/libexec/phone-qcom/uim-select qrtr://0`；`systemctl start ModemManager 81voltd phone-telephonyd`，回到第 4 步。每试一个记下名字和结果。`pdc-select` 不会在下次开机换回去（有 `/var/lib/phone-qcom/pdc-<MCC>-<MNC>` 时它不动；没有时它只会激活名字里有这家的词的那个）；rmtfs 只读的镜像上基带自己会回到 Android 留下的那个（§14.72）。回到原来的：照样激活第 2 步记下的那个 Active 的。
8. 装配置文件（写基带的持久存储，只在第 7 步都不行、[39](39-oneplus-6t.md) §3.5 的备份另拷了一份以后做）：在电脑上用 payload-dumper 一类的工具从 OxygenOS 11.1.2.2 完整包的 `payload.bin` 解出 `modem.img`（就是 `modem` 分区，vfat），`mount -o loop,ro`，找 `image/modem_pr/mcfg/configs/mcfg_sw/generic/china/cu/…` 或 `…/ct/…` 下的 `mcfg_sw.mbn`（`commerci`、`openmkt` 目录下的），拷到手机的 `/tmp`；手机上照第 7 步停掉三个服务，`qmicli -d qrtr://0 --pdc-load-config=/tmp/mcfg_sw.mbn`，`--pdc-list-configs=software` 里多了一个（Inactive），照第 7 步激活它。只装一个、记下装了哪个文件（目录名和 SHA-256）；装坏了照 [39](39-oneplus-6t.md) §9.1 用备份写回 `modemst1`、`modemst2`、`fsg`、`fsc`、`oem_dycnvbk`、`oem_stanvbk`。
- 记到：[39](39-oneplus-6t.md) §11.1 表的「运营商配置」「IMS 数据」两行和后面各段的「未上真机」（基带里有哪些配置、叫什么、`pdc-select` 挑没挑对、激活以后基带重启了多久；81voltd 开的承载的属性；通话、短信、紧急数据连接怎么走），`pdc-carriers` 的词（名字对不上时），板子文件的 `unverified` 里删掉 `ims`（通了以后）；[04](04-ui-language-telephonyd.md)「VoLTE」一条；[11](11-platform-architecture.md) §16 表 IMS 一行。
- 不要：拨紧急号码试紧急呼叫经 IMS；不停 ModemManager 就激活、装配置；一次装好几个配置文件；删基带里的配置（`--pdc-delete-config`）。

### 14.7 Wi-Fi、蓝牙、热点（整机）

- 第一个蓝牙键盘：Kario 的设置要键盘才走得到，手机自己只有电源键和音量键（§14.11）。镜像里**没有** `bluetoothctl`：bluez5 的 bbappend 去掉了 readline（GPLv3），它就不编（2026-11-28 构建的 6T 镜像的包列表里有 `bluez5`、`bluez5-noinst-tools`，没有 readline；这是照配方和包列表说的，手机上没有 `command -v` 过）。所以用触摸屏进设置 › 蓝牙配对（触摸屏上了真机，§14.17；用它配对蓝牙键盘**未上真机**）；要在键盘上打配对码的键盘：2026-11-28 起 BlueZ 让 Shell 显示要打的码（`DisplayPasskey`、`DisplayPinCode`）时它显示出来，要它给 PIN 或配对码时它也回答（`shell/btpasskey.go`、`shell/radio_bluez.go`），**未上真机**。配不上就记下来（[41](41-design-gaps.md) §6），要键盘的项改在 chroot 里做（在 Nura 里用它的 `bluetoothctl` 配对，[39](39-oneplus-6t.md) §13.4 第 12 步）。
- Wi-Fi：设置 › Wi-Fi 连一个 WPA2 的网络（`ip link` 里有 `wlan0`；报告 009 上 2.4 GHz、5 GHz 都连上了，5 GHz 上 Shell 误报「密码不对」，§14.25）；再连一部安卓手机的热点，设置里应该写「按流量计费：手机热点」（DHCP 带的 `ANDROID_METERED`）。2.4 GHz、5 GHz 和输错密码照 §14.25。
- 热点：设置 › 个人热点打开，电脑或另一部手机连上，经移动数据上网，「已连接的设备」里有它。
- 蓝牙：`systemctl status phone-qcom-btaddr` 是成功退出的，`journalctl -b -u phone-qcom-btaddr` 最后一行是 `hci0 has <地址>`（控制器还在设时前面先有一行 `is not set up yet; waiting`；地址不要抄进文档），`busctl tree org.bluez` 里有 `/org/bluez/hci0`，设置 › 蓝牙打得开；`$W --only '^(飞行模式|蓝牙搜索跟着页面)' selftest` 两个都过，要虚拟对端的四个蓝牙用例跳过、写着 `needs bt-peer: the phone's adapter hci0 is a controller of its own`（报告 007 的完整自测里是这样：两个都过，三个写着 `needs bt-peer`，「Wi-Fi 和蓝牙」先因为 `needs wifi-ap` 跳过，[39](39-oneplus-6t.md) §16.10）；配对一部真的安卓手机，给它发文件，它读通讯录以前先问（[13](13-prototype.md) §5「蓝牙传文件和电话本」）；可选：设置 › 我的设备 › 从旧手机迁移的「经蓝牙迁移」读那部安卓手机（[36](36-device-switch.md) §8）。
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
- Shell 停住时（屏幕亮着，电源键、超时都没反应，SSH 通；2026-11-25 见过一次，[39](39-oneplus-6t.md) §16.11）：先别重启。`journalctl -b -u phone-display -o short-precise | grep -E 'loop:|power key|screen' | tail -30`：2026-11-25 以后构建的镜像，循环 5 秒没转就有一行 `loop: has not turned for …`，写着循环的 goroutine 停在哪些调用、什么状态（`[IO wait]` 等一个文件，`[chan receive]`、`[select]` 等别的 goroutine，`[syscall]` 卡在内核里）；`power key: from the renderer: …` 还在一行行来，说明键到了 Shell、渲染器没事。再照下面「连按电源键」第 4 步抓线程的 `wchan`，加上 `ls -l /proc/$(pidof phone-shell)/fd`（开着的 sysfs 属性就是它正在读的）。然后 `systemctl restart phone-display`，记下恢复没有。比报告 011 的镜像（`bd0a31d`）新的镜像，循环停住 60 秒 systemd 自己重启 Shell（`WatchdogSec=60s`，[40](40-testing.md) §6），所以上面这些要在一分钟里做完；重启前的栈在日志里：`journalctl -b -u phone-display | grep -B2 -A60 'SIGABRT'`，systemd 那行是 `Watchdog timeout`。
- 渲染器卡住时（2026-11-30 加的，**未上真机**，[23](23-renderer-protocol.md) §1）：`kill -STOP $(pidof renderer)`，屏幕停住、按键没反应；25 秒以内 `journalctl -b -u phone-display | grep -E 'has not answered|renderer restarted'` 先有 `renderer: has not answered for 20s; ending it (threads: …)`，再有 `renderer restarted`，屏幕回到停住前的画面，按键照常；Shell 没有重启（`systemctl show phone-display -p NRestarts` 前后一样）。真的卡住时那一行的 `threads:` 写着每个线程的状态和停在内核的哪个函数（`wchan`，例如等 GPU 的栅栏），连同 `gui.log` 一起记下。
- Shell 的看门狗（**未上真机**）：`systemctl show phone-display -p WatchdogUSec -p NRestarts` 是 `1min`。开一个应用，`kill -STOP $(pidof phone-shell)`：约 60 秒后日志有 `phone-display.service: Watchdog timeout`，systemd 发 SIGABRT（连同 SIGCONT），10 秒（`TimeoutAbortSec`）还没退出就 SIGKILL，记下是哪一种（QEMU 上 2026-12-12 是 SIGABRT：日志里 `SIGABRT: abort`，Shell 以 2 退出，`make yocto-shellwatchdog-test`）；Shell 重新起来，那个应用还在跑（`pidof` 不变）、在后台，`NRestarts` 多 1。再在负载下放 5 分钟：`for i in $(seq 8); do taskset -c 0-3 sh -c 'while :; do :; done' & done`，期间开应用、按键，然后 `kill %1 %2 %3 %4 %5 %6 %7 %8`；日志里不该有 `Watchdog timeout`，`loop: has not turned` 的行记下有几行、各多久，前台应用不该弹「没有响应」。别的系统服务的看门狗见 §14.116。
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
- 运行时的看门狗（整机，[28](28-battery.md) §7，2026-11-30 加的，**未上真机**）：`systemctl show -p RuntimeWatchdogUSec` 是 `30s`；`journalctl -b | grep -i watchdog` 里有 `Using hardware watchdog /dev/watchdog0: 'qcom_wdt'` 和 `Watchdog running with a hardware timeout of 30s`，没有 `Failed to set watchdog hardware timeout`；`cat /sys/class/watchdog/watchdog0/state /sys/class/watchdog/watchdog0/timeout` 是 `active` 和 `30`（2026-12-04 以后的镜像 `pretimeout` 是 `10`，§14.52 第 5 步）。睡着时不复位：拔掉 USB（插着时 `phone-bringup-awake` 不让它睡），熄屏放 10 分钟再按电源键，`journalctl --list-boots` 没多出一次启动，`uptime` 超过 10 分钟，`journalctl -b | grep 'PM: suspend entry'` 有这 10 分钟里的挂起。内核停住时复位（手机会重启）：`cat /proc/sys/kernel/panic` 是 0 时（panic 以后内核不自己重启），`echo 1 > /proc/sys/kernel/sysrq; echo c > /proc/sysrq-trigger`，手机应在约 30 秒里自己重启；不是 0 时这一步测的是 panic 的重启而不是看门狗，记下值、跳过。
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
  6. VoIP 通话（聊天示例，[20](20-audio.md) §10「VoIP 通话走听筒」）：在和张三的会话里按 F2 视频通话。通话页有画面后，对方模拟的说话声从听筒出来，扬声器不响；这时 `cat /run/phone/audiod-ucm.json` 是 `Voice Call`、`Earpiece`、`Mic`，`in_call` 是 `false`（不是蜂窝通话），`journalctl -b -u phone-audiod | grep 'VoIP call routing'` 没有输出。接通时声音停顿多久记下来。声音在听筒上，Shell 当作贴着耳朵：第一下音量键只打开触摸（提示「触摸已打开 10 秒」，和第 3 步一样），之后的才调音量。按音量下键：提示「通话音量 …%」（比第 5 步最后的低一档），不是「铃声音量」，听筒里的声音变轻；再按上键回去，变响。免提：聊天示例通话页的「扬声器」现在只弹提示、不切（`audio.route` 要 `phone` 权限），这一项真机上做不了，跳过。挂断：`audiod-ucm.json` 回到 `HiFi`、`Speaker`，接着放一段音乐从扬声器出来；按音量键又是「铃声音量」。`journalctl -b -u phone-display | grep 'no call volume'` 里除了第 4 步那行，最多再有一行 `the call's sound is not in audiod's mixer yet`（接通后马上按的那一下）。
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
- 应该：整机（Kario 的内核：Nura 的配置加 Kario 的片段，[39](39-oneplus-6t.md) §10）上「内核特性」用例通过，`missing`、`fallback` 都是空的，「沙箱自检 18/18 符合预期」（2026-12-13 起 14 项，多的是「直连调制解调器、蓝牙或 Wi-Fi（如 QRTR）」：6T 的内核有 QRTR，这一项在 6T 上最要紧，[17](17-app-sandbox.md) §4；2026-12-14 起 17 项，又多了「向系统的 DNS 解析器查询（无网络权限时）」和「连接系统总线」，都显示「拒绝（命名空间）」，[17](17-app-sandbox.md) §4、§6，和「读设备序列号」：6T 的引导程序把 `androidboot.serialno` 放在内核命令行里，[17](17-app-sandbox.md) §2；2026-12-15 起 18 项，又多了「经 ioctl 读网卡的 MAC 地址（SIOCGIFHWADDR、ethtool）」，显示「拒绝（seccomp）」，[17](17-app-sandbox.md) §4、§6），「监听 TCP 端口」显示「拒绝（Landlock）」。chroot 里是 Nura 自己的内核配置，缺什么照实记（`facts.txt` 的 `== kernel` 有 `lsm:`、Landlock、seccomp、cgroup 的配置）；那里「内核特性」带着这份清单跳过（报告的 `sandbox.foreign` 写明内核不是镜像的），「监听 TCP 端口」显示「拒绝（无网络）」（没有 Landlock：端口绑得上，但谁也连不进来）。
- 记到：[24](24-sku-framework.md) §7.5（「QEMU 的主线内核上什么都不缺」后面加 6T 的两种内核）；[17](17-app-sandbox.md) §7 的表（加一行「一加 6T」）；[13](13-prototype.md) §5「内核特性」「沙箱：……」几行。

lockdown 和模块（整机；chroot 里的内核是 Nura 的，那边不跑）：

- 跑：`cat /sys/kernel/security/lockdown`；`ssh root@172.16.42.1 /usr/libexec/phone/module-check.sh`；`dmesg | grep -c 'Lockdown:'`、`dmesg | grep Lockdown: | sort | uniq -c`；`lsmod | wc -l`；`modinfo -F signer nft_masq`。
- 应该：`none [integrity] confidentiality`；`PHONE-MODULES: PASS`（`nft_masq` 和它依赖的加载了，副本被拒绝）；`Lockdown:` 只有 module-check.sh 的副本那一次（`insmod: unsigned module loading is restricted`），没有 `modprobe`、`(udev-worker)` 的；`lsmod` 里有调制解调器、DSP、Wi-Fi、声卡的模块；签名者是 `Kario kernel modules (development)`。
- 记到：[39](39-oneplus-6t.md) §8.3 和 [39](39-oneplus-6t.md) §8 表「模块」一行的「**未上真机**」；[17](17-app-sandbox.md) §7 的表（「一加 6T」那一行写上 lockdown）；[41](41-design-gaps.md) §18。
- 不要：在手机上 `echo none > /sys/kernel/security/lockdown`（降不下来，2026-11-24 试过）；拿别的构建目录的 userdata 配这个启动镜像（模块全部加载不了，[39](39-oneplus-6t.md) §8.3）。
- 不要：把 chroot 的结果当成 Kario 内核的结果（两个内核的配置不同）。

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

应用自己的 HTTPS 经系统的证书（[22](22-developer-api.md) §9.4「证书」一行；整机，**未上真机**）：自测用例「TypeScript 应用经系统的 CA 连 HTTPS（真的沙箱）」在 6T 上跳过（`require-rw-root`：根文件系统只读，`fetch-trust` 加不进证书包），所以手动试，手机要能上网：

- 跑：`ls -l /etc/ssl/certs/ca-certificates.crt`；设置里打开开发者模式，从开发商店装「网络检查」；在它的输入框里输 `https://example.com`（连不上就换一个公开的 https 网站），OK；再输 `https://self-signed.badssl.com`，OK；`grep 'not reached' /run/phone/com.example.netcheck.log`。
- 应该：证书包在、不是空的；第一次页面上没有「证书不可信」「连不上服务器」（拿到了根；后面四项检查对着公开的网站不过，是对的：那是测试服务器的路径）；第二次页面写着「证书不可信」，日志里有一行 `netcheck: not reached: fetch: SSL certificate OpenSSL verify result: self-signed certificate (18)`。手机的日期不对时第一次也是「证书不可信」（证书还没生效）：先对好时间。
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
- 小区广播（[32](32-messaging.md) §7）：自己发不出来，6T 上 ModemManager 1.24.2 也没有 QMI 的 CellBroadcast（[39](39-oneplus-6t.md) §11.1，**未实现**）；数据漫游：要出境。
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
     4. 看、交给机主的几个数（每一节是什么见 [28](28-battery.md) §5.2）：`On battery` 的 `level` 一行（每小时百分之几、`a day at this rate` 一天百分之几：机主说的约 20 %）和 `charge` 一行的 mA，`by state` 一行挂起时的 mA（SoC 睡没睡到底不按 mA 猜，看 `SoC` 一行：017b 挂起时 33 mA，`aosd`、`cxsd` 却是 0，[39](39-oneplus-6t.md) §16.16）；`Suspended` 一行占记下的时间的百分之几（九成以上才对）；`s2idle` 一行每个状态约 1.00（每次挂起每个 CPU 进一次；大于 1 是挂起中有 CPU 被叫醒过；2026-12-08 以前这里写的「占九成以上」读不出来：内核挂起到空闲时不计这段时间）、`SoC` 一行 `aosd`、`cxsd` 不是 0 %（0 % 是 SoC 没进最深的睡眠）；`Wakes:` 每小时几次、哪一类最多；每小时的两张表里哪几个小时 mA 高，那几个小时醒了几次、谁叫醒的、基带和 Wi-Fi 的中断多不多；`Kernel wake-up sources` 前几行；`Other wake-ups` 里推送心跳每小时几次（pushd 的心跳最长 28 分钟，一小时 2 次多；多得多是推送连接在断、在重连）和 Shell 熄屏时的定时器每小时几次；`Network wakes by app` 里有没有哪个应用每小时好几次。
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
     - `Time at each frequency while awake`（2026-11-30 以后的镜像）：照 §14.57 第 2 步看。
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
| phone-qcom-pdc | 要 uim，在它后，ModemManager 前 | uim 失败时不跑；基带不答归属网络（开机时还没注册）就没事做，原来问 10 次、ModemManager 晚 18 秒，kario-bsp 的补丁打进去以后只问一次（[39](39-oneplus-6t.md) §16.13）。kario-bsp `f18bc8c`（2026-12-05 发布）起 kario 钉的提交里有这个补丁，017 及以前的镜像问 10 次（§14.70）；以后插的卡由 phone-qcom-uim-watch 跑 pdc-select（问 10 次） |
| ModemManager | 在 uim（和 pdc）后 | 基带在 QRTR 上出现以前 `mmcli -L` 是空的，它自己等；起来以后至少 4 秒才建基带（为 USB 基带一个个出来的口等的），补丁 0014 让 QRTR 加 IPA 网口的基带不等（§14.70）；原来只在崩溃时重启、五次放弃，现在失败就重启、不放弃（2 秒到 60 秒）。007 上开关飞行模式时、008 的试用镜像开机时（两次）它崩过（`SEGV`），重启后好了；原因和补丁见下面的「ModemManager 的崩溃」。插拔 SIM 卡时它删掉基带再建一个，两张卡时以前大约每 17 秒一次（§14.26） |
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

报告 009 §1（008 的试用镜像上，2026-11-28）：插上 SIM 卡以后它又崩了（重启 7 次），还是没有调用栈。插拔卡时 ModemManager 删掉基带对象再建一个（两张卡时一再重建，§14.26），上游 1.24.2 以后修了两处这时用了释放过的内存的，也打上了（0003、0004，`Upstream-Status: Backport`）：[2b1aaca4](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/commit/2b1aaca4a0f729f8a54f162ff9dc299c82162bed)（问题 [#1068](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/issues/1068)，基带拆掉以后各接口的信号处理函数还会跑）、[46a91399](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/commit/46a91399ca18e27b26e6ffc35f0b4bdf5cb14802)（问题 [#1071](https://gitlab.freedesktop.org/mobile-broadband/ModemManager/-/issues/1071)，PDC 的 list-configs 指示重复来时）。Kario 自己的 0005（两张卡时第一个 active 的卡槽是基带的）、0006（QRTR 的口经节点重置）见 §14.26，`Upstream-Status: Pending`；0007–0009（熄屏时的 terse）见 [39](39-oneplus-6t.md) §16.17，0010–0012、0019–0023（定位引擎的锁、基带要时间、NMEA 的种类、SUPL、0011 和 0012 出错时的崩溃）和 Kario 自己的 0024（0011 的解锁请求没有回复时的崩溃，`Upstream-Status: Pending`）见 §14.30；0013（经 IMS 来的短信的确认）见 [39](39-oneplus-6t.md) §11.1，0014（QRTR 的基带马上探测）见 §14.70，0015、0016（拔卡）见 §14.26，0017、0018（紧急号码）见 [04](04-ui-language-telephonyd.md)，0025、0026（收短信这一路的日志，class 3 和不带 class 的短信存下再报）见 §14.66，0027（转不成 UTF-16 的短信发送失败，不发空的）见 §14.109，0028（卡锁着的基带也能开射频，紧急呼叫要它）见 [04](04-ui-language-telephonyd.md)「紧急号码」，0029（卡锁着、没插卡、从没启用过的基带也接通话状态的指示，紧急呼叫的对方响铃、接听、挂断才报得出来）也见那一条。二十四个补丁按 `SRC_URI` 的顺序在 1.24.2 上一起打得上，编译通过（§14.30），0025、0026 接着也打得上（`yocto/mm-sms-test.py`，§14.66），0028、0029 也是（2026-12-15，`patch -F0`，没编译；0029 **未上真机**）；报告 011 的镜像（`bd0a31d`）带着前十二个，开机日志里 ModemManager 没有崩、没有重启，插拔卡、开关飞行模式时**未上真机**；崩溃是不是这几处，要调用栈才知道（下面第 3 步）。没拿的：MR !1504（双卡的卡槽，没合并，要 libqmi 的新接口），问题 #1128（LOC 指示的竞争让探测停 20 秒，没合并），225e66fe（systemd 的 `KillMode=mixed`，和崩溃无关）。main 上 1.24.2 以后还修了一处 polkit 在挂起以后的问题（f994d606），只在 ModemManager 自己处理 logind 的挂起时有关；Kario 挂起是直接写 `/sys/power/state`（`hal/pm`），没拿。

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

报告 008：不接键盘的 6T 上通话中所有触摸都不算，只能等对方挂断。之后贴着耳朵（听筒出声）时触摸不算、按一下音量键或按住屏幕一秒才打开，电源键挂断默认开。报告 017 §9.1：机主接起的一通、拨出还在振铃的一通都挂不断，`phone-telephonyd` 里两通都是 `ended (remote)`，一次本机挂断也没有：点「挂断」也是被挡住的触摸，根本没到 telephonyd（那次的 shell.log 重启后没了，只剩滑动的几行）。现在（[19](19-core-apps.md) §5.6）：每台有触摸屏的手机上，拨号中、对方振铃、通话中、保持时，点通话界面的「挂断」按钮或软键栏中间的「挂断」都马上挂断，贴着耳朵也算（手指不动、四秒内松开）；2026-12-14 起没有距离传感器的手机通话中没有贴耳的规则（报告 018 §4.3，§14.111）：6T 上别的触摸也照常，音量键直接调音量；有距离传感器的手机上别的触摸贴着耳朵时照旧不算；「按电源键挂断电话」和安卓一样默认关，要用在设置 › 辅助功能里打开。telephonyd 每次本机挂断都在日志里先写 `call cN: hanging up (<状态>)`。不改板子、机型和内核文件。

- 跑：用合并了这一项的镜像（018），不接蓝牙键盘，插着能打电话的卡，另有一部手机；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）。开始前记下 `ssh root@172.16.42.1 date -u`。
  1. 接起的来电：另一部手机打来，点「接听」。通话界面「挂断」按钮下面没有「贴着耳朵时只有「挂断」能点：……」（6T 没有距离传感器，2026-12-14 起），也没有「按电源键挂断」。通话 5 秒以上，点「挂断」。
  2. 拨出、对方还没响：在电话里拨另一部手机，界面是「正在呼叫…」、另一部手机还没响时马上点「挂断」。
  3. 拨出、对方振铃：再拨，另一部手机响起来、界面是「对方振铃…」时点软键栏中间的「挂断」。
  4. 保持：再拨通，点左软键「选项」›「保持」（不用先按音量键）；界面是「已保持」以后等十几秒，点「挂断」。
  5. 贴脸：再接通一通，手机贴到耳边说 30 秒话，脸颊碰着屏幕，再拿开，看界面，点「挂断」。
  6. 电源键：设置 › 辅助功能里打开「按电源键挂断电话」，再接通：界面多一行「按电源键挂断」；屏幕亮着时按一下电源键。再关掉这一项，再接通：按一下电源键，再按一下点亮，点「挂断」。最后让它关着（默认）。
  每一步后看：`ssh root@172.16.42.1 "journalctl -b -u phone-telephonyd --since '-5 min' --no-pager | grep -E 'call c|hanging up'"` 和 `ssh root@172.16.42.1 "grep -e 'touch:' -e 'power key' /run/phone/shell.log | tail -30"`。
- 应该：第 1–4 步每一通都马上结束，另一部手机也断了（第 2 步不响或只响一下，第 3 步停止振铃）；telephonyd 先有 `call cN: hanging up (active)`（第 2 步 `dialing`，第 3 步 `alerting`，第 4 步 `held`），再有 `call cN in|out: ended (hangup)`，不是 `ended (remote)`；shell.log 里点的是 `touch: tap … : Hang up (no proximity sensor: touch in a call as outside one)`（有距离传感器的手机贴着耳朵时是 `… (at the ear the one touch that counts)`）。第 5 步：6T 没有距离传感器，脸颊碰到哪里就按了哪里，这是 2026-12-14 起的规则的代价；脸颊一直贴着（四秒以上）不会挂断，碰一下松开可能会。记下通话断没断、静没静音、保没保持、开没开免提、有没有转到后台，和那段 shell.log 的 `touch:` 行，交给机主。第 6 步打开时按电源键通话结束、屏幕还亮着（`power key: short press: the call hung up`），关着时电源键只关屏幕，通话还在。
- 改不改：有 `hanging up` 却没有 `ended (hangup)`、通话还在：交上 `journalctl -b -u ModemManager -u phone-telephonyd --since '-5 min'`（ModemManager 经 QRTR 的 `Hangup` 没挂掉；telephonyd 会接着 `DeleteCall`，看它说的错误）；没有 `hanging up`、shell.log 里点「挂断」是 `nothing (…)`：交上那几行和 `tail -20 /run/phone/gui.log`（点到的不是按钮；6T 上有 `nothing (in a call touch is off at the ear)` 就是错的，见 §14.111）；第 5 步贴着脸挂断、静音、保持了：交上那段 shell.log，机主决定没有距离传感器的手机要不要改回贴耳的规则，或者「挂断」改成按住或滑动（`shell/calltouch.go`）。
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
- 不要网络的网页：phone-chatsrv（6T 上也在跑）给 `http://127.0.0.1:8791/web-test/`（一块 `#e91e63` 的粉色横条和一个链接）、`/web-test/form/`（文本框、下拉框、勾选框、按钮、四个色块的图），`/web-test/scroll/`（比一屏长的编号的行，中间一块自己能滚的框，§14.115）。打得开它、打不开 bing.com，是网络或网站的事；它也打不开，是网页视图自己的事。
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

在手机上（**未上真机**；带这个改动的镜像，先做本节的第 0–4 步；USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；`W` 照 [39](39-oneplus-6t.md) §13.5）：

1. `$W web-check`；记下时间：`date '+%F %T'`。确认在线：第 3 步的 `resolvectl query bing.com` 列出地址。
2. 地址栏输入 `https://kario-selftest.invalid/`，确认。应该：标题「打不开 · kario-selftest.invalid」，页面「打不开这个网页」和「找不到这个网站的地址：请检查网址。」或「手机查不了这个网站的地址：……」。拍照，记下是哪一句。
3. 证书（要联网；badssl.com 是公开的测试网站）：依次打开 `https://expired.badssl.com/`、`https://wrong.host.badssl.com/`、`https://untrusted-root.badssl.com/`。应该：标题都是「打不开 · …」，页面「连接不安全」，原因依次是「网站的证书与手机的日期不符：请检查日期和时间。」（灰色一行写着证书的有效期和手机的日期）、「网站的证书属于另一个网站。」、「网站的证书不是这台手机信任的机构签发的。」。拍照。
4. 没网：打开飞行模式，等状态栏没有网络的标志；地址栏输入 `https://example.org/`（这次开机还没打开过的网站：网页进程没有记着它的地址），确认。应该：「没有网络：请打开 Wi-Fi 或移动数据。」（飞行模式下还留着默认路由时是「手机查不了这个网站的地址：……」），不是「请检查网址」、不是空白，也不是一直「载入中」。拍照，关掉飞行模式。
5. `grep -e 'g-resolver-error' -e 'certificate errors' /run/phone/webview.log`，再 `$W web-check`、`$W collect`。
- 应该：每一种都有自己的那句话；第 3 步过期的那页灰色一行里手机的日期是对的（不对先看 §14.10「时钟」）。
- 记到：本节的「**未上真机**」；第 2、4 步页面上是哪一句；第 5 步的几行（错误域和错误码）和第 2–4 步的照片交给机主。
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

要的镜像：合入 kario 这次改动的整机镜像，按 `SKU=oneplus-fajita-t9` 构建（板子 `nfc = "netlink"`；`phone-sku` 为它装 `phone-nfcd.service.d/netlink.conf`，nfcd 不用共用单元的 `PrivateNetwork`，[30](30-nfc.md) §8.4；这个 drop-in **未上真机**，第 3 步查它）。内核的四个 NFC 选项 Nura 的基础配置本来就有，kario-bsp 的 `phone-fajita.cfg` 把它们固定了下来。chroot 那条路不测这一项（Shell 和 nfcd 在 Nura 的系统里，和整机不一样）。

要准备的：两张 NTAG213 / 215 / 216 一类的 Type 2 标签（便宜的白卡、贴纸都是），用别的手机（比如安卓上的 NFC Tools）写好：一张写一个 https 网址，一张写一段文字（中文、英文各一行最好）；有的话再加一张写了 NDEF 的 Type 4 卡（DESFire、NTAG 424 一类）。可选：一张小区的门禁卡（多半是 MIFARE Classic）。

- 跑（整机，连着 USB 控制台，[39](39-oneplus-6t.md) §7）：
  1. 可选，先在 Nura 上看驱动（不用新镜像）：开进 Nura，`lsmod | grep -e nxp_nci -e '^nci' -e '^nfc'`、`ls /sys/class/nfc/`、`dmesg | grep -i -e nxp-nci -e nfc`。记下有没有 `nfc0`、有没有探测的错误。
  2. 刷入整机镜像（[39](39-oneplus-6t.md) §13.5），开机后：

     ```
     lsmod | grep -e nxp_nci -e '^nci' -e '^nfc'
     ls /sys/class/nfc/ /sys/bus/i2c/drivers/nxp-nci_i2c/
     dmesg | grep -i -e nxp-nci -e nfc
     journalctl -u phone-nfcd -b | head -n 20
     systemctl status phone-nfcd | head -n 5
     ```

  3. nfcd 的沙箱（6T 的 drop-in）：

     ```
     systemctl show phone-nfcd -p PrivateNetwork -p RestrictAddressFamilies -p DropInPaths -p AmbientCapabilities -p CapabilityBoundingSet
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
  - 第 2 步：`nxp_nci_i2c`、`nxp_nci`、`nci`、`nfc` 四个模块都在，有 `nfc0`，`nxp-nci_i2c` 下面绑着一个 `<总线>-0028`，dmesg 没有 `nxp-nci` 的错误；nfcd 的日志头两行是 `no netlink socket but generic netlink from here on`（它自己的 seccomp 过滤器，[30](30-nfc.md) §8.4）和 `kernel NFC device nfc0 (nxp-nci_i2c) on /run/phone/nfcd.sock`，`active (running)`，没有反复重启。
  - 第 3 步：`PrivateNetwork=no`；`RestrictAddressFamilies` 是 `AF_UNIX`、`AF_NETLINK`、`AF_NFC` 三个，没有别的（`AF_INET`、`AF_INET6`、`AF_PACKET` 都不能有：nfcd 解析的是谁都能贴上来的标签，不能上网）；`DropInPaths` 是 `/usr/lib/systemd/system/phone-nfcd.service.d/netlink.conf`；`AmbientCapabilities` 和 `CapabilityBoundingSet` 都只有 `cap_net_admin`（共用的单元一项能力也不给，这一项是 drop-in 给的，[30](30-nfc.md) §8.4）；标签照样弹出（nfcd 的过滤器装上以后照样读标签：读到时开的 `AF_NFC` 套接字它不管）。
  - 第 5–8 步：贴上一两秒内弹出；Shell 的日志每贴一次一行 `nfc tag <UID>: 1 records, link true`（文字标签 `link false`），一直贴着不多出行；nfcd 的日志里没有 `looking for tags:` 和 `NDEF:` 的错误。
- 记到：本节、第 3 步对上了的话 [24](24-sku-framework.md) §8.4 和 [30](30-nfc.md) §8.4 里 drop-in 的「未上真机」（[30](30-nfc.md) §8.4、[17](17-app-sandbox.md) §5.8 里 nfcd 自己的过滤器的也是）、[30](30-nfc.md) 的状态行和 §8.4「未上真机、未核实」的各条（读到标签了没有、读全了没有、能读的距离、门禁卡读不读得到）、[24](24-sku-framework.md) §6.1 的 NFC 一条、[13](13-prototype.md) §5 里「NFC 标签」那一行；读到标签以后，板子文件 `unverified` 里删掉 `nfc`。标签和门禁卡的 UID 不写进文档。
- 不行的时候，照下面分清是哪一段，把第 2、3、10 步的输出交给机主：
  - 没有 `nfc0`、模块都在：探测失败，看 dmesg 的错误码；`find /sys/firmware/devicetree/base -name 'nfc@28'` 看设备树里有没有这个节点。模块不在：`modprobe nxp_nci_i2c`，记下报错（锁定模式下没签名的模块不让加载）。
  - nfcd 反复重启，日志写 `address family not supported by protocol`，或者 `nfc` 模块在却写 `the kernel has no NFC subsystem`：nfcd 还关在共用单元的沙箱里，第 3 步的 `DropInPaths` 里没有 `netlink.conf`，镜像不是按这台手机的 SKU 构建的（`PHONE_SKU_NFC_NETLINK`，[24](24-sku-framework.md) §3）。
  - nfcd 的日志里 `nfc device nfc0: up:` 后面是 `operation not permitted`：它没拿到 `CAP_NET_ADMIN`，看第 3 步的 `AmbientCapabilities` 和 `CapabilityBoundingSet`。
  - nfcd 反复重启，日志写 `generic netlink only: seccomp:` 或 `generic netlink only: no_new_privs:`：它打开了控制器，却装不上自己的过滤器（[30](30-nfc.md) §8.4），把这一行和 `grep Seccomp /proc/self/status` 交上来。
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

### 14.44 熄屏时间、开发者选项、连着电脑时睡不睡（整机，日常镜像；**未上真机**）

开发机上做完、测过的（[28](28-battery.md) §3「信任的电脑连着时」、§4、§4.1，[27](27-usb-typec.md) §3、§4.3）：息屏多了 10 分钟、30 分钟；开发者选项「充电时屏幕常亮」「连着信任的电脑时不休眠」；两个都关着时信任的电脑只在用着链路时不让手机睡。6T 上要看的是真的 USB 控制器、充电器和挂起。镜像：这棵树合并这项以后构建的日常镜像（`PHONE_BRINGUP = "0"`，没有 USB 控制台：控制台的 `phone-bringup` 自己持着唤醒锁，这一项在测试镜像上看不出来）；电量 50% 以上；电脑上有 `kario device`（[27](27-usb-typec.md) §4），设置里打开开发者模式。日志都在电脑上读：`kario device syslog | grep -e 'sleep:' -e 'usb:' -e 'screen:' -e 'developer option'`（睡过以后要再信任就信任）。

1. 旧规则（机主 2026-11-29 的报告，[28](28-battery.md) §3 最后一段）：手边还有 2026-11-29 以前构建的日常镜像的话，先在它上面插上电脑、信任，熄屏 2 分钟，按一下键亮屏，读日志：记下有没有 `sleep: awake (computer on USB)`、`usb:` 后面的状态（`configured`、`suspended`、`not attached`）和挂起、醒来的行。睡过却没有 `usb: not attached`，就是旧规则在 6T 上不灵（这次没查明的原因），新镜像上第 3 步用的是同一个条件，多半也不灵：记下来交给机主。
2. 两个开发者选项都关：插上电脑、信任，熄屏，什么都不做 2 分钟。应该睡过（`sleep: woke after …`）；记下电脑那边链路断没断、醒来后要不要重新信任。再信任一次，经浏览器（`http://10.71.0.1`）往相册传一段 200 MB 以上的视频，传的时候熄屏：应该传完，传的时候醒着的原因是 `computer using USB`，传完 1 分钟多以后才睡。
3. 「连着信任的电脑时不休眠」：设置 › 更多设置 › 开发者选项 打开它，插上电脑、信任。状态栏写「● 为电脑保持唤醒」，日志 `sleep: kept awake for the trusted computer (developer option)`。在电脑上开 `ssh root@10.71.0.1`，熄屏放 10 分钟，每分钟在 SSH 里敲一次 `date`：每次马上回，日志里醒着的原因是 `trusted computer (developer option)`，没有 `woke after`。拔线：日志 `sleep: no longer kept awake for the computer (the computer is gone)`；记下拔线到挂起隔了几秒（插回电脑、读日志，看那一行和下一行 `sleep: woke after` 前的挂起时刻），应该在 10 秒左右以内（熄屏时例行检查 5 秒一次，充电器的 uevent 来了更快）。
4. 低电量：开着它、插着电脑放到电量低于 15%。6T 插在电脑口上多半照样充电、电量不掉：那就记「充着，到不了」，跳过。到了的话，应该有 `sleep: no longer kept awake for the computer (battery at 14%, below 15%)`，状态栏的提示没了，之后睡；回到 20% 又保持。
5. 「充电时屏幕常亮」：打开它，插上充电器。状态栏「● 充电时屏幕常亮」，屏幕 10 分钟不暗不灭；电源键熄屏，再按亮；拔掉充电器后照常超时熄屏（日志 `screen: no longer kept on (external power out)`）。插在电脑上也一样。
6. 息屏 30 分钟：拔着线，点设置 › 键盘锁的「息屏」一行（2026-12-09 起弹出菜单，选着「✓ 30 秒」，10 分钟、30 分钟两项写着「，更耗电」），点「30 分钟，更耗电」（那一行写着「30 分钟」和「更耗电：屏幕最费电」），设置 › 电池里有提醒；不碰手机，29 分钟时屏还亮，30 分钟时熄屏。做完从同一个菜单改回 30 秒。
7. 一个值的菜单（2026-12-09 加，[28](28-battery.md) §4、§11「设置」；**未上真机**）：设置 › 键盘锁的「自动锁定」、健康使用手机 › 屏幕使用时间里一个应用（不是电话）的那一行、更多连接 › USB 的「USB 用于」、电池的「自动开启」，各点一下（接着蓝牙键盘时再各按一次 OK）。应该：点了以后这些值在这一行旁边弹出（2026-12-15 起，报告 018 §7.3：下面放得下就在这一行下面，不然在上面，靠这一行右端；只列这些值，没有「选项」标题和「本页」「系统」两组，页面不压暗），现在的值前面带「✓ 」、选着它（6T 的字体里「✓」显示得出来），点另一项那一行马上写新的值，返回（或点外面，这一行也算）什么也不改；不再打开一页。按 OK（蓝牙键盘）弹出的照旧是屏幕下方的选项菜单。拍一张屏幕使用时间那个点出来的菜单和电池「自动开启」那个。做完都改回去（自动锁定「关」、「不限」、「网络共享」）。
8. 关掉开发者模式：两个开发者选项跟着关，日志 `developer option stay_awake off (developer mode off)`、`developer option usb_awake off (developer mode off)`，状态栏的提示没了。
- 记到：[28](28-battery.md) §3「信任的电脑连着时」、§4.1，[27](27-usb-typec.md) §3、§4.3 的「**未上真机**」，[13](13-prototype.md) 的「息屏时间」「开发者选项」三行，本节；第 7 步的照片、「✓」显示不出来的话也交给机主；第 1 步的结果、第 2 步醒来后要不要重新信任交给机主。
- 不要：开着「连着信任的电脑时不休眠」插着电脑过夜，再拿那一夜的电量去比 §14.19 的日常镜像那一夜；做完不关开发者选项。

### 14.45 GPU 路径的内存（整机；**未上真机**）

开发机上做的和量的见 [42](42-gpu-rendering.md) §4.5：GPU 路径自己数纹理、帧缓冲和 GBM 缓冲（`paint-stats.json` 的 `gpu_memory`，`--stats` 表的 `gpu memory:` 一行），备用的纹理有上限，熄屏放掉只为动画留的（1080×2340 上约 19 MB）。6T 上要看：GBM 缓冲几块、每块多大；用一阵以后停在哪；熄屏放掉的是不是这么多；和内核按进程记的 GPU 内存差多少（自己数的不含 Mesa 自己的着色器、命令缓冲，也不含 UBWC 压缩的元数据）。整项**未上真机**。

- 跑（整机，GPU 测试镜像，或者照 [39](39-oneplus-6t.md) §8.1 的 `gpu.conf` 设 `PHONE_PAINT_GPU=1` 再重启 `phone-display`；§14.1 的 `$W`，`ssh root@172.16.42.1`）：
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
3. 熄屏睡着：连着 Wi-Fi，熄屏放 10 分钟，再亮屏。数这 10 分钟里 `network now` 有几行。Shell 挂起前配了 WoWLAN、Wi-Fi 睡着时连着的话（[39](39-oneplus-6t.md) §16.17），应该是 0 行；Wi-Fi 每次挂起都断的话，每次醒来 1 到 2 行（各重连一次）：记下几行、醒了几次（`grep -c 'sleep: woke after'`）。睡着时第二部手机发一条，记下亮屏前到没到、亮屏后几秒到。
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
  5. 后台的活等着：(a) 自动系统更新（只有 A/B 布局上有，[39](39-oneplus-6t.md) §15.4；更新服务器上要有比手机新的版本）：拔掉充电器、电量过半、连着不计费的 Wi-Fi，设置 › 系统更新打开自动更新，再打开省电模式，`journalctl -b -u phone-display --no-pager | grep 'automatic update'`；关掉省电模式，一两秒后再看一次。再来一次，这次先让它在后台装（有进度），装到一半打开省电模式，看设置 › 系统更新和日志，再关掉。(b) 照片：图片应用里一个几百张照片的网格，省电模式开着时一行一行往下翻，看新的一行的缩略图是不是晚一点才出来，打开一张大图；关掉后再翻。(c) 商店：省电模式开着、商店不在前台过 6 小时（或者夜里放着），`journalctl -b -u phone-display --no-pager | grep 'of com.phone.store waits'`。
  6. 电脑的 USB 口（2026-12-04 加；[28](28-battery.md) §11「接着电源，电池却在放电」一行）：电量 90% 以下，省电模式打开，USB 线插在笔记本自己的口上（不经集线器），屏幕一直亮着（开发者选项「充电时屏幕常亮」打开，或隔几秒按一下方向键），在设置 › 电池上停两分钟，其间每 15 秒 `cat /sys/class/power_supply/bq27411-0/status /sys/class/power_supply/bq27411-0/current_now /sys/class/power_supply/pmi8998-charger/online` 一次，两分钟后刷新那一页（操作里的「刷新」，键盘上是 r）；`journalctl -b -u phone-display --no-pager | grep 'battery saver'`。再拔线、插上 6T 自己的充电器，看那一行和日志；最后熄屏五分钟接着电脑，看 `status`。自动更新（2026-12-05 加，[25](25-system-update.md) §6 的条件；只有 A/B 布局上有，[39](39-oneplus-6t.md) §15.4；更新服务器上要有比手机新的版本）：省电模式关掉，电量不到一半，连着不计费的 Wi-Fi，USB 线插在笔记本自己的口上、屏幕一直亮着，设置 › 系统更新打开自动更新，两分钟后 `journalctl -b -u phone-display --no-pager | grep 'automatic update'`，看设置 › 系统更新；再换插 6T 自己的充电器，两分钟后再看。
  7. 电源菜单和通知（2026-12-07 加，[28](28-battery.md) §11「电源菜单和通知」；**未上真机**）：不接蓝牙键盘，按住电源键，用音量键移到最后一项「打开省电模式」、按一下电源键；再按住电源键，看那一项；移过去再按一下电源键关掉。拔掉线、电量低于 30% 时把「自动开启」选成 30%（第 2 步），从状态栏往下拉开通知中心，看有没有设置的「省电模式已开启」、手机响没响、通知灯闪没闪；点开它；回到通知中心（这时它已经不在了），在设置 › 电池里关掉省电模式，插上充电器几秒再拔掉（充过电才会再自己打开），通知又来了，点它下面的「关闭」（触摸屏上：先点开这一行的菜单）；最后把「自动开启」选回 15%。`journalctl -b -u phone-display --no-pager | grep 'battery saver'`。
- 应该：第 1 步状态栏的电池是警示色（深色主题是橙黄），接着线时和拔掉线后都是（接着线时旁边有充电的闪电），关掉后变回原来的颜色，GPU 合成时也是（`grep 'gpu: composing' /run/phone/gui.log` 有这一行）；日志有 `battery saver: on (the user)`、接着线时 `battery saver: not in force (external power)`、拔掉后 `battery saver: in force`，15 秒熄屏（设置的 30 秒照旧在设置里），关掉后 30 秒；第 2 步日志 `battery saver: on by itself (battery at …%, set to turn on at 30%)`；第 3 步 `battery saver: not in force (external power)`，到 90% 时 `battery saver: off (charged to 90%)`；第 4 步开着的一小时醒着熄屏的时间不多于关着的，系统为长连接醒的次数约是一半，平均 mA 不高于关着的（两次之间本来就有差，差得少时再各跑一次）；第 5 步 (a) 开着时日志只有 `automatic update: not now: battery saver`，没有 `installing`，关掉后几秒内有 `automatic update: installing <版本>`；装到一半打开时有 `stopping: battery saver`、`paused (battery saver)`，设置写「省电模式开着，自动更新已暂停；关掉省电模式或充电时继续」，`phone-abslot status` 里下次启动的槽不变，关掉后接着装好；(b) 新的一行晚一点出来但不会一直空着，大图照常，关掉后翻到的行马上就有；(c) 有 `job revocations of com.phone.store waits: battery saver`；第 7 步电源菜单最后一项是「打开省电模式」，选了状态栏的电池变成警示色、出提示「省电模式已开启」，再打开菜单那一项是「关闭省电模式」，选了颜色变回去、提示「省电模式已关闭」，日志 `battery saver: on (the user)`、`battery saver: off (the user)`；自己打开时通知中心里有「设置 · 省电模式已开启」、正文从「电量到了 30%」开始，不响、不振、通知灯不闪、熄着的屏不亮；点开是设置 › 电池、开关开着；通知里的「关闭」以后状态栏的颜色变回去、通知没了，日志 `battery saver: off (the user)`；第 6 步亮屏时 `online` 是 1、`status` 一直是 `Discharging`、`current_now` 是负的（几十万，微安），插上线后日志先有 `battery saver: not in force (external power)`，约一分钟后 `battery saver: in force (external power, but the battery discharging at … mA)`，设置里那一行写「已开启：减少动画、降低刷新率，15 秒后息屏；暂缓应用的后台任务和后台定位、自动更新、预先生成缩略图」，不是「已开启，接着电源时暂停」；插上充电器后马上 `battery saver: not in force (external power)`，那一行写「已开启，接着电源时暂停」。第 6 步的自动更新：插上头一分钟里就检查了的，先有 `installing <版本>`（头一分钟还算充电），约一分钟后有 `stopping: the battery is at …% and the power source is too weak to charge the phone` 和 `paused (…)`，设置写「自动更新已暂停：电量 …%，接的电源（比如电脑的 USB 口）太弱，充不进电；接上充电器后继续」，`phone-abslot status` 里下次启动的槽不变；一分钟以后才检查的只有 `not now: the battery is at …% and the power source is too weak to charge the phone`，没有 `installing`；换上充电器后，暂停着的约两分钟内 `going on with <版本>`、接着装好，没开始过的在一小时内的下一次检查 `installing <版本>`。笔记本的口上一直没有这几行、照样装下去：先看同一步的 `status` 是不是一直 `Discharging`（不是的话这个电源本来就充得进电）。
- 改不改：第 6 步亮屏时 `status` 在 `Charging` 和 `Discharging` 之间几秒一变：一分钟凑不满，省电模式一直暂停，改成看一段时间里的平均（`current_avg`）或把 `saverWeakAfter` 放长；`status` 一直是 `Charging`（笔记本的口给得多，比如 CDP 的 1.5 A）：本来就不该起作用，记下 `current_now`；接着 6T 自己的充电器、充满以后 `status` 是 `Discharging`：省电模式会在充电器上起作用，要加一条「放电至少多少 mA」（`current_now`）；第 5 步 (b) 晚得看得出来、用户觉得卡：让省电模式只预取 1 行（`aheadRows`）而不是不预取；开着的平均 mA 和关着的差在两次之间的差以内：省电模式在 6T 上省不下什么，看表里醒着的原因和唤醒源，找真正费电的（基带、Wi-Fi），再定要不要让省电模式多做（比如熄屏时关掉 Wi-Fi 的扫描、降 CPU 频率）；15 秒太短、用户老是按键点亮：改 `saverScreenOff`。
- 记到：本节（数、日期、镜像）；[28](28-battery.md) §11 的「**未上真机**」换成结果；中文和英文一起改。
- 不要：插着 USB 量电；两次之间换网络、换应用；在自测跑着时量。

### 14.50 GPU 路径上放视频：每帧的 CPU，和帧当 dmabuf 导入（整机；**未上真机**）

开发机上做的和量的见 [42](42-gpu-rendering.md) §4.7：GPU 合成时视频是单独的一层，新的一帧 CPU 什么都不画，GPU 从共享内存直接上传源的帧；llvmpipe 上渲染器线程每帧的 CPU 从 3.8 ms 降到 0.7 ms（480×640）、从 16.9 ms 降到 0.75 ms（1080×2180）。6T 上要看：画面对不对（焦点条、画中画的框在视频上面，视频里没有黑块、没有错位）；放视频时渲染器每帧用多少 CPU，设 `PHONE_PAINT_GPU_VIDEO=0`（照以前画进分段）和不设各量两次；GPU 的频率；帧当 dmabuf 导入（[42](42-gpu-rendering.md) §4.7.1，2026-12-12 以后构建的镜像：mediad 经 `/dev/udmabuf` 导出、渲染器导入成 EGLImage，新的一帧 GPU 也不上传；GitHub runner 的 llvmpipe 上渲染器线程每帧的 CPU 比上传 RGB 少 0.27–0.30 ms，约六成）在 6T 上导不导得进、比上传省多少，设 `PHONE_PAINT_GPU_DMABUF=0`（照上传）和不设各量两次。整项**未上真机**。

- 跑（整机，这棵树合并这项以后构建的 GPU 测试镜像，或者照 [39](39-oneplus-6t.md) §8.1 的 `gpu.conf` 设 `PHONE_PAINT_GPU=1` 再重启 `phone-display`；§14.1 的 `$W`，`ssh root@172.16.42.1`）：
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

做了什么见 [17](17-app-sandbox.md) §5.2：每次开机 `phone-lastboot.service` 判断上一次启动是怎么结束的，把 ramoops 留下的（`/sys/fs/pstore/*`）拷进 `/var/lib/phone/crashes/<那次启动的 boot id>/`，再清空 pstore；设置 › 关于手机 › 「上次重启」显示「正常」「内核崩溃」「看门狗复位」「复位（没有正常关机）」或「断电」，问题报告里有 `restarts/`。「看门狗复位」只在有证据时说：内核卡死检测器的、看门狗预超时的 panic（预超时：2026-12-04，[28](28-battery.md) §7），或者看门狗的驱动开机时说上一次是它的计时器复位的（`/sys/class/watchdog/watchdog0/bootstatus` 是 32；6T 上是 `qcom_wdt` 读 SoC 看门狗的 `WDT_STS`，这一位熬不熬得过复位、固件清不清它**未核实**；sysfs 里的这个文件要 `CONFIG_WATCHDOG_SYSFS`，`phone-pstore.cfg` 给每个 Kario 内核都开了，kario-bsp 的 `do_phone_kconfig` 会查它，不用改 kario-bsp；2026-12-01 在 bitbake 之外拿 Nura 的 defconfig 加全部 Kario 片段跑过一遍 `merge_config.sh`，它和 `CONFIG_QCOM_WDT=y` 都在、片段里没有落空的，6T 内核本身没重新构建）。没正常关、内存还在、又没有这两样证据的，就是「复位（没有正常关机）」、原因不明，除非 PMIC 证明了原因：`sdm845-7.1-rc1-r0` 里没有驱动读 PMIC（PM8998）的开机、关机原因（`qcom-pon` 只写重启模式 `PON_SOFT_RB_SPARE`，`pm8941-pwrkey` 只读按键的实时状态、去抖时间和 PON 的版本、子类型，唯一读 `POFF_REASON` 的 `pm8916_wdt` 只认 `qcom,pm8916-wdt`，`pm8998.dtsi` 里没有这个节点，SPMI 也没有给用户态的接口）；kario-bsp 给 linux-sdm845 的补丁（2026-12-05；发布在 pin-57fc099 里，kario 2026-12-10 起钉它，018 起的镜像都有）让 `qcom-pon` 开机时读一次、打一行 `PON reasons:`，phone-lastboot 从这次开机的内核日志里读它，把它证明了的原因写进记录（「按住了电源键」「处理器复位了手机」……，[17](17-app-sandbox.md) §5.2）。寄存器的位置和各位的意思照高通下游的 qpnp-power-on 驱动，6T 上要拿第 4 步的 debugfs 读法核对（**未核实**）。内核 panic 以后 5 秒自己重启（`CONFIG_PANIC_TIMEOUT=5`，meta-phone 的 `phone-pstore.cfg`；6T 的内核原来是 0，停在那里、屏幕定住，直到按住电源键）。6T 的设备树不用改：linux-sdm845 构建的那个 tag（`sdm845-7.1-rc1-r0`，Nura 的 linux-postmarketos-qcom-sdm845 构建的也是它）的 `sdm845-oneplus-common.dtsi` 本来就有 reserved-memory 节点 `ramoops@ac300000`（4 MiB，[39](39-oneplus-6t.md) §7），2026-11-24 热复位以后读到过它的控制台（[39](39-oneplus-6t.md) §16.1）。6T 上整项**未上真机**。

- 跑（整机，这棵树合并这项以后构建的镜像；`ssh root@172.16.42.1`；线可以插着）：
  1. 正常重启（`systemctl reboot`）以后：设置 › 关于手机 › 上次重启；`phone-lastboot show`；`ls /sys/fs/pstore /var/lib/phone/crashes/*/`；`cat /sys/class/watchdog/watchdog0/identity /sys/class/watchdog/watchdog0/bootstatus`。
  2. panic：`sync; echo c > /proc/sysrq-trigger`。屏幕定住，大约 5 秒后手机应该自己重启（出 bootloader 的 logo）。起来以后：设置 › 关于手机 › 上次重启和它下面那一行；`phone-lastboot show`；`grep -l 'sysrq triggered crash' /var/lib/phone/crashes/*/dmesg-*`；`journalctl -b -u phone-lastboot --no-pager`。
  3. 再 `systemctl reboot` 一次，然后再做第 2 步的检查。
  4. 长按复位：手机起着、屏幕亮着，按住电源键直到它重启（不用 `reboot`）；起来以后看上次重启和它下面那一行、`phone-lastboot show`、`cat /sys/class/watchdog/watchdog0/bootstatus`。PMIC 自己怎么说（**未验证**，读法同 §14.10 读 PON 的计时器）：`mount -t debugfs none /sys/kernel/debug`，`dd if=/sys/kernel/debug/regmap/0-00/registers bs=9 skip=$((0x805)) count=1 2>/dev/null`（PON 的子类型：`04` 是第二代的主 PMIC），同样的 `skip=$((0x8c0)) count=11`（0x8c0–0x8ca）和 `skip=$((0x808)) count=6`（0x808–0x80d）：照高通下游 qpnp-power-on 驱动（一加的 msm-4.9）的表，第二代 PMIC 的开机原因在 0x8c0、热复位原因 0x8c2、关机原因 0x8c5、说关机原因在哪个寄存器的 PON_OFF_REASON 0x8c7、故障原因 0x8c8–0x8c9、S3 复位原因 0x8ca，0x808–0x80d 是第一代的位置（2026-12-05 以前这一步读的 0x808 起那几个，在第二代上不是开机原因）；原样记下。有 kario-bsp 的 qcom-pon 补丁的镜像再比一比：`dmesg | grep 'PON reasons:'` 和 `phone-lastboot show` 的 `the PMIC's reasons:` 那一行，每个 `名字=0x..` 应该和 debugfs 里同一个寄存器的值一样（`subtype` 对 0x805，`pon_reason1` 对 0x8c0，`warm_reset_reason1` 对 0x8c2，`poff_reason1` 对 0x8c5，`off_reason` 对 0x8c7，`fault_reason1`、`fault_reason2` 对 0x8c8、0x8c9，`s3_reset_reason` 对 0x8ca；内核那一行是开机时读的，debugfs 是现在的值，两次之间没有复位就该一样）。
  5. 看门狗复位：先看预超时（2026-12-04 以后的镜像，[28](28-battery.md) §7）：`cat /sys/class/watchdog/watchdog0/pretimeout /sys/class/watchdog/watchdog0/pretimeout_governor`，`journalctl -b | grep -i pretimeout`，`grep wdt_bark /proc/interrupts`（记下计数）。然后 `busctl set-property org.freedesktop.systemd1 /org/freedesktop/systemd1 org.freedesktop.systemd1.Manager RuntimeWatchdogUSec t 0`（PID 1 放开看门狗），`sync`，`sh -c 'exec 3> /dev/watchdog0; sleep 120'`（打开它、一直不喂；超时、预超时还是 PID 1 设的 30 秒、10 秒）。约 30 秒后手机应该复位（有预超时的镜像约 25 秒：20 秒没喂时 bark 中断让内核 panic，5 秒后内核自己重启）；起来以后看上次重启、`phone-lastboot show`、`cat /sys/class/watchdog/watchdog0/bootstatus`。QEMU 上同样的做法见 `lastboot-test.sh` 的第 4 次启动。
  6. `kario device bugreport`（开发者模式，[27](27-usb-typec.md) §4），对 zip `unzip -l`。
  7. Shell 卡住、被看门狗重启（[17](17-app-sandbox.md) §5.2 的「Shell 重启」）：没设 PIN 码时在待机界面上 `kill -STOP $(systemctl show -p MainPID --value phone-display)`，等着别按键；屏幕定住一分多钟（`WatchdogSec=60s`；systemd 发 SIGABRT 时连同 SIGCONT，停着的 Shell 照样收到，打出调用栈后以 2 退出，QEMU 上停下后 64 秒新的 Shell 起来；10 秒（`TimeoutAbortSec`）还没退出才是 SIGKILL）。起来以后看屏幕上的提示；`phone-lastboot show`；`cat /var/lib/phone/shell/shell-restart-told`；`journalctl -b -u phone-display --no-pager | grep -E 'atchdog|SIGABRT|Main process|phone-lastboot'`；`grep 'restart:' /run/phone/shell.log`（Shell 的日志）。然后 `systemctl restart phone-display`（正常停下）再看一次。设好锁屏 PIN 码后再做一遍 `kill -STOP`。QEMU 上同样的做法（不设 PIN 码的那一遍）见 `shellwatchdog-test.sh`（`make yocto-shellwatchdog-test`，[17](17-app-sandbox.md) §5.2）。
- 应该：第 1 步「正常」，`last restart: normal`，pstore 是空的（phone-lastboot 清的），上一次的 `console-ramoops-0` 存在它那个目录里，看门狗是 `qcom_wdt`、`bootstatus` 是 0，有 qcom-pon 补丁时 `phone-lastboot show` 还有 `the PMIC's reasons:`，多半是 `cold; on: hard-reset; off: ps-hold`（推断：pm8941-pwrkey 重启前把 PS_HOLD 设成硬复位），原因仍是「正常」；第 2 步「内核崩溃」，下面一行「Kernel panic - not syncing: sysrq triggered crash」，有一个带这一行的 `dmesg-ramoops-*`，旁边是崩溃那次的 `console-ramoops-0`，journal 里有 `ended: panic`；第 3 步「正常」，带 panic 的文件还是一个（没再存一遍）；第 4 步长按复位保住了内存就是「复位（没有正常关机）」、下面一行「原因不明」，没保住就是「断电」、下面一行「或者一次没保住内存的复位」（这也回答了 [39](39-oneplus-6t.md) §8.2 留下的问题：这种复位会不会清掉 ramoops），都不是「看门狗复位」；有 qcom-pon 补丁的镜像上，长按设成硬复位时那一行是 `cold; on: hard-reset; off: kpdpwr`，保没保住内存都是「复位（没有正常关机）」、下面一行「按住了电源键」，`phone-lastboot show` 是 `last restart: reset (cause: power-key)`；设成热复位时那一行是 `warm`，下面一行照旧（热复位原因的各位没有公开的名字）；第 5 步「看门狗复位」，`last restart: watchdog (reset by qcom_wdt)`，`bootstatus` 是 32，有 qcom-pon 补丁时那一行多半是 `off: ps-hold`（推断），原因仍是「看门狗复位」（`bootstatus` 在先），记下那一行；有预超时的镜像第 5 步先看到的是 `10` 和 `panic`、systemd 的 `Watchdog running with a pretimeout of 10s with governor 'panic'.` 和一行 `wdt_bark`，复位以后是「看门狗复位」，下面一行 `Kernel panic - not syncing: watchdog pretimeout event`，有一个带这一行的 `dmesg-ramoops-*`，`phone-lastboot show` 在它下面列出中断打断的那几帧（`sleep` 等着时多半是空闲的 `do_idle`），`bootstatus` 是 0（复位是 panic 的重启）或 32（`WDT_STS` 照样置上），记下是哪个；第 6 步列出 `restarts/boot.json` 和存下的各次启动的文件（第 7 步以后还有 `restarts/shell.json`）；第 7 步开机动画以后待机界面上出现一次「系统界面刚才没有响应，已经重新启动」，没有锁屏，`phone-lastboot show` 多一行 `shell stopped: watchdog (exited 2)` 和这次的 boot id（QEMU 上是这样；是 `killed KILL` 就记下），journal 里有 `phone-lastboot: the Shell stopped: watchdog`，`shell.log` 里有 `restart: systemd restarted the Shell` 和一行 `restart: told:`，`systemctl restart` 以后没有提示、`shell.json` 不变（journal 里那次是 `status=143` 而没有新的 `phone-lastboot` 行）；设了 PIN 码时锁屏上出现同一条提示。
- 改不改：第 7 步没有提示：journal 里没有 `phone-lastboot` 那一行是 `ExecStopPost` 没跑（`systemctl cat phone-display` 看镜像里有没有它）；有 `not kept within 1s` 是存储那一秒没回应，记下当时在写什么；记下了却没说，看 Shell 的那一行和 `shell-restart-told`。屏幕定住远超 70 秒：systemd 的看门狗没起作用，记下 `systemctl show phone-display -p WatchdogUSec -p Result`。第 2 步 5 秒后没重启（一直定着，或进了 fastboot、崩溃转储模式）：bootloader 或 TrustZone 对 panic 的复位另有处理；记下屏幕上是什么（[39](39-oneplus-6t.md) §8.4），按住电源键，要是这时上次重启说「断电」，6T 上的 panic 会丢掉 ramoops：接下来在 kario-bsp 里查复位那条路：先是下载模式（§14.63：kario-bsp 给出它的寄存器以后开机就关），再是命令行的 `reboot=warm`。第 2 步手机自己重启了却是「断电」：复位丢了那块区域：`dmesg | grep -i ramoops`（找到区域没有、ECC）和 [39](39-oneplus-6t.md) §8.2 见过的 ECC 错误。第 1 步或第 4 步读出「看门狗复位」、`bootstatus` 是 32：6T 上 `WDT_STS` 在不是看门狗的复位以后也是 1，`qcom_wdt` 的话不能信：记下来，`hal/lastboot` 就得在这块板子上不认它。第 5 步没复位：`cat /sys/class/watchdog/watchdog0/state` 看它开着没有；进了崩溃转储模式（USB 上是 `05c6:900e`，[41](41-design-gaps.md) 里见过）：TrustZone 把看门狗当崩溃处理，按住电源键起来再看上次重启。第 5 步复位了却是「复位（没有正常关机）」或「断电」、`bootstatus` 是 0：复位途中 `WDT_STS` 被清了，6T 上看门狗的复位认不出来，照样记下。有预超时的镜像第 5 步：`pretimeout` 是 0、journal 里有 `Watchdog does not support pretimeouts.`：驱动没拿到 bark 中断（`/proc/interrupts` 里没有 `wdt_bark`），记下 `dmesg | grep -i wdt`；有 `Watchdog: no pretimeout governor detected`：内核里没有 panic 的 governor（`phone-pstore.cfg` 没进内核）；`wdt_bark` 的计数没变、约 30 秒才复位、没有 panic 那一行：bark 中断没到 Linux（TrustZone 留给了自己），这块板子用不了预超时：板子文件的 `pretimeout` 改成 `"off"`，照旧靠复位和 `bootstatus`；panic 以后没重启、进了崩溃转储模式：同第 2 步。有 qcom-pon 补丁的镜像：没有 `PON reasons:` 那一行：`dmesg | grep -i -e pon -e spmi`（`not read` 是读寄存器失败；子类型不是 1–5 时不打），记下；那一行和 debugfs 读的不一样：补丁读错了寄存器，交给机主，`hal/lastboot` 的推断要停用；长按、看门狗、正常重启三次的那一行一样，或者置上的位和名字对不上（比如长按以后没有 `kpdpwr`、`hard-reset`）：下游的表在这块 PMIC 上不对，原样记下每次的那一行和 debugfs 的值交给机主，phone-lastboot 证明原因的规则要照真机改；一次热复位以后每次开机都是 `warm`（WARM_RESET_REASON1 不清；下游的 `qcom,clear-warm-reset` 要内核清它）：记下，那时 phone-lastboot 什么也证明不了。
- 记到：本节（日期、镜像、每步看到什么）；[17](17-app-sandbox.md) §5.2 的「**未上真机**」换成结果；中文和英文一起改。
- 不要：在系统更新安装时、或者有在乎的东西正在写的时候做第 2 步（panic 马上停住内核，所以先 `sync`）。

### 14.53 备份：密钥派生的时间和内存，设置里的备份与恢复（整机或 chroot；**未上真机**）

备份文件的口令经 Argon2id 派生密钥（[44](44-backup.md) §2.1），默认 3 遍、64 MiB、4 个线程；开发机上一次 64 毫秒。要在骁龙 845 上量：一次要多久（备份开始和每次打开备份时用户等着它），内存是不是真的只多 64 MiB，大小核上差多少。第 1–4 步只跑 `backup` 包；第 5–13 步在整机上走设置 › 我的设备 › 备份与恢复（[44](44-backup.md) §1；第 9–12 步经数据线在电脑上拷走、拷进备份，[44](44-backup.md) §4，要一台 Windows、macOS 或 Linux 的电脑；要这棵树合并那一项以后构建的整机镜像，`ssh root@172.16.42.1` 看日志和文件）。准备：这棵树合并这项以后的源码；电脑上 `GOARCH=arm64 CGO_ENABLED=0 go test -c -o /tmp/backup.test ./backup`，`scp /tmp/backup.test root@172.16.42.1:/tmp/`（[39](39-oneplus-6t.md) §7）。

1. 整个包的测试：`ssh root@172.16.42.1 'cd /tmp && ./backup.test -test.count=1'`。应该：`PASS`（`TestGolden` 读的 `testdata/v1.kbak` 不在手机上，这一条失败是正常的：加 `-test.skip TestGolden`）。
2. 密钥派生：`ssh root@172.16.42.1 'cd /tmp && ./backup.test -test.run XXX -test.bench DefaultKey -test.benchtime 10x -test.benchmem'`。记下 `ns/op` 和 `B/op`。应该：一次不到 1 秒（1 000 000 000 ns），`B/op` 约 67 MB。
3. 大核和小核：`taskset -c 4-7 ./backup.test …`（大核）、`taskset -c 0-3 ./backup.test …`（小核），同第 2 步的参数。记下两个 `ns/op`。
4. 熄屏时手机还在跑（备份时屏幕可以熄）：第 2 步跑着的时候按电源键熄屏，结果和亮屏时差不多。
5. 备份：手机上先拍几张照片；设置 › 我的设备 › 备份与恢复 › 「备份这台手机」（`b`），口令输两次（至少 8 个字），开始时掐表。应该：页面写着「正在备份这台手机…」和进度条，接着是「正在检查备份…」（读回来检查，进度条从头再走一遍），完了是「已备份 · 时间 · 大小」和各类的数量；`ls -l /var/lib/phone/backups/` 有一个 `kario-<日期>-<时间>.kbak`、没有 `.part`；`journalctl -b -u phone-display | grep 'backup: '` 有 `writing` 和 `wrote … bytes) and read it back` 两行。记下用了多久（写和检查各多久：「正在检查备份…」出现时看一眼表）、文件多大、照片和视频共多少 MB。
6. 熄屏备份：再备份一次，开始后马上按电源键熄屏，等第 5 步那么久再亮屏。应该：日志有 `sleep: awake (backup or restore running)`，`wrote` 那一行之前没有 `sleep: woke after`；页面写着已备份。记下这段时间电量掉了多少（设置 › 电池）。
7. 口令不对、恢复：在「这台手机上的备份」里选第一个按 OK，输一个错的口令，「打开」。应该：只提示「口令不对」，等的时间约是第 2 步的一次；再输对的：列出备份里有什么（手机名、时间、各类数量）。按 `r` 恢复（有日历的数据时先确认）。应该：完了写「已恢复」，同一台手机上每类都是「已有」；日志有一行 `restore: <文件>: added …`。
8. 停止：再恢复一次，进度条出来后按 `x`、确认。应该：「恢复已停止」，通讯录、短信、照片都还在。
9. 经数据线拷走（文件传输，MTP）：设置 › 更多连接 › USB 的「USB 用于」选「文件传输」，用数据线接电脑（Windows 的文件资源管理器；macOS 上用 Android File Transfer；Linux 的文件管理器），手机上点「信任」。应该：电脑上的手机里有 Photos、Videos、Music、Files、Backups 五个；Backups 里是第 5、6 步的两个备份，大小和 `ls -l /var/lib/phone/backups/` 的一样。把第 5 步的那个拷到电脑上，掐表。应该：电脑上的文件和手机上的一样（电脑上算 SHA-256：Windows `certutil -hashfile <文件> SHA256`，macOS 和 Linux `shasum -a 256 <文件>`，和 `ssh root@172.16.42.1 sha256sum /var/lib/phone/backups/<文件>` 对）。记下多久、多大。
10. 经数据线拷进来：在电脑上把拷来的文件改名成 `from-pc.kbak`，拷进 Backups，掐表。应该：电脑不报错；`ls -l /var/lib/phone/backups/` 多了 `from-pc.kbak`，没有 `.usb-` 开头的 `.part`；`journalctl -b -u phone-display | grep 'added the backup'` 有 `usb sharing: the computer added the backup from-pc.kbak`；设置 › 备份与恢复的列表里有它（时间是拷进来的时间）；选它、输第 5 步的口令「打开」，写的是第 5 步的时间；按 `r` 恢复，每类都是「已有」。记下拷进来用了多久。
11. 拒绝：在电脑上建一个文本文件，改名成 `note.kbak`，拷进 Backups；再在电脑上删 Backups 里的一个备份。应该：两个都报错（照原样记下电脑说了什么）；`ls /var/lib/phone/backups/` 没有 `note.kbak`、没有 `.part`，删的那个还在。
12. 网络共享：拔线，「USB 用于」换回网络共享，插线、信任，电脑的浏览器打开 `http://10.71.0.1`、输通知里的密码。应该：首页有 Backups；点进去列出同样的备份，下载一个；用网页的上传再传一次 `from-pc.kbak`。应该：手机上多了 `from-pc (2).kbak`。拔线。
13. 删除：在列表里对每个备份（第 5、6 步写的，第 10、12 步拷进来的）各按 `d`、确认。应该：`ls /var/lib/phone/backups/` 是空的，页面写「这台手机上还没有备份」。
- 记到：本节和 [44](44-backup.md) §2.1 的「估计半秒以内（**未上真机**）」换成量到的数，第 5、6 步的时间、大小、耗电写进 [44](44-backup.md) §1，第 9、10 步的速度和第 11 步电脑说了什么写进 [44](44-backup.md) §4；中文和英文一起改。小核上超过 2 秒：告诉机主，默认参数要降（遍数先降到 2）。
- 不要：在自测跑着的时候跑（它也量时间）。

### 14.54 开机向导：刷机后第一次开机（整机；**未上真机**）

做了什么见 [19](19-core-apps.md) §1.7：数据分区是新的（刷了 userdata、恢复出厂设置）时第一次开机，待机界面前面是开机向导：语言、日期和时间、Wi-Fi、SIM 卡、Kario 账号（配了账号服务器时）、隐私、按键；每一步右软键跳过、返回键回上一步，重启后回到那一步；开始时把位置关掉，有光线传感器时打开自动亮度。开发机上单元测试和自测过，6T 上整项**未上真机**。准备：这棵树合并这项以后构建的整机镜像（kario-std 的 `profile.json` 里有 `"setup": true`），SIM 卡带 PIN 锁更好；§14.1 的 `$W`，`ssh root@172.16.42.1`（要等第 4 步以后连上 Wi-Fi 或插线才有）；向导的日志：`journalctl -b -u phone-display | grep 'setup:'`。

1. 刷机：照 [39](39-oneplus-6t.md) §15.3 连 userdata 一起刷，开机。应该：开机动画以后不是待机界面，是「设置 · 第 1 步，共 N 步」的语言页（有 Wi-Fi、基带，配了账号服务器时 N 是 7）；挂机键、返回键都不离开；日志 `setup: begun`。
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

准备：这棵树合并这项以后构建的 GPU 测试镜像（[39](39-oneplus-6t.md) §8.1 的 `gpu` 镜像；`$W perf` 每次自己设 `PHONE_PAINT_GPU`，第 1–3 步在测试镜像上也行，第 4 步要 GPU 路径）；§14.1 的 `$W`，`ssh root@172.16.42.1`；设置里熄屏时间调到最长、关掉自动亮度、亮度放在中间；手机凉着开始（不在充电器上热着）。

1. 有什么：温区、GPU 的频率、内核按进程记的 GPU 时间：

```
for z in /sys/class/thermal/thermal_zone*; do echo "${z##*/} $(cat $z/type) $(cat $z/temp)"; done
ls /sys/class/devfreq/; cat /sys/class/devfreq/*gpu*/cur_freq /sys/class/devfreq/*gpu*/available_frequencies
p=$(for q in $(pidof renderer phone-paint); do tr '\0' ' ' < /proc/$q/cmdline | grep -q -- --headless || echo $q; done | head -n 1)
grep -h '^drm-' /proc/$p/fdinfo/* | sort -u
```

2. 在旁边看着：另开一个登录跑下面这段，一直跑到第 3 步两遍都完（每秒一行：时刻、屏上渲染器的进程号、它的用户态和内核态 CPU（1/100 s）、它的 GPU 忙了多少纳秒、GPU 的频率、最热的温区（千分之一度））。GPU 忙的纳秒和 `perf.txt` 的 `renderer GPU` 一行（2026-12-09 起，Shell 替渲染器读的）是内核的同一个计数：这一步拿来对照它，再看频率和温度：

```
while :; do
  f=$(cat /sys/class/devfreq/*gpu*/cur_freq 2>/dev/null | head -n 1)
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
4. 退路（GPU 路径上；不是 GPU 测试镜像的照 [39](39-oneplus-6t.md) §8.1 的 `gpu.conf` 设 `PHONE_PAINT_GPU=1`，重启 `phone-display`）。先 `grep 'phone-paint: gpu' /run/phone/gui.log | tail -1` 要是 `composing with FD630`。照第 1 步找 `p`，再定义一个看屏上渲染器在哪条路的函数：

```
w() { p=$(for q in $(pidof renderer phone-paint); do tr '\0' ' ' < /proc/$q/cmdline | grep -q -- --headless || echo $q; done | head -n 1); echo "renderer $p: $(tr '\0' '\n' < /proc/$p/environ | grep '^PHONE_PAINT_GPU=' | tail -1)"; grep 'renderer:' /run/phone/shell.log | tail -n 2; }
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
f=$(ls -t /var/lib/kario-test/results/*/perf.play | head -n 1)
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

开发机上做的、测的见 [28](28-battery.md) §5.1「按频率的时间」：电量日志每一行带 CPU 每个调频策略和 GPU 在每个频率上的时间，`phone-powerlog report` 多一节 `Time at each frequency while awake`，亮屏、醒着熄屏、插着电源各一行，给四档的时间占比和平均频率（`avg`）。要回答的：一夜待机里醒着的那部分 CPU 跑得多高（报告 009 第 026 项，[39](39-oneplus-6t.md) §16.16），按键提频（§14.47）多跑了多少高频。6T 上要看：读得到没有，和手取的 `time_in_state` 对不对得上。准备：这棵树合并这项以后构建的整机镜像（测试镜像，带 USB 控制台）；内核选项不用改（`CONFIG_CPU_FREQ_STAT=y`、`CONFIG_PM_DEVFREQ=y`，fajita-work 2026-11-30 最后一次构建的 `.config` 里都有）；§14.1 的 `$W`，`ssh root@172.16.42.1`。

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
- 熄屏时 Shell 把每个 station 接口的节能模式（power save）关着的打开，和每次挂起前那一步是同一个函数；亮屏时不关（内核默认开，安卓亮屏时也开着，只有低时延锁才关）。又见它关着时日志说是不是同一个接口：`wifi: screen off: Wi-Fi power save was off on wlan0 again, 12m0s after the Shell turned it on (the same interface); turned on` 是接口还在、有人把它关了（iwd、驱动、固件重启），`… again: a new interface (index 5, was 3); turned on` 是接口重建了（iwd 或驱动重启）：查 [39](39-oneplus-6t.md) §16.19 里每次挂起前它都关着是谁关的。设不上记一行 `wifi: screen off: Wi-Fi power save off (wlan0: …)`，同样的错只记一次。
- 6T 的 ath10k 没有节能的模块参数：节能经 nl80211 到 mac80211，再由 ath10k 交给固件（`WMI_STA_PS_MODE_ENABLED`，固件闲 `dynamic_ps_timeout` 以后睡，mac80211 默认 100 ms）。所以 kario-bsp 不要补丁。熄屏时跳过 DTIM 信标（安卓高通驱动的做法）ath10k 经 mac80211 没有开关，**未查**、**未做**。
- 熄屏时 Shell 不让 iwd 为它扫描：网络列表（`wifi.state`）等亮屏；通讯录、日历同步看 Wi-Fi 连没连以前要网络列表、每次都让 iwd 扫一遍（亮屏时也这样），现在只问连着的网络；网络定位只在 station 换了接入点（iwd 的 `ConnectedAccessPoint`，iwd 不报时按网络）或没连着时才扫，连着同一个接入点就当手机没动，用 iwd 上次扫到的。Shell 不看运动传感器（**未做**）。
- iwd 自己（`main.conf` 没改）：连着时不周期扫描，信号低于 `RoamThreshold`（2.4 GHz −70 dBm、5 GHz −76 dBm）才扫描找漫游的接入点，一直弱就每 `RoamRetryInterval`（60 秒）再试；睡着时固件报的信号变化不叫醒手机（[39](39-oneplus-6t.md) §16.17）。「只在信号弱时漫游扫描」就是它的默认。
- 推送的心跳和 DTIM：心跳间隔照旧按网络学（30 秒起，最长 28 分钟，[21](21-push.md) §2），不跟 DTIM 走。心跳是网关发给手机的 `ping`：节能时接入点把它存着、在信标的 TIM 里报，射频在下一个它听的 DTIM 信标取走（DTIM 是 1 到 3 个信标，约 0.1–0.3 秒）；pushd 等 3 个心跳周期（至少 45 秒）没收到才算断，DTIM 的延迟比它短几个数量级。缩短间隔只多叫醒射频（Wi-Fi 和移动数据共用一个间隔）。接入点的空闲超时（hostapd 默认 300 秒）到了先发空数据帧问，WoW 里固件照答，不会因为手机不说话被踢（**推断**）。
- 睡着时才有事：WoWLAN 只为断线叫醒手机，网关的 `ping` 和推送被固件丢掉；网关的 TCP 重传约 15 分钟（Linux 的 `tcp_retries2`）后放弃这条连接，手机这边却还连着。pushd 以前的看门狗是 Go 的定时器，挂起的时间不算，要醒着的时间累计到 3 个心跳（28 分钟的心跳就是醒着 84 分钟，熄屏的手机要好几天）才重连。现在看门狗是 `CLOCK_BOOTTIME` 的 timerfd（不叫醒手机），过了 3 个心跳以后手机第一次醒来（最迟 15 分钟的维护唤醒）就重连；在 Wi-Fi 上大半睡过去的沉默不算 NAT 超时，学到的心跳不变，日志 `gateway silent for 1h25m0s on Wi-Fi, 1h24m50s of it asleep; heartbeat stays 28m0s`；移动数据上基带为每个 `ping` 叫醒手机，沉默照旧算 NAT 超时。所以睡着时走 Wi-Fi 的推送：网关的重传正好落在手机醒着的那十来秒就到，不然等这次重连时网关补发（28 分钟的心跳最晚约 1 小时 40 分钟）。马上到要给推送连接配 WoWLAN 的包匹配（[39](39-oneplus-6t.md) §16.17「没做」第 1 条，**未实现**）。
- 单元测试：`TestWifiScreenOffScans`、`TestAccountSyncAsksWifiForNoScan`（旧代码上失败：扫了 1 次）、`TestWifiScreenOffPowerSave`，pushd 的 `TestSilenceAsleep`（去掉 Wi-Fi 那一条就失败：心跳从 4 分钟缩到 2 分钟）、`TestBootTimer`。自测没加：模拟器不挂起，Shell 在那里不配 Wi-Fi 的挂起、熄屏节能（不碰没法睡的板子的网卡），iwd 扫没扫屏幕上也看不出。

在手机上（这棵树合并这项以后构建的试用镜像，推送走云端网关，§14.48 的准备；一个能上网的 Wi-Fi，记下 2.4 还是 5 GHz，不写名字；USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；`T=/var/lib/kario-test`）：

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
- 改不改：第 1 步每次都 `the same interface`：找关它的（iwd 的 `[DriverQuirks]`、驱动、固件重启），交上那几行内核日志；第 2 步熄屏还在扫、信号又不弱：把 `n` 的输出和 `journalctl -b -u iwd --since '-15 min'` 交上来；第 3 步消息晚到 1 小时以上：做 WoWLAN 的包匹配（[39](39-oneplus-6t.md) §16.17「没做」第 1 条）；有 `heartbeat now` 变短：pushd 把睡着的沉默当成了 NAT 超时，交上 `push-asleep.txt`。
- 记到：本节（日期、镜像、频段、每步的数）；[28](28-battery.md) §3 那一段的「**未上真机**」；中文和英文一起改。
- 不要：贴 Wi-Fi 的名字、地址、设备号；插着线做第 3 步（插着线手机不睡）。

### 14.60 开机后预先做好字形：轮廓和覆盖率（渲染器；**未上真机**）

做了什么见 [37](37-motion.md) §2.14：开机后画面板的 phone-paint 在一个 `SCHED_IDLE`、`uclamp_max` 为 0 的线程上一次一个字形地做界面的字和 GB2312 一级字库其余的字的轮廓，再在画图线程学到的最常见的位置上把界面最常用的 256 个字栅格化（2026-12-01）；只在面板亮着、屏上没在动、内存不紧、1 秒没有输入时做；轮廓和覆盖率一共最多占内存的 1/128（6T 上 12 MB）；Shell 的 `memory` 消息让它放掉。开发机上轮廓花 24–32 ms 的 CPU，1080×2340 上的覆盖率再花约 70 ms（放得下的 6.9 MB）；一页约 200 个新字形第一次画，只有轮廓时快 1.1–1.5 ms，字的覆盖率也做好了快 5.9–6.1 ms；6T 上整项**未上真机**，`uclamp_max` 真设上**未验证**。

- 跑（整机，这棵树合并这项以后构建的镜像；`ssh root@172.16.42.1`）：
  1. 开机，停在待机屏 10 秒，然后：`pid=$(pidof phone-paint); for t in /proc/$pid/task/*; do echo $(cat $t/comm) $(cat $t/sched 2>/dev/null | grep -E '^policy' ) $(awk '{print $14+$15}' $t/stat); done`（线程 `paint-warm`、它的调度策略和 CPU 的 tick 数）；再 `w=$(grep -l paint-warm /proc/$pid/task/*/comm | cut -d/ -f5); grep -i uclamp /proc/$pid/task/$w/sched; journalctl -b -u phone-display | grep 'without uclamp_max'`。
  2. `phone-shell --dump`（[39](39-oneplus-6t.md) §8.1），然后看 `/run/phone/paint-stats.json` 里 `memory` 的 `warm`、`outlines` 和 `rss_anon`。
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
  7. 取回：`$W collect`（`W` 照 [39](39-oneplus-6t.md) §13.5）。
- 应该：第 1 步是 `1 1 10 1 1 120 0`，后端是 `ramoops`，journal 有 `lockup detectors: softlockup_panic, hardlockup_panic on, pstore's ramoops keeps the panic`，`modinfo` 给出 `test_lockup.ko` 的路径，workqueue 的两项是 `30` 和 `0`。第 2 步关掉 `kernel.watchdog` 以后每个核的 `arch_timer` 每分钟少约 15 次，关掉 workqueue 的那一项看不出差别。第 3 步有 `INFO: task modprobe:… blocked for more than 20 seconds.`、`state:D` 和带 `test_lockup` 的调用栈，手机照常、不重启；亮屏以后通知中心有「设置 · 系统有一部分卡住了」，报告的原因是那一行、日志是带 `test_lockup+` 的几帧；再亮屏、重启 Shell 以后还是这一份。第 4 步上次重启是「看门狗复位」，下面一行 `BUG: soft lockup - CPU#… stuck for …s! [modprobe:…]`，`phone-lastboot show` 在它下面列出带 `test_lockup+` 的几帧；通知中心有「设置 · 手机卡死后已重启」，报告的原因是那一行、日志是那几帧；重启 Shell 以后还是这一份，不多一份。第 5 步下面一行 `CPU…: Watchdog detected hard LOCKUP on cpu …`，报告没有调用栈（没有 NMI）。第 6 步有 `BUG: workqueue lockup - pool cpus=4 … stuck for …s!`，下面是 `Showing busy workqueues and worker pools:` 和 `pending:`、`in-flight:` 几行，手机不重启；亮屏以后又一份「系统有一部分卡住了」，原因是第一行 `BUG: workqueue lockup`，日志是 `in-flight:` 那几行和忙着的 worker 的调用栈（那时 CPU 4 上没有跑到一半的工作，就只有原因那一行）。第 7 步 `reports/` 里有这四份。
- 改不改：第 1 步 `softlockup_panic` 是 0、journal 说 `no pstore backend`：ramoops 没起来，照 §14.52 查 `dmesg | grep -i ramoops`。第 4、5 步过了一分钟手机还停着：检测没起作用（第 1 步的 `nmi_watchdog`、`watchdog`）或 panic 以后没复位（同 §14.52 第 2 步的改不改），按住电源键，看上次重启说什么。自己重启了却是「断电」：复位丢了 ramoops（§14.52）。是「看门狗复位」但下面一行是 `Kernel panic - not syncing: softlockup: hung tasks`：panic 的记录（Nura 的 `CONFIG_PSTORE_DEFAULT_KMSG_BYTES=10240`，只留日志的最后 10 KiB）和控制台里都没有检测器那一行，把 `ls -l /var/lib/phone/crashes/*/` 和那次的 `dmesg-ramoops-*` 交给机主。第 2 步每个核少得远不止 15 次，或者亮屏时整机的电流明显不同：记下数字。第 6 步没有 `workqueue lockup`：那 12 秒里 CPU 4 上没排进工作，`time_secs=18` 再来一次（不要到 20：那就是 soft lockup，会 panic）。dmesg 有检测器那一行（第 3、6 步），亮屏过了一分钟还没有报告：`journalctl -b -u phone-display --no-pager | grep 'kernel log'` 看 Shell 读 journal 的错，连同 `journalctl -b -o json _TRANSPORT=kernel SYSLOG_FACILITY=0 -n 20` 交给机主。
- 记到：本节（日期、镜像、每步看到什么和数字）；[17](17-app-sandbox.md) §5.2、[40](40-testing.md) §13、[28](28-battery.md) §7 的「**未上真机**」换成结果；中文和英文一起改。
- 不要：通话中、系统更新安装时、自测跑着的时候做第 4、5、6 步（先 `sync`）；第 3 步以后留着 20 秒的 `hung_task_timeout_secs`，第 6 步以后留着 5 秒的 `watchdog_thresh`；第 6 步的 `time_secs` 到 20 秒以上。

### 14.63 开机关掉崩溃转储模式：panic 后重启回 Kario（整机；**未上真机**）

做了什么：kario-bsp 给 linux-sdm845 的补丁 `0003-arm64-dts-qcom-sdm845-Describe-the-download-mode-register.patch` 在设备树里写上 sdm845 在 `0x1fc0000` 的 TCSR 块，把其中的 `TCSR_BOOT_MISC_DETECT`（`0x1fd3000`，一加给 6 和 6T 的厂商内核里叫 `tcsr-boot-misc-detect`）设成 scm 节点的 `qcom,dload-mode`。`qcom_scm` 在 probe 时把固件的下载模式写到那里，`qcom_scm.download_mode=` 不要求就是关，正常关机时再写一次关；没有寄存器时（sdm845 的设备树原来没有，这个 TrustZone 有没有旧的 SCM 调用不知道）它什么也写不了，固件开着的下载模式就一直开着，panic 后的重启或看门狗的复位都可能停在崩溃转储模式（[39](39-oneplus-6t.md) §8.4）。默认关的理由：手机得自己回来（闹钟、来电）；我们要读的是内核自己的日志，ramoops 在热重启后还留着；转储模式留下的整块内存不用高通的工具也读得出（[39](39-oneplus-6t.md) §8.5），可只有手机停在那里等人的时候才读得到。要转储时 root 用 `echo full > /sys/module/qcom_scm/parameters/download_mode` 打开，到下一次正常重启为止；要从开机就开着（§14.64 那种开机十几秒就出的错），在内核命令行加 `qcom_scm.download_mode=full`（§14.64 讲怎么一次性加）。耗电：开机时进一次 TrustZone，之后什么都没有。内核其余的部分：`CONFIG_PANIC_TIMEOUT=5`（§14.52）；没有卡死检测（kario-bsp 另一项改动）时卡死不会 panic，30 秒后由硬件看门狗复位（第 5 步）。kario-bsp 的 `tests/dload-test.py` 对着那个 tag 的 `sdm845.dtsi` 查这个寄存器，给了 Linux 源码树时用那个 tag 的 `dtc` 编出 6T 的设备树（2026-12-01：属性和块都在里面，没有新警告；kario-bsp 的 `make test` 通过）。6T 的内核本身没编。

- 跑（kario-bsp 固定的版本里有这个补丁的镜像；`ssh root@172.16.42.1`）：
  1. `cat /sys/module/qcom_scm/parameters/download_mode; dmesg | grep -i -e 'download mode' -e qcom_scm`。
  2. panic：`sync; echo c > /proc/sysrq-trigger`，看着屏幕。
  3. 起来以后：设置 › 关于手机 › 上次重启；`phone-lastboot show`。
  4. 要转储：`echo full > /sys/module/qcom_scm/parameters/download_mode; sync; echo c > /proc/sysrq-trigger`，看着屏幕；然后照 [39](39-oneplus-6t.md) §8.4 的第 1–4 步。
  5. 下载模式关着时看门狗的复位：§14.52 第 5 步，看着屏幕。
- 应该：第 1 步 `off`，没有 `failed to set download mode`；第 2 步定住约 5 秒后自己重启，回到 Kario，不是 CrashDump 画面；第 3 步「内核崩溃」，下面一行「Kernel panic - not syncing: sysrq triggered crash」；第 4 步出现 CrashDump 画面（固件读的就是这个寄存器），按住电源键以后要么是「内核崩溃」和同一行（用电源键离开转储模式保住了内存），要么是「断电」（没保住：那么停在转储模式的崩溃给下一次开机什么也留不下，只有照片）；第 5 步约 30 秒后重启回 Kario，上次重启是「看门狗复位」或「复位（没有正常关机）」（什么时候是哪个见 §14.52）。
- 改不改：第 1 步有 `failed to set download mode: <错误>`：TrustZone 不让经 SCM 读写这个寄存器，内核没有别的路，这个补丁在这个固件上没用；记下错误。第 1 步对、第 2 步却进了 CrashDump 画面：固件不是看这个寄存器决定的，或者它自己又把模式打开了；第 4 步能分清（那里也没有画面：不是这个寄存器）。第 2 步重启了、第 5 步却进了 CrashDump 画面：TrustZone 自己把看门狗的复位当成崩溃（它的调试镜像；下载模式关着时 `qcom_scm` 在 probe 时请它关掉，回答不记日志）：那么检测器抓不到的卡死还是停在那里，测试的人照 [39](39-oneplus-6t.md) §8.4 做。
- 记在：这一节和 [39](39-oneplus-6t.md) §8.4（日期、镜像、照片上是什么）；结果替换 [17](17-app-sandbox.md) §5.2 里的「**未上真机**」；中英文一起改。
- 不要：在装更新或在写重要东西时做第 2、4 步；第 4 步以后把转储模式开着日常用（正常重启一次就关了）。

### 14.64 基带起来以后 SYSTEM_NOC 上的安全违规：怎么二分（整机；**未上真机**）

2026-12-01 Honor 读的转储（[39](39-oneplus-6t.md) §8.5、§16.21）：userdata 布局刷好后的第一次开机，基带起来 1.5 s 后，TrustZone 截住片上总线 SYSTEM_NOC 上的一次安全违规，直接进了 CrashDump，Linux 来不及打印任何东西；PMIC 记的是 PS_HOLD 热复位。只有这一个样本，之前几次 userdata 布局的开机基带都正常。

- TZ 日志：`ERRLOG0_LOW = 0x415`、`ERRLOG0_HIGH = 0x3f`、`ERRLOG1_LOW = 0x12b`、`ERRLOG1_HIGH = 0x2101`、`ERRLOG2_LOW = 0x92adf300`、`ERRLOG3_LOW = 0x200`，然后 `Fatal Error: NOC_ERROR`，CPU 1 上的 FIQ 198。按 Arteris FlexNoC 通用的格式读（高通没公开 SDM845 的）：ERRLOG0 的 bit 10:8 是错误码，4 是安全违规；ERRLOG0_HIGH 是长度减一，64 字节；ERRLOG2 是地址 0x92adf300，在 mpss（0x8e000000–0x957fffff，基带的内存，基带起来以后只归它）里面；ERRLOG1 是路由号，说明是哪个主设备发的，要高通的 SDM845 路由表才解得开；ERRLOG3 当作用户位（当作地址的高 32 位，地址就不在内存里了）；ERRLOG0 的操作码对不上通用格式，是读是写不知道。TZ 的时间戳 0x16e73f3d 是开机 20.0 s，对到内核大约 16.0 s。
- 内核最后几行：14.52 s `ipa 1e40000.ipa: received modem running event`、`remoteproc3 … is now up`，15.70 s `qcom-q6v5-mss 4080000.remoteproc: Handover signaled, but it already happened`。这一行不是基带重启：从报告 001 起每次开机都有，总在 `is now up` 以后 1.1–1.2 s（报告 011 里 cdsp 也有）。7.1-rc1 给 SMP2P 加的 v2（42c4cf5d4828）在协商了 SSR 应答以后，每来一次中断都把所有入站位记的「上次的值」清零，提交说明写的却是「检测到 SSR 时」；于是下一次中断把还是 1 的位都当成新的上升沿再报一遍。收到的一方都挡住了重复（q6v5 的 `handover_issued`、IPA 的 `notified`），所以只多一行日志，它不碰内存，和这次崩溃无关。上游到 master 都还是这样。kario-bsp 给 linux-sdm845 的补丁 `0004-soc-qcom-smp2p-Reset-the-inbound-values-only-on-a-restart.patch` 只在对方真的重启了才清零（kario-bsp 的 `tests/smp2p-test.py`：一个位置 1 以后它的处理函数只跑一次，对方重启以后再跑一次；原来的代码每次中断都再跑）；带它的镜像上这一行应该不再出现（**未上真机**）。
- 谁会碰 mpss，看 `drivers/interconnect/qcom/sdm845.c` 的拓扑：SYSTEM_NOC 上过的是 aggre1（UFS、SD 卡、QUP1、PCIe0）、aggre2（IPA、加密引擎、QDSS、USB、QUP2、PCIe1）、PCIe、GIC 和 IMEM。GPU（走 mem_noc）、视频编解码 venus、显示和相机（走 mmss_noc）不经过它，排除；基带自己的主设备在 mpss 里是允许的。
  - IPA：6T 上它的固件由 Linux 加载（`qcom,gsi-loader = "self"`），在 ipa-fw（0x8c400000）和 ipa-gsi（0x8c410000），都不在 mpss 里；`IPA driver setup completed` 在基带起来以前。基带「正在启动」时驱动给 IPA 的微控制器上电、把 SMP2P 上的时钟回答复位；「已经起来」（`received modem running event`）时只记这一行。之后基带经 QMI 和 IPA 驱动握手，成功时什么也不记：正在这个窗口里。
  - Wi-Fi：WCN3990 的固件跑在基带的处理器上。正常的开机（报告 016）handover 那行之后 0.09 s 就是 ath10k 的 `qmi chip_id`，接着 `qmi fw_version`：也在这个窗口里。ath10k 只把 wlan-msa（0x8df00000，1 MiB，紧挨在 mpss 下面）分给 Wi-Fi，范围外的一律拒绝，分不到 mpss 的页；可 WCN3990 的拷贝引擎自己就是一个 DMA 主设备。
  - 其余：rmtfs 用 0xf5b00000 那块（不在 mpss 里），也是它启动基带（`rmtfs -r -P -s`）；memshare 内核和用户态里都没有。第一次开机 ext4 在扩、UFS 很忙，可 UFS、USB、QUP 都经过 SMMU，地址错了先报的是 SMMU 的错误。sdm845-mainline 关掉了加密引擎（`crypto@1dfa000`：用它会陷进 TrustZone、硬复位）。
- 7.1-rc1 里查过：`qcom_q6v5_mss`（新 SoC；sdm845 不设 `need_pas_mem_setup`）、`qcom_q6v5.c`（2025-09 以来没变）、`drivers/net/ipa`（IMEM 那块改从设备树读，sdm845 上还是 0x146bd000、0x2000，和以前一样；其余是 IPA v5 的）、ath10k 的 QMI：没有碰 mpss 的回归。Kario 原样用 sdm845-mainline 的设备树，它和上游 7.1-rc1 在基带、IPA、Wi-Fi 和保留内存这几个节点上一样。
- 固件：sdm845-mainline 的 firmware-oneplus-sdm845 只有 `enchilada` 一个目录，6 和 6T 共用（上游 6T 的设备树也指向它）；6T 的 MBA 每次开机都验过、跑起来了。是不是和这台 6T 自己 `modem` 分区里的同一版：第 5 步（2026-12-19 起默认的镜像用的就是分区里的那份，[39](39-oneplus-6t.md) §10.1）。

所以还说不出是谁。二分的开关是内核的 `module_blacklist=`（逗号分开的模块名，内核加载模块时照它拒绝；这三个都编成了模块）：

| 模块 | 关掉的 | 代价 |
|---|---|---|
| `ipa` | IPA | 没有移动数据；电话、短信、Wi-Fi 还在 |
| `ath10k_snoc` | Wi-Fi | 没有 Wi-Fi |
| `qcom_q6v5_mss` | 基带 | 没有电话、短信、移动数据，也没有 Wi-Fi（它的固件跑在基带上）；rmtfs 起不来、一直重启，不碍事；充电模式也不加载它 |

- 跑（装着 userdata 布局的 6T，镜像照旧）：
  1. 复现率：同一个安装正常重启 10 次（Shell 的电源菜单或 `systemctl reboot`）。每次起来记上次重启（§14.52）和 `dmesg | grep -e 'is now up' -e 'Handover signaled' -e 'qmi chip_id' -e 'ipa 1e40000'`。10 次都不出：是第一次开机才有的条件（ext4 在扩，什么都是第一次），那就重刷、看第一次开机，做 3 次（`fajita-flash.sh flash` 重写 userdata，手机上 Kario 的数据没了）。
  2. 每次 CrashDump：照 [39](39-oneplus-6t.md) §8.5 读，ERRLOG1、ERRLOG2、ERRLOG3 和上面的比。带 §14.63 补丁的镜像出错时不停在 CrashDump，重启回来，上次重启是「复位（没有正常关机）」、控制台停在 16 s 左右：数次数照样数，要转储时用第 4 步的命令行。
  3. 10 次里出 2 次以上：分别关掉 `ipa`、`ath10k_snoc`、`qcom_q6v5_mss`，每个 10 次（第一次开机才出的，每个 3 次，用第 4 步）。正常重启的长期关法（userdata 布局的根可写；A/B 布局只能用第 4 步）：`echo 'blacklist ipa' > /etc/modprobe.d/zz-noc.conf; sync; systemctl reboot`，起来以后 `lsmod | grep -w ipa` 是空的。换下一个就改这个文件，做完删掉。udev 按别名加载模块，`blacklist` 挡得住（充电模式就是这样关掉基带和 Wi-Fi 的）。
  4. 只这一次开机（第一次开机，或要从开机就开着转储模式）：启动镜像的命令行加上开关，用 `fastboot boot` 起一次（[39](39-oneplus-6t.md) §5 的 `boot-with`，同 §14.24 工厂模式的做法；关别的就把 `ipa` 换成 `ath10k_snoc` 或 `qcom_q6v5_mss`）：

     ```
     yocto/fajita-flash.sh -d ~/kario-images boot-with module_blacklist=ipa qcom_scm.download_mode=full
     ```

     `qcom_scm.download_mode=full` 让带 §14.63 补丁的镜像出错时也停在 CrashDump；旧镜像本来就停在那里。第一次开机：`fajita-flash.sh -n flash` 打出它要跑的 fastboot 命令，照着手工跑，最后的 `fastboot reboot` 不跑，换成上面这条 `boot-with`。起来以后 `cat /proc/cmdline` 里有这两个，`lsmod | grep -w -e ipa -e ath10k_snoc -e qcom_q6v5_mss` 里没有关掉的那个。
  5. 固件版本（经 USB 控制台，[39](39-oneplus-6t.md) §7；只读挂，不写那个分区）：

     ```
     mkdir -p /tmp/modem && mount -o ro -t vfat /dev/disk/by-partlabel/modem_b /tmp/modem
     strings /tmp/modem/image/modem.b* | grep -m1 -o 'QC_IMAGE_VERSION_STRING=MPSS[^ ]*'
     strings /lib/firmware/qcom/sdm845/OnePlus/enchilada/modem.mbn | grep -m1 -o 'QC_IMAGE_VERSION_STRING=MPSS[^ ]*'
     umount /tmp/modem
     ```

     `modem_a` 也做一遍。挂不上（内核里没有 vfat）时，`dd` 出分区，在电脑上 `mount -o loop,ro`。2026-12-19 以后默认的镜像没有 `/lib/firmware/qcom/sdm845/OnePlus/enchilada/`：基带的固件就是这个分区里的（§14.135，[39](39-oneplus-6t.md) §10.1），第二条 `strings` 跳过；要比两份就用 `fajita-closedfw.yml` 的镜像。
- 应该（怎么读）：关掉哪一个以后 10 次都不出、开着时出，就是它那条路：`ipa` 是 IPA 和基带的握手或 IPA 的 DMA，`ath10k_snoc` 是 Wi-Fi 的 MSA 握手或拷贝引擎；只有关掉 `qcom_q6v5_mss` 才不出，是基带起来以后的别的什么（rmtfs 的服务、基带自己）。关了基带还出：和基带无关，这时 mpss 不归基带，转储里的地址会在别处。几次转储的地址和路由号都一样：同一个主设备、同一块缓冲区；每次不一样：有东西在乱写。第 5 步两行一样：固件就是这台手机的那一版；不一样：记下两行，先别换（要把 `modem.mdt` 和 `modem.bNN` 合成一个 `.mbn`，还没写）。
- 改不改：等第 3 步说清是哪条路再改那个驱动；现在什么也不改。
- 记在：这一节和 [39](39-oneplus-6t.md) §16.21（每次开机一行：日期、镜像、第几次、出没出、上次重启、开关）；中英文一起改。
- 不要：往 `modem` 分区写任何东西；把 `zz-noc.conf` 留在日常用的手机上；用 MSM 下载工具或 edl 的写入命令（[39](39-oneplus-6t.md) §3.4）。

### 14.65 状态栏的 Wi-Fi 标记（报告 016 §2.5；单元测试 ✓；**未上真机**）

做了什么见 [23](23-renderer-protocol.md) §4 的 `wifi`、`wifi_signal`：连着 Wi-Fi 时状态栏在 VoLTE（没有时在网络类型）左边画一把扇形，亮几格按 iwd 报的信号强度（`StationDiagnostic` 的 RSSI，拿不到时用扫描列表里的信号）；正在连时整把暗着；这个接口上没有默认路由时右下角一个警示色的「!」；Wi-Fi 关着或没连时什么也不画。亮屏时 Shell 每 5 秒看一次，网络一变（连上、断开、换网络、netlink 报地址或路由变了）马上看；熄屏时不看。不探测是否真能上互联网（强制门户照样算连着）。

- 跑（这棵树合并这项以后构建的试用镜像；一个能上网的 Wi-Fi，记下 2.4 还是 5 GHz，不写名字；USB 控制台的 SSH，[39](39-oneplus-6t.md) §7）：
  1. 设置 › Wi-Fi 关掉：看状态栏。再打开，盯着状态栏网络类型的左边，直到连上。
  2. 站在路由器旁边记下几格，同时 `iwctl station wlan0 show | grep -i rssi`；走到隔两道墙的地方等 10 秒，再记一次、再跑一次；走回来。
  3. 没有路由：`ip route show dev wlan0; ip -6 route show dev wlan0 | grep default`，然后 `ip route del default dev wlan0`（有 IPv6 的默认路由也 `ip -6 route del default dev wlan0`），等 10 秒看状态栏；再在设置里把 Wi-Fi 关掉、打开（iwd 重新 DHCP），等它连上。
  4. 连着 Wi-Fi 打一个电话（或让第二部手机打进来接起），看状态栏中间的通话字和扇形。
  5. 强制门户（有的话）：连上，不登录，看状态栏。
- 应该：第 1 步关着时网络类型左边什么也没有，打开后先是一把暗的扇形（一两秒），连上后亮起来；第 2 步 RSSI ≥ -60 是 4 格、≥ -67 3 格、≥ -75 2 格、≥ -85 1 格，再弱也亮 1 格，换地方后 5 秒内跟着变；第 3 步 5 秒内扇形右下角出现警示色的「!」，重新连上以后没了；第 4 步通话的字放在时间和标记之间，不压住扇形，扇形也不被让掉；第 5 步扇形照常亮，没有「!」（没有探测，**未实现**）。
- 改不改：格数和 RSSI 对不上一档以上：按第 2 步的数改 `shell/radios.go` 的 `barsOf`；`iwctl` 不显示 RSSI（ath10k 的 iwd 不给诊断）时格数来自扫描列表，可能慢一些，记下；能上网却有「!」：交上 `cat /proc/net/route /proc/net/ipv6_route`（`shell/wifibar.go` 的 `hasDefaultRoute` 没认出来）；暗的扇形一直不亮：交上 `journalctl -b -u iwd --since '-5 min'`。
- 记到：本节（日期、镜像、频段、每步看到的）；[23](23-renderer-protocol.md) §4 那一段的「**未上真机**」换成结果；中文和英文一起改。
- 不要：贴 Wi-Fi 的名字、地址；第 3 步以后不重连就走（没有默认路由，推送、同步都断着）。

### 14.66 短信能发、收不到（报告 017 §9.2、018 §4.4；对着模拟的 ModemManager 和带补丁的 ModemManager 源码测过；**未上真机**）

做了什么（2026-12-03，读源码的结果见 [39](39-oneplus-6t.md) §11.1「短信」、[39](39-oneplus-6t.md) §16.22）：

- telephonyd 的日志：每条收到的短信一行 `sms <id> in: received (<ModemManager 的对象>, storage <sm|me|none>[, class N][, 8-bit data])`，phone-smsd 存好、基带里删掉时一行 `sms <id> in: deleted from the modem`，分段的没到齐时 `sms <对象>: receiving, its other parts to come`，还有 `sms: ModemManager's default storage: <sm|me>`；不写号码和内容。ModemManager 报了短信却读不出来时写 `sms <对象>: cannot read it: …; again in N s`，1、2、4、8 秒后再读（以前不再读，等下次重启）。报告 017 的日志里看不出 ModemManager 报没报过短信，现在看得出。
- ModemManager 的补丁 0013：经 IMS 来、不存的短信，确认也经 IMS 回（[39](39-oneplus-6t.md) §11.1）。
- `phone-sms-diag`（`/usr/bin`，root 跑，telephonyd 一起装）：基带、存储和里面的短信、IMS 注册和它的短信服务、基带的短信路由、telephonyd、phone-smsd 和 ModemManager 开机以来的相关日志，然后让 ModemManager 打 DEBUG 日志（连 QMI 的消息）一分钟，这一分钟里给手机发一条短信，再收一遍。报告里没有号码、内容、IMEI、ICCID（七位以上的数字一律写成 `<number>`），也没有小区号。

再做的（2026-12-14，报告 018 §4.4：IMS 开、关两轮都没收到，两份报告里没有 ModemManager 的一行日志，[39](39-oneplus-6t.md) §16.23）：

- ModemManager 的日志进 journal：它以 `--log-journal` 启动（drop-in `phone-journal.conf`）。以前它经 syslog 写，busybox 的 syslogd 拿走了 `/dev/log`，它的日志（连报告 018 那一分钟的 DEBUG）都进了 `/var/log/messages`，`journalctl -u ModemManager` 是空的。
- ModemManager 的补丁 0025：收短信这一路每一步在默认级别（不开 DEBUG）有一行：启用基带时 `new MT message indications enabled`（或 `couldn't enable new MT message indications: …`）；每个 WMS 事件 `new MT message stored in <sm|me> at index N`、`new MT message handed over unstored[ over IMS] (3GPP, N bytes, acknowledgement needed)` 或 `WMS event report without an MT message`；确认 `MT message acknowledged`（拒了是 0013 的 `couldn't acknowledge MT message`）；读不出、解不开的 `couldn't read MT message: …`、`error parsing PDU (N): …`、`unhandled message format`。以前这些都只在 DEBUG 里。
- ModemManager 的补丁 0026：class 3 和不带 class 的短信也存进默认存储再通知（`messages of class 3 and none are stored and announced`，或 `couldn't store messages of class 3 and none: …`）；默认存储是 SIM 卡或基带时才设。
- `phone-sms-diag`：开头打出 `ModemManager started as: …`；基带的版本（`--dms-get-revision`）；`== the SIM's SMS status (EF_SMSS)` 里的 `memory capacity exceeded: set|clear|not read`；journal 里没有 ModemManager 时说 `nothing from ModemManager in the journal since boot`，改读 `/var/log/messages`（`== /var/log/messages since boot: ModemManager …` 和 `== the minute: ModemManager in /var/log/messages` 两段）。
- 测试：`yocto/mm-sms-test.py`：ModemManager 1.24.2 的 `src/mm-broadband-modem-qmi.c` 打上层里的整套补丁，收短信那几个函数对着 GLib 和 libqmi 的替身、用 AddressSanitizer 跑：设路由、事件（存下的、不存经 IMS 的、确认被拒的、解不开的、读不出的、没有短信的）、注册事件成没成，每种看日志的级别和引用计数；`--without 0025`、`--without 0026` 会失败。整套 26 个补丁在 Debian trixie 的容器里打在 1.24.2 上，`mm-broadband-modem-qmi.c` 用 ModemManager 自己的警告选项编译没有警告（libqmi 1.36.0，镜像里是 1.38.0；2026-12-14）；镜像的 Yocto 构建**未做**。`make mm-selftest` 的 `sms_diag`：新的几段，journal 里没有 ModemManager 时读假的 `/var/log/messages`，有时不读；在旧的 `phone-sms-diag` 上失败。

- 跑（第 019 轮；这棵树合并这项以后构建的镜像；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）或者串口上的 root shell；第二部手机当对方，没有就用这张卡自己的号码；先看 `mmcli -m any` 是 `registered`、`lte`）：
  0. `journalctl -b -u ModemManager --no-pager | grep -i 'MT message\|class 3'`：应该有 `new MT message indications enabled` 和 `messages of class 3 and none are stored and announced`；一行也没有时看 `systemctl cat ModemManager | grep ExecStart`（最后一行应该带 `--log-journal`）。
  1. `phone-sms-diag`。它先记下现在的状态（几秒），然后打出 `>>> send a text to this phone now; listening for 60 s`；看到这一行就用第二部手机给 6T 发一条短信，记下发出的时刻。60 秒后它自己结束，报告在 `/var/lib/phone/smsd/sms-diag.txt`（2026-12-15 起；以前的版本写在 `/var/lib/phone/sms-diag.txt`，新的版本第一次跑时把它搬过去，[43](43-phone-partitions.md) §11.3）。没有第二部手机：`phone-sms-diag -t <这张卡的号码>`，它开始时自己给自己发一条。中途 Ctrl-C 也会把 ModemManager 的日志级别改回去。
  2. 看 6T 的短信应用里有没有这条；`journalctl -b -u phone-telephonyd --no-pager | grep ' sms '`；`journalctl -b -u ModemManager --no-pager | grep 'MT message'`。
  3. 关掉 IMS 再来一遍：`systemctl stop 81voltd`，等到 `/usr/libexec/phone-telephonyd/ims-status` 不再说 `registered`（最多一分钟），`phone-sms-diag -o /var/lib/phone/sms-diag-noims.txt`，再发一条；做完 `systemctl start 81voltd`，一分钟内 IMS 又注册上（§14.21）。
  4. 两次都没收到：在设置里开关一次飞行模式（基带重新启用，存下了、没读到的短信这时再列出来），一分钟后再看短信应用和 `journalctl -b -u ModemManager --no-pager | grep 'MT message'`。
  5. 交上两份报告（`cat /var/lib/phone/sms-diag*.txt`，或者 `scp` 拷出来）和第 0、4 步的输出，交以前自己看一遍。
- 应该（怎么读报告）：
  - 开头 `ModemManager started as:` 那一行带 `--log-journal`，`== journal since boot: ModemManager` 里有 `new MT message indications enabled` 和 `messages of class 3 and none are stored and announced`。有 `couldn't enable new MT message indications`：基带不报短信，ModemManager 一条也收不到，交上报告。说 `nothing from ModemManager in the journal since boot`：镜像不带这一项（或 drop-in 没装上），ModemManager 的行在后面 `/var/log/messages` 那两段里。
  - `memory capacity exceeded: set`：网络以为这部手机存不下，扣着发给它的短信，等它说有地方了才发；ModemManager 不会说（**未做**，见下面「改不改」）。`clear`：不是这个。
  - 那一分钟里有 `new MT message stored in <sm|me> at index N`，接着 `== the minute: telephonyd` 里有 `sms … in: received`：基带到 telephonyd 这一路通。有 `stored` 没有 `received`：找 `couldn't read MT message`、`error parsing PDU`。
  - `new MT message handed over unstored`：这条没照 0026 的路由存（看开机那一段有没有 `couldn't store messages of class 3 and none`），后面应该跟一行 `MT message acknowledged`；没有：确认没送出去。
  - 那一分钟里 ModemManager 一行 `MT message`、`WMS event report` 也没有（DEBUG 里也没有 `Event Report`）：短信没到基带的 WMS，是网络那边的事；两轮的 `== IMS (VoLTE)`、`memory capacity exceeded` 和 `== the modem's SMS routes and network (QMI)` 一起交上。
  - `== the minute: ModemManager` 里有 `wms` 服务的 `Event Report` 通告（libqmi 打出的 QMI 消息），里面是 `MT Message`（存进去了：存储、第几条，后面跟一次 `Raw Read`）或者 `Transfer Route MT Message`（`Ack Indicator`、`SMS on IMS`），接着 `== the minute: telephonyd` 里有 `sms … in: received`：基带到 telephonyd 这一路通。telephonyd 有 `received`、短信应用里没有：看 `== the minute: phone-smsd`。
  - 有 `Event Report`、telephonyd 没有 `received`：ModemManager 收到了没交出来，找那一段里的 `error parsing PDU`、`couldn't take part`、`couldn't read MT message`。
  - 一个 `Event Report` 也没有：短信没到 ModemManager。看 `== IMS (VoLTE)` 里 SMS service 的 `Status`（`available` 才是 IMS 上收得了短信）；`modem.3gpp.eps.ue-mode-operation`（`ps-1`、`ps-2` 只有分组域，没有 SGs，短信只能经 IMS 来；`csps-1`、`csps-2` 也能经 SGs）；`--wms-get-routes` 的每一路，特别是 `Message Class: none` 那一路的 `Receipt Action`（`discard`：基带把它扔了；`transfer-only`、`transfer-and-ack`：交出来、等确认；`store-and-notify`：存下再报）；第 3 步关了 IMS 以后收不收得到。
  - 有 `Transfer Route MT Message`、`SMS on IMS` 是 yes：补丁 0013 的那一路；ModemManager 的日志里有没有 `couldn't acknowledge MT message`。
  - `== ModemManager's messages`：基带里留着的短信（状态、存在哪）。`state received` 一直留着：telephonyd 在等 smsd 存；`storage sm` 的很多条：SIM 卡满了，新的 class 2 短信存不下。
- 改不改：
  - class none、3 的路由 0026 每次启用基带时设成存下再报（报告的 `--wms-get-routes` 里这两路是 `store-and-notify`）。没设上（`couldn't store messages of class 3 and none`，或者还是 `transfer-only`、`discard`）：手工设：`qmicli -p -d qrtr://0 --wms-set-routes="type=point-to-point,class=none,storage=nv,receipt-action=store-and-notify"`，再做第 1 步。设回去：用第 1 步报告里原来那一路的值再设一次。
  - `memory capacity exceeded: set`：交上报告；要 ModemManager 告诉网络有地方了（RP-SMMA：libqmi 加 WMS 的 `Set Memory Status`，ModemManager 在启用基带、删了短信以后发），**未做**，机主定。
  - 关了 IMS 收得到、开着收不到：IMS 上的短信那一路；交上两份报告和 SMS service 的状态。
  - telephonyd 有 `cannot read it` 一直读不出：交上 telephonyd 的日志。
- 记到：本节；[39](39-oneplus-6t.md) §11.1「短信」；[39](39-oneplus-6t.md) §16.22、§16.23；[04](04-ui-language-telephonyd.md) ModemManager 一节的「短信」；[19](19-core-apps.md) §1 表短信一行；[32](32-messaging.md) 的状态行；中英文一起改。
- 不要：贴号码、内容；让 ModemManager 一直打 DEBUG（日志很快写满；`phone-sms-diag` 结束、Ctrl-C 时自己改回去，它被 `kill -9` 时手工 `mmcli -G MSG`）；在 `--wms-set-routes` 里动 class 2（存 SIM 卡的那一路）和 class 0、1（ModemManager 每次启用基带时自己设）。

### 14.67 启动时就没网的应用：`start` 先说没网（单元测试 ✓；**未上真机**）

做了什么见 [22](22-developer-api.md) §9.4 的「网络不在」：有 `net` 权限的应用说了 `hello`，Shell 先在循环外看一眼网络（iwd 的 Wi-Fi、无线电、不在 Wi-Fi 上时内核的缺省路由），看完才发 `start`，最多等 100 ms；没网时 `start` 带着 `net`，TypeScript 的运行时在应用的 `start` 处理函数之前读它。Shell 的日志：没网时 `<应用> starts offline, <n>ms after its hello`；100 ms 里没看完时 `<应用>: no look at the network within 100ms of its hello; started without`。镜像里有 `net` 权限的应用（浏览器、聊天示例、应用商店）都是 Go 的，Go 的 SDK 不用 `net`，所以手机上能看的是 Shell 这一半；运行时那一半和开发机上测的是同一份代码。

- 跑（整机，这棵树合并这项以后构建的镜像；USB 控制台的 SSH，[39](39-oneplus-6t.md) §7）：
  1. `ip route show default; ip -6 route show default`：记下有没有缺省路由、走哪张网卡。USB 的 `dbg0` 上不该有；有的话应用不算没网（走别的网卡的缺省路由），记下来再做下去。
  2. 打开飞行模式（Wi-Fi、移动数据都断）。结束浏览器（同 §14.56 第 3 步），回主菜单停 2 秒，打开它，等第一页出来，再 `journalctl -u phone-display --since '-1 min' --no-pager | grep -e 'starts offline' -e 'no look at the network' -e 'ready .* after start'`。做 3 次。
  3. 关掉飞行模式、连上 Wi-Fi，同样结束、打开浏览器 3 次，取同样的日志。
- 应该：第 2 步每次有 `com.phone.browser starts offline, <n>ms after its hello`，n 在 100 以下（iwd 的一次 D-Bus 调用加读一次路由），没有 `no look at the network`；第 3 步没有这两行；两步的 `ready … after start` 和以前差不多（等那一眼不算在它里面）。
- 改不改：第 2 步有 `no look at the network`，或者 n 常在 50 以上：记下 n 和当时的 `journalctl -b -u iwd --since '-2 min'`，交给改 `shell/netmove.go` 的 `netStartWait` 的人；第 1 步没有缺省路由而第 2 步没有 `starts offline`：交上 `ip route show table all; ip -6 route show table all`。
- 记到：本节（日期、镜像、每步的 n）；[22](22-developer-api.md) §9.4「网络不在」那一行的「**未上真机**」后面补上结果；中文和英文一起改。
- 不要：飞行模式下做完不关就走（推送、同步都断着）。

### 14.68 应用自己的图片（`image.put`）：解码的时间和内存（2026-12-04；单元测试 ✓；**未上真机**）

做了什么见 [22](22-developer-api.md) §4.6 的「应用自己的图片」：应用把图（JPEG、PNG、WebP，至多 8 MB、每边 4096）交给系统，Shell 在事件循环外一张接一张地解码、缩到 240 像素见方留着；图没来以前节点的 ThumbHash 模糊着画在那里（[23](23-renderer-protocol.md) §4 的 `blur`）。开发机（Xeon E5-2670，2.6 GHz）上解一张 4096×3072 的 JPEG 再缩小约 590 ms、分配 19 MB（`BenchmarkDecodePicture`）。手机上要知道的：一张最大的图要多久（聊天里图来了以后多久换上）、Shell 的内存跟着涨多少。还没有随系统的应用用它（聊天示例按需加载图片是 `wt-chatmedialazy`），所以先量解码，画在面板上的样子等聊天示例用上以后看。

- 跑（电脑上，这棵树合并这项以后；手机开着、USB 控制台的 SSH，[39](39-oneplus-6t.md) §7）：
  1. `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -o /tmp/shell.test ./shell`，`scp /tmp/shell.test root@172.16.42.1:/tmp/`。
  2. 手机上：`cd /tmp && ./shell.test -test.run '^$' -test.bench BenchmarkDecodePicture -test.benchtime 5x -test.benchmem`；再 `taskset -c 0 ./shell.test -test.run '^$' -test.bench BenchmarkDecodePicture -test.benchtime 3x`（小核）。
  3. 手机上：`./shell.test -test.run 'TestAppPicture(FromMemfd|Refused|Limits|OwnAndGone)' -test.v`。
  4. 跑第 2 步时另开一个 SSH：`grep VmHWM /proc/$(pidof shell.test)/status`，跑完前再看一次。
- 应该：第 2 步大核每张 1.5 s 以内、小核 4 s 以内，`B/op` 和开发机差不多（约 19 MB）；第 3 步全部 `PASS`；第 4 步的 `VmHWM` 在 100 MB 以内。
- 改不改：大核超过 1.5 s：解码时先按 JPEG 的 DCT 缩放解小图（`media/jpegscale` 有，相册从 2026-12-17 起这样解，[37](37-motion.md) §9.9；`image.put` 还用 `image/jpeg`）或把每边上限降到 2560（`shell/media.go` 的 `maxPhotoSide` 也管 mediad 给的视频预览图，相册另有 `maxAlbumSide`；只给 `image.put` 另设一个）；`VmHWM` 超过 100 MB：记下，同样降上限。
- 记到：本节（日期、镜像或提交、每一步的数）；[22](22-developer-api.md) §4.6 那一段的「**未上真机**」换成结果；中文和英文一起改。
- 不要：在手机上跑整个 `shell.test`（不带 `-test.run`，它要起假的应用、要几分钟，还会碰 `/run/phone`）。

### 14.69 聊天示例的聊天记录：结束、重启、断电以后还在（整机；**未上真机**）

做了什么见 [19](19-core-apps.md) §3.1：聊天示例把会话和消息存在它的数据目录 `/var/lib/phone/apps/com.example.chat/chat/` 里，列表先从一份小摘要（`chats.json`）画出来，会话打开时才读它的消息文件（`msgs/`）。

- 跑（这棵树合并这项以后构建的试用镜像；USB 控制台的 SSH，[39](39-oneplus-6t.md) §7）：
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

机主：开机以后很久没有移动网络。读了 017 镜像的这一串（kario `50d8682`，kario-bsp `dafbc14`，ModemManager 1.24.2 加 meta-phone 的 0001–0013），时间是报告 008、009 四次开机的 journal（[39](39-oneplus-6t.md) §16.13）和 017 的 `4080000.remoteproc is now up`（14.9 s）；这一版上每段多长**未量过**：

| 段 | 现在 | 在哪 |
|---|---|---|
| 内核到 `/sbin/init`，到 `basic.target` | 约 6.6 s；约 12.3 s | |
| rmtfs 到基带起来 | rmtfs、tqftpserv 是普通服务，排在 `basic.target` 后面；rmtfs 发布了自己的服务才让 remoteproc 启动基带（`-s`），基带加载固件，约 2.6 s（017：14.9 s 起来） | meta-qcom 的单元 |
| phone-qcom-uim | 和 rmtfs 一起起，每 2 秒问一次 UIM，SIM 卡的会话开了就退出，约 17 s | kario-bsp |
| phone-qcom-pdc | 问 SIM 卡的归属网络 10 次、每次隔 2 秒，开机时基带从来不答（四次开机都是），18–19 s 什么也没做；ModemManager 排在它后面，约 35 s 才起。只问一次的补丁（[39](39-oneplus-6t.md) §16.13）2026-12-05 进了 kario 钉的 kario-bsp（`f18bc8c`），017 以后的镜像有它 | kario-bsp |
| ModemManager 起来到建基带 | 至少 4 s：插件管理器在一个设备的第一个口来了 2 s 后才探测，4 s 后、最后一个口来了 2 s 后才建基带（`mm-plugin-manager.c` 的 `MIN_WAIT_TIME_MSECS`、`MIN_PROBING_TIME_MSECS`、`EXTRA_PROBING_TIME_MSECS`），是给 USB 基带的口一个个冒出来留的。6T 的基带只有两个口：QRTR 节点（`qrtr0`，`mm-qrtr-bus-watcher.c` 等它的 WDS、NAS、DMS 服务都在了才报，最多等 4 s）和 IPA 的网口（`rmnet_ipa0`，基带起来时 IPA 驱动就建好）。插件是 `qcom-soc`：QRTR 口自己带 `ID_MM_QCOM_SOC`，网口由 `77-mm-qcom-soc.rules` 按驱动 `ipa` 加上，两个口同一个 `ID_MM_PHYSDEV_UID`（`qcom-soc`）；没有 AT 口，不跑 AT 的探测和超时 | ModemManager |
| 建基带到报出来 | 初始化：开各个 QMI 服务的客户端、读 SIM 卡（卡还在启动时每 2 秒再看一次，有卡最多 30 次） | ModemManager |
| 报出来到 `Enable` | telephonyd 自己：不到 10 毫秒（模拟的 ModemManager 上量的，`mm_test.py` 的 `stages_with_the_modem_late`） | kario |
| `Enable` 到注册上 | 开射频、找网络、附着。附着接入点和计划的不同时，以前在启用以后才设，ModemManager 把射频降到低功耗再开回来，注册上了又掉、再注册一次；017b 和以前 rmtfs 是只读跑的（`rmtfs -r -P -s`：`-r` 让基带写进它的文件系统的东西只留在 rmtfs 的内存里），基带改过的附着设置重启就没了，开机时存着的和计划的不同就每次开机都这样；rmtfs 可写以后（§14.72）只有第一次 | 网络；telephonyd |
| 注册上到状态栏有信号 | ModemManager 注册上时马上读一次信号；telephonyd 和 Shell 跟着事件走，都不轮询 | |

最大的一段是 phone-qcom-pdc 的 18 秒，在 kario-bsp 里，补丁已经有、测过。改了的（2026-12-05）：

- telephonyd 和 Shell 在 journal 里写开机到有信号的每一步，带开机以来的单调时钟（[04](04-ui-language-telephonyd.md)「开机到有信号的每一步」）：一条命令看全（下面第 2 步）。
- telephonyd 在启用基带以前设 LTE 附着接入点，射频不再为它关了再开、不注册两次（[04](04-ui-language-telephonyd.md)「LTE 初始附着的接入点」；`mm_test.py` 的 `attach_apn`：旧代码上先 `Enable` 再设、注册两次）。
- ModemManager 的补丁 0014（meta-phone）：QRTR 节点和 IPA 网口都到了的设备马上探测，探测完就建基带，不再等 4 秒；每次开机、换 SIM 卡、基带重启都早约 4 秒。在 1.24.2 上和 0001–0013 一起打得上（`patch --fuzz=0`），在 Debian trixie 的容器里（libqmi 1.36，所以不带要 libqmi 1.38 的 0012）编译没有警告，ModemManager 自己的测试和不打补丁时一样（31 个过 30 个，`test-plugin-generic` 两边都失败）；探测本身只有手机上看得到。
- kario-bsp 的 pdc 补丁（[39](39-oneplus-6t.md) §16.13）打进了 kario-bsp（`f18bc8c`，2026-12-05 发布），`yocto/kas/phone-fajita.yml` 钉上了它：开机的 `phone-qcom-pdc` 只问一次（kario-bsp 的 `tests/pdc-select-test.py` 全过，新的两项在旧脚本、旧 unit 上失败）。
- 没改的：rmtfs 排在 `basic.target` 后面（基带也许能早几秒，先看第 3 步的数）；uim-select 每 2 秒问一次（最多多等 2 秒）；`Enable` 失败以后 telephonyd 不再试（要开关一次飞行模式；日志 `cannot enable the modem: …`，四次开机里没有）。

- 跑（018 的镜像，userdata 布局，插着能打电话、没开 PIN 锁的卡；USB 控制台的 SSH，[39](39-oneplus-6t.md) §7）：
  1. 关机，插着 USB 线。另一部手机开秒表，按电源键开机的同时开始计时；状态栏一出现信号格就停，记下秒数，同时在电脑上 `ssh root@172.16.42.1 cat /proc/uptime`，记下第一个数（SSH 还连不上就再来一次，记下是第几次）。
  2. 每一段的时间，一条命令：
     ```
     ssh root@172.16.42.1 "journalctl -b -o short-monotonic --no-pager | grep -E 'remoteproc is now up|Reached target Basic System|(Started|Finished) (Qualcomm remotefs|QRTR TFTP|Open the SIM|Activate the modem|Modem Manager|Phone telephony)|to service:|uim-select:|pdc-select:|LTE attach APN|cannot enable|creating modem|successfully created|state changed'" > boot-service-018.txt
     ```
  3. 谁在等谁：`ssh root@172.16.42.1 "systemd-analyze critical-chain ModemManager.service phone-telephonyd.service rmtfs.service; systemd-analyze blame | head -n 25; mmcli -m any | grep -i -A3 ports"` 存成 `boot-chain-018.txt`。
  4. 再开一次机，第 1–3 步再做一遍（文件名加 `-2`）。
- 应该：
  - `boot-service-018.txt` 里 telephonyd 的 `to service:` 依次是 `ModemManager on the bus`、`ModemManager's modem … (disabled)`、`SIM ready`、`Enable asked`、`enabled`、`registered on 4G`、`signal, N of 4 bars`，然后 Shell 的 `signal shown`；`signal shown` 的秒数和第 1 步 `/proc/uptime` 的数、秒表的数差不多（`/proc/uptime` 从内核起来算，秒表还多了引导程序那几秒）。
  - ModemManager 的 `Started Modem Manager` 到它的 `creating modem with plugin 'qcom-soc' and '2' ports` 不到 1 秒（没有 0014 时至少 4 秒）；`mmcli` 的 ports 只有 `qrtr0 (qmi)` 和 `rmnet_ipa0 (net)`。
  - `pdc-select:` 只有一行结论，`Finished Activate the modem…` 在 uim 结束 1 秒以内：kario-bsp 的补丁进了。还是隔 18 秒左右才 `nothing to do`：没进，ModemManager 因此晚 18 秒。
  - `LTE attach APN` 没有，或者在 `Enable asked` 之前；`registered` 之后没有又掉回 `searching`、`enabled` 的 `state changed`。镜像的 rmtfs 可写时（§14.72），第 4 步那次开机（`-2`）应该没有这一行。
  - 推算（**未验证**）：pdc 补丁和 0014 都在时，`Started Modem Manager` 约 18 s（017 以前的镜像约 35 s），`ModemManager's modem` 约 19 s（约 40 s），`signal` 再看网络要几秒。
- 改不改：`Started Qualcomm remotefs` 紧跟在 `Basic System` 后面、基带 `is now up` 离 `/sbin/init` 很远：rmtfs 可以不等 `basic.target`（kario-bsp 给它的 drop-in 加 `DefaultDependencies=no` 和它真要的设备、文件系统），交上第 3 步的 `critical-chain rmtfs.service` 再定。`creating modem` 离 ModemManager 起来还有 4 秒：0014 没起作用，下一次开机前 `mkdir -p /etc/systemd/system/ModemManager.service.d && printf '[Service]\nExecStart=\nExecStart=/usr/sbin/ModemManager --debug\n' > /etc/systemd/system/ModemManager.service.d/50-debug.conf`，开机后 `journalctl -b -u ModemManager --no-pager | grep -e 'plugin-manager' -e 'qrtr' | head -n 80` 交上，再 `rm -r /etc/systemd/system/ModemManager.service.d && systemctl daemon-reload`。`Enable asked` 到 `registered` 超过 20 秒：基带和网络，交上那一段 ModemManager 的行。`SIM pin`：那一段里有输 PIN 的时间，另记。
- 记到：[39](39-oneplus-6t.md) §16 新的一节（日期、镜像、两次开机每一段的秒数）；本节和 [04](04-ui-language-telephonyd.md) 两条的「未上真机」；§14.20 表 phone-qcom-pdc、ModemManager 两行。
- 不要：量的时候重启服务、开关飞行模式；把 `--debug` 的 drop-in 留在手机上；贴号码、IMEI、ICCID、IMSI（这几条命令的输出里没有，`--debug` 的日志里有）。

### 14.71 同时按电源键和音量键：卡住、画面溢出屏幕、电源菜单里点不了「关机」（机主 2026-12-05，镜像 017；改法在 2026-12-05 以后构建的镜像里，**未上真机**）

机主在 017 上同时按下电源键和一个音量键（哪一个没说），手机卡住，然后画面溢出屏幕，电源菜单里点「关机」没反应，只有重启才好。分析见 [28](28-battery.md) §7「放大镜和电源菜单」：Shell 没有电源键加音量键的组合；两个音量键一起按下（握着手机按到音量键中间）是辅助功能快捷方式，默认打开放大镜，放大时每帧整屏按 2 倍重画（6T 上一秒两三帧），画面围着焦点放大 2 倍，渲染器不报触摸，重启以后放大就没了。这是推断：017 的 Shell 不记快捷方式，journal 里看不出来。熄屏亮屏时的显示模式在代码里查过不变（同一个模式、同一块缓冲）；在手机上用下面第 1 步对一下。PMIC 自己按住电源键（或电源键加音量键）一段时间就复位（§14.10，[28](28-battery.md) §7「按住电源键不放会重启」），按的时间量下来记在这里。

- 跑（USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；不接蓝牙键盘，屏幕亮着、在待机界面）：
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

到 017b 为止：meta-qcom 的 rmtfs 单元是 rmtfs 1.3 自己的，`rmtfs -r -P -s`。`-r` 时 rmtfs 把基带要的分区读进内存（它的 `storage.c` 给每个打开的分区一块影子缓冲区，基带关掉那个文件时连它一起丢掉），基带写的只改这块内存，分区本身从来不写：`modemst1`、`modemst2` 这些一直是 Android 留下的样子（[39](39-oneplus-6t.md) §3.5）。读代码看对电话的影响（**未上真机**）：

- `phone-qcom-pdc` 激活的运营商配置存在基带的 EFS 里，重启就没了。`pdc-select` 激活以前先在 `/var/lib/phone-qcom/pdc-<MCC>-<MNC>` 记下 `activated`，以后的开机看到记录就不动（[39](39-oneplus-6t.md) §11.1 第 2 步），基带却回到了 Android 留下的配置：激活过的只在那一次开机里有效。报告 008、009 上开机那次它读不到归属网络，一次也没激活过（[39](39-oneplus-6t.md) §16.13）；SIM 卡开机以后才插进来时 `phone-qcom-uim-watch` 跑的那次可能激活。手工激活的（§14.6「VoLTE」第 7 步）、装进去的（第 8 步）也一样重启就没了。
- telephonyd 设的 LTE 附着接入点（`SetInitialEpsBearerSettings`）也存在 EFS 里，重启就回到 Android 留下的；开机时存着的和计划的不同，就每次开机都设一次（2026-12-05 起在 `Enable` 以前设，射频不为它重启，§14.70）。
- 基带自己记的别的（IMS 的设置、找过的网络和小区这一类）也每次回到 Android 的；开机找网络会不会因此慢**未知**。

改了（2026-12-05）：

- kario-bsp：`phone-qcom-rmtfs-writable`，rmtfs.service 的 drop-in `20-phone-qcom-writable.conf`：清掉 `ExecStart=`，换成 `ExecStart=/usr/bin/rmtfs -P -s`（`-P` 按名字交分区，`-s` 由 rmtfs 起停基带），别的不变（失败后的重启、OOM 的位置照旧）；只有 6T 的机器（`oneplus-fajita`）装它。它在 kario-bsp 的 pin-57fc099（`yocto/kas/phone-fajita.yml` 2026-12-10 起钉它）和 pin-21a0a4f 里，018 起的镜像都有。kario-bsp 的 `tests/rmtfs-test.py`：drop-in 和 meta-qcom 的单元合起来只剩这一条命令，包和机器对，kario 的刷机脚本认得出这样的镜像。
- kario：板子文件里 `oem_dycnvbk`、`oem_stanvbk` 的角色改成 `efs`（报告 016 的分区图里有，rmtfs 1.3 把它们当 `/oem/nvbk/static`、`/oem/nvbk/dynamic` 交给基带）：在备份里，`restore-efs` 也写回它们；`fajita-flash.sh` 刷 rmtfs 可写的镜像以前要备份里每个分区完整的一份，`backup-check` 只核对（[39](39-oneplus-6t.md) §3.5）。

可写以后（读代码，**未上真机**）：

- `pdc-select` 激活的配置留在 EFS 里，下次开机还是 Active，和 `/var/lib/phone-qcom/pdc-*` 的记录一致；手工激活、装的也一直留着（要退回就激活原来的那个，或照 [39](39-oneplus-6t.md) §9.1 写回备份）。userdata 布局每次 `flash` 换掉整个 userdata，记录跟着没了，`pdc-select` 会再选一次；A/B 布局刷机不动 userdata，只读那些开机留下的记录还在：第一次可写的开机以后 `rm /var/lib/phone-qcom/pdc-*`，让它再选一次（它只在读得到 SIM 卡的归属网络时选，开机那次多半读不到）。
- 附着接入点只在第一次设（`LTE attach APN` 一行），以后的开机基带存着的就是它，telephonyd 不再设。
- 关机：`systemctl poweroff` 时 systemd 停 rmtfs，rmtfs 先让 remoteproc 停基带，一直替它读写到它停下（`-s`），基带最后写的落进分区。按住电源键强制关机、死机后看门狗复位时基带可能写到一半；高通的做法是 `modemst1`、`modemst2` 轮流写，一份写坏还有另一份（照公开的说法，6T 上**未核实**）。
- 基带固件：Kario 装的是 `firmware-oneplus-sdm845` 的基带固件（Nura 的那份，[39](39-oneplus-6t.md) §10），和手机 `modem` 分区里 OxygenOS 的是不是同一版**未核实**（§14.64 第 5 步）；2026-12-19 起默认的镜像不装它，加载的就是 `modem` 分区里的那份（§14.135，[39](39-oneplus-6t.md) §10.1），只有 `fajita-closedfw.yml` 的开发镜像还是 Nura 的那份。可写以后是它写 EFS，回 OxygenOS 以后 OxygenOS 的基带读的是它写过的 EFS；不同版本的基带一般认同一份 EFS（升级基带时 EFS 不动），**未核实**；不对时照 [39](39-oneplus-6t.md) §9.1 写回备份。

- 跑（rmtfs 可写的镜像，018 或以后的；userdata 布局；插着能打电话、没开 PIN 锁的卡）：
  1. 刷以前，手机上还是 017b（或 017）：照 [39](39-oneplus-6t.md) §3.5 新做备份、`backup-check`；记下基带固件的两个版本（§14.64 第 5 步的命令，只读）；`ssh root@172.16.42.1 "qmicli -d qrtr://0 --pdc-list-configs=software; mmcli -m any | grep -i 'initial bearer'; mmcli -m any -K | grep equipment-identifier | sha256sum | cut -c1-12" > rmtfs-017.txt`（最后一行是 IMEI 的摘要，不是号码）。
  2. `yocto/fajita-flash.sh -d ~/kario-images flash`。应该有一行 `… runs rmtfs writing the modem's partitions (ExecStart=/usr/bin/rmtfs -P -s): the backup holds a whole copy of each of persist modemst1 modemst2 fsg fsc oem_dycnvbk oem_stanvbk`，备份目录的 `kario.txt` 里有 `rmtfs=writable`。拒绝了就照它说的补备份（[39](39-oneplus-6t.md) §3.5），不要用 `--rmtfs-without-backup`。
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
- 不对的时候（没信号、`mmcli -L` 没有基带、`dmesg` 里 remoteproc 一再崩溃、IMEI 的摘要变了）：关机，照 [39](39-oneplus-6t.md) §9.1 在 Nura 的调试 shell 里写回七个分区，刷回 017b，把三个文件和经过发回来。
- 记到：[39](39-oneplus-6t.md) §16 新的一节（日期、镜像、两次开机的结果、哪几个分区变了）；本节、[39](39-oneplus-6t.md) §3.5、§11.1 第 2 步和 [04](04-ui-language-telephonyd.md)「LTE 初始附着的接入点」的「未上真机」。
- 不要：在 rmtfs 可写的镜像开着时做备份、写回分区；为了试断电按住电源键强制关机；贴 IMEI、ICCID、IMSI（上面只取 IMEI 的摘要）。
### 14.73 省电模式下滑动卡住（机主 2026-12-06，镜像 017；改法在 2026-12-06 以后构建的镜像里，**未上真机**）

机主在 017 上：省电模式下有时滑动会卡住，界面无任何反应，电源键锁屏后再打开可以恢复。分析见 [28](28-battery.md) §11「滑动卡住」：查到的一处是面板关了再开、关着期间没来过 Shell 的帧时（同一分钟里亮屏、没被锁上，Shell 的画面没变就不发新帧），渲染器一直不收触摸，直到 Shell 的下一帧；省电模式的 15 秒息屏让「熄了马上亮、接着划」常见得多。018 里改了。是不是机主碰到的那一次是推断：017 的日志里看不出渲染器丢了触摸（018 起丢的时候记一行，统计里也有）。QEMU 上的自测用的是无头的渲染器，显示不出这一处。

- 跑（USB 控制台的 SSH，[39](39-oneplus-6t.md) §7，`ssh root@172.16.42.1`；不接蓝牙键盘；量的时候拔掉 USB 线，接着线时省电模式不起作用）：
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

6T 的 ABL 解锁着，追加给内核的命令行上有 `androidboot.verifiedbootstate=orange`（2026-11-24 在这台 6T 上记下的那一串，[39](39-oneplus-6t.md) §1；`yocto/qemu-userdata.sh` 照它模拟）。2026-12-07 以后构建的镜像里，系统的 `phone-keystored` 读它，照「设置 › 解锁设备」的解锁做：第一次开机清掉全部应用密钥（飞钱的、推送的；账号的密码不在其中），写解锁标记和解锁过的记录，设备认证从此报 `unlocked`，设置里写着「已解锁」，锁不回去（[43](43-phone-partitions.md) §7.1、§8.2）。这台 6T 没有出厂证书，镜像 018 起的飞钱（kario-os/feiqian，2026-12-09）把它当测试设备：照样付款，并在屏上写明（只有出厂认证过的手机，设备证书连到飞钱钉住的生产根，解锁了才不付款；[43](43-phone-partitions.md) §7.1）；更早的镜像里的飞钱在这里不付款。更新服务器收它的回报但分批推送不计入（[25](25-system-update.md) §0）。自测、浸泡用 Shell 自己起的服务，那里的设备照旧可信（§14.1）。

- 跑（USB 控制台的 SSH，[39](39-oneplus-6t.md) §7）：
  1. 装这个镜像以前（旧镜像上）：飞钱首页写着「设备可信」，「设置 › 更多设置 › 解锁设备」是「未解锁」（以前在设置里解锁过的照实记下）。
  2. 装好后第一次开机：`ssh root@172.16.42.1 "grep -o 'androidboot.verifiedbootstate=[^ ]*' /proc/cmdline; journalctl -b -u phone-keystored --no-pager | grep 'boot state'; cat /var/lib/phone/keystore/unlocked /var/lib/phone/keystore/ever-unlocked"` > boot-state-1.txt。
  3. 屏上：「设置 › 更多设置 › 解锁设备」；选它、确认「重新上锁？」；看提示。
  4. 打开飞钱：看首页设备那一行和它下面一行；进「安全中心」，看「启动状态」「设备证书」两行和下面一行。
  5. 飞钱首页「转账」：对方账户 `test@example.com`，金额 `0.01`，「下一步」；系统的确认框里输支付密码（没改过的是 `123456`）。看结果页。回首页：余额；「账单」里新的一笔；「付款码」：条形码和二维码出来，30 秒刷新。开着「指纹用于支付」的：再转一笔 `0.01`，确认框里按指纹。
  6. 重启，再照第 2 步取一份（`boot-state-2.txt`）。
  7. 自测里的飞钱：`$W --only '^飞钱：设备认证' selftest collect`。
- 应该：第 2 步是 `androidboot.verifiedbootstate=orange`，日志里有 `boot state: the bootloader is unlocked (orange): the device is unlocked, as in Settings; every app key erased` 和 `boot state: unlocked`，两个文件是 `unlocked by the bootloader` 和 `unlocked by the bootloader once`（以前在设置里解锁过的：没有 `every app key erased` 那一行，文件里是 `by the owner`）；第 3 步设置里是「已解锁」，重新上锁提示「操作失败：the bootloader is unlocked: …」，还是「已解锁」；第 4 步首页「✓ 设备可信 · 硬件密钥认证（模拟）」，下面「测试设备（没有出厂证书）：已解锁的设备也可付款」，没有「✗ 设备不可信」；「安全中心」里「启动状态：unlocked」、「设备证书：由这台手机自己的根签发，不是出厂时签发的（测试设备）」，下面也是那一行（镜像 018 以前的飞钱：首页「✗ 设备不可信：设备已解锁，飞钱不在解锁的设备上付款」，第 5 步不做）；第 5 步「支付成功」、「服务端验签：通过」、「已用支付密码确认」，余额少 ¥0.01，「账单」里有「转账给 test@example.com」，付款码正常；按指纹的那一笔收指纹、「已用指纹确认」（输支付密码确认时重新生成了指纹付款的密钥）；第 6 步没有 `every app key erased`，还是 `boot state: unlocked`；第 7 步通过。
- 记到：本节（日期、镜像、两份文件、看到的）；[43](43-phone-partitions.md) §8.2 解锁那一行的「**未上真机**」换成结果；中文和英文一起改。
- 不要：为了看绿色给 6T 重新上锁（[39](39-oneplus-6t.md) §9：锁错了要清空 userdata 才救得回来）。

### 14.75 TypeScript 应用的数据库 `kario.db`（开发机 ✓；**未上真机**）

做了什么见 [22](22-developer-api.md) §9.2 的 `db`：kario-jsrt 带 SQLite（镜像里链接 oe-core 的 `sqlite3`），每个应用在数据目录里一个 `kario-db.sqlite`（WAL，旁边有 `-wal`），活在运行时自己的线程上。

- 跑（这棵树合并这项以后构建的试用镜像，整机；开发者模式、信任过的数据线，[22](22-developer-api.md) §9.2 的 `kario device`；SSH 见 [39](39-oneplus-6t.md) §7）：
  1. 手机上：`ldd /usr/lib/phone/bin/kario-jsrt | grep -i sqlite`。
  2. 电脑上：`kario new dbcheck`，把 `cmd/kario/kario_test.go` 里的 `dbApp`（`TestKarioTestDB` 用的便签：「Add」提交一条，「Fail」在事务里写一条再回滚）存成 `dbcheck/src/main.ts`，`kario device install -open dbcheck`。
  3. 选项菜单里「Add」三次、「Fail」一次；`kario device restart com.example.dbcheck`，等它回来。
  4. 手机上：`ls -la /var/lib/phone/apps/com.example.dbcheck/`；`kario device logs com.example.dbcheck`。
  5. 再「Add」一次，紧接着在手机上 `kill -9` 这个应用的 kario-jsrt（`pgrep -f dbcheck`），从主菜单再打开。
- 应该：第 1 步有 `libsqlite3.so`；第 3 步每次「Add」以后列表马上多一条（不等），重开以后是 `3 notes`、没有 `lost`；第 4 步有 `kario-db.sqlite`（和 `-wal`），属主是这个应用的 uid，日志里没有 `db:` 开头的错误；第 5 步打开后是 3 条或 4 条，界面照常（不是半条、不报错）。
- 记到：本节（日期、镜像、每步看到的）；[22](22-developer-api.md) §9.2 `db` 一行里的「**未上真机**」换成结果，Yocto 构建的「**未验证**」也改掉；中文和英文一起改。
- 不要：在手机上用别的程序打开这个数据库（锁一直在应用手里，它会等到超时）；把 `dbcheck` 留在手机上（`kario device uninstall com.example.dbcheck`）。

### 14.76 整页的安全画面：截屏只留状态栏（2026-12-08；单元测试、开发机自测 ✓；**未上真机**）

页面的 `secure`（[22](22-developer-api.md) §3）：屏上照常显示，电脑经数据线截屏只留状态栏，任务切换器不写这一页的标题。2026-12-08 以后构建的镜像里，支付示例（`examples/pay-sample`）的账单页、账单详情、银行卡页和添加银行卡页用它；飞钱的这四页也用它（2026-12-11 起的飞钱；截它的账单页是 §14.91 的 T5）。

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

- 跑（USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；夜里那一段不接 USB：接着就不进深度待机）：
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

- 跑（这棵树合并这项以后构建的试用镜像，整机；开发者模式、信任过的数据线，[22](22-developer-api.md) §9.2 的 `kario device`；SSH 见 [39](39-oneplus-6t.md) §7）：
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

### 14.81 SIM 卡当安全芯片：卡里有没有 ARA-M、基带开不开逻辑通道、经 Kario 的路到卡（2026-12-08，Kario 的路 2026-12-09；开发机上、对着替身 ✓；6T 上 2026-12-14 只试了一张没有 ARA-M 的卡，见本节「结果」；有 ARA-M 的卡**未上真机**）

`SIM1` 在模拟基带上有（[30](30-nfc.md) §6.2）；手机上 ModemManager 后端经板子的 SIM 通道程序到卡，6T 上是 kario-bsp 的 `phone-qcom-uicc`（[30](30-nfc.md) §6.2.1；在 kario-bsp 的 pin-57fc099 里，kario 2026-12-10 起钉它，018 起的镜像都有）。要在 6T 上知道：卡里有没有 ARA-M，基带让不让经 QMI 开逻辑通道，通道是不是跟着开它的客户端（第 1 到 6 步，只用 qmicli，哪个镜像都能跑）；Kario 的路通不通（第 7 到 10 步，镜像里有 `phone-qcom-uicc` 时）。还没有用 `SIM1` 的应用，所以 Kario 的路经程序的 `--probe` 试：它走的就是 telephonyd 连上来时的那些代码（卡状态、开通道、发命令、关通道、放掉客户端）。只读，不改卡里的东西。

- 跑（USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；插着平常用的 SIM 卡；借得到运营商的「超级 SIM 卡」（营业厅换的，数字人民币的 SIM 卡硬钱包用它）的话两张都跑）：
  1. 卡和卡槽：`qmicli -p -d qrtr://0 --uim-get-card-status`，只记每个卡槽的 `Card state` 和应用的 `Application type`。
  2. 开一个到 ARA-M 的通道：`qmicli -p -d qrtr://0 --client-no-release-cid --uim-open-logical-channel=1,A0:00:00:01:51:41:43:4C:00`（卡在卡槽 2 时把 `1` 换成 `2`；AID 的写法先用 `qmicli --help-uim` 核对）。记下 `Open Logical Channel operation successfully completed: <N>` 的 N 和留下的客户端号 `CID: '<cid>'`，或者出错的那一行（`QMI protocol error (…)`）。
  3. 开成了就读规则：`qmicli -p -d qrtr://0 --client-cid=<cid> --client-no-release-cid --uim-send-apdu=1,<N>,80:CA:FF:40:00`；再不带 `--client-cid`（一个新的客户端）发同样的命令。记下两次的回答：最后两个字节是状态字，`90:00` 是有规则，`6A:88` 是没有规则（规则是应用的哈希和 AID，不是个人的，可以整条贴上）。第一次成了、第二次失败：通道跟着客户端。
  4. 关通道、放掉客户端：`qmicli -p -d qrtr://0 --client-cid=<cid> --uim-close-logical-channel=1,<N>`（不带 `--client-no-release-cid`，客户端随之放掉）。
  5. 不带 AID 开通道、再经它选：`qmicli -p -d qrtr://0 --client-no-release-cid --uim-open-logical-channel=1`，然后 `qmicli -p -d qrtr://0 --client-cid=<cid> --client-no-release-cid --uim-send-apdu=1,<N>,0<N>:A4:04:00:09:A0:00:00:01:51:41:43:4C:00`（N 是 1 到 3 时类别字节是 `0N`），记下回答，再照第 4 步关掉。
  6. 之后打一个电话、发一条短信、关开一次移动数据，看电话功能照常。
  7. 程序在不在：`systemctl status phone-qcom-uicc.socket` 是 `active (listening)`，`ls -l /run/phone/uicc.sock` 是 `srw-rw----`、root 和组 phone-telephonyd 的（kario 钉着 kario-bsp 的 pin-57fc099 时构建的镜像是 `srw-------`、root 的，018 就是：组是 pin-21a0a4f 带来的，kario 2026-12-16 起钉它）；`journalctl -b -u phone-telephonyd | grep 'logical channels through'` 有一行 `the SIM's logical channels through /run/phone/uicc.sock`。
  8. 经程序读 ARA-M 的规则：`/usr/libexec/phone-qcom/phone-qcom-uicc --probe A00000015141434C00 80CAFF4000; echo $?`。记下打出的每一行（`open …`，`ok <N> <SELECT 的回答>` 或 `err …`，`transmit <N> …caff4000`（类别字节像 telephonyd 写的：通道 1 到 3 是 `8<N>`），`ok <回答>`，`close <N>`，`ok`）、退出码，和 stderr 上的 `the UIM service's client <cid> through qmi-proxy`。
  9. 卡不在时再跑第 8 步（关机取出卡再开机，或者按 §14.26 开着机拔卡，等 `SIM: absent`）：记下回答和退出码。插回卡、等到 `SIM: ready` 以后再跑一次第 8 步。
  10. 之后照第 6 步再试一遍电话功能；`journalctl -b -u ModemManager --since '<第 7 步的时间>'` 里没有新的错误。
- 应该：第 2 步开成，通道号在 1 到 19 之间；有 ARA-M 的卡第 3 步第一次回 `FF:40:…:90:00` 或 `6A:88`；没有 ARA-M 的卡第 2 步就失败（记下错误）；第 6 步照常。第 7 步三样都在。第 8 步和第 2、3 步一致：有 ARA-M 的卡 `ok <N> …9000`（N 在 1 到 19 之间，SELECT 的回答以状态字 `9000` 结尾，比 qmicli 多出 SELECT 的回答），第二个 `ok` 和第 3 步第一次的回答一样，最后 `ok`，退出码 0；没有 ARA-M 的卡 `err noapplet`（或 `err failed …`，记下原话），退出码 1。第 9 步卡不在时 `err nocard`、退出码 1，插回后和第 8 步一样。第 10 步照常。
- 记到：本节（日期、镜像、卡是哪家运营商的、是不是超级 SIM 卡、每一步的回答，第 8 步的输出可以整条贴上）；[04](04-ui-language-telephonyd.md)「SIM 卡当安全芯片」和 [30](30-nfc.md) §6.2.1 里的「**未验证**」「**未上真机**」换成结果；中文和英文一起改。
- 不要：发第 3、5、8 步以外的 APDU（别的命令可能改卡里的东西、用掉 PIN 的次数）；贴出 ICCID、IMSI。
- 还试不了：会话中拔卡（要一个开着 `SIM1` 会话的应用，还没有；对着替身测过，[30](30-nfc.md) §6.2.1）。
- 结果（2026-12-14，img-018（kario 77901d6），Honor 的报告 018 §4.7）：一张中国移动的卡（报告没写是不是超级 SIM 卡）：第 2 步 `SimFileNotFound`（QMI error 80）；第 8 步 `err noapplet`，退出码 1；和「没有 ARA-M 的卡」的预期一致。第 1、3 到 7、10 步没有单独记下，第 9 步没做。有 ARA-M 的卡（比如超级 SIM 卡）开通道、读规则还没试过。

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

### 14.89 网页里的链接打开应用（2026-12-12；单元测试 ✓；**未上真机**）

[22](22-developer-api.md) §1.1：网页走到应用声明的链接时系统问用户，选了才打开；支付示例声明了 `examplepay:`。开发机上的测试是给 Shell 模拟 phone-webview 发来的消息，要看的：phone-webview（WPE WebKit）真的把点链接、脚本跳转报给 Shell，对话框出来、OK 打开支付示例、返回留在网页里，网页一直跳也不能一直弹。

- 准备：合并这一项以后构建的镜像（主菜单里有「支付示例」）；手机经 USB 连着电脑（[39](39-oneplus-6t.md) §7，电脑那头是 `172.16.42.2`）；电脑上一个空目录。
- 跑：
  1. 电脑：在那个目录里存 `links.html`，再 `python3 -m http.server 8000 --bind 172.16.42.2`。
     ```html
     <!doctype html><meta name="viewport" content="width=device-width">
     <p><a href="examplepay:pay?order=kpay1.e30.AAAA">pay</a></p>
     <p><a href="otherpay:x">other</a></p>
     <script>if (location.search == "?loop") setInterval(() => { location.href = "examplepay:loop"; }, 2000);</script>
     ```
  2. 手机：浏览器的地址栏输 `http://172.16.42.2:8000/links.html`。方向键移到「pay」，按 OK。对话框出来以后等一秒再按 OK。
  3. 切回浏览器，再在「pay」上按 OK，这次在对话框上按返回。再移到「other」按 OK。
  4. 地址栏输 `http://172.16.42.2:8000/links.html?loop`，不按键。对话框出来以后按返回，再等 20 秒；然后在「other」上按 OK，再等几秒。
  5. 电脑：`kario device syslog | grep -e 'link examplepay' -e 'not opened'`。
- 应该：第 2 步的对话框写「「浏览器」里的网页 http://172.16.42.2…想用「支付示例」打开链接：」和那个链接，确认键是「用支付示例打开」；按 OK 以后支付示例打开，提示「「网页 http://172.16.42.2…」请求的付款不对，没有付」（订单是假的；2026-12-18 起不安全的 http 页面带 `http://`）。第 3 步：按返回以后还在网页里；「other」什么也不弹。第 4 步：一秒多以后对话框自己出来；按返回以后 20 秒里不再出来（网页每 2 秒跳一次）；在「other」上按 OK 以后，2 秒内又出来一次。第 5 步的日志有 `link examplepay: from http://172.16.42.2:8000: opened with com.example.pay`、`… not opened (the user said no)` 和 `web view …: not opened: otherpay:x`，没有订单串。
- 记到：本节（日期、镜像、每一步看到的，对话框拍一张）；[22](22-developer-api.md) §1.1 和 [19](19-core-apps.md) 浏览器那一行的「**未上真机**」换成结果；中文和英文一起改。
- 不要：用真的付款订单、真的钱包。
### 14.90 NFC 标签碰一下付款（2026-12-13；单元测试 ✓、开发机自测 ✓；**未上真机**）

[30](30-nfc.md) §8.4：6T 不能在读卡器上刷，商户可以在收银台放一张写着付款应用付款链接的 NFC 标签；手机贴上去，标签上的链接是哪个应用声明过的，「NFC 标签」就写用那个应用打开（不用浏览器），OK 打开付款应用的付款确认。支付示例声明了 `examplepay:`，标签上的 `examplepay:pay?code=<收款码>` 打开和扫码一样的确认。开发机上的测试用模拟控制器，要看的：6T 读到真标签上这种链接（`|`、中文都在里面），弹层写「OK 用「支付示例」打开」，付款走得通，锁着时不弹、解锁后才弹。

先决：§14.34 读得到标签（[30](30-nfc.md) §8.4 说现在的版本在 6T 上找标签一直出错）；那一节第 5 步不行，这一节就不用试，只记一句。

- 准备：合并这一项以后、按 `SKU=oneplus-fajita-t9` 构建的整机镜像（主菜单里有「支付示例」）；连着 USB 控制台（[39](39-oneplus-6t.md) §7）；两张能写的 NTAG213 / 215 / 216（白卡、贴纸都行）；一台安卓手机装上能写标签的应用（比如 NFC Tools：「写」›「添加记录」›「自定义 URL / URI」）。一张写 `examplepay:pay?code=PAY|M10086|晨光咖啡|1500`；写的应用不认中文或 `|` 时改写 `examplepay:pay?code=PAY%7CM10086%7CCafe%7C1500`（下面的「晨光咖啡」就换成「Cafe」）。另一张写 `https://kario.example/demo`。写完用那台安卓手机读一遍，记录类型是 URI，内容一字不差。
- 跑（回到待机界面，亮屏、不锁）：
  1. 贴上收款码标签。弹出「NFC 标签」以后看最后一行，等一秒再按 OK。
  2. 付款确认里按 OK（付款），系统的确认框里输支付密码（没改过的是 `123456`），看结果，再按 OK 回首页看余额。
  3. 回待机界面（挂断键），锁上（亮屏锁着，[31](31-lock-and-biometrics.md) §2.1），把收款码标签贴着不动等五秒；不拿开，解锁。弹出「NFC 标签」以后按返回键。
  4. 拿开两秒以上，贴写了网址的标签，按 OK。
  5. 取日志：`journalctl -u phone-display -b | grep -e 'nfc tag' -e 'link examplepay'`。
- 应该：第 1 步一两秒内弹出，里面是那条链接，最后一行「OK 用「支付示例」打开 · 返回键取消」；按 OK 后支付示例打开到付款确认：「收款方：晨光咖啡（M10086）」、¥15.00。第 2 步：「支付成功」，余额比付款前少 ¥15.00。第 3 步：锁着时不弹，支付示例没有被打开；解锁后一两秒内弹出，按返回键后什么也不打开。第 4 步：最后一行照旧是「OK 打开 · 返回键取消」，OK 用浏览器打开这个网址。第 5 步：每贴一次一行 `nfc tag <UID>: 1 records, link true`，还有一行 `link examplepay: from nfc:tag: opened with com.example.pay` 和一行 `link examplepay: from nfc:tag: not opened (the user said no)`，这些行里都没有收款码本身。
- 记到：本节（日期、镜像、每一步看到的，弹层和付款确认各拍一张，写标签用的应用和写法）；[30](30-nfc.md) §8.4「碰一下」那几条和 [19](19-core-apps.md) 支付示例那一行的「**未上真机**」换成结果；中文和英文一起改。标签的 UID 不写进文档。
- 不要：用真的钱包、真的付款链接（飞钱的、别的付款应用的）；把写了收款码的标签留在别人拿得到的地方。

### 14.91 支付安全：确认框不收电脑的按键、截屏遮住、开发者模式下的 root、支付密码的等待（2026-12-13；宿主机测试 ✓；**未上真机**）

飞钱（产品的钱包）付款时靠的几道系统防线（[22](22-developer-api.md) §13）在开发机上都有测试，手机上一次也没看过：系统的确认框只收手机自己的按键，电脑经数据线截屏时遮住付款码、确认框和账单（[27](27-usb-typec.md) §4 的「注入的按键分得清」「截屏遮住安全画面」），开发者模式下飞钱不付款（[22](22-developer-api.md) §4.1 的付款规则），支付密码输错以后要等、重启不缩短（[31](31-lock-and-biometrics.md) §3.1）。支付安全在手机上的检查一共七项：T1–T3 是 §14.74（设备认证报已解锁）、§14.76（整页的安全画面）、[39](39-oneplus-6t.md) §15.4（系统更新和退回），T4–T7 在这里。T4–T7 按顺序做，后一项接着前一项留下的状态。

- 准备：
  - 2026-12-12 以后构建、带飞钱的 6T 试用镜像，`PHONE_BRINGUP = "0"`（[39](39-oneplus-6t.md) §4）：带 USB 控制台的镜像上 USB 控制器归控制台，没有信任的数据线（[27](27-usb-typec.md) §3.4；本文 §14.24 的最后一条），`kario device` 用不了。
  - 和 6T 配好的蓝牙键盘（§14.11）。系统的确认框和改支付密码的界面弹出时屏上没有数字键盘，6T 上的支付密码只能用它打；它的键是手机自己的按键，不是电脑发来的。
  - 电脑：Kario 的源码树和装好的 `kario` 命令（T4、T5 装源码树里的 `examples/guidelines`），一个放截图的空目录。
  - 开发者模式先关着：打开飞钱，首页是「✓ 设备可信 · 硬件密钥认证（模拟）」，下面是测试设备那一行（§14.74）；进一次「付款码」，等条形码和二维码出来（付款码要在开发者模式关着时领过一次，开发者模式下才照样显示），回首页。
  - 然后在设置里打开开发者模式，插上数据线，手机问「信任这台电脑吗？」时信任（文件共享，不是文件传输；[27](27-usb-typec.md) §3、§4）；电脑上 `kario device syslog -n 1` 回一行日志，不报 `ssh could not reach` 或 `the phone does not answer`。
- **T4 确认框不收电脑的按键**。开发者模式下飞钱付款前就停在「未付款」、不叫出系统的确认框（T6 第 2 步），而 `kario device key`、`type` 只在开发者模式下才有，所以这一项用 `examples/guidelines`：它的 `pay-do` 页上的「付款」直接叫系统的确认框（`auth.confirm`），不看设备认证，也不动钱。
  1. 电脑，在源码树的根目录：`kario device install -open examples/guidelines`。
  2. 手机：在「规范的正反例」的列表里选 `pay-do`（点它，或用蓝牙键盘的方向键移过去按 Enter），在「付款」页上选「付款」，等系统的确认框出来。
  3. 电脑：`kario device type 123456`，再 `kario device key enter`；记下电脑每次说的和手机上的提示。
  4. 电脑：`kario device key esc`。
  - 应该：第 2 步确认框的标题是「系统安全确认」，写着「应用：Guidelines（com.example.guidelines）」和「向「晨光咖啡」付款 ¥18.00」，状态栏中间是「■ 安全模式」。第 3 步确认框上的六个圆一个也没填上，电脑两次都报错：`kario: the phone: key 1 of 6 refused: a trusted confirmation takes only the keys of the person holding the phone`（`key enter` 那次是 `key 1 of 1`），手机上提示「电脑发来的按键不能回答这个，请用手机自己的按键」。第 4 步电脑说 `pressed 1 keys`（注入的取消可以），确认框关掉，回到「付款」页；什么也没签、没付，飞钱的余额不变。
- **T5 截屏遮住付款码、确认框和账单**：
  1. 飞钱首页进「付款码」（码在屏上照常显示）；电脑：`kario device screenshot -o paycode.png`。
  2. 照 T4 第 2 步再叫出确认框；电脑：`kario device screenshot -o confirm.png`；然后用手机自己的返回取消（蓝牙键盘的 Esc）。
  3. 飞钱首页进「账单」（没有账单、页面空着也一样）；电脑：`kario device screenshot -o bills.png`。
  4. 电脑：`kario device uninstall com.example.guidelines`。
  - 应该：每次电脑先说一行 `masked: …`，再说 `<文件> (… bytes)`：第 1 步 `masked: the screen shows secure content`，第 2 步 `masked: the screen shows a trusted confirmation`，第 3 步 `masked: the screen shows a secure page`。paycode.png 里有状态栏、标题和软键，中间一块「安全画面」的遮挡，没有条形码、二维码和号码；confirm.png 里没有确认框（没有「系统安全确认」、金额、圆），只有状态栏（中间「■ 安全模式」）、下面「付款」页的标题和软键和那块遮挡；bills.png 只有状态栏，下面整块遮住，没有标题、软键和账单的字。三次手机屏上都照常显示。
- **T6 开发者模式：飞钱不付款，root 看得见密钥文件**：
  1. 开发者模式开着（从准备起一直开着）。打开飞钱，看首页设备那一行和「安全中心」。
  2. 「转账」：对方账户 `test@example.com`，金额 `0.01`，「下一步」。
  3. 电脑：`ssh root@10.71.0.1 'ls -l /var/lib/phone/keystore /var/lib/phone/keystore/apps/com.phone.wallet'`（问密码时直接回车：root 没有密码），存下输出。只列，不打开、不拷任何一个文件。
  4. 设置里关掉开发者模式；电脑上再跑一次第 3 步的 `ssh`。
  5. 回到飞钱（不用关掉重开），再转 `0.01`，在确认框里用蓝牙键盘输支付密码（没改过的是 `123456`）。
  - 应该：第 1 步首页和安全中心写「✗ 开发者模式下不付款：在设置里关掉开发者模式后再付」，不是「✓ 设备可信」。第 2 步是「未付款」页，写着同一句和「付款前刚用新的设备认证查过」，**不**出系统的确认框（出了的话这个飞钱比 2026-12-12 的旧：用 Esc 取消，记下它的版本）。第 3 步列出 `device.key`（旁边还有 `device-sm2.key`、`pin.json` 等）和飞钱的密钥文件（`*.json`），属主都是 `root`，文件都是 `-rw-------`（0600），目录是 `drwx------`：开发者模式下信任的数据线就是 root 的 shell（[27](27-usb-typec.md) §4.2），root 读得到设备密钥和飞钱的密钥（密钥服务是软件的，[22](22-developer-api.md) §13），这是已知的缺口，照实记下。第 4 步连不上（22 端口只在开发者模式下放行，[27](27-usb-typec.md) §4）。第 5 步「支付成功」，余额少 ¥0.01，首页回到「✓ 设备可信」。
- **T7 支付密码输错以后要等，重启也不缩短**（开发者模式关着，接着 T6）：
  1. 设置 › 指纹与密码 › 「修改支付密码」：用蓝牙键盘输现在的（`123456`），再输两遍新的（不能是 `123456`）。看提示和这一行下面写的。
  2. 飞钱「转账」`0.01` 给 `test@example.com`，「下一步」；确认框里连着输 5 次错的支付密码（比如 `000000`），每次看确认框写什么；第 5 次以后再输一次，看提示的秒数。
  3. 用 Esc 取消确认框，马上按住电源键，在电源菜单里选「重启」。
  4. 开机后：设置 › 指纹与密码，看「修改支付密码」下面那一行；再在飞钱里转 `0.01`，确认框里输一次错的。
  5. 等提示的秒数过去，输新的支付密码。
  6. 打开开发者模式，电脑：`kario device syslog -u phone-keystored | grep 'payment PIN'`；然后关掉开发者模式。
  - 应该：第 1 步提示「支付密码已修改」，那一行不再写「还是出厂的支付密码 123456，请修改」。第 2 步前 4 次是「密码错误，还可尝试 4 次」到「还可尝试 1 次」，第 5 次是「支付密码错误次数过多，30 秒后再试」，确认框不关；等待中输的不验、不计数，提示的秒数变小。第 4 步那一行写着要等时记下秒数（开机慢的话已经等完、不写）；输错的那一次马上又是「支付密码错误次数过多，… 秒后再试」（至多 30 秒），**不是**「还可尝试」：错了几次写在文件里，重启后还在，密钥服务开机时从头再等满当前的 30 秒，等待不因重启变短（剩下的不接着算，所以开机慢时看不到「重启后还在等」，看得到的是次数没清零）。第 5 步「支付成功」，余额少 ¥0.01。第 6 步有一行 `payment PIN wrong (6 in a row): next try in 30000 ms`（第 4 步落在密钥服务起来后 30 秒内时是 `(5 in a row)`，毫秒数小一些）。
- 记到：本节（日期、镜像、飞钱的版本、电脑每次说的、三张截图、T6 第 3 步的列表、T7 每次的提示）；[22](22-developer-api.md) §13「禁止截屏」「Root / 篡改信号」「系统安全确认、支付密码」三行、[27](27-usb-typec.md) §4 和 [31](31-lock-and-biometrics.md) §3.1 的「**未上真机**」换成结果；中文和英文一起改。截屏里要是露出了付款码或确认框的内容，那就是这一项的结果：图只交给机主。
- 不要：打开、拷贝或贴出任何密钥文件（只 `ls -l`）；用真的钱、真的账户；把新的支付密码写进文档。改过的支付密码改不回 `123456`（界面不收），之后各节写「没改过的是 `123456`」的地方用新的。离开前把开发者模式照原样留着。

### 14.92 商户订单付款：演示商户的订单经系统交给支付示例（2026-12-13；单元测试 ✓、开发机自测 ✓；**未上真机**）

[12](12-super-app-capabilities.md) §4、[22](22-developer-api.md) §4.10：商户服务端签名的订单串（`kpay1`）经 `RequestPayment` 交给系统，系统只把它交给默认付款应用。演示商户是聊天示例的服务器 phone-chatsrv：第一次起来时生成自己的签名密钥（`/var/lib/phone-chatsrv/merchant.key`，不在镜像里），每次下单前把公钥登记到支付示例数据目录里的 `merchants.json`，支付示例只付登记过的商户的订单；聊天示例的「小店」向它下单、付款。开发机上的自测走过一遍，要看的：手机上以 root 跑的 phone-chatsrv 写进支付示例数据目录的登记文件，沙箱里（独立 uid、Landlock）的支付示例读得到；付了、取消了的结果都回到聊天示例。

- 准备：合并这一项以后构建的整机镜像（主菜单里有「聊天示例」和「支付示例」）；连着 USB 控制台（[39](39-oneplus-6t.md) §7）。
- 跑（回到待机界面，亮屏、不锁）：
  1. 打开聊天示例，左软键「选项」›「小店（商户演示）」。在「拿铁」上按 OK。
  2. 支付示例的「付款请求」出来后看内容；「设备可信」出来以后按 OK，系统的确认框里输支付密码（没改过的是 `123456`）。
  3. 回到聊天示例的小店以后，在「拿铁」上再按 OK；付款请求出来后按返回键。
  4. 取日志和文件：`journalctl -u phone-chatsrv -b | grep 'order '`；`ls -l /var/lib/phone-chatsrv/merchant.key /var/lib/phone/apps/com.example.pay/merchants.json`。
- 应该：第 2 步的付款请求写「「聊天示例」请求付款」「向「晨光咖啡」付款 ¥18.00」「拿铁」「订单号：CAFE…」「商户 M10086 签名的订单」；付完回到聊天示例的小店，最后一行「✓ 已付款 · 订单 CAFE…」，订单号和付款请求里的一样。第 3 步：回到小店，最后一行「未付款：你取消了订单 CAFE…」（另一个订单号）。第 4 步：两行 `order CAFE… for com.example.chat: 拿铁, 1800 cents`；`merchant.key` 只有 root 读写（`-rw-------`），`merchants.json` 是 `-rw-r--r--`。付款请求没出来、提示「不认识的商户 M10086」，就是支付示例读不到登记文件：记下 `ls -ld /var/lib/phone/apps/com.example.pay` 和 `journalctl -u phone-display -b | grep com.example.pay`。
- 记到：本节（日期、镜像、每一步看到的，付款请求拍一张）；[12](12-super-app-capabilities.md) §4「商户订单支付」那一行的「**未上真机**」换成结果；中文和英文一起改。
- 不要：用真的钱包、真的商户；把 `merchant.key` 拷出手机。

### 14.93 家长远程管理：家长的账号满了，「允许」留着配对码（2026-12-13；单元测试 ✓；**未上真机**）

[19](19-core-apps.md) §1.2「家长的账号满了」：家长的账号已经管满了手机时手机按「允许」，账号服务器回 409 带 `full`，认领和配对码都留着；手机说「<邮箱> 的账号不能再管更多手机了；等对方解除关联一台后再允许」，家长解除关联一台以后再「允许」就关联上。要看的：真的账号服务器和手机一起这样走（单元测试用的是模拟的服务器）。

- 准备：两台装着合并这一项以后构建的镜像的手机（未成年人模式开着，产品的账号服务器是内测的那台，§14.16 最后一条）；内测的账号服务器先换上账号满了时留着配对、家长网页上写明账号满了的 kario-accountsrv（内部仓库，2026-12-13 合并，要重新部署）；能收验证码的邮箱 A，A 的账号上已经关联了 9 台手机（或者用一个已经有 9 台的测试账号）；一台电脑上的浏览器打开家长网页（`<账号服务器>/family/`），第二台手机经 USB 连着这台电脑（开发者模式，信任这台电脑）。
- 跑：
  1. 浏览器上以 A 登录：家长网页上列着 A 的 9 台手机。
  2. 两台手机都：设置 › 健康使用手机 › 未成年人模式 › 家长远程管理 › 关联家长的账号（家长 PIN 码）。浏览器上以 A 先后输入两台的配对码。两台都显示 A 的邮箱。
  3. 第一台按「允许」：它关联上。
  4. 第二台按「允许」。电脑：`kario device syslog | grep 'family: confirm'`。浏览器上刷新家长网页，点开第二台。
  5. 家长网页上解除关联 A 的一台手机，刷新家长网页；然后在第二台的配对码的 10 分钟里，第二台再按「允许」。
- 应该：第 3 步第一台的设置里写「由 <A 的邮箱> 管理」。第 4 步第二台还显示配对码和 A 的邮箱，提示「<A 的邮箱> 的账号不能再管更多手机了；等对方解除关联一台后再允许」，**不是**「配对码过期了；重新关联会得到新的」，也不是「这期间 <A 的邮箱> 输入了配对码，请看清再回答」；日志有一行 `family: confirm: family: the server answered 409 the parent's account manages 10 phones already; allow again once the parent removes one`；家长网页上仍列着第二台，它下面是一行红字「手机在 <第 4 步的时刻> 按了「允许」，但你的账号不能再管更多手机了。解除关联一台后，手机就能再允许。」，点开它，状态行也是这句红字。第 5 步解除关联以后刷新的家长网页上，那行红字不见了，第二台写「等手机允许」；第二台再按「允许」后关联上（设置里写「由 <A 的邮箱> 管理」），家长网页上 A 有 10 台手机。
- 记到：本节（日期、镜像、每一步看到的、第 4 步的提示和日志那一行，家长网页上那行红字拍一张）；[19](19-core-apps.md) §1.2「家长的账号满了」的「**未上真机**」换成结果；中文和英文一起改。家长注销账号的那一种（服务器删掉账号以后、撤回认领以前按下的「允许」）手动做不出来，由单元测试管，不用试。
- 不要：拿真的孩子的手机做；为了凑够 9 台去关联别人的手机。

### 14.94 即时通讯应用的服务器：内测镜像告诉手机它的地址（2026-12-13；构建机上测过；**未上真机**）

[11](11-platform-architecture.md) §15：产品层的 `services.env` 写了 `PHONE_MESSAGING_SERVER`，Shell 把它交给即时通讯应用，配方留下 `services/messaging` 标记，应用自己的替身服务器凭这个标记不启动。内测镜像的 `services.env` 由内部仓库的部署工具生成：即时通讯服务器在云上开着时，它写一行 `PHONE_MESSAGING_SERVER=https://<服务器的域名>`，不带证书（服务器用公共的根证书）。要看的：这一行真的进了内测镜像，替身服务器没起，应用连上云上的服务器收发消息。生成那一行只在构建机上对着模拟的集群测过。

- 准备：即时通讯服务器先部署上云（内部仓库的部署步骤，日间协调做），再重新生成内测镜像的 `services.env`、构建 6T 的内测镜像、刷入（§14.16）；即时通讯服务器的两个邀请码（一个给这台手机，一个给另一台手机或电脑上的客户端）；连着 USB 控制台（[39](39-oneplus-6t.md) §7）。
- 跑（回到待机界面，亮屏、不锁）：
  1. 控制台：`grep PHONE_MESSAGING_SERVER /usr/share/phone/services.env; ls -l /usr/share/phone/services/messaging; systemctl list-units --all --type=service | grep -i chatsrv`。
  2. 打开即时通讯应用，用第一个邀请码登录；另一台用第二个邀请码登录。这台手机给另一台发一条文字，另一台回一条。
  3. 取日志：`journalctl -u phone-display -b --since=-5min`（显示服务里这个应用的行）。
- 应该：第 1 步有一行 `PHONE_MESSAGING_SERVER=https://…`，域名是部署时给的那个（比如 `chat.kario.cloud`）；`services/messaging` 在；`phone-chatsrv`（聊天示例的服务器，不看这个标记）照常 active，应用自己的替身服务器（产品层装了它的话）是 inactive（`ConditionPathExists` 没满足），不是 active 也不是 failed。第 2 步两边都登录上，两条消息都在几秒内到达；第 3 步的日志里没有连不上服务器、证书不可信的行。
- 记到：本节（日期、镜像、第 1 步的输出、第 2 步看到的、第 3 步出错的行）；中文和英文一起改。连不上的，把第 3 步那几分钟的日志整段附上，服务器那边的日志由部署的人对着时间取。
- 不要：把邀请码、账号、密码写进记录；手动启动替身服务器来试。

### 14.95 即时通讯应用：摘要读不出来以后，等着发的消息照样发；断了的照片上传在网络回来、打开会话时接着传（2026-12-13，同日加了第 9 步：重建后马上被杀；单元测试 ✓；**未上真机**）

即时通讯应用在会话的消息文件里记下哪条消息在等着发、哪条服务器已经有了：摘要（`chats.json`）读不出来、从消息文件重建时，等着的消息回到发件箱，按原来的顺序发出，服务器已经有的不再发。重建好的摘要在应用往下走以前就写下（和每次保存一样：临时文件、同步、改名），读不出来的那份另存一份为 `chats.json.damaged`，它自己在重建好的那份换掉它以前一直留在原处；重建也记回本机发出的消息的客户端编号，服务器再送来这些消息时不多出一条。以前要等下一次保存才写：重建以后、保存以前被杀或断电，下次启动找不到摘要，当成新装，放回示例会话、删掉所有消息文件。照片和语音的上传断了以后，手机重新联网（`net.state` 不再是离线）、收到推送、打开它的会话时接着传，不靠定时器。单元测试对着应用自己的替身服务器；要看的：真机上也这样走。收到推送那一种手动不好做，由单元测试管。重建和下一次保存之间那一下手上卡不准：单元测试正好在那里杀掉应用，第 9 步在列表一出来时杀。已知、不算失败的：摘要被删掉时是新的空存储，不重建；重建以后，正在传的照片不接着传（上传的状态只在摘要里），那条照片消息留在会话里、不发。

- 准备：
  - 合并这一项以后构建、装着即时通讯应用的整机镜像（§14.1）；手机连着 Wi-Fi（关上飞行模式以后要回到有网络）；蓝牙键盘（§14.11）；USB 控制台（[39](39-oneplus-6t.md) §7）。
  - 即时通讯应用的 id、程序和数据目录：控制台上 `grep -l '<主菜单上它的名字>' /usr/share/phone/apps/*/manifest.json` 找到它的清单，`grep -e '"id"' -e '"exec"' <那个清单>` 打出 id 和程序名；`ls /var/lib/phone/apps` 里那个 id 的目录就是它的数据目录。控制台上先设 `ID=<id>; P=<程序名>; D=/var/lib/phone/apps/$ID`：下面 `kill $(pidof $P)` 结束应用，它的日志在 `/run/phone/$ID.log`。
  - 应用的替身服务器：按即时通讯应用自己的测试步骤（它的 README）为手机（arm64）编好；控制台 `mkdir -p /var/lib/kario-test`，电脑上 `scp <编好的替身> root@172.16.42.1:/var/lib/kario-test/standin`。它和聊天示例的服务器用同一个推送网关：控制台 `tr '\0' ' ' < /proc/$(pidof phone-chatsrv)/cmdline; echo`，把 `--gateway`、`--gateway-cert` 后面的值设成 `G=<网关>; GC=<证书>`。
- 跑（回到待机界面，亮屏、不锁）：
  1. 照片的上传。控制台：起替身（没有账号；分片小、慢，一张照片要传好几秒），让应用连它：

```
nohup /var/lib/kario-test/standin --listen 127.0.0.1:8798 --gateway $G --gateway-cert $GC --part-size 16384 --part-delay 500ms >> /var/lib/kario-test/upload.log 2>&1 &
mkdir -p /run/systemd/system/phone-display.service.d
echo PHONE_MESSAGING_SERVER=http://127.0.0.1:8798 > /run/kario-test-services.env
printf '[Service]\nEnvironmentFile=/run/kario-test-services.env\n' > /run/systemd/system/phone-display.service.d/zz-test.conf
systemctl daemon-reload && systemctl restart phone-display
```

   §14.1 的 drop-in，排在产品层的 `services.env` 后面、盖过它，重启手机就没了；phone-chatsrv 和镜像里原来给应用的服务器都不动。
  2. 打开即时通讯应用和「张三」，`p`（发送图片），选一张照片，等它传完。再发一张，传着时控制台 `pkill -f /var/lib/kario-test/standin`。
  3. 照第 1 步的 `nohup` 那一行重新起替身。**不**按 `s`（重新发送）：等一分钟；打开飞行模式，等十秒；关上飞行模式。
  4. 再发一张，照第 2 步在传着时停掉替身，等到「未发送：没有网络连接」，照第 3 步起替身，等一分钟；然后按返回回到列表，再打开「张三」。
  5. 摘要重建。控制台：换成有账号的替身，`pkill -f /var/lib/kario-test/standin`，`nohup /var/lib/kario-test/standin --listen 127.0.0.1:8798 --gateway $G --gateway-cert $GC --invite abcd-efgh-ijkl > /var/lib/kario-test/chatsrv.log 2>&1 &`，`kill $(pidof $P)`，打开应用。登录页上「用邀请码注册新账号」：邀请码 `abcd-efgh-ijkl`，账号名 `carol`，名字 `Carol`，密码 `password1`，「注册」。
  6. 控制台记下 `grep -c 'carol sent lisi a text' /var/lib/kario-test/chatsrv.log` 和 `grep -c 'again: kept once' /var/lib/kario-test/chatsrv.log`。在「李四」的会话里发 `out 1`、`out 2`。
  7. 控制台 `kill -STOP $(pgrep -f /var/lib/kario-test/standin)`；给李四发 `out 3`，等气泡写「正在发送」；`kill $(pidof $P)`；`truncate -s 10 $D/chat/chats.json`（摘要读不出来了）；`kill -CONT $(pgrep -f /var/lib/kario-test/standin)`。
  8. 打开应用，再打开「李四」。控制台 `ls $D/chat/chats.json.damaged`，再数一次第 6 步的两个 `grep -c`。
  9. 重建后马上被杀。等第 8 步 `out 3` 的「正在发送」消失，控制台：`kill $(pidof $P)`；`truncate -s 10 $D/chat/chats.json`；打开应用，列表一出来就 `kill -9 $(pidof $P)`；`dd if=$D/chat/chats.json bs=12 count=1 2>/dev/null; echo`；`grep -c "read again from the chats' logs" /run/phone/$ID.log`。再打开应用和「李四」；再数一次这个 `grep -c`，还有第 6 步的两个 `grep -c`。
  10. 完了：`pkill -f /var/lib/kario-test/standin`；`rm /run/systemd/system/phone-display.service.d/zz-test.conf /run/kario-test-services.env && systemctl daemon-reload && systemctl restart phone-display`，应用回到原来的服务器。
- 应该：第 2 步气泡上「正在发送 N%，共 M KB」往上走，第一张传完；第二张 40 秒左右变成「未发送：没有网络连接」。第 3 步等的那一分钟里和开着飞行模式时气泡不变（应用不自己去试）；关上飞行模式、连回 Wi-Fi 以后 10 秒左右自己又传起来（新起的替身没有它的分片，从 0% 起）并传完。第 4 步那一分钟里气泡也不变；回到列表、再打开「张三」以后几秒内自己传起来并传完。第 5 步转一会儿以后是会话列表，列表的菜单里有「退出登录（carol）」。第 6 步 `out 1`、`out 2` 的「正在发送」几秒内消失（服务器有了）。第 8 步：列表上每个会话都在（未读数、置顶、草稿不在消息文件里，没了）；`chats.json.damaged` 在（旧的摘要）；李四的会话里 `out 1`、`out 2`、`out 3` 各一条，`out 3` 的「正在发送」10 秒左右消失；`carol sent lisi a text` 比第 6 步多 3 行；`again: kept once` 至多多 1 行，那是 `out 3`（停住的替身 `kill -CONT` 以后才读到应用结束前发出的那次请求，应用重建以后从发件箱再发，替身只留一份）。多出 2 行以上，就是服务器已经有的 `out 1`、`out 2` 又发了。第 9 步 `head` 打出 `{"version":1`（被杀以前，重建好的摘要已经写下了）；再打开以后 `read again from the chats' logs` 的行数和被杀以后一样（摘要读得出来，没有再重建）；列表上每个会话都在，不是刚装好时的示例会话；李四的会话里 `out 1`、`out 2`、`out 3` 还是各一条（服务器再送来它们时不多出一条）；第 6 步的两个 `grep -c` 和第 8 步的一样（没有等着发的，什么也不发）。
- 记到：本节（日期、镜像、每一步看到的、第 3 步关上飞行模式以后和第 4 步打开会话以后各用了几秒、第 6 步和第 8 步的两个 `grep -c`、第 9 步 `head` 打出的和那几个 `grep -c`、`grep upload /run/phone/$ID.log` 打出的行）；即时通讯应用自己的测试步骤（它的 README）里相应的「**未上真机**」换成结果；中文和英文一起改。
- 不要：贴聊天的文字、`chats.json` 和消息文件的内容；在有真的聊天的手机上做（第 7、9 步弄坏摘要，未读数、置顶和草稿就没了）。

### 14.96 即时通讯应用的私密聊天：两台 6T 之间端到端、只存在手机上（2026-12-13；宿主机测试 ✓；**未上真机**）

即时通讯应用登录有账号的服务器时，可以和另一个账号的一台设备发起私密聊天，只有文字：Olm 端到端加密，只存在这台手机上应用数据目录的 `secret/` 里（数据密钥只以 `keystore.seal` 封着存，[22](22-developer-api.md) §4.1），聊天页和请求页是整页的安全画面（[22](22-developer-api.md) §3、本文 §14.76），推送的数据封给手机的推送密钥（[21](21-push.md) §4.1），通知只写应用的名字和固定的字。宿主机测试里两个应用对着替身服务器，测试扮演两边的 Shell；要看的：两台真手机经云端的推送网关这样走。

- 准备：
  - 两台 6T，A 和 B，都是整机（§14.1），刷着合并这一项以后构建、装着即时通讯应用、用云端推送网关的内测镜像：`grep PUSH_GATEWAY /usr/share/phone/services.env` 打出 `PHONE_PUSH_GATEWAY` 和 `PHONE_PUSH_GATEWAY_CERT` 两行（用手机自己模拟的网关时，一个替身推不到两台）。两台和电脑连同一个 Wi-Fi，各有 USB 控制台（[39](39-oneplus-6t.md) §7）；`ssh root@172.16.42.1` 连到插着线的那台，一次插一台就够。
  - 一个有账号、经云端推送网关推送的即时通讯服务器：这里用应用的替身服务器，在电脑上跑，带两个邀请码，不用 §14.94 云上的服务器。替身按即时通讯应用自己的测试步骤（它的 README）在电脑上编好，下面叫 `./standin`。
  - 每台手机上即时通讯应用的 id、程序和数据目录：控制台上 `grep -l '<主菜单上它的名字>' /usr/share/phone/apps/*/manifest.json` 找到它的清单，`grep -e '"id"' -e '"exec"' <那个清单>` 打出 id 和程序名；每台的控制台上先设 `ID=<id>; P=<程序名>; D=/var/lib/phone/apps/$ID`。
- 跑：
  1. 电脑上（A 插着线）：照手机的推送网关起替身：

```
GW=$(ssh root@172.16.42.1 '. /usr/share/phone/services.env; echo $PHONE_PUSH_GATEWAY')
scp root@172.16.42.1:$(ssh root@172.16.42.1 '. /usr/share/phone/services.env; echo $PHONE_PUSH_GATEWAY_CERT') pushgw.pem
./standin --listen 0.0.0.0:8792 --gateway $GW --gateway-cert pushgw.pem --invite abcd-efgh-ijkl --invite mnop-qrst-uvwx > chatsrv.log 2>&1 &
```

  2. 两台手机上各做一次（插着线的那台的控制台；第一行换成电脑的 Wi-Fi 地址），让应用连电脑上的替身（§14.1 的 drop-in，重启手机就没了）：

```
C=192.168.1.20
mkdir -p /run/systemd/system/phone-display.service.d
echo PHONE_MESSAGING_SERVER=http://$C:8792 > /run/kario-test-services.env
printf '[Service]\nEnvironmentFile=/run/kario-test-services.env\n' > /run/systemd/system/phone-display.service.d/zz-test.conf
systemctl daemon-reload && systemctl restart phone-display
```

  3. A 上打开即时通讯应用，「用邀请码注册新账号」：邀请码 `abcd-efgh-ijkl`，账号名 `carol`，密码 `password1`；B 上邀请码 `mnop-qrst-uvwx`，账号名 `zhangsan`，密码 `password1`。
  4. A 上打开「张三」，菜单里「发起私密聊天」；看「与「张三」的私密聊天」那一页写的，按「发起私密聊天」；再回到列表，看张三那一行。
  5. B（插上线）：等通知，打开它，看请求页；电脑上 `ssh root@172.16.42.1 phone-dev screenshot > b-request.png`。
  6. B 上按 OK（接受）；看 B 和 A 的聊天页、A 的通知。
  7. B 熄屏（电源键）。A 上发 `pear 1` 到 `pear 10`。按亮 B，看通知，打开它；看 A 上每条的状态。
  8. 反过来：A 熄屏，B 上发 `plum 1` 到 `plum 10`；看 A 的通知和会话。
  9. B 上再发 `plum 11`；A 上在它的通知下「回复」，打 `x`，发送。
  10. A（插上线）：一条消息的菜单；列表的「搜索聊天记录」搜 `pear`；看列表各行；聊天页开着时电脑上 `ssh root@172.16.42.1 phone-dev screenshot > a-chat.png`；看任务切换里这个应用那一行。
  11. 两台的控制台各：`ls -l $D/secret/`；`grep -rl -e pear -e plum $D/`。
  12. A 上聊天页的菜单「结束私密聊天」，确认；看 B。
  13. 系统清掉密钥：A 照第 4 步再发起，B 照第 6 步接受。B 上 `kill $(pidof $P)`，然后改「设置 › 更多设置 › 解锁设备」（解锁着就重新上锁）。6T 的 bootloader 解锁着，2026-12-07 以后的镜像上这一项是「已解锁」、锁不回去（§14.74）：改不了就照实记下，跳到第 14 步。改得了：打开 B 上的应用，以 `zhangsan`、`password1` 登录，控制台 `ls $D/secret`；看 A。
  14. 两台都不重启（`/run` 每次开机清空），各取日志（[39](39-oneplus-6t.md) §7）：电脑上 `ssh root@172.16.42.1 'cat /run/phone/<id>.log' > secret-A.log`、`ssh root@172.16.42.1 phone-dev bugreport > bugreport-A.zip`（B 的是 `-B`）。
  15. 完了：电脑上停掉替身；两台各 `rm /run/systemd/system/phone-display.service.d/zz-test.conf /run/kario-test-services.env && systemctl daemon-reload && systemctl restart phone-display`。
- 应该：第 4 步那一页写私密聊天在这台手机和「张三」的一台设备之间端到端加密、只存在这台手机上；按下以后转一会儿，是聊天页，写「等对方接受」，没有输入框；列表上那一行是「密」、张三、「等对方接受」。第 5 步几秒内来通知，标题是应用的名字，文字是「私密聊天请求」，不写谁；请求页写「「carol」请求和这台手机私密聊天。」，「接受」在 OK 上，「拒绝」在右软键上；电脑上打出 `masked: the screen shows a secure page`，b-request.png 里只有状态栏。第 6 步 B 上出输入框，写着「私密聊天：端到端加密，只在这台手机上」；几秒内 A 上也一样，A 收到这个会话的一个通知（先「私密聊天已开始」，再由「新消息」换掉）。第 7 步 B 的屏幕和别的通知来时一样亮或不亮；只有一个通知，「<应用名> · 新消息」，没有名字、没有内容；打开后十条按顺序都在；A 上每条几秒内变成「已读」。第 8 步 A 的通知也只写「<应用名> · 新消息」，十条按顺序到。第 9 步通知变成「私密聊天请在<应用名>里回复」，B 上什么也没来。第 10 步菜单只有「复制」和「删除」，没有「转发」；搜 `pear` 找不到；列表各行没有 `pear`、`plum`；a-chat.png 只有状态栏（电脑上同样打出 `masked: …`）；任务切换那一行不写「与「张三」的私密聊天」。第 11 步 `secret/` 里是 `key.json`、`state` 和一个 `.log`，都是 `-rw-------`；`grep -rl` 什么也不打。第 12 步 A 上「已结束」，没有输入框；B 上几秒内来通知「私密聊天已结束」，聊天页和那一行都写「已结束」。第 13 步（改得了时）B 上是登录页；登录后列表写「系统清除了私密聊天的密钥：私密聊天已结束，并已从这台手机上删除。」，没有「密」的那一行，`ls` 找不到 `secret`；A 上几秒内来「私密聊天已结束」，那一行写「已结束：对方设备已退出登录」。
- 记到：本节（日期、镜像、两张截图、两份日志和问题报告、`chatsrv.log`、每一步和上面不一样的地方、第 13 步做没做成）；即时通讯应用自己的测试步骤（它的 README）里相应的「**未上真机**」换成结果；中文和英文一起改。
- 不要：把 `secret/` 下的文件拷出手机或贴出来；用真的账号、真的人的聊天做。截图里要是露出了聊天的字，那就是这一项的结果：图只交给机主。

### 14.97 西班牙语的软键整个显示，不被截断（2026-12-13；宿主机测试 ✓；**未上真机**）

[40](40-testing.md) §7「软键放得下」：phone-paint 的测试在 240 逻辑像素宽的屏上量每个软键标签，西班牙语里被截的 17 个改短了（比如电话的「Devolver la llamada」改成「Llamar」，闹钟的「Guardar (diaria)」改成「Fijar (diaria)」）。6T 的屏也是 240 逻辑像素宽（1080 像素，缩放 4.5），和 2.8 寸的 SKU 一样窄。要看的：真机的字体量出来和测试的一样，改短的标签整个显示，意思看得懂。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16）；设置里的粗体文字、大字号都关着；通话记录里至少有一个通话（先打一个电话）。
- 跑：
  1. 设置 › 语言（Idioma）选 Español，回到待机界面，拍一张屏幕底下的三个软键。
  2. 电话（Teléfono）：什么号码都不输，按绿色的拨号键，焦点落到最近的一个通话上；拍软键。
  3. 闹钟（Reloj）：新建闹钟（Nueva alarma），焦点先后移到两个保存按钮上，各拍一张软键。
  4. 设置（Configuración）› 个人热点（Punto de acceso personal）：焦点移到「Seguridad」或「Banda」那一行（有的话）；拍软键。
  5. 试完把语言换回原来的。
- 应该：第 1 步左键「Opciones」；第 2 步中键「Llamar」；第 3 步「Fijar (una vez)」和「Fijar (diaria)」；第 4 步「Siguiente」。每个软键都整个显示，结尾**没有**「…」，也不和旁边的键挤在一起；意思对得上（「Llamar」回拨这个号码，「Fijar」把闹钟定下来，「Siguiente」换下一个选项）。觉得哪个词别扭的，写下来并附上更好的说法。
- 记到：本节（日期、镜像、每一步的照片，哪个键有「…」）；[40](40-testing.md) §7「软键放得下」的「**未上真机**」换成结果；中文和英文一起改。真机上被截、测试却说放得下的，写下是哪个键、哪种语言：说明真机的字体和 CI 的不一样。
- 不要：开着大字号或粗体文字试（那两种还没检查，会截，是已知的）；为这一项改别的设置。

### 14.98 即时通讯应用的私密聊天：数据密钥坏了就结束（2026-12-13；宿主机测试 ✓；**未上真机**）

即时通讯应用把私密聊天的 32 字节数据密钥只以 `keystore.seal` 封着存在 `secret/key.json` 里（用途 `secret-key`，[22](22-developer-api.md) §4.1）。打不开时分两种：钥匙没了（`ErrSealGone`：「设置 › 更多设置 › 解锁设备」清掉了应用的密钥，本文 §14.96 第 13 步），列表写「系统清除了私密聊天的密钥：…」；值坏了（`ErrSealInvalid`），列表写「<应用名>读不出私密聊天：…」。两种都删掉 `secret/`，私密聊天在服务器上也结束，对方收到「私密聊天已结束」；别的原因打不开（比如钥匙服务一时不在）就留着 `secret/` 等下次启动。没有 `keystore.seal` 的系统上封给推送密钥的数据密钥，到有它的系统上第一次启动时搬过去（两次写，断电不丢）；每个镜像都有 `keystore.seal`，这一段只在宿主机测试里测。宿主机测试里两个应用对着替身服务器，测试扮演两边的 Shell 和钥匙服务；要看的：真机上值坏了的那一种。

- 准备：
  - §14.96 的两台 6T、电脑上的替身和两个测试账号：§14.96 第 1 到 3 步做过，两台都没重启过（重启了就照它的第 2 步再做一次），每台的控制台上照 §14.96 设好 `ID`、`P`、`D`；B 连着 USB 控制台（[39](39-oneplus-6t.md) §7）。
  - A 和 B 之间开着一个私密聊天，A 发起、B 接受：没有的话（§14.96 第 12 步结束了它），A 照 §14.96 第 4 步发起，B 照第 6 步接受。
- 跑：
  1. B 上 `kill $(pidof $P)`（应用开着的话）。B 的控制台，改掉 `key.json` 里 `sealed` 的两个字符：

```
f=$D/secret/key.json
cat $f; echo
sed -i -E 's/("sealed":"k1\.[^"]{50})[^"]{2}/\1__/' $f
cat $f; echo
```

   两次 `cat` 要是一样（那两个字符原来就是 `__`），把 `sed` 里的 `__` 换成 `--` 再做一次。
  2. 打开 B 上的应用，看列表。B 的控制台：`ls $D/secret`；`grep 'secret chats' /run/phone/$ID.log`。
  3. 看 A：通知、列表上那一行、这个私密聊天的聊天页。
- 应该：第 1 步两次 `cat` 只差 `k1.` 后面第 51、52 个字符（现在是 `__`）。第 2 步 B 不用重新登录；列表写「<应用名>读不出私密聊天：私密聊天已结束，并已从这台手机上删除。」（显示到应用结束为止），没有「密」的那一行；`ls` 找不到 `secret`；日志里有一行 `secret chats: their key does not open (keystore.unseal: not sealed by this app for this purpose, or changed): ended`。第 3 步 A 几秒内来通知「私密聊天已结束」，聊天页和那一行都写「已结束」。
- 记到：本节（日期、镜像、两台看到的、B 的那行日志）；即时通讯应用自己的测试步骤（它的 README）里相应的「**未上真机**」换成结果；中文和英文一起改。
- 不要：把 `key.json` 的内容（两次 `cat` 打出的）和 `secret/` 下的别的文件拷出手机或贴出来；用真的账号、真的人的聊天做。

### 14.99 即时通讯应用的私密聊天：两台 6T 核对安全码（2026-12-13；宿主机测试 ✓；**未上真机**）

即时通讯应用的私密聊天可以核对安全码：聊天菜单里的「核对安全码」让两台手机各显示三组四位数字，两个人放在一起或打电话比对，两边都选「一致」后聊天标题后面出现 ✓；「私密聊天信息」里还有两台手机都一样的 60 位「密钥指纹」。比对不一致或者对方密钥核对不通过，两边都会提醒，建议结束这个聊天。核对的每一步是这个私密聊天里的一条消息。宿主机测试里两个应用对着替身服务器核对，还有测试扮演的中间人；要看的：两台真手机上这样走。

- 准备：§14.96 的两台 6T、电脑上的替身和两个测试账号：§14.96 第 1 到 3 步做过，两台都没重启过（重启了就照它的第 2 步再做一次），每台的控制台上照 §14.96 设好 `ID`、`P`、`D`；A 和 B 之间开着一个私密聊天（没有的话，A 照 §14.96 第 4 步发起，B 照第 6 步接受）；两个人坐在一起。
- 跑：
  1. B 开着这个私密聊天的聊天页。A 在聊天菜单里选「核对安全码」；看两台。两台都显示数字时，插着 A：电脑上 `ssh root@172.16.42.1 phone-dev screenshot > a-verify.png`。
  2. A 按 OK（「一致」），看两台；再在 B 上按 OK，看两台。然后都按返回回到聊天页，看标题；菜单里的「私密聊天信息」。
  3. 两台的「私密聊天信息」里的「密钥指纹」：两个人念出来比对。
  4. 不一致：两台都回到聊天页；B 在菜单里选「核对安全码」，看 A。两台都显示数字时，A 按 OK，B 按右软键（「不一致」）；看两台的核对页和它的菜单（这次不要选「结束私密聊天」）。然后 A 按返回，看聊天页和它的「私密聊天信息」。
  5. A 回到聊天页，在菜单里再选「核对安全码」；两台都显示数字时，两边都按 OK。
  6. 取消：A 按返回回到聊天页，在菜单里再选「核对安全码」；B 显示数字时，在 B 上按返回。
  7. B 再按返回回到聊天列表；A 在核对页选「重新核对」，停在那一页。B 打开这个聊天，看消息下面；在「核对安全码」按钮上按 OK。然后两边都不按，等 10 分钟。
  8. 记下这些核对让每台手机来了几次通知。
  9. 每台手机的 USB 控制台里：`grep verification /run/phone/$ID.log`，把输出存成 verify-A.txt、verify-B.txt。
- 应该：第 1 步 A 显示「正在和「…」的手机交换密钥……请在两台手机上都开着这一页。」和转圈；几秒内 B 自己打开同一页。然后两台都问「「…」的手机上显示的安全码和这里一样吗？」，下面三组四位数字，两台完全一样；OK 是「一致」，右软键是「不一致」；电脑上打出 `masked: the screen shows a secure page`，a-verify.png 里只有状态栏。第 2 步 A 按了以后显示「等「…」确认……」，两边都还没有 ✓；B 按了以后几秒内两边都显示「已核对：这个私密聊天确实是和「…」的手机之间的，中间没有别人。」；聊天页标题后面有 ✓；「私密聊天信息」写「已核对：」和今天的日期。第 3 步四行、每行三组五位数字，两台的 60 位一样。第 4 步 A 的核对页自己打开；两边的核对页都显示「安全码不一致：可能有人在中间截获了这个私密聊天。建议结束它，等你们在一起时再重新发起。」，菜单里有「结束私密聊天」和「重新核对」；A 的聊天页标题后面没有 ✓ 了，聊天页和「私密聊天信息」也显示这条提醒。第 5 步 B 还开着的核对页换成新的数字；然后和第 2 步一样「已核对」，✓ 回来，提醒没了。第 6 步 B 的核对页又换成新的数字；B 按返回以后，A 的核对页显示「核对已取消：没有核对成功。」和「重新核对」，B 回到聊天页，上面没有核对的提醒；两边的 ✓ 都还在。第 7 步 B 的聊天页消息下面有「「carol」请你核对安全码。」和「核对安全码」按钮，按 OK 以后显示和 A 一样的数字；10 分钟后两边都显示「核对超时：没有核对成功。」，✓ 还在。第 8 步每一步到对方手机时都来一次「<应用名> · 新消息」，没有内容（成功的一次，每台四次）：这个数目是给机主定核对的消息要不要不来通知用的。第 9 步每台按顺序有五行结果 `… verification <编号>: <结果> (said by the other side: …)`，结果是 `verified`、`mismatch`、`verified`、`user`、`timeout`。
- 记到：本节（日期、镜像、截图、两份日志、每台的通知次数、每一步和上面不一样的地方）；即时通讯应用自己的测试步骤（它的 README）里相应的「**未上真机**」换成结果；中文和英文一起改。
- 不要：把安全码或密钥指纹发到任何聊天里；用真的账号、真的人的聊天做。

### 14.100 Shell 交给 audiod 的放歌、打开、免提按先后到；audiod 重启前要的流的请求不碰新的流（2026-12-13；单元测试 ✓；**未上真机**）

[20](20-audio.md) §4.1：应用的 `audio.play`、自带音频流和录音的打开、`audio.route`（拨号界面的免提；最后一通电话结束时 Shell 改回听筒）现在和流的暂停、继续、停止排在同一条队列里，一个接一个交给 audiod；录音的打开还在排队时应用退到了后台，audiod 打开后 Shell 马上停掉它；audiod 崩溃前要的关于流的请求不再发给重启后的 audiod。6T 上 audiod 几微秒就答，下面几步多半看不出以前的毛病，主要是确认没有改坏；第 4 步是真的重启 audiod。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16）；音乐库里至少三首歌（没有就用演示曲目）；第二部手机能打过来；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）。
- 跑：
  1. 音乐：放第一首，在「正在播放」页很快地连按两下「下一首」（或 USB 键盘的 F12 两下）。
  2. 电话：第二部手机打过来，接通；在通话界面很快地按两下「免提」；再按一下「免提」，马上按 F4 挂断；第二部手机再打一次，接通，再挂断。
  3. 聊天示例：打开一个聊天，Tab 到输入框，打 `r` 开始录音（第一次问麦克风时选允许，再来一次），一看到「录音中」就按 F4 回到待机界面。
  4. 音乐放着，在电脑上 `systemctl kill -s SEGV phone-audiod`，紧接着在「正在播放」页按「暂停」；等 `systemctl status phone-audiod` 又是 active，让第二部手机打过来，响十秒再挂。
  5. 每一步之后：`journalctl -u phone-display --no-pager | grep -e 'left the foreground: recording' -e 'audiod restarted' -e 'call audio:'`。
- 应该：第 1 步放的是第三首，「正在播放」页写的也是第三首，没有跳回第二首；第 2 步按两下以后声音回到听筒（日志最后是 `call audio: earpiece`），第二通电话从听筒开始；第 3 步回到待机界面后状态栏没有「● 麦克风」，再打开聊天示例也没有在录，日志里可能有一行 `com.example.chat left the foreground: recording … stopped`；第 4 步音乐停了（audiod 重启，流都没了），按「暂停」可能提示「no stream …: audiod restarted」或「no such stream for this app」，之后来电铃声一直响到挂断，没有半路停。
- 记到：本节（日期、镜像、每一步和上面不一样的地方、第 5 步的日志）；[20](20-audio.md) §4.1 这一段后面写上真机的结果；中文和英文一起改。
- 不要：拿别人的电话试免提；闹钟正响着时杀 audiod。

### 14.101 领证书时 SM2 设备密钥也要证明：工厂模式里在 SM2 链上做设备认证（2026-12-13；宿主机测试 ✓；**未上真机**）

[22](22-developer-api.md) §11：以前领证书只证明了 Ed25519 设备密钥，SM2 根照申请里写的 SM2 公钥签，申请的设备号是不是它那把公钥的也没人核对。现在 `factory.Provision`（`phone-factory-test --provision` 走的就是它）让手机经测试程序在两条链上各做一次设备认证（`POST /v1/keystore/attest`，第二次带 `"alg": "sm2"`），两次都核对过、设备号是它的 Ed25519 公钥的，才签发。宿主机测试里没领证书的密钥服务用开发用的 SM2 证书做 SM2 链上的认证；要看的：6T 的测试程序和密钥服务在工厂模式里也这样答，领证书照样成功。2026-12-15 起两次认证签的都是写着两把设备公钥的 `keystore.ProvisionMsg`，对着申请核对：用那以后构建的镜像，同一次领证书也就查了 6T 的密钥服务这样签。

- 准备：和 §14.24 一样（合并这一项以后构建、刷好的整机镜像，连着 USB 控制台），手机没领过证书（§14.24 第 1 步）。最好和 §14.24 一起做：它的第 5 步领证书就是这里的第 2 步，不用多领一次。
- 跑：
  1. 照 §14.24 第 3 步进工厂模式。
  2. 领证书，存下输出：

     ```
     ssh root@172.16.42.1 'phone-factory-test --unit unix:/run/phone/factory.sock --provision /tmp/test-ca; echo exit=$?' > ~/fajita-provision-sm2.txt 2>&1
     ```

  3. 手机关机以后普通开机，看证书：`ssh root@172.16.42.1 'ls -l /var/lib/phone/factory/; grep -c "^sm2:" /var/lib/phone/factory/root.pub'`。
- 应该：第 2 步打出 `provisioned PH-… under root …` 和 `exit=0`，手机写着已拿到证书、10 秒后关机；第 3 步有 `device.cert` 和 `device-sm2.cert`（2026-12-19 以后的镜像还有 `device-p256.cert`），`grep -c` 是 `1`。第 2 步要是 `exit=2`，输出里写着原因，比如 `this device has no SM2 certificate`（密钥服务没有开发用的 SM2 证书）、`the attestation is on the ed25519 chain, not the sm2 one`（测试程序不认 `alg`：镜像比这一项旧）、`a certificate request's device ID is not its Ed25519 key's`（密钥服务给的设备号不是它的公钥的）：原样记下来。
- 记到：本节（日期、镜像、第 2、3 步的输出）；[22](22-developer-api.md) §11 这一句后面写上真机的结果；中文和英文一起改。
- 不要：拿产品的 CA 领证书；删 `/var/lib/phone/factory/`（要再试，照 §14.24 第 5 步把它挪走）。

### 14.102 紧急号码在别的通话旁边照样拨出：已有两路、还在接通时（同安卓，机主 2026-12-13；单元测试 ✓、模拟的 ModemManager ✓、开发机自测 ✓；**未上真机**）

[04](04-ui-language-telephonyd.md)「方法」一行的 `dial` 和 ModemManager 一节的「通话」、[19](19-core-apps.md) §5.4：拨紧急号码时 telephonyd 先拒接在响的来电、挂断还在接通的那一路、已有两路时挂断保持着的那一路，再保持剩下接通的那一路、拨出紧急号码（同安卓的 `makeRoomForOutgoingEmergencyCall`）；ModemManager 上等要挂的几路都结束了才 `CreateCall`。电话应用在已有两路、还在接通时照样打开「新通话」页，写着只能拨打紧急号码。要看的：真的基带上挂断、保持、拨出按这个顺序走，紧急呼叫拨得出去；页面和提示在真机上也这样。

紧急号码在手机上不拨（§14.1）：会接到真的急救、报警中心。拨号的两步（第 3、4 步）只用运营商（或者 6T 连着的测试网络、综测仪）明确说可以拿来试紧急呼叫、telephonyd 又当它是紧急号码的测试号码，下面叫 T；没有这样的号码就只做不拨号的第 1、2 步，第 3、4 步记「没试：没有测试号码」。

- 准备：合并这一项以后构建的整机镜像（§14.1）；能用的卡；第二、三部手机当对方（B、C）；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）。另开一个 SSH：`journalctl -f -u ModemManager -u phone-telephonyd`。有 T 的话：`cat /run/phone/telephony/emergency-numbers` 里要有 T（没有就是 telephonyd 不当它是紧急号码，第 3、4 步不做）。
- 跑（回到待机界面，亮屏、不锁）：
  1. 已有两路，不拨号：打给 B，B 接听；返回键回到待机界面，拨 C，C 接听（B 保持）。返回键回到待机界面，打 `3`；再打 `1`，看「新通话」页；接着打完 `0086`，按通话键（10086 是普通号码，系统拒绝，什么也不拨出去）。
  2. 还在接通，不拨号：两路都挂断。打给 B，B 先不接；对方振铃时返回键回到待机界面，打 `1`，看「新通话」页；返回键回到通话，挂断。
  3. 有 T 时，已有两路：照第 1 步打通 B、C（B 保持、C 通话中）；返回键回到待机界面，打 `1`，在「新通话」页上打完 T，按通话键。记下按下以后到出现「紧急呼叫」、到接通各几秒。挂断 T 那一路；`h` 恢复 C，说两句，挂断。
  4. 有 T 时，还在接通：打给 B，B 不接；对方振铃时返回键回到待机界面，打 `1`、打完 T，按通话键。挂断 T 那一路。
- 应该：第 1 步打 `3` 只提示「已有两个通话：按通话键回到通话」，不开页面；打 `1` 打开「新通话」页，写着「已有两个通话，只能拨打紧急号码 · 返回键回到通话」；10086 按下以后提示「无法拨打：已有两个通话：按通话键回到通话」，回到通话界面，B、C 都还在，telephonyd 的日志里没有新的一路。第 2 步页面写「通话还在接通，只能拨打紧急号码 · 返回键回到通话」。第 3 步 B 那边几秒内断掉，电话说「和 B 的通话结束」（B 的号码或名字），C 那边被保持；通话界面是「紧急呼叫」和 T，下面「另一路：C，已保持」，T 接通。telephonyd 的日志按顺序是 `call cN: hanging up (held) for emergency call cM`、`call cN out: ended (hangup)`，然后才是 cM 的 `alerting`、`active`；挂断 T 以后 C 还保持着，`h` 恢复后两边说得上话。第 4 步 B 不再振铃，电话说「和 B 的通话结束」；日志是 `hanging up (alerting) for emergency call`（还没振铃时是 `(dialing)`），B 那一路 `ended` 以后才是 T 的那一路，T 接通。
- 记到：本节（日期、镜像、每一步看到的、第 3 步的两个秒数、T 是谁给的（运营商、测试网络，不写号码）、日志里那几行）；[04](04-ui-language-telephonyd.md)「方法」一行的 `dial` 和 ModemManager 一节「通话」里紧急号码那句的「**未上真机**」、[19](19-core-apps.md) §5.4 紧急号码那一条的「**未上真机**」换成结果；中文和英文一起改。没有 T 时只换页面和提示的那部分，拨号的写「没试」。来电在响时拨紧急号码在手机上做不出来（来电界面盖着待机界面），由单元测试和模拟的 ModemManager 管，不试。
- 不要：拨 112、110、119、120、911，或者运营商没说可以试的号码（都会真的接到应急部门）；T 不在 `/run/phone/telephony/emergency-numbers` 里还拿它试（那只是被拒的普通号码，试不出什么）；在开车或别人要用电话时试；把日志里的号码、IMSI、ICCID 贴出来。

### 14.103 用户镜像的开发者通道：开发者账户 `dev`、核对电脑公钥的指纹，root 和密码都登录不了（2026-12-13，第 019 轮；单元测试 ✓，QEMU ✓；**未上真机**）

机主的决定 5（2026-12-13）选了 B：用户镜像（`make product`）经非 root 的开发者账户 `dev` 留着开发者通道，只认手机上允许过的电脑公钥，从不给 root、从不认密码（[27](27-usb-typec.md) §4.2、[39](39-oneplus-6t.md) §7）。宿主机和模拟器上测过；要看的：真电脑上的 OpenSSH 和 `kario device` 对着真的 6T、真的 USB 控制器和 Wi-Fi。

- 准备：这棵树合并这项以后构建的 6T 用户镜像（`make product SKU=oneplus-fajita-t9 KASFILE=yocto/kas/phone-fajita.yml`，编完 `productcheck.py` 过了），照 [39](39-oneplus-6t.md) §6 刷；用户镜像没有 USB 控制台，下面都在电脑上做。手机连上 Wi-Fi，记下它在 Wi-Fi 上的地址 `W`（路由器的设备列表里）；电脑连同一个 Wi-Fi，有 OpenSSH、`nc`（netcat）和同一个提交的 `kario`（`make install-kario`）。用一把新的密钥，好看到头一回：`export KARIO_DEVICE_KEY=$HOME/round019-devkey`。刷过以后手机的主机密钥换了：`ssh-keygen -R 10.71.0.1`；下面 ssh 头一回问要不要接受主机密钥，答 `yes`。
- 跑：
  1. 设置 › 更多设置 › 开发者选项里开发者模式关着。插上电脑，在手机上信任它（网络共享）。电脑上 `nc -vz -w 3 10.71.0.1 22`。
  2. 打开开发者模式（线插着）。`nc -vz -w 3 10.71.0.1 22`；`ssh root@10.71.0.1 true`；`ssh -o PubkeyAuthentication=no dev@10.71.0.1 true`（只试密码）。
  3. `kario device shell`。看电脑和手机；拍手机的屏幕。`ssh-keygen -lf $KARIO_DEVICE_KEY.pub` 打出的指纹和手机上的比。在手机上选「不允许」。
  4. 再 `kario device shell`，这次在手机上选「允许」。在打开的 shell 里：`id`；`pwd`；`ls /var/lib/phone`；`cat /var/lib/phone/shell/uids.json`；`awk '$4 == "0A"' /proc/net/tcp /proc/net/tcp6 | grep ':0016 '`；`exit`。
  5. 不再问：`kario device screenshot -o round019.png`；`kario device syslog -n 20`；`kario device bugreport -o round019.zip`。
  6. Wi-Fi 上：`nc -vz -w 3 $W 22`；`ssh -i $KARIO_DEVICE_KEY -o ConnectTimeout=5 dev@$W true`；`kario device -to dev@$W shell true`。拔掉数据线再做一遍这三条，再插回去、信任。
  7. 撤销：另开一个终端 `kario device shell` 开着。手机上设置 › 更多设置 › 开发者选项，看「可以经数据线登录开发者账户的电脑」下面的那一行；选「撤销电脑的访问」，确认「撤销」。看开着的 shell；再 `kario device shell`（手机又问，选「允许」）。
  8. 关掉开发者模式：开着一个 `kario device shell` 时在设置里关掉开发者模式。看开着的 shell；`nc -vz -w 3 10.71.0.1 22`。再打开开发者模式，看开发者选项里的电脑；`kario device shell`。做完关掉开发者模式，删掉 `$HOME/round019-devkey` 和 `$HOME/round019-devkey.pub`。
- 应该：第 1 步连不上（超时或拒绝）。第 2 步 22 连得上；两条 ssh 都是 `Permission denied (publickey).`，第二条不问密码（服务器只认公钥）。第 3 步电脑先打出 `made this computer's key for the phone's developer account: …`，接着 `The phone does not know this computer's key yet. On the phone, check that the fingerprint is` 和一行 `SHA256:…`；手机上问「允许这台电脑经数据线登录开发者账户吗？」，下面「它的密钥指纹：」、同一行 `SHA256:…`（长的话折成两行）和「请核对电脑上显示的是否一样。只允许你自己的电脑。」，按钮「允许」「不允许」；`ssh-keygen -lf` 打出的是同一个 `SHA256:…`。选了「不允许」，电脑上 `the phone did not take this computer's key: the person holding the phone did not allow this computer`。第 4 步电脑上 `The phone allowed this computer.`，然后是手机的 shell；`id` 是 `uid=2000(dev) gid=2000(dev) groups=2000(dev)`，`pwd` 是 `/var/lib/phone/dev`，`ls`、`cat` 都是 `Permission denied`；`awk` 那条只有一行，本地地址是 `0100470A:0016`（10.71.0.1 的 22，只听这一个地址；没有 `00000000:0016`，也没有 tcp6 的行）。第 5 步手机不再问，三条都成：截图、20 行日志、zip。第 6 步插着线、拔了线都连不上 22（超时或拒绝），`kario device` 也连不上，手机上什么都不问。第 7 步那一行的名字是电脑的 `用户@主机`、下面是第 3 步的指纹；撤销以后几秒内开着的 shell 断了，开发者选项里写「没有电脑可以登录」；再连手机又问。第 8 步开着的 shell 几秒内断了，22 连不上；再打开开发者模式时开发者选项里没有电脑，`kario device shell` 手机又问。
- 记到：本节（日期、镜像、第 3 步的照片、每一步电脑上的输出）；[27](27-usb-typec.md) §4 的「真电脑上的 OpenSSH 对着真机」和 §4.2 的「**未上真机**」，[39](39-oneplus-6t.md) §7 那一段，[13](13-prototype.md) 「开发者账户在模拟器上」「用户镜像在模拟器上」两行；中文和英文一起改。第 4 步 `awk` 那条多出来的行、第 6 步连上了的，马上交给机主。
- 不要：在手机上允许不是自己的电脑；把 `$HOME/round019-devkey`（私钥）拷到别处或发给谁；做完开着开发者模式。
### 14.104 即时通讯应用的私密聊天：定时销毁（2026-12-13，同日加了第 8 步：照片也定时销毁；宿主机测试 ✓；**未上真机**）

即时通讯应用的私密聊天菜单里有「定时销毁」：关、5 秒、1 分钟、1 小时、1 天、1 周。选了的设置经 Olm 发给对方，两台的聊天页各多一行，以后双方发的每条文字和照片都带着它，两台按同样的时长算。倒计时在收到的手机上从显示这条消息时开始：应用在前台、这个聊天页在最上面（盖在别的页下面不算），发出已读的那一刻；在发出的手机上从收到已读时开始，按这台手机自己的时钟。每次开始都是聊天记录文件里的一条记录，重启、断电以后接着算。到时两台手机各自把这个聊天的记录文件整个重写（临时文件、同步、改名），新文件里没有一条记录有这条消息的字，只留一条没有字的记录，页面上写「消息已销毁」；「删除」一条消息现在也这样重写（以前只在后面加一条删除记录）。照片到时和文字一样，图也跟着走：`secret/media/` 里封着的那份、缩略图、交给系统显示的图都删掉，重写的记录文件里不留图片的密钥和校验值；服务器上的那份还在的话也让服务器删掉。到时还在上传的照片停止上传，服务器丢掉已传的部分，它的 Olm 消息不再发出（这一条只在宿主机上测过）。倒计时按两种时钟算、取长的：墙上时钟和开机以来的时间（`CLOCK_BOOTTIME`，算上挂起、不会被调；这次开机的编号读 `/proc/sys/kernel/random/boot_id`），所以把时钟往回调、重启都不会让消息多留；墙上时钟往前调会让它早走。到点用的是 `CLOCK_BOOTTIME` 的 timerfd：不叫醒手机，手机醒来时过了点就马上到。系统冻结后台的应用，也没有能按时把它解冻的定时器，所以应用被冻结或没在运行时到点的，在下次解冻（推送、回到前台、打开聊天）或启动时、任何页面显示它以前销毁。宿主机测试里两个应用对着替身服务器，倒计时读测试的时钟，到点靠应用自己的定时器；要看的：真机上 timerfd 在手机醒来时到，冻结不吞掉到点，沙箱里读得到 `boot_id`（读不到就只用墙上时钟），还有到「消息已销毁」实际要几秒。

- 准备：§14.96 的两台 6T、电脑上的替身和两个测试账号：§14.96 第 1 到 3 步做过，两台都没重启过（重启了就照它的第 2 步再做一次），每台的控制台上照 §14.96 设好 `ID`、`P`、`D`；A 和 B 之间开着一个私密聊天，定时销毁是「关」（没有这个聊天的话，A 照 §14.96 第 4 步发起，B 照第 6 步接受）；A 上有一张用它的相机拍的、无所谓的照片（几 MB）；一块有秒针的表。
- 跑：
  1. B 开着这个私密聊天的聊天页。A 在聊天页的菜单里选「定时销毁」，看那一页；选「5 秒」；看两台的聊天页。
  2. B 按返回回到聊天列表。A 发 `fig 1`；等一分钟，看 A 上这条消息和它的菜单、B 列表上那一行。B 的控制台：`ls -li $D/secret/`，记下 `.log` 那一行的 inode（第一列）。
  3. B 打开这个聊天，同时看表；看 B 上的 `fig 1`，再看 A 上的。B 的控制台再 `ls -li $D/secret/`。
  4. 重启：B 按返回回到列表。A 在「定时销毁」里选「1 分钟」，发 `fig 2`。B 打开这个聊天，记下时间，20 秒内在 B 的控制台 `kill $(pidof $P)`；再打开应用和这个聊天，看 `fig 2`。
  5. 挂起：A 发 `fig 3`；B 上它一出来就按电源键熄屏；A 上它变成「已读」以后，A 也熄屏。两分钟后按亮 B（锁着就解锁），看聊天页；再按亮 A，看聊天页。
  6. 冻结：A 发 `fig 4`，A 一直开着聊天页；B 上它一出来就回到待机界面（应用退到后台），两分钟后从主菜单打开应用，看聊天页。
  7. A 在「定时销毁」里选「关」；看两台。A 发 `fig 5`；看两台上它的菜单，等两分钟。
  8. 照片：电脑上 `grep -c 'secret file' chatsrv.log`，记下数目；两台的控制台各 `ls $D/secret/media/ 2>/dev/null | wc -l`，记下数目；B 按返回回到聊天列表。A 在「定时销毁」里再选「5 秒」，再在菜单里选「发送图片」（或按 `p`），选那张照片；等一分钟，看 A 上这张照片和它的菜单、B 列表上那一行；两台的控制台再各跑一次那个 `ls`，电脑上再跑一次 `grep -c`。B 打开这个聊天，同时看表；看 B 上的照片，再看 A 上的。两台的控制台再各跑一次那个 `ls`。最后 A 在「定时销毁」里选「关」。
  9. 两台的控制台各：`grep -e 'not written anew' -e 'secret picture' -e 'secret file' /run/phone/$ID.log`。然后照 §14.96 第 14 步取两台的日志。
- 应该：第 1 步那一页上面写「此后双方发的每条消息，读过这么久以后会从两台手机上删除。」，下面六项「关」「5 秒」「1 分钟」「1 小时」「1 天」「1 周」，「关」后面有 ✓；选了以后回到聊天页，A 多一行「你把定时销毁设为 5 秒」，B 几秒内多一行「carol 把定时销毁设为 5 秒」，两边聊天的状态下面都写「定时销毁：5 秒」。第 2 步一分钟后 `fig 1` 两边都在：A 上它的时间后面是「· 已发送 · 定时销毁：5 秒」，菜单里只有「删除」、没有「复制」；B 那一行写「新消息：1」。第 3 步 B 上 `fig 1` 显示以后 5 秒左右（前后 1 秒）变成「消息已销毁」；A 上几秒内变成「已读」，再过 5 秒左右也变成「消息已销毁」；B 的 `.log` 换了 inode（整个重写了）。第 4 步重开以后 `fig 2` 还在，在第一次显示以后一分钟左右变成「消息已销毁」，不是重开以后一分钟；A 上它在「已读」以后一分钟左右变。第 5 步 B 的聊天页一出来（一秒以内）就是「消息已销毁」，A 也是（这一分钟到点时手机多半已经挂起）。第 6 步聊天页一出来就是「消息已销毁」；A 上它在「已读」以后一分钟左右就变了（A 的应用在前台，自己的定时器到点）。第 7 步 A 多一行「你关闭了定时销毁」，B 多一行「carol 关闭了定时销毁」，状态下面不再写「定时销毁」；`fig 5` 两边的菜单都有「复制」和「删除」，两分钟后还在。第 8 步一分钟后照片两边都在：A 上它的时间后面是「· 已发送 · 定时销毁：5 秒」，菜单里只有「删除」；B 那一行写「新消息：1」；两台的 `ls` 各多一个文件，电脑上的数目多一（B 取到照片以后让服务器删了它）。B 上照片显示以后 5 秒左右（前后 1 秒）换成「消息已销毁」，没有图；A 上几秒内变成「已读」，再过 5 秒左右也换成「消息已销毁」。然后两台的 `ls` 都回到发照片之前的数目，电脑上的数目不再变。第 9 步 `grep` 什么也不打（有 `not written anew` 的一行就是记录文件没能重写，这条消息的字还在旧文件里；别的行都是照片出了错的地方）。
- 记到：本节（日期、镜像、第 3 到 6 步和第 8 步量到的秒数、第 2、3 步的两个 inode、每一步和上面不一样的地方）；即时通讯应用自己的测试步骤（它的 README）里相应的「**未上真机**」换成结果；中文和英文一起改。
- 不要：用真的账号、真的人的聊天做；把 `secret/` 下的文件拷出手机或贴出来。

### 14.105 即时通讯应用的私密聊天：照片在手机上加密，服务器只留到对方取走（2026-12-13；宿主机测试 ✓；**未上真机**）

即时通讯应用的私密聊天页菜单里有「发送图片」（`p`）：系统的选图，空的、超过 8 MB 的和普通聊天的照片一样不发。手机做这张照片的 ThumbHash，用新的 256 位密钥和 IV 以 AES-256-CTR 加密；照片本身只以数据密钥封着存在 `secret/media/` 里，哪里都没有明文（`uploads/` 里也没有拷贝）。密文和普通聊天的照片一样分片传给服务器，上传写明是哪个私密聊天的；服务器有了以后，一条 Olm 消息带着文件的编号、长度、密钥、IV、密文的 SHA-256 和照片的 ThumbHash 发给对方。对方取文件，先核对长度和 SHA-256 再解密，封着存进自己的 `secret/media/`，再告诉服务器（`DELETE /v1/files/<编号>`），服务器删掉它；核对不上的不存、不告诉服务器，气泡写「未下载：图片校验不符」，「下载」（`d`）再取。服务器最多留 7 天：到对方取到、聊天结束或者满 7 天。气泡先是 ThumbHash，系统拿到照片以后是照片（只给这个聊天页，每页最新的 8 张）；没有「复制」「转发」「保存到相册」，还不能看大图；设了定时销毁的聊天里照片到时也销毁（§14.104）。「删除」从这台手机删掉照片（`secret/media/` 里那个文件）并重写聊天的记录文件；收到了却没取到的，也让服务器删掉。宿主机测试里两个应用对着替身服务器，测试还改坏一次取到的文件看核对；要看的：两台真手机上这样走。这一项和 §14.96 一样用电脑上的替身：应用自己要上云的服务器存、删私密照片只在它自己的测试里测过。

- 准备：§14.96 的两台 6T、电脑上的替身和两个测试账号：§14.96 第 1 到 3 步做过，两台都没重启过（重启了就照它的第 2 步再做一次），每台的控制台上照 §14.96 设好 `ID`、`P`、`D`；A 和 B 之间开着一个私密聊天，定时销毁是「关」（没有这个聊天的话，A 照 §14.96 第 4 步发起，B 照第 6 步接受）；A 上有两张用它的相机拍的、无所谓的照片（各几 MB）。
- 跑：
  1. A 的控制台：`ls $D/uploads 2>/dev/null | wc -l`，记下数目。B 回到待机界面。A 在私密聊天页的菜单里选「发送图片」（或按 `p`），选第一张照片；看气泡。
  2. 看 B 的通知，打开它，看聊天页；看 A 上那条的状态。
  3. 电脑上：`grep 'secret file' chatsrv.log`。
  4. 两台的控制台各：`ls -l $D/secret/media/`；`for f in $D/secret/media/*; do hexdump -n 3 -v -e '/1 "%02x "' "$f"; echo; done`。A 上再 `ls $D/uploads 2>/dev/null | wc -l`。
  5. B（插上线）开着聊天页：电脑上 `ssh root@172.16.42.1 phone-dev screenshot > b-photo.png`。
  6. 对方不在线：B 打开飞行模式。A 发第二张照片，看气泡。B 关上飞行模式，等它连回 Wi-Fi，打开应用和这个聊天；电脑上再 `grep 'secret file' chatsrv.log`。
  7. B 的控制台：`ls -li $D/secret/`，记下 `.log` 那一行的 inode。B 上第二张照片的菜单；选「删除」。B 的控制台再 `ls -l $D/secret/media/` 和 `ls -li $D/secret/`；看 A。
  8. 两台的控制台各：`grep -e 'secret photo' -e 'secret picture' -e 'secret file' -e 'not written anew' /run/phone/$ID.log`。然后照 §14.96 第 14 步取两台的日志。
- 应该：第 1 步选图是系统的；气泡是这张照片（系统拿到以前是模糊的预览），下面「正在发送 N%，共 M KB」往上走，然后是「已发送」。第 2 步 B 几秒内来一个通知「<应用名> · 新消息」，没有名字、没有图；打开以后先是模糊的预览（照片还没取到时），然后是照片；A 上几秒内变成「已读」。第 3 步打出一行 `secret file u…-… deleted: the other device has it`。第 4 步两台的 `secret/media/` 里各一个文件，`-rw-------`；`hexdump` 打出的不是 `ff d8 ff`（JPEG 开头的字节）；A 上 `uploads` 的数目和第 1 步一样。第 5 步电脑上打出 `masked: the screen shows a secure page`，b-photo.png 里只有状态栏。第 6 步 A 上第二张照样传完、写「已发送」（服务器有了）；B 连回 Wi-Fi 以后一分钟内第二张到（推送网关等 B 在线才送），`grep` 多出第二行 `deleted`。B 要是先经移动数据收到推送、连不上电脑上的替身，气泡写「未下载：…」：记下来，按 `d`（下载）再取。第 7 步菜单里只有「删除」，没有「复制」「转发」「保存到相册」；删除以后 B 的聊天页上没有第二张了，`secret/media/` 里只剩一个文件，`.log` 换了 inode（整个重写了）；A 上两张都还在。第 8 步 `grep` 什么也不打（打出的每一行都是出了错的地方）。
- 记到：本节（日期、镜像、截图、两份日志、`chatsrv.log` 里那两行、第 4 步两台打出的、每一步和上面不一样的地方）；即时通讯应用自己的测试步骤（它的 README）里相应的「**未上真机**」换成结果；中文和英文一起改。
- 不要：拿私人的照片试（人、证件、屏幕截图）；把 `secret/` 下的文件拷出手机或贴出来；用真的账号、真的人的聊天做。截图里要是露出了照片，那就是这一项的结果：图只交给机主。

### 14.106 西班牙语里新找出的软键也整个显示：Repetir、Sonando，还有 Renombrar（2026-12-13；宿主机测试 ✓；**未上真机**）

[40](40-testing.md) §7「软键放得下」：找软键标签的规则跟上了变量、辅助函数、常量 id、`Submit` 和 karioui 的 act 以后，又找出 64 个标签，其中两个的西班牙语译文被截，改短了：图片（相册）放完视频时的中键「Volver a reproducir」（Replay）改成「Repetir」，音乐在放歌时主页的右键「En reproducción」（Now playing，也是它打开的那一页的标题）改成「Sonando」。「Rename」在通讯录和卡包里也从「Cambiar nombre」改成和设置一样的「Renombrar」。要看的：这几个整个显示，意思看得懂。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16）；设置里的粗体文字、大字号都关着；图片里至少有一段短视频，音乐里至少有一首歌，通讯录里至少有一个分组（卡包里有门禁卡的话也看它）。
- 跑：
  1. 设置 › 语言（Idioma）选 Español。
  2. 图片：打开一段视频，等它放完；拍软键。
  3. 音乐（Música）：放一首歌，返回音乐的主页；拍软键。再按右键，拍打开的那一页的标题和软键。
  4. 通讯录（Contactos）› 分组（Grupos）：焦点放在一个分组上，左键「Opciones」打开菜单；拍菜单。卡包（Tarjetas）里有门禁卡的话，焦点放在它上面，同样打开菜单拍一张。
  5. 试完把语言换回原来的。
- 应该：第 2 步中键「Repetir」，按下去从头再放；第 3 步主页右键「Sonando」，打开的那一页标题也是「Sonando」；第 4 步菜单里是「Renombrar」，不是「Cambiar nombre」。每个软键都整个显示，结尾**没有**「…」；意思对得上。觉得哪个词别扭的，写下来并附上更好的说法。
- 记到：本节（日期、镜像、每一步的照片，哪个键有「…」）；[40](40-testing.md) §7「软键放得下」的「**未上真机**」换成结果；中文和英文一起改。
- 不要：开着大字号或粗体文字试（那两种还没检查，会截，是已知的）；为这一项改别的设置。

### 14.107 即时通讯应用的私密聊天：语音消息在手机上加密，只在内存里放（2026-12-13；宿主机测试 ✓；**未上真机**）

即时通讯应用的私密聊天页菜单里有「语音消息」（`r`）：和普通聊天一样的录音页（「录音中…」、时长、「最长 1:00」，OK 发送、返回取消），这里是整页的安全画面，写着发给谁；不到半秒的写「说话时间太短」，不发。录音和普通聊天一样编成 Ogg Opus（每秒约 2 KB），只以数据密钥封着存在 `secret/media/` 里，哪里都没有明文（没有 `voice-N.opus`），然后和照片（§14.105）一样：新的密钥和 IV、AES-256-CTR，密文分片上传，上传写明是哪个私密聊天、类型 `voice`（最多 1 MB）；服务器有了以后，一条 Olm 消息带着文件的编号、长度、密钥、IV、密文的 SHA-256 和录音的秒数发给对方。对方取文件，先核对长度和 SHA-256 再解密，封着存进自己的 `secret/media/`，再告诉服务器删掉；核对不上的不存，气泡写「未下载：语音校验不符」，「下载」（`d`）再取。气泡写「[语音 0:05]」，录音在手机上以后 OK 是「播放」，放着时是「停止」；没有「复制」「转发」。放的时候应用把封着的录音读进内存、解密、解码，把声音写进系统给的放音环形缓冲（密封的 memfd，和所有放音一样），不落明文文件，系统不用改。一次只放一条；「停止」、离开聊天页、放完、系统结束这路声音、定时销毁到了，都会停。设了定时销毁的，倒计时和文字、照片一样从页面显示它时开始，不是从播放时开始（§14.104）：5 秒的定时，长一点的语音可能没听完就销毁了。宿主机测试里两个应用对着替身服务器，测试扮演系统的麦克风和放音；要看的：两台真手机上录、发、放，声音对，没有明文。

- 准备：§14.105 的准备（§14.96 的两台 6T、电脑上的替身和两个测试账号，每台的控制台上照 §14.96 设好 `ID`、`P`、`D`；A 和 B 之间开着一个私密聊天，定时销毁是「关」）；两台的扬声器开着、听得见；安静的屋子。
- 跑：
  1. A 的控制台：`ls $D | grep -c '^voice-'`，记下数目。B 回到待机界面。A 在私密聊天页的菜单里选「语音消息」（或按 `r`），看录音页；A 插着线，电脑上 `ssh root@172.16.42.1 phone-dev screenshot > a-rec.png`。大声从一数到五，按 OK；看气泡。
  2. 看 B 的通知，打开它，看聊天页；在那条语音上按 OK（播放），听，看气泡；看 A 上那条的状态。
  3. B 上再按「播放」，一秒后按 OK（停止）；再按「播放」，然后按返回回到列表。
  4. 电脑上：`grep 'secret file' chatsrv.log`；`grep 'begins upload' chatsrv.log | tail -1`。
  5. 两台的控制台各：`ls -l $D/secret/media/`；`grep -rlF OggS $D/secret /tmp 2>/dev/null`。A 上再 `ls $D | grep -c '^voice-'`。
  6. 定时销毁：A 在菜单里选「定时销毁」› 5 秒。B 回到列表。A 发一条大声从一数到十的语音。B 打开这个聊天，马上按「播放」，看着表。
  7. 两台的控制台各：`ls $D/secret/media/`；`grep -e 'secret voice' -e 'secret file' -e 'not written anew' /run/phone/$ID.log`。然后照 §14.96 第 14 步取两台的日志。最后 A 在「定时销毁」里选「关」。
- 应该：第 1 步录音页写「录音中…」，时长往上走，下面「OK 发送 · 返回取消 · 发给 <B 的名字>」；电脑上打出 `masked: the screen shows a secure page`，a-rec.png 里只有状态栏；按 OK 以后气泡「[语音 0:0N]」（N 是数了几秒），然后「已发送」。第 2 步 B 几秒内来一个通知「<应用名> · 新消息」，没有名字；聊天页上「[语音 0:0N]」；按 OK 放出 A 数的数，完整、清楚，放着时气泡的 OK 是「停止」，放完变回「播放」；A 上几秒内变成「已读」。第 3 步按「停止」马上停；按返回也马上停。第 4 步多出一行 `secret file u…-… deleted: the other device has it`；最后一行 `begins upload` 写着 `a voice of N bytes`，N 约是数的秒数乘 2000。第 5 步两台的 `secret/media/` 里各一个文件，`-rw-------`；`grep -rlF OggS` 什么也不打（没有明文的录音）；A 上 `voice-` 的数目和第 1 步一样。第 6 步页面出来大约 5 秒以后，声音在数到一半时停下，那条变成「消息已销毁」（倒计时从页面显示它时开始、不是从开始播放时开始：这是现在的设计，不算错）；A 上变成「已读」以后大约 5 秒也变成「消息已销毁」。第 7 步两台的 `secret/media/` 里都只剩第 1 步那一个文件；`grep` 只打出 `secret voice message: N ms`（N 约是秒数乘 1000）和 `secret file … deleted` 这样的行，别的每一行都是出了错的地方。
- 记到：本节（日期、镜像、a-rec.png、两份日志、`chatsrv.log` 里那几行、第 5 步两台打出的、第 6 步停在哪、听到的和上面不一样的地方）；即时通讯应用自己的测试步骤（它的 README）里相应的「**未上真机**」换成结果；中文和英文一起改。
- 不要：录私人的话（名字、号码、地址）；把 `secret/` 下的文件拷出手机或贴出来；用真的账号、真的人的聊天做。

### 14.108 audiod 每次启动的流 ID 都不一样：崩溃时答复的流不留在 Shell 里，也不当成新的 audiod 的流（2026-12-14；单元测试 ✓；**未上真机**）

[20](20-audio.md) §4.1：audiod 每次启动取一个随机词，流的 ID 以它结尾（`a1.<词>`，录音是 `r1.<词>`）；重启后的 audiod 拒绝上一轮的 ID，碰不到自己同号的流。Shell 记下崩掉的是哪一轮：audiod 崩溃前刚答复的放歌、打开、系统声音，答复晚到时 Shell 不再记成一个在放的流，要一直响的系统声音在新的 audiod 上再放一次。崩溃和答复挨得这么近，6T 上做不出来；下面几步看 ID 里有这个词、重启以后换了词，并确认重启前后的录音指示、音乐和铃声没有改坏。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16）；音乐库里至少一首歌（没有就用演示曲目）；第二部手机能打过来；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）；聊天示例已经允许用麦克风（第一次录音时问）。
- 跑：
  1. 聊天示例：打开一个聊天，Tab 到输入框，打 `r` 开始录音，一看到「录音中」就按 F4 回到待机界面。电脑上：`journalctl -u phone-display --no-pager | grep 'left the foreground: recording' | tail -1`。
  2. 再打开聊天示例，开始录音，留在这一页；电脑上 `systemctl kill -s SEGV phone-audiod`；看状态栏；等 `systemctl status phone-audiod` 又是 active，再看状态栏。
  3. 重做第 1 步。
  4. 音乐放着，电脑上 `systemctl kill -s SEGV phone-audiod`；看音乐的「正在播放」页；audiod 又是 active 以后，在音乐里按「播放」。
  5. 第二部手机打过来，响着的时候电脑上 `systemctl kill -s SEGV phone-audiod`；听；响十秒后挂断。
- 应该：第 1 步那一行是 `com.example.chat left the foreground: recording r1.<词> stopped`，点后面是一个由小写字母和数字组成的词；第 2 步杀掉 audiod 以后状态栏的「● 麦克风」没了，audiod 起来以后也不再出现；第 3 步那一行的词和第 1 步的不一样（新的 audiod 换了词）；第 4 步音乐停了，「正在播放」页不再显示在放，按「播放」以后又放起来；第 5 步铃声停一下（一两秒）又响起来，一直响到挂断。
- 记到：本节（日期、镜像、第 1 步和第 3 步的两行日志、每一步和上面不一样的地方）；[20](20-audio.md) §4.1 这一段后面写上真机的结果；中文和英文一起改。
- 不要：闹钟正响着时杀 audiod；拿别人的电话试。

### 14.109 中文、表情的短信发出去对方收到的是空的（报告 018 §4.4；2026-12-14，第 019 轮；宿主机测试 ✓；**未上真机**）

做了什么见 [04](04-ui-language-telephonyd.md) ModemManager 一节的「短信」：有 GSM 7 位字母表以外的字符（中文、表情）的短信，ModemManager 按 UCS-2 发，正文经 glibc 的 iconv 转成 UTF-16BE；glibc 的 UTF-16 是 gconv 模块 `glibc-gconv-utf-16`，6T 的镜像以前没有，转换失败，ModemManager 却把空的结果当正文，发出 DCS 0x08、UDL 0 的 PDU，`Send` 照样成功：报告 018 里 `你好`、`政府采购` 在 smsd 里都是 `sent`（短信应用标「已发出」），对方收到的是空的。现在 ModemManager 运行时依赖这个模块；补丁 0027 让转换失败的短信发送失败（短信应用标「未发出」），不再发空的。`yocto/mm-sms-pdu-test.py` 在宿主机上用 ModemManager 1.24.2 自己的代码逐字节核对了下面这几种短信的 PDU（去掉补丁或模块就失败）；要看的：镜像里真有模块，真的基带、网络和对方的手机上整条收到，开着、关着 IMS 都一样。报告 018 里 `感觉` 那条是 `failed`（应用标「未发出」；smsd 的日志里 `sending` 之后直接 `failed`：`Send` 失败了，不是送达报告说的），原因没留下；和内容无关（那个镜像上每条中文短信做出的 PDU 都一样是空的），这次的日志里看得到原因。收短信还不通（报告 018 的另一项），所以「已送达」可能不来，B 回的短信 6T 也收不到，不算这一项的错。

- 准备：合并这一项以后构建的整机镜像（§14.1）；能用的卡；第二部手机当对方（B，安卓或苹果手机，看得到收到的原文）；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）。`mmcli -m any` 是 `registered`。`ls -l /usr/lib/gconv/UTF-16.so /usr/lib/gconv/gconv-modules`：两个都要在，有一个不在就不用往下做，交上这一行。另开一个 SSH：`journalctl -f -u ModemManager -u phone-telephonyd`。
- 跑（6T 上打开短信应用，给 B 写新短信；每条发完回到同一个会话写下一条）：
  1. `mmcli -G DEBUG`（让 ModemManager 打 DEBUG 日志，第 6 步改回去），`date` 记下时刻。
  2. 用键盘打 `你好`，发送。
  3. 用键盘打中英混排的 `晚上7点 KTV, ok?`，发送。
  4. 100 个汉字：焦点在输入框里时，在 SSH 上 `phone-dev type "$(for i in 1 2 3 4 5 6 7 8 9 10; do printf '一二三四五六七八九十'; done)"`（`一二三四五六七八九十` 连着十遍；打不进去就用键盘打，字数对就行），看输入框下面的计数，发送。
  5. 带表情的：在 SSH 上 `phone-dev type "好的$(printf '\360\237\221\215')"`（`好的` 后面一个 👍，U+1F44D），发送。
  6. 第 2 到 5 步每发一条，紧接着 `mmcli -m any --messaging-list-sms`，对最新的那条 `mmcli -s <编号>`（送达报告来了 telephonyd 就把它从基带删掉，删了就记「已删」）。四条发完 `mmcli -G MSG`。
  7. 关掉 IMS 再做一遍第 1 到 6 步：`systemctl stop 81voltd`，等到 `/usr/libexec/phone-telephonyd/ims-status` 不再说 `registered`（最多一分钟）；做完 `systemctl start 81voltd`，一分钟内 IMS 又注册上（§14.21）。
  8. 收集：`cat /var/lib/phone/smsd/log`（smsd 的存储日志：发的每条一行 `add`，状态每变一次一行 `state`）；`journalctl -b -u phone-telephonyd --no-pager | grep -i sms`；`journalctl -b -u ModemManager --no-pager | grep -i -e 'user data length' -e 'using UCS2' -e 'using GSM7' -e 'adding UDH' -e "couldn't send" -e 'Failed to convert'`；第 6 步每条的 `mmcli -s`；B 上这八条的截图。
- 应该：
  - 6T 上每条先「发送中…」再「已发出 · 时间」；第 4 步发送前计数是「还可输入 34 字 · 2 条」，第 5 步是「还可输入 66 字 · 1 条」。
  - B 上收到四条，和发的一字不差：`你好`；`晚上7点 KTV, ok?`；第 4 步是**一条**，十遍 `一二三四五六七八九十`，第七遍也完整（第 67、68 个字是第七遍的「七」「八」，两段在这里分开）；第 5 步是 `好的` 和 👍。没有一条是空的、乱码、多出或少了字，第 4 步不是两条。
  - ModemManager 的日志：第 2、3、5 步各一行 `using UCS2 encoding` 和 `user data length is N octets (without UDH)`，N 依次是 4、26、8（以前的镜像上是 0）；第 4 步两段，`adding UDH header in PDU... (reference: R, max: 2, sequence: 1)` 和 `sequence: 2`，两段的 R 一样，`user data length is 140 octets (with UDH)` 和 `72 octets (with UDH)`；没有 `Failed to convert`。`mmcli -s` 的 `state` 是 `sent`（或者已删）。
  - 关着 IMS（第 7 步）也是这样。
  - telephonyd 的日志里没有 `not sent`。有的话那条就是发送失败的（应用标「未发出」），原因在那一行和 ModemManager 的 `couldn't send SMS; RP cause …; TP cause …` 里（`感觉` 那样的失败）；照样交上来。
- 记到：本节（日期、镜像、开着和关着 IMS 各四条在 B 上的样子和截图、ModemManager 和 telephonyd 的那几行、失败的那条的原因）；[04](04-ui-language-telephonyd.md) ModemManager 一节「短信」末尾的「**未上真机**」换成结果；中文和英文一起改。B 上有空的、乱码的或者分成两条的：交上第 8 步收集的全部。
- 不要：贴号码（smsd 的日志和 `mmcli -s` 里的号码换成 `<number>`，像报告 018 那样）；发给 B 以外的号码；做完开着 DEBUG（`mmcli -G MSG`）。

### 14.110 对方听不见：通话的上行（报告 018 §4.3；2026-12-14，第 019 轮；单元测试 ✓；**未上真机**）

报告 018：6T 接通来电（VoLTE、听筒），6T 听得到对方，对方（一台小米）什么也听不到。原因（读镜像内核、q6voiced 和 UCM 配置推出来的，**未在真机上核对**，[20](20-audio.md) §10「上行」）：6T 的编解码芯片 WCD934x 只在一路 PCM 流开始时才把它的 SLIMbus 口接上；下行有 audiod 的混音器整个通话一直往听筒的 PCM 放，上行谁也不从声卡录，麦克风那头的口从没接上，q6voiced 只把语音 PCM 准备好、不启动它。现在 audiod 在蜂窝通话里从配置给麦克风写的 PCM（`plughw:O6T,1`）录音、录到的扔掉，让这一路流跑起来；通话开始、结束时各写一行日志：换到的设置、录音的 PCM、上行那一串控件的值。要看的：对方听得见，听筒上、免提上都是；还听不见时，这一轮的日志说出断在哪。

- 准备：合入这一项以后重新构建的整机镜像装在 6T 上，插着能打电话的 SIM 卡，连着 USB 控制台（[39](39-oneplus-6t.md) §7）；另一部手机（018 那台小米就行）；安静的屋子，两个人一人一部（一个人的话把两部隔开放，戴上另一部的耳机）。
- 跑：
  1. 记下时间：`date '+%F %T'`。`journalctl -u phone-audiod -b | grep -e 'call microphone' -e 'call volume'`。
  2. 用另一部手机打 6T，在 6T 上接听。接通以后在 6T 的控制台存一份（`awk` 那行把每个控件折成一行，同 §14.27）：

     ```
     amixer -c 0 contents > /tmp/call-ear-raw.txt
     awk '/^numid=/ {n = $0} /: values=/ {print n, $0}' /tmp/call-ear-raw.txt > /tmp/call-ear.txt
     cat /run/phone/audiod-ucm.json
     head -n 20 /proc/asound/card0/pcm*/sub0/status > /tmp/call-ear-pcm.txt
     grep -A 1 pcm1c /tmp/call-ear-pcm.txt
     pgrep -a arecord
     ```

  3. 两边轮流说话、各从一数到十：6T 这边对着底部的麦克风说，用听筒听。问对方听到没有、清不清楚；记下 6T 这边听到的。对方听不到或很轻时：记下 `amixer -c 0 cget name='ADC4 Volume'`，`amixer -c 0 cset name='ADC4 Volume' 12`，再数一遍问对方，记下听到没有。
  4. 6T 的通话界面「选项」里开「免提」，两边再各数到十；同样存一份（上面的 `ear` 换成 `spk`）。关掉免提回到听筒，6T 这边说一句，问对方。
  5. 静音，说一句；取消静音，再说一句。问对方两句各听到没有。
  6. 挂断。`journalctl -u phone-audiod -b --since '<第 1 步的时间>' > /tmp/audiod-journal.txt`；`dmesg | grep -i -e q6voice -e q6afe -e q6asm -e wcd934x -e slim -e asoc > /tmp/call-dmesg.txt`；`pgrep -a arecord`。
  7. 用 6T 拨另一部手机，接通后两边各说一句，挂断（拨出的也看一次）。再跑一次第 6 步的 `journalctl`，存成 `/tmp/audiod-journal-2.txt`。
  8. 取回 `/run/phone/shell.log`、第 6、7 步的 `/tmp/audiod-journal.txt`、`/tmp/audiod-journal-2.txt`、`/tmp/call-*.txt`（听筒、免提各三个，加 `call-dmesg.txt`），和第 1、2 步屏幕上打出的。
- 应该：第 1 步有一行 `phone-audiod: call microphone: Mic on plughw:O6T,1`。第 2 步 `audiod-ucm.json` 是 `Voice Call`、`Earpiece`、`Mic`；`pcm1c`（audiod 录的麦克风）是 `state: RUNNING`，`pcm0p`（混音器往听筒放）也是，`pcm6p`、`pcm6c`（q6voiced 的语音 PCM）照旧是 `state: PREPARED`；`pgrep` 打出一行 `arecord -q -D plughw:O6T,1 -t raw -f S16_LE -c 1 -r 16000 /dev/null`。第 3 步对方听得到 6T 这边数数，清楚，6T 也听得到对方。第 4 步免提上对方也听得到（有没有回声另记），回到听筒也听得到；`pcm1c` 还是 `RUNNING`，`pcm2p`（扬声器）换成 `RUNNING`。第 5 步静音的那句对方听不到，取消静音的那句听得到。第 6 步日志里有一行 `phone-audiod: call start: Voice Call [Earpiece Mic], microphone plughw:O6T,1; 'VoiceMMode1 Capture Mixer SLIMBUS_0_TX'=on, 'MultiMedia2 Mixer SLIMBUS_0_TX'=on, 'AIF1_CAP Mixer SLIM TX7'=on, 'CDC_IF TX7 MUX'=DEC7, 'ADC MUX7'=AMIC, 'AMIC MUX7'=ADC4, 'AMIC4_5 SEL'=AMIC4, 'ADC4 Volume'=…, 'DEC7 Volume'=…`（`DEC7 Volume` 不是 `-84`）和一行 `phone-audiod: call end: Voice Call [Earpiece Mic], then HiFi [Speaker]; …`（挂断时在免提上的话是 `Voice Call [Speaker1 Mic]`），没有 `call microphone plughw:O6T,1: …` 那样的错，没有 `call routing`；挂断后 `pgrep` 什么也不打。第 7 步的日志又各有一行开始、结束。
- 记到：本节（日期、镜像、两部手机和网络：VoLTE 还是 2G、3G，每一步听到的）；[20](20-audio.md) §10 开头的状态和「上行」的「**未上真机**」，[39](39-oneplus-6t.md) §11 通话的声音那一条；中文和英文一起改。对方还是听不到：第 8 步的文件都交上来，照 [20](20-audio.md) §10「要是还不行，019 的日志怎么分」对一遍，写下 `call start` 那行哪里和上面不一样、`pcm1c` 是什么状态。
- 不要：拨紧急号码试；在跟别人的正经电话里试。

### 14.111 没有距离传感器的 6T 通话中触摸照常：最小化、拨号键盘、挂断、电源键，贴着耳朵和拿开时（报告 018 §4.3；第 019 轮；2026-12-14；单元测试 ✓；**未上真机**）

报告 018 §4.3：6T 整通电话都算贴着耳朵，shell.log 满是 `touch: …: nothing (in a call touch is off at the ear)`，「最小化」点不动，没法再拨一个号码。现在（[19](19-core-apps.md) §5.6）：没有距离传感器的手机（板子不列它、不写 `hub`，6T 就是）通话中没有贴耳的规则，触摸和不在通话时一样：选项、「最小化」、「新通话」页上的屏幕九宫格（以前通话中不出）都照常；音量键直接调音量，不提示「触摸已打开 10 秒」；通话界面不写「贴着耳朵时只有「挂断」能点」。「挂断」照旧：点一下、或手指不动按住四秒内松开都挂断。「按电源键挂断电话」不变，默认关。贴着耳朵时脸颊碰到哪里就按了哪里，这是这条规则的代价，这一项也要看它在 6T 上有多常见。有距离传感器的手机（QCM6490 参考机）照旧由传感器定，6T 上测不到。不改板子、机型和内核文件。

- 准备：用合并了这一项的镜像（019），不接蓝牙键盘，插着能打电话的卡，另有一部手机；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）。设置 › 辅助功能 ›「按电源键挂断电话」是关着的（默认）。开始前记下 `ssh root@172.16.42.1 date -u` 和 `ssh root@172.16.42.1 "grep 'proximity sensor' /run/phone/shell.log"`。
- 跑：
  1. 拿开时：拨另一部手机，接通后手机拿在面前（声音走听筒，不开免提）。看「挂断」按钮下面。按一下音量加，再按一下。点左软键「选项」，看菜单，按返回。点右软键「最小化」。
  2. 拨号键盘：从状态栏往下拉出通知中心，点通话那一条回到通话界面。点左软键「选项」›「新通话」，点号码框，点出另一部手机的号码（不拨），按返回，再按返回。
  3. 贴着耳朵：手机贴到耳边说 20 秒话，脸颊碰着屏幕；拿开，看界面，记下变了什么。
  4. 贴着耳朵时最小化：手机还贴着耳朵，手指伸到屏幕右下角点「最小化」，拿开看；再照第 2 步回到通话。
  5. 挂断：点「挂断」。再拨通一通，手机贴着耳朵，手指不动按住「挂断」两秒再松开。
  6. 电源键：再拨通，屏幕亮着按一下电源键，再按一下点亮，点「挂断」。设置里打开「按电源键挂断电话」，再拨通，看「挂断」下面；按一下电源键。最后把它关上（默认）。
  每一步后看：`ssh root@172.16.42.1 "grep -e 'touch' -e 'power key' -e 'proximity' -e 'keypad' /run/phone/shell.log | tail -30"` 和 `ssh root@172.16.42.1 "journalctl -b -u phone-telephonyd --since '-5 min' --no-pager | grep -E 'call c|hanging up'"`。
- 应该：准备时打出 `proximity sensor: none on this board: touch in a call as outside one`。第 1 步「挂断」下面没有「贴着耳朵时只有「挂断」能点」，也没有「按电源键挂断」；第一下音量键就调通话音量，不提示「触摸已打开 10 秒」；选项菜单出来（有「新通话」「最小化」）；「最小化」后回到待机界面，状态栏有「● 通话」，通话还在。第 2 步号码框下面出九宫格（有 `*` `#`），点的数字进号码框；第一下返回收起九宫格，第二下回到通话，通话还在。第 3 步：脸颊碰到哪里就按了哪里，记下的就是代价，什么也没变也写上。第 4 步回到待机界面，通话还在。第 5 步两通都马上结束，另一部手机也断了；telephonyd 先有 `call cN: hanging up (active)`，再有 `ended (hangup)`；shell.log 里是 `touch: tap … : Hang up (no proximity sensor: touch in a call as outside one)`。第 6 步关着时电源键只关屏幕，通话还在；打开后「挂断」下面多一行「按电源键挂断」，按一下电源键通话结束、屏幕还亮着（`power key: short press: the call hung up`）。哪一步的 shell.log 里都没有 `nothing (in a call touch is off at the ear)`。
- 改不改：有 `nothing (in a call touch is off at the ear)`，或准备时那一行不是 `none on this board`：交上 `grep proximity /run/phone/shell.log` 和 `cat /usr/share/phone/sku.json`（里面有 `proximity` 或 `"sensors": "hub"` 就是板子文件错了）；第 2 步九宫格不出：交上 `grep keypad /run/phone/shell.log | tail` 和 `phone-dev screenshot` 的截图；第 3、4 步脸颊挂断、静音、保持、最小化得太多，通话没法用：交上那段 shell.log 的 `touch:` 行，机主决定改不改（改回贴耳的规则，或者别的办法）。
- 记到：本节、[19](19-core-apps.md) §5.6「没有距离传感器的手机」那一行的「**未上真机**」换成结果，中文和英文一起改；回复里每一步一行：日期、镜像、过不过、第 3 步记下的。
- 不要：拨紧急号码；第 2 步真的拨出去；贴日志时带号码（换成 `<number>`）。

### 14.112 网页上点哪里按哪里：点链接、按钮、文本框（报告 018 §7.1；2026-12-14；容器里的 WebKit 和宿主机测试 ✓；**未上真机**）

报告 018 §7.1 和它 11:06 的补充：不接键盘的 6T 上，Bing 和本机页上点链接、按钮、输入框都没反应，触摸日志只有 `scroll drag`；往旁边划出一个蓝框。原因：点网页从来不带位置，Shell 把它换成「焦点移到网页上再按 OK」，OK 交给网页里按键用的焦点框（注入的 `nav.js`），刚打开的页面上焦点框不在任何东西上，什么也不按；页面的文本框有焦点时 OK 是提交。蓝框是左右划（← →）移过去的焦点框；上下拖滚的是 Shell 的正文，它只比网页高 5 个像素（`stopped at 5`），网页自己不动。现在（[10](10-keyboard-interaction-model.md) §2.1）：Shell 照渲染器画网页的样子，把手指落下的位置换成网页画面（1026×1892）上的一点交给 phone-webview（`tap`），WebKit 在那里点一下鼠标：链接打开，按钮按下，文本框拿到焦点、光标在点的地方；焦点框跟过去，按键和输入法从那里接着走。长按（选项菜单）、拖动、按键都不变。用手指滚动网页是 §14.115；网页文本框不弹屏幕键盘（报告 018 §7.1 的补充）、在点的光标处打字（现在打的字接在最后面）、Bing 搜索结果页的内存是别的项，这里不看。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16），不接蓝牙键盘；连着 Wi-Fi，`bing.com` 打得开（§14.29）；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）。
- 跑：
  1. 电脑上记下时间：`ssh root@172.16.42.1 date '+%F %T'`。
  2. 浏览器里输入 `bing.com`，等首页出来。点搜索框；看焦点框和光标。点搜索框旁边的空白处。再点首页上的一个链接（比如页脚的一个），页面打开以后按返回；点首页上的一个按钮（比如右上角的菜单），看它打开了什么，按返回。不要在 Bing 上搜索。
  3. 浏览器里输入 `http://127.0.0.1:8791/web-test/`（带 `http://`）。点「Form and image」（链接）。表单页上：点文字框（灰字「Text」）；点它右边的空白处；点下拉框（「One」），在系统菜单里选「Two」；点「OK」（它前面的小方框或这两个字）；点「Send」按钮；看选项菜单 › 地址栏里的网址，按返回。
  4. 在表单页上长按一次（选项菜单出来，按返回关掉），上下拖一次，往左划一次。
  5. 取日志：`ssh root@172.16.42.1 "grep -e 'touch:' -e 'web view' -e 'web process' /run/phone/shell.log" > webtap-shell.log`；`ssh root@172.16.42.1 cat /run/phone/webview.log > webtap-webview.log`。
- 应该：点哪个就是哪个，一下就够，不用再按别的键。第 2 步点搜索框时蓝色的焦点框在搜索框上，光标在框里点的地方；点旁边的空白处焦点框没了；链接打开那一页；按钮打开它的东西（菜单）。第 3 步「Form and image」打开表单页（标题「Kario form test」）；文字框拿到焦点、光标在框里；点它右边空白处焦点框没了；下拉框弹出系统菜单，选完写着「Two」；复选框勾上；点「Send」以后页面重新载入，地址栏里的网址带 `?q=&pick=Two&ok=on`。第 4 步长按出选项菜单；上下拖网页跟着手指滚（合了 §14.115 以后的镜像；以前的最多动几个像素）；往左划焦点框移到下一个控件（和以前一样）。`webtap-shell.log` 里每点一下网页一行 `touch: tap at X,Y on the web page com.phone.browser/page/page: x,y of its 1026x1892`，x 在 0–1025、y 在 0–1891；`webtap-webview.log` 里同一下有 `phone-webview: view N: tap at x,y` 和 `phone-webview: view N: the tap came down on <…>`：搜索框是 `<textarea>` 或 `<input type=search>`，链接 `<a>`，按钮 `<button>`、`<a>` 或 `<div>`，表单页的文字框 `<input type=text>`、下拉框 `<select>`、复选框 `<input type=checkbox>`，空白处 `<…>, nothing a key presses`。
- 记到：本节（日期、镜像、每一步点到的和没点到的，点偏了的写偏到了哪里）；[10](10-keyboard-interaction-model.md) §2.1 表里「点网页」那一行和 [14](14-tui-route-and-app-framework.md) §5「交互」的「**未上真机**」换成结果；中文和英文一起改。点了没反应、或点到了旁边的东西：马上截图（`ssh root@172.16.42.1 phone-dev screenshot > webtap.png`），连同两份日志里那一下的几行交给机主（Shell 那行的 `X,Y` 是手指在屏幕上点的地方，`x,y` 是换算到网页画面上的点，`the tap came down on` 后面是网页说点在了什么上；只有 `tap at`、没有 `the tap came down on` 也要写上）。
- 不要：在网页上登录账号、搜私人的东西；把 `webview.log` 里和这次无关的网址发出来（先删掉）；拿这一项判断网页文本框的屏幕键盘和打字（那是 §14.113）。

### 14.113 网页里的文本框：屏幕上的键盘出来，字写进去，键盘跟着框的种类（报告 018 §7.1 和它 11:06 的补充；2026-12-14；宿主机测试 ✓；**未上真机**）

报告 018：6T 上点必应首页的搜索框，屏幕上的键盘不出来；`shell.log` 里那几行 `keypad: "email"` 是浏览器首页的地址栏（它用邮箱的全键盘），不是网页里的框。以前网页只报方向键的焦点框所在的文本框，必应的搜索框是页面自己的脚本给的焦点，Shell 不知道。改了以后（[10](10-keyboard-interaction-model.md) §2.1「网页里的文本框」，[14](14-tui-route-and-app-framework.md) §5「表单」）：页面里哪个文本框拿到焦点（点它、页面的脚本、焦点框走到它上面），键盘就照它的种类出来，打的字写进它，OK 先上屏、再按一次提交（搜索框里没在拼时一下就提交）；焦点离开、页面换到下一页，键盘收起；返回先收起键盘、页面不动。手指点网页点不点得到那个框，是报告 018 里「点网页没反应」那一项（另一个改动，和这一项同一批合进来）；点不到时在页面上往左划（等于 →），焦点框一格一格往后走，走到文本框上键盘也该出来。Shell 的日志里每换一个框一行 `web view com.phone.browser/page/page: a text field ("email") has the page's focus`，离开时 `… no text field has the page's focus`；键盘每换一种样子一行 `keypad: "email"`，收起时 `keypad: ""`。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16），不接蓝牙键盘；连着 Wi-Fi；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）；手机上 `curl -s http://127.0.0.1:8791/web-test/form/ | grep -c 'type="email"'` 打出 1（打出 0 的镜像还没有新的测试页：第 4–7 步跳过）。
- 跑：
  1. 记下时间：`date '+%F %T'`；记下镜像：`head -n 1 /usr/share/phone/source.txt`。
  2. 浏览器的地址栏打开 `http://127.0.0.1:8791/web-test/`，点链接「Form and image」：四个色块的图和表单。
  3. 点「Text」框，看键盘；用拼音打「键盘」（`jianpan`，选「键盘」）；按 OK，再按 OK。
  4. 往下滚到「Search」框，点它；点键盘上写着现在的输入法的那个键换到英文，打 `kario`；按 OK，再按 OK。
  5. 依次点「E-mail」「Web address」「Phone」「Number」「Code」「Note」，每个框看一眼键盘；在「E-mail」里打 `me@kario.cn`。
  6. 点「Focus the e-mail field」按钮，看键盘。
  7. 键盘出着时按一次返回（点标题栏，或从边缘划进来），看键盘和页面；点一下「E-mail」框；再按两次返回。
  8. `grep -e 'keypad: "' -e 'text field' /run/phone/shell.log | tail -60 > /tmp/web-keys-local.log`。
  9. 地址栏打开 `bing.com`，等首页画出来；点搜索框，看键盘；打 `kario 键盘`（英文打 `kario`、空格键，换到拼音打 `jianpan` 选「键盘」）；按 OK，再按 OK；等结果页，看键盘。
  10. 在结果页上按返回，回到必应首页；点搜索框；按一次返回，看键盘和页面；再按一次返回。
  11. `grep -e 'keypad: "' -e 'text field' /run/phone/shell.log | tail -60 > /tmp/web-keys-bing.log`；电脑上取回这两个文件和整个 `shell.log`：`scp 'root@172.16.42.1:/tmp/web-keys-*.log' root@172.16.42.1:/run/phone/shell.log .`。
- 应该：第 3 步是全键盘（最下面一行有写着输入法的键和 `,`），打的字在框里，第一个 OK 上屏，第二个 OK 提交表单：页面重新载入，图下面一行「Sent: pick=One, q=键盘」。第 4 步也是全键盘，第二个 OK 后图下面是「Sent: s=kario」。第 5 步「E-mail」是邮箱的全键盘（最下面一行有 `@` `_`），「Web address」是网址的（`/` `.com`），「Phone」是号码的九宫格（有 `*` `#`），「Number」「Code」是只有数字的九宫格，「Note」是全键盘；`me@kario.cn` 原样在框里（没有全角字，没有大写）。第 6 步键盘换成邮箱的全键盘，焦点框到了「E-mail」上：这是页面的脚本给的焦点，和报告 018 里必应的一样。第 7 步第一次返回键盘收起，页面不动（还在这一页）；点「E-mail」键盘又出来，表单不提交；后两次返回：第一次收起键盘，第二次在页面里退回上一页（图下面是「Sent: pick=One, q=键盘」；那一页是从「Search」框提交走的，从缓存回来时焦点还在那个框上，键盘又出来是对的）。第 8 步的文件里点到的框换了种类就有一行 `a text field ("…") has the page's focus`，括号里先后是 text、search、email、url、tel、number、text、email（「Number」「Code」都是 number，接连点只有一行；中间可能夹着 `no text field has the page's focus`），跟着 `keypad: "qwerty"`、`"email"`、`"url"`、`"phone"`、`"digits"` 这样的行；提交、返回收起时 `keypad: ""`；页面里没有框拿着焦点时没有 `keypad: "email"`（开浏览器、打网址时那几行是浏览器的地址栏）。第 9 步点了搜索框几秒内出全键盘（必应的搜索框是 `<textarea>` 时日志的种类是 text），打的字在框里，必应列出联想；第二个 OK 后出结果页，结果页一开始载入键盘就收起，不等它画完（结果页自己把焦点给了搜索框时键盘又出来：记下）。第 10 步返回收起键盘，页面还在必应首页；第二次返回才退回上一页。
- 记到：本节的「**未上真机**」；第 3–7、9、10 步各对不对、键盘是哪一种（拍照）；框是点到的还是往左划到的；第 9 步第二个 OK 以后必应没出结果页的话记下来（`<textarea>` 里的 OK 只给页面发回车键事件，提交是必应自己的脚本做的）；第 8、11 步的两个文件和 `shell.log` 交给机主；中文和英文一起改。
- 不要：在测试的框里打真的邮箱、电话号码；登录必应账号；发出带别的网址的日志（`shell.log` 里打开过的网址先删掉和这次测试无关的）。

### 14.114 拖光标跟着手指走过的字：光标不压字，比框长的字拖到头会滚（2026-12-14，第 019 轮；单元测试 ✓；**未上真机**）

报告 018：6T 上拖 0.7–2.4 秒光标才走 4–15 个字，光标还压着字。[10](10-keyboard-interaction-model.md) §2.1：现在 phone-paint 在排版里报输入框的每条字缝画在哪（[23](23-renderer-protocol.md) §3 的 `chars`），Shell 把光标放到离手指最近的字缝上，和手指一直隔着手指落下时它们隔的那一段；拖过框的两头、外面还有字时字滚过来，手指停在外面就每 50 ms 再滚一个字。光标画成字缝正中的一条细线（6T 上 3 个物理像素）。要看的：真机上光标跟得上手指、落在手指停的地方，看得见、不压字，长的字滚得动、停得住。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16）；设置里的大字号、粗体文字都关着；能拍近照的另一部手机；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）。
- 跑：
  1. 短信 › 新信息，点「短信内容」那一行，用屏幕上的全键盘打 `hello world kario`。拍一张输入框的近照。
  2. 手指按在输入框里光标右边一厘米左右（框里空着的地方），慢慢往左拖过 `kario` 这五个字母那么宽，停一下（不松手），再往右拖回两个字母那么宽，松手。
  3. 手指再按在光标右边一厘米，半秒以内往左快拖，要让光标停在 `world` 的 `w` 前面，一停就松手。
  4. 接着打 ` the quick brown fox jumps over the lazy dog 0123456789`，让字比框长（开头滚到框外面）。手指按在框的中间，往左拖到框的左边、停在那里，看着字滚，滚到开头为止；不松手，往右拖回字的中间，再拖到框的右边停住，滚到末尾为止，松手。
  5. 换成拼音，打「你好世界」，手指按在光标右边一厘米，往左拖过两个汉字那么宽，松手。
  6. 设置 › 显示与亮度 › 大字号打开，回到短信，重做第 2 步；做完把大字号关上。
  7. 电脑上：`journalctl -u phone-display --no-pager | grep 'touch: drag' | tail -8`。
- 应该：第 1 步光标是字后面一条细竖线，和 `o` 之间看得见空隙，不压着 `o`；第 2 步光标一直在手指左边一厘米左右，手指走一个字母它走一个字母，停时落在两个字母之间，往左五个字母停在 `k` 前面，往回两个停在 `r` 前面（`ka|rio`）；第 3 步手指停时光标就在它左边一厘米，松手以后不再动，离 `w` 前面差一个字以内（拖一次就到，不用拖好几次）；第 4 步停在左边时字往右滚、光标一个字一个字往左（大约一秒 20 个字），滚到开头就停，回到字上时光标在手指左边那一段、不跳，拖到右边停住时滚到末尾就停；第 5 步光标往左走两个汉字（`你好|世界`）；第 6 步和第 2 步一样，字大了，光标照样跟着；第 7 步每一次拖动一行，结尾是 `as drawn`（第 2 步的是 `the caret -3 characters, to 14 of 17 as drawn`）。
- 记到：本节（日期、镜像、第 1 步的近照、第 7 步的几行日志、每一步和上面不一样的地方：光标慢了还是快了、差了几个字、哪里压着字）；[10](10-keyboard-interaction-model.md) §2.1 2026-12-14 那一段的「**未上真机**」换成结果；中文和英文一起改。第 7 步的行没有 `as drawn` 的，说明镜像里的 phone-paint 不报 `chars`，写下来，其余几步就不用跑了。
- 不要：在浏览器的网页输入框里试（没改，光标只在末尾）；在日期、时间框里试（照旧一格一格地挪）；手指从屏幕左边缘或右边缘开始拖（那是返回）。

### 14.115 用手指滚动网页：上下拖跟着手指，松手甩出去，页面里自己能滚的框（报告 018 §7.1；2026-12-14，第 019 轮；容器里的 WebKit 和宿主机测试 ✓；**未上真机**）

报告 018 §7.1：不接键盘的 6T 上手指滚不动网页，`shell.log` 里 12 次上下拖都是 `scroll drag … stopped at 5`（或 `0`）：拖的是 Shell 的正文，它只比网页高 5 个像素，网页自己不动。现在（[10](10-keyboard-interaction-model.md) §2.1「上下拖网页」）：在网页上上下拖，网页跟着手指走；松手时手指还在动就甩出去、慢慢停下（和设置里的长列表一样），甩的时候手指按下（哪里都行）就停住，这一下不算点；手指下面是页面里自己带滚动条的一块时先滚那一块，它到头了再滚页面；Shell 的正文不再动。往旁边划照旧是 ← →（焦点框走到下一个或上一个控件，机主的决定）；点网页（§14.112）、长按（选项菜单）、按键都不变。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16），不接蓝牙键盘；连着 Wi-Fi，`bing.com` 打得开（§14.29）；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）；手机上 `curl -s http://127.0.0.1:8791/web-test/scroll/ | grep -c 'Box line 40'` 打出 1（打出 0 的镜像还没有滚动的测试页：第 5 步换成 `http://127.0.0.1:8791/web-test/form/`，框的那几句跳过）。
- 跑：
  1. 记下时间和镜像：`ssh root@172.16.42.1 "date '+%F %T'; head -n 1 /usr/share/phone/source.txt"`。
  2. 浏览器里输入 `bing.com`，搜 `kario`（打字照 §14.113），等结果页画出来。手指按在结果上，慢慢往上拖大约半屏，停住一秒再抬手；再慢慢往下拖回来，停住再抬手。
  3. 在结果页上快快地往上划一下（甩），看页面接着走、慢慢停下；再甩一次，页面还在走的时候用手指按住一下再抬起。一直甩到页面底下，再往上甩一次。
  4. 往左划一次，看焦点框；点结果页上的一个链接，页面打开以后按返回。
  5. 浏览器里输入 `http://127.0.0.1:8791/web-test/scroll/`（带 `http://`）。右上角黄底的字写着页面和框各滚了多少（CSS 像素）。在编号的行上慢慢往上拖，看右上角的 `page` 跟着变；甩一次。滚回顶上，手指按在蓝框（「Box line」那些行）里往上拖，看动的是框里的行：`box` 变、`page` 不变；一直拖到框里最后一行「Box line 40」出来，松开，再在框里往上拖一次，看这回动的是页面。
  6. 取日志：`ssh root@172.16.42.1 "grep -e 'touch:' -e 'web view' /run/phone/shell.log" > webscroll-shell.log`；`ssh root@172.16.42.1 cat /run/phone/webview.log > webscroll-webview.log`。
- 应该：第 2 步页面跟着手指走，手指停在哪页面停在哪，抬手不再动；往下拖回来回到原处附近；标题栏、软键栏不动。第 3 步甩出去的页面接着走一段、越来越慢地停下（一两秒），按住就当场停住，这一下不打开链接；到底以后页面不再动。第 4 步往左划焦点框移到下一个链接（和以前一样），点链接打开那一页。第 5 步 `page` 跟着拖动变；在框里拖时只有 `box` 变；框到头以后再拖，`page` 变。`webscroll-shell.log` 里每次拖（不是每动一下）一行 `touch: drag +0 × -… px in … ms from the body on the web page com.phone.browser/page/page: scrolled the page by N px`（N 是网页画面的像素，6T 上一个逻辑像素 4.5 个；往上拖是正的），甩出去的后面有 `, flung at … px/s`，被按住的再加 `; stopped by a finger`；没有 `scroll drag … stopped at 5` 了。`webscroll-webview.log` 里同一次拖（连同甩）一行 `phone-webview: view N: scroll by 0,N`，数和 Shell 那行一样。
- 记到：本节（日期、镜像、每一步对不对：跟不跟手、甩得自然不自然、停不停得住、框是不是先滚）；[10](10-keyboard-interaction-model.md) §2.1 表里「上下拖网页」那一行和 [14](14-tui-route-and-app-framework.md) §5「交互」里上下拖网页那句的「**未上真机**」换成结果；中文和英文一起改。拖了不动、动得不对、甩得太远或太近、一顿一顿的：记下是哪一步，把两份日志里那一次的几行交给机主（Shell 那行和 `webview.log` 那行的数对得上、页面却没动，是 WebKit 那边的事；Shell 那行是 `nothing (not on a web page's picture)`，是手指落在了网页画面旁边）；觉得甩出去的快慢、停下来的快慢不像手机，也写下来（规则和设置里的长列表是同一套，要改两处一起改）。
- 不要：在网页上登录账号、搜私人的东西；把 `webview.log` 里和这次无关的网址发出来（先删掉）。

### 14.116 系统服务的看门狗：卡满一分钟的服务由 systemd 结束、拉起，平时从不结束谁（2026-12-15，第 019 轮；单元测试 ✓，QEMU ✓（九个里的七个）；**未上真机**）

[17](17-app-sandbox.md) §5.6「系统服务卡住：systemd 的看门狗」「telephonyd 的看门狗」：以前只有 Shell 有看门狗（§14.10「Shell 的看门狗」），别的服务卡住（死锁、一次进了 TEE 不回来的调用）就一直卡着，进程和套接字都在、没人回答，直到手机重启。现在九个常驻服务的单元写 `WatchdogSec=60s`、`TimeoutAbortSec=10s`：`phone-audiod`、`phone-displayd`、`phone-imed`（输入法）、`phone-keystored`、`phone-mediad`、`phone-nfcd`、`phone-pushd`、`phone-smsd`（Go 的 `sdwatch`）和 `phone-telephonyd`（它的事件循环）。每个服务只在它的请求或循环走过的地方喂，每 15 秒一次；卡满一分钟，systemd 发 SIGABRT（Go 的服务把每个 goroutine 的调用栈写进 journal），10 秒还没结束就 SIGKILL，1 秒后拉起。QEMU 上（2026-12-14，[13](13-prototype.md) 的「系统服务的看门狗（设备）」「系统服务卡住（设备）」）查过七个：displayd、nfcd、pushd、smsd 开机就起，keystored、mediad、输入法靠套接字起，跑满一分钟照常喂；故意停住的 smsd 在最后一次喂过 1 分 0 秒后被结束，journal 里有 20 个 goroutine 的调用栈，失败一秒后拉起。audiod 在自测开机里被单元的条件关着，telephonyd 的看门狗是那几次运行之后才合并的：这两个在 systemd 下喂不喂，只有单元测试管。要看的：真的 6T 上（真的声卡、基带、闪存，熄屏挂起再唤醒）九个服务平时从不被看门狗结束；故意卡住的 smsd 一分钟后被结束、拉起，用户只看到短信晚到一会儿。充电模式、工厂模式的两个单元（`phone-charger`、`phone-factory`）也有看门狗，这里不看。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16）；插着能收发短信的卡；另一部手机（B）；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）。开机以后照平时用十几分钟，让按需起的服务都起来过：打一个电话，发一条短信，放一首歌，拍一张照片，在通讯录的搜索框里用拼音打几个字；中间拔掉 USB、熄屏放 5 分钟（插着 USB 时 `phone-bringup-awake` 不让它睡），再按电源键点亮、插回 USB。这个镜像上还收不到短信的话（§14.66），第 3、4 步里 B 发的那条跳过，其余照做。
- 跑：
  1. 记下时间和镜像：`date '+%F %T'; head -n 1 /usr/share/phone/source.txt`。看睡过没有：`journalctl -b | grep -c 'PM: suspend entry'`。
  2. 九个单元的看门狗，和这次开机里有没有谁被它结束过：

     ```
     for u in audiod displayd imed keystored mediad nfcd pushd smsd telephonyd; do
       systemctl show -p Id -p ActiveState -p MainPID -p WatchdogUSec -p TimeoutAbortUSec -p NRestarts -p Result phone-$u.service; echo
     done > /tmp/svc-watchdog.txt; cat /tmp/svc-watchdog.txt
     journalctl -b -q -o short-precise _PID=1 | grep -e 'Watchdog timeout' -e "result 'watchdog'"
     ```
  3. 故意卡住 smsd（不在通话中，闹钟不会在这几分钟里响）：

     ```
     p=$(systemctl show -p MainPID --value phone-smsd.service); echo $p; date '+%F %T'
     kill -STOP $p
     ```
     停住以后马上让 B 给 6T 发一条短信（随便几个字）；6T 上打开短信应用，看会话列表；回到待机界面，开一下设置、通讯录，按几下键。从 `kill` 起等 75 秒。
  4. 75 秒后（`<时间>` 是第 3 步打出的时间）：

     ```
     systemctl show -p MainPID -p ActiveState -p NRestarts -p Result phone-smsd.service
     journalctl -b -u phone-smsd --since '<时间>' --no-pager -o short-precise > /tmp/smsd-hang.txt
     grep -e 'Watchdog timeout' -e 'SIGABRT' -e 'Main process exited' -e "result 'watchdog'" -e 'Scheduled restart job' -e 'Started' /tmp/smsd-hang.txt
     grep -c 'goroutine [0-9]* \[' /tmp/smsd-hang.txt; grep -c sdwatch /tmp/smsd-hang.txt
     journalctl -b -u phone-smsd --no-pager | grep pending | tail -3
     ```
     6T 上再看短信应用和通知；给 B 回一条短信，问 B 收到没有。最后 `systemctl reset-failed phone-smsd.service; systemctl show -p MainPID -p ActiveState -p NRestarts phone-smsd.service`。
  5. 取回：`scp root@172.16.42.1:/tmp/svc-watchdog.txt root@172.16.42.1:/tmp/smsd-hang.txt .`，加上第 1、2、4 步屏幕上打出的。
- 应该：
  - 第 1 步的数不是 0（睡过）。第 2 步九个单元都是 `WatchdogUSec=1min`、`TimeoutAbortUSec=10s`；displayd、nfcd、pushd、smsd、telephonyd 是 `active`（开机就起）；keystored（Shell 开机时就连它）和准备里用过的 audiod（放歌）、mediad（拍照）、imed（打字）也是 `active`；没人用过的靠套接字起的服务可以是 `inactive`、`MainPID=0`，不算错。每个都是 `NRestarts=0`、`Result=success`。journal 那条命令什么也不打：用了十几分钟、睡过一次，没有一个服务被看门狗结束（nfcd 跑稳一分钟后让 systemd 重新计数，它早先重启过只在 journal 里看得出，所以两样都要看）。
  - 第 3 步：短信应用的会话列表约 15 秒后写「短信暂时读不出来，稍后会自己显示。」（不写「没有短信」）；B 发的那条这时不出来；设置、通讯录、按键、转场照常。
  - 第 4 步：`MainPID` 是新的，`active`，`NRestarts=1`，`Result=success`。`/tmp/smsd-hang.txt` 里依次有 `Watchdog timeout`（停住以后 45 到 60 秒：停住前最后一次喂最多早 15 秒）、systemd 发 `SIGABRT` 的那行和 Go 打的 `SIGABRT: abort`、`Main process exited, code=exited, status=2`、`Failed with result 'watchdog'`、约 1 秒后 `Scheduled restart job, restart counter is at 1`、`Started phone-smsd.service`。goroutine 的行有好几行（QEMU 上 20 个），`sdwatch` 至少一行。会话列表自己出来；B 发的那条出来一次（不是两条，也不是没有），有通知；`grep pending` 那行是新进程从 telephonyd 接回的。B 收到 6T 回的那条。`reset-failed` 以后 `NRestarts=0`，`MainPID` 不变，还是 `active`。除了短信晚到，6T 上什么也没变。
- 改不改：第 2 步有服务不是 `1min`：交上 `systemctl cat phone-<服务>.service`（镜像早于这一项，或者单元被改了）。第 2 步 journal 那条打出了行：哪个服务、什么时候，交上它这次开机的整个 journal（`journalctl -b -u phone-<服务> --no-pager > /tmp/<服务>.txt`），SIGABRT 后的调用栈说出它卡在哪，是真的卡住还是喂得不对（后者要改，[17](17-app-sandbox.md) §5.6 的「喂晚了时各服务卡在什么上」对一遍）。第 4 步两分钟后还是原来的 `MainPID`，`ps -o stat= -p $p` 是 `T`：看门狗没有动它，`kill -CONT $p`，交上第 2 步的输出和 `systemctl cat phone-smsd.service`。B 的那条没出来或出来两条：交上 `/tmp/smsd-hang.txt` 和 `journalctl -b -u phone-telephonyd --no-pager | grep -i sms | tail -20`。
- 记到：本节（日期、镜像、第 2 步的 `/tmp/svc-watchdog.txt`、第 4 步 grep 出来的几行和两个数、每一步和上面不一样的地方）；[17](17-app-sandbox.md) §5.6「系统服务卡住：systemd 的看门狗」和「telephonyd 的看门狗」的「**未上真机**」换成结果；中文和英文一起改。
- 不要：停住 telephonyd、keystored、displayd 来试（停着的一分钟里打不了电话、紧急电话也不行，锁屏的 PIN、屏幕跟着卡住）；在通话中做第 3 步；贴号码和短信内容（`smsd-hang.txt` 和 telephonyd 日志里的号码换成 `<number>`）。

### 14.117 audiod 崩溃后正在放的视频自己接着有声音、画面接着走（2026-12-15；单元测试 ✓、开发机自测 ✓；**未上真机**）

[20](20-audio.md) §4.1：audiod 崩溃时视频的声音跟着没了；画面的时钟跟着 audiod 放走的声音，也停住，以前要跳转一次（← →、数字键）才接着放。现在新的 audiod 起来以后，Shell 在它上面给视频的声音开一路新的流，从画面停下的地方接着放；暂停着的视频新的流也暂停着，按播放才出声；放完的视频不开。开发机上的单元测试和自测（「系统服务被杀（放视频时的 phone-audiod）」）用的是假的或开发机上的 audiod；要看的：6T 上（真的声卡、mediad 和 ffmpeg）声音和画面一两秒内自己接着走、对得上，暂停的、放完的不出声。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16）；电脑经 USB 往「视频」里拷一段带声音、至少一分钟长的视频（[27](27-usb-typec.md) §3.1；有人说话或有节拍的最好，看得出声音和画面对不对得上）；扬声器开着，媒体音量听得清；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）。
- 跑：
  1. 记下时间和镜像：`date '+%F %T'; head -n 1 /usr/share/phone/source.txt`。
  2. 图片：打开那段视频，放 15 秒左右。电脑上 `systemctl kill -s SEGV phone-audiod`；看着进度那一行（「0:15 / 1:30」这样的），听着；等 `systemctl is-active phone-audiod` 打出 `active`，再看着、听着放 15 秒。
  3. 按 OK 暂停（中键变成「播放」），记下进度；电脑上 `systemctl kill -s SEGV phone-audiod`；等 audiod 又是 `active`，再等五秒；按 OK 播放。
  4. 按 9 跳到 90%，等它放完（写「播放完毕」，中键「重播」）；电脑上 `systemctl kill -s SEGV phone-audiod`；等 audiod 又是 `active`，再等五秒；按 OK 重播，听几秒；按返回。
  5. 电脑上：`journalctl -u phone-display --no-pager --since '<第 1 步的时间>' | grep -e 'sound again' -e 'plays without sound' -e 'video .*refused'`。
- 应该：第 2 步杀掉后声音没了，画面和进度停住，一两秒内不用按键自己从停下的地方接着放，有声音，声音和画面对得上（停下那里可能跳过一点点，不重复）；之后进度一直走。第 3 步杀掉以后、audiod 起来以后都没有声音，画面和进度停在暂停的地方；按播放从那里接着放，有声音。第 4 步杀掉以后没有声音，还是「播放完毕」；按重播从头放，有声音。第 5 步正好两行 `com.phone.gallery: video <视频的 ID> (play<N>): sound again as a<K>.<词> from <进度>, audiod restarted`：第一行的进度在第 2 步杀掉时的进度附近（比如 `15.2s`），第二行是第 3 步暂停的地方；第 4 步没有这样一行（放完的不开）；没有 `plays without sound`，没有 `refused`。
- 记到：本节（日期、镜像、第 5 步打出的行、每一步和上面不一样的地方：停了几秒、声音和画面差多少、有没有重复或跳过一段）；[20](20-audio.md) §4.1 这一段后面写上真机的结果；中文和英文一起改。画面一直停着，或者接着走了却没有声音：交上 `journalctl -u phone-display -u phone-mediad -u phone-audiod --no-pager --since '<第 1 步的时间>' > /tmp/video-audiod.txt`。
- 不要：通话中、闹钟响着时杀 audiod；放别人的视频试。

### 14.118 phone-camerad 拆成两个后端以后，6T 的相机照旧（2026-12-15；单元测试 ✓；**未上真机**）

[24](24-sku-framework.md) §8.10.4 相机一行：phone-camerad 的 libcamera 代码原样搬进了 `camerad/src/libcamera.cpp`，放在一个后端接口后面；旁边多了一个走厂商相机 provider 的 `hal` 后端，只有板子写了 `camera = "hal"` 才用。6T 的板子文件没写，镜像也不编进 `hal` 后端（菜谱的 `PACKAGECONFIG` 默认没有 `hal`），所以 6T 上应该和 §14.35 一模一样。开发机上测了新的接口、搬过去的代码能编译、mediad 的命令行；要看的：6T 上取景、拍照、扫码、前置都没变。

- 准备：装着合并这一项以后构建的、带 kario-bsp 相机部分的镜像的 6T（§14.16、§14.35）；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）。
- 跑：
  1. 记下时间和镜像：`date '+%F %T'; head -n 1 /usr/share/phone/source.txt`。
  2. 板子选的后端：`grep -c '"camera"' /usr/share/phone/sku.json`。
  3. `systemctl restart phone-mediad`，然后 `journalctl -u phone-mediad -b | grep camera`。
  4. 照 §14.35 第 4 到 6 步做：取景、对焦、拍照、扫码、视频通话的前置画面。取景框开着时：`tr '\0' ' ' < /proc/$(pgrep -f phone-camerad | head -n 1)/cmdline; echo`。
  5. 没编进的后端：`/usr/lib/phone/bin/phone-camerad --backend hal --list; echo "exit $?"`，再 `/usr/lib/phone/bin/phone-camerad --list`。
- 应该：第 2 步打出 `0`（6T 用默认的 libcamera）。第 3 步和 §14.35「应该」第 3 条一样，三行 `camera: front imx371 (...)`、`camera: back imx519 (...)`、`camera: back imx376 (...)`，名字前面没有 `hal:`。第 4 步和 §14.35「应该」第 4 到 6 条一样（画面朝上、颜色、对焦、照片 1200×1600、读出二维码、前置是 imx371）；命令行里有 `--camera`、`--size 1200x1600`、`--fps 15`，没有 `--backend`。第 5 步第一条什么也不列、打出 `exit 0`；第二条列出三个摄像头，和第 3 步的一样。
- 记到：本节（日期、镜像、和上面不一样的地方）；[24](24-sku-framework.md) §8.10.4 相机一行后面写上 6T 照旧没有；中文和英文一起改。哪一步和 §14.35 不一样：交上 `journalctl -u phone-mediad -b --no-pager > /tmp/camerad-split.txt` 和第 5 步的输出，照 §14.35「记到」分清是哪一段。
- 不要：在 6T 上改板子文件试 `hal` 后端（6T 没有厂商的相机 provider，也没编进它）；mediad 开着摄像头时跑 `cam`。

### 14.119 系统服务换成各自的用户以后的 6T：各自以谁运行，基带、声卡、屏幕还认不认它们（2026-12-15，第 019 轮；QEMU ✓；**未上真机**）

[17](17-app-sandbox.md) §5.8：2026-12-15 起六个常驻服务不再以 root 运行：phone-smsd（用户 9800）、phone-imed（9801）、phone-telephonyd（9802，只留 `CAP_KILL`，给 ModemManager 发信号用）、phone-nfcd（9803；6T 上只有板子的附加配置给的 `CAP_NET_ADMIN`，§14.34）、phone-audiod（9804，在 `audio` 和 phone-telephonyd 两个组里）、phone-displayd（9805，在 `video` 组里）；audiod 和 displayd 的边界集是空的，设备策略只让它们碰声卡和 DRM 卡的节点；ModemManager 只接受 root 和 phone-telephonyd 的方法调用（它的 D-Bus 策略）；libqmi 的 qmi-proxy 除了 root 也给 phone-telephonyd 服务；telephonyd 的套接字和紧急号码搬进了 `/run/phone/telephony/`，`/run/phone/telephonyd.sock` 留一个链接。写这一项时 keystored、mediad、pushd 还是 root（它们的步骤在后面，§5.8 的表）。这些在 QEMU 上都过了（servicepaths 测试，自测的电话、声音、显示、NFC 用例），可 QEMU 没有基带，也没有真的声卡和屏幕；6T 上一样都没跑过。那里少了哪个权限，表现是服务起不来、反复重启，或者悄悄地没有 IMS 注册、通话没声音、刷新率读不出来，本轮的通话、短信、视频各项就会把它当成自己的失败报上来：所以这一项放在最前面，刷完机马上做。

- 准备：装着本轮开发镜像的 6T（§14.16），插着 SIM；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）；10 分钟。第 1 步之前在设置 › 声音里放一下铃声（audiod 按需才起），在联系人的搜索框里打一个字（输入法也是）。
- 跑：
  1. 镜像、失败的单元、每个服务以谁运行：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt; systemctl --failed --no-legend
     for u in smsd imed telephonyd nfcd audiod displayd keystored mediad pushd; do
       p=$(systemctl show -p MainPID --value phone-$u.service)
       echo "== phone-$u $(systemctl is-active phone-$u.service) pid $p restarts $(systemctl show -p NRestarts --value phone-$u.service)"
       [ "$p" = 0 ] || grep -E '^(Uid|Groups|CapEff|CapBnd)' /proc/$p/status
     done > /tmp/svc-users.txt; cat /tmp/svc-users.txt; getent group audio video
     ls -l /run/phone/telephonyd.sock /run/phone/telephony/ /run/phone/keystored.sock /dev/dri/card0 /dev/snd/
     ```
  2. ModemManager 的策略，telephonyd 关于 ModemManager、qmi-proxy 和紧急号码说了什么：

     ```
     for u in phone-smsd phone-telephonyd; do
       systemd-run --pipe --wait -q -p User=$u busctl --system call org.freedesktop.ModemManager1 /org/freedesktop/ModemManager1 org.freedesktop.DBus.Peer Ping; echo "$u: exit $?"
     done
     systemctl show -p Environment ModemManager.service; cat /run/phone/telephony/emergency-numbers
     journalctl -b -u phone-telephonyd --no-pager | grep -e 'ModemManager is up' -e 'IMS (VoLTE) registration' -e 'emergency numbers' -e 'signalling ModemManager' -e 'does not take SIGUSR1'
     ```
  3. 按电源键（息屏），等 15 秒，再按一下；再跑一次第 2 步的 `journalctl` 那一行，和 `journalctl -b -u phone-displayd --no-pager | grep 'panel '`。
  4. 这个内核执不执行 systemd 的设备策略（`CONFIG_CGROUP_BPF`）：在写了 `DevicePolicy=closed` 的单元里打开一个没有驱动的节点：

     ```
     mknod -m 0666 /dev/kario-devtest c 1 254
     systemd-run --pipe --wait -q -p DevicePolicy=closed head -n 1 /dev/kario-devtest; rm /dev/kario-devtest
     ```
  5. 六个服务这次开机的日志：`journalctl -b --no-pager -u phone-smsd -u phone-imed -u phone-telephonyd -u phone-nfcd -u phone-audiod -u phone-displayd | grep -i -e 'permission denied' -e 'operation not permitted' -e 'access denied' -e 'rejected'`；然后做 §14.81 的第 7 步（SIM 的逻辑通道，`/run/phone/uicc.sock`）。
  6. 取回：`scp root@172.16.42.1:/tmp/svc-users.txt .`，加上第 1 到 5 步屏幕上打出的。
- 应该：
  - 第 1 步：`systemctl --failed` 列出的没有 img-018 没列过的；`/tmp/svc-users.txt` 里每个 `Uid:` 行是它那个用户的号码，四遍：phone-smsd 9800（`Groups:` 9800 9802），phone-imed 9801（9801），phone-telephonyd 9802（9802；`CapEff` 和 `CapBnd` 是 `0000000000000020`），phone-nfcd 9803（9802 9803；`CapEff` 和 `CapBnd` 是 `0000000000001000`），phone-audiod 9804（`audio` 的号码、9802、9804；`CapEff` 和 `CapBnd` 是 0），phone-displayd 9805（`video` 的号码、9805；`CapEff` 和 `CapBnd` 是 0）；phone-smsd 和 phone-imed 的 `CapEff` 也是 0；phone-keystored、phone-mediad、phone-pushd 是镜像那棵树的 [17](17-app-sandbox.md) §5.8 给它们的用户（写这一项时三个都还是 root，`Uid: 0`）；个个 `active`、`restarts 0`（按套接字起的、还没人用过的可以是 `inactive`、`pid 0`，没拍过照时的 mediad 就是）。`/run/phone/telephonyd.sock` 是指向 `telephony/telephonyd.sock` 的链接，那个套接字是 `srw-rw----` phone-telephonyd phone-telephonyd，`emergency-numbers` 是 `-rw-r--r--`；`keystored.sock` 是 `srw-rw----` root phone-pushd；`card0` 在 `video` 组，`/dev/snd` 下的节点在 `audio` 组。
  - 第 2 步：phone-smsd 的调用被拒（`Call failed:`，带 `Rejected send message` 或 `Access denied`，退出码不是 0）；phone-telephonyd 的什么也不打、`exit 0`。`Environment=` 里有 `MM_EMERGENCY_NUMBERS_FILE=/run/phone/telephony/emergency-numbers`，文件里一行一个号码。telephonyd 的日志有 `ModemManager is up`、带着状态的 `IMS (VoLTE) registration: `（不是 `registration unknown`，那是 qmi-proxy 不给它服务）和一行 `emergency numbers`；没有 `signalling ModemManager`，没有 `does not take SIGUSR1`。
  - 第 3 步：还是没有 `signalling ModemManager`、没有 `does not take SIGUSR1`（息屏、亮屏就是给 ModemManager 发 `SIGUSR1`、`SIGUSR2`，只有失败才写日志）；displayd 有一行 `panel kms:…, rates [60], at 60 Hz`，是以 phone-displayd 读出来的（§14.2）。
  - 第 4 步：`Operation not permitted`：这个内核上设备策略管用。`No such device or address`：不管用（没有 `CONFIG_CGROUP_BPF`），audiod 和 displayd 的设备策略在 6T 上什么也不做；不算本轮失败，但要记下来。
  - 第 5 步：什么也没有。§14.81 第 7 步照它说的；`srw-------`、root 的，说明镜像里的 kario-bsp 比 pin-21a0a4f（2026-12-16）旧：telephonyd 打不开 SIM 的逻辑通道了，§14.81 只因为这个就会失败（通话、短信、紧急呼叫不走那个套接字）。
- 不对时：服务起不来或反复重启：交上 `systemctl cat phone-<服务>.service` 和 `journalctl -b -u phone-<服务> --no-pager > /tmp/<服务>.txt`。ModemManager 拒了 phone-telephonyd：交上 `ls /etc/dbus-1/system.d/ /usr/share/dbus-1/system.d/` 和 `/usr/share/dbus-1/system.d/org.freedesktop.ModemManager1.conf`。通话、短信或 IMS 注册因为 telephonyd 的用户不行时（第 2 步或第 5 步看得出来），本轮的通话、短信各项照样能做，让 telephonyd 以 root 运行到下次开机：`mkdir -p /run/systemd/system/phone-telephonyd.service.d && printf '[Service]\nUser=\nGroup=phone-telephonyd\n' > /run/systemd/system/phone-telephonyd.service.d/root.conf && systemctl daemon-reload && systemctl restart phone-telephonyd`（组留着，smsd、nfcd、audiod 才连得上它的套接字）；audiod 一样，换成 `phone-audiod` 和 `printf '[Service]\nUser=\n'`；在那些项的记录里写上是这样做的。
- 记到：本节（日期、镜像、`/tmp/svc-users.txt`、第 2 到 5 步打出的）；[17](17-app-sandbox.md) §5.8 最后一条（「一加 6T 和三台 QCM6490 手机……上**未上真机**」）里 6T 的部分：各自以谁运行、ModemManager 的策略、qmi-proxy、信号、displayd 读模式；第 4 步的答案写进 §5.8 的「还没做的」（6T 的内核有没有 `CONFIG_CGROUP_BPF`）；中文和英文一起改。
- 不要：以别的用户调 ModemManager 除了 `Ping` 以外的方法；拨紧急号码来试 telephonyd（§14.1）；「不对时」的附加配置还在时记本节的结果却不写明。

### 14.120 发布的用户镜像，像第一次用的人那样：只照发布说明校验、刷机、设置，再用一个小时（2026-12-16，第 019 轮；**未上真机**）

2026-12-28 的发布给的是用户镜像（`make product`，[39](39-oneplus-6t.md) §7），不是以前每一轮刷的开发镜像：没有 USB 控制台，不能以 root SSH，屏幕上没有内核消息，root 锁住，只有开发者账号 `dev`（§14.103）；应用商店、推送、账号是手机上模拟的那一套（没有 `PHONE_SERVICES`，[11](11-platform-architecture.md) §15；2026-12-16 起 `make product` 不把它当发布版放过，`ota-keys.sh` 生成的内核模块钥也不放过，所以这个镜像只能编成工程版 `make product PRODUCT_DEV=1` 才过，除非机主给上产品的服务器和模块钥，[27](27-usb-typec.md) §4.2；聊天示例的服务器也不在里面了）；不能在线更新（userdata 布局没有 A/B 两套，设置 › 系统更新会这么说），新的版本还是像这一版这样刷，而刷机会清掉 userdata，手机上的一切跟着没了。还没有哪一轮刷过用户镜像；没有 USB 控制台以后才有的手机自己的 USB 共享（[27](27-usb-typec.md) §3）在 6T 上也从没跑过。要看的：只拿着发布页面的人能不能从下载走到用得上的手机，发布说明里有没有手机做不到的话。

- 准备：做完本轮开发镜像各项的 6T，结果已经取回（`$W collect`：刷用户镜像会清掉日志和手机上的一切）；`fajita-flash.sh` 要查的备份已经在（[39](39-oneplus-6t.md) §3.5）。候选发布版，放在一个目录里，就像当天的协调人要发布的那样，但不发布：`boot-oneplus-fajita.img` 和 `phone-image-oneplus-fajita.rootfs.ext4.sparse`，由 `make product SKU=oneplus-fajita-t9 KASFILE=yocto/kas/phone-fajita.yml` 从本轮开发镜像的那个提交、用发布自己的密钥（决不用试用密钥）构建，`productcheck.py` 通过；`SHA256SUMS`、它的签名和发布说明的草稿。检出到那个提交的 kario（`yocto/fajita-flash.sh` 要 Python 3.11 或更新、`fastboot`）。SIM、家里的 Wi-Fi、B（§14.110）；不接蓝牙键盘（只用手机自己的按键和屏幕，像没有键盘的用户）；秒表；90 分钟。
- 跑：
  1. 电脑上，只照发布说明说的：校验文件和签名，看一遍演练，刷机；计时：

     ```
     cd <the release directory> && sha256sum -c SHA256SUMS
     cd <kario at that commit> && yocto/fajita-flash.sh -n -d <the release directory> flash
     yocto/fajita-flash.sh -d <the release directory> flash
     ```
     签名照发布说明说的查。
  2. 第一次开机，从重启起掐秒表：到设置向导之前屏幕上显示什么，用了多久。
  3. 像新用户那样走一遍设置向导，用中文：每一屏问什么（每屏拍一张），哪里看不懂；它问的地方连上家里的 Wi-Fi；它问的地方设锁屏 PIN。然后从电源菜单重启。
  4. 日常的几件事，每件简单试一下（各有各的项；这里只看用户镜像和本轮开发镜像做得是不是一样）：状态栏的 Wi-Fi 和信号；关掉 Wi-Fi 用移动数据开一个网页，再打开 Wi-Fi；和 B 打一个电话，30 秒，两边都说话；用中文各发一条短信；浏览器：搜一下、点一个链接、在输入框里打一个词；应用商店：装一个免费的示例应用，打开，卸载，再买一个付费的；设置 › 系统更新；设置 › 关于手机。
  5. 插上电脑，在手机上信任它；电脑上用手机通知里给的密码打开 `http://10.71.0.1`，从 `Photos` 下载一张照片、再上传一张进去（[27](27-usb-typec.md) §3）；拔掉线。
  6. 整个做一遍 §14.103（开发者链路），然后经它取一份问题报告：`kario device bugreport -o round019-user.zip`。
  7. 从电源菜单关机，计时；开机，计时到锁屏。
  8. 夜里的待机（§14.19）要在开发镜像上跑时，把本轮的开发镜像刷回去（[39](39-oneplus-6t.md) §6）。
- 应该：
  - 第 1 步：`sha256sum -c` 每个文件都说 `OK`，签名查得过。演练里是擦掉 `dtbo_a`、`dtbo_b`，把 `boot-oneplus-fajita.img` 写进 `boot_a`、`boot_b`，把稀疏镜像写进 `userdata`，设好当前槽，别的不碰（[39](39-oneplus-6t.md) §6）；刷机照这样做完并重启手机（报告 011：656 MiB 分 11 块，30.6 秒）。
  - 第 2 步：屏幕上没有内核消息，没有登录提示（`PHONE_BOOT_LOG = "0"`）；第一次开机要把文件系统撑满整个 userdata，可能比开发镜像慢（报告 018：大约 26 秒到待机界面）；记下显示了什么、多久，黑屏超过一分钟也记。
  - 第 3 步：每一屏都是中文；走完是待机界面；重启以后是锁屏（设了 PIN）或待机界面，不再是向导（开发镜像上报告 017、017b 看到过）。
  - 第 4 步：和本轮开发镜像上一样（各项的结果），不比它差。应用商店从手机上模拟的商店装，买付费的会说是模拟的；系统更新显示「当前版本」和「这台设备不能在线更新：没有 A/B 两套系统分区。」，没有可检查的。
  - 第 5 步：手机问信不信任这台电脑；信任以后通知里有地址和 8 位密码；用它打开网页，下载、上传都行，上传的照片在图片里；拔掉以后手机说停止共享了（[27](27-usb-typec.md) §3 的表）。
  - 第 6 步：照 §14.103 说的；zip 在。
  - 第 7 步：几秒内关掉（写下几秒），再开机到锁屏。
- 不对时：这个镜像上没有 root 的 shell，能交的是屏幕的照片、电脑上的输出和第 6 步的问题报告（开发者链路通的话）；第 6 步之前出的问题只有照片，马上写下来（刷回开发镜像会清掉这个镜像的日志）。
- 记到：本节（日期、候选版的提交、每一步的时间和结果、向导的每一屏、系统更新的那句话、第一次用的人看不懂的地方）；发布说明的草稿（哪些行、哪些不行：当天协调人的清单）；[39](39-oneplus-6t.md) §7 用户镜像那一段和 [27](27-usb-typec.md) §3 共享的**未上真机**；中文和英文一起改。
- 不要：机主对闭源固件拿定主意以前发布或转给别人这个镜像和它的文件（[39](39-oneplus-6t.md) §10）；为这一项刷试用镜像或带试用密钥的镜像；用真实账号的密码登录（账号是模拟的）；照片和记录里出现号码、IMEI、序列号。

### 14.121 关机、重启不再留下应用的崩溃记录（2026-12-15，第 019 轮；单元测试 ✓；**未上真机**）

[17](17-app-sandbox.md) §5.2「崩溃记录」：第 018 轮的报告里短信、设置各有两条 `exit status 2` 的崩溃记录，都和 journal 里 systemd 那一行 `Stopping phone app com.phone.<应用>...` 在同一秒：关机、重启时 systemd 同时停应用的作用域和 Shell，Go 应用先收到 SIGTERM，它在自己的 pid 命名空间里是 1 号进程，Go 的运行时以退出码 2 退出，Shell 还不知道在关机，就记成了崩溃。现在作用域排在 Shell 的服务之前（`Before=phone-display.service`，停下时 Shell 先停、自己结束应用），Go SDK 的 `Run` 接住 SIGTERM、应用以 0 退出，Shell 也不把 SIGTERM、SIGINT、SIGHUP 结束的记成崩溃。开发机上的单元测试模拟了信号、pid 命名空间和作用域的属性；要看的：6T 上连着重启三次，「设置 › 应用崩溃记录」和问题报告里都不多出新的一条，关机时 Shell 先停、应用的作用域后停。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16）；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）。
- 跑：
  1. 记下时间、镜像和现有的记录数：`date '+%F %T'; head -n 1 /usr/share/phone/source.txt; cat /var/lib/phone/shell/crashes.json /var/lib/phone/crashes.json 2>/dev/null | grep -c '"app":'`；手机上「设置 › 应用崩溃记录」写着几条（「%d 条记录」）、「设置 › 开发者选项 › 问题报告」里有几份，记下。
  2. 打开短信，回待机；打开设置，回待机（两个都留在后台，运行着或冻结着）。电脑上看作用域排在谁前面：`for u in $(systemctl list-units --plain --no-legend 'app-*.scope' | awk '{print $1}'); do echo "$u: $(systemctl show -p Before --value "$u")"; done`。
  3. 按住电源键，在电源菜单里选「重启」，确认「要重启吗？」。开机解锁以后再像第 2 步那样打开短信、设置，回待机（不用再看作用域），再重启；一共重启三次，其中一次用电脑上的 `systemctl reboot` 代替电源菜单。
  4. 第三次重启开机以后：`cat /var/lib/phone/shell/crashes.json /var/lib/phone/crashes.json 2>/dev/null | grep -c '"app":'`；看「设置 › 应用崩溃记录」和「设置 › 开发者选项 › 问题报告」。
  5. 上一次关机的次序：`journalctl -b -1 --no-pager -o short-precise | grep -e 'phone app' -e 'app-.*\.scope' -e 'Phone shell on the display' -e 'phone-display.service'`。
- 应该：第 2 步每个作用域一行，冒号后面有 `phone-display.service`。第 4 步的数和第 1 步的一样，设置里还是那几条、那几份，没有这三次开机里短信、设置或别的应用的新记录。第 5 步先是 `Stopping Phone shell on the display …`；应用的作用域的行（`Stopping phone app …`、`Stopped phone app …`、`app-com.phone.<应用>-<pid>.scope: Deactivated successfully`，不一定每种都有）都在它后面，没有一行在它前面。Shell 停的时候自己结束应用，所以作用域可能在 Shell 的服务停完之前就空了、停了。
- 记到：本节（日期、镜像、第 1、4 步的数、第 2 步的一行、第 5 步打出的行）；[17](17-app-sandbox.md) §5.2 这一段后面写上真机的结果；中文和英文一起改。多出了记录：交上新的几项（`crashes.json` 里时间在第 1 步之后的）和那次开机的 `journalctl -b -N --no-pager > /tmp/crash-on-stop.txt`（`-N` 是那次开机：上一次 `-1`，再上一次 `-2`），写明是电源菜单还是 `systemctl reboot` 的那一次。第 2 步冒号后面是空的：交上 `systemctl show 'app-<那个作用域>.scope'` 和 `cat /proc/$(pidof phone-shell)/cgroup`。
- 不要：在一个应用卡住（「没有响应」开着）时重启来试；把真出过崩溃的那次开机算进来。

### 14.122 Shell 和渲染器重启：渲染器死了马上回来，起不来就隔一会儿再试，应用都留着；Shell 崩溃以后回到原来的应用和那一页（2026-12-14、12-15，第 020 轮；单元测试 ✓、Shell 那一半 QEMU ✓；**未上真机**）

[11](11-platform-architecture.md) §14「回到前台」、[23](23-renderer-protocol.md) §1 的「起不来的渲染器隔一会儿再试」和「重启渲染器不卡事件循环」：三处改动都管重启以后用户看到什么。渲染器死了，以前收尸和再起一个都在 Shell 的事件循环上做（最多 10 秒，按键、来电、通知都等着），死了没退出的不收，每死一次多留一个 `gui.log` 的描述符；现在都不在循环上做，前一个清掉了才起下一个（2026-12-14）。再起没起来，以前 Shell 结束所有应用、自己失败退出，systemd 拉起来的新 Shell 里一个应用也没有；现在隔 2、4、8、16、30 秒再试，最多 5 分钟，应用一直留着，5 分钟还不行 Shell 才退出，应用这时也留在 fd 存储里（2026-12-14）。Shell 崩溃以后 systemd 1 秒后把它拉起，新 Shell 从 fd 存储接管应用；以前一律放在后台，总是回到待机界面，现在崩溃前在前台的应用回到前台、还是那一页，设了锁屏 PIN 码时它等在锁屏后面（2026-12-15）。三处的单元测试都在旧代码上失败；Shell 崩溃那一半在 QEMU 上过了（`fdstore.script`：计算器回到前台，页面照旧），渲染器那两半只有替身渲染器的单元测试。6T 上都没跑过：那里渲染器在 CPU 上画（板子的 `paint_gpu = "off"`），面板、DRM master 和 fd 存储都是真的。要看的：渲染器被杀、起不来、Shell 崩溃三种时候，屏幕回来以后还是原来的应用和那一页，按键照常；屏幕黑着时来电照样响。

- 准备：装着本轮开发镜像的 6T（§14.16），解锁着、在待机界面，不在通话中，系统更新没在装，没在往 USB 拷文件，十分钟内没有闹钟；电脑上 `ssh root@172.16.42.1`（§14.1 的整机），整项在同一个登录里做（第 1 步记下的变量后面要用）；`ls /run/systemd/system/phone-display.service.d/` 什么也没有（有 §14.1 的追踪这类附加配置就先删掉，`systemctl daemon-reload`，`systemctl restart phone-display`）；B（§14.110）在旁边的话第 3 步给 6T 打个电话，没有就跳过；10 分钟。在 6T 上只用下面几种办法重启：
  - 渲染器：`kill -SEGV $(pidof renderer)`。`pidof` 给出两个号（渲染器和它分出来的输入进程），一起杀。Shell 一两秒内起一个新的、把整个画面再发一遍，应用不受影响。一分钟里最多杀两次：从第三次起，每次再起之前先等 2 秒。每杀一次留下一份渲染器的问题报告，是这一项造成的。
  - 渲染器起不来：把 `/bin/false` 绑定挂载到渲染器的文件上（第 3 步），`umount` 就恢复，手机重启也会去掉。不要留过 5 分钟。
  - 留着应用重启 Shell（崩溃那条路）：`kill -ABRT $(systemctl show -p MainPID --value phone-display)`，只发给 Shell 的主进程。Go 的运行时把调用栈写进 journal、以 2 退出，systemd 1 秒后再起它，新 Shell 从 fd 存储接管应用。留下一份 Shell 的问题报告（`SIGABRT: abort`），也是这一项造成的。
  - 干净地重启 Shell：`systemctl restart phone-display`。它先结束所有应用（没存的会丢），是用来恢复的，不用来试这一项。之后屏幕黑着、journal 里有 `Permission denied`：照 §14.1，`systemctl kill --kill-whom=all --signal=SIGKILL phone-display; systemctl reset-failed phone-display; systemctl start phone-display`。还不行就 `systemctl reboot`。
- 跑：
  1. 记下时间、镜像，看渲染器和 Shell：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt; ls -l /usr/lib/phone/ | grep renderer
     s=$(systemctl show -p MainPID --value phone-display); n=$(wc -l < /run/phone/shell.log)
     echo "shell $s, restarts $(systemctl show -p NRestarts --value phone-display)"
     ps -o pid,ppid,stat,args | grep '[r]enderer'; ls -l /proc/$s/fd | grep -c gui.log
     ```

     手机上打开「设置 › 关于手机」，往下翻一点，留在这一页。
  2. 渲染器崩溃：

     ```
     kill -SEGV $(pidof renderer); date '+%T'
     ```

     看屏幕几秒回来；回来以后按一下返回，再进「关于手机」。然后：

     ```
     ps -o pid,ppid,stat,args | grep '[r]enderer'; ls -l /proc/$s/fd | grep -c gui.log
     tail -n +$((n+1)) /run/phone/shell.log | grep -e renderer -e 'loop:'
     ```

  3. 渲染器起不来（一分半钟左右）：

     ```
     r=$(readlink -f /usr/lib/phone/renderer); mount --bind /bin/false "$r"; kill -KILL $(pidof renderer); date '+%T'
     journalctl -u phone-display -f -n 0 -o short-precise | grep 'trying again'
     ```

     B 这时给 6T 打电话，响 15 秒挂掉。等出现 `trying again in 30s` 那一行（杀掉以后 30 秒左右），按 Ctrl-C，然后：

     ```
     umount "$r"; date '+%T'
     ```

     看屏幕几秒回来；回来以后：

     ```
     systemctl show -p NRestarts --value phone-display; ps -o pid,ppid,stat,args | grep '[r]enderer'; ls -l /proc/$s/fd | grep -c gui.log
     tail -n +$((n+1)) /run/phone/shell.log | grep -e 'renderer restarted' -e 'loop:'
     ```

  4. Shell 崩溃，「关于手机」在前台：

     ```
     cat /run/phone/shell-front.json; echo
     kill -ABRT $(systemctl show -p MainPID --value phone-display); date '+%T'
     ```

     看屏幕：黑一下，开机动画，然后是什么（设了 PIN 码的先输 PIN 码）。按一下返回。然后：

     ```
     systemctl show -p MainPID -p NRestarts phone-display; cat /run/phone/shell-front.json; echo
     tail -n +$((n+1)) /run/phone/shell.log | grep -e 'front:' -e 'restart:'
     ```

  5. 取回：

     ```
     journalctl -u phone-display --since '<第 1 步的时间>' --no-pager -o short-precise > /tmp/restarts.txt
     tail -n +$((n+1)) /run/phone/shell.log > /tmp/restarts-shell.log
     grep -e 'SIGABRT: abort' -e 'Main process exited' -e 'Failed with result' -e PHONE-GUI /tmp/restarts.txt
     ```

     电脑上 `scp 'root@172.16.42.1:/tmp/restarts*' .`。
- 应该：
  - 第 1 步：`renderer -> bin/phone-paint`，没有 `renderer-fallback`；两行渲染器（一个的父进程是 `$s`，另一个的父进程是它），都不是 `Z`；`gui.log` 数出 1。
  - 第 2 步：屏幕一两秒内回来（写下几秒），还是「关于手机」、翻到的地方，按键和返回照常。两行渲染器换了新号，旧号没有了，没有 `Z`；`gui.log` 还是 1。Shell 的日志里有 `renderer restarted: … (/usr/lib/phone/renderer)`，没有 `loop: has not turned`。
  - 第 3 步：屏幕黑着或停在最后一个画面，按键没反应。跟着的 journal 里依次是 `phone-shell: restarting renderer /usr/lib/phone/renderer: …; trying again in 2s`，然后 `4s`、`8s`、`16s`、`30s`，大约在杀掉以后 0、2、6、14、30 秒（`…` 是起不来的原因，多半是 `renderer exited during start (see gui.log)`）。B 打来时手机照样响铃或振动。`umount` 以后 30 秒内屏幕回来，还是「关于手机」，通知里有 B 的未接来电。重启次数和第 1 步一样（Shell 没退出）；渲染器两行、没有 `Z`，`gui.log` 是 1；日志里有 `renderer restarted`，没有 `loop: has not turned`。
  - 第 4 步：第一行是 `{"app":"com.phone.settings","pid":<数>}`。5 秒左右：黑一下，开机动画（1.5 秒），然后又是「关于手机」，上面是「系统界面刚才意外退出，已经重新启动」；设了 PIN 码的先是锁屏，输完回到「关于手机」。按返回回到设置的第一页。MainPID 换了，NRestarts 多 1，记录里的 pid 和这一步第一行的一样（设置还是那个进程）。日志里有 `front: com.phone.settings was in front before the restart; it comes back with its page`、`front: com.phone.settings back in front (its page true)`（设了 PIN 码：`front: com.phone.settings back behind the lock`）、`restart: systemd restarted the Shell after it stopped at <时间>: exit-code (exited 2)`、`restart: told: 系统界面刚才意外退出，已经重新启动`。
  - 第 5 步：`SIGABRT: abort`、`Main process exited, code=exited, status=2`、`Failed with result 'exit-code'` 各一次（第 4 步）；`PHONE-GUI-RESTARTED` 两行（第 2、3 步）；没有 `PHONE-GUI-EXIT`。
- 不对时：第 1 步有 `renderer-fallback`：第 3 步会换成它，看不到隔一会儿再试，把它也绑定挂载上，或者跳过第 3 步、记下来。第 2、3 步屏幕不回来：先 `umount "$r"`（第 3 步），再照「准备」里干净地重启 Shell；交上 `/tmp/restarts.txt` 和 `tail -50 /run/phone/gui.log`。有一行 `Z` 留着、同时有四行渲染器，或者每杀一次 `gui.log` 多 1：是 2026-12-14 以前的毛病，交上 `ps` 和 `ls -l /proc/$s/fd` 的输出。第 3 步没有 `trying again`，NRestarts 多了、应用都没了（短信、设置要重新打开）：镜像早于 2026-12-14。第 3 步拖过 5 分钟才 `umount`：journal 里有 `PHONE-GUI-EXIT: …; no renderer for 5m0s`，Shell 以 2 退出，systemd 一次次再起，`umount` 以后的那个 Shell 接管应用；这也是要记的结果。屏幕黑着时 B 的电话不响：交上 `journalctl -u phone-display -u phone-telephonyd --since '<第 3 步的时间>' --no-pager`。第 4 步回到待机界面、不是「关于手机」：看 `front:` 那几行（`was not taken over`：设置跟着旧 Shell 结束了，交上 `systemctl show -p FileDescriptorStoreMax phone-display` 和 `/tmp/restarts.txt`；`stays behind: the screen changed after the restart`：重启后冒出了别的画面，记下是什么）。没有那句提示：照 §14.52 第 7 步的「改不改」。
- 记到：本节（日期、镜像、每一步屏幕回来的秒数、第 3 步各行的时间、第 4 步看到的画面和日志里的行）；[11](11-platform-architecture.md) §14「回到前台」和 [23](23-renderer-protocol.md) §1 那两条的「**未上真机**」换成结果；中文和英文一起改。这一项造成的那几份问题报告（每杀一次渲染器一份，Shell 一份）写上时间，不当成真的崩溃交。
- 不要：在通话中、系统更新在装、往 USB 拷文件、闹钟要响时做；一分钟里杀渲染器超过两次；用 `systemctl stop phone-display` 或 `kill -STOP` 停 Shell 来试这一项（前者结束所有应用、屏幕黑着，后者要等一分钟的看门狗，那是 §14.52 第 7 步）；走开时让绑定挂载留着（手机重启以前渲染器都起不来）。

### 14.123 关机、重启：不再为一个不理 SIGTERM 的服务多等 90 秒，不留应用的崩溃记录；开机以后第一次打开的页面马上上屏（2026-12-13、12-15，第 020 轮；单元测试 ✓、QEMU ✓；**未上真机**）

[28](28-battery.md) §7「关机」、[11](11-platform-architecture.md) §5「停下等多久」：关机、重启时 systemd 一个个停下服务，以前一个不理 SIGTERM 的服务要等满 90 秒才被杀掉（屏幕早黑了，手机还开着）。2026-12-13 起默认最多等 10 秒（`system.conf.d/50-phone.conf`），自己停得慢的四个另有时限：Shell 40 秒，phone-imed 35 秒，ModemManager 25 秒，bluetooth 15 秒。QEMU 上（`make yocto-stoptimeout-test`）关机用 3.1 秒（以前 2.9 秒），多一个不理 SIGTERM 的服务用 11.8 秒（以前 91.6 秒）。同一次关机、开机里还有两处改动：应用不再留下崩溃记录（[17](17-app-sandbox.md) §5.2，2026-12-15；它自己的一项是第 019 轮的 §14.121）；[37](37-motion.md) §5 第 11 条，一个转场还没走第一步就过完了（新页面画得比转场还慢）时，以前 CPU 路径上它的画面不交给面板，QEMU 上开机后第一次按 OK 打开的主菜单没上屏，下一次 OK 打开了拨号（2026-12-15，[24](24-sku-framework.md) §9.10.14）。6T 走的正是 CPU 路径（`paint_gpu = "off"`），以前碰没碰到过不知道。要看的：6T 上重启要多久，哪个服务停得最久，有没有谁被 10 秒截断（kario-bsp 的 rmtfs、tqftpserv、q6voiced 没人量过）；多一个不理 SIGTERM 的服务只多等 10 秒左右；没有新的应用崩溃记录；开机以后第一次点主菜单马上出来。只用重启不用关机：停服务的过程一样，接着 USB 线关机会进充电模式（[28](28-battery.md) §10）。

- 准备：装着本轮开发镜像的 6T（§14.16），解锁着、在待机界面，不在通话中，系统更新没在装，没在往 USB 拷文件；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）；秒表（另一台手机上的就行）；10 分钟（两次重启）。锁屏 PIN 码有没有都行。这一项不重启 Shell 和渲染器；中途画面卡住时照 §14.122「准备」里的办法。
- 跑：
  1. 记下时间、镜像、时限和现有的崩溃记录数：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt; systemctl show -p DefaultTimeoutStopUSec
     for u in phone-display phone-imed ModemManager bluetooth; do echo "$u $(systemctl show -p TimeoutStopUSec --value $u.service)"; done
     cat /var/lib/phone/shell/crashes.json /var/lib/phone/crashes.json 2>/dev/null | grep -c '"app":'
     ```

  2. 打开短信，回待机；打开设置，回待机。按住电源键，在电源菜单里选「重启」，确认「要重启吗？」的同时按下秒表；记下屏幕黑掉的时间，和出 bootloader 的 logo（ABL 的解锁警告）的时间。
  3. 开机到待机界面（有 PIN 码先解锁），点一下软键栏中间（没有键盘的 6T 上它就是 OK），看主菜单是不是马上出来；按返回。
  4. 起一个不理 SIGTERM 的服务，然后从电脑上重启，同样掐秒表：

     ```
     systemd-run --quiet --unit=phone-stoptimeout-stubborn.service --description=phone-stoptimeout-stubborn /bin/sh -c 'trap "" TERM; while :; do sleep 1; done'
     systemctl is-active phone-stoptimeout-stubborn.service && systemctl reboot
     ```

  5. 开机以后像第 3 步那样点一下主菜单；然后看那两次关机（`-b -2` 是第 2 步那次，`-b -1` 是第 4 步那次）：

     ```
     for b in -2 -1; do journalctl -b $b -o short-monotonic --no-pager | grep -E 'Stopping|Stopped|timed out|Killing' > /tmp/stop$b.txt; done
     grep -e 'timed out' -e 'Killing' /tmp/stop-2.txt /tmp/stop-1.txt
     awk '{t=$0; sub(/^\[ */, "", t); sub(/\].*/, "", t); m=$0; sub(/^.*systemd\[1\]: /, "", m)}
       m ~ /^Stopping / {k=substr(m, 10); sub(/\.\.\.$/, "", k); b[k]=t}
       m ~ /^Stopped / {k=substr(m, 9); sub(/\.$/, "", k); if (k in b) printf "%6.1f s  %s\n", t-b[k], k}' /tmp/stop-2.txt | sort -rn | head -n 5
     grep -m3 -e 'phone app' -e 'Phone shell on the display' /tmp/stop-2.txt
     cat /var/lib/phone/shell/crashes.json /var/lib/phone/crashes.json 2>/dev/null | grep -c '"app":'
     ```

     电脑上 `scp 'root@172.16.42.1:/tmp/stop-*.txt' .`。
- 应该：
  - 第 1 步：`DefaultTimeoutStopUSec=10s`；`phone-display 40s`、`phone-imed 35s`、`ModemManager 25s`、`bluetooth 15s`。
  - 第 2 步：确认以后一两秒屏幕黑掉（Shell 最先停，QEMU 上它停了 1.0 秒），再过几秒出 bootloader 的 logo（QEMU 上整个关机 3.1 秒；6T 要停的更多，两个时间都写下）。
  - 第 3 步和第 5 步：第一次点就出主菜单、有它的转场，半秒左右；不是待机界面一直不变、到下一分钟才变，第二次点也打开它点到的那一项。
  - 第 4 步：屏幕黑掉和第 2 步差不多快；bootloader 的 logo 比第 2 步晚 10 秒左右（不是 90 秒）。
  - 第 5 步：`/tmp/stop-2.txt` 里没有 `timed out`；`/tmp/stop-1.txt` 里只有一行：`phone-stoptimeout-stubborn.service: State 'stop-sigterm' timed out. Killing.`，在它的 `Stopping` 那一行以后 10 秒左右，后面是 `Killing process … (sh) with signal SIGKILL`（也许还有它的 `sleep`），没有别的单元。`awk` 打出第 2 步停得最久的五个，每个都在 10 秒以下。`grep -m3` 的第一行是 Shell 的 `Stopping … Phone shell on the display…`（§14.121 的「应该」）。崩溃记录数和第 1 步的一样。
- 不对时：第 1 步是 `DefaultTimeoutStopUSec=1min 30s`：镜像早于 2026-12-13 或者没装上那个配置，交上 `systemd-analyze cat-config systemd/system.conf | grep -i timeout`。第 2 步就慢、`/tmp/stop-2.txt` 有 `timed out`：记下是哪个单元；是 kario-bsp 的（rmtfs、tqftpserv、q6voiced 这些），它在 kario-bsp 里要有自己的 `TimeoutStopSec`，机主来定（[28](28-battery.md) §7）；是 Kario 的，交上 `/tmp/stop-2.txt`。第 4 步还要 90 秒左右：交上 `/tmp/stop-1.txt` 和第 1 步的输出。主菜单第一次点不上屏（到下一分钟或第二次点才出来）：记下是哪次开机，交上 `journalctl -b -u phone-display --no-pager > /tmp/firstframe.txt` 和 `/run/phone/gui.log`。多了崩溃记录：照 §14.121 的「记到」。重启没开始、那个服务还在：`systemctl kill -s KILL phone-stoptimeout-stubborn.service`。
- 记到：本节（日期、镜像、第 2、4 步的两个时间、停得最久的五个、`timed out` 的行、崩溃记录数、每次开机第一次点主菜单）；[28](28-battery.md) §7「关机」和 [11](11-platform-architecture.md) §5「停下等多久」的「**未上真机**」换成 6T 上的时间；[37](37-motion.md) §5 第 11 条和 [24](24-sku-framework.md) §9.10.14 写上 6T 开机后的第一个页面；§14.121 的结果照它的「记到」；中文和英文一起改。
- 不要：接着 USB 线用关机代替重启（会进充电模式）；在通话中或系统更新在装时做（停不下来的安装 10 秒后会被杀掉）；把真出过崩溃的那次开机算进崩溃记录数。

### 14.124 拦截广告和跟踪：用户自己打开的广告商网站照常显示，网页里它们的脚本和框架照样拦（2026-12-14，第 020 轮；容器里的 WebKit 和宿主机测试 ✓；**未上真机**）

[14](14-tui-route-and-app-framework.md) §5「内容拦截」：浏览器的「拦截广告和跟踪」以前把名单上的域名整个拦掉，用户自己输入 `umeng.com`、`appsflyer.com` 只看到「打不开」（`/run/phone/webview.log` 里是 `The URL was blocked by a content blocker (WebKitPolicyError 104)`）。2026-12-14 起每个域名两条规则：它在任何网页里被加载的东西（脚本、图片、XHR、WebSocket、弹窗……）都拦，嵌在网页里的它的框架也拦；用户打开的网页本身（顶层文档）不拦。规则只用 WPE 2.44 起就认的写法，因为 WebKit 拒收规则文件时什么都不拦。开发机容器里的 WebKit 2.48.3 跑过自测（旧规则下失败）；QEMU 的 web 镜像和 6T 的 WPE 2.52.6（网页进程在沙箱里）都没跑过。要看的：聊天示例的服务器（phone-chatsrv，`127.0.0.1:8791`）上的「广告商的网站」，从不在名单上的地址打开时广告加载了，从名单上的测试域名 `phone-test-vendor.localhost` 打开时页面照常、广告被拦；关掉开关广告又加载（拦它的是规则）；真的厂商网站打得开。

- 准备：装着本轮开发镜像的 6T（§14.16），连着能上网的 Wi-Fi；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）；10 分钟。地址在屏幕键盘上打，带上 `http://`（§14.115 那样）。这一项不重启 Shell 和渲染器；浏览器卡住时照 §14.122「准备」里的办法。
- 跑：
  1. 记下时间、镜像和规则：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt; systemctl is-active phone-chatsrv
     grep -o 'phone-test-vendor' /usr/share/phone/web/blocklist.json | wc -l; grep -o 'child-frame' /usr/share/phone/web/blocklist.json | wc -l
     n=$(cat /run/phone/webview.log 2>/dev/null | wc -l)
     ```

     手机上看「设置 › 应用 › 应用设置 › 浏览器 › 拦截广告和跟踪」是开着的。
  2. 浏览器的地址栏打 `http://127.0.0.1:8791/vendor`，确认，等标题出来。
  3. 地址栏打 `http://phone-test-vendor.localhost:8791/vendor`，确认。
  4. 地址栏打 `umeng.com`，确认；再打 `appsflyer.com`，确认。
  5. 关掉「拦截广告和跟踪」，回到浏览器，从「最近访问」（或者地址栏）再打开第 3 步的地址；再把开关打开，再打开一次。
  6. 看日志：

     ```
     tail -n +$((n+1)) /run/phone/webview.log | grep -c 'content blocker'
     tail -n +$((n+1)) /run/phone/webview.log | grep -e vendor -e umeng -e appsflyer
     ```

- 应该：
  - 第 1 步：`active`；`2`，和一个大于 0 的数（2026-12-16 的树里是 127；2026-12-14 以前的镜像是 0）。开关开着（默认开）。
  - 第 2 步：标题是「广告商的网站：广告加载了」：这个地址不在名单上，广告照常加载，说明页面本身两种都能显示。
  - 第 3 步：页面打开（不是「打不开 · phone-test-vendor.localhost」），标题是「广告商的网站：没有广告」：名单上的域名自己的页面照常，它的广告脚本和广告框架都被拦了。
  - 第 4 步：两个厂商自己的网站都打开，标题是它们网页的标题，不是「打不开 · umeng.com」。
  - 第 5 步：开关关着时标题是「广告商的网站：广告加载了」；打开以后又是「广告商的网站：没有广告」。
  - 第 6 步：第一行是 `0`（没有 `The URL was blocked by a content blocker`）。
- 不对时：第 3 步是「打不开 · phone-test-vendor.localhost」、日志里有 `blocked by a content blocker`：还是旧规则（第 1 步的 `child-frame` 是 0：镜像早于 2026-12-14）。开关开着第 3 步却是「广告加载了」：规则没起作用，可能是 WPE 2.52.6 拒收了规则文件，交上 `/run/phone/webview.log` 和 `journalctl -b -u phone-display --no-pager | grep -i -e content -e filter`。第 2 步就是「没有广告」：服务器上的广告没加载，`wget -q -O - http://127.0.0.1:8791/vendor/sdk.js` 应该打出一行脚本，交上它的输出。第 3 步是名字解析不了的「打不开」：6T 上 `.localhost` 的名字不指向本机，记下来，交上 `webview.log` 的那几行。第 4 步打不开、原因是网络：看 Wi-Fi，换个时间再试。
- 记到：本节（日期、镜像、每一步的标题，第 1、6 步的数）；[14](14-tui-route-and-app-framework.md) §5「内容拦截」的「**未上真机**」换成 6T（WPE 2.52.6）上的结果；中文和英文一起改。
- 不要：在厂商网站上登录、点广告；做完让开关关着。

### 14.125 设置里的图：使用帮助、电池 › 今天、存储 › 占用空间的内容，在 6T 的屏幕上画得对不对（2026-12-14，第 020 轮；单元测试和开发机自测 ✓；**未上真机**）

[34](34-app-tutorial.md) §12.1、[28](28-battery.md) §4.2：2026-12-14 起设置里有用 Mermaid 写、在屏幕上画成框线的图：「我的设备 › 使用帮助」五篇（按键的思维导图，一通电话的状态图，扫码付款、鸿雁的消息和系统更新的时序图）；「电池 › 今天」（零点以来亮屏、熄屏、休眠、充电各多久，Mermaid 的饼图在屏幕上画成横条；今天插拔充电器的时间线；数来自电量日志）；「存储 › 占用空间的内容」（打开时数一遍数据分区，按种类画同样的横条）。6T 上「系统更新」这一篇没有图：2026-12-17 起没有 A/B 两套系统分区的手机上，它和「设置 › 系统更新」说的一样，写着要用电脑刷机（单元测试和开发机自测 ✓）。每张图在四种语言里都不超过 bar-t9 的 32 列（`TestBuiltinDiagramsFit`），6T 的 SKU 就是 bar-t9。看过的只有文本渲染器的快照：phone-paint 在面板上怎么排这些框线和汉字没人看过（像素基准还没录）；「电池 › 今天」只在有电量日志的手机上有，开发机和模拟器上都没有，这一页谁也没见过。要看的：每张图整个在屏幕上，框线接得上，汉字不压线；今天的数和电量日志的报告对得上；存储数一遍要多久。

- 准备：装着本轮开发镜像的 6T（§14.16），语言是简体中文；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）；拍屏幕用的另一台手机；10 分钟。最好在 §14.19 待机一夜以后的早上、插上充电器以前做，那样「今天」里有一夜的休眠；别的时候也行。这一项不重启 Shell 和渲染器；画面卡住时照 §14.122「准备」里的办法重启渲染器。
- 跑：
  1. 记下时间、镜像和数据分区：`date '+%F %T'; head -n 1 /usr/share/phone/source.txt; df -h /var/lib/phone`。
  2. 「设置 › 我的设备 › 使用帮助」：拍下五篇的列表；依次打开「按键」「一通电话」「扫码付款」「鸿雁的消息」「系统更新」，每篇拖到底，每张图拍一张；「系统更新」没有图，拍下整页。
  3. 「设置 › 电池」：拍下「今天」那一行；打开它（「今天的电量」），拖到底，拍下来，记下最后一行里的时间（「从零点到 HH:MM，……」）。电脑上：`phone-powerlog report -since 00:00 -until <那个时间>`。
  4. 「设置 › 存储」：看「占用空间的内容」那一行写着什么；点开它的同时按下秒表，图出来时停，拍下来；返回「存储」，再看那一行。
- 应该：
  - 第 2 步：五行，「按键」（每个键做什么）、「一通电话」（接听、保持、切换通话、挂断）、「扫码付款」（付款时谁看得到什么）、「鸿雁的消息」（一路上怎么加密）、「系统更新」（不能在线更新，用电脑刷机）。前四篇的图整个在屏幕宽度里，上面没有灰色的「（屏幕较窄，已改为纵向排布）」「（屏幕较窄，已改为横向排布）」「（图宽 N 列，按 ← → 左右移动）」「（图宽 N 列，超过屏幕 M 列，显示源码）」「（这种图不支持绘制，显示源码）」，也没有显示 Mermaid 源码；框的角和线接上，竖线穿过有汉字的行也是直的，汉字在框里、不压线，箭头落在框上。「系统更新」没有图，三段字：第一句和「设置 › 系统更新」上的一字不差，「这台设备不能在线更新：没有 A/B 两套系统分区。」；然后是「新的系统要从电脑经数据线刷进手机。刷机会清掉手机上的一切：通讯录、短信、照片和应用的数据都跟着没了。」和「要留下它们，刷机以前先在「我的设备 › 备份与恢复」里备份，把备份拷到电脑上；刷完再拷回手机，在那里恢复。」；没有「手机里有两套系统」。
  - 第 3 步：「今天」那一行写着「亮屏 … · 休眠 …」。页面上是 亮屏、熄屏、休眠、充电 四根横条，四行各自的时长，今天插拔过充电器的话有一条时间线，最后是灰色的「从零点到 HH:MM，来自电量日志。……」。四个时长加起来是零点到那个时间（差几分钟以内）。今天没充过电：亮屏、熄屏、休眠和报告 `Time` 表里的 `screen on`、`awake, screen off`、`suspended` 差几分钟以内；充过电：充电和 `on external power` 差几分钟以内（报告的三行里含着充电的时间，「今天」不含）。
  - 第 4 步：那一行先是「打开时统计」（一分钟内数过的话是最大的两种和大小）。点开以后「正在统计…」，然后是 应用、媒体、文件、短信、系统 的横条（没有的种类不画），每种一行，写着「图上的「…」」和大小，最后是灰色的「HH:MM 统计：数据分区上的文件，……可用 X，共 Y。」，X、Y 和第 1 步的 `df -h` 差不多。写下数了几秒。返回以后那一行写着最大的两种和大小。
- 不对时：图的线断开、汉字压线、被截掉，或者出现上面那些灰色的行：拍照，写下是哪篇、哪一页，交上照片（机主和 `shell/testdata/snapshots/text/` 里的文本快照比；「系统更新」这一篇是 `help-update-noab.txt`）。「系统更新」开头还是「手机里有两套系统」、带着图：看「设置 › 系统更新」写着什么，它也说这台设备不能在线更新的话是缺陷，交上两页的照片；它写着「正在运行」哪个槽（刷的是 A/B 布局），这一篇照 A/B 写才是对的，记下布局。没有「今天」那一行：`ls -l /var/lib/phone/power.jsonl*`，没有电量日志就记下来；零点刚过时也可能还没数，亮一会儿屏再看。今天的数和报告差十分钟以上：交上照片、报告的输出和 `/var/lib/phone/power.jsonl`。存储数了 10 秒以上或者一直在数：写下时间，交上 `journalctl -b -u phone-display --no-pager | grep -i storage`。
- 记到：本节（日期、镜像、照片、第 3 步两边的数、第 4 步的秒数、「系统更新」那一篇对不对）；[34](34-app-tutorial.md) §12.1 和 [28](28-battery.md) §4.2 写上 6T 面板上的结果，[28](28-battery.md) §4.2 的「**未上真机**」换掉；「系统更新」那一篇的结果写进 [19](19-core-apps.md) 的「使用帮助」，换掉那里的「**未上真机**」；中文和英文一起改。
- 不要：为这一项清空数据分区或删文件；把照片里的号码、联系人名字带出去（帮助的图里没有，存储和电量的页面上也没有，别的屏幕上可能有）。

### 14.126 网页按手机浏览器的宽度排：必应、哔哩哔哩在屏幕正中，不压边（报告 018 §7.1；2026-12-16，第 019 轮；容器里的 WebKit 和宿主机测试 ✓；**未上真机**）

报告 018 §7.1 的截图（`shot-bing2.png`、`shot-browser.png`、`shot-web-test-ok.png`）：6T 上网页排得比屏幕宽，必应的搜索框不在正中、压着右边，东西叠在一起，字很大。原因：Shell 把界面的缩放 4.5 当成网页的缩放交给 WebKit，1026 个像素宽的网页只有 228 CSS 像素（手机网页是照 360–412 写的），WPE 又不看 `<meta name="viewport">`；用户代理还是台式机的（镜像里没有 `/etc/machine-info`，WebKit 当自己在台式机上），必应给了桌面页，bilibili.com 给了桌面的英文站。现在（[14](14-tui-route-and-app-framework.md) §5「引擎接法」「导航与安全」）：一个 CSS 像素约 0.165 毫米，和 6T 上 Android 的浏览器一样，6T 的网页是 1026×1892 个像素、2.62 倍，392×723 CSS 像素；用户代理是手机的，镜像的 `/etc/machine-info` 写着 `CHASSIS=handset`；正文 16 像素。开发机的容器里（WPE WebKit 2.48.3）按这个大小看过：测试页 392 CSS 像素宽，必应首页是手机版、搜索框在正中，bilibili.com 跳到 m.bilibili.com、两列封面都在屏幕里；6T 上没看过。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16），不接蓝牙键盘；连着 Wi-Fi，`bing.com` 打得开（§14.29）；电脑上 `ssh root@172.16.42.1`（§14.1 的整机）；手机上 `curl -s http://127.0.0.1:8791/web-test/viewport/ | grep -c 'Kario viewport'` 打出 1（打出 0 的镜像还没有这个测试页：第 2 步跳过）；15 分钟。
- 跑：
  1. 记下时间、镜像和两个文件：`ssh root@172.16.42.1 "date '+%F %T'; head -n 1 /usr/share/phone/source.txt; cat /etc/machine-info; grep -o '\"[wh][a-z]*_mm\": *[0-9.]*' /usr/share/phone/sku.json"`。
  2. 浏览器里输入 `http://127.0.0.1:8791/web-test/viewport/`（带 `http://`），等标题栏写出宽度，拍一张屏幕；再输入 `http://127.0.0.1:8791/web-test/viewport/no-tag/`，拍一张。
  3. 输入 `bing.com`，首页画出来以后拍一张；点搜索框，打 `kario`（照 §14.113），OK，结果页画出来以后拍一张，上下拖一拖（§14.115）。
  4. 输入 `bilibili.com`，页面画出来以后拍一张（它会跳到 m.bilibili.com）；点一个视频的封面，拍一张（视频本身放不了，网页里的视频**未实现**），返回。
  5. 回到必应首页，选项菜单里放大（`+`）两次，拍一张，再缩小（`-`）两次。
  6. 取日志：`ssh root@172.16.42.1 cat /run/phone/webview.log > webviewport-webview.log`；`ssh root@172.16.42.1 "grep -e 'web view' -e 'webview' /run/phone/shell.log" > webviewport-shell.log`。
- 应该：
  - 第 1 步：`CHASSIS=handset`；`"width_mm": 68`、`"height_mm": 137.88`。
  - 第 2 步：标题栏是「Viewport 392px phone 16px fits」，不带标签的那页是「No tag 392px phone 16px fits」；页面上写着 `392 x 723 CSS px, 2.62 device px each; text 16px`，「360 CSS px or wider」是绿的、「412 CSS px or wider」是红的；橙色的横条从屏幕左边铺到右边，蓝色的方块在正中，左右留的空一样；下面一行是 `Phone user agent: Mozilla/5.0 (Linux; like Android 4.4) …`。以前是 228 px、desktop、15px。
  - 第 3 步：必应的手机版：搜索框在正中，左右留的空一样，不压屏幕边，字不叠在一起，和 Android 的浏览器里差不多大；结果页也是手机版，没有超出屏幕右边的；拖得动。
  - 第 4 步：哔哩哔哩的手机版（m.bilibili.com）：顶上 logo、搜索、头像、「下载 App」，下面一排分类，再下面两列封面，都在屏幕里，不压边；底下浮着网站自己的「App 内打开」。
  - 第 5 步：放大以后字变大，页面按更窄的宽度重新排，还是不超出屏幕（不是整页放大到屏幕外面）；缩回来和原来一样。
  - `webviewport-webview.log` 里每个视图开头一行 `phone-webview: view N: 1026x1892 at 2.62, the page 392x723 CSS px`，后面 `first frame (1026x1892)`（以前是 `1026x1892 at 4.50` 和 `first frame (1026x1890)`）；没有 `This page used too much memory`，没有 `killed`。
- 不对时：
  - 第 1 步没有 `CHASSIS=handset`：镜像的 base-files 没带上这一项；第 2 步照样应该是 phone（phone-webview 自己写明用户代理），但 bilibili.com 会跳到桌面的 www.bilibili.com/en。没有 `width_mm`：`sku.json` 是旧的 `tools/sku.py` 写的，网页会是 246 CSS 像素宽（按界面设计的像素算的）：交上 `cat /usr/share/phone/sku.json`。
  - 第 2 步的宽度不是 392：交上 `webviewport-webview.log` 里 `the page` 那几行；标题栏写着 `px too wide` 的，连同拍的照片。
  - 必应、哔哩哔哩还是偏、压边或者字叠在一起，而第 2 步对：网站给的页面和容器里的不一样，交上照片和那一页的地址（选项菜单的地址栏 `g` 里），写下标题栏。
  - 哔哩哔哩写「这个网页占用的内存太多」：浏览器的网页上限在这台手机上是 1536 MB（[14](14-tui-route-and-app-framework.md) §5「权限与资源」；开发机的容器里 m.bilibili.com 的网页进程到了约 730–770 MB，6T 上大约还要多一半），交上 `grep -e 'memory' -e 'oom' /run/phone/shell.log` 和 `webviewport-webview.log` 里 `Unable to shrink` 那几行；别的应用里的网页（2 GB 档 512 MB）打开 bilibili.com 本来就装不下，改这一项以前也一样，不算这一项的失败。
- 记到：本节（日期、镜像、第 1 步打出的、每一步对不对和照片）；[14](14-tui-route-and-app-framework.md) §5「引擎接法」里网页宽度那句和「导航与安全」里用户代理那句的「**未上真机**」换成结果；中文和英文一起改。
- 不要：在网页上登录账号、搜私人的东西；把 `webview.log` 里和这次无关的网址发出来（先删掉）。

### 14.127 不用 TWRP 的备份：在手工做过备份的那台 6T 上做一份，和手工的比（2026-12-16，第 020 轮；模拟的手机上 ✓；**未上真机**）

[39](39-oneplus-6t.md) §3.5：`fajita-flash.sh backup` 不带 TWRP，`fastboot boot` 构建自己的启动镜像一次（命令行加 `phone.backup=read`），initramfs 什么分区都不挂（不跑 rmtfs、e2fsck），只起一个 USB 串口，在上面只答读：板子 `backup=` 列的分区和每个 LUN 的 GPT，每个附上手机算的 SHA-256；电脑这边 `yocto/fajita-backup.py` 读、核对，都过了才放进备份目录，最后手机重启回 fastboot。模拟的手机上跑的是 `backup-read` 本身（`yocto/fajita-flash-test.py`、`tools/slots_test.py`）；真机上没看过的：6T 的 dwc3 在 initramfs 里起不起这个串口、udev 给的名字、ModemManager 探它时怎样、电脑上的权限、读 UFS 的速度、`LINUX_REBOOT_CMD_RESTART2 "bootloader"` 能不能让 ABL 停在 fastboot。这台手机（[39](39-oneplus-6t.md) §9.1 那台，备份是在 Nura 的调试 shell 里手工做的）的 `dtbo` 早就擦了，所以 dtbo 还在时 ABL 怎么做，这一项看不到。

- 准备：那台 6T，进 fastboot（关机后按住音量上 + 电源）；它手工做的备份在电脑的 `~/kario-phone-backup/oneplus-fajita-<序列号>/`，不动它；合并这一项以后构建的镜像在 `~/kario-images/`（`boot-oneplus-fajita.img`）；电脑上的用户在 `dialout` 组里（`id -nG | grep -w dialout`，没有就 `sudo usermod -aG dialout $USER` 再重新登录），有 `python3`。
- 跑：
  1. 新的备份放进另一个目录：`B=~/kario-phone-backup/selfread-$(date +%Y%m%d); yocto/fajita-flash.sh -d ~/kario-images -b $B backup 2>&1 | tee ~/selfread.txt`。看着手机屏幕，记下看到了什么（bootloader 的警告、内核的输出、`phone-initramfs: backup mode (phone.backup=read) …` 那几行），和从开始到最后一行用了多久。
  2. 它问要不要擦 `dtbo_a`、`dtbo_b` 时：这台手机的 dtbo 本来就擦了，不应该问；问了就答 `no`，把输出交上来。
  3. 跑着的时候在另一个终端：`ls -l /dev/serial/by-id/; journalctl -k -n 30 --no-pager | grep -i -e acm -e 'new usb'`；有 ModemManager 的话 `journalctl -u ModemManager -n 20 --no-pager`。
  4. 完了以后：`yocto/fajita-flash.sh -b $B backup-check`；再比两份：`H=~/kario-phone-backup/oneplus-fajita-<序列号>; for f in $(cd $H && ls *.img *.bin); do cmp -s $H/$f $B/$f && echo "$f same" || echo "$f DIFFERS"; done; ls $B; cat $B/phone.txt; cat $H/kario.txt`。
  5. `yocto/fajita-flash.sh -d ~/kario-images test`，照常起来到 Kario。
- 应该：
  - 第 1 步中间每个分区一行 `fajita-backup: <名字> <字节数> bytes, as the phone hashed them`（字节数和 [39](39-oneplus-6t.md) §3.5 的大小一样：`persist` 33554432……），`dtbo_a`、`dtbo_b` 各一行 `holds no table of device tree overlays (erased before?): its copy is not kept`；最后一行 `fajita-flash: backup in …; copy it to another disk too …`；手机自己回到 fastboot（`fastboot devices` 有它）。屏幕上有内核的输出和 `backup: USB serial port up on a600000.usb …` 一行。
  - 第 3 步：`usb-Kario_Kario_backup_<序列号>-if00 -> ../../ttyACM0`；内核说 `cdc_acm … ttyACM0: USB ACM device`。
  - 第 4 步：`backup-check` 最后一行 `the backup is this phone's, unchanged, with a whole copy of each of persist modemst1 modemst2 fsg fsc oem_dycnvbk oem_stanvbk; nothing written`；`persist`、`gpt-sda.bin`…`gpt-sdf.bin` 都是 `same`；`modemst1`、`modemst2`、`fsg`、`fsc`、两个 `oem_*` 是 `same`，除非手工那份以后刷过 rmtfs 可写的镜像（`kario.txt` 里 `rmtfs=writable`：基带写过，`DIFFERS` 是对的，记下哪几个）；`boot_b.img` `DIFFERS`（手工那份是 2026-11-21 原厂的，现在两个槽都是 Kario 的）；`$B` 里没有 `dtbo_*.img`，`phone.txt` 里 `stock-boot=no`。
  - 第 5 步和以前一样：手机上什么也没写。
- 不对时：90 秒没有串口，屏幕停在 bootloader 的警告上：ABL 没起来这个镜像，交上照片；有内核输出、最后停在 `backup: …` 一行：抄下那行。`permission denied`：`dialout`。`Device or resource busy`、`no answer`：`sudo systemctl stop ModemManager` 再来一次（脚本只在全部核对过以后才建 `$B`，没有要删的）。某个分区 `DIFFERS` 又说不出原因：两份都留着，交上两边的 `sha256sum`，不要拿新的那份写回任何东西。手机没回 fastboot：按住音量上 + 电源。
- 记到：本节（日期、镜像的提交、用了多久、`~/selfread.txt`、第 3 步的几行、第 4 步的比较）；[39](39-oneplus-6t.md) §3.5、§13.3 的**未上真机**改成实测；中文和英文一起改。
- 不要：删掉、改名或拿 `-b` 指向手工做的那份；为这一项擦 `dtbo`（这台手机上本来就擦了）或刷任何东西；把备份、序列号、IMEI 放进仓库、报告或照片。

### 14.128 6T 上网页用 GPU 流畅不流畅：量流畅的那几页先用 softpipe 滚、再在 Adreno 630 上滚，从 `webview.log` 读（2026-12-16，第 020 轮；宿主机测试 ✓；**未上真机**）

[14](14-tui-route-and-app-framework.md) §5「流畅」：开发机上照 6T 的大小、用 6T 的 Mesa（softpipe），每页滚动时每秒只有 0.5–1.8 帧，没有一个帧间隔在 25 ms 以内；按负责人的规则，6T 上的浏览器要么修好、要么先拿掉。不换镜像能走的只剩一条：网页在 Adreno 630 上合成。`PHONE_WEBVIEW_GPU=1` 时 Shell 给 phone-webview `--gpu`（Skia 用 GL 画，不设 `LIBGL_ALWAYS_SOFTWARE`），沙箱放行渲染节点。这条路在 6T 上从没跑过，§5「CPU 还是 GPU」还估计网页进程照样落到软件光栅器，因为共享内存的合成器不告诉它任何设备（按 Mesa 的代码推的，**未验证**）。2026-12-16 起 phone-webview 每一阵帧结束时往 `/run/phone/webview.log` 写一行：每秒几帧，帧间隔在 1.5 个刷新周期（25 ms）以内的比例，间隔的中位、95 分位和最长，输入等了多久才有帧，拷贝，有没有网页进程用了 GPU（§5「真机上量」）；phone-chatsrv 在 `http://127.0.0.1:8791/web-test/smooth/` 提供 `make web-smooth` 量的那几页，不用联网。要看的：四个长页面用键滚、用手指甩，先照镜像原样（softpipe），再用 GPU；GPU 那一半的行是不是写 `composed on the GPU`；甩信息流（feed）和搜索结果（search）时是不是有 95% 的间隔在 25 ms 以内。到了的话，6T 的 SKU（`sku/skus/oneplus-fajita-t9.toml`）开不开 `web_gpu = true` 由负责人定，这一项不改它。2026-12-19 起 phone-webview 有了在 GPU 上合成的路，6T 的 SKU 也写了 `web_gpu = true`：那以后构建的镜像做 §14.134，不做这一项。

- 准备：装着本轮开发镜像的 6T（§14.16），镜像是这一改合进去以后构建的：手机上 `curl -s http://127.0.0.1:8791/web-test/smooth/ | grep -c 'href=feed'` 打出 1（打出 0：镜像更早，它的 phone-webview 也不写帧的行，这一项跑不了）。配好的蓝牙键盘（§14.7）和触摸屏；电脑上 `ssh root@172.16.42.1`（§14.1 的整机），整项在一次登录里做（后面的步骤用第 1 步的 `n`、`s`、`mark`）；`ls /run/systemd/system/phone-display.service.d/` 是空的（§14.122「准备」）；哪个应用里都没开着别的网页，做的时候也不开（它的地址会进交上去的日志）；45 分钟。第 4、7 步正常重启 Shell，所有应用都会结束：哪里都别留着没存的东西。重启后屏幕一直黑着：照 §14.122「准备」（`systemctl kill --kill-whom=all …`）。
- 跑：
  1. 记下时间、镜像、GPU 的设备节点和日志现在到哪一行：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt; ls -l /dev/dri/
     mark() { echo "-- mark: $*" >> /run/phone/webview.log; }
     n=$(cat /run/phone/webview.log 2>/dev/null | wc -l); s=$(wc -l < /run/phone/shell.log)
     ```

  2. 照镜像原样（softpipe）。浏览器里输入 `http://127.0.0.1:8791/web-test/smooth/`（带 `http://`，用蓝牙键盘打），页面上五个链接：feed、comments、news、search、anim。feed、comments、news、search 一个一个来：
     1. 电脑上 `mark cpu <页面>`（比如 `mark cpu feed`）；手机上打开这一页（方向键移到它的链接按 OK，或者点它），等它画出来，记下几秒（softpipe 上可能要一分钟）。
     2. 按键盘的下方向键十下，两秒左右一下（每按一下页面一次走 0.8 屏）。
     3. 往上甩五下：手指放在页面靠下的地方，快速往上划三分之一屏，还在动的时候抬起；等页面停了再甩下一下。
     4. 什么都不碰等 5 秒，返回到列表。

     然后 `mark cpu anim`，打开 anim，不碰它放 15 秒（浏览器显示标题的话记下标题里的 `anim N`：页面上一秒画了几帧），返回。
  3. 留下这些行：`tail -n +$((n+1)) /run/phone/webview.log > /tmp/smooth-cpu.log; grep -c 'input, ' /tmp/smooth-cpu.log`。
  4. 让 Shell 的网页进程用 GPU（§14.1 的 drop-in，重启手机就没了）：

     ```
     mkdir -p /run/systemd/system/phone-display.service.d
     printf '[Service]\nEnvironment=PHONE_WEBVIEW_GPU=1\n' > /run/systemd/system/phone-display.service.d/webgpu.conf
     systemctl daemon-reload && systemctl stop phone-display && systemctl start phone-display
     systemctl show -p Environment phone-display
     n=$(cat /run/phone/webview.log 2>/dev/null | wc -l); s=$(wc -l < /run/phone/shell.log)
     ```

  5. 第 2 步再来一遍，标记写 `mark gpu <页面>`。
  6. 留下这些行，看 Shell 起了什么、谁在合成：

     ```
     tail -n +$((n+1)) /run/phone/webview.log > /tmp/smooth-gpu.log; grep -c 'input, ' /tmp/smooth-gpu.log
     tail -n +$((s+1)) /run/phone/shell.log | grep -e 'web process for' -e 'its web process ended' > /tmp/smooth-gpu-shell.log; cat /tmp/smooth-gpu-shell.log
     grep 'WPE WebKit' /tmp/smooth-gpu.log; grep -o 'composed on[^:]*' /tmp/smooth-gpu.log | sort | uniq -c
     ```

  7. 回到镜像的默认：

     ```
     rm /run/systemd/system/phone-display.service.d/webgpu.conf
     systemctl daemon-reload && systemctl stop phone-display && systemctl start phone-display
     systemctl show -p Environment phone-display | grep -c WEBVIEW_GPU
     ```

  8. 电脑上取回：`scp 'root@172.16.42.1:/tmp/smooth-*.log' .`；记录用的简短的行：`grep -h -e '^-- mark' -e 'input, ' smooth-cpu.log smooth-gpu.log | sed 's/^phone-webview: view [0-9]*: //'`。
- 应该：
  - 第 1 步：`/dev/dri/` 里有 `card0` 和 `renderD128`，`renderD128` 是 `crw-rw-rw-`（systemd 给渲染节点的默认）。
  - 第 3 步（softpipe）：数大于 0。每页的标记后面大约十行是按键的，`after input, 1 frame in … s; input to the next frame: …`（几下按得连在一起时是几帧），五行是甩的、帧多一些：`after input, N frames in S s: F a second, W% of gaps within 1.5 refresh periods (25 ms), median …, 95th …, worst …; input to the next frame: …; copy … ms a frame; composed on the CPU: no web process has a GPU device open`；anim 的是 `without input, N frames in … s: F a second, …`。照开发机的数，F 在 0.5–2 上下（6T 的核慢，可能更少），W 是 0，等帧几百毫秒到几秒，拷贝 1–4 ms。
  - 第 4 步：`Environment=` 里有 `PHONE_WEBVIEW_GPU=1`。
  - 第 6 步：`/tmp/smooth-gpu-shell.log` 里有 `web process for com.phone.browser: pid N (memory … MB, GPU)`（要看的是 `, GPU`），没有 `its web process ended`。开头那一行写 `pages drawn on the GPU (composed by the GPU)`，那只是 phone-webview 要 WebKit 怎么做；实际怎样看帧的行，两种之一：
    - `composed on the GPU: WPEWebProcess N has /dev/dri/renderD128 open (msm, T ms of GPU time so far)`，T 一行比一行大：Adreno 在合成。这时数就是这一项的答案：feed 和 search 上甩的行的 W 到 95.0 或以上、按键的行等帧最慢 100 ms，按 [14](14-tui-route-and-app-framework.md) §5 的规则 6T 上的网页就算流畅。
    - `composed on the CPU: no web process has a GPU device open`，或者 `composed on the CPU: WPEWebProcess N has /dev/dri/renderD128 open (msm, no GPU time so far)`：GPU 的路落到了 Mesa 的软件光栅器，和 §5 估计的一样（在它上面 Skia 用 GL 画多半比第 3 步还慢）。这也是答案：光开 `web_gpu` 网页不会流畅，要 WPEBackend-fdo 的 EGL 导出（**未实现**）。
  - 第 7 步：`0`；页面和第 2 步一样画得出来。
- 不对时：第 5 步里页面变黑或变白、一直那样，或者页面的位置写着「这个网页崩溃了：正在重新加载…」「这个网页多次崩溃：已停止重新加载。」：拍下屏幕，记下哪一页和那句话（状态里的错误），做第 6 步，再 `grep -e 'the web process ended' -e 'not reloaded' -e EGL -e MESA -e ZINK -e drm /tmp/smooth-gpu.log` 和 `journalctl -k -b --no-pager | grep -i -e msm -e adreno -e a6xx -e 'gpu fault' -e hangcheck | tail -30`，接着做第 7 步（写下 GPU 那一半从哪一页起没做）。`/tmp/smooth-gpu-shell.log` 里有 `its web process ended; in place of the page: … (memory peak …; kernel: …)`：把那一行整个交上（括号里怎么读见 §14.29）。第 6 步 Shell 的那一行没有 `, GPU`：Shell 没给 GPU，要么 `ls /dev/dri/renderD*` 什么都没有，要么变量没到 Shell（`tr '\0' '\n' < /proc/$(systemctl show -p MainPID --value phone-display)/environ | grep WEBVIEW`）。第 1 步的 `renderD128` 不是 `crw-rw-rw-`：网页进程用它自己的用户可能打不开，行里因此写 composed on the CPU；记下来。`composed on: not known (…)`：交上那一行，括号里写着 phone-webview 为什么分不清。页面画得出来、第 3 步的数却是 0：镜像的 phone-webview 早于这一改。第 2 步 2 分钟还画不出来：照 §14.29。
- 记到：本节：日期、镜像、第 1 步的 `ls -l /dev/dri/`，一张表，每页、每一半：载入几秒；甩的行的每秒几帧、25 ms 以内的比例、95 分位和最长间隔（五行里最差的）；按键的行等帧的中位和最慢；谁在合成（`composed on …`）；anim 每秒几帧。`smooth-cpu.log`、`smooth-gpu.log`、`smooth-gpu-shell.log` 交给负责人。[14](14-tui-route-and-app-framework.md) §5「CPU 还是 GPU」的「**未验证**」（用 GPU 时网页进程落到软件光栅器）和「真机上量」的「**未上真机**」换成 6T 上看到的；中文和英文一起改。`sku/skus/oneplus-fajita-t9.toml` 写不写 `web_gpu = true`（GPU 那一半 feed 和 search 甩的行到 95% 或以上时）由负责人定，不是这一项的事。
- 不要：做完还留着 `webgpu.conf`，或者带着它用手机；做的时候打开别的网站（交上去的日志里会有它们的地址）；GPU 那一半的行写着 composed on the CPU 时，把第 5 步的数当成 GPU 的记。

### 14.129 挂起被谁拦着：6T 的内核上写一把外来的唤醒锁，看自测和 Shell 点它的名；记下 6T 的唤醒源（2026-12-17；单元测试 ✓；**未上真机**）

[28](28-battery.md) §3「挂起被谁拦着」、[24](24-sku-framework.md) §8.10.4：写回 `wakeup_count` 被拒、读它等过 3 秒时，`hal/pm` 说出持着的唤醒锁（`/sys/power/wake_lock`）和活跃的唤醒源（`/sys/class/wakeup/*`），不是 Kario 拿的唤醒锁标 `(foreign)`，Shell 按它们数、待机报告列一张 `What held suspends up`。单元测试用的是假的 sysfs；自测的「挂起被谁拦着」要内核有用户态唤醒锁（CONFIG_PM_WAKELOCKS），6T 的内核有（bring-up 镜像的 `phone-bringup` 就是一把），QEMU 的 GKI 模拟器也有：GKI 模拟器（android12-5.10）上跑过、过了（2026-12-17，[28](28-battery.md) §3），6T 上还没跑。6T 上不是厂商的 BSP，没有厂商的守护进程拿锁，厂商的唤醒源这一项看不到（**要真的厂商 BSP**）；看得到的是：真的内核点不点得出一把写进去的锁、Shell 的日志怎么写、6T 自己的驱动有哪些唤醒源。

- 准备：装着本轮开发镜像的 6T（§14.16），镜像是这一改合进去以后构建的；电脑上 `W` 照 §14.1 的整机，`ssh root@172.16.42.1`；手机亮着屏，插着 USB；15 分钟。第 3 步要拔线、熄屏几分钟。
- 跑：
  1. USB 控制台里：`cat /sys/power/wake_lock; ls /sys/class/wakeup | wc -l`。bring-up 镜像上 `wake_lock` 里是 `phone-bringup`：`systemctl stop phone-bringup-awake`，再 `cat /sys/power/wake_lock`，要是空的。
  2. 电脑上：`$W --only '^挂起被谁拦着' selftest collect`。
  3. Shell 怎么说一把外来的锁：USB 控制台里 `echo tester_hold > /sys/power/wake_lock; s=$(wc -l < /run/phone/shell.log)`，拔掉 USB 线，按电源键熄屏，等 2 分钟，插上线、亮屏，再进控制台：`tail -n +$((s+1)) /run/phone/shell.log | grep -e 'sleep: awake' -e 'waits on' -e 'aborted'`；然后 `echo tester_hold > /sys/power/wake_unlock; cat /sys/power/wake_lock`。
  4. 6T 的唤醒源（亮着屏、插着线）：`for d in /sys/class/wakeup/wakeup*; do printf '%s %s %s %s\n' "$(cat $d/name)" "$(cat $d/active_count)" "$(cat $d/active_time_ms)" "$(cat $d/prevent_suspend_time_ms 2>/dev/null || echo -)"; done | sort -k2 -n | tail -25`。
  5. 做 §14.19 第 2 项的一夜时（不用另外做一夜）：早上的待机报告里有没有 `What held suspends up` 这一节，有的话整节抄下。
- 应该：
  - 第 1 步：停了 `phone-bringup-awake` 以后 `wake_lock` 是空的。
  - 第 2 步：用例过了；`selftest.log` 里三行 `PHONE-SUSPEND-HOLDER: held: wake lock selftest-vendor (foreign; …)`、`PHONE-SUSPEND-HOLDER: armed: suspend aborted by a wake-up event; held by wake lock selftest-vendor (foreign; …)`、`PHONE-SUSPEND-HOLDER: released: the wake-up count came (N, was M)`，N 比 M 大。跑了 0 个用例：镜像早于这一改。
  - 第 3 步：有一行 `sleep: awake (wake lock tester_hold (foreign))`；这 2 分钟里没有挂起（`/sys/power/suspend_stats/success` 前后一样）；`wake_unlock` 以后 `wake_lock` 是空的。
  - 第 4 步：每行一个唤醒源：名字、活跃过几次、活跃了多久（毫秒，亮着屏时多半是 0）、`prevent_suspend_time_ms`（没开自动挂起，应该是 0 或 `-`）；有一行 `tester_hold` 和一行 `selftest-vendor`（内核给每把用户态唤醒锁一个唤醒源，放掉以后也留着），活跃时间是 0。
  - 第 5 步：一夜里有挂起被取消时有这张表，每行是取消了几次、等计数过界几次、每小时几次、类别、名字；没有被取消、也没有等过界时没有这一节，这也是答案。
- 不对时：第 2 步写着 `needs sleep: the wake lock … is held`：第 1 步的锁没停，或者还有别的锁（抄下 `cat /sys/power/wake_lock`）；写着 `needs wake-locks: …`：这个内核没有 `/sys/power/wake_lock`，抄下那一行。用例失败写着 `the wake-up count did not come in 10s … held by …`：抄下 `held by` 后面的，那是 6T 上一直活跃的唤醒源；写着 `written back with it held: <nil>, want it refused`：内核收下了计数，抄下整行和 `uname -r`；写着 `the kernel's autosleep is on (…)`：有程序开了自动挂起，抄下整行和 `cat /sys/power/autosleep`，再 `echo off > /sys/power/autosleep`。第 3 步手机挂起了（`success` 涨了）、或者那一行写的是 `wake lock tester_hold` 没有 `(foreign)`：镜像早于这一改，或者 Shell 没读到锁，交上那几行和 `cat /sys/power/wake_lock`。
- 记到：本节（日期、镜像、第 2 步的三行、第 3 步的几行、第 4 步的列表、第 5 步的表或「没有这一节」）；[28](28-battery.md) §3「挂起被谁拦着」和 [24](24-sku-framework.md) §8.10.4 的「**未上真机**」换成 6T 上看到的（厂商的唤醒源照旧**要真的厂商 BSP**）；中文和英文一起改。
- 不要：做完还留着 `tester_hold` 或 `selftest-vendor`（`cat /sys/power/wake_lock` 要是空的）；拿着锁过夜；为这一项开自动挂起（`/sys/power/autosleep`）。

### 14.130 重度用户的快慢：每个应用的冷启动和热启动、几千个联系人和几千条短信时的按键到上屏、每个进程的内存（2026-12-17，第 019 轮；开发机上 ✓；**未上真机**）

[37](37-motion.md) §9：开发机上整套绑在一个核上，放一份重度用户的数据（`tools/perf/seed.py`：3000 个联系人、300 个会话约 5000 条短信，最新的一个会话 3000 条，500 张照片）和一套固定的操作（`tools/perf/apps.play`：11 个应用各冷启动一次，5 个热启动；通讯录滚动、搜索、打开，拨号盘打号，短信列表和长会话，相册滚动和看大图，设置的几页进出），找出最慢的十条路，软件上的几条改了（几千条的列表只带跟着屏幕的一段，搜索不再分配内存），别的排了任务；6T 上的数是按 §9.1 的倍数**估算**的。这一项在 6T 上放同样的数据、同样的操作，把估算换成实测。数据放在 `/tmp/kp` 下单独的模拟目录里，Shell 用模拟的服务（`--services spawn`，和套件在 chroot 里一样），用户自己的联系人、短信、照片和设置都不碰；量的时候 `phone-display` 停着，做完再起来。

- 准备：装着本轮开发镜像的 6T（§14.16），镜像是这一改合进去以后构建的（更早的也能跑，量的是改之前的，见「不对时」）；电脑上本轮的 kario 树和 python3，`ssh root@172.16.42.1`（§14.1 的整机）进得去；手机亮着屏、插着 USB、电量 50% 以上，摸着不烫（烫的话先放 5 分钟）；25 分钟，其中三遍操作约 10 分钟，手机自己动，不要碰它。第 2 步停掉 `phone-display`，所有应用都会结束：哪里都别留着没存的东西。第 4 步以后屏幕一直黑着：照 §14.1（`systemctl kill --kill-whom=all --signal=SIGKILL phone-display; systemctl reset-failed phone-display; systemctl start phone-display`）。
- 跑：
  1. 电脑上（kario 树的根）做数据，和操作一起放到手机上（数据约 65 MB，放在内存里的 `/tmp`）：

     ```
     python3 tools/perf/seed.py --examples examples build/perf-seed
     P=root@172.16.42.1
     ssh $P 'rm -rf /tmp/kp && mkdir -p /tmp/kp/seed'
     tar -C build/perf-seed -cf - . | ssh $P 'tar -xf - -C /tmp/kp/seed'
     scp tools/perf/apps.play $P:/tmp/kp/
     ```

  2. 手机上（`ssh root@172.16.42.1`，第 2 到 4 步在一次登录里做：第 3 步用这里定义的 `run`）：记下日期、镜像，停掉显示服务，定义一遍的做法：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt; grep MemTotal /proc/meminfo
     systemctl stop phone-display
     run() {
       rm -rf /tmp/kp/sim && mkdir -p /tmp/kp/sim/state && cp -R /tmp/kp/seed/. /tmp/kp/sim/state/
       (cd /tmp && PHONE_PAINT_PLAY=/tmp/kp/apps.play PHONE_PAINT_TRACE=1 PHONE_PAINT_INPUTS=/tmp/kp/run$1.inputs.jsonl \
         setsid phone-shell --services spawn --gui auto --stay-on --sim-dir /tmp/kp/sim > /tmp/kp/run$1.log 2>&1 < /dev/null &)
       i=0; while [ $i -lt 900 ] && ! grep -q -E '"state": "(done|failed)"' /tmp/kp/sim/run/paint-stats.json 2>/dev/null; do sleep 2; i=$((i+2)); done
       echo "run $1: $i s"; cp /tmp/kp/sim/run/paint-stats.json /tmp/kp/run$1.json
       s=$(cat /tmp/kp/sim/run/shell.pid); rm -f /tmp/kp/sim/run/shell-dump.json; kill -USR1 $s
       i=0; while [ $i -lt 10 ] && [ ! -s /tmp/kp/sim/run/shell-dump.json ]; do sleep 1; i=$((i+1)); done
       cp /tmp/kp/sim/run/shell-dump.json /tmp/kp/run$1.dump.json
       for d in /proc/[0-9]*; do
         p=${d#/proc/}; q=$p
         while [ -n "$q" ] && [ "$q" != "$s" ] && [ "$q" -gt 1 ]; do q=$(cut -d' ' -f4 /proc/$q/stat 2>/dev/null); done
         [ "$q" = "$s" ] && echo "$p $(cat $d/comm) $(awk '/^Pss:/ {p=$2} /^Rss:/ {r=$2} END {print p+0, r+0}' $d/smaps_rollup 2>/dev/null)"
       done > /tmp/kp/run$1.mem.txt
       for f in /tmp/kp/sim/run/*.log; do [ -f "$f" ] && cp "$f" /tmp/kp/run$1.${f##*/}; done
       kill $s; i=0; while [ $i -lt 20 ] && kill -0 $s 2>/dev/null; do sleep 1; i=$((i+1)); done
     }
     ```

  3. 三遍，每遍从同样的数据开始、应用都是冷的；做完把显示服务起来：`run 1; run 2; run 3; systemctl start phone-display`。每遍屏幕上自己开关应用、滚列表、打字，约 2–3 分钟（开发机上一遍 65 秒）。
  4. 电脑上取回、出表，再清掉手机上的：

     ```
     mkdir -p build/perf-6t && scp "$P:/tmp/kp/run*" build/perf-6t/
     python3 tools/perf/apps.py report build/perf-6t | tee build/perf-6t/report.txt
     grep -h 'nodes, cut' build/perf-6t/run?.log
     ssh $P 'rm -rf /tmp/kp'
     ```

  5. 平常的数据下（不放数据、不放操作，可以和 §14.19 的一天一起做）：开机以后每个应用用手第一次打开一遍，再在手机上 `journalctl -b -u phone-display --no-pager | grep -E ' ready .* after start| first page shown ' > /tmp/apps-asis.txt`，电脑上 `$W mem`（套件的一步，`W` 照 §14.1 的整机）记下每个进程的 PSS。
- 应该：
  - 第 3 步每遍打出 `run N: S s`，S 不到 900；`/tmp/kp/runN.json` 里是 `"state": "done"`。
  - 第 4 步：`report.txt` 有 `cold start`（11 个应用，每个三遍）、`warm open`（5 个）、`scenes`（contacts-scroll、contacts-search、contacts-open、dialer-type、messages-list、messages-thread-open、messages-thread-scroll、gallery-scroll、gallery-photo、settings-pages）和 `memory` 四张表。和 [37](37-motion.md) §9.2 表里「6T（估算）」一列比：每个数在估算的一倍以内是估算对了；慢出一倍以上的记下是哪一行。`gallery-photo`（Shell 在主循环上解码照片，排了任务 00091-wt-photodecode）是最慢的一行，估计 170–260 ms；`messages-thread-open`（会话现在按页读，[37](37-motion.md) §9.8）估计 70–125 ms；别的场景的中位数估计在 25–55 ms。
  - 镜像有实时输入框的回答（2026-12-17，[23](23-renderer-protocol.md) §3.1 的 `answer`）时，`report.txt` 还有第五张表 `answers of live fields`：`contacts-search`、`dialer-type` 两行，从打一个字到应用回答的那一页（搜索的结果、智能拨号的列表）上屏的中位数和 p95（[37](37-motion.md) §2.15）。它比 `scenes` 表里同一行长，多出来的是应用做那一页（`app` 一列）和等下一次翻页；键数不比 `scenes` 里同一行多（打了以后页面没变的键没有回答）。开发机上（[37](37-motion.md) §9.2 表下面）通讯录的中位数 23.8 ms、p95 29.2 ms，拨号盘 30.5 / 39.2 ms，比回显晚约一个面板周期（60 Hz 16.7 ms）：回显那一帧刚上屏，应用回答的那一页最早在下一次翻页上屏。6T 上**估计**中位数 40–60 ms（回显的估算 25–35 ms 加一个周期，应用慢的话更多）。每个键都该有回答，第一个也是；一行的键数比 `scenes` 里同一行少，多半是页面没变的键。
  - `grep 'nodes, cut'` 什么都不打（没有超过 Shell 上限的页）。
  - 内存：`phone-paint` 约 160–190 MB（1080×2340 的几张整屏图，[37](37-motion.md) §2.7），`shell` 60–80 MB，每个应用 3–20 MB（`com.phone.contacts`、`com.phone.dialer` 带着 3000 个联系人，10–15 MB），合计约 440 MB（[37](37-motion.md) §9.2）。
  - 第 5 步：每个应用第一次打开有一行 `… ready … after start` 和一行 `… first page shown … after start`，和第 4 步的冷启动比（平常的数据少，应该更快）。
- 不对时：
  - `run N: 900 s` 或者 json 里是 `"state": "failed"`：抄下 `grep -o '"play": {[^}]*}' /tmp/kp/runN.json`（停在操作的哪一行、为什么）和 `tail -30 /tmp/kp/runN.log`；常见的是一页 20 秒还没出来（6T 比估算慢得多），这也是答案，记下哪个应用。
  - 屏幕一直黑着、`/tmp/kp/sim/run/paint-stats.json` 一直没有：`systemctl is-active phone-display` 要是 `inactive`（还开着的话它占着屏幕），再看 `tail -30 /tmp/kp/run1.log`。
  - 屏幕上出了开机向导或者锁屏：电脑上的数据早于这一改（没有 `shell/setup.json`），第 1 步重做。
  - `grep 'nodes, cut'` 打出 `com.phone.contacts: screen list has 3002 nodes, cut to 1000` 一类的行：镜像早于这一改，量的是改之前的 6T；数照样记下（标明「改之前」），镜像换了以后再做一次。
  - `runN.dump.json` 是空的：内存表里的应用按进程名（`phone-app-…`）列，照样记。
  - 没有 `answers of live fields` 表：`grep -c '"answer"' build/perf-6t/run1.inputs.jsonl` 是 0 就是镜像早于 2026-12-17，别的四张表照样记，镜像换了以后再量这一张。有这张表，可一行的键数不到 `scenes` 里同一行的一半：抄下 `grep '"answer"' build/perf-6t/run1.inputs.jsonl | head -n 5` 和 `scenes` 里那一行，交给负责人。
- 记到：本节（日期、镜像、`report.txt` 的四张表和有的话 `answers of live fields`、每遍的秒数）；[37](37-motion.md) §9.2 的「6T（估算）」换成实测、§9.4 的最慢十条按实测排，「**未上真机**」去掉，中文和英文一起改；`build/perf-6t/` 整个交给负责人。
- 不要：把数据放进用户自己的状态目录（只用 `/tmp/kp/sim`）；做完还停着 `phone-display`；留着 `/tmp/kp`（在内存里）；跑的时候拔线、按键或者碰屏幕（放的操作和手的混在一起，数就不对了）。

### 14.131 改短的软键和标题整个显示：Copiar correo、Crear copia、Terminar ya、複製電子郵件（2026-12-18；宿主机测试 ✓；**未上真机**）

[40](40-testing.md) §7「两种直板机上一个都不截，标题也量」：phone-paint 的测试在 bar-t9（240 逻辑像素宽）和 bar-qwerty（320 宽）上、四种语言里量每个软键标签和页面标题，被截的 41 个标签和 1 个标题都改短了，常用词的译法记在 `i18n/glossary.json`。6T 的屏和 bar-t9 一样是 240 逻辑像素宽（1080 像素，缩放 4.5），两种直板机里窄的那种在 6T 上看得到；bar-qwerty 和文字界面看不到，只有宿主机测试。要看的：真机的字体量出来和测试的一样，改短的字整个显示，意思看得懂。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16）；设置里的粗体文字、大字号都关着；通讯录里有一个带邮箱的联系人（没有就新建一个，邮箱随便填）；15 分钟。
- 跑：
  1. 设置 › 语言（Idioma）选 Español。
  2. 通讯录（Contactos）：打开那个联系人，焦点移到邮箱那一行；拍软键。
  3. 设置（Configuración）› 我的设备（Mi dispositivo）› 备份与恢复（Copia de seguridad）：焦点移到「Crear copia」按钮上，拍软键；按下去，拍打开的那一页的标题，再返回（不用真的备份）。
  4. 设置 › 健康使用手机（Bienestar digital）› 屏幕使用时间（Tiempo de uso）› 停用时间（Tiempo de inactividad）：选「Empezar la inactividad ahora」。回到待机界面，打开贪吃蛇（Serpiente），出来系统的「Tiempo de uso」页：焦点依次移到「15 minutos más」「Terminar esta inactividad」「Aceptar」三行上，各拍一张软键；最后在「Terminar esta inactividad」那行按中键。
  5. 设置 › 语言（Idioma）选繁體中文，回到通讯录，焦点放在同一个联系人的邮箱那一行；拍软键。
  6. 试完把语言换回原来的。
- 应该：第 2 步中键「Copiar correo」，按下去复制邮箱；第 3 步中键「Crear copia」，打开的那一页标题「Copia de seguridad del teléfono」整个显示；第 4 步三行的中键依次是「15 min más」「Terminar ya」「Aceptar」，行上的字还是长的，按「Terminar ya」以后停用时间结束、贪吃蛇打开；第 5 步中键「複製電子郵件」。每个软键和标题都整个显示，结尾**没有**「…」，也不和旁边的键挤在一起；意思对得上。觉得哪个词别扭的，写下来并附上更好的说法（要和 `i18n/glossary.json` 里的说法一致，或者说明为什么词汇表该改）。
- 记到：本节（日期、镜像、每一步的照片，哪个键或标题有「…」）；[40](40-testing.md) §7 这一段的「**未上真机**」换成结果；中文和英文一起改。真机上被截、测试却说放得下的，写下是哪个、哪种语言：说明真机的字体和 CI 的不一样。
- 不要：开着大字号或粗体文字试（那两种还没检查，会截，是已知的）；第 3 步真的开始备份；第 4 步以后还开着停用时间（设置里看一眼「Tiempo de inactividad」是关的）；为这一项改别的设置。

### 14.132 改短的列表行和计算器的键整个显示：Respuesta de teclas、Tasa de refresco、Bloquear tras apagar、Abre (（2026-12-19；宿主机测试 ✓；**未上真机**）

[40](40-testing.md) §7「菜单、列表行和对话框也量，表里的也跟上」：phone-paint 的测试在 bar-t9（240 逻辑像素宽）和 bar-qwerty（320 宽）上、四种语言里量每个菜单项、列表行的标题和对话框，被截的 7 个软键标签、21 个列表行和 1 个对话框标题都改了字（应用商店涨价那行改成折行）。6T 的屏和 bar-t9 一样是 240 逻辑像素宽，看得到；bar-qwerty 只有宿主机测试。要看的：真机的字体量出来和测试的一样，改短的行和键整个显示，意思看得懂。

- 准备：装着合并这一项以后构建的镜像的 6T（§14.16）；设置里的粗体文字、大字号都关着；10 分钟。
- 跑：
  1. 设置 › 语言（Idioma）选 Español。
  2. 设置（Configuración）› 辅助功能（Accesibilidad）：拍「Respuesta de teclas」「Acceso directo」「Balance de sonido」三行（焦点不放在上面，行尾的值也拍进去）。
  3. 设置 › 显示与亮度（Pantalla y brillo）：拍「Tasa de refresco」那一行；设置 › 指纹与密码（Huellas y PIN）：拍「Bloquear tras apagar」那一行。
  4. 打开计算器（Calculadora），焦点依次移到「(」「)」两个键上，各拍一张软键。
  5. 设置 › 语言（Idioma）选 English，回到设置 › 指纹与密码（Fingerprints and PIN），拍「Lock after screen off」那一行；计算器里焦点放在「(」上，拍软键。
  6. 试完把语言换回原来的。
- 应该：第 2、3、5 步的行标题整个显示，结尾**没有**「…」，和行尾的值不挤在一起；第 4 步中键「Abre (」「Cierra )」，第 5 步「Left paren」，整个显示；意思对得上。觉得哪个词别扭的，写下来并附上更好的说法（要和 `i18n/glossary.json` 里的说法一致，或者说明为什么词汇表该改）。
- 记到：本节（日期、镜像、每一步的照片，哪一行或哪个键有「…」）；[40](40-testing.md) §7 那一段的「**未上真机**」换成结果；中文和英文一起改。真机上被截、测试却说放得下的，写下是哪个、哪种语言：说明真机的字体和 CI 的不一样。
- 不要：开着大字号或粗体文字试（那两种还没检查，会截，是已知的）；为这一项改别的设置。

### 14.133 6T 上的退路：关掉 GPU 路径，量流畅的那几页由 llvmpipe 合成，从 `webview.log` 读（2026-12-19；宿主机测试 ✓，QEMU ✓；**未上真机**）

[14](14-tui-route-and-app-framework.md) §5「CPU 还是 GPU」：2026-12-19 起带网页视图的镜像里 Mesa 带 LLVM，GPU 不合成网页的地方（`web_gpu` 关着，或者 GPU 路径起不来）由 llvmpipe 合成，一个大核一个线程（6T 的四个 Gold 核）；softpipe 在 6T 的大小上每秒只有 0.5–1.8 帧（§14.128）。开发机上照 6T 的大小，llvmpipe 滚动时每秒 27–47 帧，18–84% 的间隔在 25 ms 以内（§5「流畅」，是上限：6T 的核慢）。要看的：在 6T 上一定关着 GPU 路径滚同样几页，从 `webview.log` 的帧行读，还有它写是哪个光栅器的那一行（llvmpipe、4 个线程）。这一项什么都不打开，SKU 照旧；GPU 路径是 §14.128 的事。

- 准备：装着本轮开发镜像的 6T（§14.16），镜像是这一改合进去以后构建的：手机上 `ls /usr/lib/libLLVM.so.*` 列出一个文件（没有：镜像早于这一改，它的 Mesa 没有 llvmpipe，这一项做不了），`curl -s http://127.0.0.1:8791/web-test/smooth/ | grep -c 'href=feed'` 打出 1。蓝牙键盘配好（§14.7），还有触摸屏；电脑上 `ssh root@172.16.42.1`（完整镜像，§14.1），整项在一次登录里做（后面的步骤用第 2 步的 `n` 和 `mark`）；哪个应用里都没开别的网页，做的时候也不开；30 分钟。第 2、5 步干净地重启 Shell，所有应用都会结束：别留没存的东西。重启后屏幕一直黑：§14.122 的准备。
- 跑：
  1. 记下时间、镜像、LLVM 和各核的 capacity：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt; ls -l /usr/lib/libLLVM.so.*
     cat /sys/devices/system/cpu/cpu*/cpu_capacity | tr '\n' ' '; echo
     ```

  2. 给 Shell 的网页进程关掉 GPU 路径（§14.1 的 drop-in，下次开机就没了），记下日志现在到哪一行：

     ```
     mkdir -p /run/systemd/system/phone-display.service.d
     printf '[Service]\nEnvironment=PHONE_WEBVIEW_GPU=0\n' > /run/systemd/system/phone-display.service.d/webcpu.conf
     systemctl daemon-reload && systemctl stop phone-display && systemctl start phone-display
     mark() { echo "-- mark: $*" >> /run/phone/webview.log; }
     n=$(cat /run/phone/webview.log 2>/dev/null | wc -l)
     ```

  3. 照 §14.128 的第 2 步做，标记用 `mark llvmpipe <页>`：浏览器里开 `http://127.0.0.1:8791/web-test/smooth/`；feed、comments、news、search 每页依次：打标记，打开等它画出来（记下秒数），按下键十次、大约两秒一次，往上甩五次，5 秒不碰，返回；然后 `mark llvmpipe anim`，开 anim，15 秒不碰，返回。
  4. 留下这些行，看是谁合成的、网页进程有多少线程：

     ```
     tail -n +$((n+1)) /run/phone/webview.log > /tmp/smooth-llvmpipe.log; grep -c 'input, ' /tmp/smooth-llvmpipe.log
     grep -e 'drawn on the' -e 'software rasterizer' /tmp/smooth-llvmpipe.log | sort | uniq -c
     grep -o 'composed on[^:]*' /tmp/smooth-llvmpipe.log | sort | uniq -c
     for p in $(pidof WPEWebProcess); do echo "$p: $(ls /proc/$p/task | wc -l) threads"; done
     ```

  5. 回到镜像的默认：

     ```
     rm /run/systemd/system/phone-display.service.d/webcpu.conf
     systemctl daemon-reload && systemctl stop phone-display && systemctl start phone-display
     ```

  6. 在电脑上取回：`scp root@172.16.42.1:/tmp/smooth-llvmpipe.log .`；简短的记录：`grep -h -e '^-- mark' -e 'input, ' smooth-llvmpipe.log | sed 's/^phone-webview: view [0-9]*: //'`。
- 应该：
  - 第 1 步：一个 `libLLVM.so.22.1`，约 55 MB（QEMU 的网页镜像里是 55 364 008 字节；6T 用的是同样的包，[42](42-gpu-rendering.md) §5）；capacity 大约 `385 385 385 385 1024 1024 1024 1024`。
  - 第 4 步：数大于 0；有 `pages drawn on the CPU (composed by Mesa's software rasterizer)` 和 `phone-webview: Mesa's software rasterizer: llvmpipe (LLVM 22.1.8, 128 bits), OpenGL ES 3.2 Mesa 26.0.5, 4 threads (LP_NUM_THREADS)`（QEMU 的网页镜像也这么写，只是线程数是它的）；每行帧行都是 `composed on the CPU`；每个网页进程不到 100 个线程。甩动那几行的每秒帧数和 25 ms 以内的间隔：按开发机的数最多 27–47 帧、18–84%，按键那几行的等待 34–52 ms；6T 的核慢，多半更少，但比 softpipe 的每秒 0.5–1.8 帧高得多。
- 不对时：`Mesa's software rasterizer: softpipe, …`：镜像的 Mesa 不带 LLVM（镜像里没有 `yocto/kas/webview.yml` 的这一改）：记下镜像，停下。`… not known (…)`：把这一行发来，括号里是为什么。有 `the web process ended` 的行，或者页面上是「这个网页崩溃了：正在重新加载…」：记下哪一页，把第 4 步的线程数和 `grep -e 'the web process ended' -e 'thread' /tmp/smooth-llvmpipe.log` 发来（llvmpipe 的线程算在网页 uid 的 256 个任务里，§5）。2 分钟画不出页面：§14.29。
- 记到：本节：日期、镜像、第 1 步的几行、第 4 步写光栅器的那一行和线程数，一张每页的表：载入的秒数；甩动行的每秒帧数、25 ms 以内的比例、95 分位和最慢的间隔（五行里最慢的）；按键行等待的中位数和最慢；anim 的每秒帧数。`smooth-llvmpipe.log` 交给负责人。[14](14-tui-route-and-app-framework.md) §5 里这条退路的「**未上真机**」（「CPU 还是 GPU」和「流畅」）换成 6T 上看到的，中文和英文一起改。只有退路合成时 6T 留不留浏览器，是负责人的决定，不是这一项的。
- 不要：做完还留着 `webcpu.conf`，或者带着它用手机；做的时候开别的网站（发出去的日志里会有它们的地址）。

### 14.134 6T 上网页在 Adreno 630 上合成、帧经 DMA-BUF 交出：流畅的那几页和哔哩哔哩的手机首页，GPU 和 CPU 各量一遍（2026-12-19；QEMU 的 virgl 上 ✓；**未上真机**）

[14](14-tui-route-and-app-framework.md) §5「CPU 还是 GPU」：2026-12-19 起 phone-webview 有了真正在 GPU 上合成的路，WPEBackend-fdo 的 DMA-BUF 池：网页进程用 GLES 在渲染节点上把页面画进 phone-webview 用 GBM 建的缓冲，phone-webview 再把每帧拷进视图的共享内存（[42](42-gpu-rendering.md) §4.9）。6T 的 SKU 写了 `web_gpu = true`，这以后构建的镜像默认就走这条路；起不来时 phone-webview 写一行原因，照旧经共享内存、在 CPU 上合成。它只在 QEMU（virtio-gpu 加 virgl）上跑过，6T 上从没跑过。§14.128 是这一改以前的那一轮；这一改以后构建的镜像做这一项，不做 §14.128。要看的：Adreno 上 GPU 的路起没起来（开头那一行）；画面对不对；流畅的那几页和哔哩哔哩的手机首页上，GPU 那一半甩的行是不是有 95% 的间隔在 25 ms 以内、按键的行等帧是不是在 100 ms 以内；拷贝一帧多久（6T 的大小上每帧从 GPU 的缓冲读 7.8 MB；它决定要不要让渲染器直接拿 DMA-BUF 去合成，[42](42-gpu-rendering.md) §4.9）；网页进程用了多少 GPU 时间；phone-webview、网页进程和渲染器 phone-paint 每帧用多少 CPU。

- 准备：装着本轮开发镜像的 6T（§14.16），镜像是这一改合进去以后构建的：手机上 `grep -ac 'frames by DMA-BUF' /usr/lib/phone/bin/phone-webview` 打出的数不是 0（是 0：镜像更早，做 §14.128）。配好的蓝牙键盘（§14.7）和触摸屏；手机连着 Wi-Fi（哔哩哔哩那一页要联网）；电脑上 `ssh root@172.16.42.1`（§14.1 的整机），整项在一次登录里做（后面的步骤用第 1 步的 `n`、`mark`、`cpu`）；`ls /run/systemd/system/phone-display.service.d/` 是空的（§14.122「准备」）；哪个应用里都没开着别的网页，做的时候也不开（它的地址会进交上去的日志）；50 分钟。第 4、7 步正常重启 Shell，所有应用都会结束：哪里都别留着没存的东西。重启后屏幕一直黑着：照 §14.122「准备」。
- 跑：
  1. 记下时间、镜像、GPU 的设备节点和内核里 GPU 的行，定义两个小工具，记下日志现在到哪一行：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt; ls -l /dev/dri/
     dmesg | grep -i -e adreno -e a6xx -e zap | tail -n 5
     mark() { echo "-- mark: $*" >> /run/phone/webview.log; }
     cpu() { for p in /proc/[0-9]*; do c=$(cat $p/comm 2>/dev/null); case "$c" in phone-webview|WPEWebProcess|phone-paint) echo "-- cpu: $c ${p#/proc/} $(cut -d' ' -f14,15 $p/stat)";; esac; done >> /run/phone/webview.log; }
     n=$(cat /run/phone/webview.log 2>/dev/null | wc -l)
     ```

  2. GPU 的路（镜像的默认）。浏览器里输入 `http://127.0.0.1:8791/web-test/smooth/`（带 `http://`，用蓝牙键盘打），等列表画出来，电脑上 `tail -n +$((n+1)) /run/phone/webview.log | grep -e 'WPE WebKit' -e 'no GPU path'`。feed、comments、news、search 一个一个来：
     1. 电脑上 `mark gpu <页面>; cpu`；手机上打开这一页，等它画出来，记下几秒。
     2. 按键盘的下方向键十下，两秒左右一下。
     3. 往上甩五下：手指放在页面靠下的地方，快速往上划三分之一屏，还在动的时候抬起；等页面停了再甩下一下。
     4. 什么都不碰等 5 秒；电脑上 `cpu`；返回到列表。

     然后 `mark gpu anim`，打开 anim，不碰它放 15 秒（记下标题里的 `anim N`），返回。最后哔哩哔哩：`mark gpu bilibili; cpu`，地址栏输入 `https://m.bilibili.com/`，等首页画出来（记下几秒；登录、打开应用一类的提示都关掉，不登录），往上甩五下，等 5 秒，`cpu`，返回。
  3. 留下这些行：`tail -n +$((n+1)) /run/phone/webview.log > /tmp/gpu2-gpu.log; grep -c 'input, ' /tmp/gpu2-gpu.log`。
  4. 让网页在 CPU 上合成（§14.1 的 drop-in，重启手机就没了）：

     ```
     mkdir -p /run/systemd/system/phone-display.service.d
     printf '[Service]\nEnvironment=PHONE_WEBVIEW_GPU=0\n' > /run/systemd/system/phone-display.service.d/webgpu.conf
     systemctl daemon-reload && systemctl stop phone-display && systemctl start phone-display
     n=$(cat /run/phone/webview.log 2>/dev/null | wc -l)
     ```

  5. 第 2 步再来一遍，标记写 `mark cpu <页面>`（由 llvmpipe 合成，§14.133；镜像早于 llvmpipe 那一改时是 softpipe，一页可能要一分钟才画出来；哔哩哔哩 3 分钟还画不出来就记下、返回）。
  6. 留下这些行：`tail -n +$((n+1)) /run/phone/webview.log > /tmp/gpu2-cpu.log; grep -c 'input, ' /tmp/gpu2-cpu.log`。
  7. 回到镜像的默认：

     ```
     rm /run/systemd/system/phone-display.service.d/webgpu.conf
     systemctl daemon-reload && systemctl stop phone-display && systemctl start phone-display
     ```

  8. 电脑上取回：`scp 'root@172.16.42.1:/tmp/gpu2-*.log' .`；记录用的简短的行：`grep -h -e '^-- ' -e 'input, ' -e ' frames, ' -e 'WPE WebKit' -e 'no GPU path' gpu2-gpu.log gpu2-cpu.log | sed 's/^phone-webview: view [0-9]*: //'`。
- 应该：
  - 第 1 步：`/dev/dri/` 里有 `card0` 和 `renderD128`（`crw-rw-rw-`）；内核的行里没有 zap 加载失败一类的。
  - 第 2 步的开头那一行：`pages drawn on the GPU (composed by the GPU: msm on /dev/dri/renderD128, frames by DMA-BUF (XR24, linear))`，没有 `no GPU path`。画面和 CPU 那一半一样：颜色对，不上下颠倒，字清楚，没有花屏。
  - `/tmp/gpu2-gpu.log`：甩的行末尾是 `composed on the GPU (frames by DMA-BUF): WPEWebProcess N has /dev/dri/renderD128 open (msm, T ms of GPU time so far)`，T 一行比一行大；视图的第 10、100、1000……帧各有一行 `view N: M frames, X ms a frame to copy, B buffers on the GPU`，B 不超过 3。feed 和 search 甩的行的 W 到 95.0 或以上、按键的行等帧最慢 100 ms，按 [14](14-tui-route-and-app-framework.md) §5 的规则 6T 上的网页就算流畅；哔哩哔哩的行一样读。拷贝 X 在 QEMU 里没有意义（virgl 把每帧从宿主机读回来，456×512 一帧 11–12 ms），这里第一次有真的数。
  - 第 6 步：开头那一行是 `pages drawn on the CPU (composed by Mesa's software rasterizer)`，甩的行是 `composed on the CPU: no web process has a GPU device open`，还有一行 `phone-webview: Mesa's software rasterizer: llvmpipe …`，数和 §14.133 的 llvmpipe 一样（镜像早于 llvmpipe 那一改时是 `softpipe`，数和 §14.128 的一样，每秒 0.5–2 帧）。
  - 每帧的 CPU：同一页前后两行 `-- cpu:`，每个进程两个数（用户态、内核态，单位 10 ms）的和相减，乘 10 ms，除以这一页按键的行和甩的行的帧数加起来。
- 不对时：
  - 开头那一行没有，有 `phone-webview: no GPU path, frames through shared memory as without the GPU: <原因>`：GPU 的路没起来，两半量的都是 CPU；抄下原因和第 1 步内核的行，第 2 步只做 feed 一页。`Mesa renders on no GPU here` 是 Mesa 在沙箱里没找到 GPU（再抄 `journalctl -k -b --no-pager | grep -i -e landlock -e msm | tail`）；`a test frame read back …` 是 GPU 画了、读回来的不对（`upside down` 是上下颠倒：这条路在 Adreno 上会把页面画倒，所以没用它）。
  - 页面变黑或变白、一直那样，或者页面的位置写着「这个网页崩溃了」：拍下屏幕，记下哪一页，做第 3 步，再 `grep -e 'the web process ended' -e EGL -e MESA -e drm -e 'not read' -e 'buffer on the GPU' /tmp/gpu2-gpu.log` 和 `journalctl -k -b --no-pager | grep -i -e msm -e adreno -e a6xx -e 'gpu fault' -e hangcheck | tail -30`，接着做第 4 步往下。
  - 只在 GPU 那一半颜色不对或者上下颠倒：拍下屏幕；phone-webview 读缓冲的方式和 Adreno 写的不合（[42](42-gpu-rendering.md) §4.9），这也是答案。
  - `a frame not read (N times)`：phone-webview 映射不了 GPU 的缓冲，那几帧没上屏；交上那几行。
- 记到：本节：日期、镜像、第 1 步的输出、两个开头的行，一张表，每页（连哔哩哔哩）、每一半：载入几秒；甩的行的每秒几帧、25 ms 以内的比例、95 分位和最长间隔（五行里最差的）；按键的行等帧的中位和最慢；拷贝每帧几 ms；GPU 时间（这一页前后 T 的差）；phone-webview、网页进程、phone-paint 每帧的 CPU；anim 每秒几帧。[14](14-tui-route-and-app-framework.md) §5「CPU 还是 GPU」和「真机上量」里 6T 的「**未上真机**」换成看到的，[42](42-gpu-rendering.md) §4.9 写上 6T 大小上的拷贝；中文和英文一起改。`gpu2-gpu.log`、`gpu2-cpu.log` 交给负责人。GPU 的路起不来或者不流畅时，6T 留不留 `web_gpu = true` 由负责人定。
- 不要：做完还留着 `webgpu.conf`；做的时候打开别的网站（交上去的日志里有地址）；登录哔哩哔哩；GPU 那一半写着 `no GPU path` 时把它的数当成 GPU 的记。

### 14.135 不带闭源固件的镜像：协处理器的固件从手机自己的分区读，信号、通话、GPU、扬声器、蓝牙都要有（2026-12-19；宿主机测试 ✓，QEMU 上用假的分区 ✓；**未上真机**）

[39](39-oneplus-6t.md) §10.1：2026-12-19 起默认的 6T 镜像不装 `firmware-oneplus-sdm845`，initramfs 在 `switch_root` 之前只读挂上这次启动的槽的 `vendor`、`modem`、`bluetooth`，把 OxygenOS 的固件链到 `/run/phone-firmware/lib`，内核先找那里。它只在 QEMU 的假分区上跑过，手机上从没跑过。要看的：设备树要的文件都链上了，蓝牙和功放的也在；基带、ADSP、CDSP、Wi-Fi、GPU、蓝牙、扬声器和带固件包的镜像一样起来；三个分区一个字节没写；分区里到底有哪些文件（[39](39-oneplus-6t.md) §10.1 第 4 条的**未核实**）。

- 准备：装着本轮开发镜像的 6T，镜像是这一改以后用默认的 kas 构建的（没加 `fajita-closedfw.yml`）：手机上 `cat /sys/module/firmware_class/parameters/path` 打出 `/run/phone-firmware/lib`（空的：镜像更早或带着固件包，不做这一项）。两个槽上都是 OxygenOS 11.1.2.2（[39](39-oneplus-6t.md) §3.2）；插着能打电话的 SIM 卡；配好的蓝牙键盘（§14.7）；手边一台能打进来的电话；附近有 Wi-Fi；电脑上 `ssh root@172.16.42.1`（§14.1 的整机），整项在一次登录里做（后面的步骤用第 1 步的 `s`）；30 分钟。
- 跑：
  1. 记下时间、镜像、这次的槽和 initramfs 的那几行（开机以后尽早做，内核的日志会转走）：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt
     s=$(tr ' ' '\n' < /proc/cmdline | sed -n 's/^androidboot.slot_suffix=//p'); echo "slot $s"
     dmesg | grep 'phone-initramfs: firmware:'
     grep phone-firmware /proc/mounts
     ls -l /run/phone-firmware/lib /run/phone-firmware/lib/qca /run/phone-firmware/lib/qcom/sdm845/OnePlus/enchilada
     ```

  2. 分区里有什么（只要文件名；`dsp` 没挂，这里只读挂上看一眼）：

     ```
     ls -l /run/phone-firmware/parts/*/
     ls /run/phone-firmware/parts/modem$s/image/ /run/phone-firmware/parts/bluetooth$s/image/ /run/phone-firmware/parts/vendor$s/firmware/
     head -n 20 /run/phone-firmware/parts/modem$s/verinfo/ver_info.txt
     mkdir -p /tmp/dsp && { mount -t ext4 -o ro,noload /dev/disk/by-partlabel/dsp$s /tmp/dsp || mount -t vfat -o ro,shortname=lower /dev/disk/by-partlabel/dsp$s /tmp/dsp; } && find /tmp/dsp | head -n 60; umount /tmp/dsp
     ```

  3. 各个协处理器和内核加载固件的行：

     ```
     for r in /sys/class/remoteproc/remoteproc*; do echo "$r $(cat $r/name) $(cat $r/firmware) $(cat $r/state)"; done
     dmesg | grep -i -e 'firmware' -e remoteproc -e zap -e qca -e ath10k -e tfa | tail -n 40
     ```

  4. 信号和通话：状态栏有信号；`mmcli -m any | grep -e 'state' -e 'signal quality' -e 'operator name'`；打一通电话出去、接一通进来，各说十秒，通话里开免提说几句；发一条短信、收一条。
  5. GPU：打开一个网页（6T 的网页在 GPU 上合成，§14.134），然后 `grep -e 'pages drawn on the' -e 'no GPU path' /run/phone/webview.log | tail -n 2; dmesg | grep -i -e zap -e 'gpu hw init' -e a630`。
  6. Wi-Fi 和蓝牙：连上 Wi-Fi，打开一个网页；蓝牙键盘打一行字；`bluetoothctl show | head -n 5`。
  7. 扬声器：设置里试听一个铃声，开着免提放一段声音。
  8. 分区没被写：算一遍三个分区，重启，登录以后再算一遍：

     ```
     for p in vendor modem bluetooth; do sha256sum /dev/disk/by-partlabel/$p$s; done
     ```

- 应该：
  - 第 1 步：三行 `firmware: vendor_<槽> (ext4, /dev/…) mounted read-only`、`modem_<槽> (vfat, …)`、`bluetooth_<槽> (vfat, …)`，槽和 `slot` 那一行一样；`firmware: N linked; the kernel looks in /run/phone-firmware/lib first (firmware_class.path)`；没有 `the device tree names what is not there`。`/proc/mounts` 里三个分区都是 `ro,`。`enchilada/` 里有 `a630_zap.mbn`、`mba.mbn`、`modem.mbn`、`adsp.mbn`、`cdsp.mbn`、`wlanmdsp.mbn`、`ipa_fws.mbn`、`venus.mbn`，`qca/` 里有 `crbtfw21.tlv`，顶上有 `tfa98xx.cnt`。
  - 第 3 步：基带（`4080000.remoteproc`）、adsp、cdsp 都是 `running`；除了第 5 步说的那一次 zap，没有 `Direct firmware load for … failed`、`error -2`。
  - 第 5 步：`pages drawn on the GPU (composed by the GPU: msm on /dev/dri/renderD128 …)`，没有 `no GPU path`。`a630_zap.mbn failed with error -2` 和 `gpu hw init failed: -2` 最多各一行，时间在 initramfs 的 `firmware:` 那几行以前（msm 绑定时还没链好，GPU 到下一次打开 card 时才起来，[42](42-gpu-rendering.md) §5）；在它们以后还有就不对。
  - 第 4、6、7 步和带固件包的镜像一样都好。
  - 第 8 步：重启前后三个数都一样。
- 不对时：
  - 有 `the device tree names what is not there: <文件>`：抄下它和第 2 步的列表；分区里的名字不一样或在别的目录，板子文件的 `[partitions] firmware` 加一行就行（[39](39-oneplus-6t.md) §10.1），交给负责人。
  - 扬声器没声音、别的都好：`ls -l /run/phone-firmware/lib/tfa98xx.cnt; find /run/phone-firmware/parts/ -iname '*tfa*'`，抄下来。
  - 蓝牙起不来：`dmesg | grep -i -e qca -e bluetooth | tail -n 20; ls -l /run/phone-firmware/lib/qca/ /run/phone-firmware/lib/qca/OnePlus/enchilada/`，抄下来。
  - 第 1 步一行 `firmware:` 也没有，或者起不来：回 `fajita-closedfw.yml` 的镜像（[39](39-oneplus-6t.md) §10.1 第 3 条）先用着，交上串口的日志（[39](39-oneplus-6t.md) §7）或 `/sys/fs/pstore/` 里的。
- 记到：本节：日期、镜像、第 1、2 步的输出（只要文件名，不要文件的内容）、第 3 步的 remoteproc 那几行，第 4–8 步每步 ✓ 或 ✗。[39](39-oneplus-6t.md) §10.1 第 4 条的**未核实**换成看到的（哪个文件在哪个分区，`tfa98xx.cnt` 在不在 `vendor` 的 `firmware/`，`dsp` 里有什么），§10.1、[43](43-phone-partitions.md) §1 的两行和 [24](24-sku-framework.md) §8.1 的「**未上真机**」换成看到的；中文和英文一起改。
- 不要：把分区里的文件拷出手机、放进仓库或发给别人（它们是 `CLOSED` 的）；挂分区时去掉 `ro`。

### 14.136 6T 上网页里的视频：H.264、HEVC 由 Venus 解码，AAC 在 CPU 上解；B 站的手机网页、MSE 上的 DASH 和 HLS，再到真的网站（2026-12-19；宿主机测试 ✓；**未上真机**）

[14](14-tui-route-and-app-framework.md) §5「网页里的视频」：带 MP4 网页的镜像（2026-12-19 起开发镜像默认就是；12-28 的发布不是，它从 image-019 那条线切出来，没有这一改）在 SDM845 的 Venus 上经有状态的 V4L2 解网页的 H.264 和 HEVC（GStreamer 的 `v4l2h264dec`、`v4l2h265dec`），AAC-LC 用 FFmpeg 的 `aac` 在 CPU 上解。Shell 把解码器的节点（udev 把它归给 `phone-videodec` 组）交给浏览器的网页进程，`/dev` 里除了 GPU 的渲染节点不给别的。开发机上，下面三页在网页进程的沙箱里用一个软件的替身代替 Venus 放出来了；QEMU 没有解码器，以前三页都说放不了，2026-12-19 晚些时候起（[11](11-platform-architecture.md) §18.1）没有解码器时由 FFmpeg 在 CPU 上解，三页照样放。所以在 6T 上放出来了不等于是 Venus 解的：看第 2 步的描述符和第 4 步的那一行。还没有一帧是 Venus 解的。内核（`linux-sdm845` 7.1）一直编着 `CONFIG_VIDEO_QCOM_VENUS=m`，设备树要的是 `qcom/sdm845/OnePlus/enchilada/venus.mbn`，firmware-oneplus-sdm845 把这个文件装进了镜像（898156 字节）；驱动用它起不起得来，是第 1 步。

- 准备：装着本轮开发镜像的 6T（§14.16），镜像是这一改合进去以后构建的：手机上 `ls /usr/lib/gstreamer-1.0/ | grep -c -E '^libgst(isomp4|mpegtsdemux|hls|videoparsersbad|video4linux2|libav)\.so$'` 打出 6，`curl -s http://127.0.0.1:8791/web-test/mp4/ | grep -c 'href='` 打出 3（0 和 0：镜像不带 MP4 网页，更早的，12-28 的发布就是这样；打出 5 和 3 的是接了 `yocto/kas/no-patented-codecs.yml` 构建的，没有 V4L2 插件；这一项在它们上面都跑不了）。配好的蓝牙键盘（§14.7）和触摸屏；电脑上 `ssh root@172.16.42.1`（§14.1 的整机），第 1 到 5 步在一次登录里做（要用第 1 步的 `s`、`n`）；扬声器音量开到一半上下；没开着别的网页；第 6 步要 Wi-Fi 或者移动数据；30 分钟。「不对时」里的调试那一遍会正常重启 Shell，所有应用都会结束：哪里都别留着没存的东西。
- 跑：
  1. 镜像、Venus 的驱动、它的固件和节点：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt
     lsmod | grep -E '^venus'; ls -l /usr/lib/firmware/qcom/sdm845/OnePlus/enchilada/venus.mbn
     dmesg | grep -i -E 'venus|aa00000|video-codec' | tail -20
     for v in /sys/class/video4linux/video*; do echo "${v##*/} $(cat $v/name)"; done
     ls -l /dev/video*; grep phone-videodec /etc/group
     s=$(wc -l < /run/phone/shell.log); n=$(cat /run/phone/webview.log 2>/dev/null | wc -l)
     ```

  2. 在浏览器里输入 `http://127.0.0.1:8791/web-test/mp4/`（带 `http://`，用蓝牙键盘）；页面上有三个链接。打开「bilibili's mobile page: MP4」（照 B 站手机网页放视频的样子做的本地副本：渐进的 MP4，H.264 High 和 AAC-LC）；标题写 `MP4 ready`。点画面（播放按钮盖着它）：标题数着秒（`MP4 0.4 s`……），然后写 `MP4 played: H.264+AAC`；画面是 FFmpeg 的测试图，响两秒 440 Hz 的音。返回以前，在电脑上：`for p in $(pgrep -f WPEWebProcess); do ls -l /proc/$p/fd | grep -E '/dev/(video|dri)'; done`。返回。
  3. 「DASH over MSE」一样：`MSE ready`，点，`MSE played: HEVC+AAC`，550 Hz 的音；返回。「HLS」：`HLS ready`，点，`HLS played: H.264+AAC`，770 Hz 的音；返回。
  4. Shell 给了网页进程什么，GStreamer 说了什么：

     ```
     tail -n +$((s+1)) /run/phone/shell.log | grep 'web process for com.phone.browser'
     tail -n +$((n+1)) /run/phone/webview.log | grep -i -E 'v4l2|gst|venus|error|warn' | head -n 40
     ls -l /var/lib/phone/web/com.phone.browser/cache/gstreamer-1.0/
     ```

  5. 单听声音：`http://127.0.0.1:8791/web-test/sound/?aac`（一秒 660 Hz 的音，AAC-LC，MP4）和 `http://127.0.0.1:8791/web-test/sound/`（同样的音，Ogg Vorbis），各按它的 Play 按钮；记下听没听到、标题最后写什么。
  6. 真的网站，不登录：B 站的手机站（`https://m.bilibili.com/`），一个视频的页面，放 30 秒；AcFun 的手机站（`https://m.acfun.cn/`），一个视频，30 秒；好看视频（`https://haokan.baidu.com/`），一个视频，30 秒。每个记下：放没放、画面顺不顺、有没有声音、放不了时页面说什么；放着的时候在电脑上 `top -b -n 1 | head -n 15`（WPEWebProcess 的 %CPU）。
- 应该：
  - 第 1 步：`venus_core`、`venus_dec`、`venus_enc` 都加载了；固件 898156 字节；`dmesg` 里 venus 没有 `failed to load` 或者别的错；两个 video4linux 设备，`qcom-venus-decoder` 和 `qcom-venus-encoder`；解码器的 `/dev/videoN` 是 `crw-rw----`、属 `root phone-videodec`，编码器的不在这个组；`/etc/group` 里有 `phone-videodec:x:9820:`。
  - 第 2、3 步：每页都和上面说的一样，点了以后几秒写 `played: …`，画面在动，听得到它的音。第 2 步的描述符：有一个 WPEWebProcess 开着解码器的 `/dev/videoN`（它有 GPU 的话还有 `/dev/dri/renderD128`），没有别的 `/dev/video*`。
  - 第 4 步：`web process for com.phone.browser: pid N (memory M MB, video decoder /dev/videoN)`，写的是第 1 步那个解码器节点；webview.log 里没有 GStreamer 的 `ERROR`；缓存目录里有 `registry-videoN.bin`（网页进程带着解码器扫的那份注册表，[14](14-tui-route-and-app-framework.md) §5）。
  - 第 5 步：两个都听得到，标题最后都是 `Sound: ended at 1.0 s`。
  - 第 6 步（照这些网站在别的手机浏览器上怎么放**推断**）：B 站的页面放 MP4（H.264 和 AAC），AcFun 的放 HLS（H.264），好看视频的放 MP4；三个都有画面有声音。只给 AV1 的网站也放：dav1d 在 CPU 上解（2026-12-19 晚些时候起，[14](14-tui-route-and-app-framework.md) §5；6T 上放得顺不顺**未验证**，记下 WPEWebProcess 的 %CPU）。
- 不对时：
  - 第 1 步没有 `venus_*`：`modprobe venus_dec; dmesg | tail -20`；`find /lib/modules/$(uname -r) -name 'venus*'` 什么都找不到的话，是镜像没带这几个模块：记下来（机器层的打包）。`Direct firmware load for qcom/sdm845/OnePlus/enchilada/venus.mbn failed`：记下 `find / -name venus.mbn 2>/dev/null`。venus 别的错（`hfi`、`SMMU`、`timeout`）：把 dmesg 那几行整个抄下。
  - 解码器的节点不属 `phone-videodec`：`udevadm info -a -n /dev/videoN | grep -m 2 'ATTR{name}'` 和 `ls /usr/lib/udev/rules.d/ | grep videodec`，两个都记下。
  - 页面写 `cannot play; AAC MSE HLS`：网页进程既没有 Venus，也没有 FFmpeg 的 H.264、HEVC（镜像不对：记下 `ls /usr/lib/gstreamer-1.0/` 和 `cat /usr/share/phone/codecs`）。页面放了，可是第 2 步的网页进程没开着 `/dev/videoN`：是 FFmpeg 在 CPU 上解的（没有解码器时就这样），Venus 没用上，照下面找原因。第 4 步那一行没有 `video decoder` 的话，是 Shell 没给（看第 1 步的节点和组）；有的话，是 GStreamer 没把解码器收进网页进程的注册表：删掉缓存目录里的 `registry-video*.bin`，再开那一页；还是这样就做调试那一遍。
  - 标题写 `error 3` 或 `error 4`，画面黑着音却响，或者写了 `played` 却没有音：做调试那一遍。只有第 5 步 `?aac` 那一页没有音（标题比如 `Sound: error 4`）：是 FFmpeg 的 AAC 解码器；调试那一遍的行会说是哪个元件出的错。
  - 调试那一遍：GStreamer 的警告写进 webview.log，只对网页进程（[17](17-app-sandbox.md) §2.1 的 `PHONE_WEBVIEW_DEBUG`）：

    ```
    mkdir -p /run/systemd/system/phone-display.service.d
    printf '[Service]\nEnvironment=PHONE_WEBVIEW_DEBUG=GST_DEBUG=3\n' > /run/systemd/system/phone-display.service.d/webvideo.conf
    systemctl daemon-reload && systemctl stop phone-display && systemctl start phone-display
    ```

    然后做第 2 步或者出错的那一页，`grep -a -E 'WARN|ERROR' /run/phone/webview.log | tail -60 > /tmp/webvideo-debug.log`，再 `rm /run/systemd/system/phone-display.service.d/webvideo.conf; systemctl daemon-reload && systemctl stop phone-display && systemctl start phone-display`。
- 记到：本节（日期、镜像、第 1 步的输出、每页最后的标题、第 4、5 步、第 6 步三个网站和 WPEWebProcess 的 %CPU）；[14](14-tui-route-and-app-framework.md) §5「网页里的视频」里 6T 的「**未上真机**」换成看到的，中文和英文一起改；有 `/tmp/webvideo-debug.log` 的话交给负责人。
- 不要：在这些网站上登录（账号的 cookie 会留在浏览器的数据里）；做完还留着 `webvideo.conf`，或者带着它用手机；在 12-28 的发布上做（它没有 MP4 网页：每页都说放不了，对它来说这是对的）。

### 14.137 6T 上手机放的各个格式：相册的视频、音乐、网页，Venus 认哪些（2026-12-19；QEMU ✓；**未上真机**）

[11](11-platform-architecture.md) §18.1：现在的手机放的格式，相册的视频（phone-mediad）、音乐（phone-audiod）和网页视图都用镜像里同一份 FFmpeg 在 CPU 上解（网页的 H.264、HEVC、VP8、VP9 有 Venus 时由 Venus 解，§14.136）。QEMU 上测试片的三个用例（[40](40-testing.md) §16）过了；6T 上一段都没放过，CPU 上跟不跟得上、Venus 认哪些格式都没看过。

- 准备：装着本轮开发镜像的 6T（§14.16），镜像是这一改合进去以后构建的：手机上 `cat /usr/share/phone/codecs` 打出 `patented: h264 hevc mpeg4 h263 aac ac3 eac3 amrnb amrwb`（`patented:` 后面是空的：接了 `yocto/kas/no-patented-codecs.yml` 构建的，下面照样做，「应该」换成括号里的）。电脑上在仓库里 `go run ./tools/testmedia -tar /tmp/testmedia.tar`（电脑的 ffmpeg 要带 libx264、libx265、libvpx、libaom-av1、libmp3lame、libopus、libvorbis；它打出的 `skipped` 行都抄下）。`$W` 照本文开头（整机）；配好的蓝牙键盘（§14.7）；扬声器音量开到一半上下；20 分钟。
- 跑：
  1. 把测试片放上手机：

     ```
     scp /tmp/testmedia.tar root@172.16.42.1:/tmp/
     ssh root@172.16.42.1 'mkdir -p /run/phone-testmedia && tar -xf /tmp/testmedia.tar -C /run/phone-testmedia && chmod -R a+rX /run/phone-testmedia && rm /tmp/testmedia.tar && ls /run/phone-testmedia | wc -l'
     ```

  2. 自测里的两个用例：`$W --only '视频：测试片|音乐：测试片' selftest collect`，然后在结果目录里 `grep -a -E 'PASS  |FAIL  |SKIP  |PHONE-FORMATS' selftest.log`。
  3. 网页：在浏览器里输入 `http://127.0.0.1:8791/web-test/formats/`；页面静音一段一段地放，标题数着（`Formats 1/30`……），最后写 `Formats: all 30 as expected` 或 `Formats: N wrong: …`。放着的时候在电脑上 `ssh root@172.16.42.1 'top -b -n 1 | head -15'` 两三次；放完 `ssh root@172.16.42.1 "journalctl -b | grep 'web-test formats' | tail -40"`（phone-chatsrv 记的每段的结果）。
  4. Venus 认哪些格式（§14.136 开过网页以后才有这个文件）：`ssh root@172.16.42.1 "strings /var/lib/phone/web/com.phone.browser/cache/gstreamer-1.0/registry-video*.bin | grep -o -E 'v4l2[a-z0-9]+(dec|enc)' | sort -u"`。
- 应该：
  - 第 1 步：31（30 段加 `manifest.json`）。
  - 第 2 步：两个用例都 `PASS`；`PHONE-FORMATS: videos: 14 to play, 0 without their sound, 0 refused` 和 `PHONE-FORMATS: music: 16 to play, 0 left out`（不带专利格式的镜像：`videos: 5 to play, 1 without their sound, 8 refused`，`music: 7 to play, 9 left out`）。
  - 第 3 步：`Formats: all 30 as expected`；WPEWebProcess 不长时间占满一个核（**推断**：CPU 上最重的是 AV1 和 HEVC）。
  - 第 4 步（照 venus 驱动给 SDM845 的表**推断**）：`v4l2h264dec`、`v4l2h265dec`、`v4l2vp8dec`、`v4l2vp9dec`，也许还有 `v4l2mpeg2dec`；没有编码器（`v4l2h264enc` 这些）：网页进程拿不到编码器的节点。
- 不对时：哪个用例 `FAIL`：把 `selftest.log` 里它的那几行（`FAIL  ` 后面写着是哪一段、怎么了）抄下；网页 `N wrong`：第 3 步 `journalctl` 的输出抄下；第 1 步不是 31：抄下 `ls /run/phone-testmedia`。
- 记到：本节（日期、镜像、每步的输出、第 3 步的 %CPU）；[11](11-platform-architecture.md) §18.1 里 SoC 那一列的「**推断**」换成第 4 步看到的，[40](40-testing.md) §16 加一句 6T 上的结果；中文和英文一起改。
- 不要：把测试片拷进手机的存储（`/run` 关机就没了；别拷到 `/home`）。
