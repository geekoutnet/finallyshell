package mihomo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"finallyshell/internal/config"
)

// FINALLYSHELL_MIHOMO_TEST_EXE points to a verified, pinned Mihomo executable.
// This backend runs it directly so the configuration can also be tested on
// the runtime branch, where the production process and API are still stubs.
func TestRuntimeWithPinnedKernel(t *testing.T) {
	path := os.Getenv("FINALLYSHELL_MIHOMO_TEST_EXE")
	if path == "" {
		t.Skip("set FINALLYSHELL_MIHOMO_TEST_EXE to run with the pinned binary")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	version, err := exec.CommandContext(ctx, path, "-v").Output()
	if err != nil || !slices.Contains(strings.Fields(string(version)), Version) {
		t.Fatal("cannot verify the executable's pinned version")
	}

	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(httpTarget.Close)
	target, err := url.Parse(httpTarget.URL)
	if err != nil {
		t.Fatal(err)
	}
	a := startLiveTestOutbound(t, "a", target.Host)
	b := startLiveTestOutbound(t, "b", target.Host)
	timing := testTiming()
	timing.startTimeout = 8 * time.Second
	r := testRuntime(t, &liveTestKernel{exe: path}, timing, a, b)
	r.Update([]*config.MihomoNode{a, b}, httpTarget.URL, 3*time.Second)

	first := dialRuntimeNode(t, r, "a")
	second := dialRuntimeNode(t, r, "b")
	if first.RemoteAddr().String() == second.RemoteAddr().String() {
		t.Fatal("two nodes share a listener")
	}
	assertSocksEcho(t, first, "a")
	assertSocksEcho(t, second, "b")
	verifyLiveConfig(t, ctx, path, filepath.Dir(r.configPath), r.configPath)
	_, portText, err := net.SplitHostPort(first.RemoteAddr().String())
	if err != nil {
		t.Fatal("invalid live listener address")
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal("invalid live listener port")
	}
	wrong := NewCredentials()
	if err := Handshake(ctx, port, wrong.User, wrong.Password, time.Second); err == nil {
		t.Fatal("pinned Mihomo accepted unexpected credentials")
	}
	if _, err := r.Delay(ctx, "a"); err != nil {
		t.Fatal(err)
	}

	r.Forget("b")
	assertConnClosed(t, second)
	// Delay waits for the pending reload, then uses the updated kernel.
	if _, err := r.Delay(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	assertRuntimeConfig(t, r, []string{"a"}, []string{"a"})
	assertSocksEcho(t, first, "a")
}

func startLiveTestOutbound(t *testing.T, id, target string) *config.MihomoNode {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveLiveTestOutbound(conn, id, target)
		}
	}()
	return &config.MihomoNode{ID: id, Proxy: map[string]any{
		"type": "socks5", "server": "127.0.0.1", "port": ln.Addr().(*net.TCPAddr).Port,
	}}
}

func serveLiveTestOutbound(conn net.Conn, id, target string) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	var header [4]byte
	if _, err := io.ReadFull(conn, header[:2]); err != nil || header[0] != 5 {
		return
	}
	if _, err := io.CopyN(io.Discard, conn, int64(header[1])); err != nil {
		return
	}
	if _, err := conn.Write([]byte{5, 0}); err != nil {
		return
	}
	if _, err := io.ReadFull(conn, header[:]); err != nil || header[1] != 1 {
		return
	}
	var host string
	switch header[3] {
	case 1:
		address := make(net.IP, 4)
		if _, err := io.ReadFull(conn, address); err != nil {
			return
		}
		host = address.String()
	case 3:
		if _, err := io.ReadFull(conn, header[:1]); err != nil {
			return
		}
		name := make([]byte, int(header[0]))
		if _, err := io.ReadFull(conn, name); err != nil {
			return
		}
		host = string(name)
	default:
		return
	}
	if _, err := io.ReadFull(conn, header[:2]); err != nil {
		return
	}
	addr := net.JoinHostPort(host, strconv.Itoa(int(header[0])<<8|int(header[1])))
	if addr != target && addr != echoAddr {
		return
	}
	if _, err := conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
		return
	}
	if addr == target {
		upstream, err := net.DialTimeout("tcp", target, time.Second)
		if err != nil {
			return
		}
		defer upstream.Close()
		go io.Copy(upstream, conn)
		io.Copy(conn, upstream)
		return
	}
	var ping [4]byte
	for {
		if _, err := io.ReadFull(conn, ping[:]); err != nil {
			return
		}
		if _, err := io.WriteString(conn, id+":"+string(ping[:])); err != nil {
			return
		}
	}
}

func verifyLiveConfig(t *testing.T, ctx context.Context, exe, dir, file string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, exe, "-t", "-d", dir, "-f", file)
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		t.Fatal("pinned Mihomo rejected the generated config")
	}
}

type liveTestKernel struct{ exe string }

func (k *liveTestKernel) start(ctx context.Context, dir, file string, port int, secret string) (running, error) {
	cmd := exec.Command(k.exe, "-d", dir, "-f", file)
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &liveTestProcess{
		cmd: cmd, addr: "http://" + loopbackAddr(port), secret: secret, ended: make(chan struct{}),
		client: &http.Client{Transport: &http.Transport{}, Timeout: time.Second},
	}
	go func() {
		p.exitErr = cmd.Wait()
		close(p.ended)
	}()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := p.request(ctx, http.MethodGet, "/version", "", http.StatusOK); err == nil {
			return p, nil
		}
		select {
		case <-p.ended:
			p.stop()
			return nil, errors.New("pinned Mihomo exited during startup")
		case <-ctx.Done():
			p.stop()
			return nil, errors.New("pinned Mihomo did not become ready")
		case <-tick.C:
		}
	}
}

type liveTestProcess struct {
	cmd     *exec.Cmd
	client  *http.Client
	addr    string
	secret  string
	ended   chan struct{}
	exitErr error
	stopOne sync.Once
}

func (p *liveTestProcess) request(ctx context.Context, method, path, body string, want int) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, p.addr+path, strings.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid pinned Mihomo test request")
	}
	req.Header.Set("Authorization", "Bearer "+p.secret)
	req.Header.Set("Content-Type", "application/json")
	response, err := p.client.Do(req)
	if err != nil {
		return nil, errors.New("pinned Mihomo API request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != want {
		return nil, errors.New("unexpected pinned Mihomo API status " + strconv.Itoa(response.StatusCode))
	}
	return io.ReadAll(response.Body)
}

func (p *liveTestProcess) reload(ctx context.Context, path string) error {
	_, err := p.request(ctx, http.MethodPut, "/configs?force=true", `{"path":`+strconv.Quote(path)+`}`, http.StatusNoContent)
	return err
}

func (p *liveTestProcess) delay(ctx context.Context, name, target string, timeout time.Duration) (time.Duration, error) {
	query := url.Values{"url": {target}, "timeout": {strconv.FormatInt(timeout.Milliseconds(), 10)}}
	body, err := p.request(ctx, http.MethodGet, "/proxies/"+url.PathEscape(name)+"/delay?"+query.Encode(), "", http.StatusOK)
	if err != nil {
		return 0, err
	}
	var result struct {
		Delay *int `json:"delay"`
	}
	if err := json.Unmarshal(body, &result); err != nil || result.Delay == nil {
		return 0, errors.New("invalid pinned Mihomo delay result")
	}
	return time.Duration(*result.Delay) * time.Millisecond, nil
}

func (p *liveTestProcess) done() <-chan struct{} { return p.ended }
func (p *liveTestProcess) err() error            { return p.exitErr }

func (p *liveTestProcess) stop() {
	p.stopOne.Do(func() {
		p.cmd.Process.Kill()
		<-p.ended
		p.client.CloseIdleConnections()
	})
}
