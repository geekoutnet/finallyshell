package subscription

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Set FINALLYSHELL_TEST_MIHOMO to the absolute path of the pinned executable
// to check the fixture maps without starting a running kernel.
func checkPinnedKernel(t *testing.T, entry *Entry) {
	t.Helper()
	exe := os.Getenv("FINALLYSHELL_TEST_MIHOMO")
	if exe == "" {
		return
	}
	if !filepath.IsAbs(exe) || !entry.OK() {
		t.Fatal("invalid kernel path or proxy fixture")
	}
	proxy := maps.Clone(entry.Proxy)
	proxy["name"] = "fixture"
	data, err := json.Marshal(map[string]any{
		"allow-lan": false, "bind-address": "127.0.0.1", "geo-auto-update": false,
		"tun": map[string]bool{"enable": false}, "dns": map[string]bool{"enable": false},
		"proxies": []map[string]any{proxy}, "rules": []string{"MATCH,REJECT"},
	})
	if err != nil {
		t.Fatal("cannot encode proxy fixture")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal("cannot write proxy fixture")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-t", "-d", dir, "-f", file)
	if err := cmd.Run(); err != nil {
		t.Fatal("Mihomo rejected the proxy fixture or could not run")
	}
}
