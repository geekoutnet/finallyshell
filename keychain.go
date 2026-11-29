package main

import (
	"errors"
	"fmt"
	"log"
	"runtime"

	"github.com/egoist/mygo"

	"finallyshell/internal/config"
	"finallyshell/internal/secretfile"
)

// keychain is the system's credential store for the hosts' passwords, on
// Windows and Linux. Its service is the app's name, not its identifier,
// which MyGo would take: `mygo dev` (whose identifier ends in ".dev"), `go
// run` and the installed app share the secrets, as they share hosts.json,
// whose host IDs the keys hold.
var keychain = mygo.Secrets.Service("finallyshell")

// fileSecrets says whether the passwords go to an encrypted file of the
// config folder (internal/secretfile) instead: on macOS, whose login
// keychain asks for the keychain's password, once for each password, each
// time a new build reads what an earlier one stored, as the builds are
// signed ad hoc, each with a signature of its own.
var fileSecrets = runtime.GOOS == "darwin"

// secretStore is the platform's credential store, with fileSecrets.
type secretStore struct {
	files *secretfile.Store // once it opened
	err   error             // why it did not
}

// openSecrets opens the credential store, before the app reads anything
// of it. A new file store, as on the first run of a build that brings it
// in place of the keychain, first has the syncs forget that their bases
// hold this device's passwords (config.ForgetSyncSecrets), so that the
// next sync brings them back rather than deleting them everywhere. What
// the keychain kept stays there, never read: each read would ask for the
// keychain's password.
func openSecrets() secretStore {
	if !fileSecrets {
		return secretStore{}
	}
	s, err := secretfile.Open(config.Dir(), config.ForgetSyncSecrets)
	if err != nil {
		log.Printf("credential store: %v", err)
		return secretStore{err: fmt.Errorf("%w: %v", errors.ErrUnsupported, err)}
	}
	return secretStore{files: s}
}

// file is the file store, or the error that says there is none, for which
// errors.Is(err, errors.ErrUnsupported) holds: the app keeps the passwords
// in memory then.
func (s secretStore) file() (*secretfile.Store, error) {
	switch {
	case s.files != nil:
		return s.files, nil
	case s.err != nil:
		return nil, s.err
	}
	return nil, fmt.Errorf("%w: the credential store is not open", errors.ErrUnsupported)
}

// SecretGet and the others block while the system asks the user; the app
// calls them on a goroutine, where MyGo calls the store directly.
func (p *platform) SecretGet(key string) (string, bool, error) {
	if fileSecrets {
		f, err := p.secrets.file()
		if err != nil {
			return "", false, err
		}
		return f.Get(key)
	}
	v, err := keychain.Get(key)
	switch {
	case errors.Is(err, mygo.ErrSecretNotFound):
		return "", false, nil
	case err != nil:
		return "", false, err
	}
	return string(v), true, nil
}

func (p *platform) SecretSet(key, value string) error {
	if fileSecrets {
		f, err := p.secrets.file()
		if err != nil {
			return err
		}
		return f.Set(key, value)
	}
	return keychain.Set(key, []byte(value))
}

func (p *platform) SecretDelete(key string) error {
	if fileSecrets {
		f, err := p.secrets.file()
		if err != nil {
			return err
		}
		return f.Delete(key)
	}
	return keychain.Delete(key)
}
