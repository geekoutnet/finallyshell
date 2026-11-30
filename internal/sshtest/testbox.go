package sshtest

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// DialRootTestbox connects only to an opted-in, named testbox clone with a
// pinned host key. Read FINALLYSHELL_TESTBOX_HOST_KEY from the clone's
// /etc/ssh/ssh_host_ed25519_key.pub through the local testbox tooling.
func DialRootTestbox(t testing.TB) *ssh.Client {
	t.Helper()
	spec := os.Getenv("FINALLYSHELL_TEST_SSH")
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" || spec == "" {
		t.Skip("live tests require the testbox SSH settings and mutation opt-in")
	}
	name := os.Getenv("FINALLYSHELL_TESTBOX_NAME")
	fingerprint := os.Getenv("FINALLYSHELL_TESTBOX_HOST_KEY")
	at := strings.LastIndexByte(spec, '@')
	if at < 0 {
		t.Fatal("expected the loopback root endpoint of a testbox clone")
	}
	user, pass, _ := strings.Cut(spec[:at], ":")
	endpoint := spec[at+1:]
	host, port, err := net.SplitHostPort(endpoint)
	number, portErr := strconv.Atoi(port)
	digest, digestErr := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(fingerprint, "SHA256:"))
	if err != nil || host != "127.0.0.1" || user != "root" || pass == "" ||
		portErr != nil || number < 1 || number > 65535 || number == 2222 || !strings.HasPrefix(fingerprint, "SHA256:") ||
		digestErr != nil || len(digest) != 32 ||
		!regexp.MustCompile(`^fs-testbox-[1-9][0-9]*$`).MatchString(name) {
		t.Fatal("expected the loopback root endpoint, exact name, and host key fingerprint of a testbox clone")
	}
	client, err := ssh.Dial("tcp", endpoint, &ssh.ClientConfig{
		User: user, Auth: []ssh.AuthMethod{ssh.Password(pass)}, Timeout: 10 * time.Second,
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != fingerprint {
				return errors.New("SSH host key does not identify the specified testbox clone")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("connect to testbox clone: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	// Keep the post-login hostname check bounded too.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()
	session, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if out, err := session.Output("hostname"); err != nil || strings.TrimSpace(string(out)) != name {
		t.Fatal("SSH hostname does not identify the specified testbox clone")
	}
	return client
}
