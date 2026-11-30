package mihomo

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"

	"finallyshell/internal/config"
)

func TestNewCredentials(t *testing.T) {
	a, b := NewCredentials(), NewCredentials()
	for _, cred := range []Credentials{a, b} {
		if !strings.HasPrefix(cred.User, "fs") {
			t.Fatal("missing username prefix")
		}
		for _, item := range []struct {
			value string
			bytes int
		}{
			{cred.User[2:], 4}, {cred.Secret, 16}, {cred.Password, 16},
		} {
			decoded, err := hex.DecodeString(item.value)
			if err != nil || len(decoded) != item.bytes {
				t.Fatal("invalid credential format")
			}
		}
	}
	if a == b || a.Secret == b.Secret || a.Password == b.Password || a.Secret == a.Password {
		t.Fatal("credentials were reused")
	}
}

func TestRenderGolden(t *testing.T) {
	nodes := []*config.MihomoNode{
		{ID: "old", Gone: true, Proxy: map[string]any{"type": "socks5"}},
		{ID: "b", Gone: true, Proxy: map[string]any{"type": "socks5"}},
		{ID: "a", Proxy: map[string]any{"type": "socks5", "name": "display name"}},
	}
	listeners := []Listener{{NodeID: "b", Port: 2}, {NodeID: "a", Port: 1}}
	cred := Credentials{Secret: "controller", User: "user", Password: "auth"}
	got, err := Render(nodes, []string{"b"}, listeners, 3, cred)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"allow-lan":false,"bind-address":"127.0.0.1","dns":{"enable":false},"external-controller":"127.0.0.1:3","find-process-mode":"off","geo-auto-update":false,"listeners":[{"listen":"127.0.0.1","name":"in-a","port":1,"proxy":"a","type":"socks","udp":false,"users":[{"password":"auth","username":"user"}]},{"listen":"127.0.0.1","name":"in-b","port":2,"proxy":"b","type":"socks","udp":false,"users":[{"password":"auth","username":"user"}]}],"log-level":"warning","profile":{"store-selected":false},"proxies":[{"name":"a","type":"socks5"},{"name":"b","type":"socks5"}],"rules":["MATCH,REJECT"],"secret":"controller","tun":{"enable":false}}`
	if string(got) != want {
		t.Fatal("rendered config differs from the golden config")
	}
	nodes[0], nodes[2] = nodes[2], nodes[0]
	listeners[0], listeners[1] = listeners[1], listeners[0]
	again, err := Render(nodes, []string{"b"}, listeners, 3, cred)
	if err != nil || !bytes.Equal(got, again) {
		t.Fatal("config depends on input order")
	}
	if nodes[0].Proxy["name"] != "display name" {
		t.Fatal("render changed the original node")
	}
	if _, ok := nodes[1].Proxy["name"]; ok {
		t.Fatal("render added a name to the original node")
	}
}

func TestRenderRejectsListenerWithoutProxy(t *testing.T) {
	nodes := []*config.MihomoNode{{ID: "gone", Gone: true}}
	for _, id := range []string{"gone", "missing"} {
		if _, err := Render(nodes, nil, []Listener{{NodeID: id, Port: 1}}, 0, Credentials{}); err == nil {
			t.Fatalf("render accepted a listener for %s", id)
		}
	}
}
