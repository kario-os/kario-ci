# GPU 渲染：上屏、合成、光栅

> 状态：GPU 合成（L1，包括 L0：经 EGL/GBM 上屏）已实现，可选：设了 `PHONE_PAINT_GPU=1`，或者没设而板子的 `paint_gpu` 是 `compose` 时用（§3；所有板子都是 `off`，第一版就这样，为什么和 6T 什么时候改见 §11）；CPU 路径仍是默认和回退，GPU 路径上的渲染器崩了、起不来、发热时 Shell 让它回到 CPU（§11.3，2026-11-30，开发机上测过，**未上真机**）；构建开关 `PHONE_PAINT_GPU_DEFAULT`（`yocto/kas/paint-gpu.yml`）出一个默认在 GPU 上合成的镜像，板子不变（§3，给一加 6T 的测试镜像用）。在 QEMU 上用软件 GPU 验证过（Mesa 的 softpipe，经 kms_swrast，QEMU 的 2D virtio-gpu）：GBM surface、翻页、在沙箱里、和 CPU 路径一样的画面、中途退回 CPU（§7）。一加 6T（Adreno 630）上 2026-11-28 用上了（报告 009：测试镜像和 GPU 测试镜像都是 `phone-paint: gpu: composing with FD630`，§6、§10 末尾）：报告 008 的 GPU 测试镜像上沙箱挡住了 Mesa 找设备、退回 CPU 画，2026-11-27 改了，固件也放进了 initramfs（§4、§5）；6T 上 GPU 两条路的帧时间都比 CPU 路径慢，功耗没量（§10）；Mali、PowerVR 都没试过（要确认的见 [39](39-oneplus-6t.md) §8.1）。GPU 光栅化（L2）也已实现，可选（`PHONE_PAINT_GPU=raster`）：开发机的 llvmpipe 上 GPU 画的每种操作和 CPU 逐字节相同；6T 上只跑过门槛的计量（报告 009），值不值得**未上真机**（§9）。显示和 GPU 是两个 DRM 设备时在 GPU 的 render node 上渲染、交给显示设备翻页（§4.1；QEMU 上用 card 的第二个文件验证，真的两个设备**未上真机**）；颜色滤镜和放大镜在 GPU 路径上做，不再让 GPU 让开（§4.2）；翻页被拒时日志写出内核看到的 CRTC、平面和帧缓冲（§4.3）。合成和上屏两遍只画变了的地方（上屏按 `EGL_EXT_buffer_age`），等 GPU 做完的时间从交换里分出来，每一帧的交出分段记下、慢的写进日志（§4.4，2026-11-29，开发机的 llvmpipe 上验证，**未上真机**）；转场的步直接画进面板的缓冲，不再经一张步图再拷一遍（§4.6，同上）；原子提交和 fence fd **未实现**（§4.6 末尾）。视频是 GPU 合成的一层，新的一帧 CPU 不画、只上传源的帧（§4.7，2026-11-30，llvmpipe 上验证，**未上真机**）；视频的帧当 dmabuf 导入、不再上传（§4.7.1，2026-12-12，GitHub runner 的 llvmpipe 上验证，**未上真机**）。上真机前做了什么、每类芯片还要什么：§10。
> 范围：phone-paint 的内部（[23](23-renderer-protocol.md) §2：协议 `phone.frame/1` 不变；GPU 合成时 `ready` 的 `features` 里有 `gpu`）。具体做法和在 llvmpipe 上的耗时见 [37](37-motion.md) §5 第 8 条和 §2.4。

## 1. 现状

| 部分 | 状态 | 在哪里 |
|------|------|------|
| L0：经 GBM surface、EGL 和 KMS 翻页上屏 | ✓ 是 L1 的最后一遍；QEMU 上验证过（softpipe）；一加 6T 上 2026-11-28 经 freedreno 上屏（报告 009，§6）；只画缓冲落后的（buffer age）、显式等 GPU、交出分段（§4.4）、转场的步直接画进面板的缓冲（§4.6），llvmpipe 上验证，**未上真机**；原子提交**未实现** | `paint/src/gpu.rs`（`show`）、`paint/src/gbm.rs`、`paint/src/kms.rs`（`scan_out`） |
| L1：CPU 画各图层，GPU 上传变了的部分、合成、跑转场、上屏 | ✓ 可选（`PHONE_PAINT_GPU=1`）；画面在开发机上用 llvmpipe 无头验证过，在 QEMU 的屏幕上用 softpipe 验证过；一加 6T 上 2026-11-28 用上了（报告 009，帧时间 p95 约 17.5 ms，比 CPU 路径慢，§10） | [37](37-motion.md) §5 第 8 条 |
| 软件光栅器当试验台 | ✓ `PHONE_PAINT_GPU=soft`（只用于测试，§3） | `gpu::Ask` |
| 在沙箱里启动 | ✓ 已定，QEMU 上验证过（Landlock、seccomp、nobody），§4；一加 6T 上 Landlock 挡住了 Mesa 找设备，硬件 GPU 起不来，2026-11-27 改成给 GPU 路径放开 `/dev/dri` 的列表和设备的 sysfs 目录（§4），2026-11-28 6T 上 ✓（报告 009：没有 `MESA-LOADER` 的错，`composing with FD630`） | `paint/src/main.rs`、`kms::Reads` |
| 镜像里的 Mesa | ✓ 开源 QEMU 镜像构建过（softpipe，不带 LLVM，17.5 MB）；产品镜像用同一段 kas，这一批**没有构建**；一加 6T 的配置加了 freedreno，2026-11-25 构建过，2026-11-28 在 6T 上用上了（报告 009，§5）；`paint_gpu` 不是 `off` 的镜像没有板子 GPU 的 Mesa 驱动时构建失败（`phone-gpu.bbclass`，§5） | `yocto/kas/phone-qemuarm64.yml`（`gpu`）、`yocto/kas/phone-fajita.yml`、`phone-gpu.bbclass` |
| GPU 固件在 initramfs 里 | ✓ 一加 6T：msm 开机绑定时就有固件（`PHONE_INITRAMFS_FIRMWARE`，§5），2026-11-28 6T 上 ✓（报告 009：开机 5.6 秒加载上 `a630_sqe.fw`、`a630_gmu.bin`，没有 `-2`） | `phone-initramfs.bb`、`yocto/kas/phone-fajita.yml` |
| QEMU 检查 | ✓ `make yocto-gui-gpu`（§7） | `yocto/qemu-gui-gpu.sh`、`yocto/gui-compare.py` |
| virtio-gpu-gl（virgl） | **没跑**：这台构建机没有 render node（§7.3） | — |
| L2：GPU 光栅化 | ✓ 可选（`PHONE_PAINT_GPU=raster`）；开发机的 llvmpipe 上逐字节核对过；6T 上 2026-11-28 跑过门槛的计量（报告 009，§10），值不值得**未上真机**（§9） | `paint/src/raster.rs`、`paint/src/scan.rs` |
| 按板子定默认 | ✓ `sku.json` 的 `paint_gpu`（`off`、`compose`、`raster`），环境变量优先；所有板子都是 `off`，第一版就这样（§11.2） | `sku/boards/*.toml`、`tools/sku.py`、`shell/sku.go`、`gpu::Ask::choose` |
| GPU 路径失败、发热时回到 CPU | ✓ 渲染器自己接住起不来和用着出错的（§2 末尾）；接不住的（崩了、启动时退出）和发热（displayd 的热限，2026-12-04 起也看 Shell 自己的发热档）由 Shell 让渲染器重起在 CPU 上（§11.3，2026-11-30）；开发机上用脚本当渲染器测过，**未上真机** | `shell/gpuguard.go`、`shell/watchdog.go`、`programs/displayd/main.go` |
| 渲染器用的 CPU | ✓ `paint-stats.json` 的 `cpu_time`、`perf.txt` 每条路一行 `renderer CPU`，给几条路比功耗（§11.1，2026-11-30）；6T 上**未上真机** | `paint/src/perf.rs`（`Cpu`） |
| GPU 忙了多久 | ✓ 渲染器在沙箱里读不到自己的 fdinfo，Shell 替它读内核按进程记的 `drm-engine-*`、`drm-cycles-*`，在 `stats` 里给它；`paint-stats.json` 的 `gpu_time`、`perf.txt` 每条路一行 `renderer GPU`（§11.1，2026-12-09）；开发机上用 6T 那样的 fdinfo 测过（开发机的内核没有这些计数），6T 上**未上真机** | `shell/gputime.go`、`paint/src/perf.rs`（`gpu_time`） |
| 按镜像定默认（构建开关） | ✓ `PHONE_PAINT_GPU_DEFAULT` 盖过板子写进镜像的 `sku.json`，`yocto/kas/paint-gpu.yml` 设成 `compose`；一加 6T 的 `phone-sku` 两种都构建过（§3）；报告 009 的 GPU 测试镜像 `paint_gpu` 是 `compose`，开机就在 GPU 上合成（2026-11-28） | `yocto/kas/paint-gpu.yml`、`phone-sku_0.1.bb` |
| 显示和 GPU 是两个设备 | ✓ 沙箱之前打开 GPU 的 render node，在那里渲染，缓冲经 PRIME 交给显示设备翻页；QEMU 上用 card 的第二个文件验证（§7），**未上真机**（§4.1） | `paint/src/node.rs`、`paint/src/gbm.rs`、`kms::Display::import_fb` |
| 颜色滤镜、放大镜 | ✓ 滤镜是上屏那一遍的着色器，放大镜的画面由 CPU 画、GPU 上屏；llvmpipe 上和 CPU 路径比过（§4.2），**未上真机** | `paint/src/gpu.rs`（`PRESENT`）、`paint/src/main.rs`（`looks`） |
| 翻页被拒 | ✓ 第一次被拒时日志写出内核看到的；设一次 CRTC 再试一次翻页；挂着的翻页等它完成再试（§4.3） | `paint/src/kms.rs`（`describe`） |
| GPU 的内存 | ✓ 纹理、帧缓冲、GBM 缓冲有计数，进 `paint-stats.json` 的 `gpu_memory`；备用的纹理有上限；熄屏放掉只为动画留的（§4.5，llvmpipe 上验证）；自己的 GBM 缓冲熄屏只留屏上那块、亮屏后第一帧以前再建（§4.8，模拟面板上验证；QEMU 的 kms_swrast 上跑过一次，§7.6）；GBM surface 的缓冲熄屏不放，**未实现**；6T 上**未上真机** | `paint/src/gpu.rs`（`Mem`、`release`）、`paint/src/raster.rs` |
| 视频是 GPU 合成的一层 | ✓ L1 上视频（`media` 节点和画中画）不再画进分段，GPU 从共享内存直接上传源的帧、合成在分段下面；新的一帧 CPU 什么都不画，llvmpipe 上渲染器线程每帧的 CPU 3.8 → 0.7 ms（480×640）、16.9 → 0.75 ms（1080×2180）（§4.7）；帧当 dmabuf 导入时什么都不上传（§4.7.1，2026-12-12）；**未上真机** | `paint/src/layers.rs`（`lift_videos`）、`paint/src/gpu.rs`（`film`、`import_slots`）、`paint/src/canvas.rs`（`Op::Video`）、`paint/src/surfaces.rs`（`PHSURF2`） |

## 2. 三个层次

| 层次 | 做什么 | 这里 |
|------|------|------|
| L0 上屏 | CPU 照旧画整张图，GPU 把它放上屏：竖屏转四分之一圈、大显示器上居中都在一遍 GPU 里做，不用 CPU 逐像素 | 在 L1 里完成：它的最后一遍（`PRESENT`）把屏幕画进 GBM surface 的缓冲，翻页显示 |
| L1 合成 | 图层（页面、顶层、正文分段、滑动的横幅）成为纹理；GPU 只上传画过的矩形，一遍合成整屏，转场是着色器 | 已做，可选（37 §5 第 8 条）；光栅化仍全在 CPU（tiny-skia、ab_glyph） |
| L2 光栅 | 每个绘制操作（`Op`）都在 GPU 上：矩形、圆角和圆按 tiny-skia 的覆盖率算，文字用字形图集；多边形和被裁到的形状由 CPU 画了再叠上 | 已做，可选（37 §5 第 10 条，§9） |

和最初的设计（同一批里在另一台机器上写的）不同的地方：直接做了 L1，没有单独的 L0；库在运行时打开，用 khronos-egl 的动态加载和 glow（都是 MIT/Apache），libgbm 用一个小的 dlopen（`gbm.rs`）；`features` 里有 `gpu`，Shell 和测试能看出是哪条路在画；`PHONE_PAINT_GPU=1` 时 GPU 起不来不退出，而是回退；GPU 在降权之后启动，而不是之前（§4）。

## 3. 怎么打开

| `PHONE_PAINT_GPU` | phone-paint 做什么 |
|------|------|
| 不设 | 按板子的 `paint_gpu`（下面）：`compose` 同 `1`，`raster` 同 `raster`，`off` 或没写就用 CPU 画 |
| `0`、空、其他值 | 用 CPU 画（dumb buffer），和以前一样，板子写什么都一样 |
| `1` | 能在 GPU 上启动就用 GPU 合成；驱动只是软件光栅器（llvmpipe、softpipe、swrast）时不用：在它上面 GPU 路径比 CPU 路径慢（37 §2.4） |
| `soft` | 同 `1`，软件光栅器也用：**只是测试模式**，给没有 GPU 的 QEMU 2D virtio-gpu 用（Mesa 在那里退到 kms_swrast 和 softpipe）；产品上不用 |
| 和 `1` 或 `soft` 一起设 `PHONE_PAINT_GPU_FAIL=<n>` | GPU 在它上屏的第 n 帧故意失败：测回退（之后由 CPU 画） |
| 和 `1` 或 `soft` 一起设 `PHONE_PAINT_GPU_RENDER=<节点>` | 在 `/dev/dri` 下的这个节点上渲染，不管它是什么，缓冲经 PRIME 交给显示设备（§4.1）：测分开的设备这条路；QEMU 上是 `/dev/dri/card0`（§7.4） |
| 和 `1` 或 `soft` 一起设 `PHONE_PAINT_GPU_VIDEO=0` | 视频照以前画进内容的分段，不当单独的一层由 GPU 合成（§4.7）：用来对比 |
| 和 `1` 或 `soft` 一起设 `PHONE_PAINT_GPU_DMABUF=0` | 视频的帧不当 dmabuf 导入，照从共享内存上传（§4.7.1），phone-paint 也不声明 `dmabuf`：用来对比 |
| 和 `1` 或 `soft` 一起设 `PHONE_PAINT_GPU_POOL=0` | 面板的缓冲用 GBM surface 的、由 `eglSwapBuffers` 交换，照有自己的缓冲（§4.8）以前那样：用来对比；没有设备的面板上，模拟面板的纹理就按 GBM surface 的规矩挑 |
| 和 `1` 或 `soft` 一起设 `PHONE_PAINT_GPU_POOL_FAIL=<n>` | 从自己的缓冲交出的第 n 帧故意失败，像它的翻页被拒那样：测启动以后退到 GBM surface（§4.8；之后还在 GPU 上合成） |

比较几条路的数字（帧时间、输入到上屏、冷启动）时另有两个变量，和上表的任何一个一起设（[39](39-oneplus-6t.md) §8.1 末尾的门槛，[23](23-renderer-protocol.md) §3.1）：`PHONE_PAINT_TARGET=480x640`（或 `640x480`，`@<缩放>`，默认 2）按产品的屏幕大小画、放在面板正中，比面板大时不管它；`PHONE_PAINT_PLAY=<文件>` 放一套固定的按键和触摸（`tools/perf/gate.play`），放完把数字写进 Shell 给的文件（`/run/phone/paint-stats.json`）。`$W perf` 把三条路各在两种大小上跑一遍、排成一张表。

**按板子定默认**：板子文件（`sku/boards/*.toml`）的 `paint_gpu`，`off`（默认）、`compose`、`raster`，SKU 文件里也能写、盖过板子的；只有 `gpu = true` 的板子能写不是 `off` 的值（`tools/sku.py` 核对，`tools/sku_test.py` 的 `test_paint_gpu`）。不是 `off` 时写进 `sku.json`，Shell 再核对一遍（`shell/sku.go`，`TestPaintGPU`），握手时放进 `device` 的 `gpu` 交给渲染器（[23](23-renderer-protocol.md) §2；`--device` 换形态时也带上），phone-paint 没设 `PHONE_PAINT_GPU` 时照它走（`gpu::Ask::choose`）。环境变量只要设了就算数：板子写 `compose` 时 `PHONE_PAINT_GPU=0` 照样用 CPU（GPU 路径失败、发热时 Shell 就这样让渲染器回到 CPU，§11.3）。现在**所有板子都是 `off`**，第一版就这样（几条路的数和按机型的决定见 §11）：一加 6T 的板子文件明写 `paint_gpu = "off"`，§11.4 的条件在手机上都满足了再改成 `compose`（怎么改见 [39](39-oneplus-6t.md) §8.1 末尾），别的板子没写（也是 `off`），它们的 GPU 都没在手机上试过。显示设备不能渲染的板子另写 `gpu_render`（GPU 的 render node 的内核驱动名，比如 `panfrost`，§4.1）。

**按镜像定默认（构建开关）**：板子还是 `off`、又要一个默认在 GPU 上画的镜像（给 [39](39-oneplus-6t.md) §8.1 的测试镜像）时，构建加上覆盖层 `yocto/kas/paint-gpu.yml`：

```sh
make yocto-build WORK=$HOME/yocto/fajita-work KASFILE=yocto/kas/phone-fajita.yml SKU=oneplus-fajita-t9 KASEXTRA=yocto/kas/paint-gpu.yml
```

它设 `PHONE_PAINT_GPU_DEFAULT = "compose"`；`phone-sku` 按它把镜像的 `sku.json` 的 `paint_gpu` 写成 `compose`（`raster` 写成 `raster`，`off` 去掉板子的），之后和板子写 `compose` 走同一条路：Shell 核对、握手时交给渲染器，phone-paint 在屏上启动 GPU 合成，起不来或用着出错就用 CPU 画（§2 末尾、§7 的故意失败），`PHONE_PAINT_GPU` 照样优先（`PHONE_PAINT_GPU=0` 回到 CPU）。只有板子 `gpu = true` 的 SKU 能用：SKU 的 kas 覆盖这时写 `PHONE_SKU_GPU = "1"`，没有它或值不是 `off`、`compose`、`raster` 时 bitbake 解析就报错。不设时镜像的 `sku.json` 和 `tools/sku.py` 写的逐字节相同，SKU 的编号也不变（整机测试的套件按编号核对镜像）。只改这一个文件：Mesa 的包、固件在不在镜像里由机型的 kas 定（§5），和开关无关。`tools/sku_test.py` 的 `test_paint_gpu_default` 用配方自己的 Python 核对这些。chroot 的测试（[39](39-oneplus-6t.md) §13.4）换成套件自己的 `sku.json`，在那里开关不起作用，要用环境变量。2026-11-26 在 6T 的配置上构建了 `phone-sku`：不加覆盖层时和 `tools/sku.py` 写的一样，加了只多一行 `"paint_gpu": "compose"`；Mesa 两次都取自共享的 sstate，没有变。

渲染器继承 Shell 的环境，Shell 继承显示服务的。在开发镜像上：

```sh
# 只给 phone-display.service（重启后还在）：
mkdir -p /etc/systemd/system/phone-display.service.d
printf '[Service]\nEnvironment=PHONE_PAINT_GPU=1 PHONE_PAINT_TRACE=1\n' > /etc/systemd/system/phone-display.service.d/gpu.conf
systemctl daemon-reload && systemctl restart phone-display
# 只这一次开机、所有服务：写在内核命令行上
#   systemd.setenv=PHONE_PAINT_GPU=1
grep -e 'phone-paint: gpu' -e 'drawing on the CPU' /run/phone/gui.log
```

`phone-paint: gpu: composing with <渲染器>` 表示在 GPU 上合成；`...; drawing on the CPU` 说明为什么没起来；`...; drawing on the CPU from now on` 表示用着用着放弃了。

## 4. 在沙箱里启动

决定：GPU 在 `kms::drop_privileges()` **之后**启动，是渲染器发 `ready` 之前的最后一步，而不是最初设计说的之前。原因：

- `drop_privileges` 必须在进程只有一个线程时调用：Landlock 只约束调用它的线程和这个线程之后启动的线程。Mesa 初始化 EGL 后就启动线程（llvmpipe 几十个）；在沙箱之后启动，它们都在 Landlock 和 seccomp 里。
- GPU 需要的、得在沙箱之前拿到的，已经有了：card 在沙箱之前打开（GBM 设备建在它的 fd 上，不再打开第二个 card fd）；要固件的内核驱动在打开 card 时加载固件（msm：第一次打开设备时），所以 GPU 固件也在沙箱之前加载好。Mesa 的库和 drirc 在 `/usr` 下，Landlock 让它可读。
- Mesa 在沙箱里还要读的：EGL 在 DRM 上只用 libdrm 认得出设备的 GPU（`drmGetDevice2`：列出 `/dev/dri`，经 `/sys/dev/char/<主>:<次>/device` 读节点所属设备在 sysfs 里的 `uevent`）；认不出，硬件驱动就不用（`MESA-LOADER: failed to retrieve device information`，`eglInitialize` 失败），只有不找设备的软件光栅器（kms_swrast）照样起来。原来这里写的是「读不到 sysfs 就按内核驱动名找驱动，msm 本来就对应 freedreno」，错了：QEMU 上走的 kms_swrast 正好不找设备，所以没看出来；一加 6T 的 GPU 测试镜像（009）就因此在 CPU 上画，日志是 `phone-paint: gpu: EGL: EGL is not initialized, or could not be initialized, for the specified EGL display connection.; drawing on the CPU`。现在要走 GPU 路径时，Landlock 另外让渲染器列出 `/dev/dri`（只能列，不能打开里面的节点：要用的已经打开了）、读 card 和 render node 所属设备在 sysfs 里的目录（`node::Info` 的 `device`，同一个设备只给一次；`kms::Reads`）；CPU 路径这两样都不给。单元测试 `kms::tests::the_sandbox_lets_mesa_find_the_gpus_device`（照原来的规则失败）。在 Landlock 下真的起 freedreno：开发机的内核没有 Landlock，2026-11-28 在 6T 上起来了（报告 009：`composing with FD630`，没有 `MESA-LOADER` 的错）。
- 显示和 GPU 是两个设备的板子（kmsro：显示控制器加一块有自己 render node 的 Mali 或 PowerVR）要在沙箱之前打开 GPU 的 render node：和 card 一起打开（§4.1）。着色器不缓存到磁盘（什么都不能写；Mesa 每次启动说一行 `Failed to create ... for shader cache (Permission denied)---disabling`，无害）；每次启动重新编译 phone-paint 的四个着色器，在 GPU 上是几毫秒（softpipe 上**没测**：这发生在 `ready` 之前，§7.2 没有计这段时间）。
- QEMU 上看到的（§7，上面那条改之前）：Mesa 在 Landlock、seccomp、nobody 用户下启动；控制台上三行 `MESA-LOADER: failed to retrieve device information`（sysfs 被拒），一行 `virtio_gpu: driver missing`，之后 kms_swrast 接手。改了以后 QEMU 上照旧是 kms_swrast：virtio 设备的信息 libdrm 要到它在 PCI 上的父设备去读，那不在给的目录里，而镜像里本来就没有 virgl（**未验证**：这一批没跑 QEMU）。

### 4.1 显示和 GPU 是两个设备

问题：Mali（Panfrost）、PowerVR、Vivante（etnaviv）这些 GPU 的内核驱动只管渲染，有自己的 render node（`/dev/dri/renderD*`）；显示控制器是另一个 DRM 设备（Rockchip 的 VOP、全志的 DE、联发科、紫光展锐的 DPU、i.MX 的 LCDIF），只有 card。Mesa 的 kmsro 在 card 上起 GBM 时自己去打开 render node：在沙箱里 Landlock 不让打开 `/dev`，kmsro 就失败；而且 Mesa 只认它列表里的显示驱动（展锐的 `sprd` 在不在要看那一版 Mesa，**未查**），不认的退到 kms_swrast（软件，GPU 路径不要）。

做法（`paint/src/node.rs`）：

- 沙箱之前，只在要走 GPU 路径时：读出 card 和每个 `/dev/dri/renderD*` 的内核驱动名（`DRM_IOCTL_VERSION`）和所属的设备（sysfs 的 `/sys/dev/char/<主>:<次>/device`）。card 所属的设备自己有 render node（msm、virtio_gpu：显示和 GPU 是一个设备），就照旧在 card 上渲染；没有（只管显示），就用别的设备的第一个 render node（`vgem` 不算）；板子写了 `gpu_render` 就用那个驱动的，找不到就说出来、用 CPU 画。选中的 render node 和 card 一样一直开着，别的关掉。
- GBM 设备和 EGL 都建在 render node 上；GBM 表面要线性的缓冲（`GBM_BO_USE_LINEAR`：显示控制器不认识 GPU 的分块、压缩格式）。每块缓冲第一次出来时经 `gbm_bo_get_fd` 导出成 dmabuf，显示设备经 PRIME 导入（`DRM_IOCTL_PRIME_FD_TO_HANDLE`），建好帧缓冲就关掉导入的句柄（帧缓冲拿着缓冲），之后翻页和单设备一样（`kms::Display::import_fb`）。启动时的第一帧就走一遍导入和建帧缓冲，导入不了就退回 CPU 并写原因。
- 每帧翻页以前 `glFinish`：显示是另一个驱动，不一定等 GPU 在它导入的缓冲上的 fence。代价是上屏那一遍 CPU 和 GPU 不并行。
- GBM 给的缓冲带 modifier（分块、压缩）时建帧缓冲用 `ADDFB2` 带上它，显示设备不支持 modifier 就说出来；单设备也一样（以前不带 modifier 建，显示会按线性读）。线性和没有 modifier 的照旧用 `ADDFB`。
- 日志：`phone-paint: gpu: composing with <渲染器> on /dev/dri/renderD128 (panfrost), shown on /dev/dri/card0 (rockchip) through PRIME`。
- 测试：选哪个节点的规则（`node::tests`）；`/dev/null` 上线性和不线性的 GBM 表面都说出原因（`gpu::tests`）；整条路在 QEMU 上验证（§7，用 card 的第二个文件，§7.4）。真的两个设备**未上真机**。
- 没做的：显示控制器没有 IOMMU、只能扫描物理连续内存的板子（全志 DE2、i.MX8M 的 LCDIF 一类），GPU 驱动从 shmem 分出来的缓冲导不进去（导入或建帧缓冲时出错，GPU 路径退回 CPU）；那里要反过来，在显示设备上分配 dumb buffer、导出给 GPU 当渲染目标（Mesa 的 kmsro 就这样做），**未实现**。

### 4.2 辅助功能的外观

颜色反转、颜色校正和放大镜（设置 › 辅助功能，`paint/src/look.rs`）以前作用在 CPU 画好的画面上，开着其中一样时 GPU 路径关掉、交回 CPU。现在 GPU 路径不关：

- 颜色滤镜是上屏那一遍（`PRESENT`）的着色器：合成好的屏幕取出来以后、叠指针以前，照 `look.rs` 的 `Filter` 的算法改颜色：校正先转到线性 sRGB、乘校正矩阵（f32，和 CPU 用的同一个），量化到 `LIN_STEPS`（16384 级）再编码回 sRGB；反转按 BT.601 的亮度。指针和屏幕外的黑边不改（和 CPU 路径一样）。只换了滤镜、屏幕没变时也重新上屏一帧。
- 放大镜：画面照旧由 CPU 按放大后的比例重画、剪出焦点周围（`main.rs` 的 `magnified`，和 CPU 路径同一段代码：字按放大后的大小栅格化，是清楚的，不是把画面拉大），作为一张纹理代替合成的屏幕上屏，只传和上一张不同的那块；滤镜照样在上屏时加。开着时图层照旧合成，关掉以后不用整屏重传。没有做「GPU 把合成的屏幕放大」：那样快，但字是糊的或成块的，和 CPU 路径的画面不一样。
- 转场：开着任何一样时照旧不做（两条路一样）。
- 和 CPU 路径比（开发机的 llvmpipe）：反转逐字节相同；校正在 32768 个颜色里有 1 个差 1 级（GPU 的 `pow` 和 CPU 的在舍入的边上不同）；测试要求最多差 1 级、不同的像素不到 0.5%（`gpu::tests::the_filters_are_the_cpus`）。放大镜的画面和 CPU 路径逐字节相同，加滤镜最多差 1 级（`main.rs` 的 `the_gpu_shows_a_look_as_the_cpu_path`，图层在 GPU 上合成）。手机 GPU 上 `pow` 的精度**未上真机**。

### 4.3 翻页被拒（一加 6T 上的 EINVAL）

一台 6T 在 Nura 上跑 chroot 时（[41](41-design-gaps.md) §11），phone-paint 的 dumb buffer 翻页报 `page flip: Invalid argument (os error 22); drawing in place`，原因没查出来；Nura 的内核还加载不了 `a630_sqe.fw`（[47](47-6t-checklist-part1.md) §14.4，Kario 自己的 6T 镜像带 a630 的固件）。照内核的 legacy 翻页（`drm_mode_page_flip_ioctl`，原子驱动经 `drm_atomic_helper_page_flip`）的要求核对了 `kms.rs`：

| 要求 | `kms.rs` |
|------|------|
| 只带认识的标志；带 `DRM_MODE_PAGE_FLIP_EVENT` 就要读事件 | 只带 `EVENT`，`wait_flip` 读事件 ✓ |
| 帧缓冲不比 CRTC 当前的模式小（`drm_crtc_check_viewport`，主平面转了 90°/270° 时按转过的比；不够是 ENOSPC） | dumb buffer 按 `set_crtc` 用的模式建 ✓ |
| 格式和 CRTC 上现在的帧缓冲一样（不一样是 EINVAL） | 两块都是 XRGB8888 ✓；GPU 的第一帧用 `set_crtc`，可以换 ✓ |
| CRTC 开着（关着时原子驱动报 EINVAL：`disabled, rejecting legacy flip`、`requesting event but off`） | 灭屏时不翻页 ✓ |
| 一次只能挂一个翻页（没完成又翻是 EBUSY） | 等事件最多 100 ms，超时以后再翻撞上 EBUSY 就不再翻页 ✗ → 现在等它完成（最多 0.5 s；超时放弃的翻页欠着它的完成事件，来晚的事件只算它的，[28](28-battery.md) §7）再翻一次 |
| 不能要求整个重设模式（原子驱动的 check 认为要 modeset 时 EINVAL：`requires full modeset`） | 用户态看不见，要看内核的 drm 调试日志 |
| 命令模式的面板（6T 是）：翻页完成的事件在一帧传完时来；原地写要 `DIRTYFB` 才刷新 | 原地写以后调 `dirty_framebuffer` ✓ |
| CRTC 是这个连接器的编码器能用的（`possible_crtcs`） | 连接器没有当前编码器时取了设备的第一个 CRTC ✗ → 现在取编码器能用的第一个 |

改了的：CRTC 照 `possible_crtcs` 选（`the_crtc_is_one_the_connector_can_use`，旧代码上失败）；EBUSY 时等挂着的翻页完成再翻一次；第一次被拒时用 `set_crtc` 把这一帧放上去、下一帧再翻，连着第二次被拒才不再翻页（原地写，GPU 路径每帧 `set_crtc`；`a_refused_flip_is_tried_once_more`，旧代码上失败）；GPU 的缓冲带 modifier 时用 `ADDFB2`（§4.1）。这些不一定就是 6T 上的原因：上表里看得见的要求 `kms.rs` 本来就满足，最可能的是 msm 的原子 check（7.1-rc1 的内核，命令模式、带 DSC 的面板）认为要整个重设，或者 Nura 的控制台（fbdev）留下的平面状态；在 6T 上**未上真机**。

诊断：第一次被拒时 phone-paint 在日志里写几行 `phone-paint: page flip: ...`（`kms::Display::flip_facts`、`describe`），不用打开内核嘈杂的 drm 调试：错误、驱动和几项能力（异步翻页、vblank 事件带不带 CRTC、单调时间戳、ADDFB2 modifier）；CRTC 现在的模式（和 phone-paint 设的比）、帧缓冲、`ACTIVE`；连接器、`DPMS`、`panel orientation`；CRTC 上的帧缓冲和要翻到的帧缓冲的尺寸、格式、modifier、pitch（`GETFB2`）；CRTC 的主平面和在它上面的平面：类型、所在的 CRTC、帧缓冲、`rotation`、认不认 phone-paint 帧缓冲的格式（主平面有 XRGB8888 时就是它，[24](24-sku-framework.md) §8.10.4）；翻页要求了几次、完成几次、几个超时放弃了还欠着完成事件、有没有挂着的。然后几行 `likely:`：违反了上表哪条（尺寸、格式、CRTC 关着、模式被别的程序改了、CRTC 上是别人的帧缓冲、主平面转了 90°、主平面在别的 CRTC 上、挂着翻页），都没有就说是驱动自己的 check 拒的、怎么让内核说出原因（[47](47-6t-checklist-part1.md) §14.4 的命令）；`also:` 一行列出别的程序留在这个 CRTC 上的平面（光标、叠加层，会盖在画面上）。为了看见主平面和 `ACTIVE`，这时临时打开 universal planes 和 atomic 两个客户端能力，看完关掉。单元测试 `a_refused_flip_says_why` 用编出来的情况核对每条 `likely`。

### 4.4 上屏这一步：画多少、等什么、交出一帧的各段（2026-11-29）

GPU 路径上屏本来就不拷像素：上屏那一遍画进 GBM surface 的缓冲，`eglSwapBuffers` 以后这块缓冲（BO）建成帧缓冲，直接翻页扫描出去，CPU 不碰它。多出来的是两样：每个变了的帧都合成整屏、上屏整屏（两遍全屏，§8 的功耗），和 Mesa 藏在交换里的等待：`eglSwapBuffers` 交换之前要等上一帧的 GPU 活做完（交换的节流），这段时间以前算在 `show` 的「拷贝」里，分不出来。009 上 GPU 两条路的帧时间 p95 在整屏和产品屏幕上都是 17.5–17.9 ms（CPU 路径在产品屏幕上 7.9–9.1 ms），更像一段固定的等待，不像 GPU 的活随屏幕大小变（§10 末尾；**未验证**）。

改了的（`paint/src/gpu.rs`、`kms.rs`、`perf.rs`、`main.rs`）：

- 合成只画变了的：每帧 `Layers` 算出屏幕上变了的矩形；合成进两张轮换的屏幕图，每张记着自己落后多少（上次画它以来另一张画过的），这次只画「这张落后的 ∪ 这次变了的」，用 scissor 裁出来（最多 16 个矩形，多了取外接矩形，占屏幕六成以上就画整屏）。第一次合成画整张；转场的步画在另一张图上，不碰这两张。
- 上屏只画缓冲落后的：驱动有 `EGL_EXT_buffer_age` 时，要画的那块缓冲说它是几帧以前的；渲染器记着最近 16 帧每帧变了的（§4.8 以前是 4 帧；合成变了的、放大镜传了的、指针原来和现在的位置），缓冲落后几帧就画这几帧的并集，转到面板上（转四分之一圈、大显示器上居中、GL 的行序朝上），黑边不重画。换了滤镜、换了画面的种类（屏幕、放大镜、转场的步、留着的旧画面）、转场的每一步、年龄是 0（新缓冲、驱动不给年龄）或比记的还老时画整屏。没有这个扩展的驱动照旧每帧整屏。
- 显式等 GPU：驱动有 `EGL_KHR_fence_sync` 时，每帧交换以后放一个 fence，下一帧交换之前等它（`eglClientWaitSync`）；交换照旧要等的那段这样就落在 `gpu` 里，量得出来。没有时 `gpu` 是 0，等待照旧在 `swap` 里。
- 最多一帧排队：和以前一样，一次只挂一个翻页，下一帧交出前等它完成（`wait`）；GBM 的缓冲屏上一块、排队一块，其余的给 GPU 画。
- 交出一帧的各段：每一帧（不只是按键的那帧）的交出记成六段：`wait`（等上一次翻页或计时器）、`gpu`（等 GPU 做完上一帧）、`swap`（`eglSwapBuffers`）、`buffer`（锁住交换出来的缓冲、建帧缓冲）、`copy`（交出里剩下没分到的：CPU 路径是写进哑缓冲）、`submit`（翻页的 ioctl）。不算等待的那几段加起来超过 50 ms 的是慢的交出：前 20 次每次在 `gui.log` 写一行 `phone-paint: a hand-over took 183.4 ms, its waits left out (wait 0.0, gpu 0.2, swap 0.3, buffer 0.1, copy 0.1, submit 182.7 ms), at 81234.5 ms`（时刻是单调时钟，和 `dmesg` 的时间对得上），以后只计数；`paint-stats.json` 的 `hand_over` 有总的和每段的分位数、慢的次数、最慢的 10 次和它们的时刻；GPU 路径另有 `gpu_drawn`：合成和上屏平均画了整屏的多少（[23](23-renderer-protocol.md) §3.1）。`perf.txt` 每条路多两三行：`hand-overs:`（p95/最慢，每段，超过 50 ms 的次数）、`slow hand-over at`（最慢的三次）、`gpu drew`。
- 模拟面板上的 GPU：`PHONE_PAINT_HEADLESS=paced`、`vblank` 以前只有 CPU；现在 GPU 路径画进 4 张纹理，按 Mesa 给 GBM surface 的缓冲的规矩选、算年龄（不选屏上的和排队的，选最老的；刚画的年龄是 1，用过的每帧加 1），翻页照模拟面板的节奏，所以上屏这一步（画了多少、各段多久）在开发机上用软件 GPU 也量得出来（`tools/perf/host.sh --vblank --runs "soft-full ..."`）。启动时 `gui.log` 写一行 `phone-paint: gpu: composing with ...; buffer age yes, fences yes, native fence fds no`，说驱动给了哪几样（§4.8 起开头是 `own buffers yes` 或 `own buffers no (<原因>)`）。

009 转场里 160–225 ms 的交出（60 次里 9 次，[47](47-6t-checklist-part1.md) §14.3.1）：渲染器这边能占时间的只有等上一次翻页（`wait`，单独记，不算进慢的）和上面这几段，以前的 GPU 路径把后几段都算在一起。最可能在内核：6T 是命令模式的 DSI 面板，上一帧还没传完（msm 的 DPU 等传完最多 84 ms 才报超时）时下一次提交卡在翻页的 ioctl 里（**未验证**）。现在每次都写进日志，带各段和时刻：`submit` 大是内核（看同一时刻 `dmesg` 有没有 `timeout`、`underrun`）；`gpu` 大是 GPU 的活或频率；`swap`、`buffer` 大是 Mesa；`copy` 大是我们自己的。找到是我们的就改掉；在 6T 上**未上真机**。

开发机上的数（llvmpipe、`--vblank` 的模拟面板，[37](37-motion.md) §2.9）：门槛那套操作里，整个面板（1080×2180）上合成平均画屏幕的 24–26%、上屏 43–48%；机器忙时（平均负载 31–48）每帧 p95 从两遍整屏时的 38.1、44.8 ms 降到 17.7、29.4 ms，动效里晚了的帧从 182、210 个降到 30、89 个；机器闲时（负载 15）每帧 p50 6.1 → 2.3 ms，p95 差不多（11.2 → 10.3 ms），两边都过门槛。产品的屏（480×640）上合成 39%、上屏 59%，帧时间在噪声里。交出不算等待的 p95 0.1 ms，没有超过 50 ms 的。

测试（开发机的 llvmpipe）：上屏只画了一部分的每一帧和整帧画的逐字节相同（屏幕在几处变、指针移动、换滤镜、面板转了、面板比屏幕大、缓冲比记的老），小的变化只画面板的一小部分（`a_damaged_present_is_the_whole_one`）；屏幕上一个矩形落到面板上它的像素去的地方（`a_screen_rectangle_lands_where_its_pixels_go`）；模拟的缓冲像 Mesa 的那样选、算年龄（`the_textures_age_as_a_gbm_surfaces_buffers`）；记的帧按年龄合并（`a_buffer_is_drawn_where_its_frames_differ`）；横幅滑进来的步只合成屏幕的一小部分（`layers::tests::gpu_steps_move_pictures_without_uploading_them`）；慢的交出的日志、统计和 `perf.txt` 的几行（`perf::tests::slow_hand_overs_are_told_with_their_parts`）。把记的帧少合并一帧，比对就错；把两遍都改回整屏，画了多少的断言就失败。

第二步做了转场的步（§4.6）；原子提交、fence fd、不阻塞的上屏看过以后的判断在 §4.6 末尾（**未实现**）。

### 4.5 GPU 的内存（2026-11-29）

手机的 GPU 和 CPU 用同一块内存，GPU 路径的纹理就是渲染器的内存。CPU 路径的图片早有计数和上限（[37](37-motion.md) §2.7），GPU 路径以前没有：纹理、帧缓冲、GBM 缓冲各有多少、最多时多少，谁也说不出。

- 计数（`gpu.rs` 的 `Mem`）：纹理、帧缓冲都经它建、经它删，记着个数、字节、最多时的个数和字节；纹理按宽 × 高 × 4 字节算（L2 的字形图集是一字节一像素）。GBM 缓冲是 GBM surface 第一次给出某块缓冲时记上的（pitch × 行数），和它的帧缓冲一起；模拟面板（§4.4）的 4 张纹理和别的纹理一样经它建。帧缓冲本身不占内存，只记个数。`bytes` 是纹理加 GBM 缓冲，`peak` 是它最多时。`Gpu::held` 按谁拿着分：图层（页面、顶层和一张 1×1 的空纹理）、正文分段、留着备用的分段、横幅和提示的滑块、两张屏幕、转场的两张（这一步、起点）、放大镜、指针、视频（§4.7）、L2 的画家（图集、跨度、给 CPU 画的操作的那张、图片缓存）、面板的缓冲（GBM 的，或模拟面板的纹理）。测试里每一步都核对两边相等：建了、没删、又没人拿着的会被查出来。
- 统计（[23](23-renderer-protocol.md) §3.1）：只在 GPU 路径上，`paint-stats.json` 多一项 `gpu_memory`：`bytes`、`peak`；`textures`、`gbm` 各有 `n`、`bytes`、`most`（最多时几个）、`peak`（最多时的字节）；`framebuffers` 的 `n`、`most`；`held` 是上面那张按谁分的表（字节）；`released` 是熄屏放掉过几次、合共多少字节。`phone-paint --stats` 的表（`perf.rs`）在 `gl:` 那行下面多一行 `gpu memory:`（MB）。
- 上限：正文分段走了以后留着给下一段用的纹理最多 2 张，合起来不超过 16 MB（`gpu.rs` 的 `SPARE`、`SPARE_BYTES`），超了的删掉，和 CPU 的缓存留没用的图片一样（`canvas.rs` 的 `CACHE_SPARE`、`raster.rs` 的 `PICS_SPARE`）。原来不管多大都留 2 张：1080×2340 上一张是一屏，9.6 MB，现在只留 1 张。L2 的图片缓存照旧最多留 16 MB 没用的。转场的两张亮屏时留着给下一次（同 CPU 路径的 `SPARE`），这一步那张第一次要时才建（原来启动时就建）：转场的步直接画进面板的缓冲时不要它（§4.6），转场中途被接过去、开着颜色滤镜时才建；L2 给 CPU 画的操作的那张也是第一次要时才建。
- 熄屏（回答了 `power` 以后，和 CPU 路径放掉的一起：`main.rs` 的 `Renderer::release`，[37](37-motion.md) §2.7）：放掉只为动起来快才留的：转场的两张和拖着返回时下面那一页（`Pic::Under`，GPU 上第一次拖时建、和它们一起留着，[37](37-motion.md) §5 第 12 条）、备用的分段、滑块、指针、L2 的图片缓存和给 CPU 画的操作的那张；下次要时再建（亮屏后第一次转场多建一张屏幕大的纹理，转场的起点；步图等转场被接过去时才建，§4.6）。图层、分段、两张屏幕、放大镜留着：亮屏时的画面从它们来，重建要全部重画、重传。GBM surface 的缓冲留着：屏幕上那块一直在用，别的归 Mesa，要放只能拆掉 surface、亮屏时重建，**未实现**。自己的缓冲（§4.8）只留最后翻页过去的那块（亮屏时 `kms::Display::power` 拿它点亮面板），另外两块连同 EGLImage、renderbuffer、帧缓冲和显示上的帧缓冲都放掉、从计数里减掉（`Gpu::release` 现在拿着显示）；亮屏后第一帧以前再建（`Gpu::show`），新建的两块年龄是 0，第一帧整屏画进其中一块（2026-12-09；模拟面板上验证，GBM 缓冲本身**未验证**，6T 上**未上真机**）。
- 数（开发机，llvmpipe，模拟面板，`PHONE_PAINT_HEADLESS=paced` 时渲染器用的那种；`main.rs` 的 `what_the_gpu_holds_at_each_size`：两轮转场，加长列表的滚动、横幅、放大镜；不含面板的缓冲，一块一屏，6T 上换成 GBM 缓冲：自己的三块，熄屏时只剩一块，480×640 上 3.5 → 1.2 MB、1080×2340 上 28.9 → 9.6 MB（2026-12-09）；surface 的四块一直在；原来的数是在一份把这次的改动退回去、只留计数的代码上量的）：

| | 480×640 原来 | 480×640 现在 | 1080×2340 原来 | 1080×2340 现在 |
|------|------|------|------|------|
| 启动后 | 5.9 MB | 4.7 MB | 48.2 MB | 38.6 MB |
| L1 最多 | 10.5 MB | 10.5 MB | 96.4 MB | 96.4 MB |
| L1 亮着闲着 | 9.4 MB | 9.4 MB | 86.8 MB | 86.8 MB |
| L1 熄屏 | 9.4 MB | 5.9 MB | 86.8 MB | 67.5 MB |
| L2 最多 | 13.0 MB | 13.0 MB | 107.3 MB | 97.7 MB |
| L2 亮着闲着 | 11.8 MB | 11.8 MB | 97.7 MB | 88.0 MB |
| L2 熄屏 | 11.8 MB | 7.1 MB | 97.7 MB | 68.7 MB |

  1080×2340 上亮着闲着的 L1 是 9 屏：图层 2、分段 3（长列表）、两张屏幕 2、转场 2（这两轮里每轮有一次转场被中途接过去，步图建了；转场都走完时步图不建，少一屏，§4.6）。L2 在 1080×2340 上这两轮里没有要 CPU 画的操作，给它们的那张屏幕大的纹理就不建了，少一屏。原来的代码也不会越用越多：每轮最多时一样（`the_gpus_memory_stays_bounded_over_a_long_session`，240×320 六轮，每轮都是 L1 9 屏，L2 10 屏加图集和跨度，都不算面板的 4 张），测试把这个界钉住（10 屏加面板的缓冲加不是屏幕大小的纹理）；熄屏那几条在原来的代码上失败。备用分段的上限这两轮里看不出来（长列表的分段一直用着），`spare_targets_keep_within_their_cap` 单测它。
- 测试：`gpu::tests::the_memory_is_counted_and_let_go_of`（建、删、熄屏放掉、再放一次什么也不做、`gpu_memory` 的各项；原来的代码上失败：启动时多一张）、`gpu::tests::spare_targets_keep_within_their_cap`（原来的代码上失败）、`gpu::tests::a_panel_of_no_devices_buffers_are_counted`（模拟面板的纹理记在 `panel` 下，熄屏时 surface 的留着、自己的只留一张）、`main.rs` 的 `the_gpus_memory_stays_bounded_over_a_long_session`（模拟面板上 L1、L2 各六轮：推、退、丢掉、抬起的转场，转场中途换成下一个，列表滚动，横幅，放大镜；每一步核对按谁分的和计数一样；熄屏放掉的、亮屏后转场重建的起点那张：步直接画进面板，步图不建；面板的缓冲熄屏只剩一块、亮屏后又是三块，原来的代码上失败）、`perf::tests::the_gpus_memory_goes_into_the_table`。
- 6T 上（[45](45-6t-checklist.md) §14.45）：GBM 缓冲几块、每块多大（pitch 可能对齐得比宽 × 4 大）、和内核按进程记的 GPU 内存（`/proc/<pid>/fdinfo` 的 `drm-total-*`）差多少，**未上真机**。

### 4.6 转场的步直接画进面板的缓冲（2026-11-29）

GPU 路径上转场的每一步以前是两遍整屏：转场的着色器（`SLIDE`、`PANEL`、`GROW`）画进一张离屏的步图（`gpu::Pic::Step`），上屏那一遍（`PRESENT`）再把它整张拷进 GBM 的缓冲。步本来就整屏画（§4.4），中间那张图只多了一次整屏的读和写。现在转场的着色器带着上屏那一遍的映射（转四分之一圈、大显示器上居中、窗口的行序朝上、屏幕以外是黑的：`COMMON` 里的 `seen`、`framed`），`show` 把这一步一遍画进面板这次要显示的那块缓冲：每一步少读写一次整屏（1080×2340 上读 10 MB、写 10 MB）。

- 步图只在要用时才建、才画：有面板时 `transition` 只记下这一步（计划、进度、两张图，`Gpu::step_due`）；直接画进面板的步不建步图，也不画它（步图第一次要时才建、经 `Mem` 记账，§4.5）。转场中途被接过去时（main.rs 把屏上那一步留下当旧画面，`keep(Pic::Step)`）才建步图、画进去；合成要画在这一步用到的屏幕图上之前，也先把这一步画进步图，所以留下的总是屏上显示过的那一步。留下别的图（开始新的转场）时这一步就不要了：新转场的第一步总在它自己的步被留下之前（main.rs 的 `kept`）。上屏的是别的图时转场已经结束，这一步也不要了：main.rs 只在转场还在走时留下步图；不这样的话，转场结束以后第一次画在它最后一步用到的屏幕图上，会白画一遍整屏的步图。熄屏（`release`，§4.5）放掉转场的两张图时这一步也不要了：它就是从那两张图画的。
- 晚画的步建不成步图（GPU 的内存不够、帧缓冲不完整）时，`keep`、`show`、`compose` 返回这个错，和以前 `transition` 建步图的错一样由 main.rs 交给 `give_up`：面板交回 CPU 路径，那一帧在 CPU 上画；画的路径上不 panic。
- 鼠标指针在屏上或开着颜色滤镜时照旧两遍：指针和滤镜在上屏那一遍做。没有面板（测试、`--bench`、`timing.rs`）时照旧马上画进步图。
- `gpu_drawn` 多一个 `straight`：直接画进面板的步数（[23](23-renderer-protocol.md) §3.1）；`perf.txt` 的 `gpu drew` 一行末尾是 `N of them transition steps straight onto the panel`。

测试：`gpu::tests::a_step_goes_straight_onto_the_panel`：模拟面板（和屏幕一样大、转了、比屏幕大）上，滑动、面板升起、从格子长出来的页三种转场的每一步，面板得到的就是 CPU 的那一步放到面板上的样子，步图没有建（`step` 还是空的，`Mem` 的字节没变；照以前的做法这条失败：`drawn into the step picture too`）；窗口的行序朝上时是同样的行倒过来；直接画过以后再留下这一步，这时才建步图（多一屏的字节），留下的是屏上那一步，哪怕它用到的屏幕图已经被画过（去掉「先画进步图」这条失败：`the step kept is not the one shown`）；上屏过别的图以后再画在这一步用到的屏幕图上，步图不动（去掉「上屏别的图就不要这一步」这条失败：`a step drawn after its transition ended`）；开着滤镜时走上屏那一遍，和以前一样；熄屏以后再画在这一步用到的屏幕图上，步图不再建（`release` 不扔下这一步时失败：`a step due outlived the panel off`）。`gpu::tests::a_step_due_without_a_picture_is_an_error`：`Mem` 不给建（测试用的开关 `refuse`）时，直接画进面板照旧，要用步图的三处（留下、经上屏那一遍、画在它用到的图上之前）都返回错，不 panic（`keep` 吞掉这个错时失败：`kept: Ok(())`）。`main.rs` 的 `no_memory_for_the_step_kept_gives_the_panel_to_the_cpu`：渲染器里接过转场时建不成步图，面板交回 CPU，那一帧照样上屏。§4.5 的长会话亮屏后的转场只重建起点那张（原来两张）。

开发机上的数（llvmpipe、`--vblank`，[37](37-motion.md) §2.9）：门槛那套操作里渲染器用的 CPU 秒数（llvmpipe 的着色器在 CPU 上跑，这就是 GPU 的活；在还没有 §4.5 的树上量的），整个面板（1080×2180）141 → 98（少 31%），产品的屏（480×640）25.6 → 19.6（少 23%），约四分之一的帧是直接画进面板的步；整个面板上每帧 p50 2.0 → 1.6 ms、p95 10.4 → 7.1 ms，转场中按的键 p50 42.8 → 34 ms；产品的屏上帧时间差不多。都过门槛。表和起伏在 37 §2.9 末尾。移到有 §4.5 的树上以后量了一对（2026-11-30，37 §2.9）：CPU 秒 145.7 → 106.3（1080×2180）、27.2 → 20.8（480×640），GPU 内存的峰少一屏（1080×2180 上 107.8 → 98.8 MB）：这套操作里步图一次也没建。

在 6T 上**未上真机**：要看的是转场时的帧时间和 GPU 的频率（[47](47-6t-checklist-part1.md) §14.3.1）。

还没做的（**未实现**），看过以后的判断：

- 原子提交（`FB_ID`、`IN_FENCE_FD`、`FB_DAMAGE_CLIPS`，`NONBLOCK` 加完成事件）：照主线内核的代码看，6T 的 msm 是原子驱动，legacy 翻页在内核里本来就变成非阻塞的原子提交（`drm_atomic_helper_page_flip`），换成原子提交本身省不下等待；msm 的 DPU 不认 `FB_DAMAGE_CLIPS`，命令模式也整帧传；virtio-gpu 从内核 6.8 起换了帧缓冲的提交不管损伤区域，更早的内核只传给的区域，而 Kario 能给的是相对上一帧变了的，翻到另一块缓冲时会漏传。有用的只剩 `IN_FENCE_FD`：显示和 GPU 是两个设备时代替翻页前的 `glFinish`（§4.1）。6T 不是两个设备。
- 160–225 ms 的交出：内核里 legacy 翻页和原子提交走同一条路，`drm_atomic_helper_swap_state` 要等上一次提交的硬件做完（`hw_done`），msm 的提交在那之前等命令模式的面板传完一帧（DPU 每次最多等 84 ms 才超时）；上一次翻页的事件一来就交下一帧时，ioctl 可能就卡在这里（**未验证**：6T 上看 `submit` 段和同一时刻 `dmesg` 有没有 `pp done time out`，[47](47-6t-checklist-part1.md) §14.3.1）。换成原子提交也一样卡；要渲染器不跟着停，只能把翻页的 ioctl 放到另一个线程（下一条）。
- 不阻塞的上屏：渲染器在 `scan_out` 里等上一次翻页（`wait`，最多一个周期），在 ioctl 里等内核。要不停，事件循环得在翻页事件来时醒（现在它只等消息通道），CPU 路径的两块哑缓冲还要加第三块；「更新的帧替换排队的帧」会白画被替换的帧，手机上费电。
- 上屏落后 3 帧（§4.4）：等上一次翻页完成再画时，空闲的缓冲有落后 2 帧和 3 帧的，Mesa 的 GBM surface 总选最老的那块。自己建缓冲（`gbm_bo_create`，经 EGLImage 画进去）就选落后 2 帧的那块，也不经 Mesa 的交换：2026-12-09 做了（§4.8）。

### 4.7 视频是 GPU 合成的一层（2026-11-30）

视频的帧是 mediad 写进共享内存表面的 RGB（[23](23-renderer-protocol.md) §4.2），每秒 15 帧，每帧 Shell 发一帧带新的帧号。以前 GPU 路径上和 CPU 路径一样：渲染器把最新那格拷成一张 RGBA 图，用 tiny-skia 缩放进 `media` 节点的框、画进内容的分段，GPU 再把分段里重画的那块当 RGBA 上传、合成。现在 L1（`PHONE_PAINT_GPU=1`）上视频是单独的一层：

- 录制时 `media` 节点的图和它的画中画（`paint.rs` 的 `picture`）记成 `Op::Video`（`Canvas::video`）。L1 的 `Layers` 最多抬出两个（`layers::MAX_VIDEOS`：主画面、画中画；`lift_videos`），要它的表面已经登记、大小和帧里 `image` 的 `w`、`h` 一样。抬出来的视频在分段里画成一个透明的洞，GPU 在合成着色器（`COMPOSE`）里把视频的纹理放在分段下面：之后画的东西（画中画的框、焦点条）照旧在视频上面，后抬出来的（画中画）在先抬出来的上面。
- 抬出来的视频的哈希不算帧号：新的一帧不让 CPU 画任何东西（分段不重画、不上传），屏幕上只有视频的矩形算变了；GPU 把这一帧从共享内存的那一格直接传进视频的 RGB 纹理（`Gpu::film`，经 `surfaces::view`：读前读后对帧号，和拷贝时一样），传的就是源的宽 × 高 × 3 字节，再只在那个矩形里合成。不抬出来的视频（没有表面、大小不对、超过两个、CPU 路径、L2）照旧画成图片，哈希算帧号，和以前逐字节相同。
- 缩放由 GPU 的双线性过滤做（`pixelated` 时取最近的点），llvmpipe 上和 tiny-skia 的双线性差不超过 2 级；`Layers::composed` 用 `canvas::film` 在 CPU 上算同样的画面，当 GPU 画面的参照。
- 每个视频一张 RGB 纹理，同一个表面、大小不变就一直用，进 `gpu_memory` 的 `videos`（§4.5）。
- `PHONE_PAINT_GPU_VIDEO=0` 关掉这一层，照以前画进分段（§3），用来对比。
- 网页（`web` 节点，[23](23-renderer-protocol.md) §4.2「网页」）在帧里也是带表面的 `media` 节点，同样抬出来，帧从共享内存上传；交出了缓冲的帧（2026-12-21，[23](23-renderer-protocol.md) §4.4）每块缓冲导入一次，不上传（`Film::Web`，§4.9.1）。
- 协议不为这一层改：它就是 [23](23-renderer-protocol.md) §9 设计的「合成时当一张图层放在 `image` 的位置」；帧当 dmabuf 导入、代替这里的上传（`Gpu::film`）是 2026-12-12 的事（§4.7.1）。日志里 `gpu: composing with` 那一行末尾多了 `dmabuf import`、`external textures`：驱动有没有 `EGL_EXT_image_dma_buf_import`、`GL_OES_EGL_image_external`（6T 上照 [45](45-6t-checklist.md) §14.50 看；测试 `gpu::tests::the_log_says_whether_dmabufs_import`，开发机的 llvmpipe 上是 `dmabuf import no, external textures yes`，GitHub runner 的 Mesa 25.2 上导入是 `yes`）。

测试：`layers::tests::a_video_is_composed_under_the_body`：一页视频（160×90 的主画面、64×48 的画中画，`surfaces::Fake` 当 mediad 写的表面），三帧：记成视频但不抬出来时和记成图片的画面逐字节相同（不抬出来的哈希不算帧号时失败：`a video recorded for the CPU path is not its picture`）；L1 抬出两个；第二帧起 CPU 什么都不画（分段没画、页面图层没变；抬出来的哈希也算帧号时失败：`the CPU painted for a new frame`），变了的只在视频的矩形里，上传的正好是两个源的像素数，视频的纹理记在 `videos` 下、按谁分的和计数相等，视频没了纹理也删掉；GPU 的画面在视频以外和 `Layers::composed` 逐字节相同、和 CPU 路径差不超过 `gpu::LEVELS`，在视频里和两者都差不超过 2 级（llvmpipe 上量到 1 级和 2 级）；没有表面的视频不抬出来，画面同 CPU 路径。

开发机上的数（`layers::tests::video_frames_cost`，`cargo test --release video_frames_cost -- --ignored --nocapture --test-threads=1`；llvmpipe；480×270 的视频，每帧录制、比较、合成、等 GPU 做完，300 帧的平均，两遍的平均，两遍差不到 5%；48 核的机器，负载 6–10）：

| 屏幕 | 视频 | 渲染器线程的 CPU | 加上 llvmpipe 的线程 | llvmpipe 在本线程画（`LP_NUM_THREADS=0`，一遍） | 墙钟 | 每帧上传 |
|------|------|------|------|------|------|------|
| 480×640@2 | 画进分段（以前） | 3.8 ms | 14.0 ms | 9.1 ms | 4.2 ms | 118 622 像素（RGBA） |
| 480×640@2 | GPU 合成 | 0.7 ms | 10.2 ms | 6.4 ms | 1.0 ms | 129 600 像素（RGB） |
| 1080×2180@2.25 | 画进分段（以前） | 16.9 ms | 63.5 ms | 49.4 ms | 18.5 ms | 628 320 像素（RGBA） |
| 1080×2180@2.25 | GPU 合成 | 0.75 ms | 48.8 ms | 34.8 ms | 2.3 ms | 129 600 像素（RGB） |

渲染器自己的 CPU 少了 5.6 倍（480×640）和 22 倍（1080×2180）：不再转换、缩放、画分段，上传的从框的大小变成源的大小。加上 llvmpipe 只少 23–30%：剩下的是 llvmpipe 在 CPU 上替 GPU 跑合成的着色器（视频的矩形两种做法都要合成），和唤醒它的 48 个线程；手机上这些在 GPU 上跑。6T 上每帧的 CPU 和 GPU 的频率**未上真机**（[45](45-6t-checklist.md) §14.50）。

#### 4.7.1 帧当 dmabuf 导入（2026-12-12）

L1 上视频这一层的帧可以不上传了：mediad 把表面排成可导入的样子、经 udmabuf 把两格各导出成一个 dmabuf，Shell 转交（[23](23-renderer-protocol.md) §4.3，2026-12-09）；phone-paint 现在把它们导入成 EGLImage、当纹理合成（`paint/src/gpu.rs` 的 `Film::In`、`import_slots`；`paint/src/surfaces.rs` 读 `PHSURF2`）：

- 声明：phone-paint 在 GPU 上合成视频（L1、视频这一层开着）、EGL 有 `EGL_EXT_image_dma_buf_import`、GL 有 `GL_OES_EGL_image`（`glEGLImageTargetTexture2DOES`）时才在 `ready` 的 `features` 里写 `dmabuf`。CPU 路径、L2、`PHONE_PAINT_GPU_VIDEO=0`、`PHONE_PAINT_GPU_DMABUF=0` 不写，mediad 就照旧写 3 字节一像素的 RGB，不为用不上的导入多写三分之一。
- 表面：`PHSURF2` 的头、行距、两格的偏移照 [23](23-renderer-protocol.md) §4.3 核对（`surfaces::layout_of`，和 Shell 的 `layoutOf` 一个规矩）；共享内存照旧映射，读帧号、导入失败时上传都用它。两格的描述符要是 dmabuf（`fstatfs` 是 `DMA_BUF_MAGIC`）、至少一格大，不然关掉、帧照上传（日志 `phone-paint: surface <id>: …; its frames are uploaded`）。
- 导入：表面第一次合成时每格建一个 EGLImage（`EGL_LINUX_DMA_BUF_EXT`，`XB24`、线性、偏移 0、行距照头）和一张纹理（`glEGLImageTargetTexture2DOES`）；以后每帧只按头里的最新格挑那张纹理，CPU 不拷、GPU 不传。Shell 重新登记表面时才重新导入。导入失败（驱动拒绝、不支持这个格式）记日志 `phone-paint: gpu: video <id>: dmabuf import: …; uploading its frames`，这个表面的帧照上传成 RGBA（4 字节一像素），不再试。
- 内存：导入的纹理的内存不是渲染器分的，`gpu_memory` 的 `videos`（§4.5）记 0；上传时是源的宽 × 高 × 4。
- 撕裂：GPU 合成时才读那一格。mediad 两格轮着写，渲染器两帧（15 fps 时 133 ms）还没合成完时它可能正写着 GPU 在读的那一格；上传时读后对帧号能发现，导入时发现不了。手机上合成一帧远短于此（**未上真机**）。
- `PHONE_PAINT_GPU_DMABUF=0` 不导入、照上传（§3），用来对比。

测试（旧代码上编译不过：`Kind::Udmabufs`、`Gpu::imports`、`Gpu::films` 都是新的）：`surfaces::tests` 的 `a_bad_layout_for_import_is_no_surface`（头、行距、偏移、格式不对的表面不登记）、`a_surface_laid_out_for_import_reads_as_its_rgb`（1 到 9 像素宽、行距对齐 256 字节，读出来是 RGB，最新格对）、`only_dmabufs_are_kept_for_import`（不是 dmabuf 的描述符关掉、表面照上传；描述符个数、格式不对的拒掉；描述符不漏；有 `/dev/udmabuf` 时真的 dmabuf 留下）；`layers::tests::a_video_imported_as_dmabufs_is_composed_without_uploading`：两个视频（160×90、64×48）的表面经真的 udmabuf 导出，四帧：导入的第二帧起上传 0 像素、`videos` 记 0，画面和同样的帧上传（4 字节一像素）合成的逐字节相同，视频里和 `Layers::composed` 差不超过 2 级、视频外逐字节相同；导入被拒（测试的开关）时照上传、画面相同；视频没了导入的也删掉。开发机上没有 Mesa 的 EGL，这些 GPU 测试在 GitHub 的 runner 上跑（Mesa 25.2 的 llvmpipe，先 `sudo chmod 0666 /dev/udmabuf`：那里它是 `root:kvm 0660`）；kario 的 CI 的 paint 任务不改它的权限，用到真 dmabuf 的两个测试在那里打印 `no /dev/udmabuf to open` 后通过、什么也没验证（**未实现**，要和 cirun 的 `run.yml` 一起改）。

数（`layers::tests::video_frames_cost`，同上表的做法，多了「上传 4 字节一像素」和「导入」两种；GitHub 托管的 runner 上的 llvmpipe（Mesa 25.2），[run 48963993577](https://github.com/kario-os/kario-ci/actions/runs/48963993577)，两遍的平均，两遍差不到 7%；480×640 上「画进分段」那一行没留下，见上表）：

| 屏幕 | 视频 | 渲染器线程的 CPU | 加上 llvmpipe 的线程 | 墙钟 | 每帧上传 |
|------|------|------|------|------|------|
| 480×640@2 | GPU 合成，上传 RGB（导入以前） | 0.45 ms | 4.6 ms | 1.6 ms | 129 600 像素（RGB） |
| 480×640@2 | GPU 合成，上传 4 字节一像素（导入失败时） | 0.21 ms | 4.4 ms | 1.3 ms | 129 600 像素（RGBA） |
| 480×640@2 | GPU 合成，导入 | 0.18 ms | 4.4 ms | 1.3 ms | 0 |
| 1080×2180@2.25 | 画进分段 | 10.4 ms | 29.4 ms | 15.5 ms | 628 320 像素（RGBA） |
| 1080×2180@2.25 | GPU 合成，上传 RGB（导入以前） | 0.50 ms | 25.1 ms | 6.8 ms | 129 600 像素（RGB） |
| 1080×2180@2.25 | GPU 合成，上传 4 字节一像素（导入失败时） | 0.24 ms | 24.5 ms | 6.3 ms | 129 600 像素（RGBA） |
| 1080×2180@2.25 | GPU 合成，导入 | 0.20 ms | 24.3 ms | 6.3 ms | 0 |

导入比上传 RGB（导入以前的做法）渲染器线程每帧的 CPU 少 0.27–0.30 ms，约六成。大半是格式：Mesa 把 RGB 的纹理存成 4 字节一像素，上传时在 CPU 上逐像素转换，同样的帧按 4 字节一像素上传只要 0.21–0.24 ms；导入把剩下的拷贝也省了，只剩挑纹理和提交。加上 llvmpipe 的线程、墙钟，导入和上传的差在两遍之间的差以内：llvmpipe 在 CPU 上替 GPU 合成，导入的纹理它照样要读一遍。mediad 那边导入时每帧多写三分之一（4 字节一像素）、多两次 `DMA_BUF_IOCTL_SYNC`，这里没量（**未验证**）。手机上上传要经驱动拷进 GPU 读的内存，导入应该省得更多；6T 上的数**未上真机**（[45](45-6t-checklist.md) §14.50）。

还没做的（**未实现**）：硬件解码器、相机给的 dmabuf（NV12 之类，要 `GL_OES_EGL_image_external`；现在只有 mediad 的共享内存经 udmabuf 导出的 `XB24`，[23](23-renderer-protocol.md) §9）；L2 上的视频（照旧画成图片）；相机的取景框是浮层（`paint.rs` 的 `viewfinder`），不是 `media` 节点，照旧画成图片（视频通话的两个画面是 `media` 节点和它的画中画，算在里面）。

### 4.8 自己的缓冲（2026-12-09）

6T 上 GPU 两条路按键的那一帧上屏都比 CPU 路径晚差不多一个面板周期，帧时间 p95 在两种大小上都卡在 17.5–17.9 ms（§11.1）；嫌疑在画完一帧到翻页之间 Mesa 的交换：它的节流、它总挑最老的缓冲（§4.4、§4.6 末尾）。现在 GPU 路径能不用 GBM surface 就不用（`paint/src/gpu.rs`、`gbm.rs`）：

- 启动时建（`Gpu::own`、`Gbm::create`）：三块面板大小、显示格式的 GBM 缓冲（`gbm_bo_create`，标志和 surface 的一样：扫描输出、渲染，在显示以外的设备上要线性，§4.1），每块做成一个 EGLImage（`EGL_NATIVE_PIXMAP_KHR`：Mesa 的 GBM 平台上的 `EGL_KHR_image_pixmap`），由一个 renderbuffer 拿着（`glEGLImageTargetRenderbufferStorageOES`，GL_OES_EGL_image），配一个帧缓冲；上下文不带 surface 当前（`EGL_KHR_surfaceless_context`）。每块在显示上的帧缓冲也在启动时建好（`ADDFB`/`ADDFB2`，或经 PRIME 导入，§4.1），显示不收的话第一帧以前就知道。
- 每帧：不调 `eglSwapBuffers`。上屏那一遍（或转场的一步，§4.6）画进挑中的缓冲，`glFlush` 交给 GPU（交出的 `swap` 那段现在就是这次 flush），照旧翻页；显示是另一个设备、或者 GPU 是软件光栅器（没有让显示等的栅栏）时，翻页前 `glFinish`，和两个设备时一样（§4.1）。等 GPU 画完上一帧（`gpu`，栅栏，§4.4）不变。
- 画进哪块：挑之前，上次要的翻页如果已经完成（`kms::Display::poll`，不等），它前面那块马上就空出来（surface 的要到下次翻页才放）；空着的里面挑最后画过的那块（`pool_back`），不挑最老的。年龄渲染器自己照 Mesa 给 surface 的算法算（不需要 `EGL_EXT_buffer_age`），所以上一次翻页完成以后画的帧补两帧的变化，翻页还在路上时画的补三帧；GBM surface 的（四块，挑最老的空闲）两种情况都补三帧。翻页都赶得上时两块轮流用，第三块闲着；下一帧赶上翻页还在路上就画进它，补上它闲着的那些帧的变化：变化的记录现在留 16 帧（以前 4 帧），比这还老的缓冲才画整屏。没有设备的面板上（`PHONE_PAINT_HEADLESS=paced`、`vblank`）模拟面板有三张纹理照这样挑，设 `PHONE_PAINT_GPU_POOL=0` 时是四张、照 surface 的规矩挑（下面的对比）。
- 内存：三块，和 Mesa 的 surface 稳定翻页时用的一样多（§4.4 的测试：第四块从来不建），照 surface 的算进 `gpu_memory` 的 `gbm`（§4.5）。熄屏时只留最后翻页过去的那块，另外两块放掉，亮屏后第一帧以前再建（§4.5；1080×2340 上熄屏少 19 MB）。
- 退路：设了 `PHONE_PAINT_GPU_POOL=0`（§3）、EGL 没有 `EGL_KHR_surfaceless_context` 或 `EGL_KHR_image_pixmap`、GL 没有 `glEGLImageTargetRenderbufferStorageOES`、缓冲或 EGLImage 或帧缓冲建不出来、显示不收某块的帧缓冲：照以前走 GBM surface，同一个 GBM 设备、同一个 EGL display；建了的都放掉（显示上的帧缓冲删掉，计数减回去）。`gui.log` 说原因：`phone-paint: gpu: buffers of our own: <原因>; through a GBM surface`（`PHONE_PAINT_GPU_POOL=0` 不写），`composing with` 那一行开头是 `own buffers yes` 或 `own buffers no (<原因>)`。
- 启动以后的退路（2026-12-09）：自己的缓冲出的错（亮屏后再建不成、没有空着的、显示上的帧缓冲建不成、翻页和设 CRTC 都被拒；`PHONE_PAINT_GPU_POOL_FAIL=<n>` 故意在第 n 帧这样）先退到 GBM surface，和启动时一样（`use_surface`），这一帧整屏画进 surface 的缓冲再交出（它的第一帧设 CRTC）；surface 的那一帧上了屏，才删掉自己的缓冲在显示上的帧缓冲、放掉它们，所以屏幕上那块一直在，不会因为删了正在扫描输出的帧缓冲黑一下。`gui.log` 写 `phone-paint: gpu: buffers of our own: <原因>; through a GBM surface from now on`，`present_caps` 以后是 `own buffers no (<原因>)`。连 surface 也建不成、或者经 surface 又出错，和别的错（GPU 出错、`PHONE_PAINT_GPU_FAIL`）一样退到 CPU 路径。以前启动以后自己的缓冲出错就直接退到 CPU。

测试（开发机上的 llvmpipe）：`gpu::tests::buffers_of_our_own_are_drawn_over_fewer_frames`（一串翻页已完成和还在路上的帧里挑哪块、年龄多少：2，或者 3，surface 的是 3；从不挑屏上的和排着的；闲了 12 帧的第三块还在记录以内，记录只留 4 帧时失败）；`buffers_of_our_own_draw_less_of_the_panel`（`flipping` 模拟面板：经 surface 的缓冲和经自己的，每帧都和整帧逐字节相同；上一次翻页完成以后自己的画得少，整串也少；日志那一行；把提前放出拿掉就失败：`drew 0.060 of the panel, a GBM surface 0.060`）；`an_eglimage_framebuffer_is_drawn_as_a_texture`（上屏那一遍画进 EGLImage 的帧缓冲，和画进纹理的一样，行从上往下，转过的、放在中间的都一样；EGLImage 是纹理的，`EGL_KHR_gl_texture_2D_image`）；`a_buffer_let_go_of_is_uncounted`；`a_panel_of_no_devices_buffers_are_counted` 两种都测；`buffers_of_our_own_go_while_the_panel_is_off`（`flipping` 模拟面板，2026-12-09：熄屏时留下的是最后翻页过去的那块，哪怕它的翻页还在路上，另外两块放掉，字节、纹理个数、`panel` 都少两块，`released` 记上；亮屏后第一帧以前建回来，计数回到熄屏前，第一帧整屏画进新建的一块；每帧和整帧逐字节相同，也和一直亮着的那一遍逐字节相同；原来的代码上失败：熄屏时 `panel` 还是三块）；`a_failing_buffer_of_our_own_hands_the_panel_to_a_surface`（同样的模拟面板，`PHONE_PAINT_GPU_POOL_FAIL` 在第 4 帧：这一帧经模拟的 surface 上屏，`show` 不返回错，之后都是 surface 的四张纹理，每帧和整帧逐字节相同，自己的三张放掉，`present_caps` 说原因；再出别的错（`PHONE_PAINT_GPU_FAIL`）照旧返回给 main.rs 退到 CPU；原来的代码加上这个故意失败的开关以后失败：`frame 3: failing on purpose at frame 4 (PHONE_PAINT_GPU_POOL_FAIL)`，错一直交到 CPU）。开发机的 GPU（VMware 的 SVGA，没开 3D）建不了 GBM 缓冲（Mesa 的 kms_swrast 在它的 render node 上建不了 dumb buffer，card 不归我们开），所以 GBM 缓冲、它们的 EGLImage、它们在显示上的帧缓冲没有单元测试跑过；QEMU（virtio-gpu 上的 kms_swrast）上 2026-12-12 跑了（§7.6）：`own buffers yes`，一直在它们上面合成到最后，按键的画面和 CPU 那次一样，面板灭、亮一次，两块放掉又建回来（`drop_pool`、`own`）；启动以后在 GBM 缓冲上退到 surface（`let_go`、真的 GBM surface 接手）还是只编译过、没跑过；6T 上**未上真机**（[45](45-6t-checklist.md) §14.86）。

开发机上的数（8 核，旁边跑着别的任务的 bitbake，负载 28–39；`tools/perf/host.sh --vblank --runs "soft-full soft-target"`，llvmpipe，按垂直消隐翻页的模拟面板；两样轮流跑五轮，先后每轮对调；给的是五轮的范围，括号里是平均；第五轮 surface 在产品大小上那一次在序列第 49 行停了，负载下没到那个画面，不算）。晚的帧跟着机器的负载走（每次的帧时间 p50），两列都是，分不出两样；整个面板上上屏画的比例和渲染器的 CPU 每一轮都更低，产品大小上在波动以内。量的是什么：只是挑哪块缓冲画多少、花多少。模拟面板没有交换，所以 Mesa 的交换和它的节流两列里都没有；6T 上晚的那一帧去没去掉，看 [45](45-6t-checklist.md) §14.86。

| 门槛的序列 | surface（`PHONE_PAINT_GPU_POOL=0`） | 自己的 |
|------|------|------|
| 整个面板（1080×2180）：动画里晚的 / 丢的帧 | 367–447 / 623–752（412 / 707） | 387–440 / 653–858（413 / 728） |
| 整个面板：上屏画的占面板的比例 | 31.7–35.5%（33.2%） | 29.5–31.3%（30.4%） |
| 整个面板：渲染器的 CPU | 51.7–54.3 s（52.9 s） | 49.7–51.0 s（50.2 s） |
| 整个面板：帧时间 p95 | 75.6–80.5 ms | 70.9–80.3 ms |
| 产品大小（480×640）：动画里晚的 / 丢的帧 | 250–405 / 289–505（310 / 376；四轮） | 277–374 / 330–529（333 / 436） |
| 产品大小：上屏画的占面板的比例 | 45.0–47.4%（46.1%） | 43.0–48.6%（44.9%） |
| 产品大小：渲染器的 CPU | 13.3–14.5 s（13.9 s） | 12.7–14.1 s（13.6 s） |
| 产品大小：帧时间 p95 | 35.0–43.8 ms | 36.2–44.0 ms |

没做的（**未实现**）：第四块缓冲或者不阻塞的上屏（§4.6 末尾）。熄屏放掉不在屏上的两块、启动以后退到 surface 2026-12-09 做了（上面），**未上真机**。

### 4.9 网页视图的缓冲（2026-12-19；QEMU 的 virgl 上 ✓；**未上真机**；交给渲染器 2026-12-21，§4.9.1）

网页在 GPU 上合成时（[14](14-tui-route-and-app-framework.md) §5「CPU 还是 GPU」，为什么用这条路也在那里），phone-webview 经 WPEBackend-fdo 1.16 的 DMA-BUF 池（不稳定的接口 `wpe_view_backend_dmabuf_pool_fdo_*`，`wpe_fdo_initialize_dmabuf`）给网页进程缓冲（`webview/gpu.c`）：

- 建：网页进程的目标要一块缓冲时（第一帧要一块；phone-webview 还拿着那块时再要一块），phone-webview 在渲染节点上用 GBM 建一块视图大小的缓冲，XR24（`DRM_FORMAT_XRGB8888`）、线性（`GBM_BO_USE_RENDERING | GBM_BO_USE_LINEAR`），连同 DMA-BUF 的 fd、行距、偏移、修饰符交给 fdo。phone-webview 拷完马上把缓冲还回去，网页进程下一帧还用它，所以 QEMU 里一个视图一直只有一块；测试要求不超过三块（日志 `view N: M frames, X ms a frame to copy, B buffers on the GPU`）。
- 每帧：网页进程提交一块，phone-webview 用 GBM 映射它（`gbm_bo_map`，只读），转成 RGB 拷进视图的共享内存（和共享内存的路同一个拷法），马上把缓冲还给网页进程，帧号交给 Shell；帧完成照旧等面板显示了它（[14](14-tui-route-and-app-framework.md) §5「流畅」）。映射的是同一个 DMA-BUF 再导入一次的那块（`reader_of`）：virgl（Mesa 26）从不把自己建的缓冲从宿主机读回来（当成只有 CPU 写），导入的每次映射都读回；freedreno 上导入的就是同一块。
- 上下：WebKit 往池子的缓冲里是倒着画的（页面的顶在 GL 的最下一行），Mesa 的驱动上 GL 的最下一行是缓冲的第一行，所以页面的顶是第一行，phone-webview 从第一行起拷、不翻。起 GPU 的路以前的测试帧照 WebKit 的画法（DMA-BUF 导入成 renderbuffer、帧缓冲）画下红上蓝，读回来第一行要是红的；是蓝的就不走 GPU 的路（`a test frame read back upside down, as pages would be`），页面不会倒着显示。QEMU 的 virgl 上第一行是红的，WebKit 的帧也是正的。
- fdo 1.16 的毛病和绕法。服务端：它从不调 `destroy_entry`，网页进程毁掉一块缓冲（`wl_buffer`）也不告诉 phone-webview，所以 phone-webview 在每块缓冲的资源上挂毁掉的监听（池子条目的第一个字段，`POOL_KNOWN`），毁掉时放掉 GBM 的缓冲和 fd；`wpe_view_backend_dmabuf_pool_fdo_destroy` 把视图的 backend 毁两次（先毁一次，再 `delete` 池子，池子的析构又毁一次），第一个关掉的视图就让 phone-webview 崩溃，所以 phone-webview 照 exportable 的办法毁池子（`gpu_pool_destroy`，两个结构一样；`TestWebGPUViewCloses`，旧代码上 phone-webview 在 `wpe_view_backend_destroy` 里崩溃）。客户端（网页进程里）：池子的目标只在 deinitialize 时放掉自己的缓冲，WebKit 2.50 以前（容器和 QEMU 里 Debian 的 2.48.3）毁目标时不先 deinitialize，关掉的页面的缓冲（phone-webview 这边的 `wl_buffer`，网页进程里的 EGLImage）就一直留到网页进程结束；WebKit 2.50 起（镜像的 2.52.6）毁目标前先 deinitialize，可毁缓冲的请求没人发出去，网页进程没有别的页面时要等它下一次和 phone-webview 说话。WebKit 关掉视图以后还留着它的网页进程给下一个视图用，所以 2.48 上每关一个视图 phone-webview 就多拿一块缓冲：QEMU 里关 6 次以后 7 个 DMA-BUF（之前 1 个），60 秒里一个也没放；`WAYLAND_DEBUG` 里网页进程从没发 `wl_buffer.destroy`，它的事件队列毁掉时写着「wl_buffer#11 still attached」。镜像给 WPEBackend-fdo 打了补丁（`yocto/meta-phone/dynamic-layers/webkit/recipes-browser/wpebackend-fdo`）：目标毁掉时也放掉缓冲，用建 EGLImage 时的 EGL display（这时没有当前的上下文，GL 的对象随 WebKit 的上下文没了），放掉以后马上把请求发出去。QEMU 的客户机用同一个补丁编的 fdo 换掉 Debian 的（`webview/gpu.Containerfile`、`gpu-init.sh`）。补丁先在 QEMU 的 2.48.3 上跑过；镜像的 2.52.6 走的是 deinitialize 加上发出去那一半，镜像编的这一套 2026-12-21 起在 QEMU 的 virgl 上跑过（下面测试的最后一条），**未上真机**。

测试（`make web-gpu-test`，`shell/webgpu_test.go`，QEMU（TCG）的客户机，virtio-gpu 加 virgl，宿主那边 llvmpipe）：

- 和共享内存的路逐像素比（`TestWebGPUPixelsAsSharedMemory`）：同一页（字、渐变、圆角、画布的圆、上下两条色条）在 456×512、2 倍下各画一遍。容差：每个通道的平均差不超过 2，有一个通道差过 48 的像素不超过 2%（GL 和 CPU 的抗锯齿、渐变本来就略有不同）。量到的（两次）：平均差 0.07、0.10，差过 48 的都是 0.00%，最大 13、18。
- 拷贝：QEMU 里 456×512 一帧 11.3–12.4 ms，一阵帧里有过 22.6 ms：virgl 每次映射都把缓冲从宿主机读回来，再经 TCG，和真的 GPU 没法比，只说明这一步在。6T 的大小上一帧 7.8 MB，真的数在 [45](45-6t-checklist.md) §14.134 量，QCM6490 在 [46](46-qcm6490-checklist.md) §5.5。
- 流畅（`TestWebSandboxSmooth` 在 `make web-gpu-test` 里，`PHONE_WEB_SMOOTH=feed,search`，GPU 那一半加 `PHONE_WEB_SMOOTH_GPU=1`）：QEMU 里 GPU 的路在宿主机上用 llvmpipe 画（经 virgl，不经模拟），共享内存的路在模拟的 CPU 里用 softpipe 画，所以这些数只说明两条路都量得出来、拷贝随视图变大，不是手机的数。参考机的大小（456×512、2 倍）上甩的时候：GPU 的路 feed 每秒 20.8 帧、search 36.6 帧（25 ms 以内的间隔 62%、65%），每帧 CPU 104.8、43.5 ms，拷贝 12.4、13.2 ms；共享内存的路每秒 0.5、1.0 帧，每帧 CPU 4170、1860 ms，拷贝 3.5、2.9 ms。6T 的大小（1026×1892、4.5 倍）上 GPU 的路每秒 4.6、22.4 帧，拷贝 30.3、29.3 ms；共享内存的路甩的时候一帧也没出。
- 视图关掉（`TestWebGPUViewCloses`，上面）和不漏（`TestWebGPUNoLeaks`）：同一个视图载入 200 页，后 180 页里两个进程的描述符不涨（容 3 个），DMA-BUF 不过 3 个；第二个视图开了又关：WebKit 留下它的网页进程给下一个视图，phone-webview 也留着和那个进程连着的 5 个描述符（共享内存的路一样），所以以它第一次关掉以后的数为准，再开关 10 次，两个进程的描述符都不涨（容 3 个），DMA-BUF 回到只有第一个视图时的数。QEMU 里 180 页 22–30 秒，phone-webview 一直 1 个 DMA-BUF，描述符 33 到 33（另两次 33 到 36、36 到 36），网页进程 25 到 25；第二个视图第一次关掉以后 phone-webview 38 个描述符，再开关 10 次还是 38 个、1 个 DMA-BUF，网页进程都是 25 个。客户机用 Debian 的 fdo（没有补丁）时这一项失败：再开关 10 次以后 6 个 DMA-BUF、43 个描述符（第一次关掉以后 39 个；中途 WebKit 换过一个网页进程，旧的那个的缓冲跟着它没了，所以不是 11 个）。
- 镜像（2026-12-21；`make yocto-web-test` 加 `WEB_RUNS='cpu gpu-dmabuf'`，[40](40-testing.md) §15.1；数是 QEMU 的 virgl 上的，宿主机的 llvmpipe 画；**未上真机**）：web-test 镜像自己编的 WebKit 2.52.6、打了补丁的 WPEBackend-fdo 1.16.0、Mesa 和 phone-webview，不是容器里那一套。phone-webview 在第二块 virtio-gpu 上走了 GPU 的路：`pages drawn on the GPU (composed by the GPU: virtio_gpu on /dev/dri/renderD129, frames by DMA-BUF (XR24, linear))`。和 `cpu` 那一遍的截屏（同一个镜像走 CPU 的路）比，每个通道的平均差：浏览器的页 0.00；流畅的几页 comments、news、search 0.05、0.04、0.17；差过 48 的像素没有（0.00%）。甩 feed：14 行帧的日志，5 行在输入以后，都是 `composed on the GPU (frames by DMA-BUF)`，一个视图最多 1 块缓冲，当天几次跑下来一个视图平均拷一帧 12.7–17.1 ms（单阵 8.8–31.1 ms；virgl 经 TCG 读回，不是手机的数）。浏览器的视图关掉、从历史里开下一个，20 次：phone-webview 从头到尾 1 个 DMA-BUF（1052672 字节，它那一块 GBM 缓冲），描述符 43 和 45，两个网页进程 29 和 29、31 和 32（每个进程取两个视图里最高的：WebKit 的两个网页进程轮流接视图，显示着页面的那个多 3、4 个描述符）。不打补丁（同一个镜像，本地的 kas 文件把补丁去掉）：GPU 的路和帧的日志一样，20 个视图也过了，可 phone-webview 从第二个视图到第 21 个一直拿着 2 个 DMA-BUF（2105344 字节），有补丁时是 1 个，它的 `webview.log` 里有 5 次 `wpe_dmabuf_data#N still attached` 的警告，有补丁的那一遍没有；所以在 virgl 上补丁省下的是每个显示着的视图一块缓冲（这个尺寸 1 MB），不是止住一个越涨越多的漏。这一遍还找出一个渲染器的、不是 GPU 这条路的毛病：phone-paint 在 CPU 上合成时按 surface 的名字和帧号留着解好的帧，浏览器每个视图的 surface 同名，Shell 再交过来的视图帧号又从 1 数，所以后面的页显示的是前面视图的帧（两遍都是；流畅的几页差了 33 左右）。从此键里也有 surface 的登记（`paint/src/canvas.rs`，测试 `a_surface_handed_over_again_shows_its_own_frames`）；这关系到所有 phone-paint 在 CPU 上合成的产品（`paint_gpu = off`，QCM6490 默认的）。

上面说的是 phone-webview 自己拷的时候（渲染器没有 `handover`，或者不交出的时候）。2026-12-21 起帧连缓冲交给渲染器（§4.9.1）。

#### 4.9.1 帧交给渲染器（2026-12-21；QEMU 的 virgl 上测过；**未上真机**）

渲染器声明了 `handover`（phone-paint 有侧通道就声明）时，phone-webview 不再拷：每帧连它所在的缓冲交给 Shell，Shell 查过以后经侧通道转给渲染器，面板显示了更新的一帧才把缓冲还给网页进程（协议、检查、先后都在 [23](23-renderer-protocol.md) §4.4）：

- phone-webview：一个视图手里至多 3 块（`RING`：显示着的、下一帧、下一帧上屏时 WebKit 画的那一帧；2026-12-23 起 WebKit 比面板早画一帧，平常就是 3 块，以前多半 2 块，6T 的视图大小一块 7.8 MB，[14](14-tui-route-and-app-framework.md) §5「流畅」），多了下一帧等一块还回来；渲染器 100 ms（或 3 个周期）不说上屏就只留最新的一块、按 `hz` 走帧；只在直接映射池里的缓冲（渲染器就是这样读的）看得到 GPU 画的时候交出（启动时的 `cpu_sees`；virgl 上直接映射读到的是旧的，宿主机的像素只在 GBM 映射时才读回来，所以 QEMU 里是测试用 `PHONE_WEBVIEW_DEBUG=handover-copy` 交出，同时照旧经 GBM 拷一份，好让测试读到像素）。日志：帧统计写 `composed on the GPU (frames by DMA-BUF), handed over: …`（或 `copied`、`N of M handed over`），每段帧的行全交出时写 `nothing copied`，第 10、100 帧和每 1000 帧一行 `N frames, all handed over, B buffers on the GPU`。
- phone-paint 在 GPU 上合成时（`paint_gpu = compose`）：网页这一层（§4.7）的帧不上传，每块缓冲导入一次（`EGL_EXT_image_dma_buf_import`，XR24，偏移、行距，驱动有 `EGL_EXT_image_dma_buf_import_modifiers` 时带修饰符），合成 `buf` 那块的纹理；导入失败退回上传（从缓冲读出来）。`gpu_memory` 的 `videos` 记 0：内存是网页进程的。这时网页的一帧从画到上屏一个像素都不经 CPU。
- phone-paint 在 CPU 上画时（`paint_gpu = off`，QCM6490 的产品现在的默认）：只读映射缓冲，在 `DMA_BUF_IOCTL_SYNC` 的开始和结束之间读出这一帧、换成 RGB，和以前 phone-webview 的拷贝一样贵，只是换了进程（省掉写共享内存、再读一遍）；只读线性的缓冲（phone-webview 建的都是线性的）。每次读的毫秒记在日志里：`phone-paint: web:<…>: N handed-over frames copied, X ms a frame, at most Y (WxH, read between DMA_BUF_IOCTL_SYNC's start and end)`（第 1、10、100 帧和每 1000 帧一行）。
- 什么时候还是拷：渲染器没有 `handover`、`presented` 或 `shm`（phone-gui），Shell 拒了一块缓冲（这个视图以后都拷），CPU 映射看不到 GPU 画的，WebKit 走共享内存的路（`web_gpu` 关着、GPU 的路起不来退到 llvmpipe 或共享内存，§4.9 上面、[14](14-tui-route-and-app-framework.md) §5）：都和以前一样拷进共享内存。

**`web_gpu` 的产品要不要 `paint_gpu = compose`**：CPU 画的时候，每帧读一遍网页视图那么大的缓冲（6T 上 1026×1892，7.8 MB；参考机 456×512，0.9 MB）。这一次读要多久，取决于缓冲在 CPU 那边是不是缓存的（GPU 驱动给的线性缓冲可能是写合并的，CPU 读起来慢得多，**未验证**）、`DMA_BUF_IOCTL_SYNC` 要不要刷缓存，QEMU 的数（virgl 每次映射都从宿主机读回来）说明不了。定法：在真机上开着网页甩一阵，看 phone-paint 日志里的 `handed-over frames copied` 那一行；一帧超过约 4 ms（60 Hz 一帧 16.7 ms 的四分之一）就让 `web_gpu` 的 SKU 用 `paint_gpu = compose`，没超过就留在 CPU 上（GPU 合成整个界面耗电更多，[14](14-tui-route-and-app-framework.md) §5「CPU 还是 GPU」）。6T 上量的步骤是 [45](45-6t-checklist.md) §14.140，QCM6490 的板子上是 [46](46-qcm6490-checklist.md) §5.5。改法已经备好：phone-sku 配方的机器变量 `PHONE_WEB_PAINT_COMPOSE`，默认 `"0"`；机器配置设成 `"1"`，有 `web_gpu`、`paint_gpu` 是 off 的 SKU 的镜像里 `sku.json` 写 `paint_gpu = compose`（`PHONE_PAINT_GPU_DEFAULT` 设了的话听它的；镜像的检查照样要有 GPU 的 Mesa 驱动，§5）。测试 `tools/sku_test.py` 的 `test_web_paint_compose`。哪台机器设它是负责人在有了数以后定的（**未决定**）。

测试：Shell（[23](23-renderer-protocol.md) §4.4 列的那些：替身、udmabuf、phone-paint 无头画出来和拷进表面的一样）；phone-paint：`surfaces::tests::only_a_dmabuf_holding_its_frame_is_a_buffer`、`a_handed_over_frame_reads_as_its_rgb`、`buffers_go_with_their_surface`，`layers::tests::a_handed_over_frame_paints_as_in_its_surface`（CPU 路径），`layers::tests::a_web_page_handed_over_in_its_buffers_is_composed_without_uploading`（GitHub 的 runner 上 llvmpipe 真的导入：一个像素都不上传、`videos` 记 0，画面和同样的帧从表面上传的逐字节相同，导入被拒时照上传、画面相同，放掉的缓冲不再导入）；QEMU 里（`make web-gpu-test`）：`TestWebGPUFramesHandedOver`（真的 WebKit 甩 feed 页：每帧说在哪块缓冲里，每块缓冲在提到它的帧之前来、查得过 `media.CheckBuffer`，一个视图至多 3 块，那一阵帧的行写 `handed over`、`nothing copied`；`panel` 收回以后从下一帧起又拷）、`TestWebGPUHandoverUnpresented`（渲染器不说上屏，页面照样按 `hz` 走，缓冲还回去）、`TestWebGPUNoLeaks` 的 `handed over`（200 次换页两个进程的描述符不涨、DMA-BUF 不过 3 块）；`TestWebGPUFrames` 照旧是拷的那条路（没要交出时不交出）。

镜像（2026-12-22；`make yocto-web-test WEB_RUNS='cpu gpu-dmabuf'`，`gpu-dmabuf` 用 `PHONE_WEBVIEW_DEBUG=handover-copy`，[40](40-testing.md) §15.3；QEMU 的 virgl 上，**未上真机**）：24 个视图的帧全交给 phone-paint，一个视图最多 2 块缓冲（上限 3），帧的日志都是 `nothing copied`；phone-paint 在 CPU 上读交过来的帧 456×512 平均一帧 5.29 ms、最慢 66.11 ms（virgl 每次映射都从宿主机读回来，不是真机的数）。板子上要看的 virgl 看不出来：真 GPU 的修饰符和分块（Adreno 的 UBWC：phone-webview 建的是线性的，导入要认）、KGSL/msm 驱动导出 DMA-BUF、CPU 读写合并内存的快慢（上面那条 4 ms 的线）。

6T 上（第 019 轮，2026-12-23，测试者的 `webview.log`）：帧全交出（`nothing copied`）、一个视图多半 2 块缓冲、按面板的 60 Hz 走，动画却每秒只有 30 帧、间隔中位数 32.8 ms，负责人觉得画面「晃眼」。不在缓冲和栅栏：phone-webview 等一帧上了面板才让 WebKit 画下一帧，画、交出、Shell 的一帧、合成、翻页加起来超过一个周期，每帧就占两个周期；2026-12-23 起 WebKit 比面板早画一帧（[14](14-tui-route-and-app-framework.md) §5「流畅」，6T 上的检查 [45](45-6t-checklist.md) §14.153）。QCM6490 的 Adreno 643 走同一条路，同样适用。**未上真机**。

## 5. 镜像

`yocto/kas/phone-qemuarm64.yml` 的 `gpu` 一段把 Mesa（MIT）配成 `gallium opengl egl gles gbm expat xmlconfig zlib`：DRM 上的 EGL、GLES 2 和 GBM，不要 X11、Wayland、Vulkan，不要 LLVM。它的 gallium 驱动是 softpipe（总有），显示没有 GPU 驱动时经 kms_swrast 用它；手机的机型再加自己 GPU 的驱动（6T 的 `phone-fajita.yml`：freedreno）。phone-paint 推荐 Mesa 的包（`RRECOMMENDS`：libegl-mesa、libgles2-mesa、libgbm、mesa-megadriver），而不是依赖：没有它们就用 CPU 画。

| QEMU 镜像多出来的（2026-11-21 构建，Mesa 26.0.5） | 字节 |
|------|------|
| `libgallium`（softpipe、kms_swrast 和着色器编译器） | 16 724 600 |
| `libegl-mesa` | 330 207 |
| `libgbm` | 200 823 |
| `libdrm`（镜像里原来没有别的用它） | 133 265 |
| `mesa-megadriver`（GBM 后端 `dri_gbm.so`） | 74 855 |
| `libgles2-mesa` | 67 474 |
| 合计 | 17 531 224（17.5 MB） |

- 为什么不要 llvmpipe：光它的 `libLLVM` 就约 116 MB，是 Mesa 其余部分加起来的好几倍，而且默认本来就不用 llvmpipe（§3）。softpipe 慢（QEMU 的显示上 TCG 下 480×640 一帧约半分钟，§7.2），只对测试模式有影响。2026-12-19 起带网页视图的镜像有 llvmpipe，是 GPU 不合成网页时网页视图的退路（[14](14-tui-route-and-app-framework.md) §5）：`yocto/kas/webview.yml` 加上 Mesa 的 `gallium-llvm`，LLVM 只编手机处理器这一个目标（`LLVM_TARGETS_TO_BUILD:pn-llvm`，AArch64），小了一半：QEMU 的网页镜像（2026-12-19）里 `llvm` 包 55 499 072 字节（用 oe-core 的十一个目标是 116 857 512），其中 `libLLVM.so.22.1` 55 364 008 字节，`libgallium-26.0.5.so` 多 917 808 字节（llvmpipe），根文件系统多 56.4 MB，槽位镜像 861 782 016 → 935 706 624 字节。phone-paint 在那里也和别处一样只在测试模式 `soft` 下用 llvmpipe（§3）。
- 许可：Mesa 和 libdrm 是 MIT；没有 GPLv3（`INCOMPATIBLE_LICENSE` 让构建通过了；`scripts/yocto-check.py` 通过）。
- 产品镜像：`kario-internal` 的 `kas/product.yml` 包含这个 kas 文件，所以 Mesa 一样；这一批**没有构建**那个镜像（它的构建目录不归这一批）。
- 网页覆盖层（`yocto/kas/web.yml`）：WPE 经 Mesa 的 EGL 在 Wayland 平台上渲染，所以它把 `gpu` 一段去掉的加回去（Wayland、X11、Vulkan、Zink、virgl、视频编解码：这个发行版下菜谱的默认值），2026-12-19 起还有 llvmpipe（见上），不要 `gallium-llvm` 一并带来的 Vulkan 驱动 lavapipe（`VULKAN_DRIVERS_SWRAST:pn-mesa` 为空：镜像里没有 Vulkan 加载器）。**未验证**：这一批没有构建网页镜像；2026-12-19 构建了 QEMU 的网页镜像（`yocto/kas/web-test.yml`），它的 Mesa 的 gallium 驱动是 freedreno、llvmpipe、softpipe、virgl、zink，Vulkan 驱动是 freedreno、gfxstream、virtio。
- 一加 6T：`phone-fajita.yml` 追加 `freedreno`。2026-11-25 构建的 6T 镜像（kas 和现在的一样）的 manifest 里有 `libgallium`、`libegl-mesa`、`libgles2-mesa`、`libgbm1`、`mesa-megadriver`（Mesa 26.0.5）和 `libdrm2`；`libgallium-26.0.5.so` 19 091 256 字节（比 QEMU 的多出来的是 freedreno），它认的 GPU 名字里有 `FD630`；`/usr/lib/gbm/dri_gbm.so` 在。GPU 固件：`linux-firmware-qcom-adreno-a630` 的 `qcom/a630_sqe.fw`、`qcom/a630_gmu.bin`，`firmware-oneplus-sdm845` 的 `qcom/sdm845/OnePlus/enchilada/a630_zap.mbn`（就是 6T 设备树 `gpu_zap_shader` 的 `firmware-name`）。内核：`CONFIG_DRM_MSM=y`（编进内核，没有要签名的模块），msm 的 `separate_gpu_kms` 默认关，显示和 GPU 是一个 DRM 设备（card 和 `renderD128`），phone-paint 在 card 的 fd 上渲染（§4.1 的 `node::choose`）。沙箱：渲染器由以 root 运行的 `phone-display.service` 起，单元不限设备，card 在降权以前打开；seccomp 只拦列出来的系统调用（不拦 ioctl、mmap），freedreno 要的 msm 的 ioctl 在 card 上不用认证（内核里只带 `DRM_RENDER_ALLOW`）。2026-11-28 这一套在 6T 上起来了（报告 009：`composing with FD630`；沙箱那一段先改过，§4）。它的 tune 和 qemuarm64 的（cortexa57）不同，所以两份 Mesa 在共用的 sstate 里不会互相覆盖包：到 017b 是 oe-core 的 cortexa75-cortexa55，它让 GCC 用 6T 的 Kryo 385 没有的点积指令，浏览器死于 SIGILL；以后是 meta-phone 的 `kryo385`（`-mcpu=cortex-a75.cortex-a55+nodotprod`，包的架构也是 `kryo385`；kario-bsp 的改动在 pin-57fc099 里，kario 2026-12-10 起钉它，018 起的镜像都有），`make yocto-web-test` 的 qemuarm64 也用它，和 6T 共用这些包；每个镜像构建时照板子的 CPU 特性检查（[24](24-sku-framework.md) §2，[47](47-6t-checklist-part1.md) §14.29）。机主构建：[39](39-oneplus-6t.md) §4，然后在镜像的 manifest 里 `grep -e mesa -e gallium`。
- 镜像检查（`phone-gpu.bbclass`，`phone-image` 继承）：镜像的 `sku.json` 的 `paint_gpu` 不是 `off`（板子的，或 §3 的构建开关）时，镜像里要有 phone-paint 加载的 `libEGL.so.1`、`libGLESv2.so.2`、`libgbm.so.1`，libgbm 指的目录里有 GBM 后端 `dri_gbm.so`，用 libglvnd 时有 Mesa 的 EGL 厂商文件（`share/glvnd/egl_vendor.d`），还要有板子 GPU 的 Mesa 驱动，缺一样 `do_image_qa` 就失败（`gpu-driver`）。GPU 的内核驱动：`sku.json` 的 `gpu_render`，没有就是板子的 `gpu_driver`（[24](24-sku-framework.md)；SKU 的 kas 叠加层写成 `PHONE_SKU_GPU_DRIVER`）；`paint_gpu` 不是 `off` 的板子两样都没写，`tools/sku.py` 就不收。Mesa 24.2 起所有驱动都在 `libgallium-*.so` 里，没有 `lib/dri`；那里驱动的名字什么也说明不了（kmsro 的列表和没编进来的驱动的桩都带着），所以检查找只有那个驱动的代码才有的字符串（它的调试变量名：freedreno 是 `FD_MESA_DEBUG`）；更早的 Mesa 找 `lib/dri/<内核驱动>_dri.so`。认得的内核驱动：msm（freedreno）、panfrost、etnaviv、lima、vc4、virtio_gpu（virgl），别的直接失败，要先教会 `files/phone-gpu-check.py`。测试：`yocto/gpu-check-test.py`（编出来的根文件系统）；拿 009 镜像里的真文件跑：带 freedreno 的 `libgallium` 对 msm 通过，假装 GPU 是 Mali（panfrost）就失败。所以 009 的 Mesa 本来就是好的，GPU 没起来是沙箱的事（§4）。
- GPU 固件在 initramfs 里（`phone-initramfs.bb` 的 `PHONE_INITRAMFS_FIRMWARE`：文件，`PHONE_INITRAMFS_FIRMWARE_PACKAGES`：有这些文件的包）：msm 编进内核，开机 5.5 秒左右绑定时内核的 fbdev 就打开 card，msm 这时加载 GPU，根文件系统还没挂上，于是 `Direct firmware load for qcom/a630_sqe.fw failed with error -2`、`failed to load a630_sqe.fw`，到渲染器第一次打开 card 才加载上（008 的日志在 36.7 秒）。现在 6T 的 `phone-fajita.yml` 把 `qcom/a630_sqe.fw`、`qcom/a630_gmu.bin`（`linux-firmware-qcom-adreno-a630`）和设备树 `firmware-name` 指的 `qcom/sdm845/OnePlus/enchilada/a630_zap.mbn`（`firmware-oneplus-sdm845`）放进 initramfs；那两个包和它们要的包装进来的别的文件构建时删掉，只留这三个、有它们的包的许可文件（`LICENSE.qcom`）和 initramfs 别的包本来的（`regulatory.db`），清单里的文件不在就构建失败。代价：GPU 在开机时就为 fbdev 起来一次（之后按 msm 的运行时电源管理挂起，CPU 路径不再用它）；6T 的启动镜像也带上了 `CLOSED` 的 zap 固件，和它的根文件系统一样不能发布（kario-bsp 的固件菜谱的说明）。原来不放进 initramfs 就是因为这两条（[39](39-oneplus-6t.md) §8.1 原来的说法）；机主要固件在 msm 绑定时就在，另外两条路（msm 编成模块、关掉 fbdev 模拟）都要改 kario-bsp 的内核配置。这两个变量以后该放进 kario-bsp 的机型配置（`oneplus-fajita.conf`）。测试：`yocto/initramfs-firmware-test.py`（菜谱的函数在编出来的包数据上跑）。开机时在 initramfs 里加载上：报告 009 上 ✓（2026-11-28，5.6 秒加载上 `a630_sqe.fw`、`a630_gmu.bin`，没有 `-2`）。2026-12-19 起默认的镜像 initramfs 里只有 `a630_sqe.fw`、`a630_gmu.bin`（linux-firmware 的，可以再分发）：zap 是手机 `vendor` 分区里 OxygenOS 的那份，initramfs 在 `switch_root` 以前链到内核先找的目录（[39](39-oneplus-6t.md) §10.1），启动镜像里不再有 `CLOSED` 的东西。msm 绑定时要是还没链好，那一次加载 zap 失败（`Direct firmware load for qcom/sdm845/OnePlus/enchilada/a630_zap.mbn failed with error -2`、`gpu hw init failed: -2`），GPU 到下一次有人打开 card 时再起来（msm 每次打开时 GPU 还没起来就再试），和 009 以前 `a630_sqe.fw` 不在 initramfs 时一样；**未上真机**（[45](45-6t-checklist.md) §14.135）。`yocto/kas/fajita-closedfw.yml` 的开发镜像照旧把 zap 放进 initramfs。2026-12-19 起默认的镜像 initramfs 里只有 `a630_sqe.fw`、`a630_gmu.bin`（linux-firmware 的，可以再分发）：zap 是手机 `vendor` 分区里 OxygenOS 的那份，initramfs 在 `switch_root` 以前链到内核先找的目录（[39](39-oneplus-6t.md) §10.1），启动镜像里不再有 `CLOSED` 的东西。msm 绑定时要是还没链好，那一次加载 zap 失败（`Direct firmware load for qcom/sdm845/OnePlus/enchilada/a630_zap.mbn failed with error -2`、`gpu hw init failed: -2`），GPU 到下一次有人打开 card 时再起来（msm 每次打开时 GPU 还没起来就再试），和 009 以前 `a630_sqe.fw` 不在 initramfs 时一样；**未上真机**（[45](45-6t-checklist.md) §14.135）。`yocto/kas/fajita-closedfw.yml` 的开发镜像照旧把 zap 放进 initramfs。
- SM6115 / SM4250 的板子（`kario-qcom`，Adreno 610）和 qemuarm64 用同一个 tune：只在那个机型的配置里加 freedreno，会出现同一架构的两个不同 Mesa 包，所以那里要按机型构建 Mesa（`PACKAGE_ARCH`）；**未做**。

## 6. 在手机上

一加 6T 上 2026-11-28 起 GPU 路径用上了（报告 009）：freedreno 加载了，在 card 的 fd 上起了 EGL/GBM，带 freedreno 的沙箱里起来了，GPU 测试镜像开机就在 GPU 上合成，两条 GPU 路都跑了门槛的计量；帧时间都比 CPU 路径慢（§10 末尾），默认仍是 CPU。还要确认的（按面板刷新率翻页、用录下的帧跑 `phone-paint --bench`、功耗、2026-11-29 改过的上屏那一段，§4.4）和命令见 [39](39-oneplus-6t.md) §8.1、[47](47-6t-checklist-part1.md) §14.3.1，都**未上真机**。测试镜像用 §3 的构建开关构建时，开机就走 GPU 路径，不用 drop-in 设 `PHONE_PAINT_GPU=1`。某个机型要不要默认用 GPU 路径，按那些数字定（帧时间和功耗，对比 CPU 路径的脏矩形，[37](37-motion.md) §0），定了就写进它的板子文件的 `paint_gpu`（§3）；按报告 009 的数定的、6T 改成 GPU 的条件和确认的测量见 §11、[45](45-6t-checklist.md) §14.55。

## 7. QEMU

### 7.1 怎么跑

```sh
make yocto-gui-gpu WORK=$HOME/yocto/gui-work      # 依次开机四次，约五个小时
make yocto-gui GUI_ENV='PHONE_PAINT_GPU=soft PHONE_SCREEN_OFF=3600 PHONE_PAINT_STUCK=300' GUI_WAIT=10   # 只跑 GPU 那次
make yocto-gui-gpu WORK=$HOME/yocto/gui-work GUI_GPU_RUNS=gpu-split   # CPU 那次（参照）加分开渲染那次
make yocto-gui-gpu WORK=$HOME/yocto/gui-work GUI_GPU_RUNS='gpu gpu-surface'   # 自己的缓冲和 GBM surface 各一次（§4.8、§7.6）
make yocto-gui-gpu WORK=$HOME/yocto/gui-work GUI_GPU_RUNS=gpu GUI_PARTS='push touch'   # 两次开机都只跑推入一页和触摸：从两边拖着返回在 GPU 上也跟手（§7.7）
make yocto-gui-gpu WORK=$HOME/yocto/gui-work GUI_GPU_RUNS=gpu-surface GUI_PARTS='push touch'   # 同样的，经 GBM surface（§7.7）
```

`yocto/qemu-gui-gpu.sh` 用 `phone.gui=1` 把镜像开机四次，每次按同样的键（`yocto/qemu-gui-drive.py`，[13](13-prototype.md) §5.1）：用 CPU 画（`gui-shots-cpu`）、经 softpipe 在 GPU 上合成（`PHONE_PAINT_GPU=soft`，`gui-shots-gpu`）、同样合成但在显示的那个 DRM 文件以外渲染（`PHONE_PAINT_GPU_RENDER=/dev/dri/card0`：card 的第二个文件，缓冲经 PRIME 交给显示的文件翻页，§4.1、§7.4；`gui-shots-gpu-split`）、GPU 在第 8 帧故意失败（`PHONE_PAINT_GPU_FAIL=8`，`gui-shots-gpu-fail`）；这些变量经内核命令行上的 `systemd.setenv=` 传给渲染器（`GUI_ENV`）。然后 `yocto/gui-compare.py` 拿每次 GPU 开机的截屏和 CPU 那次比：某个通道差超过 2 级（gpu.rs 的 `LEVELS`）的像素才算；状态栏那几行（时钟）、屏幕上跟着这次运行的时间走的东西周围的框里（待机的时间和日期、通话的时长、相机合成画面上的文字、聊天演示消息的时间：`--volatile 名字:X0,Y0-X1,Y1`）、框外文字光标大小的框（闪烁）和扫描线那张（按时钟跑）里的差别只报告、不算失败。GPU 那两次还要在 `ready` 的 features 里有 `gpu`（`PHONE-GUI-GPU`）、要求过也完成过翻页（`PHONE-GUI-FLIPS`，取自每行 `PHONE_PAINT_STEPS` 的 `flips`）、至少合成过一步转场、没有回退；分开渲染那次的 `gpu:` 一行还要说在那个节点上渲染、经 PRIME 上屏；故意失败那次必须回退。每次 GPU 开机的 `gpu:` 一行都要说画进自己的缓冲（`own buffers yes`，§4.8；`PHONE-GUI-GPU: drawing into buffers of its own`），中途也不换到 GBM surface（`through a GBM surface from now on`）；设了 `PHONE_PAINT_GPU_POOL=0` 的那次则要说经 GBM surface（`own buffers no (PHONE_PAINT_GPU_POOL=0)`）。每次开机的触摸那一段（经 QMP 的手指，[10](10-keyboard-interaction-model.md) §2.1）打开短信，从左边缘划回主菜单，再打开短信，从右边缘往左划到一半停住（截屏 `28-touch-right-edge-held`）再松手：两次都要是渲染器跟着手指拖的、Shell 只返回一次，从 Shell 的日志看（gui-console 把 `/run/phone/shell.log` 转到控制台上：`touch: the renderer follows the finger: back drag N on <页面>`，接着 `touch: back drag N went through on <页面>: esc`）；Shell 自己认出的划（`touch: swipe …: Back`，渲染器没接这一拖）记 `PHONE-GUI-TOUCH: … NOT followed`、让运行失败，拖回原处、没说、过去了不止一次也失败；停住的那张里这一页要跟着手指挪了（和打开短信那张比，变了的行里一半以上是这一页平移过去的），还报出露出来的下一页压暗到几成。CPU 和 GPU 每次开机都跑这一段，停住的那张也和别的截屏一样和 CPU 的比（GPU 拖的每一步和 CPU 的逐字节相同，[37](37-motion.md) §5 第 12 条）；在主菜单上往上拖的那张（`22-touch-drag`）只比列表以外的地方：甩出去的列表停在哪跟着客户机的时钟看到的手指速度走，忙的模拟器会把它挤在一起（同一次运行里 49 到 56 行）。

TCG 下的 softpipe 一帧约半分钟，而渲染器只画它画的时候到的那些帧里的最后一帧（37 §5 第 9 条）：隔一秒半按的键合成了几帧，翻页后面跟着按键时它的转场也被合掉。所以 `GUI_WAIT` 大于 1 时驱动脚本每个画面都轮询截屏，等到状态栏以下的画面在渲染器的四帧时间里没变过、或者只在两张之间闪（文字光标）（帧的时间看控制台上它的 `PHONE_PAINT_STEPS` 行）；自己会变或者跟着运行时间走的框（时钟、相机的文字）不算，和比对不算的是同一些框，比对从驱动脚本的 `PHONE-GUI-VOLATILE` 行拿；整屏都在变的扫描线等十帧。`PHONE_SCREEN_OFF=3600` 让屏幕在两次按键之间一直亮着（否则 Shell 的超时会让它变暗，下一个键只把它点亮）。`PHONE_PAINT_STUCK=300` 让 Shell 的渲染器看门狗等回答等到五分钟（[23](23-renderer-protocol.md) §1）：它平常的 20 秒会在 softpipe 的第一帧就结束渲染器，Shell 从此在 CPU 上画（2026-12-11 的一次运行就是这样：`renderer: has not answered for 25s`，接着 `the renderer died on the GPU path (signal: killed); the renderers from now on draw on the CPU`，后面的画面全是 CPU 画的；2026-12-12 给 50 秒也不够，第一帧超过 55 秒）；这样的回退驱动脚本也当成没在 GPU 上（`PHONE-GUI-GPU: gave up`），以前只认渲染器自己说的回退。

每次开机的时钟都从同一个时刻开始（`PHONE_GUI_RTC`，QEMU 的 `-rtc base=`；默认是脚本开始那天 UTC 的 04:00，SKU 所在地区（中国）的中午）：镜像不同步时钟，客户机的时间就是开机时主机的时间，而一次完整运行五个多小时，前后几次开机可能隔着午夜，跟着日期走的画面（日历的「今天」，焦点从那里开始滑）就不一样了（§7.5）。最后核对每次开机时内核从 RTC 拿到的日期都一样（`PHONE-GUI-CLOCK`）。`GUI_GPU_RUNS=` 只跑 `gpu`、`gpu-split`、`gpu-fail` 里的几次，CPU 那次总跑（是参照）；`gpu-surface` 只在点名时跑：和 `gpu` 一样合成，但设 `PHONE_PAINT_GPU_POOL=0`、经 GBM surface（`gui-shots-gpu-surface`），拿来和自己的缓冲对比（§7.6）。`GUI_PARTS=` 让每次开机只跑驱动脚本的几段：`keys`（按键走过的那些画面和动画）、`push`（推入一页时连着截屏）、`input`（鼠标和插拔的键盘）、`touch`、`power`（电源键），默认全跑；GPU 那几次要合成过一步转场，只在跑了 `keys` 时要求：softpipe 只画它画的时候到的那些帧里的最后一帧，单独推入一页的滑动被合掉了（2026-12-12 只跑 `push touch` 时 0 步），这时只报步数。

### 7.2 结果（2026-11-21）

在开源 QEMU 镜像上跑 `make yocto-gui-gpu WORK=$HOME/yocto/gui-work`（qemuarm64：TCG、Cortex-A57、4 个 CPU、2 GB、`virtio-gpu-pci` 480×640），同时构建机上还有别的任务的 QEMU 在跑：通过，用了 2 小时 47 分。这些时间是模拟器里软件光栅器的，**不是手机 GPU 的**：说明这条路走得通，说明不了它多快。

| | CPU | GPU（softpipe） | GPU 在第 8 帧失败 |
|---|---|---|---|
| 谁在画 | CPU | `gpu: composing with softpipe`（Mesa 的加载器找不到 `virtio_gpu` 驱动，用 kms_swrast），`ready` 的 features 有 `… sandboxed landlock seccomp gpu` | 到第 8 帧都一样，开机后 384 秒：`failing on purpose at frame 8 (PHONE_PAINT_GPU_FAIL); drawing on the CPU from now on` |
| 要求的、完成的翻页 | 1162、1161 | 242、241 | 1216、1215 |
| 转场的步 | 488（p50 1.5 ms） | 7（p50 20.2 s，p95 21.0 s） | 491（p50 1.5 ms） |
| 交出一帧（合成并上屏） | p50 6.8 ms，p95 11.0 ms | p50 31.0 s，p95 32.1 s | p50 7.0 ms，p95 11.6 ms |
| CPU 画各层 | p50 4.8 ms | p50 5.9 ms | p50 5.2 ms |
| 推入页面的滑动（截 30 张） | 1.3 秒里 6 张不同的 | 224 秒里 6 张 | 10.7 秒里 3 张 |
| 鼠标点击和滚轮、键盘插拔 | ✓ | ✓ | ✓ |
| 截屏和 CPU 那次比 | — | 17 张都对上：10 张一样，5 张在各自的易变框里，1 张是光标加它的框，扫描线 | 17 张都对上：10 张一样，6 张在各自的框里，扫描线 |
| 用时 | 5 分半 | 2 小时 23 分 | 17 分半 |

它前面那次完整运行（同一天，数字差不多：GPU 那次 248 次翻页、9 步转场）在一张上没过，两次比对都是 `16-chat-candidates`：聊天的演示消息带的是应用启动时间减二十分钟，每次开机都不一样。现在驱动脚本给它划了一个框，比对先去掉画面的框再找光标（`yocto/gui-compare-test.py`）。再之前那几次跑出来的是驱动脚本自己的毛病（一个名字被遮住、从内核时间戳里读 ready 行的 features、半分钟一帧还没出来就截屏、画面还没追上按键就截屏）；有一次故意失败的开机是被外面杀掉的（主机上所有 QEMU 同时没了），不是检查本身。

### 7.3 virtio-gpu-gl（virgl）

**没跑。** QEMU 的 `virtio-gpu-gl-pci` 经 virglrenderer 把客户机的 GL 交给主机的 GPU；镜像就要 Mesa 的 virgl 驱动（`PACKAGECONFIG:append:pn-mesa = " virtio"`）和 runqemu 的 `egl-headless`（或者带 SDL、GTK 的 `gl`）。这次构建的 qemu-system-native 已经带 virglrenderer 和 epoxy，不用多构建；失败在主机上：这台构建机没有 DRM render node（唯一的显示芯片是服务器的 mgag200，card0，没有 render node），构建容器里没有 `/dev/dri`，`egl-headless` 要 render node（runqemu 会检查），`gl` 要显示器。在有 GPU 的机器上，一个覆盖层写这两行，再加 `QB_GRAPHICS:forcevariable = "-device virtio-gpu-gl-pci,xres=480,yres=640"` 和 runqemu 的 `egl-headless`，就能让 phone-paint 在主机的 GPU 上跑（`PHONE_PAINT_GPU=1`：除非主机的 GL 是软件的，virgl 不算软件光栅器）；它同样说明不了手机的 GPU。2026-12-21 起网页视图在这台机器上跑了 virgl（上面 §4.9；`make yocto-web-test` 的 `gpu-dmabuf`，[40](40-testing.md) §15.1）：那里 QEMU 的 `egl-headless` 给的是 `rendernode=/dev/null`，用构建自己的原生 Mesa 的软件光栅器画，自己的 `qemuboot.conf` 绕开 runqemu 的检查和显示；phone-paint 在上面加 `PHONE_PAINT_GPU=1` 还是没跑。

### 7.4 QEMU 上的 render node

virtio-gpu 在 6.18 的内核里总有 render node：`virtgpu_drv.c` 的 `driver_features` 无条件带 `DRIVER_RENDER`，2D 的设备（`-virgl`）也一样，所以镜像里有 `card0` 和 `renderD128`，都是 `virtio_gpu`。但在 render node 上 Mesa 什么都画不了，2026-11-23 在镜像里试过（`make yocto-gui GUI_ENV='PHONE_PAINT_GPU=soft PHONE_PAINT_GPU_RENDER=/dev/dri/renderD128 PHONE_SCREEN_OFF=3600'`）：phone-paint 在沙箱之前打开了 `renderD128`，Mesa 退到 kms_swrast，控制台上两行 `KMS: DRM_IOCTL_MODE_CREATE_DUMB failed: Permission denied`，然后 `phone-paint: gpu: EGL: EGL failed to allocate resources for the requested operation.; drawing on the CPU`，之后照常由 CPU 画、翻页。原因：

- Mesa 给 `virtio_gpu` 的驱动是 virgl，要 QEMU 的 3D 设备（`virtio-gpu-gl`，主机上要 virglrenderer 和 render node，§7.3），镜像里也没有这个驱动；
- 找不到驱动时 GBM 退到 kms_swrast，它用 dumb buffer 分配和映射缓冲（`DRM_IOCTL_MODE_CREATE_DUMB`、`MAP_DUMB`），而内核不让 render node 用这两个（`drm_ioctl.c` 里它们没有 `DRM_RENDER_ALLOW`，render node 上返回 EACCES）；再退的纯 swrast 也在设备上分配 dumb buffer；
- softpipe 不能导入 dmabuf，所以反过来（在 card 上分配、导入 render node 上的 EGL）也不行；llvmpipe 能（经 udmabuf），但只有带网页视图的镜像里有它（§5）。

所以测试模式在 QEMU 上用 card 的第二个文件（`PHONE_PAINT_GPU_RENDER=/dev/dri/card0`）当「另一个设备」：两个文件的 GEM 句柄互不相通，缓冲只能导出成 dmabuf、经 PRIME 导进显示的那个文件才能建帧缓冲、翻页，和真的两个设备走同一段代码（导出、导入、建帧缓冲、在显示的文件上翻页、读它的事件，缓冲的来回）。不同的地方：内核那边是同一个驱动，导入时认出是自己导出的、拿回同一个对象（`virtgpu_gem_prime_import`），不经过两个驱动之间的 dma-buf 映射、也没有连续内存和分块格式的问题（§4.1 末尾）。要在 QEMU 上真的用 render node，就要 virgl（§7.3）。

### 7.5 结果（2026-11-23、24：分开渲染）

这一批的镜像跑了 `make yocto-gui-gpu WORK=$HOME/yocto/gui-work`，四次开机共 5 小时 33 分（CPU 5 分半，GPU 2 小时 29 分，分开渲染 2 小时 40 分，故意失败 17 分），构建机上同时还有别的任务的 QEMU。三次 GPU 开机都做到了要求的（下表），比对却没过：分开渲染和故意失败两次的 `12-calendar-glide` 各有 5649 个像素和 CPU 那次不同。原因不在 GPU 路径：CPU 那次 22:52 开机，那两次在午夜以后，日历的「今天」从 23 号变成了 24 号，焦点从今天出发滑，停在 26 号而不是 25 号；故意失败那次走到这个画面时早已退回 CPU 画，差得一模一样。镜像不同步时钟，客户机的时间就是每次开机时主机的时间。改法：每次开机的时钟从同一个时刻开始，脚本核对日期一样（§7.1，`PHONE_GUI_RTC`、`PHONE-GUI-CLOCK`），不是把日历划成易变的框。改了以后重跑了要重跑的两组：CPU 加故意失败（17 张都对上，日历一样），CPU 加分开渲染（17 张都对上，日历一样；分开渲染那次 251 次翻页、完成 250，9 步转场，交出一帧 p50 31.5 s，用了 2 小时 31 分）。GPU 那次的比对本来就过了（它和 CPU 那次都在午夜以前）。

| | GPU（softpipe） | 分开渲染（softpipe，card 的第二个文件） | GPU 在第 8 帧失败 |
|---|---|---|---|
| 谁在画 | `gpu: composing with softpipe` | `gpu: composing with softpipe on /dev/dri/card0 (virtio_gpu), shown on /dev/dri/card0 (virtio_gpu) through PRIME` | 到第 8 帧都一样，开机后 375 秒：`failing on purpose at frame 8 …; drawing on the CPU from now on` |
| 要求的、完成的翻页 | 244、243 | 247、246 | 1236、1235 |
| 转场的步 | 7（p50 20.9 s） | 6（p50 21.4 s） | 489（p50 1.5 ms） |
| 交出一帧（合成并上屏） | p50 31.6 s，p95 37.8 s | p50 32.2 s，p95 52.5 s | p50 6.5 ms，p95 11.6 ms |
| 推入页面的滑动（截 30 张） | 224.9 秒里 6 张不同的 | 106.7 秒里 4 张 | 10.7 秒里 3 张 |
| 鼠标点击和滚轮、键盘插拔 | ✓ | ✓ | ✓ |
| 截屏和 CPU 那次比 | 17 张都对上 | 16 张（日历，见上）；时钟固定以后 17 张都对上 | 16 张（日历）；时钟固定以后 17 张都对上 |

CPU 那次 1156 次翻页、完成 1155。四次开机都没有翻页被拒（日志里没有 `page flip` 的行）。分开渲染那次每帧多一次导出、导入（只在缓冲第一次出来时）和一次 `glFinish`，在 softpipe 上看不出差别；这说明不了两个真的设备之间怎么样（§7.4 末尾）。

### 7.6 结果（2026-12-12：自己的缓冲）

在镜像 20261211223313 上跑 `make yocto-gui-gpu WORK=$HOME/yocto/gui-work GUI_GPU_RUNS=gpu`（qemuarm64 和 §7.2 一样，Mesa 26.0.5：virtio-gpu 上的 kms_swrast，后面是 softpipe），构建机上同时有别的任务的构建和 QEMU。kms_swrast 收自己的缓冲（§4.8）：GPU 那次的一行是 `gpu: composing with softpipe; own buffers yes, buffer age yes, fences yes, native fence fds no, dmabuf import yes, external textures yes`，没有 `buffers of our own:` 那一行（启动时没退，中途也没退），没有翻页被拒，一直在 GPU 上合成到最后。所以 surface 的标志（扫描输出、渲染）的 `gbm_bo_create`、每块的 EGLImage（`EGL_NATIVE_PIXMAP_KHR`）和每块的 `ADDFB` 在这个驱动上都行；`gbm.rs` 什么都不用改。电源键让面板灭、亮了一次：三块里的两块放掉又建回来（`Gpu::release`、`own`），之后的帧从它们翻页。

| | CPU | GPU（softpipe，自己的缓冲） |
|---|---|---|
| 要求的、完成的翻页 | 1584、1583 | 759、758 |
| 转场的步 | 581（p50 0.7 ms） | 0（见下） |
| 交出一帧（合成并上屏） | p50 1.7 ms，p95 3.6 ms | p50 1.0 s，p95 21.0 s（整屏约 15 s，最慢 22.4 s） |
| 推入页面的滑动（截 30 张） | 1.3 秒里 4 张不同的 | 53.5 秒里 3 张 |
| 鼠标点击和滚轮、键盘插拔 | ✓ | ✓ |
| 截屏和 CPU 那次比 | — | 29 张里 20 张：按键的 14 张和鼠标的 3 张（11 张一样，5 张在各自的易变框里，扫描线），`19-power-key`、`21-touch-soft-ok`、`24-touch-soft-ok`；电源和触摸两段有 9 张不同（见下） |
| 用时 | 6 分 | 1 小时 15 分 |

不同的不是合成出来的画面（每张没过的截屏都在 CPU 那次的截屏里找过）：

- `20-touch-before`、`23-touch-title-back`，还有 `19-power-x1`、`19-power-x10` 的一部分：两次都是待机画面，时钟不一样：GPU 那次按客户机的时间晚一个小时才走到这里，而触摸和电源两段的截屏没有易变框（按键那段的待机画面有）。
- `19-power-*`：按五下以后 CPU 那次面板灭了，GPU 那次还亮着（`PHONE-GUI-POWER: … screen off, panel on (want off): … WRONG`）：Shell 等渲染器回话 2 秒（`panel: the renderer has not answered in 2s`），渲染器正在画一帧 15–20 秒的，驱动脚本在它回话以前就看了；`19-power-after` 上电源菜单还在。
- `26-touch-edge-back`：CPU 那次返回到了主菜单，GPU 那次还停在点图块打开的那页（它的截屏和 CPU 那次的 `25-touch-tile` 只差 1643 字节）；`22-touch-drag`：列表移动的距离不一样。手指由渲染器自己跟（[37](37-motion.md)）；一帧 20 秒时，400 ms 的整个手势在这一帧画完以后一下子到它手里。
- `25-touch-tile`：打开的那页上面几行里 635 个像素（跟着时间走的东西）。
- `PHONE-GUI-GPU: 0 transition steps composed`，驱动脚本因此算失败：GPU 路径在转场的第一步以前先合成新的画面（§4.6），转场的时间从这一帧算起；softpipe 上这要好几秒，所以每个转场（150–300 ms）在第一步以前就结束了，直接显示这一帧。11 月（§7.2，§4.6 以前）画了 7 步。

Shell 的渲染器看门狗（`paintStuck`，20 s，`shell/paintwatch.go`）会结束 softpipe 的渲染器。第一次（任务里那份树的副本设成 50 s）在相机取景时结束了它：`renderer: has not answered for 55s; ending it (threads: renderer R 0, …)`，渲染器的线程在跑，不是在等；之后渲染器都用 CPU 画，崩溃报告的横幅让 6 张截屏不一样。那里它一帧约 15 秒，而问话在两帧之间就回答（`Inbox::frames` 碰到它就停），为什么等了不止两帧还不知道。上面那次只在任务里那份副本（镜像里的 phone-shell）设成 600 s，树里没改；softpipe 的开机要比 50 s 长。wt-backdragqemu（2026-12-12 进树）以后改由 `yocto/qemu-gui-gpu.sh` 给每次开机（`gpu-surface` 那次也算）`PHONE_PAINT_STUCK=300`，驱动脚本也把 Shell 的回退算作放弃了 GPU（§7.1）。

驱动脚本读 ready 行的 features 时用了一个被遮住的名字，每次 GPU 开机一开始就崩（`UnboundLocalError`）；改了，同时加上检查 `gpu:` 那一行说画进哪种缓冲（§7.1；`yocto/qemu-gui-drive-test.py`）。

经 GBM surface 的对照（`GUI_GPU_RUNS=gpu-surface`，`PHONE_PAINT_GPU_POOL=0`，同一天、同一棵树的镜像 20261212000950，任务里的副本同样设成 600 s）：`gpu: composing with softpipe; own buffers no (PHONE_PAINT_GPU_POOL=0), buffer age yes, …`、`PHONE-GUI-GPU: through a GBM surface (PHONE_PAINT_GPU_POOL=0)`，一直在 GPU 上合成到最后；翻页 810 次，完成 809 次；交出一帧 p50 2.8 s，p95 22.1 s（最慢 25.9 s）；转场的步同样是 0；推入页面的滑动 52.8 秒里 3 张；电源那段全对（按五下以后面板灭了）；1 小时 15 分。和它自己那次 CPU（翻页 1492 次，转场 554 步）比，29 张里 16 张。和自己的缓冲那次比，10 张逐像素相同（`02-menu`、`03-dialer`、`04-options`、`06-sms`、鼠标的 2 张、`19-power-key`、`21-touch-soft-ok`、`22-touch-drag`、`24-touch-soft-ok`）；其余的差在时钟和易变框，或者两次里一次已经走到某个画面、另一次还没有：

- `11-menu-glide` 到 `15-options-rise`：按键还没生效完就截了（每张都是同一串按键前面的某个画面：待机、焦点在别处的主菜单）。`settle` 在画面 `4 × 帧 + 10` 秒没变时就算稳了，帧取最近五段里最长的一帧；几帧小的以后，这比 softpipe 上合成一整屏（最长 26 秒）还短。
- `02-menu`：CPU 那次的是待机画面（它的 `ret` 还没显示出来）；GBM surface 那次的是主菜单，和自己的缓冲那次的一样。
- `19-power-x5` 和 `26-touch-edge-back` 这次和 CPU 那次一样，`19-power-after` 除了时钟也是同一个画面（待机），所以自己的缓冲那次在这几张上的不同是时间造成的；`22-touch-drag` 两次 GPU 一样，都和 CPU 的不同。

所以 0 步转场和没过的截屏来自 softpipe 的慢帧和驱动脚本，不是自己的缓冲；两次 GPU 走到同一个画面的地方，两种缓冲画出来的像素一样。

### 7.7 结果（2026-12-12：从两边拖着返回）

镜像跑了 `make yocto-gui-gpu GUI_GPU_RUNS=gpu GUI_PARTS='push touch'`（CPU 那次加 GPU 那次，都只跑推入一页和触摸），构建机上同时还有别的任务的 QEMU。同一个任务里先用现在的渲染器构建、跑一遍，再用旧的渲染器（wt-backdragfollow 修之前：`paint/src/drag.rs` 的 `pages_move()` 放回 `self.gpu.is_none() &&`，GPU 路径上页面不跟着挪，手指交给 Shell）构建、跑一遍，两次构建只差这一个条件；现在的通过，旧的失败。两次的 GPU 开机都整次在 GPU 上画（`gpu: composing with softpipe`，没有 `has not answered for`，没有回退），两次运行各用了二十多分钟（GPU 那次交出一帧 p50 2.8 到 4.1 秒，§7.2 的完整运行是 31 秒）。

| | CPU（两种渲染器一样） | GPU，现在的渲染器 | GPU，旧的渲染器 |
|---|---|---|---|
| 从左边缘划的返回（`26-touch-edge-back`） | 渲染器跟着拖（`back drag 2 on com.phone.messages/list`），Shell 返回一次（`esc`） | 同左 | `NOT followed`：Shell 自己认出的划（`touch: swipe +95 × +3 px in 436 ms from the body: Back`） |
| 从右边缘划的返回（`29-touch-right-edge-back`） | `back drag 3`，返回一次 | 同左 | `NOT followed`（`touch: swipe -119 × +3 px in 70907 ms from the body: Back`） |
| 拖到一半停住（`28-touch-right-edge-held`） | 这一页跟着手指挪了 237 像素（变了的 142 行全是平移过去的），下面那页的亮度是松手以后的 78%（压暗） | 同左 | 画面没变（`did NOT change it`，`the page did NOT move with the finger`） |
| 截屏和 CPU 那次比 | — | 10 张都对上（`22-touch-drag` 只差在列表的框里，`20-touch-before`、`23-touch-title-back` 只差在待机时间的框里） | 9 张，`28-touch-right-edge-held` 有 79939 个像素不同 |
| 要求的、完成的翻页 | 247、246 | 71、70 | 58、57 |
| 结果 | 通过 | 通过 | 失败 |

同一天早些时候现在的渲染器在 GPU 上跑过一次（主机忙，GPU 那次约一小时，88 次翻页、完成 87）：拖动的三项和上表一样，最后没过的两项不是拖动的：只跑 `push touch` 时合成了 0 步转场，`22-touch-drag` 里甩出去的列表停在别处（100594 个像素不同）；驱动脚本改了这两项（§7.1 讲 `22-touch-drag` 和 `GUI_PARTS` 的两句）以后才是上表这次。再以前的两次 GPU 开机都没在 GPU 上画完：Shell 的渲染器看门狗（20 秒，后来试的 50 秒也一样）在 softpipe 的第一帧就结束了渲染器，之后 Shell 让渲染器全在 CPU 上画，第一次驱动脚本没看出来（§7.1 的 `PHONE_PAINT_STUCK` 和 `gave up`）。

2026-12-12 又在有了自己的缓冲（§4.8、§7.6）、电源键也按节奏按的树上跑了一遍：用这棵树构建镜像，跑 `make yocto-gui-gpu GUI_GPU_RUNS=gpu GUI_PARTS='push touch'`，再换 `GUI_GPU_RUNS=gpu-surface` 跑一次，每次占着测试锁 25–26 分钟（每次先有它自己的 CPU 那次）。每次开机都通过。两次 CPU、画进自己缓冲的 GPU（`PHONE-GUI-GPU: drawing into buffers of its own`）和经 GBM surface 的 GPU（`through a GBM surface (PHONE_PAINT_GPU_POOL=0)`）这四次开机里，从左边缘划的返回是 `com.phone.messages/list` 上的 `back drag 2`，从右边缘的是 `back drag 3`，都只过去一次（`esc`），拖到一半停住时这一页跟着手指挪了 237 像素（变了的 142 行全是平移过去的），下面那页的亮度是 78%（压暗）；每次 GPU 开机的截屏和它那次 CPU 的比都是 10 张都对上（`22-touch-drag` 只差在列表的框里，`20-touch-before`、`23-touch-title-back` 只差在待机时间的框里）。每次开机 Shell 都说 `renderer: its watchdog waits up to 5m0s for an answer, 50s for a write (PHONE_PAINT_STUCK=300)`，一个渲染器也没结束：没有 `has not answered`，没有回退，没有 `gave up`。两次 GPU 开机翻页 71 次（完成 70）和 69 次（完成 68），交出一帧 p50 2.9 秒和 4.4 秒、p95 17.0 秒和 16.3 秒，合成了 0 步转场，没跑 `keys` 时不要求。

## 8. 风险与未决

- Mesa 和 freedreno 在 6T 主线内核上怎么样：试了才知道（[39](39-oneplus-6t.md) §8.1）。
- 功耗：唤醒 GPU、合成的内存流量，可能比 CPU 只画脏矩形更费电；什么都没变时不合成，变了的帧从 2026-11-29 起两遍都只画变了的地方（§4.4；驱动没有 `EGL_EXT_buffer_age` 时上屏照旧整屏），转场的步一遍画进面板的缓冲（§4.6）；GPU 和 CPU 路径在手机上谁省电**未上真机**。
- 显示和 GPU 是两个设备（kmsro）：在 GPU 的 render node 上渲染（§4.1），只在 QEMU 上用一个设备的两个文件验证过；显示控制器要连续内存的板子还要反过来分配，**未实现**。
- 设置 › 辅助功能的外观：滤镜在 GPU 上，放大镜的画面还是 CPU 按放大的比例重画（§4.2），开着放大镜时 CPU 的活和 CPU 路径一样多。
- 翻页被拒：6T 上 EINVAL 的原因没查出来，第一次被拒时的日志该说清楚（§4.3）。
- 视频帧当 dmabuf 纹理：mediad 经 udmabuf 导出、Shell 转交、phone-paint 导入成 EGLImage（§4.7.1，[23](23-renderer-protocol.md) §4.3，2026-12-12），GitHub runner 的 llvmpipe 上验证，6T 上 msm 能不能导入 udmabuf、每帧省多少 CPU **未上真机**（[45](45-6t-checklist.md) §14.50）；硬件解码器、相机的 dmabuf **未实现**（[23](23-renderer-protocol.md) §9）。

## 9. L2：GPU 光栅化

> 状态：已实现，可选（设 `PHONE_PAINT_GPU=raster`；默认仍是 CPU 光栅，`PHONE_PAINT_GPU=1` 仍只是 GPU 合成）。正确性在开发机的 llvmpipe 上验证：GPU 画的每种操作和 CPU 逐字节相同。一加 6T 上 2026-11-28 跑过门槛的计量（报告 009：帧时间 p95 整屏 17.6–17.7 ms、产品屏幕 17.7–17.9 ms，比 CPU 路径慢，§10）；值不值得、功耗**未上真机**（[47](47-6t-checklist-part1.md) §14.4）。详见 [37](37-motion.md) §5 第 10 条、§2.5。

| `Op` | GPU 实现（`paint/src/raster.rs`） | 和 CPU 比 |
|------|----------|------|
| `Clear` | scissor 内 `glClear` | 逐字节相同 |
| `Rect` | 每个操作一个四边形，片元着色器按 tiny-skia 的定点覆盖率（1/256 像素）算边 | 逐字节相同 |
| `Round`、`Circle` | CPU 按 tiny-skia 的边算出每个 1/4 像素行的跨度（`paint/src/scan.rs`，每行几次整数运算），片元着色器按 4×4 超采样算覆盖率；不用 SDF：真实形状和 tiny-skia 拆成的折线差 1–4 个采样 | 逐字节相同；伸出图层、tiny-skia 会裁剪的交给 CPU |
| `Polygon` | CPU 画在透明底上，传成纹理叠上去（界面里只有充电的闪电） | 最多差 3 级 |
| `Fade` | 每行一个四边形，用 CPU 算的每行透明度 | 逐字节相同 |
| `Text` | 8 位字形图集（GLES 2 用 `LUMINANCE`，1024×1024），覆盖率就是 ab_glyph 给 CPU 的，按字体、字形、字号和笔、基线的小数部分存；第一次显示时栅格化（中日韩字也是），满了按 LRU 腾出相邻的几排架子；每个文字操作一批四边形（GLES 2 没有实例化） | 逐字节相同；比图集大的字交给 CPU |
| `Image` | CPU 缩放好的像素（`Patch`）当纹理，NEAREST，按键缓存 | 逐字节相同 |
| `Layer` | 那几行当纹理，按键缓存 | 逐字节相同 |
| `Body` | 正文的段是 FBO，按段画，合成照 L1 | 逐字节相同 |

- 混合不用 `glBlendFunc(GL_ONE, GL_ONE_MINUS_SRC_ALPHA)`：它和 tiny-skia 的 lowp 整数在半透明、抗锯齿的像素上差 1 级。片元着色器读下面的像素，照 tiny-skia 和 `canvas.rs` 的整数算：有 `GL_EXT_shader_framebuffer_fetch` 时用 GLSL ES 3.00 的 `inout`，没有时每个操作先拷一份下面的像素（`glCopyTexSubImage2D`）。
- 不开 `GL_FRAMEBUFFER_SRGB`；四边形就是像素矩形，覆盖率按像素中心用定点算，不靠插值。
- 作业：脏矩形算法不变（`Layers::raster`），要重画的每个矩形一个作业，GPU 用 scissor 画；CPU 不留图层的像素。
- 测试：每种操作随机比对（fetch 和拷贝两条路），跨度和 tiny-skia 的覆盖率逐像素比，字形图集的换出，成对的帧和动画每一步逐层比；`phone-paint --bench` 对帧文件每一步逐层比，超过容差报错，并列出每种操作的数量、GPU 画了多少、CPU 路径画它们的时间。快照和无头自测照旧走 CPU。开发机上 Mesa 23.1 的 llvmpipe 在两个上下文同时拷贝纹理时会崩，测试里的 GPU 上下文因此轮流用（渲染器本身只有一个上下文）。
- llvmpipe 上 L2 比 L1 和 CPU 路径都慢，说明不了手机（[37](37-motion.md) §2.5）。
- `scan.rs` 移植自 tiny-skia 的边的计算，保留了 tiny-skia 的 BSD-3-Clause 声明。

## 10. 上真机前的清单

> 状态：下面「做了」的都在开发机的 llvmpipe 和 QEMU 上验证过（QEMU 是软件光栅器）；6T 上跑过的只有门槛的计量：008 时 GPU 没起来，量的是 CPU；009 时两条 GPU 路都起来了（本节末尾），沙箱里起 Mesa、镜像里的驱动和 initramfs 里的固件也就在 6T 上走通了。别的项在手机的 GPU 上**未上真机**。

做了的：

| 项 | 怎么验证的 |
|------|------|
| L0、L1、L2 | llvmpipe 上逐字节或在 2 级以内比对（§2、§9）；L0、L1 在 QEMU 的显示上（§7） |
| 在沙箱里起 Mesa | QEMU 上 Landlock、seccomp、nobody（§4）；硬件驱动要的 `/dev/dri` 列表和设备的 sysfs 目录：单元测试（`kms::Reads`），6T 上报告 009 ✓ |
| 镜像里有板子 GPU 的 Mesa 驱动，GPU 固件在 initramfs 里 | 构建时的检查和它们的测试（§5）；6T 的镜像构建过，报告 009 上起来了 |
| 按板子定默认（`paint_gpu`），环境变量优先 | `tools/sku_test.py`、`shell` 的 `TestPaintGPU`、`gpu::tests`（§3） |
| 显示和 GPU 是两个设备：沙箱之前开 render node，经 PRIME 上屏，线性缓冲，`glFinish` | 选节点的单元测试；QEMU 上 card 的第二个文件（§4.1、§7.4、§7.5） |
| 带 modifier 的 GPU 缓冲用 `ADDFB2` | 单元测试（判断）；没有真的带 modifier 的缓冲试过 |
| 颜色滤镜、放大镜不让 GPU 让开 | llvmpipe 上和 CPU 路径比（§4.2） |
| 翻页被拒：再试一次、挂着的等完、第一次被拒时的诊断 | 单元测试（§4.3）；QEMU 上没有被拒过 |
| 中途出错交回 CPU | QEMU（`PHONE_PAINT_GPU_FAIL`，§7） |
| 门槛的计量：帧时间、按键和触摸到上屏（翻页完成）、冷启动，三条路各在整屏和产品屏幕上跑一套固定操作（[39](39-oneplus-6t.md) §8.1 末尾） | 用合成时间戳的单元测试（`paint/src/perf.rs`、`play.rs`，`shell/latency_test.go`）；开发机上无头跑过六次（`tools/perf/host.sh`，llvmpipe，2026-11-26：只说明能跑，数字不是手机的）；套件的 `perf` 一步有计划和假的 systemctl 的测试（`tools/phone_chroot_test.py`），2026-11-27 在 6T 上跑过两遍（GPU 没起来，都在 CPU 上），2026-11-28 又两遍（GPU 两条路都起来了，本节末尾） |
| 上屏那一段 `show` 分成画、合成、等翻页、拷贝（GPU 是交换缓冲）、翻页的 ioctl、等这次翻页六段，另有翻页一行；模拟面板按 60 Hz 的垂直消隐完成翻页（`PHONE_PAINT_HEADLESS=vblank`）；套件每次写每个输入一行（[47](47-6t-checklist-part1.md) §14.3.1） | 单元测试（`perf.rs`、`kms.rs`、`play.rs`）；开发机上 `tools/perf/host.sh --vblank`（只有 CPU）；GPU 路径上的分段**未上真机** |
| 上屏这一步（§4.4）：合成和上屏只画变了的（buffer age），显式等 GPU（`EGL_KHR_fence_sync`），每帧交出的六段（wait、gpu、swap、buffer、copy、submit），慢的交出写进日志和 `hand_over`，模拟面板上也走 GPU；转场的步直接画进面板的缓冲（§4.6） | 单元测试（`gpu.rs`：只画一部分和整帧逐字节相同，直接画进面板的步和 CPU 的步放到面板上逐字节相同；`perf.rs`、`layers.rs`）；开发机上 `tools/perf/host.sh --vblank --runs "soft-target soft-full"`（llvmpipe，§4.4）；6T 上**未上真机** |
| 自己的缓冲（§4.8）：GBM 缓冲经 EGLImage 画进去，不调 `eglSwapBuffers`，挑最后画过的那块，翻页完成了就马上放出前一块；退路是 GBM surface，启动以后也先退到它；熄屏只留屏上那块 | 单元测试（`gpu.rs`：挑哪块和年龄，模拟面板上每帧和整帧逐字节相同、画得更少，纹理的 EGLImage 做的帧缓冲，熄屏放掉两块、亮屏再建，启动以后故意失败落到模拟的 surface）；开发机上 `tools/perf/host.sh --vblank`（llvmpipe，模拟面板：只量挑缓冲这一样，§4.8）；GBM 缓冲本身这里没有单元测试建过（这台机器的 GPU 建不了）；QEMU（2026-12-12，§7.6）：kms_swrast 收它们，`own buffers yes`，一直在它们上面合成到最后，面板灭、亮过一次，按键和鼠标的画面和 CPU 那次一样（电源和触摸两段不同，是 softpipe 上驱动脚本的时机，不是画面；没有转场的步：§7.6），经 GBM surface 的那次走到同一个画面的地方像素都一样；6T 上**未上真机**（[45](45-6t-checklist.md) §14.86） |

每类芯片还要什么：

| GPU（Mesa 驱动） | 显示 | 这里还缺的 | 状态 |
|------|------|------|------|
| Adreno 6xx/5xx（freedreno）：一加 6T 的 630、SM6115/SM4250 的 610、红米 Note 4X 的 506 | msm，和 GPU 是一个设备（card 上渲染） | 镜像里的 freedreno（6T 的镜像有，2026-11-25 构建过；SM6115/SM4250 要按机型构建 Mesa，§5）；GPU 固件（`a630_sqe.fw`、`a630_gmu.bin`、zap shader：Kario 自己的 6T 镜像带，也在 initramfs 里，§5；Nura 的坏了，[47](47-6t-checklist-part1.md) §14.4）；沙箱里 Mesa 找设备（§4，008 那一轮的 GPU 测试镜像卡在这里，报告 009 上过了）；6T 上翻页的 EINVAL（§4.3） | 6T 上起来了（报告 009）；帧时间比 CPU 慢，功耗没量，610、506 **未上真机** |
| Mali Midgard/Bifrost/Valhall（Panfrost）：展锐 T610 的 G52、Rockchip、联发科、全志 H6 | 另一个设备（sprd、rockchip、mediatek、sun4i-drm） | 板子写 `gpu_render = "panfrost"` 或靠自动选；镜像要 Mesa 的 `panfrost`；显示控制器没有 IOMMU（全志）要在显示设备上分配缓冲（§4.1 末尾，**未实现**）；主线的展锐显示驱动（`sprd`，为 SC9863A 写的）支不支持 T610 **未查** | **未上真机** |
| Mali Utgard（Lima）：Mali-400、450 | 另一个设备 | 片元着色器只有 fp16 的 mediump、没有 20 位的 highp，GPU 路径起不来，用 CPU（§2：`HIGHP_BITS`） | 不支持（设计如此） |
| PowerVR（展锐 T606/T612 的 GE8322、联发科一些） | 另一个设备 | Mesa 里只有 Vulkan 驱动（`powervr`，早期），GLES 要经 Zink：phone-paint 的 EGL/GLES 2 能不能在它上面起来**未试**；厂商的闭源驱动不在考虑里 | **未上真机** |
| Vivante（etnaviv）：i.MX | 另一个设备（imx-drm、imx-lcdif） | `gpu_render = "etnaviv"`；i.MX8M 的 LCDIF 要连续内存（同 Lima 那行的分配问题）；highp 够不够**未查** | **未上真机** |
| virtio-gpu（QEMU） | 一个设备 | 只有软件光栅器（测试模式）；virgl 要有 GPU 的主机（§7.3） | QEMU ✓ |

没试过的（都要真机）：任何一块手机 GPU 上的功耗，和 6T 以外的手机 GPU 上的帧时间（6T 的见下面）；L2 在分块渲染的 GPU 上值不值得（[37](37-motion.md) §5 第 10 条）；真的两个设备之间的 PRIME（连续内存、分块格式、隐式同步，§4.1）；命令模式面板上的翻页（§4.3）；GBM 缓冲底下切刷新率（[37](37-motion.md) §5 第 8 条）；放大镜开着时 CPU 重画放大画面的耗时（和 CPU 路径一样）。在 6T 上怎么查、查完怎么把 `paint_gpu` 打开：[39](39-oneplus-6t.md) §8.1、[47](47-6t-checklist-part1.md) §14.4。

6T 上门槛的数（`$W perf` 的 `perf.txt`，[39](39-oneplus-6t.md) §8.1 末尾）：

- 2026-11-27（报告 008，`6d0f153` 的测试镜像和 GPU 测试镜像 009 各跑一遍六次）：GPU 没起来，十二次都在 CPU 上画（`drawn` 都是 `cpu`），都不过（`FAIL`）。整屏（1080×2180）帧时间 p95 27.3–33.5 ms，按键 131–149 ms，触摸 62–144 ms，最慢的冷启动 329–514 ms（多是设置）；产品屏幕（480×640）帧时间 11.9–17.7 ms，按键 95.7–100.6 ms，触摸 44.1–54.9 ms，最慢的冷启动 375–485 ms。
- 2026-11-28（报告 009，`400be56` 的测试镜像和 GPU 测试镜像各跑一遍六次）：两套镜像上 GPU 都起来了（`gl: FD630`），都不过。帧时间 p95：整屏 CPU 14.9–15.2、`compose` 17.7、`raster` 17.6–17.7 ms；产品屏幕 CPU 7.9–9.1、`compose` 17.5、`raster` 17.7–17.9 ms。按键 p95：整屏 92.0–133.8 ms，产品屏幕 72.9–125.2 ms，大头是上屏那一段 `show`（69–117 ms）。最慢的冷启动 236–311 ms。触摸没量到，每次都在 `gate.play` 第 47 行停下（脚本的问题，已改，[47](47-6t-checklist-part1.md) §14.3.1）。这个镜像早于转场中途打断（[37](37-motion.md) §3）。
- 要重量（Reasonix，[47](47-6t-checklist-part1.md) §14.3.1 的步骤；**未上真机**）：2026-11-29 以后的镜像上六次，每条路的帧时间、按键、触摸的 p95，最慢的冷启动，过没过；再加每条路按键 `show` 的六段 p95 和 `page flips:` 一行（翻页完成要多久、ioctl 最长多久）；GPU 两条路再加 `hand-overs:`、`slow hand-over at`、`gpu drew` 几行（末尾直接画进面板的步数，§4.6）和启动时的 `buffer age`、`fences` 一行（§4.4）。在这里写一行：日期、镜像和这些数。

## 11. 默认用不用 GPU：按机型定（2026-11-30）

> 状态：定了：**第一版所有机型默认仍在 CPU 上画**（一加 6T 和产品的板子都是 `paint_gpu = "off"`），GPU 路径照旧可选（§3，6T 的 `gpu` 测试镜像默认用它）。GPU 路径渲染器接不住的失败和发热由 Shell 退回 CPU（§11.3，开发机上测过，**未上真机**）。门槛的数里多了渲染器用的 CPU（`cpu_time`）和 GPU 忙了多久（`gpu_time`，Shell 替渲染器读的，2026-12-09），给几条路比功耗（§11.1）。6T 上确认的测量和把默认改成 GPU 的条件在 [45](45-6t-checklist.md) §14.55（**未上真机**）。

### 11.1 手上的数

手机上的数只有报告 009（2026-11-28，`400be56`，6T，test 镜像和 gpu 镜像各跑一遍六次，下表每格两个数就是这两遍）。报告 011 没有性能表：011-trial 只测了功能（SIM、云端、商店）、Wi-Fi 和浏览器。wt-perfshow、wt-gpuswap2、wt-gpumem2 的数都在开发机上量的（GPU 是 llvmpipe，跑在 CPU 上），说的是这些改动省了多少，不是手机上谁快；它们的改动（上屏分段、两遍只画变了的、转场的步直接画进面板、GPU 内存有上限，§4.4–§4.6）都在 009 之后，在 6T 上都**未上真机**。

6T 的整个面板（1080×2180，毫秒）：

| | CPU | `compose`（L1） | `raster`（L2） |
|------|------|------|------|
| 帧 p50 | 3.3、3.7 | 4.9、5.0 | 5.8、6.0 |
| 帧 p95 | 14.9、15.2 | 17.7、17.7 | 17.6、17.7 |
| 帧 p99 | 52.0、41.0 | 44.5、43.9 | 41.1、38.2 |
| 动效里晚了 / 丢了的帧 | 7/11、7/21 | 2/8、1/1 | 0/0、6/12 |
| 按键 p50 | 18.9、18.6 | 32.6、31.6 | 32.2、31.7 |
| 按键 p95 | 128.6、123.0 | 124.1、131.4 | 133.8、92.0 |
| 最慢的冷启动 | 295、294 | 311、290 | 272、281 |

产品的屏（480×640，画在 6T 面板正中，`PHONE_PAINT_TARGET`；毫秒）：

| | CPU | `compose` | `raster` |
|------|------|------|------|
| 帧 p50 | 2.3、2.3 | 3.5、3.7 | 5.5、5.4 |
| 帧 p95 | 7.9、9.1 | 17.5、17.5 | 17.7、17.9 |
| 帧 p99 | 14.4、15.1 | 21.4、26.9 | 31.8、32.5 |
| 动效里晚了 / 丢了的帧 | 17/26、7/8 | 3/7、0/0 | 2/2、6/11 |
| 按键 p50 | 16.0、15.4 | 25.6、21.5 | 24.1、24.1 |
| 按键 p95 | 82.4、72.9 | 97.6、112.0 | 94.8、125.2 |
| 最慢的冷启动 | 263、236 | 244、246 | 252、266 |

- **按键**：GPU 两条路的 p50 在整个面板上晚 13 ms，在产品的屏上晚 6–10 ms，差不多一帧。p95 两边都在 73–134 ms，大头都是 `show`（[47](47-6t-checklist-part1.md) §14.3.1），分不出谁好。晚的那一帧像是交换和翻页之间多等了一个面板周期（下面帧时间的 p95 卡在 17.5–17.9 ms 也像），嫌疑最大的是 §4.6 末尾说的 Mesa 交换里的节流；原因没在手机上查过，009 以后也没有改这一处的。
- **帧时间**：GPU 两条路的 p50、p95 在两种大小上都比 CPU 慢；p95 不管多大都在 17.5–17.9 ms，像一段固定的等待（交换的节流），不像 GPU 的活。只有 p99 在整个面板上 GPU 差不多或更好（38–45 对 41–52）。
- **动效**：GPU 两条路晚了、丢了的帧少得多（整个面板合起来 CPU 14/32，`compose` 3/9；产品的屏 CPU 24/34，`compose` 3/7）。这是 009 里 GPU 唯一明显好的地方。
- **内存**（开发机，6T 上**未上真机**）：CPU 路径整个渲染器的常驻内存闲着 11.8 MB（480×640）、45.6 MB（1080×2340），长时间用最高 62、138 MB（[37](37-motion.md) §2.7）。GPU 路径在 CPU 画的图层之外另拿 GPU 的内存（手机上和 CPU 是同一块）：亮着闲着的 L1 纹理 9.4、86.8 MB，再加面板的 4 块缓冲约 4.9、38.6 MB（§4.5）；它在 CPU 那边少留多少没量。产品是 2 GB 的 SKU，480×640 上多十几 MB 不是问题；6T 有 6–8 GB，也不是。内存不决定这件事。
- **功耗**：两条路在手机上都没量过：009 的 `perf.txt` 没有 CPU 时间，也没有拔线的电量。开发机上 GPU 路径的 CPU 秒是 llvmpipe 的（着色器在 CPU 上跑，§4.6），说明不了手机。能说的只有结构上的：什么都不变时渲染器不醒（[37](37-motion.md) §2.7），GPU 也没有活；变一小块（光标、焦点）时 CPU 路径画这一块、拷进哑缓冲，GPU 路径还要把 GPU 叫醒合成、上屏；整屏的转场 CPU 路径每步写几屏（1080×2340 上一屏 9.6 MB），GPU 做这个省得多。所以小屏、变得少的时候 CPU 多半更省，大屏、动得多的时候 GPU 可能更省，要量。从这一批起门槛的数里有渲染器自己用的 CPU：`paint-stats.json` 的 `cpu_time`（所有线程，Mesa 和 freedreno 在用户态的活也在内），`perf.txt` 每条路一行 `renderer CPU: 12.50 s in 50.0 s (25% of a core; ...)`（`perf::Cpu`，[23](23-renderer-protocol.md) §3.1）；GPU 自己忙了多久也在里面（2026-12-09）：内核按进程记的 `drm-engine-gpu`、`drm-cycles-gpu`（`/proc/<pid>/fdinfo`）渲染器在沙箱里读不到，Shell（它的父进程，root）在它要写数字时替它读、在 `stats` 里给它（`shell/gputime.go`），`paint-stats.json` 的 `gpu_time`，`perf.txt` 每条路一行 `renderer GPU: 3.21 s busy in 50.0 s (6% of the time; gpu 3.21 s at 412 MHz; msm)`（频率是周期数除以忙的时间；内核不记的是 `not counted by the kernel`）。CPU 的秒和 GPU 的秒不能直接加起来比电：两颗芯片每秒的功耗不一样，频率也不一样，比电看拔线的那一段（[45](45-6t-checklist.md) §14.55 第 6 步）。

### 11.2 按机型定

| 机型 | 板子 | 默认 | 为什么 |
|------|------|------|------|
| 一加 6T（整机测试机） | `oneplus-fajita`，Adreno 630，1080×2340 | CPU（`paint_gpu = "off"`，不变） | 键盘手机最要紧的是按键：GPU 路径晚一帧，帧时间 p50、p95 也慢；它只在动效的晚帧上好；功耗不知道；009 以后 GPU 路径改了很多，都没在手机上量。§11.4 的条件都满足了再改成 `compose` |
| 产品：`kario-t9-sd460-2g`、`kario-t9-sd662-2g`、`kario-qwerty-sd662-4g` | `sm4250-oneplus-billie2`、`sm6115-fxtec-pro1x`，Adreno 610 | CPU（板子没写，就是 `off`） | 屏幕都是 480×640（`dmt028`）：CPU 路径在 6T 上每帧 p50 2.3 ms、p95 7.9–9.1 ms，余量很大（这几颗的大核是 A73，比 845 的 A75 慢一些，仍远在 16.7 ms 以内，**未上真机**）；GPU 路径在同样大小上 p95 翻倍、按键晚 6–10 ms；GPU 路径在 Adreno 610 上没试过；2 GB 的 SKU 还要多出 GPU 的内存 |
| 参考机：`ref-*-qcm6490-4g` | `qcm6490-ref`、`qcm6490-flip`，Adreno 643 | CPU（板子没写） | 同上；板子还没造出来 |
| 另外几块开发用的板子（一加 6、红米 Note 4X） | `oneplus-enchilada`、`xiaomi-mido` | CPU（板子没写） | GPU 没在它们上面试过 |
| QEMU | `qemuarm64`，`gpu = false` | CPU | 只有软件光栅器（§7） |

方向：第一版在 CPU 上画，CPU 路径的脏矩形是要守住的基线（稳、省、已在 6T 上用着）。GPU 路径接着做、在 6T 的 `gpu` 镜像上量：最可能去掉晚的那一帧的自己的 GBM 缓冲（§4.8，2026-12-09）做了，还没上手机量；有了 [45](45-6t-checklist.md) §14.86 和 §14.55 的数再看 6T。产品的板子各自上真机量过以前不开 GPU。

### 11.3 退路

GPU 路径失败时谁接住、之后怎样：

| 情况 | 谁接住 | 之后 |
|------|------|------|
| GPU 起不来：没有库、片元着色器没有 highp、只有软件光栅器、EGL 或 GBM 出错 | 渲染器自己（§2 末尾，`main.rs`） | 在 CPU 上画；`gui.log` 一行 `phone-paint: gpu: ...; drawing on the CPU` |
| 用着出错：交换、翻页、建图失败 | 渲染器（`give_up`，§7 的故意失败） | 这个渲染器之后在 CPU 上画（`... drawing on the CPU from now on`） |
| 要了 GPU 路径的渲染器启动时退出、没 ready（Mesa 崩在 `eglInitialize`、seccomp 杀掉、10 s 里没有 `ready`） | Shell（`shell/watchdog.go` 的 `RendererWatch.start`，2026-11-30） | 马上再起一次，环境里带 `PHONE_PAINT_GPU=0`；这次开机以后起的渲染器都在 CPU 上画；`shell.log` 一行 `renderer: the renderer did not start on the GPU path (...); the renderers from now on draw on the CPU` |
| 在 GPU 路径上死了（`ready` 的 `features` 有 `gpu`；Mesa 崩了、GPU 出错退出） | Shell（`RendererWatch.Restart`） | 同上；照旧算一次崩溃、写崩溃报告（`renderer: the renderer died on the GPU path (<退出的原因>); ...`） |
| 热：displayd 的热限在（`caps` 里有 `thermal`，[08](08-display-adaptive-refresh.md)），或者 Shell 自己的发热档到了「热」（[28](28-battery.md) §12） | Shell（`shell/gpuguard.go` 的 `gpuHeat`） | 在 GPU 路径上的渲染器被要求退出、重起在 CPU 上（和换语言时一样，不算崩溃）；两样都没了再重起回 GPU 路径（这次开机里 GPU 没失败过时） |

- Shell 给的 `PHONE_PAINT_GPU=0` 盖过板子的 `paint_gpu`，也盖过继承来的 `PHONE_PAINT_GPU`（开发时的 drop-in、`$W perf`）：这是安全阀。「这次开机」是 Shell 这个进程活着的时候（重启 `phone-display` 也算新的一次）。每次开机都在 GPU 上崩的话，每次开机多一次渲染器重启（几百毫秒），日志和崩溃报告里看得见。
- 要了 GPU 路径是说：环境里的 `PHONE_PAINT_GPU` 是 `1`、`raster`、`soft`，没设时板子（或镜像，§3）的 `paint_gpu` 是 `compose`、`raster`（`gpuAsked`）。没要 GPU 的渲染器起不来时照旧（换备用的渲染器或报错），不多试一次。
- 热这一条看两处：displayd 读板子写的温区（`phone-displayd --thermal-zones`，默认 45 °C 起、低 3 °C 才算凉），现在没有一块板子写；Shell 自己的发热档（[28](28-battery.md) §12：它按类型认的温区，6T 的 `cpu*-thermal`、`gpu-top-thermal`、`gpu-bottom-thermal`、电量计的 `bq27411-0` 都在里面，是读 6T 内核的设备树定的），到「热」（危急也算）就退回 CPU，降到「温」再回去（2026-12-04；以前只看 displayd 的热限，6T 上这一条从不触发）。所以 6T 的 displayd 单元不写温区：同一个温区两个门槛（displayd 的 45 °C、Shell 给电池的 47 °C）只会互相打架。以前 displayd 只在选的刷新率或原因变了时才通知 Shell，6T 的面板只有 60 Hz，热限不改刷新率，Shell 就听不到；现在热限（任何一个限）变了也通知（`programs/displayd/main.go` 的 `decide`）。热的时候退回 CPU，理由是：CPU 路径是默认、在 6T 上量过更快，退出 GPU 路径以后 GPU 和它的内存流量可以停下（msm 的运行时电源管理）。要是 [45](45-6t-checklist.md) §14.55 量出来 GPU 路径反而更省电，这一条要反过来（热时留在 GPU 上），改 `gpuHeat` 一处。用重起渲染器而不是新的协议消息：协议不变、重起本来就走得通（换语言），代价是一次热来回重起两次。
- 测试（开发机，`go test ./shell -run 'GPU|Heat'`、`go test ./programs/displayd`）：`TestRendererThatDiedOnTheGPUGoesToTheCPU`（在 GPU 路径上死了，再起的在 CPU 上、一直在；照原来的代码再起的又在 GPU 上，失败）；`TestRendererThatCannotStartOnTheGPUStartsOnTheCPU`（要了 GPU 的起不来，再起一次在 CPU 上；`PHONE_PAINT_GPU=1` 要的也一样；没要 GPU 的起不来照旧报错、不关 GPU；原来的代码上 `renderer exited during start`，失败）；`TestHeatMovesTheRendererOffTheGPU`（热限来了重起到 CPU、不算崩溃，重连 displayd 时的空状态不算凉，热限走了回 GPU；原来的代码上渲染器不退出，失败）；`TestShellsHeatMovesTheRendererOffTheGPU`（2026-12-04：模拟的 `gpu-top-thermal` 到「温」不动，到「热」重起到 CPU，displayd 回 Shell 自己的 `cap:heat` 不算凉，降到「温」回 GPU；改之前的代码上渲染器不退出，失败）；`TestCapOfOneRateIsTold`（只有 60 Hz 的模拟面板上热限来、去都通知订阅的人；原来的代码上听不到，失败）。用的是脚本当渲染器（看环境里的 `PHONE_PAINT_GPU` 说自己在不在 GPU 上），真的 phone-paint 在 6T 上崩溃、发热**未上真机**。

### 11.4 改成 GPU 的条件（6T）

在同一个镜像上照 [45](45-6t-checklist.md) §14.55 跑，两遍（顺序反过来）都满足下面每一条，才把 `sku/boards/oneplus-fajita.toml` 的 `paint_gpu` 改成 `compose`（一行；`raster` 在 009 里帧 p50 比 `compose` 慢，别的差不多，先不考虑）：

1. 按键：整个面板上 `compose` 的 p50 不比 CPU 的晚 2 ms 以上，p95 不比 CPU 的高；产品的屏上也一样。
2. 帧：`compose` 整个面板的 p95 不超过 16.7 ms，晚了加丢了的帧不比 CPU 多。
3. 功耗：同一套操作 `compose` 的渲染器 CPU（`renderer CPU` 一行）比 CPU 路径少两成以上，而且拔线跑的那一段（[45](45-6t-checklist.md) §14.55 第 6 步）掉的电不比 CPU 路径多。
4. 稳：`gui.log` 里没有 `drawing on the CPU from now on`，`hand-overs:` 的 `over 50 ms` 不比 CPU 多，`shell.log` 里没有 `the renderers from now on draw on the CPU`。

满足了还要在 `gpu` 镜像上日常用几天（看 `shell.log` 的那一行和崩溃报告）再改板子；不满足的写进这一节，接着做 §11.2 末尾说的。

还没做的（**未实现**）：产品的板子上的测量（要板子）。GPU 忙了多久进门槛的数 2026-12-09 做了（§11.1），6T 上**未上真机**。自己的 GBM 缓冲做了（§4.8），**未上真机**（[45](45-6t-checklist.md) §14.86）。
