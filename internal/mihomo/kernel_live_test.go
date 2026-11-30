package mihomo

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLiveMihomoKernel(t *testing.T) {
	if os.Getenv("MIHOMO_LIVE") != "1" {
		t.Skip("set MIHOMO_LIVE=1 to test the pinned release")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	k := NewKernel(t.TempDir())
	if err := k.Install(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	exe, err := k.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckVersion(ctx, exe); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "config.yaml")
	api := &API{Addr: freeKernelTestAddr(t), Secret: rand.Text()}
	cfg, err := json.Marshal(map[string]any{
		"external-controller": api.Addr,
		"secret":              api.Secret,
		"rules":               []string{"MATCH,REJECT"},
	})
	if err != nil {
		t.Fatal("could not encode live kernel configuration")
	}
	writeKernelTestFile(t, file, cfg)
	if err := Check(ctx, exe, dir, file); err != nil {
		t.Fatal(err)
	}
	p, err := Start(ctx, exe, dir, file, api, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	if version, err := api.Version(ctx); err != nil || version != Version {
		t.Fatal("live controller did not confirm the pinned version")
	}
	testLiveKernelReloadAndDelay(t, ctx, api, file)
	p.Stop()
	if err := p.Err(); err != nil {
		t.Fatal(err)
	}
}

func testLiveKernelReloadAndDelay(t *testing.T, ctx context.Context, api *API, file string) {
	t.Helper()
	listener := freeKernelTestAddr(t)
	user, key := rand.Text(), rand.Text()
	data, err := json.Marshal(map[string]any{
		"external-controller": api.Addr,
		"secret":              api.Secret,
		"rules":               []string{"MATCH,REJECT"},
		"proxies":             []map[string]string{{"name": "n-test", "type": "reject"}},
		"listeners": []map[string]any{{
			"name": "in-test", "type": "socks", "listen": "127.0.0.1", "port": portForLiveTest(t, listener),
			"udp": false, "proxy": "n-test", "users": []map[string]string{{"username": user, "password": key}},
		}},
	})
	if err != nil {
		t.Fatal("could not encode live reload configuration")
	}
	writeKernelTestFile(t, file, data)
	if err := api.Reload(ctx, file); err != nil {
		t.Fatal(err)
	}
	if _, err := api.Delay(ctx, "n-test", "http://"+api.Addr+"/version", 3*time.Second); err == nil {
		t.Fatal("delay through a rejecting test node unexpectedly succeeded")
	} else {
		var status *controllerStatusError
		if !errors.Is(err, ErrDelayTimeout) && (!errors.As(err, &status) || status.code != http.StatusServiceUnavailable) {
			t.Fatal("unexpected controller delay response for rejecting test node")
		}
	}
	// Offer both methods, then verify the configured credentials are accepted.
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp4", listener)
	if err != nil {
		t.Fatal("reloaded SOCKS listener did not open")
	}
	defer conn.Close()
	if err := verifyLiveKernelAuth(conn, user, key); err != nil {
		t.Fatal(err)
	}
}

func verifyLiveKernelAuth(conn net.Conn, user, key string) error {
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	if _, err := conn.Write([]byte{5, 2, 0, 2}); err != nil {
		return err
	}
	var reply [2]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil || reply != [2]byte{5, 2} {
		return errors.New("live listener did not require SOCKS authentication")
	}
	auth := append([]byte{1, byte(len(user))}, user...)
	auth = append(auth, byte(len(key)))
	if _, err := conn.Write(append(auth, key...)); err != nil {
		return err
	}
	if _, err := io.ReadFull(conn, reply[:]); err != nil || reply != [2]byte{1, 0} {
		return errors.New("live listener did not accept its credentials")
	}
	return nil
}

func portForLiveTest(t *testing.T, address string) int {
	t.Helper()
	resolved, err := net.ResolveTCPAddr("tcp4", address)
	if err != nil {
		t.Fatal("invalid live listener address")
	}
	return resolved.Port
}
