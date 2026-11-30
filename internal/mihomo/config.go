package mihomo

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"finallyshell/internal/config"
)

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
	var random [36]byte
	rand.Read(random[:])
	return Credentials{
		Secret:   hex.EncodeToString(random[:16]),
		User:     "fs" + hex.EncodeToString(random[16:20]),
		Password: hex.EncodeToString(random[20:]),
	}
}

// Render is the configuration of a process with the API on apiPort, the
// nodes as proxies (those not Gone, plus any in keep, which hosts still
// use), and the listeners. A node's proxy is its Proxy with "name" set to
// its ID.
func Render(nodes []*config.MihomoNode, keep []string, listeners []Listener, apiPort int, cred Credentials) ([]byte, error) {
	kept := make(map[string]bool, len(keep))
	for _, id := range keep {
		kept[id] = true
	}
	proxies := make(map[string]map[string]any, len(nodes))
	for _, node := range nodes {
		if node == nil || (node.Gone && !kept[node.ID]) {
			continue
		}
		fields := make(map[string]any, len(node.Proxy)+1)
		maps.Copy(fields, node.Proxy)
		fields["name"] = node.ID
		proxies[node.ID] = fields
	}
	outbounds := make([]map[string]any, 0, len(proxies))
	for _, id := range slices.Sorted(maps.Keys(proxies)) {
		outbounds = append(outbounds, proxies[id])
	}

	ordered := slices.Clone(listeners)
	slices.SortFunc(ordered, func(a, b Listener) int { return strings.Compare(a.NodeID, b.NodeID) })
	inbounds := make([]map[string]any, 0, len(ordered))
	for _, listener := range ordered {
		if _, ok := proxies[listener.NodeID]; !ok {
			return nil, errors.New("mihomo listener has no matching proxy")
		}
		inbounds = append(inbounds, map[string]any{
			"name":   "in-" + listener.NodeID,
			"type":   "socks",
			"listen": loopbackIP,
			"port":   listener.Port,
			"udp":    false,
			"users":  []map[string]string{{"username": cred.User, "password": cred.Password}},
			"proxy":  listener.NodeID,
		})
	}

	data, err := json.Marshal(map[string]any{
		"allow-lan":           false,
		"bind-address":        loopbackIP,
		"external-controller": loopbackAddr(apiPort),
		"secret":              cred.Secret,
		"log-level":           "warning",
		"find-process-mode":   "off",
		"geo-auto-update":     false,
		"profile":             map[string]bool{"store-selected": false},
		"tun":                 map[string]bool{"enable": false},
		"dns":                 map[string]bool{"enable": false},
		"proxies":             outbounds,
		"listeners":           inbounds,
		"rules":               []string{"MATCH,REJECT"},
	})
	if err != nil {
		// JSON errors may include values from an imported proxy.
		return nil, errors.New("cannot encode mihomo configuration")
	}
	return data, nil
}

func (s *runtimeState) render() ([]byte, error) {
	nodes := make([]*config.MihomoNode, 0, len(s.nodes))
	for id, node := range s.nodes {
		if !node.Gone || s.listeners[id] == nil {
			nodes = append(nodes, node)
		}
	}
	var keep []string
	listeners := make([]Listener, 0, len(s.listeners))
	for id, listener := range s.listeners {
		listeners = append(listeners, Listener{NodeID: id, Port: listener.port})
		if listener.refs > 0 {
			keep = append(keep, id)
			if node := s.nodes[id]; node == nil || node.Gone {
				// Retain the last proxy that served the active connections.
				retained := *listener.node
				retained.Gone = true
				nodes = append(nodes, &retained)
			}
		}
	}
	return Render(nodes, keep, listeners, s.apiPort, s.cred)
}

func (s *runtimeState) applyConfig(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.r.timing.startTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	data, err := s.render()
	if err != nil {
		return err
	}
	if !bytes.Equal(data, s.written) {
		if err := writeRuntimeConfig(s.r.configPath, data); err != nil {
			return err
		}
		s.written, s.applied = data, false
	}
	if s.applied {
		return nil
	}
	err = s.process.reload(ctx, s.r.configPath)
	s.applied = err == nil
	return err
}

func writeRuntimeConfig(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func removeRuntimeConfig(path string) bool {
	err := os.Remove(path)
	return err == nil || errors.Is(err, os.ErrNotExist)
}
