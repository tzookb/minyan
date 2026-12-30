package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/zalando/go-keyring"
)

// Keys keeps API keys and other secrets: in the system's keychain (Keychain on macOS, Credential
// Manager on Windows, the Secret Service on Linux) or, where there is none, in a file that only the
// user can read.
type Keys struct {
	file string // empty: the keychain

	mu    sync.Mutex
	known map[string]string // read before; asking the keychain is slow
}

const keychainService = "minyan"

// OpenKeys uses the keychain when it works, and else the file.
func OpenKeys(file string) *Keys {
	k := &Keys{known: map[string]string{}}
	if _, err := os.Stat(file); err == nil {
		k.file = file // keys are there already
	} else if _, err := keyring.Get(keychainService, "check"); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		k.file = file
	}
	return k
}

// Place says where the keys are, for the settings screen.
func (k *Keys) Place() string {
	if k.file != "" {
		return "file"
	}
	return "keychain"
}

// Get returns "" for a secret that was never saved.
func (k *Keys) Get(name string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if v, ok := k.known[name]; ok {
		return v, nil
	}
	var v string
	if k.file != "" {
		all, err := k.read()
		if err != nil {
			return "", err
		}
		v = all[name]
	} else {
		var err error
		if v, err = keyring.Get(keychainService, name); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return "", err
		}
	}
	k.known[name] = v
	return v, nil
}

// Set saves a secret; an empty one is deleted.
func (k *Keys) Set(name, value string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.file != "" {
		all, err := k.read()
		if err != nil {
			return err
		}
		if all[name] = value; value == "" {
			delete(all, name)
		}
		if err := k.write(all); err != nil {
			return err
		}
	} else if value == "" {
		if err := keyring.Delete(keychainService, name); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return err
		}
	} else if err := keyring.Set(keychainService, name, value); err != nil {
		return err
	}
	k.known[name] = value
	return nil
}

func (k *Keys) read() (map[string]string, error) {
	all := map[string]string{}
	b, err := os.ReadFile(k.file)
	if errors.Is(err, os.ErrNotExist) {
		return all, nil
	}
	if err != nil {
		return nil, err
	}
	return all, json.Unmarshal(b, &all)
}

func (k *Keys) write(all map[string]string) error {
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(k.file), "keys-*") // only the user can read it
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), k.file)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
