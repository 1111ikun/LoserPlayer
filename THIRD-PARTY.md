# Loser Player 第三方组件

设置和登录页的示例图取自 NASA 的 [AS11-40-5903](https://images.nasa.gov/details/as11-40-5903) 和 [S84-27017](https://images.nasa.gov/details/s84-27017)，已裁剪、调色和添加渐变。

本页列出主要依赖、来源、许可和校验值。随 Windows 安装包提供的许可文件位于 `licenses/`。Android 的组件说明和许可见 `android/app/src/main/assets/`。客户端源码包不包含全部第三方源码。

- 界面使用 Slint 1.19.1，https://github.com/slint-ui/slint/tree/v1.19.1 。授权选项见该版本的 Cargo.toml（GPL-3.0-only 或 Slint 的其他许可）。Rust 依赖版本和校验值见 Cargo.lock。Go 网络模块使用 Go 工具链、标准库及 engine/go.mod 所列组件，版本及校验值见 engine/go.sum。
- Windows 弹幕使用 [windows-rs](https://github.com/microsoft/windows-rs) 的 windows 0.62.2 和 windows-numerics 0.3.1 调用 DirectWrite、Direct2D 和 DirectComposition。MIT 许可见源码中的 `licenses/windows-rs.txt`，Windows 压缩包中附于本文末尾。
- 播放核心使用 mpv / libmpv，https://github.com/mpv-player/mpv ，Windows 预构建库来自 https://github.com/shinchiro/mpv-winbuild-cmake/releases/tag/20261210 ，构建脚本及所用编解码库请对照该版本。许可见上游 Copyright（GPL 构建）。本项目未修改 DLL。
  - [下载 Windows 播放库](https://github.com/shinchiro/mpv-winbuild-cmake/releases/download/20261210/mpv-dev-x86_64-20261210-git-afd386480c.7z)
  - 7z SHA-256 为 9f7cb0c52e4e1297aa5ab2e33fe59273b81646a8d93b9361042d8d4c875d3af5
  - libmpv-2.dll SHA-256 为 0cdea144d82472c0fa7b74e6184d30cbea123d2bcad9f4f8dec9bded4fccb62a
- 字体使用 WenQuanYi Zen Hei，Debian fonts-wqy-zenhei 0.9.45-8。界面和 libass 共用同一份 `fonts/wqy-zenhei.ttc`。版权、嵌入例外与字体许可见 licenses/FONT-LICENSE.txt（源码 ui/FONT-LICENSE.txt）。GPL 文本见 licenses 目录。
- Windows 的 libass 后备绘制使用 [Noto Emoji](https://github.com/google/fonts/tree/main/ofl/notoemoji) 单色字体。源文件 ui/NotoEmoji.ttf 的 SHA-256 为 de6c18832938afc99caf132b39d6a30a19bac7f2e812e28db2535b4608d27551，采用 SIL Open Font License 1.1。版权和许可随附于 licenses/FONT-LICENSE.txt。

交互设计参考 LinPlayer 剧集详情选季（https://github.com/zzzwannasleep/LinPlayer/blob/main/apps/windows-slint/src/pages/detail.rs ）、服务器管理及账号备份（https://github.com/zzzwannasleep/LinPlayer ）。本项目独立实现界面，使用独立的加密备份格式。

图片加载与缓存设计参考 LinPlayer 的[图片任务调度](https://github.com/zzzwannasleep/LinPlayer/blob/main/apps/windows-slint/src/core/images.rs)、[内存和磁盘缓存](https://github.com/zzzwannasleep/LinPlayer/blob/main/core/imgcache/imgcache.go)、[预读](https://github.com/zzzwannasleep/LinPlayer/blob/main/core/net/prefetch/prefetch.go)与[播放偏好设置](https://github.com/zzzwannasleep/LinPlayer/blob/main/apps/windows-slint/ui/pages/settings.slint)。本项目独立实现三项缓存换算、共用 Range 传输及 Emby 图片缓存。播放核心相关参数可查阅 [mpv 手册](https://mpv.io/manual/stable/#options-cache-secs)。

## 追剧日历与播放器内弹幕

- 文字表情的处理参考了 [DanmakuFlameMaster 图文弹幕说明](https://github.com/bilibili/DanmakuFlameMaster/wiki/常见问题) 和 [表情列表接口说明](https://github.com/pskdje/bilibili-API-collect/blob/main/docs/emoji/list.md)。本项目仅参考公开的表情名称，自行选择近似的 Unicode 符号，不包含哔哩哔哩表情图片。原文模式参考了 [LinPlayer 的弹幕解析](https://github.com/zzzwannasleep/LinPlayer/blob/8e5dc90992a69d35920cb5c4c44289e155ceb973/core/danmaku/client.go#L234-L250)。
- 直播表情资源 ID 与名称取自 [ZYar-er/bili-danmu-plus1 的 CSV](https://github.com/ZYar-er/bili-danmu-plus1/blob/cdd446a76c58cdcc5a19d3d5315e203f5e16c3c6/bilibili-emoji/bilibili-emoji.csv)。常用名称还参考了 [QFace](https://github.com/koishijs/QFace) 和 [HGTV 的弹幕标签记录](https://github.com/pan8664716/HGTV/blob/main/docs/CHANGELOG.md)。上述三个项目的 MIT 许可见 Windows 和 Android 随附的 GO-NOTICES.txt。
- 参考 [KikoPlayScript 的腾讯视频解析](https://github.com/KikoPlayProject/KikoPlayScript/blob/master/danmu/tencent.lua) 和 [芒果 TV 解析](https://github.com/KikoPlayProject/KikoPlayScript/blob/master/danmu/mgtv.lua) 核对公开弹幕中的文字标签。Unicode 近似符号由本项目选配，未打包各平台的表情图片。
- 简体和繁体中文 Emoji 名称选自 [Unicode CLDR JSON](https://github.com/unicode-org/cldr-json) 的 cldr-annotations-full 48.0.0。按 Unicode License v3 使用，版权和许可随 Windows 及 Android 的 GO-NOTICES.txt 提供。

- 内置作品索引取自 [bangumi-data 贡献者](https://github.com/bangumi-data/bangumi-data) 的 0.3.242 版数据（[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)）和 [Wikidata 贡献者](https://www.wikidata.org/wiki/Wikidata:Licensing) 的公开数据（CC0）。本项目提取并合并了译名、年份、类型与作品编号，去重后压缩。转换脚本为 `tools/public_index.py`。
- 日历参考 LinPlayer 的 [Bangumi 放送表](https://github.com/zzzwannasleep/LinPlayer/blob/main/core/sync/bangumi.go) 和 [哔哩哔哩时间表](https://github.com/zzzwannasleep/LinPlayer/blob/main/core/sync/bilibili.go) 实现。部分剧集排期来自 [TVmaze](https://www.tvmaze.com/)，数据遵循 [CC BY-SA 许可](https://www.tvmaze.com/api#licensing)。
- `tools/danmu_index.py` 从[哔哩哔哩公开作品目录](https://www.bilibili.com/bangumi/index/)提取片名、作品编号、季度编号和电影分类，用于本机检索与别名去重。公开弹幕按播放时的请求读取，安装包不含弹幕内容。作品、地区和服务可用性会影响结果。

- `tools/iqiyi_index.py` 整理[爱奇艺](https://www.iqiyi.com/)公开目录中的剧名、年份和专辑编号，供本机匹配。按用户粘贴的公开分集链接查找弹幕使用[公共弹幕库](https://danmu.zxz.ee/)。
- 多源搜索和分集匹配参考 [LinPlayer 的匹配流程](https://github.com/zzzwannasleep/LinPlayer/blob/main/core/danmaku/match.go)，爱奇艺分段读取参考 [Selene TV 的弹幕来源文档](https://github.com/MoonTechLab/Selene-TV-source/blob/master/docs/danmaku-sources.md)。播放器独立实现候选合并、来源切换与超时处理。

## 网络与播放

- 使用 [mihomo v1.19.35](https://github.com/MetaCubeX/mihomo/tree/v1.19.35) 的出站适配与节点链接转换，项目许可证为 GPL-3.0。另使用 go.yaml.in/yaml/v3 v3.0.5 和 golang.org/x/sys v0.30.0。构建进 Windows 网络库的 Go 模块版本与第三方许可材料见 licenses/GO-NOTICES.txt 和 licenses/GPL-3。
- 设计参考 [LinPlayer 的 Cloudflare 测试](https://github.com/zzzwannasleep/LinPlayer/blob/main/core/net/cf/speedtest.go)、[杜比视界解码选项](https://github.com/zzzwannasleep/LinPlayer/blob/main/core/player/playback.go)、[Clash Verge 的订阅管理](https://github.com/MetaCubeX/clash-verge/blob/main-rev/src-tauri/src/config/prfitem.rs)。本项目在 HTTP 传输层按服务器和请求用途选择连接。
- 画面和字幕处理参考 [mpv 色彩空间提示](https://mpv.io/manual/master/#options-target-colorspace-hint)、[ASS 样式控制](https://mpv.io/manual/master/#options-sub-ass-override)。

## 本机统计与网络测速

- 本机统计使用 [go-sqlite3 v1.14.32](https://github.com/mattn/go-sqlite3/tree/v1.14.32)，MIT 许可见 licenses/go-sqlite3.txt。SQLite 通过该驱动内嵌，参见 [SQLite 版权说明](https://sqlite.org/copyright.html)。
- 下载采样参数参考 [LinPlayer Cloudflare 测速实现](https://github.com/zzzwannasleep/LinPlayer/blob/a1af2838c2bf378d201cca467bb96b353c0da1a9/core/net/cf/speedtest.go)，使用 [Cloudflare Speedtest](https://github.com/cloudflare/speedtest) 下载端点。这里按下载速度降序显示结果。
- 网盘节点的读取策略参考 [rclone VFS 分块读取说明](https://rclone.org/commands/rclone_mount/#vfs-chunked-reading)。客户端无需安装 rclone。

## 地址抽样与窗口绘制

动态抽样参考 [LinPlayer 网段处理](https://github.com/zzzwannasleep/LinPlayer/blob/a1af2838c2bf378d201cca467bb96b353c0da1a9/core/net/cf/ranges.go) 和 [Cloudflare 公布的地址段](https://www.cloudflare.com/ips/)。Windows 窗口和缩略图使用 [mpv 的窗口属性和绘制命令](https://mpv.io/manual/stable/)。

## iPhone 播放组件

通过 Swift Package Manager 使用 [MPVKit 1.1.1](https://github.com/mpvkit/MPVKit/tree/1.1.1) 的 MPVKit 产品。libmpv、FFmpeg、libass、MoltenVK 及相关依赖的来源和校验值见 [Package.swift](https://github.com/mpvkit/MPVKit/blob/1.1.1/Package.swift)。详细构建信息见 [iPhone 版说明](https://github.com/1111ikun/LoserPlayer/blob/main/ios/README.md)。

## TMDB

![TMDB](ui/tmdb.png)

This product uses the TMDB API but is not endorsed or certified by TMDB.

首页可使用用户配置的 [TMDB API](https://developer.themoviedb.org/docs/image-basics) 获取横图。TMDB 标识取自[官方标识与署名页面](https://www.themoviedb.org/about/logos-attribution)。图片和标识的权利归各自权利人所有。

代理节点证书链补全使用 [Let's Encrypt 公开签发证书](https://letsencrypt.org/certificates/) 中的 YE1、YE2 及对应交叉签发证书。它们只用于构建证书链。
