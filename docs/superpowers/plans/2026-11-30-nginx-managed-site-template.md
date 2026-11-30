# Nginx 托管站点表单生成器实施计划

> **代理执行要求：**使用 `superpowers:subagent-driven-development`，先测试再实现。此任务仅输出文本，不调用服务器，和实例识别、日志、宝塔识别并行。

**目标：**为明确由本客户端新建的站点提供结构化、多路由 Nginx 配置生成；不重写既有站点或宝塔模板。

**架构：**沿用 `ValidSiteHost`、`ValidNginxPath`、`NginxConfigSafe` 和 `errNginxInput`；用独立的纯渲染器限制字段语法，最终文本还必须走同实例校验和应用流程。此步骤不判断配置归属，不写文件或重载。

**技术栈：**Go、`net/netip`、`net/url`、现有 Nginx 解析器和单元测试。

---

### 1. 表单模型与测试

**新文件：**`internal/monitor/nginx_managed_site.go`、`internal/monitor/nginx_managed_site_test.go`。保留原 `NginxTemplate`，现有部署逻辑不变。

- [ ] 先写红灯：生成两域名、IPv4 和 IPv6/TLS 监听以及精确重定向、静态、代理三路由。断言完整输出次序、证书声明、WebSocket 升级头、用户自定义普通头、代理原始路径。补重复监听/路由、未知类型、不支持路径语法、非法头部、TLS 文件不合对、URL 凭据和指令分隔符等无输出的拒绝用例。

```go
func TestManagedNginxSiteRendersProxy(t *testing.T) {
    form := NginxManagedSite{Names: []string{"example.test"},
        Listeners: []NginxManagedListen{{Port: 8080}},
        Routes: []NginxManagedRoute{{Path: "/api/", Kind: "proxy", Target: "http://127.0.0.1:9000/api/", WebSocket: true}}}
    body, err := form.Render()
    for _, line := range []string{"listen 8080;", "location /api/ {", "proxy_pass http://127.0.0.1:9000/api/;", "proxy_http_version 1.1;", "proxy_set_header Upgrade $http_upgrade;"} {
        if err != nil || !strings.Contains(body, line) { t.Fatalf("missing %q: %v\n%s", line, err, body) }
    }
}
```

- [ ] 用 `go test ./internal/monitor -run '^(TestManagedNginxSite|TestNginxManagedSite)' -count=1` 观察缺符号或空实现断言失败。
- [ ] 定义 `NginxManagedSite{Names []string; Listeners []NginxManagedListen; Certificate, Key string; Routes []NginxManagedRoute}`、`NginxManagedListen{Address string; Port int; TLS bool}`、`NginxManagedRoute{Path, Kind, Target string; Exact, WebSocket bool; Headers []NginxManagedHeader}`、`NginxManagedHeader{Name, Value string}`，实现 `Render() (string,error)`。域名 1–30 个，监听 1–8 个，路由 1–64 条；可同路径同时精确和前缀，不接受重复同类路由或重复监听，保留用户提供的稳定顺序。空监听地址渲染常规 `listen <端口>`，显式地址必须能被 `netip.ParseAddr` 识别，IPv6 带方括号，无 zone；端口 1–65535。任一 TLS 监听要求合法绝对证书和密钥路径配对；没有 TLS 时拒绝填证书。路由使用安全的文本前缀或精确匹配，以 `/` 开头，不接受正则、命名路由、控制字符、注释、变量、空白或指令分隔符。`static` 写 `root` 和 `try_files $uri $uri/ =404`；`redirect` 用 `return 301`；`proxy` 用 `proxy_pass` 加标准透明代理头。URL 仅允许明确 `http`／`https` 加域名、IP 或单段上游名称，可带端口和安全路径，拒绝用户信息、查询、片段和有歧义的转义，保持路径语义不变。HTTPS 目标仅在能显式启用上游证书和主机名校验并有可信 CA 来源时才开放，否则本切片拒绝（`redirect` 的 `https` 不受此限制）。WebSocket 仅代理路由可用，显式使用 HTTP/1.1 和 Upgrade/Connection 头。普通自定义头必须令牌名、无控制和语法字符、无变量、无重复、不得覆盖代理保留头或设置凭据型头；非代理路由拒绝使用。最后用 `NginxConfigSafe` 再验证生成结果，错误只返回通用错误，不打印输入。仅生成文本，不做 DNS、命令、文件或网络操作。
- [ ] 重跑定向与监控包测试，必要时用已校验的 LF 样本运行编译测试二进制；执行 `gofmt`、`go vet ./...`、`go tool mygo vet`、差异检查；仅本地提交，不推送不合并。

字段边界：拒绝会改变匹配语义的点段、重复斜线和监听地址族转换；保留合法路径的尾斜线。空代理头值会删除客户端原有头，因此不是本表单的设置操作。自定义头只接收非秘密字面值：拒绝已识别的凭据头和文本模式，但不能识别以任意名称提交的秘密。接入桌面时应在字段旁显示这一限制，不把该校验作为秘密管理功能。

### 2. 后续接线验收

- [ ] 配置预览和保存复用实例绑定及事务。未具备两者前不从桌面提交。旧站点只有在能无损往返后才开放结构化编辑；高级原文不从新建模板生成。
- [ ] 在独立测试机验证 HTTP 静态、路由优先级、代理、WebSocket 和 TLS。客户端 TLS 和上游 TLS 分别验证；上游信任与 Unix 套接字纳入后续能力，不因本切片局限而标记全功能完成。
