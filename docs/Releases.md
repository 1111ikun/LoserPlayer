# 发布播放器更新

更新源是 GitHub Releases，默认对应 `1111ikun/LoserPlayer`。客户端使用 [最新发布附件的固定链接](https://docs.github.com/en/repositories/releasing-projects-on-github/linking-to-releases) 读取 `LoserPlayer.json`。更新页无需媒体登录，不内置 GitHub 令牌。普通用户需要能匿名读取的 Release。源码私有时可把公开发布放在独立仓库，同时调整引擎常量 `releasesRepo` 和 `releasesRepoID`。不要把任何私钥提交到仓库。

下载地址由 `releasesRepo` 指定。客户端验证签名和 `RepositoryID`。发布工具会一并生成供旧版客户端验签的兼容字段。

播放器更新支持从“线路”选择 [GH-Proxy](https://gh-proxy.com/docs/quick-start) 或 [GHProxy.net](https://ghproxy.net/) 加速。播放器使用内置域名拼接公开的 GitHub Release 链接。直连失败后需要由用户选择加速站。发布完成后，分别检查两个域名能否取到新签名清单及其对应的安装包。加速站可能短暂保留旧版本。

## 发布前

1. 每次发布递增 `主版本.次版本.修订号`，统一修改 `engine/client.go`、Cargo 版本及锁文件、Android 的 `versionName`。Android 编号 `versionCode` 必须递增。同步修改 `android/app/src/main/assets/ANDROID-NOTICES.txt` 和使用指南中的版本信息。
2. 根据 [BUILD.md](../BUILD.md) 和 [安卓构建说明](../android/README.md) 编译。Windows ZIP 按现有目录结构封装，根目录名与 ZIP 文件名去掉扩展名后相同。Android 三个 APK 必须使用此前发布时的签名证书，核对 `apksigner verify --print-certs` 输出及包名。签名、压缩和校验均在发布机完成。
3. 在项目的 `dist/` 下准备同一版本的四个安装包。以 1.0.0 的文件名为例。

```text
LoserPlayer-1.0.0-win-x64.zip
LoserPlayer-1.0.0-android-mobile.apk
LoserPlayer-1.0.0-android-pad.apk
LoserPlayer-1.0.0-android-tv.apk
```

## 签名和验证

将本次面向用户的更新说明写入环境变量 `RELEASE_NOTES`。发布页和播放器共用这份说明。

使用 Python 3.10+、OpenSSL 3 和独立的 Ed25519 发布密钥。在第一次构建自己的分支时，先生成私钥并将对应 32 字节原始公钥的 Base64 写入 `engine/update.go` 的 `releasesKey`。已有客户端只能识别其内置的发布公钥。请为私钥和 Android 签名库保留加密备份，严禁将 SSH 密钥当作发布密钥。

```bash
python3 tools/release.py prepare --key "$HOME/.config/loser-player-release/updates.pem" --notes "$RELEASE_NOTES"
python3 tools/release.py verify
```

清单仅包含签名和编码后的版本数据。签名覆盖仓库、版本、说明以及每个平台的文件名、长度和 SHA-256。下载前后会核对清单，拒绝其他平台、损坏的文件和降级版本。Android 使用 [FileProvider](https://developer.android.com/reference/androidx/core/content/FileProvider) 临时授予系统安装器读取单个 APK 的权限。

## 推送和发布

- 源码与安装包位于同一公开仓库时，在 `main` 提交干净源码，确认 `origin` 是对应 SSH 仓库。执行 `python3 tools/release.py publish`。它会原子推送 main、版本标签和专用临时分支。GitHub Actions 校验签名和文件后创建 Release，随后清理本次临时分支。安装包不会出现在 main 的提交记录里。每个文件须小于 100 MiB，仓库需启用 Actions 并允许写入发布内容。
- 单独的发行仓库或禁用 Actions 时，在目标仓库创建 `v1.0.0` 这样的正式 Release，上传同一批四个包和 `LoserPlayer.json`，全部上传完再标记为 Latest。GitHub 的草稿和预发布不作为本项目的正式更新源。
- 若发布任务失败，查看 Actions 日志，确认是否已有草稿和发布标签。不要覆盖其他已发布版本。保留签名清单和完全相同的包，必要时手动完成这次 Release。
- 发布后在未登录 GitHub 的情况下确认清单和四个安装包都可读。先验证当前客户端提示已是最新版本，再使用旧版测试检查、下载和安装。

iPhone 使用单独的 Xcode 工程和 Apple 签名流程，不参与上述安装包更新。
