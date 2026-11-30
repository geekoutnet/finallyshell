package subscription

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/url"
	"strings"
	"testing"
)

const sampleUUID = "9d07fb71-5900-42dc-b6b4-89fd91542ab0"

func TestParseLinks(t *testing.T) {
	ssUser := base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:demo:credential"))
	ssLegacy := base64.StdEncoding.EncodeToString([]byte("aes-128-gcm:demo@credential@[2001:db8::1]:8443"))
	vmess := func(fields map[string]any) string {
		base := map[string]any{"v": "2", "ps": "演示", "add": "edge.invalid", "port": "443", "id": sampleUUID, "aid": "0"}
		maps.Copy(base, fields)
		data, err := json.Marshal(base)
		if err != nil {
			t.Fatal("cannot encode VMess fixture")
		}
		return "vmess://" + base64.RawStdEncoding.EncodeToString(data)
	}
	tests := []struct {
		label, link, name, kind, host string
		port                          int
		fields                        map[string]any
	}{
		{
			"ss sip002", "ss://" + ssUser + "@edge.invalid:443/?plugin=" + url.QueryEscape("obfs-local;obfs=tls;obfs-host=front.invalid") + "#ss+node", "ss+node", "ss", "edge.invalid", 443,
			map[string]any{"cipher": "aes-128-gcm", "password": "demo:credential", "plugin": "obfs", "plugin-opts": map[string]any{"mode": "tls", "host": "front.invalid"}},
		},
		{
			"ss plain escaped userinfo", "ss://" + url.UserPassword("aes-128-gcm", "demo@credential").String() + "@edge.invalid:443/?plugin=" + url.QueryEscape("v2ray-plugin;mode=websocket;host=front.invalid;path=/demo;tls;mux=0"), "ss edge.invalid:443", "ss", "edge.invalid", 443,
			map[string]any{"cipher": "aes-128-gcm", "password": "demo@credential", "plugin": "v2ray-plugin", "plugin-opts": map[string]any{"mode": "websocket", "host": "front.invalid", "path": "/demo", "tls": true, "mux": false}},
		},
		{
			"ss legacy ipv6", "ss://" + ssLegacy, "ss [2001:db8::1]:8443", "ss", "2001:db8::1", 8443,
			map[string]any{"cipher": "aes-128-gcm", "password": "demo@credential"},
		},
		{
			"vmess tcp", vmess(map[string]any{"net": "tcp", "type": "none", "aid": 4, "port": 443, "scy": "aes-128-gcm"}), "演示", "vmess", "edge.invalid", 443,
			map[string]any{"uuid": sampleUUID, "alterId": 4, "cipher": "aes-128-gcm", "network": "tcp"},
		},
		{
			"vmess ws", vmess(map[string]any{"net": "ws", "type": "none", "host": "front.invalid", "path": "/ws", "tls": "tls", "sni": "tls.invalid", "alpn": "h2,http/1.1", "fp": "chrome"}), "演示", "vmess", "edge.invalid", 443,
			map[string]any{"uuid": sampleUUID, "alterId": 0, "cipher": "auto", "network": "ws", "ws-opts": map[string]any{"path": "/ws", "headers": map[string]string{"Host": "front.invalid"}}, "tls": true, "servername": "tls.invalid", "alpn": []string{"h2", "http/1.1"}, "client-fingerprint": "chrome"},
		},
		{
			"vmess grpc", vmess(map[string]any{"net": "grpc", "type": "gun", "path": "demo"}), "演示", "vmess", "edge.invalid", 443,
			map[string]any{"network": "grpc", "grpc-opts": map[string]any{"grpc-service-name": "demo"}},
		},
		{
			"vmess h2", vmess(map[string]any{"net": "h2", "path": "/demo", "host": "front.invalid,alt.invalid"}), "演示", "vmess", "edge.invalid", 443,
			map[string]any{"network": "h2", "h2-opts": map[string]any{"path": "/demo", "host": []string{"front.invalid", "alt.invalid"}}},
		},
		{
			"vmess http header", vmess(map[string]any{"net": "tcp", "type": "http", "path": "/demo", "host": "front.invalid"}), "演示", "vmess", "edge.invalid", 443,
			map[string]any{"network": "http", "http-opts": map[string]any{"path": []string{"/demo"}, "headers": map[string][]string{"Host": {"front.invalid"}}}},
		},
		{
			"vless reality", "vless://" + sampleUUID + "@edge.invalid:443?type=tcp&encryption=none&flow=xtls-rprx-vision&security=reality&pbk=l44pUXObOoJGFzHdVxX6_Dtw-ZSDxV_EKMEgpa6MZGE&sid=beef&sni=front.invalid&fp=chrome#%E6%BC%94%E7%A4%BA", "演示", "vless", "edge.invalid", 443,
			map[string]any{"uuid": sampleUUID, "encryption": "none", "flow": "xtls-rprx-vision", "network": "tcp", "tls": true, "servername": "front.invalid", "client-fingerprint": "chrome", "reality-opts": map[string]any{"public-key": "l44pUXObOoJGFzHdVxX6_Dtw-ZSDxV_EKMEgpa6MZGE", "short-id": "beef"}},
		},
		{
			"vless reality default fingerprint", "vless://" + sampleUUID + "@edge.invalid:443?security=reality&pbk=l44pUXObOoJGFzHdVxX6_Dtw-ZSDxV_EKMEgpa6MZGE&sni=front.invalid#node", "node", "vless", "edge.invalid", 443,
			map[string]any{"tls": true, "client-fingerprint": "chrome"},
		},
		{
			"vless ws tls", "vless://" + sampleUUID + "@edge.invalid:443?type=ws&path=%2Fdemo&host=front.invalid&security=tls&alpn=h2#node", "node", "vless", "edge.invalid", 443,
			map[string]any{"network": "ws", "ws-opts": map[string]any{"path": "/demo", "headers": map[string]string{"Host": "front.invalid"}}, "tls": true, "alpn": []string{"h2"}},
		},
		{
			"vless grpc", "vless://" + sampleUUID + "@edge.invalid:443?type=grpc&serviceName=demo#node", "node", "vless", "edge.invalid", 443,
			map[string]any{"network": "grpc", "grpc-opts": map[string]any{"grpc-service-name": "demo"}},
		},
		{
			"vless h2", "vless://" + sampleUUID + "@edge.invalid:443?type=h2&host=front.invalid&path=/demo#node", "node", "vless", "edge.invalid", 443,
			map[string]any{"network": "h2", "h2-opts": map[string]any{"path": "/demo", "host": []string{"front.invalid"}}},
		},
		{
			"vless xhttp", "vless://" + sampleUUID + "@edge.invalid:443?type=xhttp&path=%2Fdemo&host=front.invalid&mode=packet-up#node", "node", "vless", "edge.invalid", 443,
			map[string]any{"network": "xhttp", "xhttp-opts": map[string]any{"path": "/demo", "host": "front.invalid", "mode": "packet-up"}},
		},
		{
			"trojan ws", "trojan://demo%3Acredential@edge.invalid:443?type=ws&host=front.invalid&path=%2Fws&sni=tls.invalid&alpn=h2&fp=firefox&allowInsecure=1#node", "node", "trojan", "edge.invalid", 443,
			map[string]any{"password": "demo:credential", "network": "ws", "ws-opts": map[string]any{"path": "/ws", "headers": map[string]string{"Host": "front.invalid"}}, "sni": "tls.invalid", "alpn": []string{"h2"}, "client-fingerprint": "firefox", "skip-cert-verify": true},
		},
		{
			"trojan grpc", "trojan://demo@edge.invalid:443?type=grpc&serviceName=demo#node", "node", "trojan", "edge.invalid", 443,
			map[string]any{"network": "grpc", "grpc-opts": map[string]any{"grpc-service-name": "demo"}},
		},
		{
			"hysteria2", "hysteria2://" + url.UserPassword("demo", "credential").String() + "@edge.invalid:443/?" + (url.Values{
				"sni": {"tls.invalid"}, "obfs": {"salamander"}, "obfs-password": {"demo-obfs"}, "insecure": {"1"}, "up": {"20"}, "down": {"100 Mbps"},
			}).Encode() + "#node", "node", "hysteria2", "edge.invalid", 443,
			map[string]any{"password": "demo:credential", "sni": "tls.invalid", "obfs": "salamander", "obfs-password": "demo-obfs", "skip-cert-verify": true, "up": "20 Mbps", "down": "100 Mbps"},
		},
		{
			"hy2 alias", "hy2://demo@edge.invalid:8443/#node", "node", "hysteria2", "edge.invalid", 8443,
			map[string]any{"password": "demo"},
		},
		{
			"tuic", "tuic://" + sampleUUID + ":demo%2Bcredential@edge.invalid:443?congestion_control=bbr&alpn=h3&sni=tls.invalid&udp_relay_mode=native#node", "node", "tuic", "edge.invalid", 443,
			map[string]any{"uuid": sampleUUID, "password": "demo+credential", "congestion-controller": "bbr", "udp-relay-mode": "native", "alpn": []string{"h3"}, "sni": "tls.invalid"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.label, func(t *testing.T) {
			entry := parseTestEntry(t, tc.link)
			if !entry.OK() || entry.Name != tc.name || entry.Type != tc.kind || entry.Server != tc.host || entry.Port != tc.port || entry.Fingerprint == "" {
				t.Fatal("invalid node or incorrect preview metadata")
			}
			assertProxyFields(t, entry.Proxy, tc.fields)
			checkPinnedKernel(t, entry)
		})
	}
}

func TestParseLinkProblems(t *testing.T) {
	xhttpExtra := (url.Values{"type": {"xhttp"}, "extra": {`{"headers":{"Host":"front.invalid"},"noGRPCHeader":true}`}}).Encode()
	tests := []struct{ label, link, problem string }{
		{"scheme", "vmess-xxx://do-not-print@edge.invalid:443", "unsupported scheme vmess-xxx"},
		{"ss credential", "ss://aes-128-gcm:@edge.invalid:443", "missing password"},
		{"ss plugin", "ss://aes-128-gcm:do-not-print@edge.invalid:443/?plugin=unknown", "plugin"},
		{"ss plugin mode", "ss://aes-128-gcm:do-not-print@edge.invalid:443/?plugin=obfs-local", "mode"},
		{"vmess base64", "vmess://do-not-print", "VMess"},
		{"vless uuid", "vless://edge.invalid:443", "missing uuid"},
		{"vless reality key", "vless://do-not-print@edge.invalid:443?security=reality", "public key"},
		{"vless reality disables fingerprint", "vless://" + sampleUUID + "@edge.invalid:443?security=reality&pbk=l44pUXObOoJGFzHdVxX6_Dtw-ZSDxV_EKMEgpa6MZGE&fp=none", "fingerprint"},
		{"vless transport", "vless://do-not-print@edge.invalid:443?type=kcp", "transport"},
		{"vless unmapped xhttp extra", "vless://" + sampleUUID + "@edge.invalid:443?" + xhttpExtra, "extra"},
		{"vless unmapped TCP header", "vless://" + sampleUUID + "@edge.invalid:443?type=tcp&headerType=http", "headerType"},
		{"vless multimode grpc", "vless://" + sampleUUID + "@edge.invalid:443?type=grpc&mode=multi", "mode"},
		{"trojan password", "trojan://edge.invalid:443", "missing password"},
		{"trojan port", "trojan://do-not-print@edge.invalid:65536", "port"},
		{"hy2 password", "hy2://edge.invalid:443", "missing password"},
		{"hy2 obfs password", "hy2://do-not-print@edge.invalid:443?obfs=salamander", "obfs password"},
		{"tuic password", "tuic://do-not-print@edge.invalid:443", "missing password"},
		{"invalid escape", "trojan://do-not-print@edge.invalid:443?path=%xx", "query"},
		{"vmess direct URL", "vmess://do-not-print@edge.invalid:443?type=ws", "VMess"},
	}
	for _, tc := range tests {
		t.Run(tc.label, func(t *testing.T) {
			entry := parseTestEntry(t, tc.link)
			assertProblem(t, entry, tc.problem)
		})
	}
}

func TestParseLinkLists(t *testing.T) {
	const name = "节点😀a"
	plain := "\r\ntrojan://demo@edge.invalid:443#" + name + "\r\n \r\ntrojan://demo@alt.invalid:443#" + name + "\r\n"
	for _, tc := range []struct {
		label string
		input string
	}{
		{"plain with BOM", "\ufeff" + plain},
		{"standard padded", base64.StdEncoding.EncodeToString([]byte(plain))},
		{"standard raw", base64.RawStdEncoding.EncodeToString([]byte(plain))},
		{"url padded", base64.URLEncoding.EncodeToString([]byte(plain))},
		{"url raw", base64.RawURLEncoding.EncodeToString([]byte(plain))},
	} {
		t.Run(tc.label, func(t *testing.T) {
			result := mustParse(t, tc.input, FormatLinks, 2)
			if result.Entries[0].Name != name || result.Entries[1].Name != name || result.Entries[0].Fingerprint == result.Entries[1].Fingerprint {
				t.Fatal("repeated names or distinct identities were lost")
			}
		})
	}
	result := mustParse(t, plain+"do-not-print\n", FormatLinks, 3)
	assertProblem(t, result.Entries[2], "invalid share link")
}

func TestParseClash(t *testing.T) {
	result := mustParse(t, `
mixed-port: 7890
tun: {enable: true}
dns: {enable: true}
proxies:
  - name: repeat
    type: hysteria2
    server: edge.invalid
    port: 8443
    password: demo
    obfs: salamander
    obfs-password: demo-obfs
  - {name: repeat, type: trojan, server: alt.invalid, port: "443", password: demo, ws-opts: {headers: {Host: front.invalid}}}
  - missing-map
proxy-providers:
  z: {type: http, url: https://two.invalid/feed}
  a: {type: http, url: https://one.invalid/feed}
  local: {type: file, path: do-not-print}
  malformed: {type: http, url: do-not-print}
`, FormatClash, 5)
	a, b := result.Entries[0], result.Entries[1]
	if !a.OK() || !b.OK() || a.Name != "repeat" || b.Name != "repeat" || a.Port != 8443 || b.Port != 443 {
		t.Fatal("incorrect Clash nodes")
	}
	assertProxyFields(t, a.Proxy, map[string]any{"obfs": "salamander", "obfs-password": "demo-obfs"})
	assertProxyFields(t, b.Proxy, map[string]any{"port": "443", "ws-opts": map[string]any{"headers": map[string]string{"Host": "front.invalid"}}})
	checkPinnedKernel(t, a)
	checkPinnedKernel(t, b)
	for _, field := range []string{"name", "mixed-port", "dns", "tun"} {
		if _, ok := a.Proxy[field]; ok {
			t.Errorf("unexpected proxy field %s", field)
		}
	}
	assertProblem(t, result.Entries[2], "proxy map")
	assertProblem(t, result.Entries[3], "file")
	assertProblem(t, result.Entries[4], "provider URL")
	if len(result.Providers) != 2 || result.Providers[0] != "https://one.invalid/feed" || result.Providers[1] != "https://two.invalid/feed" {
		t.Fatal("wrong HTTP providers or provider order")
	}
	mustParse(t, "proxies: []", FormatClash, 0)
	providers := mustParse(t, "proxy-providers: {a: {type: http, url: 'https://one.invalid/feed'}}", FormatClash, 0)
	if len(providers.Providers) != 1 {
		t.Fatal("provider-only document lost its provider")
	}
}

func TestParseClashAliases(t *testing.T) {
	result := mustParse(t, `
node: &node
  name: repeat
  type: trojan
  server: edge.invalid
  port: 443
  password: demo
proxies: [*node, *node]
`, FormatClash, 2)
	for _, node := range result.Entries {
		if node.Name != "repeat" || !node.OK() {
			t.Fatal("extracting one node affected another alias of the same node")
		}
	}
}

func TestParseUnrecognized(t *testing.T) {
	for _, input := range []string{"", "<html>do-not-print</html>", "{\"outbounds\":{}}", "outbounds: []", "proxies: [unterminated", "proxies: wrong-shape", "proxies: []\nproxy-providers: [wrong-shape]"} {
		result, err := Parse([]byte(input))
		if err == nil || result != nil || strings.Contains(err.Error(), "do-not-print") {
			t.Error("unrecognized or malformed subscription must fail with a safe error")
		}
	}
}

func parseTestEntry(t *testing.T, link string) *Entry {
	t.Helper()
	return mustParse(t, link, FormatLinks, 1).Entries[0]
}

func mustParse(t *testing.T, data string, format Format, count int) *Result {
	t.Helper()
	result, err := Parse([]byte(data))
	if err != nil || result == nil {
		t.Fatal("parse failed")
	}
	if result.Format != format || len(result.Entries) != count {
		t.Fatalf("wrong format or entry count: format %q, count %d", result.Format, len(result.Entries))
	}
	return result
}

func assertProxyFields(t *testing.T, proxy, want map[string]any) {
	t.Helper()
	for key, expected := range want {
		got, exists := proxy[key]
		a, errA := json.Marshal(got)
		b, errB := json.Marshal(expected)
		if !exists || errA != nil || errB != nil || string(a) != string(b) {
			t.Errorf("missing or incorrect proxy field %s", key)
		}
	}
}

func assertProblem(t *testing.T, entry *Entry, want string) {
	t.Helper()
	if entry.OK() || entry.Proxy != nil || entry.Fingerprint != "" || !strings.Contains(entry.Problem, want) || strings.Contains(entry.Problem, "do-not-print") || strings.Contains(entry.Problem, "://") {
		t.Errorf("want a safe problem identifying %q and no converted proxy", want)
	}
}
