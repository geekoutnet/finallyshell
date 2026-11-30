# Nginx 构建能力证据实施计划

> **代理执行要求：**使用 `superpowers:subagent-driven-development`，按测试驱动开发；独立工作区，不修改运行时检测、执行命令或桌面界面。

**目标：**从已取得的 Nginx `-V` 文本中抽取可核实的构建能力，不误把构建支持当成模块已加载。

**架构：**纯解析函数只保存发行版、版本及白名单构建开关。证据分为静态、动态构建、显式关闭和未知，不返回 TLS 可用性、动态模块是否已加载或站点是否启用。

**技术栈：**Go、`testing`、脱敏文本夹具。

---

### 1. 构建证据解析

**新文件：**`internal/monitor/nginx_build.go`、`internal/monitor/nginx_build_test.go`。不改其他文件，输入来自未来经过授权的同实例查询。本任务与实例发现、宝塔归属、日志来源均无依赖。

- [ ] 先实现以下断言作为红灯。再加 OpenResty 版本号四段、Tengine 的兼容版说明、非版本或冲突行、路径中的引号、伪造选项位于其它引号参数、缺模块、动态模块和缺构建参数案例。

```go
func TestParseNginxBuildGatesCapabilities(t *testing.T) {
    b, err := ParseNginxBuild("nginx version: nginx/1.26.3 (Ubuntu)\nconfigure arguments: --with-stream=dynamic --with-http_v2_module --without-http_proxy_module --with-cc-opt='-DNAME=\"--with-http_v3_module\"'\n")
    if err != nil || b.Product != "nginx" || b.Version != "1.26.3" {
        t.Fatalf("unexpected build: %+v, %v", b, err)
    }
    for _, tc := range []struct { name string; want NginxBuildSupport }{
        {"stream", NginxBuildDynamic}, {"http2", NginxBuildStatic},
        {"proxy", NginxBuildDisabled}, {"http3", NginxBuildUnknown},
    } {
        if got := b.Support(tc.name); got != tc.want { t.Errorf("%s: got %q, want %q", tc.name, got, tc.want) }
    }
}
```

- [ ] 用 `go test ./internal/monitor -run '^TestParseNginxBuild' -count=1` 观察预期失败；最小桩仅用于使断言可运行。
- [ ] 实现 `type NginxBuildSupport string` 的四个证据常量、`NginxBuild{Product, Version string}`（未导出的白名单能力图）、`ParseNginxBuild(text string) (NginxBuild, error)`、`NginxBuild.Support(name string) NginxBuildSupport`。只接受识别的 `nginx`、`openresty`、`Tengine`，版本为数字三段或四段（Tengine 后可能附上游说明，不据此推断能力）。处理 CRLF。只解析 `configure arguments:` 行的顶层独立参数，支持单双引号和引号边界；不执行、展开或保存参数。仅识别 `--with-http_ssl_module`（`tls`）、`--with-http_v2_module`（`http2`）、`--with-http_v3_module`（`http3`）、`--with-stream`／`=dynamic`（`stream`）、`--with-mail`／`=dynamic`（`mail`）、`--with-http_stub_status_module`（`stub_status`）和 `--without-http_proxy_module`（`proxy`）。其余或缺失保持未知，冲突不任取其一。最大输入沿用 `procOutputLimit`。损坏参数不能授权任何能力。错误不能带原始输出。不要实现任意版本的兼容表或功能开关。
- [ ] 重跑针对测试；新工作区若为 CRLF 检出问题，使用编译测试二进制和协调者的校验样本运行完整 `monitor` 测试，不修改样本。执行 `go vet ./...`、`go tool mygo vet`；再以规范提交写入隔离分支，不推送、不合并。

### 2. 集成门槛

- [ ] 独立审查能否错误启用含引号的标志、同一开关冲突时是否误报、是否泄漏构建参数。
- [ ] 桌面后续结合实际 `load_module` 和配置验证；`NginxBuildDynamic` 不算已加载，`NginxBuildStatic` 不算已启用，未知不开放表单写入。
