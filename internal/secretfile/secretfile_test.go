package secretfile

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func open(t *testing.T, dir string) (*Store, int) {
	t.Helper()
	resets := 0
	s, err := Open(dir, func() error { resets++; return nil })
	if err != nil {
		t.Fatal(err)
	}
	return s, resets
}

func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, resets := open(t, dir)
	if resets != 1 {
		t.Errorf("a new store reset %d times, want 1", resets)
	}
	if _, ok, err := s.Get("host/h1/password"); ok || err != nil {
		t.Fatalf("Get of nothing = %v, %v", ok, err)
	}
	if err := s.Set("host/h1/password", "pa ss/wörd 🔑"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("host/h2/password", "second"); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := s.Get("host/h1/password"); v != "pa ss/wörd 🔑" || !ok || err != nil {
		t.Fatalf("Get = %q, %v, %v", v, ok, err)
	}
	if err := s.Delete("host/h1/password"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("host/never/password"); err != nil {
		t.Errorf("deleting nothing: %v", err)
	}
	if _, ok, _ := s.Get("host/h1/password"); ok {
		t.Error("deleted, still there")
	}

	// Reopened, as the next run does: what was kept stays, no reset.
	again, resets := open(t, dir)
	if resets != 0 {
		t.Errorf("reopening reset %d times", resets)
	}
	if v, ok, err := again.Get("host/h2/password"); v != "second" || !ok || err != nil {
		t.Fatalf("after reopening: %q, %v, %v", v, ok, err)
	}
}

// The passwords are not in the file as they are, nor is the key there.
func TestEncrypted(t *testing.T) {
	dir := t.TempDir()
	s, _ := open(t, dir)
	if err := s.Set("host/h1/password", "plain-secret-value"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, DataName))
	if err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(filepath.Join(dir, KeyName))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range [][]byte{[]byte("plain-secret-value"), []byte("host/h1"), key} {
		if bytes.Contains(data, leak) {
			t.Errorf("the file holds %q in the clear", leak)
		}
	}
	if runtime.GOOS != "windows" {
		for _, name := range []string{DataName, KeyName} {
			st, err := os.Stat(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			if perm := st.Mode().Perm(); perm != 0o600 {
				t.Errorf("%s is %o, want 600", name, perm)
			}
		}
	}
}

// A file that no longer opens (damaged, or its key lost) is kept aside
// and the store starts empty, resetting first: it never fails every read
// nor is written over.
func TestUnreadableFile(t *testing.T) {
	for name, damage := range map[string]func(dir string){
		"damaged": func(dir string) {
			os.WriteFile(filepath.Join(dir, DataName), []byte("not a secret file"), 0o600)
		},
		"other key": func(dir string) {
			os.WriteFile(filepath.Join(dir, KeyName), bytes.Repeat([]byte{7}, 32), 0o600)
		},
		"key lost": func(dir string) { os.Remove(filepath.Join(dir, KeyName)) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			s, _ := open(t, dir)
			if err := s.Set("host/h1/password", "old"); err != nil {
				t.Fatal(err)
			}
			damage(dir)
			again, resets := open(t, dir)
			if resets != 1 {
				t.Errorf("reset %d times, want 1", resets)
			}
			if _, ok, err := again.Get("host/h1/password"); ok || err != nil {
				t.Errorf("Get = %v, %v; want an empty store", ok, err)
			}
			kept, _ := filepath.Glob(filepath.Join(dir, DataName+".unreadable-*"))
			if name != "key lost" && len(kept) != 1 {
				t.Errorf("the unreadable file was not kept aside: %v", kept)
			}
			if err := again.Set("host/h2/password", "new"); err != nil {
				t.Fatal(err)
			}
			if v, ok, _ := again.Get("host/h2/password"); v != "new" || !ok {
				t.Errorf("the new store does not keep secrets: %q, %v", v, ok)
			}
		})
	}
}

// A reset that fails makes no store: the next run resets again, rather
// than finding a store whose passwords a sync would take for deleted.
func TestResetFails(t *testing.T) {
	dir := t.TempDir()
	failed := errors.New("cannot save the sync state")
	if _, err := Open(dir, func() error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("Open = %v, want the reset's error", err)
	}
	if _, err := os.Stat(filepath.Join(dir, DataName)); !os.IsNotExist(err) {
		t.Errorf("a store was made after the reset failed: %v", err)
	}
	if _, resets := open(t, dir); resets != 1 {
		t.Errorf("the next open reset %d times, want 1", resets)
	}
}

// Writes at once, from the app's goroutines, lose none: each Set reads
// the file, changes it and writes it whole under the store's lock. The app
// runs one instance (the single instance lock), so one store writes.
func TestConcurrent(t *testing.T) {
	dir := t.TempDir()
	s, _ := open(t, dir)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Set(fmt.Sprintf("host/h%d/password", i), "v"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	again, _ := open(t, dir)
	for i := range 40 {
		if _, ok, err := again.Get(fmt.Sprintf("host/h%d/password", i)); !ok || err != nil {
			t.Errorf("secret %d lost: %v, %v", i, ok, err)
		}
	}
}
