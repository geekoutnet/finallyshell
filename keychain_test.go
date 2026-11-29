package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"finallyshell/internal/config"
	"finallyshell/internal/secretfile"
)

// On macOS the passwords go to an encrypted file of the config folder. The
// first run with it has the syncs bring the passwords back (their bases no
// longer this device's), once; then the store opens as it is.
func TestFileSecrets(t *testing.T) {
	old := fileSecrets
	fileSecrets = true
	t.Cleanup(func() { fileSecrets = old })
	t.Setenv("FINALLYSHELL_DIR", t.TempDir())
	own := config.SyncState{Remote: "gist x", Base: []byte(`{}`), Secrets: true}
	if err := config.SaveSyncStateFile(config.AccountSyncStateName, own); err != nil {
		t.Fatal(err)
	}

	p := &platform{secrets: openSecrets()}
	if config.LoadSyncStateFile(config.AccountSyncStateName).Secrets {
		t.Error("the new store left the account's sync taking its base's passwords for this device's")
	}
	if _, ok, err := p.SecretGet("host/h1/password"); ok || err != nil {
		t.Fatalf("new store: %v, %v", ok, err)
	}
	if err := p.SecretSet("host/h1/password", "pw"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(config.Dir(), secretfile.DataName)); err != nil {
		t.Errorf("not in the config folder: %v", err)
	}

	// The next run: no reset, the password is there.
	if err := config.SaveSyncStateFile(config.AccountSyncStateName, own); err != nil {
		t.Fatal(err)
	}
	q := &platform{secrets: openSecrets()}
	if !config.LoadSyncStateFile(config.AccountSyncStateName).Secrets {
		t.Error("an existing store reset the sync again")
	}
	if v, ok, err := q.SecretGet("host/h1/password"); v != "pw" || !ok || err != nil {
		t.Fatalf("next run: %q, %v, %v", v, ok, err)
	}
	if err := q.SecretDelete("host/h1/password"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := q.SecretGet("host/h1/password"); ok {
		t.Error("deleted, still there")
	}

	// A store that is not open is none, for the app (errors.ErrUnsupported):
	// the passwords stay in memory, never taken for deleted.
	var none platform
	if _, _, err := none.SecretGet("host/h1/password"); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("no store: %v", err)
	}
}
