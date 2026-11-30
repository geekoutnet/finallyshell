package subscription

import (
	"encoding/json"
	"maps"
	"slices"
)

type xrayObject map[string]any

func parseXray(outbounds []json.RawMessage) *Result {
	r := &Result{Format: FormatXray}
	for _, raw := range outbounds {
		var outbound xrayObject
		if json.Unmarshal(raw, &outbound) != nil || outbound == nil {
			r.Entries = append(r.Entries, &Entry{Problem: "invalid Xray outbound"})
			continue
		}
		protocol, _ := outbound["protocol"].(string)
		switch protocol {
		case "freedom", "blackhole", "dns":
			continue
		}
		name, _ := outbound["tag"].(string)
		proxy, problem := convertXrayOutbound(outbound, protocol)
		r.Entries = append(r.Entries, convertedEntry(name, proxy, problem))
	}
	return r
}

func convertXrayOutbound(outbound xrayObject, protocol string) (map[string]any, string) {
	kind := protocol
	switch protocol {
	case "vless", "vmess", "trojan", "http":
	case "shadowsocks":
		kind = "ss"
	case "socks":
		kind = "socks5"
	default:
		return nil, "unsupported Xray protocol"
	}
	if problem := xrayFields(outbound, "outbound", "tag", "protocol", "settings", "streamSettings"); problem != "" {
		return nil, problem
	}
	settings, ok := xrayMap(outbound["settings"])
	if !ok || settings == nil {
		return nil, "invalid or missing Xray settings"
	}
	stream, ok := xrayMap(outbound["streamSettings"])
	if !ok {
		return nil, "invalid Xray streamSettings"
	}
	proxy := map[string]any{"type": kind}
	if problem := setXrayEndpoint(proxy, settings, kind); problem != "" {
		return nil, problem
	}
	return proxy, setXrayStream(proxy, stream, kind)
}

func setXrayEndpoint(proxy map[string]any, settings xrayObject, kind string) string {
	serversKey := "servers"
	if kind == "vless" || kind == "vmess" {
		serversKey = "vnext"
	}
	server := settings
	if settings[serversKey] != nil {
		if problem := xrayFields(settings, "settings", serversKey, "headers"); problem != "" {
			return problem
		}
		var problem string
		server, problem = xraySingle(settings[serversKey], serversKey)
		if problem != "" {
			return problem
		}
	}
	address, _ := server["address"].(string)
	proxy["server"], proxy["port"] = address, proxyPort(server["port"])
	// A legacy endpoint holds its account in users; newer Xray settings inline it.
	allowed := append([]string{"address", "port"}, xrayAccountFields(kind)...)
	if kind == "http" {
		allowed = append(allowed, "headers")
	}
	account := server
	if server["users"] != nil {
		if problem := xrayFields(server, "settings", "address", "port", "users", "headers"); problem != "" {
			return problem
		}
		users, ok := server["users"].([]any)
		if ok && len(users) == 0 && (kind == "http" || kind == "socks5") {
			account = nil
		} else {
			var problem string
			account, problem = xraySingle(server["users"], "users")
			if problem != "" {
				return problem
			}
		}
		allowed = xrayAccountFields(kind)
	}
	if problem := xrayFields(account, "settings", allowed...); problem != "" {
		return problem
	}
	if settings["headers"] != nil || server["headers"] != nil {
		if kind != "http" || (settings[serversKey] != nil && settings["headers"] != nil && server["headers"] != nil) {
			return "unsupported Xray headers"
		}
		raw := settings["headers"]
		if raw == nil {
			raw = server["headers"]
		}
		headers, ok := xrayHeaders(raw)
		if !ok {
			return "invalid Xray headers"
		}
		proxy["headers"] = headers
	}
	return setXrayAccount(proxy, account, kind)
}

func xrayAccountFields(kind string) []string {
	switch kind {
	case "vless":
		return []string{"id", "encryption", "flow"}
	case "vmess":
		return []string{"id", "security", "alterId"}
	case "ss":
		return []string{"password", "method"}
	case "trojan":
		return []string{"password"}
	default:
		return []string{"user", "pass"}
	}
}

func setXrayAccount(proxy map[string]any, account xrayObject, kind string) string {
	switch kind {
	case "vless", "vmess":
		id, _ := account["id"].(string)
		if id == "" {
			return "missing or invalid Xray id"
		}
		proxy["uuid"] = id
		if kind == "vless" {
			return xrayStrings(proxy, account, "flow", "flow", "encryption", "encryption")
		}
		proxy["cipher"], proxy["alterId"] = "auto", 0
		if value := account["alterId"]; value != nil {
			n, ok := value.(float64)
			if !ok || n < 0 || n > 65535 || n != float64(int(n)) {
				return "invalid Xray alterId"
			}
			proxy["alterId"] = int(n)
		}
		return xrayStrings(proxy, account, "security", "cipher")
	case "ss", "trojan":
		password, _ := account["password"].(string)
		if password == "" {
			return "missing or invalid Xray password"
		}
		proxy["password"] = password
		if kind == "ss" {
			method, _ := account["method"].(string)
			if method == "" {
				return "missing or invalid Xray method"
			}
			proxy["cipher"] = method
		}
	default:
		if problem := xrayStrings(proxy, account, "user", "username", "pass", "password"); problem != "" {
			return problem
		}
		if proxy["username"] == nil && proxy["password"] != nil {
			return "missing Xray user"
		}
		if proxy["username"] != nil && proxy["password"] == nil {
			proxy["password"] = ""
		}
	}
	return ""
}

func xrayMap(raw any) (xrayObject, bool) {
	if raw == nil {
		return nil, true
	}
	m, ok := raw.(map[string]any)
	return m, ok
}

func xraySingle(raw any, field string) (xrayObject, string) {
	list, ok := raw.([]any)
	if !ok || len(list) != 1 {
		return nil, "expected one Xray " + field + " entry"
	}
	item, ok := xrayMap(list[0])
	if !ok || item == nil {
		return nil, "invalid Xray " + field + " entry"
	}
	return item, ""
}

// Only known field names appear in problems. Keys in the data are untrusted too.
func xrayFields(m xrayObject, section string, allowed ...string) string {
	unknown := false
	for _, key := range slices.Sorted(maps.Keys(m)) {
		value := m[key]
		if value == nil || slices.Contains(allowed, key) || isXrayDefault(section, key, value) {
			continue
		}
		switch key {
		case "proxySettings", "dialerProxy", "sockopt", "fragment", "mux", "sendThrough", "packetEncoding", "routing", "finalmask", "multiplex", "reverse", "seed", "experiments", "email", "level",
			"header", "headers", "acceptProxyProtocol", "heartbeatPeriod", "multiMode", "authority", "idle_timeout", "health_check_timeout", "permit_without_stream", "initial_windows_size",
			"certificates", "minVersion", "maxVersion", "cipherSuites", "enableSessionResumption", "disableSystemRoot", "rejectUnknownSni", "curvePreferences", "echConfigList", "echSockopt",
			"pinnedPeerCertificateChainSha256", "pinnedPeerCertificatePublicKeySha256", "verifyPeerCertInNames", "serverNameToVerify", "masterKeyLog", "spiderX", "mldsa65Verify", "show",
			"address", "port", "method", "downloadSettings", "scMaxBufferedPosts", "scStreamUpServerSecs", "noSSEHeader", "xPaddingBytes", "xmux", "extra",
			"grpcSettings", "gunSettings", "wsSettings", "tcpSettings", "rawSettings", "httpSettings", "h2Settings", "xhttpSettings", "splithttpSettings", "tlsSettings", "realitySettings":
			return "unsupported Xray " + key
		default:
			unknown = true
		}
	}
	if unknown {
		return "unsupported field in Xray " + section
	}
	return ""
}

func isXrayDefault(section, key string, value any) bool {
	switch section {
	case "outbound":
		opts, ok := xrayMap(value)
		return ok && ((key == "proxySettings" && len(opts) == 0) || (key == "mux" && opts["enabled"] == false))
	case "settings":
		return key == "email" || (key == "level" && value == float64(0))
	case "streamSettings":
		switch key {
		case "sockopt", "grpcSettings", "gunSettings", "wsSettings", "tcpSettings", "rawSettings", "httpSettings", "h2Settings", "xhttpSettings", "splithttpSettings", "tlsSettings", "realitySettings":
			opts, ok := xrayMap(value)
			return ok && len(opts) == 0
		}
	case "tlsSettings":
		switch key {
		case "enableSessionResumption", "disableSystemRoot", "rejectUnknownSni":
			return value == false
		}
	case "realitySettings":
		return (key == "show" && value == false) || (key == "spiderX" && (value == "" || value == "/"))
	case "TCP settings", "wsSettings":
		return (key == "acceptProxyProtocol" && value == false) || (key == "heartbeatPeriod" && value == float64(0))
	case "grpcSettings":
		switch key {
		case "multiMode", "permit_without_stream":
			return value == false
		case "authority":
			return value == ""
		case "idle_timeout", "health_check_timeout", "initial_windows_size":
			return value == float64(0)
		}
	}
	return false
}

func xrayStrings(dst map[string]any, src xrayObject, fields ...string) string {
	for i := 0; i < len(fields); i += 2 {
		field := fields[i]
		if value := src[field]; value != nil {
			s, ok := value.(string)
			if !ok {
				return "invalid Xray " + field
			}
			putString(dst, fields[i+1], s)
		}
	}
	return ""
}

func xrayHeaders(raw any) (map[string]string, bool) {
	m, ok := xrayMap(raw)
	if !ok {
		return nil, false
	}
	result := make(map[string]string, len(m))
	for key, value := range m {
		s, ok := value.(string)
		if !ok {
			return nil, false
		}
		result[key] = s
	}
	return result, true
}
