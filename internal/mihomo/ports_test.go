package mihomo

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"
)

func TestFreePort(t *testing.T) {
	port, err := FreePort()
	if err != nil || port <= 0 {
		t.Fatalf("FreePort = %d, %v", port, err)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal("FreePort did not release the socket")
	}
	ln.Close()
}

func TestHandshake(t *testing.T) {
	cred := NewCredentials()
	for _, test := range []struct {
		name   string
		method byte
		status byte
		ok     bool
	}{
		{"accepted", 2, 0, true},
		{"bad credentials", 2, 1, false},
		{"no authentication", 0, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			port, result := testSOCKSPeer(t, func(conn net.Conn) error {
				var greeting [3]byte
				if _, err := io.ReadFull(conn, greeting[:]); err != nil || greeting != [3]byte{5, 1, 2} {
					return errors.New("client did not offer only username and password authentication")
				}
				if _, err := conn.Write([]byte{5, test.method}); err != nil {
					return err
				}
				if test.method == 2 {
					if !testSOCKSReadAuth(conn, cred.User, cred.Password) {
						return errors.New("incorrect RFC 1929 request")
					}
					if _, err := conn.Write([]byte{1, test.status}); err != nil {
						return err
					}
				}
				var next [1]byte
				if n, err := conn.Read(next[:]); n != 0 || !errors.Is(err, io.EOF) {
					return errors.New("client did not close after authentication")
				}
				return nil
			})
			err := Handshake(t.Context(), port, cred.User, cred.Password, time.Second)
			if (err == nil) != test.ok {
				t.Fatal("unexpected authentication result")
			}
			waitSOCKSPeer(t, result)
		})
	}
}

func TestHandshakeCancellation(t *testing.T) {
	cred := NewCredentials()
	greeted := make(chan struct{})
	port, result := testSOCKSPeer(t, func(conn net.Conn) error {
		var message [3]byte
		if _, err := io.ReadFull(conn, message[:]); err != nil {
			return err
		}
		close(greeted)
		_, err := conn.Read(message[:])
		if !errors.Is(err, io.EOF) {
			return errors.New("client did not close after cancellation")
		}
		return nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		select {
		case <-greeted:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := Handshake(ctx, port, cred.User, cred.Password, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatal("handshake did not report cancellation")
	}
	waitSOCKSPeer(t, result)
}

func waitSOCKSPeer(t *testing.T, result <-chan error) {
	t.Helper()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SOCKS peer did not finish")
	}
}

func testSOCKSPeer(t *testing.T, serve func(net.Conn) error) (int, <-chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	result := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(2 * time.Second))
			err = serve(conn)
		}
		result <- err
	}()
	return ln.Addr().(*net.TCPAddr).Port, result
}

func testSOCKSReadAuth(conn net.Conn, user, pass string) bool {
	var header [2]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil || header[0] != 1 {
		return false
	}
	username := make([]byte, int(header[1]))
	if _, err := io.ReadFull(conn, username); err != nil {
		return false
	}
	if _, err := io.ReadFull(conn, header[:1]); err != nil {
		return false
	}
	password := make([]byte, int(header[0]))
	if _, err := io.ReadFull(conn, password); err != nil {
		return false
	}
	return string(username) == user && string(password) == pass
}
