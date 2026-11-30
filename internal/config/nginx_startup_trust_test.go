package config

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNginxStartupTrustBindsEndpointAndSSHKey(t *testing.T) {
	file := filepath.Join(t.TempDir(), "nginx-startup-trust.tsv")
	key := bytes.Repeat([]byte{1}, ed25519.PublicKeySize)
	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	const endpoint = "nginx.example:22"
	row := endpoint + "\t" + fingerprint + "\t" + base64.StdEncoding.EncodeToString(key)
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const header = "FINALLYSHELL_NGINX_STARTUP_TRUST_V1\n"
	write(header + row + "\n")
	got, err := readNginxStartupTrust(file, endpoint, fingerprint)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("binding = %x, %v; want configured public key", got, err)
	}
	for _, peer := range [][2]string{{"jump.example:22", fingerprint}, {endpoint, "SHA256:" + base64.RawStdEncoding.EncodeToString(key)}} {
		if _, err := readNginxStartupTrust(file, peer[0], peer[1]); err == nil {
			t.Fatal("a different endpoint or accepted SSH key inherited the binding")
		}
	}
	for _, tc := range []struct{ name, body string }{
		{"removed", header},
		{"duplicate", header + row + "\n" + row + "\n"},
		{"invalid key", header + endpoint + "\t" + fingerprint + "\tAAAA\n"},
		{"unknown version", "FINALLYSHELL_NGINX_STARTUP_TRUST_V2\n" + row + "\n"},
		{"oversized", header + row + "\n" + strings.Repeat("x", 64<<10)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(tc.body)
			if _, err := readNginxStartupTrust(file, endpoint, fingerprint); err == nil {
				t.Fatal("invalid trust file allowed a binding")
			}
		})
	}
}
