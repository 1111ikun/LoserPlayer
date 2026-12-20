# Loser Player iPhone 版

适用于 iOS 16 及以上的 iPhone。使用 SwiftUI 界面和 libmpv 播放内核，通过原生接口共享 Windows 和 Android 客户端的 Go 引擎。

## 安装到 iPhone

文件名以 `-unsigned.ipa` 结尾的包尚未使用 Apple 开发者身份签名，不能直接在 iPhone 上安装。使用自己的 Apple 账号安装时，可以在 Mac 上通过 Xcode 从源码运行。

1. 在 Xcode 的设置中登录自己的 Apple 账号。连接并信任 iPhone，按系统提示开启开发者模式。
2. 按下方步骤生成并打开工程。在应用目标的 **Signing & Capabilities** 中选择自己的 Team，启用 **Automatically manage signing**。若应用标识已被占用，将 `dev.loser.player.ios` 改成自己唯一的 Bundle Identifier。
3. 选择连接的 iPhone 作为运行目标，点击 Run。后续覆盖安装请沿用相同的 Team 和应用标识。

如果登录页提示缺少钥匙串权限，请在 Xcode 中检查签名团队与应用标识，再重新构建。应用通过签名关联自己的钥匙串，无法取得密钥时会暂停登录，保留原有的加密数据。详见 [Apple 钥匙串权限排查](https://developer.apple.com/forums/thread/114456)。

[Apple 个人团队说明](https://developer.apple.com/help/account/basics/about-your-developer-account/)中列出了免费账号的使用限制，包括配置描述文件的有效期。按 [Apple 真机运行指南](https://developer.apple.com/documentation/xcode/running-your-app-in-simulator-or-on-a-device) 完成设备验证。签名证书和私钥请留在自己的 Mac 上。

## 使用

- 登录 Emby 或 MG，填写服务器根地址和反向代理路径。支持 HTTP 与 HTTPS，建议使用 HTTPS。在局域网访问服务器时允许本地网络权限。
- 通过首页、媒体库、收藏、搜索进入详情页。剧集按季浏览，选集时按需加载。播放前可切换版本、音轨和字幕，支持从头播放和续播。
- 在播放窗口中可切换音轨、字幕、倍速及本次线路，查看章节、缓存进度和流量。本机进度未同步时会先让你选择本机或服务器进度。章节列表将片头片尾标记与相同时间点的标题一起显示。只有时间点时使用章节序号。跳过和连播优先使用明确的片头片尾标记，缺少标记时使用播放设置。自动跳过、自动连播默认关闭。
- 在“我的”中设置预读、缓存上限、统计保留天数、网络和代理。默认预读 20%，视频缓存上限 4 GiB。系统可能回收应用缓存。
- 页面与播放线路独立。支持同域、异域、订阅节点、节点检测及 Cloudflare IPv4 优选。代理只在本应用内使用。订阅输入框显示明文，录屏前请遮挡凭据。
- 保存登录时，登录令牌和代理配置由本机密钥加密，密钥保存在 iOS 钥匙串中。账号密码不会写入配置。播放统计和视频缓存在应用沙盒中按普通文件存储。切换签名团队或应用标识可能无法继续使用原有数据。

iPhone 版使用独立的签名与分发流程。已发布的 Windows 和 Android 安装包不适用于 iPhone。iPhone 版没有 Android 的 Exo 内核、跨设备账号备份入口和应用内安装更新功能。HDR、杜比视界、硬解和字幕效果取决于设备和片源。

## 从源码构建

在 Mac 上准备 Xcode、Go 1.26.5 和 XcodeGen 2.49.1。保留 `engine/`、`ios/`、`licenses/` 与 `ui/` 的相对目录。首次构建需要下载依赖。

```bash
cd ios
bash build-engine.sh iphoneos
xcodegen generate
open LoserPlayer.xcodeproj
```

若只需编译和打包，回到项目根目录运行以下命令。真机包保存在 `ios/build/LoserPlayer-iphone-unsigned.ipa`，模拟器应用保存在 `ios/build/DerivedData/Build/Products/Release-iphonesimulator/`。

```bash
bash ios/build.sh iphoneos
bash ios/build.sh iphonesimulator
```

真机优先通过 Metal 显示画面，模拟器使用 libmpv 软件渲染。模拟器的速度和显示效果无法代表真机。模拟器请使用上面的 `iphonesimulator` 命令构建，保留 Xcode 自动生成的应用标识和模拟器签名。

也可在 GitHub Actions 的 **Build iPhone app** 中手动选择分支构建。工作流生成未签名的 iPhone 安装包，完成后下载名为 `iPhone` 的产物。不会自动发布到 App Store 或 TestFlight。

## 组件与校验

- `project.yml` 固定 [MPVKit 1.1.1](https://github.com/mpvkit/MPVKit/tree/1.1.1) 的提交，使用 MPVKit 产品。播放由 [libmpv](https://github.com/mpv-player/mpv)、FFmpeg、libass 与 MoltenVK 等组件支持。相关源码和许可见 [MPVKit 构建配置](https://github.com/mpvkit/MPVKit/blob/1.1.1/Package.swift) 与各组件上游。
- 账号、线路、缓存和统计复用 [共享引擎](../engine/)，依赖及许可见 [第三方组件](../THIRD-PARTY.md) 和 `licenses/`。
- 在项目根目录执行 `swiftc ios/App/Timeline.swift ios/Tests/TimelineChecks.swift -o /tmp/loser-timeline && /tmp/loser-timeline` 检查片头、片尾、重复章节与时间设置。
