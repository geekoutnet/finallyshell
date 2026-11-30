package subscription

import (
	"encoding/json"
	"net"
	"net/url"
	"strconv"
	"strings"
)

func parseLink(line string) *Entry {
	scheme, body, ok := splitShareLink(line)
	if !ok {
		return &Entry{Problem: "invalid share link"}
	}
	switch scheme {
	case "ss":
		return parseSSLink(body)
	case "vmess":
		return parseVMessLink(body)
	case "vless", "trojan", "hysteria2", "hy2", "tuic":
		return parseURILink(scheme, body)
	default:
		if len(scheme) <= 24 {
			return &Entry{Problem: "unsupported scheme " + scheme}
		}
		return &Entry{Problem: "unsupported scheme"}
	}
}

func parseSSLink(body string) *Entry {
	body, fragment, _ := strings.Cut(body, "#")
	name, err := url.PathUnescape(fragment)
	if err != nil {
		return &Entry{Problem: "invalid Shadowsocks name"}
	}
	authority, rawQuery, _ := strings.Cut(body, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return &Entry{Name: name, Problem: "invalid Shadowsocks query"}
	}
	authority = strings.TrimSuffix(authority, "/")
	legacy := !strings.Contains(authority, "@")
	if legacy {
		authority = string(decodeBase64(authority))
	}
	at := strings.LastIndexByte(authority, '@')
	if at < 0 {
		return &Entry{Name: name, Problem: "invalid Shadowsocks credentials or endpoint"}
	}
	user := authority[:at]
	// Legacy links already contain decoded credentials, including literal percent signs.
	if !legacy {
		user, err = url.PathUnescape(user)
		if err != nil {
			return &Entry{Name: name, Problem: "invalid Shadowsocks credentials"}
		}
		if !strings.Contains(user, ":") {
			user = string(decodeBase64(user))
			if !strings.Contains(user, ":") {
				return &Entry{Name: name, Problem: "invalid Shadowsocks credentials"}
			}
		}
	}
	cipher, password, _ := strings.Cut(user, ":")
	switch {
	case cipher == "":
		return &Entry{Name: name, Problem: "missing cipher"}
	case password == "":
		return &Entry{Name: name, Problem: "missing password"}
	}
	host, port, err := net.SplitHostPort(authority[at+1:])
	if err != nil {
		return &Entry{Name: name, Problem: "invalid Shadowsocks endpoint"}
	}
	proxy := map[string]any{"type": "ss", "server": host, "port": proxyPort(port), "cipher": cipher, "password": password}
	return convertedEntry(name, proxy, setSSPlugin(proxy, query.Get("plugin")))
}

func setSSPlugin(proxy map[string]any, value string) string {
	if value == "" {
		return ""
	}
	plugin, params, _ := strings.Cut(value, ";")
	opts := map[string]any{}
	switch plugin {
	case "obfs", "obfs-local", "simple-obfs":
		plugin = "obfs"
	case "v2ray-plugin":
		opts["mode"] = "websocket"
		opts["host"] = "cloudfront.com" // The SIP003 plugin's default differs from Mihomo's.
	default:
		return "unsupported Shadowsocks plugin"
	}
	for part := range strings.SplitSeq(params, ";") {
		if part == "" {
			continue
		}
		key, val, hasValue := strings.Cut(part, "=")
		switch {
		case plugin == "obfs" && (key == "obfs" || key == "mode"):
			opts["mode"] = val
		case plugin == "obfs" && (key == "obfs-host" || key == "host"):
			opts["host"] = val
		case plugin == "v2ray-plugin" && (key == "mode" || key == "host" || key == "path"):
			opts[key] = val
		case plugin == "v2ray-plugin" && (key == "tls" || key == "mux" || key == "skip-cert-verify"):
			if !hasValue {
				opts[key] = true
				continue
			}
			flag, err := strconv.ParseBool(val)
			if err != nil {
				return "invalid Shadowsocks plugin flag"
			}
			opts[key] = flag
		default:
			return "unsupported Shadowsocks plugin option"
		}
	}
	mode, _ := opts["mode"].(string)
	if (plugin == "obfs" && mode != "tls" && mode != "http") || (plugin == "v2ray-plugin" && mode != "websocket") {
		return "unsupported Shadowsocks plugin mode"
	}
	proxy["plugin"], proxy["plugin-opts"] = plugin, opts
	return ""
}

func parseVMessLink(body string) *Entry {
	var link struct {
		PS, Add, ID, Scy, Net, Type, Host, Path, TLS, SNI, ALPN, FP string
		Port, Aid                                                   any
	}
	data := decodeBase64(body)
	if json.Unmarshal(data, &link) != nil {
		return &Entry{Problem: "invalid VMess link encoding"}
	}
	if link.ID == "" {
		return &Entry{Name: link.PS, Problem: "missing uuid"}
	}
	alterID := 0
	switch value := link.Aid.(type) {
	case nil:
	case string:
		if value != "" {
			parsed, err := strconv.ParseUint(value, 10, 16)
			if err != nil {
				return &Entry{Name: link.PS, Problem: "invalid VMess alterId"}
			}
			alterID = int(parsed)
		}
	case float64:
		alterID = int(value)
		if value < 0 || value > 65535 || value != float64(alterID) {
			return &Entry{Name: link.PS, Problem: "invalid VMess alterId"}
		}
	default:
		return &Entry{Name: link.PS, Problem: "invalid VMess alterId"}
	}
	cipher := link.Scy
	if cipher == "" {
		cipher = "auto"
	}
	proxy := map[string]any{"type": "vmess", "server": link.Add, "port": proxyPort(link.Port), "uuid": link.ID, "alterId": alterID, "cipher": cipher}
	network := link.Net
	switch {
	case (network == "" || network == "tcp" || network == "raw") && link.Type == "http":
		network = "http"
	case network == "grpc" && link.Type == "gun":
	case link.Type != "" && link.Type != "none":
		return &Entry{Name: link.PS, Problem: "unsupported VMess transport type"}
	}
	problem := setLinkTransport(proxy, network, link.Host, link.Path, link.Path, "")
	if problem != "" {
		return convertedEntry(link.PS, proxy, problem)
	}
	switch link.TLS {
	case "tls":
		proxy["tls"] = true
	case "", "none":
	default:
		return &Entry{Name: link.PS, Problem: "unsupported VMess TLS setting"}
	}
	setLinkTLS(proxy, "servername", link.SNI, link.ALPN, link.FP)
	return convertedEntry(link.PS, proxy, "")
}

func parseURILink(scheme, body string) *Entry {
	u, err := url.Parse(scheme + "://" + body)
	if err != nil {
		return &Entry{Problem: "invalid share link URL"}
	}
	if u.Path != "" && u.Path != "/" {
		return &Entry{Name: u.Fragment, Problem: "invalid share link path"}
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return &Entry{Name: u.Fragment, Problem: "invalid share link query"}
	}
	if scheme == "hy2" {
		scheme = "hysteria2"
	}
	port := proxyPort(u.Port())
	if scheme == "hysteria2" && u.Port() == "" && !strings.HasSuffix(u.Host, ":") {
		port = 443
	}
	proxy := map[string]any{"type": scheme, "server": u.Hostname(), "port": port}
	user := u.User.Username()
	password, hasPassword := u.User.Password()
	credential := user
	if hasPassword {
		credential += ":" + password
	}
	var problem string
	switch scheme {
	case "vless":
		if user == "" {
			return &Entry{Name: u.Fragment, Problem: "missing uuid"}
		}
		if hasPassword {
			return &Entry{Name: u.Fragment, Problem: "invalid VLESS credentials"}
		}
		proxy["uuid"] = user
		putString(proxy, "encryption", query.Get("encryption"))
		putString(proxy, "flow", query.Get("flow"))
		setLinkTLS(proxy, "servername", query.Get("sni"), query.Get("alpn"), query.Get("fp"))
		problem = setVLESSLinkSecurity(proxy, query)
	case "trojan":
		if user == "" && password == "" {
			return &Entry{Name: u.Fragment, Problem: "missing password"}
		}
		proxy["password"] = credential
		setLinkTLS(proxy, "sni", query.Get("sni"), query.Get("alpn"), query.Get("fp"))
		if security := query.Get("security"); security != "" && security != "tls" {
			return &Entry{Name: u.Fragment, Problem: "unsupported Trojan security"}
		}
		problem = setLinkFlag(proxy, "skip-cert-verify", query.Get("allowInsecure"))
	case "hysteria2":
		if user == "" && password == "" {
			return &Entry{Name: u.Fragment, Problem: "missing password"}
		}
		proxy["password"] = credential
		problem = setHysteriaLinkOptions(proxy, query)
	case "tuic":
		switch {
		case user == "":
			return &Entry{Name: u.Fragment, Problem: "missing uuid"}
		case password == "":
			return &Entry{Name: u.Fragment, Problem: "missing password"}
		}
		proxy["uuid"], proxy["password"] = user, password
		setLinkTLS(proxy, "sni", query.Get("sni"), query.Get("alpn"), "")
		putString(proxy, "congestion-controller", query.Get("congestion_control"))
		putString(proxy, "udp-relay-mode", query.Get("udp_relay_mode"))
	}
	if problem == "" && (scheme == "vless" || scheme == "trojan") {
		problem = setURITransport(proxy, query)
	}
	return convertedEntry(u.Fragment, proxy, problem)
}

func setVLESSLinkSecurity(proxy map[string]any, query url.Values) string {
	switch query.Get("security") {
	case "", "none":
	case "tls":
		proxy["tls"] = true
	case "reality":
		key := query.Get("pbk")
		if key == "" {
			return "missing Reality public key"
		}
		fingerprint := strings.ToLower(query.Get("fp"))
		if fingerprint == "" {
			fingerprint = "chrome"
		}
		if !supportsTLSFingerprint(fingerprint) {
			return "unsupported Reality client fingerprint"
		}
		proxy["client-fingerprint"] = fingerprint
		opts := map[string]any{"public-key": key}
		putString(opts, "short-id", query.Get("sid"))
		proxy["tls"], proxy["reality-opts"] = true, opts
	default:
		return "unsupported VLESS security"
	}
	return setLinkFlag(proxy, "skip-cert-verify", query.Get("allowInsecure"))
}

func setHysteriaLinkOptions(proxy map[string]any, query url.Values) string {
	obfs, password := query.Get("obfs"), query.Get("obfs-password")
	if obfs != "" && obfs != "salamander" && obfs != "gecko" {
		return "unsupported Hysteria2 obfs"
	}
	if obfs != "" && password == "" {
		return "missing obfs password"
	}
	putString(proxy, "obfs", obfs)
	putString(proxy, "obfs-password", password)
	putString(proxy, "sni", query.Get("sni"))
	putString(proxy, "fingerprint", query.Get("pinSHA256"))
	for _, field := range []string{"up", "down"} {
		value := strings.TrimSpace(query.Get(field))
		if _, err := strconv.ParseUint(value, 10, 64); err == nil {
			value += " Mbps"
		}
		putString(proxy, field, value)
	}
	return setLinkFlag(proxy, "skip-cert-verify", query.Get("insecure"))
}

func setLinkTLS(proxy map[string]any, nameKey, sni, alpn, fingerprint string) {
	putString(proxy, nameKey, sni)
	putString(proxy, "client-fingerprint", fingerprint)
	if list := splitCSV(alpn); len(list) > 0 {
		proxy["alpn"] = list
	}
}

func supportsTLSFingerprint(name string) bool {
	// Keep this in step with the pinned kernel's component/tls/utls.go.
	switch name {
	case "chrome", "firefox", "safari", "ios", "android", "edge", "360", "qq", "random", "randomized",
		"chrome120", "firefox120", "safari16", "chrome_psk", "chrome_psk_shuffle", "chrome_padding_psk_shuffle", "chrome_pq", "chrome_pq_psk":
		return true
	}
	return false
}

func setURITransport(proxy map[string]any, query url.Values) string {
	network := transportName(query.Get("type"))
	mode := query.Get("mode")
	switch network {
	case "tcp":
		if header := query.Get("headerType"); header != "" && header != "none" {
			return "unsupported TCP headerType"
		}
	case "grpc":
		if mode != "" && mode != "gun" && mode != "single" {
			return "unsupported gRPC mode"
		}
		if query.Get("authority") != "" {
			return "unsupported gRPC authority"
		}
	case "xhttp":
		if query.Get("extra") != "" {
			return "unsupported XHTTP extra options"
		}
	}
	return setLinkTransport(proxy, network, query.Get("host"), query.Get("path"), query.Get("serviceName"), mode)
}

func setLinkFlag(proxy map[string]any, key, value string) string {
	if value != "" {
		flag, err := strconv.ParseBool(value)
		if err != nil {
			return "invalid TLS verification flag"
		}
		proxy[key] = flag
	}
	return ""
}

func setLinkTransport(proxy map[string]any, network, host, path, service, mode string) string {
	network = transportName(network)
	if !supportsTransport(proxy["type"].(string), network) {
		return "unsupported share link transport"
	}
	proxy["network"] = network
	opts := map[string]any{}
	switch network {
	case "ws":
		putString(opts, "path", path)
		if host != "" {
			opts["headers"] = map[string]string{"Host": host}
		}
	case "grpc":
		putString(opts, "grpc-service-name", service)
	case "h2":
		putString(opts, "path", path)
		if hosts := splitCSV(host); len(hosts) > 0 {
			opts["host"] = hosts
		}
	case "http":
		if paths := splitCSV(path); len(paths) > 0 {
			opts["path"] = paths
		}
		if hosts := splitCSV(host); len(hosts) > 0 {
			opts["headers"] = map[string][]string{"Host": hosts}
		}
	case "xhttp":
		putString(opts, "path", path)
		putString(opts, "host", host)
		putString(opts, "mode", mode)
	}
	if len(opts) > 0 {
		proxy[network+"-opts"] = opts
	}
	return ""
}

func transportName(network string) string {
	switch network {
	case "", "raw":
		return "tcp"
	case "websocket":
		return "ws"
	case "gun":
		return "grpc"
	case "splithttp":
		return "xhttp"
	}
	return network
}

func supportsTransport(kind, network string) bool {
	switch network {
	case "tcp":
		return true
	case "ws", "grpc":
		return kind == "vmess" || kind == "vless" || kind == "trojan"
	case "http", "h2":
		return kind == "vmess" || kind == "vless"
	case "xhttp":
		return kind == "vless"
	}
	return false
}

func putString(m map[string]any, key, value string) {
	if value != "" {
		m[key] = value
	}
}

func splitCSV(data string) []string {
	var result []string
	for value := range strings.SplitSeq(data, ",") {
		if value = strings.TrimSpace(value); value != "" {
			result = append(result, value)
		}
	}
	return result
}
