# Android 客户端架构

手机、平板与电视使用同一个 Android 工程，通过 `mobile`、`pad` 和 `tv` 三个构建变体生成独立应用。三者共用 Kotlin、Compose、JNI 和 Go 播放引擎，界面和输入方式按设备调整。安装、操作和编译步骤见 [Android 使用指南](../android/README.md)。

## 界面与输入

手机和平板使用触控控件，横屏时可以滑动调节窗口亮度和媒体音量。平板可用宽度从 600 dp 起启用侧栏，从 840 dp 起使用双栏登录和详情页。电视使用方向键、确认键和返回键。轮播图在获得焦点后处理左右方向键，离开轮播图后由页面继续处理焦点移动。剧集列表按需加载，支持按季选集和倒序浏览。

| 模块 | 职责 |
| --- | --- |
| `MainActivity.kt`、`HomeBanner.kt` | 登录、页面导航、首页推荐和焦点移动 |
| `Tablet.kt` | 平板自适应布局、侧栏、轮播图和详情海报 |
| `Episodes.kt`、`SourcePanel.kt` | 选集、版本、音轨和字幕 |
| `PlayerActivity.kt`、`MobileControls.kt`、`PlaybackGestures.kt` | 播放窗口、控制栏和手势 |
| `Timeline.kt`、`Playback.kt`、`VideoRoute.kt` | 进度、播放内核和解码选择 |
| `Danmaku.kt`、`DanmuTimeline.kt`、`DanmuLayer.kt` | 弹幕设置、排轨、倍速和绘制 |
| `Network.kt`、`Settings.kt`、`Updates.kt` | 线路、偏好设置和应用内更新 |
| `Core.kt`、`app/src/main/cpp/bridge.c` | Android 与原生引擎的接口 |

## 播放和读取

Media3 的 `EngineSource` 与 libmpv 的自定义流回调都通过原生引擎读取数据。引擎按服务器和请求用途选择线路，负责播放授权、跳转、分段请求、缓存与流量统计。视频地址与页面同域时也可以指定不同线路。切换内核后，已校验的缓存区间可以继续复用。

自动模式根据片源特征和系统解码支持选择路径。播放 HDR 或杜比视界时，硬件解码和屏幕输出能力需要分别判断。服务器提供的章节可在两个内核中使用。libmpv 还可以读取文件的内封章节和渲染 ASS 字幕效果。

## 弹幕绘制

参考哔哩哔哩 [DanmakuFlameMaster 的帧调度](https://github.com/bilibili/DanmakuFlameMaster/blob/master/DanmakuFlameMaster/src/main/java/master/flame/danmaku/controller/DrawHandler.java)和[绘制缓存](https://github.com/bilibili/DanmakuFlameMaster/blob/master/DanmakuFlameMaster/src/main/java/master/flame/danmaku/controller/CacheManagingDrawTask.java)，手机、平板和电视都提前测量文字、分配轨道，按可见时间范围在后台缓存文字、描边和表情。独立透明层使用 [Choreographer](https://developer.android.com/reference/android/view/Choreographer) 的帧时间更新小数坐标。无法使用独立硬件画布时改在 Compose 画布绘制。

滚动参考 [DanmakuFlameMaster 的 R2LDanmaku](https://github.com/bilibili/DanmakuFlameMaster/blob/master/DanmakuFlameMaster/src/main/java/master/flame/danmaku/danmaku/model/R2LDanmaku.java) 和 [KikoPlay 的 RollLayout](https://github.com/KikoPlayProject/KikoPlay/blob/master/Play/Danmu/Layouts/rolllayout.cpp)。同一轨道采用相同像素速度，文字越长，尾部离开屏幕越晚。排轨和显示时长使用视频时间。每次刷新只对新增的时间应用当前倍速，定位后按目标时间重新查找弹幕。

Android 13 及以上独立图层采用 [FrameData](https://developer.android.com/reference/android/view/Choreographer.FrameData) 的预计显示时刻，旧系统使用帧时间。漏掉一次刷新时，按两次刷新的时间计算位移，后续帧直接恢复匀速。重复的显示时间和偶发回退的视频时间戳不会让已显示的文字倒退。播放进度仅用于平缓校时，暂停和缓冲不累积位移。

用 `DanmakuTest` 回归 24 至 144 Hz 下的移动距离、漏帧、变速、暂停和定位。实机检查时可分别采集视频和弹幕 Surface 的呈现间隔，避免将视频帧率当成弹幕帧率。录屏会引入额外合成和编码负载，应单独验证。

## 数据与更新

登录令牌与代理配置加密保存，密钥由 Android Keystore 保护。三个应用分别维护私有存储，视频缓存和 SQLite 播放统计保留在本机。收藏和进度由所连接的服务器管理。

引擎验证更新清单和下载文件，安卓端再核对包名、版本编号及签名证书。系统安装器通过 FileProvider 临时读取所选安装包。详见 [发布说明](Releases.md)。

## 接口与依赖

- **界面与设备**　[Android TV 组件指引](https://developer.android.com/training/tv/playback/compose) · [系统画中画](https://developer.android.com/develop/ui/views/picture-in-picture) · [Android HDR 播放](https://developer.android.com/media/grow/hdr-playback) · [SurfaceView](https://developer.android.com/media/media3/ui/surface)
- **播放接口**　[自定义 DataSource](https://developer.android.com/media/media3/exoplayer/customization) · [DataSpec 的位置和长度](https://developer.android.com/reference/androidx/media3/datasource/DataSource) · [mpv 自定义流接口](https://github.com/mpv-player/mpv/blob/v0.40.0/include/mpv/stream_cb.h) · [PGS 解析器](https://github.com/androidx/media/blob/release/libraries/extractor/src/main/java/androidx/media3/extractor/text/pgs/PgsParser.java) · [libass](https://github.com/libass/libass)
- **存储与网络**　[Android Keystore](https://developer.android.com/privacy-and-security/keystore) · [系统文件选择器](https://developer.android.com/training/data-storage/shared/documents-files) · [私有存储路径](https://developer.android.com/training/data-storage/app-specific) · [系统的计费标志](https://developer.android.com/develop/connectivity/network-ops/reading-network-state)
- **构建与许可**　[API 24 的 ARM 编译器](https://developer.android.com/ndk/guides/other_build_systems) · [CPU 架构分包](https://developer.android.com/build/configure-apk-splits) · [LinPlayer 提供的 mpv 库](https://github.com/zzzwannasleep/LinPlayer/tree/0977fc2368757b0312b80e9e7ceaba929f6b2434/apps/android/shared/src/main/jniLibs) · [mihomo GPLv3](https://github.com/MetaCubeX/mihomo/blob/v1.19.35/LICENSE) · [mpv 构建许可](https://github.com/mpv-player/mpv/blob/master/Copyright) · [FFmpeg 组件许可](https://ffmpeg.org/legal.html)
- **设计参考**　[Android 工程](https://github.com/zzzwannasleep/LinPlayer/blob/0977fc2368757b0312b80e9e7ceaba929f6b2434/apps/android/settings.gradle.kts) · [原生桥接层](https://github.com/zzzwannasleep/LinPlayer/blob/0977fc2368757b0312b80e9e7ceaba929f6b2434/apps/android/shared/src/main/kotlin/xyz/linplayer/app/core/Native.kt) · [ExoPlayer](https://github.com/zzzwannasleep/LinPlayer/blob/0977fc2368757b0312b80e9e7ceaba929f6b2434/apps/android/shared/src/main/kotlin/xyz/linplayer/app/ui/player/ExoEngine.kt#L82-L114) · [libass 字幕处理](https://github.com/zzzwannasleep/LinPlayer/blob/0977fc2368757b0312b80e9e7ceaba929f6b2434/apps/android/shared/src/main/kotlin/xyz/linplayer/app/ui/player/Libass.kt)
