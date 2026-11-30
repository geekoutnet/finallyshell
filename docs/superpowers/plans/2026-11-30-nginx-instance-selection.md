# Nginx 实例选择与只读接线实施计划

> **代理执行要求：**使用 `superpowers:subagent-driven-development`，先红后绿，逐项独立审查。此切片只接入发现、选择和配置来源，不新增任何远程写入许可。

**目标：**已有 SSH 会话中列出各 Nginx 主进程，明确当前查看的实例；无法绑定配置时提供受限的只读结果，而不是回退到系统默认 Nginx。

**架构：**发现、选择、配置上下文分开。`NginxProcess` 是候选身份；界面选择绑定 SSH 会话、PID、启动时钟、可执行文件和挂载命名空间。精确主配置路径不是进程标题分词的结果，也不能反推运行配置。没有来源证据就不启用配置动作。

**技术栈：**Go、现有 SSH 执行器与 Nginx 站点页、MyGo、Docker 测试机。

---

## 已验证的底座

`TestSystemLiveNginxProcessScan` 在 Docker 测试机上以普通 SSH 用户识别两套同时存活的主进程，两套夹具各有独立的二进制、配置和 PID 文件。它不启动监听，不证明配置读取、写入或重载已经绑定。标准单实例的既有运维另由 `TestSystemLiveNginx` 验证，不用于证明多实例安全。

底座检查点 `110dc54` 已在 Linux Docker 离线环境通过 `go test -race -timeout 40m ./...`，同时通过三组独立 SSH 联调（标准实例运维、双主进程识别、模板流量）。这些结果不覆盖后续的站点页刷新补丁；后续集成仍需复验。

## 1. 刷新与选择

**文件：**`internal/app/serverpage_sites.go`、`internal/app/serverpage_sites_test.go`。先保持现有页面布局，只把实例扫描契约接入当前 SSH 会话的页面状态。展示入口另在第 3 项实现。

- [ ] 假 SSH 执行器依次返回两套候选、只有一套候选、两套候选且所选 PID 已换代。断言刷新后保留完全相等的选择、清除换代的选择、不把首条记录视为选定；命令报错时即使已有 stdout 也只能呈现不完整的候选。
- [ ] `go test ./internal/app -run '^TestNginxInstanceSelection' -count=1` 先失败。先用这个身份断言固定语义，再接入异步刷新：

```go
old := monitor.NginxProcess{PID: 501, StartTicks: 100, Executable: "/usr/sbin/nginx", MountNamespace: "mnt:[10]"}
replacement := old
replacement.StartTicks++
// 扫描中只出现 replacement 时，不能继续使用 old 的选择和配置。
```

- [ ] 运行 `NginxProcessesCommand` 时不提权，错误标记不完整。实例扫描只从站点页进入和显式刷新触发，旧状态轮询及其引发的旧数据刷新不扫描 `/proc`。同一连接最多一个在途扫描；其间接受的新刷新合并为一个后继请求，并使旧结果失效。用 `App.post` 发布结果，丢弃来自失效 SSH 会话、不可见页面或已过期刷新的结果。会话重连不能复用旧身份。`Incomplete` 和正常空列表分别呈现，不宣称列出了所有容器或被隐藏的进程。

## 2. 配置来源与执行禁用

**文件：**`internal/monitor/nginx_inventory.go`、`internal/monitor/nginx_inventory_test.go`、`internal/app/serverpage_site_actions.go`、`internal/app/serverpage_site_editor.go` 和同目录测试。仅在已验证上下文中加载对应的磁盘配置；不把此阶段的选择传给旧 `NginxActionCommand`。

- [ ] 对以下情况先分别断言下一步没有发出未知二进制、`PATH` 回退、`-t`、`-T`、`systemctl` 写动作或 PID 信号：两个实例、选定的实例换代、挂载命名空间不同、执行器失败、主配置或前缀不明。覆盖菜单、确认回调、编辑保存、手动恢复和证书入口，不能只检查按钮外观。
- [ ] 首先只接受当前命名空间中明确关联的磁盘文件来源。相同的挂载命名空间不代表进程根目录相同；未证实两者使用同一文件视图时，不把进程中的绝对路径当作 SSH 端路径。实际执行读之前重验选定身份和原始路径，在 SSH 会话内限定读取大小。兼任服务管理证据的 systemd 单元名不得按固定名字猜测。进程标题不保留原始 argv 边界，不能拆分后拼接成命令；相对 `-c`、自定义 `-p`、`-g`、容器内路径或单元覆盖不明时，仅展示已有候选信息和不可读原因。
- [ ] 选中另一个实例时清空之前的站点、证书、日志和恢复上下文。任何旧确认回调若绑定的会话或实例已经变化，直接拒绝。可以查看的文件标明「磁盘配置」；解析不完整时不呈现为完整包含图，不读取密钥或打印敏感内容。

## 3. 桌面验收

**文件：**`internal/app/serverpage_site_table.go`、`locales/en.json`、`locales/zh-Hans.json`、生成的目录和相应测试。沿用现有页头和站点表，多个实例显示明确可选的条目，候选不足也有原因；界面新增内容按仓库要求先展示设计，再接入。

- [ ] 双语 `ui.NewTester` 覆盖正常空列表、权限不足、选中后换代和不同宝塔归属。截图中不能出现全量命令行、口令或私钥。
- [ ] 扩展隔离测试机夹具：两套实例使用不同主配置与端口，使 `PATH` 上的 `nginx` 与所选实例不一致；切换后只看到所选实例各自的磁盘配置。此阶段所有新路径仍无写入和服务控制；后续事务切片另验证对应实例的校验、提交、重载、断线对账与恢复。
- [ ] 验证 `go test ./internal/monitor ./internal/app`、两项静态检查及 Docker 测试机定向用例；全量竞态和最终产品验收通过之前，不合并 `dev`。
