# 插件框架设计（可热加载、可安装卸载、自带配置）

日期：2026-12-01　状态：**待审核**　分支：`feature/plugin-ossfs`

## 1. 背景与目标

宝塔面板的软件商店有大量「表格 + 表单弹窗」型插件（如「对象存储自动挂载」）。
本项目要逐个集成这类能力，且要求：

- 插件**不随应用发版**：在应用内安装、更新、卸载，装完即用，无需重启（热加载）。
- 插件有**自己的配置**（全局或按服务器），自动生成配置界面。
- 第一个插件：对象存储自动挂载（阿里云 OSS），行为对齐宝塔 ossfs 插件 v1.8。

非目标：图表、编辑器、终端类等复杂界面仍用编译进应用的方式实现（见 roadmap「Features as plugins」）。

## 2. 方案选择（已由 owner 确认）

| 方案 | 结论 |
|---|---|
| Go `plugin`（.so） | 不支持 Windows，排除 |
| 本机 Python / Node 进程 | Windows 用户普遍没装；打包 Node +40–80 MB，排除 |
| 服务器上 Python / Node | CentOS 7 只有 Python 2.7、精简镜像没有 Python、Node 更少；宝塔能用是因为自带 pyenv，排除 |
| HTML 界面（照搬宝塔 index.html） | 需要内嵌 WebView，体积大、与原生界面割裂，排除 |
| **内嵌 JS 引擎 goja + 声明式界面 + 服务器 shell 脚本** | **采用**：纯 Go、三平台一致、零安装；服务器侧只依赖 sh |

## 3. 插件包格式

一个插件是一个 zip，解压后：

```
ossfs/
  plugin.json      清单
  main.js          逻辑（在 goja 里运行）
  ui.json          界面声明
  scripts/*.sh     在服务器上执行的脚本，main.js 用 plugin.script("mount.sh") 读取
  icon.svg         图标（可选，缺省用 Lucide 图标名）
  locales/en.json, zh-Hans.json   文案（可选）
```

`plugin.json`：

```json
{
  "id": "ossfs",
  "name": {"zh-Hans": "对象存储自动挂载", "en": "Object Storage Mount"},
  "description": {"zh-Hans": "…", "en": "…"},
  "version": "1.0.0",
  "app": ">=2.0.70",
  "icon": "cloud-upload", "tint": "#16a34a",
  "scope": "server",
  "permissions": {
    "ssh": ["exec", "root"],
    "http": ["*.aliyuncs.com"],
    "secrets": true
  },
  "settings": [
    {"key": "keys.id", "label": {"zh-Hans": "key_id"}, "type": "text", "scope": "host"},
    {"key": "keys.secret", "label": {"zh-Hans": "key_secret"}, "type": "password", "scope": "host"}
  ]
}
```

- `scope: "server"`：插件窗口属于某个连接（桌面模式下在该服务器的桌面上打开）；`"global"`：与服务器无关。
- `permissions` 在安装时展示给用户确认，运行时强制执行：未声明的 HTTP 主机、未声明 `root` 时以 root 执行，都会直接报错。

## 4. 运行时（`internal/pluginhost`，新包，不依赖 UI）

- 每个「插件 × 连接」一个 goja VM，跑在专属 goroutine 上，按顺序处理任务队列（goja 不是并发安全的）。
  UI 调用 action → 任务进入队列 → 结果通过 `App.post` 回到 UI 线程。
- 每个 action 默认 2 分钟超时（`vm.Interrupt`）；窗口关闭或连接断开时中断。
- 暴露给插件的 API（同步调用，只阻塞插件自己的 goroutine）：

| API | 说明 |
|---|---|
| `ssh.run(script, {root, stdin, timeout, onOutput})` | 通过现有 `opsConnection` 执行；`root` 走现有提权流程，脚本经 stdin 传输（`ScriptStdin`），密钥不会出现在 `ps` 里；`onOutput` 把输出实时推给日志弹窗 |
| `http.fetch(url, {method, headers, body})` | 仅限 `permissions.http` 中声明的主机；响应上限 16 MB |
| `crypto.hmacSHA1/hmacSHA256/sha256/md5/base64` | 云 API 签名 |
| `xml.parse`、`JSON` | 解析云 API 响应 |
| `config.get/set(key)` | 非机密配置，存 `<配置目录>/plugin-data/<id>/settings.json`（按 host 分区） |
| `secrets.get/set(key)` | 机密配置，存系统凭据库，键为 `plugin/<id>/host/<hostID>/<key>` |
| `plugin.script(name)`、`plugin.t(key)` | 读包内脚本、取本地化文案 |
| `host.info()` | 当前连接的标题、用户名（不含密码） |

## 5. 声明式界面（`ui.json`，由 `internal/app` 原生渲染）

覆盖宝塔 `bt_tools.table/form` 的能力：

```json
{
  "menu": [{"id": "alioss", "label": "阿里云"}],
  "toolbar": [
    {"label": "添加存储桶", "primary": true, "form": "addBucket"},
    {"label": "密钥配置", "form": "keys"}
  ],
  "table": {
    "source": "list",
    "empty": "列表数据为空",
    "columns": [
      {"field": "bucket", "title": "存储桶名", "width": 150},
      {"field": "path", "title": "挂载目录", "cell": "pathCell"},
      {"field": "regionTitle", "title": "所在地区"}
    ]
  },
  "forms": {
    "keys": {"title": "【阿里云OSS】密钥配置", "load": "getKeys", "submit": "setKeys", "submitLabel": "保存",
             "fields": [{"name": "id", "label": "key_id", "type": "text", "required": true}],
             "help": [{"text": "如何获取存储桶密钥信息？", "url": "https://help.aliyun.com/..."}]}
  }
}
```

- 字段类型：text、password、select（静态选项或 `optionsAction`）、checkbox、number、textarea、help。
- 单元格：text、link 按钮（如「点击挂载」「卸载」）、状态点；行操作可以打开表单、弹确认框或调用 action。
- action 返回 `{ok, msg, refresh, rows, log}`；长任务用日志弹窗实时显示输出（复用现有 `opsWorkDialog` 的样式）。
- 状态横幅：插件的 `status` action 可以返回提示和按钮，例如「服务器未安装 ossfs」配一个「安装」按钮。

## 6. 插件中心（安装 / 更新 / 卸载 / 开发模式）

- 桌面「应用中心」新增「插件」分类；另有一个「插件中心」应用，分「商店 / 已安装」两页。
- **商店**：从官方索引 `index.json` 读取插件列表（每项含 id、版本、zip 地址、sha256、大小）。
  索引本身用**插件专用 Ed25519 密钥**签名（与应用更新密钥分开），应用内置公钥。
- **安装**：下载 zip → 校验 sha256 和索引签名 → 展示权限 → 用户确认 → 解压到 `<配置目录>/plugins/<id>/<版本>/` → 注册为桌面应用。全程不重启。
- **更新**：解压新版本后切换过去，再删掉旧版本；已打开的窗口提示重新打开。
- **卸载**：注销桌面应用并删除插件目录；询问是否同时删除它的配置和凭据。服务器上已有的东西（如已经挂载的桶）**不会自动清除**，卸载前会提醒。
- **启用 / 停用**：停用的插件隐藏入口、不运行，配置保留。
- **开发模式**（设置里的开关）：选择本地文件夹直接加载（不验签，界面上始终标出「开发中」）；文件变化后自动重载 VM 和界面，相当于热加载。
- 桌面应用注册表由「只在 init 时注册」改为支持运行时增删（`registerDesktopApp` / 新增 `unregisterDesktopApp`）。

## 7. 存储与同步

| 内容 | 位置 |
|---|---|
| 插件代码 | `<配置目录>/plugins/<id>/<版本>/` |
| 已安装列表与启用状态 | `<配置目录>/plugins/installed.json` |
| 非机密配置 | `<配置目录>/plugin-data/<id>/settings.json` |
| 机密配置 | 系统凭据库 `plugin/<id>/...`；删除服务器时一并删除它在各插件下的凭据 |

第一版**不参与云同步**（同步会引出「删除如何传播」的问题，见 no-add-only-sync），放到后续版本。

## 8. 第一个插件：对象存储自动挂载（ossfs）

对齐宝塔的行为（宝塔后端是加密的，以下由明文前端、服务器上的运行痕迹和它的只读接口返回值黑盒还原）：

- 列表：用 AccessKey 调 `ListBuckets` 列出账号下**全部**存储桶；已挂载的显示「目录 | 卸载」，未挂载的显示「点击挂载」；地区显示中文名（27 个地域，与宝塔一致）。已挂载但不属于该账号的桶也会列出，方便卸载（这一点是对宝塔的改进）。
- 密钥配置：回显为 `前4位 ***** 后4位`；保存前先调用 `ListBuckets` 校验，未修改的脱敏值保持原值。
- 添加存储桶：调 `PutBucket` 在所选地域**新建**一个私有、标准存储的桶。
- 挂载：默认目录 `/www/ossfs/alioss/<桶名>`，可勾选「开启内网挂载」（使用 `-internal` 端点）。依次写 `/etc/passwd-alioss_ossfs`（权限 600）、执行 `ossfs <桶> <目录> -o passwd_file=… -o url=…`、确认挂载成功，再把同一行写进 `/etc/init.d/ossfs` 的 `#MOUNT#` 之后，并设置开机启动。文件和格式与宝塔完全相同，双方挂载的桶互相可见。
- 卸载：`fusermount -u`，删除开机脚本中对应的行；没有其他挂载再用到这个桶时，删除它在 passwd 文件里的那一行。
- 安装 ossfs：按系统选择阿里云官方的 ossfs 1.91.12 安装包（CentOS 7/8、Rocky 9、Alinux 2/3/4、Ubuntu 20/22/24、Debian 11–13），从 `gosspublic.alicdn.com` 下载，用系统包管理器安装。
- 已完成并验证的部分：Go 版逻辑（签名、脚本、解析、选包）有 10 个单元测试；签名已用真实阿里云接口只读验证（正确密钥能列出桶，错误密钥返回 `SignatureDoesNotMatch`）。
  框架完成后将这些逻辑**移植**到 `main.js` + `scripts/*.sh`，Go 版不再保留。Go 版里的测试用例改写成插件的测试用例（见第 9 节）。

## 9. 测试

- `internal/pluginhost`：权限拦截（未声明的主机、未声明的 root）、超时中断、任务队列顺序、凭据隔离。
- 声明式界面：用 `ui.NewTester` 渲染示例插件，覆盖表格、表单、校验、确认框、日志弹窗；`SHOT_DIR` 保存截图。
- 插件中心：签名错误、sha256 不符、版本不兼容、安装、更新、卸载、开发模式重载。
- ossfs 插件：`main.js` 的单元测试（用 Go 测试驱动 VM，模拟 `ssh.run` 和 `http.fetch`）。在 Docker 测试机（需 `--device /dev/fuse`）上跑一遍完整流程：安装 ossfs → 挂载 → 读文件 → 卸载 → 检查开机脚本。
  真实云端只做只读调用；需要写入的测试，用 owner 提供的**专用测试 AccessKey 和测试桶**。

## 10. 任务拆分（按 PR）

1. **pluginhost 运行时**：包格式解析、goja VM、任务队列、全部宿主 API、权限、单元测试。
2. **声明式界面渲染器**：`ui.json` 的表格、表单、确认框、日志弹窗、状态横幅；桌面应用注册表支持运行时增删；新增「插件」分类。
3. **插件中心**：索引与签名、下载安装、更新、卸载、启用停用、开发模式热重载；插件签名密钥与打包工具 `tools/plugins`。
4. **配置系统**：根据 `settings` 自动生成配置页；凭据随服务器删除一并清理。
5. **ossfs 插件**：移植 + 测试 + Docker 测试机实测；发布到官方索引。
6. **文档**：features / configuration / development（中英文）、roadmap，以及插件开发指南 `docs/*/plugins.md`。

每个 PR 合入前都需要通过 `go test -race ./...`、`go vet ./...` 和 `go tool mygo vet`。

## 11. owner 决定（2026-12-01）

1. **一个仓库搞定**：插件源码放在本仓库根目录 `plugins/<id>/`；发布到本仓库的一个固定 GitHub Release，
   tag 为 `plugins`，标为**预发布、不设为 Latest**。应用自动更新只认 `releases/latest` 和 `v` 开头的非预发布 tag，
   release-local 只认 `v2.0.N`，因此这个 Release 两边都不会干扰。
   - Release 附件：`index.json`（每个插件的版本、zip 地址、sha256、大小、最低应用版本）、`index.json.sig`、`<id>-<版本>.zip`（旧版本保留，便于回退）。
   - 发布命令：`go run ./tools/plugins publish <id>`，依次打 zip、更新索引并签名、用 `gh release upload --clobber` 上传。
   - 应用从 `https://github.com/geekoutnet/finallyshell/releases/download/plugins/index.json` 读取索引，再按索引下载 zip。
2. **经典模式**：第一版只在桌面模式提供入口。
3. **签名密钥**：使用一把固定的 Ed25519 密钥，**公钥和私钥都放在仓库里**（私钥在 `tools/plugins/signing.key`），这是 owner 明确的决定。
   代价：私钥公开后，签名只能保证文件完整（防传输损坏、防下载到坏文件），不能防止他人冒充发布。
   以后要收紧，只需把私钥移出仓库、换一把新密钥。
4. **版本**：固定 tag 只是存放附件的地方，版本以 `plugin.json` 的 `version` 为准。
   每个版本一个 zip（`<id>-<版本>.zip`），旧版本保留，可以回退。已经发布过的版本号，`publish` 拒绝覆盖。
   `index.json` 记录每个插件的最新版本、历史版本和最低应用版本；应用比较后显示「更新」，应用版本过旧时提示先升级应用。
5. **网络**：插件中心读取索引、下载、检查更新时，复用 Mihomo 订阅的 `mihomoHTTPClient`，
   可选直连、系统代理或某个 Mihomo 节点（节点模式下包括重定向在内全部流量都走该节点）。选择保存在设置里。
   插件运行时的 `http.fetch` 默认使用系统代理，不受这个选项影响。
