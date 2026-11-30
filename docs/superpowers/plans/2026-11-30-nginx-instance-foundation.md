# Nginx 实例底座实施计划

> **代理执行要求：**使用 `superpowers:subagent-driven-development`，每项先写失败测试，再实现并分别进行需求和代码审查。独立修改可以在各自工作区并行；不得在共享工作区写文件。

**目标：**先实现可组合的只读实例证据、宝塔归属证据和日志来源，为后续同实例执行门禁提供独立测试过的输入。

**架构：**实例证据不包含面板归属；面板归属不从二进制路径推断；日志声明带上下文及文件行号，不硬编码路径。此切片不替换现有运行流程，不执行服务控制。

**技术栈：**Go、现有 Nginx 解析器、SSH 只读命令、MyGo、Docker 测试机。

---

## 分工与依赖

1、2、3 可以并行，均以本分支对应的 `dev` 基线为准；仅第 3 项编辑 `nginx.go`。之后结合需求审查确定下一切片的实例选择和动作契约，统一接入现有 `serverpage_sites.go`，并用同一 Docker 测试机在不同监听端口运行双实例。未验证命令上下文前不让新证据启用写动作。

### 1. 宿主机主进程证据

**新文件：**`internal/monitor/nginx_processes.go`、`internal/monitor/nginx_processes_test.go`。

- [ ] 先用以下测试固定同机多实例解析契约，补 PID 重复、非标准路径、缺字段、尾部异常和已删除二进制案例：

```go
func TestParseNginxProcessesKeepsDistinctInstances(t *testing.T) {
    got := ParseNginxProcesses("nginx-master\t12\t23\t/usr/sbin/nginx\tmnt:[1]\nnginx-master\t14\t24\t/www/server/nginx/sbin/nginx\tmnt:[1]\n")
    if len(got) != 2 || got[0].PID != 12 || got[1].Executable != "/www/server/nginx/sbin/nginx" {
        t.Fatalf("unexpected process evidence: %+v", got)
    }
}
```

- [ ] 运行 `go test ./internal/monitor -run '^TestParseNginxProcesses' -count=1`，记录未实现时的缺失符号；必要时加空类型桩使断言先失败。
- [ ] 定义 `NginxProcess{PID int, StartTicks uint64, Executable string, MountNamespace string}` 和 `ParseNginxProcesses(text string) []NginxProcess`。每行只接受固定前缀和字段数、正数 PID/启动时钟、可验证的绝对路径与数字挂载命名空间；重复或冲突项不用于绑定；结果 PID 排序。`NginxProcessesCommand` 只检查 Linux `/proc` 元数据，对 `nginx`、OpenResty 和 Tengine 主进程采集证据，不运行目标二进制、不扫描网络、不自动提权。用 `ParseNginxProcessScan(stdout, stderr string) NginxProcessScan` 返回候选 `Processes` 与 `Incomplete`；读失败诊断、无效记录或重复 PID 必须标不完整，正常空结果可标未发现。执行器发生错误则调用方额外标记不完整。不能据部分结果断定只有一个实例，也不要根据进程标题直接生成执行命令。
- [ ] 重跑针对测试及 `go test ./internal/monitor`；报告命令、结果与未覆盖的权限情形。

### 2. 宝塔归属证据分类

**新文件：**`internal/monitor/nginx_ownership.go`、`internal/monitor/nginx_ownership_test.go`。

- [ ] 先测试「系统版也可能被接管」与「仅看到二进制路径不证明归属」，补前缀相似、未确认面板和文件不在本实例配置树案例：

```go
func TestNginxOwnershipDoesNotInferFromInstall(t *testing.T) {
    if got := NginxOwnershipFor(false, nil); got != NginxOwnershipUnknown {
        t.Fatalf("guessed ownership: %v", got)
    }
    if got := NginxOwnershipFor(true, []string{"/etc/nginx/nginx.conf", "/www/server/panel/vhost/nginx/example.conf"}); got != NginxOwnershipBaoTa {
        t.Fatalf("missed BaoTa evidence: %v", got)
    }
}
```

- [ ] 运行 `go test ./internal/monitor -run '^TestNginxOwnership' -count=1`，记录预期失败。
- [ ] 定义 `type NginxOwnership string`、`NginxOwnershipUnknown`、`NginxOwnershipBaoTa` 与 `NginxOwnershipFor(panelVerified bool, activeFiles []string) NginxOwnership`。只有独立面板证据与该实例配置树中实际引用、规范的宝塔站点片段同时存在才标宝塔证据；否则未知。分类仅适用于实例树中存在面板管理片段，不意味着整个实例或每个站点都被接管。不返回「自管」、不授权写入；不读面板数据库。参数名 `activeFiles` 表示选定配置树中的引用文件，不声称已加载进程。
- [ ] 重跑针对测试及 `go test ./internal/monitor`，确认无服务动作和面板调用。

### 3. 日志声明与来源

**文件：**`internal/monitor/nginx.go` 增加解析结果字段；`internal/monitor/nginx_log_directives.go`、`internal/monitor/nginx_log_directives_test.go` 为新文件。只增补声明，不改变现有日志入口和默认值。

- [ ] 在最小合法 dump 中设置 HTTP 两条 `access_log` 和站点 `location` 层 `error_log`，校验保留多条、作用域、文件和行号。再加入包含片段、`off`、`syslog:` 和变量目标，确保不把声明当成可跟踪路径：

```go
func TestNginxLogDirectivesPreserveTargets(t *testing.T) {
    tree, err := ParseNginx("# configuration file /etc/nginx/nginx.conf:\nhttp {\n access_log /tmp/one;\n access_log /tmp/two;\n}\n")
    if err != nil || len(tree.LogDirectives) != 2 || tree.LogDirectives[1].Line != 3 || tree.LogDirectives[1].Target != "/tmp/two" {
        t.Fatalf("unexpected log declarations: %+v, %v", tree.LogDirectives, err)
    }
}
```

- [ ] 运行 `go test ./internal/monitor -run '^TestNginxLogDirectives' -count=1`，记录预期失败。
- [ ] 在 `NginxTree` 添加 `LogDirectives []NginxLogDirective`。定义 `NginxLogDirective{Directive, Target, File, Context string; Line int}`。基于现有语法节点和已展开的配置记录真实指令位置；不求值变量、不访问日志、不猜相对路径、不伪造默认声明或继承结果。保持顺序；共用现有深度和解析步数约束，递归包含不失控。对仅含格式参数的日志保留首个目标，保留 `off`、`stderr`、`syslog:`、变量文本以便后续分类。
- [ ] 重跑针对测试及 `go test ./internal/monitor`；如旧快照测试不通过，保证没有改变既有日志行为。

## 集成与后续切片门槛

- [ ] 分别审查范围与质量；集成后运行 `go test ./internal/monitor ./internal/app`。任何失败不能用跳过代替。
- [ ] 后续切片按顺序补完整启动上下文及权限门禁、配置来源视图、事务链路、结构化表单与高级编辑；针对每个可独立发布的部分新增实施计划。完整交付前不合并到 `dev`。
