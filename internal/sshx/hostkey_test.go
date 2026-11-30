package sshx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"finallyshell/internal/config"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// TestTrustHostKey: a changed host key fails with the new key's record,
// and trusting it replaces the host's old keys, plain or hashed, keeping
// every other line.
func TestTrustHostKey(t *testing.T) {
	newKey := func() ssh.PublicKey {
		public, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		key, err := ssh.NewPublicKey(public)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	host := knownhosts.Normalize("203.0.113.7:22")
	old, other, current := newKey(), newKey(), newKey()
	path := filepath.Join(t.TempDir(), "known_hosts")
	lines := []string{
		"# my servers",
		knownhosts.Line([]string{host}, old),
		knownhosts.Line([]string{knownhosts.HashHostname(host)}, old),
		knownhosts.Line([]string{"other.example"}, other),
		"@revoked " + knownhosts.Line([]string{host}, other),
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	addr := &net.TCPAddr{IP: net.ParseIP("203.0.113.7"), Port: 22}
	connect := func(key ssh.PublicKey) error {
		hostKey, err := hostKeyCallback(t.Context(), Options{KnownHosts: path}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return hostKey("203.0.113.7:22", addr, key)
	}
	err := connect(current)
	var changed *HostKeyChangedError
	if !errors.As(err, &changed) {
		t.Fatalf("a changed key: %v", err)
	}
	if changed.Host != host || changed.Line != knownhosts.Line([]string{host}, current) {
		t.Fatalf("the new key's record: %q %q", changed.Host, changed.Line)
	}

	if err := TrustHostKey(changed); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{lines[0], lines[3], lines[4], changed.Line}
	if got := strings.Split(strings.TrimSpace(string(data)), "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("known_hosts after trusting:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if err := connect(current); err != nil {
		t.Fatalf("the trusted key: %v", err)
	}
}

func TestDialWithPeerDirect(t *testing.T) {
	srv := startServer(t, false)
	h := target(srv, nil)
	var asked []string
	opts := testOptions(t, "secret", &asked)
	want := PeerIdentity{Endpoint: srv.addr, Fingerprint: srv.fingerprint}
	checkDialPeer(t, h, opts, want)
	if !slices.Equal(asked, []string{srv.addr}) {
		t.Fatalf("asked about %v", asked)
	}
	// The next connection must report the actual key even without a prompt.
	opts.AskHostKey = nil
	checkDialPeer(t, h, opts, want)
}

func TestDialWithPeerIPv6(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	srv := serveTestSSH(t, ln, false)
	h := target(srv, nil)
	h.Addr = "0:0:0:0:0:0:0:1"
	checkDialPeer(t, h, testOptions(t, "secret", new([]string)), PeerIdentity{Endpoint: srv.addr, Fingerprint: srv.fingerprint})
}

func TestDialWithPeerProxy(t *testing.T) {
	srv := startServer(t, false)
	socks := startSOCKS(t, "", "")
	h := target(srv, &config.ProxyConfig{Kind: config.ProxySOCKS5, Addr: socks.host, Port: socks.port})
	h.Addr = "ssh.internal" // The proxy, not local DNS, resolves this name.
	endpoint := net.JoinHostPort(h.Addr, strconv.Itoa(srv.port))
	checkDialPeer(t, h, testOptions(t, "secret", new([]string)), PeerIdentity{Endpoint: endpoint, Fingerprint: srv.fingerprint})
}

func TestDialWithPeerJump(t *testing.T) {
	outer, inner, srv := startServer(t, true), startServer(t, true), startServer(t, false)
	outerHost, innerHost := target(outer, nil), target(inner, nil)
	outerHost.ID, innerHost.ID = "outer", "inner"
	innerHost.Proxy = &config.ProxyConfig{Kind: config.ProxyJump, JumpHost: outerHost.ID}
	h := target(srv, &config.ProxyConfig{Kind: config.ProxyJump, JumpHost: innerHost.ID})
	var asked []string
	opts := testOptions(t, "secret", &asked)
	innerOpts := opts
	innerOpts.Jump = &Hop{Host: outerHost, Options: opts}
	opts.Jump = &Hop{Host: innerHost, Options: innerOpts}
	checkDialPeer(t, h, opts, PeerIdentity{Endpoint: srv.addr, Fingerprint: srv.fingerprint})
	if !slices.Equal(asked, []string{outer.addr, inner.addr, srv.addr}) {
		t.Fatalf("asked about %v", asked)
	}
}

func TestDialWithPeerSelfJump(t *testing.T) {
	srv := startServer(t, true)
	jump := target(srv, nil)
	jump.ID = "jump"
	h := target(srv, &config.ProxyConfig{Kind: config.ProxyJump, JumpHost: jump.ID})
	var asked []string
	opts := testOptions(t, "secret", &asked)
	opts.Jump = &Hop{Host: jump, Options: opts}
	opts.AskHostKey = nil // The destination must see the key just saved by the jump.
	checkDialPeer(t, h, opts, PeerIdentity{Endpoint: srv.addr, Fingerprint: srv.fingerprint})
	if !slices.Equal(asked, []string{srv.addr}) {
		t.Fatalf("asked about %v", asked)
	}
}

func TestDialWithPeerCanceled(t *testing.T) {
	srv := startServer(t, false)
	opts := testOptions(t, "secret", new([]string))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Cancel while the initial host key has yet to be confirmed.
	asked := make(chan *HostKeyQuestion, 1)
	opts.AskHostKey = func(q *HostKeyQuestion) {
		asked <- q
		cancel()
	}
	type result struct {
		client *ssh.Client
		peer   PeerIdentity
		err    error
	}
	done := make(chan result, 1)
	h := target(srv, nil)
	go func() {
		client, peer, err := DialWithPeer(ctx, h, opts)
		done <- result{client, peer, err}
	}()
	select {
	case r := <-done:
		if r.client != nil {
			r.client.Close()
		}
		if !errors.Is(r.err, context.Canceled) || r.client != nil || r.peer != (PeerIdentity{}) {
			t.Fatalf("want canceled attempt without client or peer, got client=%t, peer=%+v, err=%v", r.client != nil, r.peer, r.err)
		}
	case <-time.After(time.Second):
		select {
		case q := <-asked:
			q.Answer <- false
		default:
		}
		t.Fatal("dial did not stop after cancellation")
	}
}

func TestDialWithPeerRekeyBeforeAuthentication(t *testing.T) {
	signer := newPeerTestSigner(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var asked []string
	opts := testOptions(t, "secret", &asked)
	check, err := hostKeyCallback(ctx, opts, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2200}
	for range 2 {
		if err := check(addr.String(), addr, signer.PublicKey()); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	if err := check(addr.String(), addr, signer.PublicKey()); !errors.Is(err, context.Canceled) {
		t.Errorf("after cancellation during authentication: %v", err)
	}
	if len(asked) != 1 {
		t.Errorf("asked %d times, want 1", len(asked))
	}
}

func TestDialWithPeerRekeyAfterAuthentication(t *testing.T) {
	for _, rotate := range []bool{false, true} {
		name := "same key"
		if rotate {
			name = "changed key"
		}
		t.Run(name, func(t *testing.T) {
			signer := &peerRekeySigner{original: newPeerTestSigner(t), next: newPeerTestSigner(t)}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			srv := &testServer{addr: ln.Addr().String()}
			srv.host, srv.port = splitAddr(t, srv.addr)
			cfg := &ssh.ServerConfig{Config: ssh.Config{RekeyThreshold: 1024}, NoClientAuth: true}
			cfg.AddHostKey(signer)
			go func() {
				if conn, err := ln.Accept(); err == nil {
					conn.SetDeadline(time.Now().Add(5 * time.Second))
					srv.serve(conn, cfg)
				}
			}()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var asked atomic.Int32
			opts := testOptions(t, "secret", new([]string))
			opts.AskHostKey = func(q *HostKeyQuestion) { asked.Add(1); q.Answer <- true }
			client, peer, err := DialWithPeer(ctx, target(srv, nil), opts)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			cancel() // A connection already returned must not use the attempt context.
			signer.rotate.Store(rotate)
			before := signer.signed.Load()
			for range 3 {
				_, _, err = client.SendRequest("ping", true, make([]byte, 4096))
				if err != nil {
					break
				}
			}
			if signer.signed.Load() <= before {
				t.Fatal("server did not renegotiate the host key")
			}
			if (err != nil) != rotate {
				t.Errorf("rekey with changed=%t returned %v", rotate, err)
			}
			if asked.Load() != 1 || peer.Fingerprint != ssh.FingerprintSHA256(signer.original.PublicKey()) {
				t.Errorf("prompts=%d, peer=%+v", asked.Load(), peer)
			}
		})
	}
}

func newPeerTestSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

type peerRekeySigner struct {
	original, next ssh.Signer
	rotate         atomic.Bool
	signed         atomic.Int32
}

func (s *peerRekeySigner) key() ssh.Signer {
	if s.rotate.Load() {
		return s.next
	}
	return s.original
}

func (s *peerRekeySigner) PublicKey() ssh.PublicKey { return s.key().PublicKey() }

func (s *peerRekeySigner) Sign(r io.Reader, data []byte) (*ssh.Signature, error) {
	s.signed.Add(1)
	return s.key().Sign(r, data)
}

func TestDialWithPeerAuthFailure(t *testing.T) {
	srv := startServer(t, false)
	var asked []string
	client, peer, err := DialWithPeer(t.Context(), target(srv, nil), testOptions(t, "nope", &asked))
	if client != nil {
		client.Close()
	}
	if client != nil || peer != (PeerIdentity{}) || err == nil || Classify(err) != "auth" {
		t.Fatalf("want authentication error without client or peer, got client=%t, peer=%+v, err=%v", client != nil, peer, err)
	}
	if !slices.Equal(asked, []string{srv.addr}) {
		t.Fatalf("the key was not accepted before authentication: asked %v", asked)
	}
}

func checkDialPeer(t *testing.T, h *config.Host, opts Options, want PeerIdentity) {
	t.Helper()
	client, peer, err := DialWithPeer(t.Context(), h, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ping(t, client)
	if peer != want {
		t.Fatalf("peer = %+v, want %+v", peer, want)
	}
}
