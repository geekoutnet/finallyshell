package subscription

import (
	"strings"
	"testing"
)

func TestParseXrayOutbounds(t *testing.T) {
	result := mustParse(t, `{
  "proxies": [],
  "outbounds": [
    {"tag":"vless","protocol":"vless","settings":{"vnext":[{"address":"edge.invalid","port":443,"users":[{"id":"`+sampleUUID+`","encryption":"none","flow":"xtls-rprx-vision","level":0,"email":"demo@example.invalid"}]}]},"streamSettings":{"network":"raw","security":"reality","realitySettings":{"serverName":"front.invalid","fingerprint":"chrome","publicKey":"l44pUXObOoJGFzHdVxX6_Dtw-ZSDxV_EKMEgpa6MZGE","shortId":"b3"}}},
    {"tag":"vmess","protocol":"vmess","settings":{"vnext":[{"address":"edge.invalid","port":443,"users":[{"id":"`+sampleUUID+`","alterId":0,"security":"aes-128-gcm"}]}]},"streamSettings":{"network":"ws","security":"tls","tlsSettings":{"serverName":"tls.invalid","allowInsecure":true,"alpn":["http/1.1"],"fingerprint":"firefox"},"wsSettings":{"host":"front.invalid","path":"/ws?ed=2048","headers":{"User-Agent":"demo"}}}},
    {"protocol":"trojan","settings":{"servers":[{"address":"edge.invalid","port":8443,"password":"demo"}]},"streamSettings":{"network":"grpc","security":"tls","tlsSettings":{"serverName":"tls.invalid"},"grpcSettings":{"serviceName":"demo"}}},
    {"tag":"ss","protocol":"shadowsocks","settings":{"servers":[{"address":"edge.invalid","port":8388,"password":"demo","method":"aes-128-gcm"}]}},
    {"tag":"socks","protocol":"socks","settings":{"servers":[{"address":"edge.invalid","port":1080,"users":[{"user":"demo-user","pass":"demo"}]}]}},
    {"tag":"http","protocol":"http","settings":{"servers":[{"address":"edge.invalid","port":8080,"users":[{"user":"demo-user","pass":"demo"}]}],"headers":{"X-Test":"demonstration"}},"streamSettings":{"security":"tls","tlsSettings":{"serverName":"tls.invalid","allowInsecure":false}}},
    {"tag":"xhttp","protocol":"vless","settings":{"address":"edge.invalid","port":443,"id":"`+sampleUUID+`","encryption":"none"},"streamSettings":{"network":"splithttp","security":"tls","splithttpSettings":{"host":"front.invalid","path":"/demo","mode":"packet-up","headers":{"X-Test":"demonstration"},"xPaddingBytes":"100-1000"}}},
    {"protocol":"freedom"}, {"protocol":"blackhole"}, {"protocol":"dns"}
  ]
}`, FormatXray, 7)
	tests := []struct {
		name, kind string
		port       int
		fields     map[string]any
	}{
		{"vless", "vless", 443, map[string]any{"uuid": sampleUUID, "encryption": "none", "flow": "xtls-rprx-vision", "network": "tcp", "tls": true, "servername": "front.invalid", "client-fingerprint": "chrome", "reality-opts": map[string]any{"public-key": "l44pUXObOoJGFzHdVxX6_Dtw-ZSDxV_EKMEgpa6MZGE", "short-id": "b3"}}},
		{"vmess", "vmess", 443, map[string]any{"uuid": sampleUUID, "cipher": "aes-128-gcm", "alterId": 0, "tls": true, "servername": "tls.invalid", "client-fingerprint": "firefox", "skip-cert-verify": true, "alpn": []string{"http/1.1"}, "network": "ws", "ws-opts": map[string]any{"path": "/ws", "max-early-data": 2048, "early-data-header-name": "Sec-WebSocket-Protocol", "headers": map[string]string{"Host": "front.invalid", "User-Agent": "demo"}}}},
		{"trojan edge.invalid:8443", "trojan", 8443, map[string]any{"password": "demo", "sni": "tls.invalid", "network": "grpc", "grpc-opts": map[string]any{"grpc-service-name": "demo"}}},
		{"ss", "ss", 8388, map[string]any{"cipher": "aes-128-gcm", "password": "demo"}},
		{"socks", "socks5", 1080, map[string]any{"username": "demo-user", "password": "demo"}},
		{"http", "http", 8080, map[string]any{"username": "demo-user", "password": "demo", "headers": map[string]string{"X-Test": "demonstration"}, "tls": true, "sni": "tls.invalid", "skip-cert-verify": false}},
		{"xhttp", "vless", 443, map[string]any{"uuid": sampleUUID, "tls": true, "network": "xhttp", "xhttp-opts": map[string]any{"path": "/demo", "host": "front.invalid", "mode": "packet-up", "headers": map[string]string{"X-Test": "demonstration"}, "x-padding-bytes": "100-1000"}}},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			entry := result.Entries[i]
			if !entry.OK() || entry.Name != tc.name || entry.Type != tc.kind || entry.Server != "edge.invalid" || entry.Port != tc.port || entry.Fingerprint == "" {
				t.Fatal("invalid node or incorrect preview metadata")
			}
			assertProxyFields(t, entry.Proxy, tc.fields)
			checkPinnedKernel(t, entry)
		})
	}
}

func TestParseXrayProblems(t *testing.T) {
	settings := `"settings":{"vnext":[{"address":"edge.invalid","port":443,"users":[{"id":"` + sampleUUID + `","encryption":"none"}]}]}`
	tests := []struct{ label, outbound, problem string }{
		{"proxy chain", settings + `,"proxySettings":{"tag":"do-not-print"}`, "proxySettings"},
		{"dialer chain", settings + `,"streamSettings":{"sockopt":{"dialerProxy":"do-not-print"}}`, "dialerProxy"},
		{"mux", settings + `,"mux":{"enabled":true,"concurrency":8}`, "mux"},
		{"bind", settings + `,"sendThrough":"192.0.2.1"`, "sendThrough"},
		{"fragment", `"settings":{"fragment":{"packets":"tlshello"}}`, "fragment"},
		{"network name", settings + `,"streamSettings":{"network":"do-not-print"}`, "network"},
		{"ignored transport options", settings + `,"streamSettings":{"wsSettings":{"path":"/secret"}}`, "wsSettings"},
		{"tcp header", settings + `,"streamSettings":{"tcpSettings":{"header":{"type":"http"}}}`, "header"},
		{"websocket alias", settings + `,"streamSettings":{"network":"websocket","wsSettings":{"path":"/ws","heartbeatPeriod":5}}`, "heartbeatPeriod"},
		{"obsolete HTTP2 method", settings + `,"streamSettings":{"network":"http","security":"tls","httpSettings":{"method":"POST"}}`, "method"},
		{"obsolete HTTP2 headers", settings + `,"streamSettings":{"network":"h2","security":"tls","httpSettings":{"headers":{"X-Demo":"demo"}}}`, "headers"},
		{"incompatible WebSocket ALPN", settings + `,"streamSettings":{"network":"ws","security":"tls","tlsSettings":{"alpn":["h2"]}}`, "alpn"},
		{"socket fragment", settings + `,"streamSettings":{"sockopt":{"fragment":{"length":"10-20"}}}`, "fragment"},
		{"multimode grpc", settings + `,"streamSettings":{"network":"grpc","grpcSettings":{"serviceName":"demo","multiMode":true}}`, "multiMode"},
		{"grpc authority", settings + `,"streamSettings":{"network":"grpc","grpcSettings":{"serviceName":"demo","authority":"front.invalid:443"}}`, "authority"},
		{"reality spider", settings + `,"streamSettings":{"security":"reality","realitySettings":{"publicKey":"demo","spiderX":"/custom"}}`, "spiderX"},
		{"unknown TLS fingerprint", settings + `,"streamSettings":{"security":"tls","tlsSettings":{"fingerprint":"do-not-print"}}`, "fingerprint"},
		{"tls certificates", settings + `,"streamSettings":{"security":"tls","tlsSettings":{"certificates":[{"key":"do-not-print"}]}}`, "certificates"},
		{"xhttp download config", settings + `,"streamSettings":{"network":"xhttp","xhttpSettings":{"extra":{"downloadSettings":{"address":"alt.invalid"}}}}`, "downloadSettings"},
		{"multiple servers", `"settings":{"vnext":[{},{}]}`, "vnext"},
		{"multiple users", `"settings":{"vnext":[{"address":"edge.invalid","port":443,"users":[{},{}]}]}`, "users"},
		{"routing options", `"settings":{"vnext":[{"address":"edge.invalid","port":443,"users":[{"id":"` + sampleUUID + `","flow":{"invalid":"do-not-print"}}]}]}`, "flow"},
		{"unknown field name", settings + `,"streamSettings":{"do-not-print":true}`, "unsupported field"},
	}
	for _, tc := range tests {
		t.Run(tc.label, func(t *testing.T) {
			result := mustParse(t, `{"outbounds":[{"tag":"node","protocol":"vless",`+tc.outbound+`}]}`, FormatXray, 1)
			assertProblem(t, result.Entries[0], tc.problem)
		})
	}
	result := mustParse(t, `{"outbounds":[{"protocol":"do-not-print"},null,42]}`, FormatXray, 3)
	for _, entry := range result.Entries {
		if invalid := entry.OK() || strings.Contains(entry.Problem, "do-not-print"); invalid {
			t.Error("invalid outbound was converted or its value was exposed")
		}
	}
}

func TestParseXrayLegacyHTTP2(t *testing.T) {
	result := mustParse(t, `{"outbounds":[{"protocol":"vmess","settings":{"vnext":[{"address":"edge.invalid","port":443,"users":[{"id":"`+sampleUUID+`"}]}]},"streamSettings":{"network":"http","security":"tls","httpSettings":{"host":["front.invalid"],"path":"demo","method":"PUT"}}},{"protocol":"vless","settings":{"address":"edge.invalid","port":443,"id":"`+sampleUUID+`","encryption":"none"},"streamSettings":{"network":"h2","security":"tls","httpSettings":{}}}]}`, FormatXray, 2)
	assertProxyFields(t, result.Entries[0].Proxy, map[string]any{"network": "h2", "h2-opts": map[string]any{"host": []string{"front.invalid"}, "path": "/demo"}})
	assertProxyFields(t, result.Entries[1].Proxy, map[string]any{"network": "h2", "h2-opts": map[string]any{"host": []string{"edge.invalid"}, "path": "/"}})
	checkPinnedKernel(t, result.Entries[0])
	checkPinnedKernel(t, result.Entries[1])
}
