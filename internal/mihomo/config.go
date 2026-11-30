package mihomo

import "finallyshell/internal/config"

// The configuration file the process runs: written to the work dir with
// mode 600, as JSON (YAML's superset, which mihomo reads), deleted when
// the process stops as it holds the nodes' credentials.
//
//	allow-lan: false, bind-address: 127.0.0.1, no port/socks-port/
//	mixed-port, external-controller: 127.0.0.1:<port>, secret,
//	log-level: warning, find-process-mode: off, geo-auto-update: false,
//	profile.store-selected: false, tun.enable: false, dns.enable: false,
//	proxies: one per node, named by node ID,
//	listeners: one socks per node in use: name "in-<node ID>", listen
//	127.0.0.1, its port, udp: false, users [{username, password}] of this
//	run, proxy: <node ID>,
//	rules: [MATCH,REJECT]
//
// Field names are checked against the pinned kernel with Check.

// Listener is a node's SOCKS5 listener.
type Listener struct {
	NodeID string
	Port   int
}

// Credentials are this run's: the API's secret, and the listeners' user
// and password, random for each process.
type Credentials struct {
	Secret, User, Password string
}

// NewCredentials are random credentials for a new process.
func NewCredentials() Credentials {
	return Credentials{}
}

// Render is the configuration of a process with the API on apiPort, the
// nodes as proxies (those not Gone, plus any in keep, which hosts still
// use), and the listeners. A node's proxy is its Proxy with "name" set to
// its ID.
func Render(nodes []*config.MihomoNode, keep []string, listeners []Listener, apiPort int, cred Credentials) ([]byte, error) {
	return nil, ErrNotImplemented
}
