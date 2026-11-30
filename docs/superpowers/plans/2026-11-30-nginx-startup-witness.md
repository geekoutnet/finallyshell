# Nginx 启动见证与写入隔离实施计划

> **执行要求：**使用 `superpowers:subagent-driven-development`，逐项先红后绿，按规格与代码质量分别验收。不得用专用环境测试代替生产后端验收。

**目标：**给桌面提供可核验的历史启动记录，关掉旧写入旁路，并验证定向事务的并发冲突与断线语义。

**架构：**SSH 目的端身份、独立签名见证和桌面作用域分别负责认证、证据和界面隔离。旧版写入默认关闭，定向事务目前仅在测试环境演练。

**技术栈：**Go、Ed25519、现有 SSH、MyGo、专用 Docker 与隔离宝塔虚拟机。

---

### 任务一：捕获实际认证的目的主机

**文件：**`internal/sshx/sshx.go`、`internal/sshx/proxy.go`、同包测试。新增 `PeerIdentity` 与 `DialWithPeer`，保留 `Dial`，成功回执包含规范化端点和实际接受的主机密钥指纹，不包含登录身份或代理地址。

- [ ] 扩展真实 SSH 夹具，使用彼此不同的目的端与跳板主机密钥；先运行 `go test ./internal/sshx -run '^TestDialWithPeer' -count=1`，确认不记录身份的桩失败。错误认证不能返回身份。
- [ ] 在认证回调返回成功后采集，处理 `dialRoute` 重建回调，登录成功才发布；重复运行上述命令与 `go test ./internal/sshx`，确认兼容调用不变。

### 任务二：验证签名见证与现场身份

**文件：**`internal/monitor/nginx_startup_evidence.go` 和同名测试。`VerifyNginxStartupEvidence` 只信任调用方传入的明确主机和公钥绑定；`ReadNginxStartupIdentity` 只读核验 `/proc`，不可提升为持续执行代见证。

- [ ] 用测试私钥签确定性样本，断言无签名、错误端点、过期、公钥不符、歧义和超限均拒绝；正例返回签发时刻和所见路径。用模拟运行器证明选择 A 而观察 B 不能关联。运行 `go test ./internal/monitor -run 'TestNginxStartup' -count=1`，先确认最小拒绝桩的正例失败。
- [ ] 实现版本化、有界、严格拒绝歧义的 Ed25519 验证及前后两次身份观察。原始参数、环境、密钥和配置正文不得进入见证或错误输出。运行同一测试，所有用例应通过。

### 任务三：消除旧写入派发

**文件：**`internal/app/serverpage_site_actions.go`、`serverpage_site_editor.go`、`serverpage_site_settings.go`、`serverpage_site_certs.go`、`serverpage_svc_actions.go` 及相关测试。

- [ ] 用现有远端执行器夹具将旧 Nginx 入口的派发改为拒绝断言，包括过期确认、直接回调、恢复、Certbot 钩子和服务混合批次。复核普通服务动作、显式配置读取和证书查看仍可用。先让至少一个用例在旧代码上失败。
- [ ] 按意图区分只读和改变状态的动作；在打开菜单及最终派发处禁止未绑定动作，所有门禁使用既有只读文案或双语新增文案。运行 `go test ./internal/app -run 'Test(Sites|Cert|SystemService)' -count=1`，目标为无旧写入派发且只读回归通过。

### 任务四：接入桌面并验证宝塔

**文件：**`internal/app/session.go`、现有 `serverpage_site_readonly*.go`、`internal/config` 本地存储、`locales/en.json`、`locales/zh-Hans.json`。

- [ ] 将 `PeerIdentity` 与当前客户端同次发布；将显式信任绑定存本机，不进入同步或导出。用 `ui.NewTester` 先断言错误连接、锁屏和 A→B→A 不会发布过期见证，历史见证不解锁写入。
- [ ] 复用 `siteScopeFor`、`siteScopeCurrent` 和 `App.post`，在现有详情显示历史、当前声明和预览三个独立结论。`go tool mygo generate` 后跑 `go test ./internal/app -run 'TestSites(ReadOnly|Startup|Selection)' -count=1`，检查双语截图。
- [ ] 新启独立的官方宝塔镜像副本，只对该次启动观察签名；真实桌面导入，核对时间、目标及路径。错实例和遗留目录不升级。产品不使用采集器，不改生产；在 `2026-11-30-nginx-baota-acceptance.md` 分开记录实验覆盖与未验项。

### 任务五：验证定向事务和持久对账

**文件：**`internal/monitor/nginx_bound_*`、`internal/config` 本地账本、测试专用适配器。执行 [定向事务计划](2026-11-30-nginx-bound-transactions.md) 第 2～5 节；覆盖冲突、重载失败、掉线和恢复，追加跨应用重启的未决门禁。既有计划中的“同一应用进程内重连”不是本轮完成标准。

- [ ] 冻结阶段和回执匹配契约，持久化失败、缺失或损坏时拒绝派发；先用假后端验证阶段调用数和未知状态，原事务只允许 `observe`，恢复只能核验备份后生成新事务。运行 `go test ./internal/monitor -run '^TestNginxBound' -count=1` 与账本定向测试。
- [ ] 在专用 `fs-testbox-*` 用真实双实例、三条独立连接和显式屏障验证字节、运行代及新 HTTP 连接。A 写入/重载/恢复不改变 B；外编原样保留；真实断线和桌面重启后无第二次派发。测试适配器只约束其专用环境写者，不接入正式按钮。
- [ ] 没有独立验证的现有生产管理后端，就不启用真实写入或发布。只有该后端和宝塔受支持通道实测通过后，才在 `dev` 集成快照上运行全仓竞态测试、`go vet ./...`、`go tool mygo vet`、双语界面及实机复验，然后合并和按项目发布流程处理。
