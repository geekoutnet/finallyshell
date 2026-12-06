package plugins

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"finallyshell/internal/pluginhost"
)

// tbHost runs the toolbox's scripts with the real sh on a fake server: its
// files under root (TB_ROOT), and stubs on PATH for every command that
// would change the machine running the tests, which record what they were
// asked in log.
type tbHost struct {
	t     *testing.T
	dir   string
	root  string
	env   []string
	mu    sync.Mutex
	roots map[string]bool // script's first line → run as root
}

var tbStubs = map[string]string{
	"hostname": `if [ -n "$1" ]; then echo "hostname $1" >> "$TB_LOG"; exit 0; fi; cat "$TB_ROOT/etc/hostname"`,
	// systemd's tools refuse, for the scripts' fallbacks to run.
	"hostnamectl": `exit 1`,
	"timedatectl": `exit 1`,
	"systemctl": `echo "systemctl $*" >> "$TB_LOG"
for a; do n=$a; done
case "$1" in
is-active) grep -qx "$n" "$TB_ROOT/active" 2>/dev/null ;;
list-unit-files) grep -qx "${n%.service}" "$TB_ROOT/units" 2>/dev/null && echo "$n enabled enabled" ;;
esac
exit $?`,
	"sysctl": `set_() { f="$TB_ROOT/proc/sys/$(echo "$1" | tr . /)"
  if [ "$1" = net.ipv4.tcp_congestion_control ] && ! grep -qw "$2" "$TB_ROOT/proc/sys/net/ipv4/tcp_available_congestion_control"; then exit 1; fi
  mkdir -p "$(dirname "$f")"; printf '%s\n' "$2" > "$f"; }
echo "sysctl $*" >> "$TB_LOG"
case "$1" in
-p) while IFS= read -r line; do case "$line" in '#'*|'') continue;; esac
  k=$(echo "${line%%=*}" | tr -d ' '); v=$(echo "${line#*=}" | tr -d ' '); set_ "$k" "$v"; done < "$2" ;;
-w) set_ "${2%%=*}" "${2#*=}" ;;
esac`,
	"modprobe":  `echo "modprobe $*" >> "$TB_LOG"; f="$TB_ROOT/proc/sys/net/ipv4/tcp_available_congestion_control"; echo "$(cat "$f") bbr" > "$f"`,
	"fallocate": `: > "$3"`,
	"mkswap":    `echo "mkswap $*" >> "$TB_LOG"`,
	"swapon": `[ -f "$TB_ROOT/swapon-fails" ] && exit 1
printf '%s\tfile\t262144\t0\t-2\n' "${1#$TB_ROOT}" >> "$TB_ROOT/proc/swaps"`,
	"swapoff":    `p=${1#$TB_ROOT}; awk -v p="$p" '$1 != p' "$TB_ROOT/proc/swaps" > "$TB_ROOT/swaps.tmp"; mv "$TB_ROOT/swaps.tmp" "$TB_ROOT/proc/swaps"`,
	"apt-get":    `echo "apt-get $*" >> "$TB_LOG"; [ "$1" = clean ] && rm -rf "$TB_ROOT/var/cache/apt/archives/"*; exit 0`,
	"chronyc":    `echo "chronyc $*" >> "$TB_LOG"; [ "$1" = tracking ] && echo "Reference ID    : C0A80001 (ntp)"; exit 0`,
	"journalctl": `echo "journalctl $*" >> "$TB_LOG"`,
	"docker":     `exit 1`,
	"resolvectl": `exit 1`,
	// getent resolves for the system when system-ok is there.
	"getent": `[ "$1" = ahostsv4 ] && [ -f "$TB_ROOT/system-ok" ] && echo "1.2.3.4 STREAM $2"; exit 0`,
	// dig answers as dns-ok says: "server milliseconds address" lines.
	"dig": `s=${1#@}; line=$(awk -v s="$s" '$1 == s' "$TB_ROOT/dns-ok" 2>/dev/null)
if [ -z "$line" ]; then echo ";; connection timed out; no servers could be reached"; exit 9; fi
set -- $line
printf '%s.\t300\tIN\tA\t%s\n;; Query time: %s msec\n' "$Q_NAME" "$3" "$2"`,
	"uname": `if [ "$1" = -r ]; then echo 6.1.0-test; else echo Linux; fi`,
	"sleep": `exit 0`,
}

func newTBHost(t *testing.T, stubs ...string) *tbHost {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	root := filepath.Join(dir, "root")
	os.MkdirAll(bin, 0o755)
	for name, body := range tbStubs {
		if name == "chronyc" && !slices.Contains(stubs, "chronyc") {
			continue
		}
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"etc/hostname":    "web-1\n",
		"etc/hosts":       "127.0.0.1\tlocalhost\n127.0.1.1\tweb-1\n# a comment\n10.0.0.5 db\n",
		"etc/timezone":    "Etc/UTC\n",
		"etc/resolv.conf": "search lan\nnameserver 10.0.0.1\n",
		"etc/fstab":       "UUID=abc / ext4 defaults 0 1\n/dev/sda2 none swap sw 0 0\n",
		"proc/swaps":      "Filename\tType\tSize\tUsed\tPriority\n/dev/sda2\tpartition\t1048572\t1024\t-2\n",
		"proc/meminfo":    "MemTotal:        1024000 kB\nMemAvailable:     512000 kB\n",

		"proc/sys/vm/swappiness":                             "60\n",
		"proc/sys/fs/file-max":                               "1000\n",
		"proc/sys/net/ipv4/tcp_congestion_control":           "cubic\n",
		"proc/sys/net/ipv4/tcp_available_congestion_control": "reno cubic\n",
		"proc/sys/net/core/default_qdisc":                    "fq_codel\n",
		"usr/share/zoneinfo/Asia/Shanghai":                   "TZif",
		"usr/share/zoneinfo/UTC":                             "TZif",
		"usr/share/zoneinfo/Europe/Berlin":                   "TZif",
	}
	for name, data := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"etc/cloud", "etc/systemd", "etc/sysctl.d", "tmp", "var/tmp", "var/log"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	slash := filepath.ToSlash
	h := &tbHost{t: t, dir: dir, root: root, roots: map[string]bool{}}
	h.env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"TB_ROOT="+slash(root),
		"TB_LOG="+slash(filepath.Join(dir, "log")),
	)
	return h
}

func (h *tbHost) Run(ctx context.Context, script string, root bool, output func(string)) (string, string, int, error) {
	h.mu.Lock()
	// The script's name: the last script file main.js appended.
	key := script
	if i := strings.LastIndex(script, "#!/bin/sh\n"); i >= 0 {
		key = script[i:]
	}
	if i := strings.Index(key, "\n# "); i >= 0 {
		key = strings.SplitN(key[i+3:], "\n", 2)[0]
	}
	h.roots[key] = root
	h.mu.Unlock()
	cmd := exec.CommandContext(ctx, "sh", "-s")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = h.env
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if output != nil {
		output(stdout.String())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return stdout.String(), stderr.String(), exit.ExitCode(), nil
	}
	return stdout.String(), stderr.String(), 0, err
}

func (h *tbHost) HTTPClient() *http.Client               { return http.DefaultClient }
func (h *tbHost) SecretGet(string) (string, bool, error) { return "", false, nil }
func (h *tbHost) SecretSet(string, string) error         { return nil }
func (h *tbHost) SecretDelete(string) error              { return nil }
func (h *tbHost) HostID() string                         { return "h1" }
func (h *tbHost) HostTitle() string                      { return "web-1" }
func (h *tbHost) Lang() string                           { return "zh-Hans" }
func (h *tbHost) file(name string) string {
	data, _ := os.ReadFile(filepath.Join(h.root, filepath.FromSlash(name)))
	return string(data)
}
func (h *tbHost) exists(name string) bool {
	_, err := os.Lstat(filepath.Join(h.root, filepath.FromSlash(name)))
	return err == nil
}
func (h *tbHost) write(name, data string) {
	p := filepath.Join(h.root, filepath.FromSlash(name))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		h.t.Fatal(err)
	}
}
func (h *tbHost) log() string {
	data, _ := os.ReadFile(filepath.Join(h.dir, "log"))
	return string(data)
}

func startToolbox(t *testing.T, h *tbHost) *pluginhost.Instance {
	t.Helper()
	p, err := pluginhost.Load("toolbox")
	if err != nil {
		t.Fatal(err)
	}
	store, _ := pluginhost.OpenStore(t.TempDir())
	in, err := pluginhost.Start(p, h, store.Data(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(in.Close)
	return in
}

func tbRows(t *testing.T, in *pluginhost.Instance, menu string) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, row := range rowsOf(t, call(t, in, "list", map[string]any{"menu": menu})) {
		out[pluginhost.Str(row["id"])] = row
	}
	return out
}

func tbFails(t *testing.T, in *pluginhost.Instance, action string, args map[string]any, want string) {
	t.Helper()
	_, err := in.Call(context.Background(), action, args, nil)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s(%v) = %v, want an error with %q", action, args, err, want)
	}
}

func TestToolboxSystem(t *testing.T) {
	h := newTBHost(t, "chronyc")
	h.write("etc/chrony.conf", "pool 2.debian.pool.ntp.org iburst\n")
	h.write("units", "chrony\n")
	in := startToolbox(t, h)

	rows := tbRows(t, in, "system")
	if rows["hostname"]["value"] != "web-1" || rows["timezone"]["value"] != "Etc/UTC" || rows["ntp"]["value"] != "未开启" {
		t.Fatalf("system rows: %v", rows)
	}
	if !strings.Contains(pluginhost.Str(rows["nofile"]["note"]), "1000") {
		t.Errorf("nofile: %v", rows["nofile"])
	}

	// Host name: /etc/hostname, this server's line of /etc/hosts, cloud-init.
	tbFails(t, in, "setHostname", map[string]any{"hostname": "-bad"}, "主机名")
	tbFails(t, in, "setHostname", map[string]any{"hostname": "a..b"}, "主机名")
	call(t, in, "setHostname", map[string]any{"hostname": "New-Host"})
	if h.file("etc/hostname") != "new-host\n" || !strings.Contains(h.log(), "hostname new-host") {
		t.Errorf("hostname: %q, log %q", h.file("etc/hostname"), h.log())
	}
	if got := h.file("etc/hosts"); got != "127.0.0.1\tlocalhost\n127.0.1.1 new-host\n# a comment\n10.0.0.5 db\n" {
		t.Errorf("hosts after the new name: %q", got)
	}
	if !strings.Contains(h.file("etc/cloud/cloud.cfg.d/99-finallyshell.cfg"), "preserve_hostname: true") || !h.exists("etc/hosts.finallyshell.bak") {
		t.Error("cloud-init or the hosts copy")
	}

	// Time zone: the common ones first, then the rest.
	zones, err := in.Call(context.Background(), "timezones", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	list := zones.([]any)
	if first := list[0].(map[string]any); first["value"] != "Asia/Shanghai" || !strings.Contains(pluginhost.Str(first["label"]), "北京") || len(list) != 3 {
		t.Errorf("time zones: %v", list)
	}
	tbFails(t, in, "setTimezone", map[string]any{"zone": "../../etc/passwd"}, "时区")
	tbFails(t, in, "setTimezone", map[string]any{"zone": "Mars/Base"}, "unknown time zone")
	if runtime.GOOS != "windows" { // MSYS cannot link to a missing target
		call(t, in, "setTimezone", map[string]any{"zone": "Asia/Shanghai"})
		if h.file("etc/timezone") != "Asia/Shanghai\n" {
			t.Errorf("timezone file: %q", h.file("etc/timezone"))
		}
		if target, _ := os.Readlink(filepath.Join(h.root, "etc", "localtime")); target != "/usr/share/zoneinfo/Asia/Shanghai" {
			t.Errorf("localtime → %q", target)
		}
	}

	// Time sync with chrony: a marked server line, then none.
	tbFails(t, in, "setNtp", map[string]any{"server": "a;reboot"}, "NTP")
	call(t, in, "setNtp", map[string]any{"server": "ntp.aliyun.com"})
	if got := h.file("etc/chrony.conf"); got != "pool 2.debian.pool.ntp.org iburst\n# finallyshell toolbox\nserver ntp.aliyun.com iburst\n" {
		t.Errorf("chrony.conf: %q", got)
	}
	if !strings.Contains(h.log(), "systemctl restart chrony") || !strings.Contains(h.log(), "chronyc -a makestep") {
		t.Errorf("chrony not restarted and stepped: %q", h.log())
	}
	if rows = tbRows(t, in, "system"); rows["ntp"]["server"] != "ntp.aliyun.com" {
		t.Errorf("ntp row: %v", rows["ntp"])
	}
	call(t, in, "setNtp", map[string]any{"server": ""})
	if got := h.file("etc/chrony.conf"); got != "pool 2.debian.pool.ntp.org iburst\n" {
		t.Errorf("chrony.conf without the server: %q", got)
	}

	// Open files: limits.d, systemd's default, and fs.file-max raised.
	tbFails(t, in, "setNofile", map[string]any{"limit": "100"}, "1024")
	call(t, in, "setNofile", map[string]any{"limit": "65535"})
	if got := h.file("etc/security/limits.d/99-finallyshell.conf"); got != "# finallyshell toolbox\n* soft nofile 65535\n* hard nofile 65535\nroot soft nofile 65535\nroot hard nofile 65535\n" {
		t.Errorf("limits.d: %q", got)
	}
	if !strings.Contains(h.file("etc/systemd/system.conf.d/99-finallyshell.conf"), "DefaultLimitNOFILE=65535") || h.file("proc/sys/fs/file-max") != "131070\n" {
		t.Errorf("systemd default or file-max %q", h.file("proc/sys/fs/file-max"))
	}
	if rows = tbRows(t, in, "system"); rows["nofile"]["configured"] != "65535" {
		t.Errorf("configured nofile: %v", rows["nofile"])
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	// Reading runs as the login user, changing as root.
	for script, root := range h.roots {
		switch {
		case strings.HasPrefix(script, "Reads"), strings.HasPrefix(script, "Lists"):
			if root {
				t.Errorf("%q ran as root", script)
			}
		case strings.HasPrefix(script, "Sets"), strings.HasPrefix(script, "Turns"):
			if !root {
				t.Errorf("%q did not run as root", script)
			}
		}
	}
}

func TestToolboxNetwork(t *testing.T) {
	h := newTBHost(t)
	h.write("lib/modules/6.1.0-test/kernel/net/ipv4/tcp_bbr.ko", "")
	in := startToolbox(t, h)
	rows := tbRows(t, in, "network")
	if rows["dns"] != nil || rows["hosts"]["value"] != "3 条记录" {
		t.Fatalf("network rows: %v", rows)
	}

	// hosts: read, checked, written with a copy for undo.
	form := call(t, in, "hostsForm", nil)
	content := pluginhost.Str(form["values"].(map[string]any)["content"])
	if content != h.file("etc/hosts") {
		t.Fatalf("hosts form: %q", content)
	}
	tbFails(t, in, "setHosts", map[string]any{"content": "10.0.0.9 app\n"}, "localhost")
	tbFails(t, in, "setHosts", map[string]any{"content": "127.0.0.1 localhost\nnot-an-ip app\n"}, "第 2 行")
	call(t, in, "setHosts", map[string]any{"content": content + "10.0.0.9 app api\r\n"})
	if h.file("etc/hosts") != content+"10.0.0.9 app api\n" || h.file("etc/hosts.finallyshell.bak") != content {
		t.Errorf("hosts: %q", h.file("etc/hosts"))
	}
	call(t, in, "restoreHosts", nil)
	if h.file("etc/hosts") != content || h.exists("etc/hosts.finallyshell.bak") {
		t.Errorf("hosts undone: %q", h.file("etc/hosts"))
	}

	// BBR: offered with the module, on through the toolbox's file, off.
	if rows = tbRows(t, in, "network"); rows["bbr"]["bbrCanOn"] != true || rows["bbr"]["bbrOn"] == true {
		t.Fatalf("bbr row: %v", rows["bbr"])
	}
	call(t, in, "bbrOn", nil)
	if h.file("etc/sysctl.d/99-finallyshell-bbr.conf") != "# finallyshell toolbox\nnet.core.default_qdisc = fq\nnet.ipv4.tcp_congestion_control = bbr\n" ||
		h.file("proc/sys/net/ipv4/tcp_congestion_control") != "bbr\n" || !strings.Contains(h.log(), "modprobe tcp_bbr") {
		t.Errorf("bbr on: %q", h.file("proc/sys/net/ipv4/tcp_congestion_control"))
	}
	if rows = tbRows(t, in, "network"); rows["bbr"]["bbrOn"] != true || rows["bbr"]["color"] != "success" {
		t.Errorf("bbr row on: %v", rows["bbr"])
	}
	call(t, in, "bbrOff", nil)
	if h.exists("etc/sysctl.d/99-finallyshell-bbr.conf") || h.file("proc/sys/net/ipv4/tcp_congestion_control") != "cubic\n" {
		t.Error("bbr off")
	}
}

func nameservers(h *tbHost) string {
	var out []string
	for _, line := range strings.Split(h.file("etc/resolv.conf"), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "nameserver" {
			out = append(out, f[1])
		}
	}
	return strings.Join(out, " ")
}

func TestToolboxDNS(t *testing.T) {
	h := newTBHost(t)
	h.write("dns-ok", "10.0.0.1 3 1.2.3.4\n223.5.5.5 12 1.2.3.4\n223.6.6.6 15 1.2.3.4\n119.29.29.29 30 1.2.3.4\n1.1.1.1 180 1.2.3.4\n8.8.8.8 350 1.2.3.4\nfe80::5%ens224 2 1.2.3.4\n")
	h.env = append(h.env, "Q_NAME=www.baidu.com")
	in := startToolbox(t, h)
	rows := tbRows(t, in, "dns")
	if rows["ns:10.0.0.1"]["name"] != "主要 DNS" || rows["ns:10.0.0.1"]["note"] != "未测试" || rows["ns:10.0.0.1"]["canDelete"] == true ||
		rows["add"]["addDns"] != true || rows["system"]["dnsRestorable"] == true || rows["preset:1.1.1.1"] != nil {
		t.Fatalf("dns rows: %v", rows)
	}

	// Adding: checked, tested from the server, refused when it fails.
	tbFails(t, in, "addDns", map[string]any{"preset": "custom", "server": "1.2.3", "test": true}, "IP")
	tbFails(t, in, "addDns", map[string]any{"preset": "custom", "server": "1.1.1.1;reboot", "test": true}, "IP")
	tbFails(t, in, "addDns", map[string]any{"preset": "custom", "server": "10.0.0.1", "test": true}, "已经在")
	tbFails(t, in, "addDns", map[string]any{"preset": "custom", "server": "192.0.2.53", "test": true}, "没有保存")
	if nameservers(h) != "10.0.0.1" || h.exists("etc/resolv.conf.finallyshell.bak") {
		t.Fatalf("a failed test changed resolv.conf: %q", h.file("etc/resolv.conf"))
	}
	h.write("active", "NetworkManager\n")
	call(t, in, "addDns", map[string]any{"preset": "223.5.5.5", "position": "primary", "test": true})
	if got := h.file("etc/resolv.conf"); got != "search lan\n# finallyshell toolbox\nnameserver 223.5.5.5\nnameserver 10.0.0.1\n" {
		t.Errorf("resolv.conf: %q", got)
	}
	if !strings.Contains(h.file("etc/NetworkManager/conf.d/99-finallyshell-dns.conf"), "dns=none") {
		t.Error("NetworkManager was not told to leave resolv.conf")
	}
	// A LAN IPv6 server with its interface, as BaoTa's form takes; untested.
	call(t, in, "addDns", map[string]any{"preset": "custom", "server": "fe80::5%ens224", "test": false})
	if nameservers(h) != "223.5.5.5 10.0.0.1 fe80::5%ens224" {
		t.Errorf("nameservers: %q", nameservers(h))
	}
	tbFails(t, in, "addDns", map[string]any{"preset": "custom", "server": "2001:db8::1%eth0", "test": false}, "IP")
	rows = tbRows(t, in, "dns")
	if rows["add"]["addDns"] == true || rows["ns:223.5.5.5"]["note"] == "未测试" || rows["ns:223.5.5.5"]["color"] != "success" ||
		rows["system"]["dnsRestorable"] != true || rows["ns:10.0.0.1"]["name"] != "备用 DNS 1" {
		t.Fatalf("dns rows after adding: %v", rows)
	}
	tbFails(t, in, "addDns", map[string]any{"preset": "1.1.1.1", "test": false}, "最多 3 个")

	// Testing, one and all, the system's resolver with them.
	msg := call(t, in, "testDns", rows["ns:10.0.0.1"])["msg"]
	if !strings.Contains(pluginhost.Str(msg), "3 ms · www.baidu.com → 1.2.3.4") {
		t.Errorf("test one: %v", msg)
	}
	tbFails(t, in, "testAllDns", nil, "系统解析失败")
	h.write("system-ok", "")
	if msg := call(t, in, "testAllDns", nil)["msg"]; msg != "3 个 DNS 可用；系统解析正常" {
		t.Errorf("test all: %v", msg)
	}

	// Order and deleting.
	call(t, in, "dnsUp", tbRows(t, in, "dns")["ns:fe80::5%ens224"])
	if nameservers(h) != "223.5.5.5 fe80::5%ens224 10.0.0.1" {
		t.Errorf("after up: %q", nameservers(h))
	}
	call(t, in, "dnsDelete", tbRows(t, in, "dns")["ns:fe80::5%ens224"])
	if nameservers(h) != "223.5.5.5 10.0.0.1" {
		t.Errorf("after delete: %q", nameservers(h))
	}

	// An answer from the canary, as from a transparent DNS proxy, says the
	// tests mean nothing.
	h.write("dns-ok", h.file("dns-ok")+"192.0.2.1 1 1.2.3.4\n")
	if msg := call(t, in, "testAllDns", nil)["msg"]; !strings.Contains(pluginhost.Str(msg), "劫持") {
		t.Errorf("test all with a hijack: %v", msg)
	}
	if banner, _ := call(t, in, "list", map[string]any{"menu": "dns"})["banner"].(map[string]any); !strings.Contains(pluginhost.Str(banner["text"]), "劫持") {
		t.Errorf("no hijack banner: %v", banner)
	}
	h.write("dns-ok", strings.Replace(h.file("dns-ok"), "192.0.2.1 1 1.2.3.4\n", "", 1))

	// The speed test: fastest first, those that fail last, each offered.
	tbFails(t, in, "speedTest", map[string]any{"domain": "bad domain"}, "域名")
	msg = call(t, in, "speedTest", map[string]any{"domain": "www.baidu.com"})["msg"]
	if !strings.Contains(pluginhost.Str(msg), "阿里 DNS 223.5.5.5（12 ms）") {
		t.Errorf("speed test: %v", msg)
	}
	if call(t, in, "list", map[string]any{"menu": "dns"})["banner"] != nil {
		t.Error("the hijack banner stayed once the canary was silent")
	}
	var order []string
	for _, row := range rowsOf(t, call(t, in, "list", map[string]any{"menu": "dns"})) {
		if id := pluginhost.Str(row["id"]); strings.HasPrefix(id, "preset:") {
			order = append(order, strings.TrimPrefix(id, "preset:"))
		}
	}
	if len(order) != 10 || strings.Join(order[:5], " ") != "223.5.5.5 223.6.6.6 119.29.29.29 1.1.1.1 8.8.8.8" {
		t.Errorf("preset order: %v", order)
	}
	rows = tbRows(t, in, "dns")
	if rows["preset:223.5.5.5"]["canAddPreset"] == true || rows["preset:223.5.5.5"]["canPrimary"] == true ||
		rows["preset:119.29.29.29"]["canAddPreset"] != true || rows["preset:9.9.9.9"]["canAddPreset"] == true || rows["preset:8.8.8.8"]["color"] != "warning" {
		t.Errorf("preset rows: %v %v %v", rows["preset:223.5.5.5"], rows["preset:119.29.29.29"], rows["preset:9.9.9.9"])
	}
	call(t, in, "addPreset", rows["preset:119.29.29.29"])
	call(t, in, "primaryPreset", tbRows(t, in, "dns")["preset:223.6.6.6"])
	if nameservers(h) != "223.6.6.6 223.5.5.5 10.0.0.1" {
		t.Errorf("after the presets: %q", nameservers(h))
	}

	// Setting all at once; then back to the system's own.
	tbFails(t, in, "setDns", map[string]any{"preset": "custom", "servers": "1.1.1.1 8.8.8.8 9.9.9.9 223.5.5.5", "test": false}, "3")
	tbFails(t, in, "setDns", map[string]any{"preset": "custom", "servers": "1.1.1.1 9.9.9.9", "test": true}, "9.9.9.9")
	call(t, in, "setDns", map[string]any{"preset": "custom", "servers": "1.1.1.1, 2606:4700:4700::1111", "test": false})
	if nameservers(h) != "1.1.1.1 2606:4700:4700::1111" {
		t.Errorf("set all: %q", nameservers(h))
	}
	call(t, in, "restoreDns", nil)
	if h.file("etc/resolv.conf") != "search lan\nnameserver 10.0.0.1\n" || h.exists("etc/resolv.conf.finallyshell.bak") || h.exists("etc/NetworkManager/conf.d/99-finallyshell-dns.conf") {
		t.Errorf("restored resolv.conf: %q", h.file("etc/resolv.conf"))
	}
}

func TestToolboxNoBBR(t *testing.T) {
	h := newTBHost(t)
	in := startToolbox(t, h)
	rows := tbRows(t, in, "network")
	if rows["bbr"]["bbrCanOn"] == true || !strings.Contains(pluginhost.Str(rows["bbr"]["note"]), "不支持") {
		t.Errorf("bbr row without the module: %v", rows["bbr"])
	}
	// The kernel refuses it after all: the file goes again.
	h.write("lib/modules/6.1.0-test/kernel/net/ipv4/tcp_bbr.ko", "")
	os.WriteFile(filepath.Join(h.dir, "bin", "modprobe"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
	tbFails(t, in, "bbrOn", nil, "no BBR")
	if h.exists("etc/sysctl.d/99-finallyshell-bbr.conf") {
		t.Error("the BBR file stayed after a failure")
	}
}

func TestToolboxSwap(t *testing.T) {
	h := newTBHost(t)
	in := startToolbox(t, h)
	rows := tbRows(t, in, "swap")
	add := rows["swapadd"]
	if add["suggested"] != int64(2048) && add["suggested"] != float64(2048) {
		t.Fatalf("suggested swap: %v", add)
	}
	if add["defaultPath"] != "/swapfile" || rows["swap:/dev/sda2"]["deletable"] == true {
		t.Fatalf("swap rows: %v", rows)
	}
	form := call(t, in, "swapForm", add)["values"].(map[string]any)
	if form["size"] != "2048" || form["path"] != "/swapfile" {
		t.Errorf("swap form: %v", form)
	}

	tbFails(t, in, "swapAdd", map[string]any{"size": "10", "path": "/swapfile"}, "128")
	for _, bad := range []string{"/tmp/swap", "/etc/swap", "/swap/../etc/x", "swapfile", "/var/swap file", "/dev/sda1"} {
		tbFails(t, in, "swapAdd", map[string]any{"size": "256", "path": bad}, "绝对路径")
	}

	// swapon fails: the file goes, fstab stays.
	h.write("swapon-fails", "")
	tbFails(t, in, "swapAdd", map[string]any{"size": "256", "path": "/swapfile"}, "swapon failed")
	if h.exists("swapfile") || strings.Contains(h.file("etc/fstab"), "/swapfile") {
		t.Error("a failed swap left its file or fstab line")
	}
	os.Remove(filepath.Join(h.root, "swapon-fails"))

	call(t, in, "swapAdd", map[string]any{"size": "256", "path": "/swapfile"})
	if !h.exists("swapfile") || !strings.HasSuffix(h.file("etc/fstab"), "/dev/sda2 none swap sw 0 0\n/swapfile swap swap defaults 0 0\n") {
		t.Errorf("fstab: %q", h.file("etc/fstab"))
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(filepath.Join(h.root, "swapfile")); info.Mode().Perm() != 0o600 {
			t.Errorf("swap file mode %v", info.Mode())
		}
	}
	tbFails(t, in, "swapAdd", map[string]any{"size": "256", "path": "/swapfile"}, "exists")
	rows = tbRows(t, in, "swap")
	if rows["swap:/swapfile"]["deletable"] != true || rows["swapadd"]["defaultPath"] != "/swapfile2" {
		t.Fatalf("swap rows after adding: %v", rows)
	}

	call(t, in, "swapDelete", rows["swap:/swapfile"])
	if h.exists("swapfile") || strings.Contains(h.file("etc/fstab"), "/swapfile") || strings.Contains(h.file("proc/swaps"), "/swapfile") {
		t.Error("the swap file was not removed")
	}
	tbFails(t, in, "swapDelete", map[string]any{"path": "/dev/sda2"}, "绝对路径")

	tbFails(t, in, "setSwappiness", map[string]any{"value": "101"}, "100")
	call(t, in, "setSwappiness", map[string]any{"value": "10"})
	if h.file("etc/sysctl.d/99-finallyshell-swap.conf") != "# finallyshell toolbox\nvm.swappiness = 10\n" || h.file("proc/sys/vm/swappiness") != "10\n" {
		t.Error("swappiness")
	}
}

func TestToolboxClean(t *testing.T) {
	h := newTBHost(t)
	old := time.Now().Add(-20 * 24 * time.Hour)
	for name, data := range map[string]string{
		"var/cache/apt/archives/nginx.deb":   strings.Repeat("x", 8192),
		"var/log/syslog":                     "now\n",
		"var/log/syslog.1":                   strings.Repeat("y", 4096),
		"var/log/nginx/access.log.2.gz":      "gz",
		"var/log/messages-20241201":          "dated",
		"var/log/journal/abc/system.journal": "j",
		"tmp/old.bin":                        "old",
		"tmp/new.bin":                        "new",
		"tmp/systemd-private-1/tmp/x":        "private",
		"var/tmp/stale":                      "stale",
	} {
		h.write(name, data)
	}
	for _, name := range []string{"tmp/old.bin", "tmp/systemd-private-1/tmp/x", "var/tmp/stale"} {
		os.Chtimes(filepath.Join(h.root, filepath.FromSlash(name)), old, old)
	}
	in := startToolbox(t, h)
	rows := tbRows(t, in, "clean")
	// NTFS here refreshes a file's access time as find lists it, so the
	// files untouched for ten days are not, after the first look.
	tmpOK := runtime.GOOS == "windows" || strings.Contains(pluginhost.Str(rows["tmp"]["value"]), "2 个文件")
	if !strings.Contains(pluginhost.Str(rows["logs"]["value"]), "3 个文件") || !tmpOK ||
		rows["pkg"]["cleanable"] != true || rows["all"]["cleanable"] != true || rows["docker"] != nil {
		t.Fatalf("clean rows: %v", rows)
	}
	tbFails(t, in, "clean", map[string]any{"id": "everything"}, "未知")

	msg := call(t, in, "clean", rows["logs"])["msg"]
	if !strings.Contains(pluginhost.Str(msg), "释放了") {
		t.Errorf("clean logs: %v", msg)
	}
	for name, want := range map[string]bool{
		"var/log/syslog": true, "var/log/syslog.1": false, "var/log/nginx/access.log.2.gz": false,
		"var/log/messages-20241201": false, "var/log/journal/abc/system.journal": true,
	} {
		if h.exists(name) != want {
			t.Errorf("%s exists: %v", name, !want)
		}
	}
	call(t, in, "clean", rows["all"])
	for name, want := range map[string]bool{
		"tmp/old.bin": false, "tmp/new.bin": true, "tmp/systemd-private-1/tmp/x": true, "var/tmp/stale": false,
		"var/cache/apt/archives/nginx.deb": false,
	} {
		// NTFS here refreshes a file's access time as find lists it, so the
		// files untouched for ten days are not, after the first look.
		if runtime.GOOS == "windows" && strings.Contains(name, "tmp/") {
			continue
		}
		if h.exists(name) != want {
			t.Errorf("%s exists: %v", name, !want)
		}
	}
	if !strings.Contains(h.log(), "journalctl --vacuum-size=200M") || !strings.Contains(h.log(), "apt-get clean") {
		t.Errorf("log: %q", h.log())
	}
}
