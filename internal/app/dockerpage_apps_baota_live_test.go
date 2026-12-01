package app

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/appstore"
	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/remotefs"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

const (
	baotaLiveImage       = "nginx:alpine"
	baotaLiveSecretField = "Offline probe secret"
	baotaLiveEnvKey      = "OFFLINE_PROBE_SECRET"
)

func TestDockerAppBaotaImportLive(t *testing.T) { runDockerAppBaotaLive(t, false) }

func TestDockerAppBaotaOnlineLive(t *testing.T) { runDockerAppBaotaLive(t, true) }

func runDockerAppBaotaLive(t *testing.T, online bool) {
	t.Helper()
	client, host := dialBaotaAppTestbox(t)
	engine := monitor.DockerCmd{Tool: "docker"}
	q := composeShellArg
	run := func(step, script string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
		defer cancel()
		out, _, err := monitor.RunScript(ctx, client, "set -e\nexport LC_ALL=C\n"+script+"\n")
		if err != nil {
			t.Fatalf("箱内检查失败（%s）", step)
		}
		return strings.TrimSpace(out)
	}
	run("验证根账号、主机名及 Docker 本地套接字", baotaAppTestboxCheck(host.Name, engine))
	imageID := run("确认箱内已缓存 nginx:alpine", engine.Line("image", "inspect", "--format", "{{.Id}}", baotaLiveImage))
	if !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(imageID) {
		t.Fatal("箱内未找到可核对的缓存镜像 ID")
	}
	port := run("选择箱内空闲回环端口", `python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'`)
	if n, err := strconv.Atoi(port); err != nil || n < 1024 || n > 65535 {
		t.Fatal("未取得有效的箱内回环端口")
	}

	suffix := strings.ToLower(rand.Text())
	project := "fs-baota-" + suffix
	title := "BaoTa offline probe " + suffix
	secretTag := "synthetic-private-" + suffix
	secret := secretTag + `-$BAOTA_UNSET-${BAOTA_UNSET}-$$`
	scratch := "/tmp/" + project
	dir := path.Join(scratch, "project")
	label := "label=com.docker.compose.project=" + project
	listContainers := engine.Line("container", "ls", "--all", "--quiet", "--no-trunc", "--filter", label)
	listNetworks := engine.Line("network", "ls", "--quiet", "--no-trunc", "--filter", label)
	assertUndeployed := func() {
		t.Helper()
		run("确认前项目目录应当不存在", "test ! -e "+q(dir)+"\ntest ! -L "+q(dir))
		if run("查看项目容器", listContainers) != "" || run("查看项目网络", listNetworks) != "" {
			t.Fatal("部署确认前已出现该项目的容器或网络")
		}
	}
	root := writeBaotaAppTestCatalog(t, title, port)

	// 无头平台返回测试目录，应用随后照常读取。
	a, p := testApp(t)
	var onlineHits *dockerOnlineFixture
	if online {
		onlineHits = setupDockerOnlineFixture(t, a, root, "offline-probe")
	}
	t.Cleanup(a.CloseAll)
	s := newSession(host)
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.client, s.status, s.ip = client, statusConnected, host.Addr
	s.panes.reset(newPane())
	a.hosts.Add(host)
	a.sessions = append(a.sessions, s)
	var err error
	s.sftp, err = remotefs.NewClient(client)
	if err != nil {
		t.Fatal("无法打开实机 SFTP")
	}
	a.openPanelTab(s, tabDocker)
	tt := ui.NewTester(a.View, 1440, 900)
	p.tt = tt
	click := func(role ui.Role, name string) {
		t.Helper()
		item, ok := tt.AccessByRole(role, name)
		if !ok || item.Disabled || item.Offscreen || item.Bounds.W <= 0 || item.Bounds.H <= 0 {
			t.Fatalf("界面控件 %q 当前不可操作", name)
		}
		b := item.Bounds
		tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
		tt.Frame()
	}
	choose := func(name string) {
		t.Helper()
		if err := tt.ChooseMenuItem(name); err != nil {
			t.Fatalf("无法选择菜单项 %q", name)
		}
		tt.Frame()
	}
	assertPrivate := func(step string) {
		t.Helper()
		if tt.HasText(secretTag) {
			t.Fatalf("%s泄露了合成密钥", step)
		}
	}
	page := &s.docker.apps
	finishJob := func(step, logEntry string) {
		t.Helper()
		if page.job == nil {
			t.Fatalf("%s未启动应用任务", step)
		}
		view := &page.job.work.work.view
		p.until(t, step, func() bool {
			assertPrivate(step)
			if strings.Contains(view.output, secretTag) || view.err != nil && strings.Contains(view.err.Error(), secretTag) {
				t.Fatalf("%s的任务日志泄露了合成密钥", step)
			}
			return view.done
		})
		if view.err != nil {
			t.Fatalf("%s的应用任务失败", step)
		}
		if logEntry != "" && !strings.Contains(view.output, logEntry) {
			t.Fatalf("%s的任务日志缺少预期内容", step)
		}
		click(ui.RoleButton, locales.Close())
	}

	tt.Frame()
	p.until(t, "实机 Docker 页面", func() bool {
		_, ok := tt.AccessByRole(ui.RoleRadio, locales.DockerPageApps())
		return ok
	})
	click(ui.RoleRadio, locales.DockerPageApps())
	p.until(t, "实机应用商店和 Compose", func() bool {
		compose := &s.docker.compose
		return page.read && !page.reading && compose.read && !compose.reading
	})
	if cli := s.docker.compose.cli; cli.Engine != engine || cli.Flavor != monitor.ComposeV2 {
		t.Fatal("应用页需要使用箱内的 Docker Compose V2")
	}
	if online {
		p.until(t, "初始商店源配置读取完成", func() bool { return a.dockerOnline.loaded })
		if onlineHits.catalog.Load() != 0 || onlineHits.archive.Load() != 0 {
			t.Fatal("首次打开未启用的商店时发送了在线请求")
		}
		click(ui.RoleButton, locales.DockerAppOnlineEnableBaota())
		p.until(t, "在线目录同步完成", func() bool {
			return !a.dockerOnline.busy && tt.HasText(title)
		})
		if onlineHits.catalog.Load() != 1 || onlineHits.archive.Load() != 0 {
			t.Fatal("同步时应只获取目录元数据")
		}
	} else {
		p.pickFolder(root)
		click(ui.RoleMenuButton, locales.DockerAppImport())
		choose(locales.DockerAppImportFolder())
		p.until(t, "本地目录导入完成", func() bool {
			return len(p.folderPicks()) != 0 && !page.importing && !page.reading
		})
		if picks := p.folderPicks(); len(picks) != 1 || picks[0] != (filePick{parent: WindowMain, title: locales.DockerAppImportFolder()}) {
			t.Fatal("应用商店未调用预期的目录选择入口")
		}
		if page.err != nil {
			t.Fatal("应用商店未识别含 apps.json 和 templates 的本地宝塔目录")
		}
	}
	typeInto(t, tt, locales.DockerAppSearch(), suffix)
	tt.Frame()
	p.until(t, "本地宝塔目录导入后显示唯一应用标题", func() bool {
		b, ok := tt.Find(title)
		return ok && b.H > 0
	})

	// 记录私有父目录的归属，项目子目录须由应用在确认后创建。
	run("再次核验箱内 Docker", baotaAppTestboxCheck(host.Name, engine))
	assertUndeployed()
	owner := run("创建本次项目的私有父目录", "mkdir -m 700 -- "+q(scratch)+"\nstat -c '%d:%i:%u:%a' -- "+q(scratch))
	t.Cleanup(func() {
		if work := s.docker.compose.work; work != nil {
			work.cancel()
			p.until(t, "应用任务结束后再清理", func() bool { return s.docker.compose.work != work })
		}
		cleanupBaotaAppTestProject(t, client, host.Name, engine, project, scratch, owner)
	})

	click(ui.RoleButton, locales.DockerAppInstall())
	p.until(t, "完成模板校验并打开合成应用安装表单", func() bool {
		_, ok := tt.AccessByRole(ui.RoleTextField, baotaLiveSecretField)
		return ok && tt.HasText(locales.DockerAppInstallTitle(title))
	})
	if online && onlineHits.archive.Load() != 1 {
		t.Fatal("点安装应只获取一次选中应用的模板")
	}
	typeInto(t, tt, locales.FieldName(), project)
	typeInto(t, tt, locales.DockerCmpDirectory(), dir)
	if field, ok := tt.AccessByRole(ui.RoleTextField, baotaLiveSecretField); !ok || field.Password {
		t.Fatal("安装表单缺少合成密钥输入框，或密码未以明文显示")
	}
	typeInto(t, tt, baotaLiveSecretField, secret)
	click(ui.RoleButton, locales.DockerAppReviewDeployment())
	p.until(t, "部署预览与信任确认按钮", func() bool {
		button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerAppTrustInstall())
		return ok && !button.Disabled
	})
	if !tt.HasText(project + " · " + dir) {
		t.Fatal("部署预览未指向本次项目目录")
	}
	assertPrivate("默认部署预览")
	click(ui.RoleCheckBox, locales.DockerAppBaotaShowCompose())
	assertPrivate("展开的 Compose 预览")
	if !tt.HasText(baotaLiveImage) || !tt.HasText("127.0.0.1:"+port+":80") || !tt.HasText("baota_net") ||
		tt.HasText(locales.DockerAppBaotaRiskConfirm()) {
		t.Fatal("部署预览缺少缓存镜像、回环绑定或共享网络，或误报了高权限")
	}
	if text := strings.Join(tt.Texts(), "\n"); !strings.Contains(text, "${PROBE_SECRET}") || strings.Contains(text, "BT_SERVICE_NAME") {
		t.Fatal("Compose 预览未引用 .env 中的值，或保留了宝塔服务名占位符")
	}

	run("确认前复核箱内 Docker", baotaAppTestboxCheck(host.Name, engine))
	assertUndeployed()
	if run("安装前复核缓存镜像", engine.Line("image", "inspect", "--format", "{{.Id}}", baotaLiveImage)) != imageID {
		t.Fatal("缓存镜像在确认前发生变化")
	}
	// 用同一台箱的时钟查询这次安装窗口内的镜像事件。
	const clock = "date -u +%Y-%m-%dT%H:%M:%S.%NZ"
	since := run("取得安装前的箱内时间", clock)
	click(ui.RoleButton, locales.DockerAppTrustInstall())
	finishJob("安装合成应用", locales.DockerAppLogStart())
	until := run("取得安装后的箱内时间", clock)
	if run("检查安装期间的镜像拉取事件", engine.Line("events", "--since", since, "--until", until,
		"--filter", "type=image", "--filter", "event=pull", "--format", "{{.Action}}")) != "" {
		t.Fatal("离线安装期间发生了镜像拉取")
	}

	ids := strings.Fields(run("查找本次项目的容器", listContainers))
	if len(ids) != 1 || !monitor.ValidName(ids[0]) {
		t.Fatal("实际项目没有且仅有一个容器")
	}
	id := ids[0]
	if run("核对运行容器及镜像 ID", engine.Line("container", "inspect", "--format", "{{.Image}} {{.State.Running}}", id)) != imageID+" true" {
		t.Fatal("容器未用预先缓存的镜像运行")
	}
	if run("核对引擎的端口发布", engine.Line("container", "port", id)) != "80/tcp -> 127.0.0.1:"+port {
		t.Fatal("引擎的实际发布端口与唯一回环绑定不符")
	}
	probe := "/?probe=" + project
	body := run("从箱内请求 Nginx", "curl -q -fsS --noproxy '*' --retry 6 --retry-connrefused --retry-max-time 20 --max-time 3 "+q("http://127.0.0.1:"+port+probe))
	if !strings.Contains(body, "<title>"+title+"</title>") {
		t.Fatal("回环 HTTP 请求未取得模板随附的页面")
	}
	if run("核对模板文件、数据目录和 .env 的权限", "cd "+q(dir)+"\ntest ! -L site/index.html\ntest ! -L data\ntest ! -L .env\n"+
		"stat -c '%a' -- site/index.html data .env | tr '\\n' ' '") != "755 777 600" {
		t.Fatal("模板文件、数据目录或 .env 的权限与宝塔做法不符")
	}
	if run("核对容器挂载的数据目录", engine.Line("container", "exec", id, "sh", "-c", "touch /data/probe && ls /data")) != "probe" {
		t.Fatal("容器无法写入宝塔声明的数据目录")
	}
	expectedHash := fmt.Sprintf("%x  -", sha256.Sum256([]byte(secret+"\n")))
	if run("从容器内读取合成环境值的摘要", engine.Line("container", "exec", id, "printenv", baotaLiveEnvKey)+" | sha256sum") != expectedHash {
		t.Fatal("容器未收到含字面美元符号的完整合成值")
	}

	installedAction := func(name string) {
		t.Helper()
		p.until(t, "已安装列表显示本次项目", func() bool {
			b, ok := tt.Find(project)
			return ok && b.H > 0 && dockerAppEngineReason(s) == ""
		})
		click(ui.RoleMenuButton, locales.DockerCmpActions())
		choose(name)
	}
	if online {
		click(ui.RoleButton, locales.DockerAppOnlineManage())
		click(ui.RoleButton, locales.Delete())
		click(ui.RoleButton, locales.DockerAppOnlineDelete())
		p.until(t, "在线来源删除完成", func() bool { return !a.dockerOnline.busy && len(a.dockerOnline.rows) == 0 })
		click(ui.RoleButton, locales.Close())
		if tt.HasText(title) {
			t.Fatal("已删除来源的应用仍显示在商店")
		}
	}
	click(ui.RoleRadio, locales.DockerAppInstalled())
	installedAction(locales.DockerLogs())
	click(ui.RoleButton, locales.DockerLogs())
	finishJob("读取已安装应用日志", "GET "+probe+" ")
	installedAction(locales.DockerAppUninstall())
	if !tt.HasText(locales.DockerAppUninstallText(project)) {
		t.Fatal("卸载对话框未指向本次项目")
	}
	for _, name := range []string{locales.DockerAppRemoveData(), locales.DockerAppRemoveVolumes()} {
		if option, ok := tt.AccessByRole(ui.RoleCheckBox, name); !ok || option.Checked {
			t.Fatal("普通卸载应保留目录和数据卷")
		}
	}
	run("卸载前复核箱内 Docker", baotaAppTestboxCheck(host.Name, engine))
	click(ui.RoleButton, locales.DockerAppUninstall())
	finishJob("普通卸载", "")
	if run("检查卸载后的项目容器", listContainers) != "" || run("检查卸载后的项目网络", listNetworks) != "" {
		t.Fatal("普通卸载后项目容器或网络仍存在")
	}
	run("检查普通卸载保留目录和 Compose 文件", "test -d "+q(dir)+"\ntest -f "+q(path.Join(dir, appstore.ComposeFile)))
	p.until(t, "已安装列表移除本次项目", func() bool {
		_, visible := tt.Find(project)
		return !visible && !page.reading
	})
}

// 使用现有目录验收的配置约定，指纹取自通过本机 Docker 核验过的箱体公钥。
func dialBaotaAppTestbox(t *testing.T) (*ssh.Client, *config.Host) {
	t.Helper()
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" {
		t.Skip("宝塔实机测试需要 FINALLYSHELL_TEST_MUTATE=1")
	}
	name := os.Getenv("FINALLYSHELL_TESTBOX_NAME")
	fingerprint := os.Getenv("FINALLYSHELL_TESTBOX_HOST_KEY")
	hash, hasPrefix := strings.CutPrefix(fingerprint, "SHA256:")
	digest, digestErr := base64.RawStdEncoding.Strict().DecodeString(hash)
	if !regexp.MustCompile(`^fs-testbox-[1-9][0-9]*$`).MatchString(name) || len(name) > len("fs-testbox-")+16 ||
		!hasPrefix || digestErr != nil || len(digest) != sha256.Size {
		t.Fatal("需要独占测试箱名称和预先核验的 SHA256 主机指纹")
	}
	spec := os.Getenv("FINALLYSHELL_TEST_SSH")
	at := strings.LastIndexByte(spec, '@')
	if at < 0 {
		t.Fatal("需要独占测试箱的根账号 SSH 配置")
	}
	user, secret, _ := strings.Cut(spec[:at], ":")
	endpoint := spec[at+1:]
	addr, port, err := net.SplitHostPort(endpoint)
	n, portErr := strconv.Atoi(port)
	if user != "root" || secret == "" || err != nil || addr != "127.0.0.1" ||
		portErr != nil || n < 1024 || n > 65535 || n == 2222 || port != strconv.Itoa(n) {
		t.Fatal("仅允许根账号通过 127.0.0.1 的独占测试端口连接")
	}
	const timeout = 10 * time.Second
	conn, err := net.DialTimeout("tcp4", endpoint, timeout)
	if err != nil {
		t.Fatal("无法连接独占测试箱的回环端口")
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		t.Fatal("无法设置测试箱的 SSH 握手时限")
	}
	secured, channels, requests, err := ssh.NewClientConn(conn, endpoint, &ssh.ClientConfig{
		User: user, Auth: []ssh.AuthMethod{ssh.Password(secret)}, HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != fingerprint {
				return errors.New("测试箱主机指纹不符")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal("独占测试箱的 SSH 握手或主机指纹验证失败")
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		t.Fatal("无法解除测试箱的 SSH 握手时限")
	}
	return ssh.NewClient(secured, channels, requests), &config.Host{ID: config.NewHostID(), Name: name, Addr: addr,
		Port: n, User: user, Auth: config.AuthPassword}
}

func baotaAppTestboxCheck(name string, engine monitor.DockerCmd) string {
	q := composeShellArg
	return "test \"$(id -u)\" = 0\ntest \"$(hostname)\" = " + q(name) + "\n" +
		"test \"$(\n" + engine.LocalEngine() + ")\" = local\n" +
		"test \"$(" + engine.Line("info", "--format", "{{.Name}}") + ")\" = " + q(name) + "\n"
}

func writeBaotaAppTestCatalog(t *testing.T, title, port string) string {
	t.Helper()
	root := t.TempDir()
	templates := filepath.Join(root, "templates")
	if err := os.Mkdir(templates, 0o700); err != nil {
		t.Fatal(err)
	}
	metadata := fmt.Sprintf(`[{
  "appid": 1, "appname": "offline-probe", "appstatus": 1, "apptitle": %q,
  "appdesc": "Synthetic local Nginx probe",
  "field": [{"attr": "probe_secret", "name": %q, "type": "%s"},
    {"attr": "probe_port", "name": "Probe port", "type": "number", "default": %s}],
  "env": [{"key": "probe_secret", "type": "%s"}, {"key": "probe_port", "type": "port"},
    {"key": "app_path", "type": "path"}, {"key": "host_ip", "type": "string"}],
  "volumes": {"data": {"type": "path"}}
}]`, title, baotaLiveSecretField, "pass"+"word", port, "pass"+"word")
	if err := os.WriteFile(filepath.Join(root, "apps.json"), []byte(metadata), 0o600); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	zw := zip.NewWriter(&data)
	member, err := zw.Create("offline-probe/docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(member, `services:
  BT_SERVICE_NAME6:
    image: %s
    restart: always
    environment:
      %s: ${PROBE_SECRET}
    ports:
      - ${HOST_IP}:${PROBE_PORT}:80
    volumes:
      - ${APP_PATH}/site:/usr/share/nginx/html:ro
      - ${APP_PATH}/data:/data
    labels:
      createdBy: "bt_apps"
    networks:
      - baota_net

networks:
  baota_net:
    external: true
`, baotaLiveImage, baotaLiveEnvKey); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"offline-probe/.env":            "CONTAINER_NAME=CONTAINER_NAME\nPROBE_SECRET=VENDOR_PLACEHOLDER\nHOST_IP=127.0.0.1\nPROBE_PORT=8080\nAPP_PATH=/www/dk_project/dk_app/offline-probe\n",
		"offline-probe/site/index.html": "<!doctype html><title>" + title + "</title>\n",
	} {
		member, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templates, "offline-probe.zip"), data.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func cleanupBaotaAppTestProject(t *testing.T, client *ssh.Client, name string, engine monitor.DockerCmd, project, scratch, owner string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	script := `set -eu
project=$1
root=$2
test "$root" = "/tmp/$project"
test ! -L "$root"
test "$(cd "$root" && pwd -P)" = "$root"
test "$(stat -c '%d:%i:%u:%a' -- "$root")" = "$3"
label="label=com.docker.compose.project=$project"
containers=$(docker container ls -aq --no-trunc --filter "$label")
for id in $containers; do
  identity=$(docker container inspect --format '{{index .Config.Labels "com.docker.compose.project.working_dir"}} {{index .Config.Labels "com.docker.compose.service"}}' "$id")
  test "$identity" = "$root/project $project"
  docker container rm -f -- "$id" >/dev/null
done
networks=$(docker network ls -q --no-trunc --filter "$label")
for id in $networks; do
  identity=$(docker network inspect --format '{{.Name}} {{index .Labels "com.docker.compose.network"}}' "$id")
  test "$identity" = "${project}_default default"
  docker network rm -- "$id" >/dev/null
done
rm -rf --one-file-system -- "$root"`
	guarded := "set -e\n" + baotaAppTestboxCheck(name, engine) + "sh -c " + appstore.ShellArgs(script, "baota-live-cleanup", project, scratch, owner)
	if _, _, err := monitor.RunScript(ctx, client, guarded); err != nil {
		t.Error("未能确认归属或清理本次项目")
	}
}
