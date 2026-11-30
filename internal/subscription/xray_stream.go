package subscription

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

func setXrayStream(proxy map[string]any, stream xrayObject, kind string) string {
	network, ok := stream["network"].(string)
	if !ok && stream["network"] != nil {
		return "invalid Xray network"
	}
	if value := stream["method"]; value != nil {
		method, ok := value.(string)
		if !ok || (network != "" && xrayNetwork(method) != xrayNetwork(network)) {
			return "invalid or conflicting Xray method"
		}
		network = method
	}
	network = xrayNetwork(network)
	if !supportsTransport(kind, network) {
		return "unsupported Xray network"
	}
	security, ok := stream["security"].(string)
	if !ok && stream["security"] != nil {
		return "invalid Xray security"
	}
	transportKey, alternateKey := network+"Settings", ""
	switch network {
	case "tcp":
		alternateKey = "rawSettings"
	case "xhttp":
		alternateKey = "splithttpSettings"
	case "h2":
		transportKey, alternateKey = "httpSettings", "h2Settings"
	case "grpc":
		alternateKey = "gunSettings"
	}
	if alternateKey != "" && stream[alternateKey] != nil {
		transportKey = alternateKey
	}
	allowed := []string{"network", "security", "method", transportKey}
	switch security {
	case "tls", "reality":
		allowed = append(allowed, security+"Settings")
	case "", "none":
	default:
		return "unsupported Xray security"
	}
	if sockopt, _ := xrayMap(stream["sockopt"]); len(sockopt) > 0 {
		if problem := xrayFields(sockopt, "sockopt"); problem != "" {
			return problem
		}
		return "unsupported Xray sockopt"
	}
	if problem := xrayFields(stream, "streamSettings", allowed...); problem != "" {
		return problem
	}
	if problem := setXraySecurity(proxy, stream, kind, security); problem != "" {
		return problem
	}
	if problem := checkXrayALPN(proxy, kind, network); problem != "" {
		return problem
	}
	opts, ok := xrayMap(stream[transportKey])
	if !ok {
		return "invalid Xray " + transportKey
	}
	if network != "tcp" || kind == "vless" || kind == "vmess" || kind == "trojan" {
		proxy["network"] = network
	}
	return setXrayTransport(proxy, network, opts)
}

func xrayNetwork(network string) string {
	if network == "http" {
		// Legacy Xray uses both http and h2 for the same HTTP/2 transport.
		return "h2"
	}
	return transportName(network)
}

func checkXrayALPN(proxy map[string]any, kind, network string) string {
	list, _ := proxy["alpn"].([]string)
	if len(list) == 0 {
		return ""
	}
	protocol := ""
	switch network {
	case "h2", "grpc":
		protocol = "h2"
	case "ws":
		if kind == "vmess" || kind == "vless" {
			protocol = "http/1.1"
		}
	}
	if protocol != "" && !slices.Equal(list, []string{protocol}) {
		return "unsupported Xray alpn for transport"
	}
	return ""
}

func setXraySecurity(proxy map[string]any, stream xrayObject, kind, security string) string {
	if security == "" || security == "none" {
		if kind == "trojan" {
			return "Xray Trojan requires TLS security"
		}
		return ""
	}
	if kind == "ss" || (security == "reality" && kind != "vless" && kind != "vmess" && kind != "trojan") {
		return "unsupported Xray security for protocol"
	}
	key := security + "Settings"
	opts, ok := xrayMap(stream[key])
	if !ok {
		return "invalid Xray " + key
	}
	if kind != "trojan" {
		proxy["tls"] = true
	}
	nameKey := "servername"
	switch kind {
	case "http", "trojan":
		nameKey = "sni"
	case "socks5":
		if opts["serverName"] != nil && opts["serverName"] != "" && opts["serverName"] != proxy["server"] {
			return "unsupported Xray serverName for SOCKS"
		}
		nameKey = ""
	}
	if nameKey != "" {
		if problem := xrayStrings(proxy, opts, "serverName", nameKey); problem != "" {
			return problem
		}
	}
	if problem := setXrayFingerprint(proxy, opts, kind, security); problem != "" {
		return problem
	}
	if security == "reality" {
		return setXrayReality(proxy, opts)
	}
	if problem := xrayFields(opts, key, "serverName", "fingerprint", "alpn", "allowInsecure"); problem != "" {
		return problem
	}
	if flag := opts["allowInsecure"]; flag != nil {
		value, ok := flag.(bool)
		if !ok {
			return "invalid Xray allowInsecure"
		}
		proxy["skip-cert-verify"] = value
	}
	if raw := opts["alpn"]; raw != nil {
		list, ok := xrayStringList(raw)
		if !ok {
			return "invalid Xray alpn"
		}
		if len(list) > 0 {
			if kind == "http" || kind == "socks5" {
				if kind == "socks5" || !slices.Equal(list, []string{"http/1.1"}) {
					return "unsupported Xray alpn for protocol"
				}
			} else {
				proxy["alpn"] = list
			}
		}
	}
	return ""
}

func setXrayFingerprint(proxy map[string]any, opts xrayObject, kind, security string) string {
	fingerprint, ok := opts["fingerprint"].(string)
	if !ok && opts["fingerprint"] != nil {
		return "invalid Xray fingerprint"
	}
	fingerprint = strings.ToLower(fingerprint)
	if fingerprint == "" && security == "reality" {
		fingerprint = "chrome"
	}
	if fingerprint == "" || (security == "tls" && (fingerprint == "unsafe" || fingerprint == "hellogolang")) {
		return ""
	}
	if kind == "http" || kind == "socks5" || !supportsTLSFingerprint(fingerprint) {
		return "unsupported Xray TLS fingerprint"
	}
	proxy["client-fingerprint"] = fingerprint
	return ""
}

func setXrayReality(proxy map[string]any, opts xrayObject) string {
	if problem := xrayFields(opts, "realitySettings", "serverName", "fingerprint", "publicKey", "password", "shortId"); problem != "" {
		return problem
	}
	reality := map[string]any{}
	if problem := xrayStrings(reality, opts, "publicKey", "public-key", "shortId", "short-id"); problem != "" {
		return problem
	}
	if problem := xrayStrings(reality, opts, "password", "public-key"); problem != "" {
		return problem
	}
	if reality["public-key"] == nil {
		return "missing Xray Reality public key"
	}
	proxy["reality-opts"] = reality
	return ""
}

func setXrayTransport(proxy map[string]any, network string, opts xrayObject) string {
	mapped := map[string]any{}
	var problem string
	switch network {
	case "tcp":
		if problem := xrayFields(opts, "TCP settings", "header"); problem != "" {
			return problem
		}
		header, ok := xrayMap(opts["header"])
		if !ok || (len(header) > 0 && (header["type"] != "none" || len(header) != 1)) {
			return "unsupported Xray TCP header"
		}
	case "ws":
		problem = setXrayWS(proxy, mapped, opts)
	case "grpc":
		if problem := xrayFields(opts, "grpcSettings", "serviceName", "user_agent"); problem != "" {
			return problem
		}
		problem = xrayStrings(mapped, opts, "serviceName", "grpc-service-name", "user_agent", "grpc-user-agent")
	case "h2":
		problem = setXrayHTTP2(proxy, mapped, opts)
	case "xhttp":
		problem = setXrayXHTTP(mapped, opts)
	}
	if problem == "" && len(mapped) > 0 {
		proxy[network+"-opts"] = mapped
	}
	return problem
}

func setXrayWS(proxy, mapped map[string]any, opts xrayObject) string {
	if problem := xrayFields(opts, "wsSettings", "path", "host", "headers", "maxEarlyData", "earlyDataHeaderName"); problem != "" {
		return problem
	}
	if problem := xrayStrings(mapped, opts, "path", "path", "earlyDataHeaderName", "early-data-header-name"); problem != "" {
		return problem
	}
	if value := opts["maxEarlyData"]; value != nil {
		n, ok := value.(float64)
		if !ok || n < 0 || n > float64(^uint32(0)) || n != float64(uint32(n)) {
			return "invalid Xray maxEarlyData"
		}
		mapped["max-early-data"] = int(n)
	}
	if path, _ := mapped["path"].(string); path != "" {
		u, err := url.Parse(path)
		if err != nil {
			return "invalid Xray WS path"
		}
		q := u.Query()
		if early := q.Get("ed"); early != "" {
			n, err := strconv.ParseUint(early, 10, 32)
			if err != nil {
				return "invalid Xray WS early data"
			}
			q.Del("ed")
			u.RawQuery = q.Encode()
			mapped["path"] = u.String()
			mapped["max-early-data"] = int(n)
			mapped["early-data-header-name"] = "Sec-WebSocket-Protocol"
		}
	}
	headers, ok := xrayHeaders(opts["headers"])
	if !ok {
		return "invalid Xray WS headers"
	}
	for key, value := range headers {
		if http.CanonicalHeaderKey(key) == "Host" && key != "Host" {
			if _, exists := headers["Host"]; exists {
				return "ambiguous Xray WS Host header"
			}
			delete(headers, key)
			headers["Host"] = value
		}
	}
	if host := opts["host"]; host != nil {
		value, ok := host.(string)
		if !ok {
			return "invalid Xray WS host"
		}
		if value != "" {
			headers["Host"] = value
		}
	}
	if headers["Host"] == "" {
		for _, value := range []any{proxy["servername"], proxy["sni"], proxy["server"]} {
			if host, _ := value.(string); host != "" {
				headers["Host"] = host
				break
			}
		}
	}
	if proxy["tls"] == true && proxy["servername"] == nil {
		proxy["servername"] = proxy["server"] // Mihomo would use the WS Host instead.
	}
	mapped["headers"] = headers
	return ""
}

func setXrayHTTP2(proxy, mapped map[string]any, opts xrayObject) string {
	if problem := xrayFields(opts, "httpSettings", "path", "host", "method"); problem != "" {
		return problem
	}
	if method := opts["method"]; method != nil && method != "" && method != "PUT" {
		return "unsupported Xray HTTP/2 method"
	}
	hosts, ok := xrayStringList(opts["host"])
	if !ok {
		return "invalid Xray HTTP/2 host"
	}
	if len(hosts) == 0 {
		hosts = []string{proxy["server"].(string)}
	}
	if problem := xrayStrings(mapped, opts, "path", "path"); problem != "" {
		return problem
	}
	path, _ := mapped["path"].(string)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	mapped["host"], mapped["path"] = hosts, path
	return ""
}

func setXrayXHTTP(mapped map[string]any, opts xrayObject) string {
	if raw := opts["extra"]; raw != nil {
		extra, ok := xrayMap(raw)
		if !ok {
			return "invalid Xray xhttp extra"
		}
		if problem := xrayFields(opts, "xhttpSettings", "host", "path", "mode", "extra"); problem != "" {
			return problem
		}
		// Xray replaces the outer settings with extra, retaining these three keys.
		combined := maps.Clone(extra)
		for _, key := range []string{"host", "path", "mode"} {
			combined[key] = opts[key]
		}
		opts = combined
	}
	if problem := xrayFields(opts, "xhttpSettings", "host", "path", "mode", "headers", "noGRPCHeader", "xPaddingBytes", "scMaxEachPostBytes", "scMinPostsIntervalMs"); problem != "" {
		return problem
	}
	if problem := xrayStrings(mapped, opts, "host", "host", "path", "path", "mode", "mode"); problem != "" {
		return problem
	}
	if opts["headers"] != nil {
		headers, ok := xrayHeaders(opts["headers"])
		if !ok {
			return "invalid Xray xhttp headers"
		}
		mapped["headers"] = headers
	}
	if value := opts["noGRPCHeader"]; value != nil {
		if flag, ok := value.(bool); ok {
			mapped["no-grpc-header"] = flag
		} else {
			return "invalid Xray noGRPCHeader"
		}
	}
	for _, field := range []struct{ xray, mihomo string }{
		{"xPaddingBytes", "x-padding-bytes"}, {"scMaxEachPostBytes", "sc-max-each-post-bytes"}, {"scMinPostsIntervalMs", "sc-min-posts-interval-ms"},
	} {
		switch value := opts[field.xray].(type) {
		case nil:
		case string:
			putString(mapped, field.mihomo, value)
		case float64:
			if value < 0 || value > 1<<31-1 || value != float64(int(value)) {
				return "invalid Xray " + field.xray
			}
			if value != 0 {
				mapped[field.mihomo] = strconv.Itoa(int(value))
			}
		default:
			return "invalid Xray " + field.xray
		}
	}
	return ""
}

func xrayStringList(raw any) ([]string, bool) {
	switch value := raw.(type) {
	case nil:
		return nil, true
	case string:
		if value == "" {
			return nil, true
		}
		return []string{value}, true
	case []any:
		list := make([]string, 0, len(value))
		for _, item := range value {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			list = append(list, s)
		}
		return list, true
	}
	return nil, false
}
