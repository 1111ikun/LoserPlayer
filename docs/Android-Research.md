# Loser Player 安卓移植调研

Windows 0.7.3　·　Android 手机与 Android TV　·　2026 年 12 月 19 日

## 一套核心，手机和电视各有界面

**建议用 Kotlin 和 Jetpack Compose 开发安卓端，保留现有 Go 引擎。** 手机与电视共用登录、媒体库、播放会话、网络、缓存和统计。手机用 Material 3，电视用 Compose for TV。先用 libmpv 验证原画直放和字幕能否对齐 Windows 版，再让 Media3 ExoPlayer 承担适合系统硬解的片源。

> **首轮验证**　分别用遥控器和触屏打开同一部影片，拖动、退出再续播，两端都能命中本机已有的视频区间，代理节点和流量也都记在正确的账号下。这比先画完首页更能降低移植风险。

### 为什么适合这个项目

| 路线 | 可以保留的部分 | 对本项目的取舍 |
|---|---|---|
| **Kotlin + Compose + Go** | 共用现有接口、分流、缓存、统计。两个安卓应用再共用播放器控制层 | 电视焦点、系统媒体键、音频焦点和视频画面由安卓原生组件处理 |
| Rust + Slint 继续做界面 | 部分窗口组件和 Rust 状态逻辑 | [Slint 1.19.1 有安卓后端](https://docs.rs/slint/1.19.1/slint/android/index.html)。现有桌面布局、窗口句柄、鼠标交互和 Lua 控制栏仍要适配，电视焦点和系统集成工作量较大 |
| Flutter + Go | 两个安卓界面能共享部分组件 | 如果近期还要开发 iOS，可再评估。当前仍要接入[安卓原生视频视图](https://docs.flutter.dev/platform-integration/android/platform-views)、遥控器和两种内核，多维护一层桥接 |
| 全部改写成 Kotlin | 安卓工程语言更统一 | 需要重做并重新验证 MG 路由、Emby 兼容、代理订阅和超大文件缓存，后续还得同步 Windows 的修复 |

### LinPlayer 的做法与值得调整的地方

核对了 LinPlayer 的 [Android 工程](https://github.com/zzzwannasleep/LinPlayer/blob/0977fc2368757b0312b80e9e7ceaba929f6b2434/apps/android/settings.gradle.kts)。它把 `mobile`、`tv` 和 `shared` 分开，在[原生桥接层](https://github.com/zzzwannasleep/LinPlayer/blob/0977fc2368757b0312b80e9e7ceaba929f6b2434/apps/android/shared/src/main/kotlin/xyz/linplayer/app/core/Native.kt)接入核心和 mpv。[默认设置](https://github.com/zzzwannasleep/LinPlayer/blob/0977fc2368757b0312b80e9e7ceaba929f6b2434/apps/android/shared/src/main/kotlin/xyz/linplayer/app/data/UiPrefs.kt#L103)选 mpv，也提供 [ExoPlayer](https://github.com/zzzwannasleep/LinPlayer/blob/0977fc2368757b0312b80e9e7ceaba929f6b2434/apps/android/shared/src/main/kotlin/xyz/linplayer/app/ui/player/ExoEngine.kt#L82-L114) 和 [libass 字幕处理](https://github.com/zzzwannasleep/LinPlayer/blob/0977fc2368757b0312b80e9e7ceaba929f6b2434/apps/android/shared/src/main/kotlin/xyz/linplayer/app/ui/player/Libass.kt)。

建议借鉴模块划分和双内核。Loser Player 已有按偏移读取的接口，可以让两个内核直接共用它，省去给手机开放本地 HTTP 端口的需要。电视端按 [Android TV 组件指引](https://developer.android.com/training/tv/playback/compose)独立设计焦点与间距。

**交付形态**　同一仓库构建手机版和电视版，沿用 Windows 的产品名称、海报风格和设置用语。优先覆盖 ARM64 手机和 ARM64、32 位 ARM 电视盒子。

---

## 现有引擎的安卓试编译

基于本机 **Loser Player 0.7.3** 的 `engine/` 副本进行。保留项目的 mihomo、SQLite、缓存和原版 Emby/MG 代码，未改 Windows 源码或线上服务。本次没有登录生产账号。

| 安卓架构 | 源码试编译结果 | 引擎动态库大小 | JNI 和 mpv 链接 |
|---|---|---:|---|
| arm64-v8a | 原代码通过 | 36.65 MiB | 通过 |
| armeabi-v7a | 副本改一处类型后通过 | 34.68 MiB | 通过 |

### 找到的具体问题

32 位 ARM 的文件系统块大小是 32 位整数。当前 `engine/space_linux.go` 第 10 行与 64 位的可用块数相乘，导致编译失败。试验副本把两项都转成 64 位后通过。

```go
return int64(info.Bavail) * int64(info.Bsize), true
```

这个改动只解决了编译。后续还需在 32 位盒子上验证超过 2 GiB 和 4 GiB 的文件偏移、30 GiB 影片的拖动、磁盘不足和进程中断恢复。界面到原生层的文件偏移、时间戳和流量累计值全程使用 64 位。

### 检查范围与边界

- 用 Go 1.26.5、[Android NDK r28c](https://github.com/android/ndk/wiki/Unsupported-Downloads) 和 [API 24 的 ARM 编译器](https://developer.android.com/ndk/guides/other_build_systems)交叉构建。启用 CGO，沿用项目的 no_tailscale、no_easytier 和 no_zerotier 标签，生成 `c-shared` 动态库。
- 两个库都导出了 `LPCall`、`LPImage`、`LPFree`、`LPRead`、`LPCancel`。用临时 C 测试桥接 JNI 直接缓冲区和 [mpv 自定义流接口](https://github.com/mpv-player/mpv/blob/v0.40.0/include/mpv/stream_cb.h)，两种架构均能解析链接符号。[LinPlayer 提供的 mpv 库](https://github.com/zzzwannasleep/LinPlayer/tree/0977fc2368757b0312b80e9e7ceaba929f6b2434/apps/android/shared/src/main/jniLibs)只用于检查链接，正式包应使用来源可审计的构建。
- 两个引擎库的 ELF 加载段均为 16 KiB 对齐。最终还要核对每个依赖库、APK 打包对齐，并按 [Android 官方指引](https://developer.android.com/guide/practices/page-sizes)在 16 KiB 环境运行。

> **结论的边界**　已有证据支持复用 Go 引擎。还没有生成 APK，也没有在手机或电视上执行 JNI、解码视频、测试字幕或测量起播时间。表中大小为未压缩的 Go 动态库，不包含 mpv、FFmpeg、界面或其他资源。

建议按 [CPU 架构分包](https://developer.android.com/build/configure-apk-splits)。开发时以 Android 7.0 起步验证，实际最低版本等待播放库、设备占比和测试结果确定。

---

## 两个播放内核如何选择

设置提供 **自动、系统播放（ExoPlayer）、兼容播放（mpv）**。开发时先打通 mpv，两种内核都完成验收后再默认自动。每次只运行一个内核，沿用同一份播放会话。

| 播放场景 | 优先路径 | 需要核实的结果 |
|---|---|---|
| 常见 MP4、MKV，普通文本字幕 | Media3 ExoPlayer + MediaCodec + SurfaceView | 硬解首帧、功耗、长时间掉帧、快进后音画同步 |
| 复杂 ASS/SSA、卡拉 OK、嵌入字体 | libmpv + FFmpeg + libass，能硬解时仍优先硬解 | 字体回退、样式、定位、动画、字幕偏移及切轨 |
| 内封 PGS、外挂 SUP、特殊封装 | 首版优先 mpv，普通内封 PGS 可以单独验证系统路径 | 外挂文件按二进制处理，验证字幕出现、消失和跳转同步 |
| HDR10、HLG、杜比视界 | 先核对片源、解码器和显示链路，再优先走支持该格式的系统路径 | 分别检查实际解码、屏幕输出模式、颜色与亮度 |
| 杜比视界同时带复杂 ASS | 优先保留原生视频输出，评估 ExoPlayer 叠加 libass | 叠加尚未验证时，允许手动选保留画质或字幕效果 |
| 电视接功放、回音壁或蓝牙耳机 | 按当前音频输出能力选直通或解码到 PCM | 逐项验证 E-AC-3、TrueHD、DTS、Atmos 和热插拔 |

### 哪些能力无法靠换内核保证

[Media3 支持多种字幕与 HDR 封装](https://developer.android.com/media/media3/exoplayer/supported-formats)，也有 [PGS 解析器](https://github.com/androidx/media/blob/release/libraries/extractor/src/main/java/androidx/media3/extractor/text/pgs/PgsParser.java)。能识别 ASS 文件，仍需另测 [libass](https://github.com/libass/libass) 特效、字体和时间轴。MG 继续请求原始字幕。服务端已转成 WebVTT 的特效无法在客户端还原。

[Android HDR 播放](https://developer.android.com/media/grow/hdr-playback)依赖解码器和显示设备。优先使用 [SurfaceView](https://developer.android.com/media/media3/ui/surface)。杜比视界要分别测 Profile 5、7、8 和封装组合。不能假定所有片源都有可用 HDR10 基层。只有确实能正确映射颜色且性能够用时才尝试软件解码，否则提示切换版本。4K 软件解码可能造成过热和严重掉帧。

### 切换时保留用户的位置

只对解码、容器或渲染失败自动换核一次。网络、登录和代理失败分别提示。保留选定版本、播放位置、音轨、字幕和本地缓存，先释放旧解码器。上报和计费沿用同一会话。电视还应根据[音频设备变化](https://developer.android.com/training/tv/playback/audio-capabilities)重新选择输出，刷新率匹配作为可选项，按[系统结果](https://developer.android.com/media/optimize/performance/frame-rate)显示。

---

## 同一份视频只走一套读取逻辑

**所有页面、图片、视频和字幕都交给现有 Go 引擎发请求。** 安卓端只传服务器标识、媒体版本和播放会话编号。界面不保存带令牌的直链。播放器内核按偏移读取数据，统一决定何时下载、缓存和统计。

### 播放和预读的关键接口

1. **选片时授权**　沿用 `engine/session.go` 的 `play` 和 PlaybackInfo，保留登录隔离与版本校验。同步准备解码器和渲染表面。有效缓存先读磁盘，缺哪段再请求哪段，避免为了判断线路增加 HEAD 或测速请求。
2. **两个内核共享读取接口**　mpv 通过 `mpv_stream_cb_add_ro` 直接调用 `LPRead`。ExoPlayer 接入[自定义 DataSource](https://developer.android.com/media/media3/exoplayer/customization)，根据 [DataSpec 的位置和长度](https://developer.android.com/reference/androidx/media3/datasource/DataSource)按需读取。明确区分读到末尾、取消和失败。视频字节走原生缓冲区，控制命令才走 JSON。
3. **预读由播放状态驱动**　现有 `stats` 调用还负责触发 `engine/ahead.go` 的后台预读。安卓要从播放会话持续上报就绪、暂停、拖动、已缓冲秒数或字节，不能只在用户打开信息栏时调用。播放器只保留短时解码队列，视频盘缓存只用现有 `.lpvideo`。
4. **分开处理切换和释放**　当前 `LPCancel` 会取消整个流。新增按读取任务取消的能力，区分一次读取结束和整场播放结束。拖动、转屏、进入画中画及换核时保存会话，最终退出再停止上报和释放缓存。控制层可用 [MediaSession](https://developer.android.com/media/media3/session/player) 统一接入媒体键。

### 分流和缓存要与 Windows 保持一致

| 来源或操作 | 应保留的行为 |
|---|---|
| MG、本地与网盘 | 本地自适应，网盘长 Range，明确启用 VFS full 时单段最多 128 MiB。按实际响应校正提示 |
| 旧版分流、其他 Emby | 识别 `lp_route=legacy-local` 和 `legacy-cloud`。无标记走自适应，绝不按域名猜存储类型 |
| 页面和播放分离 | 登录和图片走页面线路，视频与外挂字幕按播放线路选择。同域也能按用途选线路。302 跨域后重选出站，面板登录头不得跨域转发。代理故障不静默改为直连 |
| 缓存与清理 | 大小、时间、百分比三项取最大目标，再受设备容量和安全余量限制。超过上限复用中段并保留头尾。清理保护正在播放的文件 |
| 信息与统计 | 显示实际节点、直连或直连-CF 优选、当前速度、已下载与本地复用。用网络实际接收量计流量，避免缓存命中重复计费 |

---

## 功能对齐与安卓端调整

| Windows 功能 | 手机体验 | 电视体验 |
|---|---|---|
| 服务器、账号、收藏、搜索 | 支持系统输入、粘贴和账号切换 | 遥控器完整操作，可追加手机扫码授权，保留手动登录 |
| 首页、媒体库、轮播 | 海报按屏幕宽度解码，预取相邻背景 | 焦点移动立即反馈，停留后加载大图。返回原卡片和原滚动位置 |
| 详情、选集、完整简介 | 点简介展开，滑动选季选集 | 确认键展开简介，可滚动阅读，返回依次关闭面板、详情和上层页面 |
| 暂停、快进、倍速、预览 | 横竖屏、手势、锁屏防误触、系统画中画 | 方向键长按定位，松开才跳转。支持媒体键，进度预览优先用章节图 |
| 字幕、音轨、连播 | 记住每剧偏好，片头跳过、片尾倒计时、下一集和定时停止 | 同样功能放进可聚焦的侧栏，最后 5% 出现下一集，默认关闭自动连播 |
| CF 优选、订阅、统计 | 实际下载测速，计费网络先提醒 | 用电视当前网络独立测速，允许切换本次线路，显示节点和流量 |

Windows 的 `src/play.rs` 和 `ui/controls.lua` 仍负责部分选集、跳过和控制栏逻辑。建议将通用规则提取为可测试的共享函数，触控和遥控分别实现。

### 首页和详情如何保持流畅

沿用 Emby 的 OrderedViews、MG 的 Views 和各库 Latest 的返回顺序。先显示可信的本地预览与可点击内容，再刷新数据。收藏立即反馈，失败回滚。演员和更多类似使用页面栈，返回恢复原焦点。电视端必须对所有操作做[纯遥控器测试](https://developer.android.com/training/tv/get-started/navigation)。

图片用 [Coil 自定义 Fetcher](https://coil-kt.github.io/coil/image_pipeline/) 调用 `LPImage`，复用 Go 的请求合并、账号隔离和磁盘缓存。安卓负责按实际尺寸解码和内存复用。先加载当前可见区域，用户快速滚动时取消已离屏任务。按[电视实际 UI 分辨率和内存](https://developer.android.com/training/tv/playback/memory)限制大图。

### 三端共享什么数据

播放进度和收藏继续由对应的 Emby/MG 服务同步。本机流量、SQLite 播放统计和视频缓存按设备记录，统计默认 30 天，可调 7 至 180 天。迁移账号可复用带口令的 `.lpvault` 格式，代理订阅独立保存。Windows 的 DPAPI 文件无法直接复制给安卓使用。

手机的[系统画中画](https://developer.android.com/develop/ui/views/picture-in-picture)需要 Android 8.0 及以上并检查设备支持。若开放后台音频，用 [MediaSessionService](https://developer.android.com/media/media3/session/background-playback) 管理前台服务和音频焦点。

---

## 安卓设备上的容量、网络与安全

### 建议保留缓存算法，调整出厂值

| 场景 | 建议初始值 | 设计依据 |
|---|---|---|
| 手机，非计费网络 | 预读 20%，视频上限 4 GiB | 支持手动调整到 20 GiB 或更高，受实际剩余空间约束 |
| 普通电视、低容量盒子 | 预读 20%，上限 2 GiB，空间紧张时再下调 | 首次播放检查可用空间，写入失败退回小内存队列。给系统留足余量 |
| 计费网络和热点 | 默认只保留短缓冲，允许本次放开大额预读 | 按[系统的计费标志](https://developer.android.com/develop/connectivity/network-ops/reading-network-state)判定。CF 手动测速前提示，每轮最多接收 200 MB 样本 |

以 **30 GiB 影片** 为例，20% 的目标是 6 GiB。若电视上限是 2 GiB，视频数据与索引合计仍受 2 GiB 约束。播放向前推进时淘汰较旧区间，倒退到已淘汰的位置需要重新下载。以上是建议值，Windows 当前的 20 GiB 上限保持原样。

如果把 Windows 上限直接设为出厂值，小容量电视容易在预读中耗尽剩余空间。建议按设备余量再次收紧写入预算，预留空间不足时暂停预读，优先满足当前播放。

### 已定位的安卓适配点

- **保护账号和订阅**　`engine/accounts_other.go` 的加密占位会返回错误，`network.go` 只在 Windows 上持久化。用 [Android Keystore](https://developer.android.com/privacy-and-security/keystore) 管理密钥，为账号、代理和首页预览分别加密。敏感数据写入[不参与系统自动备份的目录](https://developer.android.com/identity/data/autobackup)。SQLite 的明文播放记录也要隔离、可清除。
- **管理本地文件**　由应用注入[私有存储路径](https://developer.android.com/training/data-storage/app-specific)，提供内部空间和可用外部卷选项。字幕临时文件独立清理。用[系统文件选择器](https://developer.android.com/training/data-storage/shared/documents-files)导入导出备份。外接盘需验证随机读写、拔出和容量变化。
- **区分设备和服务器**　修改 `client.go` 中固定的 Windows 设备名，保留 LoserPlayer 客户端标识，各端使用独立设备 ID。优先 HTTPS，旧 HTTP 服务器由用户逐个启用，Go 层同步执行[明文访问策略](https://developer.android.com/privacy-and-security/security-config)。面向 Android 17 且目标 API 达到 37 时，直连局域网服务器需处理[本地网络授权](https://developer.android.com/privacy-and-security/local-network-permission)。
- **与其他代理共存**　继续使用 mihomo 的进程内出站，不申请 [VpnService](https://developer.android.com/develop/connectivity/vpn)，不改系统代理、DNS 或路由。现有系统 VPN 仍可能接管底层连接。网络切换时让旧连接失效并重新验证优选 IP，CF 仅测 IPv4，按真实下载速度排序。测速样本与视频流量分开统计。

---

## 实施顺序和验收标准

建议先让一台手机和一台电视都能从 Emby、MG 播出同一组测试片。前期只做必要的登录、选片和调试信息。两端都验证成功后，再集中做界面和功能对齐。

| 阶段 | 建议投入 | 达到什么结果再继续 |
|---|---:|---|
| **P0　验证播放链路** | 1–2 人周 | 接入应用目录、账号和 JNI，在两类真机跑通 mpv 和 ExoPlayer 的自定义读取。确认分流、首帧、拖动、复播、退出和切核 |
| **P1　两个可试用版本** | 4–6 人周 | 手机与电视完成首页、媒体库、收藏、详情、选集、续播、全屏控制、字幕与系统媒体键。两端共用业务与会话代码 |
| **P2　功能对齐与回归** | 4–7 人周 | 补齐节点订阅、优选、统计、缓存管理、备份、片头片尾、定时与内核选择。完成低内存、HDR、音频、网络切换和长时间测试 |

按 1 名熟悉 Android 播放、JNI 和 Go 的工程师估算，合计 **9–15 人周**。假设能获得测试设备、沿用现有服务接口和合适的第三方组件。设备特定兼容问题、许可证方案变更、商店审核与新增转码能力另计。P0 完成后根据真机数据重新估算。

### 验收看实际结果

1. **起播与交互速度**　两类设备分别测试冷启动、热首页、详情点击、首次播放和缓存续播。每类固定条件重复至少 20 次，记录中位数与 P95。建议在稳定局域网的标准 1080p 片源上，以操作反馈 P95 低于 100 ms、命中缓存后续播首帧中位数低于 1 秒为首轮目标。授权时间也计入。
2. **流量与线路**　复播命中区间不重复下载正文，缺口和必要的授权、索引请求分开统计。核对原版 Emby、旧标记、本地 MG、网盘、同域和跨域 302。切核不重复上报，清缓存不删当前视频，断网不偷偷绕过代理。
3. **真机覆盖**　至少覆盖一台 ARM64 手机、一台 32 位低内存盒子和一台有 HDR 或杜比视界的电视设备。检查遥控器焦点、连续换集、外挂 SUP、内嵌字体、30 GiB 影片拖动、切后台、低磁盘和音频切换。

### 正式分发前的决定

当前以 Windows 的原画直放能力为基线，HLS、服务端转码和完整离线下载另行立项。立项时先核对 [mihomo GPLv3](https://github.com/MetaCubeX/mihomo/blob/v1.19.35/LICENSE)、[mpv 构建许可](https://github.com/mpv-player/mpv/blob/master/Copyright)和 [FFmpeg 组件许可](https://ffmpeg.org/legal.html)。若计划闭源发行，应先审查实际链接方式和源码交付义务，必要时更换依赖。
