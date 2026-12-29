# 配置文件

[English](../en/configuration.md) · 简体中文

Finallyshell 把主机和设置存在普通的 JSON 文件里。密码从不写进去，存在系统的凭据存储里，macOS 上存在应用自己的加密文件里。这一页说明这些文件，每项设置背后的选项见 [features.md](features.md)。

- [配置目录](#配置目录)
- [hosts.json](#hostsjson)
  - [隧道](#隧道)
  - [代理](#代理)
  - [文件夹、已删除的主机和其他字段](#文件夹已删除的主机和其他字段)
  - [安全](#安全)
- [settings.json](#settingsjson)
- [db.json](#dbjson)
- [同步](#同步)
- [命令历史](#命令历史)
- [quickcommands.json](#quickcommandsjson)
- [commandeditor.txt](#commandeditortxt)
- [update-check.json](#update-checkjson)
- [mygo.json 里的 updates](#mygojson-里的-updates)
- [密码存在哪里](#密码存在哪里)
- [SSH 密钥存在哪里](#ssh-密钥存在哪里)

## 配置目录

所有文件都在 `<用户配置目录>/finallyshell/` 里，用户配置目录是 Go 的 `os.UserConfigDir()`：macOS 上是 `~/Library/Application Support`，Windows 上是 `%APPDATA%`，Linux 上是 `$XDG_CONFIG_HOME` 或 `~/.config`。设了环境变量 `FINALLYSHELL_DIR` 时，改用那个目录。

| 文件 | 内容 |
|---|---|
| `hosts.json` | 保存的主机和文件夹（见下面）。 |
| `hosts.v1.json` | 迁移第 1 版的 `hosts.json` 时保留的原文件。 |
| `hosts.json.broken-<日期-时间>` | 读不出来的 `hosts.json` 的副本。 |
| `settings.json` | 选项（见下面）。 |
| `chats.json` | 按主机 ID 保存的本地 AI 对话，包括助手执行过的命令和退出码；不含命令输出、上下文附件、基于附件生成的回复或 API 密钥，不参与同步。提问附带的文件和图片只保存名称、位置（`path`、`server`、`uploaded`）和大小，不保存内容。 |
| `sysproxy-backup.json` | 隧道接管系统代理前的本机设置恢复快照。 |
| `db.json` | 按 SSH 主机 ID 保存的本机数据库连接配置，不含凭据和查询历史。 |
| `browser-kernels/` | 服务器浏览器下载的浏览器：`chrome/`、`firefox/` 和 `camoufox/`，各含 `kernel.json`（版本、可执行文件、大小）和解压后的浏览器 `app/`。安装时先解压到 `.tmp-*` 目录，再整体替换；删除时先把目录移到 `.trash-*`。中断留下的目录在应用启动后首次打开窗口时清除（`.tmp-*` 要放满一天）。不参与同步。 |
| `browser-profiles/` | 服务器浏览器的本机配置目录，按 SSH 主机 ID 隔离。基于 Chromium 的浏览器在对应配置中保存常规浏览数据；Firefox 使用停止后删除的临时配置。不参与同步。 |
| `log-paths/<连接哈希>.json` | 每个连接最近输入的最多 12 个远程日志路径，仅存本机，不保存日志内容。旧版本以 `.bak-YYYYMMDDHHMMSS` 为后缀。 |
| `known_hosts` | 信任过的主机指纹。 |
| `nginx-docker-operations.ledger`、`nginx-docker-operations.lock` | 自管 Nginx 的本机操作号、请求摘要、已认证 SSH 目标和结果，不参与同步。请保留两个文件，部署归属核验和断线对账都依赖它们。不保存日志、配置内容或凭据。 |
| `background-<时间>.<扩展名>` | 终端背景图片的副本。 |
| `icon-themes/` | 从 VSIX 文件安装的文件图标主题，存成 `<发布者>.<名称>.vsix`。 |
| `sync-state.json` | 上次同步的状态（见[同步](#同步)）。 |
| `hosts.before-sync.json` | 上次改动了它的同步之前的 `hosts.json`。 |
| `account-sync-state.json` | 账户上次同步的状态（见[账户](#账户)）。 |
| `account-log.json` | 账户的操作记录（见[账户](#账户)）。 |
| `history/<主机 ID>.txt` | 命令输入框按主机保存的历史，本地终端的历史是 `history/local.txt`（见[命令历史](#命令历史)）。 |
| `quickcommands.json` | 命令页的快捷命令（见 [quickcommands.json](#quickcommandsjson)）。 |
| `quickcommands.json.broken-<日期-时间>` | 读不出来的 `quickcommands.json` 的副本。 |
| `compose-templates.json` | 本机编排模板库，包含 YAML 和可选的 `.env` 内容。开启密码同步时，才会通过云同步传输 `.env`。 |
| `compose-templates.json.broken-<日期-时间>` | 模板库 JSON 无法解析时保留的副本。 |
| `compose-projects/<哈希>.json` | 按 SSH 主机和账号保存在本机的项目登记，包含编排文件路径、备注与来源模板 ID。 |
| `commandeditor.txt` | 命令页里命令编辑器的文本（见 [commandeditor.txt](#commandeditortxt)）。 |
| `bulk-runs/` | 最近 20 次[批量执行](features.md#批量执行)的本地记录，每次一个 JSON 文件。仅在勾选时保存脚本，从不保存输出，不参与同步。 |
| `geo/` | IP 位置数据，只在你同意时下载：`ip2region_v4.xdb`、`ip2region_v6.xdb`，以及在线查询结果的缓存 `cache.json`（见 [IP 归属地](features.md#ip-归属地)）。 |
| `certs/` | SSL 证书应用的证书、私钥和 Let's Encrypt 账户（见 [SSL 证书](#ssl-证书)），不参与同步。 |
| `mihomo.json` | Mihomo 节点库：订阅和它们的节点（见 [mihomo.json](#mihomojson)）。不同步。 |
| `plugins/` | 插件：`installed.json`（装了哪些插件、版本、是否启用、开发者模式的文件夹、插件中心的网络），每个插件的文件在 `<id>/<版本>/`，`data/<id>/settings.json` 是它除密码外的配置（见[插件](#插件)）。 |
| `mihomo/` | Mihomo 内核：`kernel/v1.19.34/` 下是可执行文件和 `kernel.json`；运行时有 `run/config.yaml`（权限 600），退出时删除。不同步。 |

`mygo dev`、`go run` 和安装版用的是同一个目录，所以共用主机和设置。

编辑器下载下来、要用默认程序打开的文件不放在这里，而是放在缓存目录：`<缓存目录>/finallyshell/opened/<时间>/`。超过一天的文件夹在下次这样打开文件时删掉。

## hosts.json

`hosts.json` 从第 2 版起是一个对象，第 1 版是主机数组。第 1 版的文件在第一次读取时自动迁移：原文件另存为 `hosts.v1.json`，下次保存时改写成第 2 版。

```json
{
  "version": 2,
  "folders": [{"id": "f1", "name": "生产"}, {"id": "f2", "name": "数据库", "parent": "f1"}],
  "hosts": [{
    "id": "h1", "name": "web", "addr": "203.0.113.10", "port": 2222, "user": "root",
    "auth": "key", "keyPath": "~/.ssh/id_ed25519",
    "folder": "f2", "notes": "备注", "noMonitor": true,
    "termType": "vt220", "backspace": "ctrl-h", "noRememberPassword": true,
    "monitorIfaces": ["eth0", "wg0"],
    "proxy": {"kind": "jump", "jumpHost": "h2"},
    "tunnels": [
      {"kind": "local", "listenPort": 15432, "targetHost": "db.internal", "targetPort": 5432},
      {"kind": "remote", "listenHost": "0.0.0.0", "listenPort": 8080, "targetHost": "127.0.0.1", "targetPort": 3000, "disabled": true},
      {"kind": "dynamic", "listenPort": 1080}
    ],
    "lastConnectedAt": "2026-11-07T10:00:00+08:00",
    "createdAt": "2026-10-01T09:00:00+08:00"
  }, {
    "id": "h2", "name": "bastion", "addr": "198.51.100.1", "user": "jump", "auth": "password",
    "proxy": {"kind": "socks5", "addr": "127.0.0.1", "port": 1080, "user": "alice"}
  }]
}
```

### 通过 SSH 使用远程桌面

对 `kind: "rdp"` 的连接，可选字段 `rdp.sshHostId` 保存所选 SSH 主机的 ID。
缺省时，远程桌面客户端仍像以前一样直连。可选字段 `rdp.sshTarget` 保存 SSH
主机可访问的 `主机[:端口]`，不填端口则用 3389。不覆盖目标时，使用远程桌面
连接的 `addr` 和 `port`。这些字段不包含凭据；SSH 和远程桌面凭据仍使用系统凭据库。

### 通过代理使用远程桌面

`kind: "rdp"` 的连接也可以有 `proxy`，和 SSH 主机一样：类型为 `socks5`、`socks4`、
`http` 或 `https`；是代理库中代理的副本时带 `proxyId`。代理密码和 SSH 主机的代理
密码一样存在系统凭据库里。这类连接上 `jump` 类型的代理会被忽略（请用
`rdp.sshHostId`），编辑器也不接受同时设置代理和 `rdp.sshHostId` 或网关
（`rdp.gatewayUsage`）。

### 远程桌面客户端

`kind: "rdp"` 的主机用什么客户端打开由应用自动选择（见功能说明），没有设置项。
`rdp.certAddr` 和 `rdp.certSha256` 是内置客户端被告知信任的证书对应的
地址（`host:port`）及其 SHA-256（十六进制），作用同 SSH 的 `known_hosts`，随主机
一起同步。

### Telnet 和串口字段

- `kind` 缺省表示 SSH，`telnet` 表示 Telnet，`serial` 表示串口。
- Telnet 使用 `addr`、`port`（缺省为 23）、`user`、`termType`、`encoding`、`backspace` 和 `delete`。`telnet` 对象包含 `autoLogin`、`loginPrompt`、`passwordPrompt` 和 `keepAlive`。密码不写入 `hosts.json`；记住的密码保存在系统凭据库的 `host/<id>/telnet-password`，与 SSH 凭据分开，不参与同步。
- 串口以 `addr` 保存本机设备名，没有网络端口。`serial` 对象包含 `baud`、`dataBits`、`parity`（`none`、`odd`、`even`）、`stopBits`（1 或 2；Windows 上用 5 数据位时可选 1.5）、`flow`（`none`、`rtscts`、`xonxoff`）、`localEcho` 和 `lineEnding`（`cr`、`lf`、`crlf`）。字符编码和按键行为使用通用的 `encoding`、`backspace` 和 `delete` 字段。

`dockerRegistries` 保存每台主机的仓库地址 `address`，以及可选的 `name`（显示名）、`namespace`（命名空间）和 `note`（备注）。`dockerDefaultRegistry` 保存拉取或推送时预选的仓库地址。这些键随主机同步。Docker 自行将登录凭据保存在服务器 Docker CLI 的 `config.json`（通常为 `~/.docker/config.json`，或 `DOCKER_CONFIG` 指定的目录）或已配置的凭据助手中。

### 隧道

`hosts.json` 的 `tunnels` 保存每台主机的隧道。每条隧道有稳定的 `id`（旧条目再次保存时自动分配）、可选的 `name` 和 `description`，以及 `kind`：`local`、`remote`、`dynamic`、`http`、`remoteDynamic` 或 `remoteHTTP`。未知字段会原样保留。

- `listenHost` 默认是 `127.0.0.1`，`listenPort` 填 `0` 表示自动分配。远程监听必须用 IP 地址或 `localhost`。
- 固定转发使用 `targetHost` 和 `targetPort`；本地转发也可以使用 `targetSocket`。代理目标由客户端指定。`mixed` 让本机的 HTTP 或 SOCKS5 监听端同时提供两种协议。
- `proxyUser` 启用入站认证。远程隧道的 `upstream` 可填 `socks5://host:port` 或 `http://host:port`，可加 `user@`，不能包含密码；留空则直连。
- `allowFrom` 保存 IP 地址或 CIDR 网段。`maxConns`、`rateKBps`（单向 KiB/秒）、`idleSeconds` 默认不限制。`disabled: true` 表示不随会话自动启动。
- `background: true` 将隧道标记为通过独立 SSH 连接自动启动，而不是随终端会话启动。本设备可在 `settings.json` 中通过 `"tunnelManager": {"noAutostart": true}` 禁用后台自动启动；该设置不参与同步。后台 SSH 沿用交互式 SSH 的 `known_hosts`、既有主机凭据键和 `keepAliveSeconds`，管理器不另外存储 SSH 凭据。
- `systemProxy` 和 `pac`（规则列表）让运行中的本机代理隧道成为这台电脑的系统代理。原来的系统设置保存在本机的 `sysproxy-backup.json`，不同步，只在成功恢复后删除，不要复制到其他电脑。在 macOS 上，恢复后原本为空的代理地址可能保留未生效的值，对应代理仍为禁用状态。

隧道密码不写入 `hosts.json`，也不同步。系统凭据库的键是 `host/<主机 ID>/tunnel/<隧道 ID>/password` 和 `host/<主机 ID>/tunnel/<隧道 ID>/upstream/password`。配置了用户名但没有对应密码时，不会打开监听。开放监听的注意事项见[隧道](features.md#隧道)。

`serverRelay` 为远程隧道启用服务器中继。本机的 `tunnel-firewall.json` 记录
公网访问助手添加的规则，包括 SSH 主机及端点、隧道 ID、端口、后端及规则标记
或区域。此文件不含凭据、不参与同步。删除该文件不会移除服务器上的规则。

### 代理

`proxy` 是怎么连到这台主机：

- `kind` 为 `socks5`、`http`、`https` 或 `socks4`，有 `addr`、`port`，代理需要认证时有 `user`（SOCKS4 是用户 ID）；有 `proxyId` 时，它是代理库中这个 ID 的代理的副本，修改代理库会一起更新；
- 或者 `kind` 为 `jump`，`jumpHost` 是跳板机的主机 ID。
- 或者 `kind` 为 `mihomo`，`nodeId` 是 [mihomo.json](#mihomojson) 中节点的 ID。不支持它的版本会拒绝连接。

`proxies` 和 `hosts` 并列，是代理库：每个有 `id`、`name`、`kind`、`addr`、`port`、`user` 和 `note`。代理库的密码存在凭据库里，键为 `proxy/<id>/password`，随其他密码一起同步。不支持代理库的旧版本会原样保留这个键，并用各主机的副本连接；`https` 和 `socks4` 需要支持它们的版本。

没有 `proxy` 就是直接连接。代理密码也不写进文件，和主机密码一样存在凭据存储里（见[密码存在哪里](#密码存在哪里)）。

### 文件夹、已删除的主机和其他字段

- `auth` 是主机的登录方式：`password`（密码）、`key`（私钥，私钥文件在 `keyPath`）或 `agent`：用 [settings.json](#settingsjson) 里 `sshAgent` 地址上的 SSH Agent 里的私钥登录，不保存密码或私钥密码。不支持 SSH Agent 的旧版本把 `agent` 当作 `password`：同步到旧版本的主机在那里会要求输入密码，在那里保存后就变成密码主机。
- `folder` 是主机所在文件夹的 ID，空表示顶层。文件夹用 `parent` 嵌套。
- 有 `deletedAt`（删除时间）的主机是已删除的，只在连接管理器勾选“显示已删除”时列出。
- `createdAt` 是添加时间，快速连接按它排没连接过的主机。以前的版本保存的主机没有这个字段。
- `lastConnectedAt` 是上次连接的时间，供快速连接的“最近连接”列表使用。

空值的字段不写出来。没有某个字段时：

| 字段 | 没有时 | 有时 |
|---|---|---|
| `noMonitor` | 开启服务器监控。 | `true`：不监控，也不开额外的 exec 通道。 |
| `monitorIfaces` | 网速曲线显示流量最大的网卡。 | 网卡名列表，比如 `["eth0", "wg0"]`：曲线显示它们的合计。服务器上没有的名字跳过，一个都不剩时显示流量最大的网卡。 |
| `dockerNotes` | 无容器备注。 | 此主机上容器名称与备注的对应关系，随主机同步。 |
| `dockerPinned` | 无置顶容器。 | 此主机上按置顶顺序排列的容器名称列表，随主机同步。 |
| `dockerGroups` | 没有容器启动分组。 | 随主机同步的分组列表，包含 `name`、`interval`（秒）与 `order`（容器名），例如 `[{"name":"web","interval":30,"order":["db","proxy"]}]`。 |
| `termType` | `xterm-256color` | 发给服务器的 `TERM`。 |
| `backspace` | 跟随全局设置（`termBackspace`）。 | `del`：退格键发送 `^?`；`ctrl-h`：发送 `^H`。 |
| `delete` | 跟随全局设置（`termDelete`）。 | `vt220`：删除键发送 `ESC [3~`；`del`：`^?`；`ctrl-h`：`^H`。 |
| `encoding` | 跟随全局设置（`termEncoding`）。 | `utf-8`、`gbk`、`gb18030`、`big5`、`shift_jis`、`euc-jp`、`euc-kr`、`iso-8859-1` 或 `windows-1252`；不认识的值按 UTF-8。 |
| `noRememberPassword` | 记住密码。 | `true`：关掉了“记住密码”。 |
| `forwardAgent` | 关闭 SSH 代理转发。 | `true`：打开交互式 shell 时请求转发。 |
| `x11Forward` | 关闭 X11 转发。 | `untrusted`（非信任）或 `trusted`（信任）：打开交互式 shell 时请求对应模式。 |
| `entryMode` | 打开会话时进入终端。 | `desktop`：进入桌面；`last`：进入会话上次停留的模式（`desktop.hosts[id].lastMode`）。 |

### 安全

- 不认识的字段（新版本写的）原样保留，保存时不会丢。
- 写入时先写临时文件再改名，不会留下写了一半的文件。
- 如果 `hosts.json` 读不出来（比如被手改坏了），程序先把它原样复制成同目录下的 `hosts.json.broken-<年月日-时分秒>`，再按空列表启动。所以下次保存不会把原来的内容弄丢。

## settings.json

每个选项改了立刻保存在这里。只写和默认值不同的键，所以没有某个键就一定是默认值。

| 键 | 含义 | 默认值（没有这个键时） |
|---|---|---|
| `language` | 界面语言：`en` 或 `zh-Hans`。 | 跟随系统。 |
| `appearance` | `light` 或 `dark` 固定应用的外观；`system` 跟随系统。 | 跟随系统（不认识的值也一样）。 |
| `noAutoSelectTab` | `true` 时新会话在后台打开。 | 选中新会话。 |
| `minimizeToTray` | `true` 时关闭主窗口会把它隐藏到托盘。 | 关闭就退出。 |
| `noConfirmClose` | `true` 时有会话打开也不问，直接关闭、退出。 | 先问。 |
| `keepAliveSeconds` | 每个连接发送 SSH 保活消息的间隔秒数，1 到 3600（更大按 3600）；`-1`（任何负数）关闭保活，选项里显示为 0。对新建的连接生效。 | 30（`0` 也是） |
| `tunnelManager.noAutostart` | 设为 `true` 时，本设备启动应用不自动启动后台隧道，仍可手动启动。不参与同步。 | `false` |
| `sshAgent` | `"auth": "agent"` 的主机用的 SSH Agent：Unix socket 的路径（`~` 表示主目录），比如 `~/.bitwarden-ssh-agent.sock`，Windows 上也可以是命名管道 `\\.\pipe\<名字>`。这台电脑自己的，不同步。对新建的连接生效。 | `SSH_AUTH_SOCK`；Windows 上是 `\\.\pipe\openssh-ssh-agent`。 |
| `x11Display` | X11 转发使用的本地显示地址，例如 `localhost:1`。仅保存在本机，不同步。 | `$DISPLAY`；Windows 未设置时为 `localhost:0`。 |
| `downloadDir` | 下载存到的文件夹。 | 系统的下载文件夹。 |
| `askDownloadDir` | `true` 时每次下载都问保存位置。 | 用 `downloadDir`。 |
| `archiveTransfers` | `true` 时普通上传和下载（包括单个文件）用 tar 和 gzip 压缩打包传输（“打包传输”），只在允许执行命令的连接上生效；单独一个符号链接仍走 SFTP。 | 走 SFTP。 |
| `copyOnSelect` | `true` 时把鼠标选中的文字复制到剪贴板。 | 关。 |
| `rightClick` | `paste`、`copy`、`copy-or-paste` 或 `ignore`。 | 右键菜单（不认识的值也是）。 |
| `noLinkClick` | `true` 时 Ctrl+单击（Cmd+单击）不打开链接。 | 打开链接。 |
| `wheelLines` | 鼠标滚轮每格滚动行数，1 到 20（超过 20 按 20）。 | 3 |
| `shortcuts` | 只存改过的快捷键，比如 `{"find": "Ctrl+Alt+F", "closeTab": "none"}`。 | 各平台的默认键。 |
| `termEncoding` | 选“默认”的主机用的服务器字符编码：`gbk`、`gb18030`、`big5`、`shift_jis`、`euc-jp`、`euc-kr`、`iso-8859-1` 或 `windows-1252`。 | `utf-8`，不转码（不认识的值也是）。 |
| `termBackspace` | `ctrl-h`：选“默认”的主机退格键发送 `^H`。 | `^?` |
| `termDelete` | `del` 或 `ctrl-h`：选“默认”的主机删除键发送什么。 | `ESC [3~` |
| `localShell` | 本地终端运行的程序和参数，一行命令，像 shell 那样分成多个参数（可以用引号），比如 `pwsh -NoLogo` 或 `/opt/homebrew/bin/fish -l`。这台电脑自己的，不同步。 | 登录 shell；Windows 上是 PowerShell。 |
| `optionAsAlt` | `true` 时在 macOS 上把 Option 用作 Alt（Meta）键。 | 关。 |
| `termFontFamily` | 终端字体，逗号隔开的列表。 | JetBrains Mono, Cascadia Mono, Consolas, Menlo, DejaVu Sans Mono, monospace |
| `termFontSize` | 字号，6 到 48。 | 13.5 |
| `codeEditorFontSize` | 代码编辑器字号，9 到 36 DIP，仅保存在本机。 | 13 |
| `termLineHeight` | 行高，字体本身行高的倍数，0.8 到 2。 | 1 |
| `termFontWeight` | 粗细：300、400、500、600 或 700。 | 400 |
| `termNoLigatures` | `true` 时关掉连字。 | 开启连字。 |
| `termTheme` | Ghostty 配色的名称。 | Tomorrow Night |
| `termBackground` | 背景图片副本的文件名。 | 没有图片。 |
| `termBackgroundFit` | `contain` 或 `tile`。 | 铺满。 |
| `termBackgroundOpacity` | 图片的不透明度（百分比），5 到 100。 | 30 |
| `keepManagerOpen` | `true` 时连接后不关闭连接管理器。 | 关闭。 |
| `fileIconTheme` | `minimal`、`bundled:seti` 或 `<发布者>.<名称>/<主题 ID>`。 | Material Icon Theme |
| `noFollowTerminalDir` | `true` 时 shell 的目录变了，文件面板也留在原处。 | 跟随。 |
| `noAgentIcons` | `true` 时会话标签上不显示其中运行的编程智能体的图标，也不再为此读取 shell 前台的程序。 | 显示。 |
| `noCommandBar` | `true` 时不显示终端下方的命令输入框，它的功能也都不用。 | 显示。 |
| `noCommandBarPaths` | `true` 时关掉命令输入框的路径选择。 | 开。 |
| `noCommandBarHistory` | `true` 时关掉历史列表，也不再保存发送的命令。 | 开。 |
| `noCommandBarCommands` | `true` 时关掉命令补全。 | 开。 |
| `noServerHistory` | `true` 时历史列表里不加服务器的 `~/.bash_history` 和 `~/.zsh_history`。 | 读取。 |
| `geoLocations` | `on` 用下载的 ip2region 数据显示 IP 归属地；`off` 不显示（“不再询问”也是它）。 | 还没问过：网络页会询问。 |
| `geoLocationsV6` | IPv6 数据的同样设置。 | 第一次出现 IPv6 对端时询问。 |
| `geoOnline` | `true` 在线查询（ip-api.com）数据中没有城市或运营商的地址。 | 关闭。 |
| `dockerHubSearch` | 允许本机向 Docker Hub 发送公开仓库搜索词和标签筛选词。 | 关闭。 |
| `rdpUseOpenH264` | 允许 macOS 和 Linux 的内置远程桌面客户端使用本机缓存的、经过校验的 Cisco OpenH264 解码器。这个选项只保存在本机，不触发后台下载。 | 关闭。 |
| `sidebarWidth`、`treeWidth` | 左边栏和文件面板目录树的宽度，最后一次拖动的结果。 | 程序的默认值。 |
| `monitorPercent`、`terminalPercent` | 服务器监控占左边栏的比例、终端占主区域的比例，单位是百分比。 | 程序的默认值。 |
| `monitorHidden` | 在服务器监控的右键菜单里隐藏的部分，对所有主机都一样：`uptime`、`cpu`、`processes`、`network`、`latency`、`disks` 中的任意几个，比如 `["processes", "disks"]`。以后版本新增的部分在隐藏之前都显示。 | 全部显示。 |
| `dockerCtrHidden` | 此设备上的 Docker 容器列表手动隐藏的列。可选 `id`、`image`、`status`、`ports`、`ip`、`cpu`、`mem`、`created` 和 `notes`。 | 显示放得下的所有列。 |
| `tunnelLayout` | 此设备上隧道页的样式：`table`（列表）或 `detail`（左侧列表、右侧详情）。 | 卡片。 |
| `procListPercent`、`procFieldsPercent` | “进程”页里进程列表（在详情上方）所占的比例，和详情里字段（在环境变量旁边）所占的比例，单位是百分比。 | 程序的默认值。 |
| `netListPercent` | “网络”页里表格（在连接和路由追踪标签上方）所占的比例，单位是百分比。 | 程序的默认值。 |
| `bottomPanelHidden` | `true` 把终端下方的底部面板收起，只留一行标签；面板在右边时隐藏右边那一栏。 | 展开。 |
| `sidebarHidden` | `true` 收起整个左侧栏（服务器监控和会话列表）。 | 显示。 |
| `bottomPanelSide` | `right` 把底部面板放到终端右边的一栏。 | `""`，在终端下方。 |
| `rightPanelWidth` | 终端右边那一栏的宽度，单位 DIP，最后一次拖动的结果。 | 程序的默认值（460）。 |
| `monitorSide` | `right` 把服务器监控放到终端右边那一栏的上部，会话列表占满左边一栏。 | `""`，在左上。 |
| `rightMonitorPercent` | 监控和底部面板都在右边时，监控占右边一栏高度的比例，单位是百分比。 | 程序的默认值（45）。 |
| `commandEditorShown` | `true` 在命令页里显示命令编辑器。 | 隐藏。 |
| `commandEditorWidth` | 命令编辑器在命令按钮旁边时的宽度，单位 DIP，最后一次拖动的结果。 | 程序的默认值（460）。 |
| `commandEditorPercent` | 命令页太窄、命令编辑器放在按钮下面时，命令按钮占命令页高度的比例，单位是百分比。 | 程序的默认值（40）。 |
| `commandEditorNoEnter` | `true` 关掉命令编辑器的“每行发送后按回车”：发送的最后一行不带回车。 | 每一行都执行。 |
| `commandEditorClear` | `true` 打开命令编辑器的“发送后清空”。 | 关闭。 |
| `leftPanelPage` | `connections` 在左下面板显示“连接”页。 | 会话标签。 |
| `connectionTreeExpanded` | “连接”页里展开的文件夹的 ID，如 `["f1730000000000000000"]`；`[]` 表示全部收起。按 ID 记，文件夹改名或移动后仍保持展开。 | 全部展开。 |
| `managerTreeExpanded` | 连接管理器上次离开时展开的文件夹的 ID，格式同 `connectionTreeExpanded`。 | 全部折叠。 |
| `sync` | “同步”页的设置（见[同步](#同步)）。 | 不同步。 |

每个选项的详细说明在 [features.md](features.md)：见[常规](features.md#常规)、[传输](features.md#传输)、[终端](features.md#terminal-defaults)、[终端 › 鼠标](features.md#终端--鼠标)、[终端 › 快捷键](features.md#终端--快捷键)、[终端 › 命令输入框](features.md#终端--命令输入框)、[网络监控](features.md#网络监控)、[外观](features.md#外观字体配色背景图片)、[文件图标主题](features.md#文件图标主题)、[连接管理器](features.md#连接管理器)、[“连接”页](features.md#连接页)、[命令编辑器](features.md#命令编辑器)和[布局和分隔条](features.md#布局和分隔条)。

### 终端数据流设置

- `terminalHighlight`：可选设置对象，会同步，含 `disabled`、`useCustom` 和 `rules`。未开启 `useCustom` 时用内置规则。每条自定义规则含 `pattern`、`regex`、`caseSensitive`、`color`、`bold`、`underline` 以及可选的 `host` 主机 ID；`host` 为空时应用于所有主机。
- `terminalRecording`：本机可选设置对象，含 `automatic`、`text`、`folder` 和 `limitMiB`。自动录制和纯文本日志默认关闭。默认保存在配置目录下的 `recordings/`，单个文件默认 64 MiB 轮转，可设为 1–512 MiB。
- `.cast` 和可选的 `.txt` 文件保存在对应主机的子目录中。文件名以本地日期和时间开头（`yyyy-mm-dd_HH-MM-SS`），后续分段加序号，不覆盖已有文件。保存终端数据流设置前会将现有设置备份为 `settings.json.bak-<yyyymmddHHMMSS>`。

### 应用锁设置

- `lockEnabled`：启动时要求输入应用锁密码；缺省为关闭。
- `lockIdleMinutes`：`1`、`5`、`15`、`30` 或 `60`；缺省或 `0` 表示不按空闲时间锁定。
- `lockOnMinimize`：最小化或隐藏到托盘时锁定；缺省为关闭。

这些设置留在本机。更改前会把已有的 `settings.json` 备份为 `settings.json.bak-<年月日时分秒>`。

### 告警规则

- `alertRules`：可选对象，以 SSH 主机 ID 为键。空键 `""` 保存所有 SSH 主机的默认规则。按主机设置的对象整体覆盖默认规则；`{}` 会关闭该主机的全部告警。规则中的 `unreachable`、`services` 为开关；`cpu`、`memory`、`disk` 为百分比阈值，`0` 表示关闭；`cpuMinutes` 为 1–60 分钟（默认 1 分钟）；`loadPerCore` 是在线 CPU 核心数的倍数，`0` 表示关闭。该设置会同步；告警历史不会写入磁盘。

### 网站与证书文件

“网站”模块可预览受支持的 Nginx 配置，读取 Nginx 配置所引用的公开证书及 `/etc/letsencrypt/live/*/fullchain.pem`。客户端不下载私钥，也不在本机缓存配置。

要核验签名启动见证，请在本机配置目录准备 `nginx-startup-trust.tsv`。首行为 `FINALLYSHELL_NGINX_STARTUP_TRUST_V1`；随后每行三个字段，用制表符分隔：SSH 目标端点 `host:port`（IPv6 用方括号）、目标主机密钥的 `SHA256:` 指纹，以及通过独立信任渠道取得的 32 字节 Ed25519 签发公钥（标准带填充的 Base64）。每个端点只允许一行。此文件不参与主机导出或同步。删除对应行后，不再接受该绑定的新导入；接受更换后的 SSH 主机密钥不会自动更新此文件。切勿在此文件写入签发私钥。

Docker 建站向导使用网站服务器自身的配置，按上游端口把网站与容器关联。SSL 证书应用部署的证书保存在远程主机的 `/etc/ssl/finallyshell/<domain>/fullchain.pem` 和 `privkey.pem`。部署根目录、域名目录和 `backup-*` 目录均归 root 所有，权限为 `0700`。两个 PEM 文件及其备份的权限均为 `0600`。重新部署时，上一份证书备份保存在同一域名目录下。

### 桌面模式

`desktop` 会同步，但复制到本机配置目录里的 `wallpaper` 壁纸图片留在本机。`wallpaper` 为空时用默认壁纸，`builtin:<id>` 表示内置壁纸，
`color:#rrggbb` 表示纯色，也可以是复制到配置目录中的 `desktop-wallpaper-*` 图片的
文件名。`singleClick`、`stackWindows`、`coverDock`、`hideServerInfo`（收起桌面右侧的服务器信息）、`iconSize`（`small`、空值对应中等，
或 `large`）和 `pinned` 控制桌面行为。省略 `pinned` 使用默认应用，空数组不保留可选固定项。

`desktop.hosts` 按主机 ID 存储，`*` 是共享布局：所有没有单独布局的主机都用它。它和
主机的条目结构相同，所以旧版本也会保留它。主机有 `iconsConfigured`、`icons` 或
`folders` 时即有单独布局。`iconsConfigured` 标记图标列表已自定义，包括有意清空的列表；
都没有时，默认布局把应用分进预置文件夹 `preset-system`、`preset-network`、`preset-apps`
和 `preset-transfer`。`icons` 存储应用、文件夹和路径快捷方式及其网格位置（`folder:<id>`、
`path:<绝对路径>`，以及图标所在的文件夹）；`folders` 存储图标文件夹的 ID 和名称。开启
`autoArrange` 后，图标连续排列，不使用保存的格子。不写入窗口的位置或大小。`lastMode`
为 `desktop` 表示该主机的会话上次停在桌面，供 `entryMode` 为 `last` 时使用。桌面上的
文件不写入设置：它们就是服务器的 `~/Desktop`。
`browser` 是该主机的服务器浏览器：下载的内核写作 `kernel:chrome`、`kernel:firefox` 或
`kernel:camoufox`，本机安装的浏览器写可执行文件的绝对路径，省略时用找到的第一个。它只保存在
本机：同步既不上传也不覆盖它。

`shortcuts` 中的桌面快捷键为 `openDesktop`、`desktopClose`、`desktopMinimize`、
`desktopMaximize`、`desktopSnapLeft`、`desktopSnapRight`、`desktopCycle`、`desktopShow`
和 `desktopLauncher`。

### 桌面设置：服务器 DNS 文件

DNS 页不新增本地设置键。服务器上的普通 `/etc/resolv.conf` 会备份为
`/etc/resolv.conf.finallyshell.bak`。对于 systemd-resolved，设置页写入
`/etc/systemd/resolved.conf.d/finallyshell.conf`，并用同目录的 `.bak` 或
`.bak.absent` 文件记录原始状态。对于 NetworkManager，
`/etc/NetworkManager/finallyshell-dns-<profile-uuid>.bak` 保存被修改的六项
DNS 属性。恢复后仍保留首次备份。这些文件不会复制到本机，也不会同步。

### AI 助手设置

`magpie` 预设将 `endpoint` 填为 `http://127.0.0.1:3425/v1`。应用按保存的 `endpoint` 请求（也可以是远程 HTTPS 地址），并按该地址读取密钥。

`aiCli` 让助手用本机安装的命令行工具代替 `ai` 的 API。它只保存在本机：每台设备自己选择 API 还是命令行工具，同步不会改变这个选择。`agent` 是工具（`claude`、`codex`、`agy`、`opencode`、`gemini`、`qwen`，或 `custom` 表示使用 `command`，即一条支持 Agent Client Protocol 的命令），`path` 是自动找不到时的程序路径，`model` 是新对话使用的模型（省略时用工具默认模型）。`ai` 里的 `systemPrompt`、`sendContext`、`noServerProfile`、`contextTokens` 和 `denyCommands` 依然生效。每个对话的工具都在系统临时目录下一个新的空文件夹里运行，工具停止后删除该文件夹。

`ai` 保存 `providers`，每个服务商有 `id`、`name`、`preset`、`protocol`（省略为 OpenAI Chat Completions，`responses` 为 OpenAI Responses，`anthropic` 为 Anthropic Claude）、`endpoint`、`model`（默认模型）和 `models`（在 AI 设置页勾选的其他模型，最多 199 个，对话可以在其中切换）；2.0.53 及更早版本的单个 `provider`、`endpoint`、`model`、`models` 读取时会变成服务商 `default`。`aiCurrent` 只保存在本机：默认使用的服务商，`cli` 表示 `aiCli` 的命令行工具、`systemPrompt`、`sendContext`、`noServerProfile`（为 true 时不随提问发送服务器概况）、`contextTokens`（上下文预算，单位 token，缺省为 200000）和 `denyCommands`（需要手动确认的命令，正则表达式）。这些偏好可以同步；每个接口的 API 密钥（可选）保存在系统凭据库中。`shortcuts.generateAI` 可覆盖默认的 Ctrl+Shift+I（macOS 为 Cmd+I），也可设为 `none` 禁用。`chats.json` 在本机保留最近 24 个对话，每个最多 160 条消息（问题、回复和命令）；超出预算被压缩过的对话还保存 `summary`，被摘要代替的消息标记为 `compacted`；每个对话还保存它发送的服务器概况 `profile`。

### Docker 总览与显卡探测

总览数据保留在当前 SSH 会话内，不新增主机或应用设置项。显卡探测会检查 `/etc/cdi/nvidia.yaml`。在终端提交工具包配置指南中的命令后，软件源会添加到 `/etc/apt/sources.list.d/` 或 `/etc/yum.repos.d/`，`nvidia-ctk` 会更新系统级 Docker 安装的 `/etc/docker/daemon.json`。

### Caddy 文件

Caddy 页不添加主机或应用设置。它使用远程服务器上检测到的配置、环境变量文件和数据目录。常见路径有 `/etc/caddy/Caddyfile`、用于托管布局的 `sites/` 目录、`/etc/caddy/.backups/` 下的备份，以及 `/var/lib/caddy/.local/share/caddy` 下的服务数据。Docker 或自定义服务的路径可能不同。导出的本地根证书不包含私钥。

## db.json

此文件可以不存在，按 SSH 主机 ID 保存数据库页的连接配置列表。每条配置包含
`id`、`name`、`engine`（`mysql`、`postgres` 或 `redis`）、`host`、`port`、
`user`、`database`（或 Redis 库编号）、`tls`（`disable`、`require` 或
`verify-full`）、`remember` 和 `readOnly`。未填写的布尔值默认为关闭。
该文件不参与同步，不修改 `hosts.json` 或 `settings.json`，读取失败时不会覆盖。
更新前将原文件备份为 `db.json.bak-<YYYYMMDDHHMMSS>`（协调世界时）。
记住的密码以 `database/<SSH 主机 ID>/<配置 ID>/password` 为键存入系统凭据库。

## 同步

选项里的“同步”页（见[同步](features.md#同步)）是 `settings.json` 的 `sync` 对象，从没设置过同步时没有这个键：

| 键 | 含义 | 默认值（没有这个键时） |
|---|---|---|
| `provider` | `gist`、`webdav` 或 `s3`。 | 不同步。 |
| `gistId` | 存放文件的 gist，第一次同步时找到或创建。 | 自动查找或创建。 |
| `webdavUrl`、`webdavUser` | WebDAV 文件夹和用户。 | 无。 |
| `s3Endpoint`、`s3Region`、`s3Bucket`、`s3Key`、`s3AccessKeyId` | S3 兼容的存储桶、文件在其中的键和访问密钥 ID。 | 区域 `us-east-1`，键 `finallyshell-sync.json`。 |
| `passwords` | `true` 时包括已保存的密码。 | 不包括。 |
| `auto` | `true` 时自动同步。 | 关闭。 |
| `interval` | 自动同步的间隔分钟数：5、15、30 或 60。 | 15 |
| `historyAllDays`、`historyDailyDays`、`historyWeeklyWeeks`、`historyMax` | WebDAV 和 S3 的版本保留时间与目标上限。 | 7 天、30 天、26 周、200 份。 |
| `localBackupCount`、`localBackupDays` | 本机备份的数量和保存天数上限。 | 50 份、90 天。 |

`settings.json` 的每个键要么同步，要么留在各自的电脑上，两个列表是 `internal/config/sync.go` 里的 `syncedSettings` 和 `localSettings`。留在本机的有：`sidebarWidth`、`monitorPercent`、`terminalPercent`、`treeWidth`、`procListPercent`、`procFieldsPercent`、`netListPercent`、`monitorHidden`、`dockerCtrHidden`、`tunnelLayout`、`bottomPanelHidden`、`sidebarHidden`、`bottomPanelSide`、`rightPanelWidth`、`monitorSide`、`rightMonitorPercent`、`commandEditorShown`、`commandEditorWidth`、`commandEditorPercent`、`commandEditorNoEnter`、`commandEditorClear`、`termBackground`、`localShell`、`sshAgent`、`x11Display`、`downloadDir`、`askDownloadDir`、`terminalRecording`、`tunnelManager`、`lockEnabled`、`lockIdleMinutes`、`lockOnMinimize`、`sync`、`account`、`geoLocations`、`geoLocationsV6`、`geoOnline`、`dockerHubSearch`、`leftPanelPage`、`connectionTreeExpanded` 和 `managerTreeExpanded`（左侧面板显示哪一页、展开了哪些文件夹，是这台电脑上窗口留下的样子，和窗格大小一样），以及从 VSIX 安装或在编辑器扩展里找到的 `fileIconTheme`。

同步和备份数据与 `hosts.json` 放在一起：

- `sync-state.json`：上次同步到哪里（`remote`）、什么时候（`at`）、读到的文件是哪台电脑写的（`device`），以及那次同步后的文件（`base`），仍用同步密码加密：下次同步拿它和两边比较；以及那次同步是否包括了本机已保存的密码（`secrets`）：没包括时，下次同步不拿基准里的密码做比较，所以后来再勾上“包括已保存的密码”会收到密码，而不是把它们删掉。`keyFiles` 是那次同步时本机有的私钥文件（按文件名和内容哈希）：下次同步时，本机不再有的算作在本机删除；本机仍有、但同步里已经没有的，算作在别处删除，而不是本机新增。删掉这个文件，下次同步会像第一次同步一样保留两边都有的内容。`restorePaused` 在恢复未完成时阻止自动同步。
- `hosts.before-sync.json`：上次改动了 `hosts.json` 的同步之前的 `hosts.json`。
- `backups/`：按时间存放 `hosts.json`、`settings.json`，以及存在时的 `quickcommands.json` 和 `commandeditor.txt`。`backup.json` 记录版本信息；`pinned` 标记阻止自动清理。本机备份是明文文件，不导出系统凭据存储。
- `sync-log.json`：最近 100 条同步记录，不包含密码或项目名称。
- `backup-deleted.json`：已知永久删除的连接 ID，合并备份时不会把这些连接加回来。

服务上的文件 `finallyshell-sync.json` 是 JSON：`{"app": "finallyshell", "format": 1, "kdf": "argon2id", "salt": ..., "t": 3, "m": 65536, "p": 4, "cipher": "aes-256-gcm", "nonce": ..., "data": ...}`，二进制字段是 base64。新版写入可选的明文 `snapshot` 元数据，旧版仍可打开主文件。`data` 解密后是 `{"schema": 1, "device": ..., "updatedAt": ..., "folders": [...], "hosts": [...], "quickCommands": {...}, "settings": {...}, "secrets": {...}}`：folders 和 hosts 就是 `hosts.json` 里的，settings 是 `settings.json` 里同步的键，secrets 是已保存的密码，按它们在凭据存储里的键存放。

WebDAV 将版本放在主文件旁的 `finallyshell-sync-history/` 中，S3 使用同名键前缀，并给自定义的主文件键分配独立子前缀。版本名为 `<UTC 时间>-<设备>-<sha8>.json`，固定标记在其后加 `.pin`。Gist 使用主文件的原生修订历史。

## 账户

已登录的账户（见[账户](features.md#账户)）和它自己的同步保存在 `settings.json` 的 `account` 对象里，从未登录过时没有这个键。它只留在本机，不同步。

| 键 | 含义 | 默认值（缺省时） |
|---|---|---|
| `provider` | 登录用的服务：`github`。 | 未登录。 |
| `userId`、`login`、`name`、`email`、`url` | GitHub 的用户 ID、用户名、显示名、主邮箱和用户主页，每 6 小时重新读取一次。 | 无。 |
| `emails` | 账户所有已验证的邮箱，每行一个。当前同步密码打不开 Gist 时，会逐个尝试它们。 | 无。 |
| `customPassword` | 同步密码是用户自己设置的（而不是邮箱）时为 `true`。 | 使用邮箱。 |
| `customSync` | 为 `true` 时使用 `passwords`、`auto`、`interval`；否则使用默认同步设置：自动同步、每 15 分钟、包含已保存的密码。 | 默认设置。 |
| `expired` | GitHub 不再接受这次登录时为 `true`。 | 登录有效。 |
| `gistId` | 账户的 Gist，由首次同步找到或创建。 | 查找或新建。 |
| `passwords`、`auto`、`interval` | 与“同步”页的同名键相同，`customSync` 为 `true` 时生效。 | 默认设置的值。 |

- `account-sync-state.json`：账户的 `sync-state.json`，字段相同。它的 `remote` 带有账户标识（`account github:<用户 ID> <Gist ID>`），所以换了账户后不会拿它当合并基准。
- `account-log.json`：最近 200 条账户记录，字段有：`at`、`provider`、`login`、`device`、`action`（`sign-in`、`sign-out`、`refresh`、`expired`、`sync`、`replace`、`password`、`choice`）、`reason`（`auto`、`manual`、`restore`；修改密码时为 `auto` 或 `email-changed`；选择同步方式时为 `merge`、`remote` 或 `local`）、`result`（`ok`、`failed`、`paused`、`history-warning`）、`error`、`steps`（`refresh`、`read`、`create`、`merge`、`upload`、`backup`、`apply`、`uptodate`、`reseal`、`autopassword`）、`local` 和 `server`（新增、删除、修改的数量）、`repeat` 和 `since`（第一次之后又有多少次没有改动的自动同步，以及第一次的时间）以及 `conflicts`。不包含密码，也不包含项目名称。

账户的 Gist 里存放 `finallyshell-account.json`，格式与 `finallyshell-sync.json` 相同（见[同步](#同步)），用账户的同步密码加密，历史版本就是这个 Gist 的修订记录。它的明文 `snapshot` 头里有 `keyHint`，表示用的是哪种密码（`email` 或 `custom`），从不记录密码本身。应用通过 client ID 为 `account.GitHubClientID`（`internal/account/github.go`）的 OAuth 应用登录，使用设备授权流程，不需要 client secret，申请 `gist` 和 `user:email` 两项权限。

## 命令历史

[命令输入框](features.md#命令输入框)把从它发送的命令存在 `history/<主机 ID>.txt`，每台主机一个文件，文件名是主机在 `hosts.json` 里的 `id`：UTF-8 纯文本，一行一条命令，最旧的在前，每条只留一次（再次发送的移到最后）。条数不限；文件超过 10 MB 时删掉最旧的。空命令和含有控制字符（制表符除外，比如第二行、转义序列）的命令不保存，文件里有也不读取。彻底删除主机时一起删除它的文件（删到“显示已删除”时不删），“选项 › 终端 › 命令输入框 › 清空所有主机的历史…”删除整个文件夹。程序关闭时可以编辑或删除这些文件；每次运行中，历史列表第一次用到时才读取。[本地终端](features.md#本地终端)共用一份历史 `history/local.txt`，不会和任何主机的 ID 重名。

同步暂时不包括历史；文件格式保持简单，以便以后同步。

## quickcommands.json

[命令页](features.md#命令页)的快捷命令，所有主机共用：

```json
{
  "version": 1,
  "groups": [{"id": "g1", "name": "常用"}],
  "commands": [
    {"id": "c1", "group": "g1", "name": "更新系统", "text": "apt update\napt -y upgrade", "enter": true},
    {"id": "c2", "name": "", "text": "tail -f /var/log/syslog", "enter": false}
  ]
}
```

- `groups` 和 `commands` 的顺序就是页面上显示的顺序。命令的 `group` 是某个分组的 `id`；没有它，或者分组已经不在了的命令，不属于任何分组，只显示在“全部”下。
- `name` 是按钮上的文字，为空时显示 `text` 的第一行。`text` 是命令，各行用 `\n` 分隔；末尾的空行不发送。
- `enter` 表示每行后面发送回车；为 `false` 时最后一行后面不发送。没有这个键的命令视为开启。
- 程序不认识的键在保存时原样保留，更高的 `version` 也一样。

文件在每次修改时写入，先写临时文件再改名替换。如果文件解析失败，程序会先把它原样复制为 `quickcommands.json.broken-<YYYYMMDD-HHMMSS>`，页面显示为空，并提示副本的名称，下次修改时才替换原文件。如果文件根本读不了（或复制失败），页面会说明，并且在程序重新启动前不会写入它。

## commandeditor.txt

命令页里[命令编辑器](features.md#命令编辑器)的文本，原样保存，UTF-8 编码，换行是 `\n`：所有会话共用，不参与同步。停止输入一秒后、以及退出应用时写入，先写临时文件再改名替换；文件不存在时编辑器为空。如果文件读不出来，编辑器里会提示，并且在程序重新启动前不会写入它。

## mihomo.json

Mihomo 节点库（见 [Mihomo 节点](features.md#mihomo-节点)），只在本机：其中有节点的凭据，所以不同步。

- `sources`：每个订阅、文件或粘贴文本，含 `id`、`name`、`kind`（`url`、`file` 或 `paste`）、`mode`（`all` 跟随整个订阅，`picked` 只跟随勾选的节点）、`autoRefresh` 和 `interval`（分钟）、`via`（`""` 直连、`system` 系统代理，或 `node` 加 `viaNode`）、`excluded`（手动删除的节点指纹），以及上次刷新的 `updatedAt`、`triedAt`、`error` 和 `usage`。
- `nodes`：每个节点，含 `id`（主机保存的就是它）、`source`、`name`、`type`、`fingerprint`、`proxy`（mihomo 代理格式的节点），订阅里已经没有时有 `gone`。
- `settings`：测速的 `testURL` 和 `testTimeout`（毫秒），以及 `localKernel`，代替下载版本使用的本机 mihomo。

订阅地址里带着令牌：存在凭据库里，键为 `mihomo/source/<id>`，你同意下载的外部节点集合存为 `mihomo/providers/<id>`，都不写进文件。

## update-check.json

更新检查的状态（见[更新](features.md#更新)）保存在配置目录的 `update-check.json`，只在这台电脑上，不同步。

| 键 | 含义 | 默认（没有这个键时） |
|---|---|---|
| `automatic` | `false` 时关掉后台检查（“自动检查更新”）。 | 开。 |
| `lastCheck` | 上次检查成功的时间。 | 从没检查过。 |

文件损坏时当作没有这个文件。

## mygo.json 里的 updates

`mygo.json` 里的 `updates` 会编译进应用：从哪里读取更新，以及更新必须用哪个密钥签名。

```json
"updates": {
  "publicKey": "fwcqse2POLiSdWytl0BHeURrztxcDObwmos+4IlTqHQ=",
  "github": "geekoutnet/finallyshell"
}
```

- `publicKey` 是给更新签名的密钥的公钥。已安装的副本只接受用对应私钥签名的更新，私钥是仓库的 secret `MYGO_UPDATER_PRIVATE_KEY`，从不放进仓库（见[给更新签名](development.md#给更新签名)）。
- `github` 是仓库，应用从它最新的发布读取更新清单。

本项目的构建没有签名，不使用 MyGo 的签名更新，这一段在这些构建里不起作用；它们怎样更新见[更新](features.md#更新)。

## 密码存在哪里

Windows 和 Linux 上，密码和私钥密码用 MyGo 的 `mygo.Secrets` 存在系统的凭据存储里，由系统为当前用户加密；macOS 上改存在配置目录的加密文件里（见表格下方）。服务名是 `finallyshell`，不是应用的 identifier：这样 `mygo dev`、`go run` 和安装版用的是同一份，和它们共用 `hosts.json` 一样。键是：

- `host/<主机 ID>/password`：密码；
- `host/<主机 ID>/passphrase`：私钥密码；
- `host/<主机 ID>/proxy-password`：这台主机的 SOCKS5 或 HTTP 代理的密码；
- `host/<主机 ID>/totp`：SSH 双因素认证密钥及其算法、位数和周期。不写入 `hosts.json` 或明文备份；只有开启 **包含密码** 才随加密同步传输。复制连接不会复制 TOTP 密钥；
- `host/<主机 ID>/privilege/<端点哈希>`：提权弹窗中保存的方式（`sudo` 或 `su`）和密码。端点哈希由 SSH 用户名、地址和端口确定，与主机 ID 一起限定适用范围。它独立于登录的 **记住密码** 设置，不参与同步或备份；删除连接后仍可在系统凭据存储中手动移除。
- `sync/password`：同步密码（见[同步](features.md#同步)）；
- `sync/<服务>/credential`：同步服务（`gist`、`webdav` 或 `s3`）的令牌、密码或私有访问密钥；
- `account/<服务>/token`：已登录账户的令牌，格式为 JSON，包括访问令牌、刷新令牌和它们各自的到期时间（见[账户](features.md#账户)）；
- `account/<服务>/<用户 ID>/sync-password`：账户的同步密码，本机登录过的每个账户各存一份；
- `certs/dns/<服务商 ID>`：SSL 证书应用里 DNS 服务商的密钥，格式为各字段组成的 JSON（见 [SSL 证书](#ssl-证书)）；
- `app/lock/verifier`：带随机盐的 Argon2id 验证数据（3 次迭代、64 MiB、4 路并行）。不保存应用锁密码本身，验证数据也不参与同步。重置能删除已登记及当前主机的提权凭据；已移除主机或旧端点的历史提权凭据可能需要在系统凭据库手动删除。

“记住密码”按主机设置，适用于登录和代理凭据。提权弹窗有独立的 **记住** 选项。

| 系统 | 存在哪里 | 怎么查看 |
|---|---|---|
| macOS | 配置目录里的 `secrets.enc`，用同目录 `secrets.key` 里的密钥以 AES-256-GCM 加密，两个文件都只有当前用户可读（0600）；里面的键相同 | 只能在应用里查看 |
| Windows | 凭据管理器里的普通凭据，目标是 `finallyshell/<键>` | 控制面板 → 凭据管理器 → Windows 凭据 |
| Linux | Secret Service（GNOME Keyring、KWallet、KeePassXC 等，通过 libsecret），属性 `service` 是 `finallyshell`，`account` 是键 | “密码和密钥”（Seahorse），或 `secret-tool lookup service finallyshell account host/<主机 ID>/password` |

macOS 上为什么不用钥匙串：应用是本地临时签名的，没有 Apple Developer ID，每个版本的签名都不一样。新版本第一次读取旧版本存的每一条时，登录钥匙串都会要求输入钥匙串密码，每次更新后每个密码都问一次。加密文件的安全程度取决于文件权限，和 `~/.ssh` 保存私钥一样：单独拿到数据文件，没有密钥也看不到内容；但以同一用户身份运行的程序可以读到这两个文件。

文件不存在或打不开时（损坏的文件会改名保留为 `secrets.enc.unreadable-<时间>`，或者密钥丢了），应用会新建一个空文件，在这之前先把两个同步的状态（`sync-state.json` 和 `account-sync-state.json`）标记为不含本机密码。这样下次同步会把云端的密码补回来，而不是把本地缺少的每条密码当成在这里删掉、再到处删除。v2.0.55 及以前的 Mac 就是这样从钥匙串迁移过来的：完全不读钥匙串，因为每读一条都会弹窗。开着 **包含密码** 时，下次同步就会把密码补回。不参与同步的需要重新输入：账户重新登录一次（账户的同步密码默认就是账户邮箱，设过自定义密码才需要再输），“同步”页的服务重新填凭据，提权凭据用到时再输。开着应用锁的，解锁时会提示无法读取验证数据：点 **重置应用锁…** 解除，再到选项里重新设置。钥匙串里的旧条目（服务名 `finallyshell`）可以在“钥匙串访问”里删掉。

密码是这样用的：

- 连接时先用这次运行里已经知道的密码，没有就读一次凭据存储，存储里也没有才弹出密码框。整条路上的密码都这样：主机的、它的代理的、每个跳板机的和跳板机的代理的。密码框里也有“记住密码”。主机自己的私钥密码在连接时读取，读不到就按没有密码的私钥连接。
- 服务器拒绝保存的密码时，会话显示“认证失败”，同时弹出密码框；私钥缺少私钥密码或私钥密码不对时，同样弹出输入私钥密码的框（带“记住私钥密码”）。跳板机拒绝它的密码、代理拒绝认证时，也弹出那一跳的密码框。输入后在同一个会话里重新连接。
- 编辑器里点“确定”立刻保存到凭据存储（这是用户明确保存的）。密码框里输入的密码先只放在内存里，登录成功后才保存，替换原来的；输错的不会保存，原来保存的也保留，直到有一个能登录的替换它。
- 凭据存储报的其他错误（比如用户拒绝访问、取消解锁）按“没有保存”处理，同一个错误只在日志里记一次。
- 关掉“记住密码”会把密码从凭据存储里删掉，只留在内存里，退出程序后需要重新输入。这个选择按主机保存（`hosts.json` 的 `noRememberPassword`），以后密码框也默认不勾。
- 系统没有凭据存储时（Linux 上没有 libsecret、没有会话 D-Bus，或者 D-Bus 上没有 Secret Service，服务器和精简桌面上常见），密码只存在内存里：编辑器和密码框里的“记住密码”变灰，下面写明原因。
- 读写凭据存储时系统可能会询问用户，比如解锁密钥环。这些调用可能要等很久，所以程序从不在 UI 线程上调用它们（见 `internal/app/secrets.go` 开头的说明），而是放在一个后台 goroutine 里按顺序执行，结果通过 `App.post` 交回 UI 线程。

## Caddy 网站和全局配置文件

网站和全局设置会读取探测到的主 Caddyfile（通常为 `/etc/caddy/Caddyfile`）及其导入文件。已有网站写回原文件。托管布局下，新建或复制网站会写入 `<网站目录>/<清理后的首个地址>.caddy`，重名时加数字后缀；选定路径意外出现文件时不会覆盖。其他布局下，新网站追加到主文件；新建片段和全局设置也写入主文件。停用的网站保留在原文件的带标记注释块中。配置事务的带时间戳备份位于主文件旁的 `.backups`，原生卸载的恢复副本位于 `/var/backups/finallyshell-caddy.*`。这两个页面没有独立的应用设置，也不会将网站明文密码写入本地配置或同步数据。

## SSL 证书

[SSL 证书](features.md#桌面模式--ssl-证书)应用的所有数据都在 `<配置目录>/certs/` 里。这个文件夹只有当前用户能打开（权限 700），里面的文件只有当前用户能读（权限 600）。这些内容不参与同步，不随主机备份，也不会上传。

| 文件 | 内容 |
|---|---|
| `certs/<ID>/meta.json` | 证书的说明：域名、验证方式（`self-signed`、`http`、`dns`、`dns-manual`）、用到的 DNS 服务商或服务器、密钥类型（`ec256` 或 `rsa2048`）、颁发者、是否来自 Let's Encrypt 测试环境、有效期，以及下载 PFX 和 JKS 时用的密码。 |
| `certs/<ID>/fullchain.pem` | 证书，后面跟着为它担保的中间证书。 |
| `certs/<ID>/privkey.pem` | 私钥，PKCS#8 PEM 格式。 |
| `certs/accounts/<CA>.json` | 在某个 CA 的 ACME 账户，每个 CA 一个（Let's Encrypt 和它的测试环境）：账户私钥和注册信息。不填邮箱。 |

证书的 ID 是它的第一个域名，`*.` 写成 `wildcard.`，自签名证书再加上 `-self-signed`，例如 `example.com`、`wildcard.example.com`、`lan.example-self-signed`。续期会替换文件夹里的文件，密码不变；删除证书会删掉整个文件夹。把文件夹复制到另一台电脑的 `certs/` 下就能带走证书；删掉 `certs/accounts/` 后，下次签发会新建账户。

DNS 服务商的密钥存在系统凭据库，键是 `certs/dns/<服务商 ID>`（`cloudflare`、`alidns`、`tencentcloud`、`huaweicloud`），内容是该服务商各字段组成的 JSON：Cloudflare 是 `token`，其他服务商是 `id` 和 `secret`，华为云还有 `region`。

通过 HTTP 验证签发时，不改任何配置文件，服务器上也不留东西：验证文件放在 `<网站目录>/.well-known/acme-challenge/`，用完连同应用新建的文件夹一起删除；应用自己的临时服务，以及 80 端口透明分流用的小程序，使用 `/tmp/finallyshell-acme.<随机>/`，停止时删除；透明分流的 iptables 或 nftables 规则、Caddy 的临时路由用完都会删除，临时放行的防火墙端口也会关闭。

## SSH 密钥存在哪里

密钥管理器将生成或导入的 OpenSSH 密钥对写入当前用户的 `~/.ssh`，不存入应用配置目录，也不同步。`hosts.json` 只记录路径。私钥和备份在 Unix 上的权限为 `0600`；在 Windows 上通过 ACL 仅授予当前用户访问权限。备份以 `.bak-<年月日时分秒>` 结尾，可能仍是有效私钥，请妥善保护。选择记住的私钥口令只存进系统凭据库，不与密钥文件放在一起。

## Docker 设置

Docker 设置页把守护进程配置写入 SSH 服务器的 `/etc/docker/daemon.json`。现有文件备份为 `/etc/docker/daemon.json.bak-<yyyymmddHHMMSS>`（世界协调时）。常用设置可修改 `registry-mirrors`、`insecure-registries`、`log-driver`、`log-opts`、`data-root`、`ipv6`、`fixed-cidr-v6`、`live-restore`、`iptables`、`default-address-pools`、`exec-opts` 和 `proxies`，并保留其他配置键。

通过官方发布版升级 Compose 时，应用将校验后的二进制文件安装到 `/usr/local/lib/docker/cli-plugins/docker-compose`。Trivy 把漏洞数据库保存在远端 Docker 存储卷 `finallyshell-trivy-cache`。镜像站检测和安全检查的结果保存在应用内存中。

## Docker 应用商店

远程项目的 `.finallyshell-app.json` 记录应用标识、来源标识、项目名称、版本、创建时间、非敏感参数及专用 SQL 数据库依赖。密码保存在项目的 `.env` 中。这两个文件的权限均为 `0600`。默认项目目录为 `/opt/compose/<name>/`。应用商店也会在本机登记项目，供编排分区发现。缺少来源的旧清单仍可发现。匹配目录模板时，来源和应用标识必须同时一致。移除本地目录会保留远程项目文件、数据库和备份。

通用目录的应用使用服务器的 `finallyshell-apps` 网络。备份写入 `/opt/compose-backups/<name>/`。目录归档包含远程 `.env`，请按敏感文件保管。恢复目录归档要求服务器提供 Python 3 和 `flock`，项目父目录由 root 或执行恢复的账户控制。项目旁需要足够空间保存压缩归档的私有副本及解包后的文件。恢复只接受普通文件和目录，丢弃归档中的属主、属组和特殊权限位。使用自定义用户或组的项目可能需要手动调整数据目录的归属或权限。恢复后，旧项目目录保留在当前目录旁，后缀为 `.restore-<id>`。请保留该目录，直到确认应用正常运行并能访问数据。

在线目录配置和最近一次成功的元数据缓存保存在本机 `<配置目录>/appstore-online/`。HTTPS 目录下应有 `apps.json`，可选 `apptags.json` 和 `templates/<appname>.zip`。地址不能包含凭据、查询参数或片段。修改地址会改变来源标识，仅修改显示名称不会。安装时才下载所选模板 ZIP，不写入目录缓存。

从本地文件夹或 ZIP 压缩包导入的目录会复制到本机的 `<配置目录>/appstore/<来源>/`。
选定文件夹或外层 ZIP 的根目录须有 `index.json`（通用目录）或 `apps.json`（宝塔目录），两者同在会报格式歧义。宝塔目录还可包含 `apptags.json` 和 `templates/<appname>.zip`。普通 ZIP 文件名及包内应用目录均须精确匹配原始 `appname`。宝塔项目清单通过可选字段 `baotaAppName` 保存原始应用名，并记录精确来源标识。宝塔项目目录包含 `compose.yaml`（即模板的 `docker-compose.yml`）、权限为 `0600` 的 `.env`，以及权限为 `0755` 的模板其他文件；数据目录权限为 `0777`，与宝塔面板一致。`.env` 保存所填的值（含密码），其中 `APP_PATH='.'`；项目清单不记录密码。

## 插件

配置目录下的 `plugins/` 保存已安装的插件：

- `installed.json`：`plugins` 按 ID 记录 `version`、`disabled`，开发者模式加载的插件还有 `dev`（它的文件夹）；`via` 和 `viaNode` 是插件中心下载走的网络（`""` 直连、`"system"` 系统代理、`"node"` 加上 `mihomo.json` 里的节点）。
- `<id>/<版本>/`：插件的文件，与发布的相同（`plugin.json`、`ui.json`、`main.js`、`scripts/`）。更新时替换整个文件夹，卸载时删除。开发者模式的插件从它自己的文件夹运行，卸载不会删除该文件夹。
- `data/<id>/settings.json`：除密码外的配置，`global` 是全局的，`hosts` 按主机 ID 分开；`secrets` 是它存在系统凭据库里的密码的键：`plugin/<id>/host/<主机 ID>/<键>` 或 `plugin/<id>/global/<键>`。

配置作为同步文件里的 `pluginSettings` 列表同步，密码在同步包含密码时随其他密码一起同步。没有插件功能的旧版本不会改动这两者。
