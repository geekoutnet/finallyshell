package config

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const nginxStartupTrustFile = "nginx-startup-trust.tsv"

var errNginxStartupTrust = errors.New("no valid local Nginx startup trust binding")

// ReadNginxStartupTrust reads an operator-provisioned binding from local-only
// storage. Accepting a replacement SSH key never updates this binding.
func ReadNginxStartupTrust(endpoint, fingerprint string) (ed25519.PublicKey, error) {
	return readNginxStartupTrust(filepath.Join(Dir(), nginxStartupTrustFile), endpoint, fingerprint)
}

func readNginxStartupTrust(path, endpoint, fingerprint string) (ed25519.PublicKey, error) {
	const limit = 64 << 10
	const header = "FINALLYSHELL_NGINX_STARTUP_TRUST_V1\n"
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errNginxStartupTrust
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errNginxStartupTrust
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, errNginxStartupTrust
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit || !utf8.Valid(data) {
		return nil, errNginxStartupTrust
	}
	body, ok := strings.CutPrefix(strings.ReplaceAll(string(data), "\r\n", "\n"), header)
	if !ok {
		return nil, errNginxStartupTrust
	}
	seen := make(map[string]bool)
	var match ed25519.PublicKey
	for row := range strings.SplitSeq(strings.TrimSuffix(body, "\n"), "\n") {
		if body == "" {
			break
		}
		fields := strings.Split(row, "\t")
		if len(fields) != 3 || !validNginxTrustEndpoint(fields[0]) || seen[fields[0]] {
			return nil, errNginxStartupTrust
		}
		seen[fields[0]] = true
		digest, ok := strings.CutPrefix(fields[1], "SHA256:")
		raw, err := base64.RawStdEncoding.Strict().DecodeString(digest)
		if !ok || err != nil || len(raw) != sha256.Size || base64.RawStdEncoding.EncodeToString(raw) != digest {
			return nil, errNginxStartupTrust
		}
		key, err := base64.StdEncoding.Strict().DecodeString(fields[2])
		if err != nil || len(key) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(key) != fields[2] {
			return nil, errNginxStartupTrust
		}
		if fields[0] == endpoint && fields[1] == fingerprint {
			match = ed25519.PublicKey(key)
		}
	}
	if match == nil {
		return nil, errNginxStartupTrust
	}
	return match, nil
}

func validNginxTrustEndpoint(endpoint string) bool {
	if len(endpoint) > 320 || strings.ContainsFunc(endpoint, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return false
	}
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil || host == "" {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0 && strconv.FormatUint(n, 10) == port
}
