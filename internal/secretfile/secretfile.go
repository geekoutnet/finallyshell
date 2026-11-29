// Package secretfile keeps secrets in a file of the app's config folder,
// encrypted with a key kept in another file next to it. It is the
// credential store on macOS, where the login keychain asks for the
// keychain's password each time a build that is not signed with a
// Developer ID, so whose signature every update changes, reads what an
// earlier build stored: once for each password.
//
// The secrets are as safe as the files' permissions (0600) make them, as
// ~/.ssh keeps private keys: the data file alone, copied or shown, reveals
// nothing; a program that runs as the user can read both files.
//
// The app runs one instance (its single instance lock), so one Store
// writes the files: each change reads the file, changes it and writes it
// whole, under the Store's lock.
package secretfile

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The files, in the folder Open is given.
const (
	KeyName  = "secrets.key" // the 32-byte AES-256 key
	DataName = "secrets.enc" // version, nonce, the sealed JSON of the secrets
)

const (
	keySize = 32
	version = 1
)

// additional is the data sealed with the secrets, so that no other file
// sealed with the key opens as them.
var additional = []byte("finallyshell secrets v1")

// Store is the secrets of a folder.
type Store struct {
	mu   sync.Mutex
	dir  string
	aead cipher.AEAD
}

// Open opens the store of dir. When there is none, as on the first run, or
// none that opens (a damaged file, which is kept aside as
// secrets.enc.unreadable-<time>, or its key lost), reset runs and then an
// empty store is made: reset forgets what the app took the store to hold,
// as a sync's base, before the store holds nothing. When reset fails,
// Open makes no store and returns its error, so that the next run resets
// again.
func Open(dir string, reset func() error) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir}
	key, err := os.ReadFile(s.path(KeyName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err // never written over: the data may open with it
	}
	if err == nil && len(key) == keySize {
		if s.aead, err = newAEAD(key); err != nil {
			return nil, err
		}
		if _, err = s.load(); err == nil {
			return s, nil
		}
	} else {
		key, s.aead = nil, nil
	}
	if !errors.Is(err, os.ErrNotExist) || s.aead == nil {
		if err := s.keepAside(); err != nil {
			return nil, err
		}
	}
	if err := reset(); err != nil {
		return nil, err
	}
	if key == nil {
		key = make([]byte, keySize)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if s.aead, err = newAEAD(key); err != nil {
			return nil, err
		}
		if err := writeFile(s.path(KeyName), key); err != nil {
			return nil, err
		}
	}
	if err := s.save(map[string]string{}); err != nil {
		return nil, err
	}
	return s, nil
}

// Get returns the secret of key, with ok false when there is none. An
// error is a store that did not read: never taken for one without it.
func (s *Store) Get(key string) (value string, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.load()
	if err != nil {
		return "", false, err
	}
	value, ok = m[key]
	return value, ok, nil
}

// Set keeps value under key, replacing what it had.
func (s *Store) Set(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.load()
	if err != nil {
		return err
	}
	m[key] = value
	return s.save(m)
}

// Delete removes the secret of key; deleting one there is not is no
// error.
func (s *Store) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.load()
	if err != nil {
		return err
	}
	if _, ok := m[key]; !ok {
		return nil
	}
	delete(m, key)
	return s.save(m)
}

func (s *Store) path(name string) string { return filepath.Join(s.dir, name) }

// load reads and opens the data file. A missing file is an error too: the
// store had one since Open.
func (s *Store) load() (map[string]string, error) {
	data, err := os.ReadFile(s.path(DataName))
	if err != nil {
		return nil, err
	}
	n := s.aead.NonceSize()
	if len(data) < 1+n || data[0] != version {
		return nil, fmt.Errorf("secretfile: %s is not a secret file", DataName)
	}
	plain, err := s.aead.Open(nil, data[1:1+n], data[1+n:], additional)
	if err != nil {
		return nil, fmt.Errorf("secretfile: %s does not open with %s", DataName, KeyName)
	}
	m := map[string]string{}
	if err := json.Unmarshal(plain, &m); err != nil {
		return nil, fmt.Errorf("secretfile: %s: %w", DataName, err)
	}
	return m, nil
}

// save seals m with a new nonce and writes it over the data file.
func (s *Store) save(m map[string]string) error {
	plain, err := json.Marshal(m)
	if err != nil {
		return err
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	data := append([]byte{version}, nonce...)
	return writeFile(s.path(DataName), s.aead.Seal(data, nonce, plain, additional))
}

// keepAside moves a data file that does not open out of the way, never
// over another.
func (s *Store) keepAside() error {
	p := s.path(DataName)
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return os.Rename(p, p+".unreadable-"+time.Now().Format("20060102-150405.000000000"))
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// writeFile writes data to path whole or not at all, readable by the user
// alone.
func writeFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
