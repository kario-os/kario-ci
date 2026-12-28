# 音频服务（R23）

> 电话、闹钟、音乐、聊天示例语音都要用声音。已实现：系统服务 `phone-audiod`、音频焦点、系统提示音、音乐应用、后台播放、录音、应用自带音频流（共享内存，经 fd 传递，§3.1）、聊天示例的语音消息、视频的声音（mediad 写进同一种环形缓冲区），以及设备上的声卡和 QEMU 录音验证。无损音乐（FLAC、WAV、AIFF、ALAC、APE、WavPack，CUE 分轨）、DSD（DSF、DFF、SACD 镜像）、按曲目自己的格式送声卡（比特完美、DoP、原生 DSD）、无缝播放和回放增益见 §9：开发机上单元测试 ✓、自测 ✓，**未上真机**（没有真的 USB 解码器和 SACD 光盘镜像）。真机通话的声音路由（ALSA UCM：听筒、免提、静音，一加 6T）见 §10：单元测试 ✓；6T 上听筒有声，开机后的第一通也有（报告 008、009），免提的修复和静音**未上真机**。单声道、左右声道平衡和屏幕阅读器用的语音服务（英文、西班牙文用 SVOX Pico 的声音，**未上真机**；中文没有语音）见 §11。几个输出同时接着（3.5 毫米耳机、USB-C 解码器「小尾巴」、蓝牙）时谁放媒体、谁放通话和铃声、插拔时怎么办、每个输出自己的音量和输出选择见 §12：单元测试 ✓、开发机自测 ✓，**未上真机**。蓝牙耳机放音乐、媒体和手机的提示音（A2DP，bluez-alsa 的 bluealsa，§12.5）：单元测试 ✓，**未上真机**。蓝牙耳机上的通话（HFP、HSP）、真实录音设备等见 §7、§12.8，**未实现**。

## 0. 结论

- **应用碰不到声卡。** 沙箱里没有 `/dev/snd`（Landlock 只放行 `/dev/null`、`/dev/zero` 和两个随机数设备），音频服务的套接字只有 Shell 能连（权限 0600）。应用只能通过 broker 请求「播放媒体库里的某一首」，或者控制自己的播放流。
- **什么时候发声由系统决定。** 每路声音属于一个类别，类别有优先级：紧急警报 > 通话 > 铃声 > 闹钟 > 媒体 > 提示音。来电时音乐自动暂停，挂断后自动继续；提示音只把音乐压低。应用只能用「媒体」类别，所以不能借高优先级类别打断别人。
- **铃声、闹钟、回铃音、忙音、提示音都由系统播放**，应用冻结或没运行也照样响。
- **录音必须经过用户授权，并且有状态栏指示。** 只有前台应用或通话中的应用能录音，应用一离开前台，系统就停掉它的录音（Android 9+、iOS 也是这样）。
- **应用自己的声音不经过 Shell。** Shell 只在建立时检查一次权限，交给应用一块共享内存，之后 PCM 数据在应用和 audiod 之间直接流动（§3.1）。
- **音乐应用可以在后台播放。** 清单里声明 `background: ["audio"]`，正在放歌时离开应用也不会被冻结；暂停或放完后，下次离开时照常冻结。
- **音乐按自己的格式播放。** 只有音乐在响时，audiod 绕过 48 kHz 的混音器，按曲目自己的采样率和位深打开声卡；样本一点不改时（媒体音量最大、不开回放增益、声卡支持这个格式）就是比特完美。DSD 能原生送就原生送，用户选了 DoP 就按 DoP，否则转成 176.4 kHz PCM。通知音一响就回到混音器，一秒后再切回去（§9.5）。
- 开发机自测、像素渲染器三种形态都通过（用例数见 57（内部文档）「当前验证基线」）；设备上的结果见 §6。

## 1. 架构

```
 应用（沙箱，无 /dev/snd）
   │ phone.Ui：media.list / audio.play / audio.control / audio.state / audio.route
   ▼
 Shell broker ── 权限、只能控制自己的流、把流的事件转给所属应用
   │ 系统声音：来电铃声、回铃音、通话、闹钟、通知提示音（按通话和闹钟状态自动开关）
   │ JSON 行 RPC + 事件订阅（unix 套接字，0600）
   ▼
 phone-audiod ── 混音器（48 kHz 立体声，每 20 ms 一帧）+ 焦点策略 + 音源
   │             只有音乐在响时：绕过混音器，按曲目自己的格式（§9.5）
   ▼
 输出端：alsa（aplay → 声卡；USB 声卡各有自己的 aplay，按 §12 的策略选） | file（WAV） | null
```

和 Android、iOS 的对应关系：

| 职责 | Android | iOS | 我们 |
|------|---------|-----|------|
| 混音、输出 | AudioFlinger | 系统音频服务 | `phone-audiod` 的混音器 |
| 谁能发声、打断与恢复 | 音频焦点（AudioFocus）+ AudioPolicy | 音频会话类别 + 打断通知 | 类别优先级（§2），策略在服务里，应用不能自己定 |
| 后台播放 | 前台服务 + 媒体通知 | `audio` 后台模式 | `background: ["audio"]`，只在真正发声时生效 |
| 铃声、闹钟 | 系统应用 + 铃声流 | 系统 | Shell 直接播放，应用不参与 |

## 2. 类别与焦点

| 类别 | 谁用 | 优先级 | 对音乐的影响 |
|------|------|:---:|------|
| `alert` | 紧急警报（小区广播，[32](32-messaging.md) §7）；音量固定为最大，静音模式也响 | 7 | 暂停，结束后继续 |
| `call` | 通话中（回铃音、通话声、忙音） | 6 | 暂停，结束后继续 |
| `ring` | SIM 来电、VoIP 来电 | 5 | 暂停，结束后继续 |
| `alarm` | 闹钟 | 4 | 暂停，结束后继续 |
| `media` | 应用（音乐等） | 3 | 同一时间只有一路，新的顶掉旧的 |
| `speech` | 屏幕阅读器和朗读的声音（语音服务，§11）；朗读音量最低 20%，静音、振动模式下也说 | 2 | 压低到 30%，不暂停 |
| `notify` | 通知横幅 | 1 | 压低到 30%，不暂停 |

- 被高优先级打断的流标记为 `by_focus`。打断结束后只恢复这类流，用户自己按了暂停的不会被恢复。
- 每个类别有独立音量（`volume` 方法）。
- 路由 `earpiece` / `speaker` 由拨号界面的「免提」切换，需要 `phone` 权限。只有一个输出端时（开发机、QEMU）免提只是把通话增益乘 1.4；声卡由 ALSA UCM 配置路由的手机上（一加 6T），audiod 把声卡换到听筒或扬声器的通话设置（§10）。

## 3. 应用接口

| 能力 | 参数 | 说明 |
|------|------|------|
| `media.list` | — | 系统媒体库里的音频：音乐库里的曲目（§9，ID 是 `music:<音乐库里的路径>`，CUE 和 SACD 的曲目后面加 `#<序号>`），然后是 3 首合成的示例曲目，名字用当时的语言。音乐曲目除了标题、艺术家、时长，还有 `album`、`album_artist`、`track`、`disc`、`genre`、`year`、`folder`、`format`（「FLAC 24/96」）、`quality`、`codec`、`rate`、`bits`、`channels`、`lossless`、`replaygain`、`cover`、`from`（`cue` / `sacd`） |
| `audio.play` | `{media, next?, at_ms?, replaygain?, dsd?}` | 播放媒体库里的一项，类别固定为 `media`，返回流。`next`：接在后面无缝播放的曲目；`at_ms`：从哪里开始；`replaygain`：`track` / `album` / 空（关）；`dsd`：`auto` / `dop` / `pcm` |
| `audio.control` | `{id, op, at_ms?, next?, replaygain?, dsd?}` | `pause` / `resume` / `stop`，只能控制自己的流；音乐另有 `seek`（`at_ms`）、`queue`（换掉接在后面的曲目，`next` 为空就是不接）、`options`（`dsd`） |
| `audio.state` | — | 自己的流：状态、位置、时长、是否因焦点暂停 |
| `audio.route` | `{route}` | `earpiece` / `speaker`，需要 `phone` 权限；应用自己的通话是用户正在打的那一通时不需要（§4.2） |

流的状态每次变化，Shell 都会给所属应用发一个 `audio` 事件（流的 JSON），应用据此更新界面，放完时收到 `ended` 自动切下一首。音乐的流还带 `media`（正在放的那一首：排队的下一首接上时它就变了，应用据此再排下一首）、`format` 和 `output`（怎么到声卡：`mixer 48 kHz`、`pcm S32_LE 96000 Hz 2ch bit-perfect`、`dop …`、`dsd …`）。`media.list` 的音乐字段在 `ui/caps.go`（`MediaItem`）；流的这几个字段定义在 `audio/audio.go` 的 `Stream`，音乐应用照着自己写一份（`apps/music/main.go` 的 `streamEvent`），还没收进 `ui/caps.go`。

### 3.1 应用自带的音频流

| 能力 | 权限 | 说明 |
|------|------|------|
| `audio.stream` `{name}` | — | 播放应用自己写入的 PCM：语音消息、VoIP 解码后的声音、音效。类别由系统定：应用在通话中是 `call`，否则是 `media` |
| `audio.record` `{name}` | 麦克风（运行时授权） | 麦克风的声音写进缓冲区，由应用读取。只有前台应用或通话中的应用能用，离开前台立即停止；录音期间状态栏中间显示「● 麦克风」（像素渲染器里是橙色） |

数据怎么走：

```
 应用 ──audio.stream──▶ Shell（检查权限、定类别）──open──▶ audiod
                                                       │ 建一块 memfd：48 kHz 单声道环形缓冲区，封住大小
 应用 ◀──回复 + fd（SCM_RIGHTS）── Shell ◀──回复 + fd── audiod
   │
   └── 之后：应用写 / 读共享内存，audiod 每 20 ms 读 / 写一次；Shell 不再经手
```

- 缓冲区格式见 `audio/ring.go`：64 字节的头，记录读写位置，后面是样本。一个生产者、一个消费者。
- 两边都不信任对方写的读写位置：下标对容量取模，对端怎么改都不会越界。memfd 封住大小（`F_SEAL_SHRINK`），对端没法截短文件，也就没法让另一边访问映射内存时因 SIGBUS 崩溃；映射前检查封印，没封的拒绝。这几条都有单元测试。
- 应用 SDK：`app.GoAudio(能力, 名称, 回调)` 拿到 `AudioStream`，读写其中的 `Ring`，用完 `Close`。
- 视频的声音走同一种缓冲区，只是写的一方是 mediad 不是应用：`video.open` 时 Shell 以应用的名义开一路 `media` 类别的流，把 fd 交给 mediad，mediad 的 ffmpeg 把声音解成 48 kHz 单声道写进去。画面的时钟取 audiod 已经读走的样本数，所以音频焦点暂停了这路声音（来电），画面也停（[19](19-core-apps.md) §2）。
- 网页的声音（[14](14-tui-route-and-app-framework.md) §5「网页的声音」）也走这种缓冲区（2026-12-17，**未上真机**），写的一方是网页进程里 GStreamer 的音频输出元素 kariosink：流里第一段听得见的声音来时，它经应用的网页运行目录里 phone-webview 的套接字 `kario-sound` 要环；phone-webview 把请求连同页面的源（origin）交给 Shell，Shell 像视频的声音那样以应用的名义向 audiod 开一路 `media` 类别的流，名字是网站（源的主机名），把 audiod 给的 memfd 经 phone-webview 交回 kariosink（`shell/websound.go`）。kariosink 照 `audio/ring.go` 写（最多领先 100 毫秒，满了就等；给时钟的延迟是写了没读的帧数；跳转时收回没读的部分，留下一个 20 毫秒的读周期；暂停和结束时标上结束、还回去），静音和没有声音的流不要环。页面要的权限和应用自己的 `audio.stream` 一样（上表：不要权限），也算进一个应用最多 4 路流。这路流像应用的流一样拿 `media` 焦点（音乐停下），媒体控制里写网站的名字，旁边括着应用的名字（「正在播放 www.bilibili.com（浏览器）」）。kariosink 还回环、页面离开（另一页提交、视图关掉）、网页进程结束、应用结束时流停下（还回的环先等 300 毫秒，让剩下的放完）。audiod 不再读这路流时（来电拿走了焦点、用户在媒体控制里暂停），kariosink 等 2 秒没有空位就还回环，phone-webview 把页面的 `<audio>`、`<video>` 暂停（[14](14-tui-route-and-app-framework.md) §5），不会在没人听时接着往下放；流随之结束，要在页面上再放（新的环、新的流）。audiod 结束一路从环里读到过声音的流时写一行日志：「stream … ended: N ms of sound read from its ring」（`audio.Stream` 的 `heard_ms`，静音的样本不算）。
- 麦克风现在是模拟的：365 Hz 和 475 Hz 交替的「说话声」，既不是系统声音的频率，也不是示例曲目里的音符，所以录下的语音在设备的声卡输出里也能认出来（§6）。
- 自测的定长录音：自测自己起的 audiod 带 `--sim-mic`，接受 `mic.take {ms}`：下一段录音一打开就拿到模拟麦克风的前 ms 毫秒（每次都是同样的样本），之后不再有声音，所以录音多长不看用例按 OK 用了多久、机器忙不忙。脚本命令是 `mic <毫秒>`；聊天示例语音消息的用例录 1.5 秒，气泡是「[语音 0:01]」，回复是「收到语音（1 秒）」。以前录到按 OK 为止，机器忙时多出几百毫秒，就成了「[语音 0:02]」，会话的快照和基线对不上。不带 `--sim-mic` 的 audiod（手机自己的服务）拒绝 `mic.take`，录音照常跟着时钟走。

**聊天示例的语音消息**：
- 在聊天页按选项菜单的「语音消息」（快捷键 r），进入录音页，显示时长和进度条，最长 1 分钟；
- 按 OK 发送，返回取消；不到半秒的不发，提示「说话时间太短」；
- 录音编码成 Ogg Opus（§4.3），放在应用自己的数据目录；
- 气泡显示时长，如「[语音 0:02]」，选中按 OK 播放。时长是整秒，向下取，但至少 1 秒（常见的聊天软件也显示 1″）：半秒到不满 2 秒的录音都是「[语音 0:01]」，不会有放得出声音却写着 0:00 的气泡；发给对方的也是这个秒数，张三回的「收到语音（1 秒）」和气泡一致（`voiceSecs`，单元测试 `TestVoiceLength`）；
- 录音时离开应用，系统会停止录音，回来后录音页提示「录音已中断」。

| 录音（状态栏有指示） | 发出的语音消息 |
|:--:|:--:|
| ![](img/px-app-voice-rec.png) | ![](img/px-app-voice-sent.png) |

`progress` 节点（进度条：`fraction` 0–1、左侧标签、右侧说明）是通用能力，音乐进度、应用商店下载、系统更新都能用。两种渲染器各画一份，应用不用拼字符。

## 4. 系统声音

声音全部是程序合成的原创音，不用诺基亚的铃声（Nokia Tune）或其他厂商的提示音：

| 声音 | 内容 | 什么时候响 |
|------|------|------------|
| 来电铃声 | E5、G5、B5 三音上行，循环 | SIM 来电、VoIP 来电（系统来电界面出现时），接听或拒接即停（同一个应用还有别的来电在响时接着响，[22](22-developer-api.md) §3） |
| 闹钟 | 880 Hz 三连音，循环 | 闹钟到点（闹钟没选自己的曲子时，见下），关闭或稍后提醒即停 |
| 回铃音 | 450 Hz，响 1 秒停 4 秒（国内电话网的信号音） | 拨出后对方振铃 |
| 忙音 | 450 Hz，响 0.35 秒停 0.35 秒 | 对方占线 |
| 通话声 | 低频和声，模拟对方说话 | 模拟基带的通话中（真机上由基带与声卡直连；有 UCM 通话设置时 audiod 把它放成静音，§10） |
| 提示音 | 两个短音（C6、E6） | 通知横幅出现时；通话中不响 |
| 紧急警报 | 853 Hz 和 960 Hz 同时响（CMAS、EU-Alert 的提示信号），2 秒、半秒、半秒，循环 | 紧急警报界面出现时，关掉即停 |
| 按键音 | 2 kHz 一下（12 ms），提示音类别 | 设置 › 辅助功能 › 按键反馈选了声音时每按一下键（§11）；静音模式下不响 |

**自己选的铃声和通知提示音**（2026-12-21，`shell/ringtone.go`、`apps/settings/ringtone.go`；单元测试 ✓、QEMU 的自测见 [13](13-prototype.md)，**未上真机**）：设置 › 声音与振动 多了「铃声」「通知提示音」两行，选的是音乐库里的一首（MIDI 文件和老手机的铃声 RTTTL、iMelody、OTA 也在里面，[11](11-platform-architecture.md) §18.1；写着无限循环的铃声，曲库照循环一遍算长度，当铃声时照样到头从头放）或者「系统默认」（上表的声音）。来电时 Shell 让 audiod 在铃声类别里放选的曲子，放完从头再放（`play` 的 `track` 加 `loop`），接听、拒接即停；通知横幅出现时放一遍；静音模式、音量键静音、通话中不响这些规矩和上表的声音一样。选的曲子不在音乐库里了，或者 audiod 放不了它（文件坏了、没有 phone-midi），照旧响上表的声音，Shell 的日志里一行 `sound: ringtone: track <ref> not played (…), the tone instead`（`<ref>` 是曲目的八位十六进制代号，日志里不写路径）。`settings.set` 的 `ringtone`、`notify_sound` 只收音乐库里的曲子（值是媒体 ID，空的是系统默认），记在系统设置里。

**闹钟自己的曲子**（2026-12-25，`shell/ringtone.go`、`apps/clock/sound.go`；单元测试 ✓，**未上真机**）：每个闹钟可以有自己的一首（`ui.Alarm` 的 `sound`：音乐库曲目的媒体 ID，空的是上表的闹钟声）。时钟的「编辑闹钟」「新建闹钟」页上有一行「铃声」，选法见 [19](19-core-apps.md) §1.8。闹钟到点时 Shell 照来电铃声那样让 audiod 在闹钟类别里放这一首，放完从头再放，停止、稍后提醒即停；响着时 audiod 重启，新的 audiod 起来后再放的也是这一首。闹钟的音量（闹钟类别的音量）、振动（每 1.5 秒一次）和在静音模式、声音开关的静音档照样响，都和上表的闹钟声一样；系统的闹钟声本来没有渐强，放曲子也没有。曲子不在音乐库里了（删了、挪了、改了名字）或者 audiod 放不了它，照旧响上表的闹钟声，Shell 的日志里一行 `sound: alarm: track <ref> not played (…), the tone instead`。`alarm.set` 的 `sound` 只收 `music:` 开头的媒体 ID（别的回错误）；存的时候不查曲子还在不在，到点时才查。

### 4.1 音量键、静音模式、振动

- **音量键**（侧键；USB 键盘上是 F8、F9）在任何界面都有效，键盘锁着也一样：来电响铃时按任意一个，铃声静音，来电界面显示「铃声已静音」，电话照样在响屏；通话中（蜂窝通话拨号中、对方振铃、接通、保持；声音经过混音器的 VoIP 通话，如聊天示例的视频通话）调通话音量，按输出记（听筒、免提、耳机、USB 设备各一个），最低一档 10%，不会调到静音，提示条是「通话音量 80%」，不在听筒上时后面写输出（「通话音量 70% · 手机扬声器」）；板子的 UCM 配置没给蜂窝通话所在的输出音量控件时、VoIP 通话的声音还没到混音器时，通话中照旧调铃声音量（§10 的「通话音量」）；屏幕阅读器或朗读正在说话时（语音的流在放，或停下不到 1 秒）调朗读音量，最低 20%，提示条是「朗读音量 50%」（§11「朗读音量」）；正在放音乐时调媒体音量；其余时候调铃声音量，提示条显示当前音量。Shell 把调好的音量按调的先后一个接一个交给 audiod，audiod 答了上一个才发下一个；媒体、铃声、通知、朗读、通话音量和声道平衡（§11）共用这一条队列，audiod 连上时再给一遍的也排在里面。audiod 每个请求各用一个 goroutine 处理，以前每次调各开一个 goroutine 发，连按、按住时晚答的那个最后生效，声音停在比提示条旧的一档；现在停在提示条显示的那一档（`shell` 的 `TestVolumesInOrder`）。播放 / 暂停（耳机线控、系统菜单）、Shell 停掉的系统声音和录音（静音的来电铃声、闹钟、通话的提示音、退到后台的应用的录音）和输出选择（§12）也按先后一个接一个交给 audiod，走另一条队列：它们和音量之间没有先后要守（audiod 按类别和输出记音量，跟流在放还是停着无关），分开排，一串音量就不会耽误一次暂停或停铃。快按两下播放 / 暂停，audiod 还没答第一下时，第二下按第一下要的状态来切（以前按 audiod 上次说的，两下都是暂停），音乐停在最后一下的状态；audiod 拒绝的请求（流已经没了）不挡后面的（`shell` 的 `TestMediaControlsInOrder`）。应用自己的 `audio.control`（§3：暂停、继续、停止，音乐的跳转、换下一首）也排在这条队列里：在音乐应用里很快地按暂停又按继续，audiod 收到的先后和按的一样，跟耳机线控的播放 / 暂停之间也一样；应用照旧收到 audiod 的回复或错误。以前每个请求各开一个 goroutine 发，后发的可能先到，快按暂停、继续，音乐可能停在暂停。audiod 还没答时，耳机线控的播放 / 暂停和音量键都按最后要的状态来，不管是 Shell 要的还是应用要的：应用刚暂停时按一下播放 / 暂停是继续；刚按了暂停，音量键调铃声音量，刚按了继续，调媒体音量（`shell` 的 `TestAppAudioControlsInOrder`、`TestVolumeKeysFollowAPendingPress`）。应用放歌、换下一首时，曲目要是不在 Shell 的音乐库清单里，Shell 先把音乐库重扫一遍，排在后面的请求等它扫完。应用的 `audio.play`、自带音频流的打开（`audio.stream`、`audio.record`，§3.1）和通话声音的路由（`audio.route`：拨号界面的免提；最后一通电话结束时 Shell 改回听筒）也排在这条队列里，和应用的 `audio.control` 守同一个先后，Shell 的循环照旧不等 audiod 答。audiod 同一时间只放一个媒体流，新的结束旧的：以前每个请求各开一个 goroutine 发，快按两次下一首（或放歌和打开一个媒体流挨着）时先发的可能后到，结束了后要的那个，放的是先点的那首；快按两下免提，或电话结束前刚按了免提，通话的声音可能停在免提上；应用先暂停再放歌，暂停可能后到，收到「流已经没了」。现在 audiod 收到的先后和要的一样，应用收到的回复也是这个先后（`shell` 的 `TestAudioRequestsInOrder`）。路由和流之间 audiod 其实不分先后（免提是个开关，下一个 tick 用在那时的所有通话流上），排在一起只是共用一条队列。放歌后的暂停、停止，打开后的关闭，应用要等 audiod 答了才拿到流的 ID，本来就在后面。录音的打开还在排队时应用退到了后台：那一刻 Shell 还不知道这个录音，没有可停的；现在 audiod 打开了，Shell 马上把它停掉，应用收到和那时再要录音一样的拒绝，不会在后台接着录（`TestRecordingOpenedAsTheAppLeaves`）。关于某个流的请求（应用的和 Shell 的暂停、继续、停止）只作用在这个流所在的那个 audiod 上：audiod 崩溃重启时 `phone-audiod.socket` 一直留着，排着队的请求会到新的 audiod，而它的流又从 1 编号，同号的是另一个流（比如 Shell 重新放的来电铃声）。现在 audiod 每次启动取一个随机词（这一轮的 run），流的 ID 以它结尾（`a1.<run>`，录音是 `r1.<run>`），`state` 的回答里也有它（`run`）；新的 audiod 没有上一轮的 ID，这样的请求它答「no stream a1.<run>」，碰不到自己同号的流（`programs/audiod` 的 `TestStreamIDsOfARun`）。Shell 在订阅 audiod 事件的连接上问一次 `state`，知道了这一轮的词才算 audiod 起来了；这个连接断了，Shell 记下断掉的是哪一轮。audiod 刚答完一次放歌或打开（应用的 `audio.play`、`audio.stream`、`audio.record`，Shell 的系统声音）就崩了，这个答复比 Shell 知道它崩了还晚到：ID 是断掉那一轮的，Shell 不记这个流，应用收到「audiod restarted」，一直响的系统声音（来电铃声、通话的声音、闹钟）等新的 audiod 起来时再放一次。以前 Shell 会记下这个已经没了的流：应用显示在放，状态栏一直显示「● 麦克风」，新的 audiod 起来后铃声也不再放。答复是别的一轮的（broker 已经连上新的 audiod，Shell 还没听说上一个崩了），Shell 在这个流所在的 audiod 上把它停掉，应用同样收到「audiod restarted」，不会留下一个没人能停的流；Shell 已经听说上一个崩了、还不知道新的这一轮时，不是断掉那一轮的流照常记下（`shell` 的 `TestStreamOfAGoneAudiod`）。ID 里没有 run 的 audiod（这一步以前的）照旧按连接判断：要了之后 Shell 订阅 audiod 事件的连接断了（循环还没处理），或者 broker 发这个请求得重新连 audiod，这个请求就不发了，答「no stream a1: audiod restarted」（`TestStreamRequestsAfterAudiodRestart`）。Shell 和 audiod 在同一个镜像里一起发布；新旧混着跑也能用：旧的 Shell 把 ID 当成不透明的字符串，新的 Shell 遇到不带 run 的 ID 照旧处理。还剩的：Shell 只记得最后断掉的那一轮，而且要在 audiod 起来时问到了它这一轮；audiod 在订阅后一个来回之内就崩了，或者一个答复晚到了两次重启之后，这个答复还会被当成新的 audiod 的流记下（**未处理**）。`audio.state` 只读，不排队：放歌后马上问，可能还看不到新的流。视频的声音不走这条队列：它的暂停、继续、停止和 mediad 对同一个播放器的打开、跳转、关闭一个接一个发（`shell/video.go`），和画面的先后一致。它的流的 ID 也带着这一轮的词：audiod 重启后，对旧流的暂停、继续、停止由新的 audiod 拒绝，不会暂停或停掉新的 audiod 同号的流。audiod 崩溃时视频的声音跟着没了：mediad 还往旧的环形缓冲区写，没人再读，画面的时钟取 audiod 读走的样本数，就停在那里；以前要等用户跳转一次（跳转给 mediad 一个新的缓冲区）画面才接着走。现在 Shell 在 audiod 断开时记下它有过的流；新的 audiod 起来（答了 `state`）以后，声音的流在其中的每个播放器，在它自己那条队列里（和打开、跳转、关闭、暂停一个接一个）先问 mediad 画面停在哪，在新的 audiod 上给声音开一路新的流，再以跳转到画面停的地方把新的缓冲区交给 mediad，声音和画面从那里接着走（audiod 读走了、还没放出来的一小段会跳过）；Shell 的日志里一行 `<应用>: video <ID> (<播放器>): sound again as a1.<run> from <位置>, audiod restarted`。应用暂停的、不在屏幕上的视频，新的流在放出任何声音之前就暂停，继续时再放；mediad 说已经放完的视频不开新的流；声音在 audiod 断开以前已经被别的媒体流结束了的（audiod 同一时间只放一个媒体流，比如同一个应用后打开的另一个视频）也不开，不会把声音抢回来。排在这之前要的控制先做，之后要的后做：audiod 刚回来就关掉的视频，新开的流跟着停掉（`shell` 的 `TestVideoSoundAfterAudiodRestart`；五种情形里放完的那种旧代码上本来就不开，其余四种旧代码上失败：声音还是死掉的那一轮的流，画面停在 100 ms）。还剩的：audiod 断开的那一刻视频正在打开或跳转，新的流由快死的 audiod 答复，而 Shell 处理这个答复的事件晚于听说 audiod 断了，这个流就不在记下的里面，画面照旧停着，要再跳转一次（**未处理**）。**未上真机**（[45](45-6t-checklist.md) §14.117）。
- **媒体键**（耳机线控、蓝牙耳机的按键、键盘的媒体键；USB 键盘上还有 F10 播放 / 暂停、F11 上一首、F12 下一首）同样在任何界面都有效。播放 / 暂停由系统直接控制正在播放的流；上一首、下一首是应用的事（曲目单在应用手里），系统给正在播放的应用发 `media` 事件（`next` / `previous`），相当于媒体会话。通话中按键归通话，不动音乐。待机界面显示「正在播放 <曲名>」。屏幕关着时（翻盖合着以外）按媒体键直接起作用，屏幕不亮，像安卓的耳机键：手机在口袋里（2026-12-25 起；以前第一下只点亮屏幕，像别的键；翻盖合着时本来就这样）。手机自己的音量键照旧先点亮屏幕。
- **蓝牙耳机的按键**（2026-12-25，wt-btavrcpvolume，**未上真机**；[45](45-6t-checklist.md) §14.146 第 8 步）：耳机的播放、暂停、切歌、音量键走 AVRCP，BlueZ 给每个连上的耳机建一个 uinput 输入设备，名字是「<耳机的名字> (AVRCP)」，总线是蓝牙，按键是电视遥控器那一套（`KEY_PLAYCD`、`KEY_PAUSECD`、`KEY_NEXTSONG`、`KEY_PREVIOUSSONG`、`KEY_VOLUMEUP`、`KEY_VOLUMEDOWN`，还有数字、方向、确定、`KEY_F1`–`KEY_F9` 等）。渲染器把它当键盘报给 Shell（有确定键），`KEY_PLAYCD`、`KEY_PAUSECD` 和 `KEY_PLAYPAUSE` 一样是播放 / 暂停（Kario 不向 BlueZ 报播放状态，耳机分开的播放键和暂停键都是切换）。以前 Shell 把它当成蓝牙键盘：手机锁着时连上（耳机多半是这样连上的），它的键只能输 PIN，按播放键弹出「这个键盘是在手机锁着时插上的…」；它还算能打字的键盘，应用的键盘换成全键盘（T9 和翻盖的手机也是），没有键盘的 6T 上电源菜单不再只认触屏。现在 Shell 按名字和总线认出它（`shell/inputlock.go` 的 `avrcpRemote`）：只收播放 / 暂停、上一首、下一首和音量键，别的键丢掉、记一行日志（它的 `KEY_F5` 本来是拨号键，`KEY_F4` 是挂断键）；不算能按确定、能打字的键盘；锁着时连上也不拦；屏幕关着时它的音量键也直接起作用（正在放音乐时调媒体音量，见 §12.4 的蓝牙耳机）；按它的键没有按键音和振动。自称是它的设备（蓝牙键盘改名）也只有这几个键（`shell` 的 `TestBluetoothHeadsetButtons`）。BlueZ 给这个设备开了内核的自动重复（按住 300 毫秒后），键要等耳机报了松开（最多 2 秒）才松开，以前按住播放键时渲染器每次重复都发一下播放 / 暂停，音乐来回切；现在任何键盘的播放 / 暂停按住都只算一下（`paint` 的 `a_headsets_keys`）。
- **静音模式**（「设置 › 声音与振动 › 静音模式」）：来电铃声和提示音改为振动，来电界面显示「静音模式 · 振动」；闹钟照常响，屏幕阅读器和朗读照常说话（§11「朗读音量」）。
- **声音模式和声音开关**（`shell/soundmode.go`，单元测试和自测 ✓；一加 6T 的提醒滑块每拨一档 Shell 记一行，通话中拨也生效（报告 008），滑块在静音档时闹钟照样响（报告 009），其余**未上真机**）：声音模式同安卓的三种：响铃；振动（来电和通知不响、只振动，就是上面的静音模式）；静音（来电和通知不响也不振动，来电界面显示「静音模式 · 不振动」，短信的闪信也不振）。三种模式下闹钟都照常响、照常振，和一加手机一样；紧急警报也照常响，屏幕阅读器和朗读也照常说话。没有声音开关的手机只有响铃和振动两种，用「静音模式」那个开关选。有声音开关的手机（SKU 的 `sound_switch`，[24](24-sku-framework.md) §7.4；一加 6T 的三段式提醒滑块：上静音，中振动，下响铃；或两档的静音开关，`SW_MUTE_DEVICE`：静音、响铃，没有振动档）由开关定模式：渲染器开着时读它的位置（启动时用 `EVIOCGABS` 或 `EVIOCGSW` 读当前位置，之后每拨一下报一次，[23](23-renderer-protocol.md)），Shell 照它定模式；开机时的位置不提示，之后每拨一下有提示条（「振动」「静音」「响铃」）；状态栏在网络旁边显示振动、静音的图标（文字界面是 📳、🔕）；「设置 › 声音与振动」不再给开关，只显示「声音模式」和开关定的模式，写明「由手机侧面的声音开关设定」，Shell 也不接受 `silent` 这个设置。来电响着时拨开关：拨离响铃，铃声停下（振动档接着振）；拨回响铃，铃声再响（按音量键静音了的来电不再响）。渲染器还没报位置（没有那个设备、渲染器没起来）时仍按「静音模式」那个开关。没有勿扰模式，没有和它合并的事；以后加的话，语音（`speech`）也不归它管。
- **振动**：`hal/vibrator` 驱动马达：安卓内核的 LED 类振动器（`/sys/class/leds/vibrator`，先写时长再激活），没有它时找主线内核的振动器，即能力里有力反馈 `FF_RUMBLE` 的输入设备（PMIC 的触觉马达、`gpio-vibrator`、`regulator-haptic`；`EVIOCSFF` 上传效果，再写一个 `EV_FF` 事件开始振）。静音模式下来电每 1.5 秒振一次，通知振一次；闹钟响时不管静音不静音都每 1.5 秒振一次。模拟器上没有马达，只记录振动请求（自测用 `vibrated` 断言）。单元测试覆盖 LED 的写法、力反馈设备的查找和内核结构体的布局（64 位）；在真的力反馈设备上振**未上真机**，32 位内核上的结构体布局只有测试代码、**未运行**。
- **正在播放**：有音乐在放时，待机界面显示「正在播放 …」，系统菜单里有「暂停播放 / 继续播放」（`shell/volume.go`）。
- **蓝牙耳机的按键要内核的 uinput**（2026-12-25；构建机上配置过的内核核对过，**未上真机**）：BlueZ 经 uinput（`/dev/uinput`）把每个连上的耳机的 AVRCP 按键（播放、暂停、上一首、下一首、音量）做成一个输入设备；内核没有 `CONFIG_INPUT_UINPUT`（在 `CONFIG_INPUT_MISC` 下）就没有这个设备，耳机的按键什么也不做，声音照放。QEMU、一加 6T（linux-sdm845）和 QCM6490 参考机（kario-bsp 的 kario-qcm6490，linux-yocto 6.18：ref-t9、ref-qwerty、ref-flip 和商务全键盘机）的内核本来就编进了它，但不是 Kario 打开的：6T 的来自 Nura 的 sdm845 配置，QEMU 和 QCM6490 的来自 kernel-cache 里 QEMU 的显示片段（arm64 的 defconfig 没有）。现在每个 Kario 内核都有的蓝牙片段 `phone-radio.cfg` 打开这两项，三个内核配置出来都是 `=y`；`tools/kernel-contract.py` 对开着蓝牙而没有 uinput 的内核报 `warning: missing bt-buttons`（[24](24-sku-framework.md) §8.10.3）。

### 4.2 通话里的应用声音

应用在通话中（VoIP 或电话）开的音频流和录音都归「通话」类别：通话期间优先，离开前台也不停。聊天示例的视频通话接通后开两路：一路放对方的声音（原型里是模拟的语音节奏），一路读麦克风，挂断时一起关掉。

**应用切自己的通话的声音**（2026-12-20，负责人 2026-12-13 的选项 1；像安卓的自管通话 `setAudioRoute`）：用 `media.call.start` 登记了通话的应用，在这通电话是用户正在打的那一通时（应用最后开始的那一通，又没有蜂窝通话占着），不要 `phone` 权限也能用 `audio.route` 把它切到听筒或扬声器。别的时候照旧要 `phone`：通话以前、以后，别的应用（没有通话，或它的通话开始得更早），应用里承载的网页、小程序（带 `origin` 的请求），蜂窝通话拨号中、接通、保持时（来电还在响铃时不算），别的应用后开始的通话是用户的那一通时，都回 `permission not declared in manifest: phone`；`route` 不是 `earpiece`、`speaker` 时回 `route must be earpiece or speaker`（以前照样交给 audiod）。为什么不另起一个带 `call_id` 的版本（`audio.route@2`）：audiod 只有一个通话的路由（声卡的通话设置只有一个，混音器把所有通话的声音放到同一个输出），带了通话编号也只能对这一个路由说话；哪一通是用户的，Shell 自己知道。参数和结果都没变，所以不加版本；平台级别 2 还没发布，这条放宽算级别 2 的（[22](22-developer-api.md) §2.2）。
- **只管这一通**：应用选的路由只在这通电话是用户的那一通时有效。不是了（它结束了、蜂窝通话拨出或接通了、别的应用开始了一通），声音还在扬声器上的，Shell 给 audiod 发 `earpiece`，接下来的通话、拨号界面的「免提」都从听筒开始（拨号界面的按钮在新的一通开始时是关的，两边一致）；最后一路通话结束时照旧回到听筒（§10「免提」）。拨号界面有 `phone`，蜂窝通话里的「免提」照旧；蜂窝通话占着声音时 VoIP 应用切不了，所以那时只有拨号界面的按钮算数。
- **两边说法不一样时用户看到什么**：Shell 按 audiod 答应了的路由记通话在哪个输出（`callOutput`），音量键的提示条（「通话音量 70% · 手机扬声器」）、翻盖合上时挂不挂断、距离传感器灭不灭屏都照它。应用的按钮是应用自己记的。声音换了地方、又不是应用自己的 `audio.route` 换的时候（2026-12-20，负责人 2026-12-20 答 A）：Shell 收回了路由（蜂窝通话接通了，别的应用后开始了一通），把通话交还给它时声音在别处，蜂窝通话里拨号界面开关免提（所有通话的声音在同一个输出上），耳机接上或拔掉，Shell 给有自己的通话的应用发 `audio.route` 事件，值是现在的路由（`earpiece`、`speaker`、`headset`、`bluetooth`，[22](22-developer-api.md) §5；`speaker` 是免提，没有听筒的手机（自测的模拟器）在扬声器上放 `earpiece`，报的还是 `earpiece`），日志写 `call audio: told <应用> its call is on <路由>`；没换不发，应用自己切的也不发（回答已经说了）。所以收回以后应用的「扬声器」按钮回到关；再按发 `speaker`，蜂窝通话还在时被拒、应用弹出原因，蜂窝通话结束、应用的通话又是用户的那一通时就切过去。Shell 不替应用把它选的扬声器切回来：交还时声音在哪就说哪。通话开始时不发（应用还没拿到 `media.call.start` 的回答，接通以前按的「扬声器」马上要发），应用当声音在听筒上；插着耳机开始的通话，声音下次换地方时应用才知道。收不到这个事件的旧系统上，按钮照旧可能显示开着、声音已经回到听筒，再按一下就对上了。audiod 换不了免提（板子的配置没有免提的设置）时 `audio.route` 回错误，应用的按钮回到关、弹出原因。
- 聊天示例：通话页的「扬声器」（`s`）发 `audio.route speaker`，状态行加「扬声器已打开」，动作变成「关闭扬声器」；再按发 `earpiece`。接通以前按的，接通后再发。被拒时按钮回到原来的样子，提示「无法切换声音：……」。以前它只弹「已切换到扬声器」，什么也不切。收到 `audio.route` 事件时按钮跟着它，只有 `speaker` 算开（耳机、蓝牙都算关，再按切到扬声器）。
- TypeScript 的通话示例 `examples/call-ts`（2026-12-25）：同样的开关，写成 `role: "switch"` 的一行，接通后才出现；`on("event")` 收到 `audio.route` 时跟着变，被拒时回到原样（[22](22-developer-api.md) §9.2）。它的 `kario test` 经假 Shell 的 `app.event("audio.route", …)` 测开关跟着变；**未上真机**。
- **测试**：`shell` 的 `TestAppRoutesItsOwnCall`（应用经 broker 请求：通话以前、别的应用、承载的网页、蜂窝通话中、别的应用后开始的通话中都被拒；自己的通话中切得动；蜂窝通话接通、别的应用的通话开始、它的通话结束、最后一路结束时都回到听筒；拨号界面在蜂窝通话里照旧），旧代码上失败（「its own call」那一步被拒：`permission not declared in manifest: phone`）；`examples/chat-sample` 的 `TestCallSpeaker`（接通以前按的接通后才发，开、关，被拒时回到听筒并提示原因），旧代码上失败（按钮只弹提示）；`shell` 的 `TestAppHearsWhereItsCallIs`（`audio.route` 事件：蜂窝通话收回扬声器、拨号界面的免提、蜂窝通话结束把通话交还到听筒、别的应用后开始的通话收回、它的免提、它结束交还、耳机接上、插着耳机时收回、拔掉，各发一次；应用自己切、通话开始、声音一直在听筒上的蜂窝通话、没有听筒的手机在扬声器上放通话都不发；没有自己的通话的应用和电话应用什么也收不到），旧代码上失败（「a cellular call took the speaker back」那一步应用什么也没收到）；`examples/chat-sample` 的 `TestCallSpeakerFollowsTheSystem`（收回到听筒、拨号界面的免提、耳机，页面都跟着，之后按一下要的是扬声器），旧代码上编译不过（示例的 `onCallRoute` 是新加的，`OnEvent` 收到这个事件时调它），旧代码加一个什么也不做的 `onCallRoute` 则失败（收回以后页面还写着「扬声器已打开」）；`tools/tsgen` 的 `TestTypes`（`AudioRoute` 和事件名），旧代码上失败；自测用例「视频通话：通话页的「扬声器」……」（[13](13-prototype.md)）在聊天示例的视频通话里按 `s`，等 Shell 记下 `call-route speaker`，再按回到 `earpiece`。自测用例「视频通话：系统收回、再交还通话的声音……」（`#part phone` 的最后一条，2026-12-20）在开着扬声器的视频通话里接起 `tel ring` 的蜂窝来电：声音回到听筒（`call-route earpiece`），Shell 的日志有 `told com.example.chat its call is on earpiece`；对方挂断后从菜单的「返回通话」回到通话页，不再写「扬声器已打开」，菜单里是「扬声器」，按 `s` 又切到扬声器。**未上真机**：到手机上照 [47](47-6t-checklist-part1.md) §14.11「通话音量」的第 6 步。

### 4.3 语音消息的压缩

语音消息用 Opus 编码（VoIP 模式，最高 16 kbit/s，20 ms 一帧，复杂度 5），存成标准的 Ogg Opus 文件（RFC 7845），任何播放器都能打开：每秒约 2 KB，是 48 kHz PCM 的五十分之一（`voice.Encode` / `voice.Decode`，包 `audio/voice`）。编码器是 libopus 用 ccgo 转译成的纯 Go（`github.com/kazzmir/opus-go`，BSD-3），不用 cgo，应用在自己的沙箱里就能编码；单独成包，只有发语音的应用链接它（聊天应用的二进制因此大 1.7 MB）。开发机上 10 秒语音编码 0.26 秒；ffprobe 识别为 48 kHz 单声道 Opus，ffmpeg 解码无误。解码时按 OpusHead 的 pre-skip 去掉编码器的前导延迟、按最后一页的 granule 位置截尾，解出的样本数和录音完全相同，与原信号逐点的相关系数约 0.8。

解码要在一个不搬家的栈上跑：转写的解码器（`opuscc`）把自己局部变量的地址当 `uintptr` 传下去，解码当中 goroutine 的栈长大或被 GC 缩小、整个搬走，解出的样本数就写到了旧栈上，这条消息放出来是静音，或者 libopus 的断言失败（panic，应用退出；[40](40-testing.md) §7 的 opus-go 一条）。2026-12-01 r107 的 QEMU 产品自测里语音消息用例通过了，`audio-check.py` 却只听到 0.1 秒（要 0.6 秒），就是回放解出了静音，录音本身没问题。现在用这个解码器的地方（聊天示例的 `voice.Decode`，phone-audiod 的 Opus 音乐 `audio/opusfile`、`audio/hifi`）都经过 `audio/internal/opusdec`：每个解码器有自己的一个长期的 goroutine，在一个 64 KB 的栈帧下面建解码器、一包一包地解码、关掉它，包进去、PCM 出来，播放的路上不为每一包起 goroutine；栈在建解码器之前长大一次，以后一直用着四分之一以上，GC 也不缩它。`TestStackUsePerMode` 在构建机上（2026-12-04，amd64）量到一次解码最多约用 5 KB 栈（SILK、混合、CELT，单声道、立体声，2.5–60 毫秒的帧，数记在测试日志里），比原来写的约 16 KB 少；arm64 的栈帧更大。单元测试 `TestDecodeWhateverTheStack`：调用方的栈深 0–400 帧，各解一次模拟麦克风的 0.3 秒，旧代码上 12 个深度 libopus 断言失败，改后每次都和录音相关（≥ 0.7）。`TestDecodeStackStaysPut`（`audio/internal/opusdec`）：八种设置编出的流，调用方的栈深 0–19 帧，GC 在包与包之间跑，解码器的栈一次也没搬，解出的样本和参照逐个相同；同样的检查放在调用方自己的 goroutine 上解码（`audio/opusfile`、`audio/hifi` 原来的做法）时，构建机上就看得到栈在解码当中搬家、libopus 的断言失败：GC 在两包之间把空闲的栈缩小，下一包解码时它又长大。播放器的两个测试 `TestPlaysWhateverTheStack`（`audio/opusfile`）和 `TestOpusWhateverTheStack`（`audio/hifi`，含跳转）走播放器自己的路，构建机上（Go 1.25.0，8 核）它们和 `TestDecodeWhateverTheStack` 在旧代码上也都通过：这里栈长大的地方没落在出错的那一段里（原来的开发机上 400 个深度里有 12 个落在里面，r107 的 QEMU 也碰上了），所以它们只是看守，旧代码上失败的是上面那个检查。聊天示例每放一条语音消息记一行日志，`voice message: 1500 ms, peak -8 dBFS`，峰值低于 -60 dBFS 时写 `silent (peak N)`（静音的录音解出来差零几个数）；自测的语音消息用例用 `app-log` 查这一行，放的是静音时用例失败，只靠 `audio media` 查不出来：放静音的流也在「播放」（用 opus-go 每次调用都搬栈的聊天示例试过：`audio media` 过了，`app-log` 失败）。arm64 上（QEMU、真机）**未验证**，**未上真机**。

## 5. 实现

| 部分 | 位置 | 说明 |
|------|------|------|
| 混音器与焦点 | `audio/audio.go` | 流、类别、焦点、音量、路由、立体声混音；只有一路音乐在响时把它交出去直送声卡（`Solo`），通知音一来就收回，一秒后再交出去；单元测试覆盖焦点切换、音调频率、WAV 读写、立体声、排队换曲的事件、交出和收回 |
| 音源 | `audio/sources.go`、`mp3.go`、`opusfile/`、`vorbisfile/` | 系统提示音、合成示例曲目、WAV 文件、MP3（边解码边播；go-mp3，纯 Go，Apache-2.0）、Ogg Opus 和 Ogg Vorbis（`.opus`、`.ogg`、`.oga`，按第一个包是 `OpusHead` 还是 `\x01vorbis` 分辨；边解码边播，单声道或立体声混成单声道。Opus 用和语音消息同一个纯 Go 的 libopus；Vorbis 用纯 Go 的 jfreymuth/oggvorbis（MIT），按最近样本重采样到 48 kHz。两个解码器都只链接进 phone-audiod，Shell 只读 Ogg 头和最后一页算长度）。单元测试：440 Hz 的 MP3、520 Hz 的立体声 Opus、660 Hz 的 44.1 kHz Vorbis 解码后频率误差在 10 Hz 内，长度对得上；22.05 kHz 的 MP3 被拒绝 |
| 服务 | `cmd/phone-audiod`（`programs/audiod`） | RPC：`play`（音乐是 `track`、`next`、`start_ms`、`dsd`）、`control`（音乐另有 `seek`、`queue`、`options`）、`state`、`volume`、`route`；订阅后收到流事件，按流变化的先后（2026-12-16 起；以前比一帧短的声音的「放完」可能比「在放」先到，[28](28-battery.md) §3）；输出端 `auto` 在有声卡和 `aplay` 时用 ALSA（有 USB 声卡就用 USB 的），否则静音；ALSA 输出端先用 `aplay --dump-hw-params` 和 USB 声卡的 `/proc/asound/cardN/stream0` 问清声卡支持什么，再决定每首歌怎么送（§9.5）。输出端出错（没有声音设备）时时钟不停：混音器、录音、进度照样每 20 ms 走一步，这 20 ms 的声音丢掉；ALSA 输出端同一个设置失败后 10 秒内不再开 `aplay`，写入时直接报上次的原因（`aplay` 自己说的那一行，比如 `audio open error: Invalid argument`），一次写入 2 秒没被收下（声卡被别的程序占着时 `aplay` 等在那里）也算失败，耽误的时间随后补上（混音器和录音一下子走过去，没有声音）；日志只在出错开始、原因变了、恢复（连续写进去一秒）时各记一行，`state` 多返回 `sink_error`（为什么没有声音，好着时没有这一项）。单元测试：假的出错输出端上 50 个节拍录音和音乐各走 1 秒，只记一行日志；卡住 300 ms 的写入之后录音和音乐照样在墙上时钟的位置；假的 `aplay`（打不开声卡、不读输入）上的原因、重试间隔和超时；声卡不收曲目自己的格式时音乐不会走快 |
| 单声道、平衡、语音服务 | `audio/audio.go`、`audio/tts`、`programs/audiod` | 见 §11 |
| 无损与 DSD | `audio/flac`、`audio/tags`、`audio/cue`、`audio/dsd`、`audio/musicfile`、`audio/hifi` | 见 §9 |
| 几个输出的路由策略 | `audio/route`、`programs/audiod/outputs.go`、`usbaudio.go`、`jack.go`、`shell/audioout.go` | 见 §12 |
| UCM 通话路由 | `audio/ucm`、`programs/audiod/ucm.go` | 见 §10。单元测试用假的 alsaucm 记下每次运行的命令：开机第一次启动（经过通话 verb，通话 verb 设不了时）、拨出、免提来回、静音、挂断、两路通话和保持、通话中重启、配置里没有扬声器、只配了放音；真的 `Alsaucm` 对着假的 alsaucm 脚本测参数和报错；audiod 的参数、跟 telephonyd（假的 telephonyd 上通话中重启后接着跟）、换 PCM |
| Shell 接入 | `shell/audio.go`、`shell/music.go` | 系统声音按通话、来电、闹钟状态自动开关；应用能力；后台播放不冻结（`shell/freeze.go`）；音乐库（§9.7）；audiod（重新）起来后，它答应了 Shell 的订阅，Shell 才读输出端，再答了 `state`（这一轮的 run，§4.1），才开要响着的系统声音（[40](40-testing.md) §12.3），给声音跟着上一个 audiod 没了的视频重开声音（§4.1） |
| 共享内存环形缓冲区、模拟麦克风 | `audio/ring.go` | 单元测试：绕回、结束标记、拒绝没封印的 memfd、对端谎报读写位置 |
| fd 传递 | `wire/wire.go`、`rpc.go` | 单元测试：多条带 fd 的消息、解码器预读时 fd 不错配 |
| 语音消息 | `examples/chat-sample` | 录音、存成 Ogg Opus（§4.3）、回放 |
| 音乐应用 | `apps/music` | 曲目列表，按专辑、艺术家、文件夹浏览，每首显示格式；正在播放（进度条、暂停 / 继续、上一首 / 下一首、前后 10 秒、停止、怎么到声卡）；一个列表就是播放队列，无缝接下一首；播放设置（回放增益、DSD 输出）；曲目信息（§9.8） |
| 自测脚本命令 | `shell/headless.go` | `audio <类别>`、`audio paused <类别>`、`audio idle`、`require-audio`、`mic <毫秒>`（定长录音，§3.1；单元测试：录音一打开就是这么长、之后的节拍不再加、是模拟麦克风的前这么多样本，下一段录音照常跟着时钟走，没有 `--sim-mic` 或超过环形缓冲区的 2 秒时拒绝）、`speech-engine stuck`（或 `fail`、`ok`）、`require-sim-speech`（语音引擎卡住、失败、好了，§11；用例结束时还留着的故障由运行器去掉）、`speech-engine pico`、`require-sim-speech pico`、`speech-say <语言> <文字>`、`speech-refused <语言> <文字>`（改用 Pico，没有 Pico 的语音时跳过；经 `speech.say` 说一句，声音在混音器里放完、放出了声音；这一句被拒绝；用例结束时运行器换回模拟的引擎，§11） |
| 设备 | `yocto/meta-phone/recipes-kernel/linux` | 内核配置片段 `phone-sound.cfg`：ALSA（每个内核）；`phone-sound-sim.cfg`：virtio 声卡（只给模拟器） |
| | `phone-audiod.service` | 系统服务；开机自测时让出声卡给自测自己的实例 |
| | `yocto/qemu-selftest.sh` | QEMU 加 virtio 声卡，把设备放出的声音录成 WAV |
| | `yocto/audio-check.py` | 逐段分析录音的主频，认出铃声、闹钟、回铃音等，缺一个就失败；`--plot` 画出 §6 的图 |

自测里和声音有关的断言：

- 拨出时有回铃音，接通后是通话声，挂断后安静。
- 系统来电时响铃声，接听后转为通话声。
- 闹钟到点有闹钟声，关闭后安静。
- 新用例「音乐」：
  - 播放后离开应用，2 秒后进程仍在运行，没有被冻结；
  - 来电时铃声响、音乐暂停；
  - 拒接后音乐自动继续；
  - 回到应用按暂停，界面显示「已暂停」。
- 用例「音乐：无损与 DSD」（§9.9）：FLAC 24/96 按 96 kHz 送声卡；CUE 整轨专辑分成三首、整轨文件不单列，按专辑进去播第一首，不按键就接着放第二、三首；DSF 转成 176.4 kHz PCM。
- 用例「音乐：ALAC、APE、WavPack 和编码过的 DST」（§9.1）：要经 ffmpeg 解的四种各一首样例（「解码示例 …」），每首的进度一路走到快放完，DST 走过 ffmpeg 第一批的 10 秒（2026-12-22 起等待跟着这首自己的声音：先等它放起来，ffmpeg 在解码器的沙箱里起得慢时页面先写「缓冲中…」；再等时钟走动；从那里再等到快放完的那几秒）；之后 audiod 在这个用例里写的日志没有 `not opened`、`ffmpeg:`、`killed at its CPU-time limit`。镜像上放 APE 和 WavPack 时还查跑起来的每个 ffmpeg 以 uid 9901、不带附加组跑，`oom_score_adj` 1000，在 `phone-decoders@` 实例限了任务数的 cgroup 里（2026-12-16，脚本步骤 `decoders`，[17](17-app-sandbox.md) §2）。
- 用例「音乐：电脑经 USB……」：电脑看到的文件夹叫「相册」「视频」「音乐」「文件」，往「音乐」里拷的专辑文件夹原样保留（[27](27-usb-typec.md) §3.1）。

![音乐：正在播放](img/px-app-music.png)

## 6. 设备上的验证

- **内核**：`phone-sound.cfg` 给每个内核打开 ALSA，`phone-sound-sim.cfg` 只给模拟器（qemuarm64）打开 virtio 声卡（`CONFIG_SND_VIRTIO=y`；手机没有这块声卡，一加 6T 的内核在 kario-bsp 里自己加，2026-12-13 以前每个内核都有，[24](24-sku-framework.md) §8.10.2），设备上出现 `/dev/snd/pcmC0D0p`。
- **服务**：`phone-audiod --sink auto` 检测到声卡和 `aplay`，就选择 ALSA 输出（日志：`sink alsa:plughw:0,0`）。声卡打不开时日志里是一行 `phone-audiod: sink alsa:plughw:0,0: aplay plughw:0,0 S16_LE 48000 2: audio open error: Invalid argument: no sound until it plays again`，`state` 里是 `sink_error`；以前每次失败都等一秒，一加 6T 的 chroot 里（[39](39-oneplus-6t.md) §13.4）音乐、语音消息、录音、视频因此慢了 50 倍。
- **QEMU**：`qemu-selftest.sh` 给每个模拟器加 `-audiodev wav` 和 `-device virtio-sound-pci`，把设备放出的声音录成 WAV（`build/selftest/vm<n>/audio.wav`，脚本分段在几个模拟器里同时跑，[40](40-testing.md) §1）。
- **分析**：`make yocto-selftest` 跑完后，`audio-check.py` 把几个模拟器的录音一段接一段地算在一起，逐段（46 ms）取主频，认出每段是哪种系统声音，铃声、闹钟、回铃音、语音消息缺一个就失败。
  - 结果：每次 `make yocto-selftest` 都输出 `AUDIO-CHECK: PASS`，和开机自测同时通过。
  - 语音消息识别到 1.2 秒，只出现在语音消息用例那一段。完整链路是：模拟麦克风 → 共享内存 → 聊天示例 → WAV 文件 → 共享内存 → 混音器 → virtio 声卡 → QEMU 录音。这是录音还录到按 OK 为止时测的；改成定长 1.5 秒（§3.1）以后，2026-12-01 r107 的设备那次听到 5 段、约 1.15 秒，产品那次只有 0.1 秒：回放解出了静音（§4.3）。修好以后在 QEMU 里**未验证**。
  - 模拟麦克风用的是两首示例曲目都不用的频率，并要求至少连续 0.6 秒，否则曲目里的音符会被误认成语音消息。

![设备放出的声音：每 46 ms 一个点，纵轴是主频](img/qemu-audio-tones.png)

图上的事件和自测用例一一对应：

| 时间 | 声音 | 用例 |
|------|------|------|
| 12 秒 | 铃声、提示音 | 聊天示例 VoIP 来电；后台消息横幅 |
| 50 秒 | 450 Hz 回铃音，然后是通话声 | 电话拨出、接通 |
| 52 秒 | 铃声 | SIM 来电 |
| 60 秒 | 880 Hz 闹钟声 | 闹钟到点 |
| 63–70 秒 | 示例曲目（灰点），中间插入铃声 | 音乐播放中来电，铃声响、音乐暂停，拒接后音乐继续 |
| 55、71、80 秒 | 提示音 | 短信、推送消息的横幅 |
| 80 秒 | 铃声 | 推送：聊天示例收到 VoIP 推送，报告来电 |
| 88–89 秒 | 365 / 475 Hz（紫点） | 聊天示例回放刚录的语音消息 |

TCG 模拟下，客户机跟不上实时，声卡数据会断续（欠载）。所以这份录音只用来判断「有没有响、响的是哪种声音」，不评估音质。

## 7. 还没做的

| 内容 | 为什么需要 | 打算 |
|------|------------|------|
| 真实录音设备 | 现在麦克风是模拟的 | 和输出端一样接 ALSA（`arecord`），量产走 PipeWire。QEMU 的 wav 后端不能采集，开发机也没有麦克风，所以这一步要到真机上验证 |
| 耳机按键、锁屏上的播放控制 | 现在只有待机界面的「正在播放」和系统菜单的暂停 / 继续 | 和输出端换 PipeWire 一起做 |
| 真实通话音频 | 真机上通话声由基带和声卡直连，不经过混音器 | 一加 6T：audiod 按 UCM 配置切通话设置（§10），听筒有声（报告 008、009），免提 009 上没声，改法**未上真机**；别的板子由设备配置给它们的 `--ucm-*` |
| 蓝牙的声音、耳机、听筒 / 扬声器真路由 | 真机必备 | 听筒 / 扬声器：一加 6T 上经 UCM（§10：听筒有声，报告 008、009；扬声器 009 上没声，改法**未上真机**）。3.5 毫米耳机和 USB 音频设备：§12（**未上真机**）。蓝牙：媒体、铃声、通知经 A2DP 送到蓝牙耳机（bluez-alsa 的 bluealsa，SBC，§12.5，**未上真机**），这是换 PipeWire 以前的做法；耳机上的通话（HFP、HSP）**未实现**（§12.8 写了要做什么）。打算输出端换成 PipeWire（WirePlumber 只做设备管理，策略仍留在 `phone-audiod`），那时 bluealsa 退出映像 |
| 回声消除 | 免提和 VoIP | WebRTC AEC，放在服务里 |
| 其余音乐解码器（AAC）；MPEG-2 / 2.5 的低采样率 MP3 | 音乐 | AAC 有专利费，走真机的硬件解码器；MP3 只支持 MPEG-1 Layer III（32 / 44.1 / 48 kHz）：go-mp3 解低采样率文件会出错而且不报错，所以直接拒绝 |
| 比特完美时的音量 | 现在比特完美要媒体音量开到最大；不是最大时按原采样率送，但在数字域调音量（不再比特完美，DoP 和原生 DSD 也就改成转 PCM） | 用声卡自己的硬件音量（ALSA 混音器的音量控件，HiBy 等播放器在 USB 独占模式下就这样），要按板子和解码器配 |
| 真的 USB 解码器、DSD 解码器 | DoP、原生 DSD、离散采样率的协商只在单元测试里对着样例文本测过，**未上真机** | 接一台支持 DSD 的 USB 解码器验证（插上就换过去，§12） |
| SACD 光盘镜像的兼容性 | 解析按公开资料写，测试用的镜像是自己的写入器生成的，**没有用真实的光盘镜像验证** | 找几张真实镜像（立体声、多声道、DST）对照修正 |
| DST 压缩帧 | 交给 ffmpeg 的 DST 解码器，我们没有 DST 编码器，测试里只能用「不压缩」的 DST 帧，所以真正压缩过的帧的解码**未验证** | 用真实的 DST 文件或镜像验证 |
| APE 解码 | 交给 ffmpeg。3.99 格式（3.98 以后的编码器都写这种）：用官方编码器 Monkey's Audio 13.50 编出的两个样例在开发机上（ffmpeg 4.2）解回逐样本相同（§9.9）；设备上的 ffmpeg 8.0 **未上真机**。3.98 以前的老格式：13.50 写不出来，只测了手写的文件头，解码**未验证** | 找一个许可清楚、3.98 以前编出的小文件放进测试；在设备上跑这些测试 |
| 封面显示 | 标签里的封面读得出来（`cover` 字段），音乐应用还不显示 | Shell 的图片节点认 `music:` 的封面（`shell/frame.go`、`shell/render.go`） |

## 8. OSS、ALSA、PipeWire 是什么关系

我们没有用 OSS。OSS（Open Sound System）是 2000 年前后的老接口，Linux 2.6 起由 ALSA 取代。**ALSA 至今仍是 Linux 内核里的音频驱动层**，Android 也建在它上面（用的是精简用户库 tinyalsa）。所谓「现代音频架构」，指的是 ALSA 之上那一层：

| 层 | 作用 | 我们现在 | 量产 |
|----|------|----------|------|
| 内核驱动 | 声卡、编解码芯片（SoC 上是 ASoC） | ALSA，QEMU 的 virtio 声卡 | ALSA ASoC，按板子写设备树 |
| 路由配置 | 听筒、扬声器、耳机、通话通路的开关 | 开发机、QEMU 没有（只有一个输出）；一加 6T 上 audiod 经 alsaucm 用声卡的 UCM 配置（§10） | ALSA UCM 配置文件 |
| 声音服务器 | 混音、重采样、蓝牙、低延迟 | phone-audiod 自己混音，`aplay` 输出 | PipeWire（Fedora、Ubuntu、postmarketOS 已默认使用），负责设备、蓝牙（BlueZ）、回声消除模块 |
| 策略 | 谁能发声、谁打断谁、谁能录音 | phone-audiod（§2） | 仍是 phone-audiod；PipeWire 的会话管理器 WirePlumber 只做设备管理 |

所以要现代化，不是把 ALSA 换掉，而是把我们的输出端从 `aplay` 换成 PipeWire（R29），策略层保持不变。


## 9. 无损音乐与 DSD

> 目标是像 HiBy Music 那样的无损播放器：认得常见的无损格式和 DSD，CUE 分轨，曲目按自己的格式送到声卡，一首接一首没有缝。状态：开发机上单元测试 ✓、自测 ✓；DSD 解码器、USB 解码器、真实的 SACD 镜像**未上真机**（§7）。

### 9.1 格式与解码

| 格式 | 文件 | 谁来解 | 说明 |
|------|------|--------|------|
| FLAC | `.flac` | 自己写的纯 Go 解码器（`audio/flac`，按 RFC 9639） | 4–32 位、任意采样率（192 kHz 及以上）、1–8 声道；有 seek 表就按表跳，没有就在帧头之间二分，跳到哪一个样本都准。单元测试：16/44.1、24/96、24/192、单声道、独立声道、只用固定预测、高阶 LPC，和 ffmpeg 的解码逐样本相同；有表、无表的跳转也逐样本相同。开发机上解 1 秒 24/96 立体声白噪声（最难压的信号）用 17 ms |
| WAV | `.wav` | 自己读（`audio/musicfile`、`audio/hifi`） | 8–32 位整数、32 / 64 位浮点、`WAVE_FORMAT_EXTENSIBLE`、超过 4 GB 的 RF64；浮点转成 32 位整数输出（因此不算比特完美） |
| AIFF / AIFF-C | `.aif` `.aiff` `.aifc` | 自己读 | 大端整数、`sowt`（小端）、32 / 64 位浮点 |
| ALAC | `.m4a` `.mp4` | ffmpeg（单独的进程，和 mediad 放视频一样） | MP4 的盒子（时长、采样率、位深、标签）自己读；同一个 `.m4a` 里是 AAC 就拒绝（AAC 有专利费，§7） |
| APE（Monkey's Audio） | `.ape` | ffmpeg | 文件头（3.98 以后和以前两种）、APEv2 标签自己读；3.99 格式的解码用真文件验证过，3.98 以前的只测了文件头 |
| WavPack | `.wv` | ffmpeg | 块头、声道数、标签自己读；WavPack 5 的 DSD 模式不支持 |
| MP3、Ogg Vorbis、Ogg Opus | `.mp3` `.ogg` `.oga` `.opus` | 原有的纯 Go 解码器 | 现在也按原采样率、立体声输出；MP3 按 LAME 头里的编码延迟和补白去头去尾，一张专辑连着放没有缝 |
| DSD | `.dsf` `.dff` | 自己读（`audio/dsd`） | DSF（索尼）和 DSDIFF（飞利浦）；DSD64、128、256 |
| DST | `.dff`（压缩过的）、SACD 镜像 | ffmpeg 的 DST 解码器，帧由我们取出、包成 DSDIFF 交给它 | 每批 10 秒放进内存文件（memfd），批与批之间多带一帧再丢掉它的输出，所以接缝处和连续解码一样；下一批的 ffmpeg 在这一批送出一半时就起（2026-12-22，下文）；ffmpeg 自己把 DSD 转成 PCM，我们再要 176.4 kHz。DST 帧里标明「不压缩」的帧我们直接当 DSD 放（ffmpeg 对这种帧的排布有错） |
| SACD 镜像 | `.iso` | 自己解析（`audio/dsd`） | 见 §9.4 |

ffmpeg 是 LGPL，只作为单独的程序运行；解出 32 位 PCM，16 / 24 位的源只是左移，样本原样保留，所以经 ffmpeg 的格式也能比特完美。这个程序是 audiod 的子进程（2026-12-16 起镜像上是 `phone-decoders@` 实例的，见下），2026-12-15 起和 mediad 的 ffprobe、取视频静帧和放视频的 ffmpeg 一样，只在解码器的沙箱里跑（[17](17-app-sandbox.md) §2：同一个启动器 `phone-sandbox`、同一个策略；从 root 起时换成自己的 uid 9901、新的命名空间，网络是空的；Landlock 只许运行它自己、读库，按名字打不开也写不了任何文件，没有套接字，内存以 1 GiB 为上限）。audiod 2026-12-15 起以自己的用户 phone-audiod 跑（[17](17-app-sandbox.md) §5.8），启动器不是 root 换不了 uid、建不了命名空间：ffmpeg 以 phone-audiod 跑，带着它的组（`audio`），audiod 的文件和声卡的节点只靠 Landlock 挡着（Landlock ABI 6 起它也给 audiod 发不了信号）。2026-12-16 起镜像上不再这样：audiod 在 ffmpeg 的位置上跑 `phone-decode`，`phone-decoders.socket` 给这个连接起的 root 实例经同一个启动器、同一个策略起 ffmpeg，又是 uid 9901、没有附加组、自己的命名空间，`oom_score_adj` 1000，实例的任务最多 64 个；解出来的 PCM 照旧直接写进 audiod 的管道，退出码、被杀和到 CPU 时间上限的报告照旧（[17](17-app-sandbox.md) §2「谁起的解码器都一样关着」，**未上真机**）。audiod 启动时在自己的安装前缀里找启动器和这个套接字（`decoder.Find`），记一行 `phone-audiod: decoders: ffmpeg (hi-fi): …`（写法见 [17](17-app-sandbox.md) §2；2026-12-16 以前是 `… runs through …`，找不到时 root 记 `… does not run as root unconfined`，不是 root 记 `… runs unconfined`）；以 root 运行却找不到它，要 ffmpeg 解的曲目打不开（`decoder.ErrUnconfined`），不启动 ffmpeg，日志里打不开的原因是 `ffmpeg does not run as root unconfined (no phone-sandbox)`。它读的东西经 FFmpeg 的 `fd` 协议交给它（`-fd 3 -i fd:`，FFmpeg 6.0 起有）：曲目的文件、一批 DST 的 memfd，每次运行 audiod 都重新打开一次（`decoder.Input`），从头读、跳转都不动 audiod 自己的读写位置（audiod 按名字读不了的文件用交来的那个描述、倒回开头，一次只跑一个 ffmpeg：[17](17-app-sandbox.md) §2）。CPU 时间的上限按它要解的声音的长度，规则和放视频的一样（`decodeCPU`：跟得上声音的解码器在每个核上都用满这么长的时间，再加 30 秒；audiod 没有 `--timeout-scale`）：ALAC、APE、WavPack 按整个文件的长度（CUE 整轨里下一首接着用同一个 ffmpeg），DST 按一批的长度（10 秒多一帧）；一首 4 分钟的曲子在 8 个核上是 32 分 30 秒。ffmpeg 只领先声卡几秒（§9.6），流暂停时它堵在管道上，不占 CPU；不知道长度的文件（文件头里没有帧数）不设上限，它只活到流关掉。被内核在这个上限杀掉的 ffmpeg 报 `ffmpeg killed at its CPU-time limit (…)`（`decoder.ErrCPU`），曲目在那里结束，是流里最后一首时这就是流停下的原因（`Stream.Err`），audiod 不论直通声卡还是经混音都记一行 `music stopped: …`（`Stream.OnFail`）；以前被杀的 ffmpeg 只要输出过东西就当成曲子放完了。跳转和关流现在立刻杀掉正在跑的 ffmpeg：以前要等它的下一次输出或者它自己退出，一个在构造过的文件上空转、什么都不输出的 ffmpeg 会一直卡住跳转、关流和 audiod 的混音器。测试（都在改之前失败）：`programs/audiod/decoders_test.go` 的 `TestHiFiThroughTheLauncher`（放一首 APE，开头和跳转后的 ffmpeg 都经记录的启动器，策略是解码器的、CPU 时间按曲子的长度，文件经 `fd` 协议）、`TestHiFiNotUnconfinedAsRoot`（root 没有启动器：打不开、不启动 ffmpeg、日志里写明原因）；`audio/hifi/decoders_test.go` 的 `TestDSTThroughTheLauncher`（每批 DST 和跳转后都经启动器，CPU 时间是一批的，读的是 memfd）、`TestFFmpegConfined`（系统的 ffmpeg 在真的启动器里照样逐样本解 ALAC、WavPack、APE、DST，跳转后也一样；有 seccomp、`no_new_privs` 和 CPU 时间的上限，root 时是 uid 9901、自己的网络命名空间）、`TestFFmpegKilledAtItsCPULimit`、`TestFFmpegStopped`。构建机上（FFmpeg 6.1，Landlock）不是 root 时全部通过；在用户命名空间里当 root 跑（映射了 uid 9901）也全部通过，包括 ffmpeg 是它 pid 命名空间的 1 号进程时到 CPU 上限被杀的报告。QEMU 上（2026-12-15）audiod 启动时记 `phone-audiod: decoders: ffmpeg (hi-fi) runs through /usr/lib/phone/bin/phone-sandbox`，自测的「音乐：无损与 DSD」通过，开发机的自测（cirun）也通过；这个用例放的 FLAC、CUE+FLAC、DSF 都由 Go 解，不启动 ffmpeg。经 ffmpeg 的四种由它旁边的「音乐：ALAC、APE、WavPack 和编码过的 DST」放（2026-12-15）：样例音乐（`audio/testdata`）里加了 ALAC 16/44.1（M4A，5 秒）、APE 16/44.1（6 秒）、WavPack 16/48（7 秒）各一首，开头 0.1 秒 1 kHz 的嘀声，后面是数字静音，没有标签（列表里的名字是文件名「解码示例 …」，排在「示例音 …」后面）；还有一首 27.3 秒的 DFF，帧都是编码过的 DST（`dsdtest.DSTFrame`：每个声道按 8 位以前的那一位预测、一个概率，DSD 的静音一帧 76 字节；仓库里是文件头和一帧，`scripts/stage.sh` 拼成 2048 帧）；一共多了 31 KB。用例放每一首，进度走到快放完（DST 走过 ffmpeg 第一批的 10 秒，后面是另一个 ffmpeg），然后 audiod 在这个用例里写的日志不能有 `not opened`、`ffmpeg:`、`killed at its CPU-time limit`（脚本步骤 `no-log`：读服务在运行目录里的日志，只看用例开始以后写的，日志不在也算失败）。QEMU 上（root，镜像的 FFmpeg 8.0，沙箱）通过，这个用例 29 秒；开发机的自测（cirun）也通过。镜像里解码器找的启动器换成一个没有的名字（解码器看来前缀里就没有 phone-sandbox；整个拿掉它 Shell 就起不了应用）以后，这个用例失败：第一首 ALAC 就没放起来（`wait 播放中` 超时），正在播放页写「无法播放：ALAC: ffmpeg does not run as root unconfined (no phone-sandbox)」，audiod 的日志里是 `decoders: no phone-sandbox in the install prefix: …` 和 `music … not opened: ffmpeg does not run as root unconfined (no phone-sandbox)`；同一个镜像上「音乐：无损与 DSD」照样通过。2026-12-15 起混音的路径上 audiod 也记流中途的解码错误：一首因为错误（不是放完）停下时 `hifi.Stream` 的 `OnFail` 告诉 audiod，直通和经混音都一样，audiod 记 `music stopped: …`；经混音、队列里还有下一首时跳过出错的这一首放下一首，这一行末尾加 `; the next track plays`；直通声卡时整个流在那里停下（队列里的下一首也不放，和以前一样）。以前 `Stream.Err` 只在直通声卡时记，经混音时队列里还有下一首错误就被丢掉，所以 `ffmpeg:` 和 CPU 时间上限这两条只在直通时管用；现在两条路上都管用，进度走到快放完照样查。读不了的文件（CUE 的下一个文件）只记 `cannot read the file: …`，不带路径（和打不开时一样，路径是用户给文件夹和歌起的名字）。测试：`audio/hifi/decoders_test.go` 的 `TestTrackFailureTold`（第一首的 ffmpeg 出错、后面排着一首：经混音只告诉一次、下一首照放 1 kHz、`Err` 是空的；没有下一首或直通声卡时只告诉一次、流停下，`Err` 是这个错误），`programs/audiod/decoders_test.go` 的 `TestMusicFailureLogged`（经混音带下一首、经混音最后一首、直通声卡三种各记一行 `music stopped: ffmpeg: …`；经混音的两种改之前失败）和 `TestMusicStopReasonHasNoPath`。排着的下一首（`Stream.Queue`）在后台打开；打不开的（文件读不了、文件头不是音乐、以 root 运行却没有 phone-sandbox 时要 ffmpeg 解的格式）以前被悄悄丢掉：流放完当前这首就结束，audiod 的日志里什么都没有。2026-12-15 起流走到它时 `hifi.Stream` 的 `OnOpenFail` 把它的 spec 和原因告诉 audiod，直通和经混音都一样，audiod 和第一首打不开时一样记一行 `phone-audiod: <应用>: music <ref> not opened: <原因>`：按 Shell 给的 ref 指这首，原因只记种类（`openRefusal`），不带路径。没有借 `OnFail`：它说的是放着放着出错停下的一首，这里前一首是放完的、下一首没开始，`next` 哪种意思都不对；而且打开的错误里有文件名（`musicfile.Probe` 的 `<文件名>: …`），`stopReason` 只去掉 `*fs.PathError` 的路径，去不掉它，得按打开的规则、用这首的 ref 记。听到的不变：流在前一首放完处结束，`Err` 不变。音乐应用在流结束后自己放下一首，同样打不开时那一行的应用、ref、原因都相同，一分钟内不再记，所以还是一行（以前只有这一行，而且只在应用自己重放又打不开时才有）。自测「音乐：ALAC、APE、WavPack 和编码过的 DST」的 `no-log phone-audiod not opened` 也管这一行，但只在流走到排着的那首时；这个用例每首都在放完前换，走不到。ffmpeg 一启动就出错的（替身 ffmpeg 报 `Invalid data found when processing input`）算打开了：流走到它时第一次读出错，照上面记 `music stopped: ffmpeg: …`，以前也是这样。流该不该跳过打不开的这首、接着放后面一首不在这次范围里：`hifi.Stream` 只排一首，后面的由应用排；音乐应用自己重放它一次，又失败就停下，显示「无法播放」。测试（打不开的几种改之前失败）：`audio/hifi/decoders_test.go` 的 `TestQueuedTrackNotOpenedTold`（排着的文件不存在、以 root 没有 phone-sandbox 的 APE：经混音和直通都只经 `OnOpenFail` 告诉一次、带着它的 spec，前一首放完、流结束、`Err` 是空的；替身 ffmpeg 一启动就出错的 APE：只经 `OnFail` 告诉一次，改之前也通过），`programs/audiod/decoders_test.go` 的 `TestQueuedTrackNotOpenedLogged`（文件不存在、ffmpeg 被拒、文件头不是音乐，经混音和直通各记一行 `music 5e6f7a8b not opened: …`，日志里没有文件夹名和文件名；之后自己放这首又打不开，不再记）。**未上真机**。单元测试：`TestCodedDSTFrames`（编码过的帧经 ffmpeg 解出的和原样的 DSD 逐字节相同，经 hifi 放出 1 kHz）、`TestCodecSamples`（四首样例的格式和长度，经 ffmpeg 逐样本是生成的信号）。**未上真机**。audiod 有了自己的用户以后（2026-12-15，[17](17-app-sandbox.md) §5.8），QEMU 的服务路径测试以 phone-audiod 照 audiod 的样子起 ffmpeg（phone-sandbox、同一个策略和参数、输入当 fd 3），它解出示例视频的声音（5760000 字节的 PCM），按名字打开同一个文件被 Landlock 拒；同一次开机里无界面的 Shell 经单元的 audiod（phone-audiod）跑「音乐：无损与 DSD」也通过。构建机上不是 root 时 `TestFFmpegConfined` 照样逐样本解 ALAC、WavPack、APE、DST。单元测试：24 位 WAV 编成 ALAC、WavPack 后经 ffmpeg 解回，逐样本相同，跳转后也相同。ffmpeg 没有 APE 编码器，APE 的样例是官方编码器 Monkey's Audio 13.50（BSD-3-Clause，在开发机上从源码编，不进仓库也不进镜像）编的，信号由测试代码生成：16/44.1 的 0.3 秒（16 KB）、24/192 的 0.4 秒（55 KB，两个 APE 帧），都是 3.99 格式（`audio/hifi/testdata`，怎么做的写在同一目录的 `README.md`）；经 ffmpeg 解回和生成的信号逐样本相同，从头放、跳转后（包括跳到 APE 帧边界前和第二个 APE 帧里）都相同。设备上的 ffmpeg 只打开需要的解码器和解复用器（`yocto/kas/phone-qemuarm64.yml`）：视频原有的 VP8、VP9、Opus、Vorbis、PNG，加上 ALAC、APE、WavPack、DST，MOV（MP4 / M4A）、APE、WV、IFF（DSDIFF）解复用器，输出 32 位 PCM。OE-core 的 ffmpeg 8.0 带层里的一个补丁（`yocto/meta-phone/recipes-multimedia/ffmpeg/`，上游 FFmpeg 8.1 的修复）：它的 Opus 解析器拒收 Matroska / WebM 文件末尾的空刷新，每次正常解完都报一行 “Error parsing Opus packet header.”，这行进了 mediad 的日志和失败记录。主机上用同一份源码加和不加补丁解示例视频验证过；镜像里的效果**未验证**（没跑 QEMU）。这几种都没有专利费：ALAC 由苹果以 Apache 2.0 开源，APE、WavPack 免费；DST 是 MPEG-4 的一部分，相关专利是 2000 年前后申请的，量产前要法务再确认。

**不等还没解出声音的 ffmpeg**（2026-12-22，wt-hifiprogressload；**未上真机**）：以前 audiod 的混音器（`Mix` 拿着混音器的锁调 `FillStereo`）和直通声卡（`Out`）在 ffmpeg 还什么都没解出来时就等它。ffmpeg 在解码器的沙箱里起来（`phone-decode`、`phone-decoders@` 实例、`phone-sandbox`）在忙的机器上要好几秒，这几秒里 audiod 的播放循环、别的所有声音（铃声、提示音、读屏）和每个要读流位置的请求（`audio.state`：音乐应用每秒一次的进度、自测的 `audio` 步骤）都跟着停住；音乐应用的时钟不走，下面写着「播放中」，然后一下跳过去；一个卡住不出声的解码器能一直拖到 systemd 的看门狗（60 秒）。发布链 r152 的 QEMU 自测里「音乐：ALAC、APE、WavPack 和编码过的 DST」4 次失败 2 次就是这样（构建机负载 95–100%，第二次运行都过了）：`audio media` 等了 8–9 秒才回来，时钟从 0:02 直接跳过了要等的快放完那几秒。`hifi.decodeCPU` 的上限和重启 ffmpeg 都没有参与：日志里没有被杀的行，APE 和 WavPack 两次 `decoders` 都列出的那个 ffmpeg 是上一个流排着的 DST 的，不是重启。现在 audiod 放的流是 `Live` 的（`hifi.Stream.Live`）：解码进程还没解出东西时不等它，混音路放静音，直通声卡这一拍什么都不写，曲目的位置停在声音所在处，流的状态里 `buffering` 为真（`audio.Stream`；`Stream.Buffering`：现在再读就要等解码器）；解出来以后接着放，一个样本都不丢。音乐应用在正在播放页上把「播放中」换成「缓冲中…」，时钟停在声音所在处（播放的回答和之后的状态里都看 `buffering`）。不是 audiod 的读者（`hifi` 自己的测试）照旧等。DST 每 10 秒一批、每批另起一个 ffmpeg，预读的 48 块在 176.4 kHz 下只有 1.1 秒左右，比沙箱里的 ffmpeg 在忙的手机上起来要的时间短；2026-12-22 起下一批的 ffmpeg 提前起，批与批之间不再缓冲（下一段）。测试（改之前都失败）：`audio/hifi/decoders_test.go` 的 `TestLiveStreamDoesNotWaitForFFmpeg`（替身 ffmpeg 先 1 秒什么都不给，给了一块又停 1 秒：经混音和直通，每一拍都不到半秒回来，开头是静音、位置 0、在缓冲，停在第一块末尾时也在缓冲，最后放到曲子的长度，直通声卡收到的字节和替身给的一样；改之前第一拍等了 1.0 秒），`programs/audiod/decoders_test.go` 的 `TestMusicDoesNotWaitForFFmpeg`（替身先等 2 秒：经混音和直通，播放循环的一拍和 `State` 都立刻回来，音乐在放、位置 0、在缓冲，然后放完；改之前一拍等了 2.0 秒），`apps/music/play_test.go` 的 `TestBufferingShown`（播放的回答和之后的状态说在缓冲时页面写「缓冲中…」、时钟在声音所在处，声音接着放时写「播放中」，暂停了写「已暂停」）。`TestMusicFailureLogged` 改成按时间等流结束（替身 ffmpeg 出错以前，播放循环的 500 拍现在一下就走完了）。

**DST 的下一批提前起**（2026-12-22，wt-dstbatchahead；**未上真机**）：以前 DST 下一批的 ffmpeg 要等这一批全解完、送进预读以后才起，这时预读只剩 1.1 秒左右（48 块，每块 4096 帧，176.4 kHz；DSD64 和 DSD128 都解成 176.4 kHz，所以一样长），ffmpeg 在解码器的沙箱里起得比这慢，流在每个接缝处就缓冲一下（音乐应用写「缓冲中…」），每 10 秒停一次。现在每批的 ffmpeg 先送进自己的小缓冲（一块），`hifi` 的 `dstPCM.decode` 按顺序把当前这批的块转进流的预读；这批转出一半时就做好下一批的内存文件、起下一批的 ffmpeg，它解出头几块就被管道堵住，不再占 CPU，等这批转完再转它的。下一批因此有大约 6 秒（半批 5 秒加预读 1.1 秒）起来，这批放完时它的声音已经在了。同时最多多一个 ffmpeg；每个 ffmpeg 的 CPU 上限（`hifi.decodeCPU`，一批的长度）和解码器沙箱的限制都不变；流停止、跳转、换曲目时提前起的那个和当前这个一起被杀掉，等它退出以后才返回。每批照旧早一帧开始、丢掉那一帧的输出、按帧数截住，所以接缝还是逐样本准确的；下一批的 ffmpeg 出错时，流照旧把这一批放完，在下一批开头停下，报 ffmpeg 的错。构建机上量的（`phone-sandbox` 里的 ffmpeg 6.1，编码过的 DST，测试进程和 ffmpeg 钉在 4 个 CPU 上，每种 6 次）：一批从做内存文件到第一块，空闲时 50–95 毫秒，每个 CPU 上另有 2 个忙循环时 0.1–0.27 秒，4 个时 0.16–0.48 秒；一批 10 秒全解完，空闲时 1.2–2.8 秒，4 个忙循环时 3.9–17.5 秒（DSD128 和 DSD64 六声道最慢的几次比实时还慢，那是解码本身跟不上，和接缝无关）。手机上还要经 `phone-decode` 和 `phone-decoders@` 实例，CPU 也弱，起来要好几秒，所以提前量取半批，不按构建机的数。测试（改之前都失败）：`audio/hifi/decoders_test.go` 的 `TestDSTBatchesWithoutGap`（替身 ffmpeg 每批先等 2 秒，三批按实时连放，经混音和直通声卡，第一次出声以后一拍也不缓冲；直通声卡收到的每个 PCM 帧按顺序只出现一次，跨两个接缝；每批只起一次 ffmpeg；改之前在第一个接缝处缓冲）、`TestDSTNextBatchStartsEarly`（下一批的 ffmpeg 起的时候这批还剩不止 2 秒，只有它和当前这个在跑；跳转或停止以后两个进程都不在了；改之前起的时候只剩 1 秒左右）、`TestDSTNextBatchFails`（下一批的 ffmpeg 出错：这批不缓冲地放到最后一个样本，然后流停下、报 ffmpeg 的错；改之前在接缝处先缓冲）。

### 9.2 标签

`audio/tags` 读 Vorbis 注释（FLAC、Ogg）、ID3v2.2 / 2.3 / 2.4（MP3，WAV、AIFF、DSF、DFF 里的 ID3 块；非同步化、扩展头、v2.4 的数据长度标志都处理）、ID3v1、APEv2（APE、WavPack），MP4 的 iTunes 标签盒子在 `audio/musicfile` 里读。取的字段：标题、艺术家、专辑、专辑艺术家、音轨号 / 总数、碟号 / 总数、流派、年份、作曲、回放增益（曲目 / 专辑的增益和峰值，Opus 的 `R128_*_GAIN`）、内嵌 CUE（FLAC、APE 的 `CUESHEET`）、封面（是否有、MIME，图片数据按需读）。编码：ID3 标为 Latin-1 的文字其实常是 GBK 或 UTF-8，按「是合法 UTF-8 就当 UTF-8，像 GBK 中文就当 GBK，否则 Latin-1」读。单元测试覆盖每种标签，另有一个用 ffmpeg 写的 ID3v2.4 对照。

### 9.3 CUE 分轨

`audio/cue` 读 `FILE`、`TRACK`、`INDEX 00 / 01`、`TITLE`、`PERFORMER`、`SONGWRITER`、`ISRC`、`CATALOG`、`REM GENRE / DATE / DISCNUMBER / REPLAYGAIN_*`；编码认 UTF-8（带不带 BOM）、UTF-16（带 BOM）、GBK（GB 18030）。

- **分界**：一首从自己的 `INDEX 01` 放到下一首的 `INDEX 01`，前奏间隙（`INDEX 00` 到 `01`）归上一首（foobar2000 的默认做法），所以相邻两首首尾相接，不重不漏。
- **多文件**：一首可以跨文件（上一首的文件放完，再放下一个文件开头到这一首的 `INDEX 01`），EAC 两种写法（间隙写在下一个文件开头，或写在上一个文件末尾）都对。
- **找文件**：`FILE` 写的名字找不到时，依次试大小写不同的同名文件、同名换了扩展名的（整轨抓成 WAV 后转成了 FLAC / APE）、和 CUE 同名的音频文件。名字里有 `..` 或绝对路径就拒绝，CUE 只能指向自己所在的文件夹。
- **整轨文件不单列**：曲库里不再单独列出 CUE 用到的文件。
- **无缝**：同一个整轨文件里的下一首不另开解码器，直接接过上一首的解码器接着读（APE 也不用重启 ffmpeg），单元测试里三首连放和整轨文件逐样本相同；APE 整轨（Monkey's Audio 编的样例）三首连放也逐样本相同，全程只起一次 ffmpeg。

### 9.4 DSD 与 SACD

- **DSF**：按 4096 字节一块、各声道轮流的布局读，最低位在前的字节翻过来。**DSDIFF**：`FRM8` 里的 `PROP`（采样率、声道、压缩方式）、`DSD ` 或 `DST ` 块，`DSTI` 帧索引（先核对再用，没有就沿着块头走），`DIIN` 里的标题和艺术家，非标准的 `ID3 ` 块。
- **SACD 镜像**：Scarlet Book 规范不公开，解析按公开资料自己写，没有参考任何 GPL 代码（如 sacd-ripper）。第 510 扇区的主目录 `SACDMTOC`（专辑信息、立体声区和多声道区目录在哪），511 扇区的 `SACDText`（专辑名、艺术家），区目录 `TWOCHTOC` / `MULCHTOC`（采样率、帧格式 DST / 不压缩 DSD、声道数、扬声器布局、曲目数），后面几个扇区里的 `SACDTRL1`（每首的起始扇区和扇区数）、`SACDTRL2`（起始时间和时长，75 帧一秒）、`SACDTTxt`（每首的标题和演唱者，按区声明的字符集：ISO 8859-1、Shift-JIS、KS C 5601、GB 2312、Big5）。音频扇区：头字节、包信息（帧起点、数据类型、长度）、每个在本扇区开始的帧的时间码，然后是包；音频包连起来就是帧（不压缩 DSD 每声道 4704 字节，按字节交错；DST 是一个编码帧）。按时间码取一首的帧，跳转先按比例估扇区再往回退。
- **区的选择**：有立体声区就放立体声区；只有多声道区时放多声道区，混成立体声（中置、环绕各 −3 dB，去掉低音声道）。
- **测试镜像**由测试里自己的写入器生成（`audio/dsd/dsdtest`，立体声不压缩 + 多声道 DST，GB 2312 文字），因此只证明读写两边一致，**与真实光盘镜像的兼容性未验证**（§7）。
- **转 PCM**（`audio/dsd` 的 `Decimator`）：一个 Kaiser 窗 sinc 低通 FIR（阻带约 80 dB），只在输出采样点上算；输入是 1 位，所以滤波器里每个字节查一次表（表里是这 8 个抽头对 256 种字节取值的和）。DSD64 → 176.4 kHz：512 抽头，−6 dB 在 37 kHz；→ 88.2 kHz：1024 抽头，−6 dB 在 28 kHz；DSD128 / 256 抽头按倍数增加，形状不变。DSD 的 0 dB（50 % 调制）对应 PCM 的 −6 dBFS，不额外加增益，不会削波。单元测试：DSD64 / 128 / 256 的 1 kHz 测试音转换后到 20 kHz 的信噪比都在 70 dB 以上，电平误差 0.3 dB 以内，空闲码转出来是静音。开发机上（Xeon E5-2670 v3）1 秒立体声 DSD64 转 176.4 kHz 用 28 ms；手机上的开销**未上真机测**，DSD256 要四倍。
- **DoP**（`audio/dsd`）：每个 24 位样本低两字节装本声道 16 个 DSD 位（先到的在高位），最高字节是轮换的标记 0x05 / 0xFA；DSD64 用 176.4 kHz，DSD128 用 352.8 kHz。**原生 DSD**：ALSA 的 `DSD_U8`、`DSD_U16_LE/BE`、`DSD_U32_LE/BE`，每帧装各声道 1 / 2 / 4 个字节，先到的字节在高位。这两种打包都有单元测试（标记交替、跨调用保持、字节顺序）。

### 9.5 送到声卡：比特完美、DoP、原生 DSD

只有一路音乐在响、一秒内没有别的声音要混时，audiod 不经混音器，按这首歌的格式打开声卡（`aplay` 换成这首歌的格式、采样率、声道数），每 20 ms 写一份；通知音、铃声一来就回到 48 kHz 立体声的混音器，一秒后再切回去（换的时候声卡缓冲里约 0.2 秒的声音会丢掉；开始播放时也有这么多延迟）。怎么送由 `hifi.Negotiate` 决定，输入是曲目的格式、声卡支持什么（`aplay --dump-hw-params` 的格式、声道、采样率范围；USB 声卡用 `/proc/asound/cardN/stream0` 里每个备用设置的精确采样率）、总增益（媒体音量 × 回放增益）和 DSD 设置：

| 曲目 | 条件 | 怎么送 |
|------|------|--------|
| PCM（FLAC、WAV、ALAC…） | 声卡支持这个采样率 | 原采样率；容器按「刚好装下」挑（16 位用 S16_LE，24 位用 S24_3LE，没有就放进 S32_LE 的高位，样本不变）；单声道复制成两路；总增益正好是 1、不是浮点源时标为比特完美 |
| PCM | 总增益不是 1 | 原采样率，在 32 位里调音量，16 / 24 位输出加 TPDF 抖动，不再比特完美 |
| PCM | 声卡不支持这个采样率（比如 USB 解码器没有 88.2 kHz） | 回混音器，重采样到 48 kHz |
| DSD | 增益为 1、不多于两声道、ALSA 提供原生 DSD 格式 | 原生 DSD（设置为「能原生就原生」时） |
| DSD | 增益为 1、用户选了 DoP、声卡支持 DSD 采样率 / 16 的 24 位 PCM | DoP |
| DSD | 其他情况（调了音量、多声道、选了 PCM） | 转成 176.4 kHz（不支持就 88.2 kHz）PCM；都不行就回混音器 |
| DST | — | ffmpeg 解出的 176.4 kHz PCM，按 PCM 走（不算比特完美） |

- 一首放完接的下一首格式相同，就在同一个 `aplay` 里接着写（没有缝）；格式不同就重新打开声卡（有一个很短的停顿，比特完美的播放器都这样）。
- DoP 不能自动打开：不认 DoP 的解码器会把它放成很响的噪声，所以是用户在「播放设置」里选的；原生 DSD 只在驱动明说支持时用。
- USB 声卡（`/proc/asound/cardN/stream0` 里有放音接口）是 §12 的一个输出，插上就放媒体，用自己的 aplay，按自己的 `stream0` 协商。
- 比特完美要媒体音量开到最大；有自己音量控件的 USB 设备除外：媒体音量调它的硬件音量，样本不动（§12.4）。板载声卡的硬件音量**未实现**（§7）。
- 模拟器的 virtio 声卡没有 DSD，开发机没有声卡（输出端是 null，什么都收，所以开发机自测看到的是「什么都支持」时的选择）。协商规则有单元测试（QEMU 式的声卡、带 DSD 备用设置的 USB 解码器样例、null），**DoP、原生 DSD 在真解码器上未上真机**。

### 9.6 无缝播放与回放增益

- 应用开始播一首时带上下一首（`next`），audiod 立刻在后台打开它（ffmpeg 的格式也提前开始解码，预读几秒）；这一首读完，同一次读取里就接着读下一首，流的 `media` 变成下一首，应用再排下一首。同一个整轨文件里的下一首直接接过解码器（§9.3）。
- 混音器那条路（有别的声音时）也一样接，重采样器不清空。
- 回放增益由应用选「按曲目 / 按专辑 / 关」，Shell 从索引里取对应的增益（没有就用另一种），按峰值限制不让它削波，audiod 在两条路上都按它调。

### 9.7 音乐库

- 音乐放在 `media/music` 里，文件夹保留（从电脑拷进来的专辑文件夹还是一个文件夹，[27](27-usb-typec.md) §3.1）。最多 8 层，跳过以点开头的名字和符号链接。电脑那一侧的列出、读、建文件夹、拷入都在库的 `os.Root` 里，到不了库外。拷入的文件落盘以后才改名；拷到一半时崩溃或断电留下的临时文件（`.copy-` 开头）在 Shell 下次打开音乐库时删掉（[27](27-usb-typec.md) §3.1）。
- 索引在内存里，每次列曲库时按文件大小和修改时间刷新，只读文件头（`audio/musicfile`），MP3 也不再整个解一遍来算时长；CUE 在它的文件夹或用到的文件变了时重读。
- 排序：文件夹、专辑、碟号、音轨号。没有专辑名的曲目归到「本机音乐」。

### 9.8 音乐应用

- 首页是全部曲目，每首显示艺术家和格式（「FLAC 24/96」「DSF DSD64」「SACD DSD64」）；按 `a` 进专辑、`r` 进艺术家、`f` 进文件夹、`g` 进播放设置（选项菜单里都有）。专辑页显示专辑艺术家和最高规格（「SACD」「24/96」），曲目按碟号、音轨号排。
- 从哪个列表点的，这个列表就是播放队列，放完一首无缝接下一首。
- 正在播放：标题、艺术家 · 专辑、状态、格式和怎么到声卡（「比特完美 · 96 kHz」「DoP（PCM 承载 DSD）送到声卡」「DSD 转成 PCM · 176.4 kHz」「和系统声音一起混音（48 kHz）」），进度条；`p` 播放 / 暂停，`←` `→` 上一首 / 下一首，`b` `f` 后退 / 快进 10 秒，`i` 曲目信息，`s` 停止。
- 播放设置：回放增益（关 / 按曲目 / 按专辑）、DSD 输出（能原生就原生 / DoP / 一律 PCM），存在应用的数据目录里。两行都是选项行（[22](22-developer-api.md) §9.7）：副标题写着现在的值，OK 在行旁边列出这几个值，← → 一步换一个（到头接回另一头）；选了马上存下，正在放时也交给 audiod（`audio.control`）。
- 回到前台时重新读曲库，电脑刚拷进来的音乐马上出现。

### 9.9 测试

| 内容 | 在哪 | 结果 |
|------|------|------|
| FLAC 解码 | `audio/flac` 单元测试 | 和 ffmpeg 逐样本相同（7 种编码参数），跳转准 |
| 文件头、时长、标签 | `audio/musicfile`、`audio/tags` 单元测试 | 用 ffmpeg 生成的 FLAC 24/96、WAV 16 / 24 / 32 / 浮点、AIFF、ALAC、WavPack、MP3、Vorbis、Opus，无损格式时长精确到样本；APE：Monkey's Audio 13.50 编出的 3.99 格式样例（16/44.1、24/192，帧数精确到样本，APEv2 标签），3.98 以前的格式只有手写的头（3.97、3.92、3.80 两种压缩级别，对应三种 APE 帧长） |
| CUE | `audio/cue`、`audio/musicfile` 单元测试 | UTF-8、带 BOM、GBK、UTF-16，多文件两种写法，找文件的退路，拒绝出文件夹的路径 |
| DSD、SACD | `audio/dsd` 单元测试 | DSF、DSDIFF（不压缩 / DST，带不带索引）、SACD 镜像（立体声 + 多声道 DST，GB 2312 文字，跳转）、转 PCM 的信噪比和电平、DoP、原生 DSD 打包；DST 包装交给 ffmpeg 后帧数对 |
| 播放、无缝、输出 | `audio/hifi` 单元测试 | 24 位 WAV 比特完美原样输出；CUE 三首连放和整轨逐样本相同、解码器接力；换格式时重新协商；SACD 两首连放；DST 区不压缩的帧按 DSD 放；ALAC、WavPack 经 ffmpeg 无损；APE 样例经 ffmpeg 解出的每个样本都等于生成的信号（从头、跳转、跨 APE 帧），作 CUE 整轨时三首连放和整轨相同、只起一次 ffmpeg，单放第二首（从 CD 帧上开始，不是整微秒）也相同；DST 分批和接缝的帧数，下一批的 ffmpeg 提前起（每批起 2 秒的替身下三批连放不缓冲、接缝逐样本，跳转和停止时一起结束，下一批出错时在那一批开头停）；协商规则；48 kHz 混音路的频率、电平和回放增益；重采样器阻带 |
| 混音器 | `audio` 单元测试 | 立体声、排队换曲的事件、交出 / 收回 |
| 自测 | `shell/selftest.script` 的「音乐：无损与 DSD」 | 开发机 ✓：样例音乐（`audio/testdata`：FLAC 24/96、GBK 的 CUE + 整轨 FLAC、DSF 的头和一个周期，`scripts/stage.sh` 拼成 4.6 秒的 DSD64）；FLAC 24/96 显示「96 kHz 原采样率输出」（开发机音量不是最大），专辑的三首自动接着放，DSF 显示「DSD 转成 PCM · 176.4 kHz」 |
| 自测 | `shell/selftest.script` 的「音乐：ALAC、APE、WavPack 和编码过的 DST」 | 开发机 ✓（cirun）、QEMU ✓（2026-12-15）：四首样例（§9.1）经沙箱里的 ffmpeg 放到快完，audiod 的日志里没有打不开、ffmpeg 出错、到了 CPU 时间上限被杀的行；解码器找不到 phone-sandbox 的镜像上失败；2026-12-16 起镜像上还查 APE、WavPack 的 ffmpeg 的用户、组、OOM 分数和实例的 cgroup（QEMU ✓ 2026-12-16，[17](17-app-sandbox.md) §2）；2026-12-22 起每首的等待跟着它自己的声音（放起来、时钟走动、快放完），QEMU ✓（2026-12-22，wt-hifiprogressload：只跑这个用例，模拟器钉在构建机的两个 CPU 上，开机以后每个 CPU 上另有 4 个忙循环，5 次都过，`audio media` 至多 0.4 秒回来；旧代码这样跑 6 次也都过，可 APE、WavPack、DST 每首的 `audio media` 或开始播放要等 4.7–10.3 秒） |
| 设备 | — | **未上真机**：没有接 USB 解码器、DSD 解码器，没有真实的 SACD 镜像和 DST 文件；经 ffmpeg 的测试（ALAC、APE、WavPack）只在开发机的 ffmpeg 上跑过 |

## 10. 通话的声音路由：ALSA UCM（一加 6T）

> 状态：单元测试 ✓，`scripts/yocto-check.py --layer`（kario-bsp 的两个层）✓。一加 6T 上：接通后换到 `Voice Call` + `Earpiece` + `Mic`，听筒有声（报告 008）；开机后的第一通 009 上也有声。免提 009 上没外放，改法（下面「6T 的配置里缺的」）在 011 的镜像里，**未上真机**；通话中重启 audiod、引导序列设的音量报告里没有写。静音 019b 上坏了（对方听不到了，取消静音也回不来；下面「静音」），改成调增益：单元测试 ✓，旧代码上会失败，**未上真机**。通话音量（下面「通话音量」）：单元测试 ✓，旧代码上会失败，**未上真机**；VoIP 通话的（同一条里的「VoIP 通话」）：单元测试 ✓，旧代码上会失败，自测用例「视频通话：音量键调的是通话音量」开发机 ✓，像素自测三种形态上跑的是它收触摸时的那个「视频通话（触摸屏）」✓（2026-12-13），**未上真机**。VoIP 通话的路由（下面「VoIP 通话走听筒」）：单元测试 ✓，旧代码上会失败，**未上真机**。应用切自己的通话的免提（§4.2）：单元测试 ✓，旧代码上会失败，**未上真机**。上行（报告 018 §4.3 对方听不见，下面「上行」）：单元测试 ✓，旧代码上会失败，**未上真机**。开发机、QEMU 和其他板子不变：没有 `--ucm-card` 时 audiod 不碰声卡，也不连 telephonyd。

手机的声卡要按用途接好通路：放音乐走扬声器，通话走听筒和麦克风。这些开关写在声卡的 ALSA UCM 配置里：一种用途是一个 verb（`HiFi`、`Voice Call`），verb 里可以打开几个设备（`Speaker`、`Earpiece`、`Mic`）。通话本身的声音不经过 audiod：基带的语音在 DSP 里直接接到声卡，q6voiced 在通话期间打开 q6voice 的 PCM，让这条通路跑起来。但它不换 verb，也不选听筒还是扬声器。Nura 里这是 callaudiod 的事（GPL-3.0，进不了镜像），Kario 让 phone-audiod 来做：

| 什么时候 | 6T 的 UCM 设置 | audiod 的混音放到 |
|----------|----------------|-------------------|
| 没有通话 | `HiFi` + `Speaker` | `plughw:0,2`（MultiMedia3，TFA9894 扬声器） |
| 有通话（拨号中、对方振铃、接通、保持） | `Voice Call` + `Earpiece` + `Mic` | `plughw:0,0`（MultiMedia1，听筒）：回铃音、通话中来电的铃声都在听筒里 |
| 有通话，通话界面开了免提 | `Voice Call` + `Speaker1` + `Mic` | `plughw:0,2` |
| 通话静音 | 上面两种不变，板子的 `call_mute`（6T 是 `DEC7 Volume`）调到最低；板子没写时去掉 `Mic` | 不变 |
| 没有蜂窝通话，应用的 VoIP 通话（声音经过混音器）在听筒或免提上 | 和上面的通话一样：`Voice Call` + `Earpiece` + `Mic`，免提时 `Voice Call` + `Speaker1` + `Mic`；不跟蜂窝通话的静音 | `plughw:0,0`；免提时 `plughw:0,2` |
| VoIP 通话在 USB、蓝牙设备上 | `HiFi` + `Speaker`（声卡不变） | 那个设备自己的 |

- **通话状态从哪来**：配了通话 verb 时，audiod 像 phone-smsd 一样订阅 telephonyd：连上时先要 `calls` 列表，之后跟着每个 `call` 事件。算数的状态和 q6voiced 跟 ModemManager 时一样：拨号中、对方振铃、接通的通话有声音；保持的通话也留在通话设置里（来回切换会断续）。来电还在响铃时不算，铃声照旧从扬声器出来；已经有一路通话时再来电（呼叫等待），设置不变。
- **免提**：拨号界面的「免提」经 `audio.route` 到 audiod（以前只把通话增益乘 1.4），audiod 换到免提的设置。最后一路通话结束时回到 `HiFi`，免提记成关，下一通电话从听筒开始（Shell 原来就在这时发 `earpiece`，两边一致）。应用的 VoIP 通话（应用在自己的通话中切免提，§4.2）结束、又没有别的通话时，Shell 也发 `earpiece`（`callAudioBack`）：以前只在蜂窝通话结束时发，应用开的免提留到下一通（VoIP 的、蜂窝的都从扬声器开始）。还有别的通话时，应用给自己的通话选的路由也收回（§4.2「只管这一通」）。
- **静音**：telephonyd 按路记着静音（`tel.mute`），audiod 从它的事件里看到。有声音的通话全都静音时，麦克风留在设置里，audiod 把板子 `[audio]` 的 `call_mute`（麦克风通路上的数字增益；6T 是 WCD934x 底部麦克风那个抽取器的 `DEC7 Volume`）调到最低（−84 dB），取消静音时还给它原来的值：基带拿麦克风不经过 audiod，q6voice 驱动没有发送静音的控件，ModemManager 也没有通话静音的接口，只能在声卡上做。保持的通话不发声，不算。换听筒、免提时静音保持：每跑一次 alsaucm 都再读一遍，配置的序列改了它就再设。
  - **为什么不再去掉 `Mic`**（报告 019b §4.1 第 5 步：6T 听筒通话中按静音，对方先听到一声忙音一样的声音，然后什么也听不到；取消静音后还是听不到。journal 里开始那行是 `Voice Call [Earpiece Mic]`，结束那行是 `Voice Call [Earpiece]`、`'ADC MUX7'=DMIC, 'AMIC MUX7'=ZERO`，正常的通话是 `AMIC`、`ADC4`）：以前静音是设置里去掉 `Mic`（`_disdev Mic`）。`Mic` 的关闭序列在通话的采集流跑着时改 WCD934x 的通路：`AMIC MUX7` 设成 `ZERO`，`ADC MUX7` 也设 `ZERO`，可这个控件的项里没有 `ZERO`，alsa-lib 当成第 0 项 `DMIC`。抽取器 DEC7 的输入一下子断了，DAPM 关掉它前面的通路，SLIMbus 的发送口 TX7 却还在跑：dmesg 里正好在静音那一刻（开机后 1134.9 秒，18:13:22，通话 18:13:11 开始）有 `underflow error on TX port 7`，这一通里别的时候没有（另外几次都在挂断时）。对方听到的那一声多半是口断流的那一下，之后是空的。取消静音时 `_enadev Mic` 把两个 mux 设回去，对方还是听不到：日志分不清是 TX7 断过一次以后没再接上（驱动在 underflow 时关掉这个口的中断，以后它的错不再报），还是后来又按了一次静音（结束那行说明通话结束时 audiod 收到的最后一下是静音；Shell 的日志里这一通菜单开过五次，不记选了哪项）。不管哪一种，现在静音不碰通路：流和 mux 一直是接通时的样子，只有一个增益变，取消静音只要把那个值还回去；还静音着时日志里不会有 `call mute off`，一看就分得清。
  - **板子没写 `call_mute` 时**照旧去掉 `Mic`；控件读不到或设不了，或它的最低不到 −60 dB（比如模拟增益 `ADC4 Volume`，刻度说最低是静音，其实是 0 dB）时也一样，日志写原因（`call mute: 'ADC4 Volume' does not silence the microphone (its floor is not 60 dB down): Mic left out instead`），这一通里不再试，下一通再试。耳机带麦克风时照旧去掉耳机的麦克风（`call_mute` 在 `call_mic` 那条路上）。
  - **日志**：启动时 `phone-audiod: call microphone: Mic on plughw:O6T,1; muted by 'DEC7 Volume' at its floor`；静音时 `phone-audiod: call mute: 'DEC7 Volume' at its floor 0 (75 before)`；取消时 `phone-audiod: call mute off: 'DEC7 Volume' back to 75`；静音着挂断时先写 `call end`（控件那里 `DEC7 Volume` 是 0），再写 `call mute off`。原来的值也存进 `audiod-ucm.json`（`mute_saved`），静音中重启 audiod 也还得回去。amixer 写的是控件的原始值：`DEC7 Volume` 是 0 到 124，0 是 −84 dB（最低，静音），84 是 0 dB，75 是 −9 dB。
  - **测试**：`audio/ucm` 的 `TestMuteByGain`（听筒、免提上静音、取消：设置里一直有 `Mic`，增益调到最低、还回原值；静音着换输出、配置的序列改了增益、挂断）、`TestMuteByGainRestart`（静音中重启的 audiod 还得回去）、`TestMuteByGainFails`（控件没有、最低不是静音时去掉 `Mic`，日志写原因，下一通再试；耳机的麦克风）；`programs/audiod` 的 `TestModemCallMuteKeepsTheMic`（6T 的配置，假混音器照 `Mic` 的两个序列改两个 mux，像 alsa-lib 那样把 `ZERO` 当 `DMIC`：听筒、免提上静音、取消后都是 `'ADC MUX7'=AMIC`、`'AMIC MUX7'=ADC4`，`DEC7 Volume` 静音时 0、取消后 75；结束那行是 `Voice Call [Speaker1 Mic]`），旧代码上失败（静音那步 alsaucm 跑了 `_disdev Mic`，mux 成了 `DMIC`、`ZERO`）。**未上真机**：到手机上照 [45](45-6t-checklist.md) §14.167。
- **上行：对方要听得见**（报告 018 §4.3：6T 上接通来电，VoLTE、听筒，6T 听得到对方，对方，一台小米，什么也听不到）：基带的上行也不经过 audiod，麦克风的声音在 DSP 里从 `SLIMBUS_0_TX` 直接进 q6voice。可 6T 的编解码芯片 WCD934x 挂在 SLIMbus 上，只在一路 PCM 流真的开始（`trigger` 的 START：`wcd934x_trigger` 里的 `slim_stream_prepare`、`slim_stream_enable`）时才把它的 SLIMbus 口接上通道，流停了就断开；sdm845 的机器驱动只管 SoundWire，q6voice 的 DAI 没有 `trigger`，q6voiced 打开语音 PCM 只做到 prepare，从不 start。下行有声，是因为 audiod 的混音器在整个通话里一直往通话设置的 PCM 放（`plughw:0,0`，MultiMedia1 → `SLIMBUS_0_RX`：回铃音，没有声音时放静音），这一路流跑着，听筒的口就接上了；上行谁也不从声卡录，`SLIMBUS_0_TX` 那头的 AIF1_CAP 口一直没接上，DSP 收到的是空的。以前的报告只写「通话正常」「声音正常」，018 是头一回专门问对方听不听得见，所以多半一直如此，不是新坏的。这是读镜像内核（`wcd934x.c`、`q6afe-dai.c`、`q6voice-dai.c`、`sdm845.c`、`soc-pcm.c`）、q6voiced 和 UCM 配置推出来的，**未在真机上核对**。
  - **改法**：有蜂窝通话占着通话设置时，audiod 从 UCM 配置给这个设置里的麦克风写的 `CapturePCM` 录音，录到的扔掉。6T 的 `Voice Call` 里 `Mic` 写的是 `hw:${CardId},1`（MultiMedia2；verb 接好了 `MultiMedia2 Mixer SLIMBUS_0_TX`，和语音同一个后端），audiod 跑 `arecord -q -D plughw:O6T,1 -t raw -f S16_LE -c 1 -r 16000 /dev/null`（和工厂的麦克风检查一样经过 plug 层）。配置带着自己的 alsa-lib 配置时，alsa-lib 给 `CapturePCM` 的值加上 `_ucm0001.` 这样的前缀（`_ucm%04X.`，它的 UCM 管理器的编号），这个名字只有开着那个管理器的进程打得开：报告 019 §4.2 里 6T 的 alsaucm 给的是 `_ucm0001.hw:O6T,1`，audiod 原样交给 arecord，`No such device`，对方还是听不见（通话中手动 `arecord -D plughw:O6T,1` 时对方听得到）。现在 audiod 和工厂的麦克风检查都先去掉这个前缀，`hw:` 再加 `plug`（`ucm.PlugPCM`）；剩下的名字（`hw:`、`plughw:`、`sysdefault:`）是 alsa-lib 全局配置里的，别的进程打得开。这一路流开始时后端 START，WCD934x 接上 AIF1_CAP 的口，语音也就有了麦克风的声音；q6voiced 已经 prepare 过的后端只多一次 START，不再 prepare，AFE 的口不重启。换进通话设置以后开始，换出以前停下、等 arecord 退出（换出时 verb 的关闭序列拆掉采集的通路）；静音（调增益，板子没写 `call_mute` 时设置里去掉 `Mic`）、换免提都不停：`Speaker1` 不碰采集，免提的上行原来也一样没声。耳机带麦克风时换成耳机麦克风的 `CapturePCM`（先停、换设置、再录）。VoIP 通话不录（它的上行是应用的事，§7）。arecord 打不开（PCM 忙、声卡没了）或中途退出时每 10 秒再试，日志按原因只写一次（`phone-audiod: call microphone plughw:O6T,1: audio open error: Device or resource busy (again in 10s)`）；它跟着 audiod 退出（`subproc`）。audiod 启动时日志写用哪个 PCM，6T 上应该是 `phone-audiod: call microphone: Mic on plughw:O6T,1`；配置没给麦克风写 `CapturePCM` 时是 `Mic not held (no CapturePCM in the profile)`，那就不录。kario-bsp 不用改。QCM6490 参考板的配置也给 `Mic` 写了 `CapturePCM`（`hw:${CardId},1`），在那里同样会录，**未上真机**。
  - **通话日志**：每通蜂窝电话开始、结束时 audiod 各写一行（不是每帧）。开始那行：换到的设置（verb 和打开的设备）、录音的 PCM、板子 `[audio]` 的 `call_controls`（在 `sku.json` 里，[24](24-sku-framework.md) §2）里每个控件的值，在换进设置、开始录音以后读；结束那行：离开的设置、换到的设置和这些值，在换出以前读。6T 上大概是 `phone-audiod: call start: Voice Call [Earpiece Mic], microphone plughw:O6T,1; 'VoiceMMode1 Capture Mixer SLIMBUS_0_TX'=on, 'MultiMedia2 Mixer SLIMBUS_0_TX'=on, 'AIF1_CAP Mixer SLIM TX7'=on, 'CDC_IF TX7 MUX'=DEC7, 'ADC MUX7'=AMIC, 'AMIC MUX7'=ADC4, 'AMIC4_5 SEL'=AMIC4, 'ADC4 Volume'=…, 'DEC7 Volume'=…` 和 `phone-audiod: call end: Voice Call [Earpiece Mic], then HiFi [Speaker]; …`。值用 `amixer -D hw:0 cget` 读：枚举写项的名字，开关写 `on`、`off`，数字照写（两个声道写两个），读不到的写 `?`。audiod 通话中重启，telephonyd 说通话还在时再写一行开始。
  - **要是还不行，019 的日志怎么分**：开始那行的设置里没有 `Mic`，或某个控件不是上面的值（`CDC_IF TX7 MUX` 不是 `DEC7`、`AMIC MUX7` 不是 `ADC4`、`AIF1_CAP Mixer SLIM TX7` 是 `off`），是配置或别的序列改了它；`DEC7 Volume` 是 `0`（amixer 写原始值，0 到 124：0 是数字增益的最小值 −84 dB，静音；`84` 是 0 dB；通话静音着时就是 0，见上面「静音」），或 `ADC4 Volume` 是 0（麦克风的模拟增益，0–20，驱动的刻度把 0 算作静音；UCM 配置不设它），是增益：[45](45-6t-checklist.md) §14.110 第 3 步通话中把它调高再问；有 `call microphone …` 那行，是 arecord 打不开（原因在那行里）；对方听得到、可声音变调或断断续续，多半是 DEC7 的采样率：q6voiced 在 audiod 换设置以前打开语音 PCM 时，后端在 verb 设 `VoiceMMode1 Capture Mixer SLIMBUS_0_TX` 那一步就定参数，这时 `HiFi` 的关闭序列刚把 `CDC_IF TX7 MUX` 设成 `ZERO`，镜像内核的 `wcd934x_set_decimator_rate` 找不到抽取器，不设 DEC7 的采样率（还写错一个寄存器），DEC7 用复位时的值（下行的插值器在同样的位置，听筒有声，所以复位值多半是对的；要改是 kario-bsp 的配置：verb 先设 `CDC_IF TX7 MUX` 再接语音的采集）；这些都对、通话中 `/proc/asound/card0/pcm1c/sub0/status` 是 `RUNNING`、对方还是听不到，就在 DSP 那一侧：dmesg 里 q6afe、q6voice 的错，kario-bsp 的 q6voice 补丁（通话中改口时重建 CVP，`restarting path`）在不该重建时重建了，或 VoLTE 的上行另有一条路（拿 2G、3G 的通话对比）。
  - **测试**：`audio/ucm` 的 `TestCallHoldsTheMic`（拨号起录 `plughw:O6T,1`，在换进设置以后；静音、免提不停；换耳机麦克风先停、换设置、再录；挂断时先读控件、停录音，再换出；VoIP 通话不录；开始、结束两行日志）、`TestRestartMidCallHoldsTheMic`（通话中重启的 audiod 等 telephonyd 说通话还在再录；配置没有 `CapturePCM` 时不录，日志写明）、`TestArecord`、`TestArecordRetries`、`TestArecordDiesWithAudiod`、`TestControlValue`；`programs/audiod` 的 `TestModemCallRecordsTheMic`（6T 的配置、替身 arecord：来电接通后 arecord 录 `plughw:O6T,1`，静音、免提不停，挂断时 arecord 先退出、alsaucm 再换回 `HiFi`），旧代码上失败（arecord 没跑）；`TestModemCallLog`（`sku.json` 的 `call_controls` 进开始、结束两行）。`audio/ucm` 的新测试在旧代码上编译不过（`Router` 没有 `Rec`）。前缀：`audio/ucm` 的 `TestCallHoldsTheMicUCMPrefix`（配置给 `_ucm0001.hw:O6T,1` 时录 `plughw:O6T,1`，开始那行也写它；旧代码上失败）、`TestPlugPCM`，`factory` 的 `TestMicrophone`（`capturePCM`）。**未上真机**：到手机上照 [45](45-6t-checklist.md) §14.110、§14.143。
- **怎么驱动 UCM**：每换一次设置跑一次 `alsaucm`（6T 镜像里有 `alsa-utils-alsaucm`），接口是 `ucm.Tool`。alsaucm 一退出就忘了状态，UCM 也不从声卡读回现状，所以一次运行先把现在的设置再设一遍（这些控件设成它们已有的值，什么也不变），UCM 才知道要拆掉什么，然后换到新的：`alsaucm -c hw:0 set _verb HiFi set _enadev Speaker set _verb "Voice Call" set _enadev Earpiece set _enadev Mic`。同一个 verb 里先开新设备、再关旧设备：配置里没有的设备让 alsaucm 报错退出时，旧设备还开着，通话不会没声。换免提失败时留在听筒，免提记成关（拨号界面不看 `audio.route` 的错误，按钮还显示开着）。
- **重启**：当前设置和免提开没开存在 `/run/phone/audiod-ucm.json`（重启手机就没了；2026-12-15 起 audiod 不是 root，写不了 `/run/phone`，文件在 systemd 给它建的运行目录 `/run/phone/audiod/` 里，服务停了、重启了都留着，原处是 tmpfiles.d 建的指向它的符号链接，[17](17-app-sandbox.md) §5.8）。audiod 在通话中重启时照这个文件接手声卡，telephonyd 说出有哪些通话之前不动它：通话还在就什么也不跑，通话已经结束了就回到 `HiFi`。telephonyd 不在时声卡保持原样。开机后第一次启动（没有这个文件）先跑配置的引导序列（`set _boot ""`：6T 配置里听筒和麦克风的音量；镜像里没有 alsactl，以前谁也没跑它），再经过通话 verb 设 `HiFi`（`set _verb "Voice Call" set _verb HiFi set _enadev Speaker`）。经过通话 verb 是为了开机后的第一通电话：6T 的听筒走的 SLIMbus 通道（`SLIM RX0 MUX` 设成 `AIF1_PB`）只有 `Voice Call` 设，`HiFi` 和谁的关闭序列都不改回去；q6voiced 跟着 ModemManager 一拨号、一接通就打开语音 PCM，比 telephonyd 的事件经 audiod 换到 `Voice Call` 早，打开时这个通道还没设，DSP 拒绝（`Unable to set hw params for PLAYBACK: Invalid argument`），q6voiced 不再试，这一通两边都听不见；以后的电话通道已经设过，有声音（报告 008，[47](47-6t-checklist-part1.md) §14.20）。通话 verb 设不了时直接设 `HiFi`，错误写进日志（`phone-audiod: call verb: …`）。audiod 在 Shell 启动、第一次连它时就起来，所以开机后几秒内就设好了。单元测试 ✓，旧代码上会失败；6T 上 009 开机后的第一通有声（报告 009）。
- **通话音量**（安卓的 `STREAM_VOICE_CALL`）：基带的语音在 DSP 里直接到编解码芯片，不经过混音器，所以通话音量调的是声卡的控件：UCM 配置给通话设置里放音设备（`--ucm-earpiece`、`--ucm-speaker`、`--ucm-call-headphones` 的那个）写的 `PlaybackVolume`。audiod 启动时用 `alsaucm -c hw:0 get "PlaybackVolume/<设备>/<verb>"` 问（不用先设 verb，不碰声卡），日志写一行，6T 上应该是 `phone-audiod: call volume: earpiece on "RX0 Digital Volume"; no PlaybackVolume in the profile for speaker (calls there keep its volume)`：6T 的 `Voice Call` 里 `Earpiece` 写的是 `RX0 Digital Volume`（WCD934x 的 RX0 数字增益，−84 到 +40 dB，每级 1 dB），Kario 加的 `Speaker1` 没写，所以 6T 上只有听筒有通话音量。
  - **按输出记**：听筒、免提、耳机各一个，存在 Shell 的设置里（`call_volumes`，按输出的 key），默认 80%（安卓默认 5 档里的第 4 档），最低一档 10%。Shell 经 `volume {category: "call", level, output}` 交给 audiod，按下的先后一个接一个发，audiod 连上时全部再给一遍；`outputs` 多了 `call_volume`：通话设置有音量控件的输出，VoIP 通话响着时还有它所在的输出（下面「VoIP 通话」）。通话所在的输出在里面时，Shell 把音量键当通话音量（§4.1），免提时 audiod 也发 `outputs` 事件，Shell 知道通话换了输出。
  - **只在通话占着那个设置时调**：有通话（拨号中、对方振铃、接通、保持）、声卡在这个输出的通话设置里、用户在这个输出上调过音量时，audiod 用 `amixer -D hw:0 cget` 读控件、`amixer -D hw:0 -- cset` 设它；第一次设之前记下原来的值（也存进 `audiod-ucm.json`，通话中重启 audiod 也不丢），通话离开这个设置（换免提、挂断）时还给它。没有通话时从不动控件（媒体也可能用它）。每跑一次 alsaucm（换设备、静音）都再设一次，配置的序列可能改过它。没调过的输出保持配置自己的音量。
  - **刻度**：有 dB 刻度的控件（amixer 写 `dBscale`、`dBminmax`）100% 是 0 dB，每低 10% 少 2.4 dB（安卓通话音量的曲线也跨 24 dB），取不高于目标的那一级；控件最大不到 0 dB 时 100% 就是最大。没有 dB 刻度的按范围的比例。都不取最小值（可能是静音）。6T 的听筒：100% 是 0 dB，80% −5 dB，50% −12 dB，10% −22 dB。
  - **没有控件时**：板子的 UCM 没给通话所在的输出写 `PlaybackVolume`（6T 的免提，还没写它的板子；开发机和 QEMU 没有 `--ucm-call-verb`）时，通话中按音量键照旧调铃声音量，Shell 日志里每个输出写一次 `volume key in a call: no call volume on the speaker (the board's profile names no PlaybackVolume for it): the ring volume instead`。蓝牙通话音频**未实现**。
  - **VoIP 通话**（声音经过混音器：聊天示例的通话）：同一套按输出记的通话音量（`call_volumes`，蜂窝通话和 VoIP 通话共用每个输出的那一个），调的是混音器里 `call` 类别的音量（线性的倍数，和媒体、铃声一样）。应用在通话中开的放音流（Shell 只在应用有通话时给它 `call` 类别，§4.2）还在混音器里、又没有蜂窝通话占着声卡的通话设置时，audiod 把 VoIP 通话所在的输出（`outputs` 的 `call`：听筒；媒体在外接输出上时是那个输出；免提时是扬声器）的通话音量放进混音器，Shell 没调过的输出用这个类别的默认值 80%，`call_volume` 里也列上这个输出。audiod 在混音器每 20 ms 的一拍里看一次，开始、结束时发 `outputs` 事件。Shell 有 VoIP 通话（`liveVoIP`）时音量键调 `call` 所在输出的通话音量（同时有蜂窝通话时蜂窝的在先），提示条同上（USB 耳机写它自己的名字）。刚接通、应用的声音还没到 audiod 时，按键照旧调铃声音量，日志写一次 `volume key in a call: no call volume on the earpiece (the call's sound is not in audiod's mixer yet): the ring volume instead`。其余时候混音器的 `call` 类别保持默认值，和以前一样：没有应用的通话时（Shell 自己放的回铃音、忙音、模拟基带的通话声）；蜂窝通话占着声卡时，那时通话音量在声卡的控件上，混音器里的回铃音也经过那个控件，不再调第二遍。
  - **测试**：`audio/ucm` 的 `TestCallVolume`（听筒、免提各自的音量，只在通话中设，离开时还原）、`TestCallVolumeUnset`、`TestCallVolumeRestart`、`TestControlLevel`（amixer 的 `cget` 和刻度）、`TestAmixerAndValues`（真的 amixer、alsaucm 收到的参数；替身程序）；`programs/audiod` 的 `TestCallVolumeOnTheCard`（6T 的配置：假的混音器上只在听筒的通话中设）、`TestNoCallVolume`、`TestVoIPCallVolume`（聊天示例的通话流开着时混音器的 `call` 音量是听筒的，免提时是扬声器的，接上 USB 解码器时是它的，蜂窝通话占着声卡和通话结束后回到默认值，Shell 自己的通话声不算；`call_volume` 和发给 Shell 的事件跟着变）；`shell` 的 `TestCallVolumeKeys`、`TestCallVolumeNone`、`TestCallVolumeAtTheFace`（贴脸灭屏时也调）、`TestVoIPCallVolumeKeys`（VoIP 通话中调听筒的、USB 耳机的，蜂窝通话在先，声音没到混音器时调铃声音量、日志一次，挂断后又是铃声音量）。去掉 Shell 的那一处调用、audiod 的 `call` 分支或 router 设控件的那一步，相应的测试都失败；两个 VoIP 的测试在旧代码上也失败（旧代码混音器的 `call` 音量一直是默认值，VoIP 通话中按键调铃声音量）。自测用例「视频通话：音量键调的是通话音量」（[13](13-prototype.md)）：聊天示例的视频通话里等 `audio-output call-volume`，按音量下键是「通话音量 70%」，上键回到 80%：扬声器的通话音量留在默认值，自测的分段收尾把默认值的通话音量看作没调过（`shownSettings`）。真的 alsa-lib 1.2.10 读 6T 的配置得到 `RX0 Digital Volume`、`Speaker1` 没有（开发机上经 ctypes 试过，没有声卡）。**未上真机**：到手机上照 [47](47-6t-checklist-part1.md) §14.11 的「通话音量」。
- **VoIP 通话走听筒**（安卓的通话用途，`MODE_IN_COMMUNICATION`）：应用的通话声音经过混音器（§4.2，上面的「VoIP 通话」）。以前没有蜂窝通话时声卡一直在 `HiFi` + `Speaker`，策略说听筒，声音却从扬声器出来，按键调的是记在听筒名下的音量。现在 audiod 在混音器每 20 ms 的一拍里看到 VoIP 通话（应用通话中开的放音流还在混音器里）时，把它所在的输出（`outputs` 的 `call`）告诉声卡的 router（`ucm.Router.SetVoIP`）；没有蜂窝通话占着声卡时，router 换到这个输出的通话设置，混音器跟着放到它的 PCM：听筒用 `--ucm-earpiece` 的设置，免提用 `--ucm-speaker` 的，3.5 mm 耳机用 `--ucm-call-headphones` 的（耳机有麦克风时换成耳机的）。在 USB、蓝牙设备上，或这个输出没有通话设置时，声卡留在放音的设置，混音器放到那个设备。通话的流结束（应用挂断、流停了）后的那一拍回到放音的设置。蜂窝通话在先：它占着声卡时照它的设置（静音照上面「静音」，声卡上的通话音量），结束时声卡回到 VoIP 通话的设置。VoIP 通话的设置里麦克风不去掉（应用自己静音），声卡上的通话音量控件不设（VoIP 通话的音量在混音器里，见上面「VoIP 通话」）。和别的切换一样，telephonyd 说出有哪些通话之前不动声卡（重启的 audiod）。切换在混音器的那一拍里跑 alsaucm（和插孔的切换一样），这一拍等它跑完：通话开始、结束、换免提时声音停顿一下，6T 上停多久**未上真机**。
  - **用的是哪个设置、为什么**：6T 的配置（sdm845-mainline 的 `OnePlus/fajita`，1b8d290e）只有 `HiFi` 和 `Voice Call` 两个 verb，没有 `Voice Communication` 这类给 VoIP 的 verb。`HiFi` 文件头的注释列了听筒（MultiMedia1 ↔ SLIMBUS_0_RX，AIF1_PB、RX0），却没有 `Earpiece` 设备：只有 `Speaker`、`Mic1`、`Mic2`、`Headphones`、`Headset`，verb 的序列也不把 MultiMedia1 接到 SLIMBUS_0_RX，不设听筒的 `SLIM RX0 MUX` 和 `RX INT0_1 MIX1 INP0`。听筒只在 `Voice Call` 里有：verb 设 `SLIMBUS_0_RX Audio Mixer MultiMedia1` 和 `SLIM RX0 MUX`，`Earpiece` 设 `RX INT0_1 MIX1 INP0`，`PlaybackPCM` 是 `hw:0,0`；蜂窝通话的回铃音也是这样从听筒出来的。所以 VoIP 通话用 `Voice Call` + `Earpiece` + `Mic`，和蜂窝通话是同一个设置，两者之间切换不跑 alsaucm。免提用 Kario 加的 `Speaker1`，它也设 `QUAT_MI2S_RX Audio Mixer MultiMedia3`，和 `HiFi` 给扬声器设的一样。`Voice Call` 的 verb 还接着 q6voice 的通路（`SLIMBUS_0_RX Voice Mixer VoiceMMode1` 等）；没有蜂窝通话时 q6voiced 不打开语音 PCM，这些通路不跑，对放音有没有影响**未上真机**。
  - **麦克风**：配置给了采集的通路，`Voice Call` 的 `Mic`（底部麦克风 AMIC4，`CapturePCM` 是 `hw:0,1`，MultiMedia2 ← SLIMBUS_0_TX，verb 接好了 `MultiMedia2 Mixer SLIMBUS_0_TX`），VoIP 通话的设置里开着它。但 audiod 的录音还是模拟的（§7），不从 `hw:0,1` 读：VoIP 应用录到的还是模拟的麦克风，读真的麦克风**未实现**。蜂窝通话里 audiod 从 `hw:0,1` 录，只为让采集的流跑起来，录到的扔掉（上面「上行」）。
  - **别的声音**：VoIP 通话在听筒上时，混音器整个放到听筒，通话中别的来电铃声、闹钟也在听筒里响，和蜂窝通话时一样（上表）。
  - **免提**：应用在自己的通话中用 `audio.route` 切（§4.2，2026-12-20 起不要 `phone` 权限），聊天示例通话页的「扬声器」就是这样切的，声卡换到上表免提的那一行。QCM6490 参考机（ref-t9、ref-qwerty、ref-flip）的配置（kario-bsp 的 `alsa-ucm-conf-qcm6490`）`Voice Call` 里有 `Speaker1`（扬声器，`PlaybackPCM` 是 `hw:0,0`，MultiMedia1 → PRI_MI2S_RX 上的 MAX98357A），两块板子的 `[audio]` 都写了 `call_speaker = "Speaker1"`、`call_speaker_pcm = "plughw:0,0"`，所以那里 VoIP 通话的免提走同一条路；没有板子，**未上真机**。
  - **测试**：`audio/ucm` 的 `TestVoIP`（听筒、免提，3.5 mm 耳机带耳机的麦克风，USB 上回到放音的设置；telephonyd 说话之前不动；蜂窝通话在先，静音照它的，结束后回到 VoIP 的设置；VoIP 通话结束回到放音的设置；同样的再说一遍不跑）、`TestMediaOnly`（没有通话 verb 的板子不理它）；`programs/audiod` 的 `TestVoIPRoute`（6T 的配置和替身：聊天示例的通话流让声卡换到 `Voice Call` + `Earpiece` + `Mic`、混音器放到 `plughw:0,0`，免提换 `Speaker1`、`plughw:0,2`，USB 耳机接管通话时回到 `HiFi`，蜂窝通话占着声卡（静音、`RX0 Digital Volume`）再还回来，通话的流结束后回到 `HiFi`；声卡的通话音量控件从不因 VoIP 通话而设；Shell 自己的通话声不动声卡），旧代码上在「聊天示例的通话」那步失败（alsaucm 没跑，声卡留在 `HiFi` + `Speaker`）；`shell` 的 `TestVoIPCallRouteBack`（最后一路应用的通话结束时给 audiod 发 `earpiece`，还有别的通话时不发），旧代码上失败。`TestVoIP` 在旧代码上编译不过（`SetVoIP` 是新的）。应用切自己的通话：`shell` 的 `TestAppRoutesItsOwnCall`、聊天示例的 `TestCallSpeaker`，见 §4.2。
  - **未上真机**：到手机上照 [47](47-6t-checklist-part1.md) §14.11「通话音量」的第 6 步。
- **模拟的对方声音**：Shell 在通话中放的「通话声」（§4）是给模拟基带用的。有通话设置时 audiod 把它放成静音：流还在，音乐照样因为它暂停。
- **配置**：`--ucm-card`、`--ucm-verb`、`--ucm-device`、`--ucm-call-verb`、`--ucm-earpiece`、`--ucm-earpiece-pcm`、`--ucm-speaker`、`--ucm-speaker-pcm`、`--ucm-mic`，由机器的 `PHONE_AUDIO_*` 变量经 `phone-qcom-audio` 的 drop-in 传进来（[39](39-oneplus-6t.md) §10），原来的 `ExecStartPre` 去掉了。没有 `--ucm-call-verb` 时只在开机设好放音（通话经音频 HAL 的板子给 `--hal-call`，见下面「通话经厂商的音频 HAL」）；没有 `--ucm-speaker` 时通话一直在听筒。`state` 方法多返回 `ucm`（当前设置）。
- **板子的声音参数只有一个来源**：板子文件的 `[audio]`（`sku/boards/oneplus-fajita.toml`；规则见 [24](24-sku-framework.md) §2），`tools/sku.py` 把它写进 `sku.json` 的 `audio`。下表每个字段对应机器的一个变量，`tools/sku.py check`（`make sku-check`）要求两边相同，改了一边没改另一边就报错，所以整机镜像的 audiod 和 chroot 用的是同一套值：

  | `[audio]` | 机器变量 | 6T |
  |-----------|----------|----|
  | `pcm` | `PHONE_AUDIO_PCM` | `plughw:0,2` |
  | `card` | `PHONE_AUDIO_UCM_CARD` | `hw:0` |
  | `verb`、`device` | `PHONE_AUDIO_UCM_VERB`、`PHONE_AUDIO_UCM_DEVICE` | `HiFi`、`Speaker` |
  | `call_verb` | `PHONE_AUDIO_UCM_CALL_VERB` | `Voice Call` |
  | `earpiece`、`earpiece_pcm` | `PHONE_AUDIO_UCM_EARPIECE`、`PHONE_AUDIO_EARPIECE_PCM` | `Earpiece`、`plughw:0,0` |
  | `call_speaker`、`call_speaker_pcm` | `PHONE_AUDIO_UCM_CALL_SPEAKER`、`PHONE_AUDIO_CALL_SPEAKER_PCM` | `Speaker1`、`plughw:0,2` |
  | `call_mic` | `PHONE_AUDIO_UCM_CALL_MIC` | `Mic` |

  另有两项不是机器的变量，只给真机测试套件（`phone.env`）：`quiet_controls`（混音控件）和 `quiet_level`。自测和像素自测的媒体用例真的从扬声器放音，套件跑之前把这些控件调到这个音量，跑完调回原来的值（[24](24-sku-framework.md) §6.2）；6T 写的是 `RX0 Digital`–`RX4 Digital` 和 `15%`，扬声器的功放（TFA9894）在 QUAT_MI2S 上、不在这些 RX 通路上，它们管不管得到扬声器**未验证**（[47](47-6t-checklist-part1.md) §14.5）。还有一项也不是机器的变量：`call_controls`（混音控件），audiod 每通蜂窝电话开始、结束时把它们的值写进日志（上面「上行」的「通话日志」）；它在 `sku.json` 的 `audio` 里，audiod 从镜像的 `share/phone/sku.json` 读（`--sku` 可以换），开发机上没有这个文件就不写控件。6T 写的是语音的采集通路和底部麦克风经过 WCD934x 的那一串（`AIF1_CAP Mixer SLIM TX7`、`CDC_IF TX7 MUX`、`ADC MUX7`、`AMIC MUX7`、`AMIC4_5 SEL`）和两个增益（`ADC4 Volume`、`DEC7 Volume`），再是（2026-12-27 起，报告 019b）语音去听筒、去扬声器的口（`SLIMBUS_0_RX Voice Mixer VoiceMMode1`、`QUAT_MI2S_RX Voice Mixer VoiceMMode1`）、语音在一个口上开始时 DSP 取的上行处理（`VoiceMMode1 TX Topology`：69489 是单麦克风的回声消除加降噪，69488 是不处理）和扬声器功放的配置（`mono Profile`），标在 `unverified` 里。在免提上挂断的通话，写的就是它们在免提时的值。`call_mute`（一个混音控件）也不是机器的变量：通话静音时 audiod 把它调到最低（上面「静音」），它也在 `sku.json` 的 `audio` 里，boardprobe 的计划把它和 `call_controls` 一起列进要在声卡上找的控件；要 `call_mic`。6T 写的是 `DEC7 Volume`（报告 019b 的 amixer 里有它），QCM6490 参考机的两块板子写的是 TX 宏的 `TX_DEC0 Volume`（名字照主线的 `lpass-tx-macro.c`，没有板子，**未验证**）。

- **Shell 自己起的 audiod**（`phone-shell --services spawn`、自测）：镜像的 `sku.json` 有 `audio` 时用 `--sink alsa:<pcm>`，否则 `--sink auto`。`auto` 选的是 0 号声卡的第一个 PCM（`plughw:0,0`），在 6T 上是听筒的 MultiMedia1，`HiFi` 不给它接后端（dmesg：`MultiMedia1: ASoC: no backend DAIs enabled`），`aplay` 打不开。`audio` 写了 `card` 和 `verb` 时它还带上和系统的 audiod 一样的 `--ucm-*`（`programs/shellcmd` 的 `privateAudio`）：放音的设置总带；通话的设置只在它的 telephonyd 用 SKU 自己的基带时带（交互的 `--services spawn`），自测的通话走模拟基带，远端的声音由 audiod 自己放，不切声卡。所以整机开机自测时（系统的 audiod 不运行）、整机上由真机套件跑的自测（套件先停掉系统的 audiod，[24](24-sku-framework.md) §6.2）和 chroot 里，都由 Shell 自己的 audiod 设好 `HiFi`，和系统的 audiod 一样。以前它不带 `--ucm-*`，那些地方没人设 `HiFi`、放不出声音（时钟照走，见 §5）；单元测试 ✓，旧代码上会失败。开发机模拟的 SKU（没有 id）照旧用 `auto`。**未上真机**。
- **chroot**（[39](39-oneplus-6t.md) §13.4，**未上真机**）：用这台手机自己的镜像（有 alsaucm 和 UCM 配置）时，声卡由上面说的 Shell 自己的 audiod 用镜像的 alsaucm 设，和整机一样，`shell-start` 里通话时也切 `Voice Call`；`setup` 只记下来给 `teardown`。用没有 alsaucm 的镜像（QEMU 的）时，`setup` 用 Nura 的 alsaucm 照 `[audio]` 设好（`alsaucm -c hw:0 set _verb HiFi set _enadev Speaker`），声卡的混音状态在内核里，chroot 里的 audiod 看得到，通话 verb 不切；值从套件的 `phone.env` 读（和 `sku.json` 一起由 `tools/sku.py files` 从同一张表写出，手机上的 sh 解析不了 JSON）。哪里都没有 alsaucm 时 `setup` 说放不出声音、怎么装（`apk add alsa-utils`）。`teardown` 用设的时候那个 alsaucm 拆掉（`... set _disdev Speaker set _verb Inactive`）。板子没写 `[audio]` 就什么都不设。
- **6T 的配置里缺的**：sdm845-mainline 的 `Voice Call`（1b8d290e，分支到 2026-11-18 还在这个提交）只有 `Earpiece` 和 `Mic`。扬声器 `Speaker1` 是 Kario 加的（`fajita-voicecall-speaker.conf`，安装时接在 `VoiceCall.conf` 后面）：把通话送到 TFA9894 所在的 QUAT_MI2S_RX，用的混音控件和小米 Poco F1（同一颗 SoC、同一个内核）的 `Voice Call` 一样，镜像内核的 `q6voice-dai.c` 里有这个控件。不叫 `Speaker`，因为 `HiFi` 里已经有一个，PulseAudio 17 遇到两个 verb 里同名的设备会出错（上游因此把 `HiFi` 的 `Mic` 改成了 `Mic1`）。报告 009 上免提没声。功放不缺控件：`HiFi` 给它设的只有 `QUAT_MI2S_RX Audio Mixer MultiMedia3`（`Speaker` 设备没有序列），`Speaker1` 也设；TFA9894 跟着 QUAT_MI2S_RX 的流启动，没有 GPIO 要开。缺的在内核：q6voice 只在打开语音 PCM 时把口交给 DSP，通话中改口不起作用；`Speaker1` 的关闭序列还把口清成 0，切回听筒也会没声。改法（内核补丁让通话中改了口时重建 CVP 会话；关闭序列先把口还给 `SLIMBUS_0_RX`）和测试在 kario-bsp（补丁在 `meta-kario-sdm845/recipes-kernel/linux/files/`，测试是 `tests/q6voice-test.py`、`tests/ucm-speaker-test.py`；`yocto/kas/phone-fajita.yml` 钉的提交有它，011 的镜像带着）；到手机上照 [47](47-6t-checklist-part1.md) §14.27。报告 019b（§6.0 第 3 步）：有了它们，免提上听得到对方（语音换了口，dmesg 有 `restarting path 6 on ports 22/3 (rx/tx)`），但又响又有回响，对方听不到 6T。挂断时麦克风那一串和听筒时一样（`'AMIC MUX7'=ADC4`、TX7 开着，编解码器的 TX7 一直跑到挂断），Kario 设的东西里也没有把麦克风放到扬声器的（编解码器的侧音关着，audiod 往 `plughw:0,2` 只放它自己的声音）。TFA9894 用它自己的 DSP 放音，按它的容器（`tfa98xx.cnt`，里面把这颗功放叫 `mono`）里选的配置处理：每一通电话 `mono Profile` 都是开机时的 `MUSIC_48000`。容器里还有 `VOICE_48000`；每个配置都只有一档音量（每个 `mono … Playback Volume` 的最大值都是 0），所以免提通话没有什么能调小。2026-12-27 起 `Speaker1` 在语音到 QUAT_MI2S_RX 之前选 `VOICE_48000`，语音离开以后再选回 `MUSIC_48000`（kario-bsp 的 `fajita-voicecall-speaker.conf`；`tests/ucm-speaker-test.py` 在旧文件上失败）。没有容器就没有这个控件：`Speaker1` 在挪语音之前就失败，通话留在听筒上。对方为什么听不到**还没定**，嫌疑有三个：扬声器的声音回到旁边的底部麦克风，DSP 没校准的回声消除（拓扑 69489）可能因此把上行压住；扬声器在 QUAT_MI2S_RX 上时，回声消除本身出问题；或者内核重建会话时把上行丢了。[45](45-6t-checklist.md) §14.166 把它们分开，**未上真机**。
- **耳机**：6T 上没有。audiod 现在读插孔（§12.5），通话也能走耳机（`--ucm-call-headphones`），但 6T 本来就没有 3.5 mm 插孔（内核仍报一个「OnePlus 6T Headset Jack」输入设备，audiod 会读它；没有插孔，它应该不会报插入，**未验证**），主线的 USB 只做设备，USB-C 耳机（模拟的、数字的）都接不上，`Voice Call` 里也没有耳机设备，所以 6T 的配置不带耳机的参数。蓝牙通话音频**未实现**。
- **厂商内核上的声卡**（[24](24-sku-framework.md) §8.10.4 的「声音」一行，第一步）：ASoC 的声卡照样是 ALSA，路由却写在安卓音频 HAL 的混音路径文件里（高通的 `mixer_paths.xml`）。`tools/ucm-from-mixer.py write <mixer_paths.xml> <板子.toml> -o <目录>` 把它译成 audiod 用的 UCM 配置：板子的 TOML 说文件里哪几条路径组成每个 verb（`HiFi`、`Voice Call`）和每个设备（`Speaker`、`Earpiece`、`Mic`……，名字和 `[audio]` 给 audiod 的一样），每个 verb、设备的 `Value`（`PlaybackPCM` 等）也写在那里；`paths` 子命令列出每条路径设的控件，照着写板子的文件。照安卓 audio_route 读文件的方式：路径外的控件是开机时的值（写成 `BootSequence`，audiod 第一次启动时跑 `set _boot ""`），路径里的 `<path>` 在原处加进前面定义过的那条，同一控件后设的算，`id` 只设一个元素。关闭序列把控件放回开机时的值（文件里没有的由板子的 `[reset]` 给，数字可以默认 0 并警告，别的没有就报错）；设备关掉时放回所在 verb 设的值；**同一个 verb 里两个设备都设的控件不进设备的关闭序列，由 verb 的关闭序列放回**：audiod 先开新设备再关旧设备，旧设备的关闭序列会拆掉新设备的通路（6T 上 `Speaker1` 的关闭序列清掉口，就是这一类）。单元测试 ✓（`tools/ucm_from_mixer_test.py`：在照写出的 UCM 配置跑的假声卡上按 audiod 的 alsaucm 顺序走一遍开机、来电、免提开关、静音、挂断，每一步的控件都和 audio_route 对同一路由设的一样；不管共用控件的写法在「免提开」那步就错，设备放回开机值而不是 verb 的值在「免提关」那步错）。写出的配置 alsa-lib 自己的 UCM 解析器也读得通（测试经 ctypes 打开它，alsa-lib 1.2.10 起；没有真的声卡，序列没执行）；真的厂商声卡上**未验证**（要真的厂商 BSP）。只靠音频 HAL 才开得了的通话 DSP 会话见下一条。
- **通话经厂商的音频 HAL**（[24](24-sku-framework.md) §8.10.4 的「声音」一行，第二步，2026-12-17）：通话的 DSP 会话只有厂商的音频 HAL 会开时，`--hal-call /run/phone/hal-audio.sock` 代替 `--ucm-call-verb`（两个一起给就报错）：UCM 只管媒体，通话时声卡不换 verb，audiod 照旧跟着 telephonyd 的通话、免提、耳机插孔、静音和每种输出的通话音量，把要的路由（通不通、`earpiece`、`speaker` 或 `wired`、静音、0 到 1 的音量）经 wire RPC 的 `call` 交给 HAL 宿主进程里的桥 `phone-hal-audio`；有变化才发，没成的下一次变化再发，audiod 重启以后先等 telephonyd 说有哪些通话。桥讲 AIDL 的 `android.hardware.audio.core`（安卓 14 起；不讲 HIDL 的 `IDevicesFactory`），照安卓的做法切通话模式、建 Telephony Rx 到输出、麦克风到 Telephony Tx 两条设备到设备的 patch、经 `setTelecomConfig` 设音量，详见 [24](24-sku-framework.md) §8.10.4 的「声音的 HAL 后端」。Shell 的通话音量照旧，三种输出都写「the audio HAL's voice volume」。没有声卡要设时（不给 `--ucm-card`）audiod 只建通话的路由，媒体照旧经 `--sink`。audiod 一直连着桥的套接字，每次连上（启动时、桥重启以后）把现在的通话再交一遍；新的桥先接过上一个留在 HAL 里的通路（2026-12-17）。板子写 `call_route = "hal"` 时 phone-sku 的 drop-in 给共用单元加 `--hal-call` 和桥的组 phone-hal-audio：现在只有模拟器的两块板子（没有声卡要设），6T 和参考机照旧 UCM（[24](24-sku-framework.md) §8.10.4）。单元测试 ✓（C 这头对着假的模块，Go 这头对着假的桥）。QEMU 上经 binder 对着假的音频 HAL `phone-hal-fake-audio`（和单元测试同一个模块）：自测的「声音 HAL（模拟器）」（[13](13-prototype.md)）接起模拟的来电，听筒、免提、静音、音量、挂断都在假 HAL 里查，通话中杀掉假 HAL、杀掉桥，路由都回来，2026-12-17 三次都 ✓（杀掉假 HAL 后 2.0–2.3 秒模块回到桥、通话整个再设上；杀掉桥后新的桥接过两条 patch，audiod 又连上，2.0–2.6 秒后假 HAL 里还是静音的扬声器通话、音量 0.40）。接真的 HAL 要真的厂商 BSP（安卓 14 起的 AIDL；安卓 13 和更早的只有 HIDL，**未实现**），**未上真机**；有声卡又要经 HAL 打电话的板子还没有 drop-in；通话时 audiod 自己的声音（回铃音、提示音）还走媒体的设置（**未实现**）。

到手机上要看的（[39](39-oneplus-6t.md) §8）：

- chroot 里的放音（**未上真机**）：`setup` 之后 `chroot /var/lib/kario-chroot/root alsaucm -c hw:0 set _verb HiFi set _enadev Speaker`（QEMU 镜像用 Nura 的 alsaucm，`setup` 已经跑过）再 `aplay -D plughw:0,2 <wav 文件>`，扬声器要响、dmesg 里没有 `no backend DAIs`；然后跑音乐、聊天示例语音消息、录音、视频四个用例（[47](47-6t-checklist-part1.md) §14.5），`phone-audiod.log` 里没有 `sink` 或 `alsaucm` 的错，或者只有一行。
- 接通后听筒有没有声音、对方听不听得见：`cat /run/phone/audiod-ucm.json`，`journalctl -u phone-audiod` 里有没有 `call routing` 的错。开机后的第一通也要有（[47](47-6t-checklist-part1.md) §14.20 第 3 步）：打之前 `amixer -c0 cget name='SLIM RX0 MUX'` 是 `AIF1_PB`。报告 008：第二通起有声，通话中 `audiod-ucm.json` 是 `Voice Call`、`Earpiece`、`Mic`；报告 009：第一通也有声。报告 018：对方听不见（上面「上行」），改法照 [45](45-6t-checklist.md) §14.110 看。
- 免提（009 上没声，改法在 011 的镜像里，[47](47-6t-checklist-part1.md) §14.27；019b 上听得到对方，但又响又有回响，对方听不到 6T；照 [45](45-6t-checklist.md) §14.166）：功放换成 `VOICE_48000` 以后免提里的对方清不清楚，对方听不听得到 6T，回声大不大（主线的 q6voice 没有 Android 的 ACDB 校准，免提的回声消除没调过）。
- 静音（019b 上去掉 `Mic` 时对方先听到一声、然后听不到，取消静音也回不来；现在调 `DEC7 Volume`，照 [45](45-6t-checklist.md) §14.167）：听筒、免提上静音时对方都听不到、也没有那一声，取消静音后马上又听得到。journal 里静音时 `call mute: 'DEC7 Volume' at its floor 0 (75 before)`、取消时 `call mute off: 'DEC7 Volume' back to 75`，结束那行的设置里有 `Mic`，`'ADC MUX7'=AMIC, 'AMIC MUX7'=ADC4`；dmesg 里通话中没有 `underflow error on TX port 7`。静音着对方还隐约听得到，就是 −84 dB 不够低，记下来。
- 引导序列设的音量合不合适。
- 通话音量（[47](47-6t-checklist-part1.md) §14.11）：听筒上按音量键声音跟着变；最低一档还听得见，100%（0 dB）不破音、不比调之前（配置的音量）响得难受；挂断后 `RX0 Digital Volume` 回到通话前的值。聊天示例的视频通话里对方的声音从听筒出来（上面「VoIP 通话走听筒」，通话中 `audiod-ucm.json` 是 `Voice Call`、`Earpiece`、`Mic`，挂断后是 `HiFi`、`Speaker`），按音量键是「通话音量」，声音跟着变。
- 回铃音：2G、3G 网络一般自己送回铃音，Shell 又放一遍本地的，可能两种叠在一起；呼叫等待时整段铃声在听筒里响，太响就给通话中的来电换一个提示音。

## 11. 辅助功能：单声道、左右声道平衡和语音服务

> 2026-11-21 实现。单元测试（`audio` 的 `TestMonoAndBalance`、`audio/tts`、`programs/audiod`、`shell` 的 `TestScreenReader`）✓，开发机自测「辅助功能·听觉」「辅助功能·屏幕阅读器」（[13](13-prototype.md) §5）；**未上真机**（没在真的耳机上听过平衡和单声道）。语音引擎：英文、西班牙文用 SVOX Pico（2026-12-19 实现，开发机上对着真的 Pico 测过，**未上真机**；下面「Pico」），中文没有语音。

- **单声道和平衡**：设置 › 辅助功能 › 听觉的「单声道音频」「左右声道平衡」由 Shell 存着（[19](19-core-apps.md) §1.4），经 audiod 的 `channels` 方法交给混音器（`Mixer.SetChannels`；audiod 起来时、改了时发，默认的不发；按改的先后发，和音量同一条队列，§4.1）：单声道把左右两路加起来平分到两边（只有一只耳朵或一只耳机也听得全），平衡 −1 到 1，向哪边偏就把另一边调低（安卓的做法：偏左 30% 时右边是 70%，左边不变），两样可以一起开。`state` 方法多报 `mono`、`balance`。开着任何一样时音乐不再绕过混音器直送声卡（§9.5 的比特完美、DoP、原生 DSD 都停，改成 48 kHz 混音），因为直送的那条路不改左右声道。
- **字幕**：手机上放的东西里还没有带文字的：视频（`video.open`）只解画面和声音，mediad 不读 WebM 里的字幕轨，语音消息没有转写；所以字幕**未实现**，设置页上写明。
- **语音服务**：屏幕阅读器（[19](19-core-apps.md) §1.4）要说的话经 audiod 的 `speech.say`（`text`、`lang`、`interrupt`：打断正在说的，否则排在它后面）、`speech.stop`、`speech.state`（引擎、是不是模拟的、有哪些语言的声音 `voices`（下面「引擎」）、正在说没有、卡住没有、最近说过的 64 句、引擎没说出来的最近 64 句，见下一条）。服务在 `audio/tts`：一个 `Engine` 接口（`Say` 说一句并返回要多久，`Stop`），排队和打断由服务做。放在 audiod 里，是因为说话就是声音：真的引擎合成的声音要和别的声音一起混音、受焦点管（像提示音那样把音乐压低），而 audiod 本来就管这些；引擎本身吃 CPU，接上真的引擎时放在 audiod 起的单独进程里（和 ffmpeg 一样）。应用碰不到这个服务：前台应用要读一段文字（短信的「朗读」）时请 Shell 读（`speech.say`，[22](22-developer-api.md) §4.16），Shell 照屏幕阅读器的一句交给 audiod（打断正在说的），停的时候发 `speech.stop`，到了估计的时候用 `speech.state` 问这一句读完了没有；和阅读器的句子走同一条队列，先后不乱（2026-12-18，wt-smsreadaloud）。
- **引擎慢、卡住或说不出**（2026-12-18，wt-ttsenginefail；以前服务拿着锁调引擎，一个不回来的 `Say` 会卡住所有 `speech.say`、`speech.stop`、`speech.state`，wire 给每个请求一个 goroutine，它们就一个个堵在锁上；排着的一句说不出时，后面的要等下一个 `speech.say` 来了才说）：服务只在自己的一个 goroutine 里调引擎，一次一个、照请求的先后，调的时候不拿锁。
  - `speech.state` 不碰引擎，总是马上回答。
  - 要等引擎的 `speech.say`、`speech.stop` 最多等 `EngineWait`（2 秒），过了回错误 `the speech engine is not answering`（`tts.ErrStuck`），这时引擎算卡住了。那次调用回来之前，每个 `speech.say`、`speech.stop` 都马上回这个错误，不进引擎、也不在 audiod 里排着；排着的句子丢掉（回来时已经过时了）；其间要打断或停止的，引擎回来后先 `Stop` 一次（不管来了几次）。
  - 引擎说某一句失败（`Say` 回错误）就跳过这一句，马上说排在后面的那句，不等下一个请求；直接开始说的一句失败时，`speech.say` 回引擎的错误（和以前一样）。
  - `speech.state` 多报 `stuck`（卡住了）和 `failed`（引擎没说出来的最近 64 句，每句带引擎的错误 `error`）。
  - `Simulated` 不设故障时照旧：马上回来，从不出错；设了 `Fault`（`tts.Fault`：`stuck` 每句都卡住，直到故障去掉；`fail` 每句都失败）就是一个坏了的引擎，给测试用，自测经 audiod 的 `speech.sim` 设（只有 audiod 带 `--sim-speech` 时才接受：无头的自测 Shell 自己起的 audiod 带着，开发机上和 QEMU 的开机自测都是，和 §12.5 的 `--sim-outputs` 一样；手机上由 unit 起的不带，脚本用 `--mode system` 驱动它时这个用例跳过，`require-sim-speech`）。单元测试 ✓（`audio/tts` 的 `TestEngineStuck`：`Say` 一直不回来的引擎，别的请求都在各自的期限内回答；`TestFailedLineSkipped`：三句里第二句失败，第三句不用再来请求就说了；两个在旧代码上都失败；`TestSimulatedFault`；`programs/audiod` 的 `TestSpeechSim`；对着真的引擎：`audio/tts` 的 `TestPicoStuck`、`TestPicoService`，下面「Pico」）；在手机上**未验证**。
  - 换引擎（`speech.sim` 的 `engine`；2026-12-22，wt-audiodspeechlock；以前换的时候拿着 audiod 语音的锁停下换掉的引擎，那个引擎拿着一句、还没到 `EngineWait` 时，每个 `speech.say`、`speech.stop`、`speech.state` 都要等最多 2 秒）：audiod 在这把锁里只给每句、每个停止、每次换引擎排好位置（`tts.Service` 的 `Queue`、`Quiet`：分成两步的 `Say`、`Stop`），放开锁以后才等引擎。换的时候来的 `speech.say`、`speech.stop` 去换上的引擎；换之前来的在换掉的引擎上排在它的停止前面，被这个停止切掉；`speech.state` 马上回答。`speech.sim` 自己等换掉的引擎停下再回答，那个引擎还拿着它的一句时等 `EngineWait`（引擎回来以后照样停下）。单元测试 ✓（`programs/audiod` 的 `TestSpeechSwitchFromStuck`：换掉的模拟引擎拿着一句；`TestSpeechSwitchFromPico`：换掉 Pico 时它的程序还没出声，换的回答到时它的声音已经不在混音器里；两个在旧代码上都失败；`audio/tts` 的 `TestQueueAndQuiet`）。手机上的 audiod 不带 `--sim-speech`：不接受 `speech.sim`，从不换引擎。
- **说不了话时用户看到什么**（2026-12-19，wt-speechfailshow；以前 Shell 不管上一条的 `stuck`、`failed`：阅读器的句子回错误时什么也不做；「朗读」到了估计的时候问 `speech.state`，这一句不在说了就当读完了（`done`），短信里又显示「朗读」，其实什么也没听到）：Shell 看每句的回答：`speech.say` 回 `ErrStuck`，或者回别的错误而 `speech.state` 的 `failed` 里这一句比 `said` 里的新（引擎说不出），就是说不了。
  - **朗读**（短信会话、通知中心的短信通知）的那一句说不了：朗读结束，应用收到 `stopped`，不是 `done`；Shell 让服务停下这一句（卡住的引擎回来后不再晚说）；提示「语音暂时不可用」并振动一下。到了估计的时候 `speech.state` 报卡住了，或者这一句失败了，也一样。每按一次「朗读」都提示。到了估计的时候引擎还没接下这一句（不在 `said` 也不在 `failed` 里）就接着等，最多再等 `EngineWait`。
  - **屏幕阅读器**开着时说不了：同样提示一次、振动一下，之后焦点怎么移动都不再提示（阅读器也会读这个提示条，这时读不出来，也不再提示）。引擎又说出一句（`speech.say` 正常回答）就算好了，什么也不说；再坏了再提示一次。打开阅读器时重新算：引擎已经坏了时打开阅读器也会提示。排在后面的句子（提示条、横幅）失败时 `speech.say` 不回错误，Shell 从下一句的回答里 `failed` 多了一句看出来，也提示。
  - 为什么是提示条加振动：说不了话只能换一种方式告诉用户，看得见的人看提示条，看不见的人靠振动。振动 300 毫秒，和振动模式下通知的那一下一样长，比按键反馈的 20 毫秒长得多，分得出来；不看声音模式（和按键反馈一样，是对用户自己操作的回应）；没有马达的手机只有提示条。
  - 单元测试 ✓（`shell` 的 `TestReadAloudSpeechUnavailable`、`TestScreenReaderSpeechUnavailable`，在旧代码上都失败）；自测「辅助功能·语音不可用」（[13](13-prototype.md)），QEMU **还没跑过**；**未上真机**。
- **引擎**：镜像里有 Pico 的程序和语音时 audiod 用 `Pico`（下一条），没有时用 `Simulated`；起来时在日志里写用的是哪个（`phone-audiod: speech: SVOX Pico, voices en-GB en-US es-ES`，或 `speech: simulated, no voice (no Pico: …)` 带上找不到的原因）。`speech.state`（和 `speech.say`、`speech.stop`、`speech.sim` 的回答）的 `voices` 是引擎有声音的语言（Pico 找到的语音，如 `en-GB`、`en-US`、`es-ES`；模拟的引擎不出声，没有这一项）：实现了 `tts.Voiced`（`Voices`，和 `Name` 一样只在 `New` 时问一次）的引擎才有（2026-12-22，wt-a11yvoicenote）。Shell 连上 audiod 的事件时问一次 `speech.state`（和 `outputs`、`state` 一起），audiod 走了就忘掉；`settings.get` 的 `speech`（`engine`、`simulated`、`voices`）带着它，设置 › 辅助功能照它说阅读器有没有声音：没有语音服务或引擎是模拟的，还是「还没有声音：手机里还没有语音引擎……」；Pico 只在界面的语言没有声音时说「中文还没有声音：屏幕阅读器只会说英语和西班牙语」（[19](19-core-apps.md) §1.4）。新旧两边都可以没有它：旧的 audiod 不报 `voices`，设置就不写这一句（不知道哪些语言有声音）；旧的 Shell 不给 `speech`，设置照旧写「还没有声音」。单元测试：`programs/audiod` 的 `TestSpeechEngine`、`audio/tts` 的 `TestPicoVoices`、`TestSimulated`。`Simulated` 不出声，把每句话写进 audiod 的日志（`tts (simulated, no voice): zh-Hans: …`），按读屏的语速估计要说多久（汉字每秒 4 个，别的词每秒 2.5 个，标点停 0.2 秒），排队和打断照真的来；开发机、自测和无头的 Shell 用它。自测的 audiod（`--sim-speech`）也先用它（别的用例要一个什么语言都「说」的引擎），`speech.sim` 的 `engine: pico` 换成 Pico、`engine` 空换回来（自测「辅助功能·SVOX Pico 语音」）。2026-11-21 查过的候选里没有一个同时满足「中英文都能说、许可证进得了零 GPLv3 的镜像、小」：

  | 引擎 | 许可证 | 语言 | 大小 | 结论 |
  |------|--------|------|------|------|
  | eSpeak NG | GPL-3.0-or-later | 很多（含中文） | 小 | 进不了零 GPLv3 的镜像（[23](23-renderer-protocol.md) §7） |
  | SVOX Pico（AOSP `external/svox`） | Apache-2.0 | 英（美、英）、德、西、法、意，**没有中文** | 每种语言 0.9–1.4 MB（文本分析加音库：en-US 1.43 MB，en-GB 1.0 MB，es-ES 0.86 MB），库约 0.3 MB | 英文、西班牙文用它（已接上），中文不行 |
  | CMU Flite | BSD 式 | 英文 | 小 | 没有中文 |
  | sherpa-onnx（Apache-2.0，2.0 起不再用 eSpeak NG）+ onnxruntime（MIT）+ 中文 VITS 模型 | 代码宽松；`vits-icefall-zh-aishell3`（30 MB 的包）用 AISHELL-3（Apache-2.0）训练，模型文件本身的许可证没写；`vits-melo-tts-zh_en`（中英，约 160 MB）来自 MeloTTS（MIT）；`matcha-icefall-zh-baker` 的数据只许非商用 | 中文（melo 也有英文） | 几十到上百 MB，加 onnxruntime | 不小，模型的许可证要核实，手机上的速度**未验证** |

  中文：先核实 `vits-icefall-zh-aishell3` 模型文件的许可证（问 k2-fsa），再在手机上量 sherpa-onnx 的速度和内存，合适就作为可选的中文引擎（像输入法词库一样单独的包）。在那之前中文的屏幕阅读器在手机上**听不到声音**：Pico 说中文的一句就失败（`no voice for the language`），Shell 照上面「说不了话时」提示一次「语音暂时不可用」。

  接真的引擎（`tts.Engine`）要做到：`Say` 开始出声就回来，返回这一句大约要说多久，不等说完，最迟在 `EngineWait`（2 秒）之内；说不了就回错误（服务跳过这一句，接着说下一句）；`Stop` 马上停下正在说的；`Name` 只在 `New` 时问一次。服务保证：一次只调引擎一个方法、照请求的先后、调的时候不拿锁，所以引擎不必自己防并发；引擎卡住时请求都在 `EngineWait` 之内得到回答，它回来以后接着用（上面「引擎慢、卡住或说不出」）。合成慢的引擎（先合成整句再放）要边合成边放，或者先只合成开头，否则长的一句会超过 `EngineWait`。边合成边放的引擎在 `Say` 回来时只知道大约多久，可以再实现 `tts.Lengthener`（`SayLength`：合成完时回调一次这一句从调用起到说完一共多久），服务就按这个时间排下一句（`TestLengthTold`，在旧代码上失败：下一句按估计的时间开始）。
- **Pico**（2026-12-19，wt-ttspico）：`tts.Pico`，SVOX Pico（Apache-2.0）的英语（美、英）和西班牙语。
  - **单独的进程，不用 cgo**：每一句起一个 `phone-tts-pico`（`audio/tts/pico/phone-tts-pico.c`，C，链 libttspico；在 `/usr/lib/phone/bin`），文本从标准输入进去，16 kHz 单声道 16 位的声音边合成边从标准输出出来。不用 cgo，因为 kario-system 是 `CGO_ENABLED=0` 的静态程序（phone-fw 的配方），加 cgo 要改整个系统程序的构建；而且分开以后一句卡死、吃满 CPU 或者 Pico 出了内存错误都只是这个进程的事：`Stop` 直接杀掉它。它读完语音文件就装上自己的 seccomp 过滤器，之后只剩 read、write、exit（Pico 的标记语言里有读写文件的标签，`<`、`>` 也先换成空格，因为读的是任何人的文字：短信的朗读），CPU 时间最多 120 秒。在 audiod 的单元（`phone-audiod.service`：自己的用户、`NoNewPrivileges=yes`、`SystemCallFilter=@system-service @sandbox`、`ProtectSystem=strict`）里它照样起得来、装得上自己的过滤器、设得了 CPU 上限，单元不用改（下面「在系统的单元里」）。
  - **声音走 audiod 自己的路**：每一句是混音器里 `system` 的一路 `speech` 流，语音类（`audio.Speech`；2026-12-19 以前是通知类 `audio.Notify`）：和通知音一样把音乐压到 30%，用自己的朗读音量（下面「朗读音量」），跟着别的声音去同一个输出（外放、耳机、蓝牙，§12；通话中是通话的输出，叠在通话声上，和通知音一样），单声道和左右平衡照样作用（`TestSpeechPlays`）。16 kHz 由一个 16 抽头的加窗 sinc 滤波器升到混音器的 48 kHz（`TestPicoVoiceRate`）；进程还没跟上时补静音、不算结束。日志里这一路结束时照应用的流一样写放出了多少毫秒的声音。
  - **时间**：第一段声音出来（第一句话合成好的开头）`Say` 就回来；3 秒（`EngineWait` 加 1 秒）还没有声音，这一句失败、进程杀掉，引擎空出来（服务 2 秒时已经回 `ErrStuck`：`TestPicoStuck`）。回来时整句还没合成完，返回的长度是估计的（已经合成的和 `Duration` 估的取长的），合成完时经 `Lengthener` 告诉服务准确的长度，后面排着的一句就在这一句真说完时开始（`TestPicoService`）。开发机上（x86）Pico 大约是实时的 190 倍；手机的小核慢得多，**未量过**；QEMU 上的数（只能当参考）见下面「在系统的单元里」。
  - **语言**：`en`（美式；地区是英国、爱尔兰、澳大利亚、新西兰时 Shell 发 `en-GB`，用英式的声音：`shell` 的 `TestSpeechLang`）、`es`（西班牙的声音，拉美的地区也用它）。别的语言（`zh-Hans`、`zh-Hant`）这一句失败，`tts.ErrNoVoice`。
  - **镜像**：meta-oe 在钉住的提交里没有 picotts，meta-phone 自己写了 `picotts_git.bb`（github.com/ihuguet/picotts，Debian 包的源码；之后 Debian 只改了打包和 pico2wave），只编库，不用它的 autotools（configure 要 popt，是给 pico2wave 的），三种语言各一个包（`picotts-voice-en-us`、`-en-gb`、`-es-es`）；`phone-tts-pico_0.1.bb` 编程序，依赖这三个语音包（每个 SKU 都提供英文、西班牙文，`i18n/languages.json`；不提供的 SKU 去掉对应的包）。`phone-qemuarm64.yml` 的 `PHONE_IMAGE_PACKAGES` 加了它，QCM6490 的镜像（`phone-qcm6490.yml` 包含它）也就有。镜像里多 3 684 143 字节，约 3.7 MB（库 330 KB、程序 68 KB、语音 3.3 MB；2026-12-19 编的 qemu-t9 和 ref-t9-qcm6490-4g 镜像，清单里是 debian.bbclass 改过名的 `libttspico0`、`libttspico-voice-*` 和 `phone-tts-pico`）。
  - **在系统的单元里**（2026-12-19，wt-ttspicounit）：自测「辅助功能·SVOX Pico 语音」里说话的是自检的 Shell 自己起的 audiod（`--sim-speech`，root 起的，不在单元里）；手机上读屏连的是 systemd 按 `phone-audiod.socket` 起的 `phone-audiod.service`。自测「辅助功能·系统单元里的 SVOX Pico 朗读」（[13](13-prototype.md)，`#part dev`，步骤 `speech-unit`）在开发镜像上只解除这个单元在自检启动里的条件（`/run` 里的一个 drop-in，用例结束时拿掉），像读屏那样经 `/run/phone/audiod.sock` 连它、调 `speech.say`。用自测的用例而不是另写一个 QEMU 检查：每次 `make yocto-selftest` 都跑它，用的是镜像里真的单元和套接字。QEMU 的 qemu-t9 镜像上 ✓（2026-12-19）：单元的 audiod 以它自己的用户跑（uid 9804，phone-audiod），`NoNewPrivs 1`、`Seccomp 2`（systemd 装的 7 个过滤器），引擎是 Pico，两句英语一句西班牙语都在它的混音器里放完、放出了声音。所以在单元里 `phone-tts-pico` exec 得了（`ProtectSystem=strict` 只让 `/usr` 只读）、读得到 `/usr/share/pico/lang` 的语音、`setrlimit(RLIMIT_CPU)`（系统调用 `setrlimit` 或 `prlimit64`，都在 `@system-service` 里）、`prctl(PR_SET_NO_NEW_PRIVS)`（单元已经设了，再设一遍照样成）和装自己的过滤器（`prctl(PR_SET_SECCOMP)`，`prctl` 在 `@process` 里）都成：这几步哪一步不成它都以失败退出，这一句就说不出来。两个过滤器叠着：内核对每个系统调用跑所有的过滤器，取最严的结果。它自己的过滤器装上以后只放 read、write、exit、rt_sigreturn，都在单元的 `@system-service` 里，单元的过滤器什么也不多拦；单元放行而它不放的，它的过滤器回 EPERM（别的架构的调用直接杀掉），它的赢。单元没改。量到的（**QEMU 上的数**：TCG 把 aarch64 的指令翻译成 x86 来跑，延迟和 CPU 时间都不代表 QCM6490 的大小核，只能当参考）：三句（英语、英语、西班牙语）的声音长 7032、5700、7268 毫秒，放出了 6069、5020、6053 毫秒；`speech.say` 在 138、84、112 毫秒回来，audiod 等 Pico 的第一段声音进了混音器才回，所以这就是从 `speech.say` 到第一段 PCM 的时间（第一句也不是冷的：前一个用例的 audiod 刚读过语音文件，在页缓存里）；这一句期间 `phone-tts-pico` 用了 370、310、420 毫秒 CPU（audiod 等到的子进程的 cutime 加 cstime，10 毫秒一格；这期间 audiod 别的子进程结束的话也算进来），合每秒声音 55 毫秒左右，5 秒的一句 0.3 秒左右，大约是实时的 18 倍；audiod 自己用了 1590、1200、1520 毫秒（这一句放着的整段时间里混音、换采样率、写给 aplay）。**未上真机**：手机上第一声多久、一句用多少 CPU **未量过**。单元测试：`shell` 的 `TestSpeechUnitStep`、`TestSpeechUnitRunning`、`TestSpeechUnitFails`（没有 Pico、助手进程被拒、没放出声音、以 root 跑，失败后单元照样放回原样）、`TestSpeechUnitKeptOff`、`TestProcCPU`。
  - 测试：`audio/tts` 的 `TestPicoSpeaks`（对着真的 Pico：一句英语、一句西班牙语，声音不是静音，长度像人说的）、`TestPicoStopsMidLine`（长的一句说到一半 `Stop`，100 毫秒内声音和进程都停了；`Say` 回来时进程只合成了开头）、`TestPicoService`（中文一句失败，接着英语一句照说，排着的一句在前一句真说完时开始），在开发机上编了 `phone-tts-pico`（`make tts-pico`）、装了 libttspico 的语音时跑，否则跳过（`PHONE_TTS_PICO_REQUIRE` 设了就失败）；不需要 Pico 的（假的进程）：`TestPicoVoices`、`TestPicoNoVoice`、`TestPicoVoiceRate`、`TestPicoVoiceWaits`、`TestPicoStop`、`TestPicoHelperFails`、`TestPicoStuck`、`TestPicoLength`；`programs/audiod` 的 `TestSpeechEngine`（有 Pico 用 Pico，没有用模拟的，`--sim-speech` 时 `speech.sim` 换来换去，日志写哪个）、`TestSpeechPlays`、`TestSpeechFails`。自测「辅助功能·SVOX Pico 语音」（[13](13-prototype.md)）在 QEMU 的 qemu-t9 镜像上 ✓（aarch64 上 Pico 说的三句都在混音器里放出了声音，中文一句被拒绝）；镜像上的 audio.wav 只在整份自测时查、只认固定频率的提示音，所以说话的声音是在 audiod 那里看的（流的 `heard_ms`），没有从 QEMU 的声卡录下来听。**未上真机**：没在手机上听过，手机上合成多快、第一声要等多久**未量过**。
- **朗读音量**（2026-12-19，wt-speechvolume；以前语音是通知类，用通知音量：提示音调到 0 或调得很小，读屏也跟着听不见；业主 2026-12-19 的问题选的是默认的 A）：语音有自己的类别 `speech`（`audio.Speech`）和自己的音量，像安卓的无障碍音量。
  - **混音器**：优先级在媒体和通知之间（§2），和通知音一样只把音乐压到 30%、不暂停，通话中叠在通话声上；输出、单声道和左右平衡照旧（上面）。
  - **默认 70%**：和媒体一样，比提示音（60%）响，压到 30% 的音乐盖不住它。
  - **最低 20%，调不到 0**：设置里的两行、音量键、`settings.set` 都停在 20%，Shell 读设置文件时把更低的抬到 20%，audiod 的混音器自己也不收比 20% 低的（`Mixer.SetVolume`），哪个请求都不能让语音静音。不管读屏开没开都这样：读屏可以用快捷方式（同时按住两个音量键）一下子打开，打开时不能是哑的；朗读是用户自己要听的。为什么是 20%：混音器的音量是线性的增益，10% 是 −20 dB，从扬声器隔一臂远听只剩耳语；20% 是 −14 dB，离静音还有两档。通话音量最低一档是 10%，那是贴着耳朵听的。安卓的无障碍音量最低也是 1 档，不是 0。**未上真机**：20% 在 QCM6490 的扬声器上听不听得清，要在第一块板子上用耳朵听过再定。
  - **音量键**：语音的流在放（读屏、朗读正在说话），或停下不到 1 秒（读屏两句之间的空），音量键调朗读音量，提示条「朗读音量 50%」（读屏也读这个提示条，用的就是新的音量）；通话中照旧先调通话音量；音乐压在语音下面时调的也是朗读音量（安卓的 TalkBack 说话时音量键调无障碍音量）。语音停下超过 1 秒，照旧调媒体或铃声音量（§4.1）。
  - **设置**：「设置 › 声音与振动」在提示音下面多一行「朗读音量」（带进度条），「设置 › 辅助功能」的屏幕阅读器下面也是这一行，两处是同一个设置（`speech_volume`，[22](22-developer-api.md) §4.5）；命令面板里有「设置 · 朗读音量」。
  - **静音、振动、勿扰**：声音模式（§4.1）不管语音：振动、静音模式下读屏和朗读照常说话，音量不变。Kario 没有勿扰模式；以后加的话，语音也不归它管。
  - **旧的设置**：设置文件里没有 `speech_volume`（这一版以前）的手机用默认的 70%，不照抄提示音的音量（以前用的是它，可能早就调得很小）。
  - audiod 的 `state` 多报 `volumes`（每个类别的音量），自测的 `audio-volume` 步骤用它。
  - 单元测试：`audio` 的 `TestSpeech`；`programs/audiod` 的 `TestSpeechVolume`（提示音为 0 时语音照样有声音，音量照设的，最低 20%）和 `TestSpeechPlays`；`shell` 的 `TestSpeechVolumeKeys`、`TestSpeechVolumeSetting`、`TestVolumesInOrder` 里语音的两种、`TestAudioVolumeStep`；`apps/settings` 的 `TestSpeechVolumeRow`、`TestA11yPage`。`TestSpeechPlays`、`TestSpeechVolume` 在旧的 `speech.go` 上失败，`TestSpeechVolumeKeys` 和 `TestVolumesInOrder` 的音量键那一种在旧的 `volume.go` 上失败。自测「辅助功能·朗读音量」（[13](13-prototype.md)）。**未上真机**。

## 12. 几个输出同时接着：3.5 毫米耳机、USB 解码器、蓝牙

> 2026-11-27 实现。单元测试（`audio/route`、`audio`、`audio/ucm`、`programs/audiod`、`shell` 的 `TestAudioOutputs`）✓，开发机自测「音频输出」✓（替身设备）；**未上真机**：手边没有带 3.5 毫米插孔的手机（一加 6T 没有插孔，主线内核的 USB 只做设备），也没有接过真的 USB 解码器。QEMU 里热插拔 `usb-audio` **未实现**（§12.8）。蓝牙耳机（A2DP）2026-12-23 实现（§12.5）：单元测试 ✓，**未上真机**；手边的 6T 上第 019b 轮试（[45](45-6t-checklist.md) 的蓝牙一节）。耳机的音量和按键 2026-12-25（§12.4、§4.1）：单元测试，**未上真机**。

参考机（QCM6490 参考机：WCD9370 编解码芯片，3.5 毫米插孔带 MBHC 检测，`sku/boards/qcm6490-ref.toml`）同时有 3.5 毫米插孔和 USB-C：用户可能插着 3.5 毫米耳机时再插一个 USB-C 解码器（「小尾巴」，USB Audio Class），再连上蓝牙耳机。策略在 `audio/route`（不做 I/O，全部有单元测试），audiod 告诉它接着什么，按它说的放。

### 12.1 谁放什么

| 声音 | 放到哪里 | 和安卓比 |
|------|---------|---------|
| 媒体（音乐、视频、应用的音频流）、通知提示音、按键音 | 用户在输出选择里选的；没选（「自动」）就是最后接上的外接输出（耳机、USB、蓝牙）；都没有时是扬声器 | 同（最后连接的设备优先） |
| 铃声、闹钟、紧急警报 | 扬声器，加上媒体所在的外接输出，两处一起响：手机放在桌上听得到，戴着耳机也听得到 | 同（铃声在扬声器和耳机上一起响） |
| VoIP 通话（声音经过混音器：聊天示例的视频通话，回铃音） | 媒体所在的外接输出，它有麦克风就用它的，没有就用手机的；媒体在 A2DP 的蓝牙耳机上时不跟过去（A2DP 只有去的方向，没有麦克风，还有编码的延迟；像安卓，通话要 HFP），走最后接上的、能放通话的外接输出，没有就是听筒；媒体在扬声器上时是听筒（没有听筒的手机是扬声器）；通话界面开了免提就是扬声器。声卡要经 UCM 接通路的板子（6T）上，听筒、免提、3.5 mm 耳机经声卡的通话设置（§10「VoIP 通话走听筒」） | 同（安卓的通话用途） |
| 蜂窝通话（基带的声音在 DSP 里直接到手机的编解码芯片） | 同上，但只有听筒、扬声器和 3.5 毫米插孔接得到：媒体在 USB 或蓝牙上时，插着 3.5 毫米耳机就走它，否则走听筒 | 安卓能走 USB 耳机（高通 DSP 有 USB 音频端口），主线内核没有这条路，**未实现** |

- 输出选择里选的一直有效，直到拔掉它（回到「自动」）、新接上一个设备（新设备优先，像安卓）、或者选回「自动」。
- 听筒只放通话，输出选择里没有它。

### 12.2 插上、拔掉

- **插上**：新设备马上放媒体（正在放的音乐当场换过去，不等下一首），提示条「正在 FiiO KA3 上播放」。同一个设备再报一遍（比如插孔的麦克风开关比耳机开关晚到）只更新它，不算新插。
- **拔掉正在放媒体的输出**：媒体暂停（安卓的 becoming noisy），提示条「FiiO KA3 已断开，已暂停」。这时被铃声、通话压着暂停的媒体也改成用户暂停，铃声停了不会在扬声器上自己继续。暂停在下一个 20 ms 之前完成，声音不会漏到扬声器上。
  - 和安卓的区别：安卓只在声音要落到扬声器时才暂停（拔掉 USB 时还插着有线耳机，就在有线耳机上接着放）；Kario 只要拔掉的是正在放的那个就暂停，因为剩下的耳机可能没人戴着。
- **拔掉别的输出**：什么都不变。

### 12.3 输出选择

- 选项菜单和命令面板（按 `/` 打「音频输出」）里有「音频输出：<正在用的>」，接着的不止扬声器时才出现。打开后第一项是「自动：最后连接的设备」，下面是扬声器和接着的每个设备，正在用的写「· 使用中」。
- 音量键的提示条写着调的是哪个输出：「媒体音量 60% · FiiO KA3」。
- Kario 没有安卓那种下拉的控制中心和音量面板（音量是一行提示条），所以选择放在选项菜单和命令面板里。只有电源键和音量键、没有触屏的手机打不开选项菜单，这种手机上的入口**未做**（放进电源菜单）；6T 不接键盘时长按屏幕打开选项菜单（报告 008）。

### 12.4 每个输出自己的音量

- 媒体音量按输出记：扬声器的是原来的「媒体音量」设置；耳机记在 `wired`；USB 设备按 `usb:<厂商>:<产品>` 记（换一个口插还是同一个）；蓝牙按地址记。都存在 Shell 的设置里（`output_volumes`），audiod 连上时 Shell 全部交给它，换输出时 audiod 自己当场换音量，不等 Shell。
- 没调过的耳机、USB、蓝牙设备从「扬声器的音量，最多 50%」开始，一插上不会很响。
- 「设置 › 声音与振动」的媒体音量显示、调整的是正在用的输出的。
- **绝对音量**：USB 设备有自己的音量控件时（ALSA 简单混音控件里有放音音量的：先找 `PCM`、`Master`、`Headphone`、`Speaker`，没有就取第一个），媒体音量调它（`amixer -M`，按耳朵听的均匀刻度），混音器里的媒体音量保持 1：音乐照样比特完美（§9.5），不再要求音量开到最大。设置失败时退回在混音器里调。
- **蓝牙耳机的绝对音量**（AVRCP 1.4 起；2026-12-25，wt-btavrcpvolume，**未上真机**）：bluealsa 带 `--a2dp-volume`，它的 PCM 的 `Volume`（0–127，`org.bluealsa.PCM1`）就是耳机自己的音量：写它，bluealsa 设 BlueZ 的传输的 `Volume`，BlueZ 用 AVRCP 的 SetAbsoluteVolume 交给耳机；耳机上按音量键，耳机经 AVRCP 报给 BlueZ，bluealsa 更新 `Volume`、发 `PropertiesChanged`。耳机不支持时 BlueZ 设不了，什么也不报。所以 audiod 先不碰它：`Volume` 停在 bluealsa 起始的满格，媒体音量照旧在混音器里调；耳机第一次报出自己的音量（连上 AVRCP 时耳机报一次；起来时 `Volume` 已经不是满格也算），audiod 才知道它支持，把这个输出记着的媒体音量（Kario 的，不取耳机的，一个输出一个媒体音量）写给它，写成了混音器里的媒体音量才变成 1，在那之前声音不会变响。之后用户在 Kario 里调这个输出的音量（音量键、设置）audiod 都写给耳机（`Properties.Set`，不占 audiod 的锁，排在一个 goroutine 里，同一个耳机只写最后要的）；耳机的按键改的，audiod 当成这个输出的媒体音量（`Volume` 除以 127），在 `outputs` 事件里带 `headset_volume`（输出和音量），Shell 按输出记下（`output_volumes`）、显示和音量键一样的提示条（「媒体音量 69% · Kario Buds」），不回写给耳机。不会转圈：audiod 写了以后 1 秒内报来的（bluealsa 当场报一次写的值，耳机回答时报它自己那一档，很多耳机只有 16 档）当成回答，只记下，不当成按键；回答和要的不一样时也不再写（同一个值只写一次，直到耳机自己再改）；耳机的按键改的值等于 audiod 手上的，什么都不做。只认 bluealsa 的连接发来的（`GetNameOwner`），别的进程发的同名信号不算。耳机不是媒体所在的输出时按它的音量键也记下、有提示条，换到它时音量就是它的（`programs/audiod` 的 `TestBluetoothHeadsetVolume`，`shell` 的 `TestHeadsetVolumeFromTheHeadset`）。
- 铃声、通知、闹钟的音量还是各一个，不分输出；通话（蜂窝、VoIP）的音量按输出记（§10 的「通话音量」）。

### 12.5 设备从哪来

| 设备 | 怎么发现 | 怎么放 |
|------|---------|-------|
| 3.5 毫米插孔 | 声卡的插孔检测（编解码芯片的 MBHC）是一个带开关的输入设备（「… Headset Jack」）：找 `/sys/class/input/event*/device/capabilities/sw` 里有 `SW_HEADPHONE_INSERT` 的那个，开始时用 `EVIOCGSW` 读当前状态，之后读它的事件（耳机、线路输出、麦克风三个开关，一组报告到 `EV_SYN` 才算一次变化；按 64 位内核的 `input_event` 读） | 板载声卡，经 UCM：`--ucm-headphones`（媒体用的设备，如 `Headphones`）、`--ucm-headphones-pcm`；铃声时扬声器和耳机两个设备一起开（在同一个 verb 里时）；通话用 `--ucm-call-headphones`，耳机带麦克风时 `--ucm-call-headset-mic` 换掉 `--ucm-mic`，静音时去掉的也是它 |
| USB 音频设备 | 每半秒看一次 `/proc/asound`：有 `usbid`、`stream0` 里有 `Playback:` 的声卡（snd-usb-audio 的）；`stream0` 里还有 `Capture:` 就是带麦克风的耳机。内核插拔时自己增删这些目录，不用 udev（audiod 也就不用连 udev 的套接字）。只能录音的 USB 麦克风不算输出 | 自己的 aplay，`plughw:<卡号>,0`。有 UCM 配置的（alsa-ucm-conf 给一些 USB 设备写了 `HiFi`）插上时先 `alsaucm -c hw:<卡号> set _verb HiFi`，没有就用通用的（直接放）。采样率按它的 `stream0` 里每个备用设置的精确采样率协商（§9.5），混音器那条路由 `plughw` 转换。拔掉后它的 aplay 停掉 |
| 蓝牙耳机（A2DP） | 2026-12-23 起（**未上真机**）。bluez-alsa 的守护进程 bluealsa（MIT，meta-phone 的配方 `bluealsa_4.3.1.bb`，只有 SBC）是手机这一侧的 A2DP 发送端（`-p a2dp-source`）：耳机在「设置 › 蓝牙」里配对、连上以后，BlueZ 把 A2DP 的连接交给它，它在系统总线上报一个 PCM（`org.bluealsa`）。audiod 连系统总线，开始时和每次 `PCMAdded`、`PCMRemoved`、bluealsa 起来或停掉（`NameOwnerChanged`）时问一遍 `Manager1.GetPCMs`，`Transport` 是 `A2DP-source`、`Mode` 是 `sink` 的每个都是一个耳机，按它的地址认（`bt:<地址>`），名字是它在 BlueZ 里的别名（`Device1.Alias`，就是设置里显示的那个；BlueZ 不说时提示条写「蓝牙音频」）。bluealsa 没在跑或总线断了就没有蓝牙耳机，10 秒后重连（`programs/audiod/bluetooth.go`）。这种输出只放媒体（`route.Output.MediaOnly`）：通话不跟过去（§12.1） | 自己的 aplay，`bluealsa:DEV=<地址>,PROFILE=a2dp`：bluealsa 的 ALSA 插件，外面套了 `plug`，混音器的 48 kHz 重采样成连接的采样率（SBC 一般 44.1 或 48 kHz）。只走混音器那条路：比特完美、DoP、原生 DSD 都不送给它（`alsaSink.mixed`，不探测它的硬件参数），编码以前反正是 16 位。音量见 §12.4 的蓝牙耳机：耳机报过自己的音量（AVRCP 的绝对音量）以后调耳机的，在那之前和不支持的耳机在混音器里调（bluealsa 带 `--a2dp-volume`，从不把音量乘进样本）。断开时它的 aplay 停掉，在放媒体的话媒体暂停，和拔掉 USB 解码器一样（§12.2） |
| 自测的替身 | audiod 带 `--sim-outputs` 时接受 `output.sim`，`outputs` 里 `sim` 为真。自测的 Shell 是无头的，自己起服务，它起的 audiod 带这个标志：开发机上是这样，QEMU 的开机自测也一样（跑的 `phone-shell --cts` 是无头的；镜像里的 `phone-audiod.service` 在 `phone.selftest=1` 时不启动），所以这个用例在 QEMU 里照常跑、通过，不是跳过（2026-11-28 QEMU 开机自测的日志：「音频输出」PASS，1.5 秒）。手机上由 unit 起的 audiod（不跑自测的 QEMU 也是）不带它；脚本用 `--mode system` 驱动这样的 audiod 时，这个用例跳过（`require-sim-outputs`） | 板载那个输出端 |

audiod 的接口：`outputs`（接着什么；媒体、VoIP 通话、蜂窝通话、铃声各到哪；通话用哪个麦克风；媒体在当前输出上的音量、是不是绝对音量；USB 设备用 UCM 还是通用配置）；`output.pick {id}`（`""` 是自动）；`volume` 多了 `output`（输出的 key，空是扬声器）；`state` 里也有 `outputs`。每次变化广播 `outputs` 事件，`noisy` 是因为它断开而暂停了媒体的那个输出，`headset_volume`（`{output, level}`）是耳机的按键改了它那个输出的媒体音量（§12.4）。

### 12.6 板子要配什么

带 3.5 毫米插孔的板子在 audiod 的参数里加 `--ucm-headphones`（媒体不在同一个 PCM 上时再加 `--ucm-headphones-pcm`）、`--ucm-call-headphones`、`--ucm-call-headset-mic`，值来自它的 UCM 配置。现在还没有板子配：QCM6490 的两块参考板 2026-12-13 起有了 `[audio]`（设计的值），可它们的 UCM 配置（[24](24-sku-framework.md) §9.13）还没有耳机的设备；6T 没有插孔。要配时：板子文件的 `[audio]` 加 `headphones`、`headphones_pcm`、`call_headphones`、`call_headset_mic`，`tools/sku.py` 加对应的机器变量（`PHONE_AUDIO_UCM_HEADPHONES` 等），机器的 audiod drop-in（6T 的是 kario-bsp 的 `meta-kario-qcom/recipes-bsp/phone-qcom/files/phone-audiod-ucm.conf.in`）带上这几个参数，`programs/shellcmd` 的 `privateAudio` 也带上。内核要有 `CONFIG_SND_USB_AUDIO` 和 USB 主机控制器；6T 的主线内核 USB 只做设备，6T 上 USB 音频接不上。

### 12.7 测试

| 内容 | 在哪 | 结果 |
|------|------|------|
| 策略 | `audio/route` 单元测试 | 耳机、USB 解码器、蓝牙依次接上，各自放媒体，通话跟着（有麦克风用它的）；媒体在 USB 上时蜂窝通话走插孔，没有插孔走听筒；铃声两处一起响；拔掉正在用的才暂停；选择、新设备压过选择、拔掉选中的回到自动；免提；同一个设备再报一遍 |
| 混音器 | `audio` 的 `TestNoisy` | 断开时暂停的媒体，铃声停了也不自己继续 |
| UCM | `audio/ucm` 的 `TestJack`、`TestNoJackInProfile`、`TestVoIP` | 媒体到耳机、铃声两个设备一起开、通话走耳机和耳机的麦克风、静音去掉耳机的麦克风、没有麦克风的耳机用手机的、通话中拔掉回到听筒；配置里没有耳机设备时不动；VoIP 通话在听筒、免提、耳机上用它们的通话设置，在 USB 上用放音的 |
| audiod | `programs/audiod` 的 `TestScanUSB`、`TestPlaybackControl`、`TestJack`、`TestOutputsPlugUnplug`、`TestTargets`、`TestTargetsJack`、`TestSim`、`TestVoIPRoute` | 假的 `/proc/asound`（板载声卡、解码器、USB 耳机、USB 麦克风）、假的 sysfs 和输入事件、假的 amixer：插上当场换、各自的音量、绝对音量调硬件不动样本、拔掉没在用的不暂停、拔掉在用的暂停而且铃声后不恢复；铃声时写两个声卡的 aplay，媒体只写解码器的，蜂窝通话写板载的；插孔经 UCM 的三种设置；6T 上 VoIP 通话跟着它的流、免提、USB 耳机、蜂窝通话换声卡的设置 |
| Shell | `shell` 的 `TestAudioOutputs` | 提示条；音量键调当前输出的音量、按输出记；设置里显示当前输出的；选择的列表 |
| 蓝牙耳机 | `audio/route` 的 `TestMediaOnly`；`programs/audiod` 的 `TestBTAddress`、`TestBTHeadsets`、`TestBluetoothOutputs`、`TestSimBluetooth`、`TestFollowBluealsa`；`shell` 的 `TestBluetoothHeadsetOutput` | A2DP 耳机接上就放媒体，铃声在扬声器和它上一起响，VoIP 和蜂窝通话不跟过去（插着 USB 耳机就走它和它的麦克风，没有就走听筒），选了这个耳机通话也不去；bluealsa 的 PCM 里只认手机当 A2DP 发送端的那种；耳机的 aplay 只放混音器的输出（不探测、不比特完美）；断开时媒体暂停、它的 aplay 停掉（以前 `unplug` 只认 USB 设备的 PCM，蓝牙的不会停）；测试自己的 dbus-daemon 上的假 bluealsa 和假 BlueZ：起来时就有的耳机、`PCMAdded` / `PCMRemoved`、bluealsa 停了又起来（调用没人拥有的名字时总线答 `NameHasNoOwner`）、总线断开后耳机都去掉；名字是 BlueZ 里的别名，没有时 Shell 写「蓝牙音频」；自测替身里没有麦克风的蓝牙设备当 A2DP 耳机 |
| 蓝牙耳机的音量和按键 | `programs/audiod` 的 `TestBluetoothHeadsetVolume`、`TestBTHeadsets`；`shell` 的 `TestHeadsetVolumeFromTheHeadset`、`TestBluetoothHeadsetButtons`；`paint` 的 `a_headsets_keys` | 测试自己的 dbus-daemon 上的假 bluealsa，PCM 的 `Volume` 写了当场报一次、20 ms 后再报耳机自己那一档（16 档）：耳机没报音量时不写、混音器调；报了以后写这个输出的音量（0.4 是 51），写成了混音器才到 1；Kario 改的写给耳机，回答（48、72）不当按键、不再写；1 秒后耳机按到 88：输出的音量是 88/127，带 `headset_volume` 的事件只有一个，不回写；别的连接发的信号不算。Shell：记进 `output_volumes`、提示条「媒体音量 69% · Kario Buds」，下一次音量键从 69% 调到 80%；锁着、屏幕关着时连上的「Kario Buds (AVRCP)」不被拦、不算键盘，它的音量键调媒体音量、播放键让 audiod 暂停，屏幕一直关着，拨号、数字、确定、挂断、Tab 都丢掉；手机自己的播放键屏幕关着也直接起作用。渲染器：`KEY_PLAYCD`、`KEY_PAUSECD` 是播放 / 暂停，按住重复也只发一下。旧代码上都失败（Go 的编不过；行为上：耳机的音量 Kario 不知道，AVRCP 设备锁着时连上播放键被拦，按住播放键每次重复都发） |
| 映像 | `scripts/yocto-check.py`（bluealsa 的 unit：自己的用户 9830、OOM 位置、不受看门狗管的理由、`AF_BLUETOOTH` 的理由）；`tools/productcheck.py` 的 bus、services 检查（`tools/svcaccess.py` 一行：phone-audiod 调得到 `org.bluealsa`）；自测「蓝牙耳机的声音（A2DP 的发送端）」（不要虚拟的对端，6T 上也跑） | QEMU 上 ✓（2026-12-23，云主机的 `make yocto-build`、`make yocto-selftest`）：bluealsa 以自己的用户起来、BlueZ 收下它的端点，手机的适配器提供 A2DP 的音源。两个虚拟控制器之间的 A2DP 流**未实现**（§12.8） |
| 自测 | `shell/selftest.script` 的「音频输出」 | 开发机 ✓，QEMU 开机自测 ✓：放着音乐插替身耳机、替身 USB 解码器，媒体各自换过去，VoIP 通话到解码器、用手机的麦克风；拔掉解码器音乐暂停、有提示条；按播放键在耳机上继续；命令面板打开输出选择选扬声器；拔掉没在用的耳机音乐不停；收拾回原样 |
| 真机 | — | **未上真机** |

### 12.8 还没做的

- **QEMU 里真的热插拔 USB 解码器**：QEMU 有 `-device usb-audio`（USB Audio Class 1，48 kHz 立体声，只放音），测试脚本也有 QMP 套接字（`qemu-buttons.py` 已经经它触摸屏幕）。要做的：客户机内核加 `CONFIG_SND_USB_AUDIO` 和 `CONFIG_USB_XHCI_HCD`；`qemu-selftest.sh` 加 `-device qemu-xhci` 和第二个 `-audiodev`；自测加一种请求（像 `PHONE-SELFTEST-TOUCH` 那样），由 `qemu-buttons.py` 经 QMP `device_add usb-audio,id=…`、`device_del` 回应；用例检查 audiod 认出 `usb:<卡号>`、音乐换过去、拔掉暂停。不能开机就接上：audiod 会把媒体都放到 USB 上，`audio-check.py` 录的 virtio 声卡里就没有音乐了。这次不许跑 QEMU，所以只写在这里，**未实现**。
- **蓝牙耳机上的通话（HFP、HSP）**，**未实现**。A2DP 只有手机到耳机一个方向，SBC 编码加上耳机的缓冲有一两百毫秒的延迟，所以通话不走 A2DP（`route.Output.MediaOnly`；安卓也一样：A2DP 放音乐，通话要 HFP）。要做的分两种通话：
  - **VoIP 通话**（声音在 audiod 的混音器里）：bluealsa 加 `-p hfp-ag`（宽带语音的 mSBC 要 spandsp），BlueZ 交来 HFP 的 SCO 连接，bluealsa 给出 `bluealsa:DEV=<地址>,PROFILE=sco` 的放音和录音 PCM；audiod 把这样的耳机报成带麦克风、能放通话的输出（不是 `MediaOnly`），VoIP 的放音写它、麦克风从它读。bluealsa 的 D-Bus 策略要加 `org.bluez.ProfileManager1`。
  - **蜂窝通话**：高通的手机（6T 的 SDM845、QCM6490）上基带的声音在 ADSP 里直接到编解码芯片（§10、§12.1），不经过 Linux，所以 bluealsa 拿不到。走蓝牙耳机有两条路：DSP 自己的蓝牙口（安卓的高通平台这么做：ADSP 的 PCM / SLIMbus 口接蓝牙芯片的 SCO，要 DSP 固件和内核的 q6afe 都支持，主线内核没有这条路由）；或者在 audiod 里转送：DSP 把通话的下行声音交给 Linux（像 Incall Record 那样的 PCM 口），audiod 写进 SCO，再把耳机麦克风的声音写回 DSP 的上行（像 Incall Music 那样的口），要 6T 的 DSP 有这两个口、主线的 QDSP6 驱动给它们 DAI 链接，延迟也要量。两条都要先在真机上弄清 DSP 有什么。
- 蜂窝通话走 USB 耳机（要 DSP 的 USB 端口，或者在 audiod 里转送基带的 PCM，和上面蓝牙的第二条路一样）。
- **AAC、aptX、LDAC**：只构建 SBC。bluez-alsa 的 AAC 只能用 fdk-aac，它的许可（Fraunhofer 的 FDK AAC 许可）不是自由软件的许可，Kario 的构建也没有它所在的 meta-multimedia 层（FFmpeg 的 AAC 编码器 bluez-alsa 不用；带专利的格式的开关见 [11](11-platform-architecture.md) §18.1）；aptX、LDAC 的编码器也不是自由软件。
- **耳机的音量（AVRCP 的绝对音量）和按键**：2026-12-25 实现（§12.4、§4.1），**未上真机**（[45](45-6t-checklist.md) §14.146 第 8 步，第 019b 轮）。还剩的：（一）bluealsa 要在 BlueZ 上 `Properties.Set`（设传输的 `Volume`），总线策略分不出是哪个接口的属性，所以它能设 BlueZ 的任何属性（开关适配器、可被发现、信任设备），比以前宽（[17](17-app-sandbox.md) §5.8，问了 owner）。（二）耳机的音量一直是满格、连上时也报满格的，第一次按它的音量键才知道它支持，这一下只是把 Kario 的音量交给它，听着没变。（三）Kario 写了以后 1 秒内耳机上按的音量键当成回答，丢掉。（四）Kario 不向 BlueZ 报播放状态（没有 `MediaPlayer1`），耳机不知道在不在放，它的播放键和暂停键都是切换；耳机显示不了曲名。（五）安卓对报了绝对音量、实际乱调的耳机有一份黑名单，Kario 没有；碰到了要加。（六）按住耳机的上一首、下一首，内核的自动重复让它一首接一首地跳，没有快进、快退。（七）BlueZ 经 uinput 把耳机的按键做成输入设备，内核没有 `CONFIG_INPUT_UINPUT` 就没有：构建机上配置过的 QEMU、6T、QCM6490 的内核都有（2026-12-25 核对），`phone-radio.cfg` 现在给每个内核打开它，`tools/kernel-contract.py` 缺了报 `bt-buttons`（§4.1）。
- **改名**：耳机在「设置 › 蓝牙」里改了名字，正在用的输出要等它下次连上才换名字（audiod 只在连上时读别名）。
- **QEMU 上真的 A2DP 流**：两个 btvirt 虚拟控制器之间 L2CAP 是通的（换机的 OBEX 就走它），A2DP 也走 L2CAP，所以做得到：对端起一个 `bluealsa -i hci<对端> -p a2dp-sink -B peer`（策略允许它拥有 `org.bluealsa.peer`），手机配对、连上它，audiod 报出这个耳机，放音乐，对端用 `arecord -D bluealsa:DEV=<手机的地址>,PROFILE=a2dp,SRV=org.bluealsa.peer` 录到声音。这次只有 bluealsa 起来、BlueZ 收下端点的用例，**未实现**。
- **换成 PipeWire**（§8）：bluealsa 是过渡。换的时候它退出映像（`yocto/kas/no-bluetooth-audio.yml` 已经能去掉它），PipeWire 的 BlueZ 模块接手 A2DP 和 HFP，audiod 的 `bluetooth.go` 改成从 PipeWire 拿耳机。
- 真的麦克风（§7）：「通话用哪个麦克风」现在只是策略的回答，录音仍是模拟的。
- 只有按键的手机上的输出选择入口（§12.3）。
- 板子的配置（§12.6）。

