# 开发

[English](../en/development.md) · 简体中文

怎样编译、测试和发布 Finallyshell，以及代码是怎么组织的。仓库的规则（先开 issue、分支名、提交信息、pull request）见 [CONTRIBUTING.md](../../CONTRIBUTING.md) 和 [CLAUDE.md](../../CLAUDE.md)。

- [运行](#运行)
- [测试](#测试)
- [提交前的检查](#提交前的检查)
- [截图](#截图)
- [发布](#发布)
- [用 Docker 打包](#用-docker-打包)
- [给更新签名](#给更新签名)
- [代码结构](#代码结构)
- [子窗口](#子窗口)
- [选项窗口加一页](#选项窗口加一页)
- [加一个导入来源](#加一个导入来源)
- [会话的分屏](#会话的分屏)
- [关闭和退出](#关闭和退出)
- [单实例](#单实例)
- [加一条文案](#加一条文案)

## 运行

Finallyshell 需要 Go 1.27.3+。界面用 [MyGo](https://github.com/egoist/mygo) 的原生 UI，终端是 MyGo 的 terminal 插件，底层是 libghostty-vt，运行时加载，所以不需要 cgo。

```sh
go tool mygo dev     # 开发模式，改代码自动重启
go tool mygo build   # 打包到 build/<平台>/
go test ./...
```

第一次 `go run` / `go test` 会把 libghostty-vt 下载到用户缓存目录。`mygo build` 打包的应用自带这个库。

## 测试

界面代码用 `ui.NewTester` 在没有窗口的情况下测试，`tt.Image()` 返回窗口的一帧画面。

### 在真实机器上测试

SSH 联机集成测试和需要 Linux 服务器的手工验证，都使用 [Docker 测试箱](testing.md)。不要在真实服务器或生产服务器上运行会修改服务器的测试。不需要真实服务的用例可使用进程内的 SSH 测试服务（`internal/sshtest`）。

### 证书签发

SSL 证书应用的签发测试连接的是 Let's Encrypt 的测试 CA Pebble 和它的验证测试服务器，从不连接真正的 Let's Encrypt。`tools/pebble-test.sh` 在 Linux 容器（Docker）里运行这些测试，Pebble 在 5002 端口检查 HTTP 验证，通过测试服务器检查 DNS 验证：

```sh
tools/pebble-test.sh             # internal/certs 的全部 Issue 测试，带 -race
tools/pebble-test.sh -run DNS -v
```

不在容器里时这些测试会跳过；它们从 `PEBBLE_DIRECTORY` 读取 CA 地址，从 `CHALLTESTSRV` 读取测试服务器，从 `CHALLTESTSRV_DNS` 读取它的 DNS。HTTP 验证的服务器端用测试箱上的 `TestCertHTTPLive` 测试（见[测试](testing.md)）。

签发用到了 Go 标准库之外的三个模块：`github.com/go-acme/lego/v4`（MIT），提供 ACME 客户端和各 DNS 服务商的接口，会引入这些服务商的 SDK；`software.sslmate.com/src/go-pkcs12`（BSD-3-Clause），用于 PFX 文件；`github.com/pavlo-v-chernykh/keystore-go/v4`（MIT），用于 JKS 文件。只引入 `internal/certs/dns.go` 里列出的 DNS 服务商，因为每个 SDK 都会增大应用体积；新增服务商就是在 `DNSProviders` 里加一项，并写上它 NS 的结尾。

## 提交前的检查

CI（`.github/workflows/ci.yml`）对每个 pull request 跑这些检查：

```sh
gofmt -l .           # 必须什么也不输出；go fmt ./... 可以改好
go vet ./...
go tool mygo vet
go test -race ./...
```

`go fmt` 用的是 `go.mod` 里那个工具链的 gofmt；`PATH` 上来自别的 Go 版本的 `gofmt` 对齐注释的方式可能不一样。

跑测试之前，CI 先运行 `go run ./tools/natives`，把 libghostty-vt 下载到用户缓存目录。它最多试五分钟，两次之间依次等 2、4、8、16 秒，之后每次等 30 秒，时间到了还不成功就报最后一次的错误。GitHub 有时对这个下载连续几分钟返回 504，那样所有打开终端的测试都会失败。CI 在两次运行之间保留缓存目录里的 `mygo/natives` 文件夹（Linux runner 上是 `~/.cache/mygo/natives`），按 `go.sum` 区分，并且下载成功后马上保存，即使之后测试失败也保留，所以大多数运行根本不用下载。

想看界面测试画出了什么，把 `SHOT_DIR` 设成一个文件夹，测试会把画面存在那里：

```sh
SHOT_DIR=/tmp/shots go test ./internal/app
```

## 截图

`README.md`（中文）和 `README.en.md`（英文） 里的截图在 `docs/screenshots/`，每种语言一份（`-en.png`、`-zh-CN.png`）。重新生成它们：

```sh
go run ./tools/screenshots
```

它把 `SHOT_DIR` 设成一个临时文件夹，运行 `internal/app` 的测试，再把选中的画面复制到 `docs/screenshots/`。测试只画窗口的内容，所以这个工具给它加上 macOS 风格的标题栏（带窗口的标题）、圆角、细边框和阴影。要哪些画面、它们的标题和裁剪写在 `tools/screenshots/main.go` 的 `shots` 里。主窗口的场景来自 `internal/app/readme_test.go` 的 `TestReadmeScreenshots`；子窗口的场景（连接管理器、连接编辑器、选项、导入、文件编辑器）来自这些窗口原有的测试。

## 网站

项目网站 <https://geekoutnet.github.io/finallyshell/> 是 `site/` 里的静态页面：默认的简体中文首页 `index.html` 和功能详解 `features/index.html`，`en/` 下是对应的英文两页，以及一份 `style.css` 和一份 `site.js`，没有构建步骤。脚本只在页面原有功能之上做增强，没有它页面照样能用：下载按钮和下载弹窗按访问者的系统显示（没有脚本时 `#download` 以 CSS target 方式打开弹窗），从 GitHub API 读取最新版本的安装包和大小以及 Star 数，切换产品预览和服务器管理的标签，移动端菜单，以及复制按钮。它用的是 `docs/screenshots/` 里的截图和 `resources/icon.png`，由 `site/build.sh` 复制到页面旁边。本地查看：

```sh
sh site/build.sh && python3 -m http.server -d _site
```

每次推送到 dev 且改动了页面、截图或图标时，`dev-pages` 工作流会发布它。上游在 main 上的 `pages` 工作流已在仓库的 Actions 设置里停用，这样同步 main 时不会把上游的网站发布出去。两个页面的内容要一致。

## 发布

发布一个版本，就是在 `CHANGELOG.md` 里写好它的一节，合并，再把 main 推到 `production` 分支。

1. 在 `CHANGELOG.md` 最上面、标题下面加这一节，放在发布前最后合并的那个 PR 里，或者单独开一个 PR：

   ```markdown
   ## 0.2.2

   ### English

   - …

   ### 简体中文

   - …
   ```

   标题是版本号，格式是 `MAJOR.MINOR.PATCH`，要比上一个 `v*` tag 高，由所有者决定。两部分都要有：每次发布的说明都有英文和简体中文。写用户看得到、用得到的变化，不要照搬提交标题；`go run ./tools/release draft` 会列出上一个 tag 之后的 `feat`、`fix`、`perf` 和破坏性改动的提交，可以从这里开始写。每条写在一行里，免得换行在中文里多出空格。tools/release 的 `TestChangelogFile` 在每个 PR 里检查这个文件：标题都是版本号、新的在前，最新的一节两种语言都有。这个文件从 0.2.1 开始，更早版本的说明在它们的 GitHub Release 上。
2. 合并以后运行：

   ```sh
   git push origin origin/main:production
   ```

`.github/workflows/release.yml` 接着做这些事：

1. 算版本号（`go run ./tools/release version`）：`CHANGELOG.md` 最新的一节，比上一个 `v*` tag 新的时候就是要发布的版本。这个版本已经打过 tag 时没有要发布的，workflow 到这里结束，所以没有新的一节就推 main，或者重新运行 workflow，都不会发布。这一节比上一个 tag 旧、有标题不是版本号、或者缺英文或中文部分时失败，这时什么都还没编译。还没有 tag 时，最新的一节就是第一次发布。

   上一个 tag 之后的提交类型（Conventional Commits）只用来核对版本号：破坏性改动（`feat!:`、`BREAKING CHANGE:`）应该升主版本（1.0 之前升次版本），`feat` 升次版本，`fix` 和 `perf` 升修订号。版本号比这个低时在运行记录里给出警告，照样发布：0.2.0 之后有 `feat` 提交，0.2.1 就是这种情况。
2. 跑和 PR 一样的检查（`.github/workflows/ci.yml`：gofmt、`go vet`、`go tool mygo vet`、`go test -race`）。
3. 编译五个平台（`.github/workflows/build.yml`，[预览版](#预览版)也用它，只是不签名）：macOS arm64 和 Intel x86_64 在 macOS runner 上（ad hoc 签名、dmg），Linux x86_64、Linux arm64 和 Windows x86_64 在 Linux runner 上交叉编译（Windows 安装程序用 apt 装的 NSIS）。两个 Linux 版本写出的 `install.sh` 相同，它按 `uname -m` 选压缩包，发布里只有一份。版本号只在 runner 里写进 `mygo.json`，main 上的不改。`LICENSE` 和第三方许可证（`go run ./tools/release licenses`）放进 `resources/`，随应用一起打包。

   编译时有私钥 `MYGO_UPDATER_PRIVATE_KEY`（见[给更新签名](#给更新签名)），所以 `mygo build` 还会写出每个平台的更新：打成压缩包的应用（`finallyshell-<版本>-<平台>.tar.gz`）、从最近三个有更新的发布出发的增量更新（`…-<旧版本>-to-<版本>-….delta`），以及列出它们和签名的清单 `update-<平台>.json`。清单里的说明就是 `CHANGELOG.md` 里这个版本的一节，更新窗口显示的也是它；没有这一节 `mygo build` 会失败。没有这个 secret、没有清单、清单不是这个版本、这个发布的，或者清单里的说明和 `go run ./tools/release notes <版本>` 不一样，任务失败；否则把清单和它列出的文件跟安装包放在一起。

   `mygo build` 从 GitHub 下载每个目标平台的原生库（libghostty-vt），放进缓存目录的 `mygo/natives` 文件夹（macOS runner 上是 `~/Library/Caches/mygo/natives`，Linux runner 上是 `~/.cache/mygo/natives`），遇到超时就放弃。这个任务在两次运行之间保留这个文件夹，按 runner 的系统、目标平台和 `go.sum` 区分，编译成功后保存。编译由 `.github/scripts/build-with-retries.sh` 运行：下载失败时（输出以 `error: downloading …` 结尾）它会重新编译，最多试十分钟，两次之间依次等 15、30 秒，之后每次等 60 秒，时间到了就报最后一次的错误；失败之前下载好的文件留在缓存里，下一次只下载还缺的。其他错误立即让编译失败。`.github/scripts/build-with-retries-test.sh` 用一个假的 `mygo` 测试这个脚本。一个平台失败不会取消其他平台（`fail-fast: false`）；五个平台都编译成功才会发布。
4. 检查五个平台的清单都在，然后打 tag `v<版本>`，发布 GitHub Release，附上安装包、更新文件、`SHA256SUMS`、`LICENSE.txt`、`THIRD_PARTY_LICENSES.txt`。说明是这个版本的一节（`go run ./tools/release notes <版本>`），后面接上 `.github/release-install.md`，即中英文的安装说明。发布是正式发布，不是草稿，因为已安装的应用读取的是最新发布的清单；`gh release create` 上传文件期间让它保持草稿，所以应用不会看到压缩包还没上传的清单。

`production` 只应该从 main 快进，在仓库设置里给它加分支保护（禁止强推）。

## 预览版

每次推送到 main，只改了 `*.md` 文件、`docs/` 或 `.claude/` 的除外，都会用那个提交编译并发布一个预览版（`.github/workflows/preview.yml`），合并之后马上就能试用。更新的推送会取消还在编译的预览版；也可以在 main 上手动运行这个 workflow（Actions › preview › Run workflow）。

1. 版本号是上一个发布的版本号把修订号加一，再加上 `-preview.<N>`，N 是那个发布的 tag 之后的提交数（`go run ./tools/release preview-version`）：v0.4.0 之后是 `0.4.1-preview.1`、`0.4.1-preview.2`……下一个发布不管是修订版还是次版本，都比它们新。第一次发布之前会是 `0.0.1-preview.<N>`，N 数的是所有提交。提交本身就是一个发布，或者已经有预览版时，不编译。预览版的 tag 永远不算上一个发布：`tools/release` 只认 `vMAJOR.MINOR.PATCH` 形式的 tag，所以发布、`version` 和 `draft` 都不看它们。
2. 跑和 PR 一样的检查（`.github/workflows/ci.yml`），没通过的提交没有预览版。
3. 和发布一样用 `.github/workflows/build.yml` 编译五个平台，但没有私钥：`mygo build` 不写更新文件（它会提示 "Not signing an update"），也不需要 `CHANGELOG.md` 里有这个版本的一节，任务也不检查清单。私钥不进每次合并都运行的 workflow。
4. 在这个提交上打 tag `v<版本>`，发布标题为 `<版本>` 的 GitHub 预发布（prerelease），附上安装包、`SHA256SUMS` 和许可证。Debian 安装包的文件名里有 `~`（`finallyshell_0.4.1~preview.3_amd64.deb`，即 Debian 的版本号），GitHub 会把附件名里的 `~` 换成点；任务先这样改好文件名，`SHA256SUMS` 里的文件名就和发布的一样。说明先用中英文写明是哪个提交、不是正式发布，再列出上一个发布之后的提交（`go run ./tools/release draft`），最后接上 `.github/release-install.md`。
5. 按版本号保留最新的 5 个预览版，删掉更早的和它们的 tag（`.github/scripts/prune-previews.sh`），也删掉被取消的运行留下的预览版草稿。它从不动正式发布和其他预发布；`.github/scripts/prune-previews-test.sh` 用一个假的 `gh` 测试它，`--dry-run` 只列出会删什么。

预发布永远不是已安装的应用检查的最新发布，应用也不接收预发布（`Updater.SetPrereleases`），所以已安装的副本不会更新到预览版：预览版要手动下载。从预览版安装的应用会收到下一个正式发布的更新。

## 内置远程桌面客户端

内置 RDP 客户端是 IronRDP（Rust，MIT/Apache-2.0）外面套一层十几个函数的 C
接口，即 `native/rdpcore`（`libfinallyrdp`）。`internal/rdpnative` 在运行时用
purego 加载它，和 MyGo 的终端加载 libghostty-vt 一样，应用仍然不需要 cgo。
窗口在 `internal/app/rdp_builtin*.go`。

- `native/rdpcore/build.sh [OS/ARCH ...]` 用 cargo-zigbuild 编译五个平台的库，
  不需要 Apple SDK，放到 `resources/<os>-<arch>/`：`mygo build` 把它放进应用并
  一起签名，`go run`/`go test` 也从这里找到它；同时写出
  `resources/THIRD_PARTY_LICENSES_RDP.txt`，即各 crate 的许可证。
  `native/rdpcore/docker.sh` 在 `native/rdpcore/Dockerfile` 的工具链里运行它，
  供没有 Rust 和 Zig 的机器使用。这些文件不提交；没有它们打包的应用会提示缺少
  内置客户端，系统客户端照常可用。
- `FINALLYSHELL_RDP_LIB` 指定改为加载的库。`FINALLYRDP_LOG`（如 `debug` 或
  `ironrdp_cliprdr=trace`）把 IronRDP 的日志输出到标准错误。`finallyrdp::gfx=debug`
  记录每种新图形模式首次成功解码的画面更新；能力协商本身并不证明服务器发来了
  H.264 帧。
- EGFX 使用 Windows 的 Media Foundation 解码器，或按需从 Cisco 下载并校验的
  OpenH264。应用不随包分发 OpenH264 二进制，官方声明放进 `THIRD_PARTY_LICENSES.txt`。
  启用 EGFX 时不通告传统批量压缩：部分 xrdp 服务器调整桌面大小时会发送带压缩标记的
  Font Map，而此版本的 IronRDP 在重新激活时无法读取它。EGFX 自己的压缩不受影响。
- 真机测试，没有服务器时跳过：`FINALLYSHELL_TEST_RDP="host:port user"`、
  `FINALLYSHELL_TEST_RDP_PASSWORD` 和 `FINALLYSHELL_RDP_LIB` 运行
  `internal/rdpnative` 的 `TestLive` 和 `internal/app` 的 `TestBuiltinRDPLive`
  （`SHOT_DIR` 保存截图）。`native/rdpcore/xrdp` 是供它们使用的一次性 xrdp
  服务器；设置 `FINALLYSHELL_TEST_RDP_XRDP=<容器名>` 时，`TestBuiltinRDPLive`
  还会在里面打字、双向传递剪贴板文本，并用 `docker exec` 检查结果。测试服务器支持
  AVC 时，给 `TestLive` 设置 `FINALLYSHELL_TEST_RDP_GRAPHICS=avc420` 或 `avc444`
  可检查实际解码；`FINALLYSHELL_TEST_RDP_OPENH264=1` 允许测试下载解码器，
  `FINALLYSHELL_TEST_RDP_RESIZE=1` 检查新分辨率和重绘。请使用一次性测试桌面。

## 用 Docker 打包

所有本地打包统一使用 [docker-build 技能](../../.claude/skills/docker-build/)。只需本机 Linux Docker 引擎（Windows 或 macOS 可用 Docker Desktop）和 Bash（Windows 用 Git Bash），无需在宿主机安装 Go，也不用 Xcode 或 macOS SDK。默认并行打包五个平台：macOS arm64 和 Intel 的 DMG、Linux amd64 和 arm64 的 Debian 包及压缩包（附 `install.sh`），以及 Windows amd64 的 NSIS 安装包和便携 ZIP。

```bash
pack=.claude/skills/docker-build/build.sh
"$pack" image                                  # 可选：预建镜像
"$pack" build --version 2.0.18-local            # 打包五个平台
"$pack" verify dist/docker/2.0.18-local
"$pack" build -j 2 mac --no-dmg                 # 只输出 .app.tar
"$pack" build win                              # 也可选 linux 或指定系统/架构
"$pack" shell                                  # 查看构建环境
"$pack" clean                                  # 删除当前镜像和缓存
```

不指定 `--version` 时，取本地最新数字标签 `v2.0.*` 的下一个版本并附加 `-local`。产物、许可证和 `SHA256SUMS` 写到 `dist/docker/<版本>/`。成功后会替换该版本目录，即使只打包了部分平台；验证时请传入相同的平台和 `--no-dmg` 选项。源码（含未提交和未忽略的文件）流式传入临时容器，不修改宿主机工作区。Docker 命名卷保存 Go 模块、Go 编译缓存和 MyGo 原生库；`-j` 受 Docker 的 CPU 和内存限制，重建可复用这些缓存。不会打标签或上传。

和开发版一样，本地包没有已签名的更新、Developer ID 签名或 Apple 公证。`rcodesign` 给 macOS 应用和 Ghostty 动态库做临时签名；`.icns` 与 CI 一样由 PNG 生成。HFS+ DMG 使用 zlib 而不是 CI 的 LZMA，且不带 Finder 的 `.DS_Store` 窗口布局；照常把应用拖到 `Applications` 链接即可。每个 DMG 里还有 `Allow-Finallyshell.command`：macOS 放行这个脚本后双击它，就会清除隔离标记（需要时先把应用复制进“应用程序”）；打了 DMG 的构建还会附带 `install-mac.sh`（`tools/release/install-mac.sh`），即 README 里的一行安装命令，它用 curl 下载，所以不会带隔离标记。它的镜像列表与更新程序的（`updates.go` 的 `updateMirrors`）相同，由测试保证两者一致。Windows 安装包仍用 NSIS，但改用 Deflate，便携 ZIP 也用更快的压缩设置；文件布局不变，体积会略大。确认是可信的本地包后，首次可尝试右键选择“打开”；较新的 macOS 可能需要在“隐私与安全性”中选择“仍要打开”，也可运行 `xattr -dr com.apple.quarantine /Applications/Finallyshell.app`。Linux 能检查包和签名，但不能验证 Finder、Gatekeeper 或应用实际启动。

## 发布本地打的包

不想等 dev-build 工作流时，由维护者手动调用 `release-local` skill（`.claude/skills/release-local/`，输入 `/release-local`）。`release.sh plan` 检查当前在 `dev`、工作区干净且与 `origin/dev` 一致，并显示下一个 `v2.0.N`、提交和发布说明；`release.sh publish` 用 docker-build skill 按这个版本打五个平台的包并验包，在该提交上建草稿 Release，上传与 dev-build 发布相同的文件，再加上 `install-mac.sh`（含 `SHA256SUMS`），核对大小后发布为最新版。上传失败时草稿保留，再运行一次 `publish` 会接着传。dev-build 工作流会跳过已经发布过的提交，并从最新的标签继续编号，两者不会冲突。

## 给更新签名

已安装的应用只接受用项目的 Ed25519 密钥签名的更新（MyGo 的[自动更新](https://github.com/egoist/mygo/blob/main/docs/updates.md)）。这个密钥是所有者 2026-11-08 用 `mygo keygen` 生成的：

- 私钥是仓库的 secret `MYGO_UPDATER_PRIVATE_KEY`，所有者另外保存一份。它从不提交，也不写进 `updates.privateKey`。丢了它，所有已安装的副本都停在当前版本；拿到它的人可以给用户推送代码。
- 公钥是 `mygo.json` 里的 `updates.publicKey`；main 包的 `TestUpdatesConfig` 检查它还在。
- 没有私钥的编译，比如在自己电脑上 `go tool mygo build`，照样编译应用，只是不写更新文件。PR 的 CI 不编译。

应用这边是 `updates.go`：用 updater 插件的原生 UI 窗口（`native.New`），不设 `Language`，这样窗口用 `App.Locale`，它跟随“界面语言”选项；再通过 `Platform` 的 `Updates`、`CheckForUpdates`、`SetAutomaticUpdateChecks` 把选项那一行要的状态交给 `internal/app`。`updater.OnChange` 在 UI 线程上运行，只重画窗口。

不发布也能试更新：用一次性的密钥编译两个版本，从本机提供下载：

1. `go tool mygo keygen -o /tmp/keys`，在 `mygo.json` 的副本里把 `updates` 设成这个公钥和 `"url": "https://localhost:8443/u"`。有密钥的编译需要 `CHANGELOG.md` 里有这个版本的一节，所以在副本里加上 `## 0.2.0` 和 `## 0.3.0` 两节，或者让 `updates.changelog` 指向有这两节的文件。
2. 设 `MYGO_UPDATER_PRIVATE_KEY="$(cat /tmp/keys/mygo-update.key)"`，编译 0.2.0（`go tool mygo build -o dist-old`），用给 `localhost` 的自签名证书通过 HTTPS 在 `u/` 下提供它的压缩包和清单；再编译 0.3.0，它会生成从这个 0.2.0 出发的增量更新。提供它的压缩包、增量更新和清单。
3. 把 0.2.0 的压缩包解压到 `~/.local/finallyshell.app`（用单独的 `HOME`），启动时让 `SSL_CERT_FILE` 指向包含这个证书的证书包，并设 `NO_PROXY=localhost`。10 秒后出现更新窗口。在 `updater.json` 里写 `{"automaticDownloads": true}` 就不问直接安装。

试完删掉一次性的密钥。

## 代码结构

Go 里一个文件夹就是一个包（package），包之间不能循环引用，所以按职责拆分。`internal/` 下的包只能被本项目使用。

```
main.go              启动 MyGo、开主窗口，把系统功能（子窗口、对话框、下载目录、语言）交给 app
tray.go              托盘图标、确认用的消息框、退出
updates.go           更新窗口（MyGo 的 updater 插件，原生 UI）、“更新”那一行的状态、带“检查更新…”的 macOS 应用菜单
keychain.go          凭据存储：Platform 的 SecretGet/Set/Delete，用系统的（mygo.Secrets），macOS 上用 internal/secretfile，在应用之前打开
locales/             界面文案：en.json、zh-Hans.json；catalog_gen.go 由 mygo 生成，不要手改
tools/natives/       CI 跑测试前先下载 libghostty-vt，最多重试五分钟（见“测试”）
tools/release/       发布用的工具：从 CHANGELOG.md 读出下一个版本号和更新说明，按提交列出草稿，算出预览版的版本号，收集第三方许可证（notices/ 是以二进制打包的库的许可证）
tools/screenshots/   从 internal/app 的测试重新生成 docs/screenshots/ 里的 README 截图
internal/
  config/            主机和文件夹（hosts.json）、设置的读写，背景图片的副本，配置目录；proxy.go 是代理设置和跳板机链（找循环）；tunnels.go 是隧道设置；keys.go 是退格键和删除键发送什么；sync.go 是“同步”页的设置、哪些设置要同步、sync-state.json 和同步前 hosts.json 的副本；history.go 是命令输入框的历史文件，以及读取 bash 和 zsh 的历史文件；quickcommands.go 是“命令”页的 quickcommands.json；cmdeditor.go 是命令编辑器的 commandeditor.txt；localshell.go 把本地终端程序（localShell）分成参数
  certs/             SSL 证书应用里与界面无关的部分：certs.go 是 Bundle（私钥和证书链，以及 PEM 格式）、NormalizeDomains 和密钥类型；selfsigned.go 是 SelfSigned；store.go 是存在配置目录里的证书 Store（meta.json、fullchain.pem、privkey.pem，权限 600）和 PFX、JKS 的密码；export.go 是 Nginx、Apache、IIS（PFX，用 go-pkcs12 的 Modern2023）和 Tomcat（JKS，用 keystore-go）几种格式的 ZIP；issue.go 是 Issuer，通过 lego 申请 Let's Encrypt 证书（每个 CA 保存一个 ACME 账户、Progress 进度、经由 HTTP 客户端和等待 DNS 记录时的取消），以及 ManualDNS，即手动添加的 TXT 记录；dns.go 是 DNS 服务商（Cloudflare、阿里云、腾讯云 DNSPod、华为云：各自的字段和 lego provider），以及根据 NS 判断域名托管商的 HostedBy 和 Nameservers
  pluginhost/        插件中与界面无关的部分：manifest.go 读取 plugin.json（权限、配置项）并检查插件；ui.go 是 ui.json，即声明式窗口；index.go 是已发布插件的签名列表（Ed25519、PublicKey）、版本和校验和；store.go 是配置目录里已安装的插件、它们的配置和同步；runtime.go 在 goja 里运行 main.js 并提供宿主接口（ssh.run、只能访问声明过的地址的 http.fetch、crypto、xml、settings），一次一个调用，到时限即中断；zip.go 打包和安全解包
  account/          通过 OAuth 设备授权流程登录第三方账号：account.go 是 Provider 接口、Token 和 Profile、Wait（轮询）和 MaskEmail；github.go 是 GitHub 的实现（设备码、令牌、无需 client secret 的续期、用户信息和主邮箱）
  cloudsync/         通过用户自己的存储同步：crypto.go 加密文件（Argon2id、AES-256-GCM），merge.go 做三方合并，sync.go 读取、合并、写回（冲突时重试）；choice.go 是可能保存着旧数据时的询问，password.go 是密码类型标注和备选密码，reencrypt.go 用于修改密码；gist.go、webdav.go、s3.go 是各个服务（s3.go 手写 SigV4 签名），remotehttp.go 是它们共用的 HTTP 代码
  importer/          读其他客户端的连接：importer.go 是来源列表（readers）、读出的连接和问题、文本解码（UTF-8、UTF-16、GB18030）、判重、按文件夹导入；finalshell.go 找 FinalShell 的目录、读 conn 里的连接和文件夹；xshell.go 找 Xshell 的 Sessions 文件夹、读 .xsh 会话文件和 .xts 导出文件；securecrt.go 找 SecureCRT 的配置目录、读它 Sessions 文件夹里的 .ini 文件；mobaxterm.go 找 MobaXterm.ini、读里面的书签段，以及 .mxtsessions 和 .moba 导出文件；sshconfig.go 读 OpenSSH 的 ~/.ssh/config（Host 块和通配模式、Include、ProxyJump）；table.go 读 CSV 文件或 .xlsx 第一个工作表里的服务器列表，.xlsx 由自己写的 xlsx.go 读（archive/zip 和 encoding/xml，有防 zip 炸弹的限制）；testdata 是编造的样例
  sshx/              SSH 连接、认证、known_hosts、给终端用的 Conn；proxy.go 是经过 SOCKS5、SOCKS4/4a、HTTP 和 HTTPS CONNECT 和跳板机连接；forward.go 是端口转发（-L/-R/-D）和 SOCKS5 服务端
  termenc/           终端的连接在服务器的编码（GBK、Big5……）和终端读的 UTF-8 之间转换
  sshtest/           测试用的进程内 SSH 服务器：密码登录、记下读到内容的空 shell、端口转发、MaxSessions 限制，StartSFTP 还提供 SFTP（本机文件系统）
  monitor/           服务器状态采集和解析；openwrt*.go 是 OpenWrt 的识别和系统页各模块的脚本（ubus、uci、procd、opkg 或 apk、logread）及解析、校验，testdata/openwrt/ 有各版本的样本；net.go 是每个网卡的网速和历史，以及选中网卡的合计；netstat.go 是网络页的 socket（ss，或 /proc/net 和 /proc/<pid>/fd）、速度和行；trace.go 是通过 exec 通道的路由追踪（NextTrace 的 RAW 输出、traceroute、tracepath）；shelldir.go 从 /proc 读连接上的一个 shell（连接上有几个时，读哪个由 ShellPick 指定）：它的目录和前台程序；agents.go 判断程序是哪个编程智能体
  geo/               IP 归属地：通过官方 Go 绑定读取 ip2region 数据（xdb.go），从 GitHub 或 jsDelivr 按校验和下载数据（download.go），ip-api.com 和 ip.sb 的在线查询（online.go）及其缓存（cache.go）；geotest/ 为测试生成小的 .xdb 文件
  browserkernel/     服务器浏览器下载的浏览器：为本系统查找最新的 Chrome for Testing、Firefox 和 Camoufox（source.go），按官方校验和下载并断点续传，安全解压 zip、tar.xz、Firefox 的 Windows 安装程序和 macOS 磁盘映像，整体替换内核（install.go），列出、运行时占用和删除（kernel.go）；rename_windows.go 在 Windows 因文件被打开而拒绝移动时重试，并让 Chromium 沙箱能读取解压出的文件
  proxycheck/        测试代理：经代理建立连接的耗时，以及从 ip-api.com、ip.sb 或 Cloudflare 查到的出口 IP 和归属地
  mihomo/            应用的 mihomo 内核，独立进程（GPL-3.0，从不 import）：锁定版本和校验值（release.go），下载安装（install.go），放进 Job Object 或进程组的进程（process*.go），HTTP 控制接口（api.go），运行的配置（config.go），回环端口和 SOCKS5 握手（ports.go），以及 Runtime（runtime.go）：一个协程按需启动内核，为在用节点开监听，热重载，空闲时停止
  subscription/      把 Clash YAML、分享链接和 Xray JSON 读成 mihomo 代理节点（parse.go、links.go、xray*.go），下载订阅（fetch.go），以及指纹、导入预览和刷新合并（merge.go）
  secretfile/        macOS 的凭据存储：密码存在配置目录的 secrets.enc，用 secrets.key 里的密钥以 AES-256-GCM 加密（两个文件都是 600）；新建或打不开时先重置，让同步不把缺少的密码当成删除
  remotefs/          SFTP 列目录、上传、下载（带进度和取消），重命名、新建、删除（ops.go）；textfile.go 是编辑器的读取（认出二进制文件）和安全保存；archive.go 是打包传输：打包和安全解包 tar.gz 数据流，在 exec 通道上运行 tar
  icons/             内嵌的 SVG 图标（Lucide，ISC 协议）；agents/ 是编程智能体的图标（LobeHub Icons，MIT 协议）
  fileicons/         VS Code 文件图标主题：读 VSIX 和扩展目录、按名字找图标、字体转换、安装和查找已装的主题；bundled/ 是内置的 Material 和 Seti，languages_gen.go 是 VS Code 的语言表，internal/gen 生成它们
  widgets/           可复用的小控件：图标按钮、用量条、折线图、表单行、左侧导航加页面（nav.go）、手写表格的可拖宽列（columns.go）
  app/               界面和状态
    app.go           App 状态、整体布局、打开/关闭会话
    session.go       一个会话：连接、终端、监控、SFTP；错误信息的翻译
    sidebar.go       左侧：监控面板、竖向会话列表
    conntree.go      左侧面板的“连接”页：两页之间的切换、连接管理器的树（只有一列）、记住展开的文件夹
    paneltab.go      面板行：会话的底部面板单独成列表里的一行，共用会话的连接（connSession）
    local.go         本地终端：在本机运行程序的标签（没有 Host），打开和启动它，监控和面板各页对它显示什么，它的选项
    agenticon.go     会话行上显示 shell 里运行的编程智能体的图标：shell 跟随（shelldir.go）为它做的读取，“会话标签”选项
    netifaces.go     网速曲线的网卡菜单：标签、选择网卡、按主机保存选择
    sysinfo.go       “系统信息”弹出框：读取、加载和错误状态、复制
    terminal.go      终端区域
    panes.go         会话的分屏：分屏（每个终端自己的东西）和分屏树，插入、移除、平均分配、某个方向上相邻的分屏；会话获得焦点的分屏和它的终端
    paneview.go      分屏的显示和操作：分屏、关闭、焦点、放大、shell 结束的分屏、分屏的视图、会话行菜单里的项和分屏数标记
    findbar.go       终端上的查找栏，驱动插件的 Search
    commandbar.go    终端下方的命令输入框：按键，路径、命令和历史弹出列表，词和字段
    commandbar_data.go 弹出列表读取的内容：通过 SFTP 读文件夹，通过 exec 通道（或 SFTP）读命令名，主机的历史，服务器的 shell 历史
    options_commandbar.go “终端 › 命令输入框”页
    fullscreen.go    全屏：只显示终端区域，窗口进入系统全屏
    start.go         新标签页：快速连接、搜索、清空最近连接
    splits.go        分隔条：各区域的最小尺寸，大小的保存和恢复，从末端算大小的分隔
    files.go         文件面板：目录树、文件表格、拖入上传
    fileops.go       重命名、删除、新建文件夹和文件：对话框和目录树的右键菜单
    fileicons.go     文件面板的图标主题：后台读取、显示图标、安装和删除
    options_fileicons.go “文件管理 › 文件图标主题”页
    transfers.go     传输队列、“传输”页，和两处共用的传输行 transferRow
    archive.go       文件面板的打包传输：菜单项、传输行、“改用 SFTP 重试”
    downloads.go     “下载列表”弹出框、下载目录、重试和打开、应用图标上的数目和进度（Platform.ShowTransfers）、选项的“传输”页
    fileeditor.go    编辑远程文件：标签、读取、保存、冲突、关闭前询问、用默认程序打开
    fileeditor_view.go、fileeditor_text.go
                     编辑器窗口的界面（标签、工具栏、提示、状态栏、询问框），编码和换行符、按 #! 认语言
    codelang.go、codelang_extra.go
                     两个编辑器的语言：按文件名、路径和 #! 认，本应用的词法器（Caddyfile、Nginx、systemd、PowerShell、批处理、Perl、HCL、Groovy、CMake、日志）和语言菜单
    mdpreview.go     两个编辑器的 Markdown 预览：三种模式、跟着编辑器滚动、通过 SFTP 读图片
    tunnels.go       会话的隧道：连接后启动、断开时停止，“隧道”页
    network.go       “网络”页：监听 socket 和进程的表格，它们的连接标签
    network_trace.go 网络页的路由追踪：标签、没有 NextTrace 时的提示、输入地址的对话框
    quickcmds.go     “命令”页：分组、快捷命令按钮、通过命令输入框的 sendLine 发送、拖动、右键菜单
    quickcmds_editor.go 快捷命令编辑器窗口
    cmdeditor.go     “命令”页的命令编辑器：在按钮旁边或下面的窗格，发送文本或选中的部分，它的选项，保存文本
    sendtarget.go    “命令”页和命令编辑器的发送目标：当前、全部或选中的会话，它的控件，第一次发送前的询问
    geo.go           IP 归属地：下载提示条、在后台加载数据、“归属地”列的文字、在线查询队列
    options_network.go 选项的“网络监控”页
    manager.go       连接管理器窗口：文件夹树、搜索、拖动、删除和恢复，a.deleteHostForever(h)；树的状态（managerState）和操作，“连接”页也用它们
    import.go        “导入连接”窗口：选择来源、查找或选择它的文件或目录、预览和勾选、导入后在连接管理器里显示、列表里的密码存进密钥库
    import_sources.go 导入窗口里每个来源的文案（importTexts），以及来源给出的原因和说明的文案
    import_table.go  导入窗口里服务器列表的部分：“保存模板…”按界面语言写的模板、列表特有错误的文案
    dialogs.go       密码、主机指纹、覆盖确认
    options.go       选项窗口：页面列表和“常规”页
    options_appearance.go “常规”页的“外观”：浅色、深色或跟随系统
    palette.go       应用的浅色和深色主题、主题之外的两套颜色，以及每个窗口用来按这一帧的外观选用它们的 useTheme
    options_updates.go “常规”页的“更新”一行：版本、检查、副本为什么不能更新
    keyseq.go        选项的“终端”页（默认编码、退格键和删除键），连接编辑器共用的选项，以及发送它们的按键处理
    mouse.go         “终端 › 鼠标”页，以及这些设置怎样变成终端的选项
    shortcuts.go     快捷键：操作和各平台的默认键、哪些键不能用、冲突、窗口快捷键的分派、终端的 Keybinds
    shortcutspage.go “终端 › 快捷键”页和按键录制框
    keycombo.go      组合键：在 settings.json 里的写法和界面上的显示（macOS 用 ⌘⇧ 符号）
    appearance.go    终端的外观：字体、配色、背景图片怎样变成终端的选项，背景的绘制、复制和删除
    bgimage.go       背景图片的读取：大小限制、缩小、EXIF 方向
    options_font.go、options_colors.go、options_background.go
                     “终端 › 字体”“配色”“背景图片”三页和它们的预览
    editor.go        连接编辑器窗口：a.newConnection()、a.editConnection(h)，校验和保存
    editor_proxy.go  连接编辑器的“代理”页
    editor_tunnels.go 连接编辑器的“隧道”页：表格和添加/编辑对话框
    proxy.go         经过代理和跳板机连接：拨号用的选项、连接前要问的密码、各跳错误的翻译
    sync.go          同步：主机和设置组成的数据，在密码队列上读取已保存的密码，由主窗口的帧驱动自动同步，应用同步带回的结果（同步期间的改动再合并一次）
    options_sync.go  选项里的“同步”页
    account_sync.go  账户：令牌和同步密码存在系统凭据库，令牌续期（先读凭据库里的），登录和退出登录，登录失效，账户的操作记录；账户同步就是 sync.go 的同步驱动在账户的 syncTarget 上运行
    account_view.go  设备授权登录窗口、账户窗口（登录信息、同步密码、账户同步、操作记录）
    account_footer.go  左侧栏底部的账户状态条和账户卡片
    sync_choice.go   可能保存着旧数据的同步（首次同步、基准解不开、长时间未同步）的选择窗口，“同步”页和账户同步共用
    certs_http.go    让当前连接的服务器响应 SSL 证书应用的 HTTP 验证：先看 80 端口被谁占用，再用探测文件依次尝试各种方式（网站目录、80 端口空闲时应用自己的临时服务、Caddy 临时路由、80 端口透明分流、防火墙临时放行 80 端口，后两种需用户同意），用完撤销
    secrets.go       记住密码：凭据存储的键、后台读写队列、“记住密码”、密码框、彻底删除和复制连接时的密码
    closing.go       关闭主窗口、退出时做什么：隐藏到托盘、先确认
    windows.go       子窗口：按种类打开/聚焦/关闭，重绘所有窗口
    format.go        大小、速度、延迟的格式化
```

依赖方向是单向的：`app` 用其他所有包，`widgets` 只用 `icons`，其余包既不依赖界面，也互不依赖。

## 子窗口

和 FinalShell 一样，设置这类对话框是独立的窗口（MyGo 的子窗口，`WindowOptions.Parent`），不是主窗口里的浮层。目前有选项窗口、连接管理器、连接编辑器、“导入连接”窗口和文件编辑器，都是主窗口的子窗口，例外是从连接管理器打开的连接编辑器和导入窗口：它们是连接管理器的模态子窗口，和 FinalShell 一样。这样做的结果：

- macOS 上编辑器是连接管理器的 sheet，盖在连接管理器上，不挡主窗口。sheet 没有标题栏，所以模态窗口在 macOS 上把标题（“编辑连接”或“新建连接”）显示在窗口顶部（`windows.go` 的 `sheets`）。连接管理器默认 900×640，比编辑器大，sheet 放得下。
- Windows 上只禁用连接管理器，主窗口照常可用。
- Linux（GTK）上模态窗口会挡住本程序所有窗口，编辑器开着时主窗口的终端也不能输入。FinalShell 自己的对话框（Swing 默认的应用级模态）也是这样，编辑一个连接的时间很短，所以接受。
- 从主窗口打开的编辑器（新标签页上的“新建连接”）仍然是主窗口的普通子窗口，不管连接管理器开没开，免得在 macOS 上变成另一个窗口（可能在后面）的 sheet。

子窗口是这样工作的：

- 每种窗口（`WindowKind`）同时只开一个：`a.openWindow(spec, view)` 在已经打开时只把它提到前面。`WindowSpec` 写标题（locales 里的函数，切换语言时重新取）、内容区大小、最小尺寸、父窗口（默认主窗口）和是否模态。
- 窗口里按 Esc（macOS 上还有 Cmd+W）或调用 `a.closeWindow(kind)` 关闭。关闭父窗口会一起关闭它的子窗口；关闭主窗口会关闭所有子窗口。`WindowSpec.OwnKeys` 把 Esc 和 Cmd+W 留给窗口自己（文件编辑器用 Cmd+W 关闭标签）。`CloseRequested` 在用户点关闭按钮时先问窗口，返回 false 就不关（编辑器有没保存的修改时先问），程序自己关窗口不问。`Closed` 在窗口关掉后调用。标题变了（编辑器换了标签）调用 `Platform.RetitleWindow`。
- 所有窗口共用一个 `App`，都在 UI 线程上。一个窗口只会在自己的输入之后重绘。改了别的窗口也显示的状态（保存的主机、设置）之后调用 `a.redraw()`，重绘所有窗口。`App.post` 投递的工作做完也会重绘所有窗口。
- 测试里 `fakePlatform` 记下打开的窗口，`p.show(t, kind)` 用一个单独的 `ui.Tester` 画出它的内容。

各平台的行为（读 MyGo v0.8.1 后端代码确认的，还没在真机上逐一试过）：

| | 普通子窗口 | 模态（`Modal`） |
|---|---|---|
| macOS | 普通 `NSWindow`，总在父窗口上面，父窗口最小化时跟着隐藏 | 父窗口的 sheet（从标题栏下方滑出，没有自己的标题栏，位置由系统决定）；父窗口本身是子窗口时也一样 |
| Windows | 父窗口拥有的窗口（owner），总在父窗口上面，没有自己的任务栏按钮 | 打开期间禁用父窗口（`EnableWindow`），只禁用直接的父窗口 |
| Linux | GTK `transient_for` 父窗口 | `gtk_window_set_modal`：GTK 会挡住本程序其他所有窗口的输入，不只是父窗口。Wayland 下窗口位置由合成器决定 |

子窗口打开时居中在父窗口上方，不能最小化。

## 选项窗口加一页

页面都列在 `internal/app/options.go` 的 `optionPages` 里，按树的顺序，父页面在子页面前面。`view` 为 `nil` 的页面显示“这些选项将在以后的版本中提供。”

给一页加内容：在新文件里写 `func (a *App) fontPage(c *ui.Context)`，把那一项的 `view: nil` 改成 `view: (*App).fontPage`。新页面就加一项 `{id: ..., parent: ..., title: locales.Xxx, view: ...}`。每项占几行，几个人同时改不同的页面不会改到同一行。

页面里改设置用 `a.changeSettings(func() { ... })`，会保存并重绘所有窗口。

## 加一个导入来源

导入窗口列出 `internal/importer` 的来源，顺序是 `importer.go` 里 `readers` 的顺序。一个来源是一个 `Kind` 加一个 `Reader`：

```go
const Xshell Kind = "xshell"

var xshellReader = &Reader{
	Kind:   Xshell,
	Folder: true,             // 用户选目录；否则选文件，
	                          // 扩展名是 Extensions: []string{"csv"}（不写就是任意文件）
	Find:   FindXshell,       // 默认的文件或目录，没有就是 ""；根本没有默认位置就是 nil
	Read:   ReadXshell,       // func(path string) (*Source, error)
}
```

步骤：

1. `internal/importer/<来源>.go`：`Kind` 常量、`Reader`、它的 `Find` 和 `Read`，以及一段注释写清楚对这个格式知道什么、从哪里知道的。`Read` 返回的 `Source` 带着 `Kind` 和读的 `Path`；每个连接是一个 `Entry`：`Host`（没有 ID 和文件夹）、`Folder`（顶层是 nil）、`File`（某一行用 `At(file, line)`）、`KeyFile` 是来源写明的私钥文件、`NeedsKey` 是存在客户端自己密钥库里的私钥、`Jump` 是它的跳板机那一条、`Note` 是没有导入的设置、`Password` 只给用户自己写的列表用（存进密钥库，不会写进 `hosts.json`）。读不了的是 `Problem`（`NewProblem`、`ReadProblem`）；一个连接都没有就返回 `ErrNoConnections`。来源自己的 `Reason` 或 `Note` 是这个文件里的常量；故意跳过（不算失败）的原因在这个文件的 `init` 里加进 `skipped`：`func init() { skipped[Telnet] = true }`。`ReadText` 按文件实际的编码读文本文件，`sortSource` 按 FinalShell 那样排序。测试写在 `<来源>_test.go`，编造的样例放在 `testdata/<来源>/`。
2. 在 `importer.go` 的 `readers` 里加一行，位置就是窗口里列出的位置。
3. 在 `internal/app/import_sources.go` 的 `importTexts` 里加一项：列表里的名字、选择对话框的标题、文件类型的名字（有扩展名的文件来源）、找不到时说什么、表格上面的提示（加密密码的客户端用 `locales.ImportPasswordsNote(name)`）。新的 `Reason` 或 `Note` 在同一个文件的 `importProblemText` 或 `importNoteText` 里加文案。可选的 `errorText` 用应用自己的话说来源特有的错误（否则窗口显示“无法读取”和错误本身）；`template` 是“保存模板…”要写的文件，给用户自己写的来源用，比如服务器列表（`import_table.go`）。文案两种语言都要加（见[加一条文案](#加一条文案)）。

来源没有文案时 `TestImportSourcesListed` 会失败。加来源不用改 `import.go` 的其他地方。

## 会话的分屏

会话的终端可以分成几个分屏（`panes.go`）。分屏是一棵二叉树 `paneTree` 的叶子：内部节点 `paneNode` 有方向（`splitRight`、`splitDown`）、第一个子节点占的百分比和两个子节点；视图（`paneview.go`）用嵌套的 `ui.SplitPercent` 和 `ui.SplitVerticalPercent` 排布它们。

- 每个终端自己的东西在 `pane` 上：终端、查找栏（`findState`）、跟随 shell 目录和前台程序的读取（`shellDirState`）、本地程序的标题。每个连接的东西留在 `Session` 上：客户端、SFTP、监控、隧道、命令输入框。
- `Session.term()` 是获得焦点的分屏的终端，`Session.pane()` 是获得焦点的分屏：会话没有别的终端需要同步。命令输入框的 `sendLine`、命令页、命令编辑器和发送目标都通过它到达会话，所以都发给获得焦点的分屏，每个会话一次。
- `connect` 在同一个连接上按树的顺序依次给树里每个分屏打开 shell：第一次是只有一个分屏的树，重新连接时是会话原来的树。`connectLocal` 对本地程序也一样。分屏（`splitPane`）在会话的客户端上再开一个 shell，不在 UI 线程上，shell 开好后才加上分屏。
- 分屏的终端结束时（`paneExited`）：还有别的分屏且客户端还活着（在连接上发一个 keepalive 请求就知道），只关闭这个分屏；否则会话断开，和只有一个终端时一样，并保留分屏树给重新连接用。
- 跟随分屏 shell 的读取用 `monitor.ShellPick` 从 `/proc` 读它：按打开的顺序（`paneTree.order`）它在连接的 shell 里排第几，也就是它们在服务器上启动时间的顺序。
- `paneTree.remove` 和 `paneTree.insert` 把一个分屏拿出来、放到另一个分屏的前面或后面。拖动分屏松手时调用的 `paneTree.move` 就是先拿出来再放进去，并保持 `paneTree.order` 不变：挪过的分屏仍然读自己的 shell，因为它看的是 shell 打开的顺序，不是分屏的位置。`paneTree.swap`（“交换分屏”快捷键）交换两个叶子的分屏。
- 拖动用 MyGo 窗口内的拖放：分屏的把手是拖动源（`Element.Drag`，值是 `paneDrag`），每个分屏的框接收它（`ui.DragOver`、`ui.Drop`），用 `dropSide` 选择放到哪一边。框用不接收输入的 `PointerPosition` 读鼠标位置，在顶部的那一条区域里显示把手；那里只有把手本身接收按下。把手被按住时（`App.moving`）一直保留：元素没了按下就结束，MyGo 的拖动也随按下结束。
- 分屏的东西都不保存。

## 关闭和退出

| | 点关闭按钮 | 退出（托盘菜单、Cmd+Q、SIGINT） |
|---|---|---|
| 开了托盘（且系统有托盘） | 隐藏到托盘，不问 | 有会话打开且开了确认：先问 |
| 没开托盘 | 有会话打开且开了确认：先问，确定后退出 | 同左 |

“有会话打开”指已连接或正在连接。逻辑在 `closing.go`（`CloseRequested`、`QuitRequested`，用假的 Platform 测试），`main.go` 在主窗口的 `OnClose` 和 `App.OnBeforeQuit` 里调用它们。确认框是 `mygo.Dialog.Message`，在 goroutine 里等用户回答，答“退出”后再调 `mygo.App.Quit()`。

各平台的行为是读 MyGo v0.8.1 代码确认的，没有在真机上试过：

- macOS：托盘图标在菜单栏，是模板图（随菜单栏变色），点击弹出菜单。Dock 图标一直在，点它（`OnActivate`）显示隐藏的窗口。确认框是主窗口的 sheet（窗口隐藏时是独立的框）。
- Windows：左键单击图标显示窗口，右键弹出菜单，模板图在深色任务栏上画成白色。
- Linux：用 AppIndicator，需要 `libayatana-appindicator3`。没有时 `NewTray` 报错，窗口不隐藏。GNOME 默认不显示 AppIndicator 图标（要装扩展），这时图标创建成功但看不见。再启动一次程序就能把窗口找回来（见下）。

## 单实例

程序同时只运行一个（`mygo.App.RequestSingleInstanceLock`）。再次启动时，新进程把命令行交给已经在运行的那个后退出，运行中的程序把主窗口显示出来（在托盘里就从托盘恢复，最小化了就还原）并放到最前面。这样两个进程也不会同时写 `hosts.json`、`settings.json`。

- 锁按应用名区分（打包后加上 identifier），所以 `mygo dev` 的开发版和安装版互不影响。
- 程序退出时释放锁，崩溃留下的锁文件下次启动会清掉。
- Wayland 下靠新进程带来的激活令牌获得焦点。Windows 下新进程把前台权限让给运行中的程序。macOS 从 Finder 或 Dock 打开时系统本来就只开一个；点 Dock 图标走 `OnActivate`，同样会把托盘里的窗口显示出来。

## 加一条文案

1. 在 `locales/en.json` 里加 key 和英文（带参数的写在 `@key.placeholders` 里），在 `locales/zh-Hans.json` 里加中文。
2. 运行 `go tool mygo generate`（`mygo dev` 会自动做），代码里用 `locales.Key(...)`。提交重新生成的 `locales/catalog_gen.go`。

格式是 ICU MessageFormat，见 MyGo 的 [i18n 文档](https://github.com/egoist/mygo/blob/main/docs/i18n.md)。

## 编写插件

插件是 `plugins/<id>/` 下的一个文件夹，`plugins/ossfs` 是完整示例，不需要写 Go，也不需要编译：

- `plugin.json`：`id`（小写）、`name` 和 `description`（字符串，或 `{"en": …, "zh-Hans": …}`）、`version`（`1.2.3`）、`app`（最低应用版本，可选）、`icon`（应用自带的 Lucide 图标名）和 `tint`、`scope`（`server` 表示属于某个连接的窗口，或 `global`）、`permissions`（`ssh`：`exec`、`root`；`http`：`api.example.com` 或 `*.example.com` 形式的地址）、`settings`（每项有 `key`、`label`、`type`：`text`、`password`、`select`、`checkbox` 或 `number`，以及 `scope`：`host` 或 `global`）和 `window`（`width`、`height`）。
- `ui.json`：`menu`（左侧菜单，选中项作为 `menu` 传给每个动作）、`toolbar`（按钮）、`table`（`source` 是返回 `{rows, banner}` 的动作，`columns` 每列有 `field` 和 `links`）、`forms`（`title` 可用行的 `{字段}`，`load`、`submit`、`fields`，`log` 表示实时显示输出）和 `settings`（配置表单的标题和 `validate` 校验动作）。按钮、链接或横幅上的按钮可以打开 `form`、打开 `settings`、用浏览器打开 https 的 `url`，或在 `confirm` 确认后执行 `action`；`when` 和 `unless` 让链接只在该字段有值（或没有值）的行显示。
- `main.js`：每个动作是一个导出，`exports.list = function (args) { … }`，`args` 包含行的字段、表单的值和 `menu`。抛出 `Error` 告诉用户哪里出错，返回 `{msg}` 告诉用户做了什么。它运行在 goja 中（ECMAScript 5.1 加大部分 ES6），可用：`ssh.run(script, {root, log})` → `{ok, code, stdout, stderr, error}`、`http.fetch(url, {method, headers, body})` → `{status, ok, body, headers}`、`crypto.hmac(alg, key, data, "base64"|"hex")`、`crypto.hash(alg, data, enc)`（`sha1`、`sha256`、`md5`）、`base64`、`xml.parse`、`clock.httpDate()`、`settings.get/set(key)`、`plugin.file("scripts/x.sh")`、`sh.quote`、`host.id`、`host.title`、`app.lang` 和 `log`。每次调用都有时限，同一窗口的调用依次执行。
- `scripts/`：在服务器上运行的 shell 脚本，用 `plugin.file` 读取、`ssh.run` 执行。保持 POSIX sh 和 LF 换行（`.gitattributes` 会保证），参数放在用 `sh.quote` 引用的变量里传入，绝不要打印密钥：输出可能显示在日志弹窗里。

测试插件时直接用运行时，参照 `plugins/ossfs_test.go`：`pluginhost.Load`，用假的 `Host` 调 `pluginhost.Start`，再 `Call` 它的动作；脚本可以用 `sh` 在临时文件夹里的文件上运行。`TestEveryPluginLoads` 检查每个插件文件夹。在应用里用插件中心的开发者模式试用，用 plugin-release skill（`.claude/skills/plugin-release`）发布：`go run ./tools/plugins status | bump | pack | publish`。
