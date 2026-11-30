# 所选 Nginx 实例的定向事务实施计划

> **后续执行要求：**经审核后使用 `superpowers:subagent-driven-development` 或 `superpowers:executing-plans`，逐项先红后绿。本轮只交此计划：不改生产代码、不运行联机测试、不启用选中实例的真实远端写操作，不上传、不提交、不推送、不触碰 `dev`。

**目标：**对已验证的同一实例和同一份配置做单文件替换、校验、重载及恢复；不能确定对象、磁盘状态或服务生效时，分别报明，不猜测、不回退默认目标。

**架构：**实例和磁盘快照先验绑定；客户端事务与界面世代分开，先用假执行器实现和验收。专用 Docker 用真实 Nginx、文件和 HTTP 验证协议假设，不接入产品执行路径。

**技术栈：**Go、MyGo `ui.NewTester`、现有 SSH 与提权设施、Linux procfs/pidfd、专用 Docker `fs-testbox` 副本。

## 1. 基线与复用判断

主基线是本地归档树 `773ea16c070cd2af38fd467fb7a470dbc7dd9c70`；本地提交 `d2760fb` 用于对照。两者的 `nginx_commands.go`、`nginx_inventory.go` 相同，归档新增只读选择行为和双实例夹具，以下行号均按归档。范围见 [桌面管理设计](../specs/2026-11-30-nginx-desktop-design.md)。

| 现有链路 | 可复用 | 不可直接接入所选实例 |
|---|---|---|
| `internal/monitor/nginx_inventory.go:15–37, 96–164, 200–258` | 解析站点和文件来源的思路；明确一次查询的错误边界 | `NginxStatusCommand` 依赖 PATH 的 `nginx -v` 和固定 `nginx.service`；`NginxMasterCommand` 还查询 PATH 上的 `nginx -V`、PID 文件或进程标题。`ReadNginxInventoryFrom` 即使传 `-c` 仍走 PATH 的 `-T`，且仍扫固定 `/etc/nginx` 布局。`MasterVerified` 不等于启动上下文已验证。 |
| `internal/monitor/nginx_commands.go:50–81, 115–174, 177–283, 314–439` | `ValidNginxPath`、`NginxConfigSafe`、`SystemEditLimit`、`systemDigest` 可直接做输入预检；`SystemCommand` 可构造参数边界；复用原始字节 SHA-256、限制输出、同目录临时文件、保护权限、禁止覆盖已有备份的做法 | `Editable` 对默认布局仅凭路径即可通过，不证明文件属于选中实例。`guardSnapshot` 用 PATH 的 `-T` 文本摘要且管道可能掩盖左侧失败；`AllowsBackup` 只依赖旧 include 解析。`nginxTest` 对默认 `-c` 省参，对自定义配置也缺启动 `-p/-g/-e` 等上下文；`nginxReload` 走固定单元或 `nginx -s reload`（由 pid 指令指向进程）；`CreateCommand`、`ToggleCommand`、Certbot 包装不进入本切片。 |
| `internal/monitor/nginx_commands.go:237–283` | 保存先校验原字节和候选字节；恢复要求目标仍是本次写入摘要、备份仍是原始摘要，且另外保存恢复前的内容 | 旧 `cmp`/`sha256sum` 与 `mv` 之间留有竞态，`mv` 的原子可见性不是比较并交换；无实例校验。`nginxGuard` 针对 root 管理的目录、不能照搬到非 root 夹具，更不能为通过夹具而放宽生产权限。 |
| `internal/app/serverpage_site_editor.go:16–225`、`serverpage_site_actions.go:17–32, 83–120, 261–318` | 已有的字节安全检查、脱敏、确认、保留用户草稿和固定错误消息；`App.post` 发布原则；可借用 `Privilege` 认证逻辑 | 保存先落盘再单独 SSH 校验；重载与校验可能是同一个脚本，无法区分失败阶段；`finallyshell-written` 不是实例、配置或运行代的证明。旧自动恢复用同一可能取消的 `ctx` 补写；没收到回执不留恢复记录；手动恢复只校验不重载，即使恢复后校验失败也可能清掉记录。不能把 `siteWriteConfig`、`siteOfferRestore` 或 `sitesRoot` 整体迁移为选中实例操作；提权包装只暴露 stdout/stderr/error，缺前置拒绝与阶段回执的可靠区分。 |
| `internal/app/serverpage_sites.go:53–196`、`serverpage_site_readonly_query.go`、`internal/monitor/procs.go:623–640` | 现有 `siteScope` 和请求取消模式扩展为界面令牌；现有 `NginxProcess` 用作进程证据的一部分；复用现有假执行器和 SSH 输入限额 | `siteScope` 不是远端权限，重连/切换会重置页内 `recovery`。`NewSession` 不保证遵守上下文取消；不能用取消确认未执行。已有进程通用信号先核对 `/proc` 再对数字 PID 执行，不是选中实例所需的原子进程绑定。 |

**取舍：**不补参数后沿用遗留脚本（仍可能串实例、误判和覆盖外部改动）；不为这一批引入远端常驻代理；选定“可验证目标 + 条件提交 + 分离回执”的窄协议。先只处理已存在的独占普通配置叶子文件，不创建或删除站点，不改软链或主配置，不支持启动、停止、重启或多文件写入。宝塔托管、归属未知、容器或其它命名空间、共享配置、不可解析/不完整的包含图保持禁改。现有 `NginxOwnershipFor` 不会正向证明自管；未有可信的肯定证据时即为禁改，不用安装路径、是否缺面板标记或用户勾选替代。

## 2. 先冻结最小 Go 契约

**绑定证据。**运行对象是已认证 SSH 主机身份（主机密钥和预期主机绑定）、远端启动标识、PID、启动时钟、PID/挂载命名空间、运行根和工作目录、运行身份、正在执行的二进制绝对路径及文件身份；使用受信来源留存并能与该启动代关联的启动参数，包括实际主配置、前缀、全局参数、错误输出路径，以及必要的执行上下文和权限。同路径二进制被替换、启动参数截断/重写、有解释不清的相对路径或环境依赖，一律不签发。当前 systemd `ExecStart` 即使与 `MainPID` 对上，也只作候选提示；PATH、PID 文件、进程标题、`-V`、手工预览以及单次 `-T` 输出均不能补齐已验证启动证据。归档中没有生产级签发者；Docker 唯一正例由测试启动器记录实际 `Popen` 参数，随后独立验证同一启动代、路径及命名空间。其 PID 文件仅用于就绪提示，须另验证进程与 HTTP，不赋予信号权限。

**磁盘证据。**快照绑定上述运行对象，但描述磁盘文件，不声称是当前 worker 加载的字节。记录规范化路径、文件身份（设备号/ inode 等）、内容 SHA-256 和来源；包含关系须保留顺序、重复引用、链接解析和未命中通配条目；快照摘要使用带长度边界的有序编码，不哈希 `nginx -T` 的渲染文本。只允许在打开编辑器时就已证明属于唯一实例且可更改的叶子；拒绝路径别名、硬链接、跨实例共享及无法确认独占性的文件。以打开时的原始快照作比较，不在确认时自动“更新”摘要。摘要仅比较原始字节，不对换行、尾部空白、脱敏文本做归一化；内容、链接/路径身份、包含成员或非编辑文件变化都返回冲突。候选内容与原件同摘要时不发起事务。

以下签名是并行工作的共同边界，先评审冻结，不必先落库才可编写独立用例。`nginxBound*` 为 `monitor` 包内用的类型和方法，当前不暴露 UI 或真实执行器；App 在本包只使用窄的假回调测试生命周期。结构成员非导出，零值拒绝；只允许证据验证边界构造快照，不从 `NginxTree` 或任意路径直接转换。

```go
func newNginxBoundPlan(snapshot nginxBoundSnapshot, file string, candidate []byte) (nginxBoundPlan, error)
func (tx *nginxBoundTransactions) apply(ctx context.Context, plan nginxBoundPlan) (nginxBoundOutcome, error)
func (tx *nginxBoundTransactions) reconcile(ctx context.Context, id nginxBoundOpID) (nginxBoundOutcome, error)
func (tx *nginxBoundTransactions) prepareRestore(ctx context.Context, id nginxBoundOpID) (nginxBoundPlan, error)

type nginxBoundBackend interface {
    preflight(context.Context, nginxBoundPlan) error
    validate(context.Context, nginxBoundPlan) (nginxBoundValidation, error)
    commit(context.Context, nginxBoundPlan, nginxBoundValidation) (nginxBoundCommit, error)
    reload(context.Context, nginxBoundPlan, nginxBoundCommit) (nginxBoundReload, error)
    observe(context.Context, nginxBoundRecord) (nginxBoundObservation, error)
}
```

- `nginxBoundSnapshot`：已验证的实例键、启动上下文、正向归属、磁盘清单摘要及目标文件身份/摘要。`nginxBoundPlan`：新事务号、捕获的快照及单一目标、原始与候选摘要、需要校验的候选字节（复制）、恢复的来源事务号（仅恢复计划有）；同时绑定确认看到的脱敏 diff。确认前未校验也未写；确认必须使用同一计划，不能换文件、内容或实例。事务号采用随机唯一值，回执须携带该号。恢复计划不是“任意备份文件路径”。
- `nginxBoundValidation`：实际验证了哪个实例、上下文、原始清单和候选摘要，以及备份位置及身份、原摘要；`nginxBoundCommit`：引用同一备份，记录提交后目标文件身份和摘要；`nginxBoundReload`：分别记信号是否送达、是否观测到预期的运行代。回执字段与计划不符、输出缺失/截断、未知故障均不可当成成功。业务状态固定枚举，错误消息不得直接展示原始 stderr 或脚本。
- `nginxBoundOutcome` 由三个独立轴组成：磁盘（未提交／新字节已确认／原字节已确认／外部改动／未知）、校验（未执行／拒绝／通过／未知）、运行（未发信号／已请求待验证／仍是旧代已确认／新代与预期业务结果已确认／未知）。备份与恢复资格单列。`nginxBoundRecord` 只保留已认证目标键、事务号、两侧摘要、阶段和回执及有约束的备份引用；不留配置内容、密码、私钥等，即使掉线也不能依赖页内状态。`nginxBoundObservation` 带起初绑定的实例及磁盘/备份观察和运行证据，只读，不能触发写。
- `preflight` 只读，可拒绝未授权、上下文不匹配、不支持条件提交的后端；权限判断按同一执行身份，不把读权限当作运行、替换、备份或送信号权限。`validate` 包含备份和候选暂存，由它返回备份证据及校验结果，不得替换活动文件；超时可能留下备份，不能将它当成已提交。`commit` 必须验证回执确属该计划。不自动改目录/文件权限，不因失败重走 legacy、换执行身份或目标。可以复用现有认证界面和取消行为；如果已经可能派发，必须转未知，不能仅凭提权错误名判断“未写”。

## 3. 执行、对账与恢复规则

1. **排他和确认：**入场检查当前连接、页面/选择世代、监控授权和确认的不可变计划；同一个已验证实例串行，不排队。事务槽由应用级事务所有者持有，不按窗口或 SSH 客户端指针建锁；同一个主机/配置范围存在未决事务时，即使重连或换代也不得再下发写入。切换 A→B→A、换 SSH、离开页面、锁定或授权撤销不能复活旧确认。下发前先记录事务；下发后失效只取消未派发阶段并丢弃过期 UI 回调，已派发的动作不能承诺取消，旧事务留给对账；阻塞执行器实际返回前不释放槽。所有 UI 回写经 `App.post`，不向 B 的对话框投递 A 的结果。
2. **备份、校验、提交：**复核活动启动代、权限、原始清单；先做仅供本事务使用的备份，远端资格要求备份和临时文件不可能进入任一 include，验证备份确为原摘要且不会覆盖任何已有物。用已绑定的绝对二进制和实际相关启动语义，显式 `-t` 校验候选完整配置；必须能等价地在隔离视图中用原逻辑路径替换唯一叶子，不能拿单个片段、错前缀、当前 systemd 参数或随意改 `-c` 路径冒充完整校验。未能实现等价隔离则拒绝；验证的副作用（日志、模块等）限于已批准的范围。本步骤失败时活动文件仍是原字节，不发信号，不做反向写入。提交前由后端重新检查清单、目标身份/原始摘要、候选校验回执及实例，并要求受保护的条件替换；单文件替换不承诺多文件原子。
3. **重载：**提交和重载之间再次核对实例和提交态。Linux 由同一次受信执行打开 pidfd、对照运行身份后向该 fd 发送 HUP；缺 pidfd、缺权限、目标退出或 exec 证据不匹配时拒绝，不回退数字 PID、`nginx -s` 或默认单元。pidfd 绑定进程，不锁定其可执行映像；若执行边界不能排除身份复核后同一进程再次 `exec`，不能仅凭 pidfd 声称信号必然到达已验证的 Nginx 映像。HUP 成功只表示请求已送达；只有同一 master 出现可归因的新 worker 代且预期业务探针符合才确认生效。没有足够探针、只有安静的日志、旧 worker 仍接新请求或观测超时，都不能显示成功；失败期间不重启、不停止、不重复送信号，不因为磁盘写成功而清掉恢复记录。
4. **断线：**丢回执、超时、在途取消均按最后一个可信阶段记录，先对账再给选择。仅在重新认证的同一主机上按原事务号读取（不能按当前 UI 选中的实例），复核远端是否仍有在途执行、实例、目标、备份与运行证据；不自动重发写、HUP 或恢复。不能获得终态、原实例身份改变或读证据不足时保持未知；仅靠看见原摘要和没有备份不证明未派发。首批只保证同一应用进程内重连；跨应用重启后未决记录能安全找回或服务器有等价未决门禁前，不开放产品执行。
5. **恢复：**只在原实例仍可验证、确认上一动作终态且原备份身份/摘要正确、目标仍是本事务装入的文件身份和候选摘要时，才用备份生成新计划并要求确认。再次备份当前版本，用同一上下文校验恢复候选，在实际写入点条件比较；发现后台编辑、替换为同字节的新文件、链接/归属/配置依赖漂移，均不写，保留对账记录。恢复失败不抹去前一条回执。恢复磁盘与恢复运行分开呈现；恢复后需要令运行态生效则仍走本事务的定向重载和观测，不能把旧 worker 凑作新生效回执。

| 重连后的可信观察 | 结果与允许事项 |
|---|---|
| 能确认从未提交或远端明确在替换前结束，目标仍是原身份/摘要 | 记未提交或原字节已确认；不自动重试。 |
| 目标与本次提交证据、备份及终态都吻合，运行代结果不足 | 磁盘写入已确认，运行待查；可重新只读观测，终态与恢复门禁满足才可重新确认恢复。 |
| HUP 回执丢失，随后证实同一 master 的新 worker 和预期业务结果 | 可记运行已验证；“信号回执缺失”仍保留，不能补造回执。 |
| 目标为外部版本、备份被篡改，或目标原字节与可信远端阶段矛盾 | 记冲突或未知，保留记录；不得恢复、覆盖或把外部版本认作本次提交。 |
| 原实例换代、权限失败、不可读、执行仍在途或记录缺失 | 不释放未决写锁，不自动回退默认实例。可展示有证据的磁盘状态，但不得授权恢复或把旧状态套给新实例。 |

**开放真实执行的硬门禁：**普通 Linux 文件名上的 `lstat/hash/cmp` 后接 `rename`，即使固定了目录描述符、加应用内锁或 `flock`，也不能阻止不协作的外部编辑器在最后比较和替换之间写入。不能使用换回、追加检测或轮询来声称不会覆盖外部改动。生产适配器只有在所支持文件管理边界里有可证实的条件替换或对所有写者强制排他时才能实现 `commit` 与恢复；缺此保证则继续只读。Docker 可验证**受控写者**协议和负例，并不证明通用 SSH/POSIX 写入安全。

## 4. 先红后绿验收表

客户端纯测试不拨 SSH、不执行本机 Nginx、不访问 Docker；用假执行器记录阶段调用序列，使用通道屏障控制时序，不用 sleep 模拟竞态。Docker 真例启用后须单独运行，不把跳过当通过。每个红例先对可编译的最小拒绝桩或故意省略一个守卫的实现断言违例；只报编译失败不算验收红灯。

| 行为 | 客户端先红后绿（目标断言） | 专用 Docker 真用例（独立见证） |
|---|---|---|
| 实例和配置证据 | `TestNginxBoundPlanEvidence`：只有候选、过期/重写 argv、伪造 `MainPID`、换了启动时钟或命名空间、同路径换二进制、未知归属、缺失/共享 include 时拒绝，阶段调用为零。有效合成 A 只允许已绑定 A 叶子。 | `TestNginxBoundFixtureLiveTargets`：以 B 为 PATH 首项，给定当前 systemd 声明、手工预览和故意指向 B 的合成 PID 文件均不能拿到 A 的绑定。用启动器的证据走 A 的正例，校验见证是 A 的二进制/上下文；只有 A 的文件及业务标记变化，B 文件、master/worker 与旧业务标记不变。 |
| 外部编辑与快照摘要 | `TestNginxBoundPlanExternalEdit`：原文件、其他 include、链接/通配成员变更、同字节换 inode 均冲突；断言从打开时摘要比较，不能用确认时新读的内容盖过外编。 | `TestNginxBoundFixtureLiveExternalEdit`：在打开后、校验后/提交前分别停在屏障，由夹具写入不同内容或替换 inode；结果拒绝，读回为外编内容，B 未变。受控写者范围外的终点竞态不能靠本用例豁免。 |
| 在途失效 | `TestSitesBoundInFlightInvalidation`：A 确认后等待权限/执行器返回，分别切 B、A→B→A、离开、撤权、锁定和换 SSH；失效前未派发阶段的调用为零。已派发的结果不污染当前对话框，留在 A 的回执/对账记录；同实例第二笔不能抢槽。 | `TestNginxBoundFixtureLiveMasterChanged`：屏障置于校验后、提交前或提交后、HUP 前，由 supervisor 终止原 A 启动代；不向旧号、替换来的进程或 B 送 HUP。PID 复用用客户端假证据覆盖，不强行在宿主机造复用。 |
| 权限 | `TestNginxBoundApplyPermission`：明确拒绝或取消、备份/替换权限缺失、提交后送信号失败分别断言三轴和后续调用；没有自动提权回退或第二次派发。 | `TestNginxBoundFixtureLivePermissions`：用 `tester` 和仅夹具所有者可访问的路径做只读可读但不可改/备份的负例；另用专用 clone 中的不同进程属主验证信号不被许可。验证权限、字节和 B 未被改，不用 root 运行被测命令。 |
| 校验失败 | `TestNginxBoundApplyValidation`：假验证器拒绝，调用止于 `preflight,validate`，无提交/重载/回写；错事务号或错候选摘要回执同样拒绝。 | `TestNginxBoundFixtureLiveInvalidCandidate`：对隔离视图中的 A 叶子加入无效指令，实际 A 的 `-t` 非零；活动文件字节/身份、透过新 HTTP 连接看到的原标记与 A/B worker 都不变。 |
| 重载失败，旧 worker 仍服务 | `TestNginxBoundApplyReloadUnverified`：即使 HUP 成功，未观察到可归因新 worker/预期 HTTP 不报成功；备份保留，既不重复发信号也不自动恢复。 | `TestNginxBoundFixtureLiveOldWorker`：先确认 A 候选 `-t` 通过，再在 HUP 前用夹具占住候选新监听口；确认其运行期失败且新 HTTP 请求仍到 A 原标记、旧 worker 身份不变，B 全部不变。如果环境不能造出“校验通过、运行失败”对照，测试失败而不是拿语法错误替代。 |
| 断线和对账 | `TestNginxBoundReconcileAfterDisconnect`：表驱动丢失提交前后回执、丢失 HUP 回执、在途、权限失败、外部内容、主机/启动代不符；重连只能调用 `observe`，不能盲写，也不能把不完整回执当成功。 | `TestNginxBoundFixtureLiveReconcile`：独立 supervisor 连接保活，事务连接在提交前/提交后及 HUP 前/后通过屏障真实断开；用第三条已核对连接观察文件、备份、worker 和两端口响应。对账不会重发写或信号；同时保留已有“关闭 supervisor 链路会清理”的独立回归。 |
| 恢复不覆盖外部改动 | `TestNginxBoundRestoreDoesNotClobber`：提交后发生编辑/换 inode、备份改动、恢复确认后再编辑、未知终态、错实例时拒绝；唯一绿正例为仍与本事务匹配，且恢复重新走校验、提交和定向重载。 | `TestNginxBoundFixtureLiveRestore`：成功恢复 A 时 B 不变；分开注入覆盖目标、替换目标、破坏备份以及恢复提交前的外编，逐次读回确证其未被恢复流程覆盖。 |

## 5. 可并行派发的任务（批准执行后）

### A. 客户端纯模型与状态机

**独占文件：**`internal/monitor/nginx_bound_plan.go`、`nginx_bound_plan_test.go`、`nginx_bound_transaction.go`、`nginx_bound_transaction_test.go`。不改 `nginx_commands.go`、`nginx_inventory.go` 或 legacy 调用者。

- [ ] 按第 2 节冻结包内契约，在本包用合成可信/不可信证据和调用记录器实现第 4 节所有 `TestNginxBound*` 客户端行；故意放行某一错误身份、跳过某阶段或丢弃 pending 时对应断言必须红。
- [ ] `go test ./internal/monitor -run '^TestNginxBound(Plan|Apply|Reconcile|Restore)' -count=1`，先记录目标违例；落实计划校验、单实例串行、阶段证据和对账/恢复语义，仅使用假后端，再运行同命令应全绿。复核未决时永不自动调用 `commit` 或 `reload`。

### B. App 选择世代、确认和结果隔离

**独占文件：**`internal/app/serverpage_site_bound_scope.go`、`serverpage_site_bound_scope_test.go`。初版不占有 `serverpage_sites.go`、旧编辑器或只读页，也不接入任何按钮、SSH 或提权请求。

- [ ] 用 `testApp`、现有 `siteScope` 和 fake transport 建立 `TestSitesBoundInFlightInvalidation`；用两个回调区分“记入原事务账本”和“发布到当前对话框”，故意只比较 PID 或释放在途槽时测试先红；再加 `TestSitesBoundNoRemoteWiring`，从所选只读页切换及普通操作路径断言无 fake privilege 请求。
- [ ] 实现独立试验控制器：在确认、经过异步权限回调后和待派发阶段核对完整 scope；原事务回调与视图回调分开处理并经 `App.post`。`go test ./internal/app -run '^TestSites(Bound|Selection)' -count=1` 应通过选中及 legacy 隔离回归。不以测试控制器能创建模拟计划暗示产品可签发真实绑定。

### C. 双实例 Docker 协议见证（只在测试文件中）

**独占文件：**`internal/monitor/nginx_bound_transaction_live_test.go`、`internal/monitor/nginx_bound_fixture_test.go`。复用但不改 `nginx_instance_fixture_test.go`、`nginx_instance_readonly_live_test.go`；需要出具启动证据时，新增测试专用启动包装/变体，不让原只读夹具出口变成产品签发者。

- [ ] 上来先锁测试目标：只用本机 Docker 引擎专用 `fs-testbox-…` 副本，核对名称、端口、本地容器 SSH 主机密钥、`tester`、容器身份和私有工作目录，需 `FINALLYSHELL_TEST_MUTATE=1`；错任一条件零远端写。原只读夹具的 `InsecureIgnoreHostKey` 不能直接用为定向写测试信任根。密码只由测试箱技能注入，不打印、不上传。夹具启动、观测、事务三条独立连接；绝不触及默认系统服务，不挂宿主数据，不用宿主真实端口或 PID。清理沿用 supervisor 持有且未回收的子进程及私有目录，不通过 PID 文件找信号目标。
- [ ] 实现第 4 节所有 `TestNginxBoundFixtureLive*` 真例和屏障，只对夹具专属进程和合成文件操作。先记录 A/B 的文件身份/摘要、以 pidfd 锚定的 master 及核对父子关系的 worker、独立新连接的 HTTP 标记，再注入错误和复测。夹具的 `configText` 已有绝对叶子 include：可在专用 clone 中用独立挂载视图将候选只读覆盖到原叶子路径，私有复制可被 `-t` 写入的路径；验证进程按启动器记录的绝对二进制和 `-p/-c/-e` 运行，并以原身份执行。环境不给独立视图或等价路径时报告阻塞，不能把校验活动旧文件当候选校验。负例用测试专用错对象/错误阶段回执注入证明先红，不运行产品遗留写脚本。
- [ ] 验证环境批准后，按测试箱技能选专用副本，单独执行 `go test ./internal/monitor -run '^TestNginxBoundFixtureLive' -count=1 -v`，确认各子项实际运行，不以跳过为绿；最后删除该副本。此真例可独立验证协议，但不是产品 SSH 适配器验收。

### D. 汇总门禁（A、B、C 完成后另行审核）

- [ ] A、B、C 各自只改所列文件，能同时开始；先收 A 的稳定类型和状态语义，再由独立审查人对齐 B 的生命周期与 C 的证据。正式接线由一个后续任务统一负责 `serverpage_sites.go`、UI 和双语资源，避免与配置发现、表单和布局工作抢改同一个文件。
- [ ] 在专用测试环境检查 `go test -race ./...`、`go vet ./...`、`go tool mygo vet`，以及双语 `ui.NewTester` 和本节 Docker 真例。开放按钮前还必须验证生产启动证明、权限与配置独占性、严格条件替换、跨应用重启对账、业务生效见证；任一缺失则维持只读。本计划不授予上线、提交、推送或集成许可。
