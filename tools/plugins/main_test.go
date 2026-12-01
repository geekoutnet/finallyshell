package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/pluginhost"
)

func TestSigningKeyMatchesThePublicKey(t *testing.T) {
	key, err := os.ReadFile("signing.key")
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"plugins":[]}`)
	sig, err := pluginhost.Sign(data, string(key))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pluginhost.ParseIndex(data, sig); err != nil {
		t.Fatal(err)
	}
}

func TestNextVersion(t *testing.T) {
	for how, want := range map[string]string{"patch": "1.2.4", "minor": "1.3.0", "major": "2.0.0", "1.10.0": "1.10.0", "v1.2.9": "1.2.9"} {
		if got, err := nextVersion("1.2.3", how); err != nil || got != want {
			t.Errorf("%s: %q %v", how, got, err)
		}
	}
	for _, how := range []string{"1.2.3", "1.2.2", "1.3", "huge"} {
		if _, err := nextVersion("1.2.3", how); err == nil {
			t.Errorf("%s accepted", how)
		}
	}
}

func TestAddVersion(t *testing.T) {
	p, err := pluginhost.Load(filepath.Join("..", "..", "plugins", "ossfs"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	x := &pluginhost.Index{}
	if err := addVersion(x, p, []byte("zip"), now); err != nil {
		t.Fatal(err)
	}
	v := x.Plugin("ossfs").Latest()
	if v.File != "ossfs-"+p.Version+".zip" || v.Size != 3 || v.Published != "2026-12-01T00:00:00Z" || !v.Permissions.Can("root") {
		t.Fatalf("version = %+v", v)
	}
	if err := addVersion(x, p, []byte("zip2"), now); err == nil || !strings.Contains(err.Error(), "published already") {
		t.Fatalf("again: %v", err)
	}
	older := *p
	older.Version = "0.9.0"
	if err := addVersion(x, &older, []byte("zip"), now); err == nil {
		t.Fatal("an older version was published")
	}
	newer := *p
	newer.Version = "9.0.0"
	if err := addVersion(x, &newer, []byte("zip3"), now); err != nil || x.Plugin("ossfs").Latest().Version != "9.0.0" || len(x.Plugins) != 1 {
		t.Fatal(err, x)
	}
}
