# 源码构建与测试

播放器独立构建。`src/` 包含 Rust 客户端、libmpv 回调和播放上报，`ui/` 包含 Slint 视图与 Lua 控件，`engine/` 负责网络、统计和本地缓存。`tools/fixture/` 提供只监听 127.0.0.1 的开发测试服务。

## Android 手机、平板和电视

手机、平板和电视共用原生引擎及章节逻辑。保留相邻的 `android/` 和 `engine/` 目录，参阅 [Android 构建步骤](android/README.md#构建) 与 [Android 客户端架构](docs/Android-Research.md)。

## iPhone

iOS 16 及以上版本的 iPhone 客户端使用 SwiftUI、Go 和 libmpv。编译与签名参阅 [iPhone 构建指南](ios/README.md)。

## Windows x64

Windows 构建需要 Rust stable（x86_64-pc-windows-gnu）、MinGW-w64 x64 GCC、Go 1.26.5 和 Python 3。字体打包使用 fontTools，将中文和表情字体放在同一个字体集合内。按 [第三方组件](THIRD-PARTY.md) 核对 libmpv-2.dll 的校验值后将其放到工程根目录。也可以使用 Windows 发行包中的同一文件。在本目录打开 PowerShell 运行以下命令。

```powershell
rustup target add x86_64-pc-windows-gnu
$env:CARGO_ENCODED_RUSTFLAGS = "--remap-path-prefix=$((Get-Location).Path)=/src/loser-player"
cargo build --release --locked --target x86_64-pc-windows-gnu
$bin = "target/x86_64-pc-windows-gnu/release"
$env:CGO_ENABLED = "1"
$env:CC = "gcc"
$env:GOFLAGS = "-tags=no_tailscale,no_easytier,no_zerotier"
go -C engine build -buildvcs=false -trimpath -buildmode=c-shared -ldflags="-s -w" -o "../$bin/loser_net.dll" .
Copy-Item libmpv-2.dll "$bin/"
Copy-Item ui/controls.lua "$bin/"
python -m pip install fonttools
python tools/bundle_fonts.py "$bin/fonts/wqy-zenhei.ttc"
New-Item -ItemType Directory -Force "$bin/licenses"
Copy-Item ui/FONT-LICENSE.txt "$bin/licenses/"
Copy-Item "$bin/loser-player.exe" "$bin/LoserPlayer.exe"
& "$bin/LoserPlayer.exe"
```

Linux 下先执行 `export GOFLAGS="-tags=no_tailscale,no_easytier,no_zerotier"`。交叉编译时同样使用 Windows GNU target，Rust 链接器设置 CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER=x86_64-w64-mingw32-gcc，Go 设置 GOOS=windows、GOARCH=amd64、CGO_ENABLED=1、CC=x86_64-w64-mingw32-gcc。编译输出只需 EXE、两个 DLL、controls.lua、fonts 以及说明文件和版权声明。

在 PowerShell 运行 `python tools/package_windows.py "$bin" LoserPlayer-1.0.20-win-x64.zip` 生成本地 ZIP。输出文件名按当前版本调整。脚本会将两个字体合并一次，只打包更新器支持的文件，附上依赖许可。有 7-Zip 时自动使用高压缩率的标准 Deflate，也可通过 `--sevenzip` 指定 7z 可执行文件的绝对路径。否则使用 Python 自带的 ZIP 压缩。

## 网络测试

```sh
go -C engine vet ./...
go -C engine test -race -count=1 ./...
cargo fmt --check
cargo test --release --locked
```

验证账号密文往返与篡改拒绝、HTTPS 预连接、跨版本字幕隔离、有界 Range、4 MiB 短响应、中断后接续、拒绝非 206、读取消、并发重读和稀疏尾索引。同时验证预读目标取最大值、磁盘按需分配与重用、拖动打断预读、图片按服务端和账号隔离、ETag 校验、列表请求合并、收藏分页及注销会话隔离。未指定 LP_TEST_BIN 和 LP_TEST_MEDIA 时，解码器集成测试自动跳过。

## 可选：Linux 下无窗口解码测试

要求系统已装 libmpv.so.2 和 Slint 的构建依赖。使用不超过 30 秒的 MP4 / MKV，或 30 秒文件配 LP_RESUME_TICKS=210000000 从 21 秒续播。测试视频应带音轨。测试中检查 Emby 模拟登录、跨域令牌隔离、进度上报、外挂 SRT 解码、接收和去重流量相等。用户自行模拟拖动或频繁中断时不保证零重复。

```sh
cargo test --release --no-run --locked
# 将上一步输出的 Executable unittests 路径复制到 target/release/smoke
go -C engine build -buildvcs=false -buildmode=c-shared -o ../target/release/libloser_net.so .
export LP_TEST_BIN="$PWD/target/release/smoke"
export LP_TEST_MEDIA="$PWD/short.mp4"
go -C engine test -run TestDecoder -count=1 -v
```

用大于 2.5 MiB 的 30 秒 MKV 测试缓存换算时，先设置上面的 LP_TEST_BIN，再执行下面的命令。测试用临时配置同时指定 1 MiB、1 秒和 40%，预期百分比胜出。测试会读回 libmpv 中实际生效的时间与字节限制，并验证续播和字幕。

```sh
LP_TEST_MEDIA="$PWD/short.mkv" LP_RESUME_TICKS=210000000 LP_TEST_CACHE=1 go -C engine test -run TestDecoder -count=1 -v
```

在同一 Linux 测试环境下复测同域视频、跨域 302、代理和图形字幕。以下测试使用本地上游和只转发给这两个测试地址的临时 CONNECT 服务。

```sh
LP_TEST_MEDIA="$PWD/short.mp4" LP_TEST_SUB=pgssub LP_TEST_PROXY=same go -C engine test -run TestDecoder -count=1 -v
LP_TEST_MEDIA="$PWD/short.mp4" LP_TEST_SUB=ass LP_TEST_PROXY=split go -C engine test -run TestDecoder -count=1 -v
```

默认单元测试不访问公网。另可用 `LP_TEST_CF=1 go -C engine test -run TestPublicEdgeOptIn -count=1 -v` 对 Cloudflare 公开站点完成一次手动 IPv4 测速验证。可用 LP_TEST_CF_TARGET 指定有权测试的完整面板根地址，不能带账号或查询串。

## 文字表情词表

简繁中文表情名取自 Unicode CLDR 48.0.0 的注释数据，许可见 licenses/GO-NOTICES.txt。构建时直接嵌入 engine/danmu_names.json，无需网络。需要重新生成时安装 fontTools 后运行 `python tools/emoji_names.py`，生成器会校验数据包并排除不在后备字体中的字形、歧义名称和关键词。社区弹幕习惯用名和表情包前缀见 engine/danmu_emoji.go。engine/danmu_bili_ids.go 只保留所注明版本的 CSV 中 resource_id 和 name 两列。可运行 `go -C engine test -run "TestBiliDanmuResourceIDs|TestDanmuPlatformNames" .` 检查表情资源 ID、不同括号和原文保留。

## 可选的窗口调试

运行 `go run -buildvcs=false tools/fixture/main.go sample.mp4`，使用 30 秒的独立测试文件。客户端连接 http://127.0.0.1:39427/test ，随便填测试用户名，密码留空。该服务仅为本地模拟，没有真实鉴权，不要输入生产密码或转发到公网。可在视频路径后追加多个包含 poster.jpg 和 fanart.jpg 的样例目录，模拟多部影片进行界面测试。不提供目录时仅显示单部无图视频。默认音频走系统设备，只有在无声卡的模拟环境才设置 LOSER_TEST_NULL_AUDIO=1。

启动模拟服务时可设 LP_SLOW_FIXTURE=1，对全局最近添加、继续观看、图片、收藏和退出请求分别注入延迟。另设 LP_FAIL_FAVORITE=1 会让收藏写入返回 HTTP 500，可检查按钮即时更新、错误提示与回滚。使用独立的配置和缓存目录进行测试。

加一个样例目录并设置 LP_TEST_HOME=1 和 LP_TEST_SERIES=1，可在本机测试整剧收藏回显、多版本电影从第 21 秒直接续播、剧集从第 12 秒直接续播和带表情的彩色弹幕。设置 LP_TEST_GROUPED=1 可模拟 MG 在 Latest 中返回收藏字段始终为 false 的整剧，LP_TEST_FAVORITE=1 可设置服务器已收藏。另设 LP_TEST_NEW_MOVIE=1 让电影详情一直返回零进度，播放数秒后关闭，立即重进详情并续播，检查日志中第二次 start ticks 是否接近上次 Stopped 位置。运行 luajit tools/fixture/chapters.lua 可回归播放窗口字号、颜色、屏蔽词和绘制回退。

开发测试服务支持环境变量 LP_SLOW_FIXTURE=1 模拟慢列表与图片，LP_SLOW_DETAIL=1 将详情延迟 2.1 秒，LP_SLOW_HOME=1 将首页接口延迟 3.1 秒。

## 缓存、播放统计与网络回归测试

附加测试覆盖长 Range 兼容回退、缓存冲突、严格分配额度、片源授权复用、切换线路取消阻塞、优选流量分类、追剧偏好和月度汇总。大文件专项只在显式启用时执行，请把 TMPDIR 指到支持稀疏文件且有充足空间的卷。测试只写页面标记，使用实际分配和回读逻辑。

    LP_TEST_BIG_MOVIE=1 go -C engine test -count=1 -v -run '^TestLargeMovieRing$'

给本机 tools/fixture 增加 LP_TEST_MARKERS=1 环境变量，配合 30 秒的样片，可检查自动跳到第 6 秒、在第 21 秒后显示片尾倒计时以及连续播放集数限制。

运行下一集预缓存回归测试，覆盖原版 Emby、MG 本地与网盘节点、签名直链和跳转、70% 阈值、暂停取消、换剧替换、缓存限额、损坏索引和跨登录重新校验。测试文件和数据库位于临时目录。

    go -C engine test -race -count=1 -run '^Test(Episode|CloudEpisode|ResumeWhileChecking)'

手动验证时，在磁盘缓存模式开启“播到 70% 预缓存下一集”，保留自动连播关闭。选择下一集只有一个媒体源且无续播进度的剧集，播放到 70% 以上，等待信息面板显示“已缓存”。关闭播放器，重新登录同一账号，从头播放下一集。信息面板应显示“已从下一集预缓存起播”。可延迟测试服务器的 PlaybackInfo 响应，观察校验完成前的本地回读量和视频接收量。

Go 测试及 DLL 构建需开启 cgo，SQLite 由驱动直接编入 DLL。普通测试覆盖账号隔离、累计流量幂等写入、过期删除、旧配置迁移、片源版本变化、拒绝校验、缺口补读、占用保护、磁盘写入失败、下载速度排序及选集。以上四组 libmpv 解码测试同时检查 SQLite 记录与流量计数一致。同域和跨域代理测试会核对实际节点及代理流量。

要复测网盘请求数，可安装 rclone 后在 Linux 执行以下命令。测试服务只监听回环地址，上游文件使用合成数据，不读取个人 rclone 配置。

    LP_TEST_RCLONE=1 go -C engine test -run '^TestRcloneSequence$' -count=5 -v

测试用同一份 128 MiB 合成视频对比本地智能分段、未知节点先取文件头再用长段、已标记网盘直接用长段，并单独检查下一集预缓存。测试使用真实 rclone HTTP 服务和本地模拟上游，VFS 选项为 --buffer-size 32M、--vfs-cache-mode off、--vfs-read-chunk-size 64M、--vfs-read-chunk-size-limit 1G、--dir-cache-time 10m。记录各次的 player GETs、upstream GETs、metadata requests 和 remote bytes。服务端有预读，remote bytes 会随调度而变。不能由该测试推断生产网盘的 API 计费次数。

公网 Cloudflare 测试每轮可能消耗约 200 MB 样本流量。窗口测试可用短片和多个样例目录，依次检查选集、正常播完、末集退出、滚动位置恢复、播放中清理及统计更新。

## 分段请求与节点识别

`go -C engine test -race ./...` 覆盖未知 Emby、自适应分段、网盘长 Range、full 目录、显式旧版标记、跳转和跨域鉴权、首请求数、暂停释放和网盘退避。Windows 额外运行 `TestProfileAndHistoryFiles`，使用独立测试目录核对账号及订阅的加解密，并检查统计文件是否含有模拟令牌、订阅地址或代理密码。

## Cloudflare 优选

使用 `go -C engine test -race -count=1 -run 'Test(Edge|CFProxy|Pinned|DynamicEdge|DownloadRanking|MediaIsolation)'` 运行离线测试，覆盖 IPv4 候选抽样、握手丢失、HTTP 实际端口、域名证书、下载计时、错误网页、断流、限流、进度隔离、代理失败及流量预算。下载计时采用 Go 的虚拟测试时钟。模拟前八次下载失败后，必须继续补测并按带宽排出有效结果。

在 Windows 的“网络与代理”中手动核对握手筛选、域名校验、逐个下载和进度提示。停止后可以使用已显示的结果。不要把测试机上得到的某个 IP 写成默认值。使用自定义文件时保持 HTTPS 与原始证书校验。

## 首页与详情

Go 的 TestViewOrderOnEmbyAndMG 检查个人顺序、MG 原生顺序、新增库和无配置账号。Rust 的 shelves_ignore_completion_order_and_keep_click_targets 检查三行请求的六种完成顺序，含空库和点击目标。full_synopsis_preserves_all_paragraphs 覆盖长文、空白值和换行。界面验证时可以延迟第一行的响应，确认第二行先完成也不会排到第一行。在最小窗口 960 × 610 和默认窗口下测试简介弹窗，按 End 应能看到最后一行，Esc 应保留详情页和原滚动位置。


## Emby 章节与切集

- 用 `luajit tools/fixture/chapters.lua` 验证播放窗口的章节、滚动、空列表、精确跳转、片头前剧情、片尾后彩蛋、只有一侧有标记、用户时长、续播、最后一集与电影。
- 用 `go -C engine test -buildvcs=false -run TestChapter .` 核对选中版本、空数组、标准字段、预览图编号和设置持久化。4 次新播放只需要 4 次授权和 4 次初始视频 GET。
- 用 `cargo test --locked --release` 核对版本选择、章节图和切集。解码测试由引擎集成测试驱动。
- 在真实播放窗口依次打开有章节和无章节的视频，核实当前章高亮、点击定位、切集清空和设置回读。为包含片尾后内容的视频核对时间点。
