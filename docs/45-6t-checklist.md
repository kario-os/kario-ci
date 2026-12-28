# 一加 6T：真机待验证清单，第二部分（14.44 起）

> 这份清单原是 [39](39-oneplus-6t.md) 的 §14：2026-12-13 那份文档的英文版过了 1 MiB，整节搬到这里，小节号不变，所以从 14 开始；别处引的「39 §14.N」现在是「45 §14.N」，39 的其他节照旧在 39 里。

> 2026-12-19 起 14.1 到 14.43 在 [47](47-6t-checklist-part1.md)：这份文档的英文版过了 1 MiB，这 43 项（中文、英文）搬了过去，小节号没变；别处引的「45 §14.1」到「45 §14.43」现在是「47 §14.N」。这里从 14.44 起，新的一项照旧加在这里。怎么跑、记在哪、不要做什么：先读 [47](47-6t-checklist-part1.md) §14.1。

## 14. 真机待验证清单

> 给连着这台 6T 的电脑上的人或 agent。别的文档里标着 **未上真机**、**依赖硬件**、6T 答得了的事，每项写跑什么、应该看到什么、结果记到哪、不要做什么。先走完 [39](39-oneplus-6t.md) §13 的第 1–9 步（备份），chroot 的项在 [39](39-oneplus-6t.md) §13.4 以后做，整机的项在 [39](39-oneplus-6t.md) §13.5 以后做。报告 006–011 跑过其中一部分（[39](39-oneplus-6t.md) §16），跑过的写在各项里；整个清单没有一次跑完。

### 14.44 熄屏时间、开发者选项、连着电脑时睡不睡（整机，日常镜像；**未上真机**）

开发机上做完、测过的（[28](28-battery.md) §3「信任的电脑连着时」、§4、§4.1，[27](27-usb-typec.md) §3、§4.3）：息屏多了 10 分钟、30 分钟；开发者选项「充电时屏幕常亮」「连着信任的电脑时不休眠」；两个都关着时信任的电脑只在用着链路时不让手机睡。6T 上要看的是真的 USB 控制器、充电器和挂起。镜像：这棵树合并这项以后构建的日常镜像（`PHONE_BRINGUP = "0"`，没有 USB 控制台：控制台的 `phone-bringup` 自己持着唤醒锁，这一项在测试镜像上看不出来）；电量 50% 以上；电脑上有 `kario device`（[27](27-usb-typec.md) §4），设置里打开开发者模式。日志都在电脑上读：`kario device syslog | grep -e 'sleep:' -e 'usb:' -e 'screen:' -e 'developer option'`（睡过以后要再信任就信任）。

1. 旧规则（机主 2026-11-29 的报告，[28](28-battery.md) §3 最后一段）：手边还有 2026-11-29 以前构建的日常镜像的话，先在它上面插上电脑、信任，熄屏 2 分钟，按一下键亮屏，读日志：记下有没有 `sleep: awake (computer on USB)`、`usb:` 后面的状态（`configured`、`suspended`、`not attached`）和挂起、醒来的行。睡过却没有 `usb: not attached`，就是旧规则在 6T 上不灵（这次没查明的原因），新镜像上第 3 步用的是同一个条件，多半也不灵：记下来交给机主。
2. 两个开发者选项都关：插上电脑、信任，熄屏，什么都不做 2 分钟。应该睡过（`sleep: woke after …`）；记下电脑那边链路断没断、醒来后要不要重新信任。再信任一次，经浏览器（`http://10.71.0.1`）往相册传一段 200 MB 以上的视频，传的时候熄屏：应该传完，传的时候醒着的原因是 `computer using USB`，传完 1 分钟多以后才睡。
3. 「连着信任的电脑时不休眠」：设置 › 更多设置 › 开发者选项 打开它，插上电脑、信任。状态栏写「● 为电脑保持唤醒」，日志 `sleep: kept awake for the trusted computer (developer option)`。在电脑上开 `ssh root@10.71.0.1`，熄屏放 10 分钟，每分钟在 SSH 里敲一次 `date`：每次马上回，日志里醒着的原因是 `trusted computer (developer option)`，没有 `woke after`。拔线：日志 `sleep: no longer kept awake for the computer (the computer is gone)`；记下拔线到挂起隔了几秒（插回电脑、读日志，看那一行和下一行 `sleep: woke after` 前的挂起时刻），应该在 10 秒左右以内（熄屏时例行检查 5 秒一次，充电器的 uevent 来了更快）。
4. 低电量：开着它、插着电脑放到电量低于 15%。6T 插在电脑口上多半照样充电、电量不掉：那就记「充着，到不了」，跳过。到了的话，应该有 `sleep: no longer kept awake for the computer (battery at 14%, below 15%)`，状态栏的提示没了，之后睡；回到 20% 又保持。
5. 「充电时屏幕常亮」：打开它，插上充电器。状态栏「● 充电时屏幕常亮」，屏幕 10 分钟不暗不灭；电源键熄屏，再按亮；拔掉充电器后照常超时熄屏（日志 `screen: no longer kept on (external power out)`）。插在电脑上也一样。
6. 息屏 30 分钟：拔着线，点设置 › 键盘锁的「息屏」一行（2026-12-09 起弹出菜单，选着「✓ 30 秒」，10 分钟、30 分钟两项写着「，更耗电」），点「30 分钟，更耗电」（那一行写着「30 分钟」和「更耗电：屏幕最费电」），设置 › 电池里有提醒；不碰手机，29 分钟时屏还亮，30 分钟时熄屏。做完从同一个菜单改回 30 秒。
7. 一个值的菜单（2026-12-09 加，[28](28-battery.md) §4、§11「设置」；**未上真机**）：设置 › 键盘锁的「自动锁定」、健康使用手机 › 屏幕使用时间里一个应用（不是电话）的那一行、更多连接 › USB 的「USB 用于」、电池的「自动开启」，各点一下（接着蓝牙键盘时再各按一次 OK）。应该：点了以后这些值在这一行旁边弹出（2026-12-15 起，报告 018 §7.3：下面放得下就在这一行下面，不然在上面，靠这一行右端；只列这些值，没有「选项」标题和「本页」「系统」两组，页面不压暗），现在的值前面带「✓ 」、选着它（6T 的字体里「✓」显示得出来），点另一项那一行马上写新的值，返回（或点外面，这一行也算）什么也不改；不再打开一页。2026-12-23 起按 OK（蓝牙键盘，6T 的按键）也弹在这一行旁边，菜单键才是屏幕下方的选项菜单（§14.150）。拍一张屏幕使用时间那个点出来的菜单和电池「自动开启」那个。做完都改回去（自动锁定「关」、「不限」、「网络共享」）。
8. 关掉开发者模式：两个开发者选项跟着关，日志 `developer option stay_awake off (developer mode off)`、`developer option usb_awake off (developer mode off)`，状态栏的提示没了。
- 记到：[28](28-battery.md) §3「信任的电脑连着时」、§4.1，[27](27-usb-typec.md) §3、§4.3 的「**未上真机**」，[13](13-prototype.md) 的「息屏时间」「开发者选项」三行，本节；第 7 步的照片、「✓」显示不出来的话也交给机主；第 1 步的结果、第 2 步醒来后要不要重新信任交给机主。
- 不要：开着「连着信任的电脑时不休眠」插着电脑过夜，再拿那一夜的电量去比 [47](47-6t-checklist-part1.md) §14.19 的日常镜像那一夜；做完不关开发者选项。

### 14.45 GPU 路径的内存（整机；**未上真机**）

开发机上做的和量的见 [42](42-gpu-rendering.md) §4.5：GPU 路径自己数纹理、帧缓冲和 GBM 缓冲（`paint-stats.json` 的 `gpu_memory`，`--stats` 表的 `gpu memory:` 一行），备用的纹理有上限，熄屏放掉只为动画留的（1080×2340 上约 19 MB）。6T 上要看：GBM 缓冲几块、每块多大；用一阵以后停在哪；熄屏放掉的是不是这么多；和内核按进程记的 GPU 内存差多少（自己数的不含 Mesa 自己的着色器、命令缓冲，也不含 UBWC 压缩的元数据）。整项**未上真机**。

- 跑（整机，GPU 测试镜像，或者照 [39](39-oneplus-6t.md) §8.1 的 `gpu.conf` 设 `PHONE_PAINT_GPU=1` 再重启 `phone-display`；[47](47-6t-checklist-part1.md) §14.1 的 `$W`，`ssh root@172.16.42.1`）：
  1. `grep 'phone-paint: gpu' /run/phone/gui.log` 要有 `composing with`（不然是 CPU 在画，这一节不用做）。照 [47](47-6t-checklist-part1.md) §14.39 第 1 步找到屏上渲染器的 `p`，再定义一个看一眼的函数：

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

开发机上做完、测过的见 [37](37-motion.md) §8.2：跑马灯每帧挪一样多的面板像素（6T 的缩放 4.5、60 Hz 时每帧两个），转场那一帧让动起来的横幅、提示条跟着转场走，横幅离开途中又出现时从静止起。6T 上要看真面板上匀不匀，再量每种步要多少毫秒，换掉 [37](37-motion.md) §8.4 的估算。准备：这棵树合并这项以后构建的整机镜像；第二部手机，能拍 240 帧（至少 120 帧）一秒的慢动作，也用来发短信；[47](47-6t-checklist-part1.md) §14.1 的 `$W`。

1. 跑马灯：设置首页找一行副标题被「…」截断的（6T 上逻辑宽度只有 240，多半有几行），把焦点移到它上面，等 1 s 它开始滚；第二部手机贴近屏幕拍 3 s 慢动作。应该：文字匀速往左走，慢动作里一帧帧看，每个面板帧挪得一样多，没有每三四帧多跳一下或停一下；滚到头停 1 s，回到截断的样子。在短信的会话列表（长的预览被截断）里再看一遍。
2. 转场途中来的横幅：在设置里连着打开、返回（每秒一两次），同时让第二部手机连发三四条短信，拍慢动作。应该：推入、推回途中出现的横幅在转场里就从状态栏后面滑下来，不是等转场走完一下出现。
3. 横幅掉头（碰上就记）：横幅停留的时间到了、往上收的途中又来一条短信时，横幅从收到一半的地方回来，起步慢，没有一下猛冲。
4. 每一步多少毫秒：照 [47](47-6t-checklist-part1.md) §14.1 的 drop-in 给 `phone-display` 设 `PHONE_PAINT_TRACE=1`，重启它。然后：设置里打开、返回各 10 次；回到设置首页，焦点停在第 1 步那一行 10 s；通讯录里按住 ↓ 滚 3 s；待机按 ↑ 打开通知中心、返回，5 次；打开短信、返回，5 次。完了 `grep 'motion:' /run/phone/gui.log | tail -60 > /tmp/motion.txt`，交上来。
- 应该：转场每步 p95 不超过 16.7 ms（[37](37-motion.md) §5 第 6 条的目标）；跑马灯的步算在只因计时而画的帧里（同一行后面的合计），p50 不超过 8 ms（[37](37-motion.md) §8.4 的预算）。
- 记到：[37](37-motion.md) §8.4 的表加一列「6T 实测」（日期、镜像），§8.2 的「未上真机」改成第 1–3 步看到的；中文和英文一起改。跑马灯还是一跳一跳的：慢动作视频和 `/tmp/motion.txt` 交给机主。
- 不要：在自测、`bench` 跑着的时候量；把 trace 的 drop-in 留着（完了删掉，`systemctl daemon-reload`，重启 `phone-display`）。

### 14.47 按键和动画时提频，大小核（整机；**未上真机**）

开发机上做的和量的见 [37](37-motion.md) §5 第 13 条、§2.13：按键、触摸以后 200 ms 和动画期间，Shell 的组和前台应用的组 `cpu.uclamp.min` 是 40%，离开前台的应用 `cpu.uclamp.max` 是小核的容量；开发机没有 uclamp，量的只是窗口和窗口里的 CPU 时间。6T 上要看：内核和组有没有这些文件、Shell 写不写得上；按键快多少、按频率的时间多多少（开着、关着、别的下限）。整项**未上真机**。

- 跑（整机，这棵树合并这项以后构建的镜像：内核要带 `phone-qcom.cfg` 新加的 uclamp、EAS、频率统计；[47](47-6t-checklist-part1.md) §14.1 的 `$W`，`ssh root@172.16.42.1`）：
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

- 跑（整机，这棵树合并这项以后构建的镜像；[47](47-6t-checklist-part1.md) §14.1 的 `$W`，`ssh root@172.16.42.1`；拔掉 USB 线量电，看日志时再插上）：
  1. 开关：USB 线接着电脑，设置 › 电池 › 省电模式打开，看状态栏的电池颜色；拔掉线再看一次（2026-12-01 起接着线也标，[28](28-battery.md) §11 的「状态栏」一行；**未上真机**，测试报告 016 §2.7 看到的是接着线时没有标）；`journalctl -b -u phone-display --no-pager | grep 'battery saver'`；待机界面不按键数秒数，到熄屏；关掉再数一次，再看一次电池颜色。
  2. 自己打开：电量低于 30% 时把「自动开启」选成 30%，马上应该打开、出提示；关掉，再选回 15%。
  3. 充到 90%：电量在 90% 以下打开省电模式，插上充电器充到 90% 以上，`journalctl -b -u phone-display --no-pager | grep 'battery saver'`。
  4. 省多少：同样的一个小时（熄屏、同样的应用开着、同一个 Wi-Fi 或同一张卡）跑两次，一次开着、一次关着，每次 `$W power-start`、拔线、熄屏，一小时后插上线 `$W power-stop power-report collect`（[47](47-6t-checklist-part1.md) §14.19），比两份 `power-report.txt` 里挂起、醒着熄屏各多少时间和平均 mA、唤醒次数和谁叫醒的；有应用自己的长连接时比设置 › 电池「自己的连接」里系统为它醒的次数。
  5. 后台的活等着：(a) 自动系统更新（只有 A/B 布局上有，[39](39-oneplus-6t.md) §15.4；更新服务器上要有比手机新的版本）：拔掉充电器、电量过半、连着不计费的 Wi-Fi，设置 › 系统更新打开自动更新，再打开省电模式，`journalctl -b -u phone-display --no-pager | grep 'automatic update'`；关掉省电模式，一两秒后再看一次。再来一次，这次先让它在后台装（有进度），装到一半打开省电模式，看设置 › 系统更新和日志，再关掉。(b) 照片：图片应用里一个几百张照片的网格，省电模式开着时一行一行往下翻，看新的一行的缩略图是不是晚一点才出来，打开一张大图；关掉后再翻。(c) 商店：省电模式开着、商店不在前台过 6 小时（或者夜里放着），`journalctl -b -u phone-display --no-pager | grep 'of com.phone.store waits'`。
  6. 电脑的 USB 口（2026-12-04 加；[28](28-battery.md) §11「接着电源，电池却在放电」一行）：电量 90% 以下，省电模式打开，USB 线插在笔记本自己的口上（不经集线器），屏幕一直亮着（开发者选项「充电时屏幕常亮」打开，或隔几秒按一下方向键），在设置 › 电池上停两分钟，其间每 15 秒 `cat /sys/class/power_supply/bq27411-0/status /sys/class/power_supply/bq27411-0/current_now /sys/class/power_supply/pmi8998-charger/online` 一次，两分钟后刷新那一页（操作里的「刷新」，键盘上是 r）；`journalctl -b -u phone-display --no-pager | grep 'battery saver'`。再拔线、插上 6T 自己的充电器，看那一行和日志；最后熄屏五分钟接着电脑，看 `status`。自动更新（2026-12-05 加，[25](25-system-update.md) §6 的条件；只有 A/B 布局上有，[39](39-oneplus-6t.md) §15.4；更新服务器上要有比手机新的版本）：省电模式关掉，电量不到一半，连着不计费的 Wi-Fi，USB 线插在笔记本自己的口上、屏幕一直亮着，设置 › 系统更新打开自动更新，两分钟后 `journalctl -b -u phone-display --no-pager | grep 'automatic update'`，看设置 › 系统更新；再换插 6T 自己的充电器，两分钟后再看。
  7. 电源菜单和通知（2026-12-07 加，[28](28-battery.md) §11「电源菜单和通知」；**未上真机**）：不接蓝牙键盘，按住电源键，用音量键移到最后一项「打开省电模式」、按一下电源键；再按住电源键，看那一项；移过去再按一下电源键关掉。拔掉线、电量低于 30% 时把「自动开启」选成 30%（第 2 步），从状态栏往下拉开通知中心，看有没有设置的「省电模式已开启」、手机响没响、通知灯闪没闪；点开它；回到通知中心（这时它已经不在了），在设置 › 电池里关掉省电模式，插上充电器几秒再拔掉（充过电才会再自己打开），通知又来了，点它下面的「关闭」（触摸屏上：先点开这一行的菜单）；最后把「自动开启」选回 15%。`journalctl -b -u phone-display --no-pager | grep 'battery saver'`。
- 应该：第 1 步状态栏的电池是警示色（深色主题是橙黄），接着线时和拔掉线后都是（接着线时旁边有充电的闪电），关掉后变回原来的颜色，GPU 合成时也是（`grep 'gpu: composing' /run/phone/gui.log` 有这一行）；日志有 `battery saver: on (the user)`、接着线时 `battery saver: not in force (external power)`、拔掉后 `battery saver: in force`，15 秒熄屏（设置的 30 秒照旧在设置里），关掉后 30 秒；第 2 步日志 `battery saver: on by itself (battery at …%, set to turn on at 30%)`；第 3 步 `battery saver: not in force (external power)`，到 90% 时 `battery saver: off (charged to 90%)`；第 4 步开着的一小时醒着熄屏的时间不多于关着的，系统为长连接醒的次数约是一半，平均 mA 不高于关着的（两次之间本来就有差，差得少时再各跑一次）；第 5 步 (a) 开着时日志只有 `automatic update: not now: battery saver`，没有 `installing`，关掉后几秒内有 `automatic update: installing <版本>`；装到一半打开时有 `stopping: battery saver`、`paused (battery saver)`，设置写「省电模式开着，自动更新已暂停；关掉省电模式或充电时继续」，`phone-abslot status` 里下次启动的槽不变，关掉后接着装好；(b) 新的一行晚一点出来但不会一直空着，大图照常，关掉后翻到的行马上就有；(c) 有 `job revocations of com.phone.store waits: battery saver`；第 7 步电源菜单最后一项是「打开省电模式」，选了状态栏的电池变成警示色、出提示「省电模式已开启」，再打开菜单那一项是「关闭省电模式」，选了颜色变回去、提示「省电模式已关闭」，日志 `battery saver: on (the user)`、`battery saver: off (the user)`；自己打开时通知中心里有「设置 · 省电模式已开启」、正文从「电量到了 30%」开始，不响、不振、通知灯不闪、熄着的屏不亮；点开是设置 › 电池、开关开着；通知里的「关闭」以后状态栏的颜色变回去、通知没了，日志 `battery saver: off (the user)`；第 6 步亮屏时 `online` 是 1、`status` 一直是 `Discharging`、`current_now` 是负的（几十万，微安），插上线后日志先有 `battery saver: not in force (external power)`，约一分钟后 `battery saver: in force (external power, but the battery discharging at … mA)`，设置里那一行写「已开启：减少动画、降低刷新率，15 秒后息屏；暂缓应用的后台任务和后台定位、自动更新、预先生成缩略图」，不是「已开启，接着电源时暂停」；插上充电器后马上 `battery saver: not in force (external power)`，那一行写「已开启，接着电源时暂停」。第 6 步的自动更新：插上头一分钟里就检查了的，先有 `installing <版本>`（头一分钟还算充电），约一分钟后有 `stopping: the battery is at …% and the power source is too weak to charge the phone` 和 `paused (…)`，设置写「自动更新已暂停：电量 …%，接的电源（比如电脑的 USB 口）太弱，充不进电；接上充电器后继续」，`phone-abslot status` 里下次启动的槽不变；一分钟以后才检查的只有 `not now: the battery is at …% and the power source is too weak to charge the phone`，没有 `installing`；换上充电器后，暂停着的约两分钟内 `going on with <版本>`、接着装好，没开始过的在一小时内的下一次检查 `installing <版本>`。笔记本的口上一直没有这几行、照样装下去：先看同一步的 `status` 是不是一直 `Discharging`（不是的话这个电源本来就充得进电）。
- 改不改：第 6 步亮屏时 `status` 在 `Charging` 和 `Discharging` 之间几秒一变：一分钟凑不满，省电模式一直暂停，改成看一段时间里的平均（`current_avg`）或把 `saverWeakAfter` 放长；`status` 一直是 `Charging`（笔记本的口给得多，比如 CDP 的 1.5 A）：本来就不该起作用，记下 `current_now`；接着 6T 自己的充电器、充满以后 `status` 是 `Discharging`：省电模式会在充电器上起作用，要加一条「放电至少多少 mA」（`current_now`）；第 5 步 (b) 晚得看得出来、用户觉得卡：让省电模式只预取 1 行（`aheadRows`）而不是不预取；开着的平均 mA 和关着的差在两次之间的差以内：省电模式在 6T 上省不下什么，看表里醒着的原因和唤醒源，找真正费电的（基带、Wi-Fi），再定要不要让省电模式多做（比如熄屏时关掉 Wi-Fi 的扫描、降 CPU 频率）；15 秒太短、用户老是按键点亮：改 `saverScreenOff`。
- 记到：本节（数、日期、镜像）；[28](28-battery.md) §11 的「**未上真机**」换成结果；中文和英文一起改。
- 不要：插着 USB 量电；两次之间换网络、换应用；在自测跑着时量。

### 14.50 GPU 路径上放视频：每帧的 CPU，和帧当 dmabuf 导入（整机；**未上真机**）

开发机上做的和量的见 [42](42-gpu-rendering.md) §4.7：GPU 合成时视频是单独的一层，新的一帧 CPU 什么都不画，GPU 从共享内存直接上传源的帧；llvmpipe 上渲染器线程每帧的 CPU 从 3.8 ms 降到 0.7 ms（480×640）、从 16.9 ms 降到 0.75 ms（1080×2180）。6T 上要看：画面对不对（焦点条、画中画的框在视频上面，视频里没有黑块、没有错位）；放视频时渲染器每帧用多少 CPU，设 `PHONE_PAINT_GPU_VIDEO=0`（照以前画进分段）和不设各量两次；GPU 的频率；帧当 dmabuf 导入（[42](42-gpu-rendering.md) §4.7.1，2026-12-12 以后构建的镜像：mediad 经 `/dev/udmabuf` 导出、渲染器导入成 EGLImage，新的一帧 GPU 也不上传；GitHub runner 的 llvmpipe 上渲染器线程每帧的 CPU 比上传 RGB 少 0.27–0.30 ms，约六成）在 6T 上导不导得进、比上传省多少，设 `PHONE_PAINT_GPU_DMABUF=0`（照上传）和不设各量两次。整项**未上真机**。

- 跑（整机，这棵树合并这项以后构建的 GPU 测试镜像，或者照 [39](39-oneplus-6t.md) §8.1 的 `gpu.conf` 设 `PHONE_PAINT_GPU=1` 再重启 `phone-display`；[47](47-6t-checklist-part1.md) §14.1 的 `$W`，`ssh root@172.16.42.1`）：
  1. `grep 'phone-paint: gpu: composing' /run/phone/gui.log` 要有这一行（不然是 CPU 在画，这一节不用做），记下末尾的 `dmabuf import`、`external textures`。再看导出的一方：`ls -l /dev/udmabuf /dev/dma_heap/ 2>&1`；`grep -H . /sys/class/video4linux/video*/name`（venus 的解码器叫什么）；mediad 能不能把视频帧导出成 dmabuf（[23](23-renderer-protocol.md) §4.3，2026-12-09 以后构建的镜像）：`journalctl -b -u phone-mediad | grep 'frames as dmabufs'`；渲染器要不要（2026-12-12 以后构建的镜像）：`journalctl -b -u phone-display | grep 'renderer: .*features'`，记下 features 里有没有 `dmabuf`。
  2. 照 [47](47-6t-checklist-part1.md) §14.39 第 1 步找到屏上渲染器的 `p`、定义 `c`，再定义一个量 10 s 的函数（播放器每秒 15 帧，`programs/mediad/player.go` 的 `playerFPS`，10 s 是 150 帧）：

```
v() { a=$(c); sleep 10; echo "$((($(c) - a) / 150000)) us CPU a frame"; cat /sys/class/devfreq/*gpu*/cur_freq; }
```

  3. 闲着的底数：待机界面不动，`v`。
  4. 放视频：在图片里打开示例视频（15 s），开始放 1–2 s 后 `v`，等它放完；再放一遍，再 `v`。屏幕亮着，不按键。看画面：视频下面的焦点条、进度条都在，视频里没有黑块、闪动、错开的一条。放完 `grep -e 'phone-paint: surface' -e 'dmabuf import:' /run/phone/gui.log`、`journalctl -b -u phone-mediad | grep 'surface .*dmabufs'`。
  5. 对比：`mkdir -p /run/systemd/system/phone-display.service.d && printf '[Service]\nEnvironment=PHONE_PAINT_GPU_VIDEO=0\n' > /run/systemd/system/phone-display.service.d/video.conf && systemctl daemon-reload && systemctl restart phone-display`（[47](47-6t-checklist-part1.md) §14.1 的办法，重启手机就没了；`gpu.conf` 留着），重新找 `p`，再做第 4 步。完了 `rm /run/systemd/system/phone-display.service.d/video.conf && systemctl daemon-reload && systemctl restart phone-display`。
  5a. 对比上传（第 1 步 features 里有 `dmabuf` 时）：同第 5 步，文件叫 `dmabuf.conf`，内容 `Environment=PHONE_PAINT_GPU_DMABUF=0`；重新找 `p`，再做第 4 步；完了照样删掉 `dmabuf.conf`、重启 `phone-display`。导入和上传两种做法下 mediad 的 CPU 也各量一次：放视频时 `p=$(pidof phone-mediad); v`（导入时 mediad 每帧多写三分之一、多两次同步），量完照第 2 步把 `p` 找回渲染器。
  6. 不是 GPU 测试镜像的：删掉 `gpu.conf`，`systemctl daemon-reload`，重启 `phone-display`。
- 应该：第 1 步是 `composing with FD630`，freedreno 给 `dmabuf import yes, external textures yes`（Mesa 的 freedreno 有这两个扩展，6T 上**未验证**）；`/dev/dma_heap/` 下有 `system`（相机用它，[47](47-6t-checklist-part1.md) §14.35）；`/dev/udmabuf` 有没有都记下（共享内存做成 dmabuf 要它，内核的 `CONFIG_UDMABUF`）；有它时 mediad 那行是 `frames as dmabufs: yes (/dev/udmabuf)`，没有时是 `no (open /dev/udmabuf: no such file or directory): shared memory only`；`video*` 里有 venus 的解码器。features 里有 `dmabuf`（freedreno 有 `GL_OES_EGL_image`），mediad 那行是 `yes` 时第 4 步放完 gui.log 里没有 `phone-paint: surface …; its frames are uploaded`、`dmabuf import: …; uploading its frames`，mediad 没有 `surface … no dmabufs`；第 4 步（导入）每帧的 CPU 比第 5a 步（上传）的少（runner 的 llvmpipe 上少约六成；手机上上传还要经驱动拷贝，少得更多也对），画面一样，视频里也没有撕开的一条（导入时 GPU 合成时才读那一格，[42](42-gpu-rendering.md) §4.7.1）。第 4 步每帧的 CPU 减去第 3 步的底数以后，比第 5 步的少一半以上（开发机上少 5–20 倍；手机上驱动上传时要拷贝一遍、还有提交，少得没那么多也算对）；同一种做法两次之间差不到两成；两种做法的画面看起来一样。GPU 的频率两种做法都记下。
- 记到：本节（日期、镜像、第 1 步的输出、每次 `v` 的数）；[42](42-gpu-rendering.md) §4.7 加一段「一加 6T」写这些数；中文和英文一起改。第 1 步是 `dmabuf import no`，或者没有 `/dev/dma_heap`、venus：记下来；mediad 那行是别的 `no`（`UDMABUF_CREATE: …`、`DMA_BUF_IOCTL_SYNC: …`）：整行交给机主；[23](23-renderer-protocol.md) §9 的 dmabuf 在 6T 上要先补这些（kario-bsp 的事）。gui.log 里有 `dmabuf import: …; uploading its frames`：整行交给机主（6T 的驱动不肯导入 udmabuf，帧照上传，画面没问题）；第 4 步有撕开的一条、第 5a 步没有：拍下来交给机主（[42](42-gpu-rendering.md) §4.7.1 的撕裂）。画面不对（黑块、视频盖住焦点条、错位）：拍一张照片，在第 5 步的 `PHONE_PAINT_GPU_VIDEO=0` 下再拍一张，一起交给机主。
- 不要：在自测、`bench` 跑着的时候量；把 `video.conf`、`dmabuf.conf`、`gpu.conf` 留着。

### 14.51 问题报告：崩溃、卡住以后的报告和通知（整机；**未上真机**）

开发机上做完、测过的见 [40](40-testing.md) §13：应用、Shell、渲染器崩溃或卡住时留一份报告，有一条安静的通知，设置 › 更多设置 › 开发者选项 › 问题报告列着，`$W collect` 取回。6T 上要看：真的死法（信号、systemd 的看门狗）各留下什么报告；通知不点亮熄着的屏；报告里没有这台手机上的私人数据；collect 取得回。准备：这棵树合并这项以后构建的整机镜像，照用户那样设好（SIM、Wi-Fi，通讯录里有几个人），设置里打开开发者模式；[47](47-6t-checklist-part1.md) §14.1 的 `$W`，`ssh root@172.16.42.1`；Shell 记的报告：`journalctl -b -u phone-display | grep 'report '`。

1. 应用崩溃：打开计算器，`p=` 它的进程号（`ps -o pid,args | grep -i calc`），`kill -SEGV $p`。应该：计算器没了，没有横幅；通知中心里有「设置 · 「计算器」崩溃了」；日志 `report <编号>: crash of app com.phone.calc: signal: segmentation fault`；设置 › 更多设置 › 开发者选项 › 问题报告 写「留着 1 份，最新的 …」，点开有时间、系统、应用版本、原因和日志。
2. 同一件事再来一次：再打开计算器，同样 `kill -SEGV`。应该：通知还是一条，报告页写「…，共 2 次，最后一次在 …」，列表里还是一份。
3. 熄屏时：打开计算器，按电源键熄屏，5 秒内 `kill -KILL $p`（新的进程号）。应该：屏幕不亮（日志里这时没有 `screen: on`）；亮屏后通知改成「2 份问题报告」（原因 `signal: killed` 是另一件事）。
4. 存和分享：通知中心里选这条，按 u：提示「已存到「文件」，名为「kario-reports-….txt」」；「文件」里打开它，读得到两份。在信任的电脑上经 USB 取得到它（[27](27-usb-typec.md) §3）。报告页上按 s：分享面板列出收文件的应用；按返回取消。
5. 渲染器崩溃：`kill -SEGV $(pidof renderer)`。应该：几秒内屏上回到原来的画面；通知里有「屏幕的渲染器崩溃了」，报告的原因是 `signal: segmentation fault`（可能带 `(core dumped)`），日志是 `gui.log` 的最后几行。
6. Shell 被 systemd 的看门狗结束：照 [47](47-6t-checklist-part1.md) §14.10「Shell 的看门狗」那一条 `kill -STOP $(pidof phone-shell)`，约 60 秒后 systemd 结束它、再起一个。应该：新的 Shell 起来后通知里有「系统崩溃后已重启」，报告的原因是 `SIGABRT: abort`，日志是调用栈的行；可能还多一份「系统停止响应」（SIGCONT 以后循环的看门狗先醒过来）。记下是哪几份。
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
  4. 长按复位：手机起着、屏幕亮着，按住电源键直到它重启（不用 `reboot`）；起来以后看上次重启和它下面那一行、`phone-lastboot show`、`cat /sys/class/watchdog/watchdog0/bootstatus`。PMIC 自己怎么说（**未验证**，读法同 [47](47-6t-checklist-part1.md) §14.10 读 PON 的计时器）：`mount -t debugfs none /sys/kernel/debug`，`dd if=/sys/kernel/debug/regmap/0-00/registers bs=9 skip=$((0x805)) count=1 2>/dev/null`（PON 的子类型：`04` 是第二代的主 PMIC），同样的 `skip=$((0x8c0)) count=11`（0x8c0–0x8ca）和 `skip=$((0x808)) count=6`（0x808–0x80d）：照高通下游 qpnp-power-on 驱动（一加的 msm-4.9）的表，第二代 PMIC 的开机原因在 0x8c0、热复位原因 0x8c2、关机原因 0x8c5、说关机原因在哪个寄存器的 PON_OFF_REASON 0x8c7、故障原因 0x8c8–0x8c9、S3 复位原因 0x8ca，0x808–0x80d 是第一代的位置（2026-12-05 以前这一步读的 0x808 起那几个，在第二代上不是开机原因）；原样记下。有 kario-bsp 的 qcom-pon 补丁的镜像再比一比：`dmesg | grep 'PON reasons:'` 和 `phone-lastboot show` 的 `the PMIC's reasons:` 那一行，每个 `名字=0x..` 应该和 debugfs 里同一个寄存器的值一样（`subtype` 对 0x805，`pon_reason1` 对 0x8c0，`warm_reset_reason1` 对 0x8c2，`poff_reason1` 对 0x8c5，`off_reason` 对 0x8c7，`fault_reason1`、`fault_reason2` 对 0x8c8、0x8c9，`s3_reset_reason` 对 0x8ca；内核那一行是开机时读的，debugfs 是现在的值，两次之间没有复位就该一样）。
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

做了什么见 [19](19-core-apps.md) §1.7：数据分区是新的（刷了 userdata、恢复出厂设置）时第一次开机，待机界面前面是开机向导：语言、日期和时间、Wi-Fi、SIM 卡、Kario 账号（配了账号服务器时）、隐私、按键；每一步右软键跳过、返回键回上一步，重启后回到那一步；开始时把位置关掉，有光线传感器时打开自动亮度。开发机上单元测试和自测过，6T 上整项**未上真机**。准备：这棵树合并这项以后构建的整机镜像（kario-std 的 `profile.json` 里有 `"setup": true`），SIM 卡带 PIN 锁更好；[47](47-6t-checklist-part1.md) §14.1 的 `$W`，`ssh root@172.16.42.1`（要等第 4 步以后连上 Wi-Fi 或插线才有）；向导的日志：`journalctl -b -u phone-display | grep 'setup:'`。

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

准备：这棵树合并这项以后构建的 GPU 测试镜像（[39](39-oneplus-6t.md) §8.1 的 `gpu` 镜像；`$W perf` 每次自己设 `PHONE_PAINT_GPU`，第 1–3 步在测试镜像上也行，第 4 步要 GPU 路径）；[47](47-6t-checklist-part1.md) §14.1 的 `$W`，`ssh root@172.16.42.1`；设置里熄屏时间调到最长、关掉自动亮度、亮度放在中间；手机凉着开始（不在充电器上热着）。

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

开发机上做的、量的见 [37](37-motion.md) §5 第 13 条「冷启动」：用户打开一个没有进程的应用，从起进程之前到 Shell 收到它的第一页（最多 1.5 s），Shell 的组和这个应用的组 `cpu.uclamp.min` 是 40%（应用的组在进程的第一条指令之前就写上，2026-12-09），第一页以后再 200 ms 让它画上面板；还在跑的应用、后台起的不提。开发机没有 uclamp，只量了基线。6T 上要看：提得上、按时落回来；开着、关着各从起进程到第一页上屏多快。准备：这棵树合并这项以后构建的整机镜像，§14.47 第 1 步过了（内核有组的 uclamp；没有的话日志是 `boost: off (…)`，开着关着一样，不用比）；[47](47-6t-checklist-part1.md) §14.1 的 `$W`，`ssh root@172.16.42.1`；便签 karioui-notes 用 `kario device install examples/karioui-notes` 装上（开发者模式，[29](29-app-development.md) 的「调试」那一行）。下面的「结束」都是在「切换应用」里对它选「结束运行」：不要 `kill`，被杀算崩溃，10 分钟里崩 3 次的应用就不提了。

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

开发机上做的、测的见 [28](28-battery.md) §5.1「按频率的时间」：电量日志每一行带 CPU 每个调频策略和 GPU 在每个频率上的时间，`phone-powerlog report` 多一节 `Time at each frequency while awake`，亮屏、醒着熄屏、插着电源各一行，给四档的时间占比和平均频率（`avg`）。要回答的：一夜待机里醒着的那部分 CPU 跑得多高（报告 009 第 026 项，[39](39-oneplus-6t.md) §16.16），按键提频（§14.47）多跑了多少高频。6T 上要看：读得到没有，和手取的 `time_in_state` 对不对得上。准备：这棵树合并这项以后构建的整机镜像（测试镜像，带 USB 控制台）；内核选项不用改（`CONFIG_CPU_FREQ_STAT=y`、`CONFIG_PM_DEVFREQ=y`，fajita-work 2026-11-30 最后一次构建的 `.config` 里都有）；[47](47-6t-checklist-part1.md) §14.1 的 `$W`，`ssh root@172.16.42.1`。

1. 有没有（插着线，几分钟），USB 控制台里：

   ```
   ls /sys/devices/system/cpu/cpufreq/ /sys/class/devfreq/; head -n 3 /sys/devices/system/cpu/cpufreq/policy*/stats/time_in_state; cat /sys/class/devfreq/*gpu*/trans_stat
   grep -c '"freq"' /var/lib/phone/power.jsonl; grep -o '"nofreq":[^]]*]' /var/lib/phone/power.jsonl | sort | uniq -c
   ls /sys/kernel/debug/energy_model/; cat /sys/kernel/debug/energy_model/cpu*/cpus /sys/kernel/debug/energy_model/cpu*/flags; dmesg | grep 'EM: '
   grep -o '"unit":"[a-z]*","from":"[^"]*"' /var/lib/phone/power.jsonl | sort | uniq -c
   ```

   能耗模型（2026-12-06 以后的镜像）：`energy_model` 里有 `cpu0`、`cpu4`，`cpus` 是 `0-3`、`4-7`，`flags` 是 `0x1` 或 `0x3`，`dmesg` 里两行 `EM: created perf domain`；日志里是 `"unit":"uW","from":"flags 0x1, kernel 7.1"`（或 `0x3`）这样的。没有 `energy_model` 目录或 `dmesg` 里没有那两行：记下 `dmesg | grep -i -E 'EM|opp|cpufreq'`，交给机主（模型要设备树的 `dynamic-power-coefficient` 和硬件频率表的电压）。`unit` 不是 `uW`：抄下那一行，报告里的能耗估计这时是 unknown。
   应该：有 `policy0`、`policy4`，devfreq 里有 `5000000.gpu`（也许还有 UFS 的 `1d84000.ufshc`：2026-12-06 以后的镜像日志也读它，报告里是 `gpu` 后面那一块）；`time_in_state` 每行「kHz 时间」，`trans_stat` 是一张表，最后一列 `time(ms)`；日志里有带 `"freq"` 的行（这个镜像起来以后的每一行都有）；`nofreq` 没有，或只有 `"nofreq":[]`。有 `["gpu"]`：Shell 没找到 GPU 的 devfreq，记下 `ls -l /sys/class/devfreq/`；有 `["cpu"]`：哪个 policy 都没有 `stats/`（内核没有 `CONFIG_CPU_FREQ_STAT`），交给机主（kario-bsp 的内核配置）。
2. 一夜待机以后（就是 [47](47-6t-checklist-part1.md) §14.19 第 2 项那一夜，不用另做）：早上的 `power-report.txt` 里找 `Time at each frequency while awake`，整节抄下。看 `awake, screen off` 那几行：`policy0`、`policy4` 的 `avg` 和最高一档的占比，`gpu` 的 `of awake`，有 `1d84000.ufshc` 那一块的话它的 `of awake`（UFS 在读写的时间）；`not read` 是 `-` 或很少。应该：熄屏醒着时 CPU 多数时间在最低一档（醒来那几秒的活很少），`gpu` 的 `of awake` 接近 0 %（熄屏时 GPU 该关着）。不是这样：最高一档占得多，是熄屏时有东西让 CPU 跑满，对着同一份报告的 `Services by CPU time` 看是谁；`gpu` 开着，熄屏几秒后记下 `cat /sys/class/devfreq/5000000.gpu/device/power/runtime_status`。
3. 打 10 分钟字（拔着线：插着线时这几段算 `on external power`，不算 `screen on`）：USB 控制台里 `date +%H:%M` 记下时刻，拔线；按电源键亮屏，打开短信给自己写一条长消息，连着打 10 分钟字（不熄屏、不切走）；按电源键熄屏，插回线，再 `date +%H:%M`，然后 `phone-powerlog report -since <前一个时刻> -until <后一个时刻> > /var/lib/kario-test/freq-typing.txt`，看 `screen on` 那几行。应该：`counted` 约 10 分钟、`of awake` 约 100 %（`policy4` 明显低于 100 % 是大核下过线）；`policy4` 的 `avg` 比第 2 步熄屏时高；`gpu` 的 `of awake` 比熄屏时高（渲染器走 GPU 时；走 CPU 时接近 0，[47](47-6t-checklist-part1.md) §14.4）。
4. 和手取的对一对（可选，插着线，亮屏）：用 §14.47 第 4 步的 `s`、`d`。电脑上 `s a0; date +%s`，按两下电源键（熄屏再亮屏：日志里各记一行），在联系人里按住 ↓ 滚 1 分钟，再按两下电源键，`date +%s; s a1; d a0 a1`。USB 控制台里 `phone-powerlog report -since @<第一个 date> -until @<第二个 date>`：`on external power` 一行每个 policy 的 `avg` 和 `d` 的 Mcycles 除以那个 policy 各行毫秒数之和（换成秒）差不到 5 %，`counted` 和那个和差不到几秒（`d` 从 `s a0` 算到 `s a1`，比日志的两行各宽几秒）。差得多：两份都交给机主。
5. 能耗估计和电量计比（拔着线，约 15 分钟；第 1 步有能耗模型时）：多出来的 CPU 活，估计多出来的功率和电量计多出来的电流应是一个量级。USB 控制台里先 `cat /sys/kernel/debug/energy_model/cpu4/ps:*/power | sort -n | tail -n 1`（大核最高一档一个核的功率，µW），再 `date +%s` 记下（叫它 T），`nohup sh -c 'sleep 420; timeout 360 taskset -c 7 sh -c "while :; do :; done"' > /dev/null 2>&1 &`（7 分钟后让 CPU 7 空转 6 分钟），从记下 T 那一刻起用手机以外的表计时；拔线，亮屏，打开设置 › 电池，不再碰别的：每 20 秒按一下 ↓ 或 ↑ 让屏幕一直亮，第 1、5、8、12 分钟各按两下电源键（熄屏再亮屏：日志里各记一行）。第 13 分钟插回线，USB 控制台里 `phone-powerlog report -since @$((T+30)) -until @$((T+330)) > /var/lib/kario-test/energy-idle.txt; phone-powerlog report -since @$((T+450)) -until @$((T+750)) > /var/lib/kario-test/energy-busy.txt`。每份看 `Battery` 表 `screen on` 的 `mA` 和按频率的时间里 `policy4` 的 `screen on` 一行。应该：忙的那份 `policy4` 的 `mean (est.)` 比闲的多约开头那个最高一档的功率（换成 mW），它的 `avg` 接近大核的最高频率；电量表的 `mA` 忙的比闲的多，多出来的 mA 乘 3.85 V 和多出来的 `mean (est.)` 差两倍以内（估计不含簇、内存和稳压器的损耗，电量计也有误差）。差得远或 `mean (est.)` 是 `unknown`：两份都交给机主。
- 记到：本节（日期、镜像、第 2、3 步抄下的那一节、第 4 步差多少、第 5 步两份的 `mA` 和 `policy4` 那行）；[28](28-battery.md) §5.1「按频率的时间」和「能耗估计」的「**未上真机**」换成结果；提频的比较照 §14.47 记。中文和英文一起改。交给机主：第 2 步熄屏醒着时两个 policy 的 `avg`、最高一档的占比和 GPU 的 `of awake`，和 [47](47-6t-checklist-part1.md) §14.19 第 2 项的数放在一起；第 3 步的 `screen on` 那几行；第 5 步的两份。
- 不要：插着线做第 3、5 步；拿插着线时（`on external power`）的数和拔着线的比耗电；把能耗估计当成量出来的数。
### 14.58 熄屏时谁叫醒 CPU：每个进程、每个中断（整机或 chroot；**未上真机**）

开发机上量的和改的见 [28](28-battery.md) §3「熄屏时谁叫醒 CPU」：熄屏后 Shell 的例行检查、主循环和渲染器的看门狗对齐到同一个 5 秒的格子一起醒，不再给每个事件设帧定时器；audiod 没东西放、没在录、没有通话 3 秒后关掉声卡（aplay 退出），不再每秒醒 50 次；displayd 没有温度区就不读；smsd 没有存不下的消息就不设重试定时器。开发机上整套服务从每秒 310 次降到 9 次。6T 上要看：这几个进程熄屏时是不是也这么少醒；开发机上没有的（telephonyd 接 ModemManager、ModemManager、iwd、systemd、journald、dbus、内核线程）各醒多少；哪些中断在叫醒 CPU；声卡待机以后第一声晚多少。整项**未上真机**。

- 跑（整机 `$W` 或 chroot `$K`，[47](47-6t-checklist-part1.md) §14.1；线插着）：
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
  5. 内存紧张：照 [47](47-6t-checklist-part1.md) §14.1 跑 `--only '^(内存不足|内存紧张)'`，然后 `journalctl -b -u phone-display | grep -i memory`，再做第 2 步。
  6. 预热时核的频率：重启，开机后照第 4 步进设置的子页，最后一个键一放就跑 `for i in $(seq 40); do s=$(cat /proc/$pid/task/$w/stat); c=$(echo $s | awk '{print $39}'); echo $c $(cat /sys/devices/system/cpu/cpu$c/cpufreq/scaling_cur_freq) $(echo $s | awk '{print $14+$15}'); sleep 0.05; done`（`pid`、`w` 照第 1 步；两秒里每 50 ms 一行：预热线程在哪个核上、那个核的频率、预热的 tick）。
- 应该：第 1 步 `paint-warm` 的策略是 5（`SCHED_IDLE`），最多一百个 tick 左右（每秒 100 个；开发机上轮廓加覆盖率约 100 ms，是 10 个），之后不再涨；`/proc/…/sched` 里有 uclamp 的行时 `uclamp.max` 是 0（这个文件要内核开 `CONFIG_SCHED_DEBUG`，没有 uclamp 的行就跳过），journal 里没有 `without uclamp_max` 那一行。第 2 步 `warm` 约 1080 万字节（只有轮廓：待机屏上的汉字少，还学不出位置）；第 4 步以后的第 2 步接近 1258 万（12 MB 满了：覆盖率挤掉了界面以外的字的轮廓）。第 3 步 `warm` 是 0，`rss_anon` 低约 10 MB。第 4 步有预热时 `draw` 比没有时短，设置的子页短得最多。第 5 步用例跑完 `warm` 是 0，内存回到正常几秒后又是约 1080 万，再翻几页又接近 1258 万。第 6 步预热的 tick 涨的那几行，核的频率是它的最低一档（`scaling_available_frequencies` 的第一个），除非同一时刻那个核上还有别的在跑。
- 改不改：第 1 步的 tick 远超过 100（超过 1 s 的 CPU）：小核比估计的慢，考虑少做些（覆盖率少几轮，或只做界面的字的轮廓）或晚些做。journal 里有 `without uclamp_max`：括号里的错误码和 `zcat /proc/config.gz | grep UCLAMP`（有这个文件时）交上来（`EOPNOTSUPP` 是内核没开 `CONFIG_UCLAMP_TASK`，`do_phone_kconfig` 本该拦下）。第 6 步 tick 涨时频率在高档、那个核上又没别的：uclamp 没起作用，交上第 1 步和第 6 步的输出。有预热时第一个键反而慢：它没为输入停下（打字时看 `paint-warm` 的 tick 涨不涨）。内存回到正常后 `warm` 一直不回来：Shell 没发 `fine`（journal 里它的 `memory` 档）。
- 记到：本节（日期、镜像、每步的数字）；[37](37-motion.md) §2.14 的「**未上真机**」换成结果；中文和英文一起改。
- 不要：第 3 步以后留着 `PHONE_PAINT_WARM=0`。

### 14.61 发热降速：温控区、Shell 的档、内核和充电器（整机；**未上真机**）

做了什么见 [28](28-battery.md) §12：Shell 每 5 秒读温控区，按 CPU、GPU、电池、外壳分档，坏读数、没印证的跳变和读不出来的一次（第 3 次才不算这个温控区）不算，温时停提频、推迟后台任务、自动更新和预取的缩略图，热时渲染器最高 30 帧、背光暗 20%、提示，危急时亮屏提示、约 10 秒后关机。6T 上要看：有哪些温控区，平时和忙时多少度；Shell 认出了哪些；用内核的 `emul_temp`（`CONFIG_THERMAL_EMULATION`，6T 的内核有）假装热时各档做没做；内核自己的降频从哪里开始；接着充电器时 PMI8998 怎么管电池的温度。整项**未上真机**。

- 跑（整机，这棵树合并这项以后构建的镜像；[47](47-6t-checklist-part1.md) §14.1 的 `$W`，`ssh root@172.16.42.1`；日志 `journalctl -b -u phone-display --no-pager | grep 'thermal:'`）：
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
- workqueue 卡住（kario-bsp 的又一个补丁，`phone-fajita.cfg` 和 `tests/lockup-test.py`，2026-12-04；2026-12-27 发布，pin-8d47528 起在 kario 钉的 kario-bsp 里）：一个 worker pool 里排着工作、30 秒（`workqueue.watchdog_thresh`）一件也没往前走，打出 `BUG: workqueue lockup - pool cpus=4 node=0 flags=0x0 nice=0 stuck for 31s!`，接着是忙着的 workqueue 和 pool（`in-flight: 87:blk_mq_run_work_fn for 31s`：正跑着哪个工作、跑了多久）和忙着的 worker 的调用栈，只警告（`CONFIG_WQ_WATCHDOG=y`、`CONFIG_BOOTPARAM_WQ_STALL_PANIC=0`）。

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

### 14.64 基带起来以后 SYSTEM_NOC 上的安全违规：就是晚的那种开机复位（§14.147），不用二分了（整机）

2026-12-01 Honor 读的转储（[39](39-oneplus-6t.md) §8.5、§16.21）：userdata 布局刷好后的第一次开机，基带起来 1.5 s 后，TrustZone 截住片上总线 SYSTEM_NOC 上的一次安全违规，直接进了 CrashDump，Linux 来不及打印任何东西；PMIC 记的是 PS_HOLD 热复位。只有这一个样本，之前几次 userdata 布局的开机基带都正常。

**2026-12-28 知道了是哪一步**：这就是 019c 上那种晚的复位，原因和修法在 §14.147。`qcom_scm` 探测时有几次 TrustZone 不认识的调用，两边的日志都记了（TZ 的 `(70020e c2002404)` 两次和 `(70020e 72000602)`，内核的 `qcom_scm: convention`、`found qseecom`、`untested machine`），所以两个时钟对得准：TZ 的比内核的多 4.281 s。NOC 错误在内核的 15.732 s，15.70 s 那一行以后 35 ms；好的开机里，ath10k 把 Wi-Fi 固件的内存（wlan-msa）交给基带也在那一行以后 31–39 ms。别的 CPU 再过 31 ms 停下。被拒绝的地址不在交出去的那块里，在紧挨着它的 mpss 里。是哪个主设备还不知道。下面是那之前写的，二分不用做了；读别的 NOC 错误时还用得上。

- TZ 日志：`ERRLOG0_LOW = 0x415`、`ERRLOG0_HIGH = 0x3f`、`ERRLOG1_LOW = 0x12b`、`ERRLOG1_HIGH = 0x2101`、`ERRLOG2_LOW = 0x92adf300`、`ERRLOG3_LOW = 0x200`，然后 `Fatal Error: NOC_ERROR`，CPU 1 上的 FIQ 198。按 Arteris FlexNoC 通用的格式读（高通没公开 SDM845 的）：ERRLOG0 的 bit 10:8 是错误码，4 是安全违规；ERRLOG0_HIGH 是长度减一，64 字节；ERRLOG2 是地址 0x92adf300，在 mpss（0x8e000000–0x957fffff，基带的内存，基带起来以后只归它）里面；ERRLOG1 是路由号，说明是哪个主设备发的，要高通的 SDM845 路由表才解得开；ERRLOG3 当作用户位（当作地址的高 32 位，地址就不在内存里了）；ERRLOG0 的操作码对不上通用格式，是读是写不知道。TZ 的时间戳 0x16e73f3d 是开机 20.0 s，内核的 15.73 s。
- 内核最后几行：14.52 s `ipa 1e40000.ipa: received modem running event`、`remoteproc3 … is now up`，15.70 s `qcom-q6v5-mss 4080000.remoteproc: Handover signaled, but it already happened`。这一行不是基带重启：从报告 001 起每次开机都有，总在 `is now up` 以后 1.1–1.2 s（报告 011 里 cdsp 也有）。7.1-rc1 给 SMP2P 加的 v2（42c4cf5d4828）在协商了 SSR 应答以后，每来一次中断都把所有入站位记的「上次的值」清零，提交说明写的却是「检测到 SSR 时」；于是下一次中断把还是 1 的位都当成新的上升沿再报一遍。收到的一方都挡住了重复（q6v5 的 `handover_issued`、IPA 的 `notified`），所以只多一行日志，它不碰内存，和这次崩溃无关。上游到 master 都还是这样。kario-bsp 给 linux-sdm845 的补丁 `0004-soc-qcom-smp2p-Reset-the-inbound-values-only-on-a-restart.patch` 只在对方真的重启了才清零（kario-bsp 的 `tests/smp2p-test.py`：一个位置 1 以后它的处理函数只跑一次，对方重启以后再跑一次；原来的代码每次中断都再跑）；带它的镜像上这一行应该不再出现（**未上真机**）。
- 谁会碰 mpss，看 `drivers/interconnect/qcom/sdm845.c` 的拓扑：SYSTEM_NOC 上过的是 aggre1（UFS、SD 卡、QUP1、PCIe0）、aggre2（IPA、加密引擎、QDSS、USB、QUP2、PCIe1）、PCIe、GIC 和 IMEM。GPU（走 mem_noc）、视频编解码 venus、显示和相机（走 mmss_noc）不经过它，排除；基带自己的主设备在 mpss 里是允许的。
  - IPA：6T 上它的固件由 Linux 加载（`qcom,gsi-loader = "self"`），在 ipa-fw（0x8c400000）和 ipa-gsi（0x8c410000），都不在 mpss 里；`IPA driver setup completed` 在基带起来以前。基带「正在启动」时驱动给 IPA 的微控制器上电、把 SMP2P 上的时钟回答复位；「已经起来」（`received modem running event`）时只记这一行。之后基带经 QMI 和 IPA 驱动握手，成功时什么也不记：正在这个窗口里。
  - Wi-Fi：WCN3990 的固件跑在基带的处理器上。正常的开机（报告 016）handover 那行之后 0.09 s 就是 ath10k 的 `qmi chip_id`，接着 `qmi fw_version`：也在这个窗口里。ath10k 只把 wlan-msa（0x8df00000，1 MiB，紧挨在 mpss 下面）分给 Wi-Fi，范围外的一律拒绝，分不到 mpss 的页；可 WCN3990 的拷贝引擎自己就是一个 DMA 主设备。
  - 其余：rmtfs 用 0xf5b00000 那块（不在 mpss 里），也是它启动基带（`rmtfs -r -P -s`）；memshare 内核和用户态里都没有。第一次开机 ext4 在扩、UFS 很忙，可 UFS、USB、QUP 都经过 SMMU，地址错了先报的是 SMMU 的错误。sdm845-mainline 关掉了加密引擎（`crypto@1dfa000`：用它会陷进 TrustZone、硬复位）。
- 7.1-rc1 里查过：`qcom_q6v5_mss`（新 SoC；sdm845 不设 `need_pas_mem_setup`）、`qcom_q6v5.c`（2025-09 以来没变）、`drivers/net/ipa`（IMEM 那块改从设备树读，sdm845 上还是 0x146bd000、0x2000，和以前一样；其余是 IPA v5 的）、ath10k 的 QMI：没有碰 mpss 的回归。Kario 原样用 sdm845-mainline 的设备树，它和上游 7.1-rc1 在基带、IPA、Wi-Fi 和保留内存这几个节点上一样。
- 固件：sdm845-mainline 的 firmware-oneplus-sdm845 只有 `enchilada` 一个目录，6 和 6T 共用（上游 6T 的设备树也指向它）；6T 的 MBA 每次开机都验过、跑起来了。是不是和这台 6T 自己 `modem` 分区里的同一版：第 5 步（2026-12-19 起默认的镜像用的就是分区里的那份，[39](39-oneplus-6t.md) §10.1）。

所以那时还说不出是谁。二分的开关是内核的 `module_blacklist=`（逗号分开的模块名，内核加载模块时照它拒绝；这三个都编成了模块）：

| 模块 | 关掉的 | 代价 |
|---|---|---|
| `ipa` | IPA | 没有移动数据；电话、短信、Wi-Fi 还在 |
| `ath10k_snoc` | Wi-Fi | 没有 Wi-Fi |
| `qcom_q6v5_mss` | 基带 | 没有电话、短信、移动数据，也没有 Wi-Fi（它的固件跑在基带上）；rmtfs 起不来、一直重启，不碍事；充电模式也不加载它 |

- 跑（**2026-12-28 起不用做**；装着 userdata 布局的 6T，镜像照旧）：
  1. 复现率：同一个安装正常重启 10 次（Shell 的电源菜单或 `systemctl reboot`）。每次起来记上次重启（§14.52）和 `dmesg | grep -e 'is now up' -e 'Handover signaled' -e 'qmi chip_id' -e 'ipa 1e40000'`。10 次都不出：是第一次开机才有的条件（ext4 在扩，什么都是第一次），那就重刷、看第一次开机，做 3 次（`fajita-flash.sh flash` 重写 userdata，手机上 Kario 的数据没了）。
  2. 每次 CrashDump：照 [39](39-oneplus-6t.md) §8.5 读，ERRLOG1、ERRLOG2、ERRLOG3 和上面的比。带 §14.63 补丁的镜像出错时不停在 CrashDump，重启回来，上次重启是「复位（没有正常关机）」、控制台停在 16 s 左右：数次数照样数，要转储时用第 4 步的命令行。
  3. 10 次里出 2 次以上：分别关掉 `ipa`、`ath10k_snoc`、`qcom_q6v5_mss`，每个 10 次（第一次开机才出的，每个 3 次，用第 4 步）。正常重启的长期关法（userdata 布局的根可写；A/B 布局只能用第 4 步）：`echo 'blacklist ipa' > /etc/modprobe.d/zz-noc.conf; sync; systemctl reboot`，起来以后 `lsmod | grep -w ipa` 是空的。换下一个就改这个文件，做完删掉。udev 按别名加载模块，`blacklist` 挡得住（充电模式就是这样关掉基带和 Wi-Fi 的）。
  4. 只这一次开机（第一次开机，或要从开机就开着转储模式）：启动镜像的命令行加上开关，用 `fastboot boot` 起一次（[39](39-oneplus-6t.md) §5 的 `boot-with`，同 [47](47-6t-checklist-part1.md) §14.24 工厂模式的做法；关别的就把 `ipa` 换成 `ath10k_snoc` 或 `qcom_q6v5_mss`）：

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
- 改不改：不改驱动，改的是设备树里那块内存的地方（§14.147）。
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
  3. 关掉 IMS 再来一遍：`systemctl stop 81voltd`，等到 `/usr/libexec/phone-telephonyd/ims-status` 不再说 `registered`（最多一分钟），`phone-sms-diag -o /var/lib/phone/sms-diag-noims.txt`，再发一条；做完 `systemctl start 81voltd`，一分钟内 IMS 又注册上（[47](47-6t-checklist-part1.md) §14.21）。第 019 轮这一步没收到、IMS 也没回来：原因和下一轮的做法在 §14.145。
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
  5. 不同步的重启：在张三的会话里发一条，看见机器人的回复、数到 2，立刻在 USB 控制台 `echo b > /proc/sysrq-trigger`（[47](47-6t-checklist-part1.md) §14.41）；起来以后打开聊天示例。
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
- 记到：[39](39-oneplus-6t.md) §16 新的一节（日期、镜像、两次开机每一段的秒数）；本节和 [04](04-ui-language-telephonyd.md) 两条的「未上真机」；[47](47-6t-checklist-part1.md) §14.20 表 phone-qcom-pdc、ModemManager 两行。
- 不要：量的时候重启服务、开关飞行模式；把 `--debug` 的 drop-in 留在手机上；贴号码、IMEI、ICCID、IMSI（这几条命令的输出里没有，`--debug` 的日志里有）。

### 14.71 同时按电源键和音量键：卡住、画面溢出屏幕、电源菜单里点不了「关机」（机主 2026-12-05，镜像 017；改法在 2026-12-05 以后构建的镜像里，**未上真机**）

机主在 017 上同时按下电源键和一个音量键（哪一个没说），手机卡住，然后画面溢出屏幕，电源菜单里点「关机」没反应，只有重启才好。分析见 [28](28-battery.md) §7「放大镜和电源菜单」：Shell 没有电源键加音量键的组合；两个音量键一起按下（握着手机按到音量键中间）是辅助功能快捷方式，默认打开放大镜，放大时每帧整屏按 2 倍重画（6T 上一秒两三帧），画面围着焦点放大 2 倍，渲染器不报触摸，重启以后放大就没了。这是推断：017 的 Shell 不记快捷方式，journal 里看不出来。熄屏亮屏时的显示模式在代码里查过不变（同一个模式、同一块缓冲）；在手机上用下面第 1 步对一下。PMIC 自己按住电源键（或电源键加音量键）一段时间就复位（[47](47-6t-checklist-part1.md) §14.10，[28](28-battery.md) §7「按住电源键不放会重启」），按的时间量下来记在这里。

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

- `phone-qcom-pdc` 激活的运营商配置存在基带的 EFS 里，重启就没了。`pdc-select` 激活以前先在 `/var/lib/phone-qcom/pdc-<MCC>-<MNC>` 记下 `activated`，以后的开机看到记录就不动（[39](39-oneplus-6t.md) §11.1 第 2 步），基带却回到了 Android 留下的配置：激活过的只在那一次开机里有效。报告 008、009 上开机那次它读不到归属网络，一次也没激活过（[39](39-oneplus-6t.md) §16.13）；SIM 卡开机以后才插进来时 `phone-qcom-uim-watch` 跑的那次可能激活。手工激活的（[47](47-6t-checklist-part1.md) §14.6「VoLTE」第 7 步）、装进去的（第 8 步）也一样重启就没了。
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

6T 的 ABL 解锁着，追加给内核的命令行上有 `androidboot.verifiedbootstate=orange`（2026-11-24 在这台 6T 上记下的那一串，[39](39-oneplus-6t.md) §1；`yocto/qemu-userdata.sh` 照它模拟）。2026-12-07 以后构建的镜像里，系统的 `phone-keystored` 读它，照「设置 › 解锁设备」的解锁做：第一次开机清掉全部应用密钥（飞钱的、推送的；账号的密码不在其中），写解锁标记和解锁过的记录，设备认证从此报 `unlocked`，设置里写着「已解锁」，锁不回去（[43](43-phone-partitions.md) §7.1、§8.2）。这台 6T 没有出厂证书，镜像 018 起的飞钱（kario-os/feiqian，2026-12-09）把它当测试设备：照样付款，并在屏上写明（只有出厂认证过的手机，设备证书连到飞钱钉住的生产根，解锁了才不付款；[43](43-phone-partitions.md) §7.1）；更早的镜像里的飞钱在这里不付款。更新服务器收它的回报但分批推送不计入（[25](25-system-update.md) §0）。自测、浸泡用 Shell 自己起的服务，那里的设备照旧可信（[47](47-6t-checklist-part1.md) §14.1）。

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

- 跑：[47](47-6t-checklist-part1.md) §14.19 第 2 项那一夜（不接充电器、灭屏、不碰，7 小时以上；插着 SIM、开着移动数据，Wi-Fi 照平时）。早上按一下电源键，接上电脑，在 USB 控制台里：`journalctl -b -u phone-display -u phone-shell -o short-precise --no-pager | grep -E 'standby: |sleep: woke after' > /tmp/deep-night.txt`；用 `scp root@172.16.42.1:/tmp/deep-night.txt .` 取回来，和待机报告一起发回。
- 应该：灭屏约一小时后有 `standby: deep (quiet for 1h0m0s with the screen off, no accelerometer)`。之后 `sleep: woke after …` 约每 28 分钟一行（学到的心跳；运营商的 NAT 撑不了这么久时更短），由基带叫醒，此外是夜里的电话、短信和推送，没有只由 `alarmtimer` 叫醒、隔约 15 分钟的（那是浅待机的维护唤醒；深度待机里 RTC 只为闹钟、定时通知、应用自己的长连接或过了时候的心跳响）。然后是 `standby: maintenance window 1 (the push heartbeat, periodic wake 1 of deep standby)`、`… window 2 (… periodic wake 2 …)`、`… window 3 (… periodic wake 4 …)`，之后约每 2 小时一个。推送连接断着时：`(the maintenance wake, …)`，每 15 分钟醒一次。
- 记下：`standby: deep` 什么时候来的；之后每小时 `woke after` 有几行，几行是基带、几行是 `alarmtimer`、几行是别的叫醒的；每个窗口的时间和第几次周期唤醒；夜里有没有 `standby: light` 或 `standby: awake`，原因是什么；待机报告里每小时的唤醒（018 起，[47](47-6t-checklist-part1.md) §14.19 第 2 项）。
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

`SIM1` 在模拟基带上有（[30](30-nfc.md) §6.2）；手机上 ModemManager 后端经板子的 SIM 通道程序到卡，6T 上是 kario-bsp 的 `phone-qcom-uicc`（[30](30-nfc.md) §6.2.1；在 kario-bsp 的 pin-57fc099 里，kario 2026-12-10 起钉它，018 起的镜像都有）。要在 6T 上知道：卡里有没有 ARA-M，基带让不让经 QMI 开逻辑通道，通道是不是跟着开它的客户端（第 1 到 6 步，只用 qmicli，哪个镜像都能跑）；Kario 的路通不通（第 7 到 10 步，镜像里有 `phone-qcom-uicc` 时）；没有 ARA-M 的卡把访问规则文件放在哪儿（第 11 步，2026-12-23）；经程序读不读得出 SIM 卡的紧急号码（第 12 步，2026-12-25）。还没有用 `SIM1` 的应用，所以 Kario 的路经程序的 `--probe` 试：它走的就是 telephonyd 连上来时的那些代码（卡状态、开通道、发命令、关通道、放掉客户端）。只读，不改卡里的东西。

- 跑（USB 控制台的 SSH，[39](39-oneplus-6t.md) §7；插着平常用的 SIM 卡；借得到运营商的「超级 SIM 卡」（营业厅换的，数字人民币的 SIM 卡硬钱包用它）的话两张都跑）：
  1. 卡和卡槽：`qmicli -p -d qrtr://0 --uim-get-card-status`，只记每个卡槽的 `Card state` 和应用的 `Application type`。
  2. 开一个到 ARA-M 的通道：`qmicli -p -d qrtr://0 --client-no-release-cid --uim-open-logical-channel=1,A0:00:00:01:51:41:43:4C:00`（卡在卡槽 2 时把 `1` 换成 `2`；AID 的写法先用 `qmicli --help-uim` 核对）。记下 `Open Logical Channel operation successfully completed: <N>` 的 N 和留下的客户端号 `CID: '<cid>'`，或者出错的那一行（`QMI protocol error (…)`）。
  3. 开成了就读规则：`qmicli -p -d qrtr://0 --client-cid=<cid> --client-no-release-cid --uim-send-apdu=1,<N>,80:CA:FF:40:00`；再不带 `--client-cid`（一个新的客户端）发同样的命令。记下两次的回答：最后两个字节是状态字，`90:00` 是有规则，`6A:88` 是没有规则（规则是应用的哈希和 AID，不是个人的，可以整条贴上）。第一次成了、第二次失败：通道跟着客户端。
  4. 关通道、放掉客户端：`qmicli -p -d qrtr://0 --client-cid=<cid> --uim-close-logical-channel=1,<N>`（不带 `--client-no-release-cid`，客户端随之放掉）。
  5. 不带 AID 开通道、再经它选：`qmicli -p -d qrtr://0 --client-no-release-cid --uim-open-logical-channel=1`，然后 `qmicli -p -d qrtr://0 --client-cid=<cid> --client-no-release-cid --uim-send-apdu=1,<N>,0<N>:A4:04:00:09:A0:00:00:01:51:41:43:4C:00`（N 是 1 到 3 时类别字节是 `0N`），记下回答，再照第 4 步关掉。
  6. 之后打一个电话、发一条短信、关开一次移动数据，看电话功能照常。
  7. 程序在不在：`systemctl status phone-qcom-uicc.socket` 是 `active (listening)`，`ls -l /run/phone/uicc.sock` 是 `srw-rw----`、root 和组 phone-telephonyd 的（kario 钉着 kario-bsp 的 pin-57fc099 时构建的镜像是 `srw-------`、root 的，018 就是：组是 pin-21a0a4f 带来的，kario 2026-12-16 起钉它）；`journalctl -b -u phone-telephonyd | grep 'logical channels through'` 有一行 `the SIM's logical channels through /run/phone/uicc.sock`。
  8. 经程序读 ARA-M 的规则：`/usr/libexec/phone-qcom/phone-qcom-uicc --probe A00000015141434C00 80CAFF4000; echo $?`。记下打出的每一行（`open …`，`ok <N> <SELECT 的回答>` 或 `err …`，`transmit <N> …caff4000`（类别字节像 telephonyd 写的：通道 1 到 3 是 `8<N>`），`ok <回答>`，`close <N>`，`ok`）、退出码，和 stderr 上的 `the UIM service's client <cid> through qmi-proxy`。
  9. 卡不在时再跑第 8 步（关机取出卡再开机，或者按 [47](47-6t-checklist-part1.md) §14.26 开着机拔卡，等 `SIM: absent`）：记下回答和退出码。插回卡、等到 `SIM: ready` 以后再跑一次第 8 步。
  10. 之后照第 6 步再试一遍电话功能；`journalctl -b -u ModemManager --since '<第 7 步的时间>'` 里没有新的错误。
  11. 没有 ARA-M 的卡（第 2 步失败的），看它的 PKCS#15 应用，SEAC 的访问规则文件在那里（[30](30-nfc.md) §6.2）：`qmicli -p -d qrtr://0 --client-no-release-cid --uim-open-logical-channel=1,A0:00:00:00:63:50:4B:43:53:2D:31:35`，再用 `A0:00:00:00:18:47:50:41:43:2D:31:35` 跑一次；开成了就 `qmicli -p -d qrtr://0 --client-cid=<cid> --client-no-release-cid --uim-send-apdu=1,<N>,0<N>:A4:00:04:02:50:31:00`（按文件号选 EF_ODF），记下回答，再照第 4 步关掉。镜像里有 `phone-qcom-uicc` 时经程序也跑一次：`/usr/libexec/phone-qcom/phone-qcom-uicc --probe A000000063504B43532D3135 00A4000402503100; echo $?`，再用 `A000000018475041432D3135`。两个都开不成时读卡的 EF_DIR，里面写着卡上有哪些应用：`qmicli -p -d qrtr://0 --uim-get-file-attributes=0x3F00,0x2F00`（记下记录数和每条的长度），再每条记录 `qmicli -p -d qrtr://0 --uim-read-record=record-number=<i>,record-length=<长度>,file=0x3F00-0x2F00`（两种写法都先用 `qmicli --help-uim` 核对；被拒的记下那一行）。镜像里的 `phone-qcom-uicc` 有 `dir` 时（kario-bsp 2026-12-24 起，kario 钉上它以后的镜像：pin-f759482 起有，这棵树钉的 pin-6cf3c34 有；**未上真机**）经程序也读一次（只读）：`/usr/libexec/phone-qcom/phone-qcom-uicc --probe-dir; echo $?`（以前的程序不认识这个选项，打出 `phone-qcom-uicc: no socket: --socket, or started by phone-qcom-uicc.socket`、退出码 1，什么也不做）。
  12. 经这个程序读 SIM 卡的紧急号码：`mmcli -i 0`（记 `emergency numbers` 那一行，没有就记没有），再跑 `/usr/libexec/phone-qcom/phone-qcom-uicc --probe-ecc; echo $?`；记下打出的每一行、stderr 的几行和退出码（照 [46](46-qcm6490-checklist.md) §11.6 的「应该」：`ecc`、`ok <号码>/<类别> …` 和 0；卡上没有 EF_ECC 是 `err nofile` 和 1；`err failed …` 带基带的话）。再记 telephonyd 拿到了什么：`journalctl -b -u phone-telephonyd | grep 'from its EF_ECC'`（照 §11.6 的「应该」）。
- 应该：第 2 步开成，通道号在 1 到 19 之间；有 ARA-M 的卡第 3 步第一次回 `FF:40:…:90:00` 或 `6A:88`；没有 ARA-M 的卡第 2 步就失败（记下错误）；第 6 步照常。第 7 步三样都在。第 8 步和第 2、3 步一致：有 ARA-M 的卡 `ok <N> …9000`（N 在 1 到 19 之间，SELECT 的回答以状态字 `9000` 结尾，比 qmicli 多出 SELECT 的回答），第二个 `ok` 和第 3 步第一次的回答一样，最后 `ok`，退出码 0；没有 ARA-M 的卡 `err noapplet`（或 `err failed …`，记下原话），退出码 1。第 9 步卡不在时 `err nocard`、退出码 1，插回后和第 8 步一样。第 10 步照常。第 11 步：有访问规则文件的卡两个里开得成一个（经程序是 `ok <N> …9000`、退出码 0），选 EF_ODF 回它的 FCP（`62:…:90:00`，或者 `61:xx`，还有要读的）；那里回 `6A:82` 是应用里没有 EF_ODF；两个都开不成（`SimFileNotFound`、`err noapplet`）就是这两个 AID 下没有 ARF，这时看 EF_DIR 的记录里有没有模板（`61`）写的 AID（`4F`）以 `E8:28:BD:08:0F` 开头，或者是那两个 AID 后面再多几个字节：这是 Kario 经 EF_DIR 找应用的另一种找法（2026-12-23）。经 `--probe-dir`：先打 `dir`，再打 `ok <记录> ...`，记录照卡上的顺序，和 qmicli 读出的逐条逐字节一样（十六进制、小写、没有冒号；至多 16 条），退出码 0；卡上没有 EF_DIR 是 `err nofile`，卡不在是 `err nocard`，退出码都是 1；`err failed …` 记下原话。记录里是应用的标识和标签，不是个人的，可以整条贴上。
- 记到：本节（日期、镜像、卡是哪家运营商的、是不是超级 SIM 卡、每一步的回答，第 8、11、12 步的输出可以整条贴上）；[04](04-ui-language-telephonyd.md)「SIM 卡当安全芯片」和 [30](30-nfc.md) §6.2.1（第 11 步的记到 §6.2；第 12 步的记到 [04](04-ui-language-telephonyd.md)「SIM 卡的紧急号码经板子的程序」和 [30](30-nfc.md) §6.2.1 里 phone-qcom-uicc 那段）里的「**未验证**」「**未上真机**」换成结果；中文和英文一起改。
- 不要：发第 3、5、8、11 步以外的 APDU（别的命令可能改卡里的东西、用掉 PIN 的次数；第 11 步的 SELECT 和读 EF_DIR、第 12 步读 EF_ECC 只读）；拨第 12 步读到的任何一个号码；贴出 ICCID、IMSI。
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
- 应该：第 2 步的三个数和待机报告「Budget」一节的睡着的占比、每小时唤醒、平均电流一样（同一个量法）；2026-12-25 以后的镜像上两边都不算电量计的跳变（[28](28-battery.md) §5.2「用电池时」）：报告里 `charge` 下面有 `left out` 一行时，「Budget」的平均电流后面写去掉了几次、多少 mAh（`charge_now, 1 jump of it left out: 74 mAh`），这一页的「每小时用电」也已经不算它们，两边照样一样；2026-12-23 以后的镜像上「Budget」的唤醒分浅待机、深度待机两行（[28](28-battery.md) §5.2），第 2 步的每小时唤醒是整夜的：两行的每小时次数各乘它后面的小时数，加起来除以量的小时数；6T 的 SKU 没有目标，「每小时用电」下面没有「这台手机的设计」。「长连接示例」一行是「不限制时：每天约 42.2 mAh · 自己的连接，心跳间隔 10 分钟」（推送心跳学到 28 分钟时；学到的不比 10 分钟长时是「不会单独唤醒手机」），天气「不限制时：每天约 7.3 mAh · 后台任务 2 个」。第 3 步：日志里有 `standby: com.example.keepalive not held back in deep standby`；`standby: deep (…)` 之后照旧有 `keepalive: woke for com.example.keepalive's heartbeat (every 10m0s)`，`sleep: woke after` 里有约 10 分钟一次由 `alarmtimer` 叫醒的（每小时最多 6 次），没有 `… waits for the push heartbeat or a maintenance window (deep standby)`。
- 记下：页面上的三个数和报告里的；每个应用的估计；豁免的 3 小时里每小时的唤醒，和 §14.82 不豁免的一夜比多了多少（估计说每天多 92.6 次，约每小时 3.9 次）。
- 记到：本节（日期、镜像、这些数）；[28](28-battery.md) §13.3「实现（设置 › 电池 › 待机）」的「**未上真机**」换成结果；中文和英文一起改。
- 不要：夜里碰手机、接着线（都让它出深度待机）；豁免以后忘了关掉。

### 14.86 GPU 路径用自己的缓冲：晚的那一帧（2026-12-09；单元测试 ✓；**未上真机**）

[42](42-gpu-rendering.md) §4.8：GPU 路径上渲染器画进自己的 GBM 缓冲，不再经 GBM surface（不调 `eglSwapBuffers`），挑最后画过的那块，翻页完成了就马上放出前一块；`PHONE_PAINT_GPU_POOL=0` 照以前走 surface。这一节在同一个镜像上比这两样：按键晚的那一帧（报告 009：GPU 两条路都比 CPU 路径晚差不多一个面板周期，42 §11.1）、卡在 17.5–17.9 ms 的帧时间 p95、上屏那一遍画多少。整项**未上真机**。

准备：同 §14.55（合进去以后用这棵树出的 GPU 测试镜像，[47](47-6t-checklist-part1.md) §14.1 的 `$W`，`ssh root@172.16.42.1`，一样的设置，手机先凉着）。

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

- 准备：合并这一项以后构建的镜像（未成年人模式开着，产品的账号服务器是内测的那台，[47](47-6t-checklist-part1.md) §14.16 最后一条）；内测的账号服务器先换上撤回不删配对的 kario-accountsrv（内部仓库，随 r124 发布，要重新部署）；两个能收验证码的邮箱 A、B；一台电脑上的浏览器打开家长网页（`<账号服务器>/family/`）。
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

- 准备：合并这一项以后构建的镜像；设置里打开开发者模式，插上电脑、信任它；相册里有一张 8 MB 以内的 JPEG 照片；[47](47-6t-checklist-part1.md) §14.1 的 `ssh root@172.16.42.1`。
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

先决：[47](47-6t-checklist-part1.md) §14.34 读得到标签（[30](30-nfc.md) §8.4 说现在的版本在 6T 上找标签一直出错）；那一节第 5 步不行，这一节就不用试，只记一句。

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
  - 2026-12-12 以后构建、带飞钱的 6T 试用镜像，`PHONE_BRINGUP = "0"`（[39](39-oneplus-6t.md) §4）：带 USB 控制台的镜像上 USB 控制器归控制台，没有信任的数据线（[27](27-usb-typec.md) §3.4；本文 [47](47-6t-checklist-part1.md) §14.24 的最后一条），`kario device` 用不了。
  - 和 6T 配好的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.11）。系统的确认框和改支付密码的界面弹出时屏上没有数字键盘，6T 上的支付密码只能用它打；它的键是手机自己的按键，不是电脑发来的。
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
- 扫码点餐的小程序（2026-12-20 起，wt-miniapprequest，[22](22-developer-api.md) §9.5；开发机上单元测试和自测 ✓，**未上真机**）：它经宿主的 `phone.request` 向同一个演示商户下单（宿主只连镜像给的 `PHONE_MERCHANT_SERVER`，开发镜像上是 `http://127.0.0.1:8791`），付商户签名的订单。跑：电脑上显示内容是 `PAY|M10086|晨光咖啡|1800` 的二维码（`qrencode -t UTF8 'PAY|M10086|晨光咖啡|1800'`）；手机上主菜单 ›「小程序」›「晨光咖啡点餐」，按 `?` 看「关于此小程序」，返回；按「扫码点餐」、同意用相机、扫电脑上的码；在「拿铁」上按两次 OK，往下到「去支付」按 OK，付款请求出来以后照第 2 步付；再取 `journalctl -u phone-chatsrv -b | grep 'order '` 和 `journalctl -u phone-display -b | grep 'request POST /v1/orders'`。应该：「关于此小程序」写「上网只连商户服务器（127.0.0.1:8791）」；付款请求写「「晨光咖啡点餐」请求付款」「向「晨光咖啡」付款 ¥36.00」「商户 M10086 签名的订单」；付完小程序的完成页写「订单由商家签名」和同一个订单号；phone-chatsrv 多一行 `order CAFE… for com.phone.miniapp/晨光咖啡点餐: 拿铁×2, 3600 cents`，宿主记一行 `request POST /v1/orders: 200`。提示「连不上商家：…」就是宿主连不上 phone-chatsrv：记下提示的原因和宿主的那一行。

### 14.93 家长远程管理：家长的账号满了，「允许」留着配对码（2026-12-13；单元测试 ✓；**未上真机**）

[19](19-core-apps.md) §1.2「家长的账号满了」：家长的账号已经管满了手机时手机按「允许」，账号服务器回 409 带 `full`，认领和配对码都留着；手机说「<邮箱> 的账号不能再管更多手机了；等对方解除关联一台后再允许」，家长解除关联一台以后再「允许」就关联上。要看的：真的账号服务器和手机一起这样走（单元测试用的是模拟的服务器）。

- 准备：两台装着合并这一项以后构建的镜像的手机（未成年人模式开着，产品的账号服务器是内测的那台，[47](47-6t-checklist-part1.md) §14.16 最后一条）；内测的账号服务器先换上账号满了时留着配对、家长网页上写明账号满了的 kario-accountsrv（内部仓库，2026-12-13 合并，要重新部署）；能收验证码的邮箱 A，A 的账号上已经关联了 9 台手机（或者用一个已经有 9 台的测试账号）；一台电脑上的浏览器打开家长网页（`<账号服务器>/family/`），第二台手机经 USB 连着这台电脑（开发者模式，信任这台电脑）。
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

- 准备：即时通讯服务器先部署上云（内部仓库的部署步骤，日间协调做），再重新生成内测镜像的 `services.env`、构建 6T 的内测镜像、刷入（[47](47-6t-checklist-part1.md) §14.16）；即时通讯服务器的两个邀请码（一个给这台手机，一个给另一台手机或电脑上的客户端）；连着 USB 控制台（[39](39-oneplus-6t.md) §7）。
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
  - 合并这一项以后构建、装着即时通讯应用的整机镜像（[47](47-6t-checklist-part1.md) §14.1）；手机连着 Wi-Fi（关上飞行模式以后要回到有网络）；蓝牙键盘（[47](47-6t-checklist-part1.md) §14.11）；USB 控制台（[39](39-oneplus-6t.md) §7）。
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

   [47](47-6t-checklist-part1.md) §14.1 的 drop-in，排在产品层的 `services.env` 后面、盖过它，重启手机就没了；phone-chatsrv 和镜像里原来给应用的服务器都不动。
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
  - 两台 6T，A 和 B，都是整机（[47](47-6t-checklist-part1.md) §14.1），刷着合并这一项以后构建、装着即时通讯应用、用云端推送网关的内测镜像：`grep PUSH_GATEWAY /usr/share/phone/services.env` 打出 `PHONE_PUSH_GATEWAY` 和 `PHONE_PUSH_GATEWAY_CERT` 两行（用手机自己模拟的网关时，一个替身推不到两台）。两台和电脑连同一个 Wi-Fi，各有 USB 控制台（[39](39-oneplus-6t.md) §7）；`ssh root@172.16.42.1` 连到插着线的那台，一次插一台就够。
  - 一个有账号、经云端推送网关推送的即时通讯服务器：这里用应用的替身服务器，在电脑上跑，带两个邀请码，不用 §14.94 云上的服务器。替身按即时通讯应用自己的测试步骤（它的 README）在电脑上编好，下面叫 `./standin`。
  - 每台手机上即时通讯应用的 id、程序和数据目录：控制台上 `grep -l '<主菜单上它的名字>' /usr/share/phone/apps/*/manifest.json` 找到它的清单，`grep -e '"id"' -e '"exec"' <那个清单>` 打出 id 和程序名；每台的控制台上先设 `ID=<id>; P=<程序名>; D=/var/lib/phone/apps/$ID`。
- 跑：
  1. 电脑上（A 插着线）：照手机的推送网关起替身：

```
GW=$(ssh root@172.16.42.1 '. /usr/share/phone/services.env; echo $PHONE_PUSH_GATEWAY')
scp root@172.16.42.1:$(ssh root@172.16.42.1 '. /usr/share/phone/services.env; echo $PHONE_PUSH_GATEWAY_CERT') pushgw.pem
./standin --listen 0.0.0.0:8792 --gateway $GW --gateway-cert pushgw.pem --invite abcd-efgh-ijkl --invite mnop-qrst-uvwx > chatsrv.log 2>&1 &
```

  2. 两台手机上各做一次（插着线的那台的控制台；第一行换成电脑的 Wi-Fi 地址），让应用连电脑上的替身（[47](47-6t-checklist-part1.md) §14.1 的 drop-in，重启手机就没了）：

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

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16）；设置里的粗体文字、大字号都关着；通话记录里至少有一个通话（先打一个电话）。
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

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16）；音乐库里至少三首歌（没有就用演示曲目）；第二部手机能打过来；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）。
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

[22](22-developer-api.md) §11：以前领证书只证明了 Ed25519 设备密钥，SM2 根照申请里写的 SM2 公钥签，申请的设备号是不是它那把公钥的也没人核对。现在 `factory.Provision`（`phone-factory-test --provision` 走的就是它）让手机经测试程序在两条链上各做一次设备认证（`POST /v1/keystore/attest`，第二次带 `"alg": "sm2"`），两次都核对过、设备号是它的 Ed25519 公钥的，才签发。宿主机测试里没领证书的密钥服务用开发用的 SM2 证书做 SM2 链上的认证；要看的：6T 的测试程序和密钥服务在工厂模式里也这样答，领证书照样成功。2026-12-15 起两次认证签的都是写着两把设备公钥的 `keystore.ProvisionMsg`，对着申请核对：用那以后构建的镜像，同一次领证书也就查了 6T 的密钥服务这样签。2026-12-21 起有 P-256 密钥的密钥服务改签把 P-256 公钥也写上的 `keystore.ProvisionMsgV1`（`phone-factory-test --provision` 2026-12-19 起也要 P-256 链上的那份认证）：用那以后构建的镜像，同一次领证书也就查了 6T 的密钥服务在三条链上都签 v1；2026-12-19 到 2026-12-21 之间构建的镜像领不了（申请里有 P-256 公钥，认证里没有）。

- 准备：和 [47](47-6t-checklist-part1.md) §14.24 一样（合并这一项以后构建、刷好的整机镜像，连着 USB 控制台），手机没领过证书（[47](47-6t-checklist-part1.md) §14.24 第 1 步）。最好和 [47](47-6t-checklist-part1.md) §14.24 一起做：它的第 5 步领证书就是这里的第 2 步，不用多领一次。
- 跑：
  1. 照 [47](47-6t-checklist-part1.md) §14.24 第 3 步进工厂模式。
  2. 领证书，存下输出：

     ```
     ssh root@172.16.42.1 'phone-factory-test --unit unix:/run/phone/factory.sock --provision /tmp/test-ca; echo exit=$?' > ~/fajita-provision-sm2.txt 2>&1
     ```

  3. 手机关机以后普通开机，看证书：`ssh root@172.16.42.1 'ls -l /var/lib/phone/factory/; grep -c "^sm2:" /var/lib/phone/factory/root.pub'`。
- 应该：第 2 步打出 `provisioned PH-… under root …` 和 `exit=0`，手机写着已拿到证书、10 秒后关机；第 3 步有 `device.cert` 和 `device-sm2.cert`（2026-12-19 以后的镜像还有 `device-p256.cert`），`grep -c` 是 `1`。第 2 步要是 `exit=2`，输出里写着原因，比如 `this device has no SM2 certificate`（密钥服务没有开发用的 SM2 证书）、`the attestation is on the ed25519 chain, not the sm2 one`（测试程序不认 `alg`：镜像比这一项旧）、`a certificate request's device ID is not its Ed25519 key's`（密钥服务给的设备号不是它的公钥的）：原样记下来。
- 记到：本节（日期、镜像、第 2、3 步的输出）；[22](22-developer-api.md) §11 这一句后面写上真机的结果；中文和英文一起改。
- 不要：拿产品的 CA 领证书；删 `/var/lib/phone/factory/`（要再试，照 [47](47-6t-checklist-part1.md) §14.24 第 5 步把它挪走）。

### 14.102 紧急号码在别的通话旁边照样拨出：已有两路、还在接通时（同安卓，机主 2026-12-13；单元测试 ✓、模拟的 ModemManager ✓、开发机自测 ✓；**未上真机**）

[04](04-ui-language-telephonyd.md)「方法」一行的 `dial` 和 ModemManager 一节的「通话」、[19](19-core-apps.md) §5.4：拨紧急号码时 telephonyd 先拒接在响的来电、挂断还在接通的那一路、已有两路时挂断保持着的那一路，再保持剩下接通的那一路、拨出紧急号码（同安卓的 `makeRoomForOutgoingEmergencyCall`）；ModemManager 上等要挂的几路都结束了才 `CreateCall`。电话应用在已有两路、还在接通时照样打开「新通话」页，写着只能拨打紧急号码。要看的：真的基带上挂断、保持、拨出按这个顺序走，紧急呼叫拨得出去；页面和提示在真机上也这样。

紧急号码在手机上不拨（[47](47-6t-checklist-part1.md) §14.1）：会接到真的急救、报警中心。拨号的两步（第 3、4 步）只用运营商（或者 6T 连着的测试网络、综测仪）明确说可以拿来试紧急呼叫、telephonyd 又当它是紧急号码的测试号码，下面叫 T；没有这样的号码就只做不拨号的第 1、2 步，第 3、4 步记「没试：没有测试号码」。

- 准备：合并这一项以后构建的整机镜像（[47](47-6t-checklist-part1.md) §14.1）；能用的卡；第二、三部手机当对方（B、C）；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）。另开一个 SSH：`journalctl -f -u ModemManager -u phone-telephonyd`。有 T 的话：`cat /run/phone/telephony/emergency-numbers` 里要有 T（没有就是 telephonyd 不当它是紧急号码，第 3、4 步不做）。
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

- 准备：这棵树合并这项以后构建的 6T 用户镜像（`make product PRODUCT_DEV=1 SKU=oneplus-fajita-t9 KASFILE=yocto/kas/phone-fajita.yml`，工程版：用这个构建目录自己的钥匙，[39](39-oneplus-6t.md) §4；编完 `productcheck.py` 过了），照 [39](39-oneplus-6t.md) §6 刷；用户镜像没有 USB 控制台，下面都在电脑上做。手机连上 Wi-Fi，记下它在 Wi-Fi 上的地址 `W`（路由器的设备列表里）；电脑连同一个 Wi-Fi，有 OpenSSH、`nc`（netcat）和同一个提交的 `kario`（`make install-kario`）。用一把新的密钥，好看到头一回：`export KARIO_DEVICE_KEY=$HOME/round019-devkey`。刷过以后手机的主机密钥换了：`ssh-keygen -R 10.71.0.1`；下面 ssh 头一回问要不要接受主机密钥，答 `yes`。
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

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16）；设置里的粗体文字、大字号都关着；图片里至少有一段短视频，音乐里至少有一首歌，通讯录里至少有一个分组（卡包里有门禁卡的话也看它）。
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

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16）；音乐库里至少一首歌（没有就用演示曲目）；第二部手机能打过来；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）；聊天示例已经允许用麦克风（第一次录音时问）。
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

- 准备：合并这一项以后构建的整机镜像（[47](47-6t-checklist-part1.md) §14.1）；能用的卡；第二部手机当对方（B，安卓或苹果手机，看得到收到的原文）；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）。`mmcli -m any` 是 `registered`。`ls -l /usr/lib/gconv/UTF-16.so /usr/lib/gconv/gconv-modules`：两个都要在，有一个不在就不用往下做，交上这一行。另开一个 SSH：`journalctl -f -u ModemManager -u phone-telephonyd`。
- 跑（6T 上打开短信应用，给 B 写新短信；每条发完回到同一个会话写下一条）：
  1. `mmcli -G DEBUG`（让 ModemManager 打 DEBUG 日志，第 6 步改回去），`date` 记下时刻。
  2. 用键盘打 `你好`，发送。
  3. 用键盘打中英混排的 `晚上7点 KTV, ok?`，发送。
  4. 100 个汉字：焦点在输入框里时，在 SSH 上 `phone-dev type "$(for i in 1 2 3 4 5 6 7 8 9 10; do printf '一二三四五六七八九十'; done)"`（`一二三四五六七八九十` 连着十遍；打不进去就用键盘打，字数对就行），看输入框下面的计数，发送。
  5. 带表情的：在 SSH 上 `phone-dev type "好的$(printf '\360\237\221\215')"`（`好的` 后面一个 👍，U+1F44D），发送。
  6. 第 2 到 5 步每发一条，紧接着 `mmcli -m any --messaging-list-sms`，对最新的那条 `mmcli -s <编号>`（送达报告来了 telephonyd 就把它从基带删掉，删了就记「已删」）。四条发完 `mmcli -G MSG`。
  7. 关掉 IMS 再做一遍第 1 到 6 步：`systemctl stop 81voltd`，等到 `/usr/libexec/phone-telephonyd/ims-status` 不再说 `registered`（最多一分钟）；做完 `systemctl start 81voltd`，一分钟内 IMS 又注册上（[47](47-6t-checklist-part1.md) §14.21）。
  8. 收集：`cat /var/lib/phone/smsd/log`（smsd 的存储日志：发的每条一行 `add`，状态每变一次一行 `state`）；`journalctl -b -u phone-telephonyd --no-pager | grep -i sms`；`journalctl -b -u ModemManager --no-pager | grep -i -e 'user data length' -e 'using UCS2' -e 'using GSM7' -e 'adding UDH' -e "couldn't send" -e 'Failed to convert'`；第 6 步每条的 `mmcli -s`；B 上这八条的截图。
- 应该：
  - 6T 上每条先「发送中…」再「已发出 · 时间」；第 4 步发送前计数是「还可输入 34 字 · 2 条」，第 5 步是「还可输入 66 字 · 1 条」。
  - B 上收到四条，和发的一字不差：`你好`；`晚上7点 KTV, ok?`；第 4 步是**一条**，十遍 `一二三四五六七八九十`，第七遍也完整（第 67、68 个字是第七遍的「七」「八」，两段在这里分开）；第 5 步是 `好的` 和 👍。没有一条是空的、乱码、多出或少了字，第 4 步不是两条。
  - ModemManager 的日志：第 2、3、5 步各一行 `using UCS2 encoding` 和 `user data length is N octets (without UDH)`，N 依次是 4、26、8（以前的镜像上是 0）；第 4 步两段，`adding UDH header in PDU... (reference: R, max: 2, sequence: 1)` 和 `sequence: 2`，两段的 R 一样，`user data length is 140 octets (with UDH)` 和 `72 octets (with UDH)`；没有 `Failed to convert`。`mmcli -s` 的 `state` 是 `sent`（或者已删）。
  - 关着 IMS（第 7 步）也是这样。
  - telephonyd 的日志里没有 `not sent`。有的话那条就是发送失败的（应用标「未发出」），原因在那一行和 ModemManager 的 `couldn't send SMS; RP cause …; TP cause …` 里（`感觉` 那样的失败）；照样交上来。
- 记到：本节（日期、镜像、开着和关着 IMS 各四条在 B 上的样子和截图、ModemManager 和 telephonyd 的那几行、失败的那条的原因）；[04](04-ui-language-telephonyd.md) ModemManager 一节「短信」末尾的「**未上真机**」换成结果；中文和英文一起改。B 上有空的、乱码的或者分成两条的：交上第 8 步收集的全部。
- 不要：贴号码（smsd 的日志和 `mmcli -s` 里的号码换成 `<number>`，像报告 018 那样）；发给 B 以外的号码；做完开着 DEBUG（`mmcli -G MSG`）。

### 14.110 对方听不见：通话的上行（报告 018 §4.3；2026-12-14，第 019 轮；单元测试 ✓；报告 019 §4.2 ✗：audiod 打不开 UCM 给的 `_ucm0001.hw:O6T,1`，改法和下一轮的步骤在 §14.143）

报告 018：6T 接通来电（VoLTE、听筒），6T 听得到对方，对方（一台小米）什么也听不到。原因（读镜像内核、q6voiced 和 UCM 配置推出来的，**未在真机上核对**，[20](20-audio.md) §10「上行」）：6T 的编解码芯片 WCD934x 只在一路 PCM 流开始时才把它的 SLIMbus 口接上；下行有 audiod 的混音器整个通话一直往听筒的 PCM 放，上行谁也不从声卡录，麦克风那头的口从没接上，q6voiced 只把语音 PCM 准备好、不启动它。现在 audiod 在蜂窝通话里从配置给麦克风写的 PCM（`plughw:O6T,1`）录音、录到的扔掉，让这一路流跑起来；通话开始、结束时各写一行日志：换到的设置、录音的 PCM、上行那一串控件的值。要看的：对方听得见，听筒上、免提上都是；还听不见时，这一轮的日志说出断在哪。

- 准备：合入这一项以后重新构建的整机镜像装在 6T 上，插着能打电话的 SIM 卡，连着 USB 控制台（[39](39-oneplus-6t.md) §7）；另一部手机（018 那台小米就行）；安静的屋子，两个人一人一部（一个人的话把两部隔开放，戴上另一部的耳机）。
- 跑：
  1. 记下时间：`date '+%F %T'`。`journalctl -u phone-audiod -b | grep -e 'call microphone' -e 'call volume'`。
  2. 用另一部手机打 6T，在 6T 上接听。接通以后在 6T 的控制台存一份（`awk` 那行把每个控件折成一行，同 [47](47-6t-checklist-part1.md) §14.27）：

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

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），不接蓝牙键盘；连着 Wi-Fi，`bing.com` 打得开（[47](47-6t-checklist-part1.md) §14.29）；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）。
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

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），不接蓝牙键盘；连着 Wi-Fi；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）；手机上 `curl -s http://127.0.0.1:8791/web-test/form/ | grep -c 'type="email"'` 打出 1（打出 0 的镜像还没有新的测试页：第 4–7 步跳过）。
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

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16）；设置里的大字号、粗体文字都关着；能拍近照的另一部手机；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）。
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

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），不接蓝牙键盘；连着 Wi-Fi，`bing.com` 打得开（[47](47-6t-checklist-part1.md) §14.29）；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）；手机上 `curl -s http://127.0.0.1:8791/web-test/scroll/ | grep -c 'Box line 40'` 打出 1（打出 0 的镜像还没有滚动的测试页：第 5 步换成 `http://127.0.0.1:8791/web-test/form/`，框的那几句跳过）。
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

[17](17-app-sandbox.md) §5.6「系统服务卡住：systemd 的看门狗」「telephonyd 的看门狗」：以前只有 Shell 有看门狗（[47](47-6t-checklist-part1.md) §14.10「Shell 的看门狗」），别的服务卡住（死锁、一次进了 TEE 不回来的调用）就一直卡着，进程和套接字都在、没人回答，直到手机重启。现在九个常驻服务的单元写 `WatchdogSec=60s`、`TimeoutAbortSec=10s`：`phone-audiod`、`phone-displayd`、`phone-imed`（输入法）、`phone-keystored`、`phone-mediad`、`phone-nfcd`、`phone-pushd`、`phone-smsd`（Go 的 `sdwatch`）和 `phone-telephonyd`（它的事件循环）。每个服务只在它的请求或循环走过的地方喂，每 15 秒一次；卡满一分钟，systemd 发 SIGABRT（Go 的服务把每个 goroutine 的调用栈写进 journal），10 秒还没结束就 SIGKILL，1 秒后拉起。QEMU 上（2026-12-14，[13](13-prototype.md) 的「系统服务的看门狗（设备）」「系统服务卡住（设备）」）查过七个：displayd、nfcd、pushd、smsd 开机就起，keystored、mediad、输入法靠套接字起，跑满一分钟照常喂；故意停住的 smsd 在最后一次喂过 1 分 0 秒后被结束，journal 里有 20 个 goroutine 的调用栈，失败一秒后拉起。audiod 在自测开机里被单元的条件关着，telephonyd 的看门狗是那几次运行之后才合并的：这两个在 systemd 下喂不喂，只有单元测试管。要看的：真的 6T 上（真的声卡、基带、闪存，熄屏挂起再唤醒）九个服务平时从不被看门狗结束；故意卡住的 smsd 一分钟后被结束、拉起，用户只看到短信晚到一会儿。充电模式、工厂模式的两个单元（`phone-charger`、`phone-factory`）也有看门狗，这里不看。

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16）；插着能收发短信的卡；另一部手机（B）；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）。开机以后照平时用十几分钟，让按需起的服务都起来过：打一个电话，发一条短信，放一首歌，拍一张照片，在通讯录的搜索框里用拼音打几个字；中间拔掉 USB、熄屏放 5 分钟（插着 USB 时 `phone-bringup-awake` 不让它睡），再按电源键点亮、插回 USB。这个镜像上还收不到短信的话（§14.66），第 3、4 步里 B 发的那条跳过，其余照做。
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

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16）；电脑经 USB 往「视频」里拷一段带声音、至少一分钟长的视频（[27](27-usb-typec.md) §3.1；有人说话或有节拍的最好，看得出声音和画面对不对得上）；扬声器开着，媒体音量听得清；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）。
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

[24](24-sku-framework.md) §8.10.4 相机一行：phone-camerad 的 libcamera 代码原样搬进了 `camerad/src/libcamera.cpp`，放在一个后端接口后面；旁边多了一个走厂商相机 provider 的 `hal` 后端，只有板子写了 `camera = "hal"` 才用。6T 的板子文件没写，镜像也不编进 `hal` 后端（菜谱的 `PACKAGECONFIG` 默认没有 `hal`），所以 6T 上应该和 [47](47-6t-checklist-part1.md) §14.35 一模一样。开发机上测了新的接口、搬过去的代码能编译、mediad 的命令行；要看的：6T 上取景、拍照、扫码、前置都没变。

- 准备：装着合并这一项以后构建的、带 kario-bsp 相机部分的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16、§14.35）；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）。
- 跑：
  1. 记下时间和镜像：`date '+%F %T'; head -n 1 /usr/share/phone/source.txt`。
  2. 板子选的后端：`grep -c '"camera"' /usr/share/phone/sku.json`。
  3. `systemctl restart phone-mediad`，然后 `journalctl -u phone-mediad -b | grep camera`。
  4. 照 [47](47-6t-checklist-part1.md) §14.35 第 4 到 6 步做：取景、对焦、拍照、扫码、视频通话的前置画面。取景框开着时：`tr '\0' ' ' < /proc/$(pgrep -f phone-camerad | head -n 1)/cmdline; echo`。
  5. 没编进的后端：`/usr/lib/phone/bin/phone-camerad --backend hal --list; echo "exit $?"`，再 `/usr/lib/phone/bin/phone-camerad --list`。
- 应该：第 2 步打出 `0`（6T 用默认的 libcamera）。第 3 步和 [47](47-6t-checklist-part1.md) §14.35「应该」第 3 条一样，三行 `camera: front imx371 (...)`、`camera: back imx519 (...)`、`camera: back imx376 (...)`，名字前面没有 `hal:`。第 4 步和 [47](47-6t-checklist-part1.md) §14.35「应该」第 4 到 6 条一样（画面朝上、颜色、对焦、照片 1200×1600、读出二维码、前置是 imx371）；命令行里有 `--camera`、`--size 1200x1600`、`--fps 15`，没有 `--backend`。第 5 步第一条什么也不列、打出 `exit 0`；第二条列出三个摄像头，和第 3 步的一样。
- 记到：本节（日期、镜像、和上面不一样的地方）；[24](24-sku-framework.md) §8.10.4 相机一行后面写上 6T 照旧没有；中文和英文一起改。哪一步和 [47](47-6t-checklist-part1.md) §14.35 不一样：交上 `journalctl -u phone-mediad -b --no-pager > /tmp/camerad-split.txt` 和第 5 步的输出，照 [47](47-6t-checklist-part1.md) §14.35「记到」分清是哪一段。
- 不要：在 6T 上改板子文件试 `hal` 后端（6T 没有厂商的相机 provider，也没编进它）；mediad 开着摄像头时跑 `cam`。

### 14.119 系统服务换成各自的用户以后的 6T：各自以谁运行，基带、声卡、屏幕还认不认它们（2026-12-15，第 019 轮；QEMU ✓；**未上真机**）

[17](17-app-sandbox.md) §5.8：2026-12-15 起六个常驻服务不再以 root 运行：phone-smsd（用户 9800）、phone-imed（9801）、phone-telephonyd（9802，只留 `CAP_KILL`，给 ModemManager 发信号用）、phone-nfcd（9803；6T 上 2026-12-23 以前有板子的附加配置给的 `CAP_NET_ADMIN`，之后一项能力也没有，内核 NFC 子系统的命令由 phone-nfcnetlink（9823，只有 `CAP_NET_ADMIN`）替它发，[47](47-6t-checklist-part1.md) §14.34）、phone-audiod（9804，在 `audio` 和 phone-telephonyd 两个组里）、phone-displayd（9805，在 `video` 组里）；audiod 和 displayd 的边界集是空的，设备策略只让它们碰声卡和 DRM 卡的节点；ModemManager 只接受 root 和 phone-telephonyd 的方法调用（它的 D-Bus 策略）；libqmi 的 qmi-proxy 除了 root 也给 phone-telephonyd 服务；telephonyd 的套接字和紧急号码搬进了 `/run/phone/telephony/`，`/run/phone/telephonyd.sock` 留一个链接。写这一项时 keystored、mediad、pushd 还是 root（它们的步骤在后面，§5.8 的表）。这些在 QEMU 上都过了（servicepaths 测试，自测的电话、声音、显示、NFC 用例），可 QEMU 没有基带，也没有真的声卡和屏幕；6T 上一样都没跑过。那里少了哪个权限，表现是服务起不来、反复重启，或者悄悄地没有 IMS 注册、通话没声音、刷新率读不出来，本轮的通话、短信、视频各项就会把它当成自己的失败报上来：所以这一项放在最前面，刷完机马上做。

- 准备：装着本轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），插着 SIM；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）；10 分钟。第 1 步之前在设置 › 声音里放一下铃声（audiod 按需才起），在联系人的搜索框里打一个字（输入法也是）。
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
     journalctl -b -u phone-telephonyd --no-pager | grep -e 'ModemManager is up' -e 'ModemManager on the bus' -e 'IMS (VoLTE) registration' -e 'emergency numbers' -e 'signalling ModemManager' -e 'does not take SIGUSR1'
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
  - 第 2 步：phone-smsd 的调用被拒（`Call failed:`，带 `Rejected send message` 或 `Access denied`，退出码不是 0）；phone-telephonyd 的什么也不打、`exit 0`。`Environment=` 里有 `MM_EMERGENCY_NUMBERS_FILE=/run/phone/telephony/emergency-numbers`，文件里一行一个号码。telephonyd 的日志有 `ModemManager is up` 或 `to service: ModemManager on the bus at … s`（前一行只在 ModemManager 比 telephonyd 晚起来时才有，ModemManager 先起来时只有后一行，说的是同一件事；报告 019 §4.0）、带着状态的 `IMS (VoLTE) registration: `（不是 `registration unknown`，那是 qmi-proxy 不给它服务）和一行 `emergency numbers`；没有 `signalling ModemManager`，没有 `does not take SIGUSR1`。
  - 第 3 步：还是没有 `signalling ModemManager`、没有 `does not take SIGUSR1`（息屏、亮屏就是给 ModemManager 发 `SIGUSR1`、`SIGUSR2`，只有失败才写日志）；displayd 有一行 `panel kms:…, rates [60], at 60 Hz`，是以 phone-displayd 读出来的（[47](47-6t-checklist-part1.md) §14.2）。
  - 第 4 步：`Operation not permitted`：这个内核上设备策略管用。`No such device or address`：不管用（没有 `CONFIG_CGROUP_BPF`），audiod 和 displayd 的设备策略在 6T 上什么也不做；不算本轮失败，但要记下来。
  - 第 5 步：什么也没有。§14.81 第 7 步照它说的；`srw-------`、root 的，说明镜像里的 kario-bsp 比 pin-21a0a4f（2026-12-16）旧：telephonyd 打不开 SIM 的逻辑通道了，§14.81 只因为这个就会失败（通话、短信、紧急呼叫不走那个套接字）。
- 不对时：服务起不来或反复重启：交上 `systemctl cat phone-<服务>.service` 和 `journalctl -b -u phone-<服务> --no-pager > /tmp/<服务>.txt`。ModemManager 拒了 phone-telephonyd：交上 `ls /etc/dbus-1/system.d/ /usr/share/dbus-1/system.d/` 和 `/usr/share/dbus-1/system.d/org.freedesktop.ModemManager1.conf`。通话、短信或 IMS 注册因为 telephonyd 的用户不行时（第 2 步或第 5 步看得出来），本轮的通话、短信各项照样能做，让 telephonyd 以 root 运行到下次开机：`mkdir -p /run/systemd/system/phone-telephonyd.service.d && printf '[Service]\nUser=\nGroup=phone-telephonyd\n' > /run/systemd/system/phone-telephonyd.service.d/root.conf && systemctl daemon-reload && systemctl restart phone-telephonyd`（组留着，smsd、nfcd、audiod 才连得上它的套接字）；audiod 一样，换成 `phone-audiod` 和 `printf '[Service]\nUser=\n'`；在那些项的记录里写上是这样做的。
- 记到：本节（日期、镜像、`/tmp/svc-users.txt`、第 2 到 5 步打出的）；[17](17-app-sandbox.md) §5.8 最后一条（「一加 6T 和三台 QCM6490 手机……上**未上真机**」）里 6T 的部分：各自以谁运行、ModemManager 的策略、qmi-proxy、信号、displayd 读模式；第 4 步的答案写进 §5.8 的「还没做的」（6T 的内核有没有 `CONFIG_CGROUP_BPF`）；中文和英文一起改。
- 不要：以别的用户调 ModemManager 除了 `Ping` 以外的方法；拨紧急号码来试 telephonyd（[47](47-6t-checklist-part1.md) §14.1）；「不对时」的附加配置还在时记本节的结果却不写明。

### 14.120 发布的用户镜像，像第一次用的人那样：只照发布说明校验、刷机、设置，再用一个小时（2026-12-16，第 019 轮；**未上真机**）

2026-12-28 的发布讲的是用户镜像（`make product PRODUCT_DEV=1`，[39](39-oneplus-6t.md) §7；发布不放镜像，用的人照发布说明自己构建，机主 2026-12-19 定的 B），不是以前每一轮刷的开发镜像：没有 USB 控制台，不能以 root SSH，屏幕上没有内核消息，root 锁住，只有开发者账号 `dev`（§14.103）；应用商店、推送、账号是手机上模拟的那一套（没有 `PHONE_SERVICES`，[11](11-platform-architecture.md) §15；2026-12-16 起 `make product` 不把它当发布版放过，`ota-keys.sh` 生成的内核模块钥也不放过，所以这个镜像只能编成工程版 `make product PRODUCT_DEV=1` 才过，除非机主给上产品的服务器和模块钥，[27](27-usb-typec.md) §4.2；聊天示例的服务器也不在里面了）；不能在线更新（userdata 布局没有 A/B 两套，设置 › 系统更新会这么说），新的版本还是像这一版这样刷，而刷机会清掉 userdata，手机上的一切跟着没了。还没有哪一轮刷过用户镜像；没有 USB 控制台以后才有的手机自己的 USB 共享（[27](27-usb-typec.md) §3）在 6T 上也从没跑过。要看的：只拿着发布说明的人能不能从构建走到用得上的手机，发布说明里有没有手机做不到的话。

- 准备：做完本轮开发镜像各项的 6T，结果已经取回（`$W collect`：刷用户镜像会清掉日志和手机上的一切）；`fajita-flash.sh` 要查的备份已经在（[39](39-oneplus-6t.md) §3.5）。照发布说明构建的用户镜像，放在一个目录里（发布不放镜像，这个目录只经 `gaps/` 给测试的人）：`boot-oneplus-fajita.img` 和 `phone-image-oneplus-fajita.rootfs.ext4.sparse`，由 `make product PRODUCT_DEV=1 VERSION=<版本> SKU=oneplus-fajita-t9 KASFILE=yocto/kas/phone-fajita.yml SRC=git GIT=github REV=<本轮开发镜像的那个提交>` 在一个新的构建目录里、用它自己的 `make ota-keys` 生成的钥匙（决不用试用密钥）构建，`productcheck.py` 通过（an engineering build）；这两个文件的 `SHA256SUMS` 和发布说明的草稿。检出到那个提交的 kario（`yocto/fajita-flash.sh` 要 Python 3.11 或更新、`fastboot`）。SIM、家里的 Wi-Fi、B（§14.110）；不接蓝牙键盘（只用手机自己的按键和屏幕，像没有键盘的用户）；秒表；90 分钟。
- 跑：
  1. 电脑上，只照发布说明说的：校验文件，看一遍演练，刷机；计时：

     ```
     cd <the release directory> && sha256sum -c SHA256SUMS
     cd <kario at that commit> && yocto/fajita-flash.sh -n -d <the release directory> flash
     yocto/fajita-flash.sh -d <the release directory> flash
     ```
     发布的 `SHA256SUMS` 和它的签名只管许可和源码的文件；镜像是自己构建的，这里只校验这个目录的 `SHA256SUMS`。
  2. 第一次开机，从重启起掐秒表：到设置向导之前屏幕上显示什么，用了多久。
  3. 像新用户那样走一遍设置向导，用中文：每一屏问什么（每屏拍一张），哪里看不懂；它问的地方连上家里的 Wi-Fi；它问的地方设锁屏 PIN。然后从电源菜单重启。
  4. 日常的几件事，每件简单试一下（各有各的项；这里只看用户镜像和本轮开发镜像做得是不是一样）：状态栏的 Wi-Fi 和信号；关掉 Wi-Fi 用移动数据开一个网页，再打开 Wi-Fi；和 B 打一个电话，30 秒，两边都说话；用中文各发一条短信；浏览器：搜一下、点一个链接、在输入框里打一个词；应用商店：装一个免费的示例应用，打开，卸载，再买一个付费的；设置 › 系统更新；设置 › 关于手机。
  5. 插上电脑，在手机上信任它；电脑上用手机通知里给的密码打开 `http://10.71.0.1`，从 `Photos` 下载一张照片、再上传一张进去（[27](27-usb-typec.md) §3）；拔掉线。
  6. 整个做一遍 §14.103（开发者链路），然后经它取一份问题报告：`kario device bugreport -o round019-user.zip`。
  7. 从电源菜单关机，计时；开机，计时到锁屏。
  8. 夜里的待机（[47](47-6t-checklist-part1.md) §14.19）要在开发镜像上跑时，把本轮的开发镜像刷回去（[39](39-oneplus-6t.md) §6）。
- 应该：
  - 第 1 步：`sha256sum -c` 每个文件都说 `OK`。演练里是擦掉 `dtbo_a`、`dtbo_b`，把 `boot-oneplus-fajita.img` 写进 `boot_a`、`boot_b`，把稀疏镜像写进 `userdata`，设好当前槽，别的不碰（[39](39-oneplus-6t.md) §6）；刷机照这样做完并重启手机（报告 011：656 MiB 分 11 块，30.6 秒）。
  - 第 2 步：屏幕上没有内核消息，没有登录提示（`PHONE_BOOT_LOG = "0"`）；第一次开机要把文件系统撑满整个 userdata，可能比开发镜像慢（报告 018：大约 26 秒到待机界面）；记下显示了什么、多久，黑屏超过一分钟也记。
  - 第 3 步：每一屏都是中文；走完是待机界面；重启以后是锁屏（设了 PIN）或待机界面，不再是向导（开发镜像上报告 017、017b 看到过）。
  - 第 4 步：和本轮开发镜像上一样（各项的结果），不比它差。应用商店从手机上模拟的商店装，买付费的会说是模拟的；系统更新显示「当前版本」和「这台设备不能在线更新：没有 A/B 两套系统分区。」，没有可检查的。
  - 第 5 步：手机问信不信任这台电脑；信任以后通知里有地址和 8 位密码；用它打开网页，下载、上传都行，上传的照片在图片里；拔掉以后手机说停止共享了（[27](27-usb-typec.md) §3 的表）。
  - 第 6 步：照 §14.103 说的；zip 在。
  - 第 7 步：几秒内关掉（写下几秒），再开机到锁屏。
- 不对时：这个镜像上没有 root 的 shell，能交的是屏幕的照片、电脑上的输出和第 6 步的问题报告（开发者链路通的话）；第 6 步之前出的问题只有照片，马上写下来（刷回开发镜像会清掉这个镜像的日志）。
- 记到：本节（日期、候选版的提交、每一步的时间和结果、向导的每一屏、系统更新的那句话、第一次用的人看不懂的地方）；发布说明的草稿（哪些行、哪些不行：当天协调人的清单）；[39](39-oneplus-6t.md) §7 用户镜像那一段和 [27](27-usb-typec.md) §3 共享的**未上真机**；中文和英文一起改。
- 不要：发布或转给别人这个镜像（B：发布不放镜像，[39](39-oneplus-6t.md) §10）；为这一项刷试用镜像或带试用密钥的镜像；用真实账号的密码登录（账号是模拟的）；照片和记录里出现号码、IMEI、序列号。

### 14.121 关机、重启不再留下应用的崩溃记录（2026-12-15，第 019 轮；单元测试 ✓；**未上真机**）

[17](17-app-sandbox.md) §5.2「崩溃记录」：第 018 轮的报告里短信、设置各有两条 `exit status 2` 的崩溃记录，都和 journal 里 systemd 那一行 `Stopping phone app com.phone.<应用>...` 在同一秒：关机、重启时 systemd 同时停应用的作用域和 Shell，Go 应用先收到 SIGTERM，它在自己的 pid 命名空间里是 1 号进程，Go 的运行时以退出码 2 退出，Shell 还不知道在关机，就记成了崩溃。现在作用域排在 Shell 的服务之前（`Before=phone-display.service`，停下时 Shell 先停、自己结束应用），Go SDK 的 `Run` 接住 SIGTERM、应用以 0 退出，Shell 也不把 SIGTERM、SIGINT、SIGHUP 结束的记成崩溃。开发机上的单元测试模拟了信号、pid 命名空间和作用域的属性；要看的：6T 上连着重启三次，「设置 › 应用崩溃记录」和问题报告里都不多出新的一条，关机时 Shell 先停、应用的作用域后停。

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16）；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）。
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

- 准备：装着本轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），解锁着、在待机界面，不在通话中，系统更新没在装，没在往 USB 拷文件，十分钟内没有闹钟；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机），整项在同一个登录里做（第 1 步记下的变量后面要用）；`ls /run/systemd/system/phone-display.service.d/` 什么也没有（有 [47](47-6t-checklist-part1.md) §14.1 的追踪这类附加配置就先删掉，`systemctl daemon-reload`，`systemctl restart phone-display`）；B（§14.110）在旁边的话第 3 步给 6T 打个电话，没有就跳过；10 分钟。在 6T 上只用下面几种办法重启：
  - 渲染器：`kill -SEGV $(pidof renderer)`。`pidof` 给出两个号（渲染器和它分出来的输入进程），一起杀。Shell 一两秒内起一个新的、把整个画面再发一遍，应用不受影响。一分钟里最多杀两次：从第三次起，每次再起之前先等 2 秒。每杀一次留下一份渲染器的问题报告，是这一项造成的。
  - 渲染器起不来：把 `/bin/false` 绑定挂载到渲染器的文件上（第 3 步），`umount` 就恢复，手机重启也会去掉。不要留过 5 分钟。
  - 留着应用重启 Shell（崩溃那条路）：`kill -ABRT $(systemctl show -p MainPID --value phone-display)`，只发给 Shell 的主进程。Go 的运行时把调用栈写进 journal、以 2 退出，systemd 1 秒后再起它，新 Shell 从 fd 存储接管应用。留下一份 Shell 的问题报告（`SIGABRT: abort`），也是这一项造成的。
  - 干净地重启 Shell：`systemctl restart phone-display`。它先结束所有应用（没存的会丢），是用来恢复的，不用来试这一项。之后屏幕黑着、journal 里有 `Permission denied`：照 [47](47-6t-checklist-part1.md) §14.1，`systemctl kill --kill-whom=all --signal=SIGKILL phone-display; systemctl reset-failed phone-display; systemctl start phone-display`。还不行就 `systemctl reboot`。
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

- 准备：装着本轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），解锁着、在待机界面，不在通话中，系统更新没在装，没在往 USB 拷文件；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）；秒表（另一台手机上的就行）；10 分钟（两次重启）。锁屏 PIN 码有没有都行。这一项不重启 Shell 和渲染器；中途画面卡住时照 §14.122「准备」里的办法。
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

- 准备：装着本轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），连着能上网的 Wi-Fi；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）；10 分钟。地址在屏幕键盘上打，带上 `http://`（§14.115 那样）。这一项不重启 Shell 和渲染器；浏览器卡住时照 §14.122「准备」里的办法。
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

- 准备：装着本轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），语言是简体中文；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）；拍屏幕用的另一台手机；10 分钟。最好在 [47](47-6t-checklist-part1.md) §14.19 待机一夜以后的早上、插上充电器以前做，那样「今天」里有一夜的休眠；别的时候也行。这一项不重启 Shell 和渲染器；画面卡住时照 §14.122「准备」里的办法重启渲染器。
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

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），不接蓝牙键盘；连着 Wi-Fi，`bing.com` 打得开（[47](47-6t-checklist-part1.md) §14.29）；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）；手机上 `curl -s http://127.0.0.1:8791/web-test/viewport/ | grep -c 'Kario viewport'` 打出 1（打出 0 的镜像还没有这个测试页：第 2 步跳过）；15 分钟。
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

- 准备：装着本轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），镜像是这一改合进去以后构建的：手机上 `curl -s http://127.0.0.1:8791/web-test/smooth/ | grep -c 'href=feed'` 打出 1（打出 0：镜像更早，它的 phone-webview 也不写帧的行，这一项跑不了）。配好的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.7）和触摸屏；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机），整项在一次登录里做（后面的步骤用第 1 步的 `n`、`s`、`mark`）；`ls /run/systemd/system/phone-display.service.d/` 是空的（§14.122「准备」）；哪个应用里都没开着别的网页，做的时候也不开（它的地址会进交上去的日志）；45 分钟。第 4、7 步正常重启 Shell，所有应用都会结束：哪里都别留着没存的东西。重启后屏幕一直黑着：照 §14.122「准备」（`systemctl kill --kill-whom=all …`）。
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
  4. 让 Shell 的网页进程用 GPU（[47](47-6t-checklist-part1.md) §14.1 的 drop-in，重启手机就没了）：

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
- 不对时：第 5 步里页面变黑或变白、一直那样，或者页面的位置写着「这个网页崩溃了：正在重新加载…」「这个网页多次崩溃：已停止重新加载。」：拍下屏幕，记下哪一页和那句话（状态里的错误），做第 6 步，再 `grep -e 'the web process ended' -e 'not reloaded' -e EGL -e MESA -e ZINK -e drm /tmp/smooth-gpu.log` 和 `journalctl -k -b --no-pager | grep -i -e msm -e adreno -e a6xx -e 'gpu fault' -e hangcheck | tail -30`，接着做第 7 步（写下 GPU 那一半从哪一页起没做）。`/tmp/smooth-gpu-shell.log` 里有 `its web process ended; in place of the page: … (memory peak …; kernel: …)`：把那一行整个交上（括号里怎么读见 [47](47-6t-checklist-part1.md) §14.29）。第 6 步 Shell 的那一行没有 `, GPU`：Shell 没给 GPU，要么 `ls /dev/dri/renderD*` 什么都没有，要么变量没到 Shell（`tr '\0' '\n' < /proc/$(systemctl show -p MainPID --value phone-display)/environ | grep WEBVIEW`）。第 1 步的 `renderD128` 不是 `crw-rw-rw-`：网页进程用它自己的用户可能打不开，行里因此写 composed on the CPU；记下来。`composed on: not known (…)`：交上那一行，括号里写着 phone-webview 为什么分不清。页面画得出来、第 3 步的数却是 0：镜像的 phone-webview 早于这一改。第 2 步 2 分钟还画不出来：照 [47](47-6t-checklist-part1.md) §14.29。
- 记到：本节：日期、镜像、第 1 步的 `ls -l /dev/dri/`，一张表，每页、每一半：载入几秒；甩的行的每秒几帧、25 ms 以内的比例、95 分位和最长间隔（五行里最差的）；按键的行等帧的中位和最慢；谁在合成（`composed on …`）；anim 每秒几帧。`smooth-cpu.log`、`smooth-gpu.log`、`smooth-gpu-shell.log` 交给负责人。[14](14-tui-route-and-app-framework.md) §5「CPU 还是 GPU」的「**未验证**」（用 GPU 时网页进程落到软件光栅器）和「真机上量」的「**未上真机**」换成 6T 上看到的；中文和英文一起改。`sku/skus/oneplus-fajita-t9.toml` 写不写 `web_gpu = true`（GPU 那一半 feed 和 search 甩的行到 95% 或以上时）由负责人定，不是这一项的事。
- 不要：做完还留着 `webgpu.conf`，或者带着它用手机；做的时候打开别的网站（交上去的日志里会有它们的地址）；GPU 那一半的行写着 composed on the CPU 时，把第 5 步的数当成 GPU 的记。

### 14.129 挂起被谁拦着：6T 的内核上写一把外来的唤醒锁，看自测和 Shell 点它的名；记下 6T 的唤醒源（2026-12-17；单元测试 ✓；**未上真机**）

[28](28-battery.md) §3「挂起被谁拦着」、[24](24-sku-framework.md) §8.10.4：写回 `wakeup_count` 被拒、读它等过 3 秒时，`hal/pm` 说出持着的唤醒锁（`/sys/power/wake_lock`）和活跃的唤醒源（`/sys/class/wakeup/*`），不是 Kario 拿的唤醒锁标 `(foreign)`，Shell 按它们数、待机报告列一张 `What held suspends up`。单元测试用的是假的 sysfs；自测的「挂起被谁拦着」要内核有用户态唤醒锁（CONFIG_PM_WAKELOCKS），6T 的内核有（bring-up 镜像的 `phone-bringup` 就是一把），QEMU 的 GKI 模拟器也有：GKI 模拟器（android12-5.10）上跑过、过了（2026-12-17，[28](28-battery.md) §3），6T 上还没跑。6T 上不是厂商的 BSP，没有厂商的守护进程拿锁，厂商的唤醒源这一项看不到（**要真的厂商 BSP**）；看得到的是：真的内核点不点得出一把写进去的锁、Shell 的日志怎么写、6T 自己的驱动有哪些唤醒源。

- 准备：装着本轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），镜像是这一改合进去以后构建的；电脑上 `W` 照 [47](47-6t-checklist-part1.md) §14.1 的整机，`ssh root@172.16.42.1`；手机亮着屏，插着 USB；15 分钟。第 3 步要拔线、熄屏几分钟。
- 跑：
  1. USB 控制台里：`cat /sys/power/wake_lock; ls /sys/class/wakeup | wc -l`。bring-up 镜像上 `wake_lock` 里是 `phone-bringup`：`systemctl stop phone-bringup-awake`，再 `cat /sys/power/wake_lock`，要是空的。
  2. 电脑上：`$W --only '^挂起被谁拦着' selftest collect`。
  3. Shell 怎么说一把外来的锁：USB 控制台里 `echo tester_hold > /sys/power/wake_lock; s=$(wc -l < /run/phone/shell.log)`，拔掉 USB 线，按电源键熄屏，等 2 分钟，插上线、亮屏，再进控制台：`tail -n +$((s+1)) /run/phone/shell.log | grep -e 'sleep: awake' -e 'waits on' -e 'aborted'`；然后 `echo tester_hold > /sys/power/wake_unlock; cat /sys/power/wake_lock`。
  4. 6T 的唤醒源（亮着屏、插着线）：`for d in /sys/class/wakeup/wakeup*; do printf '%s %s %s %s\n' "$(cat $d/name)" "$(cat $d/active_count)" "$(cat $d/active_time_ms)" "$(cat $d/prevent_suspend_time_ms 2>/dev/null || echo -)"; done | sort -k2 -n | tail -25`。
  5. 做 [47](47-6t-checklist-part1.md) §14.19 第 2 项的一夜时（不用另外做一夜）：早上的待机报告里有没有 `What held suspends up` 这一节，有的话整节抄下。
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

- 准备：装着本轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），镜像是这一改合进去以后构建的（更早的也能跑，量的是改之前的，见「不对时」）；电脑上本轮的 kario 树和 python3，`ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）进得去；手机亮着屏、插着 USB、电量 50% 以上，摸着不烫（烫的话先放 5 分钟）；25 分钟，其中三遍操作约 10 分钟，手机自己动，不要碰它。第 2 步停掉 `phone-display`，所有应用都会结束：哪里都别留着没存的东西。第 4 步以后屏幕一直黑着：照 [47](47-6t-checklist-part1.md) §14.1（`systemctl kill --kill-whom=all --signal=SIGKILL phone-display; systemctl reset-failed phone-display; systemctl start phone-display`）。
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
         while [ -n "$q" ] && [ "$q" != "$s" ] && [ "$q" -gt 1 ]; do q=$(awk '/^PPid:/ {print $2}' /proc/$q/status 2>/dev/null); done
         [ "$q" = "$s" ] && echo "$p $(tr ' ' _ < $d/comm) $(awk '/^Pss:/ {p=$2} /^Rss:/ {r=$2} END {print p+0, r+0}' $d/smaps_rollup 2>/dev/null)"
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

  5. 平常的数据下（不放数据、不放操作，可以和 [47](47-6t-checklist-part1.md) §14.19 的一天一起做）：开机以后每个应用用手第一次打开一遍，再在手机上 `journalctl -b -u phone-display --no-pager | grep -E ' ready .* after start| first page shown ' > /tmp/apps-asis.txt`，电脑上 `$W mem`（套件的一步，`W` 照 [47](47-6t-checklist-part1.md) §14.1 的整机）记下每个进程的 PSS。
- 应该：
  - 第 3 步每遍打出 `run N: S s`，S 不到 900，没有 `bad number`（报告 019 的四行是那时的写法从 `stat` 的第 4 列取父进程，名字带空格的进程取错了；现在读 `status` 的 `PPid`，名字里的空格写成 `_`）；`/tmp/kp/runN.json` 里是 `"state": "done"`。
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

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16）；设置里的粗体文字、大字号都关着；通讯录里有一个带邮箱的联系人（没有就新建一个，邮箱随便填）；15 分钟。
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

- 准备：装着合并这一项以后构建的镜像的 6T（[47](47-6t-checklist-part1.md) §14.16）；设置里的粗体文字、大字号都关着；10 分钟。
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

- 准备：装着本轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），镜像是这一改合进去以后构建的：手机上 `ls /usr/lib/libLLVM.so.*` 列出一个文件（没有：镜像早于这一改，它的 Mesa 没有 llvmpipe，这一项做不了），`curl -s http://127.0.0.1:8791/web-test/smooth/ | grep -c 'href=feed'` 打出 1。蓝牙键盘配好（[47](47-6t-checklist-part1.md) §14.7），还有触摸屏；电脑上 `ssh root@172.16.42.1`（完整镜像，[47](47-6t-checklist-part1.md) §14.1），整项在一次登录里做（后面的步骤用第 2 步的 `n` 和 `mark`）；哪个应用里都没开别的网页，做的时候也不开；30 分钟。第 2、5 步干净地重启 Shell，所有应用都会结束：别留没存的东西。重启后屏幕一直黑：§14.122 的准备。
- 跑：
  1. 记下时间、镜像、LLVM 和各核的 capacity：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt; ls -l /usr/lib/libLLVM.so.*
     cat /sys/devices/system/cpu/cpu*/cpu_capacity | tr '\n' ' '; echo
     ```

  2. 给 Shell 的网页进程关掉 GPU 路径（[47](47-6t-checklist-part1.md) §14.1 的 drop-in，下次开机就没了），记下日志现在到哪一行：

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
- 不对时：`Mesa's software rasterizer: softpipe, …`：镜像的 Mesa 不带 LLVM（镜像里没有 `yocto/kas/webview.yml` 的这一改）：记下镜像，停下。`… not known (…)`：把这一行发来，括号里是为什么。有 `the web process ended` 的行，或者页面上是「这个网页崩溃了：正在重新加载…」：记下哪一页，把第 4 步的线程数和 `grep -e 'the web process ended' -e 'thread' /tmp/smooth-llvmpipe.log` 发来（llvmpipe 的线程算在网页 uid 的任务里，应用的网页 256 个、浏览器的 768 个，[14](14-tui-route-and-app-framework.md) §5）。2 分钟画不出页面：[47](47-6t-checklist-part1.md) §14.29。
- 记到：本节：日期、镜像、第 1 步的几行、第 4 步写光栅器的那一行和线程数，一张每页的表：载入的秒数；甩动行的每秒帧数、25 ms 以内的比例、95 分位和最慢的间隔（五行里最慢的）；按键行等待的中位数和最慢；anim 的每秒帧数。`smooth-llvmpipe.log` 交给负责人。[14](14-tui-route-and-app-framework.md) §5 里这条退路的「**未上真机**」（「CPU 还是 GPU」和「流畅」）换成 6T 上看到的，中文和英文一起改。只有退路合成时 6T 留不留浏览器，是负责人的决定，不是这一项的。
- 不要：做完还留着 `webcpu.conf`，或者带着它用手机；做的时候开别的网站（发出去的日志里会有它们的地址）。

### 14.134 6T 上网页在 Adreno 630 上合成、帧经 DMA-BUF 交出：流畅的那几页和哔哩哔哩的手机首页，GPU 和 CPU 各量一遍（2026-12-19；QEMU 的 virgl 上 ✓；**未上真机**）

[14](14-tui-route-and-app-framework.md) §5「CPU 还是 GPU」：2026-12-19 起 phone-webview 有了真正在 GPU 上合成的路，WPEBackend-fdo 的 DMA-BUF 池：网页进程用 GLES 在渲染节点上把页面画进 phone-webview 用 GBM 建的缓冲，phone-webview 再把每帧拷进视图的共享内存（[42](42-gpu-rendering.md) §4.9）。6T 的 SKU 写了 `web_gpu = true`，这以后构建的镜像默认就走这条路；起不来时 phone-webview 写一行原因，照旧经共享内存、在 CPU 上合成。它只在 QEMU（virtio-gpu 加 virgl）上跑过，6T 上从没跑过。§14.128 是这一改以前的那一轮；这一改以后构建的镜像做这一项，不做 §14.128。要看的：Adreno 上 GPU 的路起没起来（开头那一行）；画面对不对；流畅的那几页和哔哩哔哩的手机首页上，GPU 那一半甩的行是不是有 95% 的间隔在 25 ms 以内、按键的行等帧是不是在 100 ms 以内；拷贝一帧多久（6T 的大小上每帧从 GPU 的缓冲读 7.8 MB；它决定要不要让渲染器直接拿 DMA-BUF 去合成，[42](42-gpu-rendering.md) §4.9）；网页进程用了多少 GPU 时间；phone-webview、网页进程和渲染器 phone-paint 每帧用多少 CPU。

- 准备：装着本轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），镜像是这一改合进去以后构建的：手机上 `grep -ac 'frames by DMA-BUF' /usr/lib/phone/bin/phone-webview` 打出的数不是 0（是 0：镜像更早，做 §14.128）。配好的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.7）和触摸屏；手机连着 Wi-Fi（哔哩哔哩那一页要联网）；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机），整项在一次登录里做（后面的步骤用第 1 步的 `n`、`mark`、`cpu`）；`ls /run/systemd/system/phone-display.service.d/` 是空的（§14.122「准备」）；哪个应用里都没开着别的网页，做的时候也不开（它的地址会进交上去的日志）；50 分钟。第 4、7 步正常重启 Shell，所有应用都会结束：哪里都别留着没存的东西。重启后屏幕一直黑着：照 §14.122「准备」。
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
  4. 让网页在 CPU 上合成（[47](47-6t-checklist-part1.md) §14.1 的 drop-in，重启手机就没了）：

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
  - `/tmp/gpu2-gpu.log`：甩的行末尾是 `composed on the GPU (frames by DMA-BUF): WPEWebProcess N has /dev/dri/renderD128 open (msm, T ms of GPU time so far)`，T 一行比一行大；视图的第 10、100、1000……帧各有一行 `view N: M frames, X ms a frame to copy, B buffers on the GPU`，B 不超过 3。feed 和 search 甩的行的 W 到 95.0 或以上、按键的行等帧最慢 100 ms，按 [14](14-tui-route-and-app-framework.md) §5 的规则 6T 上的网页就算流畅；哔哩哔哩的行一样读。拷贝 X 在 QEMU 里没有意义（virgl 把每帧从宿主机读回来，456×512 一帧 11–12 ms），这里第一次有真的数。2026-12-21 以后构建的镜像把帧交给渲染器（§14.140）：甩的行是 `nothing copied; composed on the GPU (frames by DMA-BUF), handed over: WPEWebProcess N …`，计数的行是 `M frames, all handed over, B buffers on the GPU`，拷贝挪到了 phone-paint，数在 `gui.log` 里，照 §14.140 读。
  - 第 6 步：开头那一行是 `pages drawn on the CPU (composed by Mesa's software rasterizer)`，甩的行是 `composed on the CPU: no web process has a GPU device open`，还有一行 `phone-webview: Mesa's software rasterizer: llvmpipe …`，数和 §14.133 的 llvmpipe 一样（镜像早于 llvmpipe 那一改时是 `softpipe`，数和 §14.128 的一样，每秒 0.5–2 帧）。
  - 每帧的 CPU：同一页前后两行 `-- cpu:`，每个进程两个数（用户态、内核态，单位 10 ms）的和相减，乘 10 ms，除以这一页按键的行和甩的行的帧数加起来。
- 不对时：
  - 开头那一行没有，有 `phone-webview: no GPU path, frames through shared memory as without the GPU: <原因>`：GPU 的路没起来，两半量的都是 CPU；抄下原因和第 1 步内核的行，第 2 步只做 feed 一页。`Mesa renders on no GPU here` 是 Mesa 在沙箱里没找到 GPU（再抄 `journalctl -k -b --no-pager | grep -i -e landlock -e msm | tail`）；`a test frame read back …` 是 GPU 画了、读回来的不对（`upside down` 是上下颠倒：这条路在 Adreno 上会把页面画倒，所以没用它）。
  - 页面变黑或变白、一直那样，或者页面的位置写着「这个网页崩溃了」：拍下屏幕，记下哪一页，做第 3 步，再 `grep -e 'the web process ended' -e EGL -e MESA -e drm -e 'not read' -e 'buffer on the GPU' /tmp/gpu2-gpu.log` 和 `journalctl -k -b --no-pager | grep -i -e msm -e adreno -e a6xx -e 'gpu fault' -e hangcheck | tail -30`，接着做第 4 步往下。
  - 只在 GPU 那一半颜色不对或者上下颠倒：拍下屏幕；phone-webview 读缓冲的方式和 Adreno 写的不合（[42](42-gpu-rendering.md) §4.9），这也是答案。
  - `a frame not read (N times)`：phone-webview 映射不了 GPU 的缓冲，那几帧没上屏；交上那几行。
- 记到：本节：日期、镜像、第 1 步的输出、两个开头的行，一张表，每页（连哔哩哔哩）、每一半：载入几秒；甩的行的每秒几帧、25 ms 以内的比例、95 分位和最长间隔（五行里最差的）；按键的行等帧的中位和最慢；拷贝每帧几 ms；GPU 时间（这一页前后 T 的差）；phone-webview、网页进程、phone-paint 每帧的 CPU；anim 每秒几帧。[14](14-tui-route-and-app-framework.md) §5「CPU 还是 GPU」和「真机上量」里 6T 的「**未上真机**」换成看到的，[42](42-gpu-rendering.md) §4.9 写上 6T 大小上的拷贝；中文和英文一起改。`gpu2-gpu.log`、`gpu2-cpu.log` 交给负责人。GPU 的路起不来或者不流畅时，6T 留不留 `web_gpu = true` 由负责人定。
- 不要：做完还留着 `webgpu.conf`；做的时候打开别的网站（交上去的日志里有地址）；登录哔哩哔哩；GPU 那一半写着 `no GPU path` 时把它的数当成 GPU 的记。

### 14.135 不带闭源固件的镜像：协处理器的固件从手机自己的分区读，信号、通话、GPU、扬声器、蓝牙都要有（2026-12-19；宿主机测试 ✓，QEMU 上用假的分区 ✓；报告 019 §3.2 上了真机：扬声器 ✗，`tfa98xx.cnt` 在 `vendor` 的 `etc/firmware/`，没链上，改法和下一轮的步骤在 §14.144；cdsp ✗，OxygenOS 11 的 CDSP 固件比设备树给它留的区域大，改法和下一轮的步骤在 §14.147）

[39](39-oneplus-6t.md) §10.1：2026-12-19 起默认的 6T 镜像不装 `firmware-oneplus-sdm845`，initramfs 在 `switch_root` 之前只读挂上这次启动的槽的 `vendor`、`modem`、`bluetooth`，把 OxygenOS 的固件链到 `/run/phone-firmware/lib`，内核先找那里。它只在 QEMU 的假分区上跑过，手机上从没跑过。要看的：设备树要的文件都链上了，蓝牙和功放的也在；基带、ADSP、CDSP、Wi-Fi、GPU、蓝牙、扬声器和带固件包的镜像一样起来；三个分区一个字节没写；分区里到底有哪些文件（[39](39-oneplus-6t.md) §10.1 第 4 条的**未核实**）。

- 准备：装着本轮开发镜像的 6T，镜像是这一改以后用默认的 kas 构建的（没加 `fajita-closedfw.yml`）：手机上 `cat /sys/module/firmware_class/parameters/path` 打出 `/run/phone-firmware/lib`（空的：镜像更早或带着固件包，不做这一项）。两个槽上都是 OxygenOS 11.1.2.2（[39](39-oneplus-6t.md) §3.2）；插着能打电话的 SIM 卡；配好的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.7）；手边一台能打进来的电话；附近有 Wi-Fi；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机），整项在一次登录里做（后面的步骤用第 1 步的 `s`）；30 分钟。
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
     ls /run/phone-firmware/parts/modem$s/image/ /run/phone-firmware/parts/bluetooth$s/image/ /run/phone-firmware/parts/vendor$s/firmware/ /run/phone-firmware/parts/vendor$s/etc/firmware/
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
  - 第 1 步：三行 `firmware: vendor_<槽> (ext4, /dev/…) mounted read-only`、`modem_<槽> (vfat, …)`、`bluetooth_<槽> (vfat, …)`，槽和 `slot` 那一行一样；`firmware: N linked; the kernel looks in /run/phone-firmware/lib first (firmware_class.path)`；没有 `the device tree names what is not there`。`/proc/mounts` 里三个分区都是 `ro,`。`enchilada/` 里有 `a630_zap.mbn`、`mba.mbn`、`modem.mbn`、`adsp.mbn`、`cdsp.mbn`、`wlanmdsp.mbn`、`ipa_fws.mbn`、`venus.mbn`，`qca/` 里有 `crbtfw21.tlv`，顶上有 `tfa98xx.cnt`（OxygenOS 11.1.2.2 上从 `vendor` 的 `etc/firmware/` 链来：`firmware: 1 from vendor_<槽>'s etc/firmware/ into .`，§14.144）。
  - 第 3 步：基带（`4080000.remoteproc`）、adsp 是 `running`，没有 cdsp（设备树里关掉了，§14.147；019c 是 `offline`，`segment outside memory range`）；除了第 5 步说的那一次 zap，没有 `Direct firmware load for … failed`、`error -2`。
  - 第 5 步：`pages drawn on the GPU (composed by the GPU: msm on /dev/dri/renderD128 …)`，没有 `no GPU path`。`a630_zap.mbn failed with error -2` 和 `gpu hw init failed: -2` 最多各一行，时间在 initramfs 的 `firmware:` 那几行以前（msm 绑定时还没链好，GPU 到下一次打开 card 时才起来，[42](42-gpu-rendering.md) §5）；在它们以后还有就不对。
  - 第 4、6、7 步和带固件包的镜像一样都好。
  - 第 8 步：重启前后三个数都一样。
- 不对时：
  - 有 `the device tree names what is not there: <文件>`：抄下它和第 2 步的列表；分区里的名字不一样或在别的目录，板子文件的 `[partitions] firmware` 加一行就行（[39](39-oneplus-6t.md) §10.1），交给负责人。
  - 扬声器没声音、别的都好：`ls -l /run/phone-firmware/lib/tfa98xx.cnt; find /run/phone-firmware/parts/ -iname '*tfa*'`，抄下来，再照 §14.144 的「不对时」。
  - 蓝牙起不来：`dmesg | grep -i -e qca -e bluetooth | tail -n 20; ls -l /run/phone-firmware/lib/qca/ /run/phone-firmware/lib/qca/OnePlus/enchilada/`，抄下来。
  - 第 1 步一行 `firmware:` 也没有，或者起不来：回 `fajita-closedfw.yml` 的镜像（[39](39-oneplus-6t.md) §10.1 第 3 条）先用着，交上串口的日志（[39](39-oneplus-6t.md) §7）或 `/sys/fs/pstore/` 里的。
- 记到：本节：日期、镜像、第 1、2 步的输出（只要文件名，不要文件的内容）、第 3 步的 remoteproc 那几行，第 4–8 步每步 ✓ 或 ✗。[39](39-oneplus-6t.md) §10.1 第 4 条的**未核实**换成看到的（哪个文件在哪个分区，`dsp` 里有什么；`tfa98xx.cnt` 报告 019 看到在 `vendor` 的 `etc/firmware/`），§10.1、[43](43-phone-partitions.md) §1 的两行和 [24](24-sku-framework.md) §8.1 的「**未上真机**」换成看到的；中文和英文一起改。
- 不要：把分区里的文件拷出手机、放进仓库或发给别人（它们是 `CLOSED` 的）；挂分区时去掉 `ro`。

### 14.136 6T 上网页里的视频：H.264、HEVC 由 Venus 解码，AAC 在 CPU 上解；B 站的手机网页、MSE 上的 DASH 和 HLS，再到真的网站（2026-12-19；宿主机测试 ✓；**未上真机**）

[14](14-tui-route-and-app-framework.md) §5「网页里的视频」：带 MP4 网页的镜像（2026-12-19 起默认构建的都是，开发镜像和用户镜像（`make product`）一样：专利格式在每个镜像里都开着（负责人 2026-12-19，[11](11-platform-architecture.md) §18.1），`yocto/kas/product.yml` 不去掉它们，只有接了 `yocto/kas/no-patented-codecs.yml` 构建的没有；第 019 轮的镜像是发布链 r152 的树构建的，12-28 的发布是这棵树改了 019 测出来的问题以后的那一版，都带着）在 SDM845 的 Venus 上经有状态的 V4L2 解网页的 H.264 和 HEVC（GStreamer 的 `v4l2h264dec`、`v4l2h265dec`），AAC-LC 用 FFmpeg 的 `aac` 在 CPU 上解。Shell 把解码器的节点（udev 把它归给 `phone-videodec` 组）交给浏览器的网页进程，`/dev` 里除了 GPU 的渲染节点不给别的。开发机上，下面三页在网页进程的沙箱里用一个软件的替身代替 Venus 放出来了；QEMU 没有解码器，以前三页都说放不了，2026-12-19 晚些时候起（[11](11-platform-architecture.md) §18.1）没有解码器时由 FFmpeg 在 CPU 上解，三页照样放。所以在 6T 上放出来了不等于是 Venus 解的：看第 2 步的描述符和第 4 步的那一行。还没有一帧是 Venus 解的。内核（`linux-sdm845` 7.1）一直编着 `CONFIG_VIDEO_QCOM_VENUS=m`，设备树要的是 `qcom/sdm845/OnePlus/enchilada/venus.mbn`。2026-12-19 起默认的镜像不装 firmware-oneplus-sdm845，根文件系统里没有这个文件：initramfs 把这次启动的槽的分区里 OxygenOS 的 Venus 固件（分段的 `venus.mdt` 加 `venus.b00`…；在 `vendor` 的 `firmware/` 还是 `modem` 的 `image/` 里**未核实**）链到 `/run/phone-firmware/lib/qcom/sdm845/OnePlus/enchilada/`，另链一个 `venus.mbn`，内核先找那里（§14.135，[39](39-oneplus-6t.md) §10.1）。只有接了 `yocto/kas/fajita-closedfw.yml` 的开发镜像还在 `/usr/lib/firmware/` 下装着 sdm845-mainline 那份 `venus.mbn`（898156 字节），它不读分区。驱动用这份固件起不起得来，是第 1 步。

- 准备：装着本轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），镜像是这一改合进去以后构建的：手机上 `ls /usr/lib/gstreamer-1.0/ | grep -c -E '^libgst(isomp4|mpegtsdemux|hls|videoparsersbad|video4linux2|libav)\.so$'` 打出 6，`curl -s http://127.0.0.1:8791/web-test/mp4/ | grep -c 'href='` 打出 3（0 和 0：更早的镜像，不带 MP4 网页；打出 5 和 3 的是接了 `yocto/kas/no-patented-codecs.yml` 构建的，没有 V4L2 插件；这一项在它们上面都跑不了）。用户镜像（`make product`）也带着这些插件，可没有聊天示例的服务器（`127.0.0.1:8791` 的页面没有），也不能以 root 登录：第 1 到 5 步只在开发镜像上做，用户镜像上只能照第 6 步看真的网站。配好的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.7）和触摸屏；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机），第 1 到 5 步在一次登录里做（要用第 1 步的 `s`、`n`）；扬声器音量开到一半上下；没开着别的网页；第 6 步要 Wi-Fi 或者移动数据；30 分钟。「不对时」里的调试那一遍会正常重启 Shell，所有应用都会结束：哪里都别留着没存的东西。
- 跑：
  1. 镜像、Venus 的驱动、它的固件和节点：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt
     lsmod | grep -E '^venus'; cat /sys/module/firmware_class/parameters/path
     ls -l /run/phone-firmware/lib/qcom/sdm845/OnePlus/enchilada/venus.*; ls -lL /run/phone-firmware/lib/qcom/sdm845/OnePlus/enchilada/venus.mbn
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
  - 第 1 步：`venus_core`、`venus_dec`、`venus_enc` 都加载了；`firmware_class.path` 是 `/run/phone-firmware/lib`；`venus.mbn` 是个链接，指到 `/run/phone-firmware/parts/vendor_<槽>/firmware/` 或 `/run/phone-firmware/parts/modem_<槽>/image/` 里的 `venus.mdt`（分区里本来就有 `venus.mbn` 的话指到它），`ls -lL` 列得出它（大小是分区里那个文件的，不和 898156 比），分段的话 `venus.b00` 起的各段也链自同一个目录（`firmware_class.path` 空着的是带固件包的开发镜像，`fajita-closedfw.yml`：它的固件是 `/usr/lib/firmware/qcom/sdm845/OnePlus/enchilada/venus.mbn`，898156 字节）；`dmesg` 里 venus 没有 `failed to load` 或者别的错；两个 video4linux 设备，`qcom-venus-decoder` 和 `qcom-venus-encoder`；解码器的 `/dev/videoN` 是 `crw-rw----`、属 `root phone-videodec`，编码器的不在这个组；`/etc/group` 里有 `phone-videodec:x:9820:`。
  - 第 2、3 步：每页都和上面说的一样，点了以后几秒写 `played: …`，画面在动，听得到它的音。第 2 步的描述符：有一个 WPEWebProcess 开着解码器的 `/dev/videoN`（它有 GPU 的话还有 `/dev/dri/renderD128`），没有别的 `/dev/video*`。
  - 第 4 步：`web process for com.phone.browser: pid N (memory M MB, video decoder /dev/videoN)`，写的是第 1 步那个解码器节点；webview.log 里没有 GStreamer 的 `ERROR`；缓存目录里有 `registry-videoN.bin`（网页进程带着解码器扫的那份注册表，[14](14-tui-route-and-app-framework.md) §5）。
  - 第 5 步：两个都听得到，标题最后都是 `Sound: ended at 1.0 s`。
  - 第 6 步（照这些网站在别的手机浏览器上怎么放**推断**）：B 站的页面放 MP4（H.264 和 AAC），AcFun 的放 HLS（H.264），好看视频的放 MP4；三个都有画面有声音。只给 AV1 的网站也放：dav1d 在 CPU 上解（2026-12-19 晚些时候起，[14](14-tui-route-and-app-framework.md) §5；6T 上放得顺不顺**未验证**，记下 WPEWebProcess 的 %CPU）。
- 不对时：
  - 第 1 步没有 `venus_*`：`modprobe venus_dec; dmesg | tail -20`；`find /lib/modules/$(uname -r) -name 'venus*'` 什么都找不到的话，是镜像没带这几个模块：记下来（机器层的打包）。`Direct firmware load for qcom/sdm845/OnePlus/enchilada/venus.mbn failed`，或者第 1 步列不出 `venus.mbn`：记下 `dmesg | grep 'phone-initramfs: firmware:'` 和 `find /run/phone-firmware/parts/ -iname 'venus*'`（分区里的 Venus 固件叫什么、在哪里），照 §14.135 的「不对时」交给负责人。venus 别的错（`hfi`、`SMMU`、`timeout`）：把 dmesg 那几行整个抄下。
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
- 不要：在这些网站上登录（账号的 cookie 会留在浏览器的数据里）；做完还留着 `webvideo.conf`，或者带着它用手机。

### 14.137 数据加密的代价和 ICE：不加密、fscrypt 用 CPU、fscrypt 用 ICE 三种配置，`phone-cryptbench`、冷启动、开机到锁屏、浸泡的耗电（2026-12-20；宿主机测试 ✓，QEMU 上 ✓；**未上真机**）

[43](43-phone-partitions.md) §11.8：6T 上默认打开数据加密以前要量完三种配置的代价；§11.7：给数据分区挂 `inlinecrypt` 以前 ICE 要过的检查。两样都由 `phone-cryptbench` 一次跑完（只在开发镜像里，包 `phone-fw-cryptbench`；`tools/productcheck.py` 不让它进用户镜像）。它在数据文件系统上自己的目录 `/var/lib/cryptbench` 里，对一个普通目录和一个设了设备类策略的目录（v2、AES-256-XTS、`IV_INO_LBLK_64`，用它自己的一把临时钥匙）各量一遍：顺序写读（256 MiB，1 MiB 一块）的 MB/s、4 KiB 随机写读（4096 次，队列深度 1）的 IOPS、所有 CPU 的忙时间和它自己的 CPU 时间，读以前清掉页缓存。它还检查：`qcom-ice` 找到了引擎；UFS 报的模式；fscrypt 实际走的路（内核日志里 fscrypt 说的那一行）；拿掉钥匙后目录锁着。每次跑留一个 8 MiB 的参照文件，下一次跑（下一种配置、重启以后）读回来比 sha256。报告每行 `PASS`、`FAIL` 或 `SKIP`，加到 `/var/lib/cryptbench/report.txt` 里：发回的就是这个文件。6T 上没有空着的分区，ext4 重新挂载也去不掉 `inlinecrypt`，所以 §11.7 的「带 `inlinecrypt` 写、去掉它读」在 6T 上就是跨一次重启读参照文件（第 3、4 步）。UFS 控制器复位工具不做（要挂起，USB 网络会断，数据就在这块盘上），第 6 步手动做。三种配置：

1. 本轮的开发镜像：板子文件没写 `crypt`，数据文件系统不带 `encrypt`，不加密；
2. 同一棵树接 `yocto/kas/crypt-fajita.yml` 构建的开发镜像：根映像（userdata 布局里就是数据分区）带 `encrypt,stable_inodes`，`phone-datakeys` 给清单上的目录设策略，fscrypt 在 CPU 上（ARMv8 的加密指令）加解密；
3. 2 的镜像，`/var/lib/cryptbench/inline-at-boot` 在：开机时 `phone-cryptbench-inline.service` 在 `phone-datakeys` 之前把根重新挂上 `inlinecrypt`，fscrypt 用 ICE。

- 准备：
  - 一台不存要留的东西的 6T：userdata 布局里刷镜像就是重写 userdata（[39](39-oneplus-6t.md) §5），在 1 和 2 之间换一次，短信、联系人、设置、配对、装的应用都没了。电脑上 `ssh root@172.16.42.1` 进得去（[47](47-6t-checklist-part1.md) §14.1 的整机）；插着 USB，电量 50% 以上，摸着不烫。
  - 两份镜像，同一棵树、同一次提交：本轮的开发镜像（下面叫 `~/kario-images`），和构建机上接叠加层、在自己的构建目录里构建的那份（6T 没有块层的后备，ICE 不行时没有第 3 种）：

    ```
    make yocto-build KASFILE=yocto/kas/phone-fajita.yml SKU=oneplus-fajita-t9 KASEXTRA=yocto/kas/crypt-fajita.yml WORK=$HOME/yocto/fajita-crypt-work
    ```

    产物在 `$HOME/yocto/fajita-crypt-work/build/tmp/deploy/images/oneplus-fajita`，拷到电脑上，下面叫 `~/kario-images-crypt`；刷：`yocto/fajita-flash.sh -d ~/kario-images-crypt flash`。
  - 冷启动照 §14.56 第 3 步：便签 karioui-notes 每次刷完都要重装（§14.56 的准备）。设一个 PIN 码，三种配置一样（2、3 里凭据类的钥匙由它包着）。
  - 时间：每种配置约 40 分钟，加上第 7 步的浸泡，每种两个多小时。
- 跑（每种配置一遍，次序 1、2、3；配置 2 里第 3、4 步都过了，才做配置 3）：
  1. 记下配置和镜像，跑三遍（每遍一两分钟；报告一遍遍加到同一个文件里，三遍看得出噪声）：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt; findmnt -n -o SOURCE,OPTIONS /
     for i in 1 2 3; do phone-cryptbench > /dev/null; echo "run $i: $?"; done
     ```

     电脑上取回：`scp root@172.16.42.1:/var/lib/cryptbench/report.txt ~/cryptbench-<配置>.txt`。
  2. 冷启动（§14.56 第 3 步，提频开着的那一遍）和开机到锁屏：`systemctl poweroff`，关机以后按电源键开机，等锁屏出现（钟和输 PIN 码的框），做三次；每次起来以后：

     ```
     grep 'lock screen first drawn' /run/phone/shell.log
     systemd-analyze; systemd-analyze blame | grep -E 'phone-(datakeys|cryptbench-inline|display)'
     journalctl -b -o short-monotonic -u phone-display --no-pager | head -n 1
     ```

     第一行是 Shell 每次启动以后第一次画出锁屏时写的（设着 PIN 码的手机开机就锁着）：`lock screen first drawn (locked: start): <a> ms after the Shell started, <b> ms after the kernel booted`（2026-12-20，wt-datacryptsoak）。`<b>` 就是开机到锁屏，从内核起来算（CLOCK_BOOTTIME）：之前 bootloader 的几秒三种配置一样，不在里面；开机动画（1.5 秒）在里面；是 Shell 把这一帧交给渲染器的那一刻（屏上晚一帧）。`<a>` 是 Shell 自己的那一段，别的花在哪看 systemd 的数。不用秒表。没有这一行，或者括号里不是 `locked: start`：手机开机时没设 PIN 码，照准备设好再开一次。
  3. 只在配置 2，第 1 步以后，同一次开机：`phone-cryptbench --remount-inline > /dev/null; echo $?`。它把根重新挂上 `inlinecrypt`（到下次开机为止），经 ICE 读回第 1 步留下的参照文件，经 ICE 量一遍，再留一个经 ICE 写的参照文件。跑完马上 `systemctl reboot`：这次开机里手机自己后来打开的文件也走 ICE。
  4. 只在配置 2，重启以后：`phone-cryptbench > /dev/null; echo $?`，用 CPU 读回第 3 步经 ICE 写的参照文件。第 3、4 步合起来就是 §11.7 的「带 `inlinecrypt` 写、去掉它读」，两个方向。两步都没有 `FAIL`，才做配置 3：`touch /var/lib/cryptbench/inline-at-boot; systemctl reboot`，起来以后 `journalctl -b -u phone-cryptbench-inline --no-pager` 里有 `phone-cryptbench: / (… inlinecrypt on)`，再从第 1 步做起。
  5. 配置 3 做完：`rm /var/lib/cryptbench/inline-at-boot; systemctl reboot`，再 `phone-cryptbench > /dev/null`：最后一次用 CPU 读回经 ICE 写的。
  6. （可选，配置 3 里）UFS 复位以后 ICE 还对：

     ```
     p=$(echo /sys/bus/platform/devices/1d84000.ufs*); cat $p/spm_lvl /sys/power/suspend_stats/success
     echo 5 > $p/spm_lvl; phone-cryptbench --keep-key > /dev/null
     ```

     拔线，按电源键熄屏，等 2 分钟（拔着线手机会睡，[47](47-6t-checklist-part1.md) §14.19），按电源键亮屏，插回。然后 `cat /sys/power/suspend_stats/success`：比前面大才是睡过了（`spm_lvl` 是 5 时，睡着时 UFS 断电，醒来主机复位、重新写钥匙槽）。再 `phone-cryptbench --keep-key > /dev/null; echo $?`：钥匙一直在内核里，读得回参照文件靠的是重新写进钥匙槽的那把。最后 `dmesg | grep -e WARNING -e ufshcd | tail -n 20`，`echo <原来的值> > $p/spm_lvl; systemctl reboot`。
  7. 浸泡的耗电（每种配置一次）：照 [47](47-6t-checklist-part1.md) §14.38 第 1 步起浸泡，配置 2、3 在加密的状态目录上：`boot-with -phone.gui=1 phone.soak=140 phone.soak-crypt=1`（配置 1 的镜像什么都不加密：`boot-with -phone.gui=1 phone.soak=140`）。起来以后先 `grep -H . /sys/class/power_supply/*/capacity /sys/class/power_supply/*/charge_now`，记下时刻，拔线；不拷样本（§14.38 第 2 步要插着线），等它自己关机（两小时上下）。开机，插线，马上再读那两个数，再 `journalctl -b -1 -o short-monotonic --no-pager | tail -n 1`（浸泡那次开机多长）和 `journalctl -b -1 -u phone-soak --no-pager | grep 'soak-boot: '`（跑的是哪一种）。带 `phone.soak-crypt=1` 时，浸泡的 Shell 像加密的镜像上的自测那样放它的状态（`soak-boot.sh`、`phone-shell --crypt`；2026-12-20，wt-datacryptsoak）：在数据文件系统上的 `/var/lib/selftest` 里，`phone-datakeys` 给它建设备类和凭据类的目录和钥匙（不设 PIN 码：凭据类的钥匙一开始就在内核里），每一轮 Shell 和它的服务的读写（短信、聊天的存储、图片、设置……）都经过 fscrypt，配置 2 在 CPU 上，配置 3 经 ICE（开机时根重新挂上了 `inlinecrypt`）；那一行说 `soak-boot: encrypted: …`，不带这个词是 `soak-boot: plain: …`。在什么都不加密的镜像上（配置 1 的）带了这个词，浸泡马上失败、关机：一分钟以内就关了的就是这样，去掉这个词再起一次。系统服务在 `/var/lib` 里的读写两种都有；锁屏 PIN 码不在里面（浸泡的熄屏亮屏不输 PIN 码）。QEMU 上 ✓（[40](40-testing.md) §11.1）；**未上真机**。
- 应该（6T 上的数是**推断**）：
  - 每种配置：`ice.driver` PASS（`Found QC Inline Crypto Engine`；6T 的引擎在 UFS 节点的第二段寄存器上，[43](43-phone-partitions.md) §11.7）；`ice.modes` PASS（`sda: modes AES-256-XTS …, max_dun_bits 64, num_keyslots N`）；`ice.reset` SKIP（第 6 步）。报告最后一行 `N PASS, 0 FAIL, M SKIP`，退出码 0。
  - 配置 1：`crypt.policy` SKIP（`takes no encrypted directories`），只有 `data/plain` 的四行 `measure`。
  - 配置 2：`crypt.policy`、`path.data`（`through cpu`）、`crypt.locked`、`records.left` PASS，第二遍起 `records` PASS；`data/plain` 和 `data/device-class` 各四行，后者 `path=cpu`。第 3 步多出 `data.remount`、`records.inline`（`… across the engine and the CPU: all the same`）、`path.data-inline`（`through native`）三行 PASS，`data-inline/device-class` 四行 `path=native`；第 4 步 `records` PASS，跨引擎和 CPU 的都一样。
  - 配置 3：`path.data` PASS `through native`；`records` 读第 2 种留下的（CPU 写的）都一样。
  - 数：CPU 上的顺序读写比普通目录的慢得不多，`cpu` 一列多出来的是加解密的时间（§11.8 粗估：这种大核上 AES-XTS 比 UFS 2.1 快）；ICE 的 `cpu` 应该和普通目录的差不多。冷启动、开机到锁屏三种之间差在噪声以内或几十毫秒（开机多 `phone-datakeys` 的几次 HMAC 和一次 AES-GCM）。
- 不对时：
  - `ice.driver` FAIL，证据是 `ICE SCM interface not found`、`Disabling inline encryption support`：一加的 TrustZone 没有 ICE 的调用（[43](43-phone-partitions.md) §11.7）。留在 CPU 上，第 3 步以后的不做，记下来。
  - 第 3 步 `measure.data-inline` 或 `records.inline` 的证据是 `input/output error`：TrustZone 拒绝写钥匙；`records.inline` 说 `differs`：ICE 加解密得不对。都马上 `systemctl reboot`（`inlinecrypt` 跟着没了），不做配置 3，把 `dmesg | grep -i -e ice -e ufs -e fscrypt | tail -n 40` 和报告一起发回。
  - 配置 3 起来以后 Shell 不出来、屏上什么都没有：USB 网络不靠加密的目录，`ssh` 进去 `rm /var/lib/cryptbench/inline-at-boot; systemctl reboot`，记下 `journalctl -b -1 -u phone-cryptbench-inline -u phone-datakeys --no-pager`。
  - 配置 2 `crypt.policy` SKIP：镜像不是接叠加层构建的，`dumpe2fs -h $(findmnt -n -o SOURCE /) | grep -i features` 里没有 `encrypt`。
  - `data.space` FAIL：数据文件系统不够空（要 2×256 MiB 加 3×8 MiB，再给手机留 64 MiB）。
  - `path.*` SKIP，`rotated out?`：内核日志里 fscrypt 的那一行（每次开机每种模式只打一次）滚掉了：重启以后先跑它。
- 发回：三种配置的 `~/cryptbench-<配置>.txt`（第 3 到 6 步的加在配置 2、3 的文件里）；第 2 步每次的输出；§14.56 第 3 步的日志行；第 6 步的那几行；第 7 步每种配置的两次读数、时长和 `soak-boot:` 那一行。报告里只有内核、盘、挂载、型号和数，没有用户的东西。
- 记到：[43](43-phone-partitions.md) §11.8「要量的」那一条换成三种配置的数（日期、镜像），§11.7 表里 6T 一栏的「钥匙怎么进去」和「状态」，§11.10 wt-datacrypt6t 那一行；负责人照这些定 §11.11 第 5 项；中文和英文一起改。
- 不要：在存着要留的东西的手机上刷第 2 种镜像；第 3、4 步没过就做配置 3；把 `inline-at-boot` 留在手机上，或者把 `spm_lvl` 留在 5；`phone-cryptbench` 跑着时量冷启动或开机；在用户镜像上找它（不在里面，这是对的）。

### 14.138 6T 上手机放的各个格式：相册的视频、音乐、网页，Venus 认哪些（2026-12-19；QEMU ✓；**未上真机**）

[11](11-platform-architecture.md) §18.1：现在的手机放的格式，相册的视频（phone-mediad）、音乐（phone-audiod）和网页视图都用镜像里同一份 FFmpeg 在 CPU 上解（网页的 H.264、HEVC、VP8、VP9 有 Venus 时由 Venus 解，§14.136）。QEMU 上测试片的三个用例（[40](40-testing.md) §16）2026-12-20 在带专利格式和不带的两个镜像上都过了；6T 上一段都没放过，CPU 上跟不跟得上、Venus 认哪些格式都没看过。

- 准备：装着本轮开发镜像的 6T（§14.16），镜像是这一改合进去以后构建的：手机上 `cat /usr/share/phone/codecs` 打出 `patented: h264 hevc mpeg4 h263 aac ac3 eac3 amrnb amrwb`（`patented:` 后面是空的：接了 `yocto/kas/no-patented-codecs.yml` 构建的，下面照样做，「应该」换成括号里的）。电脑上在仓库里 `go run ./tools/testmedia -tar /tmp/testmedia.tar`（电脑的 ffmpeg 要带 libx264、libx265、libvpx、libaom-av1、libmp3lame、libopus、libvorbis；少哪个它就打一行 `testmedia: <测试片>: this ffmpeg has no <编码器> encoder`，都抄下；最后一行应该是 `testmedia: 35 of 35 clips`，两个数一样就是一段也没少）。`$W` 照本文开头（整机）；配好的蓝牙键盘（§14.7）；扬声器音量开到一半上下；20 分钟。
- 跑：
  1. 把测试片放上手机：

     ```
     scp /tmp/testmedia.tar root@172.16.42.1:/tmp/
     ssh root@172.16.42.1 'mkdir -p /run/phone-testmedia && tar -xf /tmp/testmedia.tar -C /run/phone-testmedia && chmod -R a+rX /run/phone-testmedia && rm /tmp/testmedia.tar && ls /run/phone-testmedia | wc -l'
     ```

  2. 自测里的两个用例：`$W --only '视频：测试片|音乐：测试片' selftest collect`，然后在结果目录里 `grep -a -E 'PASS  |FAIL  |SKIP  |PHONE-FORMATS' selftest.log`。
  3. 网页：在浏览器里输入 `http://127.0.0.1:8791/web-test/formats/`；页面静音一段一段地放，最后显示 AVIF 测试照片（2026-12-22 起，`photo.avif`），标题数着（`Formats 1/31`……），最后写 `Formats: all 31 as expected` 或 `Formats: N wrong: …`。放着的时候在电脑上 `ssh root@172.16.42.1 'top -b -n 1 | head -n 15'` 两三次；放完 `ssh root@172.16.42.1 "journalctl -b | grep 'web-test formats' | tail -40"`（phone-chatsrv 记的每段的结果）。
  4. Venus 认哪些格式（§14.136 开过网页以后才有这个文件）：`ssh root@172.16.42.1 "strings /var/lib/phone/web/com.phone.browser/cache/gstreamer-1.0/registry-video*.bin | grep -o -E 'v4l2[a-z0-9]+(dec|enc)' | sort -u"`。
- 应该：
  - 第 1 步：36（35 段测试片加 `manifest.json`；比准备时 `testmedia: 35 of 35 clips` 的数多一个，测试片有增减时两个一起变）。
  - 第 2 步：两个用例都 `PASS`；`PHONE-FORMATS: videos: 14 to play, 0 without their sound, 0 refused` 和 `PHONE-FORMATS: music: 21 to play, 0 left out`（不带专利格式的镜像：`videos: 5 to play, 1 without their sound, 8 refused`，`music: 12 to play, 9 left out`）。
  - 第 3 步：`Formats: all 31 as expected`（日志里最后一行是 `photo.avif: shown`）；WPEWebProcess 不长时间占满一个核（**推断**：CPU 上最重的是 AV1 和 HEVC）。
  - 第 4 步（照 venus 驱动给 SDM845 的表**推断**）：`v4l2h264dec`、`v4l2h265dec`、`v4l2vp8dec`、`v4l2vp9dec`，也许还有 `v4l2mpeg2dec`；没有编码器（`v4l2h264enc` 这些）：网页进程拿不到编码器的节点。
- 不对时：哪个用例 `FAIL`：把 `selftest.log` 里它的那几行（`FAIL  ` 后面写着是哪一段、怎么了）抄下；网页 `N wrong`：第 3 步 `journalctl` 的输出抄下；第 1 步不是准备时 `testmedia:` 那一行的数加一：抄下那一行和 `ls /run/phone-testmedia`。
- 记到：本节（日期、镜像、每步的输出、第 3 步的 %CPU）；[11](11-platform-architecture.md) §18.1 里 SoC 那一列的「**推断**」换成第 4 步看到的，[40](40-testing.md) §16 加一句 6T 上的结果；中文和英文一起改。
- 不要：把测试片拷进手机的存储（`/run` 关机就没了；别拷到 `/home`）。

### 14.139 装应用时广告扫描的花费：`adscan` 的 `BenchmarkScan` 绑在大核和小核上（2026-12-20；**未上真机**）

[33](33-app-guidelines.md) §4.3：装应用时（侧载、开发商店、商店），系统弹框以前用广告和跟踪的名单扫一遍包；扫了 0.5 秒还没完的，屏幕上显示「正在检查应用…」到弹框为止。扫多久只在云构建机的一个核上量过（64 MB 文本 0.26 秒，bzip2 解开 16 MB 0.9 秒），手机上的数是按单核跑分的比例估的（小核约 5–8 倍；6T 的 1.77 GHz Cortex-A55 是两种手机里最慢的核）。这一项量真的数，换掉估算。参考机（QCM6490）上的同一项是 [46](46-qcm6490-checklist.md) §4.8。

- 准备：整机或 chroot 都行（[47](47-6t-checklist-part1.md) §14.1）；这棵树合并这项以后的源码。基准读 `../apps`（最大的内置应用的源码），所以手机上照仓库的样子摆；电脑上在仓库里：

  ```
  GOARCH=arm64 CGO_ENABLED=0 go test -c -o /tmp/adscan.test ./adscan
  tar -czf /tmp/adscan-apps.tgz --exclude=node_modules --exclude=testdata apps
  scp /tmp/adscan.test /tmp/adscan-apps.tgz root@172.16.42.1:/tmp/
  ssh root@172.16.42.1 'mkdir -p /tmp/adscan/adscan && tar -xzf /tmp/adscan-apps.tgz -C /tmp/adscan && mv /tmp/adscan.test /tmp/adscan/adscan/ && rm /tmp/adscan-apps.tgz; command -v taskset bzip2'
  ```

  没有 `taskset` 的量不了，记「没有 taskset」；没有 `bzip2` 的，`16MB-bzip2` 那一行没有（基准拿它压测试数据），照样跑，记一句。插着充电器、亮着屏，别的测试不跑；约 20 分钟。
- 跑：先看哪个核是哪种，再绑在一个小核和一个大核上各跑三遍（不用 cpu0：中断多半在它上面）；完了把东西删掉。输出存成结果目录里的 `adscan-bench.txt`：

  ```
  ssh root@172.16.42.1 'grep . /sys/devices/system/cpu/cpu*/cpufreq/cpuinfo_max_freq; cd /tmp/adscan/adscan && for c in 2 6; do echo "== cpu$c"; taskset -c $c ./adscan.test -test.run "^$" -test.bench BenchmarkScan -test.count 3 -test.benchmem; done' > adscan-bench.txt 2>&1
  ssh root@172.16.42.1 'rm -rf /tmp/adscan'
  ```

- 应该：cpu0–3 的 `cpuinfo_max_freq` 是 1766400（1.77 GHz 的 A55），cpu4–7 约 2.8 GHz（照骁龙 845 的规格**推断**；不是这样就照读到的另挑核）；末尾 `PASS`；每个核上 `BenchmarkScan/<名字>` 的每行有 `ns/op`、`MB/s` 和 `findings`。§4.3 估的（**估算**，按 QCM6490 的比例，6T 的小核还要慢一点）：`64MB-text` 小核 1.3–2.1 秒（`ns/op` 13 亿–21 亿），大核 0.4–0.7 秒；`16MB-bzip2` 小核 4.5–7 秒，大核 1.4–2.3 秒；`largest-app` 小核 15–23 毫秒，大核 4–7 毫秒。
- 记到：本节（日期、镜像、两个核的频率、每个核每行三遍的中间值）；数交给负责人（[47](47-6t-checklist-part1.md) §14.1）；[33](33-app-guidelines.md) §4.3「设备安装」那一段的估算换成量到的（写明是 6T、哪个核），用小核上 `64MB-text` 的 MB/s 算出多大的包扫得过 0.5 秒（会看到「正在检查应用…」），§5「扫描的花费只在云构建机上量过」那一行跟着改；中文和英文一起改。
- 不要：拿没加 `GOARCH=arm64` 编的测试程序；边量边用手机或跑别的测试（抢同一个核，数就大了）；把测试程序和源码留在手机上。

### 14.140 6T 上渲染器读一帧网页要多久：phone-paint 在 CPU 上读交给它的帧、在 GPU 上导入，各量一遍，定 `web_gpu` 的产品用不用 `paint_gpu = compose`（2026-12-21；宿主机测试 ✓，QEMU 的 virgl 上 ✓；**未上真机**）

[23](23-renderer-protocol.md) §4.4、[42](42-gpu-rendering.md) §4.9.1：2026-12-21 起 phone-webview 不再把网页的每帧拷进共享内存，而是连它所在的 DMA-BUF 交给渲染器。phone-paint 在 CPU 上画时（6T 镜像的默认，`paint_gpu = off`）映射这块缓冲读一遍，每帧几毫秒写进 `gui.log`；在 GPU 上合成时导入，CPU 一个像素都不读。真机上这一读要多久，决定 `web_gpu` 的 SKU（6T 和三台 QCM6490 参考机）用不用 `paint_gpu = compose`：一帧超过约 4 ms 就用（[42](42-gpu-rendering.md) §4.9.1）。QEMU 答不了：virgl 上直接映射读不到 GPU 画的，那里根本不交。这一项在 6T 的网页视图大小（1026×1892，每帧 7.8 MB）上量两半：CPU 画（镜像的默认）和 GPU 合成（`PHONE_PAINT_GPU=1`）。页面和 §14.134 的一样；两项都要做时先做 §14.134。QCM6490 的板子上的同一项在 [46](46-qcm6490-checklist.md) §5.5。

- 准备：装着本轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），镜像是这一改合进去以后构建的：手机上 `grep -ac 'handed-over frames copied' /usr/lib/phone/bin/phone-paint` 打出的数不是 0（是 0：镜像更早，这一项不做）。配好的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.7）和触摸屏；手机连着 Wi-Fi；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机），整项在一次登录里做；`ls /run/systemd/system/phone-display.service.d/` 是空的（§14.122「准备」）；哪个应用里都没开着别的网页，做的时候也不开；30 分钟。第 4、7 步重启 Shell，所有应用都会结束：哪里都别留着没存的东西。重启后屏幕一直黑着：照 §14.122「准备」。
- 跑：
  1. 记下时间和镜像，定义两个小工具，记下两个日志现在到哪一行，看 phone-webview 交不交：

     ```
     date '+%F %T'; head -n 1 /usr/share/phone/source.txt
     mark() { echo "-- mark: $*" >> /run/phone/webview.log; echo "-- mark: $*" >> /run/phone/gui.log; }
     cpu() { for p in /proc/[0-9]*; do c=$(cat $p/comm 2>/dev/null); case "$c" in phone-webview|WPEWebProcess|phone-paint) echo "-- cpu: $c ${p#/proc/} $(cut -d' ' -f14,15 $p/stat)";; esac; done >> /run/phone/webview.log; }
     n=$(cat /run/phone/webview.log 2>/dev/null | wc -l); g=$(cat /run/phone/gui.log | wc -l)
     grep -e 'WPE WebKit' -e 'no GPU path' -e 'handed over in their buffers' -e 'never handed over' /run/phone/webview.log | tail -n 3
     grep 'phone-paint: gpu: composing' /run/phone/gui.log | tail -n 1
     ```

  2. CPU 画（镜像的默认）。浏览器里输入 `http://127.0.0.1:8791/web-test/smooth/`，等列表画出来。feed、search 一个一个来：
     1. 电脑上 `mark cpu <页面>; cpu`；手机上打开这一页，等它画出来。
     2. 往上甩五下（照 §14.134 第 2 步的甩法），等页面停了再甩下一下；按下方向键十下，两秒左右一下。
     3. 什么都不碰等 5 秒；电脑上 `cpu`；返回到列表。

     最后哔哩哔哩：`mark cpu bilibili; cpu`，地址栏输入 `https://m.bilibili.com/`，等首页画出来（提示都关掉，不登录），往上甩五下，等 5 秒，`cpu`，返回。
  3. 留下这些行：`tail -n +$((n+1)) /run/phone/webview.log > /tmp/zc-cpu-web.log; tail -n +$((g+1)) /run/phone/gui.log > /tmp/zc-cpu-gui.log; grep 'handed-over frames copied' /tmp/zc-cpu-gui.log`。
  4. 让渲染器在 GPU 上合成（[39](39-oneplus-6t.md) §8.1 的 `gpu.conf`，重启手机就没了）：

     ```
     mkdir -p /run/systemd/system/phone-display.service.d
     printf '[Service]\nEnvironment=PHONE_PAINT_GPU=1\n' > /run/systemd/system/phone-display.service.d/gpu.conf
     systemctl daemon-reload && systemctl stop phone-display && systemctl start phone-display
     n=$(cat /run/phone/webview.log 2>/dev/null | wc -l); g=$(cat /run/phone/gui.log | wc -l)
     sleep 10; grep 'phone-paint: gpu: composing' /run/phone/gui.log | tail -n 1
     ```

  5. 第 2 步再来一遍，标记写 `mark gpu <页面>`。
  6. 留下这些行：`tail -n +$((n+1)) /run/phone/webview.log > /tmp/zc-gpu-web.log; tail -n +$((g+1)) /run/phone/gui.log > /tmp/zc-gpu-gui.log; grep -e 'handed-over frames copied' -e 'web page' -e 'refused' /tmp/zc-gpu-gui.log`。
  7. 回到镜像的默认：

     ```
     rm /run/systemd/system/phone-display.service.d/gpu.conf
     systemctl daemon-reload && systemctl stop phone-display && systemctl start phone-display
     ```

  8. 电脑上取回：`scp 'root@172.16.42.1:/tmp/zc-*.log' .`；简短的行：`grep -h -e '^-- ' -e 'input, ' -e ' frames, ' -e 'handed over' -e 'handed-over' -e 'never handed over' zc-*.log | sed 's/^phone-webview: view [0-9]*: //'`。
- 应该：
  - 第 1 步：`phone-webview: frames handed over in their buffers where the shell takes them so`；开头那一行是 GPU 的路（`pages drawn on the GPU (composed by the GPU: msm on /dev/dri/renderD128, …)`）；`composing` 那一行没有（CPU 在画）。
  - CPU 那一半：`zc-cpu-web.log` 里每个视图有 `view N: frames handed over from frame 1`；甩的行末尾是 `nothing copied; composed on the GPU (frames by DMA-BUF), handed over: WPEWebProcess …`；第 10、100、1000……帧的行是 `M frames, all handed over, B buffers on the GPU`，B 不超过 3。`zc-cpu-gui.log` 里每个网页有 `phone-paint: web:<…>: N handed-over frames copied, X ms a frame, at most Y (1026x1892, read between DMA_BUF_IOCTL_SYNC's start and end)`，N 是 1、10、100、1000……；这一页最后一行的 X 就是要的数。画面和以前一样：颜色对，不上下颠倒，甩的时候没有半帧新半帧旧的撕裂。
  - GPU 那一半：第 4 步的 `composing with FD630 …` 那一行里有 `dmabuf import yes`；`zc-gpu-web.log` 和 CPU 那一半一样写 `handed over`；`zc-gpu-gui.log` 里没有 `handed-over frames copied`（导入了，不读）、没有 `web page … dmabuf import: …; uploading its frames`、没有 `refused`。画面和 CPU 那一半一样。
  - 每帧的 CPU：同一页前后两行 `-- cpu:`，每个进程两个数（用户态、内核态，单位 10 ms）的和相减，乘 10 ms，除以这一页甩的行和按键的行的帧数加起来。phone-paint 那一项两半的差就是读帧的花费（加上 GPU 合成整个界面多出来的）。
  - 定：CPU 那一半 feed、search、哔哩哔哩里最大的 X 超过约 4 ms（或者 `at most` 常常超过 8 ms、甩的行 25 ms 以内的比例 GPU 那一半明显更高），6T 和 `web_gpu` 的产品就该用 `paint_gpu = compose`：负责人定了以后，在 6T 的 kas 配置（`yocto/kas/phone-fajita.yml`）里设 `PHONE_WEB_PAINT_COMPOSE = "1"`（[42](42-gpu-rendering.md) §4.9.1）。不到 4 ms 就留在 CPU 上。
- 不对时：
  - 第 1 步是 `frames copied, never handed over: <原因>`：phone-webview 在 6T 上直接映射缓冲读不到 GPU 画的，帧不交，两半量的都是 phone-webview 的拷贝（`copy X ms a frame`）；抄下原因，只做 feed 一页，记下 CPU 那一半甩的行的拷贝；这也是答案：6T 上要零拷贝得先解决映射（[42](42-gpu-rendering.md) §4.9.1）。开头那一行是 `no GPU path`：GPU 的路没起来，这一项做不了，照 §14.134「不对时」。
  - 甩的行写 `copied` 或 `N of M handed over`，`journalctl -b -u phone-display --no-pager | grep 'buffer .* refused'` 有行：Shell 拒了缓冲（原因在那一行），这个视图以后都拷；抄下那一行。`zc-*-gui.log` 里有 `phone-paint: web:<…>: buffer N refused: …` 或 `…; its frames not shown`：phone-paint 拒了或者读不了，页面那块是空的；抄下来。
  - 画面撕裂、颜色不对、上下颠倒，只在一半有：拍下屏幕，记下是哪一半；CPU 那一半的是读缓冲的同步不够（`DMA_BUF_IOCTL_SYNC`），GPU 那一半的是导入的格式、修饰符不合。
  - 页面停住、一直不动：`grep -e 'not presented' -e 'not read' /tmp/zc-*-web.log`。`not presented` 是渲染器没说帧上屏了；这时 phone-webview 只留最新的一块、按面板的刷新率走帧（[23](23-renderer-protocol.md) §4.4「还回去」），页面不该停，停了就是这条退路没起作用：拍下屏幕，交上这些行。
- 记到：本节：日期、镜像、第 1 步的输出，一张表，每页（连哔哩哔哩）、每一半：X（最后一行）和 `at most`；甩的行的每秒几帧、25 ms 以内的比例；phone-webview、网页进程、phone-paint 每帧的 CPU。[42](42-gpu-rendering.md) §4.9.1 写上 6T 的数，[23](23-renderer-protocol.md) §4.4、[14](14-tui-route-and-app-framework.md) §5「CPU 还是 GPU」里 6T 的「**未上真机**」换成看到的；中文和英文一起改。`zc-*.log` 交给负责人，`PHONE_WEB_PAINT_COMPOSE` 由负责人定。
- 不要：做完还留着 `gpu.conf`；做的时候打开别的网站（交上去的日志里有地址）；登录哔哩哔哩；第 1 步写着 `never handed over` 时把两半的数当成渲染器读帧的数记。

### 14.141 zram 在真的核上多快：zstd 压缩、解压，读回一页要多久（2026-12-21；QEMU 上量了用到它的时候，[24](24-sku-framework.md) §9.10.1；**未上真机**）

[17](17-app-sandbox.md) §5.1：2 GB 及以下的手机有 zram，冻结的应用和它们的网页压缩在内存里。压缩、解压花多少 CPU，应用回来时读回一页要多久，都是**估计**（zstd 在小核上压缩约 200 MB/s、解压约 500 MB/s，读回一页 10–20 µs；从闪存读回一页丢掉的文件页约 150 µs，`vm.swappiness` 150 就是按这两个数算的）；QEMU 跑在 TCG 模拟的 CPU 上，量不出它们。这一项在一个小核、一个大核上量，换掉估计。6T 有 8 GB，跑哪个档的镜像都行：量的是另加的一个 zram 设备，不碰手机自己的交换区。参考机（QCM6490）上的同一项是 [46](46-qcm6490-checklist.md) §4.9。

- 准备：整机或 chroot 都行（[47](47-6t-checklist-part1.md) §14.1）；内核要有 zram 和 zstd（每个 Kario 内核都有，[24](24-sku-framework.md) §8.10 的契约）。插着充电器、亮着屏，别的测试不跑；约 10 分钟。电脑上把下面存成 `zram-bench.sh`：

  ```
  # zstd in a zram device of its own on each of $CORES, and a page read back
  set -u
  grep . /sys/devices/system/cpu/cpu*/cpufreq/cpuinfo_max_freq
  command -v taskset > /dev/null || { echo "no taskset"; exit 1; }
  [ -e /sys/class/zram-control/hot_add ] || { echo "no zram-control"; exit 1; }
  swapon -s
  find /usr/bin /usr/lib -type f -size +1024k | xargs cat | dd of=/tmp/zram-data bs=4096 count=32768 2> /dev/null
  mb=$(($(wc -c < /tmp/zram-data) / 1048576))
  pages=$((mb * 256)); [ "$pages" -le 16384 ] || pages=16384
  echo "data: $mb MiB of the phone's programs and libraries"
  mm=$(awk '$5 == "/" { print $3; exit }' /proc/self/mountinfo)
  root=/dev/$(sed -n 's/^DEVNAME=//p' "/sys/dev/block/$mm/uevent" 2>/dev/null)
  echo "the root's device: $root ($mm)"
  i=1
  for c in ${CORES:-2 6}; do
  	n=$(cat /sys/class/zram-control/hot_add)
  	z=/sys/block/zram$n
  	echo zstd > "$z/comp_algorithm"
  	echo 256M > "$z/disksize"
  	echo "== cpu$c, zram$n: $(cat "$z/comp_algorithm")"
  	echo "compress, 1 MiB writes:"
  	taskset -c "$c" dd if=/tmp/zram-data of="/dev/zram$n" bs=1M oflag=direct 2>&1 | tail -n 1
  	echo "mm_stat: $(cat "$z/mm_stat")"
  	echo "decompress, 1 MiB reads:"
  	taskset -c "$c" dd if="/dev/zram$n" of=/dev/null bs=1M count="$mb" iflag=direct 2>&1 | tail -n 1
  	echo "decompress, $pages reads of a page (4 KiB):"
  	taskset -c "$c" dd if="/dev/zram$n" of=/dev/null bs=4k count="$pages" iflag=direct 2>&1 | tail -n 1
  	echo "4096 reads of a page (4 KiB) from the root's flash:"
  	taskset -c "$c" dd if="$root" of=/dev/null bs=4k count=4096 skip=$((i * 16384)) iflag=direct 2>&1 | tail -n 1
  	echo 1 > "$z/reset"
  	echo "$n" > /sys/class/zram-control/hot_remove
  	i=$((i + 1))
  done
  rm -f /tmp/zram-data
  ```

- 跑：数据是手机自己 1 MB 以上的程序和库，最多 128 MiB（应用的堆比它好压还是难压不知道，所以连压缩比一起记）；每个核新建一个 256 MB 的 zram 设备，`dd` 绑在这个核上用直接 I/O 写进去（zram 在写的任务自己的核上压缩）、读出来（解压），再一次读一页（4 KiB）：读回一页换出去的页就是这样一次解压，少了缺页本身、多了 `dd` 的系统调用；最后从根文件系统的设备一次读一页、读 4096 次（读回一页丢掉的文件页；6T 的根在 dm-verity 下面时连校验一起算，手机读回程序的页也是这样）。输出存成结果目录里的 `zram-bench.txt`：

  ```
  ssh root@172.16.42.1 sh -s < zram-bench.sh > zram-bench.txt 2>&1
  ssh root@172.16.42.1 'swapon -s; ls /sys/block | grep zram; ls /tmp/zram-data'
  ```

  第二行查量完以后手机和量之前一样：交换区还是原来那些（2 GB 档的镜像有 `/dev/zram0`，别的档没有），只剩 `zram0`，`/tmp/zram-data` 没有了。`dd` 说 `Invalid argument` 的那一行，是那个设备不认直接 I/O：记下来，那一项不量。
- 应该：cpu0–3 的 `cpuinfo_max_freq` 是 1766400（1.77 GHz 的 A55），cpu4–7 约 2.8 GHz（**推断**，不是这样就照读到的另挑核，`CORES="<小核> <大核>" sh -s`）；`comp_algorithm` 里 `[zstd]` 是选中的；`mm_stat` 的头两个数是存进去的和压缩后的字节，比约 2–4（QEMU 上应用的页约 2.4，[24](24-sku-framework.md) §9.10.1）。每个 `dd` 的最后一行是字节数、秒数和 MB/s；一页的时间是秒数除以读的次数。估的（**估计**）：小核压缩 150–250 MB/s、解压 400–600 MB/s、一页 10–20 µs；大核都快 2–2.5 倍；闪存上一页 60–150 µs。
- 记到：本节（日期、镜像、两个核的频率、每个核的四个数和压缩比）；数交给负责人（[47](47-6t-checklist-part1.md) §14.1）；[17](17-app-sandbox.md) §5.1 `vm.swappiness` 那一条的「约 45 对 150 µs」换成小核上量到的（zram 的一页对闪存的一页），照 200 × 闪存 / (闪存 + zram) 重算，和 150 差 20 以上的告诉负责人，`zram.sh` 不自己改；同一节「每页解压 10–20 µs」和 [24](24-sku-framework.md) §9.10.1 电的那一条的 200 MB/s、500 MB/s 换成量到的（写明是 6T、哪个核）；中文和英文一起改。
- 不要：动 `/dev/zram0`（2 GB 档的镜像上它是手机的交换区）；边量边用手机或跑别的测试；量完不删 `/tmp/zram-data`（128 MiB 的内存）。

### 14.142 内存压力触发器算什么，6T 限到 2 GB、带 zram：现在的 `tight` 对 `wake` 和 `tight-under-25`，切换、压力、浸泡三种运行（2026-12-22；宿主机测试 ✓，QEMU ✓；**未上真机**）

[17](17-app-sandbox.md) §5.1：Shell 的内存压力触发器（`1 秒里 some 100 毫秒`）自己就算「紧张」，QEMU 上它在可用内存还有 25–49% 时结束了 zram 本可以留住的网页和冻结的应用。`PHONE_PRESSURE_TRIGGER` 定它算什么：`tight`（现在的默认）、`wake`（只让检查马上来，级别只看数字）、`tight-under-25`（可用的不到 25% 才算「紧张」）；三种在 QEMU 上的运行在 [17](17-app-sandbox.md) §5.1。QEMU 的 CPU 是模拟的：任务等内存停多久（触发器就是被它触发的）、zram 压缩多快，都不是手机的。这一项在 6T 上用 `mem=2048M` 限到 2 GB，当一部 2 GB 的手机，做同样的比较：6T 的 SKU 是 2 GB 档，镜像会建 zram（内存的一半）。这几次运行里 Shell 有委派组，和 QEMU 一样，触发器挂在它的 `memory.pressure` 上；平常的 Shell（应用作用域）挂在整机的上面，见第 4 步。参考机（4 GB，没有 zram）上的同一项是 [46](46-qcm6490-checklist.md) §4.10。

- 准备：这棵树合并这项以后的镜像，已经刷好；`boot-with`（[39](39-oneplus-6t.md) §5）和 USB 网络（[39](39-oneplus-6t.md) §7）。插着充电器；九次运行约 3 小时（**估计**）。每次运行自己一次开机，报告写完就关机，文件都在 `/tmp` 里：第 2 步让它等文件拷走了再关。
- 跑：九次，每个脚本的三次接着跑（`<方式>` 先 `tight`，再 `wake`，再 `tight-under-25`）：

  | 运行 | `mem=2048M` 后面的词 |
  | --- | --- |
  | `ws-<方式>`（切换） | `phone.stress=4 phone.stress-script=webswitch phone.pressure-trigger=<方式>` |
  | `st-<方式>`（压力） | `phone.stress=5 phone.pressure-trigger=<方式>` |
  | `sk-<方式>`（浸泡） | `phone.soak=20 phone.pressure-trigger=<方式>` |

  1. 开机（手机上什么都不写；A/B 布局加 `--layout ab`）：

     ```
     yocto/fajita-flash.sh -d ~/kario-images boot-with -phone.gui=1 mem=2048M <词>
     ```

     6T 的内核带 `mem=` 起不起得来**未验证**：3 分钟里没有 USB 网络，就按住电源键重启回平常的 Kario，记下来，九次都改用 `mem=3072M`（照样建 zram：看的是档，不是内存）。
  2. USB 网络一起来，就别让它关机，等报告，拷走这次的文件（`R=st-wake` 等；浸泡的 `until` 那行用 `soak-report.txt`，`tar` 那行用 `soak-report.txt soak.out soak-shell.log soak-samples.csv`）：

     ```
     ssh root@172.16.42.1 'systemctl mask --runtime poweroff.target; grep -o "mem=[^ ]*" /proc/cmdline; swapon -s'
     until ssh root@172.16.42.1 'test -e /tmp/stress-report.txt'; do sleep 30; done
     mkdir -p ~/trigger && ssh root@172.16.42.1 'cd /tmp && tar -cf - stress-report.txt stress-shell.log mem.log stress.out' > ~/trigger/$R.tar
     ssh root@172.16.42.1 'systemctl unmask --runtime poweroff.target; systemctl poweroff'
     ```

     第一行要打出 `mem=2048M`，列出 `/dev/zram0`。mask 在 `/run` 里，下次开机反正就没了。
  3. 每份报告里（`tar -xOf ~/trigger/$R.tar stress-report.txt`；浸泡的是 `soak-report.txt`）看：`memory pressure trigger on …` 那一行（要写着这次的方式：`(PHONE_PRESSURE_TRIGGER=<方式>)`）、`memory: total … lowest available …`、`pressure (avg10, %)`、`pressure of the apps' group`、`round times`、`low-memory killer: …`（浸泡的是 `low memory: …`）、`of them with 15% or more of the memory available (the pressure alone)`、`of them tight for the pressure trigger alone` 和它们下面每次结束的日志行（写着当时可用的内存、`psi`、`stalled`）、`the last step`、`apps started again from their tombstones`、`apps killed at their own memory limit …; kernel OOM kills outside them`、`renderer restarts`、浸泡的 `apps a round went to stop, already ended for memory`，还有 `PHONE-STRESS-RESULT`（`PHONE-SOAK-RESULT`）。
  4. 只有 `wake` 或 `tight-under-25` 在三个脚本上都不比 `tight` 差时才做：平常的 Shell 用那种方式平常地用一小时（打电话、发消息、浏览器、在五六个应用之间切换），再用默认的用一小时，都是 `mem=2048M`。用 `boot-with mem=2048M` 开机（留着 `phone.gui=1`），然后设方式，到下次开机为止：

     ```
     ssh root@172.16.42.1 'mkdir -p /run/systemd/system/phone-display.service.d && printf "[Service]\nEnvironment=PHONE_PRESSURE_TRIGGER=wake\n" > /run/systemd/system/phone-display.service.d/trigger.conf && systemctl daemon-reload && systemctl restart phone-display.service'
     ssh root@172.16.42.1 'journalctl -b -u phone-display | grep "memory pressure trigger on" | tail -n 1'
     ```

     第二行末尾要是 `(PHONE_PRESSURE_TRIGGER=wake)`。一小时后：`journalctl -b -u phone-display | grep -E 'memory (tight|low) \(' > ~/trigger/use-wake.txt`，再记下放在后台的应用有几次回来时是冷启动；默认的那一小时一样，先 `rm` 掉 drop-in、`daemon-reload`、重启服务（那一行就没有 `(PHONE_PRESSURE_TRIGGER=…)`）。
- 应该（照 QEMU **推断**）：`tight` 有几次结束是 `tight for the pressure trigger alone`，当时可用的有 25% 以上；`wake` 一次也没有（它根本不写这句），`tight-under-25` 在 25% 以上没有；`wake` 和 `tight-under-25` 结束的不比 `tight` 多，没有 `kernel OOM kills outside them`，`the last step: 0`，`renderer restarts: 0`，每结束一个、从墓碑回来的应用不比它少，每轮的时间和 `tight` 差不到一成，每次都 `PASS`，`pressure (avg10, %)` 不比 `tight` 的高出很多（QEMU 上 1556 MB 和这一步最接近，两种都更低；1024 MB 两种都从约 6% 涨到 27–30%，[24](24-sku-framework.md) §9.10.1）。真的核上停顿可能更短，触发器响得比 QEMU 上少：那样三种方式差不多，这也是结果。
- 记到：[17](17-app-sandbox.md) §5.1 触发器那一条加「6T」一段：每次运行一行（结束的：网页、应用；光凭压力的、光凭触发器的；最低的可用内存；PSI 的 some 和 full，应用组的；每轮时间；从墓碑回来的；OOM；最后一步；渲染器重启；结果），`wake` 和 `tight-under-25` 是不是每次都至少和 `tight` 一样好；中文和英文一起改。数字和 `~/trigger/`（九个 tar、第 4 步的文件）交给负责人（[47](47-6t-checklist-part1.md) §14.1），默认由负责人定，这里不改。变差了的运行（OOM、最后一步、渲染器重启、超时、`FAIL`）：它的 tar 交给负责人。
- 不要：带着 `phone.gui=1` 跑（一个屏上两个 Shell）；把改了命令行的镜像写进手机（`boot-with` 什么都不写）；拿不同镜像的运行来比；把 drop-in 留给别的测试（它在 `/run` 里，下次开机就没了）。

### 14.143 对方听不见（二）：UCM 给麦克风的 PCM 带着 alsa-lib 的 `_ucm0001.` 前缀（报告 019 §4.2；2026-12-23，第 019b 轮；单元测试 ✓；**未上真机**）

报告 019：§14.110 的改法上了手机，对方还是听不见。audiod 的日志是 `call microphone _ucm0001.hw:O6T,1: audio open error: No such device (again in 10s)`：`alsaucm -c 0 get CapturePCM/Mic/"Voice Call"` 给的是 `_ucm0001.hw:O6T,1`，这是配置带着自己的 alsa-lib 配置时 alsa-lib 给 PCM 名字加的前缀，只有开着那个 UCM 管理器的进程打得开；audiod 只给 `hw:` 开头的名字加 `plug`，就把它原样交给了 arecord。通话中手动 `arecord -D plughw:O6T,1` 时对方听得到。现在 audiod 和工厂的麦克风检查先去掉前缀，`hw:` 再加 `plug`（[20](20-audio.md) §10「上行」）。

- 准备、跑：同 §14.110 的第 1–8 步，用合入这一项以后重新构建的整机镜像。通话要经过 telephonyd：在通话界面拨、接，不要用 `mmcli --voice-create-call`（那样建的通话不经过 telephonyd，audiod 不换到 `Voice Call`，看不出声音的路由）。第 2 步的命令后面再跑一行 `alsaucm -c 0 get CapturePCM/Mic/"Voice Call"`。
- 应该：`alsaucm` 那行照旧打出 `_ucm0001.hw:O6T,1`（前缀是 alsa-lib 加的，不是错）；第 1 步有 `phone-audiod: call microphone: Mic on plughw:O6T,1`，第 6 步有 `call start: … microphone plughw:O6T,1; …`，日志里没有 `_ucm0001`，也没有 `No such device`；`pgrep -a arecord` 打出 `arecord -q -D plughw:O6T,1 …`；`pcm1c` 是 `RUNNING`；对方听得到 6T 这边数数，听筒、免提上都是。其余同 §14.110 的「应该」。
- 记到：本节和 §14.110（日期、镜像、每一步听到的）；[20](20-audio.md) §10「上行」和 [39](39-oneplus-6t.md) §11 通话的声音那一条的「**未上真机**」；中文和英文一起改。对方还是听不到：交上 §14.110 第 8 步的文件和 `alsaucm` 那行打出的。
- 不要：拨紧急号码试；在跟别人的正经电话里试。

### 14.144 扬声器没声音：功放的 `tfa98xx.cnt` 在 `vendor` 的 `etc/firmware/`，initramfs 没链（报告 019 §3.2；2026-12-23，第 019b 轮；宿主机测试 ✓；**未上真机**）

报告 019 §3.2 第 1、7 步：不带闭源固件的镜像（§14.135）上扬声器没声音。开机时 `tfa98xx 4-0034: Direct firmware load for tfa98xx.cnt failed with error -2`，放声音时 `tfa98xx 4-0034: Container file not loaded` → `ASoC error (-22)`，audiod 说 `aplay plughw:0,2 …: audio open error: Invalid argument`。OxygenOS 11.1.2.2 把功放的设置放在 `vendor` 的 `etc/firmware/tfa98xx.cnt`，板子只从 `vendor` 的 `firmware/` 链它（`firmware: 0 from vendor_a's firmware/ into .`），`/run/phone-firmware/lib/tfa98xx.cnt` 没有。现在板子的 `[partitions] firmware` 在那行后面多一行，从 `vendor` 的 `etc/firmware/` 只把 `tfa98xx.cnt` 链到固件路径的顶层；两处都有时用 `firmware/` 的；三个分区照旧只读挂上（[39](39-oneplus-6t.md) §10.1 第 4 条）。

- 准备：装着本轮开发镜像的 6T，镜像是合入这一项以后用默认的 kas 构建的（没加 `fajita-closedfw.yml`；`cat /sys/module/firmware_class/parameters/path` 打出 `/run/phone-firmware/lib`）；两个槽上都是 OxygenOS 11.1.2.2；手机没静音；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7），整项在一次登录里做；10 分钟。
- 跑：
  1. 开机以后尽早（内核的日志会转走）：

     ```
     s=$(tr ' ' '\n' < /proc/cmdline | sed -n 's/^androidboot.slot_suffix=//p'); echo "slot $s"
     dmesg | grep -e 'phone-initramfs: firmware:' -e 'tfa98xx.cnt'
     ls -l /run/phone-firmware/lib/tfa98xx.cnt /run/phone-firmware/parts/vendor$s/etc/firmware/
     ```

  2. 设置里试听一个铃声，听扬声器有没有声音；然后：

     ```
     dmesg | grep -i -e tfa -e 'ASoC error' | grep -v 'reg=0x' | tail -n 20
     journalctl -u phone-audiod -b | grep -e 'audio open error' -e 'no sound' | tail -n 5
     ```

- 应该：
  - 第 1 步：`firmware: 0 from vendor_<槽>'s firmware/ into .` 和 `firmware: 1 from vendor_<槽>'s etc/firmware/ into .` 两行；`/run/phone-firmware/lib/tfa98xx.cnt -> /run/phone-firmware/parts/vendor_<槽>/etc/firmware/tfa98xx.cnt`；分区里的 `tfa98xx.cnt` 是普通文件（`-rw-`，不是带 `->` 的链接）；没有 `Direct firmware load for tfa98xx.cnt failed`。
  - 第 2 步：扬声器有声音；dmesg 里有 `tfa_dev_start success (0)`（报告 016 带固件包的镜像放声音时打出的那一行），没有 `Container file not loaded`、`ASoC error (-22)`；audiod 的那条命令什么都不打。
- 不对时：
  - 第 1 步是 `0 from vendor_<槽>'s etc/firmware/ into .`：分区里的 `tfa98xx.cnt` 是链接（`ls -l` 里有 `->`）就抄下它指向哪里；是 `vendor_<槽> has no etc/firmware/` 就跑 `find /run/phone-firmware/parts/ -iname '*tfa*'`，抄下来。交给负责人：板子文件的 `[partitions] firmware` 照它改一行（[39](39-oneplus-6t.md) §10.1）。
  - 链上了、还是 `Container file not loaded` 或者没声音：抄下第 2 步的输出和 `ls /run/phone-firmware/parts/vendor$s/etc/firmware/`（只要文件名），交给负责人。
  - 第 1 步一行 `firmware:` 也没有：照 §14.135 的「不对时」。
- 记到：本节（日期、镜像、第 1 步的输出、第 2 步听到的和打出的）；§14.135 第 7 步；[39](39-oneplus-6t.md) §10.1 第 4 条和 [43](43-phone-partitions.md) §1 `vendor` 那一行的「**未上真机**」；中文和英文一起改。
- 不要：把 `tfa98xx.cnt` 拷出手机、放进仓库或发给别人（它是 `CLOSED` 的）；挂分区时去掉 `ro`；拿通话里的免提当这一项的结果（通话里的免提是 [47](47-6t-checklist-part1.md) §14.27 的事，在内核的 q6voice）。

### 14.145 关着 IMS 时的短信、81voltd 重启后 IMS 回不来、基带停在 offline（报告 019 §4.4、§4.5；2026-12-23，第 019b 轮；对着模拟的 ModemManager 测过；**未上真机**）

报告 019：§14.66 第 3 步停了 81voltd 以后，B 发的三条短信直到重启才到；再 `start 81voltd` 以后 IMS 一直注册不上。读 `modem-failure-0250.txt`、`ims-after-81voltd-restart.txt`、`sms-diag-noims.txt`：

- 停掉的 81voltd 开的 IMS 承载一直连着（81voltd 自己写明的问题，[39](39-oneplus-6t.md) §11.1）。网络那边这部手机的 IMS PDN 还在、还算 IMS 注册着，短信照旧往 IMS 上发，基带的 WMS 一条也没收到（那 5 分钟的 DEBUG 里没有一条 WMS 消息）。基带是联合附着的（`ue-mode csps-1`，LTE 的域是 `cs-ps`），SGs 那一路本来是通的；ModemManager 的 WMS 设置和短信路由和走不走 IMS 无关，Kario 那边不用改。
- 再起来的 81voltd 要 IMS 承载，基带用它那条 profile 的 IPv4v6 去连：IPv4 那一半被网络拒（`pdn-ipv4-call-disallowed`，中国移动的 IMS 只给 IPv6，日志里的 `Ipv6OnlyAllowed` 就是这个），IPv6 那一半被基带拒（`call-already-present`：旧承载还连着）。所以不用在 Kario 里改 IMS 接入点的 IP 类型，要的是把旧承载删掉。
- 02:50:50 的 `rebooting now` 是 02:50:49 那次 SSH 里的 `Modem.Reset`（`mmcli -r` 之类）：ModemManager 让基带进 offline 再 reset，6T 的主线内核不重启基带的处理器，基带停在 offline。02:52:38 ModemManager 重启以后，每次 `Enable` 都回 `Retry: Invalid transition`，telephonyd 退避到 600 秒一直再要，只有重启手机能救。
- 81voltd 02:52:38 的崩溃（`qvd-connection.c:201` 的断言）：81voltd 停掉的连接已经释放，它挂在承载上的信号处理函数还在（承载多拿了一个引用，比连接活得久），ModemManager 退出、名字没了的时候 GDBus 拿释放了的内存调它；和 IP 类型无关。

现在：

- 81voltd 打 kario-bsp 的两个补丁（`meta-kario-qcom/recipes-bsp/81voltd/files/0001-…`、`0002-…`）：连接放掉承载之前先断开挂在承载上的信号；承载或基带对象没了，连接就结束（基带还要着的，发一次没有地址的 Connection Changed），基带回来以后下一次 Start Connection 再开承载；ModemManager 拒了 Connect 就记下原因，5 秒后再连，每次等两倍、最长 120 秒，直到基带 Stop 掉这条连接，日志是 `Failed to connect <承载> (IPv6): <原因>; trying again in 5 s`。对着模拟的 ModemManager 测过（AddressSanitizer，旧代码在同样几步上崩在 `qvd-connection.c:201`），**未上真机**。
- 81voltd 的单元多一个 drop-in `phone-ims-bearers.conf`（telephonyd 的配方装）：81voltd 停掉、崩溃、重启之前，`/usr/libexec/phone-telephonyd/ims-bearers-release` 经 ModemManager 删掉它留下的承载（带配置号的、类型 `ims`、`emergency` 的、APN 是 `ims`、`sos` 的；telephonyd 的数据、彩信承载不动），每个一行 `ims-bearers-release: deleted <承载> (apn …, profile …, connected …)`。
- telephonyd 的 `Enable` 连着三次被拒为 `Retry`（基带在 offline）时，写 `/run/phone/telephony/modem-restart`；root 的 `phone-modem-restart.path` 让 `phone-modem-restart.service` 重启基带的处理器（remoteproc 先 stop 再 start）。离上次至少 10 分钟才再要，之后每次等两倍、最长 2 小时（[04](04-ui-language-telephonyd.md) ModemManager 一节「射频与移动数据」）。

- 准备：合入这一项以后构建的整机镜像；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）或串口的 root shell；第二部手机 B；`mmcli -m any` 是 `registered`、`lte`，`/usr/libexec/phone-telephonyd/ims-status` 是 `registered`。
- 跑：
  0. 装上了没有：`systemctl cat 81voltd | grep ExecStopPost` 应该打出 `ExecStopPost=-+/usr/libexec/phone-telephonyd/ims-bearers-release`；`systemctl is-enabled phone-modem-restart.path` 是 `enabled`；`journalctl -b -u phone-telephonyd --no-pager | grep 'restarted through'` 有 `a modem held offline restarted through /run/phone/telephony/modem-restart`。
  1. 记下承载：`mmcli -m any --list-bearers`，每一个 `mmcli -b <号> | grep -E 'apn|connected|profile|interface'`。应该：一个 `apn: ims`、`profile id` 有数的（81voltd 的），一个 `cmnet` 的（数据）。
  2. 停 81voltd：`systemctl stop 81voltd`。应该：`journalctl -u 81voltd -n 20 --no-pager | grep ims-bearers-release` 每个 IMS 承载一行 `deleted …`；`mmcli -m any --list-bearers` 里 IMS 的没了，数据的还在，`ping -c 3 223.5.5.5` 通；一分钟内 `ims-status` 不再是 `registered`。
  3. 关着 IMS 收短信：停了至少 2 分钟以后 `phone-sms-diag -o /var/lib/phone/smsd/sms-diag-noims-019b.txt`，看到 `>>> send a text to this phone now` 时用 B 发一条，记下时刻。应该：一分钟内收到；报告那一分钟里是 `new MT message stored in <sm|me> at index N`，不带 `over IMS`（经 SGs 来的），telephonyd 有 `sms … in: received`。没收到：再等 5 分钟看到没到，再开关一次飞行模式看到没到，都记下。第 019b 轮：5 分钟没到，开关飞行模式以后才到；原因和下一轮的做法见 §14.165。
  4. 关着 IMS 发短信：短信应用给 B 发一条「019b」。应该：两分钟内 `sent`、B 收到；`journalctl -b -u phone-telephonyd --no-pager | grep 'not sent'` 没有新的。第 019b 轮：两条都 `sent`，B 先收到第二条；下一轮照 §14.165 第 3 步。
  5. `systemctl start 81voltd`。应该：一分钟内 `ims-status` 是 `registered`；`journalctl -b -u ModemManager --since -3min --no-pager | grep -E 'call-already-present|Ipv6OnlyAllowed|disallowed'` 没有；B 再发一条，收到。
  6. 81voltd 崩溃的那一路：`systemctl kill -s ABRT 81voltd`（它 5 秒后自己起来）。应该：`journalctl -u 81voltd -n 40 --no-pager | grep ims-bearers-release` 有 `deleted …`，一分钟内 IMS 又是 `registered`。`systemctl restart 81voltd` 也一样。`journalctl -b -u 81voltd --no-pager | grep -E 'code=(dumped|killed)'` 只多这一步自己的那一行（`status=6/ABRT`），之后不再添；`systemctl restart 81voltd` 一行也不添。镜像里故意没有 systemd-coredump，也就没有 `coredumpctl`（报告 019b：`not found`）：核心文件里有号码、短信和 IMSI（`phone-system.conf`），崩溃只看日志的这一行。
  7. 手动要一次基带重启：`systemctl start phone-modem-restart`。应该：`journalctl -u phone-modem-restart -n 10 --no-pager` 有 `modem-restart: 4080000.remoteproc (qcom,sdm845-mss-pil) is running: restarting it` 和 `… is running`；`mmcli -L` 里基带没了又回来（几十秒），一分钟内 `registered`，两分钟内 IMS `registered`。记下 `dmesg | grep -i -E 'remoteproc|q6v5|mss|ipa' | tail -30`。`journalctl -u 81voltd --since -5min --no-pager | grep -E 'code=(dumped|killed)'` 没有；ModemManager 去掉又加回基带时，`journalctl -u 81voltd --since -5min --no-pager | grep -E 'QRTR modem (removed|detected)'` 依次有 `ModemManager QRTR modem removed` 和 `New ModemManager QRTR modem detected`。
  8. 基带停在 offline（报告 019 的那一次；只在这一步用 `mmcli -r`）：`mmcli -m any -r`，等 2 分钟，记下 `mmcli -m any | grep -E 'state|power'`（ModemManager 这时还当基带启用着，telephonyd 不管它，看它说什么）；再 `systemctl restart ModemManager`。应该：`journalctl -u 81voltd --since -5min --no-pager | grep -E 'code=(dumped|killed)|assertion failed'` 没有（报告 019 就是在这里崩的）；telephonyd 的日志依次有 `cannot enable the modem: Retry: Invalid transition; trying again in 5 s`、`… 10 s`、`… 20 s`，接着 `the modem stays offline (Retry: Invalid transition, 3 times in a row): asking for its restart (/run/phone/telephony/modem-restart), again in 10 min at the soonest`；`journalctl -u phone-modem-restart` 有 `modem-restart: asked: …` 和 `restarting it`；两分钟内 `registered`、IMS `registered`。没回来：交上 `cat /sys/class/remoteproc/*/name /sys/class/remoteproc/*/state`、`dmesg | grep -i -E 'remoteproc|q6v5|mss'`、telephonyd 和 `phone-modem-restart` 的日志，再重启手机。
- 记到：本节；§14.66 第 3 步（关着 IMS 时短信到没到、经不经 IMS）；第 6、7、8 步日志里 `code=(dumped|killed)` 的那几行；[39](39-oneplus-6t.md) §11.1 81voltd 那一条和 [04](04-ui-language-telephonyd.md) ModemManager 一节的「**未上真机**」；中文和英文一起改。第 3 步没收到：交上报告，SGs 那一路要看网络和基带的设置（下一步再查）。第 8 步 `mmcli -m any` 在 ModemManager 重启前说的也记下：说 `enabled`、`searching` 时 telephonyd 认不出这样的基带（只有 ModemManager 重启或重新探测以后才认得出）。
- 不要：除了第 8 步用 `mmcli -r`、`mmcli --reset`（6T 上它让基带停在 offline，以前只有重启手机能救）；在跟别人的正经电话里试；贴号码和内容。

### 14.146 蓝牙耳机：配对、放音乐、断开（第 019b 轮；2026-12-23；单元测试 ✓，QEMU 上只有 bluealsa 起来的用例；**未上真机**）

[20](20-audio.md) §12.5：手机经 bluealsa（bluez-alsa）当 A2DP 的发送端（只有 SBC），phone-audiod 从 bluealsa 知道连着的耳机，报成一个蓝牙输出：媒体、音乐走它，铃声和通知在扬声器和它上一起响，通话不走它（HFP **未实现**，[20](20-audio.md) §12.8）。QEMU 上只看过 bluealsa 起来、手机的适配器提供 A2DP 的音源（[13](13-prototype.md)「蓝牙耳机的声音」），真的耳机一次都没连过。

- 准备：装着第 019b 轮开发镜像的 6T（[47](47-6t-checklist-part1.md) §14.16），镜像是这一改合进去以后构建的：`ssh root@172.16.42.1 'systemctl is-active bluealsa; command -v bluealsa-cli'` 打出 `active` 和 `/usr/bin/bluealsa-cli`（没有 `bluealsa-cli`：镜像更早，或者是接了 `yocto/kas/no-bluetooth-audio.yml` 构建的，这一项跑不了）。一副这时没和别的手机连着的蓝牙耳机（A2DP；带麦克风的更好，看通话不跟过去）；配好的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.7）或触摸屏；「音乐」里有几首能放的；另一部能打进来的手机（第 4 步）；20 分钟。
- 跑：
  1. 耳机进配对模式。手机：设置 › 蓝牙，搜索，选这副耳机配对（耳机一般不要配对码；Settings 配好以后自己连上它）。
  2. 电脑上：

     ```
     ssh root@172.16.42.1 'bluealsa-cli list-pcms; journalctl -b -u phone-audiod | grep -E "Bluetooth|output bt:" | tail -n 10'
     ```

     再跑自测的那个用例：`$W --only '^蓝牙耳机的声音' selftest collect`，在结果目录里 `grep -a -E 'PASS  |FAIL  |SKIP  |PHONE-BT-AUDIO' selftest.log`。
  3. 打开「音乐」放一首。看提示条、选项菜单里的「音频输出：…」（[20](20-audio.md) §12.3），打开它看列表；按音量键加减几下。
  4. 音乐放着，让另一部手机打进来；响几声以后接起，说几句，挂断。
  5. 关掉耳机（或在设置 › 蓝牙里断开它）。再在「音乐」里放。
  6. 重新打开耳机，等它连回来（配对时手机信任了它），再放一首。
  7. `ssh root@172.16.42.1 'journalctl -b -u bluealsa | tail -n 20; systemctl show -p NRestarts bluealsa; journalctl -b -u phone-audiod | grep -E "Bluetooth|bt:" | tail -n 10'`
  8. 耳机的按键（2026-12-25 加的，[20](20-audio.md) §12.4、§4.1；镜像要在 wt-btavrcpvolume 合进去以后构建，`ssh root@172.16.42.1 'grep -c a2dp-volume /usr/lib/systemd/system/bluealsa.service'` 打出 `1`）：耳机连着、音乐在耳机里放着（第 6 步之后），屏幕亮着、没锁：按耳机上的音量加三下、减两下（每下隔一秒以上），再按手机的音量加一下；按耳机的播放 / 暂停一下，两秒后再按一下；耳机有切歌键的话按一下下一首。然后按电源键关屏幕，等锁屏（有 PIN 时）以后屏幕关着按耳机的播放 / 暂停一下、两秒后再按一下，再按耳机的音量减一下。电脑上：

     ```
     ssh root@172.16.42.1 'journalctl -b -u phone-audiod | grep -E "volume of its own|set its volume|volume of Bluetooth headset" | tail -n 10; grep -E "AVRCP|headset set media|screen stays off|remote control" /run/phone/shell.log | tail -n 20; bluealsa-cli info /org/bluealsa/hci0/dev_<…>/a2dpsrc/sink | grep -i volume'
     ```
- 应该：
  - 第 2 步：`list-pcms` 打出一行 `/org/bluealsa/hci0/dev_<地址>/a2dpsrc/sink`；audiod 的日志里有 `Bluetooth headset <地址> "<耳机的名字>" over A2DP (SBC)` 和 `output bt:<地址> (bluetooth "<耳机的名字>") connected: media plays on bt:<地址>`；自测的用例 `PASS`，前面一行 `PHONE-BT-AUDIO: hci0 offers A2DP's source (bluealsa)`。
  - 第 3 步：声音只在耳机里，扬声器不响；提示条「正在 <耳机的名字> 上播放」，选项菜单里「音频输出：<耳机的名字>」，列表里它后面是「· 使用中」；名字和设置 › 蓝牙里的一样。音量键改的是耳机里的音量（耳机自己的音量键见第 8 步）。没有爆音、断续（SBC 在 6T 的小核上编码的花费没量过）。
  - 第 4 步：铃声在扬声器和耳机里一起响，音乐停下；接起后通话在听筒里，不在耳机里（蓝牙的通话**未实现**）；挂断后音乐不自己接着放。
  - 第 5 步：音乐马上暂停，提示条「<耳机的名字> 已断开，已暂停」；再放就从扬声器出。日志 `output bt:<地址> disconnected (media paused: true)`。
  - 第 6 步：耳机连回来，音乐不自己放；再放在耳机里。
  - 第 7 步：bluealsa 没有报错，`NRestarts=0`。
  - 第 8 步：耳机支持 AVRCP 的绝对音量时，audiod 的日志里有一行 `Bluetooth headset bt:<地址> has a volume of its own (<n> of 127)`（连上时，或者第一次按它的音量键时），之后耳机的每一下有一行 `set its volume to <n> of 127`；每一下手机上有提示条「媒体音量 <百分比>% · <耳机的名字>」（屏幕关着时看不到），按手机的音量键接着从那个百分比加一档，耳机里的音量也跟着变，没有忽大忽小、来回跳；`bluealsa-cli info` 的 `Volume` 和最后的提示条一致（127 是 100%），`SoftVolume` 是 `false`。不支持的耳机：没有这几行，耳机的音量键只改耳机自己的，Kario 的提示条不动，手机的音量键照常（在混音器里调）。按键：Shell 的日志里有 `input: "<耳机的名字> (AVRCP)" is a headset's buttons`；播放 / 暂停每按一下音乐停一下、放一下，下一首换歌；屏幕关着、锁着时也一样，屏幕一直不亮（日志 `screen stays off: playpause pressed`），没有「这个键盘是在手机锁着时插上的…」；屏幕关着时耳机的音量减也调媒体音量，屏幕不亮。耳机按了别的键时日志里有 `dropped (a headset's remote control)`，什么都不发生。
- 不对时：第 8 步耳机的音量键 Kario 一直没反应：`busctl introspect org.bluez /org/bluez/hci0/dev_<…>/fd<n>`（看 `MediaTransport1` 有没有 `Volume`），`journalctl -b -u bluealsa | grep -i volume | tail`，抄下；按键没反应：`grep -E "input:" /run/phone/shell.log | tail -n 20`，抄下耳机的那几行；那里没有耳机的行时再抄 `ls -l /dev/uinput` 和 `journalctl -b -u bluetooth | grep -iE "uinput|input device"`（BlueZ 经 uinput 把耳机的按键做成输入设备，内核要有它）。第 2 步 `list-pcms` 是空的：`busctl get-property org.bluez /org/bluez/hci0/dev_<地址，冒号换成下划线> org.bluez.Device1 Connected` 和 `... UUIDs`（要有 `0000110b-…`，耳机的 A2DP 接收端），`journalctl -b -u bluetooth -u bluealsa | tail -n 40`，都抄下。有 PCM 没声音：`journalctl -b -u phone-audiod | tail -n 40`（耳机的 aplay 写不进去时有它的错误），`bluealsa-cli info /org/bluealsa/hci0/dev_<…>/a2dpsrc/sink`（`Running`、`Codec`、`Volume`），抄下。
- 记到：本节（日期、镜像、耳机的型号、每步看到的）；[20](20-audio.md) 的状态行和 §12.5「蓝牙耳机（A2DP）」一行的「**未上真机**」，§12.4「蓝牙耳机的绝对音量」、§4.1「蓝牙耳机的按键」的「**未上真机**」，§12.8 里耳机的音量和按键那一条换成看到的；[39](39-oneplus-6t.md) §8 的蓝牙一行；中文和英文一起改。
- 不要：把耳机的地址抄进文档（写 `<地址>`）；在耳机还连着别的手机时测（它会连回那部）。

### 14.147 开机时没有记录地复位（019b、019c），有两种：约 15 秒的那种基本避开了（cdsp 不启动，内核加固的两样在开机时关掉），基带起来约 1 秒后的那种多半也避开了（Wi-Fi 固件的内存挪开了）（报告 019 §3.2、019b ★1、019c-bootloop、019c-fix 到 019c-fix9；2026-12-28；宿主机测试 ✓；挪开以前只进内存 137 次开机：早的最多 1 次，晚的 10 次；**没刷过、没冷开机过**）

报告 019 §3.2 第 3 步：不带闭源固件的镜像（§14.135）上 cdsp 是 `offline`，内核说 `qcom_q6v5_pas remoteproc-cdsp: segment outside memory range` → `remoteproc remoteproc1: can't start rproc cdsp: -22`；基带、adsp、slpi 都起来了。`modem` 分区里的 CDSP 固件是 OxygenOS 11 的 CDSP.HT.1.1-00121，它的段从 0x95d00000 排到 0x96600000，一共 9 MiB；6T 的设备树用的是 `sdm845.dtsi` 给 CDSP 留的 8 MiB（`cdsp@95d00000`），最后一段放不下。固件包里的 CDSP.HT.1.1-00068 正好 8 MiB，所以带固件包的镜像以前起得来。019b 的内核多了一个上游的补丁（已送审，两位评审过）：CDSP 的区域是 9 MiB，后面 MBA、SLPI、SPSS 的区域各往上挪 1 MiB，和 OnePlus 自己 Android 11 的内核一样；两种固件都放得下。Kario 现在没有东西用 CDSP（没有 FastRPC 的用户空间），内核只是把它起起来，它就睡着；这一项是为了日志干净，也为了以后的功能能用它。

报告 019b ★1：带这个补丁的 019b 开发镜像和用户镜像在 12 次开机里有 11 次，在 cdsp 上电那一刻整机复位（`console-ramoops` 最后一行是 `remoteproc remoteproc1: powering up cdsp`，没有 panic；PMIC `warm; on: hard-reset,pon1; off: ps-hold`），ABL 用完 7 次尝试后停在 fastboot。所以 019c 的内核去掉了这个补丁：CDSP、MBA、SLPI、SPSS 的区域回到 019 的布局，cdsp 和 019 一样起不来（`segment outside memory range`），基带、adsp、slpi 照旧。

报告 019c-bootloop：019c 还是这样，刷完以后 3 次开机失败，第 4 次才起来。019c 的设备树和 019 的逐字节相同，019 却开得起来，所以 8 MiB、9 MiB 的布局不是（唯一的）原因。留下的三份崩溃记录停在不同的地方：019b 一份停在 `powering up cdsp`（CDSP 的固件还没交给 TrustZone），一份停在 `IPA driver initialized`（一个协处理器都还没注册），019c 的一份停在 CDSP 开始加载以后约 0.1 秒；基带的 MBA 三次都还没加载。三份里都正在做的是 IPA 固件的加载。

CDSP 的固件放不进 8 MiB，驱动却是先把整个 9 MiB 告诉 TrustZone、再发现放不下的，出错以后也不收回；Kario 又不用 CDSP。所以 6T 的设备树现在不启动它（kario-bsp 0013：`cdsp_pas` 是 `disabled`），内核不再为它调用 TrustZone。

报告 019c-fix（2026-12-28，都只进内存，都不启动 CDSP）：只关 CDSP 的镜像第 1 次就复位，所以不是 CDSP；命令行再加 `hardened_usercopy=off init_on_alloc=0`，5 次都起来；两样都开着、不加载 IPA 的驱动，5 次也都起来。那天早上刷在分区里的 019c 自己又失败了 3 次、起来 1 次，多留下两份崩溃记录：一份停在 ADSP 开始加载以后（`cs_system_cfg …`），一份停在 `IPA driver setup completed successfully` **以后**，所以也不是 IPA 自己的加载卡住。

报告 019c-fix2 到 019c-fix4（2026-12-28，都只进内存，都不启动 CDSP）分出了**两种复位**：

- 早的：驱动开始加载以后 0.3 秒以内（内核第 13 到 15 秒），就是上面说的那些。`init_on_alloc=0` 的 66 次开机里最多一次：第 019c-fix2 轮的 `again-nohard-5` 没有留下日志，串口出现 11 秒后消失，和早的那种（10 秒）接近，不像晚的（14 到 16 秒）。
- 晚的：基带起来以后约 1 秒停住，再过约 6 秒整机复位。到第 019c-fix7 轮一共 137 次里 10 次：前 47 次里 5 次，第 019c-fix4 到 019c-fix7 轮依次是 19 次里 0 次、37 次里 2 次、27 次里 2 次、7 次里 1 次（第 019c-fix7 轮还有 1 次没出现 USB 控制台，也没有日志，说不上是哪种）。和 CDSP、和下面那两个词都无关。019 有没有也不知道：它 12 次开机没有失败，这样的比例下有四成的机会。
  - **停在哪里**：六次留下了日志，都停在 ath10k 和基带的 Wi-Fi 固件握手、用 `qcom_scm_assign_mem` 把它的内存（MSA）交给基带的那一刻；134 次好的开机接着都有 `qmi chip_id` 那一行，这六次都没有。
  - **是 TrustZone 停的机**：2026-12-01 的转储里有它自己的日志（§14.64），在基带的内存里（0x92adf300）截住一次安全违规，然后 `Fatal Error: NOC_ERROR`；对到内核的时钟是第 15.732 秒，正是交内存的时候。日志经 USB 送出来的五次，从串口消失往回数 5.9 秒，也都落在交内存的前后 15 毫秒以内。ADSP 和基带接着报的 `fatal error`、`watchdog received` 是它带出来的，不是原因；有两次（`noalloc-4`、第 019c-fix7 轮的 `power-7`）Linux 又照常跑了 5 秒多，到时候照样复位。
  - **原因**：`sdm845.dtsi` 把这块内存放在 0x8df00000，上面紧挨着基带的（0x8e000000），两块都归基带用。高通 2017 年给 Wi-Fi 驱动的一个提交写明了会怎样：挨在一起的保护区，TrustZone 会并成一组，这期间基带碰不到自己的内存，片上总线报错（[icnss 的提交](https://github.com/LineageOS/android_kernel_oneplus_msm8998/commit/0f785763a6dee3c498e549ec712c42d0c16c21f6)）。被拒绝的地址正是基带自己的数据段，时间正是交内存的时候，都对得上。高通 2017 年 8 月在 SDM845 上把它放在同一个位置（ADSP 和基带中间，[提交](https://github.com/raphaelthegreat/android_kernel_nokia_sdm710/commit/8b58ae9058f266435ee86553683c1cee1b40f77d)），两周后因为不稳定撤回（[提交](https://android.googlesource.com/kernel/msm/+/5943989)）；OnePlus 自己 Android 11 的内核留着 0x8df00000 不用，MSA 另外分配。主线 2019 年 2 月才把它挪到这里（a23b5378b26c），同年 11 月为类似的死机加了 20 毫秒的等待（b70b3a36ec33），治不了根。下面挨着 ADSP 的那一头没有关系：高通在别的芯片上让它挨着视频和 CDSP 的内存。发出那次访问的多半是基带自己，记录里只有路由号，要高通的表才查得出。
  - **修法**：kario-bsp 0015 只改设备树，把 MSA 挪到 0xac800000，两头各留一页不用，老地方留着不用。第 019c-fix9 轮反复重启基带，每次重启都重新交一次内存：内存在老地方，第 17 次重启手机就冻了；内存在新地方，两次开机重启 121 次，一次没冻。第 019c-fix8 轮的循环等错了一行（驱动只在第一次启动时打 `qmi chip_id`），没跑成；它在新地方 4 次开机交了 8 次内存，也没冻。刷进去以后正常开机的次数还要数（第 4 步）。
  - **查过、不是的**：交内存以前等得太短（不等 6 次冻 1 次，等 200 毫秒 21 次冻 1 次）；Wi-Fi 芯片上电太晚（OnePlus 的驱动在握手以前上电，ath10k 从 v5.12 起等固件就绪才上；第 019c-fix7 轮改成先上电，`power-7` 交内存的时候芯片已经有电二十几毫秒，照样冻住）。给 TrustZone 的缓冲区单独留内存、不进深度空闲、换回 019 的内核，各有 1 次失败，次数太少，说明不了什么。

早的那种，最可能的原因（**没有证实**）：`init_on_alloc=1` 在 `qcom_scm` 把固件的元数据交给 TrustZone 以前，经内核带缓存的映射多写了一遍那块缓冲区，缓存行留了下来；TrustZone 保护着它的时候缓存一碰，整机就复位（[24](24-sku-framework.md) §8.10.8 步骤 3，kario-bsp 的 README「The kernel's hardening」）。不加载 IPA 的 5 次都没事，不算反证：早的那种留下的五份内核日志都停在 IPA 驱动起来以后 150 毫秒以内，正是 IPA 的固件交给 TrustZone 的时候，不加载它就少交一次。停手机的多半也是 TrustZone：日志停住以后 USB 串口还在，约 6 秒后整机才复位，和晚的那种一样。IPA 要留着：移动数据走它。所以 6T 的命令行现在带这两个词（kario-bsp 的 `oneplus-fajita.conf`）；第 019c-fix2 轮分开试过：只关 `hardened_usercopy` 第 1 次就复位，只关 `init_on_alloc` 的 4 次没有早的复位，所以 `hardened_usercopy=off` 多半用不着，等晚的那种确认没了再拿掉。下面的步骤是带 0013、0015 和这两个词的镜像的。

- 准备：装着带 0013、0015 和那两个词的开发镜像的 6T，镜像是用默认的 kas 构建的（没加 `fajita-closedfw.yml`；`cat /sys/module/firmware_class/parameters/path` 打出 `/run/phone-firmware/lib`）；两个槽上都是 OxygenOS 11.1.2.2；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7），第 1–3 步在一次登录里做；第 4 步 20 分钟。
- 跑：
  1. 开机以后尽早（内核的日志会转走）：

     ```
     s=$(tr ' ' '\n' < /proc/cmdline | sed -n 's/^androidboot.slot_suffix=//p'); echo "slot $s"
     tr -d '\0' < /proc/device-tree/remoteproc-cdsp/status; echo
     grep -o -e hardened_usercopy=off -e init_on_alloc=0 /proc/cmdline; dmesg | grep 'mem auto-init'
     dmesg | grep -e 'reserved mem: 0x0000000095d' -e 'reserved mem: 0x000000009[67]' -e cdsp
     dmesg | grep -e 'reserved mem.*wlan' -e 'qmi chip_id'
     ```

  2. 各个协处理器：

     ```
     for r in /sys/class/remoteproc/remoteproc*; do echo "$r $(cat $r/name) $(cat $r/firmware) $(cat $r/state)"; done
     ```

  3. 过 5 分钟（手机不用动）：

     ```
     for r in /sys/class/remoteproc/remoteproc*; do echo "$r $(cat $r/name) $(cat $r/state)"; done
     dmesg | grep -i -e 'crash detected' -e 'fatal error' -e 'cdsp' | tail -n 10
     ```

  4. 开机稳不稳：10 次冷开机（电源菜单「关机」，黑屏后按住电源键开机）和 10 次 `systemctl reboot`，每次记下从按键到锁屏的秒数；每次起来后 `phone-lastboot show | head -n 3; journalctl --list-boots | tail -n 4`。

- 应该：
  - 第 1 步：`disabled`；两个词都在，`mem auto-init` 那一行是 `heap alloc:off`；四块保留内存和 019 一样：`OF: reserved mem: 0x0000000095d00000..0x00000000964fffff (8192 KiB) nomap non-reusable cdsp@95d00000`、`0x0000000096500000..0x00000000966fffff (2048 KiB) … mba@96500000`、`0x0000000096700000..0x0000000097afffff (20480 KiB) … slpi@96700000`、`0x0000000097b00000..0x0000000097bfffff (1024 KiB) … spss@97b00000`；带 `cdsp` 的只有 `cdsp@95d00000` 这一行，没有 `powering up cdsp`、`segment outside memory range`。`wlan` 的四行是 `wlan-fw@8df00000`、`wlan-msa-guard@ac7ff000`、`wlan-msa@ac800000`（1024 KiB）和 `wlan-msa-guard@ac900000`；有 `qmi chip_id`。
  - 第 2 步：没有 cdsp 这一个；基带（`4080000.remoteproc`）、adsp、slpi 都是 `running`。
  - 第 3 步：基带、adsp、slpi 还是 `running`；没有 `crash detected`、`fatal error`。
  - 第 4 步（晚的那种要是还有，20 次里会有一两次复位；记是第几次、从按键起第几秒）：20 次都起来，没有一次停在 bring-up 的 USB 控制台后重启、没有一次掉进 fastboot；每次的 `last restart` 都带 `shut down to`（冷开机后 `power off`，重启后 `restart`），`journalctl --list-boots` 每次只多一行。只看 `normal` 不够：019c 复位以后也写 `last restart: normal (boot no record …)`。
- 不对时：
  - 第 1 步是 `okay`，或者有 `powering up cdsp`：启动镜像没有 0013，换一个再来。`heap alloc:on`：没有那两个词，这样的镜像多半开不了机。
  - 第 4 步有一次又是一轮轮重启：抄下 `/var/lib/phone/crashes/` 里最新的 `console-ramoops-0` 的最后 60 行和 `phone-lastboot show`，交给负责人：停在第 13 到 15 秒的是早的那种，加固的两样关了不该再有；再晚、日志里没有 `qmi chip_id` 的是晚的那种，那就是把内存挪开还不够。
  - slpi 或者基带不是 `running`：抄下第 2 步的输出和 `dmesg | grep -i -e slpi -e 4080000 -e mba -e scm | tail -n 30`，交给负责人。
- 记到：本节（日期、镜像、第 1–4 步的输出和秒数）；§14.135 第 3 步；中文和英文一起改。
- 不要：把 `cdsp.*` 拷出手机、放进仓库或者发给别人（它们是 `CLOSED` 的）；挂分区时去掉 `ro`。

### 14.148 从底边往上划回待机、划上去停住开最近任务（机主在 019 上的发现；2026-12-23，第 019b 轮没做成，2026-12-27 第 019c 轮修了；单元测试 ✓；**未上真机**）

机主在 019 镜像上（2026-12-23 14:24）：没有像安卓那样上划让程序进后台。现在有触摸屏的 SKU 上，从屏幕底边（软键栏那一条，20 个逻辑像素，6T 上约 5.6 mm，或者它下面黑的那一条）往上划至少 48 个逻辑像素（约 13 mm），或往上快快一甩至少 24 个（约 7 mm），回到待机界面，前台的应用进后台，和挂断键一样不结束、页面留着；往上划够了停住 300 ms 开最近任务；这一页朝屏幕下方正中缩小淡出，不是往右推走；应用、网页、全屏的页面都拦不住（[10](10-keyboard-interaction-model.md) §2.1，[37](37-motion.md) §3「从底边上划回待机」）。Shell 在松手或停住时认手势，页面不跟着手指缩（**未实现**）。要看的：起点和距离在真手上顺不顺手，误触多不多，动画对不对。

第 019b 轮（019b 报告 §8）：机主自己试，「上滑回到主界面也没有实现」；那一轮的 Shell 日志里只有从正文起的划动（返回），一行 `from the soft` 都没有。原因：6T 的面板是 1080×2340，画面只用中间的 2180 行，上下各留 80 行黑的（刘海和圆角，SKU 的 `inset`），软键栏画在下面黑的那 80 行（约 5 mm）上面；触摸屏却盖满整块面板（`/run/phone/gui.log` 的 `phone-paint: touchscreen Synaptics S3706B: x 0..1079, y 0..2339 on a 1080x2340 panel`）。拇指从玻璃的最下边往上划，落在黑的那几行上，以前 phone-paint 不跟落在画面外的手指：这一划它一报都不发，Shell 什么都不知道，日志里也什么都没有。现在落在黑的那几行上的手指算在画面的底边上（落在上面黑的那几行上的算在顶边：往下拉照旧开通知中心），Shell 照从软键栏起的划动认：往上划回待机，停住开最近任务；在黑的那几行上点一下、按住什么都不做，不按软键、不出选项菜单，通话里也不挂断（[23](23-renderer-protocol.md) §3 `hit` 的 `inset`，[10](10-keyboard-interaction-model.md) §2.1）。距离从画面的底边算起，在黑的那几行上走的不算：从玻璃的最下边起要划约 18 mm（13 mm 加黑的那一条）。Rust 测试照 6T 的面板和触摸屏的范围放了一次从玻璃最下边起的上划（以前的代码上落下的那一报就丢了），Go 测试在 6T 的画面（240×484.4 个逻辑像素）上、在无头的 phone-paint 上各走一遍；**未上真机**。

- 准备：装着本轮开发镜像的 6T，镜像是合入这一项以后构建的；手机上有一张 SIM 卡，能打电话；电脑上 `ssh root@172.16.42.1`（[47](47-6t-checklist-part1.md) §14.1 的整机）；15 分钟。
- 跑（拇指，像平时单手拿着）：
  1. 设置 › 移动网络。拇指从玻璃的最下边（软键栏下面黑的那一条也是触摸屏，从那里起）往上划到屏幕中间，松手。
  2. 主菜单里再打开设置。
  3. 设置的第一页上，从软键栏上面约 1.5 cm 开始往上划到屏幕中间。
  4. 从软键栏往上只划约 5 mm 就松手；再从软键栏慢慢地（约一秒）往上划约 1 cm，松手；再点一下中间的软键；再点一下中间的软键下面黑的那一条（不碰画着的软键栏）；再在左软键下面黑的那一条上按住约一秒，松手。
  5. 返回到设置的第一页，从软键栏快快地往上一甩，约 1 cm，一碰就松手。
  6. 浏览器打开必应，从软键栏往上划到屏幕中间；再从主菜单打开浏览器。
  7. 图片里放一段视频，全屏放着时从玻璃的最下边往上划；再从主菜单打开图片。
  8. 设置里点左软键「选项」，菜单开着时从软键栏往上划到屏幕中间。
  9. 设置里从玻璃的最下边往上划到屏幕中间，手指停住不动约半秒，再松手。
  10. 打一个电话（打给自己的另一部手机），接通以后从软键栏往上划到屏幕中间；对着 6T 说几句话；再从主菜单打开电话，挂断。
  11. 待机界面上从软键栏往上划。
  12. 电脑上：`journalctl -u phone-display --no-pager | grep -e 'touch: swipe' -e 'touch: drag' | tail -n 20`。
- 应该：
  - 第 1 步：松手时这一页朝屏幕下方正中缩小、淡出，露出待机界面（像安卓上划回主屏），不是往右推走；第 2 步：还在「移动网络」那一页，没有转圈或空的骨架页（设置没有重新启动）。
  - 第 3 步：列表跟着手指滚，不回待机；第 4 步：两次都还在设置里，点中间的软键照旧是它；点、按住黑的那一条什么都不变（不进下一页，不出选项菜单）；第 5 步：回待机。
  - 第 6 步：回待机，网页没有跟着往上滚，再打开时还是那一页；第 7 步：回待机，和按挂断键时一样，再打开图片还在那段视频上；第 8 步：菜单关掉，回待机。
  - 第 9 步：手指停住时最近任务出来，设置在列表里，松手以后不再变。
  - 第 10 步：回待机，通话没断，对方听得到；第 11 步：什么也不变。
  - 第 12 步：第 1、5、6、7、8、10 步各一行 `touch: swipe … px in … ms from the …: home, <应用> in the background`（第 1、7 步是 `from the dark rows at the …`：手指落在黑的那一条上；第 8 步后面还有 `, 1 menus or dialogs closed`），第 4 步两行 `nothing (… px up at … px/s: too short or too slow)`、两行 `touch: tap … from the dark rows at the soft: nothing (off the frame)`，第 9 步一行 `touch: drag … from the dark rows at the soft: the task switcher, held`，第 11 步一行 `nothing (on the standby screen)`；第 3 步的那一行没有 `home`。
- 不对时：某一步没回待机，抄下第 12 步那一步的那一行（`from the` 后面是手指落在哪：`dark rows at the soft` 是软键栏下面黑的那一条，`soft` 是软键栏，`body` 是正文，说明手指落得太高），交给负责人；第 1 步什么都没发生、第 12 步也没有它的那一行（和 019b 一样），抄下 `grep 'phone-paint: touchscreen' /run/phone/gui.log`（应该是 `y 0..2339 on a 1080x2340 panel`），交上来；起点太窄（常常落在软键栏上面）、太宽（点软键时误回了待机），或 13 mm 太长、太短，写下来（`shell/touch.go` 的 `touchEdge`、`touchHome`、`touchFling`）。
- 记到：本节（日期、镜像、每一步对不对、第 12 步的日志）；[10](10-keyboard-interaction-model.md) §2.1 那一行、[37](37-motion.md) §3「从底边上划回待机」和 [14](14-tui-route-and-app-framework.md) §5「手势先归 Shell」的「**未上真机**」；中文和英文一起改。
- 不要：在跟别人的正经电话里试第 10 步；拨紧急号码；从屏幕左右边缘开始划（那是返回）。

### 14.149 浏览器开多个网页：在新网页打开、在「网页（N）」里换页和关掉、返回回到打开它的那页（负责人看 019 号镜像时问的；2026-12-23，第 019b 轮；宿主机测试和容器里的 WebKit ✓；**未上真机**）

负责人 2026-12-23 用 019 号镜像：「浏览器…是不是没办法打开多个网页」。现在浏览器能开多个网页（[14](14-tui-route-and-app-framework.md) §5「浏览器的多个网页」）：焦点在链接上时选项菜单第一项是「在新网页打开」；「网页（N）」列出开着的网页，OK 换过去，`D` 关掉；「新网页」带地址栏；一页退到它的第一项时返回键关掉它、回到打开它的那页。同时留着三页（不用重新载入），更早用的放掉，只记标题和地址，选它时重新载入。三页是在开发机的容器里按参考机的屏幕量的（每个哔哩哔哩手机网页约 300 MB）；6T 的屏幕大，每页也更大，这一项量 6T 上的数。焦点在链接上时按住 OK（Enter）也把它开在新网页里，短按照旧在这一页里打开；不接键盘时手指按住一个链接，焦点框先移到它上面、页面不跳走，再出选项菜单，菜单里就有「在新网页打开」（[14](14-tui-route-and-app-framework.md) §5「按住 OK 和长按链接」，2026-12-23 加的，**未上真机**）。

- 准备：装着合入这一项以后的整机镜像（带网页视图）的 6T，连着 Wi-Fi 或数据；和 6T 配好的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.11）；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）；15 分钟。
- 跑（第 1–6 步用蓝牙键盘）：
  1. 打开浏览器，地址栏输入 `m.bilibili.com` 按 OK，等页面画出来。方向键把焦点框移到一个视频的链接上，按 Tab（选项）：选项菜单第一项是「在新网页打开」，右边写「按住 OK」，按 OK。
  2. 新网页画出来以后按 Tab，按 `W`（「网页（2）」）：两行，各写标题和网站，新开的那行写「当前」、焦点在它上面。移到另一行按 OK。
  3. 按 Tab、`T`（「新网页」），输入 `cn.bing.com` 按 OK；再 Tab、`T`，输入 `m.baidu.com` 按 OK。每开一页以后在 SSH 里跑：

     ```
     pgrep -c -f WPEWebProcess
     g=$(find /sys/fs/cgroup -type d -name 'app-com.phone.browser.web-*.scope' | head -n 1); cat $g/memory.current $g/memory.peak $g/memory.max
     ```

  4. 在「网页（4）」里选第一行（B 站的首页），等它画出来；再选第二行（第 1 步开的那页）。
  5. 在第二行那页按 Esc（返回），直到它退到第一项以后再按一次。然后在「网页（N）」里把剩下的一页一页按 `D` 关掉。
  6. 在起始页打开 `m.bilibili.com`，方向键把焦点框移到一个视频的链接上，按住 Enter 一秒再松开。新网页画出来以后按 Esc 回去，在另一个视频的链接上短按 Enter。最后在「网页（N）」里按 `D` 关掉剩下的一页。
  7. 断开蓝牙键盘。打开浏览器，地址栏输入 `m.bilibili.com`，打开；手指按住页面上一个视频的链接不动，到选项菜单出来，记下里面的项，点「在新网页打开」。新网页画出来以后，手指按住页面上没有链接的地方，到选项菜单出来，记下里面的项，点「新网页」，输入 `cn.bing.com` 打开；再长按页面上没有链接的地方，点「网页（3）」，点 B 站首页那一行；最后长按没有链接的地方、点「网页（3）」，长按一行、点「关闭网页」，另外两行也一样。
  8. 框架里的链接（2026-12-25 加的，[14](14-tui-route-and-app-framework.md) §5「长按框架里的链接」）：地址栏打开 `http://127.0.0.1:8791/web-test/links/framed/`（带 `http://`），等标题栏写「Framed links: ready」。中间淡紫色的一块是另一个网站的框架。手指按住框架里的链接「One」不动，到选项菜单出来，点「在新网页打开」；新网页画出来以后按返回。再连上蓝牙键盘，方向键往下到「One」，按 Tab 看选项菜单，按 Esc 关掉菜单，再按住 Enter 一秒；新网页画出来以后按 Esc 回去。
- 应该：
  - 第 1 步：选项菜单的第一项是「在新网页打开」，右边写「按住 OK」；焦点不在链接上时没有这一项。新网页的标题栏先写「载入中 · …」，画出来的是那个视频的页。
  - 第 2 步：B 站的首页马上回来，焦点框还在刚才那个链接上，标题栏不写「载入中」（留着的页不重新载入）。
  - 第 3 步：`pgrep` 两次都打出 3（第四页开了以后，最早用的那页的网页进程退了）；`memory.peak` 一直小于 `memory.max`；`dmesg | grep -c 'Killed process'` 是 0。
  - 第 4 步：B 站的首页重新载入（标题栏先写「载入中 · …」，然后是页面的标题），载完后滚回第 1 步时的位置（§14.157）；第二行那页如果这时是最早用的，也一样。
  - 第 5 步：退到第一项以后再按 Esc，回到 B 站的首页（打开它的那页），不是回到起始页；最后一页关掉以后回到浏览器的起始页，选项菜单里没有「网页（N）」了。
  - 第 6 步：按着 Enter 时页面不动（焦点框画成按下的样子），按满约 0.6 秒视频的页开在新网页里（标题栏先写「载入中 · …」），松开以后不再打开别的；Esc 回到 B 站首页；短按 Enter 在这一页里打开另一个视频，「网页（N）」里还是一行。
  - 第 7 步：按住视频的链接时焦点框移到那个链接上，页面不跳走，选项菜单的第一项是「在新网页打开」，点了以后视频的页开在新网页里；按住没有链接的地方时菜单里没有这一项，有「网页（2）」「新网页」；换页、关页跟用键盘时一样。
  - 第 8 步：按住「One」时焦点框画在框架里的「One」上，页面不跳走、链接不打开；选项菜单的第一项是「在新网页打开」，点了以后新网页的标题栏写「网页 · Links」，返回回到「Framed links」那页。键盘上焦点行写「焦点：One」，选项菜单的第一项也是「在新网页打开」，右边写「按住 OK」；按住 Enter 也开出「Links」那页。
- 不对时：拍下屏幕，抄下第 3 步每次打出的数和 `grep -e 'web process ended' -e 'not reloaded' /run/phone/webview.log`，交给负责人。第 6 步按住 Enter 打开的是同一页、或者第 7 步按住链接时菜单里没有「在新网页打开」：抄下 `grep -e 'long press' -e 'no word on the long press' /run/phone/shell.log /run/phone/webview.log`，交给负责人。第 8 步菜单里没有「在新网页打开」：拍下屏幕，抄下 `grep -e 'long press' -e 'no frame said' /run/phone/shell.log /run/phone/webview.log`，交给负责人。三页时 `memory.peak` 就到了 `memory.max` 附近：把 `apps/browser/pages.go` 的 `livePages` 改成 2 的事交给负责人（[14](14-tui-route-and-app-framework.md) §5 写着为什么是三页）。
- 记到：本节（日期、镜像、第 3 步的数、第 7 步菜单里的项）；[14](14-tui-route-and-app-framework.md) §5「浏览器的多个网页」「按住 OK 和长按链接」「长按框架里的链接」、[22](22-developer-api.md) §3 的 `long-ok` 和 [19](19-core-apps.md) 浏览器那一行的「**未上真机**」；中文和英文一起改。
- 不要：登录自己的账号试；贴出屏幕上的个人信息。

### 14.150 选项行：按 OK 也在这一行旁边弹出它的值，日历、通讯录也这样选（报告 019 主人的反馈；2026-12-23，第 019b 轮；单元测试 ✓；**未上真机**）

报告 019（6T，2026-12-23 14:24）里主人说：「设置时弹出选项的设计不错，你可以适当推广」。以前只有点（手指、指针）才在这一行旁边弹出它的值，按 OK 是屏幕下方的选项菜单；现在 OK 也弹在旁边，菜单键才打开选项菜单。日历编辑页的「重复」「结束」「提醒」「第二个提醒」「时区」和通讯录新建联系人的「存到」也改成了这样的行（[22](22-developer-api.md) §9.7，[26](26-design-system.md) §9）。

- 准备：装着本轮开发镜像（合入这一项以后构建的）的 6T；配好对的蓝牙键盘（回车是 OK，Tab 是菜单键（左软键），Esc 是返回）；通讯录要有一本账号的通讯录（登录着 Kario 账号或 CardDAV 账号），「存到」才出现，没有就跳过第 4 步；10 分钟。
- 跑：
  1. 设置 › 键盘锁：焦点移到「自动锁定」，按回车。应该：值在这一行旁边弹出（和点一下一样：下面放得下就在下面，靠这一行右端，没有「选项」标题，页面不压暗），选着「✓ 关」；↓ 再回车选「15 秒」，那一行马上写「15 秒」；再按回车、Esc：什么也不改。
  2. 焦点还在这一行上，按 Tab：屏幕下方是选项菜单，标题「选项」，先是这一行的值，下面「本页」「系统」两组；Esc 关掉。把自动锁定改回「关」。
  3. 日历：月视图按 `1` 新建日程，打个标题，焦点移到「重复」按回车：值在这一行旁边，选着「✓ 不重复」；选「每周」，下面多出「结束」一行，写着「永不」。焦点移到「提醒」按回车：定时日程的提醒有 10 个值，另开一页「提醒」，「提前 10 分钟」打着勾、焦点在它上面；选「提前 30 分钟」回到编辑页，打的标题还在。把「全天」切成「是」：「提醒」只有 5 个值，回车弹在这一行旁边。用手指点「重复」一行：也弹在旁边。Esc 退出编辑页，不存。
  4. 通讯录：新建联系人，往下到「存到」按回车：几本通讯录和「只在手机上」在这一行旁边，选着默认的那一本，每项带着数字；按 `2` 直接选第二项，菜单关掉，那一行写新的那一本。不存。
  5. 拍照：第 1 步弹出的菜单、第 3 步「重复」的菜单各一张，看得清它贴着哪一行、有没有被屏幕底边或软键栏截掉。
- 应该：上面每一步写的；弹出的菜单里 ↑↓、回车、Esc 和以前的选项菜单一样；6T 的字体里「✓」显示得出来；菜单不盖住它那一行。
- 不对时：回车弹出的是屏幕下方带「选项」标题的菜单：镜像不是合入这一项以后的；菜单画到屏幕外面、盖住那一行或被截掉：照片交给负责人（phone-paint 的 `popover`）；第 3 步回到编辑页时标题没了：记下来交给负责人。
- 记到：本节（日期、镜像、每一步看到的、照片）；§14.44 第 7 步；[22](22-developer-api.md) §9.7、[26](26-design-system.md) §9、[28](28-battery.md) §11「设置」的「**未上真机**」；中文和英文一起改。
- 不要：在通讯录、日历里真的存测试的联系人和日程（会同步到账号上）。

### 14.151 设置的外观：主题和特效分开，页顶的预览框跟着焦点画（所有者看报告 019 的意见；2026-12-23，第 019b 轮；单元测试 ✓、开发机自测 ✓；**未上真机**）

所有者在报告 019（图 019）上说：设置主题时三种预设和主题是耦合的（选「经典」「缤纷」把挑好的主题换回深色，「极简」换成纯黑），要按文本界面的显示特点重新设计这里的组合，最好有一个预览框。改成：主题、强调色、特效、大字号、待机界面和图标各管各的；预设只剩特效的三档（无特效、部分特效、全部特效），选一档不动主题；外观页、特效页、待机界面和图标页的顶上有预览框，焦点停到一套主题或一档特效上时先画出它、下面写「「浅色」的样子：按 OK 使用」，按 OK 才换（[26](26-design-system.md) §8）。6T 的屏按 240×484 画（[24](24-sku-framework.md) §7.4），外观页一屏放得下。

- 准备：装着合入这一项以后构建的开发镜像的 6T；10 分钟。手机上还是 019 的镜像时，先在旧镜像上选预设「缤纷」，再把主题换成复古绿，然后再更新（看升级时每一项留不留）。6T 上做不了这一段、跳过：6T 的「更新」是 `fajita-flash.sh flash`，它重写 userdata，设置都不留（第 019b 轮发现）；升级时每一项留不留由单元测试 `TestAppearanceOldPresets`（`shell/`、`apps/settings/`）管，只在不重写 userdata 的更新上才看得到。
- 跑：
  1. 设置 › 显示与亮度 › 外观。看页顶的预览框：四小块（列表、弹出对话框、待机界面、主菜单），颜色和现在的界面一样，下面写着「现在就是这个样子」。
  2. ↓ 一行一行走过六套主题，不按 OK：每停一下，预览框换成那一套、下面写「「<主题>」的样子：按 OK 使用」，页面本身和状态栏不变；走回正在用的那一套，又写「现在就是这个样子」。再按住 ↓ 走一遍：预览框不卡、不闪，松手后画的是焦点所在的那一套。
  3. 停在浅色上按 OK：整个界面换成浅色，「主题之外」下面几行右边的字（强调色、特效、待机界面和图标）和换之前一样；对照刚才预览框里画的浅色和现在的界面，颜色是不是一样。
  4. 「特效」进特效页：三档，现在的那一档标着「当前」。焦点停在别的一档上：预览框中间那块的背后变模糊（部分特效、全部特效）或变暗（无特效），待机那块在全部特效时有动态壁纸的光；页上别的不变。选「全部特效」：提示每天约 2.8 mAh、待机界面每亮一小时约 17 mAh；退回外观页，主题还是浅色。
  5. 「待机界面和图标」：左右换时钟样式、图标样式，预览框里的待机界面和主菜单跟着换；按挂机键回待机界面，看真的待机界面和预览框画的是不是一样。
  6. 最后把主题、特效和样式换回原来的。
- 应该：在旧镜像上做过准备那一步的手机，更新以后主题是复古绿、强调色紫色、圆形图标、翻页卡片、动态壁纸，外观页上特效那一行写「全部特效」，样子和更新前一样；设置里再也没有「经典」「极简」「缤纷」。第 2 步每一套的预览框颜色和第 3 步换过去以后的界面一样（高对比度文字、粗体文字、颜色反转或校正开着时预览框不跟着，这是已知的，[26](26-design-system.md) §8.4）。焦点停下以后不到半秒预览框就换好。
- 不对时：同一套主题，拍下预览框和换过去以后的整屏，记下哪一块的颜色不一样；预览框不跟着焦点换：抄下 `journalctl -b | grep -i -e settings -e view | tail -n 20`；更新后哪一项变了：记下更新前选的和更新后看到的。
- 记到：本节（日期、镜像、每一步看到的）；[26](26-design-system.md) §8.4 和 §7「外观上真机」那一行的「**未上真机**」；中文和英文一起改。

### 14.152 B站手机网页的播控，按键放网页里的视频：点是触摸；OK、←、→、全屏、音量键（负责人试镜像 019；2026-12-23，第 019b 轮；宿主机测试 ✓；**未上真机**）

[14](14-tui-route-and-app-framework.md) §5「网页里的视频：播控」：负责人在 6T 上试镜像 019，浏览器放得出B站手机网页的视频，网页自己的播控（播放、暂停、进度、全屏）却不出来。B站的播放器只在视频的 `touchstart` 里显示播控；以前手指的点到网页是一次鼠标点击，网页收不到触摸事件。现在点先是触摸（触摸点 1），网页没拦下时 WebKit 再点击；按键也直接放视频：焦点框能停在视频上，OK 放、暂停，←、→ 退、进 10 秒，浏览器选项里的「全屏」（`z`）让视频占满网页，返回键先退出全屏；音量键照旧调媒体音量，网页拦不住。开发用的云主机在境外，B站给它的是境外版的页面，播放器的位置上是一层引导去装 App 的：真网页上的播控还没人看过，就在这一项里看。

- 准备：装着本轮开发镜像的 6T，镜像是合入这一项以后构建的：电脑上 `ssh root@172.16.42.1 "grep -a -c 'no video to show full screen' /usr/lib/phone/bin/phone-webview"` 打出的数不是 0（是 0：更早的镜像，这一项跑不了）。配好的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.7；Enter 是 OK，Esc 是返回，Tab 是选项）和触摸屏；Wi-Fi 或者移动数据；扬声器音量开到一半上下；20 分钟。用户镜像（`make product`）上也能做，只是不能以 root 登录：准备里的检查和第 1、7 步的命令跳过。
- 跑：
  1. 电脑上 `ssh root@172.16.42.1`，记下日志从哪里起：`n=$(wc -l < /run/phone/webview.log); s=$(wc -l < /run/phone/shell.log)`；这次登录一直留到第 7 步。
  2. 浏览器里打开 `https://m.bilibili.com/`，点一个视频进它的页面（或者直接打开 `https://m.bilibili.com/video/BV1xx411c7mD`）。页面叫你打开 App 的提示，点它的关闭或者「继续在网页看」那一类按钮（记下有没有、点了哪里）。用手指点画面或者画面上的播放按钮，让视频放起来。
  3. 放着的时候用手指点一下画面：看B站自己的播控（暂停按钮、进度条、时间、全屏按钮）出不出来、几秒后是不是自己收起。播控出来时点它的暂停按钮，再点播放；拖一下进度条；点它的全屏按钮，再按返回键（Esc）。
  4. 按键：按方向键，直到焦点框（蓝框）停在视频上。按 OK，再按 OK；按 → 三下，再按 ← 一下（每下以后点一下画面让播控出来，看时间）。
  5. 全屏：按 Tab（选项），选「全屏」（或者按 `z`）。全屏里按 OK、→ 各一下；按 Tab，再按返回键关掉菜单；有第二部手机时让它打这部手机，看一眼来电，挂掉；按返回键；再按一下返回键。再按 Tab 选「全屏」，让视频在全屏里放 10 秒，再按返回键。
  6. 音量：视频放着时按手机侧面的音量减两下、音量加两下；按 Tab 选「全屏」以后再按一下音量减；按返回键退出全屏。
  7. 文本框：任何一个网页的文本框（比如 `https://m.baidu.com/` 的搜索框）里用键盘打 `hello world`，再用手指点 `hello` 的正中间。然后在电脑上：

     ```
     tail -n +$((n+1)) /run/phone/webview.log | grep -E 'tap at|the tap came down on|full screen|no video|: made ' | tail -n 40
     tail -n +$((s+1)) /run/phone/shell.log | grep 'web process' | tail -n 10
     ```

  8. 别的网站：AcFun 的手机站（`https://m.acfun.cn/`）一个视频，好看视频（`https://haokan.baidu.com/`）一个视频，各照第 3 到 5 步做一遍。
- 应该：
  - 第 2、3 步：点画面以后网页自己的播控出来，过几秒自己收起（以前一直不出来）；播控上的暂停、播放管用；进度条拖得动（**推断**：B站的进度条是不是只认手指的拖动**未核实**，拖不动就记下）；全屏按钮让视频占满整块屏：没有状态栏、软键，视频按比例放满（2026-12-25 起，wt-webvideofullscreen；更早的镜像上只占网页那一块，状态栏还在；都不转横屏：R39，**未实现**），返回键退出全屏，状态栏和软键回来，页面还是原来那个视频页。
  - 第 4 步：焦点框停在视频上（视频自己是一站，可能在播放器周围的按钮前面或者后面）；第一下 OK 暂停，第二下接着放；→ 每下往后 10 秒，← 往回 10 秒。不点画面也看得到时间（2026-12-25 起的镜像，wt-webseektime）：每下 OK 以后屏幕下面出「视频已暂停 1:23 / 4:56」或者「视频播放中 …」，每下 ←、→ 以后换成「视频 1:33 / 4:56」，时间和B站播控上的一样；按 ↓ 时提示马上收起，不按键时两三秒后自己消失。
  - 第 5 步：只有视频，黑底，占满整块屏，状态栏、软键都不画（2026-12-25 起；更早的镜像上占满网页那一块），视频上不画焦点框；全屏里 OK 暂停、→ 跳 10 秒照样管用；全屏里按 Tab，选项菜单出来时状态栏、软键也回来，按返回关掉菜单又是整块屏；第一下返回退出全屏，状态栏和软键回来，页面不后退；第二下返回才照常在网页里后退一页。全屏时打进来的电话照常盖在上面，状态栏、软键也回来，挂掉以后又是整块屏。全屏里视频照常往下放，画面在动（沙箱里全屏时放的视频停在开头不走，手机上怎样**未核实**：停住了就记下，连同第 7 步的输出）；视频放完不会自己退出全屏（**未实现**，按返回退出）。
  - 第 6 步：每一下都提示「媒体音量 …%」（接着耳机、蓝牙时后面还有输出的名字），声音跟着变大变小；全屏时也一样；视频不暂停、不跳，页面对音量键没有反应。
  - 第 7 步：光标在 `hello` 的一头（它前面或者后面），不在点的那两个字母中间（WebKit 对触摸点击的处理，手机上的 Safari 也这样）；每一次点都有一行 `tap at X,Y` 和一行 `the tap came down on <…>`；全屏的有 `view <号>: full screen` 和 `full screen ended`，2026-12-25 起的镜像上它们后面各有一行 `view <号>: made <宽>x<高>`（先是整块面板的大小，退出后是原来的）；shell.log 的那几行里没有 `its web process ended`。
  - 第 8 步：同第 3 到 5 步；这两个网站的播放器各是什么做法**未核实**，播控出不出来都记下。
- 不对时：
  - 点画面播控还是不出来：记下点了哪里和第 7 步的那几行（点到的是 `<video>` 还是盖在上面的 `<div>`），交给负责人。页面上有一层盖着播放器（叫你打开 App 的）时，先关掉它再试。
  - 播控一出来马上又收起，或者点一下画面视频就暂停（以前鼠标点击的样子）：记下是哪一种，连同第 7 步的输出。
  - 方向键到不了视频上（焦点框在播放器周围的按钮间跳过它）：记下焦点框走过的按钮的顺序。
  - 「全屏」只提示「这个网页上没有视频」，页面上却有视频：视频可能在另一个网站的框架里（按键放不了，**未实现**），记下网站和页面的地址。
  - 全屏以后返回键让页面后退了，或者退不出全屏：记下第 7 步的输出。
  - 2026-12-25 以后的镜像上全屏时状态栏、软键还在，或者退出全屏以后没回来、画面大小不对：记下第 7 步的输出（有没有 `made`）和 `grep 'web view' /run/phone/shell.log | tail -n 10`。
  - 音量键让页面有了反应（暂停、跳）或者没有提示：记下，连同 `tail -n 20 /run/phone/shell.log`。
- 记到：本节（日期、镜像、每一步看到的、第 7 步的输出）；[14](14-tui-route-and-app-framework.md) §5「网页里的视频：播控」的「**未上真机**」换成看到的；中文和英文一起改。
- 不要：在这些网站上登录（账号的 cookie 会留在浏览器的数据里）；跟着引导去装 App。
### 14.153 浏览器的画面「晃眼」：网页的帧比面板早画一帧，动画和甩动回到每秒约 60 帧（负责人 2026-12-23 在 019 上看到的；2026-12-23，第 019b 轮；沙箱里的真 WPE 上 ✓；**未上真机**）

负责人在 019 镜像的 6T 上：浏览器的画面「有点晃眼，是不是刷新率太低了」。同一镜像测试者的 `webview.log`（`gaps/in/019`）：帧全交出（`nothing copied`）、按面板的 60 Hz 走（`frames presented at 60 Hz`），可动画不停的两阵每秒只有 29.8、29.5 帧，间隔中位数 32.8 ms，没有一个在 25 ms 以内；输入以后的两阵 13.9、18.1 帧，中位数约 39 ms；别的几阵中位数 32.6–48 ms。面板是 60 Hz，网页只有一半：WebKit 等一帧上了面板才画下一帧，6T 上画、交出、Shell 的一帧、phone-paint 合成、翻页加起来超过一个周期，每帧就占两个周期。现在 phone-webview 在前一帧上了面板时就说这一帧画完，WebKit 画下一帧和这一帧送上面板同时进行（[14](14-tui-route-and-app-framework.md) §5「流畅」）。这一项看 6T 上帧数回没回来、负责人还觉不觉得晃眼。phone-paint 合成一帧太慢时帧数只回来一部分，那要 §14.140 的结论（`PHONE_WEB_PAINT_COMPOSE`）：两项都要做时先做这一项。

- 准备：同 §14.134 的「准备」（配好的蓝牙键盘和触摸屏、Wi-Fi、电脑上 `ssh root@172.16.42.1`、整项在一次登录里做、`phone-display.service.d/` 是空的、别开别的网页），不用重启 Shell。镜像是这一改合进去以后构建的：手机上 `grep -ac 'drawn one ahead' /usr/lib/phone/bin/phone-webview` 打出的数不是 0（是 0：镜像更早，这一项不做）。另一部能拍慢动作的手机（每秒 240 帧最好，至少 120）。负责人在场（第 6 步）。20 分钟。
- 跑：
  1. 同 §14.134 第 1 步：记下时间和镜像，定义 `mark`、`cpu`，记下 `n`。
  2. 浏览器里输入 `http://127.0.0.1:8791/web-test/smooth/`，等列表画出来。`mark anim`，打开 anim，不碰它放 15 秒，返回。
  3. feed、search 一个一个来：电脑上 `mark <页面>`；打开这一页，等它画出来；往上甩五下（§14.134 第 2 步的甩法），等页面停了再甩下一下；按下方向键十下，两秒左右一下；返回到列表。
  4. 拍：另一部手机用慢动作对着 6T 的屏幕（20 cm 左右，6T 的亮度调到一半以上，别反光），各拍 5 秒：anim 放着的时候；feed 往上甩一下的时候；主菜单里按住下方向键滚动的时候（不是网页，用来比）。
  5. 留下这些行：

     ```
     tail -n +$((n+1)) /run/phone/webview.log > /tmp/flicker.log
     grep -e '^-- mark' -e 'drawn one ahead' -e 'input, ' -e 'buffers on the GPU' -e 'not presented' /tmp/flicker.log | sed 's/^phone-webview: view [0-9]*: //' | cut -c1-220
     ```

  6. 负责人自己看一遍，和 019 比：anim 放着、feed 甩的时候还晃不晃眼；再看主菜单上下滚动（不是网页）晃不晃。
- 应该：
  - 打开每个视图的那一行末尾是 `frames presented at 60 Hz, drawn one ahead`。
  - anim 的那一阵（`without input, N frames in …`）：每秒 45 帧以上，`% of gaps within 1.5 refresh periods (25 ms)` 过半，中位数 17 ms 左右（019：29.8 帧、0%、32.8 ms）。55 帧以上、九成以上在 25 ms 以内最好。
  - feed、search 甩的那几阵：每秒的帧数、25 ms 以内的比例都比 019 的高（019：13.9–18.1 帧，9–12%，中位数约 39 ms）；`input to the next frame` 的中位数比 019 的 33.1 ms 短。
  - `M frames, all handed over, B buffers on the GPU`：B 多半是 3（019 多半是 2；上限 3）；没有 `not presented`，或者只在打开页面时有一两行。
  - 慢动作里 anim 每次面板刷新都动一格（240 帧的视频里每 4 帧动一次，019 的是每 8 帧），甩动不一顿一顿，没有半帧新半帧旧的撕裂、黑块或旧的块。负责人说不晃了。
- 不对时：
  - anim 还是 30 帧左右、中位数 33 ms：先看打开的那一行有没有 `drawn one ahead`（没有：镜像不对，换镜像再做）。有：交上 `/tmp/flicker.log`，接着做 §14.140，抄下 CPU 那一半的 X（`handed-over frames copied` 那一行）。
  - anim 在 35–45 帧、25 ms 以内的不到一半：一帧里有一段还是比一个周期长，多半是 phone-paint 读交过来的帧；一样做 §14.140、抄下 X，`PHONE_WEB_PAINT_COMPOSE` 由负责人定。
  - 帧数上去了还晃眼：慢动作一格一格看，是帧不匀（隔几格停一下）、撕裂、旧的块，还是整屏的亮度一明一暗；把 6T 的亮度调到最亮再拍一段 anim：只在暗的时候一明一暗、主菜单也一样，是面板的 PWM 调光，软件改不了；写下看到的。
  - `B buffers on the GPU` 的 B 超过 3，或者有 `buffer N refused`：抄下那几行。
- 记到：本节（日期、镜像、第 5 步打出的、慢动作看到的、负责人的话）；[14](14-tui-route-and-app-framework.md) §5「流畅」2026-12-23 那一条和 [42](42-gpu-rendering.md) §4.9.1 6T 那一段的「**未上真机**」换成看到的；中文和英文一起改。慢动作的视频交给负责人。
- 不要：做的时候打开别的网站（地址会进交上去的日志）；拿 019 以前的镜像的数比；为了这一项改 `paint_gpu`（那是 §14.140 的事）。
### 14.154 浏览器的数字键：焦点不在文本框时 2、8 翻一屏，1、7 到页顶页底，3、9 缩放，5 开着的网页，0 地址栏，* 刷新，# 查找（所有者 2026-12-23 的要求；宿主机测试和容器里的 WebKit ✓；**未上真机**）

所有者 2026-12-23：没有触摸屏的产品（ref-t9、ref-qwerty、ref-flip、商务全键盘）上浏览网页不好用。现在网页的焦点不在文本框里时数字键是浏览器的快捷键，文本框里照旧打字（[14](14-tui-route-and-app-framework.md) §5「浏览器的数字键」）。6T 有触摸屏、没有数字键，屏幕键盘只给文本框，所以这一项用蓝牙键盘的数字试；6T 上菜单写字母（九宫格的产品上写数字），数字不写也管用。产品上的键要等板子（[46](46-qcm6490-checklist.md)）。

- 准备：装着合入这一项以后的整机镜像（带网页视图）的 6T，连着 Wi-Fi 或数据；和 6T 配好的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.11；回车是 OK，Tab 是菜单键（左软键），Esc 是返回）；10 分钟。
- 跑（第 1–6 步用蓝牙键盘：数字是上面一排的数字键，`*` 是 Shift+8，`#` 是 Shift+3）：
  1. 打开浏览器，首页按 Tab、`X`、回车清除浏览数据，看首页最后一行提示（有书签时不显示，跳过）。
  2. 地址栏输入「键盘手机」按回车（必应的搜索结果，好几屏长），等页面画出来。按 `8`、`8`、`2`、`7`，每按一下看页面；在页底按 ↓；再按 `1`，按 ↓。
  3. 按 Tab，看选项菜单每一行右边写的键，翻到最后；Esc。
  4. 按 `3`、`9`；按 `0`，Esc；按 `5`，Esc；按 `*`，看完 Esc。
  5. 按 `#`，输入结果页上有的一个词（比如「键盘」）按回车；再按两次 `#`。
  6. 用 ↑ ↓ 把焦点框移到页顶的搜索框上，按 `8`、`5`；再按 ↓ 移出搜索框，按 `8`。
  7. 断开蓝牙键盘，长按页面，看选项菜单的最后四行，点「向下翻一屏」。
- 应该：
  - 第 1 步：提示是「输入网址按 OK 打开，不是网址就搜索。网页里按左软键加书签、查找、缩放。」（有触摸屏的手机不写数字）。
  - 第 2 步：`8` 每次往下翻一屏（上一屏最下面几行还在屏幕上面），`2` 翻回去，`7` 到页底；在页底按 ↓，焦点框落在页底这一屏上的第一个链接，不回到页顶；`1` 回到页顶，焦点框没了，↓ 落在页顶的第一个控件上。
  - 第 3 步：菜单写字母（地址栏 `G`、刷新 `R`、「网页（1）」`W`……），「阅读模式」写 `*`，最后四行「到页顶」「向上翻一屏」「向下翻一屏」「到页底」写着 `1`、`2`、`8`、`7`。
  - 第 4 步：`3` 放大一步、`9` 缩回去（和菜单里的放大、缩小一样）；`0` 打开地址栏，写着这一页的地址；`5` 打开「网页（1）」；`*` 推出阅读模式（2026-12-25 起，以前是重新载入）：这一页的文字，没有图片和广告（取回来没有文字时是一行「没有取回文字：……」，记下来），最后一行写「阅读模式：重新取回的网页文字……」；Esc 回到结果页，还在原来的位置，没有重新载入（标题栏不写「载入中 · …」）。
  - 第 5 步：`#` 打开「在页面中查找」；回车后高亮所有找到的、到第一处；再按 `#` 到下一处、再下一处。
  - 第 6 步：搜索框里打进去「85」，页面不翻；移出来以后 `8` 翻一屏。
  - 第 7 步：四行翻页的都在，点「向下翻一屏」翻一屏。
- 不对时：拍下屏幕，记下按了哪个键、看到了什么；按数字没反应时抄下 `journalctl -b | grep -i -e browser -e webview | tail -n 30`，交给负责人。
- 记到：本节（日期、镜像、每一步看到的）；[14](14-tui-route-and-app-framework.md) §5「浏览器的数字键」和 [19](19-core-apps.md) 浏览器那一行的「**未上真机**」；中文和英文一起改。
### 14.155 浏览器的链接提示：蓝牙键盘上按 `l` 给屏上的链接、按钮和输入框标上字母（所有者的决定：全键盘上的网页用链接提示；2026-12-23，第 019b 轮；单元测试和容器里的 WebKit ✓；**未上真机**）

全键盘上，网页里按 `l` 给屏上看得见的每个链接、按钮和输入框标上一两个基本行的字母，打标签上的字母就打开它（[14](14-tui-route-and-app-framework.md) §5「链接提示」）。6T 是 9 键直板机，自己没有字母键：接上蓝牙键盘时按 `l` 有链接提示，选项菜单里没有「标出链接」（6T 的菜单不写字母键）；不接键盘时没有，用手指点。标签是网页里 12 px 的字，按 6T 的屏幕大小画；这一项看它们在 6T 上看不看得清、贴不贴着自己的控件，滚动和手指会不会弄乱它们。

- 准备：装着合入这一项以后构建的开发镜像（带网页视图）的 6T，连着 Wi-Fi 或数据；和 6T 配好的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.11）；10 分钟。
- 跑（用蓝牙键盘，回车是 OK，Esc 是返回，Tab 是选项）：
  1. 打开浏览器，地址栏输入 `m.bilibili.com` 按回车，等页面画出来。按 `l`，拍一张照片。
  2. 挑一个两个字母的标签，打它的第一个字母；再按 Esc。
  3. 按 `l`，打 `z`；再按 `l`，再按一次 `l`。
  4. 按 `l`，打一个视频链接的标签。等那一页画出来，按 Esc。
  5. 用手指往上划，滚下去两屏；按 `l`，再用手指往上划一下；然后按 Esc。
  6. 按 `l`，打页面上搜索框的标签，接着打 `kario`；按 Esc 两次。
  7. 按 Tab，看选项菜单「系统」一组里的项；Esc 关掉。
- 应该：
  - 第 1 步：屏上看得见的每个链接、按钮和输入框左上角贴着一个黄底黑字的标签（一个或两个字母，只用 A S D F G H J K），字看得清；页面的排版不动；被固定的顶栏盖住的、屏幕外的不标。
  - 第 2 步：只留下以那个字母开头的标签，打过的字母变暗；Esc 以后标签都收起，网页还在这一页（不后退）。
  - 第 3 步：打 `z` 收起标签，网页不动；第二次按 `l` 也收起。
  - 第 4 步：打完标签马上打开那个视频的页（不用再按回车）；Esc 回到首页。
  - 第 5 步：标签跟着各自的控件一起滚；手指一碰页面标签就收起。
  - 第 6 步：搜索框得到焦点，`kario` 打进框里，没有又标出标签。
  - 第 7 步：「系统」一组里没有「标出链接」。
- 不对时：拍下屏幕；标签离开了自己的控件、标签盖住了要看的字或字小得看不清：照片交给负责人（字的大小在 `webview/nav.js` 的 `HINT_LABEL`）；按 `l` 什么也没有：抄下 `tail -n 40 /run/phone/webview.log`，交给负责人。
- 记到：本节（日期、镜像、每一步看到的、照片）；[14](14-tui-route-and-app-framework.md) §5「链接提示」的「**未上真机**」；中文和英文一起改。
- 不要：登录自己的账号试；贴出屏幕上的个人信息。
### 14.156 浏览器：网页自己要开的新窗口开在新网页里，开它的那页原样留着（2026-12-23，wt-browsernewwindow；单元测试和容器里的 WebKit；**未上真机**）

以前网页的 `target=_blank` 链接和 `window.open` 在同一页里打开，开它的那页和填了一半的表单就没了。现在浏览器把它们开在新网页里（[14](14-tui-route-and-app-framework.md) §5「导航与安全」「浏览器的多个网页」）：用户按 OK 或点按开的才开，网页没等按键自己开的不开；在新网页的第一项按返回回到开它的那页。开发机的容器里用的是 WPE 2.48.3，6T 上是 2.52.6：要看的是 2.52.6 也把这些新窗口交给 phone-webview、也认 OK 是用户的手势。

- 准备：合入这一项以后构建的整机镜像（带网页视图）的 6T；和 6T 配好的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.11）；手机经 USB 连着电脑（[39](39-oneplus-6t.md) §7，电脑那头是 `172.16.42.2`），USB 控制台的 SSH；手机连着 Wi-Fi 或数据；电脑上一个空目录；10 分钟。
- 跑（第 1–5 步用蓝牙键盘）：
  1. 电脑：在那个目录里存 `windows.html`，再 `python3 -m http.server 8000 --bind 172.16.42.2`。
     ```html
     <!doctype html><meta name="viewport" content="width=device-width"><title>Windows</title>
     <p><input placeholder="name"></p>
     <p><a href="https://cn.bing.com/" target="_blank">blank</a></p>
     <p><button onclick="window.open('https://m.baidu.com/')">open</button></p>
     <script>if (location.search == "?auto") setTimeout(() => { window.open("https://m.baidu.com/?auto"); document.title = "Tried"; }, 3000);</script>
     ```
  2. 手机：浏览器的地址栏输 `http://172.16.42.2:8000/windows.html`。方向键移到输入框，打 `abc`，↓ 到「blank」，按 OK。
  3. 新网页画出来以后按 Tab、`W`（「网页（N）」），记下几行；Esc。再按 Esc，直到退到这一页的第一项以后再按一次。
  4. 回到 `windows.html` 以后，移到「open」按 OK；新网页画出来以后像第 3 步那样按 Esc 退回去。
  5. 地址栏输 `http://172.16.42.2:8000/windows.html?auto`，不按键，等标题栏写「Tried」以后再等 5 秒。在 SSH 里跑 `grep 'new window' /run/phone/webview.log; journalctl -b | grep 'new window'`。
  6. 断开蓝牙键盘。打开 `http://172.16.42.2:8000/windows.html`，用手指点「blank」；新网页画出来以后，长按页面、点「网页（2）」，点 `windows.html` 那一行。
- 应该：
  - 第 2 步：开的是新网页（标题栏先写「载入中 · …」，然后是必应），不是在 `windows.html` 里打开。
  - 第 3 步：「网页（2）」两行，必应那行写「当前」；退到第一项以后再按 Esc 回到 `windows.html`，输入框里还是 `abc`，焦点框在「blank」上，标题栏不写「载入中」（那页没重新载入），「网页（N）」里只剩一行。
  - 第 4 步：和第 2、3 步一样，开的是百度，退回来时 `windows.html` 原样。
  - 第 5 步：没有开新网页，`windows.html?auto` 还在屏幕上；`webview.log` 里可能有一行 `a new window not opened (no gesture of the user's)`（WebKit 自己就拦了的不记），`journalctl` 里 `for the app to open` 的行只有第 2、4 步那两行（以及第 6 步做完以后的一行）。
  - 第 6 步：和第 2 步一样开在新网页里，点 `windows.html` 那行时它原样回来。
- 不对时：第 2、4 步在同一页里打开：抄下 `grep -e 'new window' -e 'windows' /run/phone/webview.log` 和 `journalctl -b | grep 'new window'`，交给负责人（镜像不是合入这一项以后的，或者 2.52.6 不认 OK 是手势：`webview/view.c` 的 `new_window` 记了「no gesture」）；什么也没开：同样抄下这两样；第 5 步开了百度：记下来交给负责人。
- 记到：本节（日期、镜像、每一步看到的、第 5 步的两样输出）；[14](14-tui-route-and-app-framework.md) §5「导航与安全」和「浏览器的多个网页」里这一项的「**未上真机**」；中文和英文一起改。
- 不要：在这一页里输入真的个人信息。

### 14.157 浏览器：放掉的网页回到原来的位置，开着的网页重启以后还在（2026-12-23，第 019b 轮；宿主机测试和容器里的 WebKit ✓；**未上真机**）

浏览器同时留三页，更早用的放掉（§14.149）；以前再选它时从页首重新载入，浏览器被系统结束或手机重启以后开着的网页都没了。现在放掉的页面载完后滚回原来的位置；开着的网页（地址、标题、滚动位置）写在浏览器的 `browser.json` 里，浏览器再起来时都在「网页（N）」里，选了哪页才载入哪页；清除浏览数据时一起清掉（[14](14-tui-route-and-app-framework.md) §5「放掉的页面回到原来的位置」）。开发机上用的是本机的测试页面，真的网站（图片后到、页面自己的脚本）在 6T 上没试过。

- 准备：装着合入这一项以后构建的整机镜像（带网页视图）的 6T，连着 Wi-Fi 或数据；配好对的蓝牙键盘（回车是 OK，Tab 是选项（左软键），Esc 是返回）；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）；15 分钟。
- 跑：
  1. 打开浏览器，地址栏输入 `zh.m.wikipedia.org/wiki/北京` 按 OK，等页面画出来。拖动或按 ↓ 往下翻十几屏，停下来，拍一张照片（记住屏幕最上面那一段）。
  2. Tab、`T`（「新网页」），开 `cn.bing.com`；再这样开 `m.baidu.com`、`m.bilibili.com`。开到第四页时第 1 步的文章被放掉。
  3. Tab、`W`（「网页（4）」），选文章那一行，载完以后不按键，等 5 秒，拍一张照片。
  4. 再 Tab、`W`，选文章那一行，在它载完以前按一下 ↓。
  5. 在文章那页往下再翻几屏，停下，拍照。按挂机键回待机界面，在 SSH 里跑 `reboot`。
  6. 手机起来以后打开浏览器，在 SSH 里跑 `pgrep -c -f WPEWebProcess`；然后 Tab、`W`，选文章那一行，载完以后拍照。
  7. 在文章那页按 Tab、`G`（「地址栏」），再 Tab、`X`（「清除浏览数据」），按 OK 确认；再看起始页的选项菜单。
- 应该：
  - 第 3 步：标题栏先写「载入中 · …」，载完以后页面自己滚到第 1 步停下的地方（最上面是照片里那一段，差一两行算对），之后不再跳。
  - 第 4 步：留在文章的顶上附近（载完以前按了键就不滚回去）。
  - 第 6 步：`pgrep` 打出 0（起始页，什么都不载入）；选项菜单里有「网页（4）」，四行的标题和重启以前一样；文章载完以后滚到第 5 步停下的地方。
  - 第 7 步：确认框写「清除历史记录、开着的网页、Cookie 和网站数据？书签保留。」；清掉以后回到起始页，它的选项菜单里没有「网页（N）」。
- 不对时：拍下屏幕，抄下 `grep -e 'scrolled back' -e 'web view' /run/phone/webview.log | tail -n 20`（每滚回一次写一行 `view N: scrolled back M CSS px down`）交给负责人。第 3 步只滚了一部分：页面在滚的那 3 秒里还在长（图片），记下差了多少；第 6 步没有「网页（N）」：第 5 步按挂机键以前有没有等文章载完。
- 记到：本节（日期、镜像、每一步看到的、照片）；[14](14-tui-route-and-app-framework.md) §5「放掉的页面回到原来的位置」和 [19](19-core-apps.md) 浏览器那一行的「**未上真机**」；中文和英文一起改。
- 不要：登录自己的账号试；贴出屏幕上的个人信息。

### 14.158 浏览器：`window.open` 开的新网页有 `window.opener`，登录弹窗能把结果交回原来那页（2026-12-25，wt-webopener；单元测试和容器里的 WebKit ✓；**未上真机**）

以前 `window.open` 开在新网页里的窗口和开它的网页没有关联，新网页里没有 `window.opener`，登录完的弹窗交不回结果。现在 phone-webview 给这个窗口建一个和原来视图相关的视图，Shell 把它接到浏览器开的新网页上，不重新载入（[14](14-tui-route-and-app-framework.md) §5「导航与安全」）。开发机的容器里是 WPE 2.48.3，6T 上是 2.52.6：要看的是 2.52.6 在 `create` 里也认 phone-webview 用 `related-view` 建的视图，新网页里也有 `window.opener`。同一天起（wt-webpopupclose）新网页里的网页用 `window.close()` 关掉自己时浏览器关掉那一页、回到开它的那页：第 3 步一起看 2.52.6 是否也为这样的视图发 `close` 信号。

- 准备：装着合入这一项以后构建的整机镜像（带网页视图）的 6T；配好对的蓝牙键盘（[47](47-6t-checklist-part1.md) §14.11）；手机经 USB 连着电脑（[39](39-oneplus-6t.md) §7，电脑那头是 `172.16.42.2`），USB 控制台的 SSH；电脑上一个空目录；10 分钟。
- 跑：
  1. 电脑：在那个目录里存下面两个文件，再 `python3 -m http.server 8000 --bind 172.16.42.2`。`opener.html`：
     ```html
     <!doctype html><meta name="viewport" content="width=device-width"><title>Opener</title>
     <p><button onclick="window.open('popup.html')">Sign in</button></p>
     <script>addEventListener("message", e => { if (e.origin == location.origin) document.title = "Opener: " + e.data; });</script>
     ```
     `popup.html`：
     ```html
     <!doctype html><meta name="viewport" content="width=device-width"><title>Popup</title>
     <script>document.title = window.opener ? "Popup with its opener" : "Popup without an opener";
     if (window.opener) window.opener.postMessage("signed in", location.origin);
     let closing = false;
     const shown = () => { if (!closing && document.visibilityState == "visible") { closing = true; setTimeout(() => window.close(), 3000); } };
     document.addEventListener("visibilitychange", shown); shown();</script>
     ```
  2. 手机：浏览器的地址栏输 `http://172.16.42.2:8000/opener.html`。↓ 到「Sign in」，按 OK，等新网页画出来。
  3. 什么键都不按（不按 Esc），等 3 秒：新网页显示出来 3 秒后自己 `window.close()`。（弹窗里不放按钮：同站的弹窗里方向键还移不动焦点框，[48](48-app-todo.md) §9.1。）
  4. SSH 里跑 `grep -E 'new window|closed itself' /run/phone/webview.log; journalctl -b | grep -E 'new window|closed itself'`。
- 应该：
  - 第 2 步：开的是新网页，标题栏写「Popup with its opener」。
  - 第 3 步：新网页自己关掉，回到 `opener.html`，标题栏写「Opener: signed in」，焦点框还在「Sign in」上；选项菜单里是「网页（1）」。
  - 第 4 步：`webview.log` 里有一行 `view N: a new window with its opener, view -M, for the host app: http://172.16.42.2:8000/popup.html` 和一行 `view -M: the window's page closed itself, for the host app to close`；`journalctl` 里有一行 `the new window -M of a page, already loading` 和一行 `the window's page closed itself, for the app to close`，没有 `closed (` 的行。
- 不对时：第 2 步写「Popup without an opener」：抄下第 4 步的两样交给负责人（`webview.log` 里没有 `with its opener` 的行：镜像不是合入这一项以后的；有那一行、`journalctl` 里有 `closed (…)`：括号里是 Shell 关掉它的原因）；标题栏写「Popup with its opener」但第 3 步不写「Opener: signed in」：同样抄下交给负责人；第 3 步新网页没关（还写着「Popup with its opener」）：按 Esc 回去，抄下第 4 步的输出交给负责人（`webview.log` 里没有 `closed itself`：2.52.6 没为这个视图发 `close`）。
- 记到：本节（日期、镜像、每一步看到的、第 4 步的输出）；[14](14-tui-route-and-app-framework.md) §5「导航与安全」里这两项（`window.opener`、`window.close()`）的「**未上真机**」；中文和英文一起改。
- 不要：在这两页里输入真的个人信息。

### 14.159 设置 › 电池 › 待机：写最近的一夜，不是最长的那段，写出从几点到几点（报告 019-power §4；2026-12-25，第 019b 轮；单元测试 ✓；**未上真机**）

报告 019-power：第三夜（用电池、熄屏 7.0 小时）之后，待机页和第二夜的照片一模一样（睡着 97.8 %、每小时唤醒 5.2、每小时 41.0 mAh）：`LastNight` 取的是最近一天里最长的一段，第二夜的 16 小时 21 分还在一天之内。现在「昨夜」是最近一天里结束的、至少三小时的各段（用电池、熄屏、中间没亮屏也没接外部电源）里最晚结束的那一段，更短的是打盹、开会，不算；「睡着的时间」的副标题写这一段从几点到几点（[28](28-battery.md) §13.4「设置 › 电池」）。报告的三夜重放一遍（`TestLastNight019`）：第二夜照旧是 18:46 到 11:08，第三夜是 11:59 到 18:57（6 小时 57 分，97.2 %、6.7、36.4 mAh；第二夜 36.5 mAh：两夜各有一次 charge_now 的跳变，不算在内，§14.85），第一夜早上是 07:09 到 12:59 那一段（5 小时 50 分；07:06 按过一次电源键，之前的 12 小时 53 分只到那时）。

- 准备：装着合入这一项以后构建的镜像的 6T（6T 的 SKU 写了电池，待机页才有「昨夜」）；一天半。
- 跑：
  1. 充满以后拔线、熄屏，放一夜，8 小时以上，中间不亮屏。早上亮屏，打开设置 › 电池 › 待机，拍下这一页。
  2. 同一天里（离第 1 步亮屏不到 20 小时）再拔线、熄屏，放 4 到 6 小时（比第 1 步短），中间不亮屏；这之前照常用，熄屏一两个小时没关系。亮屏，再打开这一页，拍下。
  3. 插上电脑：`phone-dev standby-report -hours 30`，存下输出（两段都在里面）。
- 应该：
  - 第 1 步：「睡着的时间」的副标题是「用电池、熄屏的 X 小时 Y 分里，HH:MM 到 HH:MM」：开始是拔线熄屏后不久，结束是早上亮屏的时候。
  - 第 2 步：副标题是第 2 步那一段的：开始、结束是这次拔线熄屏和亮屏的时候，小时数比第 1 步的少，三个数也和第 1 步的不一样（旧的镜像这里还是第 1 步的那一页）。白天那一两个小时的熄屏不出现。
  - 第 3 步：报告每小时的表里，第 2 步那一段用电池、熄屏的几个小时和页面上的开始、结束对得上。
- 不对时：第 2 步还是第 1 步的那一段：记下两张照片、两次亮屏的时间，连同第 3 步的输出和电量日志（`/var/lib/phone/shell/power.jsonl` 和 `power.jsonl.1`）交给负责人。
- 记到：本节（日期、镜像、两张照片上的副标题和三个数）；[28](28-battery.md) §13.4「设置 › 电池」的「**未上真机**」；中文和英文一起改。
- 不要：夜里亮屏（一亮就把一夜拆成两段，短于三小时的那段不算）；第 1、2 步之间一直插着线（第 2 步要拔线才有一段）。

### 14.160 晶振不再被 UFS 拿着：刷进去的内核带上 UFS 的上游修补（报告 019 §4、§5；2026-12-25，第 019b 轮；宿主机测试 ✓，内核和 6T 镜像编过；**未上真机**）

报告 019 的三夜，早上待机报告 `At the last suspend` 一节：刷进去的 019 内核（第一夜）和 `alctest`（第二夜）上 `bi_tcxo` 是 (654)、(607)，还有 `Crystal clocks enabled more often than disabled …` 那一行；第三夜的 `sleeptest` 带着 UFS 的上游 `f07317a8d57f`，是 `bi_tcxo (5)`，没有那一行，7.8 小时挂起、54 次唤醒，没卡住。第 019b 轮起 kario-bsp 的 `linux-sdm845`（刷进去的内核）也带它（0007），只加这一个补丁；`ALC`（0006）、`rpmh`（0008）、PDC（0009）照旧只在 `sleeptest` 里，ADSP 还醒着时量不出它们的好处（报告 019 §5）。刷进去的内核还投着 `ALC` 那一票，SoC 照样进不了 CX 塌缩和 AOSS 睡眠，PMIC 的中断照旧到得了开着的 GIC，所以不用先上 PDC 的补丁（[39](39-oneplus-6t.md) §16.16 说的「PDC 先进或一起进」是为 UFS 一修好就睡到 AOSS 的内核说的）。这一项只看刷进去的内核上晶振的计数不再随挂起涨；耗电预计和前几夜差不多。QCM6490 的内核早就带着同一个上游补丁（kario-bsp 的 0011，[28](28-battery.md) §13.2）。

- 准备：装着本轮开发镜像的 6T，镜像是合入这一项以后用默认的 kas 构建、刷进去的（不是 `fastboot boot` 的测试内核）；和报告 019 的几夜一样设好：插着 SIM 卡、Wi-Fi 照平时；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）；一夜，拔线 7 小时以上。
- 跑：
  1. 开机以后：

     ```
     tr ' ' '\n' < /proc/cmdline | grep -e kario.alctest -e kario.sleeptest
     grep -c 'ufshc@1d84000' /sys/kernel/debug/clk/clk_summary
     cat /sys/kernel/debug/clk/bi_tcxo/clk_enable_count
     journalctl -k -b --no-pager | grep -i -E 'I/O error|EXT4-fs error|ufshcd.*(err|fail|timed out)'
     ```

  2. 和 [47](47-6t-checklist-part1.md) §14.19 第 2 项第 7 步那一夜一样：第 1 步、第 6 步（熄屏一分钟的快照），然后第 2、3 步：拔线、熄屏、不碰它。
  3. 早上先按一下电源键（看亮得快不快），再插线：

     ```
     phone-dev standby-report -hours 9
     cat /sys/kernel/debug/clk/bi_tcxo/clk_enable_count
     journalctl -k -b --no-pager | grep -i -E 'I/O error|EXT4-fs error|ufshcd.*(err|fail|timed out)'
     uptime
     ```

     （`-hours` 写拔线到现在的小时数。）
- 应该：
  - 第 1 步：第一条什么都不打（起来的不是测试内核）；`ufshc@1d84000` 的计数是 **0**（没有这个补丁时 UFS 用 `devm_clk_bulk_get_all` 拿全部 9 个时钟，每个时钟下面多一个叫 `ufshc@1d84000` 的使用者：报告 019 的第一、二夜是 9，第三夜 0）；`bi_tcxo` 是个位数。
  - 第 3 步：待机报告 `At the last suspend` 里 `Crystal (XO) clocks held at the last suspend (…; enable counts in brackets)` 那一行 `bi_tcxo` 括号里是个位数（第三夜 5），和第 1 步的差不多；**没有** `Crystal clocks enabled more often than disabled …` 那一行；`RTC` 那一行最晚几秒（报告 019 三夜 2.6–3.0 s）；电源键按一下 1 秒左右亮；`aosd`、`cxsd` 还是 0、`adsp` 0 %，挂起时的 mA 和报告 019 那几夜差不多（34.5–40.9 mA；只修 UFS 不让它降）；`journalctl` 那条和第 1 步打的一样，没有新的行；`uptime` 是一整夜（夜里没重启）。
- 不对时：
  - 第 1 步 `ufshc@1d84000` 是 9：内核里没有这个补丁（镜像不是合入这一项以后构建的，或者起来的是别的内核）；记下 `cat /proc/version`，换本轮的镜像再来。
  - 是 0，可是早上 `bi_tcxo` 上了两位数，或者有 `Crystal clocks enabled …` 那一行：还有别的驱动开的比关的多；发回那一节、压缩包里的 `raw/xo_clocks.txt` 和 `raw/clk_summary`，交给负责人。
  - 夜里重启过（`uptime` 不到一夜）、手机不理人（长按电源键到它重启，记下时间），或者 `journalctl` 那条多了 UFS、I/O 的错：抄下多出来的行（重启过的话，日志留着时加上 `journalctl -k -b -1 --no-pager | tail -n 50`），交给负责人；这时由负责人定要不要把 0007 退回 `sleeptest`。
  - `RTC` 那一行写着 alarms ring late，或者电源键要按几次才亮：抄下待机报告的 `Wakes` 和 `RTC` 两行，交给负责人（这正是 PDC 补丁要管的情形）。
- 记到：本节（日期、镜像、第 1 步和第 3 步的输出、早上待机报告的文字和压缩包）；[47](47-6t-checklist-part1.md) §14.19 第 2 项第 13 步；中文和英文一起改。
- 不要：用 `fastboot boot` 的测试内核做这一项（那是 §14.19 第 13 步）；插着线过夜（插着线时 bring-up 的唤醒锁让手机醒着，量不出挂起）。

### 14.161 带固件包的开发镜像（`fajita-closedfw.yml`）上开机向导停在语言这一步（报告 019-power §1.2 的附注；2026-12-25，第 019b 轮；代码和镜像里没找到原因；QEMU 上两种固件的配置 ✓；**未上真机**）

报告 019-power §1.2 结论后面的附注说：closedfw 镜像的开机向导「停在 language 步」，用 root 把 `/var/lib/phone/shell/setup.json` 写成 `{"done": true}` 再 `systemctl restart phone-display` 跳过了；019 的镜像上向导走得过去。附注没说是按了键不动，还是为了省时间没走；回刷以后 userdata 重写了，没有日志。两种镜像的用户态只差两样：initramfs 里有没有 `/etc/phone/firmware.conf`（没有时不链分区里的固件，[39](39-oneplus-6t.md) §10.1），根文件系统里有没有 firmware-oneplus-sdm845。开机向导（[19](19-core-apps.md) §1.7）、渲染器的按键和触摸都不读这两样，语言这一步也不等哪个服务。QEMU 上 `make yocto-setupwizard-test`（[40](40-testing.md)）用 6T 的 userdata 布局、新的数据分区、开着向导，各启动一次两种 initramfs：closedfw 的（没有 `firmware.conf`）和默认的（链好分区里的固件）；每次在语言这一步按 OK（自动）、↓ 三次选 English（渲染器换语言重新起来）、点中间的软键、点右软键（跳过），每一样都要到下一步，返回键回来：2026-12-25 在构建机上两次启动的每一样都到了下一步（九宫格的 `qemu-t9` 上是「字号」那一步），换成 English 时渲染器重新起来，两种配置的日志一样。QEMU 没有 6T 的固件和硬件：固件在 6T 上起来以后才有的不同（CDSP、扬声器），它试不到。

- 准备：只在又要连 userdata 一起刷 `fajita-closedfw.yml` 的镜像时顺便做（不为这一项专门刷，§14.54 的「不要」）；手机上 `cat /sys/module/firmware_class/parameters/path` 打出空行（带固件包的镜像）；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）；5 分钟。
- 跑：
  1. 开机到向导的语言页（「设置 · 第 1 步，共 N 步」）。先看焦点框在不在「自动」上，再按 OK（不接键盘时点屏幕底下中间的软键）。
  2. 返回键回到语言页，点屏幕底下中间的软键；再回来，点右软键（「跳过」）。
  3. SSH 里跑 `journalctl -b -u phone-display | grep -e 'setup:' -e 'language ' -e 'renderer'`。
- 应该：
  - 第 1 步到第 2 步（「字号」，没有这一步的是「日期和时间」）；第 2 步两次都到下一步，返回键都回到语言页。
  - 第 3 步：一行 `setup: begun`，每走一步一行 `setup: step "…"`。
- 不对时：语言页不动，先别用 root 改 `setup.json`。试 ↓、返回键有没有反应（焦点框动不动、回不回上一步），点一下屏幕中间看有没有反应，记下来；跑第 3 步，再加上 `journalctl -b -u phone-display | tail -n 150` 和 `journalctl -b | grep -i -e input -e touch | tail -n 40`，一起交给负责人。然后用左软键「选项」里的「跳过剩下的设置」跳过（每一项都在设置里），「选项」也打不开时才用 root 写 `setup.json`。
- 记到：本节（日期、镜像、走没走过去、不对时的输出）；对报告 019-power §1.2 附注的回答：是走不动，还是为了省时间跳过的；中文和英文一起改。

### 14.162 没声音时 ADSP 睡得着：刷进去的内核停下扬声器时关掉它的位时钟（报告 019-power §2–§5；2026-12-25，wt-adspsleep；宿主机测试 ✓，内核编过（r169）；**未上真机**）

报告 019-power 的三夜（刷进去的 019 内核、`alctest`、`sleeptest`），待机报告都是 `subsystems asleep: adsp 0 %`，`aosd`、`cxsd` 0 %，挂起时 40.9、34.5、35.0 mA；白天一步两分钟地分（[47](47-6t-checklist-part1.md) §14.19 第 2 项第 12 步），关蓝牙、拆声卡、拆 SLIMbus 以后 ADSP 的 `Count` 都还是 14：[39](39-oneplus-6t.md) §16.16 的两个嫌疑都不是。原因（读 Kario 内核 `sdm845-7.1-rc1-r0` 的源码，在宿主机上跑它的代码；**没在手机上证实**）：声卡驱动 `sdm845.c` 每次启动扬声器的后端（`QUATERNARY_MI2S_RX`，功放 TFA9894）都让 ADSP 开这个口的位时钟（`QUAD_MI2S_IBIT`，1.536 MHz），停下时从来不关；功放拒了、启动回滚时也不关。ADSP 只在收到频率为 0 的设置时关它，开着就不断电，直到重启；拆声卡不发这个设置，所以第 12 步拆了也不动。audiod 一起来就往扬声器写第一拍（静音），没东西放 3 秒再关（`programs/audiod/player.go` 的待机），所以开机十几秒以后 ADSP 就不睡了，没放过声音也一样。时间对得上：019 那次开机 ADSP 最后一次醒来在常开计数器的 432775621（22.54 秒，减 4.7 ± 0.5 秒是内核的约 17.8 秒），同一次开机的内核日志 18.23 秒是 `tfa98xx 4-0034: Container file not loaded` 和扬声器的 `ASoC error`（那个镜像缺 `tfa98xx.cnt`，§14.144）；018 那 24 小时是内核的约 13.1 秒，018 装机那次开机 audiod 在内核 13.6–14.1 秒之间写 `sink alsa:plughw:0,2 on …`，写完就开扬声器。

修在内核：上游 `cef5d087d681`（Michael Auer，v7.4-rc1）数这个口上开着的流，最后一个停下时关；他在一加 6 上量的是放过一次声音以后 5 小时里 ADSP 睡了不到 9 秒，修了以后没声音的 45 秒里睡约 40 秒。kario-bsp 给 `linux-sdm845`（刷进去的内核）加了它，补丁 0011（tag 的结构体比上游多一个成员，改动往前挪了几行，改的行和上游一样）。驱动 `snd-soc-sdm845` 是模块，在 userdata 上，`fastboot boot` 的测试内核用的也是它（同一构建目录的密钥，[39](39-oneplus-6t.md) §8.3），所以只能进刷进去的内核，进了以后 `alctest`、`sleeptest` 也都带着。Kario 不用改：待机已经关声卡，用户态也发不了关时钟的设置。刷进去的内核还投着 `ALC` 那一票（`ALC` 的补丁 0006 和 PDC 的 0009 只在测试内核里），所以这一项在刷进去的内核上只让 ADSP 睡，`aosd`、`cxsd` 照旧 0，碰不到 PDC 的唤醒问题；`ALC` 撤掉、UFS 修好、ADSP 睡下三样一起的头一夜是同一构建的 `sleeptest`（第 6 步）。挂起时能省几 mA 没人量过。声音：时钟在功放和 AFE 的口停了以后才关，下一次启动再开，和开机以后第一次放音一样；口上还有流（通话里的铃声、提示音）时不关。宿主机测试：kario-bsp 的 `tests/mi2s-clk-test.py` 把 tag 的 `sdm845.c` 放进 ASoC 开、关、拒绝的模型里走 100 遍，打了补丁时每次停下、每次拒绝都发 `QUAD_MI2S_IBIT 0`，不打补丁时失败。QCM6490 的内核（linux-yocto 6.18 的 `sm8250.c`）有同样的错，kario-bsp 的 0024 修它（[28](28-battery.md) §13.2「QCM6490 的电源路径」）。

- 准备：合入这一项以后构建、刷进去的镜像（第 6 步用同一构建目录的 `boot-oneplus-fajita-sleeptest.img`）；扬声器要能响：`ls -l /run/phone-firmware/lib/tfa98xx.cnt` 或 `/lib/firmware/updates/tfa98xx.cnt` 在（§14.144）；USB 控制台的 SSH，第 1–4 步插着线做（bring-up 的唤醒锁让手机醒着，ADSP 睡不睡和手机挂不挂起无关）；插着 SIM 卡，另一部手机；两夜，各拔线 7 小时以上。
- 跑（USB 控制台里）：
  1. 开机两分钟以后，不放声音、不碰手机：

     ```
     head -n 1 /usr/share/phone/source.txt; cat /proc/version
     grep -H . /proc/asound/card0/pcm*p/sub0/status
     A=/sys/kernel/debug/qcom_stats/adsp
     grep -H . $A; sleep 120; grep -H . $A
     ```

  2. 扬声器放一秒沙沙声，再等两分钟：

     ```
     aplay -D plughw:0,2 -d 1 -f S16_LE -r 48000 -c 2 -t raw /dev/urandom
     dmesg | grep -c 'ASoC error'
     sleep 120; grep -H . $A
     ```

  3. 另一部手机打来，接起来说几句（听筒）；开免提说几句，再切回听筒说几句；挂断。两分钟以后 `grep -H . $A`。
  4. 音乐应用放一首歌一分钟，停下；两分钟以后 `grep -H . $A`。
  5. 一夜，刷进去的内核：照 [47](47-6t-checklist-part1.md) §14.19 第 2 项第 7 步那一夜做（插着 SIM 卡，拔线、熄屏、不碰它）；拔线以前 `grep -H . $A > /var/lib/kario-test/adsp-before.txt`，早上插回 `grep -H . $A > /var/lib/kario-test/adsp-after.txt`，再 `phone-dev standby-report -hours N`。
  6. 另一夜，同一构建目录的 `boot-oneplus-fajita-sleeptest.img`：照 [47](47-6t-checklist-part1.md) §14.19 第 2 项第 13 步那一夜做（只 `fastboot boot`，不刷；`/proc/cmdline` 里有 `kario.sleeptest=1`），`adsp-before.txt`、`adsp-after.txt` 和第 5 步一样。
- 应该：
  - 第 1 步：`status` 全是 `closed`；两次之间 `Count` 涨了，`Accumulated Duration` 也涨了（单位是 19.2 MHz 的格，两分钟里睡 100 秒是约 19 亿；上游在一加 6 上没声音时 45 秒睡约 40 秒），读的那一刻 ADSP 睡着时 `Last Entered At` 比 `Last Exited At` 大。019 上（没有这一项）两次的 `Count`、`Last Exited At` 一样。
  - 第 2 步：扬声器响一秒沙沙声；`ASoC error` 是 0；两分钟以后 `Count` 又涨了。
  - 第 3 步：三段双方都听得清，和以前一样；挂断两分钟以后 `Count` 又涨了。
  - 第 4 步：歌从扬声器出来；停下两分钟以后 `Count` 又涨了。
  - 第 5 步：待机报告 `SoC sleep modes' share of the time suspended` 那一行的 `subsystems asleep: adsp` 大于 0 %（019 的三夜都是 0 %；**估计**九成以上，挂起时 ADSP 没活）；`aosd`、`cxsd` 还是 0 %（`ALC` 那一票）；`adsp-after.txt` 的 `Count` 比 `adsp-before.txt` 的大；挂起时的 mA 不比 019 的第一夜（40.9 mA，也是刷进去的内核、插着卡）高，能低多少不知道。
  - 第 6 步：`adsp` 也大于 0 %。这是头一夜三样一起：`cxsd` 的 `Count` 涨了、`cxsd` 大于 0 %，就是 SoC 第一次进了 CX 塌缩；`aosd` 也涨了，就进了 AOSS 睡眠；挂起时的 mA 比 019 的 `sleeptest` 那一夜（35.0 mA）低（**估计**：撤了 `ALC` 的一加 6 约 27 mA，进了 AOSS 睡眠 15–20 mA，[39](39-oneplus-6t.md) §16.16 的表）；闹钟、电源键照 §14.19 第 2 项第 14 步看。
- 不对时：
  - 第 1 步 `status` 不是 `closed`：有东西在放，等它停了再从头做。全是 `closed`、`Count` 不动：看 `source.txt` 的提交是不是合入这一项以后的（不是：镜像里没有这一项，这次不算）；是的话还有别的让 ADSP 醒着，照 §14.19 第 2 项第 12 步再分一次，连同第 1 步的输出发回。
  - 第 2、3、4 步没声音、断断续续、听不清，或 `ASoC error` 不是 0：先停下，抄 `dmesg | grep -i -E 'tfa98xx|ASoC|q6afe|afe'` 和 `journalctl -b -u phone-audiod --no-pager | tail -n 60`，交给负责人。有 `Container file not loaded` 是缺 `tfa98xx.cnt`（§14.144），不是这一项；别的由负责人定要不要退掉 0011（声音比待机要紧）。
  - 第 1–4 步都对，第 5 步 `adsp` 还是 0 %：夜里有东西开着扬声器（压缩包里的 `asound.txt`），连同待机报告发回。
  - 第 6 步卡死、重启、电源键要按几次才亮：照 §14.19 第 2 项第 13、14 步记下。
- 记到：本节（日期、镜像、第 1–4 步每次的 `grep` 和听到的）；[39](39-oneplus-6t.md) §16.16 的实测表（两夜各一行）；[47](47-6t-checklist-part1.md) §14.19 第 2 项；中文和英文一起改。
- 不要：第 1 步时放着音乐或在通话（口上有流，时钟本来就开着）；用别的构建目录的测试启动镜像。

### 14.163 浏览器打不开时各说各的原因：五个网址再看一遍（报告 019 §7.8；2026-12-26；容器里 ✓，GIO 的取消由调试钩子代替；**未上真机**）

报告 019 §7.8：019 的镜像（WebKit 2.52.6）上，`wrong.host.badssl.com`、`untrusted-root.badssl.com` 和飞行模式下的 `example.org` 都是「打不开这个网页 / Operation was cancelled」，不是各自的那句话。现在还没提交的页面碰到 GIO 自己的取消，有网时同一个地址再载（最多两次），没网时写「没有网络」，页面上不再有引擎的英文原话（原因、改动和测试见 [47](47-6t-checklist-part1.md) §14.29「报告 019 §7.8」一段）。开发机容器里的 WebKit 不出这个取消，修没修好只有手机说得了；手机上的日志也回答取消是不是只在新起的 phone-webview 的头一页上有。

- 准备：带这个改动的镜像（2026-12-26 以后合并进来的构建）；联着 Wi-Fi；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）；15 分钟。
- 跑：
  1. 照 [47](47-6t-checklist-part1.md) §14.29「在手机上」的第 1–5 步打开五个网址：`https://kario-selftest.invalid/`、`https://expired.badssl.com/`、`https://wrong.host.badssl.com/`、`https://untrusted-root.badssl.com/`，飞行模式下的 `https://example.org/`。和 019 一样，每个网址都是刚起的浏览器打开的第一页：每个网址之前退出浏览器再打开（`/run/phone/webview.log` 每次多一行 `== <时间> com.phone.browser: …` 就是新起的；不多也照做，记下来）。
  2. 关掉飞行模式，等联上 Wi-Fi，在同一个浏览器里（不退出）再打开 `https://wrong.host.badssl.com/` 和 `https://untrusted-root.badssl.com/`。
  3. `grep -e 'g-io-error' -e 'loading it again' -e 'certificate errors' -e '== ' /run/phone/webview.log | tail -n 30`。
- 拍：第 1 步的五页、第 2 步的两页，每张都拍进标题、原因和灰色一行。
- 应该：
  - 每一页是 §14.29 第 2–4 步的那句话；没有一页的灰色一行是英文的 `Operation was cancelled`（打不开的通用页灰色一行是「错误码：…」）。
  - 第 3 步里有 `(g-io-error-quark 19)` 的，下一行是 `loading it again`，最后是同一个网址的 `certificate errors`；没网那页后面没有 `loading it again`。
- 不对时：哪一页还是「打不开这个网页」，记下它的灰色一行，连同 `grep 'phone-webview: ' /run/phone/webview.log | tail -n 40`、`$W collect` 的压缩包交给负责人；飞行模式那页不对时加上 `ip route; ip -6 route` 的输出（还有没有默认路由）。
- 记到：本节和 [47](47-6t-checklist-part1.md) §14.29（日期、镜像、每页是哪一句、第 3 步有没有 `loading it again`、在哪个网址后面、第 2 步的两页）；对报告 019 §7.8 的回答；中文和英文一起改。
- 不要：登录任何账号；发出带别的网址的 `webview.log`。

### 14.164 用户镜像上插线和不插线的「重启」「关机」：屏幕上出现什么、什么时候、电源键按了多久（报告 019 §5.7、§4.1、§8.4；2026-12-26，wt-userimagereboot；宿主机测试 ✓，QEMU ✓：用户镜像从电源菜单重启后回来了；**未上真机**）

报告 019 里，6T 用户镜像电源菜单的「重启」「确实关机」，按了电源键才开机；「关机」点完马上黑屏，开机要按住电源键「好久」；开发镜像上每次重启都回来了。那次没有日志，时间、插没插线、屏幕上出现了什么也没记，所以原因不知道（[39](39-oneplus-6t.md) §16.24：几种候选，哪些是 6T 自己的）。这一步把这些看清楚。合入这一项以后构建的镜像还会记下每次关机要的是哪种，下一次开机拿它和 PMIC 的开机原因对：问题报告的 `restarts/last.txt` 会说重启是不是变成了关机（`instead: power-off`），以及是什么开的机（`on: kpd`：电源键；`usb`：充电器）。

- 准备：6T 刷合入这一项以后构建的用户镜像（`make product PRODUCT_DEV=1 SKU=oneplus-fajita-t9 KASFILE=yocto/kas/phone-fajita.yml`，同 §14.120），设置好，息屏时间保持 30 秒，电量 30 % 以上；开发者通道照 §14.103 能用（开发者模式开着、电脑已信任），取问题报告用；墙充和它的线，电脑的线；电脑（Linux）上一个终端跑着 `sudo dmesg -wT | grep -i -E 'usb [0-9-]+: (new|USB disconnect)'`，看 USB 的时间；另一部手机把 6T 的屏幕和一个带秒的时钟一起录下来，或者一个秒表；40 分钟。
- 跑（第 1、5、6、7、8 步每步都记下选的时刻，到秒，从那时起屏幕上出现什么、什么时候：黑屏；bootloader 说手机已解锁的警告和一加的标志；黑；Kario 的开机画面；锁屏或待机；关机充电的电池；直到 2 分钟没有变化；步骤没说就什么都别碰）：
  1. 不插线。按住电源键出电源菜单，点「重启」，再确认「重启」。
  2. 第 1 步选了以后 2 分钟，短按一次电源键（马上松开）：亮了什么、什么时候（马上亮锁屏；bootloader 的警告；什么都没有）。
  3. 第 2 步什么都没亮：按住电源键，从按下数秒，直到屏幕亮；记下秒数和最先出现的是什么。
  4. 手机起来以后，插上电脑的线（换掉别的线）：
     ```
     kario device bugreport -o 163-restart.zip
     unzip -p 163-restart.zip restarts/last.txt | head -n 6
     unzip -p 163-restart.zip journal.txt | grep -E 'phone-lastboot|Started Phone shell|phone-shell: (power|screen)' | head -n 20
     ```
     然后拔线。
  5. 插着墙充：再做第 1–3 步，然后第 4 步（`163-restart-charger.zip`）。
  6. 插着电脑的线、终端跑着：再做第 1–3 步，记下 USB 的几行和时间，然后第 4 步（`163-restart-computer.zip`）。
  7. 不插线：「关机」（确认）。一分钟后按住电源键，从按下数秒，直到屏幕亮；记下秒数和最先出现的是什么。然后第 4 步（`163-poweroff.zip`）。
  8. 插着电脑的线、终端跑着：「关机」。记下 2 分钟里屏幕上出现什么和 USB 的几行、时间；然后短按一次电源键（亮了什么）；再按住，数秒，直到屏幕有变化，以及出现的是什么（关机充电的「继续按住开机」进度条，然后 bootloader 的警告、Kario 的开机画面）。然后第 4 步（`163-poweroff-computer.zip`）。
- 应该：
  - 第 1、5、6 步：选了以后 10 秒左右黑屏；然后 bootloader 的警告和标志（手机重启了）；Kario 的开机画面；选了以后一分钟左右出现锁屏或待机；30 秒后又黑。第 2 步马上亮锁屏（重启好了又睡着了），用不着第 3 步。`restarts/last.txt`：`how the boot before ended: normal (shut down to restart)`，`the PMIC's reasons: …` 的 `on:` 里有 `hard-reset`；`journal.txt` 的 `Started Phone shell` 在记下的时刻以后一分钟左右。插着电脑：选的时候 USB 设备断开，20–40 秒后回来（Shell 的 gadget）。
  - 第 7 步：10 秒左右黑屏，一分钟里没动静；按住就开机（秒数是 6T 自己的：PMIC 和 bootloader 的，不是 Kario 的）。`last.txt`：`normal (shut down to power off)`，`on: kpd`。
  - 第 8 步：黑屏几秒后出现关机充电的画面（电池），5 秒后又黑；在关机充电里没有 USB 设备（用户镜像的关机充电不建）；短按亮 5 秒；按住 2 秒进度条满了，起到系统（[28](28-battery.md) §10）。这时 `last.txt` 是关机充电那次开机的（一次重启），不是关机那次的。
- 不对时：
  - 重启以后一直黑着（第 2 步什么都没亮，要做第 3 步）：`last.txt` 第一行是 `shut down to restart, but the phone powered off and was started again by …`，下一行 `normal (shut down to restart; instead: power-off)`：PMIC 没复位、而是把手机关了，把 PMIC 那一行整行发回。是普通的 `normal (shut down to restart)`、`on:` 里有 `hard-reset`：手机确实重启了，只是黑着，那就拿 `Started Phone shell` 的时间对记下的时刻，再看 `screen` 那几行：是起来了又睡了，还是半路卡住了（几分钟都没有 `Started Phone shell`）；`that boot: not recorded`，或者没有 `shut down to restart`：镜像比这一项旧。
  - 2 分钟里屏幕一直黑，第 2 步一按马上亮锁屏：重启好了，没人看时睡了（[39](39-oneplus-6t.md) §16.24 的（三））；记下来，这就回答了报告 019 §5.7 第 3 步。
  - 第 8 步黑屏时有 USB 设备回来：记下时间和名字（电脑上 `dmesg -T | tail -n 20`）；报告 019 §5.7 第 2 步 22 秒时有一个，关机充电不会建它。显示电池时有设备：Kario 的关机充电建了不该建的 gadget。
  - 不管哪种，五个 zip、记下的时间和录像都交给负责人。
- 记到：本节（日期、镜像、每步的时间和出现的东西、按住的秒数、`last.txt` 前几行）；[39](39-oneplus-6t.md) §16.24；中文和英文一起改。这一项的编号协调合并时可能会改。
- 不要：一步做到一半插拔线（多了充电器，PMIC 和 ABL 的做法就变了）；手机开着时按住电源键 10 秒以上（PMIC 自己的复位，[28](28-battery.md) §7）；把一步的问题报告拖到下一次重启或关机以后再取：`last.txt` 只说取报告那次开机的前一次。
- 从 019c 这一轮起改做 §14.169：步骤一样，镜像还会在刚重启过时跳过关机充电，问题报告里也有上一次启动的 journal。

### 14.165 关着 IMS 时的短信（二）：IMS 掉了一分钟，基带重新注册一次网络；发出的短信一条一条按顺序走（报告 019b §4.2 第 3、4 步；2026-12-27，wt-smsnoims；对着模拟的 ModemManager 测过；**未上真机**）

报告 019b（镜像 ae2561f，中国移动的卡）照 §14.145 停了 81voltd：IMS 承载删了，`ims-status` 是 `not-registered`，数据照通。读 `sms-diag-noims-019b.txt`、`ims-019b.txt`、`ims-019b-step8.txt`：

- 第 3 步（收）：B 发的短信 5 分钟多没到；开关一次飞行模式以后两条都到了，`stored in me at index 0`，不带 `over IMS`。那 5 分钟的 DEBUG 里没有一条 NAS 或 WMS 的消息，只有 WDS 的包统计；基带是联合附着的（`ue-mode-operation csps-1`，LTE 的域 `cs-ps`），IMSA 的短信服务是 `unavailable`，EF_SMSS 的「存储满」标志没置。飞行模式关了以后（18:40:58 指示重新打开）18:41:24 和 18:41:43 两条各有一个指示；18:51:39 的 SMS/3 在 IMS 关着时也到了。所以基带和收短信那一路是好的：是网络扣着短信。81voltd 停掉时 IMS 没有注销，网络还当这部手机在 IMS 上，往 IMS 送不到，就记下手机不可达，等手机再出现；手机重新附着，HSS 更新位置、通知短信中心，扣着的才经 SGs 下来。飞行模式的低功耗让基带分离再附着，起的就是这个作用（[39](39-oneplus-6t.md) §11.1）。
- 第 4 步（发）：两条都到了 `sent`（SMS/2 参考号 17、SMS/4 参考号 18），B 先收到第二条，后来才收到第一条。ModemManager 每条短信是一次 QMI 的 raw send（不带 IMS 的那一项，自己也不重发），短信中心回了 RP-ACK 才回「sent」；它不把不同短信的发送排队，telephonyd 来一条就马上发一条。两次发送叠在一起，加上基带自己的重发，就会后发先到。日志里没有发送的时刻，这一条是推断，没有证实；下面第 3 步的新日志行看得出来。两条都没收到送达报告（等了约 10 分钟）。
- 第 5 步 IMS 回来以后两个方向都好。

现在（[04](04-ui-language-telephonyd.md) ModemManager 一节「短信」「射频与移动数据」）：

- IMS 在这个基带上读到过 `registered`，后来读到别的（`not-registered`、`registering`、`limited-registered`），60 秒（telephonyd 的 `--ims-down-wait`）里没回来：telephonyd 让基带重新注册一次网络，和飞行模式一样先关（`Enable` false、低功耗）再开（上电、`Enable` true），每一步一行日志。这时有 IMS 承载连着（81voltd 正重新注册）就再等 60 秒；有通话、正在发的短信、USSD、彩信就等它们完（每 15 秒看一次）；离上次重新注册不到 10 分钟就等到满 10 分钟。重新注册以后 IMS 要再注册上一次，再掉了才会再来，IMS 一直不回来也不会一直开关。这中间拨紧急号码，射频马上开回来。重新注册那十几秒里发的短信等着，联上网络再发。IMS 回来不用重新注册：基带自己在 IMS 上注册，网络就往 IMS 送了。
- 短信一条一条发：上一条的 `Send` 有了回答，下一条才 `Create`；来了 150 秒还没发出去的算失败（phone-smsd 3 分钟就把它当失败）。

- 准备：合入这一项以后构建的整机镜像；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7）；第二部手机 B；`mmcli -m any` 是 `registered`、`lte`；`/usr/libexec/phone-telephonyd/ims-status` 是 `registered`，并且 `journalctl -b -u phone-telephonyd --no-pager | grep 'IMS (VoLTE) registration'` 最后一行是 `phone-telephonyd: IMS (VoLTE) registration: registered`（telephonyd 见过 IMS 注册上，才会重新注册）；20 分钟。
- 跑：
  1. `systemctl stop 81voltd`，记下时刻。§14.145 第 2 步的 `ims-bearers-release: deleted …` 照旧。两分钟后 `journalctl -b -u phone-telephonyd --since -3min --no-pager | grep -E 'IMS \(VoLTE\)|re-regist'`。应该依次是：
     ```
     phone-telephonyd: IMS (VoLTE) registration: not-registered
     phone-telephonyd: IMS (VoLTE) not-registered after it was registered: the modem re-registers on the network in 60 s unless IMS registers again
     phone-telephonyd: IMS (VoLTE) not-registered for 60 s: re-registering on the network (the radio off and on once), so that SMS come and go without IMS
     phone-telephonyd: re-registering: the radio on again
     phone-telephonyd: re-registered on the network on 4G <N> s after the radio came on again
     ```
     （`ims-status` 读到的是 `registering` 时，行里就是 `registering`。）`journalctl -b -u ModemManager --since -3min --no-pager | grep 'state changed'` 有 `disabling`、`disabled`、`enabling`、`registered`，每样一次。状态栏的信号空了十几秒又回来；之后 `ping -c 3 223.5.5.5` 通。记下 `<N>`。
  2. 关着 IMS 收短信（§14.145 第 3 步）：`re-registered` 那行出来以后，`phone-sms-diag -o /var/lib/phone/smsd/sms-diag-noims-019c.txt`，看到 `>>> send a text to this phone now` 时用 B 发一条，记下时刻。应该：一分钟内收到；`grep -E 'new MT message|over IMS' /var/lib/phone/smsd/sms-diag-noims-019c.txt` 有 `new MT message stored in <sm|me> at index N`，不带 `over IMS`；`journalctl -b -u phone-telephonyd --since -3min --no-pager | grep 'in: received'` 有一行 `phone-telephonyd: sms <号> in: received (…)`。
  3. 关着 IMS 发短信（§14.145 第 4 步）：短信应用里给 B 连着发两条「019c-1」「019c-2」，第一条还在发送中就发第二条。应该：两条都 `sent`；B 先收到 019c-1，再收到 019c-2；`journalctl -b -u phone-telephonyd --since -3min --no-pager | grep -E 'sms .* out:|not sent'` 依次是：
     ```
     phone-telephonyd: sms <号1> out: sending (/org/freedesktop/ModemManager1/SMS/<n1>)
     phone-telephonyd: sms <号2> out: waiting for <号1> to be sent
     phone-telephonyd: sms <号1> out: sent (/org/freedesktop/ModemManager1/SMS/<n1>, <S1> s)
     phone-telephonyd: sms <号2> out: sending (/org/freedesktop/ModemManager1/SMS/<n2>)
     phone-telephonyd: sms <号2> out: sent (/org/freedesktop/ModemManager1/SMS/<n2>, <S2> s)
     ```
     （第二条发出时第一条已经 `sent` 了，就没有 `waiting for` 那行，前两行的先后也可能反过来。）没有 `not sent`。记下 `<S1>`、`<S2>`（网络收下每条用的秒数）和 B 收到两条的时刻。
  4. IMS 回来（§14.145 第 5 步）：`systemctl start 81voltd`。应该：一分钟内 `ims-status` 是 `registered`，telephonyd 有 `phone-telephonyd: IMS (VoLTE) registration: registered`，没有新的 `re-registering` 行；B 发一条，收到；给 B 发一条，B 收到。
  5. 十分钟里第二次（可以不做）：第 1 步以后 10 分钟内再 `systemctl stop 81voltd`。应该：`not-registered after it was registered` 之后 60 秒是 `phone-telephonyd: IMS (VoLTE) still not-registered: the last re-registration was less than 10 min ago, the next in <M> s at the soonest`，到第 1 步那次满 10 分钟才有 `re-registering on the network`。做完 `systemctl start 81voltd`。
- 不对时：
  - 第 1 步没有 `after it was registered` 那行：看准备里那条 `grep`，telephonyd 从启动以来没读到过 `registered`，就不会重新注册（照这一项的设计），记下来。有 `re-registering once <…>`：说的就是在等什么（通话、短信、USSD、彩信、基带还没启用）。有 `the re-registration given up`：ModemManager 拒了关射频或上电，抄下那一行。
  - 重新注册了，第 2 步还是收不到：交上 sms-diag 的报告和 telephonyd、ModemManager 这几分钟的日志。那就不是网络扣着等附着，要再查网络那边（SGs 的设置）。
  - 第 3 步 B 先收到 019c-2，而 telephonyd 的日志顺序是对的（`<号1>` 的 `sent` 在 `<号2>` 的 `sending` 之前）：顺序是交给网络以后才乱的，记下 B 收到的时刻，交给负责人。有 `not sent: not sent within 150 s`：网络 150 秒都没收下第一条，记下 `<S1>`。
- 记到：本节；§14.145 第 3、4 步和 §14.66 第 3 步（关着 IMS 时短信到没到、要不要重新注册、多久）；[39](39-oneplus-6t.md) §11.1 81voltd 那一条和 [04](04-ui-language-telephonyd.md) ModemManager 一节的「**未上真机**」；中文和英文一起改。这一项的编号协调合并时可能会改。
- 不要：在跟别人的正经电话里试（通话会挡着重新注册，重新注册又会断掉数据十几秒）；贴号码和短信内容；用 `mmcli -r`（§14.145 第 8 步）。

### 14.166 通话开免提：6T 上对方的声音又响又有回响，对方听不到 6T（报告 019b ★2；2026-12-27，第 019c 轮；宿主机测试 ✓；**未上真机**）

报告 019b §6.0 第 3 步和后面三通：听筒上两边都清楚。开了免提，6T 的扬声器放出来的对方又响又有回响、听不清，对方也听不到 6T。路由做的是对的：audiod 换到了 `Voice Call [Speaker1 Mic]` 和 `plughw:0,2`，内核也挪了语音（`restarting path 6 on ports 22/3 (rx/tx)`）。挂断时麦克风那一串和听筒时一样（`'AMIC MUX7'=ADC4`、TX7 开着，编解码器的 TX7 一直跑到那时），Kario 设的东西里也没有把麦克风放到扬声器的。Kario 这边错的是：扬声器的功放每一通都用它的音乐配置 `MUSIC_48000` 放，而它的容器里还有 `VOICE_48000`。现在 `Speaker1` 通话时选 `VOICE_48000`，之后再选回 `MUSIC_48000`；audiod 的通话日志也写出语音的口、上行的处理和功放的配置（[20](20-audio.md) §10「6T 的配置里缺的」）。两个配置都没有音量档，所以免提通话没有什么能调小。对方为什么听不到还没定，第 4、5 步把三个嫌疑分开：扬声器的声音回到旁边的底部麦克风，DSP 没校准的回声消除因此把上行压住（换成语音配置可能有帮助）；扬声器在 QUAT_MI2S_RX 上时回声消除本身出问题；或者内核重建语音时把上行丢了。

- 准备：一台 6T，刷第 019c 轮的整机镜像（合入这一项和它在 kario-bsp 的改动以后构建的）；第二台手机 B，有人拿着；安静的房间；USB 控制台的 SSH（[39](39-oneplus-6t.md) §7），整项在一次登录里做；15 分钟。
- 跑：
  1. 打电话之前：`amixer -c0 cget name='mono Profile' | tail -n 1`。
  2. 在通话界面拨 B，B 接听。听筒上两边各数到十。
  3. 在通话的选项里打开「免提」；6T 放在桌上，人离它 30 厘米。两边各数到十；B 说听不听得到你，听不听得到自己的回声。然后还在免提上：

     ```
     cat /run/phone/audiod-ucm.json; echo
     for c in 'mono Profile' 'QUAT_MI2S_RX Voice Mixer VoiceMMode1' 'SLIMBUS_0_RX Voice Mixer VoiceMMode1' 'VoiceMMode1 TX Topology'; do echo "$c $(amixer -c0 cget name="$c" | tail -n 1)"; done
     dmesg | grep -e 'restarting path' -e 'failed to restart' -e tfa98xx | grep -v 'reg=0x' | tail -n 8
     ```

  4. 关掉「免提」（回到听筒）：两边再各数到十。然后 `dmesg | grep 'restarting path' | tail -n 1`。
  5. 只在第 3 步 B 什么都听不到时做：
     1. 打开「免提」，然后在通话界面保持通话、再恢复（q6voiced 重新打开语音 PCM，语音在扬声器的口上从头开始）：两边各数到十；B 听得到你吗？
     2. 关掉「免提」。在听筒上 `amixer -c0 cset name='VoiceMMode1 TX Topology' 69488`（下一个语音会话不做回声消除和降噪；这不是 `Voice Mixer` 控件，什么都不挪），再打开「免提」：两边各数到十；B 听得到你吗，听得到自己的回声吗？然后 `amixer -c0 cset name='VoiceMMode1 TX Topology' 69489` 设回去（重启也会回去）。
  6. 在免提上挂断。然后：

     ```
     journalctl -u phone-audiod -b | grep -e 'call start' -e 'call end' -e 'call routing' | tail -n 4
     amixer -c0 cget name='mono Profile' | tail -n 1
     ```

  7. 在设置里试听一个铃声。
- 应该：
  - 第 1、6 步：`: values=0`（`MUSIC_48000`；各项的编号：0 是 `MUSIC_48000`，1 是 `VOICE_48000`）。
  - 第 2 步：两边都清楚，和 019b 一样。
  - 第 3 步：免提里的对方比 019b 清楚、不那么嗡（也可能小声一些）；B 听得到你。`audiod-ucm.json` 有 `"devices":["Speaker1","Mic"]` 和 `"out":"speaker"`；amixer 几行是 `mono Profile   : values=1`、`QUAT_MI2S_RX Voice Mixer VoiceMMode1   : values=on`、`SLIMBUS_0_RX Voice Mixer VoiceMMode1   : values=off`、`VoiceMMode1 TX Topology   : values=69489`；dmesg 有一行 `restarting path 6 on ports 22/3 (rx/tx)`，没有 `failed to restart`。
  - 第 4 步：听筒上两边都清楚；dmesg 有 `restarting path 6 on ports 2/3 (rx/tx)`。
  - 第 6 步：`call end: Voice Call [Speaker1 Mic], then HiFi [Speaker]; …`，结尾是 `'SLIMBUS_0_RX Voice Mixer VoiceMMode1'=off, 'QUAT_MI2S_RX Voice Mixer VoiceMMode1'=on, 'VoiceMMode1 TX Topology'=69489, 'mono Profile'=VOICE_48000`；没有 `call routing` 那行。
  - 第 7 步：铃声和这一轮以前一样响。
- 不对时：
  - 第 4 步回到听筒 B 也听不到：内核重建时把上行丢了（kario-bsp 的 q6voice 补丁，[47](47-6t-checklist-part1.md) §14.27）。交上第 3、4 步的 dmesg 几行、第 6 步的日志几行和第 5.1 步的结果。
  - 第 4 步 B 又听得到了，第 3 步听不到：上行只在免提上停。第 5.1 步 B 听得到：内核往扬声器的口上重建时把它丢了，从头开始就不丢；照上一条交。只有第 5.2 步 B 听得到：免提上是 DSP 的回声消除把上行压住了；记下两边听到的回声有多大。然后负责人决定：免提上关掉回声消除（对方会听到回声），还是免提通话改用离扬声器远的顶部麦克风（还没做，[20](20-audio.md) §10）。第 5.2 步也听不到：交上第 3 步的输出和两边听到的。
  - 打开「免提」以后通话留在听筒上，第 6 步的日志有一行 `call routing` 提到 `mono Profile`：功放的容器没加载（§14.144）。跑 `dmesg | grep tfa98xx | grep -v 'reg=0x' | tail -n 5`，交上来。
  - 第 3 步还是和 019b 一样又响又有回响，而 `mono Profile   : values=1`：换配置耳朵听不出差别。记下来：免提通话没有通话音量可调小（[20](20-audio.md) §10）。
  - 第 1 步或第 6 步打出 `values=1`：抄下第 6 步的日志几行交上来。
- 记到：本节（日期、镜像、第 2–5 步两边各听到什么、第 3 步和第 6 步的输出）；[47](47-6t-checklist-part1.md) §14.27；[20](20-audio.md) §10「6T 的配置里缺的」和 [39](39-oneplus-6t.md) §11 通话的声音那一条的「**未上真机**」；中文和英文一起改。这一项的编号协调人合并时可能会变。
- 不要：手动改 `Voice Mixer` 控件（[47](47-6t-checklist-part1.md) §14.27 的「不要」）；把拓扑留在 69488（第 5.2 步设回去）；拨紧急号码试，或在跟别人的正经电话里试。

### 14.167 通话静音不再断开麦克风：静音时对方听不到，取消后马上又听得到，听筒、免提上都是（报告 019b §4.1 第 5 步；2026-12-27，wt-callunmute；单元测试 ✓，旧代码上会失败；**未上真机**）

报告 019b §4.1 第 5 步（§14.110 的第 5 步）：6T 听筒通话中点「静音」，对方先听到一声忙音一样的声音，然后什么也听不到；「取消静音」以后对方还是听不到。journal 里开始那行是 `Voice Call [Earpiece Mic]`，结束那行是 `Voice Call [Earpiece]`，控件里 `'ADC MUX7'=DMIC, 'AMIC MUX7'=ZERO`（正常的通话是 `AMIC`、`ADC4`）；dmesg 里正好在点静音那一刻有 `underflow error on TX port 7`。以前静音是在通话设置里去掉 `Mic`，它的关闭序列在通话的采集流跑着时把编解码芯片的两个 mux 扳走，SLIMbus 的发送口断了流。现在静音时 `Mic` 留着，audiod 只把 `DEC7 Volume`（底部麦克风那个抽取器的数字增益）调到最低（0，即 −84 dB），取消时还给它原来的值，通路一点不动（原因和改动：[20](20-audio.md) §10「静音」）。要看的：静音时对方真听不到、也没有那一声，取消后马上又听得到；听筒、免提都是；日志和 amixer 说的和听到的一样。

- 准备：合入这一项以后构建的整机镜像装在 6T 上，插着能打电话的 SIM 卡，连着 USB 控制台（[39](39-oneplus-6t.md) §7）；另一部手机 B（019b 那台就行）；安静的屋子，两个人一人一部（一个人的话把两部隔开放，戴上 B 的耳机）；15 分钟。
- 跑：
  1. 6T 的控制台：`date '+%F %T'`，记下时间。`journalctl -u phone-audiod -b | grep 'call microphone'`。再开一个控制台跑着 `journalctl -u phone-audiod -f | grep -e 'call start' -e 'call end' -e 'call mute' -e 'call routing'`，看每一步出来的行。
  2. 用 B 打 6T，在 6T 上接听（听筒）。两边各说一句，确认都听得到。`amixer -c 0 cget name='DEC7 Volume' | grep ': values'`。
  3. 6T 的通话界面「选项」里点「静音」。6T 这边对着底部麦克风从一数到十，问 B 听到什么（什么都没有；一声；隐约的说话声）。静音着跑：

     ```
     for c in 'DEC7 Volume' 'ADC MUX7' 'AMIC MUX7'; do echo "$c $(amixer -c 0 cget name="$c" | grep ': values')"; done
     cat /run/phone/audiod-ucm.json; echo
     ```

  4. 「选项」里点「取消静音」，马上数到十，问 B 听到没有、从第几个数开始听到。再跑一次第 3 步的两行。
  5. 「选项」里开「免提」，两边各说一句。再做一遍第 3、4 步。
  6. 再点一次「静音」，静音着让 B 挂断。看第 1 步那个控制台出来的行，然后再跑一次第 3 步的第一行。
  7. `journalctl -u phone-audiod -b --since '<第 1 步的时间>' > /tmp/audiod-journal-167.txt`；`dmesg | grep -i -e wcd934x -e slim -e q6voice -e q6afe > /tmp/call-dmesg-167.txt`；取回这两个文件。
- 应该：
  - 第 1 步：`phone-audiod: call microphone: Mic on plughw:O6T,1; muted by 'DEC7 Volume' at its floor`。
  - 第 2 步：`call start: Voice Call [Earpiece Mic], microphone plughw:O6T,1; …, 'ADC MUX7'=AMIC, 'AMIC MUX7'=ADC4, …, 'DEC7 Volume'=75`；amixer 打 `: values=75`（下面的 75 都是这一步的值，019b 上是 75；不是 75 时照这一步的值对）。
  - 第 3 步：B 什么也听不到，没有那一声；出来一行 `call mute: 'DEC7 Volume' at its floor 0 (75 before)`；打出 `DEC7 Volume : values=0`、`ADC MUX7 : values=1`、`AMIC MUX7 : values=4`（amixer 给枚举打项的编号：`ADC MUX7` 的 1 是 `AMIC`，`AMIC MUX7` 的 4 是 `ADC4`，和通话开始时一样；019b 坏的时候是 0 和 0，`DMIC` 和 `ZERO`）；`audiod-ucm.json` 的 `devices` 里有 `Mic`，有 `"mute_saved":"75"`。
  - 第 4 步：B 从第一、二个数就听得到；出来一行 `call mute off: 'DEC7 Volume' back to 75`；`DEC7 Volume : values=75`，两个 mux 还是 1 和 4；`mute_saved` 没了。
  - 第 5 步：和第 3、4 步一样，只是 `audiod-ucm.json` 的设备是 `Speaker1`、`Mic`；换免提时不出 `call mute`。
  - 第 6 步：先出 `call end: Voice Call [Speaker1 Mic], then HiFi [Speaker]; …, 'ADC MUX7'=AMIC, 'AMIC MUX7'=ADC4, …, 'DEC7 Volume'=0`，接着 `call mute off: 'DEC7 Volume' back to 75`；挂断后 `DEC7 Volume : values=75`（下一通不从静音开始）。
  - 第 7 步：`call-dmesg-167.txt` 里通话中间（不是挂断那一刻）没有 `underflow error on TX port 7`；journal 里没有 `call routing`、`Mic left out instead`。
- 不对时：
  - 出 `call mute: … Mic left out instead`：控件读不到或不是静音的增益，audiod 照旧去掉了 `Mic`；把那一行和 `amixer -c 0 cget name='DEC7 Volume'` 的全部输出交回。
  - 点了静音、一行 `call mute` 也没有：audiod 没收到静音；交回 `journalctl -b -u phone-telephonyd | tail -n 40` 和 `grep -i mute /run/phone/shell.log | tail -n 20`。
  - 静音着 B 还隐约听得到：−84 dB 不够低，记下听到的有多响（和不静音比）。
  - 有 `call mute off`、`DEC7 Volume` 是 75，B 还是听不到：通路本身的事；交回第 7 步的两个文件和 `head -n 20 /proc/asound/card0/pcm1c/sub0/status`（应该是 `RUNNING`）。
  - 静音或取消的那一刻 B 听到一声：记下是哪一下、免提还是听筒，对一下 dmesg 那一秒有没有 `TX port 7`。
- 记到：本节（日期、镜像、B 和网络：VoLTE 还是 2G、3G，每一步 B 听到的，第 3 步的输出）；[20](20-audio.md) §10 开头的状态、「静音」的「**未上真机**」和到手机上看的清单里「静音」那一条；对报告 019b §4.1 第 5 步的回答；中文和英文一起改。这一项的编号协调合并时可能会改。
- 不要：拨紧急号码试；在跟别人的正经电话里试；通话中自己用 amixer 设 `DEC7 Volume`（audiod 记着的原来的值就不对了）。

### 14.168 通话以后 ADSP 还睡得着：刷进去的内核在通话停下时撤掉它的 SLIMbus 通道（报告 019b ★3、§6.0；2026-12-27，wtb-adspaftercall；宿主机测试 ✓，内核编过；**未上真机**）

报告 019b §6.0：第 3 步那通电话（听筒 → 免提 → 挂断）以后，ADSP 的 `Count` 停在 193 再也不动；关蓝牙、拆声卡、拆 SLIMbus 都不行，`reboot` 以后又睡了；重启后放歌一分钟照睡，再打一通（听筒 → 免提 → 挂断）又停在 99。停住的时刻是通话接起来的时候，不是换免提的时候：那次开机的内核日志 1575.23 秒有 `SLIM SAT: Rcvd master capability`（SLIMbus 断过电，NGD 重新报到），ADSP 最后一次醒来在常开计数器的 30328352568（1579.6 秒，减 4.7 秒约是内核的 1574.9 秒）；以后的几通电话再没有这一行（总线一直没断电）。原因（读 Kario 内核 `sdm845-7.1-rc1-r0` 的源码，在宿主机上跑它的代码；**没在手机上证实**）：6T 的通话走 SLIMbus（WCD9340 的 RX0 给听筒、TX7 接麦克风；免提时下行换到扬声器的 `QUATERNARY_MI2S_RX`，麦克风还在 SLIMbus 上），SLIMbus 的管理者是 ADSP。AP 这边的 SLIMbus 控制器（Qualcomm NGD，`qcom-ngd-ctrl`）在流启动时让 ADSP 定义并激活通道（`SLIM_USR_MC_DEF_ACT_CHAN`）；流停下时 SLIMbus 核心发的撤通道消息是「核心消息」，NGD 直接丢掉，它自己又没有 `disable_stream`。所以第一通电话的通道一直在 ADSP 里开着，ADSP 和总线都不断电，直到重启；拆声卡、拆 NGD 都不发撤通道的消息，所以 §14.19 第 12 步拆了也不动。音乐走 `QUATERNARY_MI2S_RX`（I2S），不碰 SLIMbus，所以不触发。照这个原因，只用听筒的通话也会停住，不只是免提（019b 停住前的那几通都是先听筒后免提，只用听筒的一通没在刚开机时试过）。

修在内核：上游 `099460e42aa8`（Viken Dadhaniya，v7.4-rc1）给 NGD 加上 `disable_stream`：流停下时发一条撤通道的消息（`SLIM_USR_MC_CHAN_CTRL`，remove），再让 ADSP 重新配置一次。kario-bsp 给 `linux-sdm845`（刷进去的内核）加了它，补丁 0012（tag 的 probe 没有上游后来的改动，那一段往后挪了 13 行，改的行和上游一样）。NGD 的驱动 `slim-qcom-ngd-ctrl` 是模块，在 userdata 上，`fastboot boot` 的测试内核也用它（同 §14.162），所以进了刷进去的内核以后 `alctest`、`sleeptest` 也带着。Kario 不用改：用户态发不了撤通道的消息。声音：通道在流停下时撤掉，下一通再定义、激活，和开机以后的第一通一样；上游加它，本来就是为了不在通道开着时换频率，免得 ADSP 崩溃。宿主机测试：kario-bsp 的 `tests/slim-chan-test.py` 把 tag 的 SLIMbus 核心、NGD 和 WCD934x 的流代码放在一个记着通道的假 ADSP 上，走 100 通电话（RX0 和 TX7 的打开、启动、停下、关闭）：打了补丁时每次停下以后 ADSP 里没有开着的通道；不打补丁时从第一通起 144、135 两个通道一直开着（AP 这边的运行时电源计数都回到 0，开着的是 ADSP 那边），测试失败。QCM6490 没有这个错：WCD9370 在 SoundWire 上，扬声器在 `PRIMARY_MI2S_RX`，没有 SLIMbus。

- 准备：合入这一项以后构建、刷进去的镜像；扬声器能响（§14.144）；USB 控制台的 SSH，插着线做（bring-up 的唤醒锁让手机醒着，ADSP 睡不睡和手机挂不挂起无关）；插着 SIM 卡，另一部手机。开始以前重启一次（`systemctl reboot`），做完第 2 步以前不打电话、不放声音。
- 跑（USB 控制台里）：
  1. 开机两分钟以后，不放声音、不碰手机：

     ```
     head -n 1 /usr/share/phone/source.txt; cat /proc/version
     grep -H . /proc/asound/card0/pcm*/sub0/status
     A=/sys/kernel/debug/qcom_stats/adsp
     grep -H . $A; sleep 120; grep -H . $A
     ```

  2. 另一部手机打来，用听筒接，说几句，不开免提，挂断。挂断以后马上：

     ```
     dmesg | grep -E 'SLIM SAT|overflow|underflow|TX timed out|TID'
     grep -H . $A; sleep 120; grep -H . $A
     ```

  3. 再打来一通，用听筒接，说几句，开免提说几句，挂断；然后和第 2 步一样。
  4. 再打来一通，听筒 → 免提 → 听筒 → 挂断（019b 第 3 步那样）；然后和第 2 步一样。
  5. 音乐应用放一首歌一分钟，停下；`sleep 120; grep -H . $A`。
  6. `journalctl -b -u phone-audiod --no-pager | grep -E 'call (start|end)|output plughw'`；`dmesg > /var/lib/kario-test/slim-dmesg.txt`。
- 应该：
  - 第 1 步：`status` 全是 `closed`；两次之间 `Count` 涨了，`Accumulated Duration` 涨了约 19 亿格以上（单位是 19.2 MHz 的格，两分钟里睡 100 秒以上；019b 第 1 步是 120.0 秒）。
  - 第 2 步：双方听得清；`dmesg` 里接起来那一刻有一行 `SLIM SAT: Rcvd master capability`（总线断过电，**估计**）；没有 `TX timed out`、`TID`；挂断两分钟以后 `Count` 又涨了，`Accumulated Duration` 又涨约 19 亿格以上。没有这一项的内核（019b）**估计**在这一步就停住：两次的 `Count` 一样。
  - 第 3、4 步：每通接起来时又多一行 `SLIM SAT: Rcvd master capability`（**估计**）；挂断两分钟以后 `Count` 又涨了（019b 停在 193、99）。免提的声音（回声大、对方听不到）是 019b ★2，另一项；这里只看 `Count`。
  - 第 5 步：歌从扬声器出来；两分钟以后 `Count` 又涨了。
- 不对时：
  - 第 1 步 `Count` 就不动：不是这一项，照 §14.162 的「不对时」。
  - 第 2 步以后 `Count` 不动：看 `source.txt` 的提交是不是合入这一项以后的、`/proc/version` 是不是刷进去的内核（不是就不算）；是的话，抄 `dmesg | grep -i -E 'slim|wcd934x|q6voice|q6afe'` 和第 6 步的输出，连同两次 `grep` 交给负责人：还有别的让 ADSP 醒着。
  - 第 2 步对、第 3 或第 4 步以后 `Count` 不动：换免提还留下了什么；抄同样的东西交给负责人（第 2 步对说明通道撤掉了）。
  - 通话没声音、断断续续，或 `dmesg` 里有 `TX timed out`、`Fail to allocate TID`、ADSP 重启（`remoteproc` 的 `crash`）：先停下，抄 `dmesg` 和第 6 步的输出，交给负责人，由负责人定要不要退掉 0012（通话比待机要紧）。
- 记到：本节（日期、镜像、每步的两次 `grep`、`SLIM SAT` 那几行、听到的）；§14.162 的第 3 步；[39](39-oneplus-6t.md) §16.16；中文和英文一起改。这一项的编号协调合并时可能会改。
- 不要：第 2 步以前打电话或放声音（那样就看不出只用听筒的一通自己会不会停住）；`grep` 的时候放着音乐或在通话（口上有流，ADSP 本来就醒着）。

### 14.169 用户镜像的「重启」插线、不插线都回到锁屏；「关机」再开机（报告 019b ★6、§5.2；报告 019 §5.7；2026-12-27，wt-rebootpoweroff；宿主机测试 ✓，QEMU ✓：像断电那样结束了 QEMU 的重启、接着一次关机充电的开机，到了 Shell；**未上真机**）

报告 019b（★6、§5.2）里，和报告 019 §5.7 一样，6T 用户镜像电源菜单的「重启」让手机关着了；手动开机，经过 ★1 的 bootloop 以后到了锁屏。那以后没取问题报告，原因还不知道（[39](39-oneplus-6t.md) §16.24）。有一种可能的原因现在处理了：插着线时重启变成了断电，PMIC 因为充电器又把手机开起来，ABL 进关机充电，关机充电的画面 5 秒后熄灭。合入这一项以后构建的镜像改为进系统，内核日志里写 `phone-charger-generator: androidboot.mode=charger, but the boot before was shut down to restart: booting the system`（[28](28-battery.md) §10「刚重启过」）。不插线时没有东西把这样的手机再开起来；这一步看清是哪一种。问题报告里现在还有上一次启动的 journal 的结尾（`journal-before.txt`），出了问题的重启也有日志可以交回去。

- 准备：6T 刷合入这一项以后构建的用户镜像（`make product PRODUCT_DEV=1 SKU=oneplus-fajita-t9 KASFILE=yocto/kas/phone-fajita.yml`，同 §14.120）；照报告 019b §5.2 设置好（走完向导，设锁屏 PIN），息屏时间保持 30 秒，电量 30 % 以上；开发者通道能用（开发者模式开着、电脑已信任，§14.103）；墙充和它的线，电脑的线；电脑（Linux）上一个终端跑着 `sudo dmesg -wT | grep -i -E 'usb [0-9-]+: (new|USB disconnect)'`；另一部手机把 6T 的屏幕和一个带秒的时钟一起录下来；45 分钟。镜像里 ★1 的 bootloop（报告 019b）要是还在，开机时可能先循环几次：记下来，接着做。
- 跑（第 1、4、5、6、7 步每步都记下选的时刻，到秒，从那时起屏幕上出现什么、什么时候：黑屏；bootloader 说手机已解锁的警告和一加的标志；Kario 的开机画面；锁屏；关机充电的电池；直到 2 分钟没有变化；步骤没说就什么都别碰）：
  1. 不插线。按住电源键出电源菜单，点「重启」，再确认「重启」。
  2. 选了以后 2 分钟屏幕还黑着：短按一次电源键（马上松开），记下亮了什么（马上亮锁屏；bootloader 的警告；什么都没有）。什么都没亮：按住电源键，从按下数秒，直到屏幕亮；记下秒数和最先出现的是什么。
  3. 出现锁屏以后：解锁，插上电脑的线（换掉别的线），然后
     ```
     kario device bugreport -o 169-restart.zip
     unzip -p 169-restart.zip restarts/last.txt | head -n 8
     unzip -p 169-restart.zip dmesg.txt | grep -e phone-charger-generator -e 'PON reasons'
     unzip -p 169-restart.zip journal-before.txt | tail -n 40
     ```
     然后拔线。
  4. 插着墙充：再做第 1–3 步（`169-restart-charger.zip`）。
  5. 插着电脑的线、终端跑着：再做第 1–3 步，记下 USB 的几行和时间（`169-restart-computer.zip`）。
  6. 不插线：「关机」（确认）。一分钟后按住电源键，从按下数秒，直到屏幕亮；记下秒数和最先出现的是什么。然后第 3 步（`169-poweroff.zip`）。
  7. 插着电脑的线、终端跑着：「关机」。记下 2 分钟里屏幕上出现什么和 USB 的几行、时间；然后按住电源键 2 秒（进度条满了，起到系统）。然后第 3 步（`169-poweroff-computer.zip`）。
- 应该：
  - 第 1、4、5 步：选了以后一分钟左右自己出现锁屏，30 秒后又黑（息屏时间）；第 2 步一短按马上亮。`last.txt`：`how the boot before ended: normal (shut down to restart)`，PMIC 那一行说它是怎么回来的：`on: hard-reset`（重启复位了手机，本来就该这样）；或者只在插着线时，`on: usb`（充电器），第一行 `shut down to restart, but the phone powered off and was started again by a charger (USB)`，`dmesg.txt` 里有 `phone-charger-generator: … booting the system` 那一行：重启变成了断电，充电器把手机开起来，Kario 接着进了系统（这一项）。`journal-before.txt` 的结尾是关机：`phone-lastboot: this boot ended as it should: shutting down to restart` 和 systemd 的最后几行。
  - 第 6 步：10 秒左右黑屏，一分钟里没动静；按住就开机。`last.txt`：`normal (shut down to power off)`，`on: kpd`。
  - 第 7 步：黑屏几秒后出现关机充电的电池，5 秒后又黑；按住就起到系统（[28](28-battery.md) §10）。这时 `last.txt` 是关机充电那次开机的（`normal (shut down to restart)`，按住时的重启），`journal-before.txt` 也是那次的，里面有 `phone-charger-generator: androidboot.mode=charger: booting phone-charger.target`。
- 不对时：
  - 第 1 步一直黑，第 2 步短按什么都没亮（要按住）：`last.txt` 第一行是 `shut down to restart, but the phone powered off and was started again by the power key`：PMIC 没复位、而是把手机关了，没插线就没有东西再把它开起来；把 PMIC 那一行整行发回。第 4、5 步也这样（是 `by a charger` 却没有生成器那一行，或者屏幕上出现了关机充电的电池）不该再出现：全部发回。
  - `on: hard-reset` 却一直黑：手机确实重启了；拿 `journal-before.txt` 和 `journal.txt` 的时间对记下的时刻，看是起来了又睡了，还是半路卡住了。
  - `last.txt` 里没有 `shut down to restart`（或者 `that boot: not recorded`）：重启没走到 phone-lastboot 停下那一步，或者镜像比这一项旧；这时 `journal-before.txt` 的最后几行就是手机在那以前做的最后的事。
  - 手机黑着，电源键按了没用，要按住 10 秒以上：卡住了；按住是 PMIC 自己的复位，`last.txt` 说 `reset` 和原因，`journal-before.txt` 看得出关机停在哪儿。
  - 第 2 步一短按马上亮锁屏：重启好了，没人看时睡了；记下来。
  - 不管哪种，几个 zip、记下的时间和录像都交给负责人。
- 记到：本节（日期、镜像、每步的时间和出现的东西、按住的秒数、`last.txt` 前几行、`dmesg.txt` 里有没有生成器那一行）；[39](39-oneplus-6t.md) §16.24；中文和英文一起改。这一项的编号协调合并时可能会改。
- 不要：一步做到一半插拔线（多了充电器，PMIC 和 ABL 的做法就变了）；手机开着时按住电源键 10 秒以上，除非卡住了（PMIC 自己的复位，[28](28-battery.md) §7）；把一步的问题报告拖到下一次重启或关机以后再取：`last.txt` 和 `journal-before.txt` 只说取报告那次开机的前一次。
